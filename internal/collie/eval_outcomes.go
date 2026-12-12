package collie

import (
	"context"
	"database/sql"
	"fmt"
)

// Scope describes the clock actually used, including gauges that deliberately
// ignore the window. The same strings are returned by the JSON CLI.
func metricBasis(id, window string) (string, string) {
	scope := map[string]string{"24h": "近 24 小时", "7d": "近 7 天", "all": "全部记录"}[window]
	switch id {
	case "win_online_pct":
		return "当前", "已知 Windows 节点"
	case "sse_active":
		return "当前", "Hub 快照"
	case "unconfirmed_tasks":
		return "当前", "活跃任务"
	case "overdue_requests":
		return "当前", "待处理请求"
	case "oldest_unconfirmed_s":
		return "当前", "未确认的活跃尝试"
	case "oldest_result_wait_s":
		return "当前", "待投递结果"
	case "engine_truncations":
		return "启动以来", "已提交事件页"
	case "sqlite_flush_last_ms", "sqlite_flush_p95_ms":
		return scope + "与本次运行交集", "最近至多 256 次成功事务"
	case "win_connections", "win_reconnects":
		return scope + "与本次运行交集", "Windows 隧道连接"
	}
	return scope, map[string]string{
		"dispatch_first_success": "已有启动结论的首次尝试",
		"delivery_p50_s":         "首轮投递确认", "delivery_p95_s": "首轮投递确认",
		"result_delivery_p95_s": "已确认投递的结果",
		"receipt_conflicts":     "账本事件", "duplicate_wakes": "唤醒及重复回执",
		"delivery_first_pass_pct": "首次验收任务", "delivery_avg_rework_rounds": "首次验收任务",
		"delivery_escalation_count": "验收决定", "delivery_review_isolation_count": "新派任务",
		"dream_archive_count": "归档记录", "delivery_engine_breakdown": "各引擎已验或故障任务",
		"memory_budget_p95_pct": "含来源的已投递首包", "memory_project_hit_pct": "有项目意图的已投递首包",
		"memory_cross_project_leaks": "已投递记忆包", "memory_proposal_accept_pct": "已审核提议",
		"memory_conflict_reverts": "修订、冲突和拒绝记录",
		"execution_failures":      "启动尝试", "active_cancellations": "启动尝试", "awaiting_review": "启动尝试",
	}[id]
}

func (r *evalReport) outcomeMetrics(ctx context.Context, tx *sql.Tx, since, now int64) error {
	var total, cancelled, failed, pending int
	var task string
	err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE a.status='cancelled'),
 count(*) FILTER(WHERE a.status IN ('failed','interrupted')),
 count(*) FILTER(WHERE a.status='completed' AND t.review_state='submitted' AND t.latest_attempt_id=a.attempt_id),
 coalesce(min(a.task_id) FILTER(WHERE a.status IN ('failed','interrupted')),'')
 FROM task_attempts a JOIN tasks t USING(task_id) WHERE a.started_at BETWEEN ? AND ?`, since, now).Scan(&total, &cancelled, &failed, &pending, &task)
	if err != nil {
		return err
	}
	r.add(3, countMetric("execution_failures", "执行故障与非主动中断", "按尝试计，排除主动取消和被替换。", failed, total, 3), task)
	r.add(3, metric("active_cancellations", "主动取消", "观察值", "已取消的尝试，不计为执行故障。", float64(cancelled), fmt.Sprint(cancelled), "ok", total), "")
	r.add(3, metric("awaiting_review", "已提交待验", "观察值", "窗口内启动、当前仍待验的最新尝试，不计入首验分母。", float64(pending), fmt.Sprint(pending), "ok", total), "")
	for _, q := range []struct{ id, label, hint, query string }{
		{"oldest_unconfirmed_s", "最老未确认时长", "从最近一次未确认回执起算，旧记录回退到尝试启动。", `SELECT t.task_id,coalesce((SELECT max(created_at) FROM task_events e WHERE e.attempt_id=a.attempt_id AND e.kind='node_receipt' AND e.payload_json->>'ack_state'='unconfirmed'),a.started_at) AS since FROM tasks t JOIN task_attempts a ON t.latest_attempt_id=a.attempt_id WHERE a.ack_state='unconfirmed' AND t.schedule_state IN ('running','starting','blocked')`},
		{"oldest_result_wait_s", "最老结果待投递", "从结果入队到当前，包含回执未知的结果。", `SELECT task_id,created_at AS since FROM task_outbox WHERE event_kind='report_result' AND status='pending'`},
	} {
		var n int
		var start int64
		err := tx.QueryRowContext(ctx, "SELECT task_id,since,count(*) OVER() FROM ("+q.query+") ORDER BY since,task_id LIMIT 1").Scan(&task, &start, &n)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		age := float64(max(0, now-start)) / 1000
		r.add(0, metric(q.id, q.label, "<30s", q.hint, age, fmt.Sprintf("%.1fs", age), upperStatus(age, 30, 120), n), task)
	}
	var ms int64
	var n int
	err = tx.QueryRowContext(ctx, `WITH delays AS (
 SELECT o.task_id,o.delivered_at-o.created_at AS ms FROM task_outbox o
 JOIN router_wake_receipts r USING(outbox_id)
 WHERE o.event_kind='report_result' AND o.status='delivered' AND r.outcome='delivered'
 AND o.delivered_at BETWEEN ? AND ? AND o.delivered_at>=o.created_at
 ), ranked AS (SELECT *,count(*) OVER() AS n,row_number() OVER(ORDER BY ms,task_id) AS pos FROM delays)
 SELECT task_id,ms,n FROM ranked WHERE pos=(95*n+99)/100`, since, now).Scan(&task, &ms, &n)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	v := float64(ms) / 1000
	r.add(0, metric("result_delivery_p95_s", "结果投递 P95", "<30s", "从入队到主脑投递回执，按投递时间取最近秩，不代表人工验收。", v, fmt.Sprintf("%.3fs", v), upperStatus(v, 30, 120), n), task)
	return nil
}

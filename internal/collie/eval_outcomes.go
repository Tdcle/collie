package collie

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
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
		"result_delivery_p95_s": "有排队计时的已投递结果",
		"result_queue_p95_s":    "发生排队的已投递结果",
		"result_total_p95_s":    "全部已确认投递的结果（含旧记录）",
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

func (r *evalReport) outcomeMetrics(ctx context.Context, tx *sql.Tx, since, now int64, busy routerBusyClock) error {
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
	var n int
	var start int64
	err = tx.QueryRowContext(ctx, `SELECT task_id,since,count(*) OVER() FROM (
 SELECT t.task_id,coalesce((SELECT max(created_at) FROM task_events e WHERE e.attempt_id=a.attempt_id AND e.kind='node_receipt' AND e.payload_json->>'ack_state'='unconfirmed'),a.started_at) AS since FROM tasks t JOIN task_attempts a ON t.latest_attempt_id=a.attempt_id WHERE a.ack_state='unconfirmed' AND t.schedule_state IN ('running','starting','blocked')
 ) ORDER BY since,task_id LIMIT 1`).Scan(&task, &start, &n)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	age := float64(max(0, now-start)) / 1000
	r.add(0, metric("oldest_unconfirmed_s", "最老未确认时长", "<30s", "从最近一次未确认回执起算，旧记录回退到尝试启动。", age, fmt.Sprintf("%.1fs", age), upperStatus(age, 30, 120), n), task)

	if err := r.pendingResults(ctx, tx, now, busy); err != nil {
		return err
	}
	return r.deliveredResults(ctx, tx, since, now)
}

func (r *evalReport) pendingResults(ctx context.Context, tx *sql.Tx, now int64, busy routerBusyClock) error {
	rows, err := tx.QueryContext(ctx, `SELECT o.task_id,o.created_at,r.outcome,r.router_wait_ms
 FROM task_outbox o LEFT JOIN router_wake_receipts r USING(outbox_id)
 WHERE o.event_kind='report_result' AND o.status='pending' ORDER BY o.task_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var n int
	var oldest int64
	var task string
	for rows.Next() {
		var id string
		var created int64
		var outcome sql.NullString
		var waited sql.NullInt64
		if err := rows.Scan(&id, &created, &outcome, &waited); err != nil {
			return err
		}
		// The claim freezes the queue clock. A later busy turn must never
		// hide a stuck RPC or an unknown receipt.
		if !outcome.Valid {
			waited.Int64 = busy.waitMS(created, now)
		}
		if ms := now - created - max(0, waited.Int64); ms > oldest {
			oldest, task = ms, id
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	age := float64(oldest) / 1000
	r.add(0, metric("oldest_result_wait_s", "最长待投递时间", "<30s", "扣除主脑忙碌或交接的排队时间。回执未知时继续计时。", age, fmt.Sprintf("%.1fs", age), upperStatus(age, 30, 120), n), task)
	return nil
}

type resultLatency struct {
	task   string
	at, ms int64
}

func (r *evalReport) deliveredResults(ctx context.Context, tx *sql.Tx, since, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT o.task_id,o.delivered_at,o.delivered_at-o.created_at,r.router_wait_ms
 FROM task_outbox o JOIN router_wake_receipts r USING(outbox_id)
 WHERE o.event_kind='report_result' AND o.status='delivered' AND r.outcome='delivered'
 AND o.delivered_at BETWEEN ? AND ? AND o.delivered_at>=o.created_at
 ORDER BY o.delivered_at-o.created_at-r.router_wait_ms,o.task_id`, since, now)
	if err != nil {
		return err
	}
	defer rows.Close()
	var queued, totals []int64
	for rows.Next() {
		var d resultLatency
		var wait sql.NullInt64
		if err := rows.Scan(&d.task, &d.at, &d.ms, &wait); err != nil {
			return err
		}
		totals = append(totals, d.ms)
		if !wait.Valid || wait.Int64 < 0 || wait.Int64 > d.ms {
			continue // No reliable split for legacy or inconsistent receipts.
		}
		if wait.Int64 > 0 {
			queued = append(queued, wait.Int64)
		}
		d.ms -= wait.Int64
		r.results = append(r.results, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	n := len(r.results)
	var p95 resultLatency
	if n > 0 {
		p95 = r.results[rank(n, .95)]
	}
	v := float64(p95.ms) / 1000
	r.add(0, metric("result_delivery_p95_s", "系统投递 P95", "<30s", "结果入队到主脑回执，扣除主脑忙碌或交接的排队时间。仅统计有计时的回执，满 120 秒为严重。", v, fmt.Sprintf("%.3fs", v), upperStatus(v, 30, 120), n), p95.task)
	observe := func(id, label, hint string, samples []int64) {
		var v float64
		if len(samples) > 0 {
			slices.Sort(samples)
			v = float64(samples[rank(len(samples), .95)]) / 1000
		}
		r.add(0, metric(id, label, "观察值", hint, v, fmt.Sprintf("%.3fs", v), "ok", len(samples)), "")
	}
	observe("result_queue_p95_s", "主脑排队 P95", "仅统计发生过排队的结果，累计主脑忙碌或会话交接期间的等待，不触发告警。", queued)
	observe("result_total_p95_s", "结果总耗时 P95", "从入队到主脑回执，含排队和未拆分的旧记录，不触发告警。", totals)
	return nil
}

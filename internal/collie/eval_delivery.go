package collie

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

type engineDelivery struct {
	Engine       string   `json:"engine"`
	Tasks        int      `json:"tasks"`
	Reviewed     int      `json:"outcomes"`
	Accepted     int      `json:"accepted"`
	SuccessPct   *float64 `json:"success_pct"`
	Timed        int      `json:"timed_tasks"`
	TotalSeconds float64  `json:"total_s"`
}

func (r *evalReport) deliveryMetrics(ctx context.Context, tx *sql.Tx, since, now int64, dispatched int) error {
	// Include first reviews inside the window only. An acceptance after an older
	// rework must never look like a first-pass success when the window changes.
	var reviewed, passed, rounds int
	err := tx.QueryRowContext(ctx, `WITH reviews AS (
 SELECT task_id,created_at,payload_json->>'decision' AS decision,
 row_number() OVER(PARTITION BY task_id ORDER BY created_at,rowid) AS turn
 FROM task_events WHERE kind='reviewed' AND NOT audit_only AND created_at<=?2
 ), cohort AS (SELECT task_id,decision FROM reviews WHERE turn=1 AND created_at>=?1)
 SELECT (SELECT count(*) FROM cohort),(SELECT count(*) FROM cohort WHERE decision='accepted'),
 count(*) FILTER(WHERE r.decision='rework') FROM reviews r JOIN cohort USING(task_id)`, since, now).Scan(&reviewed, &passed, &rounds)
	if err != nil {
		return err
	}
	var pct, avg float64
	if reviewed > 0 {
		pct = 100 * float64(passed) / float64(reviewed)
		avg = float64(rounds) / float64(reviewed)
	}
	status := "ok"
	if pct < 75 {
		status = "warn"
	}
	r.add(3, metric("delivery_first_pass_pct", "首交验收通过率", "≥75%", "以窗口内首次作出验收决定的任务为分母。", pct, fmt.Sprintf("%.1f%% (%d/%d)", pct, passed, reviewed), status, reviewed), "")
	status = "ok"
	if avg > 1.2 {
		status = "warn"
	}
	r.add(3, metric("delivery_avg_rework_rounds", "平均返工轮数", "≤1.2 轮", "这批首验任务截至当前的返工决定数 / 首验任务数。", avg, fmt.Sprintf("%.2f 轮", avg), status, reviewed), "")
	var escalation, reviews, isolated, archived int
	err = tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE payload_json->>'escalation_suggested'=1),
 (SELECT count(*) FROM tasks WHERE review_of_task_id!='' AND created_at BETWEEN ?1 AND ?2),
 (SELECT count(*) FROM memory_review_events WHERE kind='dream_archive' AND created_at BETWEEN ?1 AND ?2)
 FROM task_events WHERE kind='reviewed' AND NOT audit_only AND created_at BETWEEN ?1 AND ?2`, since, now).Scan(&reviews, &escalation, &isolated, &archived)
	if err != nil {
		return err
	}
	r.add(3, countMetric("delivery_escalation_count", "无进展返工升级次数", "窗口内验收决定触发无进展升级的次数。", escalation, reviews, 1), "")
	r.add(3, metric("delivery_review_isolation_count", "独立复核任务数", "观察值", "窗口内新派发且绑定原任务的独立复核任务。", float64(isolated), fmt.Sprint(isolated), "ok", dispatched), "")
	r.add(3, metric("dream_archive_count", "Dream 增量归档次数", "观察值", "窗口内成功提交的源文档归档次数。", float64(archived), fmt.Sprint(archived), "ok", archived), "")
	return r.engineMetrics(ctx, tx, since, now)
}

func (r *evalReport) engineMetrics(ctx context.Context, tx *sql.Tx, since, now int64) error {
	// One task per engine even across multiple attempts. The last attempt on
	// that engine supplies its outcome. Sum measured runtime across its attempts.
	rows, err := tx.QueryContext(ctx, `WITH attempts AS (
 SELECT a.*,CASE lower(engine) WHEN 'antigravity' THEN 'agy' ELSE lower(engine) END AS model_engine
 FROM task_attempts a WHERE started_at BETWEEN ?1 AND ?2
 ), ranked AS (
 SELECT *,row_number() OVER(PARTITION BY task_id,model_engine ORDER BY seq DESC) AS recent,
 sum(CASE WHEN ended_at BETWEEN started_at AND ?2 THEN ended_at-started_at END)
 OVER(PARTITION BY task_id,model_engine) AS duration FROM attempts
 ), outcomes AS (
 SELECT model_engine,duration,CASE
 WHEN r.status IN ('failed','interrupted') THEN 'failed'
 WHEN r.status='completed' THEN (SELECT e.payload_json->>'decision' FROM task_events e
 WHERE e.task_id=r.task_id AND e.attempt_id=r.attempt_id AND e.kind IN ('reviewed','report_result') AND NOT e.audit_only AND e.created_at<=?2
 ORDER BY e.created_at DESC,e.rowid DESC LIMIT 1) END AS outcome
 FROM ranked r WHERE recent=1 AND model_engine IN ('codex','agy','pi')
 ) SELECT model_engine,count(*),count(outcome),count(*) FILTER(WHERE outcome='accepted'),
 count(duration),coalesce(sum(duration),0)/1000.0 FROM outcomes GROUP BY model_engine`, since, now)
	if err != nil {
		return err
	}
	defer rows.Close()
	stats := map[string]engineDelivery{}
	var total int
	for rows.Next() {
		var e engineDelivery
		if err := rows.Scan(&e.Engine, &e.Tasks, &e.Reviewed, &e.Accepted, &e.Timed, &e.TotalSeconds); err != nil {
			return err
		}
		if e.Reviewed > 0 {
			p := 100 * float64(e.Accepted) / float64(e.Reviewed)
			e.SuccessPct = &p
		}
		stats[e.Engine] = e
		total += e.Tasks
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var parts []string
	var engines []engineDelivery
	for _, name := range []string{"Codex", "Agy", "Pi"} {
		e := stats[strings.ToLower(name)]
		e.Engine = strings.ToLower(name)
		engines = append(engines, e)
		rate, duration := "—", "—"
		if e.SuccessPct != nil {
			rate = fmt.Sprintf("%.1f%% (%d/%d)", *e.SuccessPct, e.Accepted, e.Reviewed)
		}
		if e.Timed > 0 {
			duration = fmt.Sprintf("%.1fs", e.TotalSeconds)
		}
		parts = append(parts, fmt.Sprintf("%s %d 项 · %s · %s", name, e.Tasks, rate, duration))
	}
	m := metric("delivery_engine_breakdown", "各引擎任务、成功率与耗时", "观察值", "按窗口内启动的任务在各引擎去重，成功率为通过数 /（已验收决定 + 故障或中断），取消、替换、待验不计，耗时为已结束尝试的累计运行时间。", float64(total), strings.Join(parts, " / "), "ok", total)
	m.Engines = engines
	r.add(3, m, "")
	return nil
}

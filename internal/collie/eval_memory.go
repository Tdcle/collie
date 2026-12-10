package collie

import (
	"context"
	"database/sql"
	"fmt"
)

func (r *evalReport) memoryMetrics(ctx context.Context, tx *sql.Tx, since, now int64) error {
	// Only acknowledged packets count. A prevented binding conflict is a miss;
	// a leak requires a source from a different project in the delivered packet.
	var total, exact, leaks, deliveries int
	err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE first_turn),
 count(*) FILTER(WHERE first_turn AND json_extract(packet,'$.Match')='exact'),
 count(*) FILTER(WHERE EXISTS(SELECT 1 FROM json_each(packet,'$.Sources') src WHERE json_extract(src.value,'$.project_id')!=project_id))
 FROM context_packets WHERE delivered_at>0 AND delivered_at BETWEEN ? AND ? AND json_extract(packet,'$.Match')!='disabled'`, since, now).Scan(&deliveries, &total, &exact, &leaks)
	if err != nil {
		return err
	}
	var samples int
	var p95 float64
	err = tx.QueryRowContext(ctx, `WITH ranked AS (
 SELECT 100.0*json_extract(packet,'$.Tokens')/json_extract(packet,'$.Budget') AS pct
 FROM context_packets WHERE delivered_at>0 AND delivered_at BETWEEN ? AND ? AND first_turn AND json_array_length(packet,'$.Sources')>0
 ), ordered AS (SELECT pct,row_number() OVER(ORDER BY pct) n,count(*) OVER() total FROM ranked)
 SELECT coalesce(max(total),0),coalesce(min(pct) FILTER(WHERE n*100>=95*total),0) FROM ordered`, since, now).Scan(&samples, &p95)
	if err != nil {
		return err
	}
	status := "ok"
	if p95 > 100 {
		status = "crit"
	}
	r.add(2, metric("memory_budget_p95_pct", "首包预算占比 P95", "≤100%", "已确认注入的首包，按估算 token 开销除以对应角色预算。", p95, fmt.Sprintf("%.1f%%", p95), status, samples), "")
	r.add(2, percentMetric("memory_project_hit_pct", "项目精确命中率", "精确绑定的首轮数 / 已观测首轮数。", exact, total), "")
	r.add(2, countMetric("memory_cross_project_leaks", "跨项目误注次数", "已投递来源的项目与绑定不一致。", leaks, deliveries, 1), "")
	var approved, rejected, conflicts, reverts, revisions int
	err = tx.QueryRowContext(ctx, `SELECT count(*),count(proposal_id),count(reverts_rev_id),
 CASE WHEN ?1=0 THEN (SELECT count(*) FROM project_memory_proposals WHERE status='rejected')
 ELSE (SELECT count(*) FROM memory_review_events WHERE kind='rejected' AND created_at BETWEEN ?1 AND ?2) END,
 (SELECT count(*) FROM memory_review_events WHERE kind='conflict' AND created_at BETWEEN ?1 AND ?2)
 FROM project_memory_revisions WHERE created_at BETWEEN ?1 AND ?2`, since, now).Scan(&revisions, &approved, &reverts, &rejected, &conflicts)
	if err != nil {
		return err
	}
	reviewed := approved + rejected
	var pct float64
	if reviewed > 0 {
		pct = 100 * float64(approved) / float64(reviewed)
	}
	r.add(2, metric("memory_proposal_accept_pct", "记忆提议采纳率", "观察值", "窗口内通过的提议 / 已作出审核决定的提议。", pct, fmt.Sprintf("%.1f%% (%d/%d)", pct, approved, reviewed), "ok", reviewed), "")
	r.add(2, metric("memory_conflict_reverts", "版本冲突与撤销次数", "观察值", "被拒绝的版本冲突与成功撤销之和。", float64(conflicts+reverts), fmt.Sprint(conflicts+reverts), "ok", revisions+conflicts+rejected), "")
	return nil
}

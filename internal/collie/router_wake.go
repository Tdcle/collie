package collie

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

type wakeWait struct {
	Count   int    `json:"count"`
	Oldest  int64  `json:"oldest_ms"`
	Unknown int    `json:"unknown"`
	Message string `json:"message"`
}

// The ledger clock is independent of polling, launch and live agent discovery.
func (sp *Super) wakeWait(now time.Time) *wakeWait {
	if sp.db == nil {
		return nil
	}
	var v wakeWait
	var oldest int64
	err := sp.db.QueryRow(`SELECT count(*),coalesce(min(o.created_at),0),count(r.outbox_id)
 FROM task_outbox o LEFT JOIN router_wake_receipts r USING(outbox_id)
 WHERE o.status='pending' AND (o.event_kind='report_result' OR r.outcome='unknown')`).Scan(&v.Count, &oldest, &v.Unknown)
	if err != nil || v.Count == 0 {
		return nil
	}
	v.Oldest = max(0, now.UnixMilli()-oldest)
	switch {
	case v.Unknown > 0:
		v.Message = fmt.Sprintf("主脑回执未知 %d 条，已暂停重发，请人工核对", v.Unknown)
	case v.Oldest >= 120000:
		v.Message = fmt.Sprintf("%d 条结果已到，待主脑超过 2 分钟，请人工检查", v.Count)
	case v.Oldest >= 30000:
		v.Message = fmt.Sprintf("%d 条结果已到，待主脑接收", v.Count)
	}
	return &v
}

// Claim before crossing the RPC boundary. If the process exits, the result
// remains in the outbox, but no poller can blindly send the same ID again.
func (sp *Super) recordWake(list []*Trigger, outcome string) error {
	tx, err := sp.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range list {
		if t.OutboxID == "" {
			continue
		}
		var result sql.Result
		switch outcome {
		case "unknown":
			result, err = tx.Exec(`INSERT INTO router_wake_receipts(outbox_id,outcome)
 SELECT outbox_id,'unknown' FROM task_outbox WHERE outbox_id=? AND status='pending'`, t.OutboxID)
		case "retry":
			result, err = tx.Exec("DELETE FROM router_wake_receipts WHERE outbox_id=? AND outcome='unknown'", t.OutboxID)
		case "ignored":
			if _, err = tx.Exec("INSERT INTO router_wake_receipts VALUES(?,'ignored')", t.OutboxID); err == nil {
				result, err = tx.Exec("UPDATE task_outbox SET status='cancelled' WHERE outbox_id=? AND status='pending'", t.OutboxID)
			}
		case "delivered":
			if _, err = tx.Exec("UPDATE router_wake_receipts SET outcome='delivered' WHERE outbox_id=? AND outcome='unknown'", t.OutboxID); err == nil {
				result, err = tx.Exec("UPDATE task_outbox SET status='delivered',delivered_at=? WHERE outbox_id=? AND status='pending'", time.Now().UnixMilli(), t.OutboxID)
			}
		default:
			return fmt.Errorf("invalid wake outcome")
		}
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("wake no longer pending")
		}
	}
	return tx.Commit()
}

func (sp *Super) wakeStatus(id string) (string, error) {
	var state string
	err := sp.db.QueryRow(`SELECT CASE WHEN status='cancelled' THEN 'ignored' ELSE coalesce(outcome,status) END
 FROM task_outbox LEFT JOIN router_wake_receipts USING(outbox_id) WHERE outbox_id=?`, id).Scan(&state)
	return state, err
}

// A rejected pane must pass fresh discovery and native session confirmation.
// Never paste into a shell or retry a prompt after an ambiguous response.
func (sp *Super) promptRouter(ctx context.Context, pane, text string, list []*Trigger, hasWake bool) error {
	h := sp.s.herdr
	if err := h.unlockCodexPane(ctx, pane); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if hasWake {
		if err := sp.recordWake(list, "unknown"); err != nil {
			return err
		}
	}
	err := h.Call(ctx, "agent.prompt", map[string]any{"target": pane, "text": text}, nil)
	var he *HerdrError
	rejected := errors.As(err, &he) && (he.Code == "agent_not_found" || he.Code == "agent_not_ready" || he.Code == "agent_blocked" || he.Code == "not_found")
	if rejected && (he.Code == "agent_not_found" || he.Code == "not_found") {
		sp.mu.Lock()
		sp.routerInvalidPane = pane
		sp.mu.Unlock()
	}
	if !hasWake {
		return err
	}
	var unsent *herdrUnsent
	if rejected || errors.As(err, &unsent) {
		if e := sp.recordWake(list, "retry"); e != nil {
			log.Printf("release wake: %v", e)
		}
		return err
	}
	if err == nil {
		// A read-only TUI can reject an RPC that herdr already acknowledged.
		// Preserve the uncertain outcome without a second submission.
		time.Sleep(180 * time.Millisecond)
		if vis, e := h.Read(ctx, pane, "visible", "text", 0); e == nil && codexScreenLocked(vis.Text) {
			err = errors.New("主脑窗格只读，唤醒回执待核")
		}
	}
	if err == nil {
		err = sp.recordWake(list, "delivered")
	}
	if err != nil {
		sp.mu.Lock()
		for _, t := range list {
			if t.OutboxID != "" {
				t.Status = "unknown"
				t.Targets = nil
				sp.markTriggerDirtyLocked(t.ID)
			}
		}
		sp.wakeSubscribersLocked()
		sp.mu.Unlock()
	}
	return err
}

func (sp *Super) routerReady(ctx context.Context, a liveAgent) bool {
	if isRouterEnginePane(a.Pane) {
		return true
	}
	sp.mu.Lock()
	invalid := sp.routerInvalidPane
	sp.mu.Unlock()
	if invalid == "" {
		return true
	}
	if a.Status != "idle" && a.Status != "done" {
		return false
	}
	var info struct {
		Agent Agent `json:"agent"`
	}
	if sp.s.herdr.Call(ctx, "agent.get", map[string]any{"target": a.Pane}, &info) != nil {
		return false
	}
	got := observedAgent(info.Agent)
	if got.Pane != a.Pane || got.Kind != a.Kind || deref(info.Agent.Name) != routerName || got.Session == "" || a.Session != "" && got.Session != a.Session || got.Status != "idle" && got.Status != "done" {
		return false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.routerInvalidPane != invalid {
		return false
	}
	sp.routerInvalidPane = ""
	return true
}

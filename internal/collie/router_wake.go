package collie

import (
	"database/sql"
	"errors"
	"fmt"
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

package collie

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Intervals are append-only so a snapshot taken under sp.mu can be read
// outside the lock, including during the wake claim transaction. Only recent
// turns are needed. Unobserved time (e.g. Hub downtime) stays on the system clock.
type routerBusyClock struct {
	start int64
	past  []busyInterval
}

type busyInterval struct{ start, end int64 }

func (c *routerBusyClock) observe(at int64, busy bool) {
	if busy {
		if c.start == 0 {
			c.start = at
		}
		return
	}
	if c.start != 0 && at > c.start {
		c.past = append(c.past, busyInterval{c.start, at})
		if len(c.past) > 1024 {
			c.past = c.past[1:]
		}
	}
	c.start = 0
}

// Count only the intersection with this result's lifetime. Idle gaps between
// successive human turns, wake preparation and the send RPC remain chargeable.
func (c routerBusyClock) waitMS(created, until int64) int64 {
	var wait int64
	if c.start != 0 {
		wait = max(0, until-max(created, c.start))
		until = min(until, c.start)
	}
	for i := len(c.past) - 1; i >= 0 && c.past[i].end > created; i-- {
		b := c.past[i]
		wait += max(0, min(until, b.end)-max(created, b.start))
		until = min(until, b.start)
	}
	return wait
}

func (sp *Super) busySnapshot() routerBusyClock {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.routerBusy
}

type wakeWait struct {
	Count   int    `json:"count"`
	Oldest  int64  `json:"oldest_ms"`
	Unknown int    `json:"unknown"`
	Message string `json:"message"`
}

// The ledger clock is independent of polling, launch and live agent discovery.
func (sp *Super) wakeWait(now time.Time) *wakeWait {
	rdb := sp.readDB()
	if rdb == nil {
		return nil
	}
	var v wakeWait
	var oldest int64
	err := rdb.QueryRow(`SELECT count(*),coalesce(min(o.created_at),0),count(r.outbox_id)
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
	var busy routerBusyClock
	if outcome == "unknown" {
		busy = sp.busySnapshot()
	}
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
			var created int64
			var kind string
			err = tx.QueryRow("SELECT created_at,event_kind FROM task_outbox WHERE outbox_id=? AND status='pending'", t.OutboxID).Scan(&created, &kind)
			if err != nil {
				return err
			}
			var wait sql.NullInt64
			if kind == "report_result" {
				wait = sql.NullInt64{Int64: busy.waitMS(created, time.Now().UnixMilli()), Valid: true}
			}
			result, err = tx.Exec("INSERT INTO router_wake_receipts(outbox_id,outcome,router_wait_ms) VALUES(?,'unknown',?)", t.OutboxID, wait)
		case "retry":
			result, err = tx.Exec("DELETE FROM router_wake_receipts WHERE outbox_id=? AND outcome='unknown'", t.OutboxID)
		case "ignored":
			if _, err = tx.Exec("INSERT INTO router_wake_receipts(outbox_id,outcome) VALUES(?,'ignored')", t.OutboxID); err == nil {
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
	rdb := sp.readDB()
	if rdb == nil {
		return "", sql.ErrNoRows
	}
	var state string
	err := rdb.QueryRow(`SELECT CASE WHEN status='cancelled' THEN 'ignored' ELSE coalesce(outcome,status) END
 FROM task_outbox LEFT JOIN router_wake_receipts USING(outbox_id) WHERE outbox_id=?`, id).Scan(&state)
	return state, err
}

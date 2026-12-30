package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	receiptCap   = "receipts:v2"
	engineBudget = 90 * time.Second
	receiptGrace = 15 * time.Second
)

// Keep the original four columns usable by a downgraded node. A row with
// no boot identity is never evidence that a native process is still alive.
func migrateEngineOps(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, col := range []string{"claimed_at", "updated_at", "boot_id", "result_state", "session_ref"} {
		var exists bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('engine_ops') WHERE name=?)", col).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			typ := " TEXT NOT NULL DEFAULT ''"
			if col == "claimed_at" || col == "updated_at" {
				typ = " INTEGER NOT NULL DEFAULT 0"
			}
			if _, err = tx.Exec("ALTER TABLE engine_ops ADD COLUMN " + col + typ); err != nil {
				return err
			}
		}
	}
	// Start a conservative grace window for undated legacy claims.
	_, err = tx.Exec(`UPDATE engine_ops SET claimed_at=?1,updated_at=?1,result_state=CASE status WHEN 0 THEN 'claimed' WHEN 200 THEN 'ok' ELSE 'failed' END WHERE claimed_at=0`, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	return tx.Commit()
}

func refJSON(ref SessionRef) string { b, _ := json.Marshal(ref); return string(b) }

func (s *Server) updateEngineReceipt(id string, ref SessionRef, resumed bool, status int, raw []byte, state string) error {
	// Keep the original open intent in the private receipt, including across
	// recovery. Resuming a personal conversation does not make it a worker.
	b, _ := json.Marshal(workerOpen{SessionRef: ref, Resumed: resumed})
	identity := string(b)
	r, err := s.receipts.Exec(`UPDATE engine_ops SET session_ref=?,updated_at=?,status=?,response=?,result_state=? WHERE op_id=? AND boot_id=? AND status=0`, identity, time.Now().UnixMilli(), status, raw, state, id, s.engines.bootID)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return errors.New("engine receipt ownership changed")
	}
	return err
}

func (s *Server) readEngineReceipt(ctx context.Context, id, op, digest string, want SessionRef) (int, json.RawMessage) {
	var old, boot, identity, state string
	var status int
	var at int64
	var raw []byte
	err := s.receipts.QueryRow(`SELECT digest,status,response,claimed_at,boot_id,session_ref,result_state FROM engine_ops WHERE op_id=?`, id).Scan(&old, &status, &raw, &at, &boot, &identity, &state)
	unknown := func() (int, json.RawMessage) {
		return engineFailure(&engineHTTPError{503, "engine operation unknown; verify manually"})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return unknown()
	}
	if err != nil {
		return engineStorageFailure(err)
	}
	if old != digest {
		return engineFailure(ErrReceiptConflict)
	}
	if status != 0 && status != 200 {
		return status, raw
	}
	if status == 0 && time.Since(time.UnixMilli(at)) <= engineBudget+receiptGrace {
		return engineFailure(&engineHTTPError{503, "engine operation unconfirmed"})
	}
	var ref SessionRef
	valid := boot == s.engines.bootID && json.Unmarshal([]byte(identity), &ref) == nil && ref.WorkerID == want.WorkerID && ref.HandleID != "" && ref.Epoch != 0
	if op != "open" {
		valid = valid && ref == want
	} else if want.ThreadID != "" {
		valid = valid && ref.ThreadID == want.ThreadID
	}
	if status == 200 && (op == "open" || op == "send") {
		var got SessionRef
		valid = valid && json.Unmarshal(raw, &got) == nil && got == ref
	}
	if valid {
		h := s.engines.findHandle(ref)
		valid = h != nil
		if valid {
			snap, e := h.Snapshot(ctx)
			if e != nil {
				return engineFailure(&engineHTTPError{503, "cannot verify engine receipt"})
			}
			if status == 0 && op == "open" && ref.ThreadID == "" {
				ref.ThreadID = snap.ThreadID
			}
			valid = ref.ThreadID != "" && snap.SessionRef == ref && (op != "open" || !snap.Closed)
		}
	}
	if status == 200 && valid {
		return status, raw
	}
	// Only an open can be proven from a live reservation. An active turn
	// cannot prove which send/answer produced it.
	if status == 0 && op == "open" && valid {
		raw = []byte(refJSON(ref))
		if err = s.updateEngineReceipt(id, ref, want.ThreadID != "", 200, raw, "ok"); err != nil {
			return engineStorageFailure(err)
		}
		return 200, raw
	}
	if state != "unknown" {
		if _, err = s.receipts.Exec("UPDATE engine_ops SET updated_at=?,result_state='unknown' WHERE op_id=? AND status=? AND result_state=?", time.Now().UnixMilli(), id, status, state); err != nil {
			return engineStorageFailure(err)
		}
	}
	if op == "open" {
		return engineFailure(&engineHTTPError{410, "engine open unknown or orphaned; verify manually"})
	}
	return unknown()
}

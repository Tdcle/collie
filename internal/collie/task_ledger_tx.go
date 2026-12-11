package collie

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrReceiptConflict = errors.New("ledger receipt key already binds a different payload")
	ErrTaskTransition  = errors.New("invalid task ledger transition")
	ErrRequestVersion  = errors.New("task request is closed or its version changed")
)

const (
	dispatchAccepted = "dispatch_accepted"
	nodeReceived     = "node_received"
	reportAccepted   = "report_accepted"
	reviewAccepted   = "review_accepted"
)

type ledgerCommand struct {
	receiptKind, eventKind       string
	taskID, attemptID, requestID string
	eventID                      string
	seq                          int
}

type ledgerMutation struct {
	tx        *sql.Tx
	payload   json.RawMessage
	task      Task
	now       int64
	auditOnly bool
	review    *ReviewProgress
	notify    bool
}

// apply claims the key with the first write, before reading mutable state.
// SQLite therefore serializes competing writers across connections as well as
// goroutines. A failed reducer or outbox insert rolls back the claim too.
func (l *TaskLedger) apply(key string, c ledgerCommand, payload any, reduce func(*ledgerMutation) error) (TaskReceipt, error) {
	return l.transaction(func(tx *sql.Tx) (TaskReceipt, error) { return applyLedgerTx(tx, key, c, payload, reduce) })
}

func (l *TaskLedger) transaction(write func(*sql.Tx) (TaskReceipt, error)) (TaskReceipt, error) {
	tx, err := l.db.Begin()
	if err != nil {
		return TaskReceipt{}, err
	}
	defer tx.Rollback()
	receipt, err := write(tx)
	// Conflicting replays persist their incident, just as accepted writes persist their receipt.
	if err != nil && !errors.Is(err, ErrReceiptConflict) {
		return TaskReceipt{}, err
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return TaskReceipt{}, commitErr
	}
	return receipt, err
}

func applyLedgerTx(tx *sql.Tx, key string, c ledgerCommand, payload any, reduce func(*ledgerMutation) error) (TaskReceipt, error) {
	var zero TaskReceipt
	if strings.TrimSpace(key) == "" {
		return zero, errors.New("missing receipt scope key")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return zero, err
	}
	digest := sha256.New()
	fmt.Fprintln(digest, c.eventKind)
	digest.Write(raw)
	receipt := TaskReceipt{
		ScopeKey: key, Kind: c.receiptKind, TaskID: c.taskID, AttemptID: c.attemptID,
		PayloadHash: fmt.Sprintf("%x", digest.Sum(nil)),
	}
	claim, err := tx.Exec(`INSERT INTO task_receipts(scope_key,kind,payload_hash,task_id,attempt_id,response_json,created_at)
 VALUES(?,?,?,?,?,'{}',0) ON CONFLICT(scope_key) DO NOTHING`, key, receipt.Kind, receipt.PayloadHash, c.taskID, c.attemptID)
	if err != nil {
		return zero, err
	}
	n, err := claim.RowsAffected()
	if err != nil {
		return zero, err
	}
	if n == 0 {
		original, err := readTaskReceipt(tx, key)
		if err != nil {
			return zero, err
		}
		if original.PayloadHash != receipt.PayloadHash || original.Kind != receipt.Kind {
			if err := recordLedgerIncident(tx, "receipt_conflict", original.TaskID, original.AttemptID, key); err != nil {
				return zero, err
			}
			return zero, ErrReceiptConflict
		}
		return original, nil
	}
	receipt.CreatedAt = time.Now().UnixMilli()
	m := ledgerMutation{tx: tx, payload: raw, now: receipt.CreatedAt, notify: true}
	if c.eventKind != "dispatched" {
		m.task, err = readTask(tx, c.taskID)
		if err != nil {
			return zero, err
		}
	}
	if err = reduce(&m); err != nil {
		return zero, err
	}
	if !m.auditOnly {
		m.task.Revision++
		_, err = tx.Exec(`UPDATE tasks SET schedule_state=?,review_state=?,latest_attempt_id=?,revision=?,updated_at=? WHERE task_id=?`,
			m.task.ScheduleState, m.task.ReviewState, m.task.LatestAttemptID, m.task.Revision, m.now, c.taskID)
		if err != nil {
			return zero, err
		}
	}
	eventID := c.eventID
	if eventID == "" {
		eventID = key
	}
	_, err = tx.Exec(`INSERT INTO task_events(scope_key,event_id,task_id,attempt_id,request_id,seq,kind,audit_only,payload_json,created_at)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, key, eventID, c.taskID, c.attemptID, c.requestID, c.seq, c.eventKind, m.auditOnly, string(m.payload), m.now)
	if err != nil {
		return zero, err
	}
	if m.notify && !m.auditOnly {
		_, err = tx.Exec(`INSERT INTO task_outbox(outbox_id,task_id,attempt_id,request_id,thread_id,event_kind,payload_json,status,created_at)
 VALUES(?,?,?,?,?,?,?,'pending',?)`, key, c.taskID, c.attemptID, c.requestID, m.task.ThreadID, c.eventKind, string(m.payload), m.now)
		if err != nil {
			return zero, err
		}
	}
	response := struct {
		*ReviewProgress
		TaskID        string        `json:"task_id"`
		AttemptID     string        `json:"attempt_id,omitempty"`
		RequestID     string        `json:"request_id,omitempty"`
		Revision      int64         `json:"revision"`
		ScheduleState ScheduleState `json:"schedule_state"`
		ReviewState   ReviewState   `json:"review_state"`
		AuditOnly     bool          `json:"audit_only,omitempty"`
	}{m.review, c.taskID, c.attemptID, c.requestID, m.task.Revision, m.task.ScheduleState, m.task.ReviewState, m.auditOnly}
	receipt.ResponseJSON, err = json.Marshal(response)
	if err != nil {
		return zero, err
	}
	if _, err = tx.Exec(`UPDATE task_receipts SET response_json=?,created_at=? WHERE scope_key=?`, string(receipt.ResponseJSON), receipt.CreatedAt, key); err != nil {
		return zero, err
	}
	return receipt, nil
}

// A task has at most one current attempt. Close every outstanding request
// before superseding that attempt or leaving execution.
func (m *ledgerMutation) cancelRequests() error {
	_, err := m.tx.Exec(`UPDATE task_outbox SET status='cancelled' WHERE status='pending' AND task_id=? AND (event_kind='request_resolved' OR request_id IN
 (SELECT request_id FROM task_requests WHERE task_id=? AND status='open'))`, m.task.TaskID, m.task.TaskID)
	if err != nil {
		return err
	}
	_, err = m.tx.Exec(`UPDATE task_requests SET status='cancelled',version=version+1,resolved_at=? WHERE task_id=? AND status='open'`, m.now, m.task.TaskID)
	return err
}

func (m *ledgerMutation) currentAttempt(id string) bool {
	return id != "" && id == m.task.LatestAttemptID && m.task.ScheduleState != ScheduleTerminal && m.task.ScheduleState != ScheduleQueued
}

// Blocking requests overlay the underlying starting/running execution state.
func (m *ledgerMutation) refreshSchedule() error {
	var blocked bool
	var status string
	err := m.tx.QueryRow(`SELECT status,EXISTS(SELECT 1 FROM task_requests WHERE task_id=? AND attempt_id=? AND status='open' AND blocking=1)
 FROM task_attempts WHERE attempt_id=?`, m.task.TaskID, m.task.LatestAttemptID, m.task.LatestAttemptID).Scan(&status, &blocked)
	if err != nil {
		return err
	}
	switch {
	case blocked:
		m.task.ScheduleState = ScheduleBlocked
	case status == "starting":
		m.task.ScheduleState = ScheduleStarting
	default:
		m.task.ScheduleState = ScheduleRunning
	}
	return nil
}

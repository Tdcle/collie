package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// An execution failure is neither a submission nor a report sequence. Its
// durable identity is the attempt, even when EOF follows a failed turn.
type engineIncident struct {
	Status  string `json:"status"`
	Code    string `json:"code"`
	Message string `json:"message"`
	TurnID  string `json:"turn_id,omitempty"`
	Tokens  *int64 `json:"tokens,omitempty"`
}

func engineDiagnostic(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, s)
	// The ACP limit is a protocol enum, not a secret-bearing diagnostic.
	if s != "ACP stopReason: max_tokens" && sensitiveEngineLine(s) {
		return "[redacted]"
	}
	return clip(strings.Join(strings.Fields(s), " "), 400)
}

func turnIncident(v *TurnCompleted) engineIncident {
	var detail struct{ Message string }
	if json.Unmarshal(v.Error, &detail) != nil {
		_ = json.Unmarshal(v.Error, &detail.Message)
	}
	p := engineIncident{Status: v.Status, Code: "turn_" + v.Status, TurnID: v.TurnID,
		Message: firstNonEmpty(engineDiagnostic(detail.Message), "engine turn "+v.Status)}
	if v.Usage != nil {
		p.Tokens = &v.Usage.Last.TotalTokens
	}
	return p
}

func (p engineIncident) routerMessage(a TaskAttempt) string {
	tokens := ""
	if p.Tokens != nil {
		tokens = fmt.Sprintf(", tokens=%d", *p.Tokens)
	}
	return fmt.Sprintf("Worker %s %s (%s @ %s, driver=%s, epoch=%d%s). No result submitted.\nTask %s attempt %s. Check before retrying or reassigning.\nDiagnostic (%s): %q",
		a.WorkerName, p.Status, a.Engine, firstNonEmpty(a.Machine, "hub"), a.Driver, a.Epoch, tokens, a.TaskID, a.AttemptID, p.Code, p.Message)
}

func engineTerminalKey(id string) string { return "engine-terminal/" + id }

func (m *ledgerMutation) failEngineAttempt(w Worker, p engineIncident) error {
	if !m.currentAttempt(w.AttemptID) || w.Stopped {
		return nil
	}
	if err := m.cancelRequests(); err != nil {
		return err
	}
	if _, err := m.tx.Exec("UPDATE task_outbox SET status='cancelled' WHERE attempt_id=? AND event_kind IN ('rework_send','report_progress') AND status='pending'", w.AttemptID); err != nil {
		return err
	}
	if _, err := m.tx.Exec("UPDATE task_attempts SET status=?,ended_at=? WHERE attempt_id=?", p.Status, m.now, w.AttemptID); err != nil {
		return err
	}
	m.task.ScheduleState, m.task.ReviewState = ScheduleTerminal, ReviewPending
	if _, err := m.tx.Exec("UPDATE tasks SET schedule_state=?,review_state=?,revision=revision+1,updated_at=? WHERE task_id=?", m.task.ScheduleState, m.task.ReviewState, m.now, w.TaskID); err != nil {
		return err
	}
	key, kind := engineTerminalKey(w.AttemptID), "attempt_"+p.Status
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err = m.tx.Exec(`INSERT INTO task_events(scope_key,event_id,task_id,attempt_id,request_id,seq,kind,audit_only,payload_json,created_at)
VALUES(?,?,?,?,'',0,?,0,?,?)`, key, key, w.TaskID, w.AttemptID, kind, string(raw), m.now); err != nil {
		return err
	}
	_, err = m.tx.Exec(`INSERT INTO task_outbox(outbox_id,task_id,attempt_id,request_id,thread_id,event_kind,payload_json,status,created_at)
VALUES(?,?,?,'',?,?,?,'pending',?)`, key, w.TaskID, w.AttemptID, m.task.ThreadID, kind, string(raw), m.now)
	return err
}

// Definitive control-plane failures can arrive without a final event page.
func (l *TaskLedger) failEngineOperation(w Worker, code string, cause error) error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m, err := engineMutation(tx, w)
	if err != nil {
		return err
	}
	if err = m.failEngineAttempt(w, engineIncident{Status: "failed", Code: code, Message: firstNonEmpty(engineDiagnostic(cause.Error()), code)}); err != nil {
		return err
	}
	return tx.Commit()
}

func engineMutation(tx *sql.Tx, w Worker) (*ledgerMutation, error) {
	a, err := readAttempt(tx, w.AttemptID)
	if err != nil {
		return nil, err
	}
	if !structuredDriver(a.Driver) || a.Driver != w.Driver || a.HandleID != w.HandleID || a.Epoch != w.Epoch || a.Machine != w.Machine || a.TaskID != w.TaskID || a.WorkerName != w.Name {
		return nil, ErrTaskTransition
	}
	task, err := readTask(tx, w.TaskID)
	if err != nil {
		return nil, err
	}
	return &ledgerMutation{tx: tx, task: task, now: time.Now().UnixMilli()}, nil
}

// Recover the same projection after a crash between ledger commit and worker flush.
func (w *Worker) loadEngineFailure(db *sql.DB) error {
	var msg, code string
	err := db.QueryRow("SELECT json_extract(payload_json,'$.message'),json_extract(payload_json,'$.code') FROM task_events WHERE scope_key=?", engineTerminalKey(w.AttemptID)).Scan(&msg, &code)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	w.LastError, w.ApprovalID = msg, ""
	if !w.Ended && !w.Stopped {
		w.Status = "error"
		switch code {
		case "open_rejected":
			w.LaunchPending, w.Ended, w.Status, w.Note = false, true, "failed", msg
		case "handle_lost":
			w.Ended, w.Status, w.Note = true, "gone", msg
		case "send_rejected":
			if w.FirstTurn == "queued" {
				w.FirstTurn = ""
			}
		}
	}
	return nil
}

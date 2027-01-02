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

const (
	FailureModelUnavailable = "model_unavailable"
	FailureAuthExpired      = "auth_expired"
	FailureRateLimited      = "rate_limited"
	FailureQuotaExceeded    = "quota_exceeded"
	FailureContextOverflow  = "context_overflow"
	FailureOOMKilled        = "oom_killed"
	FailurePayloadTooLarge  = "payload_too_large"
	FailureTransportLost    = "transport_lost"
	FailureTurnError        = "turn_error"
)

// An execution failure is neither a submission nor a report sequence. Its
// durable identity is the attempt, even when EOF follows a failed turn.
type engineIncident struct {
	Status              string `json:"status"`
	Code                string `json:"code"`
	Category            string `json:"category,omitempty"`
	Message             string `json:"message"`
	TurnID              string `json:"turn_id,omitempty"`
	Tokens              *int64 `json:"tokens,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures,omitempty"`
	CircuitBroken       bool   `json:"circuit_broken,omitempty"`
}

func classifyEngineFailure(code, message string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	m := strings.ToLower(strings.TrimSpace(message))
	switch {
	case c == FailureModelUnavailable ||
		(strings.Contains(m, "model") && (strings.Contains(m, "unavailable") || strings.Contains(m, "not found") || strings.Contains(m, "does not exist") || strings.Contains(m, "unsupported") || strings.Contains(m, "not supported") || strings.Contains(m, "unknown model") || strings.Contains(m, "invalid model"))) ||
		(strings.Contains(m, "effort") && strings.Contains(m, "unsupported")):
		return FailureModelUnavailable
	case c == FailureAuthExpired ||
		isAgyVerificationError(message) ||
		nativeLoginTimeout.MatchString(strings.TrimSpace(message)) ||
		strings.Contains(m, "oauth token expired") ||
		(strings.Contains(m, "oauth") && (strings.Contains(m, "expired") || strings.Contains(m, "revoked") || strings.Contains(m, "invalid"))) ||
		strings.Contains(m, "token expired") || strings.Contains(m, "login expired") ||
		strings.Contains(m, "unauthorized") || strings.Contains(m, "unauthenticated") ||
		strings.Contains(m, "invalid_api_key") || strings.Contains(m, "invalid api key") ||
		(strings.Contains(m, "authentication") && (strings.Contains(m, "failed") || strings.Contains(m, "expired") || strings.Contains(m, "required"))) ||
		strings.Contains(m, "http 401") || strings.Contains(m, "status 401"):
		return FailureAuthExpired
	case c == "open_rejected" && startupQuotaExhausted(m):
		return FailureQuotaExceeded
	case c == "open_rejected" && (rateBurstRe.MatchString(m) || strings.Contains(m, "429")):
		return FailureRateLimited
	case c == FailureQuotaExceeded || c != "open_rejected" && (isHardBudgetOr402Error(message) || strings.Contains(m, "quota") || strings.Contains(m, "rate limit") || strings.Contains(m, "rate_limit") ||
		strings.Contains(m, "too many requests") || strings.Contains(m, "http 429") || strings.Contains(m, "status 429") ||
		strings.Contains(m, "insufficient_quota") || strings.Contains(m, "exceeded retry limit") ||
		(strings.Contains(m, "credit") && strings.Contains(m, "exhausted"))):
		return FailureQuotaExceeded
	case c == FailureOOMKilled ||
		strings.Contains(m, "oom_killed") || strings.Contains(m, "oom-killed") ||
		strings.Contains(m, "out of memory") || strings.Contains(m, "cannot allocate memory") ||
		strings.Contains(m, "exit status 137") || strings.Contains(m, "exit code 137") ||
		((strings.Contains(m, "signal: killed") || strings.Contains(m, "sigkill")) && (strings.Contains(m, "oom") || strings.Contains(m, "memory") || strings.Contains(m, "137"))):
		return FailureOOMKilled
	case c == FailurePayloadTooLarge ||
		strings.Contains(m, "payload too large") || strings.Contains(m, "payload_too_large") ||
		strings.Contains(m, "request entity too large") || strings.Contains(m, "content too large") ||
		strings.Contains(m, "http 413") || strings.Contains(m, "status 413") ||
		strings.Contains(m, "status code 413") || strings.Contains(m, "error 413") ||
		strings.Contains(m, "413 payload") || strings.Contains(m, "413 request"):
		return FailurePayloadTooLarge
	case c == FailureContextOverflow ||
		strings.Contains(m, "context_length_exceeded") || strings.Contains(m, "context_window_exceeded") ||
		strings.Contains(m, "context window") || strings.Contains(m, "context token limit") ||
		strings.Contains(m, "maximum context length") || strings.Contains(m, "max_tokens") ||
		strings.Contains(m, "prompt is too long") || strings.Contains(m, "too many tokens") ||
		strings.Contains(m, "token limit"):
		return FailureContextOverflow
	case c == FailureTransportLost || c == "transport_closed" || c == "handle_lost" || c == "engine_exited" || c == "event_overflow" ||
		isTimeBudgetTimeoutError(message) ||
		strings.Contains(m, "eof") || strings.Contains(m, "broken pipe") || strings.Contains(m, "connection reset") ||
		strings.Contains(m, "connect_timeout") || strings.Contains(m, "timed out") || strings.Contains(m, "timeout") ||
		strings.Contains(m, "missing handle") || strings.Contains(m, "exited without a result"):
		return FailureTransportLost
	default:
		return FailureTurnError
	}
}

func engineDiagnostic(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, s)
	s = redactEngineCredentials(s)
	return clip(strings.Join(strings.Fields(s), " "), 400)
}

func turnIncident(v *TurnCompleted) engineIncident {
	var detail struct{ Message string }
	if json.Unmarshal(v.Error, &detail) != nil {
		_ = json.Unmarshal(v.Error, &detail.Message)
	}
	code := "turn_" + v.Status
	msg := firstNonEmpty(engineDiagnostic(detail.Message), "engine turn "+v.Status)
	p := engineIncident{
		Status:   v.Status,
		Code:     code,
		Category: classifyEngineFailure(code, msg),
		TurnID:   v.TurnID,
		Message:  msg,
	}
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
	cat := firstNonEmpty(p.Category, classifyEngineFailure(p.Code, p.Message))
	msg := fmt.Sprintf("Worker %s %s (%s @ %s, driver=%s, epoch=%d%s). No result submitted.\nTask %s attempt %s. Check before retrying or reassigning.\nCategory: %s\nDiagnostic (%s): %q",
		a.WorkerName, p.Status, a.Engine, firstNonEmpty(a.Machine, "hub"), a.Driver, a.Epoch, tokens, a.TaskID, a.AttemptID, cat, p.Code, p.Message)
	if p.CircuitBroken {
		msg += fmt.Sprintf("\n[CIRCUIT BROKEN: %d consecutive failures; blind retries blocked — change approach/parameters or escalate to human]", p.ConsecutiveFailures)
	}
	return msg
}

func engineTerminalKey(id string) string { return "engine-terminal/" + id }

func (m *ledgerMutation) failEngineAttempt(w Worker, p engineIncident) error {
	if !m.currentAttempt(w.AttemptID) || w.Stopped {
		return nil
	}
	if p.Category == "" {
		p.Category = classifyEngineFailure(p.Code, p.Message)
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
	if fails, err := consecutiveTaskFailuresInTx(m.tx, w.TaskID); err == nil && fails >= taskCircuitBreakerThreshold {
		p.ConsecutiveFailures = fails
		p.CircuitBroken = true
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

type engineFailureSnap struct {
	found bool
	msg   string
	code  string
}

func readEngineFailure(db *sql.DB, attemptID string) (engineFailureSnap, error) {
	var snap engineFailureSnap
	err := db.QueryRow("SELECT json_extract(payload_json,'$.message'),json_extract(payload_json,'$.code') FROM task_events WHERE scope_key=?", engineTerminalKey(attemptID)).Scan(&snap.msg, &snap.code)
	if errors.Is(err, sql.ErrNoRows) {
		return snap, nil
	}
	if err != nil {
		return snap, err
	}
	snap.found = true
	return snap, nil
}

func (w *Worker) applyEngineFailure(snap engineFailureSnap) {
	if !snap.found {
		return
	}
	w.LastError, w.ApprovalID = snap.msg, ""
	if !w.Ended && !w.Stopped {
		w.Status = "error"
		switch snap.code {
		case "open_rejected":
			w.LaunchPending, w.Ended, w.Status, w.Note = false, true, "failed", snap.msg
		case "handle_lost":
			w.Ended, w.Status, w.Note = true, "gone", snap.msg
		case "send_rejected":
			if w.FirstTurn == "queued" {
				w.FirstTurn = ""
			}
		}
	}
}

// Recover the same projection after a crash between ledger commit and worker flush.
func (w *Worker) loadEngineFailure(db *sql.DB) error {
	snap, err := readEngineFailure(db, w.AttemptID)
	if err != nil {
		return err
	}
	w.applyEngineFailure(snap)
	return nil
}

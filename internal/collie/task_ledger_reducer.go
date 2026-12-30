package collie

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// Scope keys for caller-initiated actions must include the caller's namespace
// and request ID. Report uses its wire identity (attempt ID, event ID) instead.
func (l *TaskLedger) Dispatch(key string, d DispatchContractV1) (TaskReceipt, error) {
	return l.transaction(func(tx *sql.Tx) (TaskReceipt, error) { return dispatchInTx(tx, key, d) })
}

func dispatchInTx(tx *sql.Tx, key string, d DispatchContractV1) (TaskReceipt, error) {
	c := ledgerCommand{receiptKind: dispatchAccepted, eventKind: "dispatched", taskID: d.TaskID}
	return applyLedgerTx(tx, key, c, d, func(m *ledgerMutation) error {
		if d.ContractVersion != 1 || strings.TrimSpace(d.TaskID) == "" || d.ParentTaskID == d.TaskID || strings.TrimSpace(d.ThreadID) == "" || strings.TrimSpace(d.Goal) == "" {
			return fmt.Errorf("%w: dispatch requires a v1 contract, task, thread and goal", ErrTaskTransition)
		}
		if d.ReviewOfTaskID != "" {
			if d.ReviewOfTaskID == d.TaskID {
				return ErrTaskTransition
			}
			if _, err := readTask(m.tx, d.ReviewOfTaskID); err != nil {
				return err
			}
		}
		seen := map[string]bool{}
		for _, c := range d.Acceptance {
			if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Check) == "" || seen[c.ID] {
				return fmt.Errorf("%w: invalid or duplicate acceptance criterion %q", ErrTaskTransition, c.ID)
			}
			seen[c.ID] = true
		}
		m.task = Task{DispatchContractV1: d, ScheduleState: ScheduleQueued, ReviewState: ReviewPending}
		_, err := m.tx.Exec(`WITH input(j) AS (VALUES (?))
 INSERT INTO tasks(review_of_task_id,task_id,parent_task_id,thread_id,project_id,role,contract_version,goal,scope,acceptance,permission_ceiling,schedule_state,review_state,created_at,updated_at)
 SELECT ?,?,?,?,?,?,?,?,j->'scope',j->'acceptance',j->'permission_ceiling','queued','pending',?,? FROM input`,
			string(m.payload), d.ReviewOfTaskID, d.TaskID, d.ParentTaskID, d.ThreadID, d.ProjectID, d.Role, d.ContractVersion, d.Goal, m.now, m.now)
		return err
	})
}

// StartAttempt allocates the next sequence number under the receipt write
// lock. A retry supersedes unfinished execution and retires its request cards.
func (l *TaskLedger) StartAttempt(key string, a AttemptSpec) (TaskReceipt, error) {
	c := ledgerCommand{receiptKind: dispatchAccepted, eventKind: "attempt_started", taskID: a.TaskID, attemptID: a.AttemptID}
	return l.apply(key, c, a, func(m *ledgerMutation) error {
		if a.AttemptID == "" || m.task.ScheduleState == ScheduleTerminal {
			return ErrTaskTransition
		}
		if fails, err := consecutiveTaskFailuresInTx(m.tx, a.TaskID); err != nil {
			return err
		} else if fails >= taskCircuitBreakerThreshold {
			return circuitBrokenError("task "+a.TaskID, fails)
		}
		if a.PreviousAttemptID != "" && (a.PreviousAttemptID != m.task.LatestAttemptID || m.task.ReviewState != ReviewRework || m.task.ScheduleState != ScheduleQueued) {
			return ErrTaskTransition
		}
		if m.currentAttempt(m.task.LatestAttemptID) {
			if err := m.cancelRequests(); err != nil {
				return err
			}
			if _, err := m.tx.Exec(`UPDATE task_attempts SET status='superseded',ended_at=? WHERE attempt_id=?`, m.now, m.task.LatestAttemptID); err != nil {
				return err
			}
		}
		_, err := m.tx.Exec(`INSERT INTO task_attempts(driver,handle_id,instance_epoch,rework_mode,previous_attempt_id,cwd,base_sha,attempt_id,task_id,seq,machine,engine,requested_model,actual_model,actual_effort,effort,worker_name,status,started_at)
 SELECT ?,?,?,?,?,?,NULLIF(?,''),?,?,COALESCE(MAX(seq),0)+1,?,?,?,?,?,?,?,'starting',? FROM task_attempts WHERE task_id=?`,
			firstNonEmpty(a.Driver, "legacy"), a.HandleID, epochText(a.Epoch), a.ReworkMode, a.PreviousAttemptID, a.Cwd, a.BaseSHA, a.AttemptID, a.TaskID, a.Machine, a.Engine, a.RequestedModel, a.ActualModel, a.ActualEffort, a.Effort, a.WorkerName, m.now, a.TaskID)
		if err != nil {
			return err
		}
		m.task.LatestAttemptID = a.AttemptID
		m.task.ScheduleState, m.task.ReviewState = ScheduleStarting, ReviewPending
		return nil
	})
}

func (l *TaskLedger) RecordNodeReceipt(key string, n NodeReceipt) (TaskReceipt, error) {
	c := ledgerCommand{receiptKind: nodeReceived, eventKind: "node_receipt", taskID: n.TaskID, attemptID: n.AttemptID}
	return l.apply(key, c, n, func(m *ledgerMutation) error {
		if n.AckState != "confirmed" && n.AckState != "unconfirmed" {
			return ErrTaskTransition
		}
		if !m.currentAttempt(n.AttemptID) {
			// A fast worker may report before the first-prompt ACK reaches the hub.
			// Preserve its terminal axes and attach the late evidence to that attempt.
			if n.Phase == "deliver" {
				result, err := m.tx.Exec(`UPDATE task_attempts SET ack_state=?,native_session_id=coalesce(nullif(?,''),native_session_id)
 WHERE task_id=? AND attempt_id=? AND pane_id=?`, n.AckState, n.NativeSessionID, n.TaskID, n.AttemptID, n.PaneID)
				if err != nil {
					return err
				}
				count, err := result.RowsAffected()
				if err != nil {
					return err
				}
				if count == 1 {
					m.auditOnly = true
					return nil
				}
			}
			return ErrTaskTransition
		}
		if n.Phase != "" && n.Phase != "start" && n.Phase != "deliver" {
			return ErrTaskTransition
		}
		r, err := m.tx.Exec(`UPDATE task_attempts SET ack_state=?,status=CASE WHEN ?='confirmed' THEN 'running' ELSE status END,
 handle_id=coalesce(nullif(?,''),handle_id),actual_model=coalesce(nullif(?,''),actual_model),pane_id=coalesce(nullif(?,''),pane_id),
 native_session_id=coalesce(nullif(?,''),native_session_id),instance_epoch=coalesce(nullif(?,''),instance_epoch)
 WHERE attempt_id=? AND ((ack_state!='confirmed' AND ack_state!=?) OR ?='deliver')`, n.AckState, n.AckState, n.HandleID, n.ActualModel, n.PaneID, n.NativeSessionID, n.InstanceEpoch, n.AttemptID, n.AckState, n.Phase)
		if err != nil {
			return err
		}
		count, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrTaskTransition
		}
		return m.refreshSchedule()
	})
}

// Seq orders reports within an attempt. Until acceptance or replacement,
// a worker can amend its submission, including one inferred from a native turn.
func (l *TaskLedger) Report(p ReportPayloadV1) (TaskReceipt, error) {
	wroteArtifacts := false
	receipt, err := l.transaction(func(tx *sql.Tx) (TaskReceipt, error) {
		return reportInTxTrack(tx, p, &wroteArtifacts)
	})
	if err == nil && wroteArtifacts {
		l.notifyArtifactWrite()
	}
	return receipt, err
}

// Runtime callers share one sequence allocator inside the writer transaction.
// Explicit ledger imports keep their supplied sequence and audit ordering.
func appendReportInTx(tx *sql.Tx, p ReportPayloadV1) (TaskReceipt, bool, error) {
	err := tx.QueryRow("SELECT seq FROM task_events WHERE attempt_id=? AND event_id=? AND seq>0", p.AttemptID, p.EventID).Scan(&p.Seq)
	replay := err == nil
	if err == sql.ErrNoRows {
		err = tx.QueryRow("SELECT coalesce(max(seq),0)+1 FROM task_events WHERE attempt_id=?", p.AttemptID).Scan(&p.Seq)
	}
	if err != nil {
		return TaskReceipt{}, false, err
	}
	r, err := reportInTx(tx, p)
	return r, replay, err
}

func reportInTx(tx *sql.Tx, p ReportPayloadV1) (TaskReceipt, error) {
	return reportInTxTrack(tx, p, nil)
}

func reportInTxTrack(tx *sql.Tx, p ReportPayloadV1, wroteArtifacts *bool) (TaskReceipt, error) {
	pair, err := json.Marshal([2]string{p.AttemptID, p.EventID})
	if err != nil {
		return TaskReceipt{}, err
	}
	key := "report/" + string(pair)
	c := ledgerCommand{receiptKind: reportAccepted, eventKind: "report_" + p.Kind, taskID: p.TaskID, attemptID: p.AttemptID, eventID: p.EventID, seq: p.Seq}
	blocked := p.Kind == "progress" && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(p.Summary)), "BLOCKED:")
	if blocked {
		c.requestID = "q-" + hashToken(key)
	}
	return applyLedgerTx(tx, key, c, p, func(m *ledgerMutation) error {
		if p.EventID == "" || p.Seq < 1 || (p.Kind != "progress" && p.Kind != "result") {
			return ErrTaskTransition
		}
		a, err := readAttempt(m.tx, p.AttemptID)
		if err != nil {
			return err
		}
		if a.TaskID != p.TaskID {
			return ErrTaskTransition
		}
		canAmend := p.Kind == "result" && p.AttemptID == m.task.LatestAttemptID && !strings.HasPrefix(p.EventID, "native-") &&
			(m.task.ReviewState == ReviewSubmitted || m.task.ReviewState == ReviewRework)
			// A newer explicit block may correct a provisional native inference,
		// never an explicit submission. The normal sequence check still applies.
		if blocked && p.AttemptID == m.task.LatestAttemptID && m.task.ReviewState == ReviewSubmitted && !strings.HasPrefix(p.EventID, "native-") {
			if err := tx.QueryRow(`SELECT coalesce((SELECT event_id GLOB 'native-*' FROM task_events WHERE attempt_id=? AND kind='report_result' AND audit_only=0 ORDER BY seq DESC LIMIT 1),0)`, p.AttemptID).Scan(&canAmend); err != nil {
				return err
			}
		}
		if !m.currentAttempt(p.AttemptID) && !canAmend {
			m.auditOnly = true
			return nil
		}
		var newerOrEqual bool
		if err = m.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_events WHERE attempt_id=? AND seq>=? AND audit_only=0)`, p.AttemptID, p.Seq).Scan(&newerOrEqual); err != nil {
			return err
		}
		if newerOrEqual {
			m.auditOnly = true
			return nil
		}
		if blocked {
			r := RequestSpec{TaskID: p.TaskID, AttemptID: p.AttemptID, RequestID: c.requestID, Kind: "blocked", Blocking: true, Prompt: p.Summary, DialogFingerprint: hashToken(p.Summary)}
			if err := m.insertRequest(r); err != nil {
				return err
			}
		}
		if p.Kind == "progress" {
			if !blocked && !p.Wake {
				m.notify = false
			}
			m.task.ReviewState = ReviewPending
			if _, err = m.tx.Exec(`UPDATE task_attempts SET status='running',ended_at=0 WHERE attempt_id=?`, p.AttemptID); err != nil {
				return err
			}
			if err = m.refreshSchedule(); err != nil {
				return err
			}
			if wroteArtifacts != nil && len(p.Artifacts) > 0 {
				*wroteArtifacts = true
			}
			return nil
		}
		if _, err = m.tx.Exec("UPDATE task_outbox SET status='cancelled' WHERE attempt_id=? AND event_kind='rework_send' AND status='pending'", p.AttemptID); err != nil {
			return err
		}
		if err = m.cancelRequests(); err != nil {
			return err
		}
		m.task.ScheduleState, m.task.ReviewState = ScheduleTerminal, ReviewSubmitted
		if _, err = m.tx.Exec(`UPDATE task_attempts SET status='completed',ended_at=? WHERE attempt_id=?`, m.now, p.AttemptID); err != nil {
			return err
		}
		if wroteArtifacts != nil && len(p.Artifacts) > 0 {
			*wroteArtifacts = true
		}
		return nil
	})
}

type TaskReview struct {
	ExpectedRevision int64 `json:"expected_revision,omitempty"`
	Authorized       bool  `json:"authorized,omitempty"`
	Implicit         bool  `json:"implicit,omitempty"`
	reviewer         string
	privileged       bool
	TaskID           string        `json:"task_id"`
	AttemptID        string        `json:"attempt_id"`
	Checks           []ReportCheck `json:"checks,omitempty"`
	Decision         ReviewState   `json:"decision"`
	Note             string        `json:"note,omitempty"`
}

func (l *TaskLedger) Review(key string, r TaskReview) (TaskReceipt, error) {
	c := ledgerCommand{receiptKind: reviewAccepted, eventKind: "reviewed", taskID: r.TaskID, attemptID: r.AttemptID}
	return l.apply(key, c, r, func(m *ledgerMutation) error {
		if r.AttemptID != m.task.LatestAttemptID || m.task.ReviewState != ReviewSubmitted {
			return ErrTaskTransition
		}
		if r.ExpectedRevision != 0 && r.ExpectedRevision != m.task.Revision {
			return ErrTaskTransition
		}
		if m.task.requiresAuthorization() && (!r.privileged || !r.Authorized || r.ExpectedRevision == 0 || strings.TrimSpace(r.Note) == "") {
			return fmt.Errorf("%w: high-impact review requires an authorized reviewer, revision and rationale", errNodeScope)
		}
		if len(r.Checks) > 0 || len(m.task.FailedCriteria) > 0 {
			if err := m.reviewCriteria(r); err != nil {
				return err
			}
		}
		if err := m.reviewAudit(r); err != nil {
			return err
		}
		switch r.Decision {
		case ReviewAccepted:
			m.task.ScheduleState = ScheduleTerminal
		case ReviewRework:
			m.task.ScheduleState = ScheduleQueued
		default:
			return ErrTaskTransition
		}
		m.task.ReviewState = r.Decision
		_, err := m.tx.Exec("UPDATE task_outbox SET status='cancelled' WHERE attempt_id=? AND event_kind='report_result' AND status='pending'", r.AttemptID)
		return err
	})
}

func (l *TaskLedger) TerminateTask(key, taskID string) (TaskReceipt, error) {
	c := ledgerCommand{receiptKind: reviewAccepted, eventKind: "terminated", taskID: taskID}
	return l.apply(key, c, struct {
		TaskID string `json:"task_id"`
	}{taskID}, func(m *ledgerMutation) error {
		if m.task.ScheduleState == ScheduleTerminal {
			return ErrTaskTransition
		}
		if err := m.cancelRequests(); err != nil {
			return err
		}
		if m.currentAttempt(m.task.LatestAttemptID) {
			if _, err := m.tx.Exec(`UPDATE task_attempts SET status='cancelled',ended_at=? WHERE attempt_id=?`, m.now, m.task.LatestAttemptID); err != nil {
				return err
			}
		}
		m.task.ScheduleState, m.task.ReviewState = ScheduleTerminal, ReviewPending
		return nil
	})
}

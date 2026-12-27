package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"time"
)

var (
	errNodeScope         = errors.New("attempt is outside this node's scope")
	errHumanApprovalOnly = errors.New("persistent approval is restricted to human browser sessions")
)

func runtimeHTTPError(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	var he *engineHTTPError
	switch {
	case errors.As(err, &he):
		code = he.status
	case errors.Is(err, errNodeScope), errors.Is(err, errHumanApprovalOnly):
		code = http.StatusForbidden
	case errors.Is(err, sql.ErrNoRows):
		code = 404
	case errors.Is(err, ErrTaskTransition), errors.Is(err, ErrReceiptConflict), errors.Is(err, ErrRequestVersion), errors.Is(err, ErrCircuitBroken):
		code = 409
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (sp *Super) registerDispatch(w *Worker, id spawnIdentity, model, effort string) error {
	w.Task = uniqueBrief(w.Task)
	contract := DispatchContractV1{HighImpact: id.HighImpact, TaskID: w.TaskID, ThreadID: w.Thread, Role: "worker", ContractVersion: 1, Goal: w.Task, Acceptance: uniqueCriteria(id.Acceptance), PermissionCeiling: id.PermissionCeiling, ReviewOfTaskID: id.ReviewOfTaskID}
	t, err := sp.ledger.GetTask(w.TaskID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		binding, e := sp.workerMemoryBinding(w)
		if e != nil {
			return e
		}
		contract.ProjectID = binding.ProjectID
		if id.ReviewOfTaskID != "" {
			source, err := sp.ledger.GetTask(id.ReviewOfTaskID)
			if err != nil {
				return err
			}
			contract.ProjectID = source.ProjectID
		}
		if _, err = sp.ledger.Dispatch("dispatch/"+id.RequestID, contract); err != nil {
			return err
		}
	case err != nil:
		return err
	case id.HighImpact && !t.HighImpact:
		return ErrTaskTransition
	case t.ReviewOfTaskID != id.ReviewOfTaskID:
		return fmt.Errorf("%w: review source differs from the recorded contract", ErrTaskTransition)
	case t.LatestAttemptID == "" && t.ThreadID == w.Thread && (t.Goal == w.Task || t.ReviewOfTaskID != ""):
		// An existing queued contract may have been issued before this runtime.
	case t.LatestAttemptID != w.AttemptID && (t.ReviewState != ReviewRework || t.ScheduleState != ScheduleQueued):
		return fmt.Errorf("%w: task already dispatched", ErrTaskTransition)
	}
	if t.TaskID != "" {
		contract = t.DispatchContractV1
	}
	if id.PreviousAttemptID == "" && id.ReviewOfTaskID == "" {
		// Permission ceilings and scope remain mandatory without any project
		// documents, even when optional memory injection is disabled.
		w.Task += contractContext(contract, w.Task)
	}
	_, err = sp.ledger.StartAttempt("start/"+id.RequestID, AttemptSpec{Identity: w.Identity, Driver: w.Driver, HandleID: w.HandleID, Epoch: w.Epoch, ReworkMode: w.ReworkMode, Cwd: w.Cwd, BaseSHA: firstNonEmpty(id.BaseSHA, w.WorktreeBaseSHA), PreviousAttemptID: id.PreviousAttemptID, DispatchHash: id.Hash, TaskID: w.TaskID, AttemptID: w.AttemptID, Machine: w.Machine, Engine: kinds[w.Kind], RequestedModel: model, ActualModel: w.ActualModel, ActualEffort: w.ActualEffort, Effort: effort, WorkerName: w.Name})
	return err
}

func writeQueuedSpawn(w http.ResponseWriter, r queuedSpawnReceipt) {
	writeJSON(w, http.StatusAccepted, map[string]any{
		"queued": true, "status": "queued", "task_id": r.TaskID, "machine": r.Machine, "thread": r.Thread,
		"expires_at": r.ExpiresAt.UTC().Format(time.RFC3339),
		"next":       fmt.Sprintf("collie list (queued until %s reconnects or expires)", r.Machine),
	})
}

func (s *Server) spawnReplay(out http.ResponseWriter, id spawnIdentity) bool {
	sp := s.sup
	var spec AttemptSpec
	var raw string
	err := sp.db.QueryRow("SELECT payload_json FROM task_events WHERE scope_key=?", "start/"+id.RequestID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		q, err := queuedSpawnReplay(sp.readDB(), id, nil)
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		if err != nil {
			runtimeHTTPError(out, err)
		} else {
			writeQueuedSpawn(out, q)
		}
		return true
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &spec)
	}
	if err != nil {
		runtimeHTTPError(out, err)
		return true
	}
	if spec.DispatchHash != id.Hash {
		if err := recordLedgerIncident(sp.db, "receipt_conflict", spec.TaskID, spec.AttemptID, "start/"+id.RequestID); err != nil {
			log.Printf("record spawn conflict: %v", err)
		}
		runtimeHTTPError(out, ErrReceiptConflict)
		return true
	}
	a, err := sp.ledger.GetAttempt(spec.AttemptID)
	if err != nil {
		runtimeHTTPError(out, err)
		return true
	}
	t, err := sp.ledger.GetTask(a.TaskID)
	if err != nil {
		runtimeHTTPError(out, err)
		return true
	}
	sp.mu.Lock()
	wk := sp.st.Workers[a.WorkerName]
	// No external launch occurs before the worker binding is saved.
	if (wk == nil || wk.AttemptID != a.AttemptID) && t.LatestAttemptID == a.AttemptID && a.AckState == "pending" && a.Status == "starting" {
		sp.mu.Unlock()
		return false
	}
	status := a.Status
	if a.AckState == "unconfirmed" {
		status = "unconfirmed"
	} else if a.Status == "running" {
		status = "started"
	}
	if wk != nil && wk.AttemptID == a.AttemptID && wk.Status == "failed" {
		msg := wk.Note
		sp.mu.Unlock()
		writeJSON(out, 502, map[string]string{"error": msg, "attempt_id": a.AttemptID, "task_id": a.TaskID})
		return true
	}
	sp.mu.Unlock()
	res := map[string]any{
		"worker": a.WorkerName, "thread": t.ThreadID, "status": status, "kind": a.Engine,
		"task_id": a.TaskID, "attempt_id": a.AttemptID,
		"next": fmt.Sprintf("collie show %s", a.WorkerName),
	}
	if m := firstNonEmpty(a.ActualModel, a.RequestedModel); m != "" {
		res["model"] = m
		res["actual_model"] = m
	}
	if a.ActualEffort != "" {
		res["actual_effort"] = a.ActualEffort
	}
	writeJSON(out, 202, res)
	return true
}

func (sp *Super) recordAttemptAck(w *Worker, phase, state, pane, session string) error {
	_, err := sp.ledger.RecordNodeReceipt("ack/"+w.AttemptID+"/"+phase+"/"+state, NodeReceipt{HandleID: w.HandleID, InstanceEpoch: epochText(w.Epoch), Phase: phase, TaskID: w.TaskID, AttemptID: w.AttemptID, AckState: state, PaneID: pane, NativeSessionID: session})
	return err
}

func (sp *Super) confirmBriefLocked(w *Worker, pane, session string) error {
	if err := sp.recordAttemptAck(w, "deliver", "confirmed", pane, session); err != nil {
		return err
	}
	if err := sp.acknowledgeMemory("brief/"+w.AttemptID, workerMemorySession(*w)); err != nil {
		return err
	}
	w.DeliveryPending = false
	if w.FirstTurn == "queued" {
		w.FirstTurn = "delivered"
		if w.LastError == "" {
			sp.workerAskedAt[w.Name] = time.Now()
		}
	}
	sp.markWorkerDirtyLocked(w.Name)
	for _, t := range sp.st.Triggers {
		if t.Key == "brief/"+w.AttemptID && t.Status == "queued" {
			t.Status = "delivered"
			t.Targets = nil
			sp.markTriggerDirtyLocked(t.ID)
			break
		}
	}
	return nil
}

// A pre-ledger worker, or a follow-up to an already submitted task, keeps
// its native conversation. Binding it never executes a launch operation.
func (sp *Super) prepareExistingSessionBind(w Worker, goal, key string) (Worker, error) {
	id := spawnIdentity{RequestID: key}
	bound := w
	bound.ReworkMode, bound.ReviewOfTaskID = "", ""
	bound.Task = firstNonEmpty(goal, w.Name)
	bound.Thread = firstNonEmpty(w.Thread, mainThread)
	bound.TaskID = "t-" + hashToken(key)
	bound.AttemptID = id.attempt()
	if err := sp.registerDispatch(&bound, id, w.Model, w.Effort); err != nil {
		return Worker{}, err
	}
	if structuredDriver(w.Driver) || w.PaneID != "" {
		if err := sp.recordAttemptAck(&bound, "start", "confirmed", w.PaneID, w.Session); err != nil {
			return Worker{}, err
		}
	}
	return bound, nil
}

func (sp *Super) applyExistingSessionBindLocked(w *Worker, bound Worker) {
	w.TaskID, w.AttemptID, w.ApprovalID = bound.TaskID, bound.AttemptID, ""
	if structuredDriver(w.Driver) {
		// The new attempt shares a conversation, but owns its own report.
		w.FirstTurn, w.LastReport, w.ReportAt = "", "", time.Time{}
		w.LastError, w.Status = "", "idle"
		w.missedSnapshots = 0
	}
	w.Artifacts = nil
	w.ReworkMode, w.ReviewOfTaskID = "", ""
	w.DeliveryPending = false
	sp.markWorkerDirtyLocked(w.Name)
}

func (sp *Super) bindExistingSessionLocked(w *Worker, goal, key string) error {
	ref := sp.workerRefLocked(w)
	snap := *w
	sp.mu.Unlock()
	bound, err := sp.prepareExistingSessionBind(snap, goal, key)
	sp.mu.Lock()
	if err != nil {
		return err
	}
	if sp.workerMatchesRefLocked(ref) != w || w.AttemptID != snap.AttemptID || w.Ended || w.Stopped || sp.workerStoppingLocked(w) {
		return ErrTaskTransition
	}
	sp.applyExistingSessionBindLocked(w, bound)
	ref = sp.workerRefLocked(w)
	if err := sp.saveLocked(); err != nil {
		return err
	}
	if sp.workerMatchesRefLocked(ref) != w || w.AttemptID != bound.AttemptID || w.Stopped || w.Ended {
		return ErrTaskTransition
	}
	return nil
}

func (sp *Super) terminateWorkerLocked(w *Worker) error {
	if w.AttemptID == "" {
		return nil
	}
	t, err := sp.ledger.GetTask(w.TaskID)
	if err != nil {
		return err
	}
	if t.LatestAttemptID == w.AttemptID && t.ScheduleState != ScheduleTerminal && t.ScheduleState != ScheduleQueued {
		_, err = sp.ledger.TerminateTask("exit/"+w.AttemptID, w.TaskID)
	}
	return err
}

// autoAcceptOnStopLocked implicitly accepts routine tasks without structured
// acceptance criteria or explicit review/authorization requirements when
// stopped normally after submitting a result.
func (sp *Super) autoAcceptOnStopLocked(w *Worker) error {
	if w.AttemptID == "" || sp.ledger == nil {
		return nil
	}
	t, err := sp.ledger.GetTask(w.TaskID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if t.LatestAttemptID != w.AttemptID || t.ScheduleState != ScheduleTerminal || t.ReviewState != ReviewSubmitted {
		return nil
	}
	if len(t.Acceptance) > 0 || t.requiresAuthorization() || t.ReviewOfTaskID != "" || len(t.FailedCriteria) > 0 {
		return nil
	}
	_, err = sp.ledger.Review("auto-accept/"+w.AttemptID, TaskReview{
		TaskID:    t.TaskID,
		AttemptID: w.AttemptID,
		Decision:  ReviewAccepted,
		Note:      "无结构化标准自动结单",
		Implicit:  true,
		reviewer:  "stop-auto",
	})
	if errors.Is(err, ErrTaskTransition) {
		return nil
	}
	return err
}

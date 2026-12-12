package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"time"
)

var errNodeScope = errors.New("attempt is outside this node's scope")

func runtimeHTTPError(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	var he *engineHTTPError
	switch {
	case errors.As(err, &he):
		code = he.status
	case errors.Is(err, errNodeScope):
		code = http.StatusForbidden
	case errors.Is(err, sql.ErrNoRows):
		code = 404
	case errors.Is(err, ErrTaskTransition), errors.Is(err, ErrReceiptConflict), errors.Is(err, ErrRequestVersion):
		code = 409
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (sp *Super) registerDispatch(w *Worker, id spawnIdentity, model, effort string) error {
	w.Task = uniqueBrief(w.Task)
	contract := DispatchContractV1{HighImpact: id.HighImpact, TaskID: w.TaskID, ThreadID: w.Thread, Role: "worker", ContractVersion: 1, Goal: w.Task, Acceptance: uniqueCriteria(id.Acceptance), ReviewOfTaskID: id.ReviewOfTaskID}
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
	_, err = sp.ledger.StartAttempt("start/"+id.RequestID, AttemptSpec{Identity: w.Identity, Driver: w.Driver, HandleID: w.HandleID, Epoch: w.Epoch, ReworkMode: w.ReworkMode, Cwd: w.Cwd, PreviousAttemptID: id.PreviousAttemptID, DispatchHash: id.Hash, TaskID: w.TaskID, AttemptID: w.AttemptID, Machine: w.Machine, Engine: kinds[w.Kind], RequestedModel: model, Effort: effort, WorkerName: w.Name})
	return err
}

func (s *Server) spawnReplay(out http.ResponseWriter, id spawnIdentity) bool {
	sp := s.sup
	var spec AttemptSpec
	var raw string
	err := sp.db.QueryRow("SELECT payload_json FROM task_events WHERE scope_key=?", "start/"+id.RequestID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false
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
	writeJSON(out, 202, map[string]any{"identity": spec.Identity, "worker": a.WorkerName, "thread": t.ThreadID, "status": status, "kind": a.Engine, "task_id": a.TaskID, "attempt_id": a.AttemptID})
	return true
}

func (sp *Super) recordAttemptAck(w *Worker, phase, state, pane, session string) error {
	_, err := sp.ledger.RecordNodeReceipt("ack/"+w.AttemptID+"/"+phase+"/"+state, NodeReceipt{HandleID: w.HandleID, InstanceEpoch: epochText(w.Epoch), Phase: phase, TaskID: w.TaskID, AttemptID: w.AttemptID, AckState: state, PaneID: pane, NativeSessionID: session})
	return err
}

func (sp *Super) finishWorkerLaunchLocked(w *Worker, v attemptReply, opErr error, previousSession string) error {
	if sp.st.Workers[w.Name] != w || !w.LaunchPending || w.Stopped || w.Ended {
		return nil
	}
	if opErr != nil || v.State == "unconfirmed" {
		if err := sp.recordAttemptAck(w, "start", "unconfirmed", "", ""); err != nil {
			return err
		}
		w.Status = "unconfirmed"
		sp.markWorkerDirtyLocked(w.Name)
		return nil
	}
	w.PaneID, w.WorkspaceID = v.Pane, v.Workspace
	sp.markKVDirtyLocked("worker_starts")
	sp.markWorkerDirtyLocked(w.Name)
	if v.State == "rejected" {
		err := error(v.Failure)
		if v.Failure == nil {
			err = errors.New("worker launch rejected")
		}
		w.LaunchPending = false
		w.Status, w.Ended, w.Note = "failed", true, err.Error()
		if w.Session == "" {
			w.Session = previousSession
		}
		if _, e := sp.ledger.TerminateTask("launch-rejected/"+w.AttemptID, w.TaskID); e != nil {
			return e
		}
		sp.st.recordWorkerStart(w, "failed", w.Note)
		sp.addEntryLocked("event", w.Thread, w.Name+" 启动失败："+w.Note, w.Name, "error")
		return err
	}
	if v.State != "confirmed" || v.Pane == "" {
		w.LaunchPending = true
		return ErrTaskTransition
	}
	if w.ReworkMode == "resume" && w.Session != "" && v.Session != "" && w.Session != v.Session {
		task, e := sp.ledger.GetTask(w.TaskID)
		if e != nil {
			return e
		}
		attempt, e := sp.ledger.GetAttempt(w.AttemptID)
		if e != nil {
			return e
		}
		handoff, e := sp.ledger.handoffBrief(task, attempt.PreviousAttemptID, w.Task)
		if e != nil {
			return e
		}
		if _, e = sp.db.Exec("UPDATE task_attempts SET rework_mode='handoff' WHERE attempt_id=?", w.AttemptID); e != nil {
			return e
		}
		w.Task, w.ReworkMode = handoff, "handoff"
	}
	if err := sp.recordAttemptAck(w, "start", "confirmed", v.Pane, v.Session); err != nil {
		w.LaunchPending = true
		return err
	}
	w.LaunchPending = false
	if v.Session != "" {
		w.Session = v.Session
	}
	w.Status = "waiting"
	sp.st.recordWorkerStart(w, "started", "")
	if v.Failure != nil {
		w.Status = "blocked"
		sp.st.recordWorkerStart(w, "blocked", v.Failure.Error())
	}
	sp.s.herdr.Remember(v.Pane, w.Name)
	if w.Run != nil {
		sp.s.herdr.RememberRun(v.Pane, w.Run[0], w.Run[1])
	}
	if w.SpawnedFresh {
		sp.s.markCollieWorkerSession(w.Kind, w.Machine, w.Session, "p:"+v.Pane)
	}
	sp.ingestLocked("system", w.Thread, routerName, w.brief(), "brief/"+w.AttemptID, w.Name, w.Name)
	return nil
}

// Query reservations on their original owner after a tunnel or hub restart.
// A missing receipt is ambiguous and never authorizes another launch.
func (sp *Super) reconcileLaunches(ctx context.Context) {
	sp.mu.Lock()
	var pending []Worker
	for _, w := range sp.st.Workers {
		if w.usesWorkerPane() && (w.LaunchPending || w.DeliveryPending) && !w.Ended && !w.Stopped {
			pending = append(pending, *w)
		}
	}
	sp.mu.Unlock()
	for _, w := range pending {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		if w.DeliveryPending {
			v, err := sp.workerOperation(c, w, "deliver", nil)
			cancel()
			if err == nil && (v.State == "confirmed" || v.State == "rejected") {
				sp.mu.Lock()
				if cur := sp.st.Workers[w.Name]; cur != nil && cur.AttemptID == w.AttemptID && cur.DeliveryPending {
					var err error
					if v.State == "rejected" {
						err = sp.rejectBriefLocked(cur, v)
					} else {
						err = sp.confirmBriefLocked(cur, v)
					}
					if err != nil {
						log.Printf("reconcile brief %s: %v", w.AttemptID, err)
					}
				}
				sp.mu.Unlock()
			}
			continue
		}
		v, err := sp.workerOperation(c, w, "start", nil)
		cancel()
		if err != nil || v.State == "unconfirmed" {
			continue
		}
		sp.mu.Lock()
		if cur := sp.st.Workers[w.Name]; cur != nil && cur.AttemptID == w.AttemptID {
			if err := sp.finishWorkerLaunchLocked(cur, v, nil, w.Session); err != nil {
				log.Printf("reconcile launch %s: %v", w.AttemptID, err)
			}
		}
		sp.mu.Unlock()
	}
}

func (sp *Super) deliverBrief(ctx context.Context, w Worker, text string) error {
	cmd := attemptCommand{TaskID: w.TaskID, AttemptID: w.AttemptID, Name: w.Name, Engine: kinds[w.Kind], Pane: w.PaneID, Text: text}
	// The payload stays identical if the native session first appears on reconnect.
	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || cur.Ended || cur.Stopped || cur.DeliveryPending {
		sp.mu.Unlock()
		return ErrTaskTransition
	}
	cur.DeliveryPending = true
	sp.markWorkerDirtyLocked(w.Name)
	if err := sp.saveLocked(); err != nil {
		cur.DeliveryPending = false
		sp.mu.Unlock()
		return err
	}
	sp.mu.Unlock()
	v, err := sp.workerOperation(ctx, w, "deliver", &cmd)
	if err == nil && v.Failure != nil && (v.Failure.Code == "agent_not_ready" || v.Failure.Code == "agent_blocked" || v.Failure.Code == "agent_not_found") {
		sp.mu.Lock()
		cur.DeliveryPending = false
		sp.markWorkerDirtyLocked(w.Name)
		sp.mu.Unlock()
		return v.Failure
	}
	if err == nil && v.State == "rejected" {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.rejectBriefLocked(cur, v)
	}
	if err != nil || v.State != "confirmed" {
		if e := sp.recordAttemptAck(&w, "deliver", "unconfirmed", w.PaneID, ""); e != nil {
			return e
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("delivery %s is %s", w.AttemptID, v.State)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.confirmBriefLocked(cur, v)
}

func (sp *Super) confirmBriefLocked(w *Worker, v attemptReply) error {
	if err := sp.recordAttemptAck(w, "deliver", "confirmed", v.Pane, v.Session); err != nil {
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
func (sp *Super) bindExistingSessionLocked(w *Worker, goal, key string) error {
	id := spawnIdentity{RequestID: key}
	bound := *w
	bound.ReworkMode, bound.ReviewOfTaskID = "", ""
	bound.Task = firstNonEmpty(goal, w.Name)
	bound.Thread = firstNonEmpty(w.Thread, mainThread)
	bound.TaskID = "t-" + hashToken(key)
	bound.AttemptID = id.attempt()
	if err := sp.registerDispatch(&bound, id, w.Model, w.Effort); err != nil {
		return err
	}
	if structuredDriver(w.Driver) || w.PaneID != "" {
		if err := sp.recordAttemptAck(&bound, "start", "confirmed", w.PaneID, w.Session); err != nil {
			return err
		}
	}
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
	return sp.saveLocked()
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

func (sp *Super) rejectBriefLocked(w *Worker, v attemptReply) error {
	if w.AttemptID != v.AttemptID {
		return ErrTaskTransition
	}
	if err := sp.terminateWorkerLocked(w); err != nil {
		return err
	}
	w.DeliveryPending, w.FirstTurn, w.Status = false, "", "error"
	w.LastError = "initial delivery rejected"
	if v.Failure != nil {
		w.LastError = v.Failure.Error()
	}
	sp.markWorkerDirtyLocked(w.Name)
	sp.ingestLocked("worker", w.Thread, w.Name, w.LastError, "delivery-rejected/"+w.AttemptID, routerName, w.Name)
	return errors.New(w.LastError)
}

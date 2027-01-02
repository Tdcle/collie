package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

type reportSource struct{ machine, pane string }

type reportOptions struct {
	Progress bool
	Wake     bool
}

func (sp *Super) reportWorker(source reportSource, name, text, taskID, attemptID, eventID string, artifacts ...ReportArtifact) (TaskReceipt, error) {
	return sp.reportWorkerWithOptions(source, name, text, taskID, attemptID, eventID, reportOptions{}, artifacts...)
}

func (sp *Super) reportWorkerWithOptions(source reportSource, name, text, taskID, attemptID, eventID string, opts reportOptions, artifacts ...ReportArtifact) (TaskReceipt, error) {
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	var receipt TaskReceipt
	if attemptID == "" && taskID != "" {
		t, err := sp.ledger.GetTask(taskID)
		if err != nil {
			return receipt, err
		}
		attemptID = t.LatestAttemptID
	}
	var ref workerRef
	if name != "" || attemptID == "" {
		var err error
		ref, err = sp.reportWorkerRef(source, name, attemptID == "")
		if err != nil {
			return receipt, err
		}
	}
	if attemptID == "" {
		attemptID = ref.AttemptID
	}
	a, err := sp.ledger.GetAttempt(attemptID)
	if err != nil {
		return receipt, err
	}
	if !structuredDriver(a.Driver) && engineDriverName(a.Engine) != "" {
		return receipt, ErrTaskTransition
	}
	if source.machine != "" && (a.Machine != source.machine || (source.pane != "" && a.PaneID != "" && a.PaneID != source.pane)) {
		return receipt, errNodeScope
	}
	if (taskID != "" && a.TaskID != taskID) || (name != "" && a.WorkerName != name) {
		return receipt, ErrTaskTransition
	}
	if name == "" {
		ref, err = sp.reportWorkerRef(source, a.WorkerName, false)
		if err != nil {
			return receipt, err
		}
	}
	receipt, err = sp.recordReportWithOptions(ref, a, text, eventID, opts, artifacts...)
	if err == nil && !opts.Progress {
		sp.invalidateWorkerGitCache(a.Machine, a.Cwd, "", "")
	}
	if err == nil && !opts.Progress && !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(text)), "BLOCKED:") && a.Cwd != "" {
		snap := sp.probeGitSnapshot(context.Background(), a.Machine, a.Cwd)
		if snap.HeadSHA != "" || snap.DiffHash != "" {
			_ = sp.ledger.RecordAttemptGitAnchor(a.AttemptID, snap.HeadSHA, snap.DiffHash)
		}
	}
	return receipt, err
}

func (sp *Super) reportWorkerRef(source reportSource, name string, bind bool) (workerRef, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w := sp.st.Workers[name]
	if w != nil && w.historicalPTY {
		return workerRef{}, ErrTaskTransition
	}
	if bind {
		if w == nil {
			return workerRef{}, fmt.Errorf("unknown worker %s: %w", name, sql.ErrNoRows)
		}
		if source.machine != "" && w.Machine != source.machine {
			return workerRef{}, errNodeScope
		}
		if w.AttemptID == "" {
			key := "legacy/" + hashToken(w.Name+"/"+w.Machine+"/"+w.CreatedAt.UTC().Format(time.RFC3339Nano))
			if err := sp.bindExistingSessionLocked(w, w.Task, key); err != nil {
				return workerRef{}, err
			}
		}
	}
	return sp.workerRefLocked(w), nil
}

func (sp *Super) recordReport(ref workerRef, a TaskAttempt, text, eventID string, artifacts ...ReportArtifact) (TaskReceipt, error) {
	return sp.recordReportWithOptions(ref, a, text, eventID, reportOptions{}, artifacts...)
}

func (sp *Super) recordReportWithOptions(ref workerRef, a TaskAttempt, text, eventID string, opts reportOptions, artifacts ...ReportArtifact) (TaskReceipt, error) {
	if eventID == "" {
		eventID = uuid4()
	}
	kind := "result"
	wake := false
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(text)), "BLOCKED:") {
		kind = "progress"
		wake = true
	} else if opts.Progress {
		kind = "progress"
		wake = opts.Wake
	}
	p := ReportPayloadV1{TaskID: a.TaskID, AttemptID: a.AttemptID, EventID: eventID, Kind: kind, Summary: text, Wake: wake, Artifacts: artifacts}
	var replay bool
	r, err := sp.ledger.transaction(func(tx *sql.Tx) (TaskReceipt, error) {
		var receipt TaskReceipt
		var err error
		receipt, replay, err = appendReportInTx(tx, p)
		return receipt, err
	})
	if err != nil || replay {
		return r, err
	}
	var result struct {
		AuditOnly bool `json:"audit_only"`
	}
	if err := json.Unmarshal(r.ResponseJSON, &result); err != nil {
		return r, err
	}
	if !result.AuditOnly {
		if len(artifacts) > 0 {
			sp.bumpNotebookRev()
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if w := sp.workerMatchesRefLocked(ref); w != nil && w.AttemptID == a.AttemptID && !w.Ended && !w.Stopped {
			w.addReportArtifacts(artifacts)
			sp.noteReportLocked(w, text)
		}
	}
	return r, nil
}

func (w *Worker) addReportArtifacts(artifacts []ReportArtifact) {
	if len(artifacts) == 0 {
		return
	}
	seen := make(map[string]bool, len(w.Artifacts))
	for _, a := range w.Artifacts {
		seen[a.URI] = true
	}
	for _, a := range artifacts {
		if a.URI != "" && !seen[a.URI] {
			w.Artifacts = append(w.Artifacts, a)
			seen[a.URI] = true
		}
	}
}

// Rebuild the projection from committed reports when loading a worker. This
// also covers older worker rows and a restart before the worker was flushed.
func (w *Worker) loadReports(db *sql.DB) error {
	if w.AttemptID == "" {
		return nil
	}
	if structuredDriver(w.Driver) {
		if err := w.loadEngineFailure(db); err != nil {
			return err
		}
		var summary string
		var at int64
		err := db.QueryRow(`SELECT json_extract(payload_json,'$.summary'),created_at FROM task_events
 WHERE attempt_id=? AND audit_only=0 AND seq>0 ORDER BY seq DESC LIMIT 1`, w.AttemptID).Scan(&summary, &at)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			w.FirstTurn, w.LastReport = "reported", summary
			if w.ReportAt.UnixMilli() != at {
				w.ReportAt = time.UnixMilli(at)
			}
		}
	}
	w.Artifacts = nil
	return loadRows(db, `SELECT json_extract(payload_json,'$.artifacts') FROM task_events
 WHERE attempt_id=? AND audit_only=0 AND kind IN ('report_result','report_progress')
 AND json_array_length(payload_json,'$.artifacts')>0 ORDER BY seq`, func(batch *[]ReportArtifact) {
		w.addReportArtifacts(*batch)
	}, w.AttemptID)
}

func (s *Server) reviewTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ExpectedRevision int64         `json:"expected_revision"`
		Authorized       bool          `json:"authorized"`
		TaskID           string        `json:"task_id"`
		Checks           []ReportCheck `json:"checks"`
		Note             string        `json:"note"`
		AttemptID        string        `json:"attempt_id"`
		RequestID        string        `json:"request_id"`
		ResetWorktree    bool          `json:"reset_worktree,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	decision := map[string]ReviewState{"accept": ReviewAccepted, "rework": ReviewRework}[r.PathValue("decision")]
	target := r.PathValue("task")
	targeted := r.URL.Path == "/api/super/ledger/rework"
	if targeted {
		target, decision = body.TaskID, ReviewRework
		if len(body.Checks) == 0 {
			runtimeHTTPError(w, fmt.Errorf("checks are required for targeted rework"))
			return
		}
	}
	if decision == "" {
		http.NotFound(w, r)
		return
	}
	sp := s.sup
	master, d := s.identity(r)
	reviewer := "hub"
	if d != nil {
		reviewer = d.Kind + "/" + d.ID
	}
	privileged := ownerIdentity(master, d) || d != nil && d.Kind == "machine" && s.activeRouterGrant(d.ID, "router/cli/", r.Header.Get("X-Collie-Router-CLI"))
	if !privileged && (body.Authorized || d == nil) {
		runtimeHTTPError(w, errNodeScope)
		return
	}
	if !privileged {
		// Nodes may review their own attempt or a task expressly assigned
		// to a reviewer on this node. Check before consuming a review receipt.
		var allowed bool
		err := sp.readDB().QueryRowContext(r.Context(), `SELECT EXISTS (
 SELECT 1 FROM task_attempts a WHERE a.attempt_id=?1 AND a.task_id=?2 AND
 (a.machine=?3 OR EXISTS (SELECT 1 FROM tasks t JOIN task_attempts reviewer ON reviewer.attempt_id=t.latest_attempt_id
 WHERE t.review_of_task_id=a.task_id AND reviewer.machine=?3 AND reviewer.ended_at=0)))`, body.AttemptID, target, d.ID).Scan(&allowed)
		if err != nil {
			runtimeHTTPError(w, err)
			return
		}
		if !allowed {
			runtimeHTTPError(w, errNodeScope)
			return
		}
	}
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	if body.ResetWorktree {
		if decision != ReviewRework {
			runtimeHTTPError(w, errors.New("--reset-worktree is only allowed for rework"))
			return
		}
		if err := sp.resetExclusiveWorktreeForAttempt(r.Context(), target, body.AttemptID); err != nil {
			runtimeHTTPError(w, err)
			return
		}
	}
	id := body.RequestID
	if id == "" {
		id = body.AttemptID + "/" + string(decision)
		if len(body.Checks) > 0 {
			var seq int
			if err := sp.readDB().QueryRow("SELECT coalesce(max(seq),0) FROM task_events WHERE attempt_id=? AND kind='report_result' AND audit_only=0", body.AttemptID).Scan(&seq); err != nil {
				runtimeHTTPError(w, err)
				return
			}
			id = fmt.Sprintf("%s/submission/%d", id, seq)
		}
	}
	receipt, err := sp.ledger.Review("review/"+id, TaskReview{Authorized: body.Authorized, ExpectedRevision: body.ExpectedRevision, reviewer: reviewer, privileged: privileged, TaskID: target, AttemptID: body.AttemptID, Decision: decision, Checks: body.Checks, Note: body.Note})
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	var gitAnchorInfo *GitAnchorStatus
	if a, aerr := sp.ledger.GetAttempt(body.AttemptID); aerr == nil {
		if decision == ReviewAccepted && a.HeadSHA == "" && a.Cwd != "" {
			if snap := sp.probeGitSnapshot(r.Context(), a.Machine, a.Cwd); snap.HeadSHA != "" || snap.DiffHash != "" {
				_ = sp.ledger.RecordAttemptGitAnchor(a.AttemptID, snap.HeadSHA, snap.DiffHash)
				a.HeadSHA, a.DiffHash = snap.HeadSHA, snap.DiffHash
			}
		}
		gitAnchorInfo = sp.inspectAttemptGitAnchor(r.Context(), a)
	}
	if decision == ReviewRework && len(body.Checks) > 0 {
		sp.spawnMu.Lock()
		delivery, e := sp.continueRework(receipt)
		sp.spawnMu.Unlock()
		if e != nil {
			runtimeHTTPError(w, e)
			return
		}
		writeJSON(w, 200, struct {
			TaskReceipt
			Delivery  reworkDelivery   `json:"delivery"`
			GitAnchor *GitAnchorStatus `json:"git_anchor,omitempty"`
		}{receipt, delivery, gitAnchorInfo})
		return
	}
	if gitAnchorInfo != nil {
		writeJSON(w, 200, struct {
			TaskReceipt
			GitAnchor *GitAnchorStatus `json:"git_anchor,omitempty"`
		}{receipt, gitAnchorInfo})
		return
	}
	writeJSON(w, 200, receipt)
}

// Resolving from a card always carries the version it rendered. A second
// click is a conflict even if it repeats the first answer verbatim.
func (s *Server) decideRequest(w http.ResponseWriter, r *http.Request) {
	var body RequestDecision
	if !decode(w, r, &body) {
		return
	}
	body.RequestID = r.PathValue("id")
	body.DeliverAnswer = false
	sp := s.sup
	if r.PathValue("action") == "resolve" && body.ResolvedBy != "worker" {
		card, err := sp.ledger.GetRequest(body.RequestID)
		if err != nil {
			runtimeHTTPError(w, err)
			return
		}
		if card.TaskID != body.TaskID || card.AttemptID != body.AttemptID || card.Version != body.Version || card.Status != "open" {
			runtimeHTTPError(w, ErrRequestVersion)
			return
		}
		a, err := sp.ledger.GetAttempt(card.AttemptID)
		if err != nil {
			runtimeHTTPError(w, err)
			return
		}
		s.answerWorker(w, r, workerAnswer{Worker: a.WorkerName, Choice: body.Resolution, RequestID: body.RequestID, Version: body.Version}, firstNonEmpty(body.ResolvedBy, "human"))
		return
	}
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	var receipt TaskReceipt
	var err error
	switch r.PathValue("action") {
	case "resolve":
		receipt, err = sp.ledger.ResolveTaskRequest("resolve/"+uuid4(), body)
	case "cancel":
		receipt, err = sp.ledger.CancelTaskRequest("cancel/"+uuid4(), body)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, receipt)
}

func requestDecision(r TaskRequest, by, answer string) RequestDecision {
	return RequestDecision{TaskID: r.TaskID, AttemptID: r.AttemptID, RequestID: r.RequestID, Version: r.Version, ResolvedBy: by, Resolution: answer}
}

func (sp *Super) answerTextLocked(q TaskRequest, by, text string) (TaskReceipt, error) {
	if strings.TrimSpace(text) == "" {
		return TaskReceipt{}, fmt.Errorf("empty answer")
	}
	d := requestDecision(q, by, text)
	d.DeliverAnswer = true
	return sp.ledger.ResolveTaskRequest("answer/"+uuid4(), d)
}

func (sp *Super) closeOpenQuestions(w *Worker, reply string, failBusy bool) (bool, error) {
	if w.AttemptID == "" {
		return false, nil
	}
	var count int
	var id string
	err := sp.readDB().QueryRow("SELECT count(*),coalesce(min(request_id),'') FROM task_requests WHERE attempt_id=? AND native_request_id='' AND kind IN ('blocked','question') AND status='open'", w.AttemptID).Scan(&count, &id)
	if err != nil || count != 1 {
		return false, err
	}
	if failBusy {
		return false, fmt.Errorf("worker %s has an open question", w.Name)
	}
	req, err := sp.ledger.GetRequest(id)
	if err != nil {
		return false, err
	}
	_, err = sp.ledger.ResolveTaskRequest("answered/"+id, requestDecision(req, "router", reply))
	return true, err
}

const nonActionableOutboxWhere = `status='pending' AND event_kind NOT IN ('attempt_attention','attempt_failed','attempt_interrupted','report_result','report_progress','request_opened','request_resolved','rework_send')`

func (sp *Super) ackNonActionableOutbox() error {
	if sp == nil || sp.ledger == nil || sp.db == nil {
		return nil
	}
	if rdb := sp.readDB(); rdb != nil {
		var has bool
		if err := rdb.QueryRow("SELECT EXISTS(SELECT 1 FROM task_outbox WHERE " + nonActionableOutboxWhere + ")").Scan(&has); err != nil {
			return err
		}
		if !has {
			return nil
		}
	}
	// Lifecycle receipts feed the ledger view. Keep actionable events pending until their receiver accepts them.
	_, err := sp.db.Exec("UPDATE task_outbox SET status='delivered',delivered_at=? WHERE "+nonActionableOutboxWhere, time.Now().UnixMilli())
	return err
}

// Project durable wakes into the existing scheduler. They remain pending until
// the router accepts the prompt, so resolving a card also invalidates a trigger
// that was projected during an earlier tick while the router was offline.
func (sp *Super) projectOutboxLocked() error {
	if err := sp.ackNonActionableOutbox(); err != nil {
		return err
	}
	ignored, err := sp.projectOutboxOnlyLocked()
	if err != nil {
		return err
	}
	if len(ignored) > 0 {
		return sp.recordWake(ignored, "ignored")
	}
	return nil
}

func (sp *Super) projectOutboxOnlyLocked() ([]*Trigger, error) {
	if sp.ledger == nil {
		return nil, nil
	}
	items, err := sp.ledger.PendingOutbox(1024)
	if err != nil {
		return nil, err
	}
	pending := map[string]bool{}
	for _, item := range items {
		pending[item.OutboxID] = true
	}
	known := map[string]bool{}
	for _, t := range sp.st.Triggers {
		if t.OutboxID != "" {
			known[t.OutboxID] = true
			if t.Status == "queued" && !pending[t.OutboxID] {
				status, err := sp.wakeStatus(t.OutboxID)
				if err != nil {
					return nil, err
				}
				if status != "pending" {
					t.Status = status
					t.Targets = nil
					sp.markTriggerDirtyLocked(t.ID)
				}
			}
		}
	}
	var ignored []*Trigger
	for _, item := range items {
		if known[item.OutboxID] {
			continue
		}
		a, err := sp.ledger.GetAttempt(item.AttemptID)
		if err != nil {
			return ignored, err
		}
		if item.EventKind == "rework_send" {
			var d struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(item.PayloadJSON, &d); err != nil {
				return ignored, err
			}
			t := sp.ingestLocked("router", item.ThreadID, routerName, d.Text, "", a.WorkerName, a.WorkerName)
			t.Key, t.OutboxID, t.AttemptID = item.OutboxID, item.OutboxID, a.AttemptID
			continue
		}
		if item.EventKind == "request_resolved" {
			var d RequestDecision
			if err := json.Unmarshal(item.PayloadJSON, &d); err != nil {
				return ignored, err
			}
			t := sp.ingestLocked("router", item.ThreadID, d.ResolvedBy, d.Resolution, "", a.WorkerName, a.WorkerName)
			t.OutboxID, t.AttemptID = item.OutboxID, a.AttemptID
			continue
		}
		var msg string
		switch item.EventKind {
		case "attempt_attention":
			var p struct{ Summary string }
			if err := json.Unmarshal(item.PayloadJSON, &p); err != nil {
				return ignored, err
			}
			msg = p.Summary + "。请先核实状态，不要自动重派或中止。"
		case "attempt_failed", "attempt_interrupted":
			var p engineIncident
			if err := json.Unmarshal(item.PayloadJSON, &p); err != nil {
				return ignored, err
			}
			msg = p.routerMessage(a)
			if w := sp.st.Workers[a.WorkerName]; w != nil && w.AttemptID == a.AttemptID {
				// A restart can recover a terminal worker and its still-queued
				// follow-ups before the first scheduler pass clears them.
				sp.noteFailedFollowupsLocked(w)
				msg += w.UndeliveredFollowups
			}
		case "request_opened":
			req, err := sp.ledger.GetRequest(item.RequestID)
			if err != nil {
				return ignored, err
			}
			msg = fmt.Sprintf("worker %s is BLOCKED: %s", a.WorkerName, req.Prompt)
		default:
			var p ReportPayloadV1
			if err := json.Unmarshal(item.PayloadJSON, &p); err != nil {
				return ignored, err
			}
			msg = fmt.Sprintf("report from %s:\n%s", a.WorkerName, p.Summary)
		}
		if item.RequestID != "" {
			msg += fmt.Sprintf("\nAnswer with collie answer --request-id %s --version 1 %s <choice>", item.RequestID, a.WorkerName)
		}
		if item.EventKind == "report_result" {
			msg += fmt.Sprintf("\nReview task %s attempt %s", item.TaskID, item.AttemptID)
		}
		t := sp.ingestLocked("worker", item.ThreadID, a.WorkerName, msg, "", routerName, a.WorkerName)
		t.OutboxID, t.MemoryTask, t.SourceAttemptID = item.OutboxID, item.TaskID, a.AttemptID
		if t.Status == "ignored" {
			ignored = append(ignored, t)
		}
	}
	return ignored, nil
}

func (sp *Super) pendingWakes(list []*Trigger) []*Trigger {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	out := make([]*Trigger, 0, len(list))
	seen := map[string]bool{}
	for _, t := range list {
		if t.OutboxID != "" {
			if seen[t.OutboxID] {
				continue
			}
			seen[t.OutboxID] = true
			status, err := sp.wakeStatus(t.OutboxID)
			if err != nil {
				log.Printf("outbox: %v", err)
				continue
			}
			if status != "pending" {
				t.Status = status
				t.Targets = nil
				sp.markTriggerDirtyLocked(t.ID)
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

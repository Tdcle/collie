package collie

import (
	"fmt"
	"strings"
)

// Cursor position can change while the same dialog is on screen.
func approvalPrompt(a Approval) string {
	parts := []string{a.Title, a.Question}
	for _, c := range a.Choices {
		parts = append(parts, c.Label)
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// Called under requestMu and mu after reading the worker's own pane. A closed
// dialog remains bound until it disappears, so a slow redraw cannot reopen it.
func (sp *Super) observeApprovalLocked(w *Worker, a *Approval) (TaskRequest, error) {
	var req TaskRequest
	if w.ApprovalID != "" {
		old, err := sp.ledger.GetRequest(w.ApprovalID)
		if err != nil {
			return req, err
		}
		if a != nil && old.DialogFingerprint == hashToken(approvalPrompt(*a)) {
			return old, nil
		}
		if old.Status == "open" {
			if _, err = sp.ledger.CancelTaskRequest("gone/"+old.RequestID, requestDecision(old, "worker", "dialog withdrawn")); err != nil {
				return req, err
			}
		}
		w.ApprovalID = ""
		sp.markWorkerDirtyLocked(w.Name)
	}
	if a == nil {
		return req, nil
	}
	task, err := sp.ledger.GetTask(w.TaskID)
	if err != nil {
		return req, err
	}
	if task.ScheduleState == ScheduleTerminal || task.LatestAttemptID != w.AttemptID {
		return req, ErrRequestVersion
	}
	prompt := approvalPrompt(*a)
	fp := hashToken(prompt)
	// Recover an open card if the process stopped before its worker snapshot was saved.
	var id string
	err = sp.db.QueryRow("SELECT coalesce(max(request_id),'') FROM task_requests WHERE attempt_id=? AND kind='approval' AND status='open' AND dialog_fingerprint=?", w.AttemptID, fp).Scan(&id)
	if err != nil {
		return req, err
	}
	if id == "" {
		id = "q-" + uuid4()
		_, err = sp.ledger.OpenTaskRequest("open/"+id, RequestSpec{TaskID: w.TaskID, AttemptID: w.AttemptID, RequestID: id, Kind: "approval", Blocking: true, Prompt: prompt, DialogFingerprint: fp})
		if err != nil {
			return req, err
		}
	}
	w.ApprovalID = id
	sp.markWorkerDirtyLocked(w.Name)
	return sp.ledger.GetRequest(id)
}

func (sp *Super) bindAnswer(w *Worker, a Approval, id string, version int64) (TaskRequest, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st.Workers[w.Name] != w || w.Stopped || w.Ended {
		return TaskRequest{}, ErrRequestVersion
	}
	req, err := sp.observeApprovalLocked(w, &a)
	if err != nil {
		return req, err
	}
	if req.Status != "open" || id != "" && (req.RequestID != id || req.Version != version) || id == "" && version != 0 {
		return req, ErrRequestVersion
	}
	return req, nil
}

func (sp *Super) answerApproval(req TaskRequest, by, answer string) error {
	_, err := sp.ledger.ResolveTaskRequest("picked/"+req.RequestID, requestDecision(req, by, answer))
	if err != nil {
		return fmt.Errorf("record approval answer: %w", err)
	}
	return nil
}

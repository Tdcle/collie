package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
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

func (sp *Super) pollApprovals(ctx context.Context, live map[string]liveAgent) error {
	sp.mu.Lock()
	var workers []Worker
	for _, w := range sp.st.Workers {
		a, ok := live[w.Name]
		if !structuredDriver(w.Driver) && w.AttemptID != "" && !w.Ended && !w.Stopped && ok && a.Pane == w.PaneID && (a.Status == "blocked" || w.ApprovalID != "") {
			workers = append(workers, *w)
		}
	}
	sp.mu.Unlock()
	for _, w := range workers {
		if err := sp.pollApproval(ctx, w); err != nil {
			return err
		}
	}
	return nil
}

func (sp *Super) pollApproval(ctx context.Context, w Worker) error {
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	rr, err := sp.s.herdr.Read(ctx, w.PaneID, "detection", "text", 0)
	if err != nil {
		return err
	}
	a := liveApproval(rr.Text)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	cur := sp.st.Workers[w.Name]
	if cur == nil || cur.AttemptID != w.AttemptID || cur.Stopped || cur.Ended {
		return nil
	}
	_, err = sp.observeApprovalLocked(cur, a)
	if err == ErrRequestVersion {
		return nil
	}
	return err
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

// Existing chat cards post terminal keys/text. On the hub, recognize an exact
// choice on a managed worker before proxying ordinary terminal input.
func (s *Server) handleApprovalInput(out http.ResponseWriter, r *http.Request) bool {
	if s.sup == nil || r.Method != "POST" || !strings.HasPrefix(r.URL.Path, "/api/panes/") || !(strings.HasSuffix(r.URL.Path, "/keys") || strings.HasSuffix(r.URL.Path, "/text")) {
		return false
	}
	sp := s.sup
	pane := r.PathValue("id")
	raw, err := io.ReadAll(http.MaxBytesReader(out, r.Body, 1<<20))
	if err != nil {
		runtimeHTTPError(out, err)
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var b struct {
		Keys      []string
		Text      string
		RequestID string `json:"request_id"`
		Version   int64
	}
	if json.Unmarshal(raw, &b) != nil {
		return false
	}
	sp.mu.Lock()
	var worker *Worker
	for _, w := range sp.st.Workers {
		if w.PaneID == pane && w.AttemptID != "" && !w.Ended && !w.Stopped {
			worker = w
			break
		}
	}
	sp.mu.Unlock()
	if worker == nil {
		if b.RequestID != "" || b.Version != 0 {
			runtimeHTTPError(out, ErrRequestVersion)
			return true
		}
		return false
	}
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	rr, err := s.herdr.Read(r.Context(), pane, "detection", "text", 0)
	if err != nil {
		if b.RequestID != "" {
			runtimeHTTPError(out, err)
			return true
		}
		return false
	}
	a := liveApproval(rr.Text)
	if a != nil {
		for _, c := range a.Choices {
			if !(c.Text != "" && b.Text == c.Text || len(b.Keys) > 0 && slices.Equal(c.Keys, b.Keys)) {
				continue
			}
			q, err := sp.bindAnswer(worker, *a, b.RequestID, b.Version)
			if err == nil {
				err = sp.choose(r.Context(), pane, c)
			}
			if err == nil {
				err = sp.answerApproval(q, "human", c.Label)
			}
			if err != nil {
				runtimeHTTPError(out, err)
				return true
			}
			sp.mu.Lock()
			sp.noteAnsweredLocked(pane)
			sp.mu.Unlock()
			writeJSON(out, 200, map[string]bool{"ok": true})
			return true
		}
	}
	if b.RequestID != "" || b.Version != 0 {
		runtimeHTTPError(out, ErrRequestVersion)
		return true
	}
	return false
}

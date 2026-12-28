package collie

import "net/http"

type followupPolicy struct{ mode, warning string }

func validBusyMode(mode string) bool { return mode == "fail" || mode == "queue" || mode == "warn" }

func (sp *Super) followupBusyLocked(w *Worker) bool {
	if w.LaunchPending || w.FirstTurn == "queued" || w.ApprovalID != "" {
		return true
	}
	switch w.Status {
	case "idle", "done", "error":
	default:
		return true
	}
	for _, tr := range sp.st.Triggers {
		if tr.Status == "queued" && contains(tr.Targets, w.Name) {
			return true
		}
	}
	return false
}

func (sp *Super) revocableLocked(id string) *Trigger {
	t := sp.st.trigger(id)
	if t == nil || !t.Revocable || t.Status != "queued" || t.Source != "router" || t.From != routerName || len(t.Targets) != 1 || t.Key != "" || t.Ref != "" || t.OutboxID != "" || t.AttemptID != "" {
		return nil
	}
	w := sp.st.Workers[t.Targets[0]]
	if w == nil || !structuredDriver(w.Driver) || w.Ended || w.Stopped || sp.workerStoppingLocked(w) {
		return nil
	}
	return t
}

func (s *Server) cancelFollowup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sp := s.sup
	refused := func() {
		writeJSON(w, 409, map[string]string{"error": "expected an unsent native follow-up, check collie show before retrying"})
	}
	sp.mu.Lock()
	candidate := sp.revocableLocked(id)
	sp.mu.Unlock()
	if candidate == nil {
		refused()
		return
	}
	// A crash may have left an old queue snapshot alongside a durable bind
	// or send claim. Neither can safely be undone by cancelling a trigger.
	var started bool
	if db := sp.readDB(); db != nil {
		err := db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM tasks WHERE task_id=?) OR EXISTS(SELECT 1 FROM engine_deliveries WHERE trigger_id=?) OR EXISTS(SELECT 1 FROM engine_delivery_triggers WHERE trigger_id=?)`, "t-"+hashToken("followup/"+id), id, id).Scan(&started)
		if err != nil {
			fail(w, err)
			return
		}
	}
	sp.mu.Lock()
	if started || sp.revocableLocked(id) != candidate {
		sp.mu.Unlock()
		refused()
		return
	}
	candidate.Status, candidate.Revocable = "ignored", false
	sp.markTriggerDirtyLocked(id)
	sp.wakeSubscribersLocked()
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"cancelled": id})
}

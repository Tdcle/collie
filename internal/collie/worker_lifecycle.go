package collie

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// workerRef captures the lifecycle identity of a specific Worker generation
// so asynchronous retries, polls, GC callbacks, and stop operations cannot
// mutate a replaced or terminated worker incarnation.
type workerRef struct {
	Name       string
	Generation uint64
	AttemptID  string
	HandleID   string
	Epoch      uint64
	Session    string
}

func (r workerRef) matches(w *Worker) bool {
	if w == nil || r.Name == "" || w.Name != r.Name {
		return false
	}
	if r.Generation != 0 && w.Generation != r.Generation {
		return false
	}
	if r.AttemptID != "" && w.AttemptID != r.AttemptID {
		return false
	}
	if r.HandleID != "" && (w.HandleID != r.HandleID || w.Epoch != r.Epoch) {
		return false
	}
	if r.Session != "" && w.Session != r.Session {
		return false
	}
	return true
}

// workerStopAttempt tracks an in-flight Stop so cleanup of retries, queued
// triggers, and subscribers is deferred until close succeeds, and rolled back
// cleanly if closing the active engine fails.
type workerStopAttempt struct {
	ref        workerRef
	startedAt  time.Time
	prevStatus string
	prevEnded  bool
	prevNote   string
}

func (sp *Super) nextWorkerGenLocked() uint64 {
	sp.workerGenSeq++
	for _, w := range sp.st.Workers {
		if w != nil && w.Generation >= sp.workerGenSeq {
			sp.workerGenSeq = w.Generation + 1
		}
	}
	return sp.workerGenSeq
}

func (sp *Super) workerRefLocked(w *Worker) workerRef {
	if w == nil {
		return workerRef{}
	}
	if w.Generation == 0 {
		w.Generation = sp.nextWorkerGenLocked()
	}
	return workerRef{
		Name:       w.Name,
		Generation: w.Generation,
		AttemptID:  w.AttemptID,
		HandleID:   w.HandleID,
		Epoch:      w.Epoch,
		Session:    w.Session,
	}
}

func (sp *Super) workerMatchesRefLocked(ref workerRef) *Worker {
	if ref.Name == "" || sp.st == nil {
		return nil
	}
	w := sp.st.Workers[ref.Name]
	if !ref.matches(w) {
		return nil
	}
	return w
}

func (sp *Super) workerStoppingLocked(w *Worker) bool {
	if w == nil || len(sp.workerStops) == 0 {
		return false
	}
	attempt := sp.workerStops[w.Name]
	return attempt != nil && attempt.ref.matches(w)
}

func (sp *Super) beginWorkerStopLocked(w *Worker, now time.Time) (*workerStopAttempt, bool) {
	if w == nil {
		return nil, false
	}
	if sp.workerStops == nil {
		sp.workerStops = map[string]*workerStopAttempt{}
	}
	if existing := sp.workerStops[w.Name]; existing != nil && existing.ref.matches(w) {
		return existing, false
	}
	attempt := &workerStopAttempt{
		ref:        sp.workerRefLocked(w),
		startedAt:  now,
		prevStatus: w.Status,
		prevEnded:  w.Ended,
		prevNote:   w.Note,
	}
	sp.workerStops[w.Name] = attempt
	return attempt, true
}

func (sp *Super) rollbackWorkerStopLocked(attempt *workerStopAttempt) bool {
	if attempt == nil || len(sp.workerStops) == 0 || sp.workerStops[attempt.ref.Name] != attempt {
		return false
	}
	delete(sp.workerStops, attempt.ref.Name)
	if cur := sp.workerMatchesRefLocked(attempt.ref); cur != nil && !cur.Stopped {
		if !cur.Ended {
			cur.Status = attempt.prevStatus
			cur.Note = attempt.prevNote
		}
		sp.wakeEngineLocked(cur.Name)
		sp.wakeSubscribersLocked()
	}
	return true
}

func (sp *Super) commitWorkerStopLocked(attempt *workerStopAttempt, now time.Time) (*Worker, bool) {
	if attempt == nil || len(sp.workerStops) == 0 || sp.workerStops[attempt.ref.Name] != attempt {
		return nil, false
	}
	delete(sp.workerStops, attempt.ref.Name)
	wk := sp.workerMatchesRefLocked(attempt.ref)
	if wk == nil {
		return nil, false
	}
	wk.Stopped = true
	wk.Ended = true
	wk.Status = "gone"
	delete(sp.workerAskedAt, wk.Name)
	sp.cancelWorkerRetryLocked(wk.Name)
	sp.recordRecentlyClosedPaneLocked(wk.PaneID, now)
	sp.clearUnreachableWorkerQueueLocked(wk.Name)
	for _, th := range sp.st.Threads {
		if contains(th.Subscribers, wk.Name) {
			th.Subscribers = remove(th.Subscribers, wk.Name)
			sp.markThreadDirtyLocked(th.ID)
		}
	}
	sp.markWorkerDirtyLocked(wk.Name)
	sp.addEntryLocked("event", wk.Thread, wk.Name+" 已停止", wk.Name, "info")
	sp.wakeSubscribersLocked()
	sp.invalidateWorkerGitCache(wk.Machine, wk.Cwd, wk.WorktreePath, wk.WorktreeRepo)
	return wk, true
}

// installWorkerGenerationLocked assigns a fresh generation to w, settles any
// stale queued triggers belonging to a stopped/ended predecessor of the same
// name, cancels stale retry timers, and installs w into sp.st.Workers.
func (sp *Super) installWorkerGenerationLocked(w *Worker) workerRef {
	if prev := sp.st.Workers[w.Name]; prev != nil && workerUnreachableForQueueLocked(prev) {
		sp.clearUnreachableWorkerQueueLocked(w.Name)
	}
	sp.cancelWorkerRetryLocked(w.Name)
	delete(sp.workerStops, w.Name)
	delete(sp.workerAskedAt, w.Name)
	if sp.gc.activity != nil {
		delete(sp.gc.activity, w.Name)
	}
	w.Generation = sp.nextWorkerGenLocked()
	sp.st.Workers[w.Name] = w
	return sp.workerRefLocked(w)
}

func workerUnreachableForQueueLocked(w *Worker) bool {
	if w == nil {
		return false
	}
	if w.Stopped {
		return true
	}
	if !w.Ended {
		return false
	}
	switch w.Status {
	case "failed", "gone", "done", "error":
		return true
	default:
		return false
	}
}

func (sp *Super) discardWorkerTriggerTargetLocked(t *Trigger, target string) bool {
	if t == nil || t.Status != "queued" || !contains(t.Targets, target) {
		return false
	}
	t.Targets = remove(t.Targets, target)
	if len(t.Targets) == 0 {
		t.Status = "ignored"
	}
	sp.markTriggerDirtyLocked(t.ID)
	return true
}

// Capture once, before discarding targets. Neither message bodies nor
// non-follow-up wakes (briefs, timers, approvals, rework) belong in the notice.
func (sp *Super) noteFailedFollowupsLocked(w *Worker) {
	if !w.Ended || w.Stopped || sp.workerStoppingLocked(w) || w.LastError == "" || w.UndeliveredFollowups != "" {
		return
	}
	var ids []string
	for _, t := range sp.st.Triggers {
		if isBatchableWorkerFollowup(t, w.Name) {
			ids = append(ids, t.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	w.UndeliveredFollowups = fmt.Sprintf("\n未投递普通追问 %d 条（%s），未自动重发。", len(ids), strings.Join(ids, ", "))
	sp.markWorkerDirtyLocked(w.Name)
	// The ledger may already have projected its single wake before EOF.
	for _, t := range sp.st.Triggers {
		if t != nil && t.OutboxID == engineTerminalKey(w.AttemptID) && t.Status == "queued" {
			t.Text += w.UndeliveredFollowups
			sp.markTriggerDirtyLocked(t.ID)
		}
	}
}

func (sp *Super) clearUnreachableWorkerQueueLocked(name string) int {
	if name == "" || sp.st == nil {
		return 0
	}
	settled := 0
	for _, t := range sp.st.Triggers {
		if t != nil && t.Status == "queued" && contains(t.Targets, name) {
			if sp.discardWorkerTriggerTargetLocked(t, name) {
				settled++
			}
		}
	}
	if settled > 0 {
		sp.wakeSubscribersLocked()
	}
	return settled
}

func (sp *Super) routeQueuedTriggersLocked() map[string][]*Trigger {
	deliveries := map[string][]*Trigger{}
	for _, t := range sp.st.Triggers {
		if t.Status != "queued" {
			continue
		}
		if t.AttemptID != "" {
			w := sp.st.Workers[t.Ref]
			if w == nil || w.Stopped || w.Ended || w.AttemptID != t.AttemptID {
				t.Status = "ignored"
				sp.markTriggerDirtyLocked(t.ID)
				continue
			}
		}
		if strings.HasPrefix(t.Key, "brief/") && t.Source == "system" {
			w := sp.st.Workers[t.Ref]
			if w == nil || t.Key != "brief/"+w.AttemptID || w.Stopped || w.Ended {
				t.Status = "ignored"
				sp.markTriggerDirtyLocked(t.ID)
				continue
			}
			if w.DeliveryPending || sp.workerStoppingLocked(w) {
				continue
			}
			if w.FirstTurn != "queued" {
				t.Status = "delivered"
				t.Targets = nil
				sp.markTriggerDirtyLocked(t.ID)
				continue
			}
		}
		if len(t.Targets) == 0 {
			if t.Source != "worker" && t.Source != "chat" {
				if th := sp.st.Threads[t.Thread]; th != nil {
					for _, sub := range th.Subscribers {
						if w := sp.st.Workers[sub]; w != nil && !w.Ended && !w.Stopped && !sp.workerStoppingLocked(w) && sub != t.From {
							t.Targets = append(t.Targets, sub)
						}
					}
				}
			}
			if len(t.Targets) == 0 {
				t.Targets = []string{routerName}
			}
		}
		for _, target := range slices.Clone(t.Targets) {
			if target == routerName {
				deliveries[routerName] = append(deliveries[routerName], t)
				continue
			}
			w := sp.st.Workers[target]
			if sp.workerStoppingLocked(w) {
				continue
			}
			if workerUnreachableForQueueLocked(w) {
				sp.discardWorkerTriggerTargetLocked(t, target)
				continue
			}
			if t.Status == "queued" {
				deliveries[target] = append(deliveries[target], t)
			}
		}
	}
	return deliveries
}

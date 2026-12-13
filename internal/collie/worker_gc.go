package collie

import (
	"maps"
	"time"
)

const (
	defaultWorkerGCRecentCloseWindow = 15 * time.Second
)

// workerGCState holds in-memory activity tracking for managed workers.
// All fields are protected by Super.mu.
type workerGCState struct {
	startedAt      time.Time
	closingPane    map[string]string    // paneID -> worker name
	activity       map[string]time.Time // worker name -> last interaction
	recentlyClosed map[string]time.Time // paneID -> closedAt

	// Test overrides (0 = default, <0 = 0).
	recentCloseTTL time.Duration
}

func gcDur(v, def time.Duration) time.Duration {
	if v < 0 {
		return 0
	}
	if v > 0 {
		return v
	}
	return def
}

func workerMachineID(w *Worker) string {
	if w == nil {
		return ""
	}
	if w.Machine != "" {
		return w.Machine
	}
	return machineOf(w.PaneID)
}

func (sp *Super) touchWorkerActivityLocked(name string, now time.Time, clearIdle bool) {
	if name == "" {
		return
	}
	w := sp.st.Workers[name]
	if w != nil && (w.Ended || w.Stopped || w.Hibernating || sp.workerStoppingLocked(w)) {
		return
	}
	if sp.gc.activity == nil {
		sp.gc.activity = map[string]time.Time{}
	}
	sp.gc.activity[name] = now
	if w != nil {
		if clearIdle {
			w.IdleSince = nil
		} else if w.IdleSince != nil {
			t := now
			w.IdleSince = &t
		}
	}
}

func (sp *Super) touchWorkerActivityForRefLocked(ref workerRef, now time.Time, clearIdle bool) bool {
	w := sp.workerMatchesRefLocked(ref)
	if w == nil || w.Ended || w.Stopped || w.Hibernating || sp.workerStoppingLocked(w) {
		return false
	}
	sp.touchWorkerActivityLocked(w.Name, now, clearIdle)
	return true
}

func (sp *Super) touchPaneActivity(paneOrName string) {
	if sp == nil || paneOrName == "" {
		return
	}
	now := time.Now()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w := sp.st.Workers[paneOrName]; w != nil && !w.Ended {
		sp.touchWorkerActivityLocked(w.Name, now, true)
		return
	}
	for _, w := range sp.st.Workers {
		if w != nil && !w.Ended && w.PaneID == paneOrName {
			sp.touchWorkerActivityLocked(w.Name, now, true)
			return
		}
	}
}

func (sp *Super) recordRecentlyClosedPaneLocked(paneID string, now time.Time) {
	if paneID == "" {
		return
	}
	ttl := gcDur(sp.gc.recentCloseTTL, defaultWorkerGCRecentCloseWindow)
	if sp.gc.recentlyClosed == nil {
		sp.gc.recentlyClosed = map[string]time.Time{}
	}
	maps.DeleteFunc(sp.gc.recentlyClosed, func(_ string, at time.Time) bool { return now.Sub(at) > ttl })
	sp.gc.recentlyClosed[paneID] = now
}

func (sp *Super) isRecentlyClosedPaneLocked(paneID string, now time.Time) bool {
	at, ok := sp.gc.recentlyClosed[paneID]
	if !ok || paneID == "" {
		return false
	}
	if now.Sub(at) > gcDur(sp.gc.recentCloseTTL, defaultWorkerGCRecentCloseWindow) {
		delete(sp.gc.recentlyClosed, paneID)
		return false
	}
	return true
}

func (sp *Super) isPaneGCProtected(paneID string, now time.Time) bool {
	if sp == nil || paneID == "" {
		return false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.gc.closingPane[paneID] != "" || sp.isRecentlyClosedPaneLocked(paneID, now)
}

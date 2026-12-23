package collie

import (
	"fmt"
	"time"
)

// The gate covers submission, receipt reconciliation, and updates of the
// in-memory queue. Worker brief receipts stay with their original owner.
type deliveryCheckpoint struct {
	WorkerRetries []string
	Seq           int
	AskedAt       time.Time
	AskedChat     bool
	TriggerIDs    []string
	WorkerAsked   map[string]time.Time
	RetryPane     string
	RetryAt       time.Time
	RetryChat     bool
	Retries       int
}

func (sp *Super) checkpointDeliveriesLocked() error {
	cp := &deliveryCheckpoint{Seq: sp.st.Seq, AskedAt: sp.routerAskedAt, AskedChat: sp.routerAskedChat, WorkerAsked: sp.workerAskedAt, RetryPane: sp.routerRetryPane, RetryAt: sp.routerRetryNextAt, RetryChat: sp.routerRetryWasChat, Retries: sp.routerRetries}
	for name := range sp.workerRetryTimers {
		cp.WorkerRetries = append(cp.WorkerRetries, name)
	}
	for _, t := range sp.lastRouter {
		cp.TriggerIDs = append(cp.TriggerIDs, t.ID)
	}
	sp.st.restart = cp
	sp.markKVDirtyLocked("restart_deliveries")
	return sp.flushSerialLocked()
}

// Restore before the server starts accepting requests. Clear the consumed
// checkpoint in SQLite so a later ordinary cold start cannot replay this turn.
func (sp *Super) restoreDeliveries() error {
	cp := sp.st.restart
	if cp == nil {
		return nil
	}
	sp.recoverySeq = cp.Seq
	sp.routerAskedAt, sp.routerAskedChat = cp.AskedAt, cp.AskedChat
	for _, id := range cp.TriggerIDs {
		t := sp.st.trigger(id)
		if t == nil {
			t = sp.historyTriggerLocked(id)
			if t == nil {
				return fmt.Errorf("restart: missing trigger %s", id)
			}
			sp.st.Triggers = append(sp.st.Triggers, t)
		}
		sp.lastRouter = append(sp.lastRouter, t)
	}
	if cp.WorkerAsked != nil {
		sp.workerAskedAt = cp.WorkerAsked
	}
	sp.routerRetryPane, sp.routerRetryNextAt, sp.routerRetryWasChat, sp.routerRetries = cp.RetryPane, cp.RetryAt, cp.RetryChat, cp.Retries
	sp.routerRetrying = !cp.RetryAt.IsZero()
	sp.restoredWorkerRetries = cp.WorkerRetries
	sp.st.restart = nil
	sp.markKVDirtyLocked("restart_deliveries")
	return sp.flush()
}

func (sp *Super) resumeDeliveryRetries() {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, name := range sp.restoredWorkerRetries {
		if w := sp.st.Workers[name]; w != nil && w.Status == "retrying" && !w.Ended && !w.Stopped {
			sp.scheduleWorkerRetryLocked(name, 0, w.LastError)
		}
	}
	sp.restoredWorkerRetries = nil
	if sp.routerRetrying && sp.routerRetryTimer == nil && sp.routerRetryPane != "" {
		sp.scheduleRouterRetryLocked(time.Until(sp.routerRetryNextAt), sp.routerRetryWasChat, sp.routerRetryPane)
	}
}

// Keep newer high-priority input from leapfrogging recovered work for the
// same receiver. Other machines can proceed while an offline node reconnects.
func (sp *Super) recoveryBatch(list []*Trigger) []*Trigger {
	if sp.recoverySeq == 0 {
		return list
	}
	var old []*Trigger
	for _, t := range list {
		if idNum(t.ID) <= int64(sp.recoverySeq) {
			old = append(old, t)
		}
	}
	if len(old) > 0 {
		return old
	}
	return list
}

// Returning the release function lets the updater keep the final snapshot
// stable through replaceBinary and exec, or resume service on an install error.
func (sp *Super) drainDeliveries() (func(), error) {
	sp.deliveryGate.Lock()
	sp.flushMu.Lock()
	sp.mu.Lock()
	release := func() { sp.mu.Unlock(); sp.flushMu.Unlock(); sp.deliveryGate.Unlock() }
	// State producers can still run during I/O. Freeze only after a clean pass.
	err := sp.checkpointDeliveriesLocked()
	for err == nil && sp.dirty {
		err = sp.checkpointDeliveriesLocked()
	}
	if err != nil {
		sp.st.restart = nil
		sp.markKVDirtyLocked("restart_deliveries")
		release()
		return nil, err
	}
	return release, nil
}

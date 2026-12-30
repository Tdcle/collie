package collie

import (
	"log"
	"maps"
	"slices"
	"time"
)

// Take the writer lock before sampling state. Even an idle flush must wait
// for an earlier commit (and retry its dirty set on failure).
func (sp *Super) flush() error {
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.flushSerialLocked()
}

// saveLocked is a durability barrier for callers holding mu. As with any
// unlock, callers must not rely on live objects staying unchanged across it.
func (sp *Super) saveLocked() error {
	sp.mu.Unlock()
	defer sp.mu.Lock()
	return sp.flush()
}

// Caller holds flushMu and mu, in that order. Transfer ownership of the
// dirty maps and timer tombstones so new marks survive either outcome.
func (sp *Super) flushSerialLocked() error {
	if !sp.dirty {
		return nil
	}
	d := sp.buildDeltaLocked()
	sp.clearDirtyLocked()
	if d.empty() {
		return nil
	}
	start := time.Now()
	st := sp.st.flushSnapshot(d)
	sp.flushing = d
	sp.mu.Unlock()

	write := time.Now()
	err := saveStateDelta(sp.db, st, d)
	end := time.Now()
	if end.Sub(start) >= 20*time.Millisecond {
		log.Printf("slow state flush full=%t snapshot=%v db=%v failed=%t", d.full, write.Sub(start), end.Sub(write), err != nil)
	}
	if err == nil {
		sp.flushTimes.record(end, end.Sub(start))
	} else {
		log.Printf("save state: %v", err)
	}

	sp.mu.Lock()
	sp.flushing = nil
	if err != nil {
		sp.restoreDirtyLocked(d)
		return err
	}
	// Concurrent edits may already be outside the bounded working set.
	// Only evict history after all of it is durable.
	if !sp.dirty {
		sp.st.trim()
	}
	if d.full || len(d.entries) > 0 || len(d.workers) > 0 {
		sp.bumpNotebookRev()
	}
	sp.snapshotRev.Add(1)
	return nil
}

func (sp *Super) restoreDirtyLocked(d *stateDelta) {
	merge := func(current, failed map[string]bool) map[string]bool {
		if current == nil {
			return failed
		}
		maps.Copy(current, failed)
		return current
	}
	sp.dirty = true
	sp.dirtyFull = sp.dirtyFull || d.full
	sp.dirtyEntries = merge(sp.dirtyEntries, d.entries)
	sp.dirtyTriggers = merge(sp.dirtyTriggers, d.triggers)
	sp.dirtyWorkers = merge(sp.dirtyWorkers, d.workers)
	sp.dirtyThreads = merge(sp.dirtyThreads, d.threads)
	sp.dirtyTimers = merge(sp.dirtyTimers, d.timers)
	sp.dirtyKV = merge(sp.dirtyKV, d.kv)
	sp.deletedTimers = append(d.deletedTimers, sp.deletedTimers...)
}

func snapshotPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func snapshotIdentity(id *dispatchIdentity) *dispatchIdentity {
	cp := snapshotPtr(id)
	if cp != nil {
		cp.Sources = maps.Clone(id.Sources)
	}
	return cp
}

// Copy only selected rows and their mutable descendants. All encoding and
// SQLite work runs on this detached projection after releasing mu.
func (st *State) flushSnapshot(d *stateDelta) *State {
	out := &State{Seq: st.Seq}
	if d.full || d.kv["restart_deliveries"] {
		if cp := snapshotPtr(st.restart); cp != nil {
			cp.WorkerRetries = slices.Clone(cp.WorkerRetries)
			cp.TriggerIDs = slices.Clone(cp.TriggerIDs)
			cp.WorkerAsked = maps.Clone(cp.WorkerAsked)
			out.restart = cp
		}
	}
	if d.full || d.kv["settings"] {
		out.Settings = st.Settings
		out.Settings.RouterArgs = slices.Clone(st.Settings.RouterArgs)
		out.Settings.Roles = slices.Clone(st.Settings.Roles)
	}
	if d.full || d.kv["worker_starts"] {
		out.WorkerStarts = maps.Clone(st.WorkerStarts)
		for k, starts := range out.WorkerStarts {
			out.WorkerStarts[k] = maps.Clone(starts)
		}
	}
	if d.full || d.kv["policies"] {
		out.Policies = slices.Clone(st.Policies)
		for i := range out.Policies {
			out.Policies[i].Allow = slices.Clone(st.Policies[i].Allow)
		}
	}
	if d.full || d.kv["dismissed"] {
		out.Dismissed = maps.Clone(st.Dismissed)
	}
	if d.full || len(d.triggers) > 0 {
		for _, t := range st.Triggers {
			if d.full || d.triggers[t.ID] {
				cp := *t
				cp.MemoryHints = slices.Clone(t.MemoryHints)
				cp.Targets = slices.Clone(t.Targets)
				out.Triggers = append(out.Triggers, &cp)
			}
		}
	}
	if d.full || len(d.entries) > 0 {
		for _, e := range st.Entries {
			if d.full || d.entries[e.ID] {
				cp := *e
				cp.Options = slices.Clone(e.Options)
				cp.Pick = snapshotPtr(e.Pick)
				cp.Re = snapshotPtr(e.Re)
				out.Entries = append(out.Entries, &cp)
			}
		}
	}
	if d.full || len(d.timers) > 0 {
		for _, t := range st.Timers {
			if d.full || d.timers[t.ID] {
				cp := *t
				cp.LastRun = snapshotPtr(t.LastRun)
				out.Timers = append(out.Timers, &cp)
			}
		}
	}
	if d.full || len(d.threads) > 0 {
		out.Threads = make(map[string]*Thread)
		for id, th := range st.Threads {
			if d.full || d.threads[id] {
				cp := *th
				cp.Subscribers = slices.Clone(th.Subscribers)
				cp.Triggers = slices.Clone(th.Triggers)
				out.Threads[id] = &cp
			}
		}
	}
	if d.full || len(d.workers) > 0 {
		out.Workers = make(map[string]*Worker)
		for name, w := range st.Workers {
			if d.full || d.workers[name] {
				cp := *w
				cp.Identity = snapshotIdentity(w.Identity)
				cp.EngineOpen = snapshotPtr(w.EngineOpen)
				if cp.EngineOpen != nil {
					cp.EngineOpen.Identity = snapshotIdentity(w.EngineOpen.Identity)
				}
				cp.Run = snapshotPtr(w.Run)
				cp.IdleSince = snapshotPtr(w.IdleSince)
				cp.Artifacts = slices.Clone(w.Artifacts)
				out.Workers[name] = &cp
			}
		}
	}
	return out
}

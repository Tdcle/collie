package collie

import (
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func newLifecycleTestSuper(t *testing.T) *Super {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	sp := &Super{
		dir:           dir,
		db:            db,
		st:            defaultState(dir),
		subs:          map[chan struct{}]bool{},
		workerAskedAt: map[string]time.Time{},
		workerStops:   map[string]*workerStopAttempt{},
		gc:            workerGCState{startedAt: time.Now()},
	}
	return sp
}

func TestRouteQueuedTriggersSettlesUnreachableWorkerTargets(t *testing.T) {
	t.Parallel()
	sp := newLifecycleTestSuper(t)

	sp.mu.Lock()
	sp.installWorkerGenerationLocked(&Worker{Name: "stopped", Status: "gone", Ended: true, Stopped: true, Thread: mainThread})
	sp.installWorkerGenerationLocked(&Worker{Name: "failed", Status: "failed", Ended: true, Thread: mainThread})
	sp.installWorkerGenerationLocked(&Worker{Name: "ended-error", Status: "error", Ended: true, Thread: mainThread})
	sp.installWorkerGenerationLocked(&Worker{Name: "retrying", Status: "retrying", Ended: false, Thread: mainThread})
	sp.installWorkerGenerationLocked(&Worker{Name: "active", Status: "idle", Ended: false, Thread: mainThread})
	sp.st.Threads["events"] = &Thread{ID: "events", Subscribers: []string{"stopped", "failed", "active"}}

	tStopped := sp.ingestLocked("timer", mainThread, "m1", "check stopped", "", "stopped", "m1")
	tFailed := sp.ingestLocked("router", mainThread, routerName, "follow-up failed", "", "failed", "")
	tEndedErr := sp.ingestLocked("webhook:gh", "events", "gh", "ping", "", "ended-error", "")
	tRetry := sp.ingestLocked("router", mainThread, routerName, "still retrying", "", "retrying", "")
	tFanout := sp.ingestLocked("webhook:gh", "events", "gh", "fanout", "", "", "")
	tFanout.Targets = []string{"stopped", routerName, "failed", "active"}
	tSub := sp.ingestLocked("webhook:gh", "events", "gh", "subscribed", "", "", "")

	deliveries := sp.routeQueuedTriggersLocked()
	sp.mu.Unlock()

	for _, tr := range []*Trigger{tStopped, tFailed, tEndedErr} {
		if tr.Status != "ignored" || len(tr.Targets) != 0 {
			t.Fatalf("trigger %s = status:%s targets:%v, want ignored with empty targets", tr.ID, tr.Status, tr.Targets)
		}
	}
	if !slices.Equal(tFanout.Targets, []string{routerName, "active"}) || tFanout.Status != "queued" {
		t.Fatalf("fanout trigger = status:%s targets:%v, want queued [%s active]", tFanout.Status, tFanout.Targets, routerName)
	}
	if !slices.Equal(deliveries["retrying"], []*Trigger{tRetry}) {
		t.Fatalf("retrying deliveries = %v, want [%s]", deliveries["retrying"], tRetry.ID)
	}
	if !slices.Equal(deliveries["active"], []*Trigger{tFanout, tSub}) {
		t.Fatalf("active deliveries = %v, want [%s %s]", deliveries["active"], tFanout.ID, tSub.ID)
	}
	if !slices.Equal(deliveries[routerName], []*Trigger{tFanout}) {
		t.Fatalf("router deliveries = %v, want [%s]", deliveries[routerName], tFanout.ID)
	}
}

func TestStopWorkerDefersCleanupAndRollsBackOnFailure(t *testing.T) {
	t.Parallel()
	sp := newLifecycleTestSuper(t)
	now := time.Now()

	sp.mu.Lock()
	w := &Worker{Name: "w1", Status: "retrying", Thread: "th1", Session: "sess-1", AttemptID: "a-1"}
	ref := sp.installWorkerGenerationLocked(w)
	sp.st.Threads["th1"] = &Thread{ID: "th1", Subscribers: []string{"w1"}}
	tr := sp.ingestLocked("router", "th1", routerName, "follow-up", "", "w1", "")
	sp.scheduleWorkerRetryLocked("w1", time.Hour, "upstream 503")
	retryGen := sp.workerRetryGen["w1"]

	attempt, started := sp.beginWorkerStopLocked(w, now)
	if !started || attempt == nil {
		t.Fatal("beginWorkerStopLocked failed")
	}
	if _, second := sp.beginWorkerStopLocked(w, now); second {
		t.Fatal("concurrent beginWorkerStopLocked should be rejected")
	}
	if w.Stopped || w.Ended {
		t.Fatal("beginWorkerStopLocked must not mutate Stopped/Ended before close completes")
	}
	// Trigger must be held (neither delivered nor discarded) while stop is in flight.
	deliveries := sp.routeQueuedTriggersLocked()
	if len(deliveries["w1"]) != 0 || tr.Status != "queued" || !slices.Equal(tr.Targets, []string{"w1"}) {
		t.Fatalf("during pending stop: deliveries=%v trigger=%+v, want held queued", deliveries, tr)
	}
	sp.mu.Unlock()

	// Retry callback firing during pending stop must be fenced off.
	sp.runWorkerRetry(ref, retryGen, "upstream 503")
	sp.mu.Lock()
	if w.Status != "retrying" || w.LastError != "" {
		t.Fatalf("retry fired during pending stop: status=%q err=%q", w.Status, w.LastError)
	}

	// Simulate close failure -> rollback preserves trigger, subscriber, and live status.
	if !sp.rollbackWorkerStopLocked(attempt) {
		t.Fatal("rollbackWorkerStopLocked returned false")
	}
	if sp.workerStoppingLocked(w) || w.Stopped || w.Ended {
		t.Fatal("rollback did not restore live worker state")
	}
	if !contains(sp.st.Threads["th1"].Subscribers, "w1") {
		t.Fatal("rollback lost thread subscriber")
	}
	deliveries = sp.routeQueuedTriggersLocked()
	if !slices.Equal(deliveries["w1"], []*Trigger{tr}) {
		t.Fatalf("after rollback deliveries = %v, want [%s]", deliveries["w1"], tr.ID)
	}

	// Now simulate confirmed stop -> commits Stopped/Ended and settles queued triggers.
	attempt2, started2 := sp.beginWorkerStopLocked(w, now)
	if !started2 {
		t.Fatal("second beginWorkerStopLocked after rollback failed")
	}
	committed, ok := sp.commitWorkerStopLocked(attempt2, now)
	if !ok || committed != w {
		t.Fatal("commitWorkerStopLocked failed")
	}
	if !w.Stopped || !w.Ended || w.Status != "gone" {
		t.Fatalf("committed worker = stopped:%v ended:%v status:%q", w.Stopped, w.Ended, w.Status)
	}
	if tr.Status != "ignored" || len(tr.Targets) != 0 {
		t.Fatalf("committed stop did not settle queued trigger: %+v", tr)
	}
	if contains(sp.st.Threads["th1"].Subscribers, "w1") {
		t.Fatal("committed stop did not remove thread subscriber")
	}
	if sp.workerRetryTimers["w1"] != nil {
		t.Fatal("committed stop did not cancel retry timer")
	}
	sp.mu.Unlock()
}

func TestWorkerGenerationFencesStaleRetryAndGC(t *testing.T) {
	t.Parallel()
	sp := newLifecycleTestSuper(t)
	now := time.Now()
	idleAt := now.Add(-time.Minute)

	sp.mu.Lock()
	w1 := &Worker{Name: "w1", Status: "retrying", Thread: mainThread, Session: "sess-1", AttemptID: "a-1"}
	ref1 := sp.installWorkerGenerationLocked(w1)
	oldTrig := sp.ingestLocked("router", mainThread, routerName, "old queued", "", "w1", "")
	w1.Stopped, w1.Ended, w1.Status = true, true, "gone"

	// Install generation 2 under the same worker name.
	w2 := &Worker{Name: "w1", Status: "retrying", Thread: mainThread, Session: "sess-2", AttemptID: "a-2", IdleSince: &idleAt}
	ref2 := sp.installWorkerGenerationLocked(w2)
	sp.scheduleWorkerRetryLocked("w1", time.Hour, "gen2 error")
	gen2RetryToken := sp.workerRetryGen["w1"]
	newTrig := sp.ingestLocked("router", mainThread, routerName, "gen2 queued", "", "w1", "")
	sp.mu.Unlock()

	if ref1.Generation == ref2.Generation {
		t.Fatalf("expected distinct generations, got %d == %d", ref1.Generation, ref2.Generation)
	}
	if oldTrig.Status != "ignored" {
		t.Fatalf("old generation trigger = %+v, want ignored on name reuse", oldTrig)
	}
	if newTrig.Status != "queued" {
		t.Fatalf("new generation trigger = %+v, want queued", newTrig)
	}

	// Stale generation-1 retry callback (even with matching retry token) must be rejected.
	sp.runWorkerRetry(ref1, gen2RetryToken, "stale gen1 error")
	sp.mu.Lock()
	if w2.Status != "retrying" || w2.LastError != "" {
		t.Fatalf("stale gen1 retry mutated gen2: status=%q err=%q", w2.Status, w2.LastError)
	}
	// Stale generation-1 GC activity touch must be rejected.
	if sp.touchWorkerActivityForRefLocked(ref1, now, true) {
		t.Fatal("stale gen1 GC touch should be rejected")
	}
	if w2.IdleSince == nil {
		t.Fatal("stale gen1 GC touch cleared gen2 IdleSince")
	}
	// Matching generation-2 GC touch succeeds.
	if !sp.touchWorkerActivityForRefLocked(ref2, now, true) || w2.IdleSince != nil {
		t.Fatal("matching gen2 GC touch failed")
	}
	sp.cancelWorkerRetryLocked("w1")
	sp.mu.Unlock()
}

func TestWorkerLifecycleConcurrentRace(t *testing.T) {
	t.Parallel()
	sp := newLifecycleTestSuper(t)
	now := time.Now()

	sp.mu.Lock()
	w := &Worker{Name: "race-w", Status: "retrying", Thread: mainThread, Session: "s1", AttemptID: "a1"}
	ref := sp.installWorkerGenerationLocked(w)
	sp.ingestLocked("router", mainThread, routerName, "msg", "", "race-w", "")
	sp.scheduleWorkerRetryLocked("race-w", time.Hour, "503")
	tok := sp.workerRetryGen["race-w"]
	sp.mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				sp.runWorkerRetry(ref, tok, "503")
				sp.mu.Lock()
				sp.touchWorkerActivityForRefLocked(ref, now, false)
				_ = sp.routeQueuedTriggersLocked()
				if attempt, ok := sp.beginWorkerStopLocked(w, now); ok {
					sp.rollbackWorkerStopLocked(attempt)
				}
				sp.mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	sp.cancelAllWorkerRetries()
}

package collie

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Removing the queue row precedes the asynchronous engine acknowledgement.
// Wait for both the acknowledgement and release of the launch slot before teardown.
func waitOfflineLaunch(t *testing.T, sp *Super, name string) {
	t.Helper()
	wake, unsubscribe := sp.subscribe()
	defer unsubscribe()
	deadline := time.After(5 * time.Second)
	for {
		sp.slots.mu.Lock()
		changed := sp.slots.changed
		sp.slots.mu.Unlock()
		sp.mu.Lock()
		w := sp.st.Workers[name]
		ready := w != nil && !w.LaunchPending && w.HandleID != ""
		sp.mu.Unlock()
		sp.slots.mu.Lock()
		active := sp.slots.active[name]
		sp.slots.mu.Unlock()
		if ready && !active {
			return
		}
		select {
		case <-wake:
		case <-changed:
		case <-deadline:
			t.Fatalf("offline launch did not finish: %s", name)
		}
	}
}

func TestOfflineQueueEnqueueDebounceFIFOAndIdempotency(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.EngineCaps = []string{identityCap, engineCapability}
	f.sp.offlineQueueDebounce = 80 * time.Millisecond

	// Simulate target machine offline.
	f.machine.Online = false

	// Without --queue-if-offline, spawn fails with offline error.
	f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "fail-off", "task": "should fail",
	}, 400)

	// With --queue-if-offline, two tasks enqueue safely in FIFO order.
	r1 := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "q-first", "task": "first offline task",
		"thread": "t-offline", "queue_if_offline": true, "queue_ttl_sec": 3600,
	}, 202)
	if r1["queued"] != true || r1["status"] != "queued" {
		t.Fatalf("expected queued receipt 1, got %#v", r1)
	}
	t1ID := r1["task_id"].(string)
	t1 := ledgerOK[Task](t)(f.sp.ledger.GetTask(t1ID))
	if t1.ScheduleState != ScheduleQueued {
		t.Fatalf("expected task 1 queued, got %s", t1.ScheduleState)
	}

	time.Sleep(10 * time.Millisecond)
	r2 := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "cwd": `C:\repo-second`, "name": "q-second", "task": "second offline task",
		"thread": "t-offline", "queue_if_offline": true,
	}, 202)
	t2ID := r2["task_id"].(string)
	if f.sp.offlineQueueCount() != 2 {
		t.Fatalf("expected 2 queued items, got %d", f.sp.offlineQueueCount())
	}

	// Simulate connect then immediate disconnect within debounce window -> must NOT launch.
	f.machine.Online = true
	f.sp.scheduleOfflineQueueWake("win")
	time.Sleep(20 * time.Millisecond)
	f.machine.Online = false
	f.sp.cancelOfflineQueueWake("win")
	time.Sleep(100 * time.Millisecond)
	if f.sp.offlineQueueCount() != 2 {
		t.Fatalf("expected tasks still queued after flap disconnect, got %d", f.sp.offlineQueueCount())
	}

	// Reconnect and stay online past debounce -> FIFO auto-launch.
	f.machine.Online = true
	f.sp.scheduleOfflineQueueWake("win")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && f.sp.offlineQueueCount() > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if f.sp.offlineQueueCount() != 0 {
		t.Fatalf("expected offline queue drained, remaining=%d", f.sp.offlineQueueCount())
	}

	waitOfflineLaunch(t, f.sp, "q-first")
	waitOfflineLaunch(t, f.sp, "q-second")
	// Verify both tasks launched and FIFO order (q-first started before or equal q-second).
	f.sp.mu.Lock()
	w1 := f.sp.st.Workers["q-first"]
	w2 := f.sp.st.Workers["q-second"]
	f.sp.mu.Unlock()
	if w1 == nil || w2 == nil {
		t.Fatalf("expected both workers launched: w1=%v w2=%v", w1, w2)
	}
	if w2.CreatedAt.Before(w1.CreatedAt) {
		t.Fatalf("expected FIFO launch order: w1=%v w2=%v", w1.CreatedAt, w2.CreatedAt)
	}

	// Verify node_attempt_ops idempotency prevents duplicate launch on repeated drains.
	var opCount int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM node_attempt_ops WHERE status='launched'").Scan(&opCount); err != nil || opCount != 2 {
		t.Fatalf("expected 2 launched node_attempt_ops, got %d err=%v", opCount, err)
	}
	// Re-inserting a stale queue row for t1ID and draining again must be a no-op due to node_attempt_ops.
	f.sp.drainOfflineQueue("win")
	var attempts int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_attempts WHERE task_id=?", t1ID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("expected exactly 1 attempt for %s, got %d err=%v", t1ID, attempts, err)
	}
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_attempts WHERE task_id=?", t2ID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("expected exactly 1 attempt for %s, got %d err=%v", t2ID, attempts, err)
	}
}

func TestOfflineQueueTTLExpiryCancelsAndNotifiesThread(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.Online = false

	res := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "q-expire", "task": "expiring job",
		"thread": "t-ttl", "queue_if_offline": true, "queue_ttl_sec": 60,
	}, 202)
	taskID := res["task_id"].(string)

	// Force expiry in DB and trigger expiration check.
	if _, err := f.sp.db.Exec("UPDATE offline_queue SET expires_at=? WHERE task_id=?", time.Now().Add(-time.Second).UnixMilli(), taskID); err != nil {
		t.Fatal(err)
	}
	f.sp.expireOfflineQueue(time.Now())

	if f.sp.offlineQueueCount() != 0 {
		t.Fatalf("expected expired item removed from offline_queue")
	}
	task := ledgerOK[Task](t)(f.sp.ledger.GetTask(taskID))
	if task.ScheduleState != ScheduleTerminal {
		t.Fatalf("expected expired task terminal, got %s", task.ScheduleState)
	}

	// Verify original thread received notification trigger and event.
	f.sp.mu.Lock()
	foundTrigger := false
	for _, tr := range f.sp.st.Triggers {
		if tr.Thread == "t-ttl" && strings.Contains(tr.Text, taskID) && strings.Contains(tr.Text, "TTL") {
			foundTrigger = true
			break
		}
	}
	f.sp.mu.Unlock()
	if !foundTrigger {
		t.Fatal("expected TTL expiry notification in original thread t-ttl")
	}
}

func TestFleetDetachStaleConnDoesNotCancelNewWakeTimer(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.EngineCaps = []string{identityCap, engineCapability}
	f.sp.offlineQueueDebounce = 80 * time.Millisecond

	oldConn := f.machine
	oldConn.Online = false

	res := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "q-stale-detach", "task": "survive stale tcp close",
		"thread": "t-stale", "queue_if_offline": true, "queue_ttl_sec": 3600,
	}, 202)
	if res["queued"] != true {
		t.Fatalf("expected queued receipt, got %#v", res)
	}

	// New connection replaces oldConn in fleet and schedules the 5s (80ms in test) wake timer.
	newConn := &Machine{
		ID:         oldConn.ID,
		Name:       oldConn.Name,
		OS:         oldConn.OS,
		Home:       oldConn.Home,
		Online:     true,
		client:     oldConn.client,
		EngineCaps: oldConn.EngineCaps,
	}
	f.hub.fleet.attach(newConn)
	f.sp.scheduleOfflineQueueWake("win")

	// Stale oldConn closes right after newConn connected: detach must return false
	// and must NOT cancel newConn's wake timer.
	if detached := f.hub.fleet.detach("win", oldConn); detached {
		t.Fatalf("expected stale detach(oldConn) to return false")
	}
	if f.hub.fleet.detach("win", oldConn) {
		f.sp.cancelOfflineQueueWake("win")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && f.sp.offlineQueueCount() > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if f.sp.offlineQueueCount() != 0 {
		t.Fatalf("expected queued task to drain via newConn wake timer, remaining=%d", f.sp.offlineQueueCount())
	}

	waitOfflineLaunch(t, f.sp, "q-stale-detach")
	// Detaching the active online instance must return true.
	if detached := f.hub.fleet.detach("win", newConn); !detached {
		t.Fatalf("expected active detach(newConn) to return true")
	}
	// Detaching an already offline instance returns false.
	if detached := f.hub.fleet.detach("win", newConn); detached {
		t.Fatalf("expected second detach(newConn) to return false")
	}
}

func TestOfflineQueueOrphanClaimRecoveryAndPeriodicSweep(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.EngineCaps = []string{identityCap, engineCapability}
	f.machine.Online = false

	res := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "q-orphan", "task": "recover orphan claim",
		"thread": "t-orphan", "queue_if_offline": true, "queue_ttl_sec": 3600,
	}, 202)
	taskID := res["task_id"].(string)
	opKey := "offline-launch/" + taskID

	// Fresh claim (10s old) must NOT be released yet.
	now := time.Now()
	if _, err := f.sp.db.Exec(`INSERT INTO node_attempt_ops(op_key,task_id,machine,status,created_at) VALUES(?,?,?,'claimed',?)`,
		opKey, taskID, "win", now.Add(-10*time.Second).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if released := f.sp.releaseOrphanOfflineClaims(now); released != 0 {
		t.Fatalf("expected 0 released for fresh claim, got %d", released)
	}

	// Age the claim beyond 60s with 0 task_attempts -> orphan must be released and drained by sweep.
	if _, err := f.sp.db.Exec(`UPDATE node_attempt_ops SET created_at=? WHERE op_key=?`,
		now.Add(-90*time.Second).UnixMilli(), opKey); err != nil {
		t.Fatal(err)
	}
	f.machine.Online = true
	f.sp.sweepOfflineQueues(now)
	waitOfflineLaunch(t, f.sp, "q-orphan")

	if f.sp.offlineQueueCount() != 0 {
		t.Fatalf("expected orphan task drained by sweep, remaining=%d", f.sp.offlineQueueCount())
	}
	var attempts int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_attempts WHERE task_id=?", taskID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("expected 1 attempt after orphan recovery, got %d (err=%v)", attempts, err)
	}
	var opStatus string
	if err := f.sp.db.QueryRow("SELECT status FROM node_attempt_ops WHERE op_key=?", opKey).Scan(&opStatus); err != nil || opStatus != "launched" {
		t.Fatalf("expected node_attempt_ops status='launched', got %q (err=%v)", opStatus, err)
	}
}

func TestOfflineQueuePreservesPermissionCeilingAndSerializesDrain(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.EngineCaps = []string{identityCap, engineCapability}
	f.machine.Online = false

	f.sp.mu.Lock()
	f.sp.st.Settings.Roles = []RoleProfile{{
		Name:              "审稿人",
		Kind:              "codex",
		Sandbox:           "read-only",
		PermissionCeiling: "read",
	}}
	f.sp.mu.Unlock()

	res := f.post(t, "spawn", map[string]any{
		"machine": "win", "role": "审稿人", "name": "q-ro-ceil", "task": "offline readonly audit",
		"thread": "t-ceil", "queue_if_offline": true, "queue_ttl_sec": 3600,
	}, 202)
	taskID := res["task_id"].(string)

	// Queued contract must preserve PermissionCeiling.
	task := ledgerOK[Task](t)(f.sp.ledger.GetTask(taskID))
	if !slices.Equal(task.PermissionCeiling, []string{"read"}) {
		t.Fatalf("expected offline queued task PermissionCeiling=[read], got %#v", task.PermissionCeiling)
	}

	// Bring machine online and race 6 concurrent drainOfflineQueue calls for the same machine.
	f.machine.Online = true
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.sp.drainOfflineQueue("win")
		}()
	}
	wg.Wait()
	waitOfflineLaunch(t, f.sp, "q-ro-ceil")

	if f.sp.offlineQueueCount() != 0 {
		t.Fatalf("expected offline queue empty after concurrent drains, remaining=%d", f.sp.offlineQueueCount())
	}
	var attempts int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_attempts WHERE task_id=?", taskID).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("expected exactly 1 attempt after concurrent drains, got %d (err=%v)", attempts, err)
	}
}

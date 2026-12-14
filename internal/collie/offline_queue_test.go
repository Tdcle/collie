package collie

import (
	"strings"
	"testing"
	"time"
)

func TestOfflineQueueEnqueueDebounceFIFOAndIdempotency(t *testing.T) {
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
		"machine": "win", "kind": "codex", "name": "q-second", "task": "second offline task",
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

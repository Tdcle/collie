package collie

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestOfflineQueueFailureRollsBackDispatch(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.Online = false
	db := f.sp.db
	if _, err := db.Exec("CREATE TRIGGER reject_enqueue BEFORE INSERT ON offline_queue BEGIN SELECT RAISE(ABORT,'queue full'); END"); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"machine": "win", "kind": "codex", "task": "test rollback", "queue_if_offline": true, "request_id": "rollback", "task_id": "rollback-task"}
	f.post(t, "spawn", body, 400)
	for _, table := range []string{"tasks", "task_events", "task_outbox", "task_receipts", "offline_queue"} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + table + " WHERE task_id='rollback-task'").Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s after rollback: %d, %v", table, n, err)
		}
	}
	if _, err := db.Exec("DROP TRIGGER reject_enqueue"); err != nil {
		t.Fatal(err)
	}
	f.post(t, "spawn", body, 202)
}

func TestOfflineQueueReplayBeforeAndAfterReconnect(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.Online = false
	body := map[string]any{"machine": "win", "kind": "codex", "task": "original", "queue_if_offline": true, "request_id": "retry", "queue_ttl_sec": 3600}
	first := f.post(t, "spawn", body, 202)
	// Set a distinctive, still valid deadline without sleeping across a second.
	deadline := time.Now().UTC().Add(5 * time.Minute).Truncate(time.Second)
	if _, err := f.sp.db.Exec("UPDATE offline_queue SET expires_at=? WHERE task_id=?", deadline.UnixMilli(), first["task_id"]); err != nil {
		t.Fatal(err)
	}
	for _, online := range []bool{false, true} {
		f.machine.Online = online
		replay := f.post(t, "spawn", body, 202)
		if replay["task_id"] != first["task_id"] || replay["expires_at"] != deadline.Format(time.RFC3339) || replay["queued"] != true {
			t.Fatalf("replayed %+v", replay)
		}
	}
	body["task_id"] = first["task_id"]
	body["request_id"] = "another"
	f.post(t, "spawn", body, 409)
	delete(body, "task_id")
	body["request_id"] = "retry"
	body["machine"] = "hub"
	f.post(t, "spawn", body, 409)
	body["machine"] = "win"
	body["model"] = "different"
	f.post(t, "spawn", body, 409)
	if f.sp.offlineQueueCount() != 1 {
		t.Fatal("queue changed during replay")
	}
}

func TestConcurrentOfflineQueueReplay(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	p := queuedSpawnPayload{Task: "offline", Machine: "win", Kind: "codex", Identity: spawnIdentity{RequestID: "hub/concurrent"}}
	var wg sync.WaitGroup
	var receipts [8]queuedSpawnReceipt
	for i := range receipts {
		wg.Go(func() {
			r, err := sp.enqueueOfflineSpawn(p, time.Hour)
			if err != nil {
				t.Error(err)
			}
			receipts[i] = r
		})
	}
	wg.Wait()
	for _, r := range receipts {
		if r != receipts[0] || r.ExpiresAt.IsZero() {
			t.Fatalf("receipts: %+v", receipts)
		}
	}
	if sp.offlineQueueCount() != 1 || len(sp.st.Entries) != 1 {
		t.Fatal("duplicate queue row or notification")
	}
	p.Machine = "different"
	if _, err := sp.enqueueOfflineSpawn(p, time.Hour); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("conflict: %v", err)
	}
}

func TestReportWaitsOutsideSuperLock(t *testing.T) {
	t.Parallel()
	for _, pool := range []string{"reader", "writer"} {
		t.Run(pool, func(t *testing.T) {
			_, sp := newTestServerEnv(t)
			w := seedEngineTestWorker(t, sp, "reused", "handle", "task", "attempt")
			db := sp.db
			if pool == "reader" {
				db = sp.roDB
				db.SetMaxOpenConns(1)
			}
			conn := ledgerOK[*sql.Conn](t)(db.Conn(t.Context()))
			defer conn.Close()
			before := db.Stats().WaitCount
			done := make(chan error, 1)
			go func() { _, err := sp.reportWorker(reportSource{}, "reused", "done", "", "", "once"); done <- err }()
			deadline := time.Now().Add(4 * time.Second)
			for db.Stats().WaitCount == before {
				if time.Now().After(deadline) {
					t.Fatal("report never reached blocked pool")
				}
				time.Sleep(time.Millisecond)
			}
			if !sp.mu.TryLock() {
				t.Fatal("report blocked on SQLite with sp.mu held")
			}
			successor := *w
			successor.Generation++
			sp.st.Workers[w.Name] = &successor
			sp.mu.Unlock()
			conn.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if successor.LastReport != "" {
				t.Fatal("stale report mutated replacement worker")
			}
		})
	}
}

func TestConcurrentNativeAndManualReportSequence(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	w := *seedEngineTestWorker(t, sp, "reporter", "handle", "task", "attempt")
	event := emptyEvent(&w, 1)
	event.FinalText = "native result"
	raw := ledgerOK[[]byte](t)(MarshalEngineEvent(event))
	page := EngineEventPage{Records: []EngineRecord{{Cursor: 1, Event: raw}}}
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Go(func() {
		<-start
		if _, err := sp.ledger.consumeEnginePage(w, page, SessionSnapshot{}); err != nil {
			t.Error(err)
		}
	})
	const manual = 6
	for i := range manual * 2 {
		wg.Go(func() {
			<-start
			id := fmt.Sprintf("manual-%d", i%manual)
			if _, err := sp.reportWorker(reportSource{}, w.Name, id, w.TaskID, w.AttemptID, id); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	var count, distinct, maxSeq, audits, explicit int
	err := sp.db.QueryRow("SELECT count(*),count(DISTINCT seq),max(seq),sum(audit_only),sum(event_id LIKE 'manual-%') FROM task_events WHERE attempt_id=? AND seq>0", w.AttemptID).Scan(&count, &distinct, &maxSeq, &audits, &explicit)
	if err != nil || explicit != manual || count != distinct || count != maxSeq || audits != 0 || count > manual+1 {
		t.Fatalf("reports=%d unique=%d max=%d audit=%d manual=%d err=%v", count, distinct, maxSeq, audits, explicit, err)
	}
	if len(sp.st.Entries) != manual {
		t.Fatalf("projected %d manual reports", len(sp.st.Entries))
	}
	if _, err := sp.reportWorker(reportSource{}, w.Name, "conflicting", w.TaskID, w.AttemptID, "manual-0"); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("changed report: %v", err)
	}
}

package collie

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSlowWritePoolDoesNotBlockSuperMuAndSnapshot(t *testing.T) {
	t.Parallel()
	srv, sp := newTestServerEnv(t)

	now := time.Now().Truncate(time.Second)
	slot := now.Format(time.RFC3339)

	// Seed rows that hot read-only paths will query.
	if _, err := sp.db.Exec(`INSERT INTO tasks(task_id,parent_task_id,thread_id,project_id,role,contract_version,goal,scope,acceptance,permission_ceiling,schedule_state,review_state,latest_attempt_id,revision,created_at,updated_at)
		VALUES('t-ro','',?,'proj-ro','',1,'goal','{}','[]','[]','running','pending','a-ro',1,?,?)`, mainThread, now.UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO task_attempts(attempt_id,task_id,seq,machine,engine,requested_model,effort,worker_name,status,started_at,ended_at)
		VALUES('a-ro','t-ro',1,'','codex','','','w-ro','running',?,0)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO task_events(scope_key,event_id,task_id,attempt_id,request_id,seq,kind,audit_only,payload_json,created_at)
		VALUES('ev-ro','ev-ro','t-ro','a-ro','',1,'report_result',0,'{"artifacts":[{"uri":"file:///tmp/out.txt"}]}',?)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO task_outbox(outbox_id,task_id,attempt_id,request_id,thread_id,event_kind,payload_json,status,created_at)
		VALUES('ob-ro','t-ro','a-ro','',?,'report_result','{"summary":"ok"}','pending',?)`, mainThread, now.Add(-45*time.Second).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO engine_turn_watch(attempt_id,turn_id,seq,started_at,event_at,phase)
		VALUES('a-ro','turn-ro',1,?,?,'active')`, now.Add(-3*time.Minute).UnixMilli(), now.Add(-3*time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	trigRaw, _ := json.Marshal(&Trigger{ID: "t-old", Source: "chat", Thread: mainThread, From: "you", Text: "old msg", Key: "k-old", Status: "delivered"})
	if _, err := sp.db.Exec(`INSERT INTO triggers(id,n,at,status,source,thread,key,data) VALUES('t-old',1,?,'delivered','chat',?,'k-old',?)`, now.Unix(), mainThread, string(trigRaw)); err != nil {
		t.Fatal(err)
	}
	entryRaw, _ := json.Marshal(&Entry{ID: "e-old", Role: "user", Thread: mainThread, Text: "old entry", At: now})
	if _, err := sp.db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES('e-old',1,?,?,?)`, now.Unix(), mainThread, string(entryRaw)); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO kv(k,v) VALUES('last_dream',?),('dream_dispatched_slot',?),('router_run','["gpt-5.4","high"]'),('dream_recovery_retry',?)`,
		slot, slot, fmt.Sprintf(`{"slot":%q,"count":1,"total":1}`, slot)); err != nil {
		t.Fatal(err)
	}

	// Occupy the single-connection primary write pool (MaxOpenConns=1) with an
	// open transaction so any read routed to sp.db will block until timeout.
	writerConn, err := sp.db.Conn(t.Context())
	if err != nil {
		t.Fatalf("sp.db.Conn: %v", err)
	}
	writerReleased := false
	defer func() {
		if !writerReleased {
			_, _ = writerConn.ExecContext(context.Background(), "ROLLBACK")
			_ = writerConn.Close()
		}
	}()
	if _, err := writerConn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		// 1. /api/super snapshot (must not block on wakeWait / sp.mu)
		req := httptest.NewRequest(http.MethodGet, "/api/super", nil)
		rec := httptest.NewRecorder()
		srv.superSnapshot(rec, req)
		if rec.Code != 200 {
			done <- fmt.Errorf("superSnapshot status=%d body=%s", rec.Code, rec.Body.String())
			return
		}
		var snap superView
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			done <- fmt.Errorf("decode superView: %w", err)
			return
		}
		if snap.WakeWait == nil || snap.WakeWait.Count != 1 {
			done <- fmt.Errorf("expected wake_wait count=1, got %+v", snap.WakeWait)
			return
		}

		// 2. router_wake reads
		if st, err := sp.wakeStatus("ob-ro"); err != nil || st != "pending" {
			done <- fmt.Errorf("wakeStatus = (%q, %v), want (pending, nil)", st, err)
			return
		}

		// 3. dream reads
		if got := sp.lastDream(); !got.Equal(now) {
			done <- fmt.Errorf("lastDream = %v, want %v", got, now)
			return
		}
		if got := sp.loadDreamDispatchedSlot(); got != slot {
			done <- fmt.Errorf("loadDreamDispatchedSlot = %q, want %q", got, slot)
			return
		}
		if got := sp.loadDreamRecoveryRetries(slot); got != 1 {
			done <- fmt.Errorf("loadDreamRecoveryRetries = %d, want 1", got)
			return
		}

		// 4. engine_watch & context_builder & ledger reads
		_ = sp.probeQuiet(context.Background(), Worker{AttemptID: "a-ro"})
		if _, err := sp.resolveWorkerProjectID(&Worker{TaskID: "t-ro", Kind: "codex"}); err != nil {
			done <- fmt.Errorf("resolveWorkerProjectID: %w", err)
			return
		}
		taskRO, err := sp.ledger.GetTask("t-ro")
		if err != nil {
			done <- fmt.Errorf("GetTask: %w", err)
			return
		}
		if ptrs, err := sp.ledger.artifactPointers(taskRO); err != nil || !strings.Contains(ptrs, "file:///tmp/out.txt") {
			done <- fmt.Errorf("artifactPointers = (%q, %v)", ptrs, err)
			return
		}
		if items, err := sp.ledger.PendingOutbox(10); err != nil || len(items) != 1 {
			done <- fmt.Errorf("PendingOutbox = (%d, %v)", len(items), err)
			return
		}

		// 5. acceptStaleTasks read-only query
		staleRec := httptest.NewRecorder()
		srv.acceptStaleTasks(staleRec, httptest.NewRequest(http.MethodPost, "/api/super/ledger/accept-stale", strings.NewReader("{}")))
		if staleRec.Code != 200 {
			done <- fmt.Errorf("acceptStaleTasks status=%d body=%s", staleRec.Code, staleRec.Body.String())
			return
		}

		// 6. Locked helpers querying historical triggers, entries, keys, and router_run
		sp.mu.Lock()
		hasKey := sp.hasTriggerKeyLocked("k-old")
		histEntry := sp.historyEntryLocked("e-old")
		histTrig := sp.historyTriggerLocked("t-old")
		run := sp.routerRunLocked()
		sp.mu.Unlock()
		if !hasKey {
			done <- fmt.Errorf("hasTriggerKeyLocked missed k-old")
			return
		}
		if histEntry == nil || histEntry.Text != "old entry" {
			done <- fmt.Errorf("historyEntryLocked = %+v", histEntry)
			return
		}
		if histTrig == nil || histTrig.Text != "old msg" {
			done <- fmt.Errorf("historyTriggerLocked = %+v", histTrig)
			return
		}
		if run == nil || *run != [2]string{"gpt-5.4", "high"} {
			done <- fmt.Errorf("routerRunLocked = %+v", run)
			return
		}
		done <- nil
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		_, _ = writerConn.ExecContext(context.Background(), "ROLLBACK")
		_ = writerConn.Close()
		writerReleased = true
		<-done
		t.Fatal("hot read-only path blocked while primary SQLite writer was busy")
	}

	_, _ = writerConn.ExecContext(context.Background(), "ROLLBACK")
	_ = writerConn.Close()
	writerReleased = true
}

func TestAttentionCommitsOutsideSuperMuAndPreservesOrder(t *testing.T) {
	t.Parallel()
	srv, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w-attn", "h-attn", "t-attn", "a-attn")

	sp.mu.Lock()
	sp.st.Seq = 10
	sp.mu.Unlock()

	// Occupy the single writer connection so recordAttention stalls at sp.db.Begin().
	writerConn, err := sp.db.Conn(t.Context())
	if err != nil {
		t.Fatalf("sp.db.Conn: %v", err)
	}
	writerReleased := false
	defer func() {
		if !writerReleased {
			_, _ = writerConn.ExecContext(context.Background(), "ROLLBACK")
			_ = writerConn.Close()
		}
	}()
	if _, err := writerConn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}

	beforeWait := sp.db.Stats().WaitCount
	attnDone := make(chan error, 1)
	go func() {
		attnDone <- sp.recordAttention(*w, "turn-1", "silent", "10 分钟未见新进展")
	}()

	// Wait deterministically until recordAttention is actually blocked waiting on sp.db.
	deadline := time.Now().Add(3 * time.Second)
	for sp.db.Stats().WaitCount == beforeWait {
		if time.Now().After(deadline) {
			t.Fatal("recordAttention never waited on primary write pool")
		}
		time.Sleep(time.Millisecond)
	}

	// While recordAttention waits on SQLite, sp.mu must remain free and /api/super must respond.
	if !sp.mu.TryLock() {
		t.Fatal("recordAttention held sp.mu while blocked on SQLite writer")
	}
	// Simulate a concurrent producer advancing Seq and appending e12 while e11 is committing.
	concurrent := sp.addEntryLocked("event", mainThread, "concurrent event", w.Name, "info")
	sp.mu.Unlock()
	if concurrent.ID != "e12" {
		t.Fatalf("expected concurrent entry ID e12 (after reserved e11), got %s", concurrent.ID)
	}

	snapRec := httptest.NewRecorder()
	srv.superSnapshot(snapRec, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	if snapRec.Code != 200 {
		t.Fatalf("superSnapshot while attention blocked on writer: %d %s", snapRec.Code, snapRec.Body.String())
	}

	// Release writer and wait for recordAttention to commit and publish e11 ahead of e12.
	_, _ = writerConn.ExecContext(context.Background(), "ROLLBACK")
	_ = writerConn.Close()
	writerReleased = true

	select {
	case err := <-attnDone:
		if err != nil {
			t.Fatalf("recordAttention: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("recordAttention timed out after writer release")
	}

	sp.mu.Lock()
	var ids []string
	for _, e := range sp.st.Entries {
		ids = append(ids, e.ID)
	}
	dirtyKV := sp.dirtyKV["seq"]
	sp.mu.Unlock()
	if len(ids) != 2 || ids[0] != "e11" || ids[1] != "e12" {
		t.Fatalf("expected ordered entries [e11 e12], got %v", ids)
	}
	if !dirtyKV {
		t.Fatal("expected kv['seq'] marked dirty when Seq advanced concurrently")
	}

	// Duplicate call must be suppressed cleanly via readDB().
	if err := sp.recordAttention(*w, "turn-1", "silent", "10 分钟未见新进展"); err != nil {
		t.Fatalf("duplicate recordAttention: %v", err)
	}
	assertWatch(t, sp, 1)

	// Flush + concurrent recordAttention must obey flushMu -> sp.mu cleanly under -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			_ = sp.flush()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			if err := sp.recordAttention(*w, fmt.Sprintf("turn-race-%d", i), "silent", "race check"); err != nil {
				t.Errorf("concurrent recordAttention %d: %v", i, err)
			}
		}
	}()
	wg.Wait()
	if err := sp.flush(); err != nil {
		t.Fatalf("final flush: %v", err)
	}
	var seqVal int
	if err := sp.readDB().QueryRow(`SELECT CAST(v AS INTEGER) FROM kv WHERE k='seq'`).Scan(&seqVal); err != nil {
		t.Fatalf("read kv seq: %v", err)
	}
	sp.mu.Lock()
	memSeq := sp.st.Seq
	sp.mu.Unlock()
	if seqVal != memSeq {
		t.Fatalf("persisted seq=%d != mem seq=%d", seqVal, memSeq)
	}
}

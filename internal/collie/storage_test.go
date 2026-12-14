package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetentionReplica(t *testing.T) {
	l, w := failureWorker(t)
	db := l.db
	now := time.Date(2026, 12, 12, 2, 0, 0, 0, time.Local)
	old := now.AddDate(0, 0, -40).UnixMilli()
	for i := 1; i <= 132; i++ {
		h := EventHeader{TurnRef{w.engineRef(), "turn"}, uint64(i)}
		var e EngineEvent = Delta{h, "text", strings.Repeat("long", 1000)}
		if i == 2 {
			e = ToolActivity{h, "tool", "shell", "failed", json.RawMessage(`{"command":"` + strings.Repeat("test", 1000) + `"}`)}
		}
		if i == 131 {
			e = TurnCompleted{EventHeader: h, Status: "completed", FinalText: "summary"}
		}
		raw := ledgerOK[[]byte](t)(MarshalEngineEvent(e))
		ledgerOK[sql.Result](t)(db.Exec("INSERT INTO engine_events VALUES(?,?,?,?,?,?,?)", w.Machine, w.AttemptID, w.HandleID, w.Epoch, i, i, raw))
	}
	ok := ledgerOK[TaskReceipt](t)
	ok(l.Report(ReportPayloadV1{EventID: "result", TaskID: "t", AttemptID: "a", Seq: 1, Kind: "result", Summary: "verified"}))
	exec := func(q string, args ...any) { t.Helper(); ledgerOK[sql.Result](t)(db.Exec(q, args...)) }
	ageAt := func(ts int64) {
		exec("UPDATE tasks SET updated_at=?", ts)
		exec("UPDATE task_attempts SET ended_at=?", ts)
		exec("UPDATE task_outbox SET status='delivered'")
	}
	age := func() { ageAt(old) }
	preview := func() retentionPlan {
		t.Helper()
		return ledgerOK[retentionPlan](t)(retention(t.Context(), db, now, ""))
	}
	// Terminal submitted task younger than 48h is not eligible yet.
	ageAt(now.Add(-24 * time.Hour).UnixMilli())
	if p := preview(); p.Rows != 0 {
		t.Fatal("too young", p)
	}
	// Terminal submitted task older than 48h IS eligible (decoupled from accepted review_state).
	ageAt(now.Add(-49 * time.Hour).UnixMilli())
	if p := preview(); p.Rows != 128 || p.Bytes <= 0 {
		t.Fatal("submitted terminal >48h should be eligible", p)
	}
	review := TaskReview{TaskID: "t", AttemptID: "a", Decision: ReviewAccepted, Checks: []ReportCheck{{ID: "race", Outcome: "passed", Evidence: "verified"}}}
	receipt := ok(l.Review("accept", review))
	age()
	p := preview()
	if p.Rows != 128 || p.Bytes <= 0 || p.Applied || p != preview() {
		t.Fatal(p)
	}
	// Daytime window restriction has been removed; verify digest mismatch still fails
	// and daytime apply on a replica succeeds.
	daytimePath := filepath.Join(t.TempDir(), "daytime.db")
	exec("VACUUM INTO ?", daytimePath)
	daytimeDB := ledgerOK[*sql.DB](t)(openDB(daytimePath))
	if appliedDay := ledgerOK[retentionPlan](t)(retention(t.Context(), daytimeDB, now.Add(10*time.Hour), p.Digest)); !appliedDay.Applied {
		t.Fatal("expected daytime retention to succeed", appliedDay)
	}
	daytimeDB.Close()
	for _, q := range []string{
		"UPDATE task_outbox SET status='pending'",
		"UPDATE task_attempts SET ended_at=0",
		"UPDATE tasks SET updated_at=9999999999999",
		"INSERT INTO project_memory_proposals VALUES('p','project','tasks','slug',0,'','[]','pending','w','t','a',NULL,NULL)",
		"INSERT INTO task_requests(request_id,task_id,attempt_id,kind,blocking,prompt,native_request_id,dialog_fingerprint,status,version,created_at) VALUES('q','t','a','approval',1,'','','','open',1,1)",
	} {
		exec(q)
		if got := preview(); got.Rows != 0 {
			t.Fatal(q, got)
		}
		if _, err := retention(t.Context(), db, now, p.Digest); err == nil {
			t.Fatal("stale plan")
		}
		exec("DELETE FROM project_memory_proposals")
		exec("DELETE FROM task_requests")
		age()
	}
	path := filepath.Join(t.TempDir(), "replica.db")
	exec("VACUUM INTO ?", path)
	copyDB := ledgerOK[*sql.DB](t)(openDB(path))
	applied := ledgerOK[retentionPlan](t)(retention(t.Context(), copyDB, now, p.Digest))
	if !applied.Applied || preview() != p {
		t.Fatal("original modified")
	}
	copyDB.Close()
	restored := testLedgerAt(t, path)
	var n, seq, cursor int
	var integrity string
	if err := restored.db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatal(err, integrity)
	}
	if err := restored.db.QueryRow("SELECT count(*) FROM engine_events WHERE json_extract(event,'$.archived') IS NOT NULL").Scan(&n); err != nil || n != 128 {
		t.Fatal(n, err)
	}
	if err := restored.db.QueryRow("SELECT cursor,seq FROM engine_watermarks").Scan(&cursor, &seq); err != nil || cursor != 132 || seq != 132 {
		t.Fatal(cursor, seq, err)
	}
	var c engineChat
	if err := c.load(restored.db, w); err != nil || c.incomplete || c.cursor != 132 || c.status != "completed" {
		t.Fatal(c.cursor, c.status, err)
	}
	if ok(restored.Review("accept", review)).ScopeKey != receipt.ScopeKey {
		t.Fatal("lost receipt")
	}
	if got := ledgerOK[retentionPlan](t)(retention(t.Context(), restored.db, now, "")); got.Rows != 2 {
		t.Fatal(got)
	}
	sizes, _, err := storageSizes(t.Context(), db)
	if err != nil || sizes["engine_events"] <= 0 || poolStats(db).Transactions == 0 {
		t.Fatal(err, sizes, poolStats(db))
	}
}
func TestStorageBusyAndWatermarkRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	db := testLedgerAt(t, path).db
	other := ledgerOK[*sql.DB](t)(openObservedSQLite(sqliteURI(path, "_pragma=busy_timeout(1)")))
	defer other.Close()
	tx := ledgerOK[*sql.Tx](t)(db.Begin())
	defer tx.Rollback()
	ledgerOK[sql.Result](t)(tx.Exec("INSERT INTO engine_events VALUES('','a','h',1,5,2,'{}')"))
	if _, err := other.Exec("INSERT INTO kv VALUES('busy','test')"); err == nil || poolStats(other).Busy == 0 {
		t.Fatal(err, poolStats(other))
	}
	tx.Rollback()
	var cursor int
	if err := db.QueryRow(engineCursorSQL, "", "h", 1).Scan(&cursor); err != nil || cursor != 0 {
		t.Fatal(cursor, err)
	}
	var id, parent, n int
	var plan string
	rows := ledgerOK[*sql.Rows](t)(db.Query("EXPLAIN QUERY PLAN "+engineCursorSQL, "", "h", 1))
	defer rows.Close()
	var all string
	for rows.Next() {
		if err := rows.Scan(&id, &parent, &n, &plan); err != nil {
			t.Fatal(err)
		}
		all += plan
	}
	if !strings.Contains(all, "SEARCH engine_watermarks") {
		t.Fatal(all)
	}
}

func BenchmarkEngineWatermark(b *testing.B) {
	db, err := openDB(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<11786)
 INSERT INTO engine_events SELECT '','a','h',1,i,i,'{}' FROM n`); err != nil {
		b.Fatal(err)
	}
	for name, query := range map[string]string{"aggregate": "SELECT max(cursor),max(seq) FROM engine_events WHERE handle_id='h'", "watermark": "SELECT cursor,seq FROM engine_watermarks WHERE handle_id='h'"} {
		b.Run(name, func(b *testing.B) {
			var cursor, seq int
			for b.Loop() {
				if err := db.QueryRow(query).Scan(&cursor, &seq); err != nil || cursor != 11786 || seq != 11786 {
					b.Fatal(cursor, seq, err)
				}
			}
		})
	}
}

func TestToolActivityPreWriteTruncation(t *testing.T) {
	_, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w-trunc", "h-trunc", "t-trunc", "a-trunc")

	bigOutput := strings.Repeat("A", 32*1024)
	raw, err := MarshalEngineEvent(&ToolActivity{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: w.engineRef(), TurnID: "turn-trunc"},
			Sequence: 1,
		},
		ItemID: "tool-1",
		Type:   "shell",
		Phase:  "completed",
		Item:   json.RawMessage(`{"command":"cat big.log","aggregatedOutput":"` + bigOutput + `"}`),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if len(raw) <= maxToolActivityEventBytes {
		t.Fatalf("expected raw payload > 16KB, got %d", len(raw))
	}

	if _, err := sp.ledger.consumeEnginePage(*w, EngineEventPage{
		Records:    []EngineRecord{{Cursor: 1, Event: raw}},
		NextCursor: 1,
	}, SessionSnapshot{SessionRef: w.engineRef(), Sequence: 1}); err != nil {
		t.Fatalf("consumeEnginePage: %v", err)
	}

	var stored []byte
	if err := sp.db.QueryRow("SELECT event FROM engine_events WHERE handle_id=? AND cursor=1", w.HandleID).Scan(&stored); err != nil {
		t.Fatalf("select stored event: %v", err)
	}
	if len(stored) > maxToolActivityEventBytes {
		t.Fatalf("stored toolActivity = %d bytes, want <= %d", len(stored), maxToolActivityEventBytes)
	}
	decoded, err := UnmarshalEngineEvent(stored)
	if err != nil {
		t.Fatalf("unmarshal truncated event: %v", err)
	}
	ta, ok := decoded.(*ToolActivity)
	if !ok {
		t.Fatalf("expected *ToolActivity, got %T", decoded)
	}
	var item struct {
		Command          string `json:"command"`
		AggregatedOutput string `json:"aggregatedOutput"`
		Truncated        bool   `json:"truncated"`
		OriginalBytes    int    `json:"originalBytes"`
	}
	if err := json.Unmarshal(ta.Item, &item); err != nil {
		t.Fatalf("unmarshal truncated item: %v", err)
	}
	if !item.Truncated || item.OriginalBytes != len(raw) || !strings.Contains(item.AggregatedOutput, "[truncated]") {
		t.Fatalf("unexpected truncated item: %+v", item)
	}
}

func TestStorageAutoGCCompacts48hToolAndDeletes7dDelta(t *testing.T) {
	l, w := failureWorker(t)
	db := l.db

	// Verify new DB has PRAGMA auto_vacuum=INCREMENTAL (2).
	var autoVac int
	if err := db.QueryRow("PRAGMA auto_vacuum").Scan(&autoVac); err != nil || autoVac != 2 {
		t.Fatalf("PRAGMA auto_vacuum = %d (err=%v), want 2 (INCREMENTAL)", autoVac, err)
	}

	now := time.Date(2026, 12, 14, 14, 0, 0, 0, time.Local)
	events := []EngineEvent{
		&Ready{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 1}, RunInfo: RunInfo{Model: "m"}},
		&Delta{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 2}, ItemID: "i1", Text: "short delta"},
		&Delta{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 3}, ItemID: "i2", Text: strings.Repeat("x", 1500)},
		&ToolActivity{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 4}, ItemID: "tool1", Type: "shell", Phase: "completed", Item: json.RawMessage(`{"aggregatedOutput":"` + strings.Repeat("y", 2000) + `"}`)},
		&Fault{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 5}, Code: "diag", Message: "note"},
		&TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 6}, Status: "completed", FinalText: "final answer"},
	}
	for i, ev := range events {
		raw := ledgerOK[[]byte](t)(MarshalEngineEvent(ev))
		ledgerOK[sql.Result](t)(db.Exec("INSERT INTO engine_events VALUES(?,?,?,?,?,?,?)", w.Machine, w.AttemptID, w.HandleID, w.Epoch, i+1, i+1, raw))
	}
	ledgerOK[TaskReceipt](t)(l.Report(ReportPayloadV1{EventID: "result", TaskID: "t", AttemptID: "a", Seq: 1, Kind: "result", Summary: "done"}))
	exec := func(q string, args ...any) { t.Helper(); ledgerOK[sql.Result](t)(db.Exec(q, args...)) }
	setAge := func(d time.Duration) {
		ts := now.Add(-d).UnixMilli()
		exec("UPDATE tasks SET updated_at=?", ts)
		exec("UPDATE task_attempts SET ended_at=?", ts)
		exec("UPDATE task_outbox SET status='delivered'")
	}

	// At 50h old (>48h, <7d): toolActivity compacted, deltas preserved.
	setAge(50 * time.Hour)
	plan1 := ledgerOK[retentionPlan](t)(runStorageGC(t.Context(), db, now, 500, 5))
	if plan1.DeletedDeltas != 0 || plan1.CompactedRows != 1 || !plan1.Applied {
		t.Fatalf("at 50h: expected 0 deleted deltas, 1 compacted toolActivity, got %+v", plan1)
	}
	var deltaCount int
	if err := db.QueryRow("SELECT count(*) FROM engine_events WHERE json_extract(event,'$.kind')='delta'").Scan(&deltaCount); err != nil || deltaCount != 2 {
		t.Fatalf("at 50h: delta count = %d (err=%v), want 2", deltaCount, err)
	}

	// At 8d old (>7d): both delta rows deleted; ready, compacted toolActivity, fault, turnCompleted preserved.
	setAge(8 * 24 * time.Hour)
	plan2 := ledgerOK[retentionPlan](t)(runStorageGC(t.Context(), db, now, 1, 5))
	if plan2.DeletedDeltas != 2 || !plan2.Applied {
		t.Fatalf("at 8d: expected 2 deleted deltas across batches, got %+v", plan2)
	}
	if err := db.QueryRow("SELECT count(*) FROM engine_events WHERE json_extract(event,'$.kind')='delta'").Scan(&deltaCount); err != nil || deltaCount != 0 {
		t.Fatalf("at 8d: delta count = %d (err=%v), want 0", deltaCount, err)
	}
	var preserved int
	if err := db.QueryRow("SELECT count(*) FROM engine_events WHERE json_extract(event,'$.kind') IN ('ready','toolActivity','fault','turnCompleted')").Scan(&preserved); err != nil || preserved != 4 {
		t.Fatalf("preserved non-delta rows = %d (err=%v), want 4", preserved, err)
	}
}

func TestAutoStorageGCBackgroundAndPostWithoutDigest(t *testing.T) {
	srv, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w-gc", "h-gc", "t-gc", "a-gc")
	for i := 1; i <= 5; i++ {
		var ev EngineEvent = &Delta{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn-gc"}, Sequence: uint64(i)},
			ItemID:      "i",
			Text:        strings.Repeat("z", 1000),
		}
		if i == 5 {
			ev = &TurnCompleted{
				EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn-gc"}, Sequence: uint64(i)},
				Status:      "completed",
				FinalText:   "done",
			}
		}
		raw := ledgerOK[[]byte](t)(MarshalEngineEvent(ev))
		ledgerOK[sql.Result](t)(sp.db.Exec("INSERT INTO engine_events VALUES(?,?,?,?,?,?,?)", w.Machine, w.AttemptID, w.HandleID, w.Epoch, i, i, raw))
	}
	ledgerOK[TaskReceipt](t)(sp.ledger.Report(ReportPayloadV1{EventID: "res-gc", TaskID: w.TaskID, AttemptID: w.AttemptID, Seq: 1, Kind: "result", Summary: "done"}))
	oldTS := time.Now().Add(-10 * 24 * time.Hour).UnixMilli()
	ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE tasks SET updated_at=? WHERE task_id=?", oldTS, w.TaskID))
	ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE task_attempts SET ended_at=? WHERE attempt_id=?", oldTS, w.AttemptID))
	ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE task_outbox SET status='delivered' WHERE task_id=?", w.TaskID))
	sp.mu.Lock()
	w.Ended = true
	sp.markWorkerDirtyLocked(w.Name)
	_ = sp.saveLocked()
	sp.mu.Unlock()

	// POST /api/super/ledger/storage without digest should succeed directly (no 400 or 01:00-05:00 restriction).
	req := httptest.NewRequest("POST", "/api/super/ledger/storage", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	srv.ledgerStorage(rec, req)
	if rec.Code != 200 {
		t.Fatalf("POST /api/super/ledger/storage without digest = %d: %s", rec.Code, rec.Body.String())
	}
	var got retentionPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.Applied || got.DeletedDeltas != 4 {
		t.Fatalf("expected 4 deleted deltas, got %+v", got)
	}

	// Verify autoStorageGC background goroutine runs and exits cleanly on ctx cancel.
	prevDelay, prevInterval := storageGCInitialDelay, storageGCInterval
	storageGCInitialDelay = 5 * time.Millisecond
	storageGCInterval = 20 * time.Millisecond
	defer func() {
		storageGCInitialDelay = prevDelay
		storageGCInterval = prevInterval
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sp.autoStorageGC(ctx)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("autoStorageGC did not exit on ctx cancel")
	}
}

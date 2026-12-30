package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetentionReplica(t *testing.T) {
	t.Parallel()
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
		"INSERT INTO task_requests(request_id,task_id,attempt_id,kind,blocking,prompt,native_request_id,dialog_fingerprint,status,version,created_at) VALUES('q','t','a','approval',1,'','','','open',1,1)",
	} {
		exec(q)
		if got := preview(); got.Rows != 0 {
			t.Fatal(q, got)
		}
		if _, err := retention(t.Context(), db, now, p.Digest); err == nil {
			t.Fatal("stale plan")
		}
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
	t.Parallel()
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
	t.Parallel()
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

func TestStorageGCCandidateScansLeaveWriterFree(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	writer := ledgerOK[*sql.Conn](t)(sp.db.Conn(t.Context()))
	defer writer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	// With no candidates, both scans must finish while the sole writer is held.
	if _, err := sp.runStorageGCBatch(ctx, time.Now(), 1); err != nil {
		t.Fatal(err)
	}
}

func TestStorageGCReclaimsIdleFreelist(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	pragma := func(name string) int {
		t.Helper()
		var n int
		if err := sp.db.QueryRow("PRAGMA " + name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Each overflow page uses four bytes for the next page number.
	ledgerOK[sql.Result](t)(sp.db.Exec("INSERT INTO kv VALUES('old',zeroblob(?))", 512*(pragma("page_size")-4)))
	ledgerOK[sql.Result](t)(sp.db.Exec("DELETE FROM kv WHERE k='old'"))
	if n := pragma("freelist_count"); n != 512 {
		t.Fatalf("fixture has %d free pages, want 512", n)
	}
	for i := 0; i < 2; i++ {
		plan := ledgerOK[retentionPlan](t)(sp.runStorageGC(t.Context(), time.Now(), 1, 5))
		if n := pragma("freelist_count"); n != 256 || plan.Rows != 0 || plan.Applied {
			t.Fatalf("idle cycle %d: free=%d, plan=%+v", i, n, plan)
		}
	}
}

func TestStorageAutoGCCompacts48hToolAndDeletes7dDelta(t *testing.T) {
	t.Parallel()
	l, w := failureWorker(t)
	db := l.db
	sp := &Super{db: db}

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
	plan1 := ledgerOK[retentionPlan](t)(sp.runStorageGC(t.Context(), now, 500, 5))
	if plan1.DeletedDeltas != 0 || plan1.CompactedRows != 1 || !plan1.Applied {
		t.Fatalf("at 50h: expected 0 deleted deltas, 1 compacted toolActivity, got %+v", plan1)
	}
	var deltaCount int
	if err := db.QueryRow("SELECT count(*) FROM engine_events WHERE json_extract(event,'$.kind')='delta'").Scan(&deltaCount); err != nil || deltaCount != 2 {
		t.Fatalf("at 50h: delta count = %d (err=%v), want 2", deltaCount, err)
	}

	// At 8d old (>7d): both delta rows deleted; ready, compacted toolActivity, fault, turnCompleted preserved.
	setAge(8 * 24 * time.Hour)
	plan2 := ledgerOK[retentionPlan](t)(sp.runStorageGC(t.Context(), now, 1, 5))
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

func TestOpenDBMigratesLegacyAutoVacuumAndShrinksPages(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "legacy.db")

	// Construct a legacy SQLite file with auto_vacuum=0 (NONE) and freed pages.
	rawDB, err := sql.Open("sqlite", sqliteURI(path, "_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	if _, err := rawDB.Exec(`
		PRAGMA auto_vacuum=NONE;
		CREATE TABLE legacy_junk (id INTEGER PRIMARY KEY, payload TEXT);
	`); err != nil {
		rawDB.Close()
		t.Fatalf("init legacy table: %v", err)
	}
	blob := strings.Repeat("x", 4096)
	for i := 0; i < 120; i++ {
		if _, err := rawDB.Exec("INSERT INTO legacy_junk(payload) VALUES(?)", blob); err != nil {
			rawDB.Close()
			t.Fatalf("insert legacy row %d: %v", i, err)
		}
	}
	if _, err := rawDB.Exec("DELETE FROM legacy_junk"); err != nil {
		rawDB.Close()
		t.Fatalf("delete legacy rows: %v", err)
	}
	var modeBefore int
	if err := rawDB.QueryRow("PRAGMA auto_vacuum").Scan(&modeBefore); err != nil || modeBefore != 0 {
		rawDB.Close()
		t.Fatalf("expected legacy auto_vacuum=0, got %d (err=%v)", modeBefore, err)
	}
	var freelistBefore int
	if err := rawDB.QueryRow("PRAGMA freelist_count").Scan(&freelistBefore); err != nil || freelistBefore == 0 {
		rawDB.Close()
		t.Fatalf("expected non-zero freelist pages in legacy db, got %d (err=%v)", freelistBefore, err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	// openDB should automatically migrate auto_vacuum to 2 (INCREMENTAL) via VACUUM.
	db, err := openDB(path)
	if err != nil {
		t.Fatalf("openDB on legacy db: %v", err)
	}
	defer db.Close()

	var modeAfter int
	if err := db.QueryRow("PRAGMA auto_vacuum").Scan(&modeAfter); err != nil || modeAfter != 2 {
		t.Fatalf("expected migrated auto_vacuum=2, got %d (err=%v)", modeAfter, err)
	}

	// Now allocate and delete pages again, and verify PRAGMA incremental_vacuum truly shrinks page_count.
	for i := 0; i < 120; i++ {
		if _, err := db.Exec("INSERT INTO kv(k,v) VALUES(?,?)", "junk-"+string(rune('a'+i%26))+"-"+strings.Repeat("k", 4)+string(rune(i/26+'a')), blob); err != nil {
			t.Fatalf("insert kv junk %d: %v", i, err)
		}
	}
	var pagesWithData int
	if err := db.QueryRow("PRAGMA page_count").Scan(&pagesWithData); err != nil {
		t.Fatalf("page_count with data: %v", err)
	}
	if _, err := db.Exec("DELETE FROM kv WHERE k LIKE 'junk-%'"); err != nil {
		t.Fatalf("delete kv junk: %v", err)
	}
	var freelistAfterDelete int
	if err := db.QueryRow("PRAGMA freelist_count").Scan(&freelistAfterDelete); err != nil || freelistAfterDelete == 0 {
		t.Fatalf("expected freelist_count > 0 after delete, got %d (err=%v)", freelistAfterDelete, err)
	}
	if _, err := db.Exec("PRAGMA incremental_vacuum"); err != nil {
		t.Fatalf("PRAGMA incremental_vacuum: %v", err)
	}
	var pagesAfterVacuum int
	if err := db.QueryRow("PRAGMA page_count").Scan(&pagesAfterVacuum); err != nil {
		t.Fatalf("page_count after incremental_vacuum: %v", err)
	}
	if pagesAfterVacuum >= pagesWithData {
		t.Fatalf("expected PRAGMA incremental_vacuum to shrink page_count: before=%d after=%d", pagesWithData, pagesAfterVacuum)
	}

	// Verify retention preview reports auto_vacuum=2 without warning.
	plan, err := retention(t.Context(), db, time.Now(), "")
	if err != nil {
		t.Fatalf("retention preview: %v", err)
	}
	if plan.AutoVacuum != 2 || plan.AutoVacuumMode != "INCREMENTAL" || plan.AutoVacuumWarning != "" {
		t.Fatalf("unexpected auto_vacuum preview on migrated db: %+v", plan)
	}
}

func TestRetentionPreviewReportsAutoVacuumWarning(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "no-autovac.db")
	rawDB, err := sql.Open("sqlite", sqliteURI(path, "_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer rawDB.Close()
	if _, err := rawDB.Exec("PRAGMA auto_vacuum=NONE; CREATE TABLE t(id INTEGER);"); err != nil {
		t.Fatalf("init db: %v", err)
	}
	var plan retentionPlan
	populateAutoVacuumInfo(t.Context(), rawDB, &plan)
	if plan.AutoVacuum != 0 || plan.AutoVacuumMode != "NONE" || plan.AutoVacuumWarning == "" {
		t.Fatalf("expected warning for auto_vacuum=0, got %+v", plan)
	}
}

func TestOpenDBJournalSizeLimitAndPassiveWALCheckpoint(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "wal-limit.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	var limit int64
	if err := db.QueryRow("PRAGMA journal_size_limit").Scan(&limit); err != nil || limit != 16777216 {
		t.Fatalf("PRAGMA journal_size_limit = %d (err=%v), want 16777216", limit, err)
	}

	// Write enough data to grow the WAL file past a small test threshold.
	blob := strings.Repeat("w", 4096)
	for i := 0; i < 32; i++ {
		if _, err := db.Exec("INSERT INTO kv(k,v) VALUES(?,?)", "wal-test-"+string(rune('a'+i%26))+string(rune('0'+i/26)), blob); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	prevThreshold := storageWALCheckpointThreshold
	defer func() { storageWALCheckpointThreshold = prevThreshold }()

	// Above WAL size -> should not trigger.
	storageWALCheckpointThreshold = 64 << 20
	triggered, _, _, _, err := maybeCheckpointWAL(t.Context(), db)
	if err != nil || triggered {
		t.Fatalf("high threshold: triggered=%v err=%v, want false/nil", triggered, err)
	}

	storageWALCheckpointThreshold = ledgerOK[os.FileInfo](t)(os.Stat(path + "-wal")).Size()
	if triggered, _, _, _, err := maybeCheckpointWAL(t.Context(), db); err != nil || triggered {
		t.Fatalf("equal threshold: triggered=%v err=%v, want false/nil", triggered, err)
	}

	// Below WAL size -> should trigger PASSIVE checkpoint and checkpoint frames.
	storageWALCheckpointThreshold = 1024
	triggered, busy, logFrames, checkpointed, err := maybeCheckpointWAL(t.Context(), db)
	if err != nil || !triggered || busy != 0 || logFrames <= 0 || checkpointed != logFrames {
		t.Fatalf("low threshold: triggered=%v busy=%d log=%d checkpointed=%d err=%v", triggered, busy, logFrames, checkpointed, err)
	}
}

func TestRetentionNarrowedExclusions(t *testing.T) {
	t.Parallel()
	l, w := failureWorker(t)
	db := l.db
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local)
	old := now.AddDate(0, 0, -10).UnixMilli()
	recent := now.Add(-12 * time.Hour).UnixMilli()
	exec := func(q string, args ...any) { t.Helper(); ledgerOK[sql.Result](t)(db.Exec(q, args...)) }

	for i, ev := range []EngineEvent{
		&Ready{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "t1"}, Sequence: 1}, RunInfo: RunInfo{Model: "m"}},
		&Delta{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "t1"}, Sequence: 2}, ItemID: "d1", Text: strings.Repeat("d", 1200)},
		&ToolActivity{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "t1"}, Sequence: 3}, ItemID: "tool1", Type: "shell", Phase: "completed", Item: json.RawMessage(`{"aggregatedOutput":"` + strings.Repeat("t", 1200) + `"}`)},
		&Fault{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "t1"}, Sequence: 4}, Code: "diag", Message: "keep"},
		&TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "t1"}, Sequence: 5}, Status: "completed", FinalText: "ok"},
	} {
		raw := ledgerOK[[]byte](t)(MarshalEngineEvent(ev))
		exec("INSERT INTO engine_events VALUES(?,?,?,?,?,?,?)", w.Machine, w.AttemptID, w.HandleID, w.Epoch, i+1, i+1, raw)
	}
	ledgerOK[TaskReceipt](t)(l.Report(ReportPayloadV1{EventID: "res", TaskID: "t", AttemptID: "a", Seq: 1, Kind: "result", Summary: "done"}))
	exec("UPDATE tasks SET updated_at=?", old)
	exec("UPDATE task_attempts SET ended_at=?", old)
	exec("UPDATE task_outbox SET status='delivered'")

	preview := func() retentionPlan {
		t.Helper()
		return ledgerOK[retentionPlan](t)(retention(t.Context(), db, now, ""))
	}

	// Shared handle_id blocks only when related task y is active or ended_at >= cutoff.
	ledgerOK[TaskReceipt](t)(l.Dispatch("d2", DispatchContractV1{TaskID: "t2", ThreadID: mainThread, Role: "worker", ContractVersion: 1, Goal: "followup"}))
	ledgerOK[TaskReceipt](t)(l.StartAttempt("s2", AttemptSpec{TaskID: "t2", AttemptID: "a2", Driver: appDriver, HandleID: w.HandleID, Epoch: w.Epoch, Machine: w.Machine, Engine: "codex", WorkerName: w.Name}))
	// Active y (status=starting, ended_at=0) -> blocks.
	if p := preview(); p.Rows != 0 {
		t.Fatalf("active shared handle task y must block retention, got %+v", p)
	}
	// Recently ended y (ended_at >= cutoff) -> blocks.
	exec("UPDATE task_attempts SET status='completed',ended_at=? WHERE attempt_id='a2'", recent)
	if p := preview(); p.Rows != 0 {
		t.Fatalf("recent shared handle task y must block retention, got %+v", p)
	}
	// Old ended y (ended_at < cutoff) -> eligible!
	exec("UPDATE task_attempts SET status='completed',ended_at=? WHERE attempt_id='a2'", old)
	if p := preview(); p.Rows != 2 {
		t.Fatalf("old ended shared handle task y should allow retention, got %+v", p)
	}
}

func TestStorageGCPrunes14dEngineEventsAndCompletedChildren(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	old16d := now.Add(-16 * 24 * time.Hour).UnixMilli()
	old10d := now.Add(-10 * 24 * time.Hour).UnixMilli()
	exec := func(q string, args ...any) { t.Helper(); ledgerOK[sql.Result](t)(sp.db.Exec(q, args...)) }

	seedTask := func(prefix string, ageMS int64, reviewOf string) *Worker {
		w := seedEngineTestWorker(t, sp, "w-"+prefix, "h-"+prefix, "t-"+prefix, "a-"+prefix)
		if reviewOf != "" {
			exec("UPDATE tasks SET review_of_task_id=? WHERE task_id=?", reviewOf, w.TaskID)
		}
		for i, ev := range []EngineEvent{
			&Ready{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 1}, RunInfo: RunInfo{Model: "m"}},
			&Delta{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 2}, ItemID: "d", Text: strings.Repeat("d", 100)},
			&TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 3}, Status: "completed", FinalText: "ok"},
		} {
			raw := ledgerOK[[]byte](t)(MarshalEngineEvent(ev))
			exec("INSERT INTO engine_events VALUES(?,?,?,?,?,?,?)", w.Machine, w.AttemptID, w.HandleID, w.Epoch, i+1, i+1, raw)
		}
		ledgerOK[TaskReceipt](t)(sp.ledger.Report(ReportPayloadV1{EventID: "res-" + prefix, TaskID: w.TaskID, AttemptID: w.AttemptID, Seq: 1, Kind: "result", Summary: "done"}))
		exec("UPDATE tasks SET updated_at=? WHERE task_id=?", ageMS, w.TaskID)
		exec("UPDATE task_attempts SET ended_at=? WHERE attempt_id=?", ageMS, w.AttemptID)
		exec("UPDATE task_outbox SET status='delivered' WHERE task_id=?", w.TaskID)
		sp.mu.Lock()
		w.Ended = true
		sp.markWorkerDirtyLocked(w.Name)
		_ = sp.saveLocked()
		sp.mu.Unlock()
		return w
	}

	parent := seedTask("old", old16d, "")
	child := seedTask("rev", old16d, parent.TaskID)
	recent := seedTask("10d", old10d, "")

	plan := ledgerOK[retentionPlan](t)(sp.runStorageGC(t.Context(), now, 500, 10))
	if plan.PrunedEvents != 4 || plan.DeletedDeltas != 3 {
		t.Fatalf("expected 3 deleted deltas (10d+16d) and 4 pruned non-delta 16d events, got %+v", plan)
	}
	count := func(handle string) int {
		var n int
		if err := sp.db.QueryRow("SELECT count(*) FROM engine_events WHERE handle_id=?", handle).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(parent.HandleID) != 0 || count(child.HandleID) != 0 {
		t.Fatalf("expected 16d terminal parent/child engine_events pruned: parent=%d child=%d", count(parent.HandleID), count(child.HandleID))
	}
	if count(recent.HandleID) != 2 {
		t.Fatalf("expected 10d task to keep ready+turnCompleted (2 rows), got %d", count(recent.HandleID))
	}
	// engine_watermarks must remain intact for pruned handles.
	var wmCursor int
	if err := sp.db.QueryRow("SELECT cursor FROM engine_watermarks WHERE handle_id=?", parent.HandleID).Scan(&wmCursor); err != nil || wmCursor != 3 {
		t.Fatalf("watermark missing or altered after pruning: cursor=%d err=%v", wmCursor, err)
	}
}

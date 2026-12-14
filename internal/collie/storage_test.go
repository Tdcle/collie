package collie

import (
	"database/sql"
	"encoding/json"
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
	if _, err := retention(t.Context(), db, now.Add(6*time.Hour), p.Digest); err == nil {
		t.Fatal("daytime")
	}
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

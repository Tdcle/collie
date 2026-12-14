package collie

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOneShotOffTimersAutoPrunedAndRecurringKept(t *testing.T) {
	dir := t.TempDir()
	sp, err := newSuper(&Server{home: dir}, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	defer sp.closeDB()

	now := time.Now().Truncate(time.Second)
	oneShot := &Timer{ID: "m1", Spec: "in 5s", Thread: mainThread, Text: "once", NextRun: now.Add(-time.Second), Enabled: true}
	recurring := &Timer{ID: "m2", Spec: "every 5m", Thread: mainThread, Text: "repeat", NextRun: now.Add(-time.Second), Enabled: true}
	oldOffOneShot := &Timer{ID: "m3", Spec: "in 10m", Thread: mainThread, Text: "stale off", NextRun: now.Add(-time.Hour), Enabled: false}
	offRecurring := &Timer{ID: "m4", Spec: "daily 09:00", Thread: mainThread, Text: "paused daily", NextRun: now.Add(time.Hour), Enabled: false}

	sp.mu.Lock()
	sp.st.Timers = []*Timer{oneShot, recurring, oldOffOneShot, offRecurring}
	sp.changed()
	if err := sp.saveLocked(); err != nil {
		sp.mu.Unlock()
		t.Fatalf("saveLocked seed: %v", err)
	}

	sp.collectDueTimersLocked(now)
	if err := sp.saveLocked(); err != nil {
		sp.mu.Unlock()
		t.Fatalf("saveLocked after collect: %v", err)
	}
	remaining := make(map[string]*Timer, len(sp.st.Timers))
	for _, tm := range sp.st.Timers {
		remaining[tm.ID] = tm
	}
	sp.mu.Unlock()

	if _, ok := remaining["m1"]; ok {
		t.Fatalf("fired one-shot timer m1 should be auto-deleted")
	}
	if _, ok := remaining["m3"]; ok {
		t.Fatalf("historical off one-shot timer m3 should be swept")
	}
	if tm, ok := remaining["m2"]; !ok || !tm.Enabled || !tm.NextRun.After(now) {
		t.Fatalf("recurring timer m2 should be retained and advanced, got %+v", tm)
	}
	if _, ok := remaining["m4"]; !ok {
		t.Fatalf("paused recurring timer m4 should be preserved")
	}

	// Verify SQLite table also deleted m1 and m3.
	var count int
	if err := sp.db.QueryRow("SELECT count(*) FROM timers WHERE id IN ('m1','m3')").Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected m1/m3 deleted from sqlite timers table, count=%d err=%v", count, err)
	}
}

func TestStartupPrunesHistoricalOffOneShotTimers(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	now := time.Now()
	st := defaultState(dir)
	st.Timers = []*Timer{
		{ID: "m10", Spec: "in 1m", Thread: mainThread, Text: "old one-shot", NextRun: now.Add(-time.Hour), Enabled: false},
		{ID: "m11", Spec: "every 10m", Thread: mainThread, Text: "paused recurring", NextRun: now.Add(time.Hour), Enabled: false},
		{ID: "m12", Spec: "in 1h", Thread: mainThread, Text: "future one-shot", NextRun: now.Add(time.Hour), Enabled: true},
	}
	if err := saveState(db, st, nil); err != nil {
		t.Fatalf("saveState: %v", err)
	}
	db.Close()

	sp, err := newSuper(&Server{home: dir}, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	defer sp.closeDB()

	ids := map[string]bool{}
	for _, tm := range sp.st.Timers {
		ids[tm.ID] = true
	}
	if ids["m10"] {
		t.Fatalf("expected startup to prune historical off one-shot m10")
	}
	if !ids["m11"] || !ids["m12"] {
		t.Fatalf("expected m11 (paused recurring) and m12 (active one-shot) to remain, got %v", ids)
	}
}

func TestCLIDBSQLReadOnlyAndWriteRejected(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	if _, err := db.Exec("INSERT INTO kv(k,v) VALUES('alpha','1'),('beta','2')"); err != nil {
		t.Fatalf("seed kv: %v", err)
	}
	db.Close()

	// 1. Table output succeeds.
	var tableBuf bytes.Buffer
	if err := runDBSQL(&tableBuf, dbPath, "SELECT k, v FROM kv ORDER BY k", false); err != nil {
		t.Fatalf("runDBSQL table: %v", err)
	}
	out := tableBuf.String()
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "beta") {
		t.Fatalf("unexpected table output: %q", out)
	}

	// 2. JSON output succeeds.
	var jsonBuf bytes.Buffer
	if err := runDBSQL(&jsonBuf, dbPath, "SELECT k, v FROM kv ORDER BY k", true); err != nil {
		t.Fatalf("runDBSQL json: %v", err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(jsonBuf.Bytes(), &rows); err != nil {
		t.Fatalf("unmarshal json: %v (raw=%q)", err, jsonBuf.String())
	}
	if len(rows) != 2 || rows[0]["k"] != "alpha" || rows[1]["v"] != "2" {
		t.Fatalf("unexpected json rows: %+v", rows)
	}

	// 3. Write / multi-statement / write-PRAGMA queries must be rejected.
	writeQueries := []string{
		"DELETE FROM kv",
		"UPDATE kv SET v='hacked'",
		"INSERT INTO kv(k,v) VALUES('gamma','3')",
		"DROP TABLE kv",
		"PRAGMA query_only=OFF",
		"SELECT 1; DELETE FROM kv",
	}
	for _, q := range writeQueries {
		var buf bytes.Buffer
		if err := runDBSQL(&buf, dbPath, q, false); err == nil {
			t.Fatalf("expected write query %q to be rejected", q)
		}
	}

	// Verify DB was not modified.
	var verifyBuf bytes.Buffer
	if err := runDBSQL(&verifyBuf, dbPath, "SELECT count(*) AS n FROM kv", true); err != nil {
		t.Fatalf("verify count: %v", err)
	}
	var countRows []map[string]any
	if err := json.Unmarshal(verifyBuf.Bytes(), &countRows); err != nil || len(countRows) != 1 || countRows[0]["n"] != float64(2) {
		t.Fatalf("expected kv count=2 untouched, got %+v err=%v", countRows, err)
	}
}

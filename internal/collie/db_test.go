package collie

import (
	"encoding/json"
	"net/http/httptest"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Everything the super-agent keeps must survive a restart.
func TestStateRoundTrip(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().Truncate(time.Second)

	st := defaultState("/home/x")
	st.Seq = 7
	st.Triggers = append(st.Triggers, &Trigger{ID: "t1", Source: "chat", Thread: mainThread, Text: "hi", At: now, Status: "queued"})
	st.Threads[mainThread] = &Thread{ID: mainThread, LastAt: now}
	st.Workers["w1"] = &Worker{Name: "w1", Kind: "claude", CreatedAt: now, Status: "working"}
	st.Entries = append(st.Entries, &Entry{ID: "e2", Role: "collie", Thread: mainThread, Text: "ok", At: now})
	st.Timers = append(st.Timers, &Timer{ID: "m3", Spec: "daily 09:00", Text: "check", NextRun: now, Enabled: true})
	st.Settings.RouterKind = "codex"
	if err := saveState(db, st, nil); err != nil {
		t.Fatal(err)
	}

	got, err := loadState(db, "/home/x")
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq != 7 || len(got.Triggers) != 1 || got.Workers["w1"] == nil || len(got.Entries) != 1 || len(got.Timers) != 1 || got.Settings.RouterKind != "codex" {
		t.Fatalf("lost state: seq=%d triggers=%d workers=%v entries=%d timers=%d router=%q",
			got.Seq, len(got.Triggers), got.Workers, len(got.Entries), len(got.Timers), got.Settings.RouterKind)
	}

	if err := saveState(db, got, []string{"m3"}); err != nil {
		t.Fatal(err)
	}
	got, _ = loadState(db, "/home/x")
	if len(got.Timers) != 0 {
		t.Fatalf("deleted timer came back")
	}
}

func TestLoadStateRetiresLegacyWorkers(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	workers := []Worker{
		{Name: "old-agy", Kind: "agy", Driver: "legacy"},
		{Name: "old-codex", Kind: "codex", Driver: "legacy"},
		{Name: "old-pi", Kind: "pi"}, // Older rows omit the driver.
		{Name: "old-pi-rpc", Kind: "pi", Driver: "rpc"},
		{Name: "live-claude", Kind: "claude", Driver: "legacy"},
		{Name: "live-codex", Kind: "codex", Driver: appDriver},
	}
	for _, w := range workers {
		w.Status, w.Task, w.LastReport = "working", "task "+w.Name, "report "+w.Name
		raw, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.sp.db.Exec("INSERT INTO workers(name,created_at,data) VALUES(?,0,?)", w.Name, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	f.sp.st, err = loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	h := f.hub.Routes()
	var notebook notebookView
	notebookResponse(t, h, "GET", notebookURL, "fixture", "", 200, &notebook)
	active := map[string]bool{}
	for _, w := range notebook.Active.Workers {
		active[w.Name] = true
	}
	for _, name := range []string{"live-claude", "live-codex"} {
		if w := f.sp.st.Workers[name]; w == nil || w.Ended || w.Status != "working" || !active[name] {
			t.Errorf("%s should remain active: %+v, notebook=%v", name, w, active)
		}
	}
	for _, name := range []string{"old-agy", "old-codex", "old-pi", "old-pi-rpc"} {
		if w := f.sp.st.Workers[name]; w == nil || !w.Ended || w.Status != "gone" || active[name] {
			t.Errorf("%s should be retired: %+v, notebook=%v", name, w, active)
		}
		// Force the detail route to read the persisted history.
		delete(f.sp.st.Workers, name)
		var detail struct{ Worker Worker }
		notebookResponse(t, h, "GET", "/api/super/worker/"+name, "fixture", "", 200, &detail)
		w := detail.Worker
		if !w.Ended || w.Status != "gone" || w.Task != "task "+name || w.LastReport != "report "+name {
			t.Errorf("stored detail for %s: %+v", name, w)
		}
	}
	var live int
	if err := f.sp.db.QueryRow(`SELECT count(*) FROM workers WHERE COALESCE(json_extract(data,'$.ended'),0)=0`).Scan(&live); err != nil || live != 2 {
		t.Fatalf("persisted active workers = %d, want 2 (err=%v)", live, err)
	}
	// Attempting to spawn a retired pi worker must return a clear unsupported error.
	res := f.post(t, "spawn", map[string]string{"name": "try-pi", "kind": "pi", "machine": "win", "task": "test"}, 400)
	if msg, _ := res["error"].(string); !strings.Contains(msg, "no longer supported") {
		t.Fatalf("expected unsupported error for pi spawn, got: %v", res)
	}
}

func TestLegacyExecutionSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	legacy := map[string]any{
		"reply_chars": 800, "reply_words": 400, "stall_minutes": 12,
		"paused": true, "ask_permissions": true, "bypass": false,
	}
	settings := map[string]any{"router_kind": "codex", "router_machine": "offline", "worker_model": "old-model"}
	for key, value := range legacy {
		settings[key] = value
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.db.Exec("INSERT OR REPLACE INTO kv(k,v) VALUES('settings',?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	f.sp.st, err = loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	check := func(settings map[string]any, model string) {
		t.Helper()
		if settings["router_kind"] != "codex" || settings["worker_model"] != model {
			t.Fatalf("lost active settings: %v", settings)
		}
		for key := range legacy {
			if _, ok := settings[key]; ok {
				t.Errorf("legacy field %s survived: %v", key, settings)
			}
		}
	}
	req := httptest.NewRequest("GET", "/api/super/settings", nil)
	req.Header.Set("Authorization", "Bearer fixture")
	rec := httptest.NewRecorder()
	f.api.ServeHTTP(rec, req)
	var response struct{ Settings map[string]any }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); rec.Code != 200 || err != nil {
		t.Fatalf("GET settings: %d %s", rec.Code, rec.Body)
	}
	check(response.Settings, "old-model")

	post := func(fields map[string]any, model string) {
		t.Helper()
		result := f.post(t, "settings", map[string]any{"settings": fields, "restart": true}, 200)
		if result["restarted"] != false {
			t.Fatal("unexpected router restart", result)
		}
		check(result["settings"].(map[string]any), model)
	}
	post(legacy, "old-model")
	settings["worker_model"] = "new-model"
	post(settings, "new-model")

	if err := f.sp.db.QueryRow("SELECT v FROM kv WHERE k='settings'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	check(saved, "new-model")
}

func TestSchemaIndexesExist(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='index'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		have[name] = true
	}
	for _, want := range []string{"triggers_n", "entries_n", "threads_last_at", "workers_created_at"} {
		if !have[want] {
			t.Fatalf("missing index %q (have: %v)", want, have)
		}
	}
}

func TestIncrementalSaveStateDelta(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().Truncate(time.Second)

	st := defaultState("/home/x")
	st.Seq = 10
	st.Triggers = []*Trigger{
		{ID: "t1", Source: "chat", Thread: mainThread, Text: "old1", At: now, Status: "queued"},
		{ID: "t2", Source: "chat", Thread: mainThread, Text: "old2", At: now, Status: "queued"},
	}
	st.Entries = []*Entry{
		{ID: "e1", Role: "user", Thread: mainThread, Text: "u1", At: now},
		{ID: "e2", Role: "collie", Thread: mainThread, Text: "c1", At: now},
	}
	st.Workers["w1"] = &Worker{Name: "w1", Kind: "claude", CreatedAt: now, Status: "working"}
	st.Workers["w2"] = &Worker{Name: "w2", Kind: "codex", Driver: appDriver, CreatedAt: now, Status: "working"}
	st.Threads[mainThread] = &Thread{ID: mainThread, LastAt: now}
	if err := saveState(db, st, nil); err != nil {
		t.Fatal(err)
	}

	// Mutate both w1 and w2 in memory, but only mark w1 dirty in delta.
	st.Workers["w1"].Status = "done"
	st.Workers["w2"].Status = "failed"
	st.Triggers[0].Status = "delivered"
	st.Triggers[1].Status = "ignored"
	st.Entries[0].Text = "u1-edited"
	st.Entries[1].Text = "c1-edited"
	st.Seq = 11

	delta := &stateDelta{
		workers:  map[string]bool{"w1": true},
		triggers: map[string]bool{"t1": true},
		entries:  map[string]bool{"e1": true},
		kv:       map[string]bool{"seq": true},
	}
	if err := saveStateDelta(db, st, delta); err != nil {
		t.Fatal(err)
	}

	got, err := loadState(db, "/home/x")
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq != 11 {
		t.Fatalf("seq=%d, want 11", got.Seq)
	}
	if got.Workers["w1"].Status != "done" {
		t.Fatalf("dirty worker w1 status=%q, want done", got.Workers["w1"].Status)
	}
	if got.Workers["w2"].Status != "working" {
		t.Fatalf("clean worker w2 status=%q, want working (should not be overwritten)", got.Workers["w2"].Status)
	}
	if got.trigger("t1").Status != "delivered" {
		t.Fatalf("dirty trigger t1 status=%q, want delivered", got.trigger("t1").Status)
	}
	if got.trigger("t2").Status != "queued" {
		t.Fatalf("clean trigger t2 status=%q, want queued", got.trigger("t2").Status)
	}
	if got.Entries[0].Text != "u1-edited" || got.Entries[1].Text != "c1" {
		t.Fatalf("entries mismatch: got %q and %q", got.Entries[0].Text, got.Entries[1].Text)
	}

	// Verify Super granular flush persists addEntryLocked without full dirty.
	sp := &Super{db: db, st: got, subs: map[chan struct{}]bool{}}
	sp.mu.Lock()
	sp.addEntryLocked("collie", mainThread, "hello", "", "")
	if sp.dirtyFull {
		sp.mu.Unlock()
		t.Fatalf("addEntryLocked should not set dirtyFull")
	}
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadState(db, "/home/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Entries) != 3 || reloaded.Entries[2].Text != "hello" {
		t.Fatalf("reloaded entries=%d, want 3 with last 'hello'", len(reloaded.Entries))
	}
}

func TestTrimAndLoadBoundedWorkersAndDismissed(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	base := time.Now().Add(-200 * time.Minute).Truncate(time.Second)
	st := defaultState("/home/x")

	// 5 active workers (even older than ended ones) + 100 ended workers.
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("active-%02d", i)
		st.Workers[name] = &Worker{
			Name:      name,
			Kind:      "claude",
			CreatedAt: base.Add(time.Duration(i) * time.Second),
			Status:    "working",
			Ended:     false,
		}
	}
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("ended-%03d", i)
		st.Workers[name] = &Worker{
			Name:      name,
			Kind:      "claude",
			CreatedAt: base.Add(time.Duration(10+i) * time.Minute),
			Status:    "gone",
			Ended:     true,
		}
	}
	// 1200 dismissed IDs out of order.
	for i := 1200; i >= 1; i-- {
		st.Dismissed[fmt.Sprintf("e%d", i)] = true
	}

	if err := saveState(db, st, nil); err != nil {
		t.Fatal(err)
	}

	// Trim in-memory working set.
	st.trim()
	if len(st.Workers) != 5+keepEndedWorkers {
		t.Fatalf("after trim: workers=%d, want %d", len(st.Workers), 5+keepEndedWorkers)
	}
	for i := 0; i < 5; i++ {
		if st.Workers[fmt.Sprintf("active-%02d", i)] == nil {
			t.Fatalf("active worker active-%02d was trimmed", i)
		}
	}
	if st.Workers["ended-000"] != nil || st.Workers["ended-019"] != nil {
		t.Fatalf("oldest ended workers should have been trimmed from memory")
	}
	if st.Workers["ended-020"] == nil || st.Workers["ended-099"] == nil {
		t.Fatalf("newest %d ended workers should remain in memory", keepEndedWorkers)
	}
	if len(st.Dismissed) != 1000 {
		t.Fatalf("after trim: dismissed=%d, want 1000", len(st.Dismissed))
	}
	if st.Dismissed["e1"] || st.Dismissed["e200"] {
		t.Fatalf("oldest dismissed IDs should be evicted")
	}
	if !st.Dismissed["e201"] || !st.Dismissed["e1200"] {
		t.Fatalf("newest 1000 dismissed IDs should be retained")
	}

	// All 105 workers stay in SQLite, while loadState loads all 5 active + 80 newest ended.
	var totalInDB int
	if err := db.QueryRow(`SELECT COUNT(*) FROM workers`).Scan(&totalInDB); err != nil {
		t.Fatal(err)
	}
	if totalInDB != 105 {
		t.Fatalf("workers in DB=%d, want 105", totalInDB)
	}
	loaded, err := loadState(db, "/home/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Workers) != 5+keepEndedWorkers {
		t.Fatalf("loaded workers=%d, want %d", len(loaded.Workers), 5+keepEndedWorkers)
	}
	for i := 0; i < 5; i++ {
		if loaded.Workers[fmt.Sprintf("active-%02d", i)] == nil {
			t.Fatalf("loaded missing active worker active-%02d", i)
		}
	}
	if loaded.Workers["ended-099"] == nil || loaded.Workers["ended-000"] != nil {
		t.Fatalf("loadState should keep newest ended workers and skip oldest")
	}
}

func TestOpenDBDualStateProjectMemoryCompat(t *testing.T) {
	t.Parallel()
	removedObjects := []string{
		"project_memory_docs", "project_memory_revisions", "project_memory_proposals",
		"dream_trace", "proposal_clock", "context_packets", "memory_review_events",
		"proposal_stamp", "memory_proposal_rejected",
	}

	t.Run("fresh_db_skips_removed_schema_keeps_memory_obs", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "fresh.db")
		db, err := openDB(p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var obsCount int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='memory_obs'`).Scan(&obsCount); err != nil || obsCount != 1 {
			t.Fatalf("memory_obs missing: count=%d err=%v", obsCount, err)
		}
		var idxCount int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name='memory_obs_window'`).Scan(&idxCount); err != nil || idxCount != 1 {
			t.Fatalf("memory_obs_window missing: count=%d err=%v", idxCount, err)
		}
		for _, name := range removedObjects {
			var n int
			if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name=?`, name).Scan(&n); err != nil || n != 0 {
				t.Fatalf("fresh db must not create removed object %s: count=%d err=%v", name, n, err)
			}
		}
		s := &Server{sup: &Super{dir: t.TempDir(), db: db, roDB: db, ledger: NewTaskLedger(db), st: defaultState("")}}
		_ = getEval(t, s, "")
		if _, err := s.sup.runStorageGC(t.Context(), time.Now(), 10, 1); err != nil {
			t.Fatalf("runStorageGC on fresh db: %v", err)
		}
		if _, err := retention(t.Context(), db, time.Now(), ""); err != nil {
			t.Fatalf("retention on fresh db: %v", err)
		}
		if _, err := s.sup.listWork(listOptions{}); err != nil {
			t.Fatalf("listWork on fresh db: %v", err)
		}
		if err := s.sup.inventoryNotes(t.Context(), time.Now()); err != nil {
			t.Fatalf("inventoryNotes on fresh db: %v", err)
		}
	})

	t.Run("legacy_db_preserves_old_tables_and_unblocks_gc", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "legacy.db")
		legacyDB, err := openDB(p)
		if err != nil {
			t.Fatal(err)
		}
		const legacyDDL = `
CREATE TABLE project_memory_docs (
 project_id TEXT NOT NULL, layer TEXT NOT NULL, slug TEXT NOT NULL, content TEXT NOT NULL,
 rev INTEGER NOT NULL, content_hash TEXT NOT NULL, PRIMARY KEY(project_id,layer,slug)
);
CREATE TABLE project_memory_revisions (
 rev_id TEXT PRIMARY KEY NOT NULL, project_id TEXT NOT NULL, layer TEXT NOT NULL, slug TEXT NOT NULL,
 base_rev INTEGER NOT NULL, new_rev INTEGER NOT NULL, before_hash TEXT NOT NULL, after_hash TEXT NOT NULL,
 before_content TEXT NOT NULL, after_content TEXT NOT NULL, author TEXT NOT NULL, reviewer TEXT NOT NULL,
 source_task_id TEXT NOT NULL, source_attempt_id TEXT NOT NULL, reason TEXT NOT NULL, created_at INTEGER NOT NULL,
 proposal_id TEXT, reverts_rev_id TEXT
);
CREATE TABLE project_memory_proposals (
 proposal_id TEXT PRIMARY KEY NOT NULL, project_id TEXT NOT NULL, layer TEXT NOT NULL, slug TEXT NOT NULL,
 base_rev INTEGER NOT NULL, proposed_content TEXT NOT NULL, evidence_refs TEXT NOT NULL, status TEXT NOT NULL,
 author TEXT NOT NULL, source_task_id TEXT NOT NULL, source_attempt_id TEXT NOT NULL, reviewer TEXT, reason TEXT
);
CREATE VIEW dream_trace AS SELECT project_id, rev_id AS archive, rev_id AS original, rev_id AS source_edit FROM project_memory_revisions;
CREATE TABLE proposal_clock(proposal_id TEXT PRIMARY KEY, observed_at INTEGER NOT NULL, legacy INTEGER NOT NULL);
CREATE TRIGGER proposal_stamp AFTER INSERT ON project_memory_proposals BEGIN
 INSERT INTO proposal_clock VALUES(new.proposal_id, 1, 0);
END;
CREATE TABLE context_packets (
 packet_key TEXT PRIMARY KEY, session_key TEXT NOT NULL, project_id TEXT NOT NULL,
 native_session TEXT NOT NULL DEFAULT '', first_turn INTEGER NOT NULL, packet TEXT NOT NULL,
 versions TEXT NOT NULL, delivered_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE memory_review_events (kind TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE TRIGGER memory_proposal_rejected AFTER UPDATE OF status ON project_memory_proposals
 WHEN old.status='pending' AND new.status='rejected' BEGIN
 INSERT INTO memory_review_events VALUES('rejected', 1);
END;`
		if _, err := legacyDB.Exec(legacyDDL); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		old := now.Add(-10 * 24 * time.Hour).UnixMilli()
		l := NewTaskLedger(legacyDB)
		d := ledgerContract()
		d.TaskID, d.ProjectID = "t-old", "proj"
		if _, err := l.Dispatch("d-old", d); err != nil {
			t.Fatal(err)
		}
		if _, err := l.StartAttempt("s-old", AttemptSpec{TaskID: "t-old", AttemptID: "a-old", Driver: appDriver, HandleID: "h-old", Epoch: 1, Machine: "win", Engine: "codex", WorkerName: "w-old"}); err != nil {
			t.Fatal(err)
		}
		evRaw, err := MarshalEngineEvent(&ToolActivity{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: SessionRef{WorkerID: "w-old", HandleID: "h-old", Epoch: 1}, TurnID: "turn-1"}, Sequence: 1},
			ItemID:      "tool-1", Type: "shell", Phase: "completed", Item: json.RawMessage(`{"aggregatedOutput":"` + strings.Repeat("x", 1200) + `"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		endRaw, err := MarshalEngineEvent(&TurnCompleted{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: SessionRef{WorkerID: "w-old", HandleID: "h-old", Epoch: 1}, TurnID: "turn-1"}, Sequence: 2},
			Status:      "completed", FinalText: "done",
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO engine_events VALUES('win','a-old','h-old',1,1,1,?)`, []any{evRaw}},
			{`INSERT INTO engine_events VALUES('win','a-old','h-old',1,2,2,?)`, []any{endRaw}},
			{`UPDATE tasks SET schedule_state='terminal', updated_at=? WHERE task_id='t-old'`, []any{old}},
			{`UPDATE task_attempts SET status='completed', ended_at=? WHERE attempt_id='a-old'`, []any{old}},
			{`UPDATE task_outbox SET status='delivered' WHERE task_id='t-old'`, nil},
			{`INSERT INTO project_memory_docs VALUES('proj','tasks','t-old','old task doc',1,'h1')`, nil},
			{`INSERT INTO project_memory_proposals VALUES('prop-1','proj','tasks','t-old',1,'pending body','[]','pending','w-old','t-old','a-old',NULL,NULL)`, nil},
			{`INSERT INTO context_packets VALUES('brief/a-old','worker/a-old','proj','',1,'{}','{}',0)`, nil},
		} {
			if _, err := legacyDB.Exec(stmt.q, stmt.args...); err != nil {
				t.Fatalf("%s: %v", stmt.q, err)
			}
		}
		if err := legacyDB.Close(); err != nil {
			t.Fatal(err)
		}

		// Reopen with current openDB: never drops legacy objects, integrity ok, GC unblocked.
		reopened, err := openDB(p)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		var integrity string
		if err := reopened.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
			t.Fatalf("integrity_check = %q err=%v", integrity, err)
		}
		for _, name := range removedObjects {
			var n int
			if err := reopened.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name=?`, name).Scan(&n); err != nil || n != 1 {
				t.Fatalf("legacy object %s must remain untouched: count=%d err=%v", name, n, err)
			}
		}
		var docCnt, propCnt, pktCnt int
		if err := reopened.QueryRow(`SELECT (SELECT count(*) FROM project_memory_docs),(SELECT count(*) FROM project_memory_proposals),(SELECT count(*) FROM context_packets)`).Scan(&docCnt, &propCnt, &pktCnt); err != nil || docCnt != 1 || propCnt != 1 || pktCnt != 1 {
			t.Fatalf("legacy rows mutated: docs=%d props=%d pkts=%d err=%v", docCnt, propCnt, pktCnt, err)
		}
		plan, err := retention(t.Context(), reopened, now, "")
		if err != nil || plan.Rows != 1 {
			t.Fatalf("legacy project_memory/context_packets rows must not block retention: plan=%+v err=%v", plan, err)
		}
		s := &Server{sup: &Super{dir: t.TempDir(), db: reopened, roDB: reopened, ledger: NewTaskLedger(reopened), st: defaultState("")}}
		_ = getEval(t, s, "")
		gcPlan, err := s.sup.runStorageGC(t.Context(), now, 10, 1)
		if err != nil || gcPlan.CompactedRows != 1 {
			t.Fatalf("legacy rows must not block runStorageGC: plan=%+v err=%v", gcPlan, err)
		}
		if _, err := s.sup.listWork(listOptions{}); err != nil {
			t.Fatalf("listWork on legacy db: %v", err)
		}
		if err := s.sup.inventoryNotes(t.Context(), now); err != nil {
			t.Fatalf("inventoryNotes on legacy db: %v", err)
		}
	})
}


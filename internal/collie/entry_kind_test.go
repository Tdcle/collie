package collie

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEntryKindWriteTimePopulation(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	now := time.Now()

	sp.mu.Lock()
	sp.st.Workers["wk-codex"] = &Worker{Name: "wk-codex", Kind: "codex", Machine: "wlc", Cwd: "/tmp/a", Task: "fix bug", Status: "working", CreatedAt: now}
	sp.st.Workers["wk-agy"] = &Worker{Name: "wk-agy", Kind: "antigravity", Machine: "mac", Cwd: "/tmp/b", Task: "polish ui", Status: "working", CreatedAt: now}
	sp.st.Workers["wk-pane"] = &Worker{Name: "wk-pane", Kind: "claude", Machine: "mac", PaneID: "w1:p2@mac", Cwd: "/tmp/c", Task: "review", Status: "working", CreatedAt: now}

	eSpawn := sp.addEntryLocked("event", mainThread, "正在启动 wk-codex（codex @ Win）：fix bug", "wk-codex", "spawn")
	eReport := sp.addEntryLocked("event", mainThread, "wk-agy 回报：done", "wk-agy", "done")
	eBlocked := sp.addEntryLocked("event", mainThread, "wk-agy 回报：BLOCKED: need key", "wk-agy", "blocked")
	eErr := sp.addEntryLocked("event", mainThread, "wk-codex 执行异常：exit 1", "wk-codex", "error")
	eSys := sp.addEntryLocked("event", mainThread, "Collie 已唤醒（Hub）", routerName, "info")
	eDream := sp.addEntryLocked("event", mainThread, "Collie 睡一会儿，回顾最近的对话、整理记忆（做梦）", "", "info")
	eHandover := sp.addEntryLocked("event", mainThread, "已切换新会话", "h:hist-1", "info")
	eUser := sp.addEntryLocked("user", mainThread, "hello", "", "")
	sp.st.Entries = append(sp.st.Entries, &Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "quoted user", At: now})
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{ID: "t-timer", Source: "timer", Text: "daily check"})
	qWorker := sp.quoteLocked("wk-agy")
	qUser := sp.quoteLocked(eUser.ID)
	qTimer := sp.quoteLocked("t-timer")
	sp.mu.Unlock()

	if eSpawn.Kind != "codex" {
		t.Fatalf("spawn kind=%q, want codex", eSpawn.Kind)
	}
	if eReport.Kind != "agy" || eBlocked.Kind != "agy" {
		t.Fatalf("report/blocked kinds=%q/%q, want agy/agy", eReport.Kind, eBlocked.Kind)
	}
	if eErr.Kind != "codex" {
		t.Fatalf("error kind=%q, want codex", eErr.Kind)
	}
	if eSys.Kind != "" || eDream.Kind != "" || eHandover.Kind != "" {
		t.Fatalf("system/dream/handover must have empty kind, got %q/%q/%q", eSys.Kind, eDream.Kind, eHandover.Kind)
	}
	if qWorker == nil || qWorker.Kind != "agy" {
		t.Fatalf("worker quote kind=%+v, want agy", qWorker)
	}
	if qUser == nil || qUser.Kind != "" {
		t.Fatalf("user quote must not carry kind, got %+v", qUser)
	}
	if qTimer == nil || qTimer.Kind != "" {
		t.Fatalf("timer quote must not carry kind, got %+v", qTimer)
	}

	// Sidebar dispatch records external IDs with accurate prefix mapping (cd- is Claude Desktop, not Codex).
	cases := []struct {
		target string
		want   string
	}{
		{"cx-11111111@mac", "codex"},
		{"ag-22222222@mac", "agy"},
		{"cl-33333333@mac", "claude"},
		{"cd-44444444@mac", "claude"},
		{"w1:p2@mac", "claude"},
	}
	for _, tc := range cases {
		sp.recordSidebarDispatch(tc.target, "follow up", mainThread)
		sp.mu.Lock()
		last := sp.st.Entries[len(sp.st.Entries)-1]
		sp.mu.Unlock()
		if last.Kind != tc.want {
			t.Fatalf("recordSidebarDispatch(%q): kind=%q, want %q (text=%q ref=%q)", tc.target, last.Kind, tc.want, last.Text, last.Ref)
		}
	}

	// attentionLocked + scanMissingBindings propagate task_attempts.engine into Entry.Kind.
	if _, err := sp.db.Exec(`INSERT INTO tasks(task_id,parent_task_id,thread_id,project_id,role,contract_version,goal,scope,acceptance,permission_ceiling,schedule_state,review_state,latest_attempt_id,revision,created_at,updated_at)
		VALUES('task-bind','',?,'','',1,'g','','[]','[]','starting','pending','att-bind',1,?,?)`, mainThread, now.UnixMilli(), now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO task_attempts(attempt_id,task_id,seq,machine,engine,requested_model,effort,worker_name,status,started_at,ended_at)
		VALUES('att-bind','task-bind',1,'mac','antigravity','','','unbound-w','starting',?,0)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := sp.scanMissingBindings(); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	attEntry := sp.st.Entries[len(sp.st.Entries)-1]
	sp.mu.Unlock()
	if attEntry.Ref != "unbound-w" || attEntry.Tone != "blocked" || attEntry.Kind != "agy" {
		t.Fatalf("scanMissingBindings entry=%+v, want ref=unbound-w tone=blocked kind=agy", attEntry)
	}
	_ = s
}

func TestEntryKindHistoricalBackfillSnapshotAndEarlier(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	// Insert a pruned worker row in SQLite (not present in in-memory sp.st.Workers).
	prunedJSON, _ := json.Marshal(&Worker{Name: "old-pruned", Kind: "claude", CreatedAt: base, Ended: true, Status: "gone"})
	if _, err := sp.db.Exec(`INSERT INTO workers(name,created_at,data) VALUES(?,?,?)`, "old-pruned", base.Unix(), string(prunedJSON)); err != nil {
		t.Fatal(err)
	}

	// Reused worker name: older attempt ran on agy, newer worker runs on codex.
	if _, err := sp.db.Exec(`INSERT INTO tasks(task_id,parent_task_id,thread_id,project_id,role,contract_version,goal,scope,acceptance,permission_ceiling,schedule_state,review_state,latest_attempt_id,revision,created_at,updated_at)
		VALUES('task-reuse','',?,'','',1,'g','','[]','[]','terminal','accepted','att-new',2,?,?)`, mainThread, base.UnixMilli(), base.Add(2*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO task_attempts(attempt_id,task_id,seq,machine,engine,requested_model,effort,worker_name,status,started_at,ended_at)
		VALUES('att-old','task-reuse',1,'mac','agy','','','reuse-w','completed',?,?)`, base.UnixMilli(), base.Add(30*time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec(`INSERT INTO task_attempts(attempt_id,task_id,seq,machine,engine,requested_model,effort,worker_name,status,started_at,ended_at)
		VALUES('att-new','task-reuse',2,'mac','codex','','','reuse-w','completed',?,?)`, base.Add(2*time.Hour).UnixMilli(), base.Add(3*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	sharedQuote := &Quote{Worker: "old-pruned", Who: "old-pruned", Text: "legacy quote"}
	legacyEntries := []*Entry{
		{ID: "e1", Role: "event", Thread: mainThread, Text: "old-pruned 回报：ok", Ref: "old-pruned", Tone: "done", At: base},
		{ID: "e2", Role: "collie", Thread: mainThread, Text: "收到 old-pruned 回报", Re: sharedQuote, At: base.Add(time.Minute)},
		{ID: "e3", Role: "event", Thread: mainThread, Text: "reuse-w 回报：old agy done", Ref: "reuse-w", Tone: "done", At: base.Add(10 * time.Minute)},
		{ID: "e4", Role: "event", Thread: mainThread, Text: "正在启动 reuse-w（codex @ Mac）：new task", Ref: "reuse-w", Tone: "spawn", At: base.Add(2 * time.Hour)},
		{ID: "e5", Role: "event", Thread: mainThread, Text: "reuse-w 回报：new codex done", Ref: "reuse-w", Tone: "done", At: base.Add(2*time.Hour + 10*time.Minute)},
		{ID: "e6", Role: "event", Thread: mainThread, Text: "续派至 「Desktop」（@ Mac）：continue", Ref: "x:cd-9999@mac", Tone: "spawn", At: base.Add(2*time.Hour + 15*time.Minute)},
		{ID: "e7", Role: "event", Thread: mainThread, Text: "Collie 醒了。整理记忆：ok", Ref: "", Tone: "info", At: base.Add(2*time.Hour + 20*time.Minute)},
	}
	for i, e := range legacyEntries {
		raw, _ := json.Marshal(e)
		if _, err := sp.db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`, e.ID, i+1, e.At.Unix(), e.Thread, string(raw)); err != nil {
			t.Fatal(err)
		}
	}

	sp.mu.Lock()
	sp.st.Seq = 10
	sp.st.Workers["reuse-w"] = &Worker{Name: "reuse-w", Kind: "codex", CreatedAt: base.Add(2 * time.Hour), Ended: true, Status: "gone"}
	sp.st.Entries = append([]*Entry(nil), legacyEntries...)
	sp.mu.Unlock()

	// 1. Snapshot backfill (/api/super)
	req := httptest.NewRequest("GET", "/api/super", nil)
	rec := httptest.NewRecorder()
	s.superSnapshot(rec, req)
	if rec.Code != 200 {
		t.Fatalf("superSnapshot status=%d body=%s", rec.Code, rec.Body.String())
	}
	var snap superView
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode superView: %v", err)
	}
	gotByID := map[string]*Entry{}
	for _, e := range snap.Entries {
		gotByID[e.ID] = e
	}
	want := map[string]string{
		"e1": "claude",
		"e3": "agy",
		"e4": "codex",
		"e5": "codex",
		"e6": "claude",
		"e7": "",
	}
	for id, wk := range want {
		if gotByID[id] == nil || gotByID[id].Kind != wk {
			t.Fatalf("snapshot %s kind=%+v, want %q", id, gotByID[id], wk)
		}
	}
	if gotByID["e2"] == nil || gotByID["e2"].Re == nil || gotByID["e2"].Re.Kind != "claude" {
		t.Fatalf("snapshot e2 quote kind=%+v, want claude", gotByID["e2"])
	}
	// Ensure in-memory shared Quote was NOT mutated.
	if sharedQuote.Kind != "" {
		t.Fatalf("shared Quote must not be mutated, got kind=%q", sharedQuote.Kind)
	}

	// 2. Earlier history pagination backfill (/api/super/earlier)
	er := httptest.NewRequest("GET", "/api/super/earlier?before=e7", nil)
	ew := httptest.NewRecorder()
	s.superEarlier(ew, er)
	if ew.Code != 200 {
		t.Fatalf("superEarlier status=%d body=%s", ew.Code, ew.Body.String())
	}
	var page struct {
		Entries []*Entry `json:"entries"`
	}
	if err := json.Unmarshal(ew.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode superEarlier: %v", err)
	}
	pageByID := map[string]*Entry{}
	for _, e := range page.Entries {
		pageByID[e.ID] = e
	}
	for _, id := range []string{"e1", "e3", "e4", "e5", "e6"} {
		if pageByID[id] == nil || pageByID[id].Kind != want[id] {
			t.Fatalf("earlier %s kind=%+v, want %q", id, pageByID[id], want[id])
		}
	}
	if pageByID["e2"] == nil || pageByID["e2"].Re == nil || pageByID["e2"].Re.Kind != "claude" {
		t.Fatalf("earlier e2 quote kind=%+v, want claude", pageByID["e2"])
	}
}

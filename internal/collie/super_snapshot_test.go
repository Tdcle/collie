package collie

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSuperSnapshotBroadcastETagAndInvalidation(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	sp.st.Workers["done"] = &Worker{Name: "done", Ended: true, CreatedAt: time.Now(), Task: "full-detail"}
	b := s.stateHub()
	b.running = true
	b.clients[&sseClient{notify: make(chan struct{}, 1)}] = true
	b.clients[&sseClient{indexWorkers: true, notify: make(chan struct{}, 1)}] = true
	b.sample(t.Context())
	get := func(q, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/super"+q, nil)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		s.superSnapshot(w, r)
		return w
	}
	if b.fullSnapshot.data == nil || b.indexSnapshot.data == nil {
		t.Fatal("no broadcast cache")
	}
	full := get("", "")
	tag := full.Header().Get("ETag")
	index := get("?workers=index", tag)
	itag := index.Header().Get("ETag")
	if full.Code != 200 || index.Code != 200 || tag == "" || itag == tag || !strings.Contains(full.Body.String(), "full-detail") || strings.Contains(index.Body.String(), "full-detail") {
		t.Fatal("mixed snapshots")
	}
	if w := get("", `"old", W/`+tag); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
		t.Fatal(w)
	}
	if w := get("?workers=index", itag); w.Code != 304 {
		t.Fatal(w)
	}
	old := b.fullSnapshot
	sp.mu.Lock()
	sp.addEntryLocked("user", mainThread, "new-message", "", "")
	sp.mu.Unlock()
	b.cacheSnapshot(false, old.data, old.rev, time.Now())
	for _, q := range []string{"", "?workers=index"} {
		if w := get(q, tag); w.Code != 200 || !strings.Contains(w.Body.String(), "new-message") {
			t.Fatal(w)
		}
	}
	b.fullSnapshot.at = time.Now().Add(-3 * time.Second)
	b.fullSnapshot.data = []byte("expired")
	if get("", "").Body.String() == "expired" {
		t.Fatal("stale cache")
	}
}

func TestSuperSnapshotWorkerSummaryFields(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	created := time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC)
	run := [2]string{"gpt-6.3-astra", "high"}
	sp.st.Workers["be"] = &Worker{
		Name:      "be",
		Kind:      "codex",
		Machine:   "wlc",
		Role:      "backend",
		Cwd:       `C:\repo\collie`,
		Task:      "implement summary fields",
		Model:     "gpt-6.3-astra",
		Effort:    "medium",
		Run:       &run,
		CreatedAt: created,
		Status:    "working",
	}
	sp.st.Workers["fe"] = &Worker{
		Name:        "fe",
		Kind:        "agy",
		Machine:     "",
		Role:        "frontend",
		Cwd:         "/home/ubuntu/collie",
		Task:        "polish hover card",
		ActualModel: "Orchestrator (Neon)",
		CreatedAt:   created.Add(time.Minute),
		Status:      "working",
	}
	get := func(etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/super?workers=index", nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		s.superSnapshot(w, r)
		return w
	}
	rec1 := get("")
	if rec1.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var v superView
	if err := json.Unmarshal(rec1.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode superView: %v", err)
	}
	byName := map[string]*Worker{}
	for _, w := range v.Workers {
		byName[w.Name] = w
	}
	be := byName["be"]
	if be == nil || be.StartedAt != created.UnixMilli() || be.ActualModel != "gpt-6.3-astra" || be.ActualEffort != "high" ||
		be.Model != "gpt-6.3-astra" || be.Effort != "medium" || be.Role != "backend" || be.Cwd != `C:\repo\collie` || be.Task != "implement summary fields" {
		t.Fatalf("unexpected be worker view: %+v", be)
	}
	fe := byName["fe"]
	if fe == nil || fe.StartedAt != created.Add(time.Minute).UnixMilli() || fe.ActualModel != "Orchestrator (Neon)" || fe.Role != "frontend" {
		t.Fatalf("unexpected fe worker view: %+v", fe)
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}
	if rec2 := get(etag); rec2.Code != 304 {
		t.Fatalf("expected 304 Not Modified on unchanged worker summary, got %d", rec2.Code)
	}
}

func TestSuperSnapshotSlimmingIndexAndQuotes(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	now := time.Now()
	longQuote := strings.Repeat("引", 400)

	sp.mu.Lock()
	for i := 1; i <= 100; i++ {
		e := sp.addEntryLocked("collie", mainThread, fmt.Sprintf("msg-%d", i), "", "")
		if i == 100 {
			e.Re = &Quote{Entry: "e1", Who: "你", Text: longQuote}
		}
	}
	mkIdentity := func() *dispatchIdentity {
		return &dispatchIdentity{Machine: "wlc", Cwd: "/repo", Sources: map[string]string{"kind": "explicit", "cwd": "project"}}
	}
	// 1 active + 4 special ended + 30 ordinary ended workers.
	sp.st.Workers["live"] = &Worker{Name: "live", Kind: "codex", Status: "working", CreatedAt: now, Identity: mkIdentity(), WorktreeBaseDrift: "behind 2"}
	sp.st.Workers["blocked-end"] = &Worker{Name: "blocked-end", Kind: "codex", Status: "blocked", Ended: true, CreatedAt: now.Add(-40 * time.Hour), Identity: mkIdentity(), WorktreeBaseDrift: "behind 3"}
	sp.st.Workers["waiting-end"] = &Worker{Name: "waiting-end", Kind: "codex", Status: "waiting", Ended: true, CreatedAt: now.Add(-41 * time.Hour), Identity: mkIdentity()}
	sp.st.Workers["approval-end"] = &Worker{Name: "approval-end", Kind: "codex", Status: "done", ApprovalID: "apr-1", Ended: true, CreatedAt: now.Add(-42 * time.Hour), Identity: mkIdentity()}
	sp.st.Workers["review-end"] = &Worker{Name: "review-end", Kind: "codex", Status: "done", TaskID: "t-pending-review", Ended: true, CreatedAt: now.Add(-43 * time.Hour), Identity: mkIdentity()}
	for i := 0; i < 30; i++ {
		name := fmt.Sprintf("ended-%02d", i)
		sp.st.Workers[name] = &Worker{
			Name: name, Kind: "codex", Status: "done", Ended: true,
			CreatedAt:         now.Add(-time.Duration(i+1) * time.Minute),
			Task:              "secret task",
			Identity:          mkIdentity(),
			WorktreeBaseDrift: "behind 5",
		}
	}
	sp.mu.Unlock()

	if _, err := sp.ledger.Dispatch("d-rev", DispatchContractV1{TaskID: "t-pending-review", ThreadID: mainThread, Role: "worker", ContractVersion: 1, Goal: "review"}); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.ledger.StartAttempt("s-rev", AttemptSpec{TaskID: "t-pending-review", AttemptID: "a-rev", WorkerName: "review-end"}); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.ledger.Report(ReportPayloadV1{TaskID: "t-pending-review", AttemptID: "a-rev", EventID: "ev-rev", Seq: 1, Kind: "result", Summary: "ready"}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	s.superSnapshot(rec, httptest.NewRequest("GET", "/api/super?workers=index", nil))
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	if strings.Contains(raw, `"sources"`) || strings.Contains(raw, `"worktree_base_drift"`) {
		t.Fatalf("index snapshot leaked redundant fields: %s", raw)
	}
	var v superView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Entries) != superSnapshotEntriesLimit || !v.Earlier {
		t.Fatalf("entries len=%d earlier=%v, want %d/true", len(v.Entries), v.Earlier, superSnapshotEntriesLimit)
	}
	last := v.Entries[len(v.Entries)-1]
	if last.Re == nil || !utf8.ValidString(last.Re.Text) || utf8.RuneCountInString(last.Re.Text) != superSnapshotQuoteMaxRunes {
		t.Fatalf("unexpected clipped quote runes=%d text=%q", utf8.RuneCountInString(last.Re.Text), last.Re.Text)
	}
	// Original entry in memory must stay untouched.
	if orig := sp.st.Entries[len(sp.st.Entries)-1].Re.Text; orig != longQuote {
		t.Fatalf("original entry.re.text mutated: len=%d", len(orig))
	}
	if len(v.Workers) != 25 {
		t.Fatalf("expected 5 retained special/live workers + 20 ended workers = 25, got %d", len(v.Workers))
	}
	present := map[string]bool{}
	for _, w := range v.Workers {
		present[w.Name] = true
		if w.WorktreeBaseDrift != "" || (w.Identity != nil && len(w.Identity.Sources) > 0) {
			t.Fatalf("worker %s retained stripped fields: %+v", w.Name, w)
		}
	}
	for _, must := range []string{"live", "blocked-end", "waiting-end", "approval-end", "review-end", "ended-00", "ended-19"} {
		if !present[must] {
			t.Fatalf("missing expected worker %s in index view", must)
		}
	}
	if present["ended-20"] || present["ended-29"] {
		t.Fatalf("older ended workers beyond cap leaked into index view")
	}
	// Full snapshot must keep originals unstripped.
	fullRec := httptest.NewRecorder()
	s.superSnapshot(fullRec, httptest.NewRequest("GET", "/api/super", nil))
	if !strings.Contains(fullRec.Body.String(), `"worktree_base_drift":"behind 2"`) || !strings.Contains(fullRec.Body.String(), `"sources"`) {
		t.Fatal("full snapshot lost identity.sources or worktree_base_drift")
	}
}

package collie

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

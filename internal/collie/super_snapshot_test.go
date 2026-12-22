package collie

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSuperSnapshotBroadcastETagAndInvalidation(t *testing.T) {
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

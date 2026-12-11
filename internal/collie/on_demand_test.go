package collie

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOnDemandMemoryDetail(t *testing.T) {
	s, sp, _ := newMockHerdrEnv(t, nil)
	p := filepath.Join(sp.memDir(), "notes", "sample.md")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	save := func(body string) {
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save("first secret body")
	get := func(query, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/super/memory"+query, nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		s.superMemory(w, r)
		return w
	}
	if w := get("", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "first secret body") {
		t.Fatal(w.Body)
	}
	if w := get("?meta=1", ""); w.Code != 200 || strings.Contains(w.Body.String(), "secret body") || !strings.Contains(w.Body.String(), "memory/notes/sample.md") {
		t.Fatal(w.Body)
	}
	const q = "?file=memory/notes/sample.md"
	w := get(q, "")
	tag := w.Header().Get("ETag")
	if tag == "" || w.Code != 200 || !strings.Contains(w.Body.String(), "first secret body") {
		t.Fatal(w)
	}
	if w = get(q, "W/"+tag); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
	save("other secret body")
	if w = get(q, tag); w.Code != 200 || w.Header().Get("ETag") == tag {
		t.Fatal(w)
	}
	if w = get("?file=memory/../ROUTER.md", ""); w.Code != 400 {
		t.Fatal(w)
	}
	if w = get("?file=memory/missing.md", ""); w.Code != 404 {
		t.Fatal(w)
	}
}
func TestOnDemandWorkerIndexAndHistory(t *testing.T) {
	s, sp, _ := newMockHerdrEnv(t, nil)
	w := &Worker{Name: "ended", Kind: "codex", Task: "full brief", LastReport: "full report", CreatedAt: time.Now(), Ended: true}
	sp.st.Workers[w.Name] = w
	sp.markWorkerDirtyLocked(w.Name)
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	fetch := func(q string) superView {
		rec := httptest.NewRecorder()
		s.superSnapshot(rec, httptest.NewRequest("GET", "/api/super"+q, nil))
		var v superView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || len(v.Workers) != 1 {
			t.Fatalf("%s %v", rec.Body, err)
		}
		return v
	}
	if v := fetch("?workers=index"); !v.Workers[0].DetailPending || v.Workers[0].Task != "" || v.Workers[0].LastReport != "" {
		t.Fatal(v.Workers)
	}
	if v := fetch(""); v.Workers[0].Task != w.Task || v.Workers[0].DetailPending {
		t.Fatal(v.Workers)
	}
	delete(sp.st.Workers, w.Name)
	r := httptest.NewRequest("GET", "/api/super/worker/ended", nil)
	r.SetPathValue("name", "ended")
	rec := httptest.NewRecorder()
	s.superWorkerDetail(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "full report") {
		t.Fatal(rec)
	}
}

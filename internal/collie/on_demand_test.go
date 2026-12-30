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
	s, sp := newTestServerEnv(t)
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
	s, sp := newTestServerEnv(t)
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

func TestMemoryMetaInlineActive(t *testing.T) {
	s, sp := newTestServerEnv(t)
	files := map[string]string{
		"instructions.md": "INST-BODY",
		"notes/index.md":  "INDEX-BODY",
		"messages.md":     "MSG-BODY",
		"notes/topic.md":  "TOPIC-BODY",
		"tasks/open.md":   "TASK-BODY",
	}
	for rel, body := range files {
		p := filepath.Join(sp.memDir(), filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(q string) (map[string]any, map[string]memFile) {
		t.Helper()
		rec := httptest.NewRecorder()
		s.superMemory(rec, httptest.NewRequest("GET", "/api/super/memory"+q, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", q, rec.Code, rec.Body.String())
		}
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		var typed struct {
			Files []memFile `json:"files"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &typed); err != nil {
			t.Fatal(err)
		}
		byName := map[string]memFile{}
		for _, f := range typed.Files {
			byName[f.Name] = f
		}
		return raw, byName
	}

	// Backward-compatible ?meta=1 keeps all bodies empty and omits inline.
	metaRaw, metaFiles := get("?meta=1")
	if metaRaw["meta_mode"] != true || metaRaw["inline"] != nil {
		t.Fatalf("unexpected ?meta=1 flags: %+v", metaRaw)
	}
	for name, f := range metaFiles {
		if f.Text != "" || f.Inlined {
			t.Fatalf("?meta=1 unexpectedly inlined %s: %+v", name, f)
		}
	}

	// ?meta=1&inline=active inlines only the 3 active core files.
	inRaw, inFiles := get("?meta=1&inline=active")
	if inRaw["meta_mode"] != true || inRaw["inline"] != "active" {
		t.Fatalf("unexpected ?meta=1&inline=active flags: %+v", inRaw)
	}
	for _, core := range []string{"instructions.md", "notes/index.md", "messages.md"} {
		f := inFiles[core]
		if !f.Inlined || f.Text != files[core] || f.Path != "memory/"+core {
			t.Fatalf("core file %s not properly inlined: %+v", core, f)
		}
	}
	for _, lazy := range []string{"notes/topic.md", "tasks/open.md"} {
		f := inFiles[lazy]
		if f.Inlined || f.Text != "" {
			t.Fatalf("non-core file %s unexpectedly inlined: %+v", lazy, f)
		}
	}
}

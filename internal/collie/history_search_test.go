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

func TestListHistoryHashDedup(t *testing.T) {
	history.Lock()
	origList := history.list
	origLoaded := history.loaded
	history.list = []*Ended{
		{
			ID:      "hist-1",
			Kind:    "codex",
			Machine: "wlc",
			Cwd:     "/tmp/proj",
			Title:   "历史会话 A",
			Session: "sess-a",
			Ended:   time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC),
		},
	}
	history.loaded = true
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list = origList
		history.loaded = origLoaded
		history.Unlock()
	})

	s := &Server{}

	// First request returns full list + hash/etag.
	rec1 := httptest.NewRecorder()
	s.listHistory(rec1, httptest.NewRequest("GET", "/api/history", nil))
	if rec1.Code != 200 {
		t.Fatalf("first listHistory status = %d", rec1.Code)
	}
	var out1 struct {
		Sessions  []Ended `json:"sessions"`
		Hash      string  `json:"hash"`
		ETag      string  `json:"etag"`
		Unchanged bool    `json:"unchanged"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &out1); err != nil {
		t.Fatal(err)
	}
	if len(out1.Sessions) != 1 || out1.Hash == "" || out1.Hash != out1.ETag || out1.Unchanged {
		t.Fatalf("first listHistory = %+v", out1)
	}

	// Second request with matching ?hash= short-circuits with unchanged=true.
	rec2 := httptest.NewRecorder()
	s.listHistory(rec2, httptest.NewRequest("GET", "/api/history?hash="+out1.Hash, nil))
	var out2 struct {
		Sessions  []Ended `json:"sessions"`
		Hash      string  `json:"hash"`
		Unchanged bool    `json:"unchanged"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &out2); err != nil {
		t.Fatal(err)
	}
	if !out2.Unchanged || len(out2.Sessions) != 0 || out2.Hash != out1.Hash {
		t.Fatalf("second listHistory = %+v, want unchanged=true", out2)
	}

	// Mutating history changes the hash and returns updated sessions.
	history.Lock()
	history.list = append(history.list, &Ended{
		ID:      "hist-2",
		Kind:    "pi",
		Machine: "wlc",
		Cwd:     "/tmp/proj2",
		Title:   "历史会话 B",
		Session: "sess-b",
		Ended:   time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC),
	})
	history.Unlock()

	rec3 := httptest.NewRecorder()
	s.listHistory(rec3, httptest.NewRequest("GET", "/api/history?hash="+out1.Hash, nil))
	var out3 struct {
		Sessions  []Ended `json:"sessions"`
		Hash      string  `json:"hash"`
		Unchanged bool    `json:"unchanged"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &out3); err != nil {
		t.Fatal(err)
	}
	if out3.Unchanged || len(out3.Sessions) != 2 || out3.Hash == out1.Hash {
		t.Fatalf("third listHistory = %+v, want 2 sessions with new hash", out3)
	}
}

func TestSearchTranscriptFileStreaming(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")

	// Build a >2MB file so searchTranscriptFile exercises the seek + partial-line discard path.
	filler := `{"timestamp":"2026-12-10T08:00:00Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"` + strings.Repeat("x", 1024) + `"}]}}` + "\n"
	var sb strings.Builder
	sb.Grow((2 << 20) + 64<<10)
	// Put an early match outside the 2MB tail window; it should not be matched.
	sb.WriteString(`{"timestamp":"2026-12-10T07:00:00Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"early_only_marker_outside_tail"}]}}` + "\n")
	for sb.Len() < (2<<20)+16<<10 {
		sb.WriteString(filler)
	}
	sb.WriteString(`{"timestamp":"2026-12-10T08:05:00Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Final ASCII Match: MixedCaseNeedle_42 and 中文关键词命中"}]}}` + "\n")
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	s := &Server{}

	// Case-insensitive ASCII hit in the tail window.
	snip, ok := s.searchTranscriptFile(path, "codex", "mixedcaseneedle_42", []byte("mixedcaseneedle_42"))
	if !ok || !strings.Contains(snip, "MixedCaseNeedle_42") {
		t.Fatalf("ASCII search = (%q, %v), want hit", snip, ok)
	}

	// Non-ASCII (Chinese) hit in the tail window.
	snipCN, okCN := s.searchTranscriptFile(path, "codex", "中文关键词", []byte("中文关键词"))
	if !okCN || !strings.Contains(snipCN, "中文关键词命中") {
		t.Fatalf("CN search = (%q, %v), want hit", snipCN, okCN)
	}

	// Miss returns false without panic.
	if snipMiss, okMiss := s.searchTranscriptFile(path, "codex", "nonexistent_token_xyz", []byte("nonexistent_token_xyz")); okMiss || snipMiss != "" {
		t.Fatalf("miss search = (%q, %v), want empty false", snipMiss, okMiss)
	}
}

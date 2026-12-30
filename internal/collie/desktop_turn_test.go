package collie

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLastTurnOpen(t *testing.T) {
	pad := strings.Repeat(`{"type":"event_msg","payload":{"type":"token_count"}}`+"\n", 40000) // ~2 MB
	start := `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	done := `{"type":"event_msg","payload":{"type":"task_complete"}}` + "\n"
	for _, c := range []struct {
		name, log string
		want      bool
	}{
		{"start far back", start + pad, true},
		{"ended far back", start + done + pad, false},
		{"new turn after end", start + done + start + pad, true},
		{"nothing", pad, false},
	} {
		if got := lastTurnOpen(strings.NewReader(c.log), int64(len(c.log))); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestFindCodexRolloutSingleCacheAndStateDBPriority(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	sessID := "019a9999-1111-7222-8333-444455556666"
	dir1 := filepath.Join(root, "sessions", "2026", "12", "29")
	if err := os.MkdirAll(dir1, 0o700); err != nil {
		t.Fatal(err)
	}
	rollout1 := filepath.Join(dir1, "rollout-2026-12-29T10-00-00-"+sessID+".jsonl")
	if err := os.WriteFile(rollout1, []byte(`{"type":"session_meta"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDB := filepath.Join(root, "state_5.sqlite")
	db, err := sql.Open("sqlite", sqliteURI(stateDB, ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE threads (id TEXT PRIMARY KEY, rollout_path TEXT); INSERT INTO threads VALUES (?, ?);`, sessID, rollout1); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	s := &Server{home: root}
	deleteCachedCodexRollout(root, sessID)
	globBefore := codexRolloutGlobHits.Load()
	dbBefore := codexRolloutStateDBHits.Load()

	// 1. Cold lookup hits state_5.sqlite without globbing sessions/.
	p, fmtName := s.findCodexRolloutSingle(sessID)
	if p != rollout1 || fmtName != "codex" {
		t.Fatalf("step 1: got (%q, %q), want (%q, codex)", p, fmtName, rollout1)
	}
	if codexRolloutStateDBHits.Load() != dbBefore+1 || codexRolloutGlobHits.Load() != globBefore {
		t.Fatalf("step 1 counters: db=%d (want %d) glob=%d (want %d)", codexRolloutStateDBHits.Load(), dbBefore+1, codexRolloutGlobHits.Load(), globBefore)
	}

	// 2. Remove state_5.sqlite: warm lookup hits in-memory cache (0 DB, 0 glob).
	if err := os.Remove(stateDB); err != nil {
		t.Fatal(err)
	}
	p, fmtName = s.findCodexRolloutSingle(sessID)
	if p != rollout1 || fmtName != "codex" {
		t.Fatalf("step 2: got (%q, %q), want (%q, codex)", p, fmtName, rollout1)
	}
	if codexRolloutStateDBHits.Load() != dbBefore+1 || codexRolloutGlobHits.Load() != globBefore {
		t.Fatalf("step 2 counters: db=%d (want %d) glob=%d (want %d)", codexRolloutStateDBHits.Load(), dbBefore+1, codexRolloutGlobHits.Load(), globBefore)
	}

	// 3. Delete cached file and create a new rollout: evicts cache, falls back to glob, caches new file.
	if err := os.Remove(rollout1); err != nil {
		t.Fatal(err)
	}
	dir2 := filepath.Join(root, "sessions", "2026", "12", "30")
	if err := os.MkdirAll(dir2, 0o700); err != nil {
		t.Fatal(err)
	}
	rollout2 := filepath.Join(dir2, "rollout-2026-12-30T10-00-00-"+sessID+".jsonl")
	if err := os.WriteFile(rollout2, []byte(`{"type":"session_meta"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, fmtName = s.findCodexRolloutSingle(sessID)
	if p != rollout2 || fmtName != "codex" {
		t.Fatalf("step 3: got (%q, %q), want (%q, codex)", p, fmtName, rollout2)
	}
	if codexRolloutGlobHits.Load() != globBefore+1 {
		t.Fatalf("step 3 glob hits: got %d, want %d", codexRolloutGlobHits.Load(), globBefore+1)
	}

	// 4. Concurrent hits stay on in-memory cache with 0 extra globs.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gp, gf := s.findCodexRolloutSingle(sessID)
			if gp != rollout2 || gf != "codex" {
				t.Errorf("concurrent lookup: (%q, %q)", gp, gf)
			}
		}()
	}
	wg.Wait()
	if codexRolloutGlobHits.Load() != globBefore+1 {
		t.Fatalf("step 4 glob hits: got %d, want %d", codexRolloutGlobHits.Load(), globBefore+1)
	}
}

func TestCodexOpenTailSharesTailProbeCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout-share.jsonl")
	content := strings.Join([]string{
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"need help"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","arguments":"{\"questions\":[{\"title\":\"Continue?\"}]}","call_id":"ask1"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"ask1","output":"{\"accepted\":true}"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	tr := newTranscript(path, "codex")
	tr.openTail()

	readsBefore := codexTailDiskReads.Load()
	r1 := codexTurnRunning(path)
	r2 := codexTurnRunning(path)
	asking := codexHasOpenQuestion(path)
	if !r1 || !r2 || !asking {
		t.Fatalf("expected running=true, asking=true; got (%v, %v, %v)", r1, r2, asking)
	}
	if codexTailDiskReads.Load() != readsBefore {
		t.Fatalf("expected 0 extra disk reads after openTail, got %d", codexTailDiskReads.Load()-readsBefore)
	}

	// Appending reply + task_complete invalidates by size/mtime and refreshes in ONE disk read.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"yes"}]}}` + "\n" + `{"type":"event_msg","payload":{"type":"task_complete"}}` + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	if err := os.Chtimes(path, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}

	rAfter := codexTurnRunning(path)
	askAfter := codexHasOpenQuestion(path)
	if rAfter || askAfter {
		t.Fatalf("expected running=false, asking=false after completion; got (%v, %v)", rAfter, askAfter)
	}
	if got := codexTailDiskReads.Load() - readsBefore; got != 1 {
		t.Fatalf("expected exactly 1 disk read shared by running+asking checks, got %d", got)
	}
}

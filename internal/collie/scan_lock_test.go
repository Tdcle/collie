package collie

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func resetClaimedSnapshotTest(t *testing.T) {
	t.Helper()
	claimed.Lock()
	prev := claimed.m
	claimed.m = map[string]string{}
	claimed.Unlock()
	t.Cleanup(func() {
		claimed.Lock()
		claimed.m = prev
		claimed.Unlock()
	})
}

func resetAgyIndexTest(t *testing.T) {
	t.Helper()
	agyIndex.Lock()
	prevAt, prevRoot, prevWS := agyIndex.at, agyIndex.root, agyIndex.ws
	agyIndex.at, agyIndex.root, agyIndex.ws = time.Time{}, "", nil
	agyIndex.Unlock()
	t.Cleanup(func() {
		agyIndex.Lock()
		agyIndex.at, agyIndex.root, agyIndex.ws = prevAt, prevRoot, prevWS
		agyIndex.Unlock()
	})
}

func TestClaimBestCandidateConcurrentAndDoubleCheck(t *testing.T) {
	resetClaimedSnapshotTest(t)

	dir := t.TempDir()
	cands := make([]string, 3)
	for i := range cands {
		p := filepath.Join(dir, fmt.Sprintf("conv-%d", i), ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cands[i] = p
	}

	// Concurrent panes racing over the same ordered candidate list must each
	// claim a distinct transcript without duplication.
	const n = 3
	start := make(chan struct{})
	results := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pane := fmt.Sprintf("w1:p%d", idx+1)
			snap := takeClaimedSnapshot(pane, isAgyTranscriptPath)
			<-start
			results[idx] = claimBestCandidate(pane, isAgyTranscriptPath, cands, snap)
		}(i)
	}
	close(start)
	wg.Wait()

	seen := map[string]bool{}
	for i, got := range results {
		if got == "" {
			t.Fatalf("pane %d failed to claim a candidate", i+1)
		}
		if seen[got] {
			t.Fatalf("duplicate claim %q across panes: %v", got, results)
		}
		seen[got] = true
	}

	// Double-check with Windows path case/slash variant: if another pane claims
	// candidate[0] after snapshot is taken, claimBestCandidate must skip it and
	// fall through to candidate[1].
	resetClaimedSnapshotTest(t)
	snap := takeClaimedSnapshot("w2:p2", isAgyTranscriptPath)
	claimed.Lock()
	claimed.m[`C:\Users\Test\Brain\S1\transcript.jsonl`] = "w2:p1"
	claimed.Unlock()

	fallback := filepath.Join(dir, "conv-1", ".system_generated", "logs", "transcript.jsonl")
	got := claimBestCandidate("w2:p2", isAgyTranscriptPath, []string{
		`c:/users/test/brain/s1/transcript.jsonl`,
		fallback,
	}, snap)
	if got != fallback {
		t.Fatalf("expected fallback %q after concurrent Windows-variant claim, got %q", fallback, got)
	}

	// Same-pane concurrent claim: if another goroutine claims a valid file for
	// the same pane after snapshot, claimBestCandidate returns that existing file.
	resetClaimedSnapshotTest(t)
	snap2 := takeClaimedSnapshot("w3:p1", isAgyTranscriptPath)
	claimed.Lock()
	claimed.m[cands[2]] = "w3:p1"
	claimed.Unlock()
	if got := claimBestCandidate("w3:p1", isAgyTranscriptPath, cands[:2], snap2); got != cands[2] {
		t.Fatalf("expected existing owned file %q, got %q", cands[2], got)
	}
	if got := takeClaimedSnapshot("w3:p1", isAgyTranscriptPath).existingOwnedFile(); got != cands[2] {
		t.Fatalf("existing owned transcript = %q, want %q", got, cands[2])
	}
}

func TestGuessAgyLockFreeScanAndExclusion(t *testing.T) {
	resetClaimedSnapshotTest(t)
	resetAgyIndexTest(t)

	root := t.TempDir()
	cliRoot := filepath.Join(root, ".gemini", "antigravity-cli")
	brain := filepath.Join(cliRoot, "brain")
	ws := filepath.Join(root, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(brain, 0o755); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(cliRoot, "conversation_summaries.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT, workspace_uris TEXT, last_modified_time TEXT)`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	wsJSON, _ := json.Marshal([]string{ws})
	ids := []string{
		"11111111-1111-1111-1111-111111111111",
		"22222222-2222-2222-2222-222222222222",
		"33333333-3333-3333-3333-333333333333",
	}
	paths := make([]string, len(ids))
	for i, id := range ids {
		if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, ?, ?)`, id, string(wsJSON), now.Format("2006-01-02 15:04:05")); err != nil {
			db.Close()
			t.Fatal(err)
		}
		dir := filepath.Join(brain, id)
		p := filepath.Join(dir, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"type":"USER_INPUT"}`+"\n"), 0o600); err != nil {
			db.Close()
			t.Fatal(err)
		}
		paths[i] = p
	}
	db.Close()

	s := &Server{
		home: root,
		started: map[string]time.Time{
			"w1:p1": now.Add(-1 * time.Minute),
			"w1:p2": now.Add(-1 * time.Minute),
		},
		excludedSessions: map[string]bool{
			sessionExcludeKey("agy", ids[0]): true,
		},
	}

	// ids[0] is excluded by cross-node exclusion, so concurrent panes must claim
	// ids[1] and ids[2] exclusively.
	start := make(chan struct{})
	var p1, p2 string
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		p1 = s.guessAgy(brain, "w1:p1", ws)
	}()
	go func() {
		defer wg.Done()
		<-start
		p2 = s.guessAgy(brain, "w1:p2", ws)
	}()
	close(start)
	wg.Wait()

	if p1 == "" || p2 == "" || p1 == p2 {
		t.Fatalf("expected two distinct non-empty claims, got p1=%q p2=%q", p1, p2)
	}
	if p1 == paths[0] || p2 == paths[0] {
		t.Fatalf("excluded session %q was claimed: p1=%q p2=%q", paths[0], p1, p2)
	}
}

func TestAgyModelsCommandDisablesAutoUpdate(t *testing.T) {
	const key = "AGY_CLI_DISABLE_AUTO_UPDATE"
	t.Setenv(key, "false")
	cmd := agyModelsCommand(t.Context(), "agy")
	env := cmd.Environ()
	if !slices.Contains(env, key+"=true") || slices.Contains(env, key+"=false") {
		t.Fatal("agyModelsCommand did not override the inherited updater setting")
	}
	if os.Getenv(key) != "false" {
		t.Fatal("agyModelsCommand changed the parent process environment")
	}
}

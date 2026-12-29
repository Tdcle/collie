package collie

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@local",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	// Reset assertions compare the exact bytes written below.
	runGit("config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.txt")
	runGit("commit", "-m", "initial")
	return dir, runGit("rev-parse", "HEAD")
}

func TestTaskAttemptsGitAnchorIdempotentMigration(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "legacy.db")
	rawDB, err := sql.Open("sqlite", sqliteURI(p, ""))
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an older herd.db whose task_attempts lacks base_sha/head_sha/diff_hash.
	legacyAttempts := `
CREATE TABLE tasks (
 task_id TEXT PRIMARY KEY NOT NULL, parent_task_id TEXT NOT NULL, thread_id TEXT NOT NULL,
 project_id TEXT NOT NULL, role TEXT NOT NULL, contract_version INTEGER NOT NULL,
 goal TEXT NOT NULL, scope TEXT NOT NULL, acceptance TEXT NOT NULL, permission_ceiling TEXT NOT NULL,
 schedule_state TEXT NOT NULL, review_state TEXT NOT NULL,
 latest_attempt_id TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE task_attempts (
 attempt_id TEXT PRIMARY KEY NOT NULL, task_id TEXT NOT NULL,
 seq INTEGER NOT NULL, machine TEXT NOT NULL, engine TEXT NOT NULL,
 requested_model TEXT NOT NULL, actual_model TEXT NOT NULL DEFAULT '', effort TEXT NOT NULL,
 worker_name TEXT NOT NULL, pane_id TEXT NOT NULL DEFAULT '', native_session_id TEXT NOT NULL DEFAULT '',
 instance_epoch TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, started_at INTEGER NOT NULL,
 ended_at INTEGER NOT NULL DEFAULT 0, ack_state TEXT NOT NULL DEFAULT 'pending'
);
INSERT INTO tasks VALUES('t1','','chat:main','','worker',1,'goal','{}','[]','[]','running','pending','a1',1,1,1);
INSERT INTO task_attempts VALUES('a1','t1',1,'','codex','m','','','w1','','','','running',1,0,'pending');
`
	if _, err := rawDB.Exec(schema + legacyAttempts); err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// Opening twice must idempotently add base_sha, head_sha, diff_hash and preserve existing rows.
	for i := 0; i < 2; i++ {
		db, err := openDB(p)
		if err != nil {
			t.Fatalf("openDB pass %d: %v", i+1, err)
		}
		for _, col := range []string{"base_sha", "head_sha", "diff_hash"} {
			var exists bool
			if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('task_attempts') WHERE name=?)", col).Scan(&exists); err != nil {
				t.Fatal(err)
			}
			if !exists {
				t.Fatalf("pass %d: missing migrated column %q", i+1, col)
			}
		}
		l := NewTaskLedger(db)
		a, err := l.GetAttempt("a1")
		if err != nil {
			t.Fatalf("pass %d: GetAttempt(a1): %v", i+1, err)
		}
		if a.BaseSHA != "" || a.HeadSHA != "" || a.DiffHash != "" {
			t.Fatalf("expected empty nullable git columns on legacy row, got %+v", a)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGitAnchorRecordingDriftDetectionAndShow(t *testing.T) {
	t.Parallel()
	repo, baseSHA := initTestGitRepo(t)
	nonGit := t.TempDir()

	// Non-git directory safely returns empty anchor.
	if snap := probeLocalGitSnapshot(context.Background(), nonGit); snap.HeadSHA != "" || snap.DiffHash != "" {
		t.Fatalf("expected empty snapshot for non-git dir, got %+v", snap)
	}

	f := newRuntimeFixture(t)
	f.sp.mu.Lock()
	f.sp.st.Workers["w-git"] = &Worker{
		Name:      "w-git",
		Kind:      "codex",
		Driver:    appDriver,
		Machine:   "",
		Cwd:       repo,
		Task:      "edit app.txt",
		TaskID:    "t-git",
		AttemptID: "a-git",
		Status:    "working",
	}
	f.sp.mu.Unlock()

	if _, err := f.sp.ledger.Dispatch("disp-git", DispatchContractV1{
		TaskID: "t-git", ThreadID: "chat:main", Role: "worker", ContractVersion: 1, Goal: "edit app.txt",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.ledger.StartAttempt("start-git", AttemptSpec{
		Driver: appDriver, Cwd: repo, BaseSHA: baseSHA,
		TaskID: "t-git", AttemptID: "a-git", Machine: "", Engine: "codex", WorkerName: "w-git",
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate worker editing app.txt and submitting report.
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.reportWorker(reportSource{}, "w-git", "done editing", "t-git", "a-git", "ev-1"); err != nil {
		t.Fatalf("reportWorker: %v", err)
	}

	a, err := f.sp.ledger.GetAttempt("a-git")
	if err != nil {
		t.Fatal(err)
	}
	if a.BaseSHA != baseSHA || a.HeadSHA != baseSHA || a.DiffHash == "" {
		t.Fatalf("unexpected git anchor after report: base=%q head=%q diff=%q", a.BaseSHA, a.HeadSHA, a.DiffHash)
	}

	// Before workspace changes, Show reports git anchor without drift.
	out1, ok := f.sp.Show("w-git")
	if !ok || !strings.Contains(out1, "git: base="+shortGitSHA(baseSHA)) || strings.Contains(out1, "DRIFTED") {
		t.Fatalf("unexpected Show output before drift:\n%s", out1)
	}

	// Now mutate workspace (new commit) -> drift must be detected in Show and reviewTask.
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("v3-drifted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", repo, "commit", "-am", "post-submission drift")
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@local",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@local",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit drift: %v\n%s", err, out)
	}

	out2, ok := f.sp.Show("w-git")
	if !ok || !strings.Contains(out2, "[DRIFTED:") {
		t.Fatalf("expected [DRIFTED:] marker in Show output:\n%s", out2)
	}

	res := f.post(t, "tasks/t-git/accept", map[string]any{
		"attempt_id": "a-git",
		"note":       "checked",
	}, 200)
	ga, _ := res["git_anchor"].(map[string]any)
	if ga == nil || ga["drifted"] != true {
		t.Fatalf("expected drifted git_anchor in review response, got %+v", res)
	}
}

func TestReworkResetWorktreeGuardsAndExecution(t *testing.T) {
	t.Parallel()
	repo, baseSHA := initTestGitRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-worker")
	created, err := createGitWorktree(context.Background(), worktreeCreateReq{
		RepoDir:      repo,
		WorktreePath: wtDir,
		WorkerName:   "w-wt",
		Hash8:        "aabbccdd",
	})
	if err != nil {
		t.Fatalf("createGitWorktree: %v", err)
	}
	t.Cleanup(func() {
		_, _ = removeGitWorktree(context.Background(), worktreeRemoveReq{
			RepoRoot:     created.RepoRoot,
			WorktreePath: created.WorktreePath,
			Branch:       created.Branch,
			BaseSHA:      created.BaseSHA,
			Force:        true,
		})
	})

	// Make a commit and an untracked file inside the worktree.
	if err := os.WriteFile(filepath.Join(created.WorktreePath, "app.txt"), []byte("dirty-commit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(created.WorktreePath, "untracked.tmp"), []byte("junk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", created.WorktreePath, "commit", "-am", "wip commit")
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@local",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@local",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit in worktree: %v\n%s", err, out)
	}

	f := newRuntimeFixture(t)
	// Seed 1: non-worktree worker on primary repo -> MUST be strongly rejected.
	f.sp.mu.Lock()
	f.sp.st.Workers["w-main"] = &Worker{
		Name: "w-main", Kind: "codex", Driver: appDriver, Cwd: repo,
		TaskID: "t-main", AttemptID: "a-main", Status: "working",
	}
	// Seed 2: exclusive worktree worker.
	f.sp.st.Workers["w-wt"] = &Worker{
		Name: "w-wt", Kind: "codex", Driver: appDriver, Cwd: created.WorktreePath,
		WorktreePath: created.WorktreePath, WorktreeRepo: created.RepoRoot,
		WorktreeBranch: created.Branch, WorktreeBaseSHA: created.BaseSHA,
		TaskID: "t-wt", AttemptID: "a-wt", Status: "working",
	}
	f.sp.mu.Unlock()

	for _, s := range []struct{ tid, aid, wname, cwd, sha string }{
		{"t-main", "a-main", "w-main", repo, baseSHA},
		{"t-wt", "a-wt", "w-wt", created.WorktreePath, created.BaseSHA},
	} {
		if _, err := f.sp.ledger.Dispatch("d-"+s.tid, DispatchContractV1{
			TaskID: s.tid, ThreadID: "chat:main", Role: "worker", ContractVersion: 1, Goal: "test",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.sp.ledger.StartAttempt("s-"+s.aid, AttemptSpec{
			Driver: appDriver, Cwd: s.cwd, BaseSHA: s.sha,
			TaskID: s.tid, AttemptID: s.aid, Engine: "codex", WorkerName: s.wname,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.sp.reportWorker(reportSource{}, s.wname, "submitted", s.tid, s.aid, "ev-"+s.aid); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Non-worktree worker MUST be rejected, leaving primary repo untouched.
	errMain := f.sp.resetExclusiveWorktreeForAttempt(context.Background(), "t-main", "a-main")
	if errMain == nil || !strings.Contains(errMain.Error(), "not in an exclusive --worktree") {
		t.Fatalf("expected non-worktree rejection, got %v", errMain)
	}
	// Also test direct resetGitWorktree refuses a primary repo directory.
	if err := resetGitWorktree(context.Background(), repo, baseSHA); err == nil || !strings.Contains(err.Error(), "primary git repository") {
		t.Fatalf("expected resetGitWorktree to refuse primary repo, got %v", err)
	}

	// 2. Active sibling worker sharing the worktree path MUST be rejected.
	f.sp.mu.Lock()
	f.sp.st.Workers["w-sibling"] = &Worker{
		Name: "w-sibling", Kind: "codex", Driver: appDriver, Cwd: created.WorktreePath,
		Status: "working",
	}
	f.sp.mu.Unlock()
	if err := f.sp.resetExclusiveWorktreeForAttempt(context.Background(), "t-wt", "a-wt"); err == nil || !strings.Contains(err.Error(), "shares worktree path") {
		t.Fatalf("expected shared-worker rejection, got %v", err)
	}
	f.sp.mu.Lock()
	delete(f.sp.st.Workers, "w-sibling")
	f.sp.mu.Unlock()

	// 3. Presence of index.lock MUST return an explicit error.
	gitDirOut, err := exec.Command("git", "-C", created.WorktreePath, "rev-parse", "--git-dir").Output()
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(strings.TrimSpace(string(gitDirOut)), "index.lock")
	if err := os.WriteFile(lockPath, []byte("locked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.sp.resetExclusiveWorktreeForAttempt(context.Background(), "t-wt", "a-wt"); err == nil || !strings.Contains(err.Error(), "index.lock") {
		t.Fatalf("expected index.lock error, got %v", err)
	}
	_ = os.Remove(lockPath)

	// 4. Exclusive worktree with valid base_sha succeeds via review API with reset_worktree=true.
	f.post(t, "tasks/t-wt/rework", map[string]any{
		"attempt_id":     "a-wt",
		"note":           "retry from clean base",
		"reset_worktree": true,
	}, 200)

	// Verify worktree HEAD is back at baseSHA, app.txt is "v1\n", and untracked.tmp is cleaned.
	snap := probeLocalGitSnapshot(context.Background(), created.WorktreePath)
	if snap.HeadSHA != created.BaseSHA {
		t.Fatalf("worktree HEAD after reset = %s, want %s", snap.HeadSHA, created.BaseSHA)
	}
	body, err := os.ReadFile(filepath.Join(created.WorktreePath, "app.txt"))
	if err != nil || string(body) != "v1\n" {
		t.Fatalf("app.txt after reset = %q (err=%v), want v1", string(body), err)
	}
	if _, err := os.Stat(filepath.Join(created.WorktreePath, "untracked.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked.tmp cleaned, stat err=%v", err)
	}

	// 5. CLI --reset-worktree rejected on accept.
	if err := cliReview("accept", []string{"--attempt-id", "a-wt", "--reset-worktree", "t-wt"}); err == nil {
		t.Fatal("expected CLI error for --reset-worktree on accept")
	}
}

func TestHandoffBriefTailTruncationPreservesRootCause(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := testLedgerAt(t, filepath.Join(dir, "herd.db"))
	sp := &Super{db: l.db, dir: dir, ledger: l}
	task := DispatchContractV1{
		TaskID: "t-ho", ThreadID: "chat:main", Role: "worker", ContractVersion: 1, Goal: "fix failing build",
	}
	if _, err := sp.ledger.Dispatch("d-ho", task); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.ledger.StartAttempt("s-ho", AttemptSpec{
		Driver: appDriver, TaskID: "t-ho", AttemptID: "a-ho", Engine: "codex", WorkerName: "w-ho",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.ledger.Report(ReportPayloadV1{
		TaskID: "t-ho", AttemptID: "a-ho", EventID: "r1", Seq: 1, Kind: "result",
		Summary: "failed", Artifacts: []ReportArtifact{{Name: "log", URI: "file:///tmp/build.log"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Insert a failed toolActivity with >3000 chars of output where the root cause is at the tail.
	longOut := "NOISE_PREFIX_LINE\n" + strings.Repeat("compiling module ok...\n", 150) + "\nFATAL: undefined symbol ROOT_CAUSE_EXIT_42\nexited with code 2"
	rawEv, err := MarshalEngineEvent(ToolActivity{
		EventHeader: EventHeader{Sequence: 1},
		ItemID:      "cmd-1",
		Type:        "commandExecution",
		Phase:       "completed",
		Item:        []byte(`{"status":"failed","exitCode":2,"aggregatedOutput":` + mustJSONString(longOut) + `}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec("INSERT INTO engine_events VALUES('','a-ho','h-ho',1,1,1,?)", string(rawEv)); err != nil {
		t.Fatal(err)
	}

	gotTask, err := sp.ledger.GetTask("t-ho")
	if err != nil {
		t.Fatal(err)
	}
	brief, err := sp.ledger.handoffBrief(gotTask, "a-ho", "Fix the build failure.")
	if err != nil {
		t.Fatalf("handoffBrief: %v", err)
	}
	if !strings.Contains(brief, "Recent failure output (tail):\n[truncated]\n") {
		t.Fatalf("expected truncated tail header in handoffBrief, got:\n%s", brief)
	}
	if !strings.Contains(brief, "ROOT_CAUSE_EXIT_42") {
		t.Fatalf("expected root cause preserved in handoffBrief, got:\n%s", brief)
	}
	if strings.Contains(brief, "NOISE_PREFIX_LINE") {
		t.Fatalf("expected leading noise truncated out of handoffBrief")
	}
	// Verify tail length is bounded to handoffTailMaxRunes (1900 runes).
	idx := strings.Index(brief, "[truncated]\n")
	tailPart := brief[idx+len("[truncated]\n"):]
	endIdx := strings.Index(tailPart, "\nFix the build failure.")
	if endIdx < 0 {
		t.Fatalf("missing instruction after tail")
	}
	tailRunes := len([]rune(tailPart[:endIdx]))
	if tailRunes < 1800 || tailRunes > 2000 {
		t.Fatalf("tail runes = %d, want between 1800 and 2000", tailRunes)
	}
}

package collie

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspacePathsOverlap(t *testing.T) {
	// Same directory
	if !workspacePathsOverlap("/tmp/repo", "/tmp/repo/") {
		t.Fatal("expected identical paths to overlap")
	}
	// Parent / child
	if !workspacePathsOverlap("/tmp/repo", "/tmp/repo/sub/dir") {
		t.Fatal("expected parent/child to overlap")
	}
	if !workspacePathsOverlap("/tmp/repo/sub/dir", "/tmp/repo") {
		t.Fatal("expected child/parent to overlap")
	}
	// Sibling prefix must NOT overlap
	if workspacePathsOverlap("/tmp/repo", "/tmp/repo2") {
		t.Fatal("expected /tmp/repo and /tmp/repo2 NOT to overlap")
	}
	// Windows case-insensitive + slash normalization
	if !workspacePathsOverlap(`C:\Users\Alice\Repo`, `c:/users/alice/repo/pkg`) {
		t.Fatal("expected Windows parent/child to overlap")
	}
	if workspacePathsOverlap(`C:\Users\Alice\Repo`, `C:\Users\Alice\Repo2`) {
		t.Fatal("expected Windows siblings NOT to overlap")
	}
}

func TestWorkspaceLeaseConflictAndAllowSharedCwd(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	workers := map[string]*Worker{
		"w-active": {Name: "w-active", Machine: "", Cwd: dir, Status: "running"},
		"w-ended":  {Name: "w-ended", Machine: "", Cwd: "/other", Ended: true},
		"w-ro":     {Name: "w-ro", Machine: "", Cwd: "/ro-dir", EngineOpen: &OpenSpec{Sandbox: "read-only"}},
	}

	// Same dir conflicts with w-active.
	if c := findWorkspaceLeaseConflict(workers, "", dir); c == nil || c.Name != "w-active" {
		t.Fatalf("expected conflict with w-active, got %+v", c)
	}
	// Subdirectory conflicts with w-active.
	if c := findWorkspaceLeaseConflict(workers, "", sub); c == nil || c.Name != "w-active" {
		t.Fatalf("expected subdirectory conflict with w-active, got %+v", c)
	}
	// Different machine does not conflict.
	if c := findWorkspaceLeaseConflict(workers, "win-1", dir); c != nil {
		t.Fatalf("expected no conflict on different machine, got %+v", c)
	}
	// Ended worker does not hold lease.
	if c := findWorkspaceLeaseConflict(workers, "", "/other"); c != nil {
		t.Fatalf("expected ended worker not to conflict, got %+v", c)
	}
	// Read-only worker does not hold write lease.
	if c := findWorkspaceLeaseConflict(workers, "", "/ro-dir"); c != nil {
		t.Fatalf("expected read-only worker not to conflict, got %+v", c)
	}
}

func TestSpawnWorkspaceLeaseAndWorktree(t *testing.T) {
	// Create a real temporary git repo.
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")

	// Non-git directory must fail with explicit error.
	nonGit := t.TempDir()
	wtBad := filepath.Join(t.TempDir(), "wt-bad")
	if _, err := createGitWorktree(context.Background(), nonGit, wtBad); err == nil || !strings.Contains(err.Error(), "Git repository") {
		t.Fatalf("expected explicit Git repository error, got %v", err)
	}

	// Create and remove worktree in real Git repo.
	wtDir := filepath.Join(t.TempDir(), "wt-worker-1")
	root, err := createGitWorktree(context.Background(), repo, wtDir)
	if err != nil {
		t.Fatal(err)
	}
	if canonicalWorkspacePath(root) != canonicalWorkspacePath(repo) {
		t.Fatalf("repoRoot = %q, want %q", root, repo)
	}
	if _, err := os.Stat(filepath.Join(wtDir, "README.md")); err != nil {
		t.Fatalf("expected README.md in worktree: %v", err)
	}
	// Worktree directory must NOT overlap the parent repo lease.
	if workspacePathsOverlap(repo, wtDir) {
		t.Fatalf("worktree %q should not overlap parent repo %q", wtDir, repo)
	}
	// Make a read-only file inside worktree to exercise Windows-compatible cleanup.
	roFile := filepath.Join(wtDir, "readonly.txt")
	if err := os.WriteFile(roFile, []byte("ro"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := removeGitWorktree(context.Background(), root, wtDir); err != nil {
		t.Fatalf("removeGitWorktree failed: %v", err)
	}
	if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir %q removed, stat err = %v", wtDir, err)
	}
}

func TestSuperSpawnLeaseEnforcementAndAllowSharedCwd(t *testing.T) {
	f := newRuntimeFixture(t)
	f.machine.Agents = []string{"codex"}
	f.machine.EngineCaps = []string{identityCap, engineCapability}

	// First worker acquires lease on C:\repo.
	_ = f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "cwd": `C:\repo`, "name": "w-first", "task": "first task",
	}, 202)

	// Second worker on same dir or subdirectory is rejected with conflict name.
	errResp := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "cwd": `C:\repo\pkg`, "name": "w-sub", "task": "sub task",
	}, 400)
	msg, _ := errResp["error"].(string)
	if !strings.Contains(msg, "w-first") || !strings.Contains(msg, "--allow-shared-cwd") {
		t.Fatalf("expected conflict error mentioning w-first and --allow-shared-cwd, got %q", msg)
	}

	// Explicit --allow-shared-cwd succeeds.
	okResp := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "cwd": `C:\repo\pkg`, "name": "w-shared", "task": "shared task", "allow_shared_cwd": true,
	}, 202)
	if okResp["worker"] != "w-shared" {
		t.Fatalf("expected w-shared to spawn, got %#v", okResp)
	}
}


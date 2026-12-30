package collie

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShortWorktreeLeafAndExtendedPath(t *testing.T) {
	t.Parallel()

	if got := shortWorktreeLeaf("collie/long-worker-name-a1b2c3d4"); got != "w-a1b2c3d4" {
		t.Fatalf("shortWorktreeLeaf hex = %q, want w-a1b2c3d4", got)
	}
	fallback1 := shortWorktreeLeaf("collie/worker-nothex")
	fallback2 := shortWorktreeLeaf("collie/worker-nothex")
	if fallback1 != fallback2 || len(fallback1) != 10 || !strings.HasPrefix(fallback1, "w-") || !isValidGitSHA(fallback1[2:]) {
		t.Fatalf("shortWorktreeLeaf fallback = %q / %q", fallback1, fallback2)
	}
	if got := shortWorktreeLeaf("collie/worker-1234"); len(got) != 10 || !strings.HasPrefix(got, "w-") || !isValidGitSHA(got[2:]) {
		t.Fatalf("shortWorktreeLeaf short suffix = %q", got)
	}

	extCases := []struct {
		in, want string
	}{
		{`C:\cw\w-a1b2c3d4`, `\\?\C:\cw\w-a1b2c3d4`},
		{`c:/cw/w-a1b2c3d4`, `\\?\C:\cw\w-a1b2c3d4`},
		{`\\?\C:\cw\w-a1b2c3d4`, `\\?\C:\cw\w-a1b2c3d4`},
		{`\\server\share\cw\w-a1b2c3d4`, `\\?\UNC\server\share\cw\w-a1b2c3d4`},
	}
	for _, tc := range extCases {
		if got := extendedWorktreePath(tc.in); got != tc.want {
			t.Errorf("extendedWorktreePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, msg := range []string{
		"error: Filename too long",
		"file name too long",
		"path too long",
		"error: failed to delete 'w-12345678': Filename too long",
		"cannot remove directory",
		"failed to remove directory",
		"could not remove directory",
		"unable to remove directory",
		"Directory not empty",
	} {
		if !windowsRemovalError(msg) {
			t.Errorf("windowsRemovalError(%q) = false, want true", msg)
		}
	}
	for _, msg := range []string{
		"fatal: 'w-12345678' contains modified or untracked files",
		"fatal: cannot remove a locked working tree",
		"fatal: 'repo' is a main working tree",
		"fatal: not a working tree",
		"fatal: failed to delete locked working tree",
		"fatal: failed to delete; contains modified or untracked files",
	} {
		if windowsRemovalError(msg) {
			t.Errorf("windowsRemovalError(%q) = true, want false", msg)
		}
	}
}

func TestWindowsWorktreeShortPathAndFallback(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific worktree path behavior")
	}

	sysDrive := os.Getenv("SystemDrive")
	if isDriveRoot(sysDrive) && len(sysDrive) == 2 {
		roots := shortWorktreeRoots()
		if len(roots) < 2 || !samePath(roots[0], sysDrive+`\cw`) || !samePath(roots[1], filepath.Join(canonicalTempDir(), "cw")) {
			t.Fatalf("shortWorktreeRoots() = %v, want [%s\\cw %s\\cw]", roots, sysDrive, canonicalTempDir())
		}
	}

	fakeTmp := filepath.Join(t.TempDir(), "tmp")
	if err := os.MkdirAll(fakeTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SystemDrive", "")
	t.Setenv("TMP", fakeTmp)
	t.Setenv("TEMP", fakeTmp)

	roots := shortWorktreeRoots()
	wantRoot := filepath.Join(canonicalTempDir(), "cw")
	if len(roots) != 1 || !samePath(roots[0], wantRoot) {
		t.Fatalf("fallback shortWorktreeRoots() = %v, want [%s]", roots, wantRoot)
	}

	globalBeforeOut, globalBeforeErr := exec.Command("git", "config", "--global", "--get", "core.longpaths").CombinedOutput()

	repo, _ := initTestGitRepo(t)
	created, err := createGitWorktree(context.Background(), worktreeCreateReq{
		RepoDir:    repo,
		WorkerName: "very-long-worker-name-for-short-path",
		Hash8:      "a1b2c3d4",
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

	wantPath := filepath.Join(wantRoot, "w-a1b2c3d4")
	if !samePath(created.WorktreePath, wantPath) {
		t.Fatalf("WorktreePath = %q, want %q", created.WorktreePath, wantPath)
	}
	if created.Branch != "collie/very-long-worker-name-for-short-path-a1b2c3d4" {
		t.Fatalf("Branch = %q, want collie/very-long-worker-name-for-short-path-a1b2c3d4", created.Branch)
	}

	globalAfterOut, globalAfterErr := exec.Command("git", "config", "--global", "--get", "core.longpaths").CombinedOutput()
	if (globalBeforeErr == nil) != (globalAfterErr == nil) || string(globalBeforeOut) != string(globalAfterOut) {
		t.Fatalf("global core.longpaths changed: before=(%q, %v) after=(%q, %v)", globalBeforeOut, globalBeforeErr, globalAfterOut, globalAfterErr)
	}

	// Verify managedWindowsWorktree accepts drive short root, temp short root, and legacy root.
	t.Setenv("SystemDrive", "C:")
	for _, okReq := range []worktreeRemoveReq{
		{WorktreePath: `C:\cw\w-a1b2c3d4`, Branch: created.Branch},
		{WorktreePath: filepath.Join(canonicalTempDir(), "cw", "w-a1b2c3d4"), Branch: created.Branch},
		{WorktreePath: filepath.Join(canonicalTempDir(), "collie-worktrees", "very-long-worker-name-for-short-path-a1b2c3d4"), Branch: created.Branch},
	} {
		if !managedWindowsWorktree(okReq) {
			t.Errorf("managedWindowsWorktree(%+v) = false, want true", okReq)
		}
	}
	for _, badReq := range []worktreeRemoveReq{
		{WorktreePath: filepath.Join(t.TempDir(), "other"), Branch: created.Branch},
		{WorktreePath: filepath.Join(fakeTmp, "cw", "..", "other"), Branch: created.Branch},
		{WorktreePath: filepath.Join(canonicalTempDir(), "cw", "w-a1b2c3d4"), Branch: "main"},
		{WorktreePath: filepath.Join(canonicalTempDir(), "cw", "w-a1b2c3d4"), Branch: "feature/x"},
	} {
		if managedWindowsWorktree(badReq) {
			t.Errorf("managedWindowsWorktree(%+v) = true, want false", badReq)
		}
	}
}

func TestWindowsWorktreeDeepPathAndRetentionGuards(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific deep-path worktree behavior")
	}

	origRemove := runWorktreeRemove
	t.Cleanup(func() { runWorktreeRemove = origRemove })

	fakeTmp := filepath.Join(t.TempDir(), "tmp")
	if err := os.MkdirAll(fakeTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SystemDrive", "")
	t.Setenv("TMP", fakeTmp)
	t.Setenv("TEMP", fakeTmp)

	repo, _ := initTestGitRepo(t)
	runRepoGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := workspaceGit(context.Background(), append([]string{"-C", dir}, args...)...)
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

	seg := strings.Repeat("d", 45)
	deepRel := filepath.Join(seg, seg, seg, seg, seg, seg, "nested-deep-file.txt")
	deepInRepo := filepath.Join(repo, deepRel)
	if err := os.MkdirAll(extendedWorktreePath(filepath.Dir(deepInRepo)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extendedWorktreePath(deepInRepo), []byte("deep-v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRepoGit(repo, "add", "--all")
	runRepoGit(repo, "commit", "-m", "add deep path")

	newDeepWT := func(worker, hash8 string) worktreeCreateResp {
		t.Helper()
		created, err := createGitWorktree(context.Background(), worktreeCreateReq{
			RepoDir:    repo,
			WorkerName: worker,
			Hash8:      hash8,
		})
		if err != nil {
			t.Fatalf("createGitWorktree(%s): %v", worker, err)
		}
		t.Cleanup(func() {
			runWorktreeRemove = origRemove
			_, _ = removeGitWorktree(context.Background(), worktreeRemoveReq{
				RepoRoot:     created.RepoRoot,
				WorktreePath: created.WorktreePath,
				Branch:       created.Branch,
				BaseSHA:      created.BaseSHA,
				Force:        true,
			})
		})
		return created
	}

	branchExists := func(branch string) bool {
		cmd := workspaceGit(context.Background(), "-C", repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
		return cmd.Run() == nil
	}
	worktreeListed := func(wtPath string) bool {
		out := runRepoGit(repo, "worktree", "list", "--porcelain")
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "worktree ") && samePath(strings.TrimPrefix(line, "worktree "), wtPath) {
				return true
			}
		}
		return false
	}

	// 1. Real deep path creation + uncommitted/unmerged guards + clean removal with ignored read-only deep file.
	wt := newDeepWT("very-long-worker-name-for-windows-short-path-check", "deadbeef")
	wantPath := filepath.Join(canonicalTempDir(), "cw", "w-deadbeef")
	if !samePath(wt.WorktreePath, wantPath) {
		t.Fatalf("WorktreePath = %q, want %q", wt.WorktreePath, wantPath)
	}
	if wt.Branch != "collie/very-long-worker-name-for-windows-short-path-check-deadbeef" {
		t.Fatalf("Branch = %q", wt.Branch)
	}
	deepInWT := filepath.Join(wt.WorktreePath, deepRel)
	if len(deepInWT) <= 260 {
		t.Fatalf("expected deep path > 260 chars, got %d: %q", len(deepInWT), deepInWT)
	}
	gotBody, err := os.ReadFile(extendedWorktreePath(deepInWT))
	if err != nil || string(gotBody) != "deep-v1\n" {
		t.Fatalf("deep file read = %q (err=%v), want deep-v1", gotBody, err)
	}

	// Uncommitted change guard.
	if err := os.WriteFile(extendedWorktreePath(deepInWT), []byte("dirty-deep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resDirty, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wt.RepoRoot, WorktreePath: wt.WorktreePath, Branch: wt.Branch, BaseSHA: wt.BaseSHA, Force: false,
	})
	if err != nil || !resDirty.Retained || resDirty.Removed || !strings.Contains(resDirty.Reason, "uncommitted changes") {
		t.Fatalf("dirty deep worktree: res=%+v err=%v", resDirty, err)
	}
	if _, err := os.Stat(extendedWorktreePath(deepInWT)); err != nil {
		t.Fatalf("dirty deep file lost: %v", err)
	}

	// Unmerged commit guard.
	runRepoGit(wt.WorktreePath, "add", "--all")
	runRepoGit(wt.WorktreePath, "commit", "-m", "deep wip commit")
	resUnmerged, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wt.RepoRoot, WorktreePath: wt.WorktreePath, Branch: wt.Branch, BaseSHA: wt.BaseSHA, Force: false,
	})
	if err != nil || !resUnmerged.Retained || resUnmerged.Removed || !strings.Contains(resUnmerged.Reason, "unmerged") {
		t.Fatalf("unmerged deep worktree: res=%+v err=%v", resUnmerged, err)
	}

	// Reset back to BaseSHA, add ignored read-only deep file, and remove cleanly with Force=false.
	runRepoGit(wt.WorktreePath, "reset", "--hard", wt.BaseSHA)
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.WriteFile(excludePath, []byte("ignored-deep.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ignoredDeep := filepath.Join(filepath.Dir(deepInWT), "ignored-deep.txt")
	if err := os.WriteFile(extendedWorktreePath(ignoredDeep), []byte("ro"), 0o444); err != nil {
		t.Fatal(err)
	}
	resClean, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wt.RepoRoot, WorktreePath: wt.WorktreePath, Branch: wt.Branch, BaseSHA: wt.BaseSHA, Force: false,
	})
	if err != nil || !resClean.Removed || resClean.Retained {
		t.Fatalf("clean deep removal failed: res=%+v err=%v", resClean, err)
	}
	if _, err := os.Stat(extendedWorktreePath(wt.WorktreePath)); !os.IsNotExist(err) {
		t.Fatalf("clean deep worktree still exists: %v", err)
	}
	if worktreeListed(wt.WorktreePath) || branchExists(wt.Branch) {
		t.Fatalf("clean deep worktree still listed=%v branchExists=%v", worktreeListed(wt.WorktreePath), branchExists(wt.Branch))
	}

	// 2. Deterministic \\?\ fallback + git worktree prune sub-cases.
	// Sub-case A: Clean managed deep-path worktree (Force=false).
	wtA := newDeepWT("fallback-clean", "1111aaaa")
	runWorktreeRemove = func(context.Context, ...string) ([]byte, error) {
		return []byte("error: failed to delete '" + wtA.WorktreePath + "': Filename too long"), errors.New("exit status 1")
	}
	resA, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wtA.RepoRoot, WorktreePath: wtA.WorktreePath, Branch: wtA.Branch, BaseSHA: wtA.BaseSHA, Force: false,
	})
	if err != nil || !resA.Removed {
		t.Fatalf("sub-case A failed: res=%+v err=%v", resA, err)
	}
	if _, err := os.Stat(extendedWorktreePath(wtA.WorktreePath)); !os.IsNotExist(err) {
		t.Fatalf("sub-case A dir remains: %v", err)
	}
	if worktreeListed(wtA.WorktreePath) || branchExists(wtA.Branch) {
		t.Fatalf("sub-case A still listed=%v branchExists=%v", worktreeListed(wtA.WorktreePath), branchExists(wtA.Branch))
	}

	// Sub-case B: Dirty and unmerged managed worktree (Force=false) retained BEFORE fallback hook runs.
	runWorktreeRemove = origRemove
	wtB := newDeepWT("fallback-retain", "2222bbbb")
	dirtyB := filepath.Join(wtB.WorktreePath, deepRel)
	if err := os.WriteFile(extendedWorktreePath(dirtyB), []byte("keep-dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hookCalled := false
	runWorktreeRemove = func(context.Context, ...string) ([]byte, error) {
		hookCalled = true
		return nil, errors.New("should not run")
	}
	resB1, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wtB.RepoRoot, WorktreePath: wtB.WorktreePath, Branch: wtB.Branch, BaseSHA: wtB.BaseSHA, Force: false,
	})
	if err != nil || !resB1.Retained || hookCalled {
		t.Fatalf("sub-case B dirty: res=%+v err=%v hookCalled=%v", resB1, err, hookCalled)
	}
	runRepoGit(wtB.WorktreePath, "add", "--all")
	runRepoGit(wtB.WorktreePath, "commit", "-m", "keep unmerged")
	resB2, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wtB.RepoRoot, WorktreePath: wtB.WorktreePath, Branch: wtB.Branch, BaseSHA: wtB.BaseSHA, Force: false,
	})
	if err != nil || !resB2.Retained || hookCalled {
		t.Fatalf("sub-case B unmerged: res=%+v err=%v hookCalled=%v", resB2, err, hookCalled)
	}

	// Sub-case C: Unmanaged worktree path outside Collie roots (Force=false) must NOT be deleted.
	runWorktreeRemove = origRemove
	unmanagedPath := filepath.Join(t.TempDir(), "unmanaged-wt")
	unmanaged, err := createGitWorktree(context.Background(), worktreeCreateReq{
		RepoDir: repo, WorktreePath: unmanagedPath, WorkerName: "unmanaged", Hash8: "3333cccc",
	})
	if err != nil {
		t.Fatalf("create unmanaged worktree: %v", err)
	}
	t.Cleanup(func() {
		runWorktreeRemove = origRemove
		_, _ = removeGitWorktree(context.Background(), worktreeRemoveReq{
			RepoRoot: unmanaged.RepoRoot, WorktreePath: unmanaged.WorktreePath, Branch: unmanaged.Branch, BaseSHA: unmanaged.BaseSHA, Force: true,
		})
	})
	runWorktreeRemove = func(context.Context, ...string) ([]byte, error) {
		return []byte("error: failed to delete '" + unmanaged.WorktreePath + "': Filename too long"), errors.New("exit status 1")
	}
	if _, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: unmanaged.RepoRoot, WorktreePath: unmanaged.WorktreePath, Branch: unmanaged.Branch, BaseSHA: unmanaged.BaseSHA, Force: false,
	}); err == nil {
		t.Fatal("sub-case C expected error for unmanaged worktree")
	}
	if _, err := os.Stat(extendedWorktreePath(unmanaged.WorktreePath)); err != nil {
		t.Fatalf("sub-case C deleted unmanaged worktree: %v", err)
	}

	// Sub-case D: Managed worktree when simulated error reports modified/untracked files must NOT be deleted.
	runWorktreeRemove = origRemove
	wtD := newDeepWT("fallback-refuse", "4444dddd")
	runWorktreeRemove = func(context.Context, ...string) ([]byte, error) {
		return []byte("fatal: contains modified or untracked files"), errors.New("exit status 128")
	}
	if _, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wtD.RepoRoot, WorktreePath: wtD.WorktreePath, Branch: wtD.Branch, BaseSHA: wtD.BaseSHA, Force: false,
	}); err == nil {
		t.Fatal("sub-case D expected error for modified/untracked message")
	}
	if _, err := os.Stat(extendedWorktreePath(wtD.WorktreePath)); err != nil {
		t.Fatalf("sub-case D deleted worktree: %v", err)
	}

	// Sub-case E: Unmerged managed deep-path worktree (Force=true) succeeds via \\?\ fallback + prune + branch -D.
	runWorktreeRemove = origRemove
	wtE := newDeepWT("fallback-force", "5555eeee")
	if err := os.WriteFile(extendedWorktreePath(filepath.Join(wtE.WorktreePath, deepRel)), []byte("discard-me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runRepoGit(wtE.WorktreePath, "add", "--all")
	runRepoGit(wtE.WorktreePath, "commit", "-m", "unmerged discard")
	runWorktreeRemove = func(context.Context, ...string) ([]byte, error) {
		return []byte("error: failed to delete '" + wtE.WorktreePath + "': Filename too long"), errors.New("exit status 1")
	}
	resE, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot: wtE.RepoRoot, WorktreePath: wtE.WorktreePath, Branch: wtE.Branch, BaseSHA: wtE.BaseSHA, Force: true,
	})
	if err != nil || !resE.Removed {
		t.Fatalf("sub-case E failed: res=%+v err=%v", resE, err)
	}
	if _, err := os.Stat(extendedWorktreePath(wtE.WorktreePath)); !os.IsNotExist(err) {
		t.Fatalf("sub-case E dir remains: %v", err)
	}
	if worktreeListed(wtE.WorktreePath) || branchExists(wtE.Branch) {
		t.Fatalf("sub-case E still listed=%v branchExists=%v", worktreeListed(wtE.WorktreePath), branchExists(wtE.Branch))
	}
}

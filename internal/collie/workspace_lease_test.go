package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepRetainedWorktreeBeyondHistory(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	base := time.Now()
	old := &Worker{Name: "old", Ended: true, CreatedAt: base, WorktreeRetained: true,
		WorktreePath: filepath.Join(t.TempDir(), "deleted"), WorktreeBranch: "collie/old", WorktreeNote: "old hint"}
	sp.st.Workers[old.Name] = old
	for i := 1; i <= keepEndedWorkers; i++ {
		name := fmt.Sprintf("recent-%d", i)
		sp.st.Workers[name] = &Worker{Name: name, Ended: true, CreatedAt: base.Add(time.Duration(i) * time.Second)}
	}
	if err := saveState(sp.db, sp.st, nil); err != nil {
		t.Fatal(err)
	}
	sp.st = ledgerOK[*State](t)(loadState(sp.db, sp.dir))
	sp.st.trim()
	if sp.st.Workers[old.Name] == nil {
		t.Fatal("retained worker lost before sweep")
	}
	sp.sweepEndedWorktrees()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	got := ledgerOK[*Worker](t)(readStoredWorker(t.Context(), sp.db, old.Name))
	if got.WorktreeRetained || got.WorktreePath != "" || got.WorktreeNote != "" || got.WorktreeBranch != "" {
		t.Fatalf("stale retention after flush: %+v", got)
	}
	if list := ledgerOK[string](t)(sp.listWork(listOptions{})); strings.Contains(list, "old hint") {
		t.Fatalf("ghost remains in list: %s", list)
	}
}

func TestSweepRetainedWorktreeRemote(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	w := &Worker{Name: "wk", Machine: "node", Stopped: true, WorktreeRetained: true,
		WorktreePath: "/work", WorktreeNote: "original"}
	sp.st.Workers[w.Name] = w
	calls := 0
	handler := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls++
		var req worktreeRemoveReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Force || req.WorktreePath != "/work" {
			t.Fatalf("unexpected request %+v, err=%v", req, err)
		}
		switch calls {
		case 1:
			writeJSON(rw, 200, worktreeRemoveResp{Retained: true, Hint: "still dirty"})
		case 2:
			http.Error(rw, "offline", 503)
		default:
			writeJSON(rw, 200, worktreeRemoveResp{Removed: true})
		}
	})
	s.fleet.attach(&Machine{ID: "node", Online: true, client: &http.Client{Transport: &nodeHTTPTransport{handler: handler}}})
	before := len(sp.st.Entries)
	for i := 1; i <= 2; i++ {
		sp.sweepEndedWorktrees()
		sp.sweepEndedWorktrees()
		if calls != i || !w.WorktreeRetained || w.WorktreeNote != "original" || sp.dirtyWorkers[w.Name] || len(sp.st.Entries) != before {
			t.Fatalf("unexpected repeat or mutation: calls=%d worker=%+v", calls, w)
		}
		now = now.Add(time.Minute)
	}
	sp.sweepEndedWorktrees()
	if calls != 3 || w.WorktreeRetained || w.WorktreePath != "" || w.WorktreeNote != "" || !sp.dirtyWorkers[w.Name] {
		t.Fatalf("removal not recorded: calls=%d worker=%+v", calls, w)
	}
}

func TestStopWorktreeSaveFailureCanFlushLater(t *testing.T) {
	t.Parallel()
	for name, result := range map[string]worktreeRemoveResp{
		"retained": {Retained: true, Hint: "unmerged"},
		"removed":  {Removed: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, sp := newTestServerEnv(t)
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, 200, result)
			})
			s.fleet.attach(&Machine{ID: "node", Online: true, client: &http.Client{Transport: &nodeHTTPTransport{handler: handler}}})
			sp.st.Workers["wk"] = &Worker{Name: "wk", Machine: "node", WorktreePath: "/work", WorktreeBranch: "branch"}
			if _, err := sp.db.Exec(`CREATE TRIGGER fail_save BEFORE INSERT ON workers BEGIN SELECT RAISE(ABORT, 'disk failure'); END`); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			s.superStop(rec, httptest.NewRequest("POST", "/api/super/stop", strings.NewReader(`{"worker":"wk"}`)))
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 500 ||
				body["ok"] != false || body["stopped"] != true || body["worktree_removed"] != result.Removed ||
				!strings.Contains(rec.Body.String(), "failed to save worktree") || !sp.dirtyWorkers["wk"] {
				t.Fatalf("status=%d body=%s dirty=%v", rec.Code, rec.Body, sp.dirtyWorkers)
			}
			if _, err := sp.db.Exec("DROP TRIGGER fail_save"); err != nil {
				t.Fatal(err)
			}
			if err := sp.flush(); err != nil {
				t.Fatal(err)
			}
			w, err := readStoredWorker(t.Context(), sp.db, "wk")
			if err != nil || !w.Stopped || w.WorktreeRetained != result.Retained || w.WorktreeNote != result.Hint ||
				(w.WorktreePath == "") != result.Removed || (w.WorktreeBranch == "") != result.Removed {
				t.Fatalf("stored worker=%+v, err=%v", w, err)
			}
		})
	}
}

func TestWorkspacePathsOverlap(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	if _, err := createGitWorktree(context.Background(), worktreeCreateReq{RepoDir: nonGit, WorktreePath: wtBad, WorkerName: "w-bad", Hash8: "12345678"}); err == nil || !strings.Contains(err.Error(), "Git repository") {
		t.Fatalf("expected explicit Git repository error, got %v", err)
	}

	// Create named-branch worktree in real Git repo.
	wtDir := filepath.Join(t.TempDir(), "wt-worker-1")
	created, err := createGitWorktree(context.Background(), worktreeCreateReq{
		RepoDir:      repo,
		WorktreePath: wtDir,
		WorkerName:   "w-1",
		Hash8:        "abcdef12",
	})
	if err != nil {
		t.Fatal(err)
	}
	if canonicalWorkspacePath(created.RepoRoot) != canonicalWorkspacePath(repo) {
		t.Fatalf("repoRoot = %q, want %q", created.RepoRoot, repo)
	}
	if created.Branch != "collie/w-1-abcdef12" {
		t.Fatalf("branch = %q, want collie/w-1-abcdef12", created.Branch)
	}
	if created.BaseSHA == "" || created.BaseRef == "" {
		t.Fatalf("expected BaseRef and BaseSHA recorded, got %+v", created)
	}
	// Verify worktree is actually checked out on the named branch (not detached).
	branchOut, err := exec.Command("git", "-C", wtDir, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(branchOut)) != created.Branch {
		t.Fatalf("worktree HEAD branch = %q (err=%v), want %q", strings.TrimSpace(string(branchOut)), err, created.Branch)
	}
	if _, err := os.Stat(filepath.Join(wtDir, "README.md")); err != nil {
		t.Fatalf("expected README.md in worktree: %v", err)
	}
	// Worktree directory must NOT overlap the parent repo lease.
	if workspacePathsOverlap(repo, wtDir) {
		t.Fatalf("worktree %q should not overlap parent repo %q", wtDir, repo)
	}

	// Dirty worktree (uncommitted file) must be RETAINED when Force=false.
	dirtyFile := filepath.Join(wtDir, "uncommitted.txt")
	if err := os.WriteFile(dirtyFile, []byte("draft"), 0o644); err != nil {
		t.Fatal(err)
	}
	resDirty, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot:     created.RepoRoot,
		WorktreePath: wtDir,
		Branch:       created.Branch,
		BaseSHA:      created.BaseSHA,
		Force:        false,
	})
	if err != nil {
		t.Fatalf("removeGitWorktree dirty: %v", err)
	}
	if !resDirty.Retained || resDirty.Removed || !strings.Contains(resDirty.Hint, created.Branch) {
		t.Fatalf("expected dirty worktree to be retained with branch hint, got %+v", resDirty)
	}
	if _, err := os.Stat(dirtyFile); err != nil {
		t.Fatalf("expected dirty worktree file preserved, got %v", err)
	}

	// Commit the file: unmerged commit ahead of BaseSHA must ALSO be RETAINED when Force=false.
	runGitAt := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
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
	runGitAt(wtDir, "add", "uncommitted.txt")
	runGitAt(wtDir, "commit", "-m", "worker draft")
	resUnmerged, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot:     created.RepoRoot,
		WorktreePath: wtDir,
		Branch:       created.Branch,
		BaseSHA:      created.BaseSHA,
		Force:        false,
	})
	if err != nil {
		t.Fatalf("removeGitWorktree unmerged: %v", err)
	}
	if !resUnmerged.Retained || resUnmerged.Removed || !strings.Contains(resUnmerged.Reason, "unmerged") {
		t.Fatalf("expected unmerged commit worktree to be retained, got %+v", resUnmerged)
	}
	_, sp := newTestServerEnv(t)
	w := &Worker{Name: "w-1", Ended: true, WorktreeRetained: true, WorktreeNote: resUnmerged.Hint,
		WorktreePath: wtDir, WorktreeRepo: created.RepoRoot, WorktreeBranch: created.Branch, WorktreeBaseSHA: created.BaseSHA}
	sp.st.Workers[w.Name] = w
	before := len(sp.st.Entries)
	sp.sweepEndedWorktrees()
	if !w.WorktreeRetained || w.WorktreeNote != resUnmerged.Hint || len(sp.st.Entries) != before || sp.dirtyWorkers[w.Name] {
		t.Fatalf("unmerged worktree should be retained silently: %+v", w)
	}

	// Make a read-only file inside worktree and remove with Force=true (--discard-worktree).
	roFile := filepath.Join(wtDir, "readonly.txt")
	if err := os.WriteFile(roFile, []byte("ro"), 0o444); err != nil {
		t.Fatal(err)
	}
	resForced, err := removeGitWorktree(context.Background(), worktreeRemoveReq{
		RepoRoot:     created.RepoRoot,
		WorktreePath: wtDir,
		Branch:       created.Branch,
		BaseSHA:      created.BaseSHA,
		Force:        true,
	})
	if err != nil {
		t.Fatalf("removeGitWorktree forced failed: %v", err)
	}
	if !resForced.Removed || resForced.Retained {
		t.Fatalf("expected forced removal to succeed, got %+v", resForced)
	}
	if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
		t.Fatalf("expected worktree dir %q removed, stat err = %v", wtDir, err)
	}
}

func TestSuperSpawnLeaseEnforcementAndAllowSharedCwd(t *testing.T) {
	t.Parallel()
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

	// Read-only reviewer worker coexists with active write worker WITHOUT --allow-shared-cwd.
	f.hub.sup.mu.Lock()
	f.hub.sup.st.Settings.Roles = []RoleProfile{{
		Name:    "reviewer",
		Kind:    "codex",
		Sandbox: "read-only",
	}}
	f.hub.sup.mu.Unlock()
	roResp := f.post(t, "spawn", map[string]any{
		"machine": "win", "role": "reviewer", "cwd": `C:\repo\pkg`, "name": "w-reviewer", "task": "review task",
	}, 202)
	if roResp["worker"] != "w-reviewer" {
		t.Fatalf("expected read-only w-reviewer to coexist with write worker, got %#v", roResp)
	}
}

func TestNodeWorktreeHTTPEndpoints(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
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
	runGit(repo, "init")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "main.go")
	runGit(repo, "commit", "-m", "init")

	srv := &Server{fleet: newFleet("node-test", t.TempDir()), home: t.TempDir(), node: true}
	routes := srv.NodeRoutes()

	call := func(path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		return rec
	}

	// Create worktree via POST /node/worktree/create.
	rec := call("/node/worktree/create", worktreeCreateReq{
		RepoDir:    repo,
		WorkerName: "win-w1",
		Hash8:      "99887766",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /node/worktree/create = %d: %s", rec.Code, rec.Body.String())
	}
	var created worktreeCreateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create resp: %v", err)
	}
	if created.Branch != "collie/win-w1-99887766" || created.WorktreePath == "" || created.BaseSHA == "" {
		t.Fatalf("unexpected create resp: %+v", created)
	}

	// Write an uncommitted file; non-force remove must retain it.
	if err := os.WriteFile(filepath.Join(created.WorktreePath, "draft.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}
	recRetain := call("/node/worktree/remove", worktreeRemoveReq{
		RepoRoot:     created.RepoRoot,
		WorktreePath: created.WorktreePath,
		Branch:       created.Branch,
		BaseSHA:      created.BaseSHA,
		Force:        false,
	})
	if recRetain.Code != http.StatusOK {
		t.Fatalf("POST /node/worktree/remove (non-force) = %d: %s", recRetain.Code, recRetain.Body.String())
	}
	var retained worktreeRemoveResp
	if err := json.Unmarshal(recRetain.Body.Bytes(), &retained); err != nil {
		t.Fatalf("decode retain resp: %v", err)
	}
	if !retained.Retained || retained.Removed {
		t.Fatalf("expected retained worktree, got %+v", retained)
	}

	// Force remove (--discard-worktree) must remove directory and branch.
	recForce := call("/node/worktree/remove", worktreeRemoveReq{
		RepoRoot:     created.RepoRoot,
		WorktreePath: created.WorktreePath,
		Branch:       created.Branch,
		BaseSHA:      created.BaseSHA,
		Force:        true,
	})
	if recForce.Code != http.StatusOK {
		t.Fatalf("POST /node/worktree/remove (force) = %d: %s", recForce.Code, recForce.Body.String())
	}
	var removed worktreeRemoveResp
	if err := json.Unmarshal(recForce.Body.Bytes(), &removed); err != nil {
		t.Fatalf("decode remove resp: %v", err)
	}
	if !removed.Removed || removed.Retained {
		t.Fatalf("expected removed worktree, got %+v", removed)
	}
	if _, err := os.Stat(created.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree path %q deleted, stat err=%v", created.WorktreePath, err)
	}
}

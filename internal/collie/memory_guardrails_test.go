package collie

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryHistory(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git unavailable")
	}
	sp := &Super{dir: filepath.Join(t.TempDir(), "space 记忆")}
	ctx := context.Background()
	dir := filepath.Join(sp.routerDir(), memoryHistoryDirName)
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "other"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "other-index"))
	read := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(git, append([]string{"--git-dir=" + dir, "--work-tree=" + sp.memDir()}, args...)...)
		cmd.Env = memoryGitEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	const body = "原始\r\ncontent\n"
	putPublicMemory(t, sp, "memory/instructions.md", body)
	putPublicMemory(t, sp, "memory/tasks/.sync-test", "temporary")
	if !sp.snapshotMemoryHistory(ctx, "handover: pre") || sp.snapshotMemoryHistory(ctx, "unchanged") {
		t.Fatal("initial snapshot or empty diff")
	}
	if _, err := os.Lstat(filepath.Join(sp.memDir(), ".git")); !os.IsNotExist(err) {
		t.Fatal(".git inside memory")
	}
	if got := read("show", "HEAD:instructions.md"); got != body {
		t.Fatalf("snapshot bytes %q", got)
	}
	if got := strings.TrimSpace(read("ls-tree", "-r", "--name-only", "HEAD")); got != "instructions.md" {
		t.Fatalf("unexpected files %q", got)
	}
	if got := strings.TrimSpace(read("config", "--get", "gc.autoDetach")); got != "false" {
		t.Fatalf("gc.autoDetach=%s", got)
	}
	old := time.Now().Add(-3 * time.Minute)
	for _, name := range []string{"index.lock", "HEAD.lock"} {
		lock := filepath.Join(dir, name)
		if err := os.WriteFile(lock, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(lock, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(sp.instructionsPath()); err != nil {
		t.Fatal(err)
	}
	putPublicMemory(t, sp, "memory/notes/test.md", "next")
	done := make(chan bool, 2)
	for range 2 {
		go func() { done <- sp.snapshotMemoryHistory(ctx, "handover: post") }()
	}
	if (<-done) == (<-done) || strings.TrimSpace(read("rev-list", "--count", "HEAD")) != "2" {
		t.Fatal("snapshot writers did not serialize")
	}
	if got := strings.TrimSpace(read("ls-tree", "-r", "--name-only", "HEAD")); got != "notes/test.md" {
		t.Fatalf("deletion not staged %q", got)
	}
	files, err := scanTree(sp.routerDir(), routerSyncFilter(nil), routerPrivateRel)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.Contains(f.Path, memoryHistoryDirName) {
			t.Fatalf("history leaked: %s", f.Path)
		}
	}
	if routerSyncFilter(nil)(memoryHistoryDirName + "/config") {
		t.Fatal("node accepted private history")
	}
}

func TestMemoryHistoryMissingGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	sp := &Super{dir: t.TempDir()}
	putPublicMemory(t, sp, "memory/instructions.md", "unchanged")
	if sp.snapshotMemoryHistory(context.Background(), "dream: pre") {
		t.Fatal("unexpected snapshot")
	}
	if _, err := os.Stat(filepath.Join(sp.routerDir(), memoryHistoryDirName)); !os.IsNotExist(err) {
		t.Fatal("history created without git")
	}
}

func TestMemoryVolumeHints(t *testing.T) {
	sp := &Super{dir: t.TempDir()}
	putPublicMemory(t, sp, "memory/tasks/a.md", strings.Repeat("a", taskFileBudget))
	putPublicMemory(t, sp, "memory/tasks/done/b.md", strings.Repeat("b", taskFileBudget+1))
	putPublicMemory(t, sp, "memory/notes/n.md", strings.Repeat("n", noteFileBudget))
	putPublicMemory(t, sp, "memory/instructions.md", strings.Repeat("i", inlineFileLimit))
	if hint := sp.memoryVolumeHints(); hint != "" {
		t.Fatalf("at limit: %s", hint)
	}
	putPublicMemory(t, sp, "memory/tasks/a.md", strings.Repeat("a", taskFileBudget+1))
	putPublicMemory(t, sp, "memory/notes/n.md", strings.Repeat("n", noteFileBudget+1))
	putPublicMemory(t, sp, "memory/instructions.md", strings.Repeat("i", inlineFileLimit+1))
	hint := sp.memoryVolumeHints()
	for _, want := range []string{"instructions.md: 8193", "/12288 bytes", "tasks/a.md", "4097/4096", "notes/n.md", "16385/16384"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("missing %q in %q", want, hint)
		}
	}
	if strings.Contains(hint, "done/") {
		t.Fatal(hint)
	}
}

func checkInstructions(t *testing.T, sp *Super, want string) {
	t.Helper()
	b, err := os.ReadFile(sp.instructionsPath())
	if err != nil || string(b) != want {
		t.Fatalf("instructions %q, err %v, want %q", b, err, want)
	}
}

func TestInstructionsGuardNativeTurn(t *testing.T) {
	hook := &Trigger{Source: "webhook:github"}
	if !pureWebhookBatch([]*Trigger{hook, {Source: "webhook:custom"}}) || pureWebhookBatch(nil) {
		t.Fatal("webhook classification")
	}
	for _, src := range []string{"chat", "worker", "system", "timer", "other", "webhook"} {
		if pureWebhookBatch([]*Trigger{hook, {Source: src}}) {
			t.Fatalf("mixed batch %s", src)
		}
	}
	d := newStubRouterDriver("guard")
	_, sp := newRouterEngineTestSuper(t, t.TempDir(), func() EngineDriver { return d })
	sp.st.Settings.RouterKind = "codex"
	ctx := context.Background()
	const orig = "abc\r\n"
	putPublicMemory(t, sp, "memory/instructions.md", orig)
	if _, err := sp.openRouterEngine(ctx, &Machine{Local: true, Online: true}, "codex", sp.routerDir(), "", ""); err != nil {
		t.Fatal(err)
	}
	if err := sp.sendRouterEngine(ctx, "hook", []*Trigger{hook}, false); err != nil {
		t.Fatal(err)
	}
	putPublicMemory(t, sp, "memory/instructions.md", "xyz\r\n")
	sp.mu.Lock()
	sp.routerAskedAt = time.Now()
	sp.routerEngine.ActiveTurnID = ""
	sp.routerEngine.Status = "done"
	pane := sp.routerEngine.liveView().Pane
	sp.mu.Unlock()
	sp.routerSettled(ctx, pane)
	checkInstructions(t, sp, orig)
	if sp.instructions.pending != nil || len(sp.st.Entries) == 0 {
		t.Fatal("guard was not settled")
	}
	e := sp.st.Entries[len(sp.st.Entries)-1]
	if e.Thread != mainThread || e.Tone != "error" || !strings.Contains(e.Text, "instructions.md") {
		t.Fatalf("missing alert: %+v", e)
	}
}

func TestInstructionsGuardMutations(t *testing.T) {
	for _, kind := range []string{"delete", "create", "symlink", "retry", "trusted-save", "human"} {
		t.Run(kind, func(t *testing.T) {
			srv, sp := newTestServerEnv(t)
			const orig = "safe\r\n"
			if kind != "create" {
				putPublicMemory(t, sp, "memory/instructions.md", orig)
			}
			if err := sp.armInstructionsGuard(""); err != nil {
				t.Fatal(err)
			}
			gen := sp.instructions.gen.Load()
			path := sp.instructionsPath()
			if kind == "delete" || kind == "symlink" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else {
				putPublicMemory(t, sp, "memory/instructions.md", "unsafe")
			}
			switch kind {
			case "symlink":
				dst := filepath.Join(t.TempDir(), "target")
				if err := os.WriteFile(dst, []byte("target"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(dst, path); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
				if err := sp.finishInstructionsGuard(); err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(dst); err != nil || string(b) != "target" {
					t.Fatal("followed symlink")
				}
				fi, err := os.Lstat(path)
				if err != nil || !fi.Mode().IsRegular() {
					t.Fatal("link not replaced")
				}
			case "trusted-save":
				w := httptest.NewRecorder()
				srv.superSaveMemory(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"path":"instructions.md","text":"human"}`)))
				if w.Code != 200 {
					t.Fatal(w.Body.String())
				}
				if err := sp.armInstructionsGuard(""); err != nil {
					t.Fatal(err)
				}
				putPublicMemory(t, sp, "memory/instructions.md", "next")
				sp.verifyInstructionsGuard(gen, true)
				checkInstructions(t, sp, "next")
				sp.finishInstructionsGuard()
				checkInstructions(t, sp, "human\n")
				return
			case "retry":
				if err := sp.verifyInstructionsGuard(gen, false); err != nil {
					t.Fatal(err)
				}
				checkInstructions(t, sp, orig)
				putPublicMemory(t, sp, "memory/instructions.md", "again")
			case "human":
				sp.deliver(context.Background(), routerName, "p", []*Trigger{{Source: "chat", Text: "hello", At: time.Now()}})
				checkInstructions(t, sp, orig)
				return
			}
			if err := sp.finishInstructionsGuard(); err != nil {
				t.Fatal(err)
			}
			if kind == "create" {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatal("created file survived")
				}
			} else {
				checkInstructions(t, sp, orig)
			}
		})
	}
}

func TestInstructionsGuardHubCrash(t *testing.T) {
	dir := t.TempDir()
	t.Run("before", func(t *testing.T) {
		sp := openTestSuper(t, &Server{home: dir}, dir)
		putPublicMemory(t, sp, "memory/instructions.md", "before")
		if err := sp.armInstructionsGuard(""); err != nil {
			t.Fatal(err)
		}
		putPublicMemory(t, sp, "memory/instructions.md", "bad")
	})
	sp := openTestSuper(t, &Server{home: dir}, dir)
	checkInstructions(t, sp, "before")
	var n int
	if err := sp.db.QueryRow("SELECT count(*) FROM kv WHERE k='instructions_guard'").Scan(&n); err != nil || n != 0 {
		t.Fatal("stale guard", err)
	}
}

func TestInstructionsGuardNodeSync(t *testing.T) {
	f := newRuntimeFixture(t)
	dir := t.TempDir()
	t.Setenv("COLLIE_HOME", dir)
	state := filepath.Join(dir, "sync", "router.json")
	remote := &Super{dir: dir}
	const orig = "safe\r\n"
	putPublicMemory(t, f.sp, "memory/instructions.md", orig)
	if err := f.sp.armInstructionsGuard("win"); err != nil {
		t.Fatal(err)
	}
	putPublicMemory(t, remote, "memory/instructions.md", "edited")
	if err := saveHashes(state, hashes{"memory/instructions.md": hashToken("newer base")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.checkNodeInstructions(f.sp.instructions.pending); err == nil {
		t.Fatal("replaced divergent node base")
	}
	checkInstructions(t, remote, "edited")
	if err := saveHashes(state, hashes{"memory/instructions.md": hashToken(orig)}); err != nil {
		t.Fatal(err)
	}
	if err := f.sp.finishInstructionsGuard(); err != nil {
		t.Fatal(err)
	}
	checkInstructions(t, remote, orig)
}

func TestInstructionsGuardMaintenance(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 4, 1, 0, 0, time.UTC)
	prepare := func(sp *Super) {
		putPublicMemory(t, sp, "memory/instructions.md", "safe")
		putPublicMemory(t, sp, "memory/tasks/large.md", strings.Repeat("a", taskFileBudget+1))
		if err := sp.armInstructionsGuard(""); err != nil {
			t.Fatal(err)
		}
		putPublicMemory(t, sp, "memory/instructions.md", "unsafe")
	}
	t.Run("handover", func(t *testing.T) {
		f, sends := setupHandoverTestEnv(t, ctxUsage{Used: 90000, Window: 100000}, now)
		prepare(f.sp)
		f.sp.checkHandover(ctx, map[string]liveAgent{routerName: {Kind: "codex", Pane: "p@win", Session: "sess-1", Status: "idle"}}, false)
		if *sends != 1 {
			t.Fatalf("handover sends %d", *sends)
		}
		checkInstructions(t, f.sp, "safe")
	})
	t.Run("dream", func(t *testing.T) {
		h := newDreamE2EHarness(t, now)
		prepare(h.sp)
		if err := h.sp.StartDream(ctx, "manual"); err != nil {
			t.Fatal(err)
		}
		drv, _ := h.waitDreamStarted(1)
		checkInstructions(t, h.sp, "safe")
		drv.mu.Lock()
		prompt := strings.Join(drv.sentTexts, "")
		drv.mu.Unlock()
		if !strings.Contains(prompt, "tasks/large.md") {
			t.Fatal("missing runtime hint")
		}
		putPublicMemory(t, h.sp, "memory/instructions.md", "trusted Dream")
		drv.clearActiveTurn()
		h.emitEvent(drv, TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: drv.ref, TurnID: "turn-1"}, Sequence: 1}, Status: "completed"})
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.advance(7 * time.Second) // Dream requires more than six seconds idle.
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()
		checkInstructions(t, h.sp, "trusted Dream")
	})
}

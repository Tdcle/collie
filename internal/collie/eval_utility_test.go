package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func readUtility(t *testing.T, sp *Super, since, now int64) memoryUtility {
	t.Helper()
	tx := ledgerOK[*sql.Tx](t)(sp.readDB().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true}))
	defer tx.Rollback()
	var u memoryUtility
	if err := u.read(context.Background(), tx, since, now); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestMemoryUtilityEmpty(t *testing.T) {
	t.Parallel()
	s, _ := newTestServerEnv(t)
	u := getEval(t, s, "").Utility
	if u.Explore == nil || u.Zombie30.N+u.Dream.Runs+u.Rewrite7+u.Handover.N != 0 {
		t.Fatal(u)
	}
}

func TestMemoryUtilityWorkerBeforeTruncationAndArchive(t *testing.T) {
	t.Parallel()
	sp, w, _ := watchFixture(t)
	w.Cwd = "C:/repo"
	seq := uint64(0)
	tool := func(id, kind, phase, item string) {
		seq++
		v := ToolActivity{emptyEvent(w, seq).EventHeader, id, kind, phase, json.RawMessage(item)}
		watchEvent(t, sp, w, v)
		watchEvent(t, sp, w, v)
	}
	tool("a", "read", "started", `{"rawInput":{"file_path":"lib/a.go"}}`)
	tool("a", "tool", "completed", `{}`)
	tool("s", "commandExecution", "completed", `{"commandActions":[{"type":"search"}]}`)
	tool("l", "commandExecution", "completed", `{"command":"ls"}`)
	tool("w", "fileChange", "completed", `{"changes":[{"path":"C:/Repo/lib/W.go"}],"aggregatedOutput":"`+strings.Repeat("x", 40000)+`"}`)
	tool("b", "read", "completed", `{"path":"b.md"}`)
	end := emptyEvent(w, seq+1)
	end.FinalText = "done"
	watchEvent(t, sp, w, end)
	watchEvent(t, sp, w, end)
	var raw []byte
	if err := sp.db.QueryRow("SELECT event FROM engine_events WHERE seq=5").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) > maxToolActivityEventBytes || strings.Contains(string(raw), "W.go") {
		t.Fatalf("untruncated event %d", len(raw))
	}
	compact, _, ok, err := compactEngineEventRaw(raw)
	if !ok || err != nil {
		t.Fatal(err)
	}
	ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE engine_events SET event=? WHERE seq=5", compact))
	if err = sp.db.QueryRow("SELECT data FROM memory_obs WHERE k='worker/a'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"Paths"`) {
		t.Fatalf("workerObservation must not store Paths anymore: %s", raw)
	}
	var a workerObservation
	if err = json.Unmarshal(raw, &a); err != nil || a.Steps != 3 || !a.Wrote {
		t.Fatal(a, err)
	}
	u := readUtility(t, sp, 0, time.Now().UnixMilli())
	if len(u.Explore) != 1 || u.Explore[0].N != 1 || u.Explore[0].P50 != 3 || u.Explore[0].P90 != 3 {
		t.Fatal(u)
	}
}

func TestMemoryUtilityExploreTasksFallback(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	at := time.Now().UnixMilli()
	c := ledgerContract()
	c.TaskID, c.ProjectID = "t-exp", "proj-fallback"
	ledgerOK[TaskReceipt](t)(sp.ledger.Dispatch("d-exp", c))
	ledgerOK[TaskReceipt](t)(sp.ledger.StartAttempt("s-exp", AttemptSpec{TaskID: "t-exp", AttemptID: "a-exp"}))
	if err := putObservation(sp.db, "explore", "a-exp", "", at, 4); err != nil {
		t.Fatal(err)
	}
	u := readUtility(t, sp, at, at)
	if len(u.Explore) != 1 || u.Explore[0].Project != "proj-fallback" || u.Explore[0].P50 != 4 || u.Explore[0].P90 != 4 || u.Explore[0].N != 1 {
		t.Fatalf("explore fallback = %+v", u.Explore)
	}
}

func TestMemoryUtilityShellMetadata(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]string{
		`bash -lc 'head -n 10 memory/notes/a.md'`:                           "memory/notes/a.md",
		`Get-Content -Encoding utf8 -LiteralPath "memory/notes/my note.md"`: "memory/notes/my note.md",
		`Set-Content -Path lib/a.go -Value "private body"`:                  "lib/a.go",
		`sed -n '1,3p' lib/x.go`:                                            "lib/x.go",
	} {
		var tool memoryTool
		tool.command(cmd)
		if len(tool.Paths) != 1 || tool.Paths[0] != want {
			t.Errorf("%q: %+v", cmd, tool)
		}
	}
}

func TestMemoryUtilityExploreNoWriteAndRanks(t *testing.T) {
	t.Parallel()
	sp, w, _ := watchFixture(t)
	watchEvent(t, sp, w, ToolActivity{emptyEvent(w, 1).EventHeader, "r", "search", "completed", json.RawMessage(`{}`)})
	end := emptyEvent(w, 2)
	end.FinalText = "done"
	watchEvent(t, sp, w, end)
	var at int64
	if err := sp.db.QueryRow("SELECT at FROM memory_obs WHERE kind='explore'").Scan(&at); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 10; i++ {
		if err := putObservation(sp.db, "explore", fmt.Sprint(i), "project", at, i); err != nil {
			t.Fatal(err)
		}
	}
	u := readUtility(t, sp, at, at)
	if len(u.Explore) != 1 || u.Explore[0].P50 != 5 || u.Explore[0].P90 != 9 || u.Explore[0].N != 10 {
		t.Fatal(u)
	}
}

func TestMemoryUtilityMissingWorkerHistory(t *testing.T) {
	t.Parallel()
	sp, w, _ := watchFixture(t)
	watchEvent(t, sp, w, ToolActivity{emptyEvent(w, 1).EventHeader, "r", "read", "completed", json.RawMessage(`{"path":"a.go"}`)})
	// Simulate an upgrade part way through the first turn.
	ledgerOK[sql.Result](t)(sp.db.Exec("DELETE FROM memory_obs WHERE kind='worker'"))
	end := emptyEvent(w, 2)
	end.FinalText = "done"
	watchEvent(t, sp, w, end)
	if got := readUtility(t, sp, 0, time.Now().UnixMilli()).Explore; len(got) > 0 {
		t.Fatal(got)
	}
}

func TestMemoryUtilityNativeRouter(t *testing.T) {
	t.Parallel()
	d := newStubRouterDriver("watch")
	_, sp := newRouterEngineTestSuper(t, t.TempDir(), func() EngineDriver { return d })
	sp.st.Settings.RouterKind = "codex"
	ctx := context.Background()
	if _, err := sp.openRouterEngine(ctx, &Machine{Local: true, Online: true}, "codex", sp.routerDir(), "", ""); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	sp.routerEngine.watch = handoverWatch{ID: "h", Session: "watch", At: time.Now().UnixMilli()}
	sp.mu.Unlock()
	if err := sp.sendRouterEngine(ctx, "hello", []*Trigger{{Source: "chat"}}, false); err != nil {
		t.Fatal(err)
	}
	putPublicMemory(t, sp, "memory/instructions.md", "human turn")
	if err := sp.finishInstructionsGuard(); err != nil {
		t.Fatal(err)
	}
	h := EventHeader{TurnRef: TurnRef{SessionRef: d.ref, TurnID: "turn-1"}, Sequence: 1}
	d.emit(&ToolActivity{h, "read", "commandExecution", "completed", json.RawMessage(`{"command":"cat memory/notes/a.md","exitCode":0}`)})
	h.Sequence++
	d.emit(&TurnCompleted{EventHeader: h, Status: "failed"})
	h.Sequence++
	h.TurnID = "turn-2"
	d.emit(&TurnCompleted{EventHeader: h, Status: "completed"})
	d.clearActiveTurn()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		sp.pollRouterEngine(ctx)
		u := readUtility(t, sp, 0, time.Now().UnixMilli())
		if u.Handover.N == 1 {
			var n int
			if err := sp.readDB().QueryRow("SELECT count(*) FROM memory_obs WHERE k='read/notes/a.md'").Scan(&n); err != nil || n != 1 || u.Handover.Bad != 1 || u.Rewrite7 != 0 {
				t.Fatal(n, u, err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("router did not consume observations")
}

func TestMemoryUtilityNoteCoverage(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	ctx := context.Background()
	now := time.Now()
	names := map[string]int64{}
	for _, name := range []string{"index.md", "a.md", "b.md", "c.md", "d.md", "e.md", "f.md", "g.md", "new.md", "read.txt"} {
		putPublicMemory(t, sp, "memory/notes/"+name, "body")
		if name != "new.md" {
			names["notes/"+name] = now.Add(-noteWindow).UnixMilli()
		}
	}
	sp.observe("notes", "current", now.Add(-inventoryInterval).UnixMilli(), names)
	if err := sp.inventoryNotes(ctx, now); err != nil {
		t.Fatal(err)
	}
	re := routerEngineState{Cwd: sp.routerDir()}
	emit := func(kind, phase, raw string) {
		reads := re.noteReads(&ToolActivity{ItemID: "a", Type: kind, Phase: phase, Item: json.RawMessage(raw)})
		sp.recordRouterObservations(reads, false, handoverWatch{})
	}
	emit("read", "started", `{"rawInput":{"path":"memory/notes/a.md"}}`)
	emit("tool", "completed", `{}`)
	emit("commandExecution", "completed", `{"command":"cat memory/notes/b.md","exitCode":1}`)
	emit("read", "failed", `{"path":"memory/notes/c.md"}`)
	emit("commandExecution", "completed", `{"command":"echo memory/notes/d.md"}`)
	emit("read", "completed", `{"path":"memory/notes/index.md"}`)
	emit("commandExecution", "completed", `{"commandActions":[{"type":"read","path":"memory/notes/g.md"}]}`)
	at := time.Now().UnixMilli()
	u := readUtility(t, sp, at-1000, at)
	if u.Zombie30.N != 7 || u.Zombie30.Bad != 5 || len(u.Zombie30.Items) != 5 || u.Zombie30.Items[0] != "notes/b.md" {
		t.Fatal(u)
	}
	if got := readUtility(t, sp, 0, at+inventoryGap.Milliseconds()+1).Zombie30.N; got != 0 {
		t.Fatal(got)
	}
	sp.recordRouterObservations(nil, true, handoverWatch{})
	if got := readUtility(t, sp, 0, time.Now().UnixMilli()).Zombie30.N; got != 0 {
		t.Fatal(got)
	}
}

func TestMemoryUtilityHandover(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	now := time.Now().UnixMilli()
	for i, tc := range []struct {
		status            string
		human, retry, bad bool
	}{
		{"completed", false, false, false}, {"interrupted", true, false, false}, {"failed", false, false, true}, {"interrupted", false, false, true}, {"completed", false, true, true},
	} {
		h := handoverWatch{ID: fmt.Sprint(i), Session: "new", At: now + int64(i)}
		h.complete("t1", tc.status, tc.human, false)
		sp.saveWatch(h)
		if got := readUtility(t, sp, h.At, h.At).Handover.N; got != 0 {
			t.Fatal("partial counted", got)
		}
		h = sp.resumeWatch("new")
		if h.complete("t1", "failed", false, false) {
			t.Fatal("duplicate")
		}
		if tc.retry {
			h.complete("retry", "completed", false, true)
		}
		h.complete("t2", "completed", false, false)
		if h.complete("t3", "failed", false, false) {
			t.Fatal("third turn")
		}
		sp.saveWatch(h)
		sp.saveWatch(h)
		if got := readUtility(t, sp, h.At, h.At).Handover; got.N != 1 || (got.Bad == 1) != tc.bad {
			t.Fatal(tc, got)
		}
	}
}

func TestMemoryUtilityRewrite(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	putPublicMemory(t, sp, "memory/instructions.md", "original")
	sp.watchInstructions()
	putPublicMemory(t, sp, "memory/instructions.md", "passive")
	if err := sp.finishInstructionsGuard(); err != nil {
		t.Fatal(err)
	}
	checkInstructions(t, sp, "passive")
	sp.watchInstructions()
	if err := sp.saveInstructions(sp.instructionsPath(), []byte("human")); err != nil {
		t.Fatal(err)
	}
	if err := sp.finishInstructionsGuard(); err != nil {
		t.Fatal(err)
	}
	if err := sp.armInstructionsGuard(""); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		putPublicMemory(t, sp, "memory/instructions.md", "unexpected")
		if err := sp.verifyInstructionsGuard(sp.instructions.gen.Load(), i == 1); err != nil {
			t.Fatal(err)
		}
		checkInstructions(t, sp, "human")
	}
	now := time.Now()
	sp.observe("rewrite", "old", now.Add(-8*24*time.Hour).UnixMilli(), true)
	sp.observe("rewrite", "recent", now.Add(-6*24*time.Hour).UnixMilli(), true)
	if n := readUtility(t, sp, now.UnixMilli(), now.UnixMilli()).Rewrite7; n != 3 {
		t.Fatal(n)
	}
}

func TestMemoryUtilityDreamGuard(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	sp.st.Settings.RouterKind = ""
	ctx := context.Background()
	putPublicMemory(t, sp, "memory/notes/topic.md", "a long note with original instructions")
	putPublicMemory(t, sp, "memory/notes/second.md", "another note with independent contents")
	sp.snapshotMemoryHistory(ctx, "dream: pre")
	d := &dreamRun{at: time.Now().Add(-time.Minute), reason: "nightly", memBefore: snapshotDreamMemory(sp.memDir())}
	putPublicMemory(t, sp, "memory/notes/topic.md", "x")
	putPublicMemory(t, sp, "memory/notes/second.md", "y")
	sp.finishDream(ctx, d)
	// Both files restored in one run. Compare like units with abnormal/runs.
	var files int
	if err := sp.readDB().QueryRow("SELECT data->>'Restored' FROM memory_obs WHERE kind='dream'").Scan(&files); err != nil || files != 2 {
		t.Fatal(files, err)
	}
	sp.finishDream(ctx, &dreamRun{at: time.Now(), reason: "manual"})
	if got := readUtility(t, sp, 0, time.Now().UnixMilli()).Dream; got.Runs != 1 || got.Abnormal != 1 || got.Restored != 1 {
		t.Fatal(got)
	}
}

func TestMemoryUtilityConcurrentReplay(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	var wg sync.WaitGroup
	at := time.Now().UnixMilli()
	for i := range 8 {
		wg.Go(func() {
			sp.observe("rewrite", "one", at+int64(i), true)
			tx, err := sp.readDB().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
			if err != nil {
				t.Error(err)
				return
			}
			defer tx.Rollback()
			var u memoryUtility
			if err = u.read(context.Background(), tx, 0, at+10); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := readUtility(t, sp, 0, at+10).Rewrite7; n != 1 {
		t.Fatal(n)
	}
}

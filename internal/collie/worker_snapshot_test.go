package collie

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func snapshotWorker(sp *Super, machine string) *Worker {
	w := &Worker{Name: "wk", Kind: "claude", Cwd: `C:\Dev\Repo`, Machine: machine,
		PaneID: join("w1:p1", machine), WorkspaceID: join("w1", machine),
		Status: "working", Session: "session-a", CreatedAt: time.Now().Add(-time.Hour), Thread: mainThread}
	sp.st.Workers[w.Name] = w
	return w
}

func TestWorkerMissesCountOnlySuccessfulMachinePolls(t *testing.T) {
	ctx := context.Background()
	srv, sp, _ := newMockHerdrEnv(t, []mockHerdrPane{
		{name: routerName, paneID: "w0:p1", kind: "agy", status: "working"},
		{name: "wk", paneID: "w1:p1", kind: "claude", status: "working"}, // same name on wrong machine
	})
	win, _, node := newMockHerdrEnv(t, nil)
	srv.herdr.attach(&Machine{ID: "win", Online: true, conn: win.herdr.local.conn})
	w := snapshotWorker(sp, "win")
	msg := sp.Ingest("chat", mainThread, "human", "continue", "", w.Name, "")
	check := func(misses int) {
		t.Helper()
		sp.tick(ctx)
		if w.Ended || w.missedSnapshots != misses || msg.Status != "queued" || msg.Targets[0] != w.Name {
			t.Fatalf("want %d misses and original target, worker=%+v trigger=%+v", misses, w, msg)
		}
	}
	check(1)
	for _, invalid := range []any{map[string]any{}, map[string]any{"agents": nil}, map[string]any{"agents": "invalid"}} {
		node.agentListOverride = invalid
		check(1) // the Hub answered but the worker's machine did not supply a snapshot
	}
	node.agentListOverride = nil
	check(2)
	node.panes = []mockHerdrPane{{name: w.Name, kind: w.Kind, paneID: "w1:p1", wsID: "w1", status: "working"}}
	check(0)
	node.panes = nil
	check(1)
	check(2)
	sp.tick(ctx)
	if !w.Ended || w.Status != "gone" || msg.Targets[0] != routerName {
		t.Fatalf("third successful miss: worker=%+v targets=%v", w, msg.Targets)
	}
	sp.st.Settings.Paused = true
	sp.tick(ctx)
	exits := 0
	for _, tr := range sp.st.Triggers {
		if strings.HasPrefix(tr.Text, "worker wk exited") {
			exits++
		}
	}
	if exits != 1 {
		t.Fatalf("exit notifications = %d, want one", exits)
	}
}

func TestWorkerUnnamedPaneOwnership(t *testing.T) {
	ctx := context.Background()
	pane := mockHerdrPane{paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "c:/dev/repo", session: "session-a"}
	for _, tc := range []struct {
		name   string
		change func(*mockHerdrPane)
		missed int
		alive  bool
	}{
		{"same session after two misses", func(*mockHerdrPane) {}, 2, true},
		{"session omitted during continuous observation", func(p *mockHerdrPane) { p.session = "" }, 0, true},
		{"session omitted after disappearance", func(p *mockHerdrPane) { p.session = "" }, 1, false},
		{"different explicit name", func(p *mockHerdrPane) { p.name = "other" }, 0, false},
		{"different session", func(p *mockHerdrPane) { p.session = "other" }, 0, false},
		{"different agent", func(p *mockHerdrPane) { p.kind = "agy" }, 0, false},
		{"different workspace", func(p *mockHerdrPane) { p.wsID = "w2" }, 0, false},
		{"different cwd", func(p *mockHerdrPane) { p.cwd = "C:/other" }, 0, false},
		{"insufficient identity", func(p *mockHerdrPane) { p.session, p.cwd = "", "" }, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := pane
			tc.change(&p)
			srv, sp, _ := newMockHerdrEnv(t, []mockHerdrPane{pane})
			win, _, node := newMockHerdrEnv(t, []mockHerdrPane{p})
			srv.herdr.attach(&Machine{ID: "win", Online: true, conn: win.herdr.local.conn})
			w := snapshotWorker(sp, "win")
			w.missedSnapshots = tc.missed
			// A stale launch-cache name must not override contradictory raw evidence.
			if !tc.alive {
				srv.herdr.Remember(w.PaneID, w.Name)
			}
			sp.st.Settings.Paused = true
			for range 4 {
				sp.tick(ctx)
			}
			if w.Ended == tc.alive || w.missedSnapshots != 0 || w.Session != "session-a" {
				t.Fatalf("want alive=%t, got %+v", tc.alive, w)
			}
			if len(node.closedWS) != 0 || len(node.prompts) != 0 {
				t.Fatalf("unexpected operations on pane: closes=%v prompts=%v", node.closedWS, node.prompts)
			}
		})
	}
}

func TestWorkerStopAndGCBypassMissingGrace(t *testing.T) {
	ctx := context.Background()
	t.Run("explicit stop with late named snapshot", func(t *testing.T) {
		srv, sp, mock := newMockHerdrEnv(t, nil)
		w := snapshotWorker(sp, "")
		sp.st.Settings.Paused = true
		sp.tick(ctx)
		req := httptest.NewRequest("POST", "/api/super/stop", strings.NewReader(`{"worker":"wk","force":true}`))
		rec := httptest.NewRecorder()
		srv.superStop(rec, req)
		if rec.Code != 200 || !w.Stopped || !w.Ended || len(mock.closedWS) != 1 {
			t.Fatalf("stop after one miss: HTTP %d worker=%+v closes=%v", rec.Code, w, mock.closedWS)
		}
		mock.panes = []mockHerdrPane{{name: w.Name, paneID: w.PaneID, kind: w.Kind, status: "working"}}
		sp.tick(ctx)
		if !w.Ended || w.Status != "gone" {
			t.Fatalf("late snapshot revived explicitly stopped worker: %+v", w)
		}
	})
	t.Run("GC close and reconciliation", func(t *testing.T) {
		_, sp, _ := newMockHerdrEnv(t, nil)
		w := snapshotWorker(sp, "")
		w.Session = ""
		sp.st.Settings.Paused = true
		sp.gc.closing = map[string]bool{w.Name: true}
		for range 3 {
			sp.tick(ctx)
		}
		if w.Ended || w.missedSnapshots != 0 {
			t.Fatalf("in-flight close counted as absence: %+v", w)
		}
		delete(sp.gc.closing, w.Name)
		w.Hibernating = true
		sp.tick(ctx)
		if !w.Ended || w.Hibernating || w.Status != "done" {
			t.Fatalf("GC reconciliation delayed: %+v", w)
		}
	})
}

func TestUnnamedObservationCannotRedirectBrief(t *testing.T) {
	ctx := context.Background()
	srv, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{{
		paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "c:/dev/repo",
	}})
	w := snapshotWorker(sp, "")
	queued := sp.Ingest("chat", mainThread, "human", "continue", "", w.Name, "")
	sp.workerAskedAt[w.Name] = time.Now().Add(-time.Minute)
	sp.tick(ctx)
	if w.Ended || w.missedSnapshots != 0 || queued.Status != "queued" || queued.Targets[0] != w.Name || len(mock.prompts) != 0 {
		t.Fatalf("sessionless observation changed delivery: worker=%+v trigger=%+v", w, queued)
	}
	if srv.herdr.namedFor(w.PaneID) != "" {
		t.Fatal("anonymous observation became a persistent name binding")
	}
	// Even a matching session cannot resolve two active claims to the same pane.
	other := *w
	other.Name = "other"
	sp.st.Workers[other.Name] = &other
	mock.mu.Lock()
	mock.panes[0].session = w.Session
	mock.mu.Unlock()
	sp.tick(ctx)
	if w.missedSnapshots != 1 || other.missedSnapshots != 1 || len(mock.prompts) != 0 {
		t.Fatal("ambiguous pane ownership was accepted")
	}
}

func TestWorkerDisconnectNotifiesThreadAndRejectsSend(t *testing.T) {
	s, sp, _ := newMockHerdrEnv(t, nil)
	w := snapshotWorker(sp, "win")
	w.Thread = "job"
	sp.reconcileWorkerConnections()
	sp.reconcileWorkerConnections()
	if !w.MachineOffline || w.Ended || len(sp.st.Triggers) != 1 || sp.st.Triggers[0].Thread != "job" || sp.st.Triggers[0].Targets[0] != routerName {
		t.Fatalf("disconnected worker=%+v triggers=%+v", w, sp.st.Triggers)
	}
	for _, pane := range []string{"", w.PaneID} {
		if id, err := sp.queueWorkerAt(w.Name, "continue", "", pane); err == nil || id != "" {
			t.Fatalf("offline send: id=%q err=%v", id, err)
		}
	}
	s.herdr.attach(&Machine{ID: "win", Online: true})
	sp.reconcileWorkerConnections()
	if w.MachineOffline || len(sp.st.Triggers) != 1 {
		t.Fatal("reconnect failed to restore original worker")
	}
	if id, err := sp.queueWorker(w.Name, "continue", ""); id == "" || err != nil {
		t.Fatalf("reconnected send: id=%q err=%v", id, err)
	}
}

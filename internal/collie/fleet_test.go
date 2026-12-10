package collie

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPanesOnMachine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("remote failure returns error instead of empty slice even when hub is healthy", func(t *testing.T) {
		s, _, _ := newMockHerdrEnv(t, []mockHerdrPane{
			{paneID: "w1:p1", wsID: "w1", kind: "codex", status: "idle"},
		})
		dialErr := errors.New("win rpc timeout")
		s.herdr.attach(&Machine{
			ID:     "win",
			Online: true,
			conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
				return nil, dialErr
			}},
		})

		panes, err := s.herdr.PanesOnMachine(ctx, "win")
		if err == nil {
			t.Fatalf("PanesOnMachine(win) err = nil (panes=%+v), want error", panes)
		}
		if len(panes) != 0 {
			t.Fatalf("PanesOnMachine(win) panes = %+v, want nil/empty on error", panes)
		}
	})

	t.Run("remote query targets only target machine without hub fan-out and suffixes IDs", func(t *testing.T) {
		var hubCalls atomic.Int32
		h := newHerdr("", "hub", "")
		h.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
			hubCalls.Add(1)
			return nil, errors.New("hub should not be called")
		}}
		node := &mockHerdrEnv{
			panes: []mockHerdrPane{
				{paneID: "w2:p1", wsID: "w2", kind: "codex", status: "working"},
			},
		}
		h.attach(&Machine{
			ID:     "win",
			Online: true,
			conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
				client, server := net.Pipe()
				go node.serveConn(server)
				return client, nil
			}},
		})

		panes, err := h.PanesOnMachine(ctx, "win")
		if err != nil {
			t.Fatalf("PanesOnMachine(win) unexpected err: %v", err)
		}
		if hubCalls.Load() != 0 {
			t.Fatalf("hub dial calls = %d, want 0 (no fan-out)", hubCalls.Load())
		}
		if len(panes) != 1 || panes[0].ID != "w2:p1@win" || panes[0].WorkspaceID != "w2@win" {
			t.Fatalf("PanesOnMachine(win) = %+v, want suffixed w2:p1@win / w2@win", panes)
		}
	})

	t.Run("offline or unknown machine returns machine_offline error", func(t *testing.T) {
		h := newHerdr("", "hub", "")
		_, err := h.PanesOnMachine(ctx, "missing")
		var he *HerdrError
		if !errors.As(err, &he) || he.Code != "machine_offline" {
			t.Fatalf("PanesOnMachine(missing) err = %v, want HerdrError(machine_offline)", err)
		}
	})

	t.Run("local failure returns error even when remote is healthy", func(t *testing.T) {
		h := newHerdr("", "hub", "")
		h.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
			return nil, errors.New("local herdr down")
		}}
		node := &mockHerdrEnv{
			panes: []mockHerdrPane{
				{paneID: "w3:p1", wsID: "w3", kind: "claude", status: "idle"},
			},
		}
		h.attach(&Machine{
			ID:     "win",
			Online: true,
			conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
				client, server := net.Pipe()
				go node.serveConn(server)
				return client, nil
			}},
		})

		panes, err := h.PanesOnMachine(ctx, "")
		if err == nil {
			t.Fatalf("PanesOnMachine(local) err = nil (panes=%+v), want error", panes)
		}
	})
}

func TestHerdrPersistCallbacksRunWithoutLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	h := newHerdr("", "hub", "")
	node := &mockHerdrEnv{panes: []mockHerdrPane{}}
	h.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go node.serveConn(server)
		return client, nil
	}}

	var nameSaves, runSaves atomic.Int32
	h.LoadNames(nil, func(m map[string]string) {
		// Acquiring h.mu.Lock inside the callback deadlocks if Herdr holds h.mu while persisting.
		h.mu.Lock()
		h.mu.Unlock()
		nameSaves.Add(1)
	})
	h.LoadRuns(nil, func(m map[string][2]string) {
		h.mu.Lock()
		h.mu.Unlock()
		runSaves.Add(1)
	})

	h.Remember("w1:p1", "wk1")
	h.RememberRun("w1:p1", "gpt-5", "high")
	h.pruneRuns(map[string]bool{}, func(string) bool { return true })
	h.attach(&Machine{ID: "win", Online: true, conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
		return nil, errors.New("offline")
	}}})
	h.Remember("w2:p1@win", "wk2")
	h.RememberRun("w2:p1@win", "gpt-5", "medium")
	h.purgeMachine("win")

	// pane.list pruning h.named should also invoke saveNames outside h.mu.
	h.Remember("w9:p1", "gone")
	if _, err := h.Panes(ctx); err != nil {
		t.Fatalf("Panes: %v", err)
	}

	if nameSaves.Load() < 3 || runSaves.Load() < 3 {
		t.Fatalf("expected save callbacks to run (names=%d, runs=%d)", nameSaves.Load(), runSaves.Load())
	}
}

func TestHerdrMachineSnapshotNoRace(t *testing.T) {
	t.Parallel()
	h := newHerdr("", "hub", "")
	h.attach(&Machine{ID: "win", Name: "Win-A", Online: true, Agents: []string{"codex", "claude"}})

	snap, err := h.machine("win")
	if err != nil {
		t.Fatalf("machine(win): %v", err)
	}
	// Mutating the returned snapshot must not affect Herdr's internal state.
	snap.Name = "Mutated"
	snap.Agents[0] = "mutated"
	snap2, err := h.machine("win")
	if err != nil {
		t.Fatalf("machine(win) second read: %v", err)
	}
	if snap2.Name != "Win-A" || snap2.Agents[0] != "codex" {
		t.Fatalf("internal Machine was mutated through snapshot: %+v", snap2)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if m, e := h.machine("win"); e == nil {
					_ = m.Name
					_ = m.Online
					_ = len(m.Agents)
				}
				if m, e := h.machine(""); e == nil {
					_ = m.Name
					_ = m.Online
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 200; j++ {
			h.RenameMachine("win", "Win-B")
			h.RenameMachine("", "Hub-B")
			h.RenameMachine("win", "Win-A")
		}
	}()
	wg.Wait()
}

func TestHerdrFanOutAgentListPreservesUnresponsiveMachineNames(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	hub := &mockHerdrEnv{
		panes: []mockHerdrPane{
			{name: "hub_new", paneID: "w1:p2", wsID: "w1", kind: "codex", status: "idle"},
		},
	}
	h := newHerdr("", "hub", "")
	h.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go hub.serveConn(server)
		return client, nil
	}}

	var winFail atomic.Bool
	winFail.Store(true)
	winNode := &mockHerdrEnv{panes: []mockHerdrPane{}}
	h.attach(&Machine{
		ID:     "win",
		Online: true,
		conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
			if winFail.Load() {
				return nil, errors.New("win timed out")
			}
			client, server := net.Pipe()
			go winNode.serveConn(server)
			return client, nil
		}},
	})

	// Seed cached names for both hub (stale) and win (still alive but temporarily unreachable).
	h.Remember("w1:p1", "hub_old")
	h.Remember("w2:p1@win", "win_worker")

	if _, err := h.Agents(ctx); err != nil {
		t.Fatalf("Agents (partial failure): %v", err)
	}
	h.mu.RLock()
	_, hasHubOld := h.names["hub_old"]
	hubNewPane := h.names["hub_new"]
	winPane := h.names["win_worker"]
	h.mu.RUnlock()

	if hasHubOld {
		t.Fatalf("stale hub_old should have been cleared after hub answered")
	}
	if hubNewPane != "w1:p2" {
		t.Fatalf("hub_new = %q, want w1:p2", hubNewPane)
	}
	if winPane != "w2:p1@win" {
		t.Fatalf("win_worker = %q, want w2:p1@win preserved while win failed to answer", winPane)
	}

	// Once win answers with an empty list, win_worker should be cleared.
	winFail.Store(false)
	if _, err := h.Agents(ctx); err != nil {
		t.Fatalf("Agents (win recovered): %v", err)
	}
	h.mu.RLock()
	_, stillHasWin := h.names["win_worker"]
	h.mu.RUnlock()
	if stillHasWin {
		t.Fatalf("win_worker should be cleared once win answers without it")
	}
}

func TestWorkerSettledBlockedDoesNotHoldLockDuringChoicesRPC(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	s, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
		{
			name:   "wk-blk",
			paneID: "w1:p1",
			wsID:   "w1",
			kind:   "claude",
			status: "blocked",
			cwd:    `C:\Users\dev\repo`,
			screen: "Allow tool execution?\r\n1. Yes\r\n2. No\r\nEnter to confirm",
		},
	})
	sp.st.Settings.AskPermissions = true
	w := &Worker{
		Name: "wk-blk", Kind: "claude", Cwd: `C:\Users\dev\repo`, Task: "work",
		Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
		CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
	}
	sp.st.Workers["wk-blk"] = w

	// Intercept the second dial (or pane.read) to pause inside choicesText and verify sp.mu is NOT held.
	inChoices := make(chan struct{}, 1)
	releaseChoices := make(chan struct{})
	var reads atomic.Int32
	s.herdr.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
		if reads.Add(1) >= 2 {
			select {
			case inChoices <- struct{}{}:
			default:
			}
			<-releaseChoices
		}
		client, server := net.Pipe()
		go mock.serveConn(server)
		return client, nil
	}}

	done := make(chan struct{})
	go func() {
		sp.workerSettled(ctx, w, true, true, false)
		close(done)
	}()

	select {
	case <-inChoices:
	case <-time.After(2 * time.Second):
		close(releaseChoices)
		t.Fatal("timed out waiting for choicesText RPC")
	}

	// Must be able to acquire sp.mu while choicesText RPC is in flight.
	locked := make(chan struct{})
	go func() {
		sp.mu.Lock()
		sp.mu.Unlock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-time.After(500 * time.Millisecond):
		close(releaseChoices)
		t.Fatal("sp.mu was held during choicesText RPC in workerSettled")
	}
	close(releaseChoices)
	<-done
}

func TestSpawnStartedChannelBuffersFastFailure(t *testing.T) {
	t.Parallel()
	s, sp, _ := newMockHerdrEnv(t, nil)
	node := &mockHerdrEnv{
		startErr: map[string]*HerdrError{
			"fastfail": {Code: "invalid_agent_argument", Message: "bad flag"},
		},
	}
	s.herdr.attach(&Machine{
		ID:     "node",
		Online: true,
		Agents: []string{"codex"},
		conn: &herdrConn{dial: func(context.Context) (net.Conn, error) {
			client, server := net.Pipe()
			go node.serveConn(server)
			return client, nil
		}},
	})

	_, started, err := sp.Spawn("codex", `C:\repo`, "task", mainThread, "fastfail", "human", "node", "", "", nil, false, "", true)
	if err != nil {
		t.Fatalf("Spawn returned sync err: %v", err)
	}
	// Intentionally delay reading started so the launch goroutine fails before we receive.
	time.Sleep(100 * time.Millisecond)

	select {
	case startErr := <-started:
		if startErr == nil {
			t.Fatal("expected fast-fail error on started channel, got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fast-fail error was dropped from started channel")
	}
}

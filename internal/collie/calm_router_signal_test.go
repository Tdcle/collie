package collie

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockHerdrPane struct {
	name    string
	paneID  string
	wsID    string
	kind    string
	status  string
	cwd     string
	screen  string
	process string
	session string
}

type mockHerdrEnv struct {
	startSession      string // native session returned by a successful fixture launch
	starts            int
	mu                sync.Mutex
	panes             []mockHerdrPane
	agentListOverride any
	prompts           []struct{ target, text string }
	closedWS          []string
	closedPanes       []string
	sentKeys          []struct {
		paneID string
		keys   []string
	}
	startErr     map[string]*HerdrError
	promptErr    map[string]error
	screenByPane map[string]string
}

func newMockHerdrEnv(t *testing.T, panes []mockHerdrPane) (*Server, *Super, *mockHerdrEnv) {
	t.Helper()
	dir := t.TempDir()
	mock := &mockHerdrEnv{
		panes:        append([]mockHerdrPane(nil), panes...),
		startErr:     map[string]*HerdrError{},
		promptErr:    map[string]error{},
		screenByPane: map[string]string{},
	}
	h := newHerdr("", "test-host", dir)
	h.local.conn = &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go mock.serveConn(c2)
			return c1, nil
		},
	}
	// A slow race run outlives the five-minute process cache. Never refresh
	// the host's real CLI accounts for simulated machines.
	srv := &Server{home: dir, herdr: h, dispatchQuota: func(string) (MachineQuota, bool) {
		return MachineQuota{}, false
	}}
	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	// A worker tick must not start the nightly dream on the test host's clock.
	sp.st.Settings.DreamAt = "off"
	for _, p := range panes {
		if p.name == routerName {
			sp.st.Settings.RouterKind = p.kind
			break
		}
	}
	t.Cleanup(func() {
		sp.cancelRouterRetry()
		sp.cancelAllWorkerRetries()
		sp.db.Close()
	})
	srv.sup = sp
	return srv, sp, mock
}

func (m *mockHerdrEnv) setPane(name, status, screen string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.panes {
		if m.panes[i].name == name {
			m.panes[i].status = status
			m.panes[i].screen = screen
			return
		}
	}
}

func (m *mockHerdrEnv) serveConn(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var req struct {
			ID     string         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			return
		}
		res, herr := m.handle(req.Method, req.Params)
		resp := map[string]any{"id": req.ID}
		if herr != nil {
			resp["error"] = herr
		} else {
			resp["result"] = res
		}
		b, _ := json.Marshal(resp)
		_, _ = c.Write(append(b, '\n'))
	}
}

func (m *mockHerdrEnv) handle(method string, params map[string]any) (any, *HerdrError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case "workspace.create":
		p := mockHerdrPane{paneID: "new:p1", wsID: "new", status: "unknown", screen: "PS C:\\repo> "}
		m.panes = append(m.panes, p)
		return map[string]any{"workspace": map[string]string{"workspace_id": p.wsID}, "root_pane": map[string]string{"pane_id": p.paneID}}, nil
	case "agent.start":
		name, _ := params["name"].(string)
		m.starts++
		if m.startSession != "" && m.startErr[name] == nil {
			for i := range m.panes {
				if m.panes[i].paneID == params["pane_id"] {
					p := &m.panes[i]
					p.name = name
					p.kind, _ = params["kind"].(string)
					p.status = "idle"
					p.session = m.startSession
				}
			}
		}
		return map[string]any{"ok": true}, m.startErr[name]
	case "agent.list":
		if m.agentListOverride != nil {
			return m.agentListOverride, nil
		}
		agents := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			if p.kind == "" {
				continue
			}
			a := map[string]any{
				"pane_id":           p.paneID,
				"workspace_id":      p.wsID,
				"name":              p.name,
				"agent":             p.kind,
				"agent_status":      p.status,
				"cwd":               p.cwd,
				"interactive_ready": true,
			}
			if p.session != "" {
				a["agent_session"] = map[string]any{"kind": p.kind, "value": p.session}
			}
			agents = append(agents, a)
		}
		return map[string]any{"type": "agent.list", "agents": agents}, nil
	case "pane.list":
		panes := make([]map[string]any, 0, len(m.panes))
		for _, p := range m.panes {
			wsID := p.wsID
			if wsID == "" {
				wsID = "w1"
			}
			item := map[string]any{
				"pane_id":      p.paneID,
				"workspace_id": wsID,
				"agent_status": p.status,
				"cwd":          p.cwd,
			}
			if p.kind != "" {
				item["agent"] = p.kind
			}
			panes = append(panes, item)
		}
		return map[string]any{"type": "pane.list", "panes": panes}, nil
	case "workspace.list":
		seen := map[string]bool{}
		wss := make([]map[string]any, 0)
		for _, p := range m.panes {
			wsID := p.wsID
			if wsID == "" {
				wsID = "w1"
			}
			if seen[wsID] {
				continue
			}
			seen[wsID] = true
			wss = append(wss, map[string]any{
				"workspace_id": wsID,
				"label":        wsID,
				"pane_count":   1,
			})
		}
		return map[string]any{"type": "workspace.list", "workspaces": wss}, nil
	case "agent.get":
		target, _ := params["target"].(string)
		for _, p := range m.panes {
			if p.session != "" && (target == p.paneID || target == p.name) {
				return map[string]any{"agent": map[string]any{"name": p.name, "pane_id": p.paneID, "agent": p.kind, "agent_status": p.status, "agent_session": map[string]string{"kind": "id", "value": p.session}}}, nil
			}
		}
		return nil, &HerdrError{Code: "not_found", Message: "no agent session"}
	case "pane.get":
		pid, _ := params["pane_id"].(string)
		for _, p := range m.panes {
			if p.paneID == pid {
				item := map[string]any{
					"pane_id":      p.paneID,
					"workspace_id": p.wsID,
					"agent_status": p.status,
					"cwd":          p.cwd,
				}
				if p.kind != "" {
					item["agent"] = p.kind
				}
				return map[string]any{"pane": item}, nil
			}
		}
		return nil, &HerdrError{Code: "not_found", Message: "pane not found"}
	case "agent.read", "pane.read":
		target, _ := params["target"].(string)
		if target == "" {
			target, _ = params["pane_id"].(string)
		}
		for _, p := range m.panes {
			if p.paneID == target || p.name == target {
				return map[string]any{"read": map[string]any{"text": p.screen}}, nil
			}
		}
		if s, ok := m.screenByPane[target]; ok {
			return map[string]any{"read": map[string]any{"text": s}}, nil
		}
		return map[string]any{"read": map[string]any{"text": ""}}, nil
	case "agent.prompt":
		target, _ := params["target"].(string)
		text, _ := params["text"].(string)
		if err := m.promptErr[target]; err != nil {
			if he, ok := err.(*HerdrError); ok {
				return nil, he
			}
			return nil, &HerdrError{Code: "prompt_failed", Message: err.Error()}
		}
		m.prompts = append(m.prompts, struct{ target, text string }{target: target, text: text})
		return map[string]any{"ok": true}, nil
	case "workspace.close":
		wsID, _ := params["workspace_id"].(string)
		m.closedWS = append(m.closedWS, wsID)
		kept := m.panes[:0]
		for _, p := range m.panes {
			if p.wsID != wsID {
				kept = append(kept, p)
			}
		}
		m.panes = kept
		return map[string]any{"ok": true}, nil
	case "pane.close":
		pid, _ := params["pane_id"].(string)
		m.closedPanes = append(m.closedPanes, pid)
		kept := m.panes[:0]
		for _, p := range m.panes {
			if p.paneID != pid {
				kept = append(kept, p)
			}
		}
		m.panes = kept
		return map[string]any{"ok": true}, nil
	case "pane.send_keys":
		pid, _ := params["pane_id"].(string)
		rawKeys, _ := params["keys"].([]any)
		ks := make([]string, 0, len(rawKeys))
		for _, k := range rawKeys {
			if s, ok := k.(string); ok {
				ks = append(ks, s)
			}
		}
		m.sentKeys = append(m.sentKeys, struct {
			paneID string
			keys   []string
		}{paneID: pid, keys: ks})
		return map[string]any{"ok": true}, nil
	default:
		return map[string]any{"ok": true}, nil
	}
}

func TestHasBackgroundFooterVariantsAndCRLF(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		screen string
		want   bool
	}{
		{
			name:   "agy footer with 1 task(s) and border lines",
			screen: "Done launching build.\n────────────────────\n❯ \n────────────────────\n? for shortcuts      auto · Gemini 4 Neon · xhigh · 1 task(s) · /tasks\n",
			want:   true,
		},
		{
			name:   "windows CRLF footer with 1 task(s) and border lines",
			screen: "Done launching build.\r\n────────────────────\r\n❯ \r\n────────────────────\r\n? for shortcuts      auto · Gemini 4 Neon · 1 task(s) · /tasks\r\n",
			want:   true,
		},
		{
			name:   "claude footer with 1 background task",
			screen: "❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage",
			want:   true,
		},
		{
			name:   "claude footer with 2 local agents",
			screen: "❯ \r\n  ⏵⏵ bypass permissions on · 2 local agents · ↓ to manage\r\n",
			want:   true,
		},
		{
			name:   "codex footer with background terminal running",
			screen: "› \r\n  1 background terminal running · /ps to view\r\n  gpt-5 · 90% left · C:\\Users\\dev\\repo\r\n",
			want:   true,
		},
		{
			name:   "active timer footer",
			screen: "❯ \n? for shortcuts · 1 active timer",
			want:   true,
		},
		{
			name:   "zero background tasks is not waiting",
			screen: "❯ \r\n? for shortcuts · 0 task(s) · /tasks\r\n",
			want:   false,
		},
		{
			name:   "assistant prose mentioning 1 background task above prompt is ignored",
			screen: "● Fixed the bug where\r\n  1 background task leaked on exit.\r\n────────────────────\r\n❯ \r\n────────────────────\r\n? for shortcuts      auto · Gemini 4 Neon\r\n",
			want:   false,
		},
		{
			name:   "assistant bullet mentioning background task above bare prompt is ignored",
			screen: "● Fixed 1 background task leak.\n> ",
			want:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasBackground(tc.screen); got != tc.want {
				t.Fatalf("hasBackground() = %v, want %v\nscreen:\n%s", got, tc.want, tc.screen)
			}
		})
	}
}

func TestRouterBatchForDeliveryPriorityAndAntiStarvation(t *testing.T) {
	t.Parallel()
	now := time.Now()

	t.Run("human chat:main leads and defers fresh low-priority pings", func(t *testing.T) {
		tLowTurn := &Trigger{ID: "t1", Source: "worker", Thread: mainThread, From: "wk", Text: "worker wk finished a turn. Last message:\nmid", At: now.Add(-15 * time.Second)}
		tTimer := &Trigger{ID: "t2", Source: "timer", Thread: mainThread, From: "tm1", Text: "check status", At: now.Add(-10 * time.Second)}
		tCand := &Trigger{ID: "t3", Source: "watch", Action: "candidate", Thread: mainThread, From: "w", Text: "notice", At: now.Add(-8 * time.Second)}
		tReport := &Trigger{ID: "t4", Source: "worker", Thread: mainThread, From: "wk", Text: "report from wk:\ndone", At: now.Add(-5 * time.Second)}
		tHumanOther := &Trigger{ID: "t5", Source: "chat", Thread: "chat:side", From: "human", Text: "side msg", At: now.Add(-3 * time.Second)}
		tHumanMain := &Trigger{ID: "t6", Source: "chat", Thread: mainThread, From: "human", Text: "main msg", At: now}

		got := routerBatchForDelivery([]*Trigger{tLowTurn, tTimer, tCand, tReport, tHumanOther, tHumanMain}, now, maxDeliverBatchSize)
		if len(got) != 3 {
			t.Fatalf("got %d triggers, want 3 (human main, human other, report): %+v", len(got), got)
		}
		if got[0].ID != "t6" || got[1].ID != "t5" || got[2].ID != "t4" {
			t.Fatalf("order = [%s, %s, %s], want [t6, t5, t4]", got[0].ID, got[1].ID, got[2].ID)
		}
	})

	t.Run("aged low-priority ping is promoted after human message to prevent starvation", func(t *testing.T) {
		agedTimer := &Trigger{ID: "t-old", Source: "timer", Thread: mainThread, From: "tm1", Text: "follow up", At: now.Add(-routerLowPrioDeferMaxAge - 10*time.Second)}
		freshTurn := &Trigger{ID: "t-fresh", Source: "worker", Thread: mainThread, From: "wk", Text: "worker wk finished a turn. Last message:\nmid", At: now.Add(-10 * time.Second)}
		human := &Trigger{ID: "t-human", Source: "chat", Thread: mainThread, From: "human", Text: "hi", At: now}

		got := routerBatchForDelivery([]*Trigger{agedTimer, freshTurn, human}, now, 20)
		if len(got) != 2 || got[0].ID != "t-human" || got[1].ID != "t-old" {
			t.Fatalf("expected [t-human, t-old], got %+v", got)
		}
	})

	t.Run("end-to-end tick delivers human chat:main first and keeps low-prio ping queued for next tick", func(t *testing.T) {
		ctx := context.Background()
		_, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
			{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "agy", status: "idle", cwd: "/tmp", screen: "❯ "},
			{name: "aa-worker", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "idle", cwd: "/tmp", screen: "❯ "},
		})
		sp.st.Workers["aa-worker"] = &Worker{
			Name: "aa-worker", Kind: "claude", Cwd: "/tmp", Task: "bg",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: now.Add(-time.Minute), Status: "idle",
		}

		sp.Ingest("router", mainThread, routerName, "worker nudge", "", "aa-worker", "aa-worker")
		lowTrig := sp.Ingest("worker", mainThread, "aa-worker", "worker aa-worker finished a turn. Last message:\nintermediate", "", routerName, "aa-worker")
		humanTrig := sp.Ingest("chat", mainThread, "human", "帮我看一下结论", "", routerName, "")

		sp.tick(ctx)

		mock.mu.Lock()
		prompts := append([]struct{ target, text string }(nil), mock.prompts...)
		mock.mu.Unlock()
		if len(prompts) != 2 {
			t.Fatalf("expected 2 prompt deliveries (router + worker), got %d: %+v", len(prompts), prompts)
		}
		if prompts[0].target != routerName && prompts[0].target != "w0:p0" {
			t.Fatalf("first delivered target = %q, want %q before worker RPCs", prompts[0].target, routerName)
		}
		if !strings.Contains(prompts[0].text, "帮我看一下结论") || strings.Contains(prompts[0].text, "finished a turn") {
			t.Fatalf("router prompt should carry human message without deferred low-prio ping:\n%s", prompts[0].text)
		}
		sp.mu.Lock()
		if humanTrig.Status != "delivered" || lowTrig.Status != "queued" {
			t.Fatalf("statuses after tick 1: human=%q low=%q, want delivered/queued", humanTrig.Status, lowTrig.Status)
		}
		sp.mu.Unlock()

		// Next idle tick delivers the deferred low-prio ping cleanly.
		sp.tick(ctx)
		sp.mu.Lock()
		if lowTrig.Status != "delivered" {
			t.Fatalf("low-prio trigger status after tick 2 = %q, want delivered", lowTrig.Status)
		}
		sp.mu.Unlock()
	})
}

func TestWorkerFailureReachesSelectedRouterWithDuplicateName(t *testing.T) {
	panes := []mockHerdrPane{{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "codex", status: "idle"}}
	srv, sp, hub := newMockHerdrEnv(t, panes)
	win, _, node := newMockHerdrEnv(t, panes)
	srv.herdr.attach(&Machine{ID: "win", Name: "Win", Online: true, conn: win.herdr.local.conn})
	trigger := sp.Ingest("worker", mainThread, "check", "worker check failed to start", "", routerName, "check")
	sp.tick(context.Background())
	if trigger.Status != "delivered" || len(hub.prompts) != 1 || len(node.prompts) != 0 {
		t.Fatalf("status=%q hub prompts=%d node prompts=%d", trigger.Status, len(hub.prompts), len(node.prompts))
	}
}

func TestWorkerMissingDuringColdStart(t *testing.T) {
	_, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "agy", status: "idle"}})
	w := &Worker{Name: "cold", Kind: "claude", PaneID: "w1:p1", WorkspaceID: "w1", Status: "waiting",
		CreatedAt: time.Now().Add(-12 * time.Second), FirstTurn: "queued", Thread: mainThread}
	sp.st.Workers[w.Name] = w
	for range 3 {
		sp.tick(context.Background())
	}
	if w.Ended || w.missedSnapshots != 0 || len(mock.closedWS) != 0 {
		t.Fatal("closed worker before its CLI finished loading")
	}
	w.CreatedAt = time.Now().Add(-time.Minute)
	for n := 1; n < 3; n++ {
		sp.tick(context.Background())
		if w.Ended || w.missedSnapshots != n {
			t.Fatalf("post-grace poll %d: ended=%v misses=%d", n, w.Ended, w.missedSnapshots)
		}
	}
	sp.tick(context.Background())
	if !w.Ended {
		t.Fatal("missing worker survived the startup deadline")
	}
}

func TestRouterTransientCancelSilentQuickRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Verify classification rules.
	if got := classifyRouterTurnError("Error: CORTEX_STEP_STATUS_CANCELLED"); got != routerErrQuickTransient {
		t.Fatalf("cancel class = %v, want routerErrQuickTransient", got)
	}
	if got := classifyRouterTurnError("API Error: 502 Bad Gateway"); got != routerErrServerTransient {
		t.Fatalf("502 class = %v, want routerErrServerTransient", got)
	}
	if got := classifyRouterTurnError("API Error: 401 Unauthorized: invalid api key"); got != routerErrPermanent {
		t.Fatalf("401 class = %v, want routerErrPermanent", got)
	}

	// Verify silent quick retry does not spam chat entries and surfaces one concise notice after exhaustion.
	_, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
		{
			name: routerName, paneID: "w0:p0", wsID: "w0", kind: "agy", status: "done", cwd: "/tmp",
			screen: "Reply via `collie reply`\r\n⚠ Error: context canceled (CORTEX_STEP_STATUS_CANCELLED)\r\n❯ ",
		},
	})
	sp.routerQuickRetryWaits = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}

	// Attempt 1: silent retry scheduled, 0 error entries.
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-6 * time.Second)
	sp.routerAskedChat = true
	sp.mu.Unlock()
	sp.routerSettled(ctx, "w0:p0")

	sp.mu.Lock()
	if sp.routerRetries != 1 || !sp.routerRetrying {
		t.Fatalf("after attempt 1: retries=%d retrying=%v, want 1/true", sp.routerRetries, sp.routerRetrying)
	}
	if len(sp.st.Entries) != 0 {
		t.Fatalf("silent quick retry must not spam chat entries, got %+v", sp.st.Entries)
	}
	sp.mu.Unlock()

	// Wait for retry prompt to fire.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mock.mu.Lock()
		n := len(mock.prompts)
		mock.mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mock.mu.Lock()
	if len(mock.prompts) != 1 || !strings.Contains(mock.prompts[0].text, routerRetryMark) {
		mock.mu.Unlock()
		t.Fatalf("expected 1 silent retry prompt, got %+v", mock.prompts)
	}
	mock.mu.Unlock()

	// Attempt 2: second silent retry.
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-6 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, "w0:p0")
	sp.mu.Lock()
	if sp.routerRetries != 2 || len(sp.st.Entries) != 0 {
		t.Fatalf("after attempt 2: retries=%d entries=%d, want 2/0", sp.routerRetries, len(sp.st.Entries))
	}
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()

	// Attempt 3: retries exhausted -> single concise error notice.
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-6 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, "w0:p0")
	sp.mu.Lock()
	if sp.routerRetries != 0 || len(sp.st.Entries) != 1 || sp.st.Entries[0].Tone != "error" {
		t.Fatalf("after exhaustion: retries=%d entries=%+v", sp.routerRetries, sp.st.Entries)
	}
	if !strings.Contains(sp.st.Entries[0].Text, "执行中断") {
		t.Fatalf("unexpected exhaustion notice: %q", sp.st.Entries[0].Text)
	}
	sp.mu.Unlock()
}

package collie

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWorkerErrorClassificationAndFalsePositives(t *testing.T) {
	t.Parallel()

	retryable := []string{
		"API Error: 502 Bad Gateway",
		"API Error: 429 Too Many Requests",
		"⚠ upstream stream error: connection reset by peer",
		"Error: 503 Service Unavailable",
		"Error: ECONNRESET while streaming",
	}
	for _, msg := range retryable {
		got := classifyWorkerAPIError(msg)
		if got.Message == "" || !got.Retryable {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want Retryable=true", msg, got)
		}
	}

	nonRetryable := []string{
		"API Error: 401 Unauthorized: invalid api key",
		"API Error: 403 Forbidden",
		"You've hit your usage limit",
		"quota exceeded for current billing period",
		"Error: invalid model gpt-nonexistent",
		"余额不足，请充值",
	}
	for _, msg := range nonRetryable {
		got := classifyWorkerAPIError(msg)
		if got.Message == "" || got.Retryable {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want Retryable=false", msg, got)
		}
	}

	// Tool JSON and narrative prose must NOT trigger false positives.
	toolScreen := "• Ran curl -s api.example.com\r\n  └ {\"error\": \"API Error: 502 Bad Gateway\"}\r\n● Checked the endpoint; it returned 502 once but recovered.\r\n❯ "
	if got := agentStopLine(toolScreen, "Checked the endpoint; it returned 502 once but recovered."); got != "" {
		t.Fatalf("tool JSON/prose false positive: %q", got)
	}
}

func TestQuotaRemainingNoticeVsTrueExhaustion(t *testing.T) {
	t.Parallel()

	remainingNotices := []string{
		"weekly limit: 12% left · resets at 15:43 · /status",
		"⚠ weekly limit: 12% left · resets at 15:43 · /status",
		"Heads up, you have less than 25% of your weekly limit left. Run /status for a breakdown.",
		"⚠ Heads up, you have less than 25% of your weekly limit left. Run /status for a breakdown.",
		"5-hour limit: 18% remaining · resets in 2h",
		"usage limit: 20% available",
		"daily limit: 5% left · resets tomorrow",
	}
	for _, line := range remainingNotices {
		if !isQuotaRemainingNotice(line) {
			t.Errorf("isQuotaRemainingNotice(%q) = false, want true", line)
		}
		if got := classifyWorkerAPIError(line); got.Message != "" {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want empty", line, got)
		}
		if got := workerSummaryError(line); got != "" {
			t.Errorf("workerSummaryError(%q) = %q, want empty", line, got)
		}
		screen := "● Done refactoring.\r\n" + line + "\r\n› "
		if got := agentStopLine(screen, "Done refactoring."); got != "" {
			t.Errorf("agentStopLine(%q) = %q, want empty", line, got)
		}
		if isAgentErrLine(line) {
			t.Errorf("isAgentErrLine(%q) = true, want false", line)
		}
		routerScreen := "> [collie] check status\n" + line + "\n› "
		if got := routerScreenError(routerScreen); got != "" {
			t.Errorf("routerScreenError(%q) = %q, want empty", line, got)
		}
	}

	trueExhaustion := []string{
		"weekly limit: 0% left · resets at 15:43 · /status",
		"⚠ weekly limit: 0% left · resets at 15:43 · /status",
		"0% of your weekly limit left",
		"You've hit your usage limit · resets 5am",
		"You've hit your 5-hour limit",
		"You have reached your weekly limit",
		"usage limit reached",
		"spending limit exceeded",
		"billing limit exhausted",
		"daily limit hit",
	}
	for _, line := range trueExhaustion {
		if isQuotaRemainingNotice(line) {
			t.Errorf("isQuotaRemainingNotice(%q) = true, want false", line)
		}
		if got := classifyWorkerAPIError(line); got.Message == "" || got.Retryable {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want non-empty Retryable=false", line, got)
		}
		if got := workerSummaryError(line); got == "" {
			t.Errorf("workerSummaryError(%q) = empty, want match", line)
		}
		screen := "● Working...\r\n" + line + "\r\n› "
		if got := agentStopLine(screen, "Working..."); got == "" {
			t.Errorf("agentStopLine(%q) = empty, want match", line)
		}
		if !isAgentErrLine(line) {
			t.Errorf("isAgentErrLine(%q) = false, want true", line)
		}
		routerScreen := "> [collie] check status\n" + line + "\n› "
		if got := routerScreenError(routerScreen); got == "" {
			t.Errorf("routerScreenError(%q) = empty, want match", line)
		}
		if got := classifyRouterTurnError(line); got != routerErrPermanent {
			t.Errorf("classifyRouterTurnError(%q) = %v, want routerErrPermanent", line, got)
		}
	}
}

func TestWorkerErrorRetryAndQuotaHealthSuppression(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("transient 502 triggers bounded retry then fails on exhaustion", func(t *testing.T) {
		_, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
			{
				name: "wk-502", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: `C:\Users\dev\repo`,
				screen: "Working...",
			},
		})
		sp.workerRetryWaits = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}
		sp.st.Workers["wk-502"] = &Worker{
			Name: "wk-502", Kind: "claude", Cwd: `C:\Users\dev\repo`, Task: "run tests",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		// Turn ends on transient 502 -> status becomes "retrying", retry #1 scheduled.
		mock.setPane("wk-502", "done", "API Error: 502 Bad Gateway\r\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-502"]
		if w.Status != "retrying" || w.RetryCount != 1 {
			sp.mu.Unlock()
			t.Fatalf("after 1st 502: status=%q retry=%d, want retrying/1", w.Status, w.RetryCount)
		}
		sp.mu.Unlock()

		// Wait for automatic retry prompt delivery.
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
		if len(mock.prompts) != 1 || !strings.Contains(mock.prompts[0].text, workerRetryMark) {
			mock.mu.Unlock()
			t.Fatalf("expected 1 worker retry prompt, got %+v", mock.prompts)
		}
		mock.mu.Unlock()
	})

	t.Run("hard quota health suppresses retry even on 429", func(t *testing.T) {
		srv, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
			{
				name: "wk-q", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "working", cwd: `C:\Users\dev\repo`,
				screen: "API Error: 429 Too Many Requests\r\n❯ ",
			},
		})
		// Seed hubQuotaState marking Claude on local hub as exhausted.
		hubQuotaState.Lock()
		prevMap := hubQuotaState.lastMap
		prevAt := hubQuotaState.at
		if hubQuotaState.lastMap == nil {
			hubQuotaState.lastMap = map[string]MachineQuota{}
		}
		hubQuotaState.lastMap["hub"] = MachineQuota{
			Agents: []AgentQuota{
				{Kind: "claude", Status: "exhausted", Note: "0% remaining"},
			},
		}
		hubQuotaState.at = time.Now()
		hubQuotaState.Unlock()
		t.Cleanup(func() {
			hubQuotaState.Lock()
			hubQuotaState.lastMap = prevMap
			hubQuotaState.at = prevAt
			hubQuotaState.Unlock()
		})
		_ = srv

		sp.workerRetryWaits = []time.Duration{20 * time.Millisecond}
		sp.st.Workers["wk-q"] = &Worker{
			Name: "wk-q", Kind: "claude", Cwd: `C:\Users\dev\repo`, Task: "fix bug",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}
		mock.setPane("wk-q", "done", "API Error: 429 Too Many Requests\r\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-q"]
		if w.Status != "error" || w.RetryCount != 0 {
			t.Fatalf("hard quota health must suppress retry: status=%q retry=%d, want error/0", w.Status, w.RetryCount)
		}
	})
}

func TestWorkerLivenessWindowsShellsAndNameTaken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Windows shells must NOT look like agents in titleLooksLikeAgent.
	for _, title := range []string{
		"cmd.exe",
		"C:\\Windows\\System32\\cmd.exe",
		"powershell.exe",
		"C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe",
		"pwsh.exe",
		"pwsh",
		"user@host:~/repo",
	} {
		if titleLooksLikeAgent(title, "codex") {
			t.Errorf("titleLooksLikeAgent(%q) = true, want false", title)
		}
	}
	for _, title := range []string{
		"✳ Claude Code",
		"⠋ codex",
		`C:\Users\dev\.local\bin\codex.exe`,
		"agy",
	} {
		if !titleLooksLikeAgent(title, "codex") && !titleLooksLikeAgent(title, "claude") && !titleLooksLikeAgent(title, "agy") {
			t.Errorf("titleLooksLikeAgent(%q) = false, want true", title)
		}
	}

	// 2. Windows bare shell prompts must be detected by screenLooksLikeBareShell.
	for _, screen := range []string{
		"PS C:\\Users\\26422\\Documents\\ChatGPT\\Collie> \r\n",
		"C:\\Users\\26422\\repo>\r\n",
		"D:\\work\\project> \r\n",
		"'claude' is not recognized as an internal or external command,\r\noperable program or batch file.\r\nC:\\Users\\dev>",
		"user@ubuntu:~/repo$ ",
	} {
		if !screenLooksLikeBareShell(screen) {
			t.Errorf("screenLooksLikeBareShell(%q) = false, want true", screen)
		}
	}
	// Live agent TUI footer must NOT be detected as bare shell.
	if screenLooksLikeBareShell("❯ \r\n? for shortcuts · 1 task(s)\r\n") {
		t.Fatalf("live agent footer misclassified as bare shell")
	}

	// 3. candidateMatchesAnchor uses samePath() for Windows case/slash normalization.
	cand := nameTakenCandidate{PaneID: "w1:p1", WorkspaceID: "w1", Cwd: `c:/users/26422/Documents/Collie/`}
	if !candidateMatchesAnchor(cand, "codex", "", "codex", `C:\Users\26422\Documents\Collie`, startAgentAnchor{paneID: cand.PaneID, wsID: cand.WorkspaceID}) {
		t.Fatalf("candidateMatchesAnchor failed Windows path normalization via samePath()")
	}

	// 4. resolveAgentNameTaken: rebind alive original pane vs close dead stale workspace.
	srv, _, mock := newMockHerdrEnv(t, []mockHerdrPane{
		{name: "wk-alive", paneID: "w1:p1", wsID: "w1", kind: "codex", status: "idle", cwd: `C:\Users\dev\repo`, session: "sess-1", screen: "› \r\n? for shortcuts"},
		{name: "wk-dead", paneID: "w2:p1", wsID: "w2", kind: "", status: "unknown", cwd: `C:\Users\dev\repo`, screen: "PS C:\\Users\\dev\\repo> \r\n"},
	})

	// Alive original pane -> lossless rebind.
	rebindPane, rebindWS, rebound, retry := srv.resolveAgentNameTaken(
		ctx, "", "codex", "wk-alive", `C:\Users\dev\repo`, "w9:p1", "w9",
		startAgentAnchor{paneID: "w1:p1", wsID: "w1", sessionID: "sess-1"},
		&HerdrError{Code: "agent_name_taken", Message: `wk-alive is already used; candidates: pane_id=w1:p1 workspace_id=w1 status=idle cwd=C:\Users\dev\repo`},
	)
	if !rebound || retry || rebindPane != "w1:p1" || rebindWS != "w1" {
		t.Fatalf("alive rebind got (%q, %q, rebound=%v, retry=%v)", rebindPane, rebindWS, rebound, retry)
	}

	// Dead bare-shell stale pane -> closes stale workspace and signals retryStart=true.
	_, _, rebound, retry = srv.resolveAgentNameTaken(
		ctx, "", "codex", "wk-dead", `C:\Users\dev\repo`, "w9:p1", "w9",
		startAgentAnchor{},
		&HerdrError{Code: "agent_name_taken", Message: `wk-dead is already used; candidates: pane_id=w2:p1 workspace_id=w2 status=unknown cwd=C:\Users\dev\repo`},
	)
	if rebound || !retry {
		t.Fatalf("dead stale cleanup got rebound=%v retry=%v, want false/true", rebound, retry)
	}
	mock.mu.Lock()
	if len(mock.closedWS) != 1 || mock.closedWS[0] != "w2" {
		mock.mu.Unlock()
		t.Fatalf("expected stale workspace w2 closed, got %v", mock.closedWS)
	}
	mock.mu.Unlock()
}

func TestWorkerGCHibernationAndVeto(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	_, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
		{name: "wk-idle", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "done", cwd: `C:\Users\dev\repo`, session: "s-idle", screen: "All done.\r\n› "},
		{name: "wk-bg", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "done", cwd: `C:\Users\dev\repo`, session: "s-bg", screen: "❯ \r\n? for shortcuts · 1 task(s)\r\n"},
		{name: "wk-keep", paneID: "w3:p1", wsID: "w3", kind: "claude", status: "done", cwd: `C:\Users\dev\repo`, session: "s-keep", screen: "❯ "},
	})
	now := time.Now()
	idle3h := now.Add(-3 * time.Hour)
	sp.gc.gracePeriod = -1
	sp.gc.activityCooldown = -1

	sp.st.Workers["wk-idle"] = &Worker{
		Name: "wk-idle", Kind: "claude", Cwd: `C:\Users\dev\repo`, Task: "old task",
		Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: "s-idle",
		CreatedBy: routerName, CreatedAt: idle3h, Status: "done", IdleSince: &idle3h,
	}
	sp.st.Workers["wk-bg"] = &Worker{
		Name: "wk-bg", Kind: "claude", Cwd: `C:\Users\dev\repo`, Task: "bg task",
		Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2", Session: "s-bg",
		CreatedBy: routerName, CreatedAt: idle3h, Status: "done", IdleSince: &idle3h,
	}
	sp.st.Workers["wk-keep"] = &Worker{
		Name: "wk-keep", Kind: "claude", Cwd: `C:\Users\dev\repo`, Task: "pinned task",
		Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3", Session: "s-keep",
		CreatedBy: routerName, CreatedAt: idle3h, Status: "done", IdleSince: &idle3h, Keep: true,
	}

	live := map[string]liveAgent{
		"wk-idle": {Pane: "w1:p1", Kind: "claude", Status: "done", Session: "s-idle"},
		"wk-bg":   {Pane: "w2:p1", Kind: "claude", Status: "done", Session: "s-bg"},
		"wk-keep": {Pane: "w3:p1", Kind: "claude", Status: "done", Session: "s-keep"},
	}

	closed := sp.runWorkerGCSweep(ctx, live, nil, now)
	if closed != 1 {
		t.Fatalf("runWorkerGCSweep closed = %d, want 1 (only wk-idle)", closed)
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if !sp.st.Workers["wk-idle"].Ended || sp.st.Workers["wk-idle"].Session != "s-idle" {
		t.Fatalf("wk-idle should be ended with session preserved: %+v", sp.st.Workers["wk-idle"])
	}
	if sp.st.Workers["wk-bg"].Ended {
		t.Fatalf("wk-bg with active background footer must NOT be hibernated")
	}
	if sp.st.Workers["wk-keep"].Ended {
		t.Fatalf("wk-keep with Keep=true must NOT be hibernated")
	}
	mock.mu.Lock()
	if len(mock.closedWS) != 1 || mock.closedWS[0] != "w1" {
		mock.mu.Unlock()
		t.Fatalf("expected only w1 closed, got %v", mock.closedWS)
	}
	mock.mu.Unlock()
}

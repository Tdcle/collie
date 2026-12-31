package collie

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRouterFastFailDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		msg, hint string
	}{
		{"plan model not specified", "模型不可用"},
		{"RPC -32000: agent executor error: failed to construct executor: plan model not specified", "模型不可用"},
		{"failed to construct executor: cannot resolve model bar", "模型不可用"},
		{`failed to construct executor: model "gpt-5.4" is unsupported`, "模型不可用"},
		{"executor error: model is required", "模型不可用"},
		{"model not configured", "模型不可用"},
		{"no model specified", "模型不可用"},
		{"you must specify a valid model", "模型不可用"},
		{"invalid model selection", "模型不可用"},
		{"provider: unsupported model", "模型不可用"},
		{"HTTP 413", "请求体过大"},
		{"API Error: 413", "请求体过大"},
		{"API Error:413", "请求体过大"},
		{"stream error: unexpected status 413 Payload Too Large", "请求体过大"},
		{"Payload Too Large", "请求体过大"},
		{"Request Entity Too Large", "请求体过大"},
		{"executor error: request body is too large", "请求体过大"},
		{"Error: request_too_large", "请求体过大"},
		{"Request failed (413)", "请求体过大"},
		{"The encrypted content could not be verified", "加密内容"},
		{"API Error: 400 The encrypted reasoning content could not be decrypted", "加密内容"},
		{"unexpected status 400 Bad Request: encrypted reasoning item could not be verified", "加密内容"},
		{"stream error: encrypted content decryption failed", "加密内容"},
		{"Error: failed to decrypt encrypted reasoning", "加密内容"},
		{"invalid_encrypted_content", "加密内容"},
		{"ACP stopReason: refusal", "拒绝"},
	} {
		t.Run(tc.msg, func(t *testing.T) {
			class := classifyRouterTurnError(tc.msg)
			notice := formatRouterErrorNotice(tc.msg, class, 0)
			if class != routerErrPermanent || !strings.Contains(notice, tc.hint) {
				t.Fatalf("class=%v notice=%q", class, notice)
			}
		})
	}
}

func TestRouterFastFailBoundaries(t *testing.T) {
	for _, msg := range []string{
		"Encrypted reasoning is opaque to clients.",
		"The encrypted content field is preserved across turns.",
		"I investigated the failed to construct executor: plan model not specified issue.",
		"We documented HTTP 413 Payload Too Large and ACP stopReason: refusal.",
		"The troubleshooting guide covers invalid model selection and request too large errors.",
		"ACP stopReason: refusal_example", "connection refusal", "contains 413 bytes",
	} {
		if cause, _ := detectACPDisguisedError(msg); cause != "" || classifyRouterTurnError(msg) == routerErrPermanent {
			t.Errorf("misclassified prose %q: %s", msg, cause)
		}
	}
	for _, msg := range []string{
		"API Error: 429 Too Many Requests (413 ms)",
		"API Error: 503 Service Unavailable (413 ms)",
		"upstream stream error (413 bytes received)",
		"agent executor error: HTTP 502 Bad Gateway",
		"failed to construct executor: 503 Service Unavailable from model gateway",
		"executor error: dial tcp: connection refused while fetching model catalog",
		"executor error: TLS handshake timeout",
		"HTTP 4130", "request timed out",
	} {
		if got := classifyRouterTurnError(msg); got != routerErrServerTransient {
			t.Errorf("%q: got %v, want server backoff", msg, got)
		}
	}
	for _, msg := range []string{"agent executor error: invalid step state", workerTransientNotFoundPhrase} {
		if got := classifyRouterTurnError(msg); got != routerErrQuickTransient {
			t.Errorf("%q: got %v, want quick retry", msg, got)
		}
	}
}

func TestRouterFastFailSettlement(t *testing.T) {
	// Exercise the actual native stopReason -> TurnCompleted -> diagnostic path.
	d := NewAgyAcpDriver("")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.turn = &engineTurn{id: "turn", ctx: ctx, cancel: cancel}
	d.finishPrompt(rpcReply{data: json.RawMessage(`{"stopReason":"refusal"}`)})
	turn := (<-d.Events()).(TurnCompleted)
	if turn.Status != "failed" {
		t.Fatalf("refusal status %q", turn.Status)
	}
	for _, tc := range []struct {
		msg, hint string
	}{
		{"agent executor error: plan model not specified", "模型不可用"},
		{"HTTP 413", "请求体过大"},
		{"The encrypted content could not be verified", "加密内容"},
		{turnIncident(&turn).Message, "拒绝"},
		{"API Error: 429", ""},
		{"HTTP 503", ""},
		{"request timed out", ""},
		{workerTransientNotFoundPhrase, ""},
	} {
		t.Run(tc.msg, func(t *testing.T) {
			_, sp := newTestServerEnv(t)
			sp.st.Settings.RouterKind = "agy"
			re := &routerEngineState{Kind: "agy", HandleID: "native", SessionID: "original", LastError: tc.msg}
			sp.routerEngine = re
			sp.routerRetryWaits = []time.Duration{time.Hour}
			sp.routerQuickRetryWaits = []time.Duration{time.Hour, time.Hour}
			sp.routerAskedAt = time.Now()
			sp.routerAskedChat = true
			user := sp.addEntryLocked("user", mainThread, "原消息", "", "")
			if tc.hint == "拒绝" {
				sp.addEntryLocked("collie", mainThread, "partial reply", "", "")
			}
			n := len(sp.st.Entries)
			sp.routerSettled(t.Context(), re.liveView().Pane)
			if sp.routerEngine != re || re.SessionID != "original" || re.LastError != "" ||
				sp.st.Settings.RouterKind != "agy" || sp.st.Entries[0] != user || user.Text != "原消息" {
				t.Fatal("session, error consumption or original message changed unexpectedly")
			}
			if tc.hint == "" {
				if !sp.routerRetrying || sp.routerRetryTimer == nil || sp.routerRetries != 1 || len(sp.st.Entries) != n {
					t.Fatal("transient failure did not schedule a silent retry")
				}
				if tc.msg != workerTransientNotFoundPhrase {
					return
				}
				// A second identical 404 must exhaust the one-retry exception.
				sp.cancelRouterRetry()
				sp.routerAskedAt = time.Now()
				re.LastError = tc.msg
				sp.routerSettled(t.Context(), re.liveView().Pane)
			}
			if sp.routerRetrying || sp.routerRetryTimer != nil || sp.routerRetries != 0 || len(sp.st.Entries) != n+1 {
				t.Fatal("expected immediate notice with no scheduled retry")
			}
			e := sp.st.Entries[n]
			if e.Role != "event" || e.Ref != routerName || e.Tone != "error" || !strings.Contains(e.Text, tc.hint) {
				t.Fatalf("unexpected notice: %+v", e)
			}
		})
	}
}

func TestHTTP402BudgetExhaustionAndBoundaries(t *testing.T) {
	t.Parallel()
	positives := []string{
		"API Error: 402",
		"HTTP 402 Payment Required",
		"upstream failed (code 402)",
		"402: budget exceeded",
		"monthly budget exhausted",
		"out of budget",
		"insufficient_budget",
		"预算已耗尽",
	}
	for _, msg := range positives {
		if !isHardBudgetOr402Error(msg) || !startupQuotaExhausted(msg) {
			t.Errorf("expected hard 402/budget match for %q", msg)
		}
		if got := classifyWorkerAPIError(msg); got.Message == "" || got.Retryable {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want non-retryable", msg, got)
		}
		if got := classifyEngineFailure("turn_failed", msg); got != FailureQuotaExceeded {
			t.Errorf("classifyEngineFailure(turn_failed, %q) = %q, want %q", msg, got, FailureQuotaExceeded)
		}
		if got := classifyEngineFailure("open_rejected", msg); got != FailureQuotaExceeded {
			t.Errorf("classifyEngineFailure(open_rejected, %q) = %q, want %q", msg, got, FailureQuotaExceeded)
		}
		if class := classifyRouterTurnError(msg); class != routerErrPermanent {
			t.Errorf("classifyRouterTurnError(%q) = %v, want routerErrPermanent", msg, class)
		}
		if code := classifyRouterErrorCode(msg); code != "quota" {
			t.Errorf("classifyRouterErrorCode(%q) = %q, want quota", msg, code)
		}
		if notice := formatRouterErrorNotice(msg, routerErrPermanent, 0); !strings.Contains(notice, "额度或余额已耗尽") {
			t.Errorf("formatRouterErrorNotice(%q) = %q", msg, notice)
		}
		if !isDreamNonRetryableFailure("turn_failed", msg) {
			t.Errorf("isDreamNonRetryableFailure(%q) = false, want true", msg)
		}
		if cause, corrupt := detectACPDisguisedError(msg); cause == "" || corrupt {
			t.Errorf("detectACPDisguisedError(%q) = (%q, %v), want disguised non-corrupt", msg, cause, corrupt)
		}
	}

	negatives := []string{
		"HTTP 4020",
		"listening on port 402",
		"budget remaining 50%",
	}
	for _, msg := range negatives {
		if isHardBudgetOr402Error(msg) {
			t.Errorf("unexpected 402/budget match for %q", msg)
		}
		if cause, _ := detectACPDisguisedError(msg); cause != "" {
			t.Errorf("unexpected ACP disguised error for %q: %q", msg, cause)
		}
	}
	if cause, _ := detectACPDisguisedError("We fixed HTTP 402 handling in the retry client."); cause != "" {
		t.Errorf("unexpected ACP disguised error for prose: %q", cause)
	}

	// Interim reply must not swallow a terminal HTTP 402 error.
	_, sp := newTestServerEnv(t)
	sp.st.Settings.RouterKind = "agy"
	re := &routerEngineState{Kind: "agy", HandleID: "native-402", SessionID: "s-402", LastError: "HTTP 402 Payment Required"}
	sp.routerEngine = re
	sp.routerAskedAt = time.Now()
	sp.addEntryLocked("collie", mainThread, "interim ack", "", "")
	before := len(sp.st.Entries)
	sp.routerSettled(t.Context(), re.liveView().Pane)
	if len(sp.st.Entries) != before+1 || !strings.Contains(sp.st.Entries[before].Text, "额度或余额已耗尽") {
		t.Fatalf("HTTP 402 swallowed after interim reply: entries=%d", len(sp.st.Entries))
	}
}

func TestRestartRouterPreservesUnsettledTriggers(t *testing.T) {
	waitRouterLauncher := func(sp *Super) {
		deadline := time.Now().Add(2 * time.Second)
		for {
			sp.mu.Lock()
			launching := sp.routerLaunching
			sp.mu.Unlock()
			if !launching || time.Now().After(deadline) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	t.Run("inflight_unreplied_requeued", func(t *testing.T) {
		_, sp := newTestServerEnv(t)
		t.Cleanup(func() { waitRouterLauncher(sp) })
		tr := &Trigger{ID: "t1", Source: "chat", Status: "delivered", Thread: mainThread, Text: "pending task"}
		sp.mu.Lock()
		sp.st.Triggers = append(sp.st.Triggers, tr)
		sp.routerAskedAt = time.Now()
		sp.lastRouter = []*Trigger{tr}
		sp.mu.Unlock()
		if err := sp.RestartRouter(t.Context()); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if tr.Status != "queued" || !contains(tr.Targets, routerName) || len(sp.lastRouter) != 0 {
			t.Fatalf("tr=%+v lastRouter=%d", tr, len(sp.lastRouter))
		}
	})

	t.Run("http402_blocked_requeued_on_manual_restart", func(t *testing.T) {
		_, sp := newTestServerEnv(t)
		t.Cleanup(func() { waitRouterLauncher(sp) })
		tr := &Trigger{ID: "t2", Source: "chat", Status: "delivered", Thread: mainThread, Text: "hit 402"}
		re := &routerEngineState{Kind: "agy", HandleID: "h2", SessionID: "s2", LastError: "HTTP 402 Payment Required"}
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "agy"
		sp.st.Triggers = append(sp.st.Triggers, tr)
		sp.routerEngine = re
		sp.routerAskedAt = time.Now()
		sp.lastRouter = []*Trigger{tr}
		sp.mu.Unlock()
		sp.routerSettled(t.Context(), re.liveView().Pane)
		if err := sp.RestartRouter(t.Context()); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if tr.Status != "queued" || !contains(tr.Targets, routerName) || len(sp.routerBlocked) != 0 {
			t.Fatalf("tr=%+v routerBlocked=%d", tr, len(sp.routerBlocked))
		}
	})

	t.Run("replied_and_handover_do_not_requeue", func(t *testing.T) {
		_, sp := newTestServerEnv(t)
		t.Cleanup(func() { waitRouterLauncher(sp) })
		tr := &Trigger{ID: "t3", Source: "chat", Status: "delivered", Thread: mainThread, Text: "answered"}
		sp.mu.Lock()
		sp.st.Triggers = append(sp.st.Triggers, tr)
		sp.routerAskedAt = time.Now().Add(-time.Second)
		sp.lastRouter = []*Trigger{tr}
		sp.addEntryLocked("collie", mainThread, "done", "", "")
		sp.mu.Unlock()
		if err := sp.RestartRouter(t.Context()); err != nil {
			t.Fatal(err)
		}
		waitRouterLauncher(sp)
		sp.mu.Lock()
		if tr.Status != "delivered" || len(sp.lastRouter) != 0 {
			sp.mu.Unlock()
			t.Fatalf("replied trigger was requeued: %+v", tr)
		}
		tr2 := &Trigger{ID: "t4", Source: "chat", Status: "delivered", Thread: mainThread, Text: "handover"}
		re := &routerEngineState{Kind: "agy", HandleID: "h4", Epoch: 1, SessionID: "s4"}
		h := &handover{marker: handoffRecord{Source: re.ref()}}
		sp.st.Triggers = append(sp.st.Triggers, tr2)
		sp.routerEngine = re
		sp.handover = h
		sp.routerAskedAt = time.Now()
		sp.lastRouter = []*Trigger{tr2}
		sp.routerBlocked = []*Trigger{tr2}
		sp.mu.Unlock()
		if err := sp.restartAfterHandover(t.Context(), h, nil); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if tr2.Status != "delivered" || len(sp.lastRouter) != 0 || len(sp.routerBlocked) != 0 {
			t.Fatalf("handover must clear without requeuing: tr2=%+v last=%d blocked=%d", tr2, len(sp.lastRouter), len(sp.routerBlocked))
		}
	})

	t.Run("interrupt_clears_blocked_triggers", func(t *testing.T) {
		srv, sp := newTestServerEnv(t)
		t.Cleanup(func() { waitRouterLauncher(sp) })
		tr := &Trigger{ID: "t5", Source: "chat", Status: "delivered", Thread: mainThread, Text: "stopped"}
		sp.mu.Lock()
		sp.st.Triggers = append(sp.st.Triggers, tr)
		sp.routerBlocked = []*Trigger{tr}
		sp.mu.Unlock()
		srv.superInterruptRouter(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/super/router/interrupt", nil))
		if err := sp.RestartRouter(t.Context()); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if tr.Status != "delivered" || len(sp.routerBlocked) != 0 {
			t.Fatalf("stopped trigger was resurrected: %+v", tr)
		}
	})
}

func TestAgyVerificationWallDetection(t *testing.T) {
	t.Parallel()
	positives := []string{
		"╭────────────────────────────────────────────────────────╮\n│ ⚠ Verification Required                                │\n│ Verify your account to continue using Antigravity.     │\n│ Open in browser:                                       │\n│ https://accounts.google.com/signin/continue?sarp=1     │\n╰────────────────────────────────────────────────────────╯",
		"⚠ Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
		"Verification Required\n\nPlease verify your account in your browser to continue:\nhttps://accounts.google.com/AccountChooser?continue=https%3A%2F%2Fantigravity.google",
		"⚠ Error: Verification required. Please complete verification in your browser to continue.",
		"╭───────────────────────────────────────────╮\n│ ⚠️ Verification Required                  │\n│ Verify your account to continue using     │\n│ Antigravity.                              │\n╰───────────────────────────────────────────╯",
	}
	for _, s := range positives {
		if !matchAgyVerificationWall(s) || !isAgyVerificationError(s) {
			t.Errorf("expected verification wall match for:\n%s", s)
		}
		if cause, corrupt := detectACPDisguisedError(s); cause == "" || corrupt {
			t.Errorf("detectACPDisguisedError missed verification wall:\n%s -> (%q, %v)", s, cause, corrupt)
		}
		if got := classifyWorkerAPIError(s); got.Message == "" || got.Retryable {
			t.Errorf("classifyWorkerAPIError = %+v, want non-retryable", got)
		}
		if got := classifyEngineFailure("turn_failed", s); got != FailureAuthExpired {
			t.Errorf("classifyEngineFailure = %q, want %q", got, FailureAuthExpired)
		}
		if got := classifyRouterTurnError(s); got != routerErrPermanent {
			t.Errorf("classifyRouterTurnError = %v, want routerErrPermanent", got)
		}
		if got := classifyRouterErrorCode(s); got != "auth" {
			t.Errorf("classifyRouterErrorCode = %q, want auth", got)
		}
		notice := formatRouterErrorNotice(s, routerErrPermanent, 0)
		if !strings.Contains(notice, "Verification Required") || !strings.Contains(notice, "浏览器验证") {
			t.Errorf("unexpected notice: %q", notice)
		}
		if !isDreamNonRetryableFailure("turn_failed", s) {
			t.Errorf("expected Dream non-retryable for verification wall")
		}
	}

	negatives := []string{
		"Verification Required\nPlease confirm the deployment checksum before continuing.",
		"Open https://accounts.google.com/signin/continue?sarp=1 in your browser.",
		"When Antigravity hits Verification Required and prints Verify your account to continue using Antigravity., Collie stops the worker.",
		"```text\n⚠ Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1\n```",
		"⏺ Audited modal:\n  Verification Required\n  Verify your account to continue using Antigravity.\n  https://accounts.google.com/signin/continue?sarp=1",
		"Verification Required\nhttps://example.com/verify",
		"│ +⚠ Verification Required\n│ +Verify account: https://accounts.google.com/signin/continue?sarp=1",
	}
	for _, s := range negatives {
		if matchAgyVerificationWall(s) {
			t.Errorf("false positive matchAgyVerificationWall for:\n%s", s)
		}
	}
	if !isAgyVerificationError("ACP verification required: Verify your account in your browser to continue") {
		t.Fatal("collapsed verification error missed")
	}
}

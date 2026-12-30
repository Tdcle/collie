package collie

import (
	"context"
	"encoding/json"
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

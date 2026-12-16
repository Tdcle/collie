package collie

import (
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

func TestNotFound404ClassificationAndSingleRetryCap(t *testing.T) {
	t.Parallel()

	// Structured general 404s are detected and classified as permanent (non-retryable).
	general404s := []string{
		"HTTP 404 Not Found",
		"status 404: endpoint does not exist",
		"API Error: 404 Not Found",
		"NOT_FOUND (code 404): Session missing",
	}
	for _, msg := range general404s {
		if got := workerSummaryError(msg); got == "" {
			t.Errorf("workerSummaryError(%q) = empty, want structured 404 match", msg)
		}
		got := classifyWorkerAPIError(msg)
		if got.Message == "" || got.Retryable || got.MaxRetries != 0 {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want Retryable=false MaxRetries=0", msg, got)
		}
		if rc := classifyRouterTurnError(msg); rc != routerErrPermanent {
			t.Errorf("classifyRouterTurnError(%q) = %v, want routerErrPermanent", msg, rc)
		}
	}

	// Bare 404 / prose must NOT false-positive as worker API errors.
	prose404s := []string{
		"Checked route /missing and got 404 as expected.",
		"The test verified that missing records return not found.",
		"Updated 404 handler in internal/web/router.go.",
	}
	for _, prose := range prose404s {
		if got := workerSummaryError(prose); got != "" {
			t.Errorf("workerSummaryError(%q) = %q, want empty (no bare 404 false positive)", prose, got)
		}
		screen := "● " + prose + "\r\n❯ "
		if got := agentStopLine(screen, prose); got != "" {
			t.Errorf("agentStopLine(%q) = %q, want empty", prose, got)
		}
	}

	// Exact Google/Antigravity transient phrase gets Retryable=true with MaxRetries=1.
	transient := "NOT_FOUND (code 404): Requested entity was not found."
	classified := classifyWorkerAPIError(transient)
	if !classified.Retryable || classified.MaxRetries != 1 || classified.Message != transient {
		t.Fatalf("classifyWorkerAPIError(%q) = %+v, want Retryable=true MaxRetries=1", transient, classified)
	}
	if rc := classifyRouterTurnError(transient); rc != routerErrQuickTransient {
		t.Fatalf("classifyRouterTurnError(%q) = %v, want routerErrQuickTransient", transient, rc)
	}

	// Multi-line agy error preserves the transient NOT_FOUND phrase over the generic banner.
	multiSummary := "⚠ Agent execution terminated due to error\n" + transient
	if got := workerSummaryError(multiSummary); !strings.Contains(got, transient) {
		t.Fatalf("workerSummaryError(multiSummary) = %q, want to preserve %q", got, transient)
	}
	screen := "● Working...\n⚠ Agent execution terminated due to error\n⚠ " + transient + "\n❯ "
	if got := agentStopLine(screen, "Working..."); got != transient {
		t.Fatalf("agentStopLine(agy transient) = %q, want %q", got, transient)
	}

	// workerRetryWaitsFor caps backoff slice to MaxRetries (1) for transient 404,
	// while keeping the full schedule for normal retryable errors (e.g. 503).
	sp := &Super{
		workerRetryWaits: []time.Duration{5 * time.Second, 20 * time.Second, 60 * time.Second},
	}
	if waits := sp.workerRetryWaitsFor(classified); len(waits) != 1 || waits[0] != 5*time.Second {
		t.Fatalf("workerRetryWaitsFor(transient 404) = %v, want [5s]", waits)
	}
	normal503 := classifyWorkerAPIError("API Error: 503 Service Unavailable")
	if waits := sp.workerRetryWaitsFor(normal503); len(waits) != 3 {
		t.Fatalf("workerRetryWaitsFor(503) = %v, want len 3", waits)
	}
}

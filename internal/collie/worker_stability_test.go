package collie

import (
	"testing"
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

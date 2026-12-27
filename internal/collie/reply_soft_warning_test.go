package collie

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReplySoftLengthWarnings(t *testing.T) {
	t.Parallel()

	_, sp := newTestServerEnv(t)

	// Interim at exact threshold (200 CJK runes): no warning, untruncated.
	interim200 := strings.Repeat("字", replyInterimSoftMaxRunes)
	e, warn := sp.ReplyWithInterim(mainThread, interim200, "", nil, false, true)
	if warn != "" {
		t.Fatalf("interim %d runes: unexpected warning %q", replyInterimSoftMaxRunes, warn)
	}
	if e.Text != interim200 || !e.Interim {
		t.Fatalf("interim %d runes: entry mutated or interim=%v", replyInterimSoftMaxRunes, e.Interim)
	}

	// Interim over threshold (201 CJK runes): soft warning returned, body untruncated.
	interim201 := strings.Repeat("字", replyInterimSoftMaxRunes+1)
	e, warn = sp.ReplyWithInterim(mainThread, interim201, "", nil, false, true)
	if !strings.Contains(warn, "interim reply is 201 runes (>200)") || !strings.Contains(warn, "untruncated") {
		t.Fatalf("interim 201 runes: unexpected warning %q", warn)
	}
	if e.Text != interim201 {
		t.Fatalf("interim 201 runes: body was truncated (%d runes)", len([]rune(e.Text)))
	}

	// Final reply at exact threshold (1200 CJK runes): no warning, untruncated.
	final1200 := strings.Repeat("句", replyFinalSoftMaxRunes)
	e, warn = sp.Reply(mainThread, final1200, "", nil, false)
	if warn != "" {
		t.Fatalf("final %d runes: unexpected warning %q", replyFinalSoftMaxRunes, warn)
	}
	if e.Text != final1200 || e.Interim {
		t.Fatalf("final %d runes: entry mutated or interim=%v", replyFinalSoftMaxRunes, e.Interim)
	}

	// Final reply over threshold (1201 CJK runes): soft warning returned, body untruncated.
	final1201 := strings.Repeat("句", replyFinalSoftMaxRunes+1)
	e, warn = sp.Reply(mainThread, final1201, "", nil, false)
	if !strings.Contains(warn, "reply is 1201 runes (>1200)") || !strings.Contains(warn, "untruncated") {
		t.Fatalf("final 1201 runes: unexpected warning %q", warn)
	}
	if e.Text != final1201 {
		t.Fatalf("final 1201 runes: body was truncated (%d runes)", len([]rune(e.Text)))
	}

	// Combined invalid --re + over-length reply: both warnings preserved.
	e, warn = sp.Reply(mainThread, final1201, "nonexistent-id", nil, false)
	if !strings.Contains(warn, "--re nonexistent-id") || !strings.Contains(warn, "reply is 1201 runes (>1200)") {
		t.Fatalf("combined warnings missing parts: %q", warn)
	}
	if e.Text != final1201 {
		t.Fatalf("combined warning case: body was truncated")
	}
}

func TestSuperReplyEndpointSoftWarningNonBlocking(t *testing.T) {
	t.Parallel()

	srv, sp := newTestServerEnv(t)

	longText := strings.Repeat("测", replyFinalSoftMaxRunes+50)
	payload, err := json.Marshal(map[string]any{
		"thread":  mainThread,
		"text":    longText,
		"interim": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/super/reply", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	srv.superReply(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("superReply status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["ok"] != true {
		t.Fatalf("expected ok=true, got %v", resp["ok"])
	}
	warn, _ := resp["warning"].(string)
	if !strings.Contains(warn, "1250 runes (>1200)") {
		t.Fatalf("expected length warning in API response, got %q", warn)
	}
	entryID, _ := resp["entry"].(string)
	if entryID == "" {
		t.Fatalf("expected non-empty entry id in API response")
	}

	sp.mu.Lock()
	var saved string
	for _, entry := range sp.st.Entries {
		if entry.ID == entryID {
			saved = entry.Text
			break
		}
	}
	sp.mu.Unlock()
	if saved != longText {
		t.Fatalf("stored entry text mismatch: got %d runes, want %d runes", len([]rune(saved)), len([]rune(longText)))
	}
}

func TestRouterDocConciseGuidance(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"<=200–300 chars",
		"lead with the takeaway",
		"genuine multi-row comparisons",
		"<details>",
	} {
		if !strings.Contains(routerDoc, want) {
			t.Fatalf("routerDoc missing concise guidance %q", want)
		}
	}
}

func TestReplyFinalSoftWarningSkipsClosedDetailsBody(t *testing.T) {
	t.Parallel()

	_, sp := newTestServerEnv(t)

	// Closed <details> with 2,000-rune hidden body should not trigger the 1200-rune warning.
	folded := "结论摘要。\n<details>\n<summary>展开明细</summary>\n" + strings.Repeat("详", 2000) + "\n</details>\n下一步建议。"
	if got := visibleReplyRunes(folded); got > 50 {
		t.Fatalf("visibleReplyRunes(folded) = %d, want <= 50", got)
	}
	e, warn := sp.Reply(mainThread, folded, "", nil, false)
	if warn != "" || e.Text != folded {
		t.Fatalf("closed <details> should not warn: warn=%q", warn)
	}

	// Nested closed <details> and case-insensitive tags also skip hidden body.
	nested := "总览。\n<DETAILS open><SUMMARY>外层标题</SUMMARY><details><summary>内层</summary>" + strings.Repeat("细", 1800) + "</details></DETAILS>"
	if _, warn := sp.Reply(mainThread, nested, "", nil, false); warn != "" {
		t.Fatalf("nested closed <details> should not warn: %q", warn)
	}

	// Visible <summary> text IS counted towards the 1200-rune threshold.
	longSummary := "结论\n<details><summary>" + strings.Repeat("标", replyFinalSoftMaxRunes+10) + "</summary>短正文</details>"
	if _, warn := sp.Reply(mainThread, longSummary, "", nil, false); !strings.Contains(warn, "(>1200)") {
		t.Fatalf("over-length <summary> should warn, got %q", warn)
	}

	// Unclosed <details> is NOT skipped and still triggers the soft warning.
	unclosed := "结论\n<details><summary>未闭合</summary>" + strings.Repeat("详", replyFinalSoftMaxRunes+10)
	if _, warn := sp.Reply(mainThread, unclosed, "", nil, false); !strings.Contains(warn, "(>1200)") {
		t.Fatalf("unclosed <details> should still warn, got %q", warn)
	}
}

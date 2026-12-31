package collie

import (
	"strings"
	"testing"
)

func TestReplyPreviewAllowlist(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	sp.mu.Lock()
	defer sp.mu.Unlock()

	userEntry := sp.addEntryLocked("user", mainThread, "请部署到预发环境", "", "")
	collieEntry := sp.addEntryLocked("collie", mainThread, "好的，正在处理", "", "")
	evEntry := sp.addEntryLocked("event", mainThread, "watchdog internal event", "wk-1", "info")
	sp.st.Workers["wk-1"] = &Worker{
		Name:        "wk-1",
		Kind:        "codex",
		Task:        "修复登录回调",
		OriginEntry: userEntry.ID,
	}
	sp.st.Workers["wk-ctrl"] = &Worker{
		Name: "wk-ctrl",
		Kind: "codex",
		Task: "watchdog: worker wk-ctrl no progress. Check `collie show wk-ctrl`",
	}
	sp.st.Triggers = append(sp.st.Triggers,
		&Trigger{ID: "t-timer", Source: "timer", Text: "每隔 15 分钟检查 worker:wk-stuck 并执行 collie status"},
		&Trigger{ID: "t-wd", Source: "system", From: "watchdog", Ref: "wk-1", Text: "watchdog: worker wk-1 no visible progress. Inspect with `collie show wk-1`"},
		&Trigger{ID: "t-wd-bare", Source: "system", From: "watchdog", Text: "watchdog: cluster alert"},
		&Trigger{ID: "t-sys", Source: "system", From: "collie", Text: "[system] ROUTER.md changed"},
		&Trigger{ID: "t-wk", Source: "worker", From: "wk-1", Ref: "wk-1", Text: "worker wk-1 finished a turn. Inspect with `collie show wk-1`"},
	)

	// Timer keeps attribution without leaking raw internal prompt.
	qTimer := sp.quoteLocked("t-timer")
	if qTimer == nil || qTimer.Who != "定时" || qTimer.Text != "" || qTimer.line() != "定时" {
		t.Fatalf("timer quote = %+v", qTimer)
	}

	// Internal system, watchdog, and event entries never project display quotes.
	for _, id := range []string{"t-wd", "t-wd-bare", "t-sys", evEntry.ID} {
		if q := sp.quoteLocked(id); q != nil {
			t.Fatalf("quoteLocked(%s) = %+v, want nil", id, q)
		}
	}

	// Worker quote strips control-plane task text, while normal worker quote stays intact.
	if q := sp.quoteLocked("t-wk"); q == nil || q.Text != "修复登录回调" || strings.Contains(q.Text, "collie show") {
		t.Fatalf("worker quote = %+v", q)
	}
	if q := sp.quoteLocked("wk-ctrl"); q == nil || q.Text != "" {
		t.Fatalf("control-plane worker quote leaked task: %+v", q)
	}

	// User and Collie entries remain quotable.
	if q := sp.quoteLocked(userEntry.ID); q == nil || q.Who != "你" || q.Text != "请部署到预发环境" {
		t.Fatalf("user quote = %+v", q)
	}
	if q := sp.quoteLocked(collieEntry.ID); q == nil || q.Who != "Collie" || q.Text != "好的，正在处理" {
		t.Fatalf("collie quote = %+v", q)
	}

	// resolveReplyQuoteLocked rewrites watchdog -> human OriginEntry and suppresses warnings.
	qWD, internal := sp.resolveReplyQuoteLocked("t-wd")
	if !internal || qWD == nil || qWD.Entry != userEntry.ID || qWD.Worker != "wk-1" || qWD.Text != "请部署到预发环境" {
		t.Fatalf("watchdog resolve = (%+v, %v)", qWD, internal)
	}
	if qSys, ok := sp.resolveReplyQuoteLocked("t-sys"); qSys != nil || !ok {
		t.Fatalf("system resolve = (%+v, %v), want (nil, true)", qSys, ok)
	}
	if qUnk, ok := sp.resolveReplyQuoteLocked("t-missing"); qUnk != nil || ok {
		t.Fatalf("unknown resolve = (%+v, %v), want (nil, false)", qUnk, ok)
	}
	sp.mu.Unlock()
	_, warn := sp.replyWithQuote(mainThread, "收到", "t-sys", "", nil, false, false)
	sp.mu.Lock()
	if warn != "" {
		t.Fatalf("expected no unknown --re warning for internal system trigger, got %q", warn)
	}

	// userQuoteOrNil drops control-plane prompts.
	for _, raw := range []string{
		"watchdog: stuck worker",
		"[collie] 1 new event",
		"Check `collie show wk-1`",
	} {
		if q := userQuoteOrNil(raw); q != nil {
			t.Fatalf("userQuoteOrNil(%q) leaked %+v", raw, q)
		}
	}
	if q := userQuoteOrNil("继续处理这个 PR"); q == nil || q.Text != "继续处理这个 PR" {
		t.Fatalf("valid userQuoteOrNil = %+v", q)
	}
}

package collie

import (
	"strings"
	"testing"
)

func TestNativeStopEvidence(t *testing.T) {
	const ctx = `■ {"error":{"code":"InvalidParameter","message":"Your input exceeds the context window of this model."}}`
	for _, tc := range []struct{ kind, line, want string }{
		{"agy", "Login reached its time limit · Please run /login", "重新登录"},
		{"codex", "⚠ Your session has expired", "重新登录"},
		{"codex", ctx, "context window"},
		{"codex", "■ Your input exceeds the context window of this model.\n›\n? for shortcuts", "context window"},
		{"codex", "Error: Exceeded retry limit", "retry limit"},
		{"codex", "■ exceeded retry limit, last status: 429 Too Many Requests", "429"},
		{"agy", ctx, ""}, {"codex", "› Please explain Login reached its time limit", ""},
		{"codex", "• Your session has expired", ""}, {"codex", "└ Login reached its time limit", ""},
		{"codex", ctx + "\n• Finished updating the tests.", ""},
	} {
		got := nativeScreenStop(tc.kind, tc.line)
		if (tc.want == "" && got != "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s %q => %q, want %q", tc.kind, tc.line, got, tc.want)
		}
	}
}

func TestCodexStartupStopsAtLoginExpiry(t *testing.T) {
	_, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{{name: routerName, paneID: "w:p", kind: "codex", status: "idle", session: "fresh", screen: "■ Login timed out"}})
	err := sp.waitCodexSession(t.Context(), "w:p")
	if err == nil || !strings.Contains(err.Error(), "重新登录 codex") || len(mock.prompts) != 0 {
		t.Fatalf("startup error = %v, prompt count = %d", err, len(mock.prompts))
	}
}

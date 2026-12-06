package collie

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestCodexRolloutStopBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	const retry = `{"timestamp":"2026-12-05T01:00:00Z","type":"event_msg","payload":{"type":"error","turn_id":"owned","message":"exceeded retry limit, last status: 429 Too Many Requests"}}`
	const start = `{"timestamp":"2026-12-05T01:00:01Z","type":"event_msg","payload":{"type":"task_started","turn_id":"current"}}`
	const limit = `{"timestamp":"2026-12-05T01:00:02Z","type":"event_msg","payload":{"type":"error","turn_id":"current","codex_error_info":"contextWindowExceeded"}}`
	const prose = `{"timestamp":"2026-12-05T01:00:03Z","type":"response_item","payload":{"type":"message","role":"assistant","message":"Your input exceeds the context window"}}`
	const stale = `{"timestamp":"2026-12-05T01:00:04Z","type":"event_msg","payload":{"type":"error","turn_id":"owned","message":"exceeded retry limit"}}`
	at, _ := time.Parse(time.RFC3339, "2026-12-05T01:00:00Z")
	for _, tc := range []struct {
		name, body string
		since      time.Time
		want       string
	}{
		{"retry", retry + "\n", at, "429"},
		{"partial record", retry, at, ""},
		{"previous turn", retry + "\n", at.Add(time.Second), ""},
		{"new turn", retry + "\n" + start + "\n", at, ""},
		{"structured limit", start + "\n" + limit + "\n", at, "context window exceeded"},
		{"later prose", start + "\n" + limit + "\n" + prose + "\n", at, ""},
		{"foreign turn", start + "\n" + stale + "\n", at, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if got := codexRolloutStop(path, tc.since); tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Fatalf("stop = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestCodexStartupStopsAtLoginExpiry(t *testing.T) {
	_, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{{name: routerName, paneID: "w:p", kind: "codex", status: "idle", session: "fresh", screen: "■ Login timed out"}})
	err := sp.waitCodexSession(t.Context(), "w:p")
	if err == nil || !strings.Contains(err.Error(), "重新登录 codex") || len(mock.prompts) != 0 {
		t.Fatalf("startup error = %v, prompt count = %d", err, len(mock.prompts))
	}
}

func TestNativeStopRequiresMatchingSession(t *testing.T) {
	const stop = "■ exceeded retry limit, last status: 429 Too Many Requests"
	_, sp, _ := newMockHerdrEnv(t, []mockHerdrPane{{name: "worker", paneID: "w:p", kind: "codex", session: "active", screen: stop}})
	w := &Worker{Name: "worker", PaneID: "w:p", Kind: "codex", Session: "other"}
	if got := sp.detectWorkerAPIError(context.Background(), w, stop); got.Message != "" {
		t.Fatalf("foreign failure: %+v", got)
	}
	w.Session = "active"
	if got := sp.detectWorkerAPIError(context.Background(), w, stop); got.Message == "" || got.Retryable {
		t.Fatalf("owned stop: %+v", got)
	}
}

func TestNativeStopOnFastIdleToDone(t *testing.T) {
	const stop = "■ exceeded retry limit, last status: 429 Too Many Requests"
	_, sp, _ := newMockHerdrEnv(t, []mockHerdrPane{{name: "fast", paneID: "w:p", wsID: "w", kind: "codex", session: "owned", status: "done", screen: stop}})
	w := &Worker{Name: "fast", PaneID: "w:p", WorkspaceID: "w", Kind: "codex", Session: "owned", Status: "idle", CreatedAt: time.Now()}
	sp.st.Workers[w.Name] = w
	sp.tick(context.Background())
	if w.Status != "error" || w.RetryCount != 0 {
		t.Fatalf("fast transition: %s %s", w.Status, w.LastError)
	}
}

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
	const failure = `{"timestamp":"2026-12-05T01:00:00Z","type":"event_msg","payload":{"type":"error","message":"exceeded retry limit, last status: 429 Too Many Requests"}}`
	at, _ := time.Parse(time.RFC3339, "2026-12-05T01:00:00Z")
	for _, tc := range []struct {
		suffix string
		since  time.Time
		want   bool
	}{
		{"", at, true}, {"", at.Add(time.Second), false},
		{"\n" + `{"timestamp":"2026-12-05T01:00:01Z","type":"event_msg","payload":{"type":"task_started"}}`, at, false},
	} {
		if err := os.WriteFile(path, []byte(failure+tc.suffix), 0600); err != nil {
			t.Fatal(err)
		}
		if got := codexRolloutStop(path, tc.since); (got != "") != tc.want {
			t.Fatalf("stop = %q; want match %v", got, tc.want)
		}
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

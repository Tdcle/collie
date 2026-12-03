package collie

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSessionGuardWindowsPathNormalizationAndClaims(t *testing.T) {
	p1 := `C:\Users\26422\Documents\ChatGPT\Collie\transcript.jsonl`
	p2 := `c:/users/26422/documents/chatgpt/collie/transcript.jsonl`
	p3 := `\\?\C:\Users\26422\Documents\ChatGPT\Collie\transcript.jsonl`

	if normGuardPath(p1) != normGuardPath(p2) {
		t.Fatalf("normGuardPath mismatch: %q vs %q", normGuardPath(p1), normGuardPath(p2))
	}
	if normGuardPath(p1) != normGuardPath(p3) {
		t.Fatalf("normGuardPath extended prefix mismatch: %q vs %q", normGuardPath(p1), normGuardPath(p3))
	}

	claimed.Lock()
	prev := claimed.m
	claimed.m = map[string]string{p1: "w1:p1"}
	defer func() {
		claimed.Lock()
		claimed.m = prev
		claimed.Unlock()
	}()
	if !isPathClaimedByOtherLocked(p2, "w2:p1") {
		t.Fatalf("expected p2 (case/slash variant of p1) to be claimed by w1:p1")
	}
	if isPathClaimedByOtherLocked(p2, "w1:p1") {
		t.Fatalf("expected owner w1:p1 not to be blocked by its own claim")
	}
	claimed.Unlock()
}

func TestSessionGuardBindingAndCrossNodeExclusion(t *testing.T) {
	t.Parallel()
	srv, sp, _ := newMockHerdrEnv(t, nil)

	if got := explicitSessionArg("claude", []string{"--session-id", "sid-claude-1"}); got != "sid-claude-1" {
		t.Fatalf("claude explicitSessionArg = %q", got)
	}
	if got := explicitSessionArg("codex", []string{"resume", "sid-codex-1"}); got != "sid-codex-1" {
		t.Fatalf("codex explicitSessionArg = %q", got)
	}
	if got := explicitSessionArg("agy", []string{"--conversation=sid-agy-1"}); got != "sid-agy-1" {
		t.Fatalf("agy explicitSessionArg = %q", got)
	}

	// Push nodePaneContext through NodeRoutes POST /api/node/pane-context.
	payload := nodePaneContext{
		PaneID:          "w1:p1",
		Name:            "wk-a",
		Kind:            "agy",
		Cwd:             `C:\Users\26422\Documents\Collie`,
		ExplicitSession: "conv-aaaa-1111-2222-3333",
		MarkStarted:     true,
		ExcludeSessions: []string{"agy:conv-bbbb-4444-5555-6666"},
	}
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/api/node/pane-context", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	srv.NodeRoutes().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("POST /api/node/pane-context = %d %s", rec.Code, rec.Body.String())
	}

	if got := srv.boundSessionFor("agy", "w1:p1"); got != "conv-aaaa-1111-2222-3333" {
		t.Fatalf("boundSessionFor(w1:p1) = %q, want conv-aaaa-1111-2222-3333", got)
	}
	excl := srv.collectExcludedSessions("agy", "w2:p1")
	if !excl["conv-aaaa-1111-2222-3333"] || !excl["conv-bbbb-4444-5555-6666"] {
		t.Fatalf("collectExcludedSessions(w2:p1) missing expected entries: %+v", excl)
	}

	// sessionOwnedByOtherWorkerLocked catches sibling worker ownership.
	sp.mu.Lock()
	sp.st.Workers["wk-1"] = &Worker{Name: "wk-1", Kind: "agy", Session: "conv-aaaa-1111-2222-3333"}
	if !sp.sessionOwnedByOtherWorkerLocked("", "agy", "conv-aaaa-1111-2222-3333", "wk-2") {
		sp.mu.Unlock()
		t.Fatalf("expected sessionOwnedByOtherWorkerLocked=true for wk-2")
	}
	if sp.sessionOwnedByOtherWorkerLocked("", "agy", "conv-aaaa-1111-2222-3333", "wk-1") {
		sp.mu.Unlock()
		t.Fatalf("expected sessionOwnedByOtherWorkerLocked=false for self wk-1")
	}
	sp.mu.Unlock()
}

func TestSuperStopPostReportDrainsAgyReplyWithoutEscTruncation(t *testing.T) {
	t.Parallel()
	convID := "12345678-1234-1234-1234-1234567890ab"

	t.Run("drains until agy PLANNER_RESPONSE settles without sending Esc", func(t *testing.T) {
		srv, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
			{name: "wk-agy", paneID: "w1:p1", wsID: "w1", kind: "agy", status: "working", cwd: `C:\Users\dev\repo`, session: convID, screen: "Streaming..."},
		})
		logsDir := filepath.Join(srv.home, ".gemini", "antigravity-cli", "brain", convID, ".system_generated", "logs")
		if err := os.MkdirAll(logsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		fullPath := filepath.Join(logsDir, "transcript_full.jsonl")
		if err := os.WriteFile(fullPath, []byte(`{"type":"PLANNER_RESPONSE","status":"RUNNING","created_at":"`+time.Now().UTC().Format(time.RFC3339Nano)+`"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		stopDrainTimingsMu.Lock()
		stopDrainTimingsOverride[sp] = stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     2 * time.Second,
			poll:        15 * time.Millisecond,
			idleSettle:  40 * time.Millisecond,
			escSettle:   10 * time.Millisecond,
		}
		stopDrainTimingsMu.Unlock()
		t.Cleanup(func() {
			stopDrainTimingsMu.Lock()
			delete(stopDrainTimingsOverride, sp)
			stopDrainTimingsMu.Unlock()
		})

		sp.mu.Lock()
		sp.st.Workers["wk-agy"] = &Worker{
			Name: "wk-agy", Kind: "agy", Cwd: `C:\Users\dev\repo`, Thread: mainThread,
			PaneID: "w1:p1", WorkspaceID: "w1", Session: convID,
			Status: "working", ReportAt: time.Now(),
		}
		sp.mu.Unlock()

		// Simulate agy finishing its closing reply 60ms later.
		go func() {
			time.Sleep(60 * time.Millisecond)
			_ = os.WriteFile(fullPath, []byte(`{"type":"PLANNER_RESPONSE","status":"DONE","created_at":"`+time.Now().UTC().Format(time.RFC3339Nano)+`"}`+"\n"), 0o644)
			mock.setPane("wk-agy", "done", "❯ ")
		}()

		body, _ := json.Marshal(map[string]any{"worker": "wk-agy"})
		req := httptest.NewRequest("POST", "/api/super/stop", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.superStop(rec, req)
		if rec.Code != 200 {
			t.Fatalf("superStop = %d %s", rec.Code, rec.Body.String())
		}

		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.sentKeys) != 0 {
			t.Fatalf("expected 0 Esc send_keys after clean agy drain, got %+v", mock.sentKeys)
		}
		if len(mock.closedWS) != 1 || mock.closedWS[0] != "w1" {
			t.Fatalf("expected workspace w1 closed, got %v", mock.closedWS)
		}
	})

	t.Run("force=true skips drain and sends Esc immediately", func(t *testing.T) {
		srv, sp, mock := newMockHerdrEnv(t, []mockHerdrPane{
			{name: "wk-force", paneID: "w2:p1", wsID: "w2", kind: "agy", status: "working", cwd: `C:\Users\dev\repo`, session: convID, screen: "Streaming..."},
		})
		stopDrainTimingsMu.Lock()
		stopDrainTimingsOverride[sp] = stopDrainTimings{
			freshWindow: 90 * time.Second,
			maxWait:     2 * time.Second,
			poll:        15 * time.Millisecond,
			idleSettle:  40 * time.Millisecond,
			escSettle:   5 * time.Millisecond,
		}
		stopDrainTimingsMu.Unlock()
		t.Cleanup(func() {
			stopDrainTimingsMu.Lock()
			delete(stopDrainTimingsOverride, sp)
			stopDrainTimingsMu.Unlock()
		})

		sp.mu.Lock()
		sp.st.Workers["wk-force"] = &Worker{
			Name: "wk-force", Kind: "agy", Cwd: `C:\Users\dev\repo`, Thread: mainThread,
			PaneID: "w2:p1", WorkspaceID: "w2", Session: convID,
			Status: "working", ReportAt: time.Now(),
		}
		sp.mu.Unlock()

		body, _ := json.Marshal(map[string]any{"worker": "wk-force", "force": true})
		req := httptest.NewRequest("POST", "/api/super/stop", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.superStop(rec, req)
		if rec.Code != 200 {
			t.Fatalf("superStop force = %d %s", rec.Code, rec.Body.String())
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.sentKeys) != 1 {
			t.Fatalf("expected 1 Esc send_keys on force=true, got %+v", mock.sentKeys)
		}
	})
}

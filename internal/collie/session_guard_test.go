package collie

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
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

	resetClaimedSnapshotTest(t)
	claimTranscript(p1, "w1:p1")
	if !takeClaimedSnapshot("w2:p1", nil).isClaimedByOther(p2) {
		t.Fatal("expected a case/slash variant to be claimed")
	}
	if takeClaimedSnapshot("w1:p1", nil).isClaimedByOther(p2) {
		t.Fatal("owner blocked by its own claim")
	}
	claimTranscript(p3, "w1:p1")
	if got := claimedOwners(); len(got) != 1 || got[p3] != "w1:p1" {
		t.Fatalf("expected just the latest spelling, got %v", got)
	}
}

func TestClaimPredicateRunsUnlockedAndRechecksOwnership(t *testing.T) {
	resetClaimedSnapshotTest(t)
	claimTranscript("old", "pane")
	calls := 0
	match := func(string) bool {
		if !claimed.TryLock() {
			t.Fatal("claimed lock held during path check")
		}
		claimed.Unlock()
		calls++
		if calls == 1 {
			claimTranscript("first", "other")
		}
		return false
	}
	got := claimBestCandidate("pane", match, []string{"first", "second"}, nil)
	if calls < 2 || got != "second" || claimedOwners()["first"] != "other" {
		t.Fatalf("stale snapshot committed: calls=%d, got=%q, claims=%v", calls, got, claimedOwners())
	}
}

func TestSessionGuardBindingAndCrossNodeExclusion(t *testing.T) {
	t.Parallel()
	srv, sp := newTestServerEnv(t)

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

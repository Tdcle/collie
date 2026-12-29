package collie

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupHandoverTestEnv(t *testing.T, usage ctxUsage, now time.Time) (*runtimeFixture, *int) {
	t.Helper()
	f := newRuntimeFixture(t)
	f.sp.snapshotHistoryFn = skipDreamHistory
	f.sp.nowFn = func() time.Time { return now }
	f.sp.st.Settings.RouterMachine = "win"
	f.sp.st.Settings.RouterKind = "codex"
	f.sp.routerLaunchAt = now.Add(-10 * time.Minute)
	f.sp.routerEngine = &routerEngineState{
		HandleID:  "h-router",
		Epoch:     1,
		Machine:   "win",
		Driver:    "codex",
		Kind:      "codex",
		SessionID: "sess-1",
		Status:    "idle",
		LastUsage: usage,
	}
	sendCalls := 0
	f.tunnel.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, enginePath+"send"):
			sendCalls++
			writeJSON(w, 200, TurnRef{SessionRef: SessionRef{HandleID: "h-router", Epoch: 1}, TurnID: "turn-handover"})
		case strings.HasPrefix(r.URL.Path, enginePath+"close"):
			writeJSON(w, 200, map[string]any{"ok": true})
		case r.URL.Path == "/api/router/sync":
			writeJSON(w, 200, map[string]any{"dir": "/tmp/router", "files": []any{}})
		default:
			writeJSON(w, 200, map[string]any{"ok": true})
		}
	})
	return f, &sendCalls
}

func TestHandoverHardThresholdPreemptsQueued(t *testing.T) {
	baseNow := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	// 1. Soft threshold (65%) with queued events waits until idle+empty queue.
	f65, sends65 := setupHandoverTestEnv(t, ctxUsage{Used: 65000, Window: 100000}, baseNow)
	live := map[string]liveAgent{
		routerName: {Kind: "codex", Pane: "p1@win", Session: "sess-1", Status: "idle"},
	}
	f65.sp.mu.Lock()
	preempt65 := f65.sp.shouldPreemptForHardHandoverLocked(live[routerName], ctxUsage{Used: 65000, Window: 100000})
	f65.sp.mu.Unlock()
	if preempt65 {
		t.Fatal("65% usage should not preempt queued delivery")
	}
	f65.sp.checkHandover(context.Background(), live, true)
	if f65.sp.handingOver() || *sends65 != 0 {
		t.Fatalf("65%% with queued events should not start handover: handingOver=%v sends=%d", f65.sp.handingOver(), *sends65)
	}

	// 2. Hard threshold (78%) with queued events preempts delivery and triggers handover immediately.
	f78, sends78 := setupHandoverTestEnv(t, ctxUsage{Used: 78000, Window: 100000}, baseNow)
	f78.sp.mu.Lock()
	preempt78 := f78.sp.shouldPreemptForHardHandoverLocked(live[routerName], ctxUsage{Used: 78000, Window: 100000})
	f78.sp.mu.Unlock()
	if !preempt78 {
		t.Fatal("78% usage should preempt queued delivery for hard handover")
	}
	f78.sp.checkHandover(context.Background(), live, true)
	if !f78.sp.handingOver() || *sends78 != 1 {
		t.Fatalf("78%% with queued events should start handover immediately: handingOver=%v sends=%d", f78.sp.handingOver(), *sends78)
	}
	f78.sp.mu.Lock()
	h := f78.sp.handover
	lastEntry := f78.sp.st.Entries[len(f78.sp.st.Entries)-1]
	f78.sp.mu.Unlock()
	if h == nil || !h.hard || h.pct != 78 {
		t.Fatalf("unexpected handover state: %+v", h)
	}
	if !strings.Contains(lastEntry.Text, "硬水位") {
		t.Fatalf("expected hard-watermark notice, got %q", lastEntry.Text)
	}

	// 3. Rotation disabled (RotatePct < 0) disables both soft and hard watermarks.
	fOff, sendsOff := setupHandoverTestEnv(t, ctxUsage{Used: 95000, Window: 100000}, baseNow)
	fOff.sp.st.Settings.RotatePct = -1
	fOff.sp.checkHandover(context.Background(), live, true)
	if fOff.sp.handingOver() || *sendsOff != 0 {
		t.Fatalf("disabled rotation should not trigger handover at 95%%")
	}

	// 4. Custom soft RotatePct > 78 raises hard threshold to match soft RotatePct.
	if got := hardRotateAt(85); got != 85 {
		t.Fatalf("hardRotateAt(85) = %d, want 85", got)
	}
	if got := hardRotateAt(60); got != 78 {
		t.Fatalf("hardRotateAt(60) = %d, want 78", got)
	}
}

func TestHandoverTimeoutWithoutMemoryFlushWarns(t *testing.T) {
	now := time.Now().UTC()
	f, _ := setupHandoverTestEnv(t, ctxUsage{Used: 80000, Window: 100000}, now)
	f.sp.nowFn = func() time.Time { return now }

	memDir := filepath.Join(f.sp.routerDir(), "memory")
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		t.Fatal(err)
	}
	instPath := filepath.Join(memDir, "instructions.md")
	if err := os.WriteFile(instPath, []byte("keep rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := now.Add(-1 * time.Hour)
	if err := os.Chtimes(instPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	live := map[string]liveAgent{
		routerName: {Kind: "codex", Pane: "p1@win", Session: "sess-1", Status: "idle"},
	}
	// Initiate handover at t=0.
	f.sp.checkHandover(context.Background(), live, true)
	if !f.sp.handingOver() {
		t.Fatal("expected handover to start")
	}

	// Even if hub writes messages.md during handover, it must NOT count as router memory flush.
	msgPath := filepath.Join(memDir, "messages.md")
	if err := os.WriteFile(msgPath, []byte("hub summary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	msgTime := now.Add(2 * time.Minute)
	if err := os.Chtimes(msgPath, msgTime, msgTime); err != nil {
		t.Fatal(err)
	}

	// Advance past 5-minute timeout while router stays working (never finishes flush).
	now = now.Add(6 * time.Minute)
	liveWorking := map[string]liveAgent{
		routerName: {Kind: "codex", Pane: "p1@win", Session: "sess-1", Status: "working"},
	}
	f.sp.checkHandover(context.Background(), liveWorking, false)
	if f.sp.handingOver() {
		t.Fatal("expected handover to finish after 5m timeout")
	}

	f.sp.mu.Lock()
	last := f.sp.st.Entries[len(f.sp.st.Entries)-1]
	f.sp.mu.Unlock()
	if last.Tone != "error" || !strings.Contains(last.Text, "未检测到 memory/ 落盘更新") {
		raw, _ := json.Marshal(last)
		t.Fatalf("expected unflushed timeout warning entry, got %s", raw)
	}
}

func TestHandoverTimeoutWithMemoryUpdateSkipsFalseWarning(t *testing.T) {
	now := time.Now().UTC()
	f, _ := setupHandoverTestEnv(t, ctxUsage{Used: 80000, Window: 100000}, now)
	f.sp.nowFn = func() time.Time { return now }

	memDir := filepath.Join(f.sp.routerDir(), "memory", "notes")
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(memDir, "index.md")
	if err := os.WriteFile(notePath, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := now.Add(-1 * time.Hour)
	if err := os.Chtimes(notePath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	live := map[string]liveAgent{
		routerName: {Kind: "codex", Pane: "p1@win", Session: "sess-1", Status: "idle"},
	}
	f.sp.checkHandover(context.Background(), live, true)
	if !f.sp.handingOver() {
		t.Fatal("expected handover to start")
	}

	// Router actually updated memory/notes/index.md before timeout.
	if err := os.WriteFile(notePath, []byte("updated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	updTime := now.Add(2 * time.Minute)
	if err := os.Chtimes(notePath, updTime, updTime); err != nil {
		t.Fatal(err)
	}

	now = now.Add(6 * time.Minute)
	liveWorking := map[string]liveAgent{
		routerName: {Kind: "codex", Pane: "p1@win", Session: "sess-1", Status: "working"},
	}
	f.sp.checkHandover(context.Background(), liveWorking, false)

	f.sp.mu.Lock()
	last := f.sp.st.Entries[len(f.sp.st.Entries)-1]
	f.sp.mu.Unlock()
	if last.Tone != "info" || !strings.Contains(last.Text, "记忆已交接") {
		t.Fatalf("expected normal info handover entry when memory/ was updated, got tone=%q text=%q", last.Tone, last.Text)
	}
}

package collie

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

type fakeKeepAwakeBackend struct {
	mu       sync.Mutex
	acquires int
	releases int
	held     bool
}

func (f *fakeKeepAwakeBackend) Acquire() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquires++
	f.held = true
	return nil
}

func (f *fakeKeepAwakeBackend) Release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases++
	f.held = false
}

func TestKeepAwakeGraceAndWorkerStates(t *testing.T) {
	// Only running/working/starting/LaunchPending workers without pending approval hold keep-awake.
	if hasActiveKeepAwakeWorkers(map[string]*Worker{
		"idle":     {Name: "idle", Status: "idle"},
		"waiting":  {Name: "waiting", Status: "waiting"},
		"approval": {Name: "approval", Status: "running", ApprovalID: "req-1"},
		"ended":    {Name: "ended", Status: "running", Ended: true},
		"stopped":  {Name: "stopped", Status: "starting", Stopped: true},
	}) {
		t.Fatal("expected idle/approval/ended/stopped workers NOT to hold keep-awake")
	}
	for _, w := range []*Worker{
		{Name: "r", Status: "running"},
		{Name: "s", Status: "starting"},
		{Name: "l", Status: "waiting", LaunchPending: true},
	} {
		if !hasActiveKeepAwakeWorkers(map[string]*Worker{w.Name: w}) {
			t.Fatalf("expected worker %+v to hold keep-awake", w)
		}
	}

	// Verify 60s grace semantics (using 60ms in unit test).
	b := &fakeKeepAwakeBackend{}
	ka := newKeepAwakeController(60*time.Millisecond, b)
	defer ka.Close()

	ka.Sync(true)
	if !ka.Held() || b.acquires != 1 || b.releases != 0 {
		t.Fatalf("expected held after Sync(true), got held=%v acq=%d rel=%d", ka.Held(), b.acquires, b.releases)
	}

	// Transition to inactive: must still be held during grace window.
	ka.Sync(false)
	time.Sleep(20 * time.Millisecond)
	if !ka.Held() {
		t.Fatal("expected keep-awake to stay held during grace period")
	}

	// Re-activating cancels pending release.
	ka.Sync(true)
	time.Sleep(60 * time.Millisecond)
	if !ka.Held() || b.releases != 0 {
		t.Fatalf("expected re-activation to cancel release, held=%v rel=%d", ka.Held(), b.releases)
	}

	// Deactivate and let grace window expire.
	ka.Sync(false)
	deadline := time.Now().Add(500 * time.Millisecond)
	for ka.Held() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ka.Held() || b.releases != 1 {
		t.Fatalf("expected release after grace period, held=%v rel=%d", ka.Held(), b.releases)
	}

	// Close immediately releases even if active.
	ka.Sync(true)
	if !ka.Held() {
		t.Fatal("expected held before Close")
	}
	ka.Close()
	if ka.Held() || b.releases != 2 {
		t.Fatalf("expected immediate release on Close, held=%v rel=%d", ka.Held(), b.releases)
	}
}

func TestProcessLedgerSweepExactMatchOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "process_ledger.json")

	liveStartTimes := map[int]uint64{
		100: 1000, // current selfPID
		200: 2000, // live other owner
		201: 2001, // child of live other owner -> MUST NOT KILL
		301: 3001, // orphan of dead owner (300) with matching starttime -> MUST KILL
		401: 9999, // PID 401 recycled (recorded starttime 4001 != 9999) -> MUST NOT KILL
		501: 5001, // from different boot_id -> MUST NOT KILL
	}
	var killed []int
	l := &ProcessLedger{
		path:       path,
		selfPID:    100,
		readBootID: func() string { return "boot-A" },
		readStartTime: func(pid int) (uint64, bool) {
			v, ok := liveStartTimes[pid]
			return v, ok
		},
		killProc: func(pid int) {
			killed = append(killed, pid)
		},
	}

	seed := []ProcessLedgerEntry{
		{OwnerPID: 200, OwnerStartTime: 2000, BootID: "boot-A", PID: 201, StartTime: 2001, Command: "codex"},
		{OwnerPID: 300, OwnerStartTime: 3000, BootID: "boot-A", PID: 301, StartTime: 3001, Command: "agy"},
		{OwnerPID: 400, OwnerStartTime: 4000, BootID: "boot-A", PID: 401, StartTime: 4001, Command: "pi"},
		{OwnerPID: 500, OwnerStartTime: 5000, BootID: "boot-OLD", PID: 501, StartTime: 5001, Command: "codex"},
	}
	if err := l.saveLocked(seed); err != nil {
		t.Fatal(err)
	}

	swept := l.SweepOrphans()
	if swept != 1 || len(killed) != 1 || killed[0] != 301 {
		t.Fatalf("expected only PID 301 killed, got swept=%d killed=%v", swept, killed)
	}

	// Verify Record + Remove round-trip.
	liveStartTimes[101] = 1001
	l.Record(101, "codex")
	entries := l.loadLocked()
	found := false
	for _, e := range entries {
		if e.PID == 101 && e.BootID == "boot-A" && e.StartTime == 1001 && e.OwnerPID == 100 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected recorded entry for PID 101, got %+v", entries)
	}
	l.Remove(101)
	for _, e := range l.loadLocked() {
		if e.PID == 101 {
			t.Fatal("expected PID 101 removed")
		}
	}

	// On Linux, also verify real /proc/self/stat starttime & boot_id parsing.
	if runtime.GOOS == "linux" {
		if readHostBootID() == "" {
			t.Fatal("expected non-empty /proc/sys/kernel/random/boot_id on Linux")
		}
		if st, ok := readProcStartTime(l.selfPID); ok {
			_ = st
		}
		if st, ok := parseProcStatStartTime("1234 (my (weird) proc) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 424242 20"); !ok || st != 424242 {
			t.Fatalf("parseProcStatStartTime failed: got (%d, %v)", st, ok)
		}
	}
}

func TestClassifyOOMAndPayloadTooLarge(t *testing.T) {
	oomCases := []struct {
		code, msg string
	}{
		{"transport_closed", "EOF: exit status 137"},
		{"engine_exited", "process terminated: exit code 137"},
		{"turn_failed", "fatal error: out of memory"},
		{"transport_closed", "signal: killed (OOM)"},
		{"oom_killed", "killed"},
	}
	for _, tc := range oomCases {
		if got := classifyEngineFailure(tc.code, tc.msg); got != FailureOOMKilled {
			t.Fatalf("classifyEngineFailure(%q, %q) = %q, want %q", tc.code, tc.msg, got, FailureOOMKilled)
		}
	}

	p413Cases := []struct {
		code, msg string
	}{
		{"turn_failed", "HTTP 413 Payload Too Large"},
		{"turn_failed", "API error: status 413 Request Entity Too Large"},
		{"turn_failed", "error 413: content too large"},
		{"payload_too_large", "request rejected"},
	}
	for _, tc := range p413Cases {
		if got := classifyEngineFailure(tc.code, tc.msg); got != FailurePayloadTooLarge {
			t.Fatalf("classifyEngineFailure(%q, %q) = %q, want %q", tc.code, tc.msg, got, FailurePayloadTooLarge)
		}
	}

	inc := turnIncident(&TurnCompleted{Status: "failed", Error: json.RawMessage(`{"message":"HTTP 413 Payload Too Large"}`)})
	if inc.Category != FailurePayloadTooLarge {
		t.Fatalf("turnIncident category = %q, want %q", inc.Category, FailurePayloadTooLarge)
	}
}

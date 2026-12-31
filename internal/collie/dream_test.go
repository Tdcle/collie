package collie

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func skipDreamHistory(context.Context, string) bool { return false }

func TestDreamCatchUpBackoffAndOfflineDeferral(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{fleet: newFleet("hub", dir), home: dir}
	sp := openTestSuper(t, srv, dir)
	sp.snapshotHistoryFn = skipDreamHistory
	srv.sup = sp

	loc := time.Local
	sp.mu.Lock()
	sp.st.Settings.DreamAt = "04:00"
	sp.st.Settings.RouterMachine = "mac1"
	sp.st.Settings.RouterKind = "codex"
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID:   "e1",
		Role: "user",
		Text: "帮我检查一下服务",
		At:   time.Date(2026, 11, 22, 23, 0, 0, 0, loc),
	})
	sp.mu.Unlock()

	// Last dream was yesterday morning at 04:01.
	sp.setLastDream(time.Date(2026, 11, 22, 4, 1, 0, 0, loc))

	// 1. Morning catch-up: at 09:30 on Nov 23 (laptop was asleep at 04:00),
	//    dueDreamSlot still returns today's 04:00 slot, while nextDream for UI
	//    cleanly points to tomorrow 04:00.
	morning := time.Date(2026, 11, 23, 9, 30, 0, 0, loc)
	sp.nowFn = func() time.Time { return morning }
	wantSlot := time.Date(2026, 11, 23, 4, 0, 0, 0, loc)
	if got := sp.dueDreamSlot(morning); !got.Equal(wantSlot) {
		t.Fatalf("expected morning catch-up slot %v, got %v", wantSlot, got)
	}
	wantNextUI := time.Date(2026, 11, 24, 4, 0, 0, 0, loc)
	if got := sp.nextDream(morning); !got.Equal(wantNextUI) {
		t.Fatalf("expected UI nextDream %v, got %v", wantNextUI, got)
	}

	// 2. Offline RouterMachine ("mac1") at checkDream time: must quietly defer
	//    with zero error entries and sp.dream == nil!
	srv.fleet.mu.Lock()
	srv.fleet.remote["mac1"] = &Machine{ID: "mac1", Name: "Mac", Online: false, Agents: []string{"codex"}}
	srv.fleet.mu.Unlock()
	entriesBefore := len(sp.st.Entries)
	sp.checkDream(context.Background(), map[string]liveAgent{}, false)
	if sp.dreaming() || len(sp.st.Entries) != entriesBefore {
		t.Fatalf("expected quiet deferral while RouterMachine is offline, dreaming=%v entries=%d", sp.dreaming(), len(sp.st.Entries))
	}

	// 3. Failure backoff & journal verification:
	//    A hung/crashed dream without a journal file must NOT advance lastDream
	//    and must engage retry backoff (preventing 3ms crash-loop retries).
	dAt := morning
	sp.finishDream(context.Background(), &dreamRun{at: dAt, reason: "nightly"})
	if got := sp.lastDream(); !got.Before(wantSlot) {
		t.Fatalf("failed dream advanced lastDream to %v", got)
	}
	sp.mu.Lock()
	if sp.dreamFailures != 1 || sp.dreamFailAt.IsZero() {
		sp.mu.Unlock()
		t.Fatalf("expected dreamFailures=1 and non-zero dreamFailAt, got failures=%d at=%v", sp.dreamFailures, sp.dreamFailAt)
	}
	sp.mu.Unlock()
	if b := dreamRetryBackoff(1); b != 5*time.Minute {
		t.Fatalf("expected 5m backoff after 1st failure, got %v", b)
	}
	if b := dreamRetryBackoff(2); b != 20*time.Minute {
		t.Fatalf("expected 20m backoff after 2nd failure, got %v", b)
	}

	// 4. When journal file DOES exist on exit (with skill suggestions), finishDream marks ok=true,
	//    resets failure counter, and attaches one-tap --opt choices to skill/fix messages.
	os.MkdirAll(filepath.Join(sp.routerDir(), "dreams"), 0o700)
	jPath := filepath.Join(sp.routerDir(), "dreams", journalName(dAt)+".md")
	if err := os.WriteFile(jPath, []byte("精简了常驻指令并归档旧任务。\n可做成 skill：侧栏续派排查\n可改进 skill：collie-resume-sidebar（补充话题检查）\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.finishDream(context.Background(), &dreamRun{at: dAt, reason: "nightly"})
	if data, err := os.ReadFile(jPath); err != nil || !strings.Contains(string(data), "Memory volume: up-front") {
		t.Fatalf("missing journal audit: %q, %v", data, err)
	}
	sp.mu.Lock()
	failsAfter := sp.dreamFailures
	var wakeEntry, skillEntry, fixEntry *Entry
	for _, e := range sp.st.Entries {
		switch {
		case e.Text == "Collie 醒了。整理记忆：精简了常驻指令并归档旧任务。":
			wakeEntry = e
		case len(e.Options) == 3 && e.Options[0] == "做成个人 skill":
			skillEntry = e
		case len(e.Options) == 2 && e.Options[0] == "派人去修":
			fixEntry = e
		}
	}
	sp.mu.Unlock()
	if failsAfter != 0 {
		t.Fatalf("expected dreamFailures reset to 0 after ok dream, got %d", failsAfter)
	}
	if wakeEntry == nil {
		t.Fatalf("missing expected wake entry")
	}
	if skillEntry == nil {
		t.Fatalf("expected 3 quick-reply options on dream skill suggestion")
	}
	if fixEntry == nil {
		t.Fatalf("expected 2 quick-reply options on dream skill fix")
	}

	// 5. Verify split upFrontSize vs messagesSize budget accounting.
	os.MkdirAll(filepath.Join(sp.memDir(), "notes"), 0o700)
	_ = os.WriteFile(filepath.Join(sp.memDir(), "instructions.md"), []byte("12345"), 0o600)
	_ = os.WriteFile(filepath.Join(sp.memDir(), "messages.md"), []byte("1234567890"), 0o600)
	if got := sp.upFrontSize(); got != 5 {
		t.Fatalf("expected upFrontSize=5, got %d", got)
	}
	if got := sp.messagesSize(); got != 10 {
		t.Fatalf("expected messagesSize=10, got %d", got)
	}
	if got := sp.loadedSize(); got != 15 {
		t.Fatalf("expected loadedSize=15, got %d", got)
	}
}

func TestRecoverInterruptedDreamSingleRetryAndStopLoss(t *testing.T) {
	t.Parallel()
	loc := time.UTC
	newEnv := func(now time.Time) (*Super, string) {
		t.Helper()
		dir := t.TempDir()
		srv := &Server{
			fleet:         newFleet("hub", dir),
			home:          dir,
			dispatchQuota: func(string) (MachineQuota, bool) { return MachineQuota{}, false },
		}
		sp := openTestSuper(t, srv, dir)
		sp.snapshotHistoryFn = skipDreamHistory
		srv.sup = sp
		srv.fleet.bins = map[string]string{"codex": "fixture-codex"}
		sp.nowFn = func() time.Time { return now }
		sp.mu.Lock()
		sp.st.Settings.DreamAt = "04:00"
		sp.st.Settings.RouterKind = "codex"
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID:   "e-chat",
			Role: "user",
			Text: "整理一下今天的笔记",
			At:   now.Add(-2 * time.Hour),
		})
		sp.mu.Unlock()
		return sp, dir
	}

	setDispatched := func(t *testing.T, sp *Super, slot time.Time) {
		t.Helper()
		if _, err := sp.db.Exec(
			`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`,
			dreamDispatchedSlotKVKey, slot.Format(time.RFC3339),
		); err != nil {
			t.Fatalf("set dream_dispatched_slot: %v", err)
		}
	}

	t.Run("in_window_restart_retries_once", func(t *testing.T) {
		slot := time.Date(2026, 12, 16, 4, 0, 0, 0, loc)
		recoverAt := slot.Add(20 * time.Minute)
		yesterday := slot.AddDate(0, 0, -1)

		sp, _ := newEnv(recoverAt)
		sp.setLastDream(yesterday)
		setDispatched(t, sp, slot)

		if retrying := sp.recoverInterruptedDream(); !retrying {
			t.Fatal("expected first in-window restart to allow automatic retry")
		}
		if got := sp.loadDreamDispatchedSlot(); got != "" {
			t.Fatalf("expected dream_dispatched_slot cleared, got %q", got)
		}
		if got := sp.loadDreamRecoveryRetries(slot.Format(time.RFC3339)); got != 1 {
			t.Fatalf("recovery retry count = %d, want 1", got)
		}
		if got := sp.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("first in-window recovery must not advance last_dream: got %v, want %v", got, yesterday)
		}
		if got := sp.dueDreamSlot(recoverAt); !got.Equal(slot) {
			t.Fatalf("dueDreamSlot(%v) = %v, want %v", recoverAt, got, slot)
		}

		// Verify checkDream triggers automatic retry in the same window.
		sp.checkDream(context.Background(), map[string]liveAgent{}, false)
		deadline := time.Now().Add(2 * time.Second)
		retried := false
		for time.Now().Before(deadline) {
			if sp.dreaming() {
				retried = true
				break
			}
			sp.mu.Lock()
			fails := sp.dreamFailures
			sp.mu.Unlock()
			if fails > 0 {
				// StartDream was launched and failed fast (no engine configured in test env).
				retried = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !retried {
			t.Fatal("expected checkDream to auto-retry interrupted nightly dream within window")
		}
		// Wait for background StartDream launcher to exit cleanly before TempDir cleanup.
		for time.Now().Before(deadline) && sp.dreaming() {
			time.Sleep(10 * time.Millisecond)
		}
	})

	t.Run("second_interruption_after_retry_exhausted_stops_loss", func(t *testing.T) {
		slot := time.Date(2026, 12, 16, 4, 0, 0, 0, loc)
		firstRecover := slot.Add(20 * time.Minute)
		secondRecover := slot.Add(35 * time.Minute)
		yesterday := slot.AddDate(0, 0, -1)

		sp, _ := newEnv(firstRecover)
		sp.setLastDream(yesterday)
		setDispatched(t, sp, slot)

		// Restart #1 consumes the single allowed retry.
		if retrying := sp.recoverInterruptedDream(); !retrying {
			t.Fatal("expected 1st restart to schedule retry")
		}
		if got := sp.loadDreamRecoveryRetries(slot.Format(time.RFC3339)); got != 1 {
			t.Fatalf("retry count after 1st restart = %d, want 1", got)
		}

		// Simulate retry dispatched and interrupted by Restart #2 on a fresh Super sharing the same DB.
		setDispatched(t, sp, slot)
		sp2 := &Super{
			s:     sp.s,
			db:    sp.db,
			dir:   sp.dir,
			st:    sp.st,
			subs:  map[chan struct{}]bool{},
			nowFn: func() time.Time { return secondRecover },
		}
		if retrying := sp2.recoverInterruptedDream(); retrying {
			t.Fatal("expected 2nd in-window restart to stop-loss instead of retrying again")
		}
		if got := sp2.lastDream(); !got.Equal(secondRecover) {
			t.Fatalf("2nd in-window restart must advance last_dream to %v, got %v", secondRecover, got)
		}
		if got := sp2.dueDreamSlot(secondRecover); !got.IsZero() {
			t.Fatalf("dueDreamSlot after stop-loss = %v, want zero", got)
		}
		sp2.checkDream(context.Background(), map[string]liveAgent{}, false)
		if sp2.dreaming() {
			t.Fatal("checkDream must not loop after stop-loss")
		}
	})

	t.Run("out_of_window_restart_does_not_retry", func(t *testing.T) {
		slot := time.Date(2026, 12, 16, 4, 0, 0, 0, loc)
		recoverAt := slot.Add(dreamCatchUpWindow + 10*time.Minute)
		yesterday := slot.AddDate(0, 0, -1)

		sp, _ := newEnv(recoverAt)
		sp.setLastDream(yesterday)
		setDispatched(t, sp, slot)

		if retrying := sp.recoverInterruptedDream(); retrying {
			t.Fatal("out-of-window restart must not retry")
		}
		if got := sp.loadDreamRecoveryRetries(slot.Format(time.RFC3339)); got != 0 {
			t.Fatalf("out-of-window restart should not consume retry count: got %d, want 0", got)
		}
		if got := sp.lastDream(); !got.Equal(slot) {
			t.Fatalf("out-of-window restart should advance last_dream to slot %v, got %v", slot, got)
		}
		if got := sp.dueDreamSlot(recoverAt); !got.IsZero() {
			t.Fatalf("dueDreamSlot after window = %v, want zero", got)
		}
	})

	t.Run("normal_completion_resets_retry_count_and_cross_cycle_ignores_old_slot", func(t *testing.T) {
		slot := time.Date(2026, 12, 16, 4, 0, 0, 0, loc)
		doneAt := slot.Add(25 * time.Minute)
		nextSlot := slot.AddDate(0, 0, 1)

		sp, _ := newEnv(doneAt)
		sp.saveDreamRecoveryRetries(slot.Format(time.RFC3339), 1)
		setDispatched(t, sp, slot)

		// Cross-cycle check: yesterday's retry state does not count against nextSlot.
		if got := sp.loadDreamRecoveryRetries(nextSlot.Format(time.RFC3339)); got != 0 {
			t.Fatalf("cross-cycle retry count = %d, want 0", got)
		}

		// Normal finish with a valid journal resets retry count and clears dispatched slot.
		os.MkdirAll(filepath.Join(sp.routerDir(), "dreams"), 0o700)
		jPath := filepath.Join(sp.routerDir(), "dreams", journalName(doneAt)+".md")
		if err := os.WriteFile(jPath, []byte("完成夜间记忆整理。\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sp.finishDream(context.Background(), &dreamRun{at: doneAt, reason: "nightly"})

		if got := sp.loadDreamRecoveryRetries(slot.Format(time.RFC3339)); got != 0 {
			t.Fatalf("retry count after normal completion = %d, want 0", got)
		}
		if got := sp.loadDreamDispatchedSlot(); got != "" {
			t.Fatalf("dream_dispatched_slot after normal completion = %q, want empty", got)
		}
		if got := sp.lastDream(); !got.Equal(doneAt) {
			t.Fatalf("last_dream after normal completion = %v, want %v", got, doneAt)
		}
	})
}

type dreamStubDriver struct {
	*stubRouterDriver
	onOpen func(spec OpenSpec, d *dreamStubDriver)
}

func (d *dreamStubDriver) Open(ctx context.Context, spec OpenSpec) (SessionRef, error) {
	ref, err := d.stubRouterDriver.Open(ctx, spec)
	if err == nil && d.onOpen != nil {
		d.onOpen(spec, d)
	}
	return ref, err
}

type dreamE2EHarness struct {
	t   *testing.T
	srv *Server
	sp  *Super
	dir string

	clockMu sync.Mutex
	curNow  time.Time

	drvMu        sync.Mutex
	dreamDrivers []*dreamStubDriver
}

func newDreamE2EHarness(t *testing.T, startNow time.Time) *dreamE2EHarness {
	t.Helper()
	dir := t.TempDir()
	h := &dreamE2EHarness{
		t:      t,
		dir:    dir,
		curNow: startNow,
	}
	factory := func() EngineDriver {
		base := newStubRouterDriver("dream-session")
		return &dreamStubDriver{
			stubRouterDriver: base,
			onOpen: func(spec OpenSpec, d *dreamStubDriver) {
				if spec.WorkerID == dreamName {
					h.drvMu.Lock()
					h.dreamDrivers = append(h.dreamDrivers, d)
					h.drvMu.Unlock()
				}
			},
		}
	}
	srv, sp := newRouterEngineTestSuper(t, dir, factory)
	srv.fleet = newFleet("hub", dir)
	srv.fleet.bins = map[string]string{"codex": "fixture-codex"}
	sp.snapshotHistoryFn = skipDreamHistory
	srv.dispatchQuota = func(string) (MachineQuota, bool) { return MachineQuota{}, false }
	sp.nowFn = func() time.Time {
		h.clockMu.Lock()
		defer h.clockMu.Unlock()
		return h.curNow
	}
	sp.mu.Lock()
	sp.st.Settings.DreamAt = "04:00"
	sp.st.Settings.RouterKind = "codex"
	sp.st.Settings.RouterMachine = ""
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID:   "e-user-1",
		Role: "user",
		Text: "帮我整理一下今天的工程记录",
		At:   startNow.Add(-2 * time.Hour),
	})
	sp.mu.Unlock()
	sp.setLastDream(startNow.AddDate(0, 0, -1))
	h.srv = srv
	h.sp = sp
	return h
}

func (h *dreamE2EHarness) now() time.Time {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	return h.curNow
}

func (h *dreamE2EHarness) setNow(ts time.Time) {
	h.clockMu.Lock()
	h.curNow = ts
	h.clockMu.Unlock()
}

func (h *dreamE2EHarness) advance(d time.Duration) {
	h.clockMu.Lock()
	h.curNow = h.curNow.Add(d)
	h.clockMu.Unlock()
}

func (h *dreamE2EHarness) dreamLaunchCount() int {
	h.drvMu.Lock()
	defer h.drvMu.Unlock()
	return len(h.dreamDrivers)
}

func (h *dreamE2EHarness) waitDreamStarted(wantCount int) (*dreamStubDriver, time.Time) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.drvMu.Lock()
		n := len(h.dreamDrivers)
		var drv *dreamStubDriver
		if n >= wantCount {
			drv = h.dreamDrivers[wantCount-1]
		}
		h.drvMu.Unlock()
		h.sp.mu.Lock()
		d := h.sp.dream
		started := d != nil && d.started && d.engine != nil
		var at time.Time
		if d != nil {
			at = d.at
		}
		h.sp.mu.Unlock()
		if drv != nil && started {
			return drv, at
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for dream #%d to start (launches=%d dreaming=%v)", wantCount, h.dreamLaunchCount(), h.sp.dreaming())
	return nil, time.Time{}
}

func (h *dreamE2EHarness) waitDreamIdle() {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.sp.mu.Lock()
		busy := h.sp.dream != nil || h.sp.routerLaunching
		h.sp.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for dream and router wake-up to settle")
}

func (h *dreamE2EHarness) emitEvent(drv *dreamStubDriver, ev EngineEvent) {
	h.t.Helper()
	handle, ok := h.srv.engines.Lookup(dreamName)
	if !ok || handle.driver != drv {
		h.t.Fatal("dream handle missing")
	}
	drv.emit(ev)
	// Each dream has a fresh handle and emits one terminal event.
	deadline := time.Now().Add(5 * time.Second)
	for len(handle.After(0, 1).Records) == 0 {
		if time.Now().After(deadline) {
			h.t.Fatal("dream event not published")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDreamErrorClassification(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		code         string
		msg          string
		nonRetryable bool
	}{
		{"http_429", "turn_failed", "HTTP 429 Too Many Requests", false},
		{"rate_limit", "turn_failed", "rate limit exceeded, retry later", false},
		{"http_503", "turn_failed", "API error: 503 Service Unavailable", false},
		{"process_exited", "process_exited", "signal: killed", false},
		{"transport_closed", "transport_closed", "unexpected eof", false},
		{"empty_exit", "", "", false},
		{"transient_404", "turn_failed", workerTransientNotFoundPhrase, false},
		{"quota_notice_12pct", "turn_failed", "weekly limit: 12% left", false},
		{"oauth_expired", "turn_failed", "OAuth token expired, please run /login", true},
		{"http_401", "turn_failed", "HTTP 401 Unauthorized", true},
		{"auth_code", FailureAuthExpired, "", true},
		{"insufficient_quota", "turn_failed", "API error: 429 - insufficient_quota", true},
		{"usage_limit_reached", "turn_failed", "Your weekly usage limit has been reached", true},
		{"quota_code", FailureQuotaExceeded, "", true},
		{"model_not_found", "turn_failed", "model not found: gpt-unknown", true},
		{"context_overflow", "turn_failed", "context_length_exceeded", true},
		{"payload_too_large", "turn_failed", "HTTP 413 Payload Too Large", true},
		{"oom_killed", "turn_failed", "exit status 137 (oom_killed)", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDreamNonRetryableFailure(tc.code, tc.msg); got != tc.nonRetryable {
				t.Fatalf("isDreamNonRetryableFailure(%q, %q) = %v, want %v", tc.code, tc.msg, got, tc.nonRetryable)
			}
		})
	}
}

func TestDreamNightlyRetryBudget(t *testing.T) {
	t.Parallel()
	slot := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
	key := slot.Format(time.RFC3339)
	end := slot.Add(dreamCatchUpWindow)
	for _, tc := range []struct {
		name, code, message string
		used                int
		now                 time.Time
		wait                time.Duration
		permanent           bool
	}{
		{"first", "turn_failed", "HTTP 429 Too Many Requests", 0, slot, 5 * time.Minute, false},
		{"second", "process_exited", "process exited unexpectedly", 1, slot.Add(6 * time.Minute), 20 * time.Minute, false},
		{"exhausted", "turn_failed", "HTTP 429 Too Many Requests", 2, slot.Add(27 * time.Minute), 0, false},
		{"auth", "turn_failed", "OAuth token expired, please run /login", 0, slot, 0, true},
		{"hard quota", "turn_failed", "insufficient_quota: You exceeded your current quota", 0, slot, 0, true},
		{"at edge", "turn_failed", "HTTP 429", 1, end.Add(-20 * time.Minute), 20 * time.Minute, false},
		{"past edge", "turn_failed", "HTTP 429", 1, end.Add(-20*time.Minute + time.Second), 0, false},
		{"expired", "process_exited", "", 0, end.Add(time.Second), 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := openDB(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			sp := &Super{db: db, st: &State{Settings: Settings{DreamAt: "04:00"}}}
			yesterday := slot.AddDate(0, 0, -1)
			sp.setLastDream(yesterday)
			if tc.used > 0 {
				sp.saveDreamRetryRecord(dreamRecoveryRetry{Slot: key, Total: tc.used})
			}
			if _, err := db.Exec("INSERT INTO kv(k,v) VALUES(?,?)", dreamDispatchedSlotKVKey, key); err != nil {
				t.Fatal(err)
			}
			retry, permanent, attempt, wait := sp.handleNightlyDreamFailure(slot, key, tc.now, true, tc.code, tc.message)
			if retry != (tc.wait != 0) || permanent != tc.permanent || wait != tc.wait || sp.loadDreamDispatchedSlot() != "" {
				t.Fatalf("retry=%v permanent=%v wait=%v marker=%q", retry, permanent, wait, sp.loadDreamDispatchedSlot())
			}
			total := sp.loadDreamRetryRecord(key).effectiveTotal()
			if retry {
				if attempt != tc.used+1 || total != attempt || sp.dreamFailures != attempt || !sp.dreamFailAt.Equal(tc.now) || !sp.lastDream().Equal(yesterday) || !sp.dueDreamSlot(tc.now.Add(wait)).Equal(slot) {
					t.Fatalf("retry %d persisted=%d failures=%d last=%v", attempt, total, sp.dreamFailures, sp.lastDream())
				}
				// A premature dispatch would advance last_dream on this quiet day.
				sp.nowFn = func() time.Time { return tc.now.Add(wait - time.Second) }
				sp.checkDream(t.Context(), nil, false)
				if !sp.lastDream().Equal(yesterday) || sp.dreaming() {
					t.Fatal("backoff ignored")
				}
				return
			}
			want := tc.now
			if want.After(end) {
				want = slot
			}
			if total != 0 || !sp.lastDream().Equal(want) || !sp.dueDreamSlot(tc.now.Add(time.Hour)).IsZero() {
				t.Fatalf("stop-loss last=%v total=%d", sp.lastDream(), total)
			}
		})
	}
}

func TestDreamSchedulingEndToEnd(t *testing.T) {
	t.Parallel()
	slot := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
	slotStr := slot.Format(time.RFC3339)

	t.Run("running_and_unknown_state_forbid_redispatch", func(t *testing.T) {
		ctx := context.Background()
		start := slot.Add(3 * time.Minute)
		h := newDreamE2EHarness(t, start)

		// 1) While dream is actively running (ActiveTurn != nil), checkDream and manual StartDream must not spawn a 2nd instance.
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		_, _ = h.waitDreamStarted(1)

		h.advance(5 * time.Minute)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		if !h.sp.dreaming() || h.dreamLaunchCount() != 1 {
			t.Fatalf("running dream must not re-dispatch (dreaming=%v launches=%d)", h.sp.dreaming(), h.dreamLaunchCount())
		}
		if err := h.sp.StartDream(ctx, "manual"); err == nil {
			t.Fatal("manual StartDream while nightly dream is running must be rejected")
		}

		// 2) If 25m timeout hits while ActiveTurn is still non-nil (engine was still running),
		//    finishDream must keep dream_dispatched_slot intact and forbid automatic re-dispatch.
		h.advance(21 * time.Minute) // total 26m > 25m
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()

		if got := h.sp.loadDreamDispatchedSlot(); got != slotStr {
			t.Fatalf("timeout while still running must retain dream_dispatched_slot=%q, got %q", slotStr, got)
		}
		h.advance(30 * time.Minute)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		if h.sp.dreaming() || h.dreamLaunchCount() != 1 {
			t.Fatalf("must not re-dispatch when prior run timed out while running (dreaming=%v launches=%d)", h.sp.dreaming(), h.dreamLaunchCount())
		}

		// 3) Unknown state (stuck launcher >5m with started=false): keeps dream_dispatched_slot intact.
		h2 := newDreamE2EHarness(t, start)
		_, err := h2.sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, dreamDispatchedSlotKVKey, slotStr)
		if err != nil {
			t.Fatal(err)
		}
		h2.sp.mu.Lock()
		h2.sp.dream = &dreamRun{at: start, slot: slotStr, reason: "nightly", started: false}
		h2.sp.mu.Unlock()
		h2.advance(6 * time.Minute)
		h2.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h2.waitDreamIdle()
		if got := h2.sp.loadDreamDispatchedSlot(); got != slotStr {
			t.Fatalf("stuck launcher timeout must retain dream_dispatched_slot=%q, got %q", slotStr, got)
		}
		h2.advance(30 * time.Minute)
		h2.sp.checkDream(ctx, map[string]liveAgent{}, false)
		if h2.sp.dreaming() || h2.dreamLaunchCount() != 0 {
			t.Fatalf("unknown state must forbid re-dispatch (dreaming=%v launches=%d)", h2.sp.dreaming(), h2.dreamLaunchCount())
		}
	})

	t.Run("stale_journal_does_not_count_as_success", func(t *testing.T) {
		ctx := context.Background()
		start := slot.Add(4 * time.Minute)
		yesterday := start.AddDate(0, 0, -1)
		h := newDreamE2EHarness(t, start)

		// Pre-create an earlier journal from 1 second before this run.
		dreamsDir := filepath.Join(h.sp.routerDir(), "dreams")
		if err := os.MkdirAll(dreamsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		stalePath := filepath.Join(dreamsDir, journalName(start.Add(-1*time.Second))+".md")
		if err := os.WriteFile(stalePath, []byte("旧日志：昨天的记忆整理。\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		drv, runAt := h.waitDreamStarted(1)

		// Also create an empty/header-only file at this run's exact path: must still fail validation.
		emptyPath := filepath.Join(dreamsDir, journalName(runAt)+".md")
		if err := os.WriteFile(emptyPath, []byte("# Empty Title Only\n   \n"), 0o600); err != nil {
			t.Fatal(err)
		}

		drv.clearActiveTurn()
		h.emitEvent(drv, TurnCompleted{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: drv.ref, TurnID: "turn-1"}, Sequence: 1},
			Status:      "completed",
		})
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.advance(7 * time.Second)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()

		if got := h.sp.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("stale/empty journal must not advance last_dream: got %v, want %v", got, yesterday)
		}
		if got := h.sp.loadDreamDispatchedSlot(); got != "" {
			t.Fatalf("missing valid journal should release dispatched slot for retry, got %q", got)
		}
		if rec := h.sp.loadDreamRetryRecord(slotStr); rec.effectiveTotal() != 1 {
			t.Fatalf("expected retry total=1 after empty/stale journal, got %+v", rec)
		}
	})

	t.Run("restart_during_retry_respects_unified_cap", func(t *testing.T) {
		ctx := context.Background()
		start := slot.Add(5 * time.Minute)
		h := newDreamE2EHarness(t, start)

		// 1) Initial attempt fails with 429 -> total=1 (5m backoff).
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		drv1, _ := h.waitDreamStarted(1)
		drv1.clearActiveTurn()
		h.emitEvent(drv1, TurnCompleted{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: drv1.ref, TurnID: "turn-1"}, Sequence: 1},
			Status:      "failed",
			Error:       json.RawMessage(`{"message":"HTTP 429 Too Many Requests"}`),
		})
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()

		if h.sp.loadDreamDispatchedSlot() != "" || h.sp.loadDreamRetryRecord(slotStr).effectiveTotal() != 1 {
			t.Fatal("429 did not release slot and persist retry")
		}
		// 2) Retry #1 dispatches (dream_dispatched_slot = slotStr), then Hub restarts mid-run.
		h.advance(6 * time.Minute)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		_, _ = h.waitDreamStarted(2)

		if got := h.sp.loadDreamDispatchedSlot(); got != slotStr {
			t.Fatalf("in-flight marker=%q", got)
		}
		// Simulate Hub restart: fresh Super sharing the same DB.
		restartAt := h.now().Add(2 * time.Minute)
		sp2 := &Super{
			s:                 h.srv,
			db:                h.sp.db,
			dir:               h.sp.dir,
			st:                h.sp.st,
			subs:              map[chan struct{}]bool{},
			nowFn:             func() time.Time { return restartAt },
			snapshotHistoryFn: skipDreamHistory,
		}
		if retrying := sp2.recoverInterruptedDream(); !retrying {
			t.Fatal("expected restart recovery to be allowed when total=1 < cap=2")
		}
		if rec := sp2.loadDreamRetryRecord(slotStr); rec.Count != 1 || rec.effectiveTotal() != 2 {
			t.Fatalf("expected unified retry record Count=1 Total=2 after recovery, got %+v", rec)
		}

		// 3) Recovered retry #2 fails with 429 -> total already at cap 2 -> must stop-loss!
		h.sp.mu.Lock()
		h.sp.dream = nil // clean up old Super's in-memory dream before stopping
		h.sp.mu.Unlock()
		sp2.finishDream(ctx, &dreamRun{
			at:             restartAt,
			slot:           slotStr,
			reason:         "nightly",
			turnEnded:      true,
			lastErrCode:    "turn_failed",
			lastErrMessage: "HTTP 429 Too Many Requests",
		})
		if got := sp2.lastDream(); !got.Equal(restartAt) {
			t.Fatalf("failure after unified cap reached must advance last_dream to %v, got %v", restartAt, got)
		}
		if got := sp2.dueDreamSlot(restartAt.Add(30 * time.Minute)); !got.IsZero() {
			t.Fatalf("dueDreamSlot after unified stop-loss = %v, want zero", got)
		}

		// 4) Sub-check: if 2 normal failures already consumed total=2 and Hub restarts during retry #2,
		//    recoverInterruptedDream must immediately stop-loss without allowing a 3rd retry.
		h3 := newDreamE2EHarness(t, start)
		h3.sp.saveDreamRetryRecord(dreamRecoveryRetry{Slot: slotStr, Count: 0, Total: dreamNightlyMaxRetries})
		if _, err := h3.sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, dreamDispatchedSlotKVKey, slotStr); err != nil {
			t.Fatal(err)
		}
		if retrying := h3.sp.recoverInterruptedDream(); retrying {
			t.Fatal("restart recovery must stop-loss when unified total already reached cap")
		}
		if got := h3.sp.lastDream(); !got.Equal(start) {
			t.Fatalf("expected last_dream advanced to %v on unified cap restart stop-loss, got %v", start, got)
		}
	})

	t.Run("manual_dream_preserves_nightly_budget_and_prevents_concurrency", func(t *testing.T) {
		ctx := context.Background()
		start := slot.Add(6 * time.Minute)
		yesterday := start.AddDate(0, 0, -1)
		h := newDreamE2EHarness(t, start)

		// 1) Nightly dream fails with 429 -> enters 5m backoff with failures=1, total=1.
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		drv1, _ := h.waitDreamStarted(1)
		drv1.clearActiveTurn()
		h.emitEvent(drv1, TurnCompleted{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: drv1.ref, TurnID: "turn-1"}, Sequence: 1},
			Status:      "failed",
			Error:       json.RawMessage(`{"message":"HTTP 429 Too Many Requests"}`),
		})
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()

		h.sp.mu.Lock()
		failAtBefore := h.sp.dreamFailAt
		failsBefore := h.sp.dreamFailures
		h.sp.mu.Unlock()
		if failsBefore != 1 || failAtBefore.IsZero() {
			t.Fatalf("expected nightly failures=1 and non-zero failAt, got %d / %v", failsBefore, failAtBefore)
		}

		// 2) 1 minute later (still in nightly backoff), manual dream can trigger immediately!
		h.advance(1 * time.Minute)
		if err := h.sp.StartDream(ctx, "manual"); err != nil {
			t.Fatalf("manual StartDream during nightly backoff failed: %v", err)
		}
		drvManual, _ := h.waitDreamStarted(2)

		// Concurrent manual trigger and checkDream must not spawn a 3rd instance.
		if err := h.sp.StartDream(ctx, "manual"); err == nil {
			t.Fatal("concurrent manual StartDream must be rejected")
		}
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		if h.dreamLaunchCount() != 2 {
			t.Fatalf("expected no duplicate launch during manual dream, got %d", h.dreamLaunchCount())
		}

		// 3) Manual dream fails without journal -> must NOT advance last_dream and must NOT reset or inflate nightly budget!
		drvManual.clearActiveTurn()
		h.emitEvent(drvManual, Fault{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: drvManual.ref, TurnID: "turn-1"}, Sequence: 1},
			Code:        "process_exited",
			Message:     "manual dream aborted",
		})
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()

		if got := h.sp.lastDream(); !got.Equal(yesterday) {
			t.Fatalf("failed manual dream must not advance last_dream: got %v, want %v", got, yesterday)
		}
		h.sp.mu.Lock()
		failsAfter := h.sp.dreamFailures
		failAtAfter := h.sp.dreamFailAt
		h.sp.mu.Unlock()
		if failsAfter != 1 || !failAtAfter.Equal(failAtBefore) {
			t.Fatalf("failed manual dream must preserve nightly backoff state: got failures=%d failAt=%v, want 1 / %v", failsAfter, failAtAfter, failAtBefore)
		}
		if rec := h.sp.loadDreamRetryRecord(slotStr); rec.effectiveTotal() != 1 {
			t.Fatalf("failed manual dream must preserve persisted nightly total=1, got %+v", rec)
		}

		// 4) Still inside original 5m nightly backoff (only 2m elapsed since failAtBefore): no nightly dispatch yet.
		h.advance(1 * time.Minute)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		if h.sp.dreaming() || h.dreamLaunchCount() != 2 {
			t.Fatalf("nightly backoff must remain intact after failed manual dream (dreaming=%v launches=%d)", h.sp.dreaming(), h.dreamLaunchCount())
		}

		// 5) After original 5m backoff elapses: nightly retry dispatches on schedule.
		h.advance(4 * time.Minute)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		_, _ = h.waitDreamStarted(3)
	})

	t.Run("normal_completion_advances_last_dream_and_clears_state", func(t *testing.T) {
		ctx := context.Background()
		start := slot.Add(7 * time.Minute)
		h := newDreamE2EHarness(t, start)

		// Attempt #1 fails with 429 -> schedules retry 1/2.
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		drv1, _ := h.waitDreamStarted(1)
		drv1.clearActiveTurn()
		h.emitEvent(drv1, TurnCompleted{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: drv1.ref, TurnID: "turn-1"}, Sequence: 1},
			Status:      "failed",
			Error:       json.RawMessage(`{"message":"HTTP 429 Too Many Requests"}`),
		})
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()

		// Retry #1 succeeds and writes valid journal for its exact nanosecond timestamp.
		h.advance(6 * time.Minute)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		drv2, runAt := h.waitDreamStarted(2)

		dreamsDir := filepath.Join(h.sp.routerDir(), "dreams")
		if err := os.MkdirAll(dreamsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		jPath := filepath.Join(dreamsDir, journalName(runAt)+".md")
		if err := os.WriteFile(jPath, []byte("整理了 3 条长期记忆并归档已完成任务。\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		drv2.clearActiveTurn()
		h.emitEvent(drv2, TurnCompleted{
			EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: drv2.ref, TurnID: "turn-1"}, Sequence: 1},
			Status:      "completed",
		})
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.advance(7 * time.Second)
		h.sp.checkDream(ctx, map[string]liveAgent{}, false)
		h.waitDreamIdle()

		if got := h.sp.lastDream(); !got.Equal(h.now()) {
			t.Fatalf("normal completion must advance last_dream to %v, got %v", h.now(), got)
		}
		if got := h.sp.loadDreamDispatchedSlot(); got != "" {
			t.Fatalf("normal completion must clear dream_dispatched_slot, got %q", got)
		}
		if rec := h.sp.loadDreamRetryRecord(slotStr); rec.effectiveTotal() != 0 {
			t.Fatalf("normal completion must clear persisted retry state, got %+v", rec)
		}
		h.sp.mu.Lock()
		fails := h.sp.dreamFailures
		failAt := h.sp.dreamFailAt
		failSlot := h.sp.dreamFailSlot
		h.sp.mu.Unlock()
		if fails != 0 || !failAt.IsZero() || !failSlot.IsZero() {
			t.Fatalf("normal completion must clear in-memory retry state: fails=%d failAt=%v failSlot=%v", fails, failAt, failSlot)
		}
		if got := h.sp.dueDreamSlot(h.now().Add(1 * time.Hour)); !got.IsZero() {
			t.Fatalf("dueDreamSlot after completion = %v, want zero", got)
		}
	})
}

func TestDreamChatAndEventBuckets(t *testing.T) {
	t.Parallel()
	entries := []*Entry{{Role: "user", Text: "keep human"}, {Role: "collie", Text: "keep reply"}}
	for i := 0; i < 310; i++ {
		entries = append(entries, &Entry{Role: "event", Text: fmt.Sprint(i)})
	}
	for _, tone := range []string{"info", "info", "error", "error"} {
		entries = append(entries, &Entry{Role: "event", Text: "repeat", Tone: tone})
	}
	var d dreamEntries
	for i := len(entries) - 1; i >= 0; i-- {
		d.add(entries[i])
	}
	lines, omitted := d.ordered()
	if len(lines) != 302 || omitted != 13 || !strings.Contains(lines[0], "keep human") || !strings.Contains(lines[1], "keep reply") || !strings.HasSuffix(lines[299], "repeat (×2)") || !strings.HasSuffix(lines[300], "repeat") || !strings.HasSuffix(lines[301], "repeat") {
		t.Fatalf("lines=%d omitted=%d tail=%v", len(lines), omitted, lines[len(lines)-4:])
	}
	entries = nil
	for i := 0; i < 1602; i++ {
		entries = append(entries, &Entry{Role: "user", Text: fmt.Sprint(i)})
	}
	d = dreamEntries{}
	for i := len(entries) - 1; i >= 0; i-- {
		d.add(entries[i])
	}
	lines, _ = d.ordered()
	if len(lines) != 1600 || !strings.HasSuffix(lines[0], "human: 2") {
		t.Fatal("chat cap must keep most recent entries")
	}
}

func TestDreamWindowBudget(t *testing.T) {
	t.Parallel()
	for tokens, kib := range map[int]int{0: 240, 349999: 240, 350000: 384, 499999: 384, 500000: 576, 899999: 576, 900000: 640, 1000000: 640} {
		if got := dreamSessionLogBudget(tokens); got != kib<<10 {
			t.Errorf("%d: %d bytes", tokens, got)
		}
	}
	st := Settings{RouterKind: "codex", RouterModel: "big"}
	u := ctxUsage{Window: 1000000}
	if dreamWindow(st, "codex", "big", u) != 1000000 || dreamWindow(st, "codex", "small", u) != 0 || dreamWindow(st, "agy", "big", u) != 0 {
		t.Fatal("window leaked between models")
	}
	if upFrontBudget != 12<<10 || taskFileBudget != 4<<10 || noteFileBudget != 16<<10 {
		t.Fatal("memory audit budgets changed")
	}
}

func TestDreamReadsPastTrimmedTail(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	sp.mu.Lock()
	sp.addEntryLocked("user", mainThread, "early request", "", "")
	for range 900 {
		sp.addEntryLocked("event", mainThread, "pulse", "", "info")
	}
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	sp.addEntryLocked("collie", mainThread, "pending reply", "", "")
	sp.mu.Unlock()
	lines, _, err := sp.dreamEntryLines(t.Context(), time.Time{})
	if err != nil || len(lines) != 3 || !strings.HasSuffix(lines[0], "early request") || !strings.HasSuffix(lines[1], "pulse (×900)") || !strings.HasSuffix(lines[2], "pending reply") {
		t.Fatalf("lines=%v err=%v", lines, err)
	}
}

func TestCharBigramDice(t *testing.T) {
	t.Parallel()
	if s := charBigramDice("核心配置端口18793", "核心配置端口18793"); s != 1.0 {
		t.Fatalf("identical dice = %v, want 1.0", s)
	}
	if s := charBigramDice("保留这一段\r\n\r\n核心配置", "保留这一段 核心配置"); s != 1.0 {
		t.Fatalf("whitespace-normalized dice = %v, want 1.0", s)
	}
	if s := charBigramDice("保留这一段核心配置与端口18793", "保留这一段"); s >= dreamArchiveDiceThreshold {
		t.Fatalf("truncated content dice = %v, want < %v", s, dreamArchiveDiceThreshold)
	}
	if s := charBigramDice("", ""); s != 1.0 {
		t.Fatalf("empty dice = %v, want 1.0", s)
	}
	if s := charBigramDice("核心内容", ""); s != 0.0 {
		t.Fatalf("non-empty vs empty dice = %v, want 0.0", s)
	}
	if c := charBigramCoverage("保留这一段核心配置", "其它说明 保留这一段核心配置 尾注"); c != 1.0 {
		t.Fatalf("coverage = %v, want 1.0", c)
	}
}

func TestDreamEffectiveWindowClamping(t *testing.T) {
	t.Parallel()
	st := Settings{RouterKind: "codex", RouterModel: "big"}
	// 1M window clamped by AutoCompactWindow=400K -> safeAutoCompactTokens(400K)=328K -> 240 KiB
	if got := dreamWindow(st, "codex", "big", ctxUsage{Window: 1000000, AutoCompactWindow: 400000}); got != safeAutoCompactTokens(400000) || dreamSessionLogBudget(got) != dreamSessionBudgetDefault {
		t.Fatalf("clamped 400K = %d (budget=%d)", got, dreamSessionLogBudget(got))
	}
	// Unknown Window with AutoCompactWindow=500K -> 410K -> 384 KiB
	if got := dreamWindow(st, "codex", "big", ctxUsage{AutoCompactWindow: 500000}); got != safeAutoCompactTokens(500000) || dreamSessionLogBudget(got) != dreamSessionBudgetMid {
		t.Fatalf("clamped 500K = %d (budget=%d)", got, dreamSessionLogBudget(got))
	}
	if got := dreamEffectiveWindowTokens(1000000, 0); got != 1000000 {
		t.Fatalf("unclamped = %d, want 1000000", got)
	}
	if got := dreamWindow(st, "codex", "other", ctxUsage{Window: 1000000, AutoCompactWindow: 400000}); got != 0 {
		t.Fatalf("mismatched model leaked %d", got)
	}
}

func TestDreamInputIndexFirstShardsAndCaps(t *testing.T) {
	// Mutates global history cache; do not run t.Parallel().
	history.Lock()
	origList, origLoaded := history.list, history.loaded
	history.list, history.loaded = nil, true
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = origList, origLoaded
		history.Unlock()
	})

	if !strings.Contains(dreamPrompt, "dream/sessions/") || !strings.Contains(dreamPrompt, "unflushed") {
		t.Fatalf("dreamPrompt missing shard/unflushed guidance")
	}

	dir := t.TempDir()
	srv := &Server{fleet: newFleet("hub", dir), home: dir}
	sp := openTestSuper(t, srv, dir)
	srv.sup = sp

	// Create mock remote node serving /api/transcript.
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/transcript" || r.URL.Query().Get("session") != "remote-sess-1" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"messages": []*Message{
				{Kind: "user", Text: "remote question"},
				{Kind: "assistant", Text: "remote answer"},
			},
		})
	}))
	defer remoteSrv.Close()
	srv.fleet.mu.Lock()
	srv.fleet.remote["mac1"] = &Machine{
		ID: "mac1", Name: "Mac", Online: true, Agents: []string{"codex"},
		client: &http.Client{Transport: rewriteHostTransport{target: remoteSrv.URL, base: http.DefaultTransport}},
	}
	srv.fleet.mu.Unlock()

	now := time.Now().UTC()
	sp.setLastDream(now.Add(-24 * time.Hour))

	// Pre-populate stale shard to verify cleanup.
	staleDir := filepath.Join(sp.routerDir(), "dream", "sessions")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleFile := filepath.Join(staleDir, "99-stale.md")
	if err := os.WriteFile(staleFile, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Build a local oversized (>200 KiB) flushed session and a small older unflushed session.
	t.Setenv("CODEX_HOME", filepath.Join(dir, ".codex"))
	codexDir := filepath.Join(dir, ".codex", "sessions", "2026", "12", "30")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCodex := func(id string, assistantTurns int, payload string) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "{\"type\":\"session_meta\",\"payload\":{\"id\":%q}}\n", id)
		fmt.Fprintf(&sb, "{\"type\":\"response_item\",\"payload\":{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"start %s\"}]}}\n", id)
		for i := range assistantTurns {
			fmt.Fprintf(&sb, "{\"type\":\"response_item\",\"payload\":{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"turn-%d %s\"}]}}\n", i, payload)
		}
		if err := os.WriteFile(filepath.Join(codexDir, "rollout-"+id+".jsonl"), []byte(sb.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeCodex("sess-unflushed", 2, "unflushed-marker")
	writeCodex("sess-big", 200, strings.Repeat("abcdefghij", 140))

	// 1. Extreme chat + routine events with oversized flushed session + unflushed + remote.
	sp.mu.Lock()
	for i := range 280 {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: fmt.Sprintf("ev-%d", i+1), Role: "event", Tone: "info",
			At:   now.Add(-time.Duration(600-i) * time.Minute),
			Text: fmt.Sprintf("routine-event-%03d %s", i, strings.Repeat("x", 500)),
		})
	}
	for i := range 12 {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: fmt.Sprintf("u-%d", i+1), Role: "user",
			At:   now.Add(-time.Duration(20-i) * time.Minute),
			Text: fmt.Sprintf("human-chat-%02d %s", i, strings.Repeat("y", 200)),
		})
	}
	sp.mu.Unlock()

	history.Lock()
	history.list = []*Ended{
		{ID: "h-unflushed", Kind: "codex", Name: routerName, Session: "sess-unflushed", Title: "Unflushed", Unflushed: true, Ended: now.Add(-3 * time.Hour)},
		{ID: "h-big", Kind: "codex", Name: routerName, Session: "sess-big", Title: "BigFlushed", Ended: now.Add(-2 * time.Hour)},
		{ID: "h-remote", Kind: "codex", Machine: "mac1", Name: routerName, Session: "remote-sess-1", Title: "RemoteSess", Ended: now.Add(-1 * time.Hour)},
	}
	history.Unlock()

	if err := sp.writeDreamInput(t.Context(), 500000); err != nil {
		t.Fatal(err)
	}
	inputRaw, err := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
	if err != nil {
		t.Fatal(err)
	}
	inputStr := string(inputRaw)
	if len(inputRaw) >= dreamInputMaxBytes {
		t.Fatalf("dream/input.md size %d >= %d", len(inputRaw), dreamInputMaxBytes)
	}
	if !strings.Contains(inputStr, "human-chat-11") || !strings.Contains(inputStr, "unflushed — rotated without memory handover") || !strings.Contains(inputStr, "RemoteSess") {
		t.Fatalf("index missing expected entries:\n%s", inputStr[:min(len(inputStr), 1200)])
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("stale shard was not removed")
	}
	shardEntries, err := os.ReadDir(staleDir)
	if err != nil || len(shardEntries) < 4 {
		t.Fatalf("expected >=4 shards (unflushed + split big + remote), got %d err=%v", len(shardEntries), err)
	}
	for _, se := range shardEntries {
		info, err := se.Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() >= dreamSessionShardMaxBytes {
			t.Fatalf("shard %s size %d >= %d", se.Name(), info.Size(), dreamSessionShardMaxBytes)
		}
	}

	// Verify routine events are trimmed before human chat under >200 KiB pressure.
	if strings.Contains(inputStr, "routine-event-000") && strings.Contains(inputStr, "human-chat-00") {
		t.Log("input fit under 200 KiB without trimming; adding extra events to force trim")
		sp.mu.Lock()
		for i := 280; i < 600; i++ {
			sp.st.Entries = append(sp.st.Entries, &Entry{
				ID: fmt.Sprintf("ev-%d", i+1), Role: "event", Tone: "info",
				At:   now.Add(-time.Duration(900-i) * time.Second),
				Text: fmt.Sprintf("routine-pressure-%03d %s", i, strings.Repeat("z", 580)),
			})
		}
		sp.mu.Unlock()
		if err := sp.writeDreamInput(t.Context(), 200000); err != nil {
			t.Fatal(err)
		}
		raw2, _ := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
		if len(raw2) >= dreamInputMaxBytes {
			t.Fatalf("under pressure input.md size %d >= %d", len(raw2), dreamInputMaxBytes)
		}
		s2 := string(raw2)
		if !strings.Contains(s2, "human-chat-11") || !strings.Contains(s2, "human-chat-00") {
			t.Fatal("routine events evicted human chat under 200 KiB cap")
		}
	}

	// 2. Low-traffic day (<=16 KiB session log and compact input): writes shards AND inlines session text.
	sp.mu.Lock()
	sp.st.Entries = []*Entry{{ID: "u-small", Role: "user", At: now.Add(-15 * time.Minute), Text: "quiet day"}}
	sp.mu.Unlock()
	history.Lock()
	history.list = []*Ended{
		{ID: "h-small", Kind: "codex", Machine: "mac1", Name: routerName, Session: "remote-sess-1", Title: "SmallDay", Ended: now.Add(-10 * time.Minute)},
	}
	history.Unlock()
	if err := sp.writeDreamInput(t.Context(), 500000); err != nil {
		t.Fatal(err)
	}
	smallRaw, err := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
	if err != nil {
		t.Fatal(err)
	}
	smallStr := string(smallRaw)
	if !strings.Contains(smallStr, "dream/sessions/01-h-small.md") || !strings.Contains(smallStr, "IN: remote question") {
		t.Fatalf("low-traffic day must include both shard index and inline transcript:\n%s", smallStr)
	}
}

type rewriteHostTransport struct {
	target string
	base   http.RoundTripper
}

func (rt rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = strings.TrimPrefix(rt.target, "http://")
	return rt.base.RoundTrip(clone)
}

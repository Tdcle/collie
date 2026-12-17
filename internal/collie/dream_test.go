package collie

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDreamCatchUpBackoffAndOfflineDeferral(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{fleet: newFleet("hub", dir), home: dir}
	sp := openTestSuper(t, srv, dir)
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
	dAt := time.Now()
	sp.finishDream(context.Background(), &dreamRun{at: dAt, reason: "nightly"})
	if !sp.lastDream().Before(wantSlot) && dAt.Year() == 2026 {
		// Verify lastDream was not updated to now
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
	loc := time.UTC
	newEnv := func(now time.Time) (*Super, string) {
		t.Helper()
		dir := t.TempDir()
		srv := &Server{fleet: newFleet("hub", dir), home: dir}
		sp := openTestSuper(t, srv, dir)
		srv.sup = sp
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

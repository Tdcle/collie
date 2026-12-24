package collie

import (
	"context"
	"strings"
	"testing"
)

func TestEffectiveRouterRotateTokensAndShouldRotateForSize(t *testing.T) {
	t.Setenv("COLLIE_ROTATE_MAX_TOKENS", "")

	cases := []struct {
		name       string
		usage      ctxUsage
		rotatePct  int
		wantCap    int
		wantRotate bool
	}{
		{
			name:       "200k_default_60pct_below_cap",
			usage:      ctxUsage{Used: 119999, Window: 200000},
			rotatePct:  60,
			wantCap:    120000,
			wantRotate: false,
		},
		{
			name:       "200k_default_60pct_at_cap",
			usage:      ctxUsage{Used: 120000, Window: 200000},
			rotatePct:  60,
			wantCap:    120000,
			wantRotate: true,
		},
		{
			name:       "1m_60pct_soft_cap",
			usage:      ctxUsage{Used: 600000, Window: 1000000},
			rotatePct:  60,
			wantCap:    272000,
			wantRotate: true,
		},
		{
			name:       "non_divisible_window_ceiling_matches_integer_pct",
			usage:      ctxUsage{Used: 601, Window: 1001},
			rotatePct:  60,
			wantCap:    601, // 600*100/1001 = 59 < 60, 601*100/1001 = 60 >= 60
			wantRotate: true,
		},
		{
			name:       "non_divisible_window_one_below_cap",
			usage:      ctxUsage{Used: 600, Window: 1001},
			rotatePct:  60,
			wantCap:    601,
			wantRotate: false,
		},
		{
			name:       "rotate_disabled_zero",
			usage:      ctxUsage{Used: 180000, Window: 200000},
			rotatePct:  0,
			wantCap:    0,
			wantRotate: false,
		},
		{
			name:       "rotate_disabled_negative",
			usage:      ctxUsage{Used: 180000, Window: 200000},
			rotatePct:  -1,
			wantCap:    0,
			wantRotate: false,
		},
		{
			name:       "unknown_window",
			usage:      ctxUsage{Used: 120000, Window: 0},
			rotatePct:  60,
			wantCap:    120000,
			wantRotate: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := effectiveRouterRotateTokens(tc.usage, tc.rotatePct); got != tc.wantCap {
				t.Fatalf("effectiveRouterRotateTokens(%+v, %d) = %d, want %d", tc.usage, tc.rotatePct, got, tc.wantCap)
			}
			if got := shouldRotateForSize(tc.usage, tc.rotatePct); got != tc.wantRotate {
				t.Fatalf("shouldRotateForSize(%+v, %d) = %v, want %v", tc.usage, tc.rotatePct, got, tc.wantRotate)
			}
		})
	}
}

func TestFormatRouterMeter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   routerMeter
		want string
	}{
		{
			name: "empty_zero_value",
			in:   routerMeter{},
			want: "",
		},
		{
			name: "scaled_against_effective_handover_cap",
			in: routerMeter{
				Usage:     ctxUsage{Used: 84000, Window: 200000},
				RotateCap: 120000,
				Workers:   routerWorkerCounts{Known: true, Working: 2, Idle: 1, Blocked: 1},
				Turn:      12,
			},
			want: "ctx 70% (84k/120k) · workers 2 working, 1 idle, 1 blocked · turn 12",
		},
		{
			name: "over_handover_cap_reports_over_100pct_verbatim",
			in: routerMeter{
				Usage:     ctxUsage{Used: 132000, Window: 200000},
				RotateCap: 120000,
				Workers:   routerWorkerCounts{Known: true},
				Turn:      27,
			},
			want: "ctx 110% (132k/120k) · workers 0 · turn 27",
		},
		{
			name: "disabled_rotate_falls_back_to_raw_window",
			in: routerMeter{
				Usage:     ctxUsage{Used: 210000, Window: 1000000},
				RotateCap: 0,
				Workers:   routerWorkerCounts{Known: true},
				Turn:      5,
			},
			want: "ctx 21% (210k/1000k) · workers 0 · turn 5",
		},
		{
			name: "sub_1k_tokens_and_rounding",
			in: routerMeter{
				Usage:     ctxUsage{Used: 500, Window: 200000},
				RotateCap: 120000,
			},
			want: "ctx 0% (500/120k)",
		},
		{
			name: "used_without_window_or_cap_omits_pct",
			in: routerMeter{
				Usage: ctxUsage{Used: 84500},
				Turn:  3,
			},
			want: "ctx 85k · turn 3",
		},
		{
			name: "unsampled_usage_omits_ctx",
			in: routerMeter{
				Usage:   ctxUsage{Used: 0, Window: 200000},
				Workers: routerWorkerCounts{Known: true, Working: 1},
				Turn:    1,
			},
			want: "workers 1 working · turn 1",
		},
		{
			name: "errored_and_unknown_workers_omits_zero_buckets",
			in: routerMeter{
				Workers: routerWorkerCounts{Known: true, Blocked: 1, Errored: 2, Unknown: 1},
			},
			want: "workers 1 blocked, 2 errored, 1 unknown",
		},
		{
			name: "unknown_turn_and_workers_only_ctx",
			in: routerMeter{
				Usage:     ctxUsage{Used: 90000, Window: 200000},
				RotateCap: 120000,
				Turn:      0,
			},
			want: "ctx 75% (90k/120k)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatRouterMeter(tc.in); got != tc.want {
				t.Fatalf("formatRouterMeter(%+v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSnapshotRouterMeterLocked(t *testing.T) {
	t.Parallel()

	sp := &Super{
		st: &State{
			Workers: map[string]*Worker{
				routerName:       {Name: routerName, Kind: "codex", Status: "working"},
				"wk-working":     {Name: "wk-working", Kind: "codex", Status: "working"},
				"wk-starting":    {Name: "wk-starting", Kind: "codex", Status: "starting"},
				"wk-waiting":     {Name: "wk-waiting", Kind: "agy", Status: "waiting"},
				"wk-retrying":    {Name: "wk-retrying", Kind: "codex", Status: "retrying"},
				"wk-empty-agent": {Name: "wk-empty-agent", Kind: "agy", Status: ""},
				"wk-idle":        {Name: "wk-idle", Kind: "codex", Status: "idle"},
				"wk-done":        {Name: "wk-done", Kind: "codex", Status: "done"},
				"wk-blocked":     {Name: "wk-blocked", Kind: "agy", Status: "blocked"},
				"wk-error":       {Name: "wk-error", Kind: "codex", Status: "error"},
				"wk-unknown":     {Name: "wk-unknown", Kind: "codex", Status: "unknown"},
				"wk-ended":       {Name: "wk-ended", Kind: "codex", Status: "done", Ended: true},
				"wk-stopped":     {Name: "wk-stopped", Kind: "codex", Status: "idle", Stopped: true},
				"wk-hibernating": {Name: "wk-hibernating", Kind: "codex", Status: "idle", Hibernating: true},
				"wk-gone":        {Name: "wk-gone", Kind: "codex", Status: "gone"},
				"wk-failed":      {Name: "wk-failed", Kind: "codex", Status: "failed"},
			},
		},
		routerUsage:     ctxUsage{Used: 96000, Window: 200000},
		routerTurns:     4,
		routerTurnKnown: true,
	}

	sp.mu.Lock()
	mid := sp.snapshotRouterMeterLocked(false)
	fresh := sp.snapshotRouterMeterLocked(true)
	sp.mu.Unlock()

	if mid.Usage.Used != 96000 || mid.Usage.Window != 200000 {
		t.Fatalf("mid.Usage = %+v, want Used=96000 Window=200000", mid.Usage)
	}
	if mid.RotateCap != 120000 {
		t.Fatalf("mid.RotateCap = %d, want 120000 (60%% of 200k)", mid.RotateCap)
	}
	if mid.Turn != 5 {
		t.Fatalf("mid.Turn = %d, want 5", mid.Turn)
	}
	wantWorkers := routerWorkerCounts{
		Known:   true,
		Working: 5, // working + starting + waiting + retrying + empty-agent
		Idle:    2, // idle + done
		Blocked: 1,
		Errored: 1,
		Unknown: 1,
	}
	if mid.Workers != wantWorkers {
		t.Fatalf("mid.Workers = %+v, want %+v", mid.Workers, wantWorkers)
	}

	// Fresh session must drop stale ctx usage and report turn 1.
	if fresh.Usage != (ctxUsage{}) || fresh.RotateCap != 0 {
		t.Fatalf("fresh usage/cap = %+v / %d, want zero", fresh.Usage, fresh.RotateCap)
	}
	if fresh.Turn != 1 {
		t.Fatalf("fresh.Turn = %d, want 1", fresh.Turn)
	}
	if fresh.Workers != wantWorkers {
		t.Fatalf("fresh.Workers = %+v, want %+v", fresh.Workers, wantWorkers)
	}

	// Unknown turn count (e.g. adopted session without persisted Turns) omits turn.
	sp.mu.Lock()
	sp.routerTurnKnown = false
	sp.st.Settings.RotatePct = -1 // disabled auto-handover
	adopted := sp.snapshotRouterMeterLocked(false)
	sp.mu.Unlock()
	if adopted.Turn != 0 {
		t.Fatalf("adopted.Turn = %d, want 0", adopted.Turn)
	}
	if adopted.RotateCap != 0 {
		t.Fatalf("adopted.RotateCap = %d, want 0 when RotatePct < 0", adopted.RotateCap)
	}
}

func TestFormatRouterEventHeader(t *testing.T) {
	t.Parallel()

	if got := formatRouterEventHeader(1, routerMeter{}); got != "[collie] 1 new event" {
		t.Fatalf("single empty meter = %q", got)
	}
	if got := formatRouterEventHeader(3, routerMeter{}); got != "[collie] 3 new events (batched)" {
		t.Fatalf("batched empty meter = %q", got)
	}
	m := routerMeter{
		Usage:     ctxUsage{Used: 90000, Window: 200000},
		RotateCap: 120000,
		Workers:   routerWorkerCounts{Known: true, Working: 1},
		Turn:      4,
	}
	want := "[collie] 2 new events (batched) · ctx 75% (90k/120k) · workers 1 working · turn 4"
	if got := formatRouterEventHeader(2, m); got != want {
		t.Fatalf("batched with meter = %q, want %q", got, want)
	}
}

func TestDeliverBoundRouterMeterEndToEnd(t *testing.T) {
	dir := t.TempDir()
	driver := newStubRouterDriver("router-meter-session-1")
	_, sp := newRouterEngineTestSuper(t, dir, func() EngineDriver { return driver })
	ctx := context.Background()

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.st.Workers["wk-1"] = &Worker{Name: "wk-1", Kind: "codex", Status: "working"}
	sp.mu.Unlock()

	target := &Machine{ID: "", Name: "hub", Local: true, Online: true}
	resumed, err := sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "", "")
	if err != nil {
		t.Fatalf("openRouterEngine: %v", err)
	}
	if resumed {
		t.Fatalf("expected fresh open, got resumed=true")
	}

	sp.mu.Lock()
	sp.routerFresh = true
	// Seed stale usage to verify fresh turn suppresses it.
	sp.routerUsage = ctxUsage{Used: 80000, Window: 200000}
	pane := sp.routerEngine.liveView().Pane
	sp.mu.Unlock()

	// Turn 1 (fresh): static sessionStart() stays intact at the top, followed by
	// dynamic header without stale ctx and with turn 1.
	sp.ensureMemory()
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{Role: "collie", Thread: mainThread, Text: "latest snapshot"})
	sp.mu.Unlock()
	t1 := sp.Ingest("chat", mainThread, "you", "hello fresh", "", "", "")
	sp.deliverBound(ctx, routerName, pane, []*Trigger{t1}, nil)

	driver.clearActiveTurn()
	sp.mu.Lock()
	sp.routerEngine.Status = "idle"
	sp.routerEngine.ActiveTurnID = ""
	sp.routerUsage = ctxUsage{Used: 96000, Window: 200000}
	sp.mu.Unlock()

	// Turn 2: scaled against effective handover cap (60% of 200k = 120k -> 80%).
	t2 := sp.Ingest("chat", mainThread, "you", "second turn", "", "", "")
	sp.deliverBound(ctx, routerName, pane, []*Trigger{t2}, nil)

	driver.clearActiveTurn()
	sp.mu.Lock()
	sp.routerEngine.Status = "idle"
	sp.routerEngine.ActiveTurnID = ""
	sp.st.Settings.RotatePct = -1 // disable automatic handover -> raw window 200k (48%)
	sp.mu.Unlock()

	// Turn 3: disabled auto-handover falls back to raw model window.
	t3 := sp.Ingest("chat", mainThread, "you", "third turn", "", "", "")
	sp.deliverBound(ctx, routerName, pane, []*Trigger{t3}, nil)

	driver.mu.Lock()
	sent := append([]string(nil), driver.sentTexts...)
	driver.mu.Unlock()

	if len(sent) != 3 {
		t.Fatalf("sentTexts = %d, want 3", len(sent))
	}

	// Verify static prefix untouched on turn 1, meter only on dynamic header line.
	if !strings.Contains(sent[0], "latest snapshot") || strings.Contains(sent[1]+sent[2], inlineStart) {
		t.Fatal("fresh snapshot missing or repeated")
	}
	staticPrefix := sp.sessionStart(sp.writeMessages()) + "\n"
	if !strings.HasPrefix(sent[0], staticPrefix) {
		t.Fatalf("turn 1 must preserve static sessionStart prefix verbatim:\ngot:\n%s", sent[0])
	}
	afterStatic := strings.TrimPrefix(sent[0], staticPrefix)
	wantTurn1 := "[collie] 1 new event · workers 1 working · turn 1\n"
	if !strings.HasPrefix(afterStatic, wantTurn1) {
		t.Fatalf("turn 1 dynamic header mismatch:\nwant prefix: %q\ngot:\n%s", wantTurn1, afterStatic)
	}

	wantTurn2 := "[collie] 1 new event · ctx 80% (96k/120k) · workers 1 working · turn 2\n"
	if !strings.HasPrefix(sent[1], wantTurn2) {
		t.Fatalf("turn 2 dynamic header mismatch:\nwant prefix: %q\ngot:\n%s", wantTurn2, sent[1])
	}

	wantTurn3 := "[collie] 1 new event · ctx 48% (96k/200k) · workers 1 working · turn 3\n"
	if !strings.HasPrefix(sent[2], wantTurn3) {
		t.Fatalf("turn 3 dynamic header mismatch:\nwant prefix: %q\ngot:\n%s", wantTurn3, sent[2])
	}

	// Verify persisted session recorded Turns = 3 so a Hub restart resumes cleanly.
	sp.mu.Lock()
	saved := sp.loadRouterEngineSessionLocked()
	sp.mu.Unlock()
	if saved.Turns != 3 {
		t.Fatalf("persisted routerEngineSession.Turns = %d, want 3", saved.Turns)
	}
}

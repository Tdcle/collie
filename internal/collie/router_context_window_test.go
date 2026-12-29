package collie

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRouterSafetyHeadroom(t *testing.T) {
	for _, tc := range []struct{ window, compact, pct, cap, want int }{
		{200000, 0, 60, 272000, 120000},
		{512000, 409600, 75, 272000, 272000},
		{512000, 409600, 75, 0, 335872},
		{1000000, 350000, 60, 0, 287000},
		{1000000, 0, 60, 0, 600000},
		{200000, 200000, 80, 272000, 150000},
		{8000, 8000, 95, 0, 5600},
		{0, 10001, 60, 0, 7001},
		{0, 0, 60, 272000, 120000},
		{512000, 409600, 0, 272000, 0},
	} {
		u := ctxUsage{Window: tc.window, AutoCompactWindow: tc.compact}
		if got := effectiveRouterRotateTokensWithCap(u, tc.pct, tc.cap); got != tc.want {
			t.Errorf("%+v: got %d", tc, got)
		}
	}
	t.Setenv("COLLIE_ROTATE_MAX_TOKENS", "off")
	if resolveRotateMaxTokens(0) != 0 || resolveRotateMaxTokens(300000) != 300000 {
		t.Fatal("explicit cap must win")
	}
	t.Setenv("COLLIE_ROTATE_MAX_TOKENS", "320000")
	if resolveRotateMaxTokens(0) != 320000 || resolveRotateMaxTokens(-1) != 0 {
		t.Fatal("env/disable precedence")
	}
	t.Setenv("COLLIE_ROTATE_MAX_TOKENS", "invalid")
	if resolveRotateMaxTokens(0) != 272000 {
		t.Fatal("default cap")
	}
}

func TestRouterPreemptionDistinguishesSoftCap(t *testing.T) {
	t.Parallel()
	u := ctxUsage{Window: 1000000, Used: 180000, AutoCompactWindow: 350000}
	f, _ := setupHandoverTestEnv(t, u, time.Now())
	sp := f.sp
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.st.Settings.RotateMaxTokens = 180000
	sp.routerUsage = u
	a := sp.routerEngine.liveView()
	if sp.shouldPreemptForHardHandoverLocked(a, u) || sp.snapshotRouterMeterLocked(false).RotateCap != 180000 {
		t.Fatal("soft cap should affect the meter but preserve human priority")
	}
	u.Used = 287000
	if !sp.shouldPreemptForHardHandoverLocked(a, u) {
		t.Fatal("compaction safety threshold must preempt even human messages")
	}
	u.Used = 180000
	sp.st.Settings.RotateMaxTokens = -1
	if sp.shouldPreemptForHardHandoverLocked(a, u) || sp.snapshotRouterMeterLocked(false).RotateCap != 287000 {
		t.Fatal("disabled soft ceiling should retain compaction margin")
	}
}

func TestCodexConfigWindowAndProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	raw := `profile = "large"
model_context_window = 1_000_000
model_auto_compact_token_limit = 350_000 # safety
[profiles.large]
model_context_window = 512_000
model_auto_compact_token_limit = 409_600
[profiles."small"]
model_context_window = 200_000
model_auto_compact_token_limit = 175_000
[projects.other]
model_context_window = 8_000
[[providers]]
model_auto_compact_token_limit = 9_000
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	srv := Server{home: t.TempDir()}
	for _, tc := range []struct {
		argv            []string
		window, compact int
	}{
		{nil, 512000, 409600},
		{[]string{"-p", "small", "--config=model_auto_compact_token_limit=100_000"}, 200000, 100000},
		{[]string{"--profile=missing", "-c", "model_context_window=800_000"}, 800000, 350000},
		{[]string{"-c", `profile="small"`, "-c", "model_auto_compact_token_limit=8__000"}, 200000, 175000},
	} {
		got := codexWindowConfig(srv.codexHome(), codexWindowArgs(tc.argv)).apply(ctxUsage{})
		if got.Window != tc.window || got.AutoCompactWindow != tc.compact {
			t.Errorf("%v: %+v", tc.argv, got)
		}
	}
	if u := codexWindowConfig(home, codexLimits{}).apply(ctxUsage{Window: 200000}); u.AutoCompactWindow != 0 || u.Window != 200000 {
		t.Fatal("live window must win", u)
	}
}

func TestRouterHandoverBeforeQueuedDispatch(t *testing.T) {
	t.Setenv("COLLIE_ROTATE_MAX_TOKENS", "")
	for _, tc := range []struct {
		source string
		used   int
		rotate bool
	}{{"chat", 272000, false}, {"timer", 272000, true}, {"chat", 287000, true}} {
		f := newRuntimeFixture(t)
		sp := f.sp
		sp.mu.Lock()
		sp.routerLaunchAt = time.Now().Add(-10 * time.Minute)
		sp.routerEngine.LastUsage = ctxUsage{Used: tc.used, Window: 1000000, AutoCompactWindow: 350000}
		sp.routerAskedAt = time.Now().Add(-5 * time.Second)
		queued := sp.ingestLocked(tc.source, mainThread, "you", "queued turn", "", routerName, "")
		sp.mu.Unlock()
		sp.tick(t.Context())
		sp.mu.Lock()
		rotating, stillQueued := sp.handover != nil, queued.Status == "queued"
		sp.mu.Unlock()
		if rotating != tc.rotate || stillQueued != tc.rotate {
			t.Errorf("%+v: rotating=%v queued=%v", tc, rotating, stillQueued)
		}
	}
}

func TestNativeCodexRouterReportsConfigLimits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_context_window=512000\nmodel_auto_compact_token_limit=350000\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d := mockDriver("completion-completed", t.TempDir())
	ctx := engineTestContext(t)
	defer d.Close(ctx)
	ref, err := d.Open(ctx, OpenSpec{WorkerID: routerName, HandleID: "router", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[Ready](t, ctx, d)
	if _, err = d.Send(ctx, SendSpec{SessionRef: ref, Text: "test"}); err != nil {
		t.Fatal(err)
	}
	u := routerUsageFromEngine(nextEngineEvent[TurnCompleted](t, ctx, d).Usage)
	if u.Window != 512000 || u.AutoCompactWindow != 350000 {
		t.Fatal(u)
	}
}

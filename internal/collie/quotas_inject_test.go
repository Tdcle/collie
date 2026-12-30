package collie

import (
	"context"
	"strings"
	"testing"
	"time"
)

func saveAndRestoreHubQuotaState(t *testing.T) {
	t.Helper()
	hubQuotaState.Lock()
	oldAt := hubQuotaState.at
	oldRefreshing := hubQuotaState.refreshing
	oldOnline := hubQuotaState.online
	oldList := append([]MachineQuota(nil), hubQuotaState.list...)
	oldMap := make(map[string]MachineQuota, len(hubQuotaState.lastMap))
	for k, v := range hubQuotaState.lastMap {
		oldMap[k] = v
	}
	hubQuotaState.Unlock()

	t.Cleanup(func() {
		hubQuotaState.Lock()
		hubQuotaState.at = oldAt
		hubQuotaState.refreshing = oldRefreshing
		hubQuotaState.online = oldOnline
		hubQuotaState.list = oldList
		hubQuotaState.lastMap = oldMap
		hubQuotaState.Unlock()
	})
}

func TestFormatMachineQuotaBriefVariants(t *testing.T) {
	t.Parallel()
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 12, 30, 0, 0, cst)
	reset5h := "2026-12-30T08:30:00Z"     // 16:30 CST
	resetWeekly := "2027-01-06T08:30:00Z" // 01-06 16:30 CST
	neg := false

	cases := []struct {
		name string
		mq   MachineQuota
		want string
	}{
		{
			name: "multi_engine_healthy_codex_and_agy",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "ok", UpdatedAt: now, Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 78, ResetsAt: reset5h},
						{ID: "codex-secondary", WindowMins: 10080, RemainingPct: 90, ResetsAt: resetWeekly},
					}},
					{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, UpdatedAt: now, Buckets: []QuotaBucket{
						{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 79, ResetsAt: reset5h},
						{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78, ResetsAt: resetWeekly},
						{ID: "3p-5h", Label: "Claude / GPT · 5 小时窗口", WindowMins: 300, RemainingPct: 100, ResetsAt: reset5h},
						{ID: "3p-weekly", Label: "Claude / GPT · 每周额度", WindowMins: 10080, RemainingPct: 100, ResetsAt: resetWeekly},
					}},
				},
			},
			want: "codex=78%,agy=79%/w78%",
		},
		{
			name: "codex_low_quota_with_and_without_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 18, ResetsAt: reset5h},
					}},
				},
			},
			want: "codex=18%(reset 16:30)",
		},
		{
			name: "codex_low_quota_without_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 18},
					}},
				},
			},
			want: "codex=18%",
		},
		{
			name: "codex_zero_5h_with_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 0, ResetsAt: reset5h},
					}},
				},
			},
			want: "codex=0%[OUT 16:30]",
		},
		{
			name: "codex_zero_without_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 0},
					}},
				},
			},
			want: "codex=0%[OUT]",
		},
		{
			name: "codex_zero_weekly_with_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{
						{ID: "codex-secondary", WindowMins: 10080, RemainingPct: 0, ResetsAt: resetWeekly},
					}},
				},
			},
			want: "codex=0%[OUT 01-06 16:30]",
		},
		{
			name: "codex_both_zero_prefers_later_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 0, ResetsAt: reset5h},
						{ID: "codex-secondary", WindowMins: 10080, RemainingPct: 0, ResetsAt: resetWeekly},
					}},
				},
			},
			want: "codex=0%[OUT 01-06 16:30]",
		},
		{
			name: "codex_exhausted_without_buckets",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "exhausted"},
				},
			},
			want: "codex=[OUT]",
		},
		{
			name: "codex_spark_zero_does_not_mask_main_codex",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 80, ResetsAt: reset5h},
						{ID: "codex_spark-primary", Model: "gpt-5.3-codex-spark", WindowMins: 300, RemainingPct: 0, ResetsAt: reset5h},
					}},
				},
			},
			want: "codex=80%[OUT 16:30]",
		},
		{
			name: "agy_5h_exhausted_with_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
						{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 0, ResetsAt: reset5h},
						{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78, ResetsAt: resetWeekly},
					}},
				},
			},
			want: "agy=0%[OUT 16:30]/w78%",
		},
		{
			name: "agy_weekly_exhausted_without_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
						{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 94},
						{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 0},
					}},
				},
			},
			want: "agy=94%/w0%[OUT]",
		},
		{
			name: "agy_low_5h_with_reset",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
						{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 22, ResetsAt: reset5h},
						{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78, ResetsAt: resetWeekly},
					}},
				},
			},
			want: "agy=22%(reset 16:30)/w78%",
		},
		{
			name: "agy_healthy_gemini_and_exhausted_3p",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
						{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 79, ResetsAt: reset5h},
						{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78, ResetsAt: resetWeekly},
						{ID: "3p-5h", Label: "Claude / GPT · 5 小时窗口", WindowMins: 300, RemainingPct: 0, ResetsAt: reset5h},
						{ID: "3p-weekly", Label: "Claude / GPT · 每周额度", WindowMins: 10080, RemainingPct: 50, ResetsAt: resetWeekly},
					}},
				},
			},
			want: "agy=79%/w78%(3p:0%[OUT 16:30]/w50%)",
		},
		{
			name: "agy_3p_only",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
						{ID: "3p-weekly", Label: "Claude / GPT · 每周额度", WindowMins: 10080, RemainingPct: 51.2},
					}},
				},
			},
			want: "agy=3p:w51.2%",
		},
		{
			name: "agy_legacy_bucket",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "agy", Status: "ok", Buckets: []QuotaBucket{
						{ID: "agy-legacy-Gemini", Label: "Gemini", RemainingPct: 94},
					}},
				},
			},
			want: "agy=94%",
		},
		{
			name: "filters_unsupported_error_offline_app_keeps_valid",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "ok", UpdatedAt: now, Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 82},
					}},
					{Kind: "claude", Status: "unsupported", UpdatedAt: now},
					{Kind: "gemini", Status: "error", UpdatedAt: now},
					{Kind: "agy", Status: "offline_app", UpdatedAt: now},
				},
			},
			want: "codex=82%",
		},
		{
			name: "api_key_unauthed_balances",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "openai", Status: "api_key"},
					{Kind: "agy", Status: "unauthed"},
					{Kind: "claude", Status: "exhausted", Balance: "¥ -2.17", BalanceOK: &neg},
					{Kind: "other", Status: "balance", Balance: "$ 12.50"},
				},
			},
			want: "openai=api_key,agy=unauthed,claude=UNAVAILABLE(¥ -2.17),other=$12.50",
		},
		{
			name: "expired_snapshot_omitted_recent_stale_preserved",
			mq: MachineQuota{
				Agents: []AgentQuota{
					{Kind: "codex", Status: "ok", UpdatedAt: now.Add(-(quotaStaleMaxAge + time.Minute)), Buckets: []QuotaBucket{
						{ID: "codex-primary", WindowMins: 300, RemainingPct: 80},
					}},
					{Kind: "agy", Status: "ok", Stale: true, UpdatedAt: now.Add(-15 * time.Minute), Buckets: []QuotaBucket{
						{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 79},
						{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78},
					}},
				},
			},
			want: "agy=79%/w78%",
		},
		{
			name: "empty_agents",
			mq:   MachineQuota{},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatMachineQuotaBrief(tc.mq, nil, now, cst); got != tc.want {
				t.Fatalf("formatMachineQuotaBrief() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOnlineQuotasSummaryReadOnlyAndFiltering(t *testing.T) {
	saveAndRestoreHubQuotaState(t)

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 12, 30, 0, 0, cst)
	reset5h := "2026-12-30T08:30:00Z"     // 16:30 CST
	resetWeekly := "2027-01-06T08:30:00Z" // 01-06 16:30 CST

	f := newFleet("hub-host", t.TempDir())
	f.bins = map[string]string{"codex": "codex", "agy": "agy"}
	f.mu.Lock()
	f.remote["win"] = &Machine{ID: "win", Name: "Win", Online: true, Agents: []string{"codex", "agy", "claude"}}
	f.remote["mac"] = &Machine{ID: "mac", Name: "Mac", Online: false, Agents: []string{"codex"}}
	f.mu.Unlock()

	srv := &Server{home: t.TempDir(), fleet: f}

	hubQuotaState.Lock()
	hubQuotaState.at = time.Time{}
	hubQuotaState.refreshing = false
	hubQuotaState.lastMap = map[string]MachineQuota{}
	hubQuotaState.Unlock()

	// Empty cache returns "" and must not initiate any background refresh probe.
	if got := srv.formatOnlineQuotasSummary(now, cst); got != "" {
		t.Fatalf("empty cache summary = %q, want empty", got)
	}
	hubQuotaState.Lock()
	refreshing := hubQuotaState.refreshing
	hubQuotaState.Unlock()
	if refreshing {
		t.Fatal("formatOnlineQuotasSummary triggered a background refresh probe")
	}

	hubQuotaState.Lock()
	hubQuotaState.lastMap = map[string]MachineQuota{
		"hub": {
			ID: "hub", Name: "Hub", Online: true, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 88}}},
				{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
					{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 79, ResetsAt: reset5h},
					{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78, ResetsAt: resetWeekly},
				}},
			},
		},
		"win": {
			ID: "win", Name: "Win", Online: true, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 0, ResetsAt: reset5h}}},
				{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
					{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 94, ResetsAt: reset5h},
					{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 98, ResetsAt: resetWeekly},
				}},
				{Kind: "claude", Status: "unsupported"},
			},
		},
		"mac": {
			ID: "mac", Name: "Mac", Online: false, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 50}}},
			},
		},
	}
	hubQuotaState.Unlock()

	want := "hub: codex=88%,agy=79%/w78% | Win: codex=0%[OUT 16:30],agy=94%/w98%"
	got := srv.formatOnlineQuotasSummary(now, cst)
	if got != want {
		t.Fatalf("formatOnlineQuotasSummary() = %q, want %q", got, want)
	}
	if strings.Contains(got, "Mac") || strings.Contains(got, "claude") || strings.Contains(got, "UNKNOWN") || strings.Contains(got, "\n") {
		t.Fatalf("unexpected noise or offline node in summary: %q", got)
	}
	hubQuotaState.Lock()
	refreshing = hubQuotaState.refreshing
	hubQuotaState.Unlock()
	if refreshing {
		t.Fatal("formatOnlineQuotasSummary triggered a background refresh probe with populated cache")
	}
}

func TestFormatRouterEventHeaderWithQuotas(t *testing.T) {
	t.Parallel()

	if got := formatRouterEventHeader(1, routerMeter{Turn: 1}); got != "[collie] 1 new event · turn 1" {
		t.Fatalf("empty quotas header = %q", got)
	}

	m := routerMeter{
		Usage:     ctxUsage{Used: 54000, Window: 200000},
		RotateCap: 120000,
		Workers:   routerWorkerCounts{Known: true, Working: 1},
		Turn:      4,
		Quotas:    "hub: codex=88%,agy=79%/w78% | Win: codex=0%[OUT 16:30],agy=94%/w98%",
	}
	want := "[collie] 2 new events (batched) · ctx 45% (54k/120k) · workers 1 working · turn 4\n[quotas] hub: codex=88%,agy=79%/w78% | Win: codex=0%[OUT 16:30],agy=94%/w98%"
	if got := formatRouterEventHeader(2, m); got != want {
		t.Fatalf("header with quotas = %q, want %q", got, want)
	}
}

func TestDeliverBoundRouterEventHeaderQuotaInjection(t *testing.T) {
	saveAndRestoreHubQuotaState(t)

	dir := t.TempDir()
	driver := newStubRouterDriver("router-quota-session-1")
	srv, sp := newRouterEngineTestSuper(t, dir, func() EngineDriver { return driver })
	srv.fleet = newFleet("hub", dir)
	srv.fleet.bins = map[string]string{"codex": "codex", "agy": "agy"}
	srv.fleet.mu.Lock()
	srv.fleet.remote["win"] = &Machine{ID: "win", Name: "Win", Online: true, Agents: []string{"codex", "agy", "claude"}}
	srv.fleet.remote["mac"] = &Machine{ID: "mac", Name: "Mac", Online: false, Agents: []string{"codex"}}
	srv.fleet.mu.Unlock()

	ctx := context.Background()
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.mu.Unlock()

	target := &Machine{ID: "", Name: "hub", Local: true, Online: true}
	if _, err := sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "", ""); err != nil {
		t.Fatalf("openRouterEngine: %v", err)
	}
	sp.mu.Lock()
	pane := sp.routerEngine.liveView().Pane
	sp.mu.Unlock()

	// Turn 1: empty cache omits [quotas] line completely.
	hubQuotaState.Lock()
	hubQuotaState.at = time.Time{}
	hubQuotaState.lastMap = map[string]MachineQuota{}
	hubQuotaState.Unlock()

	t1 := sp.Ingest("chat", mainThread, "you", "first check", "", "", "")
	sp.deliverBound(ctx, routerName, pane, []*Trigger{t1}, nil)

	driver.clearActiveTurn()
	sp.mu.Lock()
	sp.routerEngine.Status = "idle"
	sp.routerEngine.ActiveTurnID = ""
	sp.routerUsage = ctxUsage{Used: 54000, Window: 200000}
	sp.mu.Unlock()

	// Turn 2: seeded cache injects single [quotas] line immediately after [collie] line.
	now := time.Now()
	resetAt := now.Add(4 * time.Hour).UTC().Format(time.RFC3339)
	wantReset := now.Add(4 * time.Hour).In(time.Local).Format("15:04")
	hubQuotaState.Lock()
	hubQuotaState.at = now
	hubQuotaState.lastMap = map[string]MachineQuota{
		"hub": {
			ID: "hub", Name: "Hub", Online: true, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 88}}},
				{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
					{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 79, ResetsAt: resetAt},
					{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78},
				}},
			},
		},
		"win": {
			ID: "win", Name: "Win", Online: true, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 0, ResetsAt: resetAt}}},
				{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
					{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 94},
					{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 98},
				}},
				{Kind: "claude", Status: "unsupported"},
			},
		},
		"mac": {
			ID: "mac", Name: "Mac", Online: false, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 50}}},
			},
		},
	}
	hubQuotaState.Unlock()

	t2 := sp.Ingest("chat", mainThread, "you", "second check", "", "", "")
	sp.deliverBound(ctx, routerName, pane, []*Trigger{t2}, nil)

	driver.mu.Lock()
	sent := append([]string(nil), driver.sentTexts...)
	driver.mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("sentTexts = %d, want 2", len(sent))
	}
	if strings.Contains(sent[0], "[quotas]") {
		t.Fatalf("turn 1 should omit [quotas] when cache is empty:\n%s", sent[0])
	}
	lines := strings.Split(sent[1], "\n")
	if len(lines) < 2 {
		t.Fatalf("turn 2 prompt too short:\n%s", sent[1])
	}
	wantQuotaLine := "[quotas] hub: codex=88%,agy=79%/w78% | Win: codex=0%[OUT " + wantReset + "],agy=94%/w98%"
	if !strings.HasPrefix(lines[0], "[collie] 1 new event") {
		t.Fatalf("turn 2 line 0 = %q", lines[0])
	}
	if lines[1] != wantQuotaLine {
		t.Fatalf("turn 2 line 1 = %q, want %q", lines[1], wantQuotaLine)
	}
	t.Logf("REAL EVENT HEADER:\n%s\n%s", lines[0], lines[1])
}

func TestCollieListAndDetailsIncludeAgyAndOut(t *testing.T) {
	saveAndRestoreHubQuotaState(t)

	dir := t.TempDir()
	home := t.TempDir()
	f := newFleet("hub", home)
	f.bins = map[string]string{"codex": "codex", "agy": "agy"}
	f.mu.Lock()
	f.remote["win"] = &Machine{ID: "win", Name: "Win", Home: `C:\Users\win`, Online: true, Agents: []string{"codex", "agy", "claude"}}
	f.remote["mac"] = &Machine{ID: "mac", Name: "Mac", Home: "/Users/mac", Online: false, Agents: []string{"codex"}}
	f.mu.Unlock()

	srv := &Server{home: home, fleet: f}
	sp := openTestSuper(t, srv, dir)
	srv.sup = sp

	now := time.Now()
	resetAt := now.Add(3 * time.Hour).UTC().Format(time.RFC3339)
	wantReset := now.Add(3 * time.Hour).In(time.Local).Format("15:04")

	hubQuotaState.Lock()
	hubQuotaState.at = now
	hubQuotaState.lastMap = map[string]MachineQuota{
		"hub": {
			ID: "hub", Name: "Hub", Online: true, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 78}}},
				{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
					{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 79, ResetsAt: resetAt},
					{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 78},
				}},
			},
		},
		"win": {
			ID: "win", Name: "Win", Online: true, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "exhausted", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 0, ResetsAt: resetAt}}},
				{Kind: "agy", Status: "ok", Source: agyQuotaSummarySource, Buckets: []QuotaBucket{
					{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", WindowMins: 300, RemainingPct: 24, ResetsAt: resetAt},
					{ID: "gemini-weekly", Label: "Gemini · 每周额度", WindowMins: 10080, RemainingPct: 91},
				}},
				{Kind: "claude", Status: "unsupported"},
			},
		},
		"mac": {
			ID: "mac", Name: "Mac", Online: false, UpdatedAt: now,
			Agents: []AgentQuota{
				{Kind: "codex", Status: "ok", Buckets: []QuotaBucket{{ID: "codex-primary", WindowMins: 300, RemainingPct: 60}}},
			},
		},
	}
	hubQuotaState.Unlock()

	listOut := sp.List()
	detailsOut := sp.list(listOptions{details: true})

	for label, out := range map[string]string{"list": listOut, "list --details": detailsOut} {
		for _, want := range []string{
			"codex=78%,agy=79%/w78%",
			"codex=0%[OUT " + wantReset + "],agy=24%(reset " + wantReset + ")/w91%",
			"[OUT]/UNAVAILABLE/EXHAUSTED",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s missing %q:\n%s", label, want, out)
			}
		}
		for _, forbid := range []string{"claude=UNKNOWN", "codex=60%"} {
			if strings.Contains(out, forbid) {
				t.Fatalf("%s must not contain %q:\n%s", label, forbid, out)
			}
		}
	}
	if !strings.Contains(detailsOut, "quotas=codex=78%,agy=79%/w78%") {
		t.Fatalf("list --details missing hub quotas= field:\n%s", detailsOut)
	}
	if !strings.Contains(detailsOut, "quotas=codex=0%[OUT "+wantReset+"],agy=24%(reset "+wantReset+")/w91%") {
		t.Fatalf("list --details missing win quotas= field:\n%s", detailsOut)
	}
	t.Logf("REAL COLLIE LIST:\n%s", listOut)
	t.Logf("REAL COLLIE LIST --DETAILS:\n%s", detailsOut)
}

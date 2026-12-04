package collie

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseCodexRateLimitsAndRolloutFallback(t *testing.T) {
	raw := json.RawMessage(`{
		"ordinaryUsageAllowed": true,
		"rateLimits": {
			"limitId": "codex",
			"primary": {"usedPercent": 51, "windowDurationMins": 10080, "resetsAt": 1795414986},
			"secondary": null,
			"planType": "prolite"
		},
		"rateLimitsByLimitId": {
			"codex": {
				"limitId": "codex",
				"primary": {"usedPercent": 51, "windowDurationMins": 10080, "resetsAt": 1795414986},
				"secondary": {"usedPercent": 20, "windowDurationMins": 300, "resetsAt": 1795400000},
				"planType": "prolite"
			},
			"codex_spark": {
				"limitId": "codex_spark",
				"limitName": "GPT-5.3 Spark",
				"normalModelSlug": "gpt-5.3-codex-spark",
				"primary": {"usedPercent": 15, "windowDurationMins": 300, "resetsAt": 1795400000},
				"planType": "prolite"
			}
		},
		"rateLimitResetCredits": {"availableCount": 2}
	}`)
	q, ok := parseCodexRateLimitsResponse(raw)
	if !ok {
		t.Fatal("expected parseCodexRateLimitsResponse ok=true")
	}
	if q.Plan != "Pro Lite" || q.ResetCredits != 2 || q.Status != "ok" {
		t.Fatalf("unexpected codex quota meta: %+v", q)
	}
	if len(q.Buckets) != 3 {
		t.Fatalf("expected 3 buckets, got %d: %+v", len(q.Buckets), q.Buckets)
	}
	if q.Buckets[0].Label != "每周额度" || q.Buckets[0].RemainingPct != 49 {
		t.Fatalf("unexpected primary bucket: %+v", q.Buckets[0])
	}
	if q.Buckets[1].Label != "5 小时窗口" || q.Buckets[1].RemainingPct != 80 {
		t.Fatalf("unexpected secondary bucket: %+v", q.Buckets[1])
	}
	if q.Buckets[2].Label != "GPT-5.3 Spark · 5 小时窗口" || q.Buckets[2].RemainingPct != 85 {
		t.Fatalf("unexpected spark bucket: %+v", q.Buckets[2])
	}

	// Test rollout JSONL fallback
	tmp := t.TempDir()
	sdir := filepath.Join(tmp, "sessions", "2026", "11", "23")
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"timestamp":"2026-11-23T05:55:58.645Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":46.0,"window_minutes":10080,"resets_at":1795414985},"plan_type":"prolite"}}}` + "\n"
	if err := os.WriteFile(filepath.Join(sdir, "rollout-1.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, ts, found := readLatestCodexRolloutRateLimits(tmp)
	if !found || ts.IsZero() {
		t.Fatalf("expected rollout rate_limits found=true, got found=%v ts=%v", found, ts)
	}
	if snap.Primary == nil || snap.Primary.used() != 46.0 || snap.plan() != "Pro Lite" {
		t.Fatalf("unexpected rollout snapshot: %+v", snap)
	}
}

func TestAgySharedQuotaWindows(t *testing.T) {
	status := json.RawMessage(`{"userStatus":{"userTier":{"name":"Google AI Pro"},"cascadeModelConfigData":{
		"clientModelConfigs":[{"label":"Gemini Flash","quotaInfo":{"remainingFraction":0.40}}]}}}`)
	summary := json.RawMessage(`{"response":{"groups":[
		{"displayName":"Gemini Models","buckets":[
			{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0.9804933,"resetTime":"2026-12-06T08:02:48Z"},
			{"bucketId":"gemini-5h","window":"5h","remainingFraction":0.93986666,"resetTime":"2026-11-29T13:02:48Z"}]},
		{"displayName":"Claude and GPT models","buckets":[
			{"bucketId":"3p-weekly","window":"weekly","remainingFraction":1,"resetTime":"2026-12-06T08:30:05Z"},
			{"bucketId":"3p-5h","window":"5h","remainingFraction":1,"resetTime":"2026-11-29T13:30:05Z"}]}
	]}}`)
	q := parseAgyQuota(status, summary)
	if q.Plan != "Google AI Pro" || q.Status != "ok" || q.Note != "" || len(q.Buckets) != 4 {
		t.Fatalf("unexpected shared quota: %+v", q)
	}
	want := []QuotaBucket{
		{ID: "gemini-weekly", Label: "Gemini · 每周额度", RemainingPct: 98, UsedPct: 2, WindowMins: 10080, ResetsAt: "2026-12-06T08:02:48Z"},
		{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", RemainingPct: 94, UsedPct: 6, WindowMins: 300, ResetsAt: "2026-11-29T13:02:48Z"},
		{ID: "3p-weekly", Label: "Claude / GPT · 每周额度", RemainingPct: 100, WindowMins: 10080, ResetsAt: "2026-12-06T08:30:05Z"},
		{ID: "3p-5h", Label: "Claude / GPT · 5 小时窗口", RemainingPct: 100, WindowMins: 300, ResetsAt: "2026-11-29T13:30:05Z"},
	}
	for i, b := range q.Buckets {
		if b != want[i] {
			t.Errorf("bucket %d = %+v, want %+v", i, b, want[i])
		}
	}
}

func TestAgyPartialQuota(t *testing.T) {
	for _, tc := range []struct {
		name, buckets, status, note string
		count                       int
	}{
		{"weekly only", `{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":1}`, "ok", "", 1},
		{"short only", `{"bucketId":"gemini-5h","window":"5h","remainingFraction":0.8}`, "ok", "Gemini · 每周额度暂未提供剩余比例", 1},
		{"missing percentage", `{"bucketId":"gemini-weekly","window":"weekly","remainingAmount":"6"}`, "unsupported", "Gemini · 每周额度暂未提供剩余比例", 0},
		{"explicit zero", `{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0},{"bucketId":"gemini-5h","window":"5h","remainingFraction":1}`, "exhausted", "", 2},
		{"disabled", `{"bucketId":"gemini-5h","window":"5h","disabled":true,"remainingFraction":0},{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":1}`, "ok", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := parseAgyQuota(nil, json.RawMessage(`{"response":{"groups":[{"displayName":"Gemini Models","buckets":[`+tc.buckets+`]}]}}`))
			if q.Status != tc.status || q.Note != tc.note || len(q.Buckets) != tc.count {
				t.Fatalf("unexpected quota: %+v", q)
			}
		})
	}
}

func TestAgyQuotaCommandDisablesAutoUpdate(t *testing.T) {
	const key = "AGY_CLI_DISABLE_AUTO_UPDATE"
	t.Setenv(key, "false")
	cmd := agyQuotaCommand(t.Context(), "agy", "usage", "--json")
	env := cmd.Environ()
	if !slices.Contains(env, key+"=true") || slices.Contains(env, key+"=false") {
		t.Fatal("quota command did not override the inherited updater setting")
	}
	if os.Getenv(key) != "false" {
		t.Fatal("quota command changed the parent process environment")
	}
}

func TestAgyCLIQuota(t *testing.T) {
	q := parseAgyCLIQuota([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0},{"id":"gemini-5h","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0.512}]}]}}}`))
	if q.Status != "ok" || q.Source != agyQuotaSummarySource || len(q.Buckets) != 3 || q.Buckets[0].RemainingPct != 0 || q.Buckets[1].ResetsAt != "" || q.Buckets[2].RemainingPct != 51.2 {
		t.Fatalf("CLI quota: %+v", q)
	}
	if q := parseAgyCLIQuota([]byte(`{"status":"ERROR"}`)); q.Status != "error" || len(q.Buckets) > 0 {
		t.Fatalf("failed CLI response: %+v", q)
	}
}

func TestAgyDispatchHonorsSharedGroups(t *testing.T) {
	makeQuota := func(partnerFraction string) AgentQuota {
		return parseAgyQuota(nil, json.RawMessage(`{"response":{"groups":[
			{"displayName":"Gemini Models","buckets":[{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0},{"bucketId":"gemini-5h","window":"5h","remainingFraction":1}]},
			{"displayName":"Claude and GPT models","buckets":[{"bucketId":"3p-weekly","window":"weekly","remainingFraction":`+partnerFraction+`}]}
		]}}`))
	}
	const machine = "test-agy-dispatch"
	defer func() {
		hubQuotaState.Lock()
		delete(hubQuotaState.lastMap, machine)
		hubQuotaState.Unlock()
	}()
	for _, tc := range []struct {
		name  string
		quota AgentQuota
		block bool
	}{
		{"one group available", makeQuota("1"), false},
		{"all groups exhausted", makeQuota("0"), true},
		{"older node", AgentQuota{Kind: "agy", Source: "live", Status: "ok", Buckets: []QuotaBucket{{RemainingPct: 0}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hubQuotaState.Lock()
			hubQuotaState.lastMap[machine] = MachineQuota{Agents: []AgentQuota{tc.quota}}
			hubQuotaState.Unlock()
			block, why := (&Server{node: true}).isAgentUnusableForDispatch(machine, "agy")
			if block != tc.block {
				t.Fatalf("blocked=%v (%s), quota %+v", block, why, tc.quota)
			}
		})
	}
}

func TestModelQuotaSummary(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		buckets []QuotaBucket
		models  map[string]string
	}{
		{"agy", []QuotaBucket{
			{ID: "3p-weekly", Label: "Claude / GPT · 每周额度", RemainingPct: 17.4},
			{ID: "gemini-weekly", Label: "Gemini · 每周额度", RemainingPct: 79},
			{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", RemainingPct: 97.5},
		}, map[string]string{"gemini-4-neon-medium": "gemini-weekly", "Claude Opus": "3p-weekly", "gpt-oss": "3p-weekly", "unknown": ""}},
		{"codex", []QuotaBucket{
			{ID: "codex-primary", RemainingPct: 88},
			{ID: "codex_spark-primary", Model: "gpt-5.3-codex-spark", RemainingPct: 0},
		}, map[string]string{"gpt-6.2-astra": "codex-primary", "gpt-5.3-codex-spark": "codex_spark-primary"}},
		{"claude", []QuotaBucket{
			{ID: "five_hour", RemainingPct: 60},
			{ID: "seven_day_sonnet", RemainingPct: 22},
			{ID: "seven_day_opus", RemainingPct: 95},
		}, map[string]string{"claude-opus": "five_hour", "claude-sonnet-4": "seven_day_sonnet", "": "five_hour"}},
	} {
		a := AgentQuota{Kind: tc.kind, Buckets: tc.buckets}
		for model, want := range tc.models {
			got := ""
			if b := quotaSummaryBucket(a, model); b != nil {
				got = b.ID
			}
			if got != want {
				t.Errorf("%s model %q: got %q, want %q", tc.kind, model, got, want)
			}
		}
	}
}

func TestParseAgyQuotaAndGatewayBalance(t *testing.T) {
	agyRaw := json.RawMessage(`{
		"userStatus": {
			"userTier": {"name": "Google AI Pro"},
			"cascadeModelConfigData": {
				"clientModelConfigs": [
					{"label": "Claude Sonnet 4.6", "quotaInfo": {"remainingFraction": 0.75, "resetTime": "2026-11-23T12:00:00Z"}},
					{"label": "Claude Opus 4.6", "quotaInfo": {"remainingFraction": 0.75, "resetTime": "2026-11-23T12:00:00Z"}},
					{"label": "GPT-OSS 120B", "quotaInfo": {"remainingFraction": 0.8, "resetTime": "2026-11-23T12:30:00Z"}},
					{"label": "Gemini 3.8 Flash", "quotaInfo": {"remainingFraction": 1}},
					{"label": "Gemini 4 Hydrogen", "quotaInfo": {"remainingFraction": 0.94, "resetTime": "2026-11-23T13:00:00Z"}},
					{"label": "Gemini 4 Carbon", "quotaInfo": {}},
					{"label": "Gemini 3.1 Pro", "quotaInfo": {"remainingFraction": 1.0, "resetTime": "2026-11-23T14:00:00Z"}}
				]
			}
		}
	}`)
	aq := parseAgyQuota(agyRaw, nil)
	if aq.Plan != "Google AI Pro" || len(aq.Buckets) != 2 || aq.Note == "" {
		t.Fatalf("unexpected agy quota: %+v", aq)
	}
	if aq.Buckets[0].Label != "Claude / GPT" || aq.Buckets[0].RemainingPct != 75 || aq.Buckets[0].WindowMins != 0 {
		t.Fatalf("expected grouped Claude pool at 75%%, got %+v", aq.Buckets[0])
	}
	if aq.Buckets[1].Label != "Gemini" || aq.Buckets[1].RemainingPct != 94 || aq.Buckets[1].ResetsAt != "2026-11-23T13:00:00Z" {
		t.Fatalf("expected lowest reported Gemini quota and matching reset, got %+v", aq.Buckets[1])
	}

	// Simulate DeepSeek balance endpoint returning negative balance
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"is_available":false,"balance_infos":[{"currency":"CNY","total_balance":"-2.17"}]}`))
	}))
	defer srv.Close()

	// Point host check via query param won't match deepseek.com on 127.0.0.1, so verify helper via custom URL rewrite:
	_ = srv
	_, handled := queryGatewayBalance(context.Background(), "https://example.invalid/v1", "sk-test", "claude-sonnet")
	if handled {
		t.Fatal("expected unknown host to fall through to generic api_key")
	}
}

func TestQuotaAgentTimeoutLayering(t *testing.T) {
	if got := quotaAgentTimeout("agy"); got != 40*time.Second {
		t.Fatalf("agy timeout = %v, want 40s", got)
	}
	if got := quotaAgentTimeout("codex"); got != 35*time.Second {
		t.Fatalf("codex timeout = %v, want 35s", got)
	}
	if got := quotaAgentTimeout("claude"); got != 15*time.Second {
		t.Fatalf("claude timeout = %v, want 15s", got)
	}
}

func TestQuotaTransientFailureKeepsStaleSnapshot(t *testing.T) {
	now := time.Now()
	prev := AgentQuota{
		Kind:      "agy",
		Status:    "ok",
		Plan:      "Google AI Pro",
		Source:    agyQuotaSummarySource,
		Buckets:   []QuotaBucket{{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", RemainingPct: 82}},
		UpdatedAt: now.Add(-10 * time.Minute),
	}

	// Transient probe error preserves previous usable snapshot and marks Stale.
	got := mergeStaleAgentQuota(prev, AgentQuota{Kind: "agy", Status: "error", Note: "timeout"}, now)
	if !got.Stale || got.Status != "ok" || len(got.Buckets) != 1 || got.Buckets[0].RemainingPct != 82 {
		t.Fatalf("expected stale fallback snapshot, got %+v", got)
	}
	if !strings.Contains(got.Note, "timeout") || !strings.Contains(got.Note, "快照") {
		t.Fatalf("unexpected stale note: %q", got.Note)
	}

	// Offline app blip also preserves recent snapshot.
	gotOffline := mergeStaleAgentQuota(prev, AgentQuota{Kind: "agy", Status: "offline_app", Note: "语言服务重启中"}, now)
	if !gotOffline.Stale || gotOffline.Status != "ok" {
		t.Fatalf("expected stale fallback on offline_app, got %+v", gotOffline)
	}

	// Explicit unauthed transition must NOT be masked by stale cache.
	gotUnauthed := mergeStaleAgentQuota(prev, AgentQuota{Kind: "agy", Status: "unauthed", Note: "尚未登录"}, now)
	if gotUnauthed.Stale || gotUnauthed.Status != "unauthed" {
		t.Fatalf("expected unauthed not masked, got %+v", gotUnauthed)
	}

	// Snapshot older than quotaStaleMaxAge expires instead of staying stale forever.
	old := prev
	old.UpdatedAt = now.Add(-(quotaStaleMaxAge + time.Minute))
	gotExpired := mergeStaleAgentQuota(old, AgentQuota{Kind: "agy", Status: "error", Note: "timeout"}, now)
	if gotExpired.Stale || gotExpired.Status != "error" {
		t.Fatalf("expected expired snapshot not reused, got %+v", gotExpired)
	}

	// Healthy fresh probe clears Stale flag.
	fresh := prev
	fresh.Stale = false
	fresh.Buckets = []QuotaBucket{{ID: "gemini-5h", Label: "Gemini · 5 小时窗口", RemainingPct: 79}}
	prevStale := prev
	prevStale.Stale = true
	gotFresh := mergeStaleAgentQuota(prevStale, fresh, now)
	if gotFresh.Stale || gotFresh.Buckets[0].RemainingPct != 79 {
		t.Fatalf("expected fresh reading to clear stale, got %+v", gotFresh)
	}
}

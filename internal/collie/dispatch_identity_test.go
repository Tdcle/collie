package collie

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDispatchProjectCandidatesAndPin(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	res := f.post(t, "spawn", map[string]string{"task": "check repo"}, 400)
	msg := res["error"].(string)
	if !strings.Contains(msg, "--project-id project") || !strings.Contains(msg, "--project-id other") || len(f.sp.st.Workers) != 0 {
		t.Fatal(msg)
	}
	f.post(t, "spawn", map[string]string{"project_id": "project", "task": "work", "machine": "other-machine"}, 400)
	f.post(t, "spawn", map[string]string{"project_id": "project", "task": "work", "cwd": "C:/unrelated"}, 400)
	f.machine.EngineCaps = []string{identityCap, engineCapability}
	res = f.post(t, "spawn", map[string]string{"project_id": "project", "task": "work", "kind": "codex", "name": "pinned"}, 202)
	id := f.sp.st.Workers["pinned"].Identity
	if id == nil || id.Machine != "win" || id.ProjectID != "project" || id.Sources["kind"] != "explicit" || id.Sources["cwd"] != "project" {
		t.Fatal(res)
	}
	a, err := f.sp.ledger.GetAttempt(res["attempt_id"].(string))
	if err != nil || a.Identity == nil || a.Identity.Cwd != id.Cwd {
		t.Fatal(a, err)
	}
	f.hub.fleet.detach("win", nil)
	f.post(t, "spawn", map[string]string{"machine": "win", "task": "work"}, 400)
}

func TestDriverScopeAndStaleQuota(t *testing.T) {
	f := newRuntimeFixture(t)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CODEX_API_KEY", "test-a")
	one := f.node.scopeFor("codex")
	t.Setenv("CODEX_API_KEY", "test-b")
	two := f.node.scopeFor("codex")
	if one.key("win") == two.key("win") || one.key("win") == one.key("hub") || strings.Contains(one.Account, "test-") {
		t.Fatal("account isolation")
	}
	prev := AgentQuota{Kind: "codex", Scope: &one, Status: "exhausted", UpdatedAt: time.Now()}
	if got := mergeStaleAgentQuota(prev, AgentQuota{Scope: &two, Status: "error"}, time.Now()); got.Status != "error" {
		t.Fatal(got)
	}
	f.hub.dispatchQuota = func(string) (MachineQuota, bool) { return MachineQuota{Agents: []AgentQuota{prev}}, true }
	f.machine.Agents = []string{"codex", "claude"}
	f.machine.EngineCaps = []string{engineCapability}
	f.post(t, "spawn", map[string]string{"kind": "codex", "machine": "win", "task": "work"}, 400)
	if len(f.sp.st.Workers) != 0 {
		t.Fatal("explicit engine replaced")
	}
	prev.UpdatedAt = time.Now().Add(-time.Hour)
	if bad, _ := f.hub.isAgentUnusableForDispatch("win", "codex"); bad {
		t.Fatal("stale quota blocked launch")
	}
	info := ModelInfo{Kind: "codex", Scope: &two, Models: []ModelOpt{{ID: "b", Efforts: []string{"low"}}}}
	if info.check("a", "") == nil || info.check("b", "high") == nil || info.check("b", "low") != nil {
		t.Fatal("unsupported capacity")
	}
}

func TestCanonicalModelEffortResolverAndPreflight(t *testing.T) {
	// 1. ModelInfo.resolve: agy omitted effort -> prefer -medium, else first prefix match
	agyInfo := ModelInfo{
		Kind: "agy",
		Models: []ModelOpt{
			{ID: "gemini-3-pro-low"},
			{ID: "gemini-3-pro-medium"},
			{ID: "gemini-3-pro-high"},
			{ID: "claude-opus-4-high"},
			{ID: "claude-opus-4-max"},
		},
	}
	if m, e, err := agyInfo.resolve("gemini-3-pro", ""); err != nil || m != "gemini-3-pro-medium" || e != "medium" {
		t.Fatalf("resolve omitted effort (prefer medium): got (%q, %q, %v)", m, e, err)
	}
	if m, e, err := agyInfo.resolve("claude-opus-4", ""); err != nil || m != "claude-opus-4-high" || e != "high" {
		t.Fatalf("resolve omitted effort (first prefix): got (%q, %q, %v)", m, e, err)
	}
	if m, e, err := agyInfo.resolve("gemini-3-pro", "high"); err != nil || m != "gemini-3-pro-high" || e != "high" {
		t.Fatalf("resolve explicit effort: got (%q, %q, %v)", m, e, err)
	}
	if _, _, err := agyInfo.resolve("nonexistent-model", ""); err == nil || !strings.Contains(err.Error(), "gemini-3-pro-medium") {
		t.Fatalf("expected unavailable error listing available models, got: %v", err)
	}

	// 2. acpSession.resolveModel in engine_agy.go
	var sess acpSession
	sess.Models.AvailableModels = []struct {
		ModelID string `json:"modelId"`
		Name    string `json:"name,omitempty"`
	}{
		{ModelID: "gemini-3-pro-low"},
		{ModelID: "gemini-3-pro-medium"},
		{ModelID: "gemini-3-pro-high"},
		{ModelID: "claude-sonnet-4-low"},
		{ModelID: "claude-sonnet-4-high"},
	}
	if wm, we, comb := sess.resolveModel("gemini-3-pro", ""); !comb || wm != "gemini-3-pro-medium" || we != "medium" {
		t.Fatalf("acpSession.resolveModel medium: got (%q, %q, %v)", wm, we, comb)
	}
	if wm, we, comb := sess.resolveModel("claude-sonnet-4", ""); !comb || wm != "claude-sonnet-4-low" || we != "low" {
		t.Fatalf("acpSession.resolveModel first prefix: got (%q, %q, %v)", wm, we, comb)
	}
	if wm, we, comb := sess.resolveModel("gemini-3-pro", "high"); !comb || wm != "gemini-3-pro-high" || we != "high" {
		t.Fatalf("acpSession.resolveModel explicit effort: got (%q, %q, %v)", wm, we, comb)
	}
	if wm, we, comb := sess.resolveModel("gemini-3-pro-medium", "medium"); comb || wm != "gemini-3-pro-medium" || we != "medium" {
		t.Fatalf("already-resolved model must stay intact: got (%q, %q, %v)", wm, we, comb)
	}

	// 3. Hub machine+engine 10m TTL cache + preflight rejection + receipt & collie list echo
	f := newRuntimeFixture(t)
	f.machine.Agents = []string{"codex", "agy"}
	f.machine.EngineCaps = []string{identityCap, engineCapability, "agy:" + acpDriver + ":v1"}
	var probes atomic.Int32
	f.hub.dispatchModels = func(_ context.Context, machineID, kind string) (*ModelInfo, error) {
		probes.Add(1)
		switch kind {
		case "agy":
			return &agyInfo, nil
		case "codex":
			return &ModelInfo{
				Kind: "codex",
				Models: []ModelOpt{
					{ID: "gpt-5.4", Efforts: []string{"low", "medium", "high"}},
					{ID: "gpt-5.3-codex", Efforts: []string{"medium", "high"}},
				},
			}, nil
		}
		return nil, nil
	}

	// Reject nonexistent codex model and list available alternatives
	rej := f.post(t, "spawn", map[string]string{
		"machine": "win", "kind": "codex", "model": "gpt-9-ultra", "task": "check",
	}, 400)
	errMsg, _ := rej["error"].(string)
	if !strings.Contains(errMsg, "gpt-5.4") || !strings.Contains(errMsg, "gpt-5.3-codex") {
		t.Fatalf("expected available codex models in error, got: %q", errMsg)
	}
	// Second probe for same machine+engine hits 10m cache
	_ = f.post(t, "spawn", map[string]string{
		"machine": "win", "kind": "codex", "model": "gpt-9-ultra", "task": "check2",
	}, 400)
	if got := probes.Load(); got != 1 {
		t.Fatalf("expected 1 cached codex probe, got %d", got)
	}

	// Spawn agy with bare model (omitted effort) -> resolves to gemini-3-pro-medium
	res := f.post(t, "spawn", map[string]string{
		"machine": "win", "kind": "agy", "model": "gemini-3-pro", "name": "agy-canon", "task": "run task",
	}, 202)
	if res["actual_model"] != "gemini-3-pro-medium" || res["actual_effort"] != "medium" {
		t.Fatalf("expected canonical model/effort in spawn receipt, got: %#v", res)
	}
	a, err := f.sp.ledger.GetAttempt(res["attempt_id"].(string))
	if err != nil || a.ActualModel != "gemini-3-pro-medium" || a.ActualEffort != "medium" {
		t.Fatalf("expected canonical model/effort in attempt, got %+v err=%v", a, err)
	}
	if worker := f.sp.st.Workers["agy-canon"]; worker.Model != "gemini-3-pro" || worker.Effort != "" {
		t.Fatalf("worker must retain original model input for omitted effort: %+v", worker)
	}
	explicit := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "agy", "model": "gemini-3-pro", "effort": "medium", "name": "agy-explicit", "task": "run task", "allow_shared_cwd": true,
	}, 202)
	if explicit["actual_model"] != "gemini-3-pro-medium" || explicit["actual_effort"] != "medium" {
		t.Fatalf("expected explicit model/effort canonical receipt, got %#v", explicit)
	}
	if worker := f.sp.st.Workers["agy-explicit"]; worker.Model != "gemini-3-pro" || worker.Effort != "medium" {
		t.Fatalf("worker must retain explicit base model and effort: %+v", worker)
	}
	listed := f.sp.List()
	if !strings.Contains(listed, "[gemini-3-pro-medium]") {
		t.Fatalf("expected canonical model in collie list, got:\n%s", listed)
	}
}

func TestFailedModelProbeWithDataWarmsPreflightCache(t *testing.T) {
	f := newRuntimeFixture(t)
	f.machine.Agents = []string{"agy"}
	f.machine.EngineCaps = []string{identityCap, engineCapability, "agy:" + acpDriver + ":v1"}
	var probes atomic.Int32
	f.hub.dispatchModels = func(context.Context, string, string) (*ModelInfo, error) {
		probes.Add(1)
		return nil, nil
	}
	first := f.post(t, "spawn", map[string]string{
		"machine": "win", "kind": "agy", "model": "nonexistent-model-check", "name": "cold-bad", "task": "fails during open",
	}, 202)
	if first["status"] != "started" || probes.Load() != 1 {
		t.Fatalf("first failed probe should proceed to engine open, response=%#v probes=%d", first, probes.Load())
	}
	// The worker's ACP open failure includes AvailableModels even though the
	// Hub's cold preflight could not inspect them; ingest that diagnostic.
	f.hub.cacheAvailableModelsFromOpenError("win", "agy", errors.New(`engine open: ACP rejected model (available: gemini-4-neon-high, gemini-4-neon-medium)`))
	second := f.post(t, "spawn", map[string]string{
		"machine": "win", "kind": "agy", "model": "nonexistent-model-check2", "name": "warm-bad", "task": "must be rejected",
	}, 400)
	msg, _ := second["error"].(string)
	if !strings.Contains(msg, "gemini-4-neon-medium") || probes.Load() != 1 {
		t.Fatalf("warm preflight should synchronously reject and list models: %q (probes=%d)", msg, probes.Load())
	}
}

func TestAgyScopeFallbackEmptyCacheGuardAndACPBackfill(t *testing.T) {
	home := t.TempDir()
	srv := &Server{home: home}

	// 1. Without any credential files, scopeFor("agy") must fall back to a non-empty local key.
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("ANTIGRAVITY_API_KEY", "")
	s0 := srv.scopeFor("agy")
	if s0.Account == "" {
		t.Fatalf("expected non-empty fallback account key for agy")
	}

	// 2. Adding ~/.gemini/antigravity-cli credentials changes the agy scope key.
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "auth.json"), []byte(`{"token":"abc"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s1 := srv.scopeFor("agy")
	if s1.Account == "" || s1.Account == s0.Account {
		t.Fatalf("expected antigravity-cli auth.json to produce distinct account key: s0=%q s1=%q", s0.Account, s1.Account)
	}

	// 3. Empty Models list must NEVER be written into s.modelCache.
	srv.cacheMachineModels("hub\x00agy", &ModelInfo{Kind: "agy", Models: nil})
	srv.cacheMachineModels("hub\x00agy", &ModelInfo{Kind: "agy", Models: []ModelOpt{}})
	srv.modelCacheMu.Lock()
	_, exists := srv.modelCache["hub\x00agy"]
	srv.modelCacheMu.Unlock()
	if exists {
		t.Fatalf("empty Models list must not be written into s.modelCache")
	}

	// 4. Live ACP session AvailableModels backfills both s.modelCache and local probeModels cache.
	var sess acpSession
	sess.Models.CurrentModelID = "gemini-4-neon-medium"
	sess.Models.AvailableModels = []struct {
		ModelID string `json:"modelId"`
		Name    string `json:"name,omitempty"`
	}{
		{ModelID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
		{ModelID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
	}
	srv.backfillACPModels("hub", sess.availableModelOpts(), sess.Models.CurrentModelID)

	// machineModels should hit s.modelCache without invoking any subprocess.
	got, err := srv.machineModels(context.Background(), "hub", "agy", false)
	if err != nil || got == nil || len(got.Models) != 2 {
		t.Fatalf("expected machineModels cache hit from ACP backfill, got=%+v err=%v", got, err)
	}
	// probeModels should also hit global modelCache for this scope.
	probed := srv.probeModels(context.Background(), "agy", false)
	if probed == nil || len(probed.Models) != 2 || probed.Default != "gemini-4-neon-medium" {
		t.Fatalf("expected probeModels cache hit from ACP backfill, got=%+v", probed)
	}
}

func TestReadyEventBackfillsACPModels(t *testing.T) {
	srv, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w-acp-ready", "h-acp-ready", "t-acp-ready", "a-acp-ready")

	avail := []ModelOpt{
		{ID: "gemini-4-neon-medium", Label: "Gemini 4 Neon (Medium)"},
		{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
	}
	raw, err := MarshalEngineEvent(&Ready{
		EventHeader:     EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef()}, Sequence: 1},
		RunInfo:         RunInfo{Model: "gemini-4-neon-medium"},
		AvailableModels: avail,
	})
	if err != nil {
		t.Fatalf("marshal Ready: %v", err)
	}
	if err := sp.applyEnginePage(context.Background(), *w, EngineEventPage{
		Records:    []EngineRecord{{Cursor: 1, Event: raw}},
		NextCursor: 1,
	}, SessionSnapshot{SessionRef: w.engineRef(), Sequence: 1}); err != nil {
		t.Fatalf("applyEnginePage: %v", err)
	}

	got, err := srv.machineModels(context.Background(), "hub", "agy", false)
	if err != nil || got == nil || len(got.Models) != 2 || got.Default != "gemini-4-neon-medium" {
		t.Fatalf("expected Ready event to backfill machineModels for hub, got=%+v err=%v", got, err)
	}
	probed := srv.probeModels(context.Background(), "agy", false)
	if probed == nil || len(probed.Models) != 2 || probed.Default != "gemini-4-neon-medium" {
		t.Fatalf("expected Ready event to backfill local probeModels cache, got=%+v", probed)
	}
}

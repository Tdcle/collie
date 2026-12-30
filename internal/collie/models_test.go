package collie

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func writeFailingAgyStub(t *testing.T, dir, markerFile string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		stubBin := filepath.Join(dir, "agy.cmd")
		script := "@echo off\r\necho x>>\"" + markerFile + "\"\r\nexit /b 1\r\n"
		if err := os.WriteFile(stubBin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return stubBin
	}
	stubBin := filepath.Join(dir, "agy")
	script := "#!/bin/sh\necho x >> \"" + markerFile + "\"\nexit 1\n"
	if err := os.WriteFile(stubBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return stubBin
}

func setupAgyModelTestHome(t *testing.T, bin string) (string, *Server, string) {
	t.Helper()
	home := t.TempDir()
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(cliDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "auth.json"), []byte(`{"token":"test-agy-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := &Server{home: home}
	if bin != "" {
		srv.fleet = &Fleet{bins: map[string]string{"agy": bin}}
	}
	scope := srv.scopeFor("agy")
	if scope.Account == "" {
		t.Fatalf("expected non-empty agy account scope for %s", home)
	}
	key := scope.key(home)
	t.Cleanup(func() {
		modelCache.Lock()
		delete(modelCache.m, key)
		modelCache.Unlock()
	})
	return home, srv, key
}

func TestProbeModelsFallbackToStaleCacheOnEmptyProbe(t *testing.T) {
	stubDir := t.TempDir()
	countFile := filepath.Join(stubDir, "calls.txt")
	stubBin := writeFailingAgyStub(t, stubDir, countFile)
	_, srv, key := setupAgyModelTestHome(t, stubBin)

	cached := &ModelInfo{
		Kind:          "agy",
		Default:       "gemini-4-neon",
		DefaultEffort: "medium",
		Models: []ModelOpt{
			{ID: "gemini-4-neon-low", Label: "Gemini 4 Neon (Low)"},
			{ID: "gemini-4-neon-medium", Label: "Gemini 4 Neon (Medium)"},
			{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
		},
		Efforts: []string{},
	}
	expiredAt := time.Now().Add(-15 * time.Minute)
	modelCache.Lock()
	modelCache.m[key] = modelMark{at: expiredAt, expires: expiredAt.Add(modelCacheTTL), info: cached}
	modelCache.Unlock()

	// 1. Expired cache + failed live probe must return stale cache immediately via SWR and refresh asynchronously.
	got := srv.probeModels(context.Background(), "agy", false)
	if got == nil || len(got.Models) != 3 || got.Default != "gemini-4-neon" {
		t.Fatalf("expected stale cache fallback on empty probe, got=%+v", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	var b []byte
	for time.Now().Before(deadline) {
		b, _ = os.ReadFile(countFile)
		modelCache.Lock()
		mk := modelCache.m[key]
		modelCache.Unlock()
		if len(b) > 0 && !mk.refreshing && time.Until(mk.expires) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(b) == 0 {
		t.Fatalf("expected async live probe to have been attempted once, content=%q", string(b))
	}

	// Verify cooldown expiration (~60s) is set in modelCache.
	modelCache.Lock()
	mk, ok := modelCache.m[key]
	modelCache.Unlock()
	if !ok || mk.info == nil || len(mk.info.Models) != 3 {
		t.Fatalf("expected previous non-empty cache to remain stored, mk=%+v ok=%v", mk, ok)
	}
	until := time.Until(mk.expires)
	if until <= 30*time.Second || until > modelCacheRetryCooldown+5*time.Second {
		t.Fatalf("expected retry cooldown around %v, got remaining %v", modelCacheRetryCooldown, until)
	}

	// 2. Immediate follow-up probe during cooldown must NOT re-invoke `agy models`.
	beforeCalls := len(b)
	got2 := srv.probeModels(context.Background(), "agy", false)
	if got2 == nil || len(got2.Models) != 3 {
		t.Fatalf("expected cached fallback during cooldown, got=%+v", got2)
	}
	b2, _ := os.ReadFile(countFile)
	if len(b2) != beforeCalls {
		t.Fatalf("expected no subprocess invocation during retry cooldown: before=%d after=%d", beforeCalls, len(b2))
	}
}

func TestProbeModelsReusesLiveAgyACPSession(t *testing.T) {
	stubDir := t.TempDir()
	calledFile := filepath.Join(stubDir, "called")
	stubBin := writeFailingAgyStub(t, stubDir, calledFile)
	_, srv, _ := setupAgyModelTestHome(t, stubBin)

	drv := NewAgyAcpDriver("agy")
	drv.availableModels = []ModelOpt{
		{ID: "gemini-4-neon-medium", Label: "Gemini 4 Neon (Medium)"},
		{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
	}
	drv.run = RunInfo{Model: "gemini-4-neon", ReasoningEffort: "high"}
	srv.engines = &EngineManager{
		active: map[string]*EngineHandle{
			"router": {driver: drv},
		},
	}

	got := srv.probeModels(context.Background(), "agy", false)
	if got == nil || len(got.Models) != 2 || got.Default != "gemini-4-neon" || got.DefaultEffort != "high" {
		t.Fatalf("expected probeModels to reuse live agy ACP session, got=%+v", got)
	}
	if _, err := os.Stat(calledFile); err == nil {
		t.Fatalf("expected live ACP reuse to avoid spawning `agy models`")
	}
}

func TestCacheLiveACPModelsNormalizesConfigOptions(t *testing.T) {
	home, srv, _ := setupAgyModelTestHome(t, "")

	var sess acpSession
	sess.Models.CurrentModelID = "gemini-4-neon-high"
	sess.Models.AvailableModels = []struct {
		ModelID string `json:"modelId"`
		Name    string `json:"name,omitempty"`
	}{
		{ModelID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
		{ModelID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
		{ModelID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
	}
	sess.ConfigOptions = []struct {
		ID, Category string
		CurrentValue json.RawMessage
		Options      []struct {
			Value string
		} `json:"options"`
	}{
		{ID: "model", Category: "model", CurrentValue: json.RawMessage(`"gemini-4-neon"`)},
		{ID: "thought_level", Category: "thought_level", CurrentValue: json.RawMessage(`"high"`)},
	}

	cacheLiveACPModels(home, &sess)
	got := srv.probeModels(context.Background(), "agy", false)
	if got == nil || len(got.Models) != 3 {
		t.Fatalf("expected 3 cached ACP models, got=%+v", got)
	}
	if got.Default != "gemini-4-neon" {
		t.Fatalf("expected Default normalized from ConfigOptions.model = %q, got %q", "gemini-4-neon", got.Default)
	}
	if got.DefaultEffort != "high" {
		t.Fatalf("expected DefaultEffort normalized from ConfigOptions.thought_level = %q, got %q", "high", got.DefaultEffort)
	}

	// Fallback when ConfigOptions has no model/thought_level entries.
	sess.ConfigOptions = nil
	cacheLiveACPModels(home, &sess)
	got2 := srv.probeModels(context.Background(), "agy", false)
	if got2 == nil || got2.Default != "gemini-4-neon-high" || got2.DefaultEffort != "" {
		t.Fatalf("expected fallback to CurrentModelID when ConfigOptions absent, got=%+v", got2)
	}
}

func TestMachineModelsAggregatedSWRAndPrewarm(t *testing.T) {
	f := newRuntimeFixture(t)
	f.hub.dispatchModels = nil
	var remoteCalls atomic.Int32
	var agyVersion atomic.Int32
	agyVersion.Store(1)
	f.hub.fleet.attach(&Machine{
		ID:     "win-swr",
		Name:   "WinSWR",
		OS:     "windows/amd64",
		Online: true,
		Agents: []string{"codex", "agy"},
		client: &http.Client{Transport: &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/models" {
				w.WriteHeader(404)
				return
			}
			kind := r.URL.Query().Get("kind")
			if kind == "agy" {
				remoteCalls.Add(1)
				if agyVersion.Load() > 1 {
					time.Sleep(60 * time.Millisecond)
				}
				modelID := "gemini-v1"
				if agyVersion.Load() > 1 {
					modelID = "gemini-v2"
				}
				writeJSON(w, 200, ModelInfo{Kind: "agy", Models: []ModelOpt{{ID: modelID}}})
				return
			}
			writeJSON(w, 200, ModelInfo{Kind: kind, Models: []ModelOpt{{ID: kind + "-m1"}}})
		})}},
	})

	// 1. Prewarm populates codex and agy concurrently.
	f.hub.warmMachineModelsAsync("win-swr", []string{"codex", "agy"})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.hub.modelCacheMu.Lock()
		hasAgy := f.hub.modelCache["win-swr\x00agy"].info != nil
		hasCodex := f.hub.modelCache["win-swr\x00codex"].info != nil
		f.hub.modelCacheMu.Unlock()
		if hasAgy && hasCodex {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if remoteCalls.Load() != 1 {
		t.Fatalf("expected prewarm to probe agy once, got %d", remoteCalls.Load())
	}

	// 2. Hub route GET /api/models serves cached entry without forwarding to node.
	routes := f.hub.Routes()
	req := httptest.NewRequest("GET", "/api/models?kind=agy&machine=win-swr", nil)
	req.Header.Set("Authorization", "Bearer fixture")
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != 200 || remoteCalls.Load() != 1 {
		t.Fatalf("expected Hub cache hit: code=%d calls=%d body=%s", rec.Code, remoteCalls.Load(), rec.Body.String())
	}

	// 3. Expired cache serves stale v1 immediately and refreshes v2 in background.
	agyVersion.Store(2)
	f.hub.modelCacheMu.Lock()
	mk := f.hub.modelCache["win-swr\x00agy"]
	mk.expires = time.Now().Add(-time.Second)
	f.hub.modelCache["win-swr\x00agy"] = mk
	f.hub.modelCacheMu.Unlock()

	start := time.Now()
	info, err := f.hub.machineModels(t.Context(), "win-swr", "agy", false)
	if err != nil || info == nil || info.Models[0].ID != "gemini-v1" {
		t.Fatalf("expected immediate stale v1 from SWR: info=%+v err=%v", info, err)
	}
	if time.Since(start) >= 40*time.Millisecond {
		t.Fatalf("Hub machineModels SWR blocked: %v", time.Since(start))
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := f.hub.machineModels(t.Context(), "win-swr", "agy", false)
		if got != nil && got.Models[0].ID == "gemini-v2" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Hub machineModels SWR did not refresh cache to gemini-v2")
}

package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func cliUpdateAuthFixture(t *testing.T) (*Server, *Super, http.Handler) {
	t.Helper()
	s, sp := newTestServerEnv(t)
	s.auths = newAuth(sp.db, "owner")
	s.auths.devices[hashToken("browser-tok")] = &Device{ID: "phone1", Kind: "browser", Name: "Phone"}
	s.auths.devices[hashToken("machine-tok")] = &Device{ID: "win1", Kind: "machine", Name: "WinNode"}
	return s, sp, s.Routes()
}

func cliUpdateReq(h http.Handler, method, target string, body any, token string) *httptest.ResponseRecorder {
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestCLIUpdateSemverParseAndCompare(t *testing.T) {
	extractCases := []struct {
		raw, want string
	}{
		{"codex-cli 0.177.3", "0.177.3"},
		{"1.5.30", "1.5.30"},
		{"2.1.358 (Claude Code)", "2.1.358"},
		{"v1.2.3-beta.1+build.42", "1.2.3-beta.1"},
		{"version: 1.10.2\nextra line", "1.10.2"},
		{"no version here", ""},
		{"1.2", ""},
		{"1.2.3.4", ""},
	}
	for _, tc := range extractCases {
		if got := extractCLIVersion(tc.raw); got != tc.want {
			t.Fatalf("extractCLIVersion(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	cmpCases := []struct {
		a, b    string
		wantCmp int
		wantOK  bool
	}{
		{"0.9.0", "0.10.0", -1, true},
		{"1.5.30", "1.6.4", -1, true},
		{"0.177.3", "0.177.3", 0, true},
		{"0.180.0", "0.177.3", 1, true},
		{"1.2.3-alpha.1", "1.2.3-alpha.2", -1, true},
		{"1.2.3-alpha.2", "1.2.3-alpha.10", -1, true},
		{"1.2.3-beta.1", "1.2.3", -1, true},
		{"1.2.3-1", "1.2.3-alpha", -1, true},
		{"1.2.3", "1.2.3", 0, true},
		{"bad", "1.2.3", 0, false},
	}
	for _, tc := range cmpCases {
		got, ok := compareCLISemver(tc.a, tc.b)
		if ok != tc.wantOK || got != tc.wantCmp {
			t.Fatalf("compareCLISemver(%q, %q) = (%d, %v), want (%d, %v)", tc.a, tc.b, got, ok, tc.wantCmp, tc.wantOK)
		}
	}
	if !isCLIVersionOutdated("0.9.0", "0.10.0") || isCLIVersionOutdated("0.10.0", "0.9.0") {
		t.Fatalf("isCLIVersionOutdated must use numeric semver order, not lexicographic")
	}
}

func TestCLIUpdateInstallClassification(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Custom POSIX shell launcher wrapping standalone codex ELF binary (mirrors Hub /opt/collie-agent-runtime/launch/codex).
	codexBin := filepath.Join(tmp, "opt", "bin", "codex")
	codexLaunch := filepath.Join(tmp, "opt", "launch", "codex")
	if err := os.MkdirAll(filepath.Dir(codexBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(codexLaunch), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nexport HTTPS_PROXY=http://127.0.0.1:18793\nexec " + codexBin + " \"$@\"\n"
	if err := os.WriteFile(codexLaunch, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := newCLIUpdateManager(nil)
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return filepath.Join(tmp, "usr-local"), true }
	mgr.writableDirFn = func(string) bool { return true }
	info := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", codexLaunch, &info)
	if info.InstallType != "launcher_wrapper" || info.CanAutoUpgrade {
		t.Fatalf("expected launcher_wrapper with CanAutoUpgrade=false, got %+v", info)
	}
	if info.TargetPath != codexBin || !strings.Contains(info.UpgradeReason, codexBin) || info.RecommendedCmd != "npm i -g @openai/codex@latest" {
		t.Fatalf("unexpected wrapper metadata: %+v", info)
	}

	// 2. agy POSIX launcher wrapping writable binary -> agy_self, CanAutoUpgrade=true.
	agyTarget := filepath.Join(tmp, "home", ".local", "bin", "agy")
	agyLaunch := filepath.Join(tmp, "opt", "launch", "agy")
	if err := os.MkdirAll(filepath.Dir(agyTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyTarget, []byte{0x7f, 'E', 'L', 'F', 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyLaunch, []byte("#!/bin/sh\nexec "+agyTarget+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	agyInfo := CLILocalVersion{Kind: "agy", Installed: true}
	mgr.inspectCLIInstall(ctx, "agy", agyLaunch, &agyInfo)
	if agyInfo.InstallType != "agy_self" || !agyInfo.CanAutoUpgrade || agyInfo.RecommendedCmd != "agy update" {
		t.Fatalf("expected writable agy launcher to allow agy_self upgrade, got %+v", agyInfo)
	}

	// 2b. Unresolved agy wrapper (no static exec path) -> launcher_wrapper, CanAutoUpgrade=false.
	agyComplex := filepath.Join(tmp, "opt", "launch", "agy-complex")
	if err := os.WriteFile(agyComplex, []byte("#!/bin/sh\neval \"$AGY_BIN\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	agyComplexInfo := CLILocalVersion{Kind: "agy", Installed: true}
	mgr.inspectCLIInstall(ctx, "agy", agyComplex, &agyComplexInfo)
	if agyComplexInfo.InstallType != "launcher_wrapper" || agyComplexInfo.CanAutoUpgrade {
		t.Fatalf("expected unresolved agy wrapper to degrade to manual, got %+v", agyComplexInfo)
	}

	// 3. Standard npm global symlink under active prefix -> npm_global, CanAutoUpgrade=true.
	npmPrefix := filepath.Join(tmp, "npm-global")
	pkgJS := filepath.Join(npmPrefix, "lib", "node_modules", "@openai", "codex", "bin", "codex.js")
	npmBinLink := filepath.Join(npmPrefix, "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(pkgJS), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(npmBinLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pkgJS, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pkgJS, npmBinLink); err != nil {
		t.Fatal(err)
	}
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return npmPrefix, true }
	npmInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", npmBinLink, &npmInfo)
	if npmInfo.InstallType != "npm_global" || !npmInfo.CanAutoUpgrade {
		t.Fatalf("expected npm_global CanAutoUpgrade=true, got %+v", npmInfo)
	}

	// 4. Same npm symlink under mismatched prefix -> CanAutoUpgrade=false with --prefix command.
	otherPrefix := filepath.Join(tmp, "other-prefix")
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return otherPrefix, true }
	mismatch := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", npmBinLink, &mismatch)
	if mismatch.CanAutoUpgrade || !strings.Contains(mismatch.RecommendedCmd, "--prefix") {
		t.Fatalf("expected prefix mismatch to disable auto-upgrade with --prefix hint, got %+v", mismatch)
	}

	// 5. Unwritable npm global dir -> CanAutoUpgrade=false.
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return npmPrefix, true }
	mgr.writableDirFn = func(string) bool { return false }
	roInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", npmBinLink, &roInfo)
	if roInfo.CanAutoUpgrade || !strings.Contains(roInfo.UpgradeReason, "不可写") {
		t.Fatalf("expected unwritable npm dir to disable auto-upgrade, got %+v", roInfo)
	}

	// 6. Windows .cmd npm shim under active prefix -> npm_global, CanAutoUpgrade=true.
	winPrefix := filepath.Join(tmp, "Roaming", "npm")
	winShim := filepath.Join(winPrefix, "claude.cmd")
	if err := os.MkdirAll(winPrefix, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(winShim, []byte("@echo off\r\nnode \"%~dp0\\node_modules\\@anthropic-ai\\claude-code\\cli.js\" %*\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.goos = "windows"
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return winPrefix, true }
	mgr.writableDirFn = func(string) bool { return true }
	winInfo := CLILocalVersion{Kind: "claude", Installed: true}
	mgr.inspectCLIInstall(ctx, "claude", winShim, &winInfo)
	if winInfo.InstallType != "npm_global" || !winInfo.CanAutoUpgrade {
		t.Fatalf("expected Windows .cmd npm shim to allow auto-upgrade, got %+v", winInfo)
	}

	// 7. Homebrew path -> homebrew, CanAutoUpgrade=false.
	brewInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.goos = "darwin"
	mgr.inspectCLIInstall(ctx, "codex", "/opt/homebrew/bin/codex", &brewInfo)
	if brewInfo.InstallType != "homebrew" || brewInfo.CanAutoUpgrade || brewInfo.RecommendedCmd != "brew upgrade codex" {
		t.Fatalf("expected homebrew classification, got %+v", brewInfo)
	}
}

func TestCLIUpdateNPMRegistryAndTimeoutIsolation(t *testing.T) {
	var claudeHits atomic.Int32
	var codexHits atomic.Int32
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/codex":
			codexHits.Add(1)
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
			http.Error(w, "slow", http.StatusGatewayTimeout)
		case "/claude":
			claudeHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "2.1.358"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer reg.Close()

	s, _, handler := cliUpdateAuthFixture(t)
	mgr := s.cliUpdateMgr()
	mgr.registryURLs = map[string]string{
		"codex":  reg.URL + "/codex",
		"claude": reg.URL + "/claude",
	}
	mgr.httpClient = &http.Client{Timeout: 150 * time.Millisecond}
	mgr.lookupBinFn = func(name, _ string) string {
		if name == "claude" {
			return "/usr/local/bin/claude"
		}
		return ""
	}
	mgr.probeCmdFn = func(_ context.Context, kind, _ string) (string, error) {
		return "2.1.350 (Claude Code)", nil
	}

	// Forced sync check: codex times out, claude still succeeds without being blocked.
	w := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/check", map[string]any{}, "owner")
	if w.Code != http.StatusOK {
		t.Fatalf("check failed: %d %s", w.Code, w.Body.String())
	}
	var snap CLIUpdatesSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Upstream["claude"].Latest != "2.1.358" || snap.Upstream["claude"].Source != "npm" {
		t.Fatalf("expected claude latest 2.1.358 from npm, got %+v", snap.Upstream["claude"])
	}
	if snap.Upstream["codex"].Latest != "" || snap.Upstream["codex"].Error == "" {
		t.Fatalf("expected codex timeout error recorded independently, got %+v", snap.Upstream["codex"])
	}
	if snap.OutdatedCount != 1 || snap.Outdated[0].Kind != "claude" {
		t.Fatalf("expected 1 outdated claude entry, got %+v", snap.Outdated)
	}
	if claudeHits.Load() != 1 || codexHits.Load() != 1 {
		t.Fatalf("expected 1 hit each, got claude=%d codex=%d", claudeHits.Load(), codexHits.Load())
	}

	// Subsequent GET uses 6h SWR cache for claude without re-hitting registry.
	w2 := cliUpdateReq(handler, http.MethodGet, "/api/cli/updates", nil, "owner")
	if w2.Code != http.StatusOK {
		t.Fatalf("GET updates failed: %d", w2.Code)
	}
	time.Sleep(40 * time.Millisecond)
	if claudeHits.Load() != 1 {
		t.Fatalf("expected SWR cache hit without refetching claude, got %d hits", claudeHits.Load())
	}
}

func TestCLIUpdateAgyPeerComparison(t *testing.T) {
	s, _, _ := cliUpdateAuthFixture(t)
	s.fleet.attach(&Machine{ID: "peer-win", Name: "WinDesktop", OS: "windows/amd64", Online: true})
	mgr := s.cliUpdateMgr()
	now := time.Now()
	mgr.machines[""] = cliMachineCacheEntry{
		status:    "ok",
		probedAt:  now,
		expiresAt: now.Add(cliUpdateCacheTTL),
		items: map[string]CLILocalVersion{
			"agy": {Kind: "agy", Installed: true, Version: "1.5.30", CanAutoUpgrade: true, RecommendedCmd: "agy update"},
		},
	}
	mgr.machines["peer-win"] = cliMachineCacheEntry{
		status:    "ok",
		probedAt:  now,
		expiresAt: now.Add(cliUpdateCacheTTL),
		items: map[string]CLILocalVersion{
			"agy": {Kind: "agy", Installed: true, Version: "1.6.4", CanAutoUpgrade: true, RecommendedCmd: "agy update"},
		},
	}
	snap := mgr.snapshot(false)
	if snap.Upstream["agy"].Latest != "1.6.4" || snap.Upstream["agy"].Source != "peer" || snap.Upstream["agy"].PeerName != "WinDesktop" {
		t.Fatalf("expected agy peer latest 1.6.4 from WinDesktop, got %+v", snap.Upstream["agy"])
	}
	if snap.OutdatedCount != 1 {
		t.Fatalf("expected 1 outdated agy entry, got %+v", snap.Outdated)
	}
	hubItem := snap.Machines[0].Items["agy"]
	if !hubItem.HasUpdate || hubItem.Latest != "1.6.4" || hubItem.LatestSource != "peer" || hubItem.LatestPeer != "WinDesktop" {
		t.Fatalf("expected hub agy marked outdated via peer, got %+v", hubItem)
	}
	peerItem := snap.Machines[1].Items["agy"]
	if peerItem.HasUpdate {
		t.Fatalf("expected peer agy to be up to date, got %+v", peerItem)
	}
}

func TestCLIUpdateIdleGate409(t *testing.T) {
	s, sp, handler := cliUpdateAuthFixture(t)
	s.fleet.attach(&Machine{ID: "node1", Name: "Node1", OS: "linux/amd64", Online: true})

	// 1. Active worker on (node1, codex) blocks codex upgrade with 409, allows idle agy.
	sp.mu.Lock()
	sp.st.Workers["w1"] = &Worker{Name: "w1", Machine: "node1", Kind: "codex", Status: "working"}
	sp.mu.Unlock()

	w := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply", map[string]any{
		"machine": "node1", "kind": "codex", "confirm_router": true,
	}, "owner")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"busy":true`) {
		t.Fatalf("expected 409 busy for active codex worker, got %d %s", w.Code, w.Body.String())
	}

	// 2. Active router turn on (hub, codex) blocks even with confirm_router=true.
	sp.mu.Lock()
	sp.st.Settings.RouterMachine = "hub"
	sp.st.Settings.RouterKind = "codex"
	sp.routerAskedAt = time.Now()
	sp.mu.Unlock()
	wRouter := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply", map[string]any{
		"machine": "", "kind": "codex", "confirm_router": true,
	}, "owner")
	if wRouter.Code != http.StatusConflict || !strings.Contains(wRouter.Body.String(), `"busy":true`) {
		t.Fatalf("expected 409 busy for active router turn, got %d %s", wRouter.Code, wRouter.Body.String())
	}
	sp.mu.Lock()
	sp.routerAskedAt = time.Time{}
	sp.mu.Unlock()

	// 3. Active local EngineManager handle for codex blocks Hub codex upgrade with 409.
	em, err := NewEngineManager(2, 8, func() EngineDriver { return nil })
	if err != nil {
		t.Fatal(err)
	}
	em.mu.Lock()
	em.active["local-w"] = &EngineHandle{driverName: appDriver, sessionState: "running"}
	em.mu.Unlock()
	s.engines = em
	wEng := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply", map[string]any{
		"machine": "", "kind": "codex", "confirm_router": true,
	}, "owner")
	if wEng.Code != http.StatusConflict || !strings.Contains(wEng.Body.String(), `"busy":true`) {
		t.Fatalf("expected 409 busy for active local engine handle, got %d %s", wEng.Code, wEng.Body.String())
	}
	if em.ActiveWorkCountForKind("agy") != 0 || em.ActiveWorkCountForKind("codex") != 1 {
		t.Fatalf("unexpected ActiveWorkCountForKind counts: codex=%d agy=%d", em.ActiveWorkCountForKind("codex"), em.ActiveWorkCountForKind("agy"))
	}
}

func TestCLIUpdateRouterConfirmAndModelCacheInvalidation(t *testing.T) {
	s, sp, handler := cliUpdateAuthFixture(t)
	tmp := t.TempDir()
	npmPrefix := filepath.Join(tmp, "npm")
	pkgJS := filepath.Join(npmPrefix, "lib", "node_modules", "@openai", "codex", "bin", "codex.js")
	binLink := filepath.Join(npmPrefix, "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(pkgJS), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(binLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pkgJS, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pkgJS, binLink); err != nil {
		t.Fatal(err)
	}

	var curVer atomic.Value
	curVer.Store("codex-cli 0.177.3")
	mgr := s.cliUpdateMgr()
	mgr.lookupBinFn = func(name, _ string) string {
		if name == "codex" {
			return binLink
		}
		return ""
	}
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return npmPrefix, true }
	mgr.writableDirFn = func(string) bool { return true }
	mgr.probeCmdFn = func(context.Context, string, string) (string, error) {
		return curVer.Load().(string), nil
	}
	var upgradeCalls atomic.Int32
	mgr.runUpgradeFn = func(context.Context, string, CLILocalVersion) (string, error) {
		upgradeCalls.Add(1)
		curVer.Store("codex-cli 0.180.0")
		return "updated to 0.180.0", nil
	}

	sp.mu.Lock()
	sp.st.Settings.RouterMachine = "hub"
	sp.st.Settings.RouterKind = "codex"
	sp.mu.Unlock()

	// Seed Hub machine model cache and local modelCache.
	s.cacheMachineModels("hub\x00codex", &ModelInfo{Kind: "codex", Models: []ModelOpt{{ID: "old"}}})
	localKey := s.scopeFor("codex").key(s.home)
	modelCache.Lock()
	modelCache.m[localKey] = modelMark{at: time.Now(), expires: time.Now().Add(time.Hour), info: &ModelInfo{Kind: "codex", Models: []ModelOpt{{ID: "old"}}}}
	modelCache.Unlock()
	t.Cleanup(func() {
		modelCache.Lock()
		delete(modelCache.m, localKey)
		modelCache.Unlock()
	})

	// Missing confirm_router -> 409 needs_confirm_router.
	w1 := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply", map[string]any{
		"machine": "", "kind": "codex",
	}, "owner")
	if w1.Code != http.StatusConflict || !strings.Contains(w1.Body.String(), `"needs_confirm_router":true`) {
		t.Fatalf("expected 409 needs_confirm_router, got %d %s", w1.Code, w1.Body.String())
	}
	if upgradeCalls.Load() != 0 {
		t.Fatalf("upgrade must not execute without confirm_router")
	}

	// Explicit confirm_router=true -> upgrades, re-probes, and invalidates /api/models caches.
	w2 := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply", map[string]any{
		"machine": "", "kind": "codex", "confirm_router": true,
	}, "owner")
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 after confirm_router, got %d %s", w2.Code, w2.Body.String())
	}
	var resp struct {
		OK      bool               `json:"ok"`
		From    string             `json:"from"`
		To      string             `json:"to"`
		Changed bool               `json:"changed"`
		Status  CLIUpdatesSnapshot `json:"status"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.From != "0.177.3" || resp.To != "0.180.0" || !resp.Changed {
		t.Fatalf("unexpected upgrade response: %+v", resp)
	}
	if resp.Status.Machines[0].Items["codex"].Version != "0.180.0" {
		t.Fatalf("expected CLI cache updated to 0.180.0, got %+v", resp.Status.Machines[0].Items["codex"])
	}
	s.modelCacheMu.Lock()
	_, hubStillCached := s.modelCache["hub\x00codex"]
	s.modelCacheMu.Unlock()
	modelCache.Lock()
	_, localStillCached := modelCache.m[localKey]
	modelCache.Unlock()
	if hubStillCached || localStillCached {
		t.Fatalf("expected model caches invalidated after upgrade, hub=%v local=%v", hubStillCached, localStillCached)
	}
}

func TestCLIUpdateOfflineAndLegacyNodeGracefulDegradation(t *testing.T) {
	s, _, handler := cliUpdateAuthFixture(t)
	legacySrv := httptest.NewServer(http.NotFoundHandler())
	defer legacySrv.Close()

	s.fleet.attach(&Machine{ID: "offline-n", Name: "OfflineNode", OS: "linux/amd64", Online: false})
	s.fleet.attach(&Machine{
		ID:     "legacy-n",
		Name:   "LegacyNode",
		OS:     "windows/amd64",
		Online: true,
		client: legacySrv.Client(),
	})
	// Route legacy client requests directly to httptest server.
	s.fleet.mu.Lock()
	s.fleet.remote["legacy-n"].client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cp := req.Clone(req.Context())
			cp.URL.Scheme = "http"
			cp.URL.Host = strings.TrimPrefix(legacySrv.URL, "http://")
			return http.DefaultTransport.RoundTrip(cp)
		}),
	}
	s.fleet.mu.Unlock()

	mgr := s.cliUpdateMgr()
	mgr.lookupBinFn = func(string, string) string { return "" }
	mgr.refreshAllSync(context.Background())
	snap := mgr.snapshot(false)

	var offFound, legFound bool
	for _, m := range snap.Machines {
		switch m.ID {
		case "offline-n":
			offFound = true
			if m.Status != "offline" {
				t.Fatalf("expected offline node status=offline, got %+v", m)
			}
		case "legacy-n":
			legFound = true
			if m.Status != "unsupported" || len(m.Items) != 0 {
				t.Fatalf("expected legacy 404 node status=unsupported with empty items, got %+v", m)
			}
		}
	}
	if !offFound || !legFound {
		t.Fatalf("missing test nodes in snapshot: %+v", snap.Machines)
	}

	wOff := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply", map[string]any{
		"machine": "offline-n", "kind": "codex",
	}, "owner")
	if wOff.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for offline node apply, got %d %s", wOff.Code, wOff.Body.String())
	}

	wLeg := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply", map[string]any{
		"machine": "legacy-n", "kind": "codex",
	}, "owner")
	if wLeg.Code != http.StatusNotImplemented || !strings.Contains(wLeg.Body.String(), `"unsupported":true`) {
		t.Fatalf("expected 501 unsupported for legacy node apply, got %d %s", wLeg.Code, wLeg.Body.String())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCLIUpdateAuthOwnerOnly(t *testing.T) {
	_, _, handler := cliUpdateAuthFixture(t)
	endpoints := []struct {
		method, path string
	}{
		{http.MethodGet, "/api/cli/updates"},
		{http.MethodPost, "/api/cli/updates/check"},
		{http.MethodPost, "/api/cli/updates/apply"},
	}
	for _, ep := range endpoints {
		wMach := cliUpdateReq(handler, ep.method, ep.path, map[string]any{"kind": "codex"}, "machine-tok")
		if wMach.Code != http.StatusForbidden {
			t.Fatalf("machine token must get 403 on %s %s, got %d %s", ep.method, ep.path, wMach.Code, wMach.Body.String())
		}
		wUnauth := cliUpdateReq(handler, ep.method, ep.path, map[string]any{"kind": "codex"}, "")
		if wUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated must get 401 on %s %s, got %d", ep.method, ep.path, wUnauth.Code)
		}
	}
}

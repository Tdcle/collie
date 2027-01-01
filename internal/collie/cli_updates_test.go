package collie

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

	// 1. Custom POSIX shell launcher wrapping standalone codex ELF binary + codex-package.json
	// (mirrors Hub /opt/collie-agent-runtime/launch/codex).
	codexRoot := filepath.Join(tmp, "opt")
	codexBin := filepath.Join(codexRoot, "bin", "codex")
	codexLaunch := filepath.Join(codexRoot, "launch", "codex")
	if err := os.MkdirAll(filepath.Dir(codexBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(codexLaunch), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	pkgMeta := `{"layoutVersion":1,"version":"0.172.0","target":"x86_64-unknown-linux-musl","variant":"codex","entrypoint":"bin/codex"}`
	if err := os.WriteFile(filepath.Join(codexRoot, "codex-package.json"), []byte(pkgMeta), 0o644); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nproxy=http://127.0.0.1:18793\nexport HTTPS_PROXY=\"$proxy\" HTTP_PROXY=\"$proxy\"\nexec " + codexBin + " \"$@\"\n"
	if err := os.WriteFile(codexLaunch, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := newCLIUpdateManager(nil)
	mgr.goos = "linux"
	mgr.goarch = "amd64"
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return filepath.Join(tmp, "usr-local"), true }
	mgr.writableDirFn = func(string) bool { return true }
	info := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", codexLaunch, &info)
	if info.InstallType != "standalone_binary" || !info.CanAutoUpgrade {
		t.Fatalf("expected standalone_binary with CanAutoUpgrade=true, got %+v", info)
	}
	if info.TargetPath != codexBin || info.TargetTriple != "x86_64-unknown-linux-musl" || strings.Contains(info.RecommendedCmd, "npm i -g") {
		t.Fatalf("unexpected standalone codex metadata: %+v", info)
	}

	// 1b. Launcher wrapping standalone codex ELF WITHOUT codex-package.json -> infers target from OS/Arch.
	codexNoMetaBin := filepath.Join(tmp, "opt-nometa", "bin", "codex")
	codexNoMetaLaunch := filepath.Join(tmp, "opt-nometa", "launch", "codex")
	if err := os.MkdirAll(filepath.Dir(codexNoMetaBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(codexNoMetaLaunch), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexNoMetaBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexNoMetaLaunch, []byte("#!/bin/sh\nexec "+codexNoMetaBin+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	noMetaInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", codexNoMetaLaunch, &noMetaInfo)
	if noMetaInfo.InstallType != "standalone_binary" || !noMetaInfo.CanAutoUpgrade || noMetaInfo.TargetTriple != "x86_64-unknown-linux-musl" {
		t.Fatalf("expected inferred standalone_binary codex, got %+v", noMetaInfo)
	}

	// 1c. Unwritable standalone codex target dir -> CanAutoUpgrade=false with accurate replacement command (not npm i -g).
	mgr.writableDirFn = func(string) bool { return false }
	roStandalone := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", codexLaunch, &roStandalone)
	if roStandalone.InstallType != "standalone_binary" || roStandalone.CanAutoUpgrade {
		t.Fatalf("expected unwritable standalone codex to disable auto-upgrade, got %+v", roStandalone)
	}
	if !strings.Contains(roStandalone.UpgradeReason, "不可写") || !strings.Contains(roStandalone.RecommendedCmd, codexBin) || strings.Contains(roStandalone.RecommendedCmd, "npm i -g") {
		t.Fatalf("unexpected unwritable standalone codex hint: %+v", roStandalone)
	}
	mgr.writableDirFn = func(string) bool { return true }

	// 1d. Unsupported target triple in codex-package.json -> CanAutoUpgrade=false without misleading npm i -g.
	codexOddRoot := filepath.Join(tmp, "opt-odd")
	codexOddBin := filepath.Join(codexOddRoot, "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(codexOddBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexOddBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexOddRoot, "codex-package.json"), []byte(`{"target":"riscv64-unknown-linux-musl","entrypoint":"bin/codex"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	oddInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", codexOddBin, &oddInfo)
	if oddInfo.InstallType != "standalone_binary" || oddInfo.CanAutoUpgrade || strings.Contains(oddInfo.RecommendedCmd, "npm i -g") {
		t.Fatalf("expected unsupported arch standalone codex to degrade cleanly, got %+v", oddInfo)
	}

	// 1e. Unresolved dynamic wrapper & wrapper pointing to script -> launcher_wrapper, CanAutoUpgrade=false.
	dynLaunch := filepath.Join(tmp, "opt", "launch", "codex-dyn")
	if err := os.WriteFile(dynLaunch, []byte("#!/bin/sh\nexec \"$CODEX_BIN\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dynInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", dynLaunch, &dynInfo)
	if dynInfo.InstallType != "launcher_wrapper" || dynInfo.CanAutoUpgrade {
		t.Fatalf("expected unresolved dynamic codex wrapper to stay launcher_wrapper, got %+v", dynInfo)
	}
	scriptTarget := filepath.Join(tmp, "opt", "bin", "codex-script.js")
	scriptLaunch := filepath.Join(tmp, "opt", "launch", "codex-script")
	if err := os.WriteFile(scriptTarget, []byte("#!/usr/bin/env node\nconsole.log('hi')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptLaunch, []byte("#!/bin/sh\nexec "+scriptTarget+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	scriptInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", scriptLaunch, &scriptInfo)
	if scriptInfo.InstallType != "launcher_wrapper" || scriptInfo.CanAutoUpgrade {
		t.Fatalf("expected wrapper pointing to script to stay launcher_wrapper, got %+v", scriptInfo)
	}

	// 1f. Direct standalone codex ELF (no launcher) in writable dir -> standalone_binary, CanAutoUpgrade=true.
	directInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", codexBin, &directInfo)
	if directInfo.InstallType != "standalone_binary" || !directInfo.CanAutoUpgrade {
		t.Fatalf("expected direct standalone codex binary to allow auto-upgrade, got %+v", directInfo)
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

func makeTestCodexTarball(t *testing.T, entryName string, content []byte) (tgz []byte, sriSHA512 string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: entryName,
		Mode: 0o755,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	tgz = buf.Bytes()
	sum := sha512.Sum512(tgz)
	sriSHA512 = "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	return tgz, sriSHA512
}

func assertNoCodexTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".codex-") {
			t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
		}
	}
}

func TestCLIUpdateStandaloneCodexUpgradeSuccessAndFailures(t *testing.T) {
	hubLauncher := "#!/bin/sh\n" +
		"proxy=http://127.0.0.1:18793\n" +
		"export HTTPS_PROXY=\"$proxy\" HTTP_PROXY=\"$proxy\" ALL_PROXY=\"$proxy\" https_proxy=\"$proxy\" http_proxy=\"$proxy\" all_proxy=\"$proxy\"\n" +
		"export NO_PROXY=\"127.0.0.1,localhost,::1${NO_PROXY:+,$NO_PROXY}\" no_proxy=\"127.0.0.1,localhost,::1${no_proxy:+,$no_proxy}\"\n" +
		"exec /opt/collie-agent-runtime/bin/codex \"$@\"\n"
	if got := parseShellProxyURL(hubLauncher); got != "http://127.0.0.1:18793" {
		t.Fatalf("parseShellProxyURL = %q, want http://127.0.0.1:18793", got)
	}

	setupRuntime := func(t *testing.T) (binDir, codexBin, launchPath, metaPath string, origBin, origLaunch, origMeta []byte) {
		t.Helper()
		root := t.TempDir()
		binDir = filepath.Join(root, "bin")
		launchDir := filepath.Join(root, "launch")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(launchDir, 0o755); err != nil {
			t.Fatal(err)
		}
		codexBin = filepath.Join(binDir, "codex")
		launchPath = filepath.Join(launchDir, "codex")
		metaPath = filepath.Join(root, "codex-package.json")
		origBin = []byte{0x7f, 'E', 'L', 'F', 'o', 'l', 'd', 0}
		origLaunch = []byte("#!/bin/sh\nproxy=http://127.0.0.1:18793\nexport HTTPS_PROXY=\"$proxy\"\nexec " + codexBin + " \"$@\"\n")
		origMeta = []byte(`{"layoutVersion":1,"version":"0.172.0","target":"x86_64-unknown-linux-musl","entrypoint":"bin/codex"}`)
		if err := os.WriteFile(codexBin, origBin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(launchPath, origLaunch, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(metaPath, origMeta, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	serveMockRegistry := func(t *testing.T, tgz []byte, sri string) *httptest.Server {
		t.Helper()
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/@openai/codex/latest":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"version": "0.180.0",
					"optionalDependencies": map[string]string{
						"@openai/codex-linux-x64": "npm:@openai/codex@0.180.0-linux-x64",
					},
				})
			case "/@openai/codex/0.180.0-linux-x64":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"version": "0.180.0-linux-x64",
					"dist": map[string]string{
						"tarball":   srv.URL + "/@openai/codex/-/codex-0.180.0-linux-x64.tgz",
						"integrity": sri,
					},
				})
			case "/@openai/codex/-/codex-0.180.0-linux-x64.tgz":
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(tgz)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	t.Run("success_atomic_replace_preserves_launcher_and_meta", func(t *testing.T) {
		binDir, codexBin, launchPath, metaPath, _, origLaunch, origMeta := setupRuntime(t)
		newBin := []byte("#!/bin/sh\necho \"codex-cli 0.180.0\"\n")
		tgz, sri := makeTestCodexTarball(t, "package/vendor/x86_64-unknown-linux-musl/bin/codex", newBin)
		srv := serveMockRegistry(t, tgz, sri)

		mgr := newCLIUpdateManager(nil)
		mgr.registryURLs = map[string]string{"codex": srv.URL + "/@openai/codex/latest"}
		mgr.httpClient = srv.Client()
		mgr.goos = "linux"
		mgr.goarch = "amd64"
		if runtime.GOOS == "windows" {
			mgr.verifyBinFn = func(context.Context, string) (string, error) { return "codex-cli 0.180.0", nil }
		}
		info := CLILocalVersion{
			Kind:           "codex",
			Installed:      true,
			BinPath:        launchPath,
			TargetPath:     codexBin,
			TargetTriple:   "x86_64-unknown-linux-musl",
			InstallType:    "standalone_binary",
			CanAutoUpgrade: true,
		}
		out, err := mgr.upgradeStandaloneCodexBinary(context.Background(), info)
		if err != nil {
			t.Fatalf("upgradeStandaloneCodexBinary failed: %v", err)
		}
		if !strings.Contains(out, "0.180.0") || !strings.Contains(out, "sha512") {
			t.Fatalf("unexpected upgrade output: %q", out)
		}
		gotBin, err := os.ReadFile(codexBin)
		if err != nil || !bytes.Equal(gotBin, newBin) {
			t.Fatalf("codex binary was not replaced cleanly: err=%v len=%d", err, len(gotBin))
		}
		gotLaunch, _ := os.ReadFile(launchPath)
		gotMeta, _ := os.ReadFile(metaPath)
		if !bytes.Equal(gotLaunch, origLaunch) {
			t.Fatalf("launcher script was modified")
		}
		if !bytes.Equal(gotMeta, origMeta) {
			t.Fatalf("codex-package.json was modified")
		}
		assertNoCodexTempFiles(t, binDir)
	})

	t.Run("sha512_mismatch_preserves_old_binary", func(t *testing.T) {
		binDir, codexBin, launchPath, _, origBin, origLaunch, _ := setupRuntime(t)
		newBin := []byte("#!/bin/sh\necho \"codex-cli 0.180.0\"\n")
		tgz, _ := makeTestCodexTarball(t, "package/vendor/x86_64-unknown-linux-musl/bin/codex", newBin)
		badSum := sha512.Sum512([]byte("corrupted"))
		badSRI := "sha512-" + base64.StdEncoding.EncodeToString(badSum[:])
		srv := serveMockRegistry(t, tgz, badSRI)

		mgr := newCLIUpdateManager(nil)
		mgr.registryURLs = map[string]string{"codex": srv.URL + "/@openai/codex/latest"}
		mgr.httpClient = srv.Client()
		info := CLILocalVersion{
			Kind: "codex", Installed: true, BinPath: launchPath, TargetPath: codexBin,
			TargetTriple: "x86_64-unknown-linux-musl", InstallType: "standalone_binary", CanAutoUpgrade: true,
		}
		if _, err := mgr.upgradeStandaloneCodexBinary(context.Background(), info); err == nil || !strings.Contains(err.Error(), "校验失败") {
			t.Fatalf("expected sha512 mismatch error, got %v", err)
		}
		gotBin, _ := os.ReadFile(codexBin)
		gotLaunch, _ := os.ReadFile(launchPath)
		if !bytes.Equal(gotBin, origBin) || !bytes.Equal(gotLaunch, origLaunch) {
			t.Fatalf("old binary or launcher altered on checksum failure")
		}
		assertNoCodexTempFiles(t, binDir)
	})

	t.Run("smoke_version_crash_preserves_old_binary", func(t *testing.T) {
		binDir, codexBin, launchPath, _, origBin, _, _ := setupRuntime(t)
		badBin := []byte("#!/bin/sh\necho \"boom\" >&2\nexit 2\n")
		tgz, sri := makeTestCodexTarball(t, "package/vendor/x86_64-unknown-linux-musl/bin/codex", badBin)
		srv := serveMockRegistry(t, tgz, sri)

		mgr := newCLIUpdateManager(nil)
		mgr.registryURLs = map[string]string{"codex": srv.URL + "/@openai/codex/latest"}
		mgr.httpClient = srv.Client()
		if runtime.GOOS == "windows" {
			mgr.verifyBinFn = func(context.Context, string) (string, error) { return "boom", os.ErrInvalid }
		}
		info := CLILocalVersion{
			Kind: "codex", Installed: true, BinPath: launchPath, TargetPath: codexBin,
			TargetTriple: "x86_64-unknown-linux-musl", InstallType: "standalone_binary", CanAutoUpgrade: true,
		}
		if _, err := mgr.upgradeStandaloneCodexBinary(context.Background(), info); err == nil || !strings.Contains(err.Error(), "试跑 --version 失败") {
			t.Fatalf("expected smoke-run failure, got %v", err)
		}
		gotBin, _ := os.ReadFile(codexBin)
		if !bytes.Equal(gotBin, origBin) {
			t.Fatalf("old binary altered after smoke-run failure")
		}
		assertNoCodexTempFiles(t, binDir)
	})

	t.Run("smoke_version_mismatch_preserves_old_binary", func(t *testing.T) {
		binDir, codexBin, launchPath, _, origBin, _, _ := setupRuntime(t)
		wrongBin := []byte("#!/bin/sh\necho \"codex-cli 0.179.0\"\n")
		tgz, sri := makeTestCodexTarball(t, "package/vendor/x86_64-unknown-linux-musl/bin/codex", wrongBin)
		srv := serveMockRegistry(t, tgz, sri)

		mgr := newCLIUpdateManager(nil)
		mgr.registryURLs = map[string]string{"codex": srv.URL + "/@openai/codex/latest"}
		mgr.httpClient = srv.Client()
		if runtime.GOOS == "windows" {
			mgr.verifyBinFn = func(context.Context, string) (string, error) { return "codex-cli 0.179.0", nil }
		}
		info := CLILocalVersion{
			Kind: "codex", Installed: true, BinPath: launchPath, TargetPath: codexBin,
			TargetTriple: "x86_64-unknown-linux-musl", InstallType: "standalone_binary", CanAutoUpgrade: true,
		}
		if _, err := mgr.upgradeStandaloneCodexBinary(context.Background(), info); err == nil || !strings.Contains(err.Error(), "不一致") {
			t.Fatalf("expected version mismatch error, got %v", err)
		}
		gotBin, _ := os.ReadFile(codexBin)
		if !bytes.Equal(gotBin, origBin) {
			t.Fatalf("old binary altered after version mismatch")
		}
		assertNoCodexTempFiles(t, binDir)
	})
}

func TestCLIUpdateApplyAll(t *testing.T) {
	s, sp, handler := cliUpdateAuthFixture(t)
	tmp := t.TempDir()

	// Hub standalone codex binary (with codex-package.json) + writable agy (active router).
	codexRoot := filepath.Join(tmp, "opt")
	codexBin := filepath.Join(codexRoot, "bin", "codex")
	codexLaunch := filepath.Join(codexRoot, "launch", "codex")
	agyBin := filepath.Join(tmp, "bin", "agy")
	for _, d := range []string{filepath.Dir(codexBin), filepath.Dir(codexLaunch), filepath.Dir(agyBin)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(codexBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexRoot, "codex-package.json"), []byte(`{"target":"x86_64-unknown-linux-musl","entrypoint":"bin/codex"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexLaunch, []byte("#!/bin/sh\nexec "+codexBin+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}

	var nodeClaudeCalls atomic.Int32
	var nodeCodexCalls atomic.Int32
	node1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Kind string `json:"kind"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Kind {
		case "claude":
			nodeClaudeCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cliLocalUpgradeResult{
				OK:      true,
				Kind:    "claude",
				From:    "2.1.350",
				To:      "2.1.358",
				Changed: true,
				Item: CLILocalVersion{
					Kind: "claude", Installed: true, Version: "2.1.358",
					InstallType: "npm_global", CanAutoUpgrade: true,
				},
			})
		case "codex":
			nodeCodexCalls.Add(1)
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(cliLocalUpgradeResult{Kind: "codex", Busy: true, Error: "busy"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer node1Srv.Close()

	s.fleet.attach(&Machine{ID: "node1", Name: "Node1", OS: "linux/amd64", Online: true})
	s.fleet.attach(&Machine{ID: "node2", Name: "Node2", OS: "linux/amd64", Online: true})
	s.fleet.mu.Lock()
	s.fleet.remote["node1"].client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cp := req.Clone(req.Context())
			cp.URL.Scheme = "http"
			cp.URL.Host = strings.TrimPrefix(node1Srv.URL, "http://")
			return http.DefaultTransport.RoundTrip(cp)
		}),
	}
	s.fleet.mu.Unlock()

	sp.mu.Lock()
	sp.st.Settings.RouterMachine = "hub"
	sp.st.Settings.RouterKind = "agy"
	sp.st.Workers["w-busy"] = &Worker{Name: "w-busy", Machine: "node1", Kind: "codex", Status: "working"}
	sp.mu.Unlock()

	var hubCodexVer atomic.Value
	var hubAgyVer atomic.Value
	hubCodexVer.Store("codex-cli 0.177.3")
	hubAgyVer.Store("1.5.30")
	var hubCodexCalls, hubAgyCalls atomic.Int32

	mgr := s.cliUpdateMgr()
	mgr.goos = "linux"
	mgr.goarch = "amd64"
	mgr.writableDirFn = func(string) bool { return true }
	mgr.lookupBinFn = func(name, _ string) string {
		switch name {
		case "codex":
			return codexLaunch
		case "agy":
			return agyBin
		default:
			return ""
		}
	}
	mgr.probeCmdFn = func(_ context.Context, kind, _ string) (string, error) {
		if kind == "codex" {
			return hubCodexVer.Load().(string), nil
		}
		return hubAgyVer.Load().(string), nil
	}
	mgr.runUpgradeFn = func(_ context.Context, kind string, _ CLILocalVersion) (string, error) {
		if kind == "codex" {
			hubCodexCalls.Add(1)
			hubCodexVer.Store("codex-cli 0.180.0")
			return "upgraded codex", nil
		}
		hubAgyCalls.Add(1)
		hubAgyVer.Store("1.6.4")
		return "upgraded agy", nil
	}

	seedCaches := func() {
		now := time.Now()
		mgr.mu.Lock()
		mgr.upstream["codex"] = cliUpstreamCacheEntry{latest: "0.180.0", checkedAt: now, expiresAt: now.Add(cliUpdateCacheTTL)}
		mgr.upstream["claude"] = cliUpstreamCacheEntry{latest: "2.1.358", checkedAt: now, expiresAt: now.Add(cliUpdateCacheTTL)}
		mgr.machines[""] = cliMachineCacheEntry{
			status: "ok", probedAt: now, expiresAt: now.Add(cliUpdateCacheTTL),
			items: map[string]CLILocalVersion{
				"codex": {Kind: "codex", Installed: true, Version: "0.177.3", InstallType: "standalone_binary", CanAutoUpgrade: true, TargetPath: codexBin, BinPath: codexLaunch, TargetTriple: "x86_64-unknown-linux-musl"},
				"agy":   {Kind: "agy", Installed: true, Version: "1.5.30", InstallType: "agy_self", CanAutoUpgrade: true, BinPath: agyBin},
			},
		}
		mgr.machines["node1"] = cliMachineCacheEntry{
			status: "ok", probedAt: now, expiresAt: now.Add(cliUpdateCacheTTL),
			items: map[string]CLILocalVersion{
				"codex":  {Kind: "codex", Installed: true, Version: "0.177.3", InstallType: "npm_global", CanAutoUpgrade: true},
				"agy":    {Kind: "agy", Installed: true, Version: "1.6.4", InstallType: "agy_self", CanAutoUpgrade: true},
				"claude": {Kind: "claude", Installed: true, Version: "2.1.350", InstallType: "npm_global", CanAutoUpgrade: true},
			},
		}
		mgr.machines["node2"] = cliMachineCacheEntry{
			status: "ok", probedAt: now, expiresAt: now.Add(cliUpdateCacheTTL),
			items: map[string]CLILocalVersion{
				"codex": {Kind: "codex", Installed: true, Version: "0.177.3", InstallType: "standalone_binary", CanAutoUpgrade: false},
			},
		}
		mgr.mu.Unlock()
		hubCodexVer.Store("codex-cli 0.177.3")
		hubAgyVer.Store("1.5.30")
	}

	seedCaches()
	s.cacheMachineModels("hub\x00codex", &ModelInfo{Kind: "codex", Models: []ModelOpt{{ID: "old"}}})
	s.cacheMachineModels("node1\x00claude", &ModelInfo{Kind: "claude", Models: []ModelOpt{{ID: "old"}}})

	// 1. Missing confirm_router -> 409 needs_confirm_router with router_items, zero executions.
	w1 := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply-all", map[string]any{}, "owner")
	if w1.Code != http.StatusConflict || !strings.Contains(w1.Body.String(), `"needs_confirm_router":true`) {
		t.Fatalf("expected 409 needs_confirm_router, got %d %s", w1.Code, w1.Body.String())
	}
	if hubCodexCalls.Load() != 0 || hubAgyCalls.Load() != 0 || nodeClaudeCalls.Load() != 0 {
		t.Fatalf("apply-all must not run before router confirmation")
	}

	// 2. confirm_router=true -> upgrades idle Hub codex, Hub agy, node1 claude; skips busy node1 codex; excludes node2 manual codex.
	w2 := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply-all", map[string]any{"confirm_router": true}, "owner")
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 on apply-all, got %d %s", w2.Code, w2.Body.String())
	}
	var resp struct {
		OK       bool                    `json:"ok"`
		Total    int                     `json:"total"`
		Upgraded []CLIApplyAllItemResult `json:"upgraded"`
		Skipped  []CLIApplyAllItemResult `json:"skipped"`
		Failed   []CLIApplyAllItemResult `json:"failed"`
		Status   CLIUpdatesSnapshot      `json:"status"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Total != 4 || len(resp.Upgraded) != 3 || len(resp.Skipped) != 1 || len(resp.Failed) != 0 {
		t.Fatalf("unexpected apply-all summary: total=%d up=%+v skip=%+v fail=%+v", resp.Total, resp.Upgraded, resp.Skipped, resp.Failed)
	}
	if resp.Skipped[0].Machine != "node1" || resp.Skipped[0].Kind != "codex" || resp.Skipped[0].Status != "skipped_busy" {
		t.Fatalf("expected node1 codex skipped_busy, got %+v", resp.Skipped[0])
	}
	if nodeCodexCalls.Load() != 0 {
		t.Fatalf("busy node1 codex must be skipped before forwarding")
	}
	s.modelCacheMu.Lock()
	_, hubCodexCached := s.modelCache["hub\x00codex"]
	_, nodeClaudeCached := s.modelCache["node1\x00claude"]
	s.modelCacheMu.Unlock()
	if hubCodexCached || nodeClaudeCached {
		t.Fatalf("expected upgraded model caches invalidated, hub=%v node1=%v", hubCodexCached, nodeClaudeCached)
	}

	// 3. Machine filter upgrades only matching machine.
	seedCaches()
	hubCodexCalls.Store(0)
	hubAgyCalls.Store(0)
	nodeClaudeCalls.Store(0)
	w3 := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply-all", map[string]any{"machine": "hub", "confirm_router": true}, "owner")
	if w3.Code != http.StatusOK {
		t.Fatalf("filtered apply-all failed: %d %s", w3.Code, w3.Body.String())
	}
	if hubCodexCalls.Load() != 1 || hubAgyCalls.Load() != 1 || nodeClaudeCalls.Load() != 0 {
		t.Fatalf("expected only hub upgraded, got codex=%d agy=%d node1Claude=%d", hubCodexCalls.Load(), hubAgyCalls.Load(), nodeClaudeCalls.Load())
	}

	// 4. Held per-item apply lock marks that item skipped_busy without aborting others.
	seedCaches()
	hubCodexCalls.Store(0)
	hubAgyCalls.Store(0)
	if !mgr.tryAcquireApply("", "codex") {
		t.Fatal("failed to acquire apply lock")
	}
	w4 := cliUpdateReq(handler, http.MethodPost, "/api/cli/updates/apply-all", map[string]any{"machine": "hub", "confirm_router": true}, "owner")
	mgr.releaseApply("", "codex")
	if w4.Code != http.StatusOK {
		t.Fatalf("lock-skip apply-all failed: %d %s", w4.Code, w4.Body.String())
	}
	if hubCodexCalls.Load() != 0 || hubAgyCalls.Load() != 1 {
		t.Fatalf("expected locked codex skipped and agy upgraded, got codex=%d agy=%d", hubCodexCalls.Load(), hubAgyCalls.Load())
	}
	if !strings.Contains(w4.Body.String(), `"skipped_busy"`) {
		t.Fatalf("expected skipped_busy in response, got %s", w4.Body.String())
	}
}

func TestCLIUpdateAuthOwnerOnly(t *testing.T) {
	_, _, handler := cliUpdateAuthFixture(t)
	endpoints := []struct {
		method, path string
	}{
		{http.MethodGet, "/api/cli/updates"},
		{http.MethodPost, "/api/cli/updates/check"},
		{http.MethodPost, "/api/cli/updates/apply"},
		{http.MethodPost, "/api/cli/updates/apply-all"},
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

func TestCLIUpdateVoltaHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_CLI_VOLTA_HELPER") != "1" {
		return
	}
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if outPath := os.Getenv("GO_CLI_VOLTA_ARGS_FILE"); outPath != "" {
		b, _ := json.Marshal(args)
		_ = os.WriteFile(outPath, b, 0o600)
	}
	if os.Getenv("GO_CLI_VOLTA_HELPER_FAIL") == "1" {
		fmt.Fprintln(os.Stderr, "volta mock failure")
		os.Exit(2)
	}
	fmt.Printf("volta mock ok: %v\n", args)
	os.Exit(0)
}

func TestCLIUpdateVoltaClassification(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// 1. Windows default %LOCALAPPDATA%\Volta\bin shims for claude & codex.
	mgr := newCLIUpdateManager(nil)
	mgr.goos = "windows"
	mgr.goarch = "amd64"
	mgr.voltaHomeFn = func() string { return "" }
	mgr.voltaBinFn = func(string) string { return `C:\Program Files\Volta\volta.exe` }
	mgr.writableDirFn = func(string) bool { return true }
	mgr.npmPrefixFn = func(context.Context) (string, bool) { return `C:\Users\26422\AppData\Roaming\npm`, true }

	winClaude := CLILocalVersion{Kind: "claude", Installed: true}
	mgr.inspectCLIInstall(ctx, "claude", `C:\Users\26422\AppData\Local\Volta\bin\claude.cmd`, &winClaude)
	if winClaude.InstallType != "volta" || !winClaude.CanAutoUpgrade || winClaude.RecommendedCmd != "volta install @anthropic-ai/claude-code@latest" {
		t.Fatalf("unexpected Windows Volta claude classification: %+v", winClaude)
	}
	winCodex := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", `C:\Users\26422\AppData\Local\Volta\bin\codex.cmd`, &winCodex)
	if winCodex.InstallType != "volta" || !winCodex.CanAutoUpgrade || winCodex.RecommendedCmd != "volta install @openai/codex@latest" {
		t.Fatalf("unexpected Windows Volta codex classification: %+v", winCodex)
	}

	// 2. Custom VOLTA_HOME on both Windows and Unix.
	mgr.voltaHomeFn = func() string { return `D:\CustomV` }
	winCustom := CLILocalVersion{Kind: "claude", Installed: true}
	mgr.inspectCLIInstall(ctx, "claude", `D:\CustomV\bin\claude.cmd`, &winCustom)
	if winCustom.InstallType != "volta" || !winCustom.CanAutoUpgrade || winCustom.RecommendedCmd != "volta install @anthropic-ai/claude-code@latest" {
		t.Fatalf("expected custom Windows VOLTA_HOME detected, got %+v", winCustom)
	}

	mgr.goos = "linux"
	mgr.voltaHomeFn = func() string { return "/opt/my-volta" }
	mgr.voltaBinFn = func(string) string { return "/opt/my-volta/bin/volta" }
	unixCustom := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", "/opt/my-volta/bin/codex", &unixCustom)
	if unixCustom.InstallType != "volta" || !unixCustom.CanAutoUpgrade || unixCustom.RecommendedCmd != "volta install @openai/codex@latest" {
		t.Fatalf("expected custom Unix VOLTA_HOME detected, got %+v", unixCustom)
	}

	// 3. Unix ~/.volta/bin/codex symlinked to ELF volta-shim (or direct ELF in .volta/bin)
	// must classify as volta, NOT standalone_binary.
	mgr.voltaHomeFn = func() string { return "" }
	voltaUnixRoot := filepath.Join(tmp, "home", ".volta")
	voltaUnixBin := filepath.Join(voltaUnixRoot, "bin")
	voltaTools := filepath.Join(voltaUnixRoot, "tools")
	voltaShim := filepath.Join(tmp, "shim-store", "volta-shim")
	for _, d := range []string{voltaUnixBin, voltaTools, filepath.Dir(voltaShim)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(voltaShim, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	codexVoltaUnix := filepath.Join(voltaUnixBin, "codex")
	if err := os.Symlink(voltaShim, codexVoltaUnix); err != nil {
		// Restricted Windows environments may disallow symlinks; fall back to direct ELF shim file.
		if werr := os.WriteFile(codexVoltaUnix, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); werr != nil {
			t.Fatal(werr)
		}
	}
	unixShimInfo := CLILocalVersion{Kind: "codex", Installed: true}
	mgr.inspectCLIInstall(ctx, "codex", codexVoltaUnix, &unixShimInfo)
	if unixShimInfo.InstallType != "volta" || !unixShimInfo.CanAutoUpgrade || unixShimInfo.RecommendedCmd != "volta install @openai/codex@latest" {
		t.Fatalf("expected Unix .volta/bin ELF shim classified as volta (not standalone_binary), got %+v", unixShimInfo)
	}

	// 4. Missing volta executable degrades cleanly with correct volta install command.
	mgr.voltaBinFn = func(string) string { return "" }
	mgr.goos = "windows"
	noVolta := CLILocalVersion{Kind: "claude", Installed: true}
	mgr.inspectCLIInstall(ctx, "claude", `C:\Users\26422\AppData\Local\Volta\bin\claude.cmd`, &noVolta)
	if noVolta.InstallType != "volta" || noVolta.CanAutoUpgrade || noVolta.RecommendedCmd != "volta install @anthropic-ai/claude-code@latest" {
		t.Fatalf("expected missing volta to disable auto-upgrade with volta cmd, got %+v", noVolta)
	}
	if !strings.Contains(strings.ToLower(noVolta.UpgradeReason), "volta") {
		t.Fatalf("expected clear missing-volta reason, got %+v", noVolta)
	}

	// 5. Unwritable Volta root, bin, or tools dir disables auto-upgrade cleanly.
	mgr.goos = "linux"
	mgr.voltaBinFn = func(string) string { return filepath.Join(voltaUnixBin, "volta") }
	for _, blocked := range []string{voltaUnixRoot, voltaUnixBin, voltaTools} {
		mgr.writableDirFn = func(dir string) bool { return filepath.Clean(dir) != filepath.Clean(blocked) }
		ro := CLILocalVersion{Kind: "codex", Installed: true}
		mgr.inspectCLIInstall(ctx, "codex", codexVoltaUnix, &ro)
		if ro.InstallType != "volta" || ro.CanAutoUpgrade || ro.RecommendedCmd != "volta install @openai/codex@latest" {
			t.Fatalf("expected unwritable %s to disable volta auto-upgrade, got %+v", blocked, ro)
		}
		if !strings.Contains(ro.UpgradeReason, "不可写") || !strings.Contains(ro.UpgradeReason, blocked) {
			t.Fatalf("expected unwritable reason naming %s, got %+v", blocked, ro)
		}
	}
}

func TestCLIUpdateVoltaUpgradeExecution(t *testing.T) {
	s, _, _ := cliUpdateAuthFixture(t)
	tmp := t.TempDir()
	voltaRoot := filepath.Join(tmp, "Volta")
	voltaBinDir := filepath.Join(voltaRoot, "bin")
	if err := os.MkdirAll(filepath.Join(voltaRoot, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(voltaBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shimName := "claude"
	if runtime.GOOS == "windows" {
		shimName = "claude.cmd"
	}
	claudeShim := filepath.Join(voltaBinDir, shimName)
	if err := os.WriteFile(claudeShim, []byte("@echo off\r\necho shim\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	argsFile := filepath.Join(tmp, "volta-args.json")
	mgr := s.cliUpdateMgr()
	mgr.voltaHomeFn = func() string { return voltaRoot }
	mgr.voltaBinFn = func(string) string { return "volta-mock" }
	mgr.lookupBinFn = func(name, _ string) string {
		if name == "claude" {
			return claudeShim
		}
		return ""
	}
	mgr.probeCmdFn = func(context.Context, string, string) (string, error) {
		if _, err := os.Stat(argsFile); err == nil {
			return "2.1.358 (Claude Code)", nil
		}
		return "2.1.350 (Claude Code)", nil
	}
	mgr.execUpgradeCmdFn = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if name != "volta-mock" {
			t.Errorf("expected volta-mock binary, got %q", name)
		}
		cmdArgs := append([]string{"-test.run=TestCLIUpdateVoltaHelperProcess", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = append(os.Environ(), "GO_WANT_CLI_VOLTA_HELPER=1", "GO_CLI_VOLTA_ARGS_FILE="+argsFile)
		return cmd
	}

	localKey := s.scopeFor("claude").key(s.home)
	modelCache.Lock()
	modelCache.m[localKey] = modelMark{at: time.Now(), expires: time.Now().Add(time.Hour), info: &ModelInfo{Kind: "claude", Models: []ModelOpt{{ID: "old"}}}}
	modelCache.Unlock()
	t.Cleanup(func() {
		modelCache.Lock()
		delete(modelCache.m, localKey)
		modelCache.Unlock()
	})

	code, res := s.executeLocalCLIUpgrade(context.Background(), "claude")
	if code != http.StatusOK || !res.OK || res.From != "2.1.350" || res.To != "2.1.358" || !res.Changed {
		t.Fatalf("unexpected volta upgrade result: code=%d res=%+v", code, res)
	}
	if res.Item.InstallType != "volta" {
		t.Fatalf("expected post-probe install_type=volta, got %+v", res.Item)
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("helper subprocess did not record args: %v", err)
	}
	var gotArgs []string
	if err := json.Unmarshal(rawArgs, &gotArgs); err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"install", "@anthropic-ai/claude-code@latest"}
	if len(gotArgs) != len(wantArgs) || gotArgs[0] != wantArgs[0] || gotArgs[1] != wantArgs[1] {
		t.Fatalf("volta args = %v, want %v", gotArgs, wantArgs)
	}
	modelCache.Lock()
	_, stillCached := modelCache.m[localKey]
	modelCache.Unlock()
	if stillCached {
		t.Fatalf("expected local claude model cache invalidated after volta upgrade")
	}
}

func TestSettingsCLIAutoUpgradePersistenceAndSnapshot(t *testing.T) {
	s, sp, handler := cliUpdateAuthFixture(t)
	mgr := s.cliUpdateMgr()

	// 1. Legacy settings JSON without cli_auto_upgrade defaults to false.
	legacyJSON := `{"router_kind":"codex","worker_kind":"codex","worker_cwd":"~","notify_level":"normal","update_policy":"notify"}`
	if _, err := sp.db.Exec(`INSERT OR REPLACE INTO kv(k, v) VALUES ('settings', ?)`, legacyJSON); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadState(sp.db, s.home)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Settings.CLIAutoUpgrade {
		t.Fatalf("expected legacy cli_auto_upgrade=false, got true")
	}

	wGetSet := cliUpdateReq(handler, http.MethodGet, "/api/super/settings", nil, "owner")
	if wGetSet.Code != http.StatusOK || !strings.Contains(wGetSet.Body.String(), `"cli_auto_upgrade":false`) {
		t.Fatalf("expected GET /api/super/settings to expose cli_auto_upgrade:false, got %d %s", wGetSet.Code, wGetSet.Body.String())
	}
	wGetCLI := cliUpdateReq(handler, http.MethodGet, "/api/cli/updates", nil, "owner")
	if wGetCLI.Code != http.StatusOK || !strings.Contains(wGetCLI.Body.String(), `"auto_upgrade":false`) {
		t.Fatalf("expected GET /api/cli/updates to expose auto_upgrade:false, got %d %s", wGetCLI.Code, wGetCLI.Body.String())
	}

	// 2. Partial POST enabling cli_auto_upgrade persists, updates snapshot, and wakes loop with forceNextCheck.
	wOn := cliUpdateReq(handler, http.MethodPost, "/api/super/settings", map[string]any{
		"settings": map[string]any{"cli_auto_upgrade": true},
	}, "owner")
	if wOn.Code != http.StatusOK || !strings.Contains(wOn.Body.String(), `"cli_auto_upgrade":true`) {
		t.Fatalf("enable cli_auto_upgrade failed: %d %s", wOn.Code, wOn.Body.String())
	}
	reloaded, err := loadState(sp.db, s.home)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Settings.CLIAutoUpgrade || reloaded.Settings.RouterKind != "codex" || reloaded.Settings.UpdatePolicy != UpdatePolicyNotify {
		t.Fatalf("unexpected reloaded settings after partial toggle: %+v", reloaded.Settings)
	}
	wGetCLI2 := cliUpdateReq(handler, http.MethodGet, "/api/cli/updates", nil, "owner")
	if wGetCLI2.Code != http.StatusOK || !strings.Contains(wGetCLI2.Body.String(), `"auto_upgrade":true`) {
		t.Fatalf("expected GET /api/cli/updates auto_upgrade:true, got %d %s", wGetCLI2.Code, wGetCLI2.Body.String())
	}
	select {
	case <-mgr.wakeCh:
	default:
		t.Fatalf("expected enabling cli_auto_upgrade to signal wakeCh")
	}
	if !mgr.consumeForceNextCheck() {
		t.Fatalf("expected enabling cli_auto_upgrade to set forceNextCheck=true")
	}

	// 3. Full settings POST omitting cli_auto_upgrade preserves true.
	wFull := cliUpdateReq(handler, http.MethodPost, "/api/super/settings", map[string]any{
		"settings": map[string]any{
			"router_kind": "codex", "worker_kind": "codex", "worker_cwd": "~", "notify_level": "normal",
		},
	}, "owner")
	if wFull.Code != http.StatusOK || !strings.Contains(wFull.Body.String(), `"cli_auto_upgrade":true`) {
		t.Fatalf("full settings save must preserve cli_auto_upgrade:true, got %d %s", wFull.Code, wFull.Body.String())
	}

	// 4. Explicit disable persists false.
	wOff := cliUpdateReq(handler, http.MethodPost, "/api/super/settings", map[string]any{
		"settings": map[string]any{"cli_auto_upgrade": false},
	}, "owner")
	if wOff.Code != http.StatusOK || !strings.Contains(wOff.Body.String(), `"cli_auto_upgrade":false`) {
		t.Fatalf("disable cli_auto_upgrade failed: %d %s", wOff.Code, wOff.Body.String())
	}
	reloadedOff, err := loadState(sp.db, s.home)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedOff.Settings.CLIAutoUpgrade {
		t.Fatalf("expected persisted cli_auto_upgrade=false after disabling")
	}
}

func TestCLIUpdateAutoUpgradeIdleAndBusyAndAgyCadence(t *testing.T) {
	s, sp, _ := cliUpdateAuthFixture(t)
	tmp := t.TempDir()
	codexBin := filepath.Join(tmp, "codex")
	agyBin := filepath.Join(tmp, "agy")
	if err := os.WriteFile(codexBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyBin, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}

	var curNowNano atomic.Int64
	baseNow := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	curNowNano.Store(baseNow.UnixNano())
	setNow := func(ts time.Time) { curNowNano.Store(ts.UnixNano()) }

	var (
		node1ClaudeCalls atomic.Int32
		node1ClaudeFail  atomic.Bool
		node1AgyCalls    atomic.Int32
		node2ClaudeCalls atomic.Int32
		node2AgyCalls    atomic.Int32
		hubCodexCalls    atomic.Int32
		hubAgyCalls      atomic.Int32
	)
	nodeSrv := func(id string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Kind string `json:"kind"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch id + ":" + req.Kind {
			case "node1:claude":
				node1ClaudeCalls.Add(1)
				if node1ClaudeFail.Load() {
					w.WriteHeader(http.StatusBadGateway)
					_ = json.NewEncoder(w).Encode(cliLocalUpgradeResult{Kind: "claude", Error: "mock fail"})
					return
				}
				_ = json.NewEncoder(w).Encode(cliLocalUpgradeResult{
					OK: true, Kind: "claude", From: "2.1.350", To: "2.1.358", Changed: true,
					Item: CLILocalVersion{Kind: "claude", Installed: true, Version: "2.1.358", InstallType: "volta", CanAutoUpgrade: true},
				})
			case "node1:agy":
				node1AgyCalls.Add(1)
				_ = json.NewEncoder(w).Encode(cliLocalUpgradeResult{
					OK: true, Kind: "agy", From: "1.6.7", To: "1.6.7", Changed: false,
					Item: CLILocalVersion{Kind: "agy", Installed: true, Version: "1.6.7", InstallType: "agy_self", CanAutoUpgrade: true},
				})
			case "node2:claude":
				node2ClaudeCalls.Add(1)
				_ = json.NewEncoder(w).Encode(cliLocalUpgradeResult{
					OK: true, Kind: "claude", From: "2.1.350", To: "2.1.358", Changed: true,
					Item: CLILocalVersion{Kind: "claude", Installed: true, Version: "2.1.358", InstallType: "volta", CanAutoUpgrade: true},
				})
			case "node2:agy":
				node2AgyCalls.Add(1)
				_ = json.NewEncoder(w).Encode(cliLocalUpgradeResult{
					OK: true, Kind: "agy", From: "1.6.7", To: "1.6.7", Changed: false,
					Item: CLILocalVersion{Kind: "agy", Installed: true, Version: "1.6.7", InstallType: "agy_self", CanAutoUpgrade: true},
				})
			default:
				http.NotFound(w, r)
			}
		}))
	}
	n1Srv := nodeSrv("node1")
	defer n1Srv.Close()
	n2Srv := nodeSrv("node2")
	defer n2Srv.Close()

	attachMockNode := func(id, name, rawURL string) {
		s.fleet.attach(&Machine{ID: id, Name: name, OS: "windows/amd64", Online: true})
		s.fleet.mu.Lock()
		s.fleet.remote[id].client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				cp := req.Clone(req.Context())
				cp.URL.Scheme = "http"
				cp.URL.Host = strings.TrimPrefix(rawURL, "http://")
				return http.DefaultTransport.RoundTrip(cp)
			}),
		}
		s.fleet.mu.Unlock()
	}
	attachMockNode("node1", "Node1", n1Srv.URL)
	attachMockNode("node2", "Node2", n2Srv.URL)

	var hubCodexVer atomic.Value
	hubCodexVer.Store("codex-cli 0.177.3")
	mgr := s.cliUpdateMgr()
	mgr.goos = "linux"
	mgr.goarch = "amd64"
	mgr.nowFn = func() time.Time { return time.Unix(0, curNowNano.Load()) }
	mgr.writableDirFn = func(string) bool { return true }
	mgr.lookupBinFn = func(name, _ string) string {
		switch name {
		case "codex":
			return codexBin
		case "agy":
			return agyBin
		default:
			return ""
		}
	}
	mgr.probeCmdFn = func(_ context.Context, kind, _ string) (string, error) {
		if kind == "codex" {
			return hubCodexVer.Load().(string), nil
		}
		return "1.6.7", nil
	}
	mgr.runUpgradeFn = func(_ context.Context, kind string, _ CLILocalVersion) (string, error) {
		if kind == "codex" {
			hubCodexCalls.Add(1)
			hubCodexVer.Store("codex-cli 0.180.0")
			return "codex upgraded", nil
		}
		hubAgyCalls.Add(1)
		return "agy checked", nil
	}

	exp := baseNow.Add(cliUpdateCacheTTL)
	mgr.mu.Lock()
	mgr.upstream["codex"] = cliUpstreamCacheEntry{latest: "0.180.0", checkedAt: baseNow, expiresAt: exp}
	mgr.upstream["claude"] = cliUpstreamCacheEntry{latest: "2.1.358", checkedAt: baseNow, expiresAt: exp}
	mgr.machines[""] = cliMachineCacheEntry{
		status: "ok", probedAt: baseNow, expiresAt: exp,
		items: map[string]CLILocalVersion{
			"codex": {Kind: "codex", Installed: true, Version: "0.177.3", InstallType: "standalone_binary", CanAutoUpgrade: true, TargetPath: codexBin, BinPath: codexBin, TargetTriple: "x86_64-unknown-linux-musl"},
			"agy":   {Kind: "agy", Installed: true, Version: "1.6.7", InstallType: "agy_self", CanAutoUpgrade: true, BinPath: agyBin},
		},
	}
	mgr.machines["node1"] = cliMachineCacheEntry{
		status: "ok", probedAt: baseNow, expiresAt: exp,
		items: map[string]CLILocalVersion{
			"claude": {Kind: "claude", Installed: true, Version: "2.1.350", InstallType: "volta", CanAutoUpgrade: true},
			"agy":    {Kind: "agy", Installed: true, Version: "1.6.7", InstallType: "agy_self", CanAutoUpgrade: true},
		},
	}
	mgr.machines["node2"] = cliMachineCacheEntry{
		status: "ok", probedAt: baseNow, expiresAt: exp,
		items: map[string]CLILocalVersion{
			"claude": {Kind: "claude", Installed: true, Version: "2.1.350", InstallType: "volta", CanAutoUpgrade: true},
			"agy":    {Kind: "agy", Installed: true, Version: "1.6.7", InstallType: "agy_self", CanAutoUpgrade: true},
		},
	}
	mgr.mu.Unlock()

	s.cacheMachineModels("hub\x00codex", &ModelInfo{Kind: "codex", Models: []ModelOpt{{ID: "old"}}})

	// 1. Disabled -> zero upgrades.
	repOff := mgr.runAutoUpgradePass(context.Background(), false)
	if len(repOff.Upgraded) != 0 || len(repOff.Checked) != 0 || hubCodexCalls.Load() != 0 {
		t.Fatalf("expected no actions while cli_auto_upgrade=false, got %+v", repOff)
	}

	// 2. Enable + busy guards: node1/claude has active worker, node2/claude has apply lock held,
	//    node2/agy is active router with live turn.
	sp.mu.Lock()
	sp.st.Settings.CLIAutoUpgrade = true
	sp.st.Settings.RouterMachine = "node2"
	sp.st.Settings.RouterKind = "agy"
	sp.routerAskedAt = baseNow
	sp.st.Workers["w-busy"] = &Worker{Name: "w-busy", Machine: "node1", Kind: "claude", Status: "working"}
	sp.mu.Unlock()

	if !mgr.tryAcquireApply("node2", "claude") {
		t.Fatal("failed to hold apply lock")
	}
	rep1 := mgr.runAutoUpgradePass(context.Background(), false)
	mgr.releaseApply("node2", "claude")

	if hubCodexCalls.Load() != 1 || hubAgyCalls.Load() != 1 || node1AgyCalls.Load() != 1 {
		t.Fatalf("expected idle hub codex/agy and node1 agy executed once, got hubCodex=%d hubAgy=%d node1Agy=%d",
			hubCodexCalls.Load(), hubAgyCalls.Load(), node1AgyCalls.Load())
	}
	if node1ClaudeCalls.Load() != 0 || node2ClaudeCalls.Load() != 0 || node2AgyCalls.Load() != 0 {
		t.Fatalf("busy/locked items must be skipped, got n1Claude=%d n2Claude=%d n2Agy=%d",
			node1ClaudeCalls.Load(), node2ClaudeCalls.Load(), node2AgyCalls.Load())
	}
	if len(rep1.Upgraded) != 1 || len(rep1.Checked) != 2 || len(rep1.SkippedBusy) != 3 {
		t.Fatalf("unexpected pass1 report: upgraded=%d checked=%d skipped_busy=%d", len(rep1.Upgraded), len(rep1.Checked), len(rep1.SkippedBusy))
	}
	s.modelCacheMu.Lock()
	_, hubCodexCached := s.modelCache["hub\x00codex"]
	s.modelCacheMu.Unlock()
	if hubCodexCached {
		t.Fatalf("expected hub codex model cache invalidated after auto-upgrade")
	}

	// 3. Queued trigger targeting router must ALSO block node2/agy without recording agyLastAutoAt.
	sp.mu.Lock()
	sp.routerAskedAt = time.Time{}
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{ID: "trig-r1", Status: "queued", Targets: []string{routerName}})
	sp.mu.Unlock()
	node1ClaudeFail.Store(true)
	sp.mu.Lock()
	sp.st.Workers["w-busy"].Status = "idle"
	sp.mu.Unlock()

	rep2 := mgr.runAutoUpgradePass(context.Background(), false)
	if node2AgyCalls.Load() != 0 {
		t.Fatalf("queued router trigger must block node2/agy, got calls=%d", node2AgyCalls.Load())
	}
	if hubAgyCalls.Load() != 1 || node1AgyCalls.Load() != 1 {
		t.Fatalf("agy must not re-run within 6h cadence, got hubAgy=%d node1Agy=%d", hubAgyCalls.Load(), node1AgyCalls.Load())
	}
	if node1ClaudeCalls.Load() != 1 || node2ClaudeCalls.Load() != 1 || len(rep2.Failed) != 1 {
		t.Fatalf("expected node1/claude fail+backoff and node2/claude upgrade, got n1=%d n2=%d failed=%d",
			node1ClaudeCalls.Load(), node2ClaudeCalls.Load(), len(rep2.Failed))
	}

	// 4. Advance +5m (within 15m backoff): node1/claude is in backoff (skipped), node2/agy (now idle) runs
	//    because it never recorded a run, while hub/agy and node1/agy still wait for 6h cadence.
	setNow(baseNow.Add(5 * time.Minute))
	sp.mu.Lock()
	sp.st.Triggers = nil
	sp.mu.Unlock()
	mgr.mu.Lock()
	exp2 := baseNow.Add(8 * time.Hour)
	for k, ue := range mgr.upstream {
		ue.expiresAt = exp2
		mgr.upstream[k] = ue
	}
	for k, me := range mgr.machines {
		me.expiresAt = exp2
		mgr.machines[k] = me
	}
	mgr.mu.Unlock()

	rep3 := mgr.runAutoUpgradePass(context.Background(), false)
	if rep3.SkippedBackoff != 1 || node1ClaudeCalls.Load() != 1 {
		t.Fatalf("expected node1/claude skipped by backoff at +5m, got skipped_backoff=%d calls=%d", rep3.SkippedBackoff, node1ClaudeCalls.Load())
	}
	if node2AgyCalls.Load() != 1 || hubAgyCalls.Load() != 1 || node1AgyCalls.Load() != 1 {
		t.Fatalf("expected only previously-skipped node2/agy to run at +5m, got n2Agy=%d hubAgy=%d n1Agy=%d",
			node2AgyCalls.Load(), hubAgyCalls.Load(), node1AgyCalls.Load())
	}

	// 5. Advance to +25m (past 15m backoff): node1/claude retries and fails -> 30m backoff.
	setNow(baseNow.Add(25 * time.Minute))
	rep4 := mgr.runAutoUpgradePass(context.Background(), false)
	if len(rep4.Failed) != 1 || node1ClaudeCalls.Load() != 2 {
		t.Fatalf("expected node1/claude retry+fail at +25m, got failed=%d calls=%d", len(rep4.Failed), node1ClaudeCalls.Load())
	}
	// +45m is still within the doubled 30m backoff (25m+30m = 55m).
	setNow(baseNow.Add(45 * time.Minute))
	rep5 := mgr.runAutoUpgradePass(context.Background(), false)
	if rep5.SkippedBackoff != 1 || node1ClaudeCalls.Load() != 2 {
		t.Fatalf("expected node1/claude skipped by doubled 30m backoff at +45m, got skipped_backoff=%d calls=%d", rep5.SkippedBackoff, node1ClaudeCalls.Load())
	}

	// 6. Advance to +6h: hub/agy & node1/agy become due again, node1/claude backoff expired and succeeds.
	node1ClaudeFail.Store(false)
	setNow(baseNow.Add(6 * time.Hour))
	mgr.mu.Lock()
	exp3 := baseNow.Add(12 * time.Hour)
	for k, ue := range mgr.upstream {
		ue.expiresAt = exp3
		mgr.upstream[k] = ue
	}
	for k, me := range mgr.machines {
		me.expiresAt = exp3
		mgr.machines[k] = me
	}
	mgr.mu.Unlock()
	_ = mgr.runAutoUpgradePass(context.Background(), false)
	if hubAgyCalls.Load() != 2 || node1AgyCalls.Load() != 2 || node1ClaudeCalls.Load() != 3 {
		t.Fatalf("expected +6h pass to re-run due agy checks and recovered claude, got hubAgy=%d n1Agy=%d n1Claude=%d",
			hubAgyCalls.Load(), node1AgyCalls.Load(), node1ClaudeCalls.Load())
	}

	// 7. Re-entrancy guard returns SkippedReentrant=true.
	mgr.autoPassMu.Lock()
	repRe := mgr.runAutoUpgradePass(context.Background(), false)
	mgr.autoPassMu.Unlock()
	if !repRe.SkippedReentrant {
		t.Fatalf("expected SkippedReentrant=true when autoPassMu held")
	}
}

package collie

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func makeMockReleaseServer(t *testing.T, tag string, files map[string][]byte, sumsName string, handler func(w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler != nil && handler(w, r) {
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/") && (strings.HasSuffix(r.URL.Path, "/releases/latest") || strings.Contains(r.URL.Path, "/releases/tags/")):
			var assets []releaseAsset
			for name, data := range files {
				assets = append(assets, releaseAsset{
					Name:        name,
					DownloadURL: srv.URL + "/download/" + tag + "/" + name,
					Size:        int64(len(data)),
				})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(releaseMetadata{
				TagName: tag,
				Name:    "Collie " + tag,
				Body:    "Release notes for " + tag,
				HTMLURL: srv.URL + "/releases/tag/" + tag,
				Assets:  assets,
			})
		case strings.HasPrefix(r.URL.Path, "/download/"):
			name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			data, ok := files[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		default:
			_ = sumsName
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func buildSums(files map[string][]byte) []byte {
	var b strings.Builder
	for name, data := range files {
		fmt.Fprintf(&b, "%s  %s\n", sha256Hex(data), name)
	}
	return []byte(b.String())
}

func TestOutdated(t *testing.T) {
	for _, c := range []struct {
		have, latest string
		want         bool
	}{
		{"v0.2.4", "v0.2.5", true},
		{"v0.2.10", "v0.2.9", false},
		{"v0.3.0", "v0.2.9", false},
		{"v1.0.0", "v1.0.0", false},
		{"dev", "v0.2.5", false},
		{"private-cc9ba64", "v0.2.5", false},
		{"", "v0.2.5", false},
		{"v0.2.4", "", false},
	} {
		if got := outdated(c.have, c.latest); got != c.want {
			t.Errorf("outdated(%q, %q) = %v", c.have, c.latest, got)
		}
	}
}

func TestUpdateDefaultRepoAndCustomOverride(t *testing.T) {
	t.Setenv("COLLIE_REPO", "")
	f := newRuntimeFixture(t)
	u := f.hub.updateMgr()

	if got := u.effectiveRepo(); got != "Tdcle/collie" {
		t.Fatalf("default effectiveRepo = %q, want Tdcle/collie", got)
	}

	t.Setenv("COLLIE_REPO", "EnvOwner/collie")
	if got := u.effectiveRepo(); got != "EnvOwner/collie" {
		t.Fatalf("env effectiveRepo = %q, want EnvOwner/collie", got)
	}

	// Settings.UpdateRepo overrides env var and strips https://github.com/ prefix.
	f.post(t, "settings", map[string]any{"settings": map[string]any{"update_repo": "https://github.com/ForkUser/collie.git"}}, 200)
	if got := u.effectiveRepo(); got != "ForkUser/collie" {
		t.Fatalf("settings effectiveRepo = %q, want ForkUser/collie", got)
	}

	// Invalid repo slug rejected with 400.
	f.post(t, "settings", map[string]any{"settings": map[string]any{"update_repo": "../bad/repo/extra"}}, 400)
	f.post(t, "settings", map[string]any{"settings": map[string]any{"update_policy": "yolo"}}, 400)

	// Clearing reverts to env override.
	f.post(t, "settings", map[string]any{"settings": map[string]any{"update_repo": ""}}, 200)
	if got := u.effectiveRepo(); got != "EnvOwner/collie" {
		t.Fatalf("cleared effectiveRepo = %q, want EnvOwner/collie", got)
	}
}

func TestUpdateETagCachingAndRateLimitBackoff(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	u := f.hub.updateMgr()

	var (
		mode     atomic.Int32 // 0=200+etag, 1=304, 2=429
		reqCount atomic.Int32
		sawINM   atomic.Value
	)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	u.nowFn = func() time.Time { return now }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		if inm := r.Header.Get("If-None-Match"); inm != "" {
			sawINM.Store(inm)
		}
		switch mode.Load() {
		case 0:
			w.Header().Set("ETag", `"rel-v030"`)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(releaseMetadata{TagName: "v0.3.0", Name: "Collie v0.3.0"})
		case 1:
			if r.Header.Get("If-None-Match") != `"rel-v030"` {
				t.Errorf("expected If-None-Match header, got %q", r.Header.Get("If-None-Match"))
			}
			w.WriteHeader(http.StatusNotModified)
		case 2:
			w.Header().Set("Retry-After", "1800")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	t.Cleanup(srv.Close)
	u.apiBase = srv.URL
	u.downloadBase = srv.URL
	u.allowInsecureURL = true

	// 1. Initial 200 populates release + ETag.
	rel, err := u.fetchLatestRelease(context.Background(), false)
	if err != nil || rel == nil || rel.TagName != "v0.3.0" {
		t.Fatalf("first check = (%+v, %v)", rel, err)
	}

	// 2. Subsequent check sends If-None-Match and handles 304 transparently.
	mode.Store(1)
	now = now.Add(time.Hour)
	rel, err = u.fetchLatestRelease(context.Background(), false)
	if err != nil || rel == nil || rel.TagName != "v0.3.0" {
		t.Fatalf("304 check = (%+v, %v)", rel, err)
	}
	if got, _ := sawINM.Load().(string); got != `"rel-v030"` {
		t.Fatalf("If-None-Match = %q, want %q", got, `"rel-v030"`)
	}
	st := u.statusSnapshot()
	if !st.CheckedAt.Equal(now) || st.LastError != "" {
		t.Fatalf("unexpected status after 304: %+v", st)
	}

	// 3. 429 triggers backoff so auto check skips HTTP call, while manual bypasses backoff.
	mode.Store(2)
	now = now.Add(time.Hour)
	if _, err := u.fetchLatestRelease(context.Background(), false); err == nil {
		t.Fatal("expected error on 429")
	}
	before := reqCount.Load()
	now = now.Add(5 * time.Minute)
	if _, err := u.fetchLatestRelease(context.Background(), false); err != nil {
		t.Fatalf("backed-off auto check should return cached release without error: %v", err)
	}
	if reqCount.Load() != before {
		t.Fatalf("auto check violated backoff: requests went %d -> %d", before, reqCount.Load())
	}
	mode.Store(0)
	if rel, err := u.fetchLatestRelease(context.Background(), true); err != nil || rel == nil || rel.TagName != "v0.3.0" {
		t.Fatalf("manual check should bypass backoff: (%+v, %v)", rel, err)
	}
	if reqCount.Load() != before+1 {
		t.Fatalf("manual check did not hit server: requests %d vs %d", reqCount.Load(), before+1)
	}
}

func TestUpdateSHA256VerificationAndTamperReject(t *testing.T) {
	t.Parallel()
	asset := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
	goodBin := []byte("#!/bin/sh\necho collie v0.3.0\n")
	exe := filepath.Join(t.TempDir(), "collie")

	// 1. Valid SHA256SUMS.txt passes and stages cleanly.
	goodFiles := map[string][]byte{asset: goodBin}
	goodFiles["SHA256SUMS.txt"] = buildSums(goodFiles)
	srv := makeMockReleaseServer(t, "v0.3.0", goodFiles, "SHA256SUMS.txt", nil)

	f := newRuntimeFixture(t)
	u := f.hub.updateMgr()
	u.apiBase, u.downloadBase, u.allowInsecureURL = srv.URL, srv.URL, true
	u.versionFn = func() string { return "v0.2.9" }
	u.exePathFn = func() (string, error) { return exe, nil }
	u.verifyBinFn = func(context.Context, string, string) error { return nil }

	rel, err := u.fetchLatestRelease(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	sums, err := u.fetchChecksums(context.Background(), rel)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := u.stageBinary(context.Background(), rel.TagName, u.downloadURLForAsset(rel, asset), "", sums[asset], exe)
	if err != nil {
		t.Fatalf("valid stageBinary failed: %v", err)
	}
	gotBytes, err := os.ReadFile(staged)
	if err != nil || !bytes.Equal(gotBytes, goodBin) {
		t.Fatalf("staged binary mismatch: %v", err)
	}

	// 2. Tampered binary is rejected and replace/restart are never called.
	tamperedFiles := map[string][]byte{
		asset:            []byte("evil-tampered-bytes"),
		"SHA256SUMS.txt": []byte(sha256Hex(goodBin) + "  " + asset + "\n"),
	}
	badSrv := makeMockReleaseServer(t, "v0.3.1", tamperedFiles, "SHA256SUMS.txt", nil)
	f2 := newRuntimeFixture(t)
	f2.sp.mu.Lock()
	f2.sp.st.Settings.UpdatePolicy = UpdatePolicyAutoIdle
	f2.sp.mu.Unlock()
	u2 := f2.hub.updateMgr()
	u2.apiBase, u2.downloadBase, u2.allowInsecureURL = badSrv.URL, badSrv.URL, true
	u2.versionFn = func() string { return "v0.2.9" }
	exe2 := filepath.Join(t.TempDir(), "collie")
	u2.exePathFn = func() (string, error) { return exe2, nil }
	u2.verifyBinFn = func(context.Context, string, string) error { return nil }
	var replaced, restarted atomic.Bool
	u2.replaceBinFn = func(string, string) error { replaced.Store(true); return nil }
	u2.restartFn = func(string) { restarted.Store(true) }

	if err := u2.runPeriodicCheck(context.Background()); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 rejection error, got %v", err)
	}
	if replaced.Load() || restarted.Load() {
		t.Fatal("tampered binary must never call replace or restart")
	}
	if _, err := os.Stat(stagePathFor(exe2, "v0.3.1")); !os.IsNotExist(err) {
		t.Fatal("tampered staged file should not remain on disk")
	}

	// 3. Missing SHA256SUMS.txt is rejected.
	noSumSrv := makeMockReleaseServer(t, "v0.3.2", map[string][]byte{asset: goodBin}, "SHA256SUMS.txt", nil)
	u3 := newRuntimeFixture(t).hub.updateMgr()
	u3.apiBase, u3.downloadBase, u3.allowInsecureURL = noSumSrv.URL, noSumSrv.URL, true
	rel3, err := u3.fetchLatestRelease(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u3.fetchChecksums(context.Background(), rel3); err == nil {
		t.Fatal("expected error when SHA256SUMS.txt is missing")
	}
}

func TestUpdatePrivateDevProtectionAndManualOverride(t *testing.T) {
	t.Parallel()
	asset := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
	bin := []byte("valid-release-binary")
	files := map[string][]byte{asset: bin}
	files["SHA256SUMS.txt"] = buildSums(files)
	srv := makeMockReleaseServer(t, "v0.3.0", files, "SHA256SUMS.txt", nil)

	f := newRuntimeFixture(t)
	f.sp.mu.Lock()
	f.sp.st.Settings.UpdatePolicy = UpdatePolicyAutoIdle
	f.sp.mu.Unlock()
	u := f.hub.updateMgr()
	u.apiBase, u.downloadBase, u.allowInsecureURL = srv.URL, srv.URL, true
	u.exePathFn = func() (string, error) { return filepath.Join(t.TempDir(), "collie"), nil }
	u.verifyBinFn = func(context.Context, string, string) error { return nil }
	u.restartDelay = 0
	var replaced, restarted atomic.Int32
	u.replaceBinFn = func(string, string) error { replaced.Add(1); return nil }
	u.restartFn = func(string) { restarted.Add(1) }

	// private-* and dev are never overwritten automatically.
	for _, ver := range []string{"private-cc9ba64", "dev", "v0.4.0"} {
		u.versionFn = func() string { return ver }
		if err := u.runPeriodicCheck(context.Background()); err != nil {
			t.Fatalf("auto check for %s returned error: %v", ver, err)
		}
		if replaced.Load() != 0 || restarted.Load() != 0 {
			t.Fatalf("auto_idle must NOT overwrite %s", ver)
		}
	}

	// Manual apply without allow_private is rejected for private-cc9ba64.
	u.versionFn = func() string { return "private-cc9ba64" }
	rec := httptest.NewRecorder()
	f.hub.handleUpdateApply(rec, httptest.NewRequest("POST", "/api/update/apply", strings.NewReader(`{"allow_private":false}`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "needs_confirm_private") {
		t.Fatalf("manual apply without allow_private = %d %s", rec.Code, rec.Body.String())
	}
	if replaced.Load() != 0 || restarted.Load() != 0 {
		t.Fatal("manual apply without allow_private must not replace or restart")
	}

	// Manual apply with allow_private=true succeeds cleanly.
	rec = httptest.NewRecorder()
	f.hub.handleUpdateApply(rec, httptest.NewRequest("POST", "/api/update/apply", strings.NewReader(`{"allow_private":true,"sync_nodes":false}`)))
	if rec.Code != http.StatusOK || replaced.Load() != 1 || restarted.Load() != 1 {
		t.Fatalf("manual apply with allow_private=true = %d %s (replaced=%d restarted=%d)", rec.Code, rec.Body.String(), replaced.Load(), restarted.Load())
	}
}

func TestUpdatePoliciesAndSettingsPersistence(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)

	// Legacy settings JSON without update_policy defaults to notify.
	legacyJSON := `{"router_kind":"codex","worker_kind":"codex","worker_cwd":"~","notify_level":"normal"}`
	if _, err := f.sp.db.Exec(`INSERT OR REPLACE INTO kv(k, v) VALUES ('settings', ?)`, legacyJSON); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Settings.UpdatePolicy != UpdatePolicyNotify {
		t.Fatalf("legacy update_policy = %q, want %q", loaded.Settings.UpdatePolicy, UpdatePolicyNotify)
	}

	// Persist auto_idle and custom repo across reload.
	f.post(t, "settings", map[string]any{"settings": map[string]any{"update_policy": "auto_idle", "update_repo": "MyOrg/collie"}}, 200)
	reloaded, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Settings.UpdatePolicy != UpdatePolicyAutoIdle || reloaded.Settings.UpdateRepo != "MyOrg/collie" {
		t.Fatalf("reloaded update settings = (%q, %q)", reloaded.Settings.UpdatePolicy, reloaded.Settings.UpdateRepo)
	}

	var hits atomic.Int32
	srv := makeMockReleaseServer(t, "v0.3.0", map[string][]byte{}, "SHA256SUMS.txt", func(http.ResponseWriter, *http.Request) bool {
		hits.Add(1)
		return false
	})
	u := f.hub.updateMgr()
	u.apiBase, u.downloadBase, u.allowInsecureURL = srv.URL, srv.URL, true
	u.versionFn = func() string { return "v0.2.9" }
	var replaced, restarted atomic.Bool
	u.replaceBinFn = func(string, string) error { replaced.Store(true); return nil }
	u.restartFn = func(string) { restarted.Store(true) }

	// Policy "off": zero HTTP requests.
	f.post(t, "settings", map[string]any{"settings": map[string]any{"update_policy": "off"}}, 200)
	if err := u.runPeriodicCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatalf("policy off made %d HTTP requests, want 0", hits.Load())
	}

	// Policy "notify": detects release, never replaces or restarts.
	f.post(t, "settings", map[string]any{"settings": map[string]any{"update_policy": "notify"}}, 200)
	if err := u.runPeriodicCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := u.statusSnapshot()
	if !st.HasUpdate || st.Latest != "v0.3.0" || replaced.Load() || restarted.Load() {
		t.Fatalf("policy notify state = %+v (replaced=%v restarted=%v)", st, replaced.Load(), restarted.Load())
	}
}

func TestAutoIdleActiveTaskBlockingAndRestartHook(t *testing.T) {
	t.Parallel()
	asset := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
	bin := []byte("fresh-v0.3.0-binary")
	files := map[string][]byte{asset: bin}
	files["SHA256SUMS.txt"] = buildSums(files)
	srv := makeMockReleaseServer(t, "v0.3.0", files, "SHA256SUMS.txt", nil)

	f := newRuntimeFixture(t)
	if h, ok := f.hub.engines.Lookup(routerName); ok {
		f.hub.engines.setHandleState(h, "idle")
	}
	f.sp.mu.Lock()
	f.sp.st.Settings.UpdatePolicy = UpdatePolicyAutoIdle
	f.sp.st.Workers["active-worker"] = &Worker{Name: "active-worker", Kind: "codex", Status: "working"}
	f.sp.mu.Unlock()

	exe := filepath.Join(t.TempDir(), "collie")
	u := f.hub.updateMgr()
	u.apiBase, u.downloadBase, u.allowInsecureURL = srv.URL, srv.URL, true
	u.versionFn = func() string { return "v0.2.9" }
	u.exePathFn = func() (string, error) { return exe, nil }
	u.verifyBinFn = func(context.Context, string, string) error { return nil }
	u.restartDelay = 0
	var replaced, restarted atomic.Int32
	u.replaceBinFn = func(string, string) error { replaced.Add(1); return nil }
	u.restartFn = func(string) { restarted.Add(1) }

	// 1. Working worker blocks restart while binary is staged safely.
	if err := u.runPeriodicCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := u.statusSnapshot()
	if !st.PendingIdleRestart || st.StagedTag != "v0.3.0" || !strings.Contains(st.IdleBlockReason, "active-worker") {
		t.Fatalf("expected pending idle restart blocked by worker, got %+v", st)
	}
	if replaced.Load() != 0 || restarted.Load() != 0 || len(f.sp.pendingRestartTimerIDs()) != 0 {
		t.Fatal("active worker must block replace, restart, and on-restart hook")
	}

	// 2. Active router turn also blocks restart even after worker finishes.
	f.sp.mu.Lock()
	f.sp.st.Workers["active-worker"].Status = "done"
	f.sp.st.Workers["active-worker"].Ended = true
	f.sp.routerAskedAt = time.Now()
	f.sp.mu.Unlock()

	if err := u.runPeriodicCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if replaced.Load() != 0 || restarted.Load() != 0 {
		t.Fatal("active router turn must block auto_idle restart")
	}

	// 3. Once completely idle, registers on-restart timer, replaces binary, and triggers restart.
	f.sp.mu.Lock()
	f.sp.routerAskedAt = time.Time{}
	f.sp.mu.Unlock()

	if err := u.runPeriodicCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if replaced.Load() != 1 || restarted.Load() != 1 {
		st := u.statusSnapshot()
		t.Fatalf("expected replace & restart once idle, got replaced=%d restarted=%d (pending=%v reason=%q err=%q)", replaced.Load(), restarted.Load(), st.PendingIdleRestart, st.IdleBlockReason, st.LastError)
	}
	ids := f.sp.pendingRestartTimerIDs()
	if len(ids) != 1 {
		t.Fatalf("expected 1 persisted on-restart timer, got %d", len(ids))
	}
	reloaded, err := loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	foundHook := false
	for _, tm := range reloaded.Timers {
		if tm.ID == ids[0] && tm.Spec == "on-restart" && tm.Owner == "auto-update" && strings.Contains(tm.Text, "v0.3.0") {
			foundHook = true
		}
	}
	if !foundHook {
		t.Fatalf("on-restart timer not persisted in SQLite: %+v", reloaded.Timers)
	}
}

func TestNodeLinkageIdleUpgradeAndBusyDefer(t *testing.T) {
	t.Parallel()
	nodeAsset := releaseAssetFor(runtime.GOOS, runtime.GOARCH)
	nodeBin := []byte("node-v0.3.0-binary")
	files := map[string][]byte{nodeAsset: nodeBin}
	files["SHA256SUMS.txt"] = buildSums(files)
	srv := makeMockReleaseServer(t, "v0.3.0", files, "SHA256SUMS.txt", nil)

	f := newRuntimeFixture(t)
	f.machine.OS = runtime.GOOS + "/" + runtime.GOARCH
	f.machine.Version = "v0.2.5"
	f.hub.fleet.attach(f.machine)

	nodeExe := filepath.Join(t.TempDir(), "collie")
	nu := f.node.updateMgr()
	nu.allowInsecureURL = true
	nu.versionFn = func() string { return "v0.2.5" }
	nu.exePathFn = func() (string, error) { return nodeExe, nil }
	nu.verifyBinFn = func(context.Context, string, string) error { return nil }
	nu.restartDelay = 0
	var nodeReplaced, nodeRestarted atomic.Int32
	nu.replaceBinFn = func(string, string) error { nodeReplaced.Add(1); return nil }
	nu.restartFn = func(string) { nodeRestarted.Add(1) }

	// Direct node push without SHA-256 must be rejected with 400.
	badReq := httptest.NewRequest("POST", "/api/update", strings.NewReader(`{"version":"v0.3.0","download_url":"`+srv.URL+`/download/v0.3.0/`+nodeAsset+`"}`))
	badRec := httptest.NewRecorder()
	f.node.NodeRoutes().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("node update without SHA-256 = %d %s, want 400", badRec.Code, badRec.Body.String())
	}

	hu := f.hub.updateMgr()
	hu.apiBase, hu.downloadBase, hu.allowInsecureURL = srv.URL, srv.URL, true
	rel, err := hu.fetchLatestRelease(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	sums, err := hu.fetchChecksums(context.Background(), rel)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Busy worker on Hub for that node defers upgrade.
	f.sp.mu.Lock()
	f.sp.st.Workers["win-task"] = &Worker{Name: "win-task", Machine: "win", Status: "working"}
	f.sp.mu.Unlock()

	results := hu.syncNodesToRelease(context.Background(), rel, sums, true, false)
	if len(results) != 1 || results[0].Status != "deferred_busy" || nodeRestarted.Load() != 0 {
		t.Fatalf("busy hub worker should defer node update: %+v (restarted=%d)", results, nodeRestarted.Load())
	}

	// 2. Active engine handle on Node itself causes 409 deferred_busy.
	f.sp.mu.Lock()
	f.sp.st.Workers["win-task"].Status = "done"
	f.sp.st.Workers["win-task"].Ended = true
	f.sp.mu.Unlock()

	f.node.engines.mu.Lock()
	f.node.engines.active["live-local"] = &EngineHandle{sessionState: "running"}
	f.node.engines.mu.Unlock()
	results = hu.syncNodesToRelease(context.Background(), rel, sums, true, false)
	if len(results) != 1 || results[0].Status != "deferred_busy" || nodeRestarted.Load() != 0 {
		t.Fatalf("busy node engine should defer node update: %+v (restarted=%d)", results, nodeRestarted.Load())
	}
	f.node.engines.mu.Lock()
	delete(f.node.engines.active, "live-local")
	f.node.engines.mu.Unlock()

	// 3. Node running private-cc9ba64 is skipped in automatic linkage, but upgrades when explicitly confirmed while idle.
	f.machine.Version = "private-cc9ba64"
	nu.versionFn = func() string { return "private-cc9ba64" }
	f.hub.fleet.attach(f.machine)
	results = hu.syncNodesToRelease(context.Background(), rel, sums, true, false)
	if len(results) != 1 || results[0].Status != "skipped_private" || nodeRestarted.Load() != 0 {
		t.Fatalf("private node must be skipped: %+v (restarted=%d)", results, nodeRestarted.Load())
	}
	results = hu.syncNodesToRelease(context.Background(), rel, sums, true, true)
	if len(results) != 1 || results[0].Status != "updated" || nodeReplaced.Load() != 1 || nodeRestarted.Load() != 1 {
		t.Fatalf("explicit private node upgrade while idle failed: %+v (replaced=%d restarted=%d)", results, nodeReplaced.Load(), nodeRestarted.Load())
	}
	nodeReplaced.Store(0)
	nodeRestarted.Store(0)

	// 4. Outdated idle Node receives verified upgrade over tunnel and replaces/restarts.
	f.machine.Version = "v0.2.5"
	nu.versionFn = func() string { return "v0.2.5" }
	f.hub.fleet.attach(f.machine)
	results = hu.syncNodesToRelease(context.Background(), rel, sums, true, false)
	if len(results) != 1 || results[0].Status != "updated" || nodeReplaced.Load() != 1 || nodeRestarted.Load() != 1 {
		t.Fatalf("idle node upgrade failed: %+v (replaced=%d restarted=%d)", results, nodeReplaced.Load(), nodeRestarted.Load())
	}
}

func TestAndroidReleaseOTAAutoSync(t *testing.T) {
	t.Parallel()
	apkBytes := []byte("PK\x03\x04valid-android-apk-v0.3.0")
	apkSHA := sha256Hex(apkBytes)
	var apkHits atomic.Int32
	files := map[string][]byte{
		androidAPK:       apkBytes,
		"SHA256SUMS.txt": []byte(apkSHA + "  " + androidAPK + "\n"),
	}
	srv := makeMockReleaseServer(t, "v0.3.0", files, "SHA256SUMS.txt", func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/"+androidAPK) {
			apkHits.Add(1)
		}
		return false
	})

	s, h := androidFixture(t)
	u := s.updateMgr()
	u.apiBase, u.downloadBase, u.allowInsecureURL = srv.URL, srv.URL, true

	// 1. First periodic check downloads, verifies SHA-256, and publishes to client-updates/android/.
	if err := u.runPeriodicCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if apkHits.Load() != 1 {
		t.Fatalf("expected 1 APK download, got %d", apkHits.Load())
	}
	w := androidRequest(h, httptest.NewRequest("GET", androidAPI+"latest", nil), "phone")
	var meta androidRelease
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &meta) != nil || !meta.Available || meta.SHA256 != apkSHA || meta.VersionName != "0.3.0" {
		t.Fatalf("latest after OTA sync = %d %s", w.Code, w.Body.String())
	}
	dl := androidRequest(h, httptest.NewRequest("GET", androidURL, nil), "phone")
	if dl.Code != 200 || !bytes.Equal(dl.Body.Bytes(), apkBytes) {
		t.Fatalf("apk download mismatch: %d", dl.Code)
	}

	// 2. Repeated check with identical SHA-256 is idempotent (no redundant APK download).
	if err := u.runPeriodicCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if apkHits.Load() != 1 {
		t.Fatalf("expected idempotent skip on same SHA-256, got %d downloads", apkHits.Load())
	}

	// 3. Tampered APK on newer release must be rejected without corrupting existing latest.json.
	tampered := map[string][]byte{
		androidAPK:       []byte("PK\x03\x04corrupted"),
		"SHA256SUMS.txt": []byte(sha256Hex([]byte("PK\x03\x04expected-different")) + "  " + androidAPK + "\n"),
	}
	badSrv := makeMockReleaseServer(t, "v0.3.1", tampered, "SHA256SUMS.txt", nil)
	u.apiBase, u.downloadBase = badSrv.URL, badSrv.URL
	u.NotifyConfigChanged()
	_ = u.runPeriodicCheck(context.Background())

	w2 := androidRequest(h, httptest.NewRequest("GET", androidAPI+"latest", nil), "phone")
	var meta2 androidRelease
	if w2.Code != 200 || json.Unmarshal(w2.Body.Bytes(), &meta2) != nil || meta2.SHA256 != apkSHA {
		t.Fatalf("existing latest.json was corrupted after tampered APK: %d %s", w2.Code, w2.Body.String())
	}
	if st := u.statusSnapshot(); st.AndroidError == "" {
		t.Fatal("expected AndroidError to be recorded on tampered APK")
	}
}

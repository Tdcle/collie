package collie

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestLocalUIHandler(t *testing.T, hubURL string, listenPort int, cfg localUIConfig) http.Handler {
	t.Helper()
	target, err := url.Parse(hubURL)
	if err != nil {
		t.Fatalf("parse hub url: %v", err)
	}
	proxy := &httputil.ReverseProxy{
		Transport: hubDirectTransport(),
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Header.Del("X-Forwarded-For")
		},
	}
	return newLocalUIHandler(proxy, hubURL, listenPort, cfg)
}

func newTestAuthHub(t *testing.T, validToken string, sessionHits *atomic.Int32, apiFooHits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			if sessionHits != nil {
				sessionHits.Add(1)
			}
			auth := r.Header.Get("Authorization")
			c, _ := r.Cookie(cookieName)
			if auth == "Bearer "+validToken || (c != nil && c.Value == validToken) {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true})
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		case "/api/foo":
			if apiFooHits != nil {
				apiFooHits.Add(1)
			}
			writeJSON(w, http.StatusOK, map[string]any{"proxied": true})
		default:
			http.NotFound(w, r)
		}
	}))
}

func withMockLocalOpener(t *testing.T, fn func(path, action string) error) {
	t.Helper()
	prev := localFileOpener
	localFileOpener = fn
	t.Cleanup(func() { localFileOpener = prev })
}

func TestLocalOpenInfoAndProxy(t *testing.T) {
	var sessionHits, fooHits atomic.Int32
	hub := newTestAuthHub(t, "tok-123", &sessionHits, &fooHits)
	defer hub.Close()

	cfg := localUIConfig{MachineID: "m-test", MachineName: "dev-box", Home: t.TempDir()}
	h := newTestLocalUIHandler(t, hub.URL, 17788, cfg)

	// Method 405
	r := httptest.NewRequest(http.MethodPost, "/_local/info", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /_local/info status=%d want 405", w.Code)
	}

	// Non-loopback 403
	r = httptest.NewRequest(http.MethodGet, "/_local/info", nil)
	r.RemoteAddr = "192.168.1.50:50000"
	r.Header.Set("Authorization", "Bearer tok-123")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-loopback status=%d want 403", w.Code)
	}

	// No credentials -> 401 without calling hub
	r = httptest.NewRequest(http.MethodGet, "/_local/info", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || sessionHits.Load() != 0 {
		t.Fatalf("no cred status=%d hits=%d want 401/0", w.Code, sessionHits.Load())
	}

	// Wrong credentials -> 401
	r = httptest.NewRequest(http.MethodGet, "/_local/info", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("Authorization", "Bearer wrong")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || sessionHits.Load() != 1 {
		t.Fatalf("wrong cred status=%d hits=%d want 401/1", w.Code, sessionHits.Load())
	}

	// Valid credentials (Cookie) -> 200 and hits hub once
	r = httptest.NewRequest(http.MethodGet, "/_local/info", nil)
	r.RemoteAddr = "[::1]:50000"
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "tok-123"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("valid /_local/info status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing Cache-Control: no-store, got %q", w.Header().Get("Cache-Control"))
	}
	var info map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("unmarshal info: %v", err)
	}
	if info["machine_id"] != "m-test" || info["machine_name"] != "dev-box" || info["os"] != runtime.GOOS || info["can_open"] != true || info["can_reveal"] != true {
		t.Fatalf("unexpected info payload: %#v", info)
	}
	if info["can_pick_dir"] != (runtime.GOOS == "windows") {
		t.Fatalf("unexpected can_pick_dir on %s: %#v", runtime.GOOS, info)
	}
	if sessionHits.Load() != 2 {
		t.Fatalf("sessionHits=%d want 2", sessionHits.Load())
	}

	// Second call with same cookie hits cache (sessionHits stays 2)
	r = httptest.NewRequest(http.MethodGet, "/_local/info", nil)
	r.RemoteAddr = "127.0.0.1:50001"
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "tok-123"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || sessionHits.Load() != 2 {
		t.Fatalf("cached /_local/info status=%d hits=%d want 200/2", w.Code, sessionHits.Load())
	}

	// Regular API path proxies through to Hub
	r = httptest.NewRequest(http.MethodGet, "/api/foo", nil)
	r.RemoteAddr = "127.0.0.1:50001"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || fooHits.Load() != 1 || !strings.Contains(w.Body.String(), `"proxied":true`) {
		t.Fatalf("proxy /api/foo status=%d hits=%d body=%s", w.Code, fooHits.Load(), w.Body.String())
	}
}

func TestLocalOpenHubUnreachableAndRedirectRejected(t *testing.T) {
	// Closed port -> 502
	deadHub := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := deadHub.URL
	deadHub.Close()

	h := newTestLocalUIHandler(t, deadURL, 17788, localUIConfig{MachineID: "m1"})
	r := httptest.NewRequest(http.MethodGet, "/_local/info", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("unreachable hub status=%d want 502 body=%s", w.Code, w.Body.String())
	}

	// 302 redirect to a 200 login page must NOT pass auth
	redirHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer redirHub.Close()

	h2 := newTestLocalUIHandler(t, redirHub.URL, 17788, localUIConfig{MachineID: "m1"})
	r2 := httptest.NewRequest(http.MethodGet, "/_local/info", nil)
	r2.RemoteAddr = "127.0.0.1:1234"
	r2.Header.Set("Authorization", "Bearer tok")
	w2 := httptest.NewRecorder()
	h2.ServeHTTP(w2, r2)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("redirect hub status=%d want 401", w2.Code)
	}
}

func TestLocalOpenAuthCacheEviction(t *testing.T) {
	c := newLocalAuthCache()
	now := time.Now()
	c.now = func() time.Time { return now }

	for i := 0; i < localAuthCacheMax; i++ {
		k := sha256.Sum256([]byte(fmt.Sprintf("k-%d", i)))
		c.set(k)
		now = now.Add(time.Second)
	}
	firstKey := sha256.Sum256([]byte("k-0"))
	if !c.get(firstKey) {
		t.Fatal("expected oldest key to still be cached before overflow")
	}
	overflowKey := sha256.Sum256([]byte("k-overflow"))
	c.set(overflowKey)
	if len(c.entries) != localAuthCacheMax {
		t.Fatalf("cache size=%d want %d", len(c.entries), localAuthCacheMax)
	}
	if c.get(firstKey) {
		t.Fatal("expected oldest key to be evicted on overflow")
	}
	if !c.get(overflowKey) {
		t.Fatal("expected new key to be cached")
	}

	now = now.Add(localAuthCacheTTL + time.Second)
	if c.get(overflowKey) {
		t.Fatal("expected entry to expire after TTL")
	}
}

func TestLocalOpenSecurityAndValidation(t *testing.T) {
	var sessionHits atomic.Int32
	hub := newTestAuthHub(t, "tok-open", &sessionHits, nil)
	defer hub.Close()

	home := t.TempDir()
	normalFile := filepath.Join(home, "notes.txt")
	if err := os.WriteFile(normalFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(home, "subdir")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	blockedFiles := make(map[string]string)
	for _, ext := range []string{".exe", ".ps1", ".bat", ".lnk", ".cmd", ".dll", ".MSI"} {
		fp := filepath.Join(home, "bad"+ext)
		if err := os.WriteFile(fp, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		blockedFiles[ext] = fp
	}

	var opened []string
	withMockLocalOpener(t, func(path, action string) error {
		opened = append(opened, action+":"+path)
		return nil
	})

	h := newTestLocalUIHandler(t, hub.URL, 17788, localUIConfig{MachineID: "m1", Home: home})

	doOpen := func(body string, headers map[string]string, remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/_local/open", strings.NewReader(body))
		if remote == "" {
			remote = "127.0.0.1:44444"
		}
		r.RemoteAddr = remote
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	validHeaders := func(origin string) map[string]string {
		hdr := map[string]string{
			"X-Collie-Local": "1",
			"Authorization":  "Bearer tok-open",
		}
		if origin != "" {
			hdr["Origin"] = origin
		}
		return hdr
	}
	marshalReq := func(path, action string) string {
		b, _ := json.Marshal(map[string]string{"path": path, "action": action})
		return string(b)
	}

	// Non-POST 405
	rGet := httptest.NewRequest(http.MethodGet, "/_local/open", nil)
	rGet.RemoteAddr = "127.0.0.1:1"
	wGet := httptest.NewRecorder()
	h.ServeHTTP(wGet, rGet)
	if wGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /_local/open status=%d want 405", wGet.Code)
	}

	// Non-loopback 403
	if w := doOpen(marshalReq(normalFile, "open"), validHeaders(""), "10.0.0.2:1234"); w.Code != http.StatusForbidden {
		t.Fatalf("non-loopback status=%d want 403", w.Code)
	}

	// Missing X-Collie-Local: 1 -> 403
	if w := doOpen(marshalReq(normalFile, "open"), map[string]string{"Authorization": "Bearer tok-open"}, ""); w.Code != http.StatusForbidden {
		t.Fatalf("missing X-Collie-Local status=%d want 403", w.Code)
	}

	// Bad Origin -> 403
	for _, badOrigin := range []string{"http://evil.example:17788", "http://127.0.0.1:9999", "https://127.0.0.1:17788", "null"} {
		if w := doOpen(marshalReq(normalFile, "open"), validHeaders(badOrigin), ""); w.Code != http.StatusForbidden {
			t.Fatalf("bad origin %q status=%d want 403", badOrigin, w.Code)
		}
	}

	// Unauthenticated -> 401
	if w := doOpen(marshalReq(normalFile, "open"), map[string]string{"X-Collie-Local": "1"}, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d want 401", w.Code)
	}

	// Invalid action -> 400
	if w := doOpen(marshalReq(normalFile, "delete"), validHeaders("http://127.0.0.1:17788"), ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad action status=%d want 400", w.Code)
	}

	// Body > 16 KiB -> 413
	huge := bytes.Repeat([]byte("a"), maxLocalOpenBody+1)
	if w := doOpen(fmt.Sprintf(`{"path":"%s","action":"open"}`, string(huge)), validHeaders(""), ""); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body status=%d want 413", w.Code)
	}

	// Invalid paths -> 400
	badPaths := []string{
		"",
		"   ",
		normalFile + "\x00.txt",
		"http://example.com/a",
		"  HTTPS://example.com/a",
		"file:///etc/passwd",
		`\\server\share\file.txt`,
		`//server/share/file.txt`,
		`\\?\UNC\server\share\file.txt`,
		`//?/unc/server/share/file.txt`,
		`relative/path.txt`,
	}
	for _, bp := range badPaths {
		if w := doOpen(marshalReq(bp, "open"), validHeaders(""), ""); w.Code != http.StatusBadRequest {
			t.Fatalf("bad path %q status=%d body=%s want 400", bp, w.Code, w.Body.String())
		}
	}

	// Missing path -> 404
	missing := filepath.Join(home, "does-not-exist.txt")
	if w := doOpen(marshalReq(missing, "open"), validHeaders(""), ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing path status=%d body=%s want 404", w.Code, w.Body.String())
	}

	// Valid Origins accepted + open & reveal + line suffixes + ~/ expansion
	validCases := []struct {
		origin string
		in     string
		action string
		want   string
	}{
		{"http://127.0.0.1:17788", normalFile, "open", "open:" + normalFile},
		{"http://localhost:17788", normalFile + ":42", "open", "open:" + normalFile},
		{"http://[::1]:17788", normalFile + ":42:10", "reveal", "reveal:" + normalFile},
		{"", normalFile + "#L10", "open", "open:" + normalFile},
		{"", normalFile + "#L10-L20", "reveal", "reveal:" + normalFile},
		{"", "~/notes.txt", "open", "open:" + normalFile},
		{"", subDir, "open", "open:" + subDir},
	}
	if runtime.GOOS == "windows" {
		validCases = append(validCases, struct {
			origin string
			in     string
			action string
			want   string
		}{"", `\\?\` + normalFile, "open", "open:" + normalFile})
	}
	for _, tc := range validCases {
		opened = nil
		w := doOpen(marshalReq(tc.in, tc.action), validHeaders(tc.origin), "")
		if w.Code != http.StatusOK {
			t.Fatalf("case %+v status=%d body=%s want 200", tc, w.Code, w.Body.String())
		}
		if len(opened) != 1 || opened[0] != tc.want {
			t.Fatalf("case %+v opened=%v want [%s]", tc, opened, tc.want)
		}
	}

	// Executable extensions blocked for open (403), allowed for reveal (200)
	for ext, fp := range blockedFiles {
		opened = nil
		w := doOpen(marshalReq(fp, "open"), validHeaders(""), "")
		if w.Code != http.StatusForbidden {
			t.Fatalf("open blocked ext %s status=%d body=%s want 403", ext, w.Code, w.Body.String())
		}
		if len(opened) != 0 {
			t.Fatalf("opener should not be called for blocked ext %s", ext)
		}
		w2 := doOpen(marshalReq(fp, "reveal"), validHeaders(""), "")
		if w2.Code != http.StatusOK || len(opened) != 1 || opened[0] != "reveal:"+fp {
			t.Fatalf("reveal blocked ext %s status=%d opened=%v want 200", ext, w2.Code, opened)
		}
	}

	// Auth cache should have served all authenticated requests with a single hub /api/session call
	if sessionHits.Load() != 1 {
		t.Fatalf("sessionHits=%d want 1 (cached)", sessionHits.Load())
	}

	// Opener failure -> 500
	withMockLocalOpener(t, func(string, string) error {
		return io.ErrUnexpectedEOF
	})
	if w := doOpen(marshalReq(normalFile, "open"), validHeaders(""), ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("opener failure status=%d want 500", w.Code)
	}
}

func TestLocalOpenStartLocalUIRoutes(t *testing.T) {
	var sessionHits, fooHits atomic.Int32
	hub := newTestAuthHub(t, "tok-live", &sessionHits, &fooHits)
	defer hub.Close()

	base := startLocalUI(t.Context(), "127.0.0.1:0", hub.URL, localUIConfig{
		MachineID:   "m-live",
		MachineName: "live-node",
		Home:        t.TempDir(),
	})
	if base == "" {
		t.Fatal("startLocalUI returned empty address")
	}
	client := &http.Client{Transport: hubDirectTransport(), Timeout: 5 * time.Second}

	req, _ := http.NewRequest(http.MethodGet, base+"/_local/info", nil)
	req.Header.Set("Authorization", "Bearer tok-live")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /_local/info: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status=%d body=%s", resp.StatusCode, string(b))
	}

	resp2, err := client.Get(base + "/api/foo")
	if err != nil {
		t.Fatalf("GET /api/foo: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || fooHits.Load() != 1 {
		t.Fatalf("proxy /api/foo status=%d hits=%d", resp2.StatusCode, fooHits.Load())
	}
}

func TestLocalOpenRevealFlagAndCommandSpec(t *testing.T) {
	var sessionHits atomic.Int32
	hub := newTestAuthHub(t, "tok-reveal", &sessionHits, nil)
	defer hub.Close()

	home := t.TempDir()
	normalFile := filepath.Join(home, "my report.pdf")
	if err := os.WriteFile(normalFile, []byte("pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	blockedExe := filepath.Join(home, "setup.exe")
	if err := os.WriteFile(blockedExe, []byte("mz"), 0o600); err != nil {
		t.Fatal(err)
	}
	secretDir := filepath.Join(home, ".collie", "secrets")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(secretDir, "token.txt")
	if err := os.WriteFile(secret, []byte("SECRET=1"), 0o600); err != nil {
		t.Fatal(err)
	}

	var opened []string
	withMockLocalOpener(t, func(path, action string) error {
		opened = append(opened, action+":"+path)
		return nil
	})
	h := newTestLocalUIHandler(t, hub.URL, 17788, localUIConfig{MachineID: "m1", Home: home})

	doPost := func(payload map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		r := httptest.NewRequest(http.MethodPost, "/_local/open", bytes.NewReader(b))
		r.RemoteAddr = "127.0.0.1:44444"
		r.Header.Set("X-Collie-Local", "1")
		r.Header.Set("Authorization", "Bearer tok-reveal")
		r.Header.Set("Origin", "http://127.0.0.1:17788")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// reveal: true without action
	opened = nil
	if w := doPost(map[string]any{"path": normalFile, "reveal": true}); w.Code != http.StatusOK || len(opened) != 1 || opened[0] != "reveal:"+normalFile {
		t.Fatalf("reveal:true status=%d opened=%v body=%s", w.Code, opened, w.Body.String())
	}
	// reveal: true with action: "reveal"
	opened = nil
	if w := doPost(map[string]any{"path": normalFile, "action": "reveal", "reveal": true}); w.Code != http.StatusOK || len(opened) != 1 || opened[0] != "reveal:"+normalFile {
		t.Fatalf("reveal:true + action=reveal status=%d opened=%v body=%s", w.Code, opened, w.Body.String())
	}
	// reveal: true allows blocked executable
	opened = nil
	if w := doPost(map[string]any{"path": blockedExe, "reveal": true}); w.Code != http.StatusOK || len(opened) != 1 || opened[0] != "reveal:"+blockedExe {
		t.Fatalf("reveal:true exe status=%d opened=%v body=%s", w.Code, opened, w.Body.String())
	}
	// Conflicting or missing action rejected with 400
	for _, payload := range []map[string]any{
		{"path": normalFile, "action": "open", "reveal": true},
		{"path": normalFile, "action": "delete", "reveal": true},
		{"path": normalFile},
	} {
		opened = nil
		if w := doPost(payload); w.Code != http.StatusBadRequest || len(opened) != 0 {
			t.Fatalf("payload %v status=%d opened=%v want 400/[]", payload, w.Code, opened)
		}
	}
	// Security checks still apply when reveal: true
	for _, tc := range []struct {
		path string
		want int
	}{
		{"relative/file.txt", http.StatusBadRequest},
		{`\\server\share\file.txt`, http.StatusBadRequest},
		{filepath.Join(home, "missing.pdf"), http.StatusNotFound},
		{secret, http.StatusForbidden},
	} {
		opened = nil
		if w := doPost(map[string]any{"path": tc.path, "reveal": true}); w.Code != tc.want || len(opened) != 0 {
			t.Fatalf("reveal security %q status=%d opened=%v want %d/[]", tc.path, w.Code, opened, tc.want)
		}
	}

	// Cross-platform reveal command spec builder
	specWin, err := buildLocalRevealSpec("windows", `C:\Users\26422\Downloads\my app.apk`)
	if err != nil || specWin.Name != "explorer.exe" || specWin.CmdLine != `explorer.exe /select,"C:\Users\26422\Downloads\my app.apk"` {
		t.Fatalf("windows spec = %+v, err=%v", specWin, err)
	}
	specWinSlash, err := buildLocalRevealSpec("windows", `c:/Users/26422/Downloads/collie-android.apk`)
	if err != nil || specWinSlash.CmdLine != `explorer.exe /select,"C:\Users\26422\Downloads\collie-android.apk"` {
		t.Fatalf("windows normalized spec = %+v, err=%v", specWinSlash, err)
	}
	specMac, err := buildLocalRevealSpec("darwin", "/Users/alice/Downloads/Collie.dmg")
	if err != nil || specMac.Name != "open" || len(specMac.Args) != 2 || specMac.Args[0] != "-R" || specMac.Args[1] != "/Users/alice/Downloads/Collie.dmg" {
		t.Fatalf("darwin spec = %+v, err=%v", specMac, err)
	}
	specLinux, err := buildLocalRevealSpec("linux", "/home/ubuntu/Downloads/report.pdf")
	if err != nil || specLinux.Name != "xdg-open" || len(specLinux.Args) != 1 || specLinux.Args[0] != "/home/ubuntu/Downloads" {
		t.Fatalf("linux spec = %+v, err=%v", specLinux, err)
	}
	for _, bad := range []struct {
		goos, path string
	}{
		{"windows", `relative\a.apk`},
		{"windows", `C:\Users\26422\a"b.apk`},
		{"windows", "C:\\Users\\26422\\a\nb.apk"},
		{"darwin", "relative/a.dmg"},
		{"linux", "relative/a.pdf"},
		{"linux", "/tmp/a\x00b.pdf"},
	} {
		if _, err := buildLocalRevealSpec(bad.goos, bad.path); err == nil {
			t.Errorf("buildLocalRevealSpec(%q, %q) expected error", bad.goos, bad.path)
		}
	}
}

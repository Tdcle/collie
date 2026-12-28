package collie

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func localPickRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/_local/pick-dir", strings.NewReader(body))
	r.RemoteAddr = "[::1]:1234"
	r.Header.Set("Origin", "http://localhost:17788")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-Collie-Local", "1")
	r.Header.Set("Authorization", "Bearer tok")
	return r
}

func TestLocalPickDirSecurity(t *testing.T) {
	var hits atomic.Int32
	hub := newTestAuthHub(t, "tok", &hits, nil)
	defer hub.Close()
	h := newTestLocalUIHandler(t, hub.URL, 17788, localUIConfig{})
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
		status int
	}{
		{"method", func(r *http.Request) { r.Method = http.MethodGet }, 405},
		{"remote", func(r *http.Request) { r.RemoteAddr = "10.1.2.3:42" }, 403},
		{"csrf", func(r *http.Request) { r.Header.Del("X-Collie-Local") }, 403},
		{"origin", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:17789") }, 403},
		{"two origins", func(r *http.Request) { r.Header.Add("Origin", "http://example.org") }, 403},
		{"cross site", func(r *http.Request) { r.Header.Del("Origin"); r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{"duplicate site", func(r *http.Request) { r.Header.Add("Sec-Fetch-Site", "same-site") }, 403},
		{"missing auth", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"bad auth", func(r *http.Request) { r.Header.Set("Authorization", "Bearer other") }, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := localPickRequest("{")
			tc.change(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("got %d %s, want %d and no-store", w.Code, w.Body, tc.status)
			}
		})
	}
	if hits.Load() != 1 {
		t.Fatalf("only the bad token should reach Hub, got %d requests", hits.Load())
	}
}

func TestLocalPickDirUnsupported(t *testing.T) {
	hub := newTestAuthHub(t, "tok", nil, nil)
	defer hub.Close()
	h := newTestLocalUIHandler(t, hub.URL, 17788, localUIConfig{})
	if runtime.GOOS == "windows" {
		lo := newLocalOpenHandler(hub.URL, 17788, localUIConfig{})
		lo.pickDir = nil
		h = http.HandlerFunc(lo.handlePickDir)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, localPickRequest(""))
	if w.Code != 501 || strings.TrimSpace(w.Body.String()) != `{"error":"directory picker unsupported on this platform"}` {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestLocalPickDirResults(t *testing.T) {
	hub := newTestAuthHub(t, "tok", nil, nil)
	defer hub.Close()
	home := t.TempDir()
	dir := filepath.Join(home, "项目 #L12")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	lo := newLocalOpenHandler(hub.URL, 17788, localUIConfig{Home: home})
	for _, tc := range []struct {
		body, initial, path string
		err                 error
		status              int
	}{
		{"", "", "", nil, 200},
		{"{}", "", dir, nil, 200},
		{`{"initial_dir":"~"}`, home, dir, nil, 200},
		{`{"initial_dir":"~/项目 #L12"}`, dir, home, nil, 200},
		{`{"initial_dir":"~/missing"}`, "", dir, nil, 200},
		{`{"initial_dir":"~/file"}`, "", "", nil, 200},
		{`{"initial_dir":"//server/share"}`, "", "", nil, 200},
		{"", "", "", errors.New("COM failed"), 500},
		{"", "", "relative", nil, 500},
		{"{", "", "", nil, 400},
		{strings.Repeat("x", maxLocalOpenBody+1), "", "", nil, 413},
	} {
		called := false
		lo.pickDir = func(ctx context.Context, dir string) (string, error) {
			called = true
			if _, ok := ctx.Deadline(); !ok || dir != tc.initial {
				t.Errorf("body %.100q: expected deadline and initial %q, got %q", tc.body, tc.initial, dir)
			}
			return tc.path, tc.err
		}
		w := httptest.NewRecorder()
		lo.handlePickDir(w, localPickRequest(tc.body))
		if w.Code != tc.status || called != (tc.status == 200 || tc.status == 500) {
			t.Fatalf("body %.100q: got %d %s called=%v", tc.body, w.Code, w.Body, called)
		}
		if tc.status == 200 {
			var got map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["cancelled"] != (tc.path == "") ||
				(tc.path == "" && len(got) != 1) || (tc.path != "" && got["path"] != tc.path) {
				t.Fatalf("unexpected response: %s", w.Body)
			}
		}
	}
}

func TestLocalPickDirTimeout(t *testing.T) {
	hub := newTestAuthHub(t, "tok", nil, nil)
	defer hub.Close()
	lo := newLocalOpenHandler(hub.URL, 17788, localUIConfig{})
	// Populate the session cache before entering the simulated clock.
	if status, msg := lo.checkHubAuth(localPickRequest("")); status != 200 {
		t.Fatal(msg)
	}
	synctest.Test(t, func(t *testing.T) {
		lo.pickDir = func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}
		w := httptest.NewRecorder()
		lo.handlePickDir(w, localPickRequest(""))
		if w.Code != http.StatusGatewayTimeout {
			t.Fatalf("timeout got %d %s", w.Code, w.Body)
		}
	})
}

func TestLocalPickDirConflictUntilClosed(t *testing.T) {
	hub := newTestAuthHub(t, "tok", nil, nil)
	defer hub.Close()
	lo := newLocalOpenHandler(hub.URL, 17788, localUIConfig{})
	started, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	lo.pickDir = func(ctx context.Context, _ string) (string, error) {
		close(started)
		<-ctx.Done()
		<-release
		return "", ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		defer close(returned)
		lo.handlePickDir(httptest.NewRecorder(), localPickRequest("").WithContext(ctx))
	}()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("picker did not respond")
		}
	}
	defer func() {
		close(release)
		cancel()
		localPickerMu.Lock()
		localPickerMu.Unlock()
	}()
	wait(started)
	other := newLocalOpenHandler(hub.URL, 17788, localUIConfig{})
	other.pickDir = func(context.Context, string) (string, error) { return "", nil }
	for i := 0; i < 2; i++ {
		if i == 1 {
			cancel()
			wait(returned)
		}
		w := httptest.NewRecorder()
		other.handlePickDir(w, localPickRequest(""))
		if w.Code != 409 || !strings.Contains(w.Body.String(), "选择框") {
			t.Fatalf("got %d %s, want conflict until dialog closes", w.Code, w.Body)
		}
	}
}

package collie

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestCLISpawnHelpListsSupportedEngines(t *testing.T) {
	if os.Getenv("GO_TEST_COLLIE_SPAWN_HELP") == "1" {
		_ = cliSpawn([]string{"-help"}) // flag.ExitOnError exits after printing help
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCLISpawnHelpListsSupportedEngines$")
	cmd.Env = append(os.Environ(), "GO_TEST_COLLIE_SPAWN_HELP=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "codex | agy | antigravity (default from settings)") {
		t.Fatalf("spawn help: %v\n%s", err, out)
	}
}

func TestCLIRequestRejectsInvalidJSONBeforeSending(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid request reached the Hub")
	}))
	defer s.Close()
	t.Setenv("COLLIE_HOME", t.TempDir())
	for name, value := range map[string]string{"addr": s.URL, "token": "fixture"} {
		if err := os.WriteFile(filepath.Join(collieDir(), name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := cliRequest("POST", "/api/session", make(chan int))
	var unsupported *json.UnsupportedTypeError
	if resp != nil || !errors.As(err, &unsupported) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
}

func TestCLIHubDirect(t *testing.T) {
	// ProxyFromEnvironment caches the first environment it sees in each process.
	if os.Getenv("GO_TEST_COLLIE_HUB_PROXY") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCLIHubDirect$")
		cmd.Env = append(os.Environ(), "GO_TEST_COLLIE_HUB_PROXY=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(k, proxy.URL)
	}
	for _, k := range []string{"NO_PROXY", "no_proxy", "REQUEST_METHOD"} {
		t.Setenv(k, "")
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing CLI credential")
		}
		fmt.Fprint(w, "hub")
	})
	plain, secure := httptest.NewServer(handler), httptest.NewTLSServer(handler)
	defer plain.Close()
	defer secure.Close()
	// Give the two loopback listeners a non-loopback DNS name (localhost is
	// automatically exempt from Go's environment proxy).
	tr := http.DefaultTransport.(*http.Transport).Clone()
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dial(ctx, network, strings.Replace(addr, "example.com:", "127.0.0.1:", 1))
	}
	tr.TLSClientConfig.RootCAs = x509.NewCertPool()
	tr.TLSClientConfig.RootCAs.AddCert(secure.Certificate())
	http.DefaultTransport = tr
	dir := t.TempDir()
	t.Setenv("COLLIE_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, server := range []*httptest.Server{plain, secure} {
		target := strings.Replace(server.URL, "127.0.0.1", "example.com", 1)
		if err := os.WriteFile(filepath.Join(dir, "addr"), []byte(target), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := cliCall("GET", "/api/session", nil)
		if err != nil || string(got) != "hub" {
			t.Fatalf("%s: got %q, %v", target, got, err)
		}
	}
	resp, err := http.Get("http://external.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("default client did not use the test proxy: %s", resp.Status)
	}
}

func TestCLIHubErrorSummary(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("COLLIE_HOME", dir)
	for _, tc := range []struct {
		status                  int
		contentType, body, want string
	}{
		{403, "text/html; charset=utf-8", strings.Repeat("gateway detail", 10000), "HTTP 403 Forbidden (HTML error page; check Hub address or reverse proxy)"},
		{502, "text/plain", " \n<!DOCTYPE HTML><body>gateway detail", "HTTP 502 Bad Gateway (HTML error page; check Hub address or reverse proxy)"},
		{504, "application/xhtml+xml", "<div>gateway detail</div>", "HTTP 504 Gateway Timeout (HTML error page; check Hub address or reverse proxy)"},
		{403, "application/json", `{"error":"owner required"}`, "owner required"},
		{409, "text/plain", "stale attempt\n", "stale attempt"},
		{503, "text/plain", "", "HTTP 503 Service Unavailable"},
	} {
		t.Run(fmt.Sprintf("%d", tc.status), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			for name, value := range map[string]string{"addr": s.URL, "token": "fixture"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := cliCall("GET", "/api/session", nil)
			if err == nil || err.Error() != tc.want {
				t.Errorf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestCLITargetReconnectBackoffAndNoReplay(t *testing.T) {
	t.Run("missing_token_fast_fails", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("COLLIE_HOME", dir)
		start := time.Now()
		var calls int
		_, targetErr, reqErr := doCLIRequestWithWindow(http.DefaultClient, t.Context(), 2*time.Second, http.MethodGet, func() (string, string, error) {
			calls++
			return cliTarget()
		}, func(base, tok string) (*http.Request, error) {
			t.Fatal("buildReq must not run without token")
			return nil, nil
		})
		if elapsed := time.Since(start); targetErr == nil || reqErr != nil || calls != 1 || elapsed > 200*time.Millisecond {
			t.Fatalf("calls=%d elapsed=%v targetErr=%v reqErr=%v", calls, elapsed, targetErr, reqErr)
		}
	})

	t.Run("missing_and_empty_addr_retries_until_ready", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "ready")
		}))
		defer s.Close()
		dir := t.TempDir()
		t.Setenv("COLLIE_HOME", dir)
		if err := os.WriteFile(filepath.Join(dir, "token"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		resp, targetErr, reqErr := doCLIRequestWithWindow(s.Client(), t.Context(), 2*time.Second, http.MethodGet, func() (string, string, error) {
			n := calls.Add(1)
			if n == 2 {
				_ = os.WriteFile(filepath.Join(dir, "addr"), []byte("  \n"), 0600)
			} else if n == 3 {
				_ = os.WriteFile(filepath.Join(dir, "addr"), []byte(s.URL), 0600)
			}
			return cliTarget()
		}, func(base, tok string) (*http.Request, error) {
			return http.NewRequest(http.MethodGet, base+"/api/session", nil)
		})
		if targetErr != nil || reqErr != nil || resp == nil {
			t.Fatalf("calls=%d targetErr=%v reqErr=%v resp=%v", calls.Load(), targetErr, reqErr, resp)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || calls.Load() != 3 {
			t.Fatalf("status=%d calls=%d", resp.StatusCode, calls.Load())
		}
	})

	t.Run("stale_closed_port_rereads_addr", func(t *testing.T) {
		dead, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		deadAddr := "http://" + dead.Addr().String()
		dead.Close()

		live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "live")
		}))
		defer live.Close()

		dir := t.TempDir()
		t.Setenv("COLLIE_HOME", dir)
		_ = os.WriteFile(filepath.Join(dir, "token"), []byte("fixture"), 0600)
		_ = os.WriteFile(filepath.Join(dir, "addr"), []byte(deadAddr), 0600)

		var calls atomic.Int32
		resp, targetErr, reqErr := doCLIRequestWithWindow(live.Client(), t.Context(), 2*time.Second, http.MethodPost, func() (string, string, error) {
			if calls.Add(1) == 2 {
				_ = os.WriteFile(filepath.Join(dir, "addr"), []byte(live.URL), 0600)
			}
			return cliTarget()
		}, func(base, tok string) (*http.Request, error) {
			return http.NewRequest(http.MethodPost, base+"/api/session", strings.NewReader(`{}`))
		})
		if targetErr != nil || reqErr != nil || resp == nil {
			t.Fatalf("calls=%d targetErr=%v reqErr=%v resp=%v", calls.Load(), targetErr, reqErr, resp)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || calls.Load() != 2 {
			t.Fatalf("status=%d calls=%d", resp.StatusCode, calls.Load())
		}
	})

	t.Run("windows_winsock_errors_match", func(t *testing.T) {
		for _, errno := range []syscall.Errno{10061, 10054, 10053} {
			if !cliReconnectError(&net.OpError{Op: "dial", Net: "tcp", Err: errno}) {
				t.Errorf("expected Winsock errno %d to be reconnectable", errno)
			}
		}
	})

	t.Run("post_never_replays_after_got_conn", func(t *testing.T) {
		var hits atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
		}))
		defer s.Close()
		resp, targetErr, reqErr := doCLIRequestWithWindow(s.Client(), t.Context(), 2*time.Second, http.MethodPost,
			func() (string, string, error) { return s.URL, "fixture", nil },
			func(base, tok string) (*http.Request, error) {
				return http.NewRequest(http.MethodPost, base+"/api/super/reply", strings.NewReader(`{"text":"hi"}`))
			})
		if resp != nil || targetErr != nil || reqErr == nil || hits.Load() != 1 {
			t.Fatalf("POST replayed or succeeded unexpectedly: hits=%d resp=%v targetErr=%v reqErr=%v", hits.Load(), resp, targetErr, reqErr)
		}
	})

	t.Run("get_retries_eof_after_got_conn", func(t *testing.T) {
		var hits atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					conn.Close()
				}
				return
			}
			fmt.Fprint(w, "ok")
		}))
		defer s.Close()
		resp, targetErr, reqErr := doCLIRequestWithWindow(s.Client(), t.Context(), 2*time.Second, http.MethodGet,
			func() (string, string, error) { return s.URL, "fixture", nil },
			func(base, tok string) (*http.Request, error) {
				return http.NewRequest(http.MethodGet, base+"/api/session", nil)
			})
		if targetErr != nil || reqErr != nil || resp == nil {
			t.Fatalf("hits=%d targetErr=%v reqErr=%v resp=%v", hits.Load(), targetErr, reqErr, resp)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || hits.Load() != 2 {
			t.Fatalf("status=%d hits=%d", resp.StatusCode, hits.Load())
		}
	})
}

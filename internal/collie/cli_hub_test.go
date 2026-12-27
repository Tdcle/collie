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
	"testing"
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

package collie

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the test executable itself so cancellation targets the CLI process
// directly, including on Windows (no shell or sleeping grandchildren).
func mockAgyProbe() error {
	f, err := os.OpenFile(os.Getenv("GO_TEST_COLLIE_AGY_CALLS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
	f.Close()
	for k, v := range map[string]string{"NO_OPEN_BROWSER": "1", "NO_BROWSER": "1", "BROWSER": "false", "AGY_CLI_DISABLE_AUTO_UPDATE": "true", "DISPLAY": "", "WAYLAND_DISPLAY": ""} {
		if os.Getenv(k) != v {
			return fmt.Errorf("unsafe %s", k)
		}
	}
	for _, k := range []string{"SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		if os.Getenv(k) == "" {
			return fmt.Errorf("missing %s", k)
		}
	}
	switch os.Getenv("GO_TEST_COLLIE_AGY_BEHAVIOR") {
	case "legacy":
		if os.Args[1] == "usage" {
			return fmt.Errorf("unknown command usage")
		}
		fallthrough
	case "prompt":
		fmt.Fprint(os.Stderr, "Opening your browser ")
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(os.Stderr, "to sign in")
		time.Sleep(15 * time.Second)
	case "failure":
		return fmt.Errorf("service unavailable")
	case "timeout":
		time.Sleep(15 * time.Second)
	case "stdout":
		fmt.Fprint(os.Stdout, "Please sign in to view available models")
		time.Sleep(15 * time.Second)
	default:
		if os.Args[1] == "models" {
			fmt.Println("gemini-test\tTest Model")
		} else {
			fmt.Println(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":1}]}]}}}`)
		}
	}
	return nil
}

func agyProbeFixture(t *testing.T) (*Server, string, func() int) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "ANTIGRAVITY_API_KEY", "AGY_ADC_AUTH", "GO_TEST_COLLIE_AGY_BEHAVIOR"} {
		t.Setenv(k, "")
	}
	t.Setenv("DISPLAY", ":1")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("BROWSER", "user-browser")
	t.Setenv(mockEngineEnv, "agy-probe")
	calls := filepath.Join(home, "calls")
	t.Setenv("GO_TEST_COLLIE_AGY_CALLS", calls)
	old, ok := binCache.Swap("agy", os.Args[0])
	t.Cleanup(func() {
		if ok {
			binCache.Store("agy", old)
		} else {
			binCache.Delete("agy")
		}
	})
	return &Server{home: home}, dir, func() int {
		data, err := os.ReadFile(calls)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.Count(string(data), "\n")
	}
}

func TestAgyProbePrecheckAndCredentialRotation(t *testing.T) {
	s, dir, calls := agyProbeFixture(t)
	token := filepath.Join(dir, "antigravity-oauth-token-unified")
	for file, data := range map[string]string{token: " \n", filepath.Join(dir, "settings.json"): "{}", filepath.Join(dir, "auth.json"): "{}"} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if q := s.collectAgyQuota(t.Context()); q.Status != "unauthed" {
		t.Fatalf("no credentials: %+v", q)
	}
	if m := s.probeModels(t.Context(), "agy", true); len(m.Models) != 0 || calls() != 0 {
		t.Fatal("launched CLI without credentials")
	}
	if err := os.WriteFile(token, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "legacy")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if q := s.collectAgyQuota(ctx); q.Status != "unauthed" || ctx.Err() != nil || calls() != 2 {
		t.Fatalf("legacy login: %+v calls=%d", q, calls())
	}
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "")
	s.probeModels(t.Context(), "agy", true)
	if q := s.collectAgyQuota(t.Context()); q.Status != "unauthed" || calls() != 2 {
		t.Fatal("auth backoff bypassed")
	}
	if err := os.WriteFile(token, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if q := s.collectAgyQuota(t.Context()); q.Status != "ok" {
		t.Fatalf("rotated quota: %+v", q)
	}
	if m := s.probeModels(t.Context(), "agy", false); len(m.Models) != 1 || calls() != 4 {
		t.Fatalf("rotated models: %+v", m)
	}
	if os.Getenv("BROWSER") != "user-browser" || os.Getenv("DISPLAY") != ":1" {
		t.Fatal("changed parent environment")
	}
}

func TestAgyModelPromptBackoffAndKeyChange(t *testing.T) {
	s, _, calls := agyProbeFixture(t)
	t.Setenv("GEMINI_API_KEY", "first")
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "stdout")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s.probeModels(ctx, "agy", true)
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "")
	s.probeModels(ctx, "agy", true)
	if ctx.Err() != nil || calls() != 1 {
		t.Fatalf("prompt cancellation/backoff: %v calls=%d", ctx.Err(), calls())
	}
	t.Setenv("GEMINI_API_KEY", "other")
	if m := s.probeModels(t.Context(), "agy", false); len(m.Models) != 1 || calls() != 2 {
		t.Fatalf("key rotation: %+v", m)
	}
}

func TestAgyQuotaTimeoutBackoff(t *testing.T) {
	s, _, calls := agyProbeFixture(t)
	t.Setenv("AGY_ADC_AUTH", "true")
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "timeout")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if q := s.collectAgyQuota(ctx); q.Status != "error" || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("timeout: %+v", q)
	}
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "")
	if q := s.collectAgyQuota(t.Context()); q.Status != "error" || calls() != 1 {
		t.Fatalf("retry during cooldown: %+v", q)
	}
	s.agyProbes.quota.until = time.Now().Add(-time.Second)
	if q := s.collectAgyQuota(t.Context()); q.Status != "ok" || calls() != 2 {
		t.Fatalf("expired cooldown: %+v", q)
	}
}

func TestAgyProbeFailureIsolatedByCommand(t *testing.T) {
	s, _, calls := agyProbeFixture(t)
	t.Setenv("GOOGLE_API_KEY", "key")
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "failure")
	s.probeModels(t.Context(), "agy", true)
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "")
	s.probeModels(t.Context(), "agy", true)
	if q := s.collectAgyQuota(t.Context()); q.Status != "ok" || calls() != 2 {
		t.Fatalf("model cooldown should leave quota available: %+v calls=%d", q, calls())
	}
}

package collie

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAgyProbeEnvForOS(t *testing.T) {
	for _, goos := range []string{"windows", "linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			env := []string{
				"KEEP=value", "DISPLAY=:1", "WAYLAND_DISPLAY=wayland-0",
				"SSH_CONNECTION=inherited", "SSH_CLIENT=inherited", "SSH_TTY=inherited",
				"AGY_CLI_DISABLE_AUTO_UPDATE=false", "NO_OPEN_BROWSER=0", "NO_BROWSER=0", "BROWSER=user-browser",
			}
			want := []string{"KEEP=value", "AGY_CLI_DISABLE_AUTO_UPDATE=true", "NO_OPEN_BROWSER=1", "NO_BROWSER=1", "BROWSER=false"}
			if goos != "windows" {
				want = append(want, "SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22", "SSH_CLIENT=127.0.0.1 1 22", "SSH_TTY="+os.DevNull)
			}
			if got := agyProbeEnvForOS(env, goos); !slices.Equal(got, want) {
				t.Fatalf("probe environment = %q, want %q", got, want)
			}
		})
	}
}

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
		v, present := os.LookupEnv(k)
		if runtime.GOOS == "windows" && present {
			return fmt.Errorf("unexpected %s on Windows", k)
		}
		if runtime.GOOS != "windows" && v == "" {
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
	case "verify":
		fmt.Fprint(os.Stderr, "⚠ Verification Required\n")
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(os.Stderr, "Verify account: https://accounts.google.com/signin/continue?sarp=1")
		time.Sleep(15 * time.Second)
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
	for _, k := range []string{"SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		t.Setenv(k, "inherited")
	}
	t.Setenv(mockEngineEnv, "agy-probe")
	calls := filepath.Join(home, "calls")
	t.Setenv("GO_TEST_COLLIE_AGY_CALLS", calls)
	oldPlatformCreds := agyPlatformCredentials
	agyPlatformCredentials = func() []agyOSCredential { return nil }
	t.Cleanup(func() { agyPlatformCredentials = oldPlatformCreds })
	return &Server{home: home, fleet: &Fleet{bins: map[string]string{"agy": os.Args[0]}}}, dir, func() int {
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

func TestAgyProbePlatformCredentialsAndRotation(t *testing.T) {
	s, _, calls := agyProbeFixture(t)

	// Empty or whitespace-only OS credential blobs must stay fail-closed.
	agyPlatformCredentials = func() []agyOSCredential {
		return []agyOSCredential{
			{Target: "gemini:antigravity", LastWritten: 100, Blob: nil},
			{Target: "gemini:antigravity-cli", LastWritten: 100, Blob: []byte(" \x00\t\r\n ")},
		}
	}
	if key := agyCredentialKey(s.home); key != "" {
		t.Fatalf("empty OS credential produced key %q", key)
	}
	if q := s.collectAgyQuota(t.Context()); q.Status != "unauthed" || calls() != 0 {
		t.Fatalf("empty OS cred should fail-closed without running CLI: %+v calls=%d", q, calls())
	}

	// Valid Windows Credential Manager style entry authorizes probes without exposing secret bytes.
	secret := "super-secret-oauth-blob-v1"
	creds := []agyOSCredential{{Target: "gemini:antigravity", LastWritten: 1000, Blob: []byte(secret)}}
	agyPlatformCredentials = func() []agyOSCredential { return creds }
	key1 := agyCredentialKey(s.home)
	if key1 == "" || strings.Contains(key1, secret) {
		t.Fatalf("unexpected credential key: %q", key1)
	}

	// Login prompt still cancels immediately and shares 30m backoff.
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "prompt")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if q := s.collectAgyQuota(ctx); q.Status != "unauthed" || ctx.Err() != nil || calls() != 1 {
		t.Fatalf("OS cred login prompt: %+v calls=%d", q, calls())
	}
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "")
	if q := s.collectAgyQuota(t.Context()); q.Status != "unauthed" || calls() != 1 {
		t.Fatalf("login backoff bypassed for unchanged OS cred: %+v calls=%d", q, calls())
	}

	// Updating LastWritten or Blob invalidates backoff immediately.
	creds = []agyOSCredential{{Target: "gemini:antigravity", LastWritten: 2000, Blob: []byte("super-secret-oauth-blob-v2")}}
	if key2 := agyCredentialKey(s.home); key2 == "" || key2 == key1 {
		t.Fatalf("rotated OS cred did not change key: key1=%q key2=%q", key1, key2)
	}
	if q := s.collectAgyQuota(t.Context()); q.Status != "ok" || calls() != 2 {
		t.Fatalf("rotated OS cred quota: %+v calls=%d", q, calls())
	}
	if m := s.probeModels(t.Context(), "agy", false); len(m.Models) != 1 || calls() != 3 {
		t.Fatalf("rotated OS cred models: %+v calls=%d", m, calls())
	}

	// Fallback target name gemini:antigravity-cli also works.
	creds = []agyOSCredential{{Target: "gemini:antigravity-cli", LastWritten: 3000, Blob: []byte("cli-token")}}
	if key3 := agyCredentialKey(s.home); key3 == "" || key3 == key1 {
		t.Fatalf("antigravity-cli target failed: %q", key3)
	}
}

func TestAgyProbeVerificationWallBackoffAndRotation(t *testing.T) {
	s, dir, calls := agyProbeFixture(t)
	token := filepath.Join(dir, "antigravity-oauth-token-unified")
	if err := os.WriteFile(token, []byte("tok-v1"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "verify")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q := s.collectAgyQuota(ctx)
	if q.Status != "unauthed" || !strings.Contains(q.Note, "Google 浏览器验证") || ctx.Err() != nil || calls() != 1 {
		t.Fatalf("verify probe: q=%+v ctxErr=%v calls=%d", q, ctx.Err(), calls())
	}
	t.Setenv("GO_TEST_COLLIE_AGY_BEHAVIOR", "")
	// Cooldown preserves errAgyVerify note and shares backoff across models probe.
	q2 := s.collectAgyQuota(t.Context())
	if q2.Status != "unauthed" || !strings.Contains(q2.Note, "Google 浏览器验证") || calls() != 1 {
		t.Fatalf("verify cooldown: q=%+v calls=%d", q2, calls())
	}
	if m := s.probeModels(t.Context(), "agy", true); len(m.Models) != 0 || calls() != 1 {
		t.Fatalf("models bypassed verify cooldown: m=%+v calls=%d", m, calls())
	}
	// Rotating credentials clears backoff immediately.
	if err := os.WriteFile(token, []byte("tok-v2"), 0600); err != nil {
		t.Fatal(err)
	}
	if q3 := s.collectAgyQuota(t.Context()); q3.Status != "ok" || calls() != 2 {
		t.Fatalf("rotated after verify: q=%+v calls=%d", q3, calls())
	}
}

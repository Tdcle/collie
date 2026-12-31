package collie

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

func agyJSONHasToken(data []byte) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil {
		return false
	}
	for _, k := range []string{"token", "access_token", "refresh_token", "api_key"} {
		var v string
		if json.Unmarshal(obj[k], &v) == nil && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

type agyOSCredential struct {
	Target      string
	LastWritten int64
	Blob        []byte
}

// agyPlatformCredentials reads OS-managed credential entries (such as Windows
// Credential Manager). Overridable in tests for cross-platform coverage.
var agyPlatformCredentials = readAgyPlatformCredentials

func agyBlobNonEmpty(blob []byte) bool {
	if len(blob) == 0 {
		return false
	}
	return len(bytes.TrimSpace(bytes.ReplaceAll(blob, []byte{0}, nil))) > 0
}

var agyCredentialFiles = []string{
	"antigravity-cli/antigravity-oauth-token",
	"antigravity-cli/antigravity-oauth-token-unified",
	"antigravity/antigravity-oauth-token",
	"antigravity/antigravity-oauth-token-unified",
	"antigravity-cli/auth.json",
	"antigravity-cli/oauth_creds.json",
	"antigravity-cli/credentials.json",
}

func readAgyCredentialFile(home, file string) ([]byte, int64) {
	path := filepath.Join(home, ".gemini", file)
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, 0
	}
	data, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(data)) == 0 || strings.HasSuffix(file, ".json") && !agyJSONHasToken(data) {
		return nil, 0
	}
	return data, st.ModTime().UnixNano()
}

// Only explicit login material authorizes a background CLI invocation.
// Use a process-local key so replacing a token also bypasses stale caches.
func agyCredentialKey(home string) string {
	mac := hmac.New(sha256.New, probeSalt)
	found := false
	if home != "" {
		for _, file := range agyCredentialFiles {
			data, modified := readAgyCredentialFile(home, file)
			if data == nil {
				continue
			}
			fmt.Fprintf(mac, "%s:%d:%d:", file, modified, len(data))
			mac.Write(data)
			found = true
		}
	}
	for _, key := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "ANTIGRAVITY_API_KEY", "AGY_ADC_AUTH"} {
		v := strings.TrimSpace(os.Getenv(key))
		if v == "" || key == "AGY_ADC_AUTH" && (v == "0" || strings.EqualFold(v, "false")) {
			continue
		}
		fmt.Fprintf(mac, "%s:%d:%s", key, len(v), v)
		found = true
	}
	for _, cred := range agyPlatformCredentials() {
		if !agyBlobNonEmpty(cred.Blob) {
			continue
		}
		fmt.Fprintf(mac, "oscred:%s:%d:%d:", cred.Target, cred.LastWritten, len(cred.Blob))
		mac.Write(cred.Blob)
		found = true
	}
	if !found {
		return ""
	}
	return hex.EncodeToString(mac.Sum(nil)[:12])
}

// Keep these overrides local to the two background probes. In particular,
// interactive login and ACP must retain the user's environment.
func agyProbeEnv() []string {
	return agyProbeEnvForOS(os.Environ(), runtime.GOOS)
}

func agyProbeEnvForOS(env []string, goos string) []string {
	out := env[:0]
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "DISPLAY", "WAYLAND_DISPLAY", "BROWSER", "NO_BROWSER", "NO_OPEN_BROWSER",
			"SSH_CLIENT", "SSH_TTY", "SSH_CONNECTION", "AGY_CLI_DISABLE_AUTO_UPDATE":
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "NO_OPEN_BROWSER=1", "NO_BROWSER=1", "BROWSER=false")
	// On Windows, agy reports "please sign in" if any SSH session marker is present.
	if goos == "windows" {
		return out
	}
	return append(out,
		"SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22", "SSH_CLIENT=127.0.0.1 1 22", "SSH_TTY="+os.DevNull)
}

var (
	errAgyLogin  = errors.New("antigravity login required")
	errAgyVerify = errors.New("antigravity account verification required")
	errAgyAPIKey = errors.New("antigravity API key billing")
	errAgyLegacy = errors.New("antigravity usage command unsupported")
	errAgyProbe  = errors.New("antigravity probe failed")
)

// Each stream has one exec copy goroutine. Inspect overlapping chunks so
// prompts split across writes or lacking a trailing newline cancel promptly.
type agyProbeOutput struct {
	buf    bytes.Buffer
	cancel context.CancelFunc
	login  bool
	verify bool
}

func (o *agyProbeOutput) Write(p []byte) (int, error) {
	start := max(0, o.buf.Len()-128)
	n, err := o.buf.Write(p)
	low := strings.ToLower(string(o.buf.Bytes()[start:]))
	if !o.verify && o.buf.Len() <= 32768 && (strings.Contains(low, "verification") || strings.Contains(low, "verify") || strings.Contains(low, "accounts.google.com") || strings.Contains(low, "myaccount.google.com")) {
		if matchAgyVerificationWall(o.buf.String()) {
			o.verify = true
			o.cancel()
			return n, err
		}
	}
	for _, prompt := range []string{"authentication required", "visit the url to log in", "opening your browser to sign in", "please sign in", "not signed in", "not logged in", "unauthenticated"} {
		if strings.Contains(low, prompt) {
			o.login = true
			o.cancel()
			break
		}
	}
	return n, err
}

type agyProbeState struct {
	mu            sync.Mutex
	key           string
	loginUntil    time.Time
	loginErr      error
	quota, models agyProbeFailure
}

type agyProbeFailure struct {
	until time.Time
	err   error
}

const agyFailureBackoff = 30 * time.Minute

// Share login failures across commands. A slow or unsupported command
// should only cool down that command, not the other probe.
func (s *Server) runAgyProbe(ctx context.Context, bin string, args ...string) ([]byte, error) {
	key := agyCredentialKey(s.home)
	state := &s.agyProbes
	failure := &state.quota
	if args[0] == "models" {
		failure = &state.models
	}
	state.mu.Lock()
	if key != state.key {
		state.key = key
		state.loginUntil, state.loginErr, state.quota, state.models = time.Time{}, nil, agyProbeFailure{}, agyProbeFailure{}
	}
	loginErr := state.loginErr
	if loginErr == nil {
		loginErr = errAgyLogin
	}
	login, cached := key == "" || time.Now().Before(state.loginUntil), *failure
	if key == "" {
		loginErr = errAgyLogin
	}
	state.mu.Unlock()
	if login {
		return nil, loginErr
	}
	if time.Now().Before(cached.until) {
		return nil, cached.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	child, cancel := context.WithCancel(ctx)
	defer cancel()
	var cmd *exec.Cmd
	if args[0] == "models" {
		cmd = agyModelsCommand(child, bin)
	} else {
		cmd = agyQuotaCommand(child, bin, args...)
	}
	stdout, stderr := agyProbeOutput{cancel: cancel}, agyProbeOutput{cancel: cancel}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if stdout.verify || stderr.verify {
		err = errAgyVerify
	} else if stdout.login || stderr.login {
		err = errAgyLogin
	} else if ctx.Err() != nil {
		err = ctx.Err()
	} else if err != nil && args[0] != "models" {
		diag := strings.ToLower(stderr.buf.String() + "\n" + stdout.buf.String())
		switch {
		case strings.Contains(diag, "api key"), strings.Contains(diag, "api_key"):
			return nil, errAgyAPIKey
		case strings.Contains(diag, "unknown command"), strings.Contains(diag, "unknown subcommand"), strings.Contains(diag, "flag provided but not defined"):
			return nil, errAgyLegacy
		}
	}
	state.mu.Lock()
	if key == state.key {
		switch err {
		case errAgyLogin, errAgyVerify:
			state.loginUntil = time.Now().Add(agyFailureBackoff)
			state.loginErr = err
		case context.DeadlineExceeded:
			*failure = agyProbeFailure{time.Now().Add(agyFailureBackoff), err}
		case nil:
			*failure = agyProbeFailure{}
		case context.Canceled:
			// A caller going away says nothing about the CLI.
		default:
			*failure = agyProbeFailure{time.Now().Add(modelCacheRetryCooldown), errAgyProbe}
		}
	}
	state.mu.Unlock()
	return stdout.buf.Bytes(), err
}

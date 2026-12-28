package collie

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCodexQuotaAccountLabel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	old, found := binCache.Swap("codex", "")
	t.Cleanup(func() {
		if found {
			binCache.Store("codex", old)
		} else {
			binCache.Delete("codex")
		}
	})
	s := &Server{home: t.TempDir()}
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":" User+one@example.org ","account_id":"private-marker"}`))
	auth := `{"tokens":{"id_token":"header.` + payload + `.signature","access_token":"private-marker","refresh_token":"private-marker"}}`
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(auth), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	log := `{"payload":{"rate_limits":{"primary":{"used_percent":25}}}}`
	if err := os.WriteFile(filepath.Join(home, "sessions", "rollout.jsonl"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	q := s.collectCodexQuota(t.Context())
	if q.Source != "session_log" || q.AccountLabel != "User+one@example.org" {
		t.Fatal("missing account label on rollout fallback")
	}
	assertQuotaLabelJSON(t, q, payload)
}

func assertQuotaLabelJSON(t *testing.T, q AgentQuota, forbidden string) {
	t.Helper()
	data, err := json.Marshal(MachineQuota{Agents: []AgentQuota{q}})
	if err != nil || !bytes.Contains(data, []byte(`"account_label":"`+q.AccountLabel+`"`)) ||
		bytes.Contains(data, []byte(forbidden)) || bytes.Contains(data, []byte("private-marker")) {
		t.Fatal("unexpected account fields in serialized quota")
	}
}

func TestAgyQuotaAccountLabel(t *testing.T) {
	s, dir, _ := agyProbeFixture(t)
	data := []byte(`{"email":"linux@example.org","refresh_token":"private-marker"}`)
	if err := os.WriteFile(filepath.Join(dir, "antigravity-oauth-token"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if q := s.collectAgyQuota(t.Context()); q.Status != "ok" || q.AccountLabel != "linux@example.org" {
		t.Fatal("CLI file account missing")
	}
	agyPlatformCredentials = func() []agyOSCredential {
		return []agyOSCredential{{Target: "gemini:antigravity", Blob: []byte(
			`{"token":{"access_token":"private-marker"},"id_token_email":"win@example.org","writer_id":"private-marker"}`)}}
	}
	q := s.collectAgyQuota(t.Context())
	if q.Status != "ok" || q.AccountLabel != "win@example.org" {
		t.Fatal("expected Windows credential to take precedence")
	}
	assertQuotaLabelJSON(t, q, "writer_id")
	desktop := parseAgyQuota(json.RawMessage(`{"userStatus":{"email":"desktop@example.org"}}`), nil)
	if desktop.AccountLabel != "desktop@example.org" {
		t.Fatal("desktop quota must use its own account")
	}
}

func TestQuotaAccountLabelFailClosed(t *testing.T) {
	for _, raw := range []string{
		`not json`, `{"access_token":"other@example.org"}`, `{"token":{"email":"other@example.org"}}`,
		`{"id_token_email":"Bearer other@example.org"}`, `{"email":"other@example.org\nsecret"}`,
		`{"id_token":"bad.%.data"}`, `{"id_token":"bad.e30.data"}`,
	} {
		if agyQuotaEmail([]byte(raw)) != "" || codexQuotaEmail(json.RawMessage(raw)) != "" {
			t.Fatal("invalid or unrelated credential field became a display label")
		}
	}
	var old AgentQuota
	if json.Unmarshal([]byte(`{"kind":"agy","status":"ok","plan":"Pro"}`), &old) != nil {
		t.Fatal("legacy quota rejected")
	}
	if data, err := json.Marshal(old); err != nil || bytes.Contains(data, []byte("account_label")) {
		t.Fatal("empty account label must be omitted")
	}
	old.AccountLabel = "one@example.org"
	cur := AgentQuota{Kind: "agy", Status: "error", AccountLabel: "two@example.org"}
	if got := mergeStaleAgentQuota(old, cur, time.Now()); got.Stale || got.AccountLabel != cur.AccountLabel {
		t.Fatal("stale quota reused across accounts")
	}
}

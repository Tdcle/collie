package collie

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Process-scoped pseudonyms invalidate the cache on credential rotation and
// restart. Neither account names, token digests nor paths leave the node.
var probeSalt = []byte(uuid4())

type driverScope struct {
	Account       string   `json:"account"`
	DriverVersion string   `json:"driver_version"`
	Permissions   []string `json:"permissions"`
}

func (s *Server) scopeFor(kind string) driverScope {
	var files []string
	var env []string
	switch kind {
	case "codex":
		files = []string{filepath.Join(s.codexHome(), "auth.json")}
		env = []string{"OPENAI_API_KEY", "CODEX_API_KEY"}
	case "claude":
		root := envOr("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude"))
		files = []string{filepath.Join(root, ".credentials.json"), filepath.Join(root, "settings.json")}
		env = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}
	case "pi":
		files = []string{filepath.Join(piAgentDir(s.home), "auth.json")}
	case "agy":
		files = []string{filepath.Join(s.home, ".gemini", "oauth_creds.json")}
		env = []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}
	}
	mac := hmac.New(sha256.New, probeSalt)
	known := false
	for _, p := range files {
		if data, e := os.ReadFile(p); e == nil && len(data) > 0 {
			mac.Write(data)
			known = true
		}
	}
	for _, k := range env {
		if v := os.Getenv(k); v != "" {
			mac.Write([]byte(k + "=" + v))
			known = true
		}
	}
	account := ""
	if known {
		account = hex.EncodeToString(mac.Sum(nil)[:12])
	}
	driver := kind + ":" + firstNonEmpty(engineDriverName(kind), "native") + ":v1"
	if st, e := os.Stat(findBin(kind, s.home)); e == nil {
		driver += fmt.Sprintf("/%x-%x", st.Size(), st.ModTime().UnixNano())
	}
	perms := []string{"full-access"}
	if kind == "codex" || kind == "agy" {
		perms = append(perms, "command-approval")
	}
	return driverScope{account, driver, perms}
}
func (d driverScope) key(machine string) string {
	return machine + "\x00" + d.Account + "\x00" + d.DriverVersion
}

func (m *ModelInfo) check(model, effort string) error {
	levels := m.DefaultEfforts
	if model != "" {
		found, verified := false, false
		combined := ""
		if effort != "" {
			combined = model + "-" + effort
		}
		for _, o := range m.Models {
			if o.Note != "当前默认" {
				verified = true
			}
			if o.ID == model || o.Label == model {
				found = true
				levels = o.Efforts
				break
			}
			if combined != "" && (o.ID == combined || o.Label == combined) {
				found = true
				levels = []string{effort}
				break
			}
		}
		if verified && !found {
			return fmt.Errorf("model %q is unavailable for %s on this account", model, m.Kind)
		}
	}
	if levels == nil {
		levels = m.Efforts
	}
	if effort != "" && len(levels) > 0 && !slices.Contains(levels, effort) {
		return fmt.Errorf("effort %q unsupported by %s %q", effort, m.Kind, model)
	}
	return nil
}

func (s *Server) verifyDispatch(ctx context.Context, d *dispatchIdentity, cwd, kind, model, effort string) error {
	if d == nil {
		return nil
	}
	if d.Cwd != cwd || d.Machine == "" {
		return fmt.Errorf("dispatch identity mismatch")
	}
	if model == "" && effort == "" {
		return nil
	}
	info := s.probeModels(ctx, kind, false)
	if !slices.Contains(info.Scope.Permissions, "full-access") {
		return fmt.Errorf("driver permission unavailable")
	}
	return info.check(model, effort)
}

func quotaUnknown(m MachineQuota, a AgentQuota) bool {
	at := a.UpdatedAt
	if at.IsZero() {
		at = m.UpdatedAt
	}
	return m.Cached || a.Stale || !at.IsZero() && (time.Since(at) > 5*time.Minute || time.Until(at) > time.Minute) ||
		(a.Status != "ok" && a.Status != "balance" && a.Status != "unauthed" && a.Status != "exhausted")
}

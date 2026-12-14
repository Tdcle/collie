package collie

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const machineModelCacheTTL = 10 * time.Minute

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
		cliDir := filepath.Join(s.home, ".gemini", "antigravity-cli")
		files = []string{
			filepath.Join(cliDir, "oauth_creds.json"),
			filepath.Join(cliDir, "auth.json"),
			filepath.Join(cliDir, "credentials.json"),
			filepath.Join(cliDir, "settings.json"),
			filepath.Join(cliDir, "config.json"),
			filepath.Join(s.home, ".gemini", "oauth_creds.json"),
		}
		env = []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "ANTIGRAVITY_API_KEY"}
	}
	mac := hmac.New(sha256.New, probeSalt)
	known := false
	for _, p := range files {
		if data, e := os.ReadFile(p); e == nil && len(data) > 0 {
			mac.Write(data)
			known = true
		}
	}
	if kind == "agy" && !known {
		cliDir := filepath.Join(s.home, ".gemini", "antigravity-cli")
		if entries, e := os.ReadDir(cliDir); e == nil && len(entries) > 0 {
			mac.Write([]byte("dir:" + cliDir))
			for _, ent := range entries {
				mac.Write([]byte(ent.Name()))
			}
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
	} else {
		// Fall back to a deterministic local-machine key so probing does not
		// permanently bypass the model cache when credentials live in an OS keychain.
		mac.Write([]byte("local-default:" + kind + ":" + s.home))
		account = "local-" + hex.EncodeToString(mac.Sum(nil)[:8])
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

func formatAvailableModels(avail []string) string {
	if len(avail) == 0 {
		return ""
	}
	if len(avail) > 12 {
		return fmt.Sprintf(" (available: %s, +%d more)", strings.Join(avail[:12], ", "), len(avail)-12)
	}
	return fmt.Sprintf(" (available: %s)", strings.Join(avail, ", "))
}

func (m *ModelInfo) resolve(model, effort string) (actualModel, actualEffort string, err error) {
	actualModel, actualEffort = model, effort
	levels := m.DefaultEfforts
	if model != "" {
		found, verified := false, false
		combined := ""
		if effort != "" {
			combined = model + "-" + effort
		}
		avail := make([]string, 0, len(m.Models))
		for _, o := range m.Models {
			if o.Note != "当前默认" {
				verified = true
			}
			if o.ID != "" {
				avail = append(avail, o.ID)
			}
			if o.ID == model || o.Label == model {
				found = true
				actualModel = firstNonEmpty(o.ID, model)
				levels = o.Efforts
				break
			}
			if combined != "" && (o.ID == combined || o.Label == combined) {
				found = true
				actualModel = firstNonEmpty(o.ID, combined)
				actualEffort = effort
				levels = []string{effort}
				break
			}
		}
		if !found && effort == "" {
			prefix := model + "-"
			medium := prefix + "medium"
			var firstMatch *ModelOpt
			for i := range m.Models {
				o := &m.Models[i]
				if o.ID == medium || o.Label == medium {
					found = true
					actualModel = firstNonEmpty(o.ID, medium)
					actualEffort = "medium"
					levels = nil
					break
				}
				if firstMatch == nil && (strings.HasPrefix(o.ID, prefix) || strings.HasPrefix(o.Label, prefix)) {
					firstMatch = o
				}
			}
			if !found && firstMatch != nil {
				found = true
				actualModel = firstNonEmpty(firstMatch.ID, firstMatch.Label)
				if strings.HasPrefix(firstMatch.ID, prefix) {
					actualEffort = strings.TrimPrefix(firstMatch.ID, prefix)
				} else {
					actualEffort = strings.TrimPrefix(firstMatch.Label, prefix)
				}
				levels = nil
			}
		}
		if verified && !found {
			return "", "", fmt.Errorf("model %q is unavailable for %s on this account%s", model, m.Kind, formatAvailableModels(avail))
		}
	}
	if levels == nil {
		levels = m.Efforts
	}
	if effort != "" && len(levels) > 0 && !slices.Contains(levels, effort) {
		return "", "", fmt.Errorf("effort %q unsupported by %s %q (supported: %s)", effort, m.Kind, actualModel, strings.Join(levels, ", "))
	}
	return actualModel, actualEffort, nil
}

func (m *ModelInfo) check(model, effort string) error {
	_, _, err := m.resolve(model, effort)
	return err
}

func (s *Server) resolveDispatch(ctx context.Context, d *dispatchIdentity, cwd, kind, model, effort string) (string, string, error) {
	if d == nil {
		return model, effort, nil
	}
	if d.Cwd != cwd || d.Machine == "" {
		return "", "", fmt.Errorf("dispatch identity mismatch")
	}
	if model == "" && effort == "" {
		return "", "", nil
	}
	info := s.probeModels(ctx, kind, false)
	if !slices.Contains(info.Scope.Permissions, "full-access") {
		return "", "", fmt.Errorf("driver permission unavailable")
	}
	return info.resolve(model, effort)
}

func (s *Server) verifyDispatch(ctx context.Context, d *dispatchIdentity, cwd, kind, model, effort string) error {
	_, _, err := s.resolveDispatch(ctx, d, cwd, kind, model, effort)
	return err
}

func (s *Server) machineModels(ctx context.Context, machineID, kind string, refresh bool) (*ModelInfo, error) {
	canon := firstNonEmpty(kinds[kind], kind)
	if canon == "" {
		return nil, fmt.Errorf("unknown agent kind %q", kind)
	}
	key := firstNonEmpty(machineID, "hub") + "\x00" + canon
	if !refresh {
		s.modelCacheMu.Lock()
		mk := s.modelCache[key]
		s.modelCacheMu.Unlock()
		if mk.info != nil && time.Since(mk.at) <= machineModelCacheTTL {
			return mk.info, nil
		}
	}
	var info *ModelInfo
	var err error
	if s.dispatchModels != nil {
		info, err = s.dispatchModels(ctx, machineID, canon)
	} else {
		local := machineID == ""
		if !local && s.fleet != nil {
			if m, e := s.fleet.machine(machineID); e == nil && m.Local {
				local = true
			}
		}
		if local {
			info = s.probeModels(ctx, canon, refresh)
		} else if s.fleet != nil {
			client, e := s.fleet.Client(machineID)
			if e != nil {
				return nil, e
			}
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			q := url.Values{"kind": {canon}}
			if refresh {
				q.Set("refresh", "1")
			}
			req, e := http.NewRequestWithContext(pctx, "GET", "http://node/api/models?"+q.Encode(), nil)
			if e != nil {
				return nil, e
			}
			resp, e := client.Do(req)
			if e != nil {
				return nil, e
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				return nil, fmt.Errorf("probe models on %s failed: HTTP %d", machineID, resp.StatusCode)
			}
			var decoded ModelInfo
			if e := json.NewDecoder(resp.Body).Decode(&decoded); e != nil {
				return nil, e
			}
			info = &decoded
		}
	}
	if info == nil {
		return nil, err
	}
	// A probe may return useful model data together with a transport or
	// decoding error. Keep that data so a follow-up dispatch can fail closed.
	s.cacheMachineModels(key, info)
	return info, err
}

func (s *Server) cacheMachineModels(key string, info *ModelInfo) {
	if info == nil || len(info.Models) == 0 {
		return
	}
	s.modelCacheMu.Lock()
	if s.modelCache == nil {
		s.modelCache = map[string]modelMark{}
	}
	for k, v := range s.modelCache {
		if time.Since(v.at) > machineModelCacheTTL {
			delete(s.modelCache, k)
		}
	}
	s.modelCache[key] = modelMark{at: time.Now(), info: info}
	s.modelCacheMu.Unlock()
}

// backfillACPModels populates both the machine model cache and the local probe
// cache when a live ACP session (e.g. RouterEngine or worker acpSession) reports
// its AvailableModels.
func (s *Server) backfillACPModels(machineID string, sess *acpSession) {
	if sess == nil {
		return
	}
	models := sess.availableModelOpts()
	if len(models) == 0 {
		return
	}
	info := &ModelInfo{Kind: "agy", Models: models, Efforts: []string{}, ProbedAt: time.Now().UnixMilli()}
	if s != nil {
		key := firstNonEmpty(machineID, "hub") + "\x00agy"
		s.cacheMachineModels(key, info)
		if machineID == "" || machineID == "hub" || (s.fleet != nil && func() bool { m, e := s.fleet.machine(machineID); return e == nil && m.Local }()) {
			cacheLiveACPModels(s.home, sess)
		}
	}
}

// cacheAvailableModelsFromOpenError captures ACP's available-model diagnostic
// when probing is unavailable but engine open did enumerate the model list.
func (s *Server) cacheAvailableModelsFromOpenError(machineID, kind string, err error) {
	if err == nil {
		return
	}
	const marker = "(available: "
	msg := err.Error()
	i := strings.Index(msg, marker)
	if i < 0 {
		return
	}
	msg = msg[i+len(marker):]
	if end := strings.IndexByte(msg, ')'); end >= 0 {
		msg = msg[:end]
	}
	var models []ModelOpt
	for _, id := range strings.Split(msg, ",") {
		id = strings.TrimSpace(id)
		if id == "" || strings.HasPrefix(id, "+") {
			continue
		}
		models = append(models, ModelOpt{ID: id})
	}
	if len(models) == 0 {
		return
	}
	canon := firstNonEmpty(kinds[kind], kind)
	key := firstNonEmpty(machineID, "hub") + "\x00" + canon
	s.cacheMachineModels(key, &ModelInfo{Kind: canon, Models: models})
}

func (s *Server) preflightWorkerModel(ctx context.Context, machineID, kind, model, effort string) (string, string, error) {
	if model == "" && effort == "" {
		return "", "", nil
	}
	info, err := s.machineModels(ctx, machineID, kind, false)
	if err != nil || info == nil {
		return model, effort, nil
	}
	actualModel, actualEffort, err := info.resolve(model, effort)
	if err != nil {
		return "", "", fmt.Errorf("machine %s: %w", firstNonEmpty(machineID, "hub"), err)
	}
	return actualModel, actualEffort, nil
}

func quotaUnknown(m MachineQuota, a AgentQuota) bool {
	at := a.UpdatedAt
	if at.IsZero() {
		at = m.UpdatedAt
	}
	return m.Cached || a.Stale || !at.IsZero() && (time.Since(at) > 5*time.Minute || time.Until(at) > time.Minute) ||
		(a.Status != "ok" && a.Status != "balance" && a.Status != "unauthed" && a.Status != "exhausted")
}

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
	case "agy":
		// Configuration can change the catalog, but cannot authorize a probe.
		cliDir := filepath.Join(s.home, ".gemini", "antigravity-cli")
		files = []string{
			filepath.Join(cliDir, "settings.json"),
			filepath.Join(cliDir, "config.json"),
			filepath.Join(s.home, ".gemini", "oauth_creds.json"),
		}
	}
	mac := hmac.New(sha256.New, probeSalt)
	known := false
	for _, p := range files {
		if data, e := os.ReadFile(p); e == nil && len(data) > 0 {
			mac.Write(data)
			known = true
		}
	}
	if kind == "agy" {
		if key := agyCredentialKey(s.home); key != "" {
			mac.Write([]byte(key))
			known = true
		} else if !known {
			cliDir := filepath.Join(s.home, ".gemini", "antigravity-cli")
			if entries, e := os.ReadDir(cliDir); e == nil && len(entries) > 0 {
				mac.Write([]byte("dir:" + cliDir))
				for _, ent := range entries {
					mac.Write([]byte(ent.Name()))
				}
				known = true
			}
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
	if st, e := os.Stat(s.fleet.findBin(kind, s.home)); e == nil {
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
	now := time.Now()
	s.modelCacheMu.Lock()
	mk := s.modelCache[key]
	if !refresh && mk.info != nil && !mk.expired(now) {
		s.modelCacheMu.Unlock()
		return mk.info, nil
	}
	if !refresh && mk.info != nil && len(mk.info.Models) > 0 && now.Sub(mk.at) <= modelCacheMaxStale {
		startRefresh := !mk.refreshing
		if startRefresh {
			if s.modelCache == nil {
				s.modelCache = map[string]modelMark{}
			}
			mk.refreshing = true
			s.modelCache[key] = mk
		}
		s.modelCacheMu.Unlock()
		if startRefresh {
			go func() {
				bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				info, _ := s.fetchMachineModels(bgCtx, machineID, canon, false)
				if info != nil && len(info.Models) > 0 {
					s.cacheMachineModels(key, info)
					return
				}
				s.modelCacheMu.Lock()
				if cur := s.modelCache[key]; cur.info != nil && cur.at.Equal(mk.at) {
					cur.expires = time.Now().Add(modelCacheRetryCooldown)
					cur.refreshing = false
					s.modelCache[key] = cur
				} else if cur.refreshing {
					cur.refreshing = false
					s.modelCache[key] = cur
				}
				s.modelCacheMu.Unlock()
			}()
		}
		return mk.info, nil
	}
	s.modelCacheMu.Unlock()

	info, err := s.fetchMachineModels(ctx, machineID, canon, refresh)
	if info != nil && len(info.Models) > 0 {
		// A probe may return useful model data together with a transport or
		// decoding error. Keep that data so a follow-up dispatch can fail closed.
		s.cacheMachineModels(key, info)
		return info, err
	}
	if !refresh && mk.info != nil && len(mk.info.Models) > 0 {
		s.modelCacheMu.Lock()
		if cur := s.modelCache[key]; cur.info == nil || cur.at.Equal(mk.at) {
			if s.modelCache == nil {
				s.modelCache = map[string]modelMark{}
			}
			s.modelCache[key] = modelMark{at: mk.at, expires: time.Now().Add(modelCacheRetryCooldown), refreshing: false, info: mk.info}
		} else if cur.refreshing {
			cur.refreshing = false
			s.modelCache[key] = cur
		}
		s.modelCacheMu.Unlock()
		return mk.info, nil
	}
	if info != nil {
		s.cacheMachineModels(key, info)
	}
	return info, err
}

func (s *Server) fetchMachineModels(ctx context.Context, machineID, canon string, refresh bool) (*ModelInfo, error) {
	if s.dispatchModels != nil {
		return s.dispatchModels(ctx, machineID, canon)
	}
	local := machineID == ""
	if !local && s.fleet != nil {
		if m, e := s.fleet.machine(machineID); e == nil && m.Local {
			local = true
		}
	}
	if local {
		return s.probeModels(ctx, canon, refresh), nil
	}
	if s.fleet == nil {
		return nil, nil
	}
	client, e := s.fleet.Client(machineID)
	if e != nil {
		return nil, e
	}
	timeout := 12 * time.Second
	if canon == "agy" {
		timeout = 25 * time.Second
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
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
	return &decoded, nil
}

func (s *Server) cacheMachineModels(key string, info *ModelInfo) {
	if info == nil || len(info.Models) == 0 {
		return
	}
	now := time.Now()
	s.modelCacheMu.Lock()
	if s.modelCache == nil {
		s.modelCache = map[string]modelMark{}
	}
	for k, v := range s.modelCache {
		if k != key && v.expired(now) && now.Sub(v.at) > modelCacheMaxStale {
			delete(s.modelCache, k)
		}
	}
	s.modelCache[key] = modelMark{at: now, expires: now.Add(machineModelCacheTTL), refreshing: false, info: info}
	s.modelCacheMu.Unlock()
}

// invalidateMachineModels evicts the Hub's cached /api/models entry for
// (machineID, kind) and, when targeting the Hub host itself, also clears the
// local model and binary lookup caches.
func (s *Server) invalidateMachineModels(machineID, kind string) {
	if s == nil {
		return
	}
	norm := normalizeRoutedMachine(machineID)
	canon := firstNonEmpty(kinds[kind], strings.ToLower(strings.TrimSpace(kind)))
	if canon == "" {
		return
	}
	key := firstNonEmpty(norm, "hub") + "\x00" + canon
	s.modelCacheMu.Lock()
	delete(s.modelCache, key)
	if norm == "" {
		delete(s.modelCache, "local\x00"+canon)
		delete(s.modelCache, "\x00"+canon)
	}
	s.modelCacheMu.Unlock()

	isLocal := norm == ""
	if !isLocal && s.fleet != nil {
		if m, err := s.fleet.machine(norm); err == nil && m.Local {
			isLocal = true
		}
	}
	if isLocal {
		s.invalidateLocalModelCache(canon)
	}
}

// backfillACPModels populates both the machine model cache and the local probe
// cache when a live ACP session (e.g. RouterEngine or worker Ready event)
// reports its AvailableModels.
func (s *Server) backfillACPModels(machineID string, models []ModelOpt, defaultModel string) {
	if len(models) == 0 {
		return
	}
	info := &ModelInfo{Kind: "agy", Models: models, Default: defaultModel, ProbedAt: time.Now().UnixMilli()}
	if s != nil {
		key := firstNonEmpty(machineID, "hub") + "\x00agy"
		s.cacheMachineModels(key, info)
		if machineID == "" || machineID == "hub" || (s.fleet != nil && func() bool { m, e := s.fleet.machine(machineID); return e == nil && m.Local }()) {
			cacheLiveACPModelOpts(s.fleet, s.home, models, defaultModel, "")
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
	return s.preflightWorkerModelWithClamp(ctx, machineID, kind, model, effort, false)
}

func (s *Server) preflightWorkerModelWithClamp(ctx context.Context, machineID, kind, model, effort string, clampEffort bool) (string, string, error) {
	if model == "" && effort == "" {
		return "", "", nil
	}
	info, err := s.machineModels(ctx, machineID, kind, false)
	if err != nil || info == nil {
		return model, effectiveEffort(kind, model, effort), nil
	}
	eff := effort
	if clampEffort && eff != "" {
		eff = clampModelEffort(kind, model, eff, info)
	}
	actualModel, actualEffort, err := info.resolve(model, eff)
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

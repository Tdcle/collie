package collie

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Which models (and thinking efforts) each agent can run here, so the human can
// pick from a list instead of typing launch flags. Each agent is asked in its
// own way: Claude Code's settings (a gateway lists its models and what they
// support), Codex's app-server model/list, `agy models`.

type ModelOpt struct {
	ID      string   `json:"id"`
	Label   string   `json:"label,omitempty"`
	Note    string   `json:"note,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
}

type ModelInfo struct {
	Scope          *driverScope `json:"scope,omitempty"`
	ProbedAt       int64        `json:"probed_at,omitempty"`
	Kind           string       `json:"kind"`
	Models         []ModelOpt   `json:"models"`
	Efforts        []string     `json:"efforts"`
	Default        string       `json:"default,omitempty"` // what the agent uses when nothing is chosen
	DefaultEffort  string       `json:"default_effort,omitempty"`
	DefaultEfforts []string     `json:"default_efforts,omitempty"` // verified levels for the implicit model only
}

var (
	allEfforts           = []string{"low", "medium", "high", "xhigh", "max"}
	effortDowngradeOrder = map[string][]string{
		"ultra":  {"max", "xhigh", "high", "medium", "low", "minimal"},
		"max":    {"xhigh", "high", "medium", "low", "minimal"},
		"xhigh":  {"high", "medium", "low", "minimal"},
		"high":   {"medium", "low", "minimal"},
		"medium": {"low", "minimal"},
		"low":    {"minimal"},
	}
)

func splitAgyModelEffort(model string) (base, effort string, ok bool) {
	m := strings.TrimSpace(model)
	low := strings.ToLower(m)
	for _, e := range allEfforts {
		suf := "-" + e
		if len(low) > len(suf) && strings.HasSuffix(low, suf) {
			return m[:len(m)-len(suf)], e, true
		}
	}
	return m, "", false
}

func orderedAgyEfforts(set map[string]bool) []string {
	var out []string
	for _, e := range allEfforts {
		if set[e] {
			out = append(out, e)
		}
	}
	return out
}

func agyRejectsEffort(model string) bool {
	if _, _, ok := splitAgyModelEffort(model); ok {
		return true
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(model)), "orchestrator")
}

func agyFamilyEfforts(models []ModelOpt, target string) []string {
	base := strings.TrimSpace(target)
	if b, _, ok := splitAgyModelEffort(base); ok {
		base = b
	}
	fam := map[string]bool{}
	for _, m := range models {
		if b, eff, ok := splitAgyModelEffort(m.ID); ok && strings.EqualFold(b, base) {
			fam[eff] = true
		}
	}
	return orderedAgyEfforts(fam)
}

func effectiveEffort(kind, model, effort string) string {
	effort = strings.TrimSpace(effort)
	if effort == "" || strings.EqualFold(effort, "default") {
		return ""
	}
	if kinds[kind] == "agy" && agyRejectsEffort(model) {
		return ""
	}
	return effort
}

// alignEffortToChoices matches rawEffort against an explicit allow-list of
// thinking effort levels, stepping down along effortDowngradeOrder when a
// higher tier is not supported by the target model.
func alignEffortToChoices(choices []string, rawEffort string) string {
	rawEffort = strings.TrimSpace(rawEffort)
	if rawEffort == "" || strings.EqualFold(rawEffort, "default") || len(choices) == 0 {
		return ""
	}
	low := strings.ToLower(rawEffort)
	for _, c := range choices {
		c = strings.TrimSpace(c)
		if c != "" && strings.EqualFold(c, low) {
			return c
		}
	}
	for _, cand := range effortDowngradeOrder[low] {
		for _, c := range choices {
			c = strings.TrimSpace(c)
			if c != "" && strings.EqualFold(c, cand) {
				return c
			}
		}
	}
	return ""
}

func findModelOpt(models []ModelOpt, want string) *ModelOpt {
	want = strings.TrimSpace(want)
	if want == "" {
		return nil
	}
	for i := range models {
		if strings.EqualFold(strings.TrimSpace(models[i].ID), want) {
			return &models[i]
		}
	}
	for i := range models {
		if lbl := strings.TrimSpace(models[i].Label); lbl != "" && strings.EqualFold(lbl, want) {
			return &models[i]
		}
	}
	return nil
}

func modelInfoEmpty(info *ModelInfo) bool {
	return info == nil || (len(info.Models) == 0 && len(info.Efforts) == 0 && len(info.DefaultEfforts) == 0)
}

// modelAllowedEfforts resolves the declared thinking effort allow-list for a
// (model, info) pair:
//   - (non-empty, true): target restricts efforts to the returned allow-list
//   - (empty, true):     target explicitly does not support independent effort
//   - (nil, false):      no capability restriction declared (or probe was empty)
func modelAllowedEfforts(model string, info *ModelInfo) (choices []string, declared bool) {
	if modelInfoEmpty(info) {
		return nil, false
	}
	explicitModel := strings.TrimSpace(model)
	if explicitModel == "" && len(info.DefaultEfforts) > 0 {
		return info.DefaultEfforts, true
	}

	lookup := explicitModel
	if lookup == "" {
		lookup = strings.TrimSpace(info.Default)
	}
	matched := findModelOpt(info.Models, lookup)
	if matched != nil && matched.Efforts != nil && (explicitModel != "" || len(matched.Efforts) > 0) {
		return matched.Efforts, true
	}

	if explicitModel == "" && kinds[info.Kind] == "agy" && lookup != "" && len(info.Efforts) == 0 {
		if fam := agyFamilyEfforts(info.Models, lookup); len(fam) > 0 {
			return fam, true
		}
	}
	if kinds[info.Kind] == "agy" && lookup != "" && !agyRejectsEffort(lookup) {
		if explicitModel != "" && matched == nil {
			if fam := agyFamilyEfforts(info.Models, explicitModel); len(fam) > 0 {
				return fam, true
			}
			if len(info.Models) > 0 {
				return nil, false
			}
		}
	}

	if explicitModel == "" && info.DefaultEfforts != nil && len(info.Efforts) == 0 {
		if kinds[info.Kind] == "agy" && lookup != "" && !agyRejectsEffort(lookup) {
			if fam := agyFamilyEfforts(info.Models, lookup); len(fam) > 0 {
				return fam, true
			}
		}
		return []string{}, true
	}

	if info.Efforts != nil {
		if len(info.Efforts) > 0 {
			return info.Efforts, true
		}
		// Empty probe protection: populated catalog required to treat [] as explicit opt-out.
		if len(info.Models) == 0 {
			return nil, false
		}
		if explicitModel == "" {
			if kinds[info.Kind] == "agy" && lookup != "" && !agyRejectsEffort(lookup) {
				if fam := agyFamilyEfforts(info.Models, lookup); len(fam) > 0 {
					return fam, true
				}
			}
			return []string{}, true
		}
		if matched != nil {
			return []string{}, true
		}
		for _, m := range info.Models {
			if len(m.Efforts) > 0 {
				return nil, false
			}
		}
		return []string{}, true
	}

	if explicitModel == "" && matched != nil && matched.Efforts != nil {
		if kinds[info.Kind] == "agy" && lookup != "" && !agyRejectsEffort(lookup) {
			if fam := agyFamilyEfforts(info.Models, lookup); len(fam) > 0 {
				return fam, true
			}
		}
		return []string{}, true
	}

	return nil, false
}

func clampModelEffort(kind, model, effort string, info *ModelInfo) string {
	e := effectiveEffort(kind, model, effort)
	if e == "" {
		return ""
	}
	if choices, declared := modelAllowedEfforts(model, info); declared {
		if len(choices) == 0 {
			return ""
		}
		return alignEffortToChoices(choices, e)
	}
	return e
}

func modelArgsWithInfo(kind, model, effort string, info *ModelInfo) []string {
	return modelArgs(kind, model, clampModelEffort(kind, model, effort, info))
}

func (s *Server) cachedModelInfo(machine, kind string) *ModelInfo {
	if s == nil {
		return nil
	}
	canon := firstNonEmpty(kinds[kind], strings.ToLower(strings.TrimSpace(kind)))
	if canon == "" {
		return nil
	}
	norm := normalizeRoutedMachine(machine)
	key := firstNonEmpty(norm, "hub") + "\x00" + canon
	s.modelCacheMu.Lock()
	info := s.modelCache[key].info
	s.modelCacheMu.Unlock()
	if !modelInfoEmpty(info) {
		return info
	}
	isLocal := norm == ""
	if !isLocal && s.fleet != nil {
		if m, err := s.fleet.machine(norm); err == nil && m.Local {
			isLocal = true
		}
	}
	if !isLocal {
		return nil
	}
	scopeKey := s.scopeFor(canon).key(s.home)
	modelCache.Lock()
	localInfo := modelCache.m[scopeKey].info
	modelCache.Unlock()
	if !modelInfoEmpty(localInfo) {
		return localInfo
	}
	return nil
}

func (s *Server) clampEffortFor(machine, kind, model, effort string) string {
	if strings.TrimSpace(effort) == "" {
		return ""
	}
	return clampModelEffort(kind, model, effort, s.cachedModelInfo(machine, kind))
}

// modelArgs are the launch flags for a model and effort ("" = the agent's own default).
func modelArgs(kind, model, effort string) []string {
	effort = effectiveEffort(kind, model, effort)
	var a []string
	switch kinds[kind] {
	case "codex":
		if model != "" {
			a = append(a, "-m", model)
		}
		if effort != "" {
			a = append(a, "-c", "model_reasoning_effort="+strconvQuote(effort))
		}
	case "claude", "agy":
		if model != "" {
			a = append(a, "--model", model)
		}
		if effort != "" {
			a = append(a, "--effort", effort)
		}
	}
	return a
}

// bypassArgs: the launch flag that turns off an agent's permission prompts.
func bypassArgs(kind string) []string {
	switch kinds[kind] {
	case "claude", "agy":
		return []string{"--dangerously-skip-permissions"}
	case "codex":
		return []string{"--dangerously-bypass-approvals-and-sandbox"}
	}
	return nil
}

func withBypass(args []string, kind string) []string {
	for _, f := range bypassArgs(kind) {
		if !contains(args, f) {
			args = append(args, f)
		}
	}
	return args
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

const (
	modelCacheTTL           = 10 * time.Minute
	modelCacheRetryCooldown = 60 * time.Second
	modelCacheMaxStale      = time.Hour
	agyModelProbeTimeout    = 25 * time.Second
	defaultModelProbeTimeout = 10 * time.Second
)

var modelCache = struct {
	sync.Mutex
	m map[string]modelMark
}{m: map[string]modelMark{}}

type modelMark struct {
	at         time.Time
	expires    time.Time
	refreshing bool
	info       *ModelInfo
}

func (m modelMark) expired(now time.Time) bool {
	if !m.expires.IsZero() {
		return !now.Before(m.expires)
	}
	return now.Sub(m.at) > modelCacheTTL
}

func (s *Server) listModels(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("kind")
	if q == "agy" { // the web app's short name
		q = "antigravity"
	}
	kind := kinds[q]
	if kind == "" {
		writeJSON(w, 400, map[string]any{"error": "unknown agent kind"})
		return
	}
	refresh := r.URL.Query().Get("refresh") != ""
	var info *ModelInfo
	if s.node {
		info = s.probeModels(r.Context(), kind, refresh)
	} else {
		machine := normalizeRoutedMachine(r.URL.Query().Get("machine"))
		var err error
		info, err = s.machineModels(r.Context(), machine, kind, refresh)
		if err != nil && info == nil {
			var me *MachineError
			if errors.As(err, &me) && me.Code == "machine_offline" {
				writeJSON(w, 503, map[string]any{"error": "这台电脑现在不在线（" + machine + "）"})
				return
			}
			fail(w, err)
			return
		}
		if info == nil {
			info = &ModelInfo{Kind: kind, Models: []ModelOpt{}, Efforts: []string{}}
		}
	}
	out := *info
	if out.Models == nil {
		out.Models = []ModelOpt{}
	}
	if out.Efforts == nil {
		out.Efforts = []string{}
	}
	if r.URL.Query().Get("identity") != "1" {
		out.Scope = nil
		out.ProbedAt = 0
	}
	writeJSON(w, 200, out)
}

func (s *Server) warmMachineModelsAsync(machineID string, agents []string) {
	if s == nil {
		return
	}
	defaultKinds := []string{"codex", "agy", "claude"}
	var target []string
	if agents == nil {
		target = defaultKinds
	} else {
		allowed := make(map[string]bool, len(agents))
		for _, a := range agents {
			if canon := kinds[strings.ToLower(strings.TrimSpace(a))]; canon != "" {
				allowed[canon] = true
			}
		}
		for _, k := range defaultKinds {
			if allowed[k] {
				target = append(target, k)
			}
		}
	}
	if len(target) == 0 {
		return
	}
	go func() {
		var wg sync.WaitGroup
		for _, k := range target {
			key := firstNonEmpty(machineID, "hub") + "\x00" + k
			s.modelCacheMu.Lock()
			mk := s.modelCache[key]
			fresh := mk.info != nil && !mk.expired(time.Now())
			s.modelCacheMu.Unlock()
			if fresh {
				continue
			}
			wg.Add(1)
			go func(kind string) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_, _ = s.machineModels(ctx, machineID, kind, false)
			}(k)
		}
		wg.Wait()
	}()
}

// liveAgyModels returns model info from an active local agy ACP session when
// available, avoiding a slow `agy models` subprocess probe.
func (s *Server) liveAgyModels() (models []ModelOpt, defaultModel, defaultEffort string) {
	if s == nil || s.engines == nil {
		return nil, "", ""
	}
	s.engines.mu.Lock()
	handles := make([]*EngineHandle, 0, len(s.engines.active))
	for _, h := range s.engines.active {
		if h != nil {
			handles = append(handles, h)
		}
	}
	s.engines.mu.Unlock()
	for _, h := range handles {
		d, ok := h.driver.(*AgyAcpDriver)
		if !ok || d == nil {
			continue
		}
		d.mu.Lock()
		closed := d.closed || d.closing
		avail := d.availableModels
		run := d.run
		d.mu.Unlock()
		if closed || len(avail) == 0 {
			continue
		}
		cp := make([]ModelOpt, len(avail))
		copy(cp, avail)
		return cp, run.Model, run.ReasoningEffort
	}
	return nil, "", ""
}

func (s *Server) probeModels(parent context.Context, kind string, refresh bool) *ModelInfo {
	scope := s.scopeFor(kind)
	key := scope.key(s.home)
	now := time.Now()
	modelCache.Lock()
	prev := modelCache.m[key]
	if scope.Account != "" && prev.info != nil && !prev.expired(now) && !refresh {
		modelCache.Unlock()
		return prev.info
	}
	if scope.Account != "" && prev.info != nil && len(prev.info.Models) > 0 && now.Sub(prev.at) <= modelCacheMaxStale && !refresh {
		startRefresh := !prev.refreshing
		if startRefresh {
			prev.refreshing = true
			modelCache.m[key] = prev
		}
		modelCache.Unlock()
		if startRefresh {
			go func() {
				s.probeModelsLive(context.Background(), kind, scope, key, prev, false)
			}()
		}
		return prev.info
	}
	modelCache.Unlock()
	return s.probeModelsLive(parent, kind, scope, key, prev, refresh)
}

func (s *Server) probeModelsLive(parent context.Context, kind string, scope driverScope, key string, prev modelMark, refresh bool) *ModelInfo {
	updated := false
	defer func() {
		if updated {
			return
		}
		modelCache.Lock()
		if cur, ok := modelCache.m[key]; ok && cur.refreshing {
			cur.refreshing = false
			modelCache.m[key] = cur
		}
		modelCache.Unlock()
	}()
	info := &ModelInfo{Kind: kind}
	reusedLive := false
	if kind == "agy" && !refresh {
		if models, defModel, defEffort := s.liveAgyModels(); len(models) > 0 {
			info.Models = models
			info.Default = defModel
			info.DefaultEffort = defEffort
			reusedLive = true
		}
	}
	if !reusedLive {
		timeout := defaultModelProbeTimeout
		if kind == "agy" {
			timeout = agyModelProbeTimeout
		}
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		switch kind {
		case "claude":
			s.claudeModels(ctx, info)
		case "codex":
			s.codexModels(ctx, info)
		case "agy":
			s.agyModels(ctx, info)
		}
		if kind == "agy" && len(info.Models) == 0 {
			if models, defModel, defEffort := s.liveAgyModels(); len(models) > 0 {
				info.Models = models
				info.Default = defModel
				info.DefaultEffort = defEffort
			}
		}
	}
	if info.Models == nil {
		info.Models = []ModelOpt{}
	}
	now := time.Now()
	info.Scope = &scope
	info.ProbedAt = now.UnixMilli()

	// Fallback to the previous non-empty cached catalog if the live probe failed
	// or returned empty, with a short retry cooldown to avoid hammering `agy models`.
	if len(info.Models) == 0 && prev.info != nil && len(prev.info.Models) > 0 {
		if scope.Account != "" {
			modelCache.Lock()
			if cur := modelCache.m[key]; cur.info == nil || cur.at.Equal(prev.at) {
				modelCache.m[key] = modelMark{at: prev.at, expires: now.Add(modelCacheRetryCooldown), refreshing: false, info: prev.info}
			} else if cur.refreshing {
				cur.refreshing = false
				modelCache.m[key] = cur
			}
			modelCache.Unlock()
			updated = true
		}
		return prev.info
	}

	mk := modelMark{at: now, expires: now.Add(modelCacheTTL), refreshing: false, info: info}
	modelCache.Lock()
	for k, v := range modelCache.m {
		if k != key && v.expired(now) && now.Sub(v.at) > modelCacheMaxStale {
			delete(modelCache.m, k)
		}
	}
	if scope.Account != "" && len(info.Models) > 0 {
		modelCache.m[key] = mk
	} else if cur, ok := modelCache.m[key]; ok && cur.refreshing {
		cur.refreshing = false
		modelCache.m[key] = cur
	}
	modelCache.Unlock()
	updated = true
	return mk.info
}

// cacheLiveACPModels backfills the local agy model cache from a live ACP
// session's AvailableModels list so subsequent probes/preflights hit cache
// immediately without spawning a subprocess.
func cacheLiveACPModels(home string, sess *acpSession) {
	if sess == nil {
		return
	}
	defaultModel := sess.currentConfigValue("model")
	if defaultModel == "" {
		defaultModel = strings.TrimSpace(sess.Models.CurrentModelID)
	}
	defaultEffort := sess.currentConfigValue("thought_level")
	cacheLiveACPModelOpts(nil, home, sess.availableModelOpts(), defaultModel, defaultEffort)
}

func cacheLiveACPModelOpts(fleet *Fleet, home string, models []ModelOpt, defaultModel, defaultEffort string) {
	if len(models) == 0 {
		return
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return
	}
	srv := &Server{home: home, fleet: fleet}
	scope := srv.scopeFor("agy")
	key := scope.key(home)
	now := time.Now()
	info := &ModelInfo{
		Scope:         &scope,
		ProbedAt:      now.UnixMilli(),
		Kind:          "agy",
		Models:        models,
		Default:       defaultModel,
		DefaultEffort: defaultEffort,
	}
	modelCache.Lock()
	modelCache.m[key] = modelMark{at: now, expires: now.Add(modelCacheTTL), info: info}
	modelCache.Unlock()
}

// claudeSettings is the part of Claude Code's settings.json that matters here.
type claudeSettings struct {
	Model  string            `json:"model"`
	Effort string            `json:"effortLevel"`
	Env    map[string]string `json:"env"`
}

func (s *Server) readClaudeSettings() claudeSettings {
	var c claudeSettings
	root := envOr("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude"))
	if b, err := os.ReadFile(filepath.Join(root, "settings.json")); err == nil {
		json.Unmarshal(b, &c)
	}
	return c
}

// claudeEnv is a variable from Claude's settings, else the process environment.
func (c claudeSettings) env(k string) string {
	if v := c.Env[k]; v != "" {
		return v
	}
	return os.Getenv(k)
}

func (s *Server) claudeModels(ctx context.Context, info *ModelInfo) {
	cfg := s.readClaudeSettings()
	info.Default, info.DefaultEffort = cfg.Model, cfg.Effort
	seen := map[string]bool{}
	add := func(o ModelOpt) {
		if o.ID != "" && !seen[o.ID] {
			seen[o.ID] = true
			info.Models = append(info.Models, o)
		}
	}
	// Aliases first, showing what each points to when a gateway remaps them.
	for _, a := range []struct{ id, env string }{{"opus", "ANTHROPIC_DEFAULT_OPUS_MODEL"}, {"sonnet", "ANTHROPIC_DEFAULT_SONNET_MODEL"}, {"haiku", "ANTHROPIC_DEFAULT_HAIKU_MODEL"}} {
		add(ModelOpt{ID: a.id, Label: strings.Title(a.id), Note: cfg.env(a.env)})
	}
	// A gateway declares its models and what they support:
	// "model=effort,xhigh_effort,max_effort;other=effort".
	var gw []ModelOpt
	for _, part := range strings.Split(cfg.env("CLAUDE_CODE_MODEL_CAPABILITIES"), ";") {
		id, caps, _ := strings.Cut(strings.TrimSpace(part), "=")
		if id == "" {
			continue
		}
		o := ModelOpt{ID: id, Efforts: []string{}}
		for _, c := range strings.Split(caps, ",") {
			switch strings.TrimSpace(c) {
			case "effort":
				o.Efforts = append(o.Efforts, "low", "medium", "high")
			case "xhigh_effort":
				o.Efforts = append(o.Efforts, "xhigh")
			case "max_effort":
				o.Efforts = append(o.Efforts, "max")
			}
		}
		gw = append(gw, o)
	}
	sort.SliceStable(gw, func(i, j int) bool { return gw[i].ID < gw[j].ID })
	for _, o := range gw {
		add(o)
	}
	add(ModelOpt{ID: cfg.Model})
	native := claudeModelList(ctx, s.fleet.findBin("claude", s.home))
	levels := make(map[string][]string)
	for _, m := range native {
		if m.ID == "default" {
			info.DefaultEfforts = m.Efforts
			continue
		}
		add(m)
		levels[m.ID] = m.Efforts
	}
	// An explicit gateway declaration also governs aliases mapped to that ID.
	for _, m := range gw {
		levels[m.ID] = m.Efforts
	}
	for i, m := range info.Models {
		group, ok := levels[m.ID]
		if mapped, declared := levels[m.Note]; declared && m.Note != "" {
			group, ok = mapped, true
		}
		if ok {
			info.Models[i].Efforts = group
			if m.ID == info.Default {
				info.DefaultEfforts = group
			}
		}
	}
}

// Claude Code's SDK initialization advertises the models and effort levels
// available to this account. It needs no user prompt or inference request.
func claudeModelList(ctx context.Context, bin string) []ModelOpt {
	if bin == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, bin, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--no-session-persistence", "--strict-mcp-config")
	hideCmd(cmd)
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(`{"type":"control_request","request_id":"collie-models","request":{"subtype":"initialize"}}` + "\n")
	out, _ := cmd.Output()
	for _, line := range strings.Split(string(out), "\n") {
		var msg struct {
			Type     string
			Response struct {
				ID       string `json:"request_id"`
				Response struct {
					Models []struct {
						Value, DisplayName    string
						SupportsEffort        *bool
						SupportedEffortLevels []string
					}
				}
			}
		}
		if json.Unmarshal([]byte(line), &msg) != nil || msg.Type != "control_response" || msg.Response.ID != "collie-models" {
			continue
		}
		var list []ModelOpt
		for _, m := range msg.Response.Response.Models {
			if m.SupportsEffort != nil && !*m.SupportsEffort {
				m.SupportedEffortLevels = []string{}
			}
			list = append(list, ModelOpt{ID: m.Value, Label: m.DisplayName, Efforts: m.SupportedEffortLevels})
		}
		return list
	}
	return nil
}

func (s *Server) codexConfigDefaults() (model, effort string) {
	// The configured default (config.toml's top-level model / model_reasoning_effort).
	if b, err := os.ReadFile(filepath.Join(s.codexHome(), "config.toml")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "[") {
				break
			}
			k, v, ok := strings.Cut(l, "=")
			if !ok {
				continue
			}
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			switch strings.TrimSpace(k) {
			case "model":
				model = v
			case "model_reasoning_effort":
				effort = v
			}
		}
	}
	return model, effort
}

func (s *Server) codexModels(ctx context.Context, info *ModelInfo) {
	info.Default, info.DefaultEffort = s.codexConfigDefaults()
	bin := s.fleet.findBin("codex", s.home)
	if bin != "" {
		codexModelList(ctx, bin, info)
	}
	if info.Default != "" {
		found := false
		for _, m := range info.Models {
			found = found || m.ID == info.Default
		}
		if !found {
			info.Models = append([]ModelOpt{{ID: info.Default, Note: "当前默认"}}, info.Models...)
		}
	}
	for _, m := range info.Models {
		if m.ID == info.Default {
			info.DefaultEfforts = m.Efforts
			break
		}
	}
}

// codexModelList asks a short-lived `codex app-server` (stdio, JSON lines).
func codexModelList(ctx context.Context, bin string, info *ModelInfo) {
	cmd := exec.CommandContext(ctx, bin, "app-server")
	hideCmd(cmd)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if cmd.Start() != nil {
		return
	}
	defer func() { in.Close(); cmd.Process.Kill(); cmd.Wait() }()
	send := func(v any) { in.Write(append(jsonNoEscape(v), '\n')) }
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	wait := func(id int) json.RawMessage {
		for sc.Scan() {
			var m struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
			}
			if json.Unmarshal(sc.Bytes(), &m) == nil && m.ID != nil && *m.ID == id && m.Method == "" {
				return m.Result
			}
		}
		return nil
	}
	send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"clientInfo": map[string]any{"name": "collie", "version": "1"}}})
	if wait(1) == nil {
		return
	}
	send(map[string]any{"method": "initialized", "params": map[string]any{}})
	params := map[string]any{}
	for id := 2; ; id++ {
		send(map[string]any{"id": id, "method": "model/list", "params": params})
		var res struct {
			NextCursor string `json:"nextCursor"`
			Data       []struct {
				ID            string `json:"id"`
				Model         string `json:"model"`
				Display       string `json:"displayName"`
				Desc          string `json:"description"`
				Hidden        bool   `json:"hidden"`
				IsDefault     bool   `json:"isDefault"`
				DefaultEffort string `json:"defaultReasoningEffort"`
				Efforts       []struct {
					Effort string `json:"reasoningEffort"`
				} `json:"supportedReasoningEfforts"`
			} `json:"data"`
		}
		if json.Unmarshal(wait(id), &res) != nil {
			return
		}
		for _, d := range res.Data {
			if d.Hidden {
				continue
			}
			id := d.Model
			if id == "" {
				id = d.ID
			}
			o := ModelOpt{ID: id, Label: d.Display, Note: d.Desc, Efforts: []string{}}
			for _, e := range d.Efforts {
				o.Efforts = append(o.Efforts, e.Effort)
			}
			info.Models = append(info.Models, o)
			if info.Default == "" && d.IsDefault {
				info.Default = id
			}
			if info.Default == id && info.DefaultEffort == "" {
				info.DefaultEffort = d.DefaultEffort
			}
		}
		if res.NextCursor == "" || params["cursor"] == res.NextCursor {
			return
		}
		params["cursor"] = res.NextCursor
	}
}

var agyModelRe = regexp.MustCompile(`^(\S+)\t(.+)$`)

func agyModelsCommand(ctx context.Context, bin string) *exec.Cmd {
	cmd := agyQuotaCommand(ctx, bin, "models")
	applySystemProxyEnv(cmd)
	return cmd
}

func (s *Server) agyModels(ctx context.Context, info *ModelInfo) {
	bin := s.fleet.findBin("agy", s.home)
	if bin == "" {
		return
	}
	out, err := s.runAgyProbe(ctx, bin, "models")
	if err != nil {
		return
	}
	for _, l := range strings.Split(string(out), "\n") {
		if m := agyModelRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			info.Models = append(info.Models, ModelOpt{ID: m[1], Label: m[2]})
		}
	}
}

// findBin locates an agent's program: PATH, the usual install places, then
// the user's login shell / registry PATH.
var binCache sync.Map

func findBin(name, home string) string {
	if v, ok := binCache.Load(name); ok {
		return v.(string)
	}
	found := ""
	if p, err := exec.LookPath(name); err == nil {
		found = p
	}
	if found == "" {
		found = findBinPlatform(name, home)
	}
	if found != "" {
		binCache.Store(name, found)
	}
	return found
}

// invalidateLocalModelCache drops cached model entries and binary lookup cache
// for the given agent kind on this host so an upgrade takes effect immediately.
func (s *Server) invalidateLocalModelCache(kind string) {
	canon := firstNonEmpty(kinds[kind], strings.ToLower(strings.TrimSpace(kind)))
	if canon == "" {
		return
	}
	binCache.Delete(canon)
	home := ""
	if s != nil {
		home = s.home
	}
	targetKey := ""
	if s != nil {
		targetKey = s.scopeFor(canon).key(home)
	}
	prefix := canon + "\x00"
	modelCache.Lock()
	for k := range modelCache.m {
		if k == targetKey || (strings.HasPrefix(k, prefix) && (home == "" || strings.Contains(k, "\x00"+home+"\x00") || strings.HasSuffix(k, "\x00"+home))) {
			delete(modelCache.m, k)
		}
	}
	modelCache.Unlock()
}

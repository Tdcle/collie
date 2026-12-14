package collie

import (
	"bufio"
	"context"
	"encoding/json"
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

// modelArgs are the launch flags for a model and effort ("" = the agent's own default).
func modelArgs(kind, model, effort string) []string {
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
	case "pi":
		if model != "" {
			a = append(a, "--model", model)
		}
		if effort != "" {
			a = append(a, "--thinking", effort)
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
	case "pi":
		return []string{"--approve"}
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

var modelCache = struct {
	sync.Mutex
	m map[string]modelMark
}{m: map[string]modelMark{}}

type modelMark struct {
	at   time.Time
	info *ModelInfo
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
	info := *s.probeModels(r.Context(), kind, r.URL.Query().Get("refresh") != "")
	if r.URL.Query().Get("identity") != "1" {
		info.Scope = nil
		info.ProbedAt = 0
	}
	writeJSON(w, 200, info)
}
func (s *Server) probeModels(parent context.Context, kind string, refresh bool) *ModelInfo {
	scope := s.scopeFor(kind)
	key := scope.key(s.home)
	modelCache.Lock()
	mk := modelCache.m[key]
	modelCache.Unlock()
	if scope.Account == "" || mk.info == nil || time.Since(mk.at) > 10*time.Minute || refresh {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		info := &ModelInfo{Kind: kind, Efforts: []string{}}
		switch kind {
		case "claude":
			s.claudeModels(ctx, info)
		case "codex":
			s.codexModels(ctx, info)
		case "agy":
			s.agyModels(ctx, info)
		case "pi":
			s.piModels(ctx, info)
		}
		if info.Models == nil {
			info.Models = []ModelOpt{}
		}
		info.Scope = &scope
		info.ProbedAt = time.Now().UnixMilli()
		mk = modelMark{at: time.Now(), info: info}
		modelCache.Lock()
		for k, v := range modelCache.m {
			if time.Since(v.at) > 10*time.Minute {
				delete(modelCache.m, k)
			}
		}
		if scope.Account != "" && len(info.Models) > 0 {
			modelCache.m[key] = mk
		}
		modelCache.Unlock()
	}
	return mk.info
}

// cacheLiveACPModels backfills the local agy model cache from a live ACP
// session's AvailableModels list so subsequent probes/preflights hit cache
// immediately without spawning a subprocess.
func cacheLiveACPModels(home string, sess *acpSession) {
	if sess == nil {
		return
	}
	cacheLiveACPModelOpts(home, sess.availableModelOpts(), sess.Models.CurrentModelID)
}

func cacheLiveACPModelOpts(home string, models []ModelOpt, defaultModel string) {
	if len(models) == 0 {
		return
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return
	}
	srv := &Server{home: home}
	scope := srv.scopeFor("agy")
	key := scope.key(home)
	info := &ModelInfo{
		Scope:    &scope,
		ProbedAt: time.Now().UnixMilli(),
		Kind:     "agy",
		Models:   models,
		Efforts:  []string{},
		Default:  defaultModel,
	}
	modelCache.Lock()
	modelCache.m[key] = modelMark{at: time.Now(), info: info}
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
	native := claudeModelList(ctx, findBin("claude", s.home))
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
				m.SupportedEffortLevels = nil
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
	bin := findBin("codex", s.home)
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
	cmd := exec.CommandContext(ctx, bin, "models")
	// A background model poll must not start agy's detached updater.
	cmd.Env = append(os.Environ(), "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	hideCmd(cmd)
	applySystemProxyEnv(cmd)
	return cmd
}

func (s *Server) agyModels(ctx context.Context, info *ModelInfo) {
	bin := findBin("agy", s.home)
	if bin == "" {
		return
	}
	cmd := agyModelsCommand(ctx, bin)
	out, err := cmd.Output()
	if err != nil {
		return
	}
	for _, l := range strings.Split(string(out), "\n") {
		if m := agyModelRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			info.Models = append(info.Models, ModelOpt{ID: m[1], Label: m[2]})
		}
	}
}

var piThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

func piAgentDir(home string) string {
	return envOr("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
}

func piSessionsDir(home string) string {
	return envOr("PI_CODING_AGENT_SESSION_DIR", filepath.Join(piAgentDir(home), "sessions"))
}

// piCwdSlug mirrors Pi's session directory naming: strip leading separator and
// replace '/', '\', and ':' with '-', wrapped in "--<slug>--".
func piCwdSlug(cwd string) string {
	s := strings.TrimSpace(cwd)
	s = strings.TrimLeft(s, `/\`)
	if s == "" {
		return ""
	}
	r := strings.NewReplacer("/", "-", `\`, "-", ":", "-")
	return "--" + r.Replace(s) + "--"
}

type piSettings struct {
	DefaultProvider      string `json:"defaultProvider"`
	DefaultModel         string `json:"defaultModel"`
	DefaultThinkingLevel string `json:"defaultThinkingLevel"`
}

func (s *Server) readPiSettings() piSettings {
	var cfg piSettings
	if b, err := os.ReadFile(filepath.Join(piAgentDir(s.home), "settings.json")); err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	return cfg
}

func parsePiModelList(out string) []ModelOpt {
	var list []ModelOpt
	seen := map[string]bool{}
	for _, raw := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(raw))
		if len(fields) < 2 {
			continue
		}
		if strings.EqualFold(fields[0], "provider") && strings.EqualFold(fields[1], "model") {
			continue
		}
		provider, model := fields[0], fields[1]
		if strings.HasPrefix(provider, "-") {
			continue
		}
		id := model
		if !strings.Contains(model, "/") {
			id = provider + "/" + model
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		note := provider
		if len(fields) >= 3 && fields[2] != "" && fields[2] != "-" {
			note = provider + " · " + fields[2]
		}
		efforts := []string{}
		if len(fields) >= 5 && strings.EqualFold(fields[4], "yes") {
			efforts = append([]string(nil), piThinkingLevels...)
		}
		list = append(list, ModelOpt{ID: id, Label: model, Note: note, Efforts: efforts})
	}
	return list
}

func piModelsCommand(ctx context.Context, bin string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, "--list-models", "--offline")
	hideCmd(cmd)
	cmd.WaitDelay = time.Second
	return cmd
}

func (s *Server) piModels(ctx context.Context, info *ModelInfo) {
	cfg := s.readPiSettings()
	if cfg.DefaultModel != "" {
		if cfg.DefaultProvider != "" && !strings.Contains(cfg.DefaultModel, "/") {
			info.Default = cfg.DefaultProvider + "/" + cfg.DefaultModel
		} else {
			info.Default = cfg.DefaultModel
		}
	}
	info.DefaultEffort = cfg.DefaultThinkingLevel
	if bin := findBin("pi", s.home); bin != "" {
		if out, err := piModelsCommand(ctx, bin).Output(); err == nil {
			info.Models = parsePiModelList(string(out))
		}
	}
	if info.Default != "" {
		found := false
		for _, m := range info.Models {
			if m.ID == info.Default || m.Label == info.Default {
				found = true
				info.Default = m.ID
				info.DefaultEfforts = m.Efforts
				break
			}
		}
		if !found {
			info.Models = append([]ModelOpt{{ID: info.Default, Note: "当前默认", Efforts: append([]string(nil), piThinkingLevels...)}}, info.Models...)
			info.DefaultEfforts = append([]string(nil), piThinkingLevels...)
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

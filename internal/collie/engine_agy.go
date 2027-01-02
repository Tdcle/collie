package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const acpPermission = "session/request_permission"
const acpForm = "elicitation/create"
const acpInteractionPrefix = "interaction_"

type AgyAcpDriver struct {
	*stdioEngine
	command          func(...string) *exec.Cmd
	text             strings.Builder
	itemID           string
	sessionCorrupted bool
	promptImages     bool
}

func NewAgyAcpDriver(executable string) *AgyAcpDriver {
	return &AgyAcpDriver{stdioEngine: newStdioEngine(), command: func(args ...string) *exec.Cmd {
		cmd := exec.Command(firstNonEmpty(executable, "agy"), args...)
		cmd.Env = append(os.Environ(), "AGY_CLI_DISABLE_AUTO_UPDATE=true")
		applySystemProxyEnv(cmd)
		return cmd
	}}
}
func (*AgyAcpDriver) Caps() Capabilities {
	return Capabilities{Resume: true, Interrupt: true, CommandApproval: true, UserInput: true}
}

type acpSession struct {
	SessionID     string
	ConfigOptions []struct {
		ID, Category string
		CurrentValue json.RawMessage
		Options      []struct {
			Value string
		} `json:"options"`
	}
	Models struct {
		CurrentModelID  string
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			Name    string `json:"name,omitempty"`
		}
	}
	Modes struct {
		CurrentModeID string
	}
}

func (s *acpSession) availableModelOpts() []ModelOpt {
	if s == nil || len(s.Models.AvailableModels) == 0 {
		return nil
	}
	out := make([]ModelOpt, 0, len(s.Models.AvailableModels))
	seen := make(map[string]bool, len(s.Models.AvailableModels))
	for _, m := range s.Models.AvailableModels {
		id := strings.TrimSpace(m.ModelID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, ModelOpt{ID: id, Label: strings.TrimSpace(m.Name)})
	}
	return out
}

func (s *acpSession) hasConfigOption(category string) bool {
	for _, c := range s.ConfigOptions {
		if c.Category == category || c.ID == category {
			return true
		}
	}
	return false
}

func (s *acpSession) currentConfigValue(category string) string {
	if s == nil {
		return ""
	}
	for _, c := range s.ConfigOptions {
		if c.Category != category && c.ID != category {
			continue
		}
		var v string
		if json.Unmarshal(c.CurrentValue, &v) == nil {
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
	}
	return ""
}

func (s *acpSession) hasAvailableModel(id string) bool {
	for _, m := range s.Models.AvailableModels {
		if m.ModelID == id {
			return true
		}
	}
	return false
}

func (s *acpSession) resolveModel(model, effort string) (wantModel, wantEffort string, combined bool) {
	wantModel, wantEffort = model, effort
	if wantModel == "" {
		return wantModel, wantEffort, false
	}
	// Some ACP servers expose effective model IDs (base + effort) in
	// models.availableModels while configOptions.model accepts only the base
	// model and configOptions.thought_level selects the effort independently.
	// The dispatch preflight canonicalizes agy models to the effective ID, so
	// translate it back using the server's own option lists before configuring.
	if s.hasConfigOption("thought_level") {
		var modelValues, effortValues []string
		for _, c := range s.ConfigOptions {
			switch {
			case c.Category == "model" || c.ID == "model":
				for _, o := range c.Options {
					modelValues = append(modelValues, o.Value)
				}
			case c.Category == "thought_level" || c.ID == "thought_level":
				for _, o := range c.Options {
					effortValues = append(effortValues, o.Value)
				}
			}
		}
		for _, base := range modelValues {
			for _, level := range effortValues {
				if model == base+"-"+level && s.hasAvailableModel(model) {
					wantModel, wantEffort = base, level
					break
				}
			}
			if wantModel != model {
				break
			}
		}
	}
	if wantEffort != "" {
		if !s.hasConfigOption("thought_level") && !strings.HasSuffix(wantModel, "-"+wantEffort) {
			candidate := wantModel + "-" + wantEffort
			if len(s.Models.AvailableModels) == 0 || (s.hasAvailableModel(candidate) && !s.hasAvailableModel(wantModel)) {
				return candidate, wantEffort, true
			}
		}
		return wantModel, wantEffort, false
	}
	if len(s.Models.AvailableModels) > 0 && !s.hasAvailableModel(wantModel) {
		prefix := wantModel + "-"
		medium := prefix + "medium"
		if s.hasAvailableModel(medium) {
			return medium, "medium", true
		}
		for _, m := range s.Models.AvailableModels {
			if strings.HasPrefix(m.ModelID, prefix) {
				return m.ModelID, strings.TrimPrefix(m.ModelID, prefix), true
			}
		}
	}
	return wantModel, wantEffort, false
}

func (s *acpSession) configure(ctx context.Context, r *engineRPC, id, category, want string) (string, error) {
	for _, c := range s.ConfigOptions {
		if c.Category != category && c.ID != category {
			continue
		}
		var current string
		if err := json.Unmarshal(c.CurrentValue, &current); err != nil {
			return "", err
		}
		if want == "" || want == current {
			return current, nil
		}
		var updated acpSession
		err := r.call(ctx, "session/set_config_option", map[string]string{"sessionId": id, "configId": c.ID, "value": want}, &updated)
		if err != nil {
			return "", err
		}
		s.ConfigOptions = updated.ConfigOptions
		for _, opt := range updated.ConfigOptions {
			if opt.ID == c.ID && json.Unmarshal(opt.CurrentValue, &current) == nil && current == want {
				return current, nil
			}
		}
		return "", fmt.Errorf("ACP did not confirm %s %q", category, want)
	}
	var method, key, current string
	switch category {
	case "model":
		method, key, current = "session/set_model", "modelId", s.Models.CurrentModelID
	case "mode":
		method, key, current = "session/set_mode", "modeId", s.Modes.CurrentModeID
	}
	if want == "" || current == want {
		return current, nil
	}
	if method == "" {
		return "", fmt.Errorf("ACP server cannot map %s %q", category, want)
	}
	err := r.call(ctx, method, map[string]string{"sessionId": id, key: want}, nil)
	return want, err
}

func acpArgs(s OpenSpec) ([]string, error) {
	args := []string{"acp", "--stdio"}
	switch s.Sandbox {
	case "", "danger-full-access":
	case "sandbox", "read-only":
		args = append(args, "--sandbox")
	default:
		return nil, fmt.Errorf("unsupported ACP sandbox %q", s.Sandbox)
	}
	switch s.ApprovalPolicy {
	case "", "on-request":
		if s.Sandbox == "read-only" && s.Mode != "" && !strings.EqualFold(strings.TrimSpace(s.Mode), "plan") {
			return nil, fmt.Errorf("ACP read-only sandbox forbids mode %q (only \"plan\" is allowed)", s.Mode)
		}
		if s.Mode != "" && s.Mode != "plan" && s.Mode != "default" {
			return nil, fmt.Errorf("ACP mode %q requires explicit unattended permissions", s.Mode)
		}
	case "never":
		if s.Sandbox != "danger-full-access" {
			return nil, errors.New("ACP unattended approvals require explicit full access")
		}
		args = append(args, "--dangerously-skip-permissions")
	default:
		return nil, fmt.Errorf("unsupported ACP approval policy %q", s.ApprovalPolicy)
	}
	return args, nil
}
func (d *AgyAcpDriver) Open(ctx context.Context, s OpenSpec) (SessionRef, error) {
	args, err := acpArgs(s)
	if err != nil {
		return SessionRef{}, err
	}
	cwd, err := filepath.Abs(s.Cwd)
	if err != nil {
		return SessionRef{}, err
	}
	cmd := d.command(args...)
	cmd.Dir = cwd
	r, err := d.start(ctx, s, cmd, d.onFrame)
	if err != nil {
		return SessionRef{}, err
	}
	defer close(d.openDone)
	var init struct {
		ProtocolVersion   json.RawMessage `json:"protocolVersion"`
		AgentInfo         struct{ Version string }
		AgentCapabilities struct {
			PromptCapabilities  struct{ Image bool }
			LoadSession         bool
			LegacyLoad          bool                             `json:"load_session"`
			LegacySessions      struct{ Resume, Load *struct{} } `json:"session_capabilities"`
			SessionCapabilities struct{ Resume, Load *struct{} }
		}
	}
	err = r.call(ctx, "initialize", map[string]any{"protocolVersion": 1, "clientInfo": map[string]string{"name": "collie", "version": "1"}, "clientCapabilities": map[string]any{"elicitation": map[string]any{"form": struct{}{}}}}, &init)
	if err == nil {
		if ver, ok := acpProtocolCompatible(init.ProtocolVersion); !ok {
			err = fmt.Errorf("server %s negotiated protocolVersion %s", init.AgentInfo.Version, ver)
		}
	}
	if err != nil {
		return d.opened(s, "", RunInfo{}, fmt.Errorf("agy acp --stdio initialize (ACP v1): %w", err))
	}
	d.mu.Lock()
	d.promptImages = init.AgentCapabilities.PromptCapabilities.Image
	d.mu.Unlock()
	method := "session/new"
	p := map[string]any{"cwd": cwd, "mcpServers": []any{}}
	if s.ThreadID != "" {
		p["sessionId"] = s.ThreadID
		caps := init.AgentCapabilities
		switch {
		case caps.SessionCapabilities.Resume != nil || caps.LegacySessions.Resume != nil:
			method = "session/resume"
		case caps.LoadSession || caps.LegacyLoad || caps.SessionCapabilities.Load != nil || caps.LegacySessions.Load != nil:
			method = "session/load"
		default:
			return d.opened(s, "", RunInfo{}, errors.New("ACP server does not advertise session resume/load"))
		}
	}
	var session acpSession
	err = r.call(ctx, method, p, &session)
	var remote *engineRPCError
	if method == "session/resume" && errors.As(err, &remote) && remote.Code == -32601 && (init.AgentCapabilities.LoadSession || init.AgentCapabilities.LegacyLoad || init.AgentCapabilities.SessionCapabilities.Load != nil || init.AgentCapabilities.LegacySessions.Load != nil) {
		err = r.call(ctx, "session/load", p, &session)
	}
	if err == nil && len(session.Models.AvailableModels) > 0 {
		cacheLiveACPModels("", &session)
		d.mu.Lock()
		d.availableModels = session.availableModelOpts()
		d.mu.Unlock()
	}
	id := firstNonEmpty(session.SessionID, s.ThreadID)
	var run RunInfo
	if err == nil && id != "" && (s.ThreadID == "" || id == s.ThreadID) {
		mode := s.Mode
		if mode == "" && s.ApprovalPolicy != "never" {
			current, e := session.configure(ctx, r, id, "mode", "")
			if e != nil {
				return d.opened(s, id, run, e)
			}
			if current != "" && current != "default" && current != "plan" {
				mode = "default"
			}
		}
		_, err = session.configure(ctx, r, id, "mode", mode)
		wantModel, wantEffort, combinedEffort := session.resolveModel(s.Model, s.Effort)
		if err == nil {
			run.Model, err = session.configure(ctx, r, id, "model", wantModel)
			if err != nil && combinedEffort {
				// Fall back to base model if ACP server rejects combined ID.
				combinedEffort = false
				run.Model, err = session.configure(ctx, r, id, "model", s.Model)
			}
		}
		if err == nil {
			if combinedEffort {
				run.ReasoningEffort = wantEffort
			} else if wantEffort == "" || session.hasConfigOption("thought_level") {
				run.ReasoningEffort, err = session.configure(ctx, r, id, "thought_level", wantEffort)
			}
		}
	}
	return d.opened(s, id, run, err)
}

func (d *AgyAcpDriver) Send(ctx context.Context, s SendSpec) (TurnRef, error) {
	d.mu.Lock()
	corrupted, images := d.sessionCorrupted, d.promptImages
	d.mu.Unlock()
	if corrupted {
		return TurnRef{}, errors.New("ACP session corrupted; cannot resume")
	}
	prompt := []map[string]any{{"type": "text", "text": s.Text}}
	if images {
		prompt = s.appendImages(prompt, true)
	} else if skipped := s.skippedUnsupportedImages(); len(skipped) > 0 {
		prompt = appendSkippedNoticeToTextBlock(s.Text, prompt, s.ThreadID, skipped)
	}
	params := map[string]any{"sessionId": s.ThreadID, "prompt": prompt}
	return d.sendPrompt(ctx, s, "session/prompt", params, func() { d.text.Reset(); d.itemID = "" }, d.finishPrompt)
}
func (d *AgyAcpDriver) finishPrompt(reply rpcReply) {
	var result struct {
		StopReason string
		Usage      *TokenCounts
	}
	finalText := d.text.String()
	status, cause := "completed", ""
	corruptSession := false
	switch err := json.Unmarshal(reply.data, &result); {
	case err != nil:
		status, cause = "failed", err.Error()
	case result.StopReason == "cancelled":
		status = "interrupted"
	case result.StopReason == "max_tokens" || result.StopReason == "max_turn_requests" || result.StopReason == "refusal":
		status, cause = "failed", "ACP stopReason: "+result.StopReason
	case result.StopReason != "end_turn":
		status, cause = "unconfirmed", "ACP stopReason: "+clip(result.StopReason, 128)
	default:
		if disguised, corrupt := detectACPDisguisedError(finalText); disguised != "" {
			status, cause, corruptSession = "failed", disguised, corrupt
		}
	}
	usage := d.turn.usage
	if result.Usage != nil {
		if usage == nil {
			usage = &Usage{}
		}
		usage.Last = *result.Usage
		usage.Total = *result.Usage
	}
	if corruptSession {
		d.sessionCorrupted = true
	}
	d.complete(status, finalText, usage, cause)
	if corruptSession {
		d.emit(Fault{d.header(""), "session_corrupted", cause})
		d.beginClose()
	}
}
func (d *AgyAcpDriver) Interrupt(ctx context.Context, t TurnRef) error {
	d.mu.Lock()
	if !d.active(t) {
		d.mu.Unlock()
		return errors.New("stale ACP turn")
	}
	params, _ := json.Marshal(map[string]string{"sessionId": t.ThreadID})
	ack := make(chan error, 1)
	err := d.rpc.enqueue(ctx, rpcWrite{ctx: ctx, frame: rpcFrame{Method: "session/cancel", Params: params}, ack: ack})
	d.mu.Unlock()
	if err != nil {
		return err
	}
	return d.rpc.awaitWrite(ctx, ack)
}
func (d *AgyAcpDriver) onFrame(f rpcFrame) error {
	var p struct {
		SessionID, Mode string
		Update          json.RawMessage
	}
	if f.ID == nil && f.Method != "session/update" {
		return nil
	}
	if len(f.Params) != 0 {
		if err := json.Unmarshal(f.Params, &p); err != nil {
			if f.ID != nil {
				return d.rpc.respondLater(rpcFrame{ID: f.ID, Error: &engineRPCError{-32602, "invalid ACP request params"}})
			}
			return nil
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if f.ID != nil {
		if d.turn == nil || d.session.ThreadID != p.SessionID {
			return d.rpc.respondLater(rpcFrame{ID: f.ID, Error: &engineRPCError{-32602, "request outside active turn"}})
		}
		if f.Method == acpPermission || (f.Method == acpForm && p.Mode == "form") || strings.HasPrefix(f.Method, acpInteractionPrefix) {
			return d.input(f, f.Method)
		}
		return d.rpc.respondLater(rpcFrame{ID: f.ID, Error: &engineRPCError{-32601, "unsupported ACP request"}})
	}
	if f.Method != "session/update" || d.turn == nil || d.session.ThreadID != p.SessionID {
		return nil
	}
	d.sessionUpdate(p.Update)
	return nil
}

// Notification payloads are extensible. Decode only fields used by this
// update kind and isolate an unrecognizable payload from the RPC reader.
func (d *AgyAcpDriver) sessionUpdate(raw json.RawMessage) {
	var u struct{ SessionUpdate string }
	if json.Unmarshal(raw, &u) != nil {
		return
	}
	id := d.turn.id
	switch u.SessionUpdate {
	case "agent_thought_chunk":
		var thought struct{ Content json.RawMessage }
		if json.Unmarshal(raw, &thought) == nil {
			if text, ok := acpContentText(thought.Content); ok && text != "" {
				d.turn.lastProgress = time.Now()
			}
		}
	case "agent_message_chunk":
		var chunk struct {
			MessageID string
			Content   json.RawMessage
		}
		if json.Unmarshal(raw, &chunk) != nil {
			return
		}
		text, ok := acpContentText(chunk.Content)
		if !ok {
			return
		}
		if chunk.MessageID != "" && d.itemID != chunk.MessageID {
			d.text.Reset()
			d.itemID = chunk.MessageID
		}
		if d.itemID == "" {
			d.itemID = uuid4()
		}
		d.text.WriteString(text)
		d.emit(Delta{d.header(id), d.itemID, text})
	case "plan":
		if steps, summary := parsePlanPayload(raw); len(steps) > 0 {
			d.emit(PlanUpdate{EventHeader: d.header(id), Steps: steps, Summary: summary})
		}
	case "tool_call", "tool_call_update":
		// Keep content, rawInput, rawOutput, locations and extensions in
		// the original ToolActivity.Item, regardless of their JSON shape.
		var tool struct {
			ToolCallID string          `json:"toolCallId"`
			Status     string          `json:"status"`
			Kind       string          `json:"kind"`
			Title      string          `json:"title"`
			Name       string          `json:"name"`
			ToolName   string          `json:"toolName"`
			RawInput   json.RawMessage `json:"rawInput"`
			Args       json.RawMessage `json:"args"`
		}
		if json.Unmarshal(raw, &tool) != nil || tool.ToolCallID == "" {
			return
		}
		if u.SessionUpdate == "tool_call" {
			d.text.Reset()
			d.itemID = ""
		}
		phase := "updated"
		switch tool.Status {
		case "completed", "failed":
			phase = tool.Status
		case "pending":
			phase = "started"
		default:
			if u.SessionUpdate == "tool_call" {
				phase = "started"
			}
		}
		if phase == "completed" && toolOutputIndicatesFailure(raw) {
			phase = "failed"
		}
		d.emit(ToolActivity{d.header(id), tool.ToolCallID, firstNonEmpty(tool.Kind, "tool"), phase, raw})
		if isPlanToolName(tool.ToolName) || isPlanToolName(tool.Name) || isPlanToolName(tool.Title) {
			if steps, summary := extractACPPlanSteps(tool.RawInput, tool.Args); len(steps) > 0 {
				d.emit(PlanUpdate{EventHeader: d.header(id), Steps: steps, Summary: summary})
			}
		}
	case "usage_update":
		var usage struct{ Used, Size *int64 }
		if json.Unmarshal(raw, &usage) == nil && (usage.Used != nil || usage.Size != nil) {
			d.turn.usage = &Usage{ContextUsedTokens: usage.Used, ModelContextWindow: usage.Size}
		}
	}
}

func extractACPPlanSteps(rawInput, args json.RawMessage) ([]PlanStep, string) {
	if steps, summary := parsePlanPayload(rawInput); len(steps) > 0 {
		return steps, summary
	}
	return parsePlanPayload(args)
}

var toolOutputFailureRe = regexp.MustCompile(`(?i)\bexited with code [1-9]\d*\b|CommandNotFoundException`)

const toolOutputScanWindow = 32 * 1024

// toolOutputIndicatesFailure reports whether a completed ToolActivity JSON item
// indicates command/tool failure. It prefers an explicit rawOutput.exitCode (or
// top-level exitCode) when present; otherwise it scans the first and last 32 KB
// of the tool output text for non-zero exit signatures or CommandNotFoundException.
func toolOutputIndicatesFailure(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var item struct {
		ExitCode         *int            `json:"exitCode"`
		ExitCodeSnake    *int            `json:"exit_code"`
		RawOutput        json.RawMessage `json:"rawOutput"`
		Content          json.RawMessage `json:"content"`
		AggregatedOutput string          `json:"aggregatedOutput"`
		Output           string          `json:"output"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return scanHeadTailFailure(string(raw))
	}
	if len(item.RawOutput) > 0 {
		trimmed := bytes.TrimSpace(item.RawOutput)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			var ro struct {
				ExitCode      *int `json:"exitCode"`
				ExitCodeSnake *int `json:"exit_code"`
			}
			if json.Unmarshal(trimmed, &ro) == nil {
				if ro.ExitCode != nil {
					return *ro.ExitCode != 0
				}
				if ro.ExitCodeSnake != nil {
					return *ro.ExitCodeSnake != 0
				}
			}
		}
	}
	if item.ExitCode != nil {
		return *item.ExitCode != 0
	}
	if item.ExitCodeSnake != nil {
		return *item.ExitCodeSnake != 0
	}

	var texts []string
	if len(item.RawOutput) > 0 {
		if s, ok := acpContentText(item.RawOutput); ok && s != "" {
			texts = append(texts, s)
		} else {
			texts = append(texts, string(item.RawOutput))
		}
	}
	if len(item.Content) > 0 {
		if s, ok := acpContentText(item.Content); ok && s != "" {
			texts = append(texts, s)
		}
	}
	if item.AggregatedOutput != "" {
		texts = append(texts, item.AggregatedOutput)
	}
	if item.Output != "" {
		texts = append(texts, item.Output)
	}
	for _, s := range texts {
		if scanHeadTailFailure(s) {
			return true
		}
	}
	return false
}

func scanHeadTailFailure(s string) bool {
	if s == "" {
		return false
	}
	if len(s) <= toolOutputScanWindow*2 {
		return toolOutputFailureRe.MatchString(s)
	}
	return toolOutputFailureRe.MatchString(s[:toolOutputScanWindow]) ||
		toolOutputFailureRe.MatchString(s[len(s)-toolOutputScanWindow:])
}

func acpContentText(raw json.RawMessage) (string, bool) {
	var content any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&content) != nil {
		return "", false
	}
	var text strings.Builder
	ok := appendACPText(&text, content)
	return text.String(), ok
}

func appendACPText(dst *strings.Builder, content any) bool {
	switch block := content.(type) {
	case string:
		dst.WriteString(block)
		return true
	case []any:
		found := false
		for _, child := range block {
			if appendACPText(dst, child) {
				found = true
			}
		}
		return found
	case map[string]any:
		switch block["type"] {
		case "text":
			if text, ok := block["text"].(string); ok {
				dst.WriteString(text)
				return true
			}
		case "content":
			return appendACPText(dst, block["content"])
		}
	}
	return false
}

type acpInputParams struct {
	ToolCall struct {
		ToolCallID string `json:"toolCallId"`
		Title      string `json:"title"`
	} `json:"toolCall"`
	Options         []struct{ OptionID, Name, Kind string }
	Message         string
	Question        string
	RequestedSchema struct {
		Properties map[string]struct {
			Type string
			Enum []string
		}
		Required []string
	}
}

func acpProtocolCompatible(raw json.RawMessage) (string, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "", true
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		if n == 0 || n == 1 {
			return strconv.Itoa(n), true
		}
		return strconv.Itoa(n), false
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		str = strings.TrimSpace(str)
		if str == "" || str == "1" || strings.HasPrefix(str, "1.") || strings.HasPrefix(str, "0.") || strings.HasPrefix(str, "202") {
			return str, true
		}
		return str, false
	}
	return s, false
}

var (
	acpInvalidThinkingRe = regexp.MustCompile(`(?i)\bINVALID_THINKING_SIGNATURE\b|invalid\s+thinking\s+signature|invalid\s+signature\s+in\s+thinking`)
	acpDisguisedErrRe    = regexp.MustCompile(`(?i)(` +
		`\bQUOTA_EXHAUSTED\b|\bRESOURCE_EXHAUSTED\b|` +
		`\bapi\s+error\s*[:：]\s*(?:429|5\d\d)\b|` +
		`\b(?:http(?:\s+error)?|status(?:\s+code)?)\s*[:=]?\s*(?:429|500|502|503|504|529)\b|` +
		`\b(?:429\s+too\s+many\s+requests|500\s+internal\s+server\s+error|502\s+bad\s+gateway|503\s+service\s+unavailable|504\s+gateway\s+timeout|529\s+overloaded)\b|` +
		`\b(?:rate_limit_error|overloaded_error)\b` +
		`)`)
	acpDisguisedBudgetOr402Re = regexp.MustCompile("(?im)^(?:⚠[\ufe0f\ufe0e]?\\s*)?(?:(?:provider|model service|upstream|codex|agy|api|rpc(?:\\s+error)?\\s*-?\\d*|grpc|acp|agent\\s+executor|executor|upstream\\s+stream|stream)(?:\\s+(?:error|failed))?\\s*[:：]?\\s*|(?:error|fatal|request\\s+failed|api\\s+request\\s+failed)\\s*[:：]?\\s*)?" + hardBudgetOr402Pattern)
)

// detectACPDisguisedError detects upstream API/quota/corrupt-session errors
// that agy ACP surfaces as plain assistant text with stopReason="end_turn".
func detectACPDisguisedError(finalText string) (cause string, corruptSession bool) {
	trimmed := strings.TrimSpace(finalText)
	if trimmed == "" {
		return "", false
	}
	if acpInvalidThinkingRe.MatchString(trimmed) {
		return "session_corrupted: INVALID_THINKING_SIGNATURE: " + clip(firstLine(trimmed), 200), true
	}
	if len(trimmed) <= 1200 && matchAgyVerificationWall(trimmed) {
		return "ACP verification required: " + clip(oneLine(trimmed), 200), false
	}
	// Limit broad HTTP 429/402/5xx matching to concise error envelopes so normal
	// long technical explanations mentioning status codes are not misclassified.
	stripped := strings.TrimSpace(stripTimeBudgetPhrases(trimmed))
	if len(trimmed) <= 600 && (acpDisguisedErrRe.MatchString(trimmed) || (stripped != "" && acpDisguisedBudgetOr402Re.MatchString(stripped)) || isContentBlockErrorBanner(trimmed)) {
		return "ACP disguised error: " + clip(firstLine(trimmed), 200), false
	}
	return "", false
}

func isACPInteractionOption(toolCallID, optionID, kind string) bool {
	return strings.HasPrefix(toolCallID, acpInteractionPrefix) ||
		strings.HasPrefix(optionID, acpInteractionPrefix) ||
		strings.HasPrefix(kind, acpInteractionPrefix)
}

func isACPInteractionParams(raw json.RawMessage) bool {
	var p acpInputParams
	if json.Unmarshal(raw, &p) != nil {
		return false
	}
	if strings.HasPrefix(p.ToolCall.ToolCallID, acpInteractionPrefix) {
		return true
	}
	for _, o := range p.Options {
		if isACPInteractionOption(p.ToolCall.ToolCallID, o.OptionID, o.Kind) {
			return true
		}
	}
	return false
}

func acpAnswer(e InputRequest, a AnswerSpec) (rpcFrame, error) {
	var p acpInputParams
	if err := json.Unmarshal(e.Params, &p); err != nil {
		return rpcFrame{}, err
	}
	var result any
	if e.Method == acpPermission || strings.HasPrefix(e.Method, acpInteractionPrefix) {
		outcome := map[string]string{"outcome": "cancelled"}
		if a.Decision != "cancel" {
			found := false
			for _, o := range p.Options {
				allowed := o.Kind == "allow_once" || o.Kind == "reject_once" ||
					(a.AllowPersistent && (o.Kind == "allow_always" || o.Kind == "allow_for_session")) ||
					strings.HasPrefix(e.Method, acpInteractionPrefix) ||
					isACPInteractionOption(p.ToolCall.ToolCallID, o.OptionID, o.Kind)
				if o.OptionID == a.Decision && o.OptionID != "" && allowed {
					outcome = map[string]string{"outcome": "selected", "optionId": o.OptionID}
					found = true
					break
				}
			}
			if !found {
				if strings.HasPrefix(e.Method, acpInteractionPrefix) && len(a.Answers) > 0 {
					result = map[string]any{"action": "accept", "content": a.Answers}
					raw, err := json.Marshal(result)
					return rpcFrame{ID: e.NativeID, Result: raw}, err
				}
				return rpcFrame{}, errors.New("select an offered single-use ACP permission option")
			}
		}
		result = map[string]any{"outcome": outcome}
	} else {
		form := map[string]any{"action": a.Decision}
		if a.Decision != "cancel" && a.Decision != "decline" {
			if (a.Decision != "" && a.Decision != "accept") || a.Answers == nil {
				return rpcFrame{}, errors.New("missing ACP form answers")
			}
			fields := map[string]any{}
			for key, values := range a.Answers {
				prop, ok := p.RequestedSchema.Properties[key]
				if !ok || len(values) == 0 || prop.Type != "array" && len(values) != 1 {
					return rpcFrame{}, fmt.Errorf("invalid ACP field %q", key)
				}
				var val any
				switch prop.Type {
				case "array":
					val = values
				case "string":
					if len(prop.Enum) > 0 && !contains(prop.Enum, values[0]) {
						return rpcFrame{}, fmt.Errorf("invalid ACP choice for %q", key)
					}
					val = values[0]
				case "boolean":
					var b bool
					if err := json.Unmarshal([]byte(values[0]), &b); err != nil {
						return rpcFrame{}, err
					}
					val = b
				case "integer":
					var i int64
					if err := json.Unmarshal([]byte(values[0]), &i); err != nil {
						return rpcFrame{}, err
					}
					val = i
				case "number":
					var n float64
					if err := json.Unmarshal([]byte(values[0]), &n); err != nil {
						return rpcFrame{}, err
					}
					val = n
				default:
					return rpcFrame{}, fmt.Errorf("unsupported ACP field type %q", prop.Type)
				}
				fields[key] = val
			}
			for _, key := range p.RequestedSchema.Required {
				if _, ok := fields[key]; !ok {
					return rpcFrame{}, fmt.Errorf("missing ACP field %q", key)
				}
			}
			form = map[string]any{"action": "accept", "content": fields}
		}
		result = form
	}
	raw, err := json.Marshal(result)
	return rpcFrame{ID: e.NativeID, Result: raw}, err
}
func (d *AgyAcpDriver) Answer(ctx context.Context, a AnswerSpec) error {
	return d.answer(ctx, a, acpAnswer)
}

package collie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	codexApproval          = "item/commandExecution/requestApproval"
	codexQuestion          = "item/tool/requestUserInput"
	defaultCodexRPCTimeout = 30 * time.Second
)

// EngineError carries the same stable code as the corresponding Fault event.
type EngineError struct {
	Code  string
	Cause error
}

func (e *EngineError) Error() string { return e.Code + ": " + e.Cause.Error() }
func (e *EngineError) Unwrap() error { return e.Cause }

type codexTurnItem struct {
	ID, Type, Phase, Text string
}

// Older models omit phase. Only their trailing assistant item can stand in
// for a declared final answer; an earlier preamble may precede tool calls.
func (t *engineTurn) completedItem(item codexTurnItem) {
	t.unphasedText = ""
	if item.Type == "agentMessage" {
		switch item.Phase {
		case "final_answer":
			t.finalText = item.Text
		case "":
			t.unphasedText = item.Text
		}
	}
}

type CodexAppServerDriver struct {
	*stdioEngine
	command      func() *exec.Cmd
	rpcTimeout   time.Duration
	tokenOffset  TokenCounts
	lastRawTotal TokenCounts
	hasRawTotal  bool
	maxTotal     TokenCounts
	routerLimits codexLimits
}

func (d *CodexAppServerDriver) callTimeout() time.Duration {
	if d.rpcTimeout > 0 {
		return d.rpcTimeout
	}
	return defaultCodexRPCTimeout
}

// callWithWatchdog enforces a single-RPC timeout so a wedged codex app-server
// process is retired rather than hanging indefinitely.
func (d *CodexAppServerDriver) callWithWatchdog(ctx context.Context, r *engineRPC, method string, params, result any) error {
	timeout := d.callTimeout()
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := r.call(callCtx, method, params, result)
	if err != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		d.mu.Lock()
		turnID := ""
		if d.turn != nil {
			turnID = d.turn.id
		}
		d.emit(Fault{d.header(turnID), "rpc_timeout", fmt.Sprintf("codex RPC %s timed out after %s", method, timeout)})
		d.beginClose()
		d.mu.Unlock()
		return &EngineError{Code: "rpc_timeout", Cause: fmt.Errorf("codex RPC %s timed out after %s: %w", method, timeout, err)}
	}
	return err
}

func addTokenCounts(a, b TokenCounts) TokenCounts {
	return TokenCounts{
		InputTokens:           a.InputTokens + b.InputTokens,
		CachedInputTokens:     a.CachedInputTokens + b.CachedInputTokens,
		CacheWriteInputTokens: a.CacheWriteInputTokens + b.CacheWriteInputTokens,
		OutputTokens:          a.OutputTokens + b.OutputTokens,
		ReasoningOutputTokens: a.ReasoningOutputTokens + b.ReasoningOutputTokens,
		TotalTokens:           a.TotalTokens + b.TotalTokens,
	}
}

func maxTokenCounts(a, b TokenCounts) TokenCounts {
	return TokenCounts{
		InputTokens:           max(a.InputTokens, b.InputTokens),
		CachedInputTokens:     max(a.CachedInputTokens, b.CachedInputTokens),
		CacheWriteInputTokens: max(a.CacheWriteInputTokens, b.CacheWriteInputTokens),
		OutputTokens:          max(a.OutputTokens, b.OutputTokens),
		ReasoningOutputTokens: max(a.ReasoningOutputTokens, b.ReasoningOutputTokens),
		TotalTokens:           max(a.TotalTokens, b.TotalTokens),
	}
}

// normalizeTokenUsage keeps cumulative token totals monotonically non-decreasing
// across thread resumes or server-side counter resets, while preserving an
// explicit all-zero usage report. Caller holds d.mu.
func (d *CodexAppServerDriver) normalizeTokenUsage(u *Usage) *Usage {
	if u == nil {
		return nil
	}
	out := *u
	raw := u.Total
	if raw == (TokenCounts{}) {
		return &out
	}
	if d.hasRawTotal && (raw.TotalTokens < d.lastRawTotal.TotalTokens ||
		raw.InputTokens < d.lastRawTotal.InputTokens ||
		raw.OutputTokens < d.lastRawTotal.OutputTokens) {
		d.tokenOffset = addTokenCounts(d.tokenOffset, d.lastRawTotal)
	}
	d.lastRawTotal = raw
	d.hasRawTotal = true
	out.Total = maxTokenCounts(d.maxTotal, addTokenCounts(d.tokenOffset, raw))
	d.maxTotal = out.Total
	return &out
}

var _ EngineDriver = (*CodexAppServerDriver)(nil)

// executable may be an absolute path to the native Codex binary. For a
// Windows npm installation invoke its JS launcher directly with node, so
// the entire process tree runs in the job without a command shell.
func NewCodexAppServerDriver(executable string) *CodexAppServerDriver {
	if executable == "" {
		executable = "codex"
	}
	return &CodexAppServerDriver{
		command: func() *exec.Cmd {
			cmd := exec.Command(executable, "app-server")
			if runtime.GOOS == "windows" && strings.EqualFold(filepath.Base(cmd.Path), "codex.cmd") {
				dir := filepath.Dir(cmd.Path)
				launcher := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
				if isFile(launcher) {
					node := filepath.Join(dir, "node.exe")
					if !isFile(node) {
						node = "node.exe"
					}
					return exec.Command(node, launcher, "app-server")
				}
			}
			return cmd
		},
		stdioEngine: newStdioEngine(),
	}
}

func (*CodexAppServerDriver) Caps() Capabilities {
	return Capabilities{Resume: true, Interrupt: true, CommandApproval: true, UserInput: true}
}
func codexOpenParams(s OpenSpec) (string, map[string]any) {
	method := "thread/start"
	params := map[string]any{}
	if s.ThreadID != "" {
		method = "thread/resume"
		params["threadId"] = s.ThreadID
	}
	if s.Model != "" {
		params["model"] = s.Model
	}
	if s.Cwd != "" {
		params["cwd"] = s.Cwd
	}
	if s.ApprovalPolicy != "" {
		params["approvalPolicy"] = s.ApprovalPolicy
	}
	sandbox := strings.TrimSpace(s.Sandbox)
	if method == "thread/resume" && sandbox != "danger-full-access" {
		if sandbox == "" {
			sandbox = "workspace-write"
		}
		params["sandbox"] = sandbox
	} else if sandbox != "" {
		params["sandbox"] = sandbox
	}
	if s.Effort != "" {
		params["config"] = map[string]string{"model_reasoning_effort": s.Effort}
	}
	return method, params
}

func (d *CodexAppServerDriver) Open(ctx context.Context, s OpenSpec) (SessionRef, error) {
	cmd := d.command()
	if s.WorkerID == routerName {
		home, _ := os.UserHomeDir()
		cli := codexWindowArgs(cmd.Args)
		if s.RouterLimits != nil {
			cli = cli.override(*s.RouterLimits)
			if s.RouterLimits.Profile != "" {
				cli.Profile = s.RouterLimits.Profile
			}
		}
		d.routerLimits = codexWindowConfig(envOr("CODEX_HOME", filepath.Join(home, ".codex")), cli)
	}
	r, err := d.start(ctx, s, cmd, d.onFrame)
	if err != nil {
		return SessionRef{}, err
	}
	defer close(d.openDone)
	initParams := map[string]any{"clientInfo": map[string]string{"name": "collie", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}}
	err = d.callWithWatchdog(ctx, r, "initialize", initParams, nil)
	if err == nil {
		err = r.write(ctx, rpcFrame{Method: "initialized", Params: json.RawMessage("{}")})
	}
	method, params := codexOpenParams(s)
	var result struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		RunInfo
	}
	if err == nil {
		err = d.callWithWatchdog(ctx, r, method, params, &result)
	}
	if err == nil && (result.Thread.ID == "" || s.ThreadID != "" && s.ThreadID != result.Thread.ID) {
		err = errors.New("invalid thread ID in open response")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		code := "open_failed"
		var rpcErr *engineRPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == -32600 {
			switch msg := strings.ToLower(rpcErr.Message); {
			case strings.Contains(msg, "active writer"):
				code = "active_writer"
			case strings.Contains(msg, "no rollout found"):
				code = "no_rollout_found"
			}
		}
		d.emit(Fault{d.header(""), code, err.Error()})
		d.beginClose()
		return SessionRef{}, &EngineError{code, err}
	}
	if d.closing {
		return SessionRef{}, errors.New("engine closed while opening")
	}
	d.session.ThreadID = result.Thread.ID
	d.run = result.RunInfo
	d.ready = true
	d.emit(Ready{EventHeader: d.header(""), RunInfo: d.run})
	return d.session, nil
}

func (d *CodexAppServerDriver) Send(ctx context.Context, s SendSpec) (TurnRef, error) {
	if err := ctx.Err(); err != nil {
		return TurnRef{}, err
	}
	d.mu.Lock()
	if !d.ready || d.closing || s.SessionRef != d.session || d.turn != nil {
		d.mu.Unlock()
		return TurnRef{}, errors.New("engine session stale, busy or closed")
	}
	life, cancel := context.WithCancel(context.Background())
	t := &engineTurn{ctx: life, cancel: cancel}
	d.turn = t
	d.mu.Unlock()
	var result struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	input, skipped := s.appendImagesWithSkipped([]map[string]any{{"type": "text", "text": s.Text, "text_elements": []any{}}}, false)
	params := map[string]any{"threadId": s.ThreadID, "input": input}
	err := d.callWithWatchdog(ctx, d.rpc, "turn/start", params, &result)
	// Older servers may reject localImage. Only retry an explicit pre-start rejection.
	var rejected *engineRPCError
	if len(input) > 1 && errors.As(err, &rejected) && rejected.Code == -32602 {
		d.mu.Lock()
		retry := d.turn == t && !t.started && !d.closing && !t.interruptWanted
		d.mu.Unlock()
		if retry {
			reasonByPath := make(map[string]string, len(input)-1+len(skipped))
			for _, item := range skipped {
				reasonByPath[item.Path] = item.Reason
			}
			for _, blk := range input[1:] {
				if p, ok := blk["path"].(string); ok && p != "" {
					reasonByPath[p] = promptImageSkipCodexRejected
				}
			}
			allSkipped := make([]skippedPromptImage, 0, len(reasonByPath))
			seen := make(map[string]bool, len(reasonByPath))
			for _, p := range s.ImagePaths {
				if seen[p] {
					continue
				}
				if reason, ok := reasonByPath[p]; ok {
					seen[p] = true
					allSkipped = append(allSkipped, skippedPromptImage{Path: p, Reason: reason})
				}
			}
			params["input"] = appendSkippedNoticeToTextBlock(s.Text, input[:1], s.ThreadID, allSkipped)
			err = d.callWithWatchdog(ctx, d.rpc, "turn/start", params, &result)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil && (result.Turn.ID == "" || t.id != "" && t.id != result.Turn.ID) {
		err = errors.New("invalid turn ID in start response")
	}
	if err != nil {
		var remote *engineRPCError
		// A canceled write/response can still have started a native turn.
		// Retire this process if its ownership of the turn is ambiguous.
		if !errors.As(err, &remote) || t.started {
			d.beginClose()
		}
		cancel()
		if d.turn == t {
			d.turn = nil
		}
		return TurnRef{}, err
	}
	t.id = result.Turn.ID
	return TurnRef{s.SessionRef, t.id}, nil
}

// Interrupt accepts an empty TurnID only while Send awaits the native ID.
func (d *CodexAppServerDriver) Interrupt(ctx context.Context, ref TurnRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	t := d.turn
	if d.closing || t == nil || ref.SessionRef != d.session || ref.TurnID != t.id {
		return errors.New("stale engine turn")
	}
	t.interruptWanted = true
	d.scheduleInterrupt(t)
	return nil
}

func (d *CodexAppServerDriver) scheduleInterrupt(t *engineTurn) {
	if d.closing || !t.started || !t.interruptWanted || t.interruptRunning {
		return
	}
	t.interruptRunning = true
	go d.interruptLoop(t, TurnRef{d.session, t.id})
}

func (d *CodexAppServerDriver) interruptLoop(t *engineTurn, ref TurnRef) {
	delay := 100 * time.Millisecond
	for {
		ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
		err := d.rpc.call(ctx, "turn/interrupt", map[string]string{"threadId": ref.ThreadID, "turnId": ref.TurnID}, nil)
		cancel()
		d.mu.Lock()
		if d.turn != t || d.closing || err == nil {
			d.mu.Unlock()
			return
		}
		var remote *engineRPCError
		retry := errors.As(err, &remote) && strings.Contains(strings.ToLower(remote.Message), "no active turn")
		if !retry {
			t.interruptRunning = false
			t.interruptWanted = false
			d.emit(Fault{d.header(t.id), "interrupt_failed", err.Error()})
		}
		d.mu.Unlock()
		if !retry {
			return
		}
		select {
		case <-t.ctx.Done():
			return
		case <-time.After(delay):
			delay = min(2*delay, 2*time.Second)
		}
	}
}

func (d *CodexAppServerDriver) Answer(ctx context.Context, a AnswerSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	key := nativeIDKey(a.NativeID)
	req := d.pending[key]
	if !validRPCID(a.NativeID) || d.closing || req == nil || req.answered || a.TurnRef != req.event.TurnRef {
		d.mu.Unlock()
		return errors.New("stale or unknown engine input request")
	}
	var result any
	switch req.event.Method {
	case codexApproval:
		validDecision := a.Decision == "accept" || a.Decision == "decline" || a.Decision == "cancel" || (a.AllowPersistent && a.Decision == "acceptForSession")
		if a.Answers != nil || !validDecision {
			d.mu.Unlock()
			return errors.New("invalid single-command approval decision")
		}
		if (a.Decision == "accept" || a.Decision == "acceptForSession") && !allowsCommandAccept(req.event.Params) {
			d.mu.Unlock()
			return errors.New("server did not offer single-command approval")
		}
		result = map[string]string{"decision": a.Decision}
	case codexQuestion:
		if a.Decision != "" || a.Answers == nil {
			d.mu.Unlock()
			return errors.New("missing question answers")
		}
		answers := map[string]map[string][]string{}
		for k, v := range a.Answers {
			answers[k] = map[string][]string{"answers": v}
		}
		result = map[string]any{"answers": answers}
	default:
		d.mu.Unlock()
		return errors.New("unsupported input method")
	}
	payload, err := json.Marshal(result)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	req.answered = true
	frame := rpcFrame{ID: req.event.NativeID, Result: payload}
	d.mu.Unlock()
	if err = d.rpc.write(ctx, frame); err != nil {
		// The peer may already have received the answer. Do not resend it.
		d.mu.Lock()
		d.beginClose()
		d.mu.Unlock()
	}
	return err
}

// Older servers omit availableDecisions. Newer ones may offer only a
// policy amendment or a denial, neither authorizes a single-use accept.
func allowsCommandAccept(params json.RawMessage) bool {
	var p struct {
		AvailableDecisions []json.RawMessage `json:"availableDecisions"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	if p.AvailableDecisions == nil {
		return true
	}
	for _, v := range p.AvailableDecisions {
		var offered string
		if json.Unmarshal(v, &offered) == nil && offered == "accept" {
			return true
		}
	}
	return false
}

func codexToolItem(kind string) bool {
	switch kind {
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall", "collabAgentToolCall", "subAgentActivity", "webSearch", "imageView", "imageGeneration":
		return true
	}
	return false
}

func extractCodexItemPlan(itemType string, raw json.RawMessage) ([]PlanStep, string) {
	if isPlanToolName(itemType) {
		return parsePlanPayload(raw)
	}
	var meta struct {
		Name     string          `json:"name"`
		ToolName string          `json:"toolName"`
		Tool     string          `json:"tool"`
		Title    string          `json:"title"`
		Args     json.RawMessage `json:"arguments"`
		Input    json.RawMessage `json:"input"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return nil, ""
	}
	if !isPlanToolName(meta.Name) && !isPlanToolName(meta.ToolName) && !isPlanToolName(meta.Tool) && !isPlanToolName(meta.Title) {
		return nil, ""
	}
	if steps, summary := parsePlanPayload(meta.Args); len(steps) > 0 {
		return steps, summary
	}
	if steps, summary := parsePlanPayload(meta.Input); len(steps) > 0 {
		return steps, summary
	}
	return parsePlanPayload(raw)
}

func (d *CodexAppServerDriver) onFrame(m rpcFrame) error {
	var p struct {
		ThreadID string          `json:"threadId"`
		TurnID   string          `json:"turnId"`
		ItemID   string          `json:"itemId"`
		Delta    string          `json:"delta"`
		Item     json.RawMessage `json:"item"`
		Turn     struct {
			ID     string          `json:"id"`
			Status string          `json:"status"`
			Error  json.RawMessage `json:"error"`
			Items  json.RawMessage `json:"items"`
		} `json:"turn"`
		TokenUsage *Usage          `json:"tokenUsage"`
		RequestID  json.RawMessage `json:"requestId"`
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if m.ID != nil && m.Method != codexApproval && m.Method != codexQuestion {
		return d.rpc.respondLater(rpcFrame{ID: m.ID, Error: &engineRPCError{-32601, "unsupported server request"}})
	}
	switch m.Method {
	case codexApproval, codexQuestion, "serverRequest/resolved", "turn/started", "turn/completed", "turn/plan/updated", "thread/tokenUsage/updated", "item/commandExecution/outputDelta", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta", "item/agentMessage/delta", "item/started", "item/completed":
	default:
		return nil
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		if m.ID != nil {
			return d.rpc.respondLater(rpcFrame{ID: m.ID, Error: &engineRPCError{-32602, "invalid server request params"}})
		}
		return nil
	}
	if (m.Method == codexApproval || m.Method == codexQuestion) && m.ID == nil {
		return nil
	}
	t := d.turn
	id := p.TurnID
	if m.Method == "turn/started" || m.Method == "turn/completed" {
		id = p.Turn.ID
	}
	if m.Method == "serverRequest/resolved" {
		if p.ThreadID == d.session.ThreadID {
			key := nativeIDKey(p.RequestID)
			if req := d.pending[key]; req != nil {
				delete(d.pending, key)
				event := cloneInput(req.event)
				event.EventHeader = d.header(event.TurnID)
				event.Phase = "resolved"
				d.emit(event)
			}
		}
		return nil
	}
	if t == nil || id == "" || p.ThreadID != d.session.ThreadID || t.id != "" && t.id != id {
		if m.ID != nil {
			return d.rpc.respondLater(rpcFrame{ID: m.ID, Error: &engineRPCError{-32602, "request outside active turn"}})
		}
		return nil
	}
	t.id = id
	switch m.Method {
	case codexApproval, codexQuestion:
		key := nativeIDKey(m.ID)
		if len(d.pending) >= 256 {
			return errors.New("too many pending engine requests")
		}
		if _, ok := d.pending[key]; ok {
			return errors.New("duplicate pending server request ID")
		}
		if err := d.checkInputSize(m.Params); err != nil {
			return err
		}
		req := InputRequest{d.header(id), InputDetails{m.ID, m.Method, m.Params}, "requested"}
		d.pending[key] = &engineInput{event: req}
		d.emit(cloneInput(req))
	case "turn/started":
		t.started = true
		d.scheduleInterrupt(t)
	case "item/commandExecution/outputDelta", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		// Only a local timestamp. Keep high-volume output out of the ledger.
		if p.Delta != "" {
			t.lastProgress = time.Now()
		}
	case "item/agentMessage/delta":
		d.emit(Delta{d.header(id), p.ItemID, p.Delta})
	case "turn/plan/updated":
		if steps, summary := parsePlanPayload(m.Params); len(steps) > 0 {
			d.emit(PlanUpdate{EventHeader: d.header(id), Steps: steps, Summary: summary})
		}
	case "item/started", "item/completed":
		var item codexTurnItem
		if err := json.Unmarshal(p.Item, &item); err != nil {
			return nil
		}
		if m.Method == "item/completed" {
			t.completedItem(item)
		}
		if codexToolItem(item.Type) {
			d.emit(ToolActivity{d.header(id), item.ID, item.Type, strings.TrimPrefix(m.Method, "item/"), p.Item})
		}
		if steps, summary := extractCodexItemPlan(item.Type, p.Item); len(steps) > 0 {
			d.emit(PlanUpdate{EventHeader: d.header(id), Steps: steps, Summary: summary})
		}
	case "thread/tokenUsage/updated":
		t.usage = d.normalizeTokenUsage(p.TokenUsage)
		if u := t.usage; u != nil {
			limits := d.routerLimits.apply(routerUsageFromEngine(u))
			if (u.ModelContextWindow == nil || *u.ModelContextWindow <= 0) && limits.Window > 0 {
				window := int64(limits.Window)
				u.ModelContextWindow = &window
			}
			u.AutoCompactWindow = limits.AutoCompactWindow
		}
	case "turn/completed":
		t.cancel()
		d.turn = nil
		for _, req := range d.pending {
			if req.answered {
				continue
			}
			event := cloneInput(req.event)
			event.EventHeader = d.header(id)
			event.Phase = "withdrawn"
			d.emit(event)
		}
		clear(d.pending)
		// A new item shape must not prevent the enclosing turn from settling.
		var items []json.RawMessage
		if json.Unmarshal(p.Turn.Items, &items) == nil {
			for _, raw := range items {
				var item codexTurnItem
				if json.Unmarshal(raw, &item) == nil {
					t.completedItem(item)
				} else {
					t.unphasedText = ""
				}
			}
		}
		d.emit(TurnCompleted{EventHeader: d.header(id), Status: p.Turn.Status, RunInfo: d.run, Usage: t.usage, Error: p.Turn.Error, FinalText: firstNonEmpty(t.finalText, t.unphasedText)})
	}
	return nil
}

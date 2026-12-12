package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const piUI = "extension_ui_request"

type PiRpcDriver struct {
	*stdioEngine
	command               func(...string) *exec.Cmd
	text                  strings.Builder
	itemID, reason, cause string
	cumulative            TokenCounts
}

func NewPiRpcDriver(executable string) *PiRpcDriver {
	return &PiRpcDriver{stdioEngine: newStdioEngine(), command: func(args ...string) *exec.Cmd {
		cmd := exec.Command(firstNonEmpty(executable, "pi"), args...)
		if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(cmd.Path), ".cmd") {
			dir := filepath.Dir(cmd.Path)
			for _, path := range []string{"pi-launcher.js", "node_modules/@earendil-works/pi-coding-agent/dist/cli.js", "node_modules/@mariozechner/pi-coding-agent/dist/cli.js"} {
				launcher := filepath.Join(dir, path)
				if isFile(launcher) {
					return exec.Command("node", append([]string{launcher}, args...)...)
				}
			}
			cmd.Err = errors.New("cannot locate the Pi JavaScript launcher beside " + cmd.Path)
		}
		return cmd
	}}
}
func (*PiRpcDriver) Caps() Capabilities {
	return Capabilities{Resume: true, Interrupt: true, UserInput: true}
}

// Pi uses flat NDJSON records and string command IDs. Only locally issued
// command IDs are converted. Extension dialog IDs remain opaque JSON.
func decodePiFrame(line []byte) (rpcFrame, error) {
	var header struct{ Type string }
	if err := json.Unmarshal(line, &header); err != nil {
		return rpcFrame{}, err
	}
	if header.Type == "" {
		return rpcFrame{}, errors.New("Pi event missing type")
	}
	if header.Type != "response" {
		return rpcFrame{Method: header.Type, Params: bytes.Clone(line)}, nil
	}
	var f struct {
		Error    json.RawMessage
		ID, Data json.RawMessage
		Success  *bool
	}
	if err := json.Unmarshal(line, &f); err != nil {
		return rpcFrame{}, err
	}
	var id string
	if json.Unmarshal(f.ID, &id) != nil || f.Success == nil {
		return rpcFrame{}, errors.New("invalid Pi command response")
	}
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return rpcFrame{}, fmt.Errorf("unexpected Pi command ID %q", id)
	}
	frame := rpcFrame{ID: json.RawMessage(id), Result: f.Data}
	if !*f.Success {
		frame.Result = nil
		var message string
		json.Unmarshal(f.Error, &message)
		frame.Error = &engineRPCError{-1, firstNonEmpty(message, "Pi command rejected")}
	} else if frame.Result == nil {
		frame.Result = json.RawMessage("null")
	}
	return frame, nil
}
func encodePiFrame(f rpcFrame) ([]byte, error) {
	p := map[string]json.RawMessage{}
	if len(f.Params) > 0 {
		if err := json.Unmarshal(f.Params, &p); err != nil {
			return nil, err
		}
	}
	if p == nil {
		p = map[string]json.RawMessage{}
	}
	p["type"], _ = json.Marshal(f.Method)
	if f.ID != nil {
		p["id"], _ = json.Marshal(string(f.ID))
	}
	return json.Marshal(p)
}
func piArgs(s OpenSpec) ([]string, error) {
	if s.Mode != "" || s.Sandbox != "" && s.Sandbox != "danger-full-access" {
		return nil, errors.New("Pi RPC cannot enforce the requested mode or sandbox")
	}
	args := []string{"--mode", "rpc"}
	switch s.ApprovalPolicy {
	case "", "on-request":
		args = append(args, "--no-approve")
	case "never":
		if s.Sandbox != "danger-full-access" {
			return nil, errors.New("Pi project trust requires explicit full access")
		}
		args = append(args, "--approve")
	default:
		return nil, fmt.Errorf("unsupported Pi approval policy %q", s.ApprovalPolicy)
	}
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	if s.Effort != "" {
		if !contains(piThinkingLevels, s.Effort) {
			return nil, fmt.Errorf("unsupported Pi thinking level %q", s.Effort)
		}
		args = append(args, "--thinking", s.Effort)
	}
	if s.ThreadID != "" {
		args = append(args, "--session", s.ThreadID)
	}
	return args, nil
}
func (d *PiRpcDriver) Open(ctx context.Context, s OpenSpec) (SessionRef, error) {
	args, err := piArgs(s)
	if err != nil {
		return SessionRef{}, err
	}
	cmd := d.command(args...)
	cmd.Dir = s.Cwd
	r, err := d.start(ctx, s, cmd, true, d.onFrame)
	if err != nil {
		return SessionRef{}, err
	}
	defer close(d.openDone)
	var state struct {
		SessionID, ThinkingLevel  string
		Model                     struct{ ID, Provider string }
		IsStreaming, IsCompacting bool
		PendingMessageCount       int
	}
	err = r.call(ctx, "get_state", struct{}{}, &state)
	if err != nil {
		err = fmt.Errorf("pi --mode rpc get_state: %w", err)
	} else if state.IsStreaming || state.IsCompacting || state.PendingMessageCount != 0 {
		err = errors.New("Pi session is already busy")
	}
	return d.opened(s, state.SessionID, RunInfo{Model: state.Model.ID, ModelProvider: state.Model.Provider, ReasoningEffort: state.ThinkingLevel}, err)
}
func (d *PiRpcDriver) Send(ctx context.Context, s SendSpec) (TurnRef, error) {
	return d.sendPrompt(ctx, s, "prompt", map[string]string{"message": s.Text}, func() {
		d.text.Reset()
		d.itemID = uuid4()
		d.reason = ""
		d.cause = ""
	}, func(reply rpcReply) {
		var ack struct{ Disposition string }
		if err := json.Unmarshal(reply.data, &ack); err != nil {
			d.complete("failed", "", nil, err.Error())
			return
		}
		switch ack.Disposition {
		case "handled":
			d.complete("completed", d.text.String(), d.turn.usage, "")
		case "queued", "started": // Completion arrives as agent_settled.
		default:
			d.complete("failed", "", nil, "unexpected Pi prompt disposition: "+ack.Disposition)
		}
	})
}
func (d *PiRpcDriver) Interrupt(ctx context.Context, t TurnRef) error {
	d.mu.Lock()
	if !d.active(t) {
		d.mu.Unlock()
		return errors.New("stale Pi turn")
	}
	ch, forget, err := d.rpc.request(ctx, "abort", struct{}{})
	d.mu.Unlock()
	if err != nil {
		return err
	}
	defer forget()
	select {
	case reply := <-ch:
		return reply.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type piDialog struct {
	ID                     json.RawMessage
	Method, Title, Message string
	Options                []string
}

func piAnswer(e InputRequest, a AnswerSpec) (rpcFrame, error) {
	var ui piDialog
	if err := json.Unmarshal(e.Params, &ui); err != nil {
		return rpcFrame{}, err
	}
	p := map[string]any{"id": e.NativeID}
	switch {
	case a.Decision == "cancel":
		p["cancelled"] = true
	case ui.Method == "confirm":
		if a.Decision != "accept" && a.Decision != "decline" {
			return rpcFrame{}, errors.New("Pi confirm requires accept or decline")
		}
		p["confirmed"] = a.Decision == "accept"
	default:
		vals := a.Answers["value"]
		if len(vals) != 1 {
			return rpcFrame{}, errors.New("expected one Pi dialog value")
		}
		if ui.Method == "select" && !contains(ui.Options, vals[0]) {
			return rpcFrame{}, errors.New("unknown Pi select option")
		}
		p["value"] = vals[0]
	}
	raw, err := json.Marshal(p)
	return rpcFrame{Method: "extension_ui_response", Params: raw}, err
}
func (d *PiRpcDriver) Answer(ctx context.Context, a AnswerSpec) error {
	return d.answer(ctx, a, piAnswer)
}

type piAssistantMessage struct {
	Role, Model, Provider, StopReason, ErrorMessage string
	Content                                         json.RawMessage
	Usage                                           *struct{ Input, Output, CacheRead, CacheWrite, TotalTokens int64 }
}

func (d *PiRpcDriver) onFrame(f rpcFrame) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f.Method == piUI {
		var ui piDialog
		err := json.Unmarshal(f.Params, &ui)
		switch ui.Method {
		case "confirm", "input", "editor", "select":
		default:
			return nil
		}
		if !validRPCID(ui.ID) {
			return nil
		}
		f.ID = ui.ID
		if err != nil || d.turn == nil || d.closing {
			raw, err := json.Marshal(map[string]any{"id": ui.ID, "cancelled": true})
			if err != nil {
				return err
			}
			return d.rpc.respondLater(rpcFrame{Method: "extension_ui_response", Params: raw})
		}
		return d.input(f, piUI)
	}
	if d.turn == nil || d.closing {
		return nil
	}
	switch f.Method {
	case "message_start", "message_update", "message_end", "tool_execution_start", "tool_execution_update", "tool_execution_end", "agent_settled":
	default:
		return nil
	}
	var e struct {
		ToolCallID, ToolName  string
		Aborted               bool
		Message               piAssistantMessage
		AssistantMessageEvent struct{ Type, Delta string }
	}
	if err := json.Unmarshal(f.Params, &e); err != nil {
		return nil
	}
	id := d.turn.id
	switch f.Method {
	case "message_start":
		if e.Message.Role == "assistant" {
			d.text.Reset()
			d.itemID = uuid4()
			d.reason = ""
			d.cause = ""
		}
	case "message_update":
		if e.AssistantMessageEvent.Type == "text_delta" {
			text := e.AssistantMessageEvent.Delta
			d.text.WriteString(text)
			d.emit(Delta{d.header(id), d.itemID, text})
		}
	case "message_end":
		m := e.Message
		if m.Role != "assistant" {
			return nil
		}
		var blocks []struct{ Type, Text string }
		// Retain streamed text when the final content has an unknown shape.
		if err := json.Unmarshal(m.Content, &blocks); err == nil && blocks != nil {
			d.text.Reset()
			for _, b := range blocks {
				if b.Type == "text" {
					d.text.WriteString(b.Text)
				}
			}
		}
		d.reason, d.cause = m.StopReason, m.ErrorMessage
		d.run.Model = firstNonEmpty(m.Model, d.run.Model)
		d.run.ModelProvider = firstNonEmpty(m.Provider, d.run.ModelProvider)
		if u := m.Usage; u != nil {
			last := TokenCounts{InputTokens: u.Input, CachedInputTokens: u.CacheRead, CacheWriteInputTokens: u.CacheWrite, OutputTokens: u.Output, TotalTokens: u.TotalTokens}
			d.cumulative.InputTokens += last.InputTokens
			d.cumulative.CachedInputTokens += last.CachedInputTokens
			d.cumulative.CacheWriteInputTokens += last.CacheWriteInputTokens
			d.cumulative.OutputTokens += last.OutputTokens
			d.cumulative.TotalTokens += last.TotalTokens
			d.turn.usage = &Usage{Last: last, Total: d.cumulative}
		}
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		phase := map[string]string{"tool_execution_start": "started", "tool_execution_update": "updated", "tool_execution_end": "completed"}[f.Method]
		d.emit(ToolActivity{d.header(id), e.ToolCallID, e.ToolName, phase, f.Params})
	case "agent_settled":
		status := "completed"
		if e.Aborted || d.reason == "aborted" {
			status = "interrupted"
		} else if d.reason == "error" {
			status = "failed"
		} else if d.reason != "stop" {
			status = "unconfirmed"
			d.cause = "Pi RPC v1 stopReason: " + clip(d.reason, 128)
		}
		d.complete(status, d.text.String(), d.turn.usage, d.cause)
	}
	return nil
}

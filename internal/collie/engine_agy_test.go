package collie

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Run the platform's real process-tree owner with a wire peer in TestMain.
func phaseBCommand(mode, dir string) func(...string) *exec.Cmd {
	return func(args ...string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), mockEngineEnv+"="+mode, "COLLIE_TEST_ENGINE_DIR="+dir)
		return cmd
	}
}
func phaseBDriver(kind, scenario, dir string) EngineDriver {
	d := NewAgyAcpDriver("")
	d.command = phaseBCommand("acp-"+scenario, dir)
	return d
}
func mockDescendant() error {
	cmd := phaseBCommand("descendant", os.Getenv("COLLIE_TEST_ENGINE_DIR"))()
	if err := cmd.Start(); err != nil {
		return err
	}
	return waitMockFile(os.Getenv("COLLIE_TEST_ENGINE_DIR"), "listener")
}

func mockACP(mode string) error {
	if !slices.Equal(os.Args[1:3], []string{"acp", "--stdio"}) {
		return errors.New("ACP launch flags")
	}
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 4096), engineRPCLineLimit)
	enc := json.NewEncoder(os.Stdout)
	send := func(v any) {
		if err := enc.Encode(v); err != nil {
			panic(err)
		}
	}
	reply := func(id json.RawMessage, v any) { send(map[string]any{"jsonrpc": "2.0", "id": id, "result": v}) }
	update := func(fields any) {
		send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": fixtureNativeThread, "update": fields}})
	}
	chunk := func(value string) {
		update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": value}})
	}
	var prompt json.RawMessage
	var rounds int
	var formSent bool
	config := map[string]string{"model": "mock-model", "thought_level": "high", "mode": "default"}
	options := func() []map[string]string {
		var opts []map[string]string
		for key, v := range config {
			opts = append(opts, map[string]string{"id": key, "category": key, "currentValue": v})
		}
		return opts
	}
	for scan.Scan() {
		var f rpcFrame
		if err := json.Unmarshal(scan.Bytes(), &f); err != nil {
			return err
		}
		if f.Version != "2.0" {
			return errors.New("missing ACP JSON-RPC version")
		}
		var p struct {
			ProtocolVersion                 int
			SessionID, Cwd, ConfigID, Value string
			McpServers                      []any
			Prompt                          []struct{ Type, Text string }
		}
		if len(f.Params) > 0 {
			if err := json.Unmarshal(f.Params, &p); err != nil {
				return err
			}
		}
		switch f.Method {
		case "initialize":
			if p.ProtocolVersion != 1 {
				return errors.New("wrong ACP protocol")
			}
			version := 1
			if mode == "acp-version" {
				version = 2
			}
			caps := map[string]any{"loadSession": true}
			if mode == "acp-images" {
				caps["promptCapabilities"] = map[string]bool{"image": true}
			}
			if mode != "acp-load" {
				caps["sessionCapabilities"] = map[string]any{"resume": struct{}{}}
			}
			reply(f.ID, map[string]any{"protocolVersion": version, "agentCapabilities": caps})
		case "session/new", "session/load", "session/resume":
			wd, _ := os.Getwd()
			if !strings.EqualFold(filepath.Clean(wd), p.Cwd) || p.McpServers == nil {
				return errors.New("ACP cwd/MCP mismatch")
			}
			if (mode == "acp-load" && f.Method != "session/load") || (mode == "acp-resume" && f.Method != "session/resume") {
				return errors.New("wrong ACP resume method")
			}
			out := map[string]any{"configOptions": options()}
			if f.Method == "session/new" {
				out["sessionId"] = fixtureNativeThread
			} else if p.SessionID != fixtureNativeThread {
				return errors.New("wrong resume ID")
			}
			reply(f.ID, out)
		case "session/set_config_option":
			config[p.ConfigID] = p.Value
			reply(f.ID, map[string]any{"configOptions": options()})
		case "session/prompt":
			if mode == "acp-images" || mode == "acp-text" {
				if err := os.WriteFile(filepath.Join(os.Getenv("COLLIE_TEST_ENGINE_DIR"), "frame"), f.Params, 0600); err != nil {
					return err
				}
				reply(f.ID, map[string]string{"stopReason": "end_turn"})
				continue
			}
			if p.SessionID != fixtureNativeThread || len(p.Prompt) != 1 || p.Prompt[0].Type != "text" {
				return errors.New("wrong ACP prompt")
			}
			prompt = f.ID
			rounds++
			if mode == "acp-limit" {
				reply(prompt, map[string]string{"stopReason": "max_tokens"})
				continue
			}
			if mode == "acp-crash" {
				if err := mockDescendant(); err != nil {
					return err
				}
				return errors.New("mock crash")
			}
			if mode == "acp-content" {
				update(json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"read-1","kind":"read","status":"pending","rawInput":{"path":"file.go"},"locations":[{"path":"file.go"}]}`))
				update(json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"read-1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"tool output"}}],"rawOutput":["ok"],"locations":"file.go"}`))
				send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": []any{}})
				update([]any{"unknown update shape"})
				update(map[string]any{"sessionUpdate": "future_update", "status": []int{1}})
				update(map[string]any{"sessionUpdate": "usage_update", "used": "unknown"})
				chunk("result ")
				update(json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":[{"type":"text","text":"from "},{"type":"image","text":"ignore"},{"type":"text","text":[]},{"type":"content","content":{"type":"text","text":"blocks"}}]}`))
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": "!"})
				reply(prompt, map[string]string{"stopReason": "end_turn"})
				continue
			}
			update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool", "kind": "read", "status": "pending"})
			chunk("result ")
			chunk(fmt.Sprint(rounds))
			if mode == "acp-form" {
				formSent = true
				send(map[string]any{"jsonrpc": "2.0", "id": "0", "method": acpForm, "params": map[string]any{"sessionId": fixtureNativeThread, "mode": "form", "message": "How many?", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"count": map[string]string{"type": "integer"}}, "required": []string{"count"}}}})
				continue
			}
			if mode == "acp-dialog" && rounds == 1 {
				send(map[string]any{"jsonrpc": "2.0", "id": 0, "method": acpPermission, "params": map[string]any{"sessionId": fixtureNativeThread, "toolCall": map[string]string{"title": "Read file"}, "options": []map[string]string{{"optionId": "once", "kind": "allow_once"}, {"optionId": "always", "kind": "allow_always"}}}})
				continue
			}
			if mode == "acp-dialog" && rounds == 2 {
				continue
			}
			reply(prompt, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 42}})
		case "session/cancel":
			if f.ID != nil || p.SessionID != fixtureNativeThread {
				return errors.New("wrong ACP cancel")
			}
			reply(prompt, map[string]string{"stopReason": "cancelled"})
		case "":
			if formSent && string(f.ID) == strconvQuote("0") {
				var form struct {
					Action  string
					Content struct{ Count int }
				}
				if err := json.Unmarshal(f.Result, &form); err != nil || form.Action != "accept" || form.Content.Count != 2 {
					return errors.New("wrong ACP form answer")
				}
				reply(prompt, map[string]string{"stopReason": "end_turn"})
				continue
			}
			if string(f.ID) != "0" {
				return errors.New("wrong native ACP ID")
			}
			var r struct {
				Outcome struct{ Outcome, OptionID string }
			}
			if json.Unmarshal(f.Result, &r) != nil || r.Outcome.Outcome != "selected" || r.Outcome.OptionID != "once" {
				return errors.New("wrong ACP permission reply")
			}
			reply(prompt, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 42}})
		default:
			return fmt.Errorf("unexpected ACP method %q", f.Method)
		}
	}
	return scan.Err()
}

func TestACPUpdateContentVariants(t *testing.T) {
	ctx := engineTestContext(t)
	dir := t.TempDir()
	d := phaseBDriver("agy", "content", dir)
	defer d.Close(ctx)
	ref, err := d.Open(ctx, OpenSpec{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[Ready](t, ctx, d)
	turn, err := d.Send(ctx, SendSpec{SessionRef: ref, Text: "read file.go"})
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"started", "completed"} {
		e := nextEngineEvent[ToolActivity](t, ctx, d)
		if e.TurnRef != turn || e.ItemID != "read-1" || e.Phase != phase {
			t.Fatal(e)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(e.Item, &fields); err != nil {
			t.Fatal(err)
		}
		if phase == "started" && (string(fields["rawInput"]) != `{"path":"file.go"}` || string(fields["locations"]) != `[{"path":"file.go"}]`) {
			t.Fatalf("tool input changed: %s", e.Item)
		}
		if phase == "completed" && (string(fields["rawOutput"]) != `["ok"]` || string(fields["content"]) != `[{"type":"content","content":{"type":"text","text":"tool output"}}]`) {
			t.Fatalf("tool output changed: %s", e.Item)
		}
	}
	for _, want := range []string{"result ", "from blocks", "!"} {
		if e := nextEngineEvent[Delta](t, ctx, d); e.Text != want || e.TurnRef != turn {
			t.Fatalf("delta = %#v, want %q", e, want)
		}
	}
	if e := nextEngineEvent[TurnCompleted](t, ctx, d); e.TurnRef != turn || e.Status != "completed" || e.FinalText != "result from blocks!" {
		t.Fatal(e)
	}
}

func TestPhaseBOpenAndResume(t *testing.T) {
	for _, kind := range []string{"agy"} {
		for _, scenario := range []string{"new", "resume", "load"} {
			t.Run(kind+"/"+scenario, func(t *testing.T) {
				ctx := engineTestContext(t)
				dir := t.TempDir()
				d := phaseBDriver(kind, scenario, dir)
				defer d.Close(ctx)
				s := OpenSpec{WorkerID: "w", Cwd: dir, Model: "chosen", Effort: "low"}
				if scenario != "new" {
					s.ThreadID = fixtureNativeThread
				}
				if kind == "agy" {
					s.Mode = "plan"
				}
				ref, err := d.Open(ctx, s)
				if err != nil {
					t.Fatal(err)
				}
				e := nextEngineEvent[Ready](t, ctx, d)
				if ref.ThreadID != fixtureNativeThread || e.SessionRef != ref || e.RunInfo.Model != "chosen" || e.RunInfo.ReasoningEffort != "low" {
					t.Fatal(ref, e)
				}
			})
		}
	}
}

func TestAgy1530CombinedModelAndSeparateThoughtLevel(t *testing.T) {
	// Captured from /root/.local/bin/agy 1.5.30 session/new. The server lists
	// effective IDs under models, but its model config accepts base IDs only.
	const sessionNew = `{"sessionId":"redacted","models":{"availableModels":[{"modelId":"gemini-4-neon-high","name":"Gemini 4 Neon (High)"},{"modelId":"gemini-4-neon-medium","name":"Gemini 4 Neon (Medium)"},{"modelId":"gemini-4-neon-low","name":"Gemini 4 Neon (Low)"}],"currentModelId":"gemini-4-neon-high"},"configOptions":[{"id":"model","category":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon"},{"value":"gemini-4-carbon"}]},{"id":"thought_level","category":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"medium"},{"value":"high"},{"value":"xhigh"}]},{"id":"mode","category":"mode","currentValue":"default","options":[{"value":"default"}]}]}`
	var session acpSession
	if err := json.Unmarshal([]byte(sessionNew), &session); err != nil {
		t.Fatal(err)
	}
	preflight := ModelInfo{Kind: "agy", Models: []ModelOpt{{ID: "gemini-4-neon-high"}, {ID: "gemini-4-neon-medium"}, {ID: "gemini-4-neon-low"}}}
	for _, input := range []struct {
		model, effort string
	}{
		{model: "gemini-4-neon", effort: "medium"}, // explicit effort
		{model: "gemini-4-neon"},                   // default effort resolution
	} {
		model, effort, err := preflight.resolve(input.model, input.effort)
		if err != nil {
			t.Fatal(err)
		}
		if model != "gemini-4-neon-medium" || effort != "medium" {
			t.Fatalf("preflight.resolve(%q, %q) = (%q, %q)", input.model, input.effort, model, effort)
		}
		model, effort, combined := session.resolveModel(model, effort)
		if model != "gemini-4-neon" || effort != "medium" || combined {
			t.Fatalf("ACP resolveModel(%q, %q) = (%q, %q, %v)", input.model, input.effort, model, effort, combined)
		}
	}
}

func TestPhaseBInputAndInterrupt(t *testing.T) {
	for _, kind := range []string{"agy"} {
		t.Run(kind, func(t *testing.T) {
			ctx := engineTestContext(t)
			dir := t.TempDir()
			d := phaseBDriver(kind, "dialog", dir)
			defer d.Close(ctx)
			s, err := d.Open(ctx, OpenSpec{Cwd: dir, WorkerID: "worker", Epoch: 14})
			if err != nil {
				t.Fatal(err)
			}
			nextEngineEvent[Ready](t, ctx, d)
			for i := 1; i <= 3; i++ {
				turn, err := d.Send(ctx, SendSpec{SessionRef: s, Text: "task"})
				if err != nil {
					t.Fatal(err)
				}
				if e := nextEngineEvent[ToolActivity](t, ctx, d); e.ItemID != "tool" || e.TurnRef != turn {
					t.Fatal(e)
				}
				if e := nextEngineEvent[Delta](t, ctx, d); e.Text != "result " {
					t.Fatal(e)
				}
				nextEngineEvent[Delta](t, ctx, d)
				if i == 1 {
					e := nextEngineEvent[InputRequest](t, ctx, d)
					choice, native := "once", "0"
					if string(e.NativeID) != native || e.Epoch != 14 {
						t.Fatal(e)
					}
					a, err := engineChoice(&e, choice)
					if err != nil {
						t.Fatal(err)
					}
					stale := a
					stale.Epoch--
					if d.Answer(ctx, stale) == nil {
						t.Fatal("stale answer accepted")
					}
					snap, err := d.Snapshot(ctx)
					if err != nil || len(snap.Pending) != 1 {
						t.Fatal(snap, err)
					}
					if err = d.Answer(ctx, a); err != nil {
						t.Fatal(err)
					}
					if d.Answer(ctx, a) == nil {
						t.Fatal("duplicate answer accepted")
					}
					if resolved := nextEngineEvent[InputRequest](t, ctx, d); resolved.Phase != "resolved" {
						t.Fatal(resolved)
					}
				} else if i == 2 {
					if err := d.Interrupt(ctx, turn); err != nil {
						t.Fatal(err)
					}
				}
				completed := nextEngineEvent[TurnCompleted](t, ctx, d)
				if completed.TurnRef != turn {
					t.Fatal(completed)
				}
				if i != 2 && (completed.Status != "completed" || completed.FinalText != fmt.Sprint("result ", i) || completed.Usage == nil || completed.Usage.Last.TotalTokens != 42) {
					t.Fatal(completed)
				}
				if i == 2 && completed.Status != "interrupted" {
					t.Fatal(completed)
				}
			}
		})
	}
}
func TestPhaseBProcessCrash(t *testing.T) {
	for _, kind := range []string{"agy"} {
		t.Run(kind, func(t *testing.T) {
			ctx := engineTestContext(t)
			dir := t.TempDir()
			d := phaseBDriver(kind, "crash", dir)
			defer d.Close(ctx)
			s, err := d.Open(ctx, OpenSpec{Cwd: dir})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = d.Send(ctx, SendSpec{SessionRef: s, Text: "task"}); err != nil {
				t.Fatal(err)
			}
			var fault bool
		loop:
			for {
				select {
				case e, ok := <-d.Events():
					if !ok {
						break loop
					}
					if f, ok := e.(Fault); ok && f.Code == "transport_closed" {
						fault = true
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if !fault {
				t.Fatal("missing transport fault")
			}
			addr, err := os.ReadFile(filepath.Join(dir, "listener"))
			if err != nil {
				t.Fatal(err)
			}
			// Closing a Windows job initiates asynchronous termination.
			deadline := time.Now().Add(2 * time.Second)
			for {
				conn, err := net.DialTimeout("tcp", string(addr), 100*time.Millisecond)
				if err != nil {
					break
				}
				conn.Close()
				if time.Now().After(deadline) {
					t.Fatal("descendant survived job/process-group cleanup")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
func TestACPVersionFailure(t *testing.T) {
	ctx := engineTestContext(t)
	dir := t.TempDir()
	d := phaseBDriver("agy", "version", dir)
	defer d.Close(ctx)
	_, err := d.Open(ctx, OpenSpec{Cwd: dir})
	if err == nil || !strings.Contains(err.Error(), "initialize") || !strings.Contains(err.Error(), "protocolVersion 2") {
		t.Fatal(err)
	}
}

func TestACPForm(t *testing.T) {
	ctx := engineTestContext(t)
	dir := t.TempDir()
	d := phaseBDriver("agy", "form", dir)
	defer d.Close(ctx)
	ref, err := d.Open(ctx, OpenSpec{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[Ready](t, ctx, d)
	if _, err = d.Send(ctx, SendSpec{SessionRef: ref, Text: "work"}); err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[ToolActivity](t, ctx, d)
	nextEngineEvent[Delta](t, ctx, d)
	nextEngineEvent[Delta](t, ctx, d)
	e := nextEngineEvent[InputRequest](t, ctx, d)
	if string(e.NativeID) != strconvQuote("0") || !strings.Contains(enginePrompt(&e), "How many?") {
		t.Fatal(e)
	}
	if _, err := engineChoice(&e, "two"); err == nil {
		t.Fatal("invalid integer accepted")
	}
	a, err := engineChoice(&e, "2")
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Answer(ctx, a); err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[InputRequest](t, ctx, d)
	if done := nextEngineEvent[TurnCompleted](t, ctx, d); done.Status != "completed" {
		t.Fatal(done)
	}
}

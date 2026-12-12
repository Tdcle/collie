package collie

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
)

func mockPi(mode string) error {
	if !slices.Equal(os.Args[1:3], []string{"--mode", "rpc"}) {
		return errors.New("Pi launch flags")
	}
	arg := func(key, def string) string {
		if i := slices.Index(os.Args, key); i >= 0 {
			return os.Args[i+1]
		}
		return def
	}
	if mode == "pi-resume" && arg("--session", "") != fixtureNativeThread {
		return errors.New("wrong Pi resume argv")
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(v any) {
		if err := enc.Encode(v); err != nil {
			panic(err)
		}
	}
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 4096), engineRPCLineLimit)
	rounds := 0
	var promptID json.RawMessage
	end := func(aborted bool) { send(map[string]any{"type": "agent_settled", "aborted": aborted}) }
	for scan.Scan() {
		var p struct {
			ID                   json.RawMessage
			Type, Message, Value string
		}
		if err := json.Unmarshal(scan.Bytes(), &p); err != nil {
			return err
		}
		ack := func(data any) {
			send(map[string]any{"type": "response", "command": p.Type, "id": p.ID, "success": true, "data": data})
		}
		if len(p.ID) < 2 || p.ID[0] != '"' {
			return errors.New("Pi needs string IDs")
		}
		switch p.Type {
		case "get_state":
			ack(map[string]any{"sessionId": fixtureNativeThread, "model": map[string]string{"id": arg("--model", "mock-model"), "provider": "mock"}, "thinkingLevel": arg("--thinking", "high")})
		case "prompt":
			if p.Message == "" {
				return errors.New("empty Pi prompt")
			}
			if mode == "pi-handled" {
				promptID = p.ID
				send(map[string]any{"type": piUI, "method": "input", "id": "0", "title": "value"})
				continue
			}
			ack(map[string]string{"disposition": "started"})
			rounds++
			if mode == "pi-timeout" {
				send(map[string]any{"type": "message_end", "message": map[string]any{
					"role": "assistant", "stopReason": "error", "errorMessage": "fetch failed: Connect Timeout Error (timeout: 10000ms) (UND_ERR_CONNECT_TIMEOUT)",
					"usage": map[string]int{"input": 0, "output": 0, "totalTokens": 0}, "content": []any{},
				}})
				end(false)
				continue
			}
			if mode == "pi-crash" {
				if err := mockDescendant(); err != nil {
					return err
				}
				return errors.New("mock crash")
			}
			if mode == "pi-variants" {
				send(map[string]any{"type": "future_event", "success": "unknown"})
				send(map[string]any{"type": piUI, "method": "notify", "message": []string{"notice"}})
				send(map[string]any{"type": "message_update", "assistantMessageEvent": []any{}})
				send(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": "streamed"}})
				send(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "error", "errorMessage": "tool failed", "content": map[string]int{"unknown": 1}}})
				end(false)
				continue
			}
			// A low-level run fails, then recovers. Its agent_end cannot settle this prompt.
			send(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "error", "errorMessage": "retry me", "content": []any{}}})
			send(map[string]any{"type": "agent_end", "willRetry": true})
			send(map[string]any{"type": "tool_execution_start", "toolCallId": "tool", "toolName": "read"})
			send(map[string]any{"type": "message_start", "message": map[string]string{"role": "assistant"}})
			for _, text := range []string{"result ", fmt.Sprint(rounds)} {
				send(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": text}})
			}
			send(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": []map[string]string{{"type": "text", "text": fmt.Sprint("result ", rounds)}}, "usage": map[string]int{"totalTokens": 42}}})
			send(map[string]any{"type": "agent_end", "willRetry": false})
			send(map[string]any{"type": "extension_ui_request", "id": "notice", "method": "notify", "message": "active"})
			if mode == "pi-dialog" && rounds <= 2 {
				if rounds == 1 {
					send(map[string]any{"type": "extension_ui_request", "id": "0", "method": "select", "options": []string{"red", "blue"}, "title": "Pick a colour"})
				}
				continue
			}
			end(false)
		case "extension_ui_response":
			if string(p.ID) != strconvQuote("0") || p.Value != "blue" {
				return errors.New("wrong Pi UI response")
			}
			if mode == "pi-handled" {
				send(map[string]any{"type": "response", "id": promptID, "command": "prompt", "success": true, "data": map[string]string{"disposition": "handled"}})
			} else {
				end(false)
			}
		case "abort":
			end(true)
			ack(nil)
		default:
			return fmt.Errorf("unexpected Pi command %q", p.Type)
		}
	}
	return scan.Err()
}
func TestPhaseBPermissionCeilings(t *testing.T) {
	for _, s := range []OpenSpec{{ApprovalPolicy: "unknown"}, {ApprovalPolicy: "never", Sandbox: "read-only"}, {Sandbox: "workspace-write"}} {
		if _, err := piArgs(s); err == nil {
			t.Fatal(s)
		}
		if _, err := acpArgs(s); err == nil {
			t.Fatal(s)
		}
	}
	if _, err := acpArgs(OpenSpec{Mode: "auto"}); err == nil {
		t.Fatal("unattended mode without permission")
	}
	for _, row := range []struct {
		spec    OpenSpec
		pi, agy string
	}{{OpenSpec{}, "--no-approve", ""}, {OpenSpec{ApprovalPolicy: "never", Sandbox: "danger-full-access"}, "--approve", "--dangerously-skip-permissions"}} {
		pi, err := piArgs(row.spec)
		if err != nil || !slices.Contains(pi, row.pi) {
			t.Fatal(pi, err)
		}
		agy, err := acpArgs(row.spec)
		if err != nil || strings.Join(agy[2:], " ") != row.agy {
			t.Fatal(agy, err)
		}
	}
}

func TestPiNotificationVariants(t *testing.T) {
	ctx := engineTestContext(t)
	dir := t.TempDir()
	d := phaseBDriver("pi", "variants", dir)
	defer d.Close(ctx)
	ref, err := d.Open(ctx, OpenSpec{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[Ready](t, ctx, d)
	turn, err := d.Send(ctx, SendSpec{ref, "task"})
	if err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[Delta](t, ctx, d)
	if e := nextEngineEvent[TurnCompleted](t, ctx, d); e.TurnRef != turn || e.Status != "failed" || e.FinalText != "streamed" {
		t.Fatal(e)
	}
}

func TestPiDialogBeforePromptAck(t *testing.T) {
	ctx := engineTestContext(t)
	dir := t.TempDir()
	d := phaseBDriver("pi", "handled", dir)
	defer d.Close(ctx)
	ref, err := d.Open(ctx, OpenSpec{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[Ready](t, ctx, d)
	turn, err := d.Send(ctx, SendSpec{ref, "/rpc-input"})
	if err != nil {
		t.Fatal(err)
	}
	e := nextEngineEvent[InputRequest](t, ctx, d)
	a, err := engineChoice(&e, "blue")
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Answer(ctx, a); err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[InputRequest](t, ctx, d)
	if done := nextEngineEvent[TurnCompleted](t, ctx, d); done.TurnRef != turn || done.Status != "completed" {
		t.Fatal(done)
	}
}

func TestPhaseBFrameLimits(t *testing.T) {
	for _, pi := range []bool{false, true} {
		var out bytes.Buffer
		r := newEngineRPC(&out)
		r.pi = pi
		input, w := io.Pipe()
		r.start(input, func(rpcFrame) error { return nil })
		write := func(n int) error {
			raw, err := json.Marshal(map[string]string{"message": strings.Repeat("x", n)})
			if err != nil {
				return err
			}
			return r.write(context.Background(), rpcFrame{Method: "prompt", Params: raw})
		}
		if err := write(96 << 10); err != nil {
			t.Fatal(err)
		}
		length := out.Len()
		if err := write(engineRPCLineLimit); err == nil || !strings.Contains(err.Error(), "size limit") {
			t.Fatal(err)
		}
		w.Close()
		<-r.writeDone
		<-r.readDone
		if out.Len() != length {
			t.Fatal("partial oversized frame")
		}
		r = newEngineRPC(io.Discard)
		r.pi = pi
		seen := false
		err := r.readLoop(&out, func(f rpcFrame) error { seen = len(f.Params) > 96<<10; return nil })
		if !seen || err != io.EOF {
			t.Fatal(seen, err)
		}
	}
}

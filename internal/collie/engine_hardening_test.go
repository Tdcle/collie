package collie

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestACPProtocolCompatible(t *testing.T) {
	okCases := []string{``, `null`, `0`, `1`, `"1"`, `"1.0"`, `"0.2"`, `"2025-03-26"`}
	for _, raw := range okCases {
		if _, ok := acpProtocolCompatible(json.RawMessage(raw)); !ok {
			t.Fatalf("expected protocolVersion %q to be compatible", raw)
		}
	}
	badCases := []string{`2`, `99`, `"2.0"`, `"invalid"`}
	for _, raw := range badCases {
		if _, ok := acpProtocolCompatible(json.RawMessage(raw)); ok {
			t.Fatalf("expected protocolVersion %q to be rejected", raw)
		}
	}
}

func TestACPInteractionRecognitionAndAnswer(t *testing.T) {
	// Case 1: session/request_permission with interaction_ prefix
	permReq := InputRequest{
		EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: SessionRef{WorkerID: "w", HandleID: "h", Epoch: 1, ThreadID: "t"}, TurnID: "turn1"}, Sequence: 1},
		InputDetails: InputDetails{
			NativeID: json.RawMessage(`"req-1"`),
			Method:   acpPermission,
			Params: json.RawMessage(`{
				"sessionId":"t",
				"toolCall":{"toolCallId":"interaction_q1","title":"Choose deploy target"},
				"options":[
					{"optionId":"interaction_opt_staging","name":"Staging","kind":"interaction_option"},
					{"optionId":"interaction_opt_prod","name":"Prod","kind":"interaction_option"}
				]
			}`),
		},
		Phase: "requested",
	}
	if !isEngineQuestion(&permReq) {
		t.Fatal("expected interaction_ permission request to be recognized as question")
	}
	if prompt := enginePrompt(&permReq); !strings.Contains(prompt, "Choose deploy target") {
		t.Fatalf("unexpected prompt: %q", prompt)
	}
	opts := engineOptions(&permReq)
	if len(opts) != 3 || opts[0] != "interaction_opt_staging" || opts[1] != "interaction_opt_prod" || opts[2] != "cancel" {
		t.Fatalf("unexpected options: %#v", opts)
	}
	ans, err := engineChoice(&permReq, "interaction_opt_staging")
	if err != nil {
		t.Fatal(err)
	}
	frame, err := acpAnswer(permReq, ans)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(frame.Result), `"interaction_opt_staging"`) {
		t.Fatalf("unexpected acpAnswer result: %s", frame.Result)
	}

	// Case 2: direct interaction_* method
	methodReq := InputRequest{
		EventHeader: permReq.EventHeader,
		InputDetails: InputDetails{
			NativeID: json.RawMessage(`"req-2"`),
			Method:   "interaction_ask_user",
			Params: json.RawMessage(`{
				"sessionId":"t",
				"question":"Proceed with migration?",
				"options":[{"optionId":"yes","name":"Yes"}]
			}`),
		},
		Phase: "requested",
	}
	if !isEngineQuestion(&methodReq) {
		t.Fatal("expected interaction_* method to be recognized as question")
	}
	if prompt := enginePrompt(&methodReq); prompt != "Proceed with migration?" {
		t.Fatalf("unexpected prompt: %q", prompt)
	}
	ans2, err := engineChoice(&methodReq, "yes")
	if err != nil {
		t.Fatal(err)
	}
	frame2, err := acpAnswer(methodReq, ans2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(frame2.Result), `"yes"`) {
		t.Fatalf("unexpected acpAnswer result: %s", frame2.Result)
	}
}

func TestACPDisguisedEndTurnErrors(t *testing.T) {
	for _, msg := range []string{
		"API Error: 429 Too Many Requests",
		"HTTP 503 Service Unavailable",
		"Error: QUOTA_EXHAUSTED for model",
		"status code 502 bad gateway",
	} {
		cause, corrupt := detectACPDisguisedError(msg)
		if cause == "" || corrupt {
			t.Fatalf("detectACPDisguisedError(%q) = (%q, %v), want non-empty cause and corrupt=false", msg, cause, corrupt)
		}
	}

	cause, corrupt := detectACPDisguisedError("Upstream failed: INVALID_THINKING_SIGNATURE in block 2")
	if cause == "" || !corrupt {
		t.Fatalf("expected INVALID_THINKING_SIGNATURE to mark session corrupted, got (%q, %v)", cause, corrupt)
	}

	// Long benign explanation mentioning 429 should not be misclassified.
	longBenign := strings.Repeat("We handle retry logic cleanly in our API client. ", 20) + "For example, HTTP 429 triggers exponential backoff."
	if c, _ := detectACPDisguisedError(longBenign); c != "" {
		t.Fatalf("long benign response should not be treated as disguised error: %q", c)
	}

	// Verify AgyAcpDriver.finishPrompt marks sessionCorrupted and blocks future Send.
	d := NewAgyAcpDriver("")
	d.mu.Lock()
	d.ready = true
	d.session = SessionRef{WorkerID: "w", HandleID: "h", Epoch: 1, ThreadID: "t1"}
	ctx, cancel := context.WithCancel(context.Background())
	d.turn = &engineTurn{id: "turn-1", ctx: ctx, cancel: cancel}
	d.text.WriteString("Error: INVALID_THINKING_SIGNATURE")
	d.finishPrompt(rpcReply{data: json.RawMessage(`{"stopReason":"end_turn"}`)})
	corrupted := d.sessionCorrupted
	d.mu.Unlock()

	if !corrupted {
		t.Fatal("expected driver.sessionCorrupted to be true")
	}
	ev1 := <-d.Events()
	tc, ok := ev1.(TurnCompleted)
	if !ok || tc.Status != "failed" || !strings.Contains(string(tc.Error), "INVALID_THINKING_SIGNATURE") {
		t.Fatalf("expected failed TurnCompleted, got %#v", ev1)
	}
	ev2 := <-d.Events()
	f, ok := ev2.(Fault)
	if !ok || f.Code != "session_corrupted" {
		t.Fatalf("expected session_corrupted Fault, got %#v", ev2)
	}
	if _, err := d.Send(context.Background(), SendSpec{SessionRef: d.session, Text: "hi"}); err == nil || !strings.Contains(err.Error(), "corrupted") {
		t.Fatalf("expected Send on corrupted session to fail, got %v", err)
	}
}

func TestEngineRPCNonJSONToleranceAndEOFExitWait(t *testing.T) {
	// 50 consecutive non-JSON startup lines tolerated and recorded in diagnostics.
	var diag engineStderr
	r := newEngineRPC(io.Discard)
	r.diag = &diag
	var sb strings.Builder
	for i := 0; i < 50; i++ {
		sb.WriteString("startup noise line\n")
	}
	sb.WriteString(`{"jsonrpc":"2.0","method":"ping","params":{}}` + "\n")
	handled := 0
	err := r.readLoop(strings.NewReader(sb.String()), func(f rpcFrame) error {
		if f.Method == "ping" {
			handled++
		}
		return nil
	})
	if !errors.Is(err, io.EOF) || handled != 1 {
		t.Fatalf("expected EOF after handling ping, got err=%v handled=%d", err, handled)
	}
	if !strings.Contains(diag.String(), "[stdout] startup noise line") {
		t.Fatalf("expected non-JSON stdout in diagnostics, got %q", diag.String())
	}

	// 51 consecutive non-JSON lines must fail.
	r2 := newEngineRPC(io.Discard)
	var sb2 strings.Builder
	for i := 0; i < 51; i++ {
		sb2.WriteString("noise\n")
	}
	err2 := r2.readLoop(strings.NewReader(sb2.String()), func(rpcFrame) error { return nil })
	if err2 == nil || !strings.Contains(err2.Error(), "invalid engine RPC JSON") {
		t.Fatalf("expected invalid JSON error on 51st line, got %v", err2)
	}

	// EOF waits via waitExit to capture real exit code while preserving io.EOF.
	r3 := newEngineRPC(io.Discard)
	r3.waitExit = func(d time.Duration) error {
		if d != 250*time.Millisecond {
			t.Fatalf("expected 250ms waitExit, got %s", d)
		}
		return errors.New("exit status 137")
	}
	err3 := r3.readLoop(strings.NewReader(""), func(rpcFrame) error { return nil })
	if !errors.Is(err3, io.EOF) || !strings.Contains(err3.Error(), "exit status 137") {
		t.Fatalf("expected wrapped EOF with exit status 137, got %v", err3)
	}
}

func TestEngineProcessCloseStdinAfterTerm(t *testing.T) {
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rPipe.Close()

	done := make(chan struct{})
	var events []string
	p := &engineProcess{
		stdin:               wPipe,
		closeStdinAfterTerm: true,
		done:                done,
		terminate: func() {
			events = append(events, "term")
			close(done)
		},
		kill: func() {
			events = append(events, "kill")
		},
	}
	p.stop()
	if len(events) != 1 || events[0] != "term" {
		t.Fatalf("expected terminate called first without kill, got %v", events)
	}
	// Stdin must be closed after stop returns.
	if _, err := wPipe.Write([]byte("x")); err == nil {
		t.Fatal("expected stdin to be closed")
	}
}

func TestCodexWatchdogAndMonotonicTokens(t *testing.T) {
	// Test monotonic token accumulation across resume counter reset.
	d := NewCodexAppServerDriver("")
	d.mu.Lock()
	u1 := d.normalizeTokenUsage(&Usage{Total: TokenCounts{InputTokens: 100, OutputTokens: 50, TotalTokens: 150}})
	u2 := d.normalizeTokenUsage(&Usage{Total: TokenCounts{InputTokens: 40, OutputTokens: 20, TotalTokens: 60}})
	u3 := d.normalizeTokenUsage(&Usage{Total: TokenCounts{InputTokens: 80, OutputTokens: 30, TotalTokens: 110}})
	d.mu.Unlock()
	if u1.Total.TotalTokens != 150 {
		t.Fatalf("u1 total = %d, want 150", u1.Total.TotalTokens)
	}
	if u2.Total.TotalTokens != 210 || u2.Total.InputTokens != 140 || u2.Total.OutputTokens != 70 {
		t.Fatalf("u2 total = %+v, want {Input:140 Output:70 Total:210}", u2.Total)
	}
	if u3.Total.TotalTokens != 260 || u3.Total.InputTokens != 180 || u3.Total.OutputTokens != 80 {
		t.Fatalf("u3 total = %+v, want {Input:180 Output:80 Total:260}", u3.Total)
	}

	// Test single-RPC watchdog timeout retires hung RPC.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inR.Close()
	defer inW.Close()
	defer outR.Close()
	defer outW.Close()

	go io.Copy(io.Discard, outR) // drain requests without replying
	rpc := newEngineRPC(outW)
	rpc.start(inR, func(rpcFrame) error { return nil })
	d2 := NewCodexAppServerDriver("")
	d2.rpcTimeout = 50 * time.Millisecond
	err := d2.callWithWatchdog(context.Background(), rpc, "turn/start", map[string]any{}, nil)
	var engErr *EngineError
	if !errors.As(err, &engErr) || engErr.Code != "rpc_timeout" {
		t.Fatalf("expected rpc_timeout EngineError, got %v", err)
	}
	d2.mu.Lock()
	closing := d2.closing
	d2.mu.Unlock()
	if !closing {
		t.Fatal("expected driver to begin closing on rpc_timeout")
	}
}

func TestRouterEngineStepBackoffAndTurnWake(t *testing.T) {
	// Test exponential backoff 3s / 10s / 30s.
	sp := &Super{st: &State{}}
	if got := sp.routerLaunchCooldownLocked(); got != 0 {
		t.Fatalf("initial cooldown = %s, want 0", got)
	}
	sp.routerLaunchAt = time.Now()
	sp.routerLaunchFailures = 1
	if got := sp.routerLaunchCooldownLocked(); got != 3*time.Second {
		t.Fatalf("1st failure cooldown = %s, want 3s", got)
	}
	sp.routerLaunchFailures = 2
	if got := sp.routerLaunchCooldownLocked(); got != 10*time.Second {
		t.Fatalf("2nd failure cooldown = %s, want 10s", got)
	}
	sp.routerLaunchFailures = 3
	if got := sp.routerLaunchCooldownLocked(); got != 30*time.Second {
		t.Fatalf("3rd failure cooldown = %s, want 30s", got)
	}
	sp.routerLaunchFailures = 10
	if got := sp.routerLaunchCooldownLocked(); got != 30*time.Second {
		t.Fatalf("capped failure cooldown = %s, want 30s", got)
	}

	// Test ToolActivity -> routerStep formatting.
	step := routerStepFromToolActivity(&ToolActivity{
		Type: "commandExecution",
		Item: json.RawMessage(`{"title":"go test ./..."}`),
	})
	if step != "执行 go test ./..." {
		t.Fatalf("unexpected routerStep: %q", step)
	}

	// Test wakeRouterTriggersLocked wakes routerWake when a queued router trigger exists.
	sp.routerWake = make(chan struct{}, 1)
	sp.st.Triggers = []*Trigger{{ID: "t1", Status: "queued", Targets: []string{routerName}}}
	sp.wakeRouterTriggersLocked()
	select {
	case <-sp.routerWake:
	default:
		t.Fatal("expected routerWake to be signaled for queued router trigger")
	}
}

package collie

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const mockEngineEnv = "COLLIE_TEST_ENGINE_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(mockEngineEnv); mode != "" {
		if err := mockEngine(mode); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func mockEngine(mode string) error {
	switch mode {
	case "cli-main":
		Main("test-version")
		return nil
	case "agy-probe":
		return mockAgyProbe()
	}
	if strings.HasPrefix(mode, "acp-") {
		return mockACP(mode)
	}
	dir := os.Getenv("COLLIE_TEST_ENGINE_DIR")
	if mode == "descendant" {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer listener.Close()
		addrPath := filepath.Join(dir, "listener")
		if err = os.WriteFile(addrPath+".tmp", []byte(listener.Addr().String()), 0600); err != nil {
			return err
		}
		if err = os.Rename(addrPath+".tmp", addrPath); err != nil {
			return err
		}
		for {
			c, err := listener.Accept()
			if err != nil {
				return err
			}
			c.Close()
		}
	}
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 4096), engineRPCLineLimit)
	enc := json.NewEncoder(os.Stdout)
	send := func(v any) {
		if err := enc.Encode(v); err != nil {
			panic(err)
		}
	}
	reply := func(id json.RawMessage, result any) { send(map[string]any{"id": id, "result": result}) }
	notify := func(method string, p any) { send(map[string]any{"method": method, "params": p}) }
	failure := func(id json.RawMessage, message string) {
		send(map[string]any{"id": id, "error": map[string]any{"code": -32600, "message": message}})
	}
	thread := "thread-mock"
	if mode == "integration" {
		thread = fixtureNativeThread
	}
	turn := ""
	turnEvent := func(method, status string) {
		if method == "turn/completed" && mode == "fast-complete" {
			items := []map[string]string{{"type": "agentMessage", "text": "old model preamble"}, {"type": "commandExecution", "id": "tool"}}
			if turn == "turn-1" {
				items = append(items, map[string]string{"type": "agentMessage", "text": "legacy final"})
			}
			if turn == "turn-2" {
				items = append(items, map[string]string{"type": "agentMessage", "phase": "partial_answer", "text": "partial only"})
			}
			notify(method, map[string]any{"threadId": thread, "turn": map[string]any{"id": turn, "status": status, "items": items}})
			return
		}
		if method == "turn/completed" && (mode == "integration" || strings.HasPrefix(mode, "completion-")) {
			item := map[string]string{"id": "comment", "type": "agentMessage", "phase": "commentary", "text": "working"}
			notify("item/completed", map[string]any{"threadId": thread, "turnId": turn, "item": item})
			if mode != "completion-empty" {
				item = map[string]string{"id": "final", "type": "agentMessage", "phase": "final_answer", "text": "result from " + turn}
				notify("item/completed", map[string]any{"threadId": thread, "turnId": turn, "item": item})
			}
		}
		notify(method, map[string]any{"threadId": thread, "turn": map[string]string{"id": turn, "status": status}})
	}
	normalParams := func() map[string]any { return map[string]any{"threadId": thread, "turnId": turn, "itemId": "item-1"} }
	initialized, handshake := false, false
	interrupts, turns := 0, 0
	for scan.Scan() {
		var m rpcFrame
		if err := json.Unmarshal(scan.Bytes(), &m); err != nil {
			return err
		}
		if m.Version != "2.0" {
			return errors.New("missing JSON-RPC version")
		}
		switch m.Method {
		case "initialize":
			var p struct {
				ClientInfo   struct{ Name, Version string }
				Capabilities struct{ ExperimentalAPI bool }
			}
			if json.Unmarshal(m.Params, &p) != nil || !p.Capabilities.ExperimentalAPI || p.ClientInfo.Name == "" || p.ClientInfo.Version == "" {
				return errors.New("invalid initialize")
			}
			handshake = true
			reply(m.ID, map[string]string{"userAgent": "mock"})
		case "initialized":
			initialized = handshake
		case "thread/start", "thread/resume":
			if !initialized {
				return errors.New("missing initialize or initialized")
			}
			if mode == "integration" {
				var spec struct {
					Model, ApprovalPolicy, Sandbox string
					Config                         map[string]string
				}
				if err := json.Unmarshal(m.Params, &spec); err != nil {
					return err
				}
				if spec.Model == "mock-model" && (m.Method != "thread/resume" || spec.Config["model_reasoning_effort"] != "high" || spec.ApprovalPolicy != "never" || spec.Sandbox != "danger-full-access") {
					return errors.New("typed open parameters changed")
				}
			}
			if m.Method == "thread/resume" {
				var p struct{ ThreadID string }
				json.Unmarshal(m.Params, &p)
				switch p.ThreadID {
				case "busy":
					failure(m.ID, "thread already has an active writer")
					continue
				case "missing":
					failure(m.ID, "no rollout found for thread")
					return nil
				case thread:
				default:
					return errors.New("invalid resume thread")
				}
			} else if mode == "resume" {
				return errors.New("expected resume")
			}
			reply(m.ID, map[string]any{"thread": map[string]string{"id": thread}, "model": "mock-model", "reasoningEffort": "high", "serviceTier": "fast", "modelProvider": "mock"})
		case "turn/start":
			turns++
			if mode == "images-rejected" && turns == 1 {
				send(rpcFrame{ID: m.ID, Error: &engineRPCError{-32602, "unknown variant localImage"}})
				continue
			}
			if mode == "images" || mode == "images-rejected" {
				if err := os.WriteFile(filepath.Join(dir, "frame"), m.Params, 0600); err != nil {
					return err
				}
			}
			turn = "turn-" + strconv.Itoa(turns)
			if mode == "questions" {
				// The unknown server request deliberately collides with the
				// outstanding client call before that call gets a response.
				send(rpcFrame{ID: m.ID, Method: "unknown/permission", Params: json.RawMessage("{}")})
			}
			if mode == "interrupt-before-id" {
				if err := os.WriteFile(filepath.Join(dir, "starting"), nil, 0600); err != nil {
					return err
				}
				if err := waitMockFile(dir, "activate"); err != nil {
					return err
				}
			}
			if mode != "fast-complete" {
				reply(m.ID, map[string]any{"turn": map[string]string{"id": turn}})
			}
			if mode == "interrupt" {
				if err := waitMockFile(dir, "activate"); err != nil {
					return err
				}
			}
			turnEvent("turn/started", "inProgress")
			p := normalParams()
			switch mode {
			case "images", "images-rejected":
				turnEvent("turn/completed", "completed")
			case "completion-routing":
				if turns == 1 {
					notify("turn/completed", map[string]any{"threadId": thread, "turn": map[string]any{
						"id": turn, "status": "failed", "error": map[string]any{"message": "workspace routing discovery failed", "codexErrorInfo": "other", "additionalDetails": nil, "misalignment": nil},
					}})
				} else {
					turnEvent("turn/completed", "completed")
				}
			case "notification-variants":
				notify("item/agentMessage/delta", []any{})
				p["item"] = []string{"unknown item"}
				notify("item/completed", p)
				notify(codexApproval, p)
				notify("turn/completed", map[string]any{"threadId": thread, "turn": map[string]any{
					"id": turn, "status": "completed", "items": []any{"unknown item", codexTurnItem{Type: "agentMessage", Phase: "final_answer", Text: "done"}},
				}})
			case "interrupt", "interrupt-before-id":
				continue
			case "questions":
				for _, q := range []struct {
					id     any
					method string
				}{{0, codexApproval}, {"0", codexQuestion}, {"resolved", codexQuestion}} {
					send(map[string]any{"id": q.id, "method": q.method, "params": normalParams()})
				}
				notify("serverRequest/resolved", map[string]any{"threadId": thread, "requestId": "resolved"})
			case "integration":
				p["delta"] = "delta fixture"
				notify("item/agentMessage/delta", p)
				if turns == 1 {
					p["item"] = map[string]string{"type": "commandExecution", "id": "tool", "command": "echo fixture"}
					notify("item/started", p)
					notify("item/completed", p)
					p["tokenUsage"] = Usage{Total: TokenCounts{TotalTokens: 42}}
					notify("thread/tokenUsage/updated", p)
					p["command"] = "echo fixture"
					send(map[string]any{"id": 0, "method": codexApproval, "params": p})
					p["questions"] = []any{map[string]any{"id": "q", "question": "Which color?", "options": []any{map[string]string{"label": "blue"}}}}
					send(map[string]any{"id": "0", "method": codexQuestion, "params": p})
				} else {
					turnEvent("turn/completed", "completed")
				}
			case "completion-failed", "completion-interrupted", "completion-completed", "completion-empty":
				p["tokenUsage"] = Usage{Total: TokenCounts{TotalTokens: 123}}
				notify("thread/tokenUsage/updated", p)
				status := strings.TrimPrefix(mode, "completion-")
				if status == "empty" {
					status = "completed"
				}
				turnEvent("turn/completed", status)
			case "overflow":
				for range 400 {
					p["delta"] = "chunk"
					notify("item/agentMessage/delta", p)
				}
			case "graceful", "tree":
				if mode == "tree" {
					child := exec.Command(os.Args[0])
					child.Env = append(os.Environ(), mockEngineEnv+"=descendant")
					child.Stderr = os.Stderr
					hideCmd(child)
					if err := child.Start(); err != nil {
						return err
					}
				}
			default:
				if turns == 1 {
					p["delta"] = strings.Repeat("界", 50000)
					notify("item/agentMessage/delta", p)
					p = normalParams()
					p["item"] = map[string]string{"type": "commandExecution", "id": "tool-1"}
					notify("item/started", p)
					notify("item/completed", p)
					p = normalParams()
					p["tokenUsage"] = Usage{Last: TokenCounts{TotalTokens: 7}, Total: TokenCounts{TotalTokens: 42}}
					notify("thread/tokenUsage/updated", p)
				} else if turns == 3 {
					p["tokenUsage"] = Usage{}
					notify("thread/tokenUsage/updated", p)
				}
				turnEvent("turn/completed", "completed")
				if mode == "fast-complete" {
					reply(m.ID, map[string]any{"turn": map[string]string{"id": turn}})
				}
			}
		case "turn/interrupt":
			var p struct{ ThreadID, TurnID string }
			json.Unmarshal(m.Params, &p)
			if p.ThreadID != thread || p.TurnID != turn {
				return errors.New("interrupted wrong turn")
			}
			interrupts++
			if interrupts == 1 {
				failure(m.ID, "no active turn")
				continue
			}
			if mode == "interrupt-before-id" {
				reply(m.ID, map[string]any{})
				turnEvent("turn/completed", "interrupted")
			} else {
				turnEvent("turn/completed", "interrupted")
				reply(m.ID, map[string]any{})
			}
		case "":
			switch string(m.ID) {
			case "3":
				if m.Error == nil || m.Error.Code != -32601 || m.Result != nil {
					return errors.New("expected unsupported method error")
				}
			case "0":
				if string(m.Result) != `{"decision":"accept"}` {
					return errors.New("invalid command approval reply")
				}
			case `"0"`:
				if string(m.Result) != `{"answers":{"q":{"answers":["blue"]}}}` {
					return errors.New("invalid question reply")
				}
				turnEvent("turn/completed", "completed")
			default:
				return errors.New("unexpected reply ID")
			}
		default:
			return fmt.Errorf("unexpected method %s", m.Method)
		}
	}
	if mode == "graceful" {
		turnEvent("turn/completed", "interrupted")
		return os.WriteFile(filepath.Join(dir, "stdin-eof"), []byte("ok"), 0600)
	}
	if mode == "tree" {
		time.Sleep(time.Minute)
	}
	return scan.Err()
}

func waitMockFile(dir, name string) error {
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s", name)
}

func mockDriver(mode, dir string) *CodexAppServerDriver {
	d := NewCodexAppServerDriver("")
	d.command = func() *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), mockEngineEnv+"="+mode, "COLLIE_TEST_ENGINE_DIR="+dir)
		return cmd
	}
	return d
}

func engineTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func openMock(t *testing.T, mode string) (*CodexAppServerDriver, context.Context, SessionRef, string) {
	t.Helper()
	ctx := engineTestContext(t)
	dir := t.TempDir()
	d := mockDriver(mode, dir)
	t.Cleanup(func() {
		if err := d.Close(ctx); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	s := OpenSpec{WorkerID: "worker", HandleID: "handle", Epoch: 4}
	if mode == "resume" {
		s.ThreadID = "thread-mock"
	}
	ref, err := d.Open(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	r := nextEngineEvent[Ready](t, ctx, d)
	if ref.ThreadID != "thread-mock" || r.Sequence != 1 || r.SessionRef != ref || r.RunInfo.Model != "mock-model" {
		t.Fatal(r)
	}
	return d, ctx, ref, dir
}

func nextEngineEvent[T EngineEvent](t *testing.T, ctx context.Context, d EngineDriver) T {
	t.Helper()
	select {
	case e, ok := <-d.Events():
		v, match := e.(T)
		if !ok || !match {
			t.Fatalf("expected %T, received %#v (open=%t)", v, e, ok)
		}
		return v
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var zero T
	return zero
}

func TestCodexNotificationVariants(t *testing.T) {
	d, ctx, ref, _ := openMock(t, "notification-variants")
	turn, err := d.Send(ctx, SendSpec{SessionRef: ref, Text: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if e := nextEngineEvent[TurnCompleted](t, ctx, d); e.TurnRef != turn || e.Status != "completed" || e.FinalText != "done" {
		t.Fatal(e)
	}
}

func TestEngineCodexLifecycle(t *testing.T) {
	for _, mode := range []string{"resume", "fast-complete"} {
		t.Run(mode, func(t *testing.T) {
			d, ctx, s, _ := openMock(t, mode)
			for i := 1; i <= 3; i++ {
				turn, err := d.Send(ctx, SendSpec{SessionRef: s, Text: "hello"})
				if err != nil {
					t.Fatal(err)
				}
				if i == 1 {
					delta := nextEngineEvent[Delta](t, ctx, d)
					if delta.TurnRef != turn || len(delta.Text) != 150000 {
						t.Fatalf("bad delta turn or size %d", len(delta.Text))
					}
					for _, phase := range []string{"started", "completed"} {
						e := nextEngineEvent[ToolActivity](t, ctx, d)
						if e.Phase != phase || e.TurnRef != turn || e.ItemID != "tool-1" {
							t.Fatal(e)
						}
					}
				}
				e := nextEngineEvent[TurnCompleted](t, ctx, d)
				if e.TurnRef != turn || e.Status != "completed" || e.RunInfo != (RunInfo{"mock-model", "high", "fast", "mock"}) {
					t.Fatal(e)
				}
				if mode == "fast-complete" {
					want := ""
					if i == 1 {
						want = "legacy final"
					}
					if e.FinalText != want {
						t.Fatalf("turn %d final text = %q, want %q", i, e.FinalText, want)
					}
				}
				switch i {
				case 1:
					if e.Usage == nil || e.Usage.Last.TotalTokens != 7 || e.Usage.Total.TotalTokens != 42 {
						t.Fatal(e.Usage)
					}
				case 2:
					if e.Usage != nil {
						t.Fatal("usage leaked across turns")
					}
				case 3:
					if e.Usage == nil || e.Usage.Total.TotalTokens != 0 {
						t.Fatal("explicit zero usage lost")
					}
				}
			}
			snap, _ := d.Snapshot(ctx)
			if snap.ActiveTurn != nil {
				t.Fatal(snap)
			}
		})
	}
}

func TestEngineCodexResumeFaults(t *testing.T) {
	for thread, code := range map[string]string{"busy": "active_writer", "missing": "no_rollout_found"} {
		t.Run(code, func(t *testing.T) {
			ctx := engineTestContext(t)
			d := mockDriver("resume", t.TempDir())
			defer d.Close(ctx)
			_, err := d.Open(ctx, OpenSpec{ThreadID: thread})
			var e *EngineError
			if !errors.As(err, &e) || e.Code != code {
				t.Fatal(err)
			}
			if fault := nextEngineEvent[Fault](t, ctx, d); fault.Code != code || fault.ThreadID != thread {
				t.Fatal(fault)
			}
		})
	}
}

func TestEngineCodexServerInputs(t *testing.T) {
	if allowsCommandAccept(json.RawMessage(`{"availableDecisions":[{"applyNetworkPolicyAmendment":{}},"decline"]}`)) {
		t.Fatal("accepted an approval the server did not offer")
	}
	d, ctx, s, _ := openMock(t, "questions")
	turn, err := d.Send(ctx, SendSpec{SessionRef: s, Text: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	a := nextEngineEvent[InputRequest](t, ctx, d)
	q := nextEngineEvent[InputRequest](t, ctx, d)
	resolved := nextEngineEvent[InputRequest](t, ctx, d)
	resolution := nextEngineEvent[InputRequest](t, ctx, d)
	if resolved.Phase != "requested" || resolution.Phase != "resolved" || resolution.TurnRef != turn || !bytes.Equal(resolution.NativeID, resolved.NativeID) {
		t.Fatal(resolution)
	}
	if string(a.NativeID) != "0" || string(q.NativeID) != `"0"` || a.Epoch != 4 || a.TurnRef != turn {
		t.Fatal(a, q)
	}
	snap, err := d.Snapshot(ctx)
	if err != nil || len(snap.Pending) != 2 {
		t.Fatal(snap, err)
	}
	b, err := json.Marshal(snap)
	var decoded SessionSnapshot
	if err != nil || json.Unmarshal(b, &decoded) != nil || len(decoded.Pending) != 2 || decoded.Pending[0].TurnRef != turn || string(decoded.Pending[0].NativeID) != "0" {
		t.Fatal("snapshot lost input provenance")
	}
	if err = d.Answer(ctx, AnswerSpec{TurnRef: turn, NativeID: resolved.NativeID, Answers: map[string][]string{}}); err == nil {
		t.Fatal("resolved request answered")
	}
	spec := AnswerSpec{TurnRef: turn, NativeID: a.NativeID, Decision: "accept"}
	spec.Epoch--
	if d.Answer(ctx, spec) == nil {
		t.Fatal("stale epoch accepted")
	}
	spec.Epoch++
	spec.Decision = "acceptForSession"
	if d.Answer(ctx, spec) == nil {
		t.Fatal("unexpected session permission")
	}
	spec.Decision = "accept"
	if err = d.Answer(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if d.Answer(ctx, spec) == nil {
		t.Fatal("duplicate answer")
	}
	if err = d.Answer(ctx, AnswerSpec{TurnRef: turn, NativeID: q.NativeID, Answers: map[string][]string{"q": {"blue"}}}); err != nil {
		t.Fatal(err)
	}
	nextEngineEvent[TurnCompleted](t, ctx, d)
}

func TestEngineCodexPendingInterrupt(t *testing.T) {
	d, ctx, s, dir := openMock(t, "interrupt")
	turn, err := d.Send(ctx, SendSpec{SessionRef: s, Text: "wait"})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Interrupt(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if err = d.Interrupt(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "activate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	e := nextEngineEvent[TurnCompleted](t, ctx, d)
	if e.Status != "interrupted" || e.TurnRef != turn {
		t.Fatal(e)
	}
	if d.Interrupt(ctx, turn) == nil {
		t.Fatal("completed turn accepted interrupt")
	}
}

func TestEngineInterruptBeforeTurnID(t *testing.T) {
	d, ctx, s, dir := openMock(t, "interrupt-before-id")
	sent := make(chan error, 1)
	go func() { _, err := d.Send(ctx, SendSpec{SessionRef: s, Text: "wait"}); sent <- err }()
	if err := waitMockFile(dir, "starting"); err != nil {
		t.Fatal(err)
	}
	snap, err := d.Snapshot(ctx)
	if err != nil || snap.ActiveTurn == nil || snap.ActiveTurn.TurnID != "" {
		t.Fatal(snap, err)
	}
	if err = d.Interrupt(ctx, *snap.ActiveTurn); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "activate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = <-sent; err != nil {
		t.Fatal(err)
	}
	e := nextEngineEvent[TurnCompleted](t, ctx, d)
	if e.Status != "interrupted" || e.TurnID != "turn-1" {
		t.Fatal(e)
	}
}

func TestEngineShutdown(t *testing.T) {
	for _, mode := range []string{"graceful", "tree", "overflow"} {
		t.Run(mode, func(t *testing.T) {
			d, ctx, s, dir := openMock(t, mode)
			if _, err := d.Send(ctx, SendSpec{SessionRef: s, Text: "run"}); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "tree":
				if err := waitMockFile(dir, "listener"); err != nil {
					t.Fatal(err)
				}
				addr, err := os.ReadFile(filepath.Join(dir, "listener"))
				if err != nil {
					t.Fatal(err)
				}
				conn, err := net.DialTimeout("tcp", string(addr), time.Second)
				if err != nil {
					t.Fatal(err)
				}
				conn.Close()
				if err = d.Close(ctx); err != nil {
					t.Fatal(err)
				}
				if conn, err = net.DialTimeout("tcp", string(addr), time.Second); err == nil {
					conn.Close()
					t.Fatal("descendant survived tree cleanup")
				}
			case "overflow":
				select {
				case <-d.done:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				var last EngineEvent
				for e := range d.Events() {
					last = e
				}
				if f, ok := last.(Fault); !ok || f.Code != "event_overflow" {
					t.Fatalf("missing overflow fault: %#v", last)
				}
			case "graceful":
				if err := d.Close(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(dir, "stdin-eof")); err != nil {
					t.Fatal(err)
				}
				nextEngineEvent[TurnCompleted](t, ctx, d)
			}
		})
	}
}

func TestEngineManagerOwnershipAndReplay(t *testing.T) {
	ctx := engineTestContext(t)
	dir := t.TempDir()
	m, err := NewEngineManager(1, 3, func() EngineDriver { return mockDriver("fast-complete", dir) })
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	type opened struct {
		h   *EngineHandle
		s   SessionRef
		err error
	}
	results := make(chan opened, 8)
	var wg sync.WaitGroup
	for range cap(results) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, s, err := m.Open(ctx, OpenSpec{WorkerID: "w"})
			results <- opened{h, s, err}
		}()
	}
	wg.Wait()
	close(results)
	var winner opened
	for r := range results {
		if r.err == nil {
			if winner.h != nil {
				t.Fatal("duplicate owner")
			}
			winner = r
		} else if !errors.Is(r.err, ErrWorkerEngineBusy) {
			t.Fatal(r.err)
		}
	}
	if winner.h == nil {
		t.Fatal("no owner")
	}
	if _, _, err = m.Open(ctx, OpenSpec{WorkerID: "other"}); !errors.Is(err, ErrEngineCapacity) {
		t.Fatal(err)
	}
	h, s := winner.h, winner.s
	if _, err = h.Send(ctx, SendSpec{SessionRef: s, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	if err = h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	page := h.After(0, 2)
	if !page.Truncated || page.Done || page.NextCursor != 4 || len(page.Records) != 2 {
		t.Fatalf("unexpected cursor page: truncated=%t done=%t next=%d", page.Truncated, page.Done, page.NextCursor)
	}
	last := h.After(page.NextCursor, 2)
	e, err := UnmarshalEngineEvent(last.Records[0].Event)
	if err != nil || e.engineKind() != "turnCompleted" || !last.Done || last.Truncated {
		t.Fatal(last, err)
	}
	last.Records[0].Event[0] = 0
	if bytes.Equal(last.Records[0].Event, h.After(4, 1).Records[0].Event) {
		t.Fatal("caller mutated history")
	}
	h2, s2, err := m.Open(ctx, OpenSpec{WorkerID: "w"})
	if err != nil || s2.Epoch <= s.Epoch || s2.HandleID == s.HandleID {
		t.Fatal(s2, err)
	}
	if _, err = h2.Send(ctx, SendSpec{SessionRef: s, Text: "stale"}); err == nil {
		t.Fatal("old epoch accepted")
	}
	if err = m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Lookup("w"); ok {
		t.Fatal("worker still active")
	}
	if _, _, err = m.Open(ctx, OpenSpec{WorkerID: "w"}); !errors.Is(err, ErrEngineManagerClosed) {
		t.Fatal(err)
	}
}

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
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	codexApproval = "item/commandExecution/requestApproval"
	codexQuestion = "item/tool/requestUserInput"
)

// EngineError carries the same stable code as the corresponding Fault event.
type EngineError struct {
	Code  string
	Cause error
}

func (e *EngineError) Error() string { return e.Code + ": " + e.Cause.Error() }
func (e *EngineError) Unwrap() error { return e.Cause }

type codexEngineTurn struct {
	id                                         string
	started, interruptWanted, interruptRunning bool
	finalText, unphasedText                    string
	usage                                      *Usage
	ctx                                        context.Context
	cancel                                     context.CancelFunc
}

type codexTurnItem struct {
	ID, Type, Phase, Text string
}

// Older models omit phase. Only their trailing assistant item can stand in
// for a declared final answer; an earlier preamble may precede tool calls.
func (t *codexEngineTurn) completedItem(item codexTurnItem) {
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

type engineInput struct {
	event    InputRequest
	answered bool
}

type CodexAppServerDriver struct {
	command                          func() *exec.Cmd
	mu                               sync.Mutex
	session                          SessionRef
	run                              RunInfo
	ready, closing, closed, overflow bool
	seq                              uint64
	turn                             *codexEngineTurn
	pending                          map[string]*engineInput
	proc                             *engineProcess
	rpc                              *engineRPC
	stop                             func()
	openDone                         chan struct{}
	done                             chan struct{}
	events                           chan EngineEvent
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
		events:  make(chan EngineEvent, 129),
		done:    make(chan struct{}),
		pending: make(map[string]*engineInput),
	}
}

func (*CodexAppServerDriver) Caps() Capabilities {
	return Capabilities{Resume: true, Interrupt: true, CommandApproval: true, UserInput: true}
}
func (d *CodexAppServerDriver) Events() <-chan EngineEvent { return d.events }

func (d *CodexAppServerDriver) header(turn string) EventHeader {
	d.seq++
	return EventHeader{TurnRef: TurnRef{SessionRef: d.session, TurnID: turn}, Sequence: d.seq}
}

// Reserve one slot for a terminal fault. A stalled consumer cannot deadlock
// the response reader or silently lose an approval/completion.
func (d *CodexAppServerDriver) emit(e EngineEvent) {
	if d.closed || d.overflow {
		return
	}
	if len(d.events) >= cap(d.events)-1 {
		d.overflow = true
		d.events <- Fault{e.Header(), "event_overflow", "engine event consumer exceeded buffer"}
		d.beginClose()
		return
	}
	d.events <- e
}

func (d *CodexAppServerDriver) beginClose() {
	if d.closing {
		return
	}
	d.closing = true
	if d.turn != nil {
		d.turn.cancel()
	}
	if d.proc == nil {
		d.finishLocked()
		return
	}
	go d.stop()
}

func (d *CodexAppServerDriver) finishLocked() {
	d.closed = true
	d.pending = nil
	d.turn = nil
	close(d.events)
	close(d.done)
}

func (d *CodexAppServerDriver) monitor(p *engineProcess, r *engineRPC) {
	<-r.done
	d.mu.Lock()
	unexpected := !d.closing
	d.beginClose()
	d.mu.Unlock()
	d.stop()
	<-r.readDone
	<-r.writeDone
	p.stdout.Close()
	// A server may send a typed resume error and immediately exit. Let
	// Open publish its result before closing the event stream.
	<-d.openDone
	d.mu.Lock()
	defer d.mu.Unlock()
	if unexpected {
		message := r.err.Error()
		if p.waitErr != nil {
			message += ": " + p.waitErr.Error()
		}
		if s := p.diagnostics.String(); s != "" {
			message += ": " + s
		}
		var turn string
		if d.turn != nil {
			turn = d.turn.id
		}
		d.emit(Fault{d.header(turn), "transport_closed", message})
	}
	d.finishLocked()
}

func (d *CodexAppServerDriver) Open(ctx context.Context, s OpenSpec) (SessionRef, error) {
	if err := ctx.Err(); err != nil {
		return SessionRef{}, err
	}
	d.mu.Lock()
	if d.proc != nil || d.closing {
		d.mu.Unlock()
		return SessionRef{}, errors.New("engine driver already opened or closed")
	}
	if s.HandleID == "" {
		s.HandleID = uuid4()
	}
	if s.Epoch == 0 {
		s.Epoch = 1
	}
	d.session = SessionRef{s.WorkerID, s.HandleID, s.Epoch, s.ThreadID}
	p, err := startEngineProcess(d.command())
	if err != nil {
		d.emit(Fault{d.header(""), "process_start", err.Error()})
		d.beginClose()
		d.mu.Unlock()
		return SessionRef{}, err
	}
	r := newEngineRPC(p.stdin)
	d.openDone = make(chan struct{})
	defer close(d.openDone)
	d.proc, d.rpc, d.stop = p, r, sync.OnceFunc(p.stop)
	r.start(p.stdout, d.onFrame)
	go d.monitor(p, r)
	d.mu.Unlock()

	initParams := map[string]any{"clientInfo": map[string]string{"name": "collie", "version": "1"}, "capabilities": map[string]bool{"experimentalApi": true}}
	err = r.call(ctx, "initialize", initParams, nil)
	if err == nil {
		err = r.write(ctx, rpcFrame{Method: "initialized", Params: json.RawMessage("{}")})
	}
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
	if s.Sandbox != "" {
		params["sandbox"] = s.Sandbox
	}
	if s.Effort != "" {
		params["config"] = map[string]string{"model_reasoning_effort": s.Effort}
	}
	var result struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		RunInfo
	}
	if err == nil {
		err = r.call(ctx, method, params, &result)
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
	d.emit(Ready{d.header(""), d.run})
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
	t := &codexEngineTurn{ctx: life, cancel: cancel}
	d.turn = t
	d.mu.Unlock()
	var result struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	params := map[string]any{"threadId": s.ThreadID, "input": []map[string]any{{"type": "text", "text": s.Text, "text_elements": []any{}}}}
	err := d.rpc.call(ctx, "turn/start", params, &result)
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

func (d *CodexAppServerDriver) scheduleInterrupt(t *codexEngineTurn) {
	if d.closing || !t.started || !t.interruptWanted || t.interruptRunning {
		return
	}
	t.interruptRunning = true
	go d.interruptLoop(t, TurnRef{d.session, t.id})
}

func (d *CodexAppServerDriver) interruptLoop(t *codexEngineTurn, ref TurnRef) {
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

func (d *CodexAppServerDriver) Snapshot(ctx context.Context) (SessionSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return SessionSnapshot{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := SessionSnapshot{Sequence: d.seq, SessionRef: d.session, RunInfo: d.run, Closed: d.closing}
	if d.turn != nil {
		s.ActiveTurn = &TurnRef{d.session, d.turn.id}
	}
	for _, p := range d.pending {
		if !p.answered {
			e := cloneInput(p.event)
			s.Pending = append(s.Pending, PendingInput{e.EventHeader, e.InputDetails})
		}
	}
	sort.Slice(s.Pending, func(i, j int) bool { return s.Pending[i].Sequence < s.Pending[j].Sequence })
	return s, nil
}

func cloneInput(e InputRequest) InputRequest {
	e.NativeID = bytes.Clone(e.NativeID)
	e.Params = bytes.Clone(e.Params)
	return e
}

func (d *CodexAppServerDriver) Close(ctx context.Context) error {
	d.mu.Lock()
	d.beginClose()
	p := d.proc
	d.mu.Unlock()
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		if p != nil {
			p.kill()
		}
		return ctx.Err()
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
		if a.Answers != nil || (a.Decision != "accept" && a.Decision != "decline" && a.Decision != "cancel") {
			d.mu.Unlock()
			return errors.New("invalid single-command approval decision")
		}
		if a.Decision == "accept" && !allowsCommandAccept(req.event.Params) {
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
			Items  []codexTurnItem `json:"items"`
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
	case codexApproval, codexQuestion, "serverRequest/resolved", "turn/started", "turn/completed", "thread/tokenUsage/updated", "item/agentMessage/delta", "item/started", "item/completed":
	default:
		return nil
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return fmt.Errorf("%s: %w", m.Method, err)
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
		if m.ID == nil {
			return errors.New("missing server request ID")
		}
		key := nativeIDKey(m.ID)
		if len(d.pending) >= 256 {
			return errors.New("too many pending engine requests")
		}
		if _, ok := d.pending[key]; ok {
			return errors.New("duplicate pending server request ID")
		}
		req := InputRequest{d.header(id), InputDetails{m.ID, m.Method, m.Params}, "requested"}
		d.pending[key] = &engineInput{event: req}
		d.emit(cloneInput(req))
	case "turn/started":
		t.started = true
		d.scheduleInterrupt(t)
	case "item/agentMessage/delta":
		d.emit(Delta{d.header(id), p.ItemID, p.Delta})
	case "item/started", "item/completed":
		var item codexTurnItem
		if err := json.Unmarshal(p.Item, &item); err != nil {
			return err
		}
		if m.Method == "item/completed" {
			t.completedItem(item)
		}
		if codexToolItem(item.Type) {
			d.emit(ToolActivity{d.header(id), item.ID, item.Type, strings.TrimPrefix(m.Method, "item/"), p.Item})
		}
	case "thread/tokenUsage/updated":
		t.usage = p.TokenUsage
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
		for _, item := range p.Turn.Items {
			t.completedItem(item)
		}
		d.emit(TurnCompleted{EventHeader: d.header(id), Status: p.Turn.Status, RunInfo: d.run, Usage: t.usage, Error: p.Turn.Error, FinalText: firstNonEmpty(t.finalText, t.unphasedText)})
	}
	return nil
}

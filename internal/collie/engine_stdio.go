package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

type engineTurn struct {
	activeTools                                map[string]bool
	lastProgress                               time.Time
	id                                         string
	started, interruptWanted, interruptRunning bool
	finalText, unphasedText                    string
	usage                                      *Usage
	ctx                                        context.Context
	cancel                                     context.CancelFunc
}

type engineInput struct {
	event    InputRequest
	answered bool
}

type stdioEngine struct {
	mu                               sync.Mutex
	session                          SessionRef
	run                              RunInfo
	availableModels                  []ModelOpt
	ready, closing, closed, overflow bool
	seq                              uint64
	turn                             *engineTurn
	pending                          map[string]*engineInput
	proc                             *engineProcess
	rpc                              *engineRPC
	stop                             func()
	openDone                         chan struct{}
	done                             chan struct{}
	queuedSizes                      []int
	queuedBytes                      int
	events                           chan EngineEvent
}

func newStdioEngine() *stdioEngine {
	return &stdioEngine{events: make(chan EngineEvent, 130), done: make(chan struct{}), pending: make(map[string]*engineInput)}
}
func (d *stdioEngine) start(ctx context.Context, s OpenSpec, cmd *exec.Cmd, handle func(rpcFrame) error) (*engineRPC, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.proc != nil || d.closing {
		d.mu.Unlock()
		return nil, errors.New("engine driver already opened or closed")
	}
	if s.HandleID == "" {
		s.HandleID = uuid4()
	}
	if s.Epoch == 0 {
		s.Epoch = 1
	}
	d.session = SessionRef{s.WorkerID, s.HandleID, s.Epoch, s.ThreadID}
	p, err := startEngineProcess(cmd)
	if err != nil {
		d.emit(Fault{d.header(""), "process_start", err.Error()})
		d.beginClose()
		d.mu.Unlock()
		return nil, err
	}
	r := newEngineRPC(p.stdin)
	r.diag = &p.diagnostics
	r.waitExit = func(wait time.Duration) error {
		select {
		case <-p.done:
			return p.waitErr
		case <-time.After(wait):
			return nil
		}
	}
	d.openDone = make(chan struct{})

	d.proc, d.rpc, d.stop = p, r, sync.OnceFunc(p.stop)
	r.start(p.stdout, handle)
	go d.monitor(p, r)
	d.mu.Unlock()

	return r, nil
}
func (d *stdioEngine) Events() <-chan EngineEvent { return d.events }

func (d *stdioEngine) header(turn string) EventHeader {
	d.seq++
	return EventHeader{TurnRef: TurnRef{SessionRef: d.session, TurnID: turn}, Sequence: d.seq}
}

// Reserve one slot for a terminal fault. A stalled consumer cannot deadlock
// the response reader or silently lose an approval/completion.
func (d *stdioEngine) emit(e EngineEvent) {
	if d.closed || d.overflow {
		return
	}
	// Account for dequeued events under the single producer lock.
	pending := len(d.events)
	for len(d.queuedSizes) > pending {
		d.queuedBytes -= d.queuedSizes[0]
		d.queuedSizes = d.queuedSizes[1:]
	}
	size := 256
	switch v := e.(type) {
	case Delta:
		size += len(v.Text)
	case TurnCompleted:
		size += len(v.FinalText) + len(v.Error)
	case ToolActivity:
		size += len(v.Item)
		// Parallel tools finish independently. The last completion alone
		// cannot tell the Hub that the entire turn has gone idle.
		if t := d.turn; t != nil && v.TurnID == t.id && v.ItemID != "" {
			if v.Phase == "completed" || v.Phase == "failed" {
				delete(t.activeTools, v.ItemID)
			} else {
				if t.activeTools == nil {
					t.activeTools = map[string]bool{}
				}
				t.activeTools[v.ItemID] = true
			}
		}
	case PlanUpdate:
		size += len(v.Summary)
		for _, st := range v.Steps {
			size += len(st.Title) + len(st.Status) + 16
		}
	case InputRequest:
		size += len(v.Params)
	case Fault:
		size += len(v.Message)
	}
	if pending >= 128 || d.queuedBytes+size > ringBytes {
		// Preserve a boundary arriving exactly at capacity before reporting EOF.
		if protectedEvent(e) {
			d.events <- e
			e = Fault{EventHeader: d.header(e.Header().TurnID)}
		}
		d.overflow = true
		d.events <- Fault{e.Header(), "event_overflow", "engine event consumer exceeded buffer"}
		d.beginClose()
		return
	}
	d.queuedSizes = append(d.queuedSizes, size)
	d.queuedBytes += size
	d.events <- e
}

func (d *stdioEngine) beginClose() {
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

func (d *stdioEngine) finishLocked() {
	d.closed = true
	d.pending = nil
	d.turn = nil
	close(d.events)
	close(d.done)
}

func (d *stdioEngine) monitor(p *engineProcess, r *engineRPC) {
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
		if p.waitErr != nil && !strings.Contains(message, p.waitErr.Error()) {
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

func (d *stdioEngine) Snapshot(ctx context.Context) (SessionSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return SessionSnapshot{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s := SessionSnapshot{Sequence: d.seq, SessionRef: d.session, RunInfo: d.run, Closed: d.closing}
	if d.turn != nil {
		s.ActiveTurn = &TurnRef{d.session, d.turn.id}
		s.ActiveTools = len(d.turn.activeTools)
		s.RecentProgress = time.Since(d.turn.lastProgress) < watchStallAbortTimeout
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

func (d *stdioEngine) Close(ctx context.Context) error {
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

func (d *stdioEngine) opened(s OpenSpec, id string, run RunInfo, err error) (SessionRef, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil && (id == "" || s.ThreadID != "" && id != s.ThreadID) {
		err = errors.New("session identity mismatch")
	}
	if err != nil {
		d.emit(Fault{d.header(""), "open_failed", err.Error()})
		d.beginClose()
		return SessionRef{}, err
	}
	if d.closing {
		return SessionRef{}, errors.New("engine closed while opening")
	}
	d.session.ThreadID = id
	d.run = run
	d.ready = true
	d.emit(Ready{EventHeader: d.header(""), RunInfo: run, AvailableModels: d.availableModels})
	return d.session, nil
}
func (d *stdioEngine) newTurn(s SendSpec) (TurnRef, error) {
	if !d.ready || d.closing || d.turn != nil || d.session != s.SessionRef {
		return TurnRef{}, errors.New("engine session stale, busy or closed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.turn = &engineTurn{id: uuid4(), ctx: ctx, cancel: cancel}
	return TurnRef{d.session, d.turn.id}, nil
}

// Return once the command reaches the pipe. Both ACP and Pi can ask for
// human input before replying to the prompt command.
func (d *stdioEngine) sendPrompt(ctx context.Context, s SendSpec, method string, params any, reset func(), finish func(rpcReply)) (TurnRef, error) {
	d.mu.Lock()
	t, err := d.newTurn(s)
	if err != nil {
		d.mu.Unlock()
		return TurnRef{}, err
	}
	reset()
	ack := make(chan error, 1)
	_, err = d.rpc.submit(ctx, d.turn.ctx, method, params, ack, func(reply rpcReply) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.active(t) {
			return
		}
		if reply.err != nil {
			var remote *engineRPCError
			if errors.As(reply.err, &remote) {
				d.complete("failed", "", nil, remote.Error())
			}
			// The process monitor publishes transport errors with diagnostic stderr.
			return
		}
		finish(reply)
	})
	if err != nil {
		d.turn.cancel()
		d.turn = nil
		d.mu.Unlock()
		return TurnRef{}, err
	}
	d.mu.Unlock()
	err = d.rpc.awaitWrite(ctx, ack)
	if err != nil {
		d.mu.Lock()
		d.beginClose()
		d.mu.Unlock()
		return TurnRef{}, err
	}
	return t, nil
}

func (d *stdioEngine) active(t TurnRef) bool {
	return !d.closing && d.turn != nil && d.turn.id == t.TurnID && d.session == t.SessionRef
}
func (d *stdioEngine) complete(status, text string, usage *Usage, cause string) {
	id := d.turn.id
	for _, p := range d.pending {
		if p.answered {
			d.resolve(p, "resolved")
		} else {
			d.resolve(p, "withdrawn")
		}
	}
	var detail json.RawMessage
	if cause != "" {
		detail, _ = json.Marshal(map[string]string{"message": cause})
	}
	turn := d.turn
	d.emit(TurnCompleted{EventHeader: d.header(id), Status: status, FinalText: text, Usage: usage, RunInfo: d.run, Error: detail})
	turn.cancel()
	d.turn = nil
}
func (d *stdioEngine) checkInputSize(params []byte) error {
	size := len(params) + 1024
	for _, p := range d.pending {
		size += len(p.event.Params) + 1024
	}
	if size > batchBytes/3 {
		return errors.New("pending engine inputs exceed snapshot budget")
	}
	return nil
}
func (d *stdioEngine) input(frame rpcFrame, method string) error {
	if err := d.checkInputSize(frame.Params); err != nil {
		return err
	}
	key := nativeIDKey(frame.ID)
	if !validRPCID(frame.ID) || d.pending[key] != nil || len(d.pending) >= 256 {
		return errors.New("invalid or duplicate engine input request")
	}
	e := InputRequest{d.header(d.turn.id), InputDetails{frame.ID, method, frame.Params}, "requested"}
	d.pending[key] = &engineInput{event: e}
	d.emit(cloneInput(e))
	return nil
}
func (d *stdioEngine) resolve(p *engineInput, phase string) {
	e := cloneInput(p.event)
	delete(d.pending, nativeIDKey(e.NativeID))
	e.EventHeader = d.header(e.TurnID)
	e.Phase = phase
	d.emit(e)
}
func (d *stdioEngine) answer(ctx context.Context, a AnswerSpec, build func(InputRequest, AnswerSpec) (rpcFrame, error)) error {
	d.mu.Lock()
	p := d.pending[nativeIDKey(a.NativeID)]
	if !validRPCID(a.NativeID) || p == nil || p.answered || !d.active(a.TurnRef) || a.TurnRef != p.event.TurnRef {
		d.mu.Unlock()
		return errors.New("stale or unknown input request")
	}
	frame, err := build(p.event, a)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	if err = ctx.Err(); err != nil {
		d.mu.Unlock()
		return err
	}
	// Reserve the native ID while the pipe write is in flight.
	p.answered = true
	ack := make(chan error, 1)
	err = d.rpc.enqueue(ctx, rpcWrite{ctx: ctx, frame: frame, ack: ack})
	if err != nil {
		p.answered = false
		d.mu.Unlock()
		return err
	}
	d.mu.Unlock()
	err = d.rpc.awaitWrite(ctx, ack)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.beginClose()
		return err
	}
	if d.pending[nativeIDKey(a.NativeID)] == p {
		d.resolve(p, "resolved")
	}
	return nil
}

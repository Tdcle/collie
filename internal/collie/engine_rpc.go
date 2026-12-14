package collie

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	engineRPCLineLimit         = 16 << 20
	maxConsecutiveNonJSONLines = 50
	eofExitWait                = 250 * time.Millisecond
)

type engineRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *engineRPCError) Error() string { return fmt.Sprintf("RPC %d: %s", e.Code, e.Message) }

type rpcFrame struct {
	Version string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *engineRPCError `json:"error,omitempty"`
}

func validRPCID(id json.RawMessage) bool {
	return len(id) > 0 && (id[0] == '"' || id[0] == '-' || id[0] >= '0' && id[0] <= '9') && json.Valid(id)
}

func nativeIDKey(id json.RawMessage) string {
	if len(id) > 0 && id[0] == '"' {
		var value string
		if json.Unmarshal(id, &value) == nil {
			return "s:" + value
		}
	}
	return string(id)
}

type rpcWrite struct {
	ctx   context.Context
	frame rpcFrame
	ack   chan error
}

type rpcReply struct {
	data json.RawMessage
	err  error
}

type engineRPC struct {
	pi                  bool
	out                 io.Writer
	diag                *engineStderr
	waitExit            func(time.Duration) error
	writes              chan rpcWrite
	done                chan struct{}
	readDone, writeDone chan struct{}
	mu                  sync.Mutex
	err                 error
	next                uint64
	waiters             map[string]func(rpcReply)
}

func newEngineRPC(out io.Writer) *engineRPC {
	return &engineRPC{out: out, writes: make(chan rpcWrite, 32), done: make(chan struct{}), readDone: make(chan struct{}), writeDone: make(chan struct{}), waiters: make(map[string]func(rpcReply))}
}

// The handler runs in wire order on the reader. It must never wait for a
// client response or a consumer of Events.
func (r *engineRPC) start(input io.Reader, handle func(rpcFrame) error) {
	go r.writeLoop()
	go func() {
		defer close(r.readDone)
		err := r.readLoop(input, handle)
		r.finish(err)
		io.Copy(io.Discard, input)
	}()
}

func (r *engineRPC) finish(err error) {
	r.mu.Lock()
	if r.err != nil {
		r.mu.Unlock()
		return
	}
	r.err = err
	waiters := r.waiters
	r.waiters = nil
	close(r.done)
	r.mu.Unlock()
	for _, deliver := range waiters {
		deliver(rpcReply{err: err})
	}
}

func (r *engineRPC) finalizeReadErr(err error) error {
	if errors.Is(err, io.EOF) && r.waitExit != nil {
		if exitErr := r.waitExit(eofExitWait); exitErr != nil {
			return fmt.Errorf("%w: %v", err, exitErr)
		}
	}
	return err
}

func (r *engineRPC) readLoop(input io.Reader, handle func(rpcFrame) error) error {
	reader := bufio.NewReaderSize(input, 32<<10)
	var line []byte
	nonJSON := 0
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > engineRPCLineLimit {
			return errors.New("engine RPC frame exceeds size limit")
		}
		line = append(line, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(bytes.TrimSpace(line)) != 0 {
			var m rpcFrame
			if !utf8.Valid(line) {
				return errors.New("invalid engine RPC UTF-8")
			}
			var decodeErr error
			if r.pi {
				m, decodeErr = decodePiFrame(line)
			} else if json.Unmarshal(line, &m) != nil {
				decodeErr = errors.New("invalid engine RPC JSON")
			}
			if decodeErr != nil {
				nonJSON++
				if r.diag != nil {
					r.diag.appendLine("[stdout] " + strings.TrimSpace(string(line)) + "\n")
				}
				if nonJSON > maxConsecutiveNonJSONLines {
					return decodeErr
				}
				if err != nil {
					return r.finalizeReadErr(err)
				}
				line = line[:0]
				continue
			}
			nonJSON = 0
			if m.ID != nil && !validRPCID(m.ID) {
				return errors.New("invalid engine RPC id")
			}
			if m.Method != "" {
				if e := handle(m); e != nil {
					return e
				}
			} else {
				if m.ID == nil || (m.Result == nil) == (m.Error == nil) {
					return errors.New("invalid engine RPC response")
				}
				reply := rpcReply{data: m.Result}
				if m.Error != nil {
					reply.err = m.Error
				}
				r.mu.Lock()
				deliver := r.waiters[string(m.ID)]
				delete(r.waiters, string(m.ID))
				r.mu.Unlock()
				if deliver != nil {
					deliver(reply)
				}
			}
		}
		if err != nil {
			return r.finalizeReadErr(err)
		}
		line = line[:0]
	}
}

func (r *engineRPC) writeLoop() {
	defer close(r.writeDone)

	for {
		select {
		case <-r.done:
			return
		case w := <-r.writes:
			if err := w.ctx.Err(); err != nil {
				if w.ack != nil {
					w.ack <- err
				}
				continue
			}
			w.frame.Version = "2.0"
			var data []byte
			var err error
			if r.pi {
				data, err = encodePiFrame(w.frame)
			} else {
				data, err = json.Marshal(w.frame)
			}
			if err == nil && len(data)+1 > engineRPCLineLimit {
				err = errors.New("outgoing engine frame exceeds size limit")
			}
			if err == nil {
				_, err = r.out.Write(append(data, '\n'))
			}
			if w.ack != nil {
				w.ack <- err
			}
			if err != nil {
				r.finish(err)
				return
			}
		}
	}
}

func (r *engineRPC) enqueue(ctx context.Context, w rpcWrite) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		return r.err
	case r.writes <- w:
		return nil
	}
}

// respondLater is only used by the reader to reject unsupported requests.
// A peer flooding the bounded writer queue is disconnected.
func (r *engineRPC) respondLater(frame rpcFrame) error {
	select {
	case r.writes <- rpcWrite{ctx: context.Background(), frame: frame}:
		return nil
	default:
		return errors.New("engine RPC response queue full")
	}
}

func (r *engineRPC) write(ctx context.Context, frame rpcFrame) error {
	ack := make(chan error, 1)
	if err := r.enqueue(ctx, rpcWrite{ctx, frame, ack}); err != nil {
		return err
	}
	return r.awaitWrite(ctx, ack)
}
func (r *engineRPC) awaitWrite(ctx context.Context, ack <-chan error) error {
	select {
	case err := <-ack:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		select {
		case err := <-ack:
			return err
		default:
			return r.err
		}
	}
}

func (r *engineRPC) call(ctx context.Context, method string, params any, result any) error {
	ch, forget, err := r.request(ctx, method, params)
	if err != nil {
		return err
	}
	defer forget()
	select {
	case reply := <-ch:
		if reply.err != nil || result == nil {
			return reply.err
		}
		return json.Unmarshal(reply.data, result)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// request queues a native call and exposes its eventual response. ACP prompt
// stays outstanding until the entire turn finishes.
func (r *engineRPC) request(ctx context.Context, method string, params any) (<-chan rpcReply, func(), error) {
	ch := make(chan rpcReply, 1)
	forget, err := r.submit(ctx, ctx, method, params, nil, func(reply rpcReply) { ch <- reply })
	return ch, forget, err
}

// deliver runs in wire order, outside the transport lock. ACP uses the reply
// itself as its turn boundary, including when EOF follows in the same read.
func (r *engineRPC) submit(ctx, writeCtx context.Context, method string, params any, ack chan error, deliver func(rpcReply)) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.err != nil {
		defer r.mu.Unlock()
		return nil, r.err
	}
	r.next++
	id := strconv.FormatUint(r.next, 10)
	r.waiters[id] = deliver
	r.mu.Unlock()
	forget := func() { r.mu.Lock(); delete(r.waiters, id); r.mu.Unlock() }
	w := rpcWrite{ctx: writeCtx, ack: ack, frame: rpcFrame{ID: json.RawMessage(id), Method: method, Params: data}}
	if err = r.enqueue(ctx, w); err != nil {
		forget()
		return nil, err
	}
	return forget, nil
}

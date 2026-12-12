package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
)

var (
	ErrEngineCapacity      = errors.New("engine concurrency limit reached")
	ErrWorkerEngineBusy    = errors.New("worker already owns an engine")
	ErrEngineManagerClosed = errors.New("engine manager closed")
)

// The factory constructs a fresh, unopened driver for each reservation.
type EngineManager struct {
	bootID         string
	mu             sync.Mutex
	retired        []*EngineHandle // bounded replay for final events after process exit
	active         map[string]*EngineHandle
	limit, history int
	factories      map[string]func() EngineDriver
	epoch          uint64
	closed         bool
}

func NewEngineManager(limit, history int, factory func() EngineDriver) (*EngineManager, error) {
	if limit < 1 || history < 1 || factory == nil {
		return nil, errors.New("engine limit, history and driver factory are required")
	}
	return &EngineManager{bootID: uuid4(), active: make(map[string]*EngineHandle), limit: limit, history: history, factories: map[string]func() EngineDriver{appDriver: factory}}, nil
}

type EngineRecord struct {
	Cursor uint64          `json:"cursor"`
	Event  json.RawMessage `json:"event"`
}

type EngineEventPage struct {
	more       bool
	after      *uint64
	Records    []EngineRecord `json:"records"`
	NextCursor uint64         `json:"nextCursor"`
	Truncated  bool           `json:"truncated"` // Events after the supplied cursor were evicted.
	Done       bool           `json:"done"`      // The reader has reached the final cursor.
}

type EngineHandle struct {
	identity SessionRef // immutable reservation identity
	driver   EngineDriver
	mu       sync.Mutex
	ring     []EngineRecord
	latest   uint64
	done     chan struct{}
}

// Open reserves capacity before starting the process. A handle remains
// replayable by its owner after it is retired from the active worker index.
func (m *EngineManager) Open(ctx context.Context, s OpenSpec) (*EngineHandle, SessionRef, error) {
	return m.open(ctx, s, nil)
}
func (m *EngineManager) open(ctx context.Context, s OpenSpec, reserve func(SessionRef) error) (*EngineHandle, SessionRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, SessionRef{}, err
	}
	if s.WorkerID == "" {
		return nil, SessionRef{}, errors.New("missing worker ID")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, SessionRef{}, ErrEngineManagerClosed
	}
	if m.active[s.WorkerID] != nil {
		m.mu.Unlock()
		return nil, SessionRef{}, ErrWorkerEngineBusy
	}
	if len(m.active) >= m.limit {
		m.mu.Unlock()
		return nil, SessionRef{}, ErrEngineCapacity
	}
	factory := m.factories[firstNonEmpty(s.Driver, appDriver)]
	if factory == nil {
		m.mu.Unlock()
		return nil, SessionRef{}, errors.New("unknown structured engine driver: " + s.Driver)
	}
	m.epoch++
	s.HandleID, s.Epoch = uuid4(), m.epoch
	h := &EngineHandle{identity: SessionRef{WorkerID: s.WorkerID, HandleID: s.HandleID, Epoch: s.Epoch}, driver: factory(), ring: make([]EngineRecord, m.history), done: make(chan struct{})}
	m.active[s.WorkerID] = h
	m.mu.Unlock()
	if reserve != nil {
		ref := h.identity
		ref.ThreadID = s.ThreadID
		if err := reserve(ref); err != nil {
			m.mu.Lock()
			delete(m.active, s.WorkerID)
			close(h.done)
			m.mu.Unlock()
			return nil, SessionRef{}, err
		}
	}
	go m.collect(s.WorkerID, h)
	ref, err := h.driver.Open(ctx, s)
	if err != nil {
		h.Close(context.Background())
		return nil, SessionRef{}, err
	}
	return h, ref, nil
}

func (m *EngineManager) collect(worker string, h *EngineHandle) {
	for e := range h.driver.Events() {
		data, err := MarshalEngineEvent(e)
		if err != nil {
			data, _ = MarshalEngineEvent(Fault{e.Header(), "event_encoding", err.Error()})
		}
		h.mu.Lock()
		h.ring[h.latest%uint64(len(h.ring))] = EngineRecord{h.latest + 1, data}
		h.latest++
		h.mu.Unlock()
	}
	h.driver.Close(context.Background())
	m.mu.Lock()
	delete(m.active, worker)
	if len(m.retired) == m.limit {
		copy(m.retired, m.retired[1:])
		m.retired = m.retired[:m.limit-1]
	}
	m.retired = append(m.retired, h)
	close(h.done)
	m.mu.Unlock()
}

func (m *EngineManager) findHandle(ref SessionRef) *EngineHandle {
	m.mu.Lock()
	defer m.mu.Unlock()
	matches := func(h *EngineHandle) bool {
		return h != nil && h.identity.WorkerID == ref.WorkerID && h.identity.HandleID == ref.HandleID && h.identity.Epoch == ref.Epoch
	}
	if h := m.active[ref.WorkerID]; matches(h) {
		return h
	}
	for _, h := range m.retired {
		if matches(h) {
			return h
		}
	}
	return nil
}

func (m *EngineManager) Lookup(worker string) (*EngineHandle, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.active[worker]
	return h, ok
}

func (h *EngineHandle) Caps() Capabilities { return h.driver.Caps() }
func (h *EngineHandle) Send(ctx context.Context, s SendSpec) (TurnRef, error) {
	return h.driver.Send(ctx, s)
}
func (h *EngineHandle) Interrupt(ctx context.Context, t TurnRef) error {
	return h.driver.Interrupt(ctx, t)
}
func (h *EngineHandle) Answer(ctx context.Context, a AnswerSpec) error {
	return h.driver.Answer(ctx, a)
}
func (h *EngineHandle) Snapshot(ctx context.Context) (SessionSnapshot, error) {
	return h.driver.Snapshot(ctx)
}

func (h *EngineHandle) After(cursor uint64, limit int) EngineEventPage {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := uint64(len(h.ring))
	oldest := h.latest - min(h.latest, n)
	page := EngineEventPage{Truncated: cursor < oldest, NextCursor: min(max(cursor, oldest), h.latest)}
	if limit <= 0 || limit > len(h.ring) {
		limit = len(h.ring)
	}
	for i := page.NextCursor; i < h.latest && len(page.Records) < limit; i++ {
		r := h.ring[i%n]
		r.Event = bytes.Clone(r.Event)
		page.Records = append(page.Records, r)
		page.NextCursor = r.Cursor
	}
	select {
	case <-h.done:
		page.Done = page.NextCursor == h.latest
	default:
	}
	return page
}

func (h *EngineHandle) Close(ctx context.Context) error {
	if err := h.driver.Close(ctx); err != nil {
		return err
	}
	select {
	case <-h.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *EngineManager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	results := make(chan error, len(m.active))
	count := len(m.active)
	for _, h := range m.active {
		go func() { results <- h.Close(ctx) }()
	}
	m.mu.Unlock()
	var errs []error
	for range count {
		select {
		case err := <-results:
			if err != nil {
				errs = append(errs, err)
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.Join(errs...)
}

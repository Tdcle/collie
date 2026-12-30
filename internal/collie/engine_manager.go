package collie

import (
	"bytes"
	"context"
	"database/sql"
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
	journal        *sql.DB
	bootID         string
	mu             sync.Mutex
	retired        []*EngineHandle // bounded replay for final events after process exit
	active         map[string]*EngineHandle
	limit, history int
	factories      map[string]func() EngineDriver
	epoch          uint64
	closed         bool
	keepAwake      *keepAwakeController
}

func NewEngineManager(limit, history int, factory func() EngineDriver) (*EngineManager, error) {
	if limit < 1 || history < 1 || factory == nil {
		return nil, errors.New("engine limit, history and driver factory are required")
	}
	return &EngineManager{
		bootID:    uuid4(),
		active:    make(map[string]*EngineHandle),
		limit:     limit,
		history:   history,
		factories: map[string]func() EngineDriver{appDriver: factory},
		keepAwake: newKeepAwakeController(defaultKeepAwakeGrace, nil),
	}, nil
}

type EngineRecord struct {
	Cursor uint64          `json:"cursor"`
	Event  json.RawMessage `json:"event"`
}

type EngineEventPage struct {
	replay     bool
	more       bool
	after      *uint64
	Records    []EngineRecord `json:"records"`
	NextCursor uint64         `json:"nextCursor"`
	Truncated  bool           `json:"truncated"` // Events after the supplied cursor were evicted.
	Done       bool           `json:"done"`      // The reader has reached the final cursor.
}

type EngineHandle struct {
	identity       SessionRef // immutable reservation identity
	manager        *EngineManager
	driver         EngineDriver
	driverName     string
	sessionState   string // guarded by manager.mu: starting, running, idle, waiting_input
	mu             sync.Mutex
	ring           []EngineRecord
	latest         uint64
	floor, exposed uint64
	bytes          int
	lastDelta      *Delta
	journalErr     error
	done           chan struct{}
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
	driverName := firstNonEmpty(s.Driver, appDriver)
	s.HandleID, s.Epoch = uuid4(), m.epoch
	h := &EngineHandle{
		identity:     SessionRef{WorkerID: s.WorkerID, HandleID: s.HandleID, Epoch: s.Epoch},
		manager:      m,
		driver:       factory(),
		driverName:   driverName,
		sessionState: "starting",
		ring:         make([]EngineRecord, m.history),
		done:         make(chan struct{}),
	}
	m.active[s.WorkerID] = h
	m.syncKeepAwakeLocked()
	m.mu.Unlock()
	if reserve != nil {
		ref := h.identity
		ref.ThreadID = s.ThreadID
		if err := reserve(ref); err != nil {
			m.mu.Lock()
			delete(m.active, s.WorkerID)
			close(h.done)
			m.syncKeepAwakeLocked()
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
		m.publish(h, e)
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
	m.syncKeepAwakeLocked()
	m.mu.Unlock()
}

func (m *EngineManager) hasActiveKeepAwakeSessionLocked() bool {
	for _, h := range m.active {
		if h == nil {
			continue
		}
		if h.sessionState == "starting" || h.sessionState == "running" {
			return true
		}
	}
	return false
}

// ActiveWorkCount returns the number of active engine handles that are starting,
// running a turn, or waiting for user input. Nil-safe.
func (m *EngineManager) ActiveWorkCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, h := range m.active {
		if h == nil {
			continue
		}
		if h.sessionState == "starting" || h.sessionState == "running" || h.sessionState == "waiting_input" {
			count++
		}
	}
	return count
}

func engineDriverToKind(driver string) string {
	switch driver {
	case appDriver:
		return "codex"
	case acpDriver:
		return "agy"
	default:
		return kinds[driver]
	}
}

// ActiveWorkCountForKind returns the number of active engine handles matching
// the given canonical agent kind that are starting, running a turn, or waiting
// for user input. Nil-safe.
func (m *EngineManager) ActiveWorkCountForKind(kind string) int {
	canon := kinds[kind]
	if m == nil || canon == "" {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, h := range m.active {
		if h == nil {
			continue
		}
		if engineDriverToKind(h.driverName) != canon {
			continue
		}
		if h.sessionState == "starting" || h.sessionState == "running" || h.sessionState == "waiting_input" {
			count++
		}
	}
	return count
}

func (m *EngineManager) syncKeepAwakeLocked() {
	if m.keepAwake == nil {
		return
	}
	m.keepAwake.Sync(m.hasActiveKeepAwakeSessionLocked())
}

func (m *EngineManager) setHandleState(h *EngineHandle, state string) {
	if m == nil || h == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	h.sessionState = state
	m.syncKeepAwakeLocked()
}

func (m *EngineManager) setHandleStateIf(h *EngineHandle, wantCurrent, next string) {
	if m == nil || h == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.sessionState == wantCurrent {
		h.sessionState = next
		m.syncKeepAwakeLocked()
	}
}

func (m *EngineManager) setKeepAwake(ka *keepAwakeController) {
	m.mu.Lock()
	old := m.keepAwake
	m.keepAwake = ka
	m.syncKeepAwakeLocked()
	m.mu.Unlock()
	if old != nil && old != ka {
		old.Close()
	}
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
	ref, err := h.driver.Send(ctx, s)
	if err == nil && h.manager != nil {
		h.manager.setHandleState(h, "running")
	}
	return ref, err
}
func (h *EngineHandle) Interrupt(ctx context.Context, t TurnRef) error {
	return h.driver.Interrupt(ctx, t)
}
func (h *EngineHandle) Answer(ctx context.Context, a AnswerSpec) error {
	err := h.driver.Answer(ctx, a)
	if err == nil && h.manager != nil {
		h.manager.setHandleState(h, "running")
	}
	return err
}
func (h *EngineHandle) Snapshot(ctx context.Context) (SessionSnapshot, error) {
	return h.driver.Snapshot(ctx)
}

func (h *EngineHandle) After(cursor uint64, limit int) EngineEventPage {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := uint64(len(h.ring))
	h.exposed = h.latest
	oldest := max(h.floor, h.latest-min(h.latest, n))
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
	ka := m.keepAwake
	results := make(chan error, len(m.active))
	count := len(m.active)
	for _, h := range m.active {
		go func() { results <- h.Close(ctx) }()
	}
	m.mu.Unlock()
	if ka != nil {
		defer ka.Close()
	}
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

const ringBytes = 8 << 20

// Only the collector writes. Never extend a delta already observed by a
// reader, even if a new chunk belongs to the same native item.
func (m *EngineManager) publish(h *EngineHandle, e EngineEvent) {
	h.mu.Lock()
	n := uint64(len(h.ring))
	d, isDelta := e.(Delta)
	merge := isDelta && h.lastDelta != nil && h.exposed < h.latest && d.TurnRef == h.lastDelta.TurnRef && d.ItemID == h.lastDelta.ItemID && len(d.Text)+len(h.lastDelta.Text) <= 8192
	if merge {
		d.Text = h.lastDelta.Text + d.Text
		e = d
		h.latest--
		h.bytes -= len(h.ring[h.latest%n].Event)
	}
	h.lastDelta = nil
	if isDelta {
		h.lastDelta = &d
	}
	data, err := MarshalEngineEvent(e)
	if err != nil || len(data) > batchBytes/2 {
		// Never turn a clipped final answer into an automatic submission.
		if e.engineKind() == "turnCompleted" {
			e = TurnCompleted{EventHeader: e.Header(), Status: "unconfirmed", Error: json.RawMessage(`{"message":"oversized or invalid native outcome"}`)}
		} else {
			e = Fault{e.Header(), "event_encoding", "oversized or invalid engine event"}
		}
		data, _ = MarshalEngineEvent(e)
	}
	if m.journal != nil && protectedEvent(e) {
		_, err = m.journal.Exec("INSERT INTO engine_replay(handle,epoch,worker,cursor,event) VALUES(?,?,?,?,?)", h.identity.HandleID, h.identity.Epoch, h.identity.WorkerID, h.latest+1, data)
		if err != nil {
			h.journalErr = err
		}
	}
	for h.latest > h.floor && (h.latest-h.floor >= n || h.bytes+len(data) > ringBytes) {
		slot := h.floor % n
		h.bytes -= len(h.ring[slot].Event)
		h.ring[slot] = EngineRecord{}
		h.floor++
	}
	h.ring[h.latest%n] = EngineRecord{h.latest + 1, data}
	h.latest++
	h.bytes += len(data)
	h.mu.Unlock()
	switch ev := e.(type) {
	case Ready:
		m.setHandleStateIf(h, "starting", "idle")
	case Delta, ToolActivity, PlanUpdate:
		m.setHandleState(h, "running")
	case InputRequest:
		if ev.Phase == "requested" {
			m.setHandleState(h, "waiting_input")
		} else if ev.Phase == "resolved" {
			m.setHandleState(h, "running")
		}
	case TurnCompleted, Fault:
		m.setHandleState(h, "idle")
	}
}

package collie

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type stubRouterDriver struct {
	mu           sync.Mutex
	openSpecs    []OpenSpec
	sentTexts    []string
	interrupted  []TurnRef
	answered     []AnswerSpec
	closed       bool
	nextThreadID string
	activeTurn   *TurnRef
	seq          uint64
	evCh         chan EngineEvent
	ref          SessionRef
}

func newStubRouterDriver(threadID string) *stubRouterDriver {
	return &stubRouterDriver{
		nextThreadID: threadID,
		evCh:         make(chan EngineEvent, 32),
	}
}

func (d *stubRouterDriver) Caps() Capabilities {
	return Capabilities{Resume: true, Interrupt: true, CommandApproval: true, UserInput: true}
}

func (d *stubRouterDriver) Events() <-chan EngineEvent { return d.evCh }

func (d *stubRouterDriver) Open(_ context.Context, spec OpenSpec) (SessionRef, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.openSpecs = append(d.openSpecs, spec)
	tid := spec.ThreadID
	if tid == "" {
		tid = d.nextThreadID
	}
	d.ref = SessionRef{
		WorkerID: spec.WorkerID,
		HandleID: spec.HandleID,
		Epoch:    spec.Epoch,
		ThreadID: tid,
	}
	return d.ref, nil
}

func (d *stubRouterDriver) Send(_ context.Context, spec SendSpec) (TurnRef, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sentTexts = append(d.sentTexts, spec.Text)
	turn := TurnRef{SessionRef: d.ref, TurnID: "turn-1"}
	d.activeTurn = &turn
	return turn, nil
}

func (d *stubRouterDriver) Interrupt(_ context.Context, turn TurnRef) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.interrupted = append(d.interrupted, turn)
	d.activeTurn = nil
	return nil
}

func (d *stubRouterDriver) Answer(_ context.Context, ans AnswerSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.answered = append(d.answered, ans)
	return nil
}

func (d *stubRouterDriver) Snapshot(_ context.Context) (SessionSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return SessionSnapshot{
		Sequence:   d.seq,
		SessionRef: d.ref,
		ActiveTurn: d.activeTurn,
		Closed:     d.closed,
	}, nil
}

func (d *stubRouterDriver) Close(_ context.Context) error {
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		close(d.evCh)
	}
	d.mu.Unlock()
	return nil
}

func (d *stubRouterDriver) emit(ev EngineEvent) {
	d.mu.Lock()
	d.seq++
	d.mu.Unlock()
	d.evCh <- ev
}

func (d *stubRouterDriver) clearActiveTurn() {
	d.mu.Lock()
	d.activeTurn = nil
	d.mu.Unlock()
}

func newRouterEngineTestSuper(t *testing.T, dir string, factory func() EngineDriver) (*Server, *Super) {
	t.Helper()
	mgr, err := NewEngineManager(4, 64, factory)
	if err != nil {
		t.Fatalf("NewEngineManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	srv := &Server{
		home:    dir,
		engines: mgr,
	}
	srv.initReceipts(dir)
	if srv.receipts == nil {
		t.Fatal("initReceipts returned nil")
	}
	t.Cleanup(func() { _ = srv.receipts.Close() })

	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() { _ = sp.db.Close() })
	srv.sup = sp
	return srv, sp
}

func TestRouterEngineLifecycleAndAutoResume(t *testing.T) {
	dir := t.TempDir()
	var driversMu sync.Mutex
	var drivers []*stubRouterDriver
	factory := func() EngineDriver {
		driversMu.Lock()
		defer driversMu.Unlock()
		d := newStubRouterDriver("native-router-session-1")
		drivers = append(drivers, d)
		return d
	}

	srv, sp := newRouterEngineTestSuper(t, dir, factory)
	ctx := context.Background()

	// 1. Default RouterEngine=false preserves existing herdr-only requirement.
	if _, ok := sp.liveSnapshot(ctx); ok {
		t.Fatalf("expected liveSnapshot=false when RouterEngine=false and herdr=nil")
	}

	// 2. Enable Phase D1 native RouterEngine (without herdr).
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.st.Settings.RouterEngine = true
	sp.mu.Unlock()

	snap, ok := sp.liveSnapshot(ctx)
	if !ok || !snap.answered[""] {
		t.Fatalf("expected liveSnapshot=true with local answered when RouterEngine=true, got ok=%v answered=%v", ok, snap.answered)
	}

	target := &Machine{ID: "", Name: "hub", Local: true, Online: true}
	resumed, err := sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "gpt-6.3-astra", "high")
	if err != nil {
		t.Fatalf("openRouterEngine: %v", err)
	}
	if resumed {
		t.Fatalf("expected fresh open on first start, got resumed=true")
	}

	// Verify liveSnapshot projects native Router and superStateWithLive exposes Driver.
	snap, ok = sp.liveSnapshot(ctx)
	if !ok {
		t.Fatalf("liveSnapshot failed after open")
	}
	ra, exists := snap.live[routerName]
	if !exists || !isRouterEnginePane(ra.Pane) || ra.Session != "native-router-session-1" || ra.Status != "idle" {
		t.Fatalf("unexpected router liveAgent: exists=%v ra=%+v", exists, ra)
	}
	view := srv.superStateWithLive(snap.live)
	if !view.Router.Alive || view.Router.Driver != appDriver || view.Router.Kind != "codex" {
		t.Fatalf("unexpected routerView: %+v", view.Router)
	}

	// 3. Send a turn, emit an InputRequest + TurnCompleted with Usage.
	if err := sp.sendRouterEngine(ctx, "[collie] hello", nil, false); err != nil {
		t.Fatalf("sendRouterEngine: %v", err)
	}
	snap, _ = sp.liveSnapshot(ctx)
	if snap.live[routerName].Status != "working" {
		t.Fatalf("expected working after send, got %s", snap.live[routerName].Status)
	}

	driversMu.Lock()
	d1 := drivers[0]
	driversMu.Unlock()

	used := int64(120000)
	win := int64(200000)
	d1.emit(&InputRequest{
		EventHeader:  EventHeader{TurnRef: TurnRef{SessionRef: d1.ref, TurnID: "turn-1"}, Sequence: 1},
		InputDetails: InputDetails{NativeID: json.RawMessage(`"req-1"`), Method: "command/approval"},
		Phase:        "requested",
	})
	d1.clearActiveTurn()
	d1.emit(&TurnCompleted{
		EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: d1.ref, TurnID: "turn-1"}, Sequence: 2},
		Status:      "completed",
		Usage:       &Usage{ContextUsedTokens: &used, ModelContextWindow: &win},
	})

	// Allow engine manager pump goroutine to ingest events into ring buffer.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sp.pollRouterEngine(ctx)
		if sp.routerEngineUsage().Pct() == 60 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if pct := sp.routerEngineUsage().Pct(); pct != 60 {
		t.Fatalf("expected router usage 60%%, got %d%%", pct)
	}
	d1.mu.Lock()
	ansCount := len(d1.answered)
	d1.mu.Unlock()
	if ansCount != 1 {
		t.Fatalf("expected 1 auto-approved InputRequest, got %d", ansCount)
	}

	// 4. Native interrupt + structured turn failure capture.
	if err := sp.sendRouterEngine(ctx, "[collie] second", nil, false); err != nil {
		t.Fatalf("second sendRouterEngine: %v", err)
	}
	if err := sp.interruptRouterEngine(ctx); err != nil {
		t.Fatalf("interruptRouterEngine: %v", err)
	}
	d1.mu.Lock()
	intCount := len(d1.interrupted)
	d1.mu.Unlock()
	if intCount != 1 {
		t.Fatalf("expected 1 structured Interrupt call, got %d", intCount)
	}

	if err := sp.sendRouterEngine(ctx, "[collie] third", nil, false); err != nil {
		t.Fatalf("third sendRouterEngine: %v", err)
	}
	d1.clearActiveTurn()
	d1.emit(&TurnCompleted{
		EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: d1.ref, TurnID: "turn-1"}, Sequence: 3},
		Status:      "failed",
		Error:       json.RawMessage(`{"message":"upstream 503 overloaded"}`),
	})
	deadline = time.Now().Add(2 * time.Second)
	var gotErr string
	for time.Now().Before(deadline) {
		sp.pollRouterEngine(ctx)
		if gotErr = sp.takeRouterEngineError(); gotErr != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if gotErr != "upstream 503 overloaded" {
		t.Fatalf("expected structured error 'upstream 503 overloaded', got %q", gotErr)
	}

	// 5. Simulate Hub restart: close handle WITHOUT clearing persisted session,
	// then re-open -> must auto-resume "native-router-session-1".
	sp.closeRouterEngine(ctx, false)
	resumed, err = sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "gpt-6.3-astra", "high")
	if err != nil {
		t.Fatalf("resume openRouterEngine: %v", err)
	}
	if !resumed {
		t.Fatalf("expected resumed=true after Hub restart simulation")
	}
	driversMu.Lock()
	d2 := drivers[1]
	driversMu.Unlock()
	d2.mu.Lock()
	openSpec2 := d2.openSpecs[0]
	d2.mu.Unlock()
	if openSpec2.ThreadID != "native-router-session-1" {
		t.Fatalf("expected resumed ThreadID=native-router-session-1, got %q", openSpec2.ThreadID)
	}

	// 6. Explicit close with clearSession=true (used by RestartRouter / handover)
	// clears persisted session so next open starts fresh.
	sp.closeRouterEngine(ctx, true)
	resumed, err = sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "gpt-6.3-astra", "high")
	if err != nil {
		t.Fatalf("fresh openRouterEngine after clear: %v", err)
	}
	if resumed {
		t.Fatalf("expected resumed=false after clearSession=true")
	}
	driversMu.Lock()
	d3 := drivers[2]
	driversMu.Unlock()
	d3.mu.Lock()
	openSpec3 := d3.openSpecs[0]
	d3.mu.Unlock()
	if openSpec3.ThreadID != "" {
		t.Fatalf("expected empty ThreadID for fresh session, got %q", openSpec3.ThreadID)
	}
}

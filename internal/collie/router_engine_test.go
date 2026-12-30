package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubRouterDriver struct {
	mu               sync.Mutex
	openSpecs        []OpenSpec
	sentTexts        []string
	interrupted      []TurnRef
	answered         []AnswerSpec
	closed           bool
	nextThreadID     string
	activeTurn       *TurnRef
	rejectConcurrent bool
	busyRejects      int
	seq              uint64
	evCh             chan EngineEvent
	ref              SessionRef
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
	if d.rejectConcurrent && (d.activeTurn != nil || d.closed) {
		d.busyRejects++
		return TurnRef{}, errors.New("engine session stale, busy or closed")
	}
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

	sp := openTestSuper(t, srv, dir)
	srv.sup = sp
	sp.st.Settings.DreamAt = "off"
	t.Cleanup(func() { waitRouterLaunch(t, sp) })
	return srv, sp
}

func TestRouterEngineLifecycleAndAutoResume(t *testing.T) {
	t.Parallel()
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

	// 1. Native RouterEngine is unconditional for supported structured kinds (codex/agy/pi).
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.mu.Unlock()

	snap, ok := sp.liveSnapshot(ctx)
	if !ok || !snap.answered[""] {
		t.Fatalf("expected liveSnapshot=true with local answered for codex RouterEngine, got ok=%v answered=%v", ok, snap.answered)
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
	sp.pollRouterEngine(ctx)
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
		sp.mu.Lock()
		gotErr = sp.takeRouterEngineErrorLocked()
		sp.mu.Unlock()
		if gotErr != "" {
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

func TestRouterEngineBusyDeliveryQueuesAndFlushes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var driversMu sync.Mutex
	var drivers []*stubRouterDriver
	factory := func() EngineDriver {
		driversMu.Lock()
		defer driversMu.Unlock()
		d := newStubRouterDriver("native-router-busy-1")
		d.rejectConcurrent = true
		drivers = append(drivers, d)
		return d
	}

	_, sp := newRouterEngineTestSuper(t, dir, factory)
	ctx := context.Background()

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.mu.Unlock()

	target := &Machine{ID: "", Name: "hub", Local: true, Online: true}
	if _, err := sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "gpt-6.3-astra", "high"); err != nil {
		t.Fatalf("openRouterEngine: %v", err)
	}
	driversMu.Lock()
	d := drivers[0]
	driversMu.Unlock()

	// 1. First human message is delivered immediately while router is idle.
	sp.mu.Lock()
	t1 := sp.ingestLocked("chat", mainThread, "you", "turn 1 question", "", routerName, "")
	sp.mu.Unlock()
	sp.tick(ctx)

	d.mu.Lock()
	if len(d.sentTexts) != 1 || !strings.Contains(d.sentTexts[0], "turn 1 question") {
		d.mu.Unlock()
		t.Fatalf("expected first turn delivered, got %v", d.sentTexts)
	}
	d.mu.Unlock()
	sp.mu.Lock()
	if t1.Status != "delivered" {
		sp.mu.Unlock()
		t.Fatalf("expected t1 delivered, got %s", t1.Status)
	}
	origHandle := sp.routerEngine.HandleID
	// 2. While turn 1 is still active, a new human trigger arrives.
	t2 := sp.ingestLocked("chat", mainThread, "you", "turn 2 follow-up", "", routerName, "")
	sp.mu.Unlock()

	// Fire concurrent ticks, polls, and direct sendRouterEngine probes under -race.
	var wg sync.WaitGroup
	busyCount := 0
	var busyMu sync.Mutex
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := sp.sendRouterEngine(ctx, "concurrent probe", nil, false); errors.Is(err, errRouterEngineBusy) {
				busyMu.Lock()
				busyCount++
				busyMu.Unlock()
			}
			sp.pollRouterEngine(ctx)
		}()
	}
	sp.tick(ctx)
	wg.Wait()

	if busyCount != 4 {
		t.Fatalf("expected all 4 concurrent probes to get errRouterEngineBusy, got %d", busyCount)
	}
	d.mu.Lock()
	if len(d.sentTexts) != 1 || d.busyRejects != 0 {
		d.mu.Unlock()
		t.Fatalf("expected no busy send to hit driver while working; sent=%d busyRejects=%d", len(d.sentTexts), d.busyRejects)
	}
	d.mu.Unlock()
	sp.mu.Lock()
	if t2.Status != "queued" {
		sp.mu.Unlock()
		t.Fatalf("expected t2 to remain queued while busy, got %s", t2.Status)
	}
	if sp.routerEngine == nil || sp.routerEngine.HandleID != origHandle {
		sp.mu.Unlock()
		t.Fatalf("router engine session should not be restarted while busy")
	}
	sp.mu.Unlock()

	// 3. Finish turn 1 -> next tick automatically flushes t2 on the same session.
	d.clearActiveTurn()
	d.emit(&TurnCompleted{
		EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: d.ref, TurnID: "turn-1"}, Sequence: 1},
		Status:      "completed",
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sp.tick(ctx)
		d.mu.Lock()
		n := len(d.sentTexts)
		d.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	d.mu.Lock()
	if len(d.sentTexts) != 2 || !strings.Contains(d.sentTexts[1], "turn 2 follow-up") {
		d.mu.Unlock()
		t.Fatalf("expected queued trigger flushed after turn 1 completion, got %v", d.sentTexts)
	}
	if d.busyRejects != 0 {
		d.mu.Unlock()
		t.Fatalf("expected zero driver busy rejections, got %d", d.busyRejects)
	}
	d.mu.Unlock()

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.routerAskedAt.IsZero() || len(sp.lastRouter) != 1 || sp.lastRouter[0] != t2 {
		t.Fatalf("previous turn must settle before the new receipt, got %+v", sp.lastRouter)
	}
	if t2.Status != "delivered" {
		t.Fatalf("expected t2 delivered after turn 1 completion, got %s", t2.Status)
	}
	if sp.routerEngine == nil || sp.routerEngine.HandleID != origHandle {
		t.Fatalf("expected same router engine handle after queued delivery")
	}
}

func TestRouterEngineLegacySettingsJSONCompat(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	factory := func() EngineDriver {
		return newStubRouterDriver("native-router-compat-1")
	}

	srv, sp := newRouterEngineTestSuper(t, dir, factory)

	// 1. Legacy herd.db rows containing "router_engine": false/true load cleanly without error.
	for _, legacyJSON := range []string{
		`{"router_kind":"codex","router_engine":false,"worker_kind":"codex","worker_cwd":"/tmp/work","notify_level":"normal"}`,
		`{"router_kind":"agy","router_engine":true,"worker_kind":"codex","worker_cwd":"/tmp/work","notify_level":"normal"}`,
	} {
		if _, err := sp.db.Exec(`INSERT INTO kv(k,v) VALUES('settings',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, legacyJSON); err != nil {
			t.Fatalf("seed legacy settings: %v", err)
		}
		reloaded, err := loadState(sp.db, dir)
		if err != nil {
			t.Fatalf("loadState(%s): %v", legacyJSON, err)
		}
		if reloaded.Settings.WorkerCwd != "/tmp/work" {
			t.Fatalf("unexpected worker_cwd after loading legacy settings: %+v", reloaded.Settings)
		}
	}

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.st.Settings.WorkerKind = "codex"
	sp.st.Settings.WorkerCwd = dir
	sp.mu.Unlock()

	callSettings := func(method string, body any) map[string]any {
		t.Helper()
		var reqBody *bytes.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reqBody = bytes.NewReader(b)
		} else {
			reqBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, "/api/super/settings", reqBody)
		rec := httptest.NewRecorder()
		if method == "GET" {
			srv.superSettings(rec, req)
		} else {
			srv.superSaveSettings(rec, req)
		}
		if rec.Code != 200 {
			t.Fatalf("%s /api/super/settings: status %d body=%s", method, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		return out
	}

	// 2. GET /api/super/settings no longer emits router_engine.
	got := callSettings("GET", nil)
	settingsMap := got["settings"].(map[string]any)
	if _, hasKey := settingsMap["router_engine"]; hasKey {
		t.Fatalf("expected router_engine omitted from GET response, got %+v", settingsMap)
	}

	// 3. Legacy POST containing router_engine is silently ignored without failing or corrupting settings.
	settingsMap["router_engine"] = false
	res := callSettings("POST", map[string]any{"settings": settingsMap, "restart": false})
	outSettings := res["settings"].(map[string]any)
	if _, hasKey := outSettings["router_engine"]; hasKey {
		t.Fatalf("expected router_engine omitted from POST response, got %+v", outSettings)
	}
	if outSettings["worker_cwd"] != dir || outSettings["router_kind"] != "codex" {
		t.Fatalf("settings corrupted after legacy POST: %+v", outSettings)
	}
}

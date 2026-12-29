package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncResponseWriter struct {
	mu      sync.Mutex
	header  http.Header
	buf     bytes.Buffer
	code    int
	flushed chan struct{}
}

func newSyncResponseWriter() *syncResponseWriter {
	return &syncResponseWriter{header: make(http.Header), flushed: make(chan struct{}, 1)}
}

func (w *syncResponseWriter) Header() http.Header { return w.header }
func (w *syncResponseWriter) WriteHeader(code int) {
	w.mu.Lock()
	w.code = code
	w.mu.Unlock()
}
func (w *syncResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}
func (w *syncResponseWriter) Flush() {
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}
func (w *syncResponseWriter) waitFor(t *testing.T, text string, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for !strings.Contains(w.String(), text) {
		select {
		case <-w.flushed:
		case <-deadline:
			t.Fatalf("waiting for %q: %q", text, w.String())
		}
	}
}
func (w *syncResponseWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func seedEngineTestWorker(t *testing.T, sp *Super, name, handleID, taskID, attemptID string) *Worker {
	t.Helper()
	w := &Worker{
		Name:      name,
		Machine:   "hub",
		Kind:      "agy",
		Driver:    acpDriver,
		HandleID:  handleID,
		Epoch:     1,
		Session:   "11111111-1111-1111-1111-111111111111",
		TaskID:    taskID,
		AttemptID: attemptID,
		Thread:    mainThread,
		Task:      "test goal " + name,
		Status:    "working",
	}
	id := spawnIdentity{RequestID: "req-" + attemptID}
	if err := sp.registerDispatch(w, id, "", ""); err != nil {
		t.Fatalf("registerDispatch: %v", err)
	}
	if err := sp.recordAttemptAck(w, "start", "confirmed", "", w.Session); err != nil {
		t.Fatalf("recordAttemptAck: %v", err)
	}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.mu.Unlock()
	return w
}

func TestDeliverBoundUnlocksRequestsDuringWakeSend(t *testing.T) {
	t.Parallel()
	for _, target := range []string{routerName, "worker"} {
		t.Run(target, func(t *testing.T) {
			s, sp := newTestServerEnv(t)
			w := seedEngineTestWorker(t, sp, "worker", "handle", "task", "attempt")
			w.Machine = "node"
			ref := w.engineRef()
			if target == routerName {
				sp.routerEngine = &routerEngineState{Machine: "node", HandleID: "router", Epoch: 1}
				ref = sp.routerEngine.ref()
			}
			_, err := sp.db.Exec(`INSERT INTO task_outbox VALUES('wake','task','attempt','','','report_progress','{}','pending',1,0)`)
			if err != nil {
				t.Fatal(err)
			}
			sends := 0
			handler := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if !sp.requestMu.TryLock() {
					t.Error("requestMu held during " + r.URL.Path)
				} else {
					sp.requestMu.Unlock()
				}
				if r.URL.Path == enginePath+"send" {
					sends++
				}
				writeJSON(rw, 200, TurnRef{SessionRef: ref, TurnID: "turn"})
			})
			s.fleet.attach(&Machine{ID: "node", Online: true, client: &http.Client{Transport: &nodeHTTPTransport{handler: handler}}})
			tr := &Trigger{ID: "event", OutboxID: "wake", Text: "test", Status: "queued", Targets: []string{target}}
			for range 2 {
				sp.deliver(t.Context(), target, "", []*Trigger{tr})
			}
			if status, err := sp.wakeStatus("wake"); err != nil || status != "delivered" || sends != 1 || tr.Status != "delivered" {
				t.Fatalf("sends=%d trigger=%s wake=%s err=%v", sends, tr.Status, status, err)
			}
		})
	}
}

func TestOpenReadOnlyDBPoolAndMemoryFallback(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	rw, err := openDB(path)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer rw.Close()

	ro, err := openReadOnlyDB(path, rw)
	if err != nil {
		t.Fatalf("openReadOnlyDB: %v", err)
	}
	defer ro.Close()
	if ro == rw {
		t.Fatalf("expected distinct read-only pool for file DB")
	}
	if got := ro.Stats().MaxOpenConnections; got != 4 {
		t.Fatalf("roDB MaxOpenConnections = %d, want 4", got)
	}
	if got := rw.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("rwDB MaxOpenConnections = %d, want 1", got)
	}
	// Read-only pool must reject writes.
	if _, err := ro.Exec(`INSERT INTO kv(k,v) VALUES('ro_test','1')`); err == nil {
		t.Fatalf("expected write on roDB to fail")
	}

	// Concurrent writes on rw and reads on ro under -race.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			if _, err := rw.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, "k", i); err != nil {
				t.Errorf("rw write %d: %v", i, err)
				return
			}
		}
	}()
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				var v string
				err := ro.QueryRow(`SELECT v FROM kv WHERE k='k'`).Scan(&v)
				if err != nil && err.Error() != "sql: no rows in result set" {
					t.Errorf("ro read: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()

	// In-memory DB must gracefully fall back to sharing fallback.
	mem, err := openDB(":memory:")
	if err != nil {
		t.Fatalf("openDB(:memory:): %v", err)
	}
	defer mem.Close()
	memRO, err := openReadOnlyDB(":memory:", mem)
	if err != nil {
		t.Fatalf("openReadOnlyDB(:memory:): %v", err)
	}
	if memRO != mem {
		t.Fatalf("expected :memory: roDB to fall back to rw DB")
	}
}

func TestConsumeEnginePagePreDecodeAndNotify(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w1", "h-notify", "t-notify", "a-notify")

	// Invalid JSON must fail before opening any transaction.
	beforeTx := poolStats(sp.db).Transactions
	_, err := sp.ledger.consumeEnginePage(*w, EngineEventPage{
		Records: []EngineRecord{{Cursor: 1, Event: json.RawMessage(`{invalid`)}},
	}, SessionSnapshot{})
	if err == nil {
		t.Fatalf("expected unmarshal error")
	}
	if afterTx := poolStats(sp.db).Transactions; afterTx != beforeTx {
		t.Fatalf("expected no SQLite transaction on decode failure, before=%d after=%d", beforeTx, afterTx)
	}

	// Subscribe and verify consumeEnginePage wakes subscribers on commit.
	ch, unsub := sp.ledger.subscribeEngineEvents(w.HandleID)
	defer unsub()

	raw, err := MarshalEngineEvent(&Delta{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: w.engineRef(), TurnID: "turn-1"},
			Sequence: 1,
		},
		ItemID: "item-1",
		Text:   "hello world",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := sp.ledger.consumeEnginePage(*w, EngineEventPage{
		Records:    []EngineRecord{{Cursor: 1, Event: raw}},
		NextCursor: 1,
	}, SessionSnapshot{SessionRef: w.engineRef(), Sequence: 1}); err != nil {
		t.Fatalf("consumeEnginePage: %v", err)
	}

	select {
	case <-ch:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("expected engine event notification after commit")
	}
}

func TestStreamEngineChatWakesOnConsumeNotification(t *testing.T) {
	t.Parallel()
	srv, sp := newTestServerEnv(t)
	worker := *seedEngineTestWorker(t, sp, "w-chat", "h-chat-wake", "t-chat-wake", "a-chat-wake")

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/api/ext/chat", nil).WithContext(ctx)
	rec := newSyncResponseWriter()

	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.streamEngineChat(rec, req, worker)
	}()

	defer func() { cancel(); <-done }()
	// Initial status follows subscription and the first catch-up query.
	rec.waitFor(t, "event: status", 3*time.Second)

	start := time.Now()
	raw, err := MarshalEngineEvent(&Delta{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: worker.engineRef(), TurnID: "turn-wake"},
			Sequence: 1,
		},
		ItemID: "msg-1",
		Text:   "instant-wake-payload",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := sp.ledger.consumeEnginePage(worker, EngineEventPage{
		Records:    []EngineRecord{{Cursor: 1, Event: raw}},
		NextCursor: 1,
	}, SessionSnapshot{SessionRef: worker.engineRef(), Sequence: 1}); err != nil {
		t.Fatalf("consumeEnginePage: %v", err)
	}

	// Must wake well before the 3s fallback heartbeat.
	rec.waitFor(t, "instant-wake-payload", time.Second)
	elapsed := time.Since(start)
	if elapsed >= 2*time.Second {
		t.Fatalf("expected notification wake << 3s fallback, got %v", elapsed)
	}
}

func TestApplyEnginePageConcurrentStateAccess(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w-conc", "h-conc", "t-conc", "a-conc")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			sp.mu.Lock()
			_ = sp.st.Workers[w.Name].Status
			sp.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
	}()

	for seq := uint64(1); seq <= 10; seq++ {
		raw, err := MarshalEngineEvent(&Delta{
			EventHeader: EventHeader{
				TurnRef:  TurnRef{SessionRef: w.engineRef(), TurnID: "turn-conc"},
				Sequence: seq,
			},
			ItemID: "msg-1",
			Text:   "chunk",
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if err := sp.applyEnginePage(context.Background(), *w, EngineEventPage{
			Records:    []EngineRecord{{Cursor: seq, Event: raw}},
			NextCursor: seq,
		}, SessionSnapshot{
			SessionRef: w.engineRef(),
			Sequence:   seq,
			ActiveTurn: &TurnRef{SessionRef: w.engineRef(), TurnID: "turn-conc"},
		}); err != nil {
			t.Fatalf("applyEnginePage seq %d: %v", seq, err)
		}
	}
	wg.Wait()
}

func TestWorkerHistoryBypassesBusyWriter(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	sp.st.Workers["old"] = &Worker{Name: "old", Task: "archived task", Ended: true, Session: "saved"}
	if err := saveState(sp.db, sp.st, nil); err != nil {
		t.Fatal(err)
	}
	delete(sp.st.Workers, "old")
	writer, err := sp.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if out, ok := sp.Show("old"); !ok || !strings.Contains(out, "archived task") {
			t.Errorf("Show = %q, %v", out, ok)
		}
		if w, err := sp.resumeFrom("old"); err != nil || w.Session != "saved" {
			t.Errorf("resume = %+v, %v", w, err)
		}
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("name", "old")
		rec := httptest.NewRecorder()
		s.superWorkerDetail(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "archived task") {
			t.Errorf("worker detail = %d %s", rec.Code, rec.Body.String())
		}
		if out, err := sp.listWork(listOptions{history: true}); err != nil || !strings.Contains(out, "old") {
			t.Errorf("list = %q, %v", out, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		writer.Close()
		<-done
		t.Fatal("worker history waited for the single writer")
	}
}

func TestShowBlockedReaderRechecksWorkerWithoutHoldingMutex(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	sp.roDB.SetMaxOpenConns(1)
	reader, err := sp.roDB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	before := sp.roDB.Stats().WaitCount
	done := make(chan string, 1)
	go func() {
		out, _ := sp.Show("reused")
		done <- out
	}()
	deadline := time.Now().Add(3 * time.Second)
	for sp.roDB.Stats().WaitCount == before {
		if time.Now().After(deadline) {
			t.Fatal("Show never reached the read pool")
		}
		time.Sleep(time.Millisecond)
	}
	if !sp.mu.TryLock() {
		t.Fatal("Show held sp.mu while waiting for SQLite")
	}
	sp.st.Workers["reused"] = &Worker{Name: "reused", Task: "new generation"}
	sp.mu.Unlock()
	reader.Close()
	if out := <-done; !strings.Contains(out, "new generation") {
		t.Fatalf("Show missed concurrently installed worker: %q", out)
	}
}

func TestEngineUnavailableAndShowUnlockedConcurrency(t *testing.T) {
	t.Parallel()
	_, sp := newTestServerEnv(t)
	w := seedEngineTestWorker(t, sp, "w-unavail", "h-unavail", "t-unavail", "a-unavail")

	raw, err := MarshalEngineEvent(&Delta{
		EventHeader: EventHeader{
			TurnRef:  TurnRef{SessionRef: w.engineRef(), TurnID: "turn-1"},
			Sequence: 1,
		},
		ItemID: "msg-1",
		Text:   "partial before 404",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var wg sync.WaitGroup
	stopReader := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopReader:
				return
			default:
				if out, ok := sp.Show(w.Name); !ok || !strings.Contains(out, w.Name) {
					t.Errorf("Show(%q) failed: ok=%v", w.Name, ok)
					return
				}
				sp.mu.Lock()
				_ = sp.st.Workers[w.Name].Status
				sp.mu.Unlock()
			}
		}
	}()

	notFound := &engineHTTPError{status: 404, message: "handle gone"}
	_ = sp.engineUnavailable(*w, EngineEventPage{
		Records:    []EngineRecord{{Cursor: 1, Event: raw}},
		NextCursor: 1,
	}, notFound)
	_ = sp.engineUnavailable(*w, EngineEventPage{}, notFound)
	_ = sp.engineUnavailable(*w, EngineEventPage{}, notFound)

	close(stopReader)
	wg.Wait()

	sp.mu.Lock()
	cur := sp.st.Workers[w.Name]
	ended, status := cur.Ended, cur.Status
	sp.mu.Unlock()
	if !ended || status != "gone" {
		t.Fatalf("expected worker ended/gone after 3x 404, got ended=%v status=%q", ended, status)
	}
	if out, ok := sp.Show(w.Name); !ok || !strings.Contains(out, "partial before 404") {
		t.Fatalf("expected Show output to include consumed delta, got ok=%v out=%q", ok, out)
	}
}

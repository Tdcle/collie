package collie

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func watchFixture(t *testing.T) (*Super, *Worker, SessionSnapshot) {
	l, w := failureWorker(t)
	sp := &Super{db: l.db, ledger: l, st: defaultState("")}
	sp.st.Workers[w.Name] = &w
	return sp, &w, SessionSnapshot{SessionRef: w.engineRef(), Sequence: 1}
}
func watchEvent(t *testing.T, sp *Super, w *Worker, event EngineEvent) {
	t.Helper()
	p := EngineEventPage{Records: []EngineRecord{{Cursor: event.Header().Sequence, Event: ledgerOK[[]byte](t)(MarshalEngineEvent(event))}}}
	ledgerOK[string](t)(sp.ledger.consumeEnginePage(*w, p, SessionSnapshot{}))
}
func emptyEvent(w *Worker, seq uint64) TurnCompleted {
	return TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: seq}, Status: "completed", FinalText: " \n"}
}
func checkWatch(t *testing.T, sp *Super, w *Worker, snap *SessionSnapshot, at time.Time) {
	t.Helper()
	if err := sp.watchEngineLocked(w, snap, at); err != nil {
		t.Fatal(err)
	}
}
func reportWatch(t *testing.T, sp *Super, w *Worker, kind string) {
	t.Helper()
	ledgerOK[TaskReceipt](t)(sp.ledger.Report(ReportPayloadV1{TaskID: w.TaskID, AttemptID: w.AttemptID, EventID: "report", Seq: 1, Kind: kind, Summary: "formal"}))
}
func assertWatch(t *testing.T, sp *Super, n int) {
	t.Helper()
	for _, q := range []string{"SELECT count(*) FROM task_events WHERE kind='attempt_attention'", "SELECT count(*) FROM task_outbox WHERE event_kind='attempt_attention'", "SELECT count(*) FROM entries"} {
		var got int
		if err := sp.db.QueryRow(q).Scan(&got); err != nil || got != n {
			t.Fatalf("%s: %d want %d: %v", q, got, n, err)
		}
	}
}

func TestWatchEmptyAfterFormalResult(t *testing.T) {
	for i := range 6 {
		sp, w, s := watchFixture(t)
		now := time.Now().Add(time.Second)
		if i < 3 {
			reportWatch(t, sp, w, "result")
		}
		watchEvent(t, sp, w, emptyEvent(w, 1))
		checkWatch(t, sp, w, &s, now)
		if i >= 3 {
			reportWatch(t, sp, w, "result")
		}
		checkWatch(t, sp, w, &s, now.Add(time.Second))
		assertWatch(t, sp, 0)
		ledgerAxes(t, sp.ledger, ScheduleTerminal, ReviewSubmitted)
	}
}
func TestWatchEmptyProgressOnly(t *testing.T) {
	sp, w, s := watchFixture(t)
	reportWatch(t, sp, w, "progress")
	watchEvent(t, sp, w, emptyEvent(w, 1))
	now := time.Now().Add(time.Second)
	checkWatch(t, sp, w, &s, now)
	assertWatch(t, sp, 0)
	checkWatch(t, sp, w, &s, now.Add(time.Second))
	assertWatch(t, sp, 1)
	if !strings.Contains(sp.st.Entries[0].Text, "只收到进度") {
		t.Fatal(sp.st.Entries)
	}
}
func TestWatchEmptyNeedsTwoFreshSnapshots(t *testing.T) {
	sp, w, s := watchFixture(t)
	watchEvent(t, sp, w, emptyEvent(w, 1))
	now := time.Now().Add(time.Second)
	stale := s
	stale.Sequence = 0
	checkWatch(t, sp, w, &stale, now)
	checkWatch(t, sp, w, &s, now)
	checkWatch(t, sp, w, &s, now)
	checkWatch(t, sp, w, nil, now)
	assertWatch(t, sp, 0)
	for i := range 4 {
		checkWatch(t, sp, w, &s, now.Add(time.Duration(i+1)*time.Second))
	}
	assertWatch(t, sp, 1)
	if err := sp.projectOutboxLocked(); err != nil || len(sp.st.Triggers) != 1 {
		t.Fatal("missing review wake", err)
	}
	if w.Ended || w.Stopped {
		t.Fatal("terminated worker")
	}
}
func TestWatchEmptyPendingInput(t *testing.T) {
	sp, w, s := watchFixture(t)
	ledgerOK[string](t)(sp.ledger.consumeEnginePage(*w, failurePage(t, *w, 1, "request"), SessionSnapshot{}))
	watchEvent(t, sp, w, emptyEvent(w, 2))
	s.Sequence = 2
	for i := range 4 {
		checkWatch(t, sp, w, &s, time.Now().Add(time.Duration(i+1)*time.Second))
	}
	assertWatch(t, sp, 0)
}
func TestWatchEmptyDuringStop(t *testing.T) {
	sp, w, s := watchFixture(t)
	w.Stopped = true
	watchEvent(t, sp, w, emptyEvent(w, 1))
	for i := range 3 {
		checkWatch(t, sp, w, &s, time.Now().Add(time.Duration(i+1)*time.Second))
	}
	assertWatch(t, sp, 0)
}
func TestWatchEmptyReusedHandle(t *testing.T) {
	sp, w, s := watchFixture(t)
	watchEvent(t, sp, w, emptyEvent(w, 1))
	reportWatch(t, sp, w, "result")
	next := *w
	next.TaskID = "next"
	next.AttemptID = "b"
	contract := ledgerContract()
	contract.TaskID = next.TaskID
	ok := ledgerOK[TaskReceipt](t)
	ok(sp.ledger.Dispatch("next", contract))
	ok(sp.ledger.StartAttempt("next/start", AttemptSpec{TaskID: next.TaskID, AttemptID: next.AttemptID, Machine: w.Machine, WorkerName: w.Name, Driver: w.Driver, HandleID: w.HandleID, Epoch: w.Epoch}))
	watchEvent(t, sp, &next, emptyEvent(&next, 2))
	s.Sequence = 2
	for i := range 3 {
		checkWatch(t, sp, &next, &s, time.Now().Add(time.Duration(i+1)*time.Second))
	}
	assertWatch(t, sp, 0)
}
func TestWatchSilentActiveTurn(t *testing.T) {
	for _, tc := range []string{"工具仍在运行", "任务阻塞", "离线", "活动轮无新事件"} {
		t.Run(tc, func(t *testing.T) {
			sp, w, s := watchFixture(t)
			h := emptyEvent(w, 1).EventHeader
			s.ActiveTurn = &h.TurnRef
			if tc == "工具仍在运行" {
				watchEvent(t, sp, w, ToolActivity{EventHeader: h, Phase: "started", ItemID: "item"})
			}
			if tc == "任务阻塞" {
				s.Pending = []PendingInput{{EventHeader: h}}
			}
			start := time.Now()
			checkWatch(t, sp, w, &s, start)
			checkWatch(t, sp, w, &s, start.Add(2*time.Minute))
			var probe, checked int64
			if err := sp.db.QueryRow("SELECT probe_at,checked_at FROM engine_turn_watch WHERE attempt_id='a' AND turn_id='turn'").Scan(&probe, &checked); err != nil || probe == 0 || checked != probe {
				t.Fatal(probe, checked, err)
			}
			assertWatch(t, sp, 0)
			snap := &s
			if tc == "离线" {
				snap = nil
			}
			for i := range 3 {
				checkWatch(t, sp, w, snap, start.Add(time.Duration(i+10)*time.Minute))
			}
			assertWatch(t, sp, 1)
			if w.Ended || w.Stopped || !strings.Contains(sp.st.Entries[0].Text, tc) {
				t.Fatal(sp.st.Entries[0])
			}
		})
	}
}
func TestWatchStartupMissingBinding(t *testing.T) {
	dir := t.TempDir()
	l := testLedgerAt(t, filepath.Join(dir, "herd.db"))
	ok := ledgerOK[TaskReceipt](t)
	ok(l.Dispatch("dispatch", ledgerContract()))
	ok(l.StartAttempt("start/original", AttemptSpec{TaskID: "t", AttemptID: "a", Machine: "win", WorkerName: "runner", Engine: "codex"}))
	for range 2 {
		sp := ledgerOK[*Super](t)(newSuper(&Server{home: dir}, dir))
		assertWatch(t, sp, 1)
		if len(sp.st.Workers) != 0 || len(sp.st.Entries) != 1 || !strings.Contains(sp.st.Entries[0].Text, "缺少 Worker 绑定") {
			t.Fatal("unexpected relaunch or missing notice")
		}
		sp.db.Close()
	}
}

func TestWatchSilentReadFailureProbe(t *testing.T) {
	f := newRuntimeFixture(t)
	sp, w, s := watchFixture(t)
	sp.s = f.hub
	s.ActiveTurn = &TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}
	// No engine event since launch. The event route fails; only the separate
	// snapshot request can establish that the active turn is still reachable.
	start := time.Now().Add(-3 * time.Minute)
	checkWatch(t, sp, w, &s, start)
	var probes int
	f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case enginePath + "events":
			http.Error(out, "unavailable", 503)
		case enginePath + "snapshot":
			probes++
			writeJSON(out, 200, s)
		default:
			t.Errorf("unexpected control request %s", r.URL.Path)
		}
	})
	sp.pollEngines(t.Context())
	sp.pollEngines(t.Context())
	if probes != 1 {
		t.Fatal("expected one independent probe", probes)
	}
	var probe int64
	if err := sp.db.QueryRow("SELECT probe_at FROM engine_turn_watch WHERE attempt_id='a'").Scan(&probe); err != nil || probe <= start.UnixMilli() {
		t.Fatal(probe, err)
	}
	assertWatch(t, sp, 0)
}

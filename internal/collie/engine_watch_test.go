package collie

import (
	"encoding/json"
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
		sp := openTestSuper(t, &Server{home: dir}, dir)
		assertWatch(t, sp, 1)
		if len(sp.st.Workers) != 0 || len(sp.st.Entries) != 1 || !strings.Contains(sp.st.Entries[0].Text, "缺少 Worker 绑定") {
			t.Fatal("unexpected relaunch or missing notice")
		}
		if err := sp.closeDB(); err != nil {
			t.Fatal(err)
		}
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

func TestWatchSleepJumpResetsSilence(t *testing.T) {
	sp, w, s := watchFixture(t)
	h := emptyEvent(w, 1).EventHeader
	s.ActiveTurn = &h.TurnRef
	start := time.Now().Round(0)
	checkWatch(t, sp, w, &s, start)

	// Normal 1s tick should not trigger sleep reset.
	if sp.checkWatchSleepJump(start) {
		t.Fatal("first tick should not report sleep jump")
	}
	if sp.checkWatchSleepJump(start.Add(5 * time.Second)) {
		t.Fatal("5s tick should not report sleep jump")
	}

	// Simulate host suspend/hibernate for 20 minutes (> 30s jump).
	wake := start.Add(20 * time.Minute)
	if !sp.checkWatchSleepJump(wake) {
		t.Fatal("expected >30s tick jump to trigger sleep reset")
	}

	// Silence timer was reset to wake, so checking 1 minute after wake must not alert or abort.
	attn, err := sp.watchEngineDB(*w, &s, wake.Add(1*time.Minute))
	if err != nil || attn != nil {
		t.Fatalf("expected no alert after sleep reset, got attn=%+v err=%v", attn, err)
	}
	assertWatch(t, sp, 0)
}

func TestWatchStallAutoAbortAfter15Minutes(t *testing.T) {
	f := newRuntimeFixture(t)
	sp, w, s := watchFixture(t)
	sp.s = f.hub
	h := emptyEvent(w, 1).EventHeader
	s.ActiveTurn = &h.TurnRef

	start := time.Now().Add(-16 * time.Minute)
	checkWatch(t, sp, w, &s, start)

	// With active tool or pending approval, 15m silence must NOT auto-abort.
	toolSnap := s
	watchEvent(t, sp, w, ToolActivity{EventHeader: h, Phase: "started", ItemID: "t1"})
	// Reset started_at/event_at back to 16m ago to simulate long-running tool.
	if _, err := sp.db.Exec("UPDATE engine_turn_watch SET started_at=?,event_at=? WHERE attempt_id=?", start.UnixMilli(), start.UnixMilli(), w.AttemptID); err != nil {
		t.Fatal(err)
	}
	attnTool, err := sp.watchEngineDB(*w, &toolSnap, time.Now())
	if err != nil || attnTool == nil || attnTool.abort || attnTool.code != "silent" {
		t.Fatalf("active tool must not auto-abort, got attn=%+v err=%v", attnTool, err)
	}

	// Now clear active tool (tool=0), no pending approval -> 15m silence triggers turn_stalled + abort.
	if _, err := sp.db.Exec("UPDATE engine_turn_watch SET tool=0,started_at=?,event_at=? WHERE attempt_id=?", start.UnixMilli(), start.UnixMilli(), w.AttemptID); err != nil {
		t.Fatal(err)
	}
	var interrupted bool
	f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == enginePath+"interrupt" {
			interrupted = true
			out.WriteHeader(200)
			return
		}
		writeJSON(out, 200, map[string]any{})
	})

	if err := sp.applyEnginePage(t.Context(), *w, EngineEventPage{}, s); err != nil {
		t.Fatalf("applyEnginePage: %v", err)
	}
	if !interrupted {
		t.Fatal("expected 15m stalled turn to issue interrupt RPC")
	}
	assertWatch(t, sp, 1)
	if !strings.Contains(sp.st.Entries[0].Text, "turn_stalled") {
		t.Fatalf("expected turn_stalled notice, got %q", sp.st.Entries[0].Text)
	}
	if err := sp.projectOutboxLocked(); err != nil || len(sp.st.Triggers) != 1 {
		t.Fatalf("expected Router wake trigger from turn_stalled, err=%v triggers=%d", err, len(sp.st.Triggers))
	}
}

func TestToolOutputIndicatesFailure(t *testing.T) {
	pad := strings.Repeat("a", 40*1024) // > 32 KB

	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{
			name: "rawOutput exitCode non-zero",
			raw:  `{"toolCallId":"1","status":"completed","rawOutput":{"exitCode":2,"output":"all good"}}`,
			want: true,
		},
		{
			name: "rawOutput exitCode zero overrides text",
			raw:  `{"toolCallId":"2","status":"completed","rawOutput":{"exitCode":0,"output":"grep matched: exited with code 1 and CommandNotFoundException"}}`,
			want: false,
		},
		{
			name: "missing exitCode exited with code non-zero",
			raw:  `{"toolCallId":"3","status":"completed","rawOutput":"Process exited with code 127"}`,
			want: true,
		},
		{
			name: "missing exitCode exited with code zero",
			raw:  `{"toolCallId":"4","status":"completed","rawOutput":"Process exited with code 0"}`,
			want: false,
		},
		{
			name: "missing exitCode CommandNotFoundException",
			raw:  `{"toolCallId":"5","status":"completed","rawOutput":"foo : The term 'foo' is not recognized (CommandNotFoundException)"}`,
			want: true,
		},
		{
			name: "large output failure in first 32KB",
			raw:  `{"toolCallId":"6","status":"completed","aggregatedOutput":` + mustJSONString("exited with code 1\n"+pad+pad) + `}`,
			want: true,
		},
		{
			name: "large output failure in last 32KB",
			raw:  `{"toolCallId":"7","status":"completed","aggregatedOutput":` + mustJSONString(pad+pad+"\nCommandNotFoundException") + `}`,
			want: true,
		},
		{
			name: "large output failure only in middle outside 32KB head/tail",
			raw:  `{"toolCallId":"8","status":"completed","aggregatedOutput":` + mustJSONString(pad+"\nexited with code 1\n"+pad) + `}`,
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolOutputIndicatesFailure(json.RawMessage(tc.raw))
			if got != tc.want {
				t.Fatalf("toolOutputIndicatesFailure(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestWorkerNonRetryableOverloadErrors(t *testing.T) {
	nonRetryable := []string{
		"API error: 413 Request Entity Too Large",
		"HTTP 413 Payload Too Large",
		"stream error: payload_too_large",
		"worker crashed: oom_killed",
		"context_overflow: input exceeds context window",
	}
	for _, msg := range nonRetryable {
		res := classifyWorkerAPIError(msg)
		if res.Message == "" {
			t.Fatalf("expected non-empty error for %q", msg)
		}
		if res.Retryable {
			t.Fatalf("expected %q to be non-retryable, got Retryable=true", msg)
		}
	}
}

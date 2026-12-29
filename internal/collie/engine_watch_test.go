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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	sp, w, s := watchFixture(t)
	w.Stopped = true
	watchEvent(t, sp, w, emptyEvent(w, 1))
	for i := range 3 {
		checkWatch(t, sp, w, &s, time.Now().Add(time.Duration(i+1)*time.Second))
	}
	assertWatch(t, sp, 0)
}
func TestWatchEmptyReusedHandle(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestWatchConsecutiveToolErrorStreakAndReset(t *testing.T) {
	t.Parallel()
	sp, w, s := watchFixture(t)
	h := emptyEvent(w, 1).EventHeader
	s.ActiveTurn = &h.TurnRef

	seq := uint64(0)
	emitTool := func(kind, phase, item string) {
		seq++
		ev := ToolActivity{
			EventHeader: EventHeader{TurnRef: h.TurnRef, Sequence: seq},
			ItemID:      "it",
			Type:        kind,
			Phase:       phase,
			Item:        json.RawMessage(item),
		}
		watchEvent(t, sp, w, ev)
		s.Sequence = seq
	}

	now := time.Now()
	// 4 consecutive failures (mix of phase=failed and exitCode!=0) must NOT alert yet.
	for i := 0; i < 4; i++ {
		if i%2 == 0 {
			emitTool("commandExecution", "failed", `{"error":"build failed"}`)
		} else {
			emitTool("commandExecution", "completed", `{"rawOutput":{"exitCode":1,"output":"err"}}`)
		}
	}
	checkWatch(t, sp, w, &s, now.Add(2*time.Second))
	assertWatch(t, sp, 0)

	// A single successful tool completion resets the streak to 0.
	emitTool("commandExecution", "completed", `{"rawOutput":{"exitCode":0,"output":"ok"}}`)
	var errType string
	var errStreak int
	if err := sp.db.QueryRow("SELECT tool_err_type, tool_err_streak FROM engine_turn_watch WHERE attempt_id=? AND turn_id=?", w.AttemptID, h.TurnID).Scan(&errType, &errStreak); err != nil {
		t.Fatal(err)
	}
	if errType != "" || errStreak != 0 {
		t.Fatalf("expected streak reset after success, got type=%q streak=%d", errType, errStreak)
	}

	// Switching tool types restarts the streak at 1 instead of mixing unrelated tools.
	for i := 0; i < 3; i++ {
		emitTool("commandExecution", "failed", `{}`)
	}
	for i := 0; i < 2; i++ {
		emitTool("fileChange", "failed", `{}`)
	}
	checkWatch(t, sp, w, &s, now.Add(4*time.Second))
	assertWatch(t, sp, 0)

	// 5 consecutive failures of the same tool type triggers tool_error_loop immediately
	// even while events are fresh (< 120s silence).
	for i := 0; i < 5; i++ {
		emitTool("commandExecution", "failed", `{}`)
	}
	checkWatch(t, sp, w, &s, now.Add(5*time.Second))
	checkWatch(t, sp, w, &s, now.Add(6*time.Second)) // deduped
	assertWatch(t, sp, 1)
	if !strings.Contains(sp.st.Entries[0].Text, "tool_error_loop") || !strings.Contains(sp.st.Entries[0].Text, "commandexecution") {
		t.Fatalf("expected tool_error_loop notice for commandexecution, got %q", sp.st.Entries[0].Text)
	}
}

func TestWatchHardTurnDurationGuard(t *testing.T) {
	t.Parallel()
	sp, w, s := watchFixture(t)
	h := emptyEvent(w, 1).EventHeader
	s.ActiveTurn = &h.TurnRef

	// Active tool with very recent event_at (5s ago) but started 46m ago.
	watchEvent(t, sp, w, ToolActivity{EventHeader: h, Phase: "started", ItemID: "t1", Type: "commandExecution"})
	now := time.Now().Round(0)
	started := now.Add(-46 * time.Minute)
	recent := now.Add(-5 * time.Second)
	if _, err := sp.db.Exec("UPDATE engine_turn_watch SET started_at=?, event_at=? WHERE attempt_id=? AND turn_id=?", started.UnixMilli(), recent.UnixMilli(), w.AttemptID, h.TurnID); err != nil {
		t.Fatal(err)
	}

	// Waiting for approval (blocked) must NOT trigger turn_timeout.
	blockedSnap := s
	blockedSnap.Pending = []PendingInput{{EventHeader: h}}
	attnBlocked, err := sp.watchEngineDB(*w, &blockedSnap, now)
	if err != nil || attnBlocked != nil {
		t.Fatalf("blocked turn at 46m with recent event must not trigger turn_timeout, got attn=%+v err=%v", attnBlocked, err)
	}

	// Non-blocked active turn at 46m triggers turn_timeout even though tool=1 and event was 5s ago.
	checkWatch(t, sp, w, &s, now)
	checkWatch(t, sp, w, &s, now.Add(2*time.Second)) // deduped
	assertWatch(t, sp, 1)
	if !strings.Contains(sp.st.Entries[0].Text, "turn_timeout") {
		t.Fatalf("expected turn_timeout notice, got %q", sp.st.Entries[0].Text)
	}

	// Host sleep jump shifts started_at forward so waking after a 60m sleep does not false-alarm.
	sp2, w2, s2 := watchFixture(t)
	h2 := emptyEvent(w2, 1).EventHeader
	s2.ActiveTurn = &h2.TurnRef
	t0 := time.Now().Round(0)
	checkWatch(t, sp2, w2, &s2, t0)
	sp2.checkWatchSleepJump(t0)
	wake := t0.Add(60 * time.Minute)
	if !sp2.checkWatchSleepJump(wake) {
		t.Fatal("expected 60m jump to trigger sleep reset")
	}
	attnAfterWake, err := sp2.watchEngineDB(*w2, &s2, wake.Add(1*time.Minute))
	if err != nil || attnAfterWake != nil {
		t.Fatalf("expected no turn_timeout right after 60m sleep wake, got attn=%+v err=%v", attnAfterWake, err)
	}
}

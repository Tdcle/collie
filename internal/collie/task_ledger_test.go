package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func ledgerOK[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func testLedgerAt(t *testing.T, path string) *TaskLedger {
	t.Helper()
	db := ledgerOK[*sql.DB](t)(openDB(path))
	t.Cleanup(func() { db.Close() })
	return NewTaskLedger(db)
}

func ledgerContract() DispatchContractV1 {
	return DispatchContractV1{TaskID: "t", ParentTaskID: "parent", ThreadID: "thread", ProjectID: "project", Role: "worker", ContractVersion: 1, Goal: "verify ledger",
		Scope: TaskScope{Allow: []string{"internal"}, Exclude: []string{"web"}}, Acceptance: []AcceptanceCriterion{{ID: "race", Check: "go test -race"}}, PermissionCeiling: []string{"read", "edit"}}
}
func testActiveLedger(t *testing.T) *TaskLedger {
	t.Helper()
	l := testLedgerAt(t, filepath.Join(t.TempDir(), "herd.db"))
	ok := ledgerOK[TaskReceipt](t)
	ok(l.Dispatch("client/d", ledgerContract()))
	ok(l.StartAttempt("client/a", AttemptSpec{TaskID: "t", AttemptID: "a", Machine: "win", Engine: "codex", Effort: "high", WorkerName: "worker", RequestedModel: "requested"}))
	return l
}

func ledgerAxes(t *testing.T, l *TaskLedger, s ScheduleState, r ReviewState) Task {
	t.Helper()
	v := ledgerOK[Task](t)(l.GetTask("t"))
	if v.ScheduleState != s || v.ReviewState != r {
		t.Fatalf("got (%s,%s), want (%s,%s)", v.ScheduleState, v.ReviewState, s, r)
	}
	return v
}

func TestTaskLedgerMigrationAndReplay(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	legacy := ledgerOK[*sql.DB](t)(sql.Open("sqlite", sqliteURI(path, "")))
	ledgerOK[sql.Result](t)(legacy.Exec(schema))
	ledgerOK[sql.Result](t)(legacy.Exec(`INSERT INTO threads(id,last_at,data) VALUES('old',17,'{"id":"old"}')`))
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	l := testLedgerAt(t, path)
	d := ledgerContract()
	first := ledgerOK[TaskReceipt](t)(l.Dispatch("client/1", d))
	if first.Kind != dispatchAccepted || first.TaskID != d.TaskID || first.CreatedAt == 0 || !json.Valid(first.ResponseJSON) || len(first.PayloadHash) != 64 {
		t.Fatalf("bad first receipt: %+v", first)
	}
	ledgerOK[TaskReceipt](t)(l.StartAttempt("client/2", AttemptSpec{TaskID: "t", AttemptID: "a"}))
	if err := l.db.Close(); err != nil {
		t.Fatal(err)
	}
	l = testLedgerAt(t, path)
	l = testLedgerAt(t, path)
	var journal, legacyData string
	if err := l.db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
		t.Fatalf("journal mode %q, %v", journal, err)
	}
	if err := l.db.QueryRow("SELECT data FROM threads WHERE id='old'").Scan(&legacyData); err != nil || legacyData != `{"id":"old"}` {
		t.Fatalf("legacy data %q, %v", legacyData, err)
	}
	for _, table := range []string{"tasks", "task_attempts", "task_events", "task_requests", "task_receipts", "task_outbox"} {
		var n int
		if err := l.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("table %s: count=%d err=%v", table, n, err)
		}
	}
	replay := ledgerOK[TaskReceipt](t)(l.Dispatch("client/1", d))
	if !reflect.DeepEqual(replay, first) {
		t.Fatalf("replay changed: %+v, want %+v", replay, first)
	}
	d.Goal = "different"
	if _, err := l.Dispatch("client/1", d); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("conflict: %v", err)
	}
	task := ledgerAxes(t, l, ScheduleStarting, ReviewPending)
	if task.Revision != 2 || !reflect.DeepEqual(task.DispatchContractV1, ledgerContract()) {
		t.Fatalf("contract/revision changed: %+v", task)
	}
	events := ledgerOK[[]TaskEvent](t)(l.TaskEvents("t"))
	items := ledgerOK[[]TaskOutbox](t)(l.PendingOutbox(10))
	if len(events) != 3 || events[2].Kind != "receipt_conflict" || !events[2].AuditOnly || len(items) != 2 || items[0].ThreadID != d.ThreadID || items[0].Status != "pending" {
		t.Fatalf("events=%v items=%v", events, items)
	}
}

func TestTaskLedgerWorkState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		s    ScheduleState
		r    ReviewState
		deps bool
		want WorkState
	}{
		{ScheduleQueued, ReviewPending, false, WorkWorking}, {ScheduleStarting, ReviewPending, false, WorkWorking},
		{ScheduleRunning, ReviewPending, false, WorkWorking}, {ScheduleRunning, ReviewPending, true, WorkWaitingForChildren},
		{ScheduleBlocked, ReviewPending, true, WorkBlocked}, {ScheduleTerminal, ReviewSubmitted, true, WorkResultAvailable},
		{ScheduleRunning, ReviewSubmitted, false, WorkResultAvailable}, {ScheduleTerminal, ReviewAccepted, true, WorkDone},
		{ScheduleTerminal, ReviewPending, false, WorkDone}, {ScheduleQueued, ReviewRework, false, WorkWorking},
	} {
		if got := DeriveWorkState(tc.s, tc.r, tc.deps); got != tc.want {
			t.Errorf("DeriveWorkState(%s,%s,%t)=%s, want %s", tc.s, tc.r, tc.deps, got, tc.want)
		}
	}
}

func TestTaskLedgerAttemptsReportsAndReview(t *testing.T) {
	t.Parallel()
	l := testActiveLedger(t)
	ok := ledgerOK[TaskReceipt](t)
	attempt := ledgerOK[TaskAttempt](t)
	n := NodeReceipt{TaskID: "t", AttemptID: "a", AckState: "unconfirmed"}
	ok(l.RecordNodeReceipt("node/unconfirmed", n))
	if a := attempt(l.GetAttempt("a")); a.AckState != "unconfirmed" || a.Seq != 1 {
		t.Fatalf("attempt: %+v", a)
	}
	n.AckState, n.ActualModel, n.NativeSessionID, n.PaneID, n.InstanceEpoch = "confirmed", "actual", "session", "pane", "epoch"
	ack := ok(l.RecordNodeReceipt("node/confirmed", n))
	if ack.Kind != nodeReceived {
		t.Fatalf("node receipt: %+v", ack)
	}
	a := attempt(l.GetAttempt("a"))
	if a.AckState != "confirmed" || a.Status != "running" || a.ActualModel != n.ActualModel || a.NativeSessionID != n.NativeSessionID || a.PaneID != n.PaneID || a.InstanceEpoch != n.InstanceEpoch || a.StartedAt == 0 || a.RequestedModel != "requested" {
		t.Fatalf("attempt: %+v", a)
	}
	ledgerAxes(t, l, ScheduleRunning, ReviewPending)
	ok(l.StartAttempt("client/b", AttemptSpec{AttemptID: "b", TaskID: "t"}))
	a = attempt(l.GetAttempt("a"))
	if a.Status != "superseded" || a.EndedAt == 0 || attempt(l.GetAttempt("b")).Seq != 2 {
		t.Fatal("retry did not supersede first attempt")
	}
	p := ReportPayloadV1{TaskID: "t", AttemptID: "b", EventID: "same-id", Seq: 1, Kind: "result", Summary: "new result", Checks: []ReportCheck{{ID: "race", Outcome: "pass"}}, Artifacts: []ReportArtifact{{Name: "log", URI: "file.log"}}, Remaining: []string{"review"}, MemoryProposals: []MemoryProposal{{Text: "keep"}}}
	result := ok(l.Report(p))
	before := ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
	b := attempt(l.GetAttempt("b"))
	accepted := ok(l.Review("review/ok", TaskReview{TaskID: "t", AttemptID: "b", Decision: ReviewAccepted}))
	if accepted.Kind != reviewAccepted || result.Kind != reportAccepted {
		t.Fatal("incorrect receipt kinds")
	}
	after := ledgerAxes(t, l, ScheduleTerminal, ReviewAccepted)
	count := len(ledgerOK[[]TaskOutbox](t)(l.PendingOutbox(100)))
	late := p
	late.AttemptID = "a"
	late.Summary = "obsolete"
	receipt := ok(l.Report(late))
	if !reflect.DeepEqual(receipt, ok(l.Report(late))) || !reflect.DeepEqual(result, ok(l.Report(p))) {
		t.Fatal("report replay changed receipt")
	}
	late.Summary = "edited"
	if _, err := l.Report(late); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("late report conflict: %v", err)
	}
	events := ledgerOK[[]TaskEvent](t)(l.TaskEvents("t"))
	if events[len(events)-1].Kind != "receipt_conflict" {
		t.Fatal("missing conflicting replay diagnostic")
	}
	last := events[len(events)-2]
	if !last.AuditOnly || last.AttemptID != "a" || last.EventID != late.EventID {
		t.Fatalf("late event: %+v", last)
	}
	var got ReportPayloadV1
	for _, e := range events {
		if e.ScopeKey == result.ScopeKey {
			if err := json.Unmarshal(e.PayloadJSON, &got); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !reflect.DeepEqual(got, p) || b.Status != "completed" || b.EndedAt == 0 || before.LatestAttemptID != "b" || !reflect.DeepEqual(after, ledgerAxes(t, l, ScheduleTerminal, ReviewAccepted)) || !reflect.DeepEqual(b, attempt(l.GetAttempt("b"))) || !reflect.DeepEqual(a, attempt(l.GetAttempt("a"))) {
		t.Fatal("late report affected the accepted result or execution state")
	}
	if got := len(ledgerOK[[]TaskOutbox](t)(l.PendingOutbox(100))); got != count {
		t.Fatal("late report enqueued a notification")
	}
	if _, err := l.StartAttempt("client/c", AttemptSpec{TaskID: "t", AttemptID: "c"}); !errors.Is(err, ErrTaskTransition) {
		t.Fatalf("accepted task restarted: %v", err)
	}
}

func TestTaskLedgerExplicitReportsAfterNativeResult(t *testing.T) {
	t.Parallel()
	l := testActiveLedger(t)
	ok := ledgerOK[TaskReceipt](t)
	events := func() []TaskEvent { return ledgerOK[[]TaskEvent](t)(l.TaskEvents("t")) }
	pending := func() []TaskOutbox { return ledgerOK[[]TaskOutbox](t)(l.PendingOutbox(100)) }
	p := ReportPayloadV1{TaskID: "t", AttemptID: "a", EventID: "native-middle", Seq: 1, Kind: "result", Summary: "running checks"}
	ok(l.Report(p))
	before := ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)

	for _, summary := range []string{"checks passed", "commit pushed"} {
		p.Seq++
		p.EventID, p.Summary = summary, summary
		receipt := ok(l.Report(p))
		history := events()
		last := history[len(history)-1]
		if last.EventID != p.EventID || last.AuditOnly {
			t.Fatalf("explicit report missing or audit-only: %+v", last)
		}
		after := ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
		if after.Revision != before.Revision+1 {
			t.Fatalf("revision %d after explicit report, want %d", after.Revision, before.Revision+1)
		}
		before = after
		items := pending()
		wake := items[len(items)-1]
		var payload ReportPayloadV1
		if err := json.Unmarshal(wake.PayloadJSON, &payload); err != nil {
			t.Fatal(err)
		}
		if wake.OutboxID != receipt.ScopeKey || wake.ThreadID != "thread" || wake.EventKind != "report_result" || wake.Status != "pending" || !reflect.DeepEqual(payload, p) {
			t.Fatalf("wrong wake for explicit report: %+v", wake)
		}
		if !reflect.DeepEqual(receipt, ok(l.Report(p))) || len(events()) != len(history) || !reflect.DeepEqual(pending(), items) {
			t.Fatal("replaying an explicit report changed the receipt, history or pending wakes")
		}
	}

	// A later native turn cannot replace the explicit result. Acceptance
	// also closes the latest attempt to further explicit reports.
	p.Seq, p.EventID = 4, "native-late"
	ok(l.Report(p))
	history := events()
	if !history[len(history)-1].AuditOnly {
		t.Fatal("late native report replaced an explicit result")
	}
	ok(l.Review("accept", TaskReview{TaskID: "t", AttemptID: "a", Decision: ReviewAccepted}))
	wakes := pending()
	p.Seq, p.EventID = 5, "after-accept"
	ok(l.Report(p))
	history = events()
	if !history[len(history)-1].AuditOnly || !reflect.DeepEqual(wakes, pending()) {
		t.Fatal("post-accept report affected the accepted task")
	}
	ledgerAxes(t, l, ScheduleTerminal, ReviewAccepted)
}

func TestTaskLedgerExplicitBlockedAfterSubmission(t *testing.T) {
	t.Parallel()
	l := testActiveLedger(t)
	ok := ledgerOK[TaskReceipt](t)
	p := ReportPayloadV1{TaskID: "t", AttemptID: "a", EventID: "native-result", Seq: 1, Kind: "result"}
	ok(l.Report(p))
	p.EventID, p.Seq, p.Kind, p.Summary = "blocked", 2, "progress", "BLOCKED: need input"
	ok(l.Report(p))
	ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	a := ledgerOK[TaskAttempt](t)(l.GetAttempt("a"))
	if a.Status != "running" || a.EndedAt != 0 {
		t.Fatalf("blocked attempt: %+v", a)
	}
	p.EventID, p.Seq, p.Kind, p.Summary = "final", 3, "result", "done"
	ok(l.Report(p))
	ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
}

func TestTaskLedgerReworkAndReportOrder(t *testing.T) {
	t.Parallel()
	l := testActiveLedger(t)
	ok := ledgerOK[TaskReceipt](t)
	p := ReportPayloadV1{TaskID: "t", AttemptID: "a", Kind: "progress", Seq: 2, EventID: "progress"}
	ok(l.Report(p))
	before := ledgerAxes(t, l, ScheduleRunning, ReviewPending)
	p.Seq, p.Kind, p.EventID = 1, "result", "out-of-order"
	ok(l.Report(p))
	if got := ledgerAxes(t, l, ScheduleRunning, ReviewPending); got.Revision != before.Revision {
		t.Fatal("older result changed task revision")
	}
	p.Seq, p.EventID = 3, "result"
	ok(l.Report(p))
	if _, err := l.Review("client/review", TaskReview{TaskID: "t", AttemptID: "other", Decision: ReviewAccepted}); !errors.Is(err, ErrTaskTransition) {
		t.Fatalf("review of wrong attempt: %v", err)
	}
	ok(l.Review("client/review", TaskReview{TaskID: "t", AttemptID: "a", Decision: ReviewRework}))
	ledgerAxes(t, l, ScheduleQueued, ReviewRework)
	p.Seq, p.EventID = 4, "amended-result"
	ok(l.Report(p))
	ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
	ok(l.Review("client/review-amendment", TaskReview{TaskID: "t", AttemptID: "a", Decision: ReviewRework}))
	ok(l.StartAttempt("client/b", AttemptSpec{TaskID: "t", AttemptID: "b"}))
	ledgerAxes(t, l, ScheduleStarting, ReviewPending)
	p.Seq, p.EventID = 5, "superseded-amendment"
	ok(l.Report(p))
	ledgerAxes(t, l, ScheduleStarting, ReviewPending)
}

func ledgerRequest(id, kind string, blocking bool) RequestSpec {
	return RequestSpec{RequestID: id, TaskID: "t", AttemptID: "a", Kind: kind, Prompt: "choose an option", Blocking: blocking, NativeRequestID: "native-" + id, DialogFingerprint: "dialog-" + id}
}

func ledgerDecision(id string) RequestDecision {
	return RequestDecision{TaskID: "t", AttemptID: "a", RequestID: id, Version: 1, ResolvedBy: "owner", Resolution: "yes"}
}

func assertLedgerCard(t *testing.T, l *TaskLedger, key, status string) {
	t.Helper()
	var got string
	if err := l.db.QueryRow("SELECT status FROM task_outbox WHERE outbox_id=?", key).Scan(&got); err != nil || got != status {
		t.Fatalf("outbox %q=%q, want %q, err=%v", key, got, status, err)
	}
}

func TestTaskLedgerRequests(t *testing.T) {
	t.Parallel()
	l := testActiveLedger(t)
	ok := ledgerOK[TaskReceipt](t)
	question := ledgerRequest("q", "question", false)
	ok(l.OpenTaskRequest("card/q", question))
	ledgerAxes(t, l, ScheduleStarting, ReviewPending)
	ok(l.OpenTaskRequest("card/b", ledgerRequest("b", "blocked", true)))
	ok(l.OpenTaskRequest("card/a", ledgerRequest("approval", "approval", true)))
	ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	ok(l.RecordNodeReceipt("node/1", NodeReceipt{TaskID: "t", AttemptID: "a", AckState: "confirmed"}))
	ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	d := ledgerDecision("q")
	bad := d
	bad.Version = 5
	if _, err := l.ResolveTaskRequest("client/q", bad); !errors.Is(err, ErrRequestVersion) {
		t.Fatalf("version check: %v", err)
	}
	assertLedgerCard(t, l, "card/q", "pending")
	receipt := ok(l.ResolveTaskRequest("client/q", d))
	if !reflect.DeepEqual(receipt, ok(l.ResolveTaskRequest("client/q", d))) {
		t.Fatal("answer replay changed receipt")
	}
	if _, err := l.CancelTaskRequest("client/cancel-q", d); !errors.Is(err, ErrRequestVersion) {
		t.Fatalf("closed request: %v", err)
	}
	req := ledgerOK[TaskRequest](t)(l.GetRequest("q"))
	if req.Status != "resolved" || req.ResolvedAt == 0 || req.Version != 2 || req.ResolvedBy != d.ResolvedBy || req.Resolution != d.Resolution || !reflect.DeepEqual(question, req.RequestSpec) {
		t.Fatalf("resolved request: %+v", req)
	}
	assertLedgerCard(t, l, "card/q", "cancelled")
	if ledgerOK[bool](t)(l.MarkOutboxDelivered("card/q")) {
		t.Fatal("cancelled card was delivered")
	}
	if !ledgerOK[bool](t)(l.MarkOutboxDelivered("card/b")) || ledgerOK[bool](t)(l.MarkOutboxDelivered("card/b")) {
		t.Fatal("delivery acknowledgement should win once")
	}
	ok(l.CancelTaskRequest("cancel/b", ledgerDecision("b")))
	assertLedgerCard(t, l, "card/b", "delivered")
	ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	ok(l.ResolveTaskRequest("answer/approval", ledgerDecision("approval")))
	assertLedgerCard(t, l, "card/a", "cancelled")
	ledgerAxes(t, l, ScheduleRunning, ReviewPending)
}

func TestTaskLedgerRetiresRequests(t *testing.T) {
	t.Parallel()
	for _, transition := range []string{"terminate", "result", "supersede"} {
		t.Run(transition, func(t *testing.T) {
			l := testActiveLedger(t)
			ok := ledgerOK[TaskReceipt](t)
			ok(l.OpenTaskRequest("card/q", ledgerRequest("q", "question", false)))
			ok(l.OpenTaskRequest("card/b", ledgerRequest("b", "blocked", true)))
			if !ledgerOK[bool](t)(l.MarkOutboxDelivered("card/q")) {
				t.Fatal("expected pending question")
			}
			switch transition {
			case "terminate":
				ok(l.TerminateTask("stop", "t"))
				ledgerAxes(t, l, ScheduleTerminal, ReviewPending)
			case "result":
				ok(l.Report(ReportPayloadV1{Kind: "result", TaskID: "t", AttemptID: "a", EventID: "result", Seq: 1}))
				ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
			case "supersede":
				ok(l.StartAttempt("retry", AttemptSpec{TaskID: "t", AttemptID: "b"}))
				ledgerAxes(t, l, ScheduleStarting, ReviewPending)
			}
			for _, id := range []string{"q", "b"} {
				r := ledgerOK[TaskRequest](t)(l.GetRequest(id))
				if r.Status != "cancelled" || r.Version != 2 || r.ResolvedAt == 0 {
					t.Fatalf("request still live: %+v", r)
				}
				if _, err := l.ResolveTaskRequest("late/"+id, ledgerDecision(id)); !errors.Is(err, ErrRequestVersion) {
					t.Fatalf("late answer: %v", err)
				}
			}
			assertLedgerCard(t, l, "card/q", "delivered")
			assertLedgerCard(t, l, "card/b", "cancelled")
			assertLedgerCard(t, l, "client/d", "pending")
		})
	}
}

func TestTaskLedgerConcurrentReplayAndAnswers(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	a, b := testLedgerAt(t, path), testLedgerAt(t, path)
	type outcome struct {
		receipt TaskReceipt
		err     error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})
	for _, l := range []*TaskLedger{a, b} {
		go func() { <-start; r, err := l.Dispatch("client/d", ledgerContract()); results <- outcome{r, err} }()
	}
	close(start)
	one, two := <-results, <-results
	if one.err != nil || two.err != nil || !reflect.DeepEqual(one.receipt, two.receipt) {
		t.Fatalf("concurrent replay: %+v %+v", one, two)
	}
	ok := ledgerOK[TaskReceipt](t)
	ok(a.StartAttempt("client/a", AttemptSpec{TaskID: "t", AttemptID: "a"}))
	ok(a.OpenTaskRequest("card/1", ledgerRequest("q", "approval", true)))
	start = make(chan struct{})
	go func() {
		<-start
		r, err := a.ResolveTaskRequest("answer", ledgerDecision("q"))
		results <- outcome{r, err}
	}()
	go func() {
		<-start
		r, err := b.CancelTaskRequest("cancel", ledgerDecision("q"))
		results <- outcome{r, err}
	}()
	close(start)
	one, two = <-results, <-results
	if one.err != nil {
		one, two = two, one
	}
	if one.err != nil || !errors.Is(two.err, ErrRequestVersion) {
		t.Fatalf("expected one successful CAS, got %+v %+v", one, two)
	}
	if r := ledgerOK[TaskRequest](t)(a.GetRequest("q")); r.Version != 2 || r.Status == "open" {
		t.Fatalf("final request: %+v", r)
	}
	if got := ledgerAxes(t, b, ScheduleStarting, ReviewPending); got.Revision != 4 {
		t.Fatalf("revision=%d", got.Revision)
	}
	if got := ledgerOK[[]TaskEvent](t)(a.TaskEvents("t")); len(got) != 4 {
		t.Fatalf("events=%+v", got)
	}
	assertLedgerCard(t, a, "card/1", "cancelled")
}

func TestTaskLedgerRollback(t *testing.T) {
	t.Parallel()
	l := testActiveLedger(t)
	ok := ledgerOK[TaskReceipt](t)
	ok(l.OpenTaskRequest("card/q", ledgerRequest("q", "question", true)))
	before := ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	// Fail the last write, after the reducer has withdrawn the request card,
	// updated both axes and inserted the audit event and terminal outbox row.
	exec := ledgerOK[sql.Result](t)
	exec(l.db.Exec(`CREATE TRIGGER fail_receipt BEFORE UPDATE ON task_receipts BEGIN SELECT RAISE(ABORT,'injected failure'); END`))
	if _, err := l.TerminateTask("client/stop", "t"); err == nil {
		t.Fatal("injected failure was ignored")
	}
	if _, err := l.GetReceipt("client/stop"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("left receipt: %v", err)
	}
	if !reflect.DeepEqual(before, ledgerAxes(t, l, ScheduleBlocked, ReviewPending)) {
		t.Fatal("task changed despite rollback")
	}
	r := ledgerOK[TaskRequest](t)(l.GetRequest("q"))
	a := ledgerOK[TaskAttempt](t)(l.GetAttempt("a"))
	if r.Version != 1 || r.Status != "open" || a.EndedAt != 0 || a.Status != "starting" {
		t.Fatalf("partial state: %+v %+v", r, a)
	}
	assertLedgerCard(t, l, "card/q", "pending")
	if events := ledgerOK[[]TaskEvent](t)(l.TaskEvents("t")); len(events) != 3 {
		t.Fatalf("events=%+v", events)
	}
	if items := ledgerOK[[]TaskOutbox](t)(l.PendingOutbox(100)); len(items) != 3 {
		t.Fatalf("outbox=%+v", items)
	}
	exec(l.db.Exec("DROP TRIGGER fail_receipt"))
	ok(l.TerminateTask("client/stop", "t"))
	ledgerAxes(t, l, ScheduleTerminal, ReviewPending)
}

func TestTaskLedgerTaskAndAttemptIsolation(t *testing.T) {
	t.Parallel()
	l := testActiveLedger(t)
	ok := ledgerOK[TaskReceipt](t)
	other := ledgerContract()
	other.TaskID = "other"
	ok(l.Dispatch("other/dispatch", other))
	ok(l.StartAttempt("other/attempt", AttemptSpec{TaskID: other.TaskID, AttemptID: "other-a"}))
	request := ledgerRequest("q", "approval", true)
	ok(l.OpenTaskRequest("card/q", request))
	d := ledgerDecision("q")
	d.TaskID, d.AttemptID = other.TaskID, "other-a"
	if _, err := l.ResolveTaskRequest("other/answer", d); !errors.Is(err, ErrRequestVersion) {
		t.Fatalf("cross-task answer: %v", err)
	}
	p := ReportPayloadV1{TaskID: other.TaskID, AttemptID: "a", Seq: 1, EventID: "result", Kind: "result"}
	if _, err := l.Report(p); !errors.Is(err, ErrTaskTransition) {
		t.Fatalf("cross-task report: %v", err)
	}
	ok(l.TerminateTask("other/stop", other.TaskID))
	ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	assertLedgerCard(t, l, "card/q", "pending")
	if r := ledgerOK[TaskRequest](t)(l.GetRequest("q")); r.Status != "open" || r.Version != 1 {
		t.Fatalf("unrelated termination closed request: %+v", r)
	}
	// The rejected report never claimed the worker's real event identity.
	p.TaskID = "t"
	ok(l.Report(p))
	ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
}

func TestEngineCompletionRollsBackAndRestoresWorker(t *testing.T) {
	t.Parallel()
	l := testLedgerAt(t, filepath.Join(t.TempDir(), "herd.db"))
	ok := ledgerOK[TaskReceipt](t)
	ok(l.Dispatch("dispatch", ledgerContract()))
	w := Worker{Name: "worker", Machine: "win", TaskID: "t", AttemptID: "a", Driver: "fixture-rpc", Session: "session", HandleID: "handle", Epoch: 1, FirstTurn: "delivered"}
	ok(l.StartAttempt("start", AttemptSpec{TaskID: w.TaskID, AttemptID: w.AttemptID, Machine: w.Machine, Driver: w.Driver, HandleID: w.HandleID, Epoch: w.Epoch, WorkerName: w.Name}))
	event := TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: 1}, Status: "completed", FinalText: `verified
with evidence`}
	raw := ledgerOK[[]byte](t)(MarshalEngineEvent(event))
	page := EngineEventPage{Records: []EngineRecord{{Cursor: 1, Event: raw}}}
	exec := ledgerOK[sql.Result](t)
	exec(l.db.Exec(`CREATE TRIGGER reject_engine_wake BEFORE INSERT ON task_outbox WHEN NEW.event_kind='report_result'
 BEGIN SELECT RAISE(ABORT,'fixture outbox failure'); END`))
	if _, err := l.consumeEnginePage(w, page, SessionSnapshot{}); err == nil || !strings.Contains(err.Error(), "fixture outbox failure") {
		t.Fatalf("expected outbox failure, got %v", err)
	}
	var events int
	if err := l.db.QueryRow("SELECT count(*) FROM engine_events").Scan(&events); err != nil || events != 0 {
		t.Fatal(events, err)
	}
	ledgerAxes(t, l, ScheduleStarting, ReviewPending)
	exec(l.db.Exec("DROP TRIGGER reject_engine_wake"))
	if got := ledgerOK[string](t)(l.consumeEnginePage(w, page, SessionSnapshot{})); got != event.FinalText {
		t.Fatal(got)
	}
	if got := ledgerOK[string](t)(l.consumeEnginePage(w, page, SessionSnapshot{})); got != "" {
		t.Fatal("replayed report", got)
	}
	if err := w.loadReports(l.db); err != nil || w.LastReport != event.FinalText || w.FirstTurn != "reported" || w.ReportAt.IsZero() {
		t.Fatal(w, err)
	}
	ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
}

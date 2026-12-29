package collie

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReviewCriteriaRollbackProgressAndPersistence(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l := testLedgerAt(t, path)
	ok := ledgerOK[TaskReceipt](t)
	d := ledgerContract()
	d.Acceptance = []AcceptanceCriterion{{"A", "alpha"}, {"B", "beta"}, {"C", "gamma"}}
	ok(l.Dispatch("dispatch", d))
	ok(l.StartAttempt("start", AttemptSpec{TaskID: "t", AttemptID: "a"}))
	submit := func(seq int, event string) {
		ok(l.Report(ReportPayloadV1{TaskID: "t", AttemptID: "a", EventID: event, Seq: seq, Kind: "result"}))
	}
	submit(1, "initial")
	failA := ReportCheck{"A", "failed", "exit 1"}
	failB := ReportCheck{"B", "failed", "exit 2"}
	passC := ReportCheck{"C", "passed", "ok"}
	r := TaskReview{TaskID: "t", AttemptID: "a", Decision: ReviewRework}
	before := ledgerOK[Task](t)(l.GetTask("t"))
	for _, invalid := range [][]ReportCheck{
		{failA, passC}, {failA, failA, passC}, {failA, failB, passC, {"D", "failed", "new"}},
		{failA, {"B", "failed", "  "}, passC}, {failA, {"B", "perhaps", ""}, passC},
		{{"A", "passed", ""}, {"B", "passed", ""}, passC},
	} {
		r.Checks = invalid
		if _, err := l.Review("review", r); !errors.Is(err, ErrTaskTransition) {
			t.Fatal(invalid, err)
		}
		if task := ledgerOK[Task](t)(l.GetTask("t")); !reflect.DeepEqual(task, before) {
			t.Fatalf("invalid review mutated task: %+v", task)
		}
	}
	r.Checks = []ReportCheck{failB, passC, failA}
	first := ok(l.Review("review", r))
	if replay := ok(l.Review("review", r)); !reflect.DeepEqual(first, replay) {
		t.Fatal(replay)
	}
	if err := l.db.Close(); err != nil {
		t.Fatal(err)
	}
	l = testLedgerAt(t, path)
	task := ledgerOK[Task](t)(l.GetTask("t"))
	if task.Revision != before.Revision+1 || !reflect.DeepEqual(task.FailedCriteria, []ReportCheck{failA, failB}) {
		t.Fatal(task)
	}
	submit(2, "unchanged")
	r.Checks = []ReportCheck{failA, failB}
	ok(l.Review("review2", r))
	if ledgerOK[Task](t)(l.GetTask("t")).NoProgressReworkCount != 1 {
		t.Fatal("expected one unchanged round")
	}
	submit(3, "improved")
	r.Checks = []ReportCheck{{"A", "passed", "corrected"}, failB}
	ok(l.Review("review3", r))
	task = ledgerOK[Task](t)(l.GetTask("t"))
	if task.NoProgressReworkCount != 0 || len(task.PassedCriteria) != 2 || task.EscalationSuggested {
		t.Fatal(task)
	}
	submit(4, "finished")
	r.Decision = ReviewAccepted
	r.Checks = []ReportCheck{{"B", "passed", "fixed"}}
	ok(l.Review("accept", r))
	task = ledgerAxes(t, l, ScheduleTerminal, ReviewAccepted)
	if len(task.PassedCriteria) != 3 || len(task.FailedCriteria) != 0 || task.NoProgressReworkCount != 0 {
		t.Fatal(task)
	}
}

func TestReviewMigrationPreservesPhase2TaskAndAttempt(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	db := ledgerOK[*sql.DB](t)(sql.Open("sqlite", sqliteURI(path, "")))
	_, err := db.Exec(taskLedgerSchema + `
 INSERT INTO tasks(task_id,parent_task_id,thread_id,project_id,role,contract_version,goal,scope,acceptance,permission_ceiling,schedule_state,review_state,latest_attempt_id,revision,created_at,updated_at)
 VALUES('t','','main','','worker',1,'original','{}','[]','[]','terminal','submitted','a',11,1,2);
 INSERT INTO task_attempts(attempt_id,task_id,seq,machine,engine,requested_model,effort,worker_name,status,started_at)
 VALUES('a','t',1,'win','codex','','','original','completed',1);`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	l := testLedgerAt(t, path)
	task := ledgerOK[Task](t)(l.GetTask("t"))
	a := ledgerOK[TaskAttempt](t)(l.GetAttempt("a"))
	if task.Revision != 11 || task.LatestAttemptID != a.AttemptID || task.ReviewOfTaskID != "" || len(task.FailedCriteria) != 0 || a.PreviousAttemptID != "" || a.Machine != "win" {
		t.Fatal(task, a)
	}
}

func TestAutoAcceptOnStopAndStaleBatchAccept(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.machine.EngineCaps = []string{identityCap, engineCapability}

	// 1. Routine task without --criterion -> stop auto-accepts with review_mode="implicit"
	resRoutine := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "routine-w", "task": "check status",
	}, 202)
	routineTaskID := resRoutine["task_id"].(string)
	routineAttemptID := resRoutine["attempt_id"].(string)
	if _, err := f.sp.ledger.Report(ReportPayloadV1{EventID: "r1", TaskID: routineTaskID, AttemptID: routineAttemptID, Seq: 1, Kind: "result", Summary: "all good"}); err != nil {
		t.Fatal(err)
	}
	f.post(t, "stop", map[string]any{"worker": "routine-w"}, 200)
	routineTask := ledgerOK[Task](t)(f.sp.ledger.GetTask(routineTaskID))
	if routineTask.ReviewState != ReviewAccepted {
		t.Fatalf("expected routine task auto-accepted on stop, got %s", routineTask.ReviewState)
	}
	var reviewMode, reviewNote string
	if err := f.sp.db.QueryRow("SELECT json_extract(payload_json,'$.review_mode'),json_extract(payload_json,'$.note') FROM task_events WHERE kind='reviewed' AND task_id=?", routineTaskID).Scan(&reviewMode, &reviewNote); err != nil {
		t.Fatal(err)
	}
	if reviewMode != "implicit" || reviewNote != "无结构化标准自动结单" {
		t.Fatalf("unexpected implicit review audit: mode=%q note=%q", reviewMode, reviewNote)
	}

	// 2. Task WITH --criterion -> stop keeps review_state="submitted"
	resCrit := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "crit-w", "task": "implement feature",
		"acceptance": []AcceptanceCriterion{{ID: "unit", Check: "go test"}},
	}, 202)
	critTaskID := resCrit["task_id"].(string)
	critAttemptID := resCrit["attempt_id"].(string)
	if _, err := f.sp.ledger.Report(ReportPayloadV1{EventID: "r2", TaskID: critTaskID, AttemptID: critAttemptID, Seq: 1, Kind: "result", Summary: "done"}); err != nil {
		t.Fatal(err)
	}
	f.post(t, "stop", map[string]any{"worker": "crit-w"}, 200)
	critTask := ledgerOK[Task](t)(f.sp.ledger.GetTask(critTaskID))
	if critTask.ReviewState != ReviewSubmitted {
		t.Fatalf("expected criterion task to stay submitted on stop, got %s", critTask.ReviewState)
	}

	// 3. High-impact task -> stop keeps review_state="submitted"
	resHigh := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "high-w", "task": "deploy prod", "high_impact": true,
	}, 202)
	highTaskID := resHigh["task_id"].(string)
	highAttemptID := resHigh["attempt_id"].(string)
	if _, err := f.sp.ledger.Report(ReportPayloadV1{EventID: "r3", TaskID: highTaskID, AttemptID: highAttemptID, Seq: 1, Kind: "result", Summary: "deployed"}); err != nil {
		t.Fatal(err)
	}
	f.post(t, "stop", map[string]any{"worker": "high-w"}, 200)
	highTask := ledgerOK[Task](t)(f.sp.ledger.GetTask(highTaskID))
	if highTask.ReviewState != ReviewSubmitted {
		t.Fatalf("expected high-impact task to stay submitted on stop, got %s", highTask.ReviewState)
	}

	// 4. Live worker with submitted task should NOT be accepted by --stale
	resLive := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "live-w", "task": "keep running",
		"acceptance": []AcceptanceCriterion{{ID: "c1", Check: "ok"}},
	}, 202)
	liveTaskID := resLive["task_id"].(string)
	liveAttemptID := resLive["attempt_id"].(string)
	if _, err := f.sp.ledger.Report(ReportPayloadV1{EventID: "r4", TaskID: liveTaskID, AttemptID: liveAttemptID, Seq: 1, Kind: "result", Summary: "reported"}); err != nil {
		t.Fatal(err)
	}

	// 5. Batch accept stale tasks: settles crit-w (stopped), skips high-w (high-impact), ignores live-w (still live)
	staleRes := f.post(t, "ledger/accept-stale", map[string]any{"note": "cleanup old"}, 200)
	if int(staleRes["accepted"].(float64)) != 1 || int(staleRes["skipped"].(float64)) != 1 {
		t.Fatalf("unexpected stale accept result: %#v", staleRes)
	}
	if ledgerOK[Task](t)(f.sp.ledger.GetTask(critTaskID)).ReviewState != ReviewAccepted {
		t.Fatal("expected stopped crit task accepted by --stale")
	}
	if ledgerOK[Task](t)(f.sp.ledger.GetTask(highTaskID)).ReviewState != ReviewSubmitted {
		t.Fatal("expected high-impact task skipped by --stale")
	}
	if ledgerOK[Task](t)(f.sp.ledger.GetTask(liveTaskID)).ReviewState != ReviewSubmitted {
		t.Fatal("expected live worker task untouched by --stale")
	}
}

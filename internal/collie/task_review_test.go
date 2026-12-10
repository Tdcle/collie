package collie

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReviewCriteriaRollbackProgressAndPersistence(t *testing.T) {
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

package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"
)

func readReviewJSON(t *testing.T, f *runtimeFixture, path string, target any) {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/super/"+path, nil)
	req.Header.Set("Authorization", "Bearer fixture")
	rec := httptest.NewRecorder()
	f.api.ServeHTTP(rec, req)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), target) != nil {
		t.Fatal(rec.Code, rec.Body.String())
	}
}
func TestPendingAndManualReview(t *testing.T) {
	f := newRuntimeFixture(t)
	id := submitForReview(t, f)
	var got struct{ Pending []pendingReview }
	readReviewJSON(t, f, "ledger/pending", &got)
	if len(got.Pending) != 1 {
		t.Fatal(got)
	}
	p := got.Pending[0]
	if p.Task != "task" || p.Attempt != id || p.Age < 0 || len(p.Criteria) != 2 || len(p.Artifacts) != 2 || p.Next == "" || p.Reviewer == "" {
		t.Fatal(p)
	}
	f.report(t, id, "late", "BLOCKED: delayed progress")
	readReviewJSON(t, f, "ledger/pending", &got)
	if len(got.Pending) != 1 || got.Pending[0].Revision != p.Revision {
		t.Fatal(got)
	}
	body := map[string]any{"attempt_id": id, "expected_revision": p.Revision - 1}
	f.post(t, "tasks/task/accept", body, 409)
	body["expected_revision"] = p.Revision
	a := f.post(t, "tasks/task/accept", body, 200)
	if !reflect.DeepEqual(a, f.post(t, "tasks/task/accept", body, 200)) {
		t.Fatal("changed replay")
	}
	var mode string
	var checks int
	if err := f.sp.db.QueryRow("SELECT payload_json->>'review_mode',coalesce(json_array_length(payload_json,'$.checks'),0) FROM task_events WHERE kind='reviewed'").Scan(&mode, &checks); err != nil || mode != "manual" || checks != 0 {
		t.Fatal(mode, checks, err)
	}
	readReviewJSON(t, f, "ledger/pending", &got)
	if len(got.Pending) != 0 {
		t.Fatal(got)
	}
}

func TestAuthorizedReview(t *testing.T) {
	f := newRuntimeFixture(t)
	id := f.post(t, "spawn", map[string]any{"task_id": "task", "machine": "win", "kind": "claude", "task": "release", "name": "worker", "high_impact": true, "acceptance": []AcceptanceCriterion{{"test", "check"}}}, 202)["attempt_id"].(string)
	f.report(t, id, "result", "ready")
	task := ledgerOK[Task](t)(f.sp.ledger.GetTask("task"))
	if !task.HighImpact {
		t.Fatal(task)
	}
	body := map[string]any{"attempt_id": id, "expected_revision": task.Revision, "note": "tested", "checks": []ReportCheck{{"test", "passed", "run 42"}}}
	f.post(t, "tasks/task/accept", body, 403)
	body["authorized"] = true
	f.postAs(t, "win-fixture", "tasks/task/accept", body, 403)
	for range 2 {
		f.post(t, "tasks/task/accept", body, 200)
	}
	var count int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_events WHERE kind='reviewed' AND payload_json->>'review_mode'='evidence' AND payload_json->>'reviewer'='hub' AND payload_json->>'base_revision'=?", task.Revision).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
func TestProposalQueueAndDreamRecovery(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	sp := f.sp
	edit := memoryEdit("current", "[stale] old\n\nactive")
	id := ledgerOK[string](t)(sp.SubmitProposal(testWorker, edit, []string{"test"}))
	ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE proposal_clock SET observed_at=1 WHERE proposal_id=?", id))
	f.post(t, "project-memory/approve", memoryCommand{Project: "other", Proposal: id, Reason: "wrong"}, 409)
	f.post(t, "project-memory/reject", memoryCommand{Project: "project", Proposal: id, Reason: " "}, 400)
	base := ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, edit, ProjectMemoryReview{Reason: "checked"}))
	var list struct{ Proposals []memoryProposal }
	readReviewJSON(t, f, "project-memory/proposals?project_id=project&status=pending", &list)
	if len(list.Proposals) != 1 || !list.Proposals[0].Conflict || !list.Proposals[0].Overdue || list.Proposals[0].Head != 1 {
		t.Fatal(list)
	}
	f.post(t, "project-memory/approve", memoryCommand{Project: "project", Proposal: id, Reason: "stale"}, 409)
	f.post(t, "project-memory/reject", memoryCommand{Project: "project", Proposal: id, Reason: "superseded"}, 200)
	if err := sp.archiveDreamChanges(); err != nil {
		t.Fatal(err)
	}
	docs := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("project", true))
	var archive string
	for _, d := range docs {
		if d.Layer == "archive" && d.SourceRevision == base && d.RestoreRevision != "" {
			archive = d.RevisionID
		}
	}
	if archive == "" {
		t.Fatal(docs)
	}
	if _, err := sp.restoreDream(testReviewer, "other", archive, "cross-project"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	f.post(t, "project-memory/restore", memoryCommand{Project: "project", Revision: archive, Reason: "still relevant"}, 200)
	if err := sp.archiveDreamChanges(); err != nil {
		t.Fatal(err)
	}
	current := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("project", false))
	if len(current) != 1 || current[0].Content != edit.Content || current[0].Rev != 3 {
		t.Fatal(current)
	}
	if _, err := sp.restoreDream(testReviewer, "project", archive, "retry"); !errors.Is(err, ErrProjectMemoryRevertConflict) {
		t.Fatal(err)
	}
}

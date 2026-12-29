package collie

import (
	"encoding/json"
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
	t.Parallel()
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
	t.Parallel()
	f := newRuntimeFixture(t)
	id := f.post(t, "spawn", map[string]any{"task_id": "task", "machine": "win", "kind": "codex", "task": "release", "name": "worker", "high_impact": true, "acceptance": []AcceptanceCriterion{{"test", "check"}}}, 202)["attempt_id"].(string)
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

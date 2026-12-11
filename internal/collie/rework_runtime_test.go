package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func submitForReview(t *testing.T, f *runtimeFixture) string {
	t.Helper()
	res := f.post(t, "spawn", map[string]any{"machine": "win", "task": "original goal\nDeploy the release.", "kind": "claude", "model": "test-model", "cwd": "C:/repo", "name": "implementer", "task_id": "task", "acceptance": []AcceptanceCriterion{{"A", "already verified behavior"}, {"B", "missing behavior"}}}, 202)
	f.sp.tick(context.Background())
	id := res["attempt_id"].(string)
	f.post(t, "report", map[string]any{"attempt_id": id, "text": "IMPLEMENTER_SELF_ASSESSMENT", "artifacts": []ReportArtifact{{"BIASED_LABEL", "git:abc123"}, {"log", "output/test.log"}}}, 200)
	return id
}

func targetedBody(id string) map[string]any {
	return map[string]any{"task_id": "task", "attempt_id": id, "request_id": "round-1", "checks": []ReportCheck{{"B", "failed", "exit code 17"}, {"A", "passed", "private passing evidence"}}}
}

func requireContent(t *testing.T, text string, want, exclude []string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Errorf("missing %q in %q", s, text)
		}
	}
	for _, s := range exclude {
		if strings.Contains(text, s) {
			t.Errorf("unexpected %q in %q", s, text)
		}
	}
}

func TestTargetedReworkActiveSendEscalation(t *testing.T) {
	f := newRuntimeFixture(t)
	id := submitForReview(t, f)
	body := targetedBody(id)
	for round := 1; round <= 3; round++ {
		if round > 1 {
			f.report(t, id, fmt.Sprintf("result-%d", round), "still failing")
			body["request_id"] = fmt.Sprintf("round-%d", round)
			body["checks"] = []ReportCheck{{"B", "failed", "same failure"}}
		}
		before := len(f.worker.prompts)
		res := f.post(t, "ledger/rework", body, 200)
		replay := f.post(t, "ledger/rework", body, 200)
		if !reflect.DeepEqual(res, replay) {
			t.Fatal("changed replay", res, replay)
		}
		task := ledgerOK[Task](t)(f.sp.ledger.GetTask("task"))
		if task.NoProgressReworkCount != round-1 || len(task.PassedCriteria) != 1 || task.PassedCriteria[0].ID != "A" || len(task.FailedCriteria) != 1 || task.FailedCriteria[0].ID != "B" {
			t.Fatal(task)
		}
		f.sp.tick(context.Background())
		if f.worker.starts != 1 || task.LatestAttemptID != id {
			t.Fatal("replaced active session", task)
		}
		response := res["response_json"].(map[string]any)
		if round < 3 {
			if res["delivery"].(map[string]any)["mode"] != "send" || len(f.worker.prompts) != before+1 {
				t.Fatal(res, f.worker.prompts)
			}
			requireContent(t, f.worker.prompts[before].text, []string{"missing behavior", task.FailedCriteria[0].Evidence, "Preserve already passed criteria: A", fmt.Sprintf("revision %.0f", response["revision"])}, []string{"already verified behavior", "private passing evidence", "original goal", "IMPLEMENTER_SELF_ASSESSMENT"})
		} else {
			if !task.EscalationSuggested || response["escalation_suggested"] != true || len(task.SuggestedActions) != 3 || len(f.worker.prompts) != before {
				t.Fatal(task, res)
			}
			events := ledgerOK[[]TaskEvent](t)(f.sp.ledger.TaskEvents("task"))
			var event ReviewProgress
			if err := json.Unmarshal(events[len(events)-1].PayloadJSON, &event); err != nil || !reflect.DeepEqual(event, task.ReviewProgress) {
				t.Fatal(event, err)
			}
		}
	}
}

func TestTargetedReworkEndedSession(t *testing.T) {
	for _, mode := range []string{"resume", "handoff", "lost-on-resume"} {
		t.Run(mode, func(t *testing.T) {
			f := newRuntimeFixture(t)
			id := submitForReview(t, f)
			old := f.sp.st.Workers["implementer"]
			old.Ended = true
			f.worker.panes = nil
			if mode == "handoff" {
				old.Session = ""
				ledgerOK[sql.Result](t)(f.sp.db.Exec("UPDATE task_attempts SET native_session_id='' WHERE attempt_id=?", id))
			}
			expectedMode := mode
			originalSession := f.worker.startSession
			if mode == "lost-on-resume" {
				f.worker.startSession = "new-empty-session"
				expectedMode = "handoff"
			}
			res := f.post(t, "ledger/rework", targetedBody(id), 200)
			delivery := res["delivery"].(map[string]any)
			next := ledgerOK[TaskAttempt](t)(f.sp.ledger.GetAttempt(delivery["attempt_id"].(string)))
			if delivery["mode"] != expectedMode || next.ReworkMode != expectedMode || next.PreviousAttemptID != id || next.TaskID != "task" || next.AttemptID == id || next.Machine != "win" || next.Engine != "claude" || next.RequestedModel != "test-model" || next.Seq != 2 {
				t.Fatal(res, next)
			}
			var raw string
			if err := f.node.receipts.QueryRow("SELECT command FROM node_attempt_ops WHERE attempt_id=? AND op='start'", next.AttemptID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var cmd attemptCommand
			if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
				t.Fatal(err)
			}
			if mode != "handoff" && (cmd.Resume != originalSession || !slices.Contains(cmd.Args, cmd.Resume)) || mode == "handoff" && (cmd.Resume != "" || cmd.Session != "" || cmd.Pane != "") {
				t.Fatal(cmd)
			}
			f.sp.tick(context.Background())
			prompt := f.worker.prompts[len(f.worker.prompts)-1].text
			want := []string{"missing behavior", "exit code 17", "Preserve already passed criteria: A"}
			if expectedMode == "handoff" {
				want = append(want, "original goal", "Structured handoff", "git:abc123", "output/test.log")
			}
			requireContent(t, prompt, want, []string{"already verified behavior", "IMPLEMENTER_SELF_ASSESSMENT", "BIASED_LABEL"})
			replay := f.post(t, "ledger/rework", targetedBody(id), 200)
			if !reflect.DeepEqual(res, replay) {
				t.Fatal("changed replay", res, replay)
			}
			if f.worker.starts != 2 {
				t.Fatal(f.worker.starts)
			}
		})
	}
}

func TestIndependentReviewCLIAndFirstPacket(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	for _, doc := range []memoryCommand{{Project: "project", Layer: "current", Slug: "state", Content: "CURRENT_SELF_ASSESSMENT", Reason: "test"}, {Project: "project", Layer: "conventions", Slug: "style", Content: "PROJECT_STANDARD", Reason: "test"}} {
		f.post(t, "project-memory/commit", doc, 200)
	}
	id := submitForReview(t, f)
	home := t.TempDir()
	t.Setenv("COLLIE_HOME", home)
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	cfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "fixture"})
	if err := os.WriteFile(filepath.Join(home, "node.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cliLedger([]string{"rework", "--attempt-id", id, "--passed", "A", "--failed", "B=exit 17", "task"}); err != nil {
		t.Fatal(err)
	}
	f.report(t, id, "amended", "IMPLEMENTER_SELF_ASSESSMENT")
	f.post(t, "report", map[string]any{"attempt_id": id, "text": "FINAL_SELF_ASSESSMENT", "artifacts": []ReportArtifact{{"BIASED_LABEL", "git:reviewed"}}}, 200)
	f.sp.st.Workers["implementer"].Ended = true
	f.worker.panes = nil
	f.worker.startSession = "separate-review-session"
	f.post(t, "spawn", map[string]any{"review_of_task_id": "task", "resume": "implementer", "machine": "win"}, 400)
	err := cliSpawn([]string{"--review-of", "task", "--task-id", "review", "--machine", "win", "--kind", "claude", "--cwd", "C:/repo", "--name", "implementer", "DO_NOT_COPY_CALLER_BRIEF"})
	if err != nil {
		t.Fatal(err)
	}
	f.sp.tick(context.Background())
	task := ledgerOK[Task](t)(f.sp.ledger.GetTask("review"))
	if task.ReviewOfTaskID != "task" || task.ProjectID != "project" {
		t.Fatal(task)
	}
	var launch string
	if err := f.node.receipts.QueryRow("SELECT command FROM node_attempt_ops WHERE attempt_id=? AND op='start'", task.LatestAttemptID).Scan(&launch); err != nil {
		t.Fatal(err)
	}
	var cmd attemptCommand
	if err := json.Unmarshal([]byte(launch), &cmd); err != nil || cmd.Resume != "" || cmd.Session != "" || cmd.Pane != "" {
		t.Fatal(cmd, err)
	}
	prompt := f.worker.prompts[len(f.worker.prompts)-1].text
	requireContent(t, prompt, []string{"read-only reference", "Do not execute or repeat", "\n> original goal\n> Deploy the release.\n\nAcceptance criteria:", "already verified behavior", "missing behavior", "git:reviewed", "PROJECT_STANDARD"}, []string{"\nDeploy the release.", "SELF_ASSESSMENT", "BIASED_LABEL", "git:abc123", "exit 17", "DO_NOT_COPY_CALLER_BRIEF"})
}

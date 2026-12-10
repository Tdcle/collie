package collie

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestDreamArchivedChangesAndLateAcceptance(t *testing.T) {
	sp := testProjectMemory(t)
	commit := func(e ProjectMemoryEdit) {
		t.Helper()
		ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, e, ProjectMemoryReview{}))
	}
	ok := ledgerOK[TaskReceipt](t)
	ok(sp.ledger.Dispatch("dispatch", ledgerContract()))
	ok(sp.ledger.StartAttempt("start", AttemptSpec{TaskID: "t", AttemptID: "a", WorkerName: "w"}))
	task := memoryEdit("tasks", "verified rollout")
	task.SourceTaskID, task.SourceAttemptID = "t", "a"
	commit(task)
	foreign := task
	foreign.ProjectID = "other"
	foreign.Slug = "t"
	foreign.SourceTaskID, foreign.SourceAttemptID = "", ""
	commit(foreign)
	const stale = "过时：灰度入口\r\n\r\n"
	const live = "保留这一段\r\n\r\n```text\n\n[stale] literal\n\n```\n"
	current := memoryEdit("current", stale+live)
	commit(current)
	for _, layer := range []string{"decisions", "conventions"} {
		commit(memoryEdit(layer, stale))
	}
	run := func() {
		t.Helper()
		if err := sp.archiveDreamChanges(); err != nil {
			t.Fatal(err)
		}
	}
	run()
	// A submitted task still needs explicit acceptance.
	ok(sp.ledger.Report(ReportPayloadV1{TaskID: "t", AttemptID: "a", EventID: "report", Seq: 1, Kind: "result"}))
	run()
	count := func(q string) int {
		var n int
		if err := sp.db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count("SELECT count(*) FROM memory_review_events WHERE kind='dream_archive'"); n != 1 {
		t.Fatal(n)
	}
	ok(sp.ledger.Review("approve", TaskReview{TaskID: "t", AttemptID: "a", Decision: ReviewAccepted}))
	run()
	run()
	if n := count("SELECT count(*) FROM memory_review_events WHERE kind='dream_archive'"); n != 2 {
		t.Fatal(n)
	}
	if n := count("SELECT count(*) FROM project_memory_proposals WHERE author='collie-dream' AND status='approved'"); n != 4 {
		t.Fatal(n)
	}
	docs := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("project", true))
	archived := map[string]bool{}
	for _, d := range docs {
		switch d.Layer {
		case "archive":
			archived[d.Content] = true
			if len(d.Evidence) < 2 || !strings.Contains(d.Evidence[0], "@1") {
				t.Fatal(d)
			}
		case "current":
			if d.Content != live || d.Rev != 2 {
				t.Fatal(d)
			}
		case "tasks":
			if d.Content != "" || d.Rev != 2 {
				t.Fatal(d)
			}
		default:
			if d.Rev != 1 || d.Content != stale {
				t.Fatal(d)
			}
		}
		raw := ledgerOK[[]byte](t)(os.ReadFile(projectedFile(sp, ProjectMemoryEdit{ProjectMemoryKey: d.ProjectMemoryKey})))
		if string(raw) != d.Content {
			t.Fatal(d)
		}
	}
	if !archived[stale] || !archived[task.Content] || len(archived) != 2 {
		t.Fatal(archived)
	}
	packet := BuildContext(ContextRequest{Binding: ProjectBinding{ProjectID: "project"}, Documents: docs})
	if strings.Contains(packet.Text, "/tasks/status.md") {
		t.Fatal("archived task still injected", packet)
	}
	other := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("other", true))
	if len(other) != 1 || other[0].Rev != 1 {
		t.Fatal(other)
	}
}

func TestDreamArchiveRevisionConflictIsAtomic(t *testing.T) {
	for _, drift := range []string{"source", "destination"} {
		t.Run(drift, func(t *testing.T) {
			sp := testProjectMemory(t)
			edit := memoryEdit("current", "[stale] old")
			commit := func(e ProjectMemoryEdit) string {
				return ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, e, ProjectMemoryReview{}))
			}
			rev := commit(edit)
			plans, _, err := sp.dreamArchivePlans()
			if err != nil || len(plans) != 1 {
				t.Fatal(plans, err)
			}
			updated := edit
			updated.BaseRev = 1
			if drift == "destination" {
				updated.Layer, updated.Slug, updated.BaseRev = "archive", "dream-"+rev, 0
			}
			updated.Content = "later human edit"
			commit(updated)
			if err := sp.applyDreamArchive(plans[0]); !errors.Is(err, ErrProjectMemoryConflict) {
				t.Fatal(err)
			}
			var n int
			err = sp.db.QueryRow(`SELECT (SELECT count(*) FROM project_memory_proposals)+(SELECT count(*) FROM memory_review_events)`).Scan(&n)
			if err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if raw := ledgerOK[[]byte](t)(os.ReadFile(projectedFile(sp, updated))); string(raw) != updated.Content {
				t.Fatal(string(raw))
			}
			if drift == "destination" {
				var content string
				if err := sp.db.QueryRow("SELECT content FROM project_memory_docs WHERE layer='current'").Scan(&content); err != nil || content != edit.Content {
					t.Fatal(content, err)
				}
			}
		})
	}
}

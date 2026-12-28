package collie

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyMarkdownSectionEditFencesAndDedup(t *testing.T) {
	initial := strings.Join([]string{
		"# Project",
		"",
		"## Architecture",
		"- SQLite WAL",
		"```markdown",
		"## Architecture",
		"## FakeSection",
		"```",
		"~~~md",
		"## AnotherFake",
		"~~~",
		"",
		"## Deployment",
		"- Single binary",
		"",
	}, "\n")

	// Append into existing Architecture section: must not split on fenced ## headings,
	// and must deduplicate whitespace-normalized lines.
	got, err := applyMarkdownSectionEdit(initial, "Architecture", "-  SQLite   WAL\n- Atomic replace", "")
	if err != nil {
		t.Fatalf("append existing: %v", err)
	}
	if strings.Count(got, "SQLite") != 1 {
		t.Fatalf("expected normalized dedup for SQLite WAL, got:\n%s", got)
	}
	if !strings.Contains(got, "~~~\n- Atomic replace\n\n## Deployment") {
		t.Fatalf("expected append at end of Architecture after fences, got:\n%s", got)
	}

	// Appending to a heading that only appeared inside a code fence creates a real H2 at EOF.
	got2, err := applyMarkdownSectionEdit(got, "FakeSection", "- Real entry", "")
	if err != nil {
		t.Fatalf("append new section: %v", err)
	}
	if !strings.HasSuffix(got2, "## FakeSection\n- Real entry\n") {
		t.Fatalf("expected new FakeSection at EOF, got:\n%s", got2)
	}

	// Remove matching line from Deployment without touching Architecture.
	got3, err := applyMarkdownSectionEdit(got2, "Deployment", "", "-  Single   binary")
	if err != nil {
		t.Fatalf("remove line: %v", err)
	}
	if strings.Contains(got3, "Single binary") {
		t.Fatalf("expected Single binary removed, got:\n%s", got3)
	}
	if !strings.Contains(got3, "- Atomic replace") {
		t.Fatalf("expected Architecture untouched, got:\n%s", got3)
	}

	// Removing from missing section returns error.
	if _, err := applyMarkdownSectionEdit(got3, "Missing", "", "- x"); err == nil {
		t.Fatal("expected error when removing from missing section")
	}
}

func TestProjectMemorySectionWriteProposeRevertAndCLI(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)

	// 1. Direct write creating a new section on an empty doc (autoBase).
	rev1, err := f.sp.WriteProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Section:          "Status",
		Append:           "- Phase 1 done",
	}, ProjectMemoryReview{Reason: "seed"}, true)
	if err != nil {
		t.Fatalf("write create section: %v", err)
	}
	docs := ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if len(docs) != 1 || docs[0].Rev != 1 || docs[0].Content != "## Status\n- Phase 1 done\n" {
		t.Fatalf("unexpected doc after rev1: %+v", docs)
	}

	// 2. CAS conflict when explicit base_rev is stale.
	if _, err := f.sp.WriteProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		BaseRev:          0,
		Section:          "Status",
		Append:           "- Stale",
	}, ProjectMemoryReview{Reason: "stale"}, false); !errors.Is(err, ErrProjectMemoryConflict) {
		t.Fatalf("expected conflict for stale base_rev, got %v", err)
	}

	// 3. Mutual exclusion between --section and full content.
	if _, err := f.sp.WriteProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Content:          "full",
		Section:          "Status",
		Append:           "- line",
	}, ProjectMemoryReview{}, true); err == nil {
		t.Fatal("expected error combining section and content")
	}

	// 4. Append + dedup + new section, then remove, then revert.
	rev2, err := f.sp.WriteProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		BaseRev:          1,
		Section:          "Status",
		Append:           "- Phase 1   done\n- Phase 2 started",
	}, ProjectMemoryReview{Reason: "append"}, false)
	if err != nil {
		t.Fatalf("write append: %v", err)
	}
	docs = ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if docs[0].Rev != 2 || docs[0].Content != "## Status\n- Phase 1 done\n- Phase 2 started\n" {
		t.Fatalf("unexpected doc after rev2: %q", docs[0].Content)
	}

	// Revert rev2 restores exact rev1 snapshot.
	if _, err := f.sp.RevertProjectMemory(testReviewer, rev2, ProjectMemoryReview{Reason: "undo"}); err != nil {
		t.Fatalf("revert rev2: %v", err)
	}
	docs = ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if docs[0].Rev != 3 || docs[0].Content != "## Status\n- Phase 1 done\n" {
		t.Fatalf("unexpected doc after revert: rev=%d content=%q (rev1=%s)", docs[0].Rev, docs[0].Content, rev1)
	}

	// 5. Worker section propose + approve.
	attID := f.spawn(t, "worker", "original")["attempt_id"].(string)
	propID, err := f.sp.SubmitProposal(ProjectMemoryActor{"worker", "worker"}, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		BaseRev:          3,
		Section:          "Notes",
		Append:           "- Worker note",
		SourceTaskID:     "task",
		SourceAttemptID:  attID,
	}, []string{"audit/sec"})
	if err != nil {
		t.Fatalf("submit section proposal: %v", err)
	}
	if _, err := f.sp.ApproveProposal(testReviewer, propID, ProjectMemoryReview{Reason: "ok", Project: "project"}); err != nil {
		t.Fatalf("approve section proposal: %v", err)
	}
	docs = ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if docs[0].Rev != 4 || !strings.Contains(docs[0].Content, "## Notes\n- Worker note\n") {
		t.Fatalf("unexpected doc after proposal approve: %q", docs[0].Content)
	}

	// 6. CLI end-to-end: --section --append, --section --remove, and mutual exclusion.
	home := t.TempDir()
	t.Setenv("COLLIE_HOME", home)
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	rawCfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "fixture"})
	if err := os.WriteFile(filepath.Join(home, "node.json"), rawCfg, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cliProjectMemory([]string{"write", "--project-id", "project", "--section", "Notes", "--append", "- CLI line"}); err != nil {
		t.Fatalf("cli write section append: %v", err)
	}
	if err := cliProjectMemory([]string{"write", "--project-id", "project", "--section", "Notes", "--remove", "- Worker note"}); err != nil {
		t.Fatalf("cli write section remove: %v", err)
	}
	if err := cliProjectMemory([]string{"write", "--project-id", "project", "--section", "Notes", "--append", "- x", "--content", "full"}); err == nil {
		t.Fatal("expected CLI error combining --section and --content")
	}
	docs = ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if !strings.Contains(docs[0].Content, "- CLI line") || strings.Contains(docs[0].Content, "- Worker note") {
		t.Fatalf("unexpected doc after CLI section edits: %q", docs[0].Content)
	}
}

func TestQuietProjectMemoryReminderAndReset(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)

	// Seed a doc so project has committed memory; note WriteProjectMemory resets quiet turns to 0.
	if _, err := f.sp.WriteProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Section:          "Overview",
		Append:           "- Initial",
	}, ProjectMemoryReview{Reason: "init"}, true); err != nil {
		t.Fatal(err)
	}

	deliverTurn := func(i int) ContextPacket {
		t.Helper()
		d := memoryDelivery{
			key:     fmt.Sprintf("turn-%d", i),
			session: "router/p1/s1",
			first:   i == 1,
			ContextRequest: ContextRequest{
				Router:  true,
				Binding: ProjectBinding{ProjectID: "project"},
				Query:   "check status",
			},
		}
		p := ledgerOK[ContextPacket](t)(f.sp.prepareMemory(d))
		if err := f.sp.acknowledgeMemory(d.key, ""); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Turns 1..7: no reminder yet.
	for i := 1; i <= 7; i++ {
		p := deliverTurn(i)
		if strings.Contains(p.Text, "Project Memory Reminder") {
			t.Fatalf("unexpected reminder on turn %d: %q", i, p.Text)
		}
	}
	if got := f.sp.quietProjectTurnCount("project"); got != 7 {
		t.Fatalf("quiet turns = %d, want 7", got)
	}

	// Turn 8: triggers 1-line reminder and resets counter to 0.
	p8 := deliverTurn(8)
	if !strings.Contains(p8.Text, "Project Memory Reminder") || !strings.Contains(p8.Text, "collie project-memory write --project-id project --section") {
		t.Fatalf("expected reminder on turn 8, got %q", p8.Text)
	}
	if !strings.Contains(p8.Text, "全项目适用、跨会话长期有效") || !strings.Contains(p8.Text, "勿记单次改动流水账") {
		t.Fatalf("expected tightened router reminder wording, got %q", p8.Text)
	}
	if got := f.sp.quietProjectTurnCount("project"); got != 0 {
		t.Fatalf("quiet turns after trigger = %d, want 0", got)
	}

	// Turn 9: does not spam immediately after reset.
	p9 := deliverTurn(9)
	if strings.Contains(p9.Text, "Project Memory Reminder") {
		t.Fatalf("unexpected reminder on turn 9: %q", p9.Text)
	}
	if got := f.sp.quietProjectTurnCount("project"); got != 1 {
		t.Fatalf("quiet turns on turn 9 = %d, want 1", got)
	}

	// WriteProjectMemory resets counter to 0.
	if _, err := f.sp.WriteProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Section:          "Overview",
		Append:           "- Updated",
	}, ProjectMemoryReview{Reason: "update"}, true); err != nil {
		t.Fatal(err)
	}
	if got := f.sp.quietProjectTurnCount("project"); got != 0 {
		t.Fatalf("quiet turns after write = %d, want 0", got)
	}

	// Deliver 3 turns, then ApproveProposal resets counter to 0.
	for i := 10; i <= 12; i++ {
		deliverTurn(i)
	}
	if got := f.sp.quietProjectTurnCount("project"); got != 3 {
		t.Fatalf("quiet turns before approve = %d, want 3", got)
	}
	attID := f.spawn(t, "worker", "original")["attempt_id"].(string)
	propID, err := f.sp.SubmitProposal(ProjectMemoryActor{"worker", "worker"}, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		BaseRev:          2,
		Section:          "Overview",
		Append:           "- Approved note",
		SourceTaskID:     "task",
		SourceAttemptID:  attID,
	}, []string{"audit/ok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.ApproveProposal(testReviewer, propID, ProjectMemoryReview{Reason: "approved", Project: "project"}); err != nil {
		t.Fatal(err)
	}
	if got := f.sp.quietProjectTurnCount("project"); got != 0 {
		t.Fatalf("quiet turns after approve = %d, want 0", got)
	}
}

func TestQuietProjectTurnsPersistsAcrossRestartAndWorkerReminder(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	if _, err := f.sp.WriteProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Content:          "# Current\n\n## Overview\n- Initial\n",
	}, ProjectMemoryReview{Reason: "seed"}, true); err != nil {
		t.Fatal(err)
	}

	// Simulate 5 router turns before Hub restart.
	for i := 1; i <= 5; i++ {
		d := memoryDelivery{
			key:     fmt.Sprintf("pre-restart-%d", i),
			session: "router/p1/s1",
			first:   i == 1,
			ContextRequest: ContextRequest{
				Router:  true,
				Binding: ProjectBinding{ProjectID: "project"},
				Query:   "status",
			},
		}
		p := ledgerOK[ContextPacket](t)(f.sp.prepareMemory(d))
		if strings.Contains(p.Text, "Project Memory Reminder") {
			t.Fatalf("unexpected reminder on turn %d", i)
		}
	}
	if got := f.sp.quietProjectTurnCount("project"); got != 5 {
		t.Fatalf("pre-restart quiet turns = %d, want 5", got)
	}

	// Simulate Hub restart: fresh Super instance sharing the same SQLite DB.
	restarted := &Super{db: f.sp.db}
	if got := restarted.quietProjectTurnCount("project"); got != 5 {
		t.Fatalf("post-restart quiet turns = %d, want 5", got)
	}

	// Review worker turn should NOT advance counter or inject reminder.
	reviewDelivery := memoryDelivery{
		key:     "review-turn",
		session: "worker/att-rev",
		first:   true,
		ContextRequest: ContextRequest{
			Router:         false,
			ReviewOfTaskID: "task-1",
			AttemptID:      "att-rev",
			Binding:        ProjectBinding{ProjectID: "project"},
			Query:          "review",
		},
	}
	pRev := ledgerOK[ContextPacket](t)(restarted.prepareMemory(reviewDelivery))
	if strings.Contains(pRev.Text, "Project Memory Reminder") {
		t.Fatalf("review worker should not receive memory reminder: %q", pRev.Text)
	}
	if got := restarted.quietProjectTurnCount("project"); got != 5 {
		t.Fatalf("review worker should not advance quiet turns, got %d want 5", got)
	}

	// 2 more router turns -> 7, then 8th turn on a regular worker with AttemptID.
	for i := 6; i <= 7; i++ {
		d := memoryDelivery{
			key:     fmt.Sprintf("post-restart-%d", i),
			session: "router/p1/s1",
			ContextRequest: ContextRequest{
				Router:  true,
				Binding: ProjectBinding{ProjectID: "project"},
				Query:   "status",
			},
		}
		p := ledgerOK[ContextPacket](t)(restarted.prepareMemory(d))
		if strings.Contains(p.Text, "Project Memory Reminder") {
			t.Fatalf("unexpected reminder on turn %d", i)
		}
	}

	workerDelivery := memoryDelivery{
		key:     "worker-turn-8",
		session: "worker/att-42",
		first:   true,
		ContextRequest: ContextRequest{
			Router:    false,
			AttemptID: "att-42",
			Binding:   ProjectBinding{ProjectID: "project"},
			Brief:     "implement feature",
			Query:     "implement feature",
		},
	}
	p8 := ledgerOK[ContextPacket](t)(restarted.prepareMemory(workerDelivery))
	if !strings.Contains(p8.Text, "Project Memory Reminder") {
		t.Fatalf("expected worker reminder on turn 8, got %q", p8.Text)
	}
	if !strings.Contains(p8.Text, "collie project-memory propose --project-id project --attempt-id att-42") {
		t.Fatalf("expected worker reminder to use propose with --attempt-id, got %q", p8.Text)
	}
	if !strings.Contains(p8.Text, "全项目适用、跨会话长期有效") || !strings.Contains(p8.Text, "勿提单次改动流水账") {
		t.Fatalf("expected tightened worker reminder wording, got %q", p8.Text)
	}
	if strings.Contains(p8.Text, "collie project-memory write") {
		t.Fatalf("worker reminder must not instruct write without --attempt-id: %q", p8.Text)
	}
	if got := restarted.quietProjectTurnCount("project"); got != 0 {
		t.Fatalf("quiet turns after turn 8 = %d, want 0", got)
	}
	// Verify reset persisted to kv.
	restarted2 := &Super{db: f.sp.db}
	if got := restarted2.quietProjectTurnCount("project"); got != 0 {
		t.Fatalf("quiet turns after second restart = %d, want 0", got)
	}
}

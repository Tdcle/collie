package collie

import (
	"errors"
	"os"
	"path/filepath"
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

func TestCharBigramDiceAndDreamMemoryLossGuard(t *testing.T) {
	if s := charBigramDice("核心配置端口18793", "核心配置端口18793"); s != 1.0 {
		t.Fatalf("identical strings dice = %v, want 1.0", s)
	}
	if s := charBigramDice("保留这一段\r\n\r\n核心配置", "保留这一段 核心配置"); s != 1.0 {
		t.Fatalf("whitespace-normalized dice = %v, want 1.0", s)
	}
	if s := charBigramDice("保留这一段核心配置与端口18793", "保留这一段"); s >= dreamArchiveDiceThreshold {
		t.Fatalf("truncated content dice = %v, want < %v", s, dreamArchiveDiceThreshold)
	}
	if s := charBigramDice("", ""); s != 1.0 {
		t.Fatalf("empty strings dice = %v, want 1.0", s)
	}
	if s := charBigramDice("核心内容", ""); s != 0.0 {
		t.Fatalf("dropped content dice = %v, want 0.0", s)
	}

	memDir := filepath.Join(t.TempDir(), "memory")
	mustWrite := func(rel, content string) {
		t.Helper()
		p := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustRead := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(memDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	origTrunc := "# 核心配置\n代理端口 18793 固定为日本节点，绝不改动。飞书仅保留单向推送，严禁引入重型前端依赖与 Web Terminal。"
	origArchived := "# 任务记录\n第一部分保留：主脑手动切换。\n\n第二部分已归档：2026-12-10 完成的旧巡检与历史批次详细日志记录以及旧机器迁移步骤说明。"
	origTrimmed := "# 简要笔记\n保持低饱和 Alpine Slate 配色，手机端使用透明伪元素扩展热区，零构建零重型 vendor。"

	mustWrite("notes/collie.md", origTrunc)
	mustWrite("notes/tasks.md", origArchived)
	mustWrite("notes/ui.md", origTrimmed)

	before := snapshotDreamMemory(memDir)

	// Case 1: Abnormal truncation (>40% drop, Dice < 0.6, NOT in archive/) -> MUST restore.
	mustWrite("notes/collie.md", "# 核心配置\n代理端口 18793")

	// Case 2: Legitimate archiving (>40% drop, Dice < 0.6, but removed text moved to archive/) -> MUST allow.
	mustWrite("notes/tasks.md", "# 任务记录\n第一部分保留：主脑手动切换。")
	mustWrite("archive/2026-12-15.md", "第二部分已归档：2026-12-10 完成的旧巡检与历史批次详细日志记录以及旧机器迁移步骤说明。")

	// Case 3: Normal light trimming (<40% drop) -> MUST allow.
	trimmedAfter := "# 简要笔记\n保持低饱和 Alpine Slate 配色，手机端使用透明伪元素扩展热区。"
	mustWrite("notes/ui.md", trimmedAfter)

	restored := guardDreamMemoryLoss(memDir, before)
	if len(restored) != 1 || restored[0] != "notes/collie.md" {
		t.Fatalf("expected only notes/collie.md restored, got %v", restored)
	}
	if got := mustRead("notes/collie.md"); got != origTrunc {
		t.Fatalf("expected notes/collie.md restored to original, got %q", got)
	}
	if got := mustRead("notes/tasks.md"); got != "# 任务记录\n第一部分保留：主脑手动切换。" {
		t.Fatalf("expected legitimately archived notes/tasks.md to stay trimmed, got %q", got)
	}
	if got := mustRead("notes/ui.md"); got != trimmedAfter {
		t.Fatalf("expected lightly trimmed notes/ui.md to stay trimmed, got %q", got)
	}
}

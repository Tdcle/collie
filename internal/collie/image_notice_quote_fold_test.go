package collie

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOutboundImageSkipNotices(t *testing.T) {
	t.Run("count_single_total_mime_and_security", func(t *testing.T) {
		t.Setenv("COLLIE_HOME", t.TempDir())
		var paths []string
		for i := range 10 {
			paths = append(paths, testUpload(t, fmt.Sprintf("img-%02d.gif", i+1), 0))
		}
		fakeExtra := testUpload(t, "fake-extra.png", 0)
		// Duplicate of 9th image must only be reported once.
		paths = append(paths, paths[8], fakeExtra)
		blocks := []map[string]any{{"type": "text", "text": "inspect"}}
		got, skipped := (SendSpec{Text: "inspect", ImagePaths: paths}).appendImagesWithSkipped(blocks, true)
		if len(got) != 1+maxPromptImages {
			t.Fatalf("got %d blocks, want %d (1 text + %d images)", len(got), 1+maxPromptImages, maxPromptImages)
		}
		if len(skipped) != 3 {
			t.Fatalf("got %d skipped items, want 3: %+v", len(skipped), skipped)
		}
		gotText := got[0]["text"].(string)
		if blocks[0]["text"] != "inspect" {
			t.Fatalf("caller text block map was mutated: %q", blocks[0]["text"])
		}
		for _, p := range paths[8:10] {
			want := fmt.Sprintf("- %s (%s)", p, promptImageSkipCount)
			if strings.Count(gotText, want) != 1 {
				t.Fatalf("expected %q once in notice:\n%s", want, gotText)
			}
		}
		wantMime := fmt.Sprintf("- %s (%s)", fakeExtra, promptImageSkipMIMEMismatch("image/png", "image/gif"))
		if !strings.Contains(gotText, wantMime) {
			t.Fatalf("expected MIME mismatch notice %q:\n%s", wantMime, gotText)
		}
		for _, inlined := range paths[:8] {
			if strings.Contains(gotText, "- "+inlined) {
				t.Fatalf("inlined image %q appeared in skipped notice:\n%s", inlined, gotText)
			}
		}
		if !strings.Contains(gotText, "file/image tools") {
			t.Fatalf("notice missing on-demand tool guidance:\n%s", gotText)
		}

		// Single > 4 MiB and total > 10 MiB (plus trailing small image still fits).
		p1 := testUpload(t, "part1.gif", 4<<20)
		p2 := testUpload(t, "part2.gif", 4<<20)
		pHuge := testUpload(t, "huge.gif", maxPromptImageBytes+1)
		p3 := testUpload(t, "part3.gif", 3<<20)
		pSmall := testUpload(t, "small.gif", 0)
		outsideDir := t.TempDir()
		outside := filepath.Join(outsideDir, "outside.gif")
		if err := os.WriteFile(outside, []byte("GIF89a"), 0o600); err != nil {
			t.Fatal(err)
		}
		missing := filepath.Join(collieDir(), "uploads", "20261222", "nope.gif")
		badExt := testUpload(t, "doc.txt", 0)

		got2 := (SendSpec{Text: "batch", ImagePaths: []string{p1, p2, pHuge, p3, pSmall, outside, missing, badExt}}).appendImages(
			[]map[string]any{{"type": "text", "text": "batch"}}, false,
		)
		if len(got2) != 4 {
			t.Fatalf("got %d blocks, want 4 (text + p1 + p2 + pSmall)", len(got2))
		}
		txt2 := got2[0]["text"].(string)
		if !strings.Contains(txt2, fmt.Sprintf("- %s (%s)", pHuge, promptImageSkipSingleSize)) {
			t.Fatalf("missing single-size skip notice:\n%s", txt2)
		}
		if !strings.Contains(txt2, fmt.Sprintf("- %s (%s)", p3, promptImageSkipTotalSize)) {
			t.Fatalf("missing total-size skip notice:\n%s", txt2)
		}
		for _, silent := range []string{p1, p2, pSmall, outside, missing, badExt} {
			if strings.Contains(txt2, silent) {
				t.Fatalf("unexpected path %q in skip notice:\n%s", silent, txt2)
			}
		}
	})

	t.Run("rpc_budget_and_unsupported_engine_mime_mismatch", func(t *testing.T) {
		t.Setenv("COLLIE_HOME", t.TempDir())
		a := testUpload(t, "a.gif", 4<<20)
		b := testUpload(t, "b.gif", 4<<20)
		c := testUpload(t, "c.gif", 2<<20)
		d := testUpload(t, "d.gif", 0)
		got := (SendSpec{SessionRef: SessionRef{ThreadID: "thr"}, Text: strings.Repeat("<", 600000), ImagePaths: []string{a, b, c, d}}).appendImages(
			[]map[string]any{{"type": "text", "text": strings.Repeat("<", 600000)}}, true,
		)
		if len(got) != 4 {
			t.Fatalf("got %d blocks, want 4", len(got))
		}
		txt := got[0]["text"].(string)
		if !strings.Contains(txt, fmt.Sprintf("- %s (%s)", c, promptImageSkipRPCBudget)) {
			t.Fatalf("missing RPC budget skip notice for %s", c)
		}
		raw, err := json.Marshal([]any{"thr", got})
		if err != nil || len(raw) >= engineRPCLineLimit {
			t.Fatalf("RPC frame exceeded limit: len=%d err=%v", len(raw), err)
		}

		// Agy ACP server with promptImages=false reports both unsupported and MIME mismatch cleanly.
		okPath := testUpload(t, "ok.gif", 0)
		wrongPath := testUpload(t, "wrong.png", 0)
		missingPath := filepath.Join(collieDir(), "uploads", "missing.gif")
		dir := t.TempDir()
		ctx := engineTestContext(t)
		drv := phaseBDriver("agy", "text", dir)
		defer drv.Close(ctx)
		ref, err := drv.Open(ctx, OpenSpec{Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		nextEngineEvent[Ready](t, ctx, drv)
		turn, err := drv.Send(ctx, SendSpec{SessionRef: ref, Text: "see", ImagePaths: []string{okPath, wrongPath, missingPath}})
		if err != nil {
			t.Fatal(err)
		}
		if e := nextEngineEvent[TurnCompleted](t, ctx, drv); e.Status != "completed" || e.TurnRef != turn {
			t.Fatal(e)
		}
		frameBytes, err := os.ReadFile(filepath.Join(dir, "frame"))
		if err != nil {
			t.Fatal(err)
		}
		var params map[string]any
		if err := json.Unmarshal(frameBytes, &params); err != nil {
			t.Fatal(err)
		}
		blocks := params["prompt"].([]any)
		if len(blocks) != 1 {
			t.Fatalf("expected 1 text block, got %d", len(blocks))
		}
		sent := blocks[0].(map[string]any)["text"].(string)
		if !strings.Contains(sent, fmt.Sprintf("- %s (%s)", okPath, promptImageSkipUnsupported)) ||
			!strings.Contains(sent, fmt.Sprintf("- %s (%s)", wrongPath, promptImageSkipMIMEMismatch("image/png", "image/gif"))) ||
			strings.Contains(sent, missingPath) {
			t.Fatalf("unexpected acp-text notice: %q", sent)
		}
	})

	t.Run("codex_rejection_merges_preskipped_into_single_notice", func(t *testing.T) {
		t.Setenv("COLLIE_HOME", t.TempDir())
		okPath := testUpload(t, "ok.gif", 0)
		bigPath := testUpload(t, "big.gif", maxPromptImageBytes+1)
		dir := t.TempDir()
		ctx := engineTestContext(t)
		drv := mockDriver("images-rejected", dir)
		defer drv.Close(ctx)
		ref, err := drv.Open(ctx, OpenSpec{Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		nextEngineEvent[Ready](t, ctx, drv)
		turn, err := drv.Send(ctx, SendSpec{SessionRef: ref, Text: "look", ImagePaths: []string{bigPath, okPath}})
		if err != nil {
			t.Fatal(err)
		}
		if e := nextEngineEvent[TurnCompleted](t, ctx, drv); e.Status != "completed" || e.TurnRef != turn {
			t.Fatal(e)
		}
		frameBytes, err := os.ReadFile(filepath.Join(dir, "frame"))
		if err != nil {
			t.Fatal(err)
		}
		var params map[string]any
		if err := json.Unmarshal(frameBytes, &params); err != nil {
			t.Fatal(err)
		}
		blocks := params["input"].([]any)
		if len(blocks) != 1 || turn.TurnID != "turn-2" {
			t.Fatalf("unexpected fallback result: blocks=%d turn=%+v", len(blocks), turn)
		}
		sent := blocks[0].(map[string]any)["text"].(string)
		if strings.Count(sent, "[Note: the following attached images were not sent to the model;") != 1 {
			t.Fatalf("expected exactly one merged [Note:] block:\n%s", sent)
		}
		bigLine := fmt.Sprintf("- %s (%s)", bigPath, promptImageSkipSingleSize)
		okLine := fmt.Sprintf("- %s (%s)", okPath, promptImageSkipCodexRejected)
		bi, oi := strings.Index(sent, bigLine), strings.Index(sent, okLine)
		if bi < 0 || oi < 0 || bi >= oi {
			t.Fatalf("expected ordered merged skip lines in notice:\n%s", sent)
		}
	})
}

func TestRouterBatchDuplicateQuoteFolding(t *testing.T) {
	t.Parallel()
	ts := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("workflow_header_and_bare_quotes_fold_without_mutating_triggers", func(t *testing.T) {
		t.Parallel()
		qMsg := (&Quote{Entry: "e1", Who: "Collie", Text: "Plan A: Canary first.\nPlan B: Scale out."}).promptContext()
		t1 := &Trigger{
			ID: "t1", Source: "chat", From: "you", Thread: mainThread, At: ts,
			Text: "[Workflow: fast]\n" + qMsg + "\n先按 Plan A 执行\n\n附件：\n/uploads/a.png",
		}
		t2 := &Trigger{
			ID: "t2", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(time.Second),
			Text: "[Workflow: fast]\n" + qMsg + "\n同时准备 Plan B\n\n附件：\n/uploads/b.png",
		}
		orig1, orig2 := t1.Text, t2.Text

		out := formatRouterEventBatch([]*Trigger{t1, t2}, routerMeter{})
		if strings.Count(out, "Plan A: Canary first.") != 1 {
			t.Fatalf("expected first quote body kept once:\n%s", out)
		}
		if !strings.Contains(out, "[Workflow: fast]\n  [In reply to same message as #t1 (event #1) above]\n  同时准备 Plan B") {
			t.Fatalf("missing folded workflow+quote line:\n%s", out)
		}
		if !strings.Contains(out, "/uploads/a.png") || !strings.Contains(out, "/uploads/b.png") {
			t.Fatalf("attachment footers lost:\n%s", out)
		}
		if t1.Text != orig1 || t2.Text != orig2 {
			t.Fatalf("original Trigger.Text was mutated")
		}

		// Bare excerpt quote from human without Workflow header.
		qEx := (&Quote{Entry: "e2", Who: "你", Text: "selected phrase", Excerpt: true}).promptContext()
		b1 := &Trigger{ID: "", Source: "chat", From: "you", Thread: mainThread, At: ts, Text: qEx + "\nfirst"}
		b2 := &Trigger{ID: "", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(time.Second), Text: qEx + "\nsecond"}
		bareOut := formatRouterEventBatch([]*Trigger{b1, b2}, routerMeter{})
		if strings.Count(bareOut, "selected phrase") != 1 {
			t.Fatalf("expected excerpt quote once:\n%s", bareOut)
		}
		if !strings.Contains(bareOut, "[In reply to same excerpt as event #1 above]\n  second") {
			t.Fatalf("missing folded excerpt line without ID:\n%s", bareOut)
		}
	})

	t.Run("interleaved_scopes_strict_match_single_and_no_cross_turn_state", func(t *testing.T) {
		t.Parallel()
		qA := (&Quote{Entry: "e1", Who: "Collie", Text: "alpha"}).promptContext()
		qB := (&Quote{Entry: "e2", Who: "Collie", Text: "beta"}).promptContext()
		qAEx := (&Quote{Entry: "e1", Who: "Collie", Text: "alpha", Excerpt: true}).promptContext()
		qADiff := (&Quote{Entry: "e1", Who: "Collie", Text: "alphb"}).promptContext()

		list := []*Trigger{
			{ID: "t10", Source: "chat", From: "you", Thread: mainThread, At: ts, Text: qA + "\nm1"},
			{ID: "t11", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(time.Second), Text: qB + "\nm2"},
			{ID: "t12", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(2 * time.Second), Text: qA + "\nm3"},
			{ID: "t13", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(3 * time.Second), Text: qB + "\nm4"},
			// Whole vs excerpt must NOT fold together.
			{ID: "t14", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(4 * time.Second), Text: qAEx + "\nm5"},
			// 1-char diff must NOT fold.
			{ID: "t15", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(5 * time.Second), Text: qADiff + "\nm6"},
			// Different Source / From / Thread must NOT fold.
			{ID: "t16", Source: "worker", From: "you", Thread: mainThread, At: ts.Add(6 * time.Second), Text: qA + "\nm7"},
			{ID: "t17", Source: "chat", From: "other", Thread: mainThread, At: ts.Add(7 * time.Second), Text: qA + "\nm8"},
			{ID: "t18", Source: "chat", From: "you", Thread: "work:x", At: ts.Add(8 * time.Second), Text: qA + "\nm9"},
		}
		out := formatRouterEventBatch(list, routerMeter{})
		if strings.Count(out, "[In reply to same message as #t10 (event #1) above]") != 1 {
			t.Fatalf("t12 should fold to #t10:\n%s", out)
		}
		if strings.Count(out, "[In reply to same message as #t11 (event #2) above]") != 1 {
			t.Fatalf("t13 should fold to #t11:\n%s", out)
		}
		if strings.Count(out, qA) != 4 {
			t.Fatalf("expected 4 full qA occurrences (t10 + 3 distinct scopes), got %d:\n%s", strings.Count(out, qA), out)
		}
		if strings.Count(out, qAEx) != 1 || strings.Count(out, qADiff) != 1 {
			t.Fatalf("excerpt or 1-char diff folded unexpectedly:\n%s", out)
		}

		// Next single-message batch has zero cross-turn folding state.
		next := formatRouterEventBatch([]*Trigger{
			{ID: "t19", Source: "chat", From: "you", Thread: mainThread, At: ts.Add(20 * time.Second), Text: qA + "\nnext"},
		}, routerMeter{})
		if strings.Contains(next, "same message as") || !strings.Contains(next, qA) {
			t.Fatalf("single-message next batch should remain verbatim:\n%s", next)
		}
	})
}

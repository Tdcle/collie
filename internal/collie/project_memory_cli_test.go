package collie

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectMemoryCLIAndReviewAuthorization(t *testing.T) {
	t.Setenv("COLLIE_ATTEMPT_ID", "")
	t.Setenv("COLLIE_TASK_ID", "")
	t.Setenv("COLLIE_WORKER", "")
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	edit := memoryCommand{Project: "project", Layer: "current", Slug: "current", Content: "old", Reason: "check"}
	f.postAs(t, "", "project-memory/commit", edit, 401)
	f.postAs(t, "win-fixture", "project-memory/commit", edit, 403)
	f.sp.routerActiveMachine = "win"
	raw, _ := json.Marshal(edit)
	for _, v := range []struct {
		grant string
		want  int
	}{{"", 403}, {f.hub.reviewGrant("other"), 403}, {f.hub.reviewGrant("win"), 200}} {
		req := httptest.NewRequest("POST", "/api/super/project-memory/commit", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer win-fixture")
		req.Header.Set("X-Collie-Memory-Review", v.grant)
		rec := httptest.NewRecorder()
		f.api.ServeHTTP(rec, req)
		if rec.Code != v.want {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	home := t.TempDir()
	t.Setenv("COLLIE_HOME", home)
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	config := func(token string) {
		raw, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: token})
		if err := os.WriteFile(filepath.Join(home, "node.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cli := func(args ...string) {
		t.Helper()
		if err := cliCommands["project-memory"](args); err != nil {
			t.Fatal(args, err)
		}
	}
	a := f.spawn(t, "worker", "original")["attempt_id"].(string)
	routerProposal := httptest.NewRequest("POST", "/api/super/project-memory/propose", strings.NewReader(`{"attempt_id":"`+a+`","pane":"new:p1"}`))
	routerProposal.Header.Set("Authorization", "Bearer win-fixture")
	routerProposal.Header.Set("X-Collie-Memory-Review", f.hub.reviewGrant("win"))
	rec := httptest.NewRecorder()
	f.api.ServeHTTP(rec, routerProposal)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "use commit") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	config("win-fixture")
	cli("show", "--project-id", "project", "--attempt-id", a)
	cli("search", "--project-id", "project", "--query", "old", "--include-archive", "--limit", "1", "--attempt-id", a)
	if err := cliProjectMemory([]string{"search", "--project-id", "other", "--query", "old", "--attempt-id", a}); err == nil {
		t.Fatal("foreign project search")
	}
	config("")
	if err := cliProjectMemory([]string{"search", "--project-id", "project", "--query", "old"}); err == nil {
		t.Fatal("unauthenticated search")
	}
	config("win-fixture")
	t.Setenv("COLLIE_WORKER", "worker")
	cli("propose", "--project-id", "project", "--base-rev", "1", "--evidence", "audit/12", "new")
	if err := cliProjectMemory([]string{"show", "--project-id", "other", "--attempt-id", a}); err == nil {
		t.Fatal("foreign document read")
	}
	var id string
	if err := f.sp.db.QueryRow("SELECT proposal_id FROM project_memory_proposals WHERE status='pending' AND source_task_id='task' AND source_attempt_id=? AND author='worker'", a).Scan(&id); err != nil {
		t.Fatal(err)
	}
	config("fixture")
	cli("proposals", "--project-id", "project", "--status", "pending")
	cli("approve", "--proposal-id", id, "--reason", "checked")
	docs := ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if len(docs) != 1 || docs[0].Content != "new" || len(docs[0].Evidence) != 1 {
		t.Fatal(docs)
	}
	cli("revert", "--rev-id", docs[0].RevisionID, "--reason", "withdraw")
	cli("commit", "--project-id", "project", "--layer", "decisions", "--slug", "api", "--reason", "reviewed", "API contract")
	config("win-fixture")
	t.Setenv("COLLIE_WORKER", "")
	t.Setenv("COLLIE_ATTEMPT_ID", a)
	t.Setenv("COLLIE_TASK_ID", "task")
	cli("propose", "--project-id", "project", "--base-rev", "3", "--evidence", "audit/19", "retry")
	if err := f.sp.db.QueryRow("SELECT proposal_id FROM project_memory_proposals WHERE status='pending'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	config("fixture")
	cli("reject", "--proposal-id", id, "--reason", "obsolete")
}

func TestMemoryProposeAttemptResolution(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	a := f.spawn(t, "worker", "original")["attempt_id"].(string)
	f.hub.auths.devices[hashToken("browser")] = &Device{ID: "user", Kind: "browser"}
	f.hub.auths.devices[hashToken("other-machine")] = &Device{ID: "other", Kind: "machine"}
	for _, tc := range []struct {
		token   string
		c       memoryCommand
		code    int
		message string
	}{
		{"win-fixture", memoryCommand{Worker: "worker"}, 201, ""},
		{"win-fixture", memoryCommand{Task: "task"}, 201, ""},
		{"win-fixture", memoryCommand{}, 400, "--attempt-id"},
		{"win-fixture", memoryCommand{Attempt: "unknown", Worker: "worker"}, 400, "unknown --attempt-id"},
		{"win-fixture", memoryCommand{Task: "other", Worker: "worker"}, 400, "no active attempt"},
		{"win-fixture", memoryCommand{Attempt: a, Pane: "other-pane"}, 400, "does not match"},
		{"other-machine", memoryCommand{Worker: "worker"}, 400, "no active attempt"},
		{"other-machine", memoryCommand{Attempt: a}, 403, "worker attempt identity"},
		{"fixture", memoryCommand{Attempt: a}, 403, "use commit"},
		{"browser", memoryCommand{}, 403, "use commit"},
	} {
		c := tc.c
		c.Project, c.Layer, c.Slug, c.Content, c.Evidence = "project", "current", "current", "proposed", []string{"audit/1"}
		got := f.postAs(t, tc.token, "project-memory/propose", c, tc.code)
		if tc.message != "" {
			msg, _ := got["error"].(string)
			if !strings.Contains(msg, tc.message) || strings.Contains(msg, "sql:") {
				t.Fatalf("%+v: %s", tc, msg)
			}
		}
	}
	f.report(t, a, "result", "done")
	got := f.postAs(t, "win-fixture", "project-memory/propose", memoryCommand{Worker: "worker"}, 400)
	if !strings.Contains(got["error"].(string), "no active attempt") {
		t.Fatal(got)
	}
}

func TestPinnedContextSuppression(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	ledgerOK[string](t)(f.sp.CommitProjectMemory(testReviewer, memoryEdit("current", "private"), ProjectMemoryReview{}))
	d := memoryDelivery{key: "same", session: "worker", first: true, ContextRequest: ContextRequest{Binding: ProjectBinding{ProjectID: "project"}}}
	get := func() ContextPacket { return ledgerOK[ContextPacket](t)(f.sp.prepareMemory(d)) }
	if get().Text == "" {
		t.Fatal("missing initial context")
	}
	d.Binding = ProjectBinding{ProjectID: "other"}
	if p := get(); p.Text != "" || !p.Conflict {
		t.Fatal(p)
	}
	d.key = "switch"
	d.Binding.ProjectID = "project"
	if get().Text == "" {
		t.Fatal("missing initial context")
	}
	t.Setenv("COLLIE_DISABLE_PROJECT_INJECT", "1")
	actual, err := f.sp.memoryDelivery(routerName, "r:p1", "native", []*Trigger{{ID: "switch", MemoryProject: "project"}}, Worker{}, true, "")
	if err != nil || !actual.Disabled || ledgerOK[ContextPacket](t)(f.sp.prepareMemory(actual)).Text != "" {
		t.Fatal(actual, err)
	}
	d.Disabled = true
	if p := get(); p.Text != "" || p.Match != "disabled" {
		t.Fatal(p)
	}
	d.Disabled = false
	if get().Text != "" {
		t.Fatal("changed a pinned legacy brief")
	}
}

func TestListPendingProposalsApproveAllAndFallbackBinding(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)

	// No pending proposals -> collie list omits summary line.
	if out := f.sp.List(); strings.Contains(out, "待审项目记忆提案") {
		t.Fatalf("unexpected pending proposals banner when empty:\n%s", out)
	}

	// Seed a real task/attempt for proposals and base doc rev 1 on slug "current".
	attID := f.spawn(t, "worker", "original")["attempt_id"].(string)
	_, err := f.sp.CommitProjectMemory(testReviewer, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Content:          "v1",
		BaseRev:          0,
	}, ProjectMemoryReview{Reason: "init"})
	if err != nil {
		t.Fatal(err)
	}

	// Proposal 1: clean (base_rev=1 on current/current)
	p1, err := f.sp.SubmitProposal(ProjectMemoryActor{"worker", "worker"}, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Content:          "v2",
		BaseRev:          1,
		SourceTaskID:     "task",
		SourceAttemptID:  attID,
	}, []string{"ev/1"})
	if err != nil {
		t.Fatal(err)
	}
	// Proposal 2: conflicting (base_rev=0 on current/current while current rev is 1 -> conflict)
	p2, err := f.sp.SubmitProposal(ProjectMemoryActor{"worker", "worker"}, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "current", "current"},
		Content:          "stale",
		BaseRev:          0,
		SourceTaskID:     "task",
		SourceAttemptID:  attID,
	}, []string{"ev/2"})
	if err != nil {
		t.Fatal(err)
	}
	// Proposal 3: clean new doc (base_rev=0 on conventions/style)
	p3, err := f.sp.SubmitProposal(ProjectMemoryActor{"worker", "worker"}, ProjectMemoryEdit{
		ProjectMemoryKey: ProjectMemoryKey{"project", "conventions", "style"},
		Content:          "use gofmt",
		BaseRev:          0,
		SourceTaskID:     "task",
		SourceAttemptID:  attID,
	}, []string{"ev/3"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = p1, p2, p3

	// collie list top should display 1-line compact pending proposals summary.
	listed := f.sp.List()
	firstLineListed := strings.SplitN(listed, "\n", 2)[0]
	if !strings.Contains(firstLineListed, "待审项目记忆提案 3 条") || !strings.Contains(firstLineListed, "approve --all") {
		t.Fatalf("expected pending proposals summary at top of collie list, got:\n%s", firstLineListed)
	}

	// Batch approve --all: approves p1 and p3, skips conflicting p2 and reports it.
	res := f.post(t, "project-memory/approve", memoryCommand{All: true, Reason: "batch review"}, 200)
	if int(res["approved_count"].(float64)) != 2 || int(res["conflict_count"].(float64)) != 1 {
		t.Fatalf("unexpected approve --all result: %#v", res)
	}
	approvedList := res["approved"].([]any)
	firstApproved := approvedList[0].(map[string]any)
	revID := firstApproved["rev_id"].(string)
	if revID == "" {
		t.Fatalf("expected rev_id for revertability: %#v", firstApproved)
	}
	// Verify revert still works on batch-approved revision.
	f.post(t, "project-memory/revert", memoryCommand{Revision: revID, Reason: "test revert"}, 200)

	// Test ResolveProjectBinding fallback mapping for temp dirs, remotes, and local .git/config.
	projectStore.Lock()
	oldList, oldLoaded := projectStore.list, projectStore.loaded
	projectStore.loaded = true
	projectStore.list = []*Project{
		{ID: "prj_collie", Name: "Collie", Machine: "win", Cwd: `C:\Users\26422\Documents\ChatGPT\Collie`},
		{ID: "prj_other", Name: "OtherApp", Machine: "win", Cwd: `C:\Work\OtherApp`},
	}
	projectStore.Unlock()
	t.Cleanup(func() {
		projectStore.Lock()
		projectStore.list, projectStore.loaded = oldList, oldLoaded
		projectStore.Unlock()
	})

	// Temp dir prefix /tmp/tdcle-collie-p0p1 -> prj_collie
	b1 := ledgerOK[ProjectBinding](t)(f.hub.ResolveProjectBinding(ProjectBindingQuery{Cwd: "/tmp/tdcle-collie-p0p1"}))
	if b1.ProjectID != "prj_collie" {
		t.Fatalf("temp dir fallback failed: %+v", b1)
	}
	// Explicit git remote -> prj_collie
	b2 := ledgerOK[ProjectBinding](t)(f.hub.ResolveProjectBinding(ProjectBindingQuery{Remote: "git@github.com:Tdcle/collie.git"}))
	if b2.ProjectID != "prj_collie" {
		t.Fatalf("git remote fallback failed: %+v", b2)
	}
	// Owner/repo shorthand -> prj_collie
	b3 := ledgerOK[ProjectBinding](t)(f.hub.ResolveProjectBinding(ProjectBindingQuery{Remote: "Tdcle/collie"}))
	if b3.ProjectID != "prj_collie" {
		t.Fatalf("owner/repo fallback failed: %+v", b3)
	}
	// Local checkout with .git/config origin -> prj_collie
	gitDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(gitDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:Tdcle/collie.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b4 := ledgerOK[ProjectBinding](t)(f.hub.ResolveProjectBinding(ProjectBindingQuery{Cwd: gitDir}))
	if b4.ProjectID != "prj_collie" {
		t.Fatalf("local .git/config fallback failed: %+v", b4)
	}
}

func TestProjectMemoryDirectWriteAndRevert(t *testing.T) {
	t.Setenv("COLLIE_ATTEMPT_ID", "")
	t.Setenv("COLLIE_TASK_ID", "")
	t.Setenv("COLLIE_WORKER", "")
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)

	// 1. Router/owner direct write without base_rev or reason succeeds and records revision.
	res1 := f.post(t, "project-memory/write", memoryCommand{
		Project: "project", Layer: "current", Slug: "current", Content: "v1 direct",
	}, 200)
	rev1, _ := res1["rev_id"].(string)
	if rev1 == "" {
		t.Fatalf("expected rev_id on first direct write: %#v", res1)
	}

	// 2. Second direct write with AutoBase=true auto-resolves head rev (no 409 friction).
	res2 := f.post(t, "project-memory/write", memoryCommand{
		Project: "project", Layer: "current", Slug: "current", AutoBase: true, Content: "v2 direct",
	}, 200)
	rev2, _ := res2["rev_id"].(string)
	if rev2 == "" || rev2 == rev1 {
		t.Fatalf("expected new rev_id on second direct write: %#v", res2)
	}

	// 3. Explicit --base-rev 0 on an existing document must fail with 409 Conflict (create-only assertion),
	//    never silently overwrite!
	f.post(t, "project-memory/write", memoryCommand{
		Project: "project", Layer: "current", Slug: "current", Base: 0, AutoBase: false, Content: "clobber",
	}, 409)

	// 3b. Explicit stale base_rev still enforces optimistic locking (409).
	f.post(t, "project-memory/write", memoryCommand{
		Project: "project", Layer: "current", Slug: "current", Base: 1, Content: "stale",
	}, 409)

	// 4. Bound worker can also direct-write in single-user mode without pending proposal friction,
	//    recording author=worker and reviewer=auto in project_memory_revisions.
	attID := f.spawn(t, "worker", "original")["attempt_id"].(string)
	res3 := f.postAs(t, "win-fixture", "project-memory/write", memoryCommand{
		Project: "project", Layer: "current", Slug: "current", Worker: "worker", Attempt: attID, AutoBase: true, Content: "v3 worker direct",
	}, 200)
	rev3, _ := res3["rev_id"].(string)
	if rev3 == "" {
		t.Fatalf("expected rev_id on worker direct write: %#v", res3)
	}
	// Verify foreign project write by worker is still blocked.
	f.postAs(t, "win-fixture", "project-memory/write", memoryCommand{
		Project: "other", Layer: "current", Slug: "current", Worker: "worker", Attempt: attID, Content: "nope",
	}, 400)

	// Verify revision provenance and zero pending proposals.
	var author, reviewer, reason string
	if err := f.sp.db.QueryRow("SELECT author,reviewer,reason FROM project_memory_revisions WHERE rev_id=?", rev3).Scan(&author, &reviewer, &reason); err != nil {
		t.Fatal(err)
	}
	if author != "worker" || reviewer != "auto" || reason != "direct write" {
		t.Fatalf("unexpected revision metadata: author=%q reviewer=%q reason=%q", author, reviewer, reason)
	}
	var pendingCount int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM project_memory_proposals WHERE status='pending'").Scan(&pendingCount); err != nil || pendingCount != 0 {
		t.Fatalf("expected 0 pending proposals after direct write, got %d (err=%v)", pendingCount, err)
	}

	// 5. One-click revert restores previous content (v2 direct).
	f.post(t, "project-memory/revert", memoryCommand{Revision: rev3, Reason: "undo worker direct write"}, 200)
	docs := ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if len(docs) != 1 || docs[0].Content != "v2 direct" || docs[0].Rev != 4 {
		t.Fatalf("expected reverted doc v2 direct at rev 4, got %+v", docs)
	}

	// 6. CLI `collie project-memory write` works end-to-end without --base-rev or --reason.
	home := t.TempDir()
	t.Setenv("COLLIE_HOME", home)
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	rawCfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "fixture"})
	if err := os.WriteFile(filepath.Join(home, "node.json"), rawCfg, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cliProjectMemory([]string{"write", "--project-id", "project", "v5 via cli"}); err != nil {
		t.Fatal(err)
	}
	docs = ledgerOK[[]ProjectMemoryDoc](t)(f.sp.ProjectMemoryDocs("project", false))
	if len(docs) != 1 || docs[0].Content != "v5 via cli" || docs[0].Rev != 5 {
		t.Fatalf("expected v5 via cli at rev 5, got %+v", docs)
	}
}

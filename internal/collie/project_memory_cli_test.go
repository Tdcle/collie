package collie

import (
	"bytes"
	"encoding/json"

	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectMemoryCLIAndReviewAuthorization(t *testing.T) {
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
	cli("propose", "--project-id", "project", "--task-id", "task", "--attempt-id", a, "--base-rev", "1", "--evidence", "audit/12", "new")
	if err := cliProjectMemory([]string{"show", "--project-id", "other", "--attempt-id", a}); err == nil {
		t.Fatal("foreign document read")
	}
	var id string
	if err := f.sp.db.QueryRow("SELECT proposal_id FROM project_memory_proposals WHERE status='pending'").Scan(&id); err != nil {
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
	cli("propose", "--project-id", "project", "--attempt-id", a, "--base-rev", "3", "--evidence", "audit/19", "retry")
	if err := f.sp.db.QueryRow("SELECT proposal_id FROM project_memory_proposals WHERE status='pending'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	config("fixture")
	cli("reject", "--proposal-id", id, "--reason", "obsolete")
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

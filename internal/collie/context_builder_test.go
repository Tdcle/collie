package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestBuildContextBudgetAndIsolation(t *testing.T) {
	doc := func(layer, slug, content string) ProjectMemoryDoc {
		return ProjectMemoryDoc{ProjectMemoryKey: ProjectMemoryKey{"project", layer, slug}, Content: content, Rev: 1}
	}
	docs := []ProjectMemoryDoc{
		doc("tasks", "old", "obsolete progress text"), doc("conventions", "unrelated", "irrelevant"), doc("decisions", "api", "decided"), doc("current", "current", "current state"), doc("conventions", "api-style", strings.Repeat("x", 64000)),
	}
	docs[2].Evidence = []string{"run/verified"}
	before := slices.Clone(docs)
	req := ContextRequest{Binding: ProjectBinding{ProjectID: "project"}, Documents: docs, Brief: "mandatory goal", Contract: ledgerContract(), Query: "api"}
	p := BuildContext(req)
	if !reflect.DeepEqual(docs, before) || !reflect.DeepEqual(p, BuildContext(req)) {
		t.Fatal("impure builder")
	}
	for _, want := range []string{"Permission ceiling", "Scope", "Acceptance", "go test -race", "current state", "decided", "run/verified", "tasks/old.md"} {
		if !strings.Contains(p.Text, want) {
			t.Fatal(want, p)
		}
	}
	if strings.Contains(p.Text, "obsolete progress") || strings.Contains(p.Text, "irrelevant") || len(p.Reasons) == 0 || len(p.Sources) != 3 || p.Sources[0].Layer != "current" || p.Sources[1].Layer != "decisions" {
		t.Fatal(p)
	}
	for _, router := range []bool{false, true} {
		req.Router = router
		req.Documents = []ProjectMemoryDoc{doc("current", "current", strings.Repeat("发布é", 20000))}
		p := BuildContext(req)
		base := req.Brief
		if router {
			base = ""
		}
		if p.Tokens > p.Budget || p.Tokens < p.Budget-3 || !utf8.ValidString(p.Text) || p.Bytes != len(base+p.Text) || p.Tokens != contextTokens(base+p.Text) || p.AddedBytes != len(p.Text) || p.AddedTokens != contextTokens(p.Text) {
			t.Fatal(p.Tokens, p.Bytes, p.Budget)
		}
	}
	req.Router = false
	req.Brief = strings.Repeat("mandatory ", 1000)
	p = BuildContext(req)
	if len(p.Sources) != 0 || !strings.Contains(p.Text, "go test -race") || len(p.Reasons) == 0 {
		t.Fatal(p)
	}
	req.Brief = "original"
	for _, b := range []ProjectBinding{{}, {Ambiguous: true, Candidates: []string{"project"}}, {ProjectID: "other"}} {
		req.Binding = b
		if p := BuildContext(req); p.Text != "" || len(p.Sources) > 0 {
			t.Fatal(p)
		}
	}
	req.Binding = ProjectBinding{ProjectID: "project"}
	req.Disabled = true
	if p := BuildContext(req); p.Text != "" {
		t.Fatal(p)
	}
	req.Disabled = false
	req.Documents = nil
	if p := BuildContext(req); p.Text != "" {
		t.Fatal(p)
	}
}

func memoryCatalog(t *testing.T, f *runtimeFixture) {
	t.Helper()
	projects := []*Project{{ID: "project", Name: "repo", Machine: "win", Cwd: "C:/repo"}, {ID: "other", Name: "repo", Machine: "other-machine", Cwd: "C:/repo"}}
	raw, _ := json.Marshal(projects)
	ledgerOK[sql.Result](t)(f.sp.db.Exec("INSERT OR REPLACE INTO kv VALUES('projects',?)", string(raw)))
	projectStore.Lock()
	prev, loaded := projectStore.list, projectStore.loaded
	projectStore.list, projectStore.loaded = projects, true
	projectStore.Unlock()
	t.Cleanup(func() {
		projectStore.Lock()
		projectStore.list, projectStore.loaded = prev, loaded
		projectStore.Unlock()
	})
}

func TestMemoryProposalDispatchAndRouterDelta(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	ctx := context.Background()
	c := memoryCommand{Project: "project", Layer: "current", Slug: "current", Content: "first approved state", Reason: "checked log"}
	f.post(t, "project-memory/commit", c, 200)
	other := c
	other.Project = "other"
	other.Content = "foreign state"
	f.post(t, "project-memory/commit", other, 200)
	a := f.spawn(t, "worker", "original")["attempt_id"].(string)
	c.Attempt = a
	c.Task = "task"
	c.Base = 1
	c.Content = "newly verified state"
	c.Evidence = []string{"test-output/42"}
	proposal := f.postAs(t, "win-fixture", "project-memory/propose", c, 201)["proposal_id"].(string)
	f.postAs(t, "win-fixture", "project-memory/approve", map[string]string{"proposal_id": proposal, "role": "router", "reason": "spoof"}, 403)
	bad := c
	bad.Project = "other"
	f.postAs(t, "win-fixture", "project-memory/propose", bad, 400)
	review := memoryCommand{Proposal: proposal, Reason: "checked test-output/42"}
	rev := f.post(t, "project-memory/approve", review, 200)["rev_id"].(string)
	// Approval between dispatch reservation and first transport must not alter a retry.
	f.spawn(t, "worker", "original")
	f.sp.tick(ctx)
	if len(f.worker.prompts) != 1 || !strings.Contains(f.worker.prompts[0].text, "first approved state") || strings.Contains(f.worker.prompts[0].text, "newly verified state") {
		t.Fatal(f.worker.prompts)
	}
	w := f.sp.st.Workers["worker"]
	for i := range 2 {
		tr := &Trigger{ID: fmt.Sprint("follow", i), Source: "router", Text: "continue"}
		f.sp.deliver(ctx, w.Name, w.PaneID, []*Trigger{tr})
		if len(f.worker.prompts) != 2+i || strings.Contains(f.worker.prompts[1+i].text, "newly verified state") != (i == 0) {
			t.Fatal(f.worker.prompts)
		}
	}
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "claude", "cwd": "C:/repo", "task": "next task", "name": "next", "request_id": "next"}, 202)
	next := f.sp.st.Workers["next"]
	for _, tr := range f.sp.st.Triggers {
		if tr.Key == "brief/"+next.AttemptID {
			f.sp.deliver(ctx, next.Name, next.PaneID, []*Trigger{tr})
			break
		}
	}
	last := f.worker.prompts[len(f.worker.prompts)-1].text
	if !strings.Contains(last, "next task") || !strings.Contains(last, "newly verified state") || !strings.Contains(last, "test-output/42") || strings.Contains(last, "foreign state") {
		t.Fatal(last)
	}
	// Verified ledger identity on a different machine must be vetoed even if the path matches.
	wrong := *w
	wrong.Machine = "other-machine"
	b := ledgerOK[ProjectBinding](t)(f.sp.workerMemoryBinding(&wrong))
	if !b.Ambiguous || b.ProjectID != "" {
		t.Fatal(b)
	}
	for i, tr := range []*Trigger{
		{MemoryHints: []string{"project"}}, {MemoryProject: "project"}, {MemoryProject: "project"},
	} {
		tr.ID = fmt.Sprintf("router%d", i)
		tr.Source = "chat"
		tr.Text = "same project name"
		f.sp.deliver(ctx, routerName, "r:p1", []*Trigger{tr}, "native-router")
		if strings.Contains(f.router.prompts[i].text, "newly verified state") != (i == 1) {
			t.Fatal(f.router.prompts)
		}
	}
	f.post(t, "project-memory/revert", memoryCommand{Revision: rev, Reason: "withdraw after audit"}, 200)
	f.post(t, "project-memory/revert", memoryCommand{Revision: rev, Reason: "stale undo"}, 409)
	req := httptest.NewRequest("GET", "/api/super/eval?window=all", nil)
	req.Header.Set("Authorization", "Bearer fixture")
	rec := httptest.NewRecorder()
	f.api.ServeHTTP(rec, req)
	var r evalReport
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &r) != nil || !r.Sections[2].Active || len(r.Sections[2].Metrics) != 5 {
		t.Fatal(rec.Body.String())
	}
	assertMetric(t, r, "memory_project_hit_pct", "crit", 75)
	assertMetric(t, r, "memory_cross_project_leaks", "ok", 0)
	assertMetric(t, r, "memory_proposal_accept_pct", "ok", 100)
	rejected := f.postAs(t, "win-fixture", "project-memory/propose", c, 201)["proposal_id"].(string)
	f.post(t, "project-memory/reject", memoryCommand{Proposal: rejected, Reason: "superseded"}, 200)
	assertMetric(t, getEval(t, f.hub, ""), "memory_proposal_accept_pct", "ok", 50)
	assertMetric(t, r, "memory_conflict_reverts", "ok", 2)
}

func TestMemoryEvalPercentileAndWindow(t *testing.T) {
	f := newRuntimeFixture(t)
	now := time.Now()
	for i := 1; i <= 22; i++ {
		packet := ContextPacket{Budget: 1600, Tokens: 16 * i, Match: "exact", Sources: []ContextSource{{"project", "current", "current", 1}}}
		at := now
		if i == 21 {
			at = now.Add(-25 * time.Hour)
		}
		first := i != 22
		if i == 7 {
			packet.Sources[0].ProjectID = "other"
		}
		raw, _ := json.Marshal(packet)
		ledgerOK[sql.Result](t)(f.sp.db.Exec("INSERT INTO context_packets(packet_key,session_key,project_id,first_turn,packet,versions,delivered_at) VALUES(?,?,?,?,?,?,?)", fmt.Sprint(i), "session", "project", first, string(raw), "{}", at.UnixMilli()))
	}
	r := getEval(t, f.hub, "")
	assertMetric(t, r, "memory_budget_p95_pct", "ok", 19)
	assertMetric(t, r, "memory_cross_project_leaks", "crit", 1)
	assertMetric(t, r, "memory_project_hit_pct", "ok", 100)
	r = getEval(t, f.hub, "?window=all")
	assertMetric(t, r, "memory_budget_p95_pct", "ok", 20)
}

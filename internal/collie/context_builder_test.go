package collie

import (
	"database/sql"
	"encoding/json"
	"fmt"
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

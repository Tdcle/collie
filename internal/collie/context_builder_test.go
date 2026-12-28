package collie

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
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
	if len(p.Sources) == 0 || !strings.Contains(p.Text, "go test -race") {
		t.Fatalf("expected memory to be decoupled from oversized brief and still inject: %+v", p)
	}
	if p.Tokens > p.Budget {
		t.Fatalf("expected total tokens (%d) <= decoupled budget (%d)", p.Tokens, p.Budget)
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

func TestBuildContextChineseBigramAndSectionPruning(t *testing.T) {
	doc := func(layer, slug, content string) ProjectMemoryDoc {
		return ProjectMemoryDoc{ProjectMemoryKey: ProjectMemoryKey{"proj", layer, slug}, Content: content, Rev: 1}
	}

	// 1. Chinese Han bigram matching scores > 0 and injects relevant decisions/conventions.
	zhDoc := doc("decisions", "queue-design", "离线队列机制采用断连防抖与孤儿任务自动恢复策略。")
	p := BuildContext(ContextRequest{
		Binding:   ProjectBinding{ProjectID: "proj"},
		Documents: []ProjectMemoryDoc{zhDoc},
		Brief:     "修复问题",
		Query:     "修复离线队列断连重连僵死",
	})
	if len(p.Sources) != 1 || p.Sources[0].Slug != "queue-design" || !strings.Contains(p.Text, "孤儿任务自动恢复") {
		t.Fatalf("expected Chinese Han bigram match to inject queue-design, got %+v", p)
	}

	// 2. Oversized conventions doc with ## sections is pruned by section relevance instead of dropped.
	bigFiller := strings.Repeat("无关背景描述填充内容。", 600)
	sectioned := strings.Join([]string{
		"# 项目约定",
		"## 历史归档背景\n" + bigFiller,
		"## SQLite 并发读写规范\n写库保持 MaxOpenConns=1，只读查询走独立 roDB 连接池。",
		"## 其他长篇规范\n" + bigFiller,
	}, "\n\n")
	p2 := BuildContext(ContextRequest{
		Binding:   ProjectBinding{ProjectID: "proj"},
		Documents: []ProjectMemoryDoc{doc("conventions", "db-rules", sectioned)},
		Brief:     "优化数据库",
		Query:     "SQLite 并发读写连接池",
	})
	if len(p2.Sources) != 1 || !strings.Contains(p2.Text, "MaxOpenConns=1") {
		t.Fatalf("expected relevant ## section to be kept after pruning, got sources=%v text=%q", p2.Sources, p2.Text)
	}
	if strings.Contains(p2.Text, "无关背景描述填充内容") {
		t.Fatalf("expected irrelevant oversized ## sections to be pruned out")
	}
	if p2.Tokens > p2.Budget {
		t.Fatalf("pruned packet exceeded budget: tokens=%d budget=%d", p2.Tokens, p2.Budget)
	}
}

func TestPrepareMemoryVersionsOnlyTracksDeliveredSources(t *testing.T) {
	_, sp := newTestServerEnv(t)
	// Seed two docs: current/current and decisions/sqlite-rw.
	for i, d := range []struct {
		layer, slug, content string
	}{
		{"current", "current", "系统处于日常运行状态"},
		{"decisions", "sqlite-rw", "SQLite 读写分离采用只读连接池 MaxOpenConns=4"},
	} {
		if _, err := sp.db.Exec(`INSERT INTO project_memory_docs(project_id,layer,slug,content,rev,content_hash) VALUES('proj',?,?,?,1,'h1')`,
			d.layer, d.slug, d.content); err != nil {
			t.Fatal(err)
		}
		if _, err := sp.db.Exec(`INSERT INTO project_memory_revisions(rev_id,project_id,layer,slug,base_rev,new_rev,before_hash,after_hash,before_content,after_content,author,reviewer,source_task_id,source_attempt_id,reason,created_at) VALUES(?,'proj',?,?,0,1,'','h1','',?,'test','test','t0','a0','seed',1)`,
			fmt.Sprintf("rev-%d", i), d.layer, d.slug, d.content); err != nil {
			t.Fatal(err)
		}
	}

	// Turn 1: query does NOT match sqlite-rw -> only current/current is injected.
	d1 := memoryDelivery{
		key:     "router/p1/s1/t1",
		session: "router/p1/s1",
		first:   true,
		ContextRequest: ContextRequest{
			Router:  true,
			Binding: ProjectBinding{ProjectID: "proj"},
			Query:   "查看天气预报",
		},
	}
	p1, err := sp.prepareMemory(d1)
	if err != nil {
		t.Fatalf("prepareMemory turn 1: %v", err)
	}
	if len(p1.Sources) != 1 || p1.Sources[0].Slug != "current" {
		t.Fatalf("turn 1 expected only current injected, got %+v", p1.Sources)
	}
	if err := sp.acknowledgeMemory(d1.key, ""); err != nil {
		t.Fatalf("ack turn 1: %v", err)
	}

	// Turn 2: query DOES match sqlite-rw -> must NOT be permanently omitted!
	d2 := memoryDelivery{
		key:     "router/p1/s1/t2",
		session: "router/p1/s1",
		first:   false,
		ContextRequest: ContextRequest{
			Router:  true,
			Binding: ProjectBinding{ProjectID: "proj"},
			Query:   "SQLite 读写分离连接池配置",
		},
	}
	p2, err := sp.prepareMemory(d2)
	if err != nil {
		t.Fatalf("prepareMemory turn 2: %v", err)
	}
	if len(p2.Sources) != 1 || p2.Sources[0].Slug != "sqlite-rw" {
		t.Fatalf("turn 2 expected sqlite-rw to be injected (not permanently omitted), got %+v", p2.Sources)
	}
	if !strings.Contains(p2.Text, "MaxOpenConns=4") {
		t.Fatalf("turn 2 missing sqlite-rw content: %q", p2.Text)
	}
}

func TestBuildContextPrunesDecisionsSections(t *testing.T) {
	doc := func(layer, slug, content string) ProjectMemoryDoc {
		return ProjectMemoryDoc{ProjectMemoryKey: ProjectMemoryKey{"proj", layer, slug}, Content: content, Rev: 1}
	}
	bigFiller := strings.Repeat("无关历史架构决策背景填充内容用于撑大预算。", 300)
	decisionsDoc := strings.Join([]string{
		"# 架构决策记录",
		"## 旧版部署方案\n" + bigFiller,
		"## 离线队列断连防抖\n采用 5 秒断连防抖与 60 秒孤儿任务自动恢复机制。",
		"## 其他无关决策\n" + bigFiller,
	}, "\n\n")

	p := BuildContext(ContextRequest{
		Binding:   ProjectBinding{ProjectID: "proj"},
		Documents: []ProjectMemoryDoc{doc("decisions", "arch-decisions", decisionsDoc)},
		Brief:     "排查队列问题",
		Query:     "离线队列断连防抖与孤儿恢复",
	})
	if len(p.Sources) != 1 || p.Sources[0].Layer != "decisions" {
		t.Fatalf("expected decisions doc to be pruned and injected, got sources=%+v reasons=%v", p.Sources, p.Reasons)
	}
	if !strings.Contains(p.Text, "5 秒断连防抖") {
		t.Fatalf("expected relevant decisions ## section to be kept, got text=%q", p.Text)
	}
	if strings.Contains(p.Text, "无关历史架构决策背景填充内容") {
		t.Fatalf("expected irrelevant oversized decisions ## sections to be pruned out")
	}
	if p.Tokens > p.Budget {
		t.Fatalf("pruned decisions packet exceeded budget: tokens=%d budget=%d", p.Tokens, p.Budget)
	}
}

func TestBatchMemoryQueryConcatenatesAndTruncates(t *testing.T) {
	_, sp := newTestServerEnv(t)
	list := []*Trigger{
		{ID: "t1", Text: "你好，看下状态"},
		{ID: "t2", Text: "   "},
		{ID: "t3", Text: "排查 SQLite 读写分离连接池问题"},
		{ID: "t4", Text: "跨机发布前先核验节点版本"},
	}
	d, err := sp.memoryDelivery(routerName, "p1", "s1", list, Worker{}, true, "")
	if err != nil {
		t.Fatalf("memoryDelivery: %v", err)
	}
	if !strings.Contains(d.Query, "你好，看下状态") || !strings.Contains(d.Query, "SQLite 读写分离连接池") || !strings.Contains(d.Query, "核验节点版本") {
		t.Fatalf("expected all non-empty triggers in d.Query, got %q", d.Query)
	}

	// Verify later triggers in a batch still recall relevant project memory.
	p := BuildContext(ContextRequest{
		Router:  true,
		Binding: ProjectBinding{ProjectID: "proj"},
		Documents: []ProjectMemoryDoc{
			{ProjectMemoryKey: ProjectMemoryKey{"proj", "decisions", "sqlite-rw"}, Content: "SQLite 读写分离采用只读连接池 MaxOpenConns=4", Rev: 1},
		},
		Query: d.Query,
	})
	if len(p.Sources) != 1 || p.Sources[0].Slug != "sqlite-rw" {
		t.Fatalf("expected later trigger in batch to recall sqlite-rw, got %+v", p.Sources)
	}

	// Verify rune cap (maxBatchQueryRunes = 2000).
	longList := []*Trigger{
		{ID: "a", Text: strings.Repeat("甲", 1200)},
		{ID: "b", Text: strings.Repeat("乙", 1200)},
	}
	q := batchMemoryQuery(longList)
	if !utf8.ValidString(q) {
		t.Fatalf("truncated query is not valid UTF-8")
	}
	if got := utf8.RuneCountInString(q); got != maxBatchQueryRunes {
		t.Fatalf("rune count = %d, want %d", got, maxBatchQueryRunes)
	}
	if !strings.Contains(q, "甲") || !strings.Contains(q, "乙") {
		t.Fatalf("expected truncated query to include both first and second trigger portions")
	}
}

func TestOpenDBWithLegacyPitfallsTableStartsCleanly(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-herd.db")
	rawDB, err := openObservedSQLite(sqliteURI(dbPath, "_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
CREATE TABLE pitfalls (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL DEFAULT '',
	scene TEXT NOT NULL,
	avoid TEXT NOT NULL,
	want TEXT NOT NULL,
	recall_terms TEXT NOT NULL DEFAULT '',
	hits INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
INSERT INTO pitfalls(id,project_id,scene,avoid,want,recall_terms,hits,enabled,created_at,updated_at)
VALUES('pf-legacy','proj','部署发布前','直接重启服务','先预装二进制并核验版本','部署 发布 重启',5,1,'2026-01-01T00:00:00Z','2026-01-10T00:00:00Z');
`)
	rawDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB with legacy pitfalls table failed: %v", err)
	}
	defer db.Close()

	// Seed a legacy context_packets row containing the retired pitfall_ids field.
	if _, err := db.Exec(`INSERT INTO context_packets(packet_key,session_key,project_id,first_turn,packet,versions,delivered_at)
		VALUES('legacy-pkt','router/p1/s1','proj',1,'{"Text":"ok","pitfall_ids":["pf-legacy"],"Match":"exact"}','{}',1)`); err != nil {
		t.Fatal(err)
	}

	sp := &Super{db: db}
	for _, tc := range []struct {
		name   string
		router bool
	}{
		{"router", true},
		{"worker", false},
	} {
		pkt, err := sp.prepareMemory(memoryDelivery{
			key:     "no-pitfall-" + tc.name,
			session: tc.name + "/s1",
			first:   true,
			ContextRequest: ContextRequest{
				Router:  tc.router,
				Binding: ProjectBinding{ProjectID: "proj"},
				Brief:   "部署发布重启服务检查",
				Query:   "部署发布重启服务检查",
			},
		})
		if err != nil {
			t.Fatalf("%s prepareMemory: %v", tc.name, err)
		}
		if strings.Contains(pkt.Text, "避坑提醒") || strings.Contains(pkt.Text, "先预装二进制并核验版本") {
			t.Fatalf("%s unexpectedly injected legacy pitfall: %q", tc.name, pkt.Text)
		}
	}

	// Reading back the legacy packet key with pitfall_ids JSON must also succeed.
	legacyPkt, err := sp.prepareMemory(memoryDelivery{
		key:     "legacy-pkt",
		session: "router/p1/s1",
		first:   true,
		ContextRequest: ContextRequest{
			Router:  true,
			Binding: ProjectBinding{ProjectID: "proj"},
		},
	})
	if err != nil {
		t.Fatalf("prepareMemory reading legacy pitfall_ids packet failed: %v", err)
	}
	if legacyPkt.Text != "ok" {
		t.Fatalf("legacy packet text = %q, want %q", legacyPkt.Text, "ok")
	}
}

func TestBuildContext3000TokenMemoryBudgetAndProposeGuidance(t *testing.T) {
	if workerMemoryBudget != 3000 || routerContextBudget != 3000 {
		t.Fatalf("budgets = (worker=%d, router=%d), want (3000, 3000)", workerMemoryBudget, routerContextBudget)
	}
	content := strings.Repeat("约", 1300) // 2600 tokens, exceeds both old 1400 worker and 2400 router caps
	doc := ProjectMemoryDoc{
		ProjectMemoryKey: ProjectMemoryKey{ProjectID: "proj", Layer: "current", Slug: "current"},
		Content:          content,
		Rev:              1,
	}

	// Worker first packet includes full 2600-token doc and tightened propose guidance.
	pw := BuildContext(ContextRequest{
		Binding:   ProjectBinding{ProjectID: "proj"},
		Documents: []ProjectMemoryDoc{doc},
		Brief:     "implement change",
		AttemptID: "att-99",
	})
	if len(pw.Sources) != 1 || len(pw.Partial) != 0 || len(pw.Reasons) != 0 {
		t.Fatalf("worker packet truncated or flagged: sources=%d partial=%v reasons=%v", len(pw.Sources), pw.Partial, pw.Reasons)
	}
	if !strings.Contains(pw.Text, content) || pw.Tokens > pw.Budget {
		t.Fatalf("worker packet missing full content or over budget: tokens=%d budget=%d", pw.Tokens, pw.Budget)
	}
	for _, want := range []string{
		"ONLY for project-wide, cross-session architectural hard constraints or recurring pitfalls",
		"never single-change changelogs, local UI details, or one-off test commands",
		"collie project-memory propose --project-id proj --attempt-id att-99",
	} {
		if !strings.Contains(pw.Text, want) {
			t.Fatalf("worker packet missing %q", want)
		}
	}

	// Router packet also includes full 2600-token doc and omits worker propose line.
	pr := BuildContext(ContextRequest{
		Router:    true,
		Binding:   ProjectBinding{ProjectID: "proj"},
		Documents: []ProjectMemoryDoc{doc},
		AttemptID: "att-99",
	})
	if len(pr.Sources) != 1 || len(pr.Partial) != 0 || len(pr.Reasons) != 0 {
		t.Fatalf("router packet truncated or flagged: sources=%d partial=%v reasons=%v", len(pr.Sources), pr.Partial, pr.Reasons)
	}
	if !strings.Contains(pr.Text, content) || pr.Tokens > pr.Budget {
		t.Fatalf("router packet missing full content or over budget: tokens=%d budget=%d", pr.Tokens, pr.Budget)
	}
	if strings.Contains(pr.Text, "collie project-memory propose") {
		t.Fatalf("router packet should not emit worker propose line: %q", pr.Text)
	}

	// Review worker packet also omits worker propose line.
	prev := BuildContext(ContextRequest{
		Binding:        ProjectBinding{ProjectID: "proj"},
		Documents:      []ProjectMemoryDoc{{ProjectMemoryKey: ProjectMemoryKey{ProjectID: "proj", Layer: "conventions", Slug: "rules"}, Content: "keep wal", Rev: 1}},
		Brief:          "review task",
		AttemptID:      "att-rev",
		ReviewOfTaskID: "task-1",
	})
	if strings.Contains(prev.Text, "collie project-memory propose") {
		t.Fatalf("review worker packet should not emit worker propose line: %q", prev.Text)
	}
}

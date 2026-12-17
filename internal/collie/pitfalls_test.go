package collie

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPitfallsCRUDAndCLI(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)

	// Add global and project-scoped pitfalls via Super methods.
	g, err := f.sp.AddPitfall(Pitfall{
		Scene:       "GitHub SSH 代理",
		Avoid:       "不要用 nc 走代理",
		Want:        "用 socat 走 127.0.0.1:18793",
		RecallTerms: "github ssh proxy socat",
	})
	if err != nil {
		t.Fatalf("add global pitfall: %v", err)
	}
	p, err := f.sp.AddPitfall(Pitfall{
		ProjectID:   "project",
		Scene:       "SQLite 锁冲突",
		Avoid:       "不要在持有 sp.mu 时做 DB IO",
		Want:        "先释放 sp.mu 再查询 SQLite",
		RecallTerms: "sqlite lock mutex",
	})
	if err != nil {
		t.Fatalf("add project pitfall: %v", err)
	}
	other, err := f.sp.AddPitfall(Pitfall{
		ProjectID: "other",
		Scene:     "Other project rule",
		Avoid:     "avoid x",
		Want:      "want y",
	})
	if err != nil {
		t.Fatalf("add other pitfall: %v", err)
	}

	// List for "project" includes global + project, excludes "other".
	list, err := f.sp.ListPitfalls("project", false)
	if err != nil {
		t.Fatalf("list project pitfalls: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 pitfalls for project, got %d: %+v", len(list), list)
	}
	for _, it := range list {
		if it.ID == other.ID {
			t.Fatalf("unexpected other-project pitfall in project list: %+v", it)
		}
	}

	// Disable one row directly and verify --all vs default.
	if _, err := f.sp.db.Exec("UPDATE pitfalls SET enabled=0 WHERE id=?", g.ID); err != nil {
		t.Fatal(err)
	}
	active, err := f.sp.ListPitfalls("project", false)
	if err != nil || len(active) != 1 || active[0].ID != p.ID {
		t.Fatalf("expected only enabled project pitfall, got %+v err=%v", active, err)
	}
	allItems, err := f.sp.ListPitfalls("project", true)
	if err != nil || len(allItems) != 2 {
		t.Fatalf("expected 2 pitfalls with includeAll, got %+v err=%v", allItems, err)
	}

	// Delete via Super and verify 404 on second delete.
	if err := f.sp.DeletePitfall(other.ID); err != nil {
		t.Fatalf("delete pitfall: %v", err)
	}
	if err := f.sp.DeletePitfall(other.ID); err == nil {
		t.Fatal("expected error deleting non-existent pitfall")
	}

	// CLI & HTTP API end-to-end.
	home := t.TempDir()
	t.Setenv("COLLIE_HOME", home)
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	rawCfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "fixture"})
	if err := os.WriteFile(filepath.Join(home, "node.json"), rawCfg, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cliPitfall([]string{"add", "--project-id", "project", "--scene", "部署二进制", "--avoid", "直接 cp 覆盖运行中文件", "--want", "写 .new 后 mv -f 原子替换", "--terms", "deploy atomic"}); err != nil {
		t.Fatalf("cli pitfall add: %v", err)
	}
	if err := cliPitfall([]string{"list", "--project-id", "project", "--all"}); err != nil {
		t.Fatalf("cli pitfall list: %v", err)
	}
	items, err := f.sp.ListPitfalls("project", false)
	if err != nil || len(items) != 2 {
		t.Fatalf("expected 2 enabled pitfalls after CLI add, got %+v err=%v", items, err)
	}
	if err := cliPitfall([]string{"rm", p.ID}); err != nil {
		t.Fatalf("cli pitfall rm: %v", err)
	}
	items, err = f.sp.ListPitfalls("project", false)
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 enabled pitfall after CLI rm, got %+v err=%v", items, err)
	}
}

func TestPitfallsEvictionAt200Cap(t *testing.T) {
	sp := testProjectMemory(t)

	// Insert 200 pitfalls with deterministic timestamps so ordering is unambiguous:
	// - pf-000: stale noisy entry with high hits (77) and oldest last_hit_at -> must be evicted first!
	// - pf-001: old entry that WAS recently hit -> must survive!
	// - pf-002: oldest never-hit entry -> evicted second!
	for i := 0; i < maxPitfallsCount; i++ {
		id := fmt.Sprintf("pf-%03d", i)
		ts := fmt.Sprintf("2026-01-01T00:%02d:%02dZ", i/60, i%60)
		hits := 0
		lastHitAt := ""
		switch i {
		case 0:
			hits = 77
			lastHitAt = "2026-01-01T00:00:00Z"
		case 1:
			hits = 3
			lastHitAt = "2026-02-01T00:00:00Z"
		}
		_, err := sp.db.Exec(`INSERT INTO pitfalls(id,project_id,scene,avoid,want,recall_terms,hits,last_hit_at,enabled,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,1,?,?)`,
			id, "", fmt.Sprintf("scene %d", i), "avoid", "want", "", hits, lastHitAt, ts, ts)
		if err != nil {
			t.Fatal(err)
		}
	}

	added1, err := sp.AddPitfall(Pitfall{
		Scene: "brand new pitfall 1",
		Avoid: "old mistake",
		Want:  "new habit",
	})
	if err != nil {
		t.Fatalf("add 201st pitfall: %v", err)
	}
	added2, err := sp.AddPitfall(Pitfall{
		Scene: "brand new pitfall 2",
		Avoid: "old mistake 2",
		Want:  "new habit 2",
	})
	if err != nil {
		t.Fatalf("add 202nd pitfall: %v", err)
	}

	var count int
	if err := sp.db.QueryRow("SELECT COUNT(*) FROM pitfalls").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != maxPitfallsCount {
		t.Fatalf("count = %d, want %d", count, maxPitfallsCount)
	}

	exists := func(id string) bool {
		var n int
		if err := sp.db.QueryRow("SELECT COUNT(*) FROM pitfalls WHERE id=?", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if exists("pf-000") {
		t.Fatal("expected stale high-hit noisy pitfall pf-000 to be evicted (no hits-immortality)")
	}
	if !exists("pf-001") {
		t.Fatal("expected recently-hit pitfall pf-001 to survive eviction")
	}
	if exists("pf-002") {
		t.Fatal("expected oldest cold pitfall pf-002 to be evicted second")
	}
	if !exists(added1.ID) || !exists(added2.ID) {
		t.Fatalf("expected newly added pitfalls %s and %s to survive", added1.ID, added2.ID)
	}
}

func TestPitfallsRecallTop3InBuildContextAndHitsUpdate(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)

	// Seed 4 matching pitfalls (Han bigram + English) and 1 unrelated pitfall.
	p1 := ledgerOK[Pitfall](t)(f.sp.AddPitfall(Pitfall{
		ProjectID:   "project",
		Scene:       "SQLite 事务死锁排查",
		Avoid:       "不要持锁做数据库查询",
		Want:        "先解锁再查库",
		RecallTerms: "sqlite deadlock 事务",
	}))
	p2 := ledgerOK[Pitfall](t)(f.sp.AddPitfall(Pitfall{
		ProjectID:   "",
		Scene:       "数据库迁移幂等性",
		Avoid:       "不要假设表列已存在",
		Want:        "先检查 pragma table_info",
		RecallTerms: "sqlite migration 迁移",
	}))
	p3 := ledgerOK[Pitfall](t)(f.sp.AddPitfall(Pitfall{
		ProjectID:   "project",
		Scene:       "SQLite 写入性能",
		Avoid:       "不要循环单条提交",
		Want:        "合并到单事务提交",
		RecallTerms: "sqlite",
	}))
	p4 := ledgerOK[Pitfall](t)(f.sp.AddPitfall(Pitfall{
		ProjectID:   "",
		Scene:       "事务日志",
		Avoid:       "忽略错误",
		Want:        "记录错误",
		RecallTerms: "",
	}))
	unrelated := ledgerOK[Pitfall](t)(f.sp.AddPitfall(Pitfall{
		ProjectID:   "project",
		Scene:       "前端配色规范",
		Avoid:       "高饱和红绿灯",
		Want:        "Alpine Slate 低饱和",
		RecallTerms: "css ui color",
	}))

	// Deliver context with Chinese + English query -> should recall Top-3 only and increment their hits.
	d := memoryDelivery{
		key:     "pitfall-recall-1",
		session: "worker/att-1",
		first:   true,
		ContextRequest: ContextRequest{
			Binding: ProjectBinding{ProjectID: "project"},
			Brief:   "Fix SQLite 事务死锁 and 数据库迁移",
			Query:   "SQLite 事务死锁 数据库迁移",
		},
	}
	pkt := ledgerOK[ContextPacket](t)(f.sp.prepareMemory(d))
	if !strings.Contains(pkt.Text, "## 避坑提醒") {
		t.Fatalf("expected ## 避坑提醒 section in context packet, got:\n%s", pkt.Text)
	}
	if len(pkt.PitfallIDs) != 3 {
		t.Fatalf("expected Top-3 pitfalls, got %d: %v\ntext:\n%s", len(pkt.PitfallIDs), pkt.PitfallIDs, pkt.Text)
	}
	if strings.Contains(pkt.Text, unrelated.Scene) {
		t.Fatalf("unrelated pitfall should not be recalled:\n%s", pkt.Text)
	}
	// p1 has highest score (sqlite + 事务 + 死锁 + project-scoped), should be #1.
	if pkt.PitfallIDs[0] != p1.ID {
		t.Fatalf("expected top pitfall %s, got %v (p2=%s p3=%s p4=%s)", p1.ID, pkt.PitfallIDs, p2.ID, p3.ID, p4.ID)
	}
	if pkt.AddedTokens > workerMemoryBudget {
		t.Fatalf("added tokens %d exceeded workerMemoryBudget %d", pkt.AddedTokens, workerMemoryBudget)
	}

	// Verify hits incremented in SQLite for recalled pitfalls only.
	hitsOf := func(id string) int64 {
		var h int64
		if err := f.sp.db.QueryRow("SELECT hits FROM pitfalls WHERE id=?", id).Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	for _, id := range pkt.PitfallIDs {
		if got := hitsOf(id); got != 1 {
			t.Fatalf("pitfall %s hits = %d, want 1", id, got)
		}
	}
	if got := hitsOf(unrelated.ID); got != 0 {
		t.Fatalf("unrelated pitfall hits = %d, want 0", got)
	}

	// Verify Dream prompt includes pitfall add and rm audit guidance.
	if !strings.Contains(dreamPrompt, "pitfall add") || !strings.Contains(dreamPrompt, "pitfall rm") {
		t.Fatal("dreamPrompt missing pitfall add/rm guidance")
	}
}

func TestPitfallsScoreThresholdAndExactRecallTerms(t *testing.T) {
	nodePitfall := Pitfall{
		ID:          "pf-node-live",
		Scene:       "汇报节点在线状态或安排跨机发布前",
		Avoid:       "沿用旧备忘或数小时前的记忆断言节点离线",
		Want:        "先运行 collie list 实时核验节点在线状态与版本后再下结论",
		RecallTerms: "节点 状态 版本, collie list, 跨机发布",
		Enabled:     true,
	}

	// Single Han 2-gram collisions must NOT trigger false recall.
	for _, q := range []string{
		"帮我看下当前版本是多少",
		"检查一下任务状态",
		"这个节点叫什么",
		"顺手核验下配置",
	} {
		got := selectTopPitfalls([]Pitfall{nodePitfall}, q, 3)
		if len(got) != 0 {
			t.Fatalf("query %q falsely recalled pitfall on single bigram collision: %+v", q, got)
		}
	}

	// >=2 distinct terms recall normally.
	for _, q := range []string{
		"汇报节点在线状态",
		"先检查节点和版本",
	} {
		got := selectTopPitfalls([]Pitfall{nodePitfall}, q, 3)
		if len(got) != 1 || got[0].ID != nodePitfall.ID {
			t.Fatalf("query %q failed to recall pitfall with >=2 terms: %+v", q, got)
		}
	}

	// Explicit exact phrase in recall_terms recalls normally.
	for _, q := range []string{
		"请先运行 collie list 看看",
		"准备做一次跨机发布",
	} {
		got := selectTopPitfalls([]Pitfall{nodePitfall}, q, 3)
		if len(got) != 1 || got[0].ID != nodePitfall.ID {
			t.Fatalf("query %q failed exact recall_terms match: %+v", q, got)
		}
	}

	// Bare 2-char Han word in comma-separated recall_terms must still not bypass the 2-term threshold.
	broadTerms := Pitfall{
		ID:          "pf-broad",
		Scene:       "发布检查清单",
		Avoid:       "漏查",
		Want:        "全查",
		RecallTerms: "版本, 状态",
		Enabled:     true,
	}
	if got := selectTopPitfalls([]Pitfall{broadTerms}, "看下版本", 3); len(got) != 0 {
		t.Fatalf("bare 2-char Han recall_term should not bypass 2-term threshold: %+v", got)
	}

	// Single-term entry (min(2, len(entryTerms)) == 1) still recalls on its 1 term.
	tiny := Pitfall{
		ID:      "pf-tiny",
		Scene:   "socat",
		Avoid:   "socat",
		Want:    "socat",
		Enabled: true,
	}
	if got := selectTopPitfalls([]Pitfall{tiny}, "用 socat 转发", 3); len(got) != 1 || got[0].ID != tiny.ID {
		t.Fatalf("single-term entry failed recall: %+v", got)
	}
}

func TestPitfallsLegacyMigrationAddsLastHitAt(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	rawDB, err := openObservedSQLite(sqliteURI(dbPath, "_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatal(err)
	}
	// Create a legacy pitfalls table WITHOUT last_hit_at column.
	_, err = rawDB.Exec(`CREATE TABLE pitfalls (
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
	)`)
	if err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`INSERT INTO pitfalls(id,project_id,scene,avoid,want,recall_terms,hits,enabled,created_at,updated_at) VALUES
		('pf-hit','','s1','a1','w1','',12,1,'2026-01-01T00:00:00Z','2026-01-10T00:00:00Z'),
		('pf-cold','','s2','a2','w2','',0,1,'2026-01-02T00:00:00Z','2026-01-02T00:00:00Z')`)
	rawDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Re-open with openDB to run automatic migration.
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB legacy migration: %v", err)
	}
	defer db.Close()

	sp := &Super{db: db}
	items, err := sp.ListPitfalls("", true)
	if err != nil {
		t.Fatalf("ListPitfalls after migration: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 migrated pitfalls, got %d", len(items))
	}
	byID := map[string]Pitfall{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if byID["pf-hit"].LastHitAt != "2026-01-10T00:00:00Z" {
		t.Fatalf("expected pf-hit last_hit_at backfilled to updated_at, got %q", byID["pf-hit"].LastHitAt)
	}
	if byID["pf-cold"].LastHitAt != "" {
		t.Fatalf("expected pf-cold last_hit_at empty, got %q", byID["pf-cold"].LastHitAt)
	}

	// Recording a hit updates last_hit_at without overwriting updated_at.
	sp.RecordPitfallHits([]string{"pf-cold"})
	items, err = sp.ListPitfalls("", true)
	if err != nil {
		t.Fatalf("ListPitfalls after hit: %v", err)
	}
	for _, it := range items {
		if it.ID == "pf-cold" {
			if it.Hits != 1 || it.LastHitAt == "" {
				t.Fatalf("expected pf-cold hits=1 and non-empty last_hit_at, got %+v", it)
			}
			if it.UpdatedAt != "2026-01-02T00:00:00Z" {
				t.Fatalf("expected pf-cold updated_at preserved, got %q", it.UpdatedAt)
			}
		}
	}
}

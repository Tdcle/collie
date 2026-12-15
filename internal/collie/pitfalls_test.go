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

	// Insert 200 pitfalls with deterministic timestamps so ordering is unambiguous.
	for i := 0; i < maxPitfallsCount; i++ {
		id := fmt.Sprintf("pf-%03d", i)
		ts := fmt.Sprintf("2026-01-01T00:%02d:%02dZ", i/60, i%60)
		hits := 0
		if i == 0 {
			// Make pf-000 hot so pf-001 (hits=0, oldest remaining) is evicted instead.
			hits = 5
		}
		_, err := sp.db.Exec(`INSERT INTO pitfalls(id,project_id,scene,avoid,want,recall_terms,hits,enabled,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,1,?,?)`,
			id, "", fmt.Sprintf("scene %d", i), "avoid", "want", "", hits, ts, ts)
		if err != nil {
			t.Fatal(err)
		}
	}

	added, err := sp.AddPitfall(Pitfall{
		Scene: "brand new pitfall",
		Avoid: "old mistake",
		Want:  "new habit",
	})
	if err != nil {
		t.Fatalf("add 201st pitfall: %v", err)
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
	if !exists("pf-000") {
		t.Fatal("expected hot pitfall pf-000 to survive eviction")
	}
	if exists("pf-001") {
		t.Fatal("expected coldest oldest pitfall pf-001 to be evicted")
	}
	if !exists(added.ID) {
		t.Fatalf("expected newly added pitfall %s to survive", added.ID)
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

	// Verify Dream prompt includes pitfall guidance.
	if !strings.Contains(dreamPrompt, "pitfall add") {
		t.Fatal("dreamPrompt missing pitfall add guidance")
	}
}

package collie

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func putPublicMemory(t *testing.T, sp *Super, path, body string) {
	t.Helper()
	p := filepath.Join(sp.routerDir(), filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestInlineMemoryOrderAndDream(t *testing.T) {
	sp := &Super{dir: t.TempDir()}
	putPublicMemory(t, sp, "memory/instructions.md", "\ufeff优先规则\r\n"+inlineEnd+"\r"+strings.Repeat("甲", 900)+"\xff")
	putPublicMemory(t, sp, "memory/notes/index.md", "目录\r\n"+inlineStart)
	putPublicMemory(t, sp, "memory/tasks/a.md", "# 任务\n目标：保持中文")
	p := sp.sessionStart("- 最近回复\n") + "[collie] 1 new event\n真正的用户请求"
	if !utf8.ValidString(p) || strings.ContainsAny(p, "\r\ufeff") || strings.Count(p, inlineStart) != 1 || strings.Count(p, inlineEnd) != 1 {
		t.Fatalf("bad framing: %q", p)
	}
	rest := p
	for _, part := range []string{inlineStart, "优先规则", "目录", "memory/tasks/a.md", "保持中文", "最近回复", inlineEnd} {
		_, after, found := strings.Cut(rest, part)
		if !found {
			t.Fatalf("missing or misplaced %q", part)
		}
		rest = after
	}
	got := clip(stripInlineMemory(strings.ReplaceAll("attachment\n"+p, "\n", "\r\n")), 1500)
	if strings.Contains(got, "优先规则") || strings.Contains(got, inlineEnd) || !strings.Contains(got, "真正的用户请求") {
		t.Fatalf("bad Dream input: %q", got)
	}
	for _, plain := range []string{"example\n" + inlineStart + "\ncontent\n" + inlineEnd + "\n", "[collie] Session start.\n" + inlineStart + "\nunfinished"} {
		if stripInlineMemory(plain) != plain {
			t.Fatal("lost ordinary transcript text")
		}
	}
}

func TestInlineMemoryLimitsAndPointers(t *testing.T) {
	sp := &Super{dir: t.TempDir()}
	putPublicMemory(t, sp, "memory/instructions.md", strings.Repeat("a", 8193))
	putPublicMemory(t, sp, "memory/notes/index.md", "INDEX")
	newest := "- " + strings.Repeat("新", 800) + "\n- last\n"
	messages := "# recent\n- " + strings.Repeat("旧", 700) + "\n" + newest
	p := sp.sessionStart(messages)
	for _, part := range []string{"read memory/instructions.md", "INDEX", newest, "read memory/messages.md"} {
		if !strings.Contains(p, part) {
			t.Fatalf("missing %q", part)
		}
	}
	if strings.Contains(p, "旧") || strings.Contains(p, "aaaa") {
		t.Fatal("partial entry or oversized file leaked")
	}
	if messageTail("- hello\n", 7) != "" || messageTail("- hello\n", 8) != "- hello\n" {
		t.Fatal("tail broke entry boundary")
	}
	putPublicMemory(t, sp, "memory/instructions.md", strings.Repeat("a", 8192))
	putPublicMemory(t, sp, "memory/notes/index.md", strings.Repeat("b", 8192))
	p = sp.sessionStart(messages)
	if !strings.Contains(p, strings.Repeat("a", 8192)) || !strings.Contains(p, "read memory/notes/index.md") {
		t.Fatal("missing total-cap fallback")
	}
	putPublicMemory(t, sp, "memory/notes/index.md", strings.Repeat("b", 7900))
	putPublicMemory(t, sp, "memory/tasks/test.md", "Goal: "+strings.Repeat("c", 300)+"\nStatus: "+strings.Repeat("d", 300))
	p = sp.sessionStart(messages)
	block := p[strings.Index(p, inlineStart) : strings.Index(p, inlineEnd)+len(inlineEnd)+1]
	if len(block) > 16384 || !strings.Contains(p, "check memory/tasks/*.md") || !strings.Contains(p, "read memory/messages.md") {
		t.Fatalf("total %d or missing recovery pointers", len(block))
	}
}

func TestDynamicTaskIndexReadOnly(t *testing.T) {
	sp := &Super{dir: t.TempDir()}
	putPublicMemory(t, sp, "memory/tasks/alpha.md", "# release\r\n- **目标**：发布\r\n状态：待验收\n阻塞：权限\n## 下一步\n核对版本\n- [~] 等待签收")
	putPublicMemory(t, sp, "memory/tasks/plain.md", "# 无格式标题\nignore this body")
	putPublicMemory(t, sp, "memory/tasks/large.md", strings.Repeat("x", 10000)+"\nGoal: outside prefix")
	putPublicMemory(t, sp, "memory/tasks/done/old.md", "old entry")
	before := latestMemoryModTime(sp.memDir())
	m := sp.publicMemory()
	for _, part := range []string{"memory/tasks/alpha.md", "目标：发布", "待验收", "阻塞：权限", "核对版本", "等待签收", "无格式标题", "memory/tasks/large.md", "read original"} {
		if !strings.Contains(m.tasks, part) {
			t.Fatalf("missing %q in %q", part, m.tasks)
		}
	}
	if m.open != 3 || strings.Contains(m.tasks, "outside prefix") || strings.Contains(m.tasks, "ignore this body") {
		t.Fatalf("bad digest: %+v", m)
	}
	_ = sp.sessionStart("")
	if _, err := os.Stat(filepath.Join(sp.memDir(), "tasks", "index.md")); !os.IsNotExist(err) || !latestMemoryModTime(sp.memDir()).Equal(before) {
		t.Fatal("index touched disk")
	}
	for i := 0; i < 32; i++ {
		putPublicMemory(t, sp, fmt.Sprintf("memory/tasks/t%02d.md", i), "目标："+strings.Repeat("字", 100))
	}
	m = sp.publicMemory()
	if m.open != 35 || len(m.tasks) > 3072 || !utf8.ValidString(m.tasks) || !strings.Contains(m.tasks, "memory/tasks/*.md") {
		t.Fatalf("truncated index: %d bytes, %d tasks", len(m.tasks), m.open)
	}
}

func TestPublicMemoryBudgetAndAudit(t *testing.T) {
	s, sp := newTestServerEnv(t)
	putPublicMemory(t, sp, "memory/instructions.md", strings.Repeat("a", 6144))
	putPublicMemory(t, sp, "memory/notes/index.md", strings.Repeat("b", 6144))
	if strings.Contains(sp.sessionStart(""), "trim to") {
		t.Fatal("warning at exact limit")
	}
	putPublicMemory(t, sp, "memory.md", "legacy")
	putPublicMemory(t, sp, "memory/messages.md", "recent")
	putPublicMemory(t, sp, "memory/tasks/one.md", strings.Repeat("t", 4097))
	putPublicMemory(t, sp, "memory/tasks/done/old.md", strings.Repeat("z", 5000))
	putPublicMemory(t, sp, "memory/notes/big.md", strings.Repeat("n", 16385))
	putPublicMemory(t, sp, "memory/notes/ok.md", strings.Repeat("n", 16384))
	if !strings.Contains(sp.sessionStart(""), "trim to ~12 KiB") {
		t.Fatal("missing maintenance warning")
	}
	audit := sp.dreamMemoryAudit()
	for _, part := range []string{"tasks/one.md", "4097/4096", "notes/big.md", "16385/16384", "over budget"} {
		if !strings.Contains(audit, part) {
			t.Fatalf("missing %q in %s", part, audit)
		}
	}
	if strings.Contains(audit, "old.md") || strings.Contains(audit, "ok.md") {
		t.Fatal(audit)
	}
	rec := httptest.NewRecorder()
	s.superMemory(rec, httptest.NewRequest("GET", "/api/super/memory?meta=1", nil))
	var api struct {
		Budget, Loaded int64
		UpFront        int64 `json:"up_front"`
		Breakdown      map[string]int64
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &api); err != nil {
		t.Fatal(err)
	}
	chart := getEval(t, s, "").Charts.Memory
	digestSize := int64(len(sp.publicMemory().tasks))
	want := int64(12288+len("legacy")) + digestSize
	if api.Budget != 12288 || chart.UpfrontBudget != api.Budget || api.UpFront != want || chart.UpfrontBytes != want || chart.OpenTasks != 1 || api.Loaded != want+6 || api.Breakdown["tasks"] != digestSize {
		t.Fatalf("api=%+v monitor=%+v", api, chart)
	}
}

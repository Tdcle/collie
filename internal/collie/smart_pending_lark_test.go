package collie

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSmartPendingRulesAndDismissAll(t *testing.T) {
	t.Parallel()
	_, sp, _ := newMockHerdrEnv(t, nil)

	// Rule 1: Quoted reply closes referenced --opt card as picked (matching option) or custom.
	eOpt1, _ := sp.Reply(mainThread, "选择部署环境？", "", []string{"预发环境", "生产环境"}, false)
	eCheck1, _ := sp.Reply(mainThread, "请审阅迁移报告", "", nil, true)

	sp.mu.Lock()
	u1 := sp.addEntryReLocked("user", mainThread, "生产环境", "", "", &Quote{Entry: eOpt1.ID, Who: "Collie", Text: eOpt1.Text})
	changed := sp.resolvePendingOnUserMessageLocked(u1)
	if len(changed) != 1 || changed[0] != eOpt1.ID {
		sp.mu.Unlock()
		t.Fatalf("Rule 1 expected eOpt1 closed, got %v", changed)
	}
	if eOpt1.Pick == nil || eOpt1.Pick.State != PickStatePicked || eOpt1.Pick.Choice != "生产环境" {
		sp.mu.Unlock()
		t.Fatalf("Rule 1 pick = %+v, want picked/生产环境", eOpt1.Pick)
	}
	// eCheck1 should still be pending.
	pending := sp.pendingLocked(time.Now())
	if len(pending) != 1 || pending[0].ID != eCheck1.ID {
		sp.mu.Unlock()
		t.Fatalf("expected only eCheck1 pending, got %+v", pending)
	}
	sp.mu.Unlock()

	// Rule 2: Unquoted reply within 5m softly recedes ONLY adjacent --opt card (not --check, not >5m).
	eOpt2, _ := sp.Reply(mainThread, "要不要顺便跑基准测试？", "", []string{"跑一下", "先不用"}, false)
	sp.mu.Lock()
	sp.addEntryLocked("event", mainThread, "worker 正在运行", "wk", "info") // event entries are skipped
	u2 := sp.addEntryReLocked("user", mainThread, "先看另一个日志", "", "", nil)
	changed2 := sp.resolvePendingOnUserMessageLocked(u2)
	if len(changed2) != 1 || changed2[0] != eOpt2.ID {
		sp.mu.Unlock()
		t.Fatalf("Rule 2 expected eOpt2 receded, got %v", changed2)
	}
	if eOpt2.Pick == nil || eOpt2.Pick.State != PickStateReceded || sp.st.Dismissed[eOpt2.ID] {
		sp.mu.Unlock()
		t.Fatalf("Rule 2 receded card should have Pick.State=receded and NOT hard-dismissed: pick=%+v dismissed=%v", eOpt2.Pick, sp.st.Dismissed[eOpt2.ID])
	}
	// eCheck1 is STILL pending (never auto-receded by unquoted reply).
	pending = sp.pendingLocked(time.Now())
	if len(pending) != 1 || pending[0].ID != eCheck1.ID {
		sp.mu.Unlock()
		t.Fatalf("Rule 2 must not touch earlier --check card: got %+v", pending)
	}
	sp.mu.Unlock()

	// Rule 2 age guard: --opt older than 5m is NOT auto-receded.
	eOld, _ := sp.Reply(mainThread, "旧的选项卡", "", []string{"A", "B"}, false)
	sp.mu.Lock()
	eOld.At = time.Now().Add(-10 * time.Minute)
	u3 := sp.addEntryReLocked("user", mainThread, "新话题", "", "", nil)
	if got := sp.resolvePendingOnUserMessageLocked(u3); len(got) != 0 {
		sp.mu.Unlock()
		t.Fatalf("stale >5m --opt card must not be auto-receded, got %v", got)
	}
	sp.mu.Unlock()

	// Rule 3: DismissAll clears all remaining pending items idempotently.
	dismissed := sp.DismissAll(mainThread)
	if len(dismissed) != 2 {
		t.Fatalf("DismissAll = %v, want 2 items (eCheck1, eOld)", dismissed)
	}
	sp.mu.Lock()
	if rem := sp.pendingLocked(time.Now()); len(rem) != 0 {
		sp.mu.Unlock()
		t.Fatalf("expected 0 pending after DismissAll, got %+v", rem)
	}
	sp.mu.Unlock()
	if again := sp.DismissAll(mainThread); len(again) != 0 {
		t.Fatalf("second DismissAll should be idempotent (0), got %v", again)
	}
}

func TestDuplicateOptionsAutoSupersedeAndChainCompression(t *testing.T) {
	t.Parallel()
	_, sp, _ := newMockHerdrEnv(t, nil)
	sp.mu.Lock()
	sp.st.Settings.NotifyLark = true
	sp.mu.Unlock()

	c1, _ := sp.Reply(mainThread, "第 1 次询问", "", []string{"合入主干", "继续打磨", "暂缓"}, false)
	c2, _ := sp.Reply(mainThread, "第 2 次询问（同类选项）", "", []string{"合入主干", "继续打磨"}, false) // 2/3 = 0.667 -> wait: 2/3 = 0.6666 < 0.67, test exact + fuzzy >= 0.67
	_ = c2

	// Exact duplicate supersedes c1.
	c3, _ := sp.Reply(mainThread, "第 3 次询问（完全重复）", "", []string{"合入主干", "继续打磨", "暂缓"}, false)
	sp.mu.Lock()
	if c1.Pick == nil || c1.Pick.State != PickStateSuperseded || c1.Pick.By != c3.ID {
		sp.mu.Unlock()
		t.Fatalf("c1 should be superseded by c3 (%s), got %+v", c3.ID, c1.Pick)
	}
	// Buffered notification for c1 must be dropped.
	for _, n := range sp.notifyBuf {
		if n.entryID == c1.ID {
			sp.mu.Unlock()
			t.Fatalf("superseded card c1 notice was not dropped from notifyBuf")
		}
	}
	sp.mu.Unlock()

	// Chain compression: c4 supersedes c3 -> c1.Pick.By redirects straight to c4!
	c4, _ := sp.Reply(mainThread, "第 4 次询问", "", []string{"合入主干", "继续打磨", "暂缓"}, false)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if c3.Pick == nil || c3.Pick.By != c4.ID {
		t.Fatalf("c3 should be superseded by c4, got %+v", c3.Pick)
	}
	if c1.Pick.By != c4.ID {
		t.Fatalf("chain compression failed: c1.Pick.By = %q, want %q", c1.Pick.By, c4.ID)
	}
}

func TestFeishuCardSanitizeHeaderHierarchyAndExternalBypass(t *testing.T) {
	t.Parallel()

	// 1. sanitizeFeishuCardText strips naked IPv6 endpoints & empty wrappers, preserves IPv4 and Markdown links.
	raw := "节点（http://[2001:db8:1234::abcd]:8443/api）连接 [fe80::1]:9000 正常，见 [文档](https://example.com) 与 192.168.1.10"
	clean := sanitizeFeishuCardText(raw)
	if strings.Contains(clean, "2001:db8") || strings.Contains(clean, "fe80::1") || strings.Contains(clean, "（）") {
		t.Fatalf("sanitizeFeishuCardText leaked IPv6 or empty parens: %q", clean)
	}
	if !strings.Contains(clean, "[文档](https://example.com)") || !strings.Contains(clean, "192.168.1.10") {
		t.Fatalf("sanitizeFeishuCardText damaged valid link/IPv4: %q", clean)
	}

	// 2. larkCard promotes topic to header.title, drops redundant "Collie · " prefix, and uses subtitle.
	cardRaw := larkCard([]notice{{
		tone:        "blocked",
		topic:       "Phase 1A 移植",
		workerLabel: "后端稳定性巡检",
		text:        "已在 C:\\Users\\26422\\Collie\\worker_gc.go 完成检查，请确认是否继续。",
		options:     []string{"继续执行", "先暂停"},
	}}, "https://collie.example.com")

	var card struct {
		Header struct {
			Title    struct{ Content string } `json:"title"`
			Subtitle struct{ Content string } `json:"subtitle"`
			Template string                   `json:"template"`
		} `json:"header"`
	}
	if err := json.Unmarshal([]byte(cardRaw), &card); err != nil {
		t.Fatalf("unmarshal larkCard: %v", err)
	}
	if strings.HasPrefix(card.Header.Title.Content, "Collie · ") {
		t.Fatalf("card title must drop redundant 'Collie · ' prefix: %q", card.Header.Title.Content)
	}
	if !strings.Contains(card.Header.Title.Content, "Phase 1A 移植") || !strings.Contains(card.Header.Title.Content, "需要你") {
		t.Fatalf("card title = %q, want topic + 需要你", card.Header.Title.Content)
	}
	if card.Header.Subtitle.Content != "后端稳定性巡检" {
		t.Fatalf("card subtitle = %q, want readable worker label", card.Header.Subtitle.Content)
	}
	if card.Header.Template != "orange" {
		t.Fatalf("card template = %q, want orange", card.Header.Template)
	}

	// 3. External source notices bypass 75s Web-active suppression.
	ns := []notice{
		{entryID: "e1", text: "web reply", external: false},
		{entryID: "e2", text: "webhook alert", external: true},
	}
	keptLooking := filterNoticesForDelivery(ns, true)
	if len(keptLooking) != 1 || keptLooking[0].entryID != "e2" {
		t.Fatalf("when looking=true, only external notice should survive: got %+v", keptLooking)
	}
	keptAway := filterNoticesForDelivery(ns, false)
	if len(keptAway) != 2 {
		t.Fatalf("when looking=false, all notices should survive: got %d", len(keptAway))
	}
}

func TestPendingUpstreamQuote(t *testing.T) {
	_, sp, _ := newMockHerdrEnv(t, nil)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	root := sp.addEntryLocked("collie", mainThread, "background", "", "")
	card := sp.addEntryReLocked("collie", mainThread, "confirm?", "", "", &Quote{Entry: root.ID})
	card.Check = true
	userReply := func(id string) {
		u := sp.addEntryReLocked("user", mainThread, "reply", "", "", &Quote{Entry: id})
		sp.resolvePendingOnUserMessageLocked(u)
	}
	userReply(root.ID)
	if got := sp.pendingLocked(time.Now()); len(got) != 1 || got[0].ID != card.ID {
		t.Fatalf("quoting background hid child: %#v", got)
	}
	userReply(card.ID)
	if got := sp.pendingLocked(time.Now()); len(got) != 0 || card.Pick == nil {
		t.Fatalf("direct reply left pending: %#v", got)
	}
}

func TestFeishuSubtitleOnlyAddsMetadata(t *testing.T) {
	n := notice{text: "正文第一句。", re: &Quote{Text: "引用第一句"}}
	for _, label := range []string{"", "正文第一句", "引用第一句"} {
		n.workerLabel = label
		_, sub := feishuCardHeaderFields([]notice{n}, "Collie", "default")
		if sub != "" {
			t.Fatalf("label %q produced repeated subtitle %q", label, sub)
		}
	}
	batch := []notice{n, n}
	_, sub := feishuCardHeaderFields(batch, "Collie", "default")
	if sub == "" || sub != feishuBatchSummary(batch) {
		t.Fatalf("batch subtitle = %q", sub)
	}
}

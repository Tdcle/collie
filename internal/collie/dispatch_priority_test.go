package collie

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserSayReceiptSurvivesRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := &Server{fleet: newFleet("hub", dir), home: dir}
	sp := openTestSuper(t, srv, dir)
	srv.sup = sp
	send := func(key string) string {
		t.Helper()
		data, _ := json.Marshal(map[string]string{"text": "same text", "client_id": key})
		w := httptest.NewRecorder()
		srv.superSay(w, httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(data)))
		var result struct{ Entry string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Entry == "" {
			t.Fatalf("send: %d %s", w.Code, w.Body.String())
		}
		return result.Entry
	}
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	first := send(a)
	if send(a) != first || send(b) == first || len(sp.st.Triggers) != 2 {
		t.Fatal("a retry must reuse its receipt; a new send of the same text must enqueue separately")
	}
	if got := srv.superState(t.Context()).Delivery[first]; got != "queued" {
		t.Fatalf("queued entry receipt: %q", got)
	}
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	sp.st.Entries = nil // original has left the in-memory window
	if send(a) != first || len(sp.st.Triggers) != 2 {
		t.Fatal("retry of an archived entry enqueued another trigger")
	}
}

func TestDispatchPriorityAndProjectAwareness(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{fleet: newFleet("hub", dir), home: dir}
	sp := openTestSuper(t, srv, dir)
	srv.sup = sp

	sp.mu.Lock()
	sp.st.Settings.RouterMachine = "mac1"
	sp.st.Settings.RouterKind = "codex"
	sp.st.Settings.WorkerMachine = "mac1"
	sp.st.Settings.WorkerKind = "codex"
	sp.st.Settings.WorkerCwd = "~"
	sp.mu.Unlock()

	// Register two remote computers: Mac (online) and Win (online).
	srv.fleet.mu.Lock()
	srv.fleet.remote["mac1"] = &Machine{ID: "mac1", Name: "Mac", Home: "/Users/test", Online: true, Agents: []string{"codex", "claude"}}
	srv.fleet.remote["wlc"] = &Machine{ID: "wlc", Name: "Win", Home: `C:\Users\26422`, Online: true, EngineCaps: []string{engineCapability}, Agents: []string{"codex"}}
	srv.fleet.mu.Unlock()

	// Seed sidebar projects on Win and Mac.
	projectStore.Lock()
	projectStore.loaded = true
	projectStore.dismissed = map[string]bool{}
	projectStore.list = []*Project{
		{ID: "prj_win", Name: "论文返修", Machine: "wlc", Cwd: `C:\Users\26422\Desktop\论文返修`, Kind: "codex"},
		{ID: "prj_mac", Name: "中转网页", Machine: "mac1", Cwd: "/Users/test/relay", Kind: "codex"},
	}
	projectStore.Unlock()
	defer func() {
		projectStore.Lock()
		projectStore.loaded = false
		projectStore.list = nil
		projectStore.Unlock()
	}()

	// 1. `collie list` must expose pinned projects with computer, online state, and cwd.
	listOut := sp.List()
	if !strings.Contains(listOut, "projects (pinned workspaces") || !strings.Contains(listOut, `"论文返修"`) || !strings.Contains(listOut, `machine=wlc (Win, online)`) || !strings.Contains(listOut, `C:\Users\26422\Desktop\论文返修`) {
		t.Fatalf("expected Super.List() to include pinned projects map, got:\n%s", listOut)
	}

	// 2. Auto mode (no composer override) mentioning "论文返修":
	//    - User chat entry stays clean
	//    - Trigger gets Tier 1 `[Project context matched from sidebar ...]`
	//    - NO `[One-off dispatch target...]` suffix!
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{ID: "e0", Role: "collie", Text: "你好"})
	sp.mu.Unlock()

	body1, _ := json.Marshal(map[string]any{
		"text": "帮我看看论文返修第三章里的图表脚本为什么报错",
	})
	req1 := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(body1))
	rec1 := httptest.NewRecorder()
	srv.superSay(rec1, req1)
	if rec1.Code != 200 {
		t.Fatalf("superSay auto failed: %d %s", rec1.Code, rec1.Body.String())
	}
	lastEntry := sp.st.Entries[len(sp.st.Entries)-1]
	if lastEntry.Text != "帮我看看论文返修第三章里的图表脚本为什么报错" {
		t.Fatalf("expected user bubble text to remain clean, got %q", lastEntry.Text)
	}
	lastTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	if !strings.Contains(lastTrig.Text, `[Project context matched from sidebar`) || !strings.Contains(lastTrig.Text, `machine=wlc (Win, online)`) {
		t.Fatalf("expected Tier 1 project context in trigger, got:\n%s", lastTrig.Text)
	}
	if strings.Contains(lastTrig.Text, "One-off dispatch target") {
		t.Fatalf("expected NO one-off override hint in auto mode, got:\n%s", lastTrig.Text)
	}

	// 3. Explicit one-off override in composer (even when machine == default WorkerMachine "mac1"):
	//    - Must emit `--machine mac1 --kind codex --model gpt-5.4` AND explicitly defer to Tier 1 project/message affinity!
	body2, _ := json.Marshal(map[string]any{
		"text":     "写一个测速脚本跑一下",
		"machine":  "mac1",
		"kind":     "codex",
		"model":    "gpt-5.4",
		"override": true,
	})
	req2 := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(body2))
	rec2 := httptest.NewRecorder()
	srv.superSay(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("superSay override failed: %d %s", rec2.Code, rec2.Body.String())
	}
	trig2 := sp.st.Triggers[len(sp.st.Triggers)-1]
	if !strings.Contains(trig2.Text, "--machine mac1") || !strings.Contains(trig2.Text, "--kind codex") || !strings.Contains(trig2.Text, "--model gpt-5.4") || !strings.Contains(trig2.Text, "Tier 1") {
		t.Fatalf("expected Tier 2 one-off override hint with Tier 1 deferral, got:\n%s", trig2.Text)
	}

	// 4. Tier 3 live availability fallback: when default WorkerMachine ("mac1") goes offline,
	//    resolveAutoWorkerTarget("") automatically switches to online "wlc" ("Win")!
	srv.fleet.mu.Lock()
	srv.fleet.remote["mac1"].Online = false
	srv.fleet.mu.Unlock()

	autoM, autoK := sp.resolveAutoWorkerTarget("")
	if autoM != "wlc" || autoK != "codex" {
		t.Fatalf("expected auto worker target to fall back from offline mac1 to online wlc/codex, got machine=%q kind=%q", autoM, autoK)
	}

	// Meanwhile, an EXPLICIT `--machine mac1` while mac1 is offline must fail clearly instead of running on Win!
	_, _, spawnErr := sp.Spawn("codex", "/Users/test/relay", "fix bug", mainThread, "", routerName, "mac1", "", "", nil, false, "", true)
	if spawnErr == nil || !strings.Contains(spawnErr.Error(), "offline") {
		t.Fatalf("expected explicit spawn on offline mac1 to return offline error, got %v", spawnErr)
	}
}

func TestComposerProjectAndWorkspacePriority(t *testing.T) {
	f, _ := githubFixture(t)
	projectStore.list = []*Project{
		{ID: "p", Name: "Reader", Machine: "win", Cwd: `C:\Repo\Book`, GitHubRepo: "Team/Book", Kind: "claude"},
		{ID: "hub-project", Name: "Writer", Cwd: "~/writer"},
	}
	body := chatRequest{Text: "检查 Writer", ProjectID: "p", Machine: "win", Cwd: "c:/repo/book/.", Kind: "codex", Model: "gpt-5.4", Effort: "high", FileMachine: "hub"}
	f.post(t, "say", body, 200)
	e, tr := f.sp.st.Entries[0], f.sp.st.Triggers[0]
	if e.Text != body.Text || e.Machine != "hub" || e.ProjectID != "p" || tr.MemoryProject != "p" {
		t.Fatal(e, tr)
	}
	for _, part := range []string{"--project-id hub-project", "unless explicitly overridden by the message", `--project-id p --machine win --cwd "C:\\Repo\\Book"`, "github_repo=Team/Book", "--kind codex --model gpt-5.4 --effort high"} {
		if !strings.Contains(tr.Text, part) {
			t.Fatalf("missing %q in %s", part, tr.Text)
		}
	}
	if strings.Count(tr.Text, "--machine") != 1 || strings.Index(tr.Text, "Tier 1") > strings.Index(tr.Text, "Tier 2") {
		t.Fatal(tr.Text)
	}

	f.post(t, "say", chatRequest{Text: "继续", ProjectID: "hub-project"}, 200)
	f.post(t, "say", chatRequest{Text: "临时", Machine: "hub", Cwd: "~/tmp folder", Kind: "agy", Model: "m", Effort: "low", FileMachine: "win"}, 200)
	f.post(t, "say", chatRequest{Text: "分析", GitHubRepo: "org/remote"}, 200)
	f.post(t, "say", chatRequest{Text: "项目分支", ProjectID: "p", Branch: "feat/reader"}, 200)
	f.post(t, "say", chatRequest{Text: "临时分支", Machine: "hub", Cwd: "~/tmp folder", Branch: "fix/tmp"}, 200)
	f.post(t, "say", chatRequest{Text: "远端分支", GitHubRepo: "org/remote", Branch: "release/v2"}, 200)
	triggers := f.sp.st.Triggers
	if !strings.Contains(triggers[1].Text, `--project-id hub-project --machine hub --cwd "~/writer"`) {
		t.Fatal(triggers[1].Text)
	}
	temp := triggers[2].Text
	if !strings.Contains(temp, `--machine hub --cwd "~/tmp folder"`) || !strings.Contains(temp, "--kind antigravity --model m --effort low") || strings.Count(temp, "--machine") != 1 || triggers[2].MemoryProject != "" || f.sp.st.Entries[2].Machine != "win" {
		t.Fatal(temp)
	}
	remote := triggers[3].Text
	if !strings.Contains(remote, "github_repo=org/remote") || !strings.Contains(remote, "no local workspace") || strings.Contains(remote, "--machine") || strings.Contains(remote, "--cwd") || len(f.hub.projectsSnapshot()) != 2 {
		t.Fatal(remote)
	}
	if !strings.Contains(triggers[4].Text, `github_repo=Team/Book, branch=feat/reader`) || f.sp.st.Entries[4].Text != "项目分支" {
		t.Fatal(triggers[4].Text)
	}
	if !strings.Contains(triggers[5].Text, `--machine hub --cwd "~/tmp folder", branch=fix/tmp`) || f.sp.st.Entries[5].Text != "临时分支" {
		t.Fatal(triggers[5].Text)
	}
	if !strings.Contains(triggers[6].Text, `github_repo=org/remote, branch=release/v2. Remote only`) || f.sp.st.Entries[6].Text != "远端分支" {
		t.Fatal(triggers[6].Text)
	}
}

func TestComposerRejectsAmbiguousOrUnavailableTargets(t *testing.T) {
	f, _ := githubFixture(t)
	projectStore.list[0].Machine, projectStore.list[0].Cwd = "win", "C:/repo/project"
	for _, b := range []chatRequest{
		{ProjectID: "unknown"}, {ProjectID: "p", Machine: "hub"}, {ProjectID: "p", Cwd: "C:/other"},
		{ProjectID: "p", GitHubRepo: "another/repo"}, {Cwd: "~/dir"}, {Machine: "auto", Cwd: "~/dir"},
		{Machine: "missing", Cwd: "~/dir"}, {Machine: "win", Cwd: "relative"}, {Machine: "win", Cwd: "C:/bad\n--machine hub"},
		{GitHubRepo: "https://github.com/test/repo"}, {GitHubRepo: "org/repo", Machine: "win", Cwd: "~/dir"},
		{Branch: "main"},
		{ProjectID: "p", Branch: "bad..name"},
		{ProjectID: "p", Branch: "feat\n--machine hub"},
		{ProjectID: "p", Branch: "has space"},
		{ProjectID: "p", Branch: "-flag"},
		{ProjectID: "p", Branch: "HEAD"},
		{ProjectID: "p", Branch: "refs/heads/main"},
		{ProjectID: "p", Branch: "a.lock"},
		{ProjectID: "p", Branch: "a~1"},
		{ProjectID: "p", Branch: " main"},
	} {
		b.Text = "check"
		if res := f.post(t, "say", b, 400); res["error"] == nil {
			t.Fatal(b, res)
		}
	}
	f.machine.Online = false
	for _, b := range []chatRequest{{Text: "check", ProjectID: "p"}, {Text: "check", Machine: "win", Cwd: "~/dir"}} {
		if res := f.post(t, "say", b, 400); !strings.Contains(res["error"].(string), "离线") {
			t.Fatal(res)
		}
	}
	if len(f.sp.st.Entries) != 0 || len(f.sp.st.Triggers) != 0 {
		t.Fatal("invalid selection was queued")
	}
}

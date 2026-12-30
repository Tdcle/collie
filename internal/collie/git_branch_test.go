package collie

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGitBranchValidation(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"", "--force", "@", "@{-1}", "name@{0}", "HEAD", "refs/heads/main", strings.Repeat("a", 256)} {
		if !reservedBranchName(name) {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{"feature/test", strings.Repeat("a", 255)} {
		if reservedBranchName(name) {
			t.Errorf("rejected %q", name)
		}
	}
	head := strings.Repeat("a", 40)
	for _, tc := range []struct {
		op, name, expected string
		dirty              bool
		code               string
		status             int
	}{
		{"switch", "elsewhere", head, false, "branch_not_found", 404},
		{"create", "test", "badd00d", false, "head_changed", 409},
		{"create", "main", head, false, "branch_exists", 409},
		{"create", "test", "badd00d", true, "dirty_worktree", 409},
		{"delete", "main", head, false, "invalid_request", 400},
		{"create", "test", head, false, "", 200},
		{"switch", "main", head, false, "", 200},
	} {
		st := branchState{Head: head, Branches: []string{"main"}, Dirty: tc.dirty}
		got := st.checkChange(tc.op, branchChange{Name: tc.name, ExpectedHead: tc.expected})
		if got != tc.code || got != "" && githubHTTPStatus(got) != tc.status {
			t.Errorf("%+v: %q", tc, got)
		}
	}
	if githubHTTPStatus("invalid_branch") != 400 || githubHTTPStatus("git_failed") != 502 {
		t.Error("branch error status")
	}
}

func TestGitBranchOperationMarkers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, marker := range []string{"index.lock", "MERGE_HEAD", "rebase-apply", "rebase-merge", "REBASE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "BISECT_LOG"} {
		path := filepath.Join(dir, marker)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if !gitOperationInProgress(dir) {
			t.Errorf("ignored %s", marker)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if gitOperationInProgress(dir) {
		t.Fatal("clean directory treated as busy")
	}
}

func TestGitBranchControlledOperations(t *testing.T) {
	f, h := githubFixture(t)
	dir, head := initTestGitRepo(t)
	projectStore.list[0].Cwd = dir
	const api = "/api/projects/p/git"
	change := func(op, name, expected, problem string, status int) {
		t.Helper()
		raw := ghCall(t, h, "POST", api+"/"+op, fmt.Sprintf(`{"name":%q,"expected_head":%q}`, name, expected), status)
		if !strings.Contains(raw, problem) {
			t.Fatal(raw)
		}
	}
	t.Setenv("GIT_DIR", filepath.Join(dir, "missing"))
	t.Setenv("GIT_CONFIG_COUNT", "999")
	change("create", "bad..name", head, "invalid_branch", 400)
	f.sp.st.Workers["reader"] = &Worker{Name: "reader", Cwd: filepath.Join(dir, "sub"), EngineOpen: &OpenSpec{Sandbox: "read-only"}}
	change("create", "test", head, "workspace_busy", 409)
	f.sp.st.Workers["reader"].Ended = true
	for _, path := range []string{"untracked", ".git/index.lock"} {
		path = filepath.Join(dir, path)
		if err := os.WriteFile(path, []byte(head), 0600); err != nil {
			t.Fatal(err)
		}
		change("create", "test", head, "dirty_worktree", 409)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	change("create", "test", head, `"branch":"test"`, 200)
	change("switch", "main", head, `"branch":"main"`, 200)
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	change("switch", "test", head, "dirty_worktree", 409)
}

func TestGitBranchLinkedWorktreeAndNode(t *testing.T) {
	f, h := githubFixture(t)
	dir, head := initTestGitRepo(t)
	work := filepath.Join(t.TempDir(), "linked")
	for _, args := range [][]string{{"remote", "add", "origin", "git@github.com:o/r.git"}, {"remote", "add", "upstream", "https://u:embedded@github.com/team/repo.git"}, {"remote", "add", "unsafe", "https://github.com.invalid/o/r"}, {"worktree", "add", "-b", "test", work}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	projectStore.list[0].Machine = "win"
	projectStore.list[0].Cwd = work
	if err := replacePAT(secretsDir(f.hub.home), "fake-pat-value"); err != nil {
		t.Fatal(err)
	}
	original := f.tunnel.handler
	f.tunnel.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if strings.Contains(string(data), "fake-pat-value") || r.Header.Get("Authorization") != "" || !strings.HasPrefix(r.URL.Path, "/node/git/") {
			t.Fatal("unexpected tunnel request")
		}
		r.Body = io.NopCloser(strings.NewReader(string(data)))
		original.ServeHTTP(w, r)
	})
	const api = "/api/projects/p/git"
	result := ghCall(t, h, "GET", api, "", 200)
	if !strings.Contains(result, `"origin":"o/r"`) || !strings.Contains(result, `"upstream":"team/repo"`) || strings.Contains(result, "unsafe") || strings.Contains(result, "embedded") {
		t.Fatal(result)
	}
	f.hub.github.transport = &nodeHTTPTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r" {
			t.Fatal(r.URL)
		}
		fmt.Fprint(w, `{"id":42,"full_name":"o/r"}`)
	})}
	ghCall(t, h, "POST", "/api/projects/p/github/bind", `{}`, 200)
	if p := f.hub.githubProject("p"); p.GitHubRemote != "origin" || p.GitHubRepoID != 42 {
		t.Fatal(p)
	}
	body := fmt.Sprintf(`{"name":"topic","expected_head":"%s"}`, head)
	ghCall(t, h, "POST", api+"/create", body, 200)
	f.tunnel.handler = http.NotFoundHandler()
	if res := ghCall(t, h, "POST", api+"/switch", body, 409); !strings.Contains(res, "node_upgrade_required") {
		t.Fatal(res)
	}
	f.machine.Online = false
	if res := ghCall(t, h, "POST", api+"/switch", body, 503); !strings.Contains(res, "machine_offline") {
		t.Fatal(res)
	}
}

func TestGitBranchReservation(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	_, release := f.sp.reserveBranchOperation("win")
	if release == nil {
		t.Fatal("reservation failed")
	}
	defer release()
	if _, again := f.sp.reserveBranchOperation("win"); again != nil {
		t.Fatal("concurrent mutation")
	}
	_, _, err := f.sp.Spawn("codex", "C:/repo", "test", mainThread, "w", routerName, "win", "", "", nil, false, "", true)
	if err == nil || !strings.Contains(err.Error(), "workspace_busy") {
		t.Fatal(err)
	}
}

func TestGitBranchSubmoduleAndHookGuards(t *testing.T) {
	t.Parallel()
	dir, _ := initTestGitRepo(t)
	sub, _ := initTestGitRepo(t)
	for _, args := range [][]string{
		{"-c", "protocol.file.allow=always", "submodule", "add", sub, "vendor-sub"},
		{"-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-m", "submodule"},
		{"config", "submodule.vendor-sub.ignore", "all"},
		{"config", "core.hooksPath", "untrusted"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	if hooks, err := branchGit(t.Context(), dir, "config", "--get", "core.hooksPath"); err != nil || hooks != "/dev/null" {
		t.Fatal(hooks, err)
	}
	at := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "vendor-sub", "app.txt"), at, at); err != nil {
		t.Fatal(err)
	}
	if dirty, code := gitDirty(t.Context(), dir); code != "" || dirty {
		t.Fatal("clean submodule", dirty, code)
	}
	if err := os.WriteFile(filepath.Join(dir, "vendor-sub", "new.txt"), []byte("untracked"), 0600); err != nil {
		t.Fatal(err)
	}
	if dirty, code := gitDirty(t.Context(), dir); code != "" || !dirty {
		t.Fatal("dirty submodule", dirty, code)
	}
}

func TestGitInspectTemporaryWorkspace(t *testing.T) {
	f, h := githubFixture(t)
	const api = "/api/git/inspect"
	inspect := func(machine, cwd string, status int, want string) string {
		t.Helper()
		raw := ghCall(t, h, "POST", api, fmt.Sprintf(`{"machine":%q,"cwd":%q}`, machine, cwd), status)
		if !strings.Contains(raw, want) {
			t.Fatal(raw)
		}
		return raw
	}
	for _, m := range []string{"", "auto", "missing", "Windows"} {
		inspect(m, "~/book", 400, "invalid_request")
	}
	for _, dir := range []string{"", "relative", "C:relative", "C:/bad\npath", "/wrong-os"} {
		inspect("win", dir, 400, "invalid_request")
	}
	inspect("hub", secretsDir(f.hub.home), 400, "invalid_request")
	inspect("hub", t.TempDir(), 400, "not_git_repo")
	dir, head := initTestGitRepo(t)
	if _, err := branchGit(t.Context(), dir, "remote", "add", "origin", "https://user:secret@github.com/team/book.git"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dirty"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	raw := inspect("hub", dir, 200, head)
	var st branchState
	if err := json.Unmarshal([]byte(raw), &st); err != nil || !st.Dirty || st.Branch != "main" || st.Remotes["origin"] != "team/book" || strings.Contains(raw, "secret") {
		t.Fatal(raw, err)
	}
	f.machine.Home = f.node.home
	f.machine.OS = runtime.GOOS
	if remote := inspect("win", dir, 200, head); remote != raw {
		t.Fatal(remote)
	}
	inspect("win", secretsDir(f.node.home), 400, "invalid_request")
	f.tunnel.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/node/git/inspect" {
			t.Fatal(r.URL)
		}
		fmt.Fprint(w, `{"branches":[],"remotes":{"origin":"https://user:secret@github.com/o/r","bad /name":"o/r","upstream":"o/r"}}`)
	})
	inspect("win", dir, 200, `"remotes":{"upstream":"o/r"}`)
	f.tunnel.handler = http.NotFoundHandler()
	inspect("win", dir, 409, "node_upgrade_required")
	f.machine.Online = false
	inspect("win", dir, 503, "machine_offline")
	if len(f.hub.projectsSnapshot()) != 2 {
		t.Fatal("inspect registered a workspace")
	}
}

func TestGitInspectAndProjectGitActiveWorkers(t *testing.T) {
	f, h := githubFixture(t)
	dir, head := initTestGitRepo(t)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	projectStore.list[0].Machine = ""
	projectStore.list[0].Cwd = dir

	f.sp.mu.Lock()
	f.sp.st.Workers = map[string]*Worker{
		"w-wait":     {Name: "w-wait", Cwd: dir, Status: "waiting"},
		"w-work":     {Name: "w-work", Cwd: sub, Status: "working"},
		"w-start":    {Name: "w-start", Cwd: dir, Status: "starting"},
		"w-retry":    {Name: "w-retry", Cwd: sub, Status: "retrying"},
		"w-idle":     {Name: "w-idle", Cwd: dir, Status: "idle"},
		"w-ended":    {Name: "w-ended", Cwd: dir, Status: "working", Ended: true},
		"w-stopped":  {Name: "w-stopped", Cwd: dir, Status: "working", Stopped: true},
		"w-hib":      {Name: "w-hib", Cwd: dir, Status: "working", Hibernating: true},
		"w-offline":  {Name: "w-offline", Cwd: dir, Status: "working", MachineOffline: true},
		"w-wt":       {Name: "w-wt", Cwd: dir, Status: "working", WorktreePath: filepath.Join(t.TempDir(), "wt")},
		"w-other-m":  {Name: "w-other-m", Machine: "win", Cwd: dir, Status: "working"},
		"w-sibling":  {Name: "w-sibling", Cwd: dir + "-other", Status: "working"},
		"w-parent":   {Name: "w-parent", Cwd: filepath.Dir(dir), Status: "working"},
		"w-rem-sub":  {Name: "w-rem-sub", Machine: "win", Cwd: "~/book/sub", Status: "working"},
		"w-rem-idle": {Name: "w-rem-idle", Machine: "win", Cwd: "~/book", Status: "idle"},
		"w-rem-sib":  {Name: "w-rem-sib", Machine: "win", Cwd: "~/book2", Status: "working"},
	}
	f.sp.mu.Unlock()

	wantLocal := []string{"w-retry", "w-start", "w-wait", "w-work"}
	for _, raw := range []string{
		ghCall(t, h, "POST", "/api/git/inspect", fmt.Sprintf(`{"machine":"hub","cwd":%q}`, dir), 200),
		ghCall(t, h, "POST", "/api/git/inspect", fmt.Sprintf(`{"machine":"hub","cwd":%q}`, sub), 200),
		ghCall(t, h, "GET", "/api/projects/p/git", "", 200),
	} {
		if strings.Contains(raw, `"root"`) {
			t.Fatalf("response leaked internal root: %s", raw)
		}
		var st branchState
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		if !slices.Equal(st.ActiveWorkers, wantLocal) {
			t.Fatalf("active_workers = %v, want %v (raw=%s)", st.ActiveWorkers, wantLocal, raw)
		}
	}

	// Remote node: lexical ~/ matching against machine.Home, strips spoofed active_workers and root.
	f.machine.Home = `C:\Users\Alice`
	f.machine.OS = "windows"
	f.machine.Online = true
	f.tunnel.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"root":"C:\\Users\\Alice\\book","head":"`+head+`","branch":"main","branches":["main"],"dirty":true,"remotes":{},"active_workers":["evil"]}`)
	})
	rawRemote := ghCall(t, h, "POST", "/api/git/inspect", `{"machine":"win","cwd":"~/book"}`, 200)
	if strings.Contains(rawRemote, `"root"`) || strings.Contains(rawRemote, "evil") {
		t.Fatalf("remote inspect leaked root or spoofed worker: %s", rawRemote)
	}
	var stRemote branchState
	if err := json.Unmarshal([]byte(rawRemote), &stRemote); err != nil {
		t.Fatalf("unmarshal remote inspect: %v", err)
	}
	if !slices.Equal(stRemote.ActiveWorkers, []string{"w-rem-sub"}) {
		t.Fatalf("remote active_workers = %v, want [w-rem-sub]", stRemote.ActiveWorkers)
	}

	// Write responses (create/switch) must not emit active_workers.
	f.sp.mu.Lock()
	for _, w := range f.sp.st.Workers {
		if w.Machine == "" {
			w.Ended = true
		}
	}
	f.sp.mu.Unlock()
	for _, op := range []struct{ op, name string }{{"create", "topic"}, {"switch", "main"}} {
		raw := ghCall(t, h, "POST", "/api/projects/p/git/"+op.op, fmt.Sprintf(`{"name":%q,"expected_head":%q}`, op.name, head), 200)
		if strings.Contains(raw, `"active_workers"`) || strings.Contains(raw, `"root"`) {
			t.Fatalf("%s response unexpectedly included active_workers/root: %s", op.op, raw)
		}
	}
}

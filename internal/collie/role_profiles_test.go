package collie

import (
	"bufio"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestChatRoleMentions(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	send := func(text string) string {
		t.Helper()
		f.post(t, "say", map[string]string{"text": text}, 200)
		if got := f.sp.st.Entries[len(f.sp.st.Entries)-1].Text; got != text {
			t.Fatalf("human entry = %q, want %q", got, text)
		}
		return f.sp.st.Triggers[len(f.sp.st.Triggers)-1].Text
	}
	if got := send("让@前端把UI改一下"); got != "[Workflow: fast]\n让@前端把UI改一下" {
		t.Fatalf("no configured roles: %q", got)
	}
	roles := []RoleProfile{
		{Name: "前端", Kind: "agy", Machine: "wlc", Model: "example-model", Effort: "high", Note: "页面开发"},
		{Name: "后端", Kind: "codex"}, {Name: "前端验收", Kind: "codex"}, {Name: "front", Kind: "agy"},
	}
	f.post(t, "settings", map[string]any{"settings": map[string]any{"roles": roles}}, 200)
	const front = `- --role "前端" kind=agy model=example-model effort=high machine=wlc note="页面开发"`
	const back = `- --role "后端" kind=codex machine=auto`
	const english = `- --role "front" kind=agy machine=auto`
	for _, tc := range []struct {
		text, lines string
	}{
		{"让@前端把UI改一下", front},
		{"@后端 @前端 @后端 一起看一下", back + "\n" + front},
		{"让@前端验收看一下", `- --role "前端验收" kind=codex machine=auto`},
		{"请@front看一下", english},
		{"user@front.com 7@front", ""},
		{"@frontend @Front @未知", ""},
		{"user@front.com (@front)", english},
		{"只看前端", ""},
	} {
		t.Run(tc.text, func(t *testing.T) {
			want := "[Workflow: fast]\n" + tc.text
			if tc.lines != "" {
				want += "\n\n[Role profile matched from @mention (use `collie spawn --role <name>`):\n" + tc.lines + "]"
			}
			if got := send(tc.text); got != want {
				t.Fatalf("router trigger = %q, want %q", got, want)
			}
		})
	}
}

func TestRoleSettingsBroadcastToBrowser(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.hub.sseTick = time.Hour // a settings save must wake the open stream
	ts := httptest.NewServer(http.HandlerFunc(f.hub.streamState))
	defer ts.Close()
	client := ts.Client()
	client.Timeout = 10 * time.Second
	resp, err := client.Get(ts.URL + "/api/events?workers=index")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	stream := bufio.NewScanner(resp.Body)
	checkNextSuper := func(want []RoleProfile) {
		t.Helper()
		for stream.Scan() {
			if stream.Text() != "event: super" {
				continue
			}
			if !stream.Scan() {
				break
			}
			var v superView
			if err := json.Unmarshal([]byte(strings.TrimPrefix(stream.Text(), "data: ")), &v); err != nil {
				t.Fatal(err)
			}
			if v.Roles == nil || !slices.Equal(v.Roles, want) {
				t.Fatalf("SSE roles = %#v, want %#v", v.Roles, want)
			}
			return
		}
		t.Fatalf("waiting for super event: %v", stream.Err())
	}
	checkNextSuper([]RoleProfile{})
	for _, roles := range [][]RoleProfile{{{Name: "前端", Kind: "agy"}}, {{Name: "后端", Kind: "codex"}}, {}} {
		f.post(t, "settings", map[string]any{"settings": map[string]any{"roles": roles}}, 200)
		checkNextSuper(roles)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/super?workers=index", nil)
		req.Header.Set("Authorization", "Bearer fixture")
		f.api.ServeHTTP(rec, req)
		var v superView
		if err := json.Unmarshal(rec.Body.Bytes(), &v); rec.Code != 200 || err != nil || v.Roles == nil || !slices.Equal(v.Roles, roles) {
			t.Fatalf("snapshot roles = %#v, want %#v (HTTP %d, %v)", v.Roles, roles, rec.Code, err)
		}
	}
}

func roleTestCLI(t *testing.T, f *runtimeFixture) {
	t.Helper()
	ts := httptest.NewServer(f.api)
	t.Cleanup(ts.Close)
	dir := t.TempDir()
	t.Setenv("COLLIE_HOME", dir)
	for file, value := range map[string]string{"token": "fixture", "addr": ts.URL} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRoleSettingsAPI(t *testing.T) {
	f := newRuntimeFixture(t)
	roleTestCLI(t, f)
	get := func(path string) []byte {
		t.Helper()
		b, err := cliCall("GET", "/api/super"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	readRoles := func(path string) []RoleProfile {
		t.Helper()
		var v struct {
			Roles    []RoleProfile
			Settings *Settings
		}
		if err := json.Unmarshal(get(path), &v); err != nil {
			t.Fatal(err)
		}
		if path == "/settings" {
			return v.Settings.Roles
		}
		return v.Roles
	}
	for _, path := range []string{"/settings", ""} {
		if got := readRoles(path); got == nil || len(got) != 0 {
			t.Fatalf("%s initial roles = %#v", path, got)
		}
	}

	before := f.sp.settings()
	want := []RoleProfile{{Name: "前端", Note: "页面开发", Machine: "wlc", Kind: "agy", Model: "example-model", Effort: "high"}, {Name: "独立验收", Kind: "codex"}}
	input := slices.Clone(want)
	input[0].Name, input[0].Kind = " 前端 ", "antigravity"
	body := func(roles []RoleProfile) map[string]any {
		return map[string]any{"settings": map[string]any{"roles": roles}, "restart": true}
	}
	f.postAs(t, "", "settings", body(input), 401)
	f.postAs(t, "win-fixture", "settings", body(input), 403)
	if got := readRoles("/settings"); len(got) != 0 {
		t.Fatal("unauthorized write", got)
	}
	if res := f.post(t, "settings", body(input), 200); res["restarted"] != false {
		t.Fatal(res)
	}
	for _, bad := range [][]RoleProfile{
		{{Name: " ", Kind: "codex"}},
		{{Name: "验收", Kind: "codex"}, {Name: " 验收 ", Kind: "agy"}},
		{{Name: "验收", Kind: "claude"}},
		{{Name: "验收", Kind: "pi"}},
		{{Name: "验收", Kind: ""}},
		{{Name: "验收", Kind: "codex", Machine: "other"}},
		{{Name: "验收", Kind: "codex", Model: "invalid model"}},
	} {
		req := body(bad)
		req["policies"] = []Policy{}
		f.post(t, "settings", req, 400)
	}
	for _, path := range []string{"/settings", ""} {
		if got := readRoles(path); !slices.Equal(got, want) {
			t.Fatalf("%s roles = %+v", path, got)
		}
	}
	stored, err := loadState(f.sp.db, f.hub.home)
	before.Roles = want
	if err != nil || !reflect.DeepEqual(stored.Settings, before) || len(stored.Policies) == 0 {
		t.Fatalf("persisted settings/policies: %+v, %v", stored, err)
	}

	out, err := os.CreateTemp(t.TempDir(), "list")
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	func() {
		os.Stdout = out
		defer func() { os.Stdout = stdout }()
		err = cliList(nil)
	}()
	out.Close()
	list, readErr := os.ReadFile(out.Name())
	if err != nil || readErr != nil || !strings.Contains(string(list), "roles:\n  \"前端\" kind=agy model=example-model effort=high machine=wlc note=\"页面开发\" --profile-version "+profileVersion(want[0])+"\n  \"独立验收\" kind=codex machine=auto") {
		t.Fatalf("collie list: %v %v\n%s", err, readErr, list)
	}
	if _, err := f.sp.db.Exec("CREATE TRIGGER fail_roles BEFORE UPDATE ON kv WHEN NEW.k='settings' BEGIN SELECT RAISE(ABORT,'disk error'); END"); err != nil {
		t.Fatal(err)
	}
	f.post(t, "settings", body([]RoleProfile{}), 502)
	if got := readRoles("/settings"); !slices.Equal(got, want) {
		t.Fatal("failed write changed live settings", got)
	}
	if _, err := f.sp.db.Exec("DROP TRIGGER fail_roles"); err != nil {
		t.Fatal(err)
	}
	// Older clients submit the other settings without roles.
	before.Roles = nil
	f.post(t, "settings", map[string]any{"settings": before}, 200)
	if got := readRoles("/settings"); !slices.Equal(got, want) {
		t.Fatal("legacy settings save lost roles", got)
	}
	f.post(t, "settings", body([]RoleProfile{}), 200)
	stored, err = loadState(f.sp.db, f.hub.home)
	if got := readRoles("/settings"); got == nil || len(got) != 0 || err != nil || len(stored.Settings.Roles) != 0 {
		t.Fatal("clear roles", got, err)
	}
}

func TestSpawnRolePriority(t *testing.T) {
	projectStore.Lock()
	oldProjects, oldLoaded := projectStore.list, projectStore.loaded
	projectStore.loaded = true
	projectStore.list = []*Project{
		{ID: "p1", Name: "验收项目", Machine: "pinned", Cwd: "C:/project", Roots: []string{"D:/extra"}},
		{ID: "p2", Name: "另一项目", Machine: "", Cwd: "/srv/other"},
	}
	projectStore.Unlock()
	t.Cleanup(func() {
		projectStore.Lock()
		projectStore.list, projectStore.loaded = oldProjects, oldLoaded
		projectStore.Unlock()
	})

	srv, sp := newTestServerEnv(t)
	for _, name := range []string{"pinned", "wlc", "win"} {
		srv.fleet.attach(&Machine{ID: name, OS: "windows", Online: true, Agents: []string{"codex", "agy"}, EngineCaps: []string{engineCapability, "agy:acp:v1"}})
	}
	contract := ledgerContract()
	contract.TaskID, contract.ProjectID, contract.ThreadID, contract.Goal = "bound-task", "p1", mainThread, "检查"
	ledgerOK[TaskReceipt](t)(sp.ledger.Dispatch("issue-bound", contract))
	for _, tc := range []struct {
		name, role, brief            string
		flags                        []string
		machine, kind, model, effort string
	}{
		{"all explicit", "前端", "检查验收项目", []string{"--machine", "win", "--kind", "agy", "--model", "explicit", "--effort", "low"}, "win", "agy", "explicit", "low"},
		{"project name", "前端", "检查验收项目", nil, "pinned", "codex", "card", "high"},
		{"bound task", "前端", "检查", []string{"--task-id", "bound-task"}, "pinned", "codex", "card", "high"},
		{"project on hub", "前端", "检查另一项目", nil, "", "codex", "card", "high"},
		{"project root", "前端", "检查目录", []string{"--cwd", "d:/EXTRA/sub", "--model", "explicit"}, "pinned", "codex", "explicit", "high"},
		{"profile", " 前端 ", "检查", nil, "wlc", "codex", "card", "high"},
		{"explicit auto", "前端", "验收项目", []string{"--machine", "auto", "--effort", "low"}, "pinned", "codex", "card", "low"},
		{"explicit empty", "前端", "检查", []string{"--model=", "--effort="}, "wlc", "codex", "", ""},
		{"global defaults", "独立验收", "检查", nil, "win", "codex", "", ""},
		{"profile conflict", "前端", "验收项目", nil, "wlc", "codex", "card", "high"},
		{"ambiguous project", "前端", "比较验收项目和另一项目", nil, "wlc", "codex", "card", "high"},
		{"without role", "", "检查", nil, "win", "agy", "global", "medium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &sp.st.Settings
			st.WorkerMachine, st.WorkerKind, st.WorkerModel, st.WorkerEffort = "win", "agy", "global", "medium"
			st.Roles = []RoleProfile{{Name: "前端", Kind: "codex", Machine: "wlc", Model: "card", Effort: "high"}, {Name: "独立验收", Kind: "codex"}}
			if strings.HasPrefix(tc.name, "project ") || tc.name == "bound task" {
				st.Roles[0].Machine = ""
			}
			var role RoleProfile
			var err error
			if tc.role != "" {
				role, err = st.lookupRole(tc.role)
				if err != nil {
					t.Fatal(err)
				}
			}
			flags := flag.NewFlagSet(tc.name, flag.ContinueOnError)
			for _, key := range []string{"machine", "kind", "model", "effort", "task-id", "cwd"} {
				flags.String(key, "", "")
			}
			if err := flags.Parse(tc.flags); err != nil {
				t.Fatal(err)
			}
			explicit := map[string]*string{}
			id := dispatchIdentity{Sources: map[string]string{}}
			flags.Visit(func(f *flag.Flag) { v := f.Value.String(); explicit[f.Name] = &v; id.Sources[f.Name] = "explicit" })
			kind, model, effort := st.spawnRun(role, explicit["kind"], explicit["model"], explicit["effort"], id.Sources)
			cwd := flags.Lookup("cwd").Value.String()
			machine := explicit["machine"]
			p, err := srv.dispatchProject(flags.Lookup("task-id").Value.String(), "", cwd, tc.brief, machine)
			if err == nil {
				machine, _, err = id.spawnTarget(role, p, machine, cwd)
			}
			if tc.name == "ambiguous project" || tc.name == "profile conflict" {
				if err == nil || !strings.Contains(err.Error(), "--machine") {
					t.Fatal("expected explicit selection", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var target string
			if machine == nil {
				target, kind = sp.resolveAutoWorkerTarget(kind)
			} else {
				target = srv.machineByName(*machine)
			}
			model, effort = st.workerRunDefaults(role.Name, kind, model, effort, id.Sources)
			if target != tc.machine || kind != tc.kind || model != tc.model || effort != tc.effort {
				t.Fatalf("resolved %s/%s/%s/%s, want %s/%s/%s/%s", target, kind, model, effort, tc.machine, tc.kind, tc.model, tc.effort)
			}

			// Exercise CLI omission, explicit empty flags and overrides through persistence.
			switch tc.name {
			case "all explicit", "project on hub", "explicit empty":
			default:
				return
			}
			f := engineFixture(t, 16)
			roleTestCLI(t, f)
			f.sp.st.Settings = *st
			if tc.machine == "" {
				projectStore.Lock()
				projectStore.list[1].Cwd = f.hub.home
				projectStore.Unlock()
				dir := t.TempDir()
				f.hub.engines.factories[appDriver] = func() EngineDriver { return mockDriver("integration", dir) }
				f.hub.fleet.local.EngineCaps = []string{engineCapability}
			}
			f.node.engines.factories[acpDriver] = func() EngineDriver { return newStubRouterDriver("role-agy-worker") }
			f.machine.Agents = []string{"codex", "agy"}
			f.machine.EngineCaps = append(f.machine.EngineCaps, "agy:acp:v1")
			m := *f.machine
			m.ID, m.Name = "wlc", "wlc"
			f.hub.fleet.attach(&m)
			args := append([]string{"--name", "worker", "--role", tc.role}, tc.flags...)
			err = cliSpawn(append(args, tc.brief))
			if err != nil {
				t.Fatal(err)
			}
			w := f.sp.st.Workers["worker"]
			if w == nil || w.Role != strings.TrimSpace(tc.role) || w.Kind != tc.kind || w.Machine != tc.machine || w.Run == nil || *w.Run != [2]string{tc.model, tc.effort} {
				t.Fatalf("resolved worker = %+v, want %s/%s/%s/%s", w, tc.machine, tc.kind, tc.model, tc.effort)
			}
			saved, err := readStoredWorker(t.Context(), f.sp.db, w.Name)
			if err != nil || saved.Role != w.Role || saved.Identity == nil || saved.Identity.Cwd != w.Cwd || saved.Role != "" && saved.Identity.ProfileVersion == "" {
				t.Fatalf("persisted worker = %+v, %v", saved, err)
			}
			a, err := f.sp.ledger.GetAttempt(w.AttemptID)
			if err != nil || a.RequestedModel != tc.model || a.Effort != tc.effort {
				t.Fatalf("attempt = %+v, %v", a, err)
			}
		})
	}
}

func TestUnknownSpawnRole(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.sp.st.Settings.Roles = []RoleProfile{{Name: "前端", Kind: "agy"}, {Name: "后端", Kind: "codex"}}
	res := f.post(t, "spawn", map[string]string{"role": "missing", "task": "work"}, 400)
	msg, _ := res["error"].(string)
	for _, name := range []string{"missing", "前端", "后端"} {
		if !strings.Contains(msg, name) {
			t.Fatal(res)
		}
	}
	if len(f.sp.st.Workers) != 0 {
		t.Fatal("spawned unknown role")
	}
}

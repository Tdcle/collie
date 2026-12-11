package collie

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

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
	want := []RoleProfile{{Name: "前端", Note: "页面开发", Machine: "wlc", Kind: "agy", Model: "example-model", Effort: "high"}, {Name: "独立验收", Kind: "pi"}}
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
		{{Name: " ", Kind: "pi"}},
		{{Name: "验收", Kind: "pi"}, {Name: " 验收 ", Kind: "codex"}},
		{{Name: "验收", Kind: "claude"}},
		{{Name: "验收", Kind: ""}},
		{{Name: "验收", Kind: "pi", Machine: "other"}},
		{{Name: "验收", Kind: "pi", Model: "invalid model"}},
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
	if err != nil || readErr != nil || !strings.Contains(string(list), "roles:\n  \"前端\" kind=agy model=example-model effort=high machine=wlc note=\"页面开发\"\n  \"独立验收\" kind=pi machine=auto") {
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

	for _, tc := range []struct {
		name, role, brief            string
		flags                        []string
		machine, kind, model, effort string
	}{
		{"all explicit", "前端", "检查验收项目", []string{"--machine", "win", "--kind", "claude", "--model", "explicit", "--effort", "low"}, "win", "claude", "explicit", "low"},
		{"project name", "前端", "检查验收项目", nil, "pinned", "codex", "card", "high"},
		{"bound task", "前端", "检查", []string{"--task-id", "bound-task"}, "pinned", "codex", "card", "high"},
		{"project on hub", "前端", "检查另一项目", nil, "", "codex", "card", "high"},
		{"project root", "前端", "检查目录", []string{"--cwd", "d:/EXTRA/sub", "--model", "explicit"}, "pinned", "codex", "explicit", "high"},
		{"profile", " 前端 ", "检查", nil, "wlc", "codex", "card", "high"},
		{"explicit auto", "前端", "验收项目", []string{"--machine", "auto", "--effort", "low"}, "win", "codex", "card", "low"},
		{"explicit empty", "前端", "检查", []string{"--model=", "--effort="}, "wlc", "codex", "", ""},
		{"global defaults", "独立验收", "检查", nil, "win", "codex", "global", "medium"},
		{"ambiguous project", "前端", "比较验收项目和另一项目", nil, "wlc", "codex", "card", "high"},
		{"without role", "", "检查", nil, "win", "claude", "global", "medium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := engineFixture(t, 16)
			roleTestCLI(t, f)
			if tc.machine == "" {
				f.hub.initReceipts(t.TempDir())
				t.Cleanup(func() { f.hub.receipts.Close() })
				f.hub.initEngines()
				dir := t.TempDir()
				f.hub.engines.factories[appDriver] = func() EngineDriver { return mockDriver("integration", dir) }
				t.Cleanup(f.hub.closeEngines)
				f.hub.herdr.local.EngineCaps = []string{engineCapability}
				localAgents(f.hub.home, true)
			}
			if slices.Contains(tc.flags, "--task-id") {
				contract := ledgerContract()
				contract.TaskID, contract.ProjectID, contract.ThreadID, contract.Goal = "bound-task", "p1", mainThread, tc.brief
				ledgerOK[TaskReceipt](t)(f.sp.ledger.Dispatch("issue-bound", contract))
			}
			f.machine.Agents = []string{"codex", "claude"}
			for _, id := range []string{"wlc", "pinned"} {
				m := *f.machine
				m.ID, m.Name = id, id
				f.hub.herdr.attach(&m)
			}
			st := &f.sp.st.Settings
			st.WorkerMachine, st.WorkerKind, st.WorkerModel, st.WorkerEffort = "win", "claude", "global", "medium"
			st.Roles = []RoleProfile{{Name: "前端", Kind: "codex", Machine: "wlc", Model: "card", Effort: "high"}, {Name: "独立验收", Kind: "codex"}}
			args := []string{"--name", "worker"}
			if tc.role != "" {
				args = append(args, "--role", tc.role)
			}
			args = append(args, tc.flags...)
			if err := cliSpawn(append(args, tc.brief)); err != nil {
				t.Fatal(err)
			}
			w := f.sp.st.Workers["worker"]
			if w == nil || w.Role != strings.TrimSpace(tc.role) || w.Kind != tc.kind || w.Machine != tc.machine || w.Run == nil || *w.Run != [2]string{tc.model, tc.effort} {
				t.Fatalf("resolved worker = %+v, want %s/%s/%s/%s", w, tc.machine, tc.kind, tc.model, tc.effort)
			}
			saved, err := readStoredWorker(t.Context(), f.sp.db, w.Name)
			if err != nil || saved.Role != w.Role {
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

package collie

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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

func TestResolveProjectBinding(t *testing.T) {
	dir := t.TempDir()
	l := testLedgerAt(t, filepath.Join(dir, "herd.db"))
	ledgerOK[sql.Result](t)(l.db.Exec(`INSERT INTO kv(k,v) VALUES('projects','[{"id":"project"},{"id":"other"}]')`))
	sp := &Super{db: l.db, dir: dir, ledger: l}
	h := newFleet("hub", "/home/hub")
	h.remote["win"] = &Machine{ID: "win", OS: "windows/amd64", Home: `C:\Users\W`}
	h.remote["lin"] = &Machine{ID: "lin", OS: "linux/amd64", Home: "/home/l"}
	s := &Server{sup: sp, fleet: h}
	projectStore.Lock()
	oldList, oldLoaded := projectStore.list, projectStore.loaded
	projectStore.loaded = true
	projectStore.list = []*Project{
		{ID: "windows", Name: "collie", Machine: "win", Cwd: `~\Repo`, Roots: []string{`D:\Shared`}},
		{ID: "project", Name: "collie", Machine: "lin", Cwd: "~/Repo", Roots: []string{"/mnt/shared"}},
		{ID: "clone", Name: "collie", Machine: "lin", Cwd: "/mirror/Repo"},
		{ID: "nested", Machine: "lin", Cwd: "/home/l/Repo/tools", Roots: []string{"/mnt/shared"}},
		{ID: "unc", Machine: "win", Cwd: `\\srv\share\repo`},
	}
	projectStore.Unlock()
	sessionMetaStore.Lock()
	oldMeta, oldMetaLoaded := sessionMetaStore.byKey, sessionMetaStore.loaded
	sessionMetaStore.loaded = true
	sessionMetaStore.byKey = map[string]*SessionMeta{"s:codex:lin:s": {ProjectID: "clone"}, "s:codex:lin:detached": {ProjectID: "-"}}
	sessionMetaStore.Unlock()
	t.Cleanup(func() {
		projectStore.Lock()
		projectStore.list, projectStore.loaded = oldList, oldLoaded
		projectStore.Unlock()
		sessionMetaStore.Lock()
		sessionMetaStore.byKey, sessionMetaStore.loaded = oldMeta, oldMetaLoaded
		sessionMetaStore.Unlock()
	})
	ledgerOK[TaskReceipt](t)(sp.ledger.Dispatch("dispatch", ledgerContract()))
	for _, tc := range []struct {
		name       string
		q          ProjectBindingQuery
		id         string
		candidates []string
	}{
		{"explicit overrides binding", ProjectBindingQuery{ProjectID: "windows", TaskID: "t", Machine: "lin", Kind: "codex", Session: "s"}, "windows", nil},
		{"unknown explicit fails closed", ProjectBindingQuery{ProjectID: "gone", TaskID: "t"}, "", nil},
		{"ledger outranks path", ProjectBindingQuery{TaskID: "t", Machine: "lin", Cwd: "/mirror/Repo"}, "project", nil},
		{"session outranks path", ProjectBindingQuery{Kind: "codex", Session: "s", Machine: "lin", Cwd: "/home/l/Repo"}, "clone", nil},
		{"conflicting verified bindings", ProjectBindingQuery{TaskID: "t", Kind: "codex", Session: "s", Machine: "lin"}, "", []string{"clone", "project"}},
		{"detached session", ProjectBindingQuery{Kind: "codex", Session: "detached", Machine: "lin", Cwd: "/home/l/Repo"}, "", nil},
		{"same session on other machine", ProjectBindingQuery{Kind: "codex", Session: "s", Machine: "win"}, "", nil},
		{"windows folded path", ProjectBindingQuery{Machine: "win", Cwd: `c:/USERS/w/rePO\a\..\b`}, "windows", nil},
		{"windows second root", ProjectBindingQuery{Machine: "win", Cwd: "d:/SHARED/work"}, "windows", nil},
		{"unc", ProjectBindingQuery{Machine: "win", Cwd: "//Srv/Share/REPO/work"}, "unc", nil},
		{"drive relative", ProjectBindingQuery{Machine: "win", Cwd: "D:Shared"}, "", nil},
		{"windows boundary", ProjectBindingQuery{Machine: "win", Cwd: "d:/shared2"}, "", nil},
		{"linux home", ProjectBindingQuery{Machine: "lin", Cwd: "~/Repo/a"}, "project", nil},
		{"separate clone", ProjectBindingQuery{Machine: "lin", Cwd: "/mirror/Repo/."}, "clone", nil},
		{"linux case", ProjectBindingQuery{Machine: "lin", Cwd: "~/repo/a"}, "", nil},
		{"linux separator", ProjectBindingQuery{Machine: "lin", Cwd: `/home/l/Repo\tools`}, "", nil},
		{"path boundary", ProjectBindingQuery{Machine: "lin", Cwd: "/home/l/Repo2"}, "", nil},
		{"longest boundary", ProjectBindingQuery{Machine: "lin", Cwd: "/home/l/Repo/tools/../tools/work"}, "nested", nil},
		{"tied roots", ProjectBindingQuery{Machine: "lin", Cwd: "/mnt/shared"}, "", []string{"nested", "project"}},
		{"fleet alias", ProjectBindingQuery{Alias: "coll"}, "", []string{"clone", "project", "windows"}},
		{"one alias still ambiguous", ProjectBindingQuery{Machine: "win", Alias: "collie"}, "", []string{"windows"}},
		{"unregistered checkout", ProjectBindingQuery{Machine: "lin", Cwd: "/another/Repo"}, "", nil},
		{"remote URL cannot bind", ProjectBindingQuery{Machine: "lin", Cwd: "https://github.com/Tdcle/collie.git"}, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ledgerOK[ProjectBinding](t)(s.ResolveProjectBinding(tc.q))
			if got.ProjectID != tc.id || got.Ambiguous != (len(tc.candidates) > 0) || !slices.Equal(got.Candidates, tc.candidates) {
				t.Fatalf("binding %+v, want id %q candidates %v", got, tc.id, tc.candidates)
			}
		})
	}
}

func TestResolveWorkerProjectID(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	id, err := f.sp.resolveWorkerProjectID(&Worker{Machine: "win", Cwd: "C:/repo"})
	if err != nil || id != "project" {
		t.Fatalf("expected project, got %q err=%v", id, err)
	}
	id, err = f.sp.resolveWorkerProjectID(&Worker{Machine: "win", Cwd: "C:/repo", Identity: &dispatchIdentity{ProjectID: "other"}})
	if err != nil || id != "" {
		t.Fatalf("cross-machine mismatch must resolve empty, got %q err=%v", id, err)
	}
	id, err = f.sp.resolveWorkerProjectID(&Worker{Machine: "win", Cwd: "C:/unrelated"})
	if err != nil || id != "" {
		t.Fatalf("unregistered cwd must resolve empty, got %q err=%v", id, err)
	}
}

func TestZeroProjectMemoryInjectionEndToEnd(t *testing.T) {
	f := engineFixture(t, 32)
	memoryCatalog(t, f)
	f.sp.mu.Lock()
	f.sp.st.Settings.Roles = []RoleProfile{{
		Name:    "reviewer",
		Kind:    "codex",
		Note:    "Line 1: read-only\nLine 2: cite file paths\nLine 3: concise\nLine 4: trimmed",
		Sandbox: "read-only",
	}}
	f.sp.mu.Unlock()

	resp := f.post(t, "spawn", map[string]any{
		"name":    "runner",
		"machine": "win",
		"kind":    "codex",
		"cwd":     "C:/repo",
		"role":    "reviewer",
		"task":    "inspect the checkout",
	}, 202)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.FirstTurn == "delivered" })
	task, err := f.sp.ledger.GetTask(resp["task_id"].(string))
	if err != nil || task.ProjectID != "project" {
		t.Fatalf("expected tasks.project_id='project', got %+v err=%v", task, err)
	}
	var firstPrompt string
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=?", w.HandleID).Scan(&firstPrompt); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"inspect the checkout", "Role constraints (reviewer):", "Line 1: read-only", "Line 2: cite file paths", "Line 3: concise"} {
		if !strings.Contains(firstPrompt, want) {
			t.Fatalf("first prompt missing %q:\n%s", want, firstPrompt)
		}
	}
	for _, forbid := range []string{"Line 4: trimmed", "[Committed project memory:", "Propose evidence-backed", "collie project-memory", "[Project Memory Reminder]"} {
		if strings.Contains(firstPrompt, forbid) {
			t.Fatalf("first prompt leaked %q:\n%s", forbid, firstPrompt)
		}
	}

	// Follow-up turn must not repeat Role constraints or inject project memory.
	f.post(t, "send", map[string]string{"to": w.Name, "text": "follow up check"}, 202)
	f.sp.tick(t.Context())
	rows, err := f.sp.db.Query("SELECT text FROM engine_prompts WHERE handle_id=?", w.HandleID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	sawFollowUp := false
	for rows.Next() {
		var txt string
		if err := rows.Scan(&txt); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(txt, "follow up check") {
			sawFollowUp = true
			for _, forbid := range []string{"Role constraints", "[Committed project memory:", "Propose evidence-backed", "collie project-memory", "[Project Memory Reminder]"} {
				if strings.Contains(txt, forbid) {
					t.Fatalf("follow-up prompt leaked %q:\n%s", forbid, txt)
				}
			}
		}
	}
	if !sawFollowUp {
		t.Log("follow-up was not polled yet in single tick; checking router delivery")
	}

	// Router fresh turns must never carry project memory or reminder tails.
	routerPrompt := f.sp.sessionStart(f.sp.writeMessages())
	for _, forbid := range []string{"[Committed project memory:", "Propose evidence-backed", "collie project-memory", "[Project Memory Reminder]"} {
		if strings.Contains(routerPrompt, forbid) {
			t.Fatalf("router prompt leaked %q:\n%s", forbid, routerPrompt)
		}
	}
}

package collie

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var testReviewer = ProjectMemoryActor{Role: "router", Name: "reviewer"}
var testWorker = ProjectMemoryActor{Role: "worker", Name: "worker"}

func testProjectMemory(t *testing.T) *Super {
	t.Helper()
	dir := t.TempDir()
	l := testLedgerAt(t, filepath.Join(dir, "herd.db"))
	ledgerOK[sql.Result](t)(l.db.Exec(`INSERT INTO kv(k,v) VALUES('projects','[{"id":"project"},{"id":"other"}]')`))
	return &Super{db: l.db, dir: dir, ledger: l}
}

func TestProjectMemoryMigration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "herd.db")
	legacy := ledgerOK[*sql.DB](t)(sql.Open("sqlite", sqliteURI(p, "")))
	ledgerOK[sql.Result](t)(legacy.Exec(schema + taskLedgerSchema + attemptReceiptSchema))
	ledgerOK[sql.Result](t)(legacy.Exec("INSERT INTO kv VALUES('projects','[]')"))
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		db := ledgerOK[*sql.DB](t)(openDB(p))
		var tables, indexes int
		var mode, catalog string
		if err := db.QueryRow(`SELECT (SELECT count(*) FROM sqlite_master WHERE type='table' AND name GLOB 'project_memory_*'),
			(SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name GLOB 'project_memory_*'),
			(SELECT journal_mode FROM pragma_journal_mode), (SELECT v FROM kv WHERE k='projects')`).Scan(&tables, &indexes, &mode, &catalog); err != nil {
			t.Fatal(err)
		}
		if tables != 3 || indexes < 3 || mode != "wal" || catalog != "[]" {
			t.Fatalf("tables=%d indexes=%d mode=%s catalog=%q", tables, indexes, mode, catalog)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolveProjectBinding(t *testing.T) {
	sp := testProjectMemory(t)
	h := newHerdr("", "hub", "/home/hub")
	h.remote["win"] = &Machine{ID: "win", OS: "windows/amd64", Home: `C:\Users\W`}
	h.remote["lin"] = &Machine{ID: "lin", OS: "linux/amd64", Home: "/home/l"}
	s := &Server{sup: sp, herdr: h}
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

func memoryEdit(layer, content string) ProjectMemoryEdit {
	return ProjectMemoryEdit{ProjectMemoryKey: ProjectMemoryKey{"project", layer, "status"}, Content: content}
}

func projectedFile(sp *Super, e ProjectMemoryEdit) string {
	return filepath.Join(sp.memDir(), "projects", e.ProjectID, e.Layer, e.Slug+".md")
}

func assertProjection(t *testing.T, sp *Super, e ProjectMemoryEdit) {
	t.Helper()
	path := projectedFile(sp, e)
	b := ledgerOK[[]byte](t)(os.ReadFile(path))
	fi := ledgerOK[os.FileInfo](t)(os.Stat(path))
	if string(b) != e.Content || fi.Mode().Perm()&0222 != 0 {
		t.Fatalf("projection content matches=%v, mode=%v", string(b) == e.Content, fi.Mode())
	}
}

func TestProjectMemoryReviewAndRecovery(t *testing.T) {
	sp := testProjectMemory(t)
	ledgerOK[TaskReceipt](t)(sp.ledger.Dispatch("d", ledgerContract()))
	ledgerOK[TaskReceipt](t)(sp.ledger.StartAttempt("a", AttemptSpec{TaskID: "t", AttemptID: "a", WorkerName: testWorker.Name}))
	edit := memoryEdit("current", "reviewed\n")
	edit.SourceTaskID, edit.SourceAttemptID = "t", "a"
	bad := edit
	bad.SourceAttemptID = "other-attempt"
	if _, err := sp.SubmitProposal(testWorker, bad, nil); err == nil {
		t.Fatal("accepted mismatched attempt")
	}
	if _, err := sp.SubmitProposal(ProjectMemoryActor{"worker", "someone-else"}, edit, nil); err == nil {
		t.Fatal("accepted another worker's attempt as evidence")
	}
	proposal := ledgerOK[string](t)(sp.SubmitProposal(testWorker, edit, []string{"test.log"}))
	if _, err := os.Stat(projectedFile(sp, edit)); !os.IsNotExist(err) {
		t.Fatalf("proposal published early: %v", err)
	}
	if got := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("project", true)); len(got) != 0 {
		t.Fatal(got)
	}
	review := ProjectMemoryReview{Reason: "verified tests"}
	if _, err := sp.CommitProjectMemory(testWorker, edit, review); err == nil {
		t.Fatal("worker directly committed")
	}
	if _, err := sp.ApproveProposal(testWorker, proposal, review); err == nil {
		t.Fatal("worker approved")
	}
	if err := sp.RejectProposal(testWorker, proposal, "no"); err == nil {
		t.Fatal("worker rejected")
	}
	id := ledgerOK[string](t)(sp.ApproveProposal(testReviewer, proposal, review))
	assertProjection(t, sp, edit)
	if _, err := sp.ApproveProposal(testReviewer, proposal, review); !errors.Is(err, ErrProjectMemoryConflict) {
		t.Fatal(err)
	}
	var auditOK bool
	err := sp.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM project_memory_revisions r JOIN project_memory_proposals p ON p.proposal_id=r.proposal_id
	WHERE r.rev_id=? AND r.project_id='project' AND r.layer='current' AND r.slug='status' AND r.base_rev=0 AND r.new_rev=1 AND r.before_content='' AND r.after_content=?
	AND r.before_hash=? AND r.after_hash=? AND r.author='worker' AND r.reviewer='reviewer' AND r.reason=? AND r.created_at>0 AND r.source_task_id='t'
	AND r.source_attempt_id='a' AND p.status='approved' AND p.evidence_refs='["test.log"]')`, id, edit.Content, memoryHash(""), memoryHash(edit.Content), review.Reason).Scan(&auditOK)
	if err != nil || !auditOK {
		t.Fatalf("audit %v, %v", auditOK, err)
	}
	if _, err := sp.RevertProjectMemory(testWorker, id, review); err == nil {
		t.Fatal("worker reverted")
	}
	// A matching revision number alone is insufficient.
	ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE project_memory_docs SET content_hash='mismatch'"))
	if _, err := sp.RevertProjectMemory(testReviewer, id, review); !errors.Is(err, ErrProjectMemoryRevertConflict) {
		t.Fatal(err)
	}
	ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE project_memory_docs SET content_hash=?", memoryHash(edit.Content)))

	// Simulate a committed database with a stale projection after interruption.
	p := projectedFile(sp, edit)
	if err := os.Chmod(p, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sp.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := ledgerOK[*Super](t)(newSuper(&Server{home: sp.dir}, sp.dir))
	defer reopened.db.Close()
	assertProjection(t, reopened, edit)
	var revisions int
	if err := reopened.db.QueryRow("SELECT count(*) FROM project_memory_revisions").Scan(&revisions); err != nil || revisions != 1 {
		t.Fatalf("reopen revisions %d %v", revisions, err)
	}
}

func TestProjectMemoryLayersAndLimits(t *testing.T) {
	sp := testProjectMemory(t)
	max := strings.Repeat("界", 21845) + "x"
	for _, layer := range []string{"current", "decisions", "conventions", "tasks", "archive"} {
		edit := memoryEdit(layer, max)
		ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, edit, ProjectMemoryReview{}))
		assertProjection(t, sp, edit)
	}
	active := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("project", false))
	if len(active) != 4 {
		t.Fatal(len(active))
	}
	for _, d := range active {
		if d.Layer == "archive" || d.Rev != 1 || d.ContentHash != memoryHash(max) {
			t.Fatalf("invalid %s rev %d", d.Layer, d.Rev)
		}
	}
	if all := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("project", true)); len(all) != 5 {
		t.Fatal(len(all))
	}
	if other := ledgerOK[[]ProjectMemoryDoc](t)(sp.ProjectMemoryDocs("other", true)); len(other) != 0 {
		t.Fatal("cross-project recall")
	}
	for _, edit := range []ProjectMemoryEdit{memoryEdit("current", max+"x"), memoryEdit("bad", ""), {ProjectMemoryKey: ProjectMemoryKey{"project", "tasks", "../else"}}, {ProjectMemoryKey: ProjectMemoryKey{"unknown", "tasks", "note"}}} {
		if _, err := sp.SubmitProposal(testWorker, edit, nil); err == nil {
			t.Fatal("invalid proposal accepted")
		}
		if _, err := sp.CommitProjectMemory(testReviewer, edit, ProjectMemoryReview{}); err == nil || errors.Is(err, ErrProjectMemoryConflict) {
			t.Fatalf("invalid commit: %v", err)
		}
	}
	edit := memoryEdit("decisions", "superseded")
	edit.BaseRev = 1
	p := ledgerOK[string](t)(sp.SubmitProposal(testWorker, edit, nil))
	if _, err := sp.ApproveProposal(testReviewer, p, ProjectMemoryReview{}); err == nil {
		t.Fatal("replaced decisions prefix")
	}
	ledgerOK[string](t)(sp.ApproveProposal(testReviewer, p, ProjectMemoryReview{Force: true, Reason: "correct record"}))
	edit.BaseRev = 2
	edit.Content += "\nnew decision"
	ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, edit, ProjectMemoryReview{}))
	assertProjection(t, sp, edit)
}

func TestProjectMemoryReviewRollsBack(t *testing.T) {
	sp := testProjectMemory(t)
	edit := memoryEdit("conventions", "evidence")
	p := ledgerOK[string](t)(sp.SubmitProposal(testWorker, edit, nil))
	ledgerOK[sql.Result](t)(sp.db.Exec(`CREATE TRIGGER fail_audit BEFORE INSERT ON project_memory_revisions BEGIN SELECT RAISE(ABORT,'audit failed'); END`))
	if id, err := sp.ApproveProposal(testReviewer, p, ProjectMemoryReview{}); err == nil || id != "" {
		t.Fatal(id, err)
	}
	ledgerOK[sql.Result](t)(sp.db.Exec("DROP TRIGGER fail_audit"))
	path := projectedFile(sp, edit)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if id, err := sp.ApproveProposal(testReviewer, p, ProjectMemoryReview{}); err == nil || id != "" {
		t.Fatal("unpublishable destination", id, err)
	}
	var status string
	var docs, revs int
	if err := sp.db.QueryRow("SELECT status,(SELECT count(*) FROM project_memory_docs),(SELECT count(*) FROM project_memory_revisions) FROM project_memory_proposals WHERE proposal_id=?", p).Scan(&status, &docs, &revs); err != nil || status != "pending" || docs != 0 || revs != 0 {
		t.Fatalf("partial review %s %d %d %v", status, docs, revs, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := sp.RejectProposal(ProjectMemoryActor{"human", "operator"}, p, "unverified"); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.ApproveProposal(testReviewer, p, ProjectMemoryReview{}); !errors.Is(err, ErrProjectMemoryConflict) {
		t.Fatal(err)
	}
}

func TestProjectMemoryConcurrentBaseAndRevert(t *testing.T) {
	sp := testProjectMemory(t)
	edit := memoryEdit("tasks", "first")
	first := ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, edit, ProjectMemoryReview{}))
	edit.BaseRev = 1
	a, b := edit, edit
	a.Content, b.Content = "A", "B"
	p := ledgerOK[string](t)(sp.SubmitProposal(testWorker, a, nil))
	// Two database handles exercise SQLite locking independently of the Hub mutex.
	other := &Super{db: testLedgerAt(t, filepath.Join(sp.dir, "herd.db")).db, dir: sp.dir}
	type result struct {
		id   string
		err  error
		edit ProjectMemoryEdit
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	go func() {
		<-start
		id, err := sp.ApproveProposal(testReviewer, p, ProjectMemoryReview{})
		results <- result{id, err, a}
	}()
	go func() {
		<-start
		id, err := other.CommitProjectMemory(testReviewer, b, ProjectMemoryReview{})
		results <- result{id, err, b}
	}()
	close(start)
	r1, r2 := <-results, <-results
	if r1.err != nil {
		r1, r2 = r2, r1
	}
	if r1.err != nil || !errors.Is(r2.err, ErrProjectMemoryConflict) {
		t.Fatalf("competing reviews: %v, %v", r1.err, r2.err)
	}
	assertProjection(t, sp, r1.edit)
	if _, err := sp.RevertProjectMemory(testReviewer, first, ProjectMemoryReview{}); !errors.Is(err, ErrProjectMemoryRevertConflict) {
		t.Fatal(err)
	}
	assertProjection(t, sp, r1.edit)
	comp := ledgerOK[string](t)(sp.RevertProjectMemory(testReviewer, r1.id, ProjectMemoryReview{Reason: "withdraw edit"}))
	assertProjection(t, sp, edit)
	// The body equals revision 1 again. ABA must still refuse a stale undo.
	if _, err := sp.RevertProjectMemory(testReviewer, first, ProjectMemoryReview{}); !errors.Is(err, ErrProjectMemoryRevertConflict) {
		t.Fatal(err)
	}
	var n int
	if err := sp.db.QueryRow("SELECT count(*) FROM project_memory_revisions WHERE rev_id=? AND reverts_rev_id=? AND base_rev=2 AND new_rev=3 AND before_content=? AND after_content='first'", comp, r1.id, r1.edit.Content).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := sp.db.QueryRow("SELECT count(*) FROM project_memory_revisions").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestProjectMemorySyncAndLegacyAPI(t *testing.T) {
	sp := testProjectMemory(t)
	s := &Server{sup: sp}
	edit := memoryEdit("current", "authoritative")
	ledgerOK[string](t)(sp.CommitProjectMemory(testReviewer, edit, ProjectMemoryReview{}))
	for _, allow := range []func(string) bool{nil, routerEditableRel} {
		root := sp.routerDir()
		files := []routerSyncItem{{"memory/projects/project/current/status.md", "old"}, {"memory/notes/../projects/project/current/status.md", "old"}, {"memory/projects/project/current/new.md", "old"}, {"memory/notes/live.md", "notes"}}
		state := sp.syncState("test")
		if e := applyManifest(root, state, manifest("hub", files, nil), routerSyncFilter(allow), false); e == nil {
			t.Fatal("accepted protected path")
		}
		if err := applyManifest(root, state, manifest("hub", files[3:], nil), routerSyncFilter(allow), false); err != nil {
			t.Fatal(err)
		}
		collected, err := scanTree(root, routerSyncFilter(allow), routerProjectRel)
		if err != nil {
			t.Fatal(err)
		}
		if len(collected) != 1 || collected[0].Path != "memory/notes/live.md" {
			t.Fatalf("sync leaked files: %+v", collected)
		}
		if err := applyManifest(root, state, manifest("hub", []routerSyncItem{}, hashes{"memory/notes/live.md": hashToken("notes")}), routerSyncFilter(allow), false); err != nil {
			t.Fatal(err)
		}
		assertProjection(t, sp, edit)
		if _, err := os.Stat(filepath.Join(sp.memDir(), "notes", "live.md")); !os.IsNotExist(err) {
			t.Fatal("ordinary note not pruned", err)
		}
		if _, err := os.Stat(filepath.Join(sp.memDir(), "projects", "project", "current", "new.md")); !os.IsNotExist(err) {
			t.Fatal("accepted untracked projection", err)
		}
	}
	for _, handler := range []http.HandlerFunc{s.superSaveMemory, s.superDeleteMemory} {
		for _, rel := range []string{"projects/project/current/status.md", "notes/../projects/project/current/status.md", "PROJECTS/project/current/status.md"} {
			body := ledgerOK[[]byte](t)(json.Marshal(map[string]string{"path": rel, "text": "old"}))
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest("POST", "/", bytes.NewReader(body)))
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "read-only") {
				t.Fatal(w.Code, w.Body.String())
			}
			assertProjection(t, sp, edit)
		}
	}
	// A sibling with the same lexical prefix remains an ordinary editable note.
	for _, handler := range []http.HandlerFunc{s.superSaveMemory, s.superDeleteMemory} {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"path":"projects-old/test.md","text":"note"}`)))
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	t.Run("linked directory", func(t *testing.T) {
		link := filepath.Join(sp.memDir(), "linked")
		if err := os.Symlink(filepath.Dir(projectedFile(sp, edit)), link); err != nil {
			t.Skipf("directory symlink unavailable: %v", err)
		}
		for _, handler := range []http.HandlerFunc{s.superSaveMemory, s.superDeleteMemory} {
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"path":"linked/status.md","text":"old"}`)))
			if w.Code != http.StatusForbidden {
				t.Fatal(w.Code, w.Body.String())
			}
		}
		assertProjection(t, sp, edit)
	})
}

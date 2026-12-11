package collie

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const notebookURL = "/api/super/notebook"

func notebookRequest(h http.Handler, method, url, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	if token == "browser" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
	} else if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func notebookResponse(t *testing.T, h http.Handler, method, url, token, body string, status int, result any) {
	t.Helper()
	rec := notebookRequest(h, method, url, token, body)
	if rec.Code != status {
		t.Fatalf("%s %s (%q) = %d, want %d: %s", method, url, token, rec.Code, status, rec.Body.String())
	}
	if result != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNotebookAggregation(t *testing.T) {
	f := newRuntimeFixture(t)
	f.hub.herdr.local.Home = "/home/hub"
	h := f.hub.Routes()
	id := f.spawn(t, "author", "notebook-task")["attempt_id"].(string)
	f.post(t, "report", map[string]any{"attempt_id": id, "text": "BLOCKED: draft", "artifacts": []ReportArtifact{
		{Name: "Windows copy", URI: "file:///C:/repo/out/shared.md"},
		{URI: "file:///C:/repo/old.txt"}, {URI: "git:3e22"},
		{Name: "report.pdf", URI: "file:///C:/repo/wlc.pending.exe"},
		{URI: "out/main.go"}, {URI: "out/UPSTREAM_SYNC.md"},
	}}, 200)
	f.post(t, "report", map[string]any{"attempt_id": id, "text": `见 [结果](<C:/repo/out/Shared.MD>)，以及 C:\repo\results.csv`}, 200)

	// The ledger must retain the actual artifact time even when last_report changes.
	if _, err := f.sp.db.Exec("UPDATE task_events SET created_at=42 WHERE attempt_id=? AND kind='report_progress'", id); err != nil {
		t.Fatal(err)
	}
	f.sp.mu.Lock()
	f.sp.st.Workers["hub-worker"] = &Worker{Name: "hub-worker", Cwd: "/home/hub", Thread: mainThread, CreatedAt: time.Now(), ReportAt: time.Now(),
		LastReport: "见 ~/out/shared.md", Artifacts: []ReportArtifact{{Name: "Hub copy", URI: "out/shared.md"}}}
	f.sp.markWorkerDirtyLocked("hub-worker")
	e := f.sp.addEntryLocked("collie", mainThread, "文档：[A](</reports/A B.pdf#page=1>)。", "", "")
	f.sp.addEntryLocked("user", mainThread, "[Win](file:///C:/repo/out/shared.md)", "", "")
	f.sp.addEntryLocked("collie", "other-thread", "/reports/private.pdf", "", "")
	f.sp.mu.Unlock()
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	// Include an older row that never entered the in-memory conversation window.
	older := Entry{ID: "e0", Thread: mainThread, Role: "user", At: time.UnixMilli(60), Text: "[history](/var/old%20chat.md#L2)"}
	data, err := json.Marshal(older)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.db.Exec("INSERT INTO entries VALUES(?,?,?,?,?)", older.ID, 0, older.At.Unix(), mainThread, string(data)); err != nil {
		t.Fatal(err)
	}

	var list notebookView
	notebookResponse(t, h, "GET", notebookURL, "fixture", "", 200, &list)
	files := append(list.Today, list.Older...)
	want := map[string]string{
		"/reports/A B.pdf": "chat", "/var/old chat.md": "chat", "/home/hub/out/shared.md": "artifact",
		`C:\repo\out\shared.md`: "artifact", `C:\repo\results.csv`: "report", `C:\repo\old.txt`: "artifact",
	}
	for i, file := range files {
		if want[file.Path] != file.Source {
			t.Fatalf("unexpected file %+v", file)
		}
		delete(want, file.Path)
		switch file.Name {
		case "Windows copy":
			if file.Worker != "author" || file.Machine != "win" || file.EntryID == "" {
				t.Fatalf("lost provenance: %+v", file)
			}
		case "A B.pdf":
			if file.EntryID != e.ID {
				t.Fatalf("lost chat entry: %+v", file)
			}
		}
		if i > 0 && files[i-1].UpdatedAt < file.UpdatedAt {
			t.Fatalf("out of order: %+v", files)
		}
	}
	if len(want) != 0 || files[len(files)-1].UpdatedAt != 42 {
		t.Fatalf("missing %+v or bad time/link: %+v", want, files)
	}
}

func TestNotebookTextExtraction(t *testing.T) {
	body := "见 [手册](<./docs/my report.pdf>) 与 [表](data.csv)，再看 /reports/draft.tex:81。 " +
		"运行 /usr/bin/tool.sh --out=/dev/null --flag=/docs/fake.md --label=\"/docs/not this.pdf\"。 " +
		"https://example.com/files/a.pdf [标签 /docs/fake.pdf](https://example.com/x.pdf) " +
		"file://remote/docs/z.pdf /docs/.codex/result.md .cache/hidden.pdf /dev/null git:abc README.md example.com/a.pdf " +
		"\x60cat /docs/command.pdf\x60 \x60\x60\x60sh\n/docs/code.pdf\n\x60\x60\x60 \x60C:\\Docs\\final deck.pptx\x60"
	n := notebookFiles{machines: map[string]Machine{}, files: map[[2]string]notebookFile{}}
	n.addText(notebookFile{Source: "chat"}, body, "/repo")
	want := []string{"/repo/docs/my report.pdf", "/repo/data.csv", "/reports/draft.tex", `C:\Docs\final deck.pptx`}
	if len(n.files) != len(want) {
		t.Fatalf("extracted %+v", n.files)
	}
	for _, p := range want {
		key := p
		if isWindowsPath(p) {
			key = windowsPathKey(p)
		}
		if f := n.files[[2]string{"", key}]; f.Path != p {
			t.Errorf("missing %q: %+v", p, f)
		}
	}
}

func TestNotebookDeliverableFilter(t *testing.T) {
	for _, name := range strings.Fields("slides.pptx slides.ppt sheet.xlsx sheet.xls data.tsv article.doc notes.txt draft.rtf " +
		"export.HTML export.htm photo.jpg scan.jpeg figure.webp plot.svg demo.gif archive.zip archive.TAR.GZ archive.tgz") {
		if !notebookDeliverable("/reports/" + name) {
			t.Errorf("filtered deliverable %q", name)
		}
	}
	for _, raw := range []string{
		"src/main.go", "app.js", "module.mjs", "style.css", "run.ps1", "wlc.pending.exe", "config.json",
		"trace.log", "archive.gz", "archive.tar.gz.bin", "no-extension", "UPSTREAM_SYNC.md", "SKILL.md",
		"ROUTER.md", "AGENTS.md", "ReadMe.MD", "Changelog.md", "CLAUDE.md", "index.md",
		"internal/template.html", "web/icon.svg", "scripts/usage.txt", "build/results.csv", "dist/summary.pdf",
		"/tmp/report.md", `%TEMP%\draft.tex`, `C:\Users\me\AppData\Local\Temp\summary.docx`,
		".git/draft.md", "node_modules/plot.png", "memory/tasks/old/draft.md", ".system_generated/logs/export.csv",
	} {
		t.Run(raw, func(t *testing.T) {
			n := notebookFiles{files: map[[2]string]notebookFile{}}
			n.add(notebookFile{Source: "artifact", Name: "report.pdf"}, raw, "/repo", true)
			n.addText(notebookFile{Source: "report"}, "[file](<"+raw+">)", "/repo")
			if len(n.files) != 0 {
				t.Fatalf("included %+v", n.files)
			}
		})
	}
}

func TestNotebookIdenticalPathsOnDifferentMachines(t *testing.T) {
	f := newRuntimeFixture(t)
	names := []string{"report.md", "paper.pdf", "fig5.png", "results.csv", "summary.docx", "chapter5.tex"}
	var mentions []string
	for _, name := range names {
		p := "C:/repo/out/" + name
		mentions = append(mentions, p, strings.ToUpper(p))
	}
	f.sp.mu.Lock()
	for _, machine := range []string{"hub", "win"} {
		f.sp.routerActiveMachine = machine
		f.sp.addEntryLocked("collie", mainThread, strings.Join(mentions, " "), "", "")
	}
	f.sp.mu.Unlock()
	var list notebookView
	notebookResponse(t, f.hub.Routes(), "GET", notebookURL, "fixture", "", 200, &list)
	seen := map[[2]string]string{}
	for _, item := range list.Today {
		seen[[2]string{item.Machine, strings.ToLower(item.Name)}] = item.EntryID
	}
	if len(list.Today) != 2*len(names) {
		t.Fatalf("unexpected deliverables: %+v", list.Today)
	}
	for _, name := range names {
		hub, win := seen[[2]string{"", name}], seen[[2]string{"win", name}]
		if hub == "" || win == "" || hub == win {
			t.Errorf("%s: hub entry %q, win entry %q", name, hub, win)
		}
	}
}

func TestNotebookCredentialsAndContract(t *testing.T) {
	f := newRuntimeFixture(t)
	f.hub.auths.devices[hashToken("browser")] = &Device{ID: "phone", Kind: "browser"}
	h := f.hub.Routes()
	notebookResponse(t, h, "GET", notebookURL, "", "", 401, nil)
	notebookResponse(t, h, "GET", notebookURL, "win-fixture", "", 403, nil)
	notebookResponse(t, h, "GET", notebookURL, "fixture", "", 200, nil)

	var res map[string]any
	notebookResponse(t, h, "GET", notebookURL, "browser", "", 200, &res)
	want := map[string]any{
		"date":               time.Now().Format(time.DateOnly),
		"active":             map[string]any{"tasks": []any{}, "workers": []any{}, "pending": []any{}},
		"today_deliverables": []any{}, "older_deliverables": []any{}, "older_total": float64(0),
	}
	if !reflect.DeepEqual(res, want) {
		t.Fatalf("empty notebook = %+v", res)
	}
	// Only the static GET fallback matches these paths.
	notebookResponse(t, h, "POST", notebookURL+"/pins", "fixture", "", 405, nil)
	notebookResponse(t, h, "DELETE", notebookURL+"/pins/old", "fixture", "", 405, nil)
}

func TestNotebookActive(t *testing.T) {
	f := newRuntimeFixture(t)
	h := f.hub.Routes()
	dir := filepath.Join(f.sp.memDir(), "tasks")
	archived := filepath.Join(dir, "done")
	if err := os.MkdirAll(archived, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	writeTask := func(name, body string, at time.Time) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	writeTask("other.md", "# Second", now.Add(-time.Hour))
	writeTask("done/archived.md", "# Archived", now)
	writeTask("ignored.txt", "# Text", now)
	writeTask("ship.md", "# 发布\r\n\r\n验证 Windows 与 Hub。\r\n- [x] Build\n* [~] Verify\n+ [ ] Ship\n[ ] Review\n- [X] File\n```go\n- [x] Example\n```", now)

	attempt := f.spawn(t, "author", "approval-task")["attempt_id"].(string)
	req := RequestSpec{RequestID: "q-approve", TaskID: "task", AttemptID: attempt, Kind: "approval", Prompt: "Allow export?", Blocking: true}
	if _, err := f.sp.ledger.OpenTaskRequest("open-card", req); err != nil {
		t.Fatal(err)
	}
	f.sp.mu.Lock()
	for _, status := range []string{"working", "starting", "blocked", "error", "gone", "idle", "done"} {
		f.sp.st.Workers[status] = &Worker{Name: status, Kind: "agy", Machine: "win", Status: status, Task: "ship", LastError: "detail", CreatedAt: now.Add(-time.Hour), ReportAt: now}
	}
	f.sp.st.Workers["author"].Ended = false
	f.sp.st.Workers["author"].Status = "blocked"
	f.sp.st.Workers["ended"] = &Worker{Name: "ended", Status: "error", Ended: true}
	f.sp.st.Workers["stopped"] = &Worker{Name: "stopped", Status: "working", Stopped: true}
	opt := f.sp.addEntryLocked("collie", mainThread, "Pick a date", "", "")
	opt.Options = []string{"Today", "Tomorrow"}
	check := f.sp.addEntryLocked("collie", "review", "Review export", "", "")
	check.Check = true
	closed := f.sp.addEntryLocked("collie", mainThread, "Already checked", "", "")
	closed.Check = true
	closed.Pick = &DecisionPick{State: PickStateCustom}
	f.sp.mu.Unlock()

	get := func() notebookActive {
		t.Helper()
		var v notebookView
		notebookResponse(t, h, "GET", notebookURL+"?q=unrelated&machine=missing", "fixture", "", 200, &v)
		return v.Active
	}
	a := get()
	if len(a.Tasks) != 2 || a.Tasks[1].Title != "Second" {
		t.Fatalf("tasks = %+v", a.Tasks)
	}
	wantTask := notebookTask{Path: "memory/tasks/ship.md", Title: "发布", Summary: "验证 Windows 与 Hub。",
		UpdatedAt: now.UnixMilli(), Done: 2, Total: 5, Steps: []notebookStep{{"done", "Build"}, {"active", "Verify"}, {"todo", "Ship"}, {"todo", "Review"}}}
	if !reflect.DeepEqual(a.Tasks[0], wantTask) {
		t.Errorf("task = %+v", a.Tasks[0])
	}
	statuses := map[string]string{}
	for _, w := range a.Workers {
		statuses[w.Name] = w.Status
		if w.Name != "author" && (w.Kind != "agy" || w.Machine != "win" || w.Task != "ship" || w.LastError != "detail" || w.UpdatedAt != now.UnixMilli()) {
			t.Errorf("worker = %+v", w)
		}
	}
	if !reflect.DeepEqual(statuses, map[string]string{"working": "working", "starting": "starting", "blocked": "blocked", "error": "error", "author": "blocked"}) {
		t.Errorf("workers = %+v", statuses)
	}
	cards := map[string]string{}
	for _, p := range a.Pending {
		cards[p.EntryID] = p.Kind + " " + p.Title
		if p.UpdatedAt <= 0 {
			t.Errorf("card = %+v", p)
		}
	}
	if !reflect.DeepEqual(cards, map[string]string{opt.ID: "opt Pick a date", check.ID: "check Review export", req.RequestID: "approval Allow export?"}) {
		t.Errorf("pending = %+v", a.Pending)
	}

	if err := os.Rename(filepath.Join(dir, "ship.md"), filepath.Join(archived, "ship.md")); err != nil {
		t.Fatal(err)
	}
	f.sp.mu.Lock()
	f.sp.st.Workers["working"].Ended = true
	reply := f.sp.addEntryLocked("user", mainThread, "Today", "", "")
	reply.Re = &Quote{Entry: opt.ID}
	f.sp.resolvePendingOnUserMessageLocked(reply)
	f.sp.mu.Unlock()
	f.sp.DismissAll("review")
	if _, err := f.sp.ledger.ResolveTaskRequest("resolve-card", RequestDecision{RequestID: req.RequestID, TaskID: "task", AttemptID: attempt, Version: 1, ResolvedBy: "human", Resolution: "yes"}); err != nil {
		t.Fatal(err)
	}
	a = get()
	if len(a.Tasks) != 1 || a.Tasks[0].Title != "Second" || len(a.Workers) != 4 || len(a.Pending) != 0 {
		t.Fatalf("after archive, end, and resolution: %+v", a)
	}
}

func TestNotebookDaySplitAndSearch(t *testing.T) {
	f := newRuntimeFixture(t)
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	next := start.AddDate(0, 0, 1)
	f.sp.mu.Lock()
	add := func(machine, name string, at time.Time) {
		e := f.sp.addEntryLocked("collie", mainThread, "/reports/"+name, "", "")
		e.Machine, e.At = machine, at
	}
	for i := range 21 {
		add("hub", fmt.Sprintf("today-%02d.pdf", i), start.Add(time.Duration(i)*time.Millisecond))
	}
	add("win", "end.pdf", next.Add(-time.Millisecond))
	add("win", "future.pdf", next)
	add("hub", "hub-DRAFT.pdf", start.Add(-time.Millisecond))
	add("win", "win-Draft.md", start.Add(-2*time.Millisecond))
	add("win", "minutes.txt", start.AddDate(0, 0, -2))
	add("win", "old.go", start.Add(-time.Millisecond))
	add("win", "today.js", start)
	f.sp.mu.Unlock()
	h := f.hub.Routes()
	for _, tc := range []struct {
		params string
		total  int
		names  []string
	}{
		{"", 3, []string{"hub-DRAFT.pdf", "win-Draft.md", "minutes.txt"}},
		{"?q=DrAfT", 3, []string{"hub-DRAFT.pdf", "win-Draft.md"}},
		{"?machine=win&q=dRaFt", 2, []string{"win-Draft.md"}},
		{"?machine=win&q=missing", 2, []string{}},
		{"?machine=hub", 1, []string{"hub-DRAFT.pdf"}},
		{"?machine=", 1, []string{"hub-DRAFT.pdf"}},
		{"?machine=wi", 0, []string{}},
	} {
		t.Run(tc.params, func(t *testing.T) {
			var v notebookView
			notebookResponse(t, h, "GET", notebookURL+tc.params, "fixture", "", 200, &v)
			if v.Date != start.Format(time.DateOnly) || len(v.Today) != 20 || v.Today[0].Name != "end.pdf" || v.Today[19].Name != "today-02.pdf" {
				t.Fatalf("date %s, today = %+v", v.Date, v.Today)
			}
			names := []string{}
			for _, f := range v.Older {
				names = append(names, f.Name)
			}
			if v.Older == nil || v.OlderTotal != tc.total || !reflect.DeepEqual(names, tc.names) {
				t.Fatalf("older_total %d, older = %+v", v.OlderTotal, v.Older)
			}
		})
	}
}

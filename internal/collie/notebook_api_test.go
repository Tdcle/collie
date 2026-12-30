package collie

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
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

// Temp and tmp are excluded even for real files. Put t.TempDir outside the
// system temp tree so tests can also exercise actual Hub deliverables.
func notebookReportDir(t *testing.T) string {
	t.Helper()
	parent, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, parent)
	}
	return t.TempDir()
}

func writeNotebookReport(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNotebookAggregation(t *testing.T) {
	dir := notebookReportDir(t)
	pdf := writeNotebookReport(t, dir, "A B.pdf")
	png := writeNotebookReport(t, dir, "figure.png")
	md := writeNotebookReport(t, dir, "shared.md")
	history := writeNotebookReport(t, dir, "old chat.md")
	if err := os.Mkdir(filepath.Join(dir, "folder.pdf"), 0700); err != nil {
		t.Fatal(err)
	}
	f := newRuntimeFixture(t)
	f.hub.fleet.local.Home = dir
	h := f.hub.Routes()
	id := f.spawn(t, "author", "notebook-task")["attempt_id"].(string)
	f.post(t, "report", map[string]any{"attempt_id": id, "text": "BLOCKED: draft", "artifacts": []ReportArtifact{
		{Name: "Windows copy", URI: "file:///D:/DeskBox/out/shared.md"}, {URI: "file:///D:/DeskBox/old.txt"},
		{Name: "report.pdf", URI: "file:///D:/DeskBox/wlc.pending.exe"}, {URI: "git:3e22"},
		{URI: "out/relative.pdf"}, {URI: "D:/DeskBox/notes/plan.pdf"},
	}}, 200)
	f.post(t, "report", map[string]any{"attempt_id": id, "text": `见 D:\DeskBox\worker-only.csv`}, 200)
	if _, err := f.sp.db.Exec("UPDATE task_events SET created_at=42 WHERE attempt_id=? AND kind='report_progress'", id); err != nil {
		t.Fatal(err)
	}

	f.sp.mu.Lock()
	f.sp.st.Workers["hub-worker"] = &Worker{Name: "hub-worker", Cwd: dir, Thread: mainThread, CreatedAt: time.Now(), ReportAt: time.Now(),
		LastReport: "~/internal-discussion.md", Artifacts: []ReportArtifact{{Name: "Hub copy", URI: "~/shared.md"}, {URI: "~/missing.pdf"}}}
	f.sp.markWorkerDirtyLocked("hub-worker")
	e := f.sp.addEntryLocked("collie", mainThread, "文档：[A](<~/A B.pdf#page=1>)，~/folder.pdf /root/ghost.pdf ~/missing.png", "", "")
	e.Machine = "hub"
	f.sp.routerActiveMachine = "win"
	win := f.sp.addEntryLocked("collie", mainThread, `交付 D:\DeskBox\文件夹\大论文\fig5.png 和 D:/DeskBox/out/shared.md`, "", "")
	noise := `D:\DeskBox\ignored.pdf`
	f.sp.addEntryLocked("user", mainThread, noise, "", "").Machine = "win"
	f.sp.addEntryLocked("event", mainThread, noise, "author", "done").Machine = "win"
	f.sp.addEntryLocked("collie", mainThread, noise, "", "").Interim = true
	f.sp.addEntryLocked("collie", "other-thread", noise, "", "").Machine = "win"
	f.sp.mu.Unlock()
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	// Store a historical main-chat reply with attachments absent from its text.
	older := map[string]any{"id": "e0", "thread": mainThread, "role": "collie", "at": time.UnixMilli(60),
		"text": "[history](~/old%20chat.md#L2)", "files": []any{png, map[string]string{
			"name": "Remote attachment", "path": "D:/DeskBox/slides.pptx", "machine": "win",
		}, "~/attachment-ghost.pdf", "relative.pdf"}}
	data, err := json.Marshal(older)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.db.Exec("INSERT INTO entries VALUES(?,?,?,?,?)", "e0", 0, 0, mainThread, string(data)); err != nil {
		t.Fatal(err)
	}

	var list notebookView
	notebookResponse(t, h, "GET", notebookURL, "fixture", "", 200, &list)
	files := append(list.Today, list.Older...)
	want := map[[2]string]string{
		{"", pdf}: "chat", {"", png}: "chat", {"", md}: "artifact", {"", history}: "chat",
		{"win", `D:\DeskBox\out\shared.md`}: "artifact", {"win", `D:\DeskBox\old.txt`}: "artifact",
		{"win", `D:\DeskBox\文件夹\大论文\fig5.png`}: "chat", {"win", `D:\DeskBox\slides.pptx`}: "chat",
	}
	for i, file := range files {
		key := [2]string{file.Machine, file.Path}
		if want[key] != file.Source {
			t.Fatalf("unexpected file %+v", file)
		}
		delete(want, key)
		switch file.Path {
		case `D:\DeskBox\out\shared.md`:
			if file.Name != "Windows copy" || file.Worker != "author" || file.EntryID != win.ID {
				t.Fatalf("lost artifact provenance: %+v", file)
			}
		case pdf:
			if file.EntryID != e.ID {
				t.Fatalf("lost chat entry: %+v", file)
			}
		case png, history, `D:\DeskBox\slides.pptx`:
			if file.EntryID != "e0" {
				t.Fatalf("lost historical entry: %+v", file)
			}
		}
		if i > 0 && files[i-1].UpdatedAt < file.UpdatedAt {
			t.Fatalf("out of order: %+v", files)
		}
	}
	if len(want) != 0 || files[len(files)-1].UpdatedAt != 42 {
		t.Fatalf("missing %+v or bad artifact time: %+v", want, files)
	}
}

func TestNotebookTextExtraction(t *testing.T) {
	t.Parallel()
	body := "memory/okr.md notes/collie.md [手册](<./docs/my report.pdf>) [表](data.csv) /root/.collie/router/memory/instructions.md\n" +
		"````md\n```json\nC:\\repo\\report.pdf\nC:\\DeskBox\\code-only.pdf\n```\n/reports/still-in-fence.md\n````\n" +
		"~~~sh\n/reports/tilde-fence.md\n~~~\n" +
		"示例 `/docs/command.pdf` ``cat `/docs/nested.pdf` here``；" +
		"示例 {\"nested\":[{\"path\":\"/docs/object.pdf\"}]} 和 [\"/docs/array.pdf\"]。\n" +
		"open('/docs/argument.pdf') 和 const p = \"/docs/assignment.pdf\"，/docs/.private/report.md\n" +
		"运行 /usr/bin/tool.sh --out=/dev/null --flag=/docs/fake.md --label=\"/docs/not this.pdf\"。 " +
		"https://example.com/files/a.pdf [标签 /docs/fake.pdf](https://example.com/x.pdf) " +
		"file://remote/docs/z.pdf /docs/.codex/result.md .cache/hidden.pdf /dev/null git:abc README.md example.com/a.pdf " +
		"见 [文档](</reports/my report.pdf>) 与 /reports/draft.tex:81。 D:\\DeskBox\\文件夹\\大论文\\fig5.png"
	// Remote ownership keeps these rejections independent of Hub os.Stat.
	n := notebookFiles{files: map[[2]string]notebookFile{}}
	n.addEntry(&notebookEntry{Entry: Entry{Role: "collie", Machine: "wlc", Text: body}})
	var paths []string
	for _, f := range n.files {
		paths = append(paths, f.Path)
	}
	sort.Strings(paths)
	want := []string{"/reports/draft.tex", "/reports/my report.pdf", `D:\DeskBox\文件夹\大论文\fig5.png`}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("extracted %q, want %q", paths, want)
	}
}

func TestNotebookDeliverableFilter(t *testing.T) {
	t.Parallel()
	n := notebookFiles{files: map[[2]string]notebookFile{}}
	for _, ext := range strings.Fields("md tex pdf docx doc xlsx xls csv tsv pptx ppt png jpg jpeg webp svg gif HTML htm txt rtf zip TAR.GZ tgz apk APK exe msi dmg DMG ipa deb rpm") {
		raw := "/reports/final." + ext
		n.add(notebookFile{Machine: "wlc", Source: "artifact"}, raw)
		if _, ok := n.files[[2]string{"wlc", raw}]; !ok {
			t.Errorf("filtered deliverable %q", raw)
		}
	}
	rejected := []string{
		"memory/okr.md", "notes/collie.md", "docs/x.md", "relative.pdf", `D:drive-relative.md`, `\root-relative.pdf`,
		`C:\repo\report.pdf`, "c:/REPO/report.pdf", "file:///C:/repo/report.pdf", "/path/to/manual.pdf", "/your/draft.tex",
		"/reports/.../draft.md", "/root/.collie/router/memory/instructions.md", "file:///D:/DeskBox/notes/../draft.pdf",
		"/exports/UPSTREAM_SYNC.md", "/exports/SKILL.md", "/exports/ROUTER.md", "/exports/AGENTS.md",
		"/exports/ReadMe.MD", "/exports/Changelog.md", "/exports/CLAUDE.md", "/exports/index.md",
		"/src/main.go", "/src/app.js", "/src/module.mjs", "/src/style.css", "/src/run.ps1", "/src/wlc.pending.exe",
		"/src/config.json", "/src/trace.log", "/src/archive.gz", "/src/archive.tar.gz.bin", "/src/no-extension",
		"build/outputs/apk/app-debug.apk", "/proj/app/build/outputs/apk/app-debug.apk",
		`C:\Users\26422\android\app\build\outputs\apk\app-debug.apk`,
		"/proj/dist/Collie.dmg", "/proj/bin/collie.exe",
		"/root/.collie/client-updates/collie-android.apk", "/tmp/collie-android.apk",
		"/downloads/.collie-stage-1234.exe",
	}
	for _, part := range strings.Fields(".collie memory notes dreams tasks skills tmp Temp .git node_modules .system_generated internal web scripts build dist") {
		rejected = append(rejected, "~/"+part+"/draft.md", "/home/"+part+"/draft.md", `D:\DeskBox\`+strings.ToUpper(part)+`\draft.md`)
	}
	for _, raw := range rejected {
		t.Run(raw, func(t *testing.T) {
			n := notebookFiles{files: map[[2]string]notebookFile{}}
			n.add(notebookFile{Source: "artifact", Machine: "wlc", Name: "report.pdf"}, raw)
			n.addEntry(&notebookEntry{Entry: Entry{Role: "collie", Machine: "wlc", Text: "[file](<" + raw + ">)"}})
			if len(n.files) != 0 {
				t.Fatalf("included %+v", n.files)
			}
		})
	}
}

func TestNotebookInstallerDeliverables(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		want bool
	}{
		{`C:\Users\26422\Downloads\collie-android.apk`, true},
		{`C:\Users\26422\Downloads\Collie-Setup.exe`, true},
		{"/Users/alice/Downloads/Collie.dmg", true},
		{"build/outputs/apk/app-debug.apk", false},
		{`C:\Users\26422\android\build\outputs\apk\app-debug.apk`, false},
		{`D:\DeskBox\wlc.pending.exe`, false},
	}
	for _, tc := range cases {
		if got := notebookDeliverable(tc.path); got != tc.want {
			t.Errorf("notebookDeliverable(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	body := `交付 C:\Users\26422\Downloads\collie-android.apk 与 C:\Users\26422\Downloads\Collie-Setup.exe 和 /Users/alice/Downloads/Collie.dmg；` +
		`忽略 build/outputs/apk/app-debug.apk、C:\Users\26422\android\build\outputs\apk\app-debug.apk 与 D:\DeskBox\wlc.pending.exe`
	n := notebookFiles{files: map[[2]string]notebookFile{}}
	n.addEntry(&notebookEntry{Entry: Entry{Role: "collie", Machine: "wlc", Text: body}})
	var got []string
	for _, f := range n.files {
		got = append(got, f.Path)
	}
	sort.Strings(got)
	want := []string{
		"/Users/alice/Downloads/Collie.dmg",
		`C:\Users\26422\Downloads\Collie-Setup.exe`,
		`C:\Users\26422\Downloads\collie-android.apk`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extracted installers %q, want %q", got, want)
	}

	f := newRuntimeFixture(t)
	f.sp.mu.Lock()
	e := f.sp.addEntryLocked("collie", mainThread, `已生成 C:\Users\26422\Downloads\collie-android.apk（中间产物 C:\Users\26422\android\build\outputs\apk\app-debug.apk）`, "", "")
	e.Machine = "wlc"
	f.sp.mu.Unlock()
	var view notebookView
	notebookResponse(t, f.hub.Routes(), "GET", notebookURL, "fixture", "", 200, &view)
	var today []string
	for _, item := range view.Today {
		today = append(today, item.Path)
	}
	if !reflect.DeepEqual(today, []string{`C:\Users\26422\Downloads\collie-android.apk`}) {
		t.Fatalf("today_deliverables = %+v, want only Downloads/collie-android.apk", view.Today)
	}
}

func TestNotebookIdenticalPathsOnDifferentMachines(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	p := `D:\DeskBox\文件夹\大论文\fig5.png`
	f.sp.mu.Lock()
	for _, machine := range []string{"win", "wlc"} {
		f.sp.routerActiveMachine = machine
		f.sp.addEntryLocked("collie", mainThread, p+" "+strings.ToUpper(strings.ReplaceAll(p, `\`, "/")), "", "")
	}
	f.sp.mu.Unlock()
	var list notebookView
	notebookResponse(t, f.hub.Routes(), "GET", notebookURL, "fixture", "", 200, &list)
	seen := map[string]string{}
	for _, item := range list.Today {
		seen[item.Machine] = item.EntryID
	}
	if len(list.Today) != 2 || seen["win"] == "" || seen["wlc"] == "" || seen["win"] == seen["wlc"] {
		t.Fatalf("expected one entry per machine, got %+v", list.Today)
	}
}

func TestNotebookCredentialsAndContract(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	dir := notebookReportDir(t)
	f := newRuntimeFixture(t)

	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	next := start.AddDate(0, 0, 1)
	f.sp.mu.Lock()
	add := func(machine, name string, at time.Time) {
		p := "/reports/" + name
		if machine == "hub" {
			p = writeNotebookReport(t, dir, name)
		}
		e := f.sp.addEntryLocked("collie", mainThread, "[file](<"+p+">)", "", "")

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
		{"?offset=2", 3, []string{"minutes.txt"}},
		{"?q=draft&offset=1", 3, []string{"win-Draft.md"}},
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
	var page notebookView
	notebookResponse(t, h, "GET", notebookURL+"?today_offset=20", "fixture", "", 200, &page)
	if page.TodayTotal != 22 || len(page.Today) != 2 || page.Today[0].Name != "today-01.pdf" {
		t.Fatalf("today page: %+v", page)
	}

}

func TestNotebookDirtyReplacementsDoNotFlush(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	h := f.hub.Routes()
	f.sp.mu.Lock()
	e := f.sp.addEntryLocked("collie", mainThread, "/reports/old.pdf", "", "")
	e.Machine = "win"
	f.sp.mu.Unlock()
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	var v notebookView
	notebookResponse(t, h, "GET", notebookURL, "fixture", "", 200, &v)
	if len(v.Today) != 1 {
		t.Fatal(v)
	}
	f.sp.mu.Lock()
	e.Text = "/reports/new.pdf"
	f.sp.markEntryDirtyLocked(e.ID)
	f.sp.st.Workers["w"] = &Worker{Name: "w", Machine: "win", CreatedAt: time.Now(), Artifacts: []ReportArtifact{{URI: "/reports/extra.pdf"}}}
	f.sp.markWorkerDirtyLocked("w")
	f.sp.mu.Unlock()
	notebookResponse(t, h, "GET", notebookURL, "fixture", "", 200, &v)
	if len(v.Today) != 2 || v.Today[0].Name == "old.pdf" || v.Today[1].Name == "old.pdf" {
		t.Fatal(v)
	}
	var text string
	if err := f.sp.db.QueryRow("SELECT json_extract(data,'$.text') FROM entries WHERE id=?", e.ID).Scan(&text); err != nil || text != "/reports/old.pdf" {
		t.Fatal(text, err)
	}
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	notebookResponse(t, h, "GET", notebookURL, "fixture", "", 200, &v)
	if len(v.Today) != 2 {
		t.Fatal(v)
	}
}

func TestNotebookHubReplyWindowsPathAttribution(t *testing.T) {
	// 1. Sole Windows node via /api/super/notebook (Linux Hub + main reply without --re)
	f := newRuntimeFixture(t)
	f.hub.fleet.local.Home = "/home/ubuntu"
	f.hub.fleet.local.OS = "linux/amd64"
	f.hub.home = "/home/ubuntu"
	f.hub.fleet.purgeMachine("win")
	f.hub.fleet.attach(&Machine{
		ID:     "wlc",
		Name:   "WinPC",
		OS:     "windows/amd64",
		Home:   `C:\Users\26422`,
		Online: true,
	})
	f.sp.mu.Lock()
	e1 := f.sp.addEntryLocked("collie", mainThread, `已构建 C:\Users\26422\Downloads\collie-android.apk`, "", "")
	e1.Machine = ""
	e1.Re = nil
	e2 := f.sp.addEntryLocked("collie", mainThread, `汇总见 D:\DeskBox\final-report.pdf`, "", "")
	e2.Machine = "hub"
	e2.Re = nil
	f.sp.mu.Unlock()

	var view notebookView
	notebookResponse(t, f.hub.Routes(), "GET", notebookURL, "fixture", "", 200, &view)
	gotSole := map[string]string{}
	for _, d := range view.Today {
		gotSole[d.Path] = d.Machine
	}
	wantSole := map[string]string{
		`C:\Users\26422\Downloads\collie-android.apk`: "wlc",
		`D:\DeskBox\final-report.pdf`:                 "wlc",
	}
	if !reflect.DeepEqual(gotSole, wantSole) {
		t.Fatalf("sole Win node today_deliverables = %+v, want %+v", gotSole, wantSole)
	}

	// 2. Multiple Windows nodes: Home prefix disambiguation & ambiguity safety
	multi := notebookFiles{
		machines: map[string]Machine{
			"":      {Local: true, OS: "linux/amd64", Home: "/root"},
			"win-a": {ID: "win-a", OS: "windows/amd64", Home: `C:\Users\26422`},
			"win-b": {ID: "win-b", OS: "windows/amd64", Home: `C:\Users\alice`},
			"mac":   {ID: "mac", OS: "darwin/arm64", Home: "/Users/alice"},
		},
		files: map[[2]string]notebookFile{},
	}
	multi.addEntry(&notebookEntry{Entry: Entry{
		ID:   "m1",
		Role: "collie",
		Text: `见 C:\Users\26422\Downloads\collie-android.apk 与 c:/users/26422/downloads/notes.pdf 与 C:\Users\alice\Downloads\deck.pptx 与 C:\Users\alice2\Downloads\tricky.pdf 与 D:\Shared\ambiguous.pdf`,
	}})
	gotMulti := map[string]string{}
	for _, d := range multi.files {
		gotMulti[d.Path] = d.Machine
	}
	wantMulti := map[string]string{
		`C:\Users\26422\Downloads\collie-android.apk`: "win-a",
		`C:\users\26422\downloads\notes.pdf`:          "win-a",
		`C:\Users\alice\Downloads\deck.pptx`:          "win-b",
	}
	if !reflect.DeepEqual(gotMulti, wantMulti) {
		t.Fatalf("multi Win node files = %+v, want %+v", gotMulti, wantMulti)
	}

	// 3. Multiple Windows nodes with identical Home -> ambiguous, drop
	tied := notebookFiles{
		machines: map[string]Machine{
			"":      {Local: true, OS: "linux/amd64", Home: "/root"},
			"win-1": {ID: "win-1", OS: "windows/amd64", Home: `C:\Users\Admin`},
			"win-2": {ID: "win-2", OS: "windows/amd64", Home: `C:\Users\Admin`},
		},
		files: map[[2]string]notebookFile{},
	}
	tied.add(notebookFile{Source: "chat", EntryID: "t1"}, `C:\Users\Admin\Downloads\a.apk`)
	if len(tied.files) != 0 {
		t.Fatalf("tied Home should drop ambiguous file, got %+v", tied.files)
	}

	// 4. Zero Windows nodes -> drop
	noWin := notebookFiles{
		machines: map[string]Machine{
			"":    {Local: true, OS: "linux/amd64", Home: "/root"},
			"mac": {ID: "mac", OS: "darwin/arm64", Home: "/Users/alice"},
		},
		files: map[[2]string]notebookFile{},
	}
	noWin.add(notebookFile{Source: "chat", EntryID: "z1"}, `C:\Users\26422\Downloads\collie-android.apk`)
	if len(noWin.files) != 0 {
		t.Fatalf("zero Win nodes should drop Windows path, got %+v", noWin.files)
	}

	// 5. Offline registered Windows node via s.notebookMachines()
	f2 := newRuntimeFixture(t)
	f2.hub.fleet.local.Home = "/home/ubuntu"
	f2.hub.fleet.local.OS = "linux/amd64"
	f2.hub.home = "/home/ubuntu"
	f2.hub.fleet.purgeMachine("win")
	f2.hub.auths.devices[hashToken("off-win")] = &Device{
		ID: "wlc-off", Name: "OfflineWin", Kind: "machine", OS: "windows/amd64", Home: `C:\Users\26422`,
	}
	f2.sp.mu.Lock()
	eOff := f2.sp.addEntryLocked("collie", mainThread, `离线产物 C:\Users\26422\Downloads\collie-android.apk`, "", "")
	eOff.Machine = ""
	eOff.Re = nil
	f2.sp.mu.Unlock()
	var viewOff notebookView
	notebookResponse(t, f2.hub.Routes(), "GET", notebookURL, "fixture", "", 200, &viewOff)
	if len(viewOff.Today) != 1 || viewOff.Today[0].Machine != "wlc-off" || viewOff.Today[0].Path != `C:\Users\26422\Downloads\collie-android.apk` {
		t.Fatalf("offline Win node attribution = %+v, want wlc-off", viewOff.Today)
	}
}

func TestNotebookRevBumpsOnlyOnRelevantWrites(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	sp := f.sp
	start := sp.notebookRev.Load()

	// Unrelated kv flush must NOT bump notebookRev.
	sp.mu.Lock()
	sp.markKVDirtyLocked("settings")
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	if got := sp.notebookRev.Load(); got != start {
		t.Fatalf("unrelated kv flush bumped notebookRev: %d -> %d", start, got)
	}

	// Entry flush MUST bump notebookRev.
	sp.mu.Lock()
	sp.addEntryLocked("collie", mainThread, "deliverable /reports/a.pdf", "", "")
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	afterEntry := sp.notebookRev.Load()
	if afterEntry <= start {
		t.Fatalf("entry flush did not bump notebookRev: %d -> %d", start, afterEntry)
	}

	// Worker flush MUST bump notebookRev.
	sp.mu.Lock()
	sp.st.Workers["nb-w"] = &Worker{Name: "nb-w", CreatedAt: time.Now()}
	sp.markWorkerDirtyLocked("nb-w")
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	afterWorker := sp.notebookRev.Load()
	if afterWorker <= afterEntry {
		t.Fatalf("worker flush did not bump notebookRev: %d -> %d", afterEntry, afterWorker)
	}

	// Artifact-free report must NOT bump notebookRev; artifact report MUST bump it.
	aid := f.spawn(t, "nb-art", "nb-art-req")["attempt_id"].(string)
	beforeReport := sp.notebookRev.Load()
	f.post(t, "report", map[string]any{"attempt_id": aid, "text": "progress without artifacts"}, 200)
	if got := sp.notebookRev.Load(); got != beforeReport {
		t.Fatalf("artifact-free report bumped notebookRev: %d -> %d", beforeReport, got)
	}
	f.post(t, "report", map[string]any{"attempt_id": aid, "text": "with artifact", "artifacts": []ReportArtifact{{Name: "out", URI: "file:///D:/DeskBox/out.pdf"}}}, 200)
	if got := sp.notebookRev.Load(); got <= beforeReport {
		t.Fatalf("artifact report did not bump notebookRev: %d -> %d", beforeReport, got)
	}
}

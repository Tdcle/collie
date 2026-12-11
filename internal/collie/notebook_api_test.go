package collie

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	e := f.sp.addEntryLocked("collie", mainThread, "文档：[A](</tmp/A B.pdf#page=1>)。", "", "")
	e.At = time.Now().Add(time.Hour)
	f.sp.addEntryLocked("user", mainThread, "[Win](file:///C:/repo/out/shared.md)", "", "")
	f.sp.addEntryLocked("collie", "other-thread", "/tmp/private.pdf", "", "")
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

	var list struct {
		Deliverables []notebookFile
		Pins         []notebookPin
	}
	get := func(params string) []notebookFile {
		t.Helper()
		notebookResponse(t, h, "GET", notebookURL+params, "fixture", "", 200, &list)
		return list.Deliverables
	}
	files := get("")
	if list.Pins == nil || len(files) != 6 {
		t.Fatalf("files = %+v, pins = %+v", files, list.Pins)
	}
	want := map[string]string{
		"/tmp/A B.pdf": "chat", "/var/old chat.md": "chat", "/home/hub/out/shared.md": "artifact",
		`C:\repo\out\shared.md`: "artifact", `C:\repo\results.csv`: "report", `C:\repo\old.txt`: "artifact",
	}
	for i, file := range files {
		if want[file.Path] != file.Source {
			t.Fatalf("unexpected file %+v", file)
		}
		delete(want, file.Path)
		if i > 0 && files[i-1].UpdatedAt < file.UpdatedAt {
			t.Fatalf("out of order: %+v", files)
		}
	}
	if len(want) != 0 || files[0].EntryID != e.ID || files[len(files)-1].UpdatedAt != 42 {
		t.Fatalf("missing %+v or bad time/link: %+v", want, files)
	}
	if got := get("?machine=win&q=SHARED"); len(got) != 1 || got[0].Name != "Windows copy" || got[0].Machine != "win" || got[0].Worker != "author" || got[0].EntryID == "" {
		t.Fatalf("Win: %+v", got)
	}
	if got := get("?machine=hub&q=shared"); len(got) != 1 || got[0].Name != "Hub copy" || got[0].Machine != "" {
		t.Fatalf("Hub: %+v", got)
	}
	if got := get("?q=missing"); got == nil || len(got) != 0 {
		t.Fatalf("empty search: %+v", got)
	}
}

func TestNotebookTextExtraction(t *testing.T) {
	body := "见 [手册](<./docs/my report.pdf>) 与 [表](data.csv)，再看 /tmp/test.log:81。 " +
		"运行 /usr/bin/tool.sh --out=/dev/null --flag=/tmp/fake.md --label=\"/tmp/not this.pdf\"。 " +
		"https://example.com/files/a.pdf [标签 /tmp/fake.pdf](https://example.com/x.pdf) " +
		"file://remote/tmp/z.pdf /tmp/.codex/result.md .cache/hidden.pdf /dev/null git:abc README.md example.com/a.pdf " +
		"\x60cat /tmp/command.pdf\x60 \x60\x60\x60sh\n/tmp/code.pdf\n\x60\x60\x60 \x60C:\\Docs\\final deck.pptx\x60"
	n := notebookFiles{machines: map[string]Machine{}, files: map[[2]string]notebookFile{}}
	n.addText(notebookFile{Source: "chat"}, body, "/repo")
	want := []string{"/repo/docs/my report.pdf", "/repo/data.csv", "/tmp/test.log", `C:\Docs\final deck.pptx`}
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

func TestNotebookIdenticalPathsOnDifferentMachines(t *testing.T) {
	f := newRuntimeFixture(t)
	f.sp.mu.Lock()
	for _, machine := range []string{"hub", "win"} {
		f.sp.routerActiveMachine = machine
		f.sp.addEntryLocked("collie", mainThread, "C:/repo/same.pdf", "", "")
	}
	f.sp.mu.Unlock()
	var list struct{ Deliverables []notebookFile }
	notebookResponse(t, f.hub.Routes(), "GET", notebookURL, "fixture", "", 200, &list)
	got := list.Deliverables
	if len(got) != 2 || got[0].Path != got[1].Path || got[0].Machine == got[1].Machine || got[0].EntryID == got[1].EntryID {
		t.Fatalf("lost machine context: %+v", got)
	}
}

func TestNotebookPinsAndCredentials(t *testing.T) {
	f := newRuntimeFixture(t)
	f.hub.auths.devices[hashToken("browser")] = &Device{ID: "phone", Kind: "browser"}
	h := f.hub.Routes()
	url := notebookURL + "/pins"
	type result struct {
		Pin     notebookPin
		Created bool
	}
	post := func(token, body string) result {
		t.Helper()
		var res result
		notebookResponse(t, h, "POST", url, token, body, 200, &res)
		return res
	}
	entry := post("fixture", `{"kind":"entry","entry_id":"e9","title":"Saved","excerpt":"text"}`)
	if !entry.Created || entry.Pin.ID == "" || entry.Pin.Excerpt != "text" || entry.Pin.CreatedAt <= 0 {
		t.Fatal(entry)
	}
	for _, tc := range []struct {
		token  string
		status int
	}{{"", 401}, {"win-fixture", 403}} {
		notebookResponse(t, h, "POST", url, tc.token, `{"kind":"entry","entry_id":"e2"}`, tc.status, nil)
		notebookResponse(t, h, "DELETE", url+"/"+entry.Pin.ID, tc.token, "", tc.status, nil)
		notebookResponse(t, h, "GET", notebookURL, tc.token, "", tc.status, nil)
	}
	again := post("browser", `{"kind":"entry","entry_id":" e9 ","note":"revised"}`)
	if again.Created || again.Pin.ID != entry.Pin.ID || again.Pin.CreatedAt != entry.Pin.CreatedAt || again.Pin.Note != "revised" {
		t.Fatal(again)
	}
	file := post("fixture", `{"kind":"file","machine":"win","path":"~/Reports/File.md"}`)
	alias := post("browser", `{"kind":"file","machine":"win","path":"file:///c:/repo/reports/./FILE.md","title":"Review"}`)
	hub := post("fixture", `{"kind":"file","path":"C:/repo/Reports/File.md"}`)
	if !file.Created || alias.Created || alias.Pin.ID != file.Pin.ID || alias.Pin.Title != "Review" || !hub.Created || hub.Pin.ID == file.Pin.ID {
		t.Fatal(file, alias, hub)
	}

	for _, body := range []string{"{", "null", `{"kind":"other"}`, `{"kind":"entry","entry_id":" "}`, `{"kind":"file"}`, `{"kind":"file","path":"https://example.com/a.pdf"}`} {
		notebookResponse(t, h, "POST", url, "fixture", body, 400, nil)
	}
	var list struct{ Pins []notebookPin }
	notebookResponse(t, h, "GET", notebookURL+"?machine=missing&q=absent", "browser", "", 200, &list)
	if len(list.Pins) != 3 {
		t.Fatal(list.Pins)
	}
	for i := 1; i < len(list.Pins); i++ {
		if list.Pins[i-1].CreatedAt < list.Pins[i].CreatedAt {
			t.Fatal(list.Pins)
		}
	}
	for _, tc := range []struct{ token, id string }{{"browser", file.Pin.ID}, {"fixture", entry.Pin.ID}} {
		var res struct{ OK bool }
		notebookResponse(t, h, "DELETE", url+"/"+tc.id, tc.token, "", 200, &res)
		if !res.OK {
			t.Fatal("missing delete acknowledgement")
		}
		notebookResponse(t, h, "DELETE", url+"/"+tc.id, tc.token, "", 404, nil)
	}
}

func TestNotebookConcurrentPin(t *testing.T) {
	f := newRuntimeFixture(t)
	h := f.hub.Routes()
	var wg sync.WaitGroup
	const attempts = 8
	results := make(chan *httptest.ResponseRecorder, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- notebookRequest(h, "POST", notebookURL+"/pins", "fixture", `{"kind":"entry","entry_id":"e1"}`)
		}()
	}
	wg.Wait()
	close(results)
	created := 0
	ids := map[string]bool{}
	for rec := range results {
		var res struct {
			Pin     notebookPin
			Created bool
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body.String(), err)
		}
		if res.Created {
			created++
		}
		ids[res.Pin.ID] = true
	}
	if created != 1 || len(ids) != 1 {
		t.Fatalf("%d created; IDs %v", created, ids)
	}
}

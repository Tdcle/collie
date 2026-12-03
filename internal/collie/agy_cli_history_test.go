package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeAgyFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func agyFixtureTranscript(t *testing.T, root, id, name string, at time.Time) string {
	t.Helper()
	p := filepath.Join(root, "brain", id, ".system_generated", "logs", name)
	writeAgyFixture(t, p, "{\"type\":\"USER_INPUT\",\"content\":\"original question\"}\n")
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
	return p
}

func agyFixtureDB(t *testing.T, root string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(root, "conversation_summaries.db"), ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY, title TEXT DEFAULT '', preview TEXT DEFAULT '', workspace_uris TEXT,
		status TEXT DEFAULT '', not_fully_idle INTEGER DEFAULT 0, nesting_depth INTEGER DEFAULT 0,
		killed INTEGER DEFAULT 0, last_modified_time TEXT DEFAULT '0001-01-01', last_user_input_time TEXT DEFAULT '')`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestAgyCLIWorkspace(t *testing.T) {
	for raw, want := range map[string]string{
		`d:\dev\100%20`: `D:\dev\100%20`, "c:/": `C:\`, "file:///c%3A/dev%20one": `C:\dev one`,
		"file://LOCALHOST/D:/a%2520b": `D:\a%20b`, "file:///": "/", "/work": "/work",
		"file://localhost/work%20tree": "/work tree", "file://other/work": "", "file://user@localhost/work": "",
		"vscode-remote://host/work": "", "file:relative": "", "C:relative": "", "C:": "",
		`\\other\share`: "", "file:////other/share": "", "file:///work?arg=1": "", "file:///bad%xx": "",
	} {
		if got := agyCLIWorkspace(raw); got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}

func TestAgyCLIHistoryWindowAndLimit(t *testing.T) {
	s := &Server{home: t.TempDir()}
	root := filepath.Join(s.home, ".gemini", "antigravity-cli")
	now := time.Now().Truncate(time.Second)
	id := func(n int) string { return fmt.Sprintf("88888888-0000-0000-0000-%012d", n) }
	for i, at := range []time.Time{now.Add(-desktopWindow), now.Add(-desktopWindow - time.Second)} {
		agyFixtureTranscript(t, root, id(i), "transcript.jsonl", at)
	}
	if rows := s.recentAgyCLI(nil, now); len(rows) != 1 || rows[0].session != id(0) {
		t.Fatalf("7-day boundary: %+v", rows)
	}
	for i := 1; i <= 23; i++ {
		agyFixtureTranscript(t, root, id(i), "transcript.jsonl", now.Add(-time.Duration(i)*time.Hour))
	}
	listed := map[string]bool{sessionExcludeKey("agy", id(1)): true, sessionExcludeKey("codex", id(2)): true}
	rows := s.recentAgyCLI(listed, now)
	if len(rows) != 20 {
		t.Fatalf("got %d recent sessions", len(rows))
	}
	for i, row := range rows {
		if row.session != id(i+2) || row.title != "original question" {
			t.Fatalf("recent[%d]: %+v", i, row)
		}
	}
}

func TestAgyCLIExplicitLiveConversation(t *testing.T) {
	s := &Server{home: t.TempDir()}
	root := filepath.Join(s.home, ".gemini", "antigravity-cli")
	id := "77777777-1234-1234-1234-123456789abc"
	path := agyFixtureTranscript(t, root, id, "transcript_full.jsonl", time.Now().Add(-time.Hour))
	for _, args := range [][]string{{"agy", "--conversation=" + id}, {"agy", "-c", id}} {
		e := &External{Kind: "agy", Started: time.Now(), Live: true}
		s.locateExternal(e, &proc{args: args})
		if e.Session != id || e.path != path {
			t.Fatalf("live %v: %+v", args, e)
		}
		if rows := s.recentAgyCLI(map[string]bool{sessionExcludeKey(e.Kind, e.Session): true}, time.Now()); len(rows) != 0 {
			t.Fatalf("history duplicates live session: %+v", rows)
		}
	}
	db := agyFixtureDB(t, root)
	raw, _ := json.Marshal([]string{s.home})
	if _, err := db.Exec(`INSERT INTO conversation_summaries(conversation_id,workspace_uris) VALUES(?,?)`, id, string(raw)); err != nil {
		t.Fatal(err)
	}
	agyFixtureTranscript(t, root, id, "transcript.jsonl", time.Now())
	e := &External{Kind: "agy", Started: time.Now().Add(-time.Minute), Cwd: s.home}
	s.locateExternal(e, &proc{args: []string{"agy"}})
	if e.Session != id {
		t.Fatal("zero summary timestamp hid an active CLI transcript")
	}
}

func TestAgyCLIHistoryCapabilities(t *testing.T) {
	s := &Server{home: t.TempDir()}
	root := filepath.Join(s.home, ".gemini", "antigravity-cli")
	project := filepath.Join(s.home, "work %20")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	uri := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(project), "/")}).String()
	db := agyFixtureDB(t, root)
	now := time.Now()
	for i, tc := range []struct {
		uri, state      string
		depth, killed   int
		wantRow, resume bool
	}{
		{uri, ".db", 0, 0, true, true}, {project, ".pb", 0, 0, true, true},
		{uri + "/gone", ".db", 0, 0, true, false}, {uri, "", 0, 0, true, false},
		{"file://remote/work", ".pb", 0, 0, true, false},
		{uri, ".db", 1, 0, false, false}, {uri, ".db", 0, 1, false, false},
	} {
		id := fmt.Sprintf("11111111-1111-1111-1111-%012d", i)
		path := agyFixtureTranscript(t, root, id, "transcript_full.jsonl", now)
		raw, _ := json.Marshal([]string{tc.uri})
		if _, err := db.Exec(`INSERT INTO conversation_summaries(conversation_id,workspace_uris,nesting_depth,killed) VALUES(?,?,?,?)`, id, string(raw), tc.depth, tc.killed); err != nil {
			t.Fatal(err)
		}
		if tc.state != "" {
			writeAgyFixture(t, filepath.Join(root, "conversations", id+tc.state), "native state")
		}
		forgetDesktopRows()
		var found *External
		for _, e := range s.desktopSessions(nil, map[string]bool{}, now) {
			if e.Session == id {
				found = e
			}
		}
		if (found != nil) != tc.wantRow {
			t.Fatalf("case %d: got %+v", i, found)
		}
		if found != nil && (found.App != appAgyCLI || found.ID != "ag-cli-"+id || found.Live || found.CanSend ||
			found.CanTakeOver != tc.resume || (found.ReadOnly == "") != tc.resume || found.path != path ||
			found.Title != "original question" || (tc.resume && found.Cwd != project)) {
			t.Fatalf("case %d: %+v", i, found)
		}
	}
	t.Cleanup(forgetDesktopRows)
	// The desktop can import a CLI ID. Keep its active turn, then prefer the
	// readable CLI transcript when the desktop has no transcript of its own.
	desktop := agyFixtureDB(t, filepath.Join(s.home, ".gemini", "antigravity"))
	id := "11111111-1111-1111-1111-000000000000"
	if _, err := desktop.Exec(`INSERT INTO conversation_summaries(conversation_id,workspace_uris,status,last_modified_time)
		VALUES(?, '[]', 'CASCADE_RUN_STATUS_RUNNING', datetime('now'))`, id); err != nil {
		t.Fatal(err)
	}
	for _, app := range []string{appAgy, appAgyCLI} {
		forgetDesktopRows()
		var apps []string
		for _, e := range s.desktopSessions(nil, map[string]bool{}, now) {
			if e.Session == id {
				apps = append(apps, e.App)
			}
		}
		if !reflect.DeepEqual(apps, []string{app}) {
			t.Fatalf("duplicate/imported session: got %v, want %s", apps, app)
		}
		if _, err := desktop.Exec(`UPDATE conversation_summaries SET status='IDLE'`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgyCLIHistoryTakeoverOnOwningNode(t *testing.T) {
	// Both machines have the same native ID. Only the node has recovery data.
	id := "abcdefab-1234-1234-1234-abcdefabcdef"
	extID := "ag-cli-" + id
	hub := &Server{home: t.TempDir()}
	node := &Server{home: t.TempDir(), node: true}
	t.Setenv("CODEX_HOME", filepath.Join(node.home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(node.home, ".claude"))
	for _, s := range []*Server{hub, node} {
		s.herdr = newHerdr("", "test", s.home)
		cwd := filepath.Join(s.home, "project")
		if err := os.Mkdir(cwd, 0700); err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(s.home, ".gemini", "antigravity-cli")
		db := agyFixtureDB(t, root)
		raw, _ := json.Marshal([]string{cwd})
		if _, err := db.Exec(`INSERT INTO conversation_summaries(conversation_id,workspace_uris) VALUES(?,?)`, id, string(raw)); err != nil {
			t.Fatal(err)
		}
		agyFixtureTranscript(t, root, id, "transcript_full.jsonl", time.Now())
	}
	t.Cleanup(node.invalidateExternalCaches)
	// The herdr stub records the native launch and then lists a pane whose
	// ConPTY session ID is missing. Collie's binding must still suppress it.
	project := make(chan string, 2)
	started := make(chan []string, 2)
	node.herdr.local.conn = &herdrConn{dial: func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			var req struct {
				ID, Method string
				Params     struct {
					Cwd  string
					Args []string
				}
			}
			if json.NewDecoder(server).Decode(&req) != nil {
				return
			}
			var result any = map[string]any{}
			switch req.Method {
			case "agent.list":
				var agents []map[string]string
				if node.herdr.SessionOf("w1:p1") != "" {
					agents = append(agents, map[string]string{"agent": "agy", "pane_id": "w1:p1"})
				}
				result = map[string]any{"agents": agents}
			case "workspace.create":
				project <- req.Params.Cwd
				result = map[string]any{"workspace": map[string]string{"workspace_id": "w1"}, "root_pane": map[string]string{"pane_id": "w1:p1"}}
			case "agent.start":
				started <- req.Params.Args
			}
			_ = json.NewEncoder(server).Encode(map[string]any{"id": req.ID, "result": result})
		}()
		return client, nil
	}}
	bin, had := binCache.Swap("agy", "agy")
	t.Cleanup(func() {
		if had {
			binCache.Store("agy", bin)
		} else {
			binCache.Delete("agy")
		}
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/external", node.listExternal)
	mux.HandleFunc("POST /api/external/{id}/takeover", node.takeOverExternal)
	ns := httptest.NewServer(mux)
	defer ns.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, ns.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	win := &Machine{ID: "win", Online: true, client: &http.Client{Transport: transport}}
	hub.herdr.attach(win)
	state := filepath.Join(node.home, ".gemini", "antigravity-cli", "conversations", id+".pb")
	writeAgyFixture(t, state, "native conversation")
	node.invalidateExternalCaches()
	var remote *External
	for _, e := range hub.fetchRemoteExternal(*win) {
		if e.Session == id {
			remote = e
		}
	}
	cwd := filepath.Join(node.home, "project")
	if remote == nil || remote.ID != extID+"@win" || remote.Machine != "win" || remote.Cwd != cwd || !remote.CanTakeOver {
		t.Fatalf("wrong remote history entry: %+v", remote)
	}
	handler := http.NewServeMux()
	handler.HandleFunc("POST /api/external/{id}/takeover", hub.routed(hub.takeOverExternal))
	post := func(id string, status int) string {
		t.Helper()
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest("POST", "/api/external/"+id+"/takeover", nil))
		if r.Code != status {
			t.Fatalf("POST %s: got %d: %s", id, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	post(extID, 409)
	writeAgyFixture(t, state, "") // data disappeared since the list was fetched
	post(remote.ID, 409)
	writeAgyFixture(t, state, "native conversation")
	if err := os.Remove(cwd); err != nil {
		t.Fatal(err)
	}
	post(remote.ID, 409)
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	if body := post(remote.ID, 200); !strings.Contains(body, `"pane_id":"w1:p1@win"`) {
		t.Fatal(body)
	}
	if len(project) != 1 || <-project != cwd || len(started) != 1 || agyConversationArg(<-started) != id {
		t.Fatal("resume did not launch the native conversation in its original directory")
	}
	got, _ := node.findTranscript("agy", "", "", "w1:p1", node.home)
	if agySessionIDFromPath(got) != id || node.herdr.SessionOf("w1:p1") != id {
		t.Fatalf("lost session binding: %s", got)
	}
	post(remote.ID, 404) // an active pane already owns it
}

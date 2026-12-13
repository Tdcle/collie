package collie

import (
	"database/sql"
	"encoding/json"
	"fmt"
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

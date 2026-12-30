package collie

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExternalIndependentQuotas(t *testing.T) {
	home := t.TempDir()
	cx := filepath.Join(home, ".codex")
	t.Setenv("CODEX_HOME", cx)
	if err := os.MkdirAll(cx, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(cx, "state_5.sqlite"), ""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(db *sql.DB, query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(db, `CREATE TABLE threads (id TEXT PRIMARY KEY, name TEXT, title TEXT,
		first_user_message TEXT, cwd TEXT, rollout_path TEXT, created_at_ms INTEGER,
		updated_at_ms INTEGER, created_at INTEGER, updated_at INTEGER, originator TEXT,
		model TEXT, reasoning_effort TEXT, archived INTEGER DEFAULT 0, source TEXT DEFAULT 'vscode')`)
	cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	cli := agyFixtureDB(t, cliRoot)
	desktop := agyFixtureDB(t, filepath.Join(home, ".gemini", "antigravity"))
	receipts, err := openSendReceipts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer receipts.Close()
	stores := []*sql.DB{db, cli, desktop, receipts}
	for _, store := range stores {
		store.SetMaxOpenConns(1)
		exec(store, "BEGIN")
	}
	s := &Server{home: home, node: true, receipts: receipts, receiptReader: receipts, engines: &EngineManager{active: map[string]*EngineHandle{}}}
	now := time.Now().UTC().Truncate(time.Second)
	const main = "C:/Users/me/Documents/ChatGPT/Collie"
	const tree = "C:/Temp/collie-worktrees/paper"
	const paper = "C:/Users/me/Documents/大论文"
	want := map[string]bool{}
	for i := 0; i < 34+42; i++ {
		worker := i < 34
		live := i == 0 || i == 33
		at := now.Add(-time.Duration(i) * 6 * time.Hour)
		cwd, origin := paper, "Codex Desktop"
		if worker {
			origin = "collie"
			cwd = []string{main, tree}[i%2]
		} else if i == 34 || i == 35 {
			cwd, origin = []string{main, tree}[i%2], "vscode"
		}
		cid := fmt.Sprintf("11111111-0000-0000-0000-%012d", i)
		aid := fmt.Sprintf("22222222-0000-0000-0000-%012d", i)
		// Newest 20 historical workers (1..20) plus both live, even the oldest.
		if live || (worker && i <= 20) || (!worker && i < 74) {
			want[cid], want[aid] = live, live
		}
		rollout := ""
		if live {
			rollout = filepath.Join(cx, cid+".jsonl")
			writeAgyFixture(t, rollout, "{\"type\":\"task_started\"}\n")
		}
		exec(db, `INSERT INTO threads(id,title,cwd,rollout_path,created_at,updated_at,originator)
			VALUES(?, '[collie] editable title', ?, ?, ?, ?, ?)`, cid, cwd, rollout, at.Unix(), at.Unix(), origin)
		uris, _ := json.Marshal([]string{"file:///" + cwd})
		status := "IDLE"
		if i == 33 {
			status = "CASCADE_RUN_STATUS_RUNNING"
		}
		exec(desktop, `INSERT INTO conversation_summaries(conversation_id,title,workspace_uris,status,last_modified_time)
			VALUES(?, 'You are worker example', ?, ?, ?)`, aid, string(uris), status, at.Format("2006-01-02 15:04:05"))
		// Imported CLI conversations share the desktop UUID. The first two
		// personal ones use exactly the same workspaces as the dispatched ones.
		if worker || i == 34 || i == 35 {
			agyFixtureTranscript(t, cliRoot, aid, "transcript.jsonl", at)
			exec(cli, `INSERT INTO conversation_summaries(conversation_id,title,workspace_uris) VALUES(?,'ordinary title',?)`, aid, string(uris))
		}
		if worker || i == 34 {
			ref := SessionRef{WorkerID: aid, HandleID: "handle-" + aid, ThreadID: aid, Epoch: 1}
			op := "open/" + aid
			exec(receipts, `INSERT INTO engine_ops(op_id,digest) VALUES(?,'')`, op)
			if i == 1 { // old response-only receipt
				exec(receipts, `UPDATE engine_ops SET status=200,response=? WHERE op_id=?`, refJSON(ref), op)
			} else if err := s.updateEngineReceipt(op, ref, i == 34, 200, []byte(refJSON(ref)), "ok"); err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				s.engines.active[aid] = &EngineHandle{identity: ref}
			}
		}
	}
	for _, store := range stores {
		exec(store, "COMMIT")
	}
	forgetDesktopRows()
	t.Cleanup(forgetDesktopRows)
	got := s.desktopSessions(nil, nil, now)
	for _, e := range got {
		live, ok := want[e.Session]
		if !ok || live != e.Live {
			t.Errorf("unexpected/duplicate session %s, live=%v", e.ID, e.Live)
		}
		delete(want, e.Session)
	}
	if len(want) != 0 {
		t.Errorf("missing sessions: %v", want)
	}
}

func TestExternalWorkerIdentity(t *testing.T) {
	s := &Server{sessionMeta: &sessionMetadata{loaded: true, byKey: map[string]*SessionMeta{
		"s:agy::owned":         {CollieWorker: true},
		"s:agy:other:personal": {CollieWorker: true},
	}}}
	rows := []desktopRow{
		{kind: "agy", session: "owned"},
		{kind: "agy", session: "personal", title: "[collie] personal"},
		{kind: "codex", session: "owned"},
	}
	s.classifyDesktopRows(rows)
	if !rows[0].worker || rows[1].worker || rows[2].worker {
		t.Fatalf("identity leaked across machines or engines: %+v", rows)
	}
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	header := (&Worker{Name: "a", Thread: "chat:main"}).briefHeader()
	line, _ := json.Marshal(map[string]string{"type": "USER_INPUT", "content": "<USER_REQUEST>\n" + header + "\n\nTask\n</USER_REQUEST>"})
	writeAgyFixture(t, path, string(line)+"\n")
	rows = []desktopRow{{kind: "agy", app: appAgyCLI, session: "legacy", path: path, title: "renamed"}}
	s.classifyDesktopRows(rows)
	if !rows[0].worker || legacyWorkerBrief("You are worker example") {
		t.Fatal("legacy brief detection")
	}
}

func TestExternalHubWorkerDedup(t *testing.T) {
	sp := &Super{st: &State{Workers: map[string]*Worker{
		"active": {Name: "active", Kind: "agy", Driver: acpDriver, Machine: "win", Session: "id", HandleID: "handle"},
	}}}
	list := []*External{
		{ID: "ag-id@win", Kind: "agy", Machine: "win", Session: "id"},
		{ID: "ag-id@elsewhere", Kind: "agy", Machine: "elsewhere", Session: "id"},
	}
	for i := 0; i < 80; i++ {
		list = append(list, &External{ID: fmt.Sprint(i), Kind: "codex", Session: fmt.Sprint(i)})
	}
	got := sp.engineSessions(list)
	if len(got) != 82 || got[0].ID != "ag-cli-id@win" || !got[0].Live || got[1].Live {
		t.Fatalf("aggregated %d rows: %+v / %+v", len(got), got[0], got[1])
	}
}

func TestExternalInternalRouterDreamExcludedAndLargeFirstInput(t *testing.T) {
	home := t.TempDir()
	cx := filepath.Join(home, ".codex")
	t.Setenv("CODEX_HOME", cx)
	if err := os.MkdirAll(cx, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteURI(filepath.Join(cx, "state_5.sqlite"), ""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(db *sql.DB, query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(db, `CREATE TABLE threads (id TEXT PRIMARY KEY, name TEXT, title TEXT,
		first_user_message TEXT, cwd TEXT, rollout_path TEXT, created_at_ms INTEGER,
		updated_at_ms INTEGER, created_at INTEGER, updated_at INTEGER, originator TEXT,
		model TEXT, reasoning_effort TEXT, archived INTEGER DEFAULT 0, source TEXT DEFAULT 'vscode')`)
	cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	cli := agyFixtureDB(t, cliRoot)
	desktop := agyFixtureDB(t, filepath.Join(home, ".gemini", "antigravity"))
	receipts, err := openSendReceipts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer receipts.Close()

	stores := []*sql.DB{db, cli, desktop, receipts}
	for _, store := range stores {
		store.SetMaxOpenConns(1)
		exec(store, "BEGIN")
	}
	s := &Server{home: home, node: true, receipts: receipts, receiptReader: receipts, engines: &EngineManager{active: map[string]*EngineHandle{}}}
	now := time.Now().UTC().Truncate(time.Second)
	const repo = "C:/Users/me/Documents/ChatGPT/Collie"
	const paper = "C:/Users/me/Documents/大论文"
	const routerDir = "C:/Users/me/.collie/router"
	const dreamDir = "C:/Users/me/.collie/dream/sub"
	want := map[string]bool{}
	forbidden := map[string]bool{}

	for i := 0; i < 25+20+40; i++ {
		at := now.Add(-time.Duration(i) * time.Hour)
		cid := fmt.Sprintf("33333333-0000-0000-0000-%012d", i)
		aid := fmt.Sprintf("44444444-0000-0000-0000-%012d", i)
		cwd, origin := paper, "Codex Desktop"
		switch {
		case i < 25:
			forbidden[cid], forbidden[aid] = true, true
			origin = "collie" // ensure internal Codex router/dream never consume worker slots
			switch {
			case i < 8:
				cwd = repo
				for _, id := range []string{cid, aid} {
					handle := "rh-" + id
					if i == 0 {
						handle = "" // verify router-open/ only requires ThreadID
					}
					ref := SessionRef{WorkerID: routerName, HandleID: handle, ThreadID: id, Epoch: 1}
					exec(receipts, `INSERT INTO engine_ops(op_id,digest,status,response) VALUES(?,'',200,?)`, "router-open/"+id, refJSON(ref))
				}
			case i < 16:
				cwd = repo
				for _, id := range []string{cid, aid} {
					ref := SessionRef{WorkerID: dreamName, HandleID: "dh-" + id, ThreadID: id, Epoch: 1}
					exec(receipts, `INSERT INTO engine_ops(op_id,digest,status,response) VALUES(?,'',200,?)`, "dream-open/"+id, refJSON(ref))
				}
			case i < 20:
				cwd = routerDir
			default:
				cwd = dreamDir
			}
		case i < 45:
			cwd, origin = repo, "collie"
			want[cid], want[aid] = true, true
			ref := SessionRef{WorkerID: aid, HandleID: "wh-" + aid, ThreadID: aid, Epoch: 1}
			op := "open/" + aid
			exec(receipts, `INSERT INTO engine_ops(op_id,digest) VALUES(?,'')`, op)
			if err := s.updateEngineReceipt(op, ref, false, 200, []byte(refJSON(ref)), "ok"); err != nil {
				t.Fatal(err)
			}
		default:
			want[cid], want[aid] = true, true
		}

		exec(db, `INSERT INTO threads(id,title,cwd,rollout_path,created_at,updated_at,originator)
			VALUES(?, ?, ?, '', ?, ?, ?)`, cid, fmt.Sprintf("codex-%d", i), cwd, at.Unix(), at.Unix(), origin)
		uris, _ := json.Marshal([]string{"file:///" + cwd})
		exec(desktop, `INSERT INTO conversation_summaries(conversation_id,title,workspace_uris,status,last_modified_time)
			VALUES(?, ?, ?, 'IDLE', ?)`, aid, fmt.Sprintf("agy-%d", i), string(uris), at.Format("2006-01-02 15:04:05"))
		agyFixtureTranscript(t, cliRoot, aid, "transcript.jsonl", at)
		exec(cli, `INSERT INTO conversation_summaries(conversation_id,title,workspace_uris) VALUES(?,?,?)`, aid, fmt.Sprintf("agy-cli-%d", i), string(uris))
	}
	for _, store := range stores {
		exec(store, "COMMIT")
	}
	forgetDesktopRows()
	t.Cleanup(forgetDesktopRows)

	got := s.desktopSessions(nil, nil, now)
	for _, e := range got {
		if forbidden[e.Session] {
			t.Errorf("internal session leaked: %s (%s)", e.ID, e.Cwd)
		}
		if !want[e.Session] {
			t.Errorf("unexpected/duplicate session: %s", e.ID)
		}
		delete(want, e.Session)
	}
	if len(want) != 0 {
		t.Errorf("missing %d expected sessions: %v", len(want), want)
	}

	// Verify >20 KiB first USER_INPUT line parsing, legacy claimed_at guard,
	// timestamp fallback, and legacy worker brief detection.
	const personalID = "55555555-0000-0000-0000-000000000001"
	const legacyWorkerID = "55555555-0000-0000-0000-000000000002"
	personalPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	personalAt := now.Add(-time.Hour)
	personalLine, _ := json.Marshal(map[string]string{
		"type":       "USER_INPUT",
		"created_at": personalAt.Format(time.RFC3339Nano),
		"content":    "<USER_REQUEST>\nPersonal large prompt " + strings.Repeat("a", 20<<10) + "\n</USER_REQUEST>",
	})
	writeAgyFixture(t, personalPath, string(personalLine)+"\n")
	legacyRef := SessionRef{WorkerID: personalID, HandleID: "lh-1", ThreadID: personalID, Epoch: 1}
	exec(receipts, `INSERT INTO engine_ops(op_id,digest,claimed_at,boot_id,status,session_ref,response) VALUES(?,'',?,'boot1',200,?,?)`,
		"open/legacy-personal", now.UnixMilli(), refJSON(legacyRef), refJSON(legacyRef))

	workerPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	header := (&Worker{Name: "w1", Thread: "chat:main", CreatedAt: now}).briefHeader()
	workerLine, _ := json.Marshal(map[string]string{
		"type":      "USER_INPUT",
		"timestamp": now.Format(time.RFC3339Nano),
		"content":   "<USER_REQUEST>\n" + header + "\n\n" + strings.Repeat("b", 20<<10) + "\n</USER_REQUEST>",
	})
	writeAgyFixture(t, workerPath, string(workerLine)+"\n")

	rows := []desktopRow{
		{kind: "agy", app: appAgyCLI, session: personalID, path: personalPath},
		{kind: "agy", app: appAgyCLI, session: legacyWorkerID, path: workerPath},
	}
	s.classifyDesktopRows(rows)
	if rows[0].worker {
		t.Fatalf("large personal first input misclassified as worker: %+v", rows[0])
	}
	if !rows[0].created.Equal(personalAt) || !strings.HasPrefix(rows[0].title, "Personal large prompt ") {
		t.Fatalf("large personal first input metadata lost: created=%v title=%q", rows[0].created, rows[0].title)
	}
	if !rows[1].worker {
		t.Fatalf("large legacy worker brief not detected: %+v", rows[1])
	}
	if !rows[1].created.Equal(now) {
		t.Fatalf("timestamp fallback failed: created=%v want=%v", rows[1].created, now)
	}
}

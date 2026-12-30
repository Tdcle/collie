package collie

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCollectAllExternalMixedMachines(t *testing.T) {
	externalCache.Lock()
	oldList, oldAt := externalCache.list, externalCache.at
	externalCache.list, externalCache.at = []*External{{ID: "local"}}, time.Now()
	externalCache.Unlock()
	oldRemote := remoteExternal
	offline := &External{ID: "saved@c", Live: true, CanSend: true}
	remoteExternal = &remoteLists{m: map[string]*remoteList{
		"b": {at: time.Now(), list: []*External{{ID: "cached@b"}}},
		"c": {list: []*External{offline}},
	}}
	t.Cleanup(func() {
		remoteExternal = oldRemote
		externalCache.Lock()
		externalCache.list, externalCache.at = oldList, oldAt
		externalCache.Unlock()
	})

	s := &Server{fleet: newFleet("hub", t.TempDir())}
	for _, id := range []string{"a", "b", "c", "d"} {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, map[string]any{"sessions": []*External{{ID: "fresh"}}})
		})
		s.fleet.attach(&Machine{ID: id, Name: id, Online: id != "c",
			client: &http.Client{Transport: &nodeHTTPTransport{handler: handler}}})
	}
	// Equal timestamps keep machine order even when network results arrive last.
	for _, fresh := range []bool{false, true} {
		want := []string{"local", "fresh@a", "cached@b", "saved@c", "fresh@d"}
		if fresh {
			want[2] = "fresh@b"
		}
		got := s.collectAllExternal(fresh)
		var ids []string
		for _, e := range got {
			ids = append(ids, e.ID)
		}
		if !slices.Equal(ids, want) || got[3].CanSend || !offline.CanSend || !offline.Live {
			t.Fatalf("fresh=%v: sessions %v, want %v with a read-only offline copy", fresh, ids, want)
		}
	}
}

func TestParseEtime(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"05:07":      5*time.Minute + 7*time.Second,
		"01:06:25":   time.Hour + 6*time.Minute + 25*time.Second,
		"2-03:00:01": 51*time.Hour + time.Second,
	} {
		if got := parseEtime(in); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
}

func TestProgName(t *testing.T) {
	for want, args := range map[string][]string{
		"claude": {"/Users/x/.local/bin/claude", "--resume", "id"},
		"codex":  {"node", "/usr/lib/node_modules/@openai/codex/bin/codex.js"},
		"zsh":    {"-zsh"},
	} {
		if got := progName(args); got != want {
			t.Errorf("%v: %q, want %q", args, got, want)
		}
	}
}

func TestIsDesktopOrHelperProc(t *testing.T) {
	desktopOrHelpers := []struct {
		kind string
		args []string
	}{
		{"codex", []string{`C:\Program Files\WindowsApps\OpenAI.Codex_26.311.21342.0_x64__2p2nqsd0c76g0\app\Codex.exe`}},
		{"codex", []string{`C:\Program Files\WindowsApps\OpenAI.Codex_26.311.21342.0_x64__2p2nqsd0c76g0\app\resources\codex.exe`, "app-server"}},
		{"codex", []string{`C:\Users\26422\AppData\Local\Programs\Codex\Codex.exe`, "--type=renderer"}},
		{"codex", []string{"/Applications/Codex.app/Contents/MacOS/Codex"}},
		{"claude", []string{"/Applications/Claude.app/Contents/MacOS/Claude"}},
		{"codex", []string{"codex", "mcp-server"}},
		{"codex", []string{"codex", "exec", "fix bug"}},
		{"claude", []string{"claude", "--output-format", "stream-json"}},
	}
	for _, tc := range desktopOrHelpers {
		if !isDesktopOrHelperProc(tc.kind, tc.args) {
			t.Errorf("expected desktop/helper filter to exclude (%s, %v)", tc.kind, tc.args)
		}
	}

	interactiveCLIs := []struct {
		kind string
		args []string
	}{
		{"codex", []string{`C:\Users\26422\AppData\Roaming\npm\node_modules\@openai\codex\bin\codex.js`}},
		{"claude", []string{`C:\Users\26422\.local\bin\claude.exe`, "--resume", "abc"}},
		{"codex", []string{"/opt/homebrew/bin/codex", "-m", "gpt-5.4"}},
		{"claude", []string{"/Users/alice/.local/bin/claude"}},
	}
	for _, tc := range interactiveCLIs {
		if isDesktopOrHelperProc(tc.kind, tc.args) {
			t.Errorf("expected interactive CLI to remain visible: (%s, %v)", tc.kind, tc.args)
		}
	}
}

// COLLIE_EXTERNAL=1 go test -run TestExternalLive -v prints what this machine finds.
func TestExternalLive(t *testing.T) {
	if os.Getenv("COLLIE_EXTERNAL") == "" {
		t.Skip("set COLLIE_EXTERNAL=1")
	}
	home, _ := os.UserHomeDir()
	s := &Server{home: home}
	for _, e := range s.externalSessions() {
		t.Logf("%s app=%q cwd=%s session=%s title=%q path=%s", e.ID, e.App, e.Cwd, e.Session, e.Title, e.path)
	}
}

func TestExternalCodexRolloutScan(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	now := time.Now().Truncate(time.Second)
	day := now.UTC()
	dir := filepath.Join(root, "sessions", day.Format("2006"), day.Format("01"), day.Format("02"))
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(id, cwd string, mtime time.Time) string {
		t.Helper()
		meta, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]string{"id": id, "cwd": cwd}})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "rollout-"+id+".jsonl")
		if err := os.WriteFile(path, append(meta, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return path
	}
	oldest := now.Add(-time.Hour)
	write("older", `C:\WORK\Repo`, now.Add(-time.Minute))
	write("tie-a", `c:/work/repo/`, now)
	// Glob visits sibling directories by name. Sorting joined path strings
	// would put "03-extra/rollout-..." before "03/rollout-..." on both OSes.
	dir += "-extra"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	win := write("tie-z", `\\?\C:\Work\Repo`, now)
	unix := write("unix", "/work/Repo", oldest.Add(-5*time.Second))
	write("stale", "/other", oldest.Add(-6*time.Second))
	unc := write("unc", "//HOST/Share/Σ", now)
	backslash := write("backslash", `\\Server\Share\Docs`, now)
	unknown := write("unknown", "", now)
	dot := write("dot", ".", now.Add(time.Second))
	tests := []struct {
		cwd          string
		start        time.Time
		wantPath, id string
	}{
		{`c:/WORK/repo`, now.Add(5 * time.Second), win, "tie-z"},
		{`C:\work\Repo\`, oldest, win, "tie-z"},
		{`C:\Work\Repo`, now.Add(6 * time.Second), "", ""},
		{"/work/./Repo/", oldest, unix, "unix"},
		{"/work/repo", oldest, "", ""},
		{"/other", oldest, "", ""},
		{`\\host\share\ς`, now, unc, "unc"},
		{"//server/share/docs", now, backslash, "backslash"},
		{"/missing", now, "", ""},
		{"", now, unknown, "unknown"},
		{".", now, dot, "dot"},
	}
	var sessions []*External
	for i, tc := range tests {
		sessions = append(sessions, &External{Kind: "codex", PID: i + 1, Cwd: tc.cwd, Started: tc.start})
	}
	s := &Server{}
	scans := 0
	scan := func(cutoff time.Time) codexRolloutIndex {
		scans++
		if !cutoff.Equal(oldest.Add(-5 * time.Second)) {
			t.Errorf("scan cutoff %v, want oldest start minus 5 seconds", cutoff)
		}
		return s.scanCodexRollouts(cutoff)
	}
	locateExternalCodex(nil, scan)
	if scans != 0 {
		t.Fatalf("scanned with no Codex candidates")
	}
	locateExternalCodex(sessions, scan)
	if scans != 1 {
		t.Fatalf("scanned %d times for %d processes, want once", scans, len(sessions))
	}
	for i, tc := range tests {
		e := sessions[i]
		if e.path != tc.wantPath || e.Session != tc.id || (e.format == "codex") != (tc.wantPath != "") {
			t.Errorf("pid %d cwd %q: got (%q, %q, %q), want path %q session %q", e.PID, e.Cwd, e.path, e.Session, e.format, tc.wantPath, tc.id)
		}
	}
	// A new pass must see activity that happened after the first snapshot.
	newest := write("new", `c:/work/repo`, now.Add(time.Minute))
	locateExternalCodex(sessions, scan)
	e := sessions[2]
	if scans != 2 || e.path != newest || e.Session != "new" || !e.Updated.Equal(now.Add(time.Minute)) {
		t.Fatalf("second pass: scans=%d, path=%q session=%q updated=%v", scans, e.path, e.Session, e.Updated)
	}
}

func TestExternalCodexRolloutDatePruningAndExplicitID(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)

	// Pick a fixed UTC time near 02:00 so (now - 20h) lands on the previous UTC day.
	now := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	since := now.Add(-1 * time.Hour) // floor = 2026-12-09 01:00 UTC -> minY/M/D = 2026/12/09

	writeInDay := func(y, m, d, id, cwd string, mtime time.Time) string {
		t.Helper()
		dir := filepath.Join(root, "sessions", y, m, d)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		meta, err := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]string{"id": id, "cwd": cwd}})
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "rollout-"+id+".jsonl")
		if err := os.WriteFile(p, append(meta, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Historical directories strictly before 2026/12/09 must be pruned even if a
	// file inside has a fresh mtime.
	prunedOldYear := writeInDay("2024", "05", "01", "old-year-id", `C:\Work\PrunedYear`, now)
	_ = writeInDay("2026", "11", "30", "old-month-id", `C:\Work\PrunedMonth`, now)
	_ = writeInDay("2026", "12", "08", "old-day-id", `C:\Work\PrunedDay`, now)

	// Previous UTC day (2026/12/09) is within the 24h cross-day cushion and must be visited.
	prevDay := writeInDay("2026", "12", "09", "prev-day-id", `c:/Work/CrossDay/`, now)
	// Same UTC day (2026/12/10) with Windows path variant.
	today := writeInDay("2026", "12", "10", "today-id", `\\?\C:\Work\Today`, now)

	s := &Server{home: root}
	idx := s.scanCodexRollouts(since)

	if got := idx.latest(`C:\Work\PrunedYear`); got.path != "" {
		t.Fatalf("expected 2024/05/01 to be pruned, got %q", got.path)
	}
	if got := idx.latest(`C:\Work\PrunedMonth`); got.path != "" {
		t.Fatalf("expected 2026/11/30 to be pruned, got %q", got.path)
	}
	if got := idx.latest(`C:\Work\PrunedDay`); got.path != "" {
		t.Fatalf("expected 2026/12/08 to be pruned, got %q", got.path)
	}
	if got := idx.latest(`C:\WORK\crossday`); got.path != prevDay || got.id != "prev-day-id" {
		t.Fatalf("cross-day rollout missed: got %+v, want %q", got, prevDay)
	}
	if got := idx.latest(`c:/work/today/`); got.path != today || got.id != "today-id" {
		t.Fatalf("today rollout missed: got %+v, want %q", got, today)
	}

	// Explicit ID lookup must still find historical rollouts outside the recent date window.
	gotPath, gotFmt := s.findTranscriptByExplicitID("codex", "old-year-id")
	if gotPath != prunedOldYear || gotFmt != "codex" {
		t.Fatalf("findTranscriptByExplicitID = (%q, %q), want (%q, codex)", gotPath, gotFmt, prunedOldYear)
	}
}

func TestSaveExternalSnapshotDeduplicatesIdenticalWrites(t *testing.T) {
	t.Parallel()
	srv, sp := newTestServerEnv(t)
	if _, err := sp.db.Exec(`
		CREATE TABLE kv_writes (n INTEGER NOT NULL DEFAULT 0);
		INSERT INTO kv_writes VALUES (0);
		CREATE TRIGGER kv_ext_ins AFTER INSERT ON kv WHEN NEW.k='ext_snapshot:win' BEGIN UPDATE kv_writes SET n=n+1; END;
		CREATE TRIGGER kv_ext_upd AFTER UPDATE ON kv WHEN NEW.k='ext_snapshot:win' BEGIN UPDATE kv_writes SET n=n+1; END;
	`); err != nil {
		t.Fatal(err)
	}
	writes := func() int {
		t.Helper()
		var n int
		if err := sp.db.QueryRow(`SELECT n FROM kv_writes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	list1 := []*External{{ID: "cx-1@win", Kind: "codex", Machine: "win", Session: "s1", Title: "first"}}
	srv.saveExternalSnapshot("win", list1)
	if got := writes(); got != 1 {
		t.Fatalf("initial save writes = %d, want 1", got)
	}
	srv.saveExternalSnapshot("win", list1)
	srv.saveExternalSnapshot("win", []*External{{ID: "cx-1@win", Kind: "codex", Machine: "win", Session: "s1", Title: "first"}})
	if got := writes(); got != 1 {
		t.Fatalf("identical save writes = %d, want 1", got)
	}
	list2 := []*External{{ID: "cx-1@win", Kind: "codex", Machine: "win", Session: "s1", Title: "updated"}}
	srv.saveExternalSnapshot("win", list2)
	if got := writes(); got != 2 {
		t.Fatalf("changed save writes = %d, want 2", got)
	}
	srv.clearExternalSnapshotHash("win")
	srv.saveExternalSnapshot("win", list2)
	if got := writes(); got != 3 {
		t.Fatalf("post-clear save writes = %d, want 3", got)
	}
}

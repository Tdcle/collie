package collie

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var genericTitles = map[string]bool{
	"": true, "claude": true, "claude code": true, "codex": true, "agy": true, "antigravity": true,
	"bash": true, "zsh": true, "powershell": true, "pwsh": true, "cmd": true, "cmd.exe": true, "powershell.exe": true, "pwsh.exe": true,
}

var codexNames struct {
	sync.Mutex
	path   string
	mod    time.Time
	byName map[string]string
}

func (s *Server) codexIDByNameAndCwd(name, cwd string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if id := s.indexedCodexID(name); id != "" {
		return id
	}
	path := s.codexStateDB()
	if path == "" {
		return ""
	}
	db, err := sql.Open("sqlite", sqliteURI(path, "mode=ro&_pragma=busy_timeout(2000)"))
	if err != nil {
		return ""
	}
	defer db.Close()
	if cwd != "" {
		norm := cwd
		if isWindowsPath(norm) {
			norm = winClean(norm)
		}
		var dbID string
		if db.QueryRow(`SELECT id FROM threads WHERE archived = 0 AND (name = ? OR title = ? OR first_user_message = ?) AND LOWER(cwd) = LOWER(?) ORDER BY updated_at DESC LIMIT 1`,
			name, name, name, norm).Scan(&dbID) == nil && dbID != "" {
			return dbID
		}
	}
	var dbID string
	if db.QueryRow(`SELECT id FROM threads WHERE archived = 0 AND (name = ? OR title = ? OR first_user_message = ?) ORDER BY updated_at DESC LIMIT 1`,
		name, name, name).Scan(&dbID) == nil {
		return dbID
	}
	return ""
}

func (s *Server) resolveCodexPaneSession(terminalTitle, cwd string) string {
	tt := terminalTitle
	if i := strings.LastIndex(tt, " | "); i > 0 {
		tt = tt[:i]
	}
	tt = strings.TrimSpace(tt)
	if id := s.codexIDByNameAndCwd(tt, cwd); id != "" {
		return id
	}
	// If there is only a single active non-archived thread in this exact cwd,
	// or a recently updated thread in this cwd when terminalTitle is still generic.
	if cwd != "" && (tt == "" || genericTitles[strings.ToLower(tt)]) {
		if path := s.codexStateDB(); path != "" {
			if db, err := sql.Open("sqlite", sqliteURI(path, "mode=ro&_pragma=busy_timeout(2000)")); err == nil {
				defer db.Close()
				norm := cwd
				if isWindowsPath(norm) {
					norm = winClean(norm)
				}
				var dbID string
				if db.QueryRow(`SELECT id FROM threads WHERE archived = 0 AND LOWER(cwd) = LOWER(?) ORDER BY updated_at DESC LIMIT 1`, norm).Scan(&dbID) == nil {
					return dbID
				}
			}
		}
	}
	return ""
}

// Read the index without holding the cache lock. Each reader uses its own
// snapshot even if another server refreshes a different CODEX_HOME.
func (s *Server) indexedCodexID(name string) string {
	path := filepath.Join(s.codexHome(), "session_index.jsonl")
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	codexNames.Lock()
	if codexNames.path == path && fi.ModTime().Equal(codexNames.mod) {
		id := codexNames.byName[name]
		codexNames.Unlock()
		return id
	}
	codexNames.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	byName := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" {
			byName[e.Name] = e.ID
		}
	}
	if sc.Err() == nil {
		codexNames.Lock()
		codexNames.path, codexNames.mod, codexNames.byName = path, fi.ModTime(), byName
		codexNames.Unlock()
	}
	return byName[name]
}

// Keep the legacy endpoint for older clients. Native workers have no pane titles.
func (s *Server) getTitles(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"sessions": map[string]any{}})
}

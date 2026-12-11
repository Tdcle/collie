package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

type notebookFile struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Machine   string `json:"machine"`
	Worker    string `json:"worker"`
	EntryID   string `json:"entry_id"`
	Source    string `json:"source"`
	UpdatedAt int64  `json:"updated_at"`
}

type notebookPin struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	EntryID   string `json:"entry_id"`
	Title     string `json:"title"`
	Excerpt   string `json:"excerpt"`
	Path      string `json:"path"`
	Machine   string `json:"machine"`
	Worker    string `json:"worker"`
	Note      string `json:"note"`
	CreatedAt int64  `json:"created_at"`
}

func notebookMachine(id string) string {
	id = strings.TrimSpace(id)
	if id == "hub" {
		return ""
	}
	return id
}

func notebookEntryWorker(e *Entry) string {
	if e.Role == "event" {
		return e.Ref
	}
	if e.Re != nil {
		return e.Re.Worker
	}
	return ""
}

func (s *Server) notebookMachines() map[string]Machine {
	machines := map[string]Machine{"": {Home: s.home}}
	if s.herdr != nil {
		for _, m := range s.allMachines() {
			machines[m.ID] = m
		}
	}
	return machines
}

var (
	notebookLine = regexp.MustCompile(`(?i)(?:#L\d+(?:-L?\d+)?|:\d+(?::\d+)?)$`)
	// Consume links (including their labels), flags and code as whole tokens:
	// a local-looking substring inside a URL or shell argument is not a file.
	notebookTokens = regexp.MustCompile("(?s)\x60\x60\x60.*?(?:\x60\x60\x60|$)|" +
		`!?\[[^\]\n]*\]\(\s*(?:<([^>\n]+)>|([^)\s]+))(?:\s+"[^"\n]*")?\s*\)|` +
		"[-]{1,2}[^\\s\u3002，；]*=(?:\"[^\"\\n]*\"|'[^'\\n]*'|\x60[^\x60\\n]*\x60|[^\\s，；。]+)|" +
		"\x60([^\x60\\n]*)\x60|" + `"([^"\n]+)"|'([^'\n]+)'|<([^>\n]+)>|` +
		"[^\u3000\\s，。；、：（）【】()<>\x60\"',;]+")
)

// Inferred paths need a directory component to distinguish them from prose.
func notebookPath(raw, cwd string, m Machine, structured bool) (string, string) {
	p := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(p), "file://") {
		p = agyCLIWorkspace(p)
	}
	p = stripExtendedPrefix(p)
	if p == "" || strings.HasPrefix(p, "-") || strings.HasPrefix(p, "#") || strings.HasPrefix(p, "//") ||
		strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`) ||
		strings.ContainsAny(p, "<>\"|\x60*?=;$") || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return "", ""
	}
	slash := strings.ReplaceAll(p, `\`, "/")
	tail := slash
	if isWindowsPath(p) && len(p) >= 2 && p[1] == ':' {
		tail = slash[2:]
	}
	if strings.Contains(tail, ":") || strings.HasPrefix(strings.ToLower(slash), "www.") {
		return "", ""
	}
	if !structured && !strings.Contains(slash, "/") {
		return "", ""
	}
	// Reject domain-like relative URLs and hidden directories in inferred text.
	first, _, hasDir := strings.Cut(slash, "/")
	if !structured {
		if hasDir && (strings.ContainsAny(first, " \t") || (strings.Contains(first, ".") && !strings.HasPrefix(first, "."))) {
			return "", ""
		}
		for _, dir := range strings.Split(slash[:strings.LastIndex(slash, "/")], "/") {
			if strings.HasPrefix(dir, ".") && dir != "." && dir != ".." {
				return "", ""
			}
		}
	}
	if slash == "~" || path.Base(slash) == "." || path.Base(slash) == ".." || isDriveRoot(p) {
		return "", ""
	}
	switch {
	case strings.HasPrefix(slash, "~/") && m.Home != "":
		p = expandIn(m.Home, slash)
	case isWindowsPath(p):
		p = winClean(p)
	case strings.HasPrefix(slash, "/"), strings.HasPrefix(slash, "~/"), cwd == "":
		p = path.Clean(slash)
	default:
		p = expandIn(cwd, slash)
	}
	for _, prefix := range []string{"/dev/", "/proc/", "/sys/", "/bin/", "/sbin/", "/usr/bin/", "/usr/sbin/"} {
		if strings.HasPrefix(p, prefix) {
			return "", ""
		}
	}
	key := p
	if isWindowsPath(p) || m.isWindows() {
		key = windowsPathKey(p)
	}
	return p, key
}

func notebookTextPaths(body string, emit func(string)) {
	if !strings.ContainsAny(body, `/\[`) {
		return
	}
	for _, match := range notebookTokens.FindAllStringSubmatch(body, -1) {
		token := match[0]
		if strings.HasPrefix(token, "\x60\x60\x60") || strings.HasPrefix(token, "-") {
			continue
		}
		link := match[1] != "" || match[2] != ""
		for _, value := range match[1:] {
			if value != "" {
				token = value
				break
			}
		}
		if link {
			token, _, _ = strings.Cut(token, "#")
			if !strings.HasPrefix(strings.ToLower(token), "file://") {
				p, err := url.PathUnescape(token)
				if err != nil {
					continue
				}
				token = p
			}
		}
		token = notebookLine.ReplaceAllString(strings.TrimRight(token, ".!?"), "")
		// A Markdown destination can be relative, including a single filename.
		// Keep the prose noise rules (including hidden directories) for links.
		if link && !strings.ContainsAny(token, `/\:`) {
			token = "./" + token
		}
		if strings.ContainsAny(token, `/\`) {
			emit(token)
		}
	}
}

type notebookFiles struct {
	machines map[string]Machine
	files    map[[2]string]notebookFile
}

// Legacy chat messages and user messages can lack a machine binding. An
// absolute path under exactly one advertised home supplies that context.
func (n *notebookFiles) chatMachine(raw, fallback string) string {
	if strings.HasPrefix(strings.ToLower(raw), "file://") {
		raw = agyCLIWorkspace(raw)
	}
	if !path.IsAbs(raw) && !isWindowsPath(raw) {
		return fallback
	}
	match, found := "", false
	for id, m := range n.machines {
		if m.Home == "" || isWindowsPath(m.Home) != isWindowsPath(raw) {
			continue
		}
		if rel := tildeIn(m.Home, raw); strings.HasPrefix(rel, "~/") || strings.HasPrefix(rel, `~\`) {
			if found {
				return fallback
			}
			match, found = id, true
		}
	}
	if found {
		return match
	}
	return fallback
}

// Apply the automatic deliverable policy to the resolved path, including for
// explicit artifacts. Artifact labels are for display and pins are user-selected.
func notebookDeliverable(p string) bool {
	slash := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	dir, name := path.Split(slash)
	switch name {
	case "router.md", "agents.md", "skill.md", "readme.md", "changelog.md", "upstream_sync.md", "claude.md", "index.md":
		return false
	}
	if strings.Contains("/"+dir, "/memory/tasks/") {
		return false
	}
	for _, part := range strings.Split(dir, "/") {
		switch part {
		case "internal", "web", "scripts", ".git", ".github", "node_modules", ".system_generated", ".cache",
			"tmp", "temp", "%temp%", "%tmp%", "build", "dist", "bin":
			return false
		}
	}
	switch path.Ext(name) {
	case ".md", ".pdf", ".docx", ".doc", ".txt", ".tex", ".rtf", ".html", ".htm",
		".xlsx", ".xls", ".csv", ".tsv", ".pptx", ".ppt",
		".png", ".jpg", ".jpeg", ".webp", ".svg", ".gif", ".zip", ".tgz":
		return true
	case ".gz":
		return strings.HasSuffix(name, ".tar.gz")
	}
	return false
}

func (n *notebookFiles) add(item notebookFile, raw, cwd string, structured bool) {
	item.Machine = notebookMachine(item.Machine)
	p, key := notebookPath(raw, cwd, n.machines[item.Machine], structured)
	if p == "" || !notebookDeliverable(p) {
		return
	}
	item.Path, item.Name = p, firstNonEmpty(item.Name, baseOfPath(p))
	id := [2]string{item.Machine, key}
	if prev, ok := n.files[id]; ok {
		// Keep the strongest provenance and the time of the latest mention.
		rank := map[string]int{"artifact": 3, "report": 2, "chat": 1}
		if rank[prev.Source] > rank[item.Source] || (prev.Source == item.Source && prev.UpdatedAt >= item.UpdatedAt) {
			prev, item = item, prev
		}
		item.UpdatedAt = max(item.UpdatedAt, prev.UpdatedAt)
		item.EntryID = firstNonEmpty(item.EntryID, prev.EntryID)
	}
	n.files[id] = item
}

func (n *notebookFiles) addText(item notebookFile, body, cwd string) {
	notebookTextPaths(body, func(p string) { n.add(item, p, cwd, false) })
}

func (n *notebookFiles) collect(ctx context.Context, db *sql.DB) error {
	workers := map[string]*Worker{}
	var ordered []*Worker
	if err := loadRowsContext(ctx, db, `SELECT data FROM workers
		ORDER BY max(created_at,coalesce(unixepoch(json_extract(data,'$.report_at')),0)) DESC,name`, func(w *Worker) {
		workers[w.Name] = w
		ordered = append(ordered, w)
	}); err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT a.attempt_id,a.worker_name,a.machine,a.cwd,e.created_at,
		json_extract(j.value,'$.uri'),coalesce(json_extract(j.value,'$.name'),'')
		FROM task_events e JOIN task_attempts a ON a.attempt_id=e.attempt_id,
		json_each(e.payload_json,'$.artifacts') j
		WHERE e.audit_only=0 AND e.kind IN ('report_progress','report_result') AND json_extract(j.value,'$.uri') IS NOT NULL
		ORDER BY e.created_at DESC,e.scope_key,j.key`)
	if err != nil {
		return err
	}
	defer rows.Close()
	recorded := map[[2]string]bool{}
	for rows.Next() {
		item := notebookFile{Source: "artifact"}
		var attempt, cwd, uri string
		if err := rows.Scan(&attempt, &item.Worker, &item.Machine, &cwd, &item.UpdatedAt, &uri, &item.Name); err != nil {
			return err
		}
		if w := workers[item.Worker]; cwd == "" && w != nil && w.AttemptID == attempt {
			cwd = w.Cwd
		}
		recorded[[2]string{attempt, uri}] = true
		n.add(item, uri, cwd, true)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	ended := 0
	for _, w := range ordered {
		at := w.ReportAt
		if at.IsZero() {
			at = w.CreatedAt
		}
		item := notebookFile{Source: "report", Machine: w.Machine, Worker: w.Name, UpdatedAt: at.UnixMilli()}
		if w.Ended {
			ended++
		}
		if !w.Ended || ended <= keepEndedWorkers {
			n.addText(item, w.LastReport, w.Cwd)
		}
		for _, a := range w.Artifacts {
			if recorded[[2]string{w.AttemptID, a.URI}] {
				continue
			}
			item.Source, item.Name = "artifact", a.Name
			n.add(item, a.URI, w.Cwd, true)
		}
	}
	return loadRowsContext(ctx, db, `SELECT data FROM entries WHERE thread IN (?, '') ORDER BY n DESC`, func(e *Entry) {
		worker := notebookEntryWorker(e)
		if e.Role == "event" && (worker == "" || (e.Tone != "done" && e.Tone != "blocked")) {
			return
		}
		machine, cwd := e.Machine, ""
		if w := workers[worker]; w != nil && !w.CreatedAt.After(e.At) && (machine == "" || notebookMachine(machine) == notebookMachine(w.Machine)) {
			machine, cwd = w.Machine, w.Cwd
		}
		item := notebookFile{Source: "chat", EntryID: e.ID, Worker: worker, Machine: machine, UpdatedAt: e.At.UnixMilli()}
		notebookTextPaths(e.Text, func(p string) {
			file := item
			if worker == "" && machine == "" {
				file.Machine = n.chatMachine(p, machine)
			}
			n.add(file, p, cwd, false)
		})
	}, mainThread)
}

func (s *Server) notebook(w http.ResponseWriter, r *http.Request) {
	n := notebookFiles{s.notebookMachines(), map[[2]string]notebookFile{}}
	if err := s.sup.flush(); err != nil {
		fail(w, err)
		return
	}
	if err := n.collect(r.Context(), s.sup.db); err != nil {
		fail(w, err)
		return
	}
	params := r.URL.Query()
	query := strings.ToLower(strings.TrimSpace(params.Get("q")))
	files := []notebookFile{}
	for _, f := range n.files {
		if params.Has("machine") && notebookMachine(params.Get("machine")) != f.Machine {
			continue
		}
		if strings.Contains(strings.ToLower(strings.Join([]string{f.Path, f.Name, f.Machine, f.Worker, f.EntryID, f.Source}, "\n")), query) {
			files = append(files, f)
		}
	}
	sort.Slice(files, func(i, j int) bool {
		a, b := files[i], files[j]
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		if a.Machine != b.Machine {
			return a.Machine < b.Machine
		}
		return a.Path < b.Path
	})
	rows, err := s.sup.db.QueryContext(r.Context(), "SELECT "+notebookPinColumns+" FROM notebook_pins ORDER BY created_at DESC,id")
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	pins := []notebookPin{}
	for rows.Next() {
		var p notebookPin
		if err := p.scan(rows); err != nil {
			fail(w, err)
			return
		}
		pins = append(pins, p)
	}
	if err := rows.Err(); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"deliverables": files, "pins": pins})
}

const notebookPinColumns = "id,kind,entry_id,title,excerpt,path,machine,worker,note,created_at"

func (p *notebookPin) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&p.ID, &p.Kind, &p.EntryID, &p.Title, &p.Excerpt, &p.Path, &p.Machine, &p.Worker, &p.Note, &p.CreatedAt)
}

func (s *Server) pinNotebook(w http.ResponseWriter, r *http.Request) {
	var p notebookPin
	body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if readErr != nil || json.Unmarshal(body, &p) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid JSON body"})
		return
	}
	p.Machine, p.EntryID = notebookMachine(p.Machine), strings.TrimSpace(p.EntryID)
	var key string
	switch p.Kind {
	case "entry":
		if p.EntryID == "" {
			writeJSON(w, 400, map[string]string{"error": "entry_id required"})
			return
		}
	case "file":
		p.Path, key = notebookPath(p.Path, "", s.notebookMachines()[p.Machine], true)
		if key == "" {
			writeJSON(w, 400, map[string]string{"error": "valid file path required"})
			return
		}
	default:
		writeJSON(w, 400, map[string]string{"error": "kind must be entry or file"})
		return
	}
	id := uuid4()
	err := p.scan(s.sup.db.QueryRowContext(r.Context(), `INSERT INTO notebook_pins (`+notebookPinColumns+`,path_key)
		VALUES (?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET
		entry_id=excluded.entry_id,title=excluded.title,excerpt=excluded.excerpt,path=excluded.path,
		machine=excluded.machine,worker=excluded.worker,note=excluded.note RETURNING `+notebookPinColumns,
		id, p.Kind, p.EntryID, p.Title, p.Excerpt, p.Path, p.Machine, p.Worker, p.Note, time.Now().UnixMilli(), key))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"pin": p, "created": p.ID == id})
}

func (s *Server) unpinNotebook(w http.ResponseWriter, r *http.Request) {
	res, err := s.sup.db.ExecContext(r.Context(), "DELETE FROM notebook_pins WHERE id=?", r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	n, err := res.RowsAffected()
	if err != nil {
		fail(w, err)
		return
	}
	if n == 0 {
		writeJSON(w, 404, map[string]string{"error": "pin not found"})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

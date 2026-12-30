package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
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

type notebookStep struct {
	Status string `json:"status"`
	Text   string `json:"text"`
}

type notebookTask struct {
	Path      string         `json:"path"`
	Title     string         `json:"title"`
	Summary   string         `json:"summary"`
	Done      int            `json:"done"`
	Total     int            `json:"total"`
	Steps     []notebookStep `json:"steps"`
	UpdatedAt int64          `json:"updated_at"`
}

type notebookWorker struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Machine   string `json:"machine"`
	Status    string `json:"status"`
	Task      string `json:"task"`
	LastError string `json:"last_error"`
	UpdatedAt int64  `json:"updated_at"`
}

type notebookPending struct {
	EntryID   string `json:"entry_id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updated_at"`
}

type notebookActive struct {
	Tasks   []notebookTask    `json:"tasks"`
	Workers []notebookWorker  `json:"workers"`
	Pending []notebookPending `json:"pending"`
}

type notebookView struct {
	Date         string         `json:"date"`
	Active       notebookActive `json:"active"`
	Today        []notebookFile `json:"today_deliverables"`
	Older        []notebookFile `json:"older_deliverables"`
	OlderTotal   int            `json:"older_total"`
	TodayTotal   int            `json:"today_total,omitempty"`
	OlderMatches int            `json:"older_matches,omitempty"`
	Partial      []string       `json:"partial,omitempty"`
}

func notebookMachine(id string) string {
	id = strings.TrimSpace(id)
	if id == "hub" {
		return ""
	}
	return id
}

func notebookEntryWorker(e *Entry) string {
	if e.Re != nil {
		return e.Re.Worker
	}
	return ""
}

func (s *Server) notebookMachines() map[string]Machine {
	machines := map[string]Machine{"": {Home: s.home}}
	if s.fleet != nil {
		for _, m := range s.allMachines() {
			machines[m.ID] = m
		}
	}
	return machines
}

var (
	notebookLine   = regexp.MustCompile(`(?i)(?:#L\d+(?:-L?\d+)?|:\d+(?::\d+)?)$`)
	notebookMarkup = regexp.MustCompile("[\x60{\\[]|~~~")
	// Consume links (including labels), shell flags, assignments and
	// quoted function arguments as whole tokens.
	notebookTokens = regexp.MustCompile(`!?\[[^\]\n]*\]\(\s*(?:<([^>\n]+)>|([^)\s]+))(?:\s+"[^"\n]*")?\s*\)|` +
		`[-]{1,2}[^\s。，；]*=(?:"[^"\n]*"|'[^'\n]*'|[^\s，；。]+)|` +
		`[A-Za-z_][\w.]*\s*(?:=|\()\s*(?:"[^"\n]*"|'[^'\n]*')|` +
		`"([^"\n]+)"|'([^'\n]+)'|<([^>\n]+)>|` +
		"[^\u3000\\s，。；、：（）【】()<>\x60\"',;]+")
)

// Skip a fenced block or a backtick span as a unit, including any links
// inside. A shorter backtick run cannot close a longer delimiter.
func notebookAfterCode(body string) string {
	char := body[:1]
	rest := strings.TrimLeft(body, char)
	marker := body[:len(body)-len(rest)]
	if len(marker) >= 3 {
		info, lines, multiline := strings.Cut(rest, "\n")
		if multiline && !strings.Contains(info, marker) {
			for lines != "" {
				var line string
				line, lines, _ = strings.Cut(lines, "\n")
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, marker) && strings.Trim(line, char) == "" {
					return lines
				}
			}
			return ""
		}
	}
	for {
		i := strings.Index(rest, char)
		if i < 0 {
			return ""
		}
		run := rest[i:]
		rest = strings.TrimLeft(run, char)
		if len(run)-len(rest) == len(marker) {
			return rest
		}
	}
}

func notebookProse(body string) string {
	var prose strings.Builder
	for {
		mark := notebookMarkup.FindStringIndex(body)
		if mark == nil {
			prose.WriteString(body)
			return prose.String()
		}
		prose.WriteString(body[:mark[0]])
		body = body[mark[0]:]
		if body[0] == '`' || body[0] == '~' {
			body = notebookAfterCode(body)
		} else {
			dec := json.NewDecoder(strings.NewReader(body))
			var snippet json.RawMessage
			if err := dec.Decode(&snippet); err != nil {
				// A Markdown label, for example, is ordinary text.
				prose.WriteByte(body[0])
				body = body[1:]
				continue
			}
			body = body[dec.InputOffset():]
		}
		prose.WriteByte(' ')
	}
}

func notebookPath(raw string, m Machine) string {
	p := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(p), "file://") {
		u, err := url.Parse(p)
		if err != nil || u.User != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !strings.HasPrefix(u.Path, "/") {
			return ""
		}
		p = u.Path
		if len(p) >= 3 && isAlpha(p[1]) && p[2] == ':' {
			p = p[1:]
		}
	}
	p = stripExtendedPrefix(p)
	slash := strings.ReplaceAll(p, `\`, "/")
	drive := len(slash) >= 3 && isAlpha(slash[0]) && slash[1:3] == ":/"
	tail := slash
	if drive {
		tail = slash[2:]
	}
	if strings.HasPrefix(slash, "//") || strings.ContainsAny(tail, "<>\"|\x60*?=;$:") ||
		strings.IndexFunc(p, unicode.IsControl) >= 0 || !notebookDeliverable(slash) {
		return ""
	}
	switch {
	case drive:
		return winClean(p)
	case strings.HasPrefix(p, "~/"):
		if m.Home == "" {
			if clean := path.Clean(slash); strings.HasPrefix(clean, "~/") {
				return clean
			}
			return ""
		}
		return expandIn(m.Home, slash)
	case strings.HasPrefix(p, "/"):
		return path.Clean(slash)
	}
	return ""
}

func notebookTextPaths(body string, emit func(string)) {
	if !strings.ContainsAny(body, `/\[`) {
		return
	}
	for _, match := range notebookTokens.FindAllStringSubmatch(notebookProse(body), -1) {
		token := match[0]
		if strings.HasPrefix(token, "-") {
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
		dir, _ := path.Split(strings.ReplaceAll(token, `\`, "/"))
		hidden := false
		for part := range strings.SplitSeq(dir, "/") {
			if strings.HasPrefix(part, ".") && part != "." && part != ".." {
				hidden = true
				break
			}
		}
		if !hidden && strings.ContainsAny(token, `/\`) {
			emit(token)
		}
	}
}

type notebookFiles struct {
	machines map[string]Machine
	files    map[[2]string]notebookFile
}

// Apply the automatic deliverable policy to the resolved path, including for
// explicit artifacts. Artifact labels are for display only.
func notebookDeliverable(p string) bool {
	slash := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	dir, name := path.Split(slash)
	switch name {
	case "router.md", "agents.md", "skill.md", "readme.md", "changelog.md", "upstream_sync.md", "claude.md", "index.md":
		return false
	}
	if (len(slash) >= 3 && slash[1] == ':' && strings.HasPrefix(slash[2:], "/repo/")) ||
		strings.HasPrefix(slash, "/path/to/") || strings.HasPrefix(slash, "/your/") {
		return false
	}
	for _, prefix := range []string{"/dev/", "/proc/", "/sys/", "/bin/", "/sbin/", "/usr/bin/", "/usr/sbin/"} {
		if strings.HasPrefix(slash, prefix) {
			return false
		}
	}

	for _, part := range strings.Split(dir, "/") {
		switch part {
		case ".collie", "memory", "notes", "dreams", "tasks", "skills", "...", "…", ".codex",
			"internal", "web", "scripts", ".git", ".github", "node_modules", ".system_generated", ".cache",
			"tmp", "temp", "%temp%", "%tmp%", "build", "dist", "bin":
			return false
		}
	}
	switch path.Ext(name) {
	case ".md", ".pdf", ".docx", ".doc", ".txt", ".tex", ".rtf", ".html", ".htm",
		".xlsx", ".xls", ".csv", ".tsv", ".pptx", ".ppt",
		".png", ".jpg", ".jpeg", ".webp", ".svg", ".gif", ".zip", ".tgz",
		".apk", ".msi", ".dmg", ".ipa", ".deb", ".rpm":
		return true
	case ".exe":
		return !strings.HasSuffix(name, ".pending.exe") && !strings.HasPrefix(name, ".collie-stage-")
	case ".gz":
		return strings.HasSuffix(name, ".tar.gz")
	}
	return false
}

func winPathHasPrefix(p, home string) bool {
	if home == "" || !isWindowsPath(home) {
		return false
	}
	pc, hc := winClean(p), winClean(home)
	if strings.EqualFold(pc, hc) {
		return true
	}
	prefix := hc
	if !strings.HasSuffix(prefix, `\`) {
		prefix += `\`
	}
	return len(pc) > len(prefix) && strings.EqualFold(pc[:len(prefix)], prefix)
}

func (n *notebookFiles) inferWindowsMachine(p string) string {
	if !isWindowsDrivePath(p) {
		return ""
	}
	var (
		bestID  string
		bestLen int
		bestTie bool
		winIDs  []string
	)
	for id, m := range n.machines {
		if id == "" || m.Local || !m.isWindows() {
			continue
		}
		winIDs = append(winIDs, id)
		if winPathHasPrefix(p, m.Home) {
			hlen := len(winClean(m.Home))
			switch {
			case hlen > bestLen:
				bestID, bestLen, bestTie = id, hlen, false
			case hlen == bestLen:
				bestTie = true
			}
		}
	}
	if bestLen > 0 {
		if bestTie {
			return ""
		}
		return bestID
	}
	if len(winIDs) == 1 {
		return winIDs[0]
	}
	return ""
}

func (n *notebookFiles) add(item notebookFile, raw string) {
	item.Machine = notebookMachine(item.Machine)
	m := n.machines[item.Machine]
	trimmedRaw := strings.TrimSpace(raw)
	p := notebookPath(raw, m)
	if p == "" || !notebookDeliverable(p) {
		return
	}
	isRawWinDrive := isWindowsDrivePath(p) && !strings.HasPrefix(trimmedRaw, "~/") && !strings.HasPrefix(trimmedRaw, `~\`)
	if item.Machine == "" {
		localOK := false
		if (!isRawWinDrive || m.isWindows()) && filepath.IsAbs(p) {
			if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
				localOK = true
			}
		}
		if !localOK {
			if isRawWinDrive {
				if winID := n.inferWindowsMachine(p); winID != "" {
					item.Machine = winID
					m = n.machines[winID]
				} else {
					return
				}
			} else {
				return
			}
		}
	}
	key := p
	if isWindowsPath(p) || m.isWindows() {
		key = windowsPathKey(p)
	}

	item.Path, item.Name = p, firstNonEmpty(item.Name, baseOfPath(p))
	id := [2]string{item.Machine, key}
	if prev, ok := n.files[id]; ok {
		// Keep the strongest provenance and the time of the latest mention.
		if (prev.Source == "artifact" && item.Source != "artifact") || (prev.Source == item.Source && prev.UpdatedAt >= item.UpdatedAt) {
			prev, item = item, prev
		}
		item.UpdatedAt = max(item.UpdatedAt, prev.UpdatedAt)
		item.EntryID = firstNonEmpty(item.EntryID, prev.EntryID)
	}
	n.files[id] = item
}

// Entry in older stores has no typed Files field. Read attachments alongside
// the stored entry without dropping its text when an attachment is malformed.
type notebookEntry struct {
	Entry
	Files []json.RawMessage `json:"files"`
}

func (n *notebookFiles) addEntry(e *notebookEntry) { e.paths(n.add) }

func (e *notebookEntry) paths(add func(notebookFile, string)) {
	if e.Role != "collie" || e.Interim {
		return
	}
	item := notebookFile{Source: "chat", EntryID: e.ID, Worker: notebookEntryWorker(&e.Entry), Machine: e.Machine, UpdatedAt: e.At.UnixMilli()}
	for _, raw := range e.Files {
		var file struct {
			Path    string  `json:"path"`
			URI     string  `json:"uri"`
			Name    string  `json:"name"`
			Machine *string `json:"machine"`
		}
		if err := json.Unmarshal(raw, &file); err != nil {
			if err := json.Unmarshal(raw, &file.Path); err != nil {
				continue
			}
		}
		attachment := item
		attachment.Name = file.Name
		if file.Machine != nil {
			attachment.Machine = *file.Machine
		}
		add(attachment, firstNonEmpty(file.Path, file.URI))
	}
	notebookTextPaths(e.Text, func(p string) { add(item, p) })
}

// Cache extracted candidates only. Machine homes, local existence, date
// boundaries and unflushed replacements are evaluated on every read.
type notebookIndex struct {
	reports, workers, entries []notebookFile
	recorded                  map[[2]string]bool
}

type notebookCache struct {
	mu         sync.Mutex
	version    [2]int64
	connection uint64
	index      *notebookIndex
}

func (c *notebookCache) read(ctx context.Context, db *sql.DB) (*notebookIndex, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// SQLite data_version is comparable only on the same physical reader.
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var reader uint64
	var version [2]int64
	err = conn.Raw(func(raw any) error {
		if observed, ok := raw.(*observedConn); ok {
			reader = observed.id
		}
		return nil
	})
	if err == nil {
		err = conn.QueryRowContext(ctx, "SELECT total_changes(), data_version FROM pragma_data_version").Scan(&version[0], &version[1])
	}
	conn.Close()
	if err != nil {
		return nil, err
	}
	if reader != 0 && c.connection == reader && c.index != nil && c.version == version {
		return c.index, nil
	}
	idx := &notebookIndex{recorded: map[[2]string]bool{}}
	if err := idx.collect(ctx, db); err != nil {
		return nil, err
	}
	c.connection, c.version, c.index = reader, version, idx
	return idx, nil
}

func (n *notebookIndex) collect(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT a.attempt_id,a.worker_name,a.machine,e.created_at,
		json_extract(j.value,'$.uri'),coalesce(json_extract(j.value,'$.name'),'')
		FROM task_events e JOIN task_attempts a ON a.attempt_id=e.attempt_id,
		json_each(e.payload_json,'$.artifacts') j
		WHERE e.audit_only=0 AND e.kind IN ('report_progress','report_result') AND json_extract(j.value,'$.uri') IS NOT NULL
		ORDER BY e.created_at DESC,e.scope_key,j.key`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		item := notebookFile{Source: "artifact"}
		var attempt, uri string
		if err := rows.Scan(&attempt, &item.Worker, &item.Machine, &item.UpdatedAt, &uri, &item.Name); err != nil {
			return err
		}
		n.recorded[[2]string{attempt, uri}] = true
		item.Path = uri
		n.reports = append(n.reports, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Older workers may have structured artifacts without a ledger event.
	if err := loadRowsContext(ctx, db, `SELECT data FROM workers WHERE json_array_length(data, '$.artifacts') > 0
		ORDER BY max(created_at,coalesce(unixepoch(json_extract(data,'$.report_at')),0)) DESC,name`, func(w *Worker) {
		n.workers = append(n.workers, n.workerFiles(w)...)
	}); err != nil {
		return err
	}
	return loadRowsContext(ctx, db, `SELECT data FROM entries WHERE thread IN (?, '') AND json_extract(data,'$.role')='collie'
		ORDER BY n DESC`, func(e *notebookEntry) {
		e.paths(func(f notebookFile, raw string) {
			f.Path = strings.Clone(raw)
			n.entries = append(n.entries, f)
		})
	}, mainThread)
}

func (idx *notebookIndex) workerFiles(w *Worker) []notebookFile {
	at := w.ReportAt
	if at.IsZero() {
		at = w.CreatedAt
	}
	var files []notebookFile
	for _, a := range w.Artifacts {
		if !idx.recorded[[2]string{w.AttemptID, a.URI}] {
			files = append(files, notebookFile{Source: "artifact", Machine: w.Machine, Worker: w.Name, UpdatedAt: at.UnixMilli(), Name: a.Name, Path: a.URI})
		}
	}
	return files
}

func (sp *Super) notebookFiles(ctx context.Context, machines map[string]Machine) (*notebookFiles, error) {
	// Copy before reading the DB so a concurrent flush cannot leave a gap.
	// Dirty rows replace their persisted counterpart, including removed paths.
	entries := map[string]notebookEntry{}
	workers := map[string]Worker{}
	sp.mu.Lock()
	pending := sp.flushing
	for _, e := range sp.st.Entries {
		if e == nil || (!sp.dirtyFull && !sp.dirtyEntries[e.ID] && (pending == nil || !pending.full && !pending.entries[e.ID])) {
			continue
		}
		snapshot := *e
		if e.Re != nil {
			re := *e.Re
			snapshot.Re = &re
		}
		entries[e.ID] = notebookEntry{Entry: snapshot}
	}
	for name, w := range sp.st.Workers {
		if w == nil || (!sp.dirtyFull && !sp.dirtyWorkers[name] && (pending == nil || !pending.full && !pending.workers[name])) {
			continue
		}
		workers[name] = Worker{Name: w.Name, Machine: w.Machine, AttemptID: w.AttemptID, CreatedAt: w.CreatedAt, ReportAt: w.ReportAt, Artifacts: append([]ReportArtifact(nil), w.Artifacts...)}
	}
	sp.mu.Unlock()
	idx, err := sp.notebookCache.read(ctx, sp.readDB())
	if err != nil {
		return nil, err
	}
	n := &notebookFiles{machines, map[[2]string]notebookFile{}}
	for _, f := range idx.reports {
		n.add(f, f.Path)
	}
	for _, f := range idx.workers {
		if _, dirty := workers[f.Worker]; !dirty {
			n.add(f, f.Path)
		}
	}
	for _, w := range workers {
		for _, f := range idx.workerFiles(&w) {
			n.add(f, f.Path)
		}
	}
	for _, f := range idx.entries {
		if _, dirty := entries[f.EntryID]; !dirty {
			n.add(f, f.Path)
		}
	}
	for _, e := range entries {
		if normalizeThreadID(e.Thread) == mainThread {
			n.addEntry(&e)
		}
	}
	return n, nil
}

var notebookCheckbox = regexp.MustCompile(`^(?:(?:[-+*]|[0-9]+[.)])\s+)?\[([xX~ ])\]\s+(.+)$`)

func parseNotebookTask(name string, body string, modified time.Time) notebookTask {
	task := notebookTask{Path: path.Join("memory/tasks", name), Steps: []notebookStep{}, UpdatedAt: modified.UnixMilli()}
	var fence string
	var stepsFence bool
	for line := range strings.SplitSeq(strings.TrimPrefix(body, "\uFEFF"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
				continue
			}
			if !stepsFence {
				continue
			}
		} else if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			info := strings.TrimLeft(line, line[:1])
			fence = line[:len(line)-len(info)]
			stepsFence = strings.TrimSpace(info) == "steps"
			continue
		}
		if step := notebookCheckbox.FindStringSubmatch(line); step != nil {
			task.Total++
			status := "todo"
			switch step[1] {
			case "x", "X":
				task.Done++
				status = "done"
			case "~":
				status = "active"
			}
			if len(task.Steps) < 4 {
				task.Steps = append(task.Steps, notebookStep{Status: status, Text: step[2]})
			}
			continue
		}
		if fence == "" {
			if task.Title == "" {
				task.Title = strings.TrimSpace(strings.TrimLeft(line, "#"))
			} else if task.Summary == "" && !strings.HasPrefix(line, "#") {
				task.Summary = pendingSummary(line, nil)
			}
		}
	}
	task.Title = firstNonEmpty(task.Title, strings.TrimSuffix(name, ".md"))
	return task
}

func (sp *Super) notebookTasks() ([]notebookTask, error) {
	tasks := []notebookTask{}
	dir := filepath.Join(sp.memDir(), "tasks")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return tasks, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".md" {
			continue
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			continue // archived since ReadDir
		}
		if err != nil {
			return nil, err
		}
		if secretFile("", info) || secretPath("", filepath.Join(dir, entry.Name())) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, parseNotebookTask(entry.Name(), string(data), info.ModTime()))
	}
	// ReadDir supplies filename order for timestamps that tie.
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].UpdatedAt > tasks[j].UpdatedAt })
	return tasks, nil
}

func (sp *Super) notebookLive(now time.Time) notebookActive {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	active := notebookActive{Workers: []notebookWorker{}, Pending: []notebookPending{}}
	for _, w := range sp.st.Workers {
		if w.Ended || w.Stopped {
			continue
		}
		switch w.Status {
		case "working", "starting", "waiting", "blocked", "retrying", "error", "failed", "unknown", "unconfirmed":
			active.Workers = append(active.Workers, notebookWorker{
				Name: w.Name, Kind: w.Kind, Machine: notebookMachine(w.Machine), Status: w.Status,
				Task: w.Task, LastError: w.LastError, UpdatedAt: max(w.CreatedAt.UnixMilli(), w.ReportAt.UnixMilli()),
			})
		}
	}
	sort.Slice(active.Workers, func(i, j int) bool {
		a, b := active.Workers[i], active.Workers[j]
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		return a.Name < b.Name
	})
	threads := map[string]bool{}
	for _, e := range sp.st.Entries {
		if e != nil && e.Role == "collie" && (len(e.Options) > 0 || e.Check) {
			threads[normalizeThreadID(e.Thread)] = true
		}
	}
	for thread := range threads {
		for _, p := range sp.pendingForThreadLocked(thread, now) {
			kind := "opt"
			if p.Check {
				kind = "check"
			}
			active.Pending = append(active.Pending, notebookPending{EntryID: p.ID, Kind: kind, Title: p.Summary, UpdatedAt: p.At.UnixMilli()})
		}
	}
	return active
}

func (a *notebookActive) addApprovals(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT r.request_id,r.prompt,r.created_at
		FROM task_requests r JOIN tasks t ON t.task_id=r.task_id AND t.latest_attempt_id=r.attempt_id
		WHERE r.kind='approval' AND r.status='open' AND t.schedule_state!='terminal'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		card := notebookPending{Kind: "approval"}
		if err := rows.Scan(&card.EntryID, &card.Title, &card.UpdatedAt); err != nil {
			return err
		}
		card.Title = clip(oneLine(card.Title), 120)
		a.Pending = append(a.Pending, card)
	}
	sort.Slice(a.Pending, func(i, j int) bool {
		x, y := a.Pending[i], a.Pending[j]
		if x.UpdatedAt != y.UpdatedAt {
			return x.UpdatedAt > y.UpdatedAt
		}
		return x.EntryID < y.EntryID
	})
	return rows.Err()
}

func (n *notebookFiles) dayView(now time.Time, params url.Values) notebookView {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	first, next := start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli()
	view := notebookView{Date: now.Format(time.DateOnly), Today: []notebookFile{}, Older: []notebookFile{}}
	query := strings.ToLower(strings.TrimSpace(params.Get("q")))
	machine := notebookMachine(params.Get("machine"))
	for _, f := range n.files {
		switch {
		case f.UpdatedAt >= next:
			continue
		case f.UpdatedAt >= first:
			view.Today = append(view.Today, f)
		case !params.Has("machine") || machine == f.Machine:
			view.OlderTotal++
			if query == "" || strings.Contains(strings.ToLower(strings.Join([]string{f.Path, f.Name, f.Machine, f.Worker, f.EntryID, f.Source}, "\n")), query) {
				view.Older = append(view.Older, f)
			}
		}
	}
	for _, files := range [][]notebookFile{view.Today, view.Older} {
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
	}
	view.TodayTotal = len(view.Today)
	view.OlderMatches = len(view.Older)
	page := func(files []notebookFile, key string) []notebookFile {
		offset, err := strconv.Atoi(params.Get(key))
		if err != nil || offset < 0 {
			offset = 0
		}
		offset = min(offset, len(files))
		return files[offset:min(len(files), offset+20)]
	}
	view.Today = page(view.Today, "today_offset")
	view.Older = page(view.Older, "offset")
	return view
}

func (s *Server) notebook(w http.ResponseWriter, r *http.Request) {
	n, err := s.sup.notebookFiles(r.Context(), s.notebookMachines())
	if err != nil {
		fail(w, err)
		return
	}
	now := time.Now()
	view := n.dayView(now, r.URL.Query())
	view.Active = s.sup.notebookLive(now)
	tasks, err := s.sup.notebookTasks()
	if err != nil {
		view.Partial = append(view.Partial, "tasks")
	} else {
		view.Active.Tasks = tasks
	}
	if err := view.Active.addApprovals(r.Context(), s.sup.readDB()); err != nil {
		view.Partial = append(view.Partial, "approvals")
	}
	writeJSON(w, http.StatusOK, view)
}

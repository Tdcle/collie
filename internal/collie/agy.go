package collie

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Antigravity does not tell herdr which conversation a pane is running, so we
// pair them ourselves. Showing the wrong conversation would leak an unrelated
// session into this pane, so a candidate must be provably this pane's:
//
//   - agy's own index (conversation_summaries.db) lists the pane's cwd as the
//     conversation's workspace, exactly; and
//   - the conversation was born after the agent started (when Collie knows the
//     start time), or within the last few hours otherwise.
//
// Each transcript is claimed by at most one pane.

var agyIndex struct {
	sync.Mutex
	at   time.Time
	root string
	ws   map[string][]string // conversation id → workspace paths
}

func agyWorkspaces(root string) map[string][]string {
	agyIndex.Lock()
	defer agyIndex.Unlock()
	if agyIndex.root == root && time.Since(agyIndex.at) < 3*time.Second && agyIndex.ws != nil {
		return agyIndex.ws
	}
	agyIndex.root, agyIndex.at = root, time.Now()
	m := map[string][]string{}
	path := filepath.Join(root, "conversation_summaries.db")
	if !isFile(path) {
		agyIndex.ws = m
		return m
	}
	db, err := sql.Open("sqlite", sqliteURI(path, "mode=ro&_pragma=busy_timeout(2000)"))
	if err != nil {
		agyIndex.ws = m
		return m
	}
	defer db.Close()
	rows, err := db.Query(`SELECT conversation_id, workspace_uris FROM conversation_summaries
		WHERE last_modified_time > ? OR COALESCE(last_modified_time, '') < '0002-01-01'`,
		time.Now().Add(-48*time.Hour).UTC().Format("2006-01-02 15:04:05"))
	if err != nil {
		agyIndex.ws = m
		return m
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		var uris []string
		json.Unmarshal([]byte(raw), &uris)
		for _, u := range uris {
			if p := agyCLIWorkspace(u); p != "" {
				m[id] = append(m[id], p)
			}
		}
	}
	agyIndex.ws = m
	return m
}

func (s *Server) agyTranscriptByID(brain, id string) string {
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return ""
	}
	roots := []string{brain}
	if s != nil {
		if alt := filepath.Join(s.home, ".gemini", "antigravity", "brain"); !samePath(alt, brain) {
			roots = append(roots, alt)
		}
	}
	for _, b := range roots {
		logsDir := filepath.Join(b, id, ".system_generated", "logs")
		if p := filepath.Join(logsDir, "transcript_full.jsonl"); isFile(p) {
			return p
		}
		if p := filepath.Join(logsDir, "transcript.jsonl"); isFile(p) {
			return p
		}
	}
	return ""
}

func agySessionIDFromPath(path string) string {
	base := filepath.Base(path)
	if base != "transcript.jsonl" && base != "transcript_full.jsonl" {
		return ""
	}
	dir := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
	if conversationRe.MatchString(dir) {
		return dir
	}
	return ""
}

// Agy writes the same JSONL records to both logs, clipping fields in the
// compact copy. Byte sizes and rendered message counts cannot measure lag:
// one full reply can dwarf the compact log, and some records render nothing.
type agyLogProgress struct {
	size, lines int64
	mtime       time.Time
}

func (p *agyLogProgress) count(path string, fi os.FileInfo) (int64, bool) {
	if fi.Size() == p.size && fi.ModTime().Equal(p.mtime) {
		return p.lines, true
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	start, lines := p.size, p.lines
	if fi.Size() <= start {
		start, lines = 0, 0 // truncated or rewritten in place
	}
	buf := make([]byte, 64<<10)
	r := io.NewSectionReader(f, start, fi.Size()-start)
	for remaining := r.Size(); remaining > 0; {
		n, err := io.ReadFull(r, buf[:min(int64(len(buf)), remaining)])
		if err != nil {
			return 0, false
		}
		lines += int64(bytes.Count(buf[:n], []byte{'\n'}))
		remaining -= int64(n)
	}
	p.size, p.lines, p.mtime = fi.Size(), lines, fi.ModTime()
	return lines, true
}

// Called only for compact paths. Once promoted, a live reader stays on full.
func (t *transcript) agyReadPath() string {
	full := filepath.Join(filepath.Dir(t.path), "transcript_full.jsonl")
	fi, err := os.Stat(full)
	if err != nil || !fi.Mode().IsRegular() {
		return t.path
	}
	ci, err := os.Stat(t.path)
	if os.IsNotExist(err) {
		return full
	}
	if err != nil || !ci.Mode().IsRegular() {
		return t.path
	}
	compactLines, ok := t.compactProgress.count(t.path, ci)
	fullLines, fullOK := t.fullProgress.count(full, fi)
	if ok && fullOK && fullLines >= compactLines && (fullLines > 0 || ci.Size() == 0 && fi.Size() == 0) {
		return full
	}
	return t.path
}

func isAgyTranscriptPath(p string) bool {
	base := filepath.Base(p)
	return base == "transcript.jsonl" || base == "transcript_full.jsonl"
}

func (s *Server) guessAgy(brain, pane, cwd string) string {
	if sess := s.boundSessionFor("agy", pane); sess != "" {
		if p := s.agyTranscriptByID(brain, sess); p != "" {
			claimTranscript(p, pane)
			return p
		}
	}
	excluded := s.collectExcludedSessions("agy", pane)

	snap := takeClaimedSnapshot(pane, isAgyTranscriptPath)
	if existing := snap.existingOwnedFile(); existing != "" {
		return existing
	}
	if cwd == "" || brain == "" {
		return ""
	}
	since, known := s.startedAt(pane)
	if !known {
		since = time.Now().Add(-6 * time.Hour)
	}
	index := agyWorkspaces(filepath.Dir(brain))

	type cand struct {
		path string
		born time.Time
	}
	var cs []cand
	for convID, wss := range index {
		if excluded[convID] {
			continue
		}
		match := false
		for _, w := range wss {
			if samePath(w, cwd) {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		dir := filepath.Join(brain, convID)
		f := filepath.Join(dir, ".system_generated", "logs", "transcript.jsonl")
		if snap.isClaimedByOther(f) {
			continue
		}
		fi, err := os.Stat(f)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		di, err := os.Stat(dir)
		if err != nil {
			continue
		}
		born := di.ModTime()
		if bt := birthTime(di); !bt.IsZero() {
			born = bt
		}
		if born.Before(since.Add(-10 * time.Second)) {
			continue
		}
		cs = append(cs, cand{f, born})
	}
	if len(cs) == 0 {
		return ""
	}
	// The earliest conversation after the start is the one the agent opened.
	sort.Slice(cs, func(i, j int) bool {
		if !cs[i].born.Equal(cs[j].born) {
			return cs[i].born.Before(cs[j].born)
		}
		return cs[i].path < cs[j].path
	})
	paths := make([]string, len(cs))
	for i, c := range cs {
		paths[i] = c.path
	}
	return claimBestCandidate(pane, isAgyTranscriptPath, paths, snap)
}

// agyCLIHome is where the agy CLI keeps its conversations. The desktop app
// keeps its own in ~/.gemini/antigravity (desktop.go); the CLI, in a
// terminal or a herdr pane, uses antigravity-cli (older ones used the app's).
func (s *Server) agyCLIHome() string {
	if d := filepath.Join(s.home, ".gemini", "antigravity-cli"); isDir(d) {
		return d
	}
	return filepath.Join(s.home, ".gemini", "antigravity")
}

// A pane may own an agy conversation even when its process command line
// doesn't expose the ID. Only ask this node; pane IDs repeat across nodes.
func (s *Server) listActiveAgyPanes(listed map[string]bool) {
	if s.herdr == nil || s.herdr.local == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	raw, err := s.herdr.local.conn.call(ctx, "agent.list", nil)
	var list struct{ Agents []Agent }
	if err != nil || json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, a := range list.Agents {
		if canonicalSessionKind(deref(a.Agent)) != "agy" {
			continue
		}
		id := s.herdr.SessionOf(a.PaneID)
		if a.Session != nil && a.Session.Value != "" {
			if a.Session.Kind == "path" {
				if sid := agySessionIDFromPath(a.Session.Value); sid != "" {
					id = sid
				}
			} else {
				id = a.Session.Value
			}
		}
		if id != "" {
			listed[sessionExcludeKey("agy", id)] = true
		}
	}
}

// recentAgyCLI uses transcript mtimes because the summary may have a zero
// timestamp even after the first message. Only the standalone CLI store counts.
func (s *Server) recentAgyCLI(listed map[string]bool, now time.Time) []desktopRow {
	root := filepath.Join(s.home, ".gemini", "antigravity-cli")
	brain := filepath.Join(root, "brain")
	entries, _ := os.ReadDir(brain)
	cutoff := now.Add(-desktopWindow)
	var candidates []desktopRow
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !conversationRe.MatchString(id) || listed[sessionExcludeKey("agy", id)] {
			continue
		}
		d := desktopRow{id: "ag-cli-" + id, kind: "agy", app: appAgyCLI, session: id, format: "agy"}
		for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
			path := filepath.Join(brain, id, ".system_generated", "logs", name)
			if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.ModTime().After(d.updated) {
				d.path, d.updated = path, fi.ModTime()
			}
		}
		if d.path != "" && !d.updated.Before(cutoff) {
			candidates = append(candidates, d)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].updated.After(candidates[j].updated) })
	var meta *sql.Stmt
	if index := filepath.Join(root, "conversation_summaries.db"); isFile(index) {
		db, err := sql.Open("sqlite", sqliteURI(index, "mode=ro&_pragma=busy_timeout(2000)"))
		if err != nil {
			return nil
		}
		defer db.Close()
		meta, err = db.Prepare(`SELECT title, preview, workspace_uris, nesting_depth, killed
			FROM conversation_summaries WHERE conversation_id = ?`)
		if err != nil {
			return nil
		}
		defer meta.Close()
	}
	var rows []desktopRow
	for _, d := range candidates {
		if meta != nil {
			var title, preview, raw sql.NullString
			var depth, killed int
			err := meta.QueryRow(d.session).Scan(&title, &preview, &raw, &depth, &killed)
			if (err != nil && err != sql.ErrNoRows) || depth != 0 || killed != 0 {
				continue
			}
			d.title = messageTitle(title.String)
			if d.title == "" {
				d.title = messageTitle(preview.String)
			}
			var uris []string
			if json.Unmarshal([]byte(raw.String), &uris) == nil && len(uris) > 0 {
				d.cwd = agyCLIWorkspace(uris[0])
			}
		}
		if d.title == "" {
			d.title = firstUserLine(d.path, d.format)
		}
		rows = append(rows, d)
		if len(rows) == desktopMax {
			break
		}
	}
	return rows
}

func (s *Server) agyCLIResumeIssue(id, cwd string) string {
	if !filepath.IsAbs(cwd) || !isDir(cwd) {
		return "原工作目录不可用，可以在这里查看历史记录"
	}
	base := filepath.Join(s.home, ".gemini", "antigravity-cli", "conversations", id)
	for _, ext := range []string{".db", ".pb"} {
		if fi, err := os.Stat(base + ext); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			return ""
		}
	}
	return "只找到了聊天记录，缺少恢复会话所需的数据"
}

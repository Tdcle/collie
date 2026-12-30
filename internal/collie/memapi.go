package collie

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// The protected namespace is the first component under memory/. Compare
// case-insensitively on the wire too: peers may run on a different OS.
func projectMemoryRel(rel string) bool {
	first, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(rel)), "/")
	return strings.EqualFold(strings.TrimRight(first, " ."), "projects")
}

// Inspect existing components, including the final file. An ordinary note
// or a directory junction must not alias a protected projection.
func checkMemoryPath(root, rel string) error {
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("invalid relative path %q", rel)
	}
	p := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if runtime.GOOS == "windows" && (strings.TrimRight(part, " .") != part || strings.Contains(part, ":")) {
			return fmt.Errorf("invalid path component %q", part)
		}
		p = filepath.Join(p, part)
		st, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if st.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("linked memory path is read-only: %s", p)
		}
	}
	return nil
}

func (s *Server) writableMemoryRel(w http.ResponseWriter, rel string) bool {
	if projectMemoryRel(rel) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "legacy project memory directory is read-only"})
		return false
	}
	if !filepath.IsLocal(rel) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid memory path"})
		return false
	}
	if err := checkMemoryPath(s.sup.routerDir(), filepath.Join("memory", rel)); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return false
	}
	return true
}

// Collie's memory files, readable and editable from the web UI.

type memFile struct {
	Path string    `json:"path,omitempty"`
	Name string    `json:"name"`
	Text string    `json:"text"`
	Size int64     `json:"size"`
	Mod  time.Time `json:"mod"`
	// The old single-file memory, waiting to be moved into memory/.
	Legacy  bool `json:"legacy,omitempty"`
	Inlined bool `json:"inlined,omitempty"`
}

func readMemFile(path string, meta bool) *memFile {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || secretFile("",fi) || secretPath("",path) {
		return nil
	}
	if meta {
		return &memFile{Name: filepath.Base(path), Size: fi.Size(), Mod: fi.ModTime()}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return &memFile{Name: filepath.Base(path), Text: string(b), Size: fi.Size(), Mod: fi.ModTime()}
}

func (s *Server) superMemory(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("file") {
		s.serveMemoryDetail(w, r)
		return
	}
	meta := r.URL.Query().Get("meta") == "1"
	inlineActive := meta && strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("inline")), "active")
	sp := s.sup
	dir := sp.routerDir()
	m := sp.publicMemory()
	msgBytes := sp.messagesSize()

	dreamAt := sp.settings().DreamAt
	if dreamAt == "" {
		dreamAt = "04:00"
	}
	out := map[string]any{
		"dir":           s.tilde(dir),
		"files":         sp.memFilesWithInline(meta, inlineActive),
		"skills":        sp.panelSkills(meta),
		"loaded":        m.size() + msgBytes,
		"up_front":      m.size(),
		"messages_size": msgBytes,
		"breakdown": map[string]int64{
			"instructions": m.instructions,
			"index":        m.index,
			"tasks":        int64(len(m.tasks)),
			"messages":     msgBytes,
			"legacy":       m.legacy,
		},
		"budget":     upFrontBudget,
		"dreaming":   sp.dreaming(),
		"dream_at":   dreamAt,
		"next_dream": nil,
		"last_dream": nil,
	}
	if t := sp.lastDream(); !t.IsZero() {
		out["last_dream"] = t
	}
	if t := sp.nextDream(time.Now()); !t.IsZero() {
		out["next_dream"] = t
	}
	dreams := []*memFile{}
	if m, _ := filepath.Glob(filepath.Join(dir, "dreams", "*.md")); len(m) > 0 {
		// Newest first: "2026-11-21-1840" after "2026-11-21", so compare without ".md".
		sort.Slice(m, func(i, j int) bool { return strings.TrimSuffix(m[i], ".md") > strings.TrimSuffix(m[j], ".md") })
		if len(m) > 30 {
			m = m[:30]
		}
		for _, p := range m {
			if f := readMemFile(p, meta); f != nil {
				if meta {
					f.Path = "dreams/" + f.Name
				}
				dreams = append(dreams, f)
			}
		}
	}
	if meta {
		out["meta_mode"] = true
	}
	if inlineActive {
		out["inline"] = "active"
	}
	out["dreams"] = dreams
	writeJSON(w, 200, out)
}

func isInstructionsFile(rel string) bool {
	return rel == "instructions.md" || runtime.GOOS == "windows" && strings.EqualFold(rel, "instructions.md")
}

func (s *Server) superSaveMemory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
		Text string `json:"text"`
	}
	if !decode(w, r, &body) {
		return
	}
	rel := filepath.Clean(filepath.FromSlash(body.Path))
	if !s.writableMemoryRel(w, rel) {
		return
	}
	if !strings.HasSuffix(rel, ".md") || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") || rel == "messages.md" {
		writeJSON(w, 400, map[string]any{"error": "只能改 memory/ 里的 .md 文件"})
		return
	}
	if len(body.Text) > 256<<10 {
		writeJSON(w, 400, map[string]any{"error": "太长了"})
		return
	}
	p := filepath.Join(s.sup.memDir(), rel)
	os.MkdirAll(filepath.Dir(p), 0o700)
	text := strings.TrimRight(body.Text, "\n") + "\n"
	var err error
	if isInstructionsFile(rel) {
		err = s.sup.saveInstructions(p, []byte(text))
	} else {
		err = os.WriteFile(p, []byte(text), 0o600)
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.sup.syncActiveRouterNodeAsync()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) superDeleteMemory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &body) {
		return
	}
	rel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(body.Path)))
	if !s.writableMemoryRel(w, rel) {
		return
	}
	if !strings.HasSuffix(rel, ".md") || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "..") ||
		isInstructionsFile(rel) || rel == "notes/index.md" || rel == "messages.md" {
		writeJSON(w, 400, map[string]any{"error": "核心预载文件不可删除，仅支持删除普通笔记或任务记录"})
		return
	}
	p := filepath.Join(s.sup.memDir(), filepath.FromSlash(rel))
	if b, e := os.ReadFile(p); e == nil {
		if e = s.sup.recordDeletes([]routerSyncItem{{"memory/" + rel, string(b)}}); e != nil {
			fail(w, e)
			return
		}
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		fail(w, err)
		return
	}
	s.sup.syncActiveRouterNodeAsync()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) superDream(w http.ResponseWriter, r *http.Request) {
	if err := s.sup.StartDream(r.Context(), "manual"); err != nil {
		writeJSON(w, 409, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

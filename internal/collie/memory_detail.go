package collie

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Only accept paths represented by panel metadata. Never follow a symlink
// outside the router directory or expose adjacent router configuration.
func panelReadPath(path string) bool {
	if !fs.ValidPath(path) || strings.ContainsAny(path, "\\:") || !strings.HasSuffix(path, ".md") {
		return false
	}
	parts := strings.Split(path, "/")
	switch parts[0] {
	case "memory.md", "memory-archive.md":
		return len(parts) == 1
	case "memory":
		return len(parts) > 1 && !projectMemoryRel(strings.Join(parts[1:], "/"))
	case "dreams":
		return len(parts) == 2
	case ".agents":
		parts = parts[1:]
	}
	return len(parts) == 3 && parts[0] == "skills" && validSkillSlug(parts[1]) && parts[2] == "SKILL.md"
}

func (s *Server) serveMemoryDetail(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("file")
	if !panelReadPath(path) {
		writeJSON(w, 400, map[string]string{"error": "invalid panel file"})
		return
	}
	dir := s.sup.routerDir()
	local := filepath.FromSlash(path)
	if err := checkMemoryPath(dir, local); err != nil {
		writeJSON(w, 403, map[string]string{"error": "unavailable panel path"})
		return
	}
	f, err := os.OpenInRoot(dir, local)
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		fail(w, err)
		return
	}
	if !fi.Mode().IsRegular() || secretFile(s.home,fi) {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(f)
	if err != nil {
		fail(w, err)
		return
	}
	file := memFile{Name: strings.TrimPrefix(path, "memory/"), Path: path, Text: string(body), Size: int64(len(body)), Mod: fi.ModTime(), Legacy: path == "memory.md" || path == "memory-archive.md"}
	data, err := json.Marshal(map[string]any{"file": file})
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", fmt.Sprintf("\"%x\"", sha256.Sum256(data)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

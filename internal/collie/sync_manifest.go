package collie

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	treeCap       = "tree:v2"
	syncFileLimit = 512 << 10
	syncBodyLimit = 16 << 20
)

var treeMu sync.Mutex

type hashes map[string]string
type treeManifest struct {
	Version int              `json:"version"`
	Source  string           `json:"source"`
	Files   []routerSyncItem `json:"files"`
	Deleted hashes           `json:"deleted"` // only explicit user deletes, with prior SHA-256
	Hash    string           `json:"hash"`
}

func scanTree(root string, allow, skip func(string) bool) ([]routerSyncItem, error) {
	items := []routerSyncItem{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			if !d.IsDir() {
				return fmt.Errorf("not a directory: %s", root)
			}
			return nil
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(rel, ".git") || skip != nil && skip(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if allow != nil && !allow(rel) {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() || secretFile("",info) {
			return fmt.Errorf("unsupported sync file %s", rel)
		}
		if info.Size() > syncFileLimit {
			return fmt.Errorf("%s exceeds 512 KiB", rel)
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		if len(b) > syncFileLimit || int64(len(b)) != info.Size() || !utf8.Valid(b) {
			return fmt.Errorf("invalid or changing sync file %s", rel)
		}
		items = append(items, routerSyncItem{rel, string(b)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

func (m treeManifest) digest() string {
	m.Hash = ""
	b, _ := json.Marshal(m)
	return hashToken(string(b))
}
func manifest(source string, files []routerSyncItem, deleted hashes) treeManifest {
	m := treeManifest{2, source, files, deleted, ""}
	m.Hash = m.digest()
	return m
}
func (m treeManifest) validate(source string, allow func(string) bool) error {
	if m.Version != 2 || m.Source != source || m.Files == nil || m.Hash != m.digest() {
		return errors.New("incomplete sync manifest or source/hash mismatch")
	}
	seen := map[string]bool{}
	check := func(p string) bool {
		k := strings.ToLower(p)
		if seen[k] || !isSafeRouterRel(p) || strings.ContainsAny(p, ":\x00") || allow != nil && !allow(p) {
			return false
		}
		seen[k] = true
		return true
	}
	for _, f := range m.Files {
		if !check(f.Path) || len(f.Text) > syncFileLimit {
			return fmt.Errorf("invalid sync item %q", f.Path)
		}
	}
	for p, h := range m.Deleted {
		if !check(p) || len(h) != 64 {
			return fmt.Errorf("invalid sync delete %q", p)
		}
	}
	for p := range seen {
		for dir := filepath.Dir(p); dir != "."; dir = filepath.Dir(dir) {
			if seen[filepath.ToSlash(dir)] {
				return errors.New("sync path collision")
			}
		}
	}
	return nil
}
func decodeSync(r io.Reader, v any) error {
	b, e := io.ReadAll(io.LimitReader(r, syncBodyLimit+1))
	if e != nil {
		return e
	}
	if len(b) > syncBodyLimit || !utf8.Valid(b) {
		return errors.New("invalid sync encoding or size")
	}
	return json.Unmarshal(b, v)
}
func syncReply(resp *http.Response, v any) error {
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("sync HTTP %d: %s", resp.StatusCode, b)
	}
	return decodeSync(resp.Body, v)
}
func replaceSyncFile(dst string, b []byte) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".sync-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), dst); err != nil {
		return err
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		return err
	}
	if string(got) != string(b) {
		return fmt.Errorf("sync verification failed: %s", dst)
	}
	return nil
}
func loadHashes(path string) (hashes, error) {
	v := hashes{}
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return v, nil
	}
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(b, &v); e != nil || v == nil {
		return nil, errors.New("invalid sync state")
	}
	return v, nil
}
func saveHashes(path string, v hashes) error {
	b, _ := json.Marshal(v)
	return replaceSyncFile(path, b)
}
func (sp *Super) syncState(key string) string {
	return filepath.Join(sp.dir, "sync", hashToken(key)+".json")
}

// The common base advances only after readback. Lost ACKs are idempotent.
// No enumeration difference can authorize deletion.
func applyManifest(root, state string, m treeManifest, allow func(string) bool, legacy bool) error {
	treeMu.Lock()
	defer treeMu.Unlock()
	if err := m.validate(m.Source, allow); err != nil {
		return err
	}
	base, err := loadHashes(state)
	if err != nil {
		return err
	}
	if st, e := os.Lstat(root); e == nil && !st.IsDir() {
		return errors.New("invalid sync root")
	} else if e != nil && !os.IsNotExist(e) {
		return e
	}
	type change struct {
		path, prev, text string
		remove           bool
	}
	var changes []change
	plan := func(p, text, prior string) error {
		if e := checkMemoryPath(root, filepath.FromSlash(p)); e != nil {
			return e
		}
		dst := filepath.Join(root, filepath.FromSlash(p))
		b, e := os.ReadFile(dst)
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		old := ""
		if e == nil {
			old = hashToken(string(b))
		}
		next := hashToken(text)
		if prior != "" {
			next = ""
		}
		if old == next {
			base[p] = next
			return nil
		}
		if legacy && old != "" {
			return nil
		}
		// Only the Hub generates entry points and grants. They must refresh
		// on first upgrade too, even without a previous checksum.
		generated := m.Source == "hub" && filepath.Base(state) == "router.json" && hubGenerated(p)
		if prior != "" && old != prior || !generated && old != base[p] && old != next {
			// Preserve both edits without putting conflict copies back on the wire.
			if prior == "" && next == base[p] {
				return nil
			}
			if prior != "" {
				text = string(b)
			}
			conflict := filepath.Join(filepath.Dir(state), "conflicts", hashToken(p+text)+"-"+filepath.Base(p))
			if err := replaceSyncFile(conflict, []byte(text)); err != nil {
				return err
			}
			return fmt.Errorf("sync conflict %s, copy at %s", p, conflict)
		}
		changes = append(changes, change{p, old, text, prior != ""})
		base[p] = next
		return nil
	}
	for _, f := range m.Files {
		if e := plan(f.Path, f.Text, ""); e != nil {
			return e
		}
	}
	for p, h := range m.Deleted {
		if !legacy {
			if e := plan(p, "", h); e != nil {
				return e
			}
		}
	}
	for _, c := range changes {
		dst := filepath.Join(root, filepath.FromSlash(c.path))
		b, e := os.ReadFile(dst)
		if c.prev == "" && !os.IsNotExist(e) || c.prev != "" && (e != nil || hashToken(string(b)) != c.prev) {
			return fmt.Errorf("sync target changed: %s", c.path)
		}
		if c.remove {
			if err = os.Remove(dst); err != nil {
				return err
			}
			if _, e = os.Lstat(dst); !os.IsNotExist(e) {
				return fmt.Errorf("delete verification failed: %s", c.path)
			}
		} else if err = replaceSyncFile(dst, []byte(c.text)); err != nil {
			return err
		}
	}
	return saveHashes(state, base)
}

func (sp *Super) recordDeletes(files []routerSyncItem) error {
	treeMu.Lock()
	defer treeMu.Unlock()
	state := sp.syncState("deleted")
	deleted, e := loadHashes(state)
	if e != nil {
		return e
	}
	for _, f := range files {
		deleted[f.Path] = hashToken(f.Text)
	}
	return saveHashes(state, deleted)
}
func (sp *Super) outbound(files []routerSyncItem, skills bool) (treeManifest, error) {
	treeMu.Lock()
	defer treeMu.Unlock()
	dead, e := loadHashes(sp.syncState("deleted"))
	if e != nil {
		return treeManifest{}, e
	}
	deletes := hashes{}
	for p, h := range dead {
		if skills {
			if !strings.HasPrefix(p, "skills/") {
				continue
			}
			p = strings.TrimPrefix(p, "skills/")
		}
		deletes[p] = h
	}
	for _, f := range files {
		delete(deletes, f.Path)
		key := f.Path
		if skills {
			key = "skills/" + key
		}
		delete(dead, key)
	}
	if e = saveHashes(sp.syncState("deleted"), dead); e != nil {
		return treeManifest{}, e
	}
	return manifest("hub", files, deletes), nil
}

func hubGenerated(p string) bool {
	switch p {
	case "ROUTER.md", "CLAUDE.md", "AGENTS.md", ".claude/settings.json", "memory/messages.md", ".collie-memory-review", routerCLIGrantFile:
		return true
	}
	return false
}

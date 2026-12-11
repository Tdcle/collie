package collie

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// RouterSync lets Collie's Router run on any connected computer (node), not
// only on the Hub itself. The Hub stays the canonical store for router/
// (ROUTER.md, memory/, dreams/, .claude/settings.json); before launching or
// prompting on a remote machine it pushes router/ there, and after a Router or
// Dream turn settles it pulls back memory/ and dreams/ so Web UI edits,
// handovers, and machine failovers stay seamlessly in sync.

type routerSyncItem struct {
	Path string `json:"path"` // slash-separated path relative to routerDir()
	Text string `json:"text"`
}

const routerCLIGrantFile = ".collie-router-cli"

// Separate purposes keep a memory-review grant from authorizing dispatch.
func (s *Server) machineGrant(purpose, machine string) string {
	mac := hmac.New(sha256.New, []byte(s.token))
	mac.Write([]byte(purpose + machine))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) activeRouterGrant(machine, purpose, grant string) bool {
	if machine == "" || grant == "" || s.sup == nil || s.token == "" || !hmac.Equal([]byte(s.machineGrant(purpose, machine)), []byte(grant)) {
		return false
	}
	s.sup.mu.Lock()
	defer s.sup.mu.Unlock()
	return s.sup.routerActiveMachine == machine
}

func isSafeRouterRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean != rel || clean == "." || !filepath.IsLocal(filepath.FromSlash(clean)) {
		return false
	}
	return true
}

func collectRouterTree(root string, allow func(rel string) bool) []routerSyncItem {
	return collectFileTree(root, routerSyncFilter(allow), routerProjectRel)
}

func routerProjectRel(rel string) bool {
	first, rest, _ := strings.Cut(rel, "/")
	return strings.EqualFold(strings.TrimRight(first, " ."), "memory") && projectMemoryRel(rest)
}

func routerSyncFilter(allow func(string) bool) func(string) bool {
	return func(rel string) bool {
		return !routerProjectRel(rel) && (allow == nil || allow(rel))
	}
}

func collectFileTree(root string, allow, skipDir func(rel string) bool) []routerSyncItem {
	var out []routerSyncItem
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(rel, ".git") || (skipDir != nil && skipDir(rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		if allow != nil && !allow(rel) {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 512<<10 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		out = append(out, routerSyncItem{Path: rel, Text: string(b)})
		return nil
	})
	return out
}

func applyRouterTree(root string, files []routerSyncItem, cleanSubdirs []string, allow func(rel string) bool) error {
	return applyFileTree(root, files, cleanSubdirs, routerSyncFilter(allow), routerProjectRel)
}

func applyFileTree(root string, files []routerSyncItem, cleanSubdirs []string, allow, skipDir func(rel string) bool) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, it := range files {
		if !isSafeRouterRel(it.Path) || (allow != nil && !allow(it.Path)) {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(it.Path)))
		if err := checkMemoryPath(root, filepath.FromSlash(clean)); err != nil {
			continue
		}
		keep[clean] = true
		dst := filepath.Join(root, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if prev, err := os.ReadFile(dst); err == nil && string(prev) == it.Text {
			continue
		}
		if err := os.WriteFile(dst, []byte(it.Text), 0o600); err != nil {
			return err
		}
	}
	for _, sub := range cleanSubdirs {
		if sub != "." {
			if err := checkMemoryPath(root, filepath.FromSlash(sub)); err != nil {
				continue
			}
		}
		base := filepath.Join(root, filepath.FromSlash(sub))
		filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if skipDir != nil && skipDir(rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(rel, "/.keep") || rel == "memory/messages.md" {
				return nil
			}
			if !keep[rel] && (allow == nil || allow(rel)) {
				_ = os.Remove(p)
			}
			return nil
		})
	}
	return nil
}

func routerEditableRel(rel string) bool {
	if rel == "memory/messages.md" || routerProjectRel(rel) {
		return false
	}
	return strings.HasPrefix(rel, "memory/") || strings.HasPrefix(rel, "dreams/") ||
		rel == "memory.md" || rel == "memory-archive.md" || routerSkillPullRel(rel)
}

func (s *Server) nodeRouterDir() string {
	return filepath.Join(collieDir(), "router")
}

// routerSync is the node-side endpoint (`GET/POST /api/router-sync`) used by
// the Hub when Router or Dream runs on this node.
func (s *Server) routerSync(w http.ResponseWriter, r *http.Request) {
	dir := s.nodeRouterDir()
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		resp := map[string]any{
			"dir":   dir,
			"files": collectRouterTree(dir, routerEditableRel),
		}
		if sess := q.Get("session"); sess != "" {
			kind := q.Get("kind")
			if kind == "antigravity" {
				kind = "agy"
			}
			win, _ := fmt.Sscanf(q.Get("window"), "%d")
			_ = win
			var cwin int
			fmt.Sscanf(q.Get("window"), "%d", &cwin)
			if path, format := s.findTranscript(kind, "id", sess, q.Get("pane"), dir); path != "" {
				u := contextUsage(path, format, cwin)
				resp["usage"] = u
			}
		}
		writeJSON(w, 200, resp)
		return
	}
	var body struct {
		Files []routerSyncItem `json:"files"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := applyRouterTree(dir, body.Files, []string{"memory", "dreams", "dream", "skills", ".agents/skills", ".claude/skills"}, nil); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	normalizeRouterSkills(dir)
	writeJSON(w, 200, map[string]any{"ok": true, "dir": dir})
}

func (sp *Super) routerDirOn(m *Machine) string {
	if m == nil || m.Local {
		return sp.routerDir()
	}
	return expandIn(m.Home, "~/.collie/router")
}

func (sp *Super) routerBinOn(m *Machine) string {
	if m == nil || m.Local {
		return sp.bin
	}
	if m.Bin != "" {
		return m.Bin
	}
	return "collie"
}

func (sp *Super) pushRouterToNode(ctx context.Context, machine string) (string, error) {
	if machine == "" {
		normalizeRouterSkills(sp.routerDir())
		return sp.routerDir(), nil
	}
	sp.seedMissingSkillsFromNode(ctx, machine)
	normalizeRouterSkills(sp.routerDir())
	client, err := sp.s.herdr.Client(machine)
	if err != nil {
		return "", err
	}
	files := collectRouterTree(sp.routerDir(), nil)
	if sp.s.token != "" {
		files = append(files, routerSyncItem{reviewGrantFile, sp.s.reviewGrant(machine)})
		files = append(files, routerSyncItem{routerCLIGrantFile, sp.s.machineGrant("router/cli/", machine)})
	}
	b, _ := json.Marshal(map[string]any{"files": files})
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, "POST", "http://node/api/router-sync", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("node router-sync (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Dir string `json:"dir"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if out.Dir != "" {
		return out.Dir, nil
	}
	if mc, err := sp.s.herdr.machine(machine); err == nil {
		return sp.routerDirOn(mc), nil
	}
	return "~/.collie/router", nil
}

func (sp *Super) pullRouterFromNode(ctx context.Context, machine, kind, session, pane string, window int) (ctxUsage, error) {
	if machine == "" {
		return ctxUsage{}, nil
	}
	client, err := sp.s.herdr.Client(machine)
	if err != nil {
		return ctxUsage{}, err
	}
	q := url.Values{}
	if session != "" {
		q.Set("session", session)
		q.Set("kind", kind)
		q.Set("pane", pane)
		if window > 0 {
			q.Set("window", fmt.Sprint(window))
		}
	}
	u := "http://node/api/router-sync"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, "GET", u, nil)
	resp, err := client.Do(req)
	if err != nil {
		return ctxUsage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ctxUsage{}, fmt.Errorf("node router-sync status %d", resp.StatusCode)
	}
	var out struct {
		Files []routerSyncItem `json:"files"`
		Usage ctxUsage         `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ctxUsage{}, err
	}
	_ = applyRouterTree(sp.routerDir(), out.Files, []string{"memory", "dreams", "skills", ".agents/skills"}, routerEditableRel)
	normalizeRouterSkills(sp.routerDir())
	sp.writeMessages()
	go sp.syncSharedSkillsAllNodes()
	return out.Usage, nil
}

// The router stays pinned to the operator's configured machine and engine.
func (sp *Super) resolveRouterTarget(st Settings) (*Machine, string, error) {
	kind := st.RouterKind
	id := routerMachineID(st)
	m, err := sp.s.herdr.machine(id)
	if err != nil {
		return nil, kind, err
	}
	have := m.Agents
	if m.Local {
		have = localAgents(m.Home, true)
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if _, err := m.conn.call(ctx, "workspace.list", nil); err != nil {
			return nil, kind, err
		}
	}
	if kinds[kind] == "" || (have != nil && !slices.Contains(have, kinds[kind])) {
		return nil, kind, fmt.Errorf("selected router %s @ %s unavailable", kind, firstNonEmpty(id, "hub"))
	}
	if bad, why := sp.s.isAgentUnusableForDispatch(id, kinds[kind]); bad {
		return nil, kind, fmt.Errorf("selected router unavailable: %s", why)
	}
	return m, kind, nil
}

func routerMachineID(st Settings) string {
	if st.RouterMachine == "hub" || st.RouterMachine == "local" {
		return ""
	}
	return st.RouterMachine
}

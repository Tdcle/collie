package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Collie-managed Skills:
//
// Canonical source of truth lives on the Hub inside routerDir() (/root/.collie/router):
//   - skills/<slug>/SKILL.md         -> Scope "shared" (stored on Hub, mirrored to Router,
//                                       AND distributed to ~/.agents/skills, ~/.codex/skills,
//                                       and ~/.claude/skills on every connected computer with
//                                       a .collie-managed marker so user skills are untouched).
//   - .agents/skills/<slug>/SKILL.md -> Scope "router" (stored on Hub, mirrored to
//                                       router/.claude/skills/<slug>, loaded only by Collie's
//                                       own Router & Dream sessions).

const (
	collieMirrorMarker  = ".collie-mirror"
	collieManagedMarker = ".collie-managed"
)

var skillSlugRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

type collieSkill struct {
	Path        string    `json:"path,omitempty"`
	Slug        string    `json:"slug"`
	Scope       string    `json:"scope"` // "shared" | "router"
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Text        string    `json:"text"`
	Body        string    `json:"body"`
	ExtraFiles  []string  `json:"extra_files,omitempty"`
	Size        int64     `json:"size"`
	Mod         time.Time `json:"mod"`
}

type sharedSkillBundle struct {
	Slug  string           `json:"slug"`
	Files []routerSyncItem `json:"files"`
}

func validSkillSlug(slug string) bool {
	return skillSlugRe.MatchString(slug) && !strings.HasPrefix(slug, ".") && slug != ".."
}

func routerSkillPullRel(rel string) bool {
	if strings.HasSuffix(rel, "/"+collieMirrorMarker) || strings.HasSuffix(rel, "/"+collieManagedMarker) {
		return false
	}
	return strings.HasPrefix(rel, "skills/") ||
		strings.HasPrefix(rel, ".agents/skills/") ||
		strings.HasPrefix(rel, ".claude/skills/")
}

// parseSkillMarkdown extracts YAML frontmatter (name, description) and the
// Markdown body below the closing `---` fence.
func parseSkillMarkdown(raw string) (name, description, body string) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		return "", "", strings.TrimSpace(norm)
	}
	rest := norm[4:]
	idx := strings.Index(rest, "\n---\n")
	endFenceLen := 5
	if idx < 0 && strings.HasSuffix(rest, "\n---") {
		idx = len(rest) - 4
		endFenceLen = 4
	}
	if idx < 0 {
		return "", "", strings.TrimSpace(norm)
	}
	fm := rest[:idx]
	body = strings.TrimSpace(rest[idx+endFenceLen:])

	lines := strings.Split(fm, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])
		if val == ">" || val == "|" || val == ">-" || val == "|-" {
			var parts []string
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], "  ") || strings.HasPrefix(lines[i+1], "\t") || strings.TrimSpace(lines[i+1]) == "") {
				i++
				parts = append(parts, strings.TrimSpace(lines[i]))
			}
			sep := " "
			if strings.HasPrefix(val, "|") {
				sep = "\n"
			}
			val = strings.TrimSpace(strings.Join(parts, sep))
		} else {
			val = strings.Trim(val, `"'`)
		}
		switch key {
		case "name":
			name = val
		case "description":
			description = val
		}
	}
	return name, description, body
}

func isMirroredSkillDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, collieMirrorMarker))
	return err == nil
}

func skillFile(rel string) bool {
	return filepath.Base(rel) != collieMirrorMarker && filepath.Base(rel) != collieManagedMarker
}

func copySkillDirAsMirror(srcDir, dstDir string) {
	if _, e := os.Lstat(dstDir); e == nil && !isMirroredSkillDir(dstDir) {
		return
	}
	files, e := scanTree(srcDir, skillFile, nil)
	if e != nil {
		log.Print(e)
		return
	}
	// Mirror state is local metadata, never part of a router collection.
	state := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(dstDir)))), "sync", hashToken(dstDir)+".json")
	if e = applyManifest(dstDir, state, manifest("mirror", files, nil), skillFile, false); e != nil {
		log.Print(e)
		return
	}
	if e = replaceSyncFile(filepath.Join(dstDir, collieMirrorMarker), []byte("mirrored from canonical skill store\n")); e != nil {
		log.Print(e)
	}
}
func copySkillDirClean(srcDir, dstDir string) error {
	files, e := scanTree(srcDir, skillFile, nil)
	if e != nil {
		return e
	}
	for _, f := range files {
		if e = checkMemoryPath(dstDir, f.Path); e != nil {
			return e
		}
		if e = replaceSyncFile(filepath.Join(dstDir, f.Path), []byte(f.Text)); e != nil {
			return e
		}
	}
	return nil
}

// normalizeRouterSkills ensures canonical skills in `skills/<slug>` (shared) and
// `.agents/skills/<slug>` (router-only) are cleanly deduplicated and mirrored into
// both `.agents/skills` and `.claude/skills` inside routerDir so Codex, Claude,
// and Antigravity all discover them seamlessly.
func normalizeRouterSkills(routerDir string) {
	if routerDir == "" {
		return
	}
	sharedRoot := filepath.Join(routerDir, "skills")
	agentsRoot := filepath.Join(routerDir, ".agents", "skills")
	claudeRoot := filepath.Join(routerDir, ".claude", "skills")
	_ = os.MkdirAll(sharedRoot, 0o700)
	_ = os.MkdirAll(agentsRoot, 0o700)
	_ = os.MkdirAll(claudeRoot, 0o700)

	// 1. If Claude wrote a brand-new skill directly to .claude/skills/<slug> (not a mirror),
	//    promote it into .agents/skills/<slug> unless already present in skills/ or .agents/skills/.
	if entries, err := os.ReadDir(claudeRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !validSkillSlug(e.Name()) {
				continue
			}
			cdir := filepath.Join(claudeRoot, e.Name())
			if isMirroredSkillDir(cdir) || !isFile(filepath.Join(cdir, "SKILL.md")) {
				continue
			}
			sdir := filepath.Join(sharedRoot, e.Name())
			adir := filepath.Join(agentsRoot, e.Name())
			if !isFile(filepath.Join(sdir, "SKILL.md")) && !isFile(filepath.Join(adir, "SKILL.md")) {
				copySkillDirClean(cdir, adir)
			}
		}
	}

	sharedSlugs := map[string]bool{}
	if entries, err := os.ReadDir(sharedRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !validSkillSlug(e.Name()) {
				continue
			}
			sdir := filepath.Join(sharedRoot, e.Name())
			if !isFile(filepath.Join(sdir, "SKILL.md")) {
				continue
			}
			sharedSlugs[e.Name()] = true
			copySkillDirAsMirror(sdir, filepath.Join(agentsRoot, e.Name()))
			copySkillDirAsMirror(sdir, filepath.Join(claudeRoot, e.Name()))
		}
	}

	if entries, err := os.ReadDir(agentsRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !validSkillSlug(e.Name()) || sharedSlugs[e.Name()] {
				continue
			}
			adir := filepath.Join(agentsRoot, e.Name())
			if isMirroredSkillDir(adir) {

				continue
			}
			if !isFile(filepath.Join(adir, "SKILL.md")) {
				continue
			}

			copySkillDirAsMirror(adir, filepath.Join(claudeRoot, e.Name()))
		}
	}

}

func readSkillEntry(dir, slug, scope string, meta bool) *collieSkill {
	mdPath := filepath.Join(dir, "SKILL.md")
	fi, err := os.Stat(mdPath)
	if err != nil || fi.IsDir() || secretFile("", fi) || secretPath("", mdPath) {
		return nil
	}
	if meta {
		p := "skills/" + slug + "/SKILL.md"
		if scope == "router" {
			p = ".agents/" + p
		}
		return &collieSkill{Slug: slug, Scope: scope, Name: slug, Size: fi.Size(), Mod: fi.ModTime(), Path: p}
	}
	b, err := os.ReadFile(mdPath)
	if err != nil {
		return nil
	}
	raw := string(b)
	name, desc, body := parseSkillMarkdown(raw)
	if name == "" {
		name = slug
	}
	var extras []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == mdPath {
			return nil
		}
		if d.Name() == collieMirrorMarker || d.Name() == collieManagedMarker {
			return nil
		}
		if rel, rerr := filepath.Rel(dir, p); rerr == nil {
			extras = append(extras, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(extras)
	return &collieSkill{
		Slug:        slug,
		Scope:       scope,
		Name:        name,
		Description: desc,
		Text:        raw,
		Body:        body,
		ExtraFiles:  extras,
		Size:        fi.Size(),
		Mod:         fi.ModTime(),
	}
}

func (sp *Super) listSkills() []*collieSkill { return sp.panelSkills(false) }

func (sp *Super) panelSkills(meta bool) []*collieSkill {
	rdir := sp.routerDir()
	if !meta {
		normalizeRouterSkills(rdir)
	}
	out := []*collieSkill{}
	seen := map[string]bool{}

	sharedRoot := filepath.Join(rdir, "skills")
	if entries, err := os.ReadDir(sharedRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !validSkillSlug(e.Name()) {
				continue
			}
			if sk := readSkillEntry(filepath.Join(sharedRoot, e.Name()), e.Name(), "shared", meta); sk != nil {
				out = append(out, sk)
				seen[e.Name()] = true
			}
		}
	}
	agentsRoot := filepath.Join(rdir, ".agents", "skills")
	if entries, err := os.ReadDir(agentsRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || !validSkillSlug(e.Name()) || seen[e.Name()] {
				continue
			}
			adir := filepath.Join(agentsRoot, e.Name())
			if isMirroredSkillDir(adir) {
				continue
			}
			if sk := readSkillEntry(adir, e.Name(), "router", meta); sk != nil {
				out = append(out, sk)
				seen[e.Name()] = true
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope == "shared" // shared skills first
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

func skillPath(p string) bool {
	slug, rel, ok := strings.Cut(p, "/")
	return ok && validSkillSlug(slug) && skillFile(rel)
}
func (sp *Super) sharedManifest() (treeManifest, error) {
	root := filepath.Join(sp.routerDir(), "skills")
	entries, err := os.ReadDir(root)
	if err != nil {
		return treeManifest{}, err
	}
	all := []routerSyncItem{}
	for _, d := range entries {
		if !d.IsDir() || !validSkillSlug(d.Name()) {
			continue
		}
		dir := filepath.Join(root, d.Name())
		if _, e := os.Stat(filepath.Join(dir, "SKILL.md")); e != nil {
			return treeManifest{}, e
		}
		files, e := scanTree(dir, skillFile, nil)
		if e != nil {
			return treeManifest{}, e
		}
		for _, f := range files {
			f.Path = d.Name() + "/" + f.Path
			all = append(all, f)
		}
	}
	return sp.outbound(all, true)
}

func legacySkills(bundles []sharedSkillBundle) treeManifest {
	files := []routerSyncItem{}
	for _, b := range bundles {
		for _, f := range b.Files {
			f.Path = b.Slug + "/" + f.Path
			files = append(files, f)
		}
	}
	return manifest("hub", files, nil)
}
func applySharedSkillsToHome(home string, bundles []sharedSkillBundle) error {
	return installSkills(home, legacySkills(bundles), true)
}
func installSkills(home string, m treeManifest, legacy bool) error {
	if home == "" {
		return fmt.Errorf("missing skills home")
	}
	if e := m.validate("hub", skillPath); e != nil {
		return e
	}
	for _, folder := range []string{".agents", ".codex", ".claude"} {
		root := filepath.Join(home, folder, "skills")
		if e := checkMemoryPath(home, filepath.Join(folder, "skills")); e != nil {
			return e
		}
		managed := map[string]bool{}
		check := func(path string) error {
			slug, _, _ := strings.Cut(path, "/")
			if _, ok := managed[slug]; ok {
				return nil
			}
			dir := filepath.Join(root, slug)
			st, e := os.Lstat(dir)
			if os.IsNotExist(e) {
				managed[slug] = true
				return nil
			}
			if e != nil {
				return e
			}
			if !st.IsDir() {
				managed[slug] = false
				return nil
			}
			marker, e := os.Lstat(filepath.Join(dir, collieManagedMarker))
			if e != nil && !os.IsNotExist(e) {
				return e
			}
			managed[slug] = e == nil && marker.Mode().IsRegular()
			return nil
		}
		files := []routerSyncItem{}
		dead := hashes{}
		for _, f := range m.Files {
			if e := check(f.Path); e != nil {
				return e
			}
			slug, _, _ := strings.Cut(f.Path, "/")
			if managed[slug] {
				files = append(files, f)
			}
		}
		for p, h := range m.Deleted {
			if e := check(p); e != nil {
				return e
			}
			slug, _, _ := strings.Cut(p, "/")
			if managed[slug] {
				dead[p] = h
			}
		}
		state := filepath.Join(home, ".collie", "sync", folder+"-skills.json")
		if e := applyManifest(root, state, manifest("hub", files, dead), skillPath, legacy); e != nil {
			return e
		}
		for slug, ok := range managed {
			if !ok {
				continue
			}
			dir := filepath.Join(root, slug)
			if !isFile(filepath.Join(dir, "SKILL.md")) {
				continue
			}
			if e := replaceSyncFile(filepath.Join(dir, collieManagedMarker), []byte("managed by collie hub\n")); e != nil {
				return e
			}
		}
	}
	return nil
}

func (s *Server) skillsSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Skills   []sharedSkillBundle
		Manifest treeManifest
	}
	if e := decodeSync(r.Body, &body); e != nil {
		fail(w, e)
		return
	}
	legacy := !strings.HasSuffix(r.URL.Path, "/v2")
	m := body.Manifest
	if legacy {
		m = legacySkills(body.Skills)
	}
	if e := installSkills(s.home, m, legacy); e != nil {
		fail(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "hash": m.Hash})
}

func (sp *Super) syncSharedSkillsToNode(ctx context.Context, id string, m treeManifest) error {
	if !sp.s.nodeSupports(id, treeCap) {
		return nil
	}
	client, e := sp.s.fleet.Client(id)
	if e != nil {
		return e
	}
	b, _ := json.Marshal(map[string]any{"manifest": m})
	c, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(c, "POST", "http://node/api/skills-sync/v2", bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	var ack struct {
		OK   bool
		Hash string
	}
	if e = syncReply(resp, &ack); e != nil {
		return e
	}
	if !ack.OK || ack.Hash != m.Hash {
		return fmt.Errorf("unverified skill sync")
	}
	return nil
}

func (sp *Super) syncSharedSkillsAllNodes() {
	if sp == nil || sp.s == nil {
		return
	}
	m, e := sp.sharedManifest()
	if e != nil {
		log.Print(e)
		return
	}
	if e = installSkills(sp.s.home, m, false); e != nil {
		log.Print(e)
	}
	if sp.s.fleet == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, node := range sp.s.fleet.Machines() {
		if !node.Local && node.Online && node.ID != "" {
			if e = sp.syncSharedSkillsToNode(ctx, node.ID, m); e != nil {
				log.Print(e)
			}
		}
	}
}

// seedMissingSkillsFromNode runs once per connected node per Hub process lifetime
// before a clean push so any skill created earlier on a remote Router node (such
// as Mac's `.agents/skills/collie-resume-sidebar`) is imported onto the Hub
// instead of being wiped by the Hub's initial push.
func (sp *Super) seedMissingSkillsFromNode(ctx context.Context, machineID string) {
	if sp == nil || machineID == "" || sp.s == nil || sp.s.fleet == nil {
		return
	}
	sp.mu.Lock()
	if sp.seededSkillNodes == nil {
		sp.seededSkillNodes = map[string]bool{}
	}
	if sp.seededSkillNodes[machineID] {
		sp.mu.Unlock()
		return
	}
	sp.mu.Unlock()

	client, err := sp.s.fleet.Client(machineID)
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u := "http://node/api/router-sync"
	v2 := sp.s.nodeSupports(machineID, treeCap)
	if v2 {
		u += "?v=2"
	}
	req, _ := http.NewRequestWithContext(cctx, "GET", u, nil)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	var out struct {
		Files    []routerSyncItem
		Manifest treeManifest
	}
	if err = syncReply(resp, &out); err != nil {
		log.Print(err)
		return
	}
	if v2 {
		if err = out.Manifest.validate("node", routerEditableRel); err != nil {
			log.Print(err)
			return
		}
		out.Files = out.Manifest.Files
	}
	files := []routerSyncItem{}
	deleted, err := loadHashes(sp.syncState("deleted"))
	if err != nil {
		log.Print(err)
		return
	}
	for _, f := range out.Files {
		if routerSkillPullRel(f.Path) && deleted[f.Path] == "" {
			files = append(files, f)
		}
	}
	if err = applyManifest(sp.routerDir(), sp.syncState("seed/"+machineID), manifest("node", files, nil), routerSkillPullRel, true); err != nil {
		log.Print(err)
		return
	}
	sp.mu.Lock()
	sp.seededSkillNodes[machineID] = true
	sp.mu.Unlock()
}

func (sp *Super) onNodeConnected(machineID string) {
	if sp == nil || machineID == "" {
		return
	}
	time.Sleep(800 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sp.seedMissingSkillsFromNode(ctx, machineID)
	m, e := sp.sharedManifest()
	if e == nil {
		e = sp.syncSharedSkillsToNode(ctx, machineID, m)
	}
	if e != nil {
		log.Print(e)
	}
	sp.s.updateMgr().OnNodeConnected(machineID)
}

func (sp *Super) syncActiveRouterNodeAsync() {
	if sp == nil || sp.s == nil || sp.s.fleet == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		sp.mu.Lock()
		m := sp.routerActiveMachine
		if m == "" {
			m = sp.st.Settings.RouterMachine
		}
		sp.mu.Unlock()
		if m != "" && m != "hub" {
			_, _ = sp.pushRouterToNode(ctx, m)
		}
	}()
}

func (s *Server) superSaveSkill(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Slug      string `json:"slug"`
		PrevSlug  string `json:"prev_slug"`
		Scope     string `json:"scope"`      // "shared" | "router"
		PrevScope string `json:"prev_scope"` // optional when moving scope
		Text      string `json:"text"`
	}
	if !decode(w, r, &body) {
		return
	}
	slug := strings.TrimSpace(body.Slug)
	if !validSkillSlug(slug) {
		writeJSON(w, 400, map[string]any{"error": "Skill 标识仅支持字母、数字、连字符与下划线（如 sfd-router-eval）"})
		return
	}
	scope := strings.TrimSpace(body.Scope)
	if scope != "router" {
		scope = "shared"
	}
	if len(body.Text) == 0 || len(body.Text) > 256<<10 {
		writeJSON(w, 400, map[string]any{"error": "SKILL.md 内容不能为空且不超过 256 KB"})
		return
	}

	sp := s.sup
	rdir := sp.routerDir()
	targetDir := filepath.Join(rdir, "skills", slug)
	if scope == "router" {
		targetDir = filepath.Join(rdir, ".agents", "skills", slug)
	}

	prevSlug := strings.TrimSpace(body.PrevSlug)
	if prevSlug == "" {
		prevSlug = slug
	}
	prevScope := strings.TrimSpace(body.PrevScope)
	moving := prevSlug != slug || prevScope != "" && prevScope != scope
	var dead []routerSyncItem
	var dirs []string
	if moving {
		if !validSkillSlug(prevSlug) {
			fail(w, fmt.Errorf("invalid previous skill"))
			return
		}
		var err error
		dead, dirs, err = collectSkillDelete(rdir, prevSlug, targetDir)
		if err != nil {
			fail(w, err)
			return
		}
		oldDir := filepath.Join(rdir, "skills", prevSlug)
		if prevScope == "router" {
			oldDir = filepath.Join(rdir, ".agents", "skills", prevSlug)
		}
		if !isFile(filepath.Join(oldDir, "SKILL.md")) {
			fail(w, fmt.Errorf("missing previous skill %s", prevSlug))
			return
		}
		if _, err = os.Lstat(targetDir); err == nil && !(prevSlug == slug && isMirroredSkillDir(targetDir)) {
			fail(w, fmt.Errorf("target skill already exists: %s", slug))
			return
		} else if err != nil && !os.IsNotExist(err) {
			fail(w, err)
			return
		}
		files, err := scanTree(oldDir, skillFile, nil)
		if err == nil {
			err = applyManifest(targetDir, sp.syncState("move/"+targetDir), manifest("move", files, nil), skillFile, false)
		}
		if err != nil {
			fail(w, err)
			return
		}
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		fail(w, err)
		return
	}
	_ = os.Remove(filepath.Join(targetDir, collieMirrorMarker))
	text := strings.TrimRight(strings.ReplaceAll(body.Text, "\r\n", "\n"), "\n") + "\n"
	if _, _, _ = parseSkillMarkdown(text); !strings.HasPrefix(text, "---\n") {
		text = fmt.Sprintf("---\nname: %s\ndescription: 自定义技能\n---\n\n%s", slug, text)
	}
	if err := replaceSyncFile(filepath.Join(targetDir, "SKILL.md"), []byte(text)); err != nil {
		fail(w, err)
		return
	}
	if moving {
		if err := sp.deleteSkillFiles(rdir, dead, dirs); err != nil {
			fail(w, err)
			return
		}
	}
	normalizeRouterSkills(rdir)
	sp.syncActiveRouterNodeAsync()
	go sp.syncSharedSkillsAllNodes()
	writeJSON(w, 200, map[string]any{"ok": true, "slug": slug, "scope": scope})
}

func (s *Server) superDeleteSkill(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Slug string `json:"slug"`
	}
	if !decode(w, r, &body) {
		return
	}
	slug := strings.TrimSpace(body.Slug)
	if !validSkillSlug(slug) {
		writeJSON(w, 400, map[string]any{"error": "无效的 Skill 标识"})
		return
	}
	sp := s.sup
	rdir := sp.routerDir()
	dead, dirs, err := collectSkillDelete(rdir, slug, "")
	if err == nil {
		err = sp.deleteSkillFiles(rdir, dead, dirs)
	}
	if err != nil {
		fail(w, err)
		return
	}
	normalizeRouterSkills(rdir)
	sp.syncActiveRouterNodeAsync()
	go sp.syncSharedSkillsAllNodes()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// Remove only directories proven empty after the explicit file deletes.
// A new or previously unreadable file must never be removed recursively.
func removeEmptySkillDirs(dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			return fmt.Errorf("untracked file in skill %q", entry.Name())
		}
		if err = removeEmptySkillDirs(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return os.Remove(dir)
}

func collectSkillDelete(root, slug, except string) (dead []routerSyncItem, dirs []string, err error) {
	shared := isFile(filepath.Join(root, "skills", slug, "SKILL.md"))
	for _, prefix := range []string{"skills/", ".agents/skills/", ".claude/skills/"} {
		dir := filepath.Join(root, prefix, slug)
		if dir == except {
			continue
		}
		if _, e := os.Lstat(dir); os.IsNotExist(e) {
			continue
		} else if e != nil {
			return nil, nil, e
		}
		// Never claim a same-name user directory as a mirror.
		if prefix == ".claude/skills/" || shared && prefix == ".agents/skills/" {
			if !isMirroredSkillDir(dir) {
				continue
			}
		} else if !isFile(filepath.Join(dir, "SKILL.md")) {
			return nil, nil, fmt.Errorf("incomplete skill %s", dir)
		}
		files, e := scanTree(dir, nil, nil)
		if e != nil {
			return nil, nil, e
		}
		dirs = append(dirs, dir)
		for _, f := range files {
			f.Path = prefix + slug + "/" + f.Path
			dead = append(dead, f)
		}
	}
	return dead, dirs, nil
}

func (sp *Super) deleteSkillFiles(root string, dead []routerSyncItem, dirs []string) error {
	if e := sp.recordDeletes(dead); e != nil {
		return e
	}
	for _, f := range dead {
		path := filepath.Join(root, f.Path)
		current, e := os.ReadFile(path)
		if e != nil || string(current) != f.Text {
			return fmt.Errorf("skill changed during deletion: %s", f.Path)
		}
		if e = os.Remove(path); e != nil {
			return e
		}
	}
	for _, dir := range dirs {
		if e := removeEmptySkillDirs(dir); e != nil {
			return e
		}
	}
	return nil
}

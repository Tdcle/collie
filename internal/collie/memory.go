package collie

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Collie's memory is a directory, split by kind so that each session loads
// only what it needs: standing instructions, an index of notes, open tasks and
// what it recently said. Everything else is read on demand.

const memoryLayout = `memory/
  instructions.md   standing instructions and preferences.
  notes/index.md    one line per global note. Read topic files on demand.
  notes/<topic>.md  shared machine facts, agent quirks and reusable how-tos. Date
                    changing facts. Keep project conventions in each repo's AGENTS.md.
  tasks/<slug>.md   one file per open task: goal, thread, agents, status, blockers,
                    pending acceptance and next step. Hub summarizes these at startup.
                    Read details on demand. Do not create a task index.
  tasks/done/       finished tasks with closing evidence.
  messages.md       recent reply excerpts maintained by Hub.
skills/
  <slug>/SKILL.md   reusable cross-computer skills built by Collie: stored canonically on the
                    hub and synced automatically to ~/.agents/skills, ~/.codex/skills, and
                    ~/.claude/skills on every connected computer so any worker can use them.
.agents/skills/
  <slug>/SKILL.md   Collie-only orchestration skills (backed up to the hub, loaded only by you).
Store only what can't be looked up again: pointers (paths, thread ids, URLs), not copies.`

func (sp *Super) memDir() string { return filepath.Join(sp.routerDir(), "memory") }

// ensureMemory creates the skeleton (keeping whatever is there) and refreshes messages.md.
func (sp *Super) ensureMemory() {
	dir := sp.memDir()
	os.MkdirAll(filepath.Join(dir, "notes"), 0o700)
	os.MkdirAll(filepath.Join(dir, "tasks", "done"), 0o700)
	os.MkdirAll(filepath.Join(sp.routerDir(), "skills"), 0o700)
	os.MkdirAll(filepath.Join(sp.routerDir(), ".agents", "skills"), 0o700)
	seed := map[string]string{
		"instructions.md":  "# Instructions from the human\n",
		"notes/index.md":   "# Notes\n\nOne line per file in this folder.\n",
		"tasks/.keep":      "",
		"tasks/done/.keep": "",
	}
	for name, body := range seed {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			os.WriteFile(p, []byte(body), 0o600)
		}
	}
	sp.writeMessages()
}

// recentMessages is how many of Collie's replies messages.md keeps: enough
// not to repeat itself after a restart; older ones are in the chat history.
const recentMessages = 10

var (
	snapshotPrefix = regexp.MustCompile(`^(?:>\s*|#{1,6}\s+|[-*+]\s+|\d+[.)]\s+)+`)
	snapshotRule   = regexp.MustCompile(`^\|?\s*:?-{3,}:?\s*(?:\|\s*:?-{3,}:?\s*)*\|?$`)
	snapshotLink   = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^)\n]*\)`)
	snapshotMarks  = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "")
)

// Keep block boundaries until formatting has been removed. Otherwise a fence
// opener and the next reply can look like a single Markdown block.
func snapshotExcerpt(text string) string {
	var parts []string
	var fence string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimLeft(strings.TrimSpace(line), "> \t")
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		line = snapshotPrefix.ReplaceAllString(line, "")
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			parts = append(parts, "[代码块]")
			continue
		}
		if line == "" || snapshotRule.MatchString(line) {
			continue
		}
		if strings.HasPrefix(line, "|") || strings.Contains(line, " | ") {
			line = strings.ReplaceAll(strings.Trim(line, "|"), "|", " ")
		}
		line = snapshotLink.ReplaceAllString(line, "$1")
		parts = append(parts, snapshotMarks.Replace(line))
	}
	return clip(oneLine(strings.Join(parts, " ")), 240)
}

// writeMessages records Collie's recent replies to the human.
func (sp *Super) writeMessages() string {
	sp.messagesMu.Lock()
	defer sp.messagesMu.Unlock()
	sp.mu.Lock()
	var lines []string
	for i := len(sp.st.Entries) - 1; i >= 0 && len(lines) < recentMessages; i-- {
		e := sp.st.Entries[i]
		if e.Role == "collie" {
			lines = append(lines, fmt.Sprintf("- %s [%s] %s", e.At.Format("01-02 15:04"), e.Thread, snapshotExcerpt(e.Text)))
		}
	}
	sp.mu.Unlock()
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	body := "# What Collie recently told the human (written by the hub, oldest first)\n\n" + strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(sp.memDir(), "messages.md"), []byte(body), 0o600); err != nil {
		log.Printf("write messages snapshot: %v", err)
	}
	return body
}

func (sp *Super) upFrontSize() int64 { return sp.publicMemory().size() }

// messagesSize is the size of memory/messages.md (written automatically by the hub).
func (sp *Super) messagesSize() int64 {
	if fi, err := os.Stat(filepath.Join(sp.memDir(), "messages.md")); err == nil {
		return fi.Size()
	}
	return 0
}

// loadedSize includes the full snapshot, even when only its tail fits inline.
func (sp *Super) loadedSize() int64 {
	return sp.upFrontSize() + sp.messagesSize()
}

func (sp *Super) legacyMemory() bool {
	return isFile(filepath.Join(sp.routerDir(), "memory.md"))
}

const migrateNote = "memory.md (and memory-archive.md, if present) are the old single-file memory. Move their contents into memory/ as laid out in ROUTER.md (instructions, notes with an index, one file per open task, finished work to tasks/done/), then delete those two files."

// sessionStart is the preamble of a fresh session's first prompt.
func (sp *Super) sessionStart(messages string) string {
	m := sp.publicMemory()
	var b strings.Builder
	b.WriteString("[collie] Session start. Read ROUTER.md unless already loaded. Use the Hub memory below without rereading it. Read task details on demand. Then handle the events below.\n")
	b.WriteString(sp.inlineMemory(m, messages))
	if sp.legacyMemory() {
		fmt.Fprintf(&b, "Also read memory.md. %s\n", migrateNote)
	}
	if n := m.size(); n > upFrontBudget {
		fmt.Fprintf(&b, "Up-front memory is %d bytes. After handling events, trim to ~%d KiB (move detail to notes, archive finished tasks).\n", n, upFrontBudget>>10)
	}
	return b.String()
}

const activeMemoryInlineMaxBytes = 64 << 10

func isActiveCoreMemFile(rel string) bool {
	switch rel {
	case "instructions.md", "notes/index.md", "messages.md":
		return true
	}
	return false
}

// memFiles lists the memory directory for the web UI (relative paths).
func (sp *Super) memFiles(meta bool) []*memFile {
	return sp.memFilesWithInline(meta, false)
}

func (sp *Super) memFilesWithInline(meta, inlineActive bool) []*memFile {
	var out []*memFile
	root := sp.memDir()
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && strings.EqualFold(d.Name(), "projects") && filepath.Dir(p) == root {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".md") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		slashRel := filepath.ToSlash(rel)
		var f *memFile
		if meta && inlineActive && isActiveCoreMemFile(slashRel) {
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Size() <= activeMemoryInlineMaxBytes && !secretFile("", fi) && !secretPath("", p) {
				if full := readMemFile(p, false); full != nil {
					full.Inlined = true
					f = full
				}
			}
		}
		if f == nil {
			f = readMemFile(p, meta)
		}
		if f != nil {
			f.Name = slashRel
			if meta {
				f.Path = "memory/" + f.Name
			}
			out = append(out, f)
		}
		return nil
	})
	for _, name := range []string{"memory.md", "memory-archive.md"} {
		if f := readMemFile(filepath.Join(sp.routerDir(), name), meta); f != nil {
			f.Name, f.Legacy = name, true
			if meta {
				f.Path = name
			}
			out = append(out, f)
		}
	}
	return out
}

// memoryRules lets Collie (and its dream session, which nobody watches) keep
// memory/ without asking: by relative and absolute path, plus read-only looks.
func memoryRules(dir string) []string {
	slashed := filepath.ToSlash(dir)
	if isWindowsPath(dir) {
		slashed = strings.ReplaceAll(dir, `\`, "/")
	}
	abs := "/" + strings.TrimPrefix(slashed, "/") // Claude Code writes absolute paths as //path
	var r []string
	for _, p := range []string{"memory/**", "dreams/**", "skills/**", ".agents/skills/**", ".claude/skills/**", "memory.md", "memory-archive.md"} {
		r = append(r, "Read("+p+")", "Edit("+p+")", "Write("+p+")", "Read(/"+abs+"/"+p+")", "Edit(/"+abs+"/"+p+")", "Write(/"+abs+"/"+p+")")
	}
	r = append(r, "Read(dream/**)", "Read(/"+abs+"/dream/**)")
	for _, base := range []string{"", slashed + "/"} {
		r = append(r, "Bash(mkdir -p "+base+"memory:*)", "Bash(mv "+base+"memory:*)", "Bash(rm "+base+"memory.md:*)", "Bash(rm "+base+"memory-archive.md:*)")
	}
	for _, c := range []string{"ls", "find", "du", "wc", "cat", "head", "tail", "sort", "grep", "stat", "echo", "date", "dir", "type"} {
		r = append(r, "Bash("+c+":*)")
	}
	return r
}

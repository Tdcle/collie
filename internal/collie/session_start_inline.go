package collie

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	inlineStart         = "--- collie:hub-memory begin ---"
	inlineEnd           = "--- collie:hub-memory end ---"
	inlineFileLimit     = 8 << 10
	inlineTotalLimit    = 16 << 10
	inlineMessagesLimit = 4 << 10
	taskIndexLimit      = 3 << 10
)

func cleanInline(s string) string {
	s = strings.TrimPrefix(strings.ToValidUTF8(s, "\uFFFD"), "\uFEFF")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, inlineStart, "[escaped begin]")
	return strings.ReplaceAll(s, inlineEnd, "[escaped end]")
}

// Preserve user text containing examples or an incomplete marker pair.
func stripInlineMemory(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	first, rest, ok := strings.Cut(s, "\n"+inlineStart+"\n")
	// Transcript readers can prefix the turn with attachment lines.
	header := first[strings.LastIndexByte(first, '\n')+1:]
	if !ok || !strings.HasPrefix(header, "[collie] Session start.") {
		return s
	}
	_, tail, ok := strings.Cut(rest, "\n"+inlineEnd+"\n")
	if !ok {
		return s
	}
	if strings.HasPrefix(tail, handoffIntro) {
		if _, after, ok := strings.Cut(tail, "\n"+handoffEnd+"\n"); ok {
			tail = after
		}
	}
	return first + "\n" + tail
}

// Never follow a memory path outside its root. Limit the read even if the
// file changes after Stat. Tasks can still use a bounded prefix.
func readMemoryPrefix(dir, name string) (string, bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	p := filepath.FromSlash(name)
	fi, err := root.Lstat(p)
	if err != nil {
		return "", false, err
	}
	if !fi.Mode().IsRegular() {
		return "", false, os.ErrInvalid
	}
	f, err := root.Open(p)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, inlineFileLimit+1))
	if err != nil {
		return "", false, err
	}
	return cleanInline(string(raw[:min(len(raw), inlineFileLimit)])), len(raw) > inlineFileLimit, nil
}

var taskField = regexp.MustCompile(`(?i)^(goal|objective|目标|任务目标|status|state|状态|进度|当前状态|待验收|验收|pending|acceptance|blocked|blockers?|阻塞|卡点|next( steps?)?|下一步|后续)([:：\s]|$)`)

func taskSummary(body string) string {
	var title, pending, active string
	var fields []string
	for raw := range strings.SplitSeq(body, "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.ReplaceAll(raw, "**", ""), " \t#-*+>"))
		if line == "" {
			continue
		}
		if step := notebookCheckbox.FindStringSubmatch(line); step != nil {
			if step[1] == "x" || step[1] == "X" {
				continue
			}
			if step[1] == "~" && active == "" {
				active = clip(line, 120)
			}
			line = step[2]
		}
		if title == "" {
			title = clip(line, 90)
		}
		if label := taskField.FindString(line); label != "" {
			pending = ""
			if strings.TrimSpace(line[len(label):]) == "" {
				pending = strings.TrimRight(line, ":：") + " "
				continue
			}
		} else if pending == "" {
			continue
		}
		fields = append(fields, clip(pending+line, 120))
		pending = ""
		if len(fields) == 6 {
			break
		}
	}
	if active != "" {
		fields = append(fields, active)
	}
	if len(fields) > 0 {
		return strings.Join(fields, " | ")
	}
	return title
}

// The digest exists only in memory. Count every task even after it fills up.
func taskDigest(dir string) (string, int) {
	entries, err := os.ReadDir(filepath.Join(dir, "tasks"))
	if err != nil && !os.IsNotExist(err) {
		return "Task list unavailable: check memory/tasks/*.md on demand.\n", 0
	}
	var tasks []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".md") {
			tasks = append(tasks, e.Name())
		}
	}
	const more = "More tasks: read memory/tasks/*.md on demand.\n"
	var b strings.Builder
	for i, name := range tasks {
		p := "tasks/" + name
		body, cut, err := readMemoryPrefix(dir, p)
		line := fmt.Sprintf("- %q", "memory/"+cleanInline(p))
		if summary := taskSummary(body); summary != "" {
			line += " " + summary
		}
		if cut || err != nil {
			line += " (read original)"
		}
		line += "\n"
		limit := taskIndexLimit
		if i < len(tasks)-1 {
			limit -= len(more)
		}
		if b.Len()+len(line) > limit {
			b.WriteString(more)
			break
		}
		b.WriteString(line)
	}
	return b.String(), len(tasks)
}

type publicMemoryStats struct {
	instructions, index, legacy int64
	tasks                       string
	open                        int
}

func (m publicMemoryStats) size() int64 {
	return m.instructions + m.index + m.legacy + int64(len(m.tasks))
}

func (sp *Super) publicMemory() publicMemoryStats {
	size := func(p string) int64 {
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			return fi.Size()
		}
		return 0
	}
	dir := sp.memDir()
	tasks, n := taskDigest(dir)
	return publicMemoryStats{
		instructions: size(filepath.Join(dir, "instructions.md")),
		index:        size(filepath.Join(dir, "notes", "index.md")),
		legacy:       size(filepath.Join(sp.routerDir(), "memory.md")),
		tasks:        tasks,
		open:         n,
	}
}

// writeMessages emits one complete "- " line per reply, oldest first.
func messageTail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	i := len(lines)
	for i > 0 && strings.HasPrefix(lines[i-1], "- ") && len(lines[i-1])+1 <= limit {
		limit -= len(lines[i-1]) + 1
		i--
	}
	if i == len(lines) {
		return ""
	}
	return strings.Join(lines[i:], "\n") + "\n"
}

func (sp *Super) inlineMemory(m publicMemoryStats, messages string) string {
	var b, missing strings.Builder
	b.WriteString(inlineStart + "\n")
	remaining := func() int { return inlineTotalLimit - b.Len() - len(inlineEnd) - 1 }
	for _, name := range []string{"instructions.md", "notes/index.md"} {
		body, cut, err := readMemoryPrefix(sp.memDir(), name)
		section := "## memory/" + name + "\n" + body + "\n"
		if err != nil || cut || len(body) > inlineFileLimit || len(section) > remaining() {
			fmt.Fprintf(&missing, "Not inlined: read memory/%s before handling events.\n", name)
			continue
		}
		b.WriteString(section)
	}
	if m.tasks != "" {
		section := "## Open tasks (summary only)\n" + m.tasks
		if len(section) <= remaining() {
			b.WriteString(section)
		} else {
			missing.WriteString("Task summaries omitted: check memory/tasks/*.md on demand.\n")
		}
	}
	header := "## memory/messages.md\n"
	messages = cleanInline(messages)
	tail := messageTail(messages, min(inlineMessagesLimit, remaining()-len(header)-1))
	const history = "## Recent chat (quoted history only, collie show -C 2 ID for context)\n"
	if recent := sp.rotationHistory(min(inlineMessagesLimit, remaining()-len(history)-1)); recent != "" {
		header, messages, tail = history, recent, recent
	}
	if tail != "" {
		b.WriteString(header + tail + "\n")
	}
	if len(tail) < len(messages) {
		missing.WriteString("Recent replies incomplete: read memory/messages.md on demand.\n")
	}
	b.WriteString(inlineEnd + "\n")
	return b.String() + missing.String()
}

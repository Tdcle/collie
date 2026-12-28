package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Only retain action metadata. In particular, never mine file names from
// stdout, prompts, patch bodies or the text of a search result.
type memoryTool struct {
	Read, Write, Browse bool
	Paths               []string
	Failed              bool
}

func (t *memoryTool) action(kind string, names ...string) {
	switch strings.ToLower(strings.ReplaceAll(kind, "_", "")) {
	case "read", "readfile", "viewfile", "cat", "get-content", "type", "head", "tail", "sed", "less", "more":
		t.Read = true
	case "write", "edit", "delete", "move", "writefile", "editfile", "replace", "filechange", "applypatch", "applypatchtoolcall", "set-content", "add-content", "out-file", "tee", "touch", "rm", "mv", "cp":
		t.Write = true
	case "search", "searchfiles", "listfiles", "listdir", "listdirectory", "glob", "grep", "rg", "find", "ls", "dir", "get-childitem", "select-string", "gitgrep":
		t.Browse = true
		return
	default:
		return
	}
	for _, name := range names {
		if name != "" && len(name) <= 4096 {
			t.Paths = append(t.Paths, name)
		}
	}
}

var commandWord = regexp.MustCompile(`"[^"]*"|'[^']*'|[^\s"']+`)
var shellPrefix = regexp.MustCompile(`(?i)^(?:\S*[/\\])?(?:bash|zsh|sh|powershell|pwsh)(?:\.exe)?\s+.*?-(?:lc|c|command)\s+(.+)$`)

func (t *memoryTool) command(cmd string) {
	if m := shellPrefix.FindStringSubmatch(cmd); m != nil {
		cmd = strings.Trim(m[1], `"'`)
	}
	for _, part := range strings.FieldsFunc(cmd, func(r rune) bool { return strings.ContainsRune(";&|\n", r) }) {
		args := commandWord.FindAllString(part, -1)
		if len(args) == 0 {
			continue
		}
		op := strings.ToLower(path.Base(strings.Trim(args[0], `"'`)))
		// A PowerShell write may carry the entire file as a positional
		// argument. Keep only the path, never the value.
		if op == "set-content" || op == "add-content" || op == "out-file" {
			t.action(op)
			for i := 1; i < len(args); i++ {
				flag := strings.ToLower(args[i])
				if flag == "-path" || flag == "-literalpath" || flag == "-filepath" {
					if i+1 < len(args) {
						t.action(op, strings.Trim(args[i+1], `"'`))
					}
					break
				}
				if i == 1 && !strings.HasPrefix(flag, "-") {
					t.action(op, strings.Trim(args[i], `"'`))
					break
				}
			}
			continue
		}
		var paths []string
		for i := 1; i < len(args); i++ {
			arg := strings.Trim(args[i], `"'`)
			if strings.HasPrefix(arg, ">") {
				if arg == ">" || arg == ">>" {
					if i++; i == len(args) {
						break
					}
					arg = strings.Trim(args[i], `"'`)
				}
				t.action("write", strings.TrimLeft(arg, ">"))
				break
			}
			if (op == "head" || op == "tail") && (arg == "-n" || arg == "-c") || op == "get-content" && (strings.EqualFold(arg, "-Encoding") || strings.EqualFold(arg, "-TotalCount")) {
				i++
				continue
			}
			if strings.HasPrefix(arg, "-") || op == "sed" && len(paths) == 0 && i < len(args)-1 {
				continue
			}
			paths = append(paths, arg)
		}
		t.action(op, paths...)
	}
}

func extractMemoryTool(v *ToolActivity) *memoryTool {
	type input struct {
		Path, File, FilePath, Command string
		Snake                         string `json:"file_path"`
	}
	var a struct {
		input
		Status, Kind, Name, ToolName, Tool, Type string
		Success                                  *bool
		IsError                                  bool
		CommandActions                           []struct{ Type, Path string }
		Changes, Locations                       []struct{ Path string }
		RawInput, Args, Arguments                json.RawMessage
	}
	_ = json.Unmarshal(v.Item, &a)
	t := &memoryTool{Failed: v.Phase == "failed" || a.Status == "failed" || a.Status == "declined" ||
		a.IsError || a.Success != nil && !*a.Success || v.Phase == "completed" && toolOutputIndicatesFailure(v.Item)}
	for _, act := range a.CommandActions {
		t.action(act.Type, act.Path)
	}
	for _, ch := range a.Changes {
		t.action("write", ch.Path)
	}
	var names []string
	for _, loc := range a.Locations {
		names = append(names, loc.Path)
	}
	inputs := []input{a.input}
	for _, raw := range []json.RawMessage{a.RawInput, a.Args, a.Arguments} {
		var in input
		if len(raw) > 0 && json.Unmarshal(raw, &in) == nil {
			inputs = append(inputs, in)
		}
	}
	for _, in := range inputs {
		names = append(names, in.Path, in.Snake, in.FilePath, in.File)
		if in.Command != "" && !t.Read && !t.Browse && !t.Write {
			t.command(in.Command)
		}
	}
	for _, kind := range []string{v.Type, a.Kind, a.Name, a.ToolName, a.Tool, a.Type} {
		t.action(kind, names...)
	}
	return t
}

func toolID(v *ToolActivity) string {
	if v.ItemID != "" {
		return v.ItemID
	}
	return "#" + strconv.FormatUint(v.Sequence, 10)
}

// ACP can send the path only on start, followed by a status-only update.
func (t *memoryTool) merge(prev memoryTool) {
	t.Read = t.Read || prev.Read
	t.Write = t.Write || prev.Write
	t.Browse = t.Browse || prev.Browse
	if len(t.Paths) == 0 {
		t.Paths = prev.Paths
	}
}

func slashPath(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), `\`, "/") }
func observedPath(cwd, name string) string {
	cwd, name = slashPath(cwd), slashPath(name)
	if name == "" || strings.ContainsAny(name, "\n\r\x00*?") {
		return ""
	}
	if isWindowsPath(cwd) || isWindowsPath(name) {
		cwd, name = strings.ToLower(cwd), strings.ToLower(name)
	}
	name = path.Clean(name)
	if cwd != "" {
		name = strings.TrimPrefix(name, strings.TrimRight(path.Clean(cwd), "/")+"/")
	}
	if name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return ""
	}
	return name
}

type workerObservation struct {
	Cwd        string
	Pending    map[string]memoryTool `json:",omitempty"`
	Seen       map[string]bool       `json:",omitempty"`
	Paths      map[string]bool       `json:",omitempty"`
	Steps      int
	Wrote, Gap bool
	First      int64
}

// One compact row per attempt. Update it in the cursor transaction, only for
// events that survived the engine sequence uniqueness check.
func (m *ledgerMutation) observeWorker(w Worker, events []decodedEngineRecord, gap bool) error {
	if len(events) == 0 && !gap {
		return nil
	}
	key := "worker/" + w.AttemptID
	var raw string
	a := workerObservation{Cwd: w.Cwd}
	err := m.tx.QueryRow("SELECT data FROM memory_obs WHERE k=?", key).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &a)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) && len(events) > 0 {
		// An upgrade can land halfway through an attempt. Earlier tool
		// envelopes may already be archived; never infer zero steps or misses.
		err = m.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM engine_events WHERE machine=? AND attempt_id=? AND epoch=? AND seq<?
 AND json_extract(event,'$.kind') IN ('toolActivity','turnCompleted'))`, w.Machine, w.AttemptID, w.Epoch, events[0].hdr.Sequence).Scan(&a.Gap)
		if err != nil {
			return err
		}
	}
	a.Gap = a.Gap || gap
	if a.Pending == nil {
		a.Pending = map[string]memoryTool{}
	}
	if a.Seen == nil {
		a.Seen = map[string]bool{}
	}
	if a.Paths == nil {
		a.Paths = map[string]bool{}
	}
	for _, d := range events {
		v, ok := d.event.(*ToolActivity)
		if !ok {
			if a.First == 0 {
				a.First = m.now
				a.Seen = nil
				if !a.Gap && w.ReworkMode != "resume" {
					if err := putObservation(m.tx, "explore", w.AttemptID, m.task.ProjectID, m.now, a.Steps); err != nil {
						return err
					}
				}
			}
			clear(a.Pending)
			continue
		}
		id := toolID(v)
		t := *d.tool
		t.merge(a.Pending[id])
		if a.First == 0 && !a.Wrote {
			if t.Write {
				a.Wrote = true
			} else if (t.Read || t.Browse) && !a.Seen[id] {
				a.Seen[id] = true
				a.Steps++
			}
		}
		if v.Phase != "completed" && v.Phase != "failed" {
			a.Pending[id] = t
			continue
		}
		delete(a.Pending, id)
		if t.Failed || !(t.Read || t.Write) {
			continue
		}
		for _, p := range t.Paths {
			if name := observedPath(a.Cwd, p); name != "" {
				a.Paths[name] = true
			}
		}
	}
	return putObservation(m.tx, "worker", w.AttemptID, m.task.ProjectID, m.now, a)
}

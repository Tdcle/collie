package collie

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// External sessions are claude / codex / agy running in an ordinary terminal
// (iTerm, VS Code, tmux, an SSH session…) rather than inside herdr. Collie
// cannot type into those terminals, but every agent keeps its conversation on
// disk, so it can show them read-only, and take one over: stop the original
// process and resume the same conversation in a herdr pane, where it becomes
// a normal agent you can talk to from anywhere.
type External struct {
	ID      string    `json:"id"` // "<kind>-<pid>", plus "@machine" on the hub
	Kind    string    `json:"kind"`
	PID     int       `json:"pid"`
	Cwd     string    `json:"cwd"`
	App     string    `json:"app,omitempty"` // the terminal it runs in
	Started time.Time `json:"started"`
	Session string    `json:"session,omitempty"`
	Title   string    `json:"title,omitempty"`
	Updated time.Time `json:"updated,omitempty"`
	Machine string    `json:"machine,omitempty"`
	Status  string    `json:"status,omitempty"` // working | idle | blocked, when the agent says
	// CanSend: a message can go to it where it runs (Claude's peer inbox, the
	// Codex daemon); otherwise ReadOnly says why.
	CanSend  bool   `json:"can_send,omitempty"`
	ReadOnly string `json:"read_only,omitempty"`
	// Live: it runs right now (a process, or a turn the app is running). A
	// desktop app's conversation is listed while it rests too.
	Live bool `json:"live"`
	// CanTakeOver: it can be continued in a herdr pane from here.
	CanTakeOver bool       `json:"can_take_over,omitempty"`
	Run         *[2]string `json:"run,omitempty"`

	path, format string
	reg          *claudeReg
	desktop      bool   // listed from a desktop app's index (desktop.go)
	via          string // "app": a message goes through the Codex App's message bus
}

type proc struct {
	pid, ppid int
	tty       string
	age       time.Duration
	args      []string
	name      string // what the process is, by its program name
}

// externalKinds maps program names to agent kinds.
var externalKinds = map[string]string{"claude": "claude", "codex": "codex", "agy": "agy", "antigravity": "agy", "pi": "pi", "pi-launcher": "pi"}

func cleanProgBase(arg string) string {
	n := strings.TrimPrefix(baseOfPath(arg), "-")
	low := strings.ToLower(n)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1", ".js", ".mjs", ".cjs"} {
		if strings.HasSuffix(low, ext) {
			return low[:len(low)-len(ext)]
		}
	}
	return low
}

// progName is the program a command line runs; for "node …/codex.js" it is
// the script.
func progName(args []string) string {
	if len(args) == 0 {
		return ""
	}
	n := cleanProgBase(args[0])
	if (n == "node" || n == "bun" || n == "deno") && len(args) > 1 {
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "-") {
				continue
			}
			return cleanProgBase(a)
		}
	}
	return n
}

// parseEtime reads ps's [[dd-]hh:]mm:ss.
func parseEtime(s string) time.Duration {
	var d, h, m, sec int
	if i := strings.IndexByte(s, '-'); i >= 0 {
		d, _ = strconv.Atoi(s[:i])
		s = s[i+1:]
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 3:
		h, _ = strconv.Atoi(parts[0])
		m, _ = strconv.Atoi(parts[1])
		sec, _ = strconv.Atoi(parts[2])
	case 2:
		m, _ = strconv.Atoi(parts[0])
		sec, _ = strconv.Atoi(parts[1])
	}
	return time.Duration(((d*24+h)*60+m)*60+sec) * time.Second
}

var shells = map[string]bool{
	"zsh": true, "bash": true, "fish": true, "sh": true, "login": true, "sudo": true, "su": true, "nu": true, "env": true, "script": true,
	"powershell": true, "pwsh": true, "cmd": true, "conhost": true, "openconsole": true,
}

var guiHostProcs = map[string]bool{
	"chatgpt": true, "sihost": true, "svchost": true, "runtimebroker": true, "applicationframehost": true,
}

// isDesktopOrHelperProc reports whether an executable/command line belongs to a
// desktop GUI app (Electron/MSIX/Squirrel/.app) or a non-interactive daemon
// rather than an interactive terminal agent CLI.
func isDesktopOrHelperProc(kind string, args []string) bool {
	if len(args) == 0 {
		return false
	}
	exe := strings.ToLower(strings.ReplaceAll(args[0], `\`, "/"))
	switch {
	case strings.Contains(exe, "/windowsapps/openai.codex"),
		strings.Contains(exe, "/windowsapps/anthropic"),
		strings.Contains(exe, "/appdata/local/anthropicclaude/"),
		strings.Contains(exe, "/appdata/local/programs/claude/"),
		strings.Contains(exe, "/appdata/local/programs/antigravity/antigravity.exe"),
		strings.Contains(exe, "/programs/antigravity/antigravity.exe"),
		strings.Contains(exe, ".app/contents/macos/"),
		strings.Contains(exe, ".app/contents/frameworks/"):
		return true
	}
	for i := 1; i < len(args); i++ {
		a := args[i]
		al := strings.ToLower(a)
		switch {
		case strings.HasPrefix(al, "--type="), // Electron / Chromium helper process
			strings.HasPrefix(al, "--utility-sub-type="),
			strings.HasPrefix(al, "--squirrel-"),
			strings.HasPrefix(al, "-psn_"):
			return true
		case kind == "codex" && (a == "app-server" || a == "mcp-server" || a == "exec" || a == "cloud" || a == "completion"):
			return true
		case kind == "claude" && (a == "-p" || a == "--print" || a == "--output-format" || strings.HasPrefix(a, "--output-format=") || a == "mcp"):
			return true
		case kind == "pi" && (a == "-p" || a == "--print" || a == "--list-models" || a == "--export" || a == "--mode" || strings.HasPrefix(a, "--mode=") || a == "auth" || a == "mcp" || a == "install" || a == "update"):
			return true
		case a == "--version" || a == "-v" || a == "-V" || a == "--help" || a == "-h":
			return true
		}
	}
	return false
}

// terminalApp names what an agent process runs in, from its ancestors.
func terminalApp(ps map[int]*proc, p *proc) (app string, inHerdr bool) {
	sawShell := false
	for q, n := ps[p.ppid], 0; q != nil && n < 30; q, n = ps[q.ppid], n+1 {
		name := strings.ToLower(q.name)
		if strings.HasPrefix(name, "herdr") {
			return "", true
		}
		if shells[name] {
			sawShell = true
		}
		if guiHostProcs[name] && !sawShell {
			return "", true // desktop app host (e.g. ChatGPT / MSIX), listed by desktopSessions
		}
		if app == "" && !shells[name] && externalKinds[name] == "" {
			app = q.name
			switch {
			case strings.HasPrefix(name, "sshd"):
				app = "SSH"
			case strings.HasPrefix(name, "tmux"):
				app = "tmux"
			case strings.HasPrefix(name, "cursor"):
				app = "Cursor"
			case strings.HasPrefix(name, "windsurf"):
				app = "Windsurf"
			case strings.HasPrefix(name, "code") || strings.Contains(name, "electron"):
				app = "VS Code"
			case name == "iterm2":
				app = "iTerm2"
			case name == "windowsterminal":
				app = "Windows Terminal"
			case strings.HasPrefix(name, "wezterm"):
				app = "WezTerm"
			case name == "alacritty":
				app = "Alacritty"
			case name == "mintty":
				app = "Git Bash"
			case name == "explorer":
				app = "终端"
			}
		}
		if q.ppid <= 1 || q.ppid == q.pid {
			break
		}
	}
	return app, false
}

// externalCache keeps discovery cheap when several viewers poll.
var externalCache struct {
	sync.Mutex
	at   time.Time
	list []*External
}

// externalSessions finds interactive agents on this machine outside herdr.
func (s *Server) externalSessions() []*External {
	externalCache.Lock()
	defer externalCache.Unlock()
	if time.Since(externalCache.at) < 4*time.Second && externalCache.list != nil {
		return externalCache.list
	}
	ps, err := listProcs()
	if err != nil {
		return []*External{}
	}
	var cands []*proc
	listed := map[string]bool{}
	for _, p := range ps {
		kind := externalKinds[p.name]
		if kind == "" || isDesktopOrHelperProc(kind, p.args) {
			continue
		}
		// Even a wrapper child or a herdr process can own a CLI transcript.
		if kind == "agy" {
			if id := agyConversationArg(p.args); conversationRe.MatchString(id) {
				listed[sessionExcludeKey(kind, id)] = true
			}
		}
		if p.tty == "" || strings.HasPrefix(p.tty, "?") {
			continue
		}
		// One agent can be a wrapper plus its real process; keep the outer one.
		if parent := ps[p.ppid]; parent != nil && externalKinds[parent.name] == kind && !isDesktopOrHelperProc(kind, parent.args) {
			continue
		}
		cands = append(cands, p)
	}
	pids := make([]int, 0, len(cands))
	for _, p := range cands {
		pids = append(pids, p.pid)
	}
	cwds := cwdOf(pids)
	now := time.Now()
	list := []*External{}
	// Claude registers each interactive process (maybe a wrapper's child).
	regs := s.claudeRegs()
	regOf := map[int]*claudeReg{}
	for pid, r := range regs {
		for q, n := ps[pid], 0; q != nil && n < 4; q, n = ps[q.ppid], n+1 {
			if externalKinds[q.name] == "claude" {
				regOf[q.pid] = r
			}
		}
	}
	used := map[int]bool{}
	var candidates, codex []*External
	for _, p := range cands {
		app, inHerdr := terminalApp(ps, p)
		if r := regOf[p.pid]; r != nil {
			used[r.PID] = true
		}
		if inHerdr {
			continue
		}
		if r := regOf[p.pid]; r != nil && strings.HasPrefix(r.Entrypoint, "claude-desktop") {
			continue // listed by desktopSessions
		}
		kind := externalKinds[p.name]
		cwd := cwds[p.pid]
		if cwd == "" && regOf[p.pid] != nil {
			cwd = regOf[p.pid].Cwd
		}
		if isWindowsPath(cwd) {
			cwd = winClean(cwd)
		}
		if strings.Contains(strings.ToLower(strings.ReplaceAll(cwd, `\`, "/")), "/windowsapps/") {
			continue // MSIX package working directory: desktop app, not a user terminal
		}
		e := &External{ID: fmt.Sprintf("%s-%d", kind, p.pid), Kind: kind, PID: p.pid, Cwd: cwd, App: app, Started: now.Add(-p.age), Live: true}
		e.reg = regOf[p.pid]
		if kind == "codex" {
			codex = append(codex, e)
		} else {
			s.locateExternal(e, p)
		}
		candidates = append(candidates, e)
	}
	locateExternalCodex(codex, s.scanCodexRollouts)
	for _, e := range candidates {
		p := ps[e.PID]
		app := e.App
		// On Windows, Toolhelp32 cannot distinguish a hidden daemon/GUI helper
		// from a console process by POSIX tty alone. If a process has been up
		// for over 2 minutes with no transcript, session id, or registration,
		// and isn't inside a known terminal app, skip the empty ghost entry.
		if p.tty == "console" && e.path == "" && e.Session == "" && e.reg == nil && p.age > 2*time.Minute &&
			app != "Windows Terminal" && app != "WezTerm" && app != "Alacritty" && app != "Git Bash" && app != "VS Code" && app != "Cursor" && app != "Windsurf" && app != "SSH" {
			continue
		}
		s.reachable(e)
		if e.path != "" {
			if e.Updated.IsZero() {
				if fi, err := os.Stat(e.path); err == nil {
					e.Updated = fi.ModTime()
				}
			}
			e.Title = firstUserLine(e.path, e.format)
		}
		e.CanTakeOver = e.Session != ""
		if e.Session != "" {
			listed[sessionExcludeKey(e.Kind, e.Session)] = true
		}
		list = append(list, e)
	}
	// The desktop apps' conversations, running or resting (desktop.go).
	list = append(list, s.desktopSessions(regs, listed, now)...)
	// Collie's own workers (a herdr pane while they run, its history after)
	// are listed as Collie's, not as the computer's other sessions.
	kept := list[:0]
	for _, e := range list {
		if !collieSession(e.Title) {
			kept = append(kept, e)
		}
	}
	list = kept
	sortSessions(list)
	externalCache.at, externalCache.list = time.Now(), list
	return list
}

// reachable works out whether a message can reach e where it runs.
func (s *Server) reachable(e *External) {
	switch e.Kind {
	case "claude":
		if e.reg == nil {
			e.ReadOnly = "找不到这个 Claude 会话的登记信息，只能看"
			return
		}
		e.Status = e.reg.state()
		if e.Session == "" {
			e.Session = e.reg.SessionID
		}
		e.CanSend, e.ReadOnly = e.reg.canSend()
	case "codex":
		if e.Session == "" {
			e.ReadOnly = "这个 Codex 还没开始对话：先在那边说第一句，之后就能从这里发消息"
			return
		}
		ids, err := s.codexLoaded()
		switch {
		case err != nil:
			e.ReadOnly = err.Error()
		case !ids[e.Session]:
			e.ReadOnly = "这个 Codex 会话没有在共享后台里运行（旧版本，或用了独立的后台），只能看"
		default:
			e.CanSend = true
		}
	case "pi":
		e.ReadOnly = "Pi 不支持从外面发消息；要对话可以在 herdr 里接管"
	default:
		e.ReadOnly = "Antigravity 不支持从外面发消息；要对话可以在 herdr 里接管"
	}
}

var conversationRe = regexp.MustCompile(`^[0-9a-f-]{16,}$`)

// locateExternal finds the conversation file an external agent is writing.
func (s *Server) locateExternal(e *External, p *proc) {
	since := e.Started.Add(-5 * time.Second)
	switch e.Kind {
	case "claude":
		root := envOr("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude"))
		// Claude Code registers each interactive process with its session id.
		var reg struct {
			SessionID string `json:"sessionId"`
		}
		if b, err := os.ReadFile(filepath.Join(root, "sessions", strconv.Itoa(p.pid)+".json")); err == nil && json.Unmarshal(b, &reg) == nil && reg.SessionID != "" {
			e.Session = reg.SessionID
			if m, _ := filepath.Glob(filepath.Join(root, "projects", "*", reg.SessionID+".jsonl")); len(m) > 0 {
				e.path, e.format = m[0], "claude"
				return
			}
		}
		if e.Cwd != "" {
			slug := claudeProjectSlug(e.Cwd)
			if f := newestSince(filepath.Join(root, "projects", slug, "*.jsonl"), since); f != "" {
				e.path, e.format = f, "claude"
				e.Session = strings.TrimSuffix(filepath.Base(f), ".jsonl")
			}
		}
	case "agy":
		brain := filepath.Join(s.agyCLIHome(), "brain")
		if id := agyConversationArg(p.args); conversationRe.MatchString(id) {
			e.Session, e.path, e.format = id, s.agyTranscriptByID(brain, id), "agy"
			return
		}
		if e.Cwd == "" {
			return
		}
		index := agyWorkspaces(filepath.Dir(brain))
		var bestAt time.Time
		for id, wss := range index {
			match := false
			for _, w := range wss {
				match = match || samePath(w, e.Cwd)
			}
			if !match {
				continue
			}
			f := filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
			fi, err := os.Stat(f)
			if err != nil || fi.ModTime().Before(since) || fi.ModTime().Before(bestAt) {
				continue
			}
			e.Session, e.path, e.format, bestAt = id, f, "agy", fi.ModTime()
		}
	case "pi":
		if id := piSessionArg(p.args); id != "" {
			e.Session, e.format = id, "pi"
			if f := s.findPiTranscriptByID(id); f != "" {
				e.path = f
				return
			}
		}
		if slug := piCwdSlug(e.Cwd); slug != "" {
			if f := newestSince(filepath.Join(piSessionsDir(s.home), slug, "*.jsonl"), since); f != "" {
				e.path, e.format = f, "pi"
				if id, _, _ := piSessionMeta(f); id != "" {
					e.Session = id
				} else {
					e.Session = sessionID("path", f)
				}
			}
		}
	}
}

type codexRollout struct {
	path, id string
	updated  time.Time
	order    int
}

// Break mtime ties in glob order (last lexicographical path wins), matching
// the original per-process search even when walking in reverse-date order.
func (r codexRollout) newer(s codexRollout) bool {
	if s.path == "" {
		return r.path != ""
	}
	return r.updated.After(s.updated) || (r.updated.Equal(s.updated) && r.order < s.order)
}

func isASCIIFixedDigits(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < n; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func sortDirEntriesByName(entries []os.DirEntry) {
	if len(entries) <= 1 {
		return
	}
	sorted := true
	for i := 1; i < len(entries); i++ {
		if entries[i-1].Name() > entries[i].Name() {
			sorted = false
			break
		}
	}
	if !sorted {
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
	}
}

// walkCodexRolloutsRecent traverses <root>/sessions/YYYY/MM/DD/rollout-*.jsonl
// in reverse lexicographical (newest-first) order using per-level ReadDir calls.
// When since is non-zero, year/month/day directories strictly earlier than
// (since - 24h) in UTC are skipped without descending into historical trees.
// Returning false from fn stops the walk immediately.
func walkCodexRolloutsRecent(root string, since time.Time, fn func(path string, entry os.DirEntry) bool) {
	if root == "" || fn == nil {
		return
	}
	sessionsRoot := filepath.Join(root, "sessions")
	hasFloor := !since.IsZero()
	var minY, minM, minD string
	if hasFloor {
		floor := since.UTC().Add(-24 * time.Hour)
		minY = fmt.Sprintf("%04d", floor.Year())
		minM = fmt.Sprintf("%02d", int(floor.Month()))
		minD = fmt.Sprintf("%02d", floor.Day())
	}

	years, err := os.ReadDir(sessionsRoot)
	if err != nil {
		return
	}
	sortDirEntriesByName(years)
	for yi := len(years) - 1; yi >= 0; yi-- {
		ye := years[yi]
		if !ye.IsDir() && ye.Type()&fs.ModeSymlink == 0 {
			continue
		}
		yName := ye.Name()
		if hasFloor && isASCIIFixedDigits(yName, 4) && yName < minY {
			continue
		}
		yDir := filepath.Join(sessionsRoot, yName)
		months, err := os.ReadDir(yDir)
		if err != nil {
			continue
		}
		sortDirEntriesByName(months)
		for mi := len(months) - 1; mi >= 0; mi-- {
			me := months[mi]
			if !me.IsDir() && me.Type()&fs.ModeSymlink == 0 {
				continue
			}
			mName := me.Name()
			if hasFloor && yName == minY && isASCIIFixedDigits(mName, 2) && mName < minM {
				continue
			}
			mDir := filepath.Join(yDir, mName)
			days, err := os.ReadDir(mDir)
			if err != nil {
				continue
			}
			sortDirEntriesByName(days)
			for di := len(days) - 1; di >= 0; di-- {
				de := days[di]
				if !de.IsDir() && de.Type()&fs.ModeSymlink == 0 {
					continue
				}
				dName := de.Name()
				if hasFloor && yName == minY && mName == minM && isASCIIFixedDigits(dName, 2) && dName < minD {
					continue
				}
				dDir := filepath.Join(mDir, dName)
				files, err := os.ReadDir(dDir)
				if err != nil {
					continue
				}
				sortDirEntriesByName(files)
				for fi := len(files) - 1; fi >= 0; fi-- {
					fe := files[fi]
					if fe.IsDir() {
						continue
					}
					name := fe.Name()
					if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
						continue
					}
					if !fn(filepath.Join(dDir, name), fe) {
						return
					}
				}
			}
		}
	}
}

type codexRolloutIndex struct {
	posix, windows, asWindows map[string]codexRollout
}

func (s *Server) scanCodexRollouts(since time.Time) codexRolloutIndex {
	index := codexRolloutIndex{
		posix:     make(map[string]codexRollout),
		windows:   make(map[string]codexRollout),
		asWindows: make(map[string]codexRollout),
	}
	order := 0
	walkCodexRolloutsRecent(s.codexHome(), since, func(f string, d os.DirEntry) bool {
		order++
		var fi os.FileInfo
		var err error
		if d != nil && d.Type()&fs.ModeSymlink == 0 {
			fi, err = d.Info()
		} else {
			fi, err = os.Stat(f)
		}
		if err != nil || fi.ModTime().Before(since) {
			return true
		}
		id, cwd := codexMeta(f)
		r := codexRollout{f, id, fi.ModTime(), order}
		win := windowsPathKey(cwd)
		if r.newer(index.asWindows[win]) {
			index.asWindows[win] = r
		}
		byDir, key := index.windows, win
		if !isWindowsPath(cwd) {
			byDir, key = index.posix, posixPathKey(cwd)
		}
		if r.newer(byDir[key]) {
			byDir[key] = r
		}
		return true
	})
	return index
}

// samePath uses Windows rules when either side is a Windows path. In
// particular //host/share can match a backslash UNC path, while two POSIX
// paths still compare case-sensitively.
func (index codexRolloutIndex) latest(cwd string) codexRollout {
	if isWindowsPath(cwd) {
		return index.asWindows[windowsPathKey(cwd)]
	}
	r := index.posix[posixPathKey(cwd)]
	if w := index.windows[windowsPathKey(cwd)]; w.newer(r) {
		return w
	}
	return r
}

func locateExternalCodex(sessions []*External, scan func(time.Time) codexRolloutIndex) {
	if len(sessions) == 0 {
		return
	}
	const slack = 5 * time.Second
	oldest := sessions[0].Started
	for _, e := range sessions[1:] {
		if e.Started.Before(oldest) {
			oldest = e.Started
		}
	}
	index := scan(oldest.Add(-slack))
	for _, e := range sessions {
		if r := index.latest(e.Cwd); r.path != "" && !r.updated.Before(e.Started.Add(-slack)) {
			e.path, e.format, e.Session, e.Updated = r.path, "codex", r.id, r.updated
		}
	}
}

func newestSince(glob string, since time.Time) string {
	files, _ := filepath.Glob(glob)
	var best string
	var at time.Time
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && !fi.ModTime().Before(since) && fi.ModTime().After(at) {
			best, at = f, fi.ModTime()
		}
	}
	return best
}

// codexMeta reads a rollout's session id and cwd from its first line.
func codexMeta(path string) (id, cwd string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	line, _ := r.ReadBytes('\n')
	var m struct {
		Payload struct {
			ID  string `json:"id"`
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	json.Unmarshal(line, &m)
	return m.Payload.ID, m.Payload.Cwd
}

// externalByID looks a session up in a list at most a few seconds old.
func (s *Server) externalByID(id string) *External {
	for _, e := range s.externalSessions() {
		if e.ID == id {
			return e
		}
	}
	return nil
}

// viewableByID is for reading only: the list the page just showed is almost
// always still there, so use it rather than look at every process again.
func (s *Server) viewableByID(id string) *External {
	externalCache.Lock()
	cached, at := externalCache.list, externalCache.at
	externalCache.Unlock()
	if time.Since(at) < time.Minute {
		for _, e := range cached {
			if e.ID == id {
				return e
			}
		}
	}
	for _, e := range s.externalSessions() {
		if e.ID == id {
			return e
		}
	}
	return nil
}

// ---------------------------------------------------------------- HTTP

// listExternal answers for this machine; the hub adds every connected node's.
func (s *Server) listExternal(w http.ResponseWriter, r *http.Request) {
	var sessions []*External
	if s.node {
		sessions = s.externalSessions()
	} else {
		sessions = s.collectAllExternal(false)
	}
	if sessions == nil {
		sessions = []*External{}
	}
	raw, _ := json.Marshal(sessions)
	sum := sha256.Sum256(raw)
	etag := hex.EncodeToString(sum[:8])
	want := strings.Trim(r.URL.Query().Get("etag"), `"`)
	if want == "" {
		want = strings.Trim(r.URL.Query().Get("hash"), `"`)
	}
	if want != "" && want == etag {
		writeJSON(w, 200, map[string]any{"unchanged": true, "etag": etag, "hash": etag})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(`{"etag":"` + etag + `","hash":"` + etag + `","sessions":`))
	_, _ = w.Write(raw)
	_, _ = w.Write([]byte(`}`))
}

func (s *Server) collectAllExternal(forceFresh bool) []*External {
	all := append([]*External{}, s.externalSessions()...)
	if s.node {
		return all
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, m := range s.allMachines() {
		if m.Local {
			continue
		}
		if !m.Online {
			all = append(all, s.offlineExternalSnapshot(m.ID)...)
			continue
		}
		if !forceFresh {
			if cached, fresh := remoteExternal.get(m.ID); cached != nil {
				all = append(all, cached...)
				if !fresh {
					go s.refreshRemoteExternal(m)
				}
				continue
			}
		}
		wg.Add(1)
		go func(m Machine) {
			defer wg.Done()
			got := s.refreshRemoteExternal(m)
			mu.Lock()
			all = append(all, got...)
			mu.Unlock()
		}(m)
	}
	wg.Wait()
	if s.sup != nil {
		all = s.sup.engineSessions(all)
	}
	sortSessions(all)
	return all
}

func (s *Server) externalLastMessage(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil || e.path == "" {
		writeJSON(w, 404, map[string]any{"error": "not found"})
		return
	}
	tr := s.newChainedTranscript(e.path, e.format)
	tr.openTail()
	tr.update()
	msgs := tr.view()
	var reply, userQ string
	for i := len(msgs) - 1; i >= 0; i-- {
		if reply == "" && ((msgs[i].Kind == "assistant" && msgs[i].Phase != "reasoning") || msgs[i].Kind == "ask") {
			reply = formatMessageSummary(msgs[i])
		} else if reply != "" && msgs[i].Kind == "user" {
			userQ = msgs[i].Text
			break
		}
	}
	writeJSON(w, 200, map[string]any{"text": reply, "user": userQ})
}

// remoteExternal is the hub's last copy of each computer's session list.
var remoteExternal = &remoteLists{m: map[string]*remoteList{}}

type remoteLists struct {
	sync.Mutex
	m map[string]*remoteList
}

type remoteList struct {
	at   time.Time
	list []*External
	busy bool
}

const (
	remoteFresh = 2 * time.Second  // younger copies are served as they are
	remoteStale = 60 * time.Second // older ones are not served at all
)

// get: the copy (nil if there is none or it is too old) and whether it is fresh.
func (r *remoteLists) get(machine string) ([]*External, bool) {
	r.Lock()
	defer r.Unlock()
	c := r.m[machine]
	if c == nil || c.list == nil || time.Since(c.at) > remoteStale {
		return nil, false
	}
	return c.list, time.Since(c.at) < remoteFresh || c.busy
}

// refreshRemoteExternal asks a computer for its sessions and keeps the answer.
func (s *Server) refreshRemoteExternal(m Machine) []*External {
	r := remoteExternal
	r.Lock()
	c := r.m[m.ID]
	if c == nil {
		c = &remoteList{}
		r.m[m.ID] = c
	}
	if c.busy {
		list := c.list
		r.Unlock()
		return list
	}
	c.busy = true
	r.Unlock()
	list := s.fetchRemoteExternal(m)
	r.Lock()
	c.busy = false
	if list != nil {
		c.at, c.list = time.Now(), list
	}
	r.Unlock()
	if list != nil {
		s.saveExternalSnapshot(m.ID, list)
	}
	return list
}

func (s *Server) saveExternalSnapshot(machine string, list []*External) {
	if machine == "" || s.sup == nil || s.sup.db == nil {
		return
	}
	b, err := json.Marshal(list)
	if err != nil {
		return
	}
	_, _ = s.sup.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, "ext_snapshot:"+machine, string(b))
}

func (s *Server) offlineExternalSnapshot(machine string) []*External {
	if machine == "" {
		return nil
	}
	var src []*External
	remoteExternal.Lock()
	if c := remoteExternal.m[machine]; c != nil && len(c.list) > 0 {
		src = c.list
	}
	remoteExternal.Unlock()
	if len(src) == 0 && s.sup != nil && s.sup.db != nil {
		var raw string
		if s.sup.db.QueryRow(`SELECT v FROM kv WHERE k=?`, "ext_snapshot:"+machine).Scan(&raw) == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &src)
		}
	}
	if len(src) == 0 {
		return nil
	}
	out := make([]*External, 0, len(src))
	for _, e := range src {
		if e == nil {
			continue
		}
		cp := *e
		cp.Live = false
		cp.Status = ""
		cp.CanSend = false
		cp.CanTakeOver = false
		out = append(out, &cp)
	}
	return out
}

func (s *Server) fetchRemoteExternal(m Machine) []*External {
	client, err := s.herdr.Client(m.ID)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://node/api/external", nil)
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var body struct {
		Sessions []*External `json:"sessions"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return nil
	}
	for _, e := range body.Sessions {
		if e.Kind == "gemini" {
			e.CanSend, e.CanTakeOver, e.ReadOnly = false, false, "该 CLI 已停用"
		}
		e.ID, e.Machine = join(e.ID, m.ID), m.ID
	}
	if body.Sessions == nil {
		body.Sessions = []*External{}
	}
	return body.Sessions
}

// streamExternal follows an external agent's conversation, read-only.
func (s *Server) streamExternal(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil {
		writeJSON(w, 404, map[string]any{"error": "这个会话已经结束了"})
		return
	}
	sse, ok := newSSE(w)
	if !ok {
		return
	}
	s.activeSSE.Add(1)
	defer s.activeSSE.Add(-1)
	send := func(ev string, v any) bool { b, _ := json.Marshal(v); return sse.send(ev, b) == nil }
	if !send("meta", map[string]any{"structured": e.path != ""}) {
		return
	}
	var tr *transcript
	var ms msgSync
	if e.path != "" {
		tr = s.newChainedTranscript(e.path, e.format)
		tr.openTail()
	}
	first, beat := true, time.Now()
	checked := time.Now()
	lastExtSt := ""
	lastStreamSig := ""
	lastCanSend := e.CanSend
	codexLiveState := func(p string) (live bool, st string, canSend bool) {
		running := codexTurnRunning(p)
		asking := codexHasOpenQuestion(p)
		if asking {
			st = "blocked"
		} else if running {
			st = "working"
		}
		live = running || asking
		canSend = e.CanSend
		if e.desktop && isCodexApp(e.App) && s.codexDaemonSock() != "" {
			if !running {
				canSend = true
			} else if s.codexDaemonHas(e.Session) {
				canSend = true
			} else if e.via == "bg" {
				canSend = false
			}
		}
		return live, st, canSend
	}
	if e.Kind == "codex" && e.Session != "" && (e.path == "" || !codexTurnRunning(e.path)) {
		go s.codexMarkThreadRead(context.Background(), e.Session)
	}
	if e.desktop && e.Kind == "codex" && e.path != "" {
		if live, st, cs := codexLiveState(e.path); live || cs != lastCanSend {
			lastExtSt, lastCanSend = st, cs
			_ = send("status", map[string]any{"live": live, "status": st, "can_send": cs})
		}
	}
	for {
		if tr != nil && (tr.update() || first) {
			if p := ms.patch(tr); p != nil {
				if !send("patch", p) {
					return
				}
				beat = time.Now()
			}
		}
		first = false
		if e.Kind == "codex" && e.Session != "" {
			stxt, sphase := getCodexStreamSnapshot(e.Session)
			if stxt != "" && tr != nil {
				wantC := compactNoSpace(stxt)
				msgs := tr.view()
				for k := len(msgs) - 1; k >= 0; k-- {
					if msgs[k].Kind == "user" {
						break
					}
					if msgs[k].Kind == "assistant" {
						gotC := compactNoSpace(msgs[k].Text)
						if gotC != "" && (gotC == wantC || strings.HasPrefix(gotC, wantC) || strings.HasSuffix(gotC, wantC)) {
							stxt = ""
							break
						}
					}
				}
			}
			sig := sphase + "|" + stxt
			if sig != lastStreamSig {
				lastStreamSig = sig
				if !send("streaming", map[string]any{"text": stxt, "phase": sphase}) {
					return
				}
				beat = time.Now()
			}
		}
		if time.Since(checked) >= time.Second {
			checked = time.Now()
			if !e.desktop && !alive(e.PID) {
				send("gone", map[string]any{})
				return
			}
			if e.desktop && e.Kind == "codex" && e.path != "" {
				live, st, cs := codexLiveState(e.path)
				if st != lastExtSt || cs != lastCanSend {
					prevSt := lastExtSt
					lastExtSt, lastCanSend = st, cs
					_ = send("status", map[string]any{"live": live, "status": st, "can_send": cs})
					beat = time.Now()
					if prevSt == "working" && st != "working" && e.Session != "" {
						go s.codexMarkThreadRead(context.Background(), e.Session)
					}
				}
			}
		}
		if time.Since(beat) > 15*time.Second {
			sse.comment()
			beat = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (s *Server) codexThreadWriterLocked(session string) bool {
	if session == "" || strings.ContainsAny(session, `/\*?[`) {
		return false
	}
	lockPath := filepath.Join(s.codexHome(), "thread-writer-locks", session+".lock")
	if !isFile(lockPath) {
		return false
	}
	return isFileLockedByOtherProcess(lockPath)
}

// tryClearCodexWriterLock clears a Codex thread-writer-lock file if possible
// (e.g. on Windows where Codex Desktop holds an idle handle with FILE_SHARE_DELETE)
// so Collie can run a turn directly in the exact same conversation without forking.
func (s *Server) tryClearCodexWriterLock(session string) bool {
	if session == "" || strings.ContainsAny(session, `/\*?[`) {
		return false
	}
	if p, _ := s.findCodexRolloutSingle(session); p != "" && codexTurnRunning(p) {
		return false // never steal a lock while a turn is actively running
	}
	lockPath := filepath.Join(s.codexHome(), "thread-writer-locks", session+".lock")
	if !isFile(lockPath) {
		return false
	}
	if os.Remove(lockPath) == nil {
		return true
	}
	return false
}

func (s *Server) checkCodexLock(w http.ResponseWriter, r *http.Request) {
	sess := strings.TrimSpace(r.URL.Query().Get("session"))
	writeJSON(w, 200, map[string]any{"locked": s.codexThreadWriterLocked(sess)})
}

func (s *Server) isCodexSessionLockedOn(ctx context.Context, machine, session string) bool {
	if session == "" {
		return false
	}
	if machine == "" {
		return s.codexThreadWriterLocked(session)
	}
	client, err := s.herdr.Client(machine)
	if err != nil {
		return false
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(qctx, "GET", "http://node/api/codex/lock?session="+url.QueryEscape(session), nil)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var body struct {
		Locked bool `json:"locked"`
	}
	return json.NewDecoder(resp.Body).Decode(&body) == nil && body.Locked
}

// takeOverExternal stops an external agent (if live) and resumes its
// conversation in a new herdr workspace on the same machine, optionally
// sending an initial user prompt right away.
func (s *Server) takeOverExternal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Prompt string `json:"prompt"`
		Label  string `json:"label"`
		Model  string `json:"model"`
		Effort string `json:"effort"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	}
	if !modelNameRe.MatchString(body.Model) || !modelNameRe.MatchString(body.Effort) {
		writeJSON(w, 400, map[string]any{"error": "invalid model or effort"})
		return
	}
	id := r.PathValue("id")
	if strings.HasPrefix(id, "ag-cli-") {
		if _, busy := s.agyResuming.LoadOrStore(id, true); busy {
			writeJSON(w, 409, map[string]any{"error": "正在恢复这个会话"})
			return
		}
		defer s.agyResuming.Delete(id)
		s.invalidateExternalCaches()
		defer s.invalidateExternalCaches()
	}
	e := s.externalByID(id)
	if e == nil {
		writeJSON(w, 404, map[string]any{"error": "这个会话已经结束了"})
		return
	}
	if e.App == appAgyCLI && !e.CanTakeOver {
		writeJSON(w, 409, map[string]any{"error": e.ReadOnly})
		return
	}
	if e.Session == "" || e.Cwd == "" {
		writeJSON(w, 409, map[string]any{"error": "找不到这个会话的记录或目录，无法继续对话"})
		return
	}
	args := resumeArgs(e.Kind, e.Session)
	if len(args) == 0 {
		writeJSON(w, 409, map[string]any{"error": "暂不支持继续这种类型的会话"})
		return
	}
	if e.Kind == "codex" && s.codexThreadWriterLocked(e.Session) {
		_ = s.tryClearCodexWriterLock(e.Session)
	}
	args = append(modelArgs(e.Kind, body.Model, body.Effort), args...)
	if e.Live && !e.CanTakeOver {
		writeJSON(w, 409, map[string]any{"error": "这个会话正在 " + e.App + " 里执行，请等它当前步骤跑完后再发消息"})
		return
	}
	// Two processes writing one conversation would garble it: stop the
	// original first, the way Ctrl-C would, and give it a moment to save.
	if e.PID > 0 && !stopProcess(e.PID) {
		writeJSON(w, 409, map[string]any{"error": "原来的进程没有退出（PID " + strconv.Itoa(e.PID) + "），请先关闭原终端里的会话"})
		return
	}
	cwd := s.expand(e.Cwd)
	if e.App == appAgyCLI {
		cwd = e.Cwd
		if issue := s.agyCLIResumeIssue(e.Session, cwd); issue != "" {
			writeJSON(w, 409, map[string]any{"error": issue})
			return
		}
	} else if !isDir(cwd) {
		cwd = s.home
	}
	externalCache.Lock()
	externalCache.at = time.Time{}
	externalCache.Unlock()
	forgetDesktopRows()
	name := s.freeName(r.Context(), e.Kind)
	if !nameRe.MatchString(name) {
		name = e.Kind + "-" + strings.SplitN(e.Session, "-", 2)[0]
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = strings.TrimSpace(e.Title)
	}
	if label == "" {
		label = name
	}
	if len([]rune(label)) > 48 {
		label = string([]rune(label)[:48])
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	pane, ws, err := s.startAgent(ctx, "", kinds[e.Kind], name, cwd, label, args)
	var he *HerdrError
	if err != nil && !(errors.As(err, &he) && he.Code == "agent_not_ready") {
		fail(w, err)
		return
	}
	if pane != "" {
		local, _ := split(pane)
		s.herdr.RememberSession(local, e.Session)
	}
	if pane != "" && (body.Model != "" || body.Effort != "") {
		s.herdr.RememberRun(pane, body.Model, body.Effort)
	} else if pane != "" && e.Run != nil {
		s.herdr.RememberRun(pane, e.Run[0], e.Run[1])
	}
	var warn string
	if p := strings.TrimSpace(body.Prompt); p != "" && pane != "" {
		if perr := s.waitIdleAndPrompt(ctx, pane, cwd, p, 25*time.Second); perr != nil {
			warn = "会话已连接，但消息发送失败：" + perr.Error()
		}
	}
	out := map[string]any{"pane_id": pane, "workspace_id": ws, "name": name}
	if warn != "" {
		out["warning"] = warn
	}
	writeJSON(w, 200, out)
}

// sortSessions puts running sessions first, then the most recently active.
func sortSessions(list []*External) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Live != list[j].Live {
			return list[i].Live
		}
		return lastActive(list[i]).After(lastActive(list[j]))
	})
}

func lastActive(e *External) time.Time {
	if e.Updated.After(e.Started) {
		return e.Updated
	}
	return e.Started
}

// collieSession: a conversation Collie started, recognised by its first
// message (a worker's brief, or the event batches Collie delivers).
func collieSession(title string) bool {
	t := strings.TrimSpace(title)
	return strings.HasPrefix(t, "[collie]") || strings.HasPrefix(t, "You are worker ")
}

// revealExternal brings the session up in the app it runs in, on this
// computer: Claude's desktop app opens it where it waits for you (its own
// dialogs can only be answered there), the Codex App opens the thread.
func (s *Server) revealExternal(w http.ResponseWriter, r *http.Request) {
	e := s.viewableByID(r.PathValue("id"))
	if e == nil {
		writeJSON(w, 404, map[string]any{"error": "这个会话已经结束了"})
		return
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		writeJSON(w, 409, map[string]any{"error": "只能在桌面电脑上打开 " + e.App})
		return
	}
	var link string
	switch {
	case e.Kind == "claude" && strings.HasPrefix(e.ID, "cd-"):
		link = "claude://code/needs-input?source=collie&session=" + url.QueryEscape("local_"+strings.TrimPrefix(e.ID, "cd-"))
	case e.Kind == "codex" && (e.via == "app" || e.desktop) && e.Session != "":
		link = "codex://threads/" + url.PathEscape(e.Session)
	default:
		writeJSON(w, 409, map[string]any{"error": "这个会话没法从这里在 " + e.App + " 里打开"})
		return
	}
	if err := openURL(r.Context(), link); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

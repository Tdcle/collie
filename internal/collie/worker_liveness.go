package collie

import (
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	// bareShellLineRe matches Unix shell prompts (user@host:~$, $, %, #) AND
	// native Windows prompts (PS C:\Users\dev>, C:\Users\dev>) and shell errors.
	bareShellLineRe = regexp.MustCompile(`(?i)(?:^[\w.-]+@[\w.-]+:[^$%#\n]*[$%#]\s*$|^[$%#]\s*$|^PS\s+[a-z]:\\[^>]*>\s*$|^[a-z]:\\[^>]*>\s*$|\bcommand not found\b|\bsuspended\s+\(tty\b|\bis not recognized as (?:an internal or external command|the name of a cmdlet)\b)`)
	shellNamesSet   = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "fish": true,
		"dash": true, "ksh": true, "tcsh": true, "csh": true,
		"login": true, "tmux": true,
		// Windows native shells
		"cmd": true, "cmd.exe": true,
		"powershell": true, "powershell.exe": true,
		"pwsh": true, "pwsh.exe": true,
	}

	activeInterruptCueRe = regexp.MustCompile(`(?i)\besc\s+to\s+(?:interrupt|cancel)\b`)
	idleFooterLineRe     = regexp.MustCompile(`(?i)\?\s*for shortcuts\b|\bshift\+tab to cycle\b|⏎\s*send\b|\bbypass permissions on\b|\baccept edits on\b|\bplan mode on\b|\bauto mode on\b`)
)

func canonicalSessionKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if canon, ok := kinds[k]; ok {
		return canon
	}
	return k
}

func isHubSystemName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == routerName || n == "dream" || strings.HasPrefix(n, "collie-")
}

func hasWorkingSpinnerTitle(title string) bool {
	for _, r := range strings.TrimSpace(title) {
		if (r >= 0x2801 && r <= 0x28ff) || (r >= 0x25d0 && r <= 0x25d5) {
			return true
		}
		return false
	}
	return false
}

func screenLooksActivelyWorking(screen string) bool {
	for _, l := range bottomNonEmptyLines(screen, 8) {
		if activeInterruptCueRe.MatchString(l) {
			return true
		}
	}
	return false
}

func isActiveAgentStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "working", "idle", "done", "blocked", "waiting":
		return true
	}
	return false
}

// titleLooksLikeAgent reports whether a pane's terminal title still reflects an
// active agent TUI or command (rather than a bare shell prompt title like
// "user@host:/path" or "C:\Windows\System32\cmd.exe").
func titleLooksLikeAgent(title, workerKind string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	if hasWorkingSpinnerTitle(t) {
		return true
	}
	trimmed := strings.TrimSpace(strings.TrimLeft(t, "✳✻✽✢✶✺✹✸✷✦◆●• "))
	if trimmed == "" {
		return false
	}
	low := strings.ToLower(trimmed)
	for _, prefix := range []string{"claude code", "antigravity", "openai codex", "codex cli", "π ", "π-"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	if strings.Contains(first, "@") && strings.Contains(first, ":") {
		return false
	}
	// Use baseOfPath (Windows-backslash-aware) so Windows paths like
	// C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe resolve cleanly.
	base := strings.ToLower(baseOfPath(first))
	base = strings.TrimLeft(base, "-")
	if shellNamesSet[base] {
		return false
	}
	baseNoExe := strings.TrimSuffix(base, ".exe")
	if shellNamesSet[baseNoExe] {
		return false
	}
	for _, want := range agentTitleTokens(workerKind) {
		if base == want || baseNoExe == want {
			return true
		}
	}
	return false
}

func agentTitleTokens(workerKind string) []string {
	canon := canonicalSessionKind(workerKind)
	raw := strings.ToLower(strings.TrimSpace(workerKind))
	var out []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || shellNamesSet[s] {
			return
		}
		for _, prev := range out {
			if prev == s {
				return
			}
		}
		out = append(out, s)
	}
	switch canon {
	case "agy":
		add("agy")
		add("antigravity")
	case "claude":
		add("claude")
	case "codex":
		add("codex")
	case "pi":
		add("pi")
		add("π")
	default:
		add(canon)
	}
	add(raw)
	return out
}

// screenHasAgentUI checks for unmistakable live agent TUI cues at the bottom of
// a pane's screen.
func screenHasAgentUI(screen string) (bool, string) {
	if strings.TrimSpace(screen) == "" {
		return false, ""
	}
	if screenLooksActivelyWorking(screen) {
		return true, "pane.screen:working"
	}
	if hasBackground(screen) || parseApproval(screen).Question != "" {
		return true, "pane.screen:active"
	}
	for _, l := range bottomNonEmptyLines(screen, 8) {
		if idleFooterLineRe.MatchString(l) {
			return true, "pane.screen:footer"
		}
	}
	return false, ""
}

// screenLooksLikeBareShell reports whether a pane's screen bottom has returned
// to an ordinary shell prompt (Unix or Windows cmd/PowerShell) with no live
// agent UI.
func screenLooksLikeBareShell(screen string) bool {
	if strings.TrimSpace(screen) == "" {
		return false
	}
	if ok, _ := screenHasAgentUI(screen); ok {
		return false
	}
	lines := bottomNonEmptyLines(screen, 3)
	for _, l := range lines {
		if bareShellLineRe.MatchString(l) {
			return true
		}
		if strings.ContainsAny(l, "\ue0b0\ue0b2\ue0b4\ue0b6") &&
			(strings.Contains(l, "✘") || strings.Contains(l, "/") || strings.Contains(l, "~") || strings.Contains(l, `\`)) {
			return true
		}
	}
	return false
}

func claimedTranscriptForPane(pane string) string {
	if pane == "" {
		return ""
	}
	claimed.Lock()
	var paths []string
	for p, owner := range claimed.m {
		if owner == pane {
			paths = append(paths, p)
		}
	}
	claimed.Unlock()
	for _, p := range paths {
		if isFile(p) {
			return p
		}
	}
	return ""
}

func fileModTimeWithFull(path string) (time.Time, bool) {
	var latest time.Time
	var ok bool
	check := func(p string) {
		if p == "" {
			return
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			if !ok || fi.ModTime().After(latest) {
				latest = fi.ModTime()
				ok = true
			}
		}
	}
	check(path)
	if strings.HasSuffix(path, "transcript.jsonl") {
		check(strings.TrimSuffix(path, "transcript.jsonl") + "transcript_full.jsonl")
	}
	return latest, ok
}

func (s *Server) workerTranscriptModTime(kind, session, paneID, machine, cwd string) (time.Time, bool) {
	if s == nil || machine != "" {
		return time.Time{}, false
	}
	localPane, _ := split(paneID)
	canon := canonicalSessionKind(kind)
	var path string
	if session != "" {
		path, _ = s.findTranscript(canon, "", session, localPane, cwd)
	}
	if path == "" && localPane != "" {
		path = claimedTranscriptForPane(localPane)
	}
	if path == "" {
		return time.Time{}, false
	}
	return fileModTimeWithFull(path)
}

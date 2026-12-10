package collie

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"regexp"
	"strings"
	"time"
)

// nameTakenCandidate is one parsed entry from herdr's `agent_name_taken` error
// message (e.g. "foo is already used; candidates: terminal_id=... pane_id=...").
type nameTakenCandidate struct {
	TerminalID  string `json:"terminal_id,omitempty"`
	PaneID      string `json:"pane_id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	TabID       string `json:"tab_id,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	Status      string `json:"status,omitempty"`
}

// startAgentAnchor carries a worker's prior pane/workspace/session anchor into
// launch so `agent_name_taken` can distinguish a still-alive original pane
// (safe to re-bind) from a dead binding or an unrelated live agent.
type startAgentAnchor struct {
	onCreated func(pane, workspace string) error
	paneID    string
	wsID      string
	sessionID string
}

var (
	nameTakenKeyRe = regexp.MustCompile(`(?i)\b(terminal_id|pane_id|workspace_id|tab_id|cwd|status)=`)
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
	if screenHasActiveWork(screen) {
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

// checkPaneLiveness performs a lightweight cross-check before treating a
// `herdr` agent=null pane as dead/failed:
//  1. pane.list confirms the pane still exists and checks agent/status/title;
//  2. pane.read checks for active/idle agent TUI cues vs bare shell prompt;
//  3. local bound transcript mtime checks whether the session is still writing.
func (s *Server) checkPaneLiveness(ctx context.Context, paneID, kind, session, cwd, fallbackTitle string, transcriptSince time.Time) (bool, string) {
	if s == nil || s.herdr == nil || paneID == "" {
		return false, ""
	}
	machine := machineOf(paneID)
	title := strings.TrimSpace(fallbackTitle)
	if panes, err := s.herdr.PanesOnMachine(ctx, machine); err == nil {
		found := false
		for _, p := range panes {
			if p.ID != paneID {
				continue
			}
			found = true
			if ag := deref(p.Agent); ag != "" {
				return true, "pane.agent=" + ag
			}
			if dag := deref(p.DisplayAgent); dag != "" {
				return true, "pane.display_agent=" + dag
			}
			if isActiveAgentStatus(p.AgentStatus) {
				return true, "pane.status=" + p.AgentStatus
			}
			if pt := strings.TrimSpace(deref(p.Title)); pt != "" {
				title = pt
			}
			break
		}
		if !found {
			return false, ""
		}
	}
	var screen string
	if rr, err := s.herdr.Read(ctx, paneID, "detection", "text", 0); err == nil {
		screen = rr.Text
		if ok, why := screenHasAgentUI(screen); ok {
			return true, why
		}
	} else if isHerdrNotFoundErr(err) {
		return false, ""
	}
	if !transcriptSince.IsZero() {
		if mtime, ok := s.workerTranscriptModTime(kind, session, paneID, machine, cwd); ok && mtime.After(transcriptSince) {
			return true, "transcript.mtime"
		}
	}
	if titleLooksLikeAgent(title, kind) && !screenLooksLikeBareShell(screen) {
		return true, "pane.title"
	}
	return false, ""
}

// parseNameTakenCandidates parses candidate metadata from herdr's
// `agent_name_taken` error text. Remote IDs are suffixed with "@machine".
func parseNameTakenCandidates(msg, machine string) []nameTakenCandidate {
	if msg == "" {
		return nil
	}
	sub := msg
	if idx := strings.Index(strings.ToLower(sub), "candidates:"); idx >= 0 {
		sub = sub[idx+len("candidates:"):]
	}
	locs := nameTakenKeyRe.FindAllStringSubmatchIndex(sub, -1)
	if len(locs) == 0 {
		return nil
	}
	var out []nameTakenCandidate
	seenKeys := map[string]bool{}
	var cur nameTakenCandidate
	hasField := false
	flush := func() {
		if !hasField {
			return
		}
		if cur.PaneID != "" && machine != "" && !strings.Contains(cur.PaneID, "@") {
			cur.PaneID = join(cur.PaneID, machine)
		}
		if cur.WorkspaceID != "" && machine != "" && !strings.Contains(cur.WorkspaceID, "@") {
			cur.WorkspaceID = join(cur.WorkspaceID, machine)
		}
		if cur.TabID != "" && machine != "" && !strings.Contains(cur.TabID, "@") {
			cur.TabID = join(cur.TabID, machine)
		}
		dup := false
		for _, prev := range out {
			if prev.PaneID == cur.PaneID && prev.WorkspaceID == cur.WorkspaceID && prev.TerminalID == cur.TerminalID {
				dup = true
				break
			}
		}
		if !dup && (cur.PaneID != "" || cur.WorkspaceID != "" || cur.TerminalID != "") {
			out = append(out, cur)
		}
		cur = nameTakenCandidate{}
		seenKeys = map[string]bool{}
		hasField = false
	}
	for i, loc := range locs {
		key := strings.ToLower(sub[loc[2]:loc[3]])
		valStart := loc[1]
		valEnd := len(sub)
		if i+1 < len(locs) {
			valEnd = locs[i+1][0]
		}
		val := strings.TrimSpace(sub[valStart:valEnd])
		val = strings.TrimRight(val, ",;| \t\r\n")
		val = strings.TrimSpace(val)
		if seenKeys[key] {
			flush()
		}
		seenKeys[key] = true
		hasField = true
		switch key {
		case "terminal_id":
			cur.TerminalID = val
		case "pane_id":
			cur.PaneID = val
		case "workspace_id":
			cur.WorkspaceID = val
		case "tab_id":
			cur.TabID = val
		case "cwd":
			cur.Cwd = val
		case "status":
			cur.Status = val
		}
	}
	flush()
	return out
}

// sameCleanPath delegates to self-developed samePath() in paths.go so Windows
// drive-letter casing, forward/backslash normalization, and \\?\ prefixes are
// handled consistently everywhere.
func sameCleanPath(a, b string) bool {
	return samePath(a, b)
}

func candidateMatchesAnchor(cand nameTakenCandidate, candKind, candSession, wantKind, wantCwd string, anchor startAgentAnchor) bool {
	if cand.PaneID == "" {
		return false
	}
	if anchor.sessionID != "" && candSession != "" && anchor.sessionID != candSession {
		return false
	}
	if candKind != "" && wantKind != "" && canonicalSessionKind(candKind) != canonicalSessionKind(wantKind) {
		return false
	}
	if cand.Cwd != "" && wantCwd != "" && !sameCleanPath(cand.Cwd, wantCwd) {
		return false
	}
	if anchor.paneID != "" && cand.PaneID == anchor.paneID && (anchor.wsID == "" || anchor.wsID == cand.WorkspaceID) {
		return true
	}
	if anchor.sessionID != "" && candSession != "" && candSession == anchor.sessionID {
		return true
	}
	return false
}

func launchTimedOut(he *HerdrError) bool {
	msg := strings.ToLower(he.Message)
	return he.Code != "invalid_agent_timeout" && (strings.Contains(he.Code, "timeout") || strings.Contains(msg, "timed out") || strings.Contains(msg, "deadline exceeded") || strings.Contains(msg, "timeout"))
}

// Only explicit launch rejections authorize reclaiming a newly allocated shell.
// A transport failure or timeout can arrive after the command started.
func rejectedAgentStart(he *HerdrError) bool {
	if he == nil || launchTimedOut(he) {
		return false
	}
	switch he.Code {
	case "agent_name_taken", "invalid_agent_name", "invalid_agent_argument", "invalid_agent_timeout", "unsupported_agent_kind",
		"agent_start_input_failed", "agent_start_failed", "agent_pane_not_found", "agent_pane_unavailable":
		return true
	}
	return false
}

// Require the owning node's response. An empty aggregate can also mean that
// another node answered while the owner was offline.
func (s *Server) launchAgents(ctx context.Context, machine string) ([]Agent, bool) {
	ev := agentListEvidence{answered: map[string]bool{}, inferred: map[string]bool{}}
	raw, err := s.herdr.fanOut(ctx, "agent.list", &ev)
	var list struct{ Agents []Agent }
	if err != nil || !ev.answered[machine] || json.Unmarshal(raw, &list) != nil {
		return nil, false
	}
	return list.Agents, true
}

// A workspace.close removes every pane. Check for splits, session bindings,
// and a live TUI before closing even when agent.start explicitly rejected it.
func (s *Server) closeEmptyLaunchWorkspace(ctx context.Context, machine, pane, ws string) bool {
	if pane == "" || ws == "" || machineOf(pane) != machine || machineOf(ws) != machine || s.herdr.SessionOf(pane) != "" {
		return false
	}
	s.startMu.Lock()
	bound := s.paneSessions[pane].Session
	s.startMu.Unlock()
	if bound != "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	agents, ok := s.launchAgents(ctx, machine)
	if !ok {
		return false
	}
	for _, a := range agents {
		if a.PaneID == pane || a.WorkspaceID == ws {
			return false
		}
	}
	panes, err := s.herdr.PanesOnMachine(ctx, machine)
	if err != nil {
		return false
	}
	found := false
	for _, p := range panes {
		if p.WorkspaceID != ws {
			continue
		}
		if p.ID != pane || found || deref(p.Agent) != "" || deref(p.DisplayAgent) != "" || isActiveAgentStatus(p.AgentStatus) || titleLooksLikeAgent(deref(p.Title), "") {
			return false
		}
		found = true
	}
	if !found {
		return false
	}
	screen, err := s.herdr.Read(ctx, pane, "detection", "text", 0)
	if err != nil || !screenLooksLikeBareShell(screen.Text) {
		return false
	}
	if err := s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws}, nil); err != nil {
		log.Printf("close empty launch workspace %s: %v", ws, err)
		return false
	}
	return true
}

// resolveAgentNameTaken inspects `agent_name_taken` candidates returned by
// herdr. If a candidate points to the still-alive original pane / same session,
// it signals a lossless re-bind (skipping duplicate agent.start). If all
// candidates are dead stale bindings (e.g. status=Unknown after process exit),
// it closes those workspaces to release the name so the caller can retry once.
// Unrelated live agents are never hijacked or killed.
func (s *Server) resolveAgentNameTaken(ctx context.Context, machine, herdrKind, name, cwd, newPaneID, newWSID string, anchor startAgentAnchor, he *HerdrError) (rebindPane, rebindWS string, rebound bool, retryStart bool) {
	if s == nil || s.herdr == nil || he == nil {
		return "", "", false, false
	}
	candidates := parseNameTakenCandidates(he.Message, machine)
	agents, ok := s.launchAgents(ctx, machine)
	if !ok {
		return "", "", false, false
	}
	useListedNames := len(candidates) == 0
	agentByPane := make(map[string]Agent, len(agents))
	for _, a := range agents {
		if a.PaneID != "" {
			agentByPane[a.PaneID] = a
		}
		if useListedNames && a.Name != nil && *a.Name == name && machineOf(a.PaneID) == machine {
			if a.PaneID == newPaneID || a.WorkspaceID == newWSID {
				continue
			}
			candidates = append(candidates, nameTakenCandidate{
				PaneID:      a.PaneID,
				WorkspaceID: a.WorkspaceID,
				Cwd:         deref(a.Cwd),
				Status:      a.AgentStatus,
			})
		}
	}
	if len(candidates) == 0 {
		return "", "", false, false
	}

	panes, err := s.herdr.PanesOnMachine(ctx, machine)
	if err != nil {
		return "", "", false, false
	}
	paneByID := map[string]Pane{}
	for _, p := range panes {
		paneByID[p.ID] = p
	}

	now := time.Now()
	var stale []nameTakenCandidate
	for _, c := range candidates {
		if (c.PaneID != "" && machineOf(c.PaneID) != machine) || (c.WorkspaceID != "" && machineOf(c.WorkspaceID) != machine) {
			return "", "", false, false
		}
		if (c.PaneID != "" && c.PaneID == newPaneID) || (c.WorkspaceID != "" && c.WorkspaceID == newWSID) {
			continue
		}
		p, ok := paneByID[c.PaneID]
		if !ok || p.WorkspaceID == "" || (c.WorkspaceID != "" && c.WorkspaceID != p.WorkspaceID) || p.WorkspaceID == newWSID {
			return "", "", false, false
		}
		c.WorkspaceID = p.WorkspaceID
		c.Cwd = firstNonEmpty(deref(p.Cwd), c.Cwd)
		candKind, candTitle := deref(p.Agent), deref(p.Title)
		candSession := s.herdr.SessionOf(c.PaneID)
		if ag, ok := agentByPane[c.PaneID]; ok {
			if (ag.Name != nil && *ag.Name != name) || (ag.WorkspaceID != "" && c.WorkspaceID != ag.WorkspaceID) {
				return "", "", false, false
			}
			c.Cwd = firstNonEmpty(c.Cwd, deref(ag.Cwd))
			candKind = firstNonEmpty(deref(ag.Agent), candKind)
			candTitle = firstNonEmpty(candTitle, ag.TerminalTitle)
			if ag.Session != nil {
				candSession = sessionID(ag.Session.Kind, ag.Session.Value)
			}
		}
		alive := isActiveAgentStatus(c.Status) && candKind != ""
		if !alive {
			alive, _ = s.checkPaneLiveness(ctx, c.PaneID, firstNonEmpty(candKind, herdrKind), candSession, firstNonEmpty(c.Cwd, cwd), candTitle, now.Add(-60*time.Second))
		}
		if alive {
			if candidateMatchesAnchor(c, candKind, candSession, herdrKind, cwd, anchor) {
				return c.PaneID, c.WorkspaceID, true, false
			}
			return "", "", false, false
		}
		stale = append(stale, c)
	}
	if len(stale) == 0 {
		return "", "", false, false
	}

	closedAny := false
	for _, c := range stale {
		if s.closeEmptyLaunchWorkspace(ctx, machine, c.PaneID, c.WorkspaceID) {
			closedAny = true
		}
	}
	if closedAny {
		s.herdr.ForgetName(name)
	}
	return "", "", false, closedAny
}

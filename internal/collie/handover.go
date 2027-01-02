package collie

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Collie's own session grows with every event it handles. Before it fills up,
// the Hub carries one native final reply into the next fresh session. The
// old session stays readable under "最近结束".

// Maintenance thresholds are independent of prompt transport limits.
const (
	upFrontBudget  = 12 << 10
	taskFileBudget = 4 << 10
	noteFileBudget = 16 << 10
	hardRotatePct  = 78
)

type handover struct {
	at                         time.Time
	kind                       string
	machine                    string
	session                    string
	pct                        int
	worked                     bool
	marker                     handoffRecord
	silent, completed, invalid bool
	minIdle                    time.Duration
	turn, reply                string
	hard                       bool // triggered by the 78% hard watermark ahead of queued events
	memMtime                   time.Time
}

// A native terminal event is the transcript boundary on both drivers.
func (h *handover) observe(ev EngineEvent, interrupted bool) {
	if _, fault := ev.(*Fault); fault {
		h.invalid = true
		return
	}
	head := ev.Header()
	if head.TurnID == "" || head.TurnID != h.turn {
		return
	}
	if head.SessionRef != h.marker.Source || interrupted || h.completed {
		h.invalid = true
		return
	}
	switch v := ev.(type) {
	case *ToolActivity, *InputRequest:
		h.invalid = true
	case *TurnCompleted:
		h.completed = true
		if v.Status != "completed" || len(v.Error) > 0 && string(v.Error) != "null" {
			h.invalid = true
			return
		}
		h.reply = v.FinalText
	}
}

func (sp *Super) canStartHandoverLocked(h *handover) bool {
	re := sp.routerEngine
	if re == nil || !re.liveView().Ready || re.ref() != h.marker.Source || re.Kind != h.kind || re.Machine != h.machine ||
		sp.routerLaunching || sp.dream != nil || sp.routerRetrying || !sp.routerAskedAt.IsZero() || len(sp.routerDelivering) > 0 {
		return false
	}
	if h.hard {
		return true
	}
	// superSay holds chatMu across its unlocked SQLite commit. Never wait
	// for it under sp.mu, and never start a soft rotation in that gap.
	if !sp.chatMu.TryLock() {
		return false
	}
	sp.chatMu.Unlock()
	if h.silent && (re.idleSince.IsZero() || sp.now().Sub(re.idleSince) < h.minIdle) {
		return false
	}
	for _, t := range sp.st.Triggers {
		if t.Status == "queued" && t.Source == "chat" {
			return false
		}
	}
	return true
}

func (sp *Super) handingOver() bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.handover != nil
}

// rotateAtLocked is the usage (percent) that triggers a handover; 0 = never.
func (sp *Super) rotateAtLocked() int {
	switch p := sp.st.Settings.RotatePct; {
	case p < 0:
		return 0
	case p == 0:
		return 60
	default:
		return p
	}
}

// hardRotateAt returns the hard watermark percent that preempts queued events
// as soon as the current turn finishes, or 0 when automatic rotation is off.
func hardRotateAt(softPct int) int {
	if softPct <= 0 {
		return 0
	}
	if softPct > hardRotatePct {
		return softPct
	}
	return hardRotatePct
}

// shouldPreemptForHardHandoverLocked reports whether the router is idle at or
// above the hard watermark and should hold queued deliveries so checkHandover
// can rotate the session immediately after the current turn finishes.
func (sp *Super) shouldPreemptForHardHandoverLocked(a liveAgent, u ctxUsage) bool {
	if sp.handover != nil || sp.dream != nil {
		return false
	}
	if a.Session == "" || (a.Status != "idle" && a.Status != "done") {
		return false
	}
	if sp.now().Sub(sp.routerLaunchAt) < 5*time.Minute {
		return false
	}
	if u.Window == 0 && u.Used == 0 {
		u = sp.routerUsage
	}
	// A caller-defined or 272K cap is soft. Only the local hard
	// watermark or the vendor compaction safety line preempts a human.
	return shouldRotateForSizeWithCap(u, hardRotateAt(sp.rotateAtLocked()), 0)
}

// latestMemoryModTime returns the newest modification time among router-written
// files in memDir (excluding hub-maintained messages.md).
func latestMemoryModTime(memDir string) time.Time {
	if strings.TrimSpace(memDir) == "" {
		return time.Time{}
	}
	var latest time.Time
	_ = filepath.WalkDir(memDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(memDir, p)
		if err != nil || filepath.ToSlash(rel) == "messages.md" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if mt := info.ModTime(); mt.After(latest) {
			latest = mt
		}
		return nil
	})
	return latest
}

const defaultRotateMaxTokens = 272000

func validContextWindowTokens(n int) bool { return n >= 8000 && n <= 100000000 }

func resolveRotateMaxTokens(configured int) int {
	if configured < 0 {
		return 0
	}
	if validContextWindowTokens(configured) {
		return configured
	}
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("COLLIE_ROTATE_MAX_TOKENS")))
	switch raw {
	case "0", "-1", "off", "false", "none", "disabled", "unlimited":
		return 0
	}
	if n, err := strconv.Atoi(raw); err == nil && validContextWindowTokens(n) {
		return n
	}
	return defaultRotateMaxTokens
}

// Leave room for one more multi-tool turn before in-turn compaction.
// Below ~167K the proportional floor keeps small windows usable.
func safeAutoCompactTokens(window int) int {
	if window <= 0 {
		return 0
	}
	ceil := func(p int64) int { return int((int64(window)*p + 99) / 100) }
	return max(ceil(70), min(ceil(82), window-50000))
}

func effectiveRouterRotateTokens(u ctxUsage, rotatePct int) int {
	return effectiveRouterRotateTokensWithCap(u, rotatePct, resolveRotateMaxTokens(0))
}

func effectiveRouterRotateTokensWithCap(u ctxUsage, rotatePct, maxTokens int) int {
	if rotatePct <= 0 {
		return 0
	}
	safe := safeAutoCompactTokens(u.AutoCompactWindow)
	window := u.Window
	if window <= 0 && safe == 0 {
		window = 200000
	}
	capTokens := int((int64(window)*int64(rotatePct) + 99) / 100)
	if safe > 0 && (window <= 0 || safe < capTokens) {
		capTokens = safe
	}
	if maxTokens > 0 {
		return min(maxTokens, capTokens)
	}
	return capTokens
}

func shouldRotateForSize(u ctxUsage, rotatePct int) bool {
	return shouldRotateForSizeWithCap(u, rotatePct, resolveRotateMaxTokens(0))
}

func shouldRotateForSizeWithCap(u ctxUsage, rotatePct, maxTokens int) bool {
	capTokens := effectiveRouterRotateTokensWithCap(u, rotatePct, maxTokens)
	return capTokens > 0 && u.Used >= capTokens
}

// claudeWindow is the context window Claude Code compacts against. Its logs
// don't record it: a setup can say so (CLAUDE_CODE_AUTO_COMPACT_WINDOW, or
// CLAUDE_CODE_MAX_CONTEXT_TOKENS, in settings.json's env); otherwise 1M for a
// "[1m]" model, 200k for the rest.
func (s *Server) claudeWindow(args []string) int {
	cfg := s.readClaudeSettings()
	for _, k := range []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CLAUDE_CODE_MAX_CONTEXT_TOKENS"} {
		if n, err := strconv.Atoi(strings.TrimSpace(cfg.env(k))); err == nil && n >= 8000 {
			return n
		}
	}
	model := cfg.Model
	for i, a := range args {
		if a == "--model" && i+1 < len(args) {
			model = args[i+1]
		} else if strings.HasPrefix(a, "--model=") {
			model = strings.TrimPrefix(a, "--model=")
		}
	}
	if model == "" {
		model = os.Getenv("ANTHROPIC_MODEL")
	}
	if strings.Contains(strings.ToLower(model), "[1m]") {
		return 1000000
	}
	return 200000
}

func (sp *Super) checkHandover(ctx context.Context, live map[string]liveAgent, humanQueued bool) {
	sp.checkHandoverBeforeDelivery(ctx, live, humanQueued, false)
}

func (sp *Super) checkHandoverBeforeDelivery(ctx context.Context, live map[string]liveAgent, humanQueued, queued bool) {
	a, alive := live[routerName]
	sp.mu.Lock()
	h := sp.handover
	re := sp.routerEngine
	if h != nil && (!alive || re == nil || re.ref() != h.marker.Source || a.Session != h.session) {
		sp.handover = nil
		sp.routerBusy.observe(time.Now().UnixMilli(), re != nil && re.Status == "working")
		sp.mu.Unlock()
		sp.discardHandoff(h.marker)
		return
	}
	if !alive || sp.dream != nil || re == nil || a.Session != re.SessionID || engineDriverName(re.Kind) == "" {
		if re != nil {
			re.idleSince = time.Time{}
		}
		sp.routerUsage = ctxUsage{}
		sp.mu.Unlock()
		return
	}
	now := sp.now()
	idle := a.Status == "idle" || a.Status == "done"
	if !idle || humanQueued || queued || re.Sending || re.ActiveTurnID != "" || !sp.routerAskedAt.IsZero() {
		re.idleSince = time.Time{}
	} else if re.idleSince.IsZero() {
		re.idleSince = now
	}
	idleSince, source, u := re.idleSince, re.ref(), re.LastUsage
	stCopy := sp.st.Settings
	stCopy.RouterArgs = slices.Clone(stCopy.RouterArgs)
	maxTokens := resolveRotateMaxTokens(sp.st.Settings.RotateMaxTokens)
	at := sp.rotateAtLocked()
	launched, asked, retrying := sp.routerLaunchAt, sp.routerAskedAt, sp.routerRetrying
	sp.mu.Unlock()
	args := sp.routerArgsFor(stCopy)

	kind := a.Kind
	if kind == "antigravity" {
		kind = "agy"
	}
	localPane, machine := split(a.Pane)
	if u.Used == 0 && u.Window == 0 && (a.Session != "" || kind == "agy") {
		window := 0
		if kind == "claude" {
			window = sp.s.claudeWindow(args)
		}
		if machine != "" {
			u, _ = sp.pullRouterFromNode(ctx, machine, kind, a.Session, localPane, window)
		} else if path, format := sp.s.findTranscript(kind, "id", a.Session, a.Pane, sp.routerDir()); path != "" {
			u = contextUsage(path, format, window)
			if kind == "codex" {
				u = codexWindowConfig(sp.s.codexHome(), codexWindowArgs(args)).apply(u)
			}
		}
	}
	sp.mu.Lock()
	if sp.routerEngine != re || re.ref() != source {
		sp.mu.Unlock()
		return
	}
	sp.routerUsage = u
	sp.mu.Unlock()

	now = sp.now()
	if h != nil {
		sp.mu.Lock()
		if a.Status == "working" {
			h.worked = true
		}
		done := h.completed && idle
		wait := now.Sub(h.at)
		timedOut := !done && (idle && wait > 90*time.Second || wait > 5*time.Minute)
		sp.mu.Unlock()
		if done || timedOut {
			sp.finishHandover(ctx, h, timedOut)
		}
		return
	}
	// A queued human turn has priority over a soft handover. Background traffic waits.
	// Hard threshold (78%) preempts queued events right after the current turn
	// finishes so busy traffic cannot push the router into context overflow.
	softDue := shouldRotateForSizeWithCap(u, at, maxTokens)
	hardDue := shouldRotateForSizeWithCap(u, hardRotateAt(at), 0)
	if retrying || (!softDue && !hardDue) || !idle || (!hardDue && humanQueued) || !asked.IsZero() || now.Sub(launched) < 5*time.Minute || a.Session == "" {
		return
	}
	silent := !hardDue && !queued
	minIdle := 5 * time.Minute
	// Measure proximity against the actual hard limit (including vendor safety).
	hardTokens := effectiveRouterRotateTokensWithCap(u, hardRotateAt(at), 0)
	if int64(u.Used)*100 >= int64(hardTokens)*85 {
		minIdle = 2 * time.Minute
	}
	if silent && (idleSince.IsZero() || now.Sub(idleSince) < minIdle) {
		return
	}
	if err := sp.finishInstructionsGuard(); err != nil {
		return
	}
	sp.snapshotMemoryHistory(ctx, "handover: pre")
	h = &handover{at: now, kind: kind, machine: machine, session: a.Session, pct: u.Pct(), hard: hardDue, silent: silent, minIdle: minIdle,
		marker:   handoffRecord{ID: uuid4(), Source: source, Machine: machine, Kind: kind, Started: now},
		memMtime: latestMemoryModTime(sp.memDir())}
	if err := sp.armHandoff(h); err != nil {
		log.Printf("handover marker: %v", err)
		return
	}
	if err := sp.sendRouterTurn(ctx, handoffPrompt, nil, false, h); err != nil {
		sp.mu.Lock()
		if sp.handover == h {
			sp.handover = nil
			sp.routerBusy.observe(time.Now().UnixMilli(), false)
		}
		sp.mu.Unlock()
		sp.discardHandoff(h.marker)
		if err != errRouterEngineBusy {
			log.Printf("handover prompt: %v", err)
		}
		return
	}
	if !silent {
		notice := "Collie 正在整理交接要点，马上换一个新会话"
		if hardDue && humanQueued {
			notice = "Collie 上下文已达硬水位，先交接，再处理新消息"
		}
		sp.mu.Lock()
		sp.addEntryLocked("event", mainThread, notice, "", "info")
		sp.mu.Unlock()
	}
}

func (sp *Super) finishHandover(ctx context.Context, h *handover, timedOut bool) {
	sp.mu.Lock()
	if sp.handover != h {
		sp.mu.Unlock()
		return
	}
	snapshot := *h
	sp.mu.Unlock()
	snapshot.invalid = snapshot.invalid || timedOut
	ticket := sp.finalizeHandoff(&snapshot)
	cwd := sp.routerDir()
	if h.machine != "" && sp.s != nil && sp.s.fleet != nil {
		_, _ = sp.pullRouterFromNode(ctx, h.machine, "", "", "", 0)
		if mc, err := sp.s.fleet.machine(h.machine); err == nil {
			cwd = sp.routerDirOn(mc)
		}
	}
	sp.snapshotMemoryHistory(ctx, "handover: post")
	afterMtime := latestMemoryModTime(filepath.Join(sp.routerDir(), "memory"))
	memUpdated := !afterMtime.IsZero() && afterMtime.After(h.memMtime)
	unflushedTimeout := timedOut && !memUpdated
	if unflushedTimeout {
		log.Printf("handover warning: timed out after %s without memory/ update (pct=%d%%, worked=%v); forcing session switch",
			sp.now().Sub(h.at).Round(time.Second), h.pct, h.worked)
	}
	e := &Ended{
		Kind: h.kind, Machine: h.machine, Cwd: cwd, Name: routerName, Session: h.session,
		Unflushed: unflushedTimeout || (ticket == nil && !memUpdated), Ended: sp.now(),
		Title: "Collie · 交接前的会话（" + h.at.Format("01-02 15:04") + "）",
	}
	if sp.s != nil {
		sp.s.remember(e)
	}
	if err := sp.restartAfterHandover(ctx, h, ticket); err != nil {
		log.Printf("handover restart: %v", err)
		return
	}
	sp.mu.Lock()
	sp.routerUsage = ctxUsage{}
	if unflushedTimeout {
		sp.addEntryLocked("event", mainThread, "Collie 交接超时且未检测到 memory/ 落盘更新，已强制切换新会话，点此翻看之前的对话核对尾段上下文", "h:"+e.ID, "error")
	} else if !h.silent {
		notice := "Collie 已切换会话，未采集到交接增量，点此翻看之前的对话"
		if ticket != nil || memUpdated {
			notice = "Collie 换了一个新会话，记忆已交接，点此翻看之前的对话"
		}
		sp.addEntryLocked("event", mainThread, notice, "h:"+e.ID, "info")
	}
	sp.mu.Unlock()
}

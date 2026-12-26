package collie

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Collie's own session grows with every event it handles. Before it fills up,
// Collie hands over: it writes what matters into memory/, then the hub
// starts it again in a fresh session that begins by reading it. The
// old session stays readable under "最近结束".

// Maintenance thresholds are independent of prompt transport limits.
const (
	upFrontBudget  = 12 << 10
	taskFileBudget = 4 << 10
	noteFileBudget = 16 << 10
	hardRotatePct  = 78
)

type handover struct {
	at       time.Time
	kind     string
	machine  string
	session  string
	pct      int
	worked   bool // the router picked up the flush prompt
	hard     bool // triggered by the 78% hard watermark ahead of queued events
	memMtime time.Time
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
	a, alive := live[routerName]
	sp.mu.Lock()
	h := sp.handover
	if !alive || sp.dream != nil {
		sp.routerUsage = ctxUsage{}
		sp.mu.Unlock()
		return
	}
	args := sp.routerArgsLocked()
	maxTokens := resolveRotateMaxTokens(sp.st.Settings.RotateMaxTokens)
	at := sp.rotateAtLocked()
	launched, asked, retrying := sp.routerLaunchAt, sp.routerAskedAt, sp.routerRetrying
	sp.mu.Unlock()

	kind := a.Kind
	if kind == "antigravity" {
		kind = "agy"
	}
	localPane, machine := split(a.Pane)
	u := sp.routerEngineUsage()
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
	sp.routerUsage = u
	sp.mu.Unlock()

	now := sp.now()
	idle := a.Status == "idle" || a.Status == "done"
	if h != nil {
		sp.mu.Lock()
		if a.Status == "working" {
			h.worked = true
		}
		worked := h.worked
		sp.mu.Unlock()
		wait := now.Sub(h.at)
		normalDone := worked && idle && wait > 5*time.Second
		timedOut := !normalDone && ((!worked && idle && wait > 90*time.Second) || wait > 5*time.Minute)
		if normalDone || timedOut {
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
	if err := sp.finishInstructionsGuard(); err != nil {
		return
	}
	sizeDesc := fmt.Sprintf("%d%% full", u.Pct())
	usageDesc := fmt.Sprintf("%d%%", u.Pct())
	if u.Window <= 0 {
		sizeDesc = fmt.Sprintf("at about %dK tokens", (u.Used+500)/1000)
		usageDesc = fmt.Sprintf("约 %dK tokens", (u.Used+500)/1000)
	}
	prompt := fmt.Sprintf(`[collie] Handover. Your context window is %s, so Collie will restart you in a fresh session as soon as you finish this. Nothing from this conversation carries over except memory/ (layout in ROUTER.md), so bring it up to date now:
- instructions.md: every standing instruction or preference the human gave; merge duplicates.
- tasks/: one file per piece of open work, saying where it stands and the next step. Move finished ones to tasks/done/.
- notes/: what you learned that will matter later; keep notes/index.md in step.
Keep instructions, notes/index.md and the Hub-generated in-memory task summaries under ~%d KiB together. Do not write an index in tasks/ or edit messages.md. The next session receives inline memory.%s
This turn is for the files alone: edit them, then stop. Your next session handles the human and the workers.`, sizeDesc, upFrontBudget/1024, func() string {
		if sp.legacyMemory() {
			return "\n" + migrateNote
		}
		return ""
	}())
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router files: %v", err)
	}
	sp.snapshotMemoryHistory(ctx, "handover: pre")
	prompt += sp.memoryVolumeHints()
	if machine != "" {
		_, _ = sp.pushRouterToNode(ctx, machine)
	}
	memBefore := latestMemoryModTime(filepath.Join(sp.routerDir(), "memory"))
	promptErr := sp.sendRouterEngine(ctx, prompt, nil, false)
	if promptErr != nil {
		log.Printf("handover prompt: %v", promptErr)
		return
	}
	sp.mu.Lock()
	sp.handover = &handover{at: now, kind: kind, machine: machine, session: a.Session, pct: u.Pct(), hard: hardDue, memMtime: memBefore}
	notice := fmt.Sprintf("Collie 的上下文用了 %s，正在把要记住的事写进记忆，马上换一个新会话", usageDesc)
	if hardDue && humanQueued {
		notice = fmt.Sprintf("Collie 的上下文已达 %s（硬水位），先插队把要记住的事写进记忆，马上换一个新会话", usageDesc)
	}
	sp.addEntryLocked("event", mainThread, notice, "", "info")
	sp.mu.Unlock()
}

func (sp *Super) finishHandover(ctx context.Context, h *handover, timedOut bool) {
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
		Kind: h.kind, Machine: h.machine, Cwd: cwd, Name: routerName, Session: h.session, Ended: sp.now(),
		Title: "Collie · 交接前的会话（" + h.at.Format("01-02 15:04") + "）",
	}
	if sp.s != nil {
		sp.s.remember(e)
	}
	if err := sp.RestartRouter(ctx); err != nil {
		log.Printf("handover restart: %v", err)
	}
	sp.mu.Lock()
	sp.handover = nil
	sp.routerUsage = ctxUsage{}
	if unflushedTimeout {
		sp.addEntryLocked("event", mainThread, "Collie 交接超时且未检测到 memory/ 落盘更新，已强制切换新会话，点此翻看之前的对话核对尾段上下文", "h:"+e.ID, "error")
	} else {
		sp.addEntryLocked("event", mainThread, "Collie 换了一个新会话，记忆已交接，点此翻看之前的对话", "h:"+e.ID, "info")
	}
	sp.mu.Unlock()
}

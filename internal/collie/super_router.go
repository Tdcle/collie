package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (sp *Super) routerDir() string { return filepath.Join(sp.dir, "router") }

func (sp *Super) ensureRouter(ctx context.Context) {
	if sp.s == nil {
		return
	}
	sp.mu.Lock()
	if !sp.routerEngineEnabledLocked() && sp.s.herdr == nil {
		sp.mu.Unlock()
		return
	}
	if sp.routerLaunching || time.Since(sp.routerLaunchAt) < 45*time.Second {
		sp.mu.Unlock()
		return
	}
	sp.routerLaunching, sp.routerLaunchAt = true, time.Now()
	st := sp.st.Settings
	sp.mu.Unlock()

	go func() {
		defer func() { sp.mu.Lock(); sp.routerLaunching = false; sp.mu.Unlock() }()
		var (
			targetMachine *Machine
			kind          string
			resolveErr    error
		)
		if st.RouterEngine && engineDriverName(kinds[st.RouterKind]) != "" && (sp.s.herdr == nil || st.RouterMachine == "") {
			targetMachine = &Machine{ID: "", Name: "hub", Local: true, Online: true}
			kind = kinds[st.RouterKind]
		} else {
			targetMachine, kind, resolveErr = sp.resolveRouterTarget(st)
		}
		if resolveErr != nil {
			sp.mu.Lock()
			sp.recordRouterLaunchErrorLocked(resolveErr)
			sp.mu.Unlock()
			return
		}
		machineID := targetMachine.ID
		sp.mu.Lock()
		model, effort := sp.st.Settings.RouterModel, sp.st.Settings.RouterEffort
		if kinds[kind] != kinds[sp.st.Settings.RouterKind] {
			model, effort = "", ""
		}
		useEngine := sp.st.Settings.RouterEngine && engineDriverName(kinds[kind]) != ""
		args := append(append([]string{}, sp.st.Settings.RouterArgs...), modelArgs(kind, model, effort)...)
		args = withBypass(args, kind)
		sp.setRouterRun([2]string{model, effort})
		sp.mu.Unlock()

		if sp.s.herdr != nil {
			sp.closeStaleRouterWorkspaces(context.Background())
		}
		if err := sp.writeRouterFilesFor(targetMachine); err != nil {
			log.Printf("router files: %v", err)
		}
		sp.routerReadsFresh()
		lctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		rdir := sp.routerDir()
		if machineID != "" {
			var syncErr error
			if rdir, syncErr = sp.pushRouterToNode(lctx, machineID); syncErr != nil {
				sp.mu.Lock()
				sp.recordRouterLaunchErrorLocked(syncErr)
				sp.mu.Unlock()
				return
			}
		}
		if useEngine {
			resumed, err := sp.openRouterEngine(lctx, targetMachine, kind, rdir, model, effort)
			sp.mu.Lock()
			defer sp.mu.Unlock()
			if err != nil {
				sp.recordRouterLaunchErrorLocked(err)
				return
			}
			sp.routerFresh = !resumed
			sp.routerActiveMachine = machineID
			where := kind + " · 原生驱动"
			if !targetMachine.Local && targetMachine.Name != "" {
				where = kind + " @ " + targetMachine.Name + " · 原生驱动"
			}
			if resumed {
				sp.addEntryLocked("event", mainThread, "Collie 已续接会话（"+where+"）", routerName, "info")
			} else {
				sp.addEntryLocked("event", mainThread, "Collie 已唤醒（"+where+"）", routerName, "info")
			}
			return
		}
		pane, err := sp.startBrain(lctx, machineID, kinds[kind], routerName, rdir, routerLabel, args)
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if err != nil {
			sp.recordRouterLaunchErrorLocked(err)
			return
		}
		// startBrain has already verified this exact Codex pane via its session
		// or /status, even on versions lacking pre-turn agent_session.
		if pane != "" && kinds[kind] == "codex" {
			sp.routerInvalidPane = ""
		}
		sp.routerFresh = true
		sp.routerActiveMachine = machineID
		where := kind
		if !targetMachine.Local && targetMachine.Name != "" {
			where = kind + " @ " + targetMachine.Name
		}
		sp.addEntryLocked("event", mainThread, "Collie 已唤醒（"+where+"）", routerName, "info")
	}()
}

func (sp *Super) recordRouterLaunchErrorLocked(err error) {
	msg := "Collie 启动失败：" + err.Error()
	if strings.Contains(err.Error(), "没装") {
		msg += "。装上它，或在页面顶部 / 设置 → Collie 全局配置 里换一个电脑或 agent"
	}
	for i := len(sp.st.Entries) - 1; i >= 0 && i >= len(sp.st.Entries)-6; i-- {
		e := sp.st.Entries[i]
		if e.Role == "user" || e.Role == "collie" {
			break
		}
		if e.Text == msg && time.Since(e.At) < 10*time.Minute {
			return
		}
	}
	sp.addEntryLocked("event", mainThread, msg, routerName, "error")
}

func (sp *Super) RestartRouter(ctx context.Context) error {
	sp.closeRouterEngine(ctx, true)
	if sp.s != nil && sp.s.herdr != nil {
		if live, ok := sp.liveAgents(ctx); ok {
			if a, ok := live[routerName]; ok && !isRouterEnginePane(a.Pane) {
				var p Pane
				if err := sp.s.herdr.Call(ctx, "pane.get", map[string]any{"pane_id": a.Pane}, &struct {
					Pane *Pane `json:"pane"`
				}{&p}); err == nil && p.WorkspaceID != "" {
					sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": p.WorkspaceID}, nil)
				}
			}
		}
		sp.closeStaleRouterWorkspaces(ctx)
	}
	sp.mu.Lock()
	sp.routerLaunchAt = time.Time{}
	sp.routerActiveMachine = ""
	sp.routerAskedAt = time.Time{}
	sp.routerAskedChat = false
	sp.routerFresh = false
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
	sp.ensureRouter(ctx)
	return nil
}

const routerReadFile = ".router-read.md"

func (sp *Super) routerDocChanged(dir string, doc []byte) {
	read, err := os.ReadFile(filepath.Join(dir, routerReadFile))
	if err != nil || bytes.Equal(read, doc) {
		return
	}
	os.WriteFile(filepath.Join(dir, routerReadFile), doc, 0o600)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if t := sp.rereadTrig; t != nil && t.Status == "queued" {
		return
	}
	sp.rereadTrig = sp.ingestLocked("system", mainThread, "collie", "ROUTER.md changed (a new Collie build or new settings). Re-read it now and work by it from here on. Nothing to tell the human.", "", "", "")
}

func (sp *Super) followLocked() *followView {
	var f *followView
	for _, t := range sp.st.Timers {
		if t.Enabled && t.Owner != "you" && (strings.HasPrefix(t.Spec, "in ") || strings.HasPrefix(t.Spec, "at ")) && t.NextRun.After(time.Now()) {
			if f == nil || t.NextRun.Before(f.Next) {
				f = &followView{Next: t.NextRun, NextText: clip(firstLine(t.Text), 80)}
			}
		}
	}
	return f
}

func (sp *Super) routerReadsFresh() {
	dir := sp.routerDir()
	if b, err := os.ReadFile(filepath.Join(dir, "ROUTER.md")); err == nil {
		os.WriteFile(filepath.Join(dir, routerReadFile), b, 0o600)
	}
	sp.mu.Lock()
	if t := sp.rereadTrig; t != nil && t.Status == "queued" {
		t.Status = "ignored"
	}
	sp.rereadTrig = nil
	sp.mu.Unlock()
}

func (sp *Super) writeRouterFiles() error {
	sp.mu.Lock()
	st := sp.st.Settings
	sp.mu.Unlock()
	m, _, _ := sp.resolveRouterTarget(st)
	if st.RouterMachine != "" && (m == nil || m.ID != st.RouterMachine) {
		return nil
	}
	if sp.s != nil && sp.s.herdr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		live, ok := sp.liveAgents(ctx)
		cancel()
		if ok {
			if _, alive := live[routerName]; !alive {
				_ = os.Remove(filepath.Join(sp.routerDir(), routerReadFile))
			}
		}
	}
	return sp.writeRouterFilesFor(m)
}

func (sp *Super) writeRouterFilesFor(m *Machine) error {
	dir := sp.routerDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sp.mu.Lock()
	wkind := sp.st.Settings.WorkerKind
	wmachine := sp.st.Settings.WorkerMachine
	wcwdRaw := sp.st.Settings.WorkerCwd
	sp.mu.Unlock()
	wcwd := sp.s.tilde(wcwdRaw)
	if wmachine != "" {
		if wm, err := sp.s.herdr.machine(wmachine); err == nil && wm.Home != "" {
			wcwd = tildeIn(wm.Home, wcwdRaw)
		}
	}
	rbin := sp.routerBinOn(m)
	rdirOn := sp.routerDirOn(m)
	layout := "   " + strings.ReplaceAll(memoryLayout, "\n", "\n   ")
	doc := strings.NewReplacer("{{LAYOUT}}", layout, "{{BIN}}", shellBin(rbin), "{{WKIND}}", wkind, "{{WCWD}}", wcwd, "{{BUDGET}}", fmt.Sprint(upFrontBudget>>10)).Replace(routerDoc)
	for _, name := range []string{"ROUTER.md", "CLAUDE.md", "AGENTS.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(doc), 0o600); err != nil {
			return err
		}
	}
	sp.routerDocChanged(dir, []byte(doc))
	perms, _ := json.MarshalIndent(map[string]any{"permissions": map[string]any{
		"allow": collieAllow(rbin, append(memoryRules(rdirOn),
			"Bash(herdr agent read:*)", "Bash(herdr agent list:*)", "Bash(herdr agent get:*)", "Bash(herdr pane read:*)")...),
	}}, "", "  ")
	os.MkdirAll(filepath.Join(dir, ".claude"), 0o700)
	if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), perms, 0o600); err != nil {
		return err
	}
	sp.ensureMemory()
	return nil
}

func (sp *Super) trustOwnDir(ctx context.Context, pane string) {
	if sp.s != nil && sp.s.herdr != nil {
		_ = sp.s.herdr.unlockCodexPane(ctx, pane)
	}
	dir := sp.routerDir()
	if _, m := split(pane); m != "" {
		if mc, err := sp.s.herdr.machine(m); err == nil {
			dir = sp.routerDirOn(mc)
		}
	}
	if sp.answerTrust(ctx, pane, dir) {
		log.Printf("router: trusted its own directory %s", dir)
	}
}

func (sp *Super) answerTrust(ctx context.Context, pane, dir string) bool {
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	sp.mu.Lock()
	if sp.lastTrust == nil {
		sp.lastTrust = map[string]time.Time{}
	}
	if time.Since(sp.lastTrust[pane]) < 5*time.Second {
		sp.mu.Unlock()
		return false
	}
	sp.lastTrust[pane] = time.Now()
	sp.mu.Unlock()

	tld := sp.s.tilde(dir)
	if _, m := split(pane); m != "" {
		if mc, err := sp.s.herdr.machine(m); err == nil && mc.Home != "" {
			tld = tildeIn(mc.Home, dir)
		}
	}
	rr, err := sp.s.herdr.Read(ctx, pane, "detection", "text", 0)
	if err != nil || !trustDialogFor(rr.Text, dir, tld) {
		return false
	}
	a := parseApproval(rr.Text)
	for _, c := range a.Choices {
		if isTrustChoice(c.Label) {
			sp.mu.Lock()
			var worker *Worker
			for _, w := range sp.st.Workers {
				if w.PaneID == pane && w.AttemptID != "" && !w.Ended && !w.Stopped {
					worker = w
					break
				}
			}
			sp.mu.Unlock()
			var req TaskRequest
			if worker != nil {
				req, err = sp.bindAnswer(worker, a, "", 0)
				if err != nil {
					return false
				}
			}
			if sp.choose(ctx, pane, c) == nil {
				if req.RequestID != "" {
					if err := sp.answerApproval(req, "router", c.Label); err != nil {
						log.Printf("trust approval: %v", err)
						return false
					}
				}
				sp.mu.Lock()
				sp.noteAnsweredLocked(pane)
				sp.mu.Unlock()
				return true
			}
			return false
		}
	}
	return false
}

func isTrustChoice(label string) bool {
	l := strings.ToLower(strings.TrimSpace(label))
	if strings.HasPrefix(l, "yes") && strings.Contains(l, "trust") {
		return true
	}
	return strings.HasPrefix(l, "trust and continue") || l == "trust"
}

func (sp *Super) noteAnsweredLocked(pane string) {
	if pane == "" {
		return
	}
	if sp.lastAnswer == nil {
		sp.lastAnswer = map[string]time.Time{}
	}
	sp.lastAnswer[pane] = time.Now()
}

func (sp *Super) choose(ctx context.Context, pane string, c Choice) error {
	if len(c.Keys) > 0 {
		return sp.s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": c.Keys}, nil)
	}
	if c.Text != "" {
		return sp.s.herdr.Call(ctx, "pane.send_text", map[string]any{"pane_id": pane, "text": c.Text}, nil)
	}
	return sp.s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"enter"}}, nil)
}

func pickChoice(a Approval, want string) (Choice, bool) {
	want = strings.TrimSpace(want)
	for _, c := range a.Choices {
		if c.Text != "" && c.Text == want {
			return c, true
		}
	}
	if n, err := strconv.Atoi(want); err == nil && n >= 1 && n <= len(a.Choices) {
		return a.Choices[n-1], true
	}
	var hit []Choice
	for _, c := range a.Choices {
		if want != "" && strings.Contains(strings.ToLower(c.Label), strings.ToLower(want)) {
			hit = append(hit, c)
		}
	}
	if len(hit) == 1 {
		return hit[0], true
	}
	return Choice{}, false
}

func trustDialogFor(screen, dir, tilde string) bool {
	low := strings.ToLower(screen)
	if !strings.Contains(low, "trust") || dir == "" {
		return false
	}
	if strings.Contains(screen, dir) || (tilde != "" && strings.Contains(screen, tilde)) {
		return true
	}
	if isWindowsPath(dir) && (strings.Contains(low, strings.ToLower(dir)) || (tilde != "" && strings.Contains(low, strings.ToLower(tilde)))) {
		return true
	}
	base := baseOfPath(dir)
	if base == "" {
		return false
	}
	return regexp.MustCompile(`(?m)[\\/]` + regexp.QuoteMeta(base) + `[\\/]?\s*$`).MatchString(screen)
}

func (sp *Super) closeStaleRouterWorkspaces(ctx context.Context) {
	wss, err := sp.s.herdr.Workspaces(ctx)
	if err != nil {
		return
	}
	for _, ws := range wss {
		if ws.Label == routerLabel {
			sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws.ID}, nil)
		}
	}
}

const agentFatalErrPattern = `\bapi error:\s*\d{3}\b|^[\W]*(?:⚠|■|⎿)?\s*api error\s*[:：]|please run /login|invalid api key|quota\s+(?:reached|exceeded|exhausted)\b|exceeded\s+your(?:\s+\w+){0,2}\s+quota|\binsufficient[_\s-]+quota\b|` + quotaLimitExhaustedPattern + `|rate.?limit(ed)?\b|overloaded|unauthori[sz]ed|credit\s+balance|insufficient\s+(?:balance|credits?)|out\s+of\s+credits?|unexpected status \d{3}|额度已?(?:用完|耗尽|满|不足|达到上限)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足`

var (
	agentFatalErrRe       = regexp.MustCompile(`(?i)(` + agentFatalErrPattern + `)`)
	agentErrRe            = regexp.MustCompile(`(?i)(` + agentFatalErrPattern + `|^[\W]*(⚠|■|error\b|error:|agent\s+executor\s+error\b|rpc\s+error\b|grpc\s+error\b))`)
	agentWarnRe           = regexp.MustCompile(`(?i)^[\W]*⚠(?:[\s:：\-—–·•|│\[\(【（]*(?:warn(?:ing)?\b|警告)|.*(?:is no longer available\.?\s+using\b|falling back to\b))`)
	workerToolJSONFieldRe = regexp.MustCompile(`^"[a-zA-Z0-9_.-]+"\s*:`)
)

func stripToolOutputPrefix(s string) string {
	t := strings.TrimSpace(s)
	for {
		trimmed := t
		for _, p := range []string{"└", "├", "╰", "│", "┃", "⎿"} {
			if strings.HasPrefix(trimmed, p) {
				trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, p))
			}
		}
		if trimmed == t {
			return t
		}
		t = trimmed
	}
}

func looksLikeToolJSONLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		return true
	}
	return workerToolJSONFieldRe.MatchString(t)
}

func isAgentErrLine(line string) bool {
	l := strings.TrimSpace(line)
	if l == "" {
		return false
	}
	if looksLikeToolJSONLine(stripToolOutputPrefix(l)) {
		return false
	}
	if isQuotaRemainingNotice(l) {
		return false
	}
	if agentFatalErrRe.MatchString(l) {
		return true
	}
	if agentWarnRe.MatchString(l) {
		return false
	}
	return agentErrRe.MatchString(l)
}

func isWarnContinuation(s string) bool {
	for _, p := range []string{"└", "├", "│", "⎿", "╰", "┃"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// routerScreenError scans the router's recent screen output after our last
// prompt and returns the first fatal agent/API error block, skipping non-fatal
// CLI warnings and their tree-indented continuation lines.
func routerScreenError(screen string) string {
	lines := diagnosticLines(screen)
	start := 0
	for i, l := range lines {
		if strings.Contains(l, "collie reply") || strings.Contains(l, " reply`") || strings.Contains(l, "only when the human needs a response") || strings.Contains(l, "yourself.") || strings.Contains(l, routerRetryMark) || strings.HasPrefix(strings.TrimSpace(l), "> [collie]") {
			start = i + 1
		}
	}
	for i := start; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if l == "" {
			continue
		}
		if isQuotaRemainingNotice(l) || (agentWarnRe.MatchString(l) && !agentFatalErrRe.MatchString(l)) {
			for i+1 < len(lines) {
				next := strings.TrimSpace(lines[i+1])
				if !isWarnContinuation(next) || (agentFatalErrRe.MatchString(next) && !isQuotaRemainingNotice(next)) {
					break
				}
				i++
			}
			continue
		}
		if !isAgentErrLine(l) {
			continue
		}
		msg := l
		for j := i + 1; j < len(lines) && j <= i+3; j++ {
			next := strings.TrimSpace(lines[j])
			if next == "" || strings.HasPrefix(next, "─") || strings.HasPrefix(next, "✻") || strings.HasPrefix(next, "Error ID") {
				break
			}
			msg += " " + next
		}
		if r := []rune(msg); len(r) > 240 {
			msg = string(r[:240]) + "…"
		}
		return msg
	}
	return ""
}

type routerErrorClass int

const (
	routerErrServerTransient routerErrorClass = iota // upstream 5xx / 429 burst / overload / network / timeout
	routerErrQuickTransient                          // local executor state glitch / canceled / aborted / interrupted
	routerErrPermanent                               // deterministic auth / model / bad-request / region / not-installed
)

func (c routerErrorClass) logLabel() string {
	switch c {
	case routerErrQuickTransient:
		return "transient-cancel"
	case routerErrPermanent:
		return "permanent"
	default:
		return "transient-api"
	}
}

var (
	routerPermanentErrRe = regexp.MustCompile(`(?i)(` +
		`api error:\s*(?:400|401|403|404|422)\b|` +
		`unexpected status\s*(?:400|401|403|404|422)\b|` +
		`(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:400|401|403|404|422)\b|` +
		`\b(?:401\s+unauthorized|403\s+forbidden)\b|` +
		`invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|` +
		`please run /login|not logged in|not signed in|not authenticated|authentication (?:required|failed)|` +
		`\bunauthori[sz]ed\b|\bunauthenticated\b|\bpermission[_\s]+denied\b|` +
		`token(?:\s+has)?\s+expired|auth_unavailable|\breauth\b|` +
		`invalid model|unsupported model|unknown model|model not found|no models?\s+(?:available|configured)|` +
		`invalid_request_error|failed_precondition|` +
		`context\s+length\s+exceeded|maximum\s+context\s+length|prompt\s+is\s+too\s+long|input\s+is\s+too\s+long|too\s+many\s+tokens|request\s+too\s+large|` +
		`region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported|` +
		`executable\s+file\s+not\s+found|command\s+not\s+found|failed\s+to\s+initialize\s+session\s+services|` +
		`quota\s+(?:reached|exceeded|exhausted)\b|exceeded\s+your(?:\s+\w+){0,2}\s+quota|\binsufficient[_\s-]+quota\b|` +
		quotaLimitExhaustedPattern + `|credit\s+balance|insufficient\s+(?:balance|credits?)|out\s+of\s+credits?|` +
		`登录已?失效|未登录|请重新登录|凭[据证]失效|鉴权失败|认证失败|账号被禁用|账号异常|触发风控|内容审核|模型不可用|不支持的模型|上下文超限|额度已?(?:用完|耗尽|满|不足|达到上限)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足` +
		`)`)

	routerServerBackoffErrRe = regexp.MustCompile(`(?i)(` +
		`api error:\s*(?:429|500|502|503|504|529)\b|` +
		`unexpected status\s*(?:429|500|502|503|504|529)\b|` +
		`(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:429|500|502|503|504|529)\b|` +
		`\b(?:429\s+too\s+many\s+requests|500\s+internal\s+server\s+error|502\s+bad\s+gateway|503\s+service\s+unavailable|504\s+gateway\s+timeout|529\s+overloaded)\b|` +
		`rate.?limit(?:ed|_error|\s+exceeded|\s+reached)?\b|too\s+many\s+requests|retry-after|` +
		`overloaded(?:_error)?\b|service[\s_-]+unavailable|\btemporarily\s+unavailable\b|bad[\s_-]+gateway|gateway[\s_-]+timeout|internal\s+server\s+error|` +
		`connection\s+reset(?:\s+by\s+peer)?|\beconnreset\b|connection\s+refused|dial\s+tcp|no\s+such\s+host|network\s+is\s+unreachable|` +
		`broken\s+pipe|unexpected\s+eof|tls\s+handshake\s+timeout|deadline[_\s]+exceeded|request\s+timed?\s*out|\btimed?\s*out\b|` +
		`upstream\s+stream\s+error|stream\s+error|` +
		`请求频率过高|触发限流|频率限制|网络连接|连接超时` +
		`)`)

	routerQuickTransientErrRe = regexp.MustCompile(`(?i)(` +
		`cortex_step_status_cancell?ed|step_status_cancell?ed|` +
		`expected\s+pending(?:\s+\w+){0,3}\s+step|` +
		`agent\s+executor\s+error|executor\s+error|` +
		`invalid\s+step\s+state|unexpected\s+step\s+status|step\s+already\s+completed|step\s+not\s+pending|` +
		`(?:context|operation|request|turn|step|stream|execution|task)\s+cancell?ed|` +
		`(?:code|status)\s*[:=]\s*cancell?ed|\bstatus\s+[a-z0-9_]*cancell?ed\b|\bcancell?ed\b|` +
		`(?:request|operation|stream|turn|execution)\s+aborted|\berr_aborted\b|\babort\s*error\b|` +
		`(?:turn|execution|step)\s+interrupted|` +
		`操作被取消|请求已取消|执行被中断|已取消` +
		`)`)

	routerModelErrRe   = regexp.MustCompile(`(?i)(invalid model|unsupported model|unknown model|model not found|no models?\s+(?:available|configured)|模型不可用|不支持的模型)`)
	routerContextErrRe = regexp.MustCompile(`(?i)(context\s+length\s+exceeded|maximum\s+context\s+length|prompt\s+is\s+too\s+long|input\s+is\s+too\s+long|too\s+many\s+tokens|request\s+too\s+large|上下文超限)`)
	routerRegionErrRe  = regexp.MustCompile(`(?i)(region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported)`)
)

func classifyRouterTurnError(msg string) routerErrorClass {
	s := strings.TrimSpace(msg)
	if s == "" {
		return routerErrServerTransient
	}
	if routerPermanentErrRe.MatchString(s) {
		return routerErrPermanent
	}
	if routerServerBackoffErrRe.MatchString(s) {
		return routerErrServerTransient
	}
	if routerQuickTransientErrRe.MatchString(s) {
		return routerErrQuickTransient
	}
	return routerErrServerTransient
}

func classifyRouterErrorCode(detail string) string {
	d := strings.ToLower(detail)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(d, strings.ToLower(w)) {
				return true
			}
		}
		return false
	}
	switch {
	case has("executable file not found", "command not found", "no such file or directory",
		"enoent", "not installed", "isn't installed", "is not installed",
		"没装", "未安装", "没有安装", "找不到命令", "无法找到该命令"):
		return "not_installed"
	case has("quota", "insufficient balance", "balance", "billing", "payment", "credit",
		"out of credits", "usage limit", "spending limit", "daily limit", "weekly limit",
		"monthly limit", "5-hour limit", "额度", "余额", "欠费", "账单", "充值", "配额"):
		return "quota"
	case has("429", "rate limit", "rate-limit", "too many requests", "retry-after",
		"频率限制", "限流", "请求过于频繁", "触发频率", "请求次数过多"):
		return "rate"
	case has("unauthorized", "unauthenticated", "invalid api key", "invalid apikey",
		"api key", "apikey", "credential", "credentials", "not logged in", "not signed in",
		"please log in", "please login", "log in", "login", "sign in", "auth token",
		"token expired", "token has expired", "reauth", "authentication", "auth failed",
		"401", "403", "permission denied",
		"登录", "登陆", "未登录", "凭据", "凭证", "认证", "授权", "过期", "失效", "重新登录"):
		return "auth"
	case has("network", "timeout", "timed out", "deadline exceeded", "connection refused",
		"connection reset", "dial tcp", "no such host", "dns", "temporary failure in name resolution",
		"network is unreachable", "connection",
		"网络", "超时", "连接失败", "连接被拒绝", "无法连接", "断网", "域名解析"):
		return "network"
	default:
		return "unknown"
	}
}

func formatRouterErrorNotice(rawMsg string, class routerErrorClass, retries int) string {
	code := classifyRouterErrorCode(rawMsg)
	if class == routerErrPermanent {
		switch {
		case code == "not_installed":
			return "Collie 当前配置的引擎未安装或不可用，请在顶部大脑配置里更换电脑或引擎"
		case code == "quota":
			return "Collie 当前引擎额度或余额已耗尽，请在顶部大脑配置里更换电脑或引擎"
		case routerModelErrRe.MatchString(rawMsg):
			return "Collie 当前配置的模型不可用，请在顶部大脑配置里更换模型或引擎"
		case routerContextErrRe.MatchString(rawMsg):
			return "Collie 当前会话上下文超出模型限制，可以发起交接或重启会话后再试"
		case routerRegionErrRe.MatchString(rawMsg):
			return "Collie 当前模型服务在当前网络地区不可用，请检查代理，或在顶部大脑配置里更换引擎"
		case code == "auth":
			return "Collie 当前引擎登录态或鉴权失效，请重新登录后再试，或在顶部大脑配置里更换引擎"
		default:
			return "Collie 当前请求被模型服务拒绝，请稍后再试，或在顶部大脑配置里切换模型或引擎"
		}
	}
	if retries <= 0 {
		retries = 1
	}
	if class == routerErrQuickTransient {
		return fmt.Sprintf("Collie 刚才连续遇到执行中断，自动重试 %d 次后仍未恢复；可以再发一次消息，或在顶部大脑配置里换一个引擎", retries)
	}
	switch code {
	case "rate":
		return fmt.Sprintf("Collie 触发了模型频率限制，自动重试 %d 次后仍未恢复；可以稍后再试，或在顶部大脑配置里换一个引擎", retries)
	case "network":
		return fmt.Sprintf("Collie 连接模型服务超时或网络异常，自动重试 %d 次后仍未恢复；请检查网络或代理后再试", retries)
	default:
		return fmt.Sprintf("Collie 刚才遇到模型服务异常，自动重试 %d 次后仍未恢复；可以稍后再试，或在顶部大脑配置里换一个引擎", retries)
	}
}

func (sp *Super) routerSettled(ctx context.Context, pane string) {
	sp.mu.Lock()
	asked := sp.routerAskedAt
	if asked.IsZero() || time.Since(asked) < 4*time.Second {
		sp.mu.Unlock()
		return
	}
	wasChat := sp.routerAskedChat
	kind := sp.st.Settings.RouterKind
	sp.routerAskedAt = time.Time{}
	sp.routerAskedChat = false
	sp.lastRouter = nil
	replied := false
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e.At.Before(asked) {
			break
		}
		if e.Role == "collie" {
			sp.routerRetries = 0
			sp.cancelRouterRetryLocked()
			replied = true
			break
		}
	}
	sp.mu.Unlock()
	if _, m := split(pane); m != "" {
		_, _ = sp.pullRouterFromNode(ctx, m, "", "", "", 0)
	}
	if replied {
		return
	}

	var msg string
	var class routerErrorClass
	if isRouterEnginePane(pane) {
		msg = sp.takeRouterEngineError()
		class = classifyRouterTurnError(msg)
	} else {
		rr, err := sp.s.herdr.Read(ctx, pane, "recent", "text", 60)
		if err != nil {
			return
		}
		msg = routerScreenError(rr.Text)
		class = classifyRouterTurnError(msg)
		if stop := nativeScreenStop(kind, rr.Text); stop != "" {
			msg, class = stop, routerErrPermanent
		}
	}
	if msg != "" {
		sp.mu.Lock()
		if class != routerErrPermanent {
			waits := sp.routerRetryScheduleLocked(class)
			if n := sp.routerRetries; n < len(waits) {
				sp.routerRetries++
				wait := waits[n]
				log.Printf("router %s error (%d/%d), retrying silently in %s: %s", class.logLabel(), sp.routerRetries, len(waits), wait, msg)
				sp.scheduleRouterRetryLocked(wait, wasChat, pane)
				sp.mu.Unlock()
				return
			}
		}
		attempts := sp.routerRetries
		if class == routerErrPermanent {
			attempts = 0
		}
		sp.routerRetries = 0
		sp.cancelRouterRetryLocked()
		log.Printf("router %s error surfaced (retries=%d): %s", class.logLabel(), attempts, msg)
		text := formatRouterErrorNotice(msg, class, attempts)
		for i := len(sp.st.Entries) - 1; i >= 0 && i >= len(sp.st.Entries)-6; i-- {
			if e := sp.st.Entries[i]; e.Role == "event" && e.Ref == routerName && e.Tone == "error" && e.Text == text && time.Since(e.At) < 10*time.Minute {
				sp.mu.Unlock()
				return // same failure again; one notice is enough
			}
		}
		sp.addEntryLocked("event", mainThread, text, routerName, "error")
		sp.mu.Unlock()
		return
	}
	sp.mu.Lock()
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
}

var routerRetryWait = []time.Duration{20 * time.Second, time.Minute, 3 * time.Minute}

// routerQuickRetryWait: short retry delays for transient local cancellation or
// executor state glitches that are not upstream rate-limits or outages.
var routerQuickRetryWait = []time.Duration{2 * time.Second, 5 * time.Second}

// routerRetryMark starts the retry prompt; the error scan reads from there.
// The prompt deliberately omits raw error text so wrapped terminal lines never
// self-trigger routerScreenError.
const (
	routerRetryMark   = "[collie] Your last turn stopped"
	routerRetryPrompt = routerRetryMark + " after a temporary interruption. Carry on with what you were doing; the events you had are still yours to handle."
)

func (sp *Super) routerRetryScheduleLocked(class routerErrorClass) []time.Duration {
	if class == routerErrQuickTransient {
		if sp != nil && len(sp.routerQuickRetryWaits) > 0 {
			return sp.routerQuickRetryWaits
		}
		return routerQuickRetryWait
	}
	if sp != nil && len(sp.routerRetryWaits) > 0 {
		return sp.routerRetryWaits
	}
	return routerRetryWait
}

func (sp *Super) cancelRouterRetryLocked() {
	if sp == nil {
		return
	}
	sp.routerRetryGen++
	if sp.routerRetryTimer != nil {
		sp.routerRetryTimer.Stop()
		sp.routerRetryTimer = nil
	}
	wasRetrying := sp.routerRetrying
	sp.routerRetrying = false
	sp.routerRetryWasChat = false
	sp.routerRetryNextAt = time.Time{}
	if wasRetrying {
		sp.wakeSubscribersLocked()
	}
}

func (sp *Super) cancelRouterRetry() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
}

func (sp *Super) scheduleRouterRetryLocked(wait time.Duration, wasChat bool, pane string) {
	if wait < 0 {
		wait = 0
	}
	sp.routerRetryGen++
	gen := sp.routerRetryGen
	if sp.routerRetryTimer != nil {
		sp.routerRetryTimer.Stop()
	}
	sp.routerRetrying = true
	sp.routerRetryWasChat = wasChat
	sp.routerRetryPane = pane
	sp.routerRetryNextAt = time.Now().Add(wait)
	sp.routerRetryTimer = time.AfterFunc(wait, func() {
		sp.runRouterRetry(gen, wasChat, pane)
	})
	sp.wakeSubscribersLocked()
}

// runRouterRetry nudges Collie to carry on after a transient error, unless
// another turn, reply, or restart has already superseded it.
func (sp *Super) runRouterRetry(gen uint64, wasChat bool, pane string) {
	sp.deliveryGate.RLock()
	defer sp.deliveryGate.RUnlock()
	sp.mu.Lock()
	if sp.routerRetryGen != gen {
		sp.mu.Unlock()
		return
	}
	sp.routerRetryTimer = nil
	sp.routerRetryNextAt = time.Time{}
	busy := !sp.routerAskedAt.IsZero() || sp.routerLaunching
	if busy {
		sp.routerRetrying = false
		sp.routerRetryWasChat = false
		sp.wakeSubscribersLocked()
		sp.mu.Unlock()
		return
	}
	srv := sp.s
	sp.mu.Unlock()

	if srv == nil || (!isRouterEnginePane(pane) && srv.herdr == nil) {
		sp.mu.Lock()
		if sp.routerRetryGen == gen {
			sp.routerRetrying = false
			sp.routerRetryWasChat = false
			sp.wakeSubscribersLocked()
		}
		sp.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	live, ok := sp.liveAgents(ctx)
	sp.mu.Lock()
	selected := ok && live[routerName].Pane == pane && sp.routerRetryGen == gen
	if selected && isRouterEnginePane(pane) && live[routerName].Status == "working" {
		selected = false
	}
	if !selected && sp.routerRetryGen == gen {
		sp.cancelRouterRetryLocked()
	}
	sp.mu.Unlock()
	if !selected {
		return
	}
	var retryErr error
	if isRouterEnginePane(pane) {
		retryErr = sp.sendRouterEngine(ctx, routerRetryPrompt, nil, false)
	} else {
		retryErr = srv.herdr.Prompt(ctx, pane, routerRetryPrompt)
	}
	if retryErr != nil {
		if !errors.Is(retryErr, errRouterEngineBusy) {
			log.Printf("router retry: %v", retryErr)
		}
		sp.mu.Lock()
		if sp.routerRetryGen == gen {
			sp.routerRetrying = false
			sp.routerRetryWasChat = false
			sp.wakeSubscribersLocked()
		}
		sp.mu.Unlock()
		return
	}
	sp.mu.Lock()
	if sp.routerRetryGen == gen {
		sp.routerRetrying = false
		sp.routerRetryWasChat = false
		if sp.routerAskedAt.IsZero() {
			sp.routerAskedAt = time.Now()
			sp.routerAskedChat = wasChat
		}
		sp.wakeSubscribersLocked()
	}
	sp.mu.Unlock()
}

func (sp *Super) routerArgsLocked() []string {
	st := sp.st.Settings
	args := append(append([]string{}, st.RouterArgs...), modelArgs(st.RouterKind, st.RouterModel, st.RouterEffort)...)
	return withBypass(args, st.RouterKind)
}

func (sp *Super) setRouterRun(run [2]string) {
	sp.routerRun = &run
	b, _ := json.Marshal(run)
	sp.db.Exec(`INSERT INTO kv(k,v) VALUES('router_run',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(b))
}

func (sp *Super) routerRunLocked() *[2]string {
	if sp.routerRun == nil {
		var raw string
		var run [2]string
		if sp.db.QueryRow(`SELECT v FROM kv WHERE k='router_run'`).Scan(&raw) == nil && json.Unmarshal([]byte(raw), &run) == nil {
			sp.routerRun = &run
		}
	}
	return sp.routerRun
}

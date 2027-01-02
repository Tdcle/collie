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
	"strings"
	"time"
)

func (sp *Super) routerDir() string { return filepath.Join(sp.dir, "router") }

var routerLaunchBackoffSchedule = []time.Duration{3 * time.Second, 10 * time.Second, 30 * time.Second}

func (sp *Super) routerLaunchCooldownLocked() time.Duration {
	if sp == nil || sp.routerLaunchAt.IsZero() {
		return 0
	}
	waits := routerLaunchBackoffSchedule
	if len(sp.routerLaunchBackoff) > 0 {
		waits = sp.routerLaunchBackoff
	}
	idx := sp.routerLaunchFailures - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(waits) {
		idx = len(waits) - 1
	}
	return waits[idx]
}

func (sp *Super) ensureRouter(ctx context.Context) {
	sp.ensureRouterAfter(ctx, nil, nil)
}

func (sp *Super) ensureRouterAfter(ctx context.Context, ticket *handoffRecord, rotation *handover) {
	if sp.s == nil {
		return
	}
	sp.mu.Lock()
	if !sp.routerEngineEnabledLocked() {
		sp.mu.Unlock()
		return
	}
	if sp.routerLaunching || time.Since(sp.routerLaunchAt) < sp.routerLaunchCooldownLocked() {
		sp.mu.Unlock()
		return
	}
	sp.routerLaunching, sp.routerLaunchAt = true, time.Now()
	if rotation != nil {
		sp.routerBusy.observe(sp.routerLaunchAt.UnixMilli(), true)
	}
	st := sp.st.Settings
	sp.mu.Unlock()

	go func() {
		defer func() {
			sp.mu.Lock()
			sp.routerLaunching = false
			if rotation != nil {
				sp.routerBusy.observe(time.Now().UnixMilli(), false)
			}
			sp.mu.Unlock()
		}()
		var (
			targetMachine *Machine
			kind          string
			resolveErr    error
		)
		if engineDriverName(kinds[st.RouterKind]) != "" && (sp.s.fleet == nil || st.RouterMachine == "") {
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
		sp.mu.Unlock()
		if sp.s != nil {
			effort = sp.s.clampEffortFor(machineID, kind, model, effort)
		} else {
			effort = effectiveEffort(kind, model, effort)
		}
		sp.setRouterRun([2]string{model, effort})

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
		resumed, err := sp.openRouterEngine(lctx, targetMachine, kind, rdir, model, effort)
		var watch handoverWatch
		defer func() { sp.saveWatch(watch) }()
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if err != nil {
			sp.recordRouterLaunchErrorLocked(err)
			return
		}
		sp.routerLaunchFailures = 0
		sp.routerFresh = !resumed
		if !resumed && sp.routerEngine != nil {
			sp.routerEngine.handoff = ticket
			sp.routerEngine.rotated = rotation != nil
			if rotation != nil {
				watch = handoverWatch{ID: sp.routerEngine.HandleID, Session: sp.routerEngine.SessionID, At: time.Now().UnixMilli()}
				sp.routerEngine.watch = watch
			}
		}
		sp.routerActiveMachine = machineID
		if rotation != nil && rotation.silent && !resumed {
			return
		}
		where := kind
		if !targetMachine.Local && targetMachine.Name != "" {
			where = kind + " @ " + targetMachine.Name
		}
		if resumed {
			sp.addEntryLocked("event", mainThread, "Collie 已续接会话（"+where+"）", routerName, "info")
		} else {
			sp.addEntryLocked("event", mainThread, "Collie 已唤醒（"+where+"）", routerName, "info")
		}
	}()
}

func (sp *Super) recordRouterLaunchErrorLocked(err error) {
	sp.routerLaunchFailures++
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
	return sp.restartAfterHandover(ctx, nil, nil)
}

func (sp *Super) requeueRouterTriggersLocked(list []*Trigger) int {
	requeued := 0
	for _, t := range list {
		if t == nil || t.OutboxID != "" || t.Status != "delivered" {
			continue
		}
		t.Status = "queued"
		if sp.st.trigger(t.ID) == nil {
			sp.st.Triggers = append(sp.st.Triggers, t)
		}
		if !contains(t.Targets, routerName) {
			t.Targets = append(t.Targets, routerName)
		}
		sp.markTriggerDirtyLocked(t.ID)
		requeued++
	}
	if requeued > 0 {
		sp.wakeSubscribersLocked()
		sp.wakeRouterTriggersLocked()
	}
	return requeued
}

func (sp *Super) restartAfterHandover(ctx context.Context, h *handover, ticket *handoffRecord) error {
	if !sp.closeRouterForHandover(ctx, true, h) {
		return fmt.Errorf("router session changed")
	}
	if err := sp.finishInstructionsGuard(); err != nil {
		return err
	}
	sp.mu.Lock()
	if h == nil {
		if !sp.routerAskedAt.IsZero() && len(sp.lastRouter) > 0 {
			replied := false
			for i := len(sp.st.Entries) - 1; i >= 0; i-- {
				e := sp.st.Entries[i]
				if e.At.Before(sp.routerAskedAt) {
					break
				}
				if e.Role == "collie" {
					replied = true
					break
				}
			}
			if !replied {
				sp.requeueRouterTriggersLocked(sp.lastRouter)
			}
		}
		if len(sp.routerBlocked) > 0 {
			sp.requeueRouterTriggersLocked(sp.routerBlocked)
		}
	}
	sp.lastRouter = nil
	sp.routerBlocked = nil
	sp.routerLaunchAt = time.Time{}
	sp.routerLaunchFailures = 0
	sp.routerActiveMachine = ""
	sp.routerAskedAt = time.Time{}
	sp.routerAskedChat = false
	sp.routerFresh = false
	sp.routerTurns = 0
	sp.routerTurnKnown = false
	sp.routerUsage = ctxUsage{}
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
	sp.ensureRouterAfter(ctx, ticket, h)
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
	if sp.s != nil {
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

func routerEntryFileForKind(kind string) string {
	if kinds[kind] == "claude" {
		return "CLAUDE.md"
	}
	return "AGENTS.md"
}

func (sp *Super) writeRouterFilesFor(m *Machine) error {
	dir := sp.routerDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sp.mu.Lock()
	rkind := sp.st.Settings.RouterKind
	wkind := sp.st.Settings.WorkerKind
	wmachine := sp.st.Settings.WorkerMachine
	wcwdRaw := sp.st.Settings.WorkerCwd
	sp.mu.Unlock()
	wcwd := sp.s.tilde(wcwdRaw)
	if wmachine != "" && sp.s != nil && sp.s.fleet != nil {
		if wm, err := sp.s.fleet.machine(wmachine); err == nil && wm.Home != "" {
			wcwd = tildeIn(wm.Home, wcwdRaw)
		}
	}
	rbin := sp.routerBinOn(m)
	rdirOn := sp.routerDirOn(m)
	layout := "   " + strings.ReplaceAll(memoryLayout, "\n", "\n   ")
	doc := strings.NewReplacer("{{LAYOUT}}", layout, "{{BIN}}", shellBin(rbin), "{{WKIND}}", wkind, "{{WCWD}}", wcwd, "{{BUDGET}}", fmt.Sprint(upFrontBudget>>10)).Replace(routerDoc)
	entry := routerEntryFileForKind(rkind)
	for _, name := range []string{"ROUTER.md", entry} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(doc), 0o600); err != nil {
			return err
		}
	}
	stale := "CLAUDE.md"
	if entry == "CLAUDE.md" {
		stale = "AGENTS.md"
	}
	_ = os.Remove(filepath.Join(dir, stale))
	sp.routerDocChanged(dir, []byte(doc))
	perms, _ := json.MarshalIndent(map[string]any{"permissions": map[string]any{
		"allow": collieAllow(rbin, memoryRules(rdirOn)...),
	}}, "", "  ")
	os.MkdirAll(filepath.Join(dir, ".claude"), 0o700)
	if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), perms, 0o600); err != nil {
		return err
	}
	sp.ensureMemory()
	return nil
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

// Match diagnostics at the start of a native error or inside an explicit
// error envelope. A mention of a model, 413 or encrypted data isn't enough.
const (
	routerErrorLead = `(?i)^(?:⚠\s*)?(?:(?:provider|model service|upstream|codex|agy)(?: error)?[:：]\s*|` +
		`(?:(?:agent\s+)?executor error|(?:upstream )?stream error|failed to construct executor|` +
		`(?:api |acp disguised )?error|rpc(?: error)? -?\d+|request failed|unexpected status 400|http 400)\b[^\n]*?)?`
	routerEncryptedItem = `encrypted[ _-]+(?:reasoning(?:[ _-]+content)?|content)\b`
)

var (
	routerModelErrRe = regexp.MustCompile(routerErrorLead + `(?:\b(?:` +
		`(?:invalid|unsupported|unknown) model|no models? (?:available|configured|specified|selected)|` +
		`(?:plan )?model (?:is )?(?:not (?:specified|configured|set|found|supported)|required|missing)|` +
		`(?:missing|unspecified) model(?: configuration)?|you must specify a valid model|cannot resolve model|` +
		`model ["'][^"']+["'] (?:is )?(?:unsupported|invalid|unknown|not (?:found|supported|configured))|` +
		`no provider is configured|has no llm config)\b|未(?:配置|指定)模型|模型未(?:配置|指定)|模型不可用|不支持的模型)`)
	routerPayloadRe = regexp.MustCompile(routerErrorLead + `(?:` +
		`\b(?:api error:\s*|(?:unexpected status|http(?: error)?|status(?: code)?)[ :=]+)413\b|` +
		`\(\s*413\s*\)|\b(?:413\s+)?(?:payload|request(?:[ _-]+(?:entity|body))?)[ _-]+(?:is )?too[ _-]+large\b|请求体过大)`)
	routerEncryptedRe = regexp.MustCompile(routerErrorLead + `\b(?:` +
		`(?:the )?` + routerEncryptedItem + `[^\n]{0,80}\b(?:` +
		`(?:could not|cannot|failed to|unable to) (?:be )?(?:decrypt(?:ed)?|verif(?:y|ied))|` +
		`(?:decryption|verification) (?:failed|failure|error)|mismatched|corrupted)\b|` +
		`(?:(?:failed to|unable to|cannot|could not) (?:verify|decrypt)(?: the)?|invalid|corrupted)[ _-]+` + routerEncryptedItem + `)`)

	routerPermanentErrRe = regexp.MustCompile(`(?i)(` +
		`api error:\s*(?:400|401|403|404|422)\b|` +
		`unexpected status\s*(?:400|401|403|404|422)\b|` +
		`(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:400|401|403|404|422)\b|` +
		`\bnot_found\s*\(\s*code\s+404\s*\)|` +
		`\b(?:401\s+unauthorized|403\s+forbidden)\b|` +
		`invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|` +
		`please run /login|not logged in|not signed in|not authenticated|authentication (?:required|failed)|` +
		`\bunauthori[sz]ed\b|\bunauthenticated\b|\bpermission[_\s]+denied\b|` +
		`token(?:\s+has)?\s+expired|auth_unavailable|\breauth\b|` +
		`invalid_request_error|failed_precondition|` +
		`context\s+length\s+exceeded|maximum\s+context\s+length|prompt\s+is\s+too\s+long|input\s+is\s+too\s+long|too\s+many\s+tokens|` +
		`region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported|` +
		`executable\s+file\s+not\s+found|command\s+not\s+found|failed\s+to\s+initialize\s+session\s+services|` +
		`quota\s+(?:reached|exceeded|exhausted)\b|exceeded\s+your(?:\s+\w+){0,2}\s+quota|\binsufficient[_\s-]+quota\b|` +
		workerContentBlockPattern + `|` +
		quotaLimitExhaustedPattern + `|` + hardBudgetOr402Pattern + `|credit\s+balance|insufficient\s+(?:balance|credits?)|out\s+of\s+credits?|` +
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

	routerContextErrRe = regexp.MustCompile(`(?i)(context\s+length\s+exceeded|maximum\s+context\s+length|prompt\s+is\s+too\s+long|input\s+is\s+too\s+long|too\s+many\s+tokens|上下文超限)`)
	routerRegionErrRe  = regexp.MustCompile(`(?i)(region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported)`)
)

// Only called for native diagnostics, never for successful assistant output.
func routerFastFailNotice(msg string) string {
	switch {
	case strings.EqualFold(msg, "ACP stopReason: refusal") || isWorkerContentBlockedError(msg):
		return "当前模型拒绝了本次请求，已停止自动重试。请调整请求，或手动更换模型后再试"
	case routerModelErrRe.MatchString(msg):
		return "主脑模型不可用或未配置，请在顶部大脑配置里选择可用模型后重启会话"
	case routerPayloadRe.MatchString(msg):
		return "主脑请求体过大，请缩短消息、拆分附件，或交接上下文后再试"
	case routerEncryptedRe.MatchString(msg):
		return "当前会话的加密内容无法校验或解密，已停止自动重试。请手动重启会话后再试"
	}
	return ""
}

func classifyRouterTurnError(msg string) routerErrorClass {
	s := strings.TrimSpace(msg)
	if s == "" {
		return routerErrServerTransient
	}
	if isTransientNotFoundError(s) {
		return routerErrQuickTransient
	}
	if isAgyVerificationError(s) || routerFastFailNotice(s) != "" || routerPermanentErrRe.MatchString(stripTimeBudgetPhrases(s)) {
		return routerErrPermanent
	}
	if routerServerBackoffErrRe.MatchString(s) || isTimeBudgetTimeoutError(s) {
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
	case isAgyVerificationError(detail):
		return "auth"
	case isHardBudgetOr402Error(detail) || has("quota", "insufficient balance", "balance", "billing", "payment", "credit",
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
	case isTimeBudgetTimeoutError(detail) || has("network", "timeout", "timed out", "deadline exceeded", "connection refused",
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
		if isAgyVerificationError(rawMsg) {
			return "Collie 当前 Antigravity 账号触发了 Google 安全验证（Verification Required），请在对应电脑完成浏览器验证后再试，或在顶部大脑配置里更换引擎"
		}
		if notice := routerFastFailNotice(strings.TrimSpace(rawMsg)); notice != "" {
			return notice
		}
		switch {
		case code == "not_installed":
			return "Collie 当前配置的引擎未安装或不可用，请在顶部大脑配置里更换电脑或引擎"
		case code == "quota":
			return "Collie 当前引擎额度或余额已耗尽，请在顶部大脑配置里更换电脑或引擎"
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
	// A completed native turn is authoritative even if it took less than
	// four seconds. Recheck the live handle under the lock before settling.
	if re := sp.routerEngine; re != nil {
		if live := re.liveView(); live.Pane != pane || !live.Ready {
			sp.mu.Unlock()
			return
		}
	} else if time.Since(asked) < 4*time.Second {
		sp.mu.Unlock()
		return
	}
	if asked.IsZero() {
		sp.mu.Unlock()
		return
	}
	guardGen := sp.instructions.gen.Load()
	wasChat := sp.routerAskedChat
	batch := sp.lastRouter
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
	// Consume this turn's diagnostic before remote sync can yield to a new turn.
	msg := sp.takeRouterEngineErrorLocked()
	sp.mu.Unlock()
	if _, m := split(pane); m != "" {
		_, _ = sp.pullRouterFromNode(ctx, m, "", "", "", 0)
	}
	// A partial reply cannot turn an explicit terminal rejection into success.
	if replied && routerFastFailNotice(msg) == "" && !isHardBudgetOr402Error(msg) && !isAgyVerificationError(msg) {
		sp.mu.Lock()
		sp.routerBlocked = nil
		sp.mu.Unlock()
		sp.verifyInstructionsGuard(guardGen, true)
		return
	}

	class := classifyRouterTurnError(msg)
	if msg != "" {
		sp.mu.Lock()
		var waits []time.Duration
		if class != routerErrPermanent {
			waits = sp.routerRetryScheduleLocked(class)
			if isTransientNotFoundError(msg) && len(waits) > 1 {
				waits = waits[:1]
			}
		}
		n, retryGen := sp.routerRetries, sp.routerRetryGen
		sp.mu.Unlock()
		guardErr := sp.verifyInstructionsGuard(guardGen, n >= len(waits))
		sp.mu.Lock()
		if guardErr != nil || retryGen != sp.routerRetryGen || !sp.routerAskedAt.IsZero() || sp.dream != nil {
			sp.mu.Unlock()
			return
		}
		if n < len(waits) {
			sp.routerRetries++
			sp.routerBlocked = batch
			wait := waits[n]
			log.Printf("router %s error (%d/%d), retrying silently in %s: %s", class.logLabel(), sp.routerRetries, len(waits), wait, msg)
			sp.scheduleRouterRetryLocked(wait, wasChat, pane)
			var watch handoverWatch
			if re := sp.routerEngine; re != nil && re.watch.ID != "" && re.watch.Turns < 2 {
				re.watch.Bad = true
				watch = re.watch
			}
			sp.mu.Unlock()
			sp.saveWatch(watch)
			return
		}
		attempts := sp.routerRetries
		if class == routerErrPermanent {
			attempts = 0
		}
		if !replied && !strings.EqualFold(strings.TrimSpace(msg), "ACP stopReason: refusal") && !routerPayloadRe.MatchString(msg) && !isWorkerContentBlockedError(msg) {
			sp.routerBlocked = batch
		} else {
			sp.routerBlocked = nil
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
	sp.verifyInstructionsGuard(guardGen, true)
	sp.mu.Lock()
	sp.routerBlocked = nil
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
}

var routerRetryWait = []time.Duration{20 * time.Second, time.Minute, 3 * time.Minute}

// routerQuickRetryWait: short retry delays for transient local cancellation or
// executor state glitches that are not upstream rate-limits or outages.
var routerQuickRetryWait = []time.Duration{2 * time.Second, 5 * time.Second}

// routerRetryMark starts the retry prompt delivered after a transient turn interruption.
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

	if srv == nil {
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
	if selected && live[routerName].Status == "working" {
		selected = false
	}
	if !selected && sp.routerRetryGen == gen {
		sp.cancelRouterRetryLocked()
	}
	sp.mu.Unlock()
	if !selected {
		return
	}
	retryErr := sp.sendRouterEngine(ctx, routerRetryPrompt, nil, false)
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

func (sp *Super) routerArgsFor(st Settings) []string {
	effort := effectiveEffort(st.RouterKind, st.RouterModel, st.RouterEffort)
	if sp.s != nil {
		effort = sp.s.clampEffortFor(st.RouterMachine, st.RouterKind, st.RouterModel, st.RouterEffort)
	}
	args := append(append([]string{}, st.RouterArgs...), modelArgs(st.RouterKind, st.RouterModel, effort)...)
	return withBypass(args, st.RouterKind)
}

func (sp *Super) routerArgsLocked() []string {
	return sp.routerArgsFor(sp.st.Settings)
}

func (sp *Super) setRouterRun(run [2]string) {
	sp.mu.Lock()
	sp.routerRun = &run
	sp.mu.Unlock()
	if sp.db == nil {
		return
	}
	b, _ := json.Marshal(run)
	sp.db.Exec(`INSERT INTO kv(k,v) VALUES('router_run',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(b))
}

func (sp *Super) routerRunLocked() *[2]string {
	if sp.routerRun == nil {
		if rdb := sp.readDB(); rdb != nil {
			var raw string
			var run [2]string
			if rdb.QueryRow(`SELECT v FROM kv WHERE k='router_run'`).Scan(&raw) == nil && json.Unmarshal([]byte(raw), &run) == nil {
				sp.routerRun = &run
			}
		}
	}
	return sp.routerRun
}

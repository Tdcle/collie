package collie

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
)

// workerRetryWait defines the exponential backoff delays before each automatic
// retry of a worker turn that stopped on a transient model API error (max 2
// automatic retries). Tests can override Super.workerRetryWaits per instance.
var workerRetryWait = []time.Duration{15 * time.Second, 45 * time.Second}

const (
	defaultWorkerFastSettleDelay   = 4 * time.Second
	defaultWorkerBgRecheckInterval = 5 * time.Second
	// workerRetryMark starts every automatic worker retry prompt. It intentionally
	// contains no API error keywords or bracketed control prefix so wrapped prompt
	// lines on the terminal never self-trigger error detection or safety filters,
	// and serves as the screen-scan anchor.
	workerRetryMark   = "Retrying after a temporary model interruption"
	workerRetryPrompt = workerRetryMark + " — please continue your previous task from where you left off."
)

type workerAPIError struct {
	Message   string
	Retryable bool
}

type workerStatusOverlay struct {
	Status    string
	LastError string
}

// quotaLimitExhaustedPattern matches explicit quota/usage limit exhaustion
// (requiring an exhaustion predicate or 0% remaining) without matching
// informational remaining-quota notices like "weekly limit: 12% left".
const quotaLimitExhaustedPattern = `(?:usage|spending|billing|daily|weekly|monthly|5[\s-]*hour|quota)\s+limit(?:\s+(?:has\s+been\s+|is\s+|was\s+)?(?:reached|exceeded|exhausted|hit)\b|[^\n]*\b0%\s*(?:left|remaining|available)\b)|\b0%\s+of\s+(?:your\s+)?(?:[\w-]+\s+){0,2}(?:limit|quota)\s+(?:left|remaining|available)\b|limit\s+(?:reached|exceeded|exhausted)\b|(?:hit|reached|exceeded|exhausted)\s+(?:your|the)(?:\s+[\w-]+){0,2}\s+limit\b`

var (
	quotaHardExhaustedRe = regexp.MustCompile(`(?i)(?:` + quotaLimitExhaustedPattern + `|quota\s+(?:reached|exceeded|exhausted)\b|exceeded\s+your(?:\s+\w+){0,2}\s+quota\b|\binsufficient[_\s-]+quota\b|\b0%\s*(?:left|remaining|available)\b|\bapi error:\s*\d{3}\b|unexpected status\s+\d{3}\b)`)

	// quotaRemainingNoticeRe matches non-fatal quota heads-up / remaining
	// balance notices (e.g. Codex "weekly limit: 12% left" or "Heads up, you
	// have less than 25% of your weekly limit left.") so they are never
	// mistaken for fatal quota exhaustion.
	quotaRemainingNoticeRe = regexp.MustCompile(`(?i)(?:` +
		`(?:usage|spending|billing|daily|weekly|monthly|5[\s-]*hour|quota)\s+limit[^\n]*\b(?:[1-9]\d*(?:\.\d+)?%\s*(?:left|remaining|available)|(?:left|remaining|available)\b)|` +
		`\b[1-9]\d*(?:\.\d+)?%\s+of\s+(?:your\s+)?(?:[\w-]+\s+){0,2}(?:limit|quota)\s+(?:left|remaining|available)\b|` +
		`\bless\s+than\s+[1-9]\d*(?:\.\d+)?%\s+(?:of\s+(?:your\s+)?(?:[\w-]+\s+){0,2}(?:limit|quota)\s+)?(?:left|remaining|available)\b|` +
		`\bheads\s+up\b[^\n]*(?:limit|quota)[^\n]*(?:left|remaining|available)\b|` +
		`\b[1-9]\d*(?:\.\d+)?%\s*(?:left|remaining|available)\b[^\n]*(?:resets?\s+(?:at|in)|/status|limit|quota)` +
		`)`)
)

// isQuotaRemainingNotice reports whether s is a non-fatal remaining-quota
// heads-up/status line (as opposed to true 0% / reached / exceeded exhaustion).
func isQuotaRemainingNotice(s string) bool {
	if s == "" || quotaHardExhaustedRe.MatchString(s) {
		return false
	}
	return quotaRemainingNoticeRe.MatchString(s)
}

// workerQuotaRe matches explicit model API, auth, quota, network, and HTTP
// status errors emitted by agent CLIs.
var workerQuotaRe = regexp.MustCompile(`(?i)(` + quotaLimitExhaustedPattern + `|free trial|quota\s+(?:exceeded|reached|exhausted)\b|exceeded your( current)? quota|insufficient[_\s-]+quota|resource.?exhausted|rate.?limit(?:ed|_error)?\b|too many requests|credit balance|insufficient (?:balance|credits?)|out of credits?|please run /login|not logged in|not authenticated|authentication required|authentication failed|unauthori[sz]ed|\bunauthenticated\b|\bpermission_denied\b|invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|failed to initialize session services|invalid model|unsupported model|unknown model|model not found|no models? (?:available|configured)|(?:\bapi error:\s*\d{3}\b|^api error\s*[:：])|upstream stream error|stream error:\s*(?:unexpected status|.+)|failed_precondition|service[\s_-]+unavailable|bad[\s_-]+gateway|gateway[\s_-]+timeout|temporarily unavailable|overloaded(?:_error)?\b|connection reset(?:\s+by\s+peer)?|\beconnreset\b|unexpected status \d{3}|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:401|403|429|500|502|503|504|529)\b|\b(?:401\s+unauthorized|403\s+forbidden|429\s+too many requests|500\s+internal server error|502\s+bad gateway|503\s+service unavailable|504\s+gateway timeout|529\s+overloaded)\b|try again (?:at|in) |auth_unavailable|登录已?失效|未登录|请重新登录|账号被禁用|账号异常|触发风控|内容审核|额度已?(?:用完|耗尽|满)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|登录二维码已过期|请求频率过高|触发限流)`)

// workerSummaryLeadRe identifies lines in a worker's assistant transcript or
// terminal stop area that are structured CLI/API error outputs rather than
// normal prose or tool stdout discussing status codes or rate limits.
var workerSummaryLeadRe = regexp.MustCompile(`(?i)^(?:api error\b|error(?:\s+from\b|\s*[:：])|fatal\s*[:：]|rpc error\b|grpc error\b|request failed\b|api request failed\b|an error occurred\b|upstream stream error\b|stream error\b|failed_precondition\b|resource_exhausted\b|unauthenticated\b|permission_denied\b|unavailable\b|service[\s_-]+unavailable\b|bad[\s_-]+gateway\b|gateway[\s_-]+timeout\b|too many requests\b|rate.?limit(?:ed|_error|\s+exceeded|\s+reached)?\b|overloaded(?:_error)?\b|connection reset\b|unexpected status\s+\d{3}\b|http(?:\s+error)?\s+(?:400|401|403|404|422|429|500|502|503|504|529)\b|status(?:\s+code)?[\s:=]+(?:400|401|403|404|422|429|500|502|503|504|529)\b|(?:401|403|429|500|502|503|504|529)\s+(?:unauthorized|forbidden|too many requests|internal server error|bad gateway|service unavailable|gateway timeout|overloaded)\b|invalid api key\b|no api key\b|missing api key\b|invalid model\b|unsupported model\b|unknown model\b|model not found\b|authentication (?:failed|required)\b|not authenticated\b|not logged in\b|unauthori[sz]ed\b|(?:third[\s-]*party\s+)?quota\s+(?:exceeded|reached|exhausted)\b|insufficient[_\s-]+quota\b|exceeded your\b|` + quotaLimitExhaustedPattern + `|rate\s*/\s*usage\s+limit\s+(?:reached|exceeded|exhausted|hit)\b|you'?ve hit your\b|you have reached your\b|credit balance\b|insufficient (?:balance|credits?)\b|out of credits?\b|please run /login\b|auth_unavailable\b|failed to (?:call|connect|initialize|stream|send|complete)\b|登录已?失效|未登录|请重新登录|账号被禁用|账号异常|触发风控|内容审核|额度已?(?:用完|耗尽|满)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|登录二维码已过期|请求频率过高|触发限流)`)

// workerNonRetryableRe matches permanent auth, permission, model, precondition,
// or quota errors that should fail immediately without backoff retries.
var workerNonRetryableRe = regexp.MustCompile(`(?i)(api error:\s*(?:400|401|403|404|422)\b|unexpected status\s*(?:400|401|403|404|422)\b|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:400|401|403|404|422)\b|\b(?:401\s+unauthorized|403\s+forbidden)\b|invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|please run /login|not logged in|not authenticated|authentication required|authentication failed|\bunauthori[sz]ed\b|\bunauthenticated\b|\bpermission_denied\b|token(?: has)? expired|auth_unavailable|invalid model|unsupported model|unknown model|model not found|no models? (?:available|configured)|invalid_request_error|` + quotaLimitExhaustedPattern + `|free trial|quota\s+(?:exceeded|reached|exhausted)\b|exceeded your( current)? quota|insufficient[_\s-]+quota|credit balance|insufficient (?:balance|credits?)|out of credits?|failed to initialize session services|登录已?失效|未登录|请重新登录|账号被禁用|账号异常|触发风控|内容审核|额度已?(?:用完|耗尽|满)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|登录二维码已过期)`)

// workerRetryableRe matches transient upstream, overload, rate-limit, and
// transport errors eligible for bounded exponential-backoff retry.
var workerRetryableRe = regexp.MustCompile(`(?i)(api error:\s*(?:429|500|502|503|504|529)\b|unexpected status\s*(?:429|500|502|503|504|529)\b|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:429|500|502|503|504|529)\b|\b(?:429|500|502|503|504|529)\b(?:\s*(?:too many requests|internal server error|bad gateway|service unavailable|gateway timeout|overloaded))?|upstream stream error|stream error|overloaded(?:_error)?\b|rate.?limit(?:ed|_error|\s+exceeded|\s+reached)?\b|too many requests|service[\s_-]+unavailable|\btemporarily unavailable\b|bad[\s_-]+gateway|gateway[\s_-]+timeout|connection reset(?:\s+by\s+peer)?|\beconnreset\b|broken pipe|unexpected eof|tls handshake timeout|deadline_exceeded|context deadline exceeded|request timed out|请求频率过高|触发限流)`)

var workerToolCallHeaderRe = regexp.MustCompile(`^(?:[•●⏺]\s+[A-Za-z][A-Za-z0-9_.-]*\(|•\s+(?:Ran|Called|Explored|Edited|Created|Deleted|Wrote|Read|Searched|Listed)\b)`)

const workerLineTrimCutset = "⎿⏺●•✗✘⚠■>❯ "

func trimWorkerErrorLine(s string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(s), workerLineTrimCutset))
}

func isToolOutputLine(line string) bool {
	t := strings.TrimSpace(line)
	for _, p := range []string{"└", "├", "╰", "│", "┃"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func isToolCallHeaderLine(line string) bool {
	return workerToolCallHeaderRe.MatchString(strings.TrimSpace(line))
}

func hasExplicitErrorPrefix(line string) bool {
	t := strings.TrimSpace(line)
	for _, p := range []string{"⚠", "■", "✗", "✘"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

type screenLineInfo struct {
	raw     string
	trimmed string
	isTool  bool
}

func parseCodeFenceLine(s string) (marker byte, length int, info string, ok bool) {
	t := strings.TrimSpace(s)
	if len(t) < 3 {
		return 0, 0, "", false
	}
	ch := t[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	return ch, n, strings.TrimSpace(t[n:]), true
}

// Remove examples before scanning a bounded terminal tail. A footer inside a
// fence is sample text too, even if the opening delimiter is far upscreen.
func diagnosticLines(screen string) []string {
	lines := strings.Split(screen, "\n")
	var fence byte
	var width int
	prose := false
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		bullet := strings.HasPrefix(line, "⏺ ") || strings.HasPrefix(line, "● ") || strings.HasPrefix(line, "• ")
		content := line
		if bullet {
			_, content, _ = strings.Cut(line, " ")
		}
		marker, n, rest, delimiter := parseCodeFenceLine(content)
		if fence != 0 {
			if delimiter && marker == fence && n >= width && rest == "" {
				fence = 0
			}
			lines[i] = ""
			continue
		}
		if delimiter && (marker == '~' || !strings.ContainsRune(rest, 0x60)) {
			fence, width = marker, n
			lines[i] = ""
			continue
		}
		if hasExplicitErrorPrefix(line) || strings.HasPrefix(line, "›") || strings.HasPrefix(line, "❯") || strings.HasPrefix(line, "⎿") || idleFooterLineRe.MatchString(line) {
			prose = false
		} else if bullet {
			prose = !workerSummaryLeadRe.MatchString(content) && !nativeLoginTimeout.MatchString(content)
		}
		if prose && loginVocabulary.MatchString(line) {
			lines[i] = ""
		}
	}
	return lines
}

var loginVocabulary = regexp.MustCompile(`(?i)login|log(?:ged)? in|sign(?:ed|ing)? in|oauth|authenticat|session (?:has )?expired|登录|授权`)

// scanWorkerScreenLines classifies non-empty terminal/transcript lines and
// marks tool-call headers and their indented/tree-connected stdout/stderr lines
// so autonomous tool errors during debugging never masquerade as worker crashes.
func scanWorkerScreenLines(rawLines []string) []screenLineInfo {
	var out []screenLineInfo
	inToolBlock := false
	sawClaudeResult := false
	for _, raw := range rawLines {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if isToolCallHeaderLine(t) {
			inToolBlock = true
			sawClaudeResult = false
			out = append(out, screenLineInfo{raw: raw, trimmed: t, isTool: true})
			continue
		}
		if inToolBlock {
			isPrompt := strings.HasPrefix(t, "❯") || strings.HasPrefix(t, ">") || strings.HasPrefix(t, "›")
			isAssistantBullet := strings.HasPrefix(t, "⏺") || strings.HasPrefix(t, "●")
			isIndented := raw != strings.TrimLeft(raw, " \t")
			isSecondClaudeSub := sawClaudeResult && strings.HasPrefix(t, "⎿")
			if hasExplicitErrorPrefix(t) || isPrompt || isAssistantBullet || isSecondClaudeSub || (!isIndented && !isToolOutputLine(t) && !strings.HasPrefix(t, "⎿")) {
				inToolBlock = false
				sawClaudeResult = false
			} else {
				if strings.HasPrefix(t, "⎿") {
					sawClaudeResult = true
				}
				out = append(out, screenLineInfo{raw: raw, trimmed: t, isTool: true})
				continue
			}
		}
		out = append(out, screenLineInfo{raw: raw, trimmed: t, isTool: isToolOutputLine(t)})
	}
	return out
}

// classifyWorkerAPIError classifies a raw detected API error line as retryable
// (transient 5xx/429/overload/stream/connection reset) or non-retryable
// (401/403/auth/invalid model/quota/FAILED_PRECONDITION).
func classifyWorkerAPIError(msg string) workerAPIError {
	clean := clip(trimWorkerErrorLine(msg), 200)
	if clean == "" || isQuotaRemainingNotice(clean) {
		return workerAPIError{}
	}
	if workerNonRetryableRe.MatchString(clean) {
		return workerAPIError{Message: clean, Retryable: false}
	}
	if workerRetryableRe.MatchString(clean) {
		return workerAPIError{Message: clean, Retryable: true}
	}
	return workerAPIError{Message: clean, Retryable: false}
}

// workerSummaryError checks whether a worker's last assistant transcript output
// itself represents a model API error. Normal work prose discussing error codes
// or rate limits returns "".
func workerSummaryError(summary string) string {
	raw := strings.TrimSpace(summary)
	if raw == "" || raw == "(no output captured)" || raw == "(no new output captured for this turn)" {
		return ""
	}
	rawLines := diagnosticLines(raw)
	anchor := 0
	for i, l := range rawLines {
		if strings.Contains(l, workerRetryMark) {
			anchor = i + 1
		}
	}
	nonEmpty := scanWorkerScreenLines(rawLines[anchor:])
	if len(nonEmpty) == 0 {
		return ""
	}
	scanStart := 0
	for i := len(nonEmpty) - 1; i >= 0; i-- {
		line := nonEmpty[i]
		if line.isTool {
			continue
		}
		if (strings.HasPrefix(line.trimmed, "⏺") || strings.HasPrefix(line.trimmed, "●")) && (!workerQuotaRe.MatchString(trimWorkerErrorLine(line.trimmed)) || isQuotaRemainingNotice(trimWorkerErrorLine(line.trimmed))) {
			scanStart = i + 1
			break
		}
	}
	tail := nonEmpty[scanStart:]
	if len(tail) == 0 {
		return ""
	}
	if !tail[0].isTool && hasExplicitErrorPrefix(tail[0].trimmed) {
		headTrim := trimWorkerErrorLine(tail[0].trimmed)
		if !looksLikeToolJSONLine(headTrim) && !isQuotaRemainingNotice(headTrim) {
			parts := make([]string, 0, len(tail))
			for _, it := range tail {
				if !it.isTool {
					parts = append(parts, it.trimmed)
				}
			}
			joined := trimWorkerErrorLine(strings.Join(parts, " "))
			if !isQuotaRemainingNotice(joined) && workerQuotaRe.MatchString(joined) {
				return clip(headTrim, 200)
			}
		}
	}
	start := 0
	if len(tail) > 4 {
		start = len(tail) - 4
	}
	for i := start; i < len(tail); i++ {
		line := tail[i]
		if line.isTool || isToolOutputLine(line.trimmed) {
			continue
		}
		trimmed := trimWorkerErrorLine(line.trimmed)
		if trimmed == "" || looksLikeToolJSONLine(trimmed) || isQuotaRemainingNotice(trimmed) || !workerQuotaRe.MatchString(trimmed) {
			continue
		}
		if hasExplicitErrorPrefix(line.trimmed) || workerSummaryLeadRe.MatchString(trimmed) {
			return clip(trimmed, 200)
		}
	}
	return ""
}

// agentStopLine scans the bottom of a worker's terminal after a turn for an
// agent/API stop error, anchoring after any retry prompt and ignoring tool-call
// output lines, JSON tool payloads, and lines belonging to a normal assistant
// response.
func agentStopLine(screen, summary string) string {
	rawLines := diagnosticLines(screen)
	anchor := 0
	for i, l := range rawLines {
		if strings.Contains(l, workerRetryMark) {
			anchor = i + 1
		}
	}
	tail := scanWorkerScreenLines(rawLines[anchor:])
	if len(tail) > 12 {
		tail = tail[len(tail)-12:]
	}
	summaryIsErr := workerSummaryError(summary) != ""
	scanStart := 0
	if !summaryIsErr {
		if normSum := lastNonEmptyLine(summary); len([]rune(normSum)) >= 4 {
			cleanSum := trimWorkerErrorLine(normSum)
			for i := len(tail) - 1; i >= 0; i-- {
				cleanLine := trimWorkerErrorLine(tail[i].trimmed)
				if cleanLine != "" && (cleanLine == cleanSum || strings.Contains(cleanLine, cleanSum) || (len([]rune(cleanLine)) >= 8 && strings.Contains(summary, cleanLine))) {
					scanStart = i + 1
					break
				}
			}
		}
	}
	for _, l := range tail[scanStart:] {
		if l.isTool || isToolOutputLine(l.trimmed) {
			continue
		}
		clean := trimWorkerErrorLine(l.trimmed)
		if clean == "" || looksLikeToolJSONLine(clean) || isQuotaRemainingNotice(clean) || !workerQuotaRe.MatchString(clean) {
			continue
		}
		if !hasExplicitErrorPrefix(l.trimmed) && !workerSummaryLeadRe.MatchString(clean) {
			continue
		}
		if !summaryIsErr && strings.Contains(summary, clean) {
			continue
		}
		return clip(clean, 200)
	}
	return ""
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

func (sp *Super) workerAgentError(ctx context.Context, w *Worker, summary string) string {
	if w.PaneID == "" || sp.s == nil || sp.s.herdr == nil {
		return ""
	}
	rr, err := sp.s.herdr.Read(ctx, w.PaneID, "recent", "text", 40)
	if err != nil {
		return ""
	}
	return agentStopLine(rr.Text, summary)
}

// detectWorkerAPIError inspects both the worker's last assistant transcript
// output and the bottom of its terminal screen to catch model API errors and
// classify whether exponential-backoff retry is appropriate. Integrates with
// Collie's quota-health tracker: if the worker's (machine, kind) is already
// known to be hard-exhausted / in arrears / unauthenticated, Retryable is
// downgraded to false so we fail fast instead of wasting backoff retries.
func (sp *Super) detectWorkerAPIError(ctx context.Context, w *Worker, summary string) workerAPIError {
	if w == nil {
		return workerAPIError{}
	}
	if msg := sp.nativeWorkerStop(ctx, w); msg != "" {
		return workerAPIError{Message: msg}
	}
	var apiErr workerAPIError
	if msg := workerSummaryError(summary); msg != "" && nativeStopMessage(w.Kind, msg) == "" {
		apiErr = classifyWorkerAPIError(msg)
	} else if msg := sp.workerAgentError(ctx, w, summary); msg != "" && nativeStopMessage(w.Kind, msg) == "" {
		apiErr = classifyWorkerAPIError(msg)
	}
	if apiErr.Message != "" && apiErr.Retryable && w != nil && sp != nil && sp.s != nil {
		canon := canonicalSessionKind(w.Kind)
		if canon != "" {
			if bad, why := sp.s.isAgentUnusableForDispatch(workerMachineID(w), canon); bad {
				log.Printf("worker %s: suppressing auto-retry due to hard quota health (%s): %s", w.Name, why, apiErr.Message)
				apiErr.Retryable = false
			}
		}
	}
	return apiErr
}

func (sp *Super) retryWaits() []time.Duration {
	if sp != nil && len(sp.workerRetryWaits) > 0 {
		return sp.workerRetryWaits
	}
	return workerRetryWait
}

func (sp *Super) bgRecheckInterval() time.Duration {
	if sp != nil && sp.workerBgRecheckInterval > 0 {
		return sp.workerBgRecheckInterval
	}
	return defaultWorkerBgRecheckInterval
}

func (sp *Super) initWorkerRetryMapsLocked() {
	if sp.workerRetryGen == nil {
		sp.workerRetryGen = map[string]uint64{}
	}
	if sp.workerRetryTimers == nil {
		sp.workerRetryTimers = map[string]*time.Timer{}
	}
	if sp.workerRetryInFlight == nil {
		sp.workerRetryInFlight = map[string]bool{}
	}
	if sp.workerRetrySentAt == nil {
		sp.workerRetrySentAt = map[string]time.Time{}
	}
	if sp.workerTurnAt == nil {
		sp.workerTurnAt = map[string]time.Time{}
	}
	if sp.workerBgCheckAt == nil {
		sp.workerBgCheckAt = map[string]time.Time{}
	}
}

func (sp *Super) cancelWorkerRetryLocked(name string) {
	if name == "" {
		return
	}
	sp.initWorkerRetryMapsLocked()
	sp.workerRetryGen[name]++
	if t := sp.workerRetryTimers[name]; t != nil {
		t.Stop()
		delete(sp.workerRetryTimers, name)
	}
	delete(sp.workerRetryInFlight, name)
	delete(sp.workerRetrySentAt, name)
}

func (sp *Super) cancelAllWorkerRetries() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for name, t := range sp.workerRetryTimers {
		sp.workerRetryGen[name]++
		if t != nil {
			t.Stop()
		}
		delete(sp.workerRetryTimers, name)
	}
	clear(sp.workerRetryInFlight)
	clear(sp.workerRetrySentAt)
}

func (sp *Super) scheduleWorkerRetryLocked(name string, wait time.Duration, errMsg string) {
	sp.initWorkerRetryMapsLocked()
	sp.workerRetryGen[name]++
	gen := sp.workerRetryGen[name]
	if prev := sp.workerRetryTimers[name]; prev != nil {
		prev.Stop()
	}
	delete(sp.workerRetryInFlight, name)
	delete(sp.workerRetrySentAt, name)
	if wait < 0 {
		wait = 0
	}
	sp.workerRetryTimers[name] = time.AfterFunc(wait, func() {
		sp.runWorkerRetry(name, gen, errMsg)
	})
}

func (sp *Super) runWorkerRetry(name string, gen uint64, errMsg string) {
	sp.deliveryGate.RLock()
	defer sp.deliveryGate.RUnlock()
	sp.mu.Lock()
	if sp.workerRetryGen[name] != gen {
		sp.mu.Unlock()
		return
	}
	delete(sp.workerRetryTimers, name)
	w := sp.st.Workers[name]
	if w == nil || w.Ended || w.Hibernating || w.Status != "retrying" || sp.st.Settings.Paused {
		sp.mu.Unlock()
		return
	}
	sp.workerRetryInFlight[name] = true
	retryAttempt := w.RetryCount
	sp.mu.Unlock()

	if sp.s == nil || sp.s.herdr == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := sp.s.herdr.Prompt(ctx, name, workerRetryPrompt)

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.workerRetryGen[name] != gen {
		return
	}
	w = sp.st.Workers[name]
	if w == nil || w.Ended || w.Hibernating || w.Status != "retrying" {
		delete(sp.workerRetryInFlight, name)
		return
	}
	if err != nil {
		delete(sp.workerRetryInFlight, name)
		var he *HerdrError
		if errors.As(err, &he) && (he.Code == "agent_blocked" || he.Code == "agent_not_ready") {
			return
		}
		log.Printf("worker %s: auto-retry #%d prompt failed: %v", name, retryAttempt, err)
		sp.failWorkerAPIErrorLocked(w, errMsg, "", retryAttempt)
		return
	}
	now := time.Now()
	sp.initWorkerRetryMapsLocked()
	sp.workerRetrySentAt[name] = now
	sp.workerTurnAt[name] = now
	sp.workerAskedAt[name] = now
	sp.touchWorkerActivityLocked(name, now, true)
	sp.changed()
}

// failWorkerAPIErrorLocked transitions a worker into the explicit "error"
// status, records its clipped last_error, and delivers a router trigger so
// Collie can take over or switch engines.
func (sp *Super) failWorkerAPIErrorLocked(w *Worker, errMsg, summary string, retriesAttempted int) {
	if w == nil {
		return
	}
	sp.cancelWorkerRetryLocked(w.Name)
	errMsg = clip(strings.TrimSpace(errMsg), 200)
	if errMsg == "" {
		errMsg = "model API error"
	}
	w.Status = "error"
	w.LastError = errMsg
	w.IdleSince = nil

	retryNote := ""
	if retriesAttempted > 0 {
		retryNote = fmt.Sprintf(" (after %d automatic retries)", retriesAttempted)
	}
	body := fmt.Sprintf(
		"worker %s stopped on an error from its agent, not because it was done:\n%s%s\nLast message before it:\n%s\nIf this is a usage limit, a login, an invalid model or a persistent outage, hand the job to another kind of agent (spawn a fresh one with the brief and what this one got done; --resume only works with the same agent), then tell the human in one line what happened and who carries on.",
		w.Name, errMsg, retryNote, orStr(strings.TrimSpace(summary), "(no output captured)"),
	)
	sp.ingestLocked("worker", w.Thread, w.Name, body, "", "", w.Name)
	sp.changed()
}

// workerStatusOverrides returns active "error" / "retrying" status overlays
// keyed by pane_id and worker name.
func (sp *Super) workerStatusOverrides() (byPane, byName map[string]workerStatusOverlay) {
	if sp == nil {
		return nil, nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return nil, nil
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended || (w.Status != "error" && w.Status != "retrying") {
			continue
		}
		ov := workerStatusOverlay{Status: w.Status, LastError: w.LastError}
		if w.PaneID != "" {
			if byPane == nil {
				byPane = map[string]workerStatusOverlay{}
			}
			byPane[w.PaneID] = ov
		}
		if w.Name != "" {
			if byName == nil {
				byName = map[string]workerStatusOverlay{}
			}
			byName[w.Name] = ov
		}
	}
	return byPane, byName
}

func (sp *Super) workerStatusOverrideForPane(pane string) (workerStatusOverlay, bool) {
	if sp == nil || pane == "" {
		return workerStatusOverlay{}, false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return workerStatusOverlay{}, false
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended || (w.Status != "error" && w.Status != "retrying") {
			continue
		}
		if w.PaneID == pane || w.Name == pane {
			return workerStatusOverlay{Status: w.Status, LastError: w.LastError}, true
		}
	}
	return workerStatusOverlay{}, false
}

// noteWorkerPrompted records an interactive manual prompt to a worker pane,
// cancelling any pending automatic retry and clearing a previous error state.
func (sp *Super) noteWorkerPrompted(paneOrName string) {
	if sp == nil || paneOrName == "" {
		return
	}
	now := time.Now()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return
	}
	var w *Worker
	if cand := sp.st.Workers[paneOrName]; cand != nil && !cand.Ended {
		w = cand
	} else {
		for _, cand := range sp.st.Workers {
			if cand != nil && !cand.Ended && cand.PaneID == paneOrName {
				w = cand
				break
			}
		}
	}
	if w == nil {
		return
	}
	sp.cancelWorkerRetryLocked(w.Name)
	sp.initWorkerRetryMapsLocked()
	delete(sp.workerBgCheckAt, w.Name)
	sp.workerTurnAt[w.Name] = now
	if w.Status == "error" || w.Status == "retrying" || w.Status == "waiting" {
		w.Status = "idle"
		w.LastError = ""
		w.RetryCount = 0
		sp.changed()
	} else if w.RetryCount > 0 || w.LastError != "" {
		w.LastError = ""
		w.RetryCount = 0
		sp.changed()
	}
}

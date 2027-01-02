package collie

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// workerRetryWait defines the exponential backoff delays before each automatic
// retry of a worker turn that stopped on a transient model API error (max 2
// automatic retries). Tests can override Super.workerRetryWaits per instance.
var workerRetryWait = []time.Duration{15 * time.Second, 45 * time.Second}

type workerAPIError struct {
	Message    string
	Retryable  bool
	MaxRetries int
}

const workerTransientNotFoundPhrase = "NOT_FOUND (code 404): Requested entity was not found."

func isTransientNotFoundError(msg string) bool {
	return strings.Contains(msg, workerTransientNotFoundPhrase)
}

// quotaLimitExhaustedPattern matches explicit quota/usage limit exhaustion
// (requiring an exhaustion predicate or 0% remaining) without matching
// informational remaining-quota notices like "weekly limit: 12% left".
const quotaLimitExhaustedPattern = `(?:usage|spending|billing|daily|weekly|monthly|5[\s-]*hour|quota)\s+limit(?:\s+(?:has\s+been\s+|is\s+|was\s+)?(?:reached|exceeded|exhausted|hit)\b|[^\n]*\b0%\s*(?:left|remaining|available)\b)|\b0%\s+of\s+(?:your\s+)?(?:[\w-]+\s+){0,2}(?:limit|quota)\s+(?:left|remaining|available)\b|limit\s+(?:reached|exceeded|exhausted)\b|(?:hit|reached|exceeded|exhausted)\s+(?:your|the)(?:\s+[\w-]+){0,2}\s+limit\b`

// timeBudgetScopePrefix and timeBudgetQualifier match timeout/deadline/latency
// time-budget phrasing (such as "time budget exhausted", "deadline budget
// exceeded", "timeout budget exhausted", "request time budget: limit exceeded",
// and Chinese "时间预算已耗尽") that must never be misclassified as billing/quota
// budget exhaustion.
const (
	timeBudgetScopePrefix = `(?:request|turn|step|tool|execution|exec|run|running|retry|wait|waiting|response|stream|rpc|call|operation|task|session|startup|init|probe|poll(?:ing)?|read|write|connect(?:ion)?|idle|elapsed|remaining|total|overall|per[_\s-]*(?:request|step|turn|call|tool)|wall(?:[_\s-]*clock)?)`
	timeBudgetQualifier   = `(?:(?:` + timeBudgetScopePrefix + `[_\s-]+)?(?:time|deadline|timeout|latency|duration)|wall[_\s-]*clock|walltime|runtime)`
	timeBudgetPredSuffix  = `(?:\s*\([^)\n]{0,24}\))?(?:(?:\s*[:：]\s*|[_\s-]+)limit)?(?:\s*[:：]\s*|[_\s-]+)(?:(?:has\s+been|is|was)[_\s-]+)?(?:exhausted|exceeded|reached|depleted|expired|overrun)\b`
)

// workerContentBlockPattern matches deterministic upstream content moderation,
// sensitive-content detection, safety classifier refusal, or content filter
// rejections that will repeat on the same prompt and must stop-loss immediately.
const workerContentBlockPattern = `(?:` +
	`(?:request|response|output|prompt|content|message)\s+(?:above\s+)?(?:was\s+)?(?:blocked|rejected|filtered|stopped|halted|flagged|refused)\s+(?:due\s+to|by)\b[^.\n]{0,120}\b(?:copyright|recitation|prohibited|safety(?:\s+classifier)?|policy|content\s+(?:filter|filtering|moderation|policy|guidelines?|management)|harmful|violation)` +
	`|blocked\s+(?:due\s+to|by)\s+(?:the\s+)?(?:copyright|recitation|prohibited|safety(?:\s+(?:filter|filters|settings|policy|guidelines?|classifier))?|content\s+(?:filter|filtering|moderation|policy|guidelines?|management\s+policy)|usage\s+policy)` +
	`|(?:was\s+)?(?:stopped|blocked|halted|flagged|interrupted|refused)\s+by\s+(?:a\s+|the\s+)?(?:safety\s+classifier|content\s+filter(?:ing)?(?:\s+policy)?)\b` +
	`|not\s+run\s*:[^\n]{0,120}\bsafety\s+classifier\b` +
	`|this\s+model['’]s\s+safeguards\s+flagged\s+this\s+(?:message|request|response)\b` +
	`|\bprohibited_content\b` +
	`|\b(?:Input|Output)(?:Text|Image)?SensitiveContentDetected\b` +
	`|(?:the\s+)?(?:request|response|output|prompt|message)\s+failed\s+because\s+(?:the\s+)?(?:content|(?:input|output)\s+(?:text|image))\s+may\s+contain\s+sensitive\s+information\b` +
	`|\b(?:finish_reason|block_reason|stop_reason|code|status|error)["']?\s*[:=]\s*["']?(?:PROHIBITED_CONTENT|RECITATION|SAFETY|CONTENT_FILTER|REFUSAL)\b` +
	`|violat(?:es?|ed|ing)\s+(?:our\s+|the\s+)?(?:usage|content|safety)\s+polic(?:y|ies)\b` +
	`|触发风控|内容审核(?:拦截|未通过|不通过|拒绝)?|敏感内容(?:拦截|拒绝)?` +
	`)`

// contentBlockBannerPattern anchors content-block / sensitive-content refusal
// notices at the start of an unmarked assistant line or terminal banner so
// ordinary narrative prose discussing moderation never false-triggers.
const contentBlockBannerPattern = `^(?:(?:api\s+error(?:\s*:\s*\d{3})?\s*[:\-—–]?\s*|error\s*[:\-—–]\s*)?)(?:` +
	`(?:your\s+|claude['’]s\s+)?(?:request|response|output|prompt|content|message)\s+(?:above\s+)?(?:was\s+)?(?:blocked|rejected|filtered|stopped|halted|flagged|refused)\s+(?:due\s+to|by)\b[^\n]{0,120}\b(?:copyright|recitation|prohibited|safety(?:\s+classifier)?|policy|content\s+(?:filter|filtering|moderation|policy|guidelines?|management)|harmful|violation)` +
	`|not\s+run\s*:[^\n]{0,120}\bsafety\s+classifier\b` +
	`|(?:was\s+)?(?:stopped|blocked|halted|flagged|interrupted|refused)\s+by\s+(?:a\s+|the\s+)?(?:safety\s+classifier|content\s+filter(?:ing)?(?:\s+policy)?)\b` +
	`|this\s+model['’]s\s+safeguards\s+flagged\s+this\s+(?:message|request|response)\b` +
	`|blocked\s+(?:due\s+to|by)\s+(?:the\s+)?(?:copyright|recitation|prohibited|safety(?:\s+(?:filter|filters|settings|policy|guidelines?|classifier))?|content\s+(?:filter|filtering|moderation|policy|guidelines?|management\s+policy)|usage\s+policy)\b` +
	`|prohibited_content\b` +
	`|(?:Input|Output)(?:Text|Image)?SensitiveContentDetected\b` +
	`|(?:the\s+)?(?:request|response|output|prompt|message)\s+failed\s+because\s+(?:the\s+)?(?:content|(?:input|output)\s+(?:text|image))\s+may\s+contain\s+sensitive\s+information\b` +
	`|(?:finish_reason|block_reason|stop_reason)\s*[:=]\s*["']?(?:PROHIBITED_CONTENT|RECITATION|SAFETY|CONTENT_FILTER|REFUSAL)\b` +
	`|(?:your\s+(?:request|message|prompt)\s+)?violat(?:es?|ed|ing)\s+(?:our\s+|the\s+)?(?:usage|content|safety)\s+polic(?:y|ies)\b` +
	`|触发风控|内容审核(?:拦截|未通过|不通过|拒绝)|敏感内容(?:拦截|拒绝)` +
	`)`

// hardBudgetOr402Pattern is the single source of truth for deterministic
// HTTP 402 (Payment Required) and billing/budget exhaustion errors across
// Router, Worker, Engine, and Dream classifiers. Word boundaries live inside
// ASCII branches so parenthesized and Chinese branches match cleanly in RE2.
const hardBudgetOr402Pattern = `(?:` +
	`\b(?:api\s*error:\s*|unexpected\s+status\s*|http(?:\s+error)?\s+|(?:last\s+)?status(?:[_\s]+code)?[\s:=]+|error\s*[:：]\s*)402\b` +
	`|\(\s*code\s+402\s*\)` +
	`|\b402(?:\s*[:：]\s*|\s+)(?:payment[_\s-]+required|budget)\b` +
	`|\bpayment[_\s-]+required\b` +
	`|\b(?:(?:your|the)\s+)?(?:(?:monthly|daily|weekly|api|account|spending|billing|cost|credit)[_\s-]+)?budget(?:[_\s-]+limit)?(?:[_\s-]+(?:has\s+been|is))?[_\s-]+(?:exhausted|exceeded|reached|depleted)\b` +
	`|\b(?:exceeded\s+(?:your|the)(?:\s+[\w-]+){0,2}\s+budget|out\s+of\s+budget|insufficient[_\s-]+budget)\b` +
	`|预算(?:已|已经)?(?:用完|用尽|耗尽|超限|不足|达到上限)` +
	`)`

var (
	timeBudgetPhraseRe = regexp.MustCompile(`(?i)(?:` +
		`(^|[^a-z0-9-])(?:exceeded|exhausted|depleted|reached|hit|out\s+of|insufficient)[_\s-]+(?:(?:your|the|its|our|a)\s+)?` + timeBudgetQualifier + `[_\s-]+budget(?:[_\s-]+limit)?\b` +
		`|(^|[^a-z0-9-])` + timeBudgetScopePrefix + `[_\s-]+(?:time|deadline|timeout|latency|duration)[_\s-]+budget(?:` + timeBudgetPredSuffix + `|(?:[_\s-]+limit)?\b)` +
		`|(^|[^a-z0-9-])time[_\s-]+budget(?:` + timeBudgetPredSuffix + `|(?:[_\s-]+limit)?\b)` +
		`|(^|[^a-z0-9])(?:deadline|timeout|latency|duration|wall[_\s-]*clock|walltime|runtime)[_\s-]+budget(?:` + timeBudgetPredSuffix + `|(?:[_\s-]+limit)?\b)` +
		`|()(?:(?:请求|执行|运行|等待|重试|响应|单次|总)?(?:时间|超时|耗时|截止时间))预算(?:已|已经)?(?:用完|用尽|耗尽|超限|超出|不足|达到上限)?` +
		`)`)

	timeBudgetTimeoutRe = regexp.MustCompile(`(?i)(?:` +
		`(?:^|[^a-z0-9-])(?:exceeded|exhausted|depleted|reached|hit|out\s+of|insufficient)[_\s-]+(?:(?:your|the|its|our|a)\s+)?` + timeBudgetQualifier + `[_\s-]+budget(?:[_\s-]+limit)?\b` +
		`|(?:^|[^a-z0-9-])` + timeBudgetScopePrefix + `[_\s-]+(?:time|deadline|timeout|latency|duration)[_\s-]+budget` + timeBudgetPredSuffix +
		`|(?:^|[^a-z0-9-])time[_\s-]+budget` + timeBudgetPredSuffix +
		`|(?:^|[^a-z0-9])(?:deadline|timeout|latency|duration|wall[_\s-]*clock|walltime|runtime)[_\s-]+budget` + timeBudgetPredSuffix +
		`|(?:(?:请求|执行|运行|等待|重试|响应|单次|总)?(?:时间|超时|耗时|截止时间))预算(?:已|已经)?(?:用完|用尽|耗尽|超限|超出|不足|达到上限)` +
		`)`)

	workerContentBlockRe = regexp.MustCompile(`(?i)` + workerContentBlockPattern)
	contentBlockBannerRe = regexp.MustCompile(`(?i)` + contentBlockBannerPattern)

	hardBudgetOr402Re = regexp.MustCompile(`(?i)` + hardBudgetOr402Pattern)
	hardHTTP402Re     = regexp.MustCompile(`(?i)(?:\b(?:api\s*error:\s*|unexpected\s+status\s*|http(?:\s+error)?\s+|(?:last\s+)?status(?:[_\s]+code)?[\s:=]+|error\s*[:：]\s*)402\b|\(\s*code\s+402\s*\)|\b402(?:\s*[:：]\s*|\s+)(?:payment[_\s-]+required|budget)\b|\bpayment[_\s-]+required\b)`)

	quotaHardExhaustedRe = regexp.MustCompile(`(?i)(?:` + quotaLimitExhaustedPattern + `|` + hardBudgetOr402Pattern + `|quota\s+(?:reached|exceeded|exhausted)\b|exceeded\s+your(?:\s+\w+){0,2}\s+quota\b|\binsufficient[_\s-]+quota\b|\b0%\s*(?:left|remaining|available)\b|\bapi error:\s*\d{3}\b|unexpected status\s+\d{3}\b)`)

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

// stripTimeBudgetPhrases neutralizes timeout/deadline time-budget phrases
// before billing/quota regex matching while preserving surrounding text.
func stripTimeBudgetPhrases(s string) string {
	if s == "" {
		return ""
	}
	return timeBudgetPhraseRe.ReplaceAllString(s, "${1}${2}${3}${4}${5} ")
}

// isTimeBudgetTimeoutError reports whether msg describes a timeout/deadline
// time-budget exhaustion failure rather than a billing/quota exhaustion error.
func isTimeBudgetTimeoutError(msg string) bool {
	s := strings.TrimSpace(msg)
	return s != "" && timeBudgetTimeoutRe.MatchString(s)
}

func isWorkerContentBlockedError(msg string) bool {
	return msg != "" && workerContentBlockRe.MatchString(msg)
}

func isContentBlockErrorBanner(msg string) bool {
	clean := trimWorkerErrorLine(msg)
	return clean != "" && contentBlockBannerRe.MatchString(clean)
}

// isQuotaRemainingNotice reports whether s is a non-fatal remaining-quota
// heads-up/status line (as opposed to true 0% / reached / exceeded exhaustion).
func isQuotaRemainingNotice(s string) bool {
	if s == "" || quotaHardExhaustedRe.MatchString(stripTimeBudgetPhrases(s)) {
		return false
	}
	return quotaRemainingNoticeRe.MatchString(s)
}

// isHardBudgetOr402Error reports deterministic HTTP 402 or billing/budget
// exhaustion while ignoring timeout/deadline time-budget phrases.
func isHardBudgetOr402Error(msg string) bool {
	s := strings.TrimSpace(msg)
	if s == "" {
		return false
	}
	if hardHTTP402Re.MatchString(s) {
		return true
	}
	stripped := stripTimeBudgetPhrases(s)
	return stripped != "" && hardBudgetOr402Re.MatchString(stripped)
}

// workerNonRetryableRe matches permanent auth, permission, model, precondition,
// content-block refusal, or quota errors that should fail immediately without
// backoff retries.
var workerNonRetryableRe = regexp.MustCompile(`(?i)(api error:\s*(?:400|401|403|404|413|422)\b|unexpected status\s*(?:400|401|403|404|413|422)\b|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:400|401|403|404|413|422)\b|\bnot_found\s*\(\s*code\s+404\s*\)|\b(?:401\s+unauthorized|403\s+forbidden|413\s+(?:payload|request entity)\s+too\s+large)\b|\bpayload[_\s-]+too[_\s-]+large\b|\boom[_\s-]+killed\b|\bcontext[_\s-]+overflow\b|\brequest entity too large\b|invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|please run /login|not logged in|not authenticated|authentication required|authentication failed|\bunauthori[sz]ed\b|\bunauthenticated\b|\bpermission_denied\b|token(?: has)? expired|auth_unavailable|invalid model|unsupported model|unknown model|model not found|no models? (?:available|configured)|invalid_request_error|` + workerContentBlockPattern + `|` + quotaLimitExhaustedPattern + `|` + hardBudgetOr402Pattern + `|free trial|quota\s+(?:exceeded|reached|exhausted)\b|exceeded your( current)? quota|insufficient[_\s-]+quota|credit balance|insufficient (?:balance|credits?)|out of credits?|failed to initialize session services|登录已?失效|未登录|请重新登录|账号被禁用|账号异常|触发风控|内容审核|额度已?(?:用完|耗尽|满)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足|登录二维码已过期)`)

func matchesWorkerNonRetryable(clean string) bool {
	return clean != "" && workerNonRetryableRe.MatchString(stripTimeBudgetPhrases(clean))
}

// workerRetryableRe matches transient upstream, overload, rate-limit, and
// transport errors eligible for bounded exponential-backoff retry.
var workerRetryableRe = regexp.MustCompile(`(?i)(api error:\s*(?:429|500|502|503|504|529)\b|unexpected status\s*(?:429|500|502|503|504|529)\b|(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:429|500|502|503|504|529)\b|\b(?:429|500|502|503|504|529)\b(?:\s*(?:too many requests|internal server error|bad gateway|service unavailable|gateway timeout|overloaded))?|upstream stream error|stream error|overloaded(?:_error)?\b|rate.?limit(?:ed|_error|\s+exceeded|\s+reached)?\b|too many requests|service[\s_-]+unavailable|\btemporarily unavailable\b|bad[\s_-]+gateway|gateway[\s_-]+timeout|connection reset(?:\s+by\s+peer)?|\beconnreset\b|broken pipe|unexpected eof|tls handshake timeout|deadline_exceeded|context deadline exceeded|request timed out|请求频率过高|触发限流)`)

var nativeLoginTimeout = regexp.MustCompile(`(?i)^(?:(?:error|fatal)[:：] *)?(?:login reached its time limit|(?:login|authentication|oauth) (?:timed out|expired)|(?:your )?(?:login session|session|oauth token|access token|refresh token) (?:has )?expired|登录(?:已)?(?:超时|过期)|登录会话已过期)(?:[ .。·,:：-]+(?:please (?:run /login|log in again|sign in again)|请重新登录))?[.!。！]?$`)

const workerLineTrimCutset = "⎿⏺●•✗✘⚠■>❯ "

func trimWorkerErrorLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, workerLineTrimCutset+"\ufe0f\ufe0e")
	s = strings.TrimRight(s, workerLineTrimCutset)
	return strings.TrimSpace(s)
}

// Paired cues for interactive Google/Antigravity account verification walls.
var (
	agyVerifyHeaderRe    = regexp.MustCompile(`(?i)^(?:account\s+)?verification\s+required(?:\s+(?:to|before|for)\b|\s*[:：.!]|$)`)
	agyVerifyCueRe       = regexp.MustCompile(`(?i)(?:verify\s+account\s*[:：]\s*https?://\S+|verify\s+your\s+account\s+(?:to\s+continue|in\s+(?:your\s+)?browser)\b|(?:account\s+)?verification\s+in\s+(?:your\s+)?browser\b)`)
	agyVerifyURLPrefixRe = regexp.MustCompile(`(?i)^(?:https?://|(?:url|link|go\s+to|visit|open(?:\s+in\s+(?:your\s+)?browser)?)\s*[:：]\s*https?://)`)
	agyVerifyGoogleURLRe = regexp.MustCompile(`(?i)https?://(?:accounts\.google\.com/(?:signin|AccountChooser|ServiceLogin|v3/signin|challenge)(?:[/?#]\S*|$)|myaccount\.google\.com/\S+)`)
	agyVerifyDiagPrefixRe = regexp.MustCompile(`(?i)^(?:(?:acp\s+(?:disguised\s+error|verification\s+required)|api\s+error|rpc(?:\s+error)?\s*-?\d*|error|fatal)\s*[:：]\s*)+`)
	agyVerifyCollapsedRe  = regexp.MustCompile(`(?i)^(?:(?:account\s+)?verification\s+required\b[^\n]{0,200}(?:verify\s+(?:your\s+)?account|verification\s+in\s+(?:your\s+)?browser|https?://(?:accounts\.google\.com/(?:signin|AccountChooser|ServiceLogin|v3/signin|challenge)|myaccount\.google\.com/))|verify\s+your\s+account\s+(?:to\s+continue|in\s+(?:your\s+)?browser)\b)`)
)

const agyMaxVerifyCueLineGap = 6

func unwrapBoxBorderLine(line string) string {
	t := strings.TrimSpace(line)
	for _, bar := range []string{"│", "┃"} {
		if strings.HasPrefix(t, bar) && strings.HasSuffix(t, bar) && len(t) > len(bar)*2 {
			return strings.TrimSpace(t[len(bar) : len(t)-len(bar)])
		}
	}
	return t
}

// matchAgyVerificationWall detects an unindented Antigravity/Google
// "Verification Required" modal or CLI error paired with an account
// verification cue or Google account URL within agyMaxVerifyCueLineGap lines.
func matchAgyVerificationWall(text string) bool {
	if !strings.Contains(strings.ToLower(text), "verification required") {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var fence byte
	fenceLen := 0
	lastHeaderIdx := -1
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			n := 0
			for n < len(trimmed) && trimmed[n] == ch {
				n++
			}
			if n >= 3 {
				if fence == 0 {
					fence, fenceLen = ch, n
				} else if ch == fence && n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
					fence, fenceLen = 0, 0
				}
				continue
			}
		}
		if fence != 0 || raw != strings.TrimLeft(raw, " \t") {
			continue
		}
		clean := agyVerifyDiagPrefixRe.ReplaceAllString(trimWorkerErrorLine(unwrapBoxBorderLine(trimmed)), "")
		if agyVerifyHeaderRe.MatchString(clean) {
			lastHeaderIdx = i
			if agyVerifyCueRe.MatchString(clean) || agyVerifyGoogleURLRe.MatchString(clean) {
				return true
			}
			continue
		}
		if lastHeaderIdx >= 0 && i-lastHeaderIdx <= agyMaxVerifyCueLineGap {
			if agyVerifyCueRe.MatchString(clean) || (agyVerifyURLPrefixRe.MatchString(clean) && agyVerifyGoogleURLRe.MatchString(clean)) {
				return true
			}
		}
	}
	return false
}

// isAgyVerificationError matches structured or multi-line Antigravity account
// verification diagnostics without matching ordinary prose discussing the wall.
func isAgyVerificationError(msg string) bool {
	if matchAgyVerificationWall(msg) {
		return true
	}
	clean := agyVerifyDiagPrefixRe.ReplaceAllString(trimWorkerErrorLine(msg), "")
	return clean != "" && agyVerifyCollapsedRe.MatchString(clean)
}

// Only inspect native failure diagnostics, never prompts or tool output.
// RESOURCE_EXHAUSTED and 429 alone also describe short rate bursts.
var (
	startupQuotaRe   = regexp.MustCompile(`(?i)\b(?:insufficient[_ -]quota|quota[_ -](?:exceeded|exhausted|reached)|exceeded your (?:current )?quota|credit balance (?:is )?(?:too low|exhausted)|insufficient (?:balance|credits?)|out of credits?|credits? exhausted)\b|(?:额度|配额)已?(?:不足|用完|耗尽|超限)|余额不足`)
	limitExhaustedRe = regexp.MustCompile(`(?i)` + quotaLimitExhaustedPattern)
	startupLimitRe   = regexp.MustCompile(`(?i)\b(?:daily|weekly|monthly|usage|spending|billing|5[ -]?hour|quota)[ _-]limit\b`)
	rateBurstRe      = regexp.MustCompile(`(?i)\b(?:[rt]pm|[rt]ps|per[ _-](?:minute|second)|rate[ _-]?limit(?:ed|_exceeded)?|too many requests|retry[- ]after)\b|每(?:分钟|秒)|触发限流|请求频率过高`)
)

func startupQuotaExhausted(msg string) bool {
	if strings.Contains(strings.ToLower(msg), "insufficient_quota") || isHardBudgetOr402Error(msg) {
		return true
	}
	if rateBurstRe.MatchString(msg) {
		return false
	}
	stripped := stripTimeBudgetPhrases(msg)
	return startupQuotaRe.MatchString(stripped) || startupLimitRe.MatchString(stripped) && limitExhaustedRe.MatchString(stripped)
}

// classifyWorkerAPIError classifies a raw detected API error line as retryable
// (transient 5xx/429/overload/stream/connection reset/time-budget timeout) or
// non-retryable (401/402/403/auth/verification/content-block/invalid model/quota).
func classifyWorkerAPIError(msg string) workerAPIError {
	clean := clip(trimWorkerErrorLine(msg), 200)
	if clean == "" || isQuotaRemainingNotice(clean) {
		return workerAPIError{}
	}
	// Upstream transient NOT_FOUND (code 404) for a requested entity gets at most
	// one short-backoff retry before failing immediately to wake the router; all
	// other 404 errors fall through to workerNonRetryableRe.
	if isTransientNotFoundError(clean) {
		return workerAPIError{Message: clean, Retryable: true, MaxRetries: 1}
	}
	if isAgyVerificationError(msg) || isWorkerContentBlockedError(clean) || startupQuotaExhausted(msg) {
		return workerAPIError{Message: clean}
	}
	if rateBurstRe.MatchString(clean) && (workerRetryableRe.MatchString(clean) || startupQuotaRe.MatchString(stripTimeBudgetPhrases(clean))) {
		return workerAPIError{Message: clean, Retryable: true}
	}
	if matchesWorkerNonRetryable(clean) {
		return workerAPIError{Message: clean, Retryable: false}
	}
	if workerRetryableRe.MatchString(clean) || isTimeBudgetTimeoutError(clean) {
		return workerAPIError{Message: clean, Retryable: true}
	}
	return workerAPIError{Message: clean, Retryable: false}
}

func (sp *Super) retryWaits() []time.Duration {
	if sp != nil && len(sp.workerRetryWaits) > 0 {
		return sp.workerRetryWaits
	}
	return workerRetryWait
}

func (sp *Super) workerRetryWaitsFor(errInfo workerAPIError) []time.Duration {
	waits := sp.retryWaits()
	if errInfo.MaxRetries > 0 && len(waits) > errInfo.MaxRetries {
		return waits[:errInfo.MaxRetries]
	}
	return waits
}

func (sp *Super) initWorkerRetryMapsLocked() {
	if sp.workerRetryGen == nil {
		sp.workerRetryGen = map[string]uint64{}
	}
	if sp.workerRetryTimers == nil {
		sp.workerRetryTimers = map[string]*time.Timer{}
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
}

func (sp *Super) scheduleWorkerRetryLocked(name string, wait time.Duration, errMsg string) {
	sp.initWorkerRetryMapsLocked()
	sp.workerRetryGen[name]++
	gen := sp.workerRetryGen[name]
	if prev := sp.workerRetryTimers[name]; prev != nil {
		prev.Stop()
	}
	ref := workerRef{Name: name}
	if sp.st != nil {
		if w := sp.st.Workers[name]; w != nil {
			ref = sp.workerRefLocked(w)
		}
	}
	if wait < 0 {
		wait = 0
	}
	sp.workerRetryTimers[name] = time.AfterFunc(wait, func() {
		sp.runWorkerRetry(ref, gen, errMsg)
	})
}

func (sp *Super) runWorkerRetry(ref workerRef, gen uint64, errMsg string) {
	sp.deliveryGate.RLock()
	defer sp.deliveryGate.RUnlock()
	sp.mu.Lock()
	if sp.workerRetryGen[ref.Name] != gen {
		sp.mu.Unlock()
		return
	}
	delete(sp.workerRetryTimers, ref.Name)
	w := sp.workerMatchesRefLocked(ref)
	if w == nil || w.Ended || w.Stopped || w.Hibernating || w.Status != "retrying" || sp.workerStoppingLocked(w) {
		sp.mu.Unlock()
		return
	}
	retryAttempt := w.RetryCount
	sp.failWorkerAPIErrorLocked(w, errMsg, "", retryAttempt)
	sp.mu.Unlock()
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
	sp.markWorkerDirtyLocked(w.Name)
}

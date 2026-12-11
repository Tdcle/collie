package collie

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

var nativeLoginTimeout = regexp.MustCompile(`(?i)^(?:(?:error|fatal)[:：] *)?(?:login reached its time limit|(?:login|authentication|oauth) (?:timed out|expired)|(?:your )?(?:login session|session|oauth token|access token|refresh token) (?:has )?expired|登录(?:已)?(?:超时|过期)|登录会话已过期)(?:[ .。·,:：-]+(?:please (?:run /login|log in again|sign in again)|请重新登录))?[.!。！]?$`)

var exhaustedCodexRetry = regexp.MustCompile(`(?i)^exceeded retry limit(?:, last status: [1-5][0-9]{2}(?: [a-z ]+)?)?\.?$`)
var codexContextLimit = regexp.MustCompile(`(?i)^(?:your input exceeds the context window\b|context_(?:length|window)_exceeded\b|this model['’]s maximum context length is \d+)`)

func nativeStopMessage(kind, msg string) string {
	kind = canonicalSessionKind(kind)
	if kind != "codex" && kind != "agy" {
		return ""
	}
	if nativeLoginTimeout.MatchString(msg) {
		return clip(msg, 120) + " · 请在这台电脑上重新登录 " + kind
	}
	if kind == "codex" {
		if exhaustedCodexRetry.MatchString(msg) || codexContextLimit.MatchString(msg) {
			return clip(msg, 200)
		}
		var v struct {
			Error struct{ Code, Message string }
		}
		if json.Unmarshal([]byte(msg), &v) == nil && (strings.EqualFold(v.Error.Code, "context_length_exceeded") || strings.EqualFold(v.Error.Code, "context_window_exceeded") || (v.Error.Code == "InvalidParameter" && strings.Contains(strings.ToLower(v.Error.Message), "exceeds the context window"))) {
			return clip(v.Error.Code+": "+v.Error.Message, 200)
		}
	}
	return ""
}

// Read only an explicit CLI banner, or an exact login-expiry line at the prompt.
// A prompt, quoted response or tool output that discusses a stop is not a stop.
func nativeScreenStop(kind, screen string) string {
	lines := scanWorkerScreenLines(diagnosticLines(screen))
	for _, ln := range slices.Backward(lines) {
		l := ln.trimmed
		if strings.HasPrefix(l, "? for shortcuts") || liveWorkedEnd.MatchString(l) {
			continue
		}
		if ln.isTool || strings.HasPrefix(l, "• ") || strings.HasPrefix(l, "⏺ ") || strings.HasPrefix(l, "● ") {
			return ""
		}
		if strings.HasPrefix(l, "›") || strings.HasPrefix(l, "❯") {
			if strings.TrimSpace(strings.TrimLeft(l, "›❯")) == "" || strings.HasPrefix(l, "› Ask Codex") {
				continue
			}
			return ""
		}
		banner := hasExplicitErrorPrefix(l)
		if banner {
			l = trimWorkerErrorLine(l)
		}
		if prefix, rest, ok := strings.Cut(l, ":"); ok && strings.EqualFold(prefix, "error") {
			l, banner = strings.TrimSpace(rest), true
		}
		if banner || nativeLoginTimeout.MatchString(l) {
			return nativeStopMessage(kind, l)
		}
		if !strings.Contains(l, " · ") && !strings.HasPrefix(l, "─") {
			return ""
		}
	}
	return ""
}

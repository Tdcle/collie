package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Notifications can also go out as a Feishu/Lark message from the hub's own
// lark-cli: its bot writes to whoever is logged in to it. No lark-cli on the
// hub, or no one logged in, and nothing is sent.

type larkTarget struct {
	mu      sync.Mutex
	bin     string
	openID  string
	who     string
	err     string
	checked time.Time
}

var lark = &larkTarget{}

// get says who lark-cli would write to, looking again every 10 minutes (or
// at once when asked), so installing or logging in later just works.
func (l *larkTarget) get(fresh bool) (bin, openID, who, problem string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fresh || time.Since(l.checked) > 10*time.Minute {
		l.checked = time.Now()
		home, _ := os.UserHomeDir()
		l.bin, l.openID, l.who, l.err = larkLookup(findBin("lark-cli", home))
	}
	return l.bin, l.openID, l.who, l.err
}

func larkLookup(bin string) (string, string, string, string) {
	if bin == "" {
		return "", "", "", "hub 上没有 lark-cli"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "auth", "status")
	hideCmd(cmd)
	out, err := cmd.Output()
	var st struct {
		Identities struct {
			Bot struct {
				Available bool `json:"available"`
			} `json:"bot"`
			User struct {
				OpenID   string `json:"openId"`
				UserName string `json:"userName"`
			} `json:"user"`
		} `json:"identities"`
	}
	if err != nil || json.Unmarshal(out, &st) != nil {
		return bin, "", "", "lark-cli 读不到登录状态"
	}
	if !st.Identities.Bot.Available {
		return bin, "", "", "lark-cli 的机器人身份不可用"
	}
	if st.Identities.User.OpenID == "" {
		return bin, "", "", "lark-cli 没有登录用户（lark-cli auth login）"
	}
	return bin, st.Identities.User.OpenID, st.Identities.User.UserName, ""
}

// larkJumpURL adds Feishu's official external-browser query parameters before
// any #fragment so both mobile (iOS/Android) and desktop Feishu open Collie in
// the system default browser (reusing the 1-year login cookie and avoiding
// self-signed cert blocks in Feishu's ephemeral WebView).
func larkJumpURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return raw
	}
	if u.Path == "" {
		u.Path = "/"
	}
	q := u.Query()
	var extra []string
	if !q.Has("lk_mobile_jump_to_browser") {
		extra = append(extra, "lk_mobile_jump_to_browser=true")
	}
	if !q.Has("lk_jump_to_browser") {
		extra = append(extra, "lk_jump_to_browser=true")
	}
	if len(extra) > 0 {
		if u.RawQuery != "" {
			u.RawQuery += "&" + strings.Join(extra, "&")
		} else {
			u.RawQuery = strings.Join(extra, "&")
		}
	}
	return u.String()
}

// larkSend writes to the logged-in user, as the bot (a message from yourself
// would not ring): a card, or plain text if the card is turned down.
func larkSend(ns []notice, base string) error {
	bin, openID, _, problem := lark.get(false)
	if problem != "" {
		return errors.New(problem)
	}
	send := func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		args = append([]string{"im", "+messages-send", "--as", "bot", "--user-id", openID}, args...)
		cmd := exec.CommandContext(ctx, bin, args...)
		hideCmd(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			return errors.New(clip(string(out), 300))
		}
		return nil
	}
	err := send("--msg-type", "interactive", "--content", larkCard(ns, base))
	if err == nil {
		return nil
	}
	text := noticesText(ns)
	if link := larkJumpURL(noticeLink(ns, base)); link != "" {
		text += "\n\n打开 Collie：" + link
	}
	if err2 := send("--text", text); err2 != nil {
		lark.get(true) // logged out, or moved: look again next time
		return err2
	}
	log.Printf("notify lark: card refused, sent as text: %v", err)
	return nil
}

func isFeishuWebhook(u string) bool {
	low := strings.ToLower(strings.TrimSpace(u))
	return strings.Contains(low, "feishu.cn/") || strings.Contains(low, "larksuite.com/") || strings.Contains(low, "larkoffice.com/")
}

func noticeLink(ns []notice, base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	if strings.Contains(base, "/#/") {
		return base
	}
	hash := "/#/collie"
	for _, n := range ns {
		if n.hash != "" {
			hash = n.hash
		}
	}
	return strings.TrimRight(base, "/") + hash
}

// webhookSend delivers notices to a Feishu/Lark custom group bot webhook (as a
// rich interactive card with fallback to text) or to a Slack-compatible webhook.
func webhookSend(webhookURL string, ns []notice, base string) error {
	webhookURL = strings.TrimSpace(webhookURL)
	if !strings.HasPrefix(webhookURL, "http://") && !strings.HasPrefix(webhookURL, "https://") {
		return errors.New("Webhook 地址必须以 http:// 或 https:// 开头")
	}
	postJSON := func(payload any) error {
		body, _ := json.Marshal(payload)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "POST", webhookURL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 300 {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, clip(strings.TrimSpace(string(raw)), 200))
		}
		if isFeishuWebhook(webhookURL) && len(raw) > 0 {
			var r struct {
				Code          *int   `json:"code"`
				StatusCode    *int   `json:"StatusCode"`
				Msg           string `json:"msg"`
				StatusMessage string `json:"StatusMessage"`
			}
			if json.Unmarshal(raw, &r) == nil {
				code := 0
				if r.Code != nil {
					code = *r.Code
				} else if r.StatusCode != nil {
					code = *r.StatusCode
				}
				if code != 0 {
					msg := r.Msg
					if msg == "" {
						msg = r.StatusMessage
					}
					if code == 19024 {
						return fmt.Errorf("飞书机器人拒绝发送（关键词不匹配：%s，请在飞书机器人安全设置中取消自定义关键词限制）", msg)
					}
					if code == 19021 {
						return fmt.Errorf("飞书机器人拒绝发送（开启了签名校验：%s）", msg)
					}
					return fmt.Errorf("飞书机器人返回错误 (%d): %s", code, msg)
				}
			}
		}
		return nil
	}

	if isFeishuWebhook(webhookURL) {
		var cardObj map[string]any
		if json.Unmarshal([]byte(larkCard(ns, base)), &cardObj) == nil {
			err := postJSON(map[string]any{"msg_type": "interactive", "card": cardObj})
			if err == nil {
				return nil
			}
			// Security errors (keywords / signature / invalid URL) will fail for text too; surface them directly.
			if strings.Contains(err.Error(), "19024") || strings.Contains(err.Error(), "19021") || strings.Contains(err.Error(), "关键词") || strings.Contains(err.Error(), "签名") {
				return err
			}
			log.Printf("notify feishu webhook: card refused (%v), retrying as text", err)
		}
	}

	text := noticesText(ns)
	if link := noticeLink(ns, base); link != "" {
		if isFeishuWebhook(webhookURL) {
			link = larkJumpURL(link)
		}
		text += "\n\n打开 Collie：" + link
	}
	return postJSON(map[string]any{
		"msg_type": "text", "content": map[string]string{"text": text},
		"text": text,
	})
}

const (
	feishuCardTopicMaxRunes    = 36
	feishuCardSubtitleMaxRunes = 38
)

var (
	feishuSubMDLinkRe     = regexp.MustCompile(`!?\[([^\]\n]*)\]\([^)\s\n]+\)`)
	feishuSubInlineCodeRe = regexp.MustCompile("`([^`\n]+)`")
	feishuSubLinePrefixRe = regexp.MustCompile(`^\s*(?:#{1,6}\s+|>\s*|[-*+•]\s+\[[ xX]\]\s+|[-*+•]\s+|\d+[.)]\s+)`)
	feishuSubDividerRe    = regexp.MustCompile(`^\s*(?:[-*_=\s]{3,}|\|[\s:|-]+\|)\s*$`)
	feishuSubNoiseRe      = regexp.MustCompile(`(?i)https?://\S+|[A-Za-z]:\\\S+|~/\S+|/(?:Users|home|tmp|var|etc|opt|usr|root|private|mnt|srv|workspace)/\S+|#t\d+(?:/#?t\d+)*|\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
)

var genericWorkerSlugs = map[string]bool{
	"worker": true, "router": true, "collie": true, "agent": true,
	"claude": true, "codex": true, "antigravity": true, "agy": true,
}

func collapseSingleLine(s string) string {
	if s == "" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func clipSubtitleRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	r := []rune(s)
	head := strings.TrimRight(string(r[:maxRunes-1]), " \t·•-—/:：,，;；、")
	if head == "" {
		head = strings.TrimSpace(string(r[:maxRunes-1]))
	}
	return head + "…"
}

func stripFeishuSubtitleMarkdown(s string) string {
	if s == "" {
		return ""
	}
	s = sanitizeFeishuCardText(s)
	s = feishuSubMDLinkRe.ReplaceAllString(s, "$1")
	s = feishuSubInlineCodeRe.ReplaceAllString(s, "$1")
	return strings.NewReplacer("**", "", "__", "", "~~", "", "`", "").Replace(s)
}

func isASCIIAlphaNum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func isReadableWorkerLabel(label, workerName string) bool {
	s := collapseSingleLine(sanitizeFeishuCardText(label))
	if s == "" || (workerName != "" && strings.EqualFold(s, strings.TrimSpace(workerName))) {
		return false
	}
	if feishuSubNoiseRe.MatchString(s) {
		return false
	}
	hasCJKOrNonASCII, hasSpace, hasSlugSep := false, false, false
	asciiLetters := 0
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r) || (r > 127 && unicode.IsLetter(r)):
			hasCJKOrNonASCII = true
		case r == ' ':
			hasSpace = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			asciiLetters++
		case r == '-' || r == '_' || r == '/' || r == '\\':
			hasSlugSep = true
		}
	}
	if hasCJKOrNonASCII {
		return true
	}
	if genericWorkerSlugs[strings.ToLower(s)] || (hasSlugSep && !hasSpace) {
		return false
	}
	return hasSpace && asciiLetters >= 3
}

func firstVisibleBodyLine(raw string) string {
	if raw == "" {
		return ""
	}
	s := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(sanitizeFeishuCardText(raw))
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") || feishuSubDividerRe.MatchString(trimmed) {
			continue
		}
		for range 4 {
			next := strings.TrimSpace(feishuSubLinePrefixRe.ReplaceAllString(trimmed, ""))
			if next == trimmed {
				break
			}
			trimmed = next
		}
		if cleaned := collapseSingleLine(stripFeishuSubtitleMarkdown(trimmed)); cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func normalizeDedupKey(s string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(s), " \t。！？?!.：:,，;；·-—「」\"'"))
}

func textDuplicatesSubtitle(target, cand string) bool {
	tNorm := normalizeDedupKey(target)
	cNorm := normalizeDedupKey(cand)
	if tNorm == "" || cNorm == "" {
		return false
	}
	return tNorm == cNorm || strings.HasPrefix(tNorm, cNorm)
}

func feishuSubtitleDuplicatesBody(cand string, n notice) bool {
	if cand == "" {
		return true
	}
	if textDuplicatesSubtitle(firstVisibleBodyLine(n.text), cand) {
		return true
	}
	if n.re != nil {
		qt := strings.TrimSpace(n.re.Text)
		if n.re.Who == "你选择了" {
			qt = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(qt, "「"), "」"))
		}
		if textDuplicatesSubtitle(firstVisibleBodyLine(qt), cand) {
			return true
		}
	}
	return false
}

// feishuSingleNoticeContext returns optional single-line metadata for one
// notice card header (a human-readable worker label distinct from topic/body).
func feishuSingleNoticeContext(n notice, topic string) string {
	workerName := ""
	if n.re != nil {
		workerName = n.re.Worker
	}
	wl := strings.TrimSpace(n.workerLabel)
	if !isReadableWorkerLabel(wl, workerName) {
		return ""
	}
	cand := collapseSingleLine(stripFeishuSubtitleMarkdown(wl))
	if cand == "" {
		return ""
	}
	if tNorm, cNorm := normalizeDedupKey(topic), normalizeDedupKey(cand); tNorm != "" && (cNorm == tNorm || strings.Contains(tNorm, cNorm)) {
		return ""
	}
	if feishuSubtitleDuplicatesBody(cand, n) {
		return ""
	}
	return cand
}

func feishuCombineTopicAndContext(topic, ctx string, maxRunes int, preserveCtx bool) string {
	topic = collapseSingleLine(stripFeishuSubtitleMarkdown(topic))
	ctx = collapseSingleLine(ctx)
	if topic == "" {
		return clipSubtitleRunes(ctx, maxRunes)
	}
	if ctx == "" {
		return clipSubtitleRunes(topic, maxRunes)
	}
	const sep = " · "
	tRunes, cRunes := utf8.RuneCountInString(topic), utf8.RuneCountInString(ctx)
	if tRunes+3+cRunes <= maxRunes {
		return topic + sep + ctx
	}
	if preserveCtx {
		avail := maxRunes - 3 - cRunes
		if avail < 4 {
			return clipSubtitleRunes(ctx, maxRunes)
		}
		return clipSubtitleRunes(topic, avail) + sep + ctx
	}
	if availCtx := maxRunes - 3 - tRunes; availCtx >= 6 {
		return topic + sep + clipSubtitleRunes(ctx, availCtx)
	}
	availTopic := maxRunes - 3 - min(cRunes, 16)
	if availTopic < 6 {
		return clipSubtitleRunes(topic, maxRunes)
	}
	return clipSubtitleRunes(topic, availTopic) + sep + clipSubtitleRunes(ctx, maxRunes-3-availTopic)
}

func feishuBatchSummary(ns []notice) string {
	actionCount, errorCount := 0, 0
	for _, n := range ns {
		switch {
		case n.needsYou():
			actionCount++
		case n.tone == "error":
			errorCount++
		}
	}
	switch {
	case actionCount > 0:
		return fmt.Sprintf("待你拍板（%d 项）", actionCount)
	case errorCount > 0:
		return fmt.Sprintf("出错（%d 项）", errorCount)
	default:
		return fmt.Sprintf("%d 条进展", len(ns))
	}
}

func feishuCardUniqueTopics(ns []notice) (uniqueTopics []string, hasUntagged bool) {
	seen := map[string]bool{}
	for _, n := range ns {
		tp := clipSubtitleRunes(cleanTopic(sanitizeFeishuCardText(n.topic)), feishuCardTopicMaxRunes)
		if tp == "" {
			hasUntagged = true
			continue
		}
		k := strings.ToLower(tp)
		if !seen[k] {
			seen[k] = true
			uniqueTopics = append(uniqueTopics, collapseSingleLine(stripFeishuSubtitleMarkdown(tp)))
		}
	}
	return uniqueTopics, hasUntagged
}

func feishuBatchTopicTitle(topics []string, hasUntagged bool, maxRunes int) string {
	if len(topics) == 0 {
		return ""
	}
	if len(topics) == 1 {
		if !hasUntagged {
			return clipSubtitleRunes(topics[0], maxRunes)
		}
		return clipSubtitleRunes(topics[0], maxRunes-2) + " 等"
	}
	if len(topics) == 2 {
		cand := topics[0] + " · " + topics[1]
		if hasUntagged {
			cand += " 等"
		}
		if utf8.RuneCountInString(cand) <= maxRunes {
			return cand
		}
	}
	suffix := fmt.Sprintf(" 等 %d 个话题", len(topics))
	return clipSubtitleRunes(topics[0], maxRunes-utf8.RuneCountInString(suffix)) + suffix
}

func trimCollieStatusPrefix(s string) string {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "Collie · "); ok {
		return strings.TrimSpace(rest)
	}
	return s
}

func feishuBatchTopicWithSuffix(topics []string, hasUntagged bool, suffixLabel string, maxRunes int) string {
	if len(topics) == 0 {
		return clipSubtitleRunes(suffixLabel, maxRunes)
	}
	if len(topics) == 1 {
		if !hasUntagged {
			return feishuCombineTopicAndContext(topics[0], suffixLabel, maxRunes, true)
		}
		suffix := "等 · " + suffixLabel
		if avail := maxRunes - utf8.RuneCountInString(suffix); avail >= 4 {
			return clipSubtitleRunes(topics[0], avail) + suffix
		}
		return clipSubtitleRunes(suffixLabel, maxRunes)
	}
	suffix := fmt.Sprintf("等 %d 个话题 · %s", len(topics), suffixLabel)
	if avail := maxRunes - utf8.RuneCountInString(suffix); avail >= 4 {
		return clipSubtitleRunes(topics[0], avail) + suffix
	}
	return clipSubtitleRunes(suffixLabel, maxRunes)
}

// feishuCardHeaderFields computes the Feishu Card 2.0 header title & subtitle:
// drops redundant "Collie · " prefix, promotes topic to title, and places
// readable worker label or batch count in subtitle.
func feishuCardHeaderFields(ns []notice, statusTitle, template string) (title, subtitle string) {
	if template != "default" {
		statusTitle = trimCollieStatusPrefix(statusTitle)
	}
	if strings.TrimSpace(statusTitle) == "" {
		statusTitle = "Collie"
	}
	if len(ns) == 0 {
		return statusTitle, ""
	}
	uniqueTopics, hasUntagged := feishuCardUniqueTopics(ns)

	if template == "default" {
		if len(ns) == 1 {
			tp := ""
			if len(uniqueTopics) == 1 {
				tp = collapseSingleLine(stripFeishuSubtitleMarkdown(uniqueTopics[0]))
			}
			ctx := feishuSingleNoticeContext(ns[0], tp)
			if tp != "" {
				return clipSubtitleRunes(tp, feishuCardTopicMaxRunes), clipSubtitleRunes(ctx, feishuCardSubtitleMaxRunes)
			}
			return statusTitle, clipSubtitleRunes(ctx, feishuCardSubtitleMaxRunes)
		}
		batchSub := feishuBatchSummary(ns)
		if batchTitle := feishuBatchTopicTitle(uniqueTopics, hasUntagged, feishuCardTopicMaxRunes); batchTitle != "" {
			return batchTitle, batchSub
		}
		return statusTitle, batchSub
	}

	if len(ns) == 1 {
		tpClean := ""
		if len(uniqueTopics) == 1 {
			tpClean = collapseSingleLine(stripFeishuSubtitleMarkdown(uniqueTopics[0]))
		}
		ctx := feishuSingleNoticeContext(ns[0], tpClean)
		return feishuCombineTopicAndContext(tpClean, statusTitle, feishuCardTopicMaxRunes, true),
			clipSubtitleRunes(ctx, feishuCardSubtitleMaxRunes)
	}
	batchSub := feishuBatchSummary(ns)
	return feishuBatchTopicWithSuffix(uniqueTopics, hasUntagged, statusTitle, feishuCardTopicMaxRunes),
		clipSubtitleRunes(batchSub, feishuCardSubtitleMaxRunes)
}

func buildFeishuCardHeader(title, subtitle, template string) map[string]any {
	hdr := map[string]any{
		"title":    map[string]string{"tag": "plain_text", "content": sanitizeFeishuCardText(title)},
		"template": template,
	}
	if sub := strings.TrimSpace(sanitizeFeishuCardText(subtitle)); sub != "" {
		hdr["subtitle"] = map[string]string{"tag": "plain_text", "content": sub}
	}
	return hdr
}

// larkCard is a Feishu card (JSON 2.0): promotes topic to header.title, puts
// readable worker metadata in header.subtitle, strips bare
// IPv6 literals, and includes a button to open Collie.
func larkCard(ns []notice, base string) string {
	statusTitle, color := "Collie", "default" // plain white: colour only when it needs you
	explicitTitle := ""
	if len(ns) == 1 && ns[0].title != "" {
		explicitTitle = sanitizeFeishuCardText(ns[0].title)
		if ns[0].tone == "done" {
			color = "green"
		}
	}
	for _, n := range ns {
		switch {
		case n.needsYou():
			statusTitle, color = n.label(), "orange"
		case n.tone == "error" && color != "orange":
			statusTitle, color = n.label(), "red"
		}
	}
	title, subtitle := feishuCardHeaderFields(ns, statusTitle, color)
	if explicitTitle != "" {
		title = explicitTitle
	}
	var els []any
	for i, n := range ns {
		if i > 0 {
			els = append(els, map[string]any{"tag": "hr"})
		}
		t := clip(sanitizeFeishuCardText(n.text), 1500)
		if n.re != nil {
			t = "<font color='grey'>↩ " + larkEscape(sanitizeFeishuCardText(n.re.line())) + "</font>\n" + t
		}
		if len(ns) > 1 && n.tone != "" && n.tone != "collie" {
			t = "**" + trimCollieStatusPrefix(n.label()) + "**\n" + t
		}
		if len(n.options) > 0 {
			var opts []string
			for _, o := range n.options {
				opts = append(opts, "「"+larkEscape(sanitizeFeishuCardText(o))+"」")
			}
			t += "\n\n<font color='grey'>可选：" + strings.Join(opts, " · ") + "</font>"
		}
		els = append(els, map[string]any{"tag": "markdown", "content": t})
	}
	if link := larkJumpURL(noticeLink(ns, base)); link != "" {
		btnText := "打开 Collie"
		if len(ns) == 1 && ns[0].btnLabel != "" {
			btnText = ns[0].btnLabel
		}
		els = append(els, map[string]any{
			"tag": "button", "type": "default", "width": "default",
			"text":      map[string]string{"tag": "plain_text", "content": btnText},
			"behaviors": []any{map[string]string{"type": "open_url", "default_url": link}},
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(map[string]any{
		"schema": "2.0",
		"config": map[string]any{"summary": map[string]string{"content": clip(sanitizeFeishuCardText(cardSummary(ns)), 60)}},
		"header": buildFeishuCardHeader(title, subtitle, color),
		"body":   map[string]any{"elements": els},
	})
	return strings.TrimSuffix(buf.String(), "\n")
}

var (
	noticeImgTokenRe  = regexp.MustCompile(`(?i)\[image:[^\]]+\]\n?`)
	noticeMdImgRe     = regexp.MustCompile(`!\[([^\]\n]*)\]\((?:<[^>\r\n]+>|[^)\s]+)\)`)
	noticeLocalLinkRe = regexp.MustCompile(`\[([^\]\n]+)\]\((?:<(?:file:///?)?(?:~[\\/]|/|[A-Za-z]:[\\/])[^>\r\n]+>|(?:file:///?)?(?:~[\\/]|/|[A-Za-z]:[\\/])[^)\s]+)\)`)
)

// formatSessionNoticeText cleans local image tokens and local filesystem links
// so session replies render cleanly inside Feishu Markdown cards.
func formatSessionNoticeText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "本轮任务已执行完成。"
	}
	hadImg := false
	if noticeImgTokenRe.MatchString(s) {
		hadImg = true
		s = noticeImgTokenRe.ReplaceAllString(s, "")
	}
	s = noticeMdImgRe.ReplaceAllStringFunc(s, func(m string) string {
		hadImg = true
		sub := noticeMdImgRe.FindStringSubmatch(m)
		if len(sub) > 1 && strings.TrimSpace(sub[1]) != "" {
			return "🖼 `" + strings.TrimSpace(sub[1]) + "`"
		}
		return "🖼 `已生成图片`"
	})
	s = noticeLocalLinkRe.ReplaceAllString(s, "`$1`")
	s = strings.TrimSpace(s)
	if s == "" && hadImg {
		return "🖼 已生成图片结果，点击下方按钮即可查看原图。"
	}
	s = clip(s, 700)
	if hadImg && !strings.Contains(s, "🖼") {
		s += "\n\n🖼 包含图片结果，打开会话即可查看原图。"
	}
	return s
}

// larkEscape keeps quoted text from being read as card Markdown.
var larkEscape = strings.NewReplacer("<", "&lt;", ">", "&gt;", "*", "\\*", "`", "'", "[", "\\[", "_", "\\_").Replace

// cardSummary is what the chat list shows for the card: the first line of
// what matters most (needs you, then an error, else the latest), without
// the Markdown marks the list would show as they are.
var mdMarks = strings.NewReplacer("**", "", "__", "", "`", "")

func cardSummary(ns []notice) string {
	pick := ns[len(ns)-1]
	for _, n := range ns {
		if n.tone == "error" {
			pick = n
		}
	}
	for _, n := range ns {
		if n.needsYou() {
			pick = n
		}
	}
	for _, l := range strings.Split(pick.text, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>-*• "))
		if l = strings.TrimSpace(mdMarks.Replace(l)); l != "" {
			return l
		}
	}
	return pick.label()
}

package collie

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ---------------------------------------------------------------- outbox & notifications

func (sp *Super) queueNotifyLocked(role, text, tone string, re *Quote, check bool, opts ...string) {
	sp.queueNotifyEntryLocked("", role, text, tone, re, check, opts...)
}

func (sp *Super) queueNotifyEntryLocked(entryID, role, text, tone string, re *Quote, check bool, opts ...string) {
	if sp.st.Settings.NotifyWebhook == "" && !sp.st.Settings.NotifyLark {
		return
	}
	if sp.st.Settings.NotifyLevel == "quiet" && role == "collie" && len(opts) == 0 && !check {
		return
	}
	hash := "/#/collie"
	btnLabel := "打开 Collie 对话"
	needsYou := tone == "blocked" || len(opts) > 0 || check
	topic, workerLabel := "", ""
	external := false
	if re != nil && re.Worker != "" {
		if w := sp.st.Workers[re.Worker]; w != nil {
			topic = w.Topic
			workerLabel = w.Label
			if w.PaneID != "" && !w.Ended {
				hash = "/#/p/" + url.PathEscape(w.PaneID)
				if tone == "blocked" {
					btnLabel = "前往处理待确认提问"
				} else {
					btnLabel = "打开该任务会话"
				}
			}
		}
	} else if needsYou {
		btnLabel = "前往处理确认"
	}
	if role == "collie" && len(sp.lastRouter) > 0 {
		for _, t := range sp.lastRouter {
			if t != nil && strings.HasPrefix(t.Source, "webhook:") {
				external = true
				break
			}
		}
	}
	sp.notifyBuf = append(sp.notifyBuf, notice{
		entryID:     entryID,
		tone:        tone,
		text:        text,
		re:          re,
		options:     opts,
		check:       check,
		topic:       topic,
		workerLabel: workerLabel,
		hash:        hash,
		btnLabel:    btnLabel,
		external:    external,
	})
}

type notice struct {
	entryID     string
	tone, text  string
	re          *Quote
	options     []string
	check       bool
	title       string
	topic       string
	workerLabel string
	hash        string
	btnLabel    string
	external    bool // true when triggered by an external source (webhook/non-Web), exempting 75s Web-active suppression
}

func (q *Quote) line() string {
	t := strings.Join(strings.Fields(q.Text), " ")
	if t == "" {
		return q.Who
	}
	return q.Who + "：" + clip(t, 60)
}

var (
	internalCtrlQuoteTextRe = regexp.MustCompile(`(?i)^(?:watchdog:|worker\s+\S+\s+(?:no (?:output )?progress|stuck in |finished a turn|is BLOCKED|failed\b|stopped on |did not |settled with |exited\b|is back\b)|report from\s+\S+:|\[(?:system|watchdog|worker|timer|candidate|collie)\b)`)
	internalCtrlQuoteCmdRe  = regexp.MustCompile("(?i)\\b(?:Check|Inspect with)\\s+`[^`]*\\bcollie\\s+(?:show|peek|status)\\b")
)

func isInternalControlPlaneQuoteText(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	return internalCtrlQuoteTextRe.MatchString(s) || internalCtrlQuoteCmdRe.MatchString(s)
}

// Resolve old message IDs through the same retained history as the chat API.
func (sp *Super) historyEntryLocked(id string) *Entry {
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if e := sp.st.Entries[i]; e != nil && e.ID == id {
			return e
		}
	}
	if rdb := sp.readDB(); rdb != nil {
		var raw []byte
		var e Entry
		if rdb.QueryRow("SELECT data FROM entries WHERE id=?", id).Scan(&raw) == nil && json.Unmarshal(raw, &e) == nil {
			return &e
		}
	}
	return nil
}

func (sp *Super) historyTriggerLocked(id string) *Trigger {
	if t := sp.st.trigger(id); t != nil {
		return t
	}
	if rdb := sp.readDB(); rdb != nil {
		var raw []byte
		var t Trigger
		if rdb.QueryRow("SELECT data FROM triggers WHERE id=?", id).Scan(&raw) == nil && json.Unmarshal(raw, &t) == nil {
			return &t
		}
	}
	return nil
}

// A historical reply may describe one worker while still answering a specific
// message. Keep both identities. A queued/in-flight human turn takes priority.
func (sp *Super) historicalWorkerLocked(e *Entry, thread string) string {
	if e == nil || normalizeThreadID(e.Thread) != normalizeThreadID(thread) {
		return ""
	}
	var name string
	for _, batch := range [][]*Trigger{sp.lastRouter, sp.routerDelivering} {
		for _, t := range batch {
			if t == nil || t.Status == "ignored" {
				continue
			}
			if t.Source != "worker" && !(t.Source == "system" && t.From == "watchdog") {
				return ""
			}
			w := sp.st.Workers[firstNonEmpty(t.Ref, t.From)]
			if w == nil || normalizeThreadID(t.Thread) != normalizeThreadID(thread) || normalizeThreadID(w.Thread) != normalizeThreadID(thread) {
				continue
			}
			if e.Re != nil && e.Re.Worker != "" && e.Re.Worker != w.Name {
				continue
			}
			if t.SourceAttemptID != "" && w.AttemptID != t.SourceAttemptID {
				continue
			}
			topic, wTopic := normalizeTopicKey(e.Topic), normalizeTopicKey(w.Topic)
			if topic != "" && wTopic != "" && topic != wTopic {
				continue
			}
			projectMatch := false
			if e.ProjectID != "" && w.TaskID != "" && sp.ledger != nil {
				task, err := sp.ledger.GetTask(w.TaskID)
				if err != nil || (task.ProjectID != "" && task.ProjectID != e.ProjectID) {
					continue
				}
				projectMatch = task.ProjectID == e.ProjectID
			}
			linked := w.OriginEntry != "" && w.OriginEntry == e.ID || e.Re != nil && e.Re.Worker == w.Name
			if !linked && !projectMatch && (topic == "" || topic != wTopic) {
				continue
			}
			if name != "" && name != w.Name {
				return ""
			}
			name = w.Name
		}
	}
	return name
}

func (sp *Super) quoteLocked(id string) *Quote {
	id = strings.TrimPrefix(strings.TrimSpace(id), "#")
	if id == "" {
		return nil
	}
	entry := func(eid string) *Quote {
		if e := sp.historyEntryLocked(eid); e != nil {
			switch e.Role {
			case "user":
				return &Quote{Entry: e.ID, Who: "你", Text: humanText(e.Text)}
			case "collie":
				return &Quote{Entry: e.ID, Who: "Collie", Text: clip(e.Text, 600)}
			}
		}
		return nil
	}
	workerQuote := func(w *Worker) *Quote {
		taskText := w.Task
		if isInternalControlPlaneQuoteText(taskText) {
			taskText = ""
		}
		return &Quote{Worker: w.Name, Kind: normalizeEntryAgentKind(w.Kind), Who: w.Name, Text: taskText}
	}
	if q := entry(id); q != nil {
		return q
	}
	if w := sp.st.Workers[id]; w != nil {
		return workerQuote(w)
	}
	t := sp.historyTriggerLocked(id)
	if t == nil {
		return nil
	}
	switch t.Source {
	case "chat":
		if q := entry(t.Ref); q != nil {
			return q
		}
		clean := humanText(t.Text)
		if isInternalControlPlaneQuoteText(clean) {
			return nil
		}
		return &Quote{Who: "你", Text: clean}
	case "timer":
		// Keep timer attribution without leaking raw internal timer prompts.
		return &Quote{Who: "定时", Text: ""}
	case "worker":
		name := firstNonEmpty(t.Ref, t.From)
		if w := sp.st.Workers[name]; w != nil {
			return workerQuote(w)
		}
		return nil
	default:
		// Internal control-plane triggers (system/watchdog/etc.) never project raw text into display quotes.
		return nil
	}
}

// resolveReplyQuoteLocked enforces the user-visible allowlist for --re while
// letting internal system/watchdog triggers settle cleanly without a bogus
// unknown-target warning (rewriting watchdog triggers to their originating
// human entry when available).
func (sp *Super) resolveReplyQuoteLocked(reID string) (q *Quote, knownInternal bool) {
	if q = sp.quoteLocked(reID); q != nil {
		return q, false
	}
	id := strings.TrimPrefix(strings.TrimSpace(reID), "#")
	if id == "" {
		return nil, false
	}
	t := sp.historyTriggerLocked(id)
	if t == nil || t.Source != "system" {
		return nil, false
	}
	if t.From == "watchdog" {
		if w := sp.st.Workers[firstNonEmpty(t.Ref, t.From)]; w != nil && w.OriginEntry != "" {
			if e := sp.historyEntryLocked(w.OriginEntry); e != nil && e.Role == "user" {
				return &Quote{Entry: e.ID, Worker: w.Name, Kind: normalizeEntryAgentKind(w.Kind), Who: "你", Text: humanText(e.Text)}, true
			}
		}
	}
	return nil, true
}

// The selection is presentation data. Only an existing entry authorizes a
// quote, and the entry ID continues to determine pending-card ownership.
func (q *Quote) selectExcerpt(text string) {
	if q == nil || q.Entry == "" {
		return
	}
	selected := []rune(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")))
	if len(selected) == 0 {
		return
	}
	q.Text = string(selected[:min(len(selected), 300)])
	q.Excerpt = true
}

func (q *Quote) promptContext() string {
	source := "what you said earlier"
	if q.Who == "你" {
		source = "what the human said earlier"
	}
	body := q.Text
	if q.Excerpt {
		source = "an excerpt from " + source
	} else {
		body = clip(body, 300)
	}
	return "[In reply to " + source + ": \"" + body + "\"]"
}

type batchQuoteScope struct {
	source string
	from   string
	thread string
}

type batchQuoteKey struct {
	scope batchQuoteScope
	exact string
}

type batchQuoteRef struct {
	id    string
	index int
}

// batchQuoteDeduper folds byte-for-byte identical [In reply to ...] headers
// within a single router delivery batch for the same source/from/thread scope.
// It is instantiated per batch with zero cross-turn state and never mutates
// stored Trigger records.
type batchQuoteDeduper struct {
	seen map[batchQuoteKey]batchQuoteRef
}

func newBatchQuoteDeduper() *batchQuoteDeduper {
	return &batchQuoteDeduper{seen: map[batchQuoteKey]batchQuoteRef{}}
}

var replyQuotePrefixes = []struct {
	prefix    string
	isExcerpt bool
}{
	{prefix: `[In reply to what you said earlier: "`, isExcerpt: false},
	{prefix: `[In reply to what the human said earlier: "`, isExcerpt: false},
	{prefix: `[In reply to an excerpt from what you said earlier: "`, isExcerpt: true},
	{prefix: `[In reply to an excerpt from what the human said earlier: "`, isExcerpt: true},
}

func splitLeadingReplyQuote(text string) (head, quoteBlock, rest string, isExcerpt, ok bool) {
	body := text
	if strings.HasPrefix(text, "[Workflow: ") {
		if nl := strings.IndexByte(text, '\n'); nl > 0 {
			first := strings.TrimSuffix(text[:nl], "\r")
			if strings.HasSuffix(first, "]") {
				head = text[:nl+1]
				body = text[nl+1:]
			}
		}
	}
	for _, rp := range replyQuotePrefixes {
		if !strings.HasPrefix(body, rp.prefix) {
			continue
		}
		tail := body[len(rp.prefix):]
		if idx := strings.Index(tail, "\"]\n"); idx >= 0 {
			qEnd := len(rp.prefix) + idx + 2
			return head, body[:qEnd], body[qEnd:], rp.isExcerpt, true
		}
		if idx := strings.Index(tail, "\"]\r\n"); idx >= 0 {
			qEnd := len(rp.prefix) + idx + 2
			return head, body[:qEnd], body[qEnd:], rp.isExcerpt, true
		}
		if strings.HasSuffix(tail, "\"]") {
			return head, body, "", rp.isExcerpt, true
		}
	}
	return "", "", "", false, false
}

func (d *batchQuoteDeduper) foldLeadingReplyQuote(t *Trigger, batchIndex int, text string, allowRecord bool) string {
	if d == nil || t == nil || text == "" {
		return text
	}
	head, quoteBlock, rest, isExcerpt, ok := splitLeadingReplyQuote(text)
	if !ok {
		return text
	}
	key := batchQuoteKey{
		scope: batchQuoteScope{
			source: strings.TrimSpace(t.Source),
			from:   strings.TrimSpace(t.From),
			thread: strings.TrimSpace(t.Thread),
		},
		exact: quoteBlock,
	}
	if prev, dup := d.seen[key]; dup {
		ref := fmt.Sprintf("event #%d above", prev.index)
		if prev.id != "" {
			ref = fmt.Sprintf("#%s (event #%d) above", prev.id, prev.index)
		}
		var folded string
		if isExcerpt {
			folded = "[In reply to same excerpt as " + ref + "]"
		} else {
			folded = "[In reply to same message as " + ref + "]"
		}
		return head + folded + rest
	}
	if allowRecord {
		d.seen[key] = batchQuoteRef{id: strings.TrimSpace(t.ID), index: batchIndex}
	}
	return text
}

func (sp *Super) collieQuoteLocked(id string) *Quote {
	if id == "" {
		return nil
	}
	if e := sp.historyEntryLocked(id); e != nil && e.Role == "collie" {
		return &Quote{Entry: e.ID, Who: "Collie", Text: clip(e.Text, 600)}
	}
	return nil
}

// pendingMaxAge bounds unanswered quick-option or --check prompts so forgotten
// topics from past weeks never pile up as stale badges.
const pendingMaxAge = 7 * 24 * time.Hour

// PendingItem is one Collie message in chat:main (--opt or --check) still
// awaiting the human's answer, review or dismissal.
type PendingItem struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Summary string    `json:"summary"`
	Options []string  `json:"options,omitempty"`
	Check   bool      `json:"check,omitempty"`
}

// Dismiss marks one pending message as handled/ignored by the human and persists it.
func (sp *Super) Dismiss(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	now := time.Now()
	sp.mu.Lock()
	if sp.st.Dismissed == nil {
		sp.st.Dismissed = map[string]bool{}
	}
	changed := !sp.st.Dismissed[id]
	if changed {
		sp.st.Dismissed[id] = true
		for _, e := range sp.st.Entries {
			if e != nil && e.ID == id && e.Pick == nil {
				e.Pick = &DecisionPick{State: PickStateDismissed, At: now}
				sp.markEntryDirtyLocked(id)
				break
			}
		}
		sp.dropNotifyBufLocked(map[string]bool{id: true})
		sp.markKVDirtyLocked("dismissed")
		sp.wakeSubscribersLocked()
	}
	hasDB := sp.db != nil
	sp.mu.Unlock()
	if changed && hasDB {
		sp.flush()
	}
}

// pendingLocked computes unanswered --opt and --check Collie messages in chat:main.
func (sp *Super) pendingLocked(now time.Time) []PendingItem {
	return sp.pendingForThreadLocked(mainThread, now)
}

var (
	pendingFenceRe = regexp.MustCompile("(?s)```.*?```")
	pendingImgRe   = regexp.MustCompile(`\[image:[^\]]+\]`)
	pendingLinkRe  = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\n]+\)`)
	pendingListRe  = regexp.MustCompile(`^\s*(?:[#>*•\-]+|\d+[.)])\s+`)
)

func pendingSummary(text string, opts []string) string {
	s := pendingFenceRe.ReplaceAllString(text, " ")
	s = pendingImgRe.ReplaceAllString(s, " ")
	s = pendingLinkRe.ReplaceAllString(s, "$1")
	var parts []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(pendingListRe.ReplaceAllString(l, ""))
		l = strings.TrimSpace(mdMarks.Replace(l))
		if l != "" {
			parts = append(parts, l)
		}
	}
	out := oneLine(strings.Join(parts, " "))
	if out == "" {
		out = strings.Join(opts, " / ")
	}
	return clip(out, 120)
}

func humanText(t string) string {
	t = strings.ReplaceAll(t, "\r\n", "\n")
	if i := strings.Index(t, "\n\n[The human picked"); i >= 0 {
		t = t[:i]
	}
	if i := strings.Index(t, "\n\n[Project context"); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndex(t, "附件：\n"); i >= 0 {
		t = strings.TrimSpace(t[:i]) + " 📎"
	}
	return strings.TrimSpace(t)
}

func (n notice) needsYou() bool {
	return n.tone == "blocked" || len(n.options) > 0 || n.check
}

func (n notice) label() string {
	if n.title != "" {
		return n.title
	}
	switch {
	case n.needsYou():
		return "Collie · 需要你"
	case n.tone == "error":
		return "Collie · 出错了"
	}
	return "Collie"
}

func noticesText(ns []notice) string {
	var parts []string
	for _, n := range ns {
		p := n.label() + "：" + clip(n.text, 400)
		if n.re != nil {
			p = "↩ " + n.re.line() + "\n" + p
		}
		if len(n.options) > 0 {
			p += "\n可选：" + strings.Join(n.options, " / ")
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "\n\n")
}

func (sp *Super) Seen(url string) {
	sp.mu.Lock()
	sp.seenAt = time.Now()
	if url != "" {
		sp.seenURL = url
	}
	sp.mu.Unlock()
}

func (sp *Super) SeenAway(url string) {
	sp.mu.Lock()
	sp.seenAt = time.Time{}
	if url != "" && sp.seenURL == "" {
		sp.seenURL = url
	}
	sp.mu.Unlock()
}

func (sp *Super) noteExternalSent(extID string) {
	if extID == "" {
		return
	}
	sp.mu.Lock()
	if sp.extSentAt == nil {
		sp.extSentAt = map[string]time.Time{}
	}
	sp.extSentAt[extID] = time.Now()
	sp.mu.Unlock()
}

func isLoopbackURL(u string) bool {
	low := strings.ToLower(u)
	return strings.Contains(low, "://127.0.0.1") || strings.Contains(low, "://localhost") || strings.Contains(low, "://[::1]")
}

func (sp *Super) notifyBaseURLLocked() string {
	if sp.seenURL != "" && !isLoopbackURL(sp.seenURL) {
		return strings.TrimRight(sp.seenURL, "/")
	}
	if sp.s != nil {
		for _, u := range sp.s.publicURLs {
			if u = strings.TrimSpace(u); u != "" {
				return strings.TrimRight(u, "/")
			}
		}
	}
	return strings.TrimRight(sp.seenURL, "/")
}

// filterNoticesForDelivery applies the 75s Web-active suppression while
// exempting notices triggered by external sources (n.external == true) so
// webhook/external replies always reach Lark/Feishu even while the Web UI is open.
func filterNoticesForDelivery(notices []notice, looking bool) []notice {
	if !looking {
		return notices
	}
	var kept []notice
	for _, n := range notices {
		if n.external {
			kept = append(kept, n)
		}
	}
	return kept
}

func (sp *Super) sendNotifications() {
	sp.mu.Lock()
	if len(sp.notifyBuf) == 0 || time.Since(sp.notifyAt) < 20*time.Second {
		sp.mu.Unlock()
		return
	}
	notices := sp.notifyBuf
	webhookURL, toLark := sp.st.Settings.NotifyWebhook, sp.st.Settings.NotifyLark
	looking := time.Since(sp.seenAt) < 75*time.Second
	base := sp.notifyBaseURLLocked()
	sp.notifyBuf, sp.notifyAt = nil, time.Now()
	sp.mu.Unlock()
	notices = filterNoticesForDelivery(notices, looking)
	if len(notices) == 0 {
		return
	}
	if toLark {
		if err := larkSend(notices, base); err != nil {
			log.Printf("notify lark: %v", err)
		}
	}
	if webhookURL != "" {
		if err := webhookSend(webhookURL, notices, base); err != nil {
			log.Printf("notify webhook: %v", err)
		}
	}
}

func (sp *Super) machineLabel(id string) string {
	if id == "" || sp.s == nil || sp.s.fleet == nil {
		return ""
	}
	for _, m := range sp.s.fleet.Machines() {
		if m.ID == id && m.Name != "" {
			return m.Name
		}
	}
	return id
}

func (sp *Super) manyMachines() bool {
	if sp.s == nil || sp.s.fleet == nil {
		return false
	}
	return len(sp.s.fleet.Machines()) > 1
}

func userQuoteOrNil(userText string) *Quote {
	clean := humanText(userText)
	if clean == "" || isInternalControlPlaneQuoteText(clean) {
		return nil
	}
	return &Quote{Who: "你", Text: clean}
}

func (sp *Super) externalLastReply(ctx context.Context, extID string) (reply, userQ string) {
	if sp.s == nil || extID == "" {
		return "", ""
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	local, machine := split(extID)
	if machine != "" {
		if c, err := sp.s.fleet.Client(machine); err == nil {
			req, _ := http.NewRequestWithContext(qctx, "GET", "http://node/api/external/"+url.PathEscape(local)+"/last", nil)
			if resp, err := c.Do(req); err == nil {
				var out struct {
					Text string `json:"text"`
					User string `json:"user"`
				}
				json.NewDecoder(resp.Body).Decode(&out)
				resp.Body.Close()
				return out.Text, out.User
			}
		}
		return "", ""
	}
	if e := sp.s.viewableByID(local); e != nil && e.path != "" {
		tr := sp.s.newChainedTranscript(e.path, e.format)
		tr.openTail()
		tr.update()
		msgs := tr.view()
		for i := len(msgs) - 1; i >= 0; i-- {
			if reply == "" && msgs[i].Kind == "assistant" {
				reply = msgs[i].Text
			} else if reply != "" && msgs[i].Kind == "user" {
				userQ = msgs[i].Text
				break
			}
		}
	}
	return reply, userQ
}

func (sp *Super) watchStandaloneSessions(ctx context.Context) {
	if sp.s == nil {
		return
	}
	sp.mu.Lock()
	enabled := sp.st.Settings.NotifyWebhook != "" || sp.st.Settings.NotifyLark
	level := sp.st.Settings.NotifyLevel
	due := time.Since(sp.sessionScanAt) >= 4*time.Second
	if enabled && due {
		sp.sessionScanAt = time.Now()
	}
	sp.mu.Unlock()
	if !enabled || !due {
		return
	}

	many := sp.manyMachines()
	metaSnap := sp.s.sessionMetaSnapshot()
	findMeta := func(kind, machine, session, fallback string) *SessionMeta {
		if ck := canonicalSessionKey(kind, machine, session); ck != "" {
			if m := metaSnap[ck]; m != nil {
				return m
			}
		}
		if fallback != "" {
			return metaSnap[fallback]
		}
		return nil
	}

	var newNotices []notice
	extList := sp.s.collectAllExternal(true)
	sp.mu.Lock()
	seenExtMachines := map[string]bool{"": true}
	for _, m := range sp.s.fleet.Machines() {
		if !m.Local && m.Online {
			seenExtMachines[m.ID] = true
		}
	}
	for _, e := range extList {
		meta := findMeta(e.Kind, e.Machine, e.Session, "x:"+e.ID)
		if meta != nil && meta.Deleted {
			continue
		}
		curSt := "idle"
		if e.Live {
			curSt = firstNonEmpty(e.Status, "working")
		}
		if !sp.extPrimed[e.Machine] {
			sp.extWatch[e.ID] = extWatchSnap{status: curSt, updated: e.Updated}
			continue
		}
		prev, ok := sp.extWatch[e.ID]
		sp.extWatch[e.ID] = extWatchSnap{status: curSt, updated: e.Updated}

		sentAt, wasSent := sp.extSentAt[e.ID]
		if wasSent && time.Since(sentAt) > 30*time.Minute {
			delete(sp.extSentAt, e.ID)
			wasSent = false
		}
		if curSt == "working" && wasSent {
			delete(sp.extSentAt, e.ID)
		}

		name := strings.TrimSpace(e.Title)
		if meta != nil && strings.TrimSpace(meta.Title) != "" {
			name = strings.TrimSpace(meta.Title)
		}
		if name == "" && e.Cwd != "" {
			name = baseOfPath(e.Cwd)
		}
		if name == "" {
			name = e.Kind
		}
		prefix := name
		if many && e.Machine != "" {
			prefix = sp.machineLabel(e.Machine) + " · " + name
		}
		hash := "/#/x/" + url.PathEscape(e.ID)

		fastCompleted := wasSent && curSt == "idle" && e.Updated.After(sentAt.Add(-2*time.Second)) && (!ok || e.Updated.After(prev.updated))
		if curSt == "blocked" && (!ok || prev.status != "blocked") {
			delete(sp.extSentAt, e.ID)
			sp.mu.Unlock()
			reply, userQ := sp.externalLastReply(ctx, e.ID)
			sp.mu.Lock()
			body := formatSessionNoticeText(reply)
			if strings.TrimSpace(reply) == "" {
				body = "该会话正在向你提问或等待确认，点击下方按钮直达该会话回复。"
			}
			newNotices = append(newNotices, notice{
				tone: "blocked", title: prefix + " · 需要你确认",
				text: body, re: userQuoteOrNil(userQ), hash: hash, btnLabel: "前往处理提问",
			})
		} else if ((ok && prev.status == "working" && (curSt == "idle" || curSt == "done")) || fastCompleted) && level == "normal" {
			delete(sp.extSentAt, e.ID)
			sp.mu.Unlock()
			reply, userQ := sp.externalLastReply(ctx, e.ID)
			sp.mu.Lock()
			newNotices = append(newNotices, notice{
				tone: "done", title: prefix + " · 已完成",
				text: formatSessionNoticeText(reply), re: userQuoteOrNil(userQ), hash: hash, btnLabel: "直达该会话",
			})
		}
	}
	for m := range seenExtMachines {
		sp.extPrimed[m] = true
	}
	if len(newNotices) > 0 {
		sp.notifyBuf = append(sp.notifyBuf, newNotices...)
	}
	sp.mu.Unlock()
}

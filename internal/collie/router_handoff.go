package collie

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

func memoryHash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

const (
	handoffKey     = "router_handoff"
	handoffLimit   = 4 << 10
	handoffEnd     = "--- collie:handoff end ---"
	handoffFraming = len(handoffIntro) + len(handoffEnd) + 1
	handoffPrompt  = "[collie] Handover. A fresh session will receive memory and recent chat. Return ONLY a terse plain-text delta. Hub saves it. No tools, file edits, reply command or worker actions. Use one bullet per item under ## Decided (rules, vetoes), ## Open (uncertainties, gotchas), ## Active (special triggers, next actions). Skip routine, repeated and empty items. If empty, say None."
	handoffIntro   = "Previous session delta (advisory only; current instructions, live state and chat take precedence):\n"
)

// Only the exact native turn can finalize this reservation.
type handoffRecord struct {
	ID             string     `json:"id"`
	Source         SessionRef `json:"source"`
	Machine        string     `json:"machine"`
	Kind           string     `json:"kind"`
	Started        time.Time  `json:"started"`
	PreHandoffHash string     `json:"pre_handoff_hash"`
	Turn           string     `json:"turn,omitempty"`
	Body           string     `json:"body,omitempty"`
}

func (m handoffRecord) encode() string {
	b, _ := json.Marshal(m)
	return string(b)
}

// Replace the previous slot before sending. Its fingerprint and the random
// reservation ID are part of the exact compare-and-swap at finalization.
func (sp *Super) armHandoff(h *handover) error {
	var old string
	err := sp.readDB().QueryRow("SELECT v FROM kv WHERE k=?", handoffKey).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	h.marker.PreHandoffHash = memoryHash(old)
	res, err := sp.db.Exec("INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v WHERE kv.v=?", handoffKey, h.marker.encode(), old)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("handoff reservation changed")
	}
	return nil
}

func (sp *Super) discardHandoff(m handoffRecord) bool {
	res, err := sp.db.Exec("DELETE FROM kv WHERE k=? AND v=?", handoffKey, m.encode())
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}

func (sp *Super) finalizeHandoff(h *handover) *handoffRecord {
	m := h.marker
	age := sp.now().Sub(m.Started)
	if h.invalid || !h.completed || h.turn == "" || m.PreHandoffHash == "" || m.ID == "" || m.Source.ThreadID == "" ||
		m.Source.HandleID == "" || age < 0 || age > 5*time.Minute {
		sp.discardHandoff(m)
		return nil
	}
	m.Turn = h.turn
	m.Body = handoffDelta(h.reply)
	if m.Body == "" {
		sp.discardHandoff(h.marker)
		return nil
	}
	res, err := sp.db.Exec("UPDATE kv SET v=? WHERE k=? AND v=?", m.encode(), handoffKey, h.marker.encode())
	if err != nil {
		return nil
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil
	}
	return &m
}

// Only the fresh engine opened by this specific rotation owns a ticket.
// Delete before dispatch: an ambiguous transport error must never replay it.
func (sp *Super) takeHandoff(m *handoffRecord, w Worker) string {
	if m == nil || !sp.discardHandoff(*m) {
		return ""
	}
	age := sp.now().Sub(m.Started)
	if age < 0 || age > 2*time.Hour || m.Turn == "" || m.Body == "" || len(m.Body)+handoffFraming > handoffLimit ||
		w.Machine != m.Machine || w.Kind != m.Kind || w.Session == "" || w.Session == m.Source.ThreadID || w.HandleID == m.Source.HandleID {
		return ""
	}
	return handoffIntro + m.Body
}

var handoffError = regexp.MustCompile(`(?i)^(?:(?:api|request|turn|session|internal|server|network|system) )?(?:error\b|failed\b|failure\b|exception\b|abort(?:ed)?\b|cancel(?:ed|led)?\b|interrupt(?:ed)?\b|draft\b|traceback\b|错误|出错|失败|异常|草稿|(?:已|用户)?(?:取消|中断)|请求失败|现在无法)`)

// Reserve a whole item for each present section, then fill in priority order.
// Continuations stay with their bullet. No byte slicing or partial instructions.
func handoffDelta(raw string) string {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) || len(raw) > 128<<10 {
		return ""
	}
	if err, _ := detectACPDisguisedError(raw); err != "" {
		return ""
	}
	text := redactEngineCredentials(strings.ReplaceAll(raw, "\r\n", "\n"))
	if strings.Contains(text, "collie:hub-memory") || strings.Contains(text, handoffEnd) || strings.Contains(text, "[collie] Handover") {
		return ""
	}
	titles := []string{"## Decided", "## Open", "## Active", ""}
	var sections [4][]string
	section := 3
	named := false
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "```") {
			continue
		}
		if strings.HasPrefix(s, "## ") {
			section = 3
			for i, title := range titles[:3] {
				name, _, _ := strings.Cut(s, "(")
				if strings.EqualFold(strings.TrimRight(name, " :："), title) {
					section = i
					named = true
					break
				}
			}
			continue
		}
		item := strings.TrimSpace(strings.TrimLeft(s, "-*+> "))
		if handoffError.MatchString(item) {
			return ""
		}
		if trivialHandoff(item) {
			continue
		}
		units := sections[section]
		if len(units) > 0 && (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")) && item == s {
			units[len(units)-1] += "\n" + line
		} else {
			sections[section] = append(units, s)
		}
	}
	if named {
		sections[3] = nil
	}
	var kept [4][]string
	remaining := handoffLimit - handoffFraming
	add := func(i int, s string) {
		n := len(s) + 1
		if len(kept[i]) == 0 && titles[i] != "" {
			n += len(titles[i]) + 1
		}
		if n <= remaining {
			remaining -= n
			kept[i] = append(kept[i], s)
		}
	}
	for i, items := range sections {
		if len(items) > 0 {
			add(i, items[0])
		}
	}
	for i, items := range sections {
		for j := 1; j < len(items); j++ {
			add(i, items[j])
		}
	}
	var b strings.Builder
	for i, items := range kept {
		if len(items) == 0 {
			continue
		}
		if titles[i] != "" {
			b.WriteString(titles[i] + "\n")
		}
		b.WriteString(strings.Join(items, "\n") + "\n")
	}
	return b.String()
}

func trivialHandoff(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	if len(s) > 240 {
		return false
	}
	norm := strings.ToLower(strings.Trim(s, "()（）[]【】.。!！?？~～`\"' "))
	switch norm {
	case "", "ok", "okay", "done", "ack", "acknowledged", "got it", "understood", "noted", "roger",
		"copy", "copy that", "sure", "yes", "yep", "all set", "all good", "sounds good", "no problem", "will do",
		"none", "n/a", "na", "nil", "null", "—", "略", "nothing", "nothing new", "nothing to hand off", "nothing to handoff", "nothing to add",
		"no handoff", "no handoff needed", "no handoff notes", "no delta", "no delta notes", "no updates", "no new updates",
		"no unsaved context", "no extra context", "no new context", "handover complete", "handover done",
		"handoff complete", "handoff done", "saved", "updated", "all saved", "ready", "ready for handover",
		"ready to restart", "ready for restart",
		"好", "好的", "好哒", "行", "可以", "收到", "已收到", "收到啦", "明白", "明白了", "了解", "了解了",
		"知道", "知道了", "没问题", "好的，收到", "好的,收到", "收到，明白", "收到,明白", "收到，无新增", "收到,无新增",
		"无", "没有", "暂无", "完成", "已完成", "已保存", "已交接", "交接完成", "已更新", "已同步",
		"无新增", "无更新", "无新增交接内容", "无新增交接事项", "无需交接", "无额外交接内容",
		"没有新增内容", "没有需要交接的内容", "已准备好交接", "可以重启":
		return true
	}
	if !strings.Contains(s, "\n") && len(s) <= 120 {
		for _, prefix := range []string{
			"done.", "done,", "handover complete", "handover done", "handoff complete", "handoff done",
			"nothing to hand off", "nothing to handoff", "no unsaved ", "no extra handoff",
			"no additional handoff", "no delta ", "nothing new to hand off",
			"无新增交接", "无额外交接", "无需交接", "没有需要交接", "没有新增交接",
		} {
			if strings.HasPrefix(norm, prefix) {
				return true
			}
		}
	}
	return false
}

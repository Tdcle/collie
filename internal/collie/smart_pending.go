package collie

import (
	"strings"
	"time"
)

// Smart pending resolution rules:
//
//  1. Quoted text reply closes the referenced pending --opt or --check card in
//     the same thread immediately (Pick.State = "picked" if text matches an
//     option label, else "custom", plus Dismissed[id] = true).
//  2. Unquoted plain-text reply checks ONLY the immediately preceding chat
//     message (role user/collie, skipping system/worker events) in the same
//     thread: if it is an open --opt card sent within adjacentRecedeMaxAge
//     (5 minutes), ONLY that card recedes out of pending (Pick.State =
//     "receded") while staying softly dimmed and clickable in the chat stream.
//     Older cards, --check items, and async earlier pending cards are NEVER
//     touched.
//  3. Batch DismissAll clears all currently pending items in a thread in one
//     idempotent call and wakes SSE subscribers immediately.

const adjacentRecedeMaxAge = 5 * time.Minute

func cleanTopic(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func normalizeTopicKey(s string) string {
	return strings.ToLower(cleanTopic(s))
}

func inReplyChain(descendant, ancestor string, parentOf map[string]string) bool {
	if descendant == "" || ancestor == "" {
		return false
	}
	cur := descendant
	for step := 0; step < 64 && cur != ""; step++ {
		if cur == ancestor {
			return true
		}
		cur = parentOf[cur]
	}
	return false
}

func effectiveEntryTopicInMap(e *Entry, byID map[string]*Entry, workers map[string]*Worker) string {
	cur := e
	for step := 0; step < 64 && cur != nil; step++ {
		if k := normalizeTopicKey(cur.Topic); k != "" {
			return k
		}
		if cur.Re != nil && cur.Re.Worker != "" && workers != nil {
			if w := workers[cur.Re.Worker]; w != nil {
				if k := normalizeTopicKey(w.Topic); k != "" {
					return k
				}
			}
		}
		if cur.Re == nil || cur.Re.Entry == "" || byID == nil {
			break
		}
		cur = byID[cur.Re.Entry]
	}
	return ""
}

// pendingForThreadLocked computes unanswered --opt and --check Collie messages
// in thread (empty defaults to chat:main).
func (sp *Super) pendingForThreadLocked(thread string, now time.Time) []PendingItem {
	th := normalizeThreadID(thread)
	es := sp.st.Entries
	parentOf := make(map[string]string, len(es))
	byID := make(map[string]*Entry, len(es))
	for _, x := range es {
		if x == nil || x.ID == "" {
			continue
		}
		byID[x.ID] = x
		if x.Re != nil && x.Re.Entry != "" {
			parentOf[x.ID] = x.Re.Entry
		}
	}
	var out []PendingItem
	for i, e := range es {
		if e == nil || e.Role != "collie" || normalizeThreadID(e.Thread) != th || (len(e.Options) == 0 && !e.Check) || e.ID == "" {
			continue
		}
		if sp.st.Dismissed[e.ID] || e.Pick != nil {
			continue
		}
		if !now.IsZero() && !e.At.IsZero() && now.Sub(e.At) > pendingMaxAge {
			continue
		}
		opts := cleanOptions(e.Options)
		if len(opts) == 0 && !e.Check {
			continue
		}
		eTopic := effectiveEntryTopicInMap(e, byID, sp.st.Workers)
		resolved := false
		for j := i + 1; j < len(es); j++ {
			next := es[j]
			if next == nil || normalizeThreadID(next.Thread) != th {
				continue
			}
			if next.Role != "user" || next.Re == nil || next.Re.Entry == "" {
				continue
			}
			reID := next.Re.Entry
			if reID == e.ID {
				resolved = true
				break
			}
			if inReplyChain(reID, e.ID, parentOf) {
				if eTopic == "" {
					resolved = true
					break
				}
				if nextTopic := effectiveEntryTopicInMap(next, byID, sp.st.Workers); nextTopic == "" || nextTopic == eTopic {
					resolved = true
					break
				}
			}
		}
		if !resolved {
			out = append(out, PendingItem{
				ID:      e.ID,
				At:      e.At,
				Summary: pendingSummary(e.Text, opts),
				Options: opts,
				Check:   e.Check && len(opts) == 0,
			})
		}
	}
	return out
}

func matchOptionChoice(opts []string, text string) string {
	norm := normOptLabel(text)
	if norm == "" {
		return ""
	}
	for _, o := range opts {
		if normOptLabel(o) == norm {
			return o
		}
	}
	return ""
}

// resolvePendingOnUserMessageLocked applies Rules 1 and 2 right after a new
// user chat entry userE is appended to sp.st.Entries. Caller holds sp.mu.
// Returns the IDs of cards whose state changed.
func (sp *Super) resolvePendingOnUserMessageLocked(userE *Entry) []string {
	if userE == nil || userE.Role != "user" {
		return nil
	}
	th := normalizeThreadID(userE.Thread)
	now := userE.At
	if now.IsZero() {
		now = time.Now()
	}
	if sp.st.Dismissed == nil {
		sp.st.Dismissed = map[string]bool{}
	}

	// Rule 1: Quoted reply closes the referenced pending --opt or --check card.
	if userE.Re != nil && userE.Re.Entry != "" {
		refID := userE.Re.Entry
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			e := sp.st.Entries[i]
			if e == nil || e.ID != refID {
				continue
			}
			if e.Role != "collie" || normalizeThreadID(e.Thread) != th {
				return nil
			}
			if len(e.Options) == 0 && !e.Check {
				return nil
			}
			// Allow a previously receded --opt card to be explicitly picked/answered.
			if e.Pick != nil && e.Pick.State != PickStateReceded {
				return nil
			}
			state := PickStateCustom
			choice := matchOptionChoice(e.Options, userE.Text)
			if choice != "" {
				state = PickStatePicked
			}
			e.Pick = &DecisionPick{State: state, Choice: choice, At: now, By: userE.ID}
			sp.st.Dismissed[e.ID] = true
			sp.markEntryDirtyLocked(e.ID)
			sp.markKVDirtyLocked("dismissed")
			sp.wakeSubscribersLocked()
			return []string{e.ID}
		}
		return nil
	}

	// Rule 2: Unquoted reply checks ONLY the immediately preceding chat message
	// (user or collie, skipping event entries) in the same thread. If it is an
	// open --opt card within adjacentRecedeMaxAge (5m), softly recede ONLY it.
	userIdx := sp.entryIndexLocked(userE.ID)
	if userIdx <= 0 {
		return nil
	}
	for i := userIdx - 1; i >= 0; i-- {
		prev := sp.st.Entries[i]
		if prev == nil || normalizeThreadID(prev.Thread) != th {
			continue
		}
		if prev.Role != "collie" && prev.Role != "user" {
			continue // skip system/worker event entries
		}
		if prev.Role != "collie" {
			return nil // immediately preceding chat turn was human, not a Collie card
		}
		if len(prev.Options) == 0 || prev.Pick != nil || sp.st.Dismissed[prev.ID] {
			return nil // --check cards and already-resolved cards are never auto-receded
		}
		if !prev.At.IsZero() && now.Sub(prev.At) > adjacentRecedeMaxAge {
			return nil // stale --opt card older than 5 minutes stays pending
		}
		prev.Pick = &DecisionPick{State: PickStateReceded, At: now, By: userE.ID}
		sp.markEntryDirtyLocked(prev.ID)
		sp.wakeSubscribersLocked()
		return []string{prev.ID}
	}
	return nil
}

// DismissAll clears all currently pending --opt and --check items in thread
// (empty defaults to chat:main) in one idempotent call.
func (sp *Super) DismissAll(thread string) []string {
	now := time.Now()
	sp.mu.Lock()
	items := sp.pendingForThreadLocked(thread, now)
	if len(items) == 0 {
		sp.mu.Unlock()
		return nil
	}
	if sp.st.Dismissed == nil {
		sp.st.Dismissed = map[string]bool{}
	}
	ids := make([]string, 0, len(items))
	idSet := make(map[string]bool, len(items))
	for _, it := range items {
		sp.st.Dismissed[it.ID] = true
		ids = append(ids, it.ID)
		idSet[it.ID] = true
	}
	for _, e := range sp.st.Entries {
		if e != nil && idSet[e.ID] && e.Pick == nil {
			e.Pick = &DecisionPick{State: PickStateDismissed, At: now}
			sp.markEntryDirtyLocked(e.ID)
		}
	}
	sp.dropNotifyBufLocked(idSet)
	sp.markKVDirtyLocked("dismissed")
	sp.wakeSubscribersLocked()
	hasDB := sp.db != nil
	sp.mu.Unlock()
	if hasDB {
		sp.flush()
	}
	return ids
}

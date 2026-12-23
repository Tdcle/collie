package collie

import (
	"strings"
	"time"
)

const (
	dupOptScanEntries  = 40
	dupOptScanAge      = 24 * time.Hour
	dupOptMinShared    = 2
	dupOptJaccardFloor = 0.67
)

// normOptLabel normalizes an option label for duplicate comparison.
func normOptLabel(s string) string { return strings.Join(strings.Fields(s), " ") }

func optLabelSet(opts []string) map[string]struct{} {
	set := make(map[string]struct{}, len(opts))
	for _, o := range opts {
		if n := normOptLabel(o); n != "" {
			set[n] = struct{}{}
		}
	}
	return set
}

func sameOptionSet(a, b []string) bool {
	sa, sb := optLabelSet(a), optLabelSet(b)
	if len(sa) == 0 || len(sa) != len(sb) {
		return false
	}
	for k := range sa {
		if _, ok := sb[k]; !ok {
			return false
		}
	}
	return true
}

// optionSetsDuplicate reports whether two open option groups represent the same
// decision: exact set equality, or near-identical sets passing the fuzzy gate
// (Jaccard >= 0.67 with at least two identical labels).
func optionSetsDuplicate(a, b []string) bool {
	if sameOptionSet(a, b) {
		return true
	}
	sa, sb := optLabelSet(a), optLabelSet(b)
	if len(sa) == 0 || len(sb) == 0 {
		return false
	}
	shared := 0
	for k := range sa {
		if _, ok := sb[k]; ok {
			shared++
		}
	}
	if shared < dupOptMinShared {
		return false
	}
	union := len(sa) + len(sb) - shared
	if union <= 0 {
		return false
	}
	return float64(shared)/float64(union) >= dupOptJaccardFloor
}

func normalizeThreadID(t string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return mainThread
	}
	return t
}

func (sp *Super) optionCardOpenLocked(e *Entry) bool {
	if e == nil || e.Role != "collie" || e.ID == "" || len(e.Options) == 0 {
		return false
	}
	if e.Pick != nil || sp.st.Dismissed[e.ID] {
		return false
	}
	return true
}

// markSupersededLocked closes an open option card as replaced by newerID.
// Includes chain compression so any older receipt pointing at e.ID jumps
// straight to newerID. Caller holds sp.mu.
func (sp *Super) markSupersededLocked(e *Entry, newerID string, at time.Time) bool {
	if !sp.optionCardOpenLocked(e) {
		return false
	}
	if sp.st.Dismissed == nil {
		sp.st.Dismissed = map[string]bool{}
	}
	if at.IsZero() {
		at = time.Now()
	}
	e.Pick = &DecisionPick{State: PickStateSuperseded, At: at, By: newerID}
	sp.st.Dismissed[e.ID] = true
	sp.markEntryDirtyLocked(e.ID)
	sp.markKVDirtyLocked("dismissed")
	for _, x := range sp.st.Entries {
		if x != nil && x != e && x.Pick != nil &&
			x.Pick.State == PickStateSuperseded && x.Pick.By == e.ID {
			x.Pick.By = newerID
			sp.markEntryDirtyLocked(x.ID)
		}
	}
	return true
}

// dropNotifyBufLocked removes still-buffered outbound notices for the given
// entry IDs so a card that was just auto-superseded or dismissed is not pushed
// to external channels as a fresh actionable card. Caller holds sp.mu.
func (sp *Super) dropNotifyBufLocked(ids map[string]bool) {
	if len(ids) == 0 || len(sp.notifyBuf) == 0 {
		return
	}
	kept := sp.notifyBuf[:0]
	for _, n := range sp.notifyBuf {
		if n.entryID != "" && ids[n.entryID] {
			continue
		}
		kept = append(kept, n)
	}
	sp.notifyBuf = kept
}

func (sp *Super) entryIndexLocked(id string) int {
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if sp.st.Entries[i] != nil && sp.st.Entries[i].ID == id {
			return i
		}
	}
	return -1
}

// supersedeDuplicatesOnWriteLocked is invoked right after a new option card
// newE is appended: closes recent open cards in the same thread whose option
// set duplicates newE's. Returns the IDs closed. Caller holds sp.mu.
func (sp *Super) supersedeDuplicatesOnWriteLocked(newE *Entry) []string {
	if newE == nil || len(newE.Options) == 0 {
		return nil
	}
	now := newE.At
	if now.IsZero() {
		now = time.Now()
	}
	thread := normalizeThreadID(newE.Thread)
	newIdx := sp.entryIndexLocked(newE.ID)
	if newIdx < 0 {
		return nil
	}
	var closed []string
	closedSet := map[string]bool{}
	scanned := 0
	for i := newIdx - 1; i >= 0 && scanned < dupOptScanEntries; i-- {
		e := sp.st.Entries[i]
		if e == nil || normalizeThreadID(e.Thread) != thread {
			continue
		}
		scanned++
		if !e.At.IsZero() && now.Sub(e.At) > dupOptScanAge {
			break
		}
		if !sp.optionCardOpenLocked(e) {
			continue
		}
		if !optionSetsDuplicate(e.Options, newE.Options) {
			continue
		}
		if sp.markSupersededLocked(e, newE.ID, now) {
			closed = append(closed, e.ID)
			closedSet[e.ID] = true
		}
	}
	if len(closed) > 0 {
		sp.dropNotifyBufLocked(closedSet)
		sp.wakeSubscribersLocked()
	}
	return closed
}

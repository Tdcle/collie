package collie

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Dreaming: while Collie sleeps (nightly, or on demand) a separate session
// reviews what happened since the last dream (the chat with the human and
// Collie's own session logs) and tidies memory/. It replaces stale entries
// and records patterns that only show across many sessions. Collie then wakes
// up in a fresh session.

const (
	dreamName                      = "collie-dream"
	dreamLabel                     = "collie · dream"
	dreamDispatchedSlotKVKey       = "dream_dispatched_slot"
	dreamRecoveryRetryKVKey        = "dream_recovery_retry"
	dreamCatchUpWindow             = 18 * time.Hour
	dreamNightlyMaxRetries         = 2
	dreamNightlyMaxRecoveryRetries = 1
)

type dreamRecoveryRetry struct {
	Slot  string `json:"slot"`
	Count int    `json:"count"`           // restart-recovery retries consumed for this slot
	Total int    `json:"total,omitempty"` // unified automatic retries (normal failures + restarts)
}

func (r dreamRecoveryRetry) effectiveTotal() int {
	if r.Total > r.Count {
		return r.Total
	}
	return r.Count
}

type dreamRun struct {
	at             time.Time
	slot           string // RFC3339 scheduled slot when reason == "nightly"
	machine        string
	started        bool // the dream session is up and has its prompt
	worked         bool
	idleAt         time.Time
	engine         *routerEngineState
	reason         string
	blockedAt      time.Time
	told           bool
	memBefore      *dreamMemorySnapshot
	turnEnded      bool   // confirmed native engine turn completed or session exited/closed
	turnFailed     bool   // TurnCompleted arrived with non-completed status
	engineGone     bool   // engine handle already reported 404/closed/exited
	stateUnknown   bool   // launcher timed out or engine state could not be confirmed
	lastErrCode    string // latest TurnCompleted/Fault error code
	lastErrMessage string // latest TurnCompleted/Fault diagnostic message
}

type dreamMemorySnapshot struct {
	active  map[string]string // rel slash path -> content (excluding archive/ and tasks/done/)
	archive map[string]string // rel slash path -> content (under archive/ or tasks/done/)
}

func isDreamArchiveRelPath(rel string) bool {
	return rel == "archive" || strings.HasPrefix(rel, "archive/") ||
		rel == "tasks/done" || strings.HasPrefix(rel, "tasks/done/")
}

func snapshotDreamMemory(memDir string) *dreamMemorySnapshot {
	snap := &dreamMemorySnapshot{
		active:  map[string]string{},
		archive: map[string]string{},
	}
	if strings.TrimSpace(memDir) == "" {
		return snap
	}
	_ = filepath.WalkDir(memDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != memDir && strings.EqualFold(d.Name(), "projects") && filepath.Dir(p) == memDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		rel, err := filepath.Rel(memDir, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if isDreamArchiveRelPath(rel) {
			snap.archive[rel] = string(raw)
		} else {
			snap.active[rel] = string(raw)
		}
		return nil
	})
	return snap
}

const dreamArchiveDiceThreshold = 0.6

// normalizeForDice collapses whitespace runs to single spaces and trims ends.
func normalizeForDice(s string) []rune {
	var out []rune
	inSpace := true
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace {
				out = append(out, ' ')
				inSpace = true
			}
			continue
		}
		out = append(out, r)
		inSpace = false
	}
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}

// charBigramDice computes the Sørensen-Dice similarity over character bigrams.
func charBigramDice(a, b string) float64 {
	ra := normalizeForDice(a)
	rb := normalizeForDice(b)
	if len(ra) == 0 && len(rb) == 0 {
		return 1.0
	}
	if len(ra) == 0 || len(rb) == 0 {
		return 0.0
	}
	if len(ra) == 1 && len(rb) == 1 {
		if ra[0] == rb[0] {
			return 1.0
		}
		return 0.0
	}
	if len(ra) < 2 || len(rb) < 2 {
		return 0.0
	}
	counts := make(map[[2]rune]int, len(ra)-1)
	for i := 0; i < len(ra)-1; i++ {
		counts[[2]rune{ra[i], ra[i+1]}]++
	}
	inter := 0
	for i := 0; i < len(rb)-1; i++ {
		bg := [2]rune{rb[i], rb[i+1]}
		if counts[bg] > 0 {
			counts[bg]--
			inter++
		}
	}
	return float64(2*inter) / float64((len(ra)-1)+(len(rb)-1))
}

// charBigramCoverage computes the fraction of src character bigrams present in
// dst (recall). Used by the Dream anti-loss guard to verify whether content
// removed from an active memory file was preserved in archive additions.
func charBigramCoverage(src, dst string) float64 {
	ra := normalizeForDice(src)
	rb := normalizeForDice(dst)
	if len(ra) == 0 {
		return 1.0
	}
	if len(rb) == 0 {
		return 0.0
	}
	if len(ra) == 1 {
		for _, r := range rb {
			if r == ra[0] {
				return 1.0
			}
		}
		return 0.0
	}
	if len(rb) < 2 {
		return 0.0
	}
	dstCounts := make(map[[2]rune]int, len(rb)-1)
	for i := 0; i < len(rb)-1; i++ {
		dstCounts[[2]rune{rb[i], rb[i+1]}]++
	}
	matched := 0
	total := len(ra) - 1
	for i := 0; i < total; i++ {
		bg := [2]rune{ra[i], ra[i+1]}
		if dstCounts[bg] > 0 {
			dstCounts[bg]--
			matched++
		}
	}
	return float64(matched) / float64(total)
}

// guardDreamMemoryLoss compares active memory/*.md files after Dream against
// the pre-Dream snapshot. Any non-empty file that shrank by >40% with
// charBigramDice < 0.6 and whose removed content does not appear in archive
// additions is automatically restored from the snapshot.
func guardDreamMemoryLoss(memDir string, before *dreamMemorySnapshot) []string {
	restored, _, _ := auditDreamMemory(memDir, before)
	return restored
}

// Count attempted losses even when restoration fails. A low-similarity
// replacement without shrinkage is observational only, confirmed by the
// post snapshot. Keep the existing restoration threshold unchanged.
func auditDreamMemory(memDir string, before *dreamMemorySnapshot) (restored []string, loss, replaced bool) {
	if before == nil || len(before.active) == 0 || strings.TrimSpace(memDir) == "" {
		return
	}
	afterSnap := snapshotDreamMemory(memDir)
	var archBuf strings.Builder
	archKeys := make([]string, 0, len(afterSnap.archive))
	for k := range afterSnap.archive {
		archKeys = append(archKeys, k)
	}
	sort.Strings(archKeys)
	for _, k := range archKeys {
		cur := afterSnap.archive[k]
		prev := before.archive[k]
		if cur != prev {
			archBuf.WriteString(cur)
			archBuf.WriteByte('\n')
		}
	}
	archivedDelta := archBuf.String()

	keys := make([]string, 0, len(before.active))
	for k := range before.active {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		orig := before.active[rel]
		beforeRunes := len(normalizeForDice(orig))
		if beforeRunes == 0 {
			continue
		}
		after := afterSnap.active[rel]
		afterRunes := len(normalizeForDice(after))
		// Only trigger when a non-empty file loses more than 40% of its runes.
		if orig == after {
			continue
		}
		dice := charBigramDice(orig, after)
		if dice >= dreamArchiveDiceThreshold {
			continue
		}
		// Allow legitimate archiving if removed content appears in archive/ or tasks/done/ additions.
		if archivedDelta != "" {
			if cov := charBigramCoverage(orig, after+"\n"+archivedDelta); cov >= dreamArchiveDiceThreshold {
				continue
			}
		}
		if afterRunes*100 >= beforeRunes*60 {
			if charBigramCoverage(orig, after) < dreamArchiveDiceThreshold {
				replaced = true
			}
			continue
		}
		loss = true
		dst := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			log.Printf("dream anti-loss guard: mkdir %s: %v", rel, err)
			continue
		}
		if err := os.WriteFile(dst, []byte(orig), 0o600); err != nil {
			log.Printf("dream anti-loss guard: restore %s: %v", rel, err)
			continue
		}
		log.Printf("dream anti-loss guard: restored %s (runes %d->%d, dice=%.3f)", rel, beforeRunes, afterRunes, dice)
		restored = append(restored, rel)
	}
	return
}

func (sp *Super) dreaming() bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.dream != nil
}

func (sp *Super) now() time.Time {
	if sp != nil && sp.nowFn != nil {
		return sp.nowFn()
	}
	return time.Now()
}

func (sp *Super) lastDream() time.Time {
	rdb := sp.readDB()
	if rdb == nil {
		return time.Time{}
	}
	var raw string
	if rdb.QueryRow(`SELECT v FROM kv WHERE k='last_dream'`).Scan(&raw) == nil {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (sp *Super) setLastDream(t time.Time) {
	sp.db.Exec(`INSERT INTO kv(k,v) VALUES('last_dream',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, t.Format(time.RFC3339))
}

func (sp *Super) loadDreamDispatchedSlot() string {
	rdb := sp.readDB()
	if rdb == nil {
		return ""
	}
	var raw string
	_ = rdb.QueryRow(`SELECT v FROM kv WHERE k=?`, dreamDispatchedSlotKVKey).Scan(&raw)
	return strings.TrimSpace(raw)
}

func (sp *Super) clearDreamDispatchedSlot() {
	if sp.db == nil {
		return
	}
	_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=?`, dreamDispatchedSlotKVKey)
}

func (sp *Super) clearDreamDispatchedSlotIf(slot string) {
	if sp.db == nil {
		return
	}
	if slot == "" {
		_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=?`, dreamDispatchedSlotKVKey)
		return
	}
	_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=? AND v=?`, dreamDispatchedSlotKVKey, slot)
}

func (sp *Super) loadDreamRetryRecord(slot string) dreamRecoveryRetry {
	rdb := sp.readDB()
	if rdb == nil || slot == "" {
		return dreamRecoveryRetry{}
	}
	var raw string
	if rdb.QueryRow(`SELECT v FROM kv WHERE k=?`, dreamRecoveryRetryKVKey).Scan(&raw) != nil || strings.TrimSpace(raw) == "" {
		return dreamRecoveryRetry{}
	}
	var rec dreamRecoveryRetry
	if err := json.Unmarshal([]byte(raw), &rec); err != nil || rec.Slot != slot || rec.Count < 0 || rec.Total < 0 {
		return dreamRecoveryRetry{}
	}
	return rec
}

func (sp *Super) saveDreamRetryRecord(rec dreamRecoveryRetry) {
	if sp.db == nil || rec.Slot == "" {
		return
	}
	if rec.Total < rec.Count {
		rec.Total = rec.Count
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	_, _ = sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, dreamRecoveryRetryKVKey, string(b))
}

func (sp *Super) loadDreamRecoveryRetries(slot string) int {
	return sp.loadDreamRetryRecord(slot).Count
}

func (sp *Super) saveDreamRecoveryRetries(slot string, count int) {
	rec := sp.loadDreamRetryRecord(slot)
	rec.Slot = slot
	rec.Count = count
	if rec.Total < count {
		rec.Total = count
	}
	sp.saveDreamRetryRecord(rec)
}

func (sp *Super) clearDreamRecoveryRetries() {
	if sp.db == nil {
		return
	}
	_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=?`, dreamRecoveryRetryKVKey)
}

// recoverInterruptedDream reconciles a nightly dream_dispatched_slot left behind
// after a Hub restart. When the interrupted slot is still inside its trigger
// window and has not advanced last_dream, it allows at most one persisted
// restart recovery retry within the unified nightly retry budget before
// stop-loss advancing last_dream to prevent crash loops.
func (sp *Super) recoverInterruptedDream() bool {
	if sp.db == nil {
		return false
	}
	dispatched := sp.loadDreamDispatchedSlot()
	if dispatched == "" {
		return false
	}
	dispatchedSlot, err := time.Parse(time.RFC3339, dispatched)
	if err != nil || !sp.lastDream().Before(dispatchedSlot) {
		sp.clearDreamDispatchedSlot()
		sp.clearDreamRecoveryRetries()
		return false
	}

	now := sp.now()
	sp.clearDreamDispatchedSlot()

	sp.mu.Lock()
	_, _, enabled := sp.dreamAtLocked()
	curSlot := sp.dueDreamSlotForLocked(now)
	sp.mu.Unlock()

	inWindow := enabled && !curSlot.IsZero() && curSlot.Equal(dispatchedSlot) &&
		!now.Before(dispatchedSlot) && !now.After(dispatchedSlot.Add(dreamCatchUpWindow))

	if inWindow {
		rec := sp.loadDreamRetryRecord(dispatched)
		total := rec.effectiveTotal()
		if rec.Count < dreamNightlyMaxRecoveryRetries && total < dreamNightlyMaxRetries {
			rec.Slot = dispatched
			rec.Count++
			rec.Total = total + 1
			sp.saveDreamRetryRecord(rec)
			sp.mu.Lock()
			sp.dreamFailSlot = dispatchedSlot
			sp.dreamFailures = rec.Total
			sp.dreamFailAt = time.Time{} // allow immediate recovery on next tick
			sp.mu.Unlock()
			log.Printf("dream: recovered interrupted nightly dream for slot %s; allowing automatic retry (recovery %d/%d, total %d/%d)",
				dispatched, rec.Count, dreamNightlyMaxRecoveryRetries, rec.Total, dreamNightlyMaxRetries)
			return true
		}
	}

	wm := now
	if now.After(dispatchedSlot.Add(dreamCatchUpWindow)) {
		wm = dispatchedSlot
	}
	if sp.lastDream().Before(wm) {
		sp.setLastDream(wm)
	}
	sp.clearDreamRecoveryRetries()
	sp.mu.Lock()
	sp.dreamFailSlot = time.Time{}
	sp.dreamFailures = 0
	sp.dreamFailAt = time.Time{}
	sp.mu.Unlock()
	log.Printf("dream: stop-loss advanced last_dream to %s after interrupted nightly dream for slot %s (inWindow=%v)",
		wm.Format(time.RFC3339), dispatched, inWindow)
	return false
}

// dreamAtLocked parses the nightly time ("04:00" by default; "off" disables).
func (sp *Super) dreamAtLocked() (h, m int, ok bool) {
	v := sp.st.Settings.DreamAt
	if v == "" {
		v = "04:00"
	}
	if v == "off" {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(v, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 4, 0, true
	}
	return h, m, true
}

// nextDream is when the next scheduled nightly dream will occur for UI display (zero when off).
func (sp *Super) nextDream(now time.Time) time.Time {
	sp.mu.Lock()
	h, m, ok := sp.dreamAtLocked()
	sp.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !now.Before(t) && !sp.lastDream().Before(t) {
		return t.AddDate(0, 0, 1)
	}
	if now.After(t.Add(dreamCatchUpWindow)) {
		return t.AddDate(0, 0, 1)
	}
	if !now.Before(t) {
		// Today's slot passed; if still pending catch-up (e.g. laptop was asleep at 04:00),
		// show tomorrow's slot in UI after failed quota, otherwise keep next upcoming slot clear.
		sp.mu.Lock()
		exhausted := sp.dreamFailSlot.Equal(t) && sp.dreamFailures > dreamNightlyMaxRetries
		sp.mu.Unlock()
		if exhausted {
			return t.AddDate(0, 0, 1)
		}
		return t.AddDate(0, 0, 1)
	}
	return t
}

// dueDreamSlot returns the scheduled dream slot that is currently due to run
// (allowing up to 18h of catch-up so a laptop asleep at 04:00 smoothly runs its
// memory tidy once opened and idle in the morning), or zero when nothing is due.
func (sp *Super) dueDreamSlot(now time.Time) time.Time {
	sp.mu.Lock()
	h, m, ok := sp.dreamAtLocked()
	sp.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if now.Before(slot) {
		slot = slot.AddDate(0, 0, -1)
	}
	if now.After(slot.Add(dreamCatchUpWindow)) {
		return time.Time{}
	}
	// A submitted or ambiguously acknowledged dream must not run twice,
	// except when recoverInterruptedDream explicitly clears the slot for its
	// single in-window retry after a Hub restart.
	dispatched := sp.loadDreamDispatchedSlot()
	if dispatched == slot.Format(time.RFC3339) || !sp.lastDream().Before(slot) {
		return time.Time{}
	}
	return slot
}

func dreamRetryBackoff(failures int) time.Duration {
	switch {
	case failures <= 0:
		return 0
	case failures == 1:
		return 5 * time.Minute
	default:
		return 20 * time.Minute
	}
}

func formatDreamRetryWait(d time.Duration) string {
	if d >= time.Minute {
		mins := int((d + 30*time.Second) / time.Minute)
		if mins < 1 {
			mins = 1
		}
		return fmt.Sprintf("%d 分钟", mins)
	}
	secs := int((d + 500*time.Millisecond) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("%d 秒", secs)
}

var dreamRateLimitPhraseRe = regexp.MustCompile(`(?i)\brate[\s_-]*limit(?:\s+(?:exceeded|reached))?\b`)

// isDreamNonRetryableFailure classifies native engine failure codes/messages
// by reusing worker_error.go and task_engine_failure.go. Transient rate-limit
// (429), server overload (5xx), transport/process exit, and empty exits remain
// retryable; permanent auth failures, invalid models, context/payload/OOM
// limits, and hard quota exhaustion stop-loss immediately.
func isDreamNonRetryableFailure(code, msg string) bool {
	clean := strings.TrimSpace(msg)
	if clean != "" {
		if isTransientNotFoundError(clean) || isQuotaRemainingNotice(clean) {
			return false
		}
		if isWorkerContentBlockedError(clean) {
			return true
		}
		// Strip transient "rate limit [exceeded|reached]" and time-budget timeout
		// phrases before checking workerNonRetryableRe so they don't false-match
		// bare "limit exceeded" or "budget exhausted".
		nonRetryProbe := dreamRateLimitPhraseRe.ReplaceAllString(stripTimeBudgetPhrases(clean), "")
		if workerNonRetryableRe.MatchString(nonRetryProbe) {
			return true
		}
		if workerRetryableRe.MatchString(clean) || isTimeBudgetTimeoutError(clean) {
			return false
		}
	}
	switch classifyEngineFailure(code, clean) {
	case FailureAuthExpired, FailureModelUnavailable, FailureOOMKilled, FailurePayloadTooLarge, FailureContextOverflow:
		return true
	case FailureQuotaExceeded:
		c := strings.ToLower(strings.TrimSpace(code))
		return c == FailureQuotaExceeded || quotaHardExhaustedRe.MatchString(stripTimeBudgetPhrases(clean))
	default:
		return false
	}
}

// handleNightlyDreamFailure reconciles retry state, dispatched slot, and
// stop-loss watermark for a failed nightly dream without holding sp.mu during
// DB I/O. When confirmedTerminated is false (engine state unknown or still
// running), it keeps dream_dispatched_slot intact and refuses re-dispatch.
func (sp *Super) handleNightlyDreamFailure(slotTime time.Time, slotStr string, now time.Time, confirmedTerminated bool, errCode, errMsg string) (retryScheduled, nonRetryable bool, attempt int, wait time.Duration) {
	if slotTime.IsZero() && slotStr != "" {
		if parsed, err := time.Parse(time.RFC3339, slotStr); err == nil {
			slotTime = parsed
		}
	}
	if slotTime.IsZero() {
		sp.mu.Lock()
		slotTime = sp.dueDreamSlotForLocked(now)
		sp.mu.Unlock()
	}
	if slotStr == "" && !slotTime.IsZero() {
		slotStr = slotTime.Format(time.RFC3339)
	}

	if !confirmedTerminated {
		log.Printf("dream (nightly): engine state unknown or still active for slot %s; keeping dispatched marker to prevent duplicate dispatch", slotStr)
		return false, false, 0, 0
	}

	if isDreamNonRetryableFailure(errCode, errMsg) {
		sp.clearDreamDispatchedSlotIf(slotStr)
		sp.clearDreamRecoveryRetries()
		if sp.lastDream().Before(now) {
			sp.setLastDream(now)
		}
		sp.mu.Lock()
		sp.dreamFailSlot = time.Time{}
		sp.dreamFailures = 0
		sp.dreamFailAt = time.Time{}
		sp.mu.Unlock()
		log.Printf("dream (nightly): permanent failure (%s: %s) for slot %s; stop-loss advanced last_dream", errCode, errMsg, slotStr)
		return false, true, 0, 0
	}

	rec := sp.loadDreamRetryRecord(slotStr)
	sp.mu.Lock()
	inMem := 0
	if !slotTime.IsZero() && sp.dreamFailSlot.Equal(slotTime) {
		inMem = sp.dreamFailures
	}
	sp.mu.Unlock()

	used := rec.effectiveTotal()
	if inMem > used {
		used = inMem
	}
	nextAttempt := used + 1
	if nextAttempt <= dreamNightlyMaxRetries {
		w := dreamRetryBackoff(nextAttempt)
		inWindow := slotTime.IsZero() || !now.Add(w).After(slotTime.Add(dreamCatchUpWindow))
		if inWindow {
			if slotStr != "" {
				rec.Slot = slotStr
				rec.Total = nextAttempt
				sp.saveDreamRetryRecord(rec)
			}
			sp.clearDreamDispatchedSlotIf(slotStr)
			sp.mu.Lock()
			sp.dreamFailSlot = slotTime
			sp.dreamFailures = nextAttempt
			sp.dreamFailAt = now
			sp.mu.Unlock()
			log.Printf("dream (nightly): retryable failure (%s: %s) for slot %s; deferred retry %d/%d in %s",
				errCode, errMsg, slotStr, nextAttempt, dreamNightlyMaxRetries, w)
			return true, false, nextAttempt, w
		}
	}

	// Retry budget exhausted or next backoff would exceed the 18h catch-up window.
	sp.clearDreamDispatchedSlotIf(slotStr)
	sp.clearDreamRecoveryRetries()
	wm := now
	if !slotTime.IsZero() && now.After(slotTime.Add(dreamCatchUpWindow)) {
		wm = slotTime
	}
	if sp.lastDream().Before(wm) {
		sp.setLastDream(wm)
	}
	sp.mu.Lock()
	sp.dreamFailSlot = slotTime
	sp.dreamFailures = dreamNightlyMaxRetries + 1
	sp.dreamFailAt = now
	sp.mu.Unlock()
	log.Printf("dream (nightly): retries exhausted or out of window (%s: %s) for slot %s; stop-loss advanced last_dream to %s",
		errCode, errMsg, slotStr, wm.Format(time.RFC3339))
	return false, false, used, 0
}

func (sp *Super) dueDreamSlotForLocked(now time.Time) time.Time {
	h, m, ok := sp.dreamAtLocked()
	if !ok {
		return time.Time{}
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if now.Before(slot) {
		slot = slot.AddDate(0, 0, -1)
	}
	return slot
}

// somethingHappenedLocked: was there any conversation or worker job since t?
func (sp *Super) somethingHappenedLocked(t time.Time) bool {
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e.At.Before(t) {
			break
		}
		if e.Role == "user" || e.Role == "collie" {
			return true
		}
	}
	for _, w := range sp.st.Workers {
		if w != nil && w.CreatedAt.After(t) {
			return true
		}
	}
	return false
}

// checkDream runs every tick: drives a dream in progress, or starts the nightly one.
func (sp *Super) checkDream(ctx context.Context, live map[string]liveAgent, queued bool) {
	sp.mu.Lock()
	d := sp.dream
	sp.mu.Unlock()
	if d != nil {
		sp.driveDream(ctx, d, live)
		return
	}
	now := sp.now()
	slot := sp.dueDreamSlot(now)
	if slot.IsZero() {
		return
	}
	a, alive := live[routerName]
	last := sp.lastDream()
	sp.mu.Lock()
	// Enforce retry backoff & per-slot cap so startup errors never tight-loop every tick!
	if sp.dreamFailSlot.Equal(slot) {
		if sp.dreamFailures > dreamNightlyMaxRetries || (!sp.dreamFailAt.IsZero() && now.Sub(sp.dreamFailAt) < dreamRetryBackoff(sp.dreamFailures)) {
			sp.mu.Unlock()
			return
		}
	}
	routerMach := sp.st.Settings.RouterMachine
	busy := sp.routerLaunching || sp.handover != nil || queued || !sp.routerAskedAt.IsZero() ||
		(alive && a.Status != "idle" && a.Status != "done")
	happened := sp.somethingHappenedLocked(last)
	sp.mu.Unlock()
	if busy {
		return
	}
	if !happened {
		sp.setLastDream(now) // a quiet day: nothing to dream about
		sp.clearDreamDispatchedSlot()
		sp.clearDreamRecoveryRetries()
		return
	}
	// If Collie's configured Brain lives on a specific computer (e.g. Mac) that is
	// currently asleep/offline, quietly wait for it to reconnect rather than
	// failing or falling back to an unproxied relay Hub at 04:00 AM.
	if routerMach != "" && sp.s != nil && sp.s.fleet != nil {
		if _, err := sp.s.fleet.machine(routerMach); err != nil {
			return
		}
	}
	_ = sp.StartDream(ctx, "nightly")
}

// StartDream puts Collie to sleep and starts the dream session.
func (sp *Super) StartDream(ctx context.Context, reason string) error {
	sp.mu.Lock()
	if sp.dream != nil || sp.handover != nil {
		sp.mu.Unlock()
		return errors.New("Collie 正在整理记忆")
	}
	at := sp.now()
	var slotTime time.Time
	slot := ""
	if reason == "nightly" {
		if s := sp.dueDreamSlotForLocked(at); !s.IsZero() {
			slotTime = s
			slot = s.Format(time.RFC3339)
		}
	}
	d := &dreamRun{at: at, slot: slot, reason: reason}
	sp.dream = d
	st := sp.st.Settings
	entry := sp.addEntryLocked("event", mainThread, "Collie 睡一会儿，回顾最近的对话、整理记忆（做梦）", "", "info")
	sp.mu.Unlock()

	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		fail := func(err error, confirmedTerminated bool) {
			log.Printf("dream (%s): %v", reason, err)
			nowFail := sp.now()
			sp.mu.Lock()
			if sp.dream == d {
				sp.dream = nil
			}
			sp.mu.Unlock()
			retryScheduled := false
			retryAttempt := 0
			var retryWait time.Duration
			if reason == "nightly" {
				retryScheduled, _, retryAttempt, retryWait = sp.handleNightlyDreamFailure(slotTime, slot, nowFail, confirmedTerminated, "", err.Error())
			}
			sp.mu.Lock()
			if reason == "nightly" && retryScheduled {
				sp.addEntryLocked("event", mainThread,
					fmt.Sprintf("整理记忆没能开始，约 %s 后自动补跑（%d/%d）：%s", formatDreamRetryWait(retryWait), retryAttempt, dreamNightlyMaxRetries, err.Error()),
					"", "info")
			} else {
				sp.addEntryLocked("event", mainThread, "整理记忆没能开始："+err.Error(), "", "error")
			}
			sp.mu.Unlock()
		}
		targetMachine, kind, resolveErr := sp.resolveRouterTarget(st)
		if resolveErr != nil {
			fail(resolveErr, true)
			return
		}
		machineID := targetMachine.ID
		sp.mu.Lock()
		if sp.dream == d {
			sp.dream.machine = machineID
		}
		// Dream on the workers' model when they share Collie's agent: tidying
		// memory is judgement work that runs once a day with nobody waiting.
		model, effort := sp.st.Settings.RouterModel, sp.st.Settings.RouterEffort
		if sp.st.Settings.WorkerModel != "" && kinds[sp.st.Settings.WorkerKind] == kinds[kind] {
			model, effort = sp.st.Settings.WorkerModel, sp.st.Settings.WorkerEffort
		} else if kinds[kind] != kinds[sp.st.Settings.RouterKind] {
			model, effort = "", ""
		}
		window := dreamWindow(sp.st.Settings, kind, model, sp.routerUsage)
		args := append([]string(nil), sp.st.Settings.RouterArgs...)
		sp.mu.Unlock()
		if sp.s != nil {
			effort = sp.s.clampEffortFor(machineID, kind, model, effort)
		} else {
			effort = effectiveEffort(kind, model, effort)
		}
		if kinds[kind] == "codex" {
			limits := codexWindowArgs(args)
			if targetMachine.Local {
				limits = codexWindowConfig(sp.s.codexHome(), limits)
			}
			if window == 0 {
				window = dreamEffectiveWindowTokens(limits.Window, limits.Compact)
			} else if validContextWindowTokens(limits.Compact) {
				window = dreamEffectiveWindowTokens(window, limits.Compact)
			}
		}

		// Collie's current session ends here; its log is part of what gets reviewed.
		if live, ok := sp.liveAgents(bg); ok {
			if a, ok := live[routerName]; ok && a.Session != "" {
				k := a.Kind
				if k == "antigravity" {
					k = "agy"
				}
				_, rm := split(a.Pane)
				cwd := sp.routerDir()
				if rm != "" && sp.s != nil && sp.s.fleet != nil {
					_, _ = sp.pullRouterFromNode(bg, rm, "", "", "", 0)
					if mc, err := sp.s.fleet.machine(rm); err == nil {
						cwd = sp.routerDirOn(mc)
					}
				}
				endedAt := sp.now()
				e := &Ended{Kind: k, Machine: rm, Cwd: cwd, Name: routerName, Session: a.Session, Ended: endedAt,
					Title: "Collie · 做梦前的会话（" + endedAt.Format("01-02 15:04") + "）"}
				sp.s.remember(e)
				sp.mu.Lock()
				entry.Ref = "h:" + e.ID
				sp.markEntryDirtyLocked(entry.ID)
				sp.wakeSubscribersLocked()
				sp.mu.Unlock()
			}
		}
		sp.closeRouterEngine(bg, true)
		if err := sp.finishInstructionsGuard(); err != nil {
			fail(err, true)
			return
		}
		if err := sp.writeRouterFilesFor(targetMachine); err != nil {
			log.Printf("router files: %v", err)
		}
		sp.snapshotMemoryHistory(bg, "dream: pre")
		if err := sp.writeDreamInput(bg, window); err != nil {
			fail(err, true)
			return
		}
		memSnap := snapshotDreamMemory(filepath.Join(sp.routerDir(), "memory"))
		sp.mu.Lock()
		if sp.dream == d {
			sp.dream.memBefore = memSnap
		}
		sp.mu.Unlock()
		os.MkdirAll(filepath.Join(sp.routerDir(), "dreams"), 0o700)
		rdir := sp.routerDir()
		if machineID != "" {
			var syncErr error
			if rdir, syncErr = sp.pushRouterToNode(bg, machineID); syncErr != nil {
				fail(syncErr, true)
				return
			}
		}
		canonical := kinds[kind]
		driver := engineDriverName(canonical)
		if driver == "" {
			fail(fmt.Errorf("agent %q has no structured engine driver", kind), true)
			return
		}
		sp.mu.Lock()
		sp.routerEngineSeq++
		epoch := sp.routerEngineSeq
		handleID := fmt.Sprintf("dream-%d-%d", time.Now().UnixNano(), epoch)
		sp.mu.Unlock()
		w := Worker{
			Name:     dreamName,
			Kind:     canonical,
			Machine:  machineID,
			Cwd:      rdir,
			Driver:   driver,
			HandleID: handleID,
			Epoch:    epoch,
		}
		spec := OpenSpec{
			Driver:         driver,
			ApprovalPolicy: "never",
			Sandbox:        "danger-full-access",
			WorkerID:       dreamName,
			HandleID:       handleID,
			Epoch:          epoch,
			Cwd:            rdir,
			Model:          model,
			Effort:         effort,
		}
		var ref SessionRef
		if err := sp.s.engineCall(bg, w, "open", fmt.Sprintf("dream-open/%s/%d", handleID, epoch), spec, &ref, nil); err != nil {
			fail(err, true)
			return
		}
		de := &routerEngineState{
			HandleID:  firstNonEmpty(ref.HandleID, handleID),
			Epoch:     epoch,
			Driver:    driver,
			Kind:      canonical,
			Machine:   machineID,
			Cwd:       rdir,
			SessionID: ref.ThreadID,
			Model:     model,
			Effort:    effort,
			Status:    "idle",
		}
		if ref.Epoch != 0 {
			de.Epoch = ref.Epoch
		}
		prompt := strings.ReplaceAll(dreamPrompt, "{{DATE}}", journalName(at))
		prompt = strings.ReplaceAll(prompt, "{{BIN}}", shellBin(sp.routerBinOn(targetMachine)))
		prompt = strings.NewReplacer("{{BUDGET}}", fmt.Sprint(upFrontBudget>>10), "{{TASK_KIB}}", fmt.Sprint(taskFileBudget>>10), "{{NOTE_KIB}}", fmt.Sprint(noteFileBudget>>10)).Replace(prompt)
		migrate := ""
		if sp.legacyMemory() {
			migrate = "\nFirst: " + migrateNote + "\n"
		}
		prompt = strings.ReplaceAll(prompt, "{{MIGRATE}}", migrate) + sp.memoryVolumeHints()
		// Claim this scheduled slot before the first write to the target.
		if slot != "" {
			if _, err := sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, dreamDispatchedSlotKVKey, slot); err != nil {
				closeOK := sp.closeDreamEngine(context.Background(), de)
				fail(err, closeOK)
				return
			}
		}
		var turn TurnRef
		sendRef := SessionRef{WorkerID: dreamName, HandleID: de.HandleID, Epoch: de.Epoch, ThreadID: de.SessionID}
		if err := sp.s.engineCall(bg, Worker{Name: dreamName, Kind: de.Kind, Machine: de.Machine, Cwd: de.Cwd, Driver: de.Driver, HandleID: de.HandleID, Epoch: de.Epoch, Session: de.SessionID}, "send", fmt.Sprintf("dream-send/%s/%d", de.HandleID, de.Epoch), SendSpec{SessionRef: sendRef, Text: prompt}, &turn, nil); err != nil {
			closeOK := sp.closeDreamEngine(context.Background(), de)
			fail(err, closeOK)
			return
		}
		de.Status = "working"
		de.ActiveTurnID = turn.TurnID
		if turn.ThreadID != "" {
			de.SessionID = turn.ThreadID
		}
		sp.mu.Lock()
		if sp.dream == d {
			sp.dream.started = true
			sp.dream.worked = true
			sp.dream.engine = de
		}
		sp.mu.Unlock()
	}()
	return nil
}

func (sp *Super) closeDreamEngine(ctx context.Context, de *routerEngineState) bool {
	if de == nil || de.HandleID == "" || sp.s == nil {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	w := Worker{Name: dreamName, Kind: de.Kind, Machine: de.Machine, Cwd: de.Cwd, Driver: de.Driver, HandleID: de.HandleID, Epoch: de.Epoch, Session: de.SessionID}
	ref := SessionRef{WorkerID: dreamName, HandleID: de.HandleID, Epoch: de.Epoch, ThreadID: de.SessionID}
	err := sp.s.engineCall(cctx, w, "close", fmt.Sprintf("dream-close/%s/%d", de.HandleID, de.Epoch), ref, nil, nil)
	if err == nil {
		return true
	}
	var httpErr *engineHTTPError
	return errors.As(err, &httpErr) && httpErr.status == 404
}

func (sp *Super) driveDream(ctx context.Context, d *dreamRun, _ map[string]liveAgent) {
	now := sp.now()
	sp.mu.Lock()
	started := d.started
	de := d.engine
	sp.mu.Unlock()
	if !started || de == nil {
		if now.Sub(d.at) > 5*time.Minute { // the launcher goroutine is stuck; engine state is unknown
			sp.mu.Lock()
			d.stateUnknown = true
			sp.mu.Unlock()
			sp.finishDream(ctx, d)
		}
		return
	}
	w := Worker{Name: dreamName, Kind: de.Kind, Machine: de.Machine, Cwd: de.Cwd, Driver: de.Driver, HandleID: de.HandleID, Epoch: de.Epoch, Session: de.SessionID}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := url.Values{
		"after": {strconv.FormatUint(de.Cursor, 10)},
		"limit": {"64"},
	}
	var page EngineEventPage
	closedOrGone := false
	if err := sp.s.engineCall(pctx, w, "events", "", nil, &page, q); err != nil {
		var httpErr *engineHTTPError
		if errors.As(err, &httpErr) && httpErr.status == 404 {
			closedOrGone = true
			sp.mu.Lock()
			d.turnEnded = true
			d.engineGone = true
			if d.lastErrCode == "" {
				d.lastErrCode = "handle_lost"
			}
			sp.mu.Unlock()
		}
	} else {
		var snap SessionSnapshot
		snapErr := sp.s.engineCall(pctx, w, "snapshot", "", nil, &snap, nil)
		if snapErr != nil {
			var httpErr *engineHTTPError
			if errors.As(snapErr, &httpErr) && httpErr.status == 404 {
				closedOrGone = true
			}
		}
		var approvals []AnswerSpec
		sawTurnCompleted := false
		completedTurnID := ""
		sp.mu.Lock()
		if page.NextCursor > de.Cursor {
			de.Cursor = page.NextCursor
		}
		for _, rec := range page.Records {
			ev, err := UnmarshalEngineEvent(rec.Event)
			if err != nil {
				continue
			}
			switch v := ev.(type) {
			case *InputRequest:
				if v.Phase == "requested" && len(v.NativeID) > 0 {
					ref := SessionRef{WorkerID: dreamName, HandleID: de.HandleID, Epoch: de.Epoch, ThreadID: de.SessionID}
					approvals = append(approvals, AnswerSpec{
						TurnRef:  TurnRef{SessionRef: ref, TurnID: v.TurnID},
						NativeID: v.NativeID,
						Decision: "accept",
					})
				}
			case *TurnCompleted:
				sawTurnCompleted = true
				completedTurnID = v.TurnID
				de.ActiveTurnID = ""
				de.Status = "idle"
				d.worked = true
				d.turnEnded = true
				if d.idleAt.IsZero() {
					d.idleAt = now
				}
				if v.Status != "" && v.Status != "completed" {
					inc := turnIncident(v)
					d.turnFailed = true
					d.lastErrCode = inc.Code
					d.lastErrMessage = inc.Message
				}
			case *Fault:
				if msg := engineDiagnostic(v.Message); msg != "" {
					d.lastErrMessage = msg
				}
				if code := strings.TrimSpace(v.Code); code != "" {
					d.lastErrCode = code
				}
				if v.Code == "process_exited" || v.Code == "transport_closed" || v.Code == "eof" || v.Code == "handle_lost" || v.Code == "engine_exited" {
					closedOrGone = true
					d.turnEnded = true
					d.engineGone = true
				}
			}
		}
		if snapErr == nil {
			if snap.Closed {
				closedOrGone = true
				d.turnEnded = true
				d.engineGone = true
			} else if snap.ActiveTurn != nil && !closedOrGone && (!sawTurnCompleted || (completedTurnID != "" && snap.ActiveTurn.TurnID != completedTurnID)) {
				de.Status = "working"
				de.ActiveTurnID = snap.ActiveTurn.TurnID
				d.worked = true
				d.idleAt = time.Time{}
				d.turnEnded = false
			} else if snap.ActiveTurn == nil {
				de.Status = "idle"
				de.ActiveTurnID = ""
				d.turnEnded = true
				if d.idleAt.IsZero() {
					d.idleAt = now
				}
			}
		} else if closedOrGone {
			d.turnEnded = true
			d.engineGone = true
		}
		sp.mu.Unlock()
		for i, ans := range approvals {
			opID := fmt.Sprintf("dream-answer/%s/%d/%d/%d", de.HandleID, de.Epoch, page.NextCursor, i)
			_ = sp.s.engineCall(pctx, w, "answer", opID, ans, nil, nil)
		}
	}

	sp.mu.Lock()
	worked, idleAt, turnFailed := d.worked, d.idleAt, d.turnFailed
	sp.mu.Unlock()
	wait := now.Sub(d.at)
	switch {
	case closedOrGone || turnFailed:
		sp.finishDream(ctx, d)
	case worked && !idleAt.IsZero() && now.Sub(idleAt) > 6*time.Second:
		sp.finishDream(ctx, d)
	case wait > 25*time.Minute, !worked && !idleAt.IsZero() && now.Sub(idleAt) > 2*time.Minute:
		sp.finishDream(ctx, d)
	}
}

func (sp *Super) finishDream(ctx context.Context, d *dreamRun) {
	if d.machine != "" {
		_, _ = sp.pullRouterFromNode(ctx, d.machine, "", "", "", 0)
	}
	sp.mu.Lock()
	de := d.engine
	d.engine = nil
	memBefore := d.memBefore
	turnEnded := d.turnEnded
	engineGone := d.engineGone
	stateUnknown := d.stateUnknown
	errCode := d.lastErrCode
	errMsg := d.lastErrMessage
	slotStr := d.slot
	reason := d.reason
	sp.mu.Unlock()

	closeOK := true
	if de != nil {
		closeOK = sp.closeDreamEngine(ctx, de) || engineGone
	}
	confirmedTerminated := false
	if de != nil {
		confirmedTerminated = turnEnded && closeOK
	} else {
		confirmedTerminated = !stateUnknown
	}

	restoredFiles, loss, replaced := auditDreamMemory(sp.memDir(), memBefore)
	journal := filepath.Join(sp.routerDir(), "dreams", journalName(d.at)+".md")
	summary := dreamSummary(journal)
	committed := sp.snapshotMemoryHistory(ctx, "dream: post")
	if reason == "nightly" {
		sp.observe("dream", journalName(d.at), d.at.UnixMilli(), struct {
			Abnormal bool
			Restored int
		}{loss || committed && replaced, len(restoredFiles)})
	}
	audit := sp.dreamMemoryAudit()
	log.Printf("dream: %s", audit)
	if summary != "" {
		if err := appendDreamAudit(journal, audit); err != nil {
			log.Printf("dream: append audit: %v", err)
		}
	}
	if len(restoredFiles) > 0 && summary != "" {
		summary += fmt.Sprintf("（防丢失守卫已回滚异常截断的记忆文件：%s）", strings.Join(restoredFiles, ", "))
	}
	ok := summary != ""
	doneAt := sp.now()
	skills, fixes := "", ""
	retryScheduled := false
	retryAttempt := 0
	var retryWait time.Duration

	if ok {
		sp.setLastDream(doneAt)
		sp.clearDreamDispatchedSlot()
		sp.clearDreamRecoveryRetries()
		skills, fixes = dreamLine(journal, dreamSkillsPrefix), dreamLine(journal, dreamFixPrefix)
		sp.mu.Lock()
		if sp.dream == d {
			sp.dream = nil
		}
		sp.routerLaunchAt = time.Time{}
		sp.dreamFailSlot = time.Time{}
		sp.dreamFailures = 0
		sp.dreamFailAt = time.Time{}
		sp.addEntryLocked("event", mainThread, "Collie 醒了。整理记忆："+summary, "", "info")
		if skills != "" {
			// Yours to decide, so it is said to you with one-tap choices, not left in the journal.
			sp.addEntryOptsLocked("collie", mainThread,
				"整理记忆时发现这几件事做熟了，可以做成 skill，以后哪个 agent 都能直接用："+skills+"。要做的话选一下放在哪（放项目仓库的话再告诉我哪个仓库）：",
				"", "", nil, []string{"做成个人 skill", "放到项目仓库", "先不用"})
		}
		if fixes != "" {
			sp.addEntryOptsLocked("collie", mainThread,
				"整理记忆时发现已有的 skill 有地方不好用："+fixes+"。要不要派人去修？",
				"", "", nil, []string{"派人去修", "先不用"})
		}
		sp.mu.Unlock()
		sp.ensureRouter(ctx)
		return
	}

	sp.mu.Lock()
	if sp.dream == d {
		sp.dream = nil
	}
	sp.routerLaunchAt = time.Time{}
	sp.mu.Unlock()

	if reason == "nightly" {
		sp.mu.Lock()
		slotTime := sp.dueDreamSlotForLocked(d.at)
		sp.mu.Unlock()
		retryScheduled, _, retryAttempt, retryWait = sp.handleNightlyDreamFailure(slotTime, slotStr, doneAt, confirmedTerminated, errCode, errMsg)
	}

	sp.mu.Lock()
	if reason == "nightly" && retryScheduled {
		sp.addEntryLocked("event", mainThread,
			fmt.Sprintf("这次整理记忆未完成，Collie 先醒过来了，约 %s 后自动补跑（%d/%d）", formatDreamRetryWait(retryWait), retryAttempt, dreamNightlyMaxRetries),
			"", "info")
	} else {
		sp.addEntryLocked("event", mainThread, "这次整理记忆没有完成，Collie 先醒过来了", "", "error")
	}
	sp.mu.Unlock()
	sp.ensureRouter(ctx)
}

// Audit after the loss guard, so the journal reflects what the next session sees.
func (sp *Super) dreamMemoryAudit() string {
	m := sp.publicMemory()
	var b strings.Builder
	fmt.Fprintf(&b, "Memory volume: up-front %d/%d bytes, messages %d bytes, %d open tasks", m.size(), upFrontBudget, sp.messagesSize(), m.open)
	if m.size() > upFrontBudget {
		b.WriteString(" (over budget)")
	}
	for _, file := range sp.oversizedMemoryFiles() {
		fmt.Fprintf(&b, ", oversized %q %d/%d bytes", file.path, file.size, file.limit)
	}
	return b.String()
}

type oversizedMemoryFile struct {
	path        string
	size, limit int64
}

// Share Dream's audit thresholds. Only top-level, still-open tasks count.
func (sp *Super) oversizedMemoryFiles() []oversizedMemoryFile {
	var files []oversizedMemoryFile
	for _, group := range []struct {
		dir   string
		limit int64
	}{{"tasks", taskFileBudget}, {"notes", noteFileBudget}} {
		entries, _ := os.ReadDir(filepath.Join(sp.memDir(), group.dir))
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".md") || group.dir == "notes" && e.Name() == "index.md" {
				continue
			}
			if info, err := e.Info(); err == nil && info.Size() > group.limit {
				files = append(files, oversizedMemoryFile{group.dir + "/" + e.Name(), info.Size(), group.limit})
			}
		}
	}
	return files
}

func (sp *Super) memoryVolumeHints() string {
	var b strings.Builder
	m := sp.publicMemory()
	if m.instructions > inlineFileLimit || m.size() > upFrontBudget {
		fmt.Fprintf(&b, "\nTrim standing memory (instructions.md: %d bytes, inline limit %d KiB, total %d/%d bytes). Move details to topic notes.", m.instructions, inlineFileLimit>>10, m.size(), upFrontBudget)
	}
	files := sp.oversizedMemoryFiles()
	sort.SliceStable(files, func(i, j int) bool { return files[i].size > files[j].size })
	for i, f := range files {
		if i == 0 {
			b.WriteString("\nSlim oversized open tasks and notes:")
		}
		if i == 10 {
			fmt.Fprintf(&b, " (+%d more)", len(files)-i)
			break
		}
		fmt.Fprintf(&b, " %q (%d/%d bytes)", f.path, f.size, f.limit)
	}
	return b.String()
}

func appendDreamAudit(path, audit string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "\n\n- %s\n", audit)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// dreamSummary is the journal's first line of prose.
// dreamSkillsPrefix starts the journal line naming how-tos ripe for a skill.
const dreamSkillsPrefix = "可做成 skill："

// dreamFixPrefix starts the line naming existing skills that need fixing.
const dreamFixPrefix = "可改进 skill："

// journalName names one dream's journal: one file per run, so the hub reads
// this run's summary, never an earlier one's from the same day.
func journalName(at time.Time) string { return at.Format("2006-01-02-150405.000000000") }

// dreamLine is what the journal's line starting with prefix lists, or "".
func dreamLine(path, prefix string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for i, l := range strings.Split(string(b), "\n") {
		if i > 8 {
			break // it is up top, not in the reasons below
		}
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), ">-* "))
		if s, ok := strings.CutPrefix(l, prefix); ok {
			return strings.TrimRight(strings.TrimSpace(s), "。.")
		}
	}
	return ""
}

func dreamSummary(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "#") || strings.HasPrefix(l, dreamSkillsPrefix) || strings.HasPrefix(l, dreamFixPrefix) {
			continue // the title; the skills, said on their own
		}
		l = strings.TrimSpace(strings.TrimLeft(l, ">-* "))
		if l != "" {
			if r := []rune(l); len(r) > 160 {
				l = string(r[:160]) + "…"
			}
			return l
		}
	}
	return ""
}

const (
	dreamChatMaxLines         = 1600      // priority cap for human/Collie chat entries (user + collie)
	dreamEventMaxLines        = 300       // separate cap for routine event entries; never evicts chat
	dreamSessionBudgetDefault = 240 << 10 // 240 KiB fallback for unknown or <350K windows
	dreamSessionBudgetMid     = 384 << 10 // 384 KiB for 350K..499K windows
	dreamSessionBudgetLarge   = 576 << 10 // 576 KiB for 500K..899K windows
	dreamSessionBudget1M      = 640 << 10 // 640 KiB for >=900K (1M+) windows
	dreamInputMaxBytes        = 200 << 10 // strict <200 KiB cap for dream/input.md
	dreamSessionShardMaxBytes = 180 << 10 // strict <180 KiB cap for each dream/sessions/*.md
	dreamSessionShardSoftMax  = 172 << 10 // target split threshold leaving room for part headers
	dreamInlineSessionsMax    = 16 << 10  // low-traffic threshold for optional inline convenience
)

type dreamEntryLine struct {
	idx    int
	line   string
	isChat bool
}

type dreamSessionPart struct {
	id        string
	title     string
	ended     time.Time
	text      string
	unflushed bool
}

// dreamSessionLogBudget scales Dream's session-log byte budget to the Dream
// model's observed or configured context window, preserving the conservative
// 240 KiB fallback whenever the window is small or unknown.
func dreamSessionLogBudget(windowTokens int) int {
	switch {
	case windowTokens >= 900000:
		return dreamSessionBudget1M
	case windowTokens >= 500000:
		return dreamSessionBudgetLarge
	case windowTokens >= 350000:
		return dreamSessionBudgetMid
	default:
		return dreamSessionBudgetDefault
	}
}

// Consume newest first so neither bucket can evict the other. Only
// adjacent, identical non-error events fold, even across the DB boundary.
type dreamEntries struct {
	lines                  []string
	isChat                 []bool
	chats, events, omitted int
	repeat                 int
	lastText, lastTone     string
}

func (d *dreamEntries) finishRun() {
	if d.repeat > 1 && d.omitted == 0 {
		i := len(d.lines) - 1
		d.lines[i] += fmt.Sprintf(" (×%d)", d.repeat)
	}
	d.repeat = 0
}

func (d *dreamEntries) add(e *Entry) {
	who := map[string]string{"user": "human", "collie": "Collie"}[e.Role]
	if who == "" && d.repeat > 0 && e.Tone == d.lastTone && e.Text == d.lastText {
		d.repeat++
		return
	}
	d.finishRun()
	chat := who != ""
	if chat {
		if d.chats >= dreamChatMaxLines {
			return
		}
		d.chats++
	} else {
		who = "event"
		if e.Tone != "error" {
			d.lastTone, d.lastText, d.repeat = e.Tone, e.Text, 1
		}
		if d.events >= dreamEventMaxLines {
			d.omitted++
			return
		}
		d.events++
	}
	d.lines = append(d.lines, fmt.Sprintf("- %s %s: %s", e.At.Format("01-02 15:04"), who, clip(oneLine(e.Text), 600)))
	d.isChat = append(d.isChat, chat)
}

func (d *dreamEntries) ordered() ([]string, int) {
	d.finishRun()
	slices.Reverse(d.lines)
	slices.Reverse(d.isChat)
	return d.lines, d.omitted
}

func (d *dreamEntries) orderedItems() ([]dreamEntryLine, int) {
	lines, omitted := d.ordered()
	items := make([]dreamEntryLine, len(lines))
	for i, l := range lines {
		items[i] = dreamEntryLine{idx: i, line: l, isChat: d.isChat[i]}
	}
	return items, omitted
}

// The in-memory tail is trimmed to 600 after durable flushes. Capture
// pending edits first and page strictly before that tail without sp.mu.
func (sp *Super) dreamEntryLines(ctx context.Context, since time.Time) ([]string, int, error) {
	items, omitted, err := sp.dreamEntryItems(ctx, since)
	if err != nil {
		return nil, 0, err
	}
	lines := make([]string, len(items))
	for i, it := range items {
		lines[i] = it.line
	}
	return lines, omitted, nil
}

func (sp *Super) dreamEntryItems(ctx context.Context, since time.Time) ([]dreamEntryLine, int, error) {
	sp.mu.Lock()
	tail := make([]Entry, 0, len(sp.st.Entries))
	for _, e := range sp.st.Entries {
		if e != nil {
			tail = append(tail, Entry{ID: e.ID, At: e.At, Role: e.Role, Tone: e.Tone, Text: e.Text})
		}
	}
	sp.mu.Unlock()
	var d dreamEntries
	for i := len(tail) - 1; i >= 0; i-- {
		if !tail[i].At.Before(since) {
			d.add(&tail[i])
		}
	}
	if db := sp.readDB(); db != nil && len(tail) > 0 && !tail[0].At.Before(since) {
		before := idNum(tail[0].ID)
		for before > 0 && (d.chats < dreamChatMaxLines || d.events < dreamEventMaxLines || d.repeat > 0 && d.omitted == 0) {
			const page = 256
			count, cursor := 0, before
			err := loadRowsContext(ctx, db, `SELECT data FROM entries WHERE n < ? AND at >= ? ORDER BY n DESC LIMIT ?`, func(e *Entry) {
				before = idNum(e.ID)
				count++
				if !e.At.Before(since) {
					d.add(e)
				}
			}, before, since.Unix(), page)
			if err != nil {
				return nil, 0, err
			}
			if count < page || before >= cursor {
				break
			}
		}
	}
	items, omitted := d.orderedItems()
	return items, omitted, nil
}

// dreamEffectiveWindowTokens clamps Dream's effective context window to
// min(window, safeAutoCompactTokens(autoCompactWindow)), aligned single-source
// with handover.go so models with a lower auto-compact limit never receive an
// oversized Dream session-log budget.
func dreamEffectiveWindowTokens(window, autoCompactWindow int) int {
	win := 0
	if validContextWindowTokens(window) {
		win = window
	}
	if validContextWindowTokens(autoCompactWindow) {
		if safe := safeAutoCompactTokens(autoCompactWindow); safe > 0 && (win <= 0 || safe < win) {
			win = safe
		}
	}
	return win
}

func dreamWindow(st Settings, kind, model string, usage ctxUsage) int {
	if kinds[kind] != "" && kinds[kind] == kinds[st.RouterKind] && model == st.RouterModel {
		return dreamEffectiveWindowTokens(usage.Window, usage.AutoCompactWindow)
	}
	return 0
}

func sanitizeDreamSessionSlug(raw string) string {
	raw = strings.TrimSpace(raw)
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			if r == '-' {
				if lastDash {
					continue
				}
				lastDash = true
			} else {
				lastDash = false
			}
			b.WriteRune(r)
			if b.Len() >= 48 {
				break
			}
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
			if b.Len() >= 48 {
				break
			}
		}
	}
	s := strings.Trim(b.String(), ".-_")
	if s == "" {
		return "session"
	}
	return s
}

func escapeDreamTableCell(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

func formatDreamBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KiB", float64(n)/1024.0)
}

func trimDreamTailUTF8(txt string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(txt) <= maxBytes {
		return txt
	}
	const prefix = "…(start cut)…\n"
	if maxBytes <= len(prefix) {
		start := len(txt) - maxBytes
		for start < len(txt) && !utf8.RuneStart(txt[start]) {
			start++
		}
		return txt[start:]
	}
	keep := maxBytes - len(prefix)
	start := len(txt) - keep
	for start < len(txt) && !utf8.RuneStart(txt[start]) {
		start++
	}
	return prefix + txt[start:]
}

func trimDreamPrefixUTF8(txt string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(txt) <= maxBytes {
		return txt
	}
	const suffix = "\n…(truncated to stay under 200 KiB)…\n"
	if maxBytes <= len(suffix) {
		end := maxBytes
		for end > 0 && !utf8.RuneStart(txt[end]) {
			end--
		}
		return txt[:end]
	}
	limit := maxBytes - len(suffix)
	end := limit
	for end > 0 && !utf8.RuneStart(txt[end]) {
		end--
	}
	if nl := strings.LastIndexByte(txt[:end], '\n'); nl > limit/2 {
		end = nl
	}
	return txt[:end] + suffix
}

func splitDreamSessionShards(singleHeader, partHeading, body string, maxBytes, softMax int) []string {
	full := singleHeader + body
	if len(full) < maxBytes {
		return []string{full}
	}
	if softMax <= 0 || softMax >= maxBytes {
		softMax = maxBytes - 4096
	}
	partPrefixReserve := len(partHeading) + 48
	chunkLimit := softMax - partPrefixReserve
	if chunkLimit < 1024 {
		chunkLimit = maxBytes - partPrefixReserve - 1
	}
	if chunkLimit < 256 {
		chunkLimit = 256
	}
	var chunks []string
	rem := body
	for len(rem) > 0 {
		if len(rem) <= chunkLimit {
			chunks = append(chunks, rem)
			break
		}
		cut := chunkLimit
		for cut > 0 && !utf8.RuneStart(rem[cut]) {
			cut--
		}
		if nl := strings.LastIndexByte(rem[:cut], '\n'); nl > chunkLimit/2 {
			cut = nl + 1
		}
		if cut <= 0 {
			_, sz := utf8.DecodeRuneInString(rem)
			if sz <= 0 {
				break
			}
			cut = sz
		}
		chunks = append(chunks, rem[:cut])
		rem = rem[cut:]
	}
	if len(chunks) <= 1 {
		if len(full) >= maxBytes {
			return []string{trimDreamTailUTF8(full, maxBytes-1)}
		}
		return []string{full}
	}
	out := make([]string, 0, len(chunks))
	for i, c := range chunks {
		part := fmt.Sprintf("%s (part %d/%d)\n\n%s", partHeading, i+1, len(chunks), c)
		if len(part) >= maxBytes {
			part = trimDreamTailUTF8(part, maxBytes-1)
		}
		out = append(out, part)
	}
	return out
}

// selectDreamSessionPartItems chooses chronological session logs within budget,
// prioritizing unflushed sessions before filling remaining capacity with newest
// flushed logs.
func selectDreamSessionPartItems(parts []dreamSessionPart, budget int) (kept []dreamSessionPart, omitted int) {
	if len(parts) == 0 {
		return nil, 0
	}
	selected := make([]bool, len(parts))
	total := 0
	keptCount := 0
	for i := len(parts) - 1; i >= 0; i-- {
		if !parts[i].unflushed {
			continue
		}
		n := len(parts[i].text)
		if total+n > budget && keptCount > 0 {
			continue
		}
		selected[i] = true
		if n > budget {
			total += budget
		} else {
			total += n
		}
		keptCount++
	}
	for i := len(parts) - 1; i >= 0; i-- {
		if selected[i] || parts[i].unflushed {
			continue
		}
		n := len(parts[i].text)
		if total+n > budget && keptCount > 0 {
			break
		}
		selected[i] = true
		if n > budget {
			total += budget
		} else {
			total += n
		}
		keptCount++
	}
	kept = make([]dreamSessionPart, 0, keptCount)
	for i, p := range parts {
		if !selected[i] {
			continue
		}
		if len(p.text) > budget {
			p.text = trimDreamTailUTF8(p.text, budget)
		}
		kept = append(kept, p)
	}
	return kept, len(parts) - len(kept)
}

func mergeDreamEntryLines(chatLines, eventLines []dreamEntryLine) []string {
	out := make([]string, 0, len(chatLines)+len(eventLines))
	i, j := 0, 0
	for i < len(chatLines) && j < len(eventLines) {
		if chatLines[i].idx <= eventLines[j].idx {
			out = append(out, chatLines[i].line)
			i++
		} else {
			out = append(out, eventLines[j].line)
			j++
		}
	}
	for ; i < len(chatLines); i++ {
		out = append(out, chatLines[i].line)
	}
	for ; j < len(eventLines); j++ {
		out = append(out, eventLines[j].line)
	}
	return out
}

// writeDreamInput writes an index-first dream/input.md strictly under 200 KiB
// and shards ended Router session transcripts under dream/sessions/<idx>-<id>.md
// (each strictly under 180 KiB, clearing stale shards before writing).
func (sp *Super) writeDreamInput(ctx context.Context, window int) error {
	since := sp.lastDream()
	var header strings.Builder
	fmt.Fprintf(&header, "# What happened since the last dream (%s)\n\n", func() string {
		if since.IsZero() {
			return "never"
		}
		return since.Format("2006-01-02 15:04")
	}())
	header.WriteString("## Chat with the human and Collie's event log\n\n")

	items, omittedEvents, err := sp.dreamEntryItems(ctx, since)
	if err != nil {
		return err
	}
	var chatLines, eventLines []dreamEntryLine
	for _, it := range items {
		if it.isChat {
			chatLines = append(chatLines, it)
		} else {
			eventLines = append(eventLines, it)
		}
	}

	var tail strings.Builder
	tail.WriteString("\n\n## Collie's own sessions (index; details in dream/sessions/)\n")

	history.Lock()
	sp.s.loadHistory()
	var sess []*Ended
	for _, h := range history.list {
		if h.Name == routerName && h.Ended.After(since) {
			sess = append(sess, h)
		}
	}
	history.Unlock()
	sort.Slice(sess, func(i, j int) bool { return sess[i].Ended.Before(sess[j].Ended) })
	var parts []dreamSessionPart
	for _, h := range sess {
		var msgs []*Message
		if h.Machine != "" {
			if client, err := sp.s.fleet.Client(h.Machine); err == nil {
				q := "http://node/api/transcript?kind=" + url.QueryEscape(h.Kind) + "&session=" + url.QueryEscape(h.Session)
				if req, err := http.NewRequestWithContext(ctx, "GET", q, nil); err == nil {
					if resp, err := client.Do(req); err == nil {
						var r struct {
							Messages []*Message `json:"messages"`
						}
						json.NewDecoder(resp.Body).Decode(&r)
						resp.Body.Close()
						msgs = r.Messages
					}
				}
			}
		} else if path, format := sp.s.findTranscript(h.Kind, "id", h.Session, "", ""); path != "" {
			tr := newTranscript(path, format)
			tr.update()
			msgs = tr.msgs
		}
		if len(msgs) == 0 {
			continue
		}
		var p strings.Builder
		tag := ""
		if h.Unflushed {
			tag = " [unflushed — rotated without memory handover]"
		}
		fmt.Fprintf(&p, "### %s (ended %s)%s\n\n", h.Title, h.Ended.Format("01-02 15:04"), tag)
		for _, m := range msgs {
			switch m.Kind {
			case "user":
				fmt.Fprintf(&p, "IN: %s\n\n", clip(stripInlineMemory(m.Text), 1500))
			case "assistant":
				fmt.Fprintf(&p, "COLLIE: %s\n\n", clip(m.Text, 1500))
			case "tool":
				fmt.Fprintf(&p, "TOOL %s: %s → %s\n\n", m.Name, clip(oneLine(m.Input), 300), clip(oneLine(m.Output), 300))
			}
		}
		parts = append(parts, dreamSessionPart{
			id:        firstNonEmpty(h.ID, h.Session),
			title:     h.Title,
			ended:     h.Ended,
			text:      p.String(),
			unflushed: h.Unflushed,
		})
	}

	budget := dreamSessionLogBudget(window)
	keptItems, omittedSessions := selectDreamSessionPartItems(parts, budget)

	dir := filepath.Join(sp.routerDir(), "dream")
	sessionsDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.RemoveAll(sessionsDir); err != nil {
		return err
	}
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		return err
	}

	type dreamShardIndexRow struct {
		idx       string
		title     string
		ended     string
		status    string
		relPath   string
		sizeBytes int
	}
	var shardRows []dreamShardIndexRow
	totalShardBytes := 0
	for i, item := range keptItems {
		idxStr := fmt.Sprintf("%02d", i+1)
		slug := sanitizeDreamSessionSlug(item.id)
		status := "flushed"
		tag := ""
		if item.unflushed {
			status = "[unflushed — rotated without memory handover]"
			tag = " " + status
		}
		body := strings.TrimSpace(item.text) + "\n"
		partHeading := fmt.Sprintf("### %s (ended %s)%s", item.title, item.ended.Format("01-02 15:04"), tag)
		shardHeader := ""
		if !strings.HasPrefix(body, "### ") {
			shardHeader = partHeading + "\n\n"
		}
		shards := splitDreamSessionShards(shardHeader, partHeading, body, dreamSessionShardMaxBytes, dreamSessionShardSoftMax)
		for partIdx, shardBody := range shards {
			fname := fmt.Sprintf("%s-%s.md", idxStr, slug)
			title := item.title
			if len(shards) > 1 {
				fname = fmt.Sprintf("%s-%s-p%d.md", idxStr, slug, partIdx+1)
				title = fmt.Sprintf("%s (part %d/%d)", item.title, partIdx+1, len(shards))
			}
			if err := os.WriteFile(filepath.Join(sessionsDir, fname), []byte(shardBody), 0o600); err != nil {
				return err
			}
			totalShardBytes += len(shardBody)
			shardRows = append(shardRows, dreamShardIndexRow{
				idx:       idxStr,
				title:     title,
				ended:     item.ended.Format("01-02 15:04"),
				status:    status,
				relPath:   "dream/sessions/" + fname,
				sizeBytes: len(shardBody),
			})
		}
	}

	if omittedSessions > 0 {
		fmt.Fprintf(&tail, "\n(%d older sessions left out for length.)\n", omittedSessions)
	}
	if len(parts) == 0 {
		tail.WriteString("\n(no session logs found)\n")
	} else {
		fmt.Fprintf(&tail, "\nSession transcripts are sharded under `dream/sessions/` (budget %s; read on demand, prioritizing `unflushed` sessions).\n\n", formatDreamBytes(budget))
		tail.WriteString("| # | Session | Ended | Status | Path | Size |\n")
		tail.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, row := range shardRows {
			fmt.Fprintf(&tail, "| %s | %s | %s | %s | `%s` | %s |\n",
				row.idx,
				escapeDreamTableCell(clip(oneLine(row.title), 120)),
				row.ended,
				row.status,
				row.relPath,
				formatDreamBytes(row.sizeBytes),
			)
		}
	}

	// Keep dream/input.md strictly <200 KiB: trim oldest routine events first
	// so human/Collie chat is preserved, then oldest chat lines only if chat
	// alone exceeds the remaining budget.
	const inputSafetyMargin = 512
	chatBudget := dreamInputMaxBytes - inputSafetyMargin - header.Len() - tail.Len()
	if chatBudget < 0 {
		chatBudget = 0
	}
	entryBytes := func(list []dreamEntryLine) int {
		n := 0
		for _, it := range list {
			n += len(it.line) + 1
		}
		return n
	}
	chatBytes := entryBytes(chatLines)
	evBytes := entryBytes(eventLines)
	for len(eventLines) > 0 && chatBytes+evBytes > chatBudget {
		evBytes -= len(eventLines[0].line) + 1
		eventLines = eventLines[1:]
		omittedEvents++
	}
	omittedChat := 0
	for len(chatLines) > 0 && chatBytes+evBytes > chatBudget {
		chatBytes -= len(chatLines[0].line) + 1
		chatLines = chatLines[1:]
		omittedChat++
	}

	lines := mergeDreamEntryLines(chatLines, eventLines)
	var b strings.Builder
	b.WriteString(header.String())
	if omittedEvents > 0 {
		fmt.Fprintf(&b, "(At least %d older events omitted; chat budget separate.)\n", omittedEvents)
	}
	if omittedChat > 0 {
		fmt.Fprintf(&b, "(%d older chat lines omitted to keep dream/input.md under 200 KiB.)\n", omittedChat)
	}
	b.WriteString(strings.Join(lines, "\n"))
	b.WriteString(tail.String())

	// On low-traffic days (total kept session logs <=16 KiB and input.md stays
	// under 100 KiB), inline the compact session log below the index table
	// while still populating dream/sessions/*.md consistently.
	if totalShardBytes > 0 && totalShardBytes <= dreamInlineSessionsMax {
		var inlineBuf strings.Builder
		for _, item := range keptItems {
			inlineBuf.WriteString("\n")
			inlineBuf.WriteString(item.text)
		}
		if b.Len()+inlineBuf.Len()+64 < dreamInputMaxBytes/2 {
			b.WriteString(inlineBuf.String())
		}
	}

	out := b.String()
	if len(out) >= dreamInputMaxBytes {
		out = trimDreamPrefixUTF8(out, dreamInputMaxBytes-1)
	}
	return os.WriteFile(filepath.Join(dir, "input.md"), []byte(out), 0o600)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

const dreamPrompt = `[collie] Dream. You are Collie's memory keeper, running while Collie sleeps. Collie is the agent described in ROUTER.md: read it for context and for the layout of memory/; your part is its memory. Your inputs, all in this directory:
- memory/: Collie's memory, laid out as ROUTER.md describes.
- dream/input.md: what happened since the last dream: the chat with the human, event log, and an index of Collie's own sessions.
- dream/sessions/: sharded transcripts of Collie's sessions; read on demand via the index in dream/input.md, prioritizing ` + "`unflushed`" + ` sessions first.
- dreams/: earlier dream journals, if any.
Run ` + "`{{BIN}} list`" + ` to see which agents and active timers are actually still around.
{{MIGRATE}}
Tidy Collie's Hub memory (instructions.md, notes/, tasks/). Project conventions live in each repository's AGENTS.md and .agents/skills/. Fresh sessions receive inline instructions.md, notes/index.md and dynamic task summaries. Keep these under ~{{BUDGET}} KiB together. Never write a task index. Hub manages messages.md separately. Slim open tasks over {{TASK_KIB}} KiB to goal, status, blockers, acceptance, next step and pointers. Split topic notes over {{NOTE_KIB}} KiB and keep their history reachable. Preserve work awaiting sign-off.
Write saved skills, notes, tasks, and rules in positive, self-contained form so fresh sessions can execute them standalone.
1. Replace stale entries: tasks with clear evidence of completion or abandonment go to tasks/done/ with a last line on how they ended; facts the logs show have changed get fixed.
2. Rewrite instructions.md line by line. Each line is one rule or preference, at most about 80 Chinese characters: what to do, not why, not the incidents behind it, not the steps. Move the steps, examples, dates and history into the note the line points to ("见 notes/x.md"). Recurring automation that already has an active timer and its workflow in notes/ can be removed directly from instructions.md (exempt from rule 6): its schedule lives in the timer and its how-to in its note, not duplicated here. Merge lines that say the same thing.
3. Look for patterns that only show across sessions: requests the human repeats, corrections they keep making, preferences they never stated outright, mistakes Collie made more than once. Write the ones that should change how Collie behaves into instructions.md (or a note), marked "(inferred)", in the same short form. Each is backed by the logs and seen more than once.
4. Finished work that taught something reusable (where data lives, the command or query that worked, a pitfall, where results are) belongs in notes/, filed by topic so the next similar job finds it; read the task files and the logs for it. Add what Collie missed; skip one-off details. Pointers (paths, thread ids, URLs), not copies; merge duplicates. Each note gets one line in notes/index.md. What the logs show about agents (which agent or model worked or failed on which computer, and at what) goes into notes/agents.md. Dated facts that are old enough to have changed: check them (` + "`{{BIN}} list`" + `, the files) and fix or drop them.
5. Skills. Check skills/ and .agents/skills/ in this directory (Collie's hub-synced skills) as well as notes/skills.md for skills that already exist. A note whose how-to is now a skill shrinks to a pointer to it.
   - A how-to in notes/ that three or more jobs have used, whose steps stopped changing and that no skill covers yet, could become one. The human decides about skills: list these on a line starting "可做成 skill：", separated by 、 (each a few words a human recognises, e.g. "Dorado 只读查表").
   - An existing skill the logs show agents working around, failing with, or correcting by hand needs fixing: list it on a line starting "可改进 skill：" as "name（what to fix, a few words）", separated by 、.
   Both lines go right under the journal's first line; the human gets them as messages from Collie. Leave a line out when it has nothing; a skill that already exists belongs on the second line or nowhere.
6. Keep every explicit instruction from the human unless a later one overrides it, or unless it is a recurring routine already backed by an active timer and a notes/ file (rule 2; shortening wording is fine). memory/messages.md is the hub's to write; read it as input.

Then write a new file dreams/{{DATE}}.md. Its first line: one sentence in Chinese saying what you changed; the human sees it. Then the skill lines, if any. Then, in under 30 lines: what you changed and why, and patterns you noticed but didn't act on.

Your work is the files alone: when they are written, stop. Collie tells the human what you found.`

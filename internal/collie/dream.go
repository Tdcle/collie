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
	"sort"
	"strconv"
	"strings"
	"time"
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
	dreamNightlyMaxRecoveryRetries = 1
)

type dreamRecoveryRetry struct {
	Slot  string `json:"slot"`
	Count int    `json:"count"`
}

type dreamRun struct {
	at        time.Time
	machine   string
	started   bool // the dream session is up and has its prompt
	worked    bool
	idleAt    time.Time
	engine    *routerEngineState
	reason    string
	blockedAt time.Time
	told      bool
	memBefore *dreamMemorySnapshot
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
		if err != nil || d.IsDir() {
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

// guardDreamMemoryLoss compares active memory/*.md files after Dream against
// the pre-Dream snapshot. Any non-empty file that shrank by >40% with
// charBigramDice < 0.6 and whose removed content does not appear in archive
// additions is automatically restored from the snapshot.
func guardDreamMemoryLoss(memDir string, before *dreamMemorySnapshot) []string {
	if before == nil || len(before.active) == 0 || strings.TrimSpace(memDir) == "" {
		return nil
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

	var restored []string
	for _, rel := range keys {
		orig := before.active[rel]
		beforeRunes := len(normalizeForDice(orig))
		if beforeRunes == 0 {
			continue
		}
		after := afterSnap.active[rel]
		afterRunes := len(normalizeForDice(after))
		// Only trigger when a non-empty file loses more than 40% of its runes.
		if afterRunes*100 >= beforeRunes*60 {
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
	return restored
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
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k='last_dream'`).Scan(&raw) == nil {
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
	if sp.db == nil {
		return ""
	}
	var raw string
	_ = sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, dreamDispatchedSlotKVKey).Scan(&raw)
	return strings.TrimSpace(raw)
}

func (sp *Super) clearDreamDispatchedSlot() {
	if sp.db == nil {
		return
	}
	_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=?`, dreamDispatchedSlotKVKey)
}

func (sp *Super) loadDreamRecoveryRetries(slot string) int {
	if sp.db == nil || slot == "" {
		return 0
	}
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, dreamRecoveryRetryKVKey).Scan(&raw) != nil || strings.TrimSpace(raw) == "" {
		return 0
	}
	var rec dreamRecoveryRetry
	if err := json.Unmarshal([]byte(raw), &rec); err != nil || rec.Slot != slot || rec.Count < 0 {
		return 0
	}
	return rec.Count
}

func (sp *Super) saveDreamRecoveryRetries(slot string, count int) {
	if sp.db == nil || slot == "" {
		return
	}
	b, err := json.Marshal(dreamRecoveryRetry{Slot: slot, Count: count})
	if err != nil {
		return
	}
	_, _ = sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, dreamRecoveryRetryKVKey, string(b))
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
// automatic retry before stop-loss advancing last_dream to prevent crash loops.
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
		if retries := sp.loadDreamRecoveryRetries(dispatched); retries < dreamNightlyMaxRecoveryRetries {
			sp.saveDreamRecoveryRetries(dispatched, retries+1)
			log.Printf("dream: recovered interrupted nightly dream for slot %s; allowing automatic retry (%d/%d)",
				dispatched, retries+1, dreamNightlyMaxRecoveryRetries)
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
		exhausted := sp.dreamFailSlot.Equal(t) && sp.dreamFailures >= 3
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

func (sp *Super) recordDreamFailureLocked(at time.Time) {
	slot := sp.dueDreamSlotForLocked(at)
	if !slot.IsZero() {
		if !sp.dreamFailSlot.Equal(slot) {
			sp.dreamFailSlot = slot
			sp.dreamFailures = 0
		}
	}
	sp.dreamFailures++
	sp.dreamFailAt = time.Now()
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
		if sp.dreamFailures >= 3 || time.Since(sp.dreamFailAt) < dreamRetryBackoff(sp.dreamFailures) {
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
	if reason == "manual" {
		sp.dreamFailures = 0
		sp.dreamFailAt = time.Time{}
	}
	sp.dream = &dreamRun{at: sp.now(), reason: reason}
	at := sp.dream.at
	slot := ""
	if reason == "nightly" {
		if s := sp.dueDreamSlotForLocked(at); !s.IsZero() {
			slot = s.Format(time.RFC3339)
		}
	}
	st := sp.st.Settings
	entry := sp.addEntryLocked("event", mainThread, "Collie 睡一会儿，回顾最近的对话、整理记忆（做梦）", "", "info")
	sp.mu.Unlock()

	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		fail := func(err error) {
			log.Printf("dream: %v", err)
			sp.mu.Lock()
			sp.dream = nil
			sp.recordDreamFailureLocked(at)
			sp.addEntryLocked("event", mainThread, "整理记忆没能开始："+err.Error(), "", "error")
			sp.mu.Unlock()
		}
		targetMachine, kind, resolveErr := sp.resolveRouterTarget(st)
		if resolveErr != nil {
			fail(resolveErr)
			return
		}
		machineID := targetMachine.ID
		sp.mu.Lock()
		if sp.dream != nil {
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
		sp.mu.Unlock()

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
				e := &Ended{Kind: k, Machine: rm, Cwd: cwd, Name: routerName, Session: a.Session, Ended: time.Now(),
					Title: "Collie · 做梦前的会话（" + time.Now().Format("01-02 15:04") + "）"}
				sp.s.remember(e)
				sp.mu.Lock()
				entry.Ref = "h:" + e.ID
				sp.changed()
				sp.mu.Unlock()
			}
		}
		sp.closeRouterEngine(bg, true)
		if err := sp.writeRouterFilesFor(targetMachine); err != nil {
			log.Printf("router files: %v", err)
		}
		if err := sp.writeDreamInput(bg); err != nil {
			fail(err)
			return
		}
		memSnap := snapshotDreamMemory(filepath.Join(sp.routerDir(), "memory"))
		sp.mu.Lock()
		if sp.dream != nil {
			sp.dream.memBefore = memSnap
		}
		sp.mu.Unlock()
		os.MkdirAll(filepath.Join(sp.routerDir(), "dreams"), 0o700)
		rdir := sp.routerDir()
		if machineID != "" {
			var syncErr error
			if rdir, syncErr = sp.pushRouterToNode(bg, machineID); syncErr != nil {
				fail(syncErr)
				return
			}
		}
		canonical := kinds[kind]
		driver := engineDriverName(canonical)
		if driver == "" {
			fail(fmt.Errorf("agent %q has no structured engine driver", kind))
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
			fail(err)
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
		prompt = strings.ReplaceAll(prompt, "{{BUDGET}}", fmt.Sprint(upFrontBudget>>10))
		migrate := ""
		if sp.legacyMemory() {
			migrate = "\nFirst: " + migrateNote + "\n"
		}
		prompt = strings.ReplaceAll(prompt, "{{MIGRATE}}", migrate)
		// Claim this scheduled slot before the first write to the target.
		if slot != "" {
			if _, err := sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, dreamDispatchedSlotKVKey, slot); err != nil {
				sp.closeDreamEngine(context.Background(), de)
				fail(err)
				return
			}
		}
		var turn TurnRef
		sendRef := SessionRef{WorkerID: dreamName, HandleID: de.HandleID, Epoch: de.Epoch, ThreadID: de.SessionID}
		if err := sp.s.engineCall(bg, Worker{Name: dreamName, Kind: de.Kind, Machine: de.Machine, Cwd: de.Cwd, Driver: de.Driver, HandleID: de.HandleID, Epoch: de.Epoch, Session: de.SessionID}, "send", fmt.Sprintf("dream-send/%s/%d", de.HandleID, de.Epoch), SendSpec{SessionRef: sendRef, Text: prompt}, &turn, nil); err != nil {
			if slot != "" {
				_, _ = sp.db.Exec(`DELETE FROM kv WHERE k=? AND v=?`, dreamDispatchedSlotKVKey, slot)
			}
			sp.closeDreamEngine(context.Background(), de)
			fail(err)
			return
		}
		de.Status = "working"
		de.ActiveTurnID = turn.TurnID
		if turn.ThreadID != "" {
			de.SessionID = turn.ThreadID
		}
		sp.mu.Lock()
		if sp.dream != nil {
			sp.dream.started = true
			sp.dream.worked = true
			sp.dream.engine = de
		}
		sp.mu.Unlock()
	}()
	return nil
}

func (sp *Super) closeDreamEngine(ctx context.Context, de *routerEngineState) {
	if de == nil || de.HandleID == "" || sp.s == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	w := Worker{Name: dreamName, Kind: de.Kind, Machine: de.Machine, Cwd: de.Cwd, Driver: de.Driver, HandleID: de.HandleID, Epoch: de.Epoch, Session: de.SessionID}
	ref := SessionRef{WorkerID: dreamName, HandleID: de.HandleID, Epoch: de.Epoch, ThreadID: de.SessionID}
	_ = sp.s.engineCall(cctx, w, "close", fmt.Sprintf("dream-close/%s/%d", de.HandleID, de.Epoch), ref, nil, nil)
}

func (sp *Super) driveDream(ctx context.Context, d *dreamRun, _ map[string]liveAgent) {
	sp.mu.Lock()
	started := d.started
	de := d.engine
	sp.mu.Unlock()
	if !started || de == nil {
		if time.Since(d.at) > 5*time.Minute { // the launcher goroutine is stuck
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
		}
	} else {
		var snap SessionSnapshot
		snapErr := sp.s.engineCall(pctx, w, "snapshot", "", nil, &snap, nil)
		var approvals []AnswerSpec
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
				de.ActiveTurnID = ""
				de.Status = "idle"
				d.worked = true
				if d.idleAt.IsZero() {
					d.idleAt = time.Now()
				}
			case *Fault:
				if v.Code == "process_exited" || v.Code == "transport_closed" || v.Code == "eof" {
					closedOrGone = true
				}
			}
		}
		if snapErr == nil {
			if snap.Closed {
				closedOrGone = true
			} else if snap.ActiveTurn != nil {
				de.Status = "working"
				de.ActiveTurnID = snap.ActiveTurn.TurnID
				d.worked = true
				d.idleAt = time.Time{}
			} else {
				de.Status = "idle"
				de.ActiveTurnID = ""
				if d.idleAt.IsZero() {
					d.idleAt = time.Now()
				}
			}
		}
		sp.mu.Unlock()
		for i, ans := range approvals {
			opID := fmt.Sprintf("dream-answer/%s/%d/%d/%d", de.HandleID, de.Epoch, page.NextCursor, i)
			_ = sp.s.engineCall(pctx, w, "answer", opID, ans, nil, nil)
		}
	}

	sp.mu.Lock()
	worked, idleAt := d.worked, d.idleAt
	sp.mu.Unlock()
	wait := time.Since(d.at)
	switch {
	case closedOrGone:
		sp.finishDream(ctx, d)
	case worked && !idleAt.IsZero() && time.Since(idleAt) > 6*time.Second:
		sp.finishDream(ctx, d)
	case wait > 25*time.Minute, !worked && !idleAt.IsZero() && time.Since(idleAt) > 2*time.Minute:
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
	sp.mu.Unlock()
	sp.closeDreamEngine(ctx, de)
	restoredFiles := guardDreamMemoryLoss(filepath.Join(sp.routerDir(), "memory"), memBefore)
	journal := filepath.Join(sp.routerDir(), "dreams", journalName(d.at)+".md")
	summary := dreamSummary(journal)
	if len(restoredFiles) > 0 && summary != "" {
		summary += fmt.Sprintf("（防丢失守卫已回滚异常截断的记忆文件：%s）", strings.Join(restoredFiles, ", "))
	}
	ok := summary != ""
	skills, fixes := "", ""
	if ok {
		if err := sp.archiveDreamChanges(); err != nil {
			log.Printf("dream: project archive: %v", err)
			summary += "（项目归档未完成，见 Hub 日志）"
		}
		sp.setLastDream(sp.now())
		sp.clearDreamDispatchedSlot()
		sp.clearDreamRecoveryRetries()
		skills, fixes = dreamLine(journal, dreamSkillsPrefix), dreamLine(journal, dreamFixPrefix)
	}
	sp.mu.Lock()
	sp.dream = nil
	sp.routerLaunchAt = time.Time{}
	if ok {
		sp.dreamFailures = 0
		sp.dreamFailAt = time.Time{}
	} else {
		sp.recordDreamFailureLocked(d.at)
	}
	if ok {
		sp.addEntryLocked("event", mainThread, "Collie 醒了。整理记忆："+summary, "", "info")
	} else {
		sp.addEntryLocked("event", mainThread, "这次整理记忆没有完成，Collie 先醒过来了", "", "error")
	}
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

// writeDreamInput condenses what happened since the last dream into dream/input.md.
func (sp *Super) writeDreamInput(ctx context.Context) error {
	since := sp.lastDream()
	var b strings.Builder
	fmt.Fprintf(&b, "# What happened since the last dream (%s)\n\n", func() string {
		if since.IsZero() {
			return "never"
		}
		return since.Format("2006-01-02 15:04")
	}())

	b.WriteString("## Chat with the human and Collie's event log\n\n")
	sp.mu.Lock()
	var lines []string
	for _, e := range sp.st.Entries {
		if e.At.Before(since) {
			continue
		}
		who := map[string]string{"user": "human", "collie": "Collie"}[e.Role]
		if who == "" {
			who = "event"
		}
		lines = append(lines, fmt.Sprintf("- %s %s: %s", e.At.Format("01-02 15:04"), who, clip(oneLine(e.Text), 600)))
	}
	sp.mu.Unlock()
	if len(lines) > 500 {
		lines = lines[len(lines)-500:]
	}
	b.WriteString(strings.Join(lines, "\n"))
	b.WriteString("\n\n## Collie's own sessions (its reasoning and the commands it ran)\n")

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
	const budget = 240 << 10
	var parts []string
	for _, h := range sess {
		var msgs []*Message
		if h.Machine != "" {
			if client, err := sp.s.fleet.Client(h.Machine); err == nil {
				q := "http://node/api/transcript?kind=" + h.Kind + "&session=" + h.Session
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
		fmt.Fprintf(&p, "\n### %s (ended %s)\n\n", h.Title, h.Ended.Format("01-02 15:04"))
		for _, m := range msgs {
			switch m.Kind {
			case "user":
				fmt.Fprintf(&p, "IN: %s\n\n", clip(m.Text, 1500))
			case "assistant":
				fmt.Fprintf(&p, "COLLIE: %s\n\n", clip(m.Text, 1500))
			case "tool":
				fmt.Fprintf(&p, "TOOL %s: %s → %s\n\n", m.Name, clip(oneLine(m.Input), 300), clip(oneLine(m.Output), 300))
			}
		}
		parts = append(parts, p.String())
	}
	// Newest sessions matter most: drop the oldest when over budget.
	total := 0
	keep := 0
	for i := len(parts) - 1; i >= 0; i-- {
		if total+len(parts[i]) > budget && keep > 0 {
			break
		}
		total += len(parts[i])
		keep++
	}
	if keep < len(parts) {
		fmt.Fprintf(&b, "\n(%d older sessions left out for length.)\n", len(parts)-keep)
	}
	for _, p := range parts[len(parts)-keep:] {
		if len(p) > budget {
			p = "…(start cut)…\n" + p[len(p)-budget:]
		}
		b.WriteString(p)
	}
	if len(parts) == 0 {
		b.WriteString("\n(no session logs found)\n")
	}
	dir := filepath.Join(sp.routerDir(), "dream")
	os.MkdirAll(dir, 0o700)
	return os.WriteFile(filepath.Join(dir, "input.md"), []byte(b.String()), 0o600)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

const dreamPrompt = `[collie] Dream. You are Collie's memory keeper, running while Collie sleeps. Collie is the agent described in ROUTER.md: read it for context and for the layout of memory/; your part is its memory. Your inputs, all in this directory:
- memory/: Collie's memory, laid out as ROUTER.md describes.
- dream/input.md: what happened since the last dream: the chat with the human and Collie's own session logs.
- dreams/: earlier dream journals, if any.
Run ` + "`{{BIN}} list`" + ` to see which agents and active timers are actually still around.
{{MIGRATE}}
Tidy global memory only. The Hub handles memory/projects/ from committed revisions. Leave its projections and proposals alone. Every session reads the up-front files Collie writes (instructions.md, notes/index.md, open tasks; messages.md is written by the hub and counted separately) before anything else, so each line there has to earn its place: keep them under ~{{BUDGET}} KB together, and smaller is better.
Write saved skills, notes, tasks, and rules in positive, self-contained form so fresh sessions can execute them standalone.
1. Replace stale entries: tasks that are finished, abandoned or whose agents are gone go to tasks/done/ with a last line on how they ended; facts the logs show have changed get fixed.
2. Rewrite instructions.md line by line. Each line is one rule or preference, at most about 80 Chinese characters: what to do, not why, not the incidents behind it, not the steps. Move the steps, examples, dates and history into the note the line points to ("见 notes/x.md"). Recurring automation that already has an active timer and its workflow in notes/ can be removed directly from instructions.md (exempt from rule 6): its schedule lives in the timer and its how-to in its note, not duplicated here. Merge lines that say the same thing.
3. Look for patterns that only show across sessions: requests the human repeats, corrections they keep making, preferences they never stated outright, mistakes Collie made more than once. Write the ones that should change how Collie behaves into instructions.md (or a note), marked "(inferred)", in the same short form. Each is backed by the logs and seen more than once.
4. Finished work that taught something reusable (where data lives, the command or query that worked, a pitfall, where results are) belongs in notes/, filed by topic so the next similar job finds it; read the task files and the logs for it. Add what Collie missed; skip one-off details. Pointers (paths, thread ids, URLs), not copies; merge duplicates. Each note gets one line in notes/index.md. What the logs show about agents (which agent or model worked or failed on which computer, and at what) goes into notes/agents.md. Dated facts that are old enough to have changed: check them (` + "`{{BIN}} list`" + `, the files) and fix or drop them.
5. Skills. Check skills/ and .agents/skills/ in this directory (Collie's hub-synced skills) as well as notes/skills.md for skills that already exist. A note whose how-to is now a skill shrinks to a pointer to it.
   - A how-to in notes/ that three or more jobs have used, whose steps stopped changing and that no skill covers yet, could become one. The human decides about skills: list these on a line starting "可做成 skill：", separated by 、 (each a few words a human recognises, e.g. "Dorado 只读查表").
   - An existing skill the logs show agents working around, failing with, or correcting by hand needs fixing: list it on a line starting "可改进 skill：" as "name（what to fix, a few words）", separated by 、.
   Both lines go right under the journal's first line; the human gets them as messages from Collie. Leave a line out when it has nothing; a skill that already exists belongs on the second line or nowhere.
6. Keep every explicit instruction from the human unless a later one overrides it, or unless it is a recurring routine already backed by an active timer and a notes/ file (rule 2; shortening wording is fine). memory/messages.md is the hub's to write; read it as input.
7. Pitfalls: if today's logs show repeated ` + "`rework`" + ` cycles or explicit human corrections, distill reusable pitfalls and record them via ` + "`{{BIN}} pitfall add [--project-id ID] --scene \"...\" --avoid \"...\" --want \"...\" [--terms \"...\"]`" + ` so future turns recall them automatically.
   Keep each pitfall concise and actionable (one concrete scene, what to avoid, and what to do instead); skip one-off incidents.
   Also audit existing pitfalls (` + "`{{BIN}} pitfall list`" + `): remove stale, overly broad, or high-hit/low-value entries with ` + "`{{BIN}} pitfall rm <id>`" + ` (or replace them with tighter wording).

Then write a new file dreams/{{DATE}}.md. Its first line: one sentence in Chinese saying what you changed; the human sees it. Then the skill lines, if any. Then, in under 30 lines: what you changed and why, and patterns you noticed but didn't act on.

Your work is the files alone: when they are written, stop. Collie tells the human what you found.`

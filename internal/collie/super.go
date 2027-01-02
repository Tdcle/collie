package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Super is Collie's super-agent: one resident Router session (named "collie")
// that talks to the human and dispatches work, plus isolated Worker sessions
// that do it via native structured EngineDrivers. Everything that reaches the
// system is a Trigger in a durable inbox; Collie filters, routes, batches and
// delivers triggers whenever the target session is free.
type Super struct {
	slots                 engineSlots
	engineWake            chan struct{}
	engineViewers         map[string]int // foreground chat SSE subscriptions per handle, protected by mu
	routerPollMu          sync.Mutex
	s                     *Server
	db                    *sql.DB
	roDB                  *sql.DB
	flushTimes            flushHistory
	flushMu               sync.Mutex // serialize state snapshots through commit and publication, before mu
	timerMu               sync.Mutex // scheduler vs synchronous timer edits, before mu
	notebookCache         notebookCache
	ledger                *TaskLedger
	deliveryGate          sync.RWMutex // tick and retry RPCs drain before a controlled restart
	restoredWorkerRetries []string
	recoverySeq           int
	routerRetryPane       string
	spawnMu               sync.Mutex
	gitOperations         map[string]bool // protected by mu, reserved under spawnMu
	requestMu             sync.Mutex
	instructions          instructionsGuard
	messagesMu            sync.Mutex // serialize snapshot capture and publication
	chatMu                sync.Mutex // serialize receipt lookup through durable publication
	snapshotRev           atomic.Uint64
	notebookRev           atomic.Uint64
	offlineWakeMu         sync.Mutex
	offlineWakeTimers     map[string]*time.Timer
	offlineDrainLocks     sync.Map // machineID -> *sync.Mutex
	offlineQueueDebounce  time.Duration
	watchTickMu           sync.Mutex
	watchLastTick         time.Time
	bin                   string
	dir                   string // ~/.config/collie

	mu            sync.Mutex
	st            *State
	flushing      *stateDelta // visible to notebook readers until commit
	dirty         bool
	dirtyFull     bool
	dirtyTriggers map[string]bool
	dirtyEntries  map[string]bool
	dirtyWorkers  map[string]bool
	dirtyThreads  map[string]bool
	dirtyTimers   map[string]bool
	dirtyKV       map[string]bool
	deletedTimers []string
	subs          map[chan struct{}]bool

	routerLaunching       bool
	routerActiveMachine   string             // machine ID hosting the active Router ("", "hub", or node ID)
	routerEngine          *routerEngineState // active structured EngineDriver session for the Router
	routerBusy            routerBusyClock    // observed turns and handovers, for result latency only
	routerEngineSeq       uint64             // monotonic op/epoch sequence for routerEngine
	rereadTrig            *Trigger           // the pending "re-read ROUTER.md", if any
	routerLaunchAt        time.Time
	routerLaunchFailures  int
	routerLaunchBackoff   []time.Duration // optional test override for launch backoff (3s/10s/30s)
	routerWake            chan struct{}   // wakes Run loop immediately when Router finishes a turn with queued triggers
	routerLowPrioDebounce time.Duration   // optional test override for idle low-priority coalesce window (default 2s; <0 disables)
	routerCoalesceUntil   time.Time       // active low-priority coalesce deadline while router is idle
	routerCoalesceTimer   *time.Timer     // one-shot timer firing at routerCoalesceUntil
	routerCoalesceGen     uint64          // monotonic token guarding scheduled coalesce timers
	routerFresh           bool
	routerAskedAt         time.Time       // last delivery to the router not yet followed by a reply or check
	routerAskedChat       bool            // true when the active router turn includes a human chat message
	routerRetries         int             // turns in a row that ended on a retryable error
	routerRetryGen        uint64          // monotonic token guarding scheduled router retry timers
	routerRetryTimer      *time.Timer     // pending automatic retry timer for the router
	routerRetrying        bool            // true while waiting on a silent automatic router retry
	routerRetryWasChat    bool            // whether the failed turn being retried was a human chat turn
	routerRetryNextAt     time.Time       // scheduled fire time of the active router retry timer
	routerRetryWaits      []time.Duration // optional test override for router API retry waits
	routerQuickRetryWaits []time.Duration // optional test override for router quick-retry waits
	routerUsage           ctxUsage
	routerTurns           int  // delivered turns in the current Router session
	routerTurnKnown       bool // true when routerTurns is exact (fresh or restored with Turns > 0)
	// The model and effort the running router was launched with (unknown after a hub restart).
	routerRun           *[2]string
	routerStep          string // live semantic step while Router is working ("正在查看设备列表…")
	routerStepAt        time.Time
	routerPlan          []PlanStep       // live structured plan steps for the active Router turn
	routerTurnStartedAt int64            // unix ms when the active Router turn started
	routerDelivering    []*Trigger       // visible during the Router prompt RPC
	lastRouter          []*Trigger       // triggers delivered in the latest Router batch (re-queued if Router exits before replying)
	routerBlocked       []*Trigger       // triggers from an error-terminated Router turn preserved for manual RestartRouter
	handover            *handover        // reserved native handover turn
	dream               *dreamRun        // set while Collie sleeps and a dream session tidies its memory
	dreamFailSlot       time.Time        // scheduled dream slot of the latest failed nightly attempt
	dreamFailAt         time.Time        // when the latest dream attempt failed
	dreamFailures       int              // consecutive failures for dreamFailSlot
	nowFn               func() time.Time // optional test clock override
	snapshotHistoryFn   func(context.Context, string) bool
	transcripts         map[string]*transcript
	noAgent             map[string]time.Time          // worker → since when its pane has had no agent in it
	workerAskedAt       map[string]time.Time          // worker → when its latest prompt was delivered
	workerGenSeq        uint64                        // monotonic worker generation counter
	workerStops         map[string]*workerStopAttempt // worker → in-flight Stop awaiting close confirmation
	nextRetainedCheck   time.Time                     // throttle Git and node calls for previously retained worktrees
	workerRetryWaits    []time.Duration               // optional test override for worker API error retry backoff
	workerRetryGen      map[string]uint64             // worker → monotonic retry generation token
	workerRetryTimers   map[string]*time.Timer        // worker → active backoff retry timer
	gc                  workerGCState                 // managed-worker lossless hibernation GC state
	notifyBuf           []notice
	notifyAt            time.Time
	seenAt              time.Time // when a page of Collie was last open in front of you
	seenURL             string    // where that page was, for the link in a notification
	paneWatch           map[string]string
	panePrimed          map[string]bool
	extWatch            map[string]extWatchSnap
	extPrimed           map[string]bool
	extSentAt           map[string]time.Time
	seededSkillNodes    map[string]bool
	sessionScanAt       time.Time
	quotaAlertAt        time.Time
}

type extWatchSnap struct {
	status  string
	updated time.Time
}

const (
	routerName  = "collie"
	routerLabel = "collie · router"
)
const mainThread = "chat:main"

func newSuper(s *Server, dir string) (*Super, error) {
	bin, _ := os.Executable()
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	bin = stableBin(bin, dir)
	sp := &Super{
		s: s, dir: dir, bin: bin,
		subs:          map[chan struct{}]bool{},
		transcripts:   map[string]*transcript{},
		noAgent:       map[string]time.Time{},
		workerAskedAt: map[string]time.Time{},
		workerStops:   map[string]*workerStopAttempt{},
		gc:            workerGCState{startedAt: time.Now()},
		paneWatch:     map[string]string{},
		panePrimed:    map[string]bool{},
		extWatch:      map[string]extWatchSnap{},
		extPrimed:     map[string]bool{},
		extSentAt:     map[string]time.Time{},
	}
	dbPath := filepath.Join(dir, "herd.db") // ~/.collie/collie.db belongs to another app
	db, err := openDB(dbPath)
	if err != nil {
		return nil, err
	}
	roDB, err := openReadOnlyDB(dbPath, db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	sp.db = db
	sp.roDB = roDB
	// A restarted Hub cannot prove ownership of the old native turn or its successor.
	if _, err = db.Exec("DELETE FROM kv WHERE k=?", handoffKey); err != nil {
		_ = sp.closeDB()
		return nil, err
	}
	sp.ledger = NewTaskLedger(db)
	sp.ledger.onArtifactWrite = sp.bumpNotebookRev
	sp.ledger.SetReadDB(roDB)
	if sp.st, err = loadState(db, s.home); err != nil {
		_ = sp.closeDB()
		return nil, err
	}
	sp.mu.Lock()
	if sp.pruneOffOneShotTimersLocked() > 0 {
		if err := sp.saveLocked(); err != nil {
			log.Printf("prune off one-shot timers: %v", err)
		}
	}
	sp.mu.Unlock()
	if err := sp.restoreDeliveries(); err != nil {
		_ = sp.closeDB()
		return nil, err
	}
	if err := sp.restoreInstructionsGuard(); err != nil {
		_ = sp.closeDB()
		return nil, err
	}
	if err := sp.scanMissingBindings(); err != nil {
		_ = sp.closeDB()
		return nil, err
	}
	sp.recoverInterruptedDream()
	return sp, nil
}

func (sp *Super) readDB() *sql.DB {
	if sp == nil {
		return nil
	}
	if sp.roDB != nil {
		return sp.roDB
	}
	return sp.db
}

func (sp *Super) closeDB() error {
	if sp == nil {
		return nil
	}
	if sp.s != nil {
		sp.s.closeEvalStorage()
	}
	var err1, err2 error
	if sp.roDB != nil && sp.roDB != sp.db {
		err1 = sp.roDB.Close()
	}
	if sp.db != nil {
		err2 = sp.db.Close()
	}
	if err1 != nil {
		return err1
	}
	return err2
}

// ---------------------------------------------------------------- state plumbing

func (sp *Super) bumpNotebookRev() {
	if sp != nil {
		sp.notebookRev.Add(1)
	}
}

func (sp *Super) wakeSubscribers() {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.wakeSubscribersLocked()
}

// changed explicitly requests a full save. Prefer granular marks for edits
// and wakeSubscribers for external metadata changes. Caller holds mu.
func (sp *Super) changed() {
	sp.dirty = true
	sp.dirtyFull = true
	sp.wakeSubscribersLocked()
}

func (sp *Super) markTriggerDirtyLocked(id string) {
	if id == "" {
		return
	}
	if sp.dirtyTriggers == nil {
		sp.dirtyTriggers = map[string]bool{}
	}
	sp.dirtyTriggers[id] = true
	sp.snapshotRev.Add(1)
	sp.dirty = true
}

func (sp *Super) markEntryDirtyLocked(id string) {
	if id == "" {
		return
	}
	if sp.dirtyEntries == nil {
		sp.dirtyEntries = map[string]bool{}
	}
	sp.dirtyEntries[id] = true
	sp.snapshotRev.Add(1)
	sp.dirty = true
}

func (sp *Super) markWorkerDirtyLocked(name string) {
	if name == "" {
		return
	}
	if sp.dirtyWorkers == nil {
		sp.dirtyWorkers = map[string]bool{}
	}
	sp.dirtyWorkers[name] = true
	sp.snapshotRev.Add(1)
	sp.dirty = true
}

func (sp *Super) markThreadDirtyLocked(id string) {
	if id == "" {
		return
	}
	if sp.dirtyThreads == nil {
		sp.dirtyThreads = map[string]bool{}
	}
	sp.dirtyThreads[id] = true
	sp.snapshotRev.Add(1)
	sp.dirty = true
}

func (sp *Super) markTimerDirtyLocked(id string) {
	if id == "" {
		return
	}
	if sp.dirtyTimers == nil {
		sp.dirtyTimers = map[string]bool{}
	}
	sp.dirtyTimers[id] = true
	sp.snapshotRev.Add(1)
	sp.dirty = true
}

func (sp *Super) markKVDirtyLocked(keys ...string) {
	if len(keys) == 0 {
		return
	}
	if sp.dirtyKV == nil {
		sp.dirtyKV = map[string]bool{}
	}
	for _, k := range keys {
		if k != "" {
			sp.dirtyKV[k] = true
		}
	}
	sp.snapshotRev.Add(1)
	sp.dirty = true
}

func (sp *Super) buildDeltaLocked() *stateDelta {
	return &stateDelta{
		full:          sp.dirtyFull,
		triggers:      sp.dirtyTriggers,
		entries:       sp.dirtyEntries,
		workers:       sp.dirtyWorkers,
		threads:       sp.dirtyThreads,
		timers:        sp.dirtyTimers,
		kv:            sp.dirtyKV,
		deletedTimers: sp.deletedTimers,
	}
}

func (sp *Super) clearDirtyLocked() {
	sp.dirty = false
	sp.dirtyFull = false
	sp.dirtyTriggers = nil
	sp.dirtyEntries = nil
	sp.dirtyWorkers = nil
	sp.dirtyThreads = nil
	sp.dirtyTimers = nil
	sp.dirtyKV = nil
	sp.deletedTimers = nil
}

func (sp *Super) wakeSubscribersLocked() {
	sp.snapshotRev.Add(1)
	for ch := range sp.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (sp *Super) wakeRouterTriggersLocked() {
	if sp == nil || sp.routerWake == nil || sp.st == nil {
		return
	}
	for _, t := range sp.st.Triggers {
		if t.Status == "queued" && (len(t.Targets) == 0 || contains(t.Targets, routerName)) {
			select {
			case sp.routerWake <- struct{}{}:
			default:
			}
			return
		}
	}
}

func (sp *Super) noteRouterStep(step string) {
	if sp == nil || step == "" {
		return
	}
	sp.mu.Lock()
	if sp.routerStep != step {
		sp.routerStep = step
		sp.routerStepAt = time.Now()
		sp.wakeSubscribersLocked()
	} else {
		sp.routerStepAt = time.Now()
	}
	sp.mu.Unlock()
}

// describeSessionTarget resolves a human-friendly title, agent kind, computer
// display name, and UI link ref ("x:..." / "p:..." / worker name) for a worker,
// thread, pane session (`w9:p1@wlc`), or external session (`cx-...@dv4gh6w2pm`).
func (sp *Super) describeSessionTarget(id string) (title, kind, machineName, refKey string) {
	if sp == nil || id == "" {
		return "", "", "", ""
	}
	if id == mainThread || strings.HasPrefix(id, "chat:") {
		return "主对话记录", "", "", ""
	}
	machineDisplay := func(mid string) string {
		if sp.s == nil || sp.s.fleet == nil {
			return mid
		}
		for _, m := range sp.s.allMachines() {
			if m.ID == mid || (mid == "" && m.Local) {
				if m.Name != "" {
					return m.Name
				}
				if m.Local {
					return "Hub"
				}
			}
		}
		return mid
	}
	sp.mu.Lock()
	if w := sp.st.Workers[id]; w != nil {
		t, k, mn := w.Name, w.Kind, machineDisplay(w.Machine)
		sp.mu.Unlock()
		return t, k, mn, w.Name
	}
	var paneKind string
	if strings.Contains(id, ":") {
		for _, w := range sp.st.Workers {
			if w != nil && w.PaneID == id {
				paneKind = w.Kind
				break
			}
		}
	}
	sp.mu.Unlock()
	if sp.s == nil {
		return "", "", "", ""
	}
	metaSnap := sp.s.sessionMetaSnapshot()
	findMeta := func(k, m, sess, fb string) *SessionMeta {
		if ck := canonicalSessionKey(k, m, sess); ck != "" {
			if sm := metaSnap[ck]; sm != nil {
				return sm
			}
		}
		if fb != "" {
			return metaSnap[fb]
		}
		return nil
	}
	if externalTarget(id) {
		_, mid := split(id)
		mName := machineDisplay(mid)
		if sp.s.fleet != nil {
			for _, e := range sp.s.collectAllExternal(false) {
				if e.ID == id {
					lbl := strings.TrimSpace(e.Title)
					if sm := findMeta(e.Kind, e.Machine, e.Session, "x:"+e.ID); sm != nil && strings.TrimSpace(sm.Title) != "" {
						lbl = strings.TrimSpace(sm.Title)
					}
					return clip(lbl, 42), e.Kind, machineDisplay(e.Machine), "x:" + id
				}
			}
		}
		if sm := metaSnap["x:"+id]; sm != nil && strings.TrimSpace(sm.Title) != "" {
			return clip(strings.TrimSpace(sm.Title), 42), "", mName, "x:" + id
		}
		return "", "", mName, "x:" + id
	}
	if strings.Contains(id, ":") {
		_, mid := split(id)
		mName := machineDisplay(mid)
		if sm := metaSnap["p:"+id]; sm != nil && strings.TrimSpace(sm.Title) != "" {
			return clip(strings.TrimSpace(sm.Title), 42), paneKind, mName, "p:" + id
		}
		return "", paneKind, mName, "p:" + id
	}
	return "", "", "", ""
}

func (sp *Super) friendlyTargetName(id string) string {
	title, _, mName, _ := sp.describeSessionTarget(id)
	if title == "主对话记录" {
		return title
	}
	if title != "" {
		if mName != "" {
			return "「" + title + "」（" + mName + "）"
		}
		return "「" + title + "」"
	}
	return id
}

func (sp *Super) recordSidebarDispatch(id, text, thread string) {
	if sp == nil {
		return
	}
	title, kind, mName, refKey := sp.describeSessionTarget(id)
	targetDisp := id
	if title != "" {
		targetDisp = "「" + title + "」"
	}
	meta := ""
	if kind != "" && mName != "" {
		meta = "（" + kind + " @ " + mName + "）"
	} else if mName != "" {
		meta = "（@ " + mName + "）"
	}
	if refKey == "" {
		if strings.Contains(id, ":") {
			refKey = "p:" + id
		} else {
			refKey = "x:" + id
		}
	}
	sp.mu.Lock()
	e := sp.addEntryLocked("event", firstNonEmpty(thread, mainThread), fmt.Sprintf("续派至 %s%s：%s", targetDisp, meta, clip(oneLine(text), 120)), refKey, "spawn")
	if e.Kind == "" {
		if k := normalizeEntryAgentKind(kind); k != "" {
			e.Kind = k
		}
	}
	sp.mu.Unlock()
}

func (sp *Super) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	sp.mu.Lock()
	sp.subs[ch] = true
	sp.mu.Unlock()
	return ch, func() { sp.mu.Lock(); delete(sp.subs, ch); sp.mu.Unlock() }
}

func (sp *Super) addEntryLocked(role, thread, text, ref, tone string) *Entry {
	return sp.addEntryFullLocked(role, thread, text, ref, tone, nil, nil, false)
}

func (sp *Super) addEntryReLocked(role, thread, text, ref, tone string, re *Quote) *Entry {
	return sp.addEntryFullLocked(role, thread, text, ref, tone, re, nil, false)
}

func (sp *Super) addEntryOptsLocked(role, thread, text, ref, tone string, re *Quote, opts []string) *Entry {
	return sp.addEntryFullLocked(role, thread, text, ref, tone, re, opts, false)
}

func (sp *Super) addEntryFullLocked(role, thread, text, ref, tone string, re *Quote, opts []string, check bool) *Entry {
	if len(opts) > 0 {
		check = false
	}
	if role == "user" && sp.routerEngine != nil {
		sp.routerEngine.idleSince = time.Time{}
	}
	e := &Entry{ID: sp.st.nextID("e"), Role: role, Thread: thread, Text: text, At: time.Now(), Ref: ref, Tone: tone, Re: re, Options: opts, Check: check}
	if role == "event" {
		e.Kind = sp.eventEntryKindLocked(e)
	}
	if normalizeThreadID(thread) == mainThread {
		if worker := sp.st.Workers[notebookEntryWorker(e)]; worker != nil {
			e.Machine = firstNonEmpty(worker.Machine, "hub")
		} else if role == "collie" {
			e.Machine = firstNonEmpty(sp.routerActiveMachine, firstNonEmpty(sp.st.Settings.RouterMachine, "hub"))
		}
	}
	sp.st.Entries = append(sp.st.Entries, e)
	if role == "collie" || tone == "blocked" || tone == "error" {
		sp.queueNotifyEntryLocked(e.ID, role, text, tone, re, check, opts...)
	}
	sp.markEntryDirtyLocked(e.ID)
	sp.markKVDirtyLocked("seq")
	sp.wakeSubscribersLocked()
	return e
}

const maxReplyOptions = 6

func cleanOptions(raw []string) []string {
	var out []string
	for _, s := range raw {
		s = oneLine(s)
		if s == "" || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
		if len(out) >= maxReplyOptions {
			break
		}
	}
	return out
}

// Reply posts Collie's message to a conversation thread, with optional quote,
// quick-reply buttons, or a --check review mark, and returns any soft warning.
func (sp *Super) Reply(thread, text, reID string, options []string, check bool) (*Entry, string) {
	return sp.ReplyWithInterim(thread, text, reID, options, check, false)
}

func (sp *Super) ReplyWithInterim(thread, text, reID string, options []string, check, interim bool) (*Entry, string) {
	return sp.replyWithQuote(thread, text, reID, "", options, check, interim)
}

const (
	replyInterimSoftMaxRunes     = 200
	replyFinalSoftMaxRunes       = 1200
	defaultRouterLowPrioDebounce = 2 * time.Second
)

// visibleReplyRunes counts runes visible outside closed <details>...</details>
// blocks while still counting any <summary>...</summary> label inside them.
// Unclosed <details> tags are counted in full.
func visibleReplyRunes(text string) int {
	low := strings.ToLower(text)
	if !strings.Contains(low, "<details") {
		return utf8.RuneCountInString(text)
	}
	isTagBoundary := func(s string, pos int) bool {
		if pos >= len(s) {
			return false
		}
		c := s[pos]
		return c == '>' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/'
	}
	findTagEnd := func(s string, start int) int {
		idx := strings.IndexByte(s[start:], '>')
		if idx < 0 {
			return -1
		}
		return start + idx + 1
	}
	findOpenTag := func(s string, from int, name string) (start, end int) {
		prefix := "<" + name
		for pos := from; pos < len(s); {
			rel := strings.Index(s[pos:], prefix)
			if rel < 0 {
				return -1, -1
			}
			i := pos + rel
			if isTagBoundary(s, i+len(prefix)) {
				if e := findTagEnd(s, i+len(prefix)); e >= 0 {
					return i, e
				}
				return -1, -1
			}
			pos = i + len(prefix)
		}
		return -1, -1
	}
	findCloseTag := func(s string, from int, name string) (start, end int) {
		prefix := "</" + name
		for pos := from; pos < len(s); {
			rel := strings.Index(s[pos:], prefix)
			if rel < 0 {
				return -1, -1
			}
			i := pos + rel
			if isTagBoundary(s, i+len(prefix)) {
				if e := findTagEnd(s, i+len(prefix)); e >= 0 {
					return i, e
				}
				return -1, -1
			}
			pos = i + len(prefix)
		}
		return -1, -1
	}

	var count int
	pos := 0
	for pos < len(text) {
		openStart, openEnd := findOpenTag(low, pos, "details")
		if openStart < 0 {
			count += utf8.RuneCountInString(text[pos:])
			break
		}
		// Find matching closing </details>, tracking nested <details>.
		depth := 1
		scan := openEnd
		closeStart, closeEnd := -1, -1
		for scan < len(low) && depth > 0 {
			ns, ne := findOpenTag(low, scan, "details")
			cs, ce := findCloseTag(low, scan, "details")
			if cs < 0 {
				break
			}
			if ns >= 0 && ns < cs {
				depth++
				scan = ne
			} else {
				depth--
				if depth == 0 {
					closeStart, closeEnd = cs, ce
				}
				scan = ce
			}
		}
		if closeStart < 0 {
			// Unclosed <details>: count everything remaining as visible.
			count += utf8.RuneCountInString(text[pos:])
			break
		}
		count += utf8.RuneCountInString(text[pos:openStart])
		// Preserve visible <summary>...</summary> text inside the closed fold.
		innerLow := low[openEnd:closeStart]
		innerOrig := text[openEnd:closeStart]
		if ss, se := findOpenTag(innerLow, 0, "summary"); ss >= 0 {
			if cs, _ := findCloseTag(innerLow, se, "summary"); cs >= 0 {
				count += utf8.RuneCountInString(innerOrig[se:cs])
			}
		}
		pos = closeEnd
	}
	return count
}

func (sp *Super) replyWithQuote(thread, text, reID, excerpt string, options []string, check, interim bool) (*Entry, string) {
	text = strings.TrimSpace(text)
	if thread == "" {
		thread = mainThread
	}
	opts := cleanOptions(options)
	sp.mu.Lock()
	re, knownInternal := sp.resolveReplyQuoteLocked(reID)
	if re != nil && re.Entry != "" {
		if re.Worker == "" {
			re.Worker = sp.historicalWorkerLocked(sp.historyEntryLocked(re.Entry), thread)
		}
		re.selectExcerpt(excerpt)
	}
	e := sp.addEntryFullLocked("collie", thread, text, "", "", re, opts, check && len(opts) == 0)
	if interim && len(opts) == 0 && !e.Check {
		e.Interim = true
	}
	if len(e.Options) > 0 {
		sp.supersedeDuplicatesOnWriteLocked(e)
	}
	sp.routerStep = ""
	sp.routerRetries = 0
	sp.routerBlocked = nil
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
	var warns []string
	if strings.TrimSpace(reID) != "" && re == nil && !knownInternal {
		warns = append(warns, "--re "+reID+" is not an event or message I know; the reply went out without it")
	}
	if e.Interim {
		runes := utf8.RuneCountInString(text)
		if runes > replyInterimSoftMaxRunes {
			warns = append(warns, fmt.Sprintf("interim reply is %d runes (>%d); keep --interim acks to 1–2 sentences (sent untruncated)", runes, replyInterimSoftMaxRunes))
		}
	} else {
		runes := visibleReplyRunes(text)
		if runes > replyFinalSoftMaxRunes {
			warns = append(warns, fmt.Sprintf("reply is %d runes (>%d); consider leading with the takeaway and folding details into <details> or file paths (sent untruncated)", runes, replyFinalSoftMaxRunes))
		}
	}
	return e, strings.Join(warns, "; ")
}

func (sp *Super) threadLocked(id string) *Thread {
	th := sp.st.Threads[id]
	if th == nil {
		th = &Thread{ID: id, Subscribers: []string{}, Triggers: []string{}}
		sp.st.Threads[id] = th
	}
	return th
}

// Ingest puts one trigger in the inbox after the fast-path policy check.
// It returns the trigger (nil when it was a duplicate).
func (sp *Super) Ingest(source, thread, from, text, key, target, ref string) *Trigger {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.ingestLocked(source, thread, from, text, key, target, ref)
}

func (sp *Super) hasTriggerKeyLocked(key string) bool {
	if key == "" {
		return false
	}
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		if sp.st.Triggers[i].Key == key {
			return true
		}
	}
	if rdb := sp.readDB(); rdb != nil {
		var exists int
		if err := rdb.QueryRow(`SELECT 1 FROM triggers WHERE key=? LIMIT 1`, key).Scan(&exists); err == nil {
			return true
		}
	}
	return false
}

func (sp *Super) ingestLocked(source, thread, from, text, key, target, ref string) *Trigger {
	if sp.hasTriggerKeyLocked(key) {
		return nil
	}
	if thread == "" {
		thread = mainThread
	}
	if source == "chat" && sp.routerEngine != nil {
		sp.routerEngine.idleSince = time.Time{}
	}
	pol := sp.st.policyFor(source)
	action := pol.Action
	if len(pol.Allow) > 0 && !contains(pol.Allow, from) {
		action = "ignore"
	}
	t := &Trigger{
		ID: sp.st.nextID("t"), Source: source, Thread: thread, From: from, Text: text,
		At: time.Now(), Action: action, Status: "queued", Key: key, Ref: ref,
	}
	if action == "ignore" {
		t.Status = "ignored"
	} else if action == "observe" {
		t.Status = "observed"
	} else if target != "" {
		t.Targets = []string{target}
	}
	if t.Status == "queued" {
		sp.wakeEngineLocked(target)
		if (len(t.Targets) == 0 || contains(t.Targets, routerName)) && routerTriggerPriority(t) < routerTriggerPrioLow && !sp.routerCoalesceUntil.IsZero() {
			sp.cancelRouterCoalesceLocked()
			sp.wakeRouterTriggersLocked()
		}
	}
	sp.st.Triggers = append(sp.st.Triggers, t)
	th := sp.threadLocked(thread)
	th.LastAt = t.At
	th.Triggers = append(th.Triggers, t.ID)
	sp.markTriggerDirtyLocked(t.ID)
	sp.markThreadDirtyLocked(th.ID)
	sp.markKVDirtyLocked("seq")
	sp.wakeSubscribersLocked()
	return t
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- run loop

func (sp *Super) Run(ctx context.Context) {
	inventoryDone := make(chan struct{})
	go func() { defer close(inventoryDone); sp.runMemoryInventory(ctx) }()
	defer func() { <-inventoryDone }()
	if sp.s.receipts != nil {
		done := make(chan struct{})
		go func() { defer close(done); sp.runSidebarWatches(ctx) }()
		defer func() { <-done }()
	}
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router files: %v", err)
	}
	wake := make(chan struct{}, 1)
	routerWake := make(chan struct{}, 1)
	sp.mu.Lock()
	sp.engineWake = wake
	sp.routerWake = routerWake
	sp.mu.Unlock()
	defer func() {
		sp.mu.Lock()
		sp.cancelRouterCoalesceLocked()
		sp.mu.Unlock()
	}()
	drained := make(chan struct{})
	go func() { defer close(drained); sp.runEnginePolls(ctx, wake) }()
	routerDrained := make(chan struct{})
	go func() { defer close(routerDrained); sp.runRouterPolls(ctx) }()
	// Capture only restart tasks that were already persisted when this Hub
	// entered its initialized run state. Tasks registered later belong to the
	// next Hub restart.
	restartIDs := sp.pendingRestartTimerIDs()
	if len(restartIDs) > 0 {
		time.AfterFunc(2*time.Second, func() {
			if ctx.Err() == nil {
				sp.fireRestartTimers(restartIDs)
			}
		})
	}
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	save := time.NewTicker(2 * time.Second)
	defer save.Stop()
	for {
		select {
		case <-ctx.Done():
			<-drained
			<-routerDrained
			sp.flush()
			return
		case <-save.C:
			sp.flush()
			sp.sendNotifications()
		case <-routerWake:
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("super wake tick panic: %v", r)
					}
				}()
				turn, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				sp.tick(turn)
			}()
		case <-tick.C:
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("super tick panic: %v", r)
					}
				}()
				// A graceful shutdown drains a submitted RPC through its receipt.
				turn, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				defer cancel()
				sp.tick(turn)
			}()
		}
	}
}

func (sp *Super) pendingRestartTimerIDs() []string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var ids []string
	for _, t := range sp.st.Timers {
		if t.Enabled && strings.TrimSpace(t.Spec) == "on-restart" {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// fireRestartTimers consumes captured startup tasks and creates their queued
// triggers in the same SQLite transaction. Re-running this method is safe:
// consumed timer IDs are no longer present.
func (sp *Super) fireRestartTimers(ids []string) {
	if len(ids) == 0 {
		return
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	sp.timerMu.Lock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	kept := sp.st.Timers[:0]
	fired := false
	for _, t := range sp.st.Timers {
		if wanted[t.ID] && t.Enabled && strings.TrimSpace(t.Spec) == "on-restart" {
			sp.ingestLocked("timer", t.Thread, t.ID, t.Text, "", t.Target, t.ID)
			sp.deletedTimers = append(sp.deletedTimers, t.ID)
			fired = true
			continue
		}
		kept = append(kept, t)
	}
	sp.timerMu.Unlock()
	if !fired {
		return
	}
	sp.st.Timers = kept
	sp.wakeSubscribersLocked()
	if err := sp.saveLocked(); err != nil {
		log.Printf("consume restart timers: %v", err)
	}
}

// pruneOffOneShotTimersLocked removes any disabled (off) non-recurring timers
// from memory and queues them for SQLite deletion.
func (sp *Super) pruneOffOneShotTimersLocked() int {
	if sp.st == nil || len(sp.st.Timers) == 0 {
		return 0
	}
	kept := sp.st.Timers[:0]
	removed := 0
	for _, t := range sp.st.Timers {
		if !t.Enabled && !t.isRecurring() {
			sp.deletedTimers = append(sp.deletedTimers, t.ID)
			removed++
			continue
		}
		kept = append(kept, t)
	}
	if removed > 0 {
		sp.st.Timers = kept
		sp.dirty = true
	}
	return removed
}

// collectDueTimersLocked queues all expired scheduled timers. Run calls it on
// its 1.5-second scheduler tick, including for second-level one-shots.
// Non-recurring one-shot timers that become disabled after firing (and any
// historically disabled one-shots) are automatically deleted.
func (sp *Super) collectDueTimersLocked(now time.Time) {
	kept := sp.st.Timers[:0]
	for _, t := range sp.st.Timers {
		if !t.Enabled && !t.isRecurring() {
			sp.deletedTimers = append(sp.deletedTimers, t.ID)
			sp.dirty = true
			continue
		}
		if t.Enabled && strings.TrimSpace(t.Spec) != "on-restart" && !t.NextRun.After(now) {
			at := now
			t.LastRun = &at
			t.advance(now)
			sp.ingestLocked("timer", t.Thread, t.ID, t.Text, "", t.Target, t.ID)
			if !t.Enabled && !t.isRecurring() {
				sp.deletedTimers = append(sp.deletedTimers, t.ID)
				sp.dirty = true
				continue
			}
			sp.markTimerDirtyLocked(t.ID)
		}
		kept = append(kept, t)
	}
	sp.st.Timers = kept
}

type liveAgent struct {
	Pane    string
	Status  string
	Ready   bool
	Kind    string
	Session string
	Title   string
}

var uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

func sessionID(kind, value string) string {
	if kind != "path" {
		return value
	}
	ids := uuidRe.FindAllString(baseOfPath(value), -1)
	if len(ids) == 0 {
		return ""
	}
	return ids[len(ids)-1]
}

func (sp *Super) liveAgents(ctx context.Context) (map[string]liveAgent, bool) {
	snap, ok := sp.liveSnapshot(ctx)
	return snap.live, ok
}

type agentSnapshot struct {
	live     map[string]liveAgent
	present  map[string]bool // corroborated, but without a session or launch binding for delivery
	answered map[string]bool
}

func (sp *Super) liveSnapshot(ctx context.Context) (agentSnapshot, bool) {
	if sp.s == nil {
		return agentSnapshot{}, false
	}
	sp.mu.Lock()
	engineOn := sp.routerEngineEnabledLocked()
	hasEngine := sp.hasRouterEngineLocked()
	if !engineOn && !hasEngine {
		sp.mu.Unlock()
		return agentSnapshot{}, false
	}
	snap := agentSnapshot{
		live:     map[string]liveAgent{},
		present:  map[string]bool{},
		answered: map[string]bool{},
	}
	if hasEngine {
		re := sp.routerEngine
		if engineOn && re.Machine == routerMachineID(sp.st.Settings) && re.Kind == kinds[sp.st.Settings.RouterKind] {
			snap.live[routerName] = re.liveView()
			snap.answered[re.Machine] = true
		}
	} else if engineOn {
		if sp.routerEngineTargetAvailableLocked() {
			snap.answered[routerMachineID(sp.st.Settings)] = true
		}
	}
	sp.mu.Unlock()
	return snap, true
}

// A worker waiting for its brief has no task progress yet. The separate live
// agent snapshot still carries the raw readiness needed to deliver that brief.
func (w *Worker) observedStatus(raw string) string {
	if w.FirstTurn == "queued" && raw != "blocked" && raw != "failed" {
		return "waiting"
	}
	if w.FirstTurn == "delivered" && (raw == "idle" || raw == "done") {
		return "waiting"
	}
	return raw
}

// Connectivity is known independently of agent discovery, even on a relay-only Hub.
func (sp *Super) reconcileWorkerConnections() {
	if sp.s == nil || sp.s.fleet == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, w := range sp.st.Workers {
		machine := workerMachineID(w)
		if machine == "" || w.Ended || w.Stopped || w.Hibernating {
			continue
		}
		_, err := sp.s.fleet.machine(machine)
		offline := err != nil
		if offline == w.MachineOffline {
			continue
		}
		w.MachineOffline = offline
		sp.markWorkerDirtyLocked(w.Name)
		sp.wakeSubscribersLocked()
		if !offline {
			continue
		}
		switch w.Status {
		case "starting", "waiting", "working", "retrying", "blocked":
		default:
			if sp.workerAskedAt[w.Name].IsZero() && w.FirstTurn != "queued" && w.FirstTurn != "delivered" {
				continue
			}
		}
		message := fmt.Sprintf("%s 所在电脑 %s 已离线，任务进度无法确认。重连后会继续核对原任务。", w.Name, machine)
		sp.addEntryLocked("event", w.Thread, message, w.Name, "error")
		sp.ingestLocked("system", w.Thread, w.Name, message, "", routerName, w.Name)
	}
}

func (sp *Super) tick(parent context.Context) {
	sp.deliveryGate.RLock()
	defer sp.deliveryGate.RUnlock()
	if parent.Err() != nil {
		return
	}
	sp.resumeDeliveryRetries()
	sp.expireOfflineQueue(time.Now())
	sp.reconcileWorkerConnections()
	sp.pollEngines(parent)
	sp.mu.Lock()
	fastRouter := sp.engineWake != nil && sp.routerWorkingLocked()
	sp.mu.Unlock()
	if !fastRouter {
		sp.pollRouterEngine(parent)
	}
	sp.sweepEndedWorktrees()
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	snap, ok := sp.liveSnapshot(ctx)
	if !ok {
		return
	}
	now := time.Now()
	live := snap.live

	if err := sp.ackNonActionableOutbox(); err != nil {
		log.Printf("task outbox ack: %v", err)
	}
	sp.timerMu.Lock()
	sp.mu.Lock()
	routerLaunching := sp.routerLaunching
	// 1. Timers → triggers.
	sp.collectDueTimersLocked(now)
	sp.timerMu.Unlock()
	ignoredWakes, outboxErr := sp.projectOutboxOnlyLocked()
	if outboxErr != nil {
		log.Printf("task outbox: %v", outboxErr)
	}
	// 3. Route queued triggers to sessions: subscribed workers first (fast path), router otherwise.
	deliveries := sp.routeQueuedTriggersLocked()
	var crashedGuard uint64
	if ra, hasR := live[routerName]; hasR {
		_, rm := split(ra.Pane)
		if sp.routerActiveMachine == "" {
			sp.routerActiveMachine = rm
		}
	} else if snap.answered[routerMachineID(sp.st.Settings)] && !sp.routerAskedAt.IsZero() && len(sp.lastRouter) > 0 && sp.handover == nil && sp.dream == nil {
		// The Router process exited back to a shell or lost its pane before
		// answering the latest batch of triggers! Re-queue any batch triggers
		// when Collie hasn't replied since routerAskedAt, so user messages and
		// fired timer triggers are never lost to an unsubmitted draft.
		replied := false
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			e := sp.st.Entries[i]
			if e.At.Before(sp.routerAskedAt) {
				break
			}
			if e.Role == "collie" {
				replied = true
				break
			}
		}
		if !replied {
			requeued := 0
			for _, t := range sp.lastRouter {
				if t != nil && t.OutboxID == "" && t.Status == "delivered" {
					t.Status = "queued"
					if sp.st.trigger(t.ID) == nil {
						sp.st.Triggers = append(sp.st.Triggers, t)
					}
					if !contains(t.Targets, routerName) {
						t.Targets = append(t.Targets, routerName)
					}
					if _, exists := deliveries[routerName]; !exists || !slices.Contains(deliveries[routerName], t) {
						deliveries[routerName] = append(deliveries[routerName], t)
					}
					sp.markTriggerDirtyLocked(t.ID)
					requeued++
				}
			}
			if requeued > 0 {
				sp.wakeSubscribersLocked()
			}
		}
		crashedGuard = sp.instructions.gen.Load()
		sp.routerAskedAt = time.Time{}
		sp.lastRouter = nil
		sp.routerBlocked = nil
	}
	sp.mu.Unlock()
	if len(ignoredWakes) > 0 {
		if err := sp.recordWake(ignoredWakes, "ignored"); err != nil {
			log.Printf("task outbox ignore: %v", err)
		}
	}
	if crashedGuard != 0 {
		sp.verifyInstructionsGuard(crashedGuard, true)
	}

	// Settle the previous native turn before deliver can replace its receipt.
	// Sample usage once before dispatch, including the transcript fallback
	// when the driver did not return usage. Background work stays queued.
	routerHasHuman := len(fromHuman(deliveries[routerName])) > 0
	checkedHandover := false
	if a, ok := live[routerName]; ok && (a.Status == "done" || a.Status == "idle") {
		sp.routerSettled(ctx, a.Pane)
		if !routerLaunching && !sp.handingOver() && !sp.dreaming() && len(deliveries[routerName]) > 0 {
			sp.checkHandoverBeforeDelivery(ctx, live, routerHasHuman, true)
			checkedHandover = true
		}
	}

	// 4. Deliver batches to free sessions (deliver human router messages first so
	// slow remote worker RPCs never add latency ahead of chat:main replies).
	targets := make([]string, 0, len(deliveries))
	for target := range deliveries {
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool {
		if routerHasHuman {
			if targets[i] == routerName {
				return true
			}
			if targets[j] == routerName {
				return false
			}
		}
		return targets[i] < targets[j]
	})
	if len(deliveries[routerName]) == 0 {
		sp.mu.Lock()
		sp.cancelRouterCoalesceLocked()
		sp.mu.Unlock()
	}
	for _, target := range targets {
		sp.mu.Lock()
		wk := sp.st.Workers[target]
		engine := wk != nil && structuredDriver(wk.Driver)
		sp.mu.Unlock()
		if engine {
			continue
		}
		list := sp.recoveryBatch(deliveries[target])
		if target == routerName {
			if routerLaunching || sp.handingOver() || sp.dreaming() {
				sp.mu.Lock()
				sp.cancelRouterCoalesceLocked()
				sp.mu.Unlock()
				continue
			}
			if a, alive := live[routerName]; alive {
				sp.mu.Lock()
				preempt := sp.shouldPreemptForHardHandoverLocked(a, sp.routerUsage) || (sp.routerRetrying && !routerHasHuman)
				sp.mu.Unlock()
				if preempt {
					sp.mu.Lock()
					sp.cancelRouterCoalesceLocked()
					sp.mu.Unlock()
					continue
				}
			}
		}
		a, alive := live[target]
		if !alive || target != routerName {
			if target == routerName {
				sp.mu.Lock()
				sp.cancelRouterCoalesceLocked()
				sp.mu.Unlock()
				if slices.ContainsFunc(list, func(t *Trigger) bool { return t.OutboxID != "" }) && len(sp.pendingWakes(list)) == 0 {
					continue
				}
				sp.mu.Lock()
				answered := snap.answered[routerMachineID(sp.st.Settings)]
				sp.mu.Unlock()
				if answered {
					sp.ensureRouter(ctx)
				}
			} else if !snap.present[target] {
				sp.rerouteToRouter(target, list, snap.answered)
			}
			continue
		}
		if a.Kind == "" {
			continue
		}
		if a.Status == "blocked" || a.Status == "starting" || a.Status == "working" || (!a.Ready && a.Status == "unknown") {
			if target == routerName {
				sp.mu.Lock()
				sp.cancelRouterCoalesceLocked()
				sp.mu.Unlock()
			}
			continue
		}
		if target == routerName {
			sp.mu.Lock()
			held := sp.holdRouterLowPrioLocked(list, sp.now())
			sp.mu.Unlock()
			if held {
				continue
			}
		}
		sp.deliver(ctx, target, a.Pane, list, a.Session)
	}

	if !checkedHandover {
		sp.checkHandover(ctx, live, routerHasHuman)
	}
	sp.checkDream(ctx, live, len(deliveries[routerName]) > 0)

	// 5. Standalone session notifications & low-quota alerts.
	sp.watchStandaloneSessions(ctx)
	sp.checkQuotaAlerts(ctx)
}

func fromHuman(list []*Trigger) []*Trigger {
	var out []*Trigger
	for _, t := range list {
		if t.Source == "chat" {
			out = append(out, t)
		}
	}
	return out
}

const (
	routerTriggerPrioHumanMain  = 0
	routerTriggerPrioHumanOther = 1
	routerTriggerPrioNormal     = 2
	routerTriggerPrioLow        = 3

	routerLowPrioDeferMaxAge = 3 * time.Minute
	maxDeliverBatchSize      = 20
)

func isWorkerTurnFinishedTrigger(t *Trigger) bool {
	if t == nil || t.Source != "worker" {
		return false
	}
	if t.From != "" && strings.HasPrefix(t.Text, "worker "+t.From+" finished a turn.") {
		return true
	}
	return strings.HasPrefix(t.Text, "worker ") && strings.Contains(firstLine(t.Text), " finished a turn.")
}

func isRouterBatchLowPrioOnly(list []*Trigger) bool {
	if len(list) == 0 {
		return false
	}
	for _, t := range list {
		if t == nil {
			continue
		}
		if routerTriggerPriority(t) < routerTriggerPrioLow {
			return false
		}
	}
	return true
}

func (sp *Super) lowPrioDebounceWindow() time.Duration {
	if sp.routerLowPrioDebounce < 0 {
		return 0
	}
	if sp.routerLowPrioDebounce > 0 {
		return sp.routerLowPrioDebounce
	}
	return defaultRouterLowPrioDebounce
}

func (sp *Super) cancelRouterCoalesceLocked() {
	sp.routerCoalesceGen++
	if sp.routerCoalesceTimer != nil {
		sp.routerCoalesceTimer.Stop()
		sp.routerCoalesceTimer = nil
	}
	sp.routerCoalesceUntil = time.Time{}
}

// holdRouterLowPrioLocked holds low-priority-only router batches for 2 seconds
// while the router is idle so bursts coalesce into one turn. Any urgent event
// immediately cancels the wait and delivers the whole batch with zero delay.
func (sp *Super) holdRouterLowPrioLocked(list []*Trigger, now time.Time) bool {
	if !isRouterBatchLowPrioOnly(list) {
		sp.cancelRouterCoalesceLocked()
		return false
	}
	win := sp.lowPrioDebounceWindow()
	if win <= 0 {
		sp.cancelRouterCoalesceLocked()
		return false
	}
	if !sp.routerCoalesceUntil.IsZero() {
		if !now.Before(sp.routerCoalesceUntil) {
			sp.cancelRouterCoalesceLocked()
			return false
		}
		return true
	}
	sp.routerCoalesceGen++
	gen := sp.routerCoalesceGen
	sp.routerCoalesceUntil = now.Add(win)
	if sp.routerCoalesceTimer != nil {
		sp.routerCoalesceTimer.Stop()
	}
	sp.routerCoalesceTimer = time.AfterFunc(win, func() {
		sp.mu.Lock()
		if sp.routerCoalesceGen != gen {
			sp.mu.Unlock()
			return
		}
		sp.routerCoalesceTimer = nil
		sp.wakeRouterTriggersLocked()
		sp.mu.Unlock()
	})
	return true
}

func routerTriggerPriority(t *Trigger) int {
	if t == nil {
		return routerTriggerPrioLow
	}
	if t.Source == "chat" {
		if t.Thread == "" || t.Thread == mainThread {
			return routerTriggerPrioHumanMain
		}
		return routerTriggerPrioHumanOther
	}
	if t.Action == "candidate" || t.Source == "timer" || isWorkerTurnFinishedTrigger(t) {
		return routerTriggerPrioLow
	}
	return routerTriggerPrioNormal
}

// routerBatchForDelivery orders queued router triggers by priority (human chat:main
// first, then other human chat, then urgent/actionable events such as worker reports,
// BLOCKED, exits and system notices, and finally low-priority background pings) before
// applying the batch size cap. When human chat is present, fresh low-priority pings
// stay queued for the next turn so short human replies never wait behind noisy pings,
// while aged pings (>= routerLowPrioDeferMaxAge) are promoted after human messages to
// guarantee zero starvation.
func routerBatchForDelivery(list []*Trigger, now time.Time, maxBatch int) []*Trigger {
	if len(list) == 0 {
		return nil
	}
	hasHuman := len(fromHuman(list)) > 0
	out := make([]*Trigger, 0, len(list))
	for _, t := range list {
		if t == nil {
			continue
		}
		if hasHuman && routerTriggerPriority(t) == routerTriggerPrioLow && (t.At.IsZero() || now.Sub(t.At) < routerLowPrioDeferMaxAge) {
			continue
		}
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := routerTriggerPriority(out[i]), routerTriggerPriority(out[j])
		if pi != pj {
			return pi < pj
		}
		return out[i].At.Before(out[j].At)
	})
	if maxBatch > 0 && len(out) > maxBatch {
		out = out[:maxBatch]
	}
	return out
}

func (sp *Super) rerouteToRouter(target string, list []*Trigger, answered map[string]bool) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w := sp.st.Workers[target]
	if sp.workerStoppingLocked(w) {
		return
	}
	if w != nil && !w.Ended && (w.LaunchPending || w.Status == "starting" || time.Since(w.CreatedAt) < 2*time.Minute ||
		w.missedSnapshots > 0 || !answered[workerMachineID(w)]) {
		return
	}
	changed := false
	for _, t := range list {
		if t.Status != "queued" || !contains(t.Targets, target) {
			continue
		}
		if workerUnreachableForQueueLocked(w) {
			if sp.discardWorkerTriggerTargetLocked(t, target) {
				changed = true
			}
			continue
		}
		if t.AttemptID != "" || t.Source == "system" && t.From == routerName && len(t.Targets) == 1 && t.Targets[0] == target {
			t.Status = "ignored"
			sp.markTriggerDirtyLocked(t.ID)
			changed = true
			continue
		}
		t.Targets = replace(t.Targets, target, routerName)
		sp.markTriggerDirtyLocked(t.ID)
		changed = true
	}
	if changed {
		sp.wakeSubscribersLocked()
	}
}

func replace(list []string, from, to string) []string {
	out := []string{}
	for _, x := range list {
		if x == from {
			x = to
		}
		if !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// deliver submits pending triggers for one session as a single prompt.
func (sp *Super) deliver(ctx context.Context, target, pane string, list []*Trigger, nativeSession ...string) {
	sp.deliverBound(ctx, target, pane, list, nil, nativeSession...)
}

func (sp *Super) deliverBound(ctx context.Context, target, pane string, list []*Trigger, expected *Worker, nativeSession ...string) {
	if slices.ContainsFunc(list, func(t *Trigger) bool { return t.OutboxID != "" }) {
		// Serialize the pending check with request transitions only. Worker
		// slots and the router's durable wake claim protect the send itself.
		sp.requestMu.Lock()
		list = sp.pendingWakes(list)
		sp.requestMu.Unlock()
	}
	if target == routerName {
		list = routerBatchForDelivery(list, time.Now(), maxDeliverBatchSize)
		// A lost wake receipt must never replay a human instruction in the same batch.
		if len(list) > 0 {
			wake := list[0].OutboxID != ""
			list = slices.DeleteFunc(list, func(t *Trigger) bool { return (t.OutboxID != "") != wake })
		}
	} else {
		list = append([]*Trigger(nil), list...)
		sortWorkerTriggers(list)
	}
	if len(list) == 0 {
		return
	}
	sp.mu.Lock()
	if target == routerName {
		sp.cancelRouterCoalesceLocked()
	}
	fresh := target == routerName && sp.routerFresh
	var meter routerMeter
	if target == routerName {
		meter = sp.snapshotRouterMeterLocked(fresh)
	}
	var firstBrief bool
	var contextWorker Worker
	if expected != nil {
		cur := sp.st.Workers[target]
		if cur == nil || cur.Stopped || cur.Ended || cur.AttemptID != expected.AttemptID || cur.engineRef() != expected.engineRef() {
			sp.mu.Unlock()
			return
		}
	}
	if w := sp.st.Workers[target]; w != nil {
		contextWorker = *w
		firstBrief = w.FirstTurn == "queued"
		// A fast completion can commit before the native send receipt reaches the Hub.
		if structuredDriver(w.Driver) && list[0].Key == "brief/"+w.AttemptID {
			firstBrief = true
		}
	}
	sp.mu.Unlock()
	if contextWorker.DeliveryPending && firstBrief {
		return
	}
	if firstBrief {
		// A follow-up can arrive while the agent is still starting. Its
		// initial instructions must head the first delivered batch.
		i := slices.IndexFunc(list, func(t *Trigger) bool {
			if structuredDriver(contextWorker.Driver) {
				return t.Key == "brief/"+contextWorker.AttemptID
			}
			return t.Source == "system" && firstLine(t.Text) == contextWorker.briefHeader()
		})
		if i < 0 {
			return
		}
		brief := list[i]
		copy(list[1:i+1], list[:i])
		list[0] = brief
		if contextWorker.AttemptID != "" {
			list = list[:1]
		}
	}
	// A targeted revision is a stand-alone instruction with its own evidence.
	if i := slices.IndexFunc(list, func(t *Trigger) bool { return strings.HasPrefix(t.Key, "rework/") }); i >= 0 {
		if i == 0 {
			if list[0].AttemptID != contextWorker.AttemptID || pane != contextWorker.PaneID || contextWorker.Ended || contextWorker.Stopped {
				return
			}
			list = list[:1]
		} else {
			list = list[:i]
		}
	}
	if len(list) > maxDeliverBatchSize {
		list = list[:maxDeliverBatchSize]
	}

	var b strings.Builder
	if target == routerName {
		// A busy native engine will reject delivery. Keep its guard armed
		// until it really settles, even if a human is already queued.
		sp.mu.Lock()
		re := sp.routerEngine
		busy := re != nil && (re.Sending || re.Status == "working" || re.ActiveTurnID != "")
		guardGen := sp.instructions.gen.Load()
		sp.mu.Unlock()
		// Reconcile before inline memory or node sync can propagate an edit.
		if busy || sp.verifyInstructionsGuard(guardGen, true) != nil {
			return
		}
		_, machine := split(pane)
		var messages string
		if fresh || machine != "" {
			messages = sp.writeMessages()
		}
		if fresh {
			b.WriteString(sp.sessionStart(messages))
			b.WriteString("\n")
		}
		if sp.s != nil {
			meter.Quotas = sp.s.cachedOnlineQuotasSummary()
		}
		b.WriteString(formatRouterEventBatch(list, meter))
		if machine != "" {
			_, _ = sp.pushRouterToNode(ctx, machine)
		}
		b.WriteString("\nReply via `collie reply` (`--interim` for 1–2 sentence progress acks; keep replies concise, lead with the takeaway).")
	} else if structuredDriver(contextWorker.Driver) {
		// Deliver clean, untruncated instructions to native workers without internal `#tXXX` trigger headers.
		b.WriteString(formatWorkerTriggerBatch(list))
	} else {
		// Deliver clean, untruncated instructions to workers without internal `#tXXX` trigger headers!
		for i, t := range list {
			if i > 0 {
				b.WriteString("\n\n---\n\n")
			}
			text := strings.TrimSpace(t.Text)
			if t.Source != "system" && !strings.HasPrefix(text, "You are worker ") {
				b.WriteString("[Collie 补充指令]\n")
			}
			b.WriteString(text)
		}
	}

	firstAttempt := firstBrief && contextWorker.AttemptID != ""
	isRework := contextWorker.ReworkMode != "" && firstBrief || (len(list) > 0 && strings.HasPrefix(list[0].Key, "rework/"))
	if target != routerName && firstBrief && !isRework && contextWorker.Role != "" && contextWorker.RoleNote != "" {
		b.WriteString(roleConstraintContext(contextWorker.Role, contextWorker.RoleNote, b.String()))
	}
	if target == routerName {
		sp.mu.Lock()
		sp.routerDelivering = list
		sp.mu.Unlock()
		defer func() {
			sp.mu.Lock()
			sp.routerDelivering = nil
			sp.mu.Unlock()
		}()
	}
	routerWake := target == routerName && slices.ContainsFunc(list, func(t *Trigger) bool { return t.OutboxID != "" })
	var err error
	if structuredDriver(contextWorker.Driver) {
		triggerIDs := make([]string, 0, len(list))
		for _, t := range list {
			triggerIDs = append(triggerIDs, t.ID)
		}
		opID := ""
		if contextWorker.AttemptID != "" {
			if firstAttempt {
				opID = "brief/" + contextWorker.AttemptID
			} else {
				opID = "worker/" + contextWorker.AttemptID + "/" + strings.Join(triggerIDs, ",")
			}
		}
		err = sp.engineSend(ctx, contextWorker, opID, triggerIDs, b.String(), firstAttempt)
	} else if target == routerName {
		err = sp.sendRouterEngine(ctx, b.String(), list, routerWake)
	} else {
		return
	}
	if err != nil && errors.Is(err, errRouterEngineBusy) {
		return
	}
	if err != nil {
		log.Printf("deliver to %s: %v", target, err)
		var rejection *engineHTTPError
		if structuredDriver(contextWorker.Driver) && errors.As(err, &rejection) && rejection.status >= 400 && rejection.status < 500 {
			// This durable operation was rejected. Replaying its ID can only
			// return the same result, so surface it and release the queue.
			sp.mu.Lock()
			var owner Worker
			var refSnap workerRef
			hasOwner := false
			if cur := sp.st.Workers[target]; cur != nil && cur.AttemptID == contextWorker.AttemptID && cur.engineRef() == contextWorker.engineRef() && !cur.Ended && !cur.Stopped {
				owner = *cur
				refSnap = sp.workerRefLocked(cur)
				hasOwner = true
			}
			sp.mu.Unlock()

			var failSnap engineFailureSnap
			if hasOwner {
				var e error
				failSnap, e = sp.failEngineOperationUnlocked(owner, "send_rejected", err)
				if e != nil {
					log.Printf("record rejected engine delivery: %v", e)
					return
				}
			}

			sp.mu.Lock()
			if hasOwner {
				if cur := sp.workerMatchesRefLocked(refSnap); cur != nil && !cur.Ended && !cur.Stopped {
					sp.applyEngineFailureLocked(cur, failSnap)
					if firstAttempt {
						cur.FirstTurn = ""
						sp.markWorkerDirtyLocked(target)
					}
				}
			}
			for _, t := range list {
				t.Targets = remove(t.Targets, target)
				if len(t.Targets) == 0 {
					t.Status = "ignored"
				}
				sp.markTriggerDirtyLocked(t.ID)
			}
			sp.mu.Unlock()
		}
		return
	}
	sp.mu.Lock()
	var routerSessionToSave *routerEngineSession
	if fresh {
		sp.routerFresh = false
	}
	if target == routerName {
		if fresh {
			sp.routerTurns = 1
			sp.routerTurnKnown = true
		} else if sp.routerTurnKnown {
			sp.routerTurns++
		}
		if sp.routerTurnKnown && sp.routerEngine != nil && sp.routerEngine.SessionID != "" {
			sCopy := routerEngineSession{
				Machine:   sp.routerEngine.Machine,
				Kind:      sp.routerEngine.Kind,
				Driver:    sp.routerEngine.Driver,
				SessionID: sp.routerEngine.SessionID,
				Model:     sp.routerEngine.Model,
				Effort:    sp.routerEngine.Effort,
				Turns:     sp.routerTurns,
			}
			routerSessionToSave = &sCopy
		}
		// Native send initialized the turn before the receipt was flushed.
		// A fast poll may already have published the first tool or plan.
		if sp.routerEngine == nil {
			sp.routerStep = ""
			sp.routerPlan = nil
			sp.routerTurnStartedAt = time.Now().UnixMilli()
		}
		sp.cancelRouterRetryLocked()
		sp.routerBlocked = nil
		if sp.routerAskedAt.IsZero() {
			sp.routerAskedAt = time.Now()
			sp.routerAskedChat = len(fromHuman(list)) > 0
			sp.lastRouter = nil
		} else if len(fromHuman(list)) > 0 {
			sp.routerAskedChat = true
		}
		for _, t := range list {
			if !slices.Contains(sp.lastRouter, t) {
				sp.lastRouter = append(sp.lastRouter, t)
			}
		}
	} else {
		w := sp.st.Workers[target]
		if expected == nil || w != nil && !w.Ended && !w.Stopped && w.AttemptID == expected.AttemptID && w.engineRef() == expected.engineRef() {
			if w != nil && w.FirstTurn == "queued" {
				w.FirstTurn = "delivered"
				sp.markWorkerDirtyLocked(w.Name)
			}
			if w == nil || !structuredDriver(w.Driver) || w.LastError == "" {
				sp.workerAskedAt[target] = time.Now()
			}
		}
	}
	for _, t := range list {
		if t.OutboxID != "" && !routerWake {
			if e := sp.ledger.ackWake(t.OutboxID); e != nil {
				log.Printf("outbox ack: %v", e)
				continue
			}
		}
		t.Targets = remove(t.Targets, target)
		if len(t.Targets) == 0 {
			t.Status = "delivered"
		}
		sp.markTriggerDirtyLocked(t.ID)
	}
	sp.wakeSubscribersLocked()
	sp.mu.Unlock()
	if routerSessionToSave != nil {
		sp.saveRouterEngineSession(*routerSessionToSave)
	}
}

type routerWorkerCounts struct {
	Known   bool
	Working int
	Idle    int
	Blocked int
	Errored int
	Unknown int
}

// routerMeter holds live per-turn telemetry attached as cold numbers to the
// Router's dynamic "[collie] ..." event batch header (never the static prompt
// prefix, so prompt caching stays intact). Missing or unsampled fields are
// omitted rather than fabricated.
type routerMeter struct {
	Usage     ctxUsage
	RotateCap int // effective automatic-handover token cap; 0 = disabled/fallback to Usage.Window
	Workers   routerWorkerCounts
	Turn      int    // 1-based turn in the current router session; 0 = unknown/omitted
	Quotas    string // cached online-node quota summary (omitted when empty)
}

func (sp *Super) snapshotRouterMeterLocked(fresh bool) routerMeter {
	if sp == nil {
		return routerMeter{}
	}
	var m routerMeter
	if !fresh {
		m.Usage = sp.routerUsage
		if m.Usage.Used > 0 && sp.st != nil {
			m.RotateCap = effectiveRouterRotateTokensWithCap(m.Usage, sp.rotateAtLocked(), resolveRotateMaxTokens(sp.st.Settings.RotateMaxTokens))
		}
	}
	if sp.st != nil {
		m.Workers.Known = true
		for _, w := range sp.st.Workers {
			if w == nil || w.Name == routerName || w.Ended || w.Stopped || w.Hibernating {
				continue
			}
			switch w.Status {
			case "gone", "failed":
				continue
			case "working", "starting", "waiting", "retrying":
				m.Workers.Working++
			case "idle", "done":
				m.Workers.Idle++
			case "blocked":
				m.Workers.Blocked++
			case "error":
				m.Workers.Errored++
			default:
				if (w.Status == "" || w.Status == "shell") && kinds[w.Kind] != "" {
					m.Workers.Working++
				} else {
					m.Workers.Unknown++
				}
			}
		}
	}
	if fresh {
		m.Turn = 1
	} else if sp.routerTurnKnown {
		m.Turn = sp.routerTurns + 1
	}
	return m
}

func formatMeterTokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	return fmt.Sprintf("%d", n)
}

func formatRouterMeter(m routerMeter) string {
	var parts []string
	if m.Usage.Used > 0 {
		denom := m.RotateCap
		if denom <= 0 {
			denom = m.Usage.Window
		}
		if denom > 0 {
			pct := int(int64(m.Usage.Used) * 100 / int64(denom))
			parts = append(parts, fmt.Sprintf("ctx %d%% (%s/%s)", pct, formatMeterTokens(m.Usage.Used), formatMeterTokens(denom)))
		} else {
			parts = append(parts, fmt.Sprintf("ctx %s", formatMeterTokens(m.Usage.Used)))
		}
	}
	if m.Workers.Known {
		var ws []string
		if m.Workers.Working > 0 {
			ws = append(ws, fmt.Sprintf("%d working", m.Workers.Working))
		}
		if m.Workers.Idle > 0 {
			ws = append(ws, fmt.Sprintf("%d idle", m.Workers.Idle))
		}
		if m.Workers.Blocked > 0 {
			ws = append(ws, fmt.Sprintf("%d blocked", m.Workers.Blocked))
		}
		if m.Workers.Errored > 0 {
			ws = append(ws, fmt.Sprintf("%d errored", m.Workers.Errored))
		}
		if m.Workers.Unknown > 0 {
			ws = append(ws, fmt.Sprintf("%d unknown", m.Workers.Unknown))
		}
		if len(ws) == 0 {
			parts = append(parts, "workers 0")
		} else {
			parts = append(parts, "workers "+strings.Join(ws, ", "))
		}
	}
	if m.Turn > 0 {
		parts = append(parts, fmt.Sprintf("turn %d", m.Turn))
	}
	return strings.Join(parts, " · ")
}

func formatRouterEventHeader(count int, meter routerMeter) string {
	var head string
	if count == 1 {
		head = "[collie] 1 new event"
	} else {
		head = fmt.Sprintf("[collie] %d new events (batched)", count)
	}
	if line := formatRouterMeter(meter); line != "" {
		head += " · " + line
	}
	if meter.Quotas != "" {
		head += "\n[quotas] " + meter.Quotas
	}
	return head
}

func formatRouterEventBatch(list []*Trigger, meter routerMeter) string {
	var b strings.Builder
	b.WriteString(formatRouterEventHeader(len(list), meter))
	b.WriteString("\n")
	var dedup *batchQuoteDeduper
	if len(list) > 1 {
		dedup = newBatchQuoteDeduper()
	}
	for i, t := range list {
		fmt.Fprintf(&b, "\n[%s · %s · %s", t.At.Format("15:04"), t.Thread, t.Source)
		if t.From != "" {
			fmt.Fprintf(&b, " · from %s", t.From)
		}
		if t.Action == "candidate" {
			b.WriteString(" · candidate (act only if a rule or memory says so; otherwise stay silent)")
		}
		b.WriteString("]\n")
		text := strings.TrimSpace(t.Text)
		if dedup != nil && text != "" {
			allowRecord := t.Source == "chat" || t.Source == "system" || len([]rune(text)) <= 8000
			text = dedup.foldLeadingReplyQuote(t, i+1, text, allowRecord)
		}
		if t.Source != "chat" && t.Source != "system" && len([]rune(text)) > 8000 {
			spillTarget := t.Thread
			if t.From != "" && t.From != "you" && t.From != routerName {
				spillTarget = t.From
			}
			text = string([]rune(text)[:8000]) + fmt.Sprintf(" … [truncated; run `collie show %s`]", spillTarget)
		}
		b.WriteString(indent(text, "  "))
		b.WriteString("\n")
	}
	return b.String()
}

func remove(list []string, v string) []string {
	out := list[:0:0]
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

func indent(s, p string) string {
	return p + strings.ReplaceAll(s, "\n", "\n"+p)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ---------------------------------------------------------------- recall

func (sp *Super) Show(id string) (string, bool) {
	return sp.showWorkerOrEvent(id, false)
}

func (sp *Super) showWorkerOrEvent(id string, fold bool) (string, bool) {
	var b strings.Builder
	sp.mu.Lock()
	if live := sp.st.trigger(id); live != nil {
		t := *live
		sp.mu.Unlock()
		fmt.Fprintf(&b, "trigger %s\nsource: %s  thread: %s  from: %s  at: %s  status: %s  action: %s\n", t.ID, t.Source, t.Thread, t.From, t.At.Format(time.RFC3339), t.Status, t.Action)
		if t.Ref != "" {
			fmt.Fprintf(&b, "ref: %s\n", t.Ref)
		}
		fmt.Fprintf(&b, "\n%s\n", t.Text)
		return b.String(), true
	}
	if th := sp.st.Threads[id]; th != nil {
		thread, subscribers := th.ID, slices.Clone(th.Subscribers)
		ids := th.Triggers
		if len(ids) > 15 {
			ids = ids[len(ids)-15:]
		}
		recent := make([]Trigger, 0, len(ids))
		for _, tid := range ids {
			if t := sp.st.trigger(tid); t != nil {
				recent = append(recent, *t)
			}
		}
		sp.mu.Unlock()
		fmt.Fprintf(&b, "thread %s\nsubscribers: %s\nrecent triggers:\n", thread, strings.Join(subscribers, ", "))
		for _, t := range recent {
			fmt.Fprintf(&b, "  %s %s: %s\n", t.At.Format("01-02 15:04"), t.Source, clip(firstLine(t.Text), 100))
		}
		return b.String(), true
	}
	w, err := sp.lookupWorkerLocked(id)
	if err != nil || w == nil {
		sp.mu.Unlock()
		return "", false
	}
	wSnap := *w
	sp.mu.Unlock()

	fmt.Fprintf(&b, "worker %s (%s)\nstatus: %s  thread: %s  pane: %s  cwd: %s\ncreated: %s by %s\n", wSnap.Name, wSnap.Kind, wSnap.Status, wSnap.Thread, wSnap.PaneID, wSnap.Cwd, wSnap.CreatedAt.Format("01-02 15:04"), wSnap.CreatedBy)
	if wSnap.TaskID != "" || wSnap.AttemptID != "" || wSnap.WorktreeBranch != "" {
		var meta []string
		if wSnap.TaskID != "" {
			meta = append(meta, "task="+wSnap.TaskID)
		}
		if wSnap.AttemptID != "" {
			meta = append(meta, "attempt="+wSnap.AttemptID)
		}
		if wSnap.WorktreeBranch != "" {
			meta = append(meta, "worktree_branch="+wSnap.WorktreeBranch)
		}
		fmt.Fprintf(&b, "ids: %s\n", strings.Join(meta, "  "))
	}
	if wSnap.AttemptID != "" && sp.ledger != nil {
		if a, aerr := sp.ledger.GetAttempt(wSnap.AttemptID); aerr == nil {
			if ga := sp.inspectAttemptGitAnchor(context.Background(), a); ga != nil {
				var parts []string
				if ga.BaseSHA != "" {
					parts = append(parts, "base="+shortGitSHA(ga.BaseSHA))
				}
				if ga.HeadSHA != "" {
					parts = append(parts, "head="+shortGitSHA(ga.HeadSHA))
				}
				if ga.DiffHash != "" {
					parts = append(parts, "diff="+ga.DiffHash)
				}
				if ga.Drifted {
					parts = append(parts, fmt.Sprintf("[DRIFTED: current=%s/%s]", shortGitSHA(ga.CurrentHead), ga.CurrentDiff))
				}
				if len(parts) > 0 {
					fmt.Fprintf(&b, "git: %s\n", strings.Join(parts, "  "))
				}
			}
		}
	}
	if wSnap.Identity != nil {
		if fold {
			var parts []string
			if wSnap.Identity.Machine != "" {
				parts = append(parts, "machine="+wSnap.Identity.Machine)
			}
			if wSnap.Identity.ProjectID != "" {
				parts = append(parts, "project="+wSnap.Identity.ProjectID)
			}
			if wSnap.Identity.Profile != "" {
				parts = append(parts, "role="+wSnap.Identity.Profile)
			}
			if len(parts) > 0 {
				fmt.Fprintf(&b, "identity: %s\n", strings.Join(parts, "  "))
			}
		} else {
			raw, _ := json.Marshal(wSnap.Identity)
			fmt.Fprintf(&b, "identity: %s\n", raw)
		}
	}
	if fold && (len(wSnap.Task) > 240 || strings.Contains(wSnap.Task, "\n")) {
		preview := firstLine(wSnap.Task)
		if len(preview) > 240 {
			preview = utf8TruncateBytes(preview, 240)
		}
		fmt.Fprintf(&b, "\ntask (%d bytes; show --full for full text):\n%s…\n", len(wSnap.Task), preview)
	} else {
		fmt.Fprintf(&b, "\ntask:\n%s\n", wSnap.Task)
	}
	if wSnap.LastReport != "" {
		// Never truncate the latest report body.
		fmt.Fprintf(&b, "\nlast report (%s):\n%s\n", wSnap.ReportAt.Format("01-02 15:04"), wSnap.LastReport)
	}
	if wSnap.Note != "" {
		fmt.Fprintf(&b, "\nnote: %s\n", wSnap.Note)
	}
	if structuredDriver(wSnap.Driver) {
		b.WriteString(sp.showEngineMode(wSnap, !fold))
	}
	switch {
	case wSnap.ApprovalID != "" && !wSnap.Ended && !wSnap.Stopped:
		fmt.Fprintf(&b, "\nnext: collie answer %s <choice>  (use --reason \"<alt>\" to decline)\n", wSnap.Name)
	case wSnap.Ended && wSnap.Session != "":
		fmt.Fprintf(&b, "\nnext: collie spawn --resume %s <text>\n", wSnap.Name)
	case !wSnap.Ended && !wSnap.Stopped && !wSnap.historicalPTY:
		fmt.Fprintf(&b, "\nnext: collie send %s <text>  |  collie stop %s\n", wSnap.Name, wSnap.Name)
	default:
		b.WriteString("\nnext: no reusable session; spawn a fresh worker\n")
	}
	return b.String(), true
}

func (sp *Super) List() string {
	return sp.list(listOptions{})
}
func (sp *Super) list(opts listOptions) string {
	work, err := sp.listWork(opts)
	if err != nil {
		return "list unavailable: " + err.Error() + "\n"
	}
	if opts.history || opts.project != "" || opts.status != "" {
		return work
	}
	projs := sp.s.snapshotProjects()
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
	machines := sp.s.allMachines()
	var extList []*External
	if opts.details && sp.s != nil {
		extList = sp.s.collectAllExternal(false)
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	var b strings.Builder
	b.WriteString(work)
	b.WriteString("machines (pass the id or name to `collie spawn -machine`; avoid agents marked [OUT]/UNAVAILABLE/EXHAUSTED):\n")
	mByID := map[string]*Machine{}
	for i := range machines {
		m := &machines[i]
		mByID[m.ID] = m
		state := "online"
		have := m.Agents
		if m.Local {
			have = sp.s.fleet.localAgents(sp.s.home, false)
			if !m.Online {
				state = "offline"
				if have != nil && len(have) == 0 {
					state = "relay-only"
				}
			}
		} else if !m.Online {
			state = "offline"
		}
		id := m.ID
		if m.Local {
			id = "hub"
		}
		ag := "none"
		if have == nil {
			ag = "unknown"
		}
		if len(have) > 0 {
			ag = strings.Join(have, ",")
		}
		q := ""
		if state == "online" {
			q = sp.s.machineQuotaBrief(m.ID, nil)
		}
		if !opts.details {
			if q != "" {
				fmt.Fprintf(&b, "  %s %s %s %s %s\n", id, state, m.Name, ag, q)
			} else {
				fmt.Fprintf(&b, "  %s %s %s %s\n", id, state, m.Name, ag)
			}
			continue
		}
		fmt.Fprintf(&b, "  %-14s %-11s %s  installed=%s  last_worker_start=", id, state, m.Name, ag)
		var results []string
		for _, kind := range agentKinds {
			start, ok := sp.st.WorkerStarts[m.ID][kind]
			if !ok {
				if slices.Contains(have, kind) {
					results = append(results, kind+":untried")
				}
				continue
			}
			desc := fmt.Sprintf("%s:%s (%s %s", kind, start.Result, start.Name, start.At.Format(time.RFC3339))
			if start.Detail != "" {
				desc += ", " + start.Detail
			}
			results = append(results, desc+")")
		}
		b.WriteString(firstNonEmpty(strings.Join(results, "; "), "unknown"))
		if q != "" {
			fmt.Fprintf(&b, "  quotas=%s", q)
		}
		fmt.Fprintf(&b, "  home=%s\n", m.Home)
	}
	b.WriteString("projects (pinned workspaces; use their machine and cwd when the human refers to them):\n")
	if len(projs) == 0 {
		b.WriteString("  (none)\n")
	} else {
		for _, p := range projs {
			mid := p.Machine
			mName, mState := "hub", "online"
			if m := mByID[p.Machine]; m != nil {
				mName = m.Name
				if m.Local {
					if !m.Online && len(sp.s.fleet.localAgents(sp.s.home, false)) == 0 {
						mState = "relay-only"
					}
				} else if !m.Online {
					mState = "offline"
				}
			} else if mid != "" {
				mName, mState = mid, "offline"
			}
			if mid == "" {
				mid = "hub"
			}
			pk := p.Kind
			if pk == "" {
				pk = "default"
			}
			fmt.Fprintf(&b, "  %-22q machine=%s (%s, %s)  kind=%s  cwd=%s  project_id=%s\n", p.Name, mid, mName, mState, pk, p.Cwd, p.ID)
		}
	}
	b.WriteString("roles:\n")
	if len(sp.st.Settings.Roles) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, r := range sp.st.Settings.Roles {
		fmt.Fprintf(&b, "  %q ", r.Name)
		r.writeDetails(&b)
		fmt.Fprintf(&b, " --profile-version %s\n", profileVersion(r))
	}
	if !opts.details {
		return b.String()
	}
	b.WriteString("sessions (sidebar standalone/project sessions; pass the id to `collie send <id> \"text\"` or `collie show <id>`):\n")
	seenSess := map[string]bool{}
	sessCount := 0
	for _, e := range extList {
		if sessCount >= 18 || !e.CanSend {
			continue
		}
		meta := findMeta(e.Kind, e.Machine, e.Session, "x:"+e.ID)
		if meta != nil && (meta.Deleted || meta.Archived) {
			continue
		}
		if ck := canonicalSessionKey(e.Kind, e.Machine, e.Session); ck != "" {
			if seenSess[ck] {
				continue
			}
			seenSess[ck] = true
		}
		title := strings.TrimSpace(e.Title)
		if meta != nil && strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		stStr := "idle"
		if e.Live {
			stStr = firstNonEmpty(e.Status, "working")
		}
		mLabel := "hub"
		if e.Machine != "" {
			if m := mByID[e.Machine]; m != nil && m.Name != "" {
				mLabel = m.Name
			} else {
				mLabel = e.Machine
			}
		}
		fmt.Fprintf(&b, "  %-32s %-8s %-8s @%-8s title=%q  cwd=%s\n", e.ID, e.Kind, stStr, mLabel, clip(title, 40), e.Cwd)
		sessCount++
	}
	if sessCount == 0 {
		b.WriteString("  (none)\n")
	}
	b.WriteString("threads:\n")
	ths := make([]*Thread, 0, len(sp.st.Threads))
	for _, th := range sp.st.Threads {
		ths = append(ths, th)
	}
	sort.Slice(ths, func(i, j int) bool { return ths[i].LastAt.After(ths[j].LastAt) })
	for i, th := range ths {
		if i >= 12 {
			break
		}
		fmt.Fprintf(&b, "  %-28s last=%s subscribers=%s\n", th.ID, th.LastAt.Format("01-02 15:04"), strings.Join(th.Subscribers, ","))
	}
	b.WriteString("timers:\n")
	for _, t := range sp.st.Timers {
		if t.Enabled {
			fmt.Fprintf(&b, "  %s %q next=%s → %s\n", t.ID, t.Spec, t.NextRun.Format("01-02 15:04"), clip(t.Text, 60))
		}
	}
	return b.String()
}

func stableBin(exe, dir string) string {
	if !strings.Contains(exe, "go-build") {
		return exe
	}
	dst := filepath.Join(dir, "bin", exeName("collie"))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return exe
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		return exe
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return exe
	}
	if err := replaceBinary(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return exe
	}
	return dst
}

func (sp *Super) settings() Settings {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.st.Settings
}

func collieAllow(bin string, extra ...string) []string {
	rules := []string{"Bash(collie:*)", "Bash(collie *)", "Bash(collie.exe:*)", "Bash(collie.exe *)", "Read(~/.collie/uploads/**)"}
	if up, err := filepath.EvalSymlinks(filepath.Join(collieDir(), "uploads")); err == nil {
		s := filepath.ToSlash(up)
		if !strings.HasPrefix(s, "/") {
			s = "/" + s
		}
		rules = append(rules, "Read(/"+strings.TrimPrefix(s, "/")+"/**)")
	}
	if bin != "" && bin != "collie" && bin != "collie.exe" {
		rules = append(rules, "Bash("+bin+":*)", "Bash("+bin+" *)")
		if sb := shellBin(bin); sb != bin {
			rules = append(rules, "Bash("+sb+":*)", "Bash("+sb+" *)")
		}
	}
	return append(rules, extra...)
}

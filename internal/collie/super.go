package collie

import (
	"context"
	"database/sql"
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
	"strings"
	"sync"
	"time"
)

// Super is Collie's super-agent: one resident Router session (the herdr agent
// named "collie") that talks to the human and dispatches work, plus isolated
// Worker sessions (other herdr agents) that do it. Everything that reaches the
// system is a Trigger in a durable inbox; Collie filters, routes, batches and
// delivers triggers whenever the target session is free.
type Super struct {
	slots                 engineSlots
	engineWake            chan struct{}
	s                     *Server
	db                    *sql.DB
	flushTimes            flushHistory
	notebookCache         notebookCache
	ledger                *TaskLedger
	deliveryGate          sync.RWMutex // tick and retry RPCs drain before a controlled restart
	restoredWorkerRetries []string
	recoverySeq int
	routerRetryPane string
	memoryMu   sync.Mutex // serialize project memory commits through projection publication
	spawnMu    sync.Mutex
	requestMu  sync.Mutex
	bin        string
	dir        string // ~/.config/collie

	mu            sync.Mutex
	st            *State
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

	routerInvalidPane   string
	routerLaunching     bool
	routerActiveMachine string             // machine ID hosting the active Router ("", "hub", or node ID)
	routerEngine        *routerEngineState // active structured EngineDriver session when Settings.RouterEngine is on
	routerEngineSeq     uint64             // monotonic op/epoch sequence for routerEngine
	rereadTrig          *Trigger // the pending "re-read ROUTER.md", if any
	routerLaunchAt      time.Time
	routerFresh         bool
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
	routerUsage         ctxUsage
	// The model and effort the running router was launched with (unknown after a hub restart).
	routerRun     *[2]string
	routerStep    string               // live semantic step while Router is working ("正在查看设备列表…")
	routerStepAt  time.Time
	routerDelivering []*Trigger // visible during the Router prompt RPC
	lastRouter    []*Trigger           // triggers delivered in the latest Router batch (re-queued if Router exits before replying)
	handover      *handover            // set while the router writes its memory before a fresh session
	dream         *dreamRun            // set while Collie sleeps and a dream session tidies its memory
	dreamFailSlot time.Time            // scheduled dream slot of the latest failed nightly attempt
	dreamFailAt   time.Time            // when the latest dream attempt failed
	dreamFailures int                  // consecutive failures for dreamFailSlot
	lastTrust     map[string]time.Time // pane → when its trust dialog was last answered
	lastAnswer    map[string]time.Time // pane → when an approval dialog was last answered
	transcripts   map[string]*transcript
	noAgent                 map[string]time.Time       // worker → since when its pane has had no agent in it
	workerAskedAt           map[string]time.Time       // worker → when its latest prompt was delivered
	workerRetryWaits        []time.Duration            // optional test override for worker API error retry backoff
	workerBgRecheckInterval time.Duration              // optional test override for waiting-worker background recheck interval
	workerRetryGen          map[string]uint64          // worker → monotonic retry generation token
	workerRetryTimers       map[string]*time.Timer     // worker → active backoff retry timer
	workerRetrySentAt       map[string]time.Time       // worker → when the latest retry prompt was delivered
	workerBgCheckAt         map[string]time.Time       // worker → last background footer check while waiting
	gc                      workerGCState              // managed-worker lossless hibernation GC state
	notifyBuf     []notice
	notifyAt      time.Time
	seenAt        time.Time // when a page of Collie was last open in front of you
	seenURL       string    // where that page was, for the link in a notification
	paneWatch     map[string]string
	panePrimed    map[string]bool
	extWatch      map[string]extWatchSnap
	extPrimed     map[string]bool
	extSentAt        map[string]time.Time
	seededSkillNodes map[string]bool
	sessionScanAt    time.Time
	quotaAlertAt     time.Time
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
		gc:            workerGCState{startedAt: time.Now()},
		paneWatch:     map[string]string{},
		panePrimed:    map[string]bool{},
		extWatch:      map[string]extWatchSnap{},
		extPrimed:     map[string]bool{},
		extSentAt:     map[string]time.Time{},
	}
	db, err := openDB(filepath.Join(dir, "herd.db")) // ~/.collie/collie.db belongs to another app
	if err != nil {
		return nil, err
	}
	sp.db = db
	sp.ledger = NewTaskLedger(db)
	if err := sp.rebuildProjectMemoryProjections(); err != nil {
		log.Printf("project memory projections: %v", err)
	}
	if sp.st, err = loadState(db, s.home); err != nil {
		return nil, err
	}
	if err := sp.restoreDeliveries(); err != nil {
		db.Close()
		return nil, err
	}
	if err := sp.scanMissingBindings(); err != nil {
		db.Close()
		return nil, err
	}
	return sp, nil
}

// ---------------------------------------------------------------- state plumbing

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
	sp.dirty = true
}

func (sp *Super) buildDeltaLocked() *stateDelta {
	d := &stateDelta{
		full:          sp.dirtyFull,
		triggers:      sp.dirtyTriggers,
		entries:       sp.dirtyEntries,
		workers:       sp.dirtyWorkers,
		threads:       sp.dirtyThreads,
		timers:        sp.dirtyTimers,
		kv:            sp.dirtyKV,
		deletedTimers: sp.deletedTimers,
	}
	if d.empty() {
		d.full = true
	}
	return d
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
	for ch := range sp.subs {
		select {
		case ch <- struct{}{}:
		default:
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
		if sp.s == nil || sp.s.herdr == nil {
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
		if sp.s.herdr != nil {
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
			return clip(strings.TrimSpace(sm.Title), 42), "", mName, "p:" + id
		}
		if sp.s.herdr != nil {
			lctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			st := sp.s.state(lctx)
			cancel()
			for _, a := range st.Agents {
				if a.PaneID == id {
					lbl := strings.TrimSpace(a.Topic)
					if sm := findMeta(a.Kind, a.Machine, a.Session, "p:"+a.PaneID); sm != nil && strings.TrimSpace(sm.Title) != "" {
						lbl = strings.TrimSpace(sm.Title)
					}
					if lbl == "" {
						lbl = firstNonEmpty(a.WorkspaceLabel, a.Name)
					}
					return clip(lbl, 42), a.Kind, machineDisplay(a.Machine), "p:" + id
				}
			}
		}
		return "", "", mName, "p:" + id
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
	sp.addEntryLocked("event", firstNonEmpty(thread,mainThread), fmt.Sprintf("续派至 %s%s：%s", targetDisp, meta, clip(oneLine(text), 120)), refKey, "spawn")
	sp.mu.Unlock()
}

func (sp *Super) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	sp.mu.Lock()
	sp.subs[ch] = true
	sp.mu.Unlock()
	return ch, func() { sp.mu.Lock(); delete(sp.subs, ch); sp.mu.Unlock() }
}

func (sp *Super) flush() error {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if !sp.dirty {
		return nil
	}
	return sp.saveLocked()
}

func (sp *Super) saveLocked() error {
	start := time.Now()
	if err := saveStateDelta(sp.db, sp.st, sp.buildDeltaLocked()); err != nil {
		log.Printf("save state: %v", err)
		return err
	}
	sp.flushTimes.record(time.Now(), time.Since(start))
	sp.st.trim() // history beyond the working set stays in SQLite
	sp.clearDirtyLocked()
	return nil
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
	e := &Entry{ID: sp.st.nextID("e"), Role: role, Thread: thread, Text: text, At: time.Now(), Ref: ref, Tone: tone, Re: re, Options: opts, Check: check}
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

func (sp *Super) replyWithQuote(thread, text, reID, excerpt string, options []string, check, interim bool) (*Entry, string) {
	text = strings.TrimSpace(text)
	if thread == "" {
		thread = mainThread
	}
	opts := cleanOptions(options)
	sp.mu.Lock()
	re := sp.quoteLocked(reID)
	if re != nil && re.Entry != "" {
		re.Worker = sp.historicalWorkerLocked(sp.historyEntryLocked(re.Entry), thread)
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
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
	var warn string
	if strings.TrimSpace(reID) != "" && re == nil {
		warn = "--re " + reID + " is not an event or message I know; the reply went out without it"
	}
	return e, warn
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

func (sp *Super) ingestLocked(source, thread, from, text, key, target, ref string) *Trigger {
	if key != "" {
		for i := len(sp.st.Triggers) - 1; i >= 0 && i > len(sp.st.Triggers)-400; i-- {
			if sp.st.Triggers[i].Key == key {
				return nil
			}
		}
	}
	if thread == "" {
		thread = mainThread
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
	} else if target != "" {
		t.Targets = []string{target}
	}
	sp.wakeEngineLocked(target)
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
	if sp.s.receipts != nil {
		done := make(chan struct{})
		go func() { defer close(done); sp.runSidebarWatches(ctx) }()
		defer func() { <-done }()
	}
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router files: %v", err)
	}
	wake := make(chan struct{}, 1)
	sp.mu.Lock()
	sp.engineWake = wake
	sp.mu.Unlock()
	drained := make(chan struct{})
	go func() { defer close(drained); sp.runEnginePolls(ctx, wake) }()
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	save := time.NewTicker(2 * time.Second)
	defer save.Stop()
	for {
		select {
		case <-ctx.Done():
			<-drained
			sp.flush()
			return
		case <-save.C:
			sp.flush()
			sp.sendNotifications()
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
	var snap agentSnapshot
	haveHerdr := false
	if sp.s.herdr != nil {
		if agents, evidence, err := sp.s.herdr.AgentsWithEvidence(ctx); err == nil {
			snap = sp.liveSnapshotFromList(agents, evidence)
			haveHerdr = true
		}
	}
	sp.mu.Lock()
	engineOn := sp.routerEngineEnabledLocked()
	hasEngine := sp.hasRouterEngineLocked()
	if !haveHerdr && !engineOn && !hasEngine {
		sp.mu.Unlock()
		return agentSnapshot{}, false
	}
	if snap.live == nil {
		snap.live = map[string]liveAgent{}
	}
	if snap.present == nil {
		snap.present = map[string]bool{}
	}
	if snap.answered == nil {
		snap.answered = map[string]bool{}
	}
	if hasEngine {
		re := sp.routerEngine
		if engineOn && re.Machine == routerMachineID(sp.st.Settings) && re.Kind == kinds[sp.st.Settings.RouterKind] {
			snap.live[routerName] = re.liveView()
			snap.answered[re.Machine] = true
		} else {
			delete(snap.live, routerName)
		}
	} else if engineOn {
		delete(snap.live, routerName)
		if sp.routerEngineTargetAvailableLocked() {
			snap.answered[routerMachineID(sp.st.Settings)] = true
		}
	}
	sp.mu.Unlock()
	return snap, true
}

func (sp *Super) liveSnapshotFromList(agents []Agent, evidence agentListEvidence) agentSnapshot {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	m := map[string]liveAgent{}
	unnamed := map[string]Agent{}
	count := map[string]int{}
	for _, a := range agents {
		count[a.PaneID]++
	}
	for _, a := range agents {
		if a.PaneID == "" || count[a.PaneID] != 1 {
			continue // conflicting observations cannot establish ownership
		}
		name := deref(a.Name)
		w := sp.st.Workers[name]
		if name == "" || (w != nil && evidence.inferred[a.PaneID]) {
			unnamed[a.PaneID] = a
			continue
		}
		if w != nil && machineOf(a.PaneID) != workerMachineID(w) {
			continue
		}
		la := observedAgent(a)
		if w != nil && w.AttemptID != "" && (w.LaunchPending || (w.PaneID != "" && w.PaneID != a.PaneID) || (w.Session != "" && la.Session != "" && w.Session != la.Session)) {
			continue
		}
		if name == routerName {
			// A shell is not a live router. Workers have separate shell checks.
			if la.Kind == "" {
				continue
			}
			if machineOf(la.Pane) != routerMachineID(sp.st.Settings) || la.Kind != kinds[sp.st.Settings.RouterKind] {
				continue
			}
			if bad, _ := sp.s.isAgentUnusableForDispatch(machineOf(la.Pane), la.Kind); bad {
				continue
			}
		}
		m[name] = la
	}
	present := map[string]bool{}
	owners := map[string]int{}
	for _, w := range sp.st.Workers {
		if !w.Ended && !w.Stopped {
			owners[w.PaneID]++
		}
	}
	for name, w := range sp.st.Workers {
		if _, named := m[name]; named || w.Ended || w.Stopped {
			continue
		}
		a, ok := unnamed[w.PaneID]
		if !ok || owners[w.PaneID] != 1 || workerMachineID(w) != machineOf(a.PaneID) || (deref(a.Name) != "" && deref(a.Name) != name) {
			continue
		}
		if la := observedAgent(a); matchesUnnamedWorker(w, a, la) {
			if deref(a.Name) == name || (w.Session != "" && w.Session == la.Session) {
				m[name] = la
			} else {
				present[name] = true
			}
		}
	}
	return agentSnapshot{live: m, present: present, answered: evidence.answered}
}

func matchesUnnamedWorker(w *Worker, a Agent, la liveAgent) bool {
	if la.Kind == "" || canonicalSessionKind(w.Kind) != canonicalSessionKind(la.Kind) {
		return false
	}
	if w.WorkspaceID != "" && a.WorkspaceID != "" && w.WorkspaceID != a.WorkspaceID {
		return false
	}
	cwd := deref(a.Cwd)
	if cwd != "" && w.Cwd != "" && !samePath(cwd, w.Cwd) {
		return false
	}
	if la.Session != "" && w.Session != "" {
		return la.Session == w.Session
	}
	// ConPTY may omit session IDs. Workspace and cwd corroborate a continuous
	// observation, but cannot prove continuity once the pane has disappeared.
	return w.missedSnapshots == 0 && w.WorkspaceID != "" && w.WorkspaceID == a.WorkspaceID && cwd != "" && samePath(w.Cwd, cwd)
}

func observedAgent(a Agent) liveAgent {
	tTitle := strings.TrimSpace(a.TerminalTitle)
	if idx := strings.Index(tTitle, " | "); idx > 0 {
		tTitle = strings.TrimSpace(tTitle[:idx])
	}
	tTitle = strings.TrimSpace(liveBullet.ReplaceAllString(tTitle, ""))
	la := liveAgent{Pane: a.PaneID, Status: a.AgentStatus, Ready: a.Ready, Kind: deref(a.Agent), Title: tTitle}
	if a.Session != nil {
		la.Session = sessionID(a.Session.Kind, a.Session.Value)
	}
	return la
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

// Connectivity is known independently of agent.list, even on a relay-only Hub.
func (sp *Super) reconcileWorkerConnections() {
	if sp.s == nil || sp.s.herdr == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, w := range sp.st.Workers {
		machine := workerMachineID(w)
		if machine == "" || w.Ended || w.Stopped || w.Hibernating {
			continue
		}
		_, err := sp.s.herdr.machine(machine)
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
	sp.reconcileWorkerConnections()
	sp.pollEngines(parent)
	sp.pollRouterEngine(parent)
	sp.reconcileLaunches(parent)
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	snapshotAt := time.Now()
	snap, ok := sp.liveSnapshot(ctx)
	if !ok {
		return // herdr unavailable; keep everything queued
	}
	now := time.Now()
	live := snap.live
	if err := sp.pollApprovals(ctx, live); err != nil {
		log.Printf("approval observation: %v", err)
	}

	type finished struct {
		w           *Worker
		blocked     bool
		fromWaiting bool
	}
	type noAgentCheck struct {
		w *Worker
		a liveAgent
	}
	var fin []finished
	var dead []*Worker
	var reconcile []gcReconcile
	var noAgentChecks []noAgentCheck
	deliveries := map[string][]*Trigger{}

	sp.mu.Lock()
	routerLaunching := sp.routerLaunching
	// 1. Timers → triggers.
	for _, t := range sp.st.Timers {
		if t.Enabled && !t.NextRun.After(now) {
			at := now
			t.LastRun = &at
			t.advance(now)
			sp.markTimerDirtyLocked(t.ID)
			sp.ingestLocked("timer", t.Thread, t.ID, t.Text, "", t.Target, t.ID)
		}
	}
	// 2. Worker lifecycle → triggers for the router.
	for _, w := range sp.st.Workers {
		if !w.usesWorkerPane() || w.Stopped || w.LaunchPending {
			delete(live, w.Name)
			continue
		}
		if w.Hibernating {
			w.missedSnapshots = 0
			if !sp.isWorkerGCClosingLocked(w.Name) && snap.answered[workerMachineID(w)] {
				_, alive := live[w.Name]
				reconcile = append(reconcile, gcReconcile{name: w.Name, alive: alive || snap.present[w.Name]})
			}
			continue
		}
		if w.Ended {
			if a, ok := live[w.Name]; ok && w.Status == "gone" && w.PaneID != "" && a.Pane == w.PaneID {
				w.Ended, w.Status = false, w.observedStatus(a.Status)
				sp.markWorkerDirtyLocked(w.Name)
				sp.ingestLocked("worker", w.Thread, w.Name, fmt.Sprintf("worker %s is back: herdr restored its pane (status %s).", w.Name, a.Status), "", "", w.Name)
				sp.addEntryLocked("event", w.Thread, w.Name+" 回来了（herdr 恢复了它的窗格）", w.Name, "info")
			}
			continue
		}
		a, alive := live[w.Name]
		if snap.present[w.Name] {
			w.missedSnapshots = 0
			delete(sp.noAgent, w.Name)
			continue
		}
		if alive {
			w.missedSnapshots = 0
		}
		if !alive || a.Kind == "" {
			// A new remote pane can appear as a bare shell while its CLI loads.
			// A snapshot taken before spawn cannot establish a subsequent exit.
			if snapshotAt.Before(w.CreatedAt) || (w.FirstTurn == "queued" &&
				(w.PaneID == "" || now.Sub(w.CreatedAt) < 45*time.Second)) {
				continue
			}
		}
		if !alive {
			if sp.isWorkerGCClosingLocked(w.Name) || !snap.answered[workerMachineID(w)] {
				continue
			}
			if w.Status != "starting" && w.Status != "failed" {
				w.missedSnapshots++
				if w.missedSnapshots < 3 {
					continue
				}
				w.missedSnapshots = 0
				sp.cancelWorkerRetryLocked(w.Name)
				delete(sp.noAgent, w.Name)
				delete(sp.workerAskedAt, w.Name)
				if err := sp.terminateWorkerLocked(w); err != nil {
					log.Printf("terminate missing worker: %v", err)
					continue
				}
				w.Ended, w.Status = true, "gone"
				sp.markWorkerDirtyLocked(w.Name)
				for _, t := range sp.st.Triggers {
					if t.Status == "queued" && len(t.Targets) == 1 && t.Targets[0] == w.Name && t.Source == "system" {
						t.Status = "ignored"
						sp.markTriggerDirtyLocked(t.ID)
					}
				}
				// Its old pane/workspace IDs may already belong to another user.
				sp.ingestLocked("worker", w.Thread, w.Name, fmt.Sprintf("worker %s exited (its herdr pane is gone).", w.Name), "", "", w.Name)
				sp.addEntryLocked("event", w.Thread, w.Name+" 已退出", w.Name, "info")
			}
			continue
		}
		if a.Kind == "" {
			since, seen := sp.noAgent[w.Name]
			if !seen {
				sp.noAgent[w.Name], since = now, now
			}
			if w.Status != "starting" && now.Sub(since) > 5*time.Second && now.Sub(w.CreatedAt) > 6*time.Second {
				noAgentChecks = append(noAgentChecks, noAgentCheck{w: w, a: a})
			}
			continue
		}
		delete(sp.noAgent, w.Name)
		if a.Session != "" && a.Session != w.Session {
			if w.AttemptID != "" && w.PaneID == a.Pane {
				if _, err := sp.db.Exec("UPDATE task_attempts SET native_session_id=? WHERE attempt_id=? AND pane_id=? AND native_session_id=''", a.Session, w.AttemptID, a.Pane); err != nil {
					log.Printf("record native session: %v", err)
					continue
				}
			}
			w.Session = a.Session
			sp.markWorkerDirtyLocked(w.Name)
			if sp.s != nil && (w.SpawnedFresh || w.CreatedBy == "" || w.CreatedBy == routerName || w.CreatedBy == "collie") {
				wKind, wMach, wSess, wPane := w.Kind, w.Machine, a.Session, w.PaneID
				go sp.s.markCollieWorkerSession(wKind, wMach, wSess, prefixKey("p:", wPane))
			}
		}
		// Keep retrying workers shielded until their scheduled retry prompt is sent and settles.
		if w.Status == "retrying" {
			if a.Status == "working" {
				w.Status = "working"
				w.IdleSince = nil
				sp.markWorkerDirtyLocked(w.Name)
				sp.wakeSubscribersLocked()
			} else if a.Status == "blocked" {
				sp.cancelWorkerRetryLocked(w.Name)
				w.Status = "blocked"
				w.PaneID = a.Pane
				sp.markWorkerDirtyLocked(w.Name)
				sp.wakeSubscribersLocked()
				fin = append(fin, finished{w: w, blocked: true})
			} else if sent := sp.workerRetrySentAt[w.Name]; !sent.IsZero() && (a.Status == "done" || a.Status == "idle") && now.Sub(sent) >= 2*time.Second {
				delete(sp.workerRetrySentAt, w.Name)
				delete(sp.workerAskedAt, w.Name)
				fin = append(fin, finished{w: w})
			}
			continue
		}
		// Keep explicit error workers parked until a new working/blocked turn starts.
		if w.Status == "error" {
			if a.Status == "working" {
				w.Status = "working"
				w.LastError = ""
				w.RetryCount = 0
				w.IdleSince = nil
				sp.markWorkerDirtyLocked(w.Name)
				sp.wakeSubscribersLocked()
			} else if a.Status == "blocked" {
				w.Status = "blocked"
				w.PaneID = a.Pane
				sp.markWorkerDirtyLocked(w.Name)
				sp.wakeSubscribersLocked()
				fin = append(fin, finished{w: w, blocked: true})
			}
			continue
		}
		// A new pane can alternate between working and done while drawing its
		// welcome screen. Keep delivery on raw readiness, but publish completion
		// only once the dispatched brief has a result.
		if w.FirstTurn == "reported" && (a.Status == "idle" || a.Status == "done") {
			w.FirstTurn, w.Status = "", a.Status
			t := now
			w.IdleSince = &t
			delete(sp.workerAskedAt, w.Name)
			sp.markWorkerDirtyLocked(w.Name)
			sp.wakeSubscribersLocked()
			continue
		}
		if w.FirstTurn == "delivered" && (a.Status == "done" || a.Status == "idle") {
			if w.PaneID != a.Pane || w.Status != "waiting" {
				w.PaneID, w.Status = a.Pane, "waiting"
				sp.markWorkerDirtyLocked(w.Name)
				sp.wakeSubscribersLocked()
			}
			fin = append(fin, finished{w: w})
			continue
		}
		a.Status = w.observedStatus(a.Status)
		prev := w.Status
		asked := sp.workerAskedAt[w.Name]
		// Waiting workers with background tasks/timers are rechecked periodically
		// until background work clears silently or a new working/blocked turn begins.
		if prev == "waiting" && (a.Status == "done" || a.Status == "idle") {
			lastChk := sp.workerBgCheckAt[w.Name]
			if lastChk.IsZero() || now.Sub(lastChk) >= sp.bgRecheckInterval() {
				sp.initWorkerRetryMapsLocked()
				sp.workerBgCheckAt[w.Name] = now
				fin = append(fin, finished{w: w, fromWaiting: true})
			}
			continue
		}
		if a.Status != prev {
			w.Status = a.Status
			w.PaneID = a.Pane
			if a.Status == "working" {
				w.IdleSince = nil
				sp.touchWorkerActivityLocked(w.Name, now, true)
			}
			sp.markWorkerDirtyLocked(w.Name)
			sp.wakeSubscribersLocked()
			switch {
			case a.Status == "blocked":
				fin = append(fin, finished{w: w, blocked: true})
			case (prev == "working" || prev == "waiting") && (a.Status == "done" || a.Status == "idle"):
				delete(sp.workerAskedAt, w.Name)
				if now.Sub(w.ReportAt) > 90*time.Second {
					fin = append(fin, finished{w: w})
				} else {
					t := now
					w.IdleSince = &t
				}
			case !asked.IsZero() && (a.Status == "done" || a.Status == "idle"):
				delete(sp.workerAskedAt, w.Name)
				if now.Sub(w.ReportAt) > 90*time.Second {
					fin = append(fin, finished{w: w})
				} else {
					t := now
					w.IdleSince = &t
				}
			}
		} else if !asked.IsZero() && (a.Status == "done" || a.Status == "idle") && now.Sub(asked) >= 5*time.Second {
			delete(sp.workerAskedAt, w.Name)
			if now.Sub(w.ReportAt) > 90*time.Second {
				fin = append(fin, finished{w: w})
			} else {
				t := now
				w.IdleSince = &t
			}
		}
	}
	if err := sp.projectOutboxLocked(); err != nil {
		log.Printf("task outbox: %v", err)
	}
	// 3. Route queued triggers to sessions: subscribed workers first (fast path), router otherwise.
	for _, t := range sp.st.Triggers {
		if t.Status != "queued" {
			continue
		}
		if t.AttemptID != "" {
			w := sp.st.Workers[t.Ref]
			if w == nil || w.Stopped || w.Ended || w.AttemptID != t.AttemptID {
				t.Status = "ignored"
				sp.markTriggerDirtyLocked(t.ID)
				continue
			}
		}
		if strings.HasPrefix(t.Key, "brief/") && t.Source == "system" {
			w := sp.st.Workers[t.Ref]
			if w == nil || t.Key != "brief/"+w.AttemptID || w.Stopped || w.Ended {
				t.Status = "ignored"
				sp.markTriggerDirtyLocked(t.ID)
				continue
			}
			if w.DeliveryPending {
				continue
			}
			if w.FirstTurn != "queued" {
				t.Status = "delivered"
				t.Targets = nil
				sp.markTriggerDirtyLocked(t.ID)
				continue
			}
		}
		if len(t.Targets) == 0 {
			if t.Source != "worker" && t.Source != "chat" {
				if th := sp.st.Threads[t.Thread]; th != nil {
					for _, sub := range th.Subscribers {
						if w := sp.st.Workers[sub]; w != nil && !w.Ended && sub != t.From {
							t.Targets = append(t.Targets, sub)
						}
					}
				}
			}
			if len(t.Targets) == 0 {
				t.Targets = []string{routerName}
			}
		}
		for _, target := range t.Targets {
			deliveries[target] = append(deliveries[target], t)
		}
	}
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
		sp.routerAskedAt = time.Time{}
		sp.lastRouter = nil
	}
	sp.mu.Unlock()

	for _, r := range reconcile {
		sp.reconcileHibernatingWorker(ctx, r.name, r.alive, now)
	}
	for _, nc := range noAgentChecks {
		if alive, why := sp.s.checkPaneLiveness(ctx, nc.a.Pane, nc.w.Kind, nc.w.Session, nc.w.Cwd, nc.a.Title, now.Add(-60*time.Second)); alive {
			log.Printf("worker %s: kept alive across transient no-agent frame (%s)", nc.w.Name, why)
			sp.mu.Lock()
			delete(sp.noAgent, nc.w.Name)
			sp.mu.Unlock()
			continue
		}
		sp.mu.Lock()
		w := nc.w
		if !w.Ended && sp.st.Workers[w.Name] == w {
			sp.cancelWorkerRetryLocked(w.Name)
			delete(sp.noAgent, w.Name)
			delete(sp.workerAskedAt, w.Name)
			if err := sp.terminateWorkerLocked(w); err != nil {
				log.Printf("terminate failed worker: %v", err)
				sp.mu.Unlock()
				continue
			}
			w.Ended, w.Status, w.PaneID = true, "failed", nc.a.Pane
			sp.markWorkerDirtyLocked(w.Name)
			for _, t := range sp.st.Triggers {
				if t.Status == "queued" && len(t.Targets) == 1 && t.Targets[0] == w.Name {
					t.Status = "ignored"
					sp.markTriggerDirtyLocked(t.ID)
				}
			}
			dead = append(dead, w)
			sp.wakeSubscribersLocked()
		}
		sp.mu.Unlock()
	}
	for _, f := range fin {
		sp.workerSettled(ctx, f.w, f.blocked, f.fromWaiting)
	}
	for _, w := range dead {
		sp.workerDead(ctx, w)
	}

	// 4. Deliver batches to free sessions (deliver human router messages first so
	// slow remote worker RPCs never add latency ahead of chat:main replies).
	targets := make([]string, 0, len(deliveries))
	for target := range deliveries {
		targets = append(targets, target)
	}
	routerHasHuman := len(fromHuman(deliveries[routerName])) > 0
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
	for _, target := range targets {
		sp.mu.Lock()
		wk := sp.st.Workers[target]
		engine := wk != nil && structuredDriver(wk.Driver)
		workerPane := wk != nil && wk.usesWorkerPane() && !wk.Ended && !wk.Stopped
		sp.mu.Unlock()
		if engine {
			continue
		}
		list := sp.recoveryBatch(deliveries[target])
		if target == routerName && (routerLaunching || sp.handingOver() || sp.dreaming()) {
			continue
		}
		a, alive := live[target]
		if !alive || (target != routerName && !workerPane) {
			if target == routerName {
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
		if target == routerName && a.Status == "blocked" {
			sp.trustOwnDir(ctx, a.Pane)
		}
		sp.mu.Lock()
		recentlyAnswered := !sp.lastAnswer[a.Pane].IsZero() && now.Sub(sp.lastAnswer[a.Pane]) < 2*time.Second
		sp.mu.Unlock()
		if (a.Status == "blocked" && !recentlyAnswered) || a.Status == "starting" || (!a.Ready && a.Status == "unknown") {
			continue
		}
		sp.mu.Lock()
		awaitFirstIdle := (target == routerName && sp.routerFresh) || (target != routerName && sp.workerAskedAt[target].IsZero())
		sp.mu.Unlock()
		if awaitFirstIdle && a.Status != "idle" && a.Status != "done" {
			continue
		}
		if a.Status == "working" && target == routerName {
			if isRouterEnginePane(a.Pane) {
				continue
			}
			if list = fromHuman(list); len(list) == 0 {
				continue
			}
		}
		if target == routerName && !sp.routerReady(ctx, a) {
			continue
		}
		sp.deliver(ctx, target, a.Pane, list, a.Session)
	}

	if a, ok := live[routerName]; ok && (a.Status == "done" || a.Status == "idle") {
		sp.routerSettled(ctx, a.Pane)
	}
	sp.checkHandover(ctx, live, len(deliveries[routerName]) > 0)
	sp.checkDream(ctx, live, len(deliveries[routerName]) > 0)

	// 5. Standalone session notifications, low-quota alerts & idle worker GC.
	sp.watchStandaloneSessions(ctx)
	sp.checkQuotaAlerts(ctx)
	sp.maybeRunWorkerGC(parent, live, snap.answered, now)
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
	if w != nil && !w.Ended && (w.LaunchPending || w.Status == "starting" || time.Since(w.CreatedAt) < 2*time.Minute ||
		w.missedSnapshots > 0 || !answered[workerMachineID(w)]) {
		return
	}
	for _, t := range list {
		if t.AttemptID != "" || t.Source == "system" && t.From == routerName && len(t.Targets) == 1 && t.Targets[0] == target {
			t.Status = "ignored"
			sp.markTriggerDirtyLocked(t.ID)
			continue
		}
		t.Targets = replace(t.Targets, target, routerName)
		sp.markTriggerDirtyLocked(t.ID)
	}
	sp.wakeSubscribersLocked()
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
		sp.requestMu.Lock()
		defer sp.requestMu.Unlock()
		list = sp.pendingWakes(list)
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
		sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
	}
	if len(list) == 0 {
		return
	}
	sp.mu.Lock()
	fresh := target == routerName && sp.routerFresh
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
		if fresh {
			b.WriteString(sp.sessionStart())
			b.WriteString("\n")
		}
		if len(list) == 1 {
			b.WriteString("[collie] 1 new event\n")
		} else {
			fmt.Fprintf(&b, "[collie] %d new events (batched)\n", len(list))
		}
		for _, t := range list {
			fmt.Fprintf(&b, "\n[%s · %s · %s", t.At.Format("15:04"), t.Thread, t.Source)
			if t.From != "" {
				fmt.Fprintf(&b, " · from %s", t.From)
			}
			if t.Action == "candidate" {
				b.WriteString(" · candidate (act only if a rule or memory says so; otherwise stay silent)")
			}
			b.WriteString("]\n")
			text := strings.TrimSpace(t.Text)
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
		if _, m := split(pane); m != "" {
			sp.writeMessages()
			_, _ = sp.pushRouterToNode(ctx, m)
		}
		b.WriteString("\nReply via `collie reply` (`--interim` for brief dispatch/progress acks). IMPORTANT: For any substantive answer, explanation, or result report, DO NOT output flat plain-text walls — pass rich Markdown via `collie reply - <<'EOF'`: highlight core conclusions & key numbers with `**bold**`, separate sections with `###` headings or `- ` bullet points, and ALWAYS format multi-row comparisons as standard GFM tables (`| 列1 | 列2 |` + `|---|---|`, using ASCII `|`, never bare `｜`).")
	} else {
		// Deliver clean, untruncated instructions to workers without internal `#tXXX` trigger headers!
		for i, t := range list {
			if i > 0 {
				b.WriteString("\n\n---\n\n")
			}
			text := strings.TrimSpace(t.Text)
			if !structuredDriver(contextWorker.Driver) && t.Source != "system" && !strings.HasPrefix(text, "You are worker ") {
				b.WriteString("[Collie 补充指令]\n")
			}
			b.WriteString(text)
		}
	}

	var packetKey string
	if sp.db != nil && (target == routerName || contextWorker.AttemptID != "") {
		session := ""
		if len(nativeSession) > 0 {
			session = nativeSession[0]
		}
		d, e := sp.memoryDelivery(target, pane, session, list, contextWorker, fresh || firstBrief, b.String())
		if e != nil {
			log.Printf("resolve prompt memory: %v", e)
			return
		}
		packet, e := sp.prepareMemory(d)
		if e != nil {
			log.Printf("prepare prompt memory: %v", e)
			return
		}
		b.WriteString(packet.Text)
		packetKey = d.key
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
	firstAttempt := firstBrief && contextWorker.AttemptID != ""
	if structuredDriver(contextWorker.Driver) {
		err = sp.engineSend(ctx, contextWorker, packetKey, list[0].ID, b.String(), firstAttempt)
	} else if firstAttempt {
		if pane != contextWorker.PaneID {
			return
		}
		err = sp.deliverBrief(ctx, contextWorker, b.String())
	} else if target == routerName {
		if isRouterEnginePane(pane) {
			err = sp.sendRouterEngine(ctx, b.String(), list, routerWake)
		} else {
			err = sp.promptRouter(ctx, pane, b.String(), list, routerWake)
		}
	} else {
		err = sp.s.herdr.Prompt(ctx, pane, b.String())
	}
	var he *HerdrError
	if err != nil && (errors.Is(err, errRouterEngineBusy) || (errors.As(err, &he) && (he.Code == "agent_blocked" || he.Code == "agent_not_ready"))) {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if err != nil {
		log.Printf("deliver to %s: %v", target, err)
		var rejection *engineHTTPError
		if structuredDriver(contextWorker.Driver) && errors.As(err, &rejection) && rejection.status >= 400 && rejection.status < 500 {
			// This durable operation was rejected. Replaying its ID can only
			// return the same result, so surface it and release the queue.
			if cur := sp.st.Workers[target]; cur != nil && cur.AttemptID == contextWorker.AttemptID && cur.engineRef() == contextWorker.engineRef() && !cur.Ended && !cur.Stopped {
				if e := sp.failEngineOperationLocked(cur, "send_rejected", err); e != nil {
					log.Printf("record rejected engine delivery: %v", e)
					return
				}
				if firstAttempt {
					cur.FirstTurn = ""
					sp.markWorkerDirtyLocked(target)
				}
			}
			for _, t := range list {
				t.Targets = remove(t.Targets, target)
				if len(t.Targets) == 0 {
					t.Status = "ignored"
				}
				sp.markTriggerDirtyLocked(t.ID)
			}
		}
		return
	}
	if packetKey != "" && !firstAttempt {
		if e := sp.acknowledgeMemory(packetKey, workerMemorySession(contextWorker)); e != nil {
			log.Printf("acknowledge prompt memory: %v", e)
		}
	}
	if fresh {
		sp.routerFresh = false
	}
	if target == routerName {
		sp.routerStep = ""
		sp.cancelRouterRetryLocked()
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

func (sp *Super) workerDead(ctx context.Context, w *Worker) {
	tail := ""
	if w.PaneID != "" {
		if res, err := sp.s.herdr.Read(ctx, w.PaneID, "recent_unwrapped", "text", 40); err == nil {
			var keep []string
			for _, l := range strings.Split(res.Text, "\n") {
				if l = strings.TrimRight(l, " \r"); strings.TrimSpace(l) != "" {
					keep = append(keep, l)
				}
			}
			if len(keep) > 12 {
				keep = keep[len(keep)-12:]
			}
			tail = strings.Join(keep, "\n")
		}
	}
	if w.WorkspaceID != "" {
		_ = sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": w.WorkspaceID}, nil)
	}
	why := deathReason(tail)
	if len([]rune(why)) > 200 {
		why = string([]rune(why)[:200]) + "…"
	}
	log.Printf("worker %s: no agent in its pane %s (status=%s); why=%q", w.Name, w.PaneID, w.Status, why)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w.Status = "failed"
	sp.st.recordWorkerStart(w, "failed", firstNonEmpty(why, firstLine(tail)))
	if why != "" {
		w.Note = why
	}
	sp.markWorkerDirtyLocked(w.Name)
	sp.markKVDirtyLocked("worker_starts")
	sp.ingestLocked("worker", w.Thread, w.Name, fmt.Sprintf(
		"worker %s failed: %s isn't running in its pane (it never started, or exited early). Last lines on its screen:\n%s\nFix the cause (pass `--arg` flags to `collie spawn`, switch to another agent on that computer, or use `collie exec --machine %s` if no agent CLI on that computer can start) or tell the human.",
		w.Name, w.Kind, tail, firstNonEmpty(w.Machine, "hub")), "", "", w.Name)
	msg := w.Name + " 的 " + w.Kind + " 没有跑起来（或异常退出）"
	if why != "" {
		msg += "：" + why
	}
	sp.addEntryLocked("event", w.Thread, msg, w.Name, "error")
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func deathReason(screen string) string {
	lines := diagnosticLines(screen)
	var loose string
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if shellProfileNoise.MatchString(t) {
			continue
		}
		low := strings.ToLower(t)
		if strings.Contains(low, "error:") || strings.HasPrefix(low, "error ") || strings.HasPrefix(low, "fatal") || strings.Contains(low, "panic:") ||
			strings.Contains(low, "command not found") || strings.Contains(low, "no such file") || strings.Contains(low, "not recognized as") {
			if i+1 < len(lines) {
				next := strings.TrimSpace(lines[i+1])
				nlow := strings.ToLower(next)
				if next != "" && !strings.HasPrefix(nlow, "at ") && !strings.HasPrefix(nlow, "ps ") &&
					!strings.HasPrefix(nlow, "(base)") && !strings.HasPrefix(nlow, "node.js ") &&
					!strings.HasSuffix(next, ">") && !strings.HasSuffix(next, "$") && len(next) < 80 {
					return t + " " + next
				}
			}
			return t
		}
		if loose == "" && strings.Contains(low, "error") {
			loose = t
		}
	}
	return loose
}

func (sp *Super) workerSettled(ctx context.Context, w *Worker, blocked, fromWaiting bool) {
	sp.mu.Lock()
	snapshot := *w
	sp.mu.Unlock()
	if !blocked && snapshot.FirstTurn == "reported" {
		return
	}
	first := !blocked && snapshot.FirstTurn == "delivered"
	if blocked && sp.answerTrust(ctx, snapshot.PaneID, snapshot.Cwd) {
		log.Printf("worker %s: trusted its folder %s", w.Name, w.Cwd)
		return
	}
	var summary string
	if first {
		summary = sp.firstWorkerReply(ctx, &snapshot)
	} else {
		summary = sp.lastAssistant(ctx, &snapshot)
	}
	var apiErr workerAPIError
	if !blocked {
		apiErr = sp.detectWorkerAPIError(ctx, &snapshot, summary)
	}
	var bgWaiting bool
	if !blocked && apiErr.Message == "" && snapshot.PaneID != "" && sp.s != nil && sp.s.herdr != nil {
		if rr, err := sp.s.herdr.Read(ctx, snapshot.PaneID, "detection", "text", 0); err == nil && hasBackground(rr.Text) {
			bgWaiting = true
		}
	}
	var choices string
	if blocked && snapshot.PaneID != "" {
		choices = sp.choicesText(ctx, snapshot.PaneID)
	}

	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w.Ended || sp.st.Workers[w.Name] != w || (first && w.FirstTurn != "delivered") {
		return
	}
	if blocked {
		if w.AttemptID != "" && w.ApprovalID != "" {
			return
		}
		sp.cancelWorkerRetryLocked(w.Name)
		if w.FirstTurn != "" {
			sp.st.recordWorkerStart(w, "blocked", "")
			sp.markKVDirtyLocked("worker_starts")
		}
		sp.markWorkerDirtyLocked(w.Name)
		sp.ingestLocked("worker", w.Thread, w.Name,
			fmt.Sprintf("worker %s is BLOCKED on a dialog in its terminal (the human also sees it as a card in chat). Screen:\n%s%s\nIf the answer follows from what the human asked, or is routine, answer it yourself: `collie answer %s <choice>`. Leave it to the human only when it is theirs to decide (see ROUTER.md).", w.Name, summary, choices, w.Name), "", "", w.Name)
		sp.addEntryLocked("event", w.Thread, w.Name+" 等你确认", w.Name, "blocked")
		return
	}
	if apiErr.Message != "" {
		if first {
			w.FirstTurn = ""
			delete(sp.workerAskedAt, w.Name)
		}
		waits := sp.retryWaits()
		if apiErr.Retryable && w.RetryCount < len(waits) {
			wait := waits[w.RetryCount]
			w.RetryCount++
			w.Status = "retrying"
			w.LastError = apiErr.Message
			w.IdleSince = nil
			log.Printf("worker %s: transient API error (%d/%d), auto-retrying in %s: %s", w.Name, w.RetryCount, len(waits), wait, apiErr.Message)
			sp.scheduleWorkerRetryLocked(w.Name, wait, apiErr.Message)
			sp.markWorkerDirtyLocked(w.Name)
			sp.wakeSubscribersLocked()
			return
		}
		sp.failWorkerAPIErrorLocked(w, apiErr.Message, summary, w.RetryCount)
		return
	}
	if bgWaiting {
		sp.initWorkerRetryMapsLocked()
		w.Status = "waiting"
		w.IdleSince = nil
		sp.workerBgCheckAt[w.Name] = time.Now()
		sp.markWorkerDirtyLocked(w.Name)
		sp.wakeSubscribersLocked()
		return
	}
	if fromWaiting {
		delete(sp.workerBgCheckAt, w.Name)
		if time.Since(w.ReportAt) <= 90*time.Second {
			w.Status = "done"
			now := time.Now()
			w.IdleSince = &now
			sp.markWorkerDirtyLocked(w.Name)
			sp.wakeSubscribersLocked()
			return
		}
	}
	if first {
		if summary == "" {
			return
		}
		w.FirstTurn, w.Status = "", "done"
		delete(sp.workerAskedAt, w.Name)
		sp.st.recordWorkerStart(w, "replied", "")
		sp.markKVDirtyLocked("worker_starts")
	} else {
		w.Status = "done"
	}
	now := time.Now()
	w.IdleSince = &now
	w.LastError = ""
	w.RetryCount = 0
	sp.markWorkerDirtyLocked(w.Name)
	sp.cancelWorkerRetryLocked(w.Name)
	if w.AttemptID != "" && summary != "" {
		a, err := sp.ledger.GetAttempt(w.AttemptID)
		if err == nil {
			_, err = sp.recordReportLocked(a, summary, "native-"+hashToken(summary))
		}
		if err != nil {
			log.Printf("native worker report: %v", err)
		}
		return
	}
	sp.ingestLocked("worker", w.Thread, w.Name,
		fmt.Sprintf("worker %s finished a turn. Last message:\n%s", w.Name, summary), "", "", w.Name)
	sp.addEntryLocked("event", w.Thread, w.Name+" 完成了一轮", w.Name, "done")
}

// Ask the pane owner for a final transcript message belonging to this dispatch.
func (sp *Super) firstWorkerReply(ctx context.Context, w *Worker) string {
	brief := w.briefHeader()
	pane, machine := split(w.PaneID)
	if machine == "" {
		return sp.s.workerReply(ctx, pane, brief, sp.transcripts)
	}
	c, err := sp.s.herdr.Client(machine)
	if err != nil {
		return ""
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://node/api/panes/"+url.PathEscape(pane)+"/last?worker_brief="+url.QueryEscape(brief), nil)
	resp, err := c.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var out struct {
		Reply *string `json:"worker_reply"`
		User  string  `json:"user"`
		Text  string  `json:"text"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil {
		return ""
	}
	if out.Reply != nil {
		return *out.Reply
	}
	// Older nodes return a user/reply pair or a bare screen. Confirm the
	// phase using their existing transcript endpoint before accepting a pair.
	if firstLine(out.User) != brief || w.Session == "" || out.Text == "" {
		return ""
	}
	query := url.Values{"kind": {w.Kind}, "session": {w.Session}, "cwd": {w.Cwd}}
	req, _ = http.NewRequestWithContext(ctx, "GET", "http://node/api/transcript?"+query.Encode(), nil)
	legacy, err := c.Do(req)
	if err != nil {
		return ""
	}
	defer legacy.Body.Close()
	var page struct {
		Messages []*Message `json:"messages"`
	}
	if json.NewDecoder(legacy.Body).Decode(&page) == nil && len(page.Messages) > 0 {
		last := page.Messages[len(page.Messages)-1]
		if last.Text == out.Text {
			return last.finalReply()
		}
	}
	return ""
}

func (sp *Super) lastAssistant(ctx context.Context, w *Worker) string {
	if pane, machine := split(w.PaneID); machine != "" {
		if c, err := sp.s.herdr.Client(machine); err == nil {
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://node/api/panes/"+url.PathEscape(pane)+"/last", nil)
			if resp, err := c.Do(req); err == nil {
				var out struct {
					Text string `json:"text"`
				}
				json.NewDecoder(resp.Body).Decode(&out)
				resp.Body.Close()
				if out.Text != "" {
					return clip(out.Text, 1200)
				}
			}
		}
	} else if w.PaneID != "" {
		var info struct {
			Agent agentDetail `json:"agent"`
		}
		if sp.s.herdr.Call(ctx, "agent.get", map[string]any{"target": w.Name}, &info) == nil {
			if tr := sp.s.transcriptFor(w.Name, w.PaneID, info.Agent, sp.transcripts); tr != nil {
				tr.update()
				msgs := tr.view()
				for i := len(msgs) - 1; i >= 0; i-- {
					if msgs[i].Kind == "assistant" {
						return clip(msgs[i].Text, 1200)
					}
				}
			}
		}
		if res, err := sp.s.herdr.Read(ctx, w.PaneID, "detection", "text", 0); err == nil {
			return tailLines(res.Text, 14)
		}
	}
	return "(no output captured)"
}

// ---------------------------------------------------------------- recall

func (sp *Super) Show(id string) (string, bool) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var b strings.Builder
	if t := sp.st.trigger(id); t != nil {
		fmt.Fprintf(&b, "trigger %s\nsource: %s  thread: %s  from: %s  at: %s  status: %s  action: %s\n", t.ID, t.Source, t.Thread, t.From, t.At.Format(time.RFC3339), t.Status, t.Action)
		if t.Ref != "" {
			fmt.Fprintf(&b, "ref: %s\n", t.Ref)
		}
		fmt.Fprintf(&b, "\n%s\n", t.Text)
		return b.String(), true
	}
	if th := sp.st.Threads[id]; th != nil {
		fmt.Fprintf(&b, "thread %s\nsubscribers: %s\nrecent triggers:\n", th.ID, strings.Join(th.Subscribers, ", "))
		ids := th.Triggers
		if len(ids) > 15 {
			ids = ids[len(ids)-15:]
		}
		for _, tid := range ids {
			if t := sp.st.trigger(tid); t != nil {
				fmt.Fprintf(&b, "  %s %s: %s\n", t.At.Format("01-02 15:04"), t.Source, clip(firstLine(t.Text), 100))
			}
		}
		return b.String(), true
	}
	if w, err := sp.lookupWorkerLocked(id); err == nil && w != nil {
		fmt.Fprintf(&b, "worker %s (%s)\nstatus: %s  thread: %s  pane: %s  cwd: %s\ncreated: %s by %s\n", w.Name, w.Kind, w.Status, w.Thread, w.PaneID, w.Cwd, w.CreatedAt.Format("01-02 15:04"), w.CreatedBy)
		if w.Identity != nil {
			raw, _ := json.Marshal(w.Identity)
			fmt.Fprintf(&b, "identity: %s\n", raw)
		}
		fmt.Fprintf(&b, "\ntask:\n%s\n", w.Task)
		if w.LastReport != "" {
			fmt.Fprintf(&b, "\nlast report (%s):\n%s\n", w.ReportAt.Format("01-02 15:04"), w.LastReport)
		}
		if sp.db != nil && w.AttemptID != "" {
			var raw []byte
			var packet ContextPacket
			if sp.db.QueryRow("SELECT packet FROM context_packets WHERE packet_key=?", "brief/"+w.AttemptID).Scan(&raw) == nil && json.Unmarshal(raw, &packet) == nil && len(packet.Reasons) > 0 {
				fmt.Fprintf(&b, "\ncontext %d/%d: %s\n", packet.Tokens, packet.Budget, strings.Join(packet.Reasons, ", "))
			}
		}
		if w.Note != "" {
			fmt.Fprintf(&b, "\nnote: %s\n", w.Note)
		}
		if structuredDriver(w.Driver) {
			b.WriteString(sp.showEngine(*w))
			return b.String(), true
		}
		if w.historicalPTY {
			return b.String(), true
		}
		fmt.Fprintf(&b, "\nterminal: herdr agent read %s --source recent-unwrapped --lines 80\n", w.Name)
		return b.String(), true
	}
	return "", false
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
	var st PaneState
	if opts.details && sp.s != nil && sp.s.herdr != nil {
		lctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		st = sp.s.state(lctx)
		cancel()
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
	b.WriteString("machines (pass the id or name to `collie spawn -machine`; avoid agents marked UNAVAILABLE/EXHAUSTED):\n")
	mByID := map[string]*Machine{}
	for i := range machines {
		m := &machines[i]
		mByID[m.ID] = m
		state := "online"
		have := m.Agents
		if m.Local {
			have = localAgents(sp.s.home, false)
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
		if !opts.details {
			fmt.Fprintf(&b, "  %s %s %s %s %s\n", id, state, m.Name, ag, sp.s.machineQuotaBrief(m.ID, sp.quotaModelsLocked(m.ID, nil)))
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
		if q := sp.s.machineQuotaBrief(m.ID, sp.quotaModelsLocked(m.ID, st.Agents)); q != "" {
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
					if !m.Online && len(localAgents(sp.s.home, false)) == 0 {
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
	for _, a := range st.Agents {
		if a.Name == routerName {
			continue
		}
		if w := sp.st.Workers[a.Name]; w != nil && !w.Ended {
			continue
		}
		meta := findMeta(a.Kind, a.Machine, a.Session, "p:"+a.PaneID)
		if meta != nil && (meta.Deleted || meta.Archived) {
			continue
		}
		if ck := canonicalSessionKey(a.Kind, a.Machine, a.Session); ck != "" {
			seenSess[ck] = true
		}
		title := strings.TrimSpace(a.Topic)
		if meta != nil && strings.TrimSpace(meta.Title) != "" {
			title = strings.TrimSpace(meta.Title)
		}
		if title == "" {
			title = firstNonEmpty(a.WorkspaceLabel, a.Name)
		}
		mLabel := "hub"
		if a.Machine != "" {
			if m := mByID[a.Machine]; m != nil && m.Name != "" {
				mLabel = m.Name
			} else {
				mLabel = a.Machine
			}
		}
		fmt.Fprintf(&b, "  %-32s %-8s %-8s @%-8s title=%q  cwd=%s\n", a.PaneID, a.Kind, a.Status, mLabel, clip(title, 40), a.Cwd)
		sessCount++
		if sessCount >= 18 {
			break
		}
	}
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

package collie

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Server) superRoutes(mux *http.ServeMux) {
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	api("GET /api/super", s.superSnapshot)
	api("GET /api/super/events", s.superEvents)
	api("GET /api/super/worker/{name}", s.superWorkerDetail)
	api("GET /api/super/eval", s.superEval)
	api("GET /api/super/ledger/pending", s.ledgerPending)
	api("GET /api/super/ledger/storage", s.ledgerStorage)
	api("POST /api/super/ledger/storage", s.ledgerStorage)
	api("GET /api/super/ledger/events", s.ledgerEvents)
	api("POST /api/super/ledger/rework", s.reviewTask)
	api("POST /api/super/ledger/accept-stale", s.acceptStaleTasks)
	api("POST /api/super/say", s.superSay)
	api("POST /api/super/reply", s.superReply)
	api("POST /api/super/dismiss", s.superDismiss)
	api("POST /api/super/dismiss-all", s.superDismissAll)
	api("POST /api/super/spawn", s.superSpawn)
	api("POST /api/super/send", s.superSend)
	api("OPTIONS /api/super/send", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Collie-Send-Receipts", "1")
		w.Header().Set("X-Collie-If-Busy", "1")
		w.WriteHeader(http.StatusNoContent)
	})
	api("PUT /api/super/sends/{id}", s.sidebarReceipt)
	api("GET /api/super/sends/{id}", s.sidebarReceipt)
	api("POST /api/super/report", s.superReport)
	api("POST /api/super/tasks/{task}/{decision}", s.reviewTask)
	api("POST /api/super/requests/{id}/{action}", s.decideRequest)
	api("POST /api/super/subscribe", s.superSubscribe)
	api("POST /api/super/stop", s.superStop)
	api("POST /api/super/answer", s.superAnswer)
	api("GET /api/super/show/{id}", s.superShow)
	api("GET /api/super/list", s.superList)
	api("GET /api/super/triggers", s.superTriggers)
	api("POST /api/super/queue/cancel/{id}", s.cancelFollowup)
	api("GET /api/super/timers", s.superTimers)
	api("POST /api/super/timers", s.superAddTimer)
	api("PATCH /api/super/timers/{id}", s.superUpdateTimer)
	api("POST /api/super/timers/{id}/delete", s.superDeleteTimer)
	api("GET /api/super/settings", s.superSettings)
	api("POST /api/super/settings", s.superSaveSettings)
	api("PUT /api/super/settings", s.superSaveSettings)
	api("POST /api/super/seen", s.superSeen)
	api("GET /api/super/lark", s.superLark)
	api("POST /api/super/notify/test", s.superTestNotify)
	api("GET /api/super/earlier", s.superEarlier)
	api("GET /api/super/memory", s.superMemory)
	api("POST /api/super/memory", s.superSaveMemory)
	api("POST /api/super/memory/delete", s.superDeleteMemory)
	api("POST /api/super/skills", s.superSaveSkill)
	api("POST /api/super/skills/delete", s.superDeleteSkill)
	api("POST /api/super/dream", s.superDream)
	api("POST /api/super/router/restart", s.superRestartRouter)
	api("POST /api/super/router/interrupt", s.superInterruptRouter)
	api("POST /api/super/exec", s.superExec)
	mux.HandleFunc("POST /hooks/{source}", s.webhook)
}

var leadingTriggerRefRe = regexp.MustCompile(`^#?t\d+\s*(?:[：:·—-]\s*|\s+)`)

func stripLeadingTriggerRef(s string) string {
	return strings.TrimSpace(leadingTriggerRefRe.ReplaceAllString(strings.TrimSpace(s), ""))
}

type routerView struct {
	Alive   bool   `json:"alive"`
	Status  string `json:"status"`
	PaneID  string `json:"pane_id,omitempty"`
	Driver  string `json:"driver,omitempty"`
	Kind    string `json:"kind"`
	Machine string `json:"machine,omitempty"`
	// How full its context is (percent), and when it rotates to a fresh session.
	Context  int  `json:"context,omitempty"`
	RotateAt int  `json:"rotate_at"`
	Handover bool `json:"handover,omitempty"`
	Dreaming bool `json:"dreaming,omitempty"`
	// It has already replied this turn, and is only wrapping up (memory…).
	ChatEntries []string   `json:"chat_entries"` // human entries delivered in the active main-chat turn
	Replied     bool       `json:"replied,omitempty"`
	Activity    string     `json:"activity,omitempty"`
	Plan        []PlanStep `json:"plan,omitempty"`
	StartedAt   int64      `json:"started_at,omitempty"`
	// The model and effort it runs with ("" = the agent's own default), and
	// whether the settings have changed since it started.
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Pending bool   `json:"pending,omitempty"`
}

type superView struct {
	WakeWait *wakeWait         `json:"wake_wait,omitempty"`
	Roles    []RoleProfile     `json:"roles"`
	Delivery map[string]string `json:"delivery,omitempty"` // human entry ID -> router trigger status
	Router   routerView        `json:"router"`
	Entries  []*Entry          `json:"entries"`
	Earlier  bool              `json:"earlier,omitempty"` // older chat than Entries: /api/super/earlier
	// Pending: Collie's --opt / --check messages in chat:main still waiting on the human.
	Pending []PendingItem `json:"pending"`
	Workers []*Worker     `json:"workers"`
	Queued  int           `json:"queued"`
	// QueuedRouter: those waiting for Collie itself, not for a worker.
	QueuedRouter int `json:"queued_router"`
	// Follow: the next time Collie set itself to look at something again.
	Follow *followView `json:"follow,omitempty"`
}

type followView struct {
	Next     time.Time `json:"next"`
	NextText string    `json:"next_text"` // what it will look at then
}

func (s *Server) superState(ctx context.Context) superView {
	sp := s.sup
	live, _ := sp.liveAgents(ctx)
	return s.superStateWithLive(live)
}

type routerPendingCheck struct {
	run      [2]string
	settings Settings
}

func (s *Server) superStateWithLive(live map[string]liveAgent) superView {
	v, needDB, pending := s.buildSuperViewLocked(live)
	v.WakeWait = s.sup.wakeWait(time.Now())
	if pending != nil && v.Router.Alive {
		wantEffort := s.clampEffortFor(pending.settings.RouterMachine, pending.settings.RouterKind, pending.settings.RouterModel, pending.settings.RouterEffort)
		wantM := pending.settings.RouterMachine
		v.Router.Pending = pending.run != [2]string{pending.settings.RouterModel, wantEffort} ||
			kinds[v.Router.Kind] != kinds[pending.settings.RouterKind] ||
			(wantM != "" && v.Router.Machine != wantM)
	}
	if needDB {
		s.sup.fillEntryKindsFromStore(s.sup.readDB(), v.Entries)
	}
	return v
}

func (s *Server) buildSuperViewLocked(live map[string]liveAgent) (superView, bool, *routerPendingCheck) {
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	v := superView{Router: routerView{Kind: sp.st.Settings.RouterKind, Machine: sp.st.Settings.RouterMachine, Status: "asleep"}}
	v.Roles = sp.st.Settings.Roles
	if a, ok := live[routerName]; ok && !sp.routerLaunching {
		_, rm := split(a.Pane)
		driver := ""
		if isRouterEnginePane(a.Pane) && sp.routerEngine != nil {
			driver = sp.routerEngine.Driver
		}
		v.Router = routerView{Alive: true, Status: a.Status, PaneID: a.Pane, Driver: driver, Kind: a.Kind, Machine: rm}
		if asked := sp.routerAskedAt; a.Status == "working" && !asked.IsZero() {
			for i := len(sp.st.Entries) - 1; i >= 0 && !sp.st.Entries[i].At.Before(asked); i-- {
				e := sp.st.Entries[i]
				if e.Role == "user" {
					v.Router.Replied = false
					break
				}
				if e.Role == "collie" {
					if e.Interim {
						// Interim progress acks explicitly mean Collie is still mid-turn!
						continue
					}
					// If Collie continued running Router commands (`list`/`show`/`send`/`spawn`)
					// after an early acknowledgment, it is still actively executing the turn.
					v.Router.Replied = sp.routerStep == "" || sp.routerStepAt.Before(e.At)
					break
				}
			}
		}
		if a.Status == "working" && !v.Router.Replied {
			// NEVER fall back to `a.Title` (`TerminalTitle`): in Codex CLI, `TerminalTitle`
			// is permanently set to the session's VERY FIRST turn summary (e.g. "创建侧栏会话 skill"),
			// NOT the current turn's live action! Only surface genuine current-turn `routerStep`s.
			if sp.routerStep != "" && (sp.routerAskedAt.IsZero() || !sp.routerStepAt.Before(sp.routerAskedAt)) && time.Since(sp.routerStepAt) < 2*time.Minute {
				v.Router.Activity = sp.routerStep
			}
			if len(sp.routerPlan) > 0 {
				v.Router.Plan = clonePlanSteps(sp.routerPlan)
			}
			if sp.routerTurnStartedAt > 0 {
				v.Router.StartedAt = sp.routerTurnStartedAt
			} else if !sp.routerAskedAt.IsZero() {
				v.Router.StartedAt = sp.routerAskedAt.UnixMilli()
			}
		}
	} else if sp.routerLaunching {
		v.Router.Status = "starting"
		if a, ok := live[routerName]; ok {
			v.Router.PaneID = a.Pane
			_, v.Router.Machine = split(a.Pane)
			if a.Status == "blocked" {
				v.Router.Status = "blocked"
			}
		}
	}
	v.Router.ChatEntries = []string{}
	if !sp.routerAskedAt.IsZero() && sp.routerAskedChat {
		for _, t := range sp.lastRouter {
			if t != nil && t.Source == "chat" && normalizeThreadID(t.Thread) == mainThread && t.Ref != "" {
				v.Router.ChatEntries = append(v.Router.ChatEntries, t.Ref)
			}
		}
	}
	v.Router.Context, v.Router.RotateAt, v.Router.Handover = sp.routerUsage.Pct(), sp.rotateAtLocked(), sp.handover != nil
	v.Router.Dreaming = sp.dream != nil
	st := sp.st.Settings
	v.Router.Model, v.Router.Effort = st.RouterModel, st.RouterEffort
	var pendingCheck *routerPendingCheck
	if run := sp.routerRunLocked(); run != nil && v.Router.Alive {
		v.Router.Model, v.Router.Effort = run[0], run[1]
		pendingCheck = &routerPendingCheck{run: *run, settings: st}
	}
	if sp.dream != nil {
		v.Router.Status = "dreaming"
	}
	es := sp.st.Entries
	if len(es) > superSnapshotEntriesLimit {
		es = es[len(es)-superSnapshotEntriesLimit:]
		v.Earlier = true
	}
	v.Entries = make([]*Entry, 0, len(es))
	for _, e := range es {
		cp := *e
		if e.Re != nil {
			re := *e.Re
			re.Text = clipRunes(re.Text, superSnapshotQuoteMaxRunes)
			cp.Re = &re
		}
		v.Entries = append(v.Entries, &cp)
	}
	needDB := sp.fillEntryKindsInMemoryLocked(v.Entries)
	v.Pending = sp.pendingLocked(time.Now())
	if v.Pending == nil {
		v.Pending = []PendingItem{}
	}
	v.Workers = []*Worker{}
	var endedWorkers []*Worker
	for _, w := range sp.st.Workers {
		if !w.Ended {
			v.Workers = append(v.Workers, enrichWorkerView(w))
		} else if time.Since(w.CreatedAt) < 14*24*time.Hour {
			endedWorkers = append(endedWorkers, enrichWorkerView(w))
		}
	}
	sort.Slice(endedWorkers, func(i, j int) bool { return endedWorkers[i].CreatedAt.After(endedWorkers[j].CreatedAt) })
	if len(endedWorkers) > 80 {
		endedWorkers = endedWorkers[:80]
	}
	v.Workers = append(v.Workers, endedWorkers...)
	sort.Slice(v.Workers, func(i, j int) bool { return v.Workers[i].CreatedAt.After(v.Workers[j].CreatedAt) })
	v.Follow = sp.followLocked()
	v.Delivery = make(map[string]string)
	visible := make(map[string]bool)
	for _, e := range v.Entries {
		if e.Role == "user" {
			visible[e.ID] = true
		}
	}
	for _, t := range sp.st.Triggers {
		if t.Source == "chat" && visible[t.Ref] {
			v.Delivery[t.Ref] = t.Status
		}
		if t.Status == "queued" {
			v.Queued++
			if len(t.Targets) == 0 || slices.Contains(t.Targets, routerName) {
				v.QueuedRouter++
			}
		}
	}
	return v, needDB, pendingCheck
}

func enrichWorkerView(w *Worker) *Worker {
	cp := *w
	if cp.StartedAt == 0 && !cp.CreatedAt.IsZero() {
		cp.StartedAt = cp.CreatedAt.UnixMilli()
	}
	if cp.ActualModel == "" && cp.Run != nil && cp.Run[0] != "" {
		cp.ActualModel = cp.Run[0]
	}
	if cp.ActualEffort == "" && cp.Run != nil && cp.Run[1] != "" {
		cp.ActualEffort = cp.Run[1]
	}
	return &cp
}

const (
	superSnapshotEntriesLimit  = 80
	superSnapshotQuoteMaxRunes = 240
	indexEndedWorkersLimit     = 20
)

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxRunes-1 {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteRune('…')
	return b.String()
}

func (s *Server) pendingReviewTasks(ctx context.Context) map[string]bool {
	if s == nil || s.sup == nil {
		return nil
	}
	db := s.sup.readDB()
	if db == nil {
		return nil
	}
	rows, err := db.QueryContext(ctx, `SELECT task_id FROM tasks WHERE review_state='submitted'`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out map[string]bool
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil || id == "" {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[id] = true
	}
	return out
}

func (v *superView) indexEndedWorkers() {
	v.indexWorkers(nil)
}

func (v *superView) indexWorkers(pendingReview map[string]bool) {
	filtered := make([]*Worker, 0, len(v.Workers))
	endedKept := 0
	for _, worker := range v.Workers {
		keepAlways := !worker.Ended || worker.Status == "blocked" || worker.Status == "waiting" || worker.ApprovalID != "" || (worker.TaskID != "" && pendingReview[worker.TaskID])
		if !keepAlways {
			if endedKept >= indexEndedWorkersLimit {
				continue
			}
			endedKept++
		}
		index := *worker
		index.WorktreeBaseDrift = ""
		index.EngineOpen = nil
		index.RoleNote = ""
		if index.Identity != nil {
			id := *index.Identity
			id.Sources = nil
			index.Identity = &id
		}
		if index.Ended {
			index.Task, index.LastReport, index.LastError, index.Note, index.UndeliveredFollowups, index.WorktreeNote = "", "", "", "", "", ""
			index.DetailPending = true
		}
		filtered = append(filtered, &index)
	}
	v.Workers = filtered
}

func (s *Server) superWorkerDetail(w http.ResponseWriter, r *http.Request) {
	sp := s.sup
	name := r.PathValue("name")
	sp.mu.Lock()
	if worker := sp.st.Workers[name]; worker != nil {
		cp := *worker
		sp.mu.Unlock()
		writeJSON(w, 200, map[string]any{"worker": cp})
		return
	}
	sp.mu.Unlock()
	db := sp.readDB()
	worker, err := readStoredWorker(r.Context(), db, name)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if err := worker.loadReports(db); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"worker": worker})
}

func (s *Server) snapshotForRequest(r *http.Request) superView {
	v := s.superState(r.Context())
	if r.URL.Query().Get("workers") == "index" {
		v.indexWorkers(s.pendingReviewTasks(r.Context()))
	}
	return v
}

func (s *Server) superSnapshot(w http.ResponseWriter, r *http.Request) {
	snap, err := s.requestSnapshot(r)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("ETag", snap.etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	for _, tag := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		tag = strings.TrimSpace(tag)
		if tag == "*" || strings.TrimPrefix(tag, "W/") == snap.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodHead {
		_, _ = w.Write(snap.data)
	}
}

func (s *Server) superEvents(w http.ResponseWriter, r *http.Request) {
	sse, ok := newSSERequest(w, r)
	if !ok {
		return
	}
	defer sse.Close()
	s.activeSSE.Add(1)
	defer s.activeSSE.Add(-1)
	index := r.URL.Query().Get("workers") == "index"
	hub := s.stateHub()
	ch, done := s.sup.subscribe()
	defer done()
	var last string
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	beat := time.Now()
	for {
		b, _ := json.Marshal(s.snapshotForRequest(r))
		if string(b) != last {
			last = string(b)
			etag := superPayloadETag(index, b)
			evName, evData, downgraded := selectSSEFrameOrResync("super", etag, b, hub.effectiveMaxFrameBytes())
			if downgraded {
				hub.sseResyncs.Add(1)
			}
			if sse.sendWithID(etag, evName, evData) != nil {
				return
			}
			beat = time.Now()
		} else if time.Since(beat) > 15*time.Second {
			sse.comment()
			beat = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-ch:
		case <-tick.C:
		}
	}
}

// ---------------------------------------------------------------- conversation

func (s *Server) superSay(w http.ResponseWriter, r *http.Request) {
	var body chatRequest
	if !decode(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeJSON(w, 400, map[string]any{"error": "empty message"})
		return
	}
	if k := normSessionKind(body.Kind); k != "" && k != "auto" && kinds[k] == "" {
		writeJSON(w, 400, map[string]any{"error": "不支持的 Agent 类型，请刷新后重新选择"})
		return
	}
	if fm := strings.TrimSpace(body.FileMachine); fm != "" {
		if fm == "local" || fm == "hub" {
			body.FileMachine = "hub"
		} else if resolved := s.machineByName(fm); resolved != "" {
			body.FileMachine = resolved
		} else {
			body.FileMachine = fm
		}
	} else {
		body.FileMachine = ""
	}
	sp := s.sup
	sp.chatMu.Lock()
	defer sp.chatMu.Unlock()
	if body.ClientID != "" {
		key, err := hex.DecodeString(body.ClientID)
		if err != nil || len(key) != 16 {
			writeJSON(w, 400, map[string]any{"error": "发送标识无效"})
			return
		}
		receipt, err := sp.chatReceipt(r.Context(), body)
		if err != nil || receipt != nil {
			switch {
			case errors.Is(err, errChatConflict):
				writeJSON(w, 409, map[string]string{"error": err.Error()})
			case err != nil:
				writeJSON(w, 503, map[string]string{"error": "暂时无法核对收件记录"})
			default:
				writeJSON(w, 200, receipt.response())
			}
			return
		}
	}
	re := sp.chatQuote(r.Context(), body.Re)
	re.selectExcerpt(body.QuoteText)
	text := body.Text
	if re != nil { // which of your messages they mean: Collie need not guess
		text = re.promptContext() + "\n" + text
	}
	// Check the original request's receipt before consulting mutable project or fleet state.
	hint, matchedProjs, err := s.resolveComposerContext(body)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	text += hint
	sp.flushMu.Lock()
	sp.mu.Lock()
	text = workflowTriggerHeader(sp.st.Settings.Workflow) + "\n" + text
	text += roleMentionHint(body.Text, sp.st.Settings.Roles)
	receipt, err := sp.commitChatLocked(body, re, text, matchedProjs)
	sp.mu.Unlock()
	sp.flushMu.Unlock()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "消息保存失败，请重试"})
		return
	}
	writeJSON(w, 200, receipt.response())
}

func (s *Server) superReply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text      string   `json:"text"`
		Thread    string   `json:"thread"`
		Re        string   `json:"re"`
		QuoteText string   `json:"quote_text"`
		Options   []string `json:"options"`
		Check     bool     `json:"check"`
		Interim   bool     `json:"interim"`
	}
	if !decode(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeJSON(w, 400, map[string]any{"error": "empty reply"})
		return
	}
	e, warn := s.sup.replyWithQuote(body.Thread, body.Text, body.Re, body.QuoteText, body.Options, body.Check, body.Interim)
	res := map[string]any{"ok": true, "entry": e.ID}
	if warn != "" {
		res["warning"] = warn
	}
	writeJSON(w, 200, res)
}

func (s *Server) superDismiss(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		writeJSON(w, 400, map[string]any{"error": "id is required"})
		return
	}
	s.sup.Dismiss(id)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) superDismissAll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Thread string `json:"thread,omitempty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ids := s.sup.DismissAll(body.Thread)
	writeJSON(w, 200, map[string]any{"ok": true, "dismissed": ids})
}

// ---------------------------------------------------------------- workers

func spawnValue(explicit *string, fallback string) string {
	if explicit != nil {
		return *explicit
	}
	return fallback
}

func (st Settings) lookupRole(name string) (RoleProfile, error) {
	name = strings.TrimSpace(name)
	names := make([]string, 0, len(st.Roles))
	for _, role := range st.Roles {
		if role.Name == name {
			return role, nil
		}
		names = append(names, role.Name)
	}
	return RoleProfile{}, fmt.Errorf("unknown role %q (available roles: %s)", name, firstNonEmpty(strings.Join(names, ", "), "(none)"))
}

func (settings Settings) spawnRun(role RoleProfile, explicitKind, explicitModel, explicitEffort *string, sources map[string]string) (string, string, string) {
	kind := spawnValue(explicitKind, role.Kind)
	if role.Kind != "" && kinds[kind] != kinds[role.Kind] {
		role.Model, role.Effort = "", ""
	}
	for k, v := range map[string]string{"model": role.Model, "effort": role.Effort} {
		if sources[k] == "explicit" {
			continue
		}
		if v != "" {
			sources[k] = "profile"
		} else if kinds[kind] == kinds[settings.WorkerKind] || kind == "" {
			if k == "model" && settings.WorkerModel != "" {
				role.Model = settings.WorkerModel
				sources[k] = "settings"
			}
			if k == "effort" && settings.WorkerEffort != "" {
				role.Effort = settings.WorkerEffort
				sources[k] = "settings"
			}
		}
	}
	model := spawnValue(explicitModel, role.Model)
	effort := spawnValue(explicitEffort, role.Effort)
	if role.Name == "" {
		if explicitModel == nil {
			model = ""
		}
		if explicitEffort == nil {
			effort = ""
		}
	}
	return kind, model, effort
}

func (frozen *dispatchIdentity) spawnTarget(role RoleProfile, project *Project, machine *string, cwd string) (*string, string, error) {
	sources := frozen.Sources
	if project != nil {
		frozen.ProjectID = project.ID
		if sources["project"] == "" {
			sources["project"] = "binding"
		}
		target := firstNonEmpty(project.Machine, "hub")
		if machine == nil || *machine == "auto" {
			if role.Machine != "" && role.Machine != target && machine == nil {
				return nil, "", fmt.Errorf("project %s requires %s, profile pins %s; select --machine explicitly", project.ID, target, role.Machine)
			}
			sources["machine"] = "project"
			machine = &target
		}
		if cwd == "" {
			cwd = project.Cwd
			sources["cwd"] = "project"
		}
	} else if machine == nil && role.Machine != "" {
		machine = &role.Machine
		sources["machine"] = "profile"
	}
	return machine, cwd, nil
}

func (s *Server) superSpawn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		HighImpact     bool                  `json:"high_impact,omitempty"`
		ProjectID      string                `json:"project_id,omitempty"`
		ProfileVersion string                `json:"profile_version,omitempty"`
		Role           *string               `json:"role,omitempty"`
		Kind           *string               `json:"kind"`
		Cwd            string                `json:"cwd"`
		Task           string                `json:"task"`
		Thread         string                `json:"thread"`
		Name           string                `json:"name"`
		By             string                `json:"by"`
		Machine        *string               `json:"machine"`
		Model          *string               `json:"model"`
		Effort         *string               `json:"effort"`
		Args           []string              `json:"args"`
		Subscribe      *bool                 `json:"subscribe"`
		RequestID      string                `json:"request_id"`
		TaskID         string                `json:"task_id"`
		ReviewOfTaskID string                `json:"review_of_task_id,omitempty"`
		Acceptance     []AcceptanceCriterion `json:"acceptance,omitempty"`
		OrSend         bool                  `json:"or_send,omitempty"`
		Resume         string                `json:"resume"` // a stopped worker to carry on from
		QueueIfOffline bool                  `json:"queue_if_offline,omitempty"`
		QueueTTLSec    int64                 `json:"queue_ttl_sec,omitempty"`
		AllowSharedCwd bool                  `json:"allow_shared_cwd,omitempty"`
		Worktree       bool                  `json:"worktree,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.OrSend {
		native, _, _ := nativeResumeTarget(body.Resume)
		if strings.TrimSpace(body.Resume) == "" || native != "" || strings.TrimSpace(body.Task) == "" || body.RequestID != "" || body.TaskID != "" ||
			body.ReviewOfTaskID != "" || body.HighImpact || len(body.Acceptance) > 0 || body.Name != "" || body.Cwd != "" || body.Machine != nil || body.Kind != nil || body.Model != nil ||
			body.Effort != nil || body.Role != nil || body.ProfileVersion != "" || body.ProjectID != "" || body.Subscribe != nil || len(body.Args) > 0 || body.QueueIfOffline || body.QueueTTLSec != 0 || body.Worktree || body.AllowSharedCwd {
			writeJSON(w, 400, map[string]string{"error": "--or-send accepts only --resume NAME, optional --thread and task text"})
			return
		}
		policy := followupPolicy{mode: "warn"}
		trigger, err := s.sup.queueWorkerTarget(body.Resume, body.Task, body.Thread, "", &policy)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		if trigger != "" {
			if err := s.sup.flush(); err != nil {
				writeJSON(w, 500, map[string]string{"error": "follow-up persistence unconfirmed: " + err.Error()})
				return
			}
			result := map[string]string{"worker": body.Resume, "action": "send", "trigger": trigger}
			if policy.warning != "" {
				result["warning"] = policy.warning
			}
			writeJSON(w, 202, result)
			return
		}
	}
	// Rework takes requestMu before spawnMu. Finish queueing first, then
	// recheck ended workers under spawnMu through the ordinary resume path.
	s.sup.spawnMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.sup.spawnMu.Unlock()
		}
	}()
	sources := map[string]string{"kind": "settings", "machine": "auto", "cwd": "settings", "model": "engine", "effort": "engine"}
	for k, v := range map[string]*string{"machine": body.Machine, "model": body.Model, "effort": body.Effort, "kind": body.Kind} {
		if v != nil {
			sources[k] = "explicit"
		}
	}
	if body.Cwd != "" {
		sources["cwd"] = "explicit"
	}
	if body.ProjectID != "" {
		sources["project"] = "explicit"
	}
	frozen := &dispatchIdentity{Sources: sources}
	id := spawnIdentity{HighImpact: body.HighImpact, AllowSharedCwd: body.AllowSharedCwd, Worktree: body.Worktree, Identity: frozen, RequestID: body.RequestID, TaskID: body.TaskID, ReviewOfTaskID: body.ReviewOfTaskID, Acceptance: body.Acceptance}
	if id.RequestID == "" {
		id.RequestID = uuid4()
	}
	caller := "hub"
	if _, device := s.identity(r); device != nil {
		caller = "device/" + device.ID
	}
	id.RequestID = caller + "/" + id.RequestID
	if body.RequestID != "" {
		// Preserve receipt hashes issued before roles distinguished omitted flags.
		hashBody := body
		if body.Role == nil {
			empty := ""
			hashBody.Kind = cmp.Or(body.Kind, &empty)
			hashBody.Model = cmp.Or(body.Model, &empty)
			hashBody.Effort = cmp.Or(body.Effort, &empty)
		}
		raw, _ := json.Marshal(hashBody)
		id.Hash = hashToken(string(raw))
		if handled := s.spawnReplay(w, id); handled {
			return
		}
	}
	settings := s.sup.settings()
	var role RoleProfile
	if body.Role == nil && body.ProfileVersion != "" {
		runtimeHTTPError(w, errors.New("profile version requires --role"))
		return
	}
	if body.Role != nil {
		var err error
		role, err = settings.lookupRole(*body.Role)
		if err != nil {
			runtimeHTTPError(w, err)
			return
		}
		id.Role = role.Name
		id.RoleNote = role.Note
		id.RoleSandbox = role.Sandbox
		id.PermissionCeiling = parseRolePermissionCeiling(role.PermissionCeiling)
		frozen.Profile, frozen.ProfileVersion = role.Name, profileVersion(role)
		if body.ProfileVersion != "" && body.ProfileVersion != frozen.ProfileVersion {
			runtimeHTTPError(w, errors.New("role profile changed, refresh collie list"))
			return
		}
		if body.Kind == nil {
			sources["kind"] = "profile"
		}
	}
	kind, model, effort := settings.spawnRun(role, body.Kind, body.Model, body.Effort, sources)
	session := ""
	if nativeKind, sessionID, m := nativeResumeTarget(body.Resume); nativeKind != "" {
		session = sessionID
		if kind != "" && kinds[kind] != nativeKind {
			runtimeHTTPError(w, fmt.Errorf("%s resume requires %s", engineSessionPrefix(engineDriverName(nativeKind)), nativeKind))
			return
		}
		kind = nativeKind
		if body.Machine != nil {
			explicit := s.machineByName(*body.Machine)
			if m != "" && explicit != m {
				runtimeHTTPError(w, errors.New("resume machine mismatch"))
				return
			}
			m = explicit
		}
		body.Machine = &m
	} else if body.Resume != "" {
		old, err := s.sup.resumeFrom(body.Resume)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		// Its own computer, directory and agent: that is where the conversation is.
		if kind != "" && kinds[kind] != kinds[old.Kind] ||
			body.Machine != nil && *body.Machine != "auto" && s.machineByName(*body.Machine) != old.Machine ||
			body.Cwd != "" && body.Cwd != old.Cwd {
			runtimeHTTPError(w, fmt.Errorf("resuming %s requires kind %s on machine %s in %s", old.Name, old.Kind, firstNonEmpty(old.Machine, "hub"), old.Cwd))
			return
		}
		kind, body.Cwd, session = old.Kind, old.Cwd, old.Session
		m := old.Machine
		body.Machine = &m
		if body.Name == "" && !old.historicalPTY {
			body.Name = old.Name
		}
		if id.Role == "" && body.Model == nil && body.Effort == nil {
			sources["model"], sources["effort"] = "resume", "resume"
			model, effort = old.Model, old.Effort
		}
		if body.Thread == "" {
			body.Thread = old.Thread
		}
	}
	if strings.TrimSpace(body.Task) == "" && body.ReviewOfTaskID == "" && body.TaskID == "" {
		writeJSON(w, 400, map[string]any{"error": "task is required"})
		return
	}
	if !modelNameRe.MatchString(model) || !modelNameRe.MatchString(effort) {
		writeJSON(w, 400, map[string]any{"error": "invalid model or effort"})
		return
	}
	if body.By == "" {
		body.By = routerName
	}
	if body.By == routerName {
		targetLabel := body.Name
		if targetLabel == "" {
			targetLabel = firstNonEmpty(kind, "worker")
		}
		s.sup.noteRouterStep("正在启动子任务 " + targetLabel + "…")
	}
	if body.Thread == "" {
		body.Thread = mainThread
	}
	// Workers subscribe to their own thread unless it is the shared main chat,
	// which always stays with the router.
	sub := body.Thread != mainThread && body.ReviewOfTaskID == ""
	if body.Subscribe != nil {
		sub = *body.Subscribe
	}
	machine := settings.WorkerMachine
	explicitMachine := false
	if session != "" {
		if role.Machine != "" && sources["machine"] != "explicit" && s.machineByName(role.Machine) != *body.Machine {
			runtimeHTTPError(w, errors.New("profile machine conflicts with resume target"))
			return
		}
		for _, k := range []string{"machine", "cwd", "kind"} {
			if sources[k] != "explicit" {
				sources[k] = "resume"
			}
		}
	}
	project, err := s.dispatchProject(firstNonEmpty(body.ReviewOfTaskID, body.TaskID), body.ProjectID, body.Cwd, body.Task, body.Machine)
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	body.Machine, body.Cwd, err = frozen.spawnTarget(role, project, body.Machine, body.Cwd)
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	if session != "" {
		machine = *body.Machine // an id already
		explicitMachine = true
	} else if body.Machine != nil && strings.TrimSpace(*body.Machine) != "" && strings.TrimSpace(*body.Machine) != "auto" {
		rawM := strings.TrimSpace(*body.Machine)
		machine = s.machineByName(rawM)
		if machine == "" && rawM != "hub" && rawM != "local" {
			writeJSON(w, 400, map[string]any{"error": fmt.Sprintf("unknown machine %q (see `collie list`)", rawM)})
			return
		}
		explicitMachine = true
	}
	if body.QueueIfOffline && explicitMachine {
		if body.QueueTTLSec < 0 {
			writeJSON(w, 400, map[string]any{"error": "queue_ttl_sec must be non-negative"})
			return
		}
		if offline, _ := s.sup.isTargetMachineOffline(machine); offline {
			ttl := defaultOfflineQueueTTL
			if body.QueueTTLSec > 0 {
				ttl = time.Duration(body.QueueTTLSec) * time.Second
			}
			receipt, qerr := s.sup.enqueueOfflineSpawn(queuedSpawnPayload{
				Kind:      kind,
				Cwd:       body.Cwd,
				Task:      body.Task,
				Thread:    body.Thread,
				Name:      body.Name,
				By:        body.By,
				Machine:   machine,
				Model:     model,
				Effort:    effort,
				Args:      body.Args,
				Subscribe: sub,
				Resume:    session,
				Identity:  id,
			}, ttl)
			s.sup.spawnMu.Unlock()
			locked = false
			if qerr != nil {
				runtimeHTTPError(w, qerr)
				return
			}
			writeQueuedSpawn(w, receipt)
			return
		}
	}
	wk, started, err := s.sup.spawn(kind, body.Cwd, body.Task, body.Thread, body.Name, body.By, machine, model, effort, body.Args, sub, session, explicitMachine, id)
	s.sup.spawnMu.Unlock()
	locked = false
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	// Most failures (the computer offline, a bad directory) show in the
	// first seconds: say them now, so nobody hears "started" first.
	status := "starting"
	select {
	case err := <-started:
		if err != nil {
			res := map[string]any{"error": "worker " + wk.Name + " failed to start: " + err.Error()}
			writeJSON(w, http.StatusBadGateway, res)
			return
		}
		s.sup.mu.Lock()
		status = "started"
		if wk.LaunchPending {
			status = "unconfirmed"
		}
		s.sup.mu.Unlock()
	case <-time.After(8 * time.Second):
		// Structured launch failures already have a durable attempt wake.
		go func(name, thread string, structured bool) {
			if err := <-started; err != nil {
				var rejected *engineHTTPError
				if structured && errors.As(err, &rejected) && rejected.status < 500 {
					return
				}
				s.sup.Ingest("worker", thread, name, fmt.Sprintf("worker %s failed to start: %v", name, err), "", "", name)
			}
		}(wk.Name, wk.Thread, structuredDriver(wk.Driver))
	}
	res := map[string]any{
		"worker": wk.Name, "task_id": wk.TaskID, "attempt_id": wk.AttemptID,
		"kind": wk.Kind, "status": status, "thread": wk.Thread,
	}
	if wk.Identity != nil {
		if wk.Identity.Machine != "" {
			res["machine"] = wk.Identity.Machine
		}
		if wk.Identity.ProjectID != "" {
			res["project_id"] = wk.Identity.ProjectID
		}
		if wk.Identity.Profile != "" {
			res["role"] = wk.Identity.Profile
		}
	}
	s.sup.mu.Lock()
	var effectiveModel, effectiveEffort, wtBranch, warn string
	if live := s.sup.st.Workers[wk.Name]; live != nil && live.AttemptID == wk.AttemptID {
		effectiveModel = firstNonEmpty(live.ActualModel, live.Model)
		effectiveEffort = firstNonEmpty(live.ActualEffort, live.Effort)
		wtBranch = live.WorktreeBranch
		warn = live.spawnWarning
	} else {
		effectiveModel = firstNonEmpty(wk.ActualModel, wk.Model)
		effectiveEffort = firstNonEmpty(wk.ActualEffort, wk.Effort)
		wtBranch = wk.WorktreeBranch
		warn = wk.spawnWarning
	}
	s.sup.mu.Unlock()
	if effectiveModel != "" {
		res["model"] = effectiveModel
		res["actual_model"] = effectiveModel
	}
	if effectiveEffort != "" {
		res["actual_effort"] = effectiveEffort
	}
	if wtBranch != "" {
		res["worktree_branch"] = wtBranch
	}
	if warn != "" {
		res["warning"] = warn
	}
	if status == "unconfirmed" {
		res["next"] = fmt.Sprintf("collie show %s (launch unconfirmed; inspect before retrying)", wk.Name)
	} else {
		res["next"] = fmt.Sprintf("collie show %s", wk.Name)
	}
	writeJSON(w, 202, res)
}

// Worker names take precedence when a local sidebar ID is also a worker name.
func (sp *Super) queueWorker(to, text, thread string) (string, error) {
	if sp.s != nil {
		if wk, ok := sp.s.engineWorker(to); ok {
			return sp.queueWorkerAt(wk.Name, text, thread, to)
		}
	}
	return sp.queueWorkerAt(to, text, thread, "")
}

func (sp *Super) queueWorkerAt(to, text, thread, pane string) (string, error) {
	return sp.queueWorkerTarget(to, text, thread, pane, nil)
}

// A named --or-send must never fall through to a sidebar ID or a new generation.
func (sp *Super) queueWorkerTarget(to, text, thread, pane string, policy *followupPolicy) (string, error) {
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	wk := sp.st.Workers[to]
	if policy != nil && wk != nil && !wk.Ended && (wk.Stopped || !structuredDriver(wk.Driver)) {
		return "", fmt.Errorf("worker %s cannot accept native follow-ups", to)
	}
	if wk != nil && wk.historicalPTY {
		return "", fmt.Errorf("historical worker %s is read-only", to)
	}
	if wk == nil || wk.Ended || wk.Stopped || (pane != "" && wk.PaneID != pane && !(structuredDriver(wk.Driver) && pane == wk.engineExternalID())) {
		return "", nil
	}
	if sp.workerStoppingLocked(wk) {
		return "", fmt.Errorf("worker %s is stopping", to)
	}
	if machine := workerMachineID(wk); machine != "" {
		if _, err := sp.s.fleet.machine(machine); err != nil {
			return "", err
		}
	}
	if thread == "" {
		thread = wk.Thread
	}
	answered := false
	failBusy := policy != nil && policy.mode == "fail"
	if wk.AttemptID != "" {
		ref, snapshot := sp.workerRefLocked(wk), *wk
		sp.mu.Unlock()
		task, err := sp.ledger.GetTask(snapshot.TaskID)
		if err == nil && task.ScheduleState != ScheduleTerminal {
			answered, err = sp.closeOpenQuestions(&snapshot, text, failBusy)
		}
		sp.mu.Lock()
		if err != nil {
			return "", err
		}
		checkRef := ref
		if structuredDriver(snapshot.Driver) {
			// Native follow-ups bind new AttemptIDs asynchronously in pollEngine
			// on the same worker generation/handle/session; advancing AttemptID
			// does not mean the worker was replaced.
			checkRef.AttemptID = ""
		}
		wk = sp.workerMatchesRefLocked(checkRef)
		if wk == nil || wk.Ended || wk.Stopped || sp.workerStoppingLocked(wk) {
			return "", errors.New("worker changed during follow-up; check collie show before retrying")
		}
		// Native follow-ups bind after the previous turn drains.
		if task.ScheduleState == ScheduleTerminal && !structuredDriver(wk.Driver) {
			if err := sp.bindExistingSessionLocked(wk, text, "followup/"+uuid4()); err != nil {
				return "", err
			}
			if wk.Machine == "" || wk.NodeReceipts {
				text += "\n\nReport this follow-up with collie report --attempt-id " + wk.AttemptID
			}
		}
	}
	if policy != nil && sp.followupBusyLocked(wk) {
		if failBusy {
			return "", fmt.Errorf("worker %s is busy", to)
		}
		if policy.mode == "warn" {
			policy.warning = "worker busy, follow-up queued. Check collie queue list --target " + to
		}
	}
	t := sp.ingestLocked("router", thread, routerName, text, "", to, "")
	t.Revocable = policy != nil && !answered && pane == "" && structuredDriver(wk.Driver) && t.Status == "queued"
	return t.ID, nil
}

func (s *Server) superSend(w http.ResponseWriter, r *http.Request) {
	if s.receipts != nil {
		req := r.Clone(r.Context())
		req.Method = http.MethodPut
		req.SetPathValue("id", uuid4())
		s.handleSidebarReceipt(w, req, true)
		return
	}
	var body struct {
		To     string `json:"to"`
		Text   string `json:"text"`
		Thread string `json:"thread"`
	}
	if !decode(w, r, &body) {
		return
	}
	to := strings.TrimSpace(body.To)
	text := strings.TrimSpace(body.Text)
	if to == "" || text == "" {
		writeJSON(w, 400, map[string]any{"error": "target and text are required"})
		return
	}
	if id, err := s.sup.queueWorker(to, body.Text, body.Thread); err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	} else if id != "" {
		writeJSON(w, 202, map[string]any{"trigger": id, "note": "queued; delivered when the worker is free"})
		return
	}

	// Allow Collie to also steer or dispatch into an existing external/Desktop
	// session (like `cx-01a20149...@wlc` from `collie list`), using the exact
	// same path as the sidebar chat composer.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	text = stripLeadingTriggerRef(text)
	targetFriendly := s.sup.friendlyTargetName(to)
	s.sup.noteRouterStep("正在向会话 " + targetFriendly + " 发送指令…")
	if externalTarget(to) {
		local, machine := split(to)
		rawBody, _ := json.Marshal(map[string]string{"text": text})
		if machine != "" {
			c, err := s.fleet.Client(machine)
			if err != nil {
				writeJSON(w, 502, map[string]any{"error": err.Error()})
				return
			}
			req, _ := http.NewRequestWithContext(ctx, "POST", "http://node/api/external/"+url.PathEscape(local)+"/send", bytes.NewReader(rawBody))
			req.Header.Set("Content-Type", "application/json")
			resp, err := c.Do(req)
			if err != nil {
				writeJSON(w, 502, map[string]any{"error": err.Error()})
				return
			}
			defer resp.Body.Close()
			out, _ := io.ReadAll(resp.Body)
			if resp.StatusCode < 300 && s.sup != nil {
				s.sup.noteExternalSent(to)
				s.sup.recordSidebarDispatch(to, text, body.Thread)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(resp.StatusCode)
			w.Write(out)
			return
		}
		// Local external session on Hub
		rec := &statusCaptureWriter{ResponseWriter: w, status: 200}
		req, _ := http.NewRequestWithContext(ctx, "POST", "/api/external/"+url.PathEscape(local)+"/send", bytes.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", local)
		s.sendExternal(rec, req)
		if rec.status < 300 && s.sup != nil {
			s.sup.recordSidebarDispatch(to, text, body.Thread)
		}
		return
	}
	writeJSON(w, 404, map[string]any{"error": "no running worker or session named " + to + " (run `collie list` to see workers and sidebar sessions)"})
}

func (s *Server) superReport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EventID   string           `json:"event_id"`
		TaskID    string           `json:"task_id"`
		AttemptID string           `json:"attempt_id"`
		Worker    string           `json:"worker"`
		Pane      string           `json:"pane"`
		Text      string           `json:"text"`
		Progress  bool             `json:"progress,omitempty"`
		Wake      bool             `json:"wake,omitempty"`
		Artifacts []ReportArtifact `json:"artifacts"`
	}
	if !decode(w, r, &body) {
		return
	}
	name := body.Worker
	var source reportSource
	_, device := s.identity(r)
	if device != nil && device.Kind == "machine" {
		if body.Pane != "" {
			body.Pane = join(body.Pane, device.ID)
		}
		source = reportSource{device.ID, body.Pane}
	}
	if body.Pane != "" && body.AttemptID == "" {
		// A worker name may already point at a successor. An older pane still
		// identifies the attempt that actually produced this report.
		err := s.sup.readDB().QueryRow(`SELECT attempt_id FROM task_attempts WHERE pane_id=? AND (?='' OR task_id=?) AND (?='' OR worker_name=?) ORDER BY started_at DESC,rowid DESC LIMIT 1`, body.Pane, body.TaskID, body.TaskID, name, name).Scan(&body.AttemptID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			runtimeHTTPError(w, err)
			return
		}
		if errors.Is(err, sql.ErrNoRows) && name == "" {
			name = s.sup.workerByPane(body.Pane)
			if name == "" && body.TaskID != "" {
				runtimeHTTPError(w, ErrTaskTransition)
				return
			}
		}
	}
	if name == "" && body.AttemptID == "" && body.TaskID == "" {
		writeJSON(w, 400, map[string]any{"error": "could not tell which worker you are; pass --worker <name>"})
		return
	}
	receipt, err := s.sup.reportWorkerWithOptions(source, name, strings.TrimSpace(body.Text), body.TaskID, body.AttemptID, body.EventID, reportOptions{Progress: body.Progress, Wake: body.Wake}, body.Artifacts...)
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "receipt": receipt})
}

func (s *Server) superSubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Worker string `json:"worker"`
		Thread string `json:"thread"`
		Off    bool   `json:"off"`
	}
	if !decode(w, r, &body) {
		return
	}
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st.Workers[body.Worker] == nil || body.Thread == "" {
		writeJSON(w, 400, map[string]any{"error": "worker and thread are required"})
		return
	}
	if body.Thread == mainThread && !body.Off {
		writeJSON(w, 400, map[string]any{"error": "chat:main always routes to the router"})
		return
	}
	th := sp.threadLocked(body.Thread)
	if body.Off {
		th.Subscribers = remove(th.Subscribers, body.Worker)
	} else if !contains(th.Subscribers, body.Worker) {
		th.Subscribers = append(th.Subscribers, body.Worker)
	}
	sp.markThreadDirtyLocked(th.ID)
	sp.wakeSubscribersLocked()
	writeJSON(w, 200, map[string]any{"thread": th.ID, "subscribers": th.Subscribers})
}

// stopDrainTimings configures superStop's post-report graceful drain behavior.
// When a worker has just called `collie report`, its agent CLI still needs a
// short window to finish streaming and flushing its closing assistant reply;
// sending Esc + workspace.close immediately truncates that reply mid-sentence.
type stopDrainTimings struct {
	freshWindow time.Duration
	maxWait     time.Duration
	poll        time.Duration
	idleSettle  time.Duration
	escSettle   time.Duration
}

var defaultStopDrainTimings = stopDrainTimings{
	freshWindow: 90 * time.Second,
	maxWait:     30 * time.Second,
	poll:        350 * time.Millisecond,
	idleSettle:  1500 * time.Millisecond,
	escSettle:   700 * time.Millisecond,
}

func hasTriggerForWorkerAfterLocked(triggers []*Trigger, workerName string, after time.Time) bool {
	if workerName == "" || after.IsZero() {
		return false
	}
	for _, t := range triggers {
		if t == nil || !t.At.After(after) || t.Status == "ignored" {
			continue
		}
		if contains(t.Targets, workerName) {
			return true
		}
	}
	return false
}

func (s *Server) superStop(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Worker          string `json:"worker"`
		Force           bool   `json:"force,omitempty"`
		DiscardWorktree bool   `json:"discard_worktree,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	sp := s.sup
	now := time.Now()
	sp.requestMu.Lock()
	sp.mu.Lock()
	wk := sp.st.Workers[body.Worker]
	if wk == nil {
		sp.mu.Unlock()
		sp.requestMu.Unlock()
		writeJSON(w, 404, map[string]any{"error": "unknown worker"})
		return
	}
	if wk.historicalPTY {
		sp.mu.Unlock()
		sp.requestMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "historical worker is read-only"})
		return
	}
	stopAttempt, startedStop := sp.beginWorkerStopLocked(wk, now)
	if !startedStop {
		sp.mu.Unlock()
		sp.requestMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "worker stop already in progress"})
		return
	}
	wkCopy := *wk
	if structuredDriver(wkCopy.Driver) && !wkCopy.Ended {
		sp.mu.Unlock()
		sp.requestMu.Unlock()
		release := sp.slots.acquire(r.Context(), wkCopy, true)
		if release == nil {
			sp.mu.Lock()
			sp.rollbackWorkerStopLocked(stopAttempt)
			sp.mu.Unlock()
			runtimeHTTPError(w, r.Context().Err())
			return
		}
		defer release()
		sp.mu.Lock()
		if sp.workerMatchesRefLocked(stopAttempt.ref) != wk {
			sp.rollbackWorkerStopLocked(stopAttempt)
			sp.mu.Unlock()
			runtimeHTTPError(w, ErrTaskTransition)
			return
		}
		wkCopy = *wk
		sp.mu.Unlock()
		err := sp.stopEngine(r.Context(), wkCopy)
		sp.requestMu.Lock()
		sp.mu.Lock()
		if err != nil || sp.workerMatchesRefLocked(stopAttempt.ref) != wk {
			sp.rollbackWorkerStopLocked(stopAttempt)
			sp.mu.Unlock()
			sp.requestMu.Unlock()
			if err == nil {
				err = ErrTaskTransition
			}
			runtimeHTTPError(w, err)
			return
		}
	}
	if err := sp.terminateWorkerLocked(wk); err != nil {
		sp.rollbackWorkerStopLocked(stopAttempt)
		sp.mu.Unlock()
		sp.requestMu.Unlock()
		runtimeHTTPError(w, err)
		return
	}
	if !body.Force {
		if err := sp.autoAcceptOnStopLocked(wk); err != nil {
			sp.rollbackWorkerStopLocked(stopAttempt)
			sp.mu.Unlock()
			sp.requestMu.Unlock()
			runtimeHTTPError(w, err)
			return
		}
	}
	if _, ok := sp.commitWorkerStopLocked(stopAttempt, now); !ok {
		sp.rollbackWorkerStopLocked(stopAttempt)
		sp.mu.Unlock()
		sp.requestMu.Unlock()
		runtimeHTTPError(w, ErrTaskTransition)
		return
	}
	wtMachine := wk.Machine
	wtReq := worktreeRemoveReq{
		RepoRoot:     wk.WorktreeRepo,
		WorktreePath: wk.WorktreePath,
		Branch:       wk.WorktreeBranch,
		BaseSHA:      wk.WorktreeBaseSHA,
		Force:        body.DiscardWorktree,
	}
	sp.mu.Unlock()
	sp.requestMu.Unlock()
	resp := map[string]any{"ok": true}
	if wtReq.WorktreePath != "" {
		wtRes, wtErr := sp.cleanupWorkerWorktree(wtMachine, wtReq)
		if wtErr != nil {
			log.Printf("stop worker %q: worktree cleanup failed: %v", body.Worker, wtErr)
			resp["worktree_warning"] = "worker stopped but worktree cleanup failed"
		} else if wtRes.Retained || wtRes.Removed {
			var saveErr error
			sp.mu.Lock()
			if cur := sp.workerMatchesRefLocked(stopAttempt.ref); cur != nil && cur.WorktreePath == wtReq.WorktreePath {
				if wtRes.Retained {
					cur.WorktreeRetained = true
					cur.WorktreeNote = wtRes.Hint
				} else {
					cur.WorktreeRepo, cur.WorktreePath = "", ""
					cur.WorktreeBranch, cur.WorktreeBaseRef, cur.WorktreeBaseSHA = "", "", ""
					cur.WorktreeRetained, cur.WorktreeNote = false, ""
				}
				// Cleanup already happened. Keep the dirty state for the next
				// flush if persistence fails instead of undoing it in memory.
				sp.markWorkerDirtyLocked(cur.Name)
				saveErr = sp.saveLocked()
			}
			sp.mu.Unlock()
			if wtRes.Retained {
				resp["worktree_retained"] = true
				resp["worktree_branch"] = wtRes.Branch
				resp["worktree_path"] = wtRes.Path
				resp["worktree_reason"] = wtRes.Reason
				resp["worktree_hint"] = wtRes.Hint
			}
			if saveErr != nil {
				log.Printf("stop worker %q: save worktree cleanup (retained=%t removed=%t): %v", body.Worker, wtRes.Retained, wtRes.Removed, saveErr)
				resp["ok"], resp["stopped"], resp["worktree_removed"] = false, true, wtRes.Removed
				resp["error"] = "worker stopped but failed to save worktree cleanup state"
				writeJSON(w, http.StatusInternalServerError, resp)
				return
			}
		}
	}
	writeJSON(w, 200, resp)
}

func (s *Server) acceptStaleTasks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note,omitempty"`
	}
	if r.Body != nil {
		var raw bytes.Buffer
		if _, err := io.Copy(&raw, io.LimitReader(r.Body, 64<<10)); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if len(bytes.TrimSpace(raw.Bytes())) > 0 {
			if err := json.Unmarshal(raw.Bytes(), &body); err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
		}
	}
	sp := s.sup
	rdb := sp.readDB()
	if sp == nil || rdb == nil || sp.ledger == nil {
		writeJSON(w, 503, map[string]string{"error": "ledger unavailable"})
		return
	}
	note := firstNonEmpty(strings.TrimSpace(body.Note), "批量结清历史已停机待验任务")
	type cand struct {
		taskID, attemptID, workerName string
	}
	rows, err := rdb.Query(`SELECT t.task_id,t.latest_attempt_id,coalesce(a.worker_name,'')
 FROM tasks t LEFT JOIN task_attempts a ON a.attempt_id=t.latest_attempt_id
 WHERE t.review_state='submitted' AND t.latest_attempt_id!=''`)
	if err != nil {
		runtimeHTTPError(w, err)
		return
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.taskID, &c.attemptID, &c.workerName); err != nil {
			rows.Close()
			runtimeHTTPError(w, err)
			return
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		runtimeHTTPError(w, err)
		return
	}

	accepted := []string{}
	skipped := 0
	for _, c := range cands {
		live := false
		sp.mu.Lock()
		if wk := sp.st.Workers[c.workerName]; wk != nil && wk.AttemptID == c.attemptID && !wk.Ended && !wk.Stopped && wk.Status != "gone" {
			live = true
		}
		sp.mu.Unlock()
		if live {
			continue
		}
		task, err := sp.ledger.GetTask(c.taskID)
		if err != nil {
			continue
		}
		if task.ReviewState != ReviewSubmitted || task.LatestAttemptID != c.attemptID {
			continue
		}
		if task.requiresAuthorization() {
			skipped++
			continue
		}
		_, err = sp.ledger.Review("stale-accept/"+c.attemptID, TaskReview{
			TaskID:    c.taskID,
			AttemptID: c.attemptID,
			Decision:  ReviewAccepted,
			Note:      note,
			Implicit:  true,
			reviewer:  "stale-accept",
		})
		if err != nil {
			skipped++
			continue
		}
		accepted = append(accepted, c.taskID)
	}
	writeJSON(w, 200, map[string]any{
		"ok":       true,
		"accepted": len(accepted),
		"skipped":  skipped,
		"task_ids": accepted,
	})
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Server) superShow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if raw := r.URL.Query().Get("context"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 10 {
			writeJSON(w, 400, map[string]string{"error": "context must be 1..10"})
			return
		}
		out, err := s.sup.chatContext(r.Context(), id, n)
		if err != nil {
			writeJSON(w, 404, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, out)
		return
	}
	if !strings.HasPrefix(id, "t") {
		s.sup.noteRouterStep("正在读取 " + s.sup.friendlyTargetName(id) + " 的最新内容…")
	}
	if wk, ok := s.engineWorker(id); ok {
		id = wk.Name
	}
	if out, ok := s.sup.showWorkerOrEvent(id, r.URL.Query().Get("fold") == "1"); ok {
		if strings.HasPrefix(out, "thread ") {
			if older := threadHistory(s.sup.readDB(), id, 1<<62, 40); len(older) > 15 {
				out += fmt.Sprintf("  … %d older triggers in history (SQLite)\n", len(older)-15)
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, out)
		return
	}
	if externalTarget(id) {
		cctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		reply, userQ := s.sup.externalLastReply(cctx, id)
		var b strings.Builder
		fmt.Fprintf(&b, "external session %s\n", id)
		if userQ != "" {
			fmt.Fprintf(&b, "last user message:\n%s\n", clip(userQ, 600))
		}
		if reply != "" {
			fmt.Fprintf(&b, "\nlast assistant reply:\n%s\n", clip(reply, 1800))
		} else {
			b.WriteString("\n(no assistant reply captured yet)\n")
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, b.String())
		return
	}
	http.Error(w, "nothing found for "+id+" (ids look like t12, a thread like chat:main, a worker name, or a session id from `collie list`)", 404)
}

func (s *Server) superList(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("capabilities") == "1" {
		writeJSON(w, 200, []string{identityCap, "list:v2", "list:limit", "spawn:or-send", reviewCap})
		return
	}
	s.sup.noteRouterStep("正在查看在线电脑与会话状态…")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	q := r.URL.Query()
	limit := 0
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n <= 0 {
			http.Error(w, "invalid worker limit", 400)
			return
		}
		limit = n
	}
	io.WriteString(w, s.sup.list(listOptions{limit: limit, history: q.Get("history") == "1", details: q.Get("details") == "1", project: q.Get("project"), status: q.Get("status")}))
}

func (s *Server) superTriggers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch strings.ToLower(strings.TrimSpace(q.Get("queued"))) {
	case "1", "true", "yes":
		s.superQueuedTriggers(w, q)
		return
	}
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	ts := sp.st.Triggers
	if len(ts) > 120 {
		ts = ts[len(ts)-120:]
	}
	out := make([]*Trigger, 0, len(ts))
	for i := len(ts) - 1; i >= 0; i-- {
		cp := *ts[i]
		cp.Text = clip(cp.Text, 600)
		out = append(out, &cp)
	}
	ths := []*Thread{}
	for _, th := range sp.st.Threads {
		ths = append(ths, th)
	}
	sort.Slice(ths, func(i, j int) bool { return ths[i].LastAt.After(ths[j].LastAt) })
	if len(ths) > 40 {
		ths = ths[:40]
	}
	writeJSON(w, 200, map[string]any{"triggers": out, "threads": ths})
}

const (
	queueDefaultLimit = 50
	queueMaxLimit     = 240
)

// Keep queue diagnostics separate from message bodies, keys and thread data.
type queuedTrigger struct {
	Overdue     bool      `json:"overdue,omitempty"`
	ID          string    `json:"id"`
	At          time.Time `json:"at"`
	WaitSeconds int64     `json:"wait_seconds"`
	Targets     []string  `json:"targets"`
	Status      string    `json:"status"`
}

type queuePage struct {
	Triggers   []queuedTrigger `json:"triggers"`
	NextBefore string          `json:"next_before,omitempty"`
}

func (s *Server) superQueuedTriggers(w http.ResponseWriter, q url.Values) {
	var before int64
	if cursor := q.Get("before"); q.Has("before") {
		before = idNum(cursor)
		if before <= 0 || cursor != fmt.Sprintf("t%d", before) {
			writeJSON(w, 400, map[string]string{"error": "invalid trigger cursor"})
			return
		}
	}
	limit := queueDefaultLimit
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > queueMaxLimit {
			writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("limit must be 1..%d", queueMaxLimit)})
			return
		}
		limit = n
	}

	target := q.Get("target")
	items := make([]queuedTrigger, 0, limit)
	sp := s.sup
	sp.mu.Lock()
	now := time.Now()
	for _, t := range sp.st.Triggers {
		if t == nil || t.Status != "queued" || (before > 0 && idNum(t.ID) >= before) {
			continue
		}
		targets := t.Targets
		if len(targets) == 0 {
			// Match the router queue count in superSnapshot.
			targets = []string{routerName}
		}
		if target != "" && !slices.Contains(targets, target) {
			continue
		}
		items = append(items, queuedTrigger{
			Overdue: t.Revocable && now.Sub(t.At) >= 45*time.Second,
			ID:      t.ID, At: t.At, WaitSeconds: max(0, int64(now.Sub(t.At)/time.Second)),
			Targets: slices.Clone(targets), Status: t.Status,
		})
	}
	sp.mu.Unlock()

	// Restart recovery and router retries can append older IDs at the tail.
	slices.SortFunc(items, func(a, b queuedTrigger) int { return idNumCmp(b.ID, a.ID) })
	page := queuePage{Triggers: items}
	if len(items) > limit {
		page.Triggers = items[:limit]
		page.NextBefore = items[limit-1].ID
	}
	writeJSON(w, 200, page)
}

// ---------------------------------------------------------------- timers

func (s *Server) superTimers(w http.ResponseWriter, r *http.Request) {
	sp := s.sup
	sp.mu.Lock()
	out := sortedTimers(sp.st.Timers)
	sp.mu.Unlock()
	writeJSON(w, 200, map[string]any{"timers": out})
}

// sortedTimers returns enabled timers ordered by soonest NextRun, followed by
// ended timers ordered by most recent LastRun (ties broken by ID).
func sortedTimers(in []*Timer) []Timer {
	out := make([]Timer, len(in))
	for i, t := range in {
		out[i] = *t
	}
	slices.SortStableFunc(out, func(a, b Timer) int {
		if a.Enabled != b.Enabled {
			if a.Enabled {
				return -1
			}
			return 1
		}
		if a.Enabled {
			if c := a.NextRun.Compare(b.NextRun); c != 0 {
				return c
			}
		} else {
			var at, bt time.Time
			if a.LastRun != nil {
				at = *a.LastRun
			}
			if b.LastRun != nil {
				bt = *b.LastRun
			}
			if c := bt.Compare(at); c != 0 {
				return c
			}
		}
		return idNumCmp(a.ID, b.ID)
	})
	return out
}

func idNumCmp(a, b string) int {
	na, nb := idNum(a), idNum(b)
	switch {
	case na < nb:
		return -1
	case na > nb:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

func (s *Server) superAddTimer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Spec   string `json:"spec"`
		Text   string `json:"text"`
		Thread string `json:"thread"`
		Target string `json:"target"`
		Owner  string `json:"owner"`
	}
	if !decode(w, r, &body) {
		return
	}
	next, err := parseSpec(body.Spec, time.Now())
	if err != nil || strings.TrimSpace(body.Text) == "" {
		msg := "text is required"
		if err != nil {
			msg = err.Error()
		}
		writeJSON(w, 400, map[string]any{"error": msg})
		return
	}
	if body.Thread == "" {
		body.Thread = mainThread
	}
	sp := s.sup
	sp.flushMu.Lock()
	sp.mu.Lock()
	t := &Timer{ID: sp.st.nextID("m"), Spec: strings.TrimSpace(body.Spec), Thread: body.Thread, Target: body.Target,
		Text: body.Text, NextRun: next, Enabled: true, Owner: body.Owner}
	draft := &State{Seq: sp.st.Seq, Timers: []*Timer{t}}
	sp.mu.Unlock()
	err = saveStateDelta(sp.db, draft, &stateDelta{timers: map[string]bool{t.ID: true}, kv: map[string]bool{"seq": true}})
	sp.mu.Lock()
	created := *t
	if err == nil {
		sp.st.Timers = append(sp.st.Timers, t)
		sp.wakeSubscribersLocked()
	} else if sp.st.Seq == draft.Seq {
		sp.st.Seq--
	}
	sp.mu.Unlock()
	sp.flushMu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not save timer"})
		return
	}
	writeJSON(w, 200, created)
}

// Apply edits to a copy so validation and persistence failures cannot leave a
// partially edited timer for the scheduler to pick up.
func applyTimerPatch(t Timer, patch map[string]any, now time.Time) (Timer, error) {
	if len(patch) == 0 {
		return t, errors.New("provide text, spec or enabled")
	}
	previousSpec, wasEnabled := t.Spec, t.Enabled
	for key, value := range patch {
		switch key {
		case "text":
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return t, errors.New("text must be a non-empty string")
			}
			t.Text = strings.TrimSpace(text)
		case "spec":
			spec, ok := value.(string)
			if !ok {
				return t, errors.New("spec must be a string")
			}
			spec = strings.TrimSpace(spec)
			// Creation historically accepts trailing words. New edits must
			// describe exactly one complete expression.
			f := strings.Fields(spec)
			if len(f) > 3 || (len(f) == 3 && f[0] != "weekly" && f[0] != "at") {
				return t, errors.New("unexpected extra words in timer spec")
			}
			t.Spec = spec
		case "enabled":
			enabled, ok := value.(bool)
			if !ok {
				return t, errors.New("enabled must be a boolean")
			}
			t.Enabled = enabled
		default:
			return t, fmt.Errorf("unknown timer field %q", key)
		}
	}
	reschedule := t.Spec != previousSpec || (t.Enabled && !wasEnabled)
	if _, supplied := patch["spec"]; supplied || reschedule {
		next, err := parseSpec(t.Spec, now)
		if err != nil {
			return t, err
		}
		if reschedule {
			t.NextRun = next
		}
	}
	if !t.Enabled {
		t.NextRun = time.Time{}
	}
	return t, nil
}

func (s *Server) superUpdateTimer(w http.ResponseWriter, r *http.Request) {
	var patch map[string]any
	if !decode(w, r, &patch) {
		return
	}
	updated, status, err := s.sup.updateTimer(r.PathValue("id"), patch)
	if err != nil {
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, status, struct {
		Timer
		Owner string `json:"owner"`
	}{updated, updated.Owner})
}

func (sp *Super) updateTimer(id string, patch map[string]any) (Timer, int, error) {
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.timerMu.Lock()
	defer sp.timerMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for i, current := range sp.st.Timers {
		if current.ID != id {
			continue
		}
		updated, err := applyTimerPatch(*current, patch, time.Now())
		if err != nil {
			return Timer{}, http.StatusBadRequest, err
		}
		// Keep the old schedule visible until the edit is durable.
		updated.LastRun = snapshotPtr(updated.LastRun)
		sp.mu.Unlock()
		err = saveStateDelta(sp.db, &State{Timers: []*Timer{&updated}}, &stateDelta{timers: map[string]bool{id: true}})
		sp.mu.Lock()
		if err != nil {
			return Timer{}, http.StatusInternalServerError, errors.New("could not save timer")
		}
		sp.st.Timers[i] = &updated
		sp.wakeSubscribersLocked()
		return updated, http.StatusOK, nil
	}
	return Timer{}, http.StatusNotFound, fmt.Errorf("no timer %s", id)
}

func (s *Server) superDeleteTimer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sp := s.sup
	sp.timerMu.Lock()
	defer sp.timerMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for i, t := range sp.st.Timers {
		if t.ID == id {
			sp.st.Timers = append(sp.st.Timers[:i], sp.st.Timers[i+1:]...)
			sp.deletedTimers = append(sp.deletedTimers, id)
			sp.dirty = true
			sp.wakeSubscribersLocked()
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
	}
	writeJSON(w, 404, map[string]any{"error": "no timer " + id})
}

// ---------------------------------------------------------------- settings

func (s *Server) hookKey() string {
	h := sha256.Sum256([]byte("collie-hooks:" + s.token))
	return hex.EncodeToString(h[:12])
}

// A roles-only POST leaves the embedded settings absent. Older settings forms
// can likewise omit roles. Responses always include roles explicitly.
type settingsPayload struct {
	*Settings
	Roles          []RoleProfile   `json:"roles"`
	Workflow       *WorkflowConfig `json:"workflow,omitempty"`
	UpdatePolicy   *string         `json:"update_policy,omitempty"`
	UpdateRepo     *string         `json:"update_repo,omitempty"`
	CLIAutoUpgrade *bool           `json:"cli_auto_upgrade,omitempty"`
}

func (st Settings) payload() settingsPayload {
	wf := normalizeWorkflow(st.Workflow)
	pol := normalizeUpdatePolicy(st.UpdatePolicy)
	repo := st.UpdateRepo
	cliAuto := st.CLIAutoUpgrade
	return settingsPayload{
		Settings:       &st,
		Roles:          st.Roles,
		Workflow:       &wf,
		UpdatePolicy:   &pol,
		UpdateRepo:     &repo,
		CLIAutoUpgrade: &cliAuto,
	}
}

func (s *Server) superSettings(w http.ResponseWriter, r *http.Request) {
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"settings": sp.st.Settings.payload(), "policies": sp.st.Policies,
		"hook_key": s.hookKey(), "router_dir": sp.routerDir(), "bin": sp.bin,
	})
}

// superSeen: a page of Collie is open in front of you. Its origin goes in
// the notifications' link.
func (s *Server) superSeen(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL  string `json:"url"`
		Away bool   `json:"away"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !strings.HasPrefix(body.URL, "http://") && !strings.HasPrefix(body.URL, "https://") || len(body.URL) > 200 {
		body.URL = ""
	}
	if body.Away {
		s.sup.SeenAway(body.URL)
	} else {
		s.sup.Seen(body.URL)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) superTestNotify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NotifyWebhook *string `json:"notify_webhook"`
		NotifyLark    *bool   `json:"notify_lark"`
		NotifyLevel   string  `json:"notify_level"`
		URL           string  `json:"url"`
	}
	if !decode(w, r, &body) {
		return
	}
	sp := s.sup
	sp.mu.Lock()
	webhookURL := sp.st.Settings.NotifyWebhook
	if body.NotifyWebhook != nil {
		webhookURL = strings.TrimSpace(*body.NotifyWebhook)
	}
	toLark := sp.st.Settings.NotifyLark
	if body.NotifyLark != nil {
		toLark = *body.NotifyLark
	}
	base := sp.notifyBaseURLLocked()
	if strings.HasPrefix(body.URL, "http://") || strings.HasPrefix(body.URL, "https://") {
		if base == "" || (!isLoopbackURL(body.URL)) {
			base = strings.TrimRight(strings.TrimSpace(body.URL), "/")
		}
	}
	sp.mu.Unlock()

	if webhookURL == "" && !toLark {
		writeJSON(w, 400, map[string]any{"error": "请先填写飞书群机器人 Webhook 地址（或勾选 lark-cli 私聊提醒）"})
		return
	}

	ns := []notice{{
		tone:     "done",
		title:    "Collie · 测试通知已连通",
		text:     "飞书通知连接正常。\n当你切走或关闭 Collie 网页时，**Collie 总控汇报**与**各项目独立会话**的任务完成、待确认和报错提醒都会自动推送到这里。",
		hash:     "/#/collie",
		btnLabel: "打开 Collie",
	}}

	var errs []string
	sentCount := 0
	if toLark {
		if err := larkSend(ns, base); err != nil {
			errs = append(errs, "lark-cli："+err.Error())
		} else {
			sentCount++
		}
	}
	if webhookURL != "" {
		if err := webhookSend(webhookURL, ns, base); err != nil {
			errs = append(errs, err.Error())
		} else {
			sentCount++
		}
	}
	if len(errs) > 0 && sentCount == 0 {
		writeJSON(w, 400, map[string]any{"error": strings.Join(errs, "；")})
		return
	}

	// Persist notification settings automatically on successful test so the user's
	// newly entered webhook works right away even before clicking the bottom Save button.
	sp.flushMu.Lock()
	sp.mu.Lock()
	if body.NotifyWebhook != nil {
		sp.st.Settings.NotifyWebhook = webhookURL
	}
	if body.NotifyLark != nil {
		sp.st.Settings.NotifyLark = toLark
	}
	if body.NotifyLevel == "normal" || body.NotifyLevel == "quiet" {
		sp.st.Settings.NotifyLevel = body.NotifyLevel
	}
	sp.markKVDirtyLocked("settings")
	sp.wakeSubscribersLocked()
	sp.mu.Unlock()
	sp.flushMu.Unlock()
	sp.flush()

	out := map[string]any{"ok": true, "saved": true}
	if len(errs) > 0 {
		out["warning"] = strings.Join(errs, "；")
	}
	writeJSON(w, 200, out)
}

// superEarlier is Collie's chat before a given entry, a page at a time,
// oldest first: what the page shows when you scroll back past what it has.
func (s *Server) superEarlier(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mode, raw := "before", q.Get("before")
	for _, key := range []string{"around", "after"} {
		if q.Has(key) {
			if raw != "" {
				writeJSON(w, 400, map[string]string{"error": "one history cursor required"})
				return
			}
			mode, raw = key, q.Get(key)
		}
	}
	n := idNum(raw)
	if n <= 0 || raw != fmt.Sprintf("e%d", n) {
		writeJSON(w, 400, map[string]string{"error": "invalid entry cursor"})
		return
	}
	sp := s.sup
	sp.flush()
	db := sp.readDB()
	const page = 120
	limit := page
	if mode == "around" {
		limit = page / 2
	}
	var entries []*Entry
	var more, newer bool
	if mode != "after" {
		entries = entryHistory(db, mainThread, n, limit+1)
		more = len(entries) > limit
		if more {
			entries = entries[:limit]
		}
		slices.Reverse(entries)
	}
	if mode != "before" {
		// Include the exact anchor in the forward half, but exclude an after cursor.
		start := n
		if mode == "around" {
			start--
		}
		var next []*Entry
		err := loadRows(db, `SELECT data FROM entries WHERE thread = ? AND n > ? ORDER BY n ASC LIMIT ?`,
			func(e *Entry) { next = append(next, e) }, mainThread, start, limit+1)
		if err != nil {
			fail(w, err)
			return
		}
		if mode == "around" && (len(next) == 0 || next[0].ID != raw) {
			writeJSON(w, 404, map[string]string{"error": "找不到这条消息"})
			return
		}
		newer = len(next) > limit
		if newer {
			next = next[:limit]
		}
		entries = append(entries, next...)
	}
	sp.mu.Lock()
	needDB := sp.fillEntryKindsInMemoryLocked(entries)
	sp.mu.Unlock()
	if needDB {
		sp.fillEntryKindsFromStore(db, entries)
	}
	writeJSON(w, 200, map[string]any{"entries": entries, "more": more, "more_newer": newer})
}

// superLark says whom the hub's lark-cli would write to.
func (s *Server) superLark(w http.ResponseWriter, r *http.Request) {
	_, _, who, problem := lark.get(r.URL.Query().Has("fresh"))
	writeJSON(w, 200, map[string]any{"ready": problem == "", "who": who, "problem": problem})
}

func (s *Server) superSaveSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings settingsPayload `json:"settings"`
		Policies []Policy        `json:"policies"`
		Restart  bool            `json:"restart"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := normalizeRoles(body.Settings.Roles); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	for _, profile := range body.Settings.Roles {
		if profile.Machine == "" || profile.Machine == "hub" || profile.Machine == "wlc" {
			continue
		}
		if !slices.ContainsFunc(s.allMachines(), func(m Machine) bool { return m.ID == profile.Machine }) {
			runtimeHTTPError(w, fmt.Errorf("unknown role machine %q", profile.Machine))
			return
		}
	}
	var (
		hasUpdatePolicy bool
		parsedPolicy    string
		hasUpdateRepo   bool
		parsedRepo      string
	)
	if body.Settings.UpdatePolicy != nil {
		p, ok := parseUpdatePolicy(*body.Settings.UpdatePolicy)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "invalid update_policy (expected off, notify, or auto_idle)"})
			return
		}
		hasUpdatePolicy, parsedPolicy = true, p
	}
	if body.Settings.UpdateRepo != nil {
		nr, err := normalizeUpdateRepo(*body.Settings.UpdateRepo)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		hasUpdateRepo, parsedRepo = true, nr
	}
	base := body.Settings.Settings
	if base != nil {
		for _, kind := range []string{base.RouterKind, base.WorkerKind} {
			if kind != "" && kinds[kind] == "" {
				writeJSON(w, 400, map[string]any{"error": "不支持的 Agent 类型，请刷新后重新选择"})
				return
			}
		}
	}
	sp := s.sup
	sp.flushMu.Lock()
	sp.mu.Lock()
	old := sp.st.Settings
	draft := &State{Settings: old, Policies: sp.st.Policies}
	sp.mu.Unlock()
	routerChanged := false
	updateCfgChanged := false
	if base != nil {
		ns := *base
		ns.Roles = old.Roles
		ns.Workflow = normalizeWorkflow(old.Workflow)
		ns.UpdatePolicy = normalizeUpdatePolicy(old.UpdatePolicy)
		ns.UpdateRepo = old.UpdateRepo
		ns.CLIAutoUpgrade = old.CLIAutoUpgrade
		if _, ok := kinds[ns.RouterKind]; !ok {
			ns.RouterKind = old.RouterKind
		}
		if _, ok := kinds[ns.WorkerKind]; !ok {
			ns.WorkerKind = old.WorkerKind
		}
		if ns.NotifyLevel != "normal" {
			ns.NotifyLevel = "quiet"
		}
		for _, p := range []*string{&ns.RouterModel, &ns.RouterEffort, &ns.WorkerModel, &ns.WorkerEffort} {
			if *p = strings.TrimSpace(*p); !modelNameRe.MatchString(*p) {
				*p = ""
			}
		}
		if ns.DreamAt != "off" {
			var h, m int
			if _, err := fmt.Sscanf(ns.DreamAt, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
				ns.DreamAt = ""
			} else {
				ns.DreamAt = fmt.Sprintf("%02d:%02d", h, m)
			}
		}
		if ns.RotateMaxTokens < 0 {
			ns.RotateMaxTokens = -1
		} else if !validContextWindowTokens(ns.RotateMaxTokens) {
			ns.RotateMaxTokens = 0
		}
		if ns.RotatePct > 95 || (ns.RotatePct > 0 && ns.RotatePct < 20) {
			ns.RotatePct = 0
		} else if ns.RotatePct < 0 {
			ns.RotatePct = -1
		}
		ns.RouterMachine = s.machineByName(ns.RouterMachine)
		ns.WorkerMachine = s.machineByName(ns.WorkerMachine)
		if ns.WorkerMachine == "" {
			// Paths on other computers are resolved there, against their home.
			ns.WorkerCwd = s.expand(ns.WorkerCwd)
		} else if ns.WorkerCwd == "" || ns.WorkerCwd == s.home {
			ns.WorkerCwd = "~"
		}
		ns.RouterEffort = s.clampEffortFor(ns.RouterMachine, ns.RouterKind, ns.RouterModel, ns.RouterEffort)
		ns.WorkerEffort = s.clampEffortFor(ns.WorkerMachine, ns.WorkerKind, ns.WorkerModel, ns.WorkerEffort)
		routerChanged = kinds[ns.RouterKind] != kinds[old.RouterKind] ||
			ns.RouterMachine != old.RouterMachine ||
			ns.RouterModel != old.RouterModel ||
			ns.RouterEffort != old.RouterEffort ||
			strings.Join(ns.RouterArgs, " ") != strings.Join(old.RouterArgs, " ")
		draft.Settings = ns
	}
	if body.Settings.Roles != nil {
		draft.Settings.Roles = body.Settings.Roles
	}
	if body.Settings.Workflow != nil {
		draft.Settings.Workflow = normalizeWorkflow(*body.Settings.Workflow)
	} else {
		draft.Settings.Workflow = normalizeWorkflow(draft.Settings.Workflow)
	}
	if hasUpdatePolicy {
		if draft.Settings.UpdatePolicy != parsedPolicy {
			updateCfgChanged = true
		}
		draft.Settings.UpdatePolicy = parsedPolicy
	} else {
		draft.Settings.UpdatePolicy = normalizeUpdatePolicy(draft.Settings.UpdatePolicy)
	}
	if hasUpdateRepo {
		if draft.Settings.UpdateRepo != parsedRepo {
			updateCfgChanged = true
		}
		draft.Settings.UpdateRepo = parsedRepo
	}
	cliAutoTurnedOn := false
	if body.Settings.CLIAutoUpgrade != nil {
		nextVal := *body.Settings.CLIAutoUpgrade
		if !draft.Settings.CLIAutoUpgrade && nextVal {
			cliAutoTurnedOn = true
		}
		draft.Settings.CLIAutoUpgrade = nextVal
	}
	if body.Policies != nil {
		valid := []Policy{}
		for _, p := range body.Policies {
			if p.Source != "" && (p.Action == "respond" || p.Action == "candidate" || p.Action == "observe" || p.Action == "ignore") {
				p.Secret = strings.TrimSpace(p.Secret)
				valid = append(valid, p)
			}
		}
		draft.Policies = valid
	}
	if err := saveStateDelta(sp.db, draft, &stateDelta{kv: map[string]bool{"settings": true, "policies": true}}); err != nil {
		sp.flushMu.Unlock()
		fail(w, err)
		return
	}
	sp.mu.Lock()
	sp.st.Settings, sp.st.Policies = draft.Settings, draft.Policies
	if routerChanged {
		sp.cancelRouterRetryLocked()
		sp.routerLaunchAt = time.Time{}
	}
	sp.wakeSubscribersLocked()
	settingsOut := sp.st.Settings.payload()
	policiesOut := sp.st.Policies
	sp.mu.Unlock()
	sp.flushMu.Unlock()
	if updateCfgChanged {
		s.updateMgr().NotifyConfigChanged()
	}
	if cliAutoTurnedOn {
		s.cliUpdateMgr().NotifyAutoUpgradeEnabled()
	}
	doRestart := body.Restart && routerChanged
	if base != nil {
		go func(restart bool) { // ROUTER.md quotes some settings (where workers go)
			if err := sp.writeRouterFiles(); err != nil {
				log.Printf("router files: %v", err)
			}
			if restart {
				_ = sp.RestartRouter(context.Background())
			}
		}(doRestart)
	}
	writeJSON(w, 200, map[string]any{"settings": settingsOut, "policies": policiesOut, "restarted": doRestart})
}

func (s *Server) superRestartRouter(w http.ResponseWriter, r *http.Request) {
	s.sup.RestartRouter(r.Context())
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (s *Server) superInterruptRouter(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	sp := s.sup
	live, _ := sp.liveAgents(ctx)
	a, ok := live[routerName]

	// Drain any queued triggers bound for Collie so the next tick does NOT
	// immediately wake Collie right back up 1s after the human clicked Stop!
	sp.mu.Lock()
	guardGen := sp.instructions.gen.Load()
	wasBusy := !sp.routerAskedAt.IsZero() || (ok && a.Status == "working")
	sp.routerAskedAt = time.Time{}
	sp.lastRouter = nil
	sp.routerBlocked = nil
	drained := 0
	for _, t := range sp.st.Triggers {
		if t.Status != "queued" {
			continue
		}
		if len(t.Targets) == 0 || contains(t.Targets, routerName) {
			t.Targets = remove(t.Targets, routerName)
			sp.markTriggerDirtyLocked(t.ID)
			if len(t.Targets) == 0 {
				t.Status = "ignored"
				drained++
			}
		}
	}
	if wasBusy || drained > 0 {
		sp.addEntryLocked("event", mainThread, "已按你的指令中止当前编排", "", "info")
	}
	sp.mu.Unlock()

	defer sp.verifyInstructionsGuard(guardGen, true)
	if !ok || a.Pane == "" {
		writeJSON(w, 200, map[string]any{"ok": true, "drained": drained})
		return
	}
	_ = sp.interruptRouterEngine(ctx)
	writeJSON(w, 200, map[string]any{"ok": true, "drained": drained})
}

// ---------------------------------------------------------------- webhooks

func verifyWebhookHMAC256(secret string, body []byte, sigHeader string) bool {
	if secret == "" {
		return false
	}
	sigHeader = strings.TrimSpace(sigHeader)
	if !strings.HasPrefix(sigHeader, "sha256=") {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(sigHeader, "sha256="))
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// webhook ingests external events (GitHub, Feishu/Lark, anything that can
// POST JSON). It acknowledges immediately; filtering and routing happen in
// the inbox, never in the request path.
func (s *Server) webhook(w http.ResponseWriter, r *http.Request) {
	src := strings.ToLower(r.PathValue("source"))
	if !nameRe.MatchString(src) {
		writeJSON(w, 400, map[string]any{"error": "bad source name"})
		return
	}
	s.sup.mu.Lock()
	pol := s.sup.st.policyFor("webhook:" + src)
	s.sup.mu.Unlock()
	secret := strings.TrimSpace(pol.Secret)

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		writeJSON(w, 413, map[string]any{"error": "request body too large"})
		return
	}

	if secret != "" {
		if !verifyWebhookHMAC256(secret, raw, r.Header.Get("X-Hub-Signature-256")) {
			writeJSON(w, 401, map[string]any{"error": "invalid webhook signature"})
			return
		}
	} else {
		key := r.URL.Query().Get("key")
		want := s.hookKey()
		if subtle.ConstantTimeCompare([]byte(key), []byte(want)) != 1 && !ownerIdentity(s.identity(r)) {
			writeJSON(w, 401, map[string]any{"error": "bad hook key"})
			return
		}
	}

	var payload map[string]any
	json.Unmarshal(raw, &payload)

	// Feishu/Lark URL verification handshake.
	if payload["type"] == "url_verification" {
		writeJSON(w, 200, map[string]any{"challenge": payload["challenge"]})
		return
	}

	thread, from, text, idem := genericEvent(src, payload, raw, r)
	switch {
	case r.Header.Get("X-GitHub-Event") != "":
		thread, from, text = githubEvent(r.Header.Get("X-GitHub-Event"), payload)
		idem = r.Header.Get("X-GitHub-Delivery")
	case payload["header"] != nil && payload["event"] != nil:
		thread, from, text, idem = feishuEvent(payload)
	}
	if text == "" {
		writeJSON(w, 202, map[string]any{"ok": true, "ignored": "empty event"})
		return
	}
	t := s.sup.Ingest("webhook:"+src, thread, from, text, idem, "", "")
	res := map[string]any{"ok": true}
	if t != nil {
		_ = s.sup.flush()
		s.sup.mu.Lock()
		res["trigger"], res["action"], res["status"] = t.ID, t.Action, t.Status
		s.sup.mu.Unlock()
	} else {
		res["duplicate"] = true
	}
	writeJSON(w, 202, res)
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprintf("%.0f", x)
	}
	return ""
}

func dig(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

func genericEvent(src string, p map[string]any, raw []byte, r *http.Request) (thread, from, text, idem string) {
	thread = r.Header.Get("X-Collie-Thread")
	if thread == "" {
		thread = str(p["thread"])
	}
	if thread == "" {
		thread = src
	}
	if !strings.Contains(thread, ":") {
		thread = src + ":" + thread
	}
	from = str(p["from"])
	text = str(p["text"])
	if text == "" {
		text = clip(string(raw), 4000)
	}
	idem = r.Header.Get("X-Idempotency-Key")
	if idem == "" {
		idem = str(p["id"])
	}
	return
}

func githubEvent(kind string, p map[string]any) (thread, from, text string) {
	repo := str(dig(p, "repository", "full_name"))
	num := str(dig(p, "issue", "number"))
	if num == "" {
		num = str(dig(p, "pull_request", "number"))
	}
	if num == "" {
		num = str(p["number"])
	}
	thread = "github:" + repo
	if num != "" {
		thread += "#" + num
	}
	from = str(dig(p, "sender", "login"))
	title := str(dig(p, "issue", "title"))
	if title == "" {
		title = str(dig(p, "pull_request", "title"))
	}
	body := str(dig(p, "comment", "body"))
	if body == "" {
		body = str(dig(p, "review", "body"))
	}
	if body == "" {
		body = str(dig(p, "issue", "body"))
	}
	if body == "" {
		body = str(dig(p, "pull_request", "body"))
	}
	url := str(dig(p, "comment", "html_url"))
	if url == "" {
		url = str(dig(p, "issue", "html_url"))
	}
	if url == "" {
		url = str(dig(p, "pull_request", "html_url"))
	}
	if kind == "check_run" || kind == "workflow_run" || kind == "check_suite" {
		name := str(dig(p, kind, "name"))
		concl := str(dig(p, kind, "conclusion"))
		branch := str(dig(p, kind, "head_branch"))
		url = str(dig(p, kind, "html_url"))
		if concl == "" {
			return thread, from, ""
		}
		return thread, from, fmt.Sprintf("GitHub %s %q on %s: %s\n%s", kind, name, branch, concl, url)
	}
	text = fmt.Sprintf("GitHub %s/%s on %s: %s\n%s\n%s", kind, str(p["action"]), thread, title, clip(body, 2500), url)
	return thread, from, strings.TrimSpace(text)
}

func feishuEvent(p map[string]any) (thread, from, text, idem string) {
	idem = str(dig(p, "header", "event_id"))
	msg, _ := dig(p, "event", "message").(map[string]any)
	if msg == nil {
		return "feishu:events", "", clip(fmt.Sprint(p["event"]), 2000), idem
	}
	chat := str(msg["chat_id"])
	root := str(msg["root_id"])
	if root == "" {
		root = str(msg["message_id"])
	}
	thread = "feishu:" + chat + ":" + root
	from = str(dig(p, "event", "sender", "sender_id", "open_id"))
	var content struct {
		Text string `json:"text"`
	}
	json.Unmarshal([]byte(str(msg["content"])), &content)
	text = content.Text
	if text == "" {
		text = "[" + str(msg["message_type"]) + " message]"
	}
	return thread, from, "Feishu message in " + chat + ":\n" + text, idem
}

// machineByName accepts a machine id or its display name ("" or "hub" = the
// hub's own machine).
func (s *Server) machineByName(n string) string {
	n = strings.TrimSpace(n)
	if n == "" || n == "hub" || n == "local" {
		return ""
	}
	for _, m := range s.allMachines() {
		if m.ID == n || strings.EqualFold(m.Name, n) {
			return m.ID
		}
	}
	return n
}

// modelNameRe: model ids and effort names go onto a command line as one argument.
var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9._:/@\[\]-]{0,120}$`)

// superAnswer: the router answers a dialog a worker is stuck on, by choice
// number, label words or "esc". The human sees what it picked.
type workerAnswer struct {
	Worker    string `json:"worker"`
	Choice    string `json:"choice"`
	Reason    string `json:"reason,omitempty"`
	RequestID string `json:"request_id"`
	Version   int64  `json:"version"`
}

// isHumanApprovalCaller distinguishes a human browser/paired session from the
// router CLI by transport authentication context (fail-closed for CLI callers).
func (s *Server) isHumanApprovalCaller(r *http.Request, by string) bool {
	if r == nil || by == routerName {
		return false
	}
	if r.URL != nil && r.URL.Path == "/api/super/answer" {
		return false
	}
	if strings.TrimSpace(r.Header.Get("X-Collie-Router-CLI")) != "" {
		return false
	}
	master, d := s.identity(r)
	if d != nil {
		return d.Kind == "browser"
	}
	if master {
		// Master token via browser cookie is a human UI session; raw Bearer master
		// token is CLI/automation and must not grant persistent approvals.
		_, err := r.Cookie(cookieName)
		return err == nil
	}
	return false
}

func (s *Server) superAnswer(w http.ResponseWriter, r *http.Request) {
	var body workerAnswer
	if !decode(w, r, &body) {
		return
	}
	s.answerWorker(w, r, body, routerName)
}

func (s *Server) answerWorker(w http.ResponseWriter, r *http.Request, body workerAnswer, by string) {
	isHuman := s.isHumanApprovalCaller(r, by)
	sp := s.sup
	sp.requestMu.Lock()
	defer sp.requestMu.Unlock()
	sp.mu.Lock()
	wk := sp.st.Workers[body.Worker]
	if wk != nil && structuredDriver(wk.Driver) && !wk.Ended && !wk.Stopped {
		native := body.RequestID == ""
		if !native {
			card, e := sp.ledger.GetRequest(body.RequestID)
			native = e == nil && card.NativeRequestID != ""
		}
		if native {
			copy := *wk
			sp.mu.Unlock()
			sp.requestMu.Unlock()
			err := func() error {
				release := sp.slots.acquire(r.Context(), copy, true)
				if release == nil {
					return r.Context().Err()
				}
				defer release()
				defer func() { sp.mu.Lock(); sp.wakeEngineLocked(copy.Name); sp.mu.Unlock() }()
				return sp.engineAnswer(r.Context(), copy, body, by, isHuman)
			}()
			sp.requestMu.Lock()
			if err != nil {
				runtimeHTTPError(w, err)
				return
			}
			res := map[string]any{"ok": true, "picked": body.Choice}
			if reason := strings.TrimSpace(body.Reason); reason != "" {
				res["reason"] = reason
			}
			writeJSON(w, 200, res)
			return
		}
	}
	if body.RequestID != "" {
		card, err := sp.ledger.GetRequest(body.RequestID)
		if err == nil && (wk == nil || wk.Ended || wk.Stopped || wk.AttemptID != card.AttemptID || card.Version != body.Version || card.Status != "open") {
			err = ErrRequestVersion
		}
		if err != nil {
			sp.mu.Unlock()
			runtimeHTTPError(w, err)
			return
		}
		if card.Kind != "approval" {
			receipt, err := sp.answerTextLocked(card, by, body.Choice)
			sp.mu.Unlock()
			if err != nil {
				runtimeHTTPError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "receipt": receipt})
			return
		}
	}
	sp.mu.Unlock()
	writeJSON(w, 404, map[string]any{"error": "no running worker " + body.Worker})
}

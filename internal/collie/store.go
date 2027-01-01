package collie

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Durable state for the super-agent: the trigger inbox, threads, workers,
// the human-facing conversation, timers, source policies and settings.
// It lives in one JSON file so the router/worker sessions (compute) can be
// restarted at any time without losing what the system knows (state).

type Trigger struct {
	Revocable bool `json:"revocable,omitempty"` // Plain native follow-up, before dispatch selection.
	SourceAttemptID string `json:"source_attempt_id,omitempty"`
	MemoryProject string    `json:"memory_project,omitempty"`
	MemoryTask    string    `json:"memory_task,omitempty"`
	MemoryHints   []string  `json:"memory_hints,omitempty"`

	AttemptID string    `json:"attempt_id,omitempty"`
	OutboxID  string    `json:"outbox_id,omitempty"`
	ID        string    `json:"id"`
	Source    string    `json:"source"` // chat | timer | worker | webhook:<name> | system
	Thread    string    `json:"thread"`
	From      string    `json:"from,omitempty"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
	Action    string    `json:"action"` // respond | candidate | ignore (fast-path decision)
	Status    string    `json:"status"` // queued | delivered | ignored | observed
	Targets   []string  `json:"targets,omitempty"`
	Key       string    `json:"key,omitempty"` // idempotency key
	Ref       string    `json:"ref,omitempty"` // related object id (worker, timer…)
}

type Thread struct {
	ID          string    `json:"id"`
	Title       string    `json:"title,omitempty"`
	Subscribers []string  `json:"subscribers"`
	LastAt      time.Time `json:"last_at"`
	Triggers    []string  `json:"triggers"`
}

type Worker struct {
	Identity *dispatchIdentity `json:"identity,omitempty"`
	pollDue     time.Time
	pollDelay   time.Duration
	pollVersion uint64
	Driver     string    `json:"driver,omitempty"`
	HandleID   string    `json:"handle_id,omitempty"`
	Epoch      uint64    `json:"epoch,omitempty"`
	Generation uint64    `json:"generation,omitempty"`
	EngineOpen *OpenSpec `json:"engine_open,omitempty"` // durable until the node confirms launch

	DetailPending bool `json:"detail_pending,omitempty"` // set only in lightweight snapshots
	OriginEntry string `json:"origin_entry,omitempty"`
	ReworkMode     string `json:"rework_mode,omitempty"`
	ReviewOfTaskID string `json:"review_of_task_id,omitempty"`
	ApprovalID string `json:"approval_id,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	AttemptID  string `json:"attempt_id,omitempty"`
	// The chosen receipt owner stays fixed across tunnel and binary upgrades.
	NodeReceipts    bool `json:"node_receipts,omitempty"`
	DeliveryPending bool `json:"delivery_pending,omitempty"`
	LaunchPending   bool `json:"launch_pending,omitempty"`

	Name         string    `json:"name"`
	Role         string    `json:"role,omitempty"`
	RoleNote     string    `json:"role_note,omitempty"`
	Kind         string    `json:"kind"`
	Machine      string    `json:"machine,omitempty"` // "" = the hub's own machine
	Cwd          string    `json:"cwd"`
	WorktreePath     string    `json:"worktree_path,omitempty"`      // isolated git worktree created by --worktree
	WorktreeRepo     string    `json:"worktree_repo,omitempty"`      // parent git repo root for worktree cleanup
	WorktreeBranch   string    `json:"worktree_branch,omitempty"`    // named git branch collie/<worker>-<hash8>
	WorktreeBaseRef   string    `json:"worktree_base_ref,omitempty"`   // base git ref when worktree was created
	WorktreeBaseSHA   string    `json:"worktree_base_sha,omitempty"`   // base commit SHA when worktree was created
	WorktreeBaseDrift string    `json:"worktree_base_drift,omitempty"` // local-ref behind warning attached at spawn
	WorktreeRetained  bool      `json:"worktree_retained,omitempty"`   // true if worktree was preserved due to uncommitted/unmerged work
	WorktreeNote      string    `json:"worktree_note,omitempty"`       // retention reason and manual cleanup hint
	spawnWarning      string
	Task         string    `json:"task"`
	Thread      string    `json:"thread"`
	PaneID      string    `json:"pane_id,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	StartedAt   int64     `json:"started_at,omitempty"`
	Model        string    `json:"model,omitempty"`         // asked for when spawned (empty: the default)
	Effort       string    `json:"effort,omitempty"`        // likewise
	ActualModel  string    `json:"actual_model,omitempty"`  // canonical model resolved by preflight or engine
	ActualEffort string    `json:"actual_effort,omitempty"` // canonical effort resolved by preflight or engine
	// Run is the model and effort it was launched with, settings' defaults
	// applied; "" is the agent's own default. Nil for workers from before.
	Run        *[2]string `json:"run,omitempty"`
	Status     string     `json:"status"` // starting | working | idle | done | blocked | waiting | retrying | error | unknown | gone | failed
	Note       string     `json:"note,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	UndeliveredFollowups string `json:"undelivered_followups,omitempty"`
	RetryCount int        `json:"retry_count,omitempty"`
	MachineOffline bool `json:"machine_offline,omitempty"`
	FirstTurn  string     `json:"first_turn,omitempty"` // queued, delivered, or reported (until its pane settles)
	LastReport string     `json:"last_report,omitempty"`
	Artifacts  []ReportArtifact `json:"artifacts,omitempty"`
	ReportAt   time.Time  `json:"report_at,omitempty"`
	IdleSince  *time.Time `json:"idle_since,omitempty"`
	Ended      bool       `json:"ended,omitempty"`
	Stopped    bool       `json:"stopped,omitempty"`
	Keep       bool       `json:"keep,omitempty"`
	Hibernating   bool    `json:"hibernating,omitempty"`
	StartupFailed bool    `json:"startup_failed,omitempty"`
	// SpawnedFresh is true when Collie spawned this worker session itself (or
	// resumed an earlier Collie-spawned worker session), rather than attaching to
	// a user-created session.
	SpawnedFresh bool `json:"spawned_fresh,omitempty"`
	// Session is its agent's conversation id, kept after it stops so a later
	// `spawn --resume` can carry on where it left off.
	Session string `json:"session,omitempty"`
	Topic   string `json:"topic,omitempty"`
	Label   string `json:"label,omitempty"`

	historicalPTY   bool // read-only projection of a retired worker row
	missedSnapshots int // consecutive successful polls missing this worker, scoped to its incarnation
}

const (
	PickStatePicked     = "picked"
	PickStateCustom     = "custom"
	PickStateDismissed  = "dismissed"
	PickStateSuperseded = "superseded"
	PickStateReceded    = "receded"
)

// DecisionPick records how a pending --opt or --check entry was resolved.
type DecisionPick struct {
	State  string    `json:"state"`            // picked | custom | dismissed | superseded | receded
	Choice string    `json:"choice,omitempty"` // matched option label when state == "picked"
	At     time.Time `json:"at"`
	By     string    `json:"by,omitempty"` // resolving entry ID (user reply or newer superseding card)
}

// Entry is one line of the human-facing super-agent conversation.
type Entry struct {
	Machine string `json:"machine,omitempty"` // Recorded file context for main chat. "hub" distinguishes local from older, unbound entries.
	ProjectID string `json:"project_id,omitempty"`
	ClientID string `json:"client_id,omitempty"` // correlates a browser send with its HTTP receipt and stream echo
	ID     string    `json:"id"`
	Role   string    `json:"role"` // user | collie | event
	Thread string    `json:"thread"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
	Ref    string    `json:"ref,omitempty"`
	Tone   string    `json:"tone,omitempty"` // event flavour: spawn | done | blocked | info | error
	Kind   string    `json:"kind,omitempty"` // normalized agent kind for worker/dispatch events: codex | agy | claude | gemini
	Topic  string    `json:"topic,omitempty"`
	// What a reply is about, when Collie said (collie reply --re): copied at
	// the time, so it still reads right after the original is trimmed away.
	Re *Quote `json:"re,omitempty"`
	// Quick-reply choices Collie offered with its question; tapped to answer.
	Options []string `json:"options,omitempty"`
	// Marked by Collie (--check) when a reply without options still awaits the human's review or action.
	Check bool `json:"check,omitempty"`
	// Marked by Collie (--interim) for brief dispatch/progress updates that fold once the final summary lands.
	Interim bool `json:"interim,omitempty"`
	// DecisionPick records how an --opt or --check card left pending.
	Pick *DecisionPick `json:"pick,omitempty"`
}

// A Quote is what a reply answers: a message of yours, a worker's work, a timer.
type Quote struct {
	Excerpt bool `json:"excerpt,omitempty"` // Text contains a selection from the referenced entry
	Entry  string `json:"entry,omitempty"`  // your message it answers
	Worker string `json:"worker,omitempty"` // or the worker it is about
	Kind   string `json:"kind,omitempty"`   // normalized agent kind for worker quotes: codex | agy | claude | gemini
	Who    string `json:"who"`              // 你 | the worker's name | 定时
	Text   string `json:"text"`
}

type Timer struct {
	ID      string     `json:"id"`
	Spec    string     `json:"spec"` // "in 30m" | "every 2h" | "daily 09:00" | "weekdays 09:00" | "weekly mon,thu 09:00" | "at 2026-11-18 09:00"
	Thread  string     `json:"thread"`
	Target  string     `json:"target,omitempty"` // worker name; empty = router
	Text    string     `json:"text"`
	NextRun time.Time  `json:"next_run"`
	LastRun *time.Time `json:"last_run,omitempty"`
	Enabled bool       `json:"enabled"`
	Owner   string     `json:"owner,omitempty"`
}

// Policy is the deterministic fast-path filter for one trigger source.
type Policy struct {
	Source string   `json:"source"`           // e.g. webhook:github, webhook:feishu, webhook:*
	Action string   `json:"action"`           // respond | candidate | observe | ignore
	Allow  []string `json:"allow,omitempty"`
	Secret string   `json:"secret,omitempty"` // optional HMAC-SHA256 secret for X-Hub-Signature-256
}

type RoleProfile struct {
	Name              string `json:"name"`
	Note              string `json:"note,omitempty"`
	Machine           string `json:"machine,omitempty"`
	Kind              string `json:"kind"`
	Model             string `json:"model,omitempty"`
	Effort            string `json:"effort,omitempty"`
	Sandbox           string `json:"sandbox,omitempty"`
	PermissionCeiling string `json:"permission_ceiling,omitempty"`
}

func normalizeRoles(roles []RoleProfile) error {
	names := make(map[string]bool, len(roles))
	for i := range roles {
		r := &roles[i]
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" {
			return fmt.Errorf("roles[%d]: name is required", i)
		}
		if names[r.Name] {
			return fmt.Errorf("duplicate role name %q", r.Name)
		}
		names[r.Name] = true
		r.Kind = kinds[strings.TrimSpace(r.Kind)]
		if r.Kind != "codex" && r.Kind != "agy" {
			return fmt.Errorf("role %q: kind must be codex or agy", r.Name)
		}
		r.Machine = strings.TrimSpace(r.Machine)
		if r.Machine != "" && !receiptID.MatchString(r.Machine) {
			return fmt.Errorf("role %q: invalid machine ID", r.Name)
		}
		r.Note = strings.TrimSpace(r.Note)
		r.Model, r.Effort = strings.TrimSpace(r.Model), strings.TrimSpace(r.Effort)
		if !modelNameRe.MatchString(r.Model) || !modelNameRe.MatchString(r.Effort) {
			return fmt.Errorf("role %q: invalid model or effort", r.Name)
		}
		r.Sandbox = strings.ToLower(strings.TrimSpace(r.Sandbox))
		switch r.Sandbox {
		case "", "read-only", "workspace-write", "sandbox", "danger-full-access":
		default:
			return fmt.Errorf("role %q: unsupported sandbox %q", r.Name, r.Sandbox)
		}
		if perms := parseRolePermissionCeiling(r.PermissionCeiling); len(perms) > 0 {
			r.PermissionCeiling = strings.Join(perms, ",")
		} else {
			r.PermissionCeiling = ""
		}
	}
	return nil
}

const (
	WorkflowFast     = "fast"
	WorkflowRigorous = "rigorous"
	WorkflowCustom   = "custom"
)

type WorkflowSteps struct {
	PlanFirst    string `json:"plan_first"`
	SplitRoles   string `json:"split_roles"`
	FullTest     string `json:"full_test"`
	ReleaseSmoke string `json:"release_smoke"`
	ChromeQA     string `json:"chrome_qa"`
}

type WorkflowConfig struct {
	Mode  string        `json:"mode"`
	Steps WorkflowSteps `json:"steps"`
}

func defaultWorkflowConfig() WorkflowConfig {
	return WorkflowConfig{
		Mode: WorkflowFast,
		Steps: WorkflowSteps{
			PlanFirst:    WorkflowFast,
			SplitRoles:   WorkflowFast,
			FullTest:     WorkflowFast,
			ReleaseSmoke: WorkflowFast,
			ChromeQA:     WorkflowFast,
		},
	}
}

func normalizeWorkflow(in WorkflowConfig) WorkflowConfig {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	raw := [5]string{
		in.Steps.PlanFirst,
		in.Steps.SplitRoles,
		in.Steps.FullTest,
		in.Steps.ReleaseSmoke,
		in.Steps.ChromeQA,
	}
	var parsed [5]string
	fastCount, rigCount := 0, 0
	for i, v := range raw {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case WorkflowFast:
			parsed[i] = WorkflowFast
			fastCount++
		case WorkflowRigorous:
			parsed[i] = WorkflowRigorous
			rigCount++
		}
	}
	mixed := fastCount > 0 && rigCount > 0
	if !mixed && (mode == WorkflowFast || mode == WorkflowRigorous) {
		return WorkflowConfig{
			Mode: mode,
			Steps: WorkflowSteps{
				PlanFirst:    mode,
				SplitRoles:   mode,
				FullTest:     mode,
				ReleaseSmoke: mode,
				ChromeQA:     mode,
			},
		}
	}
	for i := range parsed {
		if parsed[i] == "" {
			parsed[i] = WorkflowFast
		}
	}
	out := WorkflowConfig{
		Steps: WorkflowSteps{
			PlanFirst:    parsed[0],
			SplitRoles:   parsed[1],
			FullTest:     parsed[2],
			ReleaseSmoke: parsed[3],
			ChromeQA:     parsed[4],
		},
	}
	rigTotal := 0
	for _, v := range parsed {
		if v == WorkflowRigorous {
			rigTotal++
		}
	}
	switch rigTotal {
	case 0:
		out.Mode = WorkflowFast
	case len(parsed):
		out.Mode = WorkflowRigorous
	default:
		out.Mode = WorkflowCustom
	}
	return out
}

func workflowTriggerHeader(in WorkflowConfig) string {
	w := normalizeWorkflow(in)
	switch w.Mode {
	case WorkflowFast:
		return "[Workflow: fast]"
	case WorkflowRigorous:
		return "[Workflow: rigorous]"
	default:
		items := []struct {
			key string
			val string
		}{
			{"plan_first", w.Steps.PlanFirst},
			{"split_roles", w.Steps.SplitRoles},
			{"full_test", w.Steps.FullTest},
			{"release_smoke", w.Steps.ReleaseSmoke},
			{"chrome_qa", w.Steps.ChromeQA},
		}
		var rig, fast []string
		for _, it := range items {
			if it.val == WorkflowRigorous {
				rig = append(rig, it.key)
			} else {
				fast = append(fast, it.key)
			}
		}
		return fmt.Sprintf("[Workflow: custom | rigorous=%s | fast=%s]", strings.Join(rig, ","), strings.Join(fast, ","))
	}
}

const (
	UpdatePolicyOff      = "off"
	UpdatePolicyNotify   = "notify"
	UpdatePolicyAutoIdle = "auto_idle"
)

func parseUpdatePolicy(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", UpdatePolicyNotify:
		return UpdatePolicyNotify, true
	case UpdatePolicyOff:
		return UpdatePolicyOff, true
	case UpdatePolicyAutoIdle:
		return UpdatePolicyAutoIdle, true
	default:
		return "", false
	}
}

func normalizeUpdatePolicy(raw string) string {
	if p, ok := parseUpdatePolicy(raw); ok {
		return p
	}
	return UpdatePolicyNotify
}

func isRepoSlugPart(s string) bool {
	if s == "" || len(s) > 100 || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func normalizeUpdateRepo(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	for _, prefix := range []string{"https://github.com/", "http://github.com/"} {
		if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			s = s[len(prefix):]
			break
		}
	}
	s = strings.TrimSuffix(strings.TrimRight(s, "/"), ".git")
	parts := strings.Split(s, "/")
	if len(parts) != 2 || !isRepoSlugPart(parts[0]) || !isRepoSlugPart(parts[1]) {
		return "", fmt.Errorf("invalid update repository %q (expected owner/repo)", raw)
	}
	return parts[0] + "/" + parts[1], nil
}

type Settings struct {
	Roles         []RoleProfile  `json:"roles,omitempty"`
	Workflow      WorkflowConfig `json:"workflow"`
	RouterKind    string         `json:"router_kind"`
	RouterMachine string        `json:"router_machine,omitempty"`
	RouterArgs    []string      `json:"router_args,omitempty"`
	// Model and thinking effort, "" for the agent's own default.
	RouterModel   string `json:"router_model,omitempty"`
	RouterEffort  string `json:"router_effort,omitempty"`
	WorkerModel   string `json:"worker_model,omitempty"`
	WorkerEffort  string `json:"worker_effort,omitempty"`
	WorkerKind    string `json:"worker_kind"`
	WorkerCwd     string `json:"worker_cwd"`
	WorkerMachine string `json:"worker_machine"`
	NotifyWebhook string `json:"notify_webhook,omitempty"`
	// Also send them from the hub's lark-cli (its bot, to whoever is logged in).
	NotifyLark  bool   `json:"notify_lark,omitempty"`
	NotifyLevel string `json:"notify_level"` // quiet | normal
	// Collie starts itself in a fresh session (memory.md carries over) once its
	// context is this full: 0 means the default (60), -1 never.
	RotatePct       int `json:"rotate_pct,omitempty"`
	RotateMaxTokens int `json:"rotate_max_tokens,omitempty"` // zero uses env/default, negative disables the soft cap
	// When Collie dreams (reviews recent sessions and tidies its memory):
	// "HH:MM" each night, "" for 04:00, "off" never.
	DreamAt string `json:"dream_at,omitempty"`
	// Idle managed worker hibernation GC thresholds (0 = defaults: 120 min, 6 live/machine; <0 = off).
	WorkerIdleGCMinutes     int `json:"worker_idle_gc_minutes,omitempty"`
	WorkerMaxLivePerMachine int `json:"worker_max_live_per_machine,omitempty"`
	// Self-update policy and optional custom GitHub repo ("owner/repo").
	UpdatePolicy string `json:"update_policy,omitempty"` // off | notify (default) | auto_idle
	UpdateRepo   string `json:"update_repo,omitempty"`   // "" -> env COLLIE_REPO or Tdcle/collie
	// Agent CLI idle auto-upgrade toggle (default false).
	CLIAutoUpgrade bool `json:"cli_auto_upgrade,omitempty"`
}

type workerStart struct {
	Name   string    `json:"name"`
	At     time.Time `json:"at"`
	Result string    `json:"result"`
	Detail string    `json:"detail,omitempty"`
}

type State struct {
	restart *deliveryCheckpoint // private SQLite checkpoint, excluded from public snapshots
	WorkerStarts map[string]map[string]workerStart `json:"worker_starts,omitempty"`
	Seq          int                               `json:"seq"`
	Triggers     []*Trigger                        `json:"triggers"`
	Threads      map[string]*Thread                `json:"threads"`
	Workers      map[string]*Worker                `json:"workers"`
	Entries      []*Entry                          `json:"entries"`
	Dismissed    map[string]bool                   `json:"dismissed,omitempty"`
	Timers       []*Timer                          `json:"timers"`
	Policies     []Policy                          `json:"policies"`
	Settings     Settings                          `json:"settings"`
}

func defaultState(home string) *State {
	return &State{
		WorkerStarts: map[string]map[string]workerStart{},
		Threads:      map[string]*Thread{},
		Workers:      map[string]*Worker{},
		Dismissed:    map[string]bool{},
		Policies: []Policy{
			{Source: "webhook:github", Action: "candidate"},
			{Source: "webhook:feishu", Action: "candidate"},
			{Source: "webhook:*", Action: "candidate"},
		},
		Settings: Settings{
			Roles:        []RoleProfile{},
			Workflow:     defaultWorkflowConfig(),
			RouterKind:   "codex",
			WorkerKind:   "codex",
			WorkerCwd:    home,
			NotifyLevel:  "normal",
			UpdatePolicy: UpdatePolicyNotify,
		},
	}
}

func (st *State) nextID(prefix string) string {
	st.Seq++
	return prefix + strconv.Itoa(st.Seq)
}

const keepEndedWorkers = 80

func workerRecency(w *Worker) time.Time {
	t := w.CreatedAt
	if w.ReportAt.After(t) {
		t = w.ReportAt
	}
	if w.IdleSince != nil && w.IdleSince.After(t) {
		t = *w.IdleSince
	}
	return t
}

func (st *State) trim() {
	const keepTriggers, keepEntries = 600, 600
	if n := len(st.Triggers); n > keepTriggers {
		older := st.Triggers[:n-keepTriggers]
		kept := make([]*Trigger, 0, keepTriggers)
		for _, t := range older {
			if t.Status == "queued" { kept = append(kept, t) }
		}
		st.Triggers = append(kept, st.Triggers[n-keepTriggers:]...)
	}
	if n := len(st.Entries); n > keepEntries {
		st.Entries = append([]*Entry(nil), st.Entries[n-keepEntries:]...)
	}
	for _, th := range st.Threads {
		if n := len(th.Triggers); n > 60 {
			th.Triggers = append([]string(nil), th.Triggers[n-60:]...)
		}
	}
	if len(st.Workers) > keepEndedWorkers {
		ended := make([]*Worker, 0, len(st.Workers))
		for _, w := range st.Workers {
			if w != nil && w.Ended {
				ended = append(ended, w)
			}
		}
		if len(ended) > keepEndedWorkers {
			sort.Slice(ended, func(i, j int) bool {
				ti, tj := workerRecency(ended[i]), workerRecency(ended[j])
				if !ti.Equal(tj) {
					return ti.Before(tj)
				}
				return ended[i].Name < ended[j].Name
			})
			for _, w := range ended[:len(ended)-keepEndedWorkers] {
				if w.WorktreeRetained && w.WorktreePath != "" {
					continue
				}
				delete(st.Workers, w.Name)
			}
		}
	}
	const keepDismissed = 1000
	if len(st.Dismissed) > keepDismissed {
		ids := make([]string, 0, len(st.Dismissed))
		for id := range st.Dismissed {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool {
			ni, nj := idNum(ids[i]), idNum(ids[j])
			if ni != nj {
				return ni < nj
			}
			return ids[i] < ids[j]
		})
		keep := make(map[string]bool, keepDismissed)
		for _, id := range ids[len(ids)-keepDismissed:] {
			keep[id] = true
		}
		st.Dismissed = keep
	}
}

func (st *State) trigger(id string) *Trigger {
	for i := len(st.Triggers) - 1; i >= 0; i-- {
		if st.Triggers[i].ID == id {
			return st.Triggers[i]
		}
	}
	return nil
}

func (st *State) policyFor(source string) Policy {
	if source == "chat" || source == "worker" || source == "timer" || source == "system" || source == "router" {
		return Policy{Source: source, Action: "respond"}
	}
	var wildcard *Policy
	for i, p := range st.Policies {
		if p.Source == source {
			return p
		}
		if strings.HasSuffix(p.Source, "*") && strings.HasPrefix(source, strings.TrimSuffix(p.Source, "*")) {
			wildcard = &st.Policies[i]
		}
	}
	if wildcard != nil {
		return *wildcard
	}
	return Policy{Source: source, Action: "candidate"}
}

// ---------------------------------------------------------------- timers

// parseSpec returns the first run time for a timer spec.
func parseSpec(spec string, now time.Time) (time.Time, error) {
	f := strings.Fields(strings.TrimSpace(spec))
	if len(f) == 1 && f[0] == "on-restart" {
		return time.Time{}, nil
	}
	if len(f) < 2 {
		return time.Time{}, fmt.Errorf("spec must be 'in 30m', 'every 2h', 'daily 09:00', 'weekdays 09:00', 'weekly mon,thu 09:00' or 'at 2026-11-18 09:00'")
	}
	switch f[0] {
	case "in", "every":
		d, err := time.ParseDuration(f[1])
		min := time.Minute
		if f[0] == "in" {
			min = 5 * time.Second
		}
		if err != nil || d < min {
			if f[0] == "in" {
				return time.Time{}, fmt.Errorf("one-shot duration must be ≥5s, like 10s or 30m")
			}
			return time.Time{}, fmt.Errorf("recurring duration must be ≥1m, like 30m or 2h")
		}
		return now.Add(d), nil
	case "on-restart":
		return time.Time{}, nil
	case "daily", "weekdays", "weekly":
		days, clock, err := clockSpec(f)
		if err != nil {
			return time.Time{}, err
		}
		next := time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
		for !next.After(now) || !days[next.Weekday()] {
			next = next.AddDate(0, 0, 1)
		}
		return next, nil
	case "at":
		t, err := time.ParseInLocation("2006-01-02 15:04", strings.Join(f[1:], " "), now.Location())
		if err != nil {
			return time.Time{}, fmt.Errorf("at needs 'YYYY-MM-DD HH:MM'")
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("unknown spec %q", f[0])
}

var weekdayNames = map[string]time.Weekday{"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday}

// clockSpec reads the days and time of day of a daily / weekdays / weekly spec.
func clockSpec(f []string) (map[time.Weekday]bool, time.Time, error) {
	days := map[time.Weekday]bool{}
	clockAt := 1
	switch f[0] {
	case "daily":
		for d := time.Sunday; d <= time.Saturday; d++ {
			days[d] = true
		}
	case "weekdays":
		for d := time.Monday; d <= time.Friday; d++ {
			days[d] = true
		}
	case "weekly":
		if len(f) < 3 {
			return nil, time.Time{}, fmt.Errorf("weekly needs days and HH:MM, like 'weekly mon,thu 09:00'")
		}
		for _, n := range strings.Split(strings.ToLower(f[1]), ",") {
			d, ok := weekdayNames[strings.TrimSpace(n)]
			if !ok {
				return nil, time.Time{}, fmt.Errorf("unknown day %q (mon tue wed thu fri sat sun)", n)
			}
			days[d] = true
		}
		clockAt = 2
	}
	t, err := time.Parse("15:04", f[clockAt])
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%s needs HH:MM", f[0])
	}
	return days, t, nil
}

// advance moves a fired timer to its next run; one-shot timers are disabled.
// isRecurring reports whether the timer repeats after firing.
// One-shot specs ("in ...", "at ...", "on-restart") return false.
func (t *Timer) isRecurring() bool {
	if t == nil {
		return false
	}
	f := strings.Fields(t.Spec)
	if len(f) == 0 {
		return false
	}
	switch f[0] {
	case "every", "daily", "weekdays", "weekly":
		return true
	default:
		return false
	}
}

func (t *Timer) advance(now time.Time) {
	f := strings.Fields(t.Spec)
	switch f[0] {
	case "every":
		d, _ := time.ParseDuration(f[1])
		next := t.NextRun
		for !next.After(now) {
			next = next.Add(d)
		}
		t.NextRun = next
	case "daily", "weekdays", "weekly":
		days, _, err := clockSpec(f)
		if err != nil {
			t.Enabled = false
			return
		}
		next := t.NextRun
		for !next.After(now) || !days[next.Weekday()] {
			next = next.AddDate(0, 0, 1)
		}
		t.NextRun = next
	default:
		t.Enabled = false
	}
}

package collie

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"regexp"
	"slices"
	"strings"
	"time"
)

var workerNameRe = regexp.MustCompile(`[^a-z0-9_-]+`)

func (sp *Super) resumeFrom(name string) (*Worker, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w, err := sp.lookupWorkerLocked(name)
	if err != nil {
		return nil, err
	}
	switch {
	case w == nil:
		return nil, fmt.Errorf("no worker named %s", name)
	case !w.Ended:
		return nil, fmt.Errorf("%s is still running: `send` it instead", name)
	case w.Session == "":
		return nil, fmt.Errorf("%s left no conversation to resume; spawn a fresh worker", name)
	}
	c := *w
	return &c, nil
}

// Called and returned with sp.mu held. A miss drops the lock for the entire
// SQLite read. A worker installed meanwhile takes precedence over history.
func (sp *Super) lookupWorkerLocked(name string) (*Worker, error) {
	db := sp.readDB()
	if w := sp.st.Workers[name]; w != nil || db == nil {
		return w, nil
	}
	sp.mu.Unlock()
	w, err := readStoredWorker(context.Background(), db, name)
	sp.mu.Lock()
	if current := sp.st.Workers[name]; current != nil {
		return current, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

// machineCanRun checks whether computer `m` is online, has `wantKind` (or any
// supported agent if `wantKind == ""`), and — when `checkQuota` is true — skips
// agents known to be exhausted, in arrears, or unauthenticated.
func (sp *Super) machineCanRun(m *Machine, wantKind string, checkQuota ...bool) (bool, string) {
	if m == nil || !m.Online {
		return false, ""
	}
	strictQuota := len(checkQuota) == 0 || checkQuota[0]
	have := m.Agents
	if m.Local {
		have = sp.s.fleet.localAgents(sp.s.home, false)
		if len(have) == 0 {
			return false, ""
		}
	} else if have != nil && len(have) == 0 {
		return false, ""
	}
	if wantKind != "" {
		canon, ok := kinds[wantKind]
		if !ok || !m.supportsWorker(canon) {
			return false, ""
		}
		if have != nil && !slices.Contains(have, canon) {
			return false, ""
		}
		if strictQuota && sp.s != nil {
			if bad, _ := sp.s.isAgentUnusableForDispatch(m.ID, canon); bad {
				return false, ""
			}
		}
		return true, wantKind
	}
	for _, cand := range []string{"codex", "claude", "agy"} {
		if m.supportsWorker(cand) && (have == nil || slices.Contains(have, cand)) {
			if strictQuota && sp.s != nil {
				if bad, _ := sp.s.isAgentUnusableForDispatch(m.ID, cand); bad {
					continue
				}
			}
			return true, cand
		}
	}
	return false, ""
}

// healthyFallbackKindOn picks an installed, non-exhausted agent on `m` when the
// originally chosen agent is out of quota or in arrears.
func (sp *Super) healthyFallbackKindOn(m *Machine, skipKind string) string {
	if m == nil {
		return ""
	}
	have := m.Agents
	if m.Local {
		have = sp.s.fleet.localAgents(sp.s.home, false)
	}
	skipCanon := kinds[skipKind]
	for _, cand := range []string{"codex", "claude", "agy"} {
		if cand == skipCanon || !m.supportsWorker(cand) || (have != nil && !slices.Contains(have, cand)) {
			continue
		}
		if sp.s != nil {
			if bad, _ := sp.s.isAgentUnusableForDispatch(m.ID, cand); bad {
				continue
			}
		}
		return cand
	}
	return ""
}

// resolveAutoWorkerTarget implements Tiers 3 & 4 of dispatch routing when
// `--machine` was omitted: prefer the configured default worker computer when
// online & quota-healthy, and automatically fall back to another online
// computer or healthy agent when offline or out of quota.
func (sp *Super) resolveAutoWorkerTarget(requestedKind string) (machineID, resolvedKind string) {
	sp.mu.Lock()
	defM := sp.st.Settings.WorkerMachine
	defK := sp.st.Settings.WorkerKind
	routerM := sp.st.Settings.RouterMachine
	sp.mu.Unlock()

	wantK := requestedKind
	if wantK == "" {
		wantK = defK
	}
	if wantK == "" {
		wantK = "codex"
	}

	// Tier 4: Settings default computer if online and quota-healthy for wantK.
	if dm, err := sp.s.fleet.machine(defM); err == nil {
		if ok, rk := sp.machineCanRun(dm, wantK, true); ok {
			return dm.ID, rk
		}
		// If kind wasn't explicitly requested, try another healthy agent on the default computer first.
		if requestedKind == "" {
			if ok, rk := sp.machineCanRun(dm, "", true); ok {
				return dm.ID, rk
			}
		}
	}

	// Tier 3: Live availability & quota-healthy fallback across connected computers.
	all := sp.s.fleet.Machines()
	var cands []*Machine
	if routerM != "" {
		for i := range all {
			if all[i].ID == routerM {
				cands = append(cands, &all[i])
			}
		}
	}
	for i := range all {
		if !all[i].Local && all[i].ID != routerM {
			cands = append(cands, &all[i])
		}
	}
	for i := range all {
		if all[i].Local {
			cands = append(cands, &all[i])
		}
	}

	for _, m := range cands {
		if ok, rk := sp.machineCanRun(m, wantK, true); ok {
			return m.ID, rk
		}
	}
	if requestedKind == "" {
		for _, m := range cands {
			if ok, rk := sp.machineCanRun(m, "", true); ok {
				return m.ID, rk
			}
		}
	}
	// Last resort without strict quota filter so an unprobed setup still runs.
	for _, m := range cands {
		if ok, rk := sp.machineCanRun(m, wantK, false); ok {
			return m.ID, rk
		}
	}
	if requestedKind == "" {
		for _, m := range cands {
			if ok, rk := sp.machineCanRun(m, "", false); ok {
				return m.ID, rk
			}
		}
	}
	return defM, wantK
}

func (st Settings) workerRunDefaults(role, kind, model, effort string, sources map[string]string) (string, string) {
	if role == "" && kinds[kind] == kinds[st.WorkerKind] {
		if model == "" && sources["model"] != "explicit" {
			model = st.WorkerModel
		}
		if effort == "" && sources["effort"] != "explicit" {
			effort = st.WorkerEffort
		}
	}
	return model, effort
}

func (sp *Super) Spawn(kind, cwd, task, thread, name, by, machine, model, effort string, extraArgs []string, subscribe bool, resume string, explicitMachine ...bool) (*Worker, <-chan error, error) {
	sp.spawnMu.Lock()
	defer sp.spawnMu.Unlock()
	return sp.spawn(kind, cwd, task, thread, name, by, machine, model, effort, extraArgs, subscribe, resume, len(explicitMachine) > 0 && explicitMachine[0], spawnIdentity{RequestID: uuid4()})
}

type spawnIdentity struct {
	HighImpact                        bool
	AllowSharedCwd                    bool
	Worktree                          bool
	Identity                          *dispatchIdentity
	Role                              string
	RoleNote                          string
	RoleSandbox                       string
	PermissionCeiling                 []string
	RequestID, TaskID, Hash           string
	ReviewOfTaskID, PreviousAttemptID string
	BaseSHA                           string
	Acceptance                        []AcceptanceCriterion
}

func (id spawnIdentity) attempt() string { return "a-" + hashToken(id.RequestID) }
func (sp *Super) spawn(kind, cwd, task, thread, name, by, machine, model, effort string, extraArgs []string, subscribe bool, resume string, isExplicit bool, id spawnIdentity) (*Worker, <-chan error, error) {
	// A pre-issued review contract has the same isolation boundary as --review-of.
	var contractCeiling []string
	var projectID string
	if id.TaskID != "" && sp.ledger != nil {
		existing, e := sp.ledger.GetTask(id.TaskID)
		if e == nil {
			projectID = existing.ProjectID
			contractCeiling = append([]string(nil), existing.PermissionCeiling...)
			if existing.ReviewOfTaskID != "" {
				if id.ReviewOfTaskID != "" && existing.ReviewOfTaskID != id.ReviewOfTaskID {
					return nil, nil, ErrTaskTransition
				}
				id.ReviewOfTaskID = existing.ReviewOfTaskID
			}
		} else if !errors.Is(e, sql.ErrNoRows) {
			return nil, nil, e
		}
	}
	id.PermissionCeiling = effectivePermissionCeiling(id.RoleSandbox, id.PermissionCeiling, contractCeiling)
	independent := id.ReviewOfTaskID != "" && id.PreviousAttemptID == ""
	if independent {
		subscribe = false
		if resume != "" || len(extraArgs) > 0 {
			return nil, nil, fmt.Errorf("independent review requires a fresh, unsubscribed session with standard engine arguments")
		}
		var e error
		task, e = sp.ledger.independentBrief(id.ReviewOfTaskID)
		if e != nil {
			return nil, nil, e
		}
	}
	origKind := kind
	autoKind := !isExplicit && origKind == "" && model == "" && effort == "" && id.Role == "" && id.PreviousAttemptID == "" && resume == ""
	if !autoKind && kind == "" {
		kind = sp.settings().WorkerKind
	}
	if !isExplicit && resume == "" {
		autoM, autoK := sp.resolveAutoWorkerTarget(kind)
		machine = autoM
		if kind == "" {
			kind = autoK
		}
	}
	m, err := sp.s.fleet.machine(machine)
	if err != nil {
		for _, km := range sp.s.allMachines() {
			if km.ID == machine && !km.Local && !km.Online {
				return nil, nil, fmt.Errorf("machine %s (%s) is currently offline", km.Name, km.ID)
			}
		}
		return nil, nil, fmt.Errorf("machine %q is not connected", machine)
	}
	if !m.Local && !m.Online {
		return nil, nil, fmt.Errorf("machine %s (%s) is currently offline", m.Name, m.ID)
	}
	if m.Local && !m.Online && len(sp.s.fleet.localAgents(sp.s.home, false)) == 0 {
		return nil, nil, fmt.Errorf("hub is relay-only (no local agents); pick an online computer from `collie list`")
	}

	sp.mu.Lock()
	if kind == "" {
		kind = sp.st.Settings.WorkerKind
	}
	if _, ok := kinds[kind]; !ok {
		sp.mu.Unlock()
		if kind == "pi" {
			return nil, nil, fmt.Errorf("engine kind %q is no longer supported (use codex or antigravity)", kind)
		}
		return nil, nil, fmt.Errorf("unknown kind %q (claude, codex, antigravity)", kind)
	}
	have := m.Agents
	if m.Local {
		have = sp.s.fleet.localAgents(sp.s.home, false)
	}
	if have != nil && !slices.Contains(have, kinds[kind]) {
		// If kind wasn't explicitly specified, fall back to an installed healthy agent on m.
		if autoKind {
			if alt := sp.healthyFallbackKindOn(m, kind); alt != "" {
				kind, model, effort = alt, "", ""
			}
		}
		if have != nil && !slices.Contains(have, kinds[kind]) {
			sp.mu.Unlock()
			return nil, nil, fmt.Errorf("%s has no %s installed (it has: %s); pick another computer or kind", m.Name, kind, strings.Join(append(have, "none")[:max(len(have), 1)], ", "))
		}
	}

	// Quota-aware protection: if the chosen agent on `m` is known to be exhausted,
	// in arrears (e.g. DeepSeek negative balance), or unauthenticated, automatically
	// switch to a healthy agent on `m` (when available) so the task succeeds!
	var quotaRerouteNote string
	if resume == "" && sp.s != nil {
		if bad, why := sp.s.isAgentUnusableForDispatch(m.ID, kinds[kind]); bad {
			if alt := sp.healthyFallbackKindOn(m, kind); alt != "" && autoKind {
				oldKind := kind
				kind, model, effort = alt, "", ""
				quotaRerouteNote = fmt.Sprintf("%s 上的 %s 当前不可用（%s），已自动改派给额度正常的 %s", firstNonEmpty(m.Name, "本机"), oldKind, why, alt)
			} else {
				sp.mu.Unlock()
				return nil, nil, fmt.Errorf("%s on %s is currently unavailable (%s); recharge/sign in or pick another computer", kind, firstNonEmpty(m.Name, "hub"), why)
			}
		}
	}

	if cwd == "" {
		if m.ID == sp.st.Settings.WorkerMachine || (m.Local && sp.st.Settings.WorkerMachine == "") {
			cwd = sp.st.Settings.WorkerCwd
		} else {
			cwd = "~"
		}
	}
	if thread == "" {
		thread = mainThread
	}
	autoName := name == ""
	var previous *Worker
	for i := 1; ; i++ {
		if autoName {
			name = fmt.Sprintf("%s-%d", kinds[kind], i)
		} else {
			name = strings.Trim(workerNameRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
		}
		if !nameRe.MatchString(name) || name == routerName {
			sp.mu.Unlock()
			return nil, nil, fmt.Errorf("invalid worker name %q", name)
		}
		previous, err = sp.lookupWorkerLocked(name)
		if err != nil {
			sp.mu.Unlock()
			return nil, nil, err
		}
		if !autoName || previous == nil || (!independent && previous.Ended && !previous.historicalPTY) {
			break
		}
	}
	if previous != nil && previous.historicalPTY {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("worker name %s belongs to a historical PTY worker", name)
	}
	if previous != nil && !previous.Ended {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("worker %s already exists", name)
	}
	if sp.gitOperations[m.ID] {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("workspace_busy: Git branch operation in progress")
	}
	dir := expandIn(m.Home, cwd)
	if m.Local && !isDir(dir) {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("directory not found: %s", dir)
	}
	spawnedFresh := resume == "" || (sp.s != nil && sp.s.isCollieWorkerSession(kind, m.ID, resume, ""))
	w := &Worker{Name: name, Kind: kind, Model: model, Effort: effort, Machine: m.ID, Cwd: dir, Task: task, Thread: thread, CreatedBy: by, CreatedAt: time.Now(), Status: "waiting", FirstTurn: "queued", SpawnedFresh: spawnedFresh, Session: resume}
	w.Role = id.Role
	w.RoleNote = id.RoleNote
	if id.Identity == nil {
		id.Identity = &dispatchIdentity{Sources: map[string]string{"target": "internal"}}
	}
	identity := id.Identity
	identity.Machine, identity.Cwd = firstNonEmpty(m.ID, "hub"), dir
	if kinds[kind] != kinds[sp.st.Settings.WorkerKind] {
		for _, key := range []string{"model", "effort"} {
			if identity.Sources[key] == "settings" {
				identity.Sources[key] = "engine"
			}
		}
	}
	if identity.ProjectID == "" {
		identity.ProjectID = projectID
	}
	w.Identity = identity
	var wire *dispatchIdentity
	if m.Local || slices.Contains(m.EngineCaps, identityCap) {
		wire = identity
	}
	// Only a single human source can establish an unambiguous dispatch origin.
	if by == routerName {
		batch := append(append([]*Trigger(nil), sp.lastRouter...), sp.routerDelivering...)
		if len(batch) == 1 && batch[0].Source == "chat" && batch[0].Thread == thread {
			w.OriginEntry = batch[0].Ref
		}
	}
	model, effort = sp.st.Settings.workerRunDefaults(id.Role, kind, model, effort, identity.Sources)
	actualModel, actualEffort := model, effort
	if (model != "" || effort != "") && sp.s != nil {
		sp.mu.Unlock()
		pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rm, re, perr := sp.s.preflightWorkerModel(pctx, m.ID, kinds[kind], model, effort)
		cancel()
		sp.mu.Lock()
		if perr != nil {
			sp.mu.Unlock()
			return nil, nil, perr
		}
		actualModel, actualEffort = rm, re
		if prevNow := sp.st.Workers[name]; prevNow != nil && !prevNow.Ended {
			sp.mu.Unlock()
			return nil, nil, fmt.Errorf("worker %s already exists", name)
		}
	}
	w.ActualModel, w.ActualEffort = actualModel, actualEffort
	w.TaskID = firstNonEmpty(id.TaskID, "t-"+hashToken(id.RequestID))
	w.AttemptID = id.attempt()
	if id.PreviousAttemptID != "" {
		w.ReworkMode = "handoff"
		if resume != "" {
			w.ReworkMode = "resume"
		}
	}
	w.ReviewOfTaskID = id.ReviewOfTaskID
	engineKind := kinds[kind]
	driver := engineDriverName(engineKind)
	if driver == "" {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("agent %q has no structured engine driver", kind)
	}
	if !m.supportsWorker(engineKind) {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("%s does not advertise %s:%s:v1", firstNonEmpty(m.Name, "Hub"), engineKind, driver)
	}
	var mode string
	if driver == acpDriver {
		switch {
		case len(extraArgs) == 2 && extraArgs[0] == "--mode":
			mode = extraArgs[1]
		case len(extraArgs) == 1 && strings.HasPrefix(extraArgs[0], "--mode="):
			mode = strings.TrimPrefix(extraArgs[0], "--mode=")
		}
		if mode != "" {
			extraArgs = nil
		}
	}
	if len(extraArgs) > 0 {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("%s cannot map extraArgs %q", driver, extraArgs)
	}
	w.Driver = driver
	sandbox, approvalPolicy, resolvedMode, ceilingErr := resolveDriverSandboxCeiling(driver, id.RoleSandbox, mode, id.PermissionCeiling)
	if ceilingErr != nil {
		sp.mu.Unlock()
		return nil, nil, ceilingErr
	}
	if id.TaskID == "" && sp.readDB() != nil {
		roDB := sp.readDB()
		now := sp.now()
		sp.mu.Unlock()
		fails, berr := consecutiveSameParamFailures(roDB, now, m.ID, engineKind, model, effort, dir, task, id.Worktree)
		sp.mu.Lock()
		if berr != nil {
			sp.mu.Unlock()
			return nil, nil, berr
		}
		if fails >= taskCircuitBreakerThreshold {
			sp.mu.Unlock()
			return nil, nil, circuitBrokenError(fmt.Sprintf("same-parameter dispatch (%s @ %s)", engineKind, firstNonEmpty(m.Name, "hub")), fails)
		}
		if current := sp.st.Workers[name]; current != nil && !current.Ended {
			sp.mu.Unlock()
			return nil, nil, fmt.Errorf("worker %s already exists", name)
		}
	}
	var worktreePath, worktreeRepo, worktreeBranch, worktreeBaseSHA string
	rollbackWorktree := func() {
		if worktreePath != "" {
			req := worktreeRemoveReq{
				RepoRoot:     worktreeRepo,
				WorktreePath: worktreePath,
				Branch:       worktreeBranch,
				BaseSHA:      worktreeBaseSHA,
				Force:        true,
			}
			worktreeRepo, worktreePath, worktreeBranch, worktreeBaseSHA = "", "", "", ""
			_, _ = sp.cleanupWorkerWorktree(m.ID, req)
		}
	}
	if id.Worktree {
		hash8 := hashToken(id.RequestID)[:8]
		wtReq := worktreeCreateReq{
			RepoDir:    dir,
			WorkerName: name,
			Hash8:      hash8,
		}
		if m.Local {
			wtBase := filepath.Join(os.TempDir(), "collie-worktrees")
			wtReq.WorktreePath = filepath.Join(wtBase, fmt.Sprintf("%s-%s", sanitizeWorktreeSegment(name), hash8))
		}
		sp.mu.Unlock()
		wtCtx, wtCancel := context.WithTimeout(context.Background(), 30*time.Second)
		wtResp, wtErr := sp.createWorkerWorktree(wtCtx, m.ID, m.Local, wtReq)
		wtCancel()
		sp.mu.Lock()
		if wtErr != nil {
			sp.mu.Unlock()
			return nil, nil, wtErr
		}
		worktreeRepo = wtResp.RepoRoot
		worktreePath = wtResp.WorktreePath
		worktreeBranch = wtResp.Branch
		worktreeBaseSHA = wtResp.BaseSHA
		dir = worktreePath
		w.Cwd = dir
		w.WorktreePath = worktreePath
		w.WorktreeRepo = worktreeRepo
		w.WorktreeBranch = wtResp.Branch
		w.WorktreeBaseRef = wtResp.BaseRef
		w.WorktreeBaseSHA = wtResp.BaseSHA
		w.WorktreeBaseDrift = wtResp.BaseDrift
		id.BaseSHA = wtResp.BaseSHA
		identity.Cwd = dir
	} else if dir != "" {
		sp.mu.Unlock()
		snap := sp.probeGitSnapshot(context.Background(), m.ID, dir)
		sp.mu.Lock()
		id.BaseSHA = snap.HeadSHA
	}
	// Active workers cannot be trimmed. Recheck after the unlocked Git work.
	if current := sp.st.Workers[name]; current != nil && !current.Ended {
		sp.mu.Unlock()
		rollbackWorktree()
		return nil, nil, fmt.Errorf("worker %s already exists", name)
	}
	if !id.AllowSharedCwd && sandbox != "read-only" {
		if conflict := findWorkspaceLeaseConflict(sp.st.Workers, m.ID, dir); conflict != nil {
			sp.mu.Unlock()
			rollbackWorktree()
			return nil, nil, fmt.Errorf("workspace %q overlaps active worker %q (%s); pass --allow-shared-cwd to share or --worktree to isolate", dir, conflict.Name, conflict.Cwd)
		}
	}
	var spawnWarns []string
	if dupWarn := findDuplicateActiveWorkerWarning(sp.st.Workers, m.ID, name, dir, worktreeRepo, identity.ProjectID); dupWarn != "" {
		spawnWarns = append(spawnWarns, dupWarn)
	}
	if w.WorktreeBaseDrift != "" {
		spawnWarns = append(spawnWarns, firstLine(w.WorktreeBaseDrift))
	}
	w.spawnWarning = strings.Join(spawnWarns, "; ")
	w.EngineOpen = &OpenSpec{Identity: wire,
		// Keep the user's canonical input for the node driver. The resolved
		// values remain on the worker as the Hub's preflight receipt.
		Driver: driver, Mode: resolvedMode, WorkerID: name, ThreadID: resume, Cwd: dir, Model: model, Effort: effort,
		ApprovalPolicy: approvalPolicy, Sandbox: sandbox,
	}
	var policyErr error
	if driver == acpDriver {
		_, policyErr = acpArgs(*w.EngineOpen)
	}
	if policyErr != nil {
		sp.mu.Unlock()
		rollbackWorktree()
		return nil, nil, policyErr
	}
	w.NodeReceipts = m.attemptReceipts || structuredDriver(w.Driver)
	w.LaunchPending = true
	if err := sp.registerDispatch(w, id, model, effort); err != nil {
		sp.mu.Unlock()
		rollbackWorktree()
		return nil, nil, err
	}
	sp.installWorkerGenerationLocked(w)
	sp.st.recordWorkerStart(w, "starting", "")
	sp.markKVDirtyLocked("worker_starts")
	if subscribe {
		th := sp.threadLocked(thread)
		if !contains(th.Subscribers, name) {
			th.Subscribers = append(th.Subscribers, name)
			sp.markThreadDirtyLocked(th.ID)
		}
	}
	if quotaRerouteNote != "" {
		sp.addEntryLocked("event", thread, quotaRerouteNote, name, "info")
	}
	where := ""
	if !m.Local {
		where = " @ " + m.Name
	}
	verb := "正在启动"
	if resume != "" {
		verb = "续上"
	}
	sp.addEntryLocked("event", thread, fmt.Sprintf("%s %s（%s%s）：%s", verb, name, kind, where, clip(firstLine(task), 120)), name, "spawn")
	w.Run = &[2]string{actualModel, actualEffort}
	sp.markWorkerDirtyLocked(name)
	launchWorker := *w
	if err := sp.saveLocked(); err != nil {
		sp.mu.Unlock()
		rollbackWorktree()
		return nil, nil, err
	}
	sp.mu.Unlock()

	started := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		started <- sp.launchEngine(ctx, launchWorker)
	}()
	return w, started, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (w *Worker) briefHeader() string {
	return fmt.Sprintf("You are worker %q, managed by Collie (thread %s, dispatched %s). Your task:", w.Name, w.Thread, w.CreatedAt.UTC().Format(time.RFC3339Nano))
}

func (w *Worker) brief() string {
	body := strings.TrimSpace(w.Task)
	if !structuredDriver(w.Driver) {
		body = w.briefHeader() + "\n\n" + body
	}
	if w.WorktreePath != "" {
		body += "\n\n" + worktreeStashWarning
		if drift := strings.TrimSpace(w.WorktreeBaseDrift); drift != "" {
			body += "\n" + drift
		}
	}
	return body
}

func (sp *Super) Report(name, text string) error {
	_, err := sp.reportWorker(reportSource{}, name, text, "", "", "")
	return err
}

func (sp *Super) noteReportLocked(w *Worker, text string) {
	name := w.Name
	delete(sp.workerAskedAt, name)
	if w.FirstTurn != "" || structuredDriver(w.Driver) {
		w.FirstTurn = "reported"
	}
	w.LastReport, w.ReportAt = text, time.Now()
	sp.st.recordWorkerStart(w, "replied", "")

	sp.markWorkerDirtyLocked(name)
	sp.markKVDirtyLocked("worker_starts")
	tone := "done"
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(text)), "BLOCKED:") {
		tone = "blocked"
	}
	summary := name + " 回报：" + clip(text, 160)
	if w.WorktreeBranch != "" {
		summary += fmt.Sprintf(" [worktree branch=%s]", w.WorktreeBranch)
	}
	sp.addEntryLocked("event", w.Thread, summary, name, tone)
}

func (sp *Super) workerByPane(pane string) string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, w := range sp.st.Workers {
		if pane != "" && w.PaneID == pane && !w.Ended {
			return w.Name
		}
	}
	return ""
}

// Keep the latest dispatch for each machine and agent even when a worker name is reused.
func (st *State) recordWorkerStart(w *Worker, result, detail string) {
	starts := st.WorkerStarts[w.Machine]
	if starts == nil {
		starts = map[string]workerStart{}
		st.WorkerStarts[w.Machine] = starts
	}
	kind := kinds[w.Kind]
	prev := starts[kind]
	if prev.At.After(w.CreatedAt) || (prev.At.Equal(w.CreatedAt) && prev.Result == "replied") {
		return
	}
	starts[kind] = workerStart{Name: w.Name, At: w.CreatedAt, Result: result, Detail: clip(strings.Join(strings.Fields(detail), " "), 140)}
}

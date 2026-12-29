package collie

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTaskCircuitBreakerConsecutiveFailuresAndSameParam(t *testing.T) {
	t.Parallel()
	l := testLedgerAt(t, filepath.Join(t.TempDir(), "ledger.db"))
	ok := ledgerOK[TaskReceipt](t)

	// 1. Per-task consecutive failure breaker in StartAttempt.
	ok(l.Dispatch("cb-d", DispatchContractV1{TaskID: "t-cb", ThreadID: mainThread, Role: "worker", ContractVersion: 1, Goal: "run build"}))
	for i := 1; i <= 3; i++ {
		aid := "a-cb-" + string(rune('0'+i))
		ok(l.StartAttempt("cb-s-"+aid, AttemptSpec{TaskID: "t-cb", AttemptID: aid, Driver: appDriver, HandleID: "h-cb", Epoch: uint64(i), Engine: "codex", WorkerName: "w-cb"}))
		w := Worker{Name: "w-cb", TaskID: "t-cb", AttemptID: aid, Driver: appDriver, HandleID: "h-cb", Epoch: uint64(i)}
		if err := l.failEngineOperation(w, "open_rejected", errors.New("boom")); err != nil {
			t.Fatalf("fail attempt %d: %v", i, err)
		}
		if i < 3 {
			// Reset schedule state to queued as if retrying the task.
			ledgerOK[sql.Result](t)(l.db.Exec("UPDATE tasks SET schedule_state='queued' WHERE task_id='t-cb'"))
		}
	}
	// 3rd failure outbox wake should advertise [CIRCUIT BROKEN].
	var wakePayload string
	if err := l.db.QueryRow("SELECT payload_json FROM task_outbox WHERE attempt_id='a-cb-3' AND event_kind='attempt_failed'").Scan(&wakePayload); err != nil {
		t.Fatalf("read 3rd failure outbox: %v", err)
	}
	var inc engineIncident
	if err := json.Unmarshal([]byte(wakePayload), &inc); err != nil || !inc.CircuitBroken || inc.ConsecutiveFailures != 3 {
		t.Fatalf("expected circuit_broken=true consecutive_failures=3, got %+v err=%v", inc, err)
	}
	if !strings.Contains(inc.routerMessage(TaskAttempt{AttemptSpec: AttemptSpec{WorkerName: "w-cb", TaskID: "t-cb", AttemptID: "a-cb-3", Engine: "codex", Driver: appDriver}}), "CIRCUIT BROKEN") {
		t.Fatalf("expected CIRCUIT BROKEN in router message")
	}

	// 4th attempt on same task_id must be rejected with ErrCircuitBroken.
	ledgerOK[sql.Result](t)(l.db.Exec("UPDATE tasks SET schedule_state='queued' WHERE task_id='t-cb'"))
	if _, err := l.StartAttempt("cb-s-4", AttemptSpec{TaskID: "t-cb", AttemptID: "a-cb-4", Driver: appDriver, Engine: "codex", WorkerName: "w-cb"}); !errors.Is(err, ErrCircuitBroken) {
		t.Fatalf("expected ErrCircuitBroken on 4th attempt, got %v", err)
	}

	// 2. Same-parameter blind retry breaker across fresh task_ids.
	f := newRuntimeFixture(t)
	now := time.Now()
	for i := 1; i <= 3; i++ {
		tid := "t-same-" + string(rune('0'+i))
		aid := "a-same-" + string(rune('0'+i))
		ledgerOK[TaskReceipt](t)(f.sp.ledger.Dispatch("d-"+tid, DispatchContractV1{TaskID: tid, ThreadID: mainThread, Role: "worker", ContractVersion: 1, Goal: "identical failing task"}))
		ledgerOK[TaskReceipt](t)(f.sp.ledger.StartAttempt("s-"+aid, AttemptSpec{TaskID: tid, AttemptID: aid, Driver: appDriver, Machine: "win", Engine: "codex", Cwd: f.machine.Home, WorkerName: "w-same"}))
		ledgerOK[sql.Result](t)(f.sp.db.Exec("UPDATE task_attempts SET status='failed',ended_at=?,started_at=? WHERE attempt_id=?", now.UnixMilli(), now.UnixMilli(), aid))
		ledgerOK[sql.Result](t)(f.sp.db.Exec("UPDATE tasks SET schedule_state='terminal' WHERE task_id=?", tid))
	}
	// Blind retry with identical parameters is refused with 409.
	rej := f.post(t, "spawn", map[string]any{"machine": "win", "kind": "codex", "cwd": f.machine.Home, "task": "identical failing task"}, 409)
	if msg, _ := rej["error"].(string); !strings.Contains(msg, "circuit broken") || !strings.Contains(msg, "refusing blind retry") {
		t.Fatalf("expected circuit broken error, got %#v", rej)
	}
	// Changing the brief (not a blind identical retry) succeeds.
	f.post(t, "spawn", map[string]any{"machine": "win", "kind": "codex", "cwd": f.machine.Home, "task": "revised approach task"}, 202)
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@local", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestWorktreePreDispatchGuardrails(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	repo := filepath.Join(root, "repo")
	other := filepath.Join(root, "other")

	runGitCmd(t, root, "init", "--bare", remote)
	runGitCmd(t, root, "clone", remote, repo)
	runGitCmd(t, repo, "checkout", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "a.txt")
	runGitCmd(t, repo, "commit", "-m", "initial commit")
	runGitCmd(t, repo, "push", "-u", "origin", "main")

	// Advance remote via second clone, then fetch ONLY into local tracking ref of repo
	// while leaving repo's local main branch 2 commits behind origin/main.
	runGitCmd(t, root, "clone", "-b", "main", remote, other)
	for _, msg := range []string{"upstream fix one", "upstream fix two"} {
		if err := os.WriteFile(filepath.Join(other, "a.txt"), []byte(msg+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGitCmd(t, other, "add", "a.txt")
		runGitCmd(t, other, "commit", "-m", msg)
	}
	runGitCmd(t, other, "push", "origin", "HEAD:refs/heads/main")
	runGitCmd(t, repo, "fetch", "origin")

	// 1. createGitWorktree detects local baseDrift without running git fetch.
	wtPath := filepath.Join(root, "wt-test")
	resp, err := createGitWorktree(t.Context(), worktreeCreateReq{RepoDir: repo, WorktreePath: wtPath, WorkerName: "ux-wt", Hash8: "12345678"})
	if err != nil {
		t.Fatalf("createGitWorktree: %v", err)
	}
	defer removeGitWorktree(t.Context(), worktreeRemoveReq{RepoRoot: resp.RepoRoot, WorktreePath: resp.WorktreePath, Branch: resp.Branch, Force: true})

	if !strings.Contains(resp.BaseDrift, "2 commit(s) behind") || !strings.Contains(resp.BaseDrift, "upstream fix two") {
		t.Fatalf("expected 2-commit baseDrift with subjects, got %q", resp.BaseDrift)
	}

	// 2. Worker.brief() attaches shared git stash hard warning + baseDrift ONLY for --worktree workers.
	wtWorker := Worker{Name: "ux-wt", Driver: appDriver, Task: "implement feature", WorktreePath: resp.WorktreePath, WorktreeBaseDrift: resp.BaseDrift}
	wtBrief := wtWorker.brief()
	if !strings.Contains(wtBrief, "git stash pop/drop/clear") || !strings.Contains(wtBrief, "WIP commit") || !strings.Contains(wtBrief, "2 commit(s) behind") {
		t.Fatalf("worktree brief missing guardrails:\n%s", wtBrief)
	}
	plainWorker := Worker{Name: "plain", Driver: appDriver, Task: "implement feature"}
	if plainWorker.brief() != "implement feature" {
		t.Fatalf("non-worktree brief must have 0 extra bytes, got %q", plainWorker.brief())
	}

	// 3. Duplicate active worker warning on same repo/project.
	workers := map[string]*Worker{
		"auth-fix": {Name: "auth-fix", Machine: "win", Status: "working", Cwd: filepath.Join(root, "wt-other"), WorktreeRepo: resp.RepoRoot, Identity: &dispatchIdentity{ProjectID: "proj-1"}},
		"done-one": {Name: "done-one", Machine: "win", Status: "done", Ended: true, Cwd: repo, WorktreeRepo: resp.RepoRoot, Identity: &dispatchIdentity{ProjectID: "proj-1"}},
	}
	warn := findDuplicateActiveWorkerWarning(workers, "win", "auth-fix-2", wtPath, resp.RepoRoot, "proj-1")
	if !strings.Contains(warn, "auth-fix(working)") || strings.Contains(warn, "done-one") {
		t.Fatalf("unexpected duplicate active worker warning: %q", warn)
	}
	if none := findDuplicateActiveWorkerWarning(workers, "hub", "unrelated", "/other/dir", "/other/repo", "proj-2"); none != "" {
		t.Fatalf("expected no duplicate warning for unrelated repo/project, got %q", none)
	}
}

func TestApprovalCallerSeparationAndDeclineReason(t *testing.T) {
	t.Parallel()
	f := engineFixture(t, 32)
	browserTok := "browser-tok"
	f.hub.auths.devices[hashToken(browserTok)] = &Device{ID: "phone", Kind: "browser"}

	// 1. Transport-level caller classification (fail-closed for CLI).
	cliReq := httptest.NewRequest(http.MethodPost, "/api/super/requests/q1/resolve", nil)
	cliReq.Header.Set("Authorization", "Bearer fixture")
	if f.hub.isHumanApprovalCaller(cliReq, "human") {
		t.Fatal("raw Bearer master token must not qualify as human browser session")
	}
	routerAnsReq := httptest.NewRequest(http.MethodPost, "/api/super/answer", nil)
	routerAnsReq.AddCookie(&http.Cookie{Name: cookieName, Value: "fixture"})
	if f.hub.isHumanApprovalCaller(routerAnsReq, "human") {
		t.Fatal("/api/super/answer must never qualify as human")
	}
	routerGrantReq := httptest.NewRequest(http.MethodPost, "/api/super/requests/q1/resolve", nil)
	routerGrantReq.Header.Set("Authorization", "Bearer "+browserTok)
	routerGrantReq.Header.Set("X-Collie-Router-CLI", "grant")
	if f.hub.isHumanApprovalCaller(routerGrantReq, "human") {
		t.Fatal("X-Collie-Router-CLI header must fail-closed")
	}
	browserReq := httptest.NewRequest(http.MethodPost, "/api/super/requests/q1/resolve", nil)
	browserReq.Header.Set("Authorization", "Bearer "+browserTok)
	if !f.hub.isHumanApprovalCaller(browserReq, "human") {
		t.Fatal("paired browser device should qualify as human")
	}
	cookieReq := httptest.NewRequest(http.MethodPost, "/api/super/requests/q1/resolve", nil)
	cookieReq.AddCookie(&http.Cookie{Name: cookieName, Value: "fixture"})
	if !f.hub.isHumanApprovalCaller(cookieReq, "human") {
		t.Fatal("master browser cookie should qualify as human")
	}

	// 2. Live ACP approval dialog with allow_once + allow_always using an in-memory EngineDriver.
	drv := newStubRouterDriver("acp-approval-thread")
	f.machine.Agents = []string{"agy"}
	f.machine.EngineCaps = []string{identityCap, engineCapability, "agy:" + acpDriver + ":v1"}
	f.node.engines.factories = map[string]func() EngineDriver{acpDriver: func() EngineDriver { return drv }}
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "agy", "name": "acp-guard", "cwd": t.TempDir(), "task": "test approval"}, 202)
	w := waitEngine(t, f, "acp-guard", func(w Worker) bool { return w.HandleID != "" })
	drv.mu.Lock()
	turnRef := TurnRef{SessionRef: drv.ref, TurnID: "turn-1"}
	drv.activeTurn = &turnRef
	drv.mu.Unlock()
	drv.emit(&InputRequest{
		EventHeader: EventHeader{TurnRef: turnRef, Sequence: 1},
		InputDetails: InputDetails{
			NativeID: json.RawMessage("0"),
			Method:   acpPermission,
			Params:   json.RawMessage(`{"sessionId":"acp-approval-thread","toolCall":{"title":"Run destructive command"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"always","kind":"allow_always"},{"optionId":"deny","kind":"reject_once"}]}`),
		},
		Phase: "requested",
	})
	w = waitEngine(t, f, "acp-guard", func(w Worker) bool { return w.Status == "blocked" })
	cards, err := engineCards(f.sp.db, w)
	if err != nil || len(cards) != 1 {
		t.Fatalf("expected 1 open approval card, got %+v err=%v", cards, err)
	}
	cardID := cards[0].ID

	// Router CLI cannot grant persistent allow_always (optionId="always").
	rejAlways := f.post(t, "answer", workerAnswer{Worker: "acp-guard", Choice: "always", RequestID: cardID, Version: 1}, 403)
	if msg, _ := rejAlways["error"].(string); !strings.Contains(msg, "human browser session") {
		t.Fatalf("expected 403 human-only error, got %#v", rejAlways)
	}

	// Router CLI declining/cancelling without --reason is rejected with 400.
	rejNoReason := f.post(t, "answer", workerAnswer{Worker: "acp-guard", Choice: "cancel", RequestID: cardID, Version: 1}, 400)
	if msg, _ := rejNoReason["error"].(string); !strings.Contains(msg, "--reason") {
		t.Fatalf("expected --reason requirement error, got %#v", rejNoReason)
	}
	rejDenyNoReason := f.post(t, "answer", workerAnswer{Worker: "acp-guard", Choice: "deny", RequestID: cardID, Version: 1}, 400)
	if msg, _ := rejDenyNoReason["error"].(string); !strings.Contains(msg, "--reason") {
		t.Fatalf("expected --reason requirement error for reject_once option, got %#v", rejDenyNoReason)
	}

	// Router CLI declining WITH --reason succeeds and queues the guidance for the worker.
	okDecline := f.post(t, "answer", workerAnswer{
		Worker: "acp-guard", Choice: "deny", Reason: "read only the header instead", RequestID: cardID, Version: 1,
	}, 200)
	if okDecline["reason"] != "read only the header instead" {
		t.Fatalf("expected echoed reason, got %#v", okDecline)
	}
	drv.mu.Lock()
	answeredCount := len(drv.answered)
	var lastAns AnswerSpec
	if answeredCount > 0 {
		lastAns = drv.answered[answeredCount-1]
	}
	drv.mu.Unlock()
	if answeredCount != 1 || lastAns.Decision != "deny" || lastAns.AllowPersistent {
		t.Fatalf("unexpected driver answer spec: count=%d spec=%+v", answeredCount, lastAns)
	}
	var resolvedWith string
	if err := f.sp.db.QueryRow("SELECT resolution FROM task_requests WHERE request_id=?", cardID).Scan(&resolvedWith); err != nil || !strings.Contains(resolvedWith, "read only the header instead") {
		t.Fatalf("expected reason recorded on task_requests, got %q err=%v", resolvedWith, err)
	}
	f.sp.mu.Lock()
	foundGuidance := false
	for _, tr := range f.sp.st.Triggers {
		if tr.Key == "approval-reason/"+cardID && strings.Contains(tr.Text, "read only the header instead") {
			foundGuidance = true
			break
		}
	}
	f.sp.mu.Unlock()
	if !foundGuidance {
		t.Fatal("expected follow-up trigger delivering decline reason to worker")
	}

	// 3. Human browser session CAN pick persistent allow_always on ACP and acceptForSession on Codex.
	acpInput := &InputRequest{
		EventHeader:  EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "t1"}},
		InputDetails: InputDetails{NativeID: json.RawMessage("0"), Method: acpPermission, Params: json.RawMessage(`{"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"always","kind":"allow_always"}]}`)},
	}
	if _, err := engineChoiceFor(acpInput, "always", false); err == nil {
		t.Fatal("non-human engineChoiceFor must reject allow_always")
	}
	spec, err := engineChoiceFor(acpInput, "always", true)
	if err != nil || !spec.AllowPersistent || spec.Decision != "always" {
		t.Fatalf("human engineChoiceFor should permit allow_always, got %+v err=%v", spec, err)
	}
	if _, err := acpAnswer(*acpInput, spec); err != nil {
		t.Fatalf("acpAnswer with AllowPersistent=true failed: %v", err)
	}

	codexInput := &InputRequest{
		EventHeader:  EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "t1"}},
		InputDetails: InputDetails{NativeID: json.RawMessage("0"), Method: codexApproval, Params: json.RawMessage(`{"command":"go test"}`)},
	}
	if _, err := engineChoiceFor(codexInput, "acceptForSession", false); err == nil {
		t.Fatal("non-human engineChoiceFor must reject acceptForSession")
	}
	if spec, err := engineChoiceFor(codexInput, "acceptForSession", true); err != nil || !spec.AllowPersistent || spec.Decision != "acceptForSession" {
		t.Fatalf("human engineChoiceFor should permit acceptForSession, got %+v err=%v", spec, err)
	}
}

func TestCompactShowAndSpawnOutput(t *testing.T) {
	f := newRuntimeFixture(t)
	roleTestCLI(t, f)
	f.machine.EngineCaps = []string{identityCap, engineCapability}

	// 1. Spawn response omits identity.Sources and boilerplate note, preserves core fields + next.
	res := f.post(t, "spawn", map[string]any{
		"machine": "win", "kind": "codex", "name": "compact-w", "cwd": t.TempDir(), "task": "first line\n" + strings.Repeat("brief detail ", 40),
	}, 202)
	if _, hasIdentity := res["identity"]; hasIdentity {
		t.Fatalf("spawn response should omit verbose identity/Sources, got %#v", res)
	}
	if _, hasNote := res["note"]; hasNote {
		t.Fatalf("spawn response should omit boilerplate note, got %#v", res)
	}
	if res["worker"] != "compact-w" || res["task_id"] == "" || res["attempt_id"] == "" || res["next"] != "collie show compact-w" {
		t.Fatalf("spawn response missing core fields/next: %#v", res)
	}

	// 2. collie show folds task & identity.Sources, adds next:, and NEVER truncates last report.
	longReport := "REPORT_HEAD " + strings.Repeat("结果正文", 900) + " REPORT_TAIL"
	f.sp.mu.Lock()
	w := f.sp.st.Workers["compact-w"]
	w.LastReport = longReport
	w.ReportAt = time.Now()
	w.WorktreeBranch = "collie/compact-w-12345678"
	f.sp.mu.Unlock()

	var foldedOut bytes.Buffer
	if err := runShow([]string{"compact-w"}, &foldedOut); err != nil {
		t.Fatalf("runShow compact: %v", err)
	}
	folded := foldedOut.String()
	if strings.Contains(folded, `"sources"`) {
		t.Fatalf("compact show should omit identity.Sources:\n%s", folded)
	}
	if !strings.Contains(folded, "show --full for full text") {
		t.Fatalf("compact show should fold verbose task:\n%s", folded)
	}
	if !strings.Contains(folded, "REPORT_HEAD") || !strings.Contains(folded, "REPORT_TAIL") || !strings.Contains(folded, longReport) {
		t.Fatalf("compact show MUST NEVER truncate last report")
	}
	if !strings.Contains(folded, "\nnext: collie send compact-w") || !strings.Contains(folded, "worktree_branch=collie/compact-w-12345678") {
		t.Fatalf("compact show missing next or worktree_branch:\n%s", folded)
	}

	var fullOut bytes.Buffer
	if err := runShow([]string{"--full", "compact-w"}, &fullOut); err != nil {
		t.Fatalf("runShow --full: %v", err)
	}
	full := fullOut.String()
	if !strings.Contains(full, `"sources"`) || !strings.Contains(full, "brief detail") {
		t.Fatalf("--full show should expand identity and full task:\n%s", full)
	}
}

func TestPassiveProgressZeroWakeAndUrgentOverrides(t *testing.T) {
	t.Parallel()
	f := newRuntimeFixture(t)
	f.spawn(t, "prog-w", "long task")
	f.sp.mu.Lock()
	w := *f.sp.st.Workers["prog-w"]
	f.sp.mu.Unlock()

	// 1. Pure progress report: updates worker LastReport (frontend visible) with 0 task_outbox wakes.
	f.post(t, "report", map[string]any{
		"worker": "prog-w", "text": "step 1 compiled", "progress": true,
	}, 200)
	f.sp.mu.Lock()
	last := f.sp.st.Workers["prog-w"].LastReport
	f.sp.mu.Unlock()
	if last != "step 1 compiled" {
		t.Fatalf("expected worker LastReport updated for frontend card, got %q", last)
	}
	var outboxCount int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_outbox WHERE attempt_id=? AND event_kind='report_progress'", w.AttemptID).Scan(&outboxCount); err != nil || outboxCount != 0 {
		t.Fatalf("passive progress must not create outbox wake: count=%d err=%v", outboxCount, err)
	}

	// 2. Explicit --wake creates outbox wake immediately.
	f.post(t, "report", map[string]any{
		"worker": "prog-w", "text": "milestone reached", "progress": true, "wake": true,
	}, 200)
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_outbox WHERE attempt_id=? AND event_kind='report_progress'", w.AttemptID).Scan(&outboxCount); err != nil || outboxCount != 1 {
		t.Fatalf("explicit --wake progress must create outbox wake: count=%d err=%v", outboxCount, err)
	}

	// 3. BLOCKED: progress report always wakes immediately even without --wake.
	f.post(t, "report", map[string]any{
		"worker": "prog-w", "text": "BLOCKED: need API key", "progress": true,
	}, 200)
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_outbox WHERE attempt_id=? AND event_kind='report_progress'", w.AttemptID).Scan(&outboxCount); err != nil || outboxCount != 2 {
		t.Fatalf("BLOCKED progress must wake immediately: count=%d err=%v", outboxCount, err)
	}

	// 4. Final report_result always wakes immediately.
	f.post(t, "report", map[string]any{
		"worker": "prog-w", "text": "all done",
	}, 200)
	var resultWakes int
	if err := f.sp.db.QueryRow("SELECT count(*) FROM task_outbox WHERE attempt_id=? AND event_kind='report_result'", w.AttemptID).Scan(&resultWakes); err != nil || resultWakes != 1 {
		t.Fatalf("report_result must wake immediately: count=%d err=%v", resultWakes, err)
	}
}

func TestIdleLowPrioDebounceCoalesceAndUrgentCancel(t *testing.T) {
	dir := t.TempDir()
	var driversMu sync.Mutex
	var drivers []*stubRouterDriver
	factory := func() EngineDriver {
		d := newStubRouterDriver("coalesce-thread")
		driversMu.Lock()
		drivers = append(drivers, d)
		driversMu.Unlock()
		return d
	}

	_, sp := newRouterEngineTestSuper(t, dir, factory)
	ctx := context.Background()
	now := time.Now()
	var clockMu sync.Mutex
	sp.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	sp.routerLowPrioDebounce = 2 * time.Second
	sp.routerWake = make(chan struct{}, 4)

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.mu.Unlock()
	target := &Machine{ID: "", Name: "hub", Local: true, Online: true}
	if _, err := sp.openRouterEngine(ctx, target, "codex", sp.routerDir(), "gpt-6.3-astra", "high"); err != nil {
		t.Fatalf("openRouterEngine: %v", err)
	}
	driversMu.Lock()
	d := drivers[0]
	driversMu.Unlock()
	defer func() {
		sp.mu.Lock()
		sp.cancelRouterCoalesceLocked()
		sp.mu.Unlock()
	}()

	// 1. Two low-priority events while idle are held for the 2s coalesce window, then delivered in 1 turn.
	sp.mu.Lock()
	sp.ingestLocked("timer", mainThread, "tm1", "low prio 1", "", routerName, "")
	sp.mu.Unlock()
	sp.tick(ctx)
	d.mu.Lock()
	if len(d.sentTexts) != 0 {
		d.mu.Unlock()
		t.Fatalf("low-prio trigger should be held during 2s debounce, got %v", d.sentTexts)
	}
	d.mu.Unlock()

	sp.mu.Lock()
	sp.ingestLocked("timer", mainThread, "tm2", "low prio 2", "", routerName, "")
	sp.mu.Unlock()
	clockMu.Lock()
	now = now.Add(time.Second)
	clockMu.Unlock()
	sp.tick(ctx)
	d.mu.Lock()
	if len(d.sentTexts) != 0 {
		d.mu.Unlock()
		t.Fatalf("low-prio batch should still wait before 2s, got %v", d.sentTexts)
	}
	d.mu.Unlock()

	clockMu.Lock()
	now = now.Add(time.Second)
	clockMu.Unlock()
	sp.tick(ctx)
	d.mu.Lock()
	if len(d.sentTexts) != 1 || !strings.Contains(d.sentTexts[0], "low prio 1") || !strings.Contains(d.sentTexts[0], "low prio 2") {
		d.mu.Unlock()
		t.Fatalf("expected both low-prio triggers coalesced into 1 turn, got %v", d.sentTexts)
	}
	d.mu.Unlock()

	// Finish turn 1 so router is idle again.
	d.clearActiveTurn()
	d.emit(&TurnCompleted{EventHeader: EventHeader{TurnRef: TurnRef{SessionRef: d.ref, TurnID: "turn-1"}, Sequence: 1}, Status: "completed"})
	sp.pollRouterEngine(ctx)

	// 2. Urgent event (human message) arrives during 2s wait -> cancels timer immediately with 0 delay.
	sp.mu.Lock()
	sp.ingestLocked("timer", mainThread, "tm3", "low prio 3", "", routerName, "")
	sp.mu.Unlock()
	sp.tick(ctx)
	sp.mu.Lock()
	if sp.routerCoalesceUntil.IsZero() {
		sp.mu.Unlock()
		t.Fatal("expected coalesce window active for low prio 3")
	}
	sp.ingestLocked("chat", mainThread, "you", "urgent human message", "", routerName, "")
	cancelledImmediately := sp.routerCoalesceUntil.IsZero() && sp.routerCoalesceTimer == nil
	sp.mu.Unlock()
	if !cancelledImmediately {
		t.Fatal("urgent human trigger must immediately cancel active coalesce timer")
	}
	sp.tick(ctx)
	d.mu.Lock()
	if len(d.sentTexts) != 2 || !strings.Contains(d.sentTexts[1], "urgent human message") {
		d.mu.Unlock()
		t.Fatalf("urgent message should deliver immediately with 0 delay, got %v", d.sentTexts)
	}
	d.mu.Unlock()
}

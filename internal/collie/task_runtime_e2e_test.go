package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// Execute the real node handler (including its SQLite commit), then discard
// the response. Herdr is the only process boundary replaced by a fixture.
type attemptTunnel struct {
	handler                 http.Handler
	dropStart, dropDelivery bool
}

func (c *attemptTunnel) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	if r.URL.Path == "/api/quota" {
		// The fixture worker is available regardless of the host's CLI login.
		writeJSON(rec, 200, MachineQuota{Agents: []AgentQuota{{Kind: "claude", Status: "ok"}}})
		return rec.Result(), nil
	}
	c.handler.ServeHTTP(rec, r)
	if rec.Code == 200 && r.Method == "PUT" {
		if c.dropStart && strings.HasSuffix(r.URL.Path, "/start") {
			c.dropStart = false
			return nil, errors.New("tunnel closed after launch")
		}
		if c.dropDelivery && strings.HasSuffix(r.URL.Path, "/deliver") {
			c.dropDelivery = false
			return nil, errors.New("tunnel closed after delivery")
		}
	}
	return rec.Result(), nil
}

type runtimeFixture struct {
	hub, node      *Server
	sp             *Super
	router, worker *mockHerdrEnv
	tunnel         *attemptTunnel
	receiptDir     string
	api            *http.ServeMux
	machine        *Machine
}

func newRuntimeFixture(t *testing.T) *runtimeFixture {
	t.Helper()
	hub, sp, router := newMockHerdrEnv(t, []mockHerdrPane{{name: routerName, paneID: "r:p1", wsID: "r", kind: "codex", status: "idle"}})
	node, _, worker := newMockHerdrEnv(t, nil)
	node.node = true
	node.sup = nil
	receiptDir := t.TempDir()
	node.initReceipts(receiptDir)
	if node.receipts == nil {
		t.Fatal("node receipt storage")
	}
	t.Cleanup(func() { node.receipts.Close() })
	worker.startSession = "original-native-session"
	for _, kind := range []string{"claude", "codex"} {
		old, ok := binCache.Swap(kind, "fixture-"+kind)
		t.Cleanup(func() {
			if ok {
				binCache.Store(kind, old)
			} else {
				binCache.Delete(kind)
			}
		})
	}
	tunnel := &attemptTunnel{handler: node.NodeRoutes()}
	machine := &Machine{ID: "win", Name: "Windows", OS: "windows", Home: "C:/repo", Online: true, Agents: []string{"claude"}, attemptReceipts: true, client: &http.Client{Transport: tunnel}, conn: node.herdr.local.conn}
	hub.herdr.attach(machine)
	api := http.NewServeMux()
	hub.web = fstest.MapFS{}
	hub.token = "fixture"
	hub.auths = newAuth(sp.db, hub.token)
	hub.auths.devices[hashToken("win-fixture")] = &Device{ID: "win", Kind: "machine"}
	hub.superRoutes(api)
	return &runtimeFixture{hub, node, sp, router, worker, tunnel, receiptDir, api, machine}
}
func (f *runtimeFixture) post(t *testing.T, path string, body any, status int) map[string]any {
	t.Helper()
	return f.postAs(t, "fixture", path, body, status)
}

func (f *runtimeFixture) postAs(t *testing.T, token, path string, body any, status int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/super/"+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	f.api.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("%s = %d, want %d: %s", path, rec.Code, status, rec.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func (f *runtimeFixture) spawn(t *testing.T, name, request string) map[string]any {
	t.Helper()
	return f.post(t, "spawn", map[string]string{"by": "human", "machine": "win", "kind": "claude", "task": "test task", "name": name, "request_id": request, "task_id": "task"}, 202)
}
func (f *runtimeFixture) report(t *testing.T, id, event, text string) {
	t.Helper()
	f.post(t, "report", map[string]string{"attempt_id": id, "task_id": "task", "event_id": event, "text": text}, 200)
}

func TestTaskRuntimeE2ELostACK(t *testing.T) {
	f := newRuntimeFixture(t)
	f.tunnel.dropStart = true
	f.tunnel.dropDelivery = true
	res := f.spawn(t, "worker", "request")
	id := res["attempt_id"].(string)
	attempt := func() TaskAttempt {
		t.Helper()
		a, err := f.sp.ledger.GetAttempt(id)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if res["status"] != "unconfirmed" || attempt().AckState != "unconfirmed" || f.worker.starts != 1 {
		t.Fatalf("lost launch ACK: %+v %+v", res, attempt())
	}
	f.hub.herdr.detach("win", nil)
	if replay := f.spawn(t, "worker", "request"); replay["attempt_id"] != id || f.worker.starts != 1 {
		t.Fatal(replay)
	}
	if err := f.node.receipts.Close(); err != nil {
		t.Fatal(err)
	}
	f.node.initReceipts(f.receiptDir)
	f.machine.Online = true
	f.hub.herdr.attach(f.machine)
	ctx := context.Background()
	f.sp.tick(ctx)
	if a := attempt(); a.NativeSessionID != f.worker.startSession || a.PaneID != "new:p1@win" || a.AckState != "unconfirmed" {
		t.Fatalf("reconciled launch / lost delivery ACK: %+v", a)
	}
	f.sp.tick(ctx)
	if a := attempt(); a.AckState != "confirmed" || len(f.worker.prompts) != 1 || f.worker.starts != 1 || f.worker.prompts[0].target != "new:p1" {
		t.Fatalf("duplicate launch/brief or wrong session: %+v (%v)", a, f.worker.prompts)
	}
	args := map[string]string{"pane": "new:p1", "event_id": "result", "text": "verified result"}
	f.postAs(t, "win-fixture", "report", args, 200)
	f.postAs(t, "win-fixture", "report", args, 200)
	args["text"] = "conflicting replay"
	f.postAs(t, "win-fixture", "report", args, 409)
	f.sp.tick(ctx)
	f.sp.tick(ctx)
	if len(f.router.prompts) != 1 || !strings.Contains(f.router.prompts[0].text, "verified result") {
		t.Fatalf("router wakes: %+v", f.router.prompts)
	}
	f.post(t, "tasks/task/accept", map[string]string{"attempt_id": id}, 200)
	if task, err := f.sp.ledger.GetTask("task"); err != nil || task.ReviewState != ReviewAccepted {
		t.Fatalf("review: %+v %v", task, err)
	}
}

func TestTaskRuntimeE2EWithdrawRequests(t *testing.T) {
	f := newRuntimeFixture(t)
	id := f.spawn(t, "worker", "request")["attempt_id"].(string)
	f.report(t, id, "q", "BLOCKED: where should the file go?")
	var qid string
	if err := f.sp.db.QueryRow("SELECT request_id FROM task_requests WHERE attempt_id=? AND kind='blocked'", id).Scan(&qid); err != nil {
		t.Fatal(err)
	}
	f.sp.mu.Lock()
	err := f.sp.projectOutboxLocked()
	f.sp.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	decision := RequestDecision{TaskID: "task", AttemptID: id, Version: 1, Resolution: "here", ResolvedBy: "human"}
	f.post(t, "requests/"+qid+"/resolve", decision, 200)
	f.post(t, "requests/"+qid+"/resolve", decision, 409)
	checkCancelled := func(id string) {
		t.Helper()
		var state string
		if err := f.sp.db.QueryRow("SELECT status FROM task_outbox WHERE request_id=? AND event_kind!='request_resolved'", id).Scan(&state); err != nil || state != "cancelled" {
			t.Fatalf("%s wake=%s err=%v", id, state, err)
		}
	}
	checkCancelled(qid)
	f.worker.setPane("worker", "blocked", "Approve this action?\n❯ 1. Yes\n  2. No\nEnter to confirm")
	ctx := context.Background()
	f.router.setPane(routerName, "working", "")
	f.sp.tick(ctx)
	w := f.sp.st.Workers["worker"]
	if w.ApprovalID == "" {
		t.Fatal("native dialog not registered")
	}
	approval := w.ApprovalID
	f.post(t, "answer", map[string]any{"worker": "worker", "choice": "1", "request_id": approval, "version": 2}, 409)
	f.post(t, "answer", map[string]any{"worker": "worker", "choice": "1", "request_id": approval, "version": 1}, 200)
	checkCancelled(approval)
	f.post(t, "answer", map[string]any{"worker": "worker", "choice": "1", "request_id": approval, "version": 1}, 409)
	f.worker.setPane("worker", "blocked", "Use directory B?\n❯ 1. Yes\n  2. No\nEnter to confirm")
	f.sp.tick(ctx)
	approval = w.ApprovalID
	f.worker.setPane("worker", "working", "continuing")
	f.sp.tick(ctx)
	checkCancelled(approval)
	f.worker.setPane("worker", "blocked", "Use directory C?\n❯ 1. Yes\n  2. No\nEnter to confirm")
	f.sp.tick(ctx)
	approval = w.ApprovalID
	f.report(t, id, "done", "completed")
	checkCancelled(approval)
	f.post(t, "answer", map[string]any{"worker": "worker", "choice": "1", "request_id": approval, "version": 1}, 409)
	f.router.setPane(routerName, "idle", "")
	f.sp.tick(ctx)
	for _, p := range f.router.prompts {
		if strings.Contains(p.text, "BLOCKED") {
			t.Fatal("withdrawn wake reached router", p)
		}
	}
}

func TestTaskRuntimeE2ELateAttempt(t *testing.T) {
	f := newRuntimeFixture(t)
	old := f.spawn(t, "first", "r1")["attempt_id"].(string)
	f.report(t, old, "initial", "first result")
	f.post(t, "tasks/task/rework", map[string]string{"attempt_id": old}, 200)
	next := f.spawn(t, "second", "r2")["attempt_id"].(string)
	f.report(t, next, "final", "new result")
	f.post(t, "tasks/task/accept", map[string]string{"attempt_id": next}, 200)
	before, err := f.sp.ledger.GetTask("task")
	if err != nil {
		t.Fatal(err)
	}
	f.post(t, "tasks/task/accept", map[string]string{"attempt_id": old}, 409)
	f.report(t, old, "late", "obsolete")
	after, err := f.sp.ledger.GetTask("task")
	if err != nil || after.LatestAttemptID != next || after.Revision != before.Revision || after.ReviewState != ReviewAccepted {
		t.Fatalf("changed result: %+v %v", after, err)
	}
	events, err := f.sp.ledger.TaskEvents("task")
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	if !last.AuditOnly || last.EventID != "late" || f.sp.st.Workers["first"].LastReport != "first result" {
		t.Fatal(last)
	}
}

func TestTaskRuntimeE2ERouterLock(t *testing.T) {
	f := newRuntimeFixture(t)
	f.sp.st.Settings.RouterMachine = "missing"
	f.sp.st.Settings.RouterKind = "claude"
	f.post(t, "say", map[string]any{"text": "work on Windows", "override": true, "machine": "win", "kind": "codex"}, 200)
	st := f.sp.settings()
	if st.RouterMachine != "missing" || st.RouterKind != "claude" {
		t.Fatal(st)
	}
	if m, _, err := f.sp.resolveRouterTarget(st); m != nil || err == nil {
		t.Fatalf("silent drift: %v %v", m, err)
	}
	st.RouterMachine = "win"
	f.machine.Agents = []string{"codex"}
	if m, _, err := f.sp.resolveRouterTarget(st); m != nil || err == nil {
		t.Fatalf("silent engine change: %v %v", m, err)
	}
	// A live namesake on the hub must not consume the queued event either.
	f.sp.tick(context.Background())
	deadline := time.Now().Add(time.Second)
	for {
		f.sp.mu.Lock()
		launching := f.sp.routerLaunching
		f.sp.mu.Unlock()
		if !launching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("router resolution did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	if f.router.starts != 0 || f.worker.starts != 0 {
		t.Fatal("unselected router was started")
	}
	if len(f.router.prompts) != 0 || f.sp.st.Triggers[len(f.sp.st.Triggers)-1].Status != "queued" {
		t.Fatal("event did not wait for pinned router")
	}
}

func TestRouterRestartsAndReceivesChatWithoutWorkerEngines(t *testing.T) {
	f := newRuntimeFixture(t)
	f.sp.st.Settings.RouterKind = "codex"
	f.router.startSession = "router-session"
	if err := f.sp.RestartRouter(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		f.sp.mu.Lock()
		launching, fresh := f.sp.routerLaunching, f.sp.routerFresh
		f.sp.mu.Unlock()
		if !launching {
			if !fresh {
				t.Fatalf("router failed to start: %+v", f.sp.st.Entries)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("router launch timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.sp.Ingest("chat", mainThread, "you", "check router delivery", "", routerName, "")
	f.sp.tick(t.Context())
	f.router.mu.Lock()
	defer f.router.mu.Unlock()
	if f.router.starts != 1 || len(f.router.closedWS) != 1 || f.router.closedWS[0] != "r" || len(f.router.prompts) != 1 ||
		f.router.prompts[0].target != "new:p1" || !strings.Contains(f.router.prompts[0].text, "check router delivery") {
		t.Fatalf("starts=%d closed=%v prompts=%v", f.router.starts, f.router.closedWS, f.router.prompts)
	}
}

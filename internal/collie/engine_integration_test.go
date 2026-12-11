package collie

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const fixtureNativeThread = "00000000-0000-4000-8000-000000000006"

func engineFixture(t *testing.T, history int) *runtimeFixture {
	f := newRuntimeFixture(t)
	dir := t.TempDir()
	var err error
	f.node.engines, err = NewEngineManager(4, history, func() EngineDriver { return mockDriver("integration", dir) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.node.closeEngines)
	f.machine.EngineCaps = []string{engineCapability}
	return f
}
func waitEngine(t *testing.T, f *runtimeFixture, name string, until func(Worker) bool) Worker {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		f.sp.mu.Lock()
		w := *f.sp.st.Workers[name]
		f.sp.mu.Unlock()
		if until(w) {
			return w
		}
		if err := f.sp.pollEngine(ctx, w); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("worker %s timed out: %+v", name, f.sp.st.Workers[name])
	return Worker{}
}
func TestEngineIntegrationResumeReplayAndAnswer(t *testing.T) {
	t.Setenv("COLLIE_CODEX_DRIVER", appDriver)
	f := engineFixture(t, 128)
	res := f.post(t, "spawn", map[string]string{"resume": "cx-" + fixtureNativeThread + "@win", "task": "resume and inspect", "name": "runner", "model": "mock-model", "effort": "high"}, 202)
	id := res["attempt_id"].(string)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.FirstTurn == "delivered" })
	if w.PaneID != "" || w.Session != fixtureNativeThread || w.HandleID == "" || w.Epoch == 0 || f.worker.starts != 0 {
		t.Fatal(w)
	}
	// The child emits the rest of the first turn with no Hub connection.
	f.hub.herdr.detach("win", nil)
	if err := f.sp.pollEngine(context.Background(), w); err == nil {
		t.Fatal("offline poll succeeded")
	}
	f.machine.Online = true
	f.hub.herdr.attach(f.machine)
	w = waitEngine(t, f, "runner", func(w Worker) bool { return w.Status == "blocked" })
	cards, err := engineCards(f.sp.db, w)
	if err != nil || len(cards) != 2 {
		t.Fatal(cards, err)
	}
	var approval, question engineCard
	for _, c := range cards {
		switch string(c.Input.NativeID) {
		case "0":
			approval = c
		case `"0"`:
			question = c
		}
	}
	card, err := f.sp.ledger.GetRequest(approval.ID)
	if err != nil || card.Epoch != w.Epoch || string(card.NativeID) != "0" {
		t.Fatal(card, err)
	}
	if approval.ID == "" || question.ID == "" || approval.ID == question.ID {
		t.Fatal(cards)
	}
	var page EngineEventPage
	if err = f.hub.engineCall(context.Background(), w, "events", "", nil, &page, url.Values{"after": {"0"}}); err != nil {
		t.Fatal(err)
	}
	if err = f.sp.ledger.consumeEnginePage(w, page, SessionSnapshot{}); err != nil {
		t.Fatal(err)
	}
	var total int
	if err = f.sp.db.QueryRow("SELECT count(*) FROM engine_events WHERE attempt_id=?", id).Scan(&total); err != nil || total != len(page.Records) {
		t.Fatal(total, len(page.Records), err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	req := httptest.NewRequest("GET", "/api/external/"+join("cx-"+w.Session, "win")+"/chat", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer fixture")
	out := httptest.NewRecorder()
	f.hub.Routes().ServeHTTP(out, req)
	cancel()
	for _, term := range []string{"event: reset", "event: meta", "event: live", "event: patch", "delta fixture", "commandExecution", "accept [q-"} {
		if !strings.Contains(out.Body.String(), term) {
			t.Fatalf("missing %q in %s", term, out.Body.String())
		}
	}
	// The ordinary external composer posts the option label unchanged.
	raw, _ := json.Marshal(map[string]string{"text": approval.optionLabel("accept")})
	out = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/external/"+join("cx-"+w.Session, "win")+"/send", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer fixture")
	f.hub.Routes().ServeHTTP(out, req)
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	f.post(t, "answer", workerAnswer{"runner", "blue", question.ID, 1}, 200)
	f.post(t, "answer", workerAnswer{"runner", "blue", question.ID, 1}, 409)
	waitEngine(t, f, "runner", func(w Worker) bool { return w.Status == "idle" })
	a, err := f.sp.ledger.GetAttempt(id)
	if err != nil || a.Driver != appDriver || a.Epoch != w.Epoch || a.HandleID != w.HandleID || a.ActualModel != "mock-model" || a.ActualEffort != "high" || a.PaneID != "" {
		t.Fatal(a, err)
	}
	show, _ := f.sp.Show("runner")
	if !strings.Contains(show, "delta fixture") || !strings.Contains(show, "tokens: 42") {
		t.Fatal(show)
	}
	task, err := f.sp.ledger.GetTask(a.TaskID)
	if err != nil || task.ReviewState != ReviewPending {
		t.Fatal(task, err)
	}
	// Turning off the rollout applies only to new dispatches.
	f.sp.st.Settings.CodexDriver = "legacy"
	f.post(t, "send", map[string]string{"to": "runner", "text": "second turn"}, 202)
	waitEngine(t, f, "runner", func(w Worker) bool {
		var n int
		f.sp.db.QueryRow("SELECT count(*) FROM engine_events WHERE handle_id=? AND json_extract(event,'$.kind')='turnCompleted'", w.HandleID).Scan(&n)
		return n == 2
	})
	show, _ = f.sp.Show("runner")
	if strings.Contains(show, "tokens: 42") {
		t.Fatal("stale usage", show)
	}
	f.postAs(t, "win-fixture", "report", map[string]string{"attempt_id": id, "text": "verified"}, 200)
	f.post(t, "tasks/"+a.TaskID+"/accept", map[string]string{"attempt_id": id}, 200)
	f.post(t, "send", map[string]string{"to": "runner", "text": "new task, same conversation"}, 202)
	successor := waitEngine(t, f, "runner", func(w Worker) bool {
		var n int
		f.sp.db.QueryRow("SELECT count(*) FROM engine_events WHERE attempt_id=? AND json_extract(event,'$.kind')='turnCompleted'", w.AttemptID).Scan(&n)
		return w.AttemptID != id && n == 1
	})
	if successor.engineRef() != w.engineRef() {
		t.Fatal("follow-up replaced its engine", successor)
	}
	f.post(t, "stop", map[string]any{"worker": "runner", "force": true}, 200)
	if _, ok := f.node.engines.Lookup("runner"); ok {
		t.Fatal("engine leaked")
	}
	f.spawn(t, "legacy", "fallback")
	if f.worker.starts != 1 || f.sp.st.Workers["legacy"].Driver == appDriver {
		t.Fatal("rollback did not use herdr")
	}
}

// A real authenticated Upgrade and two independent yamux sessions share
// exactly one NodeRoutes handler and its stdio process.
func TestEngineYamuxReconnectReconcilesTruncatedInputs(t *testing.T) {
	f := engineFixture(t, 1)
	f.hub.herdr.detach("win", nil)
	relay := &Server{herdr: f.hub.herdr, auths: f.hub.auths}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/node/connect", relay.nodeConnect)
	httpHub := httptest.NewServer(mux)
	defer httpHub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	handler := f.node.NodeRoutes()
	connect := func() func() {
		life, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			done <- nodeSession(life, nodeConfig{Hub: httpHub.URL, Token: "win-fixture"}, "fixture", "test", f.node.home, "collie", "", handler, engineCapability)
		}()
		for {
			if m, e := relay.herdr.machine("win"); e == nil && contains(m.EngineCaps, engineCapability) {
				break
			}
			select {
			case e := <-done:
				t.Fatal(e)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
		return func() {
			stop()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			for {
				if _, e := relay.herdr.machine("win"); e != nil {
					break
				}
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				time.Sleep(time.Millisecond)
			}
		}
	}
	disconnect := connect()
	t.Setenv("COLLIE_CODEX_DRIVER", appDriver)
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "wire"}, 202)
	w := *f.sp.st.Workers["wire"]
	if w.Driver != appDriver || w.PaneID != "" {
		t.Fatal(w)
	}
	if err := f.sp.pollEngine(ctx, w); err != nil {
		t.Fatal(err)
	} // first turn sent over yamux
	disconnect()
	h, ok := f.node.engines.Lookup(w.Name)
	if !ok {
		t.Fatal("tunnel took down engine")
	}
	for {
		snap, err := h.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Pending) == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	disconnect = connect()
	defer disconnect()
	page, snap, e := f.sp.enginePage(ctx, w)
	if e != nil || !page.Truncated || snap.Epoch != w.Epoch {
		t.Fatal(page, snap, e)
	}
	if err := f.sp.applyEnginePage(ctx, w, page, snap); err != nil {
		t.Fatal(err)
	}
	cards, err := engineCards(f.sp.db, w)
	if err != nil || len(cards) != 2 {
		t.Fatal(cards, err)
	}
	f.post(t, "stop", map[string]any{"worker": w.Name, "force": true}, 200)
	cards, err = engineCards(f.sp.db, w)
	if err != nil || len(cards) != 0 {
		t.Fatal("orphaned cards", cards, err)
	}
}

func TestEngineHubLocalDispatch(t *testing.T) {
	f := engineFixture(t, 16)
	f.hub.initReceipts(t.TempDir())
	defer f.hub.receipts.Close()
	f.hub.initEngines()
	if f.hub.engines == nil {
		t.Fatal("hub engine manager missing")
	}
	dir := t.TempDir()
	f.hub.engines.factory = func() EngineDriver { return mockDriver("integration", dir) }
	defer f.hub.closeEngines()
	f.hub.herdr.local.EngineCaps = []string{engineCapability}
	localAgents(f.hub.home, true)
	f.sp.st.Settings.CodexDriver = appDriver
	f.post(t, "spawn", map[string]string{"kind": "codex", "machine": "hub", "cwd": f.hub.home, "task": "test local", "name": "localworker"}, 202)
	w := waitEngine(t, f, "localworker", func(w Worker) bool { return w.Status == "blocked" })
	if w.HandleID == "" || w.Machine != "" || w.PaneID != "" {
		t.Fatal(w)
	}
	f.post(t, "stop", map[string]any{"worker": w.Name, "force": true}, 200)
	if _, ok := f.hub.engines.Lookup(w.Name); ok {
		t.Fatal("local process leaked")
	}
}

func TestEngineGateAndPersistentConflict(t *testing.T) {
	t.Setenv("COLLIE_CODEX_DRIVER", "")
	f := engineFixture(t, 16)
	if engineSelected("", "codex", f.machine) {
		t.Fatal("enabled by default")
	}
	f.spawn(t, "legacy", "default")
	if f.worker.starts != 1 {
		t.Fatal("default did not start pane")
	}
	t.Setenv("COLLIE_CODEX_DRIVER", appDriver)
	f.machine.EngineCaps = nil
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "name": "oldnode", "task": "test"}, 202)
	if f.worker.starts != 2 {
		t.Fatal("old node did not start pane")
	}
	f.machine.EngineCaps = []string{engineCapability}
	f.post(t, "spawn", map[string]any{"machine": "win", "kind": "codex", "task": "test", "args": []string{"--unknown"}}, 400)
	post := func(spec OpenSpec) *httptest.ResponseRecorder {
		b, _ := json.Marshal(spec)
		r := httptest.NewRequest(http.MethodPost, enginePath+"open?opID=same", bytes.NewReader(b))
		out := httptest.NewRecorder()
		f.node.NodeRoutes().ServeHTTP(out, r)
		return out
	}
	spec := OpenSpec{WorkerID: "direct", ThreadID: fixtureNativeThread}
	out := post(spec)
	if out.Code != 200 {
		t.Fatal(out.Body.String())
	}
	f.node.receipts.Close()
	f.node.initReceipts(f.receiptDir)
	replay := post(spec)
	if replay.Code != 200 || replay.Body.String() != out.Body.String() {
		t.Fatal(replay.Body.String())
	}
	spec.Cwd = "other"
	if out = post(spec); out.Code != 409 {
		t.Fatal(out.Code, out.Body.String())
	}
}

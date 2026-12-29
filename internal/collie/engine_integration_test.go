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
	f.machine.Agents = []string{"codex"}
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
	t.Setenv("COLLIE_CODEX_DRIVER", "legacy")
	f := engineFixture(t, 128)
	res := f.post(t, "spawn", map[string]string{"resume": "cx-" + fixtureNativeThread + "@win", "task": "resume and inspect", "name": "runner", "model": "mock-model", "effort": "high"}, 202)
	id := res["attempt_id"].(string)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.FirstTurn == "delivered" })
	if w.PaneID != "" || w.Session != fixtureNativeThread || w.HandleID == "" || w.Epoch == 0 {
		t.Fatal(w)
	}
	// The child emits the rest of the first turn with no Hub connection.
	f.hub.fleet.detach("win", nil)
	if err := f.sp.pollEngine(context.Background(), w); err == nil {
		t.Fatal("offline poll succeeded")
	}
	f.machine.Online = true
	f.hub.fleet.attach(f.machine)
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
	if _, err = f.sp.ledger.consumeEnginePage(w, page, SessionSnapshot{}); err != nil {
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
	for _, term := range []string{"event: reset", "event: meta", "event: status", "event: patch", "delta fixture", "commandExecution", "accept [q-"} {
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
	f.post(t, "answer", workerAnswer{Worker: "runner", Choice: "blue", RequestID: question.ID, Version: 1}, 200)
	f.post(t, "answer", workerAnswer{Worker: "runner", Choice: "blue", RequestID: question.ID, Version: 1}, 409)
	w = waitEngine(t, f, "runner", func(w Worker) bool { return w.Status == "idle" })
	assertEngineReport(t, f, w, "result from turn-1", 1)
	a, err := f.sp.ledger.GetAttempt(id)
	if err != nil || a.Driver != appDriver || a.Epoch != w.Epoch || a.HandleID != w.HandleID || a.ActualModel != "mock-model" || a.ActualEffort != "high" || a.PaneID != "" {
		t.Fatal(a, err)
	}
	show, _ := f.sp.Show("runner")
	if !strings.Contains(show, "delta fixture") || !strings.Contains(show, "tokens: 42") {
		t.Fatal(show)
	}
	task, err := f.sp.ledger.GetTask(a.TaskID)
	if err != nil || task.ReviewState != ReviewSubmitted {
		t.Fatal(task, err)
	}
	f.post(t, "send", map[string]string{"to": "runner", "text": "second turn"}, 202)
	second := waitEngine(t, f, "runner", func(w Worker) bool {
		var n int
		f.sp.db.QueryRow("SELECT count(*) FROM engine_events WHERE handle_id=? AND json_extract(event,'$.kind')='turnCompleted'", w.HandleID).Scan(&n)
		return n == 2
	})
	show, _ = f.sp.Show("runner")
	if strings.Contains(show, "tokens: 42") {
		t.Fatal("stale usage", show)
	}
	assertEngineReport(t, f, second, "result from turn-2", 1)
	if second.AttemptID == id {
		t.Fatal("second submission reused a terminal attempt")
	}
	var prompt string
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=? AND turn_id='turn-2'", w.HandleID).Scan(&prompt); err != nil || prompt != "second turn" {
		t.Fatal(prompt, err)
	}
	f.post(t, "tasks/"+second.TaskID+"/accept", map[string]string{"attempt_id": second.AttemptID}, 200)
	f.post(t, "send", map[string]string{"to": "runner", "text": "new task, same conversation"}, 202)
	successor := waitEngine(t, f, "runner", func(w Worker) bool {
		var n int
		f.sp.db.QueryRow("SELECT count(*) FROM engine_events WHERE attempt_id=? AND json_extract(event,'$.kind')='turnCompleted'", w.AttemptID).Scan(&n)
		return w.AttemptID != second.AttemptID && n == 1
	})
	if successor.engineRef() != w.engineRef() {
		t.Fatal("follow-up replaced its engine", successor)
	}
	f.post(t, "stop", map[string]any{"worker": "runner", "force": true}, 200)
	if _, ok := f.node.engines.Lookup("runner"); ok {
		t.Fatal("engine leaked")
	}

}

// A real authenticated Upgrade and two independent yamux sessions share
// exactly one NodeRoutes handler and its stdio process.
func TestEngineYamuxReconnectReconcilesTruncatedInputs(t *testing.T) {
	f := engineFixture(t, 1)
	f.hub.fleet.detach("win", nil)
	relay := &Server{fleet: f.hub.fleet, auths: f.hub.auths}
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
			done <- nodeSession(life, nodeConfig{Hub: httpHub.URL, Token: "win-fixture"}, "fixture", "test", f.node.home, "collie", handler, engineCapability+" agy:acp:v1")
		}()
		for {
			if m, e := relay.fleet.machine("win"); e == nil && contains(m.EngineCaps, engineCapability) && contains(m.EngineCaps, "agy:acp:v1") {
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
				if _, e := relay.fleet.machine("win"); e != nil {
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
	previous := getDefaultProcessLedger()
	t.Cleanup(func() { setDefaultProcessLedger(previous) })
	f.hub.initEngines()
	if f.hub.engines == nil {
		t.Fatal("hub engine manager missing")
	}
	dir := t.TempDir()
	f.hub.engines.factories[appDriver] = func() EngineDriver { return mockDriver("integration", dir) }
	defer f.hub.closeEngines()
	f.hub.fleet.local.EngineCaps = []string{engineCapability}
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
	t.Setenv("COLLIE_CODEX_DRIVER", "legacy")
	f := engineFixture(t, 16)
	f.machine.EngineCaps = nil
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "name": "oldnode", "task": "test"}, 400)
	if f.sp.st.Workers["oldnode"] != nil {
		t.Fatal("missing capability created a worker")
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

func assertEngineReport(t *testing.T, f *runtimeFixture, w Worker, want string, count int) {
	t.Helper()
	if want != "" && (w.FirstTurn != "reported" || w.LastReport != want) {
		t.Fatalf("worker projection: %+v", w)
	}
	var wakes int
	err := f.sp.db.QueryRow("SELECT count(*) FROM task_outbox WHERE attempt_id=? AND event_kind IN ('report_result','report_progress')", w.AttemptID).Scan(&wakes)
	if err != nil || wakes != count {
		t.Fatalf("report wakes = %d, want %d: %v", wakes, count, err)
	}
	for range 2 {
		if err := f.sp.projectOutboxLocked(); err != nil {
			t.Fatal(err)
		}
	}
	var triggers, queued int
	for _, tr := range f.sp.st.Triggers {
		if tr.SourceAttemptID == w.AttemptID && strings.HasPrefix(tr.OutboxID, "report/") {
			if tr.Status == "queued" {
				queued++
				if !contains(tr.Targets, routerName) || !strings.Contains(tr.Text, want) {
					t.Fatal(tr)
				}
			}
			if tr.Thread != w.Thread {
				t.Fatal(tr)
			}
			triggers++
		}
	}
	if want != "" && queued != 1 {
		t.Fatalf("queued report triggers = %d, want 1", queued)
	}
	if triggers != count {
		t.Fatalf("router triggers = %d, want %d", triggers, count)
	}
}

func TestEnginePromptMemoryAndCriteria(t *testing.T) {
	f := engineFixture(t, 32)
	memoryCatalog(t, f)
	f.post(t, "spawn", map[string]any{"name": "runner", "machine": "win", "kind": "codex", "cwd": "C:/repo", "task": "inspect the checkout", "acceptance": []AcceptanceCriterion{{ID: "proof", Check: "show the test result"}}}, 202)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.FirstTurn == "delivered" })
	task, err := f.sp.ledger.GetTask(w.TaskID)
	if err != nil || task.ProjectID != "project" {
		t.Fatalf("tasks.project_id = %q err=%v, want project", task.ProjectID, err)
	}
	var prompt string
	if err := f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=?", w.HandleID).Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	requireContent(t, prompt, []string{"inspect the checkout", `"id":"proof","check":"show the test result"`}, []string{"[Committed project memory:", "collie project-memory", "Propose evidence-backed", "You are worker", "How this works:", " report --attempt-id ", "BLOCKED:"})
}

func TestEngineCompletionOutcomes(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"explicit", "progress", "failed", "interrupted", "empty"} {
		t.Run(status, func(t *testing.T) {
			f := engineFixture(t, 32)
			mode := "completion-" + status
			if status == "explicit" || status == "progress" {
				mode = "completion-completed"
			}
			dir := t.TempDir()
			f.node.engines.factories[appDriver] = func() EngineDriver { return mockDriver(mode, dir) }
			f.post(t, "spawn", map[string]string{"name": "runner", "machine": "win", "kind": "codex", "thread": "project-thread", "task": "work"}, 202)
			w := waitEngine(t, f, "runner", func(w Worker) bool { return w.FirstTurn == "delivered" })
			var want string
			if status == "explicit" || status == "progress" {
				want = "artifact attached"
				if status == "progress" {
					want = "BLOCKED: please confirm"
				}
				f.postAs(t, "win-fixture", "report", map[string]any{"attempt_id": w.AttemptID, "text": want, "artifacts": []ReportArtifact{{URI: "file:///fixture"}}}, 200)
			}
			w = waitEngine(t, f, "runner", func(w Worker) bool {
				var n int
				if err := f.sp.db.QueryRow("SELECT count(*) FROM task_events WHERE attempt_id=? AND kind='engine_turn_completed'", w.AttemptID).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n == 1
			})
			// Re-ingest the whole page, as after a lost response.
			var page EngineEventPage
			if err := f.hub.engineCall(context.Background(), w, "events", "", nil, &page, url.Values{"after": {"0"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.sp.ledger.consumeEnginePage(w, page, SessionSnapshot{}); err != nil {
				t.Fatal(err)
			}
			var tokens int
			if err := f.sp.db.QueryRow("SELECT json_extract(payload_json,'$.payload.usage.total.totalTokens') FROM task_events WHERE attempt_id=? AND kind='engine_turn_completed'", w.AttemptID).Scan(&tokens); err != nil || tokens != 123 {
				t.Fatal(tokens, err)
			}
			a := ledgerOK[TaskAttempt](t)(f.sp.ledger.GetAttempt(w.AttemptID))
			if a.ActualModel != "mock-model" || a.ActualEffort != "high" {
				t.Fatal(a)
			}
			if want != "" {
				if len(w.Artifacts) != 1 || w.Artifacts[0].URI != "file:///fixture" {
					t.Fatal(w.Artifacts)
				}
				assertEngineReport(t, f, w, want, 1)
				if status == "progress" {
					f.post(t, "send", map[string]string{"to": w.Name, "text": "confirmed"}, 202)
					second := waitEngine(t, f, w.Name, func(w Worker) bool { return w.LastReport == "result from turn-2" })
					if second.AttemptID != w.AttemptID {
						t.Fatal("progress report replaced attempt")
					}
					assertEngineReport(t, f, second, "result from turn-2", 2)
				}
				return
			}
			task := ledgerOK[Task](t)(f.sp.ledger.GetTask(w.TaskID))
			if w.FirstTurn == "reported" || w.LastReport != "" || task.ReviewState != ReviewPending {
				t.Fatal(w, task)
			}
			if status != "empty" && (a.Status != status || task.ScheduleState != ScheduleTerminal) {
				t.Fatal(a, task)
			}
			assertEngineReport(t, f, w, "", 0)
		})
	}
}

func TestDefaultAgyWorkerDispatch(t *testing.T) {
	for _, kind := range []string{"agy"} {
		t.Run(kind, func(t *testing.T) {
			f := engineFixture(t, 128)
			dir := t.TempDir()
			driver := engineDriverName(kind)
			env := "COLLIE_" + strings.ToUpper(kind) + "_DRIVER"
			t.Setenv(env, "legacy")
			f.machine.Home = dir
			f.machine.Agents = []string{kind}
			f.machine.EngineCaps = []string{kind + ":" + driver + ":v1"}
			f.node.engines.factories = map[string]func() EngineDriver{driver: func() EngineDriver { return phaseBDriver(kind, "dialog", dir) }}
			f.post(t, "settings", map[string]any{"settings": map[string]string{kind + "_driver": "legacy", "codex_driver": "obsolete"}}, 200)
			spawn := func(name string) {
				f.post(t, "spawn", map[string]string{"machine": "win", "kind": kind, "name": name, "cwd": dir, "task": "native completion"}, 202)
			}
			f.post(t, "spawn", map[string]any{"machine": "win", "kind": kind, "task": "reject", "args": []string{"--unknown"}}, 400)
			spawn("runner")
			w := waitEngine(t, f, "runner", func(w Worker) bool { return w.Status == "blocked" })
			cards, err := engineCards(f.sp.db, w)
			if err != nil || len(cards) != 1 {
				t.Fatal(cards, err)
			}
			if w.Driver != driver {
				t.Fatal(w)
			}
			choice := "once"
			f.post(t, "answer", workerAnswer{Worker: w.Name, Choice: choice, RequestID: cards[0].ID, Version: 1}, 200)
			w = waitEngine(t, f, "runner", func(w Worker) bool { return w.FirstTurn == "reported" })
			assertEngineReport(t, f, w, "result 1", 1)
			var page EngineEventPage
			if err = f.hub.engineCall(context.Background(), w, "events", "", nil, &page, url.Values{"after": {"0"}}); err != nil {
				t.Fatal(err)
			}
			if _, err = f.sp.ledger.consumeEnginePage(w, page, SessionSnapshot{}); err != nil {
				t.Fatal(err)
			}
			assertEngineReport(t, f, w, "result 1", 1)
			var prompt string
			if err = f.sp.db.QueryRow("SELECT text FROM engine_prompts WHERE handle_id=?", w.HandleID).Scan(&prompt); err != nil || strings.Contains(prompt, "report --attempt-id") {
				t.Fatal(prompt, err)
			}
			f.post(t, "stop", map[string]any{"worker": w.Name, "force": true}, 200)
			f.machine.EngineCaps = nil
			f.post(t, "spawn", map[string]string{"machine": "win", "kind": kind, "name": "oldnode", "task": "reject"}, 400)
			if f.sp.st.Workers["oldnode"] != nil {
				t.Fatal("missing capability created a worker")
			}
		})
	}
}

func TestRetiredWorkerHistorySurvivesResume(t *testing.T) {
	t.Parallel()
	f := engineFixture(t, 16)
	const name = "codex-1"
	raw := `{"name":"codex-1","kind":"codex","driver":"","machine":"win","pane":"old:p1@win","workspace_id":"old@win","status":"done","ended":true,"launch_pending":true,"session":"` + fixtureNativeThread + `","last_report":"saved report","thread":"chat:main"}`
	if _, err := f.sp.db.Exec("INSERT INTO workers(name,created_at,data) VALUES(?,0,?)", name, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.sp.db.Exec("INSERT OR REPLACE INTO kv VALUES('settings',?)", `{"router_kind":"codex","codex_driver":"legacy","pi_driver":"unknown","agy_driver":"legacy"}`); err != nil {
		t.Fatal(err)
	}
	var err error
	f.sp.st, err = loadState(f.sp.db, f.hub.home)
	if err != nil {
		t.Fatal(err)
	}
	show, ok := f.sp.Show(name)
	if !ok || !strings.Contains(show, "saved report") || !strings.Contains(show, "old:p1@win") || strings.Contains(show, "herdr agent read") {
		t.Fatal(show)
	}
	f.post(t, "stop", map[string]string{"worker": name}, 409)
	f.post(t, "send", map[string]string{"to": name, "text": "stale command"}, 409)
	f.sp.tick(t.Context())
	if err := saveState(f.sp.db, f.sp.st, nil); err != nil {
		t.Fatal(err)
	}
	// A record evicted from the working set still owns its historical name.
	delete(f.sp.st.Workers, name)
	if cold, ok := f.sp.Show(name); !ok || cold != show {
		t.Fatal(cold)
	}
	f.post(t, "spawn", map[string]string{"resume": name, "task": "continue"}, 202)
	w := f.sp.st.Workers["codex-2"]
	if w == nil || w.Session != fixtureNativeThread || w.Driver != appDriver || w.PaneID != "" {
		t.Fatal(w)
	}
	var saved string
	if err := f.sp.db.QueryRow("SELECT data FROM workers WHERE name=?", name).Scan(&saved); err != nil || saved != raw {
		t.Fatal(saved, err)
	}
}

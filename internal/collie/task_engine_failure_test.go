package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func failureWorker(t *testing.T) (*TaskLedger, Worker) {
	t.Helper()
	l := testLedgerAt(t, filepath.Join(t.TempDir(), "herd.db"))
	w := Worker{Name: "runner", Kind: "codex", Machine: "win", Driver: appDriver, TaskID: "t", AttemptID: "a", Thread: "thread", Session: "session", HandleID: "handle", Epoch: 3, FirstTurn: "delivered"}
	ok := ledgerOK[TaskReceipt](t)
	ok(l.Dispatch("dispatch", ledgerContract()))
	ok(l.StartAttempt("start", AttemptSpec{TaskID: w.TaskID, AttemptID: w.AttemptID, Machine: w.Machine, WorkerName: w.Name, Engine: w.Kind, Driver: w.Driver, HandleID: w.HandleID, Epoch: w.Epoch}))
	return l, w
}

func failurePage(t *testing.T, w Worker, seq uint64, kinds ...string) EngineEventPage {
	t.Helper()
	var p EngineEventPage
	for _, kind := range kinds {
		h := EventHeader{TurnRef: TurnRef{SessionRef: w.engineRef(), TurnID: "turn"}, Sequence: seq}
		var e EngineEvent
		switch kind {
		case "done":
			p.Done = true
			continue
		case "failed", "interrupted":
			e = TurnCompleted{EventHeader: h, Status: kind, Error: json.RawMessage(`{"message":"routing failed"}`), FinalText: "partial output"}
		case "request":
			e = InputRequest{EventHeader: h, InputDetails: InputDetails{NativeID: json.RawMessage("1"), Method: codexApproval, Params: json.RawMessage(`{"command":"read"}`)}, Phase: "requested"}
		default:
			e = Fault{EventHeader: h, Code: kind, Message: "process EOF"}
		}
		p.Records = append(p.Records, EngineRecord{Cursor: seq, Event: ledgerOK[[]byte](t)(MarshalEngineEvent(e))})
		seq++
	}
	return p
}

func checkFailureWake(t *testing.T, l *TaskLedger, w Worker, status, delivery string) {
	t.Helper()
	var n int
	var kind, state string
	if err := l.db.QueryRow(`SELECT count(*),coalesce(min(event_kind),''),coalesce(min(status),'') FROM task_outbox WHERE attempt_id=? AND event_kind IN ('attempt_failed','attempt_interrupted')`, w.AttemptID).Scan(&n, &kind, &state); err != nil {
		t.Fatal(err)
	}
	if status == "" {
		if n != 0 {
			t.Fatalf("unexpected failure wake: %d %s", n, kind)
		}
		return
	}
	a := ledgerOK[TaskAttempt](t)(l.GetAttempt(w.AttemptID))
	task := ledgerOK[Task](t)(l.GetTask(w.TaskID))
	if a.Status != status || a.EndedAt == 0 || task.ScheduleState != ScheduleTerminal || task.ReviewState != ReviewPending || n != 1 || kind != "attempt_"+status || state != delivery {
		t.Fatalf("attempt=%+v task=%+v wakes=%d %s %s", a, task, n, kind, state)
	}
}

func TestEngineTerminalDedup(t *testing.T) {
	for _, tc := range []struct {
		name            string
		events          []string
		status, message string
	}{
		{"failureAndEOF", []string{"failed", "failed", "transport_closed", "done"}, "failed", "routing failed"},
		{"faultBeforeFailure", []string{"transport_closed", "failed", "done"}, "failed", "routing failed"},
		{"interruption", []string{"interrupted", "done"}, "interrupted", "routing failed"},
		{"overflow", []string{"event_overflow"}, "failed", "process EOF"},
		{"transport", []string{"transport_closed"}, "failed", "process EOF"},
		{"eof", []string{"done"}, "failed", "engine exited without a result"},
		{"diagnostics", []string{"interrupt_failed", "event_encoding"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, w := failureWorker(t)
			p := failurePage(t, w, 1, tc.events...)
			for range 2 {
				if sum, err := l.consumeEnginePage(w, p, SessionSnapshot{}); err != nil || sum != "" {
					t.Fatal(sum, err)
				}
			}
			checkFailureWake(t, l, w, tc.status, "pending")
			if err := w.loadReports(l.db); err != nil || w.LastError != tc.message || w.LastReport != "" || w.FirstTurn != "delivered" {
				t.Fatal(w, err)
			}
			if tc.status == "" {
				ledgerAxes(t, l, ScheduleStarting, ReviewPending)
				return
			}
			ledgerOK[string](t)(l.consumeEnginePage(w, EngineEventPage{Done: true}, SessionSnapshot{}))
			checkFailureWake(t, l, w, tc.status, "pending")
		})
	}
}

func TestEngineFailureRollsBackRequestsAndCursor(t *testing.T) {
	l, w := failureWorker(t)
	ok := ledgerOK[string](t)
	ok(l.consumeEnginePage(w, failurePage(t, w, 1, "request"), SessionSnapshot{}))
	ledgerOK[TaskReceipt](t)(l.Report(ReportPayloadV1{TaskID: "t", AttemptID: "a", EventID: "progress", Seq: 1, Kind: "progress", Summary: "BLOCKED: need help"}))
	ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	exec := ledgerOK[sql.Result](t)
	exec(l.db.Exec(`CREATE TRIGGER reject_failure BEFORE INSERT ON task_outbox WHEN NEW.event_kind='attempt_failed'
 BEGIN SELECT RAISE(ABORT,'injected wake failure'); END`))
	p := failurePage(t, w, 2, "failed")
	if _, err := l.consumeEnginePage(w, p, SessionSnapshot{}); err == nil || !strings.Contains(err.Error(), "injected wake failure") {
		t.Fatal(err)
	}
	check := func(cursor, open, pending int) {
		t.Helper()
		var c, r, n int
		if err := l.db.QueryRow(`SELECT max(cursor),(SELECT count(*) FROM task_requests WHERE status='open'),
  (SELECT count(*) FROM task_outbox WHERE status='pending' AND event_kind IN ('request_opened','report_progress')) FROM engine_events`).Scan(&c, &r, &n); err != nil || c != cursor || open != r || pending != n {
			t.Fatal(c, r, n, err)
		}
	}
	check(1, 2, 2)
	ledgerAxes(t, l, ScheduleBlocked, ReviewPending)
	checkFailureWake(t, l, w, "", "")
	exec(l.db.Exec("DROP TRIGGER reject_failure"))
	ok(l.consumeEnginePage(w, p, SessionSnapshot{}))
	check(2, 0, 0)
	checkFailureWake(t, l, w, "failed", "pending")
}

func TestEngineLateFailureAfterResult(t *testing.T) {
	l, w := failureWorker(t)
	ledgerOK[TaskReceipt](t)(l.Report(ReportPayloadV1{TaskID: "t", AttemptID: "a", EventID: "final", Seq: 1, Kind: "result", Summary: "done"}))
	ledgerOK[string](t)(l.consumeEnginePage(w, failurePage(t, w, 1, "failed", "transport_closed", "done"), SessionSnapshot{}))
	ledgerAxes(t, l, ScheduleTerminal, ReviewSubmitted)
	checkFailureWake(t, l, w, "", "")
	if err := w.loadReports(l.db); err != nil || w.LastReport != "done" || w.LastError != "" {
		t.Fatal(w, err)
	}
}

func TestEngineFailureIdentity(t *testing.T) {
	l, w := failureWorker(t)
	stale := w
	stale.Epoch--
	if _, err := l.consumeEnginePage(stale, failurePage(t, stale, 1, "failed"), SessionSnapshot{}); !errors.Is(err, ErrTaskTransition) {
		t.Fatal(err)
	}
	if _, err := l.consumeEnginePage(w, failurePage(t, stale, 1, "failed"), SessionSnapshot{}); err == nil {
		t.Fatal("accepted a foreign epoch")
	}
	next := w
	next.AttemptID = "b"
	next.HandleID = "next"
	ledgerOK[TaskReceipt](t)(l.StartAttempt("second", AttemptSpec{TaskID: "t", AttemptID: "b", Machine: next.Machine, WorkerName: w.Name, Driver: w.Driver, HandleID: next.HandleID, Epoch: next.Epoch}))
	ledgerOK[string](t)(l.consumeEnginePage(w, failurePage(t, w, 1, "failed", "done"), SessionSnapshot{}))
	checkFailureWake(t, l, w, "", "")
	checkFailureWake(t, l, next, "", "")
	ledgerAxes(t, l, ScheduleStarting, ReviewPending)
	ledgerOK[string](t)(l.consumeEnginePage(next, failurePage(t, next, 1, "failed"), SessionSnapshot{}))
	checkFailureWake(t, l, next, "failed", "pending")
}

func TestEngineFailureDiagnostics(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"null", "engine turn failed"}, {`[]`, "engine turn failed"}, {`"rpc failed"`, "rpc failed"},
		{`{"message":"one\n\u001b two"}`, "one two"}, {`{"message":"Authorization: Bearer abc"}`, "Authorization: Bearer [***]"},
	} {
		p := turnIncident(&TurnCompleted{Status: "failed", Error: json.RawMessage(tc.raw)})
		if p.Message != tc.want {
			t.Fatalf("%s: got %q want %q", tc.raw, p.Message, tc.want)
		}
	}
}

func TestFieldLevelCredentialRedactionAndFailureTaxonomy(t *testing.T) {
	// 1. Real secrets must be redacted in-place to [***], keeping surrounding message readable
	secretCases := []struct {
		name     string
		input    string
		leaked   string
		keepText string
	}{
		{"bearer", "HTTP 401 Authorization: Bearer eyJhbGci_secret_val_999 failed", "eyJhbGci_secret_val_999", "HTTP 401 Authorization: Bearer [***] failed"},
		{"openai_sk", "upstream error with sk-proj-AbCdEf0123456789xyz rejected", "sk-proj-AbCdEf0123456789xyz", "upstream error with [***] rejected"},
		{"github_ghp", "git push failed using ghp_0123456789abcdef0123456789abcdef1234", "ghp_0123456789abcdef0123456789abcdef1234", "git push failed using [***]"},
		{"github_pat", "auth error github_pat_11ABCDEFG_0123456789abcdefghij on repo", "github_pat_11ABCDEFG_0123456789abcdefghij", "auth error [***] on repo"},
		{"jwt", "invalid jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U expired", "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "invalid jwt [***] expired"},
		{"kv_api_key", `request failed api_key=my_super_secret_key_12345 timeout`, "my_super_secret_key_12345", "request failed api_key=[***] timeout"},
		{"kv_access_token", `POST /oauth access_token=ya29.a0AfH6SM_secret_tok refresh_token=1//0gXYZ_refresh_tok`, "ya29.a0AfH6SM_secret_tok", "access_token=[***] refresh_token=[***]"},
		{"kv_token_assign", `callback url?token=secret_value_987654321 failed`, "secret_value_987654321", "token=[***] failed"},
	}
	for _, tc := range secretCases {
		got := engineDiagnostic(tc.input)
		if strings.Contains(got, tc.leaked) {
			t.Errorf("%s: leaked secret in %q", tc.name, got)
		}
		if !strings.Contains(got, tc.keepText) {
			t.Errorf("%s: got %q, want substring %q", tc.name, got, tc.keepText)
		}
	}

	// 2. Normal diagnostic text mentioning "token" / "rate limit" MUST be preserved
	preserved := []string{
		"context token limit exceeded (128000 tokens)",
		"OAuth token expired, please run /login",
		"rate limit exceeded, retry after 30s",
		"ACP stopReason: max_tokens",
	}
	for _, msg := range preserved {
		if got := engineDiagnostic(msg); got != msg {
			t.Errorf("normal diagnostic corrupted: got %q, want %q", got, msg)
		}
		var stderr engineStderr
		stderr.collect(strings.NewReader(msg + "\n"))
		if got := stderr.String(); got != msg {
			t.Errorf("stderr corrupted normal diagnostic: got %q, want %q", got, msg)
		}
	}

	// 3. Failure taxonomy classification & router wakeup message
	taxCases := []struct {
		code, msg, want string
	}{
		{"open_rejected", `model "gpt-9" is unavailable for codex`, FailureModelUnavailable},
		{"turn_failed", "OAuth token expired, please run /login", FailureAuthExpired},
		{"turn_failed", "HTTP 429 rate limit exceeded", FailureQuotaExceeded},
		{"turn_failed", "your input exceeds the context window (context token limit)", FailureContextOverflow},
		{"turn_failed", "ACP stopReason: max_tokens", FailureContextOverflow},
		{"transport_closed", "process EOF", FailureTransportLost},
		{"handle_lost", "missing handle", FailureTransportLost},
		{"turn_failed", "workspace routing discovery failed", FailureTurnError},
	}
	for _, tc := range taxCases {
		if got := classifyEngineFailure(tc.code, tc.msg); got != tc.want {
			t.Errorf("classifyEngineFailure(%q, %q) = %q, want %q", tc.code, tc.msg, got, tc.want)
		}
	}

	inc := turnIncident(&TurnCompleted{Status: "failed", Error: json.RawMessage(`{"message":"OAuth token expired, please run /login"}`)})
	if inc.Category != FailureAuthExpired {
		t.Fatalf("expected category %q, got %q", FailureAuthExpired, inc.Category)
	}
	wake := inc.routerMessage(TaskAttempt{AttemptSpec: AttemptSpec{WorkerName: "w1", Engine: "codex", Machine: "win", Driver: appDriver, TaskID: "t1", AttemptID: "a1"}})
	if !strings.Contains(wake, "Category: auth_expired") || !strings.Contains(wake, "OAuth token expired") {
		t.Fatalf("router wakeup missing category or preserved message:\n%s", wake)
	}
}

func TestEngineFailureToRouter(t *testing.T) {
	for _, tc := range []struct{ kind, mode, needle string }{
		{"codex", "completion-routing", "workspace routing discovery failed"},
		{"pi", "timeout", "UND_ERR_CONNECT_TIMEOUT"},
		{"agy", "limit", "ACP stopReason: max_tokens"},
		{"agy", "crash", "EOF"},
	} {
		t.Run(tc.kind+"-"+tc.mode, func(t *testing.T) {
			f := engineFixture(t, 32)
			dir := t.TempDir()
			driver := engineDriverName(tc.kind)
			f.machine.Home = dir
			f.machine.Agents = []string{tc.kind}
			f.machine.EngineCaps = []string{tc.kind + ":" + driver + ":v1"}
			f.node.engines.factories[driver] = func() EngineDriver {
				if tc.kind == "codex" {
					return mockDriver(tc.mode, dir)
				}
				return phaseBDriver(tc.kind, tc.mode, dir)
			}
			if tc.kind == "pi" {
				// Commit the real send on the node, lose its reply, then recover
				// the original ACK only after reading the failed turn.
				original := f.tunnel.handler
				drop := true
				f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
					if drop && r.URL.Path == enginePath+"send" {
						drop = false
						rec := httptest.NewRecorder()
						original.ServeHTTP(rec, r)
						if rec.Code != 200 {
							t.Errorf("send: %d", rec.Code)
						}
						http.Error(out, "lost ACK", 503)
						return
					}
					original.ServeHTTP(out, r)
				})
			}
			f.post(t, "spawn", map[string]string{"name": "runner", "kind": tc.kind, "machine": "win", "thread": "work", "cwd": dir, "task": "fixture"}, 202)
			w := waitEngine(t, f, "runner", func(w Worker) bool { return w.LastError != "" && (w.Ended || w.FirstTurn == "delivered") })
			if !strings.Contains(w.LastError, tc.needle) || (!w.Ended && w.Status != "error") || w.LastReport != "" {
				t.Fatal(w)
			}
			if tc.mode == "crash" && (!w.Ended || w.Status != "gone") {
				t.Fatal(w)
			}
			checkFailureWake(t, f.sp.ledger, w, "failed", "pending")
			if tc.kind == "pi" {
				var audit int
				if err := f.sp.db.QueryRow(`SELECT audit_only FROM task_events WHERE attempt_id=? AND kind='node_receipt' AND json_extract(payload_json,'$.phase')='deliver'`, w.AttemptID).Scan(&audit); err != nil || audit != 1 {
					t.Fatal(audit, err)
				}
			}
			if show := f.sp.showEngine(w); !strings.Contains(show, tc.needle) {
				t.Fatal(show)
			}
			assertEngineReport(t, f, w, "", 0)
			var wakes int
			for _, tr := range f.sp.st.Triggers {
				if tr.SourceAttemptID != w.AttemptID {
					continue
				}
				wakes++
				if tr.Source != "worker" || tr.Thread != w.Thread || tr.MemoryTask != w.TaskID || tr.Status != "queued" || tr.OutboxID != engineTerminalKey(w.AttemptID) || !contains(tr.Targets, routerName) || !strings.Contains(tr.Text, tc.needle) {
					t.Fatal(tr)
				}
				if tc.kind == "pi" && !strings.Contains(tr.Text, "tokens=0") {
					t.Fatal(tr.Text)
				}
			}
			if wakes != 1 {
				t.Fatal(wakes)
			}
			f.sp.tick(t.Context())
			f.sp.tick(t.Context())
			f.routerDriver.mu.Lock()
			sends := append([]string(nil), f.routerDriver.sentTexts...)
			f.routerDriver.mu.Unlock()
			if len(sends) != 1 || !strings.Contains(sends[0], tc.needle) {
				t.Fatal(sends)
			}
			checkFailureWake(t, f.sp.ledger, w, "failed", "delivered")
			if tc.kind == "codex" {
				f.post(t, "send", map[string]string{"to": "runner", "text": "try again"}, 202)
				next := waitEngine(t, f, "runner", func(cur Worker) bool { return cur.AttemptID != w.AttemptID && cur.LastReport != "" })
				if next.engineRef() != w.engineRef() || next.LastError != "" || next.Status != "idle" {
					t.Fatal(next)
				}
				assertEngineReport(t, f, next, "result from turn-2", 1)
			}
		})
	}
}

func TestEngineIntentionalStop(t *testing.T) {
	f := engineFixture(t, 32)
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "runner"}, 202)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.Status == "blocked" })
	f.post(t, "stop", map[string]any{"worker": w.Name, "force": true}, 200)
	checkFailureWake(t, f.sp.ledger, w, "", "")
	if a := ledgerOK[TaskAttempt](t)(f.sp.ledger.GetAttempt(w.AttemptID)); a.Status != "cancelled" {
		t.Fatal(a)
	}
	if got := f.sp.st.Workers[w.Name]; got.LastError != "" || !got.Stopped {
		t.Fatal(got)
	}
}

func TestEngineFailureRestart(t *testing.T) {
	f := engineFixture(t, 32)
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "runner"}, 202)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.Status == "blocked" })
	if err := f.sp.flush(); err != nil {
		t.Fatal(err)
	}
	// Simulate losing all in-memory updates after the ledger commit.
	ledgerOK[string](t)(f.sp.ledger.consumeEnginePage(w, failurePage(t, w, 100, "interrupted"), SessionSnapshot{}))
	for range 2 {
		sp := ledgerOK[*Super](t)(newSuper(f.hub, f.sp.dir))
		cur := sp.st.Workers[w.Name]
		if cur.LastError != "routing failed" || cur.Status != "error" || cur.ApprovalID != "" {
			t.Fatal(cur)
		}
		if err := sp.projectOutboxLocked(); err != nil {
			t.Fatal(err)
		}
		var wakes int
		for _, tr := range sp.st.Triggers {
			if tr.SourceAttemptID == w.AttemptID && tr.Status == "queued" {
				wakes++
				if !strings.Contains(tr.Text, "interrupted") || !contains(tr.Targets, routerName) {
					t.Fatal(tr)
				}
			}
		}
		if wakes != 1 {
			t.Fatal(wakes)
		}
		checkFailureWake(t, sp.ledger, w, "interrupted", "pending")
		if err := sp.flush(); err != nil {
			t.Fatal(err)
		}
		if err := sp.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEngineLostHandle(t *testing.T) {
	f := engineFixture(t, 32)
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "runner"}, 202)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.Status == "blocked" })
	missing := &engineHTTPError{404, "missing handle"}
	for _, err := range []error{missing, missing, context.DeadlineExceeded, missing, missing} {
		if got := f.sp.engineUnavailable(w, EngineEventPage{}, err); got != err {
			t.Fatal(got)
		}
		checkFailureWake(t, f.sp.ledger, w, "", "")
	}
	if err := f.sp.pollEngine(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := f.sp.engineUnavailable(w, EngineEventPage{}, missing); err != missing {
			t.Fatal(err)
		}
	}
	checkFailureWake(t, f.sp.ledger, w, "failed", "pending")
	if cur := f.sp.st.Workers[w.Name]; !cur.Ended || cur.LastError != "missing handle" {
		t.Fatal(cur)
	}
}

func TestEngineFailureDuringStopDrain(t *testing.T) {
	f := engineFixture(t, 32)
	dir := t.TempDir()
	f.node.engines.factories[appDriver] = func() EngineDriver { return mockDriver("completion-routing", dir) }
	f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "runner"}, 202)
	w := waitEngine(t, f, "runner", func(w Worker) bool { return w.FirstTurn == "delivered" })
	// Leave the error on the Node until the stop handler drains the session.
	waitEngineBoundary(t, f, w)
	f.post(t, "stop", map[string]any{"worker": w.Name}, 200)
	checkFailureWake(t, f.sp.ledger, w, "failed", "pending")
}

func waitEngineBoundary(t *testing.T, f *runtimeFixture, w Worker) {
	t.Helper()
	h, ok := f.node.engines.Lookup(w.Name)
	if !ok {
		t.Fatal("expected live handle")
	}
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		for _, r := range h.After(0, 0).Records {
			if e, err := UnmarshalEngineEvent(r.Event); err == nil {
				if _, ok := e.(*TurnCompleted); ok {
					return
				}
			}
		}
	}
	t.Fatal("missing terminal event")
}

func TestEngineFailureControlRejection(t *testing.T) {
	for _, op := range []string{"open", "send"} {
		t.Run(op, func(t *testing.T) {
			f := engineFixture(t, 32)
			original := f.tunnel.handler
			f.tunnel.handler = http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				if r.URL.Path == enginePath+op {
					writeJSON(out, 400, map[string]string{"error": "fixture rejected"})
					return
				}
				original.ServeHTTP(out, r)
			})
			status := 202
			if op == "open" {
				status = 502
			}
			f.post(t, "spawn", map[string]string{"machine": "win", "kind": "codex", "task": "fixture", "name": "runner"}, status)
			w := waitEngine(t, f, "runner", func(w Worker) bool { return w.LastError != "" })
			checkFailureWake(t, f.sp.ledger, w, "failed", "pending")
			if !strings.Contains(w.LastError, "fixture rejected") || w.Ended != (op == "open") {
				t.Fatal(w)
			}
			f.sp.tick(t.Context())
			f.sp.tick(t.Context())
			f.routerDriver.mu.Lock()
			sends := append([]string(nil), f.routerDriver.sentTexts...)
			f.routerDriver.mu.Unlock()
			if len(sends) != 1 || strings.Count(sends[0], "fixture rejected") != 1 {
				t.Fatal(sends)
			}
			checkFailureWake(t, f.sp.ledger, w, "failed", "delivered")
		})
	}
}

func TestEngineFailureOldTurnOnNewAttempt(t *testing.T) {
	l, w := failureWorker(t)
	ok := ledgerOK[string](t)
	ok(l.consumeEnginePage(w, failurePage(t, w, 1, "failed"), SessionSnapshot{}))
	next := w
	next.TaskID, next.AttemptID = "next", "b"
	contract := ledgerContract()
	contract.TaskID = next.TaskID
	ledgerOK[TaskReceipt](t)(l.Dispatch("next/dispatch", contract))
	ledgerOK[TaskReceipt](t)(l.StartAttempt("next/start", AttemptSpec{TaskID: next.TaskID, AttemptID: next.AttemptID, Machine: next.Machine, WorkerName: w.Name, Driver: w.Driver, HandleID: next.HandleID, Epoch: next.Epoch}))
	ok(l.consumeEnginePage(next, failurePage(t, next, 2, "failed"), SessionSnapshot{}))
	checkFailureWake(t, l, w, "failed", "pending")
	checkFailureWake(t, l, next, "", "")
	if a := ledgerOK[TaskAttempt](t)(l.GetAttempt("b")); a.EndedAt != 0 {
		t.Fatal(a)
	}
}

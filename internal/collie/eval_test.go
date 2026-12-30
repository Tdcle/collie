package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func getEval(t *testing.T, s *Server, query string) evalReport {
	t.Helper()
	s.resetEvalCache()
	rec := httptest.NewRecorder()
	s.superEval(rec, httptest.NewRequest("GET", "/api/super/eval"+query, nil))
	if rec.Code != 200 {
		t.Fatalf("eval %s: %d %s", query, rec.Code, rec.Body.String())
	}
	var r evalReport
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.GeneratedAt.IsZero() || len(r.Sections) != 4 || r.Anomalies == nil {
		t.Fatalf("bad schema: %+v", r)
	}
	return r
}

func assertMetric(t *testing.T, r evalReport, id, status string, value float64) Metric {
	t.Helper()
	for _, section := range r.Sections {
		for _, m := range section.Metrics {
			if m.ID != id {
				continue
			}
			if m.Status != status || (status == "nodata" && (m.Value != nil || m.SampleCount != 0)) ||
				(status != "nodata" && (m.Value == nil || *m.Value != value || m.SampleCount < 1)) {
				t.Fatalf("%s: %+v, want %s %v", id, m, status, value)
			}
			return m
		}
	}
	t.Fatalf("missing %s", id)
	return Metric{}
}

func evalTask(t *testing.T, l *TaskLedger, id string, at time.Time, latency time.Duration, launchState string) {
	t.Helper()
	ok := ledgerOK[TaskReceipt](t)
	d := ledgerContract()
	d.TaskID = id
	ok(l.Dispatch("dispatch/"+id, d))
	a := AttemptSpec{TaskID: id, AttemptID: id + "-a"}
	ok(l.StartAttempt("start/"+id, a))
	ack := NodeReceipt{TaskID: id, AttemptID: a.AttemptID, Phase: "start", AckState: launchState}
	ok(l.RecordNodeReceipt("launch/"+id, ack))
	if latency >= 0 {
		ack.Phase, ack.AckState = "deliver", "confirmed"
		ok(l.RecordNodeReceipt("deliver/"+id, ack))
	}
	exec := ledgerOK[sql.Result](t)
	exec(l.db.Exec("UPDATE tasks SET created_at=? WHERE task_id=?", at.UnixMilli(), id))
	exec(l.db.Exec("UPDATE task_receipts SET created_at=? WHERE scope_key=?", at.Add(latency).UnixMilli(), "deliver/"+id))
}

func TestEvalIdleAndHealthy(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	r := getEval(t, s, "")
	if r.Window != "24h" || r.OverallStatus != "idle" || len(r.Anomalies) != 0 {
		t.Fatal(r)
	}
	for _, section := range r.Sections {
		if !section.Active || section.Metrics == nil {
			t.Fatal(section)
		}
		for _, m := range section.Metrics {
			if m.ID != "sse_active" {
				assertMetric(t, r, m.ID, "nodata", 0)
			}
		}
	}
	assertMetric(t, r, "sse_active", "ok", 0)
	s.fleet.attach(&Machine{ID: "win", OS: "windows", Online: true})
	now := time.Now()
	sp.flushTimes.record(now, 3*time.Millisecond)
	evalTask(t, sp.ledger, "t", now.Add(-time.Minute), 500*time.Millisecond, "confirmed")
	noObservations := map[string]bool{
		"engine_truncations": true, "oldest_unconfirmed_s": true, "result_delivery_p95_s": true,
		"oldest_result_wait_s": true, "result_queue_p95_s": true, "result_total_p95_s": true,
		"delivery_engine_breakdown": true, "delivery_first_pass_pct": true,
		"delivery_avg_rework_rounds": true, "delivery_escalation_count": true,
		"overdue_requests": true, "duplicate_wakes": true,
	}
	r = getEval(t, s, "?window=all")
	if r.OverallStatus != "healthy" || len(r.Anomalies) != 0 {
		t.Fatal(r)
	}
	for _, section := range r.Sections {
		for _, m := range section.Metrics {
			if section.ID == "memory" || noObservations[m.ID] {
				assertMetric(t, r, m.ID, "nodata", 0)
				continue
			}
			if m.Label == "" || m.ID == "" || m.Hint == "" || m.Display == "" || m.Expected == "" || m.Status != "ok" || m.SampleCount < 1 || m.Value == nil {
				t.Fatal(m)
			}
		}
	}
	assertMetric(t, r, "dispatch_first_success", "ok", 100)
	assertMetric(t, r, "delivery_p95_s", "ok", 0.5)
	assertMetric(t, r, "win_online_pct", "ok", 100)
	assertMetric(t, r, "win_reconnects", "ok", 0)
	assertMetric(t, r, "sqlite_flush_p95_ms", "ok", 3)
}

func TestEvalWindowsAndAlerts(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	now := time.Now()
	at := now.Add(-time.Hour)
	for i := range 10 {
		d := time.Second
		if i == 9 {
			d = 25 * time.Second
		}
		evalTask(t, sp.ledger, fmt.Sprintf("task-%d", i), at, d, "confirmed")
	}
	evalTask(t, sp.ledger, "lost", at, -1, "unconfirmed")
	evalTask(t, sp.ledger, "older", now.Add(-25*time.Hour), 45*time.Second, "confirmed")
	evalTask(t, sp.ledger, "oldest", now.Add(-8*24*time.Hour), -1, "unconfirmed")
	ok := ledgerOK[TaskReceipt](t)
	q := ledgerRequest("q", "question", true)
	q.TaskID, q.AttemptID = "oldest", "oldest-a"
	ok(sp.ledger.OpenTaskRequest("card/q", q))
	exec := ledgerOK[sql.Result](t)
	exec(sp.db.Exec("UPDATE task_requests SET created_at=? WHERE request_id='q'", now.Add(-8*24*time.Hour).UnixMilli()))
	if err := sp.ledger.ackWake("card/q"); err != nil {
		t.Fatal(err)
	}
	if err := sp.ledger.ackWake("card/q"); err != nil {
		t.Fatal(err)
	}
	d := ledgerContract()
	d.TaskID = "lost"
	ok(sp.ledger.Dispatch("dispatch/lost", d)) // harmless replay
	d.Goal = "different"
	if _, err := sp.ledger.Dispatch("dispatch/lost", d); !errors.Is(err, ErrReceiptConflict) {
		t.Fatal(err)
	}

	sp.flushTimes.record(now.Add(-25*time.Hour), 100*time.Millisecond)
	sp.flushTimes.record(now, 20*time.Millisecond)
	win := &Machine{ID: "win", OS: "windows", Online: true}
	s.fleet.attach(win)
	s.fleet.detach(win.ID, win)
	win = &Machine{ID: "win", OS: "windows", Online: true}
	s.fleet.attach(win)
	r := getEval(t, s, "")
	if r.OverallStatus != "warn" {
		t.Fatal(r)
	}
	assertMetric(t, r, "dispatch_first_success", "warn", 1000.0/11)
	assertMetric(t, r, "unconfirmed_tasks", "warn", 2)
	assertMetric(t, r, "overdue_requests", "warn", 1)
	assertMetric(t, r, "duplicate_wakes", "warn", 1)
	assertMetric(t, r, "receipt_conflicts", "warn", 1)
	assertMetric(t, r, "delivery_p50_s", "ok", 1)
	assertMetric(t, r, "delivery_p95_s", "warn", 25)
	assertMetric(t, r, "win_connections", "ok", 2)
	assertMetric(t, r, "win_reconnects", "warn", 1)
	assertMetric(t, r, "sqlite_flush_p95_ms", "warn", 20)

	for _, tc := range []struct {
		window string
		count  int
	}{{"7d", 12}, {"all", 13}} {
		r = getEval(t, s, "?window="+tc.window)
		if r.Window != tc.window || r.OverallStatus != "crit" {
			t.Fatal(r)
		}
		assertMetric(t, r, "sqlite_flush_p95_ms", "crit", 100)
		assertMetric(t, r, "delivery_p95_s", "crit", 45)
		m := assertMetric(t, r, "dispatch_first_success", "warn", 1100.0/float64(tc.count))
		if m.SampleCount != tc.count {
			t.Fatal(m)
		}
	}
	seen := map[string]string{}
	for _, a := range r.Anomalies {
		if a.Title == "" || a.Detail == "" || a.CLIHint == "" || seen[a.ID] != "" {
			t.Fatal(a)
		}
		seen[a.ID] = a.Severity
		if a.ID == "overdue_requests" && (a.TaskID != "oldest" || !strings.Contains(a.CLIHint, a.TaskID)) {
			t.Fatal(a)
		}
	}
	for _, section := range r.Sections {
		for _, m := range section.Metrics {
			if m.Status == "warn" || m.Status == "crit" {
				if seen[m.ID] != m.Status {
					t.Fatal(m)
				}
			} else if seen[m.ID] != "" {
				t.Fatalf("spurious anomaly: %s", m.ID)
			}
		}
	}
	s.fleet.detach("win", win)
	assertMetric(t, getEval(t, s, ""), "win_online_pct", "crit", 0)
}

func TestEvalWindowsTunnelIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, os, home string }{
		{"short", "Win", ""},
		{"node handshake", "windows/amd64", ""},
		{"mixed case", " wInDoWs/arm64 ", ""},
		{"drive home", "", `C:\Users\wlc`},
		{"UNC home", "", `\\server\homes\wlc`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestServerEnv(t)
			s.fleet.attach(&Machine{ID: "mac", OS: "darwin/arm64", Home: "/Users/win", Online: true})
			win := &Machine{ID: "wlc", OS: tc.os, Home: tc.home, Online: true}
			s.fleet.attach(win)
			r := getEval(t, s, "?window=24h")
			assertMetric(t, r, "win_online_pct", "ok", 100)
			assertMetric(t, r, "win_connections", "ok", 1)
			assertMetric(t, r, "win_reconnects", "ok", 0)

			s.fleet.detach(win.ID, win)
			assertMetric(t, getEval(t, s, "?window=24h"), "win_online_pct", "crit", 0)
			s.fleet.attach(&Machine{ID: win.ID, OS: tc.os, Home: tc.home, Online: true})
			r = getEval(t, s, "?window=24h")
			assertMetric(t, r, "win_online_pct", "ok", 100)
			assertMetric(t, r, "win_connections", "ok", 2)
			assertMetric(t, r, "win_reconnects", "warn", 1)
		})
	}
}

func TestEvalRuntimeRetention(t *testing.T) {
	t.Parallel()
	var h flushHistory
	now := time.Now()
	for i := range 300 {
		h.record(now.Add(time.Duration(i)*time.Second), time.Duration(i)*time.Millisecond)
	}
	samples := h.snapshot(now.UnixMilli())
	if len(samples) != 256 || samples[0] != 44*time.Millisecond || samples[255] != 299*time.Millisecond {
		t.Fatal(samples)
	}
	var tunnels tunnelHistory
	tunnels.record(now.Add(-8*24*time.Hour), false)
	tunnels.record(now.Add(-30*time.Hour), true)
	tunnels.record(now, true)
	for _, tc := range []struct {
		window                  string
		connections, reconnects int
	}{{"24h", 1, 1}, {"7d", 2, 2}, {"all", 3, 2}} {
		since, err := evalSince(tc.window, now)
		if err != nil {
			t.Fatal(err)
		}
		if a, b := tunnels.counts(since); a != tc.connections || b != tc.reconnects {
			t.Fatalf("%s: %d/%d", tc.window, a, b)
		}
	}
}

func TestEvalReconciledAttemptAndClosedRequest(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	l := sp.ledger
	evalTask(t, l, "t", time.Now().Add(-time.Hour), -1, "unconfirmed")
	ok := ledgerOK[TaskReceipt](t)
	q := ledgerRequest("q", "approval", true)
	q.AttemptID = "t-a"
	ok(l.OpenTaskRequest("card/q", q))
	// A retry retires the first attempt and cancels its request. Its later
	// success must not count as a successful first dispatch or first delivery.
	ok(l.StartAttempt("retry", AttemptSpec{TaskID: "t", AttemptID: "b"}))
	ack := NodeReceipt{TaskID: "t", AttemptID: "b", Phase: "start", AckState: "confirmed"}
	ok(l.RecordNodeReceipt("start/b", ack))
	ack.Phase = "deliver"
	ok(l.RecordNodeReceipt("deliver/b", ack))
	exec := ledgerOK[sql.Result](t)
	exec(l.db.Exec("UPDATE task_requests SET created_at=1 WHERE request_id='q'"))
	d := ledgerContract()
	d.Goal = "conflicting"
	if _, err := l.Dispatch("dispatch/t", d); !errors.Is(err, ErrReceiptConflict) {
		t.Fatal(err)
	}
	exec(l.db.Exec("UPDATE task_events SET created_at=? WHERE kind='receipt_conflict'", time.Now().Add(-48*time.Hour).UnixMilli()))
	r := getEval(t, s, "")
	assertMetric(t, r, "dispatch_first_success", "crit", 0)
	assertMetric(t, r, "delivery_p95_s", "nodata", 0)
	assertMetric(t, r, "unconfirmed_tasks", "ok", 0)
	assertMetric(t, r, "overdue_requests", "nodata", 0)
	assertMetric(t, r, "receipt_conflicts", "ok", 0)
	assertMetric(t, getEval(t, s, "?window=7d"), "receipt_conflicts", "warn", 1)
}

func TestEvalPendingLaunchAndFlush(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	l := sp.ledger
	ok := ledgerOK[TaskReceipt](t)
	ok(l.Dispatch("dispatch/t", ledgerContract()))
	ok(l.StartAttempt("start/t", AttemptSpec{TaskID: "t", AttemptID: "a"}))
	assertMetric(t, getEval(t, s, ""), "dispatch_first_success", "nodata", 0)
	sp.mu.Lock()
	sp.markKVDirtyLocked("settings")
	sp.mu.Unlock()
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	if n := len(sp.flushTimes.snapshot(0)); n != 1 {
		t.Fatalf("got %d flush samples", n)
	}
	if err := sp.flush(); err != nil {
		t.Fatal(err)
	}
	if n := len(sp.flushTimes.snapshot(0)); n != 1 {
		t.Fatalf("idle flush recorded as a write: %d samples", n)
	}
	ok(l.TerminateTask("cancel/t", "t"))
	r := getEval(t, s, "")
	assertMetric(t, r, "dispatch_first_success", "nodata", 0)
	assertMetric(t, r, "active_cancellations", "ok", 1)
	assertMetric(t, r, "execution_failures", "ok", 0)
}

func TestEvalCLIAndLedgerRoutes(t *testing.T) {
	f := newRuntimeFixture(t)
	l := f.sp.ledger
	evalTask(t, l, "t+1", time.Now().Add(-time.Minute), time.Second, "confirmed")
	evalTask(t, l, "other", time.Now().Add(-time.Minute), time.Second, "confirmed")
	home := t.TempDir()
	t.Setenv("COLLIE_HOME", home)
	requests := make(chan string, 2)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer win-fixture" {
			t.Errorf("bad CLI request %s %s", r.Method, r.URL)
		}
		requests <- r.URL.RequestURI()
		f.api.ServeHTTP(w, r)
	}))
	defer ts.Close()
	cfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "win-fixture"})
	if err := os.WriteFile(filepath.Join(home, "node.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cliCommands["eval"]([]string{"--window", "7d"}); err != nil {
		t.Fatal(err)
	}
	if err := cliCommands["ledger"]([]string{"events", "--task", "t+1", "--limit", "1"}); err != nil {
		t.Fatal(err)
	}
	if a, b := <-requests, <-requests; a != "/api/super/eval?window=7d" || b != "/api/super/ledger/events?limit=1&task=t%2B1" {
		t.Fatal(a, b)
	}
	get := func(path, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/super/"+path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		f.api.ServeHTTP(rec, r)
		if rec.Code != status {
			t.Fatalf("%s = %d: %s", path, rec.Code, rec.Body.String())
		}
		return rec
	}
	for _, path := range []string{"eval", "ledger/events"} {
		get(path, "", 401)
		get(path, "wrong", 401)
	}
	for _, path := range []string{"eval?window=1h", "ledger/events?limit=zero", "ledger/events?limit=501", "ledger/events?limit=0"} {
		get(path, "fixture", 400)
	}
	listEvents := func(query string) []TaskEvent {
		var data struct{ Events []TaskEvent }
		body := get("ledger/events"+query, "fixture", 200).Body
		if err := json.NewDecoder(body).Decode(&data); err != nil || data.Events == nil {
			t.Fatal(err)
		}
		return data.Events
	}
	events := listEvents("?task=" + url.QueryEscape("t+1") + "&limit=1")
	if len(events) != 1 || events[0].TaskID != "t+1" || events[0].ScopeKey != "deliver/t+1" {
		t.Fatal(events)
	}
	if events := listEvents(""); len(events) != 8 || events[0].TaskID != "other" {
		t.Fatal(events)
	}
	if events := listEvents("?task=unknown"); len(events) != 0 {
		t.Fatal(events)
	}
}

func TestLedgerAcceptCLI(t *testing.T) {
	f := newRuntimeFixture(t)
	id := submitForReview(t, f)
	home := t.TempDir()
	t.Setenv("COLLIE_HOME", home)
	ts := httptest.NewServer(f.api)
	defer ts.Close()
	cfg, _ := json.Marshal(nodeConfig{Hub: ts.URL, Token: "fixture"})
	if err := os.WriteFile(filepath.Join(home, "node.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := cliLedger([]string{"accept", "--attempt-id", id, "--note", "verified both criteria", "task"}); err != nil {
			t.Fatal(err)
		}
	}
	task := ledgerOK[Task](t)(f.sp.ledger.GetTask("task"))
	if task.ReviewState != ReviewAccepted {
		t.Fatal(task)
	}
	var note string
	if err := f.sp.db.QueryRow("SELECT json_extract(payload_json,'$.note') FROM task_events WHERE kind='reviewed' AND attempt_id=?", id).Scan(&note); err != nil || note != "verified both criteria" {
		t.Fatal(note, err)
	}
	assertMetric(t, getEval(t, f.hub, ""), "delivery_first_pass_pct", "ok", 100)
}

func TestEvalMemorySectionAndChartsSkipProjectsDir(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	if err := os.MkdirAll(filepath.Join(sp.memDir(), "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sp.memDir(), "projects", "legacy"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "instructions.md"), []byte("# Standing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "notes", "a.md"), []byte("# Note A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "projects", "legacy", "conventions.md"), []byte(strings.Repeat("x", 9000)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range sp.memFiles(true) {
		if strings.HasPrefix(f.Name, "projects/") || strings.HasPrefix(f.Path, "memory/projects/") {
			t.Fatalf("memFiles leaked legacy project memory: %+v", f)
		}
	}
	if panelReadPath("memory/projects/legacy/conventions.md") {
		t.Fatal("panelReadPath should reject memory/projects/")
	}
	r := getEval(t, s, "")
	if r.Charts == nil {
		t.Fatalf("expected non-nil eval charts")
	}
	if r.Charts.Memory.UpfrontBytes <= 0 || r.Charts.Memory.TotalBytes >= 4096 {
		t.Fatalf("unexpected memory chart sizes: %+v", r.Charts.Memory)
	}
	sec := r.Sections[2]
	if sec.ID != "memory" || sec.Label != "记忆健康" {
		t.Fatalf("section[2] = %+v", sec)
	}
	want := []string{"memory_upfront_pct", "memory_handover_fail_pct", "memory_zombie_notes_pct"}
	if len(sec.Metrics) != len(want) {
		t.Fatalf("memory metrics = %+v, want %v", sec.Metrics, want)
	}
	for i, id := range want {
		if sec.Metrics[i].ID != id {
			t.Fatalf("memory metrics[%d] = %s, want %s", i, sec.Metrics[i].ID, id)
		}
	}
}

func TestSuperEvalCacheTTLAndSingleflight(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	s.evalReportTTL = 200 * time.Millisecond

	call := func(q string) evalReport {
		t.Helper()
		rec := httptest.NewRecorder()
		s.superEval(rec, httptest.NewRequest("GET", "/api/super/eval"+q, nil))
		if rec.Code != 200 {
			t.Fatalf("eval %s: %d %s", q, rec.Code, rec.Body.String())
		}
		var r evalReport
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	// 1. Per-window isolation and TTL cache hit.
	r1 := call("?window=24h")
	r2 := call("?window=24h")
	if !r1.GeneratedAt.Equal(r2.GeneratedAt) {
		t.Fatalf("expected TTL cache hit for 24h: %v vs %v", r1.GeneratedAt, r2.GeneratedAt)
	}
	r7 := call("?window=7d")
	if r7.Window != "7d" {
		t.Fatalf("expected 7d window, got %q", r7.Window)
	}
	// ?fresh=1 bypasses TTL cache.
	time.Sleep(5 * time.Millisecond)
	rFresh := call("?window=24h&fresh=1")
	if !rFresh.GeneratedAt.After(r1.GeneratedAt) {
		t.Fatalf("expected ?fresh=1 to recompute: %v vs %v", rFresh.GeneratedAt, r1.GeneratedAt)
	}

	// 2. Concurrent cold requests coalesce via singleflight.
	s.resetEvalCache()
	const workers = 6
	results := make([]evalReport, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = call("?window=all")
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 1; i < workers; i++ {
		if !results[i].GeneratedAt.Equal(results[0].GeneratedAt) {
			t.Fatalf("singleflight returned distinct reports: %v vs %v", results[0].GeneratedAt, results[i].GeneratedAt)
		}
	}
	_ = sp
}

func TestCachedStorageSizesNonBlockingColdMiss(t *testing.T) {
	t.Parallel()
	s, sp := newTestServerEnv(t)
	if _, err := sp.db.Exec(`INSERT INTO storage_samples(day, sizes) VALUES('2026-12-29', '{"engine_events":123456,"entries":789}')`); err != nil {
		t.Fatal(err)
	}
	// Prevent background dbstat from running so we prove cold miss reads storage_samples directly.
	s.evalCacheMu.Lock()
	s.evalStorage.refreshing = true
	s.evalCacheMu.Unlock()

	start := time.Now()
	sizes, _, ok := s.cachedStorageSizes(t.Context())
	if !ok || sizes["engine_events"] != 123456 || sizes["entries"] != 789 {
		t.Fatalf("cold miss sizes = %+v ok=%v, want storage_samples snapshot", sizes, ok)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("cold miss took %v, expected immediate storage_samples read", elapsed)
	}

	// /api/super/ledger/storage reuses the same non-blocking path.
	rec := httptest.NewRecorder()
	s.ledgerStorage(rec, httptest.NewRequest("GET", "/api/super/ledger/storage", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/ledger/storage = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		ObjectBytes map[string]int64 `json:"object_bytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ObjectBytes["engine_events"] != 123456 {
		t.Fatalf("ledgerStorage object_bytes = %+v, want sampled engine_events=123456", payload.ObjectBytes)
	}
	s.evalCacheMu.Lock()
	s.evalStorage.refreshing = false
	s.evalCacheMu.Unlock()
}

func Example_commandGroupHelp() {
	for _, cmd := range []string{"ledger"} {
		for _, flag := range []string{"-h", "--help"} {
			if err := cliCommands[cmd]([]string{flag}); err != nil {
				panic(err)
			}
		}
	}
	// Output:
	// usage: collie ledger pending [--project-id ID] | storage [--apply PREVIEW_DIGEST] | events [--task TASK_ID] [--limit N] | accept --attempt-id ATTEMPT [--revision N] [--authorize-review] [--note TEXT] [--passed ID=evidence] TASK | rework --attempt-id ATTEMPT [--passed ID] --failed ID=evidence TASK
	// usage: collie ledger pending [--project-id ID] | storage [--apply PREVIEW_DIGEST] | events [--task TASK_ID] [--limit N] | accept --attempt-id ATTEMPT [--revision N] [--authorize-review] [--note TEXT] [--passed ID=evidence] TASK | rework --attempt-id ATTEMPT [--passed ID] --failed ID=evidence TASK
}

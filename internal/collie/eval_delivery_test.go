package collie

import (
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func TestDeliveryMetricsReviewHistoryAndEngines(t *testing.T) {
	s, sp := newTestServerEnv(t)
	l := sp.ledger
	ok := ledgerOK[TaskReceipt](t)
	exec := ledgerOK[sql.Result](t)
	start := func(id, engine, original string) {
		d := ledgerContract()
		d.TaskID, d.ReviewOfTaskID = id, original
		ok(l.Dispatch("dispatch/"+id, d))
		ok(l.StartAttempt("start/"+id, AttemptSpec{TaskID: id, AttemptID: id, Engine: engine}))
	}
	review := func(id string, round int, outcome ReviewState) {
		key := fmt.Sprintf("%s/%d", id, round)
		ok(l.Report(ReportPayloadV1{TaskID: id, AttemptID: id, EventID: key, Seq: round, Kind: "result"}))
		check := ReportCheck{ID: "race", Outcome: "passed"}
		if outcome == ReviewRework {
			check.Outcome, check.Evidence = "failed", "test failed"
		}
		r := TaskReview{TaskID: id, AttemptID: id, Decision: outcome, Checks: []ReportCheck{check}}
		ok(l.Review("review/"+key, r))
		ok(l.Review("review/"+key, r))
	}
	start("first", "codex", "")
	review("first", 1, ReviewAccepted)
	start("redo", "antigravity", "")
	for i := 1; i <= 3; i++ {
		review("redo", i, ReviewRework)
	}
	review("redo", 4, ReviewAccepted)
	start("peer", "agy", "first")
	start("old", "codex", "")
	review("old", 1, ReviewRework)
	review("old", 2, ReviewAccepted)
	exec(sp.db.Exec("UPDATE task_events SET created_at=? WHERE scope_key='review/old/1'", time.Now().Add(-25*time.Hour).UnixMilli()))
	now := time.Now().UnixMilli()
	exec(sp.db.Exec("UPDATE task_attempts SET started_at=?,ended_at=? WHERE attempt_id IN ('first','old','redo')", now-2000, now))
	exec(sp.db.Exec("INSERT INTO memory_review_events VALUES('dream_archive',?),('dream_archive',?)", now, time.Now().Add(-25*time.Hour).UnixMilli()))
	r := getEval(t, s, "")
	for _, sec := range r.Sections {
		if !sec.Active {
			t.Fatal(sec)
		}
	}
	assertMetric(t, r, "delivery_first_pass_pct", "warn", 50)
	assertMetric(t, r, "delivery_avg_rework_rounds", "warn", 1.5)
	assertMetric(t, r, "delivery_escalation_count", "crit", 1)
	assertMetric(t, r, "delivery_review_isolation_count", "ok", 1)
	assertMetric(t, r, "dream_archive_count", "ok", 1)
	m := assertMetric(t, r, "delivery_engine_breakdown", "ok", 4)
	if len(m.Engines) != 2 {
		t.Fatal(m)
	}
	for i, e := range m.Engines {
		tasks := []int{2, 2}[i]
		if e.Tasks != tasks || e.Engine != []string{"codex", "agy"}[i] {
			t.Fatal(e)
		}
		if i == 0 {
			if e.SuccessPct == nil || *e.SuccessPct != 100 || e.Accepted != 2 || e.TotalSeconds != 4 {
				t.Fatal(e)
			}
		} else if e.SuccessPct == nil || *e.SuccessPct != 100 || e.Accepted != 1 || e.TotalSeconds != 2 {
			t.Fatal(e)
		}
	}
	all := getEval(t, s, "?window=all")
	assertMetric(t, all, "dream_archive_count", "ok", 2)
	assertMetric(t, all, "delivery_first_pass_pct", "warn", 100.0/3)
}

func TestDeliveryLatencyThresholds(t *testing.T) {
	s, sp := newTestServerEnv(t)
	at := time.Now().Add(-time.Hour)
	evalTask(t, sp.ledger, "cold", at, 0, "confirmed")
	for _, tc := range []struct {
		ms     int64
		status string
	}{{10000, "ok"}, {24999, "ok"}, {25000, "warn"}, {44999, "warn"}, {45000, "crit"}} {
		ledgerOK[sql.Result](t)(sp.db.Exec("UPDATE task_receipts SET created_at=? WHERE scope_key='deliver/cold'", at.UnixMilli()+tc.ms))
		r := getEval(t, s, "")
		for _, id := range []string{"delivery_p50_s", "delivery_p95_s"} {
			m := assertMetric(t, r, id, tc.status, float64(tc.ms)/1000)
			if m.Expected != "<25s" {
				t.Fatal(m)
			}
		}
	}
}

func TestEvalQuotaPctPrefersModelBucket(t *testing.T) {
	ag := AgentQuota{Kind: "agy", Status: "ok", Buckets: []QuotaBucket{
		{ID: "3p-weekly", Label: "Claude / GPT · weekly", RemainingPct: 0},
		{ID: "gemini-5h", Label: "Gemini · 5h", RemainingPct: 90},
		{ID: "gemini-weekly", Label: "Gemini · weekly", RemainingPct: 65},
	}}
	for model, want := range map[string]float64{"": 65, "gemini-3": 65, "claude": 0, "unknown": 0} {
		ag.Model = model
		if got := evalQuotaPct(ag); got == nil || *got != want {
			t.Errorf("model %q: got %v, want %v", model, got, want)
		}
	}
	if evalQuotaPct(AgentQuota{}) != nil {
		t.Fatal("empty quota should have no percentage")
	}
}

func TestProjectIntentDenominator(t *testing.T) {
	f := newRuntimeFixture(t)
	memoryCatalog(t, f)
	for _, tc := range []struct {
		cwd, home string
		intent    bool
	}{
		{"/root", "", false}, {"/", "", false}, {"~", "/root", false}, {"/home/alice", "", false}, {"C:/Users/Alice", "", false},
		{"D:/custom", "D:/custom", false}, {"C:/", "", false}, {"C:/repo", "", true}, {"/root/checkout", "", true},
		{"/tmp", "", false}, {"/tmp/clone", "", false}, {"/var/tmp/build", "", false}, {"/private/tmp/repo", "", false},
		{"~/.collie/router", "", false}, {"/root/.collie/router/check", "/root", false},
		{`C:\Users\Alice\AppData\Local\Temp\clone`, "", false}, {`D:\Temp\work`, "", false},
		{`C:\Users\Alice\.Collie\Router\check`, "", false}, {"/tmp-project", "", true},
		{"/srv/tmp/repo", "", true}, {"/root/.collie/router-tools", "", true},
	} {
		if got := explicitProjectPath(tc.cwd, tc.home); got != tc.intent {
			t.Errorf("%q home %q: %v", tc.cwd, tc.home, got)
		}
	}
	now := time.Now().UnixMilli()
	for i, test := range []struct{ cwd, project string }{
		{"/root", ""}, {"/srv/unregistered", ""}, {"C:/repo", "project"},
		{"/tmp/clone", ""}, {"/root/.collie/router", ""},
	} {
		id := fmt.Sprint(i)
		contract := ledgerContract()
		contract.TaskID, contract.ProjectID = id, test.project
		ledgerOK[TaskReceipt](t)(f.sp.ledger.Dispatch("dispatch/"+id, contract))
		ledgerOK[TaskReceipt](t)(f.sp.ledger.StartAttempt("start/"+id, AttemptSpec{TaskID: id, AttemptID: id, Cwd: test.cwd}))
		packet := "{\"Match\":\"miss\"}"
		if test.project != "" {
			packet = "{\"Match\":\"exact\"}"
		}
		ledgerOK[sql.Result](t)(f.sp.db.Exec(`INSERT INTO context_packets(packet_key,session_key,project_id,first_turn,packet,versions,delivered_at)
 VALUES(?,?,?,1,?,'{}',?)`, id, "worker/"+id, test.project, packet, now))
	}
	m := assertMetric(t, getEval(t, f.hub, ""), "memory_project_hit_pct", "crit", 50)
	if m.SampleCount != 2 {
		t.Fatal(m)
	}
	// Explicit router intent still counts when the registry has no such project.
	tr := &Trigger{ID: "unknown", MemoryProject: "not-registered"}
	d := ledgerOK[memoryDelivery](t)(f.sp.memoryDelivery(routerName, "pane", "session", []*Trigger{tr}, Worker{}, true, ""))
	p := ledgerOK[ContextPacket](t)(f.sp.prepareMemory(d))
	if !p.ProjectIntent || p.Match != "miss" {
		t.Fatal(p)
	}
	if err := f.sp.acknowledgeMemory(d.key, ""); err != nil {
		t.Fatal(err)
	}
	m = assertMetric(t, getEval(t, f.hub, ""), "memory_project_hit_pct", "crit", 100.0/3)
	if m.SampleCount != 3 {
		t.Fatal(m)
	}
}

func TestEvalOutcomeDenominatorsAndWakeReceipt(t *testing.T) {
	s, sp := newTestServerEnv(t)
	exec := ledgerOK[sql.Result](t)
	now := time.Now().Add(-time.Minute).UnixMilli()
	for _, status := range []string{"failed", "interrupted", "cancelled", "superseded", "completed"} {
		evalTask(t, sp.ledger, status, time.Now().Add(-time.Hour), time.Second, "confirmed")
		exec(sp.db.Exec("UPDATE task_attempts SET engine='agy',status=?,ended_at=? WHERE task_id=?", status, now, status))
	}
	exec(sp.db.Exec("UPDATE tasks SET review_state='submitted' WHERE task_id='completed'"))
	for i := 1; i <= 20; i++ {
		id := fmt.Sprint(i)
		exec(sp.db.Exec(`INSERT INTO task_outbox VALUES(?, 'completed','completed-a','','','report_result','{}','delivered',?,?)`, id, now, now+int64(i*1000)))
		exec(sp.db.Exec("INSERT INTO router_wake_receipts(outbox_id,outcome,router_wait_ms) VALUES(?,'delivered',0)", id))
	}
	sp.ledger.pages.Lock()
	sp.ledger.pages.committed, sp.ledger.pages.truncated = 5, 1
	sp.ledger.pages.Unlock()
	r := getEval(t, s, "")
	if r.StartedAt.IsZero() {
		t.Fatal("missing restart time")
	}
	for _, sec := range r.Sections {
		for _, m := range sec.Metrics {
			if m.Scope == "" || m.Denominator == "" || m.SampleCount == 0 && m.Display != "—" {
				t.Fatal(m)
			}
		}
	}
	assertMetric(t, r, "active_cancellations", "ok", 1)
	assertMetric(t, r, "execution_failures", "warn", 2)
	assertMetric(t, r, "awaiting_review", "ok", 1)
	assertMetric(t, r, "engine_truncations", "warn", 1)
	assertMetric(t, r, "result_delivery_p95_s", "ok", 19)
	assertMetric(t, r, "result_queue_p95_s", "nodata", 0)
	agy := assertMetric(t, r, "delivery_engine_breakdown", "ok", 5).Engines[1]
	if agy.Reviewed != 2 || agy.Accepted != 0 || agy.SuccessPct == nil || *agy.SuccessPct != 0 {
		t.Fatal(agy)
	}
}

func TestEvalResultDeliverySplit(t *testing.T) {
	s, sp := newTestServerEnv(t)
	exec := ledgerOK[sql.Result](t)
	evalTask(t, sp.ledger, "task", time.Now().Add(-time.Hour), time.Second, "confirmed")
	at := time.Now().Add(-time.Second).UnixMilli()
	add := func(id string, total int64, wait any) {
		exec(sp.db.Exec(`INSERT INTO task_outbox VALUES(?,'task','task-a','','','report_result','{}','delivered',?,?)`, id, at-total, at))
		exec(sp.db.Exec("INSERT INTO router_wake_receipts(outbox_id,outcome,router_wait_ms) VALUES(?,'delivered',?)", id, wait))
	}
	add("legacy", 300000, nil)
	r := getEval(t, s, "")
	assertMetric(t, r, "result_delivery_p95_s", "nodata", 0)
	assertMetric(t, r, "result_queue_p95_s", "nodata", 0)
	assertMetric(t, r, "result_total_p95_s", "ok", 300)
	if r.OverallStatus != "healthy" || r.Charts.Latency.ResultP50S != nil {
		t.Fatal(r.OverallStatus, r.Anomalies, r.Charts.Latency)
	}
	add("busy", 154600, 153000)
	add("idle", 2000, 0)
	exec(sp.db.Exec(`INSERT INTO task_outbox VALUES('no-receipt','task','task-a','','','report_result','{}','delivered',?,?)`, at-400000, at))
	r = getEval(t, s, "")
	system := assertMetric(t, r, "result_delivery_p95_s", "ok", 2)
	queue := assertMetric(t, r, "result_queue_p95_s", "ok", 153)
	total := assertMetric(t, r, "result_total_p95_s", "ok", 300)
	if system.SampleCount != 2 || queue.SampleCount != 1 || total.SampleCount != 3 || r.OverallStatus != "healthy" || len(r.Anomalies) != 0 {
		t.Fatal(system, queue, total, r.Anomalies)
	}
	lat := r.Charts.Latency
	var peak float64
	for _, b := range r.Charts.Trend {
		peak = max(peak, b.P95MS)
	}
	if *lat.ResultP50S != 1.6 || *lat.ResultP95S != 2 || *lat.ResultMaxS != 2 || peak != 2000 {
		t.Fatal(lat, peak)
	}
	add("slow-after-queue", 183000, 153000)
	assertMetric(t, getEval(t, s, ""), "result_delivery_p95_s", "warn", 30)
	add("stalled", 120000, 0)
	r = getEval(t, s, "")
	assertMetric(t, r, "result_delivery_p95_s", "crit", 120)
	if r.OverallStatus != "crit" || len(r.Anomalies) != 1 || r.Anomalies[0].TaskID != "task" {
		t.Fatal(r.OverallStatus, r.Anomalies)
	}
}

func TestResultWaitAcrossTurnsAndWakeRetry(t *testing.T) {
	s, sp := newTestServerEnv(t)
	evalTask(t, sp.ledger, "t", time.Now().Add(-time.Hour), time.Second, "confirmed")
	now := time.Now().UnixMilli()
	exec := ledgerOK[sql.Result](t)
	exec(sp.db.Exec(`INSERT INTO task_outbox VALUES('wake','t','t-a','','','report_result','{}','pending',?,0)`, now-180000))
	sp.routerBusy.observe(now-190000, true)
	sp.routerBusy.observe(now-80000, false)
	sp.routerBusy.observe(now-78000, true)
	sp.routerBusy.observe(now-70000, true)
	assertMetric(t, getEval(t, s, ""), "oldest_result_wait_s", "ok", 2)
	sp.routerBusy.observe(now-1000, false)
	list := []*Trigger{{OutboxID: "wake"}}
	for _, state := range []string{"unknown", "retry", "unknown"} {
		if err := sp.recordWake(list, state); err != nil {
			t.Fatal(err)
		}
	}
	var wait int64
	if err := sp.db.QueryRow("SELECT router_wait_ms FROM router_wake_receipts WHERE outbox_id='wake'").Scan(&wait); err != nil || wait != 177000 {
		t.Fatal(wait, err)
	}
	// A later turn cannot suppress alerts for an unknown receipt.
	sp.routerBusy.observe(now, true)
	r := evalReport{Sections: make([]evalSection, 1)}
	tx := ledgerOK[*sql.Tx](t)(sp.readDB().Begin())
	defer tx.Rollback()
	if err := r.pendingResults(t.Context(), tx, now+117000, sp.busySnapshot()); err != nil {
		t.Fatal(err)
	}
	assertMetric(t, r, "oldest_result_wait_s", "crit", 120)
}

func TestRouterBusyTimingForChatAndHandover(t *testing.T) {
	f := newRuntimeFixture(t)
	sp := f.sp
	if err := sp.sendRouterEngine(t.Context(), "chat", nil, false); err != nil {
		t.Fatal(err)
	}
	if sp.busySnapshot().start == 0 {
		t.Fatal("chat did not start queue timing")
	}
	f.routerDriver.clearActiveTurn()
	sp.pollRouterEngine(t.Context())
	if sp.busySnapshot().start != 0 {
		t.Fatal("idle snapshot did not stop queue timing")
	}
	sp.routerLaunchAt = time.Now().Add(-10 * time.Minute)
	sp.routerEngine.LastUsage = ctxUsage{Used: 90000, Window: 100000}
	sp.checkHandover(t.Context(), map[string]liveAgent{routerName: sp.routerEngine.liveView()}, false)
	if !sp.handingOver() || sp.busySnapshot().start == 0 {
		t.Fatal("handover did not start queue timing")
	}
	f.routerDriver.clearActiveTurn()
	sp.pollRouterEngine(t.Context())
	if sp.busySnapshot().start == 0 {
		t.Fatal("handover still holds the idle session")
	}
	sp.closeRouterEngine(t.Context(), true)
	if sp.busySnapshot().start != 0 {
		t.Fatal("closed session still counted as busy")
	}
}

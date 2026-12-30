package collie

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
)

var hubStartedAt = time.Now().UTC()

type Metric struct {
	Scope       string           `json:"scope"`
	Denominator string           `json:"denominator"`
	ID          string           `json:"id"`
	Label       string           `json:"label"`
	Value       *float64         `json:"value"`
	Display     string           `json:"display"`
	Expected    string           `json:"expected"`
	Status      string           `json:"status"`
	SampleCount int              `json:"sample_count"`
	Engines     []engineDelivery `json:"engines,omitempty"`
	Hint        string           `json:"hint"`
}

type evalSection struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Active  bool     `json:"active"`
	Metrics []Metric `json:"metrics"`
}

type evalAnomaly struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	TaskID   string `json:"task_id"`
	CLIHint  string `json:"cli_hint"`
}

type evalReport struct {
	StartedAt     time.Time     `json:"started_at"`
	Window        string        `json:"window"`
	GeneratedAt   time.Time     `json:"generated_at"`
	OverallStatus string        `json:"overall_status"`
	Sections      []evalSection `json:"sections"`
	Anomalies     []evalAnomaly `json:"anomalies"`
	Charts        *evalCharts   `json:"charts,omitempty"`
	Utility       memoryUtility `json:"utility"`
	results       []resultLatency // sorted system delays from the same ledger snapshot as the KPI
}

func evalSince(window string, now time.Time) (int64, error) {
	switch window {
	case "24h":
		return now.Add(-24 * time.Hour).UnixMilli(), nil
	case "7d":
		return now.Add(-7 * 24 * time.Hour).UnixMilli(), nil
	case "all":
		return 0, nil
	default:
		return 0, fmt.Errorf("window must be 24h, 7d or all")
	}
}

func metric(id, label, expected, hint string, value float64, display, status string, samples int) Metric {
	m := Metric{ID: id, Label: label, Expected: expected, Hint: hint, Status: status, SampleCount: samples, Value: &value, Display: display}
	if samples == 0 {
		m.Value, m.Display, m.Status = nil, "—", "nodata"
	}
	return m
}

func upperStatus(value, warn, crit float64) string {
	switch {
	case value >= crit:
		return "crit"
	case value >= warn:
		return "warn"
	default:
		return "ok"
	}
}

func percentMetric(id, label, hint string, good, total int) Metric {
	var p float64
	if total > 0 {
		p = 100 * float64(good) / float64(total)
	}
	status := "ok"
	if p < 80 {
		status = "crit"
	} else if p < 95 {
		status = "warn"
	}
	return metric(id, label, "≥95%", hint, p, fmt.Sprintf("%.1f%% (%d/%d)", p, good, total), status, total)
}

func countMetric(id, label, hint string, count, samples, crit int) Metric {
	return metric(id, label, "= 0", hint, float64(count), fmt.Sprint(count), upperStatus(float64(count), 1, float64(crit)), samples)
}

// Nearest-rank quantile, including for a single sample.
func rank(n int, p float64) int { return int(math.Ceil(p*float64(n))) - 1 }

func (r *evalReport) add(section int, m Metric, task string) {
	m.Scope, m.Denominator = metricBasis(m.ID, r.Window)
	s := &r.Sections[section]
	s.Metrics = append(s.Metrics, m)
	switch m.Status {
	case "ok":
		// Runtime gauges can be healthy even when the ledger is idle.
		if r.OverallStatus == "idle" && section == 0 {
			r.OverallStatus = "healthy"
		}
	case "warn", "crit":
		if r.OverallStatus != "crit" {
			r.OverallStatus = m.Status
		}
		cmd := "collie eval --window " + r.Window
		if section == 0 {
			cmd = "collie ledger events --limit 50"
			// Task IDs can be supplied by API clients. Only emit shell-safe literals.
			if task != "" && strings.Trim(task, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-.") == "" {
				cmd = "collie ledger events --task " + task
			}
		}
		r.Anomalies = append(r.Anomalies, evalAnomaly{m.ID, m.Status, m.Label, m.Display + "（预期 " + m.Expected + "）。" + m.Hint, task, cmd})
	}
}

const defaultEvalReportTTL = 8 * time.Second

type evalReportCacheEntry struct {
	at   time.Time
	data []byte
}

type evalFlight struct {
	done chan struct{}
	data []byte
	err  error
}

func (s *Server) evalTTL() time.Duration {
	if s != nil && s.evalReportTTL > 0 {
		return s.evalReportTTL
	}
	return defaultEvalReportTTL
}

func (s *Server) resetEvalCache() {
	if s == nil {
		return
	}
	s.evalCacheMu.Lock()
	s.evalReports = nil
	s.evalCacheMu.Unlock()
}

func (s *Server) computeEvalJSON(ctx context.Context, window string) ([]byte, error) {
	now := time.Now().UTC()
	since, err := evalSince(window, now)
	if err != nil {
		return nil, err
	}
	r := evalReport{StartedAt: hubStartedAt, Window: window, GeneratedAt: now, OverallStatus: "idle", Anomalies: []evalAnomaly{}, Sections: []evalSection{
		{"dispatch", "调度闭环健康", true, []Metric{}}, {"runtime", "底层运行水位", true, []Metric{}},
		{"memory", "记忆健康", true, []Metric{}}, {"delivery", "模型交付与效率", true, []Metric{}},
	}}
	var upfrontBytes int64
	if s.sup != nil && s.sup.dir != "" {
		upfrontBytes = s.sup.publicMemory().size()
	}
	if err := r.readLedger(ctx, s.sup.readDB(), since, s.sup.busySnapshot(), upfrontBytes); err != nil {
		return nil, err
	}
	s.addRuntime(&r, since)
	r.Charts = s.buildEvalCharts(ctx, &r, since)
	return json.Marshal(r)
}

func writeRawJSON(w http.ResponseWriter, code int, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(data)
}

func (s *Server) superEval(w http.ResponseWriter, req *http.Request) {
	window := req.URL.Query().Get("window")
	if !req.URL.Query().Has("window") {
		window = "24h"
	}
	if _, err := evalSince(window, time.Now().UTC()); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	fresh := req.URL.Query().Get("fresh") == "1"
	if fresh {
		data, err := s.computeEvalJSON(req.Context(), window)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		s.evalCacheMu.Lock()
		if s.evalReports == nil {
			s.evalReports = map[string]evalReportCacheEntry{}
		}
		s.evalReports[window] = evalReportCacheEntry{at: time.Now(), data: data}
		s.evalCacheMu.Unlock()
		writeRawJSON(w, 200, data)
		return
	}

	ttl := s.evalTTL()
	s.evalCacheMu.Lock()
	if ent, ok := s.evalReports[window]; ok && len(ent.data) > 0 && time.Since(ent.at) < ttl {
		s.evalCacheMu.Unlock()
		writeRawJSON(w, 200, ent.data)
		return
	}
	if fl := s.evalFlights[window]; fl != nil {
		s.evalCacheMu.Unlock()
		select {
		case <-fl.done:
			if fl.err != nil {
				writeJSON(w, 500, map[string]string{"error": fl.err.Error()})
				return
			}
			writeRawJSON(w, 200, fl.data)
		case <-req.Context().Done():
		}
		return
	}
	fl := &evalFlight{done: make(chan struct{})}
	if s.evalFlights == nil {
		s.evalFlights = map[string]*evalFlight{}
	}
	s.evalFlights[window] = fl
	s.evalCacheMu.Unlock()

	var (
		data     []byte
		err      error
		finished bool
	)
	defer func() {
		if !finished && err == nil {
			err = errors.New("eval failed")
		}
		fl.data, fl.err = data, err
		s.evalCacheMu.Lock()
		if s.evalFlights[window] == fl {
			delete(s.evalFlights, window)
		}
		if err == nil && len(data) > 0 {
			if s.evalReports == nil {
				s.evalReports = map[string]evalReportCacheEntry{}
			}
			s.evalReports[window] = evalReportCacheEntry{at: time.Now(), data: data}
		}
		s.evalCacheMu.Unlock()
		close(fl.done)
	}()

	computeCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, err = s.computeEvalJSON(computeCtx, window)
	finished = true
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, 200, data)
}

func (r *evalReport) readLedger(ctx context.Context, db *sql.DB, since int64, busy routerBusyClock, upfrontBytes int64) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n, err := r.dispatchMetrics(ctx, tx, since)
	if err != nil {
		return err
	}
	now := r.GeneratedAt.UnixMilli()
	// Backlog gauges reflect all outstanding work, even when it predates the window.
	for _, q := range []struct {
		id, label, hint, sql string
		args                 []any
	}{
		{"unconfirmed_tasks", "悬挂任务", "检查当前 attempt 的 start/deliver 回执与节点连接。",
			`SELECT count(*),count(*) FILTER (WHERE a.ack_state='unconfirmed'),
			coalesce(min(t.task_id) FILTER (WHERE a.ack_state='unconfirmed'),'') FROM tasks t JOIN task_attempts a ON a.attempt_id=t.latest_attempt_id
			WHERE t.schedule_state IN ('starting','running','blocked')`, nil},
		{"overdue_requests", "待处理超时请求", "检查已打开至少 30 分钟的请求及其处理人。",
			`SELECT count(*),count(*) FILTER (WHERE created_at<=?1),
			coalesce(min(task_id) FILTER (WHERE created_at<=?1),'') FROM task_requests WHERE status='open'`, []any{now - (30 * time.Minute).Milliseconds()}},
		{"receipt_conflicts", "幂等冲突", "检查 receipt_conflict 事件中复用的回执键。",
			`SELECT count(*),count(*) FILTER (WHERE kind='receipt_conflict'),
			coalesce(min(task_id) FILTER (WHERE kind='receipt_conflict'),'') FROM task_events WHERE created_at BETWEEN ? AND ?`, []any{since, now}},
	} {
		var samples, count int
		var task string
		if err := tx.QueryRowContext(ctx, q.sql, q.args...).Scan(&samples, &count, &task); err != nil {
			return err
		}
		r.add(0, countMetric(q.id, q.label, q.hint, count, samples, 3), task)
	}
	var duplicates, wakes int
	var task string
	err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(min(task_id),''),
	 (SELECT count(*) FROM task_outbox WHERE delivered_at BETWEEN ? AND ? AND status='delivered'
	 AND event_kind IN ('report_result','report_progress','request_opened','request_resolved'))
	 FROM task_events WHERE kind='duplicate_wake' AND created_at BETWEEN ? AND ?`, since, now, since, now).Scan(&duplicates, &task, &wakes)
	if err != nil {
		return err
	}
	r.add(0, countMetric("duplicate_wakes", "重复唤醒", "按 duplicate_wake 的 source_key 核对重复投递的 outbox 记录。", duplicates, wakes+duplicates, 3), task)
	if err := r.outcomeMetrics(ctx, tx, since, now, busy); err != nil {
		return err
	}
	if err := r.Utility.read(ctx, tx, since, now); err != nil {
		return err
	}
	r.memoryMetrics(upfrontBytes)
	if err := r.deliveryMetrics(ctx, tx, since, now, n); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *evalReport) dispatchMetrics(ctx context.Context, tx *sql.Tx, since int64) (int, error) {
	// The cohort is the dispatched task. A confirmed launch and a confirmed
	// first prompt are distinct facts. Old phase-less receipts represent launch.
	rows, err := tx.QueryContext(ctx, `SELECT t.task_id,t.created_at,(coalesce(a.ended_at,0)>0 OR t.schedule_state='terminal') AND coalesce(a.status,'') NOT IN ('cancelled','superseded'),
	 max(CASE WHEN coalesce(e.payload_json->>'phase','start')='start' AND e.payload_json->>'ack_state'='confirmed' AND r.scope_key IS NOT NULL THEN 1 ELSE 0 END),
	 max(CASE WHEN coalesce(e.payload_json->>'phase','start')='start' AND e.payload_json->>'ack_state'='unconfirmed' AND r.scope_key IS NOT NULL THEN 1 ELSE 0 END),
	 min(CASE WHEN e.payload_json->>'phase'='deliver' AND e.payload_json->>'ack_state'='confirmed' THEN r.created_at END)
	 FROM tasks t LEFT JOIN task_attempts a ON a.task_id=t.task_id AND a.seq=1
	 LEFT JOIN task_events e ON e.task_id=t.task_id AND e.attempt_id=a.attempt_id AND e.kind='node_receipt'
	 LEFT JOIN task_receipts r ON r.scope_key=e.scope_key AND r.kind='node_received'
	 WHERE t.created_at BETWEEN ? AND ? GROUP BY t.task_id`, since, r.GeneratedAt.UnixMilli())
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type delivery struct {
		ms   int64
		task string
	}
	var times []delivery
	var total, decided, good int
	var failed string
	for rows.Next() {
		var task string
		var start int64
		var ended, confirmed, uncertain bool
		var delivered sql.NullInt64
		if err := rows.Scan(&task, &start, &ended, &confirmed, &uncertain, &delivered); err != nil {
			return 0, err
		}
		total++
		if confirmed || uncertain || ended {
			decided++
			if confirmed && !uncertain {
				good++
			} else {
				failed = task
			}
		}
		if delivered.Valid && delivered.Int64 >= start {
			times = append(times, delivery{delivered.Int64 - start, task})
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	r.add(0, percentMetric("dispatch_first_success", "派发一次成功率", "按首次尝试启动回执或终态统计，未收到回执就取消或被替换的尝试除外。", good, decided), failed)
	sort.Slice(times, func(i, j int) bool { return times[i].ms < times[j].ms })
	for _, p := range []int{50, 95} {
		var d delivery
		if len(times) > 0 {
			d = times[rank(len(times), float64(p)/100)]
		}
		v := float64(d.ms) / 1000
		r.add(0, metric(fmt.Sprintf("delivery_p%d_s", p), fmt.Sprintf("首轮投递 P%d", p), "<25s", "从派发到首次 attempt 确认收到首轮提示，检查启动与投递回执之间的延迟。", v, fmt.Sprintf("%.3fs", v), upperStatus(v, 25, 45), len(times)), d.task)
	}
	return total, nil
}

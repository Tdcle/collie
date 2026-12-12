package collie

import (
	"context"
	"sort"
	"strings"
	"time"
)

type evalTrendBucket struct {
	Label     string  `json:"label"`
	Completed int     `json:"completed"`
	Failed    int     `json:"failed"`
	Cancelled int     `json:"cancelled"`
	Total     int     `json:"total"`
	P95MS     float64 `json:"p95_ms"`
}

type evalOutcomeCounts struct {
	Accepted      int `json:"accepted"`
	PendingReview int `json:"pending_review"`
	Failed        int `json:"failed"`
	Cancelled     int `json:"cancelled"`
	Running       int `json:"running"`
	Total         int `json:"total"`
}

type evalLatencySummary struct {
	DispatchP50S *float64 `json:"dispatch_p50_s,omitempty"`
	DispatchP95S *float64 `json:"dispatch_p95_s,omitempty"`
	ResultP50S   *float64 `json:"result_p50_s,omitempty"`
	ResultP95S   *float64 `json:"result_p95_s,omitempty"`
	ResultMaxS   *float64 `json:"result_max_s,omitempty"`
	SQLiteLastMS *float64 `json:"sqlite_last_ms,omitempty"`
	SQLiteP95MS  *float64 `json:"sqlite_p95_ms,omitempty"`
}

type evalNodeHealth struct {
	Name        string `json:"name"`
	OS          string `json:"os"`
	Local       bool   `json:"local"`
	Online      bool   `json:"online"`
	Connections int    `json:"connections"`
	Reconnects  int    `json:"reconnects"`
}

type evalStorageSummary struct {
	TotalBytes        int64   `json:"total_bytes"`
	WALBytes          int64   `json:"wal_bytes"`
	EngineEventsBytes int64   `json:"engine_events_bytes"`
	EntriesBytes      int64   `json:"entries_bytes"`
	TriggersBytes     int64   `json:"triggers_bytes"`
	OtherBytes        int64   `json:"other_bytes"`
	WaitCount         int64   `json:"wait_count"`
	BusyCount         int64   `json:"busy_count"`
	MaxTxMS           float64 `json:"max_tx_ms"`
}

type evalCharts struct {
	Trend     []evalTrendBucket  `json:"trend"`
	Outcomes  evalOutcomeCounts  `json:"outcomes"`
	Latency   evalLatencySummary `json:"latency"`
	Engines   []engineDelivery   `json:"engines"`
	Nodes     []evalNodeHealth   `json:"nodes"`
	Storage   evalStorageSummary `json:"storage"`
	SSEActive int64              `json:"sse_active"`
}

func (s *Server) buildEvalCharts(ctx context.Context, r *evalReport, since int64) *evalCharts {
	c := &evalCharts{
		Trend:   []evalTrendBucket{},
		Engines: []engineDelivery{},
		Nodes:   []evalNodeHealth{},
	}
	if s.activeSSE.Load() > 0 {
		c.SSEActive = s.activeSSE.Load()
	}

	// Pull already-computed metric values & engine breakdown from sections.
	metricVal := func(id string) *float64 {
		for _, sec := range r.Sections {
			for _, m := range sec.Metrics {
				if m.ID == id && m.Status != "nodata" && m.Value != nil {
					v := *m.Value
					return &v
				}
			}
		}
		return nil
	}
	c.Latency.DispatchP50S = metricVal("delivery_p50_s")
	c.Latency.DispatchP95S = metricVal("delivery_p95_s")
	c.Latency.ResultP95S = metricVal("result_delivery_p95_s")
	c.Latency.SQLiteLastMS = metricVal("sqlite_flush_last_ms")
	c.Latency.SQLiteP95MS = metricVal("sqlite_flush_p95_ms")
	for _, sec := range r.Sections {
		for _, m := range sec.Metrics {
			if m.ID == "delivery_engine_breakdown" && len(m.Engines) > 0 {
				c.Engines = m.Engines
			}
		}
	}

	// Build time buckets (12 x 2h for 24h; 7 x 1d for 7d/all) in local time.
	nowLocal := r.GeneratedAt.In(time.Local)
	var bucketStarts []time.Time
	var bucketDur time.Duration
	if r.Window == "24h" {
		bucketDur = 2 * time.Hour
		end := nowLocal.Truncate(bucketDur).Add(bucketDur)
		for i := 11; i >= 0; i-- {
			t := end.Add(-time.Duration(i+1) * bucketDur)
			bucketStarts = append(bucketStarts, t)
			c.Trend = append(c.Trend, evalTrendBucket{Label: t.Format("15:04")})
		}
	} else {
		bucketDur = 24 * time.Hour
		today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, time.Local)
		for i := 6; i >= 0; i-- {
			t := today.AddDate(0, 0, -i)
			bucketStarts = append(bucketStarts, t)
			c.Trend = append(c.Trend, evalTrendBucket{Label: t.Format("01-02")})
		}
	}
	bucketIndex := func(ms int64) int {
		if len(bucketStarts) == 0 || ms <= 0 {
			return -1
		}
		t := time.UnixMilli(ms).In(time.Local)
		idx := int(t.Sub(bucketStarts[0]) / bucketDur)
		if idx < 0 || idx >= len(bucketStarts) {
			return -1
		}
		return idx
	}

	if s.sup != nil && s.sup.db != nil {
		nowMS := r.GeneratedAt.UnixMilli()
		trendSince := bucketStarts[0].UnixMilli()
		// Outcomes & trend from tasks + latest attempt.
		if rows, err := s.sup.db.QueryContext(ctx, `SELECT t.created_at, t.schedule_state, t.review_state, coalesce(a.status,'')
			FROM tasks t LEFT JOIN task_attempts a ON a.attempt_id=t.latest_attempt_id
			WHERE t.created_at <= ?`, nowMS); err == nil {
			defer rows.Close()
			for rows.Next() {
				var created int64
				var sched, rev, astat string
				if err := rows.Scan(&created, &sched, &rev, &astat); err != nil {
					continue
				}
				if created >= since {
					c.Outcomes.Total++
					switch {
					case sched != "terminal":
						c.Outcomes.Running++
					case astat == "failed" || astat == "interrupted":
						c.Outcomes.Failed++
					case astat == "cancelled" || astat == "superseded":
						c.Outcomes.Cancelled++
					case rev == "accepted":
						c.Outcomes.Accepted++
					default:
						c.Outcomes.PendingReview++
					}
				}
				if created >= trendSince {
					if idx := bucketIndex(created); idx >= 0 {
						c.Trend[idx].Total++
						switch {
						case astat == "failed" || astat == "interrupted":
							c.Trend[idx].Failed++
						case astat == "cancelled" || astat == "superseded":
							c.Trend[idx].Cancelled++
						case sched == "terminal":
							c.Trend[idx].Completed++
						}
					}
				}
			}
		}

		// Result delivery latency P50/Max + per-bucket P95.
		if rows, err := s.sup.db.QueryContext(ctx, `SELECT delivered_at, delivered_at - created_at
			FROM task_outbox
			WHERE event_kind='report_result' AND status='delivered' AND delivered_at >= created_at AND delivered_at BETWEEN ? AND ?`, since, nowMS); err == nil {
			defer rows.Close()
			var allDT []int64
			bucketDT := make([][]int64, len(c.Trend))
			for rows.Next() {
				var delAt, dt int64
				if err := rows.Scan(&delAt, &dt); err != nil {
					continue
				}
				allDT = append(allDT, dt)
				if idx := bucketIndex(delAt); idx >= 0 {
					bucketDT[idx] = append(bucketDT[idx], dt)
				}
			}
			if len(allDT) > 0 {
				sort.Slice(allDT, func(i, j int) bool { return allDT[i] < allDT[j] })
				p50 := float64(allDT[rank(len(allDT), 0.50)]) / 1000.0
				maxS := float64(allDT[len(allDT)-1]) / 1000.0
				c.Latency.ResultP50S = &p50
				c.Latency.ResultMaxS = &maxS
			}
			for i, list := range bucketDT {
				if len(list) == 0 {
					continue
				}
				sort.Slice(list, func(a, b int) bool { return list[a] < list[b] })
				c.Trend[i].P95MS = float64(list[rank(len(list), 0.95)])
			}
		}

		// SQLite storage breakdown & pool stats (reusing B3 helpers).
		if sizes, wal, err := storageSizes(ctx, s.sup.db); err == nil {
			c.Storage.WALBytes = wal
			for k, v := range sizes {
				c.Storage.TotalBytes += v
				switch {
				case k == "engine_events" || strings.HasPrefix(k, "sqlite_autoindex_engine_events"):
					c.Storage.EngineEventsBytes += v
				case k == "entries" || strings.HasPrefix(k, "entries_") || strings.HasPrefix(k, "sqlite_autoindex_entries"):
					c.Storage.EntriesBytes += v
				case k == "triggers" || strings.HasPrefix(k, "triggers_") || strings.HasPrefix(k, "sqlite_autoindex_triggers"):
					c.Storage.TriggersBytes += v
				default:
					c.Storage.OtherBytes += v
				}
			}
		}
		ps := poolStats(s.sup.db)
		c.Storage.WaitCount = ps.WaitCount
		c.Storage.BusyCount = ps.Busy
		c.Storage.MaxTxMS = float64(ps.MaxTransactionNS) / float64(time.Millisecond)
	}

	// Nodes health list.
	c.Nodes = append(c.Nodes, evalNodeHealth{Name: "Hub", OS: "Linux", Local: true, Online: true})
	if s.herdr != nil {
		s.herdr.mu.RLock()
		conns, reconns := s.herdr.winConnections.counts(since)
		s.herdr.mu.RUnlock()
		for _, m := range s.allMachines() {
			if m.Local {
				continue
			}
			nh := evalNodeHealth{Name: m.Name, OS: m.OS, Local: false, Online: m.Online}
			if m.isWindows() {
				nh.Connections = conns
				nh.Reconnects = reconns
			}
			c.Nodes = append(c.Nodes, nh)
		}
	}
	return c
}

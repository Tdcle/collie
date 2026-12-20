package collie

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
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

type evalDreamDay struct {
	Label string `json:"label"`
	Ran   bool   `json:"ran"`
	At    string `json:"at,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
}

type evalMemoryChart struct {
	UpfrontBytes      int64          `json:"upfront_bytes"`
	UpfrontBudget     int64          `json:"upfront_budget"`
	TotalBytes        int64          `json:"total_bytes"`
	NotesCount        int            `json:"notes_count"`
	OpenTasks         int            `json:"open_tasks"`
	DoneTasks         int            `json:"done_tasks"`
	BudgetP95Pct      *float64       `json:"budget_p95_pct,omitempty"`
	ProjectHitPct     *float64       `json:"project_hit_pct,omitempty"`
	CrossProjectLeaks int            `json:"cross_project_leaks"`
	PendingProposals  int            `json:"pending_proposals"`
	OverdueProposals  int            `json:"overdue_proposals"`
	ConflictReverts   int            `json:"conflict_reverts"`
	DreamArchiveCount int            `json:"dream_archive_count"`
	DreamDays         []evalDreamDay `json:"dream_days"`
}

type evalQuotaItem struct {
	Machine string   `json:"machine"`
	Engine  string   `json:"engine"`
	Pct     *float64 `json:"pct,omitempty"`
	Status  string   `json:"status"` // ok | warn | crit | unknown
	Label   string   `json:"label"`
	Detail  string   `json:"detail,omitempty"`
}

type evalBrainChart struct {
	Kind           string          `json:"kind"`
	Machine        string          `json:"machine"`
	Model          string          `json:"model"`
	Effort         string          `json:"effort"`
	QueuedTriggers int             `json:"queued_triggers"`
	PendingOutbox  int             `json:"pending_outbox"`
	DreamAt        string          `json:"dream_at"`
	Quotas         []evalQuotaItem `json:"quotas"`
}

type evalAutomationChart struct {
	TimersEnabled int    `json:"timers_enabled"`
	TimersTotal   int    `json:"timers_total"`
	NextTimerAt   string `json:"next_timer_at,omitempty"`
	NextTimerSpec string `json:"next_timer_spec,omitempty"`
	PoliciesCount int    `json:"policies_count"`
	SkillsCount   int    `json:"skills_count"`
	SyncConflicts int    `json:"sync_conflicts"`
}

type evalInfraChart struct {
	ProxyAddr    string   `json:"proxy_addr,omitempty"`
	ProxyUp      bool     `json:"proxy_up"`
	CertDaysLeft *float64 `json:"cert_days_left,omitempty"`
	CertNotAfter string   `json:"cert_not_after,omitempty"`
}

type evalInfraCache struct {
	at         time.Time
	refreshing bool
	val        evalInfraChart
}

type evalStorageCache struct {
	at         time.Time
	refreshing bool
	sizes      map[string]int64
	wal        int64
}

type evalCharts struct {
	Trend      []evalTrendBucket   `json:"trend"`
	Outcomes   evalOutcomeCounts   `json:"outcomes"`
	Latency    evalLatencySummary  `json:"latency"`
	Engines    []engineDelivery    `json:"engines"`
	Nodes      []evalNodeHealth    `json:"nodes"`
	Storage    evalStorageSummary  `json:"storage"`
	Memory     evalMemoryChart     `json:"memory"`
	Brain      evalBrainChart      `json:"brain"`
	Automation evalAutomationChart `json:"automation"`
	Infra      evalInfraChart      `json:"infra"`
	SSEActive  int64               `json:"sse_active"`
}

func (s *Server) buildEvalCharts(ctx context.Context, r *evalReport, since int64) *evalCharts {
	c := &evalCharts{
		Trend:   []evalTrendBucket{},
		Engines: []engineDelivery{},
		Nodes:   []evalNodeHealth{},
		Memory:  evalMemoryChart{UpfrontBudget: 6144, DreamDays: []evalDreamDay{}},
		Brain:   evalBrainChart{Quotas: []evalQuotaItem{}},
	}
	if s.activeSSE.Load() > 0 {
		c.SSEActive = s.activeSSE.Load()
	}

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
	c.Memory.BudgetP95Pct = metricVal("memory_budget_p95_pct")
	c.Memory.ProjectHitPct = metricVal("memory_project_hit_pct")
	if v := metricVal("memory_cross_project_leaks"); v != nil {
		c.Memory.CrossProjectLeaks = int(*v)
	}
	if v := metricVal("memory_conflict_reverts"); v != nil {
		c.Memory.ConflictReverts = int(*v)
	}
	if v := metricVal("dream_archive_count"); v != nil {
		c.Memory.DreamArchiveCount = int(*v)
	}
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

	if s.sup != nil && s.sup.readDB() != nil {
		roDB := s.sup.readDB()
		nowMS := r.GeneratedAt.UnixMilli()
		trendSince := bucketStarts[0].UnixMilli()
		if rows, err := roDB.QueryContext(ctx, `SELECT t.created_at, t.schedule_state, t.review_state, coalesce(a.status,'')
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

		if rows, err := roDB.QueryContext(ctx, `SELECT delivered_at, delivered_at - created_at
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

		// Pending & overdue (>7d) memory proposals + pending outbox count.
		overdueCut := nowMS - (7 * 24 * time.Hour).Milliseconds()
		_ = roDB.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE pc.observed_at <= ?)
			FROM project_memory_proposals p LEFT JOIN proposal_clock pc ON pc.proposal_id = p.proposal_id
			WHERE p.status='pending'`, overdueCut).Scan(&c.Memory.PendingProposals, &c.Memory.OverdueProposals)
		_ = roDB.QueryRowContext(ctx, `SELECT count(*) FROM task_outbox WHERE status='pending'`).Scan(&c.Brain.PendingOutbox)

		if sizes, wal, ok := s.cachedStorageSizes(ctx); ok {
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

	// Memory files, Dreams 7-day streak, Skills & Sync conflicts on Hub router dir.
	if s.sup != nil && s.sup.dir != "" {
		routerDir := filepath.Join(s.sup.dir, "router")
		if _, err := os.Stat(filepath.Join(routerDir, "memory")); err != nil {
			routerDir = s.sup.dir
		}
		memDir := filepath.Join(routerDir, "memory")
		fileSize := func(p string) int64 {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return st.Size()
			}
			return 0
		}
		c.Memory.UpfrontBytes += fileSize(filepath.Join(memDir, "instructions.md"))
		c.Memory.UpfrontBytes += fileSize(filepath.Join(memDir, "notes", "index.md"))
		if ents, err := os.ReadDir(filepath.Join(memDir, "tasks")); err == nil {
			for _, e := range ents {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
					continue
				}
				c.Memory.OpenTasks++
				c.Memory.UpfrontBytes += fileSize(filepath.Join(memDir, "tasks", e.Name()))
			}
		}
		if ents, err := os.ReadDir(filepath.Join(memDir, "tasks", "done")); err == nil {
			for _, e := range ents {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
					c.Memory.DoneTasks++
				}
			}
		}
		if ents, err := os.ReadDir(filepath.Join(memDir, "notes")); err == nil {
			for _, e := range ents {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") && e.Name() != "index.md" {
					c.Memory.NotesCount++
				}
			}
		}
		_ = filepath.WalkDir(memDir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.Contains(d.Name(), ".conflict-") {
				c.Automation.SyncConflicts++
			}
			if info, e := d.Info(); e == nil {
				c.Memory.TotalBytes += info.Size()
			}
			return nil
		})
		if ents, err := os.ReadDir(filepath.Join(routerDir, "skills")); err == nil {
			for _, e := range ents {
				if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
					c.Automation.SkillsCount++
				}
			}
		}
		// 7-day Dream streak from <routerDir>/dreams/YYYY-MM-DD-*.md
		dreamByDay := map[string]evalDreamDay{}
		if ents, err := os.ReadDir(filepath.Join(routerDir, "dreams")); err == nil {
			for _, e := range ents {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || len(e.Name()) < 10 {
					continue
				}
				day := e.Name()[:10]
				var sz int64
				var at string
				if info, e2 := e.Info(); e2 == nil {
					sz = info.Size()
					at = info.ModTime().In(time.Local).Format("15:04")
				}
				dreamByDay[day] = evalDreamDay{Ran: true, At: at, Bytes: sz}
			}
		}
		today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, time.Local)
		for i := 6; i >= 0; i-- {
			d := today.AddDate(0, 0, -i)
			key := d.Format("2006-01-02")
			dd := dreamByDay[key]
			dd.Label = d.Format("01-02")
			c.Memory.DreamDays = append(c.Memory.DreamDays, dd)
		}
	}

	// Brain settings, queued triggers, timers & policies (under lock).
	if s.sup != nil {
		s.sup.mu.Lock()
		st := s.sup.st
		if st != nil {
			c.Brain.Kind = st.Settings.RouterKind
			if c.Brain.Kind == "" {
				c.Brain.Kind = "antigravity"
			}
			c.Brain.Machine = st.Settings.RouterMachine
			if c.Brain.Machine == "" {
				c.Brain.Machine = "Hub"
			}
			c.Brain.Model = st.Settings.RouterModel
			c.Brain.Effort = st.Settings.RouterEffort
			c.Brain.DreamAt = st.Settings.DreamAt
			if c.Brain.DreamAt == "" {
				c.Brain.DreamAt = "04:00"
			}
			for _, t := range st.Triggers {
				if t != nil && t.Status == "queued" {
					c.Brain.QueuedTriggers++
				}
			}
			c.Automation.PoliciesCount = len(st.Policies)
			var soonest time.Time
			for _, tm := range st.Timers {
				if tm == nil {
					continue
				}
				c.Automation.TimersTotal++
				if tm.Enabled {
					c.Automation.TimersEnabled++
					if !tm.NextRun.IsZero() && (soonest.IsZero() || tm.NextRun.Before(soonest)) {
						soonest = tm.NextRun
						c.Automation.NextTimerSpec = tm.Spec
						c.Automation.NextTimerAt = tm.NextRun.In(time.Local).Format("01-02 15:04")
					}
				}
			}
		}
		s.sup.mu.Unlock()
	}

	// Cached cluster quotas & auth status (non-blocking; refreshes asynchronously when stale).
	if s.fleet != nil {
		mqs, _ := s.cachedClusterQuotas()
		for _, mq := range mqs {
			mName := mq.Name
			if mName == "" {
				if mq.ID == "" {
					mName = "Hub"
				} else {
					mName = mq.ID
				}
			}
			for _, ag := range mq.Agents {
				item := evalQuotaItem{Machine: mName, Engine: ag.Kind, Status: "unknown", Label: "未知", Detail: ag.Note}
				switch ag.Status {
				case "ok":
					if pct := evalQuotaPct(ag); pct != nil {
						item.Pct = pct
						item.Label = fmtPct(*pct)
						if *pct <= 10 {
							item.Status = "crit"
						} else if *pct <= 25 {
							item.Status = "warn"
						} else {
							item.Status = "ok"
						}
					} else {
						item.Status = "ok"
						item.Label = "可用"
					}
				case "balance":
					item.Label = ag.Balance
					if item.Label == "" {
						item.Label = "余额"
					}
					if ag.BalanceOK != nil && !*ag.BalanceOK {
						item.Status = "crit"
					} else {
						item.Status = "ok"
					}
				case "exhausted":
					z := 0.0
					item.Pct = &z
					item.Status = "crit"
					item.Label = "已耗尽"
				case "unauthed":
					item.Status = "crit"
					item.Label = "需重登"
				case "api_key":
					item.Status = "ok"
					item.Label = "API Key"
				case "error", "offline_app":
					item.Status = "warn"
					item.Label = "离线/异常"
				}
				c.Brain.Quotas = append(c.Brain.Quotas, item)
			}
		}
	}

	// Nodes health list.
	c.Nodes = append(c.Nodes, evalNodeHealth{Name: "Hub", OS: "Linux", Local: true, Online: true})
	if s.fleet != nil {
		s.fleet.mu.RLock()
		conns, reconns := s.fleet.winConnections.counts(since)
		s.fleet.mu.RUnlock()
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

	// Cached local infra checks (proxy 127.0.0.1:18793 + local HTTPS cert if listening on :443).
	c.Infra = s.cachedEvalInfra()
	return c
}

func evalQuotaPct(ag AgentQuota) *float64 {
	model := ag.Model
	if ag.Kind == "agy" && model == "" {
		model = "gemini"
	}
	if b := quotaSummaryBucket(ag, model); b != nil {
		return &b.RemainingPct
	}
	var lowest *float64
	for i := range ag.Buckets {
		if pct := &ag.Buckets[i].RemainingPct; lowest == nil || *pct < *lowest {
			lowest = pct
		}
	}
	return lowest
}

func (s *Server) cachedStorageSizes(ctx context.Context) (map[string]int64, int64, bool) {
	if s == nil || s.sup == nil || s.sup.db == nil {
		return nil, 0, false
	}
	s.evalCacheMu.Lock()
	has := !s.evalStorage.at.IsZero()
	fresh := has && time.Since(s.evalStorage.at) < 60*time.Second
	if has {
		sizes := make(map[string]int64, len(s.evalStorage.sizes))
		for k, v := range s.evalStorage.sizes {
			sizes[k] = v
		}
		wal := s.evalStorage.wal
		trigger := !fresh && !s.evalStorage.refreshing
		if trigger {
			s.evalStorage.refreshing = true
		}
		s.evalCacheMu.Unlock()
		if trigger {
			go func() {
				defer func() {
					s.evalCacheMu.Lock()
					s.evalStorage.refreshing = false
					s.evalCacheMu.Unlock()
				}()
				bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if sz, w, err := storageSizes(bgCtx, s.sup.readDB()); err == nil {
					s.evalCacheMu.Lock()
					s.evalStorage.sizes = sz
					s.evalStorage.wal = w
					s.evalStorage.at = time.Now()
					s.evalCacheMu.Unlock()
				}
			}()
		}
		return sizes, wal, true
	}
	s.evalCacheMu.Unlock()

	sizes, wal, err := storageSizes(ctx, s.sup.readDB())
	if err != nil {
		return nil, 0, false
	}
	s.evalCacheMu.Lock()
	s.evalStorage.sizes = sizes
	s.evalStorage.wal = wal
	s.evalStorage.at = time.Now()
	s.evalCacheMu.Unlock()
	return sizes, wal, true
}

func probeEvalInfra() evalInfraChart {
	inf := evalInfraChart{ProxyAddr: "127.0.0.1:18793"}
	if conn, err := net.DialTimeout("tcp", inf.ProxyAddr, 120*time.Millisecond); err == nil {
		inf.ProxyUp = true
		_ = conn.Close()
	}
	d := &net.Dialer{Timeout: 180 * time.Millisecond}
	if tc, err := tls.DialWithDialer(d, "tcp", "127.0.0.1:443", &tls.Config{InsecureSkipVerify: true}); err == nil {
		if st := tc.ConnectionState(); len(st.PeerCertificates) > 0 {
			notAfter := st.PeerCertificates[0].NotAfter
			days := time.Until(notAfter).Hours() / 24.0
			inf.CertDaysLeft = &days
			inf.CertNotAfter = notAfter.In(time.Local).Format("01-02 15:04")
		}
		_ = tc.Close()
	}
	return inf
}

func (s *Server) cachedEvalInfra() evalInfraChart {
	if s == nil {
		return probeEvalInfra()
	}
	s.evalCacheMu.Lock()
	has := !s.evalInfra.at.IsZero()
	fresh := has && time.Since(s.evalInfra.at) < 60*time.Second
	if has {
		val := s.evalInfra.val
		trigger := !fresh && !s.evalInfra.refreshing
		if trigger {
			s.evalInfra.refreshing = true
		}
		s.evalCacheMu.Unlock()
		if trigger {
			go func() {
				defer func() {
					s.evalCacheMu.Lock()
					s.evalInfra.refreshing = false
					s.evalCacheMu.Unlock()
				}()
				v := probeEvalInfra()
				s.evalCacheMu.Lock()
				s.evalInfra.val = v
				s.evalInfra.at = time.Now()
				s.evalCacheMu.Unlock()
			}()
		}
		return val
	}
	s.evalCacheMu.Unlock()

	v := probeEvalInfra()
	s.evalCacheMu.Lock()
	s.evalInfra.val = v
	s.evalInfra.at = time.Now()
	s.evalCacheMu.Unlock()
	return v
}

func fmtPct(p float64) string {
	if p == float64(int(p)) {
		return strings.TrimSpace(strings.TrimSuffix(time.Duration(0).String(), "0s")) + string(rune('0'+0))[:0] + intToStr(int(p)) + "%"
	}
	return floatToStr1(p) + "%"
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func floatToStr1(v float64) string {
	x := int(v*10 + 0.5)
	return intToStr(x/10) + "." + intToStr(x%10)
}

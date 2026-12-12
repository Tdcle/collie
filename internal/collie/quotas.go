package collie

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QuotaBucket represents a single metered model or rate-limit window bar.
type QuotaBucket struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	Model        string  `json:"model,omitempty"`
	RemainingPct float64 `json:"remaining_pct"`
	UsedPct      float64 `json:"used_pct"`
	WindowMins   int     `json:"window_mins,omitempty"`
	ResetsAt     string  `json:"resets_at,omitempty"`
	Note         string  `json:"note,omitempty"`
}

// AgentQuota represents remaining usage/quota for one agent CLI/App on one computer.
type AgentQuota struct {
	Scope        *driverScope  `json:"scope,omitempty"`
	Kind         string        `json:"kind"`
	Status       string        `json:"status"` // "ok" | "balance" | "exhausted" | "api_key" | "unauthed" | "offline_app" | "unsupported" | "error"
	Plan         string        `json:"plan,omitempty"`
	Provider     string        `json:"provider,omitempty"`
	Model        string        `json:"model,omitempty"`
	Balance      string        `json:"balance,omitempty"`
	BalanceOK    *bool         `json:"balance_ok,omitempty"`
	ResetCredits int           `json:"reset_credits,omitempty"`
	Note         string        `json:"note,omitempty"`
	Buckets      []QuotaBucket `json:"buckets,omitempty"`
	// Model slug or family -> limiting bucket ID. "*" denotes a shared limit.
	SummaryBuckets map[string]string `json:"summary_buckets,omitempty"`
	Source         string            `json:"source,omitempty"`
	Stale          bool              `json:"stale,omitempty"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// MachineQuota groups all installed agents' quotas for one computer.
type MachineQuota struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	OS        string       `json:"os"`
	Online    bool         `json:"online"`
	Relay     bool         `json:"relay,omitempty"`
	Cached    bool         `json:"cached,omitempty"`
	UpdatedAt time.Time    `json:"updated_at"`
	Agents    []AgentQuota `json:"agents"`
}

var localQuotaCache struct {
	sync.Mutex
	at   time.Time
	data MachineQuota
}

var hubQuotaState = struct {
	sync.Mutex
	at         time.Time
	refreshing bool
	online     string
	list       []MachineQuota
	lastMap    map[string]MachineQuota
}{
	lastMap: map[string]MachineQuota{},
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*10) / 10
}

func agentStatusRank(st string) int {
	switch st {
	case "ok", "balance", "exhausted":
		return 1
	case "api_key":
		return 2
	case "offline_app", "unsupported", "error":
		return 3
	case "unauthed":
		return 4
	default:
		return 5
	}
}

var agentDisplayOrder = map[string]int{
	"codex":  0,
	"claude": 1,
	"agy":    2,
	"pi":     3,
}

// nodeQuota serves GET /api/quota on a node (or local machine).
func (s *Server) nodeQuota(w http.ResponseWriter, r *http.Request) {
	fresh := r.URL.Query().Get("fresh") != ""
	mq := s.localMachineQuota(r.Context(), fresh)
	if r.URL.Query().Get("identity") != "1" {
		mq.Agents = slices.Clone(mq.Agents)
		for i := range mq.Agents {
			mq.Agents[i].Scope = nil
		}
	}
	writeJSON(w, 200, mq)
}

const quotaStaleMaxAge = 2 * time.Hour

func quotaAgentTimeout(kind string) time.Duration {
	switch kind {
	case "agy":
		return 40 * time.Second
	case "codex":
		return 35 * time.Second
	case "claude":
		return 15 * time.Second
	default:
		return 15 * time.Second
	}
}

func isQuotaUsableSnapshot(q AgentQuota) bool {
	switch q.Status {
	case "ok", "balance", "exhausted":
		return len(q.Buckets) > 0 || q.Balance != "" || q.Status == "exhausted" || q.Plan != ""
	default:
		return false
	}
}

func isQuotaTransientFailure(q AgentQuota) bool {
	return q.Status == "error" || q.Status == "offline_app"
}

// mergeStaleAgentQuota preserves a recent usable quota snapshot when a refresh
// hits a transient probe error or timeout, marking it Stale instead of blanking
// out the quota panel. Explicit auth/config transitions (e.g. unauthed) are
// never masked.
func mergeStaleAgentQuota(prev, cur AgentQuota, now time.Time) AgentQuota {
	if (cur.Scope == nil) != (prev.Scope == nil) || cur.Scope != nil && (cur.Scope.Account == "" || cur.Scope.key("") != prev.Scope.key("")) {
		return cur
	}
	if !isQuotaTransientFailure(cur) || !isQuotaUsableSnapshot(prev) {
		return cur
	}
	if !prev.UpdatedAt.IsZero() && now.Sub(prev.UpdatedAt) > quotaStaleMaxAge {
		return cur
	}
	kept := prev
	kept.Stale = true
	if reason := strings.TrimSpace(cur.Note); reason != "" {
		kept.Note = fmt.Sprintf("刷新暂失败（%s），保留上次快照", reason)
	} else {
		kept.Note = "刷新暂失败，保留上次快照"
	}
	return kept
}

func mergeMachineQuotaStale(prev, cur MachineQuota, now time.Time) MachineQuota {
	if len(prev.Agents) == 0 || len(cur.Agents) == 0 {
		return cur
	}
	prevByKind := make(map[string]AgentQuota, len(prev.Agents))
	for _, a := range prev.Agents {
		prevByKind[a.Kind] = a
	}
	merged := make([]AgentQuota, len(cur.Agents))
	for i, a := range cur.Agents {
		if p, ok := prevByKind[a.Kind]; ok {
			merged[i] = mergeStaleAgentQuota(p, a, now)
		} else {
			merged[i] = a
		}
	}
	cur.Agents = merged
	return cur
}

func (s *Server) localMachineQuota(parent context.Context, fresh bool) MachineQuota {
	localQuotaCache.Lock()
	if !fresh && !localQuotaCache.at.IsZero() && time.Since(localQuotaCache.at) < 45*time.Second {
		cp := localQuotaCache.data
		localQuotaCache.Unlock()
		valid := true
		for _, a := range cp.Agents {
			if a.Scope == nil || a.Scope.Account == "" || a.Scope.key("") != s.scopeFor(a.Kind).key("") {
				valid = false
				break
			}
		}
		if valid {
			return cp
		}
		localQuotaCache.Lock()
	}
	prevData := localQuotaCache.data
	localQuotaCache.Unlock()

	prevByKind := make(map[string]AgentQuota, len(prevData.Agents))
	for _, a := range prevData.Agents {
		prevByKind[a.Kind] = a
	}

	agents := localAgents(s.home, fresh)
	results := make([]AgentQuota, len(agents))
	var wg sync.WaitGroup
	for i, kind := range agents {
		wg.Add(1)
		go func(idx int, k string) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(parent, quotaAgentTimeout(k))
			defer cancel()
			var q AgentQuota
			switch k {
			case "codex":
				q = s.collectCodexQuota(ctx)
			case "claude":
				q = s.collectClaudeQuota(ctx)
			case "agy":
				q = s.collectAgyQuota(ctx)
			default:
				q = AgentQuota{Kind: k, Status: "unsupported", UpdatedAt: time.Now()}
			}
			q.Kind = k
			scope := s.scopeFor(k)
			q.Scope = &scope
			now := time.Now()
			if q.UpdatedAt.IsZero() {
				q.UpdatedAt = now
			}
			if prev, ok := prevByKind[k]; ok {
				q = mergeStaleAgentQuota(prev, q, now)
			}
			if k == "codex" {
				q.Model, _ = s.codexConfigDefaults()
			}
			q.SummaryBuckets = quotaSummaryBuckets(q)
			results[idx] = q
		}(i, kind)
	}
	wg.Wait()

	sort.SliceStable(results, func(i, j int) bool {
		ri, rj := agentStatusRank(results[i].Status), agentStatusRank(results[j].Status)
		if ri != rj {
			return ri < rj
		}
		return agentDisplayOrder[results[i].Kind] < agentDisplayOrder[results[j].Kind]
	})

	name := ""
	if s.herdr != nil && s.herdr.local != nil {
		name = s.herdr.local.Name
	}
	mq := MachineQuota{
		Name:      name,
		OS:        runtime.GOOS + "/" + runtime.GOARCH,
		Online:    true,
		UpdatedAt: time.Now(),
		Agents:    results,
	}

	localQuotaCache.Lock()
	localQuotaCache.at = mq.UpdatedAt
	localQuotaCache.data = mq
	localQuotaCache.Unlock()
	return mq
}

// listQuotas serves GET /api/quotas on the Hub, fanning out to all connected computers.
func (s *Server) listQuotas(w http.ResponseWriter, r *http.Request) {
	fresh := r.URL.Query().Get("fresh") != ""
	out, at := s.collectClusterQuotas(r.Context(), fresh)
	reply := map[string]any{"machines": out, "updated_at": at}
	q := r.URL.Query()
	machine, kind, model := q.Get("machine"), q.Get("kind"), q.Get("model")
	if kind == "" && s.sup != nil {
		// The collected windows are cacheable. Resolve the running Router at
		// response time so a model switch does not wait for a new quota probe.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		live, _ := s.sup.liveAgents(ctx)
		cancel()
		if router, ok := live[routerName]; ok {
			_, machine = split(router.Pane)
			kind = router.Kind
			s.sup.mu.Lock()
			model = s.sup.st.Settings.RouterModel
			if run := s.sup.routerRunLocked(); run != nil {
				model = run[0]
			}
			s.sup.mu.Unlock()
		}
	}
	for _, m := range out {
		if m.ID != firstNonEmpty(machine, "hub") {
			continue
		}
		for _, a := range m.Agents {
			if a.Kind == kinds[kind] {
				reply["summary"] = map[string]any{"machine": m.ID, "kind": a.Kind, "model": firstNonEmpty(model, a.Model), "bucket": quotaSummaryBucket(a, model)}
				break
			}
		}
	}
	writeJSON(w, 200, reply)
}

func (s *Server) cachedClusterQuotas() ([]MachineQuota, time.Time) {
	hubQuotaState.Lock()
	list := append([]MachineQuota(nil), hubQuotaState.list...)
	at := hubQuotaState.at
	needRefresh := (at.IsZero() || time.Since(at) >= 30*time.Second) && !hubQuotaState.refreshing
	if needRefresh {
		hubQuotaState.refreshing = true
	}
	hubQuotaState.Unlock()

	if needRefresh {
		go func() {
			defer func() {
				hubQuotaState.Lock()
				hubQuotaState.refreshing = false
				hubQuotaState.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s.collectClusterQuotas(ctx, false)
		}()
	}
	return list, at
}

func (s *Server) collectClusterQuotas(parent context.Context, fresh bool) ([]MachineQuota, time.Time) {
	machines := map[string]Machine{}
	var onlineSigParts []string
	if s.herdr != nil {
		for _, m := range s.herdr.Machines() {
			machines[m.ID] = m
			if m.ID != "" {
				onlineSigParts = append(onlineSigParts, fmt.Sprintf("%s:%v:%s", m.ID, m.Online, m.Name))
			}
		}
	}
	sort.Strings(onlineSigParts)
	onlineSig := strings.Join(onlineSigParts, "|")

	hubQuotaState.Lock()
	if !fresh && !hubQuotaState.at.IsZero() && time.Since(hubQuotaState.at) < 30*time.Second && hubQuotaState.online == onlineSig {
		list := hubQuotaState.list
		at := hubQuotaState.at
		hubQuotaState.Unlock()
		return list, at
	}
	hubQuotaState.Unlock()

	var paired []Device
	if s.auths != nil {
		for _, d := range s.auths.list() {
			if d.Kind == "machine" {
				paired = append(paired, d)
			}
		}
	}

	// Include Hub itself if it runs herdr locally or if there are no paired remote machines.
	herdrOK := false
	if s.herdr != nil && s.herdr.local != nil && s.herdr.local.conn != nil {
		hCtx, cancel := context.WithTimeout(parent, 1200*time.Millisecond)
		_, err := s.herdr.local.conn.call(hCtx, "workspace.list", nil)
		cancel()
		herdrOK = err == nil
	}
	includeHub := herdrOK || len(paired) == 0

	type slot struct {
		mq MachineQuota
		ok bool
	}
	total := len(paired)
	if includeHub {
		total++
	}
	slots := make([]slot, total)
	var wg sync.WaitGroup
	offset := 0
	if includeHub {
		offset = 1
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A paired node does not shorten the local CLI's collection budget.
			mq := s.localMachineQuota(parent, fresh)
			mq.ID = "hub"
			if mq.Name == "" {
				mq.Name = "Hub"
			}
			mq.Relay = !herdrOK
			hubQuotaState.Lock()
			hubQuotaState.lastMap["hub"] = mq
			hubQuotaState.Unlock()
			if len(paired) > 0 {
				routerOnHub := false
				if s.sup != nil {
					s.sup.mu.Lock()
					routerOnHub = s.sup.st.Settings.RouterMachine == "hub"
					s.sup.mu.Unlock()
				}
				hasConfigured := false
				for _, a := range mq.Agents {
					if a.Status == "ok" || a.Status == "balance" || a.Status == "exhausted" || a.Status == "api_key" {
						hasConfigured = true
						break
					}
				}
				if !routerOnHub && !hasConfigured {
					return
				}
			}
			slots[0] = slot{mq: mq, ok: true}
		}()
	}

	for i, dev := range paired {
		idx := offset + i
		m, known := machines[dev.ID]
		isOnline := known && m.Online
		wg.Add(1)
		go func(slotIdx int, d Device, mInfo Machine, online bool) {
			defer wg.Done()
			osName := d.OS
			if osName == "" {
				osName = "unknown"
			}
			if online && s.herdr != nil {
				if mq, err := s.fetchRemoteQuota(parent, d.ID, fresh); err == nil {
					for i := range mq.Agents {
						// Nodes predating summary_buckets still supply the raw windows.
						mq.Agents[i].SummaryBuckets = quotaSummaryBuckets(mq.Agents[i])
					}
					mq.ID = d.ID
					mq.Name = d.Name
					if mq.OS == "" {
						mq.OS = osName
					}
					mq.Online = true
					mq.Cached = false
					if mq.UpdatedAt.IsZero() {
						mq.UpdatedAt = time.Now()
					}
					hubQuotaState.Lock()
					if prev, ok := hubQuotaState.lastMap[d.ID]; ok {
						mq = mergeMachineQuotaStale(prev, mq, time.Now())
					}
					hubQuotaState.lastMap[d.ID] = mq
					hubQuotaState.Unlock()
					slots[slotIdx] = slot{mq: mq, ok: true}
					return
				}
			}
			hubQuotaState.Lock()
			cached, hasCached := hubQuotaState.lastMap[d.ID]
			hubQuotaState.Unlock()
			if hasCached {
				cached.ID = d.ID
				cached.Name = d.Name
				if cached.OS == "" {
					cached.OS = osName
				}
				cached.Online = online
				cached.Cached = true
				slots[slotIdx] = slot{mq: cached, ok: true}
				return
			}
			var ags []AgentQuota
			for _, k := range mInfo.Agents {
				ags = append(ags, AgentQuota{
					Kind:   k,
					Status: "offline_machine",
					Note:   "电脑当前离线",
				})
			}
			slots[slotIdx] = slot{
				mq: MachineQuota{
					ID:     d.ID,
					Name:   d.Name,
					OS:     osName,
					Online: online,
					Agents: ags,
				},
				ok: true,
			}
		}(idx, dev, m, isOnline)
	}
	wg.Wait()

	out := make([]MachineQuota, 0, total)
	for _, sl := range slots {
		if sl.ok {
			if sl.mq.Agents == nil {
				sl.mq.Agents = []AgentQuota{}
			}
			out = append(out, sl.mq)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		return false
	})

	now := time.Now()
	hubQuotaState.Lock()
	hubQuotaState.at = now
	hubQuotaState.online = onlineSig
	hubQuotaState.list = out
	hubQuotaState.Unlock()
	return out, now
}

func (s *Server) ensureQuotaWarmAsync() {
	if s == nil || s.node {
		return
	}
	hubQuotaState.Lock()
	stale := hubQuotaState.at.IsZero() || time.Since(hubQuotaState.at) > 5*time.Minute
	busy := hubQuotaState.refreshing
	if stale && !busy {
		hubQuotaState.refreshing = true
	}
	hubQuotaState.Unlock()
	if stale && !busy {
		go func() {
			defer func() {
				hubQuotaState.Lock()
				hubQuotaState.refreshing = false
				hubQuotaState.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
			defer cancel()
			s.collectClusterQuotas(ctx, false)
		}()
	}
}

// isAgentUnusableForDispatch reports whether cached quota/auth telemetry shows
// that `kind` on `machineID` is exhausted, in arrears, or unauthenticated.
func (s *Server) isAgentUnusableForDispatch(machineID, kind string) (bool, string) {
	if s == nil {
		return false, ""
	}
	canon := kinds[kind]
	if canon == "" {
		canon = kind
	}
	key := machineID
	if key == "" {
		key = "hub"
	}
	var mq MachineQuota
	var ok bool
	if s.dispatchQuota != nil {
		mq, ok = s.dispatchQuota(key)
	} else {
		s.ensureQuotaWarmAsync()
		hubQuotaState.Lock()
		mq, ok = hubQuotaState.lastMap[key]
		hubQuotaState.Unlock()
	}
	if !ok {
		return false, ""
	}
	for _, a := range mq.Agents {
		if a.Kind != canon || quotaUnknown(mq, a) {
			continue
		}
		if a.Status == "exhausted" || (a.BalanceOK != nil && !*a.BalanceOK) {
			why := strings.TrimSpace(a.Note)
			if a.Balance != "" {
				if why != "" {
					why = a.Balance + "（" + why + "）"
				} else {
					why = "余额不足 " + a.Balance
				}
			} else if why == "" {
				why = "配额已耗尽"
			}
			return true, why
		}
		if a.Status == "unauthed" {
			return true, firstNonEmpty(a.Note, "尚未登录")
		}
		// The shared-pool summary already checks whether every model group is
		// exhausted. A single empty window only blocks models in that group.
		if a.Kind == "agy" && a.Source == agyQuotaSummarySource {
			continue
		}
		for _, b := range a.Buckets {
			if b.RemainingPct <= 0 {
				return true, b.Label + " 剩余 0%"
			}
		}
	}
	return false, ""
}

// quotaSummaryBuckets compares windows only when they constrain the same model.
func quotaSummaryBuckets(a AgentQuota) map[string]string {
	best := map[string]QuotaBucket{}
	add := func(key string, b QuotaBucket) {
		if prev, ok := best[key]; !ok || b.RemainingPct < prev.RemainingPct {
			best[key] = b
		}
	}
	for _, b := range a.Buckets {
		switch a.Kind {
		case "agy":
			group, _, _ := strings.Cut(strings.ToLower(b.Label), " · ")
			switch {
			case strings.Contains(group, "gemini"):
				add("gemini", b)
			case strings.Contains(group, "claude"), strings.Contains(group, "gpt"):
				add("claude", b)
				add("gpt", b)
			default:
				add(strings.ToLower(firstNonEmpty(b.Model, group)), b)
			}
		case "claude":
			family, specific := strings.CutPrefix(b.ID, "seven_day_")
			if specific {
				add(family, b)
			} else {
				add("*", b)
			}
		case "codex":
			pool := strings.TrimSuffix(strings.TrimSuffix(b.ID, "-primary"), "-secondary")
			switch {
			case pool == "codex", b.ID == "primary", b.ID == "secondary":
				add("*", b)
			case b.Model != "":
				add(strings.ToLower(b.Model), b)
			case pool == "codex_spark":
				add("spark", b)
			}
		}
	}
	// Claude's account-wide windows apply alongside its per-family windows.
	if shared, ok := best["*"]; ok && a.Kind == "claude" {
		for family := range best {
			add(family, shared)
		}
	}
	ids := make(map[string]string, len(best))
	for key, b := range best {
		ids[key] = b.ID
	}
	return ids
}

// A machine can run several sessions of one CLI. Prefer its live Router,
// otherwise show a model-specific percentage only if the sessions agree.
func (sp *Super) quotaModelsLocked(machine string, agents []AgentView) map[string]string {
	models := map[string]string{}
	var router *AgentView
	for i := range agents {
		a := &agents[i]
		if a.Machine != machine || !a.IsAgent {
			continue
		}
		kind := kinds[a.Kind]
		model := ""
		if a.Run != nil {
			model = a.Run[0]
		} else if w := sp.st.Workers[a.Name]; w != nil && w.PaneID == a.PaneID {
			model = w.Model
			if w.Run != nil {
				model = w.Run[0]
			}
		}
		if prev, seen := models[kind]; seen && prev != model {
			model = ""
		}
		models[kind] = model
		if a.Name == routerName && firstNonEmpty(machine, "hub") == firstNonEmpty(sp.routerActiveMachine, firstNonEmpty(sp.st.Settings.RouterMachine, "hub")) {
			router = a
		}
	}
	if router != nil {
		model := sp.st.Settings.RouterModel
		if run := sp.routerRunLocked(); run != nil {
			model = run[0]
		}
		models[kinds[router.Kind]] = model
	}
	return models
}

func quotaSummaryBucket(a AgentQuota, model string) *QuotaBucket {
	ids := a.SummaryBuckets
	if ids == nil {
		ids = quotaSummaryBuckets(a)
	}
	model = strings.ToLower(firstNonEmpty(model, a.Model))
	id := ids[model]
	if id == "" {
		for _, word := range strings.FieldsFunc(model, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
		}) {
			if id = ids[word]; id != "" {
				break
			}
		}
	}
	if id == "" {
		id = ids["*"]
	}
	for i := range a.Buckets {
		if id != "" && a.Buckets[i].ID == id {
			return &a.Buckets[i]
		}
	}
	return nil
}

// machineQuotaBrief formats a compact one-line quota summary for `collie list`
// so Collie's Router sees live remaining quotas and arrears before dispatching.
func (s *Server) machineQuotaBrief(machineID string, models map[string]string) string {
	if s == nil {
		return ""
	}
	key := machineID
	if key == "" {
		key = "hub"
	}
	s.ensureQuotaWarmAsync()
	hubQuotaState.Lock()
	mq, ok := hubQuotaState.lastMap[key]
	hubQuotaState.Unlock()
	if !ok || len(mq.Agents) == 0 {
		return ""
	}
	var parts []string
	for _, a := range mq.Agents {
		if quotaUnknown(mq, a) {
			parts = append(parts, a.Kind+"=UNKNOWN")
			continue
		}
		bucket := quotaSummaryBucket(a, models[a.Kind])
		switch {
		case (a.Status == "exhausted" && bucket == nil) || (a.BalanceOK != nil && !*a.BalanceOK):
			if a.Balance != "" {
				parts = append(parts, fmt.Sprintf("%s=UNAVAILABLE(%s)", a.Kind, a.Balance))
			} else {
				parts = append(parts, fmt.Sprintf("%s=EXHAUSTED", a.Kind))
			}
		case bucket != nil:
			parts = append(parts, fmt.Sprintf("%s=%s%%", a.Kind, strconv.FormatFloat(bucket.RemainingPct, 'f', -1, 64)))
		case a.Balance != "":
			parts = append(parts, fmt.Sprintf("%s=%s", a.Kind, strings.ReplaceAll(a.Balance, " ", "")))
		case a.Status == "api_key":
			parts = append(parts, fmt.Sprintf("%s=api_key", a.Kind))
		case a.Status == "unauthed":
			parts = append(parts, fmt.Sprintf("%s=unauthed", a.Kind))
		}
	}
	return strings.Join(parts, ",")
}

// checkQuotaAlerts periodically checks connected computers' quotas and pushes a
// one-time Feishu/Webhook warning card per reset window when an agent drops
// <= 15% remaining or enters negative/zero API balance.
func (sp *Super) checkQuotaAlerts(parent context.Context) {
	if sp == nil || sp.s == nil || sp.db == nil {
		return
	}
	sp.mu.Lock()
	enabled := sp.st.Settings.NotifyWebhook != "" || sp.st.Settings.NotifyLark
	due := sp.quotaAlertAt.IsZero() || time.Since(sp.quotaAlertAt) >= 10*time.Minute
	if enabled && due {
		sp.quotaAlertAt = time.Now()
	}
	sp.mu.Unlock()
	if !enabled || !due {
		return
	}

	ctx, cancel := context.WithTimeout(parent, 50*time.Second)
	defer cancel()
	list, _ := sp.s.collectClusterQuotas(ctx, false)
	if len(list) == 0 {
		return
	}

	sent := map[string]string{}
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k='quota_alerts_sent'`).Scan(&raw) == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &sent)
	}
	changed := false
	activeKeys := map[string]bool{}
	var alerts []notice

	for _, m := range list {
		if !m.Online {
			continue
		}
		mName := firstNonEmpty(m.Name, m.ID)
		for _, a := range m.Agents {
			agLabel := map[string]string{"codex": "Codex", "claude": "Claude Code", "agy": "Antigravity"}[a.Kind]
			if agLabel == "" {
				agLabel = a.Kind
			}
			// 1. Negative / depleted gateway balance
			if a.Balance != "" && ((a.BalanceOK != nil && !*a.BalanceOK) || a.Status == "exhausted") {
				dedupKey := fmt.Sprintf("bal|%s|%s|%s", m.ID, a.Kind, a.Provider)
				activeKeys[dedupKey] = true
				if sent[dedupKey] != a.Balance {
					sent[dedupKey] = a.Balance
					changed = true
					alerts = append(alerts, notice{
						tone:     "error",
						title:    fmt.Sprintf("%s · %s 余额预警", mName, agLabel),
						text:     fmt.Sprintf("**%s** 上的 **%s**（%s）当前余额为 **%s**，%s。\nCollie 自动派活已自动避开该账户，请及时充值或切换配置。", mName, agLabel, firstNonEmpty(a.Provider, "API"), a.Balance, firstNonEmpty(a.Note, "可用余额不足")),
						hash:     "/#/collie?quotas=1",
						btnLabel: "打开控制台查看用量",
					})
				}
			}
			// 2. Low remaining percentage window (<= 15%)
			for _, b := range a.Buckets {
				if b.RemainingPct > 15 {
					continue
				}
				cycle := firstNonEmpty(b.ResetsAt, "current")
				tier := "low15"
				tone := "blocked"
				if b.RemainingPct <= 0 {
					tier = "zero"
					tone = "error"
				}
				dedupKey := fmt.Sprintf("pct|%s|%s|%s|%s", m.ID, a.Kind, b.ID, cycle)
				activeKeys[dedupKey] = true
				if sent[dedupKey] == "zero" || sent[dedupKey] == tier {
					continue
				}
				sent[dedupKey] = tier
				changed = true
				alerts = append(alerts, notice{
					tone:  tone,
					title: fmt.Sprintf("%s · %s 配额剩余 %.0f%%", mName, agLabel, b.RemainingPct),
					text: fmt.Sprintf("**%s** 上的 **%s**（%s）当前剩余 **%.0f%%**%s。", mName, agLabel, b.Label, b.RemainingPct, func() string {
						if a.ResetCredits > 0 {
							return fmt.Sprintf("（另有 %d 次免费重置额度可用）", a.ResetCredits)
						}
						return ""
					}()),
					hash:     "/#/collie",
					btnLabel: "打开控制台查看用量",
				})
			}
		}
	}

	// Prune stale keys from old billing cycles so kv stays tiny.
	for k := range sent {
		if !activeKeys[k] && len(sent) > 64 {
			delete(sent, k)
			changed = true
		}
	}
	if changed {
		if b, err := json.Marshal(sent); err == nil {
			_, _ = sp.db.Exec(`INSERT INTO kv(k,v) VALUES('quota_alerts_sent',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, string(b))
		}
	}
	if len(alerts) > 0 {
		sp.mu.Lock()
		sp.notifyBuf = append(sp.notifyBuf, alerts...)
		sp.mu.Unlock()
	}
}

func (s *Server) fetchRemoteQuota(parent context.Context, machine string, fresh bool) (MachineQuota, error) {
	var mq MachineQuota
	client, err := s.herdr.Client(machine)
	if err != nil {
		return mq, err
	}
	u := "http://node/api/quota"
	if fresh {
		u += "?fresh=1"
	}
	if s.nodeSupports(machine, identityCap) {
		if fresh {
			u += "&identity=1"
		} else {
			u += "?identity=1"
		}
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return mq, err
	}
	res, err := client.Do(req)
	if err != nil {
		return mq, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return mq, fmt.Errorf("node quota HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&mq); err != nil {
		return mq, err
	}
	mq.Agents = slices.DeleteFunc(mq.Agents, func(a AgentQuota) bool { return kinds[a.Kind] == "" })
	return mq, nil
}

// ---------------------------------------------------------------- 1. Codex Quota

type codexRateWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	UsedPercentSnake   float64 `json:"used_percent"`
	WindowDurationMins *int    `json:"windowDurationMins"`
	WindowMinutesSnake *int    `json:"window_minutes"`
	ResetsAt           *int64  `json:"resetsAt"`
	ResetsAtSnake      *int64  `json:"resets_at"`
}

func (w codexRateWindow) used() float64 {
	if w.UsedPercent != 0 {
		return w.UsedPercent
	}
	return w.UsedPercentSnake
}

func (w codexRateWindow) mins() int {
	if w.WindowDurationMins != nil {
		return *w.WindowDurationMins
	}
	if w.WindowMinutesSnake != nil {
		return *w.WindowMinutesSnake
	}
	return 0
}

func (w codexRateWindow) resetISO() string {
	var ts int64
	if w.ResetsAt != nil {
		ts = *w.ResetsAt
	} else if w.ResetsAtSnake != nil {
		ts = *w.ResetsAtSnake
	}
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).UTC().Format(time.RFC3339)
}

type codexRateSnapshot struct {
	LimitID             string           `json:"limitId"`
	LimitIDSnake        string           `json:"limit_id"`
	LimitName           string           `json:"limitName"`
	LimitNameSnake      string           `json:"limit_name"`
	NormalModelSlug     string           `json:"normalModelSlug"`
	Primary             *codexRateWindow `json:"primary"`
	Secondary           *codexRateWindow `json:"secondary"`
	PlanType            string           `json:"planType"`
	PlanTypeSnake       string           `json:"plan_type"`
	SpendControlReached *bool            `json:"spendControlReached"`
	Credits             *struct {
		HasCredits bool   `json:"hasCredits"`
		Unlimited  bool   `json:"unlimited"`
		Balance    string `json:"balance"`
	} `json:"credits"`
}

func (sn codexRateSnapshot) id() string {
	if sn.LimitID != "" {
		return sn.LimitID
	}
	return sn.LimitIDSnake
}

func (sn codexRateSnapshot) name() string {
	if sn.LimitName != "" {
		return sn.LimitName
	}
	if sn.LimitNameSnake != "" {
		return sn.LimitNameSnake
	}
	if sn.NormalModelSlug != "" {
		return sn.NormalModelSlug
	}
	return ""
}

func (sn codexRateSnapshot) plan() string {
	p := sn.PlanType
	if p == "" {
		p = sn.PlanTypeSnake
	}
	return formatCodexPlan(p)
}

func formatCodexPlan(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "prolite", "pro_lite":
		return "Pro Lite"
	case "pro":
		return "Pro"
	case "plus":
		return "Plus"
	case "team":
		return "Team"
	case "business":
		return "Business"
	case "enterprise":
		return "Enterprise"
	case "edu":
		return "Edu"
	case "free":
		return "Free"
	default:
		if p == "" {
			return ""
		}
		return strings.ToUpper(p[:1]) + p[1:]
	}
}

func formatWindowLabel(mins int, prefix string) string {
	var w string
	switch {
	case mins == 300:
		w = "5 小时窗口"
	case mins == 1440:
		w = "每日额度"
	case mins == 10080:
		w = "每周额度"
	case mins > 0 && mins%1440 == 0:
		w = fmt.Sprintf("%d 天窗口", mins/1440)
	case mins > 0 && mins%60 == 0:
		w = fmt.Sprintf("%d 小时窗口", mins/60)
	case mins > 0:
		w = fmt.Sprintf("%d 分钟窗口", mins)
	default:
		w = "当前窗口"
	}
	if prefix != "" && !strings.EqualFold(prefix, "codex") {
		return prefix + " · " + w
	}
	return w
}

func (s *Server) collectCodexQuota(ctx context.Context) AgentQuota {
	q := AgentQuota{Kind: "codex", Provider: "OpenAI", UpdatedAt: time.Now()}
	codexHome := s.codexHome()

	// 1. Try live RPC via app-server socket or short-lived `codex app-server`.
	if raw := s.readCodexRateLimitsRPC(ctx); len(raw) > 0 {
		if parsed, ok := parseCodexRateLimitsResponse(raw); ok {
			parsed.Source = "live"
			parsed.UpdatedAt = time.Now()
			return parsed
		}
	}

	// 2. Fallback: scan latest rollout-*.jsonl in ~/.codex/sessions for `rate_limits`.
	if snap, ts, ok := readLatestCodexRolloutRateLimits(codexHome); ok {
		out := buildCodexQuotaFromSnapshots([]codexRateSnapshot{snap}, nil, 0)
		out.Source = "session_log"
		if !ts.IsZero() {
			out.UpdatedAt = ts
		} else {
			out.UpdatedAt = time.Now()
		}
		return out
	}

	// 3. Inspect auth.json / config.toml to distinguish API-key vs unauthenticated.
	authPath := filepath.Join(codexHome, "auth.json")
	if b, err := os.ReadFile(authPath); err == nil {
		var auth struct {
			APIKey string          `json:"OPENAI_API_KEY"`
			Tokens json.RawMessage `json:"tokens"`
		}
		if json.Unmarshal(b, &auth) == nil {
			if strings.TrimSpace(auth.APIKey) != "" {
				q.Status = "api_key"
				q.Plan = "API Key"
				q.Note = "使用 OpenAI API Key 按量计费"
				return q
			}
			if len(auth.Tokens) > 2 && string(auth.Tokens) != "null" {
				q.Status = "error"
				q.Note = "暂时无法连接 Codex 用量服务"
				return q
			}
		}
	}
	if os.Getenv("OPENAI_API_KEY") != "" {
		q.Status = "api_key"
		q.Plan = "API Key"
		q.Note = "使用 OpenAI API Key 按量计费"
		return q
	}
	q.Status = "unauthed"
	q.Note = "尚未登录 Codex 账号"
	return q
}

func parseCodexRateLimitsResponse(raw json.RawMessage) (AgentQuota, bool) {
	var resp struct {
		OrdinaryUsageAllowed *bool                        `json:"ordinaryUsageAllowed"`
		RateLimits           *codexRateSnapshot           `json:"rateLimits"`
		ByID                 map[string]codexRateSnapshot `json:"rateLimitsByLimitId"`
		ResetCredits         *struct {
			AvailableCount int `json:"availableCount"`
		} `json:"rateLimitResetCredits"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return AgentQuota{}, false
	}
	var snaps []codexRateSnapshot
	if len(resp.ByID) > 0 {
		keys := make([]string, 0, len(resp.ByID))
		for k := range resp.ByID {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i] == "codex" {
				return true
			}
			if keys[j] == "codex" {
				return false
			}
			return keys[i] < keys[j]
		})
		for _, k := range keys {
			sn := resp.ByID[k]
			if sn.LimitID == "" && sn.LimitIDSnake == "" {
				sn.LimitID = k
			}
			snaps = append(snaps, sn)
		}
	} else if resp.RateLimits != nil {
		snaps = append(snaps, *resp.RateLimits)
	}
	if len(snaps) == 0 {
		return AgentQuota{}, false
	}
	resetCnt := 0
	if resp.ResetCredits != nil {
		resetCnt = resp.ResetCredits.AvailableCount
	}
	out := buildCodexQuotaFromSnapshots(snaps, resp.OrdinaryUsageAllowed, resetCnt)
	return out, len(out.Buckets) > 0 || out.Balance != "" || out.Plan != ""
}

func buildCodexQuotaFromSnapshots(snaps []codexRateSnapshot, allowed *bool, resetCredits int) AgentQuota {
	q := AgentQuota{
		Kind:         "codex",
		Status:       "ok",
		Provider:     "OpenAI",
		ResetCredits: resetCredits,
		UpdatedAt:    time.Now(),
	}
	exhausted := allowed != nil && !*allowed
	for _, sn := range snaps {
		if q.Plan == "" {
			q.Plan = sn.plan()
		}
		if sn.SpendControlReached != nil && *sn.SpendControlReached {
			exhausted = true
		}
		prefix := sn.name()
		if prefix == "" && len(snaps) > 1 {
			prefix = sn.id()
		}
		addWin := func(tag string, w *codexRateWindow) {
			if w == nil {
				return
			}
			used := clampPct(w.used())
			rem := clampPct(100 - used)
			if rem <= 0 {
				exhausted = true
			}
			q.Buckets = append(q.Buckets, QuotaBucket{
				ID:           strings.Trim(sn.id()+"-"+tag, "-"),
				Label:        formatWindowLabel(w.mins(), prefix),
				Model:        sn.NormalModelSlug,
				RemainingPct: rem,
				UsedPct:      used,
				WindowMins:   w.mins(),
				ResetsAt:     w.resetISO(),
			})
		}
		addWin("primary", sn.Primary)
		addWin("secondary", sn.Secondary)
		if sn.Credits != nil && sn.Credits.HasCredits {
			if sn.Credits.Unlimited {
				q.Balance = "Unlimited Credits"
			} else if sn.Credits.Balance != "" && sn.Credits.Balance != "0" && sn.Credits.Balance != "0.00" {
				q.Balance = "$" + strings.TrimPrefix(sn.Credits.Balance, "$")
			}
		}
	}
	if exhausted {
		q.Status = "exhausted"
	}
	return q
}

func (s *Server) readCodexRateLimitsRPC(ctx context.Context) json.RawMessage {
	rpcCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	// Try running local daemon socket first on Unix for sub-50ms response.
	if runtime.GOOS != "windows" {
		sock := filepath.Join(s.codexHome(), "run", "app-server-control.sock")
		if _, err := os.Lstat(sock); err == nil {
			var d net.Dialer
			if conn, err := d.DialContext(rpcCtx, "unix", sock); err == nil {
				res := exchangeCodexRateLimits(rpcCtx, conn, conn)
				conn.Close()
				if len(res) > 0 {
					return res
				}
			}
		}
	}

	bin := findBin("codex", s.home)
	if bin == "" {
		return nil
	}
	cmd := exec.CommandContext(rpcCtx, bin, "-c", "check_for_update_on_startup=false", "app-server")
	hideCmd(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	if cmd.Start() != nil {
		return nil
	}
	defer func() {
		_ = in.Close()
		_ = out.Close()
		if cmd.Process != nil {
			// Use stopProcess (taskkill /T /F on Windows) so timed-out
			// app-server wrappers never leave orphan child processes behind.
			if !stopProcess(cmd.Process.Pid) {
				_ = cmd.Process.Kill()
			}
		}
		_ = cmd.Wait()
	}()
	return exchangeCodexRateLimits(rpcCtx, in, out)
}

func exchangeCodexRateLimits(ctx context.Context, w io.Writer, r io.Reader) json.RawMessage {
	done := make(chan json.RawMessage, 1)
	go func() {
		send := func(v any) error {
			_, err := w.Write(append(jsonNoEscape(v), '\n'))
			return err
		}
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		wait := func(id int) (json.RawMessage, bool) {
			for sc.Scan() {
				var m struct {
					ID     *int            `json:"id"`
					Method string          `json:"method"`
					Result json.RawMessage `json:"result"`
					Error  json.RawMessage `json:"error"`
				}
				if json.Unmarshal(sc.Bytes(), &m) == nil && m.ID != nil && *m.ID == id && m.Method == "" {
					if len(m.Error) > 0 && string(m.Error) != "null" {
						return nil, false
					}
					return m.Result, true
				}
			}
			return nil, false
		}
		if send(map[string]any{
			"id":     1,
			"method": "initialize",
			"params": map[string]any{
				"clientInfo":   map[string]any{"name": "collie", "version": "1.0"},
				"capabilities": map[string]any{"experimentalApi": true},
			},
		}) != nil {
			done <- nil
			return
		}
		if _, ok := wait(1); !ok {
			done <- nil
			return
		}
		_ = send(map[string]any{"method": "initialized", "params": map[string]any{}})
		if send(map[string]any{"id": 2, "method": "account/rateLimits/read", "params": map[string]any{}}) != nil {
			done <- nil
			return
		}
		res, _ := wait(2)
		done <- res
	}()
	select {
	case res := <-done:
		return res
	case <-ctx.Done():
		return nil
	}
}

func readLatestCodexRolloutRateLimits(codexHome string) (codexRateSnapshot, time.Time, bool) {
	sessDir := filepath.Join(codexHome, "sessions")
	type fmeta struct {
		path string
		mod  time.Time
	}
	var files []fmeta
	_ = filepath.WalkDir(sessDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if info, err := d.Info(); err == nil {
			files = append(files, fmeta{path: path, mod: info.ModTime()})
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > 4 {
		files = files[:4]
	}
	for _, fm := range files {
		f, err := os.Open(fm.path)
		if err != nil {
			continue
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			continue
		}
		const tailBytes = 256 << 10
		if st.Size() > tailBytes {
			_, _ = f.Seek(st.Size()-tailBytes, io.SeekStart)
		}
		raw, _ := io.ReadAll(f)
		f.Close()
		lines := bytes.Split(raw, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			line := bytes.TrimSpace(lines[i])
			if len(line) == 0 || !bytes.Contains(line, []byte(`"rate_limits"`)) {
				continue
			}
			var ev struct {
				Timestamp string `json:"timestamp"`
				Payload   struct {
					RateLimits *codexRateSnapshot `json:"rate_limits"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &ev) == nil && ev.Payload.RateLimits != nil && (ev.Payload.RateLimits.Primary != nil || ev.Payload.RateLimits.Secondary != nil) {
				ts, _ := time.Parse(time.RFC3339Nano, ev.Timestamp)
				return *ev.Payload.RateLimits, ts, true
			}
		}
	}
	return codexRateSnapshot{}, time.Time{}, false
}

// ---------------------------------------------------------------- 2. Claude Code Quota

func (s *Server) collectClaudeQuota(ctx context.Context) AgentQuota {
	q := AgentQuota{Kind: "claude", Provider: "Anthropic", UpdatedAt: time.Now()}
	cfg := s.readClaudeSettings()

	baseURL := strings.TrimSpace(cfg.env("ANTHROPIC_BASE_URL"))
	authTok := strings.TrimSpace(cfg.env("ANTHROPIC_AUTH_TOKEN"))
	apiKey := strings.TrimSpace(cfg.env("ANTHROPIC_API_KEY"))
	cfgModel := strings.TrimSpace(cfg.Model)
	if cfgModel == "" {
		cfgModel = strings.TrimSpace(cfg.env("ANTHROPIC_MODEL"))
	}
	if cfgModel == "" {
		cfgModel = strings.TrimSpace(cfg.env("ANTHROPIC_DEFAULT_SONNET_MODEL"))
	}

	// Case A: Custom gateway / API key (e.g. DeepSeek, Moonshot, SiliconFlow, OpenRouter, custom proxy).
	if baseURL != "" || apiKey != "" {
		tok := authTok
		if tok == "" {
			tok = apiKey
		}
		if gq, handled := queryGatewayBalance(ctx, baseURL, tok, cfgModel); handled {
			return gq
		}
		host := "Anthropic API"
		if baseURL != "" {
			if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
				host = u.Host
			} else {
				host = baseURL
			}
		}
		q.Status = "api_key"
		q.Provider = host
		q.Plan = "API Key"
		q.Model = cfgModel
		q.Note = "按量计费接口（无固定配额窗口）"
		return q
	}

	// Case B: Official Claude.ai OAuth subscription (Pro / Max / Team).
	oauthTok, subType := s.readClaudeOAuthToken(ctx, cfg)
	if oauthTok != "" {
		if uq, err := fetchAnthropicOAuthUsage(ctx, oauthTok, subType); err == nil {
			uq.Model = cfgModel
			return uq
		} else {
			q.Status = "error"
			q.Plan = formatClaudeSub(subType)
			q.Note = "无法读取 Claude 用量：" + err.Error()
			return q
		}
	}

	q.Status = "unauthed"
	q.Note = "尚未登录账号或配置 API Key"
	return q
}

func queryGatewayBalance(ctx context.Context, baseURL, token, model string) (AgentQuota, bool) {
	q := AgentQuota{
		Kind:      "claude",
		Model:     model,
		Source:    "live",
		UpdatedAt: time.Now(),
	}
	if token == "" || baseURL == "" {
		return q, false
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return q, false
	}
	host := strings.ToLower(u.Host)
	origin := u.Scheme + "://" + u.Host

	switch {
	case strings.Contains(host, "deepseek.com"):
		q.Provider = "DeepSeek"
		q.Plan = "API 余额"
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(reqCtx, "GET", origin+"/user/balance", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			q.Status = "api_key"
			q.Note = "DeepSeek 接口（暂无法查询余额）"
			return q, true
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			q.Status = "api_key"
			q.Note = fmt.Sprintf("DeepSeek 接口（HTTP %d）", res.StatusCode)
			return q, true
		}
		var body struct {
			IsAvailable  bool `json:"is_available"`
			BalanceInfos []struct {
				Currency     string `json:"currency"`
				TotalBalance string `json:"total_balance"`
			} `json:"balance_infos"`
		}
		if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body) != nil || len(body.BalanceInfos) == 0 {
			q.Status = "api_key"
			q.Note = "DeepSeek 按量计费"
			return q, true
		}
		bi := body.BalanceInfos[0]
		sym := bi.Currency + " "
		if bi.Currency == "CNY" {
			sym = "¥ "
		} else if bi.Currency == "USD" {
			sym = "$ "
		}
		val, _ := strconv.ParseFloat(bi.TotalBalance, 64)
		avail := body.IsAvailable && val > 0
		q.Balance = sym + bi.TotalBalance
		q.BalanceOK = &avail
		if !avail {
			q.Status = "exhausted"
			if val < 0 {
				q.Note = "账户已欠费，请充值后使用"
			} else {
				q.Note = "账户可用余额不足"
			}
		} else {
			q.Status = "balance"
			if model != "" {
				q.Note = "默认模型 " + model
			}
		}
		return q, true

	case strings.Contains(host, "moonshot.cn") || strings.Contains(host, "moonshot.ai"):
		q.Provider = "Moonshot"
		q.Plan = "API 余额"
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(reqCtx, "GET", origin+"/v1/users/me/balance", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			defer res.Body.Close()
			var body struct {
				Data struct {
					AvailableBalance float64 `json:"available_balance"`
				} `json:"data"`
			}
			if res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body) == nil {
				avail := body.Data.AvailableBalance > 0
				q.Balance = fmt.Sprintf("¥ %.2f", body.Data.AvailableBalance)
				q.BalanceOK = &avail
				if avail {
					q.Status = "balance"
				} else {
					q.Status = "exhausted"
					q.Note = "账户可用余额不足"
				}
				return q, true
			}
		}
		return q, false

	case strings.Contains(host, "siliconflow.cn") || strings.Contains(host, "siliconflow.com"):
		q.Provider = "SiliconFlow"
		q.Plan = "API 余额"
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(reqCtx, "GET", origin+"/v1/user/info", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			defer res.Body.Close()
			var body struct {
				Data struct {
					TotalBalance string `json:"totalBalance"`
				} `json:"data"`
			}
			if res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body) == nil && body.Data.TotalBalance != "" {
				val, _ := strconv.ParseFloat(body.Data.TotalBalance, 64)
				avail := val > 0
				q.Balance = "¥ " + body.Data.TotalBalance
				q.BalanceOK = &avail
				if avail {
					q.Status = "balance"
				} else {
					q.Status = "exhausted"
				}
				return q, true
			}
		}
		return q, false

	case strings.Contains(host, "openrouter.ai"):
		q.Provider = "OpenRouter"
		q.Plan = "API 余额"
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(reqCtx, "GET", "https://openrouter.ai/api/v1/credits", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			defer res.Body.Close()
			var body struct {
				Data struct {
					TotalCredits float64 `json:"total_credits"`
					TotalUsage   float64 `json:"total_usage"`
				} `json:"data"`
			}
			if res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body) == nil {
				rem := body.Data.TotalCredits - body.Data.TotalUsage
				avail := rem > 0
				q.Balance = fmt.Sprintf("$ %.2f", rem)
				q.BalanceOK = &avail
				if avail {
					q.Status = "balance"
				} else {
					q.Status = "exhausted"
				}
				return q, true
			}
		}
		return q, false
	}

	return q, false
}

func formatClaudeSub(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "max", "claude_max":
		return "Max"
	case "pro", "claude_pro":
		return "Pro"
	case "team", "claude_team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	default:
		if s == "" {
			return "OAuth"
		}
		return s
	}
}

func (s *Server) readClaudeOAuthToken(ctx context.Context, cfg claudeSettings) (string, string) {
	if tok := strings.TrimSpace(cfg.env("CLAUDE_CODE_OAUTH_TOKEN")); tok != "" {
		return tok, ""
	}
	parseCreds := func(raw []byte) (string, string) {
		var doc struct {
			ClaudeAiOauth *struct {
				AccessToken      string `json:"accessToken"`
				SubscriptionType string `json:"subscriptionType"`
			} `json:"claudeAiOauth"`
		}
		if json.Unmarshal(raw, &doc) == nil && doc.ClaudeAiOauth != nil && doc.ClaudeAiOauth.AccessToken != "" {
			return doc.ClaudeAiOauth.AccessToken, doc.ClaudeAiOauth.SubscriptionType
		}
		return "", ""
	}
	root := envOr("CLAUDE_CONFIG_DIR", filepath.Join(s.home, ".claude"))
	for _, fn := range []string{".credentials.json", "credentials.json"} {
		if b, err := os.ReadFile(filepath.Join(root, fn)); err == nil {
			if tok, sub := parseCreds(b); tok != "" {
				return tok, sub
			}
		}
	}
	if runtime.GOOS == "darwin" {
		kCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(kCtx, "security", "find-generic-password", "-s", "Claude Code-credentials", "-w")
		if out, err := cmd.Output(); err == nil {
			if tok, sub := parseCreds(bytes.TrimSpace(out)); tok != "" {
				return tok, sub
			}
		}
	}
	return "", ""
}

func fetchAnthropicOAuthUsage(ctx context.Context, token, subType string) (AgentQuota, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, "GET", "https://api.anthropic.com/api/oauth/usage", nil)
	if err != nil {
		return AgentQuota{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-code/2.1.0")
	req.Header.Set("Accept", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return AgentQuota{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return AgentQuota{}, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	type win struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    string   `json:"resets_at"`
	}
	var body struct {
		FiveHour       *win `json:"five_hour"`
		SevenDay       *win `json:"seven_day"`
		SevenDaySonnet *win `json:"seven_day_sonnet"`
		SevenDayOpus   *win `json:"seven_day_opus"`
		ExtraUsage     *struct {
			IsEnabled    bool     `json:"is_enabled"`
			MonthlyLimit *float64 `json:"monthly_limit"`
			UsedCredits  *float64 `json:"used_credits"`
			Utilization  *float64 `json:"utilization"`
		} `json:"extra_usage"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&body); err != nil {
		return AgentQuota{}, err
	}
	q := AgentQuota{
		Kind:      "claude",
		Status:    "ok",
		Provider:  "Anthropic",
		Plan:      formatClaudeSub(subType),
		Source:    "live",
		UpdatedAt: time.Now(),
	}
	exhausted := false
	add := func(id, label string, mins int, w *win) {
		if w == nil || w.Utilization == nil {
			return
		}
		used := clampPct(*w.Utilization)
		rem := clampPct(100 - used)
		if rem <= 0 && (id == "five_hour" || id == "seven_day") {
			exhausted = true
		}
		q.Buckets = append(q.Buckets, QuotaBucket{
			ID:           id,
			Label:        label,
			RemainingPct: rem,
			UsedPct:      used,
			WindowMins:   mins,
			ResetsAt:     w.ResetsAt,
		})
	}
	add("five_hour", "5 小时窗口", 300, body.FiveHour)
	add("seven_day", "每周总额度", 10080, body.SevenDay)
	add("seven_day_sonnet", "Sonnet 每周额度", 10080, body.SevenDaySonnet)
	add("seven_day_opus", "Opus 每周额度", 10080, body.SevenDayOpus)
	if body.ExtraUsage != nil && body.ExtraUsage.IsEnabled && body.ExtraUsage.MonthlyLimit != nil && body.ExtraUsage.UsedCredits != nil && *body.ExtraUsage.MonthlyLimit > 0 {
		remDollar := (*body.ExtraUsage.MonthlyLimit - *body.ExtraUsage.UsedCredits) / 100.0
		q.Balance = fmt.Sprintf("Extra $%.2f", math.Max(0, remDollar))
	}
	if exhausted {
		q.Status = "exhausted"
	}
	return q, nil
}

// ---------------------------------------------------------------- 3. Antigravity Quota

const agyQuotaSummarySource = "agy_quota_summary"

type agyModelConfig struct {
	Label        string `json:"label"`
	ModelOrAlias *struct {
		Model string `json:"model"`
	} `json:"modelOrAlias"`
	QuotaInfo *struct {
		RemainingFraction *float64 `json:"remainingFraction"`
		ResetTime         string   `json:"resetTime"`
	} `json:"quotaInfo"`
}

func agyQuotaCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	// A background quota poll must not start agy's detached updater.
	cmd.Env = append(os.Environ(), "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	hideCmd(cmd)
	cmd.WaitDelay = 500 * time.Millisecond
	return cmd
}

func (s *Server) collectAgyQuota(ctx context.Context) AgentQuota {
	if bin := findBin("agy", s.home); bin != "" {
		cmd := agyQuotaCommand(ctx, bin, "usage", "--json")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if ctx.Err() != nil {
			return AgentQuota{Kind: "agy", Status: "error", Note: "读取 Antigravity CLI 额度超时", UpdatedAt: time.Now()}
		}
		if err == nil {
			return parseAgyCLIQuota(stdout.Bytes())
		}
		diag := strings.ToLower(stderr.String() + "\n" + stdout.String())
		q := AgentQuota{Kind: "agy", Provider: "Google", Source: "cli", Status: "error", Note: "读取 Antigravity CLI 额度失败", UpdatedAt: time.Now()}
		switch {
		case strings.Contains(diag, "api key"), strings.Contains(diag, "api_key"):
			q.Status, q.Note = "api_key", "API Key 计费，无订阅额度窗口"
		case strings.Contains(diag, "not logged in"), strings.Contains(diag, "unauthenticated"):
			q.Status, q.Note = "unauthed", "此电脑的 Antigravity CLI 尚未登录"
		case strings.Contains(diag, "unknown command"), strings.Contains(diag, "unknown subcommand"), strings.Contains(diag, "flag provided but not defined"):
			// Older CLIs expose /usage only in print mode.
			legacy := agyQuotaCommand(ctx, bin, "-p", "/usage", "--output-format", "json")
			if data, err := legacy.Output(); err == nil {
				return parseAgyCLIQuota(data)
			}
			return s.collectAgyDesktopQuota(ctx)
		}
		return q
	}
	return s.collectAgyDesktopQuota(ctx)
}

type agyQuotaBucket struct {
	ID                string   `json:"bucketId"`
	DisplayName       string   `json:"displayName"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remainingFraction"`
	ResetTime         string   `json:"resetTime"`
	Disabled          bool     `json:"disabled"`
}

type agyQuotaGroup struct {
	DisplayName string           `json:"displayName"`
	Buckets     []agyQuotaBucket `json:"buckets"`
}

func parseAgyCLIQuota(data []byte) AgentQuota {
	q := AgentQuota{Kind: "agy", Provider: "Google", Status: "error", Source: "cli", UpdatedAt: time.Now(), Note: "Antigravity CLI 未返回额度明细"}
	var env struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID        string   `json:"id"`
						Name      string   `json:"name"`
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						Reset     string   `json:"reset_time"`
						Disabled  bool     `json:"disabled"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(data, &env) != nil || env.Status != "SUCCESS" || env.Command.Name != "usage" || len(env.Command.Data.Groups) == 0 {
		return q
	}
	var groups []agyQuotaGroup
	for _, g := range env.Command.Data.Groups {
		group := agyQuotaGroup{DisplayName: g.Name}
		for _, b := range g.Buckets {
			if b.Reset == "1970-01-01T00:00:00Z" {
				b.Reset = ""
			}
			group.Buckets = append(group.Buckets, agyQuotaBucket{ID: b.ID, DisplayName: b.Name, Window: b.Window, RemainingFraction: b.Remaining, ResetTime: b.Reset, Disabled: b.Disabled})
		}
		groups = append(groups, group)
	}
	q.Status, q.Note = "ok", ""
	return agySharedQuota(q, groups)
}

func (s *Server) collectAgyDesktopQuota(ctx context.Context) AgentQuota {
	q := AgentQuota{Kind: "agy", Provider: "Google", UpdatedAt: time.Now()}
	ls := agyDesktopServer()
	if ls == nil {
		q.Status = "offline_app"
		q.Note = "打开 Antigravity 桌面端后可读取实时模型配额"
		return q
	}

	// GetUserStatus supplies the plan and legacy model-level readings. The
	// summary used by /usage supplies the actual shared pools and windows.
	var status json.RawMessage
	var wg sync.WaitGroup
	wg.Go(func() {
		status, _ = ls.call(ctx, "GetUserStatus", map[string]any{
			"metadata": map[string]any{"ideName": "antigravity", "extensionName": "antigravity"},
		})
	})
	summary, _ := ls.call(ctx, "RetrieveUserQuotaSummary", struct{}{})
	wg.Wait()
	if len(status) == 0 && len(summary) == 0 {
		forgetAgyServer()
		q.Status = "offline_app"
		q.Note = "无法读取 Antigravity 语言服务状态"
		return q
	}
	return parseAgyQuota(status, summary)
}

func parseAgyQuota(status, summary json.RawMessage) AgentQuota {
	var info struct {
		UserStatus struct {
			PlanStatus struct {
				PlanInfo struct {
					PlanName string `json:"planName"`
				} `json:"planInfo"`
			} `json:"planStatus"`
			UserTier struct {
				Name string `json:"name"`
			} `json:"userTier"`
			G1Tier                 string `json:"g1Tier"`
			CascadeModelConfigData struct {
				ClientModelConfigs []agyModelConfig `json:"clientModelConfigs"`
			} `json:"cascadeModelConfigData"`
		} `json:"userStatus"`
	}
	_ = json.Unmarshal(status, &info)
	u := info.UserStatus
	q := AgentQuota{
		Kind: "agy", Provider: "Google", Source: "live", Status: "ok", UpdatedAt: time.Now(),
		Plan: firstNonEmpty(u.UserTier.Name, firstNonEmpty(u.PlanStatus.PlanInfo.PlanName, u.G1Tier)),
	}

	var usage struct {
		Response struct {
			Groups []agyQuotaGroup `json:"groups"`
		} `json:"response"`
	}
	if json.Unmarshal(summary, &usage) != nil || len(usage.Response.Groups) == 0 {
		q.Buckets = agyLegacyBuckets(u.CascadeModelConfigData.ClientModelConfigs)
		if len(q.Buckets) > 0 {
			q.Note = "仅取得逐模型额度，显示各组最低剩余。5 小时和每周明细暂不可用"
			if !slices.ContainsFunc(q.Buckets, func(b QuotaBucket) bool { return b.RemainingPct > 0 }) {
				q.Status = "exhausted"
			}
		} else {
			q.Status, q.Note = "error", "未获取到模型配额信息"
		}
		return q
	}

	return agySharedQuota(q, usage.Response.Groups)
}

func agySharedQuota(q AgentQuota, groups []agyQuotaGroup) AgentQuota {
	q.Source = agyQuotaSummarySource
	allGroupsExhausted := true
	var missing []string
	seen := make(map[string]bool)
	for _, group := range groups {
		groupName := group.DisplayName
		switch strings.ToLower(groupName) {
		case "gemini models":
			groupName = "Gemini"
		case "claude and gpt models":
			groupName = "Claude / GPT"
		}
		groupExhausted, hasActive, hasShort, hasWeekly := false, false, false, false
		for _, b := range group.Buckets {
			if b.Window == "weekly" {
				hasWeekly = true
			}
			if b.Disabled || b.ID == "" || seen[b.ID] {
				continue
			}
			hasActive = true
			mins := 0
			title := firstNonEmpty(b.DisplayName, firstNonEmpty(b.Window, b.ID))
			switch b.Window {
			case "5h":
				mins = 300
				hasShort = true
			case "weekly":
				mins = 10080
			}
			if mins > 0 {
				title = formatWindowLabel(mins, groupName)
			} else if groupName != "" {
				title = groupName + " · " + title
			}
			if b.RemainingFraction == nil {
				missing = append(missing, title)
				continue
			}
			seen[b.ID] = true
			pct := clampPct(*b.RemainingFraction * 100)
			q.Buckets = append(q.Buckets, QuotaBucket{
				ID: b.ID, Label: title, RemainingPct: pct, UsedPct: clampPct(100 - pct),
				WindowMins: mins, ResetsAt: b.ResetTime,
			})
			if *b.RemainingFraction == 0 {
				groupExhausted = true
			}
		}
		if hasShort && !hasWeekly {
			missing = append(missing, formatWindowLabel(10080, groupName))
		}
		if hasActive {
			allGroupsExhausted = allGroupsExhausted && groupExhausted
		}
	}
	if len(missing) > 0 {
		q.Note = strings.Join(missing, "、") + "暂未提供剩余比例"
	}
	if len(q.Buckets) == 0 {
		q.Status = "unsupported"
		q.Note = firstNonEmpty(q.Note, "未获取到可显示的额度百分比")
	} else if allGroupsExhausted {
		q.Status = "exhausted"
	}
	return q
}

// Older language servers expose just one percentage and reset per model;
// neither value identifies its time window. Keep the lowest reading (and
// its own reset time) within each known shared group.
func agyLegacyBuckets(configs []agyModelConfig) []QuotaBucket {
	var buckets []QuotaBucket
	index := make(map[string]int)
	for _, mc := range configs {
		if mc.QuotaInfo == nil || mc.QuotaInfo.RemainingFraction == nil {
			continue
		}
		label := strings.TrimSpace(mc.Label)
		if label == "" && mc.ModelOrAlias != nil {
			label = strings.TrimSpace(mc.ModelOrAlias.Model)
		}
		if label == "" {
			continue
		}
		group := label
		switch lower := strings.ToLower(label); {
		case strings.Contains(lower, "gemini"):
			group = "Gemini"
		case strings.Contains(lower, "claude"), strings.Contains(lower, "gpt"):
			group = "Claude / GPT"
		}
		pct := clampPct(*mc.QuotaInfo.RemainingFraction * 100)
		b := QuotaBucket{ID: "agy-legacy-" + group, Label: group, Model: label,
			RemainingPct: pct, UsedPct: clampPct(100 - pct), ResetsAt: mc.QuotaInfo.ResetTime}
		if idx, ok := index[group]; ok {
			if pct < buckets[idx].RemainingPct {
				buckets[idx] = b
			}
		} else {
			index[group] = len(buckets)
			buckets = append(buckets, b)
		}
	}
	return buckets
}

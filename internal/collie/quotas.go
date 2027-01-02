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
	AccountLabel string        `json:"account_label,omitempty"`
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
	"codex": 0,
	"agy":   1,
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
	if cur.AccountLabel != "" && !strings.EqualFold(cur.AccountLabel, prev.AccountLabel) {
		return cur
	}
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

	agents := s.fleet.localAgents(s.home, fresh)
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
	if s.fleet != nil && s.fleet.local != nil {
		name = s.fleet.local.Name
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
	if s.fleet != nil {
		for _, m := range s.fleet.Machines() {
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

	// Include Hub itself if it has local agents/engines or if there are no paired remote machines.
	hasLocalAgents := len(s.fleet.localAgents(s.home, false)) > 0
	includeHub := hasLocalAgents || len(paired) == 0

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
			mq.Relay = !hasLocalAgents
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
			if online && s.fleet != nil {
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
	ids := make(map[string]string, len(best))
	for key, b := range best {
		ids[key] = b.ID
	}
	return ids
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

const quotaLowHintThreshold = 30.0

// readCachedMachineQuota reads cached quota telemetry purely from memory
// without triggering any network, subprocess, or background refresh probes.
func (s *Server) readCachedMachineQuota(machineID string) (MachineQuota, bool) {
	if s == nil {
		return MachineQuota{}, false
	}
	key := firstNonEmpty(machineID, "hub")
	if s.dispatchQuota != nil {
		return s.dispatchQuota(key)
	}
	hubQuotaState.Lock()
	mq, ok := hubQuotaState.lastMap[key]
	hubQuotaState.Unlock()
	return mq, ok
}

func formatQuotaPct(pct float64) string {
	return strconv.FormatFloat(clampPct(pct), 'f', -1, 64) + "%"
}

func parseQuotaResetTime(resetsAt string) (time.Time, bool) {
	s := strings.TrimSpace(resetsAt)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Unix() <= 0 {
		return time.Time{}, false
	}
	return t, true
}

func formatQuotaResetTime(resetsAt string, windowMins int, loc *time.Location) string {
	t, ok := parseQuotaResetTime(resetsAt)
	if !ok {
		return ""
	}
	if loc == nil {
		loc = time.Local
	}
	local := t.In(loc)
	if windowMins > 1440 {
		return local.Format("01-02 15:04")
	}
	return local.Format("15:04")
}

func formatQuotaOutTag(resetsAt string, windowMins int, loc *time.Location) string {
	if ts := formatQuotaResetTime(resetsAt, windowMins, loc); ts != "" {
		return "[OUT " + ts + "]"
	}
	return "[OUT]"
}

func formatQuotaBucketToken(b QuotaBucket, prefix string, loc *time.Location) string {
	pct := clampPct(b.RemainingPct)
	if pct <= 0 {
		return prefix + "0%" + formatQuotaOutTag(b.ResetsAt, b.WindowMins, loc)
	}
	pctStr := formatQuotaPct(pct)
	if pct < quotaLowHintThreshold {
		if ts := formatQuotaResetTime(b.ResetsAt, b.WindowMins, loc); ts != "" {
			return prefix + pctStr + "(reset " + ts + ")"
		}
	}
	return prefix + pctStr
}

func isQuotaSnapshotExpired(mq MachineQuota, a AgentQuota, now time.Time) bool {
	at := a.UpdatedAt
	if at.IsZero() {
		at = mq.UpdatedAt
	}
	return !at.IsZero() && (now.Sub(at) > quotaStaleMaxAge || at.Sub(now) > time.Minute)
}

func pickCodexMainBucket(a AgentQuota, model string) *QuotaBucket {
	if model != "" {
		if b := quotaSummaryBucket(a, model); b != nil {
			return b
		}
	}
	var cands []int
	for i, b := range a.Buckets {
		pool := strings.TrimSuffix(strings.TrimSuffix(b.ID, "-primary"), "-secondary")
		if pool == "codex" || b.ID == "primary" || b.ID == "secondary" {
			cands = append(cands, i)
		}
	}
	if len(cands) == 0 {
		for i, b := range a.Buckets {
			if b.Model == "" {
				cands = append(cands, i)
			}
		}
	}
	if len(cands) == 0 {
		cands = make([]int, len(a.Buckets))
		for i := range a.Buckets {
			cands[i] = i
		}
	}
	bestIdx := cands[0]
	for _, idx := range cands[1:] {
		cand, best := a.Buckets[idx], a.Buckets[bestIdx]
		cp, bp := clampPct(cand.RemainingPct), clampPct(best.RemainingPct)
		if cp < bp {
			bestIdx = idx
			continue
		}
		if cp != bp {
			continue
		}
		if cp <= 0 {
			ct, cok := parseQuotaResetTime(cand.ResetsAt)
			bt, bok := parseQuotaResetTime(best.ResetsAt)
			if cok && (!bok || ct.After(bt)) {
				bestIdx = idx
			}
			continue
		}
		switch {
		case cand.WindowMins > 0 && best.WindowMins > 0 && cand.WindowMins < best.WindowMins:
			bestIdx = idx
		case cand.WindowMins > 0 && best.WindowMins == 0:
			bestIdx = idx
		case cand.WindowMins == best.WindowMins && strings.TrimSpace(cand.ResetsAt) != "" && strings.TrimSpace(best.ResetsAt) == "":
			bestIdx = idx
		}
	}
	return &a.Buckets[bestIdx]
}

func formatAgyQuotaCompact(a AgentQuota, model string, loc *time.Location) string {
	if model != "" {
		if b := quotaSummaryBucket(a, model); b != nil {
			return formatQuotaBucketToken(*b, "", loc)
		}
	}
	var gemShort, gemWeekly, gemLegacy *QuotaBucket
	var tpShort, tpWeekly, tpLegacy *QuotaBucket
	var other *QuotaBucket

	pick := func(slot **QuotaBucket, idx int) {
		cand := &a.Buckets[idx]
		if *slot == nil {
			*slot = cand
			return
		}
		cp, bp := clampPct(cand.RemainingPct), clampPct((*slot).RemainingPct)
		if cp < bp || (cp == bp && strings.TrimSpace(cand.ResetsAt) != "" && strings.TrimSpace((*slot).ResetsAt) == "") {
			*slot = cand
		}
	}

	for i := range a.Buckets {
		b := a.Buckets[i]
		id := strings.ToLower(b.ID)
		label := strings.ToLower(b.Label)
		isWeekly := b.WindowMins >= 10080 || strings.Contains(id, "weekly") || strings.Contains(label, "每周") || strings.Contains(label, "weekly")
		isShort := (b.WindowMins > 0 && b.WindowMins < 10080) || strings.Contains(id, "5h") || strings.Contains(label, "5 小时") || strings.Contains(label, "5h")

		switch {
		case strings.HasPrefix(id, "gemini") || strings.Contains(label, "gemini"):
			if isWeekly {
				pick(&gemWeekly, i)
			} else if isShort {
				pick(&gemShort, i)
			} else {
				pick(&gemLegacy, i)
			}
		case strings.HasPrefix(id, "3p") || strings.Contains(label, "claude") || strings.Contains(label, "gpt"):
			if isWeekly {
				pick(&tpWeekly, i)
			} else if isShort {
				pick(&tpShort, i)
			} else {
				pick(&tpLegacy, i)
			}
		default:
			pick(&other, i)
		}
	}

	formatGroup := func(short, weekly, legacy *QuotaBucket) string {
		if short != nil || weekly != nil {
			var parts []string
			if short != nil {
				parts = append(parts, formatQuotaBucketToken(*short, "", loc))
			}
			if weekly != nil {
				parts = append(parts, formatQuotaBucketToken(*weekly, "w", loc))
			}
			return strings.Join(parts, "/")
		}
		if legacy != nil {
			return formatQuotaBucketToken(*legacy, "", loc)
		}
		return ""
	}

	main := formatGroup(gemShort, gemWeekly, gemLegacy)
	tp := formatGroup(tpShort, tpWeekly, tpLegacy)
	tpConstrained := (tpShort != nil && clampPct(tpShort.RemainingPct) < quotaLowHintThreshold) ||
		(tpWeekly != nil && clampPct(tpWeekly.RemainingPct) < quotaLowHintThreshold) ||
		(tpLegacy != nil && clampPct(tpLegacy.RemainingPct) < quotaLowHintThreshold)

	if main == "" {
		if tp != "" {
			main = "3p:" + tp
		} else if other != nil {
			main = formatQuotaBucketToken(*other, "", loc)
		}
	} else if tp != "" && tpConstrained {
		main += "(3p:" + tp + ")"
	}
	if a.Status == "exhausted" {
		if main == "" {
			return "[OUT]"
		}
		if !strings.Contains(main, "[OUT") {
			return main + "[OUT]"
		}
	}
	return main
}

func formatAgentQuotaValue(mq MachineQuota, a AgentQuota, model string, now time.Time, loc *time.Location) string {
	if a.Kind == "" {
		return ""
	}
	switch a.Status {
	case "unsupported", "offline_machine", "error", "offline_app", "":
		return ""
	}
	if isQuotaSnapshotExpired(mq, a, now) {
		return ""
	}
	if a.BalanceOK != nil && !*a.BalanceOK {
		if a.Balance != "" {
			return fmt.Sprintf("UNAVAILABLE(%s)", a.Balance)
		}
		return "[OUT]"
	}
	if a.Status == "api_key" {
		return "api_key"
	}
	if a.Status == "unauthed" {
		return "unauthed"
	}
	if a.Kind == "agy" && len(a.Buckets) > 0 {
		if v := formatAgyQuotaCompact(a, model, loc); v != "" {
			return v
		}
	}
	if len(a.Buckets) > 0 {
		if b := pickCodexMainBucket(a, model); b != nil {
			v := formatQuotaBucketToken(*b, "", loc)
			if a.Status == "exhausted" && !strings.Contains(v, "[OUT") {
				v += formatQuotaOutTag(b.ResetsAt, b.WindowMins, loc)
			}
			return v
		}
	}
	if a.Status == "exhausted" {
		if a.Balance != "" {
			return fmt.Sprintf("UNAVAILABLE(%s)", a.Balance)
		}
		return "[OUT]"
	}
	if a.Balance != "" {
		return strings.ReplaceAll(a.Balance, " ", "")
	}
	return ""
}

func formatMachineQuotaBrief(mq MachineQuota, models map[string]string, now time.Time, loc *time.Location) string {
	var parts []string
	for _, a := range mq.Agents {
		if v := formatAgentQuotaValue(mq, a, models[a.Kind], now, loc); v != "" {
			parts = append(parts, a.Kind+"="+v)
		}
	}
	return strings.Join(parts, ",")
}

// machineQuotaBrief formats a compact one-line quota summary for `collie list`
// so Collie's Router sees live remaining quotas and arrears before dispatching.
func (s *Server) machineQuotaBrief(machineID string, models map[string]string) string {
	if s == nil {
		return ""
	}
	if s.dispatchQuota == nil {
		s.ensureQuotaWarmAsync()
	}
	mq, ok := s.readCachedMachineQuota(machineID)
	if !ok || len(mq.Agents) == 0 {
		return ""
	}
	return formatMachineQuotaBrief(mq, models, time.Now(), time.Local)
}

func (s *Server) formatOnlineQuotasSummary(now time.Time, loc *time.Location) string {
	if s == nil || s.fleet == nil {
		return ""
	}
	machines := s.fleet.Machines()
	online := make([]Machine, 0, len(machines))
	labelCount := make(map[string]int, len(machines))
	for _, m := range machines {
		if !m.Online {
			continue
		}
		online = append(online, m)
		label := "hub"
		if !m.Local {
			label = firstNonEmpty(strings.TrimSpace(m.Name), m.ID)
		}
		labelCount[label]++
	}
	var parts []string
	for _, m := range online {
		mq, ok := s.readCachedMachineQuota(m.ID)
		if !ok || len(mq.Agents) == 0 {
			continue
		}
		brief := formatMachineQuotaBrief(mq, nil, now, loc)
		if brief == "" {
			continue
		}
		label := "hub"
		if !m.Local {
			label = firstNonEmpty(strings.TrimSpace(m.Name), m.ID)
			if labelCount[label] > 1 && m.ID != "" && label != m.ID {
				label = label + "(" + m.ID + ")"
			}
		}
		parts = append(parts, label+": "+brief)
	}
	return strings.Join(parts, " | ")
}

func (s *Server) cachedOnlineQuotasSummary() string {
	return s.formatOnlineQuotasSummary(time.Now(), time.Local)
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
	if rdb := sp.readDB(); rdb != nil {
		if rdb.QueryRow(`SELECT v FROM kv WHERE k='quota_alerts_sent'`).Scan(&raw) == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &sent)
		}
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
			agLabel := map[string]string{"codex": "Codex", "agy": "Antigravity"}[a.Kind]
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
	client, err := s.fleet.Client(machine)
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
	for i := range mq.Agents {
		mq.Agents[i].AccountLabel = quotaEmail(mq.Agents[i].AccountLabel)
	}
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
	raw := s.readCodexRateLimitsRPC(ctx)
	var auth struct {
		APIKey string          `json:"OPENAI_API_KEY"`
		Tokens json.RawMessage `json:"tokens"`
	}
	data, err := os.ReadFile(filepath.Join(codexHome, "auth.json"))
	hasAuth := err == nil && json.Unmarshal(data, &auth) == nil
	apiKey := hasAuth && strings.TrimSpace(auth.APIKey) != ""
	if hasAuth && !apiKey {
		q.AccountLabel = codexQuotaEmail(auth.Tokens)
	}
	if len(raw) > 0 {
		if parsed, ok := parseCodexRateLimitsResponse(raw); ok {
			parsed.AccountLabel = q.AccountLabel
			parsed.Source = "live"
			parsed.UpdatedAt = time.Now()
			return parsed
		}
	}

	// 2. Fallback: scan latest rollout-*.jsonl in ~/.codex/sessions for `rate_limits`.
	if snap, ts, ok := readLatestCodexRolloutRateLimits(codexHome); ok {
		out := buildCodexQuotaFromSnapshots([]codexRateSnapshot{snap}, nil, 0)
		out.AccountLabel = q.AccountLabel
		out.Source = "session_log"
		if !ts.IsZero() {
			out.UpdatedAt = ts
		} else {
			out.UpdatedAt = time.Now()
		}
		return out
	}

	// 3. Distinguish a failed subscription probe from API-key and logged-out modes.
	if hasAuth && !apiKey && len(auth.Tokens) > 2 && string(auth.Tokens) != "null" {
		q.Status = "error"
		q.Note = "暂时无法连接 Codex 用量服务"
		return q
	}
	if apiKey || os.Getenv("OPENAI_API_KEY") != "" {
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

	bin := s.fleet.findBin("codex", s.home)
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

// ---------------------------------------------------------------- 2. Antigravity Quota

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
	cmd.Env = agyProbeEnv()
	hideCmd(cmd)
	cmd.WaitDelay = 500 * time.Millisecond
	return cmd
}

func (s *Server) collectAgyQuota(ctx context.Context) AgentQuota {
	if bin := s.fleet.findBin("agy", s.home); bin != "" {
		stdout, err := s.runAgyProbe(ctx, bin, "usage", "--json")
		legacy := err == errAgyLegacy
		if legacy {
			// Older CLIs expose /usage only in print mode.
			stdout, err = s.runAgyProbe(ctx, bin, "-p", "/usage", "--output-format", "json")
		}
		q := AgentQuota{Kind: "agy", Provider: "Google", Source: "cli", Status: "error", Note: "读取 Antigravity CLI 额度失败", UpdatedAt: time.Now()}
		switch {
		case err == errAgyVerify:
			q.Status, q.Note = "unauthed", "此电脑的 Antigravity 账号需要完成 Google 浏览器验证（请在本机运行 agy 完成验证）"
		case err == errAgyLogin:
			q.Status, q.Note = "unauthed", "此电脑的 Antigravity CLI 尚未登录"
		case err == context.DeadlineExceeded || ctx.Err() != nil:
			q.Note = "读取 Antigravity CLI 额度超时"
		case err == nil:
			q = parseAgyCLIQuota(stdout)
		case err == errAgyAPIKey:
			q.Status, q.Note = "api_key", "API Key 计费，无订阅额度窗口"
		case legacy:
			return s.collectAgyDesktopQuota(ctx)
		}
		if q.Status != "api_key" && q.Status != "unauthed" {
			q.AccountLabel = s.agyCLIAccountLabel()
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
			Email      string `json:"email"`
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
	statusErr := json.Unmarshal(status, &info)
	u := info.UserStatus
	q := AgentQuota{
		Kind: "agy", Provider: "Google", Source: "live", Status: "ok", UpdatedAt: time.Now(),
		Plan: firstNonEmpty(u.UserTier.Name, firstNonEmpty(u.PlanStatus.PlanInfo.PlanName, u.G1Tier)),
	}
	if statusErr == nil {
		q.AccountLabel = quotaEmail(u.Email)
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

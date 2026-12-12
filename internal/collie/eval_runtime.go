package collie

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// Flush samples span the successful state transaction, including time spent
// waiting for SQLite. The ring belongs to this Super and resets on restart.
type flushHistory struct {
	mu      sync.Mutex
	samples [256]struct {
		at       int64
		duration time.Duration
	}
	next int
}

func (h *flushHistory) record(at time.Time, d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.samples[h.next].at = at.UnixMilli()
	h.samples[h.next].duration = d
	h.next = (h.next + 1) % len(h.samples)
}

func (h *flushHistory) snapshot(since int64) []time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []time.Duration
	for i := range h.samples {
		v := h.samples[(h.next+i)%len(h.samples)]
		if v.at != 0 && v.at >= since {
			out = append(out, v.duration)
		}
	}
	return out
}

// Only the last seven days need timestamps. The all-time counter survives
// pruning and has the same process lifetime as the tunnel registry.
type tunnelHistory struct {
	total, reconnects int
	recent            []tunnelSample
}

type tunnelSample struct {
	at               int64
	reconnectsBefore int
}

func (h *tunnelHistory) record(at time.Time, reconnect bool) {
	h.total++
	cut := at.Add(-7 * 24 * time.Hour).UnixMilli()
	i := sort.Search(len(h.recent), func(i int) bool { return h.recent[i].at >= cut })
	h.recent = append(h.recent[i:], tunnelSample{at.UnixMilli(), h.reconnects})
	if reconnect {
		h.reconnects++
	}
}

func (h *tunnelHistory) counts(since int64) (connections, reconnects int) {
	if since == 0 {
		return h.total, h.reconnects
	}
	i := sort.Search(len(h.recent), func(i int) bool { return h.recent[i].at >= since })
	if i == len(h.recent) {
		return 0, 0
	}
	return len(h.recent) - i, h.reconnects - h.recent[i].reconnectsBefore
}

func (s *Server) addRuntime(r *evalReport, since int64) {
	online, total, connections, reconnects := 0, 0, 0, 0
	if s.herdr != nil {
		for _, m := range s.allMachines() {
			if !m.Local && m.isWindows() {
				total++
				if m.Online {
					online++
				}
			}
		}
		s.herdr.mu.RLock()
		connections, reconnects = s.herdr.winConnections.counts(since)
		s.herdr.mu.RUnlock()
	}
	r.add(1, percentMetric("win_online_pct", "Windows 节点当前在线率", "分母为已知 Windows 节点，检查离线节点的 collie node 服务与 Hub 连通性。", online, total), "")
	samples := connections
	r.add(1, metric("win_connections", "Windows 隧道连接次数", "观察值", "当前 Hub 进程在窗口内成功建立的 Windows 隧道（含重连）。", float64(connections), fmt.Sprint(connections), "ok", samples), "")
	r.add(1, metric("win_reconnects", "Windows 隧道重连次数", "= 0", "检查窗口内的隧道断开及重连日志，计数从 Hub 启动起。", float64(reconnects), fmt.Sprint(reconnects), upperStatus(float64(reconnects), 1, 5), samples), "")
	times := s.sup.flushTimes.snapshot(since)
	var last, p95 time.Duration
	if len(times) > 0 {
		last = times[len(times)-1]
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		p95 = times[rank(len(times), 0.95)]
	}
	for _, v := range []struct {
		id, label string
		d         time.Duration
	}{
		{"sqlite_flush_last_ms", "SQLite 最近刷盘耗时", last}, {"sqlite_flush_p95_ms", "SQLite 刷盘 P95 耗时", p95},
	} {
		ms := float64(v.d) / float64(time.Millisecond)
		r.add(1, metric(v.id, v.label, "<20ms", "取窗口内最近 256 次状态事务，检查 herd.db 的锁等待和磁盘写入延迟。", ms, fmt.Sprintf("%.2fms", ms), upperStatus(ms, 20, 100), len(times)), "")
	}
	if l := s.sup.ledger; l != nil {
		l.pages.Lock()
		pages, gaps := l.pages.committed, l.pages.truncated
		l.pages.Unlock()
		r.add(1, countMetric("engine_truncations", "引擎事件截断次数", "已提交页报告游标缺段，非工具正文缩略。", gaps, pages, 3), "")
	}
	sse := s.activeSSE.Load()
	r.add(1, metric("sse_active", "SSE 活跃连接数", "观察值", "当前 Hub 上已建立的事件流（含转发），可对照打开的客户端。", float64(sse), fmt.Sprint(sse), "ok", 1), "")
}

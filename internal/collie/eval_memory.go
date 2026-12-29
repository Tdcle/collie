package collie

import (
	"fmt"
)

func (r *evalReport) memoryMetrics(upfrontBytes int64) {
	var upPct float64
	upSamples := 0
	upStatus := "ok"
	if upfrontBytes > 0 {
		upSamples = 1
		upPct = 100 * float64(upfrontBytes) / float64(upFrontBudget)
		if upPct > 100 {
			upStatus = "crit"
		} else if upPct > 85 {
			upStatus = "warn"
		}
	}
	r.add(2, metric(
		"memory_upfront_pct",
		"主脑常驻记忆水位",
		"≤100%",
		"常驻文件（instructions.md、notes/index.md、在途任务索引）占 12 KiB 预算比例。",
		upPct,
		fmt.Sprintf("%.1f%% (%.1f/%.0f KiB)", upPct, float64(upfrontBytes)/1024, float64(upFrontBudget)/1024),
		upStatus,
		upSamples,
	), "")

	h := r.Utility.Handover
	var hPct float64
	if h.N > 0 {
		hPct = 100 * float64(h.Bad) / float64(h.N)
	}
	hStatus := "ok"
	if h.Bad > 0 {
		if hPct >= 20 {
			hStatus = "crit"
		} else {
			hStatus = "warn"
		}
	}
	r.add(2, metric(
		"memory_handover_fail_pct",
		"交接失效率",
		"= 0%",
		"主脑会话轮转交接后前两轮发生异常或重试的比例。",
		hPct,
		fmt.Sprintf("%.1f%% (%d/%d)", hPct, h.Bad, h.N),
		hStatus,
		h.N,
	), "")

	z := r.Utility.Zombie30
	var zPct float64
	if z.N > 0 {
		zPct = 100 * float64(z.Bad) / float64(z.N)
	}
	zStatus := "ok"
	if zPct >= 20 {
		zStatus = "warn"
	}
	r.add(2, metric(
		"memory_zombie_notes_pct",
		"僵尸笔记率（30 天）",
		"<20%",
		"连续存在满 30 天且近 30 天未被主脑读取的专题笔记占比。",
		zPct,
		fmt.Sprintf("%.1f%% (%d/%d)", zPct, z.Bad, z.N),
		zStatus,
		z.N,
	), "")
}

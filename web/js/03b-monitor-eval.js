  const EVAL_OVERALL_META = {
    healthy: { cls: "ok", label: "健康" },
    warn: { cls: "warn", label: "告警" },
    crit: { cls: "crit", label: "严重" },
    idle: { cls: "nodata", label: "暂无样本" },
  };
  const EVAL_STATUS_META = {
    ok: { cls: "ok", label: "正常" },
    warn: { cls: "warn", label: "告警" },
    crit: { cls: "crit", label: "严重" },
    nodata: { cls: "nodata", label: "暂无样本" },
  };
  const EVAL_WINDOWS = [["24h", "24h"], ["7d", "7d"], ["all", "全部"]];
  const EVAL_WIN_LABELS = { "24h": "近 24 小时", "7d": "近 7 天", "all": "全部记录" };
  const EVAL_DIAG_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9z"/><path d="M19 16l.8 2.2L22 19l-2.2.8L19 22l-.8-2.2L16 19l2.2-.8z"/></svg>';

  function evalSig(r, win = evalWindow) {
    const openKeys = evalOpenIssueKeys ? [...evalOpenIssueKeys].sort().join(",") : "";
    return [win, evalIssuesExpanded ? "1" : "0", openKeys, JSON.stringify(r || null)].join("|");
  }
  function renderEvalDOM(r, win = evalWindow) {
    const body = $("#panel-body");
    if (!body || !r) return;
    evalLastData = r;
    const sig = evalSig(r, win);
    if (sig !== body._evalSig) {
      body._evalSig = sig;
      body.innerHTML = evalHTML(r);
    }
  }

  function monFmtBytes(n) {
    const v = Number(n) || 0;
    if (v >= 1073741824) return (v / 1073741824).toFixed(2) + " GB";
    if (v >= 1048576) return (v / 1048576).toFixed(1) + " MB";
    if (v >= 1024) return (v / 1024).toFixed(1) + " KB";
    return v + " B";
  }
  function monUptime(startedAt) {
    if (!startedAt) return "";
    const sec = Math.max(0, Math.floor((Date.now() - new Date(startedAt).getTime()) / 1000));
    const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
    if (d > 0) return `已运行 ${d}天 ${h}时`;
    if (h > 0) return `已运行 ${h}时 ${m}分`;
    return `已运行 ${Math.max(1, m)}分`;
  }
  function monRingSVG(pct, cls) {
    const r = 13, c = 2 * Math.PI * r;
    const clamped = pct == null ? 0 : Math.max(0, Math.min(100, Number(pct) || 0));
    const dash = pct == null ? 0 : (c * clamped) / 100;
    return `<svg class="mon-ring is-${cls || "nodata"}" viewBox="0 0 32 32" aria-hidden="true">
      <circle class="mon-ring-bg" cx="16" cy="16" r="${r}"/>
      <circle class="mon-ring-fg" cx="16" cy="16" r="${r}" stroke-dasharray="${dash.toFixed(1)} ${c.toFixed(1)}" transform="rotate(-90 16 16)"/>
    </svg>`;
  }
  function monSparkSVG(vals, cls) {
    const arr = (vals || []).map((v) => Math.max(0, Number(v) || 0));
    const nonZero = arr.filter((v) => v > 0);
    if (!arr.length || !nonZero.length) {
      return `<svg class="mon-spark is-nodata" viewBox="0 0 60 22" aria-hidden="true"><line x1="2" y1="15" x2="58" y2="15" stroke="currentColor" stroke-width="1.4" stroke-dasharray="2 3" opacity=".35"/></svg>`;
    }
    const max = Math.max(...arr, 1);
    const step = arr.length > 1 ? 54 / (arr.length - 1) : 0;
    const pts = arr.map((v, i) => [3 + i * step, 19 - (v / max) * 15]);
    const line = pts.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(" ");
    const area = `M3,20 ${pts.map(([x, y]) => `L${x.toFixed(1)},${y.toFixed(1)}`).join(" ")} L${pts[pts.length - 1][0].toFixed(1)},20 Z`;
    const last = pts[pts.length - 1];
    return `<svg class="mon-spark is-${cls || "ok"}" viewBox="0 0 60 22" aria-hidden="true">
      <path class="mon-spark-area" d="${area}"/>
      <polyline class="mon-spark-line" points="${line}" fill="none"/>
      <circle class="mon-spark-dot" cx="${last[0].toFixed(1)}" cy="${last[1].toFixed(1)}" r="2"/>
    </svg>`;
  }
  function monSmoothPath(pts) {
    if (!pts.length) return "";
    if (pts.length === 1) return `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`;
    let d = `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`;
    for (let i = 0; i < pts.length - 1; i++) {
      const p0 = pts[Math.max(0, i - 1)], p1 = pts[i], p2 = pts[i + 1], p3 = pts[Math.min(pts.length - 1, i + 2)];
      const minY = Math.min(p1[1], p2[1]), maxY = Math.max(p1[1], p2[1]);
      const clampY = (y) => Math.max(minY, Math.min(maxY, y));
      const cp1x = p1[0] + (p2[0] - p0[0]) / 6;
      const cp1y = clampY(p1[1] + (p2[1] - p0[1]) / 6);
      const cp2x = p2[0] - (p3[0] - p1[0]) / 6;
      const cp2y = clampY(p2[1] - (p3[1] - p1[1]) / 6);
      d += ` C${cp1x.toFixed(1)},${cp1y.toFixed(1)} ${cp2x.toFixed(1)},${cp2y.toFixed(1)} ${p2[0].toFixed(1)},${p2[1].toFixed(1)}`;
    }
    return d;
  }
  function monTrendLineSVG(buckets) {
    const list = Array.isArray(buckets) ? buckets : [];
    const maxV = Math.max(...list.map((b) => Number(b.total) || 0), 0);
    if (!list.length || maxV === 0) {
      return `<div class="mon-chart-empty">当前窗口暂无任务趋势样本</div>`;
    }
    const W = 380, H = 128, padL = 26, padR = 14, padT = 12, padB = 22;
    const plotW = W - padL - padR, plotH = H - padT - padB;
    const stepX = list.length > 1 ? plotW / (list.length - 1) : 0;
    const yAt = (v) => padT + plotH * (1 - (Number(v) || 0) / maxV);
    const xAt = (i) => list.length > 1 ? padL + i * stepX : padL + plotW / 2;

    const midV = Math.round(maxV / 2);
    const ticks = midV > 0 && midV < maxV ? [0, midV, maxV] : [0, maxV];
    const gridLines = ticks.map((v) => {
      const y = yAt(v).toFixed(1);
      return `<line class="mon-grid-line" x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}"/>
        <text class="mon-axis-lbl" x="${padL - 6}" y="${(Number(y) + 3).toFixed(1)}" text-anchor="end">${v}</text>`;
    }).join("");

    const totPts = list.map((b, i) => [xAt(i), yAt(b.total)]);
    const failPts = list.map((b, i) => [xAt(i), yAt(b.failed)]);
    const totPath = monSmoothPath(totPts);
    const failPath = monSmoothPath(failPts);
    const baseY = (padT + plotH).toFixed(1);
    const areaPath = `${totPath} L${totPts[totPts.length - 1][0].toFixed(1)},${baseY} L${totPts[0][0].toFixed(1)},${baseY} Z`;
    const hasFail = list.some((b) => (Number(b.failed) || 0) > 0);

    const xLabels = list.map((b, i) => {
      const show = list.length <= 7 || i === 0 || i === list.length - 1 || (i % 3 === 0 && i < list.length - 2);
      if (!show) return "";
      const anchor = i === 0 ? "start" : (i === list.length - 1 ? "end" : "middle");
      return `<text class="mon-axis-lbl" x="${xAt(i).toFixed(1)}" y="${H - 5}" text-anchor="${anchor}">${esc(b.label || "")}</text>`;
    }).join("");

    const slotW = list.length > 1 ? stepX : plotW;
    const dotsAndHits = list.map((b, i) => {
      const tot = Number(b.total) || 0, comp = Number(b.completed) || 0, fail = Number(b.failed) || 0, canc = Number(b.cancelled) || 0;
      const p95 = Number(b.p95_ms) || 0;
      const x = xAt(i);
      const hx = Math.max(padL - 6, x - slotW / 2);
      const hw = Math.min(W - padR + 6 - hx, slotW);
      const rows = [
        `总任务|${tot}|sig`,
        `已完成|${comp}|ok`,
        fail > 0 ? `故障/中断|${fail}|err` : "",
        canc > 0 ? `已取消|${canc}|muted` : "",
        p95 > 0 ? `投递 P95|${(p95 / 1000).toFixed(2)}s|` : "",
      ].filter(Boolean).join(";");
      return `<g>
        <circle class="mon-pt is-sig${tot === 0 ? " is-zero" : ""}" data-mon-pt="${i}" cx="${x.toFixed(1)}" cy="${yAt(tot).toFixed(1)}" r="2.6"/>
        ${hasFail ? `<circle class="mon-pt is-err${fail === 0 ? " is-zero" : ""}" data-mon-pt="${i}" cx="${x.toFixed(1)}" cy="${yAt(fail).toFixed(1)}" r="2.4"/>` : ""}
        <rect class="mon-hit" x="${hx.toFixed(1)}" y="${padT}" width="${Math.max(8, hw).toFixed(1)}" height="${plotH}" data-mon-idx="${i}" data-mon-x="${x.toFixed(1)}" data-mon-tip-title="${esc(b.label || "")}" data-mon-tip-rows="${esc(rows)}"/>
      </g>`;
    }).join("");

    return `<svg class="mon-line-svg" viewBox="0 0 ${W} ${H}" role="img" aria-label="任务吞吐与故障折线图">
      <defs>
        <linearGradient id="mon-area-grad" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="var(--mc-primary)" stop-opacity=".16"/>
          <stop offset="100%" stop-color="var(--mc-primary)" stop-opacity="0"/>
        </linearGradient>
      </defs>
      ${gridLines}
      <line class="mon-crosshair" x1="0" y1="${padT}" x2="0" y2="${baseY}" hidden/>
      <path class="mon-area" d="${areaPath}"/>
      <path class="mon-line is-sig" d="${totPath}"/>
      ${hasFail ? `<path class="mon-line is-err" d="${failPath}"/>` : ""}
      ${dotsAndHits}
      ${xLabels}
    </svg>
    <div class="mon-legend mon-legend-line">
      <span class="mon-leg-item"><i class="mon-leg-dot is-sig"></i>总任务</span>
      <span class="mon-leg-item"><i class="mon-leg-dot is-err"></i>故障/中断</span>
    </div>`;
  }

  function groupExploreByDay(explore) {
    const raw = Array.isArray(explore) ? explore : [];
    const byDay = new Map();
    for (const row of raw) {
      if (!row || !row.day) continue;
      const day = String(row.day).trim();
      if (!day) continue;
      const n = Math.max(0, Number(row.n) || 0);
      const p50 = Number(row.p50);
      const p90 = Number(row.p90);
      if (!Number.isFinite(p50) && !Number.isFinite(p90)) continue;
      let bucket = byDay.get(day);
      if (!bucket) {
        bucket = { day, n: 0, w50: 0, w90: 0, s50: 0, s90: 0, c50: 0, c90: 0, rows: [] };
        byDay.set(day, bucket);
      }
      bucket.n += n;
      if (Number.isFinite(p50)) { bucket.w50 += p50 * n; bucket.s50 += p50; bucket.c50++; }
      if (Number.isFinite(p90)) { bucket.w90 += p90 * n; bucket.s90 += p90; bucket.c90++; }
      bucket.rows.push({
        project: String(row.project || "默认").trim() || "默认",
        p50: Number.isFinite(p50) ? p50 : null,
        p90: Number.isFinite(p90) ? p90 : null,
        n,
      });
    }
    return [...byDay.values()]
      .sort((a, b) => a.day.localeCompare(b.day))
      .map((b) => ({
        day: b.day,
        n: b.n,
        p50: b.c50 ? (b.n > 0 ? b.w50 / b.n : b.s50 / b.c50) : 0,
        p90: b.c90 ? (b.n > 0 ? b.w90 / b.n : b.s90 / b.c90) : 0,
        rows: b.rows,
      }));
  }
  function fmtExploreStep(v) {
    if (v == null || !Number.isFinite(Number(v))) return "—";
    const num = Number(v);
    return Number.isInteger(num) ? String(num) : num.toFixed(1).replace(/\.0$/, "");
  }
  function monExploreTrendSVG(explore) {
    const days = groupExploreByDay(explore).filter((d) => d.n > 0);
    if (!days.length) {
      return `<div class="mon-chart-empty">当前窗口暂无探索步数样本</div>`;
    }
    const maxV = Math.max(...days.map((d) => Math.max(d.p50, d.p90)), 1);
    const W = 360, H = 112, padL = 26, padR = 14, padT = 10, padB = 22;
    const plotW = W - padL - padR, plotH = H - padT - padB;
    const stepX = days.length > 1 ? plotW / (days.length - 1) : 0;
    const yAt = (v) => padT + plotH * (1 - Math.max(0, Number(v) || 0) / maxV);
    const xAt = (i) => days.length > 1 ? padL + i * stepX : padL + plotW / 2;

    const topTick = Math.ceil(maxV);
    const midTick = Math.round(topTick / 2);
    const ticks = midTick > 0 && midTick < topTick ? [0, midTick, topTick] : [0, topTick];
    const gridLines = ticks.map((v) => {
      const y = yAt(v).toFixed(1);
      return `<line class="mon-grid-line" x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}"/>
        <text class="mon-axis-lbl" x="${padL - 6}" y="${(Number(y) + 3).toFixed(1)}" text-anchor="end">${v}</text>`;
    }).join("");

    const p50Pts = days.map((d, i) => [xAt(i), yAt(d.p50)]);
    const p90Pts = days.map((d, i) => [xAt(i), yAt(d.p90)]);
    const p50Path = monSmoothPath(p50Pts);
    const p90Path = monSmoothPath(p90Pts);
    const baseY = (padT + plotH).toFixed(1);
    const areaPath = days.length > 1
      ? `${p50Path} L${p50Pts[p50Pts.length - 1][0].toFixed(1)},${baseY} L${p50Pts[0][0].toFixed(1)},${baseY} Z`
      : "";

    const xLabels = days.map((d, i) => {
      const show = days.length <= 7 || i === 0 || i === days.length - 1 || (i % Math.ceil(days.length / 5) === 0);
      if (!show) return "";
      const anchor = days.length === 1 ? "middle" : (i === 0 ? "start" : (i === days.length - 1 ? "end" : "middle"));
      const shortDay = /^\d{4}-\d{2}-\d{2}$/.test(d.day) ? d.day.slice(5) : d.day;
      return `<text class="mon-axis-lbl" x="${xAt(i).toFixed(1)}" y="${H - 5}" text-anchor="${anchor}">${esc(shortDay)}</text>`;
    }).join("");

    const slotW = days.length > 1 ? stepX : plotW;
    const dotsAndHits = days.map((d, i) => {
      const x = xAt(i);
      const hx = Math.max(padL - 6, x - slotW / 2);
      const hw = Math.min(W - padR + 6 - hx, slotW);
      const projRows = d.rows.slice(0, 4).map((pr) =>
        `${pr.project.replace(/[|;]/g, " ")}|${fmtExploreStep(pr.p50)}/${fmtExploreStep(pr.p90)} (n=${pr.n})|`
      );
      const tipRows = [
        `P50 中位|${fmtExploreStep(d.p50)} 步|sig`,
        `P90 分位|${fmtExploreStep(d.p90)} 步|warn`,
        `样本总数|${d.n}|`,
        ...projRows,
      ].join(";");
      return `<g>
        <circle class="mon-pt is-sig${days.length === 1 ? " is-active" : ""}" data-mon-pt="${i}" cx="${x.toFixed(1)}" cy="${yAt(d.p50).toFixed(1)}" r="2.6"/>
        <circle class="mon-pt is-warn${days.length === 1 ? " is-active" : ""}" data-mon-pt="${i}" cx="${x.toFixed(1)}" cy="${yAt(d.p90).toFixed(1)}" r="2.4"/>
        <rect class="mon-hit" x="${hx.toFixed(1)}" y="${padT}" width="${Math.max(12, hw).toFixed(1)}" height="${plotH}" data-mon-idx="${i}" data-mon-x="${x.toFixed(1)}" data-mon-tip-title="探索步数 · ${esc(d.day)}" data-mon-tip-rows="${esc(tipRows)}"/>
      </g>`;
    }).join("");

    return `<svg class="mon-line-svg mon-explore-svg" viewBox="0 0 ${W} ${H}" role="img" aria-label="探索步数 P50 与 P90 趋势">
      <defs>
        <linearGradient id="mon-explore-grad" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="var(--mc-primary)" stop-opacity=".14"/>
          <stop offset="100%" stop-color="var(--mc-primary)" stop-opacity="0"/>
        </linearGradient>
      </defs>
      ${gridLines}
      <line class="mon-crosshair" x1="0" y1="${padT}" x2="0" y2="${baseY}" hidden/>
      ${areaPath ? `<path class="mon-area is-explore" d="${areaPath}"/>` : ""}
      ${days.length > 1 ? `<path class="mon-line is-sig" d="${p50Path}"/>` : ""}
      ${days.length > 1 ? `<path class="mon-line is-warn" d="${p90Path}"/>` : ""}
      ${dotsAndHits}
      ${xLabels}
    </svg>
    <div class="mon-legend mon-legend-line">
      <span class="mon-leg-item"><i class="mon-leg-dot is-sig"></i>P50 中位</span>
      <span class="mon-leg-item"><i class="mon-leg-dot is-warn"></i>P90 分位</span>
    </div>`;
  }

  function dedupeEvalAnomalies(anomalies) {
    const raw = Array.isArray(anomalies) ? anomalies : [];
    const byKey = new Map();
    const sevRank = (sev) => sev === "crit" ? 0 : (sev === "warn" ? 1 : 2);
    raw.forEach((a, idx) => {
      if (!a) return;
      const idPart = String(a.id || a.title || "").trim().toLowerCase();
      const taskPart = String(a.task_id || "").trim();
      const key = `${idPart}::${taskPart}`;
      const sev = a.severity === "crit" ? "crit" : "warn";
      const det = String(a.detail || "").trim();
      let cur = byKey.get(key);
      if (!cur) {
        cur = {
          key,
          id: String(a.id || "").trim(),
          task_id: taskPart,
          severity: sev,
          title: String(a.title || a.id || "异常项").trim(),
          detail: det,
          details: det ? [det] : [],
          cli_hint: String(a.cli_hint || "").trim(),
          count: 1,
          order: idx,
        };
        byKey.set(key, cur);
      } else {
        cur.count++;
        if (sevRank(sev) < sevRank(cur.severity)) cur.severity = sev;
        if (!cur.title && a.title) cur.title = String(a.title).trim();
        if (!cur.cli_hint && a.cli_hint) cur.cli_hint = String(a.cli_hint).trim();
        if (det && !cur.details.includes(det)) cur.details.push(det);
      }
    });
    return [...byKey.values()].sort((a, b) =>
      sevRank(a.severity) - sevRank(b.severity) || b.count - a.count || a.order - b.order
    );
  }

  function sanitizeDiagText(text) {
    let s = String(text || "");
    if (!s) return "";
    s = s.replace(/\s*--(?:task|attempt|entry)\s+\S+/gi, "");
    s = s.replace(/(^|[^A-Za-z0-9_\/\\.-])(?:[te][-_]?\d+|a-[0-9a-f]{8,})(?=$|[^A-Za-z0-9_\/\\.-])/gi, "$1");
    s = s.replace(/[（(]\s*[）)]/g, "");
    s = s.replace(/[ \t]{2,}/g, " ").replace(/\s+([，。；：、])/g, "$1").trim();
    return s;
  }
  function resolveReadableTaskLabel(taskId) {
    const id = String(taskId || "").trim();
    if (!id) return "";
    const workers = Array.isArray(sup?.workers) ? sup.workers : [];
    const hit = workers.find((w) => w && (w.task_id === id || w.attempt_id === id));
    if (hit) {
      const place = hit.cwd ? `（${tilde(hit.cwd)}）` : "";
      return sanitizeDiagText(`${hit.name || "任务"}${place}`);
    }
    if (/^(?:[te][-_]?\d+|t_[a-z0-9_-]+|task[-_][a-z0-9_-]+|a-[0-9a-f]{8,})$/i.test(id)) return "";
    return sanitizeDiagText(id);
  }
  function evalMetricMapOf(r) {
    const map = new Map();
    const secs = Array.isArray(r?.sections) ? r.sections : [];
    for (const sec of secs) {
      if (!sec || !sec.active) continue;
      for (const m of (Array.isArray(sec.metrics) ? sec.metrics : [])) {
        if (m?.id) map.set(m.id, m);
      }
    }
    return map;
  }
  function resolveEvalUtility(r) {
    if (r && typeof r.utility === "object" && r.utility) return r.utility;
    if (r?.charts && typeof r.charts.utility === "object" && r.charts.utility) return r.charts.utility;
    return null;
  }
  function buildEvalDiagnosePrompt(r, opts = {}) {
    const win = ["24h", "7d", "all"].includes(r?.window) ? r.window : evalWindow;
    const winTxt = `${EVAL_WIN_LABELS[win] || win} (${win})`;
    const ov = EVAL_OVERALL_META[r?.overall_status] || EVAL_OVERALL_META.idle;
    const metricMap = evalMetricMapOf(r);
    const util = resolveEvalUtility(r);
    const issues = dedupeEvalAnomalies(r?.anomalies);
    const lines = [];
    const mode = opts.mode || "top";

    if (mode === "issue" && opts.issue) {
      const it = opts.issue;
      const sevLabel = it.severity === "crit" ? "严重" : "告警";
      const m = it.id ? metricMap.get(it.id) : null;
      lines.push(`请基于「运行健康」中的以下待处理问题做根因诊断并给出修复方案（不要直接改代码，先给出判断与行动建议）：`);
      lines.push(`- 统计窗口：${winTxt}`);
      lines.push(`- 问题摘要：[${sevLabel}] ${it.title}${it.count > 1 ? `（已聚合 ${it.count} 条）` : ""}`);
      if (m) {
        lines.push(`- 关联指标：${m.label || m.id}，实测 ${m.status === "nodata" ? "—" : (m.display || "—")}，预期 ${m.expected || "—"}，样本 ${m.sample_count ?? 0}`);
      }
      if (it.details?.length) lines.push(`- 详情：${it.details.join("；")}`);
      else if (it.detail) lines.push(`- 详情：${it.detail}`);
      const taskLabel = resolveReadableTaskLabel(it.task_id);
      if (taskLabel) lines.push(`- 关联任务：${taskLabel}`);
    } else if (mode === "utility" && util) {
      const k = opts.utilKind || "";
      lines.push(`请基于「运行健康 → 记忆效用」中的以下异常项做诊断，并给出精简或修复建议（先给方案，待我确认后再执行）：`);
      lines.push(`- 统计窗口：${winTxt}`);
      if (k === "zombie30" && util.zombie30) {
        const z = util.zombie30;
        const pct = z.n > 0 ? `${((z.bad * 100) / z.n).toFixed(1)}%` : "—";
        lines.push(`- 指标：僵尸笔记率（固定窗口：近 30 天）= ${pct}（${z.bad ?? 0}/${z.n ?? 0} 篇，建议尽量低）`);
        if (Array.isArray(z.items) && z.items.length) lines.push(`- 涉及路径：${z.items.slice(0, 12).join("、")}`);
      } else if (k === "noise" && Array.isArray(util.noise)) {
        lines.push(`- 指标：噪音条目（${winTxt}）共 ${util.noise.length} 条`);
        const items = util.noise.slice(0, 10).map((x) => `${x.project || "默认"}:${x.doc || ""} (rev ${x.rev ?? 0}, miss ${x.miss ?? 0})`);
        if (items.length) lines.push(`- 涉及条目：${items.join("；")}`);
      } else if (k === "evidence" && util.evidence) {
        const ev = util.evidence;
        const pct = ev.n > 0 ? `${((ev.bad * 100) / ev.n).toFixed(1)}%` : "—";
        lines.push(`- 指标：Evidence 失效率（固定窗口：当前）= ${pct}（失效 ${ev.bad ?? 0}/${ev.n ?? 0}，未覆盖 ${ev.unknown ?? 0}）`);
        if (Array.isArray(ev.items) && ev.items.length) lines.push(`- 失效条目：${ev.items.slice(0, 12).join("、")}`);
      } else if (k === "first" && util.first) {
        const f = util.first;
        const pct = f.n > 0 ? `${((f.complete * 100) / f.n).toFixed(1)}%` : "—";
        lines.push(`- 指标：首包完整率（${winTxt}）= ${pct}（完整 ${f.complete ?? 0}/${f.n ?? 0}，截断 ${f.cut ?? 0}）`);
      } else if (k === "handover" && util.handover) {
        const h = util.handover;
        const pct = h.n > 0 ? `${((h.bad * 100) / h.n).toFixed(1)}%` : "—";
        lines.push(`- 指标：交接失效率（${winTxt}）= ${pct}（异常 ${h.bad ?? 0}/${h.n ?? 0}）`);
      } else if (k === "dream" && util.dream) {
        const d = util.dream;
        lines.push(`- 指标：Dream 异常与恢复（${winTxt}）= 异常 ${d.abnormal ?? 0} / 总计 ${d.runs ?? 0} 次，已恢复 ${d.restored ?? 0}`);
      }
    } else {
      lines.push(`请对当前「运行健康」做一次系统诊断，识别根因并给出按优先级排序的改进方案（先给分析与方案，待我确认后再动手）：`);
      lines.push(`- 统计窗口：${winTxt} | 整体状态：${ov.label} | 待处理问题：${issues.length} 项`);
      const kpiIds = ["dispatch_first_success", "result_delivery_p95_s", "result_queue_p95_s", "delivery_first_pass_pct", "memory_budget_p95_pct", "memory_proposal_accept_pct"];
      const snap = [];
      for (const id of kpiIds) {
        const m = metricMap.get(id);
        if (!m) continue;
        const val = m.status === "nodata" || m.sample_count === 0 ? "—" : (m.display || "—");
        snap.push(`${m.label} ${val}（预期 ${m.expected || "—"}，样本 ${m.sample_count ?? 0}）`);
      }
      if (snap.length) lines.push(`- 核心指标：${snap.join("；")}`);
      if (issues.length) {
        lines.push(`- 待处理问题摘要：`);
        for (const it of issues.slice(0, 6)) {
          const sevLabel = it.severity === "crit" ? "严重" : "告警";
          const taskLabel = resolveReadableTaskLabel(it.task_id);
          lines.push(`  · [${sevLabel}] ${it.title}${it.count > 1 ? ` ×${it.count}` : ""}：${it.detail || ""}${taskLabel ? `（任务：${taskLabel}）` : ""}`);
        }
      }
      if (util) {
        const utilBits = [];
        if (util.zombie30?.bad > 0) utilBits.push(`僵尸笔记 ${util.zombie30.bad}/${util.zombie30.n}（近 30 天）${util.zombie30.items?.length ? " [" + util.zombie30.items.slice(0, 5).join(", ") + "]" : ""}`);
        if (Array.isArray(util.noise) && util.noise.length) utilBits.push(`噪音条目 ${util.noise.length} 条 [${util.noise.slice(0, 4).map((x) => `${x.project || "默认"}:${x.doc || ""}`).join(", ")}]`);
        if (util.evidence?.bad > 0) utilBits.push(`失效 Evidence ${util.evidence.bad}/${util.evidence.n}（当前）${util.evidence.items?.length ? " [" + util.evidence.items.slice(0, 5).join(", ") + "]" : ""}`);
        if (util.first?.cut > 0) utilBits.push(`首包截断 ${util.first.cut}/${util.first.n}`);
        if (util.handover?.bad > 0) utilBits.push(`交接失效 ${util.handover.bad}/${util.handover.n}`);
        if (util.dream?.abnormal > 0) utilBits.push(`Dream 异常 ${util.dream.abnormal}/${util.dream.runs}（已恢复 ${util.dream.restored ?? 0}）`);
        if (utilBits.length) lines.push(`- 记忆效用异常：${utilBits.join("；")}`);
      }
    }
    lines.push(`请按「结论 → 证据/原因 → 建议方案与风险 → 下一步确认」回复。`);
    return lines.map((l) => sanitizeDiagText(l)).filter((l) => l.length > 0).join("\n");
  }
  function buildEvalDiagnoseSub(r, opts = {}) {
    const win = ["24h", "7d", "all"].includes(r?.window) ? r.window : evalWindow;
    const mode = opts.mode || "top";
    if (mode === "issue" && opts.issue) {
      return sanitizeDiagText(`问题项：${opts.issue.title || "异常项"}（窗口 ${win}），确认后跳转主脑并自动发送，不影响已有草稿。`);
    }
    if (mode === "utility") {
      const labelMap = {
        zombie30: "僵尸笔记率（30 天）",
        noise: "噪音条目",
        evidence: "Evidence 失效率（当前）",
        first: "首包完整率",
        handover: "交接失效率",
        dream: "Dream 异常与恢复",
      };
      return `记忆效用：${labelMap[opts.utilKind] || "效用异常"}（窗口 ${win}），确认后跳转主脑并自动发送，不影响已有草稿。`;
    }
    const issues = dedupeEvalAnomalies(r?.anomalies);
    return `统计窗口 ${win}${issues.length ? ` · ${issues.length} 项待处理问题` : ""}，确认后跳转主脑并自动发送，不影响已有草稿。`;
  }

  function evalPeriodTag(label, fixed = false) {
    return `<span class="mon-period-tag${fixed ? " is-fixed" : ""}">${esc(label)}</span>`;
  }
  function evalUtilItemsHTML(items, max = 3) {
    const list = (Array.isArray(items) ? items : []).map((x) => String(x || "").trim()).filter(Boolean);
    if (!list.length) return "";
    const shown = list.slice(0, max);
    const more = list.length - shown.length;
    return `<div class="mon-util-items">${shown.map((x) => `<span class="mon-util-chip mono" title="${esc(x)}">${esc(x)}</span>`).join("")}${more > 0 ? `<span class="mon-util-chip is-more">+${more}</span>` : ""}</div>`;
  }
  function evalUtilityPanelHTML(r, ch, metricMap, win) {
    const util = resolveEvalUtility(r);
    const mem = ch?.memory || null;
    if (!util && !mem) return "";

    const upBytes = Number(mem?.upfront_bytes) || 0;
    const upBudget = Number(mem?.upfront_budget) || 0;
    const upPct = upBudget ? Math.min(100, (upBytes / upBudget) * 100) : 0;
    const upLimit = upBudget ? monFmtBytes(upBudget) : "—";
    const upCls = !upBudget ? "is-nodata" : upBytes > upBudget ? "is-err" : (upBytes > upBudget * 0.85 ? "is-warn" : "is-ok");
    const budP95 = mem && mem.budget_p95_pct != null ? Number(mem.budget_p95_pct) : null;
    const budCls = budP95 == null ? "is-nodata" : (budP95 > 100 ? "is-err" : "is-ok");
    const hitPct = mem && mem.project_hit_pct != null ? Number(mem.project_hit_pct) : null;
    const dreamDays = Array.isArray(mem?.dream_days) ? mem.dream_days : [];
    const dreamRan = dreamDays.filter((d) => d.ran).length;
    const dreamCells = dreamDays.map((d) => {
      const rows = d.ran
        ? `状态|已执行|ok;执行时间|${d.at || "—"}|;日志大小|${monFmtBytes(d.bytes || 0)}|`
        : `状态|未记录|muted`;
      return `<div class="mon-dream-day ${d.ran ? "is-ran" : "is-miss"}" data-mon-tip-title="Dream · ${esc(d.label || "")}" data-mon-tip-rows="${esc(rows)}">
        <span class="mon-dream-box"></span>
        <span class="mon-dream-lbl">${esc((d.label || "").slice(-2))}</span>
      </div>`;
    }).join("");
    const mAccept = metricMap.get("memory_proposal_accept_pct");
    const hasAccept = Boolean(mAccept && mAccept.status !== "nodata" && (mAccept.sample_count ?? 0) > 0 && mAccept.value != null);
    const memMetersHTML = mem ? `<div class="mon-meters">
      <div class="mon-meter-row" data-mon-tip-title="公共常驻记忆" data-mon-tip-rows="当前体积|${monFmtBytes(upBytes)}|${upCls.replace("is-", "")};建议上限|${upLimit}|;活跃任务|${mem.open_tasks || 0} 项|;已归档|${mem.done_tasks || 0} 项|">
        <div class="mon-meter-head"><span>公共常驻记忆（建议上限 ${upLimit}）</span><b class="${upCls}">${monFmtBytes(upBytes)}</b></div>
        <div class="mon-meter-track"><span class="mon-meter-fill ${upCls}" style="width:${upPct.toFixed(1)}%"></span></div>
      </div>
      <div class="mon-meter-row" data-mon-tip-title="首包预算占比 P95" data-mon-tip-rows="预算占比|${budP95 == null ? "—" : budP95.toFixed(1) + "%"}|${budCls.replace("is-", "")};正常|≤ 100%|;样本|含记忆来源的已确认首包|;项目命中|${hitPct == null ? "—" : hitPct.toFixed(1) + "%"}|ok;跨项目误注|${mem.cross_project_leaks || 0} 次|${(mem.cross_project_leaks || 0) > 0 ? "err" : "ok"}">
        <div class="mon-meter-head"><span>首包预算占比 P95</span><b class="${budCls}">${budP95 == null ? "—" : `${budP95.toFixed(1)}%`}</b></div>
        <div class="mon-meter-track"><span class="mon-meter-fill ${budCls}" style="width:${Math.min(100, budP95 || 0).toFixed(1)}%"></span></div>
      </div>
    </div>` : "";
    const memPillsHTML = mem ? `<div class="mon-pill-grid">
      <div class="mon-mini-stat"><span>项目命中</span><b class="is-ok">${hitPct == null ? "—" : `${hitPct.toFixed(0)}%`}</b></div>
      <div class="mon-mini-stat"><span>跨项误注</span><b class="${(mem.cross_project_leaks || 0) > 0 ? "is-err" : "is-ok"}">${mem.cross_project_leaks ?? 0}</b></div>
      <div class="mon-mini-stat"><span>待审提案</span><b class="${(mem.overdue_proposals || 0) > 0 ? "is-warn" : ""}">${mem.pending_proposals ?? 0}${mem.overdue_proposals ? ` (${mem.overdue_proposals}逾期)` : ""}</b></div>
      <div class="mon-mini-stat"><span>活跃/归档</span><b>${mem.open_tasks ?? 0} / ${mem.done_tasks ?? 0}</b></div>
    </div>` : "";
    const dreamStripHTML = mem ? `<div class="mon-dream-block">
      <div class="mon-sub-lbl">近 7 天夜间 Dream 打卡（${dreamRan}/${dreamDays.length || 7} 天 · 归档 ${mem.dream_archive_count ?? 0}）</div>
      <div class="mon-dream-strip">${dreamCells || `<div class="mon-chart-empty">暂无 Dream 日志</div>`}</div>
    </div>` : "";
    const subParts = [];
    if (mem) {
      subParts.push(`总计 ${monFmtBytes(mem.total_bytes || 0)}`);
      subParts.push(`${mem.notes_count || 0} 篇笔记`);
    }
    if (util) subParts.push("供给 → 效用 → 摩擦 → 腐化");

    // Legacy Hub without utility payload: keep original Memory & Dream overview cleanly hidden from new utility stages.
    if (!util) {
      return `<section class="mon-panel mon-panel-wide mon-panel-utility is-legacy" data-eval-panel="utility">
        <header class="mon-panel-head"><h3>记忆效用</h3><span class="mon-panel-sub">${esc(subParts.join(" · "))}</span></header>
        <div class="mon-split">
          <div class="mon-col" style="gap:10px">
            ${memMetersHTML}
            ${memPillsHTML}
          </div>
          <div class="mon-col" style="gap:10px">
            ${hasAccept ? `<div class="mon-mini-stat"><span>提案采纳率</span><b class="is-ok">${esc(mAccept.display || `${Number(mAccept.value).toFixed(1)}%`)}</b></div>` : ""}
            ${dreamStripHTML}
          </div>
        </div>
      </section>`;
    }

    // 1. Supply: first + reused proposal acceptance + existing memory baseline
    const uFirst = util.first || null;
    const fN = Number(uFirst?.n) || 0;
    const fComplete = Number(uFirst?.complete) || 0;
    const fCut = Number(uFirst?.cut) || 0;
    const fPct = fN > 0 ? (fComplete * 100) / fN : null;
    const fCls = fPct == null ? "is-nodata" : (fCut === 0 ? "is-ok" : (fPct >= 85 ? "is-warn" : "is-err"));
    const acceptVal = hasAccept ? `${Number(mAccept.value).toFixed(1)}%` : "—";
    const acceptSub = hasAccept ? (mAccept.display || `样本 ${mAccept.sample_count}`) : "暂无已审核提案";

    // 2. Utility: explore trend + noise items
    const exploreDays = groupExploreByDay(util.explore).filter((d) => d.n > 0);
    const lastExplore = exploreDays.length ? exploreDays[exploreDays.length - 1] : null;
    const exploreSummary = lastExplore ? `P50 ${fmtExploreStep(lastExplore.p50)} · P90 ${fmtExploreStep(lastExplore.p90)}` : "—";
    const hasNoise = Array.isArray(util.noise);
    const noiseList = hasNoise ? util.noise : [];
    const maxNoiseMiss = noiseList.reduce((mx, x) => Math.max(mx, Number(x?.miss) || 0), 0);
    const noiseCls = !hasNoise ? "is-nodata" : (noiseList.length === 0 ? "is-ok" : (noiseList.length >= 3 || maxNoiseMiss >= 20 ? "is-err" : "is-warn"));

    // 3. Friction: handover + rewrite7 (fixed 7d) + dream abnormal/restored
    const uHand = util.handover || null;
    const hN = Number(uHand?.n) || 0;
    const hBad = Number(uHand?.bad) || 0;
    const hPct = hN > 0 ? (hBad * 100) / hN : null;
    const hCls = hPct == null ? "is-nodata" : (hBad === 0 ? "is-ok" : (hPct >= 20 ? "is-err" : "is-warn"));
    const hasRewrite = util.rewrite7 != null && util.rewrite7 !== "" && Number.isFinite(Number(util.rewrite7));
    const rwCount = hasRewrite ? Number(util.rewrite7) : null;
    const rwCls = rwCount == null ? "is-nodata" : (rwCount <= 2 ? "is-ok" : (rwCount <= 5 ? "is-warn" : "is-err"));
    const uDream = util.dream || null;
    const dRuns = Number(uDream?.runs) || 0;
    const dAbn = Number(uDream?.abnormal) || 0;
    const dRes = Number(uDream?.restored) || 0;
    const dCls = dRuns <= 0 ? "is-nodata" : (dAbn === 0 ? "is-ok" : (dAbn > dRes ? "is-err" : "is-warn"));

    // 4. Decay: zombie30 (fixed 30d) + evidence (fixed current)
    const uZombie = util.zombie30 || null;
    const zN = Number(uZombie?.n) || 0;
    const zBad = Number(uZombie?.bad) || 0;
    const zItems = Array.isArray(uZombie?.items) ? uZombie.items : [];
    const zPct = zN > 0 ? (zBad * 100) / zN : null;
    const zCls = zPct == null ? "is-nodata" : (zBad === 0 ? "is-ok" : (zPct >= 20 ? "is-err" : "is-warn"));
    const uEv = util.evidence || null;
    const eN = Number(uEv?.n) || 0;
    const eBad = Number(uEv?.bad) || 0;
    const eUnk = Number(uEv?.unknown) || 0;
    const eItems = Array.isArray(uEv?.items) ? uEv.items : [];
    const ePct = eN > 0 ? (eBad * 100) / eN : null;
    const eCls = ePct == null ? "is-nodata" : (eBad === 0 ? "is-ok" : (ePct >= 15 ? "is-err" : "is-warn"));

    const noiseRowsHTML = noiseList.length
      ? `<div class="mon-noise-list">${noiseList.slice(0, 3).map((x) => {
          const name = `${x.project || "默认"} · ${x.doc || ""}`;
          return `<div class="mon-noise-row" title="${esc(name)}">
            <span class="mon-noise-name mono">${esc(name)}</span>
            <span class="mon-noise-meta mono">rev ${esc(String(x.rev ?? 0))} · miss ${esc(String(x.miss ?? 0))}</span>
          </div>`;
        }).join("")}${noiseList.length > 3 ? `<div class="mon-util-sub">+ 其余 ${noiseList.length - 3} 条噪音条目</div>` : ""}</div>`
      : "";

    return `<section class="mon-panel mon-panel-wide mon-panel-utility" data-eval-panel="utility">
      <header class="mon-panel-head">
        <h3>记忆效用</h3>
        <span class="mon-panel-sub">${esc(subParts.join(" · "))}</span>
      </header>
      <div class="mon-util-stages">
        <div class="mon-util-stage" data-util-stage="supply">
          <div class="mon-util-stage-head">
            <span class="mon-stage-tag">供给</span>
            <span class="mon-stage-desc">首包完整性、预算与提案采纳</span>
          </div>
          <div class="mon-util-metrics">
            <div class="mon-util-card" data-util-metric="first">
              <div class="mon-util-top"><span>首包完整率</span>${evalPeriodTag(win)}</div>
              <div class="mon-util-val ${fCls}">${esc(fPct == null ? "—" : `${fPct.toFixed(1)}%`)}</div>
              <div class="mon-util-foot">
                <span class="mon-util-sub">${esc(fN > 0 ? `完整 ${fComplete}/${fN}${fCut > 0 ? ` · 截断 ${fCut}` : ""}` : "暂无首包样本")}</span>
                ${fCut > 0 ? `<button type="button" class="mon-util-diag" data-eval-diagnose-util="first">让主脑诊断</button>` : ""}
              </div>
            </div>
            <div class="mon-util-card" data-util-metric="accept">
              <div class="mon-util-top"><span>提案采纳率</span>${evalPeriodTag(win)}</div>
              <div class="mon-util-val ${hasAccept ? "is-ok" : "is-nodata"}">${esc(acceptVal)}</div>
              <div class="mon-util-foot">
                <span class="mon-util-sub">${esc(acceptSub)}</span>
              </div>
            </div>
          </div>
          ${memMetersHTML}
          ${memPillsHTML}
        </div>

        <div class="mon-util-stage" data-util-stage="utility">
          <div class="mon-util-stage-head">
            <span class="mon-stage-tag">效用</span>
            <span class="mon-stage-desc">探索步数收敛与低命中噪音</span>
          </div>
          <div class="mon-util-card" data-util-metric="explore">
            <div class="mon-util-top">
              <span>探索步数趋势</span>
              <span class="mon-util-inline-meta">${esc(exploreSummary)}${evalPeriodTag(win)}</span>
            </div>
            ${monExploreTrendSVG(util.explore)}
          </div>
          <div class="mon-util-card" data-util-metric="noise">
            <div class="mon-util-top">
              <span>噪音条目</span>
              <span class="mon-util-inline-meta">${evalPeriodTag(win)}</span>
            </div>
            <div class="mon-util-row">
              <b class="mon-util-val-sm ${noiseCls}">${esc(hasNoise ? `${noiseList.length} 条` : "—")}</b>
              <span class="mon-util-sub">${esc(!hasNoise ? "暂无统计" : (noiseList.length === 0 ? "当前无高频未命中文档" : "高 miss 文档建议精简或拆分"))}</span>
              ${noiseList.length > 0 ? `<button type="button" class="mon-util-diag" data-eval-diagnose-util="noise">让主脑诊断</button>` : ""}
            </div>
            ${noiseRowsHTML}
          </div>
        </div>

        <div class="mon-util-stage" data-util-stage="friction">
          <div class="mon-util-stage-head">
            <span class="mon-stage-tag">摩擦</span>
            <span class="mon-stage-desc">交接中断、规则 churn 与 Dream 稳定性</span>
          </div>
          <div class="mon-util-metrics is-3">
            <div class="mon-util-card" data-util-metric="handover">
              <div class="mon-util-top"><span>交接失效率</span>${evalPeriodTag(win)}</div>
              <div class="mon-util-val ${hCls}">${esc(hPct == null ? "—" : `${hPct.toFixed(1)}%`)}</div>
              <div class="mon-util-foot">
                <span class="mon-util-sub">${esc(hN > 0 ? `异常 ${hBad}/${hN}` : "暂无交接样本")}</span>
                ${hBad > 0 ? `<button type="button" class="mon-util-diag" data-eval-diagnose-util="handover">诊断</button>` : ""}
              </div>
            </div>
            <div class="mon-util-card" data-util-metric="rewrite7">
              <div class="mon-util-top"><span>规则改写</span>${evalPeriodTag("7 天", true)}</div>
              <div class="mon-util-val ${rwCls}">${esc(rwCount == null ? "—" : `${rwCount} 次`)}</div>
              <div class="mon-util-foot">
                <span class="mon-util-sub">${esc(rwCount == null ? "暂无统计" : (rwCount <= 2 ? "规则稳定" : "留意频繁变动"))}</span>
              </div>
            </div>
            <div class="mon-util-card" data-util-metric="dream">
              <div class="mon-util-top"><span>Dream 异常</span>${evalPeriodTag(win)}</div>
              <div class="mon-util-val ${dCls}">${esc(dRuns > 0 ? `${dAbn} 异常` : "—")}</div>
              <div class="mon-util-foot">
                <span class="mon-util-sub">${esc(dRuns > 0 ? `共 ${dRuns} 次${dAbn > 0 ? ` · 恢复 ${dRes}` : ""}` : "暂无运行")}</span>
                ${dAbn > 0 ? `<button type="button" class="mon-util-diag" data-eval-diagnose-util="dream">诊断</button>` : ""}
              </div>
            </div>
          </div>
          ${dreamStripHTML}
        </div>

        <div class="mon-util-stage" data-util-stage="decay">
          <div class="mon-util-stage-head">
            <span class="mon-stage-tag">腐化</span>
            <span class="mon-stage-desc">长期未用笔记与失效 Evidence 指针</span>
          </div>
          <div class="mon-util-metrics">
            <div class="mon-util-card" data-util-metric="zombie30">
              <div class="mon-util-top"><span>僵尸笔记率</span>${evalPeriodTag("30 天", true)}</div>
              <div class="mon-util-val ${zCls}">${esc(zPct == null ? "—" : `${zPct.toFixed(1)}%`)}</div>
              <div class="mon-util-foot">
                <span class="mon-util-sub">${esc(zN > 0 ? `${zBad}/${zN} 篇` : "暂无笔记样本")}</span>
                ${(zBad > 0 || zItems.length > 0) ? `<button type="button" class="mon-util-diag" data-eval-diagnose-util="zombie30">让主脑诊断</button>` : ""}
              </div>
              ${evalUtilItemsHTML(zItems)}
            </div>
            <div class="mon-util-card" data-util-metric="evidence">
              <div class="mon-util-top"><span>Evidence 失效率</span>${evalPeriodTag("当前", true)}</div>
              <div class="mon-util-val ${eCls}">${esc(ePct == null ? "—" : `${ePct.toFixed(1)}%`)}</div>
              <div class="mon-util-foot">
                <span class="mon-util-sub">${esc(eN > 0 ? `失效 ${eBad}/${eN}${eUnk > 0 ? ` · 未覆盖 ${eUnk}` : ""}` : (eUnk > 0 ? `未覆盖 ${eUnk} 项` : "暂无证据样本"))}</span>
                ${(eBad > 0 || eItems.length > 0) ? `<button type="button" class="mon-util-diag" data-eval-diagnose-util="evidence">让主脑诊断</button>` : ""}
              </div>
              ${evalUtilItemsHTML(eItems)}
            </div>
          </div>
        </div>
      </div>
    </section>`;
  }

  function evalHTML(r) {
    const ov = EVAL_OVERALL_META[r?.overall_status] || EVAL_OVERALL_META.idle;
    const win = ["24h", "7d", "all"].includes(r?.window) ? r.window : evalWindow;
    const sections = Array.isArray(r?.sections) ? r.sections : [];
    const activeSecs = sections.filter((s) => s && s.active);
    const inactiveSecs = sections.filter((s) => s && !s.active);
    const rawAnomalies = Array.isArray(r?.anomalies) ? r.anomalies : [];
    const issues = dedupeEvalAnomalies(rawAnomalies);
    evalLastIssues = issues;

    const metricMap = new Map();
    let totalMetricCount = 0;
    for (const sec of activeSecs) {
      for (const m of (Array.isArray(sec.metrics) ? sec.metrics : [])) {
        if (m?.id) metricMap.set(m.id, m);
        totalMetricCount++;
      }
    }
    const ch = r?.charts || null;

    // 5 Core Top KPIs: 整体健康 · 派发成功率 · 投递 P95 · 首验通过率 · 待处理数
    const mDisp = metricMap.get("dispatch_first_success");
    const mResP95 = metricMap.get("result_delivery_p95_s");
    const queueP95 = metricMap.get("result_queue_p95_s");
    const deliveryLabel = queueP95 ? "系统投递" : "投递";
    const mFirstPass = metricMap.get("delivery_first_pass_pct");
    const mWinOn = metricMap.get("win_online_pct");
    const dispCls = !mDisp || mDisp.status === "nodata" ? "nodata" : mDisp.status;
    const resRawVal = mResP95 && mResP95.status !== "nodata" ? mResP95.display : (ch?.latency?.result_p95_s != null ? `${Number(ch.latency.result_p95_s).toFixed(2)}s` : "—");
    const resCls = !mResP95 || mResP95.status === "nodata" ? "nodata" : mResP95.status;
    const fpCls = !mFirstPass || mFirstPass.status === "nodata" ? "nodata" : mFirstPass.status;
    const dispPct = mDisp && mDisp.status !== "nodata" ? Number(mDisp.value) : null;
    const fpPct = mFirstPass && mFirstPass.status !== "nodata" ? Number(mFirstPass.value) : null;
    const trendP95s = (ch?.trend || []).map((b) => (Number(b.p95_ms) || 0) / 1000);
    const winShort = mWinOn && mWinOn.status !== "nodata" && mWinOn.value != null ? `Win ${Math.round(mWinOn.value)}%` : (EVAL_WIN_LABELS[win] || win);
    const critCount = issues.filter((it) => it.severity === "crit").length;
    const issueCls = issues.length === 0 ? "ok" : (critCount > 0 ? "crit" : "warn");
    const issueSub = issues.length === 0
      ? "当前无异常"
      : (critCount > 0 ? `含 ${critCount} 严重` : (rawAnomalies.length > issues.length ? `已聚合 ${rawAnomalies.length} 条` : "待排查"));

    const kpiHTML = `<div class="mon-kpi-grid" aria-label="核心健康指标">
      <article class="mon-kpi is-overall is-${ov.cls}" data-kpi="overall">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">整体健康</span>
          <div class="mon-kpi-status">
            <span class="eval-overall is-${ov.cls}"><span class="eval-dot is-${ov.cls}"></span><span>${ov.label}</span></span>
          </div>
          <span class="mon-kpi-sub">${esc(winShort)}${totalMetricCount ? ` · ${totalMetricCount} 指标` : ""}</span>
        </div>
      </article>
      <article class="mon-kpi is-${dispCls}" data-kpi="dispatch">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">派发成功率</span>
          <div class="mon-kpi-val">${esc(dispPct == null ? "—" : `${dispPct.toFixed(1)}%`)}</div>
          <span class="mon-kpi-sub">${esc(mDisp && mDisp.sample_count ? `样本 ${mDisp.sample_count} · ${mDisp.expected}` : "暂无样本")}</span>
        </div>
        ${monRingSVG(dispPct, dispCls)}
      </article>
      <article class="mon-kpi is-${resCls}" data-kpi="latency">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">${deliveryLabel} P95</span>
          <div class="mon-kpi-val">${esc(resRawVal)}</div>
          <span class="mon-kpi-sub">${esc(mResP95 && mResP95.sample_count ? `样本 ${mResP95.sample_count} · <30s` : "暂无样本")}</span>
        </div>
        ${monSparkSVG(trendP95s, resCls)}
      </article>
      <article class="mon-kpi is-${fpCls}" data-kpi="first-pass">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">首验通过率</span>
          <div class="mon-kpi-val">${esc(fpPct == null ? "—" : `${fpPct.toFixed(1)}%`)}</div>
          <span class="mon-kpi-sub">${esc(ch?.outcomes?.pending_review ? `待验 ${ch.outcomes.pending_review} · ≥75%` : (mFirstPass && mFirstPass.sample_count ? `样本 ${mFirstPass.sample_count} · ≥75%` : "暂无样本"))}</span>
        </div>
        ${monRingSVG(fpPct, fpCls)}
      </article>
      <article class="mon-kpi is-${issueCls}" data-kpi="issues">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">待处理数</span>
          <div class="mon-kpi-val">${issues.length}</div>
          <span class="mon-kpi-sub">${esc(issueSub)}</span>
        </div>
        <span class="eval-dot is-${issueCls} mon-kpi-dot" aria-hidden="true"></span>
      </article>
    </div>`;

    // Compact deduped 「待处理问题」 section (0 anomalies -> completely omitted)
    const shownIssues = evalIssuesExpanded ? issues : issues.slice(0, 3);
    const hiddenIssueCount = Math.max(0, issues.length - shownIssues.length);
    const issuesHTML = issues.length ? `<section class="eval-issues" aria-label="待处理问题">
      <header class="eval-issues-head">
        <div class="eval-issues-title-wrap">
          <h3>待处理问题</h3>
          <span class="eval-sec-cnt is-${critCount > 0 ? "crit" : "warn"}">${issues.length} 项${rawAnomalies.length > issues.length ? ` · 已聚合 ${rawAnomalies.length} 条` : ""}</span>
        </div>
        ${issues.length > 3 ? `<span class="eval-issues-hint">按严重度排序 · 默认前 3 项</span>` : ""}
      </header>
      <div class="eval-issue-list">
        ${shownIssues.map((it) => {
          const sevCls = it.severity === "crit" ? "crit" : "warn";
          const sevLabel = it.severity === "crit" ? "严重" : "告警";
          const isOpen = evalOpenIssueKeys.has(it.key);
          const m = it.id ? metricMap.get(it.id) : null;
          return `<article class="eval-issue is-${sevCls}${isOpen ? " is-open" : ""}" data-issue-key="${esc(it.key)}">
            <div class="eval-issue-row">
              <button type="button" class="eval-issue-toggle" data-eval-issue-toggle="${esc(it.key)}" aria-expanded="${isOpen}">
                <svg class="eval-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 6l6 6-6 6"/></svg>
                <span class="eval-sev is-${sevCls}">${sevLabel}</span>
                <b class="eval-issue-title">${esc(it.title)}</b>
                ${it.count > 1 ? `<span class="eval-issue-dup">×${it.count}</span>` : ""}
                ${it.detail ? `<span class="eval-issue-preview">${esc(sanitizeDiagText(it.detail) || it.detail)}</span>` : ""}
              </button>
              <button type="button" class="btn small ghost eval-diag-btn" data-eval-diagnose-issue="${esc(it.key)}">${EVAL_DIAG_ICO}<span>让主脑诊断</span></button>
            </div>
            <div class="eval-issue-body"${isOpen ? "" : " hidden"}>
              ${it.details.map((d) => `<p class="eval-anom-detail">${esc(d)}</p>`).join("")}
              ${m ? `<div class="eval-issue-meta"><span>指标 ${esc(m.label || m.id)}</span><span>实测 ${esc(m.status === "nodata" ? "—" : (m.display || "—"))}</span><span>预期 ${esc(m.expected || "—")}</span><span>样本 ${esc(String(m.sample_count ?? 0))}</span></div>` : ""}
              ${it.cli_hint ? `<div class="eval-cli"><code>${esc(it.cli_hint)}</code><button type="button" class="btn small ghost eval-copy" data-eval-copy="${esc(it.cli_hint)}">复制命令</button></div>` : ""}
            </div>
          </article>`;
        }).join("")}
      </div>
      ${issues.length > 3 ? `<button type="button" class="eval-issues-more" data-eval-issues-more>${evalIssuesExpanded ? "收起至前 3 项" : `展开其余 ${hiddenIssueCount} 项问题`}</button>` : ""}
    </section>` : "";

    // 5 Health Panels (reordered): 记忆效用 -> 交付 -> 主脑 -> 节点 -> 存储
    const utilityPanelHTML = evalUtilityPanelHTML(r, ch, metricMap, win);
    let panelsHTML = "";
    if (ch || utilityPanelHTML) {
      let deliveryHTML = "";
      let brainHTML = "";
      let nodesPanelHTML = "";
      let storagePanelHTML = "";
      if (ch) {
        const oc = ch.outcomes || {};
        const ocTotal = Math.max(0, Number(oc.total) || 0);
        const ocSegs = [
          ["已通过", oc.accepted || 0, "is-ok"],
          ["待验收", oc.pending_review || 0, "is-sig"],
          ["运行中", oc.running || 0, "is-run"],
          ["已取消", oc.cancelled || 0, "is-muted"],
          ["故障/中断", oc.failed || 0, "is-err"],
        ];
        const ocBar = ocTotal > 0
          ? `<div class="mon-stack-bar" role="img" aria-label="任务结局分布">${ocSegs.filter(([, v]) => v > 0).map(([lbl, v, cls]) => `<span class="mon-stack-seg ${cls}" style="flex:${v}" data-mon-tip-title="任务结局 · ${lbl}" data-mon-tip-rows="数量|${v} 项|${cls.replace("is-", "")};占比|${((v * 100) / ocTotal).toFixed(1)}%|"></span>`).join("")}</div>
             <div class="mon-legend">${ocSegs.filter(([, v]) => v > 0).map(([lbl, v, cls]) => `<span class="mon-leg-item"><i class="mon-leg-dot ${cls}"></i>${lbl} <b>${v}</b></span>`).join("")}</div>`
          : `<div class="mon-chart-empty">当前窗口暂无任务样本</div>`;

        const lat = ch.latency || {};
        const latRows = [
          ["首轮投递 P50", lat.dispatch_p50_s, 25, "s"],
          ["首轮投递 P95", lat.dispatch_p95_s, 25, "s"],
          [`${deliveryLabel} P50`, lat.result_p50_s, 30, "s", 120],
          [`${deliveryLabel} P95`, lat.result_p95_s, 30, "s", 120],
          ["SQLite 刷盘 P95", lat.sqlite_p95_ms, 20, "ms", 100],
        ].map(([lbl, val, lim, unit, critical = lim * 2]) => {
          const has = val != null && !Number.isNaN(Number(val));
          const pct = has ? Math.min(100, Math.max(4, (Number(val) / (lim * 1.25)) * 100)) : 0;
          const cls = !has ? "is-nodata" : (Number(val) >= critical ? "is-err" : (Number(val) >= lim ? "is-warn" : "is-ok"));
          const txt = has ? (unit === "ms" ? `${Number(val).toFixed(2)} ms` : `${Number(val).toFixed(2)} s`) : "—";
          const tipRows = `实测|${txt}|${cls.replace("is-", "")};正常|< ${lim} ${unit}|;严重|≥ ${critical} ${unit}|`;
          return `<div class="mon-meter-row" data-mon-tip-title="${lbl}" data-mon-tip-rows="${esc(tipRows)}">
            <div class="mon-meter-head"><span>${lbl}</span><b class="${cls}">${txt}</b></div>
            <div class="mon-meter-track"><span class="mon-meter-fill ${cls}" style="width:${pct.toFixed(1)}%"></span></div>
          </div>`;
        }).join("");

        deliveryHTML = `<section class="mon-panel mon-panel-wide" data-eval-panel="delivery">
          <header class="mon-panel-head"><h3>交付与唤醒链路</h3><span class="mon-panel-sub">任务结局 · ${win === "24h" ? "每 2 小时" : "近 7 日"}趋势 · 延迟分布</span></header>
          <div class="mon-split">
            <div class="mon-col">
              <div class="mon-sub-lbl">任务结局分布（共 ${ocTotal} 项）</div>
              ${ocBar}
              <div class="mon-sub-lbl" style="margin-top:12px">任务吞吐与故障趋势</div>
              ${monTrendLineSVG(ch.trend)}
            </div>
            <div class="mon-col">
              <div class="mon-sub-lbl">关键链路延迟</div>
              <div class="mon-meters">${latRows}</div>
              ${queueP95 ? `<div class="mon-sub-lbl">主脑排队 P95 · ${esc(queueP95.display || "—")}（${Number(queueP95.sample_count) || 0} 条）</div>
              <div class="mon-panel-sub">主脑忙碌或交接时的排队仅供观察，不计入系统投递。</div>` : ""}
            </div>
          </div>
        </section>`;

        const br = ch.brain || {};
        const quotas = Array.isArray(br.quotas) ? br.quotas : [];
        const quotaRows = quotas.length ? quotas.map((q) => {
          const cls = q.status === "crit" ? "is-err" : (q.status === "warn" ? "is-warn" : (q.status === "ok" ? "is-ok" : "is-nodata"));
          const barW = q.pct != null ? Math.max(4, Math.min(100, Number(q.pct))) : (q.status === "ok" ? 100 : 0);
          const rows = `节点|${q.machine}|;引擎|${q.engine}|;状态|${q.label}|${cls.replace("is-", "")}${q.detail ? `;说明|${q.detail.slice(0, 48)}|` : ""}`;
          return `<div class="mon-meter-row" data-mon-tip-title="${esc(q.machine)} · ${esc(q.engine)}" data-mon-tip-rows="${esc(rows)}">
            <div class="mon-meter-head"><span><b>${esc(q.machine)}</b> · ${esc(q.engine)}</span><b class="${cls}">${esc(q.label || "—")}</b></div>
            <div class="mon-meter-track"><span class="mon-meter-fill ${cls}" style="width:${barW.toFixed(1)}%"></span></div>
          </div>`;
        }).join("") : `<div class="mon-chart-empty">暂无配额缓存数据</div>`;
        brainHTML = `<section class="mon-panel" data-eval-panel="brain">
          <header class="mon-panel-head"><h3>主脑与配额雷达</h3><span class="mon-panel-sub">${esc(br.kind || "antigravity")} @ ${esc(br.machine || "Hub")} · Dream ${esc(br.dream_at || "04:00")}</span></header>
          <div class="mon-pill-grid">
            <div class="mon-mini-stat"><span>当前模型</span><b>${esc(br.model || "默认")}</b></div>
            <div class="mon-mini-stat"><span>思考强度</span><b>${esc(br.effort || "默认")}</b></div>
            <div class="mon-mini-stat"><span>待消费唤醒</span><b class="${(br.queued_triggers || 0) > 3 ? "is-warn" : "is-ok"}">${br.queued_triggers ?? 0}</b></div>
            <div class="mon-mini-stat"><span>待投递 Outbox</span><b class="${(br.pending_outbox || 0) > 0 ? "is-warn" : "is-ok"}">${br.pending_outbox ?? 0}</b></div>
          </div>
          <div class="mon-sub-lbl">各机引擎配额与认证状态</div>
          <div class="mon-meters">${quotaRows}</div>
        </section>`;

        const engines = Array.isArray(ch.engines) ? ch.engines : [];
        const engHTML = engines.length ? engines.map((e) => {
          const name = esc(engineLabel(e.engine));
          const pct = e.success_pct != null ? Math.max(0, Math.min(100, Number(e.success_pct))) : null;
          const cls = pct == null ? "is-nodata" : (pct >= 90 ? "is-ok" : (pct >= 75 ? "is-warn" : "is-err"));
          const rateTxt = pct == null ? "—" : `${pct.toFixed(1)}%`;
          const durTxt = e.timed_tasks ? `${Number(e.total_s || 0).toFixed(0)}s` : "—";
          const tipRows = `通过/已决|${e.accepted || 0} / ${e.outcomes || 0}|${cls.replace("is-", "")};窗口任务|${e.tasks || 0} 项|;累计耗时|${durTxt}|`;
          return `<div class="mon-eng-row" data-mon-tip-title="引擎 · ${name}" data-mon-tip-rows="${esc(tipRows)}">
            <div class="mon-eng-head">
              <span class="mon-eng-name">${name}</span>
              <span class="mon-eng-meta">${e.tasks || 0} 任务 · 耗时 ${durTxt}</span>
              <b class="mon-eng-rate ${cls}">${rateTxt}</b>
            </div>
            <div class="mon-meter-track"><span class="mon-meter-fill ${cls}" style="width:${(pct ?? 0).toFixed(1)}%"></span></div>
          </div>`;
        }).join("") : `<div class="mon-chart-empty">暂无引擎样本</div>`;

        const nodes = Array.isArray(ch.nodes) ? ch.nodes : [];
        const mTrunc = metricMap.get("engine_truncations");
        const nodesHTML = nodes.map((n) => `<div class="mon-node-item">
          <span class="eval-dot ${n.online ? "is-ok" : "is-crit"}"></span>
          <b class="mon-node-name">${esc(n.name || "")}</b>
          <span class="mon-node-os">${esc(n.os || "")}</span>
          <span class="mon-node-stat">${n.local ? `SSE 活跃 ${ch.sse_active ?? 0}` : (n.online ? `在线 · 连接 ${n.connections} / 重连 ${n.reconnects}` : "当前离线")}</span>
        </div>`).join("") + (mTrunc ? `<div class="mon-node-foot">事件截断：<b>${esc(mTrunc.display || "0")}</b> · 窗口 ${esc(win)}</div>` : "");
        const auto = ch.automation || {};
        const autoHTML = `<div class="mon-pill-grid" style="margin-top:4px">
          <div class="mon-mini-stat" data-mon-tip-title="定时任务" data-mon-tip-rows="已启用|${auto.timers_enabled || 0} / ${auto.timers_total || 0}|ok${auto.next_timer_at ? `;下次触发|${auto.next_timer_at}|` : ""}${auto.next_timer_spec ? `;规则|${auto.next_timer_spec}|` : ""}"><span>定时任务</span><b>${auto.timers_enabled ?? 0} / ${auto.timers_total ?? 0}</b></div>
          <div class="mon-mini-stat"><span>共享技能 / 冲突</span><b class="${(auto.sync_conflicts || 0) > 0 ? "is-warn" : ""}">${auto.skills_count ?? 0} / ${auto.sync_conflicts ?? 0}</b></div>
        </div>`;
        nodesPanelHTML = `<section class="mon-panel" data-eval-panel="nodes">
          <header class="mon-panel-head"><h3>节点、引擎与自动化</h3><span class="mon-panel-sub">引擎成功率 · 连通与定时任务</span></header>
          <div class="mon-sub-lbl">各引擎任务与成功率</div>
          <div class="mon-eng-list">${engHTML}</div>
          <div class="mon-sub-lbl" style="margin-top:10px">节点与自动化</div>
          <div class="mon-node-list">${nodesHTML}</div>
          ${autoHTML}
        </section>`;

        const st = ch.storage || {};
        const stTotal = Math.max(0, Number(st.total_bytes) || 0);
        const stSegs = [
          ["engine_events", st.engine_events_bytes || 0, "is-s1"],
          ["entries", st.entries_bytes || 0, "is-s2"],
          ["triggers", st.triggers_bytes || 0, "is-s3"],
          ["其他表", st.other_bytes || 0, "is-s4"],
        ];
        const stBar = stTotal > 0
          ? `<div class="mon-stack-bar" role="img" aria-label="数据库存储构成">${stSegs.filter(([, v]) => v > 0).map(([lbl, v, cls]) => `<span class="mon-stack-seg ${cls}" style="flex:${v}" data-mon-tip-title="存储 · ${lbl}" data-mon-tip-rows="占用空间|${monFmtBytes(v)}|${cls.replace("is-", "")};占总库比|${((v * 100) / stTotal).toFixed(1)}%|"></span>`).join("")}</div>
             <div class="mon-legend">${stSegs.filter(([, v]) => v > 0).map(([lbl, v, cls]) => `<span class="mon-leg-item"><i class="mon-leg-dot ${cls}"></i>${lbl} <b>${monFmtBytes(v)}</b> (${((v * 100) / stTotal).toFixed(0)}%)</span>`).join("")}</div>`
          : `<div class="mon-chart-empty">暂无存储统计</div>`;
        const poolPills = `<div class="mon-pill-grid">
          <div class="mon-mini-stat"><span>WAL 大小</span><b>${monFmtBytes(st.wal_bytes || 0)}</b></div>
          <div class="mon-mini-stat"><span>锁等待</span><b class="${(st.wait_count || 0) > 0 ? "is-warn" : "is-ok"}">${st.wait_count ?? 0}</b></div>
          <div class="mon-mini-stat"><span>忙错次数</span><b class="${(st.busy_count || 0) > 0 ? "is-err" : "is-ok"}">${st.busy_count ?? 0}</b></div>
          <div class="mon-mini-stat"><span>最长事务</span><b>${Number(st.max_tx_ms || 0).toFixed(1)} ms</b></div>
        </div>`;
        const inf = ch.infra || {};
        const certDays = inf.cert_days_left != null ? Number(inf.cert_days_left) : null;
        const certCls = certDays == null ? "is-nodata" : (certDays < 1.5 ? "is-err" : (certDays < 2.5 ? "is-warn" : "is-ok"));
        const certTxt = certDays == null ? "—" : `${certDays.toFixed(1)} 天`;
        const infraHTML = `<div class="mon-pill-grid" style="margin-top:8px">
          <div class="mon-mini-stat" data-mon-tip-title="Hub 固定出口代理" data-mon-tip-rows="地址|${inf.proxy_addr || "127.0.0.1:18793"}|;连通性|${inf.proxy_up ? "正常" : "不可达"}|${inf.proxy_up ? "ok" : "err"}"><span>出口代理</span><b class="${inf.proxy_up ? "is-ok" : "is-err"}">${inf.proxy_up ? "正常" : "异常"}</b></div>
          <div class="mon-mini-stat" data-mon-tip-title="HTTPS 短效证书" data-mon-tip-rows="剩余有效|${certTxt}|${certCls.replace("is-", "")}${inf.cert_not_after ? `;到期时间|${inf.cert_not_after}|` : ""}"><span>HTTPS 证书</span><b class="${certCls}">${certTxt}</b></div>
        </div>`;
        storagePanelHTML = `<section class="mon-panel mon-panel-wide" data-eval-panel="storage">
          <header class="mon-panel-head"><h3>存储、代理与底座水位</h3><span class="mon-panel-sub">herd.db ${stTotal ? monFmtBytes(stTotal) : "—"} · SQLite 与网络</span></header>
          <div class="mon-split">
            <div class="mon-col">
              <div class="mon-sub-lbl">表容量占比</div>
              ${stBar}
            </div>
            <div class="mon-col">
              <div class="mon-sub-lbl">连接池、代理与证书</div>
              ${poolPills}
              ${infraHTML}
            </div>
          </div>
        </section>`;
      }
      panelsHTML = `<div class="mon-grid">${utilityPanelHTML}${deliveryHTML}${brainHTML}${nodesPanelHTML}${storagePanelHTML}</div>`;
    }

    const activeHTML = activeSecs.map((sec) => {
      const metrics = Array.isArray(sec.metrics) ? sec.metrics : [];
      return `<section class="eval-sec" data-eval-sec="${esc(sec.id || "")}">
        <header class="eval-sec-head">
          <h3>${esc(sec.label || "")}</h3>
          <span class="eval-sec-cnt">${metrics.length} 项</span>
        </header>
        <div class="eval-grid">
          ${metrics.map((m) => {
            const noData = m.status === "nodata" || m.sample_count === 0;
            const st = noData ? EVAL_STATUS_META.nodata : EVAL_STATUS_META[m.status] || EVAL_STATUS_META.nodata;
            const showHint = Boolean(m.hint && (m.status === "warn" || m.status === "crit" || m.expected === "观察值"));
            return `<article class="eval-card is-${st.cls}" data-metric="${esc(m.id || "")}" title="${esc(m.hint || "")}">
              <div class="eval-card-top">
                <span class="eval-label">${esc(m.label || "")}</span>
                <span class="eval-dot is-${st.cls}" title="${st.label}" aria-label="${st.label}"></span>
              </div>
              <div class="eval-val">${esc(noData ? "—" : m.display || "—")}</div>
              <div class="eval-meta">
                <span>预期 ${esc(m.expected || "—")}</span>
                <span>样本 ${esc(String(m.sample_count ?? 0))}</span>
              </div>
              <p class="eval-hint">${esc(m.scope || win)} · 分母 ${esc(m.denominator || "—")}</p>
              ${showHint ? `<p class="eval-hint">${esc(m.hint)}</p>` : ""}
            </article>`;
          }).join("")}
        </div>
      </section>`;
    }).join("");

    const rawDetailsHTML = activeHTML
      ? `<details class="mon-raw-details"><summary><span>查看全部细分指标与统计口径</span><span class="mon-raw-cnt">${totalMetricCount} 项</span></summary><div class="mon-raw-body">${activeHTML}</div></details>`
      : readStateHTML("empty", "暂无监控数据");

    const futureHTML = inactiveSecs.length
      ? `<p class="eval-future">待后续阶段点亮：${inactiveSecs.map((s) => esc(s.label || "")).join(" · ")}</p>`
      : "";

    const uptimeTxt = monUptime(r?.started_at);
    const diagAttn = issues.length > 0 || ov.cls === "warn" || ov.cls === "crit";

    return `<div class="eval-page">
      <div class="eval-bar">
        <div class="eval-status-group">
          ${uptimeTxt ? `<span class="eval-time">${esc(uptimeTxt)}</span>` : `<span class="eval-time">${esc(EVAL_WIN_LABELS[win] || win)}</span>`}
          ${r?.generated_at ? `<span class="eval-time">更新于 ${esc(when(r.generated_at))}</span>` : ""}
        </div>
        <div class="eval-controls">
          <div class="eval-win" role="tablist" aria-label="统计窗口">
            ${EVAL_WINDOWS.map(([k, lab]) => `<button type="button" role="tab" aria-selected="${win === k}" class="${win === k ? "on" : ""}" data-eval-win="${k}">${lab}</button>`).join("")}
          </div>
          <button type="button" class="btn small ghost eval-refresh" data-eval-refresh title="立即刷新">
            <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12a9 9 0 0 1-15.4 6.4L3 16"/><path d="M3 21v-5h5"/><path d="M3 12a9 9 0 0 1 15.4-6.4L21 8"/><path d="M21 3v5h-5"/></svg>
            <span>刷新</span>
          </button>
          <button type="button" class="btn small eval-diag-top${diagAttn ? " is-attn" : ""}" data-eval-diagnose="top" title="确认后跳转主脑并自动发送当前窗口与异常诊断请求（不影响已有草稿）">
            ${EVAL_DIAG_ICO}<span>一键让主脑诊断</span>
          </button>
        </div>
      </div>
      ${kpiHTML}
      ${issuesHTML}
      ${panelsHTML}
      ${rawDetailsHTML}
      ${futureHTML}
      <div class="mon-tip" id="mon-tip" hidden></div>
    </div>`;
  }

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
    const r = 15, c = 2 * Math.PI * r;
    const clamped = pct == null ? 0 : Math.max(0, Math.min(100, Number(pct) || 0));
    const dash = pct == null ? 0 : (c * clamped) / 100;
    return `<svg class="mon-ring is-${cls || "nodata"}" viewBox="0 0 38 38" aria-hidden="true">
      <circle class="mon-ring-bg" cx="19" cy="19" r="${r}"/>
      <circle class="mon-ring-fg" cx="19" cy="19" r="${r}" stroke-dasharray="${dash.toFixed(1)} ${c.toFixed(1)}" transform="rotate(-90 19 19)"/>
    </svg>`;
  }
  function monSparkSVG(vals, cls) {
    const arr = (vals || []).map((v) => Math.max(0, Number(v) || 0));
    const nonZero = arr.filter((v) => v > 0);
    if (!arr.length || !nonZero.length) {
      return `<svg class="mon-spark is-nodata" viewBox="0 0 80 26" aria-hidden="true"><line x1="2" y1="18" x2="78" y2="18" stroke="currentColor" stroke-width="1.4" stroke-dasharray="2 3" opacity=".35"/></svg>`;
    }
    const max = Math.max(...arr, 1);
    const step = arr.length > 1 ? 74 / (arr.length - 1) : 0;
    const pts = arr.map((v, i) => [3 + i * step, 23 - (v / max) * 19]);
    const line = pts.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(" ");
    const area = `M3,24 ${pts.map(([x, y]) => `L${x.toFixed(1)},${y.toFixed(1)}`).join(" ")} L${pts[pts.length - 1][0].toFixed(1)},24 Z`;
    const last = pts[pts.length - 1];
    return `<svg class="mon-spark is-${cls || "ok"}" viewBox="0 0 80 26" aria-hidden="true">
      <path class="mon-spark-area" d="${area}"/>
      <polyline class="mon-spark-line" points="${line}" fill="none"/>
      <circle class="mon-spark-dot" cx="${last[0].toFixed(1)}" cy="${last[1].toFixed(1)}" r="2.2"/>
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
        p95 > 0 ? `唤醒 P95|${(p95 / 1000).toFixed(2)}s|` : "",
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

  function evalHTML(r) {
    const ov = EVAL_OVERALL_META[r?.overall_status] || EVAL_OVERALL_META.idle;
    const win = ["24h", "7d", "all"].includes(r?.window) ? r.window : evalWindow;
    const sections = Array.isArray(r?.sections) ? r.sections : [];
    const activeSecs = sections.filter((s) => s && s.active);
    const inactiveSecs = sections.filter((s) => s && !s.active);
    const anomalies = Array.isArray(r?.anomalies) ? r.anomalies : [];
    const metricMap = new Map();
    let totalMetricCount = 0;
    for (const sec of activeSecs) {
      for (const m of (Array.isArray(sec.metrics) ? sec.metrics : [])) {
        if (m?.id) metricMap.set(m.id, m);
        totalMetricCount++;
      }
    }
    const ch = r?.charts || null;

    // 4 Executive KPI cards (with SVG Rings & Sparkline)
    const mDisp = metricMap.get("dispatch_first_success");
    const mResP95 = metricMap.get("result_delivery_p95_s");
    const mFirstPass = metricMap.get("delivery_first_pass_pct");
    const mWinOn = metricMap.get("win_online_pct");
    const dispCls = !mDisp || mDisp.status === "nodata" ? "nodata" : mDisp.status;
    const resCls = !mResP95 || mResP95.status === "nodata" ? "nodata" : mResP95.status;
    const fpCls = !mFirstPass || mFirstPass.status === "nodata" ? "nodata" : mFirstPass.status;
    const winCls = !mWinOn || mWinOn.status === "nodata" ? "nodata" : mWinOn.status;
    const dispPct = mDisp && mDisp.status !== "nodata" ? mDisp.value : null;
    const fpPct = mFirstPass && mFirstPass.status !== "nodata" ? mFirstPass.value : null;
    const trendP95s = (ch?.trend || []).map((b) => (Number(b.p95_ms) || 0) / 1000);
    const winShort = mWinOn && mWinOn.status !== "nodata" && mWinOn.value != null ? `${Math.round(mWinOn.value)}%` : "—";
    const dbTotal = ch?.storage?.total_bytes ? monFmtBytes(ch.storage.total_bytes) : (mWinOn?.display || "—");
    const dbSub = ch?.storage?.total_bytes
      ? `WAL ${monFmtBytes(ch.storage.wal_bytes || 0)} · Win ${winShort}`
      : `样本 ${mWinOn?.sample_count ?? 0}`;

    const kpiHTML = activeSecs.length ? `<div class="mon-kpi-grid" aria-label="核心健康指标">
      <article class="mon-kpi is-${dispCls}">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">派发一次成功率</span>
          <div class="mon-kpi-val">${esc(dispPct == null ? "—" : `${dispPct.toFixed(1)}%`)}</div>
          <span class="mon-kpi-sub">${esc(mDisp && mDisp.sample_count ? `样本 ${mDisp.sample_count} · 预期 ${mDisp.expected}` : "暂无样本")}</span>
        </div>
        ${monRingSVG(dispPct, dispCls)}
      </article>
      <article class="mon-kpi is-${resCls}">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">结果投递 P95</span>
          <div class="mon-kpi-val">${esc(!mResP95 || mResP95.status === "nodata" ? "—" : mResP95.display)}</div>
          <span class="mon-kpi-sub">${esc(mResP95 && mResP95.sample_count ? `${mResP95.sample_count} 样本 · <30s` : "暂无样本")}</span>
        </div>
        ${monSparkSVG(trendP95s, resCls)}
      </article>
      <article class="mon-kpi is-${fpCls}">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">首交验收通过率</span>
          <div class="mon-kpi-val">${esc(fpPct == null ? "—" : `${fpPct.toFixed(1)}%`)}</div>
          <span class="mon-kpi-sub">${esc(ch?.outcomes?.pending_review ? `待验 ${ch.outcomes.pending_review} 项 · 预期 ≥75%` : (mFirstPass && mFirstPass.sample_count ? `样本 ${mFirstPass.sample_count} · 预期 ≥75%` : "暂无样本"))}</span>
        </div>
        ${monRingSVG(fpPct, fpCls)}
      </article>
      <article class="mon-kpi is-${winCls}">
        <div class="mon-kpi-body">
          <span class="mon-kpi-lbl">${ch?.storage?.total_bytes ? "数据库与节点" : "Windows 在线率"}</span>
          <div class="mon-kpi-val">${esc(dbTotal)}</div>
          <span class="mon-kpi-sub">${esc(dbSub)}</span>
        </div>
        <div class="mon-kpi-badge is-${winCls}"><span class="eval-dot is-${winCls}"></span><span>${winCls === "ok" ? "在线" : (winCls === "nodata" ? "—" : "异常")}</span></div>
      </article>
    </div>` : "";

    // Visual Panels (3 visual chart panels in a clean responsive grid)
    let panelsHTML = "";
    if (ch) {
      // Zone 1: Outcomes stacked bar + Trend chart + Latency gauges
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
        ["结果唤醒 P50", lat.result_p50_s, 30, "s"],
        ["结果唤醒 P95", lat.result_p95_s, 30, "s"],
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

      // Zone 2: Engines breakdown + Nodes health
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

      // Zone 3: Storage breakdown (cohesive Alpine Slate tonal ramp) + SQLite pool health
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

      // Zone 2A: Memory & Dream Health
      const mem = ch.memory || {};
      const upBytes = Number(mem.upfront_bytes) || 0;
      const upBudget = Number(mem.upfront_budget) || 0;
      const upPct = upBudget ? Math.min(100, (upBytes / upBudget) * 100) : 0;
      const upLimit = upBudget ? monFmtBytes(upBudget) : "—";
      const upCls = !upBudget ? "is-nodata" : upBytes > upBudget ? "is-err" : (upBytes > upBudget * 0.85 ? "is-warn" : "is-ok");
      const budP95 = mem.budget_p95_pct != null ? Number(mem.budget_p95_pct) : null;
      const budCls = budP95 == null ? "is-nodata" : (budP95 > 100 ? "is-err" : "is-ok");
      const hitPct = mem.project_hit_pct != null ? Number(mem.project_hit_pct) : null;
      const dreamDays = Array.isArray(mem.dream_days) ? mem.dream_days : [];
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
      const memPanelHTML = `<section class="mon-panel">
        <header class="mon-panel-head"><h3>记忆系统与 Dream</h3><span class="mon-panel-sub">总计 ${monFmtBytes(mem.total_bytes || 0)} · ${mem.notes_count || 0} 篇笔记</span></header>
        <div class="mon-meters">
          <div class="mon-meter-row" data-mon-tip-title="公共常驻记忆" data-mon-tip-rows="当前体积|${monFmtBytes(upBytes)}|${upCls.replace("is-", "")};建议上限|${upLimit}|;活跃任务|${mem.open_tasks || 0} 项|;已归档|${mem.done_tasks || 0} 项|">
            <div class="mon-meter-head"><span>公共常驻记忆（建议上限 ${upLimit}）</span><b class="${upCls}">${monFmtBytes(upBytes)}</b></div>
            <div class="mon-meter-track"><span class="mon-meter-fill ${upCls}" style="width:${upPct.toFixed(1)}%"></span></div>
          </div>
          <div class="mon-meter-row" data-mon-tip-title="首包预算占比 P95" data-mon-tip-rows="预算占比|${budP95 == null ? "—" : budP95.toFixed(1) + "%"}|${budCls.replace("is-", "")};正常|≤ 100%|;样本|含记忆来源的已确认首包|;项目命中|${hitPct == null ? "—" : hitPct.toFixed(1) + "%"}|ok;跨项目误注|${mem.cross_project_leaks || 0} 次|${(mem.cross_project_leaks || 0) > 0 ? "err" : "ok"}">
            <div class="mon-meter-head"><span>首包预算占比 P95</span><b class="${budCls}">${budP95 == null ? "—" : `${budP95.toFixed(1)}%`}</b></div>
            <div class="mon-meter-track"><span class="mon-meter-fill ${budCls}" style="width:${Math.min(100, budP95 || 0).toFixed(1)}%"></span></div>
          </div>
        </div>
        <div class="mon-pill-grid">
          <div class="mon-mini-stat"><span>项目命中</span><b class="is-ok">${hitPct == null ? "—" : `${hitPct.toFixed(0)}%`}</b></div>
          <div class="mon-mini-stat"><span>跨项误注</span><b class="${(mem.cross_project_leaks || 0) > 0 ? "is-err" : "is-ok"}">${mem.cross_project_leaks ?? 0}</b></div>
          <div class="mon-mini-stat"><span>待审提案</span><b class="${(mem.overdue_proposals || 0) > 0 ? "is-warn" : ""}">${mem.pending_proposals ?? 0}${mem.overdue_proposals ? ` (${mem.overdue_proposals}逾期)` : ""}</b></div>
          <div class="mon-mini-stat"><span>活跃/归档</span><b>${mem.open_tasks ?? 0} / ${mem.done_tasks ?? 0}</b></div>
        </div>
        <div>
          <div class="mon-sub-lbl">近 7 天夜间 Dream 打卡（${dreamRan}/${dreamDays.length || 7} 天 · 归档 ${mem.dream_archive_count ?? 0}）</div>
          <div class="mon-dream-strip">${dreamCells || `<div class="mon-chart-empty">暂无 Dream 日志</div>`}</div>
        </div>
      </section>`;

      // Zone 2B: Brain & Quota/Auth Radar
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
      const brainPanelHTML = `<section class="mon-panel">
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

      // Automation & Infra strips for Panels 3 & 4
      const auto = ch.automation || {};
      const autoHTML = `<div class="mon-pill-grid" style="margin-top:4px">
        <div class="mon-mini-stat" data-mon-tip-title="定时任务" data-mon-tip-rows="已启用|${auto.timers_enabled || 0} / ${auto.timers_total || 0}|ok${auto.next_timer_at ? `;下次触发|${auto.next_timer_at}|` : ""}${auto.next_timer_spec ? `;规则|${auto.next_timer_spec}|` : ""}"><span>定时任务</span><b>${auto.timers_enabled ?? 0} / ${auto.timers_total ?? 0}</b></div>
        <div class="mon-mini-stat"><span>共享技能 / 冲突</span><b class="${(auto.sync_conflicts || 0) > 0 ? "is-warn" : ""}">${auto.skills_count ?? 0} / ${auto.sync_conflicts ?? 0}</b></div>
      </div>`;

      const inf = ch.infra || {};
      const certDays = inf.cert_days_left != null ? Number(inf.cert_days_left) : null;
      const certCls = certDays == null ? "is-nodata" : (certDays < 1.5 ? "is-err" : (certDays < 2.5 ? "is-warn" : "is-ok"));
      const certTxt = certDays == null ? "—" : `${certDays.toFixed(1)} 天`;
      const infraHTML = `<div class="mon-pill-grid" style="margin-top:4px">
        <div class="mon-mini-stat" data-mon-tip-title="Hub 固定出口代理" data-mon-tip-rows="地址|${inf.proxy_addr || "127.0.0.1:18793"}|;连通性|${inf.proxy_up ? "正常" : "不可达"}|${inf.proxy_up ? "ok" : "err"}"><span>出口代理</span><b class="${inf.proxy_up ? "is-ok" : "is-err"}">${inf.proxy_up ? "正常" : "异常"}</b></div>
        <div class="mon-mini-stat" data-mon-tip-title="HTTPS 短效证书" data-mon-tip-rows="剩余有效|${certTxt}|${certCls.replace("is-", "")}${inf.cert_not_after ? `;到期时间|${inf.cert_not_after}|` : ""}"><span>HTTPS 证书</span><b class="${certCls}">${certTxt}</b></div>
      </div>`;

      panelsHTML = `<div class="mon-grid">
        <section class="mon-panel mon-panel-wide">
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
            </div>
          </div>
        </section>
        ${memPanelHTML}
        ${brainPanelHTML}
        <section class="mon-panel">
          <header class="mon-panel-head"><h3>节点、引擎与自动化</h3><span class="mon-panel-sub">引擎成功率 · 连通与定时任务</span></header>
          <div class="mon-sub-lbl">各引擎任务与成功率</div>
          <div class="mon-eng-list">${engHTML}</div>
          <div class="mon-sub-lbl" style="margin-top:10px">节点与自动化</div>
          <div class="mon-node-list">${nodesHTML}</div>
          ${autoHTML}
        </section>
        <section class="mon-panel">
          <header class="mon-panel-head"><h3>存储、代理与底座水位</h3><span class="mon-panel-sub">herd.db ${stTotal ? monFmtBytes(stTotal) : "—"} · SQLite 与网络</span></header>
          <div class="mon-sub-lbl">表容量占比</div>
          ${stBar}
          <div class="mon-sub-lbl" style="margin-top:10px">连接池、代理与证书</div>
          ${poolPills}
          ${infraHTML}
        </section>
      </div>`;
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

    const anomHTML = anomalies.length ? `<section class="eval-anomalies" aria-label="异常摘要">
      <header class="eval-sec-head">
        <h3>近期异常摘要</h3>
        <span class="eval-sec-cnt is-warn">${anomalies.length} 项</span>
      </header>
      <div class="eval-anom-list">
        ${anomalies.map((a) => {
          const sevCls = a.severity === "crit" ? "crit" : "warn";
          const sevLabel = a.severity === "crit" ? "严重" : "告警";
          return `<article class="eval-anom is-${sevCls}">
            <div class="eval-anom-head">
              <span class="eval-sev is-${sevCls}">${sevLabel}</span>
              <b class="eval-anom-title">${esc(a.title || "")}</b>
            </div>
            ${a.detail ? `<p class="eval-anom-detail">${esc(a.detail)}</p>` : ""}
            ${a.cli_hint ? `<div class="eval-cli"><code>${esc(a.cli_hint)}</code><button type="button" class="btn small ghost eval-copy" data-eval-copy="${esc(a.cli_hint)}">复制命令</button></div>` : ""}
          </article>`;
        }).join("")}
      </div>
    </section>` : "";

    const rawDetailsHTML = activeHTML
      ? `<details class="mon-raw-details"><summary><span>查看全部细分指标与统计口径</span><span class="mon-raw-cnt">${totalMetricCount} 项</span></summary><div class="mon-raw-body">${activeHTML}</div></details>`
      : readStateHTML("empty", "暂无监控数据");

    const futureHTML = inactiveSecs.length
      ? `<p class="eval-future">待后续阶段点亮：${inactiveSecs.map((s) => esc(s.label || "")).join(" · ")}</p>`
      : "";

    const uptimeTxt = monUptime(r?.started_at);

    return `<div class="eval-page">
      <div class="eval-bar">
        <div class="eval-status-group">
          <span class="eval-overall is-${ov.cls}"><span class="eval-dot is-${ov.cls}"></span><span>${ov.label}</span></span>
          ${uptimeTxt ? `<span class="eval-time">${esc(uptimeTxt)}</span>` : ""}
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
        </div>
      </div>
      ${kpiHTML}
      ${panelsHTML}
      ${anomHTML}
      ${rawDetailsHTML}
      ${futureHTML}
      <div class="mon-tip" id="mon-tip" hidden></div>
    </div>`;
  }


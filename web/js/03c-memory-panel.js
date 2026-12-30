  // ───────────────────────────── memory: what Collie keeps between sessions
  let memEditing = false;
  registerAutoReloadBlocker(() => {
    if (view !== "memory") return "";
    if (memEditing) return "memory-editing";
    if (memCreatingNote) return "memory-creating-note";
    if (memCreatingSkill) return "memory-creating-skill";
    if (String(memArchiveFilter || "").trim()) return "memory-archive-filter";
    return "";
  });
  const kb = (n) => (n / 1024).toFixed(1) + " KB";
  const dayTime = (t) => {
    const d = new Date(t), today = new Date().toDateString(), tmr = new Date(Date.now() + 864e5).toDateString();
    const hm = d.toTimeString().slice(0, 5);
    return d.toDateString() === today ? "今天 " + hm : d.toDateString() === tmr ? "明天 " + hm : `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
  };
  const isDefaultSeedText = (name, text) => {
    const t = String(text || "").trim();
    if (name === "instructions.md") return !t || t === "# Instructions from the human";
    if (name === "notes/index.md") return !t || /^#\s*Notes\s+One line per file in this folder\.?$/i.test(t.replace(/\s+/g, " "));
    return !t;
  };
  function memoryHTML(r, tab = "active") {
    const files = (r.files || []).map((f) => memResolvedFile(f, "file"));
    const skills = (r.skills || []).map((s) => memResolvedSkill(s));
    const dreams = (r.dreams || []).map((d) => memResolvedFile(d, "dream"));
    const by = (f) => files.filter(f);
    const upFront = Number(r.up_front) || 0;
    const msgSize = typeof r.messages_size === "number" ? r.messages_size : Math.max(0, (r.loaded || 0) - (upFront || 0));
    const budget = Number(r.budget) || 0;
    const over = budget > 0 && upFront > budget;
    const limitLabel = budget ? kb(budget) : "—";
    const bd = r.breakdown || {};
    const insB = bd.instructions ?? (files.find((f) => f.name === "instructions.md")?.size || 0);
    const idxB = bd.index ?? (files.find((f) => f.name === "notes/index.md")?.size || 0);
    const tskB = bd.tasks || 0;
    const segPct = (b) => budget ? Math.min(100, Math.max(b > 0 ? 1.5 : 0, (b / budget) * 100)).toFixed(1) : "0";

    const ins = by((f) => f.name === "instructions.md");
    const tasks = by((f) => /^tasks\/[^/]+\.md$/.test(f.name));
    const topicNotes = by((f) => f.name.startsWith("notes/") && f.name !== "notes/index.md").sort((a, b) => a.name.localeCompare(b.name));
    const indexFile = files.find((f) => f.name === "notes/index.md");
    const done = by((f) => f.name.startsWith("tasks/done/")).sort((a, b) => new Date(b.mod) - new Date(a.mod));
    const archivedDocs = by((f) => f.name.startsWith("archive/")).sort((a, b) => new Date(b.mod) - new Date(a.mod));
    const msgs = by((f) => f.name === "messages.md");
    const legacy = by((f) => f.legacy);
    const sharedSkillsN = skills.filter((s) => s.scope === "shared").length;
    const routerSkillsN = skills.length - sharedSkillsN;

    const dreamClock = r.dream_at && r.dream_at !== "off" ? `每日 ${r.dream_at}` : "自动计划已关闭";
    const dreamSub = r.dreaming
      ? `<b>正在回顾近期对话并整合记忆…</b> 整理完成后自动恢复，期间发来的消息会安全排队。`
      : `上次整理：<b>${r.last_dream ? dayTime(r.last_dream) : "尚未执行"}</b> · 下次计划：<b>${r.next_dream ? dayTime(r.next_dream) : dreamClock}</b>`;
    const firstLine = (t, dflt) => String(t || "").split("\n").filter((l) => !/^\s*#/.test(l)).map((l) => l.replace(/^[>*\-\s]+/, "").replace(/`|\*\*/g, "").trim()).find(Boolean) || dflt;
    const titleFromMd = (t, fallback) => {
      const h = String(t || "").split("\n").map((l) => l.trim()).find((l) => /^#+\s+/.test(l));
      return h ? h.replace(/^#+\s+/, "").trim() : fallback;
    };

    // Parse notes/index.md lines (`foo.md — summary` or `- foo.md: summary`) for quick descriptions
    const indexDescMap = new Map();
    if (indexFile?.text) {
      for (const raw of indexFile.text.split("\n")) {
        const m = /^\s*(?:[-*]\s*)?`?([a-zA-Z0-9._/-]+\.md)`?\s*(?:—|–|-|:|：)\s*(.+)$/.exec(raw.trim());
        if (m) {
          const k = m[1].startsWith("notes/") ? m[1] : "notes/" + m[1];
          indexDescMap.set(k, m[2].trim());
        }
      }
    }

    const crew = (f) => {
      const latest = new Map();
      for (const w of sup.workers) if (!latest.has(w.name) || new Date(w.created_at) > new Date(latest.get(w.name).created_at)) latest.set(w.name, w);
      const ws = [...latest.values()].filter((w) => new RegExp(`(^|[^\\w-])${w.name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?![\\w-])`).test(f.text || ""));
      if (!ws.length) return "";
      return `<span class="mem-crew">${ws.map((w) => {
        const link = !w.ended && workerHref(w.name), past = !link && workerHist(w.name, w.created_at);
        const href = link || (past ? `#/h/${encodeURIComponent(past.id)}` : "");
        const st = workerStatus(w);
        return `<a ${href ? `href="${href}"` : ""} title="${esc((KIND_LABEL[w.kind] || w.kind) + " · " + (STATUS_LABEL[st] || st))}"><span class="dot ${esc(st)}"></span>${esc(w.name)}</a>`;
      }).join("")}</span>`;
    };
    const emptyIcon = '<svg viewBox="0 0 24 24"><path d="M5 4.5A2.5 2.5 0 0 1 7.5 2H19v18H7.5A2.5 2.5 0 0 0 5 22.5z"/><path d="M9 7h6M9 11h6"/></svg>';
    const skillIcon = '<svg viewBox="0 0 24 24"><path d="M12 2l2.4 5.2L20 9.6l-5.6 2.4L12 17.2 9.6 12 4 9.6l5.6-2.4z"/><path d="M19 15l1.1 2.4L22.5 18.5 20.1 19.6 19 22l-1.1-2.4-2.4-1.1 2.4-1.1z"/></svg>';

    const renderInstructionsMD = (fOrTxt) => {
      const txt = typeof fOrTxt === "string" ? fOrTxt : fOrTxt?.text;
      const lines = String(txt || "").split("\n").map((l) => l.trim()).filter((l) => l && !/^#/.test(l));
      if (!lines.length) return "";
      const items = lines.map((l) => {
        const stripped = l.replace(/^[-*]\s+/, "");
        const inferred = /^\(inferred\)\s*/i.test(stripped) || /（inferred）|\(inferred\)\s*$/i.test(stripped);
        const clean = stripped.replace(/^\(inferred\)\s*/i, "").replace(/\s*(?:（inferred）|\(inferred\))\s*$/i, "");
        const tag = inferred ? ` <span class="mem-infer-tag" title="做梦会话从多次对话习惯中自动归纳出的隐性偏好">做梦推断</span>` : "";
        const inlineHtml = md(clean)
          .replace(/^<p>([\s\S]*?)<\/p>\s*$/, "$1")
          .replace(/<code>notes\/([a-zA-Z0-9._-]+\.md)<\/code>/g, (_, fn) =>
            `<button type="button" class="mem-inline-note" data-mem-jump="notes" data-mem-note="notes/${esc(fn)}">notes/${esc(fn)}</button>`)
          .replace(/(^|>|[\s（(，、：:])notes\/([a-zA-Z0-9._-]+\.md)/g, (_, pre, fn) =>
            `${pre}<button type="button" class="mem-inline-note" data-mem-jump="notes" data-mem-note="notes/${esc(fn)}">notes/${esc(fn)}</button>`);
        return `<li>${inlineHtml}${tag}</li>`;
      }).join("");
      return `<ul class="mem-ins-list">${items}</ul>`;
    };

    const renderSnapshot = (f) => {
      const items = [];
      let heading = "";
      for (let line of f.text.split(/\r?\n/)) {
        line = line.trim();
        if (!line) continue;
        if (!items.length && line.startsWith("# ")) {
          heading = `<p>${esc(line.slice(2))}</p>`;
          continue;
        }
        // Older snapshots flattened and clipped Markdown before saving it.
        // A dangling fence belongs only to its own reply.
        line = line.replace(/^-\s+/, "")
          .replace(/(`{3,}|~{3,}).*?(?:\1|$)/g, "[代码块]")
          .replace(/!?\[([^\]]+)\]\([^)]*(?:\)|$)/g, "$1")
          .replace(/\*\*|__|~~|`/g, "");
        items.push(`<li>${esc(line)}</li>`);
      }
      return heading + `<ul>${items.join("")}</ul>`;
    };

    const card = (f, o = {}) => {
      const edit = !f.legacy && o.edit !== false;
      const loaded = f._loaded !== false;
      const seedOnly = loaded && isDefaultSeedText(f.name, f.text);
      const summarySub = !loaded
        ? (o.sub ?? (f.size > 0 ? "展开后按需加载正文" : "空文件"))
        : seedOnly ? (o.seedHint || "尚未写入内容") : (o.sub ?? firstLine(f.text, ""));
      const customBody = loaded && !seedOnly && o.customView ? o.customView(f) : "";
      const viewBody = !loaded
        ? (f._err
          ? `<div class="mem-seed-empty"><span>加载失败：${esc(f._err)}</span><button type="button" class="btn small" data-mem-reload="${esc(f.path)}">重试</button></div>`
          : `<div class="mem-seed-empty"><span>正在按需加载正文…</span></div>`)
        : seedOnly
          ? `<div class="mem-seed-empty"><span>${esc(o.seedDesc || "尚未填写内容。点击右侧按钮即可直接编辑保存。")}</span>${edit ? `<button type="button" class="btn small" data-act="mem-edit">立即填写</button>` : ""}</div>`
          : (customBody || md(f.text));
      const delBtn = o.deletable ? `<button type="button" class="btn small danger-ghost" data-act="mem-del" data-del-path="${esc(f.name)}">删除</button>` : "";
      return `<details class="mem-fold" ${o.open ? "open" : ""} data-path="${esc(f.name)}" data-mem-path="${esc(f.path)}"><summary>
          <span class="mono mem-name">${esc(o.label || f.name)}</span><span class="grow">${esc(summarySub)}</span><span class="muted mono" style="font-size:11.5px">${kb(f.size)}</span></summary>
        <div class="mem-body msg assistant" data-view>${viewBody}</div>
        ${edit || o.deletable ? `<div class="mem-tools">${o.crew && loaded ? crew(f) : ""}<span class="muted grow">${esc(dayTime(f.mod))} 更新</span>${delBtn}${edit ? `<button type="button" class="btn small" data-act="mem-edit">编辑</button>` : ""}</div>` : ""}
        ${edit ? `<form class="mem-edit" hidden><textarea name="text" spellcheck="false">${esc(f.text)}</textarea>
          <div class="form-actions"><span class="muted grow">保存至 Hub 主本并自动同步到运行中的 Collie 节点。</span><button type="button" class="btn small" data-act="mem-cancel">取消</button><button class="btn primary small">保存修改</button></div></form>` : ""}
      </details>`;
    };

    // ── Top Overview Bento + Architectural Flowchart (shown ONLY on 核心预载 tab) ──
    const dreamTimeShort = r.dream_at && r.dream_at !== "off" ? r.dream_at : "手动";
    const overviewHTML = `<div class="mem-bento">
      <div class="mem-stat-card">
        <div class="mem-stat-top">
          <span class="mem-stat-label"><svg viewBox="0 0 24 24"><rect x="3" y="5" width="18" height="14" rx="2.5"/><path d="M7 15h4M7 10h10"/></svg>公共常驻记忆</span>
          <span class="badge ${over ? "candidate" : "ok"}">${over ? "超出建议值 · 建议做梦精简" : "精简健康"}</span>
        </div>
        <div class="mem-meter-row">
          <span>${kb(upFront)} <small>/ 建议上限 ${limitLabel}</small></span>
          <small class="mono" title="所有记忆与自建 Skill 均以 Hub 为权威主本">${esc(tilde(r.dir))}（Hub 主本）</small>
        </div>
        <div class="mem-meter seg ${over ? "warn" : ""}">
          <i class="seg-ins" style="width:${segPct(insB)}%" title="长期指令 ${kb(insB)}"></i>
          <i class="seg-idx" style="width:${segPct(idxB)}%" title="笔记目录索引 ${kb(idxB)}"></i>
          <i class="seg-tsk" style="width:${segPct(tskB)}%" title="动态任务索引 ${kb(tskB)}"></i>
          ${bd.legacy ? `<i class="seg-idx" style="width:${segPct(bd.legacy)}%" title="旧版记忆 ${kb(bd.legacy)}"></i>` : ""}
        </div>
        <div class="mem-legend">
          <span><b class="lg-dot ins"></b>指令 ${kb(insB)}</span>
          <span><b class="lg-dot idx"></b>目录 ${kb(idxB)}</span>
          <span><b class="lg-dot tsk"></b>任务索引 ${kb(tskB)}</span>
          ${bd.legacy ? `<span>旧版记忆 ${kb(bd.legacy)}</span>` : ""}
          ${msgSize > 0 ? `<span class="lg-sep">·</span><span title="Hub 自动维护最近 10 条回复，不计入常驻预算">另附最近回复 ${kb(msgSize)}</span>` : ""}
        </div>
      </div>
      <div class="mem-stat-card">
        <div class="mem-stat-top">
          <span class="mem-stat-label"><svg viewBox="0 0 24 24"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/></svg>夜间记忆整合（做梦）</span>
          <button type="button" class="btn small" data-act="dream-now" ${r.dreaming ? "disabled" : ""}>${r.dreaming ? "整理中…" : "立即整理记忆"}</button>
        </div>
        <div class="mem-stat-sub">${dreamSub}</div>
        <div class="mem-legend">
          <span>专题笔记 <b>${topicNotes.length}</b> 篇</span>
          <span class="lg-sep">·</span>
          <span>Hub 托管 Skill <b>${skills.length}</b> 个${skills.length ? `（共享 ${sharedSkillsN} / 中枢 ${routerSkillsN}）` : ""}</span>
          <span class="lg-sep">·</span>
          <span>已归档任务 <b>${done.length}</b> 项</span>
        </div>
      </div>
    </div>

    <details class="mem-arch-card" ${memArchOpen ? "open" : ""} data-mem-arch>
      <summary class="mem-arch-head">
        <span class="mem-arch-title">
          <svg viewBox="0 0 24 24"><circle cx="6" cy="6" r="2.2"/><circle cx="18" cy="12" r="2.2"/><circle cx="6" cy="18" r="2.2"/><path d="M8.2 6h4.3a3.5 3.5 0 0 1 3.5 3.5v.3M15.8 13.8v.7a3.5 3.5 0 0 1-3.5 3.5H8.2"/></svg>
          <b>记忆与 Skill 流转机制</b>
          <span class="muted">悬停节点看说明 · 点击中间模块可跳转</span>
        </span>
        <span class="mem-arch-cue">${memArchOpen ? "收起" : "展开"}</span>
      </summary>
      <div class="mem-arch-diagram">
        <svg class="mem-flow-svg" viewBox="0 0 940 228" role="img" aria-label="长期记忆与 Skill 流转图">
          <defs>
            <marker id="mf-arr" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto">
              <path class="mf-head" d="M1,1 L7,4 L1,7 z"/>
            </marker>
            <marker id="mf-arr-ok" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto">
              <path class="mf-head-ok" d="M1,1 L7,4 L1,7 z"/>
            </marker>
            <marker id="mf-arr-sig" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto">
              <path class="mf-head-sig" d="M1,1 L7,4 L1,7 z"/>
            </marker>
          </defs>

          <!-- Column Eyebrows -->
          <text class="mf-eyebrow" x="104" y="20" text-anchor="middle">写入来源</text>
          <text class="mf-eyebrow" x="472" y="20" text-anchor="middle">HUB 权威分层存储（${esc(tilde(r.dir))}）</text>
          <text class="mf-eyebrow" x="836" y="20" text-anchor="middle">会话加载端</text>

          <!-- Inbound Manifold Curves (3 -> Hub Junction -> 3 Tiers, zero crossings) -->
          <path class="mf-wire" d="M180,58 C206,58 206,120 224,120"/>
          <path class="mf-wire" d="M180,120 H224"/>
          <path class="mf-wire" d="M180,182 C206,182 206,120 224,120"/>
          <path class="mf-wire" d="M224,120 C242,120 244,68 265,68" marker-end="url(#mf-arr)"/>
          <path class="mf-wire" d="M224,120 C242,120 244,126 265,126" marker-end="url(#mf-arr)"/>
          <path class="mf-wire" d="M224,120 C242,120 244,182 265,182" marker-end="url(#mf-arr)"/>
          <circle class="mf-junc" cx="224" cy="120" r="3.5"/>

          <!-- Hub Soft Container -->
          <rect class="mf-hub-wrap" x="252" y="30" width="440" height="184" rx="15"/>

          <!-- Left Column: 3 Minimal Source Pills -->
          <g class="mf-node" data-mf-title="日常对话与派活（盘中实时写入）" data-mf-tip="并非所有记忆都等做梦才写：平时你说的新规矩当场写入 instructions.md；派发跨轮任务建立 tasks/*.md；子任务跑通的仓库路径与排障命令直接记入 notes/*.md 并更新目录。">
            <rect class="mf-card" x="28" y="36" width="152" height="44" rx="11"/>
            <circle class="mf-dot ok" cx="46" cy="58" r="3.5"/>
            <text class="mf-title" x="58" y="62">日常对话</text>
            <text class="mf-cap" x="166" y="62" text-anchor="end">实时</text>
          </g>

          <g class="mf-node" data-mf-title="凌晨做梦整理（collie-dream 离线精炼）" data-mf-tip="每日 ${esc(dreamTimeShort)} 空闲时独立启动 collie-dream 回顾近期对话与命令日志：压缩去重 instructions.md（归纳隐性习惯标为做梦推断）、完结任务归入 tasks/done/、合并笔记，并将重复 ≥3 次的流程提议固化为 Skill。">
            <rect class="mf-card dream" x="28" y="98" width="152" height="44" rx="11"/>
            <circle class="mf-dot dream" cx="46" cy="120" r="3.5"/>
            <text class="mf-title" x="58" y="124">凌晨做梦</text>
            <text class="mf-cap" x="166" y="124" text-anchor="end">${esc(dreamTimeShort)}</text>
          </g>

          <g class="mf-node" data-mf-title="Hub 自动生成快照（无需模型调用）" data-mf-tip="Hub 在新会话启动前将最近 10 条回复摘要写入 messages.md。生成快照无需模型调用，内联内容会占用模型上下文。">
            <rect class="mf-card" x="28" y="160" width="152" height="44" rx="11"/>
            <circle class="mf-dot sig" cx="46" cy="182" r="3.5"/>
            <text class="mf-title" x="58" y="186">网关快照</text>
            <text class="mf-cap" x="166" y="186" text-anchor="end">自动</text>
          </g>

          <!-- Center Hub Tiers -->
          <g class="mf-node" data-mf-title="第一层：公共常驻记忆（当前 ${kb(upFront)} / 上限 ${limitLabel}）" data-mf-tip="长期指令 instructions.md (${kb(insB)})、笔记目录 notes/index.md (${kb(idxB)})、动态任务索引 (${kb(tskB)}) 和尚未迁移的旧版记忆计入常驻预算。最近回复 (${kb(msgSize)}) 单独统计。">
            <rect class="mf-card tier1" x="268" y="44" width="408" height="48" rx="11"/>
            <circle class="mf-dot ok" cx="286" cy="68" r="3.8"/>
            <text class="mf-title" x="300" y="72">核心预载</text>
            <text class="mf-cap" x="366" y="72">指令 · 目录 · 在途 · 快照</text>
            <text class="mf-badge-ok" x="660" y="72" text-anchor="end">${kb(upFront)}</text>
          </g>

          <g class="mf-node mf-jump" data-mem-jump="notes" data-mf-title="第二层 A：专题经验笔记（共 ${topicNotes.length} 篇 · 点击查看）" data-mf-tip="存放各项目仓库路径、实验口径与机器差异（如 sfd-net.md）。新会话启动不预载正文；聊到对应项目时才顺着 index.md 目录指针精准 Read 所需的那一篇，平时零开销。">
            <rect class="mf-card tier2" x="268" y="102" width="198" height="48" rx="11"/>
            <circle class="mf-dot sig" cx="286" cy="126" r="3.5"/>
            <text class="mf-title" x="300" y="130">经验笔记</text>
            <text class="mf-cap" x="452" y="130" text-anchor="end">${topicNotes.length} 篇 ↗</text>
          </g>

          <g class="mf-node mf-jump" data-mem-jump="skills" data-mf-title="第二层 B：自建 Skill（共 ${skills.length} 个 · 点击管理）" data-mf-tip="权威主本保存在 Hub，分两档：①「Collie 中枢自用」仅供主脑调度续派；②「全节点共享」自动分发到各台电脑。启动仅读触发条件，命中场景才展开 SKILL.md 全文。">
            <rect class="mf-card tier2" x="478" y="102" width="198" height="48" rx="11"/>
            <circle class="mf-dot sig" cx="496" cy="126" r="3.5"/>
            <text class="mf-title" x="510" y="130">自建 Skill</text>
            <text class="mf-cap" x="662" y="130" text-anchor="end">${skills.length} 个 ↗</text>
          </g>

          <g class="mf-node mf-jump" data-mem-jump="archive" data-mf-title="第三层：做梦日记与历史归档（点击查看）" data-mf-tip="包含历次夜间做梦日记 (dreams/*.md，${r.dreams?.length || 0} 篇) 与已结项历史任务 (tasks/done/*.md，${done.length} 项)。永不注入新会话上下文，不占任何 Token 预算，仅供复盘与做梦对比。">
            <rect class="mf-card tier3" x="268" y="160" width="408" height="42" rx="10"/>
            <circle class="mf-dot muted" cx="286" cy="181" r="3.2"/>
            <text class="mf-title muted" x="300" y="185">做梦与归档</text>
            <text class="mf-cap" x="378" y="185">日记 · 历史结项</text>
            <text class="mf-cap" x="660" y="185" text-anchor="end">不加载 ↗</text>
          </g>

          <!-- Outbound Non-Crossing Curves (Hub -> Consumers) -->
          <path class="mf-wire-ok" d="M676,68 C714,68 718,70 754,70" marker-end="url(#mf-arr-ok)"/>
          <text class="mf-edge ok" x="715" y="61" text-anchor="middle">内联</text>

          <path class="mf-wire-dash" d="M676,118 C714,118 718,86 754,86" marker-end="url(#mf-arr-sig)"/>
          <text class="mf-edge sig" x="715" y="106" text-anchor="middle">按需</text>

          <path class="mf-wire-sig" d="M676,134 C714,134 718,162 754,162" marker-end="url(#mf-arr-sig)"/>
          <text class="mf-edge sig" x="715" y="156" text-anchor="middle">同步</text>

          <!-- Right Column: 2 Runtime Targets -->
          <g class="mf-node" data-mf-title="Collie 主脑新会话" data-mf-tip="云端记忆仅服务主脑；仅新建会话时按限额内联公共记忆和近期回复，超限文件通过路径补读。项目规范由仓库 AGENTS.md / .agents/skills/ 自带。">
            <rect class="mf-card" x="758" y="48" width="154" height="58" rx="12"/>
            <text class="mf-title" x="776" y="73">Collie 主脑</text>
            <text class="mf-cap" x="776" y="92">开场预载 + 按需查</text>
          </g>

          <g class="mf-node" data-mf-title="Mac · Windows 所有会话与 Worker" data-mf-tip="设为「全节点共享」的 Skill 会由 Hub 通过隧道自动同步到所有在线电脑的 ~/.agents/skills、~/.codex/skills 与 ~/.claude/skills（带安全标记，不覆盖本地已有技能），任何会话开箱即用。">
            <rect class="mf-card" x="758" y="132" width="154" height="58" rx="12"/>
            <text class="mf-title" x="776" y="157">Mac · Win 节点</text>
            <text class="mf-cap" x="776" y="176">共享 Skill 下发</text>
          </g>
        </svg>
        <p class="mem-arch-note muted">云端记忆仅服务主脑；项目规范由仓库 AGENTS.md / .agents/skills/ 自带。</p>
        <div class="mem-flow-tip" id="mem-flow-tip" hidden></div>
      </div>
    </details>`;

    // ── TAB 1: 核心预载 (active) ──
    if (tab === "active") {
      const indexInteractiveView = (f) => {
        const rows = String(f.text || "").split("\n").map((l) => l.trim()).filter((l) => l && !/^#/.test(l));
        if (!rows.length) return md(f.text);
        return `<div class="mem-idx-list">${rows.map((line) => {
          const m = /^(?:[-*]\s*)?`?([a-zA-Z0-9._/-]+\.md)`?\s*(?:—|–|-|:|：)\s*(.+)$/.exec(line);
          if (!m) return `<div class="mem-idx-row"><span class="mem-idx-desc">${esc(line)}</span></div>`;
          const fn = m[1].replace(/^notes\//, "");
          return `<div class="mem-idx-row">
            <button type="button" class="mono mem-idx-link" data-mem-jump="notes" data-mem-note="notes/${esc(fn)}">${esc(fn)} ↗</button>
            <span class="mem-idx-desc">${esc(m[2])}</span>
          </div>`;
        }).join("")}</div>`;
      };

      return `${overviewHTML}
        ${legacy.length ? `<div class="mem-sec"><div class="mem-sec-hd"><h4>旧版单文件记忆</h4><span class="mem-load-pill must">待下次做梦自动迁移</span></div><div class="card">${legacy.map((f) => card(f, { open: !/archive/i.test(f.name) })).join("")}</div></div>` : ""}

        <div class="mem-sec">
          <div class="mem-sec-hd">
            <h4>长期指令与偏好</h4>
            <span class="mem-load-pill must">每次新会话必读</span>
            <span class="mem-src-pill">你/Collie 实时写入 · 做梦逐条压缩去重</span>
          </div>
          <div class="card">${ins.length
            ? ins.map((f) => card(f, {
                open: true,
                label: "instructions.md",
                sub: "全局行为准则、汇报格式与项目默认路由习惯",
                customView: renderInstructionsMD,
                seedHint: "尚未配置偏好指令",
                seedDesc: "尚未写入长期偏好指令。点击右侧可写下你的常用习惯（如默认语言、代码规范、某类事件的处理原则），Collie 每次开启新会话都会自动遵守。",
              })).join("")
            : `<div class="mem-compact-empty">尚未写入长期偏好指令</div>`}</div>
        </div>

        <div class="mem-sec">
          <div class="mem-sec-hd">
            <h4>进行中的跨轮任务</h4>
            <span class="mem-load-pill must">首轮内联索引，正文按需读取</span>
            <span class="mem-src-pill">派活时自动建立 · 完结后归入 tasks/done/</span>
          </div>
          ${tasks.length
            ? `<div class="card">${tasks.map((f) => card(f, { label: f.name.replace(/^tasks\//, ""), open: true, crew: true, deletable: true })).join("")}</div>`
            : `<div class="mem-compact-empty"><span class="dot idle"></span><span>当前没有未完结的跨轮在途任务 · 新会话此项预载开销 <b>0 B</b></span></div>`}
        </div>

        <div class="mem-sec">
          <div class="mem-sec-hd">
            <h4>经验笔记总目录</h4>
            <span class="mem-load-pill must">每次新会话仅读此目录（不预载笔记正文）</span>
            <span class="mem-src-pill">点击文件名可直达专题笔记</span>
          </div>
          <div class="card">${indexFile
            ? card(indexFile, {
                open: true,
                label: "notes/index.md",
                sub: `共索引 ${topicNotes.length} 篇按需读取的专题经验笔记`,
                customView: indexInteractiveView,
                seedHint: "目录索引为空",
                seedDesc: "当前还没有经验笔记条目。Collie 沉淀新笔记后会自动维护此目录索引。",
              })
            : `<div class="mem-compact-empty">暂无目录索引</div>`}</div>
        </div>

        ${msgs.length ? `<div class="mem-sec">
          <div class="mem-sec-hd">
            <h4>最近回复快照</h4>
            <span class="mem-load-pill must">首轮优先内联最近完整条目</span>
            <span class="mem-src-pill">Hub 自动实时覆写最近 10 条正式回复，防止换会话重复汇报</span>
          </div>
          <div class="card">${msgs.map((f) => card(f, { edit: false, open: false, label: "messages.md", sub: "点击展开查看 Hub 最近自动记录的 10 条主对话回复摘录", customView: renderSnapshot })).join("")}</div>
        </div>` : ""}`;
    }

    // ── TAB 2: 经验笔记 (notes — 2-column Master-Detail Reader) ──
    if (tab === "notes") {
      const allNotes = [...topicNotes, ...(indexFile ? [indexFile] : [])];
      if (!memSelNote || !allNotes.some((f) => f.name === memSelNote)) {
        memSelNote = (topicNotes[0] || indexFile || {}).name || "";
      }
      const curNote = allNotes.find((f) => f.name === memSelNote) || null;
      const newNoteCard = memCreatingNote ? `<form class="card mem-create-card" id="mem-new-note-form">
        <div class="mem-create-hd"><b>新建专题经验笔记</b><span class="muted">保存至 Hub <code>memory/notes/</code> 并自动登记到 <code>index.md</code></span></div>
        <div class="mem-create-grid">
          <label><span>文件名标识</span><input type="text" name="slug" placeholder="例如：sfd-deploy 或 gpu-cluster" required pattern="[a-zA-Z0-9._-]+" spellcheck="false"></label>
          <label><span>一句话目录摘要（写入 index.md）</span><input type="text" name="summary" placeholder="例如：板端 TensorRT 导出命令与常见报错" required></label>
        </div>
        <label class="mem-create-full"><span>笔记正文（Markdown）</span><textarea name="text" rows="8" spellcheck="false" placeholder="# 标题\n\n记录可复用的仓库路径、验证命令与踩坑经验…"></textarea></label>
        <div class="form-actions"><span class="grow"></span><button type="button" class="btn small" data-act="mem-cancel-new-note">取消</button><button class="btn primary small" type="submit">创建笔记</button></div>
      </form>` : "";

      const splitHTML = allNotes.length ? `<div class="mem-split">
        <aside class="mem-nav">
          ${topicNotes.map((f) => {
            const short = f.name.replace(/^notes\//, "");
            const desc = indexDescMap.get(f.name) || firstLine(f.text, short);
            const on = curNote?.name === f.name;
            return `<button type="button" class="mem-nav-item ${on ? "on" : ""}" data-sel-note="${esc(f.name)}">
              <div class="mni-top"><span class="mni-title">${esc(titleFromMd(f.text, short.replace(/\.md$/, "")))}</span><span class="mni-size mono">${kb(f.size)}</span></div>
              <div class="mni-file mono">${esc(short)}</div>
              <div class="mni-sub">${esc(desc)}</div>
            </button>`;
          }).join("")}
          ${indexFile ? `<button type="button" class="mem-nav-item is-index ${curNote?.name === "notes/index.md" ? "on" : ""}" data-sel-note="notes/index.md">
            <div class="mni-top"><span class="mni-title">目录总索引</span><span class="mem-load-pill must">启动预载</span></div>
            <div class="mni-file mono">index.md · ${kb(indexFile.size)}</div>
          </button>` : ""}
        </aside>
        <div class="card mem-reader" ${curNote ? `data-path="${esc(curNote.name)}" data-mem-path="${esc(curNote.path)}"` : ""}>
          ${curNote ? `
            <div class="mem-reader-hd">
              <div class="mrh-main">
                <div class="mrh-title-row">
                  <h3>${esc(titleFromMd(curNote.text, curNote.name.replace(/^notes\//, "")))}</h3>
                  <span class="mono mem-name">${esc(curNote.name)}</span>
                  <span class="mem-load-pill ${curNote.name === "notes/index.md" ? "must" : "lazy"}">${curNote.name === "notes/index.md" ? "每次新会话必读" : "按需读取 · 0 启动开销"}</span>
                </div>
                <div class="mrh-meta muted">${esc(dayTime(curNote.mod))} 更新 · ${kb(curNote.size)}${indexDescMap.get(curNote.name) ? ` · 目录摘要：${esc(indexDescMap.get(curNote.name))}` : ""}</div>
              </div>
              <div class="mrh-acts">
                ${curNote.name !== "notes/index.md" ? `<button type="button" class="btn small danger-ghost" data-act="mem-del" data-del-path="${esc(curNote.name)}">删除</button>` : ""}
                <button type="button" class="btn small" data-act="mem-edit">编辑</button>
              </div>
            </div>
            <div class="mem-body msg assistant" data-view>${curNote._loaded === false
              ? (curNote._err
                ? `<div class="mem-seed-empty"><span>加载失败：${esc(curNote._err)}</span><button type="button" class="btn small" data-mem-reload="${esc(curNote.path)}">重试</button></div>`
                : `<div class="mem-seed-empty"><span>正在按需加载正文…</span></div>`)
              : isDefaultSeedText(curNote.name, curNote.text)
                ? `<div class="mem-seed-empty"><span>尚未填写内容。</span><button type="button" class="btn small" data-act="mem-edit">立即填写</button></div>`
                : md(curNote.text)}</div>
            <div class="mem-tools">${crew(curNote)}<span class="muted grow">存储于 Hub <code>${esc(tilde(r.dir))}/memory/${esc(curNote.name)}</code></span></div>
            <form class="mem-edit" hidden>
              <textarea name="text" spellcheck="false">${esc(curNote.text)}</textarea>
              <div class="form-actions"><span class="muted grow">保存后同步至 Hub 与运行中的 Collie 节点。</span><button type="button" class="btn small" data-act="mem-cancel">取消</button><button class="btn primary small">保存修改</button></div>
            </form>
          ` : ""}
        </div>
      </div>` : `<div class="card"><div class="empty-state"><span class="es-ico">${emptyIcon}</span><b>还没有沉淀的专题经验笔记</b><span>Collie 在跨机排障或执行项目任务后，会自动将值得复用的机器与项目经验归纳到这里。</span></div></div>`;

      return `<div class="mem-sec first">
          <div class="mem-sec-hd">
            <h4>按需检索的专题经验笔记</h4>
            <span class="mem-load-pill lazy">命中话题时才 Read · 不占常驻预算</span>
            <span class="grow"></span>
            ${!memCreatingNote ? `<button type="button" class="btn small" data-act="mem-new-note">+ 新建笔记</button>` : ""}
          </div>
          ${newNoteCard}
          ${splitHTML}
        </div>`;
    }

    // ── TAB 3: 自建技能 (skills — Hub-backed & Multi-Node Synced Skill Studio) ──
    if (tab === "skills") {
      if (!memSelSkill || !skills.some((s) => s.slug === memSelSkill)) {
        memSelSkill = skills[0]?.slug || "";
      }
      const curSkill = skills.find((s) => s.slug === memSelSkill) || null;
      const onlineNodeNames = (state.machines || []).filter((m) => m.online && !isAgentlessHub(m)).map((m) => m.name || m.id);
      const syncTargetDesc = onlineNodeNames.length ? onlineNodeNames.join(" · ") : "所有接入的在线电脑";

      const newSkillCard = memCreatingSkill ? `<form class="card mem-create-card" id="mem-new-skill-form">
        <div class="mem-create-hd"><b>在 Hub 上新建 Skill</b><span class="muted">主本保存在 Hub，支持下发至各台电脑或仅供 Collie 中枢自用</span></div>
        <div class="mem-create-grid">
          <label><span>技能目录标识（slug）</span><input type="text" name="slug" placeholder="例如：sfd-router-eval" required pattern="[a-zA-Z0-9][a-zA-Z0-9._-]*" spellcheck="false"></label>
          <label><span>生效与分发范围</span>
            <select name="scope">
              <option value="shared">全节点共享 — 存 Hub 并自动同步至 ${esc(syncTargetDesc)} 所有 Agent</option>
              <option value="router">Collie 中枢自用 — 存 Hub，仅供 Collie 主脑调度与核验使用</option>
            </select>
          </label>
        </div>
        <label class="mem-create-full"><span>当什么场景下触发此 Skill？（description，启动时仅加载这一句）</span><input type="text" name="description" placeholder="例如：当需要在同一测试名单上对照选域准确率与分割 Dice 时使用。" required></label>
        <label class="mem-create-full"><span>技能执行步骤正文（Markdown，命中后按需加载）</span><textarea name="body" rows="9" spellcheck="false" placeholder="# 技能标题\n\n1. 第一步…\n2. 第二步…"></textarea></label>
        <div class="form-actions"><span class="grow"></span><button type="button" class="btn small" data-act="skill-cancel-new">取消</button><button class="btn primary small" type="submit">保存并同步 Skill</button></div>
      </form>` : "";

      const skillsBody = skills.length ? `<div class="mem-split">
        <aside class="mem-nav">
          ${skills.map((sk) => {
            const on = curSkill?.slug === sk.slug;
            const isShared = sk.scope === "shared";
            return `<button type="button" class="mem-nav-item ${on ? "on" : ""}" data-sel-skill="${esc(sk.slug)}">
              <div class="mni-top">
                <span class="mni-title">${esc(sk.name || sk.slug)}</span>
                <span class="mem-scope-pill ${isShared ? "shared" : "router"}">${isShared ? "全节点共享" : "中枢自用"}</span>
              </div>
              <div class="mni-file mono">${esc(sk.slug)} · ${kb(sk.size)}</div>
              <div class="mni-sub">${esc(sk.description || firstLine(sk.body, "暂无触发说明"))}</div>
            </button>`;
          }).join("")}
        </aside>
        <div class="card mem-reader" ${curSkill ? `data-skill-slug="${esc(curSkill.slug)}" data-skill-scope="${esc(curSkill.scope)}" data-mem-path="${esc(curSkill.path)}"` : ""}>
          ${curSkill ? (() => {
            const isShared = curSkill.scope === "shared";
            const hubRel = isShared ? `skills/${curSkill.slug}/SKILL.md` : `.agents/skills/${curSkill.slug}/SKILL.md`;
            const distText = isShared
              ? `Hub 主本 + 自动分发至 ${syncTargetDesc} 的 ~/.agents/skills · ~/.codex/skills · ~/.claude/skills`
              : `Hub 主本 + 同步至 Collie 主脑目录 (.agents/skills & .claude/skills)，不污染普通项目会话`;
            return `
              <div class="mem-reader-hd">
                <div class="mrh-main">
                  <div class="mrh-title-row">
                    <h3>${esc(curSkill.name || curSkill.slug)}</h3>
                    <span class="mono mem-name">${esc(curSkill.slug)}</span>
                    <span class="mem-scope-pill ${isShared ? "shared" : "router"}">${isShared ? "全节点共享 Skill" : "Collie 中枢自用 Skill"}</span>
                  </div>
                  <div class="mrh-meta muted">${esc(dayTime(curSkill.mod))} 更新 · ${kb(curSkill.size)}${curSkill.extra_files?.length ? ` · 含附属文件 ${curSkill.extra_files.length} 个` : ""}</div>
                </div>
                <div class="mrh-acts">
                  <button type="button" class="btn small" data-act="skill-toggle-scope" data-slug="${esc(curSkill.slug)}" data-cur-scope="${esc(curSkill.scope)}" title="${isShared ? "改为仅供 Collie 主脑自用，并从各电脑全局目录移除" : "改为全节点共享，自动下发到 Mac / Win 各台电脑供所有会话调用"}">${isShared ? "转为中枢自用" : "设为全节点共享"}</button>
                  <button type="button" class="btn small danger-ghost" data-act="skill-del" data-slug="${esc(curSkill.slug)}">删除</button>
                  <button type="button" class="btn small" data-act="skill-edit">编辑 SKILL.md</button>
                </div>
              </div>
              <div data-view>
                <div class="mem-skill-meta-bar">
                  <div class="msmb-row"><span class="msmb-k">启动预载触发条件</span><span class="msmb-v">${esc(curSkill.description || "（未在 YAML frontmatter 中填写 description）")}</span></div>
                  <div class="msmb-row"><span class="msmb-k">Hub 存储与同步</span><span class="msmb-v mono">${esc(tilde(r.dir))}/${esc(hubRel)}</span><span class="msmb-note">${esc(distText)}</span></div>
                  ${curSkill.extra_files?.length ? `<div class="msmb-row"><span class="msmb-k">同目录附属脚本</span><span class="msmb-v mono">${curSkill.extra_files.map((x) => esc(x)).join(" , ")}</span></div>` : ""}
                </div>
                <div class="mem-body msg assistant">${curSkill._loaded === false
                  ? (curSkill._err
                    ? `<div class="mem-seed-empty"><span>加载失败：${esc(curSkill._err)}</span><button type="button" class="btn small" data-mem-reload="${esc(curSkill.path)}">重试</button></div>`
                    : `<div class="mem-seed-empty"><span>正在按需加载 SKILL.md…</span></div>`)
                  : md(curSkill.body || curSkill.text)}</div>
              </div>
              <form class="mem-edit mem-skill-edit" hidden>
                <div class="mem-skill-edit-bar">
                  <label><span>生效范围：</span>
                    <select name="scope">
                      <option value="shared" ${isShared ? "selected" : ""}>全节点共享（自动下发至各台在线电脑）</option>
                      <option value="router" ${!isShared ? "selected" : ""}>Collie 中枢自用（仅 Collie 主脑加载）</option>
                    </select>
                  </label>
                  <span class="muted">保持顶部 <code>---</code> YAML 块中的 <code>name</code> 与 <code>description</code> 简洁明确</span>
                </div>
                <textarea name="text" spellcheck="false">${esc(curSkill.text)}</textarea>
                <div class="form-actions"><span class="muted grow">保存后立即写入 Hub 主本并自动同步对应电脑节点。</span><button type="button" class="btn small" data-act="skill-cancel-edit">取消</button><button class="btn primary small" type="submit">保存并同步</button></div>
              </form>
            `;
          })() : ""}
        </div>
      </div>` : `<div class="card"><div class="empty-state">
        <span class="es-ico">${skillIcon}</span>
        <b>还没有已创建的 Hub 托管 Skill</b>
        <span>当做梦整理发现某套操作在 3 次以上任务中反复固定出现时，Collie 会在主对话里向你提议一键生成 Skill；你也可以点击右上方「+ 新建 Skill」直接创建。</span>
      </div></div>`;

      return `<div class="mem-sec first">
          <div class="mem-sec-hd">
            <h4>Collie 自建与托管的 Skill</h4>
            <span class="mem-load-pill lazy">Hub 权威存储 · 启动仅读触发条件，命中才读正文</span>
            <span class="grow"></span>
            ${!memCreatingSkill ? `<button type="button" class="btn small" data-act="skill-new">+ 新建 Skill</button>` : ""}
          </div>
          ${newSkillCard}
          ${skillsBody}
        </div>`;
    }

    // ── TAB 4: 做梦与归档 (archive) ──
    const q = memArchiveFilter.trim().toLowerCase();
    const filteredDone = q ? done.filter((f) => f.name.toLowerCase().includes(q) || f.text.toLowerCase().includes(q)) : done;

    const renderDreamBody = (txt) => {
      const lines = String(txt || "").split("\n");
      const chips = [];
      const rest = [];
      for (const l of lines) {
        const clean = l.trim().replace(/^[>*\-\s]+/, "");
        if (clean.startsWith("可做成 skill：")) {
          chips.push(`<div class="mem-dream-callout suggest"><b>提议新建 Skill：</b><span>${esc(clean.slice("可做成 skill：".length))}</span></div>`);
        } else if (clean.startsWith("可改进 skill：")) {
          chips.push(`<div class="mem-dream-callout fix"><b>提议优化 Skill：</b><span>${esc(clean.slice("可改进 skill：".length))}</span></div>`);
        } else {
          rest.push(l);
        }
      }
      return chips.join("") + md(rest.join("\n"));
    };

    const dreamsOpen = Boolean(memArchiveGroupsOpen.dreams);
    const doneOpen = Boolean(memArchiveGroupsOpen.done);
    const docsOpen = Boolean(memArchiveGroupsOpen.docs);

    const dreamsInner = dreams.length
      ? dreams.map((d) => `<details class="mem-fold" data-path="dreams/${esc(d.name)}" data-mem-path="${esc(d.path)}"><summary><span class="mono mem-name">${esc(d.name.replace(/\.md$/, ""))}</span><span class="grow">${esc(d._loaded === false ? "展开后按需加载正文" : firstLine(d.text, d.name))}</span><span class="muted mono" style="font-size:11.5px">${kb(d.size || d.text?.length || 0)}</span></summary><div class="mem-body msg assistant">${d._loaded === false
          ? (d._err
            ? `<div class="mem-seed-empty"><span>加载失败：${esc(d._err)}</span><button type="button" class="btn small" data-mem-reload="${esc(d.path)}">重试</button></div>`
            : `<div class="mem-seed-empty"><span>正在按需加载正文…</span></div>`)
          : renderDreamBody(d.text)}</div></details>`).join("")
      : `<div class="mem-compact-empty mem-archive-empty">暂无做梦整理记录</div>`;

    const doneInner = `${done.length > 4 ? `<div class="mem-archive-toolbar"><input type="search" class="mem-arch-search" data-mem-arch-filter placeholder="搜索已归档任务…" value="${esc(memArchiveFilter)}"></div>` : ""}
      <div id="mem-done-list">${filteredDone.length
        ? filteredDone.map((f) => card(f, { label: f.name.replace(/^tasks\/done\//, ""), crew: true, deletable: true })).join("")
        : `<div class="mem-compact-empty mem-archive-empty">${q ? "没有匹配该关键词的归档任务" : "暂无已归档的历史任务"}</div>`}</div>`;

    const docsGroupHTML = archivedDocs.length ? `
      <details class="mem-archive-group" data-mem-archive-group="docs" ${docsOpen ? "open" : ""}>
        <summary class="mem-archive-head">
          <span class="mem-archive-title">历史归档文档</span>
          <span class="mem-archive-badge">已归档 · ${archivedDocs.length} 项</span>
          <span class="mem-archive-cue">${docsOpen ? "收起" : "展开"}</span>
        </summary>
        <div class="mem-archive-body">${archivedDocs.map((f) => card(f, { label: f.name.replace(/^archive\//, ""), deletable: true })).join("")}</div>
      </details>` : "";

    return `<div class="mem-sec first">
        <div class="mem-archive-bar">
          <span class="muted">${r.last_dream ? `上次整理：${dayTime(r.last_dream)}` : "冷归档不注入新会话"}</span>
          <button type="button" class="btn small" data-act="dream-now" ${r.dreaming ? "disabled" : ""}>${r.dreaming ? "整理中…" : "立即整理记忆"}</button>
        </div>
        <div class="mem-archive-stack">
          <details class="mem-archive-group" data-mem-archive-group="dreams" ${dreamsOpen ? "open" : ""}>
            <summary class="mem-archive-head">
              <span class="mem-archive-title">夜间做梦日记</span>
              <span class="mem-archive-badge">已归档 · ${dreams.length} 篇</span>
              <span class="mem-archive-cue">${dreamsOpen ? "收起" : "展开"}</span>
            </summary>
            <div class="mem-archive-body">${dreamsInner}</div>
          </details>
          <details class="mem-archive-group" data-mem-archive-group="done" ${doneOpen ? "open" : ""}>
            <summary class="mem-archive-head">
              <span class="mem-archive-title">已结项任务</span>
              <span class="mem-archive-badge">已归档 · ${done.length} 项</span>
              <span class="mem-archive-cue">${doneOpen ? "收起" : "展开"}</span>
            </summary>
            <div class="mem-archive-body">${doneInner}</div>
          </details>
          ${docsGroupHTML}
        </div>
      </div>`;
  }


  // ───────────────────────────── panel views (运行监控 / 长期记忆 / 定时任务 / 外部触发 / 设置)
  let evalWindow = store.get("evalWindow", "24h"); // "24h" | "7d" | "all"
  if (!["24h", "7d", "all"].includes(evalWindow)) evalWindow = "24h";
  let panelSeq = 0, panelRead = null;
  function cancelPanelRead() {
    panelRead?.controller.abort();
    panelRead = null;
  }
  function beginPanelRead(which) {
    cancelPanelRead();
    const req = {
      which, route: location.hash, tab: PANEL_META[which]?.cur?.(), window: evalWindow,
      seq: ++panelSeq, controller: new AbortController(), loading: true,
    };
    req.current = () => req.seq === panelSeq && panelRead === req && view === which
      && location.hash === req.route && req.tab === PANEL_META[which]?.cur?.() && req.window === evalWindow;
    panelRead = req;
    return req;
  }
  function panelEditing(which) {
    if (which === "memory") return memEditing || memCreatingNote || memCreatingSkill || document.activeElement?.closest?.(".mem-arch-search");
    if (which === "timers") {
      const form = $("#timer-form");
      return isTimerModalOpen() || document.activeElement?.closest?.("#timer-form")
        || form?.text?.value?.trim() || (pickOpen && form?.contains(pickOpen));
    }
    return false;
  }
  let memTab = store.get("memTab", "active");       // "active" | "notes" | "skills" | "archive"
  if (!["active", "notes", "skills", "archive"].includes(memTab)) memTab = "active";
  let memArchOpen = store.get("memArchOpen", true);
  let memSelNote = "";
  let memSelSkill = "";
  let memCreatingNote = false;
  let memCreatingSkill = false;
  let memArchiveFilter = "";
  let memLastData = null;
  const memFileCache = new Map();    // canonicalPath -> { etag, file }
  const memFileInflight = new Map(); // canonicalPath -> Promise
  const memFileErrors = new Map();   // canonicalPath -> errMsg
  let memCacheVersion = 0;

  function canonicalMemPath(row, kind = "file") {
    if (!row) return "";
    if (row.path) return row.path;
    if (kind === "dream") return "dreams/" + (row.name || "");
    if (kind === "skill") return (row.scope === "router" ? ".agents/skills/" : "skills/") + (row.slug || "") + "/SKILL.md";
    return row.legacy ? (row.name || "") : "memory/" + (row.name || "");
  }
  function parseSkillFrontmatter(raw, fallbackSlug = "") {
    const s = String(raw || "");
    const m = /^---\r?\n([\s\S]*?)\r?\n---\r?\n?([\s\S]*)$/.exec(s);
    if (!m) return { name: fallbackSlug, description: "", body: s };
    let name = fallbackSlug, description = "";
    for (const line of m[1].split(/\r?\n/)) {
      const kv = /^([a-zA-Z0-9_-]+)\s*:\s*(.*)$/.exec(line.trim());
      if (!kv) continue;
      const val = kv[2].trim().replace(/^["']|["']$/g, "");
      if (kv[1] === "name" && val) name = val;
      if (kv[1] === "description" && val) description = val;
    }
    return { name, description, body: m[2] || "" };
  }
  function invalidateMemoryCache(...paths) {
    let changed = false;
    for (const p of paths) {
      if (!p) continue;
      if (memFileCache.delete(p)) changed = true;
      if (memFileErrors.delete(p)) changed = true;
    }
    if (changed) memCacheVersion++;
  }
  async function fetchMemoryFile(canonicalPath, { revalidate = false, request = null } = {}) {
    if (!canonicalPath) return null;
    const cached = memFileCache.get(canonicalPath);
    if (cached && !revalidate) return cached.file;
    const key = (request?.seq || 0) + ":" + canonicalPath;
    if (memFileInflight.has(key)) return memFileInflight.get(key);
    const p = (async () => {
      try {
        const urlPath = `/api/super/memory?file=${encodeURIComponent(canonicalPath)}`;
        const req = routeReq(urlPath);
        const headers = {};
        if (req.hub) headers.Authorization = "Bearer " + req.hub.token;
        if (cached?.etag) headers["If-None-Match"] = cached.etag;
        const res = await fetch(req.url, {
          method: "GET", signal: request?.controller.signal,
          headers,
          credentials: req.hub ? "omit" : "same-origin",
        });
        if (request && !request.current()) return null;
        if (!req.hub) noteBuild(res.headers.get("X-Collie-Web"));
        if (res.status === 304 && cached) {
          memFileErrors.delete(canonicalPath);
          return cached.file;
        }
        if (res.status === 401) {
          if (!req.hub) showLogin();
          throw Object.assign(new Error("请重新登录后查看"), { status: 401 });
        }
        let data = {};
        try { data = await res.json(); } catch {}
        if (request && !request.current()) return null;
        if (!res.ok) throw Object.assign(new Error(data?.error || res.statusText || "加载失败"), { status: res.status });
        const file = data?.file || { path: canonicalPath, text: "" };
        const etag = res.headers.get("ETag") || res.headers.get("etag") || "";
        memFileCache.set(canonicalPath, { etag, file });
        memFileErrors.delete(canonicalPath);
        memCacheVersion++;
        return file;
      } catch (err) {
        if (request && !request.current()) return null;
        memFileErrors.set(canonicalPath, err?.message || "加载失败");
        memCacheVersion++;
        return cached?.file || null;
      } finally {
        memFileInflight.delete(key);
      }
    })();
    memFileInflight.set(key, p);
    return p;
  }
  function memResolvedFile(row, kind = "file") {
    const path = canonicalMemPath(row, kind);
    const cached = path ? memFileCache.get(path) : null;
    if (cached) {
      return { ...row, path, text: cached.file?.text ?? "", _loaded: true, _err: "" };
    }
    if (!memLastData?.meta_mode) {
      return { ...row, path, text: row?.text ?? "", _loaded: true, _err: "" };
    }
    return { ...row, path, text: "", _loaded: false, _err: memFileErrors.get(path) || "" };
  }
  function memResolvedSkill(sk) {
    const base = memResolvedFile(sk, "skill");
    if (base._loaded && base.text) {
      const fm = parseSkillFrontmatter(base.text, sk.slug);
      return {
        ...base,
        name: sk.name && sk.name !== sk.slug ? sk.name : (fm.name || sk.slug),
        description: sk.description || fm.description || "",
        body: sk.body || fm.body || base.text,
      };
    }
    return base;
  }
  function renderMemoryDOM(r, tab = memTab) {
    const body = $("#panel-body");
    if (!body || !r || view !== "memory" || memEditing || memCreatingNote || memCreatingSkill) return;
    const sig = [tab, memArchOpen, memSelNote, memSelSkill, memArchiveFilter, memCacheVersion, JSON.stringify(r), sup.workers.map((w) => w.name + ":" + workerStatus(w)).join()].join("|");
    if (sig !== body._memSig) {
      const open = new Set([...body.querySelectorAll("details.mem-fold[open]")].map((d) => d.dataset.memPath || d.dataset.path || d.querySelector("summary")?.textContent));
      const first = !body._memSig;
      body._memSig = sig;
      body.innerHTML = memoryHTML(r, tab);
      enhanceSelects(body);
      if (!first) body.querySelectorAll("details.mem-fold").forEach((d) => d.open = open.has(d.dataset.memPath || d.dataset.path || d.querySelector("summary")?.textContent));
    }
  }
  function hydrateMemoryTab(r, tab = memTab, { revalidate = false } = {}) {
    if (!r || !r.meta_mode) return Promise.resolve();
    const files = r.files || [];
    const skills = r.skills || [];
    const dreams = r.dreams || [];
    const toFetch = new Map(); // canonicalPath -> { row, forceReval }
    const want = (row, kind, forceReval = revalidate) => {
      if (!row) return;
      const p = canonicalMemPath(row, kind);
      if (!p) return;
      const cached = memFileCache.get(p);
      const stale = cached && ((row.mod && cached.file?.mod && cached.file.mod !== row.mod) || (typeof row.size === "number" && typeof cached.file?.size === "number" && cached.file.size !== row.size));
      if (!cached || stale || forceReval) {
        toFetch.set(p, { forceReval: Boolean(forceReval || stale) });
      }
    };
    const body = $("#panel-body");
    const openPaths = new Set(body ? [...body.querySelectorAll("details.mem-fold[open]")].map((d) => d.dataset?.memPath).filter(Boolean) : []);
    if (tab === "active") {
      for (const f of files) {
        if (f.legacy || f.name === "instructions.md" || f.name === "notes/index.md" || /^tasks\/[^/]+\.md$/.test(f.name) || openPaths.has(canonicalMemPath(f, "file"))) {
          want(f, "file");
        }
      }
    } else if (tab === "notes") {
      const idx = files.find((f) => f.name === "notes/index.md");
      if (idx) want(idx, "file", false);
      const topicNotes = files.filter((f) => f.name.startsWith("notes/") && f.name !== "notes/index.md").sort((a, b) => a.name.localeCompare(b.name));
      const allNotes = [...topicNotes, ...(idx ? [idx] : [])];
      const selName = memSelNote && allNotes.some((f) => f.name === memSelNote) ? memSelNote : ((topicNotes[0] || idx || {}).name || "");
      const curNote = allNotes.find((f) => f.name === selName);
      if (curNote) want(curNote, "file", revalidate);
    } else if (tab === "skills") {
      const selSlug = memSelSkill && skills.some((s) => s.slug === memSelSkill) ? memSelSkill : (skills[0]?.slug || "");
      const curSkill = skills.find((s) => s.slug === selSlug);
      if (curSkill) want(curSkill, "skill", revalidate);
    } else if (tab === "archive") {
      if (dreams.length) want(dreams[0], "dream");
      for (const d of dreams) {
        if (openPaths.has(canonicalMemPath(d, "dream"))) want(d, "dream");
      }
      for (const f of files) {
        if (f.name.startsWith("tasks/done/") && openPaths.has(canonicalMemPath(f, "file"))) want(f, "file");
      }
    }
    if (!toFetch.size) return Promise.resolve();
    const request = panelRead;
    return Promise.all([...toFetch.entries()].map(([p, opts]) => fetchMemoryFile(p, { request, revalidate: opts.forceReval }))).then(() => {
      if (request?.current() && tab === memTab && memLastData === r) renderMemoryDOM(r, memTab);
    });
  }
  let settingsTab = store.get("settingsTab", "collie"); // "collie" | "local"
  let timersData = [];
  let timerModalId = "";
  let timerModalState = null; // { id, sched, text, enabled, saving, error }
  let endedTimersOpen = false;
  let autoTimer;

  function memTabBadges(r) {
    if (!r) return {};
    const files = r.files || [];
    const upFront = typeof r.up_front === "number" ? r.up_front : (r.loaded || 0);
    const notesN = files.filter((f) => f.name.startsWith("notes/") && f.name !== "notes/index.md").length;
    const skillsN = (r.skills || []).length;
    const archN = (r.dreams?.length || 0) + files.filter((f) => f.name.startsWith("tasks/done/")).length;
    return {
      active: kb(upFront),
      notes: notesN ? String(notesN) : "",
      skills: skillsN ? String(skillsN) : "",
      archive: archN ? String(archN) : "",
    };
  }

  function renderPanelTabs(which = view, memData = memLastData) {
    const meta = PANEL_META[which];
    const tabsBar = $("#panel-tabs-bar"), tabsEl = $("#panel-tabs");
    if (!tabsBar || !tabsEl) return;
    if (meta?.tabs) {
      const cur = meta.cur();
      const badges = which === "memory" ? memTabBadges(memData) : {};
      tabsBar.hidden = false;
      tabsEl.innerHTML = meta.tabs().map(([k, l]) => {
        const b = badges[k] ? `<span class="tab-cnt">${esc(badges[k])}</span>` : "";
        return `<button type="button" data-tab="${k}" class="${k === cur ? "on" : ""}">${esc(l)}${b}</button>`;
      }).join("");
    } else {
      tabsBar.hidden = true;
      tabsEl.innerHTML = "";
    }
  }

  const PANEL_META = {
    eval: {
      name: "运行监控",
      sub: "调度闭环健康与底层运行水位",
      tabs: null,
    },
    memory: {
      name: "长期记忆",
      sub: "Hub 权威托管 · 跨电脑自动同步的长期指令、按需经验库、自建 Skill 与做梦记录",
      tabs: () => [["active", "核心预载"], ["notes", "经验笔记"], ["skills", "自建技能"], ["archive", "做梦与归档"]],
      cur: () => memTab,
      set: (t) => { memTab = t; store.set("memTab", t); memEditing = false; memCreatingNote = false; memCreatingSkill = false; },
    },
    timers: {
      name: "定时任务",
      sub: "周期巡检、每日提醒与延后跟进调度",
      tabs: null,
    },
    hooks: {
      name: "外部触发",
      sub: "接入 GitHub、飞书等外部 Webhook，并配置免唤醒过滤规则",
      tabs: null,
    },
    settings: {
      name: "设置",
      sub: "统一管理 Collie 全局中枢调度与当前设备的界面习惯",
      tabs: () => [["collie", "Collie 全局配置"], ["local", "本机界面与通知"]],
      cur: () => settingsTab,
      set: (t) => { settingsTab = t; store.set("settingsTab", t); },
    },
  };

  $("#panel-tabs").addEventListener("click", (e) => {
    const t = e.target.closest("button")?.dataset.tab;
    const meta = PANEL_META[view];
    if (!t || !meta?.tabs || meta.cur() === t) return;
    meta.set(t);
    openPanel(view);
  });

  function openPanel(which = view) {
    const meta = PANEL_META[which];
    if (!meta) return;
    memEditing = false;
    memCreatingNote = false;
    memCreatingSkill = false;
    const panelEl = $("#panel");
    if (panelEl) panelEl.dataset.panelView = which;
    const body = $("#panel-body");
    body.innerHTML = readStateHTML("loading");
    body._loadedPanel = "";
    body._memSig = "";
    body._evalSig = "";
    body._timerSig = "";
    $("#panel-name").textContent = meta.name;
    $("#panel-sub").textContent = meta.sub;
    renderPanelTabs(which);
    clearInterval(autoTimer);
    loadPanel(which);
    const interval = { eval: 15000, memory: 5000, timers: 8000 }[which];
    if (interval) autoTimer = setInterval(() => {
      if (!panelRead?.loading && !panelEditing(which)) loadPanel(which);
    }, interval);
  }

  const evalPanelCache = new Map();
  $("#panel-body")?.addEventListener("click", ev => {
    if (ev.target.closest("[data-panel-retry]")) loadPanel();
  });
  async function loadPanel(which = view) {
    const body = $("#panel-body");
    if (!body || view !== which) return;
    const req = beginPanelRead(which);
    const scope = JSON.stringify([which, req.window, req.tab, req.route]);
    if (which === "eval" && evalPanelCache.has(req.window)) {
      const cached = evalPanelCache.get(req.window);
      const cachedSig = req.window + "|" + JSON.stringify(cached);
      if (cachedSig !== body._evalSig || body._loadedPanel !== scope) {
        body._evalSig = cachedSig;
        body.innerHTML = evalHTML(cached);
        body._loadedPanel = scope;
      }
    } else if (body._loadedPanel !== scope) {
      body.innerHTML = readStateHTML("loading");
    }
    const read = (path) => api(path, { signal: req.controller.signal });
    const canRender = () => req.current() && !panelEditing(which);
    try {
      if (which === "eval") {
        const reqWin = req.window;
        const r = await read(`/api/super/eval?window=${encodeURIComponent(reqWin)}`);
        if (!canRender()) return;
        evalPanelCache.set(reqWin, r);
        const sig = reqWin + "|" + JSON.stringify(r);
        if (sig !== body._evalSig) {
          body._evalSig = sig;
          body.innerHTML = evalHTML(r);
        }
      } else if (which === "memory") {
        const r = await read("/api/super/memory?meta=1");
        if (!canRender()) return;
        memLastData = r;
        renderPanelTabs("memory", r);
        renderMemoryDOM(r, memTab);
        hydrateMemoryTab(r, memTab, { revalidate: false });
      } else if (which === "timers") {
        const r = await read("/api/super/timers");
        if (!canRender()) return;
        const ts = r.timers || [];
        timersData = ts;
        sup.timers = ts.filter((t) => t.enabled).length;
        renderSide();
        if (isTimerModalOpen()) return;
        const sig = timersSig(ts);
        if (sig !== body._timerSig) {
          body._timerSig = sig;
          body.innerHTML = timersHTML(ts);
          enhanceSelects(body);
        }
      } else if (which === "hooks") {
        const r = await read("/api/super/settings");
        if (!canRender()) return;
        body.innerHTML = hooksHTML(r);
        enhanceSelects(body);
      } else if (which === "settings") {
        if (settingsTab === "local") {
          body.innerHTML = prefsHTML();
        } else {
          const r = await read("/api/super/settings");
          if (!canRender()) return;
          body.innerHTML = settingsHTML(r);
          enhanceSelects(body);
          read("/api/super/lark?fresh").then((l) => {
            if (!req.current()) return;
            const el = $("#lark-who");
            if (el) el.textContent = l.ready ? `发给 ${l.who || "lark-cli 登录的人"}（以机器人身份）` : `${l.problem}，所以不会发`;
          }).catch(() => {});
        }
      }
      if (canRender()) {
        body._loadedPanel = scope;
        body.querySelector?.("[data-read-state=stale]")?.remove?.();
      }
    } catch (err) {
      if (!canRender()) return;
      body._memSig = body._evalSig = body._timerSig = "";
      if (body._loadedPanel === scope) {
        if (!body.querySelector?.("[data-panel-retry]")) body.insertAdjacentHTML("afterbegin", readStateHTML("stale", "刷新失败，显示上次内容", "panel-retry"));
      } else body.innerHTML = readStateHTML("error", err.message, "panel-retry");
    } finally {
      if (req.current()) req.loading = false;
    }
  }

  // ───────────────────────────── notebook (主对话右上角轻量小本本浮卡)
  let nbOpen = false;
  let nbLoading = false;
  let nbLoaded = false;
  let nbDate = "";
  let nbActive = { tasks: [], workers: [], pending: [] };
  let nbToday = [];
  let nbOlder = [];
  let nbOlderTotal = 0;
  let nbOlderOpen = false;
  let nbMachine = "__all"; // "__all" | "" (Hub) | "<machine_id>"
  let nbQuery = "";
  const nbKnownMachines = new Set();
  let nbRequest = null, nbError = "";
  let nbTodayOffset = 0, nbOlderOffset = 0, nbTodayTotal = 0, nbOlderMatches = 0;
  let nbSearchTimer = null;

  const NB_SOURCE_LABEL = { artifact: "产物", report: "汇报", chat: "对话" };
  const NB_PENDING_LABEL = { opt: "待拍板", check: "待确认", approval: "待审批" };
  const NB_WORKER_LABEL = {
    working: "执行中",
    starting: "启动中",
    waiting: "等待中",
    retrying: "重试中",
    blocked: "卡住",
    error: "异常",
    failed: "失败",
    unknown: "待确认",
    unconfirmed: "待确认",
  };
  const NB_ATTN_WORKER = new Set(["blocked", "error", "failed"]);
  const NB_LIVE_WORKER = new Set(["working", "starting", "waiting", "blocked", "retrying", "error", "failed", "unknown", "unconfirmed"]);
  const NB_ICO_EYE = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2 12s3.6-6.5 10-6.5S22 12 22 12s-3.6 6.5-10 6.5S2 12 2 12z"/><circle cx="12" cy="12" r="2.8"/></svg>`;
  const NB_ICO_DL = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3v12m0 0l-4-4m4 4l4-4"/><path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/></svg>`;
  const NB_ICO_X = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>`;
  const NB_ICO_SEARCH = `<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="M19.5 19.5l-3.6-3.6"/></svg>`;
  const NB_ICO_CHEV = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 6l6 6-6 6"/></svg>`;

  function nbMachineLabel(machineId) {
    const id = String(machineId || "").trim();
    if (!id) return "Hub";
    const m = deliverableMachineObj(id);
    return m?.name || id;
  }
  function nbCanPreview(path) {
    const ext = delivExtOf(path);
    const isVid = Boolean(window.CollieArtifacts?.isVideoPath?.(path));
    return !isVid && !DELIV_DL_ONLY_EXTS.has(ext);
  }
  function nbFileName(p, fallback = "") {
    const s = String(fallback || "").trim();
    if (s && s !== p) return s;
    const clean = String(p || "").replace(/[\\/]+$/, "");
    return clean.split(/[\\/]/).pop() || clean;
  }
  function nbShortPath(p, machine) {
    const mObj = deliverableMachineObj(machine);
    return tilde(p, mObj?.home);
  }
  function notebookURL(machine = nbMachine, q = nbQuery) {
    const params = new URLSearchParams();
    if (machine === "") params.set("machine", "hub");
    else if (machine && machine !== "__all") params.set("machine", machine);
    if (nbTodayOffset) params.set("today_offset", nbTodayOffset);
    if (nbOlderOffset) params.set("offset", nbOlderOffset);
    const trimmed = String(q || "").trim();
    if (trimmed) params.set("q", trimmed);
    const qs = params.toString();
    return qs ? `/api/super/notebook?${qs}` : "/api/super/notebook";
  }
  function notebookBadgeLevel() {
    const supPending = Array.isArray(sup?.pending) ? sup.pending : [];
    const supWorkers = (Array.isArray(sup?.workers) ? sup.workers : []).filter((w) => w && !w.ended && !w.stopped && NB_LIVE_WORKER.has(w.status));
    if ((nbActive.pending?.length || 0) > 0 || supPending.length > 0) return "attn";
    const workers = [...(nbActive.workers || []), ...supWorkers];
    if (workers.some((w) => NB_ATTN_WORKER.has(w.status))) return "attn";
    if ((nbActive.tasks?.length || 0) > 0 || workers.length > 0) return "active";
    return "";
  }
  function syncNotebookBadge() {
    const dot = $("#notebook-dot");
    if (!dot) return;
    const level = notebookBadgeLevel();
    dot.hidden = !level;
    dot.className = "nb-dot" + (level ? ` is-${level}` : "");
  }
  function nbMachineOptions() {
    const opts = [{ id: "__all", label: "全部" }, { id: "", label: "Hub" }];
    const seen = new Set(["__all", ""]);
    for (const m of (state.machines || [])) {
      if (m.local || !m.id || seen.has(m.id)) continue;
      seen.add(m.id);
      opts.push({ id: m.id, label: m.name || m.id });
    }
    for (const id of nbKnownMachines) {
      if (!id || seen.has(id)) continue;
      seen.add(id);
      opts.push({ id, label: nbMachineLabel(id) });
    }
    return opts;
  }
  function notebookPillsHTML() {
    return nbMachineOptions().map((o) => `<button type="button" class="nb-pill${nbMachine === o.id ? " on" : ""}" data-nb-machine-filter="${esc(o.id)}">${esc(o.label)}</button>`).join("");
  }
  function notebookActiveHTML() {
    const pending = nbActive.pending || [];
    const workers = nbActive.workers || [];
    const tasks = nbActive.tasks || [];
    if (!pending.length && !workers.length && !tasks.length) {
      return `<div class="nb-empty-inline">暂无进行中事项</div>`;
    }
    const parts = [];
    for (const p of pending) {
      const kind = String(p.kind || "opt");
      const kLabel = NB_PENDING_LABEL[kind] || "待处理";
      const canJump = (kind === "opt" || kind === "check") && Boolean(p.entry_id);
      const tag = canJump ? "button" : "div";
      const attrs = canJump
        ? `type="button" data-nb-jump="${esc(p.entry_id)}" data-nb-pending-kind="${esc(kind)}" title="定位到主对话消息"`
        : `data-nb-pending-kind="${esc(kind)}"`;
      parts.push(`<${tag} class="nb-card-item nb-pending-item${canJump ? " is-clickable" : ""}" ${attrs}>
        <span class="nb-badge is-attn">${esc(kLabel)}</span>
        <span class="nb-item-title">${esc(p.title || p.entry_id || "待处理")}</span>
      </${tag}>`);
    }
    for (const w of workers) {
      const attn = NB_ATTN_WORKER.has(w.status);
      const sLabel = NB_WORKER_LABEL[w.status] || w.status || "执行中";
      const mLabel = nbMachineLabel(w.machine);
      const detail = attn && w.last_error ? w.last_error : (w.task || "");
      parts.push(`<div class="nb-card-item nb-worker-item${attn ? " is-attn" : ""}" data-nb-worker="${esc(w.name || "")}">
        <div class="nb-item-top">
          <span class="nb-item-title">${esc(w.name || "助手")}</span>
          <span class="nb-tag">${esc(mLabel)}</span>
          <span class="nb-badge${attn ? " is-attn" : ""}">${esc(sLabel)}</span>
        </div>
        ${detail ? `<div class="nb-item-sub${attn && w.last_error ? " is-err" : ""}">${esc(detail)}</div>` : ""}
      </div>`);
    }
    for (const t of tasks) {
      const steps = Array.isArray(t.steps) ? t.steps.slice(0, 4) : [];
      const prog = t.total > 0 ? `<span class="nb-prog mono">${t.done}/${t.total}</span>` : "";
      const stepsHTML = steps.length
        ? `<div class="nb-steps">${steps.map((s) => {
            const st = s.status === "done" ? "done" : s.status === "active" ? "active" : "todo";
            const ico = st === "done" ? "✓" : st === "active" ? "●" : "○";
            return `<div class="nb-step is-${st}"><span class="nb-step-ico" aria-hidden="true">${ico}</span><span class="nb-step-txt">${esc(s.text || "")}</span></div>`;
          }).join("")}</div>`
        : (t.summary ? `<div class="nb-item-sub">${esc(t.summary)}</div>` : "");
      parts.push(`<button type="button" class="nb-card-item nb-task-item is-clickable" data-nb-task-path="${esc(t.path || "")}" data-nb-task-title="${esc(t.title || "")}" title="预览任务记忆">
        <div class="nb-item-top">
          <span class="nb-item-title">${esc(t.title || nbFileName(t.path))}</span>
          ${prog}
        </div>
        ${stepsHTML}
      </button>`);
    }
    return `<div class="nb-active-list">${parts.join("")}</div>`;
  }
  function notebookDelivRowsHTML(list, emptyText) {
    if (!list.length) {
      return `<div class="nb-empty-inline">${esc(emptyText)}</div>`;
    }
    return `<div class="nb-deliv-list">${list.map((d) => {
      const mId = String(d.machine || "").trim();
      const mLabel = nbMachineLabel(mId);
      const fname = nbFileName(d.path, d.name);
      const spath = nbShortPath(d.path, mId);
      const srcLabel = NB_SOURCE_LABEL[d.source] || "";
      const canPrev = nbCanPreview(d.path);
      return `<div class="nb-deliv-row" title="${esc(mLabel + " · " + spath)}">
        <span class="nb-deliv-main">
          <span class="nb-deliv-name">${esc(fname)}</span>
          <span class="nb-deliv-meta">
            <span class="nb-tag">${esc(mLabel)}</span>
            ${srcLabel ? `<span class="nb-tag nb-tag-src">${esc(srcLabel)}</span>` : ""}
          </span>
        </span>
        <span class="nb-acts">
          ${canPrev ? `<button type="button" class="nb-act-btn" data-nb-preview="${esc(d.path)}" data-nb-machine="${esc(mId)}" title="预览" aria-label="预览">${NB_ICO_EYE}</button>` : ""}
          <button type="button" class="nb-act-btn" data-nb-dl="${esc(d.path)}" data-nb-machine="${esc(mId)}" title="下载" aria-label="下载">${NB_ICO_DL}</button>
        </span>
      </div>`;
    }).join("")}</div>`;
  }
  function notebookPages(kind, offset, total) {
    if (total <= 20 && !offset) return "";
    const remaining = Math.max(0, total - offset - 20);
    return `<div class="nb-pills">
      ${offset ? `<button class="nb-pill" data-nb-page="${kind}" data-offset="${Math.max(0, offset - 20)}">上一页</button>` : ""}
      <span class="muted">共 ${total} 条</span>
      ${remaining ? `<button class="nb-pill" data-nb-page="${kind}" data-offset="${offset + 20}">还有 ${remaining} 条 · 下一页</button>` : ""}
    </div>`;
  }
  function notebookHistoryHTML() {
    return notebookDelivRowsHTML(nbOlder, "没有匹配的更早文件") + notebookPages("older", nbOlderOffset, nbOlderMatches);
  }
  function notebookOlderHTML() {
    const showOlder = nbOlderOffset > 0 || nbOlderTotal > 0 || nbOlderOpen || nbMachine !== "__all" || Boolean(nbQuery.trim());
    if (!showOlder) return "";
    return `<details class="nb-older" id="nb-older-details"${nbOlderOpen ? " open" : ""}>
      <summary class="nb-older-sum" id="nb-older-summary">
        <span>查看更早 (${nbOlderTotal})</span>
        ${NB_ICO_CHEV}
      </summary>
      <div class="nb-older-body">
        <div class="nb-toolbar">
          <div class="nb-search-wrap">
            ${NB_ICO_SEARCH}
            <input type="search" id="nb-search" class="nb-search" value="${esc(nbQuery)}" placeholder="搜索更早文件…" autocomplete="off" spellcheck="false">
          </div>
          <div class="nb-pills" id="nb-pills" role="group" aria-label="按机器筛选">${notebookPillsHTML()}</div>
        </div>
        <div id="nb-older-list">${notebookHistoryHTML()}</div>
      </div>
    </details>`;
  }
  function notebookPopHTML() {
    const activeCount = (nbActive.pending?.length || 0) + (nbActive.workers?.length || 0) + (nbActive.tasks?.length || 0);
    const datePart = nbDate ? `<span class="nb-head-date">· ${esc(nbDate)}</span>` : "";
    const status = nbError ? readStateHTML(nbLoaded ? "stale" : "error", nbError, "nb-retry")
      : nbLoading ? readStateHTML("loading")
      : nbLoaded && !activeCount && !nbToday.length && !nbOlder.length ? readStateHTML("empty", "暂无进行中的任务或产物") : "";
    const bodyInner = !nbLoaded
      ? ""
      : `<section class="nb-sec" id="nb-active-sec">
          <div class="nb-sec-head"><span>进行中</span>${activeCount ? `<span class="nb-cnt" id="nb-active-cnt">${activeCount}</span>` : ""}</div>
          <div id="nb-active-body">${notebookActiveHTML()}</div>
        </section>
        <section class="nb-sec" id="nb-deliv-sec">
          <div class="nb-sec-head"><span>今日产物</span>${nbToday.length ? `<span class="nb-cnt" id="nb-today-cnt">${nbToday.length}</span>` : ""}</div>
          <div id="nb-today-body">${notebookDelivRowsHTML(nbToday, "今日暂无生成文件")}</div>
          ${notebookPages("today", nbTodayOffset, nbTodayTotal)}
          ${notebookOlderHTML()}
        </section>`;
    return `<header class="nb-head">
      <div class="nb-head-title"><span>小本本</span>${datePart}</div>
      <button type="button" class="icon-btn nb-close" id="nb-close" title="关闭" aria-label="关闭">${NB_ICO_X}</button>
    </header>
    <div class="nb-body">${status}${bodyInner}</div>`;
  }
  function positionNotebookPop() {
    const btn = $("#notebook-btn"), pop = $("#notebook-pop");
    if (!pop || pop.hidden) return;
    if (innerWidth <= 760) {
      pop.style.left = "";
      pop.style.top = "";
      pop.style.maxHeight = "";
      return;
    }
    const r = btn?.getBoundingClientRect?.() || { right: innerWidth - 16, bottom: 56 };
    const popW = Math.min(340, innerWidth - 20);
    const left = Math.max(10, Math.min(innerWidth - popW - 10, r.right - popW));
    const top = Math.min(innerHeight - 160, Math.max(8, r.bottom + 8));
    pop.style.left = `${left}px`;
    pop.style.top = `${top}px`;
    pop.style.maxHeight = "calc(100vh - 96px)";
  }
  function renderNotebookPop({ keepSearchFocus = false } = {}) {
    const pop = $("#notebook-pop");
    if (!pop || !nbOpen) return;
    const search = keepSearchFocus && document.activeElement?.id === "nb-search" ? document.activeElement : null;
    const pos = search?.selectionStart;
    const top = pop.querySelector(".nb-body")?.scrollTop || 0;
    const hadFocus = pop.contains?.(document.activeElement);
    pop.innerHTML = notebookPopHTML();
    if (hadFocus && !search) $("#nb-close")?.focus?.({ preventScroll: true });
    if (search) {
      const next = $("#nb-search");
      next?.focus({ preventScroll: true });
      if (pos != null) next?.setSelectionRange?.(pos, pos);
      const body = pop.querySelector(".nb-body");
      if (body) body.scrollTop = top;
    }
    positionNotebookPop();
  }
  function applyNotebookResponse(r) {
    nbDate = typeof r?.date === "string" ? r.date : nbDate;
    const act = r?.active || {};
    const partial = new Set(r?.partial || []);
    nbError = partial.size ? "部分内容未更新" : "";
    if (partial.has("tasks")) act.tasks = nbActive.tasks;
    if (partial.has("approvals")) {
      act.pending = [...(act.pending || []).filter((p) => p.kind !== "approval"), ...nbActive.pending.filter((p) => p.kind === "approval")];
    }
    nbActive = {
      tasks: Array.isArray(act.tasks) ? act.tasks : [],
      workers: Array.isArray(act.workers) ? act.workers : [],
      pending: Array.isArray(act.pending) ? act.pending : [],
    };
    nbToday = Array.isArray(r?.today_deliverables) ? r.today_deliverables : [];
    nbOlder = Array.isArray(r?.older_deliverables) ? r.older_deliverables : [];
    nbOlderTotal = typeof r?.older_total === "number" ? r.older_total : nbOlder.length;
    nbTodayTotal = r.today_total ?? nbToday.length;
    nbOlderMatches = r.older_matches ?? nbOlder.length;
    nbLoaded = true;
    for (const d of [...nbToday, ...nbOlder]) {
      if (d?.machine) nbKnownMachines.add(String(d.machine).trim());
    }
    for (const w of nbActive.workers) {
      if (w?.machine) nbKnownMachines.add(String(w.machine).trim());
    }
    syncNotebookBadge();
  }
  function loadNotebook({ keepSearchFocus = false } = {}) {
    const url = notebookURL();
    if (nbRequest?.url === url) return nbRequest.promise;
    nbRequest?.controller.abort();
    const req = nbRequest = { url, controller: new AbortController() };
    nbLoading = true;
    nbError = "";
    if (nbOpen && !nbLoaded) renderNotebookPop();
    req.promise = api(url, { signal: req.controller.signal }).then((data) => {
      if (nbRequest === req && url === notebookURL()) applyNotebookResponse(data);
    }).catch(() => {
      if (nbRequest !== req || url !== notebookURL()) return;
      nbError = nbLoaded ? "刷新失败，部分内容可能已过期" : "小本本加载失败";
    }).finally(() => {
      if (nbRequest !== req) return;
      nbRequest = null;
      nbLoading = false;
      if (url === notebookURL()) renderNotebookPop({ keepSearchFocus });
    });
    return req.promise;
  }
  function prefetchNotebook() {
    if (nbOpen) return;
    loadNotebook().catch(() => {});
  }
  function toggleNotebookPop(open) {
    const btn = $("#notebook-btn"), pop = $("#notebook-pop"), backdrop = $("#notebook-backdrop");
    if (!pop) return;
    const next = open === undefined ? !nbOpen : Boolean(open);
    if (next === nbOpen && pop.hidden === !next) return;
    if (next) pop._return = document.activeElement === document.body ? btn : document.activeElement;
    nbOpen = next;
    btn?.classList.toggle("active", next);
    btn?.setAttribute("aria-expanded", next ? "true" : "false");
    pop.hidden = !next;
    if (backdrop) backdrop.hidden = !next;
    if (next) {
      const cmdkDlg = $("#cmdk");
      if (cmdkDlg?.open) { try { cmdkDlg.close(); } catch {} }
      const rp = $("#router-pop");
      if (rp && !rp.hidden) toggleRouterPop(false);
      if (typeof toggleQuotaPop === "function") toggleQuotaPop(false);
      renderNotebookPop();
      $("#nb-close")?.focus?.({ preventScroll: true });
      loadNotebook();
    } else {
      clearTimeout(nbSearchTimer);
      restoreFocus(pop._return || btn);
      pop._return = null;
    }
  }
  async function openMemoryTaskPreview(path, title = "") {
    if (!path) return;
    toggleNotebookPop(false);
    const body = $("#fv-body");
    if (!body) return;
    const seq = ++fileSeq;
    const signal = beginFile("pane");
    const request = { seq: "preview-" + seq, controller: transfers.pane, current: () => seq === fileSeq && !signal.aborted };
    if (body.dataset) body.dataset.fileMachine = "";
    body.classList.remove("is-code", "is-flush");
    currentOpenFile = null;
    setFileHead("", "", false);
    $("#fv-name").textContent = title || nbFileName(path);
    $("#fv-path").textContent = path;
    body.innerHTML = readStateHTML("loading");
    showFilePane();
    try {
      const file = await fetchMemoryFile(path, { revalidate: true, request });
      if (!request.current()) return;
      if (!file) throw new Error(memFileErrors.get(path) || "读取失败");
      const text = String(file?.text || "");
      setFileHead("Markdown", text, true);
      const dlBtn = $("#fv-dl"), wideBtn = $("#fv-wide");
      if (dlBtn) dlBtn.hidden = true;
      if (wideBtn) wideBtn.hidden = true;
      body.innerHTML = (memFileErrors.has(path) ? readStateHTML("stale", "刷新失败，显示上次内容", "memory-retry") : "")
        + (text ? `<div class="msg assistant fv-md">${mdRender(text)}</div>` : readStateHTML("empty"));
    } catch (err) {
      if (seq !== fileSeq) return;
      body.innerHTML = readStateHTML("error", err?.message, "memory-retry");
    }
    body.querySelector?.("[data-memory-retry]")?.addEventListener("click", () => openMemoryTaskPreview(path, title));
  }

  $("#notebook-btn")?.addEventListener("click", (e) => {
    e.stopPropagation();
    toggleNotebookPop();
  });
  $("#notebook-backdrop")?.addEventListener("click", () => toggleNotebookPop(false));
  $("#notebook-pop")?.addEventListener("input", (e) => {
    if (e.target?.id === "nb-search" || e.target?.matches?.("#nb-search")) {
      nbQuery = e.target.value || "";
      nbOlderOffset = 0;
      clearTimeout(nbSearchTimer);
      nbSearchTimer = setTimeout(() => {
        if (nbOpen) loadNotebook({ keepSearchFocus: true }).catch((err) => toast(err.message, "attn"));
      }, 220);
    }
  });
  $("#notebook-pop")?.addEventListener("toggle", (e) => {
    const det = e.target?.id === "nb-older-details" ? e.target : null;
    if (det) nbOlderOpen = Boolean(det.open);
  }, true);
  $("#notebook-pop")?.addEventListener("click", async (e) => {
    if (e.target.closest("#nb-close")) {
      e.preventDefault();
      toggleNotebookPop(false);
      return;
    }
    if (e.target.closest("[data-nb-retry]")) {
      await loadNotebook();
      return;
    }
    const page = e.target.closest("[data-nb-page]");
    if (page) {
      if (page.dataset.nbPage === "today") nbTodayOffset = Number(page.dataset.offset);
      else { nbOlderOffset = Number(page.dataset.offset); nbOlderOpen = true; }
      await loadNotebook();
      return;
    }
    const sumEl = e.target.closest("#nb-older-summary");
    if (sumEl) {
      const det = sumEl.closest("#nb-older-details") || $("#nb-older-details");
      if (det) setTimeout(() => { nbOlderOpen = Boolean(det.open); }, 0);
      return;
    }
    const nbMachineBtn = e.target.closest("[data-nb-machine-filter]");
    if (nbMachineBtn) {
      const nextM = nbMachineBtn.dataset.nbMachineFilter ?? "__all";
      if (nbMachine !== nextM) {
        nbMachine = nextM;
        nbOlderOffset = 0;
        nbOlderOpen = true;
        renderNotebookPop();
        loadNotebook().catch((err) => toast(err.message, "attn"));
      }
      return;
    }
    const nbJumpBtn = e.target.closest("[data-nb-jump]");
    if (nbJumpBtn) {
      const eid = nbJumpBtn.dataset.nbJump;
      toggleNotebookPop(false);
      if (eid) {
        if (view === "collie" && typeof jumpToEntry === "function") jumpToEntry(eid);
        else location.hash = `#/collie?entry=${encodeURIComponent(eid)}`;
      }
      return;
    }
    const nbTaskBtn = e.target.closest("[data-nb-task-path]");
    if (nbTaskBtn) {
      e.preventDefault();
      e.stopPropagation();
      openMemoryTaskPreview(nbTaskBtn.dataset.nbTaskPath, nbTaskBtn.dataset.nbTaskTitle || "");
      return;
    }
    const nbPrevBtn = e.target.closest("[data-nb-preview]");
    if (nbPrevBtn) {
      e.preventDefault();
      e.stopPropagation();
      toggleNotebookPop(false);
      openDeliverable(nbPrevBtn.dataset.nbPreview, nbPrevBtn.dataset.nbMachine || "", nbPrevBtn, false);
      return;
    }
    const nbDlBtn = e.target.closest("[data-nb-dl]");
    if (nbDlBtn) {
      e.preventDefault();
      e.stopPropagation();
      if (artifactUI?.downloadArtifact) {
        artifactUI.downloadArtifact(nbDlBtn.dataset.nbDl, nbDlBtn.dataset.nbMachine || "", nbDlBtn);
      }
      return;
    }
  });
  document.addEventListener("click", (e) => {
    if (!nbOpen) return;
    // Retry and filters can replace the clicked button before this event bubbles.
    if (e.composedPath?.().includes($("#notebook-pop")) || e.target.closest?.("#notebook-pop") || e.target.closest?.("#notebook-btn")) return;
    toggleNotebookPop(false);
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && nbOpen) {
      e.preventDefault();
      toggleNotebookPop(false);
    }
  });
  window.addEventListener("resize", positionNotebookPop);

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
        ["SQLite 刷盘 P95", lat.sqlite_p95_ms, 20, "ms"],
      ].map(([lbl, val, lim, unit]) => {
        const has = val != null && !Number.isNaN(Number(val));
        const pct = has ? Math.min(100, Math.max(4, (Number(val) / (lim * 1.25)) * 100)) : 0;
        const cls = !has ? "is-nodata" : (Number(val) >= lim * 2 ? "is-err" : (Number(val) >= lim ? "is-warn" : "is-ok"));
        const txt = has ? (unit === "ms" ? `${Number(val).toFixed(1)} ms` : `${Number(val).toFixed(2)} s`) : "—";
        const tipRows = `实测|${txt}|${cls.replace("is-", "")};参考阈值|< ${lim} ${unit}|`;
        return `<div class="mon-meter-row" data-mon-tip-title="${lbl}" data-mon-tip-rows="${esc(tipRows)}">
          <div class="mon-meter-head"><span>${lbl}</span><b class="${cls}">${txt}</b></div>
          <div class="mon-meter-track"><span class="mon-meter-fill ${cls}" style="width:${pct.toFixed(1)}%"></span></div>
        </div>`;
      }).join("");

      // Zone 2: Engines breakdown + Nodes health
      const engines = Array.isArray(ch.engines) ? ch.engines : [];
      const engHTML = engines.length ? engines.map((e) => {
        const name = e.engine === "codex" ? "Codex" : (e.engine === "agy" ? "Antigravity" : "Pi");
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
      const upBudget = Number(mem.upfront_budget) || 6144;
      const upPct = Math.min(100, (upBytes / upBudget) * 100);
      const upCls = upBytes > upBudget ? "is-err" : (upBytes > upBudget * 0.85 ? "is-warn" : "is-ok");
      const budP95 = mem.budget_p95_pct != null ? Number(mem.budget_p95_pct) : null;
      const budCls = budP95 == null ? "is-nodata" : (budP95 >= 98 ? "is-warn" : "is-ok");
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
          <div class="mon-meter-row" data-mon-tip-title="上电上下文水位" data-mon-tip-rows="当前体积|${monFmtBytes(upBytes)}|${upCls.replace("is-", "")};建议上限|${monFmtBytes(upBudget)}|;活跃任务|${mem.open_tasks || 0} 项|;已归档|${mem.done_tasks || 0} 项|">
            <div class="mon-meter-head"><span>上电必读水位（6 KB 线）</span><b class="${upCls}">${monFmtBytes(upBytes)}</b></div>
            <div class="mon-meter-track"><span class="mon-meter-fill ${upCls}" style="width:${upPct.toFixed(1)}%"></span></div>
          </div>
          <div class="mon-meter-row" data-mon-tip-title="首包注入预算 P95" data-mon-tip-rows="预算占比|${budP95 == null ? "—" : budP95.toFixed(1) + "%"}|${budCls.replace("is-", "")};项目命中|${hitPct == null ? "—" : hitPct.toFixed(1) + "%"}|ok;跨项目误注|${mem.cross_project_leaks || 0} 次|${(mem.cross_project_leaks || 0) > 0 ? "err" : "ok"}">
            <div class="mon-meter-head"><span>上下文注入预算 P95</span><b class="${budCls}">${budP95 == null ? "—" : `${budP95.toFixed(1)}%`}</b></div>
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

  // ───────────────────────────── memory: what Collie keeps between sessions
  let memEditing = false;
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
    const upFront = typeof r.up_front === "number" ? r.up_front : (r.loaded || 0);
    const msgSize = typeof r.messages_size === "number" ? r.messages_size : Math.max(0, (r.loaded || 0) - (upFront || 0));
    const budget = Math.max(1, r.budget || 10240);
    const over = upFront > budget;
    const bd = r.breakdown || {};
    const insB = bd.instructions ?? (files.find((f) => f.name === "instructions.md")?.size || 0);
    const idxB = bd.index ?? (files.find((f) => f.name === "notes/index.md")?.size || 0);
    const tskB = bd.tasks ?? files.filter((f) => /^tasks\/[^/]+\.md$/.test(f.name)).reduce((s, f) => s + (f.size || 0), 0);
    const segPct = (b) => Math.min(100, Math.max(b > 0 ? 1.5 : 0, (b / budget) * 100)).toFixed(1);

    const ins = by((f) => f.name === "instructions.md");
    const tasks = by((f) => /^tasks\/[^/]+\.md$/.test(f.name));
    const topicNotes = by((f) => f.name.startsWith("notes/") && f.name !== "notes/index.md").sort((a, b) => a.name.localeCompare(b.name));
    const indexFile = files.find((f) => f.name === "notes/index.md");
    const done = by((f) => f.name.startsWith("tasks/done/")).sort((a, b) => new Date(b.mod) - new Date(a.mod));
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
        const pane = !w.ended && paneOf(w.name), past = !pane && workerHist(w.name, w.created_at);
        const href = pane ? `#/p/${encodeURIComponent(pane)}` : past ? `#/h/${encodeURIComponent(past.id)}` : "";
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
          <span class="mem-stat-label"><svg viewBox="0 0 24 24"><rect x="3" y="5" width="18" height="14" rx="2.5"/><path d="M7 15h4M7 10h10"/></svg>新会话启动预载预算</span>
          <span class="badge ${over ? "candidate" : "ok"}">${over ? "超出建议值 · 建议做梦精简" : "精简健康"}</span>
        </div>
        <div class="mem-meter-row">
          <span>${kb(upFront)} <small>/ 建议上限 ${kb(budget)}</small></span>
          <small class="mono" title="所有记忆与自建 Skill 均以 Hub 为权威主本">${esc(tilde(r.dir))}（Hub 主本）</small>
        </div>
        <div class="mem-meter seg ${over ? "warn" : ""}">
          <i class="seg-ins" style="width:${segPct(insB)}%" title="长期指令 ${kb(insB)}"></i>
          <i class="seg-idx" style="width:${segPct(idxB)}%" title="笔记目录索引 ${kb(idxB)}"></i>
          <i class="seg-tsk" style="width:${segPct(tskB)}%" title="在途任务 ${kb(tskB)}"></i>
        </div>
        <div class="mem-legend">
          <span><b class="lg-dot ins"></b>指令 ${kb(insB)}</span>
          <span><b class="lg-dot idx"></b>目录 ${kb(idxB)}</span>
          <span><b class="lg-dot tsk"></b>在途 ${kb(tskB)}</span>
          ${msgSize > 0 ? `<span class="lg-sep">·</span><span title="Hub 自动维护最近 10 条回复，独立于 10 KB 预算">另附最近回复 ${kb(msgSize)}</span>` : ""}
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

          <g class="mf-node" data-mf-title="Hub 网关自动快照（零 Token 消耗）" data-mf-tip="每当 Collie 发送正式回复，Hub Go 进程会自动把最近 10 条回复摘录覆写到 messages.md（不调用大模型），避免重启或换新会话后失忆重复汇报。">
            <rect class="mf-card" x="28" y="160" width="152" height="44" rx="11"/>
            <circle class="mf-dot sig" cx="46" cy="182" r="3.5"/>
            <text class="mf-title" x="58" y="186">网关快照</text>
            <text class="mf-cap" x="166" y="186" text-anchor="end">自动</text>
          </g>

          <!-- Center Hub Tiers -->
          <g class="mf-node" data-mf-title="第一层：核心预载（当前 ${kb(upFront)} / 上限 ${kb(budget)}）" data-mf-tip="每次 Collie 开启新会话开场必读的全部文件：长期指令 instructions.md (${kb(insB)}) + 笔记目录 notes/index.md (${kb(idxB)}，只读目录不读正文) + 在途任务 tasks/*.md (${kb(tskB)}) + 最近回复 messages.md (${kb(msgSize)}) + 各 Skill 一句话触发条件。">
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
          <text class="mf-edge ok" x="715" y="61" text-anchor="middle">必读</text>

          <path class="mf-wire-dash" d="M676,118 C714,118 718,86 754,86" marker-end="url(#mf-arr-sig)"/>
          <text class="mf-edge sig" x="715" y="106" text-anchor="middle">按需</text>

          <path class="mf-wire-sig" d="M676,134 C714,134 718,162 754,162" marker-end="url(#mf-arr-sig)"/>
          <text class="mf-edge sig" x="715" y="156" text-anchor="middle">同步</text>

          <!-- Right Column: 2 Runtime Targets -->
          <g class="mf-node" data-mf-title="Collie 主脑新会话（Mac / Hub）" data-mf-tip="每次唤醒或上下文轮转重开时，先一次性注入「核心预载」（${kb(upFront)}）；对话中涉及具体项目或续派侧栏时，再按需 Read 对应经验笔记或展开中枢 Skill。">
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
        ${legacy.length ? `<div class="mem-sec"><div class="mem-sec-hd"><h4>旧版单文件记忆</h4><span class="mem-load-pill must">待下次做梦自动迁移</span></div><div class="card">${legacy.map((f) => card(f, { open: true })).join("")}</div></div>` : ""}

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
            <span class="mem-load-pill must">每次新会话必读</span>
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
            <span class="mem-load-pill must">每次新会话必读（独立计费）</span>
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
            <span class="mem-load-pill lazy">命中话题时才 Read · 不占 10 KB 启动预算</span>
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

    return `<div class="mem-sec first">
        <div class="mem-sec-hd">
          <h4>夜间做梦整理日记</h4>
          <span class="mem-load-pill cold">冷归档 · 不注入新会话</span>
          <span class="mem-src-pill">${r.last_dream ? `上次整理：${dayTime(r.last_dream)}` : "记录每次做梦精简了哪些规则与发现的模式"}</span>
          <span class="grow"></span>
          <button type="button" class="btn small" data-act="dream-now" ${r.dreaming ? "disabled" : ""}>${r.dreaming ? "整理中…" : "立即整理记忆"}</button>
        </div>
        <div class="card">${dreams.length
          ? dreams.map((d, i) => `<details class="mem-fold" ${i === 0 ? "open" : ""} data-path="dreams/${esc(d.name)}" data-mem-path="${esc(d.path)}"><summary><span class="mono mem-name">${esc(d.name.replace(/\.md$/, ""))}</span><span class="grow">${esc(d._loaded === false ? "展开后按需加载正文" : firstLine(d.text, d.name))}</span><span class="muted mono" style="font-size:11.5px">${kb(d.size || d.text?.length || 0)}</span></summary><div class="mem-body msg assistant">${d._loaded === false
            ? (d._err
              ? `<div class="mem-seed-empty"><span>加载失败：${esc(d._err)}</span><button type="button" class="btn small" data-mem-reload="${esc(d.path)}">重试</button></div>`
              : `<div class="mem-seed-empty"><span>正在按需加载正文…</span></div>`)
            : renderDreamBody(d.text)}</div></details>`).join("")
          : `<div class="empty-state"><span class="es-ico"><svg viewBox="0 0 24 24"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/></svg></span><b>还没有做梦整理记录</b><span>当天有新对话时，Collie 会在凌晨自动回顾对话并精简长期记忆，也可点击上方「立即整理记忆」手动触发。</span></div>`}</div>
      </div>

      <div class="mem-sec">
        <div class="mem-sec-hd">
          <h4>已结项任务归档（${done.length}）</h4>
          <span class="mem-load-pill cold">冷归档 · 不占任何会话预算</span>
          <span class="grow"></span>
          ${done.length > 4 ? `<input type="search" class="mem-arch-search" data-mem-arch-filter placeholder="搜索历史归档任务…" value="${esc(memArchiveFilter)}">` : ""}
        </div>
        <div class="card" id="mem-done-list">${filteredDone.length
          ? filteredDone.map((f) => card(f, { label: f.name.replace(/^tasks\/done\//, ""), crew: true, deletable: true })).join("")
          : `<div class="mem-compact-empty">${q ? "没有匹配该关键词的归档任务" : "暂无已归档的历史任务"}</div>`}</div>
      </div>`;
  }

  // ───────────────────────────── timers: visual schedule picker + modal editor
  const WEEK = [["mon", "一"], ["tue", "二"], ["wed", "三"], ["thu", "四"], ["fri", "五"], ["sat", "六"], ["sun", "日"]];
  const WEEK_ORDER = WEEK.map((w) => w[0]);
  const WEEK_SET = new Set(WEEK_ORDER);
  const UNIT = { m: "分钟", h: "小时" };
  const SCHED_MODES = [
    ["daily", "每天"],
    ["weekdays", "工作日"],
    ["weekly", "每周"],
    ["every", "每隔"],
    ["at", "指定时间"],
    ["in", "稍后一次"],
  ];
  const pad2 = (n) => String(n).padStart(2, "0");
  const isClockStr = (s) => /^([01]\d|2[0-3]):([0-5]\d)$/.test(String(s || ""));
  function isDateStr(s) {
    const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(s || ""));
    if (!m) return false;
    const y = +m[1], mo = +m[2], d = +m[3];
    const dt = new Date(y, mo - 1, d);
    return dt.getFullYear() === y && dt.getMonth() + 1 === mo && dt.getDate() === d;
  }
  function defaultAtParts(now = new Date()) {
    const soon = new Date(now.getTime() + 60 * 60 * 1000);
    soon.setMinutes(0, 0, 0);
    return {
      atDate: `${soon.getFullYear()}-${pad2(soon.getMonth() + 1)}-${pad2(soon.getDate())}`,
      atTime: `${pad2(soon.getHours())}:${pad2(soon.getMinutes())}`,
    };
  }
  // describeSpec turns "weekly mon,thu 09:00" into "每周一、四 09:00".
  function describeSpec(spec) {
    const raw = String(spec || "").trim();
    if (!raw) return "";
    const f = raw.split(/\s+/);
    const dur = (d) => {
      const m = /^(\d+(?:\.\d+)?)([mhs])$/.exec(d || "");
      if (!m) return d || "";
      const n = +m[1];
      if (m[2] === "h" && n >= 24 && n % 24 === 0) return `${n / 24} 天`;
      if (m[2] === "m" && n >= 60 && n % 60 === 0) return `${n / 60} 小时`;
      return `${n} ${UNIT[m[2]] || "秒"}`;
    };
    switch (f[0]) {
      case "daily": return f.length === 2 && isClockStr(f[1]) ? `每天 ${f[1]}` : raw;
      case "weekdays": return f.length === 2 && isClockStr(f[1]) ? `工作日 ${f[1]}` : raw;
      case "weekly": {
        if (f.length !== 3 || !isClockStr(f[2])) return raw;
        const parts = f[1].toLowerCase().split(",").map((x) => x.trim()).filter(Boolean);
        if (!parts.length || parts.some((d) => !WEEK_SET.has(d))) return raw;
        return `每周${parts.map((d) => WEEK.find((w) => w[0] === d)[1]).join("、")} ${f[2]}`;
      }
      case "every": return f.length === 2 && /^(\d+(?:\.\d+)?)([mhs])$/.test(f[1]) ? `每隔 ${dur(f[1])}` : raw;
      case "in": return f.length === 2 && /^(\d+(?:\.\d+)?)([mhs])$/.test(f[1]) ? `${dur(f[1])}后（一次）` : raw;
      case "at": return f.length === 3 && isDateStr(f[1]) && isClockStr(f[2]) ? `${f[1]} ${f[2]}（一次）` : raw;
    }
    return raw;
  }
  // parseTimerSpec decodes a backend timer spec into visual schedule picker state.
  // Any valid or legacy expression outside the 6 structured modes falls back to "custom".
  function parseTimerSpec(spec, now = new Date()) {
    const defAt = defaultAtParts(now);
    const base = {
      mode: "daily",
      clock: "09:00",
      days: ["mon"],
      everyN: 2,
      everyU: "h",
      atDate: defAt.atDate,
      atTime: defAt.atTime,
      inN: 30,
      inU: "m",
      customSpec: "",
    };
    const raw = String(spec || "").trim();
    if (!raw) return base;
    const f = raw.split(/\s+/);
    if (f.length === 2 && f[0] === "daily" && isClockStr(f[1])) {
      return { ...base, mode: "daily", clock: f[1] };
    }
    if (f.length === 2 && f[0] === "weekdays" && isClockStr(f[1])) {
      return { ...base, mode: "weekdays", clock: f[1] };
    }
    if (f.length === 3 && f[0] === "weekly" && isClockStr(f[2])) {
      const tokens = f[1].toLowerCase().split(",").map((x) => x.trim());
      if (tokens.length && tokens.every((d) => WEEK_SET.has(d))) {
        const set = new Set(tokens);
        const days = WEEK_ORDER.filter((d) => set.has(d));
        return { ...base, mode: "weekly", days, clock: f[2] };
      }
    }
    if (f.length === 2 && f[0] === "every") {
      const m = /^([1-9]\d*)([mh])$/.exec(f[1]);
      if (m) return { ...base, mode: "every", everyN: +m[1], everyU: m[2] };
    }
    if (f.length === 2 && f[0] === "in") {
      const m = /^([1-9]\d*)([mh])$/.exec(f[1]);
      if (m) return { ...base, mode: "in", inN: +m[1], inU: m[2] };
    }
    if (f.length === 3 && f[0] === "at" && isDateStr(f[1]) && isClockStr(f[2])) {
      return { ...base, mode: "at", atDate: f[1], atTime: f[2] };
    }
    return { ...base, mode: "custom", customSpec: raw };
  }
  // buildTimerSpec serializes visual picker state into a backend-legal spec string.
  function buildTimerSpec(state, opts = {}) {
    const mode = state?.mode || "daily";
    if (mode === "daily" || mode === "weekdays") {
      const clock = String(state?.clock || "").trim();
      if (!isClockStr(clock)) return { err: "请选择执行时间" };
      return { spec: `${mode} ${clock}` };
    }
    if (mode === "weekly") {
      const clock = String(state?.clock || "").trim();
      if (!isClockStr(clock)) return { err: "请选择执行时间" };
      const picked = new Set((state?.days || []).map((d) => String(d).toLowerCase()).filter((d) => WEEK_SET.has(d)));
      const days = WEEK_ORDER.filter((d) => picked.has(d));
      if (!days.length) return { err: "请至少选择一天" };
      return { spec: `weekly ${days.join(",")} ${clock}` };
    }
    if (mode === "every") {
      const rawN = state?.everyN;
      const n = Number(rawN);
      if (rawN === "" || rawN === null || rawN === undefined || !Number.isInteger(n) || n < 1) {
        return { err: "间隔数值需为大于等于 1 的整数" };
      }
      const u = String(state?.everyU || "");
      if (u === "m" || u === "h") return { spec: `every ${n}${u}` };
      if (u === "d") return { spec: `every ${n * 24}h` };
      return { err: "请选择时间单位" };
    }
    if (mode === "in") {
      const rawN = state?.inN;
      const n = Number(rawN);
      if (rawN === "" || rawN === null || rawN === undefined || !Number.isInteger(n) || n < 1) {
        return { err: "延时数值需为大于等于 1 的整数" };
      }
      const u = String(state?.inU || "");
      if (u !== "m" && u !== "h") return { err: "请选择时间单位" };
      return { spec: `in ${n}${u}` };
    }
    if (mode === "at") {
      const date = String(state?.atDate || "").trim();
      const time = String(state?.atTime || "").trim();
      if (!isDateStr(date)) return { err: "请选择有效日期" };
      if (!isClockStr(time)) return { err: "请选择有效时间" };
      if (opts.requireFuture) {
        const now = opts.now || new Date();
        if (new Date(`${date}T${time}`) <= now) return { err: "所选时间已过，请选择未来的时间" };
      }
      return { spec: `at ${date} ${time}` };
    }
    if (mode === "custom") {
      const raw = String(state?.customSpec || "").trim();
      if (!raw) return { err: "请输入调度表达式" };
      return { spec: raw };
    }
    return { err: "不支持的调度模式" };
  }
  window.CollieTimers = { parseTimerSpec, buildTimerSpec, describeSpec };

  function schedulePickerHTML(state, opts = {}) {
    const s = state || parseTimerSpec("");
    const modes = opts.allowCustom ? [...SCHED_MODES, ["custom", "自定义"]] : SCHED_MODES;
    const daySet = new Set(s.days || ["mon"]);
    return `<div class="tm-sched" data-sched-root data-mode="${esc(s.mode)}">
      <div class="seg tm-mode">${modes.map(([m, l]) => `<button type="button" data-mode="${m}" class="${s.mode === m ? "on" : ""}">${l}</button>`).join("")}</div>
      <div class="tm-sched-ctrl">
        <div class="tm-days" data-show="weekly" ${s.mode === "weekly" ? "" : "hidden"}>${WEEK.map(([d, l]) => `<button type="button" data-day="${d}" class="${daySet.has(d) ? "on" : ""}">${l}</button>`).join("")}</div>
        <div class="tm-clock-wrap" data-show="daily weekdays weekly" ${["daily", "weekdays", "weekly"].includes(s.mode) ? "" : "hidden"}>
          <input type="time" name="clock" value="${esc(s.clock || "09:00")}">
        </div>
        <div class="tm-every" data-show="every" ${s.mode === "every" ? "" : "hidden"}>
          <span class="tm-inline-txt">每隔</span>
          <input type="number" name="every_n" min="1" step="1" value="${esc(s.everyN ?? 2)}">
          <select name="every_u" data-title="时间单位"><option value="m" ${s.everyU === "m" ? "selected" : ""}>分钟</option><option value="h" ${s.everyU !== "m" ? "selected" : ""}>小时</option></select>
        </div>
        <div class="tm-at" data-show="at" ${s.mode === "at" ? "" : "hidden"}>
          <input type="date" name="at_date" value="${esc(s.atDate || "")}">
          <input type="time" name="at_time" value="${esc(s.atTime || "09:00")}">
          <button type="button" class="chip-btn" data-at-quick="am">明早 9 点</button>
          <button type="button" class="chip-btn" data-at-quick="eve">今晚 8 点</button>
        </div>
        <div class="tm-in" data-show="in" ${s.mode === "in" ? "" : "hidden"}>
          <input type="number" name="in_n" min="1" step="1" value="${esc(s.inN ?? 30)}">
          <select name="in_u" data-title="时间单位"><option value="m" ${s.inU !== "h" ? "selected" : ""}>分钟</option><option value="h" ${s.inU === "h" ? "selected" : ""}>小时</option></select>
          <span class="tm-inline-txt">后执行一次</span>
          <button type="button" class="chip-btn" data-in-quick="15|m">15 分钟</button>
          <button type="button" class="chip-btn" data-in-quick="30|m">30 分钟</button>
          <button type="button" class="chip-btn" data-in-quick="1|h">1 小时</button>
        </div>
        ${opts.allowCustom ? `<div class="tm-custom" data-show="custom" ${s.mode === "custom" ? "" : "hidden"}>
          <input type="text" name="custom_spec" value="${esc(s.customSpec || "")}" placeholder="例如 daily 09:00、every 2h、in 30m" autocomplete="off" spellcheck="false">
        </div>` : ""}
      </div>
    </div>`;
  }
  function readScheduleFromContainer(root, fallback) {
    const base = fallback || parseTimerSpec("");
    if (!root) return base;
    const schedEl = root.querySelector?.("[data-sched-root]") || root;
    const mode = schedEl?.dataset?.mode || root.dataset?.mode || base.mode || "daily";
    const clockEl = root.clock || root.querySelector?.('input[name="clock"]');
    const everyNEl = root.every_n || root.querySelector?.('input[name="every_n"]');
    const everyUEl = root.every_u || root.querySelector?.('select[name="every_u"]');
    const atDateEl = root.at_date || root.querySelector?.('input[name="at_date"]');
    const atTimeEl = root.at_time || root.querySelector?.('input[name="at_time"]');
    const inNEl = root.in_n || root.querySelector?.('input[name="in_n"]');
    const inUEl = root.in_u || root.querySelector?.('select[name="in_u"]');
    const customEl = root.custom_spec || root.querySelector?.('input[name="custom_spec"]');
    const dayBtns = [...(root.querySelectorAll?.(".tm-days button") || [])];
    const days = dayBtns.length
      ? dayBtns.filter((b) => b.classList?.contains?.("on")).map((b) => b.dataset.day)
      : (base.days || ["mon"]);
    return {
      mode,
      clock: clockEl ? clockEl.value : base.clock,
      days,
      everyN: everyNEl ? everyNEl.value : base.everyN,
      everyU: everyUEl ? everyUEl.value : base.everyU,
      atDate: atDateEl ? atDateEl.value : base.atDate,
      atTime: atTimeEl ? atTimeEl.value : base.atTime,
      inN: inNEl ? inNEl.value : base.inN,
      inU: inUEl ? inUEl.value : base.inU,
      customSpec: customEl ? customEl.value : base.customSpec,
    };
  }
  function syncScheduleVisibility(root, mode) {
    if (!root) return;
    const schedEl = root.querySelector?.("[data-sched-root]");
    if (schedEl) schedEl.dataset.mode = mode;
    if (root.dataset) root.dataset.mode = mode;
    root.querySelectorAll?.(".tm-mode button").forEach((b) => b.classList.toggle("on", b.dataset.mode === mode));
    root.querySelectorAll?.("[data-show]").forEach((el) => {
      el.hidden = !String(el.dataset.show || "").split(" ").includes(mode);
    });
  }
  function applyQuickAt(root, which) {
    const now = new Date();
    const d = new Date(now.getTime());
    if (which === "am") {
      d.setDate(d.getDate() + 1);
      d.setHours(9, 0, 0, 0);
    } else if (which === "eve") {
      d.setHours(20, 0, 0, 0);
      if (d <= now) d.setDate(d.getDate() + 1);
    }
    const dateStr = `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
    const timeStr = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
    const dateEl = root.at_date || root.querySelector?.('input[name="at_date"]');
    const timeEl = root.at_time || root.querySelector?.('input[name="at_time"]');
    if (dateEl) dateEl.value = dateStr;
    if (timeEl) timeEl.value = timeStr;
  }
  function applyQuickIn(root, specStr) {
    const [n, u] = String(specStr || "").split("|");
    const nEl = root.in_n || root.querySelector?.('input[name="in_n"]');
    const uEl = root.in_u || root.querySelector?.('select[name="in_u"]');
    if (nEl && n) nEl.value = n;
    if (uEl && u) { uEl.value = u; syncPick(uEl); }
  }
  function syncTimerForm(f) {
    if (!f) return;
    const sched = readScheduleFromContainer(f);
    syncScheduleVisibility(f, sched.mode);
    const r = buildTimerSpec(sched, { requireFuture: true });
    const target = f.target?.selectedOptions?.[0]?.textContent || "Collie";
    const sum = f.querySelector?.(".tm-sum");
    if (sum) {
      sum.textContent = r.err ? r.err : `${describeSpec(r.spec)} · 交给 ${target.replace(/（.*）/, "")}`;
      sum.classList?.toggle("err", !!r.err);
    }
  }

  const hasValidTime = (t) => !!(t && !String(t).startsWith("0001-01-01") && !isNaN(new Date(t)));
  function isTimerModalOpen() {
    return !!(timerModalId || $("#timer-edit-dlg")?.open);
  }
  function autoSizeTimerTextarea(ta) {
    if (!ta || !ta.style) return;
    ta.style.height = "auto";
    if (ta.scrollHeight > 0) ta.style.height = `${Math.min(320, Math.max(92, ta.scrollHeight))}px`;
  }
  function timersSig(ts) {
    return JSON.stringify(ts.map((t) => [t.id, t.enabled, t.next_run, t.last_run, t.spec, t.text, t.target, t.thread, t.owner]))
      + "|" + (endedTimersOpen ? "1" : "0")
      + "|" + sup.workers.filter((w) => !w.ended).map((w) => w.name).join(",");
  }
  function rerenderTimers() {
    const body = $("#panel-body");
    if (!body || view !== "timers") return;
    body._timerSig = timersSig(timersData);
    body.innerHTML = timersHTML(timersData);
    enhanceSelects(body);
  }
  function renderTimerModalStatus() {
    const st = timerModalState;
    const saveBtn = $("#tm-modal-save");
    const cancelBtn = $("#tm-modal-cancel");
    const delBtn = $("#tm-modal-del");
    const msgEl = $("#tm-modal-msg");
    if (saveBtn) {
      saveBtn.disabled = !!st?.saving;
      saveBtn.textContent = st?.saving ? "保存中…" : "保存";
    }
    if (cancelBtn) cancelBtn.disabled = !!st?.saving;
    if (delBtn) delBtn.disabled = !!st?.saving;
    if (msgEl) {
      if (st?.error) {
        msgEl.hidden = false;
        msgEl.className = "tm-edit-msg is-err";
        msgEl.textContent = st.error;
      } else {
        msgEl.hidden = true;
        msgEl.textContent = "";
      }
    }
  }
  function syncTimerModalPreview() {
    const st = timerModalState;
    const prevEl = $("#tm-modal-preview");
    if (!st || !prevEl) return;
    const r = buildTimerSpec(st.sched, { requireFuture: false });
    if (r.err) {
      prevEl.textContent = r.err;
      prevEl.className = "tm-sched-preview is-err";
    } else {
      prevEl.textContent = describeSpec(r.spec) || r.spec;
      prevEl.className = "tm-sched-preview";
    }
  }
  function openTimerModal(id) {
    const t = timersData.find((x) => x.id === id);
    const dlg = $("#timer-edit-dlg");
    if (!t || !dlg) return;
    const sched = parseTimerSpec(t.spec);
    timerModalId = t.id;
    timerModalState = {
      id: t.id,
      sched,
      text: t.text || "",
      enabled: !!t.enabled,
      saving: false,
      error: "",
    };
    const idEl = $("#tm-modal-id");
    if (idEl) idEl.textContent = t.id;
    const metaEl = $("#tm-modal-meta");
    if (metaEl) {
      metaEl.innerHTML = [
        `<span><b>下次运行</b>${t.enabled && hasValidTime(t.next_run) ? esc(fullTime(t.next_run)) : "已暂停"}</span>`,
        `<span><b>投递目标</b>${esc(t.target || "Collie")}</span>`,
        `<span><b>归属</b>${t.owner === "you" ? "手动创建" : t.owner ? esc(t.owner) + " 创建" : "系统"}${t.thread ? ` · ${esc(t.thread)}` : ""}</span>`,
        hasValidTime(t.last_run) ? `<span><b>上次运行</b>${esc(fullTime(t.last_run))}</span>` : "",
      ].filter(Boolean).join("");
    }
    const pickerEl = $("#tm-modal-picker");
    if (pickerEl) {
      pickerEl.innerHTML = schedulePickerHTML(sched, { allowCustom: true });
      enhanceSelects(pickerEl);
    }
    const enBtn = $("#tm-modal-enable");
    const enTxt = $("#tm-modal-enable-txt");
    if (enBtn) enBtn.setAttribute("aria-checked", timerModalState.enabled ? "true" : "false");
    if (enTxt) enTxt.textContent = timerModalState.enabled ? "启用中" : "已暂停";
    const ta = $("#tm-modal-text");
    if (ta) {
      ta.value = timerModalState.text;
      setTimeout(() => autoSizeTimerTextarea(ta));
    }
    syncTimerModalPreview();
    renderTimerModalStatus();
    if (!dlg.open) dlg.showModal();
  }
  function closeTimerModal(force = false) {
    if (!force && timerModalState?.saving) return;
    const dlg = $("#timer-edit-dlg");
    timerModalId = "";
    timerModalState = null;
    if (dlg?.open) dlg.close();
  }

  function timersHTML(ts) {
    const initSched = parseTimerSpec("weekdays 09:00");
    setTimeout(() => {
      const f = $("#timer-form"); if (f) syncTimerForm(f);
    });
    const clockIco = '<svg viewBox="0 0 24 24"><circle cx="12" cy="13" r="8"/><path d="M12 9v4.2l2.8 1.8M9.5 2h5"/></svg>';
    const chevIco = '<svg class="tm-chev" viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg>';
    const activeCnt = ts.filter((t) => t.enabled).length;
    return `<div class="panel-banner">
        <span class="pb-ico">${clockIco}</span>
        <div class="pb-body">
          <div class="pb-title">周期巡检与延后跟进调度</div>
          <div class="pb-desc">到点自动向 Collie（或指定运行中的子 Agent）投递提醒或巡检任务；Collie 在执行长耗时任务时也会自主创建跟进闹钟。</div>
        </div>
        <span class="pb-pill">${activeCnt ? `${activeCnt} 个启用中` : "空闲"}</span>
      </div>
      <div class="card">
        <div class="card-h"><span class="card-h-main">${clockIco}<span>新建定时调度</span></span><span class="card-h-sub">支持循环周期或单次延时</span></div>
        <div class="tm-presets">
          <span>常用模板：</span>
          <button type="button" class="tm-preset-btn" data-tm-preset="weekdays|09:00||检查各台电脑上进行中任务的进展，有卡住或报错的汇总告诉我">+ 工作日 09:00 晨间巡检</button>
          <button type="button" class="tm-preset-btn" data-tm-preset="every||2h|检查当前运行中的长耗时训练或构建任务是否正常，无异常则无需打扰">+ 每 2 小时检查长任务</button>
          <button type="button" class="tm-preset-btn" data-tm-preset="in||30m|提醒我查看刚才派发任务的最新进展与结果">+ 30 分钟后提醒跟进</button>
        </div>
        <form class="form tm-form" id="timer-form" data-mode="weekdays">
          <div class="tm-row tm-sched-row">
            <span class="tm-lab">执行时间</span>
            ${schedulePickerHTML(initSched, { allowCustom: false })}
          </div>
          <label class="tm-text"><span class="tm-lab">指令内容</span><textarea name="text" rows="2" placeholder="例如：检查各个项目任务的进展，有卡住或需要我确认的汇总告诉我" required></textarea></label>
          <div class="tm-foot">
            <label class="tm-target"><span class="tm-lab" style="width:auto">投递目标</span><select name="target" data-title="到点交给谁"><option value="" data-sub="由协调中枢决定如何拆解与执行">Collie</option>${sup.workers.filter((w) => !w.ended).map((w) => `<option value="${esc(w.name)}" data-sub="${esc(KIND_LABEL[w.kind] || w.kind)}">${esc(w.name)}</option>`).join("")}</select></label>
            <span class="tm-sum"></span>
            <button class="btn primary small">创建定时</button>
          </div>
        </form>
      </div>
      <div class="card">
        <div class="card-h"><span class="card-h-main">已配置的定时任务</span><span class="card-h-sub">${ts.length ? `共 ${ts.length} 项（${activeCnt} 项启用中）` : "暂无任务"}</span></div>
        ${(() => {
          if (!ts.length) {
            return `<div class="empty-state"><span class="es-ico">${clockIco}</span><b>还没有配置定时任务</b><span>可在上方直接点击「常用模板」一键填入，或在聊天中直接对 Collie 说「每天早上 9 点帮我检查一次进展」。</span></div>`;
          }
          const activeList = ts.filter((t) => t.enabled);
          const endedList = ts.filter((t) => !t.enabled);
          const rowHTML = (t) => {
            const summaryText = String(t.text || "").replace(/\s+/g, " ").trim() || "（无内容）";
            const specLabel = describeSpec(t.spec) || t.spec || "未设置";
            const nextShort = t.enabled && hasValidTime(t.next_run) ? when(t.next_run) : "";
            return `<li class="tm-item ${t.enabled ? "" : "is-paused"}" data-timer-item="${esc(t.id)}">
              <button type="button" class="tm-row-head" data-timer-open="${esc(t.id)}">
                <span class="tm-dot ${t.enabled ? "is-on" : "is-off"}" aria-hidden="true"></span>
                <span class="tm-spec-pill" title="${esc(t.spec)}">${esc(specLabel)}</span>
                <span class="tm-summary-text">${esc(summaryText)}</span>
                <span class="tm-row-meta">${t.enabled
                  ? (nextShort ? `<span class="tm-next"><span class="tm-next-prefix">下次 </span>${esc(nextShort)}</span>` : `<span class="tm-state-tag is-on">启用中</span>`)
                  : `<span class="tm-state-tag is-paused">已暂停</span>`}</span>
                ${chevIco}
              </button>
            </li>`;
          };
          let out = activeList.length ? `<ul class="tm-list">${activeList.map(rowHTML).join("")}</ul>` : "";
          if (endedList.length) {
            out += `<details class="tm-ended" data-ended-timers ${endedTimersOpen || !activeList.length ? "open" : ""}><summary>已暂停 / 已结束（${endedList.length}）</summary><ul class="tm-list">${endedList.map(rowHTML).join("")}</ul></details>`;
          }
          return out;
        })()}
      </div>`;
  }
  // Timer list & create form interactions
  $("#panel-body").addEventListener("click", (e) => {
    const openRow = e.target.closest("[data-timer-open]");
    if (openRow) {
      openTimerModal(openRow.dataset.timerOpen);
      return;
    }
    const presetBtn = e.target.closest("[data-tm-preset]");
    if (presetBtn) {
      const f = $("#timer-form");
      if (!f) return;
      const [mode, clock, extra, text] = presetBtn.dataset.tmPreset.split("|");
      syncScheduleVisibility(f, mode);
      if (clock && f.clock) f.clock.value = clock;
      if (mode === "every" && extra) {
        const m = /^(\d+)([mh])$/.exec(extra);
        if (m) {
          if (f.every_n) f.every_n.value = m[1];
          if (f.every_u) { f.every_u.value = m[2]; syncPick(f.every_u); }
        }
      } else if (mode === "in" && extra) {
        const m = /^(\d+)([mh])$/.exec(extra);
        if (m) {
          if (f.in_n) f.in_n.value = m[1];
          if (f.in_u) { f.in_u.value = m[2]; syncPick(f.in_u); }
        }
      }
      if (f.text) f.text.value = text || "";
      syncTimerForm(f);
      f.text?.focus();
      return;
    }
    const f = e.target.closest("#timer-form");
    if (!f) return;
    const b = e.target.closest("button[type=button]");
    if (!b) return;
    if (b.dataset.mode) syncScheduleVisibility(f, b.dataset.mode);
    if (b.dataset.day) b.classList.toggle("on");
    if (b.dataset.atQuick) applyQuickAt(f, b.dataset.atQuick);
    if (b.dataset.inQuick) applyQuickIn(f, b.dataset.inQuick);
    syncTimerForm(f);
  });
  $("#panel-body").addEventListener("input", (e) => {
    const f = e.target.closest("#timer-form");
    if (f) syncTimerForm(f);
  });
  $("#panel-body").addEventListener("change", (e) => {
    const f = e.target.closest("#timer-form");
    if (f) syncTimerForm(f);
  });

  // Timer edit modal interactions (backdrop click, Esc, visual picker, PATCH save, delete)
  const timerDlg = $("#timer-edit-dlg");
  const timerEditForm = $("#timer-edit-form");
  timerDlg?.addEventListener("click", (e) => {
    if (e.target === timerDlg) {
      closeTimerModal();
      return;
    }
    if (e.target.closest("[data-tm-close]")) {
      closeTimerModal();
      return;
    }
    if (e.target.closest("#tm-modal-enable") && timerModalState) {
      timerModalState.enabled = !timerModalState.enabled;
      timerModalState.error = "";
      const enBtn = $("#tm-modal-enable");
      const enTxt = $("#tm-modal-enable-txt");
      if (enBtn) enBtn.setAttribute("aria-checked", timerModalState.enabled ? "true" : "false");
      if (enTxt) enTxt.textContent = timerModalState.enabled ? "启用中" : "已暂停";
      renderTimerModalStatus();
      return;
    }
    if (e.target.closest("#tm-modal-del") && timerModalState && !timerModalState.saving) {
      const id = timerModalState.id;
      const cur = timersData.find((x) => x.id === id);
      const label = cur ? (describeSpec(cur.spec) || cur.spec || id) : id;
      if (typeof confirm === "function" && !confirm(`确认删除定时任务「${label}」？`)) return;
      (async () => {
        timerModalState.saving = true;
        timerModalState.error = "";
        renderTimerModalStatus();
        try {
          await api(`/api/super/timers/${encodeURIComponent(id)}/delete`, { method: "POST", body: {} });
          timersData = timersData.filter((x) => x.id !== id);
          sup.timers = timersData.filter((x) => x.enabled).length;
          renderSide();
          closeTimerModal(true);
          toast("已删除定时任务");
          rerenderTimers();
        } catch (err) {
          if (timerModalState) {
            timerModalState.saving = false;
            timerModalState.error = err.message || "删除失败";
            renderTimerModalStatus();
          }
        }
      })();
      return;
    }
    const b = e.target.closest("#tm-modal-picker button[type=button]");
    if (b && timerModalState) {
      const pickerEl = $("#tm-modal-picker");
      if (b.dataset.mode) {
        const nextMode = b.dataset.mode;
        if (nextMode === "custom" && timerModalState.sched.mode !== "custom") {
          const built = buildTimerSpec(timerModalState.sched, { requireFuture: false });
          if (built.spec) {
            timerModalState.sched.customSpec = built.spec;
            const cInp = pickerEl?.querySelector('input[name="custom_spec"]');
            if (cInp) cInp.value = built.spec;
          }
        }
        syncScheduleVisibility(pickerEl, nextMode);
        timerModalState.sched = { ...readScheduleFromContainer(pickerEl, timerModalState.sched), mode: nextMode };
      } else if (b.dataset.day) {
        b.classList.toggle("on");
        timerModalState.sched = readScheduleFromContainer(pickerEl, timerModalState.sched);
      } else if (b.dataset.atQuick) {
        applyQuickAt(pickerEl, b.dataset.atQuick);
        timerModalState.sched = readScheduleFromContainer(pickerEl, timerModalState.sched);
      } else if (b.dataset.inQuick) {
        applyQuickIn(pickerEl, b.dataset.inQuick);
        timerModalState.sched = readScheduleFromContainer(pickerEl, timerModalState.sched);
      }
      timerModalState.error = "";
      syncTimerModalPreview();
      renderTimerModalStatus();
    }
  });
  timerDlg?.addEventListener("cancel", (e) => {
    if (timerModalState?.saving) { e.preventDefault(); return; }
    timerModalId = "";
    timerModalState = null;
  });
  timerDlg?.addEventListener("close", () => {
    timerModalId = "";
    timerModalState = null;
    if (view === "timers") rerenderTimers();
  });
  timerEditForm?.addEventListener("input", (e) => {
    if (!timerModalState) return;
    if (e.target.name === "text") {
      timerModalState.text = e.target.value;
      autoSizeTimerTextarea(e.target);
    } else {
      timerModalState.sched = readScheduleFromContainer($("#tm-modal-picker"), timerModalState.sched);
      syncTimerModalPreview();
    }
    timerModalState.error = "";
    renderTimerModalStatus();
  });
  timerEditForm?.addEventListener("change", (e) => {
    if (!timerModalState || e.target.name === "text") return;
    timerModalState.sched = readScheduleFromContainer($("#tm-modal-picker"), timerModalState.sched);
    timerModalState.error = "";
    syncTimerModalPreview();
    renderTimerModalStatus();
  });
  timerEditForm?.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!timerModalState || timerModalState.saving) return;
    const pickerEl = $("#tm-modal-picker");
    timerModalState.sched = readScheduleFromContainer(pickerEl, timerModalState.sched);
    const ta = $("#tm-modal-text");
    if (ta) timerModalState.text = ta.value;
    const built = buildTimerSpec(timerModalState.sched, { requireFuture: false });
    if (built.err) {
      timerModalState.error = built.err;
      syncTimerModalPreview();
      renderTimerModalStatus();
      return;
    }
    const cleanText = String(timerModalState.text || "").trim();
    if (!cleanText) {
      timerModalState.error = "请填写任务内容";
      renderTimerModalStatus();
      ta?.focus();
      return;
    }
    const id = timerModalState.id;
    timerModalState.saving = true;
    timerModalState.error = "";
    renderTimerModalStatus();
    try {
      const updated = await api(`/api/super/timers/${encodeURIComponent(id)}`, {
        method: "PATCH",
        body: {
          spec: built.spec,
          text: cleanText,
          enabled: !!timerModalState.enabled,
        },
      });
      const idx = timersData.findIndex((x) => x.id === id);
      if (idx >= 0) timersData[idx] = updated;
      else timersData.push(updated);
      if (!updated.enabled) endedTimersOpen = true;
      sup.timers = timersData.filter((x) => x.enabled).length;
      renderSide();
      closeTimerModal(true);
      rerenderTimers();
      toast("定时任务已保存");
    } catch (err) {
      if (timerModalState) {
        timerModalState.saving = false;
        timerModalState.error = err.message || "保存失败";
        renderTimerModalStatus();
      }
    }
  });

  function hooksHTML(r) {
    const base = location.origin + "/hooks/";
    const url = (src) => `${base}${src}?key=${r.hook_key}`;
    const curlCmd = `curl -X POST '${url("ci")}' -H 'Content-Type: application/json' -d '{"thread":"build-42","text":"nightly build failed"}'`;
    const copySvg = '<svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg>';
    const linkIco = '<svg viewBox="0 0 24 24"><path d="M10 13a5 5 0 0 0 7.07 0l2.12-2.12a5 5 0 0 0-7.07-7.07L10.7 5.2"/><path d="M14 11a5 5 0 0 0-7.07 0L4.8 13.1a5 5 0 0 0 7.07 7.07l1.41-1.41"/></svg>';
    return `<div class="panel-banner">
        <span class="pb-ico">${linkIco}</span>
        <div class="pb-body">
          <div class="pb-title">外部事件网关与零 Token 噪音拦截</div>
          <div class="pb-desc">将 GitHub、飞书或自定义 CI 事件接入 Collie。所有请求入口毫秒级返回 <code>202 Accepted</code>，并在 Go 网关层先经过滤规则筛选，无关噪音不唤醒大模型。</div>
        </div>
        <span class="pb-pill">202 Fast-Ingress</span>
      </div>
      <div class="card">
        <div class="card-h"><span class="card-h-main">${linkIco}<span>Webhook 专属接入地址</span></span><span class="card-h-sub">附带独立鉴权密钥</span></div>
        <div class="hook-ep-list">
          <div class="hook-ep">
            <span class="hook-ep-ico"><svg viewBox="0 0 24 24"><circle cx="6" cy="6" r="2.2"/><circle cx="6" cy="18" r="2.2"/><circle cx="18" cy="8" r="2.2"/><path d="M6 8.2v7.6M18 10.2v1.3a3.5 3.5 0 0 1-3.5 3.5H6"/></svg></span>
            <div class="hook-ep-main">
              <div class="hook-ep-head"><b>GitHub 仓库事件</b><span class="ep-tag">application/json</span><small>仓库 Settings → Webhooks 粘贴即可</small></div>
              <div class="code"><span>${esc(url("github"))}</span><button type="button" class="icon-btn" data-copy="${esc(url("github"))}" title="复制 GitHub Webhook 地址">${copySvg}</button></div>
            </div>
          </div>
          <div class="hook-ep">
            <span class="hook-ep-ico"><svg viewBox="0 0 24 24"><path d="M21 11.5a8.4 8.4 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.4 8.4 0 0 1-3.8-.9L3 21l1.9-5.7a8.4 8.4 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.4 8.4 0 0 1 3.8-.9h.5a8.5 8.5 0 0 1 8 8v.5Z"/></svg></span>
            <div class="hook-ep-main">
              <div class="hook-ep-head"><b>飞书 / Lark 事件订阅</b><span class="ep-tag">url_verification</span><small>开放平台事件订阅请求地址，自动通过握手校验</small></div>
              <div class="code"><span>${esc(url("feishu"))}</span><button type="button" class="icon-btn" data-copy="${esc(url("feishu"))}" title="复制飞书订阅地址">${copySvg}</button></div>
            </div>
          </div>
          <div class="hook-ep">
            <span class="hook-ep-ico"><svg viewBox="0 0 24 24"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg></span>
            <div class="hook-ep-main">
              <div class="hook-ep-head"><b>通用 HTTP / CI 脚本触发</b><span class="ep-tag">POST JSON</span><small>路径末尾名称（如 <code>ci</code>）自动作为事件 source</small></div>
              <div class="code"><span>${esc(curlCmd)}</span><button type="button" class="icon-btn" data-copy="${esc(curlCmd)}" title="复制 curl 示例命令">${copySvg}</button></div>
            </div>
          </div>
        </div>
      </div>
      <div class="card">
        <div class="card-h"><span class="card-h-main"><svg viewBox="0 0 24 24"><path d="M3 5h18l-7 8.2V19l-4 2v-7.8Z"/></svg><span>事件过滤规则（免唤醒省 Token）</span></span><button type="button" class="btn small" id="add-policy">+ 添加规则</button></div>
        <div class="policy-presets">
          <span>快捷预设：</span>
          <button type="button" class="chip-btn" data-preset-source="webhook:github" data-preset-action="candidate">+ GitHub 按需判断</button>
          <button type="button" class="chip-btn" data-preset-source="webhook:feishu" data-preset-action="respond">+ 飞书消息必回</button>
          <button type="button" class="chip-btn" data-preset-source="webhook:ci" data-preset-action="ignore">+ 屏蔽 CI 噪音</button>
        </div>
        <div class="policy-cols"><span>事件来源（Source）</span><span>网关处理策略</span><span>发送人白名单（可选）</span><span></span></div>
        <div id="policies">${(r.policies || []).map(policyRow).join("")}</div>
        <div class="card-foot">
          <p><b>直接忽略</b> 在网关层直接丢弃（0 Token）；<b>按需判断</b> 仅在命中你的长期指令时才行动；<b>直接响应</b> 每次必唤醒 Collie 处理。</p>
          <button type="button" class="btn primary small" id="save-policies">保存过滤规则</button>
        </div>
      </div>`;
  }

  function policyRow(p = { source: "webhook:", action: "candidate", allow: [] }) {
    return `<div class="policy">
      <input data-f="source" class="mono" value="${esc(p.source)}" placeholder="webhook:github">
      <select data-f="action" data-title="网关处理策略">${["respond", "candidate", "ignore"].map((a) => `<option value="${a}" ${p.action === a ? "selected" : ""}>${{ respond: "直接响应（必唤醒）", candidate: "按需判断（省打扰）", ignore: "直接忽略（0 Token）" }[a]}</option>`).join("")}</select>
      <input data-f="allow" value="${esc((p.allow || []).join(", "))}" placeholder="白名单账号（逗号分隔，留空不限）">
      <button type="button" class="icon-btn" data-del-policy title="删除此规则"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></button></div>`;
  }

  // ───────────────────────────── settings: grouped by what they are about
  const ROLE_KINDS = [["codex", "Codex"], ["agy", "Antigravity"], ["pi", "Pi"]];
  const ROLE_KIND_LABEL = { codex: "Codex", agy: "Antigravity", pi: "Pi" };
  let roleProfiles = [];
  let roleEditor = null; // null | { mode: "create" | "edit", index: number, draft: RoleProfile, saving: boolean, error: string }
  let roleDeletingIdx = -1;

  function normalizeRoleClient(r = {}) {
    const k = r.kind === "antigravity" ? "agy" : String(r.kind || "codex").trim();
    return {
      name: String(r.name || "").trim(),
      note: String(r.note || "").trim(),
      machine: String(r.machine || "").trim(),
      kind: ["codex", "agy", "pi"].includes(k) ? k : "codex",
      model: String(r.model || "").trim(),
      effort: String(r.effort || "").trim(),
    };
  }
  function roleMachineLabel(machineId) {
    const id = String(machineId || "").trim();
    if (!id) return "跟随项目";
    if (id === "hub") {
      const localM = (state.machines || []).find((m) => m && m.local && !m.hub);
      if (localM?.name && localM.name !== "本机") return localM.name;
      return "Hub";
    }
    const found = (state.machines || []).find((m) => m && !m.local && !m.hub && m.id === id);
    if (found?.name) return found.name + (found.online === false ? "（离线）" : "");
    if (id === "wlc") return "Win";
    return id;
  }
  function roleMachineOptions(currentMachine = "") {
    const cur = String(currentMachine || "").trim();
    const opts = [{ value: "", label: "跟随项目 / 自动", os: "" }];
    const seen = new Set([""]);
    let hasLocal = false;
    for (const m of (state.machines || [])) {
      if (!m || m.hub) continue;
      if (m.local) {
        hasLocal = true;
        if (!seen.has("hub")) {
          seen.add("hub");
          const baseName = m.name && m.name !== "本机" ? m.name : "Hub";
          const suffix = m.online === false ? "（离线）" : "";
          opts.push({ value: "hub", label: baseName + suffix, os: osKey(m.os) });
        }
      } else if (m.id && !seen.has(m.id)) {
        seen.add(m.id);
        const suffix = m.online === false ? "（离线）" : "";
        opts.push({ value: m.id, label: (m.name || m.id) + suffix, os: osKey(m.os) });
      }
    }
    if (!hasLocal && !seen.has("hub")) {
      seen.add("hub");
      opts.push({ value: "hub", label: "Hub", os: "linux" });
    }
    if (cur && !seen.has(cur)) {
      seen.add(cur);
      opts.push({ value: cur, label: roleMachineLabel(cur), os: "" });
    }
    return opts;
  }
  function roleApiMachine(machineVal, kindVal) {
    const m = String(machineVal || "").trim();
    if (m === "hub") return "";
    if (m) return m;
    const ms = runnableMachines();
    const kShort = kindVal === "antigravity" ? "agy" : kindVal;
    return ms.find((x) => !x.agents || x.agents.includes(kShort))?.id || ms[0]?.id || "";
  }
  async function fillRoleModels(form) {
    if (!form) return;
    const kindSel = form.role_kind || $('[name="role_kind"]', form);
    const machineSel = form.role_machine || $('[name="role_machine"]', form);
    const modelSel = form.role_model || $('[name="role_model"]', form);
    const effSel = form.role_effort || $('[name="role_effort"]', form);
    if (!kindSel || !modelSel || !effSel) return;
    enhance(modelSel); enhance(effSel);
    const kShort = kindSel.value === "antigravity" ? "agy" : (kindSel.value || "codex");
    const apiMachine = roleApiMachine(machineSel ? machineSel.value : "", kShort);
    const savedModel = modelSel.dataset.value ?? modelSel.value;
    const savedEffort = effSel.dataset.value ?? effSel.value;
    const seq = modelSel._loadSeq = (modelSel._loadSeq || 0) + 1;
    modelSel.innerHTML = `<option value="">读取中…</option>`;
    syncPick(modelSel);
    const info = await modelsFor(kShort, apiMachine);
    if (seq !== modelSel._loadSeq) return;
    const { model: want, effort: wantEff } = modelChoice(info, savedModel, savedEffort);
    effSel.dataset.value = wantEff || savedEffort || "";
    const notice = $('[data-role-probe]', form);
    const target = (state.machines || []).find(m => apiMachine ? m.id === apiMachine : m.local);
    const known = (info.models || []).length > 0;
    const missing = known && want && !info.models.some(m => m.id === want);
    if (notice) {
      notice.textContent = machineSel?.value && !target ? "指定机器不可用，保留原选择，请手动核对。"
        : target?.online === false ? "指定机器离线，保留原选择，派发前请检查连接。"
        : target?.agents && !target.agents.includes(kShort) ? "当前机器未提供该引擎，保留原选择，请手动核对。"
        : !known ? "暂未取得模型能力，保留原选择。"
        : missing || (savedEffort && !wantEff) ? "当前机器未确认支持所选模型或强度，请手动核对。"
        : machineSel?.value ? "按指定机器和引擎派发。" : "候选模型来自 " + (target?.name || "Hub") + "，派发时以项目所在机器为准。";
    }
    const list = [...(info.models || [])];
    if (want && !list.some((m) => m.id === want)) list.unshift({ id: want });
    const sub = (m) => [m.label && m.label !== m.id ? m.id : "", m.note && m.note !== m.id && !(m.label && m.note.startsWith(m.label)) ? m.note : ""].filter(Boolean).join(" · ");
    modelSel.innerHTML = `<option value="" data-sub="${esc(info.default ? "默认 " + info.default : "继承引擎默认设置")}">继承默认${info.default ? "（" + esc(info.default.split("/").pop()) + "）" : ""}</option>`
      + list.map((m) => `<option value="${esc(m.id)}" data-sub="${esc(sub(m))}" ${m.id === want ? "selected" : ""}>${esc(m.label || m.id)}</option>`).join("");
    modelSel.value = want || "";
    delete modelSel.dataset.value;
    const fillEffort = () => {
      const effs = [...effortsFor(info, modelSel.value)];
      const cur = effSel.dataset.value ?? effSel.value;
      if (cur && !effs.includes(cur) && effSel.dataset.value) effs.unshift(cur);
      const defE = effs.includes(info.default_effort) ? info.default_effort : "";
      effSel.innerHTML = `<option value="" data-sub="${esc(defE ? "默认 " + (EFFORT_LABEL[defE] || defE) : "继承引擎默认设置")}">继承默认${defE ? "（" + esc(EFFORT_LABEL[defE] || defE) + "）" : ""}</option>`
        + effs.map((e) => `<option value="${esc(e)}" data-sub="${esc(e)}" ${e === cur ? "selected" : ""}>${esc(EFFORT_LABEL[e] || e)}</option>`).join("");
      effSel.value = effs.includes(cur) ? cur : "";
      delete effSel.dataset.value;
      effSel.disabled = effs.length === 0;
      syncPick(effSel);
    };
    fillEffort();
    syncPick(modelSel);
    modelSel.onchange = () => {
      if (roleEditor) roleEditor.draft.model = modelSel.value;
      fillEffort();
      if (roleEditor) roleEditor.draft.effort = effSel.value;
      syncPick(modelSel);
    };
  }
  function bindRoleProfileForm(form) {
    if (!form || form._roleBound) return;
    form._roleBound = true;
    const kindSel = form.role_kind || $('[name="role_kind"]', form);
    const machineSel = form.role_machine || $('[name="role_machine"]', form);
    const modelSel = form.role_model || $('[name="role_model"]', form);
    const effSel = form.role_effort || $('[name="role_effort"]', form);
    fillRoleModels(form);
    kindSel?.addEventListener("change", () => {
      if (roleEditor) {
        roleEditor.draft.kind = kindSel.value;
        roleEditor.draft.model = "";
        roleEditor.draft.effort = "";
      }
      if (modelSel) modelSel.dataset.value = "";
      if (effSel) effSel.dataset.value = "";
      fillRoleModels(form);
    });
    machineSel?.addEventListener("change", () => {
      if (roleEditor) roleEditor.draft.machine = machineSel.value;
      fillRoleModels(form);
    });
    effSel?.addEventListener("change", () => {
      if (roleEditor) roleEditor.draft.effort = effSel.value;
    });
  }
  function roleProfileEditorHTML(ed) {
    if (!ed) return "";
    const d = ed.draft || normalizeRoleClient({});
    const mOpts = roleMachineOptions(d.machine);
    const kOpts = ROLE_KINDS.map(([k, l]) => `<option value="${k}" data-glyph="${k}" ${d.kind === k ? "selected" : ""}>${l}</option>`).join("");
    const mHtml = mOpts.map((o) => `<option value="${esc(o.value)}" ${o.os ? `data-os="${esc(o.os)}"` : ""} ${o.value === d.machine ? "selected" : ""}>${esc(o.label)}</option>`).join("");
    return `<form class="role-editor" id="role-profile-form" novalidate>
      <div class="role-editor-head">
        <b>${ed.mode === "edit" ? "编辑身份卡" : "新增身份卡"}</b>
      </div>
      <div class="role-form-grid">
        <label>名称<input name="role_name" value="${esc(d.name)}" placeholder="例如：前端、后端、独立验收" autocomplete="off" required></label>
        <label>用途备注<input name="role_note" value="${esc(d.note)}" placeholder="例如：负责前端 UI 交互与样式" autocomplete="off"></label>
        <label>机器<select name="role_machine" data-title="执行机器">${mHtml}</select></label>
        <label>引擎<select name="role_kind" data-title="执行引擎">${kOpts}</select></label>
        <label>模型<select name="role_model" data-title="模型" data-value="${esc(d.model || "")}"><option value="${esc(d.model || "")}" selected>${esc(d.model || "继承默认")}</option></select></label>
        <label>思考强度<select name="role_effort" data-title="思考强度" data-value="${esc(d.effort || "")}"><option value="${esc(d.effort || "")}" selected>${esc(EFFORT_LABEL[d.effort] || d.effort || "继承默认")}</option></select></label>
      </div>
      <p class="muted" data-role-probe aria-live="polite"></p>
      <p class="role-form-err" id="role-form-err" role="alert" ${ed.error ? "" : "hidden"}>${esc(ed.error || "")}</p>
      <div class="role-editor-foot">
        <button type="button" class="btn small ghost" data-role-cancel ${ed.saving ? "disabled" : ""}>取消</button>
        <button type="submit" class="btn primary small" id="role-save-btn" ${ed.saving ? "disabled" : ""}>${ed.saving ? "保存中…" : "保存"}</button>
      </div>
    </form>`;
  }
  function roleProfilesInnerHTML() {
    const roleIco = '<svg viewBox="0 0 24 24"><rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><circle cx="9" cy="10.5" r="2"/><path d="M6.2 15.8c.7-1.4 1.7-2.1 2.8-2.1s2.1.7 2.8 2.1M14 9.5h3.5M14 13h3.5"/></svg>';
    const listHTML = roleProfiles.length
      ? `<div class="role-list">${roleProfiles.map((r, i) => {
          const isEditing = roleEditor && roleEditor.mode === "edit" && roleEditor.index === i;
          const isDel = roleDeletingIdx === i;
          const specParts = [
            ROLE_KIND_LABEL[r.kind] || r.kind,
            r.model || "继承默认",
            r.effort ? `思考 ${EFFORT_LABEL[r.effort] || r.effort}` : "默认思考",
          ];
          return `<div class="role-card${isEditing ? " is-editing" : ""}" data-role-card="${i}">
            <div class="role-main">
              <div class="role-top">
                <b class="role-name">${esc(r.name)}</b>
                <span class="role-chip">${esc(roleMachineLabel(r.machine))}</span>
              </div>
              <div class="role-specs">${specParts.map((p, idx) => `<span class="role-spec${idx === 1 && r.model ? " mono" : ""}">${esc(p)}</span>`).join('<span class="role-sep" aria-hidden="true">·</span>')}</div>
              ${r.note ? `<p class="role-note">${esc(r.note)}</p>` : ""}
            </div>
            <div class="role-acts">
              <button type="button" class="btn small ghost" data-role-edit="${i}" ${isDel ? "disabled" : ""}>编辑</button>
              <button type="button" class="btn small ghost role-del-btn" data-role-del="${i}" ${isDel ? "disabled" : ""}>${isDel ? "删除中…" : "删除"}</button>
            </div>
          </div>`;
        }).join("")}</div>`
      : (!roleEditor ? `<div class="role-empty">暂无身份卡，新增后可按用途固定引擎、模型与思考强度</div>` : "");
    return `<header class="role-sec-head">
        <span class="set-ico">${roleIco}</span>
        <div class="set-head-txt">
          <h4>身份卡</h4>
          <p>按用途固定机器、引擎、模型与思考强度，派活时可直接按角色选用。</p>
        </div>
        <button type="button" class="btn small" id="role-add-btn" data-role-add>新增身份卡</button>
      </header>
      ${roleEditor ? roleProfileEditorHTML(roleEditor) : ""}
      ${listHTML}`;
  }
  function renderRoleProfilesSection() {
    const sec = $("#role-profiles-sec");
    if (!sec) return;
    sec.innerHTML = roleProfilesInnerHTML();
    enhanceSelects(sec);
    if (roleEditor) {
      bindRoleProfileForm($("#role-profile-form", sec) || $("#role-profile-form"));
    }
  }

  // Fills a model picker and its effort picker from what that agent offers.
  async function fillModels(form, who) {
    const kindSel = form[who + "_kind"], modelSel = form[who + "_model"], effSel = form[who + "_effort"];
    enhance(modelSel); enhance(effSel);
    const kShort = kindSel.value === "antigravity" ? "agy" : kindSel.value;
    let machine = "";
    if (who === "worker" && form.worker_machine) {
      machine = form.worker_machine.value;
    } else if (who === "router") {
      machine = form.router_machine ? form.router_machine.value : "";
      if (machine === "hub") machine = "";
    }
    const savedModel = modelSel.dataset.value ?? modelSel.value, savedEffort = effSel.dataset.value ?? effSel.value;
    const seq = modelSel._loadSeq = (modelSel._loadSeq || 0) + 1;
    modelSel.innerHTML = `<option value="">读取中…</option>`;
    syncPick(modelSel);
    const info = await modelsFor(kShort, machine);
    if (seq !== modelSel._loadSeq) return;
    const { model: want, effort: wantEff } = modelChoice(info, savedModel, savedEffort);
    effSel.dataset.value = wantEff;
    const list = [...(info.models || [])];
    if (want && !list.some((m) => m.id === want)) list.unshift({ id: want });
    const sub = (m) => [m.label && m.label !== m.id ? m.id : "", m.note && m.note !== m.id && !(m.label && m.note.startsWith(m.label)) ? m.note : ""].filter(Boolean).join(" · ");
    modelSel.innerHTML = `<option value="" data-sub="${esc(info.default ? "现在是 " + info.default : "用 agent 自己的设置")}">默认${info.default ? "（" + esc(info.default.split("/").pop()) + "）" : ""}</option>`
      + list.map((m) => `<option value="${esc(m.id)}" data-sub="${esc(sub(m))}" ${m.id === want ? "selected" : ""}>${esc(m.label || m.id)}</option>`).join("")
      + `<option value="__custom" data-sub="输入列表里没有的模型名">其他…</option>`;
    delete modelSel.dataset.value;
    const fillEffort = () => {
      const effs = effortsFor(info, modelSel.value);
      const cur = effSel.dataset.value ?? effSel.value;
      const defE = effs.includes(info.default_effort) ? info.default_effort : "";
      effSel.innerHTML = `<option value="" data-sub="${esc(defE ? "现在是 " + (EFFORT_LABEL[defE] || defE) : "用 agent 自己的设置")}">默认${defE ? "（" + esc(EFFORT_LABEL[defE] || defE) + "）" : ""}</option>`
        + effs.map((e) => `<option value="${esc(e)}" data-sub="${esc(e)}" ${e === cur ? "selected" : ""}>${esc(EFFORT_LABEL[e] || e)}</option>`).join("");
      delete effSel.dataset.value;
      effSel.disabled = effs.length === 0;
      syncPick(effSel);
    };
    fillEffort();
    syncPick(modelSel);
    modelSel.onchange = () => {
      if (modelSel.value === "__custom") {
        const v = (prompt("模型名（照 agent 的 --model 参数写）") || "").trim();
        if (v) modelSel.add(new Option(v, v, true, true), 1);
        else modelSel.value = "";
      }
      fillEffort();
      syncPick(modelSel);
    };
  }
  function bindSettings(form) {
    if (!form || form._bound) return;
    form._bound = true;
    for (const who of ["router", "worker"]) {
      fillModels(form, who);
      form[who + "_kind"].addEventListener("change", () => {
        const m = form[who + "_machine"] ? form[who + "_machine"].value : "";
        const mem = getSavedModel(form[who + "_kind"].value, m);
        form[who + "_model"].dataset.value = mem?.model || "";
        form[who + "_effort"].dataset.value = mem?.effort || "";
        fillModels(form, who);
      });
    }
    form.router_machine?.addEventListener("change", () => fillModels(form, "router"));
    form.worker_machine?.addEventListener("change", () => fillModels(form, "worker"));
  }

  function settingsHTML(r) {
    const s = r.settings;
    roleProfiles = Array.isArray(s?.roles) ? s.roles.map(normalizeRoleClient) : [];
    roleEditor = null;
    roleDeletingIdx = -1;
    const kindOpts = (v, have) => [["claude", "Claude", "claude"], ["codex", "Codex", "codex"], ["antigravity", "Antigravity", "agy"], ["pi", "Pi", "pi"]].map(([k, l, g]) => {
      const missing = Array.isArray(have) && !have.includes(g);
      return `<option value="${k}" data-glyph="${g}" ${missing ? 'data-sub="所选电脑未安装"' : ""} ${missing && v !== k ? "disabled" : ""} ${v === k ? "selected" : ""}>${l}</option>`;
    }).join("");
    const modelPick = (who, model, effort) => `
          <label>模型<select name="${who}_model" data-title="模型" data-value="${esc(model || "")}"><option value="${esc(model || "")}" selected>${esc(model || "默认")}</option></select></label>
          <label>思考强度<select name="${who}_effort" data-title="思考强度" data-value="${esc(effort || "")}"><option value="${esc(effort || "")}" selected>${esc(EFFORT_LABEL[effort] || effort || "默认")}</option></select></label>`;
    const rMachines = runnableMachines(s.router_machine || "");
    const wMachines = runnableMachines(s.worker_machine || "");
    const showRM = rMachines.length > 1 || (state.machines || []).some((m) => !m.local);
    const showWM = wMachines.length > 1 || (state.machines || []).some((m) => !m.local);
    const defWorkerM = s.worker_machine || preferredWorkMachine("");
    setTimeout(() => bindSettings($("#settings-form")));
    return `<div class="settings-stack">
      <section class="card set-sec role-sec" id="role-profiles-sec">
        ${roleProfilesInnerHTML()}
      </section>
      <form class="settings" id="settings-form">
      <section class="card set-sec">
        <header>
          <span class="set-ico"><svg viewBox="0 0 24 24"><rect x="4" y="4" width="16" height="16" rx="3"/><rect x="9" y="9" width="6" height="6" rx="1"/><path d="M9 2v2M15 2v2M9 20v2M15 20v2M2 9h2M2 15h2M20 9h2M20 15h2"/></svg></span>
          <div class="set-head-txt"><h4>Collie 协调大脑</h4><p>负责与你对话、理解意图、跨机拆解任务与汇总回报。手册与记忆保存在 <code>${esc(tilde(r.router_dir))}</code>，运行在其他电脑上时自动双向同步。</p></div>
        </header>
        <div class="set-grid ${showRM ? "" : "three"}">
          ${showRM ? `<label>运行电脑<select name="router_machine" data-title="Collie 自己运行在哪台电脑"><option value="" data-sub="主脑机器和模型仅由你手动切换" ${!(s.router_machine || "") ? "selected" : ""}>Hub（本机）</option>${rMachines.map((m) => `<option value="${esc(m.id)}" data-os="${osKey(m.os)}" ${m.id === (s.router_machine || "") ? "selected" : ""}>${esc(m.name)}${m.local ? "（hub）" : m.online ? "" : "（离线）"}</option>`).join("")}</select></label>` : ""}
          <label>Agent<select name="router_kind" data-title="Collie 自己用的 agent">${kindOpts(s.router_kind)}</select></label>
          ${modelPick("router", s.router_model, s.router_effort)}
        </div>
        <details class="set-adv" ${(s.router_args || []).length || s.router_engine ? "open" : ""}><summary>更多启动参数与驱动模式</summary>
          <label class="check"><input type="checkbox" name="router_engine" ${s.router_engine ? "checked" : ""}> 主脑启用原生结构化驱动（Phase D1，关闭即回退 herdr）<small>支持 Codex / Antigravity / Pi；Hub 重启自动续接原会话，支持原生中止</small></label>
          <label><input name="router_args" class="mono" value="${esc((s.router_args || []).join(" "))}" placeholder="例如 --permission-mode plan"><small>原样附加在启动命令末尾，一般无需填写</small></label>
        </details>
      </section>

      <section class="card set-sec">
        <header>
          <span class="set-ico"><svg viewBox="0 0 24 24"><path d="M5 12h13M13 7l5 5-5 5"/><rect x="3" y="4" width="4" height="16" rx="1.5"/></svg></span>
          <div class="set-head-txt"><h4>默认派活偏好（兜底默认）</h4><p>当对话未提及特定电脑上的项目、且输入框处于「自动派活」时优先使用的默认电脑与 Agent；若默认电脑离线会自动切至其他在线电脑。</p></div>
        </header>
        <div class="set-grid three">
          <label>Agent<select name="worker_kind" data-title="派活默认用">${kindOpts(s.worker_kind)}</select></label>
          ${modelPick("worker", s.worker_model, s.worker_effort)}
        </div>
        <div class="set-grid three">
          ${showWM ? `<label>执行电脑<select name="worker_machine" data-title="派活默认在哪台电脑">${wMachines.map((m) => `<option value="${esc(m.id)}" data-os="${osKey(m.os)}" ${m.id === defWorkerM ? "selected" : ""}>${esc(m.name)}${m.local ? "（hub）" : m.online ? "" : "（离线）"}</option>`).join("")}</select></label>` : ""}
          <label class="${showWM ? "span2" : "span3"}">默认工作目录<input name="worker_cwd" class="mono" value="${esc(tilde(s.worker_cwd))}"></label>
        </div>
      </section>

      <section class="card set-sec">
        <header>
          <span class="set-ico"><svg viewBox="0 0 24 24"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/></svg></span>
          <div class="set-head-txt"><h4>记忆轮转与夜间整理</h4><p>对话上下文较长时自动平滑交接至新会话，核心进展写入 <code>memory/</code> 继承；每晚自动回顾对话、去重压缩记忆。</p></div>
        </header>
        <div class="set-grid">
          <label>上下文达到多少时平滑换新会话<select name="rotate_pct" data-title="上下文达到多少时换新会话">${[50, 60, 70, 80, -1].map((p) => `<option value="${p}" ${(s.rotate_pct || 60) === p ? "selected" : ""}>${p < 0 ? "从不自动轮转" : p + "%"}</option>`).join("")}</select><small>按当前 Agent 模型的上下文窗口容量计算</small></label>
          <label>每晚自动整理记忆时间<select name="dream_at" data-title="每晚整理记忆时间">${["02:00", "04:00", "06:00", "off"].map((t) => `<option value="${t}" ${(s.dream_at || "04:00") === t ? "selected" : ""}>${t === "off" ? "关闭自动整理" : "每天 " + t}</option>`).join("")}</select><small>当天无新对话时自动跳过，不消耗额外 Token</small></label>
        </div>
      </section>

      <section class="card set-sec">
        <header>
          <span class="set-ico"><svg viewBox="0 0 24 24"><path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.73 21a2 2 0 0 1-3.46 0"/></svg></span>
          <div class="set-head-txt"><h4>外部消息通知</h4><p>当你离开网页时，自动通过飞书推送 Collie 总控汇报以及各项目独立会话的任务完成、待确认与异常提醒。</p></div>
        </header>
        <div class="set-grid">
          <label class="check span3"><input type="checkbox" name="notify_lark" ${s.notify_lark ? "checked" : ""}> 使用 Hub 上的 lark-cli 发送飞书私聊提醒<small id="lark-who" class="muted">· 正在检测 Hub 上的 lark-cli 状态…</small></label>
          <label>群机器人 Webhook<input name="notify_webhook" value="${esc(s.notify_webhook || "")}" placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/…"><small>支持飞书 / Lark 群自定义机器人（发送带直达按钮的交互卡片）或 Slack Webhook</small></label>
          <label>推送触发时机<select name="notify_level" data-title="推送触发时机"><option value="normal" ${(s.notify_level === "normal" || (!s.notify_webhook && !s.notify_lark)) ? "selected" : ""} data-sub="任务跑完、需要确认或报错时均推送飞书卡片">包含任务完成与需介入提醒</option><option value="quiet" ${(s.notify_level === "quiet" && (s.notify_webhook || s.notify_lark)) ? "selected" : ""} data-sub="平时静默，仅在任务阻塞待确认或报错时推送">仅在需要你介入时</option></select><small>当前浏览器前台打开 Collie 页面时自动静音免打扰</small></label>
        </div>
        <div class="notify-test-bar">
          <button type="button" class="btn small" data-act="test-notify">发送测试通知</button>
          <span class="muted" id="notify-test-msg">填好飞书群机器人 Webhook 后可直接点击测试（成功将自动保存通知配置）</span>
        </div>
      </section>

      <div class="set-actions">
        <button type="button" class="btn small" data-act="router-restart">重启 Collie</button>
        <span class="set-hint">保存后全局生效</span>
        <span class="grow"></span>
        <button class="btn primary small">保存全局设置</button>
      </div>
    </form>
    </div>`;
  }

  $("#panel-body").addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target;
    try {
      if (f.id === "timer-form") {
        const r = buildTimerSpec(readScheduleFromContainer(f), { requireFuture: true });
        if (r.err) { toast(r.err, "attn"); return; }
        await api("/api/super/timers", { body: { spec: r.spec, text: f.text.value, target: f.target.value, owner: "you" } });
        toast(`已添加：${describeSpec(r.spec)}`);
        $("#panel-body")._timerSig = "";
        loadPanel("timers");
      } else if (f.id === "mem-new-note-form") {
        let slug = f.slug.value.trim().replace(/\.md$/i, "");
        if (!slug) { toast("请填写文件名标识", "attn"); return; }
        const notePath = "notes/" + slug + ".md";
        const summary = f.summary.value.trim();
        const text = f.text.value.trim() || `# ${slug}\n`;
        await api("/api/super/memory", { body: { path: notePath, text } });
        invalidateMemoryCache("memory/" + notePath);
        if (summary && memLastData?.files) {
          const idxFile = memLastData.files.find((x) => x.name === "notes/index.md");
          const idxPath = idxFile ? canonicalMemPath(idxFile, "file") : "memory/notes/index.md";
          if (memLastData.meta_mode && !memFileCache.has(idxPath)) await fetchMemoryFile(idxPath);
          const idxLoaded = idxFile ? memResolvedFile(idxFile, "file") : null;
          const existingIdx = String(idxLoaded?.text || "# Notes\n").trimEnd();
          if (!existingIdx.includes(slug + ".md")) {
            await api("/api/super/memory", { body: { path: "notes/index.md", text: `${existingIdx}\n${slug}.md — ${summary}\n` } });
            invalidateMemoryCache("memory/notes/index.md");
          }
        }
        memCreatingNote = false;
        memSelNote = notePath;
        $("#panel-body")._memSig = "";
        toast("已创建笔记并同步目录索引");
        loadPanel("memory");
      } else if (f.id === "mem-new-skill-form") {
        const slug = f.slug.value.trim();
        const scope = f.scope.value;
        const desc = f.description.value.trim();
        const mdBody = f.body.value.trim() || `# ${slug}\n`;
        const fullText = `---\nname: ${slug}\ndescription: ${desc}\n---\n\n${mdBody}\n`;
        await api("/api/super/skills", { body: { slug, scope, text: fullText } });
        invalidateMemoryCache(`skills/${slug}/SKILL.md`, `.agents/skills/${slug}/SKILL.md`);
        memCreatingSkill = false;
        memSelSkill = slug;
        $("#panel-body")._memSig = "";
        toast(scope === "shared" ? "已保存到 Hub 并同步至在线电脑" : "已保存到 Hub（Collie 中枢自用）");
        loadPanel("memory");
      } else if (f.classList.contains("mem-skill-edit")) {
        const box = f.closest("[data-skill-slug]");
        const slug = box.dataset.skillSlug;
        const prevScope = box.dataset.skillScope;
        const scope = f.scope.value;
        await api("/api/super/skills", { body: { slug, prev_slug: slug, scope, prev_scope: prevScope, text: f.text.value } });
        invalidateMemoryCache(`skills/${slug}/SKILL.md`, `.agents/skills/${slug}/SKILL.md`);
        memEditing = false;
        $("#panel-body")._memSig = "";
        toast(scope === "shared" ? "已更新 Skill 并同步至各电脑节点" : "已更新 Skill（中枢自用）");
        loadPanel("memory");
      } else if (f.classList.contains("mem-edit")) {
        const box = f.closest("[data-path]");
        const rel = box.dataset.path;
        await api("/api/super/memory", { body: { path: rel, text: f.text.value } });
        invalidateMemoryCache(box.dataset.memPath, "memory/" + rel, rel);
        memEditing = false;
        $("#panel-body")._memSig = "";
        toast("已保存");
        loadPanel("memory");
      } else if (f.id === "role-profile-form") {
        if (!roleEditor || roleEditor.saving) return;
        const nameEl = f.role_name || $('[name="role_name"]', f);
        const noteEl = f.role_note || $('[name="role_note"]', f);
        const machineEl = f.role_machine || $('[name="role_machine"]', f);
        const kindEl = f.role_kind || $('[name="role_kind"]', f);
        const modelEl = f.role_model || $('[name="role_model"]', f);
        const effortEl = f.role_effort || $('[name="role_effort"]', f);
        const nextRole = {
          name: String(nameEl?.value || "").trim(),
          note: String(noteEl?.value || "").trim(),
          machine: String(machineEl?.value || "").trim(),
          kind: String(kindEl?.value || "codex").trim(),
          model: String(modelEl?.value || "").trim(),
          effort: String(effortEl?.value || "").trim(),
        };
        roleEditor.draft = { ...nextRole };
        roleEditor.saving = true;
        roleEditor.error = "";
        const errEl = $("#role-form-err", f) || $("#role-form-err");
        const saveBtn = $("#role-save-btn", f) || $("#role-save-btn");
        if (errEl) { errEl.hidden = true; errEl.textContent = ""; }
        if (saveBtn) { saveBtn.disabled = true; saveBtn.textContent = "保存中…"; }
        const nextRoles = roleEditor.mode === "edit"
          ? roleProfiles.map((r, idx) => (idx === roleEditor.index ? nextRole : r))
          : [...roleProfiles, nextRole];
        try {
          const res = await api("/api/super/settings", { body: { settings: { roles: nextRoles } } });
          roleProfiles = Array.isArray(res?.settings?.roles) ? res.settings.roles.map(normalizeRoleClient) : nextRoles.map(normalizeRoleClient);
          sup.roles = roleProfiles.map((r) => ({ ...r }));
          if (typeof syncSuperRoleHighlight === "function") syncSuperRoleHighlight();
          roleEditor = null;
          renderRoleProfilesSection();
          toast("身份卡已保存");
        } catch (err) {
          if (roleEditor) {
            roleEditor.saving = false;
            roleEditor.error = err.message || "保存失败";
          }
          if (errEl) { errEl.hidden = false; errEl.textContent = err.message || "保存失败"; }
          if (saveBtn) { saveBtn.disabled = false; saveBtn.textContent = "保存"; }
        }
        return;
      } else if (f.id === "settings-form") {
        const cur = (await api("/api/super/settings")).settings;
        const routerEngineEl = f.router_engine || f.elements?.router_engine || (typeof f.querySelector === "function" ? f.querySelector('[name="router_engine"]') : null);
        const s = {
          ...cur,
          router_machine: f.router_machine ? f.router_machine.value : (cur.router_machine || ""),
          router_kind: f.router_kind.value, router_engine: !!routerEngineEl?.checked, router_args: f.router_args.value.split(/\s+/).filter(Boolean),
          router_model: f.router_model.value === "__custom" ? "" : f.router_model.value, router_effort: f.router_effort.value,
          worker_kind: f.worker_kind.value, worker_cwd: f.worker_cwd.value,
          worker_model: f.worker_model.value === "__custom" ? "" : f.worker_model.value, worker_effort: f.worker_effort.value,
          worker_machine: f.worker_machine ? f.worker_machine.value : (cur.worker_machine || ""),
          rotate_pct: +f.rotate_pct.value, dream_at: f.dream_at.value,
          notify_webhook: f.notify_webhook.value.trim(), notify_lark: f.notify_lark.checked, notify_level: f.notify_level.value,
        };
        delete s.reply_chars;
        delete s.stall_minutes;
        delete s.ask_permissions;
        delete s.paused;
        saveLastModel(s.router_kind, s.router_machine, s.router_model, s.router_effort);
        saveLastModel(s.worker_kind, s.worker_machine, s.worker_model, s.worker_effort);
        const engineChanged = s.router_engine !== !!cur.router_engine;
        const relaunch = s.router_machine !== (cur.router_machine || "") || s.router_kind !== cur.router_kind || engineChanged || s.router_model !== (cur.router_model || "") || s.router_effort !== (cur.router_effort || "") || s.router_args.join(" ") !== (cur.router_args || []).join(" ");
        const shouldRestart = engineChanged || (relaunch && !!(sup.router?.alive || sup.router?.status === "failed"));
        const res = await api("/api/super/settings", { body: { settings: s, restart: shouldRestart } });
        if (routerEngineEl && res?.settings && typeof res.settings.router_engine === "boolean") {
          routerEngineEl.checked = res.settings.router_engine;
        }
        renderTarget(true);
        toast(res.restarted ? "已保存，Collie 正在用新配置重启" : "已保存");
      }
    } catch (err) { toast(err.message, "attn"); }
  });

  $("#panel-body").addEventListener("toggle", (e) => {
    if (e.target?.matches?.("details[data-ended-timers]")) {
      endedTimersOpen = e.target.open;
      return;
    }
    if (e.target?.matches?.("details[data-mem-arch]")) {
      memArchOpen = e.target.open;
      store.set("memArchOpen", memArchOpen);
      const cue = e.target.querySelector(".mem-arch-cue");
      if (cue) cue.textContent = memArchOpen ? "收起" : "展开";
      return;
    }
    if (e.target?.matches?.("details.mem-fold[data-mem-path]") && e.target.open && memLastData?.meta_mode) {
      const mp = e.target.dataset.memPath;
      if (mp) {
        const request = panelRead;
        fetchMemoryFile(mp, { request, revalidate: true }).then(() => {
          if (request?.current() && memLastData) renderMemoryDOM(memLastData, memTab);
        });
      }
    }
  }, true);

  // Floating hover tooltip for SVG nodes in `#/memory` flowchart & `#/eval` charts
  function clearMonHover() {
    const monTip = $("#mon-tip");
    if (monTip) monTip.hidden = true;
    const body = $("#panel-body");
    if (!body) return;
    body.querySelectorAll?.(".mon-crosshair")?.forEach((el) => { el.setAttribute("hidden", ""); });
    body.querySelectorAll?.(".mon-pt.is-active")?.forEach((el) => el.classList.remove("is-active"));
  }
  $("#panel-body").addEventListener("pointermove", (e) => {
    const monTip = $("#mon-tip");
    if (monTip) {
      const target = e.target?.closest?.("[data-mon-tip-rows]");
      if (target) {
        const title = target.dataset.monTipTitle || "";
        const rows = (target.dataset.monTipRows || "").split(";").filter(Boolean);
        const sig = title + "\n" + rows.join(";");
        if (monTip._sig !== sig) {
          monTip._sig = sig;
          monTip.innerHTML = `${title ? `<div class="mon-tip-t">${esc(title)}</div>` : ""}<div class="mon-tip-rows">${rows.map((row) => {
            const [k, v, tone] = row.split("|");
            return `<div class="mon-tip-row"><span>${tone ? `<i class="mon-leg-dot is-${esc(tone)}"></i>` : ""}${esc(k || "")}</span><b>${esc(v || "")}</b></div>`;
          }).join("")}</div>`;
        }
        monTip.hidden = false;
        const page = monTip.parentElement;
        const wrap = page.getBoundingClientRect();
        const tw = monTip.offsetWidth || 168, th = monTip.offsetHeight || 72;
        let x = e.clientX - wrap.left + 12;
        let y = e.clientY - wrap.top - th - 10;
        if (x + tw > wrap.width - 8) x = Math.max(8, e.clientX - wrap.left - tw - 12);
        if (y < 6) y = Math.min(wrap.height - th - 6, e.clientY - wrap.top + 14);
        monTip.style.left = `${Math.round(x)}px`;
        monTip.style.top = `${Math.round(y)}px`;

        const svg = target.closest?.(".mon-line-svg");
        if (svg && target.dataset.monIdx != null) {
          const idx = target.dataset.monIdx;
          const chLine = svg.querySelector(".mon-crosshair");
          if (chLine && target.dataset.monX) {
            chLine.setAttribute("x1", target.dataset.monX);
            chLine.setAttribute("x2", target.dataset.monX);
            chLine.removeAttribute("hidden");
          }
          svg.querySelectorAll(".mon-pt.is-active").forEach((el) => el.classList.remove("is-active"));
          svg.querySelectorAll(`.mon-pt[data-mon-pt="${idx}"]`).forEach((el) => el.classList.add("is-active"));
        } else {
          page.querySelectorAll?.(".mon-crosshair")?.forEach((el) => el.setAttribute("hidden", ""));
          page.querySelectorAll?.(".mon-pt.is-active")?.forEach((el) => el.classList.remove("is-active"));
        }
        return;
      }
      clearMonHover();
    }
    const tipEl = $("#mem-flow-tip");
    if (!tipEl) return;
    const g = e.target?.closest?.("[data-mf-tip]");
    if (!g) {
      if (!tipEl.hidden) tipEl.hidden = true;
      return;
    }
    const title = g.dataset.mfTitle || "";
    const body = g.dataset.mfTip || "";
    const sig = title + "\n" + body;
    if (tipEl._sig !== sig) {
      tipEl._sig = sig;
      tipEl.innerHTML = `${title ? `<div class="mft-t">${esc(title)}</div>` : ""}<div class="mft-b">${esc(body)}</div>`;
    }
    tipEl.hidden = false;
    const wrap = tipEl.parentElement.getBoundingClientRect();
    const tw = tipEl.offsetWidth || 300, th = tipEl.offsetHeight || 90;
    let x = e.clientX - wrap.left + 14;
    let y = e.clientY - wrap.top + 14;
    if (x + tw > wrap.width - 10) x = Math.max(10, e.clientX - wrap.left - tw - 12);
    if (y + th > wrap.height - 8) y = Math.max(8, e.clientY - wrap.top - th - 12);
    tipEl.style.left = `${Math.round(x)}px`;
    tipEl.style.top = `${Math.round(y)}px`;
  });
  $("#panel-body").addEventListener("pointerleave", () => {
    clearMonHover();
    const tipEl = $("#mem-flow-tip");
    if (tipEl) tipEl.hidden = true;
  });

  $("#panel-body").addEventListener("input", (e) => {
    if (e.target?.matches?.("[data-mem-arch-filter]")) {
      memArchiveFilter = e.target.value;
      if (memLastData && view === "memory" && memTab === "archive") {
        const q = memArchiveFilter.trim().toLowerCase();
        const done = (memLastData.files || [])
          .filter((f) => f.name.startsWith("tasks/done/"))
          .map((f) => memResolvedFile(f, "file"))
          .sort((a, b) => new Date(b.mod) - new Date(a.mod));
        const filtered = q ? done.filter((f) => f.name.toLowerCase().includes(q) || String(f.text || "").toLowerCase().includes(q)) : done;
        const listEl = $("#mem-done-list");
        if (listEl) {
          listEl.innerHTML = filtered.length
            ? filtered.map((f) => {
                const body = f._loaded
                  ? md(f.text)
                  : (f._error
                    ? `<div class="muted">加载失败：${esc(f._error)} <button type="button" class="btn small" data-mem-reload="${esc(f.path)}">重试</button></div>`
                    : `<div class="muted">${f._loading ? "加载中…" : "展开后按需加载正文…"}</div>`);
                return `<details class="mem-fold" data-path="${esc(f.name)}" data-mem-path="${esc(f.path)}"><summary><span class="mono mem-name">${esc(f.name.replace(/^tasks\/done\//, ""))}</span><span class="grow">${esc(String(f.text || "").split("\n").filter((l) => !/^\s*#/.test(l)).map((l) => l.trim()).find(Boolean) || "")}</span><span class="muted mono" style="font-size:11.5px">${kb(f.size)}</span></summary><div class="mem-body msg assistant" data-view>${body}</div><div class="mem-tools"><span class="muted grow">${esc(dayTime(f.mod))} 更新</span><button type="button" class="btn small danger-ghost" data-act="mem-del" data-del-path="${esc(f.name)}">删除</button><button type="button" class="btn small" data-act="mem-edit">编辑</button></div><form class="mem-edit" hidden><textarea name="text" spellcheck="false">${esc(f.text)}</textarea><div class="form-actions"><span class="muted grow">保存至 Hub 主本。</span><button type="button" class="btn small" data-act="mem-cancel">取消</button><button class="btn primary small">保存修改</button></div></form></details>`;
              }).join("")
            : `<div class="mem-compact-empty">没有匹配该关键词的归档任务</div>`;
        }
      }
    }
  });

  $("#panel-body").addEventListener("click", async (e) => {
    const reloadEl = e.target.closest("[data-mem-reload]");
    if (reloadEl) {
      const mp = reloadEl.dataset.memReload;
      if (mp) {
        const request = panelRead;
        await fetchMemoryFile(mp, { request, revalidate: true });
        if (request?.current() && memLastData) renderMemoryDOM(memLastData, memTab);
      }
      return;
    }
    const jumpEl = e.target.closest("[data-mem-jump]");
    if (jumpEl) {
      const targetTab = jumpEl.dataset.memJump;
      if (jumpEl.dataset.memNote) memSelNote = jumpEl.dataset.memNote;
      if (jumpEl.dataset.memSkill) memSelSkill = jumpEl.dataset.memSkill;
      PANEL_META.memory.set(targetTab);
      beginPanelRead("memory").loading = false;
      renderPanelTabs("memory", memLastData);
      $("#panel-body")._memSig = "";
      if (memLastData) {
        renderMemoryDOM(memLastData, memTab);
        hydrateMemoryTab(memLastData, memTab, { revalidate: true });
      } else {
        loadPanel("memory");
      }
      return;
    }
    const selNoteEl = e.target.closest("[data-sel-note]");
    if (selNoteEl) {
      beginPanelRead("memory").loading = false;
      memSelNote = selNoteEl.dataset.selNote;
      memEditing = false;
      $("#panel-body")._memSig = "";
      if (memLastData) {
        renderMemoryDOM(memLastData, memTab);
        hydrateMemoryTab(memLastData, memTab, { revalidate: true });
      }
      return;
    }
    const selSkillEl = e.target.closest("[data-sel-skill]");
    if (selSkillEl) {
      beginPanelRead("memory").loading = false;
      memSelSkill = selSkillEl.dataset.selSkill;
      memEditing = false;
      $("#panel-body")._memSig = "";
      if (memLastData) {
        renderMemoryDOM(memLastData, memTab);
        hydrateMemoryTab(memLastData, memTab, { revalidate: true });
      }
      return;
    }
    // Eval health panel: window switch, refresh, and CLI hint copy
    const evalWinBtn = e.target.closest("[data-eval-win]");
    if (evalWinBtn) {
      const nextWin = evalWinBtn.dataset.evalWin;
      if (["24h", "7d", "all"].includes(nextWin) && nextWin !== evalWindow) {
        evalWindow = nextWin;
        store.set("evalWindow", nextWin);
        $("#panel-body")._evalSig = "";
        loadPanel("eval");
      }
      return;
    }
    if (e.target.closest("[data-eval-refresh]")) {
      $("#panel-body")._evalSig = "";
      loadPanel("eval");
      return;
    }
    const evalCopyBtn = e.target.closest("[data-eval-copy]");
    if (evalCopyBtn) {
      const cmd = evalCopyBtn.dataset.evalCopy || "";
      if (cmd) {
        try {
          if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(cmd);
          toast("已复制排查命令");
        } catch {
          toast("复制失败，请手动复制", "attn");
        }
      }
      return;
    }

    // Local device preferences inside Settings -> 本机界面与通知
    const prefBtn = e.target.closest(".seg[data-pref] button, button.switch[data-pref]");
    if (prefBtn) {
      if (prefBtn.classList.contains("switch")) {
        const key = prefBtn.dataset.pref, on = prefBtn.getAttribute("aria-checked") !== "true";
        if (key === "notify" && on && "Notification" in window && Notification.permission !== "granted") {
          const p = await Notification.requestPermission();
          if (p !== "granted") { toast("浏览器没有允许通知", "attn"); loadPanel("settings"); return; }
        }
        store.set(key, on);
      } else {
        const key = prefBtn.closest("[data-pref]").dataset.pref, v = prefBtn.dataset.v;
        store.set(key, v);
        if (key === "theme" || key === "text" || key === "mobileScale" || key === "sendKey") applyLook();
      }
      loadPanel("settings");
      return;
    }

    const t = e.target.closest("button");
    if (!t) return;
    if (t.hasAttribute("data-role-add")) {
      roleEditor = {
        mode: "create",
        index: -1,
        draft: normalizeRoleClient({ name: "", note: "", machine: "", kind: "codex", model: "", effort: "" }),
        saving: false,
        error: "",
      };
      renderRoleProfilesSection();
      $('#role-profile-form input[name="role_name"]')?.focus();
      return;
    }
    if (t.hasAttribute("data-role-edit")) {
      const idx = Number(t.dataset.roleEdit);
      if (!Number.isInteger(idx) || idx < 0 || idx >= roleProfiles.length) return;
      roleEditor = {
        mode: "edit",
        index: idx,
        draft: normalizeRoleClient(roleProfiles[idx]),
        saving: false,
        error: "",
      };
      renderRoleProfilesSection();
      $('#role-profile-form input[name="role_name"]')?.focus();
      return;
    }
    if (t.hasAttribute("data-role-cancel")) {
      if (roleEditor?.saving) return;
      roleEditor = null;
      renderRoleProfilesSection();
      return;
    }
    if (t.hasAttribute("data-role-del")) {
      const idx = Number(t.dataset.roleDel);
      if (!Number.isInteger(idx) || idx < 0 || idx >= roleProfiles.length || roleDeletingIdx >= 0) return;
      const nextRoles = roleProfiles.filter((_, i) => i !== idx);
      roleDeletingIdx = idx;
      renderRoleProfilesSection();
      try {
        const res = await api("/api/super/settings", { body: { settings: { roles: nextRoles } } });
        roleProfiles = Array.isArray(res?.settings?.roles) ? res.settings.roles.map(normalizeRoleClient) : nextRoles.map(normalizeRoleClient);
        sup.roles = roleProfiles.map((r) => ({ ...r }));
        if (typeof syncSuperRoleHighlight === "function") syncSuperRoleHighlight();
        if (roleEditor && roleEditor.mode === "edit") {
          if (roleEditor.index === idx) roleEditor = null;
          else if (roleEditor.index > idx) roleEditor.index -= 1;
        }
        toast("已删除身份卡");
      } catch (err) {
        toast(err.message || "删除失败", "attn");
      } finally {
        roleDeletingIdx = -1;
        renderRoleProfilesSection();
      }
      return;
    }
    if (t.dataset.act === "mem-edit" || t.dataset.act === "mem-cancel") {
      const box = t.closest("[data-path]");
      const mp = box?.dataset?.memPath;
      if (t.dataset.act === "mem-edit" && memLastData?.meta_mode && mp && !memFileCache.has(mp)) {
        const request = panelRead;
        const loaded = await fetchMemoryFile(mp, { request });
        if (!request?.current()) return;
        const ta = box.querySelector(".mem-edit textarea");
        if (ta && loaded) ta.value = loaded.text || "";
      }
      memEditing = t.dataset.act === "mem-edit";
      const formEl = box.querySelector(".mem-edit");
      const viewEl = box.querySelector("[data-view]");
      const toolsEl = box.querySelector(".mem-tools");
      if (formEl) formEl.hidden = !memEditing;
      if (viewEl) viewEl.hidden = memEditing;
      if (toolsEl) toolsEl.hidden = memEditing;
      if (memEditing) formEl?.querySelector("textarea")?.focus();
      else { $("#panel-body")._memSig = ""; loadPanel("memory"); }
      return;
    }
    if (t.dataset.act === "mem-new-note" || t.dataset.act === "mem-cancel-new-note") {
      memCreatingNote = t.dataset.act === "mem-new-note";
      $("#panel-body")._memSig = "";
      if (memLastData) { $("#panel-body").innerHTML = memoryHTML(memLastData, memTab); enhanceSelects($("#panel-body")); }
      if (memCreatingNote) $("#mem-new-note-form input[name=slug]")?.focus();
      return;
    }
    if (t.dataset.act === "mem-del") {
      const p = t.dataset.delPath;
      if (!p || !confirm(`确认删除记忆文件「${p}」？`)) return;
      try {
        await api("/api/super/memory/delete", { body: { path: p } });
        invalidateMemoryCache("memory/" + p, p);
        if (p.startsWith("notes/") && memLastData?.files) {
          const short = p.replace(/^notes\//, "");
          const idxFile = memLastData.files.find((x) => x.name === "notes/index.md");
          const idxPath = idxFile ? canonicalMemPath(idxFile, "file") : "memory/notes/index.md";
          if (memLastData.meta_mode && !memFileCache.has(idxPath)) await fetchMemoryFile(idxPath);
          const idxLoaded = idxFile ? memResolvedFile(idxFile, "file") : null;
          if (idxLoaded?.text && idxLoaded.text.includes(short)) {
            const nextLines = idxLoaded.text.split("\n").filter((l) => !l.includes(short)).join("\n");
            await api("/api/super/memory", { body: { path: "notes/index.md", text: nextLines } });
            invalidateMemoryCache("memory/notes/index.md");
          }
        }
        if (memSelNote === p) memSelNote = "";
        $("#panel-body")._memSig = "";
        toast("已删除");
        loadPanel("memory");
      } catch (err) { toast(err.message, "attn"); }
      return;
    }
    if (t.dataset.act === "skill-new" || t.dataset.act === "skill-cancel-new") {
      memCreatingSkill = t.dataset.act === "skill-new";
      $("#panel-body")._memSig = "";
      if (memLastData) { $("#panel-body").innerHTML = memoryHTML(memLastData, memTab); enhanceSelects($("#panel-body")); }
      if (memCreatingSkill) $("#mem-new-skill-form input[name=slug]")?.focus();
      return;
    }
    if (t.dataset.act === "skill-edit" || t.dataset.act === "skill-cancel-edit") {
      const box = t.closest("[data-skill-slug]");
      const mp = box?.dataset?.memPath;
      if (t.dataset.act === "skill-edit" && memLastData?.meta_mode && mp && !memFileCache.has(mp)) {
        const request = panelRead;
        const loaded = await fetchMemoryFile(mp, { request });
        if (!request?.current()) return;
        const ta = box.querySelector(".mem-skill-edit textarea");
        if (ta && loaded) ta.value = loaded.text || "";
      }
      memEditing = t.dataset.act === "skill-edit";
      const formEl = box?.querySelector(".mem-skill-edit");
      const viewEl = box?.querySelector("[data-view]");
      if (formEl) formEl.hidden = !memEditing;
      if (viewEl) viewEl.hidden = memEditing;
      if (memEditing) formEl?.querySelector("textarea")?.focus();
      else { $("#panel-body")._memSig = ""; loadPanel("memory"); }
      return;
    }
    if (t.dataset.act === "skill-toggle-scope") {
      const slug = t.dataset.slug;
      const curScope = t.dataset.curScope;
      const nextScope = curScope === "shared" ? "router" : "shared";
      const sk = (memLastData?.skills || []).find((x) => x.slug === slug);
      if (!sk) return;
      const tip = nextScope === "shared"
        ? `将「${sk.name || slug}」切换为【全节点共享】？\n切换后，Hub 会自动把它下发同步到所有在线电脑（Mac / Win）供任意会话直接调用。`
        : `将「${sk.name || slug}」切换为【Collie 中枢自用】？\n切换后，仅 Collie 主脑自己加载该技能，并从各电脑全局目录移除托管副本。`;
      if (!confirm(tip)) return;
      try {
        const skPath = canonicalMemPath(sk, "skill");
        if (memLastData?.meta_mode && !memFileCache.has(skPath)) await fetchMemoryFile(skPath);
        const resolvedSk = memResolvedSkill(sk);
        await api("/api/super/skills", { body: { slug, prev_slug: slug, scope: nextScope, prev_scope: curScope, text: resolvedSk.text } });
        invalidateMemoryCache(`skills/${slug}/SKILL.md`, `.agents/skills/${slug}/SKILL.md`);
        $("#panel-body")._memSig = "";
        toast(nextScope === "shared" ? "已切换为全节点共享并下发同步" : "已切换为 Collie 中枢自用");
        loadPanel("memory");
      } catch (err) { toast(err.message, "attn"); }
      return;
    }
    if (t.dataset.act === "skill-del") {
      const slug = t.dataset.slug;
      if (!slug || !confirm(`确认从 Hub 删除技能「${slug}」（并清理已同步到各节点的托管副本）？`)) return;
      try {
        await api("/api/super/skills/delete", { body: { slug } });
        invalidateMemoryCache(`skills/${slug}/SKILL.md`, `.agents/skills/${slug}/SKILL.md`);
        if (memSelSkill === slug) memSelSkill = "";
        $("#panel-body")._memSig = "";
        toast("已删除该 Skill");
        loadPanel("memory");
      } catch (err) { toast(err.message, "attn"); }
      return;
    }
    if (t.dataset.act === "test-notify") {
      const f = $("#settings-form");
      const msgEl = $("#notify-test-msg");
      const webhook = f?.notify_webhook?.value.trim() || "";
      const useLark = !!f?.notify_lark?.checked;
      const level = f?.notify_level?.value || "normal";
      const orig = t.textContent;
      t.disabled = true;
      t.textContent = "发送中…";
      if (msgEl) { msgEl.textContent = "正在向飞书发送测试卡片…"; msgEl.className = "muted"; }
      try {
        const res = await api("/api/super/notify/test", {
          body: { notify_webhook: webhook, notify_lark: useLark, notify_level: level, url: location.origin },
        });
        const okMsg = res.warning ? `测试已部分送达（${res.warning}）` : "✓ 测试通知已送达飞书，通知配置已自动保存";
        if (msgEl) { msgEl.textContent = okMsg; msgEl.className = res.warning ? "attn-txt" : "ok-txt"; }
        toast(res.warning ? okMsg : "测试通知已送达飞书");
      } catch (err) {
        if (msgEl) { msgEl.textContent = "发送失败：" + err.message; msgEl.className = "err-txt"; }
        toast(err.message, "attn");
      } finally {
        t.disabled = false;
        t.textContent = orig;
      }
      return;
    }
    if (t.dataset.act === "dream-now") {
      t.disabled = true; t.textContent = "开始中…";
      try { await api("/api/super/dream", { body: {} }); toast("Collie 去做梦了"); }
      catch (err) { toast(err.message, "attn"); }
      $("#panel-body")._memSig = "";
      loadPanel("memory");
      return;
    }
    if (t.dataset.delTimer) {
      const id = t.dataset.delTimer;
      const cur = timersData.find((x) => x.id === id);
      const label = cur ? (describeSpec(cur.spec) || cur.spec || id) : id;
      if (typeof confirm === "function" && !confirm(`确认删除定时任务「${label}」？`)) return;
      try {
        await api(`/api/super/timers/${encodeURIComponent(id)}/delete`, { method: "POST", body: {} });
        if (timerModalId === id) closeTimerModal(true);
        toast("已删除定时任务");
        $("#panel-body")._timerSig = "";
        loadPanel("timers");
      } catch (err) { toast(err.message, "attn"); }
    } else if (t.dataset.copy) {
      await copy(t.dataset.copy); toast("已复制");
    } else if (t.dataset.presetSource) {
      const src = t.dataset.presetSource, act = t.dataset.presetAction || "candidate";
      const existing = $$(".policy").find((row) => $("[data-f=source]", row)?.value.trim() === src);
      if (existing) {
        const sel = $("[data-f=action]", existing);
        if (sel) { sel.value = act; syncPick(sel); }
        toast(`已更新 ${src} 的处理策略`);
      } else {
        $("#policies")?.insertAdjacentHTML("beforeend", policyRow({ source: src, action: act, allow: [] }));
        enhanceSelects($("#policies"));
      }
    } else if (t.id === "add-policy") {
      $("#policies").insertAdjacentHTML("beforeend", policyRow());
      enhanceSelects($("#policies"));
    } else if (t.hasAttribute("data-del-policy")) {
      t.closest(".policy").remove();
    } else if (t.id === "save-policies") {
      const policies = $$(".policy").map((row) => ({
        source: $("[data-f=source]", row).value.trim(), action: $("[data-f=action]", row).value,
        allow: $("[data-f=allow]", row).value.split(",").map((x) => x.trim()).filter(Boolean),
      })).filter((p) => p.source);
      try { await api("/api/super/settings", { body: { policies } }); toast("过滤规则已保存"); } catch (err) { toast(err.message, "attn"); }
    }
  });


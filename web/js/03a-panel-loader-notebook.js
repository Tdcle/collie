  // ───────────────────────────── panel views (运行健康 / 长期记忆 / 定时任务 / 外部触发 / 设置)
  let evalWindow = store.get("evalWindow", "24h"); // "24h" | "7d" | "all"
  if (!["24h", "7d", "all"].includes(evalWindow)) evalWindow = "24h";
  let evalLastData = null;
  let evalLastIssues = [];
  let evalIssuesExpanded = false;
  let evalOpenIssueKeys = new Set();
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
    if (which === "hooks") return typeof isHooksDirty === "function" && isHooksDirty();
    if (which === "settings" && settingsTab === "collie") return isSettingsEditing();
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
  let memArchiveGroupsOpen = { dreams: false, done: false, docs: false };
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
          method: "GET", redirect: "manual", signal: request?.controller.signal,
          headers,
          credentials: req.hub ? "omit" : "same-origin",
        });
        if (request && !request.current()) return null;
        if (!req.hub) noteBuild(res.headers.get("X-Collie-Web"));
        if (res.status === 304 && cached) {
          memFileErrors.delete(canonicalPath);
          return cached.file;
        }
        let data = {}, jsonOK = false;
        try { data = await res.json(); jsonOK = true; } catch {}
        if (request && !request.current()) return null;
        if (!req.hub) checkHubResponse(res, data, jsonOK);
        if (res.status === 401) {
          if (!req.hub) showLogin();
          throw Object.assign(new Error("请重新登录后查看"), { status: 401 });
        }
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
    const sig = [tab, memArchOpen, memArchiveGroupsOpen.dreams, memArchiveGroupsOpen.done, memArchiveGroupsOpen.docs, memSelNote, memSelSkill, memArchiveFilter, memCacheVersion, JSON.stringify(r), sup.workers.map((w) => w.name + ":" + workerStatus(w)).join()].join("|");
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
      for (const d of dreams) {
        if (openPaths.has(canonicalMemPath(d, "dream"))) want(d, "dream");
      }
      for (const f of files) {
        if ((f.name.startsWith("tasks/done/") || f.name.startsWith("archive/")) && openPaths.has(canonicalMemPath(f, "file"))) want(f, "file");
      }
    }
    if (!toFetch.size) return Promise.resolve();
    const request = panelRead;
    return Promise.all([...toFetch.entries()].map(([p, opts]) => fetchMemoryFile(p, { request, revalidate: opts.forceReval }))).then(() => {
      if (request?.current() && tab === memTab && memLastData === r) renderMemoryDOM(r, memTab);
    });
  }
  function ingestInlinedMemoryFiles(r) {
    if (!r || typeof r !== "object") return false;
    let changed = false;
    const storeInline = (p, row, textVal) => {
      if (!p || typeof textVal !== "string") return;
      const prev = memFileCache.get(p);
      const nextFile = { ...(row && typeof row === "object" ? row : {}), path: p, text: textVal };
      const nextEtag = (row && typeof row === "object" && row.etag) ? row.etag : (prev?.etag || "");
      memFileCache.set(p, { etag: nextEtag, file: nextFile });
      memFileErrors.delete(p);
      changed = true;
    };
    const inlineAll = r.inline === "active" || r.inlined === true || Array.isArray(r.inlined_paths);
    const ingestList = (rows, kind) => {
      if (!Array.isArray(rows)) return;
      for (const row of rows) {
        if (!row || typeof row !== "object") continue;
        const p = canonicalMemPath(row, kind);
        if (!p || typeof row.text !== "string") continue;
        const hasInline = row.text.length > 0 || row.inlined === true || (row.size === 0 && inlineAll);
        if (hasInline) storeInline(p, row, row.text);
      }
    };
    ingestList(r.files, "file");
    ingestList(r.skills, "skill");
    ingestList(r.dreams, "dream");
    const sideMap = (r.inline_files && typeof r.inline_files === "object" && !Array.isArray(r.inline_files))
      ? r.inline_files
      : (r.inlined && typeof r.inlined === "object" && !Array.isArray(r.inlined) ? r.inlined : null);
    if (sideMap) {
      for (const [k, val] of Object.entries(sideMap)) {
        if (typeof val === "string") storeInline(k, { path: k, size: val.length }, val);
        else if (val && typeof val === "object" && typeof val.text === "string") storeInline(val.path || k, val, val.text);
      }
    }
    if (changed) memCacheVersion++;
    return changed;
  }
  let settingsTab = store.get("settingsTab", "collie"); // "collie" | "local"
  let larkLastData = null;
  let larkRefreshing = false;
  function larkWhoText(l) {
    if (!l) return "正在检测 Hub 上的 lark-cli 状态…";
    return l.ready ? `发给 ${l.who || "lark-cli 登录的人"}（以机器人身份）` : `${l.problem}，所以不会发`;
  }
  function renderLarkStatus(l = larkLastData) {
    const el = $("#lark-who");
    if (el && l) el.textContent = larkWhoText(l);
    const btn = $("#lark-refresh-btn");
    if (btn) {
      btn.disabled = Boolean(larkRefreshing);
      btn.textContent = larkRefreshing ? "刷新中…" : "刷新";
    }
  }
  const hooksSig = (r) => JSON.stringify([r?.hook_key || "", r?.policies || []]);
  const settingsSig = (r) => JSON.stringify([r?.router_dir || "", r?.settings || null]);
  function isSettingsEditing() {
    if ((typeof roleEditor !== "undefined" && roleEditor) || (typeof roleDeletingIdx !== "undefined" && roleDeletingIdx >= 0)) return true;
    if (typeof ghPatBusy !== "undefined" && ghPatBusy) return true;
    if (typeof autoUpdateBusy !== "undefined" && autoUpdateBusy) return true;
    if (String($("#gh-pat-input")?.value || "").trim()) return true;
    const sf = $("#settings-form");
    if (sf && typeof sf._cleanSnap === "string" && typeof settingsFormSnapshot === "function" && settingsFormSnapshot(sf) !== sf._cleanSnap) return true;
    return false;
  }
  let timersData = [];
  let timerModalId = "";
  let timerModalState = null; // { id, sched, text, enabled, saving, error }
  let endedTimersOpen = false;
  let autoTimer;

  function memTabBadges(r) {
    if (!r) return {};
    const files = r.files || [];
    const upFront = Number(r.up_front) || 0;
    const notesN = files.filter((f) => f.name.startsWith("notes/") && f.name !== "notes/index.md").length;
    const skillsN = (r.skills || []).length;
    const archN = (r.dreams?.length || 0) + files.filter((f) => f.name.startsWith("tasks/done/") || f.name.startsWith("archive/")).length;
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
      name: "运行健康",
      sub: "记忆健康、调度闭环与底层运行水位",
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
    project: {
      name: "项目仓库",
      sub: "本地分支管理与 GitHub PR / Issue",
      tabs: null,
    },
  };

  $("#panel-tabs").addEventListener("click", (e) => {
    const t = e.target.closest("button")?.dataset.tab;
    const meta = PANEL_META[view];
    if (!t || !meta?.tabs || meta.cur() === t) return;
    switchPanelTab(view, t);
  });

  const panelCache = new Map();
  function hasPanelCache(which = view) {
    if (which === "eval") return panelCache.has("eval:" + evalWindow);
    if (which === "memory") return panelCache.has("memory");
    if (which === "timers") return panelCache.has("timers");
    if (which === "hooks") return panelCache.has("hooks");
    if (which === "settings") return settingsTab === "local" || panelCache.has("settings");
    if (which === "project") {
      if (!projectViewId) return false;
      if (panelCache.has("project:" + projectViewId)) return true;
      if (typeof projRepoCache !== "undefined") {
        const st = projRepoCache.get(projectViewId);
        return Boolean(st && (st.git || st._loadedOnce));
      }
    }
    return false;
  }
  function renderSettingsCollie(r, req = null) {
    const body = $("#panel-body");
    if (!body || !r) return;
    body._settingsSig = settingsSig(r);
    body.innerHTML = settingsHTML(r);
    enhanceSelects(body);
    if (typeof ghPatState !== "undefined" && ghPatState) renderGithubPatCard?.();
    if (typeof autoUpdateState !== "undefined" && autoUpdateState) renderAutoUpdateCard?.();
    if (typeof cliUpdateState !== "undefined" && cliUpdateState) renderCLIUpdatesSummary?.();
    if (larkLastData) renderLarkStatus(larkLastData);
    if (pendingSettingsFocus === "github") {
      pendingSettingsFocus = "";
      setTimeout(() => { if (!req || req.current()) focusGithubPatCard?.(); }, 30);
    } else if (pendingSettingsFocus === "update") {
      pendingSettingsFocus = "";
      setTimeout(() => { if (!req || req.current()) focusAutoUpdateCard?.(); }, 30);
    }
  }
  function switchPanelTab(which, nextTab) {
    const meta = PANEL_META[which];
    if (!meta?.tabs) return;
    if (meta.cur() !== nextTab) meta.set(nextTab);
    const body = $("#panel-body");
    const memData = which === "memory" ? (panelCache.get("memory") || memLastData) : memLastData;
    renderPanelTabs(which, memData);
    if (!body || view !== which) return;
    if (which === "memory") {
      const cached = panelCache.get("memory") || memLastData;
      if (cached) {
        const req = beginPanelRead("memory");
        req.loading = false;
        body._memSig = "";
        body._loadedPanel = JSON.stringify(["memory", req.window, req.tab, req.route]);
        renderMemoryDOM(cached, memTab);
        hydrateMemoryTab(cached, memTab, { revalidate: false });
        return;
      }
      loadPanel("memory");
      return;
    }
    if (which === "settings") {
      const req = beginPanelRead("settings");
      const scope = JSON.stringify(["settings", req.window, req.tab, req.route]);
      if (settingsTab === "local") {
        req.loading = false;
        body._settingsSig = "";
        body.innerHTML = prefsHTML();
        body._loadedPanel = scope;
        if (localHostPromise) {
          localHostPromise.then(() => {
            if (req.current() && settingsTab === "local") body.innerHTML = prefsHTML();
          });
        }
        return;
      }
      const cached = panelCache.get("settings");
      if (cached) {
        req.loading = false;
        renderSettingsCollie(cached, req);
        body._loadedPanel = scope;
        if (typeof ghPatState === "undefined" || !ghPatState) loadGithubPatStatus?.(req);
        if (typeof autoUpdateState === "undefined" || !autoUpdateState) loadAutoUpdateStatus?.(req);
        if (typeof cliUpdateState === "undefined" || !cliUpdateState) loadCLIUpdatesStatus?.(req);
        if (!larkLastData) {
          api("/api/super/lark", { signal: req.controller.signal }).then((l) => {
            if (!req.current()) return;
            larkLastData = l;
            renderLarkStatus(l);
          }).catch(() => {});
        }
        return;
      }
      loadPanel("settings");
      return;
    }
    openPanel(which);
  }

  function openPanel(which = view) {
    const meta = PANEL_META[which];
    if (!meta) return;
    memEditing = false;
    memCreatingNote = false;
    memCreatingSkill = false;
    memArchiveGroupsOpen = { dreams: false, done: false, docs: false };
    if (which === "eval") {
      evalIssuesExpanded = false;
      evalOpenIssueKeys.clear();
    }
    const panelEl = $("#v-panel");
    if (panelEl) panelEl.dataset.panelView = which;
    const body = $("#panel-body");
    body._loadedPanel = "";
    body._memSig = "";
    body._evalSig = "";
    body._timerSig = "";
    body._hooksSig = "";
    body._settingsSig = "";
    $("#panel-name").textContent = meta.name;
    $("#panel-sub").textContent = meta.sub;
    renderPanelTabs(which, which === "memory" ? (panelCache.get("memory") || memLastData) : memLastData);
    clearInterval(autoTimer);
    loadPanel(which);
    const interval = { eval: 15000, memory: 5000, timers: 8000 }[which];
    if (interval) autoTimer = setInterval(() => {
      if (!panelRead?.loading && !panelEditing(which)) loadPanel(which);
    }, interval);
  }

  $("#panel-body")?.addEventListener("click", ev => {
    if (ev.target.closest("[data-panel-retry]")) loadPanel();
  });
  async function loadPanel(which = view) {
    const body = $("#panel-body");
    if (!body || view !== which) return;
    const req = beginPanelRead(which);
    const scope = JSON.stringify([which, req.window, req.tab, req.route]);
    let paintedFromCache = body._loadedPanel === scope;
    if (!paintedFromCache) {
      if (which === "eval" && panelCache.has("eval:" + req.window)) {
        const cached = panelCache.get("eval:" + req.window);
        evalLastData = cached;
        body._evalSig = "";
        renderEvalDOM(cached, req.window);
        paintedFromCache = true;
      } else if (which === "memory" && panelCache.has("memory")) {
        const cached = panelCache.get("memory");
        memLastData = cached;
        renderPanelTabs("memory", cached);
        renderMemoryDOM(cached, memTab);
        hydrateMemoryTab(cached, memTab, { revalidate: false });
        paintedFromCache = true;
      } else if (which === "timers" && panelCache.has("timers")) {
        const cached = panelCache.get("timers");
        const ts = cached.timers || [];
        timersData = ts;
        if (!isTimerModalOpen()) {
          body._timerSig = timersSig(ts);
          body.innerHTML = timersHTML(ts);
          enhanceSelects(body);
          paintedFromCache = true;
        }
      } else if (which === "hooks" && panelCache.has("hooks")) {
        const cached = panelCache.get("hooks");
        body._hooksSig = hooksSig(cached);
        body.innerHTML = hooksHTML(cached);
        enhanceSelects(body);
        const pol = $("#policies");
        if (pol && typeof hooksPoliciesSnapshot === "function") pol._cleanSnap = hooksPoliciesSnapshot(pol);
        paintedFromCache = true;
      } else if (which === "settings" && settingsTab === "local") {
        body._settingsSig = "";
        body.innerHTML = prefsHTML();
        paintedFromCache = true;
      } else if (which === "settings" && settingsTab === "collie" && panelCache.has("settings")) {
        renderSettingsCollie(panelCache.get("settings"), req);
        paintedFromCache = true;
      } else if (which === "project" && hasPanelCache("project")) {
        renderProjectRepoDOM(projectViewId);
        paintedFromCache = true;
      }
      if (paintedFromCache) body._loadedPanel = scope;
      else body.innerHTML = readStateHTML("loading");
    }
    const read = (path) => api(path, { signal: req.controller.signal });
    const canRender = () => req.current() && !panelEditing(which);
    try {
      if (which === "eval") {
        const reqWin = req.window;
        const r = await read(`/api/super/eval?window=${encodeURIComponent(reqWin)}`);
        if (!canRender()) return;
        panelCache.set("eval:" + reqWin, r);
        evalLastData = r;
        renderEvalDOM(r, reqWin);
      } else if (which === "memory") {
        const r = await read("/api/super/memory?meta=1&inline=active");
        if (!canRender()) return;
        panelCache.set("memory", r);
        memLastData = r;
        ingestInlinedMemoryFiles(r);
        renderPanelTabs("memory", r);
        renderMemoryDOM(r, memTab);
        hydrateMemoryTab(r, memTab, { revalidate: false });
      } else if (which === "timers") {
        const r = await read("/api/super/timers");
        if (!canRender()) return;
        panelCache.set("timers", r);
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
        if (!req.current()) return;
        panelCache.set("hooks", r);
        panelCache.set("settings", r);
        if (isHooksDirty()) return;
        const sig = hooksSig(r);
        if (body._loadedPanel !== scope || sig !== body._hooksSig) {
          body._hooksSig = sig;
          body.innerHTML = hooksHTML(r);
          enhanceSelects(body);
          const pol = $("#policies");
          if (pol && typeof hooksPoliciesSnapshot === "function") pol._cleanSnap = hooksPoliciesSnapshot(pol);
        }
      } else if (which === "project") {
        await loadProjectRepoPanel(projectViewId, req);
        if (!canRender()) return;
      } else if (which === "settings") {
        if (settingsTab === "local") {
          if (localHostPromise) await localHostPromise;
          if (!canRender()) return;
          body.innerHTML = prefsHTML();
        } else {
          const settingsP = read("/api/super/settings");
          loadGithubPatStatus(req);
          loadAutoUpdateStatus(req);
          loadCLIUpdatesStatus?.(req);
          read("/api/super/lark").then((l) => {
            if (!req.current()) return;
            larkLastData = l;
            renderLarkStatus(l);
          }).catch(() => {});
          const r = await settingsP;
          if (!req.current()) return;
          panelCache.set("settings", r);
          panelCache.set("hooks", r);
          const sig = settingsSig(r);
          if (!panelEditing("settings") && (body._loadedPanel !== scope || sig !== body._settingsSig)) {
            renderSettingsCollie(r, req);
          } else if (pendingSettingsFocus === "github") {
            pendingSettingsFocus = "";
            setTimeout(() => { if (req.current()) focusGithubPatCard?.(); }, 30);
          } else if (pendingSettingsFocus === "update") {
            pendingSettingsFocus = "";
            setTimeout(() => { if (req.current()) focusAutoUpdateCard?.(); }, 30);
          }
        }
      }
      if (canRender()) {
        body._loadedPanel = scope;
        body.querySelector?.("[data-read-state=stale]")?.remove?.();
      }
    } catch (err) {
      if (!canRender()) return;
      body._memSig = body._evalSig = body._timerSig = body._hooksSig = body._settingsSig = "";
      if (body._loadedPanel === scope) {
        if (!body.querySelector?.("[data-panel-retry]")) body.insertAdjacentHTML("afterbegin", readStateHTML("stale", "刷新失败，显示上次内容", "panel-retry"));
      } else body.innerHTML = readStateHTML("error", err.message, "panel-retry");
    } finally {
      if (req.current()) req.loading = false;
    }
  }

  // ───────────────────────────── notebook (主对话左上角轻量小本本浮卡)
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

  const NB_CACHE_KEY = "notebook.cache.v1";
  const NB_CACHE_TTL_MS = 24 * 60 * 60 * 1000;
  const NB_CACHE_MAX_ITEMS = 20;
  const NB_PREWARM_COOLDOWN_MS = 10000;
  let nbPrewarmTimer = 0;
  let nbPrewarmIdleId = 0;
  let nbPrewarmScheduled = false;
  let nbLastAttemptAt = 0;
  let nbLastFetchedAt = 0;
  let nbSuperSig = null;
  let nbChangeRefreshTimer = 0;
  let nbCtxOpen = false;
  let nbCtxItem = null;
  let nbCtxRow = null;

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
  const NB_ICO_OPEN = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M3 9h18M10 16l4-4M10.5 12H14v3.5"/></svg>`;
  const NB_ICO_FOLDER = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6.5A2 2 0 0 1 5 4.5h4.2a2 2 0 0 1 1.56.75l1.18 1.5H19a2 2 0 0 1 2 2v8.75a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>`;
  const NB_ICO_COPY = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>`;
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
  function isDefaultNotebookView() {
    return nbMachine === "__all" && !String(nbQuery || "").trim() && !nbTodayOffset && !nbOlderOffset;
  }
  function readNotebookCache() {
    const raw = store.get(NB_CACHE_KEY, null);
    if (!raw || typeof raw !== "object" || raw.v !== 1 || typeof raw.saved_at !== "number") return null;
    if (Date.now() - raw.saved_at > NB_CACHE_TTL_MS) return null;
    const act = raw.active;
    if (!act || !Array.isArray(act.tasks) || !Array.isArray(act.workers) || !Array.isArray(act.pending)) return null;
    if (!Array.isArray(raw.today_deliverables) || !Array.isArray(raw.older_deliverables)) return null;
    return raw;
  }
  function writeNotebookCache() {
    store.set(NB_CACHE_KEY, {
      v: 1,
      saved_at: Date.now(),
      date: nbDate,
      active: {
        tasks: (nbActive.tasks || []).slice(0, NB_CACHE_MAX_ITEMS),
        workers: (nbActive.workers || []).slice(0, NB_CACHE_MAX_ITEMS),
        pending: (nbActive.pending || []).slice(0, NB_CACHE_MAX_ITEMS),
      },
      today_deliverables: (nbToday || []).slice(0, NB_CACHE_MAX_ITEMS),
      older_deliverables: (nbOlder || []).slice(0, NB_CACHE_MAX_ITEMS),
      older_total: nbOlderTotal,
      today_total: nbTodayTotal,
      older_matches: nbOlderMatches,
    });
  }
  function hydrateNotebookFromCache() {
    if (nbLoaded || !isDefaultNotebookView()) return false;
    const cached = readNotebookCache();
    if (!cached) return false;
    applyNotebookResponse(cached, { persistDefault: false });
    nbError = "";
    return true;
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
      const archBtn = nbTaskRelPath(t.path)
        ? `<button type="button" class="nb-task-archive" data-nb-task-archive="${esc(t.path || "")}" data-nb-task-title="${esc(t.title || nbFileName(t.path))}" title="归档关闭任务" aria-label="归档关闭任务">${NB_ICO_ARCHIVE}</button>`
        : "";
      const stepsHTML = steps.length
        ? `<div class="nb-steps">${steps.map((s) => {
            const st = s.status === "done" ? "done" : s.status === "active" ? "active" : "todo";
            const ico = st === "done" ? "✓" : st === "active" ? "●" : "○";
            return `<div class="nb-step is-${st}"><span class="nb-step-ico" aria-hidden="true">${ico}</span><span class="nb-step-txt">${esc(s.text || "")}</span></div>`;
          }).join("")}</div>`
        : (t.summary ? `<div class="nb-item-sub">${esc(t.summary)}</div>` : "");
      parts.push(`<div class="nb-card-item nb-task-item is-clickable" role="button" tabindex="0" data-nb-task-path="${esc(t.path || "")}" data-nb-task-title="${esc(t.title || "")}" title="预览任务记忆">
        <div class="nb-item-top">
          <span class="nb-item-title">${esc(t.title || nbFileName(t.path))}</span>
          ${prog}
          ${archBtn}
        </div>
        ${stepsHTML}
      </div>`);
    }
    return `<div class="nb-active-list">${parts.join("")}</div>`;
  }
  const NB_ICO_ARCHIVE = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="4" rx="1"/><path d="M5 8v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8"/><path d="M10 12h4"/></svg>`;
  function nbTaskRelPath(rawPath) {
    const clean = String(rawPath || "").replace(/\\/g, "/").replace(/^\/+/, "");
    const rel = clean.startsWith("memory/") ? clean.slice(7) : clean;
    const m = /^tasks\/([^/]+\.md)$/.exec(rel);
    if (!m) return null;
    return { rel, fileName: m[1], doneRel: "tasks/done/" + m[1], fetchPath: "memory/" + rel };
  }
  async function archiveNotebookTask(rawPath, taskTitle, btnEl = null) {
    const info = nbTaskRelPath(rawPath);
    if (!info) {
      toast("该任务路径不支持归档", "attn");
      return false;
    }
    const label = taskTitle || info.fileName;
    if (typeof confirm === "function" && !confirm(`归档关闭任务「${label}」？\n\n任务文件将移入 memory/tasks/done/ 并从「进行中」移除。`)) {
      return false;
    }
    if (btnEl) btnEl.disabled = true;
    try {
      const file = await fetchMemoryFile(info.fetchPath, { revalidate: true });
      if (!file) throw new Error(memFileErrors.get(info.fetchPath) || "读取原任务文件失败");
      await api("/api/super/memory", { body: { path: info.doneRel, text: String(file.text || "") } });
      await api("/api/super/memory/delete", { body: { path: info.rel } });
      invalidateMemoryCache(info.fetchPath, "memory/" + info.doneRel);
      nbActive = {
        ...nbActive,
        tasks: (nbActive.tasks || []).filter((t) => nbTaskRelPath(t.path)?.rel !== info.rel),
      };
      syncNotebookBadge();
      if (nbOpen) renderNotebookPop();
      toast(`已归档关闭任务「${label}」`);
      loadNotebook().catch(() => {});
      return true;
    } catch (err) {
      toast(err?.message || "归档任务失败", "attn");
      return false;
    } finally {
      if (btnEl) btnEl.disabled = false;
    }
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
      const isLocal = isLocalMachine(mId);
      const blocked = isLocal && isBlockedLocalExec(d.path);
      const actsHTML = isLocal
        ? `${canPrev ? `<button type="button" class="nb-act-btn" data-nb-preview="${esc(d.path)}" data-nb-machine="${esc(mId)}" title="预览" aria-label="预览">${NB_ICO_EYE}</button>` : ""}
          ${!blocked ? `<button type="button" class="nb-act-btn is-local-pri" data-nb-local-open="${esc(d.path)}" data-nb-machine="${esc(mId)}" title="用默认应用打开" aria-label="用默认应用打开">${NB_ICO_OPEN}</button>` : ""}
          <button type="button" class="nb-act-btn" data-nb-local-reveal="${esc(d.path)}" data-nb-machine="${esc(mId)}" title="在文件夹中显示" aria-label="在文件夹中显示">${NB_ICO_FOLDER}</button>`
        : `${canPrev ? `<button type="button" class="nb-act-btn" data-nb-preview="${esc(d.path)}" data-nb-machine="${esc(mId)}" title="预览" aria-label="预览">${NB_ICO_EYE}</button>` : ""}
          <button type="button" class="nb-act-btn" data-nb-dl="${esc(d.path)}" data-nb-machine="${esc(mId)}" title="下载" aria-label="下载">${NB_ICO_DL}</button>`;
      return `<div class="nb-deliv-row" data-nb-file-path="${esc(d.path)}" data-nb-file-machine="${esc(mId)}" data-nb-file-name="${esc(fname)}" title="${esc(mLabel + " · " + spath)}">
        <span class="nb-deliv-main">
          <span class="nb-deliv-name">${esc(fname)}</span>
          <span class="nb-deliv-meta">
            <span class="nb-tag">${esc(mLabel)}</span>
            ${srcLabel ? `<span class="nb-tag nb-tag-src">${esc(srcLabel)}</span>` : ""}
          </span>
        </span>
        <span class="nb-acts">
          ${actsHTML}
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
    const syncPart = nbLoaded && nbLoading ? `<span class="nb-sync-dot" aria-label="同步中" title="正在后台同步"></span>` : "";
    const status = nbError ? readStateHTML(nbLoaded ? "stale" : "error", nbError, "nb-retry")
      : (!nbLoaded && nbLoading) ? readStateHTML("loading")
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
      <div class="nb-head-title"><span>小本本</span>${datePart}${syncPart}</div>
      <button type="button" class="icon-btn nb-close" id="nb-close" title="关闭" aria-label="关闭">${NB_ICO_X}</button>
    </header>
    <div class="nb-body">${status}${bodyInner}</div>`;
  }
  function positionNotebookPop() {
    const btn = $("#notebook-btn"), pop = $("#notebook-pop");
    if (!btn || !pop || pop.hidden) return;
    const r = btn.getBoundingClientRect();
    const left = Math.max(10, Math.min(r.left, innerWidth - pop.offsetWidth - 10));
    const top = Math.max(8, Math.min(r.bottom + 8, innerHeight - 16));
    pop.style.left = `${left}px`;
    pop.style.top = `${top}px`;
    pop.style.maxHeight = `${Math.max(0, innerHeight - top - 14)}px`;
  }
  function renderNotebookPop({ keepSearchFocus = false } = {}) {
    const pop = $("#notebook-pop");
    if (!pop || !nbOpen) return;
    const nextHtml = notebookPopHTML();
    const contentSig = nextHtml.replace(/<span class="nb-sync-dot"[^>]*><\/span>/g, "");
    if (pop._nbRenderedHtml === nextHtml) {
      positionNotebookPop();
      return;
    }
    if (typeof Node !== "undefined" && pop instanceof Node && pop._nbContentSig === contentSig) {
      const headTitle = pop.querySelector?.(".nb-head-title");
      const curDot = headTitle?.querySelector?.(".nb-sync-dot");
      const wantSync = nbLoaded && nbLoading;
      if (headTitle) {
        if (wantSync && !curDot) {
          headTitle.insertAdjacentHTML("beforeend", `<span class="nb-sync-dot" aria-label="同步中" title="正在后台同步"></span>`);
        } else if (!wantSync && curDot) {
          curDot.remove();
        }
      }
      pop._nbRenderedHtml = nextHtml;
      positionNotebookPop();
      return;
    }
    const search = keepSearchFocus && document.activeElement?.id === "nb-search" ? document.activeElement : null;
    const pos = search?.selectionStart;
    const prevTop = pop.querySelector?.(".nb-body")?.scrollTop || 0;
    const hadFocus = pop.contains?.(document.activeElement);
    const prevCtx = nbCtxOpen && nbCtxItem ? { path: nbCtxItem.path, machine: nbCtxItem.machine } : null;
    pop.innerHTML = nextHtml;
    pop._nbRenderedHtml = nextHtml;
    pop._nbContentSig = contentSig;
    if (prevCtx) {
      const stillPresent = [...nbToday, ...nbOlder].some((d) => String(d.path || "") === prevCtx.path && String(d.machine || "").trim() === prevCtx.machine);
      if (!stillPresent || (typeof Node !== "undefined" && nbCtxRow instanceof Node && !nbCtxRow.isConnected)) {
        closeNotebookCtxMenu();
      }
    }
    if (hadFocus && !search) $("#nb-close")?.focus?.({ preventScroll: true });
    if (search) {
      const next = $("#nb-search");
      next?.focus({ preventScroll: true });
      if (pos != null) next?.setSelectionRange?.(pos, pos);
    }
    if (prevTop > 0) {
      const body = pop.querySelector?.(".nb-body");
      if (body) body.scrollTop = prevTop;
    }
    positionNotebookPop();
  }
  function applyNotebookResponse(r, { persistDefault = false } = {}) {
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
    if (persistDefault) writeNotebookCache();
  }
  function loadNotebook({ keepSearchFocus = false, silent = false } = {}) {
    const url = notebookURL();
    if (nbRequest?.url === url) return nbRequest.promise;
    const isDefault = url === "/api/super/notebook";
    if (isDefault) nbLastAttemptAt = Date.now();
    nbRequest?.controller.abort();
    const req = nbRequest = { url, controller: new AbortController() };
    nbLoading = true;
    if (!silent || !nbLoaded) nbError = "";
    if (nbOpen) renderNotebookPop({ keepSearchFocus: true });
    req.promise = api(url, { signal: req.controller.signal }).then((data) => {
      if (nbRequest === req && url === notebookURL()) {
        if (isDefault) nbLastFetchedAt = Date.now();
        applyNotebookResponse(data, { persistDefault: isDefault });
      }
    }).catch(() => {
      if (nbRequest !== req || url !== notebookURL()) return;
      if (silent && nbLoaded && !nbOpen) return;
      nbError = nbLoaded ? "刷新失败，部分内容可能已过期" : "小本本加载失败";
    }).finally(() => {
      if (nbRequest !== req) return;
      nbRequest = null;
      nbLoading = false;
      if (nbOpen && url === notebookURL()) renderNotebookPop({ keepSearchFocus });
    });
    return req.promise;
  }
  function cancelNotebookPrewarm() {
    if (nbPrewarmTimer) { clearTimeout(nbPrewarmTimer); nbPrewarmTimer = 0; }
    if (nbPrewarmIdleId && typeof cancelIdleCallback === "function") {
      try { cancelIdleCallback(nbPrewarmIdleId); } catch {}
    }
    nbPrewarmIdleId = 0;
    nbPrewarmScheduled = false;
  }
  function scheduleNotebookPrewarm(delayMs = 600, { force = false } = {}) {
    if (nbPrewarmScheduled) return;
    if (typeof isLoginVisible === "function" && isLoginVisible()) return;
    if (document.hidden || !isDefaultNotebookView()) return;
    if (!force && (nbRequest || (nbLastAttemptAt > 0 && Date.now() - nbLastAttemptAt < NB_PREWARM_COOLDOWN_MS))) return;
    nbPrewarmScheduled = true;
    const run = () => {
      nbPrewarmScheduled = false;
      nbPrewarmTimer = 0;
      nbPrewarmIdleId = 0;
      if ((typeof isLoginVisible === "function" && isLoginVisible()) || document.hidden || nbOpen || !isDefaultNotebookView()) return;
      if (!force && (nbRequest || (nbLastAttemptAt > 0 && Date.now() - nbLastAttemptAt < NB_PREWARM_COOLDOWN_MS))) return;
      loadNotebook({ silent: true }).catch(() => {});
    };
    nbPrewarmTimer = setTimeout(() => {
      nbPrewarmTimer = 0;
      if (typeof requestIdleCallback === "function") {
        nbPrewarmIdleId = requestIdleCallback(run, { timeout: 2500 });
      } else {
        run();
      }
    }, delayMs);
  }
  function prefetchNotebook({ idle = false, force = false } = {}) {
    hydrateNotebookFromCache();
    if (!isDefaultNotebookView()) return;
    if (nbOpen && !force) return;
    if (!force && (nbRequest || (nbLastAttemptAt > 0 && Date.now() - nbLastAttemptAt < NB_PREWARM_COOLDOWN_MS))) return;
    if (idle) {
      scheduleNotebookPrewarm(600, { force });
      return;
    }
    loadNotebook({ silent: true }).catch(() => {});
  }
  function superNotebookSignal(s) {
    const entries = Array.isArray(s?.entries) ? s.entries : [];
    let formalCount = 0;
    let lastFormal = "";
    for (const e of entries) {
      if (!e || e.role !== "collie" || e.interim) continue;
      formalCount++;
      lastFormal = `${e.id || ""}:${e.at || ""}:${String(e.text || "").length}`;
    }
    const workers = (Array.isArray(s?.workers) ? s.workers : [])
      .filter(Boolean)
      .map((w) => `${w.name || ""}:${w.status || ""}:${w.ended ? 1 : 0}:${w.stopped ? 1 : 0}:${w.report_at || ""}:${Array.isArray(w.artifacts) ? w.artifacts.length : 0}:${w.last_error || ""}`)
      .sort()
      .join(",");
    const pending = (Array.isArray(s?.pending) ? s.pending : [])
      .filter(Boolean)
      .map((p) => `${p.id || ""}:${p.check ? 1 : 0}`)
      .sort()
      .join(",");
    return `${formalCount}|${lastFormal}|${workers}|${pending}`;
  }
  function onSuperNotebookSync(next) {
    const sig = superNotebookSignal(next);
    if (nbSuperSig === null) {
      nbSuperSig = sig;
      return;
    }
    if (sig === nbSuperSig) return;
    nbSuperSig = sig;
    if (typeof isLoginVisible === "function" && isLoginVisible()) return;
    if (document.hidden) return;
    if (nbChangeRefreshTimer) clearTimeout(nbChangeRefreshTimer);
    nbChangeRefreshTimer = setTimeout(() => {
      nbChangeRefreshTimer = 0;
      if ((typeof isLoginVisible === "function" && isLoginVisible()) || document.hidden) return;
      if (nbOpen) loadNotebook({ silent: true, keepSearchFocus: true }).catch(() => {});
      else if (isDefaultNotebookView()) loadNotebook({ silent: true }).catch(() => {});
    }, 350);
  }
  function notebookCtxMenuHTML(item) {
    const isLocal = isLocalMachine(item.machine);
    const canPrev = nbCanPreview(item.path);
    const items = [];
    if (isLocal) {
      items.push(`<button type="button" class="nb-ctx-item is-pri" role="menuitem" data-nb-ctx="reveal">${NB_ICO_FOLDER}<span>打开所在文件夹</span></button>`);
    }
    if (canPrev) {
      items.push(`<button type="button" class="nb-ctx-item" role="menuitem" data-nb-ctx="preview">${NB_ICO_EYE}<span>打开 / 预览</span></button>`);
    }
    items.push(`<button type="button" class="nb-ctx-item" role="menuitem" data-nb-ctx="download">${NB_ICO_DL}<span>下载</span></button>`);
    items.push(`<hr class="nb-ctx-sep">`);
    items.push(`<button type="button" class="nb-ctx-item" role="menuitem" data-nb-ctx="copy-path">${NB_ICO_COPY}<span>复制路径</span></button>`);
    return items.join("");
  }
  function positionNotebookCtxMenu(x, y) {
    const menu = $("#nb-ctx-menu");
    if (!menu || menu.hidden) return;
    const vw = typeof innerWidth === "number" ? innerWidth : 1280;
    const vh = typeof innerHeight === "number" ? innerHeight : 800;
    const mw = menu.offsetWidth || 184;
    const mh = menu.offsetHeight || 148;
    const left = Math.max(8, Math.min(Number(x) || 0, vw - mw - 8));
    const top = Math.max(8, Math.min(Number(y) || 0, vh - mh - 8));
    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;
  }
  function closeNotebookCtxMenu() {
    if (!nbCtxOpen) return;
    nbCtxOpen = false;
    nbCtxItem = null;
    nbCtxRow?.classList?.remove("is-ctx-open");
    nbCtxRow = null;
    const menu = $("#nb-ctx-menu");
    if (menu) menu.hidden = true;
  }
  function openNotebookCtxMenu(item, x, y, rowEl) {
    const menu = $("#nb-ctx-menu");
    if (!menu || !item?.path) return;
    closeNotebookCtxMenu();
    nbCtxItem = item;
    nbCtxRow = rowEl || null;
    nbCtxRow?.classList?.add("is-ctx-open");
    menu.innerHTML = notebookCtxMenuHTML(item);
    menu.hidden = false;
    nbCtxOpen = true;
    positionNotebookCtxMenu(x, y);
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
      cancelNotebookPrewarm();
      const cmdkDlg = $("#cmdk");
      if (cmdkDlg?.open) { try { cmdkDlg.close(); } catch {} }
      const rp = $("#router-pop");
      if (rp && !rp.hidden) toggleRouterPop(false);
      if (typeof toggleQuotaPop === "function") toggleQuotaPop(false);
      toggleCrewPop?.(false, { restore: false });
      hydrateNotebookFromCache();
      renderNotebookPop();
      $("#nb-close")?.focus?.({ preventScroll: true });
      loadNotebook();
    } else {
      closeNotebookCtxMenu();
      clearTimeout(nbSearchTimer);
      restoreFocus(pop._return || btn);
      pop._return = null;
      recheckPendingBuild?.();
    }
  }
  registerAutoReloadBlocker(() => {
    if (nbOpen) return "notebook-open";
    if (String(nbQuery || "").trim()) return "notebook-search";
    return "";
  });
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
    const nbArchBtn = e.target.closest("[data-nb-task-archive]");
    if (nbArchBtn) {
      e.preventDefault();
      e.stopPropagation();
      await archiveNotebookTask(nbArchBtn.dataset.nbTaskArchive, nbArchBtn.dataset.nbTaskTitle || "", nbArchBtn);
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
    const nbLocalOpenBtn = e.target.closest("[data-nb-local-open]");
    if (nbLocalOpenBtn) {
      e.preventDefault();
      e.stopPropagation();
      openLocalFile(nbLocalOpenBtn.dataset.nbLocalOpen, "open", nbLocalOpenBtn);
      return;
    }
    const nbLocalRevealBtn = e.target.closest("[data-nb-local-reveal]");
    if (nbLocalRevealBtn) {
      e.preventDefault();
      e.stopPropagation();
      openLocalFile(nbLocalRevealBtn.dataset.nbLocalReveal, "reveal", nbLocalRevealBtn);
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
  $("#notebook-pop")?.addEventListener("contextmenu", (e) => {
    const row = e.target.closest?.(".nb-deliv-row[data-nb-file-path]");
    if (!row) {
      closeNotebookCtxMenu();
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    openNotebookCtxMenu({
      path: row.dataset.nbFilePath,
      machine: row.dataset.nbFileMachine || "",
      name: row.dataset.nbFileName || "",
    }, e.clientX, e.clientY, row);
  });
  $("#nb-ctx-menu")?.addEventListener("click", async (e) => {
    const btn = e.target.closest?.("[data-nb-ctx]");
    if (!btn || !nbCtxItem) return;
    e.preventDefault();
    e.stopPropagation();
    const act = btn.dataset.nbCtx;
    const item = nbCtxItem;
    closeNotebookCtxMenu();
    if (act === "reveal") {
      await openLocalFile(item.path, "reveal");
    } else if (act === "preview") {
      toggleNotebookPop(false);
      openDeliverable(item.path, item.machine, null, false);
    } else if (act === "download") {
      if (artifactUI?.downloadArtifact) {
        artifactUI.downloadArtifact(item.path, item.machine);
      }
    } else if (act === "copy-path") {
      const ok = await copyText(item.path);
      toast(ok ? "已复制路径" : "复制失败", ok ? "" : "attn");
    }
  });
  document.addEventListener("click", (e) => {
    const menu = $("#nb-ctx-menu");
    const inMenu = menu && (e.composedPath?.().includes(menu) || e.target.closest?.("#nb-ctx-menu"));
    if (nbCtxOpen && !inMenu) closeNotebookCtxMenu();
    if (!nbOpen) return;
    // Retry and filters can replace the clicked button before this event bubbles.
    if (inMenu || e.composedPath?.().includes($("#notebook-pop")) || e.target.closest?.("#notebook-pop") || e.target.closest?.("#notebook-btn")) return;
    toggleNotebookPop(false);
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      if (nbCtxOpen) {
        e.preventDefault();
        closeNotebookCtxMenu();
        return;
      }
      if (nbOpen) {
        e.preventDefault();
        toggleNotebookPop(false);
      }
    }
  });
  document.addEventListener("scroll", () => { if (nbCtxOpen) closeNotebookCtxMenu(); }, true);
  $("#notebook-pop")?.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" && e.key !== " ") return;
    if (e.target.closest?.("button, input, a")) return;
    const card = e.target.closest?.("[data-nb-task-path]");
    if (!card) return;
    e.preventDefault();
    openMemoryTaskPreview(card.dataset.nbTaskPath, card.dataset.nbTaskTitle || "");
  });
  window.addEventListener("resize", positionNotebookPop);
  window.addEventListener("resize", closeNotebookCtxMenu);
  window.addEventListener("blur", closeNotebookCtxMenu);
  document.addEventListener("collie:localhost", () => {
    if (nbOpen) renderNotebookPop({ keepSearchFocus: true });
  });


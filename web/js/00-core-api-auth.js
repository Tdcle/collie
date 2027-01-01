
  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => [...el.querySelectorAll(s)];
  const store = {
    get(k, d) { try { const v = localStorage.getItem("collie." + k); return v == null ? d : JSON.parse(v); } catch { return d; } },
    set(k, v) { try { localStorage.setItem("collie." + k, JSON.stringify(v)); } catch {} },
  };
  const narrow = () => matchMedia("(max-width: 760px)").matches;
  const ENGINE_KINDS = new Map([["codex", "Codex"], ["agy", "Antigravity"]]);
  const engineKey = (kind) => kind === "antigravity" ? "agy" : String(kind || "").trim();
  const engineLabel = (kind) => ENGINE_KINDS.get(engineKey(kind)) || String(kind || "未知引擎");
  const AGENT_LABEL = { __proto__: null, claude: "Claude Code", ...Object.fromEntries(ENGINE_KINDS) };
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const unesc = (s) => String(s ?? "").replace(/&(amp|lt|gt|quot|#39);/g, (_, k) => ({ amp: "&", lt: "<", gt: ">", quot: '"', "#39": "'" }[k] || _));
  const cleanPath = (p) => String(p || "").replace(/^\\\\\?\\UNC\\/i, "\\\\").replace(/^\\\\\?\\/, "");
  const tilde = (p, home) => {
    const s = cleanPath(p);
    if (!s) return "";
    const h = cleanPath(home);
    if (h && s.length >= h.length && s.slice(0, h.length).replace(/\//g, "\\").toLowerCase() === h.replace(/\//g, "\\").toLowerCase() && (!s[h.length] || s[h.length] === "/" || s[h.length] === "\\")) {
      return "~" + s.slice(h.length);
    }
    return s.replace(/^\/Users\/[^/]+|^\/home\/[^/]+|^\/root(?=$|\/)|^[A-Za-z]:[\\/]Users[\\/][^\\/]+/i, "~");
  };
  const hhmm = (t) => { const d = new Date(t); return isNaN(d) ? "" : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }); };
  const fmtSize = (n) => n < 1024 ? n + " B" : n < 1 << 20 ? Math.round(n / 1024) + " KB" : (n / 1048576).toFixed(1) + " MB";
  // 21:52 today, 昨天 18:30, 11月18日 18:30 before that.
  const sepTime = (t) => {
    const d = new Date(t), now = new Date(), y = new Date(now - 86400e3);
    if (d.toDateString() === now.toDateString()) return hhmm(t);
    if (d.toDateString() === y.toDateString()) return "昨天 " + hhmm(t);
    return `${d.getMonth() + 1}月${d.getDate()}日 ${hhmm(t)}`;
  };
  const fullTime = (t) => new Date(t).toLocaleString([], { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
  const when = (t) => {
    const d = new Date(t); if (isNaN(d)) return "";
    const today = new Date().toDateString() === d.toDateString();
    return today ? hhmm(t) : d.toLocaleDateString([], { month: "numeric", day: "numeric" }) + " " + hhmm(t);
  };

  // ───────────────────────────── icons & labels (unified 24x24 monochrome icon suite)
  const GLYPHS = {
    __proto__: null,
    claude: '<svg viewBox="0 0 24 24"><path d="M12 2.9v5.9M12 15.2v5.9M3.35 9.19l5.61 1.82M15.04 12.99l5.61 1.82M6.65 19.36l3.47-4.77M13.88 9.41l3.47-4.77M17.35 19.36l-3.47-4.77M10.12 9.41 6.65 4.64M3.35 14.81l5.61-1.82M15.04 11.01l5.61-1.82"/></svg>',
    codex: '<svg viewBox="0 0 24 24"><path d="M15.00 10.27L15.00 16.73A4.49 4.49 0 0 1 6.45 18.67M15.00 13.73L9.41 16.96A4.49 4.49 0 0 1 3.45 10.53M12.00 15.46L6.41 12.23A4.49 4.49 0 0 1 9.00 3.86M9.00 13.73L9.00 7.27A4.49 4.49 0 0 1 17.55 5.33M9.00 10.27L14.59 7.04A4.49 4.49 0 0 1 20.55 13.47M12.00 8.54L17.59 11.77A4.49 4.49 0 0 1 15.00 20.14"/></svg>',
    agy: '<svg viewBox="0 0 24 24"><path d="M4.8 19.2C7.4 13.4 9.5 4.6 12 4.6s4.6 8.8 7.2 14.6"/><path d="M7.5 15.6c2.5-1.6 6.5-1.6 9 0"/><circle cx="12" cy="18.7" r="1.2" fill="currentColor" stroke="none"/></svg>',
    antigravity: '<svg viewBox="0 0 24 24"><path d="M4.8 19.2C7.4 13.4 9.5 4.6 12 4.6s4.6 8.8 7.2 14.6"/><path d="M7.5 15.6c2.5-1.6 6.5-1.6 9 0"/><circle cx="12" cy="18.7" r="1.2" fill="currentColor" stroke="none"/></svg>',
    gemini: '<svg viewBox="0 0 24 24"><path d="M12 2.8C12.38 7.82 16.18 11.62 21.2 12 16.18 12.38 12.38 16.18 12 21.2 11.62 16.18 7.82 12.38 2.8 12 7.82 11.62 11.62 7.82 12 2.8Z"/></svg>',
    folder: '<svg viewBox="0 0 24 24"><path d="M3 6.5A2 2 0 0 1 5 4.5h4.2a2 2 0 0 1 1.56.75l1.18 1.5H19a2 2 0 0 1 2 2v8.75a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>',
    folderOpen: '<svg viewBox="0 0 24 24"><path d="M3 7a2 2 0 0 1 2-2h4.2a2 2 0 0 1 1.55.74l1.2 1.51H19a2 2 0 0 1 2 2v1.25H6.6a2 2 0 0 0-1.92 1.45L3 18V7Z"/><path d="M4.68 12.95A2 2 0 0 1 6.6 11.5h13.75a1.3 1.3 0 0 1 1.25 1.66l-1.55 5.4A2 2 0 0 1 18.13 20H4.5a1.3 1.3 0 0 1-1.25-1.66Z"/></svg>',
    agent: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8.5"/><path d="M9 11h.01M15 11h.01M9 15c1.8 1.3 4.2 1.3 6 0"/></svg>',
    shell: '<svg viewBox="0 0 24 24"><rect x="3" y="4.5" width="18" height="15" rx="2.5"/><path d="M7 10l3 2.3L7 14.6M11.5 15h5"/></svg>',
    collie: '<img src="/icon.svg" alt="" style="width:20px;height:20px">',
  };
  const OS_GLYPHS = {
    mac: '<svg class="svg-fill" viewBox="-1.8 -1.8 27.6 27.6"><path d="M16.365 1.43c0 1.14-.493 2.27-1.177 3.08-.744.9-1.99 1.57-2.987 1.57-.12 0-.23-.02-.3-.03-.01-.06-.04-.22-.04-.39 0-1.15.572-2.27 1.206-2.98.804-.94 2.142-1.64 3.248-1.68.03.13.05.28.05.43zm4.565 15.71c-.03.07-.463 1.58-1.518 3.12-.945 1.34-1.94 2.71-3.43 2.71-1.517 0-1.9-.88-3.63-.88-1.698 0-2.302.91-3.67.91-1.377 0-2.332-1.26-3.428-2.8-1.287-1.82-2.323-4.63-2.323-7.28 0-4.28 2.797-6.55 5.552-6.55 1.448 0 2.675.95 3.6.95.865 0 2.222-1.01 3.902-1.01.613 0 2.886.06 4.374 2.19-.13.09-2.383 1.37-2.383 4.19 0 3.26 2.854 4.42 2.955 4.45z"/></svg>',
    win: '<svg viewBox="0 0 24 24"><rect x="3.5" y="3.5" width="7.3" height="7.3" rx="1.2"/><rect x="13.2" y="3.5" width="7.3" height="7.3" rx="1.2"/><rect x="3.5" y="13.2" width="7.3" height="7.3" rx="1.2"/><rect x="13.2" y="13.2" width="7.3" height="7.3" rx="1.2"/></svg>',
    linux: '<svg viewBox="0 0 24 24"><rect x="3.2" y="4.2" width="17.6" height="6.6" rx="1.8"/><rect x="3.2" y="13.2" width="17.6" height="6.6" rx="1.8"/><path d="M7.2 7.5h.01M7.2 16.5h.01M11.2 7.5h5.8M11.2 16.5h5.8"/></svg>',
    relay: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><circle cx="5" cy="6" r="2"/><circle cx="19" cy="6" r="2"/><circle cx="5" cy="18" r="2"/><circle cx="19" cy="18" r="2"/><path d="M6.7 7.3l3.1 2.7M17.3 7.3l-3.1 2.7M6.7 16.7l3.1-2.7M17.3 16.7l-3.1-2.7"/></svg>',
  };
  const osGlyph = (os, relay = false) => relay ? OS_GLYPHS.relay : /^darwin/i.test(os || "") ? OS_GLYPHS.mac : /^windows/i.test(os || "") ? OS_GLYPHS.win : OS_GLYPHS.linux;
  const KIND_LABEL = { __proto__: null, codex: "codex", agy: "antigravity" };
  const STATUS_LABEL = {
    idle: "空闲", working: "工作中", waiting: "在等后台任务", blocked: "等你确认", done: "已完成", unknown: "运行中", shell: "终端",
    offline: "电脑离线", asleep: "休眠中", starting: "启动中", gone: "已退出", failed: "失败", error: "异常", unconfirmed: "未确认",
  };
  const ROUTER = "collie";
  // Collie is one conversation to the human; the session behind it is an
  // implementation detail. "done" just means a turn ended: it is idle.
  const COLLIE_STATUS = { asleep: "休眠中", starting: "正在唤醒", working: "在想…", blocked: "等你确认", failed: "出错了", dreaming: "在做梦…" };
  const SOURCE_LABEL = { worker: "派出的 agent", chat: "对话", timer: "定时", system: "Collie" };
  const collieStatus = (s) => COLLIE_STATUS[s] || "空闲";
  const collieDot = (s) => (s === "done" || s === "unknown" ? "idle" : s === "dreaming" ? "starting" : s || "asleep");
  const glyph = (v) => v.name === ROUTER ? GLYPHS.collie : !v.is_agent ? GLYPHS.shell : (GLYPHS[v.kind] || GLYPHS.agent);

  // ───────────────────────────── live plan card (shared across main chat, external sidebar, agent detail)
  function normalizePlanStatus(st) {
    switch (String(st || "").trim().toLowerCase()) {
      case "completed": case "complete": case "done": case "finished": case "success": case "succeeded":
        return "completed";
      case "in_progress": case "in-progress": case "inprogress": case "active": case "running": case "working": case "started":
        return "in_progress";
      case "failed": case "fail": case "error": case "errored": case "cancelled": case "canceled":
        return "failed";
      case "skipped": case "skip": case "omitted":
        return "skipped";
      default:
        return "pending";
    }
  }
  function formatPlanElapsed(startedAt, now = Date.now()) {
    const start = Number(startedAt);
    if (!Number.isFinite(start) || start <= 0) return "";
    const sec = Math.max(0, Math.floor((now - start) / 1000));
    if (sec < 60) return `${sec}s`;
    if (sec < 3600) return `${Math.floor(sec / 60)}m ${sec % 60}s`;
    return `${Math.floor(sec / 3600)}h ${Math.floor((sec % 3600) / 60)}m`;
  }
  function planStepIcon(status) {
    switch (status) {
      case "completed":
        return '<svg class="live-plan-svg" viewBox="0 0 16 16"><path d="M3.5 8.5 6.5 11.5 12.5 4.8"/></svg>';
      case "in_progress":
        return '<span class="live-plan-dot"></span>';
      case "failed":
        return '<svg class="live-plan-svg" viewBox="0 0 16 16"><path d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5"/></svg>';
      case "skipped":
        return '<svg class="live-plan-svg" viewBox="0 0 16 16"><path d="M4 8h8"/></svg>';
      default:
        return '<span class="live-plan-ring"></span>';
    }
  }
  function renderLivePlanCard(plan, summary, startedAt, now = Date.now()) {
    if (!Array.isArray(plan) || !plan.length) return "";
    const steps = [];
    for (const raw of plan) {
      if (!raw || typeof raw !== "object") continue;
      const title = String(raw.title ?? raw.content ?? raw.step ?? "").trim();
      if (!title) continue;
      steps.push({ title, status: normalizePlanStatus(raw.status) });
    }
    if (!steps.length) return "";
    const rows = steps.map((s) =>
      `<li class="live-plan-step is-${s.status}"><span class="live-plan-ico" aria-hidden="true">${planStepIcon(s.status)}</span><span class="live-plan-title">${esc(s.title)}</span></li>`
    ).join("");
    const startNum = Number(startedAt);
    const hasStart = Number.isFinite(startNum) && startNum > 0;
    const elapsed = hasStart ? formatPlanElapsed(startNum, now) : "";
    const footText = String(summary || "").trim() || "正在处理…";
    return `<div class="live-plan-wrap"><div class="live-plan-card" role="status" aria-live="polite"><ol class="live-plan-list">${rows}</ol></div><div class="live-plan-foot"><span class="live-plan-summary">${esc(footText)}</span>${hasStart ? `<span class="live-plan-elapsed" data-plan-started="${Math.floor(startNum)}">${esc(elapsed)}</span>` : ""}</div></div>`;
  }
  let livePlanTick = null;
  function syncLivePlanElapsed(root) {
    const scope = root && typeof root.querySelectorAll === "function" ? root : (typeof document !== "undefined" ? document : null);
    if (!scope) return;
    const nodes = scope.querySelectorAll("[data-plan-started]");
    const now = Date.now();
    for (const el of nodes) {
      const next = formatPlanElapsed(Number(el.dataset?.planStarted || el.getAttribute?.("data-plan-started")), now);
      if (el.textContent !== next) el.textContent = next;
    }
    if (nodes.length > 0 && !livePlanTick && typeof setInterval === "function") {
      livePlanTick = setInterval(() => {
        if (typeof document === "undefined") { clearInterval(livePlanTick); livePlanTick = null; return; }
        const all = document.querySelectorAll("[data-plan-started]");
        if (!all.length) { clearInterval(livePlanTick); livePlanTick = null; return; }
        const t = Date.now();
        for (const el of all) {
          const next = formatPlanElapsed(Number(el.dataset?.planStarted || el.getAttribute?.("data-plan-started")), t);
          if (el.textContent !== next) el.textContent = next;
        }
      }, 1000);
    }
  }

  // ───────────────────────────── api
  // A page left open keeps its old code after the hub is updated: when the
  // hub reports a different web app, auto-reload once it is idle-safe, with a
  // sessionStorage loop guard so a stale cache never triggers infinite reloads.
  const AUTO_RELOAD_BUILD_KEY = "collie.autoReloadBuild";
  const AUTO_RELOAD_DELAY_MS = 300;
  const AUTO_RELOAD_POLL_MS = 2000;
  const PASSIVE_POST_PATHS = new Set(["/api/super/seen", "/api/seen", "/api/git/inspect"]);
  const GUARD_DIALOG_IDS = [
    "launch", "composer-proj-dlg", "dir-picker-dlg", "timer-edit-dlg",
    "rename-dlg", "sess-proj-dlg", "confirm-dlg", "cmdk", "img-lightbox",
  ];
  const COMPOSER_GUARDS = [
    ["super-composer", "super-input", "super"],
    ["x-composer", "x-input", "ext"],
    ["composer", "input", "pane"],
  ];
  const scheduleMicrotask = (fn) => (typeof queueMicrotask === "function" ? queueMicrotask(fn) : Promise.resolve().then(fn));

  let webBuild = null;
  let pendingBuild = null;
  let autoReloadTimer = 0;
  let autoReloadPollTimer = 0;
  let autoReloadLoopBlocked = false;
  let updateBarEl = null;
  let activeMutationCount = 0;
  let activeUploadCount = 0;
  let imeComposing = false;
  const autoReloadBlockers = [];

  function registerAutoReloadBlocker(fn) {
    if (typeof fn === "function") autoReloadBlockers.push(fn);
  }
  function isUserMutationRequest(path, method) {
    const m = String(method || "GET").toUpperCase();
    if (m === "GET" || m === "HEAD" || m === "OPTIONS") return false;
    const clean = String(path || "").split(/[?#]/, 1)[0];
    return !PASSIVE_POST_PATHS.has(clean);
  }
  function beginPendingMutation() {
    activeMutationCount++;
  }
  function endPendingMutation() {
    activeMutationCount = Math.max(0, activeMutationCount - 1);
    if (activeMutationCount === 0) recheckPendingBuild();
  }
  function beginPendingUpload() {
    activeUploadCount++;
  }
  function endPendingUpload() {
    activeUploadCount = Math.max(0, activeUploadCount - 1);
    if (activeUploadCount === 0) recheckPendingBuild();
  }
  function readAutoReloadBuild() {
    try {
      if (typeof sessionStorage === "undefined" || typeof sessionStorage.getItem !== "function") {
        return { ok: false, value: "" };
      }
      const val = sessionStorage.getItem(AUTO_RELOAD_BUILD_KEY);
      return { ok: true, value: val == null ? "" : String(val) };
    } catch {
      return { ok: false, value: "" };
    }
  }
  function writeAutoReloadBuild(v) {
    try {
      if (typeof sessionStorage === "undefined" || typeof sessionStorage.setItem !== "function") return false;
      sessionStorage.setItem(AUTO_RELOAD_BUILD_KEY, String(v));
      return true;
    } catch {
      return false;
    }
  }
  function clearAutoReloadTimers() {
    if (autoReloadTimer) { clearTimeout(autoReloadTimer); autoReloadTimer = 0; }
    if (autoReloadPollTimer) { clearInterval(autoReloadPollTimer); autoReloadPollTimer = 0; }
  }
  function ensureAutoReloadPoll() {
    if (autoReloadPollTimer || autoReloadLoopBlocked || !pendingBuild) return;
    autoReloadPollTimer = setInterval(() => {
      if (!pendingBuild || autoReloadLoopBlocked) { clearAutoReloadTimers(); return; }
      evaluatePendingBuild();
    }, AUTO_RELOAD_POLL_MS);
  }
  function removeUpdateBar() {
    updateBarEl?.remove?.();
    updateBarEl = null;
  }
  function showUpdateBar(mode) {
    const isManual = mode === "manual";
    const text = isManual ? "Collie 有新版本，请手动刷新" : "Collie 已更新，空闲后自动刷新";
    const title = isManual
      ? "该版本已自动刷新过一次（为防死循环已暂停自动刷新），点击可手动刷新"
      : "检测到新版本；当前有未保存输入或编辑，空闲后将自动刷新，点击可立即刷新";
    if (!updateBarEl) {
      const bar = document.createElement("button");
      bar.id = "update-bar";
      bar.type = "button";
      bar.onclick = () => {
        if (pendingBuild) writeAutoReloadBuild(pendingBuild);
        clearAutoReloadTimers();
        location.reload();
      };
      updateBarEl = bar;
      document.body.append(bar);
    } else if (updateBarEl.isConnected === false) {
      document.body.append(updateBarEl);
    }
    updateBarEl.dataset.mode = isManual ? "manual" : "deferred";
    updateBarEl.title = title;
    updateBarEl.setAttribute?.("aria-label", `${text}，立即刷新`);
    updateBarEl.setAttribute?.("role", "status");
    updateBarEl.innerHTML = `<span class="ub-dot" aria-hidden="true"></span><span class="ub-text">${esc(text)}</span><span class="ub-sep" aria-hidden="true">·</span><span class="ub-act">立即刷新</span>`;
  }
  function getAutoReloadBlocker() {
    if (activeMutationCount > 0) return "mutation-in-flight";
    if (activeUploadCount > 0) return "upload-in-flight";
    if (imeComposing) return "ime-composing";
    if (pickOpen) return "picker-open";
    for (const id of GUARD_DIALOG_IDS) {
      if (document.getElementById(id)?.open === true) return `dialog:${id}`;
    }
    const openDialogs = document.querySelectorAll?.("dialog[open]");
    if (openDialogs) {
      for (const dlg of openDialogs) {
        if (dlg?.open === true) return `dialog:${dlg.id || "open"}`;
      }
    }
    for (const [formId, inputId, label] of COMPOSER_GUARDS) {
      const form = document.getElementById(formId);
      const inp = document.getElementById(inputId);
      if (form?._sending) return `${label}-sending`;
      if (form?._interrupting) return `${label}-interrupting`;
      if ((form?._files?.length || 0) > 0) return `${label}-files`;
      if ((form?._links?.length || 0) > 0) return `${label}-links`;
      if (inp?._composing) return `${label}-composing`;
      if (String(inp?.value || "").trim().length > 0) return `${label}-draft`;
    }
    if (document.getElementById("login")?.hidden === false && String(document.getElementById("login-token")?.value || "").trim().length > 0) {
      return "login-input";
    }
    const editables = document.querySelectorAll?.('[contenteditable="true"]');
    if (editables) {
      for (const el of editables) {
        if (!el || el.hidden) continue;
        if (typeof el.closest === "function") {
          if (el.closest("[hidden]")) continue;
          const dlg = el.closest("dialog");
          if (dlg && dlg.open !== true) continue;
        }
        if (String(el.textContent || "").trim()) return "contenteditable-draft";
      }
    }
    for (const fn of autoReloadBlockers) {
      const reason = fn();
      if (reason) return reason;
    }
    return "";
  }
  function performAutoReload() {
    if (!pendingBuild || pendingBuild === webBuild) {
      clearAutoReloadTimers();
      removeUpdateBar();
      return;
    }
    const guard = readAutoReloadBuild();
    if (!guard.ok || guard.value === pendingBuild || autoReloadLoopBlocked) {
      autoReloadLoopBlocked = true;
      clearAutoReloadTimers();
      showUpdateBar("manual");
      return;
    }
    if (getAutoReloadBlocker()) {
      showUpdateBar("deferred");
      ensureAutoReloadPoll();
      return;
    }
    if (!writeAutoReloadBuild(pendingBuild)) {
      autoReloadLoopBlocked = true;
      clearAutoReloadTimers();
      showUpdateBar("manual");
      return;
    }
    clearAutoReloadTimers();
    location.reload();
  }
  function evaluatePendingBuild() {
    if (!pendingBuild || pendingBuild === webBuild) {
      clearAutoReloadTimers();
      removeUpdateBar();
      return;
    }
    const guard = readAutoReloadBuild();
    if (!guard.ok || guard.value === pendingBuild || autoReloadLoopBlocked) {
      autoReloadLoopBlocked = true;
      clearAutoReloadTimers();
      showUpdateBar("manual");
      return;
    }
    if (getAutoReloadBlocker()) {
      if (autoReloadTimer) { clearTimeout(autoReloadTimer); autoReloadTimer = 0; }
      showUpdateBar("deferred");
      ensureAutoReloadPoll();
      return;
    }
    if (autoReloadPollTimer) { clearInterval(autoReloadPollTimer); autoReloadPollTimer = 0; }
    if (!autoReloadTimer) {
      autoReloadTimer = setTimeout(() => {
        autoReloadTimer = 0;
        performAutoReload();
      }, AUTO_RELOAD_DELAY_MS);
    }
  }
  function recheckPendingBuild() {
    if (pendingBuild) evaluatePendingBuild();
  }
  function noteBuild(raw) {
    const v = String(raw || "").trim();
    if (!v) return;
    if (webBuild === null) { webBuild = v; return; }
    if (v === webBuild) {
      if (pendingBuild) {
        pendingBuild = null;
        autoReloadLoopBlocked = false;
        clearAutoReloadTimers();
        removeUpdateBar();
      }
      return;
    }
    if (v !== pendingBuild) {
      pendingBuild = v;
      autoReloadLoopBlocked = false;
      if (autoReloadTimer) { clearTimeout(autoReloadTimer); autoReloadTimer = 0; }
    }
    evaluatePendingBuild();
  }
  document.addEventListener("compositionstart", () => { imeComposing = true; if (pendingBuild) evaluatePendingBuild(); }, true);
  document.addEventListener("compositionend", () => { imeComposing = false; if (pendingBuild) evaluatePendingBuild(); }, true);
  document.addEventListener("input", () => { if (pendingBuild) evaluatePendingBuild(); }, true);
  document.addEventListener("change", () => { if (pendingBuild) evaluatePendingBuild(); }, true);
  document.addEventListener("focusout", () => { if (pendingBuild) evaluatePendingBuild(); }, true);
  document.addEventListener("close", () => { if (pendingBuild) evaluatePendingBuild(); }, true);
  document.addEventListener("click", () => { if (pendingBuild) scheduleMicrotask(evaluatePendingBuild); }, true);
  document.addEventListener("submit", () => { if (pendingBuild) scheduleMicrotask(evaluatePendingBuild); }, true);
  document.addEventListener("visibilitychange", () => { if (pendingBuild) evaluatePendingBuild(); });
  addEventListener("focus", () => { if (pendingBuild) evaluatePendingBuild(); });
  addEventListener("hashchange", () => { if (pendingBuild) scheduleMicrotask(evaluatePendingBuild); });
  addEventListener("keydown", (e) => { if (pendingBuild && e.key === "Escape") scheduleMicrotask(evaluatePendingBuild); }, true);
  // ───────────────────────────── other hubs
  // Hubs on networks that can't reach each other (a devbox, a cloud
  // computer, a Mac mini at home) can all be reached from this browser.
  // Their sessions join this sidebar with every id tagged "!<key>"; any
  // request that names a tagged id goes straight to that hub, with its token.
  let hubs = [];              // [{ key, name, url, token }], kept on this hub
  const remote = new Map();   // key -> { state, ext, hist, online, es }
  const tagged = (v, k) => (v || "") + "!" + k;
  const hubOf = id => hubs.find(h => typeof id === "string" && id.endsWith("!" + h.key)) || null;
  const hubName = (k) => hubs.find((h) => h.key === k)?.name || "";
  function routeReq(path, body, hub) {
    // Only structured routing IDs may select credentials. Never search or
    // replace inside prompt text, filenames, tokens or arbitrary URL values.
    let dest = hub || null;
    const localID = id => {
      const h = hubOf(id);
      if (!h) return id;
      if (dest && dest.key !== h.key) throw new Error("请求包含不同的 Hub");
      dest = h;
      return id.slice(0, -h.key.length - 1);
    };
    const url = path.replace(/^(\/api\/(?:external|history|panes|agents|projects|workspaces|devices)\/)([^/?]+)/, (all, prefix, value) => {
      const id = decodeURIComponent(value), local = localID(id);
      return local === id ? all : prefix + encodeURIComponent(local);
    }).replace(/([?&](?:machine|pane_id|workspace_id)=)([^&]*)/g, (all, prefix, value) => {
      const id = decodeURIComponent(value), local = localID(id);
      return local === id ? all : prefix + encodeURIComponent(local);
    });
    let payload = body;
    if (body && !Array.isArray(body) && typeof body === "object") {
      payload = { ...body };
      for (const key of ["machine", "workspace_id", "pane_id", "project_id"]) {
        if (typeof body[key] === "string") payload[key] = localID(body[key]);
      }
    }
    return { url: (dest?.url || "") + url, body: JSON.stringify(payload), hub: dest };
  }
  // Ids in a remote hub's answers get its tag, so follow-up requests route back.
  function tagIds(v, k, depth = 0) {
    if (depth > 3 || !v || typeof v !== "object") return v;
    if (Array.isArray(v)) return v.map((x) => tagIds(x, k, depth + 1));
    const out = { ...v };
    for (const f of ["pane_id", "workspace_id"]) if (typeof out[f] === "string" && out[f]) out[f] = tagged(out[f], k);
    if (typeof out.machine === "string") out.machine = tagged(out.machine, k);
    for (const [f, x] of Object.entries(out)) if (x && typeof x === "object") out[f] = tagIds(x, k, depth + 1);
    return out;
  }
  const hubOfflineMessage = "暂时连不上 Hub，重连中…";
  const gatewayMessage = "访问网关登录已过期，请刷新页面恢复连接";
  const rawHubFailure = /(?:连不上\s*hub\b|连接\s*hub\s*超时|\bdial\s+tcp\b|connection refused|ECONNREFUSED|^Failed to fetch$)/i;
  function checkHubResponse(res, data, jsonOK = true) {
    const auth = res.headers?.get?.("X-Collie-Auth");
    // Older Hubs return an unmarked JSON unauthorized response.
    const local401 = auth === "required" || auth === "revoked" || data?.error === "unauthorized";
    const challenge = /^(auth_required|login_required|unauthenticated)$/i;
    if ((res.status === 401 && !local401) || res.type === "opaqueredirect" ||
        (res.status >= 300 && res.status < 400 && res.status !== 304) ||
        (res.ok && !jsonOK && res.status !== 204) ||
        (res.status === 403 && !auth && (challenge.test(data?.error) || challenge.test(data?.code)))) {
      throw Object.assign(new Error(gatewayMessage), { status: res.status, gatewayAuth: true, transient: true });
    }
    if (!res.ok && (data?.code === "hub_unreachable" || rawHubFailure.test(data?.error || "") ||
        ([502, 503, 504].includes(res.status) && (!jsonOK || (!data?.error && !data?.error_code) || /^(bad gateway|service unavailable|gateway timeout)$/i.test(data.error || ""))))) {
      throw Object.assign(new Error(hubOfflineMessage), { code: "hub_unreachable", status: res.status, transient: true });
    }
    if (res.ok) dismissHubOfflineToast();
  }

  const apiEtagCache = new Map();
  const API_ETAG_MAX = 32;
  function clearClientSessionCaches() {
    apiEtagCache.clear();
    if (typeof liveSnapshotEtags !== "undefined") {
      liveSnapshotEtags.super = "";
      liveSnapshotEtags.state = "";
    }
    if (typeof clearResyncState === "function") clearResyncState({ resetApplied: true });
    if (typeof clearThreadSessionCache === "function") clearThreadSessionCache();
    if (typeof clearFilePreviewCache === "function") clearFilePreviewCache();
    if (typeof panelCache !== "undefined" && panelCache?.clear) panelCache.clear();
  }
  async function api(path, opts = {}) {
    const r = routeReq(path, opts.body, opts.hub);
    const method = String(opts.method || (opts.body ? "POST" : "GET")).toUpperCase();
    const isMutation = isUserMutationRequest(path, method);
    const canEtag = method === "GET" && !opts.body && opts.etag !== false;
    const etagKey = canEtag ? `${r.hub?.key || ""}|${r.url}` : "";
    const cachedEtag = etagKey ? apiEtagCache.get(etagKey) : null;
    const headers = opts.body ? { "Content-Type": "application/json" } : {};
    if (r.hub) headers.Authorization = "Bearer " + r.hub.token;
    if (cachedEtag?.etag) headers["If-None-Match"] = cachedEtag.etag;
    if (isMutation) beginPendingMutation();
    let buildHeader = "";
    try {
      const res = await fetch(r.url, {
        method,
        headers, body: r.body, signal: opts.signal, redirect: "manual",
        credentials: r.hub ? "omit" : "same-origin",
      });
      if (!r.hub) buildHeader = res.headers?.get?.("X-Collie-Web") || "";
      if (res.status === 304 && cachedEtag) {
        if (opts.signal?.aborted) throw opts.signal.reason;
        if (!r.hub) dismissHubOfflineToast();
        const nextTag = res.headers?.get?.("ETag") || res.headers?.get?.("etag") || "";
        if (nextTag) cachedEtag.etag = nextTag;
        apiEtagCache.delete(etagKey);
        apiEtagCache.set(etagKey, cachedEtag);
        if (typeof opts.onResponse === "function") opts.onResponse(res);
        return r.hub ? tagIds(cachedEtag.data, r.hub.key) : cachedEtag.data;
      }
      let data = {}, jsonOK = false;
      try { data = await res.json(); jsonOK = true; } catch {}
      if (opts.signal?.aborted) throw opts.signal.reason;
      if (!r.hub) checkHubResponse(res, data, jsonOK);
      if (res.status === 401) {
        if (r.hub) throw Object.assign(new Error(`${r.hub.name} 不认这个浏览器了，在「设备」里重新添加它`), { status: 401, code: data?.code || "" });
        showLogin(); throw Object.assign(new Error("请重新登录后发送"), { status: 401, code: data?.code || "" });
      }
      if (!res.ok) throw Object.assign(new Error(data?.error || data?.error_code || res.statusText), {
        status: res.status,
        code: data?.code || data?.error_code || "",
        error_code: data?.error_code || "",
        data,
      });
      if (canEtag && jsonOK) {
        const etag = res.headers?.get?.("ETag") || res.headers?.get?.("etag") || "";
        if (etag) {
          apiEtagCache.delete(etagKey);
          apiEtagCache.set(etagKey, { etag, data });
          while (apiEtagCache.size > API_ETAG_MAX) apiEtagCache.delete(apiEtagCache.keys().next().value);
        }
      }
      if (typeof opts.onResponse === "function") opts.onResponse(res);
      return r.hub ? tagIds(data, r.hub.key) : data;
    } finally {
      if (isMutation) endPendingMutation();
      if (buildHeader) noteBuild(buildHeader);
    }
  }
  // Remote streams use the same Authorization header as REST. Keep the
  // EventSource interface used by pane, external and hub subscriptions.
  function openES(path, hub) {
    const r = routeReq(path, undefined, hub);
    if (!r.hub) return new EventSource(path);
    const es = new EventTarget();
    const controller = new AbortController();
    const { signal } = controller;
    let retry;
    es.close = () => {
      es.readyState = EventSource.CLOSED;
      clearTimeout(retry);
      controller.abort();
    };
    async function connect() {
      es.readyState = EventSource.CONNECTING;
      try {
        const res = await fetch(r.url, {
          signal, credentials: "omit", redirect: "error",
          headers: { Accept: "text/event-stream", Authorization: "Bearer " + r.hub.token },
        });
        if (signal.aborted) return;
        if (!res.ok || !res.headers.get("Content-Type")?.startsWith("text/event-stream")) {
          es.close();
          es.onerror?.();
          return;
        }
        es.readyState = EventSource.OPEN;
        const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
        let buf = "", type = "", lastId = "", data = [];
        while (!signal.aborted) {
          const part = await reader.read();
          if (part.done) break;
          buf += part.value;
          let i;
          while (!signal.aborted && (i = buf.indexOf("\n")) >= 0) {
            const line = buf.slice(0, i).replace(/\r$/, "");
            buf = buf.slice(i + 1);
            if (!line) {
              if (data.length) es.dispatchEvent(new MessageEvent(type || "message", { data: data.join("\n"), lastEventId: lastId }));
              type = "";
              lastId = "";
              data = [];
            } else if (line.startsWith("event:")) type = line.slice(6).trimStart();
            else if (line.startsWith("id:")) lastId = line.slice(3).replace(/^ /, "");
            else if (line.startsWith("data:")) data.push(line.slice(5).replace(/^ /, ""));
          }
        }
      } catch { /* transient disconnect */ }
      if (!signal.aborted) {
        es.readyState = EventSource.CONNECTING;
        retry = setTimeout(connect, 3000);
        es.onerror?.();
      }
    }
    connect();
    return es;
  }
  const paneURL = (id, rest) => `/api/panes/${encodeURIComponent(id)}/${rest}`;

  // ───────────────────────────── local host open/reveal (loopback desktop proxy)
  let localHost = null;
  let localHostPromise = null;
  let localHostProbed = false;
  let localHostSeq = 0;
  const LOCAL_BLOCKED_EXEC_EXTS = new Set([
    "exe","msi","msp","bat","cmd","com","ps1","psm1","vbs","vbe",
    "js","jse","wsf","wsh","scr","hta","lnk","reg","pif","cpl","dll","inf"
  ]);
  const isLoopbackHost = () => ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname);
  const desktopHeaders = () => window.collieDesktopToken ? { "X-Collie-Desktop": window.collieDesktopToken } : {};
  const hasLocalCapability = () => Boolean(localHost?.can_open || localHost?.can_pick_dir || localHost?.notify);
  const isBlockedLocalExec = (p) => {
    const clean = String(p || "").split(/[?#]/)[0].replace(/:\d+(?::\d+)?$/, "");
    const name = clean.split(/[\\/]/).pop() || "";
    const dot = name.lastIndexOf(".");
    if (dot <= 0) return false;
    return LOCAL_BLOCKED_EXEC_EXTS.has(name.slice(dot + 1).toLowerCase());
  };
  const isLocalMachine = (machine) => {
    if (!localHost?.can_open || !localHost.machine_id) return false;
    const id = String(machine || "");
    if (!id || id.includes("!")) return false;
    return id === localHost.machine_id;
  };
  const canPickLocalDir = (machine) => {
    if (localHost?.can_pick_dir !== true || !localHost.machine_id) return false;
    const id = String(machine || "");
    if (!id || id.includes("!")) return false;
    return id === localHost.machine_id;
  };
  function refreshLocalButtons() {
    if (typeof document !== "undefined" && typeof document.dispatchEvent === "function" && typeof CustomEvent === "function") {
      document.dispatchEvent(new CustomEvent("collie:localhost"));
    }
  }
  function probeLocalHost(force = false) {
    if (!isLoopbackHost()) {
      localHostSeq++;
      localHostPromise = null;
      localHostProbed = true;
      const had = hasLocalCapability();
      localHost = null;
      if (had) refreshLocalButtons();
      return Promise.resolve(false);
    }
    if (!force) {
      if (localHostPromise) return localHostPromise;
      if (localHostProbed) return Promise.resolve(hasLocalCapability());
    }
    const seq = ++localHostSeq;
    const prev = localHost;
    const ctrl = typeof AbortController === "function" ? new AbortController() : null;
    const timer = ctrl ? setTimeout(() => { try { ctrl.abort(); } catch {} }, 1500) : 0;
    const run = (async () => {
      try {
        const res = await fetch("/_local/info", {
          method: "GET",
          headers: desktopHeaders(),
          credentials: "same-origin",
          redirect: "manual",
          ...(ctrl ? { signal: ctrl.signal } : {}),
        });
        if (seq !== localHostSeq) return hasLocalCapability();
        if (!res.ok || res.type === "opaqueredirect") {
          localHost = null;
          return false;
        }
        const data = await res.json().catch(() => null);
        if (seq !== localHostSeq) return hasLocalCapability();
        if (data?.notify === true || ((data?.can_open || data?.can_pick_dir) && data.machine_id)) {
          localHost = data;
          return true;
        }
        localHost = null;
        return false;
      } catch {
        if (seq === localHostSeq) localHost = null;
        return false;
      } finally {
        if (timer) clearTimeout(timer);
        if (seq === localHostSeq) {
          if (localHostPromise === run) localHostPromise = null;
          localHostProbed = true;
          const changed = (prev?.machine_id || "") !== (localHost?.machine_id || "")
            || Boolean(prev?.can_open) !== Boolean(localHost?.can_open)
            || Boolean(prev?.can_pick_dir) !== Boolean(localHost?.can_pick_dir)
            || Boolean(prev?.notify) !== Boolean(localHost?.notify);
          if (changed) refreshLocalButtons();
        }
      }
    })();
    localHostPromise = run;
    return run;
  }
  async function pickLocalDir(initialDir = "") {
    const res = await fetch("/_local/pick-dir", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", "X-Collie-Local": "1" },
      body: JSON.stringify({ initial_dir: String(initialDir || "").trim() }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw Object.assign(new Error(data?.error || "打开系统目录选择框失败"), { status: res.status });
    }
    return {
      path: typeof data?.path === "string" ? data.path.trim() : "",
      cancelled: Boolean(data?.cancelled),
    };
  }
  async function openLocalFile(path, action = "open", triggerBtn = null) {
    const clean = String(path || "").trim();
    if (!clean) return false;
    const normAction = action === "reveal" ? "reveal" : "open";
    if (triggerBtn) {
      triggerBtn.disabled = true;
      triggerBtn.classList?.add("busy");
    }
    try {
      const payload = normAction === "reveal"
        ? { path: clean, action: "reveal", reveal: true }
        : { path: clean, action: "open" };
      const res = await fetch("/_local/open", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json", "X-Collie-Local": "1" },
        body: JSON.stringify(payload),
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        const errMsg = typeof data?.error === "string" ? data.error.trim() : "";
        if (normAction === "reveal" && (
          res.status === 501
          || (res.status === 404 && !errMsg)
          || ((res.status === 400 || res.status === 405) && (!errMsg || /不支持|unsupported|invalid action/i.test(errMsg)))
        )) {
          toast("当前本机节点版本较旧，暂不支持「打开所在文件夹」，请升级本机节点", "attn");
          return false;
        }
        if (res.status === 404 && !errMsg) {
          toast("当前本机节点版本较旧，暂不支持本机打开，请升级本机节点", "attn");
          return false;
        }
        toast(errMsg || (normAction === "reveal" ? "打开所在文件夹失败" : "本机打开失败"), "attn");
        return false;
      }
      return true;
    } catch (err) {
      toast(err?.message || "本机打开失败", "attn");
      return false;
    } finally {
      if (triggerBtn) {
        triggerBtn.disabled = false;
        triggerBtn.classList?.remove("busy");
      }
    }
  }
  // ───────────────────────────── pickers
  // Every <select> keeps its value (forms read it as before) but shows a quiet
  // button and a menu that matches the app; on a phone the menu is a sheet.
  // Options may carry data-glyph (agent icon), data-dot (status) and data-sub.
  const optionID = (prefix, key) => prefix + "-" + Array.from(String(key), c => c.codePointAt(0).toString(36)).join("-");
  function syncOptions(input, open, id) {
    input?.setAttribute?.("aria-expanded", String(open));
    if (open && id) input?.setAttribute?.("aria-activedescendant", id);
    else input?.removeAttribute?.("aria-activedescendant");
  }
  function restoreFocus(el) {
    if (el?.isConnected && !el.closest("[hidden]")) el.focus({ preventScroll: true });
  }
  const pickPop = document.createElement("div");
  pickPop.id = "pick-options";
  pickPop.className = "pick-pop"; pickPop.hidden = true; pickPop.setAttribute("role", "listbox");
  const pickBack = document.createElement("div");
  pickBack.className = "pick-back"; pickBack.hidden = true;
  document.body.append(pickBack, pickPop);
  let pickOpen = null;
  const optIcon = (o) => o.dataset.glyph ? `<span class="pi">${GLYPHS[o.dataset.glyph] || ""}</span>`
    : o.dataset.os ? `<span class="pi">${OS_GLYPHS[o.dataset.os] || ""}</span>`
    : o.dataset.dot ? `<span class="pi"><span class="dot ${esc(o.dataset.dot)}"></span></span>` : "";
  function syncPick(sel) {
    const b = sel._pick;
    if (!b) return;
    const o = sel.selectedOptions[0];
    const pv = b.querySelector(".pv");
    const nextHtml = o ? optIcon(o) + `<span class="pt">${esc(o.dataset.short || o.textContent)}</span>` : "";
    if (pv && pv.innerHTML !== nextHtml) pv.innerHTML = nextHtml;
    b.disabled = sel.disabled;
    b.hidden = sel.hidden || (sel.dataset.pick === "chip" && !o);
  }
  function enhance(sel) {
    if (sel._pick || "native" in sel.dataset) return;
    const b = document.createElement("button");
    b.type = "button";
    b.className = "pick" + (sel.dataset.pick ? " " + sel.dataset.pick : "");
    if (sel.title) b.title = sel.title;
    b.setAttribute("aria-haspopup", "listbox");
    b.setAttribute("aria-controls", "pick-options");
    b.setAttribute("aria-expanded", "false");
    b.innerHTML = `<span class="pv"></span><svg class="pc" viewBox="0 0 24 24"><path d="M7 10l5 5 5-5"/></svg>`;
    sel._pick = b;
    sel.classList.add("picked");
    sel.tabIndex = -1;
    sel.after(b);
    b.addEventListener("click", (e) => { e.preventDefault(); e.stopPropagation(); pickOpen === sel ? closePick() : openPick(sel); });
    b.addEventListener("keydown", (e) => {
      if ((e.key === "ArrowDown" || e.key === "ArrowUp") && pickOpen !== sel) { e.preventDefault(); openPick(sel); }
    });
    syncPick(sel);
  }
  function openPick(sel) {
    closePick();
    pickOpen = sel;
    // A modal <dialog> sits in the top layer, above any z-index: the menu has
    // to live inside it to show.
    const host = sel.closest("dialog[open]") || document.body;
    if (pickPop.parentNode !== host) host.append(pickBack, pickPop);
    const row = (o) => `<button type="button" class="po${o.selected ? " on" : ""}" role="option" id="${optionID("pick", o.value)}" aria-selected="${o.selected}" data-v="${esc(o.value)}" ${o.disabled ? "disabled" : ""}>
      ${optIcon(o)}<span class="pl"><span>${esc(o.textContent)}</span>${o.dataset.sub ? `<small>${esc(o.dataset.sub)}</small>` : ""}</span>
      <svg class="ck" viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg></button>`;
    let html = sel.dataset.title ? `<div class="ph">${esc(sel.dataset.title)}</div>` : "";
    for (const c of sel.children) {
      html += c.tagName === "OPTGROUP" ? `<div class="ph">${esc(c.label)}</div>` + [...c.children].map(row).join("") : row(c);
    }
    pickPop.innerHTML = html;
    const sheet = narrow();
    pickPop.classList.toggle("sheet", sheet);
    pickBack.hidden = !sheet;
    pickPop.hidden = false;
    sel._pick.setAttribute("aria-expanded", "true");
    if (sheet) {
      pickPop.style.cssText = "";
    } else {
      const r = sel._pick.getBoundingClientRect();
      pickPop.style.minWidth = Math.max(r.width, 180) + "px";
      const w = pickPop.offsetWidth, h = pickPop.offsetHeight;
      const left = Math.min(Math.max(8, r.left), innerWidth - w - 8);
      const below = innerHeight - r.bottom - 8;
      const top = below >= h + 6 || below > r.top ? r.bottom + 6 : r.top - h - 6;
      pickPop.style.left = left + "px";
      pickPop.style.top = Math.max(8, top) + "px";
    }
    ($(".po.on", pickPop) || $(".po", pickPop))?.focus({ preventScroll: true });
    $(".po.on", pickPop)?.scrollIntoView({ block: "nearest" });
  }
  function closePick(refocus) {
    if (!pickOpen) return;
    const sel = pickOpen;
    pickOpen = null;
    pickPop.hidden = true;
    pickBack.hidden = true;
    sel._pick.setAttribute("aria-expanded", "false");
    pickPop.removeAttribute?.("aria-activedescendant");
    if (refocus !== false) restoreFocus(sel._pick);
    if (typeof schedulePendingModelChipRefresh === "function") schedulePendingModelChipRefresh(sel);
    recheckPendingBuild();
  }
  pickPop.addEventListener("focusin", e => {
    if (e.target.id) pickPop.setAttribute("aria-activedescendant", e.target.id);
  });
  pickPop.addEventListener("click", (e) => {
    const o = e.target.closest(".po");
    if (!o || !pickOpen) return;
    const sel = pickOpen;
    closePick(true);
    if (sel.value === o.dataset.v) return;
    sel.value = o.dataset.v;
    syncPick(sel);
    sel.dispatchEvent(new Event("input", { bubbles: true }));
    sel.dispatchEvent(new Event("change", { bubbles: true }));
  });
  pickPop.addEventListener("keydown", (e) => {
    const items = $$(".po:not([disabled])", pickPop);
    const i = items.indexOf(document.activeElement);
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      items[(i + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length]?.focus();
    } else if (e.key === "Escape" || e.key === "Tab") { e.preventDefault(); e.stopPropagation(); closePick(true); }
  });
  pickBack.addEventListener("click", () => closePick());
  document.addEventListener("mousedown", (e) => {
    if (pickOpen && !pickPop.contains(e.target) && !pickOpen._pick.contains(e.target)) closePick();
  });
  addEventListener("resize", () => closePick());
  document.addEventListener("scroll", (e) => { if (pickOpen && !pickPop.contains(e.target)) closePick(); }, true);
  document.addEventListener("change", (e) => { if (e.target.tagName === "SELECT") syncPick(e.target); });
  function enhanceSelects(root = document) {
    if (!root) return;
    if (root.tagName === "SELECT") { enhance(root); syncPick(root); return; }
    root.querySelectorAll?.("select").forEach((s) => { enhance(s); syncPick(s); });
  }
  $$("select").forEach(enhance);


  function readStateHTML(state, message, retry = "") {
    const text = message || ({ empty: "暂无内容", loading: "加载中…", stale: "内容已过期", error: "加载失败" })[state];
    return `<div class="read-state" data-read-state="${state}" role="status">${esc(text)}${retry ? ` <button type="button" class="btn small" data-${retry}>重试</button>` : ""}</div>`;
  }
  let hubOfflineToast = null;
  function dismissHubOfflineToast() {
    hubOfflineToast?.remove();
    hubOfflineToast = null;
  }
  function toast(msg, kind = "") {
    if (rawHubFailure.test(msg)) msg = hubOfflineMessage;
    const offline = msg === hubOfflineMessage;
    if (offline && hubOfflineToast) return;
    if (msg === gatewayMessage) kind = "attn";
    if (kind === "attn" && $$("#toasts .attn").some(el => el.textContent === msg)) return;
    const t = document.createElement("div");
    t.className = "toast " + kind;
    t.textContent = msg;
    $("#toasts").append(t);
    if (offline) hubOfflineToast = t;
    setTimeout(() => {
      if (t === hubOfflineToast) hubOfflineToast = null;
      t.remove();
    }, kind === "attn" ? 5000 : 2600);
  }

  // ───────────────────────────── auth
  function showLogin() {
    closeSplit?.();
    liveBooted = false;
    dismissHubOfflineToast();
    resetSnapshots();
    clearClientSessionCaches();
    hubLoadSeq++;
    for (const r of remote.values()) disconnectHub(r);
    remote.clear();
    if (liveEvRetryTimer) { clearTimeout(liveEvRetryTimer); liveEvRetryTimer = 0; }
    if (liveEv) {
      const prev = liveEv;
      liveEv = null;
      try { prev.close(); } catch {}
    }
    $("#app").hidden = true;
    $("#login").hidden = false;
    setTimeout(() => $("#login-token").focus(), 50);
  }
  async function login(token) {
    const res = await fetch("/api/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ token }) });
    if (!res.ok) throw new Error("bad token");
  }
  // A name the hub shows in its device list, e.g. "iPhone · Safari".
  function deviceName() {
    const ua = navigator.userAgent;
    const dev = /iPhone/.test(ua) ? "iPhone" : /iPad/.test(ua) ? "iPad" : /Android/.test(ua) ? "Android"
      : /Macintosh/.test(ua) ? "Mac" : /Windows/.test(ua) ? "Windows" : /Linux/.test(ua) ? "Linux" : "设备";
    const br = /EdgA?\//.test(ua) ? "Edge" : /Chrome\//.test(ua) ? "Chrome" : /Firefox\//.test(ua) ? "Firefox" : /Safari\//.test(ua) ? "Safari" : "浏览器";
    return `${dev} · ${br}`;
  }
  async function pair(code) {
    const res = await fetch("/api/pair", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ code, kind: "browser", name: deviceName() }) });
    if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || "配对失败");
  }
  $("#login-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    $("#login-error").textContent = "";
    const v = $("#login-token").value.trim();
    try {
      if (/^[A-Z2-7]{8}$/i.test(v)) await pair(v); else await login(v);
      boot();
    } catch (err) { $("#login-error").textContent = /^[A-Z2-7]{8}$/i.test(v) ? err.message : "令牌不对"; }
  });
  $("#logout")?.addEventListener("click", async () => {
    await fetch("/api/logout", { method: "POST" });
    clearClientSessionCaches();
    try { sessionStorage.removeItem("collie.outbox"); sessionStorage.removeItem("collie.superDraft"); } catch {}
    location.reload();
  });

  // ───────────────────────────── live state
  let state = { ok: false, agents: [], shells: [] };
  let localState = state;     // this hub's own; state adds the other hubs'
  function tagState(s, h, online) {
    const k = h.key;
    const fix = (a) => ({ ...a, hub: k, pane_id: tagged(a.pane_id, k), machine: tagged(a.machine, k),
      workspace_id: a.workspace_id ? tagged(a.workspace_id, k) : a.workspace_id,
      // Each hub has its own Collie; only this hub's is "Collie" here.
      ...(a.name === ROUTER ? { name: "Collie · " + h.name, topic: "Collie · " + h.name } : {}) });
    const ms = s.machines && s.machines.length ? s.machines : [{ id: "", name: h.name, local: true, online: s.ok !== false }];
    const projs = (s.projects || []).map((p) => ({ ...p, id: tagged(p.id, k), machine: tagged(p.machine || "", k), hub: k }));
    return {
      agents: (s.agents || []).map(fix), shells: (s.shells || []).map(fix),
      projects: projs,
      machines: ms.map((m) => ({ ...m, hub: k, id: tagged(m.id, k), local: false,
        name: m.local ? h.name : h.name + " · " + m.name,
        online: online && (m.local ? s.ok !== false : m.online) })),
    };
  }
  function mergedState() {
    const parts = [...remote.values()].map((r) => r.state).filter(Boolean);
    if (!parts.length) return localState;
    const meta = { ...(localState.session_meta || {}) };
    for (const p of parts) Object.assign(meta, p.session_meta || {});
    return { ...localState,
      session_meta: meta,
      projects: [...(localState.projects || []), ...parts.flatMap((p) => p.projects || [])],
      agents: [...(localState.agents || []), ...parts.flatMap((p) => p.agents)],
      shells: [...(localState.shells || []), ...parts.flatMap((p) => p.shells)],
      machines: [...(localState.machines && localState.machines.length ? localState.machines : [{ id: "", name: "本机", local: true, online: localState.ok }]),
        ...parts.flatMap((p) => p.machines)] };
  }
  function setLocalState(next) { localState = next; state = mergedState(); }
  function remoteChanged() {
    const m = mergedState();
    notifyTransitions(m);
    state = m;
    sideDirty = true;
    headDirty = true;
    scheduleSuperRender();
  }
  function disconnectHub(r) {
    clearTimeout(r.gone);
    clearTimeout(r.retry);
    if (r.resyncTimer) { clearTimeout(r.resyncTimer); r.resyncTimer = 0; }
    r.resyncInFlight = false;
    const es = r.es;
    r.es = null;
    es?.close();
  }
  function connectHub(h) {
    let r = remote.get(h.key);
    if (!r) {
      r = { state: tagState({}, h, false), url: h.url, token: h.token };
      remote.set(h.key, r);
    }
    disconnectHub(r);
    const es = r.es = openES("/api/events", h);
    const current = () => remote.get(h.key) === r && r.es === es;
    const normRemoteEtag = (v) => String(v || "").trim().replace(/^W\//i, "").trim();
    // Carry the original deadline through retries so a sustained outage still goes grey.
    const markOffline = () => {
      if (!current()) return;
      r.online = false;
      r.state = tagState({ ...(r.raw || {}), agents: [], shells: [] }, h, false);
      remoteChanged();
    };
    if (r.offlineAt && r.online) r.gone = setTimeout(markOffline, Math.max(0, r.offlineAt - Date.now()));
    es.addEventListener("state", (e) => {
      if (!current()) return;
      clearTimeout(r.gone);
      r.offlineAt = 0;
      r.online = true; r.raw = JSON.parse(e.data);
      const tag = normRemoteEtag(e?.lastEventId);
      if (tag) r.etag = tag;
      r.state = tagState(r.raw, h, true);
      remoteChanged();
    });
    es.addEventListener("resync", (e) => {
      if (!current()) return;
      clearTimeout(r.gone);
      r.offlineAt = 0;
      let info = null;
      try { info = JSON.parse(e.data || "{}"); } catch {}
      if (info?.event && info.event !== "state") return;
      const wantEtag = normRemoteEtag(info?.etag || e?.lastEventId);
      if (r.online && wantEtag && r.etag === wantEtag) return;
      if (document.hidden || isLoginVisible()) return;
      const runRemoteResync = async () => {
        if (!current() || r.resyncInFlight || document.hidden || isLoginVisible()) return;
        r.resyncInFlight = true;
        r.resyncLastAt = Date.now();
        try {
          let respTag = "";
          const next = await api("/api/state", {
            hub: h,
            onResponse: (res) => {
              respTag = normRemoteEtag(res?.headers?.get?.("ETag") || res?.headers?.get?.("etag"));
            },
          });
          if (!current() || !next) return;
          r.raw = next;
          r.online = true;
          if (respTag || wantEtag) r.etag = respTag || wantEtag;
          r.state = tagState(r.raw, h, true);
          remoteChanged();
        } catch {
          // Keep SSE connection alive; do not trigger reconnect storm.
        } finally {
          r.resyncInFlight = false;
        }
      };
      const wait = Math.max(0, 1000 - (Date.now() - (r.resyncLastAt || 0)));
      if (wait > 0) {
        if (!r.resyncTimer) {
          r.resyncTimer = setTimeout(() => { r.resyncTimer = 0; void runRemoteResync(); }, wait);
        }
        return;
      }
      void runRemoteResync();
    });
    es.onerror = () => {
      if (!current()) return;
      if (!r.offlineAt) {
        r.offlineAt = Date.now() + 8000;
        r.gone = setTimeout(markOffline, 8000);
      }
      if (es.readyState === EventSource.CLOSED) {
        clearTimeout(r.retry);
        r.retry = setTimeout(() => { if (current()) connectHub(h); }, 5000);
      }
    };
  }
  let hubLoadSeq = 0;
  async function loadHubs() {
    const seq = ++hubLoadSeq;
    let next;
    try { next = (await api("/api/hubs")).hubs || []; } catch { return; }
    if (seq !== hubLoadSeq) return;
    hubs = next;
    for (const [k, r] of remote) {
      if (hubs.some((h) => h.key === k && h.url === r.url && h.token === r.token)) continue;
      disconnectHub(r);
      remote.delete(k);
      cancelLists();
      ext = ext.filter((x) => x.hub !== k);
      hist = hist.filter((x) => x.hub !== k);
    }
    for (const h of hubs) if (!remote.has(h.key)) connectHub(h);
    state = mergedState();
    renderSide();
  }
  let sup = { router: { status: "asleep" }, entries: [], workers: [], roles: [], queued: 0 };
  let prevStatus = new Map();
  let view = null;     // "collie" | "auto" | "pane" | null
  let current = null;  // pane id when view === "pane" or docked in split
  const SPLIT_MIN_W = 1200;
  let splitTarget = null; // null | { kind: "pane" | "ext", id: string, href: string }
  let splitComposerExpanded = false;
  const canSplit = () => (typeof innerWidth === "number" ? innerWidth : 0) >= SPLIT_MIN_W;
  const isSplitOpen = () => view === "collie" && !!splitTarget;
  const isPaneActive = () => view === "pane" || (view === "collie" && splitTarget?.kind === "pane");
  const isExtActive = () => view === "ext" || (view === "collie" && splitTarget?.kind === "ext");

  // ───────────────────────────── shared multi-tab SSE transport
  // Web Locks on secure origins, lease election on LAN HTTP. The Hub
  // sends full snapshots. Sequence gaps use the existing REST frame guards.
  let _sharedSseInstSeq = 0;

  function createSharedEventSource(url, onNeedResync, opts) {
    const o = opts && typeof opts === "object" ? opts : {};
    const maxBroadcastBytes = (typeof o.maxBroadcastBytes === "number" && o.maxBroadcastBytes > 0) ? o.maxBroadcastBytes : (512 * 1024);
    const eventTypes = ["ping", "super", "state", "resync"];
    const channelName = "collie:sse:index:v1";
    const leaseKey = channelName + ":lease";
    const ES = typeof EventSource === "function" ? EventSource : null;
    const CONNECTING = typeof ES?.CONNECTING === "number" ? ES.CONNECTING : 0;
    const OPEN = typeof ES?.OPEN === "number" ? ES.OPEN : 1;
    const CLOSED = typeof ES?.CLOSED === "number" ? ES.CLOSED : 2;

    if ((typeof window !== "undefined" && window.__collieDemo) || typeof BroadcastChannel !== "function") {
      return new EventSource(url);
    }

    let bc = null;
    try { bc = new BroadcastChannel(channelName); } catch { return new EventSource(url); }

    const tabId = `${Date.now().toString(36)}-${(++_sharedSseInstSeq).toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
    const bornAt = Date.now();
    // Deterministic 0..250ms stagger avoids simultaneous steal storms on freeze.
    let hash = 0;
    for (let i = 0; i < tabId.length; i++) hash = (hash * 31 + tabId.charCodeAt(i)) & 0x7fffffff;
    const probeJitterMs = (hash % 6) * 50;

    const hasWebLocks = () => (
      typeof navigator !== "undefined" && !!navigator.locks &&
      typeof navigator.locks.request === "function" &&
      (typeof window === "undefined" || window.isSecureContext !== false)
    );
    const isHidden = () => (typeof document !== "undefined" && !!document.hidden);

    const LOCK_HB_MS = 8000, FALLBACK_HB_MS = 1500, LEASE_TTL_MS = 4500;
    const CLAIM_WAIT_MS = 140, PROBE_WAIT_MS = 1000, WATCH_MS = 1000;
    const LOCK_SILENT_MS = 22000, FALLBACK_SILENT_MS = 4000;
    const HANDOVER_GRACE_MS = 2500, FORCE_DEBOUNCE_MS = 1000;
    let closed = false, frozen = false, leader = false, stealing = false;
    let mode = hasWebLocks() ? "locks" : "heartbeat";
    let readyState = CONNECTING, epoch = 0, leaderId = "";
    let lastContactAt = bornAt, lastReconnectAt = 0, seq = 0;
    let lockGen = 0, lockAbort = null, releaseLock = null, bestClaim = null, es = null;
    let hbTimer = 0, watchTimer = 0, claimTimer = 0, probeTimer = 0, handoverTimer = 0;
    const listeners = new Map();

    const safePost = (msg) => {
      if (closed || !bc) return;
      try { bc.postMessage(msg); } catch {}
    };
    const utf8ByteLen = (str, limit) => {
      if (str.length > limit) return str.length;
      if (str.length * 3 <= limit || typeof TextEncoder !== "function") return str.length;
      return new TextEncoder().encode(str).length;
    };
    const postEvOrResync = (evType, data, lid) => {
      if (closed || !bc) return;
      const nextSeq = ++seq;
      const cleanLid = lid || "";
      if (evType === "ping" || evType === "resync") {
        safePost({ t: "ev", id: tabId, ep: epoch, ev: evType, data, lid: cleanLid, seq: nextSeq });
        return;
      }
      const makeResyncMsg = (reason, byteLen) => ({
        t: "ev",
        id: tabId,
        ep: epoch,
        ev: "resync",
        data: JSON.stringify({ event: evType, reason, bytes: byteLen, limit: maxBroadcastBytes, etag: cleanLid }),
        lid: cleanLid,
        seq: nextSeq,
      });
      const byteLen = utf8ByteLen(data, maxBroadcastBytes);
      if (byteLen > maxBroadcastBytes) {
        safePost(makeResyncMsg("frame_too_large", byteLen));
        return;
      }
      try {
        bc.postMessage({ t: "ev", id: tabId, ep: epoch, ev: evType, data, lid: cleanLid, seq: nextSeq });
      } catch {
        safePost(makeResyncMsg("broadcast_error", byteLen));
      }
    };
    const readLease = () => {
      try {
        const p = typeof localStorage !== "undefined" ? JSON.parse(localStorage.getItem(leaseKey) || "null") : null;
        return p && typeof p === "object" && p.id ? p : null;
      } catch { return null; }
    };
    const writeLease = () => {
      if (mode !== "heartbeat" || !leader || closed || typeof localStorage === "undefined") return;
      try { localStorage.setItem(leaseKey, JSON.stringify({ id: tabId, ep: epoch, exp: Date.now() + LEASE_TTL_MS })); } catch {}
    };
    const clearLease = () => {
      try {
        if (typeof localStorage !== "undefined" && readLease()?.id === tabId) localStorage.removeItem(leaseKey);
      } catch {}
    };
    const emitLocal = (type, evObj) => {
      if (closed) return;
      const set = listeners.get(type);
      if (!set || !set.size) return;
      for (const fn of [...set]) {
        if (closed) return;
        try { fn(evObj); } catch {}
      }
    };
    const clearWaitTimers = () => {
      if (probeTimer) { clearTimeout(probeTimer); probeTimer = 0; }
      if (claimTimer) { clearTimeout(claimTimer); claimTimer = 0; }
      if (handoverTimer) { clearTimeout(handoverTimer); handoverTimer = 0; }
      bestClaim = null;
    };
    const closeNativeES = () => {
      if (!es) return;
      const cur = es;
      es = null;
      try { cur.onopen = null; cur.onerror = null; cur.close(); } catch {}
    };
    const abortLockWait = () => {
      if (!lockAbort) return;
      const ac = lockAbort;
      lockAbort = null;
      try { ac.abort(); } catch {}
    };
    const dropHeldLock = () => {
      if (!releaseLock) return;
      const fn = releaseLock;
      releaseLock = null;
      try { fn(); } catch {}
    };
    const releaseLeadership = (sendBye) => {
      if (hbTimer) { clearInterval(hbTimer); hbTimer = 0; }
      closeNativeES();
      if (!leader) return;
      const ep = epoch;
      leader = false;
      clearLease();
      if (sendBye) try { bc?.postMessage({ t: "bye", id: tabId, ep }); } catch {}
      dropHeldLock();
    };
    const fireOpen = () => {
      if (closed) return;
      readyState = OPEN;
      if (handoverTimer) { clearTimeout(handoverTimer); handoverTimer = 0; }
      try { handle.onopen?.({ type: "open" }); } catch {}
    };
    const fireError = (nextRs) => {
      if (closed) return;
      readyState = typeof nextRs === "number" ? nextRs : CONNECTING;
      try { handle.onerror?.({ type: "error" }); } catch {}
    };
    const postHeartbeat = () => {
      if (closed || !leader) return;
      writeLease();
      safePost({ t: "hb", id: tabId, ep: epoch, rs: readyState, seq });
    };
    const compareRank = (epA, idA, epB, idB) => (
      epA !== epB ? (epA > epB ? 1 : -1) : (idA === idB ? 0 : (idA < idB ? 1 : -1))
    );
    const compareClaim = (a, b) => (
      a.vis !== b.vis ? (a.vis > b.vis ? 1 : -1)
        : a.ts !== b.ts ? (a.ts < b.ts ? 1 : -1)
        : (a.id === b.id ? 0 : (a.id < b.id ? 1 : -1))
    );

    const openLeaderES = () => {
      if (closed || !leader) return;
      closeNativeES();
      const cur = new EventSource(url);
      es = cur;
      readyState = typeof cur.readyState === "number" ? cur.readyState : CONNECTING;

      for (const evType of eventTypes) {
        cur.addEventListener(evType, (e) => {
          if (closed || !leader || es !== cur) return;
          const data = typeof e?.data === "string" ? e.data : "";
          const lid = typeof e?.lastEventId === "string" ? e.lastEventId : "";
          emitLocal(evType, { type: evType, data, lastEventId: lid });
          if (evType === "resync" && !(listeners.get("resync")?.size)) {
            try { onNeedResync?.(); } catch {}
          }
          postEvOrResync(evType, data, lid);
        });
      }
      cur.onopen = () => {
        if (closed || !leader || es !== cur) return;
        fireOpen();
        postHeartbeat();
      };
      cur.onerror = () => {
        if (closed || !leader || es !== cur) return;
        const rs = typeof cur.readyState === "number" ? cur.readyState : CONNECTING;
        fireError(rs);
        safePost({ t: "err", id: tabId, ep: epoch, rs });
      };
    };

    const stepDown = (newLeaderId, newEpoch, leaderRs) => {
      if (closed) return;
      clearWaitTimers();
      releaseLeadership(false);
      leaderId = newLeaderId || "";
      if (newEpoch > epoch) epoch = newEpoch;
      lastContactAt = Date.now();
      if (leaderRs === OPEN && readyState !== OPEN) fireOpen();
      else if (typeof leaderRs === "number") readyState = leaderRs;
      if (mode === "locks") requestWebLock(false);
    };

    const becomeLeader = () => {
      if (closed || frozen) { dropHeldLock(); return; }
      clearWaitTimers();
      leader = true;
      seq = 0;
      epoch = Math.max(epoch, Date.now()) + 1;
      leaderId = tabId;
      lastContactAt = Date.now();
      openLeaderES();
      postHeartbeat();
      if (hbTimer) clearInterval(hbTimer);
      hbTimer = setInterval(postHeartbeat, mode === "locks" ? LOCK_HB_MS : FALLBACK_HB_MS);
    };

    const startClaim = () => {
      if (closed || frozen || leader || bestClaim) return;
      const mine = { id: tabId, vis: isHidden() ? 0 : 1, ts: bornAt };
      bestClaim = mine;
      safePost({ t: "claim", ...mine });
      claimTimer = setTimeout(() => {
        claimTimer = 0;
        const winner = bestClaim;
        bestClaim = null;
        if (closed || leader) return;
        if (winner?.id === tabId) becomeLeader();
        else lastContactAt = Date.now();
      }, CLAIM_WAIT_MS);
    };

    const probeLeader = () => {
      if (closed || frozen || leader || probeTimer || bestClaim) return;
      safePost({ t: "ping", from: tabId });
      probeTimer = setTimeout(() => {
        probeTimer = 0;
        if (closed || leader) return;
        // Only a visible tab may steal a frozen Web Lock; normal close/crash
        // releases the lock automatically to the next queued tab.
        if (mode === "locks" && hasWebLocks()) {
          if (!isHidden()) requestWebLock(true);
        } else {
          startClaim();
        }
      }, PROBE_WAIT_MS + probeJitterMs);
    };

    const enterHeartbeatMode = () => {
      if (closed || frozen) return;
      mode = "heartbeat";
      lockGen++;
      abortLockWait();
      stealing = false;
      const lease = readLease();
      if (lease && lease.id !== tabId && typeof lease.exp === "number" && lease.exp > Date.now()) {
        leaderId = lease.id;
        if (Number(lease.ep) > epoch) epoch = Number(lease.ep);
        lastContactAt = Date.now();
        probeLeader();
        return;
      }
      startClaim();
    };

    const requestWebLock = (steal) => {
      if (closed || frozen) return;
      if (!hasWebLocks()) { enterHeartbeatMode(); return; }
      if (steal) {
        if (stealing || isHidden()) return;
        stealing = true;
        abortLockWait();
      } else if (lockAbort || leader || stealing) {
        return;
      }
      // Web Locks spec forbids combining `signal` with `steal: true`.
      const g = ++lockGen;
      const ac = (!steal && typeof AbortController === "function") ? new AbortController() : null;
      if (ac) lockAbort = ac;
      const settle = () => {
        if (ac && lockAbort === ac) lockAbort = null;
        if (steal && g === lockGen) stealing = false;
      };
      const lockOpts = steal
        ? { mode: "exclusive", steal: true }
        : (ac ? { mode: "exclusive", signal: ac.signal } : { mode: "exclusive" });
      let req;
      try {
        req = navigator.locks.request(channelName, lockOpts, () => {
          settle();
          if (closed || frozen || g !== lockGen) return;
          return new Promise((resolve) => {
            releaseLock = resolve;
            becomeLeader();
          });
        });
      } catch (err) {
        settle();
        if (err?.name !== "AbortError") enterHeartbeatMode();
        return;
      }
      req?.catch?.((err) => {
        settle();
        if (closed || frozen || g !== lockGen) return;
        if (err?.name === "AbortError") {
          // Aborted by close/freeze/steal: stay in locks mode; if our held
          // lock was stolen by another tab, step down immediately.
          if (!ac?.signal.aborted && leader) stepDown("", epoch, readyState);
          return;
        }
        if (!leader) enterHeartbeatMode();
      });
    };

    // Reject stale messages from a previous leader.
    const adoptLeader = (msg, now, fromEv) => {
      const ep = Number(msg.ep) || 0, id = String(msg.id || ""), wasLeader = leader;
      if (leader) {
        if (compareRank(ep, id, epoch, tabId) > 0) stepDown(id, ep, fromEv ? OPEN : msg.rs);
        else { if (!fromEv) postHeartbeat(); return 0; }
      } else if (ep < epoch || (leaderId && compareRank(ep, id, epoch, leaderId) < 0)) {
        return 0;
      }
      const changed = wasLeader || leaderId !== id || epoch !== ep;
      clearWaitTimers();
      leaderId = id;
      if (ep > epoch) epoch = ep;
      lastContactAt = now;
      const rs = fromEv ? OPEN : msg.rs;
      if (rs === OPEN && readyState !== OPEN) fireOpen();
      else if (typeof rs === "number") readyState = rs;
      // A transport heartbeat is NOT a Hub ping. Never make a silent
      // upstream socket look healthy to the foreground watchdog.
      const missed = msg.seq > seq + (fromEv ? 1 : 0);
      if (changed || missed) onNeedResync();
      seq = msg.seq;
      return true;
    };

    bc.onmessage = (event) => {
      if (closed || frozen) return;
      const msg = event?.data;
      if (!msg || typeof msg !== "object" || msg.id === tabId) return;
      const now = Date.now();

      switch (msg.t) {
        case "hb": {
          adoptLeader(msg, now, false);
          return;
        }
        case "ev": {
          if (!adoptLeader(msg, now, true) || leader) return;
          const evType = String(msg.ev || ""), data = typeof msg.data === "string" ? msg.data : "";
          const lid = typeof msg.lid === "string" ? msg.lid : "";
          if (eventTypes.includes(evType)) {
            emitLocal(evType, { type: evType, data, lastEventId: lid });
            if (evType === "resync" && !(listeners.get("resync")?.size)) {
              try { onNeedResync?.(); } catch {}
            }
          }
          return;
        }
        case "err": {
          const ep = Number(msg.ep) || 0, id = String(msg.id || "");
          if (leader || ep < epoch || (leaderId && id !== leaderId && ep === epoch)) return;
          clearWaitTimers();
          leaderId = id;
          if (ep > epoch) epoch = ep;
          lastContactAt = now;
          fireError(typeof msg.rs === "number" ? msg.rs : CONNECTING);
          return;
        }
        case "bye": {
          if (leader || msg.ep < epoch || (leaderId && msg.id !== leaderId)) return;
          leaderId = "";
          if (probeTimer) { clearTimeout(probeTimer); probeTimer = 0; }
          // Hold current readyState during fast handover so Followers never flash offline.
          if (handoverTimer) clearTimeout(handoverTimer);
          handoverTimer = setTimeout(() => {
            handoverTimer = 0;
            if (!closed && !leader && !leaderId) fireError(CONNECTING);
          }, HANDOVER_GRACE_MS);
          if (mode === "locks") requestWebLock(false);
          else startClaim();
          return;
        }
        case "ping":
          if (leader) postHeartbeat();
          return;
        case "reconnect": {
          if (!leader) return;
          if (!msg.force && es && es.readyState !== CLOSED) { postHeartbeat(); return; }
          if ((now - lastReconnectAt) >= FORCE_DEBOUNCE_MS) {
            lastReconnectAt = now;
            openLeaderES();
          }
          return;
        }
        case "claim": {
          if (mode !== "heartbeat") return;
          if (leader) { postHeartbeat(); return; }
          if (!bestClaim) return;
          const cand = { id: String(msg.id || ""), vis: msg.vis ? 1 : 0, ts: Number(msg.ts) || now };
          const cmp = compareClaim(cand, bestClaim);
          if (cmp > 0) bestClaim = cand;
          else if (cmp < 0 && !msg.re) safePost({ t: "claim", ...bestClaim, re: 1 });
          return;
        }
      }
    };

    const onFreeze = () => {
      if (closed || frozen) return;
      frozen = true;
      lockGen++;
      stealing = false;
      readyState = CLOSED;
      if (watchTimer) { clearInterval(watchTimer); watchTimer = 0; }
      if (liveEv === handle) {
        if (sseWatchdogTimer) { clearInterval(sseWatchdogTimer); sseWatchdogTimer = 0; }
        if (liveEvRetryTimer) { clearTimeout(liveEvRetryTimer); liveEvRetryTimer = 0; }
      }
      clearWaitTimers();
      abortLockWait();
      releaseLeadership(true);
      leaderId = "";
    };
    const onResume = () => {
      if (closed || !frozen || isHidden()) return false;
      frozen = false;
      readyState = CONNECTING;
      lastContactAt = lastReconnectAt = Date.now();
      if (liveEv === handle) {
        lastSSEActivityAt = lastSSERecoverAt = lastContactAt;
        ensureSSEWatchdog();
        resetSnapshots();
        reconcileLiveSnapshot();
      }
      start();
      return true;
    };
    const bindLifecycle = typeof document !== "undefined" && typeof document.addEventListener === "function";
    if (bindLifecycle) {
      try { document.addEventListener("freeze", onFreeze); } catch {}
      try { document.addEventListener("resume", onResume); } catch {}
    }

    const handle = {
      _isShared: true,
      get isClosed() { return closed; },
      get isSuspended() { return frozen && !closed; },
      get isLeader() { return leader && !closed; },
      get isSharedFollower() { return !leader && !closed && !frozen; },
      get electionMode() { return mode; },
      get readyState() { return closed ? CLOSED : readyState; },
      suspend: onFreeze,
      resume: onResume,
      onopen: null,
      onerror: null,
      addEventListener(type, fn) {
        if (!type || typeof fn !== "function") return;
        let set = listeners.get(type);
        if (!set) { set = new Set(); listeners.set(type, set); }
        set.add(fn);
      },
      removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
      probeLeader() {
        if (closed) return;
        if (leader) { if (!es || es.readyState === CLOSED) openLeaderES(); else postHeartbeat(); return; }
        probeLeader();
      },
      forceReconnect(force = true) {
        if (closed || frozen) return;
        const now = Date.now();
        if (leader) {
          if ((now - lastReconnectAt) < FORCE_DEBOUNCE_MS && (!force || (es && es.readyState !== CLOSED))) return;
          if (!force && es && es.readyState !== CLOSED) return;
          lastReconnectAt = now;
          openLeaderES();
          return;
        }
        safePost({ t: "reconnect", from: tabId, force: !!force });
        if (force) probeLeader();
      },
      close() {
        if (closed) return;
        closed = true;
        lockGen++;
        readyState = CLOSED;
        clearWaitTimers();
        abortLockWait();
        if (watchTimer) { clearInterval(watchTimer); watchTimer = 0; }
        if (bindLifecycle) {
          try { document.removeEventListener("freeze", onFreeze); } catch {}
          try { document.removeEventListener("resume", onResume); } catch {}
        }
        releaseLeadership(true);
        if (bc) { try { bc.onmessage = null; bc.close(); } catch {} bc = null; }
        listeners.clear();
        handle.onopen = null;
        handle.onerror = null;
      },
    };

    const start = () => {
      if (closed || frozen || watchTimer) return;
      watchTimer = setInterval(() => {
        if (closed || frozen || leader || isHidden()) return;
        if (Date.now() - lastContactAt > (mode === "locks" ? LOCK_SILENT_MS : FALLBACK_SILENT_MS)) probeLeader();
      }, WATCH_MS);
      if (mode === "locks") {
        requestWebLock(false);
        // Fast-path sync when joining an existing OPEN Leader (avoid waiting 8s for hb).
        probeTimer = setTimeout(() => {
          probeTimer = 0;
          if (!closed && !leader && !leaderId) probeLeader();
        }, 25);
      } else {
        enterHeartbeatMode();
      }
    };
    if (typeof queueMicrotask === "function") queueMicrotask(start);
    else Promise.resolve().then(start);

    return handle;
  }

  const SSE_ZOMBIE_MS = 35000;
  const SSE_FOCUS_STALE_MS = 20000;
  const SSE_RECOVER_THROTTLE_MS = 3000;
  const SSE_BURST_COALESCE_MS = 500;
  const esOpenState = () => (typeof EventSource?.OPEN === "number" ? EventSource.OPEN : 1);
  const esClosedState = () => (typeof EventSource?.CLOSED === "number" ? EventSource.CLOSED : 2);
  const isLoginVisible = () => $("#login")?.hidden === false;

  const STREAM_FRAME_MS = 70;
  function createFrameScheduler(intervalMs = STREAM_FRAME_MS, onFlush) {
    let timer = 0, timerPending = false, raf = 0, rafPending = false, dirty = false, lastRunAt = 0;
    const isHidden = () => typeof document !== "undefined" && Boolean(document.hidden);
    const hasRAF = () => typeof requestAnimationFrame === "function";
    const clearTimers = () => {
      if (timer) { clearTimeout(timer); timer = 0; }
      timerPending = false;
      if (raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(raf);
      raf = 0;
      rafPending = false;
    };
    const run = () => {
      clearTimers();
      if (!dirty) return;
      dirty = false;
      lastRunAt = Date.now();
      onFlush?.();
    };
    const enqueueRAF = () => {
      rafPending = true;
      const id = requestAnimationFrame(() => {
        raf = 0;
        rafPending = false;
        run();
      });
      if (rafPending) raf = id;
    };
    const schedule = () => {
      dirty = true;
      if (isHidden()) return;
      if (!hasRAF()) { run(); return; }
      if (rafPending || timerPending) return;
      const wait = Math.max(0, intervalMs - (Date.now() - lastRunAt));
      if (wait === 0) {
        enqueueRAF();
      } else {
        timerPending = true;
        const id = setTimeout(() => {
          timer = 0;
          timerPending = false;
          if (isHidden()) return;
          if (hasRAF()) enqueueRAF();
          else run();
        }, wait);
        if (timerPending) timer = id;
      }
    };
    const flushOnVisible = () => {
      if (!dirty || isHidden()) return;
      clearTimers();
      if (!hasRAF()) { run(); return; }
      enqueueRAF();
    };
    const cancel = () => {
      clearTimers();
      dirty = false;
    };
    return { schedule, flushOnVisible, cancel, isDirty: () => dirty };
  }

  let headDirty = false;
  let sideDirty = false;
  let liveEv = null;
  let liveEvRetryTimer = 0;
  let liveBooted = false;
  let lastSSEActivityAt = 0;
  let lastHiddenAt = 0;
  let lastSSERecoverAt = 0;
  let sseWatchdogTimer = 0;
  // A connection owns its requests. A newer REST read or SSE frame invalidates
  // only its own domain, even when another snapshot is still on the wire.
  const frames = { super: 0, state: 0, ext: 0, hist: 0 };
  const normEtag = (v) => String(v || "").trim().replace(/^W\//i, "").trim();
  const liveSnapshotEtags = { super: "", state: "" };
  const RESYNC_MIN_GAP_MS = 1000;
  const RESYNC_MAX_BACKOFF_MS = 15000;
  const RESYNC_SAME_ETAG_COOLDOWN_MS = 5000;
  const makeResyncDomain = () => ({ inFlight: false, timer: 0, lastAt: 0, failStreak: 0, lastAppliedEtag: "", pending: null, deferredHidden: false, deferredEtag: "" });
  const resyncState = { super: makeResyncDomain(), state: makeResyncDomain() };
  function clearResyncState({ resetApplied = false } = {}) {
    for (const domain of ["super", "state"]) {
      const st = resyncState[domain];
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
      st.pending = null;
      st.deferredHidden = false;
      st.deferredEtag = "";
      st.failStreak = 0;
      if (resetApplied) {
        st.lastAppliedEtag = "";
        st.lastAt = 0;
      }
    }
  }
  let generation = new AbortController();
  function resetSnapshots() {
    generation.abort();
    generation = new AbortController();
    clearResyncState();
    cancelLists();
  }
  async function readSnapshot(domain) {
    const frame = ++frames[domain];
    const { signal } = generation;
    const data = await api(domain === "super" ? "/api/super?workers=index" : "/api/state", {
      signal,
      onResponse: (res) => {
        const tag = normEtag(res?.headers?.get?.("ETag") || res?.headers?.get?.("etag") || "");
        if (tag && !signal.aborted && frame === frames[domain]) liveSnapshotEtags[domain] = tag;
      },
    });
    if (signal.aborted || frame !== frames[domain]) return false;
    if (domain === "super") {
      sup = normSup(data);
      scheduleSuperRender();
    } else {
      setLocalState(data);
    }
    return true;
  }
  async function refreshSnapshot(domain, opts) {
    let ok = false;
    try {
      ok = await readSnapshot(domain);
    } catch (err) {
      if (opts?.rethrow) throw err;
      return false;
    }
    if (!ok || isLoginVisible()) return false;
    if (domain === "state") {
      notifyTransitions(state);
      headDirty = true;
    }
    scheduleSuperRender();
    return true;
  }
  function isResyncAlreadySynced(domain, wantEtag) {
    if (!wantEtag) return false;
    if (liveSnapshotEtags[domain] === wantEtag) return true;
    const st = resyncState[domain];
    return st.lastAppliedEtag === wantEtag && st.lastAt > 0 && (Date.now() - st.lastAt) < RESYNC_SAME_ETAG_COOLDOWN_MS;
  }
  async function runDomainResync(domain, wantEtag) {
    const st = resyncState[domain];
    if (!st || !liveEv || liveEv.isSuspended || isLoginVisible()) return;
    if (document.hidden) {
      st.deferredHidden = true;
      st.deferredEtag = wantEtag;
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
      return;
    }
    if (isResyncAlreadySynced(domain, wantEtag)) return;
    if (st.inFlight) {
      st.pending = { etag: wantEtag };
      return;
    }
    st.inFlight = true;
    st.lastAt = Date.now();
    let ok = false;
    try {
      await refreshSnapshot(domain, { rethrow: true });
      ok = true;
    } catch {
      st.failStreak = Math.min(st.failStreak + 1, 4);
    } finally {
      st.inFlight = false;
      if (ok) {
        st.failStreak = 0;
        if (wantEtag) st.lastAppliedEtag = wantEtag;
      }
      if (st.pending && liveEv && !liveEv.isSuspended && !isLoginVisible()) {
        const next = st.pending;
        st.pending = null;
        if (document.hidden) {
          st.deferredHidden = true;
          st.deferredEtag = next.etag;
        } else if (!isResyncAlreadySynced(domain, next.etag)) {
          scheduleDomainResync(domain, next.etag);
        }
      }
    }
  }
  function scheduleDomainResync(domain, rawEtag) {
    const st = resyncState[domain];
    if (!st || !liveEv || liveEv.isSuspended || isLoginVisible()) return;
    const want = normEtag(rawEtag);
    if (document.hidden) {
      st.deferredHidden = true;
      st.deferredEtag = want;
      if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
      return;
    }
    if (isResyncAlreadySynced(domain, want)) return;
    if (st.inFlight) {
      st.pending = { etag: want };
      return;
    }
    const minGap = st.failStreak > 0 ? Math.min(RESYNC_MAX_BACKOFF_MS, 1500 * Math.pow(2, st.failStreak - 1)) : RESYNC_MIN_GAP_MS;
    const elapsed = st.lastAt > 0 ? (Date.now() - st.lastAt) : minGap;
    if (elapsed < minGap) {
      st.pending = { etag: want };
      if (!st.timer) {
        st.timer = setTimeout(() => {
          st.timer = 0;
          const next = st.pending;
          st.pending = null;
          if (next) void runDomainResync(domain, next.etag);
        }, minGap - elapsed);
      }
      return;
    }
    if (st.timer) { clearTimeout(st.timer); st.timer = 0; }
    void runDomainResync(domain, want);
  }
  function scheduleSnapshotResync(target, etag) {
    if (target === "super" || target === "state") {
      scheduleDomainResync(target, etag);
      return;
    }
    scheduleDomainResync("super", "");
    scheduleDomainResync("state", "");
  }
  function flushDeferredResyncs() {
    if (document.hidden || !liveBooted || isLoginVisible()) return;
    for (const domain of ["super", "state"]) {
      const st = resyncState[domain];
      if (!st.deferredHidden) continue;
      const etag = st.deferredEtag;
      st.deferredHidden = false;
      st.deferredEtag = "";
      scheduleDomainResync(domain, etag);
    }
  }
  const SSE_FALLBACK_DELAY_MS = 300;
  const snapshotWaiters = { super: new Set(), state: new Set() };
  const sseFrameGen = { super: null, state: null };
  function settleSnapshotWaiters(domain, value = true) {
    const waiters = snapshotWaiters[domain];
    if (!waiters?.size) return;
    const list = [...waiters];
    waiters.clear();
    for (const fn of list) fn(value);
  }
  function waitSnapshotOrFallback(domain, delayMs = SSE_FALLBACK_DELAY_MS) {
    if (sseFrameGen[domain] === generation) return Promise.resolve(true);
    if (delayMs <= 0) return refreshSnapshot(domain);
    const startFrame = frames[domain];
    const gen = generation;
    const { signal } = gen;
    return new Promise((resolve) => {
      let settled = false;
      let timer = 0;
      const cleanup = () => {
        if (timer) { clearTimeout(timer); timer = 0; }
        snapshotWaiters[domain].delete(onArrived);
        signal.removeEventListener?.("abort", onAbort);
      };
      const done = (val) => {
        if (settled) return;
        settled = true;
        cleanup();
        resolve(val);
      };
      const onArrived = (val) => done(val);
      const onAbort = () => done(false);
      snapshotWaiters[domain].add(onArrived);
      signal.addEventListener?.("abort", onAbort, { once: true });
      timer = setTimeout(() => {
        timer = 0;
        if (settled) return;
        cleanup();
        if (signal.aborted || isLoginVisible() || gen !== generation || frames[domain] !== startFrame) {
          settled = true;
          resolve(sseFrameGen[domain] === generation);
          return;
        }
        settled = true;
        Promise.resolve(refreshSnapshot(domain)).then(resolve, () => resolve(false));
      }, delayMs);
    });
  }
  function reconcileLiveSnapshot({ deferMs = SSE_FALLBACK_DELAY_MS } = {}) {
    waitSnapshotOrFallback("super", deferMs);
    waitSnapshotOrFallback("state", deferMs);
    loadExternal();
    loadHistory();
  }

  function recoverSSE(reason, { force = false } = {}) {
    if (!liveBooted || liveEv?.isSuspended || isLoginVisible()) return false;
    const now = Date.now();
    if (!force && now - lastSSERecoverAt < SSE_RECOVER_THROTTLE_MS) return false;
    // Coalesce rapid resume event bursts (pageshow + visibilitychange + focus + online)
    // so only a single SSE connection is created.
    if (now - lastSSERecoverAt < SSE_BURST_COALESCE_MS) return false;
    lastSSERecoverAt = now;
    if (liveEv?._isShared) {
      resetSnapshots();
      // A healthy leader need not reconnect just because a follower woke.
      if (liveEv.isSharedFollower && (reason === "visible" || reason === "focus")) liveEv.probeLeader();
      else liveEv.forceReconnect();
    } else connect();
    reconcileLiveSnapshot();
    return true;
  }

  function ensureSSEWatchdog() {
    if (sseWatchdogTimer) return;
    sseWatchdogTimer = setInterval(() => {
      if (document.hidden || !liveBooted || isLoginVisible()) return;
      const evDead = !liveEv || liveEv.readyState === esClosedState();
      const evZombie = lastSSEActivityAt > 0 && (Date.now() - lastSSEActivityAt) > SSE_ZOMBIE_MS;
      if (evDead || evZombie) {
        recoverSSE("watchdog", { force: true });
      }
    }, 15000);
  }

  function connect() {
    resetSnapshots();
    clearResyncState({ resetApplied: true });
    if (liveEvRetryTimer) { clearTimeout(liveEvRetryTimer); liveEvRetryTimer = 0; }
    if (liveEv) {
      const prev = liveEv;
      liveEv = null;
      try { prev.close(); } catch {}
    }
    const ev = createSharedEventSource("/api/events?workers=index", () => {
      if (ev !== liveEv || isLoginVisible()) return;
      refreshSnapshot("super");
      refreshSnapshot("state");
    });
    const touchSSE = () => {
      if (ev !== liveEv) return false;
      lastSSEActivityAt = Date.now();
      return true;
    };
    ev.addEventListener("ping", () => { touchSSE(); });
    ev.addEventListener("resync", (e) => {
      if (!touchSSE()) return;
      let info = null;
      try { info = JSON.parse(e.data || "{}"); } catch {}
      const target = typeof info?.event === "string" ? info.event : "";
      const etag = String(info?.etag || e.lastEventId || "");
      scheduleSnapshotResync(target, etag);
    });
    ev.addEventListener("super", (e) => {
      if (!touchSSE()) return;
      frames.super++;
      sseFrameGen.super = generation;
      const tag = normEtag(e?.lastEventId);
      if (tag) liveSnapshotEtags.super = tag;
      resyncState.super.deferredHidden = false;
      resyncState.super.deferredEtag = "";
      sup = normSup(JSON.parse(e.data));
      scheduleSuperRender();
      settleSnapshotWaiters("super", true);
    });
    ev.addEventListener("state", (e) => {
      if (!touchSSE()) return;
      frames.state++;
      sseFrameGen.state = generation;
      const tag = normEtag(e?.lastEventId);
      if (tag) liveSnapshotEtags.state = tag;
      resyncState.state.deferredHidden = false;
      resyncState.state.deferredEtag = "";
      localState = JSON.parse(e.data);
      const next = mergedState();
      notifyTransitions(next);
      state = next;
      headDirty = true;
      scheduleSuperRender();
      settleSnapshotWaiters("state", true);
    });
    ev.onopen = () => {
      if (ev !== liveEv) return;
      lastSSEActivityAt = Date.now();
      $("#conn").className = "conn on";
      dismissHubOfflineToast();
      retryBrokenThumbs();
      if (view === "collie") scheduleSuperRender();
    };
    ev.onerror = async () => {
      if (ev !== liveEv) return;
      $("#conn").className = "conn off";
      if (view === "collie") scheduleSuperRender();
      try { await api("/api/session"); } catch (err) {
        if (ev === liveEv && (err.gatewayAuth || err.transient)) toast(err.message);
      }
      // A restart can answer with an error status, which closes the stream
      // for good; open a new one or the page silently goes stale.
      if (!ev.isSuspended && !ev.isSharedFollower && ev.readyState === esClosedState() && liveEv === ev && !liveEvRetryTimer) {
        liveEvRetryTimer = setTimeout(() => {
          liveEvRetryTimer = 0;
          if (liveEv === ev && !isLoginVisible() && ev.readyState === esClosedState()) recoverSSE("closed", { force: true });
        }, 2000);
      }
    };
    liveEv = ev;
    liveBooted = true;
    lastSSEActivityAt = Date.now();
    if (document.hidden && navigator.standalone && ev._isShared) ev.suspend();
    else ensureSSEWatchdog();
  }

  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      cancelLists();
      lastHiddenAt = Date.now();
      if (navigator.standalone) liveEv?.suspend?.();
      return;
    }
    const now = Date.now();
    retryBrokenThumbs();
    if (!isLoginVisible() && typeof flushForegroundDirty === "function") flushForegroundDirty();
    const hiddenMs = lastHiddenAt > 0 ? (now - lastHiddenAt) : 0;
    lastHiddenAt = 0;
    if (!isLoginVisible() && typeof recoverExtStream === "function") {
      recoverExtStream("visible", { force: hiddenMs >= SSE_FOCUS_STALE_MS });
    }
    if (!liveBooted || isLoginVisible() || liveEv?.resume?.()) return;
    const quietMs = lastSSEActivityAt > 0 ? (now - lastSSEActivityAt) : 0;
    const evNotOpen = !liveEv || liveEv.readyState !== esOpenState();
    const evStale = evNotOpen || hiddenMs >= SSE_FOCUS_STALE_MS || quietMs >= SSE_FOCUS_STALE_MS;
    if (evStale) {
      if (recoverSSE("visible")) return;
    }
    flushDeferredResyncs();
    loadExternal();
    loadHistory();
  });
  addEventListener("pagehide", () => liveEv?.suspend?.());
  addEventListener("pageshow", (e) => {
    if (document.hidden || isLoginVisible()) return;
    if (typeof flushForegroundDirty === "function") flushForegroundDirty();
    if (typeof recoverExtStream === "function") recoverExtStream("pageshow", { force: !!e?.persisted });
    if (!liveBooted || liveEv?.resume?.()) return;
    if (e?.persisted) {
      // Unconditionally recycle liveEv on bfcache restore: mobile WebKit/CriOS
      // can report readyState === OPEN on a dead half-open TCP socket.
      recoverSSE("pageshow", { force: true });
      return;
    }
    const quietMs = lastSSEActivityAt > 0 ? (Date.now() - lastSSEActivityAt) : 0;
    const evNotOpen = !liveEv || liveEv.readyState !== esOpenState();
    if (evNotOpen || quietMs >= SSE_FOCUS_STALE_MS) {
      recoverSSE("pageshow");
      return;
    }
    flushDeferredResyncs();
  });
  addEventListener("online", () => {
    if (document.hidden || isLoginVisible()) return;
    retryBrokenThumbs();
    if (typeof recoverExtStream === "function") recoverExtStream("online", { force: true });
    if (!liveBooted) return;
    // Unconditionally recycle liveEv on network transitions (Wi-Fi <-> cellular).
    recoverSSE("online", { force: true });
  });
  addEventListener("focus", () => {
    if (document.hidden || isLoginVisible()) return;
    if (typeof recoverExtStream === "function") recoverExtStream("focus");
    if (!liveBooted) return;
    const now = Date.now();
    const evNotOpen = !liveEv || liveEv.readyState !== esOpenState();
    const evQuiet = lastSSEActivityAt > 0 && (now - lastSSEActivityAt) >= SSE_FOCUS_STALE_MS;
    if (evNotOpen || evQuiet) {
      recoverSSE("focus");
    }
  });

  // A finished agent you have open here has been seen: the hub then shows
  // it as idle everywhere.
  const seenAt = new Map();
  function markSeen(v) {
    if (!v || document.hidden || Date.now() - (seenAt.get(v.pane_id) || 0) < 3000) return;
    if (v.status !== "done" && !(v.kind === "codex" && v.session)) return;
    seenAt.set(v.pane_id, Date.now());
    api("/api/seen", { body: { pane: v.pane_id, kind: v.kind || "", machine: v.machine || "", session: v.session || "" } }).catch(() => {});
  }
  function markExtSeen(e) {
    if (!e || e.kind !== "codex" || !e.session || document.hidden) return;
    if (e.live && e.status === "working") return;
    const key = "x:" + e.id;
    if (Date.now() - (seenAt.get(key) || 0) < 3000) return;
    seenAt.set(key, Date.now());
    api("/api/seen", { body: { kind: e.kind, machine: e.machine || "", session: e.session } }).catch(() => {});
  }
  document.addEventListener("visibilitychange", () => {
    if (isPaneActive() && find(current)) markSeen(find(current));
    if (isExtActive() && extCur && !extCur.startsWith("h:")) markExtSeen(ext.find((x) => x.id === extCur));
  });

  const hasAndroidNotify = () => typeof window.CollieAndroid?.notify === "function";

  async function allowNotifications() {
    if (localHost?.notify || hasAndroidNotify()) return true;
    if (!window.Notification) return false;
    return Notification.permission === "granted" ||
      (Notification.permission === "default" && await Notification.requestPermission() === "granted");
  }

  async function deliverNotification(title, body, hash, tag) {
    if (localHost?.notify) {
      const res = await fetch("/_local/notify", {
        method: "POST", credentials: "same-origin", redirect: "error",
        headers: { "Content-Type": "application/json", "X-Collie-Local": "1", ...desktopHeaders() },
        body: JSON.stringify({ title, body, hash, tag }),
      });
      if (!res.ok) throw new Error("Windows 桌面通知发送失败");
      return;
    }
    if (hasAndroidNotify()) {
      if (window.CollieAndroid.notify(String(title || ""), String(body || ""), String(hash || "#/collie"), String(tag || "")) === false) {
        throw new Error("Android 通知未开启，请在系统设置允许通知");
      }
      return;
    }
    if (window.Notification?.permission !== "granted") throw new Error("浏览器没有允许通知");
    const n = new Notification(title, { body, icon: "/icon.svg", tag });
    n.onclick = () => { window.focus(); location.hash = hash; n.close(); };
  }

  const notificationAway = () => document.hidden || !document.hasFocus();
  const recentAlerts = new Map();
  async function backgroundNotification(title, body, hash, tag, dedupKey) {
    if (!notificationAway() || !prefs.notify() || liveEv?.isSharedFollower) return;
    // The same failure can arrive through a worker, a pane and a chat event.
    if (dedupKey) {
      const now = Date.now();
      for (const [key, at] of recentAlerts) if (now - at >= 5000) recentAlerts.delete(key);
      if (recentAlerts.has(dedupKey)) return;
      recentAlerts.set(dedupKey, now);
    }
    if (localHostPromise) await localHostPromise;
    if (notificationAway() && prefs.notify()) {
      await deliverNotification(title, body, hash, tag).catch(() => {});
    }
  }

  const failedStatus = (s) => s === "failed" || s === "error";
  const alertKind = (s) => failedStatus(s) ? "error" : s === "blocked" ? "blocked" : "";
  const paneHash = (id) => "#/p/" + encodeURIComponent(id);
  const notificationSummary = (text) => Array.from(String(text || "").trim().replace(/\s+/g, " ")).slice(0, 80).join("");
  let lastEntrySeq = null;
  function notifySuper(next) {
    // State.nextID assigns e<sequence>. Advance even while focused/disabled so
    // reconnects, older pages, edits and repeated full snapshots stay silent.
    const baseline = lastEntrySeq;
    lastEntrySeq ??= 0;
    let reply;
    const alerts = new Map();
    for (const e of next.entries) {
      const seq = /^e\d+$/.test(e.id) ? Number(e.id.slice(1)) : 0;
      if (seq <= lastEntrySeq) continue;
      lastEntrySeq = seq;
      if (baseline === null || e.interim) continue;
      if (e.role === "collie") reply = e;
      else if (e.role === "event" && alertKind(e.tone)) {
        alerts.set(e.ref || ROUTER, { kind: alertKind(e.tone), text: e.text });
      }
    }
    if (baseline === null) return;
    const statusChange = (name, before, after) => {
      const kind = alertKind(after);
      if (before && kind && kind !== alertKind(before) && !alerts.has(name)) alerts.set(name, { kind });
    };
    statusChange(ROUTER, sup.router.status, next.router.status);
    const previous = new Map(sup.workers.map(w => [w.name, w.status]));
    for (const w of next.workers) statusChange(w.name, previous.get(w.name), w.status);
    if (reply) {
      const decision = reply.options?.length || reply.check;
      if (decision && alerts.get(ROUTER)?.kind === "blocked") alerts.delete(ROUTER);
      backgroundNotification(decision ? "Collie 需要你确认" : "Collie 新回复",
        notificationSummary(reply.text) || "点击查看回复", "#/collie", "collie-reply");
    }
    for (const [name, { kind, text }] of alerts) {
      const pane = name !== ROUTER && next.workers.find(w => w.name === name)?.pane_id;
      const label = name === ROUTER ? "Collie" : name;
      backgroundNotification(kind === "blocked" ? "Collie 需要你确认" : "Collie 执行失败",
        notificationSummary(text) || label + (kind === "blocked" ? " 需要你确认" : " 执行失败"),
        pane ? paneHash(pane) : "#/collie", name, kind + ":" + name);
    }
  }

  function notifyTransitions(next) {
    for (const a of next.agents) {
      const before = prevStatus.get(a.pane_id);
      if (before && before !== a.status) {
        if (a.status === "blocked") ping(`${title(a)} 需要你确认`, a, "attn");
        else if (failedStatus(a.status) && !failedStatus(before)) ping(`${title(a)} 执行失败`, a, "attn");
        else if (before === "working" && (a.status === "done" || a.status === "idle") && !isWorker(a.name) && a.name !== ROUTER) {
          ping(`${title(a)} 完成了`, a);
        }
      }
    }
    prevStatus = new Map(next.agents.map((a) => [a.pane_id, a.status]));
  }

  function ping(msg, a, kind) {
    if (a.pane_id !== current || notificationAway()) {
      toast(msg, kind);
      const key = a.hub ? a.pane_id : a.name || a.pane_id;
      backgroundNotification("Collie", msg, a.name === ROUTER ? "#/collie" : paneHash(a.pane_id),
        a.pane_id, alertKind(a.status) + ":" + key);
    }
  }

  // Tell the hub whether a page of Collie is actively in front of you: it holds
  // back notifications while you are looking, and pushes as soon as you switch away.
  let awayTimer = null;
  const seen = () => {
    clearTimeout(awayTimer);
    if (!document.hidden && document.hasFocus()) {
      api("/api/super/seen", { body: { url: location.origin, away: false } }).catch(() => {});
    } else {
      awayTimer = setTimeout(() => {
        if (document.hidden || !document.hasFocus()) {
          api("/api/super/seen", { body: { url: location.origin, away: true } }).catch(() => {});
        }
      }, 1500);
    }
  };
  setInterval(() => { if (!document.hidden && document.hasFocus()) seen(); }, 30e3);
  document.addEventListener("visibilitychange", seen);
  addEventListener("focus", seen);
  addEventListener("blur", seen);

  function normSup(s) {
    s.hasPending = Array.isArray(s.pending);
    s.entries ||= []; s.workers ||= []; s.pending ||= []; s.roles = Array.isArray(s.roles) ? s.roles : []; s.router ||= { status: "asleep" };
    notifySuper(s);
    onSuperNotebookSync?.(s);
    return s;
  }
  const workerActive = (w) => Boolean(w && !w.ended && !w.stopped);
  const isStructuredWorker = (w) => Boolean(w && w.driver && w.driver !== "legacy" && w.driver !== "rpc");
  const workerExtId = (w) => {
    if (!w || !w.session) return "";
    const prefix = (w.driver === "acp" || (!w.driver && (w.kind === "agy" || w.kind === "antigravity"))) ? "ag-cli-" : "cx-";
    const local = prefix + w.session;
    return w.machine ? `${local}@${w.machine}` : local;
  };
  function workerMatchesExt(w, e) {
    if (!w || !e) return false;
    if ((w.machine || "") !== (e.machine || "")) return false;
    const wck = canonSessKey(w.kind, w.machine, w.session);
    const eck = canonSessKey(e.kind, e.machine, e.session);
    if (wck && eck && wck === eck) return true;
    const wxid = workerExtId(w);
    if (wxid && e.id === wxid) return true;
    if (w.handle_id && (e.id === w.handle_id || e.session === w.handle_id || e.handle_id === w.handle_id)) return true;
    if (w.name && (!w.kind || !e.kind || normSessKind(w.kind) === normSessKind(e.kind)) && (e.name === w.name || e.title === w.name)) return true;
    return false;
  }
  const isWorker = (name) => sup.workers.some((w) => w.name === name && workerActive(w));
  function workerSessionHref(w) {
    const rw = typeof resolveWorker === "function" ? resolveWorker(w) : w;
    if (!rw) return "";
    if (typeof ext !== "undefined" && Array.isArray(ext)) {
      const matched = ext.find((e) => workerMatchesExt(rw, e));
      if (matched?.id) return "#/x/" + encodeURIComponent(matched.id);
    }
    const xid = (isStructuredWorker(rw) || Boolean(rw.session && (rw.kind === "codex" || rw.kind === "agy" || rw.kind === "antigravity"))) && workerExtId(rw);
    if (xid) return "#/x/" + encodeURIComponent(xid);
    if (rw.pane_id && (state.agents || []).some((a) => a.pane_id === rw.pane_id)) {
      return "#/p/" + encodeURIComponent(rw.pane_id);
    }
    return "";
  }
  function workerHref(name, at = null) {
    if (!name) return "";
    const workers = sup.workers || [];
    const activeW = workers.find((x) => x.name === name && workerActive(x));
    if (activeW) {
      const href = workerSessionHref(activeW);
      if (href) return href;
    }
    const pane = (state.agents || []).find((a) => a.name === name)?.pane_id;
    if (pane) return "#/p/" + encodeURIComponent(pane);
    const ended = workers.filter((x) => x.name === name && !workerActive(x));
    if (!ended.length) return "";
    const targetMs = at ? +new Date(at) : 0;
    const stampOf = (w) => +new Date(w.ended_at || w.updated_at || w.created_at || 0) || 0;
    const ordered = ended.map((w, idx) => {
      const startMs = +new Date(w.created_at || 0) || 0;
      const endMs = +new Date(w.ended_at || w.updated_at || 0) || startMs;
      let score = 0;
      if (targetMs > 0 && (startMs > 0 || endMs > 0)) {
        const inWindow = startMs > 0 && endMs >= startMs && targetMs >= startMs - 60e3 && targetMs <= endMs + 60e3;
        const dist = inWindow ? 0 : Math.min(startMs ? Math.abs(targetMs - startMs) : Infinity, endMs ? Math.abs(targetMs - endMs) : Infinity);
        score = (inWindow ? 0 : 1e15) + dist;
      } else {
        score = -(stampOf(w) || idx);
      }
      return { w, score, idx };
    }).sort((a, b) => a.score - b.score || b.idx - a.idx);
    for (const { w } of ordered) {
      const href = workerSessionHref(w);
      if (href) return href;
    }
    return "";
  }
  // A worker's status as the sidebar shows it (which knows when it waits on
  // background work), else as Collie last saw it.
  const workerStatus = (w) => {
    if (!w) return "";
    if (workerActive(w) && w.machine_offline) return "offline";
    if (workerActive(w) && (!isStructuredWorker(w) || w.pane_id)) {
      const a = state.agents.find((x) => (w.pane_id && x.pane_id === w.pane_id) || (x.name === w.name && (x.machine || "") === (w.machine || "")));
      if (a?.status) return a.status;
    }
    return w.status;
  };
  const workerBusy = (w) => workerActive(w) && ["working", "starting", "waiting"].includes(workerStatus(w));
  const find = (id) => state.agents.find((a) => a.pane_id === id) || state.shells.find((a) => a.pane_id === id);
  // What to call an agent: the session's own title; a handle like "agy-1" says
  // nothing, so until there's a title use the folder it works in.
  const autoName = (n) => /^(claude|codex|agy|antigravity|gemini|pi)-[0-9a-f]+$/i.test(n || "");
  const base = (p) => cleanPath(p).replace(/[\\/]+$/, "").split(/[\\/]/).pop() || "~";
  // A cloud Hub with no local agents installed is a pure relay server:
  // don't count it as a runnable computer or offer it as an agent execution target.
  const isAgentlessHub = (m) => !!(m?.local && !m.online && Array.isArray(m.agents) && m.agents.length === 0);
  const runnableMachines = (keepId = "") => (state.machines || [{ id: "", name: "本机", local: true, online: state.ok }]).filter((m) => {
    if (m.hub) return false;
    if (m.id === keepId && (!isAgentlessHub(m) || !(state.machines || []).some((x) => !x.local))) return true;
    return m.local ? !isAgentlessHub(m) && m.online !== false : m.online;
  });
  // When no workstation has been explicitly selected yet and personal computers
  // (Mac / Win / Linux nodes) are connected, prefer an online workstation over a
  // cloud relay Hub (/root).
  function preferredWorkMachine(explicitId = "") {
    if (explicitId) return explicitId;
    const remotes = (state.machines || []).filter((m) => !m.local && !m.hub && m.online);
    if (!remotes.length) return "";
    const routerM = sup.router?.machine || "";
    if (routerM && remotes.some((m) => m.id === routerM)) return routerM;
    return remotes[0].id;
  }
  const normSessKind = (k) => (k === "antigravity" ? "agy" : (k || "").toLowerCase());
  const canonSessKey = (kind, machine, session) => session ? `s:${normSessKind(kind)}:${machine || ""}:${session}` : "";
  function getSessMeta(kind, machine, session, fallbackKey) {
    const map = state.session_meta || {};
    const ck = canonSessKey(kind, machine, session);
    const cm = ck && map[ck], fm = fallbackKey && map[fallbackKey];
    if (cm && fm) return { ...fm, ...cm, project_id: cm.project_id || fm.project_id || "" };
    return cm || fm || null;
  }
  function canonMachinePath(rawPath, machineId) {
    let s = cleanPath(rawPath).trim();
    if (!s) return "";
    const m = (state.machines || []).find((x) => (x.id || "") === (machineId || ""));
    const home = cleanPath(m?.home || "").replace(/\\/g, "/").replace(/\/+$/, "");
    s = s.replace(/\\/g, "/");
    if (home && (s === "~" || s.startsWith("~/"))) {
      s = home + s.slice(1);
    }
    if (s.length > 1 && !/^[A-Za-z]:\/$/.test(s)) s = s.replace(/\/+$/, "");
    const isWin = /^windows/i.test(m?.os || "") || /^[A-Za-z]:/.test(s);
    return isWin ? s.toLowerCase() : s;
  }
  function projectOfSession(kind, machine, session, cwd, fallbackKey) {
    const projs = state.projects || [];
    if (!projs.length) return null;
    const meta = getSessMeta(kind, machine, session, fallbackKey);
    if (meta?.project_id === "-") return null;
    if (meta?.project_id) {
      const explicit = projs.find((p) => p.id === meta.project_id && (p.machine || "") === (machine || ""));
      if (explicit) return explicit;
    }
    const mId = machine || "";
    const sp = canonMachinePath(cwd, mId);
    if (!sp) return null;
    const hp = canonMachinePath("~", mId);
    let best = null, bestLen = -1;
    for (const p of projs) {
      if ((p.machine || "") !== mId) continue;
      const candidates = [p.cwd, ...(Array.isArray(p.roots) ? p.roots : [])].filter(Boolean);
      for (const cand of candidates) {
        const pp = canonMachinePath(cand, mId);
        if (!pp) continue;
        const isRootLike = pp === "/" || pp === hp || /^[a-z]:\/?$/i.test(pp);
        let matched = isRootLike ? sp === pp : (sp === pp || sp.startsWith(pp + "/"));
        if (!matched && pp.startsWith("~/")) {
          const rel = pp.slice(1); // "/documents/chatgpt/sfd-net 2"
          const mHome = /^([a-z]:\/users\/[^/]+|\/users\/[^/]+|\/home\/[^/]+|\/root)(\/.*|$)/i.exec(sp);
          if (mHome) {
            const tail = mHome[2] || "";
            matched = tail === rel || tail.startsWith(rel + "/");
          }
        }
        if (matched && pp.length > bestLen) {
          best = p;
          bestLen = pp.length;
        }
      }
    }
    return best;
  }
  const MORE_ICO = '<svg viewBox="0 0 24 24"><circle cx="5" cy="12" r="1.4"/><circle cx="12" cy="12" r="1.4"/><circle cx="19" cy="12" r="1.4"/></svg>';
  const CHEV_RIGHT_ICO = '<svg viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg>';

  function title(v) {
    if (!v) return "";
    if (v.name === ROUTER) return "Collie";
    const meta = getSessMeta(v.kind, v.machine, v.session, "p:" + v.pane_id);
    if (meta?.title) return meta.title;
    if (isWorker(v.name)) return v.name;
    return v.topic || (v.name && !autoName(v.name) ? v.name : base(tilde(v.cwd))) || v.pane_id;
  }


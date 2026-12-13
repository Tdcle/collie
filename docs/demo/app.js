/* Collie — web console + super-agent. No build step, no framework. */
(() => {
  "use strict";

  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => [...el.querySelectorAll(s)];
  const store = {
    get(k, d) { try { const v = localStorage.getItem("collie." + k); return v == null ? d : JSON.parse(v); } catch { return d; } },
    set(k, v) { try { localStorage.setItem("collie." + k, JSON.stringify(v)); } catch {} },
  };
  const narrow = () => matchMedia("(max-width: 760px)").matches;
  const AGENT_LABEL = { claude: "Claude Code", codex: "Codex", agy: "Antigravity", pi: "Pi" };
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
    claude: '<svg viewBox="0 0 24 24"><path d="M12 2.9v5.9M12 15.2v5.9M3.35 9.19l5.61 1.82M15.04 12.99l5.61 1.82M6.65 19.36l3.47-4.77M13.88 9.41l3.47-4.77M17.35 19.36l-3.47-4.77M10.12 9.41 6.65 4.64M3.35 14.81l5.61-1.82M15.04 11.01l5.61-1.82"/></svg>',
    codex: '<svg viewBox="0 0 24 24"><path d="M12 2.9 19.88 7.45v9.1L12 21.1 4.12 16.55v-9.1Z"/><path d="M12 8.2 15.29 10.1v3.8L12 15.8 8.71 13.9v-3.8Z"/><path d="M12 8.2 19.88 7.45M15.29 10.1 19.88 16.55M15.29 13.9 12 21.1M8.71 13.9 4.12 16.55M8.71 10.1 4.12 7.45M12 8.2V2.9"/></svg>',
    agy: '<svg viewBox="0 0 24 24"><path d="M12 3.4C15.1 3.4 17.1 12.8 19.9 17.9c.65 1.18-.58 2.25-1.72 1.48C15.7 17.7 14.3 13.9 12 13.9s-3.7 3.8-6.18 5.48c-1.14.77-2.37-.3-1.72-1.48C6.9 12.8 8.9 3.4 12 3.4Z"/></svg>',
    antigravity: '<svg viewBox="0 0 24 24"><path d="M12 3.4C15.1 3.4 17.1 12.8 19.9 17.9c.65 1.18-.58 2.25-1.72 1.48C15.7 17.7 14.3 13.9 12 13.9s-3.7 3.8-6.18 5.48c-1.14.77-2.37-.3-1.72-1.48C6.9 12.8 8.9 3.4 12 3.4Z"/></svg>',
    pi: '<svg viewBox="0 0 24 24"><path d="M5 7h14M9 7v11M15 7v8.5a2.5 2.5 0 0 0 2.5 2.5h1"/></svg>',
    gemini: '<svg viewBox="0 0 24 24"><path d="M12 2.8C12.38 7.82 16.18 11.62 21.2 12 16.18 12.38 12.38 16.18 12 21.2 11.62 16.18 7.82 12.38 2.8 12 7.82 11.62 11.62 7.82 12 2.8Z"/></svg>',
    folder: '<svg viewBox="0 0 24 24"><path d="M3 6.5A2 2 0 0 1 5 4.5h4.2a2 2 0 0 1 1.56.75l1.18 1.5H19a2 2 0 0 1 2 2v8.75a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>',
    folderOpen: '<svg viewBox="0 0 24 24"><path d="M3 7a2 2 0 0 1 2-2h4.2a2 2 0 0 1 1.55.74l1.2 1.51H19a2 2 0 0 1 2 2v1.25H6.6a2 2 0 0 0-1.92 1.45L3 18V7Z"/><path d="M4.68 12.95A2 2 0 0 1 6.6 11.5h13.75a1.3 1.3 0 0 1 1.25 1.66l-1.55 5.4A2 2 0 0 1 18.13 20H4.5a1.3 1.3 0 0 1-1.25-1.66Z"/></svg>',
    agent: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8.5"/><path d="M9 11h.01M15 11h.01M9 15c1.8 1.3 4.2 1.3 6 0"/></svg>',
    shell: '<svg viewBox="0 0 24 24"><rect x="3" y="4.5" width="18" height="15" rx="2.5"/><path d="M7 10l3 2.3L7 14.6M11.5 15h5"/></svg>',
    collie: '<img src="icon.svg" alt="" style="width:20px;height:20px">',
  };
  const OS_GLYPHS = {
    mac: '<svg class="svg-fill" viewBox="-1.8 -1.8 27.6 27.6"><path d="M16.365 1.43c0 1.14-.493 2.27-1.177 3.08-.744.9-1.99 1.57-2.987 1.57-.12 0-.23-.02-.3-.03-.01-.06-.04-.22-.04-.39 0-1.15.572-2.27 1.206-2.98.804-.94 2.142-1.64 3.248-1.68.03.13.05.28.05.43zm4.565 15.71c-.03.07-.463 1.58-1.518 3.12-.945 1.34-1.94 2.71-3.43 2.71-1.517 0-1.9-.88-3.63-.88-1.698 0-2.302.91-3.67.91-1.377 0-2.332-1.26-3.428-2.8-1.287-1.82-2.323-4.63-2.323-7.28 0-4.28 2.797-6.55 5.552-6.55 1.448 0 2.675.95 3.6.95.865 0 2.222-1.01 3.902-1.01.613 0 2.886.06 4.374 2.19-.13.09-2.383 1.37-2.383 4.19 0 3.26 2.854 4.42 2.955 4.45z"/></svg>',
    win: '<svg viewBox="0 0 24 24"><rect x="3.5" y="3.5" width="7.3" height="7.3" rx="1.2"/><rect x="13.2" y="3.5" width="7.3" height="7.3" rx="1.2"/><rect x="3.5" y="13.2" width="7.3" height="7.3" rx="1.2"/><rect x="13.2" y="13.2" width="7.3" height="7.3" rx="1.2"/></svg>',
    linux: '<svg viewBox="0 0 24 24"><rect x="3.2" y="4.2" width="17.6" height="6.6" rx="1.8"/><rect x="3.2" y="13.2" width="17.6" height="6.6" rx="1.8"/><path d="M7.2 7.5h.01M7.2 16.5h.01M11.2 7.5h5.8M11.2 16.5h5.8"/></svg>',
    relay: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><circle cx="5" cy="6" r="2"/><circle cx="19" cy="6" r="2"/><circle cx="5" cy="18" r="2"/><circle cx="19" cy="18" r="2"/><path d="M6.7 7.3l3.1 2.7M17.3 7.3l-3.1 2.7M6.7 16.7l3.1-2.7M17.3 16.7l-3.1-2.7"/></svg>',
  };
  const osGlyph = (os, relay = false) => relay ? OS_GLYPHS.relay : /^darwin/i.test(os || "") ? OS_GLYPHS.mac : /^windows/i.test(os || "") ? OS_GLYPHS.win : OS_GLYPHS.linux;
  const KIND_LABEL = { claude: "claude", codex: "codex", agy: "antigravity", antigravity: "antigravity", pi: "pi", gemini: "gemini" };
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

  // ───────────────────────────── api
  // A page left open keeps its old code after the hub is updated: when the
  // hub reports a different web app, offer a reload (once).
  let webBuild = null;
  function noteBuild(v) {
    if (!v) return;
    if (webBuild === null) { webBuild = v; return; }
    if (v === webBuild || document.getElementById("update-bar")) return;
    const bar = document.createElement("button");
    bar.id = "update-bar"; bar.type = "button";
    bar.textContent = "Collie 有新版本，点这里刷新";
    bar.onclick = () => location.reload();
    document.body.append(bar);
  }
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
  async function api(path, opts = {}) {
    const r = routeReq(path, opts.body, opts.hub);
    const headers = opts.body ? { "Content-Type": "application/json" } : {};
    if (r.hub) headers.Authorization = "Bearer " + r.hub.token;
    const res = await fetch(r.url, {
      method: opts.method || (opts.body ? "POST" : "GET"),
      headers, body: r.body, signal: opts.signal,
      credentials: r.hub ? "omit" : "same-origin",
    });
    if (!r.hub) noteBuild(res.headers.get("X-Collie-Web"));
    let data = {};
    try { data = await res.json(); } catch {}
    if (opts.signal?.aborted) throw opts.signal.reason;
    if (res.status === 401) {
      if (r.hub) throw Object.assign(new Error(`${r.hub.name} 不认这个浏览器了，在「设备」里重新添加它`), { status: 401, code: data?.code || "" });
      showLogin(); throw Object.assign(new Error("请重新登录后发送"), { status: 401, code: data?.code || "" });
    }
    if (!res.ok) throw Object.assign(new Error(data?.error || res.statusText), { status: res.status, code: data?.code || "" });
    return r.hub ? tagIds(data, r.hub.key) : data;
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
        let buf = "", type = "", data = [];
        while (!signal.aborted) {
          const part = await reader.read();
          if (part.done) break;
          buf += part.value;
          let i;
          while (!signal.aborted && (i = buf.indexOf("\n")) >= 0) {
            const line = buf.slice(0, i).replace(/\r$/, "");
            buf = buf.slice(i + 1);
            if (!line) {
              if (data.length) es.dispatchEvent(new MessageEvent(type || "message", { data: data.join("\n") }));
              type = "";
              data = [];
            } else if (line.startsWith("event:")) type = line.slice(6).trimStart();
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
    b.querySelector(".pv").innerHTML = o ? optIcon(o) + `<span class="pt">${esc(o.dataset.short || o.textContent)}</span>` : "";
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
  function toast(msg, kind = "") {
    if (kind === "attn" && $$("#toasts .attn").some(el => el.textContent === msg)) return;
    const t = document.createElement("div");
    t.className = "toast " + kind;
    t.textContent = msg;
    $("#toasts").append(t);
    setTimeout(() => t.remove(), kind === "attn" ? 5000 : 2600);
  }

  // ───────────────────────────── auth
  function showLogin() {
    liveBooted = false;
    resetSnapshots();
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
    renderSide();
    if (view === "pane") renderHead();
  }
  function disconnectHub(r) {
    clearTimeout(r.gone);
    clearTimeout(r.retry);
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
      r.state = tagState(r.raw, h, true);
      remoteChanged();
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
  let current = null;  // pane id when view === "pane"

  const SSE_ZOMBIE_MS = 35000;
  const SSE_FOCUS_STALE_MS = 20000;
  const SSE_RECOVER_THROTTLE_MS = 3000;
  const SSE_BURST_COALESCE_MS = 500;
  const esOpenState = () => (typeof EventSource?.OPEN === "number" ? EventSource.OPEN : 1);
  const esClosedState = () => (typeof EventSource?.CLOSED === "number" ? EventSource.CLOSED : 2);
  const isLoginVisible = () => $("#login")?.hidden === false;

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
  let generation = new AbortController();
  function resetSnapshots() {
    generation.abort();
    generation = new AbortController();
    cancelLists();
  }
  async function readSnapshot(domain) {
    const frame = ++frames[domain];
    const { signal } = generation;
    const data = await api(domain === "super" ? "/api/super?workers=index" : "/api/state", { signal });
    if (signal.aborted || frame !== frames[domain]) return false;
    if (domain === "super") {
      sup = normSup(data);
      scheduleSuperRender();
    } else {
      setLocalState(data);
    }
    return true;
  }
  async function refreshSnapshot(domain) {
    if (!await readSnapshot(domain).catch(() => false) || isLoginVisible()) return;
    if (domain === "state") notifyTransitions(state);
    scheduleSuperRender();
    if (view === "pane") renderHead();
  }
  function reconcileLiveSnapshot() {
    refreshSnapshot("super");
    refreshSnapshot("state");
    loadExternal();
    loadHistory();
  }

  function recoverSSE(reason, { force = false } = {}) {
    if (!liveBooted || isLoginVisible()) return false;
    const now = Date.now();
    if (!force && now - lastSSERecoverAt < SSE_RECOVER_THROTTLE_MS) return false;
    // Coalesce rapid resume event bursts (pageshow + visibilitychange + focus + online)
    // so only a single SSE connection is created.
    if (now - lastSSERecoverAt < SSE_BURST_COALESCE_MS) return false;
    lastSSERecoverAt = now;
    connect();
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
    if (liveEvRetryTimer) { clearTimeout(liveEvRetryTimer); liveEvRetryTimer = 0; }
    if (liveEv) {
      const prev = liveEv;
      liveEv = null;
      try { prev.close(); } catch {}
    }
    const ev = new EventSource("/api/events?workers=index");
    const touchSSE = () => {
      if (ev !== liveEv) return false;
      lastSSEActivityAt = Date.now();
      return true;
    };
    ev.addEventListener("ping", () => { touchSSE(); });
    ev.addEventListener("super", (e) => {
      if (!touchSSE()) return;
      frames.super++;
      sup = normSup(JSON.parse(e.data));
      scheduleSuperRender();
    });
    ev.addEventListener("state", (e) => {
      if (!touchSSE()) return;
      frames.state++;
      localState = JSON.parse(e.data);
      const next = mergedState();
      notifyTransitions(next);
      state = next;
      if (view === "pane") renderHead();
      scheduleSuperRender();
    });
    ev.onopen = () => {
      if (ev !== liveEv) return;
      lastSSEActivityAt = Date.now();
      $("#conn").className = "conn on";
      if (view === "collie") scheduleSuperRender();
    };
    ev.onerror = async () => {
      if (ev !== liveEv) return;
      $("#conn").className = "conn off";
      if (view === "collie") scheduleSuperRender();
      try { await api("/api/session"); } catch {}
      // A restart can answer with an error status, which closes the stream
      // for good; open a new one or the page silently goes stale.
      if (ev.readyState === esClosedState() && liveEv === ev && !liveEvRetryTimer) {
        liveEvRetryTimer = setTimeout(() => {
          liveEvRetryTimer = 0;
          if (liveEv === ev && !isLoginVisible()) connect();
        }, 2000);
      }
    };
    liveEv = ev;
    liveBooted = true;
    lastSSEActivityAt = Date.now();
    ensureSSEWatchdog();
  }

  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      cancelLists();
      lastHiddenAt = Date.now();
      return;
    }
    const now = Date.now();
    const hiddenMs = lastHiddenAt > 0 ? (now - lastHiddenAt) : 0;
    lastHiddenAt = 0;
    if (!liveBooted || isLoginVisible()) return;
    const quietMs = lastSSEActivityAt > 0 ? (now - lastSSEActivityAt) : 0;
    const evNotOpen = !liveEv || liveEv.readyState !== esOpenState();
    const evStale = evNotOpen || hiddenMs >= SSE_FOCUS_STALE_MS || quietMs >= SSE_FOCUS_STALE_MS;
    if (evStale) {
      if (recoverSSE("visible")) return;
    }
    loadExternal();
    loadHistory();
  });
  addEventListener("pageshow", (e) => {
    if (!liveBooted || isLoginVisible()) return;
    if (e?.persisted) {
      // Unconditionally recycle liveEv on bfcache restore: mobile WebKit/CriOS
      // can report readyState === OPEN on a dead half-open TCP socket.
      recoverSSE("pageshow", { force: true });
      return;
    }
    if (document.hidden) return;
    const quietMs = lastSSEActivityAt > 0 ? (Date.now() - lastSSEActivityAt) : 0;
    const evNotOpen = !liveEv || liveEv.readyState !== esOpenState();
    if (evNotOpen || quietMs >= SSE_FOCUS_STALE_MS) {
      recoverSSE("pageshow");
    }
  });
  addEventListener("online", () => {
    if (!liveBooted || isLoginVisible()) return;
    // Unconditionally recycle liveEv on network transitions (Wi-Fi <-> cellular).
    recoverSSE("online", { force: true });
  });
  addEventListener("focus", () => {
    if (document.hidden || !liveBooted || isLoginVisible()) return;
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
    if (view === "pane" && find(current)) markSeen(find(current));
    if (view === "ext" && extCur && !extCur.startsWith("h:")) markExtSeen(ext.find((x) => x.id === extCur));
  });

  function notifyTransitions(next) {
    for (const a of next.agents) {
      const before = prevStatus.get(a.pane_id);
      if (before && before !== a.status) {
        if (a.status === "blocked") ping(`${title(a)} 需要你确认`, a, "attn");
        else if (before === "working" && (a.status === "done" || a.status === "idle") && !isWorker(a.name) && a.name !== ROUTER) {
          ping(`${title(a)} 完成了`, a);
        }
      }
    }
    prevStatus = new Map(next.agents.map((a) => [a.pane_id, a.status]));
  }

  function ping(msg, a, kind) {
    if (a.pane_id !== current || document.hidden) {
      toast(msg, kind);
      if (document.hidden && prefs.notify() && "Notification" in window && Notification.permission === "granted") {
        const n = new Notification("Collie", { body: msg, icon: "/icon.svg", tag: a.pane_id });
        n.onclick = () => { focus(); location.hash = "#/p/" + encodeURIComponent(a.pane_id); };
      }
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
    return s;
  }
  const workerActive = (w) => Boolean(w && !w.ended && !w.stopped);
  const isStructuredWorker = (w) => Boolean(w && w.driver && w.driver !== "legacy");
  const workerExtId = (w) => {
    if (!w || !w.session) return "";
    const prefix = w.driver === "acp" ? "ag-cli-" : w.driver === "rpc" ? "pi-cli-" : "cx-";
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
  const paneOf = (name) => state.agents.find((a) => a.name === name)?.pane_id;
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
  const PLUS_ICO = '<svg viewBox="0 0 24 24"><path d="M12 5v14M5 12h14"/></svg>';
  const CHEV_RIGHT_ICO = '<svg viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg>';

  function title(v) {
    if (!v) return "";
    if (v.name === ROUTER) return "Collie";
    const meta = getSessMeta(v.kind, v.machine, v.session, "p:" + v.pane_id);
    if (meta?.title) return meta.title;
    if (isWorker(v.name)) return v.name;
    return v.topic || (v.name && !autoName(v.name) ? v.name : base(tilde(v.cwd))) || v.pane_id;
  }

  // ───────────────────────────── sidebar
  const SIDE_STATUS = {
    blocked: [0, "待答"], error: [1, "异常"], failed: [1, "失败"], unconfirmed: [1, "未确认"],
    working: [2], starting: [2], waiting: [2], offline: [3, "离线"],
  };
  const SHOW_SIDE_DOT = new Set(Object.keys(SIDE_STATUS));
  const sideRank = st => SIDE_STATUS[st]?.[0] ?? 4;
  const sideState = (item, st) => item.machine_offline || (item.machine &&
    state.machines?.some(m => m.id === item.machine && m.online === false)) ? "offline" : st;
  function sideDotHTML(st, labelMap = STATUS_LABEL) {
    if (!SHOW_SIDE_DOT.has(st)) return "";
    const label = SIDE_STATUS[st][1];
    const dot = sideRank(st) === 1 ? "failed" : st;
    return `<span class="side-state"><span class="dot ${dot}" title="${esc(labelMap[st] || st)}"></span>${label || ""}</span>`;
  }
  const PIN_ICO = `<svg viewBox="0 0 24 24"><path d="M15 4.5l4.5 4.5-3.2 3.2.7 4.3-4.8-4.8-5.2 5.2M12.2 11.7L7.5 7l4.3.7L15 4.5z"/></svg>`;
  const COLLIE_MARK_ICO = `<svg viewBox="6 7 52 51" aria-hidden="true"><g fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><path d="M9.5 31.5c6.5-1.4 12-3.2 17-6.2 2.6-3 5.2-5 8.4-5.9L38.4 10l6.4 10.4c4.6 3.2 7.2 8.4 7.4 14.6.2 3.6 1.4 6 2.8 8.2-1.6 1.4-2.4 3.4-2.4 5.8 0 2.2-.6 4-1.6 5.6"/><path d="M38.4 10l-3.6 3.2"/><path d="M9.5 31.5c1.2 2.6 4.6 4 10 4 3.4 0 6.4 1 8.8 3"/><path d="M28.3 38.5c-.4 2.8.6 4.6 2.6 5.8-.8 2.2-.2 4.2 1.8 5.6-.2 1.8.4 3.2 1.6 4.4"/><path d="M37 37c2 2.4 2.6 5.2 2 8.4M44 35c2.2 2.6 3 5.6 2.4 9"/></g><circle cx="30.6" cy="26.2" r="2.2" fill="currentColor" stroke="none"/><circle cx="10" cy="31.6" r="2.5" fill="currentColor" stroke="none"/></svg>`;
  const collieMarkHTML = () => `<span class="by-collie" title="Collie 派出" aria-label="Collie 派出">${COLLIE_MARK_ICO}</span>`;
  function pinMarkHTML(smenuKey, pinned) {
    return pinned ? `<span class="pin-mark" data-spin="${esc(smenuKey)}" role="button" tabindex="0" title="已置顶（点击取消置顶）">${PIN_ICO}</span>` : "";
  }
  function itemHTML(v, pinned = false, byCollie = null) {
    const isByC = byCollie !== null ? byCollie : (isCollieOwned(v) && v.name !== ROUTER);
    const where = (state.machines || []).length > 1 ? machineName(v.machine) + " · " : "";
    const named = v.is_agent && v.name !== ROUTER && !isByC && v.name && !autoName(v.name) && v.topic && v.topic !== v.name ? v.name + " · " : "";
    const sub = v.name === ROUTER ? "Collie 停在一个对话框上"
      : v.is_agent ? `${named}${KIND_LABEL[v.kind] || v.kind} · ${where}${base(tilde(v.cwd))}` : where + tilde(v.cwd);
    const smenuKey = "p:" + v.pane_id;
    const more = v.name !== ROUTER ? `<button type="button" class="item-more" data-smenu="${esc(smenuKey)}" title="置顶 / 重命名 / 归属项目 / 归档 / 删除">${MORE_ICO}</button>` : "";
    const quiet = !SHOW_SIDE_DOT.has(v.status);
    const rawTitle = v.is_agent ? title(v) : v.workspace_label || base(tilde(v.cwd));
    const nameInner = isByC && v.name !== ROUTER
      ? `<span class="nm">${esc(title(v))}</span>${collieMarkHTML()}${pinMarkHTML(smenuKey, pinned)}`
      : `${esc(rawTitle)}${pinMarkHTML(smenuKey, pinned)}`;
    return `<li class="s-li${pinned ? " is-pinned" : ""}"><a class="item ${quiet ? "ended" : ""} ${view === "pane" && v.pane_id === current ? "active" : ""}" href="#/p/${encodeURIComponent(v.pane_id)}">
      <span class="glyph">${glyph(v)}</span>
      <span class="body"><div class="name">${nameInner}</div><div class="sub">${esc(sub)}</div></span>
      ${sideDotHTML(v.status)}</a>${more}</li>`;
  }

  const machineName = (id) => (state.machines || []).find((m) => m.id === (id || ""))?.name || id || "本机";
  const isCollieOwned = (v) => v.name === ROUTER || isWorker(v.name);
  let sideMachine = store.get("sideFilter", null); // null = 全部; string = filter sidebar sessions to that machine id
  let sideStatus = null;  // null | "running" | "blocked" (mutually exclusive toggle)
  let hideCollie = store.get("hideCollie", false); // persistent toggle to hide Collie-dispatched worker sessions
  const osKey = (os) => /^darwin/i.test(os || "") ? "mac" : /^windows/i.test(os || "") ? "win" : "linux";

  function workerLookup() {
    const names = new Set();
    const sessKeys = new Set();
    const rawSess = new Set();
    const fallbackKeys = new Set();
    for (const w of (sup.workers || [])) {
      if (w.name && w.name !== ROUTER && w.name !== "collie-dream") names.add(w.name);
      if (w.pane_id) fallbackKeys.add("p:" + w.pane_id);
      if (w.session) {
        rawSess.add(w.session);
        const ck = canonSessKey(w.kind, w.machine, w.session);
        if (ck) sessKeys.add(ck);
      }
      if (w.handle_id) {
        rawSess.add(w.handle_id);
        fallbackKeys.add("x:" + w.handle_id);
      }
      const wxid = workerExtId(w);
      if (wxid) fallbackKeys.add("x:" + wxid);
    }
    for (const e of (sup.entries || [])) {
      if (e.role === "event" && e.tone === "spawn" && e.ref && !e.ref.includes(":") && e.ref !== ROUTER && e.ref !== "collie-dream") {
        names.add(e.ref);
      }
    }
    for (const [k, m] of Object.entries(state.session_meta || {})) {
      if (!m?.collie_worker) continue;
      if (k.startsWith("s:")) {
        sessKeys.add(k);
        const sessId = k.split(":").slice(3).join(":");
        if (sessId) rawSess.add(sessId);
      } else {
        fallbackKeys.add(k);
      }
    }
    for (const h of (hist || [])) {
      if (h.name === ROUTER || h.name === "collie-dream") continue;
      if (h.collie_worker || (h.name && names.has(h.name))) {
        if (h.name) names.add(h.name);
        if (h.id) fallbackKeys.add("h:" + h.id);
        if (h.session) {
          rawSess.add(h.session);
          const ck = canonSessKey(h.kind, h.machine, h.session);
          if (ck) sessKeys.add(ck);
        }
      }
    }
    return { names, sessKeys, rawSess, fallbackKeys };
  }
  function isSessionByCollie(wl, { kind, machine, session, name, fallbackKey, meta, flag }) {
    if (name === ROUTER || name === "collie-dream") return false;
    if (flag || meta?.collie_worker) return true;
    if (fallbackKey && wl.fallbackKeys.has(fallbackKey)) return true;
    if (name && wl.names.has(name)) return true;
    if (session) {
      if (wl.rawSess.has(session)) return true;
      const ck = canonSessKey(kind, machine, session);
      if (ck && wl.sessKeys.has(ck)) return true;
    }
    return false;
  }
  const isInternalRouterCwd = (cwd) => /[\\/]\.collie[\\/](?:router|dream)(?:[\\/]|$)/i.test(cleanPath(cwd || ""));

  const sideMemory = store.get("sideMemory", {});
  const sideScope = (machine, project) => JSON.stringify([machine, project || "", sideStatus]);
  let visibleScope = "";
  const sideScroller = $(".side-scroll");
  function saveSidePosition() {
    if (!visibleScope || !sideScroller?.clientHeight) return;
    sideMemory[visibleScope] = { ...sideMemory[visibleScope], top: sideScroller.scrollTop };
    store.set("sideMemory", sideMemory);
  }
  let sideSaveTimer;
  sideScroller?.addEventListener("scroll", () => {
    clearTimeout(sideSaveTimer);
    sideSaveTimer = setTimeout(saveSidePosition, 120);
  }, { passive: true });
  function restoreSidePosition(active) {
    if (!sideScroller) return;
    const filter = sideScope(sideMachine);
    const project = active?.proj?.id || "";
    const scope = active ? sideScope(active.machine, project) : filter;
    if (scope !== visibleScope) {
      saveSidePosition();
      visibleScope = scope;
      sideScroller.scrollTop = sideMemory[scope]?.top || 0;
    }
    if (active) {
      const href = sideScroller.querySelector?.("a.item.active")?.getAttribute?.("href");
      if (href && (sideMemory[scope]?.href !== href || sideMemory[filter]?.href !== href)) {
        for (const k of [scope, filter]) sideMemory[k] = { ...sideMemory[k], href };
        store.set("sideMemory", sideMemory);
      }
    }
  }
  function resumeSideSelection(key) {
    const href = sideMemory[key]?.href;
    if (href && ["pane", "ext"].includes(view) &&
        $$("a.item", sideScroller).some(a => a.getAttribute("href") === href)) location.hash = href;
  }

  $("#side-machine-sel")?.addEventListener("change", (e) => {
    saveSidePosition();
    sideMachine = e.target.value === "__all" ? null : e.target.value;
    store.set("sideFilter", sideMachine);
    renderSide();
    resumeSideSelection(sideScope(sideMachine));
  });
  $("#session-filter")?.addEventListener("click", (e) => {
    if (e.target.closest("[data-hide-collie]")) {
      hideCollie = !hideCollie;
      store.set("hideCollie", hideCollie);
      renderSide();
      return;
    }
    const b = e.target.closest("button[data-sf]");
    if (!b) return;
    const v = b.dataset.sf;
    sideStatus = sideStatus === v ? null : v; // click once to select, click again to cancel; mutually exclusive
    renderSide();
  });

  function whenShort(at) {
    const d = new Date(at), hm = d.toTimeString().slice(0, 5);
    const days = Math.round((new Date(d).setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 864e5);
    return days === 0 ? hm : days === 1 ? "明天 " + hm : `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
  }
  let sideVersion = "";
  function sidebarVersion() {
    const r = sup.router || {};
    const spawns = sup.entries.filter(e => e.tone === "spawn").map(e => e.ref);
    return JSON.stringify([frames.state, r.kind, r.model, r.machine, r.effort, r.status, r.replied, sup.queued, sup.timers,
      sup.follow, activePending().map(p => p.id), spawns, sup.workers]);
  }
  function renderSide() {
    sideVersion = sidebarVersion();
    quotaUI.syncTarget();
    const allMachines = (state.machines || [{ id: "", name: "本机", local: true, online: state.ok }]);
    const workMachines = allMachines.filter((m) => !isAgentlessHub(m));
    const countMachines = workMachines.length ? workMachines : allMachines;
    if (workMachines.length && sideMachine !== null && !workMachines.some((m) => m.id === sideMachine)) sideMachine = null;
    const matchSideMachine = (m) => sideMachine === null || (m || "") === sideMachine;

    const wrap = $("#sf-machine-wrap"), mSel = $("#side-machine-sel");
    if (wrap && mSel) {
      if (workMachines.length > 1) {
        const wl = workerLookup();
        const countFor = (id) => {
          const mm = (x) => id === null || (x || "") === id;
          const seen = new Set();
          const countedExt = [];
          let n = 0;
          for (const a of state.agents) {
            if (a.name === ROUTER || !mm(a.machine)) continue;
            const meta = getSessMeta(a.kind, a.machine, a.session, "p:" + a.pane_id);
            if (meta?.deleted || meta?.archived) continue;
            const ck = canonSessKey(a.kind, a.machine, a.session);
            const byC = wl.names.has(a.name) || Boolean(a.session && (wl.rawSess.has(a.session) || (ck && wl.sessKeys.has(ck))));
            if (ck) seen.add(ck);
            if (hideCollie && byC && !meta?.pinned) continue;
            n++;
          }
          for (const e of ext) {
            if (!mm(e.machine) || isInternalRouterCwd(e.cwd)) continue;
            const meta = getSessMeta(e.kind, e.machine, e.session, "x:" + e.id);
            if (meta?.deleted || meta?.archived) continue;
            const ck = canonSessKey(e.kind, e.machine, e.session);
            if (ck && seen.has(ck)) continue;
            if (ck) seen.add(ck);
            countedExt.push(e);
            const matchedW = (sup.workers || []).find((w) => workerMatchesExt(w, e));
            const byC = isSessionByCollie(wl, { kind: e.kind, machine: e.machine, session: e.session, name: matchedW?.name || e.name || "", fallbackKey: "x:" + e.id, meta });
            if (hideCollie && byC && !meta?.pinned) continue;
            n++;
          }
          for (const w of (sup.workers || [])) {
            if (!workerActive(w) || !mm(w.machine)) continue;
            if (w.name === ROUTER || w.name === "collie-dream") continue;
            if (state.agents.some((a) => (w.pane_id && a.pane_id === w.pane_id) || (w.name && a.name === w.name && (a.machine || "") === (w.machine || "")))) continue;
            if (countedExt.some((e) => workerMatchesExt(w, e))) continue;
            const wxid = isStructuredWorker(w) ? workerExtId(w) : "";
            const meta = getSessMeta(w.kind, w.machine, w.session, wxid ? "x:" + wxid : "w:" + w.name);
            if (meta?.deleted || meta?.archived) continue;
            const ck = canonSessKey(w.kind, w.machine, w.session);
            if (ck && seen.has(ck)) continue;
            if (ck) seen.add(ck);
            if (hideCollie && !meta?.pinned) continue;
            n++;
          }
          for (const h of hist) {
            if (h.name === ROUTER || h.name === "collie-dream" || !mm(h.machine)) continue;
            const meta = getSessMeta(h.kind, h.machine, h.session, "h:" + h.id);
            if (meta?.deleted || meta?.archived) continue;
            const ck = canonSessKey(h.kind, h.machine, h.session);
            if (ck && seen.has(ck)) continue;
            if (ck) seen.add(ck);
            const byC = wl.names.has(h.name) || Boolean(h.session && (wl.rawSess.has(h.session) || (ck && wl.sessKeys.has(ck))));
            if (hideCollie && byC && !meta?.pinned) continue;
            n++;
          }
          return n;
        };
        wrap.hidden = false;
        const val = sideMachine === null ? "__all" : sideMachine;
        const html = `<option value="__all" data-dot="online" data-short="全部电脑 (${countFor(null)})" ${val === "__all" ? "selected" : ""}>全部电脑 (${countFor(null)})</option>`
          + workMachines.map((m) => {
            const c = countFor(m.id);
            const on = m.local ? m.online !== false : m.online;
            return `<option value="${esc(m.id)}" data-os="${osKey(m.os)}" data-sub="${on ? "在线" : "离线"}${m.os ? " · " + esc(m.os) : ""}" data-short="${esc(m.name)} (${c})" ${val === m.id ? "selected" : ""}>${esc(m.name)} (${c})</option>`;
          }).join("");
        if (mSel._html !== html) { mSel._html = html; mSel.innerHTML = html; }
        mSel.value = val;
        enhance(mSel);
        syncPick(mSel);
      } else {
        wrap.hidden = true;
      }
    }

    const blockedKeys = new Set();
    const blockedNames = new Set();
    const blockedAll = [];
    for (const a of state.agents) {
      if (a.status !== "blocked") continue;
      if (getSessMeta(a.kind, a.machine, a.session, "p:" + a.pane_id)?.deleted) continue;
      const ck = canonSessKey(a.kind, a.machine, a.session);
      if (ck) blockedKeys.add(ck);
      if (a.name) blockedNames.add(`${a.machine || ""}\0${a.name}`);
      blockedAll.push(a);
    }
    const blockedExt = [];
    for (const e of ext) {
      if (!e.live || e.status !== "blocked" || isInternalRouterCwd(e.cwd)) continue;
      if (getSessMeta(e.kind, e.machine, e.session, "x:" + e.id)?.deleted) continue;
      const ck = canonSessKey(e.kind, e.machine, e.session);
      if (ck && blockedKeys.has(ck)) continue;
      if (ck) blockedKeys.add(ck);
      blockedExt.push(e);
      blockedAll.push(e);
    }
    for (const w of (sup.workers || [])) {
      if (!workerActive(w) || workerStatus(w) !== "blocked") continue;
      if (w.name === ROUTER || w.name === "collie-dream") continue;
      if (w.name && blockedNames.has(`${w.machine || ""}\0${w.name}`)) continue;
      const ck = canonSessKey(w.kind, w.machine, w.session);
      if (ck && blockedKeys.has(ck)) continue;
      if (blockedExt.some((e) => workerMatchesExt(w, e))) continue;
      const wxid = isStructuredWorker(w) ? workerExtId(w) : "";
      if (getSessMeta(w.kind, w.machine, w.session, wxid ? "x:" + wxid : "w:" + w.name)?.deleted) continue;
      if (ck) blockedKeys.add(ck);
      if (w.name) blockedNames.add(`${w.machine || ""}\0${w.name}`);
      blockedAll.push(w);
    }
    void matchSideMachine;
    renderSessions();

    const online = countMachines.filter((m) => m.local ? m.online !== false && state.ok : m.online).length;
    $("#conn").className = "conn " + (online ? "on" : "off");
    $("#fleet-status").textContent = !online ? (allMachines.some((m) => !m.local) ? `0/${countMachines.length} 台电脑在线` : "服务离线")
      : countMachines.length > 1 || allMachines.some((m) => !m.local) ? `${online}/${countMachines.length} 台电脑在线` : `Hub 在线`;
    if (!state.ok && state.error) $("#fleet-status").title = state.error;
    const pend = activePending();
    const attnTotal = blockedAll.length + pend.length;
    document.title = attnTotal ? `(${attnTotal}) Collie` : "Collie";

    const r = sup.router || {};
    const active = sup.workers.filter(workerActive);
    const running = active.filter(workerBusy).length;
    const offline = active.filter((w) => w.machine_offline).length;
    const f = sup.follow;
    const stText = r.replied ? "在收尾" : collieStatus(r.status);
    $("#nav-collie-sub").textContent = stText + (running ? ` · ${running} 个任务在跑` : offline ? ` · ${offline} 个任务的电脑离线` : active.length ? ` · 派出 ${active.length} 个` : f?.next ? ` · ${whenShort(f.next)} 跟进` : "");
    $("#nav-collie-sub").title = f?.next ? `Collie 计划下次跟进：${whenShort(f.next)} · ${f.next_text || ""}` : "";
    $("#nav-collie-dot").className = "dot " + collieDot(r.status);
    const np = $("#nav-pending");
    if (np) {
      np.hidden = pend.length === 0;
      np.textContent = pend.length || "";
      np.title = pend.length ? `${pend.length} 条待你确认` : "";
    }
    const nq = $("#nav-queue");
    if (nq) {
      nq.hidden = !sup.queued;
      nq.textContent = sup.queued;
    }
    const tmrCount = $("#nav-timer-count");
    if (tmrCount) {
      tmrCount.hidden = !sup.timers;
      tmrCount.textContent = sup.timers || "";
    }
    $("#nav-collie").classList.toggle("active", view === "collie");
    $("#nav-eval")?.classList.toggle("active", view === "eval");
    $("#nav-memory")?.classList.toggle("active", view === "memory");
    $("#nav-timers")?.classList.toggle("active", view === "timers");
    $("#nav-hooks")?.classList.toggle("active", view === "hooks");
    $("#nav-devices").classList.toggle("active", view === "devices");
    $("#nav-settings")?.classList.toggle("active", view === "settings");
    syncNotebookBadge?.();
  }

  // Instant 0ms selection feedback on pointerdown before hashchange / async fetches run.
  $(".side")?.addEventListener("pointerdown", (e) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = e.target.closest("a.nav-item, a.dock-btn, a.item");
    if (!a || !a.getAttribute("href")?.startsWith("#/")) return;
    $$(".side .nav-item.active, .side .dock-btn.active, .side .item.active").forEach((el) => el.classList.remove("active"));
    a.classList.add("active");
    $("#nav-devices").classList.remove("active");
    $("#nav-settings")?.classList.remove("active");
  });

  // ───────────────────────────── routing & scroll restoration
  const PANEL_VIEWS = new Set(["eval", "memory", "timers", "hooks", "settings"]);
  let navCur = typeof history.state?.collieIdx === "number" ? history.state.collieIdx : 0;
  let booted = false;
  const scrollByRoute = new Map(); // routeKey -> { top, atBottom }
  let pendingScrollRestore = null;

  function syncHistoryIndex() {
    if (typeof history.state?.collieIdx === "number") {
      navCur = history.state.collieIdx;
    } else {
      navCur = booted ? navCur + 1 : 0;
      try { history.replaceState({ ...(history.state || {}), collieIdx: navCur }, ""); } catch {}
    }
  }
  function replaceHash(hash) {
    try { history.replaceState({ ...(history.state || {}), collieIdx: navCur }, "", hash); }
    catch { location.replace(hash); }
  }
  function fallbackHash() {
    if (!narrow()) return "#/collie";
    if (view === "pane") {
      const v = find(current);
      if (v && (v.name === ROUTER || isWorker(v.name))) return "#/collie";
    } else if (view === "ext" && extCur?.startsWith("h:")) {
      const h = hist.find((x) => x.id === extCur.slice(2));
      if (h && (h.name === ROUTER || sup.workers.some((w) => w.name === h.name))) return "#/collie";
    }
    return "#/";
  }
  function goBack(replaceAtRoot = false) {
    if (navCur > 0) {
      history.back();
      return;
    }
    const dest = fallbackHash();
    if (location.hash === dest || (!location.hash && dest === "#/")) return;
    if (replaceAtRoot) { replaceHash(dest); route(); }
    else location.hash = dest;
  }
  document.addEventListener("click", (e) => {
    if (e.target.closest(".back")) { e.preventDefault(); goBack(); return; }
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = e.target.closest('a[href^="#/"]');
    if (a && a.getAttribute("href") === location.hash) e.preventDefault();
  });

  function routeKeyFor(v, id) {
    if (v === "collie") return "collie";
    if (PANEL_VIEWS.has(v)) return "panel:" + v;
    if (v === "devices") return "devices";
    if (v === "file") return "file:" + (id || "");
    if (v === "ext") return "ext:" + (id || "");
    if (v === "pane") return "pane:" + (id || "");
    return "";
  }
  function viewScroller(v = view) {
    if (v === "collie") return $("#super-thread")?.parentElement || null;
    if (PANEL_VIEWS.has(v)) return $("#panel-body");
    if (v === "devices") return $("#devices-body");
    if (v === "file") return $("#rv-scroller");
    if (v === "ext") return $("#x-thread")?.parentElement || null;
    if (v === "pane") return $("#thread");
    return null;
  }
  function saveCurrentScroll() {
    if (!view) return;
    const key = routeKeyFor(view, view === "ext" ? extCur : current);
    const sc = viewScroller(view);
    if (!key || !sc || sc.clientHeight <= 0) return;
    const atBottom = sc.scrollHeight - sc.scrollTop - sc.clientHeight < 60;
    scrollByRoute.set(key, { top: sc.scrollTop, atBottom });
  }
  function syncJumpBtn(sc, btn) {
    if (!sc || !btn) return;
    const dist = sc.scrollHeight - sc.scrollTop - sc.clientHeight;
    const detached = btn.id === "super-jump" && typeof isSuperDetached === "function" && isSuperDetached();
    btn.hidden = !(sc.clientHeight > 0 && (dist > 160 || detached));
    if (btn.id === "super-jump") {
      const lbl = detached ? "回到最新对话" : "回到底部";
      btn.setAttribute("aria-label", lbl);
      btn.title = lbl;
    }
  }
  function syncAllJumpBtns() {
    syncJumpBtn($("#super-thread")?.parentElement, $("#super-jump"));
    syncJumpBtn($("#x-thread")?.parentElement, $("#x-jump"));
    syncJumpBtn($("#thread"), $("#d-jump"));
  }

  function route() {
    syncHistoryIndex();
    let h = location.hash;
    if (h === "#/auto") {
      const legacyMap = { inbox: "#/eval", threads: "#/eval", memory: "#/memory", timers: "#/timers", hooks: "#/hooks", settings: "#/settings" };
      replaceHash(legacyMap[store.get("autoTab", "inbox")] || "#/eval");
      h = location.hash;
    }
    if (h === "#/prefs") {
      settingsTab = "local"; store.set("settingsTab", "local");
      replaceHash("#/settings");
      h = location.hash;
    }
    let next = null, id = null, subTab = null;
    const qIdx = h.indexOf("?");
    const hPath = qIdx >= 0 ? h.slice(0, qIdx) : h;
    const hQuery = qIdx >= 0 ? new URLSearchParams(h.slice(qIdx + 1)) : null;
    if (hPath.startsWith("#/p/")) { next = "pane"; id = decodeURIComponent(hPath.slice(4)); }
    else if (hPath.startsWith("#/x/")) { next = "ext"; id = decodeURIComponent(hPath.slice(4)); }
    else if (hPath.startsWith("#/h/")) { next = "ext"; id = "h:" + decodeURIComponent(hPath.slice(4)); }
    else if (hPath === "#/file") { next = "file"; id = JSON.stringify([hQuery?.get("path"), hQuery?.get("machine")]); }
    else if (hPath === "#/collie") next = "collie";
    else if (hPath === "#/eval" || hPath.startsWith("#/eval/")) { next = "eval"; }
    else if (hPath === "#/trace" || hPath.startsWith("#/trace/")) { replaceHash("#/eval"); h = "#/eval"; next = "eval"; }
    else if (hPath === "#/memory" || hPath.startsWith("#/memory/")) { next = "memory"; subTab = hPath.slice(9); if (["active", "notes", "skills", "archive"].includes(subTab)) { memTab = subTab; store.set("memTab", subTab); } }
    else if (hPath === "#/timers") next = "timers";
    else if (hPath === "#/hooks") next = "hooks";
    else if (hPath === "#/settings" || hPath.startsWith("#/settings/")) { next = "settings"; subTab = hPath.slice(11); if (subTab === "collie" || subTab === "local") { settingsTab = subTab; store.set("settingsTab", subTab); } }
    else if (hPath === "#/devices") next = "devices";
    else if (!narrow()) {
      let dest = "#/collie";
      if (!booted && !h) {
        const last = store.get("last", "#/collie");
        const ok = last.startsWith("#/p/") ? !!find(decodeURIComponent(last.slice(4))) : /^#\/(collie|eval|trace|memory|timers|hooks|settings|devices)(\/[a-z]+)?$/.test(last);
        if (ok) dest = last;
      }
      replaceHash(dest);
      h = dest;
      if (h.startsWith("#/p/")) { next = "pane"; id = decodeURIComponent(h.slice(4)); }
      else next = h.slice(2).split("/")[0];
    }
    if (next && next !== "file") store.set("last", hPath);
    const rawEntry = next === "collie" ? (hQuery?.get("entry") || "") : "";
    const jumpEntry = /^e[1-9][0-9]*$/.test(rawEntry) ? rawEntry : "";
    if (jumpEntry) {
      hQuery.delete("entry");
      const restQ = hQuery.toString();
      replaceHash(restQ ? `${hPath}?${restQ}` : hPath);
    }
    if (hQuery?.get("quotas") === "1") {
      replaceHash(hPath);
      setTimeout(() => { toggleQuotaPop(true); loadQuotas(true); }, 80);
    }
    if (next === view && id === (next === "ext" ? extCur : current)) {
      if (PANEL_VIEWS.has(next) && (panelRead?.route !== location.hash || panelRead?.tab !== PANEL_META[next]?.cur?.())) openPanel(next);
      if (jumpEntry) jumpToEntry(jumpEntry);
      return;
    }
    saveCurrentScroll();
    if (view === "file") cancelWideFile();
    if ($("#app")?.classList.contains("has-file") && (next === "file" || matchMedia("(max-width: 1000px)").matches)) closeFilePane();
    if (view === "ext" && (next !== "ext" || id !== extCur)) { closeExt(); }
    if (view === "pane" && (next !== "pane" || id !== current)) closeStream();
    if (PANEL_VIEWS.has(view) && next !== view) { clearInterval(autoTimer); cancelPanelRead(); }
    if (view === "devices" && next !== "devices") clearInterval(devTimer);
    if (next !== "collie") { pendingOpen = false; hideSelectionQuote?.(); toggleNotebookPop?.(false); }
    view = next;
    current = next === "ext" ? null : id;
    extCur = next === "ext" ? id : null;
    document.body.classList.toggle("show-main", !!next);
    document.body.classList.toggle("reader-mode", next === "file");
    $("#v-collie").hidden = next !== "collie";
    $("#v-panel").hidden = !PANEL_VIEWS.has(next);
    $("#v-devices").hidden = next !== "devices";
    $("#v-ext").hidden = next !== "ext";
    $("#detail").hidden = next !== "pane";
    if ($("#v-file")) $("#v-file").hidden = next !== "file";
    const activeViewEl = next === "collie" ? $("#v-collie") : PANEL_VIEWS.has(next) ? $("#v-panel") : next === "devices" ? $("#v-devices") : next === "ext" ? $("#v-ext") : next === "pane" ? $("#detail") : next === "file" ? $("#v-file") : null;
    const slot = activeViewEl?.querySelector("[data-head-slot]"), topTools = $("#top-tools");
    if (slot && topTools && topTools.parentNode !== slot) slot.append(topTools);
    renderSide();
    const saved = scrollByRoute.get(routeKeyFor(next, id));
    pendingScrollRestore = !jumpEntry && saved && !saved.atBottom ? { key: routeKeyFor(next, id), top: saved.top, until: Date.now() + 1200 } : null;
    if (next === "collie") { renderSuper({ onRouteEnter: !jumpEntry, preservePos: !!jumpEntry }); renderTarget(true); syncSuperDraftUI?.(); syncNotebookBadge?.(); prefetchNotebook?.(); if (!narrow()) $("#super-input").focus(); }
    if (PANEL_VIEWS.has(next)) openPanel(next);
    if (next === "devices") openDevices();
    if (next === "ext") openExt(id);
    if (next === "file") openWideFile(hQuery?.get("path") || "", hQuery?.get("machine") ?? undefined);
    if (next === "pane") {
      $("#gone").hidden = true;
      const th = $("#thread");
      if (!(th._threadKey === "p:" + id && th._msgs && th.childElementCount > 0)) {
        resetChat();
      }
      renderHead();
      openStream();
      if (!narrow()) $("#input").focus();
    }
    booted = true;
    requestAnimationFrame(() => {
      const sc = viewScroller(view);
      const curKey = routeKeyFor(view, view === "ext" ? extCur : current);
      if (pendingScrollRestore && pendingScrollRestore.key === curKey) {
        if (sc) sc.scrollTop = pendingScrollRestore.top;
      } else if (saved?.atBottom && (view === "pane" || view === "ext") && sc && sc.scrollHeight > sc.clientHeight) {
        sc.scrollTop = sc.scrollHeight;
      }
      syncAllJumpBtns();
    });
    if (jumpEntry) jumpToEntry(jumpEntry);
  }
  addEventListener("popstate", route);
  addEventListener("hashchange", route);
  addEventListener("resize", () => { if (booted && !view && !narrow()) route(); });

  // ───────────────────────────── Collie (super-agent) view
  const expandedEvents = new Set();
  const workerDetailCache = new Map(); // workerName -> full worker object
  const workerDetailState = new Map(); // workerName -> "loading" | "error"
  function resolveWorker(w) {
    if (!w || !w.ended || !w.detail_pending) return w;
    const cached = workerDetailCache.get(w.name);
    if (!cached) return w;
    return { ...w, ...cached, detail_pending: false };
  }
  async function loadWorkerDetail(name) {
    if (!name) return null;
    if (workerDetailCache.has(name)) return workerDetailCache.get(name);
    if (workerDetailState.get(name) === "loading") return null;
    workerDetailState.set(name, "loading");
    if (view === "collie") scheduleSuperRender({ preservePos: true });
    try {
      const r = await api(`/api/super/worker/${encodeURIComponent(name)}`);
      if (r?.worker) {
        workerDetailCache.set(name, r.worker);
        workerDetailState.delete(name);
        return r.worker;
      }
      workerDetailState.set(name, "error");
      return null;
    } catch {
      workerDetailState.set(name, "error");
      return null;
    } finally {
      if (view === "collie") scheduleSuperRender({ preservePos: true });
    }
  }

  // ───────────────────────────── Shared deliverable file helpers (used by #notebook-pop)
  const DELIV_DL_ONLY_EXTS = new Set([
    "doc", "docx", "xls", "xlsx", "ppt", "pptx",
    "zip", "tar", "gz", "tgz", "7z", "rar",
    "mp4", "mov", "webm", "m4v",
  ]);
  function delivExtOf(p) {
    const clean = String(p || "").split(/[?#]/)[0].replace(/:\d+(?:[-:]\d+)?$/, "");
    const dot = clean.lastIndexOf(".");
    return dot >= 0 ? clean.slice(dot + 1).toLowerCase() : "";
  }
  function deliverableMachineObj(machineId) {
    const id = String(machineId || "").trim();
    return (state.machines || []).find((m) => (m.local ? "" : m.id) === id || m.id === id) || null;
  }
  function openDeliverable(path, machine, triggerEl = null, forceDownload = false) {
    if (!path) return;
    const ext = artifactUI?.extOf ? artifactUI.extOf(path) : delivExtOf(path);
    const isVid = Boolean(window.CollieArtifacts?.isVideoPath?.(path));
    const canPreview = !isVid && !DELIV_DL_ONLY_EXTS.has(ext);
    const knownMachine = machine === undefined || machine === null ? undefined : String(machine);
    if (forceDownload || !canPreview) {
      if (artifactUI?.downloadArtifact) {
        artifactUI.downloadArtifact(path, knownMachine, triggerEl);
      }
      return;
    }
    if (knownMachine) {
      location.hash = wideFileHash(path, knownMachine);
      return;
    }
    openFile(path, triggerEl, knownMachine);
  }
  function superMsgActs(e, at) {
    if (!e?.id) return "";
    return `<div class="msg-acts">
      <button type="button" data-copy="${esc(e.id)}" title="复制">${ICON_COPY}</button>
      <button type="button" class="re-btn" data-re="${esc(e.id)}" title="引用回复">${ICON_QUOTE}</button>
      ${at ? `<span class="t">${esc(sepTime(at))}</span>` : ""}</div>`;
  }
  function superMineActs(e, at) {
    if (!e?.id) return "";
    return `<div class="msg-acts">${at ? `<span class="t">${esc(sepTime(at))}</span>` : ""}
      <button type="button" data-copy="${esc(e.id)}" title="复制">${ICON_COPY}</button></div>`;
  }
  // Keep only the current window of rows. Compare the exact inputs so an
  // edited message, local fold or delivery receipt invalidates just that row.
  let superRows = new Map();
  function patchSuperChunks(box, chunks) {
    const prevMap = box._chunkMap;
    if (!(prevMap instanceof Map) || box.children.length !== prevMap.size) return false;
    const nextMap = new Map();
    const nextNodes = [];
    const tpl = document.createElement("template");
    for (const c of chunks) {
      let node = prevMap.get(c.key);
      if (node && node._chunkHtml === c.html) {
        prevMap.delete(c.key);
      } else {
        tpl.innerHTML = c.html;
        if (tpl.content.childElementCount !== 1) return false;
        node = tpl.content.firstElementChild;
        node._chunkKey = c.key;
        node._chunkHtml = c.html;
      }
      nextMap.set(c.key, node);
      nextNodes.push(node);
    }
    for (const stale of prevMap.values()) stale.remove();
    for (let i = 0; i < nextNodes.length; i++) {
      const want = nextNodes[i];
      const cur = box.children[i];
      if (cur !== want) box.insertBefore(want, cur || null);
    }
    box._chunkMap = nextMap;
    return true;
  }
  function indexSuperChunks(box, chunks) {
    if (typeof Node !== "undefined" && box instanceof Node && box.children.length === chunks.length) {
      const nextMap = new Map();
      for (let i = 0; i < chunks.length; i++) {
        const el = box.children[i];
        el._chunkKey = chunks[i].key;
        el._chunkHtml = chunks[i].html;
        nextMap.set(chunks[i].key, el);
      }
      box._chunkMap = nextMap;
    } else {
      box._chunkMap = null;
    }
  }
  const routerModelMachine = (r) => {
    if (r?.machine || r?.alive) return r.machine || "";
    const ms = runnableMachines();
    const rk = r?.kind === "antigravity" ? "agy" : r?.kind || "claude";
    return ms.find((m) => !m.agents || m.agents.includes(rk))?.id || ms[0]?.id || "";
  };
  // Which model Collie itself runs with, next to its status.
  async function renderRouterModel(r) {
    const el = $("#router-model");
    const rm = routerModelMachine(r);
    const key = [r.kind, rm, r.model, r.effort, r.pending].join("|");
    if (el._key === key) return;
    el._key = key;
    let model = r.model;
    if (!model && r.kind) model = (await modelsFor(r.kind === "antigravity" ? "agy" : r.kind, rm)).default || "";
    if (el._key !== key) return;
    const parts = [];
    if (model) parts.push(esc(model.split("/").pop()) + (r.model ? "" : "（默认）"));
    if (r.effort) parts.push("思考 " + esc(EFFORT_LABEL[r.effort] || r.effort));
    el.innerHTML = parts.join(" · ") + (r.pending ? ` <button type="button" class="pending" data-act="router-restart" title="Collie 的模型设置改过了，点这里重启 Collie">重启后生效</button>` : "");
    el.title = `Collie 自己用的模型${model ? "：" + model : ""}${r.effort ? "，思考强度 " + r.effort : ""}（点击可直接切换）`;
  }
  // A worker's comings and goings: its spawn line shows where it stands, and
  // a dialog waiting on the human shows as a card below. Reports and errors stay.
  const CHATTER = /\s(完成了一轮|等你确认|已停止|已退出)$/;
  const workerChatter = (e) => e.ref && e.ref !== ROUTER && (e.tone === "done" || e.tone === "info" || e.tone === "blocked") && CHATTER.test(e.text);
  // Messages waiting for Collie itself (an older hub only counts them all).
  const routerQueued = () => sup.queued_router ?? sup.queued;
  // Messages you sent that the hub's stream hasn't shown yet.
  // Keep only unresolved POSTs in this tab. Reloading never replays a request.
  let pendingSays = [];
  try {
    pendingSays = JSON.parse(sessionStorage.getItem("collie.outbox") || "[]")
      .filter((m) => m.body?.client_id && typeof m.text === "string")
      .map((m) => ({ ...m, phase: "uncertain" }));
  } catch {}
  let storageWarned = false;
  function storageWarning() {
    if (!storageWarned) toast("本地存储不可用，刷新可能丢失草稿或待确认消息", "attn");
    storageWarned = true;
  }
  function saveOutbox() {
    try {
      sessionStorage.setItem("collie.outbox", JSON.stringify(pendingSays.filter((m) => !m.id)));
    } catch { storageWarning(); }
  }
  // Items dismissed locally via × or 已看 before the hub's next stream frame lands.
  const dismissedLocal = new Set();
  // Optimistic local picks for --opt cards before the hub's next stream frame lands.
  const pickedReplyOpts = new Map(); // entryId -> { state, text, at, sending }
  for (const m of pendingSays) {
    if (m.decision) pickedReplyOpts.set(m.body.re, { state: m.decision, text: m.text, at: m.at, uncertain: true });
  }
  // Currently open inline free-reply box on a decision card, plus draft text per card.
  let openInlineDecisionId = "";
  let composingInlineId = "";
  const inlineDecisionDrafts = new Map();

  function syncInlineDecisionInputs(root) {
    if (!root?.querySelectorAll) return;
    for (const inp of root.querySelectorAll("input[data-inline-input]")) {
      const id = inp.dataset?.inlineInput;
      if (!id) continue;
      const draft = inlineDecisionDrafts.get(id) || "";
      if (document.activeElement !== inp && composingInlineId !== id && inp.value !== draft) {
        inp.value = draft;
      }
      const btn = inp.closest?.("form.reply-inline")?.querySelector(".reply-inline-send");
      if (btn) btn.disabled = !inp.value.trim();
    }
  }
  function activeInlineDecisionInput(box) {
    if (!box) return null;
    const ae = document.activeElement;
    if (ae && ae.dataset?.inlineInput && (!box.contains || box.contains(ae))) return ae;
    if (composingInlineId && box.querySelector) {
      return box.querySelector(`input[data-inline-input="${CSS.escape(composingInlineId)}"]`);
    }
    return null;
  }
  function directChildOf(parent, node) {
    let cur = node;
    while (cur && cur.parentElement && cur.parentElement !== parent) cur = cur.parentElement;
    return cur && cur.parentElement === parent ? cur : null;
  }
  function domNodeSig(n) {
    return n.nodeType === 1 ? n.outerHTML : (n.nodeValue || "");
  }
  function domNodesMatch(a, b) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (domNodeSig(a[i]) !== domNodeSig(b[i])) return false;
    }
    return true;
  }
  function patchSuperAroundActiveInline(box, scroller, html, activeInput) {
    const id = activeInput?.dataset?.inlineInput;
    if (!id || openInlineDecisionId !== id) return false;
    if (typeof document.createElement !== "function" || !box.insertBefore || !box.appendChild) return false;
    const liveRow = directChildOf(box, activeInput);
    if (!liveRow) return false;
    const tmp = document.createElement("div");
    tmp.innerHTML = html;
    const nextDec = tmp.querySelector?.(`.decision-wrap[data-decision="${CSS.escape(id)}"]`);
    if (!nextDec) return false;
    const nextRow = directChildOf(tmp, nextDec);
    if (!nextRow) return false;

    const liveBefore = [];
    for (let n = box.firstChild; n && n !== liveRow; n = n.nextSibling) liveBefore.push(n);
    const liveAfter = [];
    for (let n = liveRow.nextSibling; n; n = n.nextSibling) liveAfter.push(n);
    const nextBefore = [];
    for (let n = tmp.firstChild; n && n !== nextRow; n = n.nextSibling) nextBefore.push(n);
    const nextAfter = [];
    for (let n = nextRow.nextSibling; n; n = n.nextSibling) nextAfter.push(n);

    const beforeChanged = !domNodesMatch(liveBefore, nextBefore);
    const beforeTop = beforeChanged && liveRow.getBoundingClientRect ? liveRow.getBoundingClientRect().top : null;
    if (beforeChanged) {
      for (const n of liveBefore) n.remove();
      for (const n of nextBefore) box.insertBefore(n, liveRow);
    }
    if (!domNodesMatch(liveAfter, nextAfter)) {
      for (const n of liveAfter) n.remove();
      for (const n of nextAfter) box.appendChild(n);
    }
    liveRow.classList?.toggle("cont", Boolean(nextRow.classList?.contains("cont")));
    const liveDec = liveRow.querySelector?.(`.decision-wrap[data-decision="${CSS.escape(id)}"]`);
    if (liveDec) {
      const receded = Boolean(nextDec.classList?.contains("is-receded"));
      liveDec.classList.toggle("is-receded", receded);
      liveDec.querySelector?.(".reply-opts")?.classList.toggle("is-receded", receded);
    }
    syncInlineDecisionInputs(box);
    if (beforeTop != null && scroller && liveRow.getBoundingClientRect) {
      const delta = liveRow.getBoundingClientRect().top - beforeTop;
      if (Math.abs(delta) > 0.5) scroller.scrollTop += delta;
    }
    return true;
  }
  let dismissAllBusy = false;
  const ICON_X = `<svg viewBox="0 0 24 24"><path d="M7 7l10 10M17 7L7 17"/></svg>`;
  const ICON_RECEIPT_CHK = `<svg class="rr-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>`;
  const ICON_EDIT_MINI = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z"/></svg>`;
  const ICON_SEND_MINI = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 19V5M5 12l7-7 7 7"/></svg>`;
  let pendingOpen = false, pendingBarSig = "", pendingListSig = "", flashEntry = { id: "", until: 0 }, jumpSeq = 0, jumpBusy = false, jumpScrollUntil = 0;
  let prevCrewSig = "";

  function optimisticallyResolved(id, list = liveEntries()) {
    if (dismissedLocal.has(id) || pickedReplyOpts.has(id)) return true;
    if (!pendingSays.length) return false;
    if (pendingSays.some((m) => m.phase !== "uncertain" && m.re?.entry === id)) return true;
    if (!pendingSays.some((m) => m.phase !== "uncertain" && !m.re?.entry)) return false;
    const idx = list.findIndex((e) => e.id === id);
    if (idx < 0) return false;
    for (let j = idx + 1; j < list.length; j++) {
      if (list[j].role === "collie") return false;
    }
    return true;
  }
  function optimisticallyReceded(id, list = liveEntries()) {
    if (!id || dismissedLocal.has(id) || pickedReplyOpts.has(id)) return false;
    if (!pendingSays.some((m) => m.phase !== "uncertain" && !m.re?.entry)) return false;
    const idx = list.findIndex((e) => e.id === id);
    if (idx < 0) return false;
    const e = list[idx];
    if (!e || e.role !== "collie" || !Array.isArray(e.options) || !e.options.length) return false;
    for (let j = idx + 1; j < list.length; j++) {
      if (list[j].role === "collie") return false;
    }
    return true;
  }
  function resolveDecisionInfo(e, idx, allEntries) {
    if (!e || !e.id) return null;
    const local = pickedReplyOpts.get(e.id);
    if (local) return local;
    if (dismissedLocal.has(e.id)) {
      return { state: "dismissed", text: "", at: new Date().toISOString(), sending: true };
    }
    const p = e.pick;
    if (p && p.state && p.state !== "receded") {
      return { state: p.state, text: p.choice || "", at: p.at || "", by: p.by || "", sending: false };
    }
    // Legacy fallback when entry has no Pick metadata yet: check if a user reply quoted this card.
    const opts = Array.isArray(e.options) ? e.options.filter((o) => typeof o === "string" && o.trim()) : [];
    for (let j = idx + 1; j < allEntries.length; j++) {
      const nxt = allEntries[j];
      if (nxt.role === "user" && nxt.phase !== "uncertain" && nxt.re?.entry === e.id) {
        const txt = String(nxt.text || "").trim();
        const hit = opts.find((o) => o === txt);
        return { state: hit ? "picked" : "custom", text: hit || txt, at: nxt.at || "", sending: nxt.phase === "sending" };
      }
    }
    return null;
  }
  function activePending() {
    const list = sup.pending || [];
    if (!list.length) return [];
    const entries = pendingSays.length ? liveEntries() : sup.entries;
    return list.filter((p) => p?.id && !optimisticallyResolved(p.id, entries));
  }
  function renderPendingBar() {
    const wrap = $("#pending-wrap"), bar = $("#pending-bar"), listEl = $("#pending-list");
    if (!wrap || !bar || !listEl) return;
    const list = activePending();
    if (list.length < 2) pendingOpen = false;
    if (!list.length) {
      wrap.hidden = true;
      wrap.classList.remove("open");
      listEl.hidden = true;
      pendingBarSig = pendingListSig = "";
      return;
    }
    wrap.hidden = false;
    wrap.classList.toggle("open", pendingOpen);
    const latest = list[list.length - 1];
    const barSig = `${list.length}:${latest.id}:${latest.summary}`;
    if (barSig !== pendingBarSig) {
      pendingBarSig = barSig;
      if (list.length === 1) {
        bar.innerHTML = `<button type="button" class="pending-main" data-goto-pending="${esc(latest.id)}" title="${esc(latest.summary)}">
            <span class="pending-dot"></span><span class="pending-label">待你确认</span><span class="pending-sep">·</span><span class="pending-sum">${esc(latest.summary)}</span>
          </button><button type="button" class="pending-x" data-dismiss="${esc(latest.id)}" title="忽略" aria-label="忽略">${ICON_X}</button>`;
      } else {
        bar.innerHTML = `<button type="button" class="pending-main" data-toggle-pending aria-expanded="${pendingOpen}" title="${esc(latest.summary)}">
            <span class="pending-dot"></span><span class="pending-label">待你确认 (${list.length})</span><span class="pending-sep">·</span><span class="pending-sum">${esc(latest.summary)}</span>
            <svg class="pending-chev" viewBox="0 0 24 24"><path d="M7 14l5-5 5 5"/></svg>
          </button><button type="button" class="pending-dismiss-all" data-dismiss-all title="略过全部 ${list.length} 条待处理">全部略过</button>`;
      }
    } else {
      bar.querySelector("[data-toggle-pending]")?.setAttribute("aria-expanded", String(pendingOpen));
    }
    if (list.length >= 2 && pendingOpen) {
      const listSig = JSON.stringify(list.map((p) => [p.id, p.summary, p.at]));
      if (listSig !== pendingListSig) {
        pendingListSig = listSig;
        const items = [...list].reverse();
        listEl.innerHTML = items.map((p) => `<div class="pending-item">
          <button type="button" class="pending-jump" data-goto-pending="${esc(p.id)}" title="${esc(p.summary)}">
            <span class="pending-dot"></span><span class="pending-sum">${esc(p.summary)}</span><span class="pending-time">${esc(sepTime(p.at))}</span>
          </button><button type="button" class="pending-x" data-dismiss="${esc(p.id)}" title="忽略" aria-label="忽略">${ICON_X}</button>
        </div>`).join("");
      }
      listEl.hidden = false;
    } else {
      listEl.hidden = true;
      pendingListSig = "";
    }
  }
  async function dismissPending(id) {
    if (!id || dismissedLocal.has(id)) return;
    dismissedLocal.add(id);
    if (openInlineDecisionId === id) openInlineDecisionId = "";
    if (replyTo?.entry === id && !replyTo.excerpt && !$("#super-input")?.value?.trim()) setReply(null);
    renderSide();
    scheduleSuperRender();
    try {
      await api("/api/super/dismiss", { body: { id } });
    } catch (err) {
      dismissedLocal.delete(id);
      renderSide();
      scheduleSuperRender();
      toast(err.message, "attn");
    }
  }
  async function dismissAllPending() {
    if (dismissAllBusy) return;
    const list = activePending();
    if (!list.length) return;
    dismissAllBusy = true;
    const ids = list.map((p) => p.id);
    for (const id of ids) dismissedLocal.add(id);
    pendingOpen = false;
    openInlineDecisionId = "";
    if (replyTo?.entry && ids.includes(replyTo.entry) && !replyTo.excerpt && !$("#super-input")?.value?.trim()) setReply(null);
    renderSide();
    scheduleSuperRender();
    try {
      await api("/api/super/dismiss-all", { body: { thread: "chat:main" } });
    } catch (err) {
      for (const id of ids) dismissedLocal.delete(id);
      renderSide();
      scheduleSuperRender();
      toast(err.message, "attn");
    } finally {
      dismissAllBusy = false;
    }
  }

  // Older chat, loaded a page at a time when you ask: the hub only sends the
  // latest 200 lines. olderMore: whether there is more before that.
  // Long-distance jumps load a bounded bidirectional anchorWindow around a target id.
  let older = [], olderMore = null, olderBusy = false, olderFailed = false;
  let anchorWindow = null; // null | { entries: [], more: boolean, moreNewer: boolean }
  let newerBusy = false, newerFailed = false;
  let superWindowGen = 0, olderReqId = 0, newerReqId = 0;
  let prevSupTail = [];
  let superScrollRAF = 0;

  function syncOlderAcrossTailSlide() {
    const next = sup.entries;
    if (next === prevSupTail) return;
    const prev = prevSupTail;
    prevSupTail = next;
    if (!older.length || !prev.length || !next.length) return;
    const firstNextId = next[0]?.id;
    if (!firstNextId || prev[0]?.id === firstNextId) return;
    const idx = prev.findIndex((e) => e.id === firstNextId);
    if (idx > 0) {
      const olderIds = new Set(older.map((e) => e.id).filter(Boolean));
      const dropped = prev.slice(0, idx).filter((e) => !e.id || !olderIds.has(e.id));
      if (dropped.length) older = [...older, ...dropped];
    }
  }
  function liveEntries() {
    syncOlderAcrossTailSlide();
    const have = new Set(sup.entries.map((e) => e.id));
    if (pendingSays.length) {
      const clients = new Set(sup.entries.map((e) => e.client_id).filter(Boolean));
      const keep = pendingSays.filter((m) => !have.has(m.id) && !clients.has(m.body.client_id));
      if (keep.length !== pendingSays.length) { pendingSays = keep; saveOutbox(); }
    }
    const old = older.length ? older.filter((e) => !have.has(e.id)) : [];
    return old.length || pendingSays.length ? [...old, ...sup.entries, ...pendingSays] : sup.entries;
  }
  function chatEntries() {
    const live = liveEntries();
    return anchorWindow ? anchorWindow.entries : live;
  }
  const isSuperDetached = () => !!anchorWindow;
  function reconcileAnchorWithLive() {
    if (!anchorWindow) return false;
    const liveIds = new Set(sup.entries.map((e) => e.id).filter(Boolean));
    const overlapIdx = anchorWindow.entries.findIndex((e) => e.id && liveIds.has(e.id));
    if (overlapIdx < 0 && anchorWindow.moreNewer) return false;
    older = overlapIdx >= 0
      ? anchorWindow.entries.slice(0, overlapIdx).filter((e) => !e.id || !liveIds.has(e.id))
      : anchorWindow.entries.filter((e) => !e.id || !liveIds.has(e.id));
    olderMore = anchorWindow.more;

    anchorWindow = null;
    newerBusy = false;
    newerFailed = false;
    return true;
  }
  function returnToLiveTail({ scrollBottom = true, cancelJump = true, keepOlder = false, render = true } = {}) {
    if (cancelJump) ++jumpSeq;
    ++superWindowGen;
    ++olderReqId;
    ++newerReqId;
    jumpBusy = false;
    olderBusy = false;
    newerBusy = false;
    olderFailed = false;
    newerFailed = false;
    anchorWindow = null;
    if (!keepOlder) {
      older = [];
      olderMore = null;
    }
    pendingScrollRestore = null;
    if (scrollBottom) {
      flashEntry = { id: "", until: 0 };
      jumpScrollUntil = 0;
    }
    if (render && view === "collie") {
      renderSuper({ forceDom: true, scrollBottom });
    }
  }
  // Visible-message scroll anchor for main Collie chat:
  // keeps scrolled-up readers pinned to their exact message across SSE redraws,
  // chrome strip height changes (#crew / #pending-wrap), and loadOlder()/loadNewer() updates.
  let superUserScrolledAt = 0;
  let superProgScrollUntil = 0;
  function markSuperProgScroll(ms = 140) {
    superProgScrollUntil = Math.max(superProgScrollUntil, Date.now() + ms);
  }
  function bindSuperScrollGuard() {
    const sc = $("#super-thread")?.parentElement;
    if (!sc || sc._superGuardBound || typeof sc.addEventListener !== "function") return;
    sc._superGuardBound = true;
    let lastST = sc.scrollTop || 0;
    const abortProg = () => {
      superUserScrolledAt = Date.now();
      jumpScrollUntil = 0;
      if (typeof cancelAnimationFrame === "function" && superScrollRAF) {
        cancelAnimationFrame(superScrollRAF);
        superScrollRAF = 0;
      }
    };
    for (const ev of ["wheel", "touchstart", "pointerdown"]) {
      sc.addEventListener(ev, abortProg, { passive: true });
    }
    sc.addEventListener("scroll", () => {
      const curST = sc.scrollTop || 0;
      const movedUp = curST < lastST - 1;
      lastST = curST;
      if (movedUp && Date.now() > superProgScrollUntil) abortProg();
      if (curST > 60) olderFailed = false;
      const distFromBottom = (sc.scrollHeight || 0) - curST - (sc.clientHeight || 0);
      if (distFromBottom > 100) newerFailed = false;
      if (
        canLoadNewer() &&
        !newerBusy &&
        !newerFailed &&
        !jumpBusy &&
        Date.now() > jumpScrollUntil &&
        (sc.scrollHeight || 0) > (sc.clientHeight || 0) + 100 &&
        distFromBottom < 80
      ) {
        loadNewer(true);
      }
    }, { passive: true });
  }
  bindSuperScrollGuard();

  function captureSuperAnchor(box, sc) {
    if (!box || !sc) return null;
    const prevST = sc.scrollTop || 0;
    const prevSH = sc.scrollHeight || 0;
    const anchors = [];
    if (typeof box.querySelectorAll === "function" && typeof sc.getBoundingClientRect === "function") {
      const sr = sc.getBoundingClientRect();
      const nodes = box.querySelectorAll("[data-id]");
      for (const n of nodes) {
        const id = n.dataset?.id;
        if (!id || typeof n.getBoundingClientRect !== "function") continue;
        const nr = n.getBoundingClientRect();
        if (nr.bottom < sr.top - 4) continue;
        anchors.push({ id, relTop: nr.top - sr.top });
        if (anchors.length >= 3) break;
      }
    }
    return { prevST, prevSH, anchors };
  }
  function restoreSuperAnchor(box, sc, snap) {
    if (!box || !sc || !snap) return false;
    let targetST = null;
    if (snap.anchors?.length && typeof box.querySelector === "function" && typeof sc.getBoundingClientRect === "function") {
      const sr = sc.getBoundingClientRect();
      for (const a of snap.anchors) {
        const node = box.querySelector(`[data-id="${CSS.escape(a.id)}"]`);
        if (!node || typeof node.getBoundingClientRect !== "function") continue;
        const nr = node.getBoundingClientRect();
        const delta = (nr.top - sr.top) - a.relTop;
        if (Math.abs(delta) > 0.5) targetST = Math.max(0, (sc.scrollTop || 0) + delta);
        else targetST = sc.scrollTop || 0;
        break;
      }
    }
    if (targetST === null) {
      const dSH = (sc.scrollHeight || 0) - snap.prevSH;
      if (Math.abs(dSH) > 0.5) targetST = Math.max(0, snap.prevST + dSH);
    }
    if (targetST !== null && Math.abs(targetST - (sc.scrollTop || 0)) > 0.5) {
      const prevOA = sc.style ? sc.style.overflowAnchor : "";
      if (sc.style) sc.style.overflowAnchor = "none";
      markSuperProgScroll(120);
      sc.scrollTop = targetST;
      if (sc.style) sc.style.overflowAnchor = prevOA;
      return true;
    }
    return false;
  }

  // More before/after what is shown? Until asked, guess older from a full page.
  const canLoadOlder = () => anchorWindow ? !!anchorWindow.more : (olderMore ?? !!sup.earlier);
  const canLoadNewer = () => anchorWindow ? !!anchorWindow.moreNewer : false;

  async function loadOlder(keepPos = true) {
    if (olderBusy || jumpBusy) return false;
    const wGen = superWindowGen;
    const list = anchorWindow ? anchorWindow.entries : liveEntries();
    const first = list.find((e) => e.id);
    if (!first || !canLoadOlder()) return false;
    const reqId = ++olderReqId;
    olderBusy = true;
    olderFailed = false;
    const box = $("#super-thread");
    const scroller = box.parentElement;
    const preBusySnap = keepPos ? captureSuperAnchor(box, scroller) : null;
    renderSuper({ preservePos: true });
    if (keepPos && preBusySnap) restoreSuperAnchor(box, scroller, preBusySnap);
    let added = false;
    try {
      const r = await api(`/api/super/earlier?before=${encodeURIComponent(first.id)}`);
      if (reqId !== olderReqId || wGen !== superWindowGen) return false;
      const batch = Array.isArray(r?.entries) ? r.entries : [];
      if (anchorWindow) {
        if (batch.length) {
          const have = new Set(anchorWindow.entries.map((e) => e.id).filter(Boolean));
          const add = batch.filter((e) => !e.id || !have.has(e.id));
          if (add.length) {
            anchorWindow.entries = [...add, ...anchorWindow.entries];
            if (anchorWindow.entries.length > 360) {
              anchorWindow.entries.length = 360;
              anchorWindow.moreNewer = true;
            }
            added = true;
          }
        }
        anchorWindow.more = batch.length ? !!r.more : false;
      } else {
        if (batch.length) {
          const have = new Set(older.map((e) => e.id).filter(Boolean));
          const add = batch.filter((e) => !e.id || !have.has(e.id));

          if (add.length) {
            older = [...add, ...older];
            added = true;
          }
        }
        olderMore = batch.length ? !!r.more : false;
      }
    } catch (e) {
      if (reqId !== olderReqId || wGen !== superWindowGen) return false;
      olderFailed = true;
      toast(e.message, "attn");
    } finally {
      if (reqId === olderReqId) olderBusy = false;
    }
    if (reqId !== olderReqId || wGen !== superWindowGen) return false;
    const snap = keepPos ? captureSuperAnchor(box, scroller) : null;
    renderSuper({ preservePos: true });
    if (keepPos && snap) {
      if (typeof cancelAnimationFrame === "function" && superScrollRAF) {
        cancelAnimationFrame(superScrollRAF);
        superScrollRAF = 0;
      }
      restoreSuperAnchor(box, scroller, snap);
      const startedAt = Date.now();
      if (typeof requestAnimationFrame === "function") {
        requestAnimationFrame(() => {
          if (superUserScrolledAt > startedAt || wGen !== superWindowGen) return;
          restoreSuperAnchor(box, scroller, snap);
        });
      }
    }
    return added;
  }

  async function loadNewer(keepPos = true) {
    if (newerBusy || jumpBusy || !anchorWindow || !canLoadNewer()) return false;
    const wGen = superWindowGen;
    let last = null;
    for (let i = anchorWindow.entries.length - 1; i >= 0; i--) {
      if (anchorWindow.entries[i]?.id) { last = anchorWindow.entries[i]; break; }
    }
    if (!last) return false;
    const reqId = ++newerReqId;
    newerBusy = true;
    newerFailed = false;
    const box = $("#super-thread");
    const scroller = box.parentElement;
    const preBusySnap = keepPos ? captureSuperAnchor(box, scroller) : null;
    renderSuper({ preservePos: true });
    if (keepPos && preBusySnap) restoreSuperAnchor(box, scroller, preBusySnap);
    let added = false;
    try {
      const r = await api(`/api/super/earlier?after=${encodeURIComponent(last.id)}`);
      if (reqId !== newerReqId || wGen !== superWindowGen || !anchorWindow) return false;
      const batch = Array.isArray(r?.entries) ? r.entries : [];
      if (batch.length) {
        const have = new Set(anchorWindow.entries.map((e) => e.id).filter(Boolean));
        const add = batch.filter((e) => !e.id || !have.has(e.id));
        if (add.length) {
          anchorWindow.entries = [...anchorWindow.entries, ...add];
          if (anchorWindow.entries.length > 360) {
            anchorWindow.entries = anchorWindow.entries.slice(-360);
            anchorWindow.more = true;
          }
          added = true;
        }
      }
      anchorWindow.moreNewer = batch.length ? !!r.more_newer : false;
      reconcileAnchorWithLive();
    } catch (e) {
      if (reqId !== newerReqId || wGen !== superWindowGen) return false;
      newerFailed = true;
      toast(e.message, "attn");
    } finally {
      if (reqId === newerReqId) newerBusy = false;
    }
    if (reqId !== newerReqId || wGen !== superWindowGen) return false;
    const snap = keepPos ? captureSuperAnchor(box, scroller) : null;
    renderSuper({ preservePos: true });
    if (keepPos && snap) {
      if (typeof cancelAnimationFrame === "function" && superScrollRAF) {
        cancelAnimationFrame(superScrollRAF);
        superScrollRAF = 0;
      }
      restoreSuperAnchor(box, scroller, snap);
      const startedAt = Date.now();
      if (typeof requestAnimationFrame === "function") {
        requestAnimationFrame(() => {
          if (superUserScrolledAt > startedAt || wGen !== superWindowGen) return;
          restoreSuperAnchor(box, scroller, snap);
        });
      }
    }
    return added;
  }

  async function jumpToEntry(id) {
    if (!id) return;
    const seq = ++jumpSeq;
    pendingOpen = false;
    renderPendingBar();
    pendingScrollRestore = null;

    const sel = `#v-collie .msg[data-id="${CSS.escape(id)}"]`;
    const scrollToTarget = (m) => {
      const foldedProc = m.closest?.("details.collie-proc");
      if (foldedProc && !foldedProc.open) {
        foldedProc.open = true;
        if (foldedProc.dataset?.procId) openSuperProcs.add(foldedProc.dataset.procId);
      }
      if (typeof cancelAnimationFrame === "function" && superScrollRAF) {
        cancelAnimationFrame(superScrollRAF);
        superScrollRAF = 0;
      }
      const sc = $("#super-thread").parentElement;
      const sr = sc.getBoundingClientRect(), mr = m.getBoundingClientRect();
      const want = Math.max(0, Math.min(sc.scrollHeight - sc.clientHeight, sc.scrollTop + (mr.top - sr.top) - Math.max(24, (sc.clientHeight - mr.height) / 2)));
      const dist = want - sc.scrollTop;
      const smooth = typeof sc.scrollTo === "function";
      const guardMs = smooth ? 700 : 140;
      markSuperProgScroll(guardMs);
      jumpScrollUntil = Date.now() + guardMs;
      if (Math.abs(dist) > sc.clientHeight * 2.2) {
        sc.scrollTop = want - Math.sign(dist) * sc.clientHeight * 0.9;
      }
      flashEntry = { id, until: Date.now() + 1650 };
      m.classList.remove("flash");
      void m.offsetWidth;
      m.classList.add("flash");
      if (smooth) sc.scrollTo({ top: want, behavior: "smooth" });
      else sc.scrollTop = want;
      syncJumpBtn(sc, $("#super-jump"));
      setTimeout(() => {
        if (flashEntry.id === id && Date.now() >= flashEntry.until) {
          document.querySelector(sel)?.classList.remove("flash");
        }
      }, 1700);
    };

    let m = document.querySelector(sel);
    if (!m && chatEntries().some((e) => e.id === id)) {
      flashEntry = { id, until: Date.now() + 1650 };
      renderSuper({ forceDom: true });
      m = document.querySelector(sel);
    }
    if (m) {
      jumpBusy = false;
      scrollToTarget(m);
      return;
    }

    if (anchorWindow && liveEntries().some((e) => e.id === id)) {
      flashEntry = { id, until: Date.now() + 1650 };
      returnToLiveTail({ scrollBottom: false, cancelJump: false, keepOlder: true });
      m = document.querySelector(sel);
      if (m) {
        scrollToTarget(m);
        return;
      }
    }

    jumpBusy = true;
    try {
      const r = await api(`/api/super/earlier?around=${encodeURIComponent(id)}`);
      if (seq !== jumpSeq || view !== "collie") return;
      const batch = Array.isArray(r?.entries) ? r.entries : [];
      if (!batch.length || !batch.some((e) => e.id === id)) {
        toast("这条消息太早了，已经不在这里");
        return;
      }
      ++superWindowGen;
      ++olderReqId;
      ++newerReqId;
      olderBusy = false;
      newerBusy = false;
      olderFailed = false;
      newerFailed = false;
      anchorWindow = {
        entries: batch,
        more: !!r.more,
        moreNewer: !!r.more_newer,
      };
      reconcileAnchorWithLive();
      flashEntry = { id, until: Date.now() + 1650 };
      renderSuper({ forceDom: true, preservePos: true });
      m = document.querySelector(sel);
      if (!m) {
        toast("这条消息太早了，已经不在这里");
        return;
      }
      scrollToTarget(m);
    } catch (err) {
      if (seq !== jumpSeq) return;
      if (err?.status === 404) toast("这条消息太早了，已经不在这里");
      else toast(err?.message || "加载消息失败", "attn");
    } finally {
      if (seq === jumpSeq) jumpBusy = false;
    }
  }
  let superPrimed = false;
  let seenSuperIds = new Set();
  const openSuperProcs = new Set();
  let superRenderRAF = 0;
  let superRenderQueued = false;
  let superRenderPendingOpts = null;

  function cancelScheduledSuperRender() {
    if (superRenderRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(superRenderRAF);
    }
    superRenderRAF = 0;
    superRenderQueued = false;
    superRenderPendingOpts = null;
  }

  let renderedRoles = "";
  function flushSnapshot(opts) {
    if (sideVersion !== sidebarVersion()) renderSide();
    if (view === "collie") renderSuper(opts);
    const roles = JSON.stringify(sup.roles);
    if (roles !== renderedRoles) {
      renderedRoles = roles;
      if (view === "collie") refreshRoleMentionPop();
      syncSuperRoleHighlight();
    }
  }

  function scheduleSuperRender(opts) {
    if (opts && typeof opts === "object") {
      superRenderPendingOpts = {
        forceDom: !!(superRenderPendingOpts?.forceDom || opts.forceDom),
        onRouteEnter: !!(superRenderPendingOpts?.onRouteEnter || opts.onRouteEnter),
        scrollBottom: !!(superRenderPendingOpts?.scrollBottom || opts.scrollBottom),
        preservePos: !!(superRenderPendingOpts?.preservePos || opts.preservePos),
      };
    }
    if (typeof requestAnimationFrame !== "function") {
      const o = superRenderPendingOpts;
      superRenderPendingOpts = null;
      flushSnapshot(o);
      return;
    }
    if (superRenderQueued) return;
    superRenderQueued = true;
    const id = requestAnimationFrame(() => {
      superRenderRAF = 0;
      superRenderQueued = false;
      const o = superRenderPendingOpts;
      superRenderPendingOpts = null;
      flushSnapshot(o);
    });
    if (superRenderQueued) superRenderRAF = id;
  }

  function renderSuper(force) {
    if (superRenderQueued && sideVersion !== sidebarVersion()) renderSide();
    const queuedOpts = superRenderPendingOpts;
    cancelScheduledSuperRender();
    const rawOpts = typeof force === "object" && force
      ? force
      : { forceDom: !!force, scrollBottom: !!force };
    const forceDom = !!(rawOpts.forceDom || queuedOpts?.forceDom);
    const onRouteEnter = !!(rawOpts.onRouteEnter || queuedOpts?.onRouteEnter);
    const scrollBottom = !!(rawOpts.scrollBottom || queuedOpts?.scrollBottom);
    const preservePos = !!(rawOpts.preservePos || queuedOpts?.preservePos);

    reconcileAnchorWithLive();
    const isDetached = !!anchorWindow;
    const jumpScrolling = Date.now() < jumpScrollUntil;

    const r = sup.router || {};
    let newestCollieId = "";
    const ids = new Set();
    for (const e of sup.entries) {
      if (!e.id) continue;
      ids.add(e.id);
      if (superPrimed && e.role === "collie" && !seenSuperIds.has(e.id)) newestCollieId = e.id;
    }
    seenSuperIds = ids;
    if (ids.size) superPrimed = true;
    $("#router-kind").textContent = KIND_LABEL[r.kind] || r.kind || "claude";
    const whereEl = $("#router-where"), whereSep = $("#router-where-sep");
    const showWhere = r.machine ? machineName(r.machine) : ((state.machines || []).some((m) => !m.local) && !isAgentlessHub((state.machines || [])[0]) ? machineName("") : "");
    if (whereEl && whereSep) {
      whereEl.textContent = showWhere;
      whereEl.hidden = whereSep.hidden = !showWhere;
    }
    const st = $("#router-status");
    const connected = liveEv?.readyState === EventSource.OPEN;
    const hasChatEntries = Array.isArray(r.chat_entries);
    const chatEntryIds = hasChatEntries ? new Set(r.chat_entries) : null;
    const showLive = connected && !r.replied && (
      r.status === "starting" || r.status === "dreaming" ||
      (r.status === "working" && (!hasChatEntries || r.chat_entries.length > 0))
    );
    st.className = "status " + collieDot(r.status);
    syncComposerBtn($("#super-composer"));
    st.innerHTML = `<span class="dot ${esc(collieDot(r.status))}"></span>${esc(r.replied ? "在收尾" : collieStatus(r.status))}`;
    st.hidden = showLive && Boolean(sup.entries.length || pendingSays.length);
    $("#router-queue").textContent = sup.paused ? "已暂停投递" : routerQueued() ? `${routerQueued()} 条事件排队中` : "";
    const wait = $("#router-wait");
    if (wait) {
      wait.textContent = sup.wake_wait?.message || "";
      wait.hidden = !wait.textContent;
    }
    const fl = $("#router-follow");
    if (fl) {
      if (sup.follow?.next) {
        fl.hidden = false;
        fl.textContent = `${whenShort(sup.follow.next)} 再看：${sup.follow.next_text || ""}`;
        fl.title = `Collie 设的下一次跟进（点击查看定时任务）：${sup.follow.next_text || ""}`;
      } else {
        fl.hidden = true;
      }
    }
    const cx = $("#router-ctx");
    if (r.handover) {
      cx.textContent = "正在交接记忆…";
    } else if (r.alive && r.context) {
      const pct = Math.min(100, Math.max(4, r.context));
      cx.innerHTML = `<span class="ctx-bar"><i style="width:${pct}%"></i></span>上下文 ${esc(r.context)}%`;
    } else {
      cx.textContent = "";
    }
    cx.classList.toggle("warn", !!r.handover || (r.rotate_at > 0 && r.context >= r.rotate_at - 10));
    cx.title = r.rotate_at > 0 ? `用到 ${r.rotate_at}% 时，Collie 会把要记住的事写进 memory/，然后换一个新会话` : "自动换会话已关闭（自动化 → 设置）";
    renderRouterModel(r);
    $$('[data-act="pause"]').forEach((b) => b.textContent = sup.paused ? "恢复投递" : "暂停投递");

    const active = sup.workers.filter(workerActive);
    if (view === "collie") renderTarget();
    const multiM = runnableMachines().length > 1 || (state.machines || []).some((m) => !m.local);
    const crewHTML = active.length ? `<span class="crew-label">执行中</span>` + active.map((w) => {
      const pane = paneOf(w.name);
      const wWhere = multiM && w.machine ? `<span class="wm">@${esc(machineName(w.machine))}</span>` : "";
      const tip = [STATUS_LABEL[workerStatus(w)] || workerStatus(w), w.task || ""].filter(Boolean).join(" · ");
      return `<span class="chip-wrap"><a class="chip" ${pane ? `href="#/p/${encodeURIComponent(pane)}"` : ""} title="${esc(tip)}"><span class="dot ${esc(workerStatus(w))}"></span>${esc(w.name)}${wWhere}<span class="k">${esc(KIND_LABEL[w.kind] || w.kind)}</span></a><button type="button" class="chip-stop" data-stop-worker="${esc(w.name)}" title="停止 ${esc(w.name)}">×</button></span>`;
    }).join("") : "";
    const box = $("#super-thread");
    const scroller = box.parentElement;
    bindSuperScrollGuard();
    const atBottom = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 80;
    const preAnchor = (!forceDom && !scrollBottom && !onRouteEnter && !jumpScrolling && (!atBottom || isDetached || preservePos)) ? captureSuperAnchor(box, scroller) : null;
    const crewChanged = crewHTML !== prevCrewSig;
    if (crewChanged) {
      prevCrewSig = crewHTML;
      $("#crew").innerHTML = crewHTML;
    }
    const allEntries = chatEntries();
    let prevRole = "";
    const chunks = [];
    const nextRows = new Map();
    const day = new Date().toDateString(), roleVersion = roleNamesSig();
    const sourceAttr = e => e.machine ? ` data-file-machine="${esc(e.machine === "hub" ? "" : e.machine)}"` : "";
    const row = (e, context, build) => {
      if (!e.id) return build();
      const old = superRows.get(e.id);
      const version = JSON.stringify([day, e.role, e.at, e.machine, e.machine && machineName(e.machine), context]);
      const item = old && old.version === version && old.text === e.text
        ? old : { version, text: e.text, html: build() };
      nextRows.set(e.id, item);
      return item.html;
    };
    const chunkKeyCounts = new Map();
    const pushChunk = (baseKey, chunkHtml) => {
      if (!chunkHtml) return;
      const n = (chunkKeyCounts.get(baseKey) || 0) + 1;
      chunkKeyCounts.set(baseKey, n);
      chunks.push({ key: n === 1 ? baseKey : `${baseKey}#${n}`, html: chunkHtml });
    };
    if (olderBusy) {
      pushChunk("earlier-top", `<div class="earlier-row">加载中…</div>`);
    } else if (isDetached && canLoadOlder()) {
      pushChunk("earlier-top", `<div class="earlier-row"><button type="button" class="btn ghost small" data-load-older>加载更早消息</button></div>`);
    }
    if (!allEntries.length) {
      pushChunk("hello", `<div class="hello"><img src="icon.svg" alt="">
        <h3>一个总控台，调度所有电脑上的 Agent</h3>
        <p>直接把目标告诉 Collie。它会结合长期记忆理解上下文、拆解子任务，在你的 Mac、Windows 或开发机上并行调度 Claude Code、Codex、Antigravity 与 Pi，只在需要你拍板或验收时汇报。</p>
        <div class="ideas">
          <button data-idea="看一下最近改动最多的三个项目，各派一个 agent 检查有没有失败的测试，最后给我一句话总结。">并行检查多个仓库的测试与构建状态</button>
          <button data-idea="每天早上 9 点帮我看一下各台电脑上任务的进展，有卡住的就告诉我。">设置工作日常态化巡检与进度汇报</button>
          <button data-idea="以后 GitHub 上有人评论 @collie 的 issue，就派一个 agent 去复现，确认后再告诉我。">接入外部 Webhook 自动响应研发事件</button>
        </div></div>`);
    } else {
      let prev = "", lastAt = 0;
      let lastUser = "", sinceUser = 0, lastEvent = "", lastCollie = "", sinceCollie = 0, lastQuoted = "";
      // Only the most recent human turn can carry a live waiting label.
      // A quoted answer to an earlier turn does not settle that newer turn.
      let waitingID = "";
      if (!isDetached) {
        for (const item of allEntries) {
          if (item.thread && item.thread !== "chat:main") continue;
          if (item.role === "user") waitingID = item.id;
          else if (item.role === "collie" && !item.interim && (!item.re || item.re.entry === waitingID)) waitingID = "";
          else if (item.role === "event" && ((item.tone === "error" && item.ref === ROUTER) || item.text === "已按你的指令中止当前编排")) waitingID = "";
        }
      }
      const pendIds = new Set(activePending().map((p) => p.id));
      const entryPending = (idx, id) => {
        if (!id) return false;
        if (sup.hasPending) return pendIds.has(id);
        if (isDetached || dismissedLocal.has(id)) return false;
        let otherCollie = false;
        for (let j = idx + 1; j < allEntries.length; j++) {
          const next = allEntries[j];
          if (next.role === "user") {
            const reId = next.re?.entry || "";
            if (reId === id || (!reId && !otherCollie)) return false;
          } else if (next.role === "collie") {
            otherCollie = true;
          }
        }
        return true;
      };
      const replyOpts = (e, idx) => {
        const opts = Array.isArray(e.options) ? e.options.filter((o) => typeof o === "string" && o.trim()) : [];
        if (opts.length) {
          // Once backend persists a terminal pick, drop optimistic local state.
          if (e.pick && e.pick.state && e.pick.state !== "receded") {
            pickedReplyOpts.delete(e.id);
            dismissedLocal.delete(e.id);
            if (openInlineDecisionId === e.id) openInlineDecisionId = "";
            if (composingInlineId === e.id) composingInlineId = "";
          }
          const isPending = entryPending(idx, e.id);
          const isReceded = !isPending && !dismissedLocal.has(e.id) && !pickedReplyOpts.has(e.id)
            && (e.pick?.state === "receded" || optimisticallyReceded(e.id, allEntries));
          if (isPending || isReceded) {
            const recCls = isReceded ? " is-receded" : "";
            const inlineOpen = openInlineDecisionId === e.id;
            const savedDraft = inlineDecisionDrafts.get(e.id) || "";
            const hasDraft = !inlineOpen && savedDraft.trim().length > 0;
            return `<div class="decision-wrap${recCls}${inlineOpen ? " is-inline-open" : ""}" data-decision="${esc(e.id)}"><div class="reply-opts${recCls}" data-entry="${esc(e.id)}">${opts.map((o) =>
              `<button type="button" class="reply-opt" data-opt="${esc(o)}"><span class="reply-opt-txt">${esc(o)}</span></button>`).join("")}<button type="button" class="reply-more-btn" data-toggle-inline="${esc(e.id)}" aria-expanded="${inlineOpen ? "true" : "false"}"${inlineOpen ? " hidden" : ""}>${ICON_EDIT_MINI}<span>补充一句</span>${hasDraft ? `<span class="draft-dot" aria-label="有草稿"></span>` : ""}</button><form class="reply-inline" data-inline-box="${esc(e.id)}"${inlineOpen ? "" : " hidden"}><input type="text" class="ri-input" data-inline-input="${esc(e.id)}" placeholder="自由输入回复…" autocomplete="off"><button type="button" class="reply-inline-cancel" data-inline-cancel="${esc(e.id)}" title="收起" aria-label="收起">${ICON_X}</button><button type="submit" class="reply-inline-send" title="发送" aria-label="发送" disabled>${ICON_SEND_MINI}</button></form></div></div>`;
          }
          const res = resolveDecisionInfo(e, idx, allEntries);
          if (res) {
            const isDismissed = res.state === "dismissed";
            const isSuperseded = res.state === "superseded";
            const isCustom = res.state === "custom";
            const lbl = res.uncertain ? "收件未确认" : isSuperseded ? "已被新选项顶替"
              : isDismissed ? "已划掉："
              : isCustom ? "已文字回复"
              : "已选：";
            const val = isSuperseded ? ""
              : isDismissed ? "暂不处理"
              : isCustom ? ""
              : (res.text || "");
            const atStr = res.at ? hhmm(res.at) : "";
            const origHtml = opts.map((o) => {
              const hit = !isDismissed && !isSuperseded && !isCustom && o === res.text;
              return `<span class="rr-orig-opt${hit ? " is-picked" : ""}">${hit ? "✓ " : ""}${esc(o)}</span>`;
            }).join("");
            const gotoBy = isSuperseded ? (res.by || e.pick?.by || "") : "";
            const gotoHtml = gotoBy
              ? `<button type="button" class="rr-goto-new" data-superseded-goto="${esc(gotoBy)}">查看新提问<span class="rr-goto-arrow" aria-hidden="true">→</span></button>`
              : "";
            const stateClass = isSuperseded ? " is-superseded" : isDismissed ? " is-dismissed" : isCustom ? " is-replied" : "";
            return `<details class="reply-receipt${stateClass}${res.sending ? " is-sending" : ""}" data-entry="${esc(e.id)}"><summary>${ICON_RECEIPT_CHK}<span class="rr-lbl">${esc(lbl)}</span>${val ? `<span class="rr-val">${esc(val)}</span>` : ""}${atStr ? `<span class="rr-time">· ${esc(atStr)}</span>` : ""}${gotoHtml}</summary><div class="rr-body"><div class="rr-body-cap">原候选选项</div><div class="rr-orig-list">${origHtml}</div></div></details>`;
          }
          return "";
        }
        if (e.check) {
          if (entryPending(idx, e.id)) {
            return `<div class="reply-opts reply-check" data-entry="${esc(e.id)}"><button type="button" class="reply-ack" data-ack="${esc(e.id)}"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>已看</button></div>`;
          }
          const isReplied = e.pick?.state === "custom";
          const atStr = e.pick?.at ? hhmm(e.pick.at) : "";
          return `<div class="reply-check-done" data-entry="${esc(e.id)}">${ICON_RECEIPT_CHK}<span>${isReplied ? "已文字回复" : "已处理"}</span>${atStr ? `<span class="rr-time">· ${esc(atStr)}</span>` : ""}</div>`;
        }
        return "";
      };
      const quote = (e) => {
        const q = e.re;
        if (!q) return "";
        const isExcerpt = Boolean(q.excerpt);
        if (!isExcerpt) {
          if (q.entry && q.entry === lastUser && !sinceUser) return "";
          if (q.entry && q.entry === lastCollie && !sinceCollie) return "";
          if (q.entry && q.entry === lastQuoted) return "";
          if (q.worker && q.worker === lastEvent) return "";
        }
        if (q.entry && !isExcerpt) lastQuoted = q.entry;
        const pane = q.worker && paneOf(q.worker), past = q.worker && !pane ? workerHist(q.worker, e.at) : null;
        const attr = q.entry ? `href="#/collie?entry=${encodeURIComponent(q.entry)}" data-goto="${esc(q.entry)}"` : pane ? `href="#/p/${encodeURIComponent(pane)}"` : past ? `href="#/h/${encodeURIComponent(past.id)}"` : "";
        let qText = String(q.text || "");
        if (!isExcerpt && q.who === "你") {
          const m = qText.match(/^(?:([\s\S]*)\r?\n)?附件：\r?\n[\s\S]*$/);
          if (m) {
            const head = (m[1] || "").trimEnd();
            qText = head ? `${head} 📎` : "📎";
          }
        }
        const display = isExcerpt ? formatExcerptQuotes(cleanSelectionQuoteText(qText)) : plainLine(qText);
        return `<a class="re${isExcerpt ? " is-excerpt" : ""}" ${attr} title="${esc(qText)}"><span class="re-who">${esc(q.who)}</span>${esc(display)}</a>`;
      };
      const EV_BADGE = { spawn: "派出", done: "回报", blocked: "待确认", error: "异常" };
      // Sync user-expanded collie-proc drawers currently in DOM before rebuilding
      if (box.querySelectorAll) {
        for (const d of box.querySelectorAll("details.collie-proc")) {
          const pid = d.dataset?.procId;
          if (!pid) continue;
          if (d.open) openSuperProcs.add(pid);
          else openSuperProcs.delete(pid);
        }
      }

      // Filter visible entries with their original index in allEntries
      const visible = [];
      for (let ei = 0; ei < allEntries.length; ei++) {
        const e = allEntries[ei];
        if (e.ref === ROUTER && e.tone === "info" && e.role !== "user" && e.role !== "collie") continue;
        if (e.role === "event" && workerChatter(e)) continue;
        visible.push({ e, ei });
      }

      const renderCollieSay = (e, ei, cont, inDrawer = false) => {
        const at = +new Date(e.at) || 0;
        const q = quote(e);
        const options = e.options?.length || e.check ? replyOpts(e, ei) : "";
        const resHTML = row(e, [cont, inDrawer, q, options, e.interim], () => {
          const rendered = md(e.text, e.interim);
          const media = imagesIn(e.text) + artifactsIn(e.text, rendered, e.machine === "hub" ? "" : e.machine ?? null);
          return `<div class="say${cont ? " cont" : ""}${inDrawer ? " in-proc" : ""}"><span class="avatar">${cont ? "" : `<img src="icon.svg" alt="">`}</span><div class="msg assistant" data-id="${esc(e.id)}"${sourceAttr(e)}${at ? ` title="${esc(fullTime(at))}"` : ""}>${q}${rendered}${media}${options}${superMsgActs(e, at)}</div></div>`;
        });
        sinceUser++; lastEvent = ""; lastCollie = e.id; sinceCollie = 0;
        return resHTML;
      };

      const renderEventItem = (e) => {
        lastEvent = e.ref || "";
        const hid = e.ref?.startsWith("h:") ? e.ref.slice(2)
          : (!e.ref && (e.text?.includes("换了一个新会话") || (e.text?.includes("睡一会儿") && e.text?.includes("做梦"))) ? routerHist(e.at)?.id : "");
        const xid = !hid && e.ref?.startsWith("x:") ? e.ref.slice(2) : "";
        const pid = !hid && !xid && e.ref?.startsWith("p:") ? e.ref.slice(2) : "";
        const past = !hid && !xid && !pid && e.ref && e.ref !== ROUTER ? workerHist(e.ref, e.at) : null;
        const pane = !hid && !xid && !pid && !past && e.ref ? paneOf(e.ref) : null;
        const href = hid ? `#/h/${encodeURIComponent(hid)}`
          : xid ? `#/x/${encodeURIComponent(xid)}`
          : pid ? `#/p/${encodeURIComponent(pid)}`
          : past ? `#/h/${encodeURIComponent(past.id)}`
          : pane ? `#/p/${encodeURIComponent(pane)}` : "";
        const rawW = e.ref && e.ref !== ROUTER ? sup.workers.find((x) => x.name === e.ref) : null;
        const w = resolveWorker(rawW);
        const busy = w && workerBusy(w);
        const stuck = w && !w.ended && w.status === "blocked";
        const isBlkReport = /\bBLOCKED:/i.test(e.text || "");
        const effTone = isBlkReport && e.tone === "done" ? "blocked" : e.tone;
        const tone = effTone === "blocked" ? "blocked" : effTone === "done" ? "done" : effTone === "spawn" ? (busy ? "working" : stuck ? "blocked" : "unknown") : effTone === "error" ? "failed" : "unknown";
        const wState = w ? (w.ended ? "已结束" : busy ? "运行中" : stuck ? "待确认" : "") : "";
        const badge = isBlkReport ? "受阻" : (EV_BADGE[effTone] || "轨迹");
        const toneCls = `tone-${esc(effTone || "info")}${effTone === "error" ? " error" : ""}`;
        const rawText = String(e.text || "");
        const isSpawnCard = e.tone === "spawn" && Boolean(w && (w.task || w.cwd || w.kind || w.model || w.machine || w.detail_pending));
        const isPendingDetail = Boolean(isSpawnCard && w?.ended && w?.detail_pending);
        const isLong = rawText.length > 62 || rawText.includes("\n");
        const canExpand = Boolean(e.id && (isSpawnCard || isLong));
        const isExp = canExpand && expandedEvents.has(e.id);
        const chevSvg = `<svg class="ev-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 6l6 6-6 6"/></svg>`;
        if (canExpand || e.tone === "error" || !href) {
          const toggleBtn = canExpand
            ? `<button type="button" class="ev-toggle" data-ev-toggle="${esc(e.id)}" aria-expanded="${isExp}">${chevSvg}<span>${isExp ? "收起" : "展开"}</span></button>`
            : "";
          const tail = `<span class="ev-tail">${wState ? `<span class="ev-state">${wState}</span>` : ""}${toggleBtn}${href ? `<a class="ev-open" href="${href}" title="查看完整会话">会话 →</a>` : ""}</span>`;
          let detailHtml = "";
          if (canExpand) {
            const metaParts = [];
            if (isSpawnCard && w) {
              const kindTxt = KIND_LABEL[w.kind] || w.kind || "";
              const modelShort = w.model ? String(w.model).split("/").pop() : "";
              if (kindTxt) metaParts.push(`<span class="ev-meta-chip">${esc(kindTxt)}${modelShort ? ` · ${esc(modelShort)}` : ""}</span>`);
              if (multiM && w.machine) metaParts.push(`<span class="ev-meta-chip">@${esc(machineName(w.machine))}</span>`);
              if (w.cwd) metaParts.push(`<span class="ev-meta-chip mono" title="${esc(w.cwd)}">${esc(tilde(w.cwd))}</span>`);
            }
            let bodyHtml = "";
            if (isPendingDetail) {
              const dState = workerDetailState.get(w.name);
              if (dState === "loading") {
                bodyHtml = `<div class="ev-detail-loading">正在加载任务详情…</div>`;
              } else if (dState === "error") {
                bodyHtml = `<div class="ev-detail-err">加载任务详情失败<button type="button" class="ev-retry-btn" data-worker-retry="${esc(w.name)}">重试</button></div>`;
              } else {
                bodyHtml = `<div class="ev-detail-loading">点击展开按需加载任务详情…</div>`;
              }
            } else {
              const taskBody = isSpawnCard && w?.task && w.task.trim() && w.task.trim() !== rawText.trim()
                ? w.task.trim()
                : (isLong ? rawText : "");
              const reportBody = isSpawnCard && w?.last_report?.trim()
                ? `<div class="ev-detail-sub"><span class="ev-detail-lbl">最终回报</span><div class="ev-detail-body">${esc(w.last_report.trim())}</div></div>`
                : "";
              const noteBody = isSpawnCard && w?.note?.trim()
                ? `<div class="ev-detail-sub"><span class="ev-detail-lbl">备注</span><div class="ev-detail-body">${esc(w.note.trim())}</div></div>`
                : "";
              const errNote = isSpawnCard && w?.last_error ? `<div class="ev-detail-err">${esc(w.last_error)}</div>` : "";
              bodyHtml = `${taskBody ? `<div class="ev-detail-body">${esc(taskBody)}</div>` : ""}${reportBody}${noteBody}${errNote}`;
            }
            detailHtml = `<div class="ev-detail"${isExp ? "" : " hidden"}>${metaParts.length ? `<div class="ev-meta">${metaParts.join("")}</div>` : ""}${bodyHtml}</div>`;
          }
          const workerAttrs = isSpawnCard && w ? ` data-worker-name="${esc(w.name)}"${isPendingDetail ? ' data-worker-pending="1"' : ""}` : "";
          return `<div class="event ${toneCls}${isSpawnCard ? " is-dispatch" : ""}${canExpand ? " expandable" : ""}${isExp ? " expanded" : ""}" ${canExpand ? `data-ev-id="${esc(e.id)}"` : ""}${workerAttrs}><div class="ev-row"><span class="dot ${tone}"></span><span class="when">${hhmm(e.at)}</span><span class="ev-badge">${badge}</span><span class="ev-text">${esc(rawText)}</span>${tail}</div>${detailHtml}</div>`;
        }
        const openLbl = hid ? (e.text?.includes("做梦") ? "做梦前对话 →" : "交接前对话 →") : "查看 →";
        const tail = `<span class="ev-tail">${wState ? `<span class="ev-state">${wState}</span>` : ""}<span class="ev-open">${openLbl}</span></span>`;
        return `<a href="${href}" class="event ${toneCls}"><div class="ev-row"><span class="dot ${tone}"></span><span class="when">${hhmm(e.at)}</span><span class="ev-badge">${badge}</span><span class="ev-text">${esc(rawText)}</span>${tail}</div></a>`;
      };

      const maybeTimeSep = (e) => {
        const at = +new Date(e.at) || 0;
        const talk = e.role === "user" || e.role === "collie";
        const newDay = at && lastAt && new Date(at).toDateString() !== new Date(lastAt).toDateString();
        let sep = "";
        if (at && (newDay || (talk && (!lastAt || at - lastAt > 10 * 60e3)))) {
          sep = `<div class="time-sep">${esc(sepTime(at))}</div>`;
          prev = "";
          lastQuoted = "";
        }
        if (at) lastAt = at;
        return sep;
      };

      // Fold ONLY explicit `--interim` progress updates and worker/dispatch events above the
      // formal (`!e.interim`) Collie conclusion they led up to. NEVER fold any non-interim
      // Collie message (main answer, supplementary follow-up, or option/check prompt) or
      // session/dream lifecycle milestones!
      const isStuckBlkEvent = (e) => e.role === "event" && e.ref && sup.workers.some((x) => x.name === e.ref && !x.ended && x.status === "blocked");
      const isLifecycleDivider = (e) => e.role === "event" && (
        Boolean(e.ref?.startsWith("h:"))
        || /换了一个新会话|睡一会儿.*做梦|Collie 醒了|整理记忆没/.test(e.text || "")
        || isStuckBlkEvent(e)
      );
      const isFormalCollie = (e) => e.role === "collie" && !e.interim;
      const isCleanupStopEvent = (e) => e.role === "event" && e.tone === "info" && /(?:已停止|已退出)$/.test(String(e.text || "").trim());

      const emitRawItem = ({ e, ei }) => {
        const sep = maybeTimeSep(e);
        if (sep) pushChunk(`sep:${e.id || ei}`, sep);
        const cont = e.role === "collie" && prev === "collie";
        prev = prevRole = e.role;
        pushChunk(
          `${e.role === "collie" ? "say" : "ev"}:${e.id || ei}`,
          e.role === "collie" ? renderCollieSay(e, ei, cont) : renderEventItem(e)
        );
      };

      const emitProcDrawer = (procItems, anchorItem) => {
        if (!procItems.length) return;
        if (!prefs.fold()) {
          for (const it of procItems) emitRawItem(it);
          return;
        }
        const sepEntry = anchorItem ? anchorItem.e : procItems[0].e;
        const sep = maybeTimeSep(sepEntry);
        const procKey = "sp-" + (procItems[0].e.id || anchorItem?.e?.id || procItems[0].ei);
        if (sep) pushChunk(`sep:${procKey}`, sep);
        const interimN = procItems.filter((x) => x.e.role === "collie").length;
        const evList = procItems.filter((x) => x.e.role === "event").map((x) => x.e);
        const errN = evList.filter((e) => e.tone === "error").length;
        const summary = [interimN && `${interimN} 条进展`, evList.length && `${evList.length} 项调度`].filter(Boolean).join(" · ");
        let procInner = "", procPrev = "";
        for (const { e, ei } of procItems) {
          const cont = e.role === "collie" && procPrev === "collie";
          procPrev = e.role;
          procInner += e.role === "collie" ? renderCollieSay(e, ei, cont, true) : renderEventItem(e);
        }
        pushChunk(
          `proc:${procKey}`,
          `<details class="turn-proc collie-proc" data-proc-id="${esc(procKey)}" ${openSuperProcs.has(procKey) ? "open" : ""}>`
          + `<summary><svg class="tp-chev" viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg><span class="tp-title">过程</span>`
          + `<span class="tp-sub">${esc(summary)}${errN ? ` · <b class="errs">${errN} 次异常</b>` : ""}</span>`
          + `</summary><div class="turn-proc-body collie-proc-body">${procInner}</div></details>`
        );
        prev = "event";
      };

      const flushUnanchoredProc = (procBuf, isLiveTail) => {
        if (!procBuf.length) return;
        if (isLiveTail || !prefs.fold()) {
          for (const it of procBuf) emitRawItem(it);
          procBuf.length = 0;
          return;
        }
        // Historical unanchored span (e.g. context handover warning or interrupted turn before a
        // formal answer arrived): fold pure events, but never hide any Collie text that had no
        // formal conclusion after it!
        const hasCollieText = procBuf.some((x) => x.e.role === "collie");
        if (!hasCollieText) {
          emitProcDrawer(procBuf, null);
        } else {
          let evBuf = [];
          for (const it of procBuf) {
            if (it.e.role === "event") {
              evBuf.push(it);
            } else {
              if (evBuf.length) {
                emitProcDrawer(evBuf, it);
                evBuf = [];
              }
              emitRawItem(it);
            }
          }
          if (evBuf.length) {
            emitProcDrawer(evBuf, null);
          }
        }
        procBuf.length = 0;
      };

      const procBuf = [];
      let vi = 0;
      while (vi < visible.length) {
        const cur = visible[vi];
        const { e } = cur;
        if (e.role === "user") {
          flushUnanchoredProc(procBuf, false);
          const sep = maybeTimeSep(e);
          if (sep) pushChunk(`sep:${e.id || vi}`, sep);
          const at = +new Date(e.at) || 0;
          prev = prevRole = "user";
          const delivery = sup.delivery?.[e.id];
          let receipt = "";
          if (e.phase === "sending") receipt = "正在发送…";
          else if (e.phase === "uncertain") receipt = `收件未确认 <button type="button" data-retry-say="${esc(e.body.client_id)}">重试</button>`;
          else if (e.phase || e.client_id || delivery) {
            receipt = delivery === "delivered" ? "已交给 Collie" : delivery === "ignored" ? "已停止投递" : "Hub 已收件";
            if (delivery === "queued") receipt += sup.paused ? " · 已暂停投递" : " · 排队中";
            if (connected && delivery === "delivered" && e.id === waitingID && (!chatEntryIds || chatEntryIds.has(e.id)) && r.alive && !r.replied) receipt += " · 等待回复";
            if (!connected) receipt += " · 等待同步";
          }
          const q = quote(e), foldKey = "s:" + (e.id || vi);
          pushChunk(
            `user:${e.id || e.body?.client_id || vi}`,
            row(e, [q, receipt, roleVersion, expandedUserMsgs.has(foldKey)], () => `<div class="mine"><div class="msg user" data-id="${esc(e.id)}"${sourceAttr(e)}${at ? ` title="${esc(fullTime(at))}"` : ""}>${q}${userText(e.text, foldKey, { highlightRoles: true })}</div>${receipt ? `<small class="send-state">${receipt}</small>` : ""}${superMineActs(e, at)}</div>`)
          );
          lastUser = e.id; sinceUser = 0; lastEvent = ""; sinceCollie++; lastQuoted = "";
          vi++;
          continue;
        }
        if (isLifecycleDivider(e)) {
          flushUnanchoredProc(procBuf, false);
          emitRawItem(cur);
          vi++;
          continue;
        }
        if (isFormalCollie(e)) {
          // Collect this formal conclusion plus any consecutive formal supplements (e.g. a postscript
          // sent right after stopping the worker) and absorb immediate worker-stop cleanup events
          // into the process drawer above the conclusion!
          const formalItems = [cur];
          const cleanupEvents = [];
          const baseAt = +new Date(e.at) || 0;
          let look = vi + 1;
          while (look < visible.length) {
            const nxt = visible[look];
            const nxtAt = +new Date(nxt.e.at) || 0;
            const closeInTime = !baseAt || !nxtAt || (nxtAt - baseAt) <= 5 * 60e3;
            if (isFormalCollie(nxt.e) && closeInTime) {
              formalItems.push(nxt);
              look++;
              continue;
            }
            if (isCleanupStopEvent(nxt.e) && closeInTime) {
              cleanupEvents.push(nxt);
              look++;
              continue;
            }
            break;
          }
          const combinedProc = procBuf.concat(cleanupEvents);
          procBuf.length = 0;
          if (combinedProc.length) {
            emitProcDrawer(combinedProc, formalItems[0]);
          }
          for (const fm of formalItems) {
            emitRawItem(fm);
          }
          vi = look;
          continue;
        }
        // Foldable process item (`e.interim` Collie ack or worker/dispatch `event`)
        procBuf.push(cur);
        vi++;
      }
      // Any trailing process items after the last formal conclusion are still in flight: keep visible!
      flushUnanchoredProc(procBuf, true);
      if (!isDetached && showLive) {
        const stepTxt = (r.activity || "").trim();
        const liveLabel = r.status === "starting"
          ? "正在唤醒 Collie…"
          : r.status === "dreaming"
            ? "Collie 正在整理记忆，完成后自动醒来…"
            : (stepTxt || "Collie 正在思考与编排…");
        const dotSt = collieDot(r.status);
        pushChunk("live", `<div class="collie-live"><span class="avatar"><img src="icon.svg" alt=""></span><div class="collie-live-pill"><span class="dot ${esc(dotSt)}"></span><span>${esc(liveLabel)}</span></div></div>`);
      }
    }
    // Everything waiting on the human, in one place, answerable right here.
    const needs = isDetached ? [] : state.agents.filter((a) => a.status === "blocked");
    if (needs.length) {
      const needCards = needs.map((a) => {
        const got = superAsks.get(a.pane_id);
        if (!got || Date.now() - got.at > 4000) loadSuperAsk(a.pane_id);
        if (got?.a) return superAskHTML(got.a, a);
        if (got?.ok) return "";
        return `<a class="need" href="#/p/${encodeURIComponent(a.pane_id)}">
        <span class="dot blocked"></span>
        <span class="body"><div class="name">${esc(title(a))} 等你确认</div><div class="sub">${esc(a.name === ROUTER ? "它停在一个对话框上，处理后才能继续" : (KIND_LABEL[a.kind] || a.kind) + " · " + tilde(a.cwd))}</div></span>
        <span class="go">处理 →</span></a>`;
      }).filter(Boolean);
      if (needCards.length) pushChunk("needs", `<div class="needs">${needCards.join("")}</div>`);
    }
    renderPendingBar();
    if (newerBusy) {
      pushChunk("earlier-bot", `<div class="earlier-row">加载中…</div>`);
    } else if (isDetached) {
      pushChunk("earlier-bot", `<div class="earlier-row">${canLoadNewer() ? `<button type="button" class="btn ghost small" data-load-newer>加载后续消息</button>` : ""}<button type="button" class="btn ghost small" data-return-live>回到最新对话 ↓</button></div>`);
    }
    superRows = nextRows;
    const activeInline = activeInlineDecisionInput(box);
    let preservedActiveInline = false;
    const prevChunks = box._chunks;
    if (forceDom || !prevChunks || chunks.length !== prevChunks.length ||
        chunks.some((c, i) => c.key !== prevChunks[i].key || c.html !== prevChunks[i].html)) {
      box._chunks = chunks;
      const liveRow = activeInline && directChildOf(box, activeInline);
      const changingInput = liveRow && !chunks.some(c => c.key === liveRow._chunkKey && c.html === liveRow._chunkHtml);
      if (!forceDom && !changingInput && typeof Node !== "undefined" && box instanceof Node && patchSuperChunks(box, chunks)) {
        syncInlineDecisionInputs(box);
      } else {
        const html = chunks.map(c => c.html).join("");
        if (activeInline && patchSuperAroundActiveInline(box, scroller, html, activeInline)) {
          preservedActiveInline = true;
          box._chunkMap = null;
          box._chunks = null;
        } else {
          box.innerHTML = html;
          indexSuperChunks(box, chunks);
          syncInlineDecisionInputs(box);
        }
      }
      if (flashEntry.until > Date.now() && flashEntry.id) {
        box.querySelector(`.msg[data-id="${CSS.escape(flashEntry.id)}"]`)?.classList.add("flash");
      }
    } else if (!crewChanged && !onRouteEnter && !scrollBottom) {
      syncJumpBtn(scroller, $("#super-jump"));
      return;
    }
    if (preservedActiveInline || (activeInline && openInlineDecisionId === activeInline.dataset?.inlineInput)) {
      syncJumpBtn(scroller, $("#super-jump"));
      return;
    }
    const jumping = flashEntry.until > Date.now();
    const restoring = pendingScrollRestore && pendingScrollRestore.key === "collie" && pendingScrollRestore.until > Date.now();
    if (restoring) {
      markSuperProgScroll(120);
      scroller.scrollTop = pendingScrollRestore.top;
      pendingScrollRestore = null;
    } else if (jumpScrolling) {
      // Preserve smooth scroll animation triggered by jumpToEntry().
    } else if (!isDetached && !preservePos && ((atBottom && !jumping) || scrollBottom || (onRouteEnter && !jumping))) {
      // Smart tall-reply scroll: when a new Collie reply is taller than the viewport
      // while the reader was at the bottom, bring the top of the reply into view
      // instead of yanking past the opening conclusion.
      let handledTallReply = false;
      if (!scrollBottom && newestCollieId && scroller.clientHeight > 0
        && typeof box.querySelector === "function"
        && typeof scroller.getBoundingClientRect === "function") {
        const tailEl = box.querySelector(`.msg[data-id="${CSS.escape(newestCollieId)}"]`);
        if (tailEl && typeof tailEl.getBoundingClientRect === "function") {
          const sr = scroller.getBoundingClientRect();
          const er = tailEl.getBoundingClientRect();
          if (er.height > scroller.clientHeight * 0.85) {
            const maxTop = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
            const wantTop = Math.max(0, Math.min(maxTop, (scroller.scrollTop || 0) + (er.top - sr.top) - 20));
            if (typeof cancelAnimationFrame === "function" && superScrollRAF) {
              cancelAnimationFrame(superScrollRAF);
              superScrollRAF = 0;
            }
            markSuperProgScroll(140);
            scroller.scrollTop = wantTop;
            handledTallReply = true;
          }
        }
      }
      if (!handledTallReply) {
        const armedAt = Date.now();
        markSuperProgScroll(140);
        scroller.scrollTop = scroller.scrollHeight;
        const set = scroller.scrollTop;
        if (typeof requestAnimationFrame === "function") {
          if (typeof cancelAnimationFrame === "function" && superScrollRAF) cancelAnimationFrame(superScrollRAF);
          superScrollRAF = requestAnimationFrame(() => {
            superScrollRAF = 0;
            if (superUserScrolledAt > armedAt) return;
            if (scroller.scrollTop === set && scroller.scrollHeight > scroller.clientHeight) {
              markSuperProgScroll(120);
              scroller.scrollTop = scroller.scrollHeight;
            }
            syncJumpBtn(scroller, $("#super-jump"));
          });
        }
      }
    } else if (isDetached && onRouteEnter && !jumping && scrollByRoute.get("collie")?.atBottom) {
      markSuperProgScroll(140);
      scroller.scrollTop = scroller.scrollHeight;
    } else if (!jumping && preAnchor) {
      restoreSuperAnchor(box, scroller, preAnchor);
    }
    syncJumpBtn(scroller, $("#super-jump"));
  }
  $("#super-thread")._loadMore = () => canLoadOlder() && !olderBusy && !olderFailed && !jumpBusy && Date.now() > jumpScrollUntil && loadOlder(true);

  // The dialogs agents are stuck on, read from their screens (pane → {at, a, ok, loading}).
  const superAsks = new Map();
  async function loadSuperAsk(pane) {
    const prev = superAsks.get(pane);
    if (prev?.loading) return;
    superAsks.set(pane, { ...prev, at: Date.now(), loading: true });
    let a = null, ok = false;
    try {
      const r = await api(paneURL(pane, "ask"));
      ok = true;
      a = r?.asking ? (r.approval || null) : null;
    } catch {
      a = prev?.a || null;
      ok = Boolean(prev?.ok);
    }
    superAsks.set(pane, { at: Date.now(), a, ok });
    if ((JSON.stringify(a) !== JSON.stringify(prev?.a ?? null) || ok !== Boolean(prev?.ok)) && view === "collie") scheduleSuperRender();
  }
  setInterval(() => { if (view === "collie" && state.agents.some((x) => x.status === "blocked")) scheduleSuperRender(); }, 4000);
  function superAskHTML(a, agent) {
    const { q, blocks } = readDialog(a.question);
    const body = blocks.map((b) => b.code ? `<pre class="ctx-code">${esc(b.text)}</pre>` : `<p>${esc(b.text)}</p>`).join("");
    const choices = a.choices || [];
    return `<div class="ask" data-pane="${esc(agent.pane_id)}">
      <div class="ask-head"><span class="dot blocked"></span><span class="who">${esc(title(agent))}</span><span>需要你确认</span><span class="spacer"></span>
        <a href="#/p/${encodeURIComponent(agent.pane_id)}">打开 →</a></div>
      <div class="ask-q"><div class="q">${esc(q)}</div>${body ? `<div class="ctx">${body}</div>` : ""}</div>
      ${choices.length ? `<div class="choices">${choices.map((c, i) => `<button class="choice ${c.current ? "current" : ""}" data-choice="${i}">
          <span class="n">${esc(c.text || i + 1)}</span><span class="l">${esc(c.label)}${c.desc ? `<span class="d">${esc(c.desc)}</span>` : ""}</span></button>`).join("")}</div>
        <div class="ask-keys"><button data-k="esc">Esc 取消</button></div>`
      : `<div class="ask-keys"><button data-k="up">↑</button><button data-k="down">↓</button><button data-k="esc">Esc</button><button class="go" data-k="enter">确认 ↵</button></div>`}
    </div>`;
  }

  $("#crew")?.addEventListener("click", async (e) => {
    const stop = e.target.closest("[data-stop-worker]")?.dataset.stopWorker;
    if (!stop) return;
    e.preventDefault();
    if (!confirm(`停止任务「${stop}」？`)) return;
    try {
      await api("/api/super/stop", { body: { worker: stop } });
      toast(`已停止 ${stop}`);
    } catch (err) { toast(err.message, "attn"); }
  });

  $("#super-thread").addEventListener("click", (e) => {
    if (e.target.closest("[data-load-older]")) {
      e.preventDefault();
      olderFailed = false;
      loadOlder(true);
      return;
    }
    if (e.target.closest("[data-load-newer]")) {
      e.preventDefault();
      newerFailed = false;
      loadNewer(true);
      return;
    }
    if (e.target.closest("[data-return-live]")) {
      e.preventDefault();
      returnToLiveTail({ scrollBottom: true });
      return;
    }
    const idea = e.target.closest("[data-idea]")?.dataset.idea;
    if (idea) { $("#super-input").value = idea; grow($("#super-input")); syncComposerBtn($("#super-composer")); $("#super-input").focus(); return; }
    const workerRetry = e.target.closest("[data-worker-retry]");
    if (workerRetry) {
      e.preventDefault();
      e.stopPropagation();
      loadWorkerDetail(workerRetry.dataset.workerRetry);
      return;
    }
    const evToggle = e.target.closest(".ev-toggle[data-ev-toggle]");
    const evRow = evToggle ? evToggle.closest(".event.expandable[data-ev-id]") : e.target.closest(".event.expandable[data-ev-id]");
    if (evRow && !e.target.closest("a") && (evToggle || !e.target.closest(".ev-detail"))) {
      const eid = evRow.dataset.evId;
      const nextExp = !expandedEvents.has(eid);
      if (nextExp) expandedEvents.add(eid); else expandedEvents.delete(eid);
      evRow.classList.toggle("expanded", nextExp);
      const btn = evRow.querySelector(".ev-toggle[data-ev-toggle]");
      if (btn) {
        btn.setAttribute("aria-expanded", String(nextExp));
        const lbl = btn.querySelector("span");
        if (lbl) lbl.textContent = nextExp ? "收起" : "展开";
      }
      const det = evRow.querySelector(".ev-detail");
      if (det) det.hidden = !nextExp;
      if (nextExp && evRow.dataset.workerName && evRow.dataset.workerPending === "1") {
        loadWorkerDetail(evRow.dataset.workerName);
      }
      return;
    }
    // Answering a stuck agent from here.
    const b = e.target.closest("button"), card = b?.closest(".ask[data-pane]");
    if (!card) return;
    const pane = card.dataset.pane;
    const send = (kind, body) => api(paneURL(pane, kind), { body }).catch((err) => toast(err.message));
    if (b.dataset.choice != null) {
      const c = superAsks.get(pane)?.a?.choices?.[+b.dataset.choice];
      if (!c) return;
      if (c.keys?.length) send("keys", { keys: c.keys }); else if (c.text) send("text", { text: c.text }); else send("keys", { keys: ["enter"] });
    } else if (b.dataset.k) send("keys", { keys: [b.dataset.k] });
    else return;
    card.style.opacity = ".5";
    superAsks.delete(pane);
  });

  // Models and thinking efforts each agent offers, per computer (asked once per page).
  const EFFORT_LABEL = { off: "关闭", none: "关闭", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高", ultra: "极致" };
  const modelInfo = {};
  // agy models lists each available reasoning variant as its own launch ID.
  function agyCatalog(info) {
    const groups = new Map();
    const aliases = new Map();
    for (const m of info.models || []) {
      const match = / \((low|medium|high|xhigh|max)\)$/i.exec(m.label || "");
      if (!match) continue;
      const effort = match[1].toLowerCase(), suffix = "-" + effort;
      if (!m.id.endsWith(suffix)) continue;
      const base = m.id.slice(0, -suffix.length);
      if (!groups.has(base)) groups.set(base, new Map());
      groups.get(base).set(effort, m);
    }
    const models = [];
    const emitted = new Set();
    for (const [base, variants] of groups) {
      if (variants.size < 2) continue; // A single labeled variant may be fixed.
      for (const [effort, m] of variants) aliases.set(m.id, { model: base, effort });
    }
    for (const m of info.models || []) {
      const base = aliases.get(m.id)?.model || m.id;
      const variants = groups.get(base);
      if (!variants || variants.size < 2) { models.push(m); continue; }
      if (emitted.has(base)) continue;
      emitted.add(base);
      const label = m.label?.replace(/ \([^()]+\)$/, "") || base;
      models.push({ id: base, label, efforts: Object.keys(EFFORT_LABEL).filter(e => variants.has(e)) });
    }
    return { ...info, models, efforts: [], aliases };
  }
  function effortsFor(info, model) {
    if (!model && info.default_efforts) return info.default_efforts;
    return info.models?.find(m => m.id === (model || info.default))?.efforts || [];
  }
  function modelChoice(info, model = "", effort = "") {
    const old = info.aliases?.get(model);
    model = old?.model || model;
    const levels = effortsFor(info, model);
    return { model, effort: levels.includes(effort) ? effort : old?.effort || "" };
  }
  async function modelsFor(kind, machine) {
    const agy = kind === "agy" || kind === "antigravity";
    if (agy) kind = "agy";
    const key = kind + "@" + (machine || "");
    if (!modelInfo[key] || Date.now() >= modelInfo[key].expires) {
      const q = new URLSearchParams({ kind });
      if (machine) q.set("machine", machine);
      const entry = { expires: Date.now() + 600000 };
      entry.data = api("/api/models?" + q).then(info => agy ? agyCatalog(info) : info).catch(() => {
        entry.expires = Date.now() + 10000;
        return { models: [], efforts: [] };
      });
      modelInfo[key] = entry;
    }
    return modelInfo[key].data;
  }
  // Remember last selected model & effort per agent@machine across reloads.
  const modelMemKey = (kind, machine) => (kind === "antigravity" ? "agy" : kind || "claude") + "@" + (machine || "");
  const getSavedModel = (kind, machine) => store.get("lastModel", {})[modelMemKey(kind, machine)] || null;
  const saveLastModel = (kind, machine, model, effort) => {
    const map = { ...(store.get("lastModel", {}) || {}) };
    map[modelMemKey(kind, machine)] = { model: model || "", effort: effort || "" };
    store.set("lastModel", map);
  };

  // Inline header quick-switcher for Collie's own computer / agent / model / effort.
  async function toggleRouterPop(forceOpen) {
    const pop = $("#router-pop"), btn = $("#router-cfg-btn");
    if (!pop) return;
    const open = forceOpen === undefined ? pop.hidden : !!forceOpen;
    if (open && pop.hidden) pop._return = document.activeElement === document.body ? btn : document.activeElement;
    pop.hidden = !open;
    btn?.classList.toggle("open", open);
    btn?.setAttribute("aria-expanded", String(open));
    if (!open) { restoreFocus(pop._return || btn); pop._return = null; return; }
    const f = $("#router-quick-form");
    let s;
    try { s = (await api("/api/super/settings")).settings; }
    catch (err) { if (!pop.hidden) { toast(err.message, "attn"); toggleRouterPop(false); } return; }
    if (pop.hidden) return;
    const ms = runnableMachines(s.router_machine || "");
    const mWrap = $("#rq-machine-wrap");
    const showM = ms.length > 1 || (state.machines || []).some((m) => !m.local);
    mWrap.hidden = !showM;
    $(".rp-grid", f)?.classList.toggle("three", !showM);
    f.router_machine.innerHTML = `<option value="" data-sub="优先选装了对应 agent 的在线电脑" ${!(s.router_machine || "") ? "selected" : ""}>自动选择</option>` +
      ms.map((m) => `<option value="${esc(m.id)}" data-os="${osKey(m.os)}" data-sub="${esc(m.local ? "hub" : m.os || "")}" ${m.id === (s.router_machine || "") ? "selected" : ""}>${esc(m.name)}</option>`).join("");
    const fillQuickKinds = () => {
      const selM = f.router_machine.value;
      const have = selM ? ms.find((m) => m.id === selM)?.agents
        : ms.length ? [...new Set(ms.flatMap((m) => Array.isArray(m.agents) ? m.agents : ["claude", "codex", "agy", "pi"]))] : null;
      const curK = f.router_kind.dataset.init ? f.router_kind.value : (s.router_kind || "claude");
      f.router_kind.dataset.init = "1";
      f.router_kind.innerHTML = [["claude", "Claude", "claude"], ["codex", "Codex", "codex"], ["antigravity", "Antigravity", "agy"], ["pi", "Pi", "pi"]].map(([k, l, g]) => {
        const missing = Array.isArray(have) && !have.includes(g);
        return `<option value="${k}" data-glyph="${g}" ${missing ? 'data-sub="所选电脑未安装"' : ""} ${missing && k !== curK ? "disabled" : ""} ${k === curK ? "selected" : ""}>${l}</option>`;
      }).join("");
      if (f.router_kind.selectedOptions[0]?.disabled) {
        const okOpt = [...f.router_kind.options].find((o) => !o.disabled);
        if (okOpt) f.router_kind.value = okOpt.value;
      }
      syncPick(f.router_kind);
    };
    delete f.router_kind.dataset.init;
    fillQuickKinds();
    f.router_model.dataset.value = s.router_model || "";
    f.router_effort.dataset.value = s.router_effort || "";
    enhance(f.router_machine); enhance(f.router_kind); enhance(f.router_model); enhance(f.router_effort);
    syncPick(f.router_machine); syncPick(f.router_kind);
    await fillModels(f, "router");
    syncPick(f.router_model); syncPick(f.router_effort);
    if (!f._rqBound) {
      f._rqBound = true;
      f.router_machine.addEventListener("change", async () => { fillQuickKinds(); await fillModels(f, "router"); syncPick(f.router_model); syncPick(f.router_effort); });
      f.router_kind.addEventListener("change", async () => {
        const saved = getSavedModel(f.router_kind.value, f.router_machine.value);
        f.router_model.dataset.value = saved?.model || "";
        f.router_effort.dataset.value = saved?.effort || "";
        await fillModels(f, "router");
        syncPick(f.router_model); syncPick(f.router_effort);
      });
      f.router_model.addEventListener("change", () => setTimeout(() => { syncPick(f.router_model); syncPick(f.router_effort); }, 0));
    }
  }
  $("#router-cfg-btn")?.addEventListener("click", () => toggleRouterPop());
  $("#router-model")?.addEventListener("click", (e) => { if (!e.target.closest("[data-act]")) toggleRouterPop(); });
  $("#rq-cancel")?.addEventListener("click", () => toggleRouterPop(false));
  document.addEventListener("mousedown", (e) => {
    const pop = $("#router-pop");
    if (!pop || pop.hidden || pickOpen) return;
    if (!e.target.closest(".rp-card, #router-cfg-btn, #router-model, .pick-pop, [data-act='router-cfg']")) toggleRouterPop(false);
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && !$("#router-pop")?.hidden && !pickOpen) toggleRouterPop(false);
  });
  $("#router-quick-form")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    const f = e.target, btn = $("#rq-save");
    btn.disabled = true; btn.textContent = "保存中…";
    try {
      const cur = (await api("/api/super/settings")).settings;
      const rModel = f.router_model.value === "__custom" ? "" : f.router_model.value;
      const rEffort = f.router_effort.value;
      const next = {
        ...cur,
        router_machine: f.router_machine.value,
        router_kind: f.router_kind.value,
        router_model: rModel,
        router_effort: rEffort,
      };
      if (f.sync_worker.checked) {
        next.worker_kind = f.router_kind.value;
        next.worker_model = rModel;
        next.worker_effort = rEffort;
        if (f.router_machine.value) next.worker_machine = f.router_machine.value;
        target = null;
        store.set("dispatchTarget", null);
      }
      saveLastModel(f.router_kind.value, f.router_machine.value, rModel, rEffort);
      const shouldRestart = !!(sup.router?.alive || sup.router?.status === "failed");
      const res = await api("/api/super/settings", { body: { settings: next, restart: shouldRestart } });
      sup.router = { ...sup.router, kind: next.router_kind, machine: next.router_machine || sup.router?.machine || "", model: next.router_model, effort: next.router_effort, pending: false };
      quotaUI.syncTarget();
      $("#router-model")._key = "";
      renderSuper();
      renderTarget(true);
      toggleRouterPop(false);
      toast(res.restarted ? "已切换，Collie 正在用新配置重启" : "已切换 Collie 的模型配置");
    } catch (err) { toast(err.message, "attn"); }
    finally { btn.disabled = false; btn.textContent = "保存并生效"; }
  });

  // "执行任务": where dispatched work runs. Remembers your last chosen computer,
  // agent, model, and effort across reloads, falling back to 自动化 → 设置 defaults.
  // Clear any legacy sticky dispatchTarget from earlier versions: Collie's
  // composer now defaults to automatic routing ("自动派活"), and manual choices
  // apply only to the single outgoing message before resetting back to Auto.
  store.set("dispatchTarget", null);
  let overrideOpen = false, target = null, targetDefault = null;
  let chipSeq = 0;

  function resolveSuperUploadMachine(draftText = "") {
    if (overrideOpen && target?.machine) {
      return target.machine === "local" ? "" : target.machine;
    }
    const low = String(draftText || "").trim().toLowerCase();
    if (low) {
      const hit = (state.projects || []).find((p) => {
        const nm = String(p.name || "").trim();
        if (!nm || nm === "主目录" || nm.length < 2) return false;
        if (!low.includes(nm.toLowerCase())) return false;
        const mObj = (state.machines || []).find((m) => m.id === (p.machine || ""));
        return !p.machine || mObj?.online;
      });
      if (hit) return hit.machine || "";
    }
    return sup.router?.machine || targetDefault?.machine || preferredWorkMachine("") || "";
  }

  async function renderTarget(fresh) {
    if (!targetDefault || fresh) {
      try {
        const s = (await api("/api/super/settings")).settings;
        targetDefault = { machine: s.worker_machine || "", kind: s.worker_kind === "antigravity" ? "agy" : s.worker_kind || "claude", model: s.worker_model || "", effort: s.worker_effort || "" };
      } catch { targetDefault ||= { machine: "", kind: "claude", model: "", effort: "" }; }
    }
    const autoPill = $("#t-auto-pill"), labelEl = $("#cbar-label"), resetBtn = $("#t-reset");
    const mSel = $("#t-machine"), kSel = $("#t-kind"), modSel = $("#t-model"), effSel = $("#t-effort");
    if (!mSel || !kSel || !modSel || !effSel) return;

    if (!overrideOpen) {
      if (autoPill) autoPill.hidden = false;
      if (labelEl) labelEl.hidden = true;
      if (resetBtn) resetBtn.hidden = true;
      for (const s of [mSel, kSel, modSel, effSel]) { s.hidden = true; syncPick(s); }
      return;
    }

    if (autoPill) autoPill.hidden = true;
    if (labelEl) labelEl.hidden = false;
    if (resetBtn) resetBtn.hidden = false;

    const cur = target || { machine: "", kind: "", model: "", effort: "" };
    let ms = runnableMachines(cur.machine === "local" ? "" : cur.machine);
    if (!ms.length) ms = state.machines || [{ id: "", name: "本机", local: true }];

    const fill = (sel, html) => { if (sel._html !== html) { sel._html = html; sel.innerHTML = html; } };
    const mVal = cur.machine || "";
    let mHtml = `<option value="" data-short="自动电脑" data-sub="按涉及的项目或当前在线电脑自动判断" ${mVal === "" ? "selected" : ""}>自动选择电脑</option>`;
    mHtml += ms.map((m) => {
      const val = m.local ? "local" : m.id;
      const sub = [m.local ? "hub" : m.os || "", m.id === targetDefault.machine ? "默认偏好" : ""].filter(Boolean).join(" · ");
      return `<option value="${esc(val)}" data-os="${osKey(m.os)}" data-short="${esc(m.name)}" data-sub="${esc(sub)}" ${val === mVal ? "selected" : ""}>${esc(m.name)}</option>`;
    }).join("");
    fill(mSel, mHtml);
    mSel.value = mVal;
    mSel.hidden = false;
    syncPick(mSel);
    mSel._pick?.classList.toggle("changed", Boolean(mVal));

    const pickedMObj = mVal ? ms.find((m) => (m.local ? "local" : m.id) === mVal) : null;
    const have = pickedMObj?.agents;
    let kVal = cur.kind || "";
    if (kVal && Array.isArray(have) && have.length && !have.includes(kVal)) {
      kVal = "";
      cur.kind = "";
      cur.model = "";
      cur.effort = "";
    }
    let kHtml = `<option value="" data-short="自动 Agent" data-sub="按项目配置或默认偏好自动选择" ${kVal === "" ? "selected" : ""}>自动选择 Agent</option>`;
    kHtml += [["codex", "Codex"], ["claude", "Claude"], ["agy", "Antigravity"], ["pi", "Pi"]].map(([k, l]) => {
      const missing = Array.isArray(have) && !have.includes(k);
      const sub = [missing ? "该电脑未安装" : "", k === targetDefault.kind ? "默认偏好" : ""].filter(Boolean).join(" · ");
      return `<option value="${k}" data-glyph="${k}" data-short="${KIND_LABEL[k]}" ${sub ? `data-sub="${esc(sub)}"` : ""} ${missing ? "disabled" : ""} ${k === kVal ? "selected" : ""}>${l}</option>`;
    }).join("");
    fill(kSel, kHtml);
    kSel.value = kVal;
    kSel.hidden = false;
    syncPick(kSel);
    kSel._pick?.classList.toggle("changed", Boolean(kVal));

    renderModelChips(cur);
  }

  async function renderModelChips(resolvedT) {
    const seq = ++chipSeq;
    const modSel = $("#t-model"), effSel = $("#t-effort");
    if (!modSel || !effSel) return;
    const t = resolvedT || target || { machine: "", kind: "", model: "", effort: "" };
    if (!overrideOpen || !t.kind) {
      modSel.hidden = true; effSel.hidden = true;
      syncPick(modSel); syncPick(effSel);
      return;
    }
    const queryM = t.machine === "local" ? "" : (t.machine || targetDefault?.machine || preferredWorkMachine("") || "");
    const info = await modelsFor(t.kind, queryM).catch(() => ({ models: [], efforts: [] }));
    if (seq !== chipSeq || !overrideOpen || !target?.kind) return;
    const list = [...(info.models || [])];
    const { model, effort } = modelChoice(info, t.model, t.effort);
    if (t === target) Object.assign(target, { model, effort });
    if (model && !list.some((m) => m.id === model)) list.unshift({ id: model });
    const short = (id) => id.split("/").pop();
    const defShort = info.default ? short(info.default) : "默认模型";
    let html = `<option value="" data-short="${esc(defShort)}" data-sub="${esc(info.default ? "默认（" + info.default + "）" : "使用默认模型")}" ${!model ? "selected" : ""}>默认${info.default ? "（" + esc(short(info.default)) + "）" : ""}</option>`;
    html += list.map((m) => `<option value="${esc(m.id)}" data-short="${esc(m.label && m.label.length <= 24 ? m.label : short(m.id))}" data-sub="${esc(m.label && m.label !== m.id ? m.id : "")}" ${m.id === model ? "selected" : ""}>${esc(m.label || m.id)}</option>`).join("");
    if (modSel._html !== html) { modSel._html = html; modSel.innerHTML = html; }
    modSel.value = model;
    modSel.hidden = false;

    const effs = effortsFor(info, model);
    const eff = effs.includes(effort) ? effort : "";
    const defE = effs.includes(info.default_effort) ? info.default_effort : "";
    let ehtml = `<option value="" data-short="思考 · ${esc(EFFORT_LABEL[defE] || defE || "默认")}" data-sub="默认思考强度" ${!eff ? "selected" : ""}>默认${defE ? "（" + esc(EFFORT_LABEL[defE] || defE) + "）" : ""}</option>`;
    ehtml += effs.map((e) => `<option value="${esc(e)}" data-short="思考 · ${esc(EFFORT_LABEL[e] || e)}" data-sub="${esc(e)}" ${e === eff ? "selected" : ""}>${esc(EFFORT_LABEL[e] || e)}</option>`).join("");
    if (effSel._html !== ehtml) { effSel._html = ehtml; effSel.innerHTML = ehtml; }
    effSel.value = eff;
    effSel.hidden = effs.length === 0;

    syncPick(modSel); syncPick(effSel);
    modSel._pick?.classList.toggle("changed", Boolean(model));
    effSel._pick?.classList.toggle("changed", Boolean(eff));
  }

  const pick = (o) => { target = { ...(target || { machine: "", kind: "", model: "", effort: "" }), ...o }; };
  $("#t-auto-pill")?.addEventListener("click", (e) => {
    e.preventDefault();
    overrideOpen = true;
    target = { machine: "", kind: "", model: "", effort: "" };
    renderTarget().then(() => {
      const mSel = $("#t-machine");
      if (mSel && !mSel.hidden) openPick(mSel);
    });
  });
  $("#t-machine").addEventListener("change", (e) => {
    pick({ machine: e.target.value });
    renderTarget();
  });
  $("#t-kind").addEventListener("change", (e) => {
    const k = e.target.value;
    const m = (target?.machine === "local" ? "" : target?.machine) || "";
    const mem = k ? getSavedModel(k, m) : null;
    pick({ kind: k, model: mem?.model || "", effort: mem?.effort || "" });
    renderTarget();
  });
  $("#t-model").addEventListener("change", (e) => {
    const m = e.target.value;
    if (target?.kind) {
      const mach = target.machine === "local" ? "" : (target.machine || "");
      saveLastModel(target.kind, mach, m, target.effort || "");
    }
    pick({ model: m });
    renderModelChips(target);
  });
  $("#t-effort").addEventListener("change", (e) => {
    const ef = e.target.value;
    if (target?.kind) {
      const mach = target.machine === "local" ? "" : (target.machine || "");
      saveLastModel(target.kind, mach, target.model || "", ef);
    }
    pick({ effort: ef });
    renderModelChips(target);
  });
  $("#t-reset")?.addEventListener("click", () => {
    overrideOpen = false;
    target = null;
    renderTarget();
  });

  // Quoting one of Collie's (or your) messages, including bounded text-selection excerpts,
  // plus composer draft protection across route navigation, view switches, and SSE redraws.
  const SEL_QUOTE_MAX_RUNES = 300;
  const SUPER_DRAFT_KEY = "collie.superDraft";
  function cleanSelectionQuoteText(raw) {
    const s = String(raw ?? "")
      .replace(/[\r\n\t]+/g, " ")
      .replace(/[\u0000-\u001F\u007F]+/g, "")
      .replace(/\s+/g, " ")
      .trim();
    if (!s) return "";
    const chars = Array.from(s);
    if (chars.length <= SEL_QUOTE_MAX_RUNES) return s;
    return chars.slice(0, SEL_QUOTE_MAX_RUNES - 1).join("").trimEnd() + "…";
  }
  function formatExcerptQuotes(text) {
    const s = String(text || "").trim();
    return s ? `“${s}”` : "";
  }
  let replyTo = null;
  let draftRevision = 0;
  function saveSuperDraft() {
    draftRevision++;
    try {
      const text = $("#super-input")?.value || "";
      const re = replyTo ? {
        entry: replyTo.entry || "",
        who: replyTo.who || "Collie",
        text: replyTo.text || "",
        ...(replyTo.excerpt ? { excerpt: true } : {}),
      } : null;
      if (!text && !re) sessionStorage.removeItem(SUPER_DRAFT_KEY);
      else sessionStorage.setItem(SUPER_DRAFT_KEY, JSON.stringify({ text, re }));
    } catch { storageWarning(); }
  }
  function takeSuperDraft() {
    closeRoleMention();
    const draft = { revision: draftRevision, re: replyTo, override: overrideOpen ? target : null };
    replyTo = null;
    syncSuperDraftUI();
    return draft;
  }
  function draftUntouched(draft) {
    return draft.revision === draftRevision && !replyTo && !$("#super-input").value;
  }
  function syncSuperDraftUI() {
    const box = $("#re-draft");
    if (box) {
      box.hidden = !replyTo;
      box.classList?.toggle("is-excerpt", Boolean(replyTo?.excerpt));
      if (replyTo) {
        const whoEl = $(".re-who", box);
        if (whoEl) whoEl.textContent = replyTo.who || "Collie";
        const tEl = $(".re-t", box);
        if (tEl) {
          tEl.textContent = replyTo.excerpt ? formatExcerptQuotes(replyTo.text) : reLine(replyTo.text);
          tEl.title = replyTo.excerpt ? replyTo.text : "";
        }
      }
    }
    const inp = $("#super-input");
    if (inp) {
      grow(inp);
      syncComposerBtn($("#super-composer"));
    }
  }
  function restoreSuperDraft() {
    try {
      const raw = sessionStorage.getItem(SUPER_DRAFT_KEY);
      if (!raw) return;
      const d = JSON.parse(raw);
      if (!d || typeof d !== "object") return;
      const inp = $("#super-input");
      if (inp && typeof d.text === "string" && !inp.value) inp.value = d.text;
      if (!replyTo && d.re && typeof d.re === "object" && d.re.entry) {
        const excerptText = d.re.excerpt ? cleanSelectionQuoteText(d.re.text || "") : "";
        replyTo = {
          entry: String(d.re.entry),
          who: d.re.who || "Collie",
          text: excerptText || String(d.re.text || ""),
          ...(excerptText ? { excerpt: true } : {}),
        };
      }
      syncSuperDraftUI();
    } catch {}
  }
  const setReply = (e, opts = {}) => {
    if (!e) {
      replyTo = null;
    } else {
      const rawExcerpt = typeof opts.excerptText === "string"
        ? opts.excerptText
        : (opts.excerpt && typeof opts.text === "string" ? opts.text : "");
      const excerptText = rawExcerpt ? cleanSelectionQuoteText(rawExcerpt) : "";
      const entryId = e.id || e.entry || "";
      const who = e.who || (e.role === "user" ? "你" : "Collie");
      replyTo = entryId ? {
        entry: entryId,
        who,
        text: excerptText || String(e.text || ""),
        ...(excerptText ? { excerpt: true } : {}),
      } : null;
    }
    syncSuperDraftUI();
    saveSuperDraft();
    if (replyTo && opts.focus !== false) $("#super-input")?.focus?.({ preventScroll: true });
  };
  const reLine = (t) => plainLine(t);
  $("#re-draft button").addEventListener("click", () => setReply(null, { focus: false }));
  $("#super-input")?.addEventListener("input", () => saveSuperDraft());
  document.addEventListener("click", (ev) => {
    const b = ev.target.closest(".re-btn[data-re]");
    if (!b) return;
    const e = chatEntries().find((x) => x.id === b.dataset.re);
    if (e) setReply(e);
  });

  // Lightweight text-selection quote trigger (desktop floating capsule + touch composer strip)
  const SEL_QUOTE_IGNORE = ".re, .msg-acts, .reply-opts, .decision-wrap, .reply-receipt, .artifact-cards, button, input, textarea, select";
  let pendingSelQuote = null; // { entryId, text }
  let selQuoteTimer = 0;
  const isTouchSelectionMode = () => {
    try { return !matchMedia("(hover: hover) and (pointer: fine)").matches; }
    catch { return false; }
  };
  function hideSelectionQuote() {
    pendingSelQuote = null;
    const pop = $("#sel-quote-pop"), bar = $("#sel-quote-bar");
    if (pop) {
      pop.classList?.remove("is-open");
      pop.setAttribute?.("aria-hidden", "true");
      $("#sel-quote-btn")?.setAttribute?.("tabindex", "-1");
    }
    if (bar) {
      bar.classList?.remove("is-open");
      bar.setAttribute?.("aria-hidden", "true");
      $("#sel-quote-bar-btn")?.setAttribute?.("tabindex", "-1");
    }
  }
  function closestMsgNode(node) {
    const el = node?.nodeType === 1 ? node : node?.parentElement;
    if (!el || typeof el.closest !== "function") return null;
    if (el.closest(SEL_QUOTE_IGNORE)) return null;
    const msg = el.closest("#super-thread .msg[data-id]");
    return msg?.dataset?.id ? msg : null;
  }
  function updateSelectionQuote() {
    if (view !== "collie" || typeof window.getSelection !== "function") { hideSelectionQuote(); return; }
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || !sel.rangeCount) { hideSelectionQuote(); return; }
    const range = sel.getRangeAt(0);
    const startMsg = closestMsgNode(range.startContainer);
    const endMsg = closestMsgNode(range.endContainer);
    if (!startMsg || startMsg !== endMsg) { hideSelectionQuote(); return; }
    const cleaned = cleanSelectionQuoteText(sel.toString());
    if (Array.from(cleaned).length < 2) { hideSelectionQuote(); return; }
    const entryId = startMsg.dataset.id;
    pendingSelQuote = { entryId, text: cleaned };
    if (isTouchSelectionMode()) {
      const pop = $("#sel-quote-pop");
      if (pop) { pop.classList?.remove("is-open"); pop.setAttribute?.("aria-hidden", "true"); }
      const bar = $("#sel-quote-bar"), barTxt = $("#sel-quote-bar-text"), barBtn = $("#sel-quote-bar-btn");
      if (bar) {
        if (barTxt) barTxt.textContent = formatExcerptQuotes(cleaned);
        bar.classList?.add("is-open");
        bar.setAttribute?.("aria-hidden", "false");
        barBtn?.setAttribute?.("tabindex", "0");
      }
      return;
    }
    const bar = $("#sel-quote-bar");
    if (bar) { bar.classList?.remove("is-open"); bar.setAttribute?.("aria-hidden", "true"); }
    const pop = $("#sel-quote-pop"), btn = $("#sel-quote-btn");
    if (!pop) return;
    const rect = range.getBoundingClientRect?.();
    if (!rect || (rect.width === 0 && rect.height === 0)) { hideSelectionQuote(); return; }
    const popW = pop.offsetWidth || 96, popH = pop.offsetHeight || 34;
    const left = Math.min(Math.max(10, rect.left + rect.width / 2 - popW / 2), Math.max(10, innerWidth - popW - 10));
    const top = rect.top > popH + 14 ? rect.top - popH - 8 : Math.min(innerHeight - popH - 10, rect.bottom + 8);
    if (pop.style) {
      pop.style.left = `${Math.round(left)}px`;
      pop.style.top = `${Math.round(Math.max(8, top))}px`;
    }
    pop.classList?.add("is-open");
    pop.setAttribute?.("aria-hidden", "false");
    btn?.setAttribute?.("tabindex", "0");
  }
  function scheduleSelectionQuote(delay = 40) {
    clearTimeout(selQuoteTimer);
    selQuoteTimer = setTimeout(updateSelectionQuote, delay);
  }
  function commitSelectionQuote(ev) {
    ev?.preventDefault?.();
    ev?.stopPropagation?.();
    const cur = pendingSelQuote;
    if (!cur?.entryId || !cur.text) { hideSelectionQuote(); return; }
    const entry = chatEntries().find((x) => x.id === cur.entryId) || { id: cur.entryId, role: "collie", text: cur.text };
    setReply(entry, { excerptText: cur.text });
    try { window.getSelection?.()?.removeAllRanges?.(); } catch {}
    hideSelectionQuote();
  }
  for (const id of ["#sel-quote-btn", "#sel-quote-bar-btn"]) {
    const el = $(id);
    el?.addEventListener("pointerdown", (ev) => ev.preventDefault());
    el?.addEventListener("mousedown", (ev) => ev.preventDefault());
    el?.addEventListener("click", commitSelectionQuote);
  }
  document.addEventListener("selectionchange", () => scheduleSelectionQuote(isTouchSelectionMode() ? 120 : 40));
  $("#super-thread")?.addEventListener("mouseup", () => scheduleSelectionQuote(10));
  $("#super-thread")?.addEventListener("keyup", () => scheduleSelectionQuote(20));
  $("#super-thread")?.parentElement?.addEventListener("scroll", () => { if (pendingSelQuote) hideSelectionQuote(); }, { passive: true });
  document.addEventListener("keydown", (ev) => { if (ev.key === "Escape" && pendingSelQuote) hideSelectionQuote(); });

  async function sendSuper(text, re, ov, decision = "") {
    const sendMachine = ov?.machine || "";
    const sendKind = ov?.kind || "";
    const sendModel = sendKind ? (ov?.model || "") : "";
    const sendEffort = sendKind ? (ov?.effort || "") : "";
    const hasOverride = Boolean(sendMachine || sendKind || sendModel || sendEffort);
    const clientID = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");
    const excerptText = re?.excerpt ? cleanSelectionQuoteText(re.text || "") : "";
    const normRe = re?.entry ? {
      entry: String(re.entry),
      who: re.who || "Collie",
      text: excerptText || re.text || "",
      ...(excerptText ? { excerpt: true } : {}),
    } : null;
    const body = {
      client_id: clientID, text, re: normRe?.entry || "",
      ...(normRe?.excerpt && normRe.text ? { quote_text: normRe.text } : {}),
      machine: sendMachine, kind: sendKind, model: sendModel, effort: sendEffort, override: hasOverride,
    };
    const mine = { id: "", role: "user", text, at: new Date().toISOString(), re: normRe, body, decision };
    pendingSays.push(mine);
    await postSay(mine);
    // Each picker change creates a new target. Only consume the submitted one.
    if (ov && target === ov) {
      overrideOpen = false;
      target = null;
      renderTarget();
    }
  }

  async function postSay(mine) {
    if (mine.phase === "sending" || mine.id) return;
    const pick = mine.decision && pickedReplyOpts.get(mine.body.re);
    if (pick) { pick.sending = true; pick.uncertain = false; }
    mine.phase = "sending";
    saveOutbox();
    renderSide();
    if (anchorWindow) {
      returnToLiveTail({ scrollBottom: true, cancelJump: true, render: false });
    } else {
      ++jumpSeq;
      jumpBusy = false;
      pendingScrollRestore = null;
    }
    renderSuper({ scrollBottom: true });
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 30000);
    try {
      const r = await api("/api/super/say", { body: mine.body, signal: controller.signal });
      if (!r.entry) throw new Error("缺少收件回执");
      mine.id = r.entry;
      mine.phase = "received";
    } catch (err) {
      // The stream can prove acceptance even when the HTTP response is lost.
      if (!pendingSays.includes(mine)) { mine.phase = "received"; return; }
      if (err.status >= 400 && err.status < 500 && err.status !== 408) {
        pendingSays = pendingSays.filter((m) => m !== mine);
        if (pick) pickedReplyOpts.delete(mine.body.re);
        throw new Error("发送失败：" + err.message);
      }
      mine.phase = "uncertain";
    } finally {
      clearTimeout(timer);
      if (pick) { pick.sending = false; pick.uncertain = mine.phase === "uncertain"; }
      saveOutbox();
      renderSide();
      scheduleSuperRender();
    }
  }

  $("#super-thread").addEventListener("click", async (ev) => {
    const retry = ev.target.closest("[data-retry-say]");
    if (retry) {
      const mine = pendingSays.find((m) => m.body.client_id === retry.dataset.retrySay);
      if (mine) {
        try { await postSay(mine); }
        catch (err) {
          if (mine.decision === "custom") {
            inlineDecisionDrafts.set(mine.body.re, mine.text);
            openInlineDecisionId = mine.body.re;
            renderSuper();
          } else if (!mine.decision && !$("#super-input").value) { $("#super-input").value = mine.text; $("#super-input").dispatchEvent(new Event("input")); }
          toast(err.message, "attn");
        }
      }
      return;
    }
    const gotoNew = ev.target.closest("[data-superseded-goto]");
    if (gotoNew) {
      ev.preventDefault();
      ev.stopPropagation();
      jumpToEntry(gotoNew.dataset.supersededGoto);
      return;
    }
    const toggleInline = ev.target.closest("[data-toggle-inline]");
    if (toggleInline) {
      ev.preventDefault();
      const id = toggleInline.dataset.toggleInline;
      openInlineDecisionId = openInlineDecisionId === id ? "" : id;
      if (!openInlineDecisionId) composingInlineId = "";
      renderSuper();
      if (openInlineDecisionId === id) {
        const inp = $(`#super-thread input[data-inline-input="${CSS.escape(id)}"]`);
        if (inp) {
          inp.focus();
          const len = inp.value?.length || 0;
          if (len && typeof inp.setSelectionRange === "function") inp.setSelectionRange(len, len);
        }
      }
      return;
    }
    const cancelInline = ev.target.closest("[data-inline-cancel]");
    if (cancelInline) {
      const id = openInlineDecisionId;
      ev.preventDefault();
      openInlineDecisionId = "";
      composingInlineId = "";
      renderSuper();
      restoreFocus($(`[data-toggle-inline="${CSS.escape(id)}"]`));
      return;
    }
    const ack = ev.target.closest(".reply-ack[data-ack]");
    if (ack) { ev.preventDefault(); dismissPending(ack.dataset.ack); return; }
    const b = ev.target.closest(".reply-opt[data-opt]");
    if (!b) return;
    const grp = b.closest(".reply-opts[data-entry]");
    if (!grp || grp.dataset.busy) return;
    grp.dataset.busy = "1";
    grp.querySelectorAll("button").forEach((x) => { x.disabled = true; });
    const id = grp.dataset.entry, text = b.dataset.opt;
    await submitDecision(id, text, false);
  });
  async function submitDecision(id, text, inline) {
    if (pickedReplyOpts.has(id) || pendingSays.some((m) => m.decision && m.body.re === id)) return;
    const e = chatEntries().find((x) => x.id === id);
    if (e?.pick?.state && e.pick.state !== "receded") return;
    const decision = inline && !e?.options?.includes(text) ? "custom" : "picked";
    if (openInlineDecisionId === id) openInlineDecisionId = "";
    if (replyTo?.entry === id) setReply(null);
    pickedReplyOpts.set(id, { state: decision, text, at: new Date().toISOString(), sending: true });
    try {
      await sendSuper(text, { entry: id, who: "Collie", text: e?.text || "" }, overrideOpen ? target : null, decision);
      inlineDecisionDrafts.delete(id);
    } catch (err) {
      pickedReplyOpts.delete(id);
      if (inline) {
        inlineDecisionDrafts.set(id, text);
        openInlineDecisionId = id;
      }
      renderSuper();
      toast(err.message, "attn");
    }
  }
  $("#super-thread").addEventListener("compositionstart", (ev) => {
    const inp = ev.target.closest?.("input[data-inline-input]");
    if (inp) composingInlineId = inp.dataset.inlineInput || "";
  });
  $("#super-thread").addEventListener("compositionend", (ev) => {
    const inp = ev.target.closest?.("input[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput || "";
    if (composingInlineId === id) composingInlineId = "";
    inlineDecisionDrafts.set(id, inp.value);
    const btn = inp.closest("form.reply-inline")?.querySelector(".reply-inline-send");
    if (btn) btn.disabled = !inp.value.trim();
  });
  $("#super-thread").addEventListener("input", (ev) => {
    const inp = ev.target.closest?.("input[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput;
    inlineDecisionDrafts.set(id, inp.value);
    const btn = inp.closest("form.reply-inline")?.querySelector(".reply-inline-send");
    if (btn) btn.disabled = !inp.value.trim();
  });
  $("#super-thread").addEventListener("keydown", (ev) => {
    const inp = ev.target.closest?.("input[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput || "";
    const composing = Boolean(ev.isComposing || ev.keyCode === 229 || (id && composingInlineId === id));
    if (composing) {
      if (ev.key === "Enter") ev.preventDefault();
      return;
    }
    if (ev.key === "Escape") {
      ev.preventDefault();
      openInlineDecisionId = "";
      renderSuper();
      restoreFocus($(`[data-toggle-inline="${CSS.escape(id)}"]`));
    }
  });
  $("#super-thread").addEventListener("submit", async (ev) => {
    const form = ev.target.closest?.("form.reply-inline[data-inline-box]");
    if (!form) return;
    ev.preventDefault();
    const id = form.dataset.inlineBox;
    const inp = form.querySelector("input[data-inline-input]");
    const text = (inp?.value || "").trim();
    if (!text || composingInlineId === id) return;
    await submitDecision(id, text, true);
  });

  $("#pending-wrap")?.addEventListener("click", (ev) => {
    const disAll = ev.target.closest("[data-dismiss-all]");
    if (disAll) { ev.preventDefault(); ev.stopPropagation(); dismissAllPending(); return; }
    const dis = ev.target.closest("[data-dismiss]");
    if (dis) { ev.preventDefault(); ev.stopPropagation(); dismissPending(dis.dataset.dismiss); return; }
    if (ev.target.closest("[data-toggle-pending]")) { ev.preventDefault(); pendingOpen = !pendingOpen; renderPendingBar(); return; }
    const go = ev.target.closest("[data-goto-pending]");
    if (go) { ev.preventDefault(); jumpToEntry(go.dataset.gotoPending); }
  });
  document.addEventListener("click", (ev) => {
    const pw = $("#pending-wrap");
    if (pendingOpen && pw && !ev.target?.closest?.("#pending-wrap")) { pendingOpen = false; renderPendingBar(); }
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && pendingOpen) { pendingOpen = false; renderPendingBar(); }
  });

  // ───────────────────────────── @ role mention autocomplete & mirror highlight (main chat composer)
  const ROLE_MENTION_KIND_LABEL = { codex: "Codex", agy: "Antigravity", antigravity: "Antigravity", pi: "Pi", claude: "Claude" };
  let roleMentionState = { open: false, atIdx: -1, endIdx: -1, query: "", items: [], activeIdx: 0 };

  function isASCIIAlphaNum(ch) {
    if (!ch) return false;
    const c = ch.charCodeAt(0);
    return (c >= 48 && c <= 57) || (c >= 65 && c <= 90) || (c >= 97 && c <= 122);
  }

  function roleNamesSig() {
    const roles = Array.isArray(sup?.roles) ? sup.roles : [];
    if (!roles.length) return "";
    let out = "";
    for (let i = 0; i < roles.length; i++) {
      const n = String(roles[i]?.name || "").trim();
      if (n) out += (out ? "\u0001" : "") + n;
    }
    return out;
  }

  // Matches confirmed @<role.name> mentions using the exact same boundary &
  // longest-name-first rules as internal/collie/role_profiles.go.
  function findRoleMentionRanges(text, roles = sup?.roles) {
    const src = String(text || "");
    if (!src || !src.includes("@")) return [];
    const list = Array.isArray(roles) ? roles : [];
    if (!list.length) return [];
    const names = [];
    for (const r of list) {
      const n = typeof r === "string" ? r.trim() : String(r?.name || "").trim();
      if (n) names.push(n);
    }
    if (!names.length) return [];
    const ranges = [];
    for (let pos = 0; pos < src.length;) {
      const at = src.indexOf("@", pos);
      if (at < 0) break;
      pos = at + 1;
      if (at > 0 && isASCIIAlphaNum(src[at - 1])) continue;
      let bestLen = 0;
      for (const name of names) {
        if (name.length <= bestLen || !src.startsWith(name, pos)) continue;
        const end = pos + name.length;
        if (end < src.length && isASCIIAlphaNum(name[name.length - 1]) && isASCIIAlphaNum(src[end])) {
          continue; // @front is not a mention inside @frontend
        }
        bestLen = name.length;
      }
      if (bestLen > 0) {
        ranges.push({ start: at, end: pos + bestLen, text: src.slice(at, pos + bestLen) });
        pos += bestLen;
      }
    }
    return ranges;
  }

  function renderSuperRoleHighlightHTML(text) {
    const src = String(text || "");
    const ranges = findRoleMentionRanges(src);
    if (!ranges.length) return { active: false, html: "" };
    let html = "";
    let cur = 0;
    for (const r of ranges) {
      if (r.start > cur) html += esc(src.slice(cur, r.start));
      html += `<mark class="rm-hl">${esc(r.text)}</mark>`;
      cur = r.end;
    }
    if (cur < src.length) html += esc(src.slice(cur));
    if (src.endsWith("\n")) html += "\u200b";
    return { active: true, html };
  }

  function syncSuperRoleHighlightScroll() {
    const input = $("#super-input");
    const hl = $("#super-input-hl");
    if (!input || !hl) return;
    hl.scrollTop = input.scrollTop || 0;
    hl.scrollLeft = input.scrollLeft || 0;
  }

  function syncSuperRoleHighlight() {
    const input = $("#super-input");
    const wrap = $("#super-input-wrap");
    const hl = $("#super-input-hl");
    if (!input || !wrap || !hl) return;
    const { active, html } = renderSuperRoleHighlightHTML(input._composing ? "" : input.value || "");
    wrap.classList?.toggle("has-role-hl", active);
    if (hl._lastHtml !== html) {
      hl._lastHtml = html;
      hl.innerHTML = html;
    }
    if (active) {
      if (hl.style) {
        const sbw = (typeof input.offsetWidth === "number" && typeof input.clientWidth === "number" && input.clientWidth > 0)
          ? Math.max(0, input.offsetWidth - input.clientWidth)
          : 0;
        hl.style.right = sbw ? `${sbw}px` : "0px";
      }
      syncSuperRoleHighlightScroll();
    } else {
      if (hl.style) hl.style.right = "0px";
      hl.scrollTop = 0;
      hl.scrollLeft = 0;
    }
  }

  function roleMentionMetaLabel(role) {
    const k = String(role?.kind || "").trim().toLowerCase();
    const kindLabel = ROLE_MENTION_KIND_LABEL[k] || (role?.kind ? String(role.kind).trim() : "");
    const machineLabel = typeof roleMachineLabel === "function"
      ? roleMachineLabel(role?.machine || "")
      : (String(role?.machine || "").trim() || "跟随项目");
    return [kindLabel, machineLabel].filter(Boolean).join(" · ");
  }

  function findRoleMentionAtCursor(input) {
    if (!input) return null;
    const val = String(input.value || "");
    const start = typeof input.selectionStart === "number" ? input.selectionStart : val.length;
    const end = typeof input.selectionEnd === "number" ? input.selectionEnd : start;
    if (start !== end || start <= 0) return null;
    const before = val.slice(0, start);
    const m = /@([^\s@]*)$/.exec(before);
    if (!m) return null;
    const atIdx = m.index;
    if (atIdx > 0 && /[A-Za-z0-9]/.test(before[atIdx - 1])) return null;
    return { atIdx, endIdx: start, query: m[1] };
  }

  function matchMentionRoles(query) {
    const roles = Array.isArray(sup?.roles) ? sup.roles : [];
    if (!roles.length) return [];
    const q = String(query || "").trim().toLowerCase();
    const out = [];
    for (const r of roles) {
      const name = String(r?.name || "").trim();
      if (!name) continue;
      const note = String(r?.note || "").trim();
      if (!q || name.toLowerCase().includes(q) || note.toLowerCase().includes(q)) {
        out.push({ ...r, name, note });
      }
    }
    return out;
  }

  function closeRoleMention() {
    syncOptions($("#super-input"), false);
    const pop = $("#role-mention-pop");
    roleMentionState = { open: false, atIdx: -1, endIdx: -1, query: "", items: [], activeIdx: 0 };
    if (pop) {
      pop.hidden = true;
      pop.innerHTML = "";
    }
  }

  function renderRoleMentionPop() {
    const pop = $("#role-mention-pop");
    if (!pop) return;
    if (!roleMentionState.open || !roleMentionState.items.length) {
      closeRoleMention();
      return;
    }
    const active = Math.max(0, Math.min(roleMentionState.activeIdx, roleMentionState.items.length - 1));
    roleMentionState.activeIdx = active;
    pop.innerHTML = roleMentionState.items.map((r, i) => {
      const isAct = i === active;
      const meta = roleMentionMetaLabel(r);
      return `<button type="button" class="rm-item${isAct ? " is-active" : ""}" role="option" aria-selected="${isAct ? "true" : "false"}" data-role-idx="${i}" tabindex="-1" id="${optionID("mention", r.name)}">`
        + `<div class="rm-top"><span class="rm-name">@${esc(r.name)}</span>${meta ? `<span class="rm-meta">${esc(meta)}</span>` : ""}</div>`
        + (r.note ? `<div class="rm-note">${esc(r.note)}</div>` : "")
        + `</button>`;
    }).join("");
    pop.hidden = false;
    syncOptions($("#super-input"), true, optionID("mention", roleMentionState.items[active].name));
    const actEl = pop.querySelector?.(`.rm-item[data-role-idx="${active}"]`);
    actEl?.scrollIntoView?.({ block: "nearest" });
  }

  function refreshRoleMentionPop() {
    const input = $("#super-input");
    if (!input || input.disabled || input._composing) { closeRoleMention(); return; }
    const hit = findRoleMentionAtCursor(input);
    if (!hit) { closeRoleMention(); return; }
    const items = matchMentionRoles(hit.query);
    if (!items.length) { closeRoleMention(); return; }
    const prevName = roleMentionState.open ? roleMentionState.items[roleMentionState.activeIdx]?.name : "";
    let activeIdx = 0;
    if (prevName) {
      const kept = items.findIndex((x) => x.name === prevName);
      if (kept >= 0) activeIdx = kept;
    }
    roleMentionState = { open: true, atIdx: hit.atIdx, endIdx: hit.endIdx, query: hit.query, items, activeIdx };
    renderRoleMentionPop();
  }

  function applyRoleMention(idx) {
    const input = $("#super-input");
    if (!input || !roleMentionState.open) return false;
    const role = roleMentionState.items[idx];
    if (!role) return false;
    const val = String(input.value || "");
    const { atIdx, endIdx } = roleMentionState;
    const insert = `@${role.name} `;
    const nextVal = val.slice(0, atIdx) + insert + val.slice(endIdx);
    const nextPos = atIdx + insert.length;
    input.value = nextVal;
    input.setSelectionRange?.(nextPos, nextPos);
    closeRoleMention();
    grow(input);
    syncComposerBtn($("#super-composer"));
    saveSuperDraft();
    input.focus?.();
    return true;
  }

  const superInputEl = $("#super-input");
  const roleMentionPopEl = $("#role-mention-pop");
  if (superInputEl) {
    superInputEl._syncMirror = syncSuperRoleHighlight;
    superInputEl.addEventListener("compositionstart", () => {
      superInputEl._composing = true;
      closeRoleMention();
      syncSuperRoleHighlight();
    });
    superInputEl.addEventListener("compositionend", () => {
      superInputEl._composing = false;
      grow(superInputEl);
      saveSuperDraft();
      refreshRoleMentionPop();
    });
    // ResizeObserver runs after layout and before paint. Keep fractional
    // widths via inset; only subtract the native scrollbar in CSS pixels.
    if (typeof ResizeObserver === "function") {
      new ResizeObserver(() => syncSuperRoleHighlight()).observe(superInputEl);
    }
    const reflow = () => grow(superInputEl);
    document.fonts?.ready?.then(reflow);
    document.fonts?.addEventListener?.("loadingdone", reflow);
    window.visualViewport?.addEventListener("resize", reflow);
    superInputEl.addEventListener("input", () => { refreshRoleMentionPop(); syncSuperRoleHighlight(); });
    superInputEl.addEventListener("scroll", () => syncSuperRoleHighlightScroll(), { passive: true });
    superInputEl.addEventListener("click", () => refreshRoleMentionPop());
    superInputEl.addEventListener("keyup", (e) => {
      if (roleMentionState.open && ["ArrowUp", "ArrowDown", "Enter", "Tab", "Escape"].includes(e.key)) return;
      refreshRoleMentionPop();
    });
    superInputEl.addEventListener("blur", () => closeRoleMention());
    window.addEventListener("resize", reflow, { passive: true });
    superInputEl.addEventListener("keydown", (e) => {
      if (!roleMentionState.open || !roleMentionState.items.length) return;
      if (superInputEl._composing || e.isComposing || e.keyCode === 229) return;
      if (e.key === "ArrowDown") {
        e.preventDefault();
        e.stopImmediatePropagation?.();
        roleMentionState.activeIdx = (roleMentionState.activeIdx + 1) % roleMentionState.items.length;
        renderRoleMentionPop();
        return;
      }
      if (e.key === "ArrowUp") {
        e.preventDefault();
        e.stopImmediatePropagation?.();
        roleMentionState.activeIdx = (roleMentionState.activeIdx - 1 + roleMentionState.items.length) % roleMentionState.items.length;
        renderRoleMentionPop();
        return;
      }
      if (e.key === "Enter" || e.key === "Tab") {
        e.preventDefault();
        e.stopImmediatePropagation?.();
        applyRoleMention(roleMentionState.activeIdx);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopImmediatePropagation?.();
        closeRoleMention();
      }
    });
  }
  if (roleMentionPopEl) {
    roleMentionPopEl.addEventListener("mousedown", (e) => e.preventDefault());
    roleMentionPopEl.addEventListener("click", (e) => {
      const btn = e.target?.closest?.("[data-role-idx]");
      if (!btn) return;
      e.preventDefault();
      e.stopPropagation?.();
      const idx = Number(btn.dataset?.roleIdx);
      if (Number.isInteger(idx)) applyRoleMention(idx);
    });
  }
  document.addEventListener("click", (e) => {
    if (roleMentionState.open && !e.target?.closest?.("#super-composer")) closeRoleMention();
  });

  bindComposer($("#super-composer"), $("#super-input"), async (text, draft) => {
    const receipt = sendSuper(text, draft.re, draft.override);
    // postSay has written the outbox synchronously. Reload can retry by ID.
    if (!storageWarned && draftUntouched(draft)) {
      try { sessionStorage.removeItem(SUPER_DRAFT_KEY); } catch { storageWarning(); }
    }
    await receipt;
    if (storageWarned && draftUntouched(draft) && !pendingSays.some((m) => !m.id)) saveSuperDraft();
  }, (draftText) => resolveSuperUploadMachine(draftText));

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
        <details class="set-adv" ${(s.router_args || []).length ? "open" : ""}><summary>更多启动参数</summary>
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
        const s = {
          ...cur,
          router_machine: f.router_machine ? f.router_machine.value : (cur.router_machine || ""),
          router_kind: f.router_kind.value, router_args: f.router_args.value.split(/\s+/).filter(Boolean),
          router_model: f.router_model.value === "__custom" ? "" : f.router_model.value, router_effort: f.router_effort.value,
          worker_kind: f.worker_kind.value, worker_cwd: f.worker_cwd.value,
          worker_model: f.worker_model.value === "__custom" ? "" : f.worker_model.value, worker_effort: f.worker_effort.value,
          worker_machine: f.worker_machine ? f.worker_machine.value : (cur.worker_machine || ""),
          rotate_pct: +f.rotate_pct.value, dream_at: f.dream_at.value,
          notify_webhook: f.notify_webhook.value.trim(), notify_lark: f.notify_lark.checked, notify_level: f.notify_level.value,
        };
        delete s.router_engine;
        delete s.reply_chars;
        delete s.stall_minutes;
        delete s.ask_permissions;
        delete s.paused;
        saveLastModel(s.router_kind, s.router_machine, s.router_model, s.router_effort);
        saveLastModel(s.worker_kind, s.worker_machine, s.worker_model, s.worker_effort);
        const relaunch = s.router_machine !== (cur.router_machine || "") || s.router_kind !== cur.router_kind || s.router_model !== (cur.router_model || "") || s.router_effort !== (cur.router_effort || "") || s.router_args.join(" ") !== (cur.router_args || []).join(" ");
        const shouldRestart = relaunch && !!(sup.router?.alive || sup.router?.status === "failed");
        const res = await api("/api/super/settings", { body: { settings: s, restart: shouldRestart } });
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

  // ───────────────────────────── agents in other terminals
  let ext = [], extHash = "", extTimer, extStream = null, extCur = null;
  let hist = [], histHash = "";
  const listReads = new Map();
  function cancelList(field) {
    frames[field]++;
    listReads.get(field)?.controller.abort();
    listReads.delete(field);
  }
  function cancelLists() { cancelList("ext"); cancelList("hist"); }
  const loadExternal = (force = false) => loadList("ext", force);
  const loadHistory = (force = false) => loadList("hist", force);
  async function loadList(field, force) {
    if (isLoginVisible() || (!force && document.hidden)) return;
    const active = listReads.get(field);
    if (active && (!force || active.force)) return active.promise;
    if (active) cancelList(field);
    const read = { controller: new AbortController(), force };
    listReads.set(field, read);
    read.promise = fetchList(field, force, read.controller.signal)
      .catch(() => {}) // Offline: keep the last complete list.
      .finally(() => { if (listReads.get(field) === read) listReads.delete(field); });
    return read.promise;
  }
  async function fetchList(field, force, signal) {
    const frame = ++frames[field];
    const external = field === "ext";
    const path = external ? "/api/external" : "/api/history";
    const prev = external ? ext : hist;
    const hash = external ? extHash : histHash;
    const q = !force && hash && prev.length ? "?hash=" + encodeURIComponent(hash) : "";
    const result = await api(path + q, { signal });
    if (signal.aborted || frame !== frames[field]) return;
    const others = await Promise.all(hubs.map(async (h) => {
      const r = remote.get(h.key);
      if (!r?.online) return [];
      const es = r.es;
      try {
        const d = await api(path, { hub: h, signal });
        if (signal.aborted || frame !== frames[field] || remote.get(h.key) !== r || es !== r.es || !r.online) return [];
        return (d.sessions || []).map((e) => ({ ...e, id: tagged(e.id, h.key), hub: h.key }));
      } catch { return prev.filter((x) => x.hub === h.key); }
    }));
    if (signal.aborted || frame !== frames[field]) return;
    if (result.unchanged && !others.length) return;
    const local = result.unchanged ? prev.filter((x) => !x.hub) : result.sessions || [];
    const rows = local.concat(others.flat());
    const nextHash = result.unchanged ? hash : result.hash || result.etag || "";
    if (external) {
      ext = rows;
      extHash = nextHash;
      if (view === "ext") renderExtHead();
    } else {
      hist = rows;
      histHash = nextHash;
      if (view === "collie") scheduleSuperRender();
      if (view === "ext" && extCur?.startsWith("h:")) renderHistHead(extCur.slice(2));
    }
    renderSide();
  }
  // workerHist: the ended session named name that a line at time at was
  // about: the first of that name to end after it.
  const workerHist = (name, at) => {
    const t = new Date(at);
    let best = null;
    for (const h of hist) if (h.name === name && new Date(h.ended) >= t && (!best || new Date(h.ended) < new Date(best.ended))) best = h;
    return best;
  };
  const routerHist = (at) => {
    const t = +new Date(at);
    if (!t) return null;
    let best = null, bestDiff = 10 * 60e3;
    for (const h of hist) {
      if (h.name !== ROUTER) continue;
      const d = Math.abs(+new Date(h.ended) - t);
      if (d < bestDiff) { best = h; bestDiff = d; }
    }
    return best;
  };
  const ago = (t) => {
    const s = (Date.now() - new Date(t)) / 1000;
    return s < 90 ? "刚刚" : s < 3600 ? Math.round(s / 60) + " 分钟前" : s < 86400 ? Math.round(s / 3600) + " 小时前" : Math.round(s / 86400) + " 天前";
  };
  const histName = (h) => getSessMeta(h.kind, h.machine, h.session, "h:" + h.id)?.title || h.title || (h.name && !autoName(h.name) ? h.name : base(tilde(h.cwd)));
  const histOnline = (h) => !h.machine || (state.machines || []).some((m) => m.id === h.machine && m.online);
  const renderHist = () => renderSessions();
  function renderHistHead(hid) {
    const h = hist.find((x) => x.id === hid);
    const on = !!(h && histOnline(h));
    const meta = h ? getSessMeta(h.kind, h.machine, h.session, "h:" + h.id) : null;
    const byCollie = h ? isSessionByCollie(workerLookup(), { kind: h.kind, machine: h.machine, session: h.session, name: h.name, fallbackKey: "h:" + h.id, meta, flag: h.collie_worker }) : false;
    $("#x-name").textContent = h ? histName(h) : "已结束的会话";
    $("#x-kind").textContent = h ? KIND_LABEL[h.kind] || h.kind : "";
    const xTag = $("#x-tag");
    xTag.className = byCollie && !meta?.archived ? "head-collie-wrap" : "tag";
    xTag.hidden = !byCollie && !meta?.archived;
    xTag.innerHTML = `${byCollie ? collieMarkHTML() : ""}${meta?.archived ? "已归档" : ""}`;
    $("#x-status").className = "status ended";
    $("#x-status").textContent = h ? "上次对话 " + ago(h.ended) : "";
    $("#x-cwd").textContent = h ? (h.machine ? machineName(h.machine) + " · " : "") + tilde(h.cwd) : "";
    const canResume = !!(h && on && h.session && RESUME[h.kind]);
    $("#x-composer").hidden = !h;
    $("#x-input").disabled = !canResume;
    $("#x-input").placeholder = !h ? "会话已不存在" : !on ? `${machineName(h.machine)} 当前离线，上线后可直接发消息继续…` : "输入消息直接继续对话，自动继承上下文…";
    $("#x-hint").textContent = canResume && h.machine ? machineName(h.machine) : "";
    syncComposerBtn($("#x-composer"));
    renderExtChips(h?.kind, h?.machine, null, canResume && !h?.hub, "h:" + hid);
  }
  async function openHist(hid) {
    const gen = ++extStreamGen;
    const el = $("#x-thread");
    cancelThreadScrollPin(el);
    cancelScheduledThreadDraw(el);
    cancelScheduledThreadScroll(el);
    const key = "h:" + hid;
    const same = el._threadKey === key && !!el._msgs && el.childElementCount > 0;
    if (!same) {
      el._threadKey = key;
      resetEarlier(el, null, "");
      el._msgs = null;
      el._streaming = null;
      el._pendingReset = false;
      primeThread(el, key);
    } else {
      el._pendingReset = false;
    }
    if (!hist.some((h) => h.id === hid)) await loadHistory();
    if (gen !== extStreamGen || view !== "ext" || extCur !== key) return;
    renderHistHead(hid);
    const h = hist.find((x) => x.id === hid);
    if (!h) { el.innerHTML = ""; return; }
    try {
      const q = new URLSearchParams({ kind: h.kind, session: h.session, cwd: h.cwd });
      if (h.machine) q.set("machine", h.machine);
      const r = await api("/api/transcript?" + q);
      if (gen === extStreamGen && view === "ext" && extCur === key) {
        resetEarlier(el, (c) => `/api/transcript?${q}&before=${c}`, key);
        el._msgs = r.messages || []; el._liveEarlier = r.earlier || 0;
        keepThread(key, el._msgs);
        el._redraw = () => { if (gen === extStreamGen && view === "ext" && extCur === key) drawThread(threadMsgs(el), el, "这个会话没有消息。"); };
        el._redraw();
      }
    } catch (err) {
      if (gen === extStreamGen && view === "ext" && extCur === key) el.innerHTML = `<div class="thread-empty">${esc(err.message)}</div>`;
    }
  }
  const RESUME = { claude: (s) => ["--resume", s], codex: (s) => ["resume", s], agy: (s) => ["--conversation", s], pi: (s) => ["--session", s] };
  const extDraftRun = new Map();
  let xChipSeq = 0;
  async function renderExtChips(kind, machine, baseRun, enabled, key) {
    const wrap = $("#x-chips"), mSel = $("#x-model-sel"), eSel = $("#x-effort-sel");
    if (!wrap || !mSel || !eSel) return;
    if (!kind || !enabled) { wrap.hidden = true; return; }
    const seq = ++xChipSeq;
    const saved = getSavedModel(kind, machine || "");
    const draft = extDraftRun.get(key || "") || {
      model: baseRun?.[0] ?? saved?.model ?? "",
      effort: baseRun?.[1] ?? saved?.effort ?? "",
    };
    const info = await modelsFor(kind, machine || "").catch(() => ({ models: [], efforts: [] }));
    if (seq !== xChipSeq) return;
    Object.assign(draft, modelChoice(info, draft.model, draft.effort));
    const list = [...(info.models || [])];
    if (draft.model && !list.some((m) => m.id === draft.model)) list.unshift({ id: draft.model });
    const short = (id) => id.split("/").pop();
    const defShort = info.default ? short(info.default) : "默认模型";
    let html = `<option value="" data-short="${esc(defShort)}" data-sub="${esc(info.default ? "现在是 " + info.default : "agent 自己的默认模型")}" ${!draft.model ? "selected" : ""}>默认${info.default ? "（" + esc(short(info.default)) + "）" : ""}</option>`;
    html += list.map((m) => `<option value="${esc(m.id)}" data-short="${esc(m.label && m.label.length <= 24 ? m.label : short(m.id))}" data-sub="${esc(m.note || (m.label && m.label !== m.id ? m.id : ""))}" ${m.id === draft.model ? "selected" : ""}>${esc(m.label || m.id)}</option>`).join("");
    if (mSel._html !== html) { mSel._html = html; mSel.innerHTML = html; }
    mSel.value = draft.model || "";
    const effs = effortsFor(info, draft.model);
    const eff = effs.includes(draft.effort) ? draft.effort : "";
    const defE = effs.includes(info.default_effort) ? info.default_effort : "";
    let ehtml = `<option value="" data-short="思考 · ${esc(EFFORT_LABEL[defE] || defE || "默认")}" data-sub="使用默认思考强度" ${!eff ? "selected" : ""}>默认${defE ? "（" + esc(EFFORT_LABEL[defE] || defE) + "）" : ""}</option>`;
    ehtml += effs.map((ef) => `<option value="${esc(ef)}" data-short="思考 · ${esc(EFFORT_LABEL[ef] || ef)}" data-sub="${esc(ef)}" ${ef === eff ? "selected" : ""}>${esc(EFFORT_LABEL[ef] || ef)}</option>`).join("");
    if (eSel._html !== ehtml) { eSel._html = ehtml; eSel.innerHTML = ehtml; }
    eSel.value = eff;
    eSel.hidden = effs.length === 0;
    wrap.hidden = false;
    wrap.dataset.key = key || "";
    wrap.dataset.kind = kind;
    wrap.dataset.machine = machine || "";
    enhance(mSel); enhance(eSel);
    syncPick(mSel); syncPick(eSel);
    mSel._pick?.classList.toggle("changed", !!draft.model);
    eSel._pick?.classList.toggle("changed", !!eff);
  }
  $("#x-model-sel")?.addEventListener("change", (ev) => {
    const wrap = $("#x-chips");
    const key = wrap?.dataset.key || "", kind = wrap?.dataset.kind || "", machine = wrap?.dataset.machine || "";
    const prev = extDraftRun.get(key) || { model: "", effort: $("#x-effort-sel")?.value || "" };
    const next = { model: ev.target.value, effort: prev.effort };
    extDraftRun.set(key, next);
    if (kind) saveLastModel(kind, machine, next.model, next.effort);
    renderExtHead();
  });
  $("#x-effort-sel")?.addEventListener("change", (ev) => {
    const wrap = $("#x-chips");
    const key = wrap?.dataset.key || "", kind = wrap?.dataset.kind || "", machine = wrap?.dataset.machine || "";
    const prev = extDraftRun.get(key) || { model: $("#x-model-sel")?.value || "", effort: "" };
    const next = { model: prev.model, effort: ev.target.value };
    extDraftRun.set(key, next);
    if (kind) saveLastModel(kind, machine, next.model, next.effort);
    renderExtHead();
  });
  function currentExtModelChoice() {
    return {
      model: $("#x-model-sel")?.value || "",
      effort: $("#x-effort-sel")?.value || "",
    };
  }
  async function sendInHist(hid, text) {
    const h = hist.find((x) => x.id === hid);
    if (!h || !RESUME[h.kind]) throw new Error("暂不支持继续这个会话");
    if (!histOnline(h)) throw new Error(`${machineName(h.machine)} 当前不在线`);
    const label = histName(h).slice(0, 48);
    const { model, effort } = currentExtModelChoice();
    addPendingThreadMsg($("#x-thread"), text);
    if (h.kind === "codex" && h.session) {
      try {
        await api("/api/codex/send", { body: {
          machine: h.machine || "", thread: h.session, text, model, effort,
        } });
        await loadExternal().catch(() => {});
        const matched = ext.find((x) => x.kind === "codex" && x.session === h.session && (x.machine || "") === (h.machine || ""));
        if (matched) {
          await api(`/api/history/${encodeURIComponent(h.id)}/delete`, { body: {} }).catch(() => {});
          cancelList("hist");
          hist = hist.filter((x) => x.id !== h.id);
          histHash = "";
          renderHist();
          location.hash = "#/x/" + encodeURIComponent(matched.id);
        } else {
          setTimeout(() => openHist(hid), 1200);
        }
        return;
      } catch {}
    }
    toast("正在连接会话并发送…");
    let r;
    try {
      r = await api("/api/agents", { body: {
        kind: h.kind, cwd: h.cwd, machine: h.machine || "", name: "", label,
        model, effort, args: RESUME[h.kind](h.session), prompt: text,
      } });
    } catch (err) {
      removePendingThreadMsg($("#x-thread"), text);
      throw err;
    }
    if (r.warning) toast(r.warning, "attn");
    await api(`/api/history/${encodeURIComponent(h.id)}/delete`, { body: {} }).catch(() => {});
    await api("/api/sessions/archive", { body: { kind: h.kind, machine: h.machine || "", session: h.session, hist_id: h.id, archived: false } }).catch(() => {});
    cancelList("hist");
    hist = hist.filter((x) => x.id !== h.id);
    histHash = "";
    renderHist();
    location.hash = "#/p/" + encodeURIComponent(r.pane_id);
  }
  const extName = (e) => getSessMeta(e.kind, e.machine, e.session, "x:" + e.id)?.title || e.title || (e.cwd ? cleanPath(e.cwd).split(/[\\/]/).filter(Boolean).pop() : "") || KIND_LABEL[e.kind] || e.kind;
  const extOnline = (e) => !e.machine || (state.machines || []).some((m) => m.id === e.machine && m.online);
  const RECENT_N = 10;
  let extAll = store.get("extAll", false);
  const EXT_STATE = { working: "工作中", waiting: "在等后台任务", idle: "空闲", blocked: "等待确认" };
  const isActivelyRunning = st => sideRank(st) === 2;
  function renderExt() { renderSessions(); }
  $("#session-list")?.addEventListener("click", (ev) => {
    if (!ev.target.closest("[data-act=ext-more]")) return;
    ev.preventDefault();
    extAll = !extAll; store.set("extAll", extAll);
    renderSessions();
  });
  let projOpenMap = store.get("projOpen", {});
  const projectScope = id => sideScope((state.projects || []).find(p => p.id === id)?.machine || "", id);
  function isProjOpen(id) { return (projOpenMap[projectScope(id)] ?? projOpenMap[id]) !== false; }
  function setProjOpen(id, open) {
    projOpenMap[projectScope(id)] = !!open;
    store.set("projOpen", projOpenMap);
  }

  function renderSessions() {
    const many = (state.machines || []).length > 1;
    const wl = workerLookup();
    const extRow = (e, inProj = false, pinned = false, byCollie = false) => {
      const open = e.live && e.status === "idle";
      const where = [KIND_LABEL[e.kind] || e.kind, !inProj && many && e.machine ? machineName(e.machine) : "", e.live && !open ? "" : ago(e.updated || e.started)].filter(Boolean).join(" · ");
      const showDot = SHOW_SIDE_DOT.has(e.status);
      const dot = showDot ? sideDotHTML(e.status, EXT_STATE) : "";
      const attnCls = e.live && e.status === "blocked" ? "attn-row" : "";
      const smenuKey = "x:" + e.id;
      const pMark = pinMarkHTML(smenuKey, pinned);
      const nameHTML = byCollie ? `<span class="nm">${esc(extName(e))}</span>${collieMarkHTML()}${pMark}` : `${esc(extName(e))}${pMark}`;
      return `<li class="s-li ${attnCls}${pinned ? " is-pinned" : ""}"><a class="item ${showDot ? "" : "ended"} ${view === "ext" && extCur === e.id ? "active" : ""}" href="#/x/${encodeURIComponent(e.id)}">
        <span class="glyph">${GLYPHS[e.kind] || GLYPHS.agent}</span>
        <span class="body"><div class="name">${nameHTML}</div><div class="sub">${esc(where)}</div></span>${dot}</a>
        <button type="button" class="item-more" data-smenu="${esc(smenuKey)}" title="置顶 / 重命名 / 归属项目 / 归档 / 删除">${MORE_ICO}</button></li>`;
    };
    const histRow = (h, inProj = false, pinned = false, byCollie = false) => {
      const sub = [KIND_LABEL[h.kind] || h.kind, !inProj && many ? machineName(h.machine) : "", ago(h.ended)].filter(Boolean).join(" · ");
      const smenuKey = "h:" + h.id;
      const pMark = pinMarkHTML(smenuKey, pinned);
      return `<li class="s-li${pinned ? " is-pinned" : ""}"><a class="item ended ${view === "ext" && extCur === "h:" + h.id ? "active" : ""}" href="#/h/${encodeURIComponent(h.id)}">
        <span class="glyph">${GLYPHS[h.kind] || GLYPHS.agent}</span>
        <span class="body"><div class="name">${byCollie ? `<span class="nm">${esc(histName(h))}</span>${collieMarkHTML()}${pMark}` : `${esc(histName(h))}${pMark}`}</div><div class="sub">${esc(sub)}</div></span></a>
        <button type="button" class="item-more" data-smenu="${esc(smenuKey)}" title="置顶 / 重命名 / 归属项目 / 归档 / 删除">${MORE_ICO}</button></li>`;
    };
    const paneRow = (a, inProj = false, lastT = 0, pinned = false, byCollie = false) => {
      if (!inProj) {
        const html = itemHTML(a, pinned, byCollie);
        return a.status === "blocked" ? html.replace('<li class="s-li', '<li class="s-li attn-row') : html;
      }
      const named = a.is_agent && a.name !== ROUTER && !byCollie && a.name && !autoName(a.name) && a.topic && a.topic !== a.name ? a.name + " · " : "";
      const quiet = !SHOW_SIDE_DOT.has(a.status);
      const whenPart = quiet && lastT ? " · " + ago(new Date(lastT).toISOString()) : "";
      const sub = a.is_agent ? `${named}${KIND_LABEL[a.kind] || a.kind}${whenPart}` : tilde(a.cwd);
      const more = a.name !== ROUTER ? `<button type="button" class="item-more" data-smenu="p:${esc(a.pane_id)}" title="重命名 / 归属项目 / 归档 / 删除">${MORE_ICO}</button>` : "";
      const attnCls = a.status === "blocked" ? "attn-row" : "";
      return `<li class="s-li ${attnCls}"><a class="item ${quiet ? "ended" : ""} ${view === "pane" && a.pane_id === current ? "active" : ""}" href="#/p/${encodeURIComponent(a.pane_id)}">
        <span class="glyph">${glyph(a)}</span>
        <span class="body"><div class="name">${byCollie ? `<span class="nm">${esc(title(a))}</span>${collieMarkHTML()}` : esc(title(a))}${pinMarkHTML("p:" + a.pane_id, pinned)}</div><div class="sub">${esc(sub)}</div></span>
        ${sideDotHTML(a.status)}</a>${more}</li>`;
    };

    const matchM = (m) => sideMachine === null || (m || "") === sideMachine;
    const isInternalHist = (name) => name === ROUTER || name === "collie-dream";
    const extTimeMap = new Map();
    for (const e of ext) {
      const ck = canonSessKey(e.kind, e.machine, e.session);
      if (ck) extTimeMap.set(ck, +new Date(e.updated || e.started) || 0);
    }

    const seenKeyItem = new Map();
    const pool = [];
    const agentItems = [];
    const seenExtItems = [];
    const replaceInPool = (prev, next) => {
      const idx = pool.indexOf(prev);
      if (idx >= 0) pool[idx] = next;
      else pool.push(next);
    };

    for (const agent of state.agents) {
      const a = { ...agent, status: sideState(agent, agent.status) };
      if (a.name === ROUTER && a.status !== "blocked") continue;
      if (!matchM(a.machine)) continue;
      const meta = getSessMeta(a.kind, a.machine, a.session, "p:" + a.pane_id);
      if (meta?.deleted) continue;
      const ck = canonSessKey(a.kind, a.machine, a.session);
      const isBlocked = a.status === "blocked";
      const isRunning = isActivelyRunning(a.status);
      const groupRank = sideRank(a.status);
      const wLive = sup.workers.find((w) => w.name === a.name && (w.machine || "") === (a.machine || "") && workerActive(w));
      const byCollie = isSessionByCollie(wl, { kind: a.kind, machine: a.machine, session: a.session, name: a.name, fallbackKey: "p:" + a.pane_id, meta });
      const t = (ck && extTimeMap.get(ck)) || +new Date(wLive?.created_at || 0) || +new Date(meta?.updated_at || 0) || 0;
      const proj = projectOfSession(a.kind, a.machine, a.session, a.cwd, "p:" + a.pane_id);
      const pinned = !!meta?.pinned;
      const item = {
        key: "p:" + a.pane_id,
        machine: a.machine || "", proj,
        pinned,
        pinnedAt: meta?.pinned_at || 0,
        byCollie,
        archived: !!meta?.archived && !isBlocked && !isRunning,
        isRunning, isBlocked, groupRank, t,
        active: view === "pane" && current === a.pane_id,
        html: paneRow(a, !!proj, t, pinned, byCollie),
      };
      pool.push(item);
      if (ck) seenKeyItem.set(ck, item);
      agentItems.push({ a, item });
    }

    for (const session of ext) {
      const e = { ...session, status: sideState(session, session.live || sideRank(session.status) === 1 ? session.status : "") };
      if (!matchM(e.machine) || isInternalRouterCwd(e.cwd)) continue;
      const meta = getSessMeta(e.kind, e.machine, e.session, "x:" + e.id);
      if (meta?.deleted) continue;
      const ck = canonSessKey(e.kind, e.machine, e.session);
      const isBlocked = !!(e.live && e.status === "blocked");
      const isRunning = !!(e.live && isActivelyRunning(e.status));
      const prev = ck ? seenKeyItem.get(ck) : null;
      if (prev && !((isRunning || isBlocked) && !prev.isRunning && !prev.isBlocked)) continue;
      const groupRank = sideRank(e.status);
      const proj = projectOfSession(e.kind, e.machine, e.session, e.cwd, "x:" + e.id);
      const pinned = !!meta?.pinned;
      const matchedW = (sup.workers || []).find((w) => workerMatchesExt(w, e));
      const byCollie = isSessionByCollie(wl, { kind: e.kind, machine: e.machine, session: e.session, name: matchedW?.name || e.name || "", fallbackKey: "x:" + e.id, meta });
      const item = {
        key: e.id,
        machine: e.machine || "", proj,
        pinned,
        pinnedAt: meta?.pinned_at || 0,
        byCollie,
        archived: !!meta?.archived && !isBlocked && !isRunning,
        isRunning, isBlocked, groupRank,
        t: +new Date(e.updated || e.started) || 0,
        active: view === "ext" && extCur === e.id,
        html: extRow(e, !!proj, pinned, byCollie),
      };
      if (prev) replaceInPool(prev, item);
      else pool.push(item);
      if (ck) seenKeyItem.set(ck, item);
      seenExtItems.push({ e, item });
    }

    for (const w of (sup.workers || [])) {
      if (!workerActive(w)) continue;
      if (w.name === ROUTER || w.name === "collie-dream") continue;
      if (!matchM(w.machine)) continue;
      const st = sideState(w, workerStatus(w) || "starting");
      const isBlocked = st === "blocked";
      const isRunning = isActivelyRunning(st);
      const matchedExt = seenExtItems.find(({ e }) => workerMatchesExt(w, e));
      if (matchedExt && !((isRunning || isBlocked) && !matchedExt.item.isRunning && !matchedExt.item.isBlocked)) continue;
      const matchedAgent = agentItems.find(({ a }) => (w.pane_id && a.pane_id === w.pane_id) || (w.name && a.name === w.name && (a.machine || "") === (w.machine || "")));
      if (matchedAgent && !(isStructuredWorker(w) && !w.pane_id && (isRunning || isBlocked) && !matchedAgent.item.isRunning && !matchedAgent.item.isBlocked)) continue;
      const ck = canonSessKey(w.kind, w.machine, w.session);
      const prevByKey = ck ? seenKeyItem.get(ck) : null;
      if (prevByKey && !matchedExt && !matchedAgent && !((isRunning || isBlocked) && !prevByKey.isRunning && !prevByKey.isBlocked)) continue;
      const wxid = matchedExt?.e?.id || (isStructuredWorker(w) ? workerExtId(w) : "");
      const meta = getSessMeta(w.kind, w.machine, w.session, wxid ? "x:" + wxid : "w:" + w.name);
      if (meta?.deleted) continue;
      const t = +new Date(w.updated_at || w.created_at) || 0;
      const proj = projectOfSession(w.kind, w.machine, w.session || "", w.cwd || "", wxid ? "x:" + wxid : "w:" + w.name);
      const groupRank = sideRank(st);
      const stLabel = SIDE_STATUS[st]?.[1] ? "" : STATUS_LABEL[st] || st;
      const where = [!proj && many && w.machine ? machineName(w.machine) : "", KIND_LABEL[w.kind] || w.kind, stLabel].filter(Boolean).join(" · ");
      const href = w.pane_id ? `#/p/${encodeURIComponent(w.pane_id)}`
        : wxid ? `#/x/${encodeURIComponent(wxid)}`
        : "#/collie";
      const isActive = Boolean((w.pane_id && view === "pane" && current === w.pane_id) || (wxid && view === "ext" && extCur === wxid));
      const quiet = !SHOW_SIDE_DOT.has(st);
      const attnCls = isBlocked ? " attn-row" : "";
      const item = {
        key: wxid || ("w:" + w.name),
        machine: w.machine || "", proj,
        pinned: !!meta?.pinned, pinnedAt: meta?.pinned_at || 0,
        byCollie: true,
        archived: false,
        isRunning, isBlocked, groupRank, t,
        active: isActive,
        html: `<li class="s-li${attnCls}"><a class="item ${quiet ? "ended" : ""} ${isActive ? "active" : ""}" href="${href}" title="${esc(w.task || "")}">
          <span class="glyph">${GLYPHS[w.kind] || GLYPHS.agent}</span>
          <span class="body"><div class="name"><span class="nm">${esc(w.name)}</span>${collieMarkHTML()}</div><div class="sub">${esc(where)}</div></span>
          ${sideDotHTML(st)}</a></li>`,
      };
      const prev = matchedExt?.item || matchedAgent?.item || prevByKey;
      if (prev) replaceInPool(prev, item);
      else pool.push(item);
      if (ck) seenKeyItem.set(ck, item);
    }

    for (const h of hist) {
      if (isInternalHist(h.name) || !matchM(h.machine)) continue;
      const meta = getSessMeta(h.kind, h.machine, h.session, "h:" + h.id);
      if (meta?.deleted) continue;
      const ck = canonSessKey(h.kind, h.machine, h.session);
      if (ck && seenKeyItem.has(ck)) continue;
      const proj = projectOfSession(h.kind, h.machine, h.session, h.cwd, "h:" + h.id);
      const pinned = !!meta?.pinned;
      const byCollie = isSessionByCollie(wl, { kind: h.kind, machine: h.machine, session: h.session, name: h.name, fallbackKey: "h:" + h.id, meta, flag: h.collie_worker });
      const item = {
        key: "h:" + h.id,
        machine: h.machine || "", proj,
        pinned,
        pinnedAt: meta?.pinned_at || 0,
        byCollie,
        archived: !!meta?.archived,
        isRunning: false, isBlocked: false, groupRank: 4,
        t: +new Date(h.ended) || 0,
        active: view === "ext" && extCur === "h:" + h.id,
        html: histRow(h, !!proj, pinned, byCollie),
      };
      pool.push(item);
      if (ck) seenKeyItem.set(ck, item);
    }

    pool.sort((x, y) => x.groupRank - y.groupRank || Number(y.pinned) - Number(x.pinned)
      || (x.pinned && y.pinned && y.pinnedAt - x.pinnedAt) || y.t - x.t
      || x.machine.localeCompare(y.machine) || x.key.localeCompare(y.key));
    const allowCollie = (x) => !hideCollie || !x.byCollie || x.pinned || (sideStatus === "blocked" && x.isBlocked);
    const unarchived = pool.filter((x) => !x.archived && allowCollie(x));
    const archived = pool.filter((x) => x.archived && allowCollie(x));

    const runCount = unarchived.filter((x) => x.isRunning).length;
    const blkCount = unarchived.filter((x) => x.isBlocked).length;
    const runCntEl = $("#sf-running-cnt"), blkCntEl = $("#sf-blocked-cnt");
    if (runCntEl) runCntEl.textContent = runCount || "";
    if (blkCntEl) blkCntEl.textContent = blkCount || "";
    $$("#session-filter button[data-sf]").forEach((b) => {
      const on = sideStatus === b.dataset.sf;
      b.classList.toggle("on", on);
      b.setAttribute("aria-pressed", String(on));
    });
    const hcBtn = $("#sf-hide-collie");
    if (hcBtn) {
      hcBtn.classList.toggle("on", Boolean(hideCollie));
      hcBtn.setAttribute("aria-pressed", String(Boolean(hideCollie)));
    }

    const matchStatus = (x) => sideStatus === "running" ? x.isRunning : sideStatus === "blocked" ? x.isBlocked : true;

    // 1. Pinned Projects Section (Fixed at Top)
    const allProjs = (state.projects || []).filter((p) => matchM(p.machine));
    const projGrp = $("#project-group"), projListEl = $("#project-list"), projCntEl = $("#project-count");
    if (projGrp && projListEl) {
      const byProj = new Map(allProjs.map(p => [sideScope(p.machine || "", p.id), []]));
      for (const item of unarchived) {
        if (item.proj && matchStatus(item)) {
          byProj.get(sideScope(item.machine, item.proj.id))?.push(item);
        }
      }
      const visibleProjs = sideStatus ? allProjs.filter((p) => (byProj.get(sideScope(p.machine || "", p.id)) || []).length > 0) : allProjs;
      projGrp.hidden = Boolean(sideStatus && !visibleProjs.length);
      if (projCntEl) projCntEl.textContent = visibleProjs.length || "";

      const projHTML = visibleProjs.length
        ? visibleProjs.map((p) => {
          const items = byProj.get(sideScope(p.machine || "", p.id)) || [];
          const hasBlocked = items.some((x) => x.isBlocked);
          const hasRunning = items.some((x) => x.isRunning);
          const open = !!sideStatus || isProjOpen(p.id);
          const mOn = extOnline({ machine: p.machine });
          const where = many && sideMachine === null ? machineName(p.machine) : "";
          const badgeParts = [where, !mOn ? "离线" : "", items.length ? String(items.length) : ""].filter(Boolean).join(" · ");
          const collapsedDot = !open && (hasBlocked || hasRunning)
            ? `<span class="dot ${hasBlocked ? "blocked" : "working"}"></span>` : "";
          const childHTML = open
            ? `<ul class="list proj-sessions">${items.length
                ? items.map((x) => x.html).join("")
                : !mOn
                  ? `<li class="empty-hint">${esc(machineName(p.machine))} 当前离线，重连后自动同步会话</li>`
                  : `<li><button type="button" class="empty-proj-sess" data-proj-new="${esc(p.id)}">${PLUS_ICO}<span>在此项目新建会话</span></button></li>`
              }</ul>`
            : "";
          return `<div class="proj-node ${open ? "open" : ""}" data-proj-id="${esc(p.id)}">
            <div class="proj-row" data-proj-toggle="${esc(p.id)}" title="${esc(machineName(p.machine) + " · " + tilde(p.cwd))}">
              <span class="proj-chev">${CHEV_RIGHT_ICO}</span>
              <span class="proj-ico">${open ? GLYPHS.folderOpen : GLYPHS.folder}</span>
              <span class="proj-main">
                <span class="proj-name">${esc(p.name)}</span>
                ${badgeParts ? `<span class="proj-sub">${esc(badgeParts)}</span>` : ""}
              </span>
              ${collapsedDot}
              <span class="proj-acts">
                <button type="button" class="proj-act" data-proj-new="${esc(p.id)}" title="在「${esc(p.name)}」下新建会话">${PLUS_ICO}</button>
                <button type="button" class="proj-act" data-pmenu="${esc(p.id)}" title="项目管理">${MORE_ICO}</button>
              </span>
            </div>
            ${childHTML}
          </div>`;
        }).join("")
        : `<button type="button" class="proj-empty-cta" data-open-launch="project">${GLYPHS.folder}<span>点击绑定常用项目目录，会话自动按项目归组</span></button>`;
      if (projListEl._html !== projHTML) {
        projListEl._html = projHTML;
        projListEl.innerHTML = projHTML;
      }
    }

    const loose = unarchived.filter(x => !x.proj && matchStatus(x));
    const sessTitleEl = $("#session-group-title"), sessCntEl = $("#session-count");
    if (sessTitleEl) sessTitleEl.textContent = (state.projects || []).length ? "独立会话" : "会话";
    if (sessCntEl) sessCntEl.textContent = loose.length || "";

    const pinnedLooseN = loose.filter((x) => x.pinned).length;
    const baseCap = pinnedLooseN + RECENT_N;
    let shown = extAll ? loose : loose.slice(0, baseCap);
    const cur = !shown.some((x) => x.active) && loose.find((x) => x.active);
    if (cur) shown = [...shown, cur];

    const moreBtn = loose.length > baseCap
      ? `<li><button type="button" class="more-row ${extAll ? "open" : ""}" data-act="ext-more">
          <svg viewBox="0 0 24 24"><path d="M6 9l6 6 6-6"/></svg>
          <span>${extAll ? "收起" : `展开其余 ${loose.length - baseCap} 个`}</span>
        </button></li>`
      : "";

    const emptyMsg = sideStatus === "running" ? "当前没有正在进行中的独立会话"
      : sideStatus === "blocked" ? "当前没有待审核的独立会话"
      : sideMachine !== null ? "这台电脑暂无独立会话"
      : "暂无独立会话，可点击上方「新建会话」或「新建项目」";

    const listEl = $("#session-list");
    if (listEl) {
      const listHTML = shown.length ? shown.map((x) => x.html).join("") + moreBtn : `<li class="empty-hint">${emptyMsg}</li>`;
      if (listEl._html !== listHTML) {
        listEl._html = listHTML;
        listEl.innerHTML = listHTML;
      }
    }

    const archGrp = $("#archived-group"), archList = $("#archived-list"), archCnt = $("#archived-count");
    if (archGrp && archList) {
      archGrp.hidden = !archived.length;
      if (archCnt) archCnt.textContent = archived.length || "";
      const archHTML = archived.map((x) => x.html).join("");
      if (archList._html !== archHTML) {
        archList._html = archHTML;
        archList.innerHTML = archHTML;
      }
      if (archived.some((x) => x.active)) archGrp.open = true;
    }
    restoreSidePosition(pool.find(x => x.active));
  }
  let extSoonT = null, extSoonN = 0;
  function extSoon() {
    if (extSoonT || extSoonN >= 15) return;
    extSoonN++;
    extSoonT = setTimeout(() => { extSoonT = null; if (view === "ext") loadExternal(); }, 1500);
  }
  function extWorking(gone) {
    const box = $("#x-working");
    const e = !gone && !extCur?.startsWith("h:") && ext.find((x) => x.id === extCur);
    const st = e && e.live ? e.status : "";
    const text = { working: "正在生成回复…", blocked: "正在等待确认…" }[st];
    if (!text) { box.hidden = true; return; }
    const was = nearBottom($("#x-thread"));
    box.className = "working-row " + st;
    box.innerHTML = `<span class="dot ${st}"></span>${esc(text)}`;
    box.hidden = false;
    stick($("#x-thread"), was);
  }
  function renderExtHead(gone) {
    extWorking(gone);
    if (extCur?.startsWith("h:")) return renderHistHead(extCur.slice(2));
    const e = ext.find((x) => x.id === extCur);
    if (!e) {
      $("#x-status").textContent = gone ? "会话已结束" : "正在读取会话…";
      $("#x-status").className = "status " + (gone ? "ended" : "unknown");
      $("#x-tag").hidden = true;
      $("#x-input").disabled = true;
      if ($("#x-chips")) $("#x-chips").hidden = true;
      syncComposerBtn($("#x-composer"));
      if (!gone) extSoon();
      return;
    }
    markExtSeen(e);
    const meta = getSessMeta(e.kind, e.machine, e.session, "x:" + e.id);
    const byCollie = isSessionByCollie(workerLookup(), { kind: e.kind, machine: e.machine, session: e.session, name: "", fallbackKey: "x:" + e.id, meta });
    const on = extOnline(e);
    $("#x-name").textContent = extName(e);
    $("#x-kind").textContent = KIND_LABEL[e.kind] || e.kind;
    const xTag = $("#x-tag");
    xTag.className = byCollie && !meta?.archived ? "head-collie-wrap" : "tag";
    xTag.hidden = !byCollie && !meta?.archived;
    xTag.innerHTML = `${byCollie ? collieMarkHTML() : ""}${meta?.archived ? "已归档" : ""}`;
    $("#x-cwd").textContent = (e.machine ? machineName(e.machine) + " · " : "") + tilde(e.cwd);

    if (e.live && !gone) {
      const stLabel = { working: "工作中", waiting: "在等后台任务", idle: "在线空闲", blocked: "等待确认" }[e.status] || "在线";
      $("#x-status").textContent = stLabel + (e.app ? ` · ${e.app}` : "");
      $("#x-status").className = "status " + (e.status || "unknown");
    } else {
      $("#x-status").textContent = gone ? "已结束" : `上次对话 ${ago(e.updated || e.started)}`;
      $("#x-status").className = "status ended";
    }

    const busyElsewhere = !!(e.live && !e.can_send && (e.status === "working" || e.status === "blocked"));
    const extWorkingNow = !!(on && !gone && e.live && e.status === "working");
    const cliHistory = e.app === "Antigravity CLI";
    const canChat = !!(on && !busyElsewhere && (e.can_send || e.can_take_over || (!cliHistory && e.session)));
    $("#x-composer").hidden = false;
    $("#x-input").disabled = !canChat;
    $("#x-input").placeholder = !on ? `${machineName(e.machine)} 当前离线，上线后可直接继续对话…`
      : busyElsewhere ? (e.status === "blocked" ? `正在 ${e.app || "原窗口"} 等待确认（当前回合仍由桌面端持有，可在桌面端直接回复，或等当前回合停下后在此回复）…` : `正在 ${e.app || "原窗口"} 中执行，当前步骤完成后即可直接发消息…`)
      : extWorkingNow ? (e.kind === "codex" ? "任务执行中，可直接输入补充指令插话（实时注入当前回合）…" : "任务执行中，可直接输入补充消息（自动排队跟进）…")
      : cliHistory && !canChat ? e.read_only || "只能查看历史记录"
      : "输入消息继续对话…";
    $("#x-hint").textContent = canChat && e.machine ? machineName(e.machine) : "";
    syncComposerBtn($("#x-composer"));
    renderExtChips(e.kind, e.machine, e.run, canChat && !e.hub, "x:" + e.id);
    if ($("#x-thread")?._redraw) $("#x-thread")._redraw();
  }
  bindComposer($("#x-composer"), $("#x-input"), async (text) => {
    if (!text.trim()) return;
    if (extCur?.startsWith("h:")) {
      await sendInHist(extCur.slice(2), text);
      return;
    }
    const e = ext.find((x) => x.id === extCur);
    if (!e) throw new Error("找不到这个会话");
    const { model, effort } = currentExtModelChoice();
    const wantCustomRun = (e.run ? (model !== (e.run[0] || "") || effort !== (e.run[1] || "")) : Boolean(model || effort));
    addPendingThreadMsg($("#x-thread"), text);
    if (e.can_send && !(wantCustomRun && !e.live && e.can_take_over && e.kind !== "codex")) {
      const prevLive = e.live, prevStatus = e.status;
      cancelList("ext");
      e.live = true;
      e.status = "working";
      renderExt();
      renderExtHead();
      try {
        const r = await api(`/api/external/${encodeURIComponent(e.id)}/send`, { body: { text, model, effort } });
        if (r.note) toast(r.note, "attn");
        if (model || effort) e.run = [model || "", effort || ""];
        renderExt();
        renderExtHead();
        setTimeout(() => loadExternal().catch(() => {}), 800);
        return;
      } catch (err) {
        e.live = prevLive;
        e.status = prevStatus;
        renderExt();
        renderExtHead();
        if (prevLive || !e.session || /正在桌面端|占用/.test(err.message || "")) {
          removePendingThreadMsg($("#x-thread"), text);
          throw err;
        }
        // Desktop IPC / shared daemon wasn't holding this thread: seamlessly resume via CLI below!
      }
    }
    toast("正在连接会话并发送…");
    let r;
    try {
      r = await api(`/api/external/${encodeURIComponent(e.id)}/takeover`, { body: { prompt: text, label: extName(e), model, effort } });
    } catch (err) {
      removePendingThreadMsg($("#x-thread"), text);
      throw err;
    }
    if (r.warning) toast(r.warning, "attn");
    await api("/api/sessions/archive", { body: { kind: e.kind, machine: e.machine || "", session: e.session, ext_id: e.id, archived: false } }).catch(() => {});
    cancelList("ext");
    ext = ext.filter((x) => x.id !== e.id);
    renderExt();
    location.hash = "#/p/" + encodeURIComponent(r.pane_id);
  }, () => {
    if (!extCur) return "";
    if (extCur.startsWith("h:")) {
      const h = hist.find((x) => x.id === extCur.slice(2));
      return h?.hub ? tagged(h.machine || "", h.hub) : h?.machine || "";
    }
    const e = ext.find((x) => x.id === extCur);
    return e?.hub ? tagged(e.machine || "", e.hub) : e?.machine || "";
  });
  let extStreamGen = 0;
  function closeExt() {
    extStreamGen++;
    extStream?.close();
    extStream = null;
    const el = $("#x-thread");
    cancelScheduledThreadDraw(el);
    cancelScheduledThreadScroll(el);
  }
  async function openExt(id) {
    closeExt();
    extCur = id;
    if (id.startsWith("h:")) return openHist(id.slice(2));
    const gen = ++extStreamGen;
    const el = $("#x-thread");
    cancelThreadScrollPin(el);
    const key = "x:" + id;
    const same = el._threadKey === key && !!el._msgs && el.childElementCount > 0;
    if (!same) {
      el._threadKey = key;
      el._msgs = null;
      el._streaming = null;
      el._pendingReset = false;
      primeThread(el, key);
    } else {
      el._pendingReset = false;
    }
    resetEarlier(el, (c) => `/api/external/${encodeURIComponent(id)}/earlier?before=${c}`, key);
    extSoonN = 0;
    if (!ext.some((e) => e.id === id)) await loadExternal();
    if (gen !== extStreamGen || view !== "ext" || extCur !== id) return;
    renderExtHead();
    // The stream drops when the hub restarts or the computer reconnects:
    // try again in a moment, keeping what is on screen.
    let tries = 0;
    const connect = () => {
      if (gen !== extStreamGen || view !== "ext" || extCur !== id) return;
      const es = extStream = openES(`/api/external/${encodeURIComponent(id)}/chat`);
      const mine = () => gen === extStreamGen && es === extStream && view === "ext" && extCur === id;
      es.addEventListener("reset", (ev) => {
        if (!mine()) return;
        if (ev.data && JSON.parse(ev.data)?.truncated && !es._gapShown) {
          es._gapShown = true;
          toast("部分消息缺失，请重新加载会话。", "attn");
        }
        el._pendingReset = true;
        el._streaming = null;
      });
      es.addEventListener("meta", (ev) => {
        if (!mine()) return;
        tries = 0; extSoonN = 0;
        if (!ext.some((e) => e.id === id)) loadExternal();
        if (!JSON.parse(ev.data).structured) el.innerHTML = `<div class="thread-empty">还没有找到这个会话的记录。</div>`;
      });
      const show = (msgs) => { keepThread(key, msgs); if (mine()) { drawThread(msgs, el, "这个会话还没有消息。"); extWorking(); } };
      el._redraw = () => { if (mine()) show(threadMsgs(el)); };
      es.addEventListener("patch", (ev) => mine() && show(applyPatch(el, JSON.parse(ev.data))));
      es.addEventListener("streaming", (ev) => {
        if (!mine()) return;
        const d = JSON.parse(ev.data);
        el._streaming = d && d.text ? { text: d.text, phase: d.phase || "final_answer" } : null;
        scheduleThreadDraw(el, () => { if (mine() && el._redraw) el._redraw(); });
      });
      es.addEventListener("status", (ev) => {
        if (!mine()) return;
        const st = JSON.parse(ev.data);
        if (!st.live || st.status !== "working") el._streaming = null;
        const cur = ext.find((x) => x.id === id);
        if (cur) {
          cancelList("ext");
          cur.live = !!st.live;
          cur.status = st.status || "";
          if (typeof st.can_send === "boolean") cur.can_send = st.can_send;
          renderExt();
          renderExtHead();
          scheduleThreadDraw(el, () => { if (mine() && el._redraw) el._redraw(); });
        }
      });
      es.addEventListener("messages", (ev) => {
        if (!mine()) return;
        el._pendingReset = false;
        el._msgs = null;
        el._older = null;
        show(JSON.parse(ev.data));
      }); // an older computer
      es.addEventListener("gone", () => { if (!mine()) return; closeExt(); renderExtHead(true); });
      es.onerror = () => {
        if (es.readyState !== EventSource.CLOSED || !mine()) return;
        const curE = ext.find((x) => x.id === id);
        if (curE && !extOnline(curE)) {
          if (!el.querySelector(".msg")) {
            el.innerHTML = `<div class="thread-empty">${esc(machineName(curE.machine))} 当前离线，电脑重新连接后即可加载对话内容并继续发消息。</div>`;
          }
          setTimeout(() => { if (extStream === es && mine()) connect(); }, 5000);
          return;
        }
        if (++tries > 20) { renderExtHead(true); return; }
        if (!el.querySelector(".msg")) el.innerHTML = `<div class="thread-empty">连不上那台电脑，正在重试…</div>`;
        setTimeout(() => { if (extStream === es && mine()) connect(); }, Math.min(1000 * tries, 5000));
      };
    };
    connect();
  }

  // ───────────────────────────── preferences (per device, in localStorage)
  const MOBILE_SCALES = ["100", "90", "82", "75"];
  const SCALE_ICO = '<svg viewBox="0 0 24 24"><circle cx="11" cy="11" r="6.5"/><path d="M19.5 19.5l-3.6-3.6M8.5 11h5"/></svg>';
  const FS_ENTER_ICO = '<svg viewBox="0 0 24 24"><path d="M8 3H5a2 2 0 0 0-2 2v3M21 8V5a2 2 0 0 0-2-2h-3M3 16v3a2 2 0 0 0 2 2h3M16 21h3a2 2 0 0 0 2-2v-3"/></svg>';
  const FS_EXIT_ICO = '<svg viewBox="0 0 24 24"><path d="M8 3v3a2 2 0 0 1-2 2H3M21 8h-3a2 2 0 0 1-2-2V3M3 16h3a2 2 0 0 1 2 2v3M16 21v-3a2 2 0 0 1 2-2h3"/></svg>';
  const prefs = {
    theme: () => store.get("theme", "system"),
    text: () => store.get("text", "normal"),
    mobileScale: () => {
      const v = String(store.get("mobileScale", "100"));
      return MOBILE_SCALES.includes(v) ? v : "100";
    },
    sendKey: () => store.get("sendKey", "enter"),
    notify: () => store.get("notify", true),
    fold: () => store.get("fold", true),
  };
  const darkMQ = matchMedia("(prefers-color-scheme: dark)");
  const isMac = /Mac|iPhone|iPad/.test(navigator.platform);
  const THEME_ICONS = {
    light: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg>',
    dark: '<svg viewBox="0 0 24 24"><path d="M20.5 14.5A8.5 8.5 0 0 1 9.5 3.5a8.5 8.5 0 1 0 11 11z"/></svg>',
    system: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8.5"/><path d="M12 3.5v17a8.5 8.5 0 0 0 0-17z" fill="currentColor" stroke="none"/></svg>',
  };
  function syncShortcutsUI() {
    const kbd = $("#cmdk-kbd");
    if (kbd) kbd.textContent = isMac ? "⌘K" : "Ctrl K";
    const sh = $("#super-send-hint");
    if (sh) sh.textContent = prefs.sendKey() === "mod" ? (isMac ? "⌘↵ 发送" : "Ctrl↵ 发送") : "↵ 发送";
  }
  function applyLook() {
    const root = document.documentElement;
    const t = prefs.theme(), x = prefs.text(), s = prefs.mobileScale();
    if (t === "system") delete root.dataset.theme; else root.dataset.theme = t;
    if (x === "normal") delete root.dataset.text; else root.dataset.text = x;
    if (s === "100") delete root.dataset.mobileScale; else root.dataset.mobileScale = s;
    if (superInputEl) grow(superInputEl);
    const dark = t === "dark" || (t === "system" && darkMQ.matches);
    $$('meta[name="theme-color"]').forEach((m) => { m.removeAttribute("media"); m.content = dark ? "#0d1016" : "#fcfcfd"; });
    const tb = $("#theme-btn");
    if (tb) {
      tb.innerHTML = THEME_ICONS[t] || THEME_ICONS.system;
      tb.title = `外观主题：${{ system: "跟随系统", light: "浅色模式", dark: "深色模式" }[t] || "跟随系统"}（点击切换）`;
    }
    const sb = $("#mobile-scale-btn");
    if (sb) {
      const scaled = s !== "100";
      sb.classList.toggle("is-scaled", scaled);
      sb.innerHTML = scaled ? `${s}%` : SCALE_ICO;
      sb.title = `视图缩放：${s}%（点击切换）`;
    }
    const sv = $("#mobile-scale-val");
    if (sv) sv.textContent = s + "%";
    $$("#mobile-scale-opts button[data-mscale]").forEach((b) => {
      const on = b.dataset.mscale === s;
      b.classList.toggle("on", on);
      b.setAttribute("aria-checked", String(on));
    });
    syncShortcutsUI();
    dispatchEvent(new Event("collie:theme"));
  }
  function closeMobileScalePop() {
    const pop = $("#mobile-scale-pop"), btn = $("#mobile-scale-btn");
    if (pop && !pop.hidden) { pop.hidden = true; restoreFocus(btn); }
    if (btn) {
      btn.classList.remove("open");
      btn.setAttribute("aria-expanded", "false");
    }
  }
  function setMobileScale(next, silent = false) {
    const v = MOBILE_SCALES.includes(String(next)) ? String(next) : "100";
    store.set("mobileScale", v);
    applyLook();
    if (view === "settings" && settingsTab === "local") loadPanel("settings");
    if (!silent) toast(`视图缩放：${v}%`);
  }
  $("#mobile-scale-btn")?.addEventListener("click", (e) => {
    e.stopPropagation();
    const pop = $("#mobile-scale-pop"), btn = $("#mobile-scale-btn");
    if (!pop || !btn) return;
    const open = pop.hidden;
    if (open) toggleQuotaPop(false);
    pop.hidden = !open;
    btn.classList.toggle("open", open);
    btn.setAttribute("aria-expanded", String(open));
  });
  $("#mobile-scale-opts")?.addEventListener("click", (e) => {
    const b = e.target.closest("button[data-mscale]");
    if (!b) return;
    setMobileScale(b.dataset.mscale);
    closeMobileScalePop();
  });
  document.addEventListener("click", (e) => {
    const pop = $("#mobile-scale-pop"), btn = $("#mobile-scale-btn");
    if (!pop || pop.hidden) return;
    if (pop.contains?.(e.target) || btn?.contains?.(e.target)) return;
    closeMobileScalePop();
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") closeMobileScalePop();
  });
  addEventListener("resize", closeMobileScalePop);

  // Mobile fullscreen + immersive compact mode (native Fullscreen API with iOS Safari fallback)
  let mobileImmersive = false;
  let nativeFsActive = false;
  const isNativeFullscreen = () => Boolean(document.fullscreenElement || document.webkitFullscreenElement);
  function syncMobileFullscreenUI() {
    const on = mobileImmersive || isNativeFullscreen();
    const root = document.documentElement;
    if (on) root.dataset.mobileImmersive = "1"; else delete root.dataset.mobileImmersive;
    const fb = $("#mobile-fs-btn");
    if (fb) {
      fb.classList.toggle("active", on);
      fb.setAttribute("aria-pressed", String(on));
      fb.innerHTML = on ? FS_EXIT_ICO : FS_ENTER_ICO;
      fb.title = on ? "退出全屏 / 沉浸模式" : "全屏 / 沉浸模式";
    }
    if (on) {
      const rp = $("#router-pop");
      if (rp && !rp.hidden) {
        rp.hidden = true;
        $("#router-cfg-btn")?.classList.remove("open");
      }
    }
    if (typeof setVH === "function") setVH();
  }
  function toggleMobileFullscreen(force) {
    const cur = mobileImmersive || isNativeFullscreen();
    const next = typeof force === "boolean" ? force : !cur;
    closeMobileScalePop();
    if (next) {
      mobileImmersive = true;
      syncMobileFullscreenUI();
      const el = document.documentElement;
      const req = el.requestFullscreen || el.webkitRequestFullscreen;
      if (typeof req === "function") {
        try {
          const p = req.call(el);
          if (p && typeof p.then === "function") {
            p.then(() => { nativeFsActive = true; syncMobileFullscreenUI(); })
              .catch(() => { toast("已开启沉浸模式（添加到主屏幕可隐藏地址栏）"); });
          } else {
            nativeFsActive = isNativeFullscreen();
            syncMobileFullscreenUI();
          }
        } catch {
          toast("已开启沉浸模式（添加到主屏幕可隐藏地址栏）");
        }
      } else {
        toast("已开启沉浸模式（添加到主屏幕可隐藏地址栏）");
      }
    } else {
      mobileImmersive = false;
      nativeFsActive = false;
      if (isNativeFullscreen()) {
        const ex = document.exitFullscreen || document.webkitExitFullscreen;
        if (typeof ex === "function") {
          try { Promise.resolve(ex.call(document)).catch(() => {}); } catch {}
        }
      }
      syncMobileFullscreenUI();
    }
  }
  function onFullscreenChange() {
    const fs = isNativeFullscreen();
    if (fs) {
      nativeFsActive = true;
      mobileImmersive = true;
    } else if (nativeFsActive) {
      nativeFsActive = false;
      mobileImmersive = false;
    }
    syncMobileFullscreenUI();
  }
  $("#mobile-fs-btn")?.addEventListener("click", () => toggleMobileFullscreen());
  document.addEventListener("fullscreenchange", onFullscreenChange);
  document.addEventListener("webkitfullscreenchange", onFullscreenChange);
  syncMobileFullscreenUI();
  darkMQ.addEventListener("change", applyLook);
  $("#theme-btn")?.addEventListener("click", () => {
    const order = ["system", "light", "dark"];
    const next = order[(order.indexOf(prefs.theme()) + 1) % order.length];
    store.set("theme", next);
    applyLook();
    if (view === "settings" && settingsTab === "local") loadPanel("settings");
    toast(`外观：${{ system: "跟随系统", light: "浅色模式", dark: "深色模式" }[next]}`);
  });
  applyLook();

  // ───────────────────────────── Top-Right Model Quota Popover (delegated to web/quota.js)
  function quotaTarget() {
    const r = sup.router;
    if (view === "pane" || view === "ext") {
      const a = view === "pane" ? find(current) : extCur?.startsWith("h:")
        ? hist.find(x => x.id === extCur.slice(2)) : ext.find(x => x.id === extCur);
      if (!a?.kind) return null;
      if (!r?.pane_id || a.pane_id !== r.pane_id) {
        const worker = view === "pane" && sup.workers.find(w => w.pane_id === a.pane_id && !w.ended);
        return { machine: a.machine, kind: a.kind, model: a.run?.[0] ?? worker?.run?.[0] ?? worker?.model ?? "" };
      }
    }
    if (!r?.kind) return null;
    return { machine: routerModelMachine(r), kind: r.kind, model: r.model };
  }

  let quotaTimer = null;
  const quotaUI = window.CollieQuota
    ? window.CollieQuota.initQuotaUI({
        $, api, toast, esc, hhmm, osGlyph, GLYPHS, AGENT_LABEL,
        getHubs: () => hubs, tagged, quotaTarget, modelsFor,
      })
    : { loadQuotas: async () => {}, toggleQuotaPop: () => {}, syncTarget: () => {} };
  const loadQuotas = (fresh = false) => quotaUI.loadQuotas(fresh);
  const toggleQuotaPop = (open) => quotaUI.toggleQuotaPop(open);

  function prefsHTML() {
    const seg = (key, cur, opts) => `<div class="seg" data-pref="${key}">${opts.map(([v, label]) =>
      `<button type="button" data-v="${v}" class="${v === cur ? "on" : ""}">${label}</button>`).join("")}</div>`;
    const sw = (key, on) => `<button type="button" class="switch" role="switch" aria-checked="${on}" data-pref="${key}"></button>`;
    const row = (title, sub, ctl) => `<div class="pref"><div class="pl"><span class="pref-title">${title}</span>${sub ? `<small>${sub}</small>` : ""}</div>${ctl}</div>`;
    const perm = !("Notification" in window) ? "这个浏览器不支持通知（手机上通常要先添加到主屏幕）"
      : Notification.permission === "denied" ? "浏览器已拒绝通知，需要在浏览器的网站设置里打开"
      : "页面在后台时，agent 需要你确认或完成任务会弹通知";
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    return `<div class="settings prefs">
      <section class="card set-sec pref-sec">
        <header>
          <span class="set-ico"><svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg></span>
          <div class="set-head-txt"><h4>外观与排版</h4><p>仅保存在当前浏览器的本地存储中，不同电脑或手机可各自保持独立阅读偏好。</p></div>
        </header>
        <div class="pref-list">
          ${row("外观主题", "跟随系统时，设备切换深浅色模式会自动同步", seg("theme", prefs.theme(), [["system", '<span class="theme-swatch system"></span>跟随系统'], ["light", '<span class="theme-swatch light"></span>浅色'], ["dark", '<span class="theme-swatch dark"></span>深色']]))}
          ${row("对话文字字号", "调整聊天正文与输入框的阅读字号", seg("text", prefs.text(), [["small", "紧凑"], ["normal", "标准"], ["large", "大字号"]]))}
          ${row("手机端整体缩放", "在手机浏览器中缩小界面元素，单屏查看更多对话与表格内容", seg("mobileScale", prefs.mobileScale(), [["100", "100%"], ["90", "90%"], ["82", "82%"], ["75", "75%"]]))}
        </div>
      </section>
      <section class="card set-sec pref-sec">
        <header>
          <span class="set-ico"><svg viewBox="0 0 24 24"><rect x="2" y="5" width="20" height="14" rx="2.5"/><path d="M6 9h.01M10 9h.01M14 9h.01M18 9h.01M8 15h8"/></svg></span>
          <div class="set-head-txt"><h4>会话交互习惯</h4><p>定制消息发送按键与工具调用折叠展示方式。</p></div>
        </header>
        <div class="pref-list">
          ${row("发送消息快捷键", "另一种按键组合用于换行；Shift + Enter 始终换行", seg("sendKey", prefs.sendKey(), [["enter", "Enter"], ["mod", mac ? "⌘ Enter" : "Ctrl Enter"]]))}
          ${row("折叠连续的工具步骤", "连续工具调用超过 3 步时自动收拢，保持对话清爽", sw("fold", prefs.fold()))}
        </div>
      </section>
      <section class="card set-sec pref-sec">
        <header>
          <span class="set-ico"><svg viewBox="0 0 24 24"><path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.73 21a2 2 0 0 1-3.46 0"/></svg></span>
          <div class="set-head-txt"><h4>本机桌面通知</h4><p>当浏览器处于后台标签页时接收待审核与结项提醒。</p></div>
        </header>
        <div class="pref-list">
          ${row("浏览器通知提醒", esc(perm), sw("notify", prefs.notify() && (!("Notification" in window) || Notification.permission !== "denied")))}
        </div>
      </section>
    </div>`;
  }

  // ───────────────────────────── devices
  let devTimer;
  let devAddr = store.get("pairAddr", "");
  let pairing = { browser: null, machine: null }; // {code, expires}

  function openDevices() {
    clearInterval(devTimer);
    loadDevices();
    devTimer = setInterval(loadDevices, 5000);
  }

  async function newCode(kind) {
    const r = await api("/api/pair/new", { body: { kind } });
    pairing[kind] = { code: r.code, expires: new Date(r.expires).getTime() };
    return r;
  }

  const left = (p) => { const s = Math.max(0, Math.round((p.expires - Date.now()) / 1000)); return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`; };

  // A newer release: the footer says so, the devices page says where and how.
  const unixInstallCmd = (base, args) => {
    const b = (base || location.origin).replace(/\/+$/, "");
    return `curl -fsSL ${b}/install.sh | COLLIE_HUB_MIRROR=${b} sh -s -- ${args}`;
  };
  const winCmd = (base, args) => {
    const b = (base || location.origin).replace(/\/+$/, "");
    return `powershell -ExecutionPolicy Bypass -Command "[Net.ServicePointManager]::SecurityProtocol=[Net.SecurityProtocolType]::Tls12; & ([scriptblock]::Create((irm ${b}/install.ps1))) ${args}"`;
  };
  const installCmdFor = (os, args, base) => /^windows\b/i.test(os || "") ? winCmd(base, args) : unixInstallCmd(base, args);
  const isOld = (have, latest) => {
    const p = (v) => /^v\d+\.\d+\.\d+$/.test(v || "") ? v.slice(1).split(".").map(Number) : null;
    const a = p(have), b = p(latest);
    if (!a || !b) return false;
    for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] < b[i];
    return false;
  };
  async function checkUpdates() {
    try {
      const r = await api("/api/version");
      const n = $("#update-note");
      n.hidden = !r.outdated?.length;
      n.title = r.outdated?.length ? `Collie ${r.latest} 已发布，可以更新：${r.outdated.join("、")}（看「设备」页）` : "";
    } catch {}
  }
  checkUpdates();
  setInterval(checkUpdates, 30 * 60 * 1000);
  let pairOS = /Windows/i.test(navigator.userAgent) ? "win" : "unix";
  // Which agents a computer has: nothing when not known (an older node).
  const agentsTag = (list) => !Array.isArray(list) ? ""
    : list.length ? `<span class="agent-chips" title="这台电脑已安装的 Agent">${list.map((k) => `<span class="agent-chip">${GLYPHS[k] || ""}<span>${esc(AGENT_LABEL[k] || k)}</span></span>`).join("")}</span>`
    : `<span class="tag attn" title="未找到 claude、codex、agy 或 pi 命令，请安装后重连">未装 Agent</span>`;
  const verTag = (have, latest, cmd) => !have ? "" : isOld(have, latest)
    ? `<span class="tag attn" title="${esc("更新：" + cmd)}">${esc(have)} → ${esc(latest)}</span>` : `<span class="mono">${esc(have)}</span>`;
  const updateRow = (have, latest, cmd, note, id, name) => isOld(have, latest)
    ? `<div class="update-cmd"><p class="pair-hint">发现新版本 <b>${esc(latest)}</b> <button class="btn small primary" data-update="${esc(id)}" data-name="${esc(name)}">一键升级到 ${esc(latest)}</button></p><p class="pair-hint muted">若在线升级未响应，可在该电脑终端执行${note ? "（" + esc(note) + "）" : ""}：</p><div class="code"><span>${esc(cmd)}</span><button class="icon-btn" data-copy="${esc(cmd)}" title="复制"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div></div>` : "";

  async function loadDevices() {
    let r;
    try { r = await api("/api/devices"); } catch (err) { $("#devices-body").innerHTML = `<p class="panel-intro">${esc(err.message)}</p>`; return; }
    if (view !== "devices") return;
    const addrs = r.addresses || [];
    if (!addrs.includes(devAddr)) devAddr = addrs[0] || location.origin;
    const fresh = (k) => pairing[k] && pairing[k].expires - Date.now() > 15000;
    if (!fresh("browser")) await newCode("browser").catch(() => {});
    const pb = pairing.browser;
    const phoneURL = pb ? `${devAddr}/?pair=${pb.code}` : "";
    const pm = fresh("machine") ? pairing.machine : null;
    const nodeArgs = pm ? `node --hub ${devAddr} --code ${pm.code}` : "";
    const nodeCmd = pm ? `collie ${nodeArgs} --daemon` : "";
    const installCmd = pm ? unixInstallCmd(devAddr, nodeArgs) : "";
    const installWinCmd = pm ? winCmd(devAddr, nodeArgs) : "";
    const hubCmd = installCmdFor(r.hub.os, "hub", devAddr);
    const machines = r.devices.filter((d) => d.kind === "machine");
    const addrSel = addrs.length > 1 ? `<label class="addr-pick">使用这个接入地址<select id="dev-addr">${addrs.map((a) => `<option ${a === devAddr ? "selected" : ""}>${esc(a)}</option>`).join("")}</select></label>` : "";
    const keepOpen = document.activeElement?.id === "dev-addr" || document.activeElement?.closest?.("#add-hub");
    if (keepOpen) return;
    const typed = [...document.querySelectorAll("#add-hub input")].map((i) => i.value);
    const hasLocalAgents = Array.isArray(r.hub.agents) && r.hub.agents.length > 0;
    const hubRelay = !hasLocalAgents;
    const brainId = sup.router ? (sup.router.machine || "") : null;
    const activeCmd = pairOS === "win" ? installWinCmd : pairOS === "cli" ? nodeCmd : installCmd;
    const onlineNodes = machines.filter((d) => d.online).length + 1;
    const totalNodes = machines.length + 1;

    $("#devices-body").innerHTML = `
      <div class="panel-banner">
        <span class="pb-ico">${OS_GLYPHS.relay}</span>
        <div class="pb-body">
          <div class="pb-title">跨网络多机互联拓扑</div>
          <div class="pb-desc">云端 Hub 常驻接收手机与网页访问；你的 Mac、Windows 或 Linux 电脑通过 <code>collie node</code> 主动加密外连，无需公网 IP、内网穿透或配置 SSH。</div>
        </div>
        <span class="pb-pill">${onlineNodes}/${totalNodes} 台在线</span>
      </div>

      <div class="pair-grid">
        <div class="card pair-card">
          <div class="card-h"><span class="card-h-main"><svg viewBox="0 0 24 24"><rect x="7" y="2" width="10" height="20" rx="2.5"/><path d="M11 18h2"/></svg><span>连接手机或平板</span></span><span class="card-h-sub">${pb ? left(pb) + " 内有效" : ""}</span></div>
          <div class="qr-wrap">${pb ? `<img class="qr" alt="配对二维码" src="demo-qr.png?text=${encodeURIComponent(phoneURL)}">` : ""}</div>
          <p class="pair-hint">手机相机扫码即可直接登录控制台，随后可「添加到主屏幕」作为原生应用使用。</p>
          <div class="code"><span>${esc(phoneURL)}</span><button class="icon-btn" data-copy="${esc(phoneURL)}" title="复制链接"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div>
          ${addrSel}
        </div>

        <div class="card pair-card">
          <div class="card-h"><span class="card-h-main"><svg viewBox="0 0 24 24"><rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/></svg><span>接入一台新电脑</span></span><span class="card-h-sub">支持 macOS / Win / Linux</span></div>
          <p class="pair-hint">在目标电脑终端运行一键命令，自动安装并注册系统级常驻服务：</p>
          ${pm ? `<div class="os-tabs" id="pair-os-tabs">
                 <button type="button" data-os="unix" class="${pairOS === "unix" ? "on" : ""}">macOS / Linux</button>
                 <button type="button" data-os="win" class="${pairOS === "win" ? "on" : ""}">Windows PowerShell</button>
                 <button type="button" data-os="cli" class="${pairOS === "cli" ? "on" : ""}">已装 Collie</button>
               </div>
               <div class="code big"><span>${esc(activeCmd)}</span><button class="icon-btn" data-copy="${esc(activeCmd)}" title="复制命令"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div>
               <p class="pair-hint">一次性配对码在 <b>${left(pm)}</b> 内有效，绑定后断线或重启均自动免密重连。</p>`
             : `<div class="pair-perks">
                  <div><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg><span>支持 macOS、Windows 与 Linux 全平台原生接入</span></div>
                  <div><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg><span>节点主动外连 Hub，无需开放入站端口或配置 SSH</span></div>
                  <div><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg><span>系统级守护进程常驻，休眠唤醒或重启后自动重连</span></div>
                </div>
                <button class="btn primary block" id="new-node-code">生成一次性接入命令</button>`}
          <p class="pair-hint muted">只需目标电脑能访问 ${esc(devAddr)} 即可。</p>
        </div>
      </div>

      <div class="card"><div class="card-h"><span class="card-h-main">已接入的电脑与中枢</span><span class="card-h-sub">共 ${totalNodes} 台设备</span></div><ul class="rows">
        <li class="row dev-row">
          <span class="dev-ico">${osGlyph(r.hub.os, hubRelay)}<span class="dot online"></span></span>
          <div>
            <div class="meta"><b>${esc(r.hub.name)}</b><span class="tag">${hubRelay ? "Hub 中枢" : "Hub 服务"}</span>${hubRelay ? `<span class="tag relay">云端中继</span>` : ""}${brainId === "" ? `<span class="tag brain">Collie 大脑</span>` : ""}<span class="tag online-pill">在线</span>${r.hub.os ? `<span>${esc(r.hub.os)}</span>` : ""}${verTag(r.hub.version, r.latest, hubCmd)}</div>
            <div class="dev-sub"><span class="dev-path">${esc(tilde(r.hub.home))}</span>${hubRelay ? `<span class="muted" style="font-size:12px">负责消息路由与跨端同步</span>` : agentsTag(r.hub.agents)}</div>
            ${updateRow(r.hub.version, r.latest, hubCmd, "装 hub 时加过 --url 等参数的话照样带上", "", r.hub.name)}
          </div>
          <div class="dev-acts"><button class="btn ghost small" data-rename-dev="hub" data-name="${esc(r.hub.name)}">改名</button><span class="right">运行中</span></div></li>
        ${machines.map((d) => {
          const dCmd = installCmdFor(d.os, "node", devAddr);
          const reconnectCmd = pm ? installCmdFor(d.os, `node --hub ${devAddr} --code ${pm.code}`, devAddr) : "";
          return `<li class="row dev-row">
          <span class="dev-ico">${osGlyph(d.os)}<span class="dot ${d.online ? "online" : "offline"}"></span></span>
          <div>
            <div class="meta"><b>${esc(d.name)}</b>${brainId === d.id ? `<span class="tag brain">Collie 大脑</span>` : ""}${d.online ? `<span class="tag online-pill">在线</span>` : `<span class="tag">离线 · 上次 ${when(d.last_seen)}</span>`}<span>${esc(d.os || "")}</span>${verTag(d.version, r.latest, dCmd)}</div>
            <div class="dev-sub">${d.home ? `<span class="dev-path">${esc(tilde(d.home))}</span>` : ""}${d.online ? agentsTag(d.agents) : ""}</div>
            ${updateRow(d.version, r.latest, dCmd, "", d.id, d.name)}
            ${!d.online ? (pm ? `<div class="update-cmd"><p class="pair-hint muted">在「${esc(d.name)}」终端执行以下命令即可恢复上线并配置守护进程与开机自启（自动复用原设备，不重复创建）：</p><div class="code"><span>${esc(reconnectCmd)}</span><button class="icon-btn" data-copy="${esc(reconnectCmd)}" title="复制"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div></div>` : `<div class="update-cmd"><p class="pair-hint muted">这台电脑当前离线；若需恢复上线或修复后台守护进程：<button class="btn small" data-reconnect-dev="${esc(d.id)}" data-os-hint="${esc(d.os || "")}">生成重连命令</button></p></div>`) : ""}
          </div>
          <div class="dev-acts"><button class="btn ghost small" data-rename-dev="${esc(d.id)}" data-name="${esc(d.name)}">改名</button>${d.online ? `<button class="btn small" data-launch-on="${esc(d.id)}">+ 新建会话</button>` : ""}<button class="btn ghost small" data-del-dev="${esc(d.id)}" data-name="${esc(d.name)}">移除</button></div></li>`; }).join("")}
      </ul></div>

      <div class="card"><div class="card-h"><span class="card-h-main">联邦互联（其他 Hub）</span><span class="card-h-sub">可选</span></div>
        <p class="pair-hint">如果你在另一片独立网络还有一台 Collie Hub，粘贴它的配对链接即可在当前侧栏合并查看其全部会话。</p>
        <ul class="rows">${hubs.map((h) => { const on = remote.get(h.key)?.online; return `<li class="row dev-row">
          <span class="dot ${on ? "online" : "offline"}"></span>
          <div><div class="meta"><b>${esc(h.name)}</b><span>${on ? "在线" : "连不上"}</span></div><div class="text mono">${esc(h.url)}</div></div>
          <button class="btn ghost small" data-del-hub="${esc(h.key)}" data-name="${esc(h.name)}">移除</button></li>`; }).join("")}
        </ul>
        <form id="add-hub" class="hub-add">
          <input name="link" required autocomplete="off" placeholder="粘贴另一个 Hub「连接手机或平板」下方的配对链接">
          <input name="name" autocomplete="off" placeholder="显示名称（可选）">
          <button class="btn primary small" style="height:38px;padding:0 16px">添加</button>
        </form>
      </div>`;
    document.querySelectorAll("#add-hub input").forEach((i, n) => { i.value = typed[n] || ""; });
    enhanceSelects($("#devices-body"));
  }

  $("#devices-body").addEventListener("change", (e) => {
    if (e.target.id === "dev-addr") { devAddr = e.target.value; store.set("pairAddr", devAddr); e.target.blur(); loadDevices(); }
  });
  // Adding another hub: its phone link carries a one-time pairing code; trade
  // it for a token of its own (the cookie that link would set can't be used
  // from this page) and keep the token here, for every browser of this hub.
  $("#devices-body").addEventListener("submit", async (e) => {
    if (e.target.id !== "add-hub") return;
    e.preventDefault();
    const f = e.target, btn = f.querySelector("button");
    let u;
    try { u = new URL(f.link.value.trim()); } catch { toast("链接不对：要以 http:// 或 https:// 开头", "attn"); return; }
    const code = u.searchParams.get("pair");
    if (!code) { toast("链接里没有配对码（?pair=…），在那个 hub 的「设备」页复制「连接手机或平板」下面的链接", "attn"); return; }
    const url = (u.origin + u.pathname).replace(/\/+$/, "");
    if (url === location.origin) { toast("这就是当前这个 hub", "attn"); return; }
    if (location.protocol === "https:" && u.protocol === "http:") { toast("这个页面是 https，浏览器不让它连 http 的 hub", "attn"); return; }
    btn.disabled = true;
    try {
      let res;
      try {
        res = await fetch(url + "/api/pair", { method: "POST", headers: { "Content-Type": "application/json" }, credentials: "omit",
          body: JSON.stringify({ code, kind: "browser", name: "hub " + location.host, want_token: true }) });
      } catch { throw new Error("这个浏览器连不上 " + url + "（或者它还是旧版本，不允许跨站访问）"); }
      const d = await res.json().catch(() => ({}));
      if (!res.ok || !d.token) throw new Error(d.error || (res.ok ? "那个 hub 是旧版本，先升级到 v0.2.4" : res.statusText));
      const key = "h" + Math.random().toString(36).slice(2, 8);
      const name = f.name.value.trim().slice(0, 30) || u.hostname.split(".")[0];
      const next = [...hubs, { key, name, url, token: d.token }];
      hubs = (await api("/api/hubs", { body: { hubs: next } })).hubs;
      f.reset();
      toast(`已添加 ${name}`);
      await loadHubs();
      setTimeout(loadExternal, 1500);
      loadDevices();
    } catch (err) { toast(err.message, "attn"); }
    finally { btn.disabled = false; }
  });
  $("#devices-body").addEventListener("click", async (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    try {
      if (b.dataset.os) { pairOS = b.dataset.os; loadDevices(); }
      else if (b.dataset.launchOn !== undefined) { openLauncher(b.dataset.launchOn); }
      else if (b.dataset.copy) { await copy(b.dataset.copy); toast("已复制"); }
      else if (b.id === "new-node-code") { await newCode("machine"); loadDevices(); }
      else if (b.dataset.reconnectDev) {
        if (/^windows/i.test(b.dataset.osHint || "")) pairOS = "win";
        else if (b.dataset.osHint) pairOS = "unix";
        await newCode("machine");
        loadDevices();
      }
      else if (b.dataset.update !== undefined) {
        const id = b.dataset.update;
        if (!confirm(`更新「${b.dataset.name}」上的 Collie？它会下载新版并重启，大约十几秒连不上${id ? "" : "（这是 hub，页面会短暂断开）"}；里面的 agent 不受影响。`)) return;
        b.disabled = true; b.textContent = "更新中…";
        const r = await api("/api/update?" + new URLSearchParams(id ? { machine: id } : {}), { body: {} });
        toast(r.latest ? "已经是最新版" : `已更新到 ${r.version}，正在重启`);
        setTimeout(() => { loadDevices(); checkUpdates(); }, 12000);
      }
      else if (b.dataset.delHub) {
        if (!confirm(`不再显示「${b.dataset.name}」的会话？那个 hub 本身不受影响。`)) return;
        hubs = (await api("/api/hubs", { body: { hubs: hubs.filter((h) => h.key !== b.dataset.delHub) } })).hubs;
        await loadHubs(); loadExternal(); loadHistory(); loadDevices();
      }
      else if (b.dataset.renameDev) {
        const id = b.dataset.renameDev;
        openRenameDialog({
          title: "修改设备名称",
          label: "设备显示名称",
          hint: "修改后在侧边栏筛选、派活列表和会话归属中同步生效。",
          value: b.dataset.name || "",
          onSave: async (newName) => {
            await api(`/api/devices/${encodeURIComponent(id)}/rename`, { body: { name: newName } });
            try { await readSnapshot("state"); renderSide(); renderTarget(true); } catch {}
            loadDevices();
            toast(`已改名为「${newName}」`);
          },
        });
      }
      else if (b.dataset.delDev) {
        const delId = b.dataset.delDev;
        if (!confirm(`确定移除「${b.dataset.name}」？移除后该电脑关联的项目、会话记录和离线快照都会一并清理，需要重新配对才能再连入。`)) return;
        await api(`/api/devices/${encodeURIComponent(delId)}/delete`, { body: {} });
        if (sideMachine === delId) { sideMachine = null; store.set("sideFilter", null); }
        try {
          await readSnapshot("state");
          await Promise.all([loadExternal(), loadHistory()]);
          renderSide();
          renderTarget(true);
        } catch {}
        loadDevices();
        toast(`已移除「${b.dataset.name}」及其关联数据`);
      }
    } catch (err) { toast(err.message, "attn"); }
  });

  // Clipboard API needs a secure context; plain-http LAN addresses fall back.
  async function copy(text) {
    if (navigator.clipboard && isSecureContext) return navigator.clipboard.writeText(text);
    const t = document.createElement("textarea");
    t.value = text; t.style.position = "fixed"; t.style.opacity = "0";
    document.body.append(t); t.select(); document.execCommand("copy"); t.remove();
  }

  // ───────────────────────────── one agent: header
  function renderHead() {
    const v = find(current);
    if (!v) return;
    markSeen(v);
    $("#d-name").textContent = v.name === ROUTER ? "Collie" : v.is_agent ? title(v) : v.workspace_label || base(tilde(v.cwd));
    $("#d-name").title = v.is_agent && v.name && v.name !== ROUTER ? `会话代号：${v.name}` : "";
    $("#d-kind").textContent = v.is_agent ? (KIND_LABEL[v.kind] || v.kind) : "";
    const dMeta = getSessMeta(v.kind, v.machine, v.session, "p:" + v.pane_id);
    const byCollie = isSessionByCollie(workerLookup(), { kind: v.kind, machine: v.machine, session: v.session, name: v.name, fallbackKey: "p:" + v.pane_id, meta: dMeta });
    const dWorker = $("#d-worker");
    dWorker.className = "head-collie-wrap";
    dWorker.hidden = !byCollie;
    dWorker.innerHTML = byCollie ? collieMarkHTML() : "";
    const st = $("#d-status");
    st.className = "status " + v.status;
    st.innerHTML = `<span class="dot ${esc(v.status)}"></span>${esc(STATUS_LABEL[v.status] || v.status)}`;
    const busy = v.status === "working" || v.status === "starting";
    const ms = state.machines || [];
    const home = ms.find((m) => m.id === (v.machine || ""))?.home;
    const rawCwd = v.cwd || "";
    const cwd = home && rawCwd.length >= home.length && rawCwd.slice(0, home.length).toLowerCase() === home.toLowerCase() && (!rawCwd[home.length] || rawCwd[home.length] === "/" || rawCwd[home.length] === "\\")
      ? "~" + rawCwd.slice(home.length)
      : tilde(rawCwd);
    $("#d-cwd").textContent = (ms.length > 1 ? machineName(v.machine) + " · " : "") + cwd;
    renderWorkerModel(v);
    renderPaneChips(v);
    $("#input").placeholder = busy
      ? (v.kind === "codex" ? `正在执行，可直接输入补充指令向 ${KIND_LABEL[v.kind] || v.kind} 插话…` : `正在执行，可直接输入补充消息给 ${KIND_LABEL[v.kind] || v.kind || "Agent"}…`)
      : `给 ${KIND_LABEL[v.kind] || v.kind || "Agent"} 发消息…`;
    syncComposerBtn($("#composer"));
    if ($("#thread")?._redraw) $("#thread")._redraw();
  }

  let dChipSeq = 0, dSwitching = false;
  async function renderPaneChips(v) {
    const wrap = $("#d-chips"), mSel = $("#d-model-sel"), eSel = $("#d-effort-sel");
    if (!wrap || !mSel || !eSel) return;
    if (!v || !v.is_agent || v.name === ROUTER || hubOf(v.pane_id)) {
      wrap.hidden = true;
      return;
    }
    const seq = ++dChipSeq;
    const w = !v.run && isWorker(v.name) ? sup.workers.find((x) => x.name === v.name && !x.ended) : null;
    const run = v.run || w?.run || ["", ""];
    const kind = v.kind === "antigravity" ? "agy" : v.kind;
    const machine = v.machine || "";
    const busy = v.status === "working" || v.status === "starting" || dSwitching;
    const info = await modelsFor(kind, machine).catch(() => ({ models: [], efforts: [] }));
    if (seq !== dChipSeq || find(current)?.pane_id !== v.pane_id) return;
    const { model: curModel, effort: curEffort } = modelChoice(info, run[0], run[1]);
    mSel._modelInfo = info;
    const list = [...(info.models || [])];
    if (curModel && !list.some((m) => m.id === curModel)) list.unshift({ id: curModel });
    const short = (id) => id.split("/").pop();
    const defShort = info.default ? short(info.default) : "默认模型";
    let html = `<option value="" data-short="${esc(defShort)}" data-sub="${esc(info.default ? "现在是 " + info.default : "agent 自己的默认模型")}" ${!curModel ? "selected" : ""}>默认${info.default ? "（" + esc(short(info.default)) + "）" : ""}</option>`;
    html += list.map((m) => `<option value="${esc(m.id)}" data-short="${esc(m.label && m.label.length <= 24 ? m.label : short(m.id))}" data-sub="${esc(m.note || (m.label && m.label !== m.id ? m.id : ""))}" ${m.id === curModel ? "selected" : ""}>${esc(m.label || m.id)}</option>`).join("");
    if (mSel._html !== html) { mSel._html = html; mSel.innerHTML = html; }
    mSel.value = curModel;
    mSel.disabled = busy;
    mSel.title = busy ? "当前步骤执行完后可切换对话模型" : "切换这个会话使用的模型";
    const effs = effortsFor(info, curModel);
    const eff = effs.includes(curEffort) ? curEffort : "";
    const defE = effs.includes(info.default_effort) ? info.default_effort : "";
    let ehtml = `<option value="" data-short="思考 · ${esc(EFFORT_LABEL[defE] || defE || "默认")}" data-sub="使用默认思考强度" ${!eff ? "selected" : ""}>默认${defE ? "（" + esc(EFFORT_LABEL[defE] || defE) + "）" : ""}</option>`;
    ehtml += effs.map((ef) => `<option value="${esc(ef)}" data-short="思考 · ${esc(EFFORT_LABEL[ef] || ef)}" data-sub="${esc(ef)}" ${ef === eff ? "selected" : ""}>${esc(EFFORT_LABEL[ef] || ef)}</option>`).join("");
    if (eSel._html !== ehtml) { eSel._html = ehtml; eSel.innerHTML = ehtml; }
    eSel.value = eff;
    eSel.hidden = effs.length === 0;
    eSel.disabled = busy;
    eSel.title = busy ? "当前步骤执行完后可调整思考强度" : "切换这个会话的思考强度";
    wrap.hidden = false;
    enhance(mSel); enhance(eSel);
    syncPick(mSel); syncPick(eSel);
    mSel._pick?.classList.toggle("changed", !!curModel);
    eSel._pick?.classList.toggle("changed", !!eff);
  }

  async function applyPaneModelSwitch(newModel, newEffort) {
    const v = find(current);
    if (!v || !v.is_agent || dSwitching) return;
    const kind = v.kind === "antigravity" ? "agy" : v.kind;
    saveLastModel(kind, v.machine || "", newModel, newEffort);
    dSwitching = true;
    renderPaneChips(v);
    toast("正在切换模型并无缝续接会话…");
    try {
      const r = await api("/api/sessions/model", { body: {
        pane_id: v.pane_id,
        workspace_id: v.workspace_id,
        kind: v.kind,
        machine: v.machine || "",
        session: v.session || "",
        cwd: v.cwd || "",
        label: title(v),
        name: v.name || "",
        model: newModel,
        effort: newEffort,
      } });
      if (r.warning) toast(r.warning, "attn");
      else toast("模型与思考强度已更新");
      const oldMsgs = threadCache.get("p:" + v.pane_id);
      if (oldMsgs && r.pane_id) keepThread("p:" + r.pane_id, oldMsgs);
      try { await readSnapshot("state"); renderSide(); } catch {}
      if (r.pane_id && r.pane_id !== current) {
        location.hash = "#/p/" + encodeURIComponent(r.pane_id);
      } else {
        renderHead();
      }
    } catch (err) {
      toast(err.message, "attn");
    } finally {
      dSwitching = false;
      const curV = find(current);
      if (curV) renderPaneChips(curV);
    }
  }
  $("#d-model-sel")?.addEventListener("change", (ev) => {
    const choice = modelChoice(ev.target._modelInfo || {}, ev.target.value, $("#d-effort-sel")?.value || "");
    applyPaneModelSwitch(choice.model, choice.effort);
  });
  $("#d-effort-sel")?.addEventListener("change", (ev) => {
    applyPaneModelSwitch($("#d-model-sel")?.value || "", ev.target.value);
  });

  // What model an agent was started with, recorded when Collie (the launcher
  // or a spawn) started it. Agents started by hand elsewhere show nothing.
  async function renderWorkerModel(v) {
    const el = $("#d-model");
    const w = !v.run && isWorker(v.name) ? sup.workers.find((x) => x.name === v.name && !x.ended) : null;
    const run = v.run || w?.run;
    const kind = v.run ? v.kind : w?.kind === "antigravity" ? "agy" : w?.kind;
    const machine = v.run ? v.machine : w?.machine;
    const key = run ? [v.pane_id, kind, machine, ...run].join("|") : "";
    if (el._key === key) return;
    el._key = key;
    if (!key) { el.hidden = true; el.textContent = ""; return; }
    let [model, effort] = run;
    const own = !model;
    const info = hubOf(v.pane_id) ? {} : await modelsFor(kind, machine || "").catch(() => ({}));
    if (own) model = info.default || "";
    if (el._key !== key) return;
    // The model list's own name ("Gemini 4 Neon (XHigh)"), its bracket read
    // as the thinking level when the id carries one, as Antigravity's do.
    let name = (info.models || []).find((m) => m.id === model)?.label || model.split("/").pop();
    const b = name.match(/^(.*\S)\s*\(([^)]+)\)$/);
    if (b && EFFORT_LABEL[b[2].toLowerCase()]) { name = b[1]; effort ||= b[2].toLowerCase(); }
    const parts = [model ? name + (own ? "（默认）" : "") : "默认模型"];
    if (effort) parts.push("思考 " + (EFFORT_LABEL[effort] || effort));
    el.textContent = parts.join(" · ");
    el.title = `启动时用的模型：${model || "agent 自己的设置"}${effort ? "，思考强度 " + effort : ""}（之后在 agent 里换过的话这里不会变）`;
    el.hidden = false;
  }

  // ───────────────────────────── one agent: pure chat stream
  let stream = null;
  let paneStreamGen = 0;
  function openStream() {
    $("#viewer").dataset.mode = "chat";
    $("#detail").classList.add("chat-mode");
    openChat(current);
  }
  function closeStream() {
    paneStreamGen++;
    stream?.close();
    stream = null;
    const th = $("#thread");
    cancelScheduledThreadDraw(th);
    cancelScheduledThreadScroll(th);
  }

  function cancelScheduledThreadDraw(el) {
    if (!el) return;
    if (el._drawRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(el._drawRAF);
    }
    el._drawRAF = 0;
    el._drawQueued = false;
    el._drawFn = null;
  }
  function scheduleThreadDraw(el, fn) {
    if (!el || typeof fn !== "function") return;
    el._drawFn = fn;
    if (typeof requestAnimationFrame !== "function") {
      const run = el._drawFn;
      el._drawFn = null;
      run();
      return;
    }
    if (el._drawQueued) return;
    el._drawQueued = true;
    const id = requestAnimationFrame(() => {
      el._drawRAF = 0;
      el._drawQueued = false;
      const run = el._drawFn;
      el._drawFn = null;
      if (run) run();
    });
    if (el._drawQueued) el._drawRAF = id;
  }
  function cancelScheduledThreadScroll(el) {
    if (!el) return;
    if (el._scrollRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(el._scrollRAF);
    }
    el._scrollRAF = 0;
    el._scrollQueued = false;
  }
  function scheduleThreadScroll(el, was) {
    if (!el) return;
    if (!was) { syncAllJumpBtns(); return; }
    if (typeof requestAnimationFrame !== "function") {
      stick(el, true);
      return;
    }
    if (el._scrollQueued) return;
    el._scrollQueued = true;
    const id = requestAnimationFrame(() => {
      el._scrollRAF = 0;
      el._scrollQueued = false;
      stick(el, true);
    });
    if (el._scrollQueued) el._scrollRAF = id;
  }

  // ───────────────────────────── one agent: conversation
  let showRaw = false;
  function resetChat() {
    showWorkerContext({});
    const th = $("#thread");
    cancelThreadScrollPin(th);
    cancelScheduledThreadDraw(th);
    cancelScheduledThreadScroll(th);
    th.innerHTML = "";
    th.classList.remove("asking");
    $("#live").hidden = true;
    $("#live").innerHTML = "";
    $("#live")._html = "";
    th._threadKey = "";
    th._pendingReset = false;
    th._earlierIdentity = "";
    th._earlierGen = (th._earlierGen || 0) + 1;
    th._earlierGone = false;
    th._earlierFailed = false;
    th._loadingEarlier = false;
    th._sig = ""; th._msgs = null; th._pending = null; th._streaming = null; th._blocks = null; th._older = null; showRaw = false;
  }
  function markPendingChatReset(th) {
    if (!th) return;
    th._pendingReset = true;
    th._streaming = null;
    showWorkerContext({});
  }
  function openChat(id) {
    const gen = ++paneStreamGen;
    const es = openES(paneURL(id, "chat"));
    stream = es;
    const alive = () => gen === paneStreamGen && es === stream && id === current && view === "pane";
    const th = $("#thread");
    const key = "p:" + id;
    const keepExisting = th._threadKey === key && !!th._msgs && th.childElementCount > 0;
    th._threadKey = key;
    th._pendingReset = false;
    if (!keepExisting) th._streaming = null;
    es.addEventListener("reset", () => alive() && markPendingChatReset(th));
    resetEarlier(th, (c) => paneURL(id, "earlier") + "?before=" + c, key);
    th._redraw = () => alive() && drawThread(threadMsgs(th));
    if (!keepExisting && !th._msgs) primeThread(th, key);
    const showPane = (msgs) => { keepThread(key, msgs); drawThread(msgs); };
    es.addEventListener("patch", (e) => alive() && showPane(applyPatch(th, JSON.parse(e.data))));
    es.addEventListener("messages", (e) => {
      if (!alive()) return;
      th._pendingReset = false;
      th._msgs = null;
      th._older = null;
      drawThread(JSON.parse(e.data));
    });
    es.addEventListener("log", (e) => {
      if (!alive()) return;
      th._pendingReset = false;
      drawFallback(JSON.parse(e.data).text);
    });
    es.addEventListener("live", (e) => alive() && drawLive(JSON.parse(e.data)));
    es.addEventListener("gone", () => { if (alive()) { th._pendingReset = false; showWorkerContext({}); $("#gone").hidden = false; closeStream(); } });
    es.onerror = () => { if (alive()) showWorkerContext({}); };
  }
  // Threads on a .viewer.chatbg scroll the viewer around them.
  const scroller = (el) => el.closest(".viewer.chatbg") || el;
  const nearBottom = (el) => { const s = scroller(el); return s.scrollHeight - s.scrollTop - s.clientHeight < 80; };

  // Deterministic content-based anchor key (independent of array index so prepending
  // earlier history pages never invalidates keys).
  function hashAnchorStr(s) {
    let h = 2166136261 >>> 0;
    const str = String(s || "");
    const lim = Math.min(str.length, 240);
    for (let i = 0; i < lim; i++) {
      h ^= str.charCodeAt(i);
      h = Math.imul(h, 16777619) >>> 0;
    }
    return h.toString(36) + ":" + str.length;
  }
  function makeAnchorKey(kind, text, counts) {
    const base = kind + ":" + hashAnchorStr(text);
    const n = (counts.get(base) || 0) + 1;
    counts.set(base, n);
    return n === 1 ? base : base + "#" + n;
  }

  // Batched read/write visible-anchor preservation & bounded async reconciliation
  // for worker/external conversation scrollers. Yields immediately on any real user gesture.
  function ensureThreadScrollGuard(sc) {
    if (!sc || sc._threadGuardBound || typeof sc.addEventListener !== "function") return;
    sc._threadGuardBound = true;
    let lastST = sc.scrollTop || 0;
    const abortByUser = () => {
      sc._userGestureAt = Date.now();
      const el = sc._activePinEl;
      if (el) cancelThreadScrollPin(el);
    };
    for (const ev of ["wheel", "touchstart", "pointerdown"]) {
      sc.addEventListener(ev, abortByUser, { passive: true });
    }
    sc.addEventListener("scroll", () => {
      const curST = sc.scrollTop || 0;
      const moved = Math.abs(curST - lastST) > 1;
      const movedUp = curST < lastST - 1;
      lastST = curST;
      if (!moved || Date.now() <= (sc._progScrollUntil || 0)) return;
      const el = sc._activePinEl;
      if (!el?._scrollPin) return;
      if (el._scrollPin.mode === "bottom" && movedUp) {
        abortByUser();
      } else if (el._scrollPin.mode === "anchor") {
        // Distinguish real user scroll from native browser overflow-anchor shift.
        const resolved = resolveThreadAnchor(el, sc, el._scrollPin.anchors);
        if (resolved && typeof resolved.node.getBoundingClientRect === "function" && typeof sc.getBoundingClientRect === "function") {
          const curRelTop = resolved.node.getBoundingClientRect().top - sc.getBoundingClientRect().top;
          if (Math.abs(curRelTop - resolved.anchor.relTop) <= 4) return;
        }
        abortByUser();
      }
    }, { passive: true });
    sc.addEventListener("load", () => {
      const el = sc._activePinEl;
      if (el?._scrollPin) reconcileThreadScrollPin(el);
    }, { capture: true, passive: true });
  }
  function cancelThreadScrollPin(el) {
    const pin = el?._scrollPin;
    if (!pin) return;
    if (pin.raf && typeof cancelAnimationFrame === "function") cancelAnimationFrame(pin.raf);
    for (const t of (pin.timers || [])) clearTimeout(t);
    if (pin.sc && pin.sc._activePinEl === el) pin.sc._activePinEl = null;
    el._scrollPin = null;
  }
  function captureThreadAnchor(el, sc) {
    if (!el || !sc) return null;
    const prevST = sc.scrollTop || 0;
    const prevSH = sc.scrollHeight || 0;
    const anchors = [];
    if (typeof el.querySelectorAll === "function" && typeof sc.getBoundingClientRect === "function") {
      const sr = sc.getBoundingClientRect();
      const nodes = el.querySelectorAll("[data-anchor-key]");
      for (const n of nodes) {
        const key = n.dataset?.anchorKey;
        if (!key || typeof n.getBoundingClientRect !== "function") continue;
        const nr = n.getBoundingClientRect();
        if (nr.bottom < sr.top - 4) continue;
        anchors.push({ key, relTop: nr.top - sr.top });
        if (anchors.length >= 3) break;
      }
    }
    return { prevST, prevSH, anchors };
  }
  function resolveThreadAnchor(el, sc, anchors) {
    if (!el || !sc || !anchors?.length || typeof el.querySelector !== "function") return null;
    for (const anchor of anchors) {
      const node = el.querySelector(`[data-anchor-key="${CSS.escape(anchor.key)}"]`);
      if (node) return { node, anchor };
    }
    return null;
  }
  function applyThreadAnchor(el, sc, snap) {
    if (!el || !sc || !snap) return false;
    let targetST = null;
    const resolved = resolveThreadAnchor(el, sc, snap.anchors);
    if (resolved && typeof resolved.node.getBoundingClientRect === "function" && typeof sc.getBoundingClientRect === "function") {
      const curRelTop = resolved.node.getBoundingClientRect().top - sc.getBoundingClientRect().top;
      const delta = curRelTop - resolved.anchor.relTop;
      targetST = Math.abs(delta) > 0.5 ? Math.max(0, (sc.scrollTop || 0) + delta) : (sc.scrollTop || 0);
    } else {
      const dSH = (sc.scrollHeight || 0) - snap.prevSH;
      if (Math.abs(dSH) > 0.5) targetST = Math.max(0, snap.prevST + dSH);
    }
    if (targetST !== null && Math.abs(targetST - (sc.scrollTop || 0)) > 0.5) {
      const prevOA = sc.style ? sc.style.overflowAnchor : "";
      if (sc.style) sc.style.overflowAnchor = "none";
      sc._progScrollUntil = Math.max(sc._progScrollUntil || 0, Date.now() + 140);
      sc.scrollTop = targetST;
      if (sc.style) sc.style.overflowAnchor = prevOA;
      return true;
    }
    return false;
  }
  function reconcileThreadScrollPin(el) {
    const pin = el?._scrollPin;
    if (!pin) return false;
    const sc = pin.sc;
    if (!sc || el.isConnected === false || sc.isConnected === false) {
      cancelThreadScrollPin(el);
      return false;
    }
    if (sc._userGestureAt && sc._userGestureAt > pin.armedAt) {
      cancelThreadScrollPin(el);
      return false;
    }
    if (pin.mode === "anchor") {
      applyThreadAnchor(el, sc, pin);
      pin.prevST = sc.scrollTop || 0;
      pin.prevSH = sc.scrollHeight || 0;
      return true;
    }
    if (pin.mode === "bottom") {
      sc._progScrollUntil = Math.max(sc._progScrollUntil || 0, Date.now() + 140);
      sc.scrollTop = sc.scrollHeight;
      syncAllJumpBtns();
      return true;
    }
    return false;
  }
  function armThreadAnchorReconcile(el, sc, snap) {
    if (!el || !sc || !snap) return;
    cancelThreadScrollPin(el);
    ensureThreadScrollGuard(sc);
    const pin = {
      mode: "anchor",
      sc,
      anchors: snap.anchors || [],
      prevST: sc.scrollTop || 0,
      prevSH: sc.scrollHeight || 0,
      armedAt: Date.now(),
      raf: 0,
      timers: [],
    };
    el._scrollPin = pin;
    sc._activePinEl = el;
    const step = () => {
      if (el._scrollPin !== pin) return;
      reconcileThreadScrollPin(el);
    };
    if (typeof requestAnimationFrame === "function") {
      pin.raf = requestAnimationFrame(() => {
        if (el._scrollPin !== pin) return;
        step();
        pin.raf = requestAnimationFrame(() => { pin.raf = 0; step(); });
      });
    }
    for (const ms of [120, 280]) {
      pin.timers.push(setTimeout(step, ms));
    }
    pin.timers.push(setTimeout(() => { if (el._scrollPin === pin) cancelThreadScrollPin(el); }, 420));
  }

  const stick = (el, was) => {
    const s = scroller(el);
    const curKey = routeKeyFor(view, view === "ext" ? extCur : current);
    if (pendingScrollRestore && pendingScrollRestore.key === curKey && pendingScrollRestore.until > Date.now()) {
      cancelThreadScrollPin(el);
      s._progScrollUntil = Math.max(s._progScrollUntil || 0, Date.now() + 140);
      s.scrollTop = pendingScrollRestore.top;
      pendingScrollRestore = null;
      syncAllJumpBtns();
      return;
    }
    if (!was) { syncAllJumpBtns(); return; }
    cancelThreadScrollPin(el);
    ensureThreadScrollGuard(s);
    const pin = { mode: "bottom", sc: s, armedAt: Date.now(), raf: 0, timers: [] };
    el._scrollPin = pin;
    s._activePinEl = el;
    s._progScrollUntil = Math.max(s._progScrollUntil || 0, Date.now() + 140);
    s.scrollTop = s.scrollHeight;
    if (typeof requestAnimationFrame === "function") {
      pin.raf = requestAnimationFrame(() => {
        pin.raf = 0;
        if (el._scrollPin !== pin) return;
        reconcileThreadScrollPin(el);
        cancelThreadScrollPin(el);
      });
    } else {
      cancelThreadScrollPin(el);
    }
  };

  // Scroll-to-bottom buttons & scroll tracking across all conversation scrollers.
  const bindJumpScroller = (sc, btn) => {
    if (!sc || !btn) return;
    sc.addEventListener("scroll", () => {
      syncJumpBtn(sc, btn);
      saveCurrentScroll();
    }, { passive: true });
    btn.addEventListener("click", () => {
      pendingScrollRestore = null;
      if (btn.id === "super-jump" && typeof isSuperDetached === "function" && isSuperDetached()) {
        returnToLiveTail({ scrollBottom: true });
        return;
      }
      sc.scrollTo({ top: sc.scrollHeight, behavior: "smooth" });
      setTimeout(() => syncJumpBtn(sc, btn), 260);
    });
  };
  bindJumpScroller($("#super-thread")?.parentElement, $("#super-jump"));
  bindJumpScroller($("#x-thread")?.parentElement, $("#x-jump"));
  bindJumpScroller($("#thread"), $("#d-jump"));

  // A stream sends {base, from, msgs}: the first (and every reconnect) has
  // from === base and carries the whole view; later ones replace the
  // messages from position `from` on, and `base` moves when old ones fall off.
  function applyPatch(el, p) {
    const resetPending = !!el._pendingReset;
    if (resetPending) el._pendingReset = false;
    let list = el._msgs, base = el._base;
    if (!list || resetPending || p.from === p.base || p.from < base || p.from > base + list.length) {
      // On full-view reconnect of the same transcript, preserve already-loaded _older
      // pages when the new window continues or overlaps the previous live window.
      const prevFirst = list?.[0];
      const nextMsgs = p.msgs || [];
      const sameTranscript = !!(el._older?.length && prevFirst && nextMsgs.some((m) => m.kind === prevFirst.kind && m.text === prevFirst.text));
      list = []; base = p.from;
      if (!sameTranscript) el._older = null;
    }
    list = list.slice(0, p.from - base).concat(p.msgs);
    if (p.base > base) {
      if (el._older) el._older = el._older.concat(list.slice(0, p.base - base));
      list = list.slice(p.base - base); base = p.base;
    }
    el._msgs = list; el._base = base; el._liveEarlier = p.earlier || 0;
    reconcilePendingThreadMsgs(el);
    return threadMsgs(el);
  }
  const normMsgText = (t) => String(t || "").trim().replace(/\r\n/g, "\n");
  function reconcilePendingThreadMsgs(el) {
    if (!el._pending?.length) return;
    const now = Date.now();
    const seenUser = new Set((el._msgs || []).filter((m) => m.kind === "user").map((m) => normMsgText(m.text)));
    el._pending = el._pending.filter((p) => !seenUser.has(normMsgText(p.text)) && now - p.at < 45000);
  }
  function addPendingThreadMsg(el, text) {
    if (!el || !String(text || "").trim()) return;
    el._pending = [...(el._pending || []), { kind: "user", text, pending: true, at: Date.now() }];
    el._redraw ? el._redraw() : drawThread(threadMsgs(el), el);
  }
  function removePendingThreadMsg(el, text) {
    if (!el || !el._pending?.length) return;
    const want = normMsgText(text);
    const idx = el._pending.findIndex((p) => normMsgText(p.text) === want);
    if (idx >= 0) el._pending.splice(idx, 1);
    el._redraw ? el._redraw() : drawThread(threadMsgs(el), el);
  }
  // A thread's messages: the older ones loaded on request, then the live view, plus optimistic pending sends and live streaming bubble.
  const compactMsgText = (s) => String(s || "")
    .replace(/^```[A-Za-z0-9_+-]*\s*$/gm, "")
    .replace(/\[([^\]\n]+)\]\((?:<[^>\n]+>|[^)\s]+)\)/g, "$1")
    .replace(/[\s…*`|｜━─_\[\]<>]+/g, "");
  const threadMsgs = (el) => {
    reconcilePendingThreadMsgs(el);
    const base = (el._older || []).concat(el._msgs || []).concat(el._pending || []);
    const s = el._streaming;
    if (s && s.text && String(s.text).trim()) {
      const want = compactMsgText(s.text);
      let dup = false;
      for (let k = base.length - 1; k >= 0; k--) {
        if (base[k].kind === "user") break;
        if (base[k].kind === "assistant") {
          const got = compactMsgText(base[k].text);
          if (got && want && (got === want || got.startsWith(want) || got.endsWith(want))) {
            dup = true;
            break;
          }
        }
      }
      if (!dup) {
        return base.concat([{ kind: "assistant", text: s.text, phase: s.phase || "final_answer", streaming: true }]);
      }
    }
    return base;
  };
  const earlierCursor = (el) => (el._older ? el._olderEarlier : el._liveEarlier) || 0;
  function resetEarlier(el, url, identity = "") {
    const nextIdentity = identity || "";
    const makeLoadMore = () => url && (() => {
      if (el._earlierGone) return;
      el._earlierFailed = false;
      if (earlierCursor(el) > 0) return loadEarlier(el);
    });
    if (nextIdentity && el._earlierIdentity === nextIdentity && el._earlierURL) {
      el._earlierURL = url;
      el._loadMore = makeLoadMore();
      return;
    }
    el._earlierIdentity = nextIdentity;
    el._earlierGen = (el._earlierGen || 0) + 1;
    el._earlierGone = false;
    el._earlierFailed = false;
    el._loadingEarlier = false;
    el._older = null; el._olderEarlier = 0; el._liveEarlier = 0; el._earlierURL = url;
    el._loadMore = makeLoadMore();
  }

  // Scrolled to the top of a conversation: fetch the page before the oldest
  // message shown, keeping the reader's place via visible-message anchoring.
  async function loadEarlier(el) {
    if (el._loadingEarlier || el._earlierGone || !el._earlierURL) return;
    const cursor = earlierCursor(el);
    if (!cursor) return;
    const reqGen = el._earlierGen || 0;
    const reqIdentity = el._earlierIdentity || "";
    const isStale = () => reqGen !== (el._earlierGen || 0) || (el._earlierIdentity || "") !== reqIdentity || !el._earlierURL;
    const s = scroller(el);
    const preBusySnap = captureThreadAnchor(el, s);
    el._loadingEarlier = true;
    el._redraw?.();
    if (preBusySnap) applyThreadAnchor(el, s, preBusySnap);
    try {
      const r = await api(el._earlierURL(cursor));
      if (isStale()) return;
      if (earlierCursor(el) === cursor) {
        el._older = (r.messages || []).concat(el._older || []);
        el._olderEarlier = r.earlier || 0;
      }
    } catch (err) {
      if (isStale()) return;
      if (err?.status === 404 && err?.code === "pane_agent_gone") {
        el._earlierGone = true;
        el._earlierFailed = true;
      } else {
        el._earlierFailed = true; // scrolling up tries again; nothing loops on its own
        toast(err.message, "attn");
      }
    }
    if (isStale()) return;
    const snap = captureThreadAnchor(el, s);
    el._loadingEarlier = false;
    el._restoringEarlier = true;
    try { el._redraw?.(); } finally { el._restoringEarlier = false; }
    if (snap) {
      applyThreadAnchor(el, s, snap);
      armThreadAnchorReconcile(el, s, snap);
    }
  }
  // Any conversation scrolled to its top brings in the page before: each
  // thread says how (_loadMore), this one listener notices.
  document.addEventListener("scroll", (ev) => {
    const s = ev.target;
    if (!(s instanceof Element) || s.scrollTop >= 40 || s.scrollHeight <= s.clientHeight + 100) return;
    const el = s._loadMore ? s : [...s.querySelectorAll(".thread")].find((t) => t._loadMore && (t.parentElement === s || scroller(t) === s));
    el?._loadMore();
  }, { capture: true, passive: true });

  // Opening a thread: what was on screen last time shows at once and the live
  // stream updates it; a thread never opened shows a skeleton of a
  // conversation, so nothing jumps when the messages land.
  const threadCache = new Map();
  const SKELETON = `<div class="thread-skel" aria-label="读取中">${["user", "a", "a short", "tools", "user short", "a", "a short"].map((c) => `<div class="sk ${c}"></div>`).join("")}</div>`;
  function primeThread(el, key) {
    el._sig = ""; el._blocks = null; el._fresh = true;
    const got = key && threadCache.get(key);
    if (got) { drawThread(got, el); el._fresh = true; } else el.innerHTML = SKELETON;
  }
  function keepThread(key, msgs) {
    if (!key || !msgs || !msgs.length) return;
    threadCache.delete(key);
    threadCache.set(key, msgs.slice(-120));
    while (threadCache.size > 20) threadCache.delete(threadCache.keys().next().value);
  }

  document.addEventListener("click", async (ev) => {
    const b = ev.target.closest("[data-act=ask-reveal]");
    if (!b || !extCur) return;
    b.disabled = true;
    try { await api(`/api/external/${encodeURIComponent(extCur)}/reveal`, { body: {} }); toast("已在电脑上的 Claude 桌面版打开这个会话"); }
    catch (err) { toast(err.message, "attn"); }
    finally { b.disabled = false; }
  });
  // An end-of-turn button answers by sending its label from this view's composer.
  document.addEventListener("click", (ev) => {
    const b = ev.target.closest("[data-act=ask-reply]");
    if (!b) return;
    const form = b.closest("section.view")?.querySelector("form.composer:not([hidden])");
    const input = form?.querySelector("textarea");
    if (!form || !input) { toast("这里没法发消息，去电脑上回答", "attn"); return; }
    input.value = b.dataset.text;
    grow(input);
    syncComposerBtn(form);
    if (form._submit) form._submit(); else form.requestSubmit();
  });
  function isThreadActivelyWorking(el) {
    if (el.id === "thread") {
      const v = find(current);
      if (v && (v.status === "working" || v.status === "starting")) return true;
      return lastLive?.status === "working";
    }
    if (el.id === "x-thread" && extCur && !extCur.startsWith("h:")) {
      const e = ext.find((x) => x.id === extCur);
      return !!(e && e.live && e.status === "working");
    }
    return false;
  }

  function renderToolRunHTML(run, start, open, endedHistory = false) {
    const row = (t, k) => {
      const noOutputEnded = endedHistory && !t.error && !t.output;
      const cls = t.error ? "err" : (t.output || noOutputEnded ? "" : "pending");
      return `<details class="tool ${cls}" data-i="${k}" ${open.has(String(k)) ? "open" : ""}>`
        + `<summary><span class="tname">${esc(t.name)}</span><span class="targ">${esc(t.input)}</span>${noOutputEnded ? `<span class="tstate" style="flex:none;font-size:11.5px;white-space:nowrap">已结束（无输出记录）</span>` : ""}</summary>`
        + (t.output ? `<pre data-tool-output="${esc(t.output)}"></pre>` : "") + `</details>`;
    };
    if (run.length <= 3 || !prefs.fold()) {
      return `<div class="tools">${run.map((t, k) => row(t, start + k)).join("")}</div>`;
    }
    const key = "run" + start;
    const names = [...new Set(run.map((t) => t.name))].slice(0, 4).join("、");
    const errs = run.filter((t) => t.error).length;
    return `<div class="tools"><details class="toolrun" data-i="${key}" ${open.has(key) ? "open" : ""}>`
      + `<summary><span class="n">${run.length} 个步骤</span><span class="targ">${esc(names)}${errs ? ` · <b class="errs">${errs} 个出错</b>` : ""}</span></summary>`
      + `<div class="toolrun-body">${run.slice(0, -1).map((t, k) => row(t, start + k)).join("")}</div>`
      + `</details>${row(run[run.length - 1], start + run.length - 1)}</div>`;
  }

  function renderProcessItemsHTML(procItems, open, endedHistory = false) {
    let out = "", p = 0;
    while (p < procItems.length) {
      if (procItems[p].m.kind === "tool") {
        const s = p;
        const run = [];
        while (p < procItems.length && procItems[p].m.kind === "tool") {
          run.push(procItems[p].m);
          p++;
        }
        out += renderToolRunHTML(run, procItems[s].idx, open, endedHistory);
      } else {
        const pm = procItems[p].m;
        const rCls = (pm.phase === "reasoning" ? " reasoning" : "") + (pm.streaming ? " streaming" : "");
        const pmRendered = md(pm.text, pm.streaming);
        out += `<div class="msg-note${rCls}">${pmRendered}${imagesIn(pm.text)}${artifactsIn(pm.text, pmRendered)}</div>`;
        p++;
      }
    }
    return out;
  }

  function drawThread(msgs, el = $("#thread"), empty = "还没有对话。发一条消息开始吧。") {
    cancelScheduledThreadDraw(el);
    cancelScheduledThreadScroll(el);
    // Just opened: start at the latest message; never stick to bottom during loadEarlier().
    const was = !el._loadingEarlier && !el._restoringEarlier && (el._fresh || nearBottom(el) || !el.childElementCount);
    if (msgs.length) el._fresh = false;
    const open = new Set($$("details.tool[open], details.toolrun[open], details.turn-proc[open]", el).map((d) => d.dataset.i));
    if (!msgs.length) { el.innerHTML = `<div class="thread-empty">${empty}</div>`; el._sig = ""; el._blocks = null; return; }
    const threadWorking = isThreadActivelyWorking(el);
    const convKey = el?._threadKey || el?._earlierIdentity || (el?.id === "x-thread" ? extCur : "") || "";
    const endedHistory = typeof convKey === "string" && convKey.startsWith("h:");
    const blocks = [];
    const anchorCounts = new Map();
    let html = "", i = 0;
    const cut = () => { if (html) { blocks.push(html); html = ""; } };

    const emitAsk = (m, idx) => {
      const ak = makeAnchorKey("ask", (m.name || "") + "|" + (m.text || m.input || ""), anchorCounts);
      if (m.name === "recap") {
        html += `<div class="recap-note" data-anchor-key="${esc(ak)}">${esc(m.input)}</div>`;
        cut();
        return;
      }
      const later = msgs.slice(idx + 1).some((x) => x.kind === "user");
      const replyable = m.name === "wrap_up" || m.name === "request_user_input_async";
      const isOpen = replyable ? !later && !m.output : !m.output && !later;
      const form = el.closest("section.view")?.querySelector("form.composer:not([hidden])");
      const canReplyHere = replyable && !/\n2\.\s/.test(m.text || "") && (!form || !form.querySelector("textarea")?.disabled);
      const opts = (m.options || []).map((o) => canReplyHere && isOpen
        ? `<button type="button" class="btn small" data-act="ask-reply" data-text="${esc(o)}">${esc(o)}</button>`
        : `<span class="opt">${esc(o)}</span>`).join("");
      const whereHint = isOpen && !canReplyHere
        ? (el.id === "x-thread" && /^cd-/.test(extCur || "")
          ? `<div class="where"><button type="button" class="btn small" data-act="ask-reveal">去 Claude 桌面版回答</button><span>这个对话框只能在电脑上答</span></div>`
          : m.name === "request_user_input_async"
            ? `<div class="where">${form && !form.querySelector("textarea")?.disabled ? "在下方输入框直接回复即可继续" : "可在电脑端 Codex 直接回答，或等当前后台步骤停下后在此回复"}</div>`
            : el.id === "thread" ? "" : `<div class="where">在电脑上的会话里回答</div>`)
        : "";
      html += `<div class="ask-card ${isOpen ? "open" : ""}" data-anchor-key="${esc(ak)}">`
        + (m.input ? `<div class="recap">${esc(m.input)}</div>` : "")
        + `<div class="q"><span class="dot ${isOpen ? "blocked" : "unknown"}"></span>${esc(m.text)}</div>`
        + (opts ? `<div class="opts">${opts}</div>` : "")
        + (m.output ? `<div class="answer">${esc(m.output)}</div>` : whereHint)
        + `</div>`;
      cut();
    };

    const flushProcessGroup = (procItems, startIdx, isLiveGroup) => {
      if (!procItems.length) return;
      const procSig = procItems.map((x) => `${x.m.kind}:${x.m.name || ""}:${String(x.m.input || x.m.text || "").slice(0, 40)}`).join("|");
      const ak = makeAnchorKey("proc", procSig, anchorCounts);
      if (isLiveGroup || !prefs.fold()) {
        html += `<div class="turn-live-proc" data-anchor-key="${esc(ak)}">${renderProcessItemsHTML(procItems, open, endedHistory)}</div>`;
        cut();
        return;
      }
      const key = "proc" + startIdx;
      const toolList = procItems.filter((x) => x.m.kind === "tool").map((x) => x.m);
      const noteCount = procItems.length - toolList.length;
      const errs = toolList.filter((t) => t.error).length;
      const metaParts = [];
      if (noteCount) metaParts.push(`${noteCount} 段思路`);
      if (toolList.length) metaParts.push(`${toolList.length} 次调用`);
      const subSummary = metaParts.join(" · ");
      html += `<details class="turn-proc" data-i="${key}" data-anchor-key="${esc(ak)}" ${open.has(key) ? "open" : ""}>`
        + `<summary><svg class="tp-chev" viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg><span class="tp-title">过程</span>`
        + (subSummary ? `<span class="tp-sub">${esc(subSummary)}${errs ? ` · <b class="errs">${errs} 个出错</b>` : ""}</span>` : "")
        + `</summary><div class="turn-proc-body">${renderProcessItemsHTML(procItems, open, endedHistory)}</div></details>`;
      cut();
    };

    while (i < msgs.length) {
      if (msgs[i].kind === "user") {
        const m = msgs[i];
        const ak = makeAnchorKey("u", m.text, anchorCounts);
        const uKey = `t:${ak}`;
        html += `<div class="msg user${m.pending ? " pending" : ""}" data-anchor-key="${esc(ak)}">${userText(m.text, uKey)}</div>`;
        cut();
        i++;
        continue;
      }
      // One agent turn segment (all consecutive non-user items up to the next user message).
      const segStart = i;
      let segEnd = i;
      while (segEnd < msgs.length && msgs[segEnd].kind !== "user") segEnd++;
      const isLastSeg = segEnd === msgs.length;
      const segHasFinal = msgs.slice(segStart, segEnd).some((x) => x.kind === "assistant" && x.phase === "final_answer" && !x.streaming);
      const segWorking = isLastSeg && threadWorking && !segHasFinal;

      // Determine the final conclusion message of this turn (if any):
      // 1) Explicit Codex `phase === "final_answer"`
      // 2) For Claude/Agy (no phase field): once the turn is settled (!segWorking),
      //    the last non-process assistant message is the conclusion, while any earlier
      //    assistant narration before tool calls folds into the reasoning/execution drawer.
      let finalIdx = -1;
      for (let k = segEnd - 1; k >= segStart; k--) {
        if (msgs[k].kind === "assistant" && msgs[k].phase === "final_answer" && !msgs[k].streaming) {
          finalIdx = k;
          break;
        }
      }
      if (finalIdx < 0 && !segWorking) {
        for (let k = segEnd - 1; k >= segStart; k--) {
          const mk = msgs[k];
          if (mk.kind === "assistant" && mk.phase !== "commentary" && mk.phase !== "reasoning") {
            finalIdx = k;
            break;
          }
        }
      }

      let procBuf = [];
      let procStart = segStart;
      for (let k = segStart; k < segEnd; k++) {
        const mk = msgs[k];
        if (mk.kind === "ask") {
          flushProcessGroup(procBuf, procStart, segWorking);
          procBuf = [];
          emitAsk(mk, k);
          continue;
        }
        // Keep any actively streaming non-reasoning bubble AND any non-commentary assistant
        // message that has no subsequent tool/reasoning/commentary step after it in the main thread!
        const hasStepAfter = (idx) => {
          for (let j = idx + 1; j < segEnd; j++) {
            const mj = msgs[j];
            if (mj.kind === "tool" || mj.phase === "commentary" || mj.phase === "reasoning") return true;
          }
          return false;
        };
        const isFinal = k === finalIdx || (mk.kind === "assistant" && (
          (mk.phase === "final_answer" && !mk.streaming)
          || (mk.streaming && mk.phase !== "reasoning")
          || (!segWorking && mk.phase !== "commentary" && mk.phase !== "reasoning" && !hasStepAfter(k))
        ));
        const isProc = !isFinal && (
          mk.kind === "tool"
          || mk.phase === "commentary"
          || mk.phase === "reasoning"
          || (mk.kind === "assistant" && (segWorking || (finalIdx > k && hasStepAfter(k))))
        );
        if (isProc) {
          if (!procBuf.length) procStart = k;
          procBuf.push({ m: mk, idx: k });
          continue;
        }
        flushProcessGroup(procBuf, procStart, segWorking);
        procBuf = [];
        const rendered = md(mk.text, mk.streaming);
        const extraImgs = imagesIn(mk.text);
        const extraArts = mk.streaming ? "" : artifactsIn(mk.text, rendered);
        const ak = makeAnchorKey("a", mk.text, anchorCounts);
        html += `<div class="msg assistant${mk.streaming ? " streaming" : ""}" data-anchor-key="${esc(ak)}">${rendered}${extraImgs}${extraArts}</div>`;
        cut();
      }
      flushProcessGroup(procBuf, procStart, segWorking);
      i = segEnd;
    }
    if (el._loadingEarlier) blocks.unshift(`<div class="earlier-row">加载中…</div>`);
    const old = el._blocks;
    if (old && blocks.length === old.length && blocks.every((b, i) => b === old[i])) return;
    const sc = scroller(el);
    // Batched read phase BEFORE DOM write when scrolled up reading history.
    const preAnchor = (!was && !el._loadingEarlier && !el._restoringEarlier) ? captureThreadAnchor(el, sc) : null;
    if (old && el.children.length === old.length && el.lastElementChild === el._last && typeof Node !== "undefined" && el instanceof Node) {
      const pool = new Map();
      for (let k = 0; k < old.length; k++) {
        if (!pool.has(old[k])) pool.set(old[k], []);
        pool.get(old[k]).push(el.children[k]);
      }
      const nodes = blocks.map(b => pool.get(b)?.shift());
      for (const stale of pool.values()) for (const n of stale) n.remove();
      blocks.forEach((b, k) => {
        const cur = el.children[k];
        if (nodes[k]) {
          if (cur !== nodes[k]) el.insertBefore(nodes[k], cur || null);
        } else if (cur) cur.insertAdjacentHTML("beforebegin", b);
        else el.insertAdjacentHTML("beforeend", b);
      });
    } else {
      el.innerHTML = blocks.join("");
    }
    el._blocks = blocks; el._last = el.lastElementChild;
    if (was) {
      stick(el, true);
    } else {
      if (preAnchor) applyThreadAnchor(el, sc, preAnchor);
      if (el._scrollPin?.mode === "anchor") reconcileThreadScrollPin(el);
      syncAllJumpBtns();
    }
    // Too short to scroll, with more before it: there is no top to scroll
    // to, so bring the earlier page in now.
    if (el._earlierURL && !el._loadingEarlier && !el._earlierFailed && !el._earlierGone && earlierCursor(el) > 0) {
      const s = scroller(el);
      const gen = el._earlierGen || 0;
      if (s.scrollHeight <= s.clientHeight + 100) setTimeout(() => { if ((el._earlierGen || 0) === gen) loadEarlier(el); });
    }
  }

  function cleanFallbackLog(s) {
    return String(s || "")
      .replace(/\x1b\[[0-9;?]*[ -/]*[@-~]/g, "")
      .replace(/\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, "")
      .replace(/\r/g, "")
      .trim();
  }

  function drawFallback(text) {
    const el = $("#thread");
    const was = nearBottom(el) || !el.childElementCount;
    const v = find(current);
    const cleaned = cleanFallbackLog(text);
    const locked = /This conversation is open in another app/i.test(cleaned);
    const note = locked
      ? "这个对话当前也在电脑上的桌面端窗口里打开着；你直接在这里发消息即可无缝续聊"
      : v && v.is_agent ? `${esc(KIND_LABEL[v.kind] || v.kind)} 还没有生成结构化记录，以下为最近会话输出` : "会话输出";
    const body = locked ? cleaned.replace(/\n*■ This conversation is read-only[\s\S]*$/i, "").trim() : cleaned;
    el.innerHTML = `<div class="fallback-note">${note}</div>${body ? `<pre class="termcard">${esc(body)}</pre>` : ""}`;
    stick(el, was);
  }

  let lastLive = null;
  function showWorkerContext(live) {
    const el = $("#d-context"), u = live.context;
    const measured = u?.window > 0 && u.used > 0;
    const ratio = measured ? `上下文 ${Math.min(100, Math.floor(100 * u.used / u.window))}%` : "";
    el.textContent = [ratio, live.compacting && "正在压缩上下文"].filter(Boolean).join(" · ");
    el.title = measured ? `${u.used.toLocaleString()} / ${u.window.toLocaleString()} tokens` : "";
    el.hidden = !el.textContent;
  }
  function drawLive(l) {
    showWorkerContext(l);
    const prevLiveSt = lastLive?.status;
    const prevStream = (lastLive?.stream_phase || "") + "|" + (lastLive?.streaming || "");
    lastLive = l;
    const th = $("#thread");
    const nextText = l.status === "working" && l.streaming ? l.streaming : "";
    const nextPhase = l.stream_phase || "final_answer";
    const nextStream = nextText ? (nextPhase + "|" + nextText) : "";
    if (th) {
      th._streaming = nextText ? { text: nextText, phase: nextPhase } : null;
    }
    const needRedraw = prevLiveSt !== l.status || prevStream !== nextStream;
    if (prevLiveSt !== l.status) syncComposerBtn($("#composer"));
    $("#thread").classList.toggle("asking", l.status === "blocked" && !!l.approval);
    const box = $("#live");
    const was = nearBottom(th);
    let html = "";
    if (l.status === "working" && (l.tail || (!nextText && l.meta))) {
      html = `<div class="live-working"><span class="dot working"></span><pre>${esc(l.tail || "正在生成回复…")}</pre>${l.meta ? `<span class="meta">${esc(l.meta)}</span>` : ""}</div>`;
    } else if (l.status === "blocked" && l.approval) {
      const v = find(current);
      html = askHTML(l.approval, v ? title(v) : "agent");
    }
    // Live updates arrive every second (the agent's clock ticks); redrawing
    // an unchanged card would replay its entrance and make it jump.
    const liveCardChanged = html !== box._html;
    if (liveCardChanged) {
      box._html = html;
      box.innerHTML = html;
    }
    // The counters tick every second: only their text changes.
    const meta = box.querySelector(".live-working .meta");
    if (meta && meta.textContent !== (l.meta || "")) meta.textContent = l.meta || "";
    box.hidden = !html;
    if (needRedraw) {
      scheduleThreadDraw(th, () => {
        if (th._redraw) th._redraw();
      });
    } else if (liveCardChanged && was) {
      scheduleThreadScroll(th, true);
    }
  }

  // Terminal dialogs arrive hard-wrapped at the terminal's width. Rebuild the
  // paragraphs so the card can use its own width, and find the real question.
  const CJK = /[　-鿿＀-￯]/;
  function readDialog(text) {
    const raw = (text || "").split("\n");
    const ind = (l) => l.match(/^ */)[0].length;
    const filled = raw.filter((l) => l.trim());
    const base = filled.length ? Math.min(...filled.map(ind)) : 0;
    const paras = [];
    let cur = [];
    for (const l of raw) {
      if (l.trim()) cur.push(l);
      else if (cur.length) { paras.push(cur); cur = []; }
    }
    if (cur.length) paras.push(cur);
    // A line that ends mid-word and is followed by a capitalised line is a real
    // line break ("This command requires approval" / "Do you want…"), not a wrap.
    const split = [];
    for (const p of paras) {
      let part = [p[0]];
      for (let k = 1; k < p.length; k++) {
        const prev = p[k - 1].trim(), next = p[k].trim();
        if (ind(p[k]) === ind(p[k - 1]) && /[A-Za-z0-9]$/.test(prev) && /^[A-Z]/.test(next)) { split.push(part); part = []; }
        part.push(p[k]);
      }
      split.push(part);
    }
    let blocks = split.map((p) => {
      const t0 = p[0].trim();
      // Indented deeper than the dialog's text, or a lone path: show as-is.
      if (p.every((l) => ind(l) > base) || (p.length === 1 && /^[~/.][^\s]*$/.test(t0))) {
        const cut = Math.min(...p.map(ind));
        return { code: true, text: p.map((l) => l.slice(cut)).join("\n") };
      }
      let t = "";
      for (const l of p.map((x) => x.trim())) t += !t ? l : (CJK.test(t.slice(-1)) && CJK.test(l[0]) ? "" : " ") + l;
      return { code: false, text: t };
    });
    // Terminal chrome that means nothing in a card.
    // Claude's question box heads itself with tabs ("☐ Color  ✔ Submit").
    blocks = blocks.filter((b) => !/^(←\s*)?[☐☒✔]\s/.test(b.text.trim()));
    blocks = blocks.filter((b, i) => b.code || !(/^tip:/i.test(b.text) ||
      (i === blocks.length - 1 && b.text.split(/\s+/).length <= 3 && !/[.:?？。：]/.test(b.text))));
    // The question is the last sentence ending in "?"; it becomes the title.
    for (let i = blocks.length - 1; i >= 0; i--) {
      const b = blocks[i];
      if (b.code) continue;
      const ms = [...b.text.matchAll(/[^.!?。！？]*[?？]/g)];
      if (!ms.length) continue;
      const m = ms[ms.length - 1];
      const rest = (b.text.slice(0, m.index) + b.text.slice(m.index + m[0].length)).trim();
      const out = blocks.slice();
      if (rest) out[i] = { code: false, text: rest }; else out.splice(i, 1);
      // "Quick safety check: Is this…" → the label adds nothing to a title.
      const q = m[0].trim().replace(/^[^:：?？]{1,24}[:：]\s*(?=\S)/, "");
      return { q, blocks: out };
    }
    const last = blocks.map((b) => !b.code).lastIndexOf(true);
    if (last < 0) return { q: "要继续吗？", blocks };
    return { q: blocks[last].text, blocks: blocks.filter((_, k) => k !== last) };
  }

  // A calm decision sheet: the question as the title, the dialog's text
  // reflowed under it, the choices as a list.
  function askHTML(a, who) {
    const { q, blocks } = readDialog(a.question);
    const choices = a.choices || [];
    const body = blocks.map((b) => b.code ? `<pre class="ctx-code">${esc(b.text)}</pre>` : `<p>${esc(b.text)}</p>`).join("");
    return `<div class="ask">
      <div class="ask-head"><span class="dot blocked"></span><span class="who">${esc(who)}</span><span>需要你确认</span><span class="spacer"></span>
        <button data-raw>${showRaw ? "收起终端" : "查看终端"}</button></div>
      <div class="ask-q"><div class="q">${esc(q)}</div>${body ? `<div class="ctx">${body}</div>` : ""}</div>
      ${showRaw ? `<pre class="ask-raw">${esc(a.screen)}</pre>` : ""}
      ${choices.length ? `<div class="choices">${choices.map((c, i) => `<button class="choice ${c.current ? "current" : ""}" data-choice="${i}">
          <span class="n">${esc(c.text || i + 1)}</span><span class="l">${esc(c.label)}${c.desc ? `<span class="d">${esc(c.desc)}</span>` : ""}</span></button>`).join("")}</div>
        <div class="ask-keys"><button data-k="esc">Esc 取消</button></div>`
      : `<div class="ask-keys"><button data-k="up">↑</button><button data-k="down">↓</button><button data-k="esc">Esc</button><button class="go" data-k="enter">确认 ↵</button></div>`}
    </div>`;
  }

  $("#live").addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (!b || !current) return;
    if (b.hasAttribute("data-raw")) { showRaw = !showRaw; if (lastLive) drawLive(lastLive); return; }
    if (b.dataset.choice != null) {
      const c = lastLive?.approval?.choices?.[+b.dataset.choice];
      if (!c) return;
      if (c.text) sendText(c.text); else sendKeys(c.keys || ["enter"]);
      b.closest(".ask").style.opacity = ".5";
      return;
    }
    if (b.dataset.k) sendKeys([b.dataset.k]);
  });

  // A file path in a message: ~/…, /…, or C:\… / C:/…, ending in a name with an extension.
  // It runs on escaped text, so it never meets a raw quote or tag.
  const FILE_RE = /(^|[\s`(（：，、；>;])((?:(?:~|\/)[\w.\-+@%~\u4e00-\u9fff\/\\]*|[A-Za-z]:[\\/][\w.\-+@%~\u4e00-\u9fff\/\\]*)[\\/][\w.\-+@%~\u4e00-\u9fff]+\.[A-Za-z0-9]{1,8})(?![\w\/\\])/g;

  // ───────────────────────────── file viewer & lightbox
  // A file an agent mentions opens here, read-only, from the computer it is on.
  const IMG_EXT = /\.(png|jpe?g|gif|webp|svg|bmp|ico)$/i;
  const MD_EXT = /\.(md|markdown|mdx)$/i;
  const FILE_DL_MAX = 100 * (1 << 20);
  const IMG_TYPE = { svg: "image/svg+xml", jpg: "image/jpeg", jpeg: "image/jpeg", ico: "image/x-icon" };
  const wideFileHash = (path, machine = "") => {
    const q = new URLSearchParams({ path });
    q.set("machine", machine);
    return "#/file?" + q.toString();
  };
  function fileContextMachine(el) {
    const bound = el?.closest?.("[data-file-machine]")?.dataset.fileMachine;
    if (bound !== undefined) return bound;
    if (el?.closest?.("#super-thread")) return undefined;
    if (view === "file") return wideOpenFile?.machine;
    if (view === "pane") return find(current)?.machine ?? "";
    if (view === "ext") {
      const id = extCur || "";
      return (id.startsWith("h:") ? hist.find((h) => h.id === id.slice(2)) : ext.find((x) => x.id === id))?.machine;
    }
  }
  let cancelChooser;
  function chooseFileMachine(path, signal) {
    cancelChooser?.();
    const ms = state.machines?.length ? state.machines : [{ id: "", name: "本机", local: true }];
    if (ms.length === 1) return ms[0].id || "";
    return new Promise(resolve => {
      const dlg = document.createElement("dialog");
      dlg.className = "sheet mini-sheet";
      dlg.innerHTML = `<div class="sheet-body"><strong>选择文件所在电脑</strong><p class="muted" style="overflow-wrap:anywhere">${esc(path)}</p>
        ${ms.map(m => `<button class="btn" data-source="${esc(m.id || "")}" ${!m.local && !m.online ? "disabled" : ""}>${esc(m.name)}${!m.local && !m.online ? " · 离线" : ""}</button>`).join("")}
        <button class="btn ghost" data-cancel>取消</button></div>`;
      document.body.append(dlg);
      const finish = value => {
        signal?.removeEventListener("abort", cancel);
        if (cancelChooser === cancel) cancelChooser = null;
        dlg.oncancel = null;
        dlg.close();
        dlg.remove();
        resolve(value);
      };
      const cancel = cancelChooser = () => finish(null);
      dlg.oncancel = cancel;
      dlg.onclick = e => {
        const btn = e.target.closest("button");
        if (btn) finish(btn.dataset.source ?? null);
      };
      signal?.addEventListener("abort", cancel, { once: true });
      dlg.showModal();
    });
  }

  async function fileResponse(path, machine, params, signal) {
    if (machine.includes("!") && !hubOf(machine)) throw new Error("文件来源 Hub 已不可用");
    const r = routeReq("/api/file?" + new URLSearchParams({ path, machine, ...params }));
    const res = await fetch(r.url, { signal, headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {}, credentials: r.hub ? "omit" : "same-origin" });
    if (!res.ok) {
      let e;
      try { e = await res.json(); } catch {}
      throw Object.assign(new Error(e?.error || "打不开这个文件"), { status: res.status });
    }
    return res;
  }

  async function fileMeta(path, machine, signal, automatic = false) {
    machine ??= await chooseFileMachine(path, signal);
    if (machine === null || signal?.aborted) return null;
    let direct = false;
    let res;
    try { res = await fileResponse(path, machine, { meta: 1 }, signal); }
    catch (err) {
      if (automatic || signal?.aborted || err.status !== 403 ||
          !confirm(`文件在允许目录外或经过链接。以所有者身份直接读取此文件？\n${machineName(machine)} · ${path}`)) throw err;
      direct = true;
      res = await fileResponse(path, machine, { meta: 1, direct: 1 }, signal);
    }
    const meta = await res.json();
    if (signal?.aborted) return null;
    if (!meta.kind || !Number.isSafeInteger(meta.size) || meta.size < 0) throw new Error("文件元数据无效");
    return { ...meta, path: meta.path || path, machine, direct, signal };
  }
  const fileParams = f => ({ ...(f.version ? { version: f.version } : {}), ...(f.direct ? { direct: 1 } : {}) });
  const previewSlice = 64 << 10;
  async function readPreview(path, f, offset = 0) {
    const media = ["image", "pdf"].includes(f.kind);
    if (media && f.size > FILE_DL_MAX) throw new Error("文件超过 100 MB 预览上限");
    if (!media && ["office", "archive", "binary", "video"].includes(f.kind)) return f;
    const params = fileParams(f);
    if (media) params.as = f.kind;
    else if (f.slices) Object.assign(params, { offset, limit: previewSlice });
    const res = await fileResponse(path, f.machine, params, f.signal);
    const blob = await res.blob();
    if (f.signal?.aborted) return null;
    if (media && blob.size !== f.size) throw new Error("原件已变化或传输不完整");
    return { ...f, blob, offset, kind: res.headers.get("X-File-Kind") || f.kind };
  }
  const transfers = {};
  function beginFile(slot) {
    transfers[slot]?.abort();
    transfers[slot] = new AbortController();
    return transfers[slot].signal;
  }
  function cancelWideFile() {
    wideSeq++;
    transfers.wide?.abort();
    if (wideFileUrl) URL.revokeObjectURL(wideFileUrl);
    wideFileUrl = "";
  }
  let fileUrl = "", wideFileUrl = "", fileSeq = 0, wideSeq = 0;
  let lbMachine;
  let lbUrl = "", lbSeq = 0, lbItems = [], lbIdx = 0;

  function collectImageGallery(triggerEl, fallbackPath) {
    const scope = triggerEl?.closest("[data-file-machine]") || triggerEl?.closest("#super-thread .msg") || triggerEl?.closest(".rv-md") || triggerEl?.closest(".fv-md") || triggerEl?.closest(".mem-body") || triggerEl?.closest(".thread") || triggerEl?.closest(".msg") || triggerEl?.closest(".thumbs");
    if (!scope) return { items: [fallbackPath], index: 0 };
    const seen = new Set(), items = [];
    const push = (p) => { if (p && !seen.has(p)) { seen.add(p); items.push(p); } };
    for (const el of scope.querySelectorAll(".thumb[data-img], a.fpath[data-path]")) {
      const p = el.dataset.img || el.dataset.path || "";
      if (el.dataset.img || IMG_EXT.test(p.split(/[?#]/)[0])) push(p);
    }
    if (!seen.has(fallbackPath)) push(fallbackPath);
    const idx = Math.max(0, items.indexOf(fallbackPath));
    return { items, index: idx };
  }
  function syncLbZoomUI(zoomed) {
    const btn = $("#ilb-zoom");
    if (btn) btn.textContent = zoomed ? "2x" : "1x";
  }
  function syncLbGalleryUI() {
    const cnt = $("#ilb-count"), prev = $("#ilb-prev"), next = $("#ilb-next");
    const many = lbItems.length > 1;
    if (cnt) {
      cnt.hidden = !many;
      cnt.textContent = many ? `${lbIdx + 1} / ${lbItems.length}` : "";
    }
    if (prev) prev.hidden = !many;
    if (next) next.hidden = !many;
  }
  function closeImageModal() {
    const dlg = $("#img-lightbox");
    if (!dlg) return;
    transfers.light?.abort();
    lbSeq++;
    if (dlg.open) dlg.close();
    const img = $("#ilb-img");
    if (img) { img.removeAttribute("src"); img.hidden = true; img.classList.remove("zoomed"); }
    syncLbZoomUI(false);
    if (lbUrl) { URL.revokeObjectURL(lbUrl); lbUrl = ""; }
  }
  async function showLbAt(index) {
    if (!lbItems.length) return;
    lbIdx = ((index % lbItems.length) + lbItems.length) % lbItems.length;
    const path = lbItems[lbIdx];
    const dlg = $("#img-lightbox"), img = $("#ilb-img"), note = $("#ilb-note"), dl = $("#ilb-dl"), openBtn = $("#ilb-open");
    if (!dlg || !img) return;
    const seq = ++lbSeq, signal = beginFile("light");
    const isHttp = /^https?:\/\//i.test(path);
    const fname = (path.split(/[?#]/)[0].split(/[\\/]/).pop() || "image.png");
    $("#ilb-name").textContent = fname;
    $("#ilb-info").textContent = isHttp ? path : tilde(path);
    img.classList.remove("zoomed");
    syncLbZoomUI(false);
    syncLbGalleryUI();
    dl.hidden = true;
    if (openBtn) openBtn.hidden = true;
    if (lbUrl) { URL.revokeObjectURL(lbUrl); lbUrl = ""; }

    const bindReady = (srcUrl) => {
      note.hidden = true;
      img.src = srcUrl;
      img.hidden = false;
      dl.href = srcUrl;
      dl.download = fname;
      dl.hidden = false;
      if (openBtn) { openBtn.href = srcUrl; openBtn.hidden = false; }
    };

    if (isHttp) {
      bindReady(path);
      if (!dlg.open) dlg.showModal();
      return;
    }

    img.removeAttribute("src");
    img.hidden = true;
    note.textContent = "正在加载原图…";
    note.hidden = false;
    if (!dlg.open) dlg.showModal();
    try {
      const meta = await fileMeta(path, lbMachine, signal);
      if (seq !== lbSeq) return;
      if (!meta) { closeImageModal(); return; }
      lbMachine = meta.machine;
      if (meta.kind !== "image") throw new Error("这个文件无法作为图片预览");
      const f = await readPreview(path, meta);
      if (seq !== lbSeq || !f) return;
      const where = (state.machines || []).length > 1 ? machineName(f.machine) + " · " : "";
      $("#ilb-info").textContent = where + f.path + (f.size ? " · " + fmtSize(f.size) : "");
      const ext = fname.split(".").pop().toLowerCase();
      lbUrl = URL.createObjectURL(new Blob([f.blob], { type: IMG_TYPE[ext] || "image/" + ext }));
      bindReady(lbUrl);
    } catch (err) {
      if (seq !== lbSeq || signal.aborted) return;
      note.textContent = err.message || "原图读取失败";
      note.hidden = false;
    }
  }
  async function openImageModal(path, triggerEl = null, machine = fileContextMachine(triggerEl)) {
    lbMachine = machine;
    const g = collectImageGallery(triggerEl, path);
    lbItems = g.items;
    return showLbAt(g.index);
  }
  $("#img-lightbox")?.addEventListener("click", (ev) => {
    if (ev.target.closest("[data-ilb-close]")) { closeImageModal(); return; }
    if (ev.target.closest("#ilb-prev")) { ev.preventDefault(); showLbAt(lbIdx - 1); return; }
    if (ev.target.closest("#ilb-next")) { ev.preventDefault(); showLbAt(lbIdx + 1); return; }
    if (ev.target.closest("#ilb-zoom") || ev.target.id === "ilb-img") {
      const img = $("#ilb-img");
      if (img && !img.hidden) {
        const z = img.classList.toggle("zoomed");
        syncLbZoomUI(z);
      }
      return;
    }
    if (ev.target === $("#img-lightbox") || ev.target.hasAttribute("data-ilb-backdrop")) closeImageModal();
  });
  document.addEventListener("keydown", (ev) => {
    const dlg = $("#img-lightbox");
    if (!dlg?.open) return;
    if (ev.key === "ArrowLeft" && lbItems.length > 1) { ev.preventDefault(); showLbAt(lbIdx - 1); }
    else if (ev.key === "ArrowRight" && lbItems.length > 1) { ev.preventDefault(); showLbAt(lbIdx + 1); }
  });
  $("#img-lightbox")?.addEventListener("close", () => {
    transfers.light?.abort();
    lbSeq++;
    if (lbUrl) { URL.revokeObjectURL(lbUrl); lbUrl = ""; }
  });

  const HL = window.CollieHighlight || { HL_MAX_BYTES: 200 * 1024, HL_MAX_LINES: 5000, detectCodeLang: () => null, highlightCode: (c) => esc(c) };
  const MATH = window.CollieMath || { renderMath: (s) => esc(s), extractMathSegments: (s) => s };
  let fileRawText = "", wideRawText = "";
  let currentOpenFile = null, wideOpenFile = null;
  function setFileHead(langLabel = "", rawText = "", copyable = false) {
    fileRawText = rawText || "";
    const lEl = $("#fv-lang"), cWrap = $("#fv-copy-wrap"), cBtn = $("#fv-copy"), dlBtn = $("#fv-dl"), wideBtn = $("#fv-wide");
    if (lEl) { lEl.hidden = !langLabel; lEl.textContent = langLabel; }
    if (cWrap) cWrap.hidden = !copyable;
    if (dlBtn) dlBtn.hidden = !currentOpenFile;
    if (wideBtn) {
      wideBtn.hidden = !currentOpenFile;
      if (currentOpenFile) wideBtn.href = wideFileHash(currentOpenFile.path, currentOpenFile.machine || "");
    }
    if (cBtn) {
      cBtn.removeAttribute("data-copied");
      cBtn.removeAttribute("data-failed");
      if (cBtn.nextElementSibling) cBtn.nextElementSibling.textContent = "";
    }
  }
  function setWideHead(langLabel = "", rawText = "", copyable = false) {
    wideRawText = rawText || "";
    const lEl = $("#rv-lang"), cWrap = $("#rv-copy-wrap"), cBtn = $("#rv-copy"), dlBtn = $("#rv-dl");
    if (lEl) { lEl.hidden = !langLabel; lEl.textContent = langLabel; }
    if (cWrap) cWrap.hidden = !copyable;
    if (dlBtn) dlBtn.hidden = !wideOpenFile;
    if (cBtn) {
      cBtn.removeAttribute("data-copied");
      cBtn.removeAttribute("data-failed");
      if (cBtn.nextElementSibling) cBtn.nextElementSibling.textContent = "";
    }
  }

  async function renderCodeOrTextInto(body, path, f, headSetter, codeId) {
    const text = f.text;
    const cut = "";
    if (MD_EXT.test(path)) {
      headSetter("Markdown", text, true);
      body.innerHTML = `<div class="msg assistant fv-md" id="${codeId}">${mdRender(text)}</div>${cut}`;
      return;
    }
    const lang = HL.detectCodeLang(path, true);
    headSetter(lang ? lang.label : "", text, true);
    const norm = text.replace(/\r\n/g, "\n").replace(/\n$/, "");
    let lines = 1;
    for (let i = 0; i < norm.length && lines <= HL.HL_MAX_LINES + 1; i++) if (norm.charCodeAt(i) === 10) lines++;
    if (lang && norm.length <= HL.HL_MAX_BYTES && lines <= HL.HL_MAX_LINES) {
      const nums = Array.from({ length: lines }, (_, i) => i + 1).join("\n");
      body.classList.add("is-code");
      body.innerHTML = `<div class="fv-code"><div class="fv-ln" aria-hidden="true">${nums}</div><pre class="fv-pre"><code id="${codeId}">${HL.highlightCode(norm, lang.id)}</code></pre></div>${cut}`;
    } else if (lang) {
      body.classList.add("is-code");
      body.innerHTML = `<pre class="fv-pre fv-large" id="${codeId}">${esc(norm)}</pre>${cut}`;
    } else {
      body.innerHTML = `<pre class="fv-pre" id="${codeId}">${esc(text)}</pre>${cut}`;
    }
  }

  function openFile(path, triggerEl = null, machine = fileContextMachine(triggerEl)) {
    if (IMG_EXT.test(path)) return openImageModal(path, triggerEl, machine);
    return previewFile(path, machine, false);
  }
  function openWideFile(path, machine) {
    return previewFile(path, machine, true);
  }
  async function previewFile(path, machine, wide, previous = null, offset = 0) {
    const prefix = wide ? "rv" : "fv";
    const body = $("#" + prefix + "-body"), pathEl = $("#" + prefix + "-path");
    const seq = wide ? ++wideSeq : ++fileSeq;
    const signal = beginFile(wide ? "wide" : "pane");
    const current = () => !signal.aborted && seq === (wide ? wideSeq : fileSeq);
    const setHead = wide ? setWideHead : setFileHead;
    const codeId = prefix + "-code-src";
    const fname = path.split(/[\\/]/).pop() || "未指定文件";
    const old = wide ? wideFileUrl : fileUrl;
    if (old) URL.revokeObjectURL(old);
    if (wide) {
      wideOpenFile = null;
      wideFileUrl = "";
      document.title = fname + " · Collie";
    } else {
      currentOpenFile = null;
      fileUrl = "";
      showFilePane();
    }
    setHead("", "", false);
    body.classList.remove("is-code", "is-flush");
    $("#" + prefix + "-name").textContent = fname;
    pathEl.textContent = path;
    body.innerHTML = path ? readStateHTML("loading") : readStateHTML("empty", "未指定文件");
    if (!path) return;
    try {
      machine ??= await chooseFileMachine(path, signal);
      if (!current()) return;
      if (machine === null) { body.innerHTML = readStateHTML("empty", "未选择电脑"); return; }
      const meta = previous ? { ...previous, signal } : await fileMeta(path, machine, signal);
      if (!current()) return;
      if (!meta) { body.innerHTML = readStateHTML("empty", "未选择电脑"); return; }
      machine = meta.machine;
      const f = await readPreview(path, meta, offset);
      if (!current() || !f) return;
      if (f.blob && !["image","pdf"].includes(f.kind)) f.text = await f.blob.text();
      if (!current()) return;
      const info = { path, displayPath: f.path, machine, meta };
      if (wide) wideOpenFile = info;
      else currentOpenFile = info;
      if (body.dataset) body.dataset.fileMachine = machine;
      const setObjectURL = blob => {
        const url = URL.createObjectURL(blob);
        if (wide) wideFileUrl = url;
        else fileUrl = url;
        return url;
      };
      setHead("", "", false);
      if (!f.size) { body.innerHTML = readStateHTML("empty", "空文件"); }
      else if (f.kind === "image") {
        const ext = path.split(".").pop().toLowerCase();
        const src = setObjectURL(new Blob([f.blob], { type: IMG_TYPE[ext] || "image/" + ext }));
        body.innerHTML = `<div class="fv-img rv-img"><img src="${src}" data-wide-img="${esc(path)}" alt="${esc(fname)}"></div>`;
      } else {
        const done = await artifactUI.renderRichFilePane(path, f, setObjectURL, { body, pathEl, setHead, codeId, wide });
        if (!current()) return;
        if (!done) await renderCodeOrTextInto(body, path, f, setHead, codeId);
      }
      if (!current()) return;
      const dl = $("#" + prefix + "-dl");
      if (dl) dl.hidden = f.kind !== "video" && f.size > FILE_DL_MAX;
      pathEl.textContent = machineName(machine) + " · " + f.path + " · " + fmtSize(f.size);
      if (f.text !== undefined && f.size > f.blob.size) {
        const end = offset + f.blob.size;
        const nav = document.createElement("div");
        nav.className = "fv-toolbar";
        nav.innerHTML = `<span>已截断 · ${offset + 1}–${end} / ${f.size} B</span>`;
        if (f.slices) for (const [label, pos] of [["上一片", offset - previewSlice], ["下一片", end]]) {
          if (pos < 0 || pos >= f.size || pos === offset) continue;
          const btn = document.createElement("button");
          btn.className = "btn small";
          btn.textContent = label;
          btn.onclick = () => { if (current()) previewFile(path, machine, wide, meta, pos); };
          nav.append(btn);
        }
        body.prepend(nav);
      }
      const sc = wide ? $("#rv-scroller") : body;
      if (sc) sc.scrollTop = sc.scrollLeft = 0;
    } catch (e) {
      if (!current()) return;
      body.innerHTML = readStateHTML(e.status === 409 ? "stale" : "error", e.message, "file-retry");
      const retry = body.querySelector("button");
      if (retry) retry.onclick = () => { if (current()) previewFile(path, machine, wide); };
    }
  }

  const artifactUI = window.CollieArtifacts
    ? window.CollieArtifacts.initArtifacts({
        $, esc, tilde, fmtSize, toast, routeReq, findFile: (p, m, el) => fileMeta(p, m ?? fileContextMachine(el)),
        machineName, getMachinesCount: () => (state.machines || []).length,
        mdRender: (s) => mdRender(s), showFilePane: () => showFilePane(),
        openFile, setFileHead, HL,
      })
    : { artifactsIn: () => "", renderRichFilePane: async () => false };
  const artifactsIn = (t, renderedHTML = "", machine = fileContextMachine()) => artifactUI.artifactsIn(t, renderedHTML, machine);
  $("#fv-dl")?.addEventListener("click", (ev) => {
    if (!currentOpenFile || !artifactUI.downloadArtifact) return;
    artifactUI.downloadArtifact(currentOpenFile.path, currentOpenFile.machine, ev.currentTarget, currentOpenFile.meta);
  });
  $("#rv-dl")?.addEventListener("click", (ev) => {
    if (!wideOpenFile || !artifactUI.downloadArtifact) return;
    artifactUI.downloadArtifact(wideOpenFile.path, wideOpenFile.machine, ev.currentTarget, wideOpenFile.meta);
  });
  // Images a message carries ("[image:~/.collie/images/….png]" or any local
  // Windows/Unix image path) show inline; tap to open the full viewer panel.
  const IMG_TOKEN = /\[image:((?:~[\\/]|\/|[A-Za-z]:[\\/])[^\]\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp))\]\n?/gi;
  const thumbs = new Map(), thumbJobs = new Map();
  let thumbBytes = 0;
  const thumbBudget = 12 << 20;
  const IMG_RUN = /(?:\[image:(?:~[\\/]|\/|[A-Za-z]:[\\/])[^\]\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp)\]\n?)+/gi;
  const thumbBtn = (p, cls = "") => `<button type="button" class="thumb${cls ? " " + cls : ""}" data-img="${esc(p)}" aria-label="点击查看大图"><img alt=""></button>`;
  const withImages = (html, cls = "") => html.includes("[image:") ? html.replace(IMG_RUN, (run) => `<span class="thumbs${cls ? " " + cls : ""}">${run.replace(IMG_TOKEN, (_, p) => thumbBtn(p, cls))}</span>`) : html;
  async function loadThumb(img) {
    const path = img.parentElement.dataset.img;
    const machine = fileContextMachine(img);
    // Do not issue speculative cross-machine probes for ambiguous chat paths.
    if (machine == null && state.machines?.length > 1) {
      img.alt = "选择电脑查看";
      return;
    }
    thumbJobs.get(img)?.abort();
    const job = new AbortController();
    thumbJobs.set(img, job);
    const live = () => img.isConnected && thumbJobs.get(img) === job && !job.signal.aborted;
    try {
      const meta = await fileMeta(path, machine ?? "", job.signal, true);
      if (!live()) return;
      if (meta.kind !== "image" || meta.size > thumbBudget || !meta.size) throw new Error();
      const key = JSON.stringify([machine ?? "", path, meta.version || ++thumbSerial]);
      if (!thumbs.has(key)) {
        const f = await readPreview(path, meta);
        if (!live()) return;
        if (!thumbs.has(key)) {
          while (thumbBytes + f.blob.size > thumbBudget || thumbs.size >= 128) {
            const [k, old] = thumbs.entries().next().value;
            thumbs.delete(k);
            thumbBytes -= old.size;
            URL.revokeObjectURL(old.url);
          }
          const ext = path.split(".").pop().toLowerCase();
          const url = URL.createObjectURL(new Blob([f.blob], { type: IMG_TYPE[ext] || "image/" + ext }));
          thumbs.set(key, { url, size: f.blob.size });
          thumbBytes += f.blob.size;
        }
      }
      img.src = thumbs.get(key).url;
    } catch {
      if (live()) img.parentElement.classList.add("broken");
    } finally {
      if (thumbJobs.get(img) === job) thumbJobs.delete(img);
    }
  }
  let thumbSerial = 0;
  // Under each Collie message, on hover: copy, quote, and when it was said.
  const ICON_COPY = `<svg viewBox="0 0 24 24"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>`;
  const ICON_QUOTE = `<svg viewBox="0 0 24 24"><path d="M16 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2z"/><path d="M5 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2z"/></svg>`;
  const msgActs = (e, at) => e.id ? `<div class="msg-acts">
      <button type="button" data-copy="${esc(e.id)}" title="复制">${ICON_COPY}</button>
      <button type="button" class="re-btn" data-re="${esc(e.id)}" title="引用回复">${ICON_QUOTE}</button>
      ${at ? `<span class="t">${esc(sepTime(at))}</span>` : ""}</div>` : "";
  // Under your own message, at its right edge: when you said it, and copy.
  const mineActs = (e, at) => e.id ? `<div class="msg-acts">${at ? `<span class="t">${esc(sepTime(at))}</span>` : ""}
      <button type="button" data-copy="${esc(e.id)}" title="复制">${ICON_COPY}</button></div>` : "";
  async function copyText(t) {
    try { await navigator.clipboard.writeText(t); return true; } catch {}
    // http pages have no clipboard API: the old way still works there
    const ta = Object.assign(document.createElement("textarea"), { value: t });
    ta.style.cssText = "position:fixed;opacity:0";
    document.body.append(ta); ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    return ok;
  }
  const copyTimers = new WeakMap();
  let lastCopyMsg = "";
  function reportCopy(button, ok) {
    const tip = button.nextElementSibling;
    clearTimeout(copyTimers.get(button));
    button.removeAttribute("data-copied");
    button.removeAttribute("data-failed");
    let msg = ok ? "已复制" : "复制失败";
    if (msg === lastCopyMsg) msg += "\u00A0";
    lastCopyMsg = msg;
    if (tip) tip.textContent = "";
    void button.offsetWidth;
    button.setAttribute(ok ? "data-copied" : "data-failed", "");
    if (tip) requestAnimationFrame(() => { tip.textContent = msg; });
    copyTimers.set(button, setTimeout(() => {
      button.removeAttribute("data-copied");
      button.removeAttribute("data-failed");
      if (tip) tip.textContent = "";
    }, 1800));
  }
  $("#fv-copy")?.addEventListener("click", async (ev) => {
    const btn = ev.currentTarget;
    const text = fileRawText || $("#fv-code-src")?.textContent || "";
    if (!text) return;
    reportCopy(btn, await copyText(text));
  });
  $("#rv-copy")?.addEventListener("click", async (ev) => {
    const btn = ev.currentTarget;
    const text = wideRawText || $("#rv-code-src")?.textContent || "";
    if (!text) return;
    reportCopy(btn, await copyText(text));
  });

  // Convert Markdown reply text into clean plain text suitable for pasting
  // directly into external chat apps (Feishu / WeChat / docs).
  // Code block copy buttons and file preview copy stay raw verbatim.
  function markdownToChatPlainText(raw) {
    const src = String(raw ?? "").replace(/\r\n?/g, "\n");
    if (!src.trim()) return "";

    function cleanInline(text, sharedSlots = null) {
      let s = String(text || "");
      const slots = sharedSlots || [];
      const isRoot = !sharedSlots;
      const hold = (val) => {
        const id = slots.length;
        slots.push(val);
        return `\uE000${id}\uE001`;
      };

      // 1) Strip & protect inline code spans (`code` or ``code with ` tick``)
      //    so underscores/asterisks inside code stay intact while backticks vanish.
      s = s.replace(/(`+)([^\n`][\s\S]*?)\1/g, (_m, _ticks, inner) => {
        let body = inner;
        if (body.length >= 2 && body.startsWith(" ") && body.endsWith(" ") && /[^ ]/.test(body)) {
          body = body.slice(1, -1);
        }
        return hold(body);
      });

      // 2) Convert Markdown images ![alt](url) and links [label](url) to
      //    "label (url)" (deduplicating [url](url) -> url), handling balanced parens.
      function replaceLinks(str) {
        let out = "";
        for (let i = 0; i < str.length; ) {
          const isImg = str[i] === "!" && str[i + 1] === "[";
          if (isImg || str[i] === "[") {
            const labelStart = isImg ? i + 2 : i + 1;
            let j = labelStart, brDepth = 1;
            while (j < str.length && brDepth > 0) {
              if (str[j] === "\\") { j += 2; continue; }
              if (str[j] === "[") brDepth++;
              else if (str[j] === "]") brDepth--;
              if (brDepth > 0) j++;
            }
            if (brDepth === 0 && str[j + 1] === "(") {
              const rawLabel = str.slice(labelStart, j);
              let k = j + 2, pDepth = 1;
              while (k < str.length && pDepth > 0) {
                if (str[k] === "\\") { k += 2; continue; }
                if (str[k] === "\n") break;
                if (str[k] === "(") pDepth++;
                else if (str[k] === ")") pDepth--;
                if (pDepth > 0) k++;
              }
              if (pDepth === 0) {
                const dest = str.slice(j + 2, k).trim();
                const destMatch = dest.match(/^<([^>\n]+)>/) || dest.match(/^(\S+)/);
                const url = destMatch ? destMatch[1] : dest;
                if (url) {
                  const rawLblTrim = rawLabel.trim();
                  if (!rawLblTrim || rawLblTrim === url) {
                    out += hold(url);
                  } else {
                    const cleanLbl = cleanInline(rawLabel, slots).trim();
                    if (!cleanLbl || cleanLbl === url) out += hold(url);
                    else out += `${cleanLbl} (${hold(url)})`;
                  }
                  i = k + 1;
                  continue;
                }
              }
            }
          }
          out += str[i++];
        }
        return out;
      }
      s = replaceLinks(s);

      // 3) Unwrap Markdown autolinks (<https://...>) and protect bare URLs from emphasis rules.
      s = s.replace(/<(https?:\/\/[^\s<>]+)>/g, (_m, u) => hold(u));
      s = s.replace(/https?:\/\/[^\x00-\x20<>()\uE000\uE001\x7f-\uffff]+/g, (u) => hold(u));

      // 4) Unescape backslash-escaped Markdown punctuation as literal characters.
      s = s.replace(/\\([\\`*_{}[\]()#+\-.!~|<>])/g, (_m, ch) => hold(ch));

      // 5) Strip light inline HTML (<br>, <details>, <summary>, <strong>, <mark>, <kbd>, etc.)
      //    without disturbing <placeholders> or comparisons like a < b.
      s = s.replace(/<br\s*\/?>/gi, "\n");
      s = s.replace(/<\/?(?:details|summary|strong|em|b|i|code|del|s|mark|kbd)(?:\s[^>]*)?>/gi, "");

      // 6) Strip bold / italic / strikethrough / highlight markers cleanly.
      for (let pass = 0; pass < 3; pass++) {
        const prev = s;
        s = s.replace(/\*\*\*([^\s*](?:[^*\n]*?[^\s*])?)\*\*\*/g, "$1");
        s = s.replace(/(^|[^\w])___([^\s_](?:[^_\n]*?[^\s_])?)___(?=$|[^\w])/g, "$1$2");
        s = s.replace(/\*\*([^\s*](?:[^*\n]*?[^\s*])?)\*\*/g, "$1");
        s = s.replace(/(^|[^\w])__([^\s_](?:[^_\n]*?[^\s_])?)__(?=$|[^\w])/g, "$1$2");
        s = s.replace(/~~([^\s~](?:[^~\n]*?[^\s~])?)~~/g, "$1");
        s = s.replace(/(?<![A-Za-z0-9_=])==(?![=\s])([^\n]*?(?<![=\s]))==(?![A-Za-z0-9_=])/g, "$1");
        if (s === prev) break;
      }
      // Remove stray unclosed ** adjacent to whitespace/punctuation/CJK while keeping 2**10 intact.
      s = s.replace(/(^|[^A-Za-z0-9])\*\*(?=\S)/g, "$1");
      s = s.replace(/(?<=\S)\*\*(?=$|[^A-Za-z0-9])/g, "");
      // Single * italic: preserve spacing/math like "2 * 3" and "2*3*4".
      for (let pass = 0; pass < 2; pass++) {
        const prev = s;
        s = s.replace(/(?<![\d*])\*([^\s*](?:[^*\n]*?[^\s*])?)\*(?![\d*])/g, "$1");
        if (s === prev) break;
      }
      // Single _ italic: strict non-word boundaries so snake_case_identifiers stay intact.
      for (let pass = 0; pass < 2; pass++) {
        const prev = s;
        s = s.replace(/(^|[^\w])_([^\s_](?:[^_\n]*?[^\s_])?)_(?=$|[^\w])/g, "$1$2");
        if (s === prev) break;
      }

      if (isRoot) {
        for (let pass = 0; pass < 4 && s.includes("\uE000"); pass++) {
          s = s.replace(/\uE000(\d+)\uE001/g, (_m, idx) => slots[Number(idx)] ?? "");
        }
      }
      return s;
    }

    const lines = src.split("\n");
    const out = [];
    const isTableSep = (line) => /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$/.test(line);
    const parseTableRow = (line) => {
      const trimmed = line.trim().replace(/^\|/, "").replace(/\|$/, "");
      return trimmed
        .split(/(?<!\\)\|/)
        .map((c) => cleanInline(c.replace(/\\\|/g, "|")).replace(/[ \t]*\n[ \t]*/g, "\n").trim());
    };
    const textWidth = (str) => {
      let w = 0;
      for (const ch of String(str || "")) {
        const cp = ch.codePointAt(0);
        w += (cp >= 0x1100 && (
          cp <= 0x115f || cp === 0x2329 || cp === 0x232a ||
          (cp >= 0x2e80 && cp <= 0xa4cf && cp !== 0x303f) ||
          (cp >= 0xac00 && cp <= 0xd7a3) ||
          (cp >= 0xf900 && cp <= 0xfaff) ||
          (cp >= 0xfe10 && cp <= 0xfe6f) ||
          (cp >= 0xff00 && cp <= 0xff60) ||
          (cp >= 0xffe0 && cp <= 0xffe6) ||
          (cp >= 0x20000 && cp <= 0x3fffd)
        )) ? 2 : 1;
      }
      return w;
    };
    const indentRest = (val, pad) => String(val || "").replace(/\n/g, `\n${pad}`);
    const hasSentencePunct = (str) => {
      const noUrl = String(str || "").replace(/https?:\/\/\S+/g, "");
      return /[。！？；，]/.test(noUrl) ||
        /(?:,|;|[!?])(?:\s|$)/.test(noUrl) ||
        /(?<![0-9.])\.(?:\s+|$)/.test(noUrl);
    };
    const isContrastHeaderPair = (a, b) => {
      const x = String(a || "").trim();
      const y = String(b || "").trim();
      if (!x || !y) return false;
      const leftRe = /^(?:改动?前|优化前|修改前|现状|原方案|旧方案|旧版|之前|优点|优势|正面|before|old|pros)(?:[\s（(].*)?$/i;
      const rightRe = /^(?:改动?后|优化后|修改后|目标|新方案|新版|之后|缺点|劣势|不足|风险|反面|after|new|cons)(?:[\s（(].*)?$/i;
      return leftRe.test(x) && rightRe.test(y);
    };
    const cleanLabelKey = (s) => String(s || "").replace(/[:：]+$/, "").trim();
    const formatMetricsFence = (bodyLines) => {
      const formatted = [];
      for (const rawLine of bodyLines) {
        const t = String(rawLine || "").trim().replace(/^[-*•]\s+/, "").replace(/｜/g, "|");
        if (!t) continue;
        if (/^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?$/.test(t)) continue;
        let label = "", value = "", delta = "";
        if (t.includes("|")) {
          const parts = t.replace(/^\|/, "").replace(/\|$/, "")
            .split(/(?<!\\)\|/)
            .map((s) => cleanInline(s.replace(/\\\|/g, "|")).replace(/[ \t]*\n[ \t]*/g, " ").trim());
          if (parts.length < 2) continue;
          label = cleanLabelKey(parts[0]);
          value = parts[1];
          delta = parts.slice(2).filter(Boolean).join(" · ");
        } else {
          const cm = t.match(/^([^:：]+?)\s*[:：]\s*(.+)$/);
          if (!cm) continue;
          label = cleanLabelKey(cleanInline(cm[1]).replace(/[ \t]*\n[ \t]*/g, " "));
          value = cleanInline(cm[2]).replace(/[ \t]*\n[ \t]*/g, " ").trim();
        }
        if (!label || !value) continue;
        formatted.push(delta ? `• ${label}：${value}（${delta}）` : `• ${label}：${value}`);
      }
      return formatted.length ? formatted : null;
    };
    const formatStepsFence = (bodyLines) => {
      const formatted = [];
      for (const rawLine of bodyLines) {
        const t = String(rawLine || "").trim();
        if (!t) continue;
        const sm = t.match(/^(?:(?:[-*•]|\d+[.)])\s+)?\[([xX~*! ])\]\s+(.+)$/);
        if (!sm) continue;
        const sig = sm[1];
        const mark = (sig === "x" || sig === "X") ? "✓" : sig === "!" ? "!" : "•";
        const parts = sm[2].trim().replace(/｜/g, "|")
          .split(/(?<!\\)\|/)
          .map((s) => cleanInline(s.replace(/\\\|/g, "|")).replace(/[ \t]*\n[ \t]*/g, " ").trim());
        const title = parts[0] || "";
        const note = parts.slice(1).filter(Boolean).join(" · ");
        if (!title) continue;
        formatted.push(note ? `${mark} ${cleanLabelKey(title) || title}：${note}` : `${mark} ${title}`);
      }
      return formatted.length ? formatted : null;
    };
    const formatTableBlock = (headerCells, bodyRows) => {
      let colCount = headerCells.length;
      for (const row of bodyRows) {
        if (row.length > colCount) colCount = row.length;
      }
      while (colCount > 0 && !headerCells[colCount - 1] && bodyRows.every((r) => !r[colCount - 1])) {
        colCount--;
      }
      const headers = headerCells.slice(0, colCount).map(cleanLabelKey);
      const rows = bodyRows.filter((r) => r.slice(0, colCount).some(Boolean));
      const res = [];
      if (!rows.length) {
        const nonEmptyHead = headers.filter(Boolean);
        if (nonEmptyHead.length) res.push(nonEmptyHead.join(" · "));
        return res;
      }
      if (colCount <= 1) {
        for (const r of rows) {
          const val = r[0] || "";
          if (val) res.push(`• ${indentRest(val, "  ")}`);
        }
        return res;
      }
      if (colCount === 2) {
        const h0 = headers[0] || "";
        const h1 = headers[1] || "";
        const hasTwoHeaders = Boolean(h0 && h1);
        const useLabeledTwoCol = hasTwoHeaders && (
          isContrastHeaderPair(h0, h1) ||
          rows.some((r) => {
            const c0 = r[0] || "";
            const c1 = r[1] || "";
            const w0 = textWidth(c0);
            const w1 = textWidth(c1);
            return c0.includes("\n") || c1.includes("\n") ||
              hasSentencePunct(c0) || hasSentencePunct(c1) ||
              /(?:：|:\s)/.test(cleanLabelKey(c0).replace(/https?:\/\/\S+/g, "")) ||
              w0 > 20 || w1 > 28 || (w0 + w1) > 38;
          })
        );
        for (const r of rows) {
          const c0 = r[0] || "";
          const c1 = r[1] || "";
          if (useLabeledTwoCol) {
            if (c0 && c1) {
              res.push(`• ${h0}：${indentRest(c0, "  ")}`);
              res.push(`  ${h1}：${indentRest(c1, "    ")}`);
            } else if (c0) {
              res.push(`• ${h0}：${indentRest(c0, "  ")}`);
            } else if (c1) {
              res.push(`• ${h1}：${indentRest(c1, "  ")}`);
            }
          } else {
            const c0Meaningful = Boolean(c0) && !/^[-—–]+$/.test(c0);
            if (c0Meaningful && c1) {
              if (c0.includes("\n") || c1.includes("\n")) {
                res.push(`• ${indentRest(c0, "  ")}`);
                res.push(`  ${h1 ? `${h1}：` : ""}${indentRest(c1, h1 ? "    " : "  ")}`);
              } else {
                res.push(`• ${cleanLabelKey(c0) || c0}：${c1}`);
              }
            } else if (c0Meaningful) {
              res.push(`• ${indentRest(c0, "  ")}`);
            } else if (c1) {
              res.push(h1 ? `• ${h1}：${indentRest(c1, "  ")}` : `• ${indentRest(c1, "  ")}`);
            }
          }
        }
        return res;
      }
      // 3+ column tables: primary first column with labeled remaining non-empty columns.
      for (const r of rows) {
        const primary = r[0] || "";
        const details = [];
        for (let k = 1; k < colCount; k++) {
          const val = r[k] || "";
          if (!val) continue;
          const hdr = headers[k] || "";
          details.push({ hdr, val });
        }
        if (!details.length) {
          if (primary) res.push(`• ${indentRest(primary, "  ")}`);
          continue;
        }
        const detailPairs = details.map((d) => (d.hdr ? `${d.hdr}：${d.val}` : d.val));
        const inlineLine = primary
          ? `• ${primary}（${detailPairs.join("；")}）`
          : `• ${detailPairs.join("；")}`;
        const isLongRow =
          primary.includes("\n") ||
          hasSentencePunct(primary) ||
          details.some((d) => d.val.includes("\n") || hasSentencePunct(d.val) || textWidth(d.val) > 24) ||
          textWidth(inlineLine) > 58;
        if (!isLongRow) {
          res.push(inlineLine);
        } else if (primary) {
          res.push(`• ${indentRest(primary, "  ")}`);
          for (const d of details) {
            res.push(d.hdr ? `  ${d.hdr}：${indentRest(d.val, "    ")}` : `  ${indentRest(d.val, "  ")}`);
          }
        } else {
          for (let di = 0; di < details.length; di++) {
            const d = details[di];
            const prefix = di === 0 ? "• " : "  ";
            const contPad = d.hdr ? (di === 0 ? "  " : "    ") : "  ";
            res.push(d.hdr ? `${prefix}${d.hdr}：${indentRest(d.val, contPad)}` : `${prefix}${indentRest(d.val, contPad)}`);
          }
        }
      }
      return res;
    };

    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];

      // Fenced code blocks (backticks or tildes): format metrics/steps cleanly; preserve normal code verbatim.
      const fm = line.match(/^( {0,3})(\x60{3,}|~{3,})(.*)$/);
      if (fm && !(fm[2][0] === "\x60" && fm[3].includes("\x60"))) {
        const fenceIndent = fm[1].length;
        const fenceCh = fm[2][0];
        const fenceLen = fm[2].length;
        const fenceTag = String(fm[3] || "").trim().split(/[\s:{}]/)[0].toLowerCase().replace(/^language-/, "");
        const closeRe = new RegExp(`^ {0,3}${fenceCh}{${fenceLen},}[ \\t]*$`);
        const bodyLines = [];
        let j = i + 1;
        while (j < lines.length && !closeRe.test(lines[j])) {
          let cl = lines[j];
          if (fenceIndent > 0) {
            let strip = 0;
            while (strip < fenceIndent && strip < cl.length && cl[strip] === " ") strip++;
            cl = cl.slice(strip);
          }
          bodyLines.push(cl);
          j++;
        }
        let special = null;
        if (fenceTag === "metrics") special = formatMetricsFence(bodyLines);
        else if (fenceTag === "steps") special = formatStepsFence(bodyLines);
        if (special) {
          for (const fl of special) out.push(fl);
        } else {
          for (const bl of bodyLines) out.push(bl.replace(/[ \t]+$/, ""));
        }
        i = j;
        continue;
      }

      // Standalone horizontal rules / thematic breaks (---, ***, ___, - - -, ===).
      if (/^\s*(?:[-*_](?:\s*[-*_]){2,}|={3,})\s*$/.test(line)) {
        out.push("");
        continue;
      }

      // Markdown tables (header + separator + body rows).
      if (line.includes("|") && i + 1 < lines.length && isTableSep(lines[i + 1])) {
        const headerCells = parseTableRow(line);
        const bodyRows = [];
        i += 2;
        while (i < lines.length && lines[i].includes("|") && lines[i].trim() !== "") {
          if (!isTableSep(lines[i])) {
            const rowCells = parseTableRow(lines[i]);
            if (rowCells.some(Boolean)) bodyRows.push(rowCells);
          }
          i++;
        }
        for (const tl of formatTableBlock(headerCells, bodyRows)) out.push(tl);
        i--;
        continue;
      }

      // Blockquotes and callout tags (> [!NOTE], > quote).
      let work = line;
      if (/^\s*>/.test(work)) {
        work = work.replace(/^\s*(?:>[ \t]?)+/, "");
        if (/^\s*\[!(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*$/i.test(work)) continue;
        work = work.replace(/^\[!(?:NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*/i, "");
      }

      // Wrapper-only <details> / <summary> lines.
      if (/^\s*<\/?(?:details|summary)(?:\s[^>]*)?>\s*$/i.test(work)) continue;
      work = work.replace(/^\s*<summary(?:\s[^>]*)?>([\s\S]*?)<\/summary>\s*$/i, "$1");

      // ATX headings (# Title ###) -> clean text.
      const hm = work.match(/^\s{0,3}#{1,6}[ \t]+(.+?)(?:[ \t]+#+[ \t]*)?$/);
      if (hm) {
        out.push(cleanInline(hm[1]).replace(/[ \t]+$/, ""));
        continue;
      }

      // Task list items (- [x] / - [ ]) -> ✓ / • with preserved indent.
      const tm = work.match(/^([ \t]*)[-*+][ \t]+\[([ xX])\][ \t]+(.*)$/);
      if (tm) {
        const ind = tm[1].replace(/\t/g, "  ");
        const mark = tm[2].toLowerCase() === "x" ? "✓ " : "• ";
        out.push(ind + mark + cleanInline(tm[3]).replace(/[ \t]+$/, ""));
        continue;
      }

      // Unordered list items (- / * / +) -> • with preserved indent.
      const um = work.match(/^([ \t]*)[-*+][ \t]+(.*)$/);
      if (um) {
        const ind = um[1].replace(/\t/g, "  ");
        out.push(ind + "• " + cleanInline(um[2]).replace(/[ \t]+$/, ""));
        continue;
      }

      // Ordered list items (1. ...) -> preserve numbering, clean inline text.
      const om = work.match(/^([ \t]*\d+[.)])[ \t]+(.*)$/);
      if (om) {
        const ind = om[1].replace(/\t/g, "  ");
        out.push(ind + " " + cleanInline(om[2]).replace(/[ \t]+$/, ""));
        continue;
      }

      out.push(cleanInline(work).replace(/[ \t]+$/, ""));
    }

    return out
      .join("\n")
      .replace(/\n{3,}/g, "\n\n")
      .trim();
  }

  document.addEventListener("click", async (ev) => {
    const cm = ev.target.closest("[data-copy-tex]");
    if (cm) {
      const tex = cm.dataset.copyTex || "";
      if (await copyText(tex)) {
        cm.classList.add("copied");
        toast("已复制 LaTeX 公式");
        clearTimeout(cm._t);
        cm._t = setTimeout(() => cm.classList.remove("copied"), 1500);
      }
      return;
    }
    const cc = ev.target.closest("[data-copy-code]");
    if (cc) {
      const raw = cc.closest(".codeblock")?.querySelector("code")?.textContent || "";
      if (await copyText(raw)) {
        const sp = cc.querySelector("span");
        cc.classList.add("copied");
        if (sp) sp.textContent = "已复制 ✓";
        clearTimeout(cc._t);
        cc._t = setTimeout(() => { cc.classList.remove("copied"); if (sp) sp.textContent = "复制"; }, 1600);
      }
      return;
    }
    const b = ev.target.closest("[data-copy]");
    if (!b) return;
    const e = chatEntries().find((x) => x.id === b.dataset.copy);
    if (e) {
      const text = e.role === "user" ? e.text : (markdownToChatPlainText(e.text) || e.text);
      toast(await copyText(text) ? "已复制" : "复制失败", "");
    }
  });
  // A reply's quote of your message: take you to it.
  document.addEventListener("click", (e) => {
    const a = e.target.closest("a.re[data-goto]");
    if (!a) return;
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    jumpToEntry(a.dataset.goto);
  });
  // No hover on a phone: tap a Collie chat message to see when it was said.
  document.addEventListener("click", (e) => {
    if (!matchMedia("(hover: none)").matches) return;
    const m = e.target.closest("#v-collie .msg[data-time], #v-collie .say .msg, #v-collie .mine .msg");
    if (m && e.target.closest("a, button, .thumb")) return;
    for (const x of document.querySelectorAll("#v-collie .msg.show-time")) if (x !== m) x.classList.remove("show-time");
    m?.classList.toggle("show-time");
  });
  new MutationObserver(() => {
    for (const [img, job] of thumbJobs) if (!img.isConnected) job.abort();
    for (const img of document.querySelectorAll(".thumb img:not([src])")) if (!img.dataset.asked) { img.dataset.asked = 1; loadThumb(img); }
  }).observe(document.body, { childList: true, subtree: true });

  document.addEventListener("click", (e) => {
    const t = e.target.closest(".thumb[data-img]");
    if (t) { e.preventDefault(); openImageModal(t.dataset.img, t); return; }
    const wideImg = e.target.closest(".rv-img img[data-wide-img]");
    if (wideImg) { e.preventDefault(); openImageModal(wideImg.dataset.wideImg, wideImg); return; }
    const a = e.target.closest("a.fpath");
    if (!a) return;
    e.preventDefault();
    const p = a.dataset.path;
    if (view === "file" && !IMG_EXT.test((p || "").split(/[?#]/)[0])) {
      location.hash = wideFileHash(p, wideOpenFile?.machine || "");
      return;
    }
    openFile(p, a);
  });
  // Wide screens: a panel to the right of the conversation, which stays
  // usable; its width is dragged and remembered. Narrow ones: full screen.
  const pane = $("#file-view");
  const setFileW = (w) => document.documentElement.style.setProperty("--file-w", Math.round(w) + "px");
  // The widest the panel may be: the conversation keeps at least 420px.
  const fileMax = () => innerWidth - $(".side").offsetWidth - 420;
  let paneTimer;
  function showFilePane() {
    clearTimeout(paneTimer);
    // Until it has been dragged: a little under half the window.
    setFileW(Math.max(Math.min(store.get("fileW", 0) || innerWidth * 0.45, fileMax()), 360));
    if (pane.hidden) { pane._return = document.activeElement; pane.hidden = false; pane.offsetWidth; }
    $("#app").classList.add("has-file");
  }
  function closeFilePane() {
    $("#app").classList.remove("has-file");
    fileSeq++;
    transfers.pane?.abort();
    restoreFocus(pane._return);
    clearTimeout(paneTimer);
    paneTimer = setTimeout(() => {
      pane.hidden = true;
      if (fileUrl) URL.revokeObjectURL(fileUrl), fileUrl = "";
    }, 360);
  }
  pane.addEventListener("click", (e) => { if (e.target.closest("[data-fv-close]")) closeFilePane(); });
  document.addEventListener("keydown", (e) => { if (e.key === "Escape" && !pane.hidden && !document.querySelector("dialog[open]")) closeFilePane(); });
  $("#fv-grip").addEventListener("pointerdown", (e) => {
    e.preventDefault();
    const grip = e.currentTarget;
    grip.setPointerCapture(e.pointerId);
    document.body.classList.add("dragging");
    const max = fileMax();
    const move = (ev) => setFileW(Math.max(Math.min(innerWidth - ev.clientX, max), 360));
    const up = () => {
      grip.removeEventListener("pointermove", move);
      document.body.classList.remove("dragging");
      store.set("fileW", parseInt(getComputedStyle(document.documentElement).getPropertyValue("--file-w")) || 520);
    };
    grip.addEventListener("pointermove", move);
    grip.addEventListener("pointerup", up, { once: true });
  });

  // Minimal, safe Markdown: escape first, then add a little structure.
  const ICON_STEP_DONE = '<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.5 6.2 5 8.7 9.5 3.6"/></svg>';
  const ICON_STEP_ERR = '<svg viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M6 3.1v3.4"/><circle cx="6" cy="9" r=".8" fill="currentColor" stroke="none"/></svg>';
  const CALLOUT_META = {
    NOTE: { cls: "is-note", label: "说明", icon: '<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/></svg>' },
    TIP: { cls: "is-tip", label: "提示", icon: '<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 18h6M10 22h4M12 2a7 7 0 0 0-4 12.7c.6.5 1 1.2 1 2h6c0-.8.4-1.5 1-2A7 7 0 0 0 12 2Z"/></svg>' },
    IMPORTANT: { cls: "is-important", label: "重要", icon: '<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/><path d="M12 7.5v4M12 14.5h.01"/></svg>' },
    WARNING: { cls: "is-warn", label: "注意", icon: '<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4 3 20h18L12 4Z"/><path d="M12 10v4.5M12 17.5h.01"/></svg>' },
    CAUTION: { cls: "is-caution", label: "风险", icon: '<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M7.86 2h8.28L22 7.86v8.28L16.14 22H7.86L2 16.14V7.86L7.86 2Z"/><path d="M12 8v5M12 16.5h.01"/></svg>' },
  };
  const DETAILS_OPEN_ATTR = `(?:\\s+open(?:\\s*=\\s*(?:&quot;(?:open)?&quot;|&#39;(?:open)?&#39;|open)?)?)?`;
  const DETAILS_OPEN_RE = new RegExp(`^\\s*&lt;details(${DETAILS_OPEN_ATTR})\\s*&gt;(?:\\s*&lt;summary&gt;([\\s\\S]*?)&lt;\\/summary&gt;(?:\\s*(.*))?)?\\s*$`, "i");
  const DETAILS_CLOSE_RE = /^\s*&lt;\/details&gt;\s*$/i;
  const SUMMARY_LINE_RE = /^\s*&lt;summary&gt;([\s\S]*?)&lt;\/summary&gt;\s*$/i;
  const DETAILS_INLINE_RE = new RegExp(`^\\s*&lt;details(${DETAILS_OPEN_ATTR})\\s*&gt;\\s*(?:&lt;summary&gt;([\\s\\S]*?)&lt;\\/summary&gt;)?\\s*([\\s\\S]*?)&lt;\\/details&gt;\\s*$`, "i");

  function parseMetricsBlock(raw) {
    const items = [];
    for (const rawLine of String(raw || "").split("\n")) {
      const line = rawLine.trim().replace(/^[-*•]\s+/, "").replace(/｜/g, "|");
      if (!line) continue;
      if (/^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?$/.test(line)) continue;
      let label = "", value = "", delta = "";
      if (line.includes("|")) {
        const parts = line.replace(/^\|/, "").replace(/\|$/, "").split(/(?<!\\)\|/).map((s) => s.trim().replace(/\\\|/g, "|"));
        if (parts.length < 2) continue;
        label = parts[0];
        value = parts[1];
        delta = parts.slice(2).filter(Boolean).join(" · ");
      } else {
        const cm = line.match(/^([^:：]+?)\s*[:：]\s*(.+)$/);
        if (!cm) continue;
        label = cm[1].trim();
        value = cm[2].trim();
      }
      if (!label || !value) continue;
      items.push({ label, value, delta });
    }
    return items.length ? items : null;
  }
  function classifyMetricDelta(delta) {
    const d = String(delta || "").trim();
    if (!d) return "";
    if (/^(?:[+↑▲↗])/.test(d)) return "is-pos";
    if (/^(?:[-−↓▼↘])/.test(d)) return "is-neg";
    return "";
  }
  function metricPlainText(raw) {
    return String(raw || "")
      .replace(/\[([^\]\n]+)\]\([^)\n]+\)/g, "$1")
      .replace(/[`*_~]/g, "")
      .trim();
  }
  function metricVisualWidth(plain) {
    let w = 0;
    for (const ch of plain) {
      w += /[\u2e80-\u9fff\uf900-\ufaff\uff00-\uffef]/.test(ch) ? 1.85 : 1;
    }
    return w;
  }
  function classifyMetricsLayout(items) {
    const n = items.length;
    const PATH_OR_URL_RE = /(?:https?:\/\/|[A-Za-z]:[\\/]|(?:^|[\s`(（])(?:~[\\/]|\/[\w.\-+@%~\u4e00-\u9fff]+[\\/]))/;
    let maxValW = 0;
    let sumValW = 0;
    let maxLabelW = 0;
    let maxDeltaW = 0;
    let hasPathOrUrl = false;
    let hasSentence = false;
    for (const it of items) {
      const valPlain = metricPlainText(it.value);
      const valW = metricVisualWidth(valPlain);
      const labelW = metricVisualWidth(metricPlainText(it.label));
      const deltaW = metricVisualWidth(metricPlainText(it.delta));
      if (valW > maxValW) maxValW = valW;
      sumValW += valW;
      if (labelW > maxLabelW) maxLabelW = labelW;
      if (deltaW > maxDeltaW) maxDeltaW = deltaW;
      if (PATH_OR_URL_RE.test(it.value) || PATH_OR_URL_RE.test(it.delta)) hasPathOrUrl = true;
      if (/[。！？；]/.test(valPlain)) hasSentence = true;
    }
    const avgValW = n ? (sumValW / n) : 0;
    if (hasPathOrUrl || hasSentence || maxValW > 30 || avgValW > 22 || maxLabelW > 24 || (n === 1 && maxValW > 16)) {
      return { layout: "list", cols: 1 };
    }
    if (maxValW > 16 || maxDeltaW > 20 || maxLabelW > 18) {
      return { layout: "compact", cols: n === 1 ? 1 : 2 };
    }
    return { layout: "kpi", cols: n <= 4 ? n : (n <= 6 ? 3 : 4) };
  }
  function renderMetricsBlock(raw, inline) {
    const items = parseMetricsBlock(raw);
    if (!items) return "";
    const n = items.length;
    const { layout, cols } = classifyMetricsLayout(items);
    const fmt = (s) => inline(esc(s));
    const body = items.map((it) => {
      const tone = classifyMetricDelta(it.delta);
      const deltaHtml = it.delta
        ? `<dd class="md-metric-delta${tone ? " " + tone : ""}">${fmt(it.delta)}</dd>`
        : "";
      return `<div class="md-metric"><dt class="md-metric-label">${esc(it.label)}</dt><dd class="md-metric-val">${fmt(it.value)}</dd>${deltaHtml}</div>`;
    }).join("");
    return `<div class="md-metrics" role="region" aria-label="核心指标" data-layout="${layout}" data-cols="${cols}" data-count="${n}"><dl class="md-metrics-grid">${body}</dl></div>`;
  }
  function parseStepsBlock(raw) {
    const items = [];
    for (const rawLine of String(raw || "").split("\n")) {
      const line = rawLine.trim();
      if (!line) continue;
      const m = line.match(/^(?:(?:[-*•]|\d+[.)])\s+)?\[([xX~*! ])\]\s+(.+)$/);
      if (!m) continue;
      const sig = m[1];
      const status = (sig === "x" || sig === "X") ? "done"
        : (sig === "~" || sig === "*") ? "active"
        : sig === "!" ? "error"
        : "todo";
      const rest = m[2].trim().replace(/｜/g, "|");
      const parts = rest.split(/(?<!\\)\|/).map((s) => s.trim().replace(/\\\|/g, "|"));
      const title = parts[0] || "";
      const note = parts.slice(1).filter(Boolean).join(" · ");
      if (!title) continue;
      items.push({ status, title, note });
    }
    return items.length ? items : null;
  }
  function renderStepsBlock(raw, inlineFn = null) {
    const items = parseStepsBlock(raw);
    if (!items) return "";
    const fmt = (s) => (typeof inlineFn === "function" ? inlineFn(esc(s)) : esc(s));
    const statusLabel = { done: "已完成", active: "进行中", error: "阻塞或失败", todo: "待办" };
    const lis = items.map((it) => {
      const icon = it.status === "done"
        ? ICON_STEP_DONE
        : it.status === "error"
          ? ICON_STEP_ERR
          : '<span class="md-step-dot" aria-hidden="true"></span>';
      const noteHtml = it.note ? `<div class="md-step-note">${fmt(it.note)}</div>` : "";
      return `<li class="md-step is-${it.status}"><span class="md-step-node" role="img" aria-label="${esc(statusLabel[it.status])}">${icon}</span><div class="md-step-body"><div class="md-step-title">${fmt(it.title)}</div>${noteHtml}</div></li>`;
    }).join("");
    return `<ol class="md-steps" aria-label="执行步骤">${lis}</ol>`;
  }

  document.addEventListener("toggle", (ev) => {
    const d = ev.target;
    if (!d.open || !d.matches?.("details.tool, details.large-table")) return;
    const pre = d.querySelector("pre[data-tool-output]");
    if (pre) {
      pre.textContent = pre.dataset.toolOutput;
      pre.removeAttribute("data-tool-output");
    }
    const table = d.querySelector("[data-table-body]");
    if (table) {
      table.innerHTML = table.dataset.tableBody;
      table.removeAttribute("data-table-body");
    }
  }, true);

  const mdCache = new Map();
  const mdBudget = 4 << 20;
  let mdBytes = 0;
  function md(src, streaming = false) {
    const key = String(src || "");
    if (streaming) return mdRender(key);
    const hit = mdCache.get(key);
    if (hit) return hit.out;
    const out = mdRender(key);
    // Charge UTF-16 storage for both key and rendered value.
    const bytes = 2 * (key.length + out.length) + 64;
    if (bytes <= mdBudget) {
      while (mdBytes + bytes > mdBudget) {
        const oldest = mdCache.keys().next().value;
        mdBytes -= mdCache.get(oldest).bytes;
        mdCache.delete(oldest);
      }
      mdCache.set(key, { out, bytes });
      mdBytes += bytes;
    }
    return out;
  }
  function mdRender(src) {
    const blocks = [];
    const inlineMath = [];
    const URL_RE = /(?<![="'>\w\/])https?:\/\/[^\s<>"，。；：、！？）」』】（「『【]+/g;
    const trimBalancedURL = (raw) => {
      let u = raw, tail = "";
      while (u.length) {
        const m = u.match(/(?:&quot;|&#39;|[.,;:!?'`]+)$/);
        if (m) { tail = m[0] + tail; u = u.slice(0, -m[0].length); continue; }
        const last = u[u.length - 1];
        if (last === ")" && (u.split("(").length - 1) < (u.split(")").length - 1)) { tail = ")" + tail; u = u.slice(0, -1); continue; }
        if (last === "]" && (u.split("[").length - 1) < (u.split("]").length - 1)) { tail = "]" + tail; u = u.slice(0, -1); continue; }
        break;
      }
      return [u, tail];
    };
    const urlLabel = (u) => {
      const raw = u.replace(/&amp;/g, "&").replace(/^https?:\/\//, "").replace(/\/$/, "");
      return esc(raw.length > 42 ? raw.slice(0, 40) + "…" : raw);
    };
    const parseInlineCodePath = (raw) => {
      if (!raw || raw.includes("://") || raw.startsWith("//") || /[<>"'`*?;$&|()]/.test(raw)) return "";
      const base = raw.replace(/(?:#L\d+(?:-L?\d+)?|:\d+(?:[-:]\d+)?)$/i, "").trim();
      const isUnix = /^(?:~[\\/](?:[^\\/:\r\n]+[\\/])*|\/(?:[\w.\-+@%~\u4e00-\u9fff]+[\\/])+)[\w.\-+@%~\u4e00-\u9fff ]*[A-Za-z0-9_\u4e00-\u9fff]\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(base);
      const isWin = /^[A-Za-z]:[\\/](?:[^<>:"|?*\r\n]+[\\/])*[^<>:"|?*\\/\r\n]+\.[A-Za-z][A-Za-z0-9]{0,9}$/.test(base);
      if (!isUnix && !isWin) return "";
      if (!isWin && /\s/.test(base) && !base.startsWith("~/") && !base.startsWith("/Users/") && !base.startsWith("/home/") && !base.startsWith("/tmp/")) return "";
      const stripped = base.replace(/^(?:~[\\/]|[A-Za-z]:[\\/]|\/)/, "");
      const segs = stripped.split(/[\\/]/);
      if (segs.some((seg) => !seg || seg === "." || /^\.{2,}$/.test(seg))) return "";
      return base;
    };
    const isPureHttpUrl = (raw) => {
      if (!/^https?:\/\/[^\x00-\x20<>"'`]+$/i.test(raw)) return false;
      try {
        const u = new URL(raw);
        if (u.protocol !== "http:" && u.protocol !== "https:") return false;
        const h = u.hostname;
        if (!h || h.startsWith(".") || h.endsWith(".")) return false;
        return h === "localhost" || h.includes(".") || h.startsWith("[") || Boolean(u.port);
      } catch {
        return false;
      }
    };
    const inline = (s) => {
      const spans = [];
      const hold = (h) => `\u0001${spans.push(h) - 1}\u0001`;
      return s
        .replace(/`([^`\n]+)`/g, (_, c) => {
          const raw = unesc(c).trim();
          const cleanP = parseInlineCodePath(raw);
          if (cleanP) {
            const ep = esc(cleanP);
            return hold(`<a class="fpath code-fpath" href="#" data-path="${ep}" title="打开 ${ep}"><code class="code-link">${c}</code></a>`);
          }
          if (isPureHttpUrl(raw)) {
            const eu = esc(raw);
            return hold(`<a class="url code-url" href="${eu}" target="_blank" rel="noopener noreferrer" title="${eu}"><code class="code-link">${c}</code></a>`);
          }
          return hold(`<code>${c}</code>`);
        })
        .replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>")
        .replace(/__([^_\n]+)__/g, "<strong>$1</strong>")
        .replace(/\[image:((?:~[\\/]|\/|[A-Za-z]:[\\/])[^\]\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp))\]/gi, (_, p) => {
          const raw = p.replace(/&amp;/g, "&");
          return hold(`<span class="thumbs">${thumbBtn(raw)}</span>`);
        })
        .replace(/!\[([^\]\n]*)\]\((https?:\/\/[^)\s"]+)\)/g, (_, alt, u) => hold(`<span class="thumbs"><button type="button" class="thumb" data-img="${u}" aria-label="点击查看原图"><img src="${u}" alt="${alt}"></button></span>`))
        .replace(/!\[([^\]\n]*)\]\(&lt;(?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^&#\r\n]*?(?:&amp;[^&#\r\n]*?)*\.(?:png|jpe?g|gif|webp|svg|bmp))(?:#[^&\r\n]*)?&gt;\)/gi, (_, alt, p) => {
          let raw = p.replace(/&amp;/g, "&");
          try { raw = decodeURI(raw); } catch {}
          return hold(`<span class="thumbs">${thumbBtn(raw)}</span>`);
        })
        .replace(/!\[([^\]\n]*)\]\((?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^)\s"#]+\.(?:png|jpe?g|gif|webp|svg|bmp))(?:#[^)\s"]*)?\)/gi, (_, alt, p) => {
          let raw = p.replace(/&amp;/g, "&");
          try { raw = decodeURI(raw); } catch {}
          return hold(`<span class="thumbs">${thumbBtn(raw)}</span>`);
        })
        .replace(/\[([^\]\n]+)\]\((https?:\/\/[^)\s"]+)\)/g, (_, l, u) => hold(`<a href="${u}" target="_blank" rel="noopener noreferrer">${l}</a>`))
        // [MergeStatus.tsx](file:///…/MergeStatus.tsx#L67-L84) or [图](<C:/path with spaces/a.vsdx>):
        .replace(/\[([^\]\n]+)\]\(&lt;(?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^&#\r\n]*?(?:&amp;[^&#\r\n]*?)*)(?:#[^&\r\n]*)?&gt;\)/g, (_, label, p) => {
          p = p.replace(/&amp;/g, "&").replace(/:\d+(?:[-:]\d+)?$/, "");
          try { p = decodeURI(p); } catch {}
          return hold(`<a class="fpath" href="#" data-path="${esc(p)}" title="${esc(p)}">${label}</a>`);
        })
        .replace(/\[([^\]\n]+)\]\((?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^)\s"#]+)(?:#[^)\s"]*)?\)/g, (_, label, p) => {
          p = p.replace(/&amp;/g, "&").replace(/:\d+(?:[-:]\d+)?$/, "");
          try { p = decodeURI(p); } catch {}
          return hold(`<a class="fpath" href="#" data-path="${esc(p)}" title="${esc(p)}">${label}</a>`);
        })
        .replace(FILE_RE, (_, pre, p) => pre + hold(`<a class="fpath" href="#" data-path="${p}" title="打开这个文件">${p}</a>`))
        .replace(URL_RE, (rawU) => {
          const [u, tail] = trimBalancedURL(rawU);
          if (!u) return rawU;
          return `<a class="url" href="${u}" target="_blank" rel="noopener noreferrer" title="${u}">${urlLabel(u)}</a>${tail}`;
        })
        .replace(/\u0001(\d+)\u0001/g, (_, i) => spans[+i]);
    };

    let text = String(src || "").replace(/\r\n?/g, "\n").replace(/[\u0000\u0001\u0003\u0004]/g, "").replace(/```([^\n`]*)\n([\s\S]*?)(```|$)/g, (_, lang, code) => {
      const raw = code.replace(/\n$/, "");
      const tag = (lang || "").trim().split(/[\s{:]/)[0];
      const fenceTag = tag.toLowerCase().replace(/^language-/, "");
      if (fenceTag === "metrics" && raw.trim()) {
        const mHtml = renderMetricsBlock(raw, inline);
        if (mHtml) {
          blocks.push(mHtml);
          return `\u0000${blocks.length - 1}\u0000`;
        }
      }
      if (fenceTag === "steps" && raw.trim()) {
        const sHtml = renderStepsBlock(raw, inline);
        if (sHtml) {
          blocks.push(sHtml);
          return `\u0000${blocks.length - 1}\u0000`;
        }
      }
      const detected = HL.detectCodeLang(lang, false);
      const label = detected ? detected.label : (tag || "code");
      const rendered = detected ? HL.highlightCode(raw, detected.id) : esc(raw);
      blocks.push(`<div class="codeblock"><div class="code-bar"><span class="code-lang">${esc(label)}</span><button type="button" class="code-copy" data-copy-code>${ICON_COPY}<span>复制</span></button></div><pre><code${detected ? ` data-lang="${esc(detected.id)}"` : ""}>${rendered}</code></pre></div>`);
      return `\u0000${blocks.length - 1}\u0000`;
    });
    text = MATH.extractMathSegments(
      text,
      (html) => blocks.push(html) - 1,
      (html) => inlineMath.push(html) - 1,
      ICON_COPY
    );
    text = esc(text);

    // A GFM table (with |---| separator) OR a compact pipe-delimited table
    // (ASCII `|` or fullwidth `｜`, >=2 aligned rows with matching column counts).
    const hasPipe = (row) => row.includes("|") || row.includes("｜");
    const normPipes = (row) => row.replace(/｜/g, "|");
    const cells = (row) => normPipes(row).trim().replace(/^\|/, "").replace(/\|$/, "").split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|"));
    const isSep = (row) => {
      const nr = normPipes(row);
      return nr.includes("|") && /^\s*\|?\s*:?[-—–]{2,}:?\s*(\|\s*:?[-—–]{2,}:?\s*)*\|?\s*$/.test(nr) && /[-—–]/.test(nr);
    };
    const renderQuoteBlock = (qLines, depth = 0) => {
      const first = (qLines[0] || "").trim();
      const cm = first.match(/^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:\s+(.*))?$/i);
      const groupParas = (arr) => {
        const parts = [];
        let cur = [];
        for (const q of arr) {
          if (!q.trim()) { if (cur.length) { parts.push(`<p>${cur.map(inline).join("<br>")}</p>`); cur = []; } }
          else cur.push(q);
        }
        if (cur.length) parts.push(`<p>${cur.map(inline).join("<br>")}</p>`);
        return parts.join("");
      };
      if (cm) {
        const kind = cm[1].toUpperCase();
        const meta = CALLOUT_META[kind] || CALLOUT_META.NOTE;
        const customTitle = (cm[2] || "").trim();
        const headHtml = customTitle ? inline(customTitle) : esc(meta.label);
        let bodyStart = 1;
        while (bodyStart < qLines.length && !qLines[bodyStart].trim()) bodyStart++;
        const bodyLines = qLines.slice(bodyStart);
        const bodyHtml = bodyLines.length
          ? (depth < 3 ? parseBlockLines(bodyLines, depth + 1) : groupParas(bodyLines))
          : "";
        return `<div class="md-callout ${meta.cls}" data-callout="${kind.toLowerCase()}" role="note"><div class="md-callout-head">${meta.icon}<span>${headHtml}</span></div>${bodyHtml ? `<div class="md-callout-body">${bodyHtml}</div>` : ""}</div>`;
      }
      const inner = depth < 3 ? parseBlockLines(qLines, depth + 1) : groupParas(qLines);
      return `<blockquote>${inner}</blockquote>`;
    };
    const parseBlockLines = (lines, depth = 0) => {
      const out = [];
      let list = null, para = [];
      const flushPara = () => { if (para.length) { out.push(`<p>${para.map(inline).join("<br>")}</p>`); para = []; } };
      const flushList = () => { if (list) { out.push(`<${list.tag}${list.start > 1 ? ` start="${list.start}"` : ""}>${list.items.map((x) => `<li>${inline(x)}</li>`).join("")}</${list.tag}>`); list = null; } };
      const isCompactTableRun = (startIdx) => {
        const r0 = lines[startIdx];
        if (!hasPipe(r0) || /^\s*(?:[-*•>]|```|\d+[.)]\s)/.test(r0)) return 0;
        const c0 = cells(r0);
        if (c0.length < 2 || c0.some((c) => !c || c.length > 72)) return 0;
        let count = 1;
        for (let k = startIdx + 1; k < lines.length; k++) {
          const rk = lines[k];
          if (!rk.trim() || !hasPipe(rk)) break;
          const ck = cells(rk);
          if (ck.length !== c0.length || ck.some((c) => c.length > 96)) break;
          count++;
        }
        return (c0.length >= 3 && count >= 2) || (c0.length === 2 && count >= 3) ? count : 0;
      };
      for (let li = 0; li < lines.length; li++) {
        const line = lines[li];
        let m;
        // Safe whitelist <details>/<summary> (already HTML-escaped, zero extra attributes)
        if (depth < 2 && (m = line.match(DETAILS_INLINE_RE))) {
          flushPara(); flushList();
          const isOpen = !!m[1];
          const rawSum = (m[2] || "").trim().replace(/^#{1,6}\s+/, "");
          const sumHtml = rawSum ? inline(rawSum) : "展开详情";
          const innerBody = (m[3] || "").trim();
          const bodyHtml = innerBody ? parseBlockLines([innerBody], depth + 1) : "";
          out.push(`<details class="md-fold"${isOpen ? " open" : ""}><summary>${sumHtml}</summary><div class="md-fold-body">${bodyHtml}</div></details>`);
          continue;
        }
        if (depth < 2 && (m = line.match(DETAILS_OPEN_RE)) && !(m[3] || "").includes("&lt;/details&gt;")) {
          const isOpen = !!m[1];
          const inlineSum = m[2];
          const inlineLead = (m[3] || "").trim();
          let nest = 1, closeIdx = -1;
          for (let j = li + 1; j < lines.length; j++) {
            if (DETAILS_INLINE_RE.test(lines[j])) continue;
            if (DETAILS_OPEN_RE.test(lines[j])) nest++;
            else if (DETAILS_CLOSE_RE.test(lines[j])) {
              nest--;
              if (nest === 0) { closeIdx = j; break; }
            }
          }
          if (closeIdx > li) {
            flushPara(); flushList();
            const innerLines = lines.slice(li + 1, closeIdx);
            let sumHtml = "展开详情";
            let bodyLines = innerLines;
            if (inlineSum !== undefined) {
              const rawSum = inlineSum.trim().replace(/^#{1,6}\s+/, "");
              if (rawSum) sumHtml = inline(rawSum);
              if (inlineLead) bodyLines = [inlineLead, ...innerLines];
            } else {
              let bodyStart = 0;
              while (bodyStart < innerLines.length && !innerLines[bodyStart].trim()) bodyStart++;
              if (bodyStart < innerLines.length) {
                const sm = innerLines[bodyStart].match(SUMMARY_LINE_RE);
                if (sm) {
                  const rawSum = (sm[1] || "").trim().replace(/^#{1,6}\s+/, "");
                  if (rawSum) sumHtml = inline(rawSum);
                  bodyStart++;
                }
              }
              bodyLines = innerLines.slice(bodyStart);
            }
            const bodyHtml = parseBlockLines(bodyLines, depth + 1);
            out.push(`<details class="md-fold"${isOpen ? " open" : ""}><summary>${sumHtml}</summary><div class="md-fold-body">${bodyHtml}</div></details>`);
            li = closeIdx;
            continue;
          }
        }
        if (hasPipe(line) && li + 1 < lines.length && isSep(lines[li + 1])) {
          flushPara(); flushList();
          const head = cells(line);
          const align = cells(lines[li + 1]).map((c) => c.endsWith(":") ? (c.startsWith(":") ? "center" : "right") : "");
          const td = (tag, c, k) => `<${tag}${align[k] ? ` style="text-align:${align[k]}"` : ""}>${inline(c)}</${tag}>`;
          let body = "";
          li += 2;
          while (li < lines.length && hasPipe(lines[li]) && lines[li].trim()) {
            const r = cells(lines[li]);
            body += `<tr>${head.map((_, k) => td("td", r[k] || "", k)).join("")}</tr>`;
            li++;
          }
          li--;
          out.push(`<div class="md-table"><table><thead><tr>${head.map((c, k) => td("th", c, k)).join("")}</tr></thead><tbody>${body}</tbody></table></div>`);
          continue;
        }
        const compactRows = isCompactTableRun(li);
        if (compactRows >= 2) {
          flushPara(); flushList();
          const head = cells(line);
          const td = (tag, c) => `<${tag}>${inline(c)}</${tag}>`;
          let body = "";
          for (let k = 1; k < compactRows; k++) {
            const r = cells(lines[li + k]);
            body += `<tr>${head.map((_, colIdx) => td("td", r[colIdx] || "")).join("")}</tr>`;
          }
          li += compactRows - 1;
          out.push(`<div class="md-table"><table><thead><tr>${head.map((c) => td("th", c)).join("")}</tr></thead><tbody>${body}</tbody></table></div>`);
          continue;
        }
        if (/^\u0000\d+\u0000$/.test(line.trim())) { flushPara(); flushList(); out.push(line.trim()); continue; }
        if (/^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(line)) { flushPara(); flushList(); out.push("<hr>"); continue; }
        if ((m = line.match(/^(#{1,4})\s+(.*)$/))) { flushPara(); flushList(); const h = Math.min(m[1].length + 1, 4); out.push(`<h${h}>${inline(m[2])}</h${h}>`); continue; }
        if ((m = line.match(/^\s*[-*•]\s+(.*)$/)) || (m = line.match(/^\s*\d+[.)]\s+(.*)$/))) {
          const tag = /^\s*\d/.test(line) ? "ol" : "ul";
          flushPara();
          // "2." after a few bullets carries on the numbering, as the agent wrote it.
          if (!list || list.tag !== tag) { flushList(); list = { tag, items: [], start: parseInt(line) || 1 }; }
          list.items.push(m[1]);
          continue;
        }
        if ((m = line.match(/^&gt;\s?(.*)$/))) {
          flushPara(); flushList();
          const qLines = [m[1]];
          while (li + 1 < lines.length) {
            const qm = lines[li + 1].match(/^&gt;\s?(.*)$/);
            if (!qm) break;
            qLines.push(qm[1]);
            li++;
          }
          out.push(renderQuoteBlock(qLines, depth));
          continue;
        }
        if (!line.trim()) { flushPara(); flushList(); continue; }
        flushList();
        para.push(line);
      }
      flushPara(); flushList();
      return out.join("");
    };
    const html = parseBlockLines(text.split("\n"), 0)
      .replace(/\u0000(\d+)\u0000/g, (_, n) => blocks[+n])
      .replace(/\u0003(\d+)\u0003/g, (_, n) => inlineMath[+n]);
    return html.replace(/<div class="md-table"><table>[\s\S]*?<\/table><\/div>/g, table => {
      const rows = table.split("<tr>").length - 2;
      if (rows <= 40 && table.length < 32768) return table;
      return `<details class="large-table"><summary>展开表格 · ${rows} 行</summary><div data-table-body="${esc(table)}"></div></details>`;
    });
  }

  // ───────────────────────────── input
  // Keystrokes go out one request at a time, in order; text typed while one
  // is on its way rides along in the next.
  let sendChain = Promise.resolve(), sendTail = null;
  function sendToPane(kind, body) {
    if (!current) return;
    const url = paneURL(current, kind);
    if (kind === "text" && sendTail && sendTail.url === url && !sendTail.started) {
      sendTail.body.text += body.text;
      return sendTail.done;
    }
    const op = { url, body, started: false };
    op.done = sendChain = sendChain.then(() => {
      op.started = true;
      if (sendTail === op) sendTail = null;
      return api(url, { body: op.body });
    }).catch((e) => toast(e.message));
    sendTail = kind === "text" ? op : null;
    return op.done;
  }
  const sendKeys = (keys) => sendToPane("keys", { keys });
  const sendText = (text) => sendToPane("text", { text });

  function grow(el) {
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, innerHeight * 0.4) + "px";
    if (typeof el._syncMirror === "function") el._syncMirror();
  }
  // Files go to the machine where the agent runs, then their paths ride
  // along in the message (agents read images and files by path).
  function uploadFileToMachine(file, name, m) {
    const up = routeReq(`/api/uploads?name=${encodeURIComponent(name)}${m ? "&machine=" + encodeURIComponent(m) : ""}`);
    return fetch(up.url, {
      method: "POST", body: file, credentials: up.hub ? "omit" : "same-origin",
      headers: up.hub ? { Authorization: "Bearer " + up.hub.token } : {},
    }).then(async (res) => {
      const d = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(d.error || res.statusText);
      return d.path;
    });
  }
  // ───────────────────────────── smart link paste & link cards
  const LINK_ICONS = {
    github: `<svg viewBox="0 0 24 24" fill="currentColor" stroke="none"><path d="M12 2C6.48 2 2 6.58 2 12.26c0 4.54 2.87 8.39 6.84 9.75.5.09.68-.22.68-.49 0-.24-.01-.88-.01-1.72-2.78.62-3.37-1.37-3.37-1.37-.45-1.18-1.11-1.49-1.11-1.49-.91-.64.07-.63.07-.63 1 .07 1.53 1.05 1.53 1.05.89 1.56 2.34 1.11 2.91.85.09-.66.35-1.11.63-1.37-2.22-.26-4.56-1.14-4.56-5.07 0-1.12.39-2.03 1.03-2.75-.1-.26-.45-1.3.1-2.71 0 0 .84-.28 2.75 1.05A9.38 9.38 0 0 1 12 6.84c.85 0 1.71.12 2.51.35 1.91-1.33 2.75-1.05 2.75-1.05.55 1.41.2 2.45.1 2.71.64.72 1.03 1.63 1.03 2.75 0 3.94-2.34 4.81-4.57 5.06.36.32.68.94.68 1.9 0 1.37-.01 2.47-.01 2.81 0 .27.18.59.69.49A10.27 10.27 0 0 0 22 12.26C22 6.58 17.52 2 12 2Z"/></svg>`,
    paper: `<svg viewBox="0 0 24 24"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6M8 13h8M8 17h5"/></svg>`,
    doc: `<svg viewBox="0 0 24 24"><rect x="4" y="3" width="16" height="18" rx="2.5"/><path d="M8 8h8M8 12h8M8 16h5"/></svg>`,
    video: `<svg viewBox="0 0 24 24"><rect x="2.5" y="5" width="19" height="14" rx="3"/><polygon points="10 9 15.5 12 10 15" fill="currentColor" stroke="none"/></svg>`,
    local: `<svg viewBox="0 0 24 24"><rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M7 9l3 3-3 3M12 15h5"/></svg>`,
    web: `<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="9"/><path d="M3.5 9h17M3.5 15h17M12 3a14.5 14.5 0 0 0 0 18M12 3a14.5 14.5 0 0 1 0 18"/></svg>`,
    ext: `<svg class="lc-ext" viewBox="0 0 24 24"><path d="M7 17L17 7M9 7h8v8"/></svg>`,
  };
  const linkTitleMem = new Map();
  function parseSmartLink(rawUrl, hintTitle = "") {
    let u;
    try { u = new URL(rawUrl); } catch { return null; }
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    const host = u.hostname.replace(/^www\./i, "").toLowerCase();
    const portPart = u.port ? ":" + u.port : "";
    const hostLabel = host + portPart;
    let decPath = "";
    try { decPath = decodeURIComponent(u.pathname || ""); } catch { decPath = u.pathname || ""; }
    const segs = decPath.split("/").filter(Boolean);
    let kind = "web";
    let fallback = hostLabel;
    if (host === "github.com" || host.endsWith(".github.com")) {
      kind = "github";
      if (segs.length >= 2) {
        const repo = `${segs[0]}/${segs[1]}`;
        if (segs[2] === "pull" && segs[3]) fallback = `${repo} · PR #${segs[3]}`;
        else if (segs[2] === "issues" && segs[3]) fallback = `${repo} · Issue #${segs[3]}`;
        else if (segs[2] === "commit" && segs[3]) fallback = `${repo} @ ${segs[3].slice(0, 7)}`;
        else if (segs[2] === "compare" && segs[3]) fallback = `${repo} · ${segs[3]}`;
        else if (segs[2] === "releases" && segs[4]) fallback = `${repo} · ${segs[4]}`;
        else if ((segs[2] === "blob" || segs[2] === "tree") && segs.length >= 4) fallback = `${repo} · ${segs.slice(3).join("/")}`;
        else fallback = segs.length > 2 ? `${repo} · ${segs.slice(2).join("/")}` : repo;
      }
    } else if (host.includes("arxiv.org") || host === "doi.org" || host.includes("openreview.net")) {
      kind = "paper";
      fallback = host.includes("arxiv.org") && segs.length >= 2 ? `arXiv:${segs[segs.length - 1].replace(/\.pdf$/i, "")}` : (segs.join("/") || hostLabel);
    } else if (host.includes("feishu.cn") || host.includes("larksuite.com") || host.includes("larkoffice.com") || host.includes("notion.so") || host.includes("docs.google.com")) {
      kind = "doc";
      fallback = segs.length ? `${host.split(".")[0]} · ${segs.slice(0, 2).join("/")}` : hostLabel;
    } else if (host.includes("youtube.com") || host === "youtu.be" || host.includes("bilibili.com")) {
      kind = "video";
      fallback = segs.length ? `${hostLabel} · ${segs[segs.length - 1]}` : hostLabel;
    } else if (host === "localhost" || /^(?:127\.|10\.|192\.168\.|172\.(?:1[6-9]|2\d|3[01])\.)/.test(host)) {
      kind = "local";
      fallback = hostLabel + (decPath && decPath !== "/" ? decPath : "");
    } else if (segs.length) {
      const tail = segs.slice(-2).join("/");
      fallback = tail.length > 44 ? tail.slice(0, 42) + "…" : `${hostLabel}/${tail}`;
    }
    if (fallback.length > 68) fallback = fallback.slice(0, 66) + "…";
    const cached = linkTitleMem.get(u.href);
    const cleanHint = String(hintTitle || "").trim();
    const initialTitle = cached || (cleanHint && cleanHint !== u.href && !/^https?:\/\//i.test(cleanHint) ? cleanHint : "");
    return {
      url: u.href,
      host: hostLabel,
      kind,
      title: initialTitle || fallback,
      isFallback: !initialTitle,
    };
  }
  function unfurlLinkTitle(item, onUpdate) {
    if (!item || !item.isFallback) return;
    if (linkTitleMem.has(item.url)) {
      item.title = linkTitleMem.get(item.url);
      item.isFallback = false;
      onUpdate?.();
      return;
    }
    api(`/api/link-meta?url=${encodeURIComponent(item.url)}`).then((res) => {
      if (res && res.title && String(res.title).trim()) {
        const t = String(res.title).trim();
        linkTitleMem.set(item.url, t);
        item.title = t;
        item.isFallback = false;
        onUpdate?.();
      }
    }).catch(() => {});
  }
  function extractClipboardStandaloneLinks(clipboardData) {
    if (!clipboardData) return null;
    const text = (clipboardData.getData("text/plain") || "").trim();
    const html = (clipboardData.getData("text/html") || "").trim();
    // Single rich HTML anchor copied from browser/docs (`<a href="https://...">Title</a>`)
    if (html && (!text || /^https?:\/\/\S+$/i.test(text))) {
      const m = html.match(/^\s*(?:<meta[^>]*>\s*)*<a\b[^>]*\bhref=["'](https?:\/\/[^"']+)["'][^>]*>([\s\S]*?)<\/a>\s*$/i);
      if (m) {
        const label = m[2].replace(/<[^>]+>/g, "").replace(/\s+/g, " ").trim();
        const parsed = parseSmartLink(m[1], label);
        if (parsed) return [parsed];
      }
    }
    if (!text) return null;
    // Check if clipboard text consists solely of 1..8 HTTP(S) URLs separated by whitespace/newlines
    const tokens = text.split(/\s+/).filter(Boolean);
    if (!tokens.length || tokens.length > 8) return null;
    const out = [];
    for (const tok of tokens) {
      if (!/^https?:\/\/[^\s<>"]+$/i.test(tok)) return null;
      const parsed = parseSmartLink(tok);
      if (!parsed) return null;
      out.push(parsed);
    }
    return out;
  }
  function cursorInsideBackticks(ta) {
    if (!ta) return false;
    const before = ta.value.slice(0, ta.selectionStart || 0);
    const fences = (before.match(/```/g) || []).length;
    if (fences % 2 === 1) return true;
    const lineStart = before.lastIndexOf("\n") + 1;
    const ticks = (before.slice(lineStart).match(/`/g) || []).length;
    return ticks % 2 === 1;
  }

  function bindFiles(form, machine) {
    const box = $(".files", form), picker = $('input[type="file"]', form);
    form._files = [];
    form._links = [];
    form._machine = machine;
    const ta = $("textarea", form);
    const origPlaceholder = ta?.placeholder || "";
    const draw = () => {
      const hasAny = (form._links.length + form._files.length) > 0;
      box.hidden = !hasAny;
      const linksHTML = form._links.map((l, i) => `<span class="file link-chip" title="${esc(l.url)}">`
        + `<a class="lc-open" href="${esc(l.url)}" target="_blank" rel="noopener noreferrer">`
        + `<span class="lc-ico">${LINK_ICONS[l.kind] || LINK_ICONS.web}</span>`
        + `<span class="lc-body"><span class="lc-title">${esc(l.title)}</span><span class="lc-host">${esc(l.host)}</span></span>`
        + `${LINK_ICONS.ext}</a>`
        + `<button type="button" class="lc-as-txt" data-link-txt="${i}" title="转为输入框纯文本">T</button>`
        + `<button type="button" data-rm-link="${i}" title="移除链接">×</button></span>`).join("");
      const filesHTML = form._files.map((f, i) => `<span class="file ${f.err ? "err" : f.path ? "" : "busy"}" title="${esc(f.err || f.path || "上传中…")}">
        ${f.thumb ? `<img src="${f.thumb}" alt="">` : `<svg viewBox="0 0 24 24"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/></svg>`}
        <span class="fn">${esc(f.name)}</span><span class="fs">${f.err ? "失败" : f.path ? fmtSize(f.size) : "上传中"}</span>
        <button type="button" data-rm="${i}" title="移除">×</button></span>`).join("");
      box.innerHTML = linksHTML + filesHTML;
      if (ta && !ta.disabled && origPlaceholder) {
        if (form._links.length && !ta.value) {
          ta.placeholder = "输入对链接的指令说明，或直接回车发送…";
        } else if (ta.placeholder === "输入对链接的指令说明，或直接回车发送…") {
          ta.placeholder = origPlaceholder;
        }
      }
      syncComposerBtn(form);
    };
    const addLinks = (items) => {
      let added = false;
      for (const item of items) {
        if (form._links.some((x) => x.url === item.url)) continue;
        form._links.push(item);
        added = true;
        unfurlLinkTitle(item, draw);
      }
      if (added) draw();
      return added;
    };
    const add = (list) => {
      const taVal = ta?.value || "";
      for (const file of list) {
        const f = { name: file.name || "粘贴的图片.png", size: file.size, rawFile: file, thumb: file.type.startsWith("image/") ? URL.createObjectURL(file) : "" };
        const m = machine(taVal);
        f.machine = m;
        f.done = uploadFileToMachine(file, f.name, m).then((p) => { f.path = p; })
          .catch((err) => { f.err = err.message; toast(`${f.name}：${err.message}`, "attn"); }).finally(draw);
        form._files.push(f);
      }
      draw();
    };
    $(".attach", form).addEventListener("click", () => picker.click());
    picker.addEventListener("change", () => { add([...picker.files]); picker.value = ""; });
    box.addEventListener("click", (e) => {
      const txtIdx = e.target.closest("[data-link-txt]")?.dataset.linkTxt;
      if (txtIdx != null) {
        const [lnk] = form._links.splice(+txtIdx, 1);
        if (lnk && ta) {
          const s = ta.selectionStart ?? ta.value.length;
          const ePos = ta.selectionEnd ?? ta.value.length;
          const needLead = s > 0 && !/\s$/.test(ta.value.slice(0, s)) ? " " : "";
          const ins = needLead + lnk.url;
          ta.setRangeText(ins, s, ePos, "end");
          ta.dispatchEvent(new Event("input"));
          ta.focus();
        }
        draw();
        return;
      }
      const li = e.target.closest("[data-rm-link]")?.dataset.rmLink;
      if (li != null) {
        form._links.splice(+li, 1);
        draw();
        return;
      }
      const i = e.target.closest("[data-rm]")?.dataset.rm;
      if (i == null) return;
      const [f] = form._files.splice(+i, 1);
      if (f?.thumb) URL.revokeObjectURL(f.thumb);
      draw();
    });
    ta.addEventListener("paste", (e) => {
      const files = [...(e.clipboardData?.files || [])];
      if (files.length) { e.preventDefault(); add(files); return; }
      if (cursorInsideBackticks(ta)) return;
      const links = extractClipboardStandaloneLinks(e.clipboardData);
      if (!links || !links.length) return;
      // Selected text + single URL -> wrap selection into Markdown link `[selected](url)`!
      const selStart = ta.selectionStart ?? 0, selEnd = ta.selectionEnd ?? 0;
      if (selEnd > selStart && links.length === 1) {
        const selected = ta.value.slice(selStart, selEnd).trim();
        if (selected && !/^https?:\/\//i.test(selected)) {
          e.preventDefault();
          ta.setRangeText(`[${selected}](${links[0].url})`, selStart, selEnd, "end");
          ta.dispatchEvent(new Event("input"));
          syncComposerBtn(form);
          return;
        }
      }
      e.preventDefault();
      addLinks(links);
    });
    form.addEventListener("dragover", (e) => {
      if (e.dataTransfer?.types?.includes("Files") || e.dataTransfer?.types?.includes("text/uri-list")) {
        e.preventDefault(); form.classList.add("drop");
      }
    });
    form.addEventListener("dragleave", () => form.classList.remove("drop"));
    form.addEventListener("drop", (e) => {
      form.classList.remove("drop");
      if (e.dataTransfer?.files?.length) {
        e.preventDefault(); add([...e.dataTransfer.files]); return;
      }
      const uriList = (e.dataTransfer?.getData("text/uri-list") || "").split(/\r?\n/).map((s) => s.trim()).filter((s) => s && !s.startsWith("#"));
      const parsed = uriList.map((u) => parseSmartLink(u)).filter(Boolean);
      if (parsed.length) {
        e.preventDefault();
        addLinks(parsed);
      }
    });
    form._drawFiles = draw;
  }
  async function withFiles(files, links, text, desiredM) {
    let out = text.trim();
    if (links.length) {
      const linkLines = links.map((l) => (l.title && !l.isFallback) ? `- [${l.title}](${l.url})` : `- ${l.url}`).join("\n");
      out = (out ? out + "\n\n" : "") + "参考链接：\n" + linkLines;
    }
    if (!files.length) return out;
    await Promise.all(files.map((f) => f.done));
    if (files.some((f) => f.err)) throw new Error("有文件没传上去，移除后再发");
    if (desiredM !== undefined) {
      await Promise.all(files.map(async (f) => {
        if (f.rawFile && f.machine !== desiredM) {
          f.path = await uploadFileToMachine(f.rawFile, f.name, desiredM);
          f.machine = desiredM;
        }
      }));
    }
    return (out ? out + "\n\n" : "") + "附件：\n" + files.map((f) => f.path).join("\n");
  }
  // Images a Collie or agent message points at (including Markdown file links)
  // show as compact thumbnails under the message, without duplicating inline [image:...].
  const IMG_PATH = /(?:^|[\s(（`"'：:])(?:file:\/\/\/?)?((?:~[\\/]|\/|[A-Za-z]:[\\/])[^\s`"'()（）<>\]]*\.(?:png|jpe?g|gif|webp|svg|bmp))(?=$|[\s)）`"'，。,;；#\]])/gim;
  const IMG_ANGLE = /<(?:file:\/\/\/?)?((?:~[\\/]|\/|[A-Za-z]:[\\/])[^>#\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp))(?:#[^>\r\n]*)?>/gi;
  function imagesIn(t) {
    const cleaned = String(t || "").replace(IMG_RUN, "")
      .replace(/!\[[^\]\n]*\]\(<[^>\r\n]+>\)/g, "")
      .replace(/!\[[^\]\n]*\]\([^)\n]+\)/g, "");
    const rawList = [
      ...[...cleaned.matchAll(IMG_ANGLE)].map((m) => m[1]),
      ...[...cleaned.matchAll(IMG_PATH)].map((m) => m[1]),
    ];
    const ps = [...new Set(rawList.map((raw) => {
      let p = raw;
      try { p = decodeURI(p); } catch {}
      return p;
    }))].slice(0, 6);
    return ps.length ? `<span class="thumbs">${ps.map((p) => thumbBtn(p)).join("")}</span>` : "";
  }
  // Markdown as one plain line, for quotes: no marks, list dashes or breaks.
  const plainLine = (t) => (t || "").split("\n").map((l) => l.replace(/^\s*(?:[-*+]|\d+\.|#+|>)\s+/, "").trim()).filter(Boolean).join(" ")
    .replace(/\*\*|__|`/g, "").replace(/\[([^\]]*)\]\([^)]*\)/g, "$1");
  // A user message's attachments & links: links as sleek cards/pills, images as thumbnails, files by name.
  function renderUserLinkCardHTML(lnk) {
    return `<a class="u-link-card" href="${esc(lnk.url)}" target="_blank" rel="noopener noreferrer" title="${esc(lnk.url)}">`
      + `<span class="lc-ico">${LINK_ICONS[lnk.kind] || LINK_ICONS.web}</span>`
      + `<span class="lc-body"><span class="lc-title">${esc(lnk.title)}</span><span class="lc-host">${esc(lnk.host)}</span></span>`
      + `${LINK_ICONS.ext}</a>`;
  }
  function applyRoleChipsToUserProse(str, hold) {
    if (!str || !str.includes("@") || typeof findRoleMentionRanges !== "function") return str;
    const codeRe = /```[\s\S]*?(?:```|$)|`[^`\n]+`/g;
    let out = "";
    let last = 0;
    const transformPlain = (seg) => {
      const ranges = findRoleMentionRanges(seg);
      if (!ranges.length) return seg;
      let res = "";
      let cur = 0;
      for (const r of ranges) {
        if (r.start > cur) res += seg.slice(cur, r.start);
        res += hold(`<span class="rm-chip">${esc(r.text)}</span>`);
        cur = r.end;
      }
      if (cur < seg.length) res += seg.slice(cur);
      return res;
    };
    let m;
    while ((m = codeRe.exec(str)) !== null) {
      if (m.index > last) out += transformPlain(str.slice(last, m.index));
      out += m[0];
      last = m.index + m[0].length;
    }
    if (last < str.length) out += transformPlain(str.slice(last));
    return out;
  }
  function formatUserProseWithLinks(rawBody, cardLinks, opts = {}) {
    if (!rawBody) return "";
    const keptLines = [];
    for (const line of rawBody.split("\n")) {
      const trimmed = line.trim();
      if (/^https?:\/\/[^\s<>"]+$/i.test(trimmed)) {
        const p = parseSmartLink(trimmed);
        if (p) {
          if (!cardLinks.some((x) => x.url === p.url)) cardLinks.push(p);
          continue;
        }
      }
      keptLines.push(line);
    }
    const joined = keptLines.join("\n").trim();
    if (!joined) return "";
    // Linkify `[label](https://...)`, inline `https://...`, and LaTeX math inside escaped user prose
    const tokens = [];
    const hold = (h) => `\u0002${tokens.push(h) - 1}\u0002`;
    let processed = MATH.extractMathSegments(
      joined.replace(/[\u0000\u0002\u0003\u0004]/g, ""),
      (html) => tokens.push(html) - 1,
      (html) => tokens.push(html) - 1,
      ""
    ).replace(/\u0000(\d+)\u0000/g, "\u0002$1\u0002").replace(/\u0003(\d+)\u0003/g, "\u0002$1\u0002");
    processed = processed
      .replace(/\[([^\]\n]+)\]\((https?:\/\/[^)\s"]+)\)/g, (_, label, u) => {
        const p = parseSmartLink(u, label);
        const ico = p ? (LINK_ICONS[p.kind] || LINK_ICONS.web) : LINK_ICONS.web;
        return hold(`<a class="u-url-pill" href="${esc(u)}" target="_blank" rel="noopener noreferrer" title="${esc(u)}">${ico}<span>${esc(label)}</span>${LINK_ICONS.ext}</a>`);
      })
      .replace(/https?:\/\/[^\s<>"，。；：、！？）」』】（「『【]+/g, (raw) => {
        const m = raw.match(/^(.*?)([.,;:!?'`)\]]*)$/);
        const cleanU = m ? m[1] : raw;
        const tail = m ? m[2] : "";
        const p = parseSmartLink(cleanU);
        if (!p) return raw;
        return hold(`<a class="u-url-pill" href="${esc(p.url)}" target="_blank" rel="noopener noreferrer" title="${esc(p.url)}">${LINK_ICONS[p.kind] || LINK_ICONS.web}<span>${esc(p.title)}</span>${LINK_ICONS.ext}</a>`) + tail;
      });
    if (opts.highlightRoles) {
      processed = applyRoleChipsToUserProse(processed, hold);
    }
    processed = withImages(esc(processed));
    return processed.replace(/\u0002(\d+)\u0002/g, (_, idx) => tokens[+idx] || "");
  }
  const expandedUserMsgs = new Set();
  document.addEventListener("click", (ev) => {
    const fb = ev.target.closest("[data-u-fold]");
    if (!fb) return;
    ev.preventDefault();
    const key = fb.dataset.uFold || "";
    const wrap = fb.closest(".u-fold");
    if (!wrap) return;
    const nextOpen = !wrap.classList.contains("expanded");
    if (key) {
      if (nextOpen) expandedUserMsgs.add(key);
      else expandedUserMsgs.delete(key);
    }
    wrap.classList.toggle("expanded", nextOpen);
    const lines = +fb.dataset.lines || 0;
    const sp = fb.querySelector("span");
    if (sp) sp.textContent = nextOpen ? "收起" : `展开全文${lines > 6 ? `（共 ${lines} 行）` : ""}`;
    if (!nextOpen) {
      const rect = wrap.getBoundingClientRect();
      if (rect.top < 70) wrap.scrollIntoView({ block: "nearest", behavior: "smooth" });
    }
  });

  function userText(t, foldKey = "", opts = {}) {
    let body = String(t || "");
    let attPaths = [];
    const attIdx = body.lastIndexOf("附件：\n");
    if (attIdx >= 0) {
      attPaths = [...new Set(body.slice(attIdx + 4).split("\n").map((p) => p.trim()).filter(Boolean))];
      body = body.slice(0, attIdx).trimEnd();
    }
    const cardLinks = [];
    const refIdx = body.lastIndexOf("参考链接：\n");
    if (refIdx >= 0) {
      const refLines = body.slice(refIdx + 6).split("\n").map((l) => l.trim()).filter(Boolean);
      let allValid = refLines.length > 0;
      const parsedRefs = [];
      for (const rl of refLines) {
        const mMd = rl.match(/^-\s*\[([^\]]+)\]\((https?:\/\/[^)\s"]+)\)\s*$/);
        const mRaw = !mMd && rl.match(/^-\s*(https?:\/\/\S+)\s*$/);
        if (mMd) {
          const p = parseSmartLink(mMd[2], mMd[1]);
          if (p) { parsedRefs.push(p); continue; }
        } else if (mRaw) {
          const p = parseSmartLink(mRaw[1]);
          if (p) { parsedRefs.push(p); continue; }
        }
        allValid = false;
        break;
      }
      if (allValid) {
        cardLinks.push(...parsedRefs);
        body = body.slice(0, refIdx).trimEnd();
      }
    }
    const proseHTML = formatUserProseWithLinks(body, cardLinks, opts);
    const lineCount = body ? body.split("\n").length : 0;
    const isLongUser = Boolean(proseHTML && (body.length > 260 || lineCount > 6));
    const effKey = foldKey || `h:${body.length}:${body.slice(0, 24)}`;
    const isOpen = expandedUserMsgs.has(effKey);
    const proseBlock = !proseHTML ? ""
      : isLongUser
        ? `<div class="u-fold${isOpen ? " expanded" : ""}"><div class="u-fold-body u-prose">${proseHTML}</div><button type="button" class="u-fold-btn" data-u-fold="${esc(effKey)}" data-lines="${lineCount}"><svg viewBox="0 0 24 24"><path d="M6 9l6 6 6-6"/></svg><span>${isOpen ? "收起" : `展开全文${lineCount > 6 ? `（共 ${lineCount} 行）` : ""}`}</span></button></div>`
        : `<div class="u-prose">${proseHTML}</div>`;
    const imgs = attPaths.filter((p) => IMG_EXT.test(p)), rest = attPaths.filter((p) => !IMG_EXT.test(p));
    const name = (p) => p.split(/[\\/]/).pop().replace(/^[0-9a-f]{6}-/, "");
    return proseBlock
      + (cardLinks.length ? `<div class="user-links${proseHTML ? " has-text" : ""}">${cardLinks.map(renderUserLinkCardHTML).join("")}</div>` : "")
      + (imgs.length ? `<span class="thumbs">${imgs.map((p) => thumbBtn(p)).join("")}</span>` : "")
      + (rest.length ? `<span class="att">${rest.map((p) => `<span>📎 ${esc(name(p))}</span>`).join("")}</span>` : "");
  }

  async function doInterruptForm(form) {
    if (!form) return;
    if (form.id === "super-composer") {
      form._sending = false;
      syncComposerBtn(form);
      await api("/api/super/router/interrupt", { body: {} });
      toast("已中止 Collie 当前处理");
      return;
    }
    if (form.id === "x-composer") {
      if (!extCur || extCur.startsWith("h:")) return;
      form._abortRequested = true;
      form._sending = false;
      const cur = ext.find((x) => x.id === extCur);
      if (cur) { cur.status = "idle"; cur.live = false; renderExt(); renderExtHead(); }
      syncComposerBtn(form);
      await api(`/api/external/${encodeURIComponent(extCur)}/interrupt`, { body: {} });
      toast("已中止当前任务");
      setTimeout(() => loadExternal().catch(() => {}), 800);
      return;
    }
    if (form.id === "composer") {
      if (!current) return;
      form._sending = false;
      syncComposerBtn(form);
      await api(paneURL(current, "interrupt"), { body: {} });
      toast("已中止当前任务");
    }
  }

  // Single bottom-right button state machine (Codex App / ChatGPT style):
  // - Running & input box empty  -> crisp Stop square (■)
  // - Input box has text/files   -> Send arrow (↑) so user can steer/interrupt with a new prompt
  // - Idle & input box empty     -> subdued disabled Send arrow (↑)
  function syncComposerBtn(form) {
    if (!form) return;
    const btn = $(".send", form), input = $("textarea", form);
    if (!btn || !input) return;
    const hasFiles = Boolean(((form._files?.length || 0) + (form._links?.length || 0)) > 0);
    const hasDraft = Boolean(input.value.trim()) || hasFiles;
    const canInput = !input.disabled;

    let running = Boolean(form._sending);
    let rawShellReady = false;
    if (form.id === "super-composer") {
      if (form._sending) {
        btn.classList.remove("is-stop");
        btn.type = "submit";
        btn.disabled = true;
        btn.title = "正在发送";
        return;
      }
      if (sup.router?.alive && (sup.router.status === "working" || sup.router.status === "starting")) running = true;
    } else if (form.id === "x-composer") {
      if (!running && extCur && !extCur.startsWith("h:")) {
        const e = ext.find((x) => x.id === extCur);
        if (e && extOnline(e) && e.live && e.status === "working" && (e.can_send || e.pid > 0 || e.kind === "agy")) {
          running = true;
        }
      }
    } else if (form.id === "composer") {
      const v = find(current);
      rawShellReady = Boolean(v && !v.is_agent);
      if ((v && (v.status === "working" || v.status === "starting")) || lastLive?.status === "working") {
        running = true;
      }
    }

    if (running && !hasDraft && !form._sending) {
      btn.classList.add("is-stop");
      btn.type = "button";
      btn.disabled = Boolean(form._interrupting);
      btn.title = "中止当前任务";
    } else {
      btn.classList.remove("is-stop");
      btn.type = "submit";
      btn.disabled = !canInput || Boolean(form._sending) || (!hasDraft && !rawShellReady);
      btn.title = running && hasDraft ? "发送补充指令（插话）" : "发送";
    }
  }

  function bindComposer(form, input, send, machine) {
    if (machine) bindFiles(form, machine);
    const sendBtn = $(".send", form);
    sendBtn?.addEventListener("mousedown", (ev) => {
      if (sendBtn.classList.contains("is-stop")) ev.preventDefault();
    });
    sendBtn?.addEventListener("click", async (ev) => {
      if (!sendBtn.classList.contains("is-stop")) return;
      ev.preventDefault();
      ev.stopPropagation();
      if (form._interrupting) return;
      form._interrupting = true;
      syncComposerBtn(form);
      try { await doInterruptForm(form); }
      catch (err) { toast(err.message, "attn"); }
      finally { form._interrupting = false; syncComposerBtn(form); }
    });

    const submitNow = async () => {
      if (form._sending || input.disabled || input._composing) return;
      const hasFiles = Boolean(((form._files?.length || 0) + (form._links?.length || 0)) > 0);
      const rawShell = form.id === "composer" && Boolean(find(current) && !find(current).is_agent);
      const rawDraft = input.value;
      if (!rawDraft.trim() && !hasFiles && !rawShell) return;

      // Detach the submitted batch before the first await. New chips belong
      // to the next draft, even while uploads or the receipt are outstanding.
      form._sending = true;
      form._abortRequested = false;
      const files = form._files?.splice(0) || [];
      const links = form._links?.splice(0) || [];
      const desiredM = files.length ? form._machine?.(rawDraft) : undefined;
      input.value = "";
      const draft = input === superInputEl ? takeSuperDraft() : null;
      form._drawFiles?.();
      grow(input);
      syncComposerBtn(form);

      const preparing = form.id === "super-composer" && hasFiles ? $("#super-preparing") : null;
      if (preparing) preparing.hidden = false;
      try {
        const text = await withFiles(files, links, rawDraft, desiredM);
        if (preparing) preparing.hidden = true;
        await send(text, draft);
        for (const f of files) if (f.thumb) URL.revokeObjectURL(f.thumb);
        if (form._abortRequested && form.id === "x-composer" && extCur && !extCur.startsWith("h:")) {
          api(`/api/external/${encodeURIComponent(extCur)}/interrupt`, { body: {} }).catch(() => {});
        }
      } catch (err) {
        form._files?.unshift(...files);
        form._links?.unshift(...links);
        form._drawFiles?.();
        if (draft ? draftUntouched(draft) : !input.value) {
          input.value = rawDraft;
          if (draft) setReply(draft.re, { focus: false });
          grow(input);
        }
        toast(err.message, "attn");
      } finally {
        if (preparing) preparing.hidden = true;
        form._sending = false;
        syncComposerBtn(form);
      }
    };

    input.addEventListener("input", () => { grow(input); syncComposerBtn(form); });
    input.addEventListener("keydown", (e) => {
      if (e.defaultPrevented) return;
      if (e.key !== "Enter" || e.shiftKey || input._composing || e.isComposing || e.keyCode === 229) return;
      const mod = e.metaKey || e.ctrlKey;
      // "mod": Enter makes a new line and ⌘/Ctrl+Enter sends.
      if (prefs.sendKey() === "mod" ? mod : !mod) {
        e.preventDefault();
        submitNow();
      }
    });
    form._submit = submitNow;
    form.addEventListener("submit", (e) => {
      e.preventDefault();
      submitNow();
    });
    syncComposerBtn(form);
  }

  bindComposer($("#composer"), $("#input"), async (text) => {
    if (!current) return;
    let v = find(current);
    if (!v) {
      // The page may be behind (e.g. the hub restarted); look again before giving up.
      try { await readSnapshot("state"); renderSide(); } catch {}
      v = find(current) || { pane_id: current, is_agent: false };
    }
    if (!text.trim()) { sendKeys(["enter"]); return; }
    const th = $("#thread");
    if (v.is_agent) addPendingThreadMsg(th, text);
    try {
      if (v.is_agent) await api(`/api/agents/${encodeURIComponent(current)}/prompt`, { body: { text } });
      else await api(paneURL(current, "text"), { body: { text, enter: true } });
    } catch (err) {
      if (v.is_agent) removePendingThreadMsg(th, text);
      throw new Error(err.message.includes("blocked") ? "agent 正在等你确认，先处理上面的确认卡片" : err.message);
    }
  }, () => (current || "").includes("@") ? current.slice(current.lastIndexOf("@") + 1) : "");

  // ───────────────────────────── rename dialog & session lifecycle actions
  const renameDlg = $("#rename-dlg");
  let renameSaveFn = null;
  function openRenameDialog({ title, label, hint, value, onSave }) {
    $("#rename-title").textContent = title || "重命名";
    $("#rename-label").textContent = label || "新名称";
    $("#rename-hint").textContent = hint || "";
    const inp = $("#rename-input");
    inp.value = value || "";
    renameSaveFn = onSave;
    renameDlg.showModal();
    setTimeout(() => { inp.focus(); inp.select(); }, 20);
  }
  $("#rename-form")?.addEventListener("submit", async (e) => {
    if (e.submitter?.value !== "ok") return;
    e.preventDefault();
    const val = $("#rename-input").value.trim();
    if (!val || !renameSaveFn) return;
    try {
      await renameSaveFn(val);
      renameDlg.close();
    } catch (err) { toast(err.message, "attn"); }
  });

  function resolveSessionTarget(token) {
    if (!token) {
      if (view === "pane" && current) token = "p:" + current;
      else if (view === "ext" && extCur) token = extCur.startsWith("h:") ? extCur : "x:" + extCur;
    }
    if (!token) return null;
    if (token.startsWith("p:")) {
      const pid = token.slice(2), v = find(pid);
      if (!v) return null;
      const meta = getSessMeta(v.kind, v.machine, v.session, "p:" + v.pane_id);
      return {
        token, type: "pane", pane_id: v.pane_id, workspace_id: v.workspace_id,
        kind: v.kind, machine: v.machine || "", session: v.session || "", cwd: v.cwd || "",
        title: title(v), name: v.name || "", pinned: !!meta?.pinned, archived: false, activeNow: view === "pane" && current === v.pane_id,
      };
    }
    if (token.startsWith("x:")) {
      const eid = token.slice(2), e = ext.find((x) => x.id === eid);
      if (!e) return null;
      const meta = getSessMeta(e.kind, e.machine, e.session, "x:" + e.id);
      return {
        token, type: "ext", ext_id: e.id,
        kind: e.kind, machine: e.machine || "", session: e.session || "", cwd: e.cwd || "",
        title: extName(e), name: "", pinned: !!meta?.pinned, archived: !!meta?.archived, live: !!e.live, activeNow: view === "ext" && extCur === e.id,
      };
    }
    if (token.startsWith("h:")) {
      const hid = token.slice(2), h = hist.find((x) => x.id === hid);
      if (!h) return null;
      const meta = getSessMeta(h.kind, h.machine, h.session, "h:" + h.id);
      return {
        token, type: "hist", hist_id: h.id,
        kind: h.kind, machine: h.machine || "", session: h.session || "", cwd: h.cwd || "",
        title: histName(h), name: h.name || "", pinned: !!meta?.pinned, archived: !!meta?.archived, activeNow: view === "ext" && extCur === "h:" + h.id,
      };
    }
    return null;
  }

  async function refreshSessionMeta() {
    try { await readSnapshot("state"); } catch {}
    renderSide();
    if (view === "pane") renderHead();
    if (view === "ext") renderExtHead();
  }

  function promptRenameSession(target) {
    if (!target) return;
    openRenameDialog({
      title: "重命名会话",
      label: "会话标题",
      hint: "自定义标题在会话运行、归档与后续继续对话时都会保留。",
      value: target.title || "",
      onSave: async (newTitle) => {
        await api("/api/sessions/rename", { body: {
          pane_id: target.pane_id || "", workspace_id: target.workspace_id || "",
          ext_id: target.ext_id || "", hist_id: target.hist_id || "",
          kind: target.kind || "", machine: target.machine || "", session: target.session || "",
          title: newTitle,
        } });
        await refreshSessionMeta();
        toast("已重命名");
      },
    });
  }

  async function togglePinSession(target) {
    if (!target) return;
    const nextPin = !target.pinned;
    await api("/api/sessions/pin", { body: {
      key: target.token || "",
      pane_id: target.pane_id || "", ext_id: target.ext_id || "", hist_id: target.hist_id || "",
      kind: target.kind || "", machine: target.machine || "", session: target.session || "",
      pinned: nextPin,
    } });
    await refreshSessionMeta();
    toast(nextPin ? "已置顶到独立会话顶部" : "已取消置顶");
  }

  async function toggleArchiveSession(target) {
    if (!target) return;
    const nextArch = !target.archived;
    if (target.type === "pane" && nextArch && !confirm(`归档「${target.title}」？\n\n如果它正在运行，会先安全结束当前进程并移入侧边栏底部的「已归档」，随时可点击恢复对话。`)) return;
    await api("/api/sessions/archive", { body: {
      pane_id: target.pane_id || "", workspace_id: target.workspace_id || "",
      ext_id: target.ext_id || "", hist_id: target.hist_id || "",
      kind: target.kind || "", machine: target.machine || "", session: target.session || "",
      cwd: target.cwd || "", title: target.title || "", name: target.name || "",
      archived: nextArch,
    } });
    if (target.type === "pane" && nextArch) {
      await loadHistory(true);
      if (target.activeNow) location.hash = "#/collie";
    }
    await refreshSessionMeta();
    toast(nextArch ? "已归档到侧边栏底部" : "已移出归档");
  }

  async function removeSession(target) {
    if (!target) return;
    if (!confirm(`删除会话「${target.title}」？${target.type === "pane" ? "\n\n当前正在运行的会话将被关闭并从列表中移除。" : "\n\n该会话将从列表中移除。"}`)) return;
    await api("/api/sessions/delete", { body: {
      pane_id: target.pane_id || "", workspace_id: target.workspace_id || "",
      ext_id: target.ext_id || "", hist_id: target.hist_id || "",
      kind: target.kind || "", machine: target.machine || "", session: target.session || "",
    } });
    if (target.ext_id) { cancelList("ext"); ext = ext.filter((x) => x.id !== target.ext_id); }
    if (target.hist_id) { cancelList("hist"); hist = hist.filter((x) => x.id !== target.hist_id); histHash = ""; }
    await refreshSessionMeta();
    if (target.activeNow) location.hash = "#/collie";
    toast("已删除会话");
  }

  // Session-to-project assignment dialog
  const sessProjDlg = $("#sess-proj-dlg"), sessProjSel = $("#sess-proj-sel");
  let sessProjTarget = null;
  function openAssignSessionProject(target) {
    if (!target || !sessProjDlg) return;
    const mProjs = (state.projects || []).filter((p) => (p.machine || "") === (target.machine || ""));
    if (!mProjs.length) {
      toast(`${machineName(target.machine)} 还没有创建项目，可先点击左侧「新建项目」`);
      return;
    }
    sessProjTarget = target;
    $("#sess-proj-label").textContent = `将会话「${target.title}」归属到：`;
    const meta = getSessMeta(target.kind, target.machine, target.session, target.token);
    const curProj = projectOfSession(target.kind, target.machine, target.session, target.cwd, target.token);
    const curVal = meta?.project_id || curProj?.id || "-";
    sessProjSel.innerHTML = `<option value="-" data-sub="从项目分组中移出，显示在下方独立会话列表中" ${curVal === "-" ? "selected" : ""}>不归属项目（独立会话）</option>`
      + `<option value="" data-sub="根据工作目录自动归入匹配的项目" ${curVal === "" ? "selected" : ""}>自动按目录匹配</option>`
      + mProjs.map((p) => `<option value="${esc(p.id)}" data-sub="${esc(tilde(p.cwd))}" ${curVal === p.id ? "selected" : ""}>${esc(p.name)}</option>`).join("");
    enhance(sessProjSel);
    syncPick(sessProjSel);
    sessProjDlg.showModal();
  }
  $("#sess-proj-form")?.addEventListener("submit", async (e) => {
    if (e.submitter?.value !== "ok" || !sessProjTarget) return;
    e.preventDefault();
    const target = sessProjTarget;
    const pid = sessProjSel.value;
    try {
      await api("/api/sessions/project", { body: {
        key: target.token || "",
        pane_id: target.pane_id || "", ext_id: target.ext_id || "", hist_id: target.hist_id || "",
        kind: target.kind || "", machine: target.machine || "", session: target.session || "",
        project_id: pid,
      } });
      sessProjDlg.close();
      await refreshSessionMeta();
      toast(pid === "-" ? "已移出项目" : pid ? "已归属到项目" : "已恢复自动匹配");
    } catch (err) { toast(err.message, "attn"); }
  });

  async function removeProject(proj) {
    if (!proj) return;
    if (!confirm(`移除项目「${proj.name}」？\n\n仅从侧栏顶部移除该项目分组，项目目录下的文件与已有对话记录都会保留。`)) return;
    await api(`/api/projects/${encodeURIComponent(proj.id)}/delete`, { method: "POST", body: {} });
    await refreshSessionMeta();
    toast("已移除项目");
  }

  $("#btn-sync-projects")?.addEventListener("click", async (ev) => {
    const btn = ev.currentTarget;
    if (btn.classList.contains("spinning")) return;
    btn.classList.add("spinning");
    try {
      const r = await api("/api/projects/sync", { method: "POST", body: {} });
      await refreshSessionMeta();
      toast(r.added > 0 ? `已从宿主机同步 ${r.added} 个新项目` : "宿主机项目已是最新");
    } catch (err) {
      toast(err.message, "attn");
    } finally {
      btn.classList.remove("spinning");
    }
  });

  // Floating sidebar session & project context menus
  const sessPopMenu = $("#sess-pop-menu"), projPopMenu = $("#proj-pop-menu");
  let sessPopToken = null, sessPopBtn = null;
  let projPopId = null, projPopBtn = null;
  function closeSessPop() {
    if (sessPopMenu) sessPopMenu.hidden = true;
    sessPopBtn?.classList.remove("open");
    sessPopBtn = null; sessPopToken = null;
  }
  function closeProjPop() {
    if (projPopMenu) projPopMenu.hidden = true;
    projPopBtn?.classList.remove("open");
    projPopBtn = null; projPopId = null;
  }
  function closeSideMenus() { closeSessPop(); closeProjPop(); }

  document.addEventListener("click", (e) => {
    const openLaunchBtn = e.target.closest("[data-open-launch]");
    if (openLaunchBtn) {
      e.preventDefault();
      openLauncher({ mode: openLaunchBtn.dataset.openLaunch === "project" ? "project" : "session" });
      return;
    }
    const projNewBtn = e.target.closest("[data-proj-new]");
    if (projNewBtn) {
      e.preventDefault(); e.stopPropagation();
      const proj = (state.projects || []).find((p) => p.id === projNewBtn.dataset.projNew);
      if (proj) openLauncher({ mode: "project-session", project: proj });
      return;
    }
    const pb = e.target.closest("[data-pmenu]");
    if (pb) {
      e.preventDefault(); e.stopPropagation();
      $$(".menu").forEach((m) => { if (m !== projPopMenu) m.hidden = true; });
      closeSessPop();
      if (projPopBtn === pb && !projPopMenu.hidden) { closeProjPop(); return; }
      closeProjPop();
      projPopId = pb.dataset.pmenu;
      projPopBtn = pb; pb.classList.add("open");
      projPopMenu.hidden = false;
      const r = pb.getBoundingClientRect();
      projPopMenu.style.left = Math.min(innerWidth - 172, Math.max(8, r.right - 144)) + "px";
      projPopMenu.style.top = (r.bottom + 130 > innerHeight ? Math.max(8, r.top - 120) : r.bottom + 4) + "px";
      return;
    }
    const pact = e.target.closest("#proj-pop-menu [data-pact]")?.dataset.pact;
    if (pact) {
      const proj = (state.projects || []).find((p) => p.id === projPopId);
      closeProjPop();
      if (proj) {
        if (pact === "new-sess") openLauncher({ mode: "project-session", project: proj });
        if (pact === "edit") openLauncher({ mode: "project", editProject: proj });
        if (pact === "delete") removeProject(proj).catch((err) => toast(err.message, "attn"));
      }
      return;
    }
    const projToggle = e.target.closest("[data-proj-toggle]");
    if (projToggle && !e.target.closest("button")) {
      const pid = projToggle.dataset.projToggle;
      const node = projToggle.closest(".proj-node");
      const nextOpen = !node?.classList.contains("open");
      setProjOpen(pid, nextOpen);
      renderSessions();
      if (nextOpen) resumeSideSelection(projectScope(pid));
      return;
    }
    const spBtn = e.target.closest("[data-spin]");
    if (spBtn) {
      e.preventDefault(); e.stopPropagation();
      const target = resolveSessionTarget(spBtn.dataset.spin);
      if (target) togglePinSession(target).catch((err) => toast(err.message, "attn"));
      return;
    }
    const mb = e.target.closest("[data-smenu]");
    if (mb) {
      e.preventDefault(); e.stopPropagation();
      $$(".menu").forEach((m) => { if (m !== sessPopMenu) m.hidden = true; });
      closeProjPop();
      if (sessPopBtn === mb && !sessPopMenu.hidden) { closeSessPop(); return; }
      closeSessPop();
      const target = resolveSessionTarget(mb.dataset.smenu);
      if (!target) return;
      sessPopToken = mb.dataset.smenu;
      sessPopBtn = mb; mb.classList.add("open");
      $("#spm-archive").textContent = target.archived ? "移出归档" : "归档会话";
      const curP = projectOfSession(target.kind, target.machine, target.session, target.cwd, target.token);
      const spmPin = $("#spm-pin");
      if (spmPin) {
        spmPin.hidden = Boolean(curP || target.archived);
        spmPin.textContent = target.pinned ? "取消置顶" : "置顶会话";
      }
      const spmProj = $("#spm-project");
      if (spmProj) {
        spmProj.textContent = curP ? "更改 / 移出项目…" : "归属到项目…";
      }
      sessPopMenu.hidden = false;
      const r = mb.getBoundingClientRect();
      const left = Math.min(innerWidth - 176, Math.max(8, r.right - 148));
      const top = r.bottom + 195 > innerHeight ? Math.max(8, r.top - 180) : r.bottom + 4;
      sessPopMenu.style.left = left + "px";
      sessPopMenu.style.top = top + "px";
      return;
    }
    const sact = e.target.closest("#sess-pop-menu [data-sact]")?.dataset.sact;
    if (sact) {
      const target = resolveSessionTarget(sessPopToken);
      closeSessPop();
      if (sact === "pin") togglePinSession(target).catch((err) => toast(err.message, "attn"));
      if (sact === "rename") promptRenameSession(target);
      if (sact === "project") openAssignSessionProject(target);
      if (sact === "archive") toggleArchiveSession(target).catch((err) => toast(err.message, "attn"));
      if (sact === "delete") removeSession(target).catch((err) => toast(err.message, "attn"));
      return;
    }
    closeSideMenus();
    const opener = e.target.closest("[data-menu]");
    $$(".menu:not(#sess-pop-menu):not(#proj-pop-menu)").forEach((m) => { if (!opener || m.id !== opener.dataset.menu) m.hidden = true; });
    if (opener) { const m = $("#" + opener.dataset.menu); m.hidden = !m.hidden; }
  });
  $(".side-scroll")?.addEventListener("scroll", closeSideMenus, { passive: true });

  document.addEventListener("click", async (e) => {
    const act = e.target.closest("[data-act]")?.dataset.act;
    if (!act) return;
    try {
      if (act === "interrupt") {
        if (!current) return;
        await api(paneURL(current, "interrupt"), { body: {} });
        toast("已中止当前任务");
      }
      if (act === "interrupt-ext") {
        if (!extCur || extCur.startsWith("h:")) return;
        await api(`/api/external/${encodeURIComponent(extCur)}/interrupt`, { body: {} });
        const cur = ext.find((x) => x.id === extCur);
        if (cur) { cur.status = "idle"; cur.live = false; renderExt(); renderExtHead(); }
        toast("已中止当前任务");
        setTimeout(() => loadExternal().catch(() => {}), 800);
      }
      if (act === "interrupt-router") {
        await api("/api/super/router/interrupt", { body: {} });
        toast("已中止 Collie 当前处理");
      }
      if (act === "sess-rename") promptRenameSession(resolveSessionTarget());
      if (act === "sess-project") openAssignSessionProject(resolveSessionTarget());
      if (act === "sess-archive") await toggleArchiveSession(resolveSessionTarget());
      if (act === "sess-delete") await removeSession(resolveSessionTarget());
      if (act === "router-cfg") {
        if (view !== "collie") location.hash = "#/collie";
        toggleRouterPop(true);
      }
      if (act === "router-restart") {
        if (!confirm("重启 Collie？它会读自己的记忆恢复上下文，排队的消息不会丢。")) return;
        await api("/api/super/router/restart", { method: "POST", body: {} });
        toast("Collie 正在重启");
      }
      if (act === "pause") {
        const cur = (await api("/api/super/settings")).settings;
        await api("/api/super/settings", { body: { settings: { ...cur, paused: !cur.paused } } });
        toast(cur.paused ? "已恢复投递" : "已暂停投递");
      }
      if (act === "trace" || act === "eval") location.hash = "#/eval";
      if (act === "settings") { settingsTab = "collie"; store.set("settingsTab", "collie"); location.hash = "#/settings"; if (view === "settings") openPanel("settings"); }
    } catch (err) { toast(err.message, "attn"); }
  });

  // ───────────────────────────── launcher (Project / Project-Session / Standalone Session + File Tree)
  const sheet = $("#launch");
  const cwdInput = $("#l-cwd");
  const nameInput = $("#l-name");
  const projNameInput = $("#l-proj-name");
  let nameTouched = false, projNameTouched = false;
  let launchMode = "session"; // "session" | "project" | "project-session"
  let activeLaunchProj = null;
  let editingProj = null;
  let projSubdirOpen = false;

  function suggestProjectNameFromCwd(p) {
    if (projNameTouched && projNameInput.value.trim()) return;
    const s = cleanPath(p || "").replace(/[\\/]+$/, "");
    if (!s || s === "~" || s === "/") { projNameInput.value = "主目录"; return; }
    if (/^[A-Za-z]:$/.test(s)) { projNameInput.value = s.toUpperCase(); return; }
    projNameInput.value = s.split(/[\\/]/).pop() || s;
  }

  function suggestName() {
    if (!nameTouched) nameInput.value = "";
    fillLaunchModels();
  }
  let launchSeq = 0;
  async function fillLaunchModels(presetModel, presetEffort) {
    const seq = ++launchSeq, kind = $("input[name=kind]:checked")?.value;
    const mSel = $("#l-model");
    const keep = { model: mSel.value, effort: $("#l-effort").value, key: mSel._key };
    const info = await modelsFor(kind, pickMachine);
    if (seq !== launchSeq) return;
    const same = presetModel === undefined && keep.key === kind + "@" + pickMachine;
    const mem = getSavedModel(kind, pickMachine);
    mSel._key = kind + "@" + pickMachine;
    const list = [...(info.models || [])];
    const { model: wantModel, effort: wantEffort } = modelChoice(info,
      presetModel !== undefined ? presetModel : same ? keep.model : (mem?.model || ""),
      presetEffort !== undefined ? presetEffort : same ? keep.effort : (mem?.effort || ""));
    mSel._modelInfo = info;
    if (wantModel && !list.some((m) => m.id === wantModel)) list.unshift({ id: wantModel });
    const def = info.default ? info.default.split("/").pop() : "";
    mSel.innerHTML = `<option value="" data-short="默认模型" data-sub="${esc(info.default ? "现在是 " + info.default : "agent 自己的设置")}">默认${def ? "（" + esc(def) + "）" : ""}</option>` +
      list.map((m) => `<option value="${esc(m.id)}" data-sub="${esc(m.label && m.label !== m.id ? m.id : "")}">${esc(m.label || m.id)}</option>`).join("");
    mSel.value = wantModel && list.some((m) => m.id === wantModel) ? wantModel : "";
    fillLaunchEfforts(info, wantEffort);
    syncPick(mSel);
  }
  function fillLaunchEfforts(info, want) {
    const eSel = $("#l-effort");
    const effs = effortsFor(info, $("#l-model").value);
    const defE = effs.includes(info.default_effort) ? info.default_effort : "";
    eSel.innerHTML = `<option value="" data-short="思考 · ${esc(EFFORT_LABEL[defE] || defE || "默认")}">默认（${esc(EFFORT_LABEL[defE] || defE || "agent 自己定")}）</option>` +
      effs.map((e) => `<option value="${esc(e)}" data-short="思考 · ${esc(EFFORT_LABEL[e] || e)}">${esc(EFFORT_LABEL[e] || e)}</option>`).join("");
    eSel.value = effs.includes(want) ? want : "";
    eSel.hidden = effs.length === 0;
    syncPick(eSel);
  }
  $("#l-model").addEventListener("change", () => {
    const kind = $("input[name=kind]:checked").value;
    fillLaunchEfforts($("#l-model")._modelInfo || {}, $("#l-effort").value);
    saveLastModel(kind, pickMachine, $("#l-model").value, $("#l-effort").value);
  });
  $("#l-effort").addEventListener("change", () => {
    const kind = $("input[name=kind]:checked").value;
    saveLastModel(kind, pickMachine, $("#l-model").value, $("#l-effort").value);
  });

  let pickMachine = "";
  const recentKey = () => "recentDirs" + (pickMachine ? ":" + pickMachine : "");
  function renderMachinePick(silent = false) {
    const ms = runnableMachines(pickMachine);
    $("#l-machine-field").hidden = launchMode === "project-session" || ms.length < 2;
    if (launchMode !== "project-session" && !ms.some((m) => m.id === pickMachine)) pickMachine = ms[0]?.id || "";
    $("#l-machines").innerHTML = ms.map((m) => `<button type="button" class="${m.id === pickMachine ? "on" : ""}" data-m="${esc(m.id)}">
      ${osGlyph(m.os)}${esc(m.name)}${m.local ? "<small>hub</small>" : ""}</button>`).join("");
    markKinds(silent);
  }
  function markKinds(silent = false) {
    const have = (state.machines || []).find((m) => m.id === pickMachine)?.agents;
    for (const r of $$("input[name=kind]")) {
      const k = r.value === "antigravity" ? "agy" : r.value;
      const card = r.closest(".kind-card"), small = card.querySelector("small");
      small.dataset.cmd ||= small.textContent;
      const missing = Array.isArray(have) && k in AGENT_LABEL && !have.includes(k);
      r.disabled = missing;
      card.classList.toggle("missing", missing);
      card.title = missing ? "这台电脑上没装 " + AGENT_LABEL[k] : "";
      small.textContent = missing ? "未安装" : small.dataset.cmd;
    }
    if ($("input[name=kind]:checked")?.disabled) {
      const first = $$("input[name=kind]").find((r) => !r.disabled);
      if (first) {
        first.checked = true;
        if (!silent) first.dispatchEvent(new Event("change"));
      }
    }
  }

  // ── Multi-level Expandable Directory Tree (DirTree) ──
  const treeCache = new Map();        // "machine::normKey" -> { path, display, parent, home, sep, drives, dirs }
  const treeMetaByMachine = new Map(); // machine -> { home, sep, drives }
  const treeInFlight = new Map();     // "machine::normKey" -> Promise
  const treeExpanded = new Set();     // set of normKeys currently expanded
  const treeLoading = new Set();
  let treeMeta = { home: "", sep: "/", drives: [] };
  let treeRoot = "~";                 // active top root path ("~", "/", or "C:\\", "D:\\")
  let treeReqSeq = 0;
  let crumbsScrollRaf = 0;

  function treeNormKey(p) {
    let s = cleanPath(p || "").trim();
    if (!s || s === "~") return "~";
    const sep = treeMeta.sep || (s.includes("\\") || /^[A-Za-z]:/.test(s) ? "\\" : "/");
    if (treeMeta.home) {
      const hm = cleanPath(treeMeta.home).replace(/\\/g, "/").replace(/\/+$/, "");
      const sn = s.replace(/\\/g, "/");
      if (sn.toLowerCase() === hm.toLowerCase()) return "~";
      if (sn.toLowerCase().startsWith(hm.toLowerCase() + "/")) {
        s = "~/" + sn.slice(hm.length + 1);
      }
    }
    s = s.replace(/\\/g, "/");
    if (/^[A-Za-z]:$/.test(s)) s += "/";
    if (s.length > 1 && !/^[A-Za-z]:\/$/.test(s)) s = s.replace(/\/+$/, "");
    void sep;
    return treeMeta.drives?.length || /^[A-Za-z]:/.test(s) ? s.toLowerCase() : s;
  }

  function joinChildPath(parentPath, childName) {
    if (/^[A-Za-z]:[\\/]?$/.test(childName)) {
      return childName.replace(/\//g, "\\").replace(/\\?$/, "\\");
    }
    const isWin = Boolean(treeMeta.drives?.length) || parentPath.includes("\\") || /^[A-Za-z]:/.test(parentPath);
    const sep = isWin && !parentPath.startsWith("~") ? "\\" : "/";
    const baseP = parentPath.replace(/[\\/]+$/, "");
    if (!baseP || baseP === "/") return "/" + childName;
    if (/^[A-Za-z]:$/.test(baseP)) return baseP + "\\" + childName;
    return baseP + sep + childName;
  }

  async function fetchDirNode(p, force = false) {
    const raw = (p || "~").trim() || "~";
    const machine = pickMachine;
    const prelimKey = machine + "::" + treeNormKey(raw);
    if (!force && treeCache.has(prelimKey)) return treeCache.get(prelimKey);
    if (!force && treeInFlight.has(prelimKey)) return treeInFlight.get(prelimKey);
    const req = (async () => {
      const r = await api("/api/dirs?path=" + encodeURIComponent(raw) + (machine ? "&machine=" + encodeURIComponent(machine) : ""));
      const meta = treeMetaByMachine.get(machine) || { home: "", sep: "/", drives: [] };
      if (r.home) meta.home = r.home;
      if (r.sep) meta.sep = r.sep;
      if (Array.isArray(r.drives)) meta.drives = r.drives;
      treeMetaByMachine.set(machine, meta);
      if (machine === pickMachine) treeMeta = meta;
      const canonical = r.display && r.display.startsWith("~") ? r.display.replace(/\\/g, "/") : r.path;
      const nk = treeNormKey(canonical);
      const entry = { ...r, canonical, nk };
      treeCache.set(machine + "::" + nk, entry);
      treeCache.set(prelimKey, entry);
      return entry;
    })();
    treeInFlight.set(prelimKey, req);
    try { return await req; }
    finally { if (treeInFlight.get(prelimKey) === req) treeInFlight.delete(prelimKey); }
  }

  function inferRootAndChain(targetPath) {
    const s = cleanPath(targetPath || "~").trim() || "~";
    const norm = s.replace(/\\/g, "/");
    if (treeMeta.home) {
      const hm = cleanPath(treeMeta.home).replace(/\\/g, "/").replace(/\/+$/, "");
      if (norm === "~" || norm.startsWith("~/") || norm.toLowerCase() === hm.toLowerCase() || norm.toLowerCase().startsWith(hm.toLowerCase() + "/")) {
        const rel = (norm === "~" || norm.toLowerCase() === hm.toLowerCase())
          ? ""
          : norm.startsWith("~/") ? norm.slice(2) : norm.slice(hm.length + 1);
        const parts = rel.split("/").filter(Boolean);
        const chain = ["~"];
        let acc = "~";
        for (const pt of parts) { acc += "/" + pt; chain.push(acc); }
        return { root: "~", chain };
      }
    } else if (norm === "~" || norm.startsWith("~/")) {
      const parts = norm.slice(2).split("/").filter(Boolean);
      const chain = ["~"];
      let acc = "~";
      for (const pt of parts) { acc += "/" + pt; chain.push(acc); }
      return { root: "~", chain };
    }
    if (/^[A-Za-z]:/.test(norm)) {
      const drv = norm.slice(0, 2).toUpperCase() + "\\";
      const rest = norm.slice(2).replace(/^\/+/, "");
      const parts = rest ? rest.split("/").filter(Boolean) : [];
      const chain = [drv];
      let acc = drv.slice(0, 2);
      for (const pt of parts) { acc += "\\" + pt; chain.push(acc); }
      return { root: drv, chain };
    }
    const parts = norm.replace(/^\/+/, "").split("/").filter(Boolean);
    const chain = ["/"];
    let acc = "";
    for (const pt of parts) { acc += "/" + pt; chain.push(acc); }
    return { root: "/", chain };
  }

  function renderDirToolbar() {
    const rootsEl = $("#dir-roots");
    const crumbsEl = $("#dir-crumbs");
    const curKey = treeNormKey(cwdInput.value);
    const roots = [{ label: "主目录 ~", path: "~" }];
    if (treeMeta.drives?.length) {
      for (const d of treeMeta.drives) roots.push({ label: d.replace(/\\$/, ""), path: d });
    } else {
      roots.push({ label: "根目录 /", path: "/" });
    }
    if (rootsEl) {
      rootsEl.innerHTML = roots.map((rt) => {
        const on = treeNormKey(treeRoot) === treeNormKey(rt.path);
        return `<button type="button" class="dir-root-btn ${on ? "on" : ""}" data-root="${esc(rt.path)}">${esc(rt.label)}</button>`;
      }).join("");
    }
    const { chain } = inferRootAndChain(cwdInput.value);
    if (crumbsEl) {
      crumbsEl.innerHTML = chain.map((cp, idx) => {
        const label = idx === 0 ? (cp === "~" ? "~" : cp.replace(/\\$/, "")) : cp.replace(/[\\/]+$/, "").split(/[\\/]/).pop();
        const isCur = idx === chain.length - 1;
        return `${idx ? '<span class="dt-sep">›</span>' : ""}<button type="button" class="dt-crumb ${isCur ? "cur" : ""}" data-crumb="${esc(cp)}">${esc(label)}</button>`;
      }).join("");
      if (!crumbsScrollRaf) {
        crumbsScrollRaf = requestAnimationFrame(() => {
          crumbsScrollRaf = 0;
          if (crumbsEl) crumbsEl.scrollLeft = crumbsEl.scrollWidth;
        });
      }
    }
    const upBtn = $("#dir-up");
    if (upBtn) {
      const atTop = curKey === "/" || (curKey === "~" && !treeMeta.home);
      upBtn.disabled = atTop;
    }
  }

  function renderDirTreeDOM() {
    renderDirToolbar();
    const box = $("#dir-tree");
    if (!box) return;
    const selKey = treeNormKey(cwdInput.value);

    const renderBranch = (nodePath, label, isRoot = false, depth = 0) => {
      if (depth > 18) return "";
      const nk = treeNormKey(nodePath);
      const cached = treeCache.get(pickMachine + "::" + nk);
      const expanded = treeExpanded.has(nk);
      const selected = nk === selKey;
      const loading = treeLoading.has(nk);
      const knownEmpty = Boolean(cached && Array.isArray(cached.dirs) && cached.dirs.length === 0);
      const chevCls = knownEmpty && !isRoot ? "leaf" : expanded ? "open" : "";
      let kidsHTML = "";
      if (expanded) {
        if (loading && !cached) {
          kidsHTML = `<div class="dt-empty">加载中…</div>`;
        } else if (cached) {
          if (cached.dirs.length) {
            kidsHTML = `<ul class="dt-ul nested">${cached.dirs.map((d) => renderBranch(joinChildPath(cached.canonical || nodePath, d), d, false, depth + 1)).join("")}</ul>`;
          } else {
            kidsHTML = `<div class="dt-empty">没有子文件夹</div>`;
          }
        }
      }
      return `<li class="dt-li">
        <div class="dt-row ${selected ? "selected" : ""}" data-dt-path="${esc(cached?.canonical || nodePath)}">
          <button type="button" class="dt-chev ${chevCls}" data-dt-toggle="${esc(cached?.canonical || nodePath)}" tabindex="-1" aria-label="展开或收起">${CHEV_RIGHT_ICO}</button>
          <span class="dt-ico">${expanded || selected ? GLYPHS.folderOpen : GLYPHS.folder}</span>
          <span class="dt-label">${esc(label)}</span>
          ${selected ? '<span class="dt-badge">当前目录</span>' : ""}
        </div>
        ${kidsHTML}
      </li>`;
    };

    const rootLabel = treeRoot === "~" ? `~ (${tilde(treeMeta.home || "~") === "~" && treeMeta.home ? cleanPath(treeMeta.home) : "主目录"})` : treeRoot;
    box.innerHTML = `<ul class="dt-ul">${renderBranch(treeRoot, rootLabel, true, 0)}</ul>`;
  }

  async function navigateTreeTo(targetPath, { scrollIntoView = true } = {}) {
    const seq = ++treeReqSeq;
    const raw = (targetPath || "~").trim() || "~";
    const prelim = inferRootAndChain(raw);
    treeRoot = prelim.root;
    for (const step of prelim.chain) treeExpanded.add(treeNormKey(step));
    const rootKey = pickMachine + "::" + treeNormKey("~");
    const rawKey = pickMachine + "::" + treeNormKey(raw);
    const needInit = !treeCache.has(rootKey) || !treeCache.has(rawKey);
    if (needInit) {
      treeLoading.add(treeNormKey(prelim.root));
      renderDirTreeDOM();
    }
    try {
      const [, node] = raw === "~"
        ? [null, await fetchDirNode("~")]
        : await Promise.all([fetchDirNode("~"), fetchDirNode(raw)]);
      treeLoading.delete(treeNormKey(prelim.root));
      if (seq !== treeReqSeq) return;
      const disp = node.display && node.display.startsWith("~") ? node.display : node.path;
      cwdInput.value = disp;
      if (launchMode === "project") suggestProjectNameFromCwd(disp);
      const { root, chain } = inferRootAndChain(disp);
      treeRoot = root;
      const uncachedSteps = [];
      for (const step of chain) {
        const snk = treeNormKey(step);
        treeExpanded.add(snk);
        if (!treeCache.has(pickMachine + "::" + snk)) uncachedSteps.push(step);
      }
      if (uncachedSteps.length) {
        await Promise.all(uncachedSteps.map((step) => fetchDirNode(step).catch(() => {})));
        if (seq !== treeReqSeq) return;
      }
      renderDirTreeDOM();
      if (scrollIntoView) {
        requestAnimationFrame(() => {
          $("#dir-tree .dt-row.selected")?.scrollIntoView({ block: "nearest" });
        });
      }
    } catch (err) {
      treeLoading.delete(treeNormKey(prelim.root));
      if (seq !== treeReqSeq) return;
      renderDirTreeDOM();
      $("#launch-error").textContent = "读取目录失败：" + err.message;
    }
  }

  function renderRecentDirs() {
    const recent = store.get(recentKey(), []);
    const mProjs = launchMode === "session" ? (state.projects || []).filter((p) => (p.machine || "") === (pickMachine || "")) : [];
    const chips = [
      ...mProjs.map((p) => ({ label: "📁 " + p.name, path: p.cwd })),
      ...recent.filter((d) => !mProjs.some((p) => p.cwd === d)).slice(0, 5).map((d) => ({ label: d, path: d })),
    ];
    const recEl = $("#recent");
    if (!recEl) return;
    recEl.hidden = chips.length === 0;
    recEl.innerHTML = chips.length
      ? `<span class="dr-lab">常用：</span>` + chips.map((c) => `<button type="button" data-d="${esc(c.path)}">${esc(c.label)}</button>`).join("")
      : "";
  }

  function resetDir(initialPath) {
    treeMeta = treeMetaByMachine.get(pickMachine) || { home: "", sep: "/", drives: [] };
    treeExpanded.clear();
    const recent = store.get(recentKey(), []);
    const start = initialPath || recent[0] || "~";
    cwdInput.value = start;
    renderRecentDirs();
    navigateTreeTo(start);
  }

  $("#dir-roots")?.addEventListener("click", (e) => {
    const b = e.target.closest("[data-root]");
    if (!b) return;
    $("#launch-error").textContent = "";
    treeRoot = b.dataset.root;
    navigateTreeTo(b.dataset.root);
  });
  $("#dir-crumbs")?.addEventListener("click", (e) => {
    const b = e.target.closest("[data-crumb]");
    if (!b) return;
    $("#launch-error").textContent = "";
    navigateTreeTo(b.dataset.crumb);
  });
  $("#dir-tree")?.addEventListener("click", async (e) => {
    const tog = e.target.closest("[data-dt-toggle]");
    if (tog) {
      e.stopPropagation();
      const p = tog.dataset.dtToggle, nk = treeNormKey(p);
      if (treeExpanded.has(nk)) {
        treeExpanded.delete(nk);
        renderDirTreeDOM();
      } else if (treeCache.has(pickMachine + "::" + nk)) {
        treeExpanded.add(nk);
        renderDirTreeDOM();
      } else {
        treeExpanded.add(nk);
        treeLoading.add(nk);
        renderDirTreeDOM();
        await fetchDirNode(p).catch(() => {});
        treeLoading.delete(nk);
        renderDirTreeDOM();
      }
      return;
    }
    const row = e.target.closest("[data-dt-path]");
    if (!row) return;
    $("#launch-error").textContent = "";
    const p = row.dataset.dtPath, nk = treeNormKey(p);
    cwdInput.value = p;
    if (launchMode === "project") suggestProjectNameFromCwd(p);
    if (!treeExpanded.has(nk)) {
      treeExpanded.add(nk);
      if (!treeCache.has(pickMachine + "::" + nk)) {
        treeLoading.add(nk);
        renderDirTreeDOM();
        await fetchDirNode(p).catch(() => {});
        treeLoading.delete(nk);
      }
    }
    renderDirTreeDOM();
  });

  $("#dir-up")?.addEventListener("click", () => {
    $("#launch-error").textContent = "";
    const curNk = treeNormKey(cwdInput.value);
    const cached = treeCache.get(pickMachine + "::" + curNk);
    let up = cached?.parent || "";
    if (!up || up === "/") {
      const v = cwdInput.value.replace(/[\\/]+$/, "");
      if (/^[A-Za-z]:$/.test(v)) {
        if (treeMeta.drives?.length > 1) return;
        up = v + "\\";
      } else {
        const i = Math.max(v.lastIndexOf("/"), v.lastIndexOf("\\"));
        up = i > 0 ? v.slice(0, i) : i === 0 ? "/" : "~";
        if (/^[A-Za-z]:$/.test(up)) up += "\\";
      }
    }
    navigateTreeTo(up);
  });

  $("#dir-edit-btn")?.addEventListener("click", () => {
    const row = $("#dir-path-row");
    row.hidden = !row.hidden;
    if (!row.hidden) { cwdInput.focus(); cwdInput.select(); }
  });
  $("#dir-go-btn")?.addEventListener("click", () => {
    $("#launch-error").textContent = "";
    navigateTreeTo(cwdInput.value);
  });
  cwdInput?.addEventListener("keydown", (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      $("#launch-error").textContent = "";
      navigateTreeTo(cwdInput.value);
    }
  });

  $("#dir-mkdir-btn")?.addEventListener("click", () => {
    const row = $("#dir-mkdir-row"), inp = $("#dir-mkdir-input");
    row.hidden = !row.hidden;
    if (!row.hidden) { inp.value = ""; inp.focus(); }
  });
  $("#dir-mkdir-cancel")?.addEventListener("click", () => { $("#dir-mkdir-row").hidden = true; });
  async function submitMkdir() {
    const inp = $("#dir-mkdir-input"), name = inp.value.trim();
    if (!name) return;
    $("#launch-error").textContent = "";
    const parent = cwdInput.value.trim() || "~";
    try {
      const r = await api("/api/dirs" + (pickMachine ? "?machine=" + encodeURIComponent(pickMachine) : ""), { body: { parent, name } });
      $("#dir-mkdir-row").hidden = true;
      inp.value = "";
      await fetchDirNode(parent, true);
      const nextP = r.display && r.display.startsWith("~") ? r.display : r.path;
      await navigateTreeTo(nextP);
      toast(`已创建文件夹「${name}」`);
    } catch (err) { $("#launch-error").textContent = err.message; }
  }
  $("#dir-mkdir-ok")?.addEventListener("click", submitMkdir);
  $("#dir-mkdir-input")?.addEventListener("keydown", (e) => {
    if (e.key === "Enter") { e.preventDefault(); submitMkdir(); }
  });

  $("#l-proj-subdir-btn")?.addEventListener("click", () => {
    projSubdirOpen = !projSubdirOpen;
    $("#l-dir-field").hidden = !projSubdirOpen;
    $("#l-proj-subdir-btn").textContent = projSubdirOpen ? "收起目录树" : "选择子目录";
    if (projSubdirOpen) resetDir(cwdInput.value);
  });

  $("#l-machines").addEventListener("click", (e) => {
    const b = e.target.closest("[data-m]");
    if (!b) return;
    if (b.dataset.m === pickMachine) return;
    pickMachine = b.dataset.m;
    store.set("machine", pickMachine);
    renderMachinePick(true);
    resetDir();
    suggestName();
  });

  function syncLaunchModeUI() {
    const isProj = launchMode === "project";
    const isProjSess = launchMode === "project-session";
    $("#launch-title").textContent = isProj ? (editingProj ? "编辑项目设置" : "新建项目")
      : isProjSess ? `在「${activeLaunchProj?.name || "项目"}」下新建会话` : "新建独立会话";
    $("#launch-note").textContent = isProj
      ? "先选择电脑与默认 Agent，再在目录树中选中代码库文件夹。项目会固定在左侧顶部，后续一键开启绑定目录的新对话。"
      : isProjSess
      ? "已自动绑定该项目的电脑与工作目录，选择本次要用的 Agent 即可开始对话。"
      : "先选择目标电脑与 Agent，再在目录树中选择工作目录启动一个独立对话会话。";
    $("#l-kind-label").textContent = isProj ? "默认 Agent" : "Agent";
    $("#l-model-label").innerHTML = (isProj ? "默认模型与思考强度" : "模型与思考强度") + ' <span class="muted">可选</span>';
    $("#l-dir-label").textContent = isProj ? "选择项目目录（点击展开子目录）" : "工作目录（点击展开子目录）";

    $("#l-proj-banner").hidden = !isProjSess;
    if (isProjSess && activeLaunchProj) {
      $("#l-proj-banner-name").textContent = activeLaunchProj.name;
      $("#l-proj-banner-machine").textContent = machineName(activeLaunchProj.machine);
      $("#l-proj-banner-cwd").textContent = tilde(activeLaunchProj.cwd);
      $("#l-proj-subdir-btn").textContent = projSubdirOpen ? "收起目录树" : "选择子目录";
    }
    $("#l-dir-field").hidden = isProjSess && !projSubdirOpen;
    $("#l-proj-name-field").hidden = !isProj;
    $("#l-prompt-field").hidden = isProj;
    $("#l-adv-field").hidden = isProj;
    $("#dir-path-row").hidden = true;
    $("#dir-mkdir-row").hidden = true;

    const projStartBtn = $("#launch-proj-start"), goBtn = $("#launch-go");
    projStartBtn.hidden = !(isProj && !editingProj);
    goBtn.textContent = isProj ? (editingProj ? "保存修改" : "创建项目") : "启动会话";
  }

  function openLauncher(opts = {}) {
    if (typeof opts === "string") opts = { mode: "session", machine: opts };
    launchMode = opts.mode || "session";
    activeLaunchProj = opts.project || null;
    editingProj = opts.editProject || null;
    projSubdirOpen = false;
    nameTouched = false;
    projNameTouched = Boolean(editingProj);
    $("#launch-error").textContent = "";
    $("#l-prompt").value = "";
    nameInput.value = "";

    const savedM = store.get("machine", null);
    const defaultM = sideMachine !== null ? sideMachine : (savedM !== null ? savedM : preferredWorkMachine(""));
    pickMachine = editingProj ? (editingProj.machine || "")
      : activeLaunchProj ? (activeLaunchProj.machine || "")
      : typeof opts.machine === "string" ? opts.machine : defaultM;

    syncLaunchModeUI();
    renderMachinePick(true);

    const wantKind = editingProj?.kind || activeLaunchProj?.kind || store.get("kind", "claude");
    const kindVal = wantKind === "agy" ? "antigravity" : wantKind;
    const radio = $(`input[name=kind][value="${kindVal}"]`);
    if (radio && !radio.disabled) radio.checked = true;
    markKinds(true);

    const presetModel = editingProj ? (editingProj.model || "") : activeLaunchProj?.model ? activeLaunchProj.model : undefined;
    const presetEffort = editingProj ? (editingProj.effort || "") : activeLaunchProj?.effort ? activeLaunchProj.effort : undefined;
    fillLaunchModels(presetModel, presetEffort);

    if (editingProj) {
      projNameInput.value = editingProj.name || "";
      resetDir(editingProj.cwd || "~");
    } else if (activeLaunchProj) {
      cwdInput.value = activeLaunchProj.cwd || "~";
    } else {
      projNameInput.value = "";
      resetDir(opts.cwd || "");
    }
    sheet.showModal();
  }

  $("#btn-new-project")?.addEventListener("click", () => openLauncher({ mode: "project" }));
  $("#btn-new-session")?.addEventListener("click", () => openLauncher({ mode: "session" }));
  $$("input[name=kind]").forEach((r) => r.addEventListener("change", () => suggestName()));
  nameInput.addEventListener("input", () => { nameTouched = true; });
  projNameInput?.addEventListener("input", () => { projNameTouched = true; });
  $("#recent").addEventListener("click", (e) => {
    const d = e.target.closest("button")?.dataset.d;
    if (d) { $("#launch-error").textContent = ""; navigateTreeTo(d); }
  });

  $("#launch-form").addEventListener("submit", async (e) => {
    const action = e.submitter?.value;
    if (action !== "go" && action !== "proj-go") return;
    e.preventDefault();
    const rawKind = $("input[name=kind]:checked").value;
    const kind = rawKind === "antigravity" ? "agy" : rawKind;
    const cwd = cwdInput.value.trim() || "~";
    const seq = launchSeq;
    const info = await modelsFor(rawKind, pickMachine);
    if (seq !== launchSeq || !sheet.open) return;
    const { model, effort } = modelChoice(info, $("#l-model").value, $("#l-effort").value);
    const go = $("#launch-go"), projGo = $("#launch-proj-start");
    go.disabled = true; projGo.disabled = true;
    const prevText = go.textContent;
    go.textContent = launchMode === "project" && action === "go" ? "保存中…" : "启动中…";
    $("#launch-error").textContent = "";
    try {
      if (launchMode === "project") {
        const projBody = {
          name: projNameInput.value.trim(),
          machine: pickMachine,
          cwd,
          kind,
          model,
          effort,
        };
        let savedProj;
        if (editingProj) {
          savedProj = (await api(`/api/projects/${encodeURIComponent(editingProj.id)}/update`, { body: projBody })).project;
          toast("已更新项目设置");
        } else {
          savedProj = (await api("/api/projects", { body: projBody })).project;
          if (savedProj) setProjOpen(savedProj.id, true);
        }
        store.set("kind", rawKind);
        store.set("machine", pickMachine);
        saveLastModel(rawKind, pickMachine, model, effort);
        store.set(recentKey(), [cwd, ...store.get(recentKey(), []).filter((d) => d !== cwd)].slice(0, 8));
        await refreshSessionMeta();
        if (action === "proj-go" && savedProj) {
          const r = await api("/api/agents", { body: {
            kind: rawKind, name: "", cwd: savedProj.cwd, prompt: "", machine: pickMachine,
            model, effort, project_id: savedProj.id,
          } });
          sheet.close();
          if (r.warning) toast(r.warning, "attn");
          location.hash = "#/p/" + encodeURIComponent(r.pane_id);
        } else {
          sheet.close();
          if (!editingProj) toast(`已创建项目「${savedProj?.name || projBody.name}」`);
        }
        return;
      }

      const body = {
        kind: rawKind,
        name: nameInput.value.trim(),
        cwd,
        prompt: $("#l-prompt").value,
        machine: pickMachine,
        model,
        effort,
        project_id: launchMode === "project-session" && activeLaunchProj ? activeLaunchProj.id : "",
      };
      const r = await api("/api/agents", { body });
      store.set("kind", rawKind);
      store.set("machine", pickMachine);
      saveLastModel(rawKind, pickMachine, model, effort);
      store.set(recentKey(), [cwd, ...store.get(recentKey(), []).filter((d) => d !== cwd)].slice(0, 8));
      if (activeLaunchProj) setProjOpen(activeLaunchProj.id, true);
      sheet.close();
      if (r.warning) toast(r.warning, "attn");
      location.hash = "#/p/" + encodeURIComponent(r.pane_id);
    } catch (err) { $("#launch-error").textContent = err.message; }
    finally { go.disabled = false; projGo.disabled = false; go.textContent = prevText; }
  });

  // ───────────────────────────── viewport (mobile keyboard)
  function setVH() {
    const v = window.visualViewport;
    const root = document.documentElement.style;
    const pinned = [...document.querySelectorAll(".viewer")].filter((el) => el.offsetParent && el.scrollHeight - el.scrollTop - el.clientHeight < 80);
    root.setProperty("--vh", (v ? v.height : innerHeight) + "px");
    pinned.forEach((el) => { el.scrollTop = el.scrollHeight; });
    root.setProperty("--vtop", (v ? Math.max(0, v.offsetTop) : 0) + "px");
  }
  window.visualViewport?.addEventListener("resize", setVH);
  window.visualViewport?.addEventListener("scroll", setVH);
  addEventListener("resize", setVH);
  setVH();

  // ───────────────────────────── boot
  async function boot() {
    const q = new URLSearchParams(location.search);
    const t = q.get("t"), code = q.get("pair");
    if (t || code) {
      try { if (code) await pair(code); else await login(t); }
      catch (err) { if (code) { $("#login-error").textContent = err.message; } }
      history.replaceState(null, "", location.pathname + location.hash);
    }
    try { await api("/api/session"); } catch { return; }
    $("#login").hidden = true;
    connect();
    restoreSuperDraft();
    const chat = refreshSnapshot("super");
    const machines = refreshSnapshot("state");
    const peers = loadHubs();
    // Conversation rendering can start immediately. Restored pane IDs and
    // remote links need their machine and hub routing tables first.
    const hash = location.hash || (narrow() ? "" : store.get("last", "#/collie"));
    if (/^#\/(p|x|h|file|devices)(\/|\?|$)/.test(hash)) await Promise.all([machines, peers]);
    if (hash.includes("entry=")) await chat;
    if (isLoginVisible()) return;
    $("#app").hidden = false;
    view = undefined;
    route();
    loadExternal();
    clearInterval(extTimer);
    clearInterval(quotaTimer);
    loadHistory();
    loadQuotas(false);
    // The hub answers the list from its own copy, so this is cheap.
    let tick = 0;
    extTimer = setInterval(() => { loadExternal(); if (++tick % 3 === 0) loadHistory(); }, 3000);
    quotaTimer = setInterval(() => { if (!document.hidden) loadQuotas(false); }, 90000);
    offerLocalApp();
  }

  // On a computer that serves Collie at 127.0.0.1 (a node, or the hub's own
  // machine), offer to switch there: Chrome installs and opens it as an app
  // only on a secure origin, which the LAN address is not.
  async function offerLocalApp() {
    const local = ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname);
    if (local || !matchMedia("(pointer: fine)").matches || store.get("local-app-off", false)) return;
    let r;
    try { r = await api("/api/local-app"); } catch { return; }
    if (!r.url) return;
    $("#local-app").hidden = false;
    $("#local-app-open").title = r.url;
    $("#local-app-open").onclick = async (e) => {
      e.preventDefault();
      try {
        // A one-time code signs the new address in, like scanning a QR code.
        const p = await api("/api/pair/new", { body: { kind: "browser" } });
        location.href = `${r.url}/?pair=${encodeURIComponent(p.code)}${location.hash}`;
      } catch (err) { toast(err.message, "attn"); }
    };
    $("#local-app-x").onclick = () => { store.set("local-app-off", true); $("#local-app").hidden = true; };
  }
  // ───────────────────────────── command palette (⌘K / Ctrl+K) + cross-machine full-text search
  const cmdk = $("#cmdk"), cmdkInput = $("#cmdk-input"), cmdkList = $("#cmdk-list");
  let cmdkItems = [], cmdkIdx = 0, cmdkError = "";
  let cmdkSearchQ = "", cmdkSearchHits = [], cmdkSearchBusy = false, cmdkSearchTimer = null, cmdkSearchSeq = 0, cmdkSearchCtrl = null;
  function abortCmdkSearch() {
    if (cmdkSearchCtrl) {
      try { cmdkSearchCtrl.abort(); } catch {}
      cmdkSearchCtrl = null;
    }
  }

  function highlightMatchHTML(str, needle) {
    const raw = String(str || "");
    if (!needle) return esc(raw);
    const low = raw.toLowerCase(), nLow = needle.toLowerCase();
    const idx = low.indexOf(nLow);
    if (idx < 0) return esc(raw);
    return esc(raw.slice(0, idx)) + `<mark class="cmdk-hl">${esc(raw.slice(idx, idx + needle.length))}</mark>` + esc(raw.slice(idx + needle.length));
  }

  async function runCmdkSearch(q) {
    abortCmdkSearch();
    const trimmed = (q || "").trim();
    if ([...trimmed].length < 2) {
      cmdkSearchQ = "";
      cmdkSearchHits = [];
      cmdkSearchBusy = false;
      return;
    }
    const seq = ++cmdkSearchSeq;
    const ctrl = typeof AbortController === "function" ? new AbortController() : null;
    cmdkSearchCtrl = ctrl;
    cmdkSearchQ = trimmed;
    cmdkSearchBusy = true;
    renderCmdk();
    try {
      const r = await api(`/api/search?q=${encodeURIComponent(trimmed)}`, ctrl ? { signal: ctrl.signal } : {});
      if (seq !== cmdkSearchSeq) return;
      cmdkSearchHits = r.results || [];
    } catch (err) {
      if (err?.name === "AbortError" || seq !== cmdkSearchSeq) return;
      cmdkError = "历史正文检索失败";
      cmdkSearchHits = [];
    } finally {
      if (cmdkSearchCtrl === ctrl) cmdkSearchCtrl = null;
      if (seq === cmdkSearchSeq) {
        cmdkSearchBusy = false;
        if (cmdk?.open) renderCmdk();
      }
    }
  }
  function buildCmdkItems(q) {
    const needle = (q || "").trim().toLowerCase();
    const match = (...parts) => !needle || parts.some((p) => String(p || "").toLowerCase().includes(needle));
    const groups = [];

    const projItems = (state.projects || []).map((p) => ({
      key: "project/" + p.id, ico: GLYPHS.folder,
      title: `${p.name} · 新建会话`,
      sub: `${machineName(p.machine)} · ${tilde(p.cwd)} · 默认 ${KIND_LABEL[p.kind] || p.kind}`,
      meta: "项目",
      run: () => openLauncher({ mode: "project-session", project: p }),
    })).filter((x) => match(x.title, x.sub, x.meta));

    const navActs = [
      { ico: GLYPHS.collie, title: "和 Collie 对话", sub: "回到主协调对话界面", meta: "视图", run: () => { location.hash = "#/collie"; } },
      { ico: GLYPHS.folder, title: "新建项目", sub: "绑定某台电脑上的代码库目录，在左侧顶部固定管理", meta: "操作", run: () => openLauncher({ mode: "project" }) },
      { ico: '<svg viewBox="0 0 24 24"><path d="M12 5v14M5 12h14"/></svg>', title: "新建独立会话", sub: "在指定电脑与目录启动独立 Agent 对话", meta: "操作", run: () => openLauncher({ mode: "session" }) },
      ...runnableMachines().map((m) => ({
        ico: osGlyph(m.os), title: `在 ${m.name} 上新建会话`, sub: `${m.os || "本地"} · ${tilde(m.home || "~")}`, meta: "电脑",
        run: () => openLauncher(m.id),
      })),
      { ico: '<svg viewBox="0 0 24 24"><path d="M3 12h4l2.5-6.5 4 13L16 12h5"/></svg>', title: "运行监控", sub: "查看系统健康总览、交付趋势、引擎与存储水位", meta: "导航", run: () => { location.hash = "#/eval"; if (view === "eval") openPanel("eval"); } },
      { ico: '<svg viewBox="0 0 24 24"><path d="M5 4.5A2.5 2.5 0 0 1 7.5 2H19v18H7.5A2.5 2.5 0 0 0 5 22.5z"/><path d="M9 7h6M9 11h6"/></svg>', title: "长期记忆", sub: "按分栏查看或编辑 Collie 的长期指令、经验笔记与归档", meta: "导航", run: () => { location.hash = "#/memory"; } },
      { ico: '<svg viewBox="0 0 24 24"><circle cx="12" cy="13" r="8"/><path d="M12 9v4.2l2.8 1.8M9.5 2h5"/></svg>', title: "定时任务", sub: "创建或管理每日巡检与延后提醒", meta: "导航", run: () => { location.hash = "#/timers"; } },
      { ico: '<svg viewBox="0 0 24 24"><path d="M10 13a5 5 0 0 0 7.07 0l2.12-2.12a5 5 0 0 0-7.07-7.07L10.7 5.2"/><path d="M14 11a5 5 0 0 0-7.07 0L4.8 13.1a5 5 0 0 0 7.07 7.07l1.41-1.41"/></svg>', title: "外部触发（Webhook 与过滤）", sub: "管理 GitHub / 飞书 Webhook 与免唤醒过滤规则", meta: "导航", run: () => { location.hash = "#/hooks"; } },
      { ico: OS_GLYPHS.relay, title: "设备与节点连接", sub: "管理接入电脑、配对二维码与版本升级", meta: "导航", run: () => { location.hash = "#/devices"; } },
      { ico: '<svg viewBox="0 0 24 24"><path d="M4.4 16.4a8.6 8.6 0 1 1 15.2 0"/><path d="M12 13l3.6-3.8"/><circle cx="12" cy="13" r="1.4"/></svg>', title: "查看各电脑与 Agent 模型剩余用量", sub: "打开右上角配额面板并实时刷新 Codex / Claude / Antigravity 额度", meta: "快捷", run: () => { toggleQuotaPop(true); loadQuotas(true); } },
      { ico: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1"/></svg>', title: "设置 · Collie 全局配置", sub: "切换 Collie 大脑、默认派活电脑与飞书通知", meta: "设置", run: () => { settingsTab = "collie"; store.set("settingsTab", "collie"); location.hash = "#/settings"; if (view === "settings") openPanel("settings"); } },
      { ico: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1"/></svg>', title: "设置 · 本机界面与通知", sub: "主题外观、字号、默认视图、快捷键与浏览器通知", meta: "设置", run: () => { settingsTab = "local"; store.set("settingsTab", "local"); location.hash = "#/settings"; if (view === "settings") openPanel("settings"); } },
      { ico: THEME_ICONS[prefs.theme()] || THEME_ICONS.system, title: "切换外观主题（浅色 / 深色 / 跟随系统）", sub: `当前：${{ system: "跟随系统", light: "浅色", dark: "深色" }[prefs.theme()]}`, meta: "快捷", run: () => $("#theme-btn")?.click() },
    ].filter((x) => match(x.title, x.sub, x.meta));

    const cmdkSeen = new Set();
    const liveItems = [
      ...state.agents.filter((a) => a.name !== ROUTER && SHOW_SIDE_DOT.has(a.status) && !getSessMeta(a.kind, a.machine, a.session, "p:" + a.pane_id)?.deleted).map((a) => {
        const ck = canonSessKey(a.kind, a.machine, a.session);
        if (ck) cmdkSeen.add(ck);
        return {
          key: "pane/" + a.pane_id, ico: glyph(a), title: title(a), sub: `${KIND_LABEL[a.kind] || a.kind} · ${machineName(a.machine)} · ${tilde(a.cwd)}`,
          meta: STATUS_LABEL[a.status] || a.status, dot: a.status,
          run: () => { location.hash = "#/p/" + encodeURIComponent(a.pane_id); },
        };
      }),
      ...ext.filter((e) => e.live && SHOW_SIDE_DOT.has(e.status) && !getSessMeta(e.kind, e.machine, e.session, "x:" + e.id)?.deleted).map((e) => {
        const ck = canonSessKey(e.kind, e.machine, e.session);
        if (ck) cmdkSeen.add(ck);
        return {
          key: "ext/" + e.id, ico: GLYPHS[e.kind] || GLYPHS.agent, title: extName(e), sub: `${KIND_LABEL[e.kind] || e.kind} · ${machineName(e.machine)}`,
          meta: EXT_STATE[e.status] || "运行中", dot: e.status || "unknown",
          run: () => { location.hash = "#/x/" + encodeURIComponent(e.id); },
        };
      }),
    ].filter((x) => match(x.title, x.sub, x.meta));

    const collieRan = (name) => name === ROUTER || name === "collie-dream";
    const extUpdatedMap = new Map();
    for (const e of ext) {
      const ck = canonSessKey(e.kind, e.machine, e.session);
      if (ck) extUpdatedMap.set(ck, +new Date(e.updated || e.started) || 0);
    }
    const recentItems = [
      ...state.agents.filter((a) => a.name !== ROUTER && !SHOW_SIDE_DOT.has(a.status) && !getSessMeta(a.kind, a.machine, a.session, "p:" + a.pane_id)?.deleted).map((a) => {
        const ck = canonSessKey(a.kind, a.machine, a.session);
        if (ck) cmdkSeen.add(ck);
        const ts = (ck && extUpdatedMap.get(ck)) || Date.now();
        return {
          t: new Date(ts), key: "pane/" + a.pane_id, ico: glyph(a), title: title(a),
          sub: `${KIND_LABEL[a.kind] || a.kind} · ${machineName(a.machine)} · ${tilde(a.cwd)}`, meta: ago(new Date(ts).toISOString()),
          run: () => { location.hash = "#/p/" + encodeURIComponent(a.pane_id); },
        };
      }),
      ...ext.filter((e) => !(e.live && SHOW_SIDE_DOT.has(e.status)) && !getSessMeta(e.kind, e.machine, e.session, "x:" + e.id)?.deleted).flatMap((e) => {
        const ck = canonSessKey(e.kind, e.machine, e.session);
        if (ck && cmdkSeen.has(ck)) return [];
        if (ck) cmdkSeen.add(ck);
        return [{
          t: new Date(e.updated || e.started), key: "ext/" + e.id, ico: GLYPHS[e.kind] || GLYPHS.agent, title: extName(e),
          sub: `${KIND_LABEL[e.kind] || e.kind} · ${machineName(e.machine)} · ${tilde(e.cwd)}`, meta: ago(e.updated || e.started),
          run: () => { location.hash = "#/x/" + encodeURIComponent(e.id); },
        }];
      }),
      ...hist.filter((h) => !collieRan(h.name) && !getSessMeta(h.kind, h.machine, h.session, "h:" + h.id)?.deleted).flatMap((h) => {
        const ck = canonSessKey(h.kind, h.machine, h.session);
        if (ck && cmdkSeen.has(ck)) return [];
        if (ck) cmdkSeen.add(ck);
        return [{
          t: new Date(h.ended), key: "history/" + h.id, ico: GLYPHS[h.kind] || GLYPHS.agent, title: histName(h),
          sub: `${KIND_LABEL[h.kind] || h.kind} · ${machineName(h.machine)} · ${tilde(h.cwd)}`, meta: ago(h.ended),
          run: () => { location.hash = "#/h/" + encodeURIComponent(h.id); },
        }];
      }),
    ].sort((a, b) => b.t - a.t).filter((x) => match(x.title, x.sub, x.meta)).slice(0, needle ? 20 : 8);

    if (projItems.length) groups.push(["项目快捷新建", projItems]);
    if (liveItems.length) groups.push(["进行中的会话", liveItems]);
    if ([...needle].length >= 2 && (cmdkSearchHits.length || cmdkSearchBusy)) {
      const ftItems = cmdkSearchHits.map((h) => {
        const where = h.kind === "collie" ? "Collie 主对话" : `${KIND_LABEL[h.kind] || h.kind} · ${machineName(h.machine)}${h.cwd ? " · " + tilde(h.cwd) : ""}`;
        return {
          key: "hit/" + h.hash, ico: h.kind === "collie" ? GLYPHS.collie : (GLYPHS[h.kind] || GLYPHS.agent),
          title: h.title || "会话",
          sub: where,
          snippet: h.snippet || "",
          meta: h.updated ? ago(h.updated) : "正文命中",
          run: () => { if (h.hash) location.hash = h.hash; },
        };
      });
      groups.push([cmdkSearchBusy ? "跨机对话正文检索（搜索中…）" : `跨机对话正文检索 (${ftItems.length})`, ftItems]);
    }
    if (navActs.length) groups.push(["导航与快捷操作", navActs]);
    if (recentItems.length) groups.push(["最近会话", recentItems]);
    return groups;
  }
  function renderCmdk() {
    const rawQ = cmdkInput.value;
    const needle = (rawQ || "").trim();
    const groups = buildCmdkItems(rawQ);
    const ids = new Map();
    cmdkIdx = Math.max(0, Math.min(cmdkIdx, groups.reduce((n, g) => n + g[1].length, 0) - 1));
    cmdkItems = [];
    let html = "";
    for (const [sec, list] of groups) {
      html += `<div class="cmdk-sec">${esc(sec)}</div>`;
      if (!list.length && cmdkSearchBusy && sec.includes("正文检索")) {
        html += `<div class="cmdk-searching">正在跨电脑检索历史对话正文…</div>`;
        continue;
      }
      for (const it of list) {
        const idx = cmdkItems.length;
        const key = it.key || it.title;
        const ordinal = ids.get(key) || 0;
        ids.set(key, ordinal + 1);
        it.option = optionID("cmd-" + ordinal, key);
        cmdkItems.push(it);
        html += `<button type="button" class="cmdk-item${idx === cmdkIdx ? " on" : ""}" data-ci="${idx}" id="${it.option}" tabindex="-1" role="option" aria-selected="${idx === cmdkIdx}">
          <span class="ci-ico">${it.ico}</span>
          <span class="ci-main">
            <div class="ci-title">${highlightMatchHTML(it.title, needle)}</div>
            <div class="ci-sub">${esc(it.sub)}</div>
            ${it.snippet ? `<div class="ci-snip">${highlightMatchHTML(it.snippet, needle)}</div>` : ""}
          </span>
          <span class="ci-meta">${it.dot ? `<span class="dot ${esc(it.dot)}"></span>` : ""}${esc(it.meta || "")}</span>
        </button>`;
      }
    }
    cmdkList.innerHTML = html + (cmdkError ? readStateHTML("error", cmdkError)
      : cmdkSearchBusy ? readStateHTML("loading") : html ? "" : readStateHTML("empty", "没有找到匹配的会话、操作或对话内容"));
    syncOptions(cmdkInput, true, cmdkItems[cmdkIdx]?.option);
    cmdkList.querySelector(".cmdk-item.on")?.scrollIntoView({ block: "nearest" });
  }
  function openCmdk() {
    if (!cmdk || !$("#app") || $("#app").hidden) return;
    if (cmdk.open) { cmdk.close(); return; }
    closePick();
    clearTimeout(cmdkSearchTimer);
    abortCmdkSearch();
    cmdkSearchSeq++;
    cmdkSearchQ = "";
    cmdkSearchHits = [];
    cmdkSearchBusy = false;
    cmdkError = "";
    cmdkInput.value = "";
    cmdkIdx = 0;
    renderCmdk();
    cmdk.showModal();
    cmdkInput.focus();
  }
  $("#cmdk-btn")?.addEventListener("click", openCmdk);
  $("#cmdk-close")?.addEventListener("click", () => cmdk?.close());
  cmdk?.addEventListener("close", () => {
    syncOptions(cmdkInput, false);
    clearTimeout(cmdkSearchTimer);
    abortCmdkSearch();
    cmdkSearchSeq++;
    cmdkSearchBusy = false;
  });
  cmdk?.addEventListener("click", (e) => {
    if (e.target === cmdk) { cmdk.close(); return; }
    const b = e.target.closest(".cmdk-item[data-ci]");
    if (!b) return;
    const it = cmdkItems[+b.dataset.ci];
    cmdk.close();
    it?.run();
  });
  cmdkInput?.addEventListener("input", () => {
    cmdkIdx = 0;
    const q = cmdkInput.value.trim();
    cmdkError = "";
    cmdkSearchSeq++;
    abortCmdkSearch();
    cmdkSearchHits = [];
    clearTimeout(cmdkSearchTimer);
    if ([...q].length < 2) {
      abortCmdkSearch();
      cmdkSearchSeq++;
      cmdkSearchHits = [];
      cmdkSearchBusy = false;
      renderCmdk();
      return;
    }
    cmdkSearchBusy = true;
    renderCmdk();
    cmdkSearchTimer = setTimeout(() => runCmdkSearch(q), 220);
  });
  cmdk?.addEventListener("keydown", (e) => {
    if (!cmdkItems.length) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      cmdkIdx = (cmdkIdx + (e.key === "ArrowDown" ? 1 : -1) + cmdkItems.length) % cmdkItems.length;
      renderCmdk();
    } else if (e.key === "Enter" && !e.isComposing) {
      e.preventDefault();
      const it = cmdkItems[cmdkIdx];
      cmdk.close();
      it?.run();
    }
  });
  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k" && !e.shiftKey && !e.altKey) {
      e.preventDefault();
      openCmdk();
    }
  });

  boot();
})();

  // ───────────────────────────── Collie (super-agent) view
  let superSig = "";
  const expandedEvents = new Set();
  const openDeliverables = new Set();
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
    if (view === "collie") renderSuper({ preservePos: true });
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
      if (view === "collie") renderSuper({ preservePos: true });
    }
  }

  // ───────────────────────────── Task Deliverables Strip (collapsible, zero-screen when empty)
  const DELIV_DL_ONLY_EXTS = new Set([
    "doc", "docx", "xls", "xlsx", "ppt", "pptx",
    "zip", "tar", "gz", "tgz", "7z", "rar",
    "mp4", "mov", "webm", "m4v",
  ]);
  const DELIV_BADGE_META = {
    pdf: { badge: "PDF", tone: "is-pdf", canPreview: true },
    csv: { badge: "CSV", tone: "is-table", canPreview: true },
    tsv: { badge: "TSV", tone: "is-table", canPreview: true },
    xls: { badge: "XLS", tone: "is-table", canPreview: false },
    xlsx: { badge: "XLSX", tone: "is-table", canPreview: false },
    doc: { badge: "DOC", tone: "is-doc", canPreview: false },
    docx: { badge: "DOCX", tone: "is-doc", canPreview: false },
    ppt: { badge: "PPT", tone: "is-slide", canPreview: false },
    pptx: { badge: "PPTX", tone: "is-slide", canPreview: false },
    zip: { badge: "ZIP", tone: "is-zip", canPreview: false },
    tar: { badge: "TAR", tone: "is-zip", canPreview: false },
    gz: { badge: "GZ", tone: "is-zip", canPreview: false },
    tgz: { badge: "TGZ", tone: "is-zip", canPreview: false },
    "7z": { badge: "7Z", tone: "is-zip", canPreview: false },
    rar: { badge: "RAR", tone: "is-zip", canPreview: false },
    mp4: { badge: "MP4", tone: "is-zip", canPreview: false },
    mov: { badge: "MOV", tone: "is-zip", canPreview: false },
    webm: { badge: "WEBM", tone: "is-zip", canPreview: false },
    m4v: { badge: "M4V", tone: "is-zip", canPreview: false },
    tex: { badge: "TeX", tone: "is-code", canPreview: true },
    bib: { badge: "BIB", tone: "is-code", canPreview: true },
    ipynb: { badge: "IPYNB", tone: "is-code", canPreview: true },
    html: { badge: "HTML", tone: "is-code", canPreview: true },
    htm: { badge: "HTML", tone: "is-code", canPreview: true },
    json: { badge: "JSON", tone: "is-code", canPreview: true },
    md: { badge: "MD", tone: "is-doc", canPreview: true },
    markdown: { badge: "MD", tone: "is-doc", canPreview: true },
    png: { badge: "IMG", tone: "is-doc", canPreview: true },
    jpg: { badge: "IMG", tone: "is-doc", canPreview: true },
    jpeg: { badge: "IMG", tone: "is-doc", canPreview: true },
    gif: { badge: "IMG", tone: "is-doc", canPreview: true },
    webp: { badge: "IMG", tone: "is-doc", canPreview: true },
    svg: { badge: "SVG", tone: "is-code", canPreview: true },
  };
  const DELIV_VALID_EXT_RE = /\.(?:[A-Za-z][A-Za-z0-9]{0,9}|7z)$/i;
  const DELIV_SYS_PATH_RE = /^\/(?:dev|proc|sys|bin|sbin|usr\/bin|usr\/sbin|usr\/local\/bin)\//i;
  const DELIV_INTERNAL_RE = /[\\\/]\.(?:claude|codex|collie|gemini)[\\\/]/i;
  const DELIV_MD_ANGLE_RE = /!?\[[^\]\n]*\]\(<(?:file:\/\/\/?)?((?:~[\\/]|\/|[A-Za-z]:[\\/])[^>#\r\n]+)(?:#[^>\r\n]*)?>\)/gi;
  const DELIV_MD_LINK_RE = /!?\[[^\]\n]*\]\((?:file:\/\/\/?)?((?:~[\\/]|\/|[A-Za-z]:[\\/])[^)\s"#]+)(?:#[^)\s"]*)?\)/gi;
  const DELIV_IMG_TOKEN_RE = /\[image:((?:~[\\/]|\/|[A-Za-z]:[\\/])[^\]\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp))\]/gi;
  const DELIV_ANGLE_RE = /(?<!\]\()<(?:file:\/\/\/?)?((?:~[\\/]|\/|[A-Za-z]:[\\/])[^>#\r\n]+\.(?:[A-Za-z][A-Za-z0-9]{0,9}|7z))(?:#[^>\r\n]*)?>/gi;
  const DELIV_SPACED_RE = /(?:^|[\s(（"':：])((?:~[\\/]|\/(?:Users|home|root|tmp|var|opt|private)[\\/]|[A-Za-z]:[\\/])[^\r\n`"'<>|*?]+\.(?:pdf|docx?|xlsx?|pptx?|csv|tsv|zip|tar|tgz|gz|7z|rar|mp4|mov|webm|m4v))(?=$|[\s)）"'，。,;；])/gim;
  const DELIV_BARE_RE = /(?:^|[\s(（：，、；>])((?:(?:~|\/)[\w.\-+@%~\u4e00-\u9fff\/\\]*|[A-Za-z]:[\\/][\w.\-+@%~\u4e00-\u9fff\/\\]*)[\\/][\w.\-+@%~\u4e00-\u9fff]+\.(?:[A-Za-z][A-Za-z0-9]{0,9}|7z))(?![\w\/\\])/g;

  function delivExtOf(p) {
    const clean = String(p || "").split(/[?#]/)[0].replace(/:\d+(?:[-:]\d+)?$/, "");
    const dot = clean.lastIndexOf(".");
    return dot >= 0 ? clean.slice(dot + 1).toLowerCase() : "";
  }
  function delivStripFileURI(raw) {
    let s = String(raw || "").trim();
    if (s.startsWith("<") && s.endsWith(">")) s = s.slice(1, -1).trim();
    if (/^file:\/\//i.test(s)) {
      s = s.replace(/^file:\/\/\/(?=[A-Za-z]:[\\/])/i, "").replace(/^file:\/\//i, "");
      try { s = decodeURI(s); } catch {}
    } else if (/%[0-9A-Fa-f]{2}/.test(s)) {
      try { s = decodeURI(s); } catch {}
    }
    return s.replace(/(?:#L\d+(?:-L?\d+)?|:\d+(?:[-:]\d+)?)$/i, "").trim();
  }
  function delivValidFilePath(p, allowInternal = false) {
    if (!p || p.length > 512) return false;
    if (/^https?:\/\//i.test(p) || /^[A-Za-z][A-Za-z0-9+.-]{1,}:/.test(p)) return false;
    if (p.startsWith("//") || /[\u0000-\u001F<>"'`*?;$&|()]/.test(p)) return false;
    if (DELIV_SYS_PATH_RE.test(p)) return false;
    if (!allowInternal && DELIV_INTERNAL_RE.test(p)) return false;
    if (!DELIV_VALID_EXT_RE.test(p)) return false;
    const stripped = p.replace(/^(?:~[\\/]|[A-Za-z]:[\\/]|\/)/, "");
    const segs = stripped.split(/[\\/]/);
    if (segs.some((seg) => !seg || seg === "." || /^\.{2,}$/.test(seg))) return false;
    return true;
  }
  function delivResolveStructuredPath(raw, cwd = "") {
    const s = delivStripFileURI(raw);
    if (!s || /^[A-Za-z][A-Za-z0-9+.-]{1,}:/.test(s) || /^https?:\/\//i.test(s)) return "";
    if (/^(?:~[\\/]|\/|[A-Za-z]:[\\/])/.test(s)) {
      return delivValidFilePath(s, true) ? s : "";
    }
    if (s.startsWith("-") || /[\u0000-\u001F<>"'`*?;$&|()]/.test(s)) return "";
    const rel = s.replace(/^(?:\.[\\/])+/, "");
    if (!rel || !DELIV_VALID_EXT_RE.test(rel)) return "";
    if (rel.split(/[\\/]/).some((seg) => !seg || seg === "." || /^\.{2,}$/.test(seg))) return "";
    const base = String(cwd || "").trim().replace(/[\\/]+$/, "");
    if (!base) return rel;
    const sep = /^[A-Za-z]:[\\/]/.test(base) ? "\\" : "/";
    const joined = base + sep + rel.replace(/[\\/]/g, sep);
    return delivValidFilePath(joined, true) ? joined : "";
  }
  function delivParseInlineCode(raw) {
    const s = delivStripFileURI(raw);
    if (!s || !/^(?:~[\\/]|\/|[A-Za-z]:[\\/])/.test(s)) return "";
    const isWin = /^[A-Za-z]:[\\/]/.test(s);
    if (!isWin && /\s/.test(s) && !s.startsWith("~/") && !s.startsWith("/Users/") && !s.startsWith("/home/") && !s.startsWith("/tmp/")) return "";
    return delivValidFilePath(s, false) ? s : "";
  }
  function extractDeliverablePathsFromText(text) {
    if (!text) return [];
    const stripped = String(text).replace(/```[\s\S]*?(```|$)/g, " ");
    const hits = [];
    const push = (raw, allowInternal = false) => {
      const p = delivStripFileURI(raw);
      if (delivValidFilePath(p, allowInternal)) hits.push(p);
    };
    for (const m of stripped.matchAll(DELIV_MD_ANGLE_RE)) push(m[1], false);
    for (const m of stripped.matchAll(DELIV_MD_LINK_RE)) push(m[1], false);
    for (const m of stripped.matchAll(DELIV_IMG_TOKEN_RE)) push(m[1], true);
    for (const m of stripped.matchAll(/`([^`\n]+)`/g)) {
      const p = delivParseInlineCode(m[1]);
      if (p) hits.push(p);
    }
    const noLinks = stripped
      .replace(/!?\[[^\]\n]*\]\(<[^>\r\n]+>\)/g, " ")
      .replace(/!?\[[^\]\n]*\]\([^)\n]+\)/g, " ")
      .replace(/`[^`\n]+`/g, " ");
    for (const m of noLinks.matchAll(DELIV_ANGLE_RE)) push(m[1], false);
    for (const m of noLinks.matchAll(DELIV_SPACED_RE)) push(m[1], false);
    for (const m of noLinks.matchAll(DELIV_BARE_RE)) push(m[1], false);
    return hits;
  }
  function deliverableMachineObj(machineId) {
    const id = String(machineId || "").trim();
    return (state.machines || []).find((m) => (m.local ? "" : m.id) === id || m.id === id) || null;
  }
  function deliverableMachineLabel(machineId) {
    const id = String(machineId || "").trim();
    const m = deliverableMachineObj(id);
    if (m?.name) return m.name;
    return id || "Hub";
  }
  function normDeliverableKey(machine, path) {
    const mId = String(machine || "").trim();
    const mObj = deliverableMachineObj(mId);
    let norm = tilde(delivStripFileURI(path), mObj?.home);
    norm = norm.replace(/\\/g, "/").replace(/\/+/g, "/").replace(/\/\.\//g, "/").replace(/\/$/, "");
    if (/^[A-Za-z]:\//.test(norm) || /^windows/i.test(mObj?.os || "")) {
      norm = norm.toLowerCase();
    }
    return `${mId}\0${norm}`;
  }
  function collectWorkerDeliverables(workerNames, reportEvents = []) {
    const names = [...new Set((workerNames || []).filter((n) => n && n !== ROUTER && !n.startsWith("h:")))];
    if (!names.length) return [];
    const seen = new Set();
    const out = [];
    const addItem = (rawPath, machine, label = "") => {
      if (!rawPath || out.length >= 24) return;
      const mId = String(machine || "").trim();
      const key = normDeliverableKey(mId, rawPath);
      if (seen.has(key)) return;
      seen.add(key);
      const ext = delivExtOf(rawPath);
      const isVid = Boolean(window.CollieArtifacts?.isVideoPath?.(rawPath));
      const baseMeta = DELIV_BADGE_META[ext] || {
        badge: (ext || "FILE").slice(0, 5).toUpperCase(),
        tone: "is-code",
        canPreview: !isVid && !DELIV_DL_ONLY_EXTS.has(ext),
      };
      const mObj = deliverableMachineObj(mId);
      const fname = rawPath.split(/[\\/]/).pop() || rawPath;
      out.push({
        path: rawPath,
        machine: mId,
        machineLabel: deliverableMachineLabel(mId),
        name: (label && label.trim() && label.trim() !== rawPath) ? label.trim() : fname,
        fname,
        shortPath: tilde(rawPath, mObj?.home),
        ext,
        meta: baseMeta,
        canPreview: Boolean(baseMeta.canPreview && !isVid && !DELIV_DL_ONLY_EXTS.has(ext)),
      });
    };
    for (const name of names) {
      const rawW = (sup.workers || []).find((x) => x.name === name);
      const w = resolveWorker(rawW);
      const defMachine = String(w?.machine || "");
      const cwd = w?.cwd || "";
      if (Array.isArray(w?.artifacts)) {
        for (const a of w.artifacts) {
          const isStr = typeof a === "string";
          const rawUri = isStr ? a : (a?.uri || a?.path || "");
          const resolved = delivResolveStructuredPath(rawUri, cwd);
          if (!resolved) continue;
          const itemMachine = !isStr && a?.machine != null ? String(a.machine) : defMachine;
          addItem(resolved, itemMachine, isStr ? "" : (a?.name || ""));
        }
      }
      if (w?.last_report) {
        for (const p of extractDeliverablePathsFromText(w.last_report)) {
          addItem(p, defMachine);
        }
      }
      for (const ev of reportEvents) {
        if (ev?.ref !== name || !ev.text) continue;
        for (const p of extractDeliverablePathsFromText(ev.text)) {
          addItem(p, defMachine);
        }
      }
    }
    return out;
  }
  function renderDeliverablesStrip(stripId, items) {
    if (!items || !items.length) return "";
    const isOpen = openDeliverables.has(stripId);
    const chevSvg = `<svg class="deliv-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 6l6 6-6 6"/></svg>`;
    const fileIco = `<svg class="deliv-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>`;
    const eyeIco = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2 12s3.6-6.5 10-6.5S22 12 22 12s-3.6 6.5-10 6.5S2 12 2 12z"/><circle cx="12" cy="12" r="2.8"/></svg>`;
    const dlIco = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3v12m0 0l-4-4m4 4l4-4"/><path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/></svg>`;
    const previewChips = items.slice(0, 2).map((it) => `<span class="deliv-chip">${esc(it.fname)}</span>`).join("")
      + (items.length > 2 ? `<span class="deliv-more">+${items.length - 2}</span>` : "");
    const rowsHtml = items.map((it) => `<div class="deliv-item" data-deliv-open="${esc(it.path)}" data-deliv-machine="${esc(it.machine)}" title="${esc(it.machineLabel + " · " + it.shortPath)}">`
      + `<span class="deliv-ext ${esc(it.meta.tone)}">${esc(it.meta.badge)}</span>`
      + `<span class="deliv-main"><span class="deliv-name">${esc(it.name)}</span><span class="deliv-path mono">${esc(it.shortPath)}</span></span>`
      + `<span class="deliv-machine" title="来源机器：${esc(it.machineLabel)}">${esc(it.machineLabel)}</span>`
      + `<span class="deliv-acts">`
      + (it.canPreview ? `<button type="button" class="deliv-btn" data-deliv-preview="${esc(it.path)}" data-deliv-machine="${esc(it.machine)}" title="在线预览" aria-label="在线预览">${eyeIco}</button>` : "")
      + `<button type="button" class="deliv-btn" data-deliv-dl="${esc(it.path)}" data-deliv-machine="${esc(it.machine)}" title="下载到本地" aria-label="下载到本地">${dlIco}</button>`
      + `</span></div>`).join("");
    return `<details class="deliv-strip" data-deliv-id="${esc(stripId)}"${isOpen ? " open" : ""}>`
      + `<summary class="deliv-sum">${chevSvg}${fileIco}<span class="deliv-title">交付物</span><span class="deliv-count">${items.length}</span><span class="deliv-previews">${previewChips}</span></summary>`
      + `<div class="deliv-list">${rowsHtml}</div></details>`;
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
    openFile(path, triggerEl);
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
  const superMdCache = new Map();
  const superUserCache = new Map();
  function cachedCollieMd(e) {
    const text = e.text || "";
    const key = (e.id || "") + "\0" + text;
    let hit = superMdCache.get(key);
    if (!hit) {
      const rendered = md(text);
      hit = { rendered, media: `${imagesIn(text)}${artifactsIn(text, rendered)}` };
      if (superMdCache.size >= 600) superMdCache.delete(superMdCache.keys().next().value);
      superMdCache.set(key, hit);
    }
    return hit;
  }
  function cachedUserText(text, foldKey) {
    const isOpen = expandedUserMsgs.has(foldKey) ? 1 : 0;
    const rSig = roleNamesSig();
    const key = `${foldKey}\0${isOpen}\0${rSig}\0${text || ""}`;
    let hit = superUserCache.get(key);
    if (hit === undefined) {
      hit = userText(text, foldKey, { highlightRoles: true });
      if (superUserCache.size >= 600) superUserCache.delete(superUserCache.keys().next().value);
      superUserCache.set(key, hit);
    }
    return hit;
  }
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
  const CHATTER = /\s(完成了一轮|等你确认|已停止|已退出|回来了（herdr 恢复了它的窗格）)$/;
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
  function saveOutbox() {
    try {
      sessionStorage.setItem("collie.outbox", JSON.stringify(pendingSays.filter((m) => !m.id)));
    } catch {}
  }
  // Items dismissed locally via × or 已看 before the hub's next stream frame lands.
  const dismissedLocal = new Set();
  // Optimistic local picks for --opt cards before the hub's next stream frame lands.
  const pickedReplyOpts = new Map(); // entryId -> { state, text, at, sending }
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
    if (view === "collie") renderSuper();
    try {
      await api("/api/super/dismiss", { body: { id } });
    } catch (err) {
      dismissedLocal.delete(id);
      renderSide();
      if (view === "collie") renderSuper();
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
    if (view === "collie") renderSuper();
    try {
      await api("/api/super/dismiss-all", { body: { thread: "chat:main" } });
    } catch (err) {
      for (const id of ids) dismissedLocal.delete(id);
      renderSide();
      if (view === "collie") renderSuper();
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
    for (const e of older) {
      if (e.id) seenSuperIds.add(e.id);
    }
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
          for (const be of add) { if (be.id) seenSuperIds.add(be.id); }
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
  const seenSuperIds = new Set();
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
      if (view === "collie") renderSuper(o);
      return;
    }
    if (superRenderQueued) return;
    superRenderQueued = true;
    const id = requestAnimationFrame(() => {
      superRenderRAF = 0;
      superRenderQueued = false;
      const o = superRenderPendingOpts;
      superRenderPendingOpts = null;
      if (view === "collie") renderSuper(o);
    });
    if (superRenderQueued) superRenderRAF = id;
  }

  function renderSuper(force) {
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
    if (!superPrimed && sup.entries.length) {
      for (const e of sup.entries) { if (e.id) seenSuperIds.add(e.id); }
      superPrimed = true;
    } else if (superPrimed && sup.entries.length) {
      let newestCollie = null;
      for (const e of sup.entries) {
        if (e.id && !seenSuperIds.has(e.id)) {
          seenSuperIds.add(e.id);
          if (e.role === "collie") newestCollie = e;
        }
      }
      if (newestCollie?.id) newestCollieId = newestCollie.id;
    }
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

    const active = sup.workers.filter((w) => !w.ended);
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
      pushChunk("hello", `<div class="hello"><img src="/icon.svg" alt="">
        <h3>一个总控台，调度所有电脑上的 Agent</h3>
        <p>直接把目标告诉 Collie。它会结合长期记忆理解上下文、拆解子任务，在你的 Mac、Windows 或开发机上并行调度 Claude、Codex 与 Antigravity，只在需要你拍板或验收时汇报。</p>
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
            const lbl = isSuperseded ? "已被新选项顶替"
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
      // Sync user-expanded collie-proc drawers & deliverables strips currently in DOM before rebuilding
      if (box.querySelectorAll) {
        for (const d of box.querySelectorAll("details.collie-proc")) {
          const pid = d.dataset?.procId;
          if (!pid) continue;
          if (d.open) openSuperProcs.add(pid);
          else openSuperProcs.delete(pid);
        }
        for (const d of box.querySelectorAll("details.deliv-strip")) {
          const did = d.dataset?.delivId;
          if (!did) continue;
          if (d.open) openDeliverables.add(did);
          else openDeliverables.delete(did);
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
        const { rendered, media } = cachedCollieMd(e);
        const tailExtras = `${media}${replyOpts(e, ei)}${superMsgActs(e, at)}`;
        const resHTML = `<div class="say${cont ? " cont" : ""}${inDrawer ? " in-proc" : ""}"><span class="avatar">${cont ? "" : `<img src="/icon.svg" alt="">`}</span><div class="msg assistant" data-id="${esc(e.id)}"${at ? ` title="${esc(fullTime(at))}"` : ""}>${quote(e)}${rendered}${tailExtras}</div></div>`;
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
        const workerNames = [...new Set(evList.map((e) => {
          const rName = e.ref || "";
          if (!rName || rName === ROUTER || rName.startsWith("h:")) return "";
          if (rName.startsWith("x:") || rName.startsWith("p:")) {
            const tm = (e.text || "").match(/「([^」]{1,28})」/);
            return tm ? tm[1] : "";
          }
          return rName;
        }).filter(Boolean))].slice(0, 3);
        const sumParts = [];
        if (interimN) sumParts.push(`${interimN} 条中间进展`);
        if (evList.length) sumParts.push(`${evList.length} 条调度轨迹${workerNames.length ? "（" + workerNames.join("、") + "）" : ""}`);
        let procInner = "", procPrev = "";
        for (const { e, ei } of procItems) {
          const cont = e.role === "collie" && procPrev === "collie";
          procPrev = e.role;
          procInner += e.role === "collie" ? renderCollieSay(e, ei, cont, true) : renderEventItem(e);
        }
        pushChunk(
          `proc:${procKey}`,
          `<details class="turn-proc collie-proc" data-proc-id="${esc(procKey)}" ${openSuperProcs.has(procKey) ? "open" : ""}>`
          + `<summary><svg class="tp-chev" viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg><span class="tp-title">调度与执行过程</span>`
          + `<span class="tp-sub">${esc(sumParts.join(" · "))}${errN ? ` · <b class="errs">${errN} 次异常</b>` : ""}</span>`
          + `</summary><div class="turn-proc-body collie-proc-body">${procInner}</div></details>`
        );
        prev = "event";
      };

      const emitDeliverablesForProc = (procItems, anchorId) => {
        if (!procItems.length) return;
        const workerNames = [];
        const reportEvents = [];
        for (const it of procItems) {
          const ev = it.e;
          if (ev.role !== "event" || !ev.ref || ev.ref === ROUTER || ev.ref.startsWith("h:") || ev.ref.startsWith("x:") || ev.ref.startsWith("p:")) continue;
          workerNames.push(ev.ref);
          if (ev.tone === "done" || ev.tone === "blocked") reportEvents.push(ev);
        }
        if (!workerNames.length) return;
        const items = collectWorkerDeliverables(workerNames, reportEvents);
        if (!items.length) return;
        const stripId = "dlv-" + (anchorId || procItems[0].e.id || procItems[0].ei);
        pushChunk(`deliv:${stripId}`, renderDeliverablesStrip(stripId, items));
      };

      const flushUnanchoredProc = (procBuf, isLiveTail) => {
        if (!procBuf.length) return;
        const snapshot = procBuf.slice();
        if (isLiveTail || !prefs.fold()) {
          for (const it of procBuf) emitRawItem(it);
          emitDeliverablesForProc(snapshot, snapshot[snapshot.length - 1]?.e?.id || snapshot[0]?.ei);
          procBuf.length = 0;
          return;
        }
        // Historical unanchored span (e.g. context handover warning or interrupted turn before a
        // formal answer arrived): fold pure events, but never hide any Collie text that had no
        // formal conclusion after it!
        const hasCollieText = procBuf.some((x) => x.e.role === "collie");
        if (!hasCollieText) {
          emitProcDrawer(procBuf, null);
          emitDeliverablesForProc(snapshot, snapshot[0]?.e?.id || snapshot[0]?.ei);
        } else {
          let evBuf = [];
          for (const it of procBuf) {
            if (it.e.role === "event") {
              evBuf.push(it);
            } else {
              if (evBuf.length) {
                emitProcDrawer(evBuf, it);
                emitDeliverablesForProc(evBuf, evBuf[0]?.e?.id || evBuf[0]?.ei);
                evBuf = [];
              }
              emitRawItem(it);
            }
          }
          if (evBuf.length) {
            emitProcDrawer(evBuf, null);
            emitDeliverablesForProc(evBuf, evBuf[0]?.e?.id || evBuf[0]?.ei);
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
          pushChunk(
            `user:${e.id || e.body?.client_id || vi}`,
            `<div class="mine"><div class="msg user" data-id="${esc(e.id)}"${at ? ` title="${esc(fullTime(at))}"` : ""}>${quote(e)}${cachedUserText(e.text, "s:" + (e.id || vi))}</div>${receipt ? `<small class="send-state">${receipt}</small>` : ""}${superMineActs(e, at)}</div>`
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
          if (combinedProc.length) {
            emitDeliverablesForProc(combinedProc, formalItems[0]?.e?.id || combinedProc[0]?.e?.id || combinedProc[0]?.ei);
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
        pushChunk("live", `<div class="collie-live"><span class="avatar"><img src="/icon.svg" alt=""></span><div class="collie-live-pill"><span class="dot ${esc(dotSt)}"></span><span>${esc(liveLabel)}</span></div></div>`);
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
    const html = chunks.map((c) => c.html).join("");
    const activeInline = activeInlineDecisionInput(box);
    let preservedActiveInline = false;
    if (html !== superSig || forceDom) {
      superSig = html;
      if (activeInline && patchSuperAroundActiveInline(box, scroller, html, activeInline)) {
        preservedActiveInline = true;
        box._chunkMap = null;
      } else if (!forceDom && typeof Node !== "undefined" && box instanceof Node && patchSuperChunks(box, chunks)) {
        syncInlineDecisionInputs(box);
      } else {
        box.innerHTML = html;
        indexSuperChunks(box, chunks);
        syncInlineDecisionInputs(box);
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
    const delivDl = e.target.closest("[data-deliv-dl]");
    if (delivDl) {
      e.preventDefault();
      e.stopPropagation();
      openDeliverable(delivDl.dataset.delivDl, delivDl.dataset.delivMachine, delivDl, true);
      return;
    }
    const delivPrev = e.target.closest("[data-deliv-preview]");
    if (delivPrev) {
      e.preventDefault();
      e.stopPropagation();
      openDeliverable(delivPrev.dataset.delivPreview, delivPrev.dataset.delivMachine, delivPrev, false);
      return;
    }
    const delivRow = e.target.closest("[data-deliv-open]");
    if (delivRow) {
      e.preventDefault();
      openDeliverable(delivRow.dataset.delivOpen, delivRow.dataset.delivMachine, delivRow.querySelector("[data-deliv-dl]"), false);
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
    pop.hidden = !open;
    btn?.classList.toggle("open", open);
    if (!open) return;
    const f = $("#router-quick-form");
    let s;
    try { s = (await api("/api/super/settings")).settings; }
    catch (err) { toast(err.message, "attn"); pop.hidden = true; btn?.classList.remove("open"); return; }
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
  function saveSuperDraft() {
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
    } catch {}
  }
  function clearSuperDraft() {
    try { sessionStorage.removeItem(SUPER_DRAFT_KEY); } catch {}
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
  const SEL_QUOTE_IGNORE = ".re, .msg-acts, .reply-opts, .decision-wrap, .reply-receipt, .artifact-cards, .deliv-strip, button, input, textarea, select";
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

  async function sendSuper(text, re, restoreRe) {
    const ov = overrideOpen && target ? { ...target } : null;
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
    const mine = { id: "", role: "user", text, at: new Date().toISOString(), re: normRe, body };
    pendingSays.push(mine);
    try {
      await postSay(mine);
    } catch (err) {
      if (restoreRe && normRe && !replyTo) {
        const orig = chatEntries().find((x) => x.id === normRe.entry) || normRe;
        setReply(orig, { focus: false, ...(normRe.excerpt ? { excerptText: normRe.text } : {}) });
      }
      throw err;
    }
    // Single-use override: reset back to automatic dispatch right after sending!
    if (overrideOpen) {
      overrideOpen = false;
      target = null;
      renderTarget();
    }
    return mine.phase !== "uncertain";
  }

  async function postSay(mine) {
    if (mine.phase === "sending") return;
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
      if (!pendingSays.includes(mine)) return;
      if (err.status >= 400 && err.status < 500) {
        pendingSays = pendingSays.filter((m) => m !== mine);
        throw new Error("发送失败：" + err.message);
      }
      mine.phase = "uncertain";
    } finally {
      clearTimeout(timer);
      saveOutbox();
      renderSide();
      if (view === "collie") renderSuper();
    }
  }

  $("#super-thread").addEventListener("click", async (ev) => {
    const retry = ev.target.closest("[data-retry-say]");
    if (retry) {
      const mine = pendingSays.find((m) => m.body.client_id === retry.dataset.retrySay);
      if (mine) {
        try { await postSay(mine); }
        catch (err) {
          if (!$("#super-input").value) { $("#super-input").value = mine.text; $("#super-input").dispatchEvent(new Event("input")); }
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
      ev.preventDefault();
      openInlineDecisionId = "";
      composingInlineId = "";
      renderSuper();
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
    if (openInlineDecisionId === id) openInlineDecisionId = "";
    if (replyTo?.entry === id) setReply(null);
    pickedReplyOpts.set(id, { state: "picked", text, at: new Date().toISOString(), sending: true });
    const e = chatEntries().find((x) => x.id === id);
    try {
      const received = await sendSuper(text, e ? { entry: e.id, who: "Collie", text: e.text } : { entry: id, who: "Collie", text: "" }, false);
      if (!received) { pickedReplyOpts.delete(id); renderSuper(); return; }
      const curPick = pickedReplyOpts.get(id);
      if (curPick) curPick.sending = false;
    } catch (err) {
      pickedReplyOpts.delete(id);
      renderSuper();
      toast(err.message, "attn");
    }
  });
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
    }
  });
  $("#super-thread").addEventListener("submit", async (ev) => {
    const form = ev.target.closest?.("form.reply-inline[data-inline-box]");
    if (!form) return;
    ev.preventDefault();
    const id = form.dataset.inlineBox;
    const inp = form.querySelector("input[data-inline-input]");
    const text = (inp?.value || "").trim();
    if (!text) return;
    openInlineDecisionId = "";
    if (composingInlineId === id) composingInlineId = "";
    inlineDecisionDrafts.delete(id);
    if (replyTo?.entry === id) setReply(null);
    const e = chatEntries().find((x) => x.id === id);
    const opts = Array.isArray(e?.options) ? e.options : [];
    const hitOpt = opts.find((o) => o === text);
    pickedReplyOpts.set(id, { state: hitOpt ? "picked" : "custom", text, at: new Date().toISOString(), sending: true });
    try {
      const received = await sendSuper(text, e ? { entry: e.id, who: "Collie", text: e.text } : { entry: id, who: "Collie", text: "" }, false);
      if (!received) { pickedReplyOpts.delete(id); renderSuper(); return; }
      const curPick = pickedReplyOpts.get(id);
      if (curPick) curPick.sending = false;
    } catch (err) {
      pickedReplyOpts.delete(id);
      inlineDecisionDrafts.set(id, text);
      openInlineDecisionId = id;
      renderSuper();
      toast(err.message, "attn");
    }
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
    const { active, html } = renderSuperRoleHighlightHTML(input.value || "");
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
      pop.hidden = true;
      pop.innerHTML = "";
      return;
    }
    const active = Math.max(0, Math.min(roleMentionState.activeIdx, roleMentionState.items.length - 1));
    roleMentionState.activeIdx = active;
    pop.innerHTML = roleMentionState.items.map((r, i) => {
      const isAct = i === active;
      const meta = roleMentionMetaLabel(r);
      return `<button type="button" class="rm-item${isAct ? " is-active" : ""}" role="option" aria-selected="${isAct ? "true" : "false"}" data-role-idx="${i}">`
        + `<div class="rm-top"><span class="rm-name">@${esc(r.name)}</span>${meta ? `<span class="rm-meta">${esc(meta)}</span>` : ""}</div>`
        + (r.note ? `<div class="rm-note">${esc(r.note)}</div>` : "")
        + `</button>`;
    }).join("");
    pop.hidden = false;
    const actEl = pop.querySelector?.(`.rm-item[data-role-idx="${active}"]`);
    actEl?.scrollIntoView?.({ block: "nearest" });
  }

  function refreshRoleMentionPop() {
    const input = $("#super-input");
    if (!input || input.disabled) { closeRoleMention(); return; }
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
    superInputEl.addEventListener("input", () => { refreshRoleMentionPop(); syncSuperRoleHighlight(); });
    superInputEl.addEventListener("scroll", () => syncSuperRoleHighlightScroll(), { passive: true });
    superInputEl.addEventListener("click", () => refreshRoleMentionPop());
    superInputEl.addEventListener("keyup", (e) => {
      if (roleMentionState.open && ["ArrowUp", "ArrowDown", "Enter", "Tab", "Escape"].includes(e.key)) return;
      refreshRoleMentionPop();
    });
    superInputEl.addEventListener("blur", () => closeRoleMention());
    window.addEventListener("resize", () => syncSuperRoleHighlight(), { passive: true });
    superInputEl.addEventListener("keydown", (e) => {
      if (!roleMentionState.open || !roleMentionState.items.length) return;
      if (e.isComposing || e.keyCode === 229) return;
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

  bindComposer($("#super-composer"), $("#super-input"), async (text) => {
    closeRoleMention();
    const re = replyTo;
    setReply(null, { focus: false });
    await sendSuper(text, re, true);
    clearSuperDraft();
  }, (draftText) => resolveSuperUploadMachine(draftText));


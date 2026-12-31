  // ───────────────────────────── Collie (super-agent) view
  const expandedEvents = new Set();
  const workerDetailCache = new Map(); // workerName -> full worker object
  const workerDetailState = new Map(); // workerName -> "loading" | "error"
  const EV_TEXT_KIND_RE = /^(?:正在启动|续上|续派至)\s+[^：\r\n]*?（(codex|agy|antigravity|claude|gemini)(?:\s*@[^）]*)?）：/i;
  function agentGlyphKind(raw) {
    const k = engineKey(String(raw || "").trim().toLowerCase());
    return (k === "codex" || k === "agy" || k === "claude" || k === "gemini") ? k : "";
  }
  function agentGlyphLabel(kind) {
    return AGENT_LABEL[kind] || (kind === "gemini" ? "Gemini" : KIND_LABEL[kind] || kind);
  }
  function agentKindFromExtId(id) {
    const local = String(id || "").split("@")[0].trim();
    if (local.startsWith("cx-")) return "codex";
    if (local.startsWith("ag-")) return "agy";
    if (local.startsWith("cl-") || local.startsWith("cd-")) return "claude";
    if (local.startsWith("gm-")) return "gemini";
    return "";
  }
  function agentKindFromEventText(text) {
    const m = EV_TEXT_KIND_RE.exec(String(text || "").trim());
    return m ? agentGlyphKind(m[1]) : "";
  }
  function renderAgentLeadHTML(kind, tone, extraCls = "") {
    const k = agentGlyphKind(kind);
    if (!k || !GLYPHS[k]) return `<span class="dot ${esc(tone)}"></span>`;
    const lbl = agentGlyphLabel(k);
    return `<span class="ev-agent is-${esc(tone)}${extraCls ? " " + extraCls : ""}" data-agent-kind="${esc(k)}" title="${esc(lbl)}" aria-label="${esc(lbl)}">${GLYPHS[k]}</span>`;
  }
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
    "apk", "exe", "msi", "dmg", "ipa", "deb", "rpm",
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
    const ext = delivExtOf(path);
    const isVid = Boolean(window.CollieArtifacts?.isVideoPath?.(path));
    const canPreview = !isVid && !DELIV_DL_ONLY_EXTS.has(ext);
    const rawMachine = machine === undefined || machine === null ? undefined : (String(machine) === "hub" ? "" : String(machine));
    const knownMachine = (typeof rawMachine === "string" && rawMachine.includes("!"))
      ? rawMachine
      : (inferMachineByPath(path) ?? rawMachine);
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
    const rk = engineKey(r?.kind) || "codex";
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

  const INLINE_INPUT_MAX_H = 152;
  function growInlineInput(el) {
    if (!el || !el.style) return;
    el.style.height = "auto";
    const sh = Number(el.scrollHeight) || 0;
    if (sh > 0) {
      const h = Math.min(sh, INLINE_INPUT_MAX_H);
      el.style.height = `${h}px`;
      el.style.overflowY = sh > INLINE_INPUT_MAX_H ? "auto" : "hidden";
    } else {
      el.style.height = "";
      el.style.overflowY = "hidden";
    }
  }
  function syncInlineDecisionInputs(root) {
    if (!root?.querySelectorAll) return;
    for (const inp of root.querySelectorAll("[data-inline-input]")) {
      const id = inp.dataset?.inlineInput;
      if (!id) continue;
      const draft = inlineDecisionDrafts.get(id) || "";
      if (document.activeElement !== inp && composingInlineId !== id && inp.value !== draft) {
        inp.value = draft;
      }
      growInlineInput(inp);
      const btn = inp.closest?.("form.reply-inline")?.querySelector(".reply-inline-send");
      if (btn) btn.disabled = !inp.value.trim();
    }
  }
  function activeInlineDecisionInput(box) {
    if (!box) return null;
    const ae = document.activeElement;
    if (ae && ae.dataset?.inlineInput && (!box.contains || box.contains(ae))) return ae;
    if (composingInlineId && box.querySelector) {
      return box.querySelector(`[data-inline-input="${CSS.escape(composingInlineId)}"]`);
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
  let prevCrewSig = "", prevCrewPopSig = "", crewPopOpen = false;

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
  let superRenderPendingOpts = null;
  const superScheduler = createFrameScheduler(STREAM_FRAME_MS, () => {
    const o = superRenderPendingOpts;
    superRenderPendingOpts = null;
    flushSnapshot(o);
  });

  function cancelScheduledSuperRender() {
    superRenderPendingOpts = null;
    superScheduler.cancel();
  }

  let renderedRoles = "";
  function flushSnapshot(opts) {
    if (sideDirty || sideVersion !== sidebarVersion()) {
      sideDirty = false;
      renderSide();
    }
    if (headDirty) {
      headDirty = false;
      if (typeof isPaneActive === "function" ? isPaneActive() : view === "pane") renderHead();
    }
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
    superScheduler.schedule();
  }

  function workerTip(w, st = workerStatus(w)) {
    const label = STATUS_LABEL[st] || st;
    const kind = KIND_LABEL[w.kind] || w.kind || "";
    const where = "@" + machineName(w.machine || "");
    return [w.name, where, kind, label].filter(Boolean).join(" · ");
  }
  let crewHoverName = "";
  let crewHoverAnchor = null;
  let crewHoverShowTimer = 0;
  let crewHoverHideTimer = 0;
  let crewHoverTick = 0;
  const crewHoverDisabled = () => Boolean(typeof matchMedia === "function" && matchMedia("(hover: none), (pointer: coarse)")?.matches);
  function workerStartMs(w) {
    const n = Number(w?.started_at);
    if (Number.isFinite(n) && n > 0) return n;
    const parsed = Date.parse(w?.created_at || "");
    return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
  }
  function formatWorkerElapsed(startMs, now = Date.now()) {
    const start = Number(startMs);
    if (!Number.isFinite(start) || start <= 0) return "";
    const sec = Math.max(0, Math.floor((now - start) / 1000));
    if (sec < 60) return `已运行 ${sec}s`;
    if (sec < 3600) return `已运行 ${Math.floor(sec / 60)}m ${sec % 60}s`;
    return `已运行 ${Math.floor(sec / 3600)}h ${Math.floor((sec % 3600) / 60)}m ${sec % 60}s`;
  }
  function workerModelLine(w) {
    const kind = KIND_LABEL[w?.kind] || w?.kind || "";
    const agent = (state.agents || []).find((a) => (w?.pane_id && a.pane_id === w.pane_id) || (w?.name && a.name === w.name && (a.machine || "") === (w?.machine || "")));
    const rawModel = String(w?.actual_model || w?.run?.[0] || agent?.run?.[0] || w?.model || "").trim();
    const rawEffort = String(w?.actual_effort || w?.run?.[1] || agent?.run?.[1] || w?.effort || "").trim();
    const cleanId = rawModel.replace(/^models\//i, "");
    const mKey = engineKey(w?.kind) + "@" + (w?.machine || "");
    const cached = modelInfo[mKey]?.resolved;
    const modelLabel = cleanId && cached?.models?.find((m) => m.id === rawModel || m.id === cleanId)?.label || cleanId;
    const hasEffortInName = Boolean(rawEffort && modelLabel && new RegExp(`\\(${rawEffort.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}\\)$`, "i").test(modelLabel));
    const modelText = modelLabel
      ? `${modelLabel}${rawEffort && !hasEffortInName ? " " + rawEffort : ""}`
      : (rawEffort ? `默认模型 ${rawEffort}` : "默认模型");
    return [kind, modelText].filter(Boolean).join(" · ");
  }
  function workerRoleLabel(w) {
    const role = String(w?.role || "").trim();
    if (!role) return "";
    const roles = Array.isArray(sup?.roles) ? sup.roles : [];
    const hit = roles.find((r) => r && (r.id === role || r.name === role));
    if (!hit) return "@" + role;
    const name = hit.name || role;
    return hit.label && hit.label !== name ? `@${name} · ${hit.label}` : "@" + name;
  }
  function workerWorkspaceSummary(w) {
    const dir = String(w?.worktree_repo || w?.cwd || "").trim();
    const proj = dir ? projectOfSession(w?.kind, w?.machine || "", w?.session || "", dir, "w:" + (w?.name || "")) : null;
    const mach = (state.machines || []).find((m) => (m.id || "") === (w?.machine || ""));
    const path = dir ? tilde(dir, mach?.home || "") : "";
    return { project: proj?.name || "", path, branch: String(w?.worktree_branch || "").trim() };
  }
  function workerTaskExcerpt(w) {
    const raw = String(w?.task || w?.topic || w?.note || "").replace(/\r\n?/g, "\n").replace(/\n{3,}/g, "\n\n").trim();
    if (!raw) return "";
    const chars = Array.from(raw);
    return chars.length > 240 ? chars.slice(0, 240).join("").trimEnd() + "…" : raw;
  }
  function renderCrewHoverCard(w) {
    const card = $("#crew-hover-card");
    if (!card || !w) return;
    const st = workerStatus(w);
    const stLabel = STATUS_LABEL[st] || st;
    const startMs = workerStartMs(w);
    const elapsed = formatWorkerElapsed(startMs);
    const mLabel = machineName(w.machine || "");
    const modelLine = workerModelLine(w);
    const roleLabel = workerRoleLabel(w);
    const ws = workerWorkspaceSummary(w);
    const excerpt = workerTaskExcerpt(w);
    const wsHTML = (ws.project || ws.path || ws.branch)
      ? `<div class="chc-row"><span class="chc-k">工作区</span><span class="chc-v"><span class="chc-ws-main">${ws.project ? `<span class="chc-tag">${esc(ws.project)}</span>` : ""}${ws.branch ? `<span class="chc-tag mono">${esc(ws.branch)}</span>` : ""}${ws.path ? `<span class="chc-path">${esc(ws.path)}</span>` : ""}</span></span></div>`
      : "";
    card.innerHTML = `<div class="chc-head">`
      + `<div class="chc-name">${esc(w.name)}</div>`
      + `<div class="chc-badges"><span class="chc-status is-${esc(st)}"><span class="dot ${esc(st)}"></span>${esc(stLabel)}</span>`
      + `${elapsed ? `<span class="chc-elapsed" data-worker-started="${Math.floor(startMs)}">${esc(elapsed)}</span>` : ""}`
      + `</div></div>`
      + `<div class="chc-meta">`
      + `<div class="chc-row"><span class="chc-k">节点</span><span class="chc-v">${esc(mLabel)}</span></div>`
      + `<div class="chc-row"><span class="chc-k">模型</span><span class="chc-v mono">${esc(modelLine)}</span></div>`
      + `${roleLabel ? `<div class="chc-row"><span class="chc-k">角色</span><span class="chc-v"><span class="chc-tag">${esc(roleLabel)}</span></span></div>` : ""}`
      + `${wsHTML}`
      + `</div>`
      + `${excerpt ? `<div class="chc-task"><div class="chc-task-label">任务摘要</div><div class="chc-task-text">${esc(excerpt)}</div></div>` : ""}`;
  }
  function positionCrewHoverCard(anchor = crewHoverAnchor) {
    const card = $("#crew-hover-card"), host = $("#v-collie");
    if (!card || !anchor || !host || card.hidden) return;
    const hr = host.getBoundingClientRect?.();
    const br = anchor.getBoundingClientRect?.();
    if (!hr || !br) return;
    const hostW = hr.width || innerWidth;
    const hostH = hr.height || innerHeight;
    const cardW = card.offsetWidth || Math.min(344, Math.max(0, hostW - 16));
    const cardH = card.offsetHeight || 180;
    const rawLeft = br.right - hr.left - cardW;
    const left = Math.max(8, Math.min(rawLeft, Math.max(8, hostW - cardW - 8)));
    let top = br.bottom - hr.top + 8;
    if (top + cardH > hostH - 8 && br.top - hr.top - cardH - 8 >= 8) {
      top = br.top - hr.top - cardH - 8;
    }
    top = Math.max(8, Math.min(top, Math.max(8, hostH - cardH - 8)));
    if (card.style) {
      card.style.left = `${Math.round(left)}px`;
      card.style.top = `${Math.round(top)}px`;
    }
  }
  function syncCrewHoverElapsed() {
    const card = $("#crew-hover-card");
    if (!card || card.hidden || document.hidden) return;
    const el = card.querySelector?.(".chc-elapsed");
    if (!el) return;
    const started = Number(el.dataset?.workerStarted || el.getAttribute?.("data-worker-started"));
    const next = formatWorkerElapsed(started);
    if (next && el.textContent !== next) el.textContent = next;
  }
  function clearCrewHoverTimers() {
    if (crewHoverShowTimer) { clearTimeout(crewHoverShowTimer); crewHoverShowTimer = 0; }
    if (crewHoverHideTimer) { clearTimeout(crewHoverHideTimer); crewHoverHideTimer = 0; }
  }
  function stopCrewHoverTick() {
    if (crewHoverTick) { clearInterval(crewHoverTick); crewHoverTick = 0; }
  }
  function hideCrewHoverCard({ immediate = false } = {}) {
    if (crewHoverShowTimer) { clearTimeout(crewHoverShowTimer); crewHoverShowTimer = 0; }
    const doHide = () => {
      crewHoverHideTimer = 0;
      stopCrewHoverTick();
      const card = $("#crew-hover-card");
      if (card) card.hidden = true;
      crewHoverAnchor?.removeAttribute?.("aria-describedby");
      crewHoverAnchor = null;
      crewHoverName = "";
    };
    if (immediate) {
      if (crewHoverHideTimer) { clearTimeout(crewHoverHideTimer); crewHoverHideTimer = 0; }
      doHide();
    } else if (!crewHoverHideTimer && crewHoverName) {
      crewHoverHideTimer = setTimeout(doHide, 140);
    }
  }
  function showCrewHoverCard(name, anchor, { immediate = false } = {}) {
    if (!name || !anchor || crewHoverDisabled() || view !== "collie" || document.hidden) return;
    if (crewHoverHideTimer) { clearTimeout(crewHoverHideTimer); crewHoverHideTimer = 0; }
    const openNow = () => {
      crewHoverShowTimer = 0;
      if (crewHoverDisabled() || view !== "collie" || document.hidden) return;
      const w = (sup.workers || []).find((x) => x.name === name && workerActive(x));
      const card = $("#crew-hover-card");
      if (!w || !card) { hideCrewHoverCard({ immediate: true }); return; }
      if (crewHoverAnchor && crewHoverAnchor !== anchor) crewHoverAnchor.removeAttribute?.("aria-describedby");
      crewHoverName = w.name;
      crewHoverAnchor = anchor;
      renderCrewHoverCard(w);
      card.hidden = false;
      anchor.setAttribute?.("aria-describedby", "crew-hover-card");
      positionCrewHoverCard(anchor);
      if (!crewHoverTick) crewHoverTick = setInterval(syncCrewHoverElapsed, 1000);
    };
    if (immediate || (crewHoverName && !$("#crew-hover-card")?.hidden)) {
      if (crewHoverShowTimer) { clearTimeout(crewHoverShowTimer); crewHoverShowTimer = 0; }
      openNow();
    } else {
      if (crewHoverShowTimer) clearTimeout(crewHoverShowTimer);
      crewHoverShowTimer = setTimeout(openNow, 110);
    }
  }
  function badgeDotFor(list) {
    if (list.some((w) => workerStatus(w) === "blocked")) return "blocked";
    if (list.some((w) => ["working", "starting"].includes(workerStatus(w)))) return "working";
    return workerStatus(list[0]) || "unknown";
  }
  function syncCrewBadgeState() {
    const btn = $("#crew-badge-btn");
    if (!btn) return;
    btn.classList?.toggle("open", crewPopOpen);
    btn.setAttribute?.("aria-expanded", String(crewPopOpen));
  }
  function positionCrewPop() {
    const pop = $("#crew-pop"), btn = $("#crew-badge-btn"), host = $("#v-collie");
    if (!pop || !btn || !host || pop.hidden) return;
    const hr = host.getBoundingClientRect?.();
    const br = btn.getBoundingClientRect?.();
    if (!hr || !br) return;
    const popW = pop.offsetWidth || Math.min(340, Math.max(0, (hr.width || innerWidth) - 16));
    const hostW = hr.width || innerWidth;
    const rawLeft = br.right - hr.left - popW;
    const left = Math.max(8, Math.min(rawLeft, Math.max(8, hostW - popW - 8)));
    const top = Math.max(8, br.bottom - hr.top + 8);
    if (pop.style) {
      pop.style.left = `${Math.round(left)}px`;
      pop.style.top = `${Math.round(top)}px`;
      const hostH = hr.height || innerHeight;
      pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(hostH - top - 12)))}px`;
    }
  }
  function renderCrewPop(active = (sup.workers || []).filter(workerActive)) {
    const pop = $("#crew-pop");
    if (!pop) return;
    const activeSplitHref = isSplitOpen() ? splitTarget.href : "";
    const sig = JSON.stringify([activeSplitHref, active.map((w) => [w.name, w.kind, w.machine, workerStatus(w), w.task || "", workerHref(w.name)])]);
    if (sig === prevCrewPopSig) return;
    prevCrewPopSig = sig;
    pop.innerHTML = `<div class="crew-pop-head"><span>执行中助手</span><span class="crew-pop-cnt">${active.length}</span></div>`
      + `<div class="crew-pop-list">${active.map((w) => {
        const st = workerStatus(w);
        const link = workerHref(w.name);
        const splitCls = activeSplitHref && link === activeSplitHref ? " is-split-active" : "";
        const mLabel = machineName(w.machine || "");
        const kLabel = KIND_LABEL[w.kind] || w.kind || "";
        const stLabel = STATUS_LABEL[st] || st;
        const inner = `<span class="dot ${esc(st)}"></span><span class="crew-pop-main"><span class="crew-pop-name">${esc(w.name)}</span><span class="crew-pop-meta"><span class="crew-pop-m">@${esc(mLabel)}</span><span class="crew-pop-kind">${esc(kLabel)}</span><span class="crew-pop-st is-${esc(st)}">${esc(stLabel)}</span></span></span>`;
        const linkHTML = link
          ? `<a class="crew-pop-link" href="${link}" data-crew-worker="${esc(w.name)}">${inner}</a>`
          : `<div class="crew-pop-link" data-crew-worker="${esc(w.name)}">${inner}</div>`;
        return `<div class="crew-pop-item${splitCls}">${linkHTML}<button type="button" class="chip-stop crew-pop-stop" data-stop-worker="${esc(w.name)}" title="停止 ${esc(w.name)}" aria-label="停止 ${esc(w.name)}">×</button></div>`;
      }).join("")}</div>`;
  }
  function toggleCrewPop(forceOpen, { restore = true } = {}) {
    const pop = $("#crew-pop"), btn = $("#crew-badge-btn");
    if (!pop) return;
    const active = (sup.workers || []).filter(workerActive);
    const next = forceOpen === undefined ? !crewPopOpen : Boolean(forceOpen);
    if (next && (!active.length || !btn)) return;
    if (next === crewPopOpen && pop.hidden === !next) return;
    if (next) {
      pop._return = document.activeElement === document.body ? btn : document.activeElement;
      const rp = $("#router-pop");
      if (rp && !rp.hidden) toggleRouterPop(false);
      if (typeof toggleNotebookPop === "function") toggleNotebookPop(false);
      if (typeof toggleQuotaPop === "function") toggleQuotaPop(false);
    } else {
      hideCrewHoverCard({ immediate: true });
    }
    crewPopOpen = next;
    pop.hidden = !next;
    syncCrewBadgeState();
    if (next) {
      prevCrewPopSig = "";
      renderCrewPop(active);
      positionCrewPop();
    } else {
      if (restore) restoreFocus(pop._return || btn);
      pop._return = null;
    }
  }
  function renderCrewUI(active = (sup.workers || []).filter(workerActive)) {
    const crewEl = $("#crew");
    if (!crewEl) return false;
    const activeSplitHref = isSplitOpen() ? splitTarget.href : "";
    let crewHTML = "";
    if (!active.length) {
      if (crewPopOpen) toggleCrewPop(false, { restore: false });
      prevCrewPopSig = "";
      crewEl.hidden = true;
    } else {
      const useBadge = active.length >= 2 || narrow();
      if (!useBadge) {
        if (crewPopOpen) toggleCrewPop(false, { restore: false });
        prevCrewPopSig = "";
        const w = active[0];
        const st = workerStatus(w);
        const link = workerHref(w.name);
        const splitCls = activeSplitHref && link === activeSplitHref ? " is-split-active" : "";
        crewHTML = `<span class="chip-wrap crew-single${splitCls}"><a class="chip" ${link ? `href="${link}"` : ""} data-crew-worker="${esc(w.name)}" aria-label="${esc(w.name)}（${esc(STATUS_LABEL[st] || st)}）"><span class="dot ${esc(st)}"></span><span class="chip-name">${esc(w.name)}</span></a><button type="button" class="chip-stop" data-stop-worker="${esc(w.name)}" title="停止 ${esc(w.name)}" aria-label="停止 ${esc(w.name)}">×</button></span>`;
      } else {
        const badgeDot = badgeDotFor(active);
        const anySplit = Boolean(activeSplitHref && active.some((w) => workerHref(w.name) === activeSplitHref));
        crewHTML = `<button type="button" class="crew-badge${anySplit ? " is-split-active" : ""}" id="crew-badge-btn" aria-controls="crew-pop" aria-expanded="false" aria-haspopup="dialog" aria-label="查看 ${active.length} 个执行中助手"><span class="dot ${esc(badgeDot)}"></span><span class="crew-badge-label">执行中</span><span class="crew-badge-sep" aria-hidden="true">·</span><span class="crew-badge-cnt">${active.length}</span><svg class="crew-badge-chev" viewBox="0 0 24 24" aria-hidden="true"><path d="M7 10l5 5 5-5"/></svg></button>`;
      }
      crewEl.hidden = false;
    }
    const crewChanged = crewHTML !== prevCrewSig;
    if (crewChanged) {
      prevCrewSig = crewHTML;
      crewEl.innerHTML = crewHTML;
    }
    if (active.length && (active.length >= 2 || narrow())) {
      syncCrewBadgeState();
      if (crewPopOpen) {
        renderCrewPop(active);
        positionCrewPop();
      }
    }
    if (crewHoverName) {
      const hovered = active.find((w) => w.name === crewHoverName);
      if (!hovered || crewHoverDisabled() || (!crewPopOpen && active.length >= 2)) {
        hideCrewHoverCard({ immediate: true });
      } else {
        renderCrewHoverCard(hovered);
        const freshAnchor = [...(crewEl.querySelectorAll?.("[data-crew-worker]") || []), ...($("#crew-pop")?.querySelectorAll?.("[data-crew-worker]") || [])]
          .find((el) => el.dataset?.crewWorker === crewHoverName);
        if (freshAnchor) {
          crewHoverAnchor = freshAnchor;
          freshAnchor.setAttribute?.("aria-describedby", "crew-hover-card");
        }
        positionCrewHoverCard(crewHoverAnchor);
      }
    }
    return crewChanged;
  }

  function renderSuper(force) {
    if (sideDirty || (superScheduler.isDirty() && sideVersion !== sidebarVersion())) {
      sideDirty = false;
      renderSide();
    }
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
    $("#router-kind").textContent = KIND_LABEL[r.kind] || r.kind || "codex";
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
    const box = $("#super-thread");
    const scroller = box.parentElement;
    bindSuperScrollGuard();
    const atBottom = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 80;
    const preAnchor = (!forceDom && !scrollBottom && !onRouteEnter && !jumpScrolling && (!atBottom || isDetached || preservePos)) ? captureSuperAnchor(box, scroller) : null;
    const crewChanged = renderCrewUI(active);
    const allEntries = chatEntries();
    let prevRole = "";
    const chunks = [];
    const nextRows = new Map();
    const day = new Date().toDateString(), roleVersion = roleNamesSig();
    const machinesSig = (state.machines || []).filter((m) => m && !m.hub).map((m) => `${m.id || ""}:${m.name || ""}:${m.os || ""}:${m.home || ""}`).join("|");
    const sourceAttr = e => e.machine ? ` data-file-machine="${esc(e.machine === "hub" ? "" : e.machine)}"` : "";
    const row = (e, context, build) => {
      if (!e.id) return build();
      const old = superRows.get(e.id);
      const version = JSON.stringify([day, e.role, e.at, e.machine, machinesSig, context]);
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
      pushChunk("hello", `<div class="hello"><img src="/icon.svg" alt="">
        <h3>一个总控台，调度所有电脑上的 Agent</h3>
        <p>直接把目标告诉 Collie。它会结合长期记忆理解上下文、拆解子任务，在你的 Mac、Windows 或开发机上并行调度 Codex 与 Antigravity，只在需要你拍板或验收时汇报。</p>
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
              `<button type="button" class="reply-opt" data-opt="${esc(o)}"><span class="reply-opt-txt">${esc(o)}</span></button>`).join("")}<button type="button" class="reply-more-btn" data-toggle-inline="${esc(e.id)}" aria-expanded="${inlineOpen ? "true" : "false"}"${inlineOpen ? " hidden" : ""}>${ICON_EDIT_MINI}<span>补充一句</span>${hasDraft ? `<span class="draft-dot" aria-label="有草稿"></span>` : ""}</button></div><form class="reply-inline" data-inline-box="${esc(e.id)}"${inlineOpen ? "" : " hidden"}><textarea class="ri-input" data-inline-input="${esc(e.id)}" rows="1" placeholder="自由输入回复…" autocomplete="off" enterkeyhint="send"></textarea><div class="reply-inline-acts"><button type="button" class="reply-inline-cancel" data-inline-cancel="${esc(e.id)}" title="收起" aria-label="收起">${ICON_X}</button><button type="submit" class="reply-inline-send" title="发送" aria-label="发送" disabled>${ICON_SEND_MINI}</button></div></form></div>`;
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
      const seenWorkerKinds = new Map();
      const resolvedEventKinds = new WeakMap();
      const HUMAN_QUOTE_WHO_RE = /^(?:你|You|你选择了|You picked|Collie|群反馈(?:·.+)?)$/i;
      const INTERNAL_CTRL_WHO_RE = /^(?:system|watchdog|worker|timer|candidate|router)$/i;
      const INTERNAL_CTRL_TEXT_RE = /^(?:watchdog:|worker\s+\S+\s+(?:no (?:output )?progress|stuck in |finished a turn|is BLOCKED|failed\b|stopped on |did not |settled with |exited\b|is back\b)|report from\s+\S+:|\[(?:system|watchdog|worker|timer|candidate)\b)/i;
      const INTERNAL_CTRL_CMD_RE = /\b(?:Check|Inspect with)\s+`[^`]*\bcollie\s+(?:show|peek|status)\b/i;
      const isInternalControlPlaneQuoteText = (rawText) => {
        const s = String(rawText || "").trim();
        return s ? (INTERNAL_CTRL_TEXT_RE.test(s) || INTERNAL_CTRL_CMD_RE.test(s)) : false;
      };
      const isHiddenSuperQuoteTarget = (ent) => Boolean(ent && ent.role !== "user" && ent.role !== "collie");
      const isDisplayableQuotePreview = (q, targetEnt) => {
        if (!q || isInternalControlPlaneQuoteText(q.text)) return false;
        if (targetEnt) return (targetEnt.role === "user" || targetEnt.role === "collie") && !isHiddenSuperQuoteTarget(targetEnt);
        return HUMAN_QUOTE_WHO_RE.test(String(q.who || "").trim());
      };
      const entryById = new Map();
      for (const item of allEntries) if (item?.id) entryById.set(item.id, item);
      const quote = (e) => {
        const q = e.re;
        if (!q) return "";
        const rawWho = String(q.who || "").trim();
        const targetEnt = q.entry ? (entryById.get(q.entry) || null) : null;
        const internalCtrlQuote = isInternalControlPlaneQuoteText(q.text) || INTERNAL_CTRL_WHO_RE.test(rawWho);
        const allowTextPreview = isDisplayableQuotePreview(q, targetEnt);
        const showWorkerQuote = Boolean(q.worker && !internalCtrlQuote);
        const showTimerBadge = !internalCtrlQuote && rawWho === "定时";
        if (internalCtrlQuote || (!allowTextPreview && !showWorkerQuote && !showTimerBadge)) return "";
        const isExcerpt = Boolean(q.excerpt && allowTextPreview);
        const jumpableEntry = Boolean(q.entry && !isHiddenSuperQuoteTarget(targetEnt) && (allowTextPreview || !targetEnt));
        if (!isExcerpt) {
          if (jumpableEntry && q.entry === lastUser && !sinceUser) return "";
          if (jumpableEntry && q.entry === lastCollie && !sinceCollie) return "";
          if (jumpableEntry && q.entry === lastQuoted) return "";
          if (q.worker && q.worker === lastEvent) return "";
        }
        if (jumpableEntry && !isExcerpt && allowTextPreview) lastQuoted = q.entry;
        const link = showWorkerQuote && workerHref(q.worker, e.at), past = showWorkerQuote && !link ? workerHist(q.worker, e.at) : null;
        const attr = jumpableEntry ? `href="#/collie?entry=${encodeURIComponent(q.entry)}" data-goto="${esc(q.entry)}"` : link ? `href="${link}"` : past ? `href="#/h/${encodeURIComponent(past.id)}"` : "";
        let qText = allowTextPreview ? String(q.text || "") : "";
        if (allowTextPreview && !isExcerpt && q.who === "你") {
          const m = qText.match(/^(?:([\s\S]*)\r?\n)?附件：\r?\n[\s\S]*$/);
          if (m) {
            const head = (m[1] || "").trimEnd();
            qText = head ? `${head} 📎` : "📎";
          }
        }
        const display = allowTextPreview
          ? (isExcerpt ? formatExcerptQuotes(cleanSelectionQuoteText(qText)) : plainLine(qText))
          : "";
        const whoLabel = showTimerBadge ? "定时" : (rawWho || (showWorkerQuote ? String(q.worker || "").trim() : ""));
        if (!whoLabel && !display) return "";
        let qAgent = "";
        if (!jumpableEntry && showWorkerQuote && q.worker !== ROUTER) {
          const qKind = agentGlyphKind(q.kind)
            || seenWorkerKinds.get(q.worker)
            || agentGlyphKind(past?.kind)
            || agentGlyphKind((sup.workers || []).find((x) => x.name === q.worker)?.kind)
            || agentGlyphKind((state.agents || []).find((a) => a.name === q.worker)?.kind);
          if (qKind && GLYPHS[qKind]) {
            const qLbl = agentGlyphLabel(qKind);
            qAgent = `<span class="re-agent" data-agent-kind="${esc(qKind)}" title="${esc(qLbl)}" aria-hidden="true">${GLYPHS[qKind]}</span>`;
          }
        }
        const tip = allowTextPreview ? qText : whoLabel;
        return `<a class="re${isExcerpt ? " is-excerpt" : ""}"${attr ? " " + attr : ""} title="${esc(tip)}">${qAgent}${whoLabel ? `<span class="re-who">${esc(whoLabel)}</span>` : ""}${esc(display)}</a>`;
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
      for (const { e } of visible) {
        if (e.role !== "event") continue;
        const ref = String(e.ref || "").trim();
        let resolved = agentGlyphKind(e.kind);
        let authorKind = Boolean(resolved);
        if (!resolved && (!ref || ref === ROUTER || ref.startsWith("h:"))) continue;
        if (!resolved) {
          if (ref.startsWith("x:")) {
            const xid = ref.slice(2);
            const extMatch = typeof ext !== "undefined" && Array.isArray(ext) ? ext.find((x) => x.id === xid) : null;
            resolved = agentGlyphKind(extMatch?.kind) || agentKindFromExtId(xid) || agentKindFromEventText(e.text);
          } else if (ref.startsWith("p:")) {
            const pid = ref.slice(2);
            const agentMatch = (state.agents || []).find((a) => a.pane_id === pid);
            const workerMatch = (sup.workers || []).find((x) => x.pane_id === pid);
            resolved = agentGlyphKind(agentMatch?.kind) || agentGlyphKind(workerMatch?.kind) || agentKindFromEventText(e.text);
          } else {
            const textKind = agentKindFromEventText(e.text);
            if (textKind) {
              resolved = textKind;
              authorKind = true;
            } else {
              const pastMatch = workerHist(ref, e.at);
              const workerMatch = (sup.workers || []).find((x) => x.name === ref);
              const agentMatch = (state.agents || []).find((a) => a.name === ref);
              resolved = seenWorkerKinds.get(ref)
                || agentGlyphKind(pastMatch?.kind)
                || agentGlyphKind(workerMatch?.kind)
                || agentGlyphKind(agentMatch?.kind);
            }
          }
        }
        if (resolved) {
          resolvedEventKinds.set(e, resolved);
          if (authorKind && ref && ref !== ROUTER && !ref.startsWith("h:") && !ref.startsWith("x:") && !ref.startsWith("p:")) {
            seenWorkerKinds.set(ref, resolved);
          }
        }
      }

      const renderCollieSay = (e, ei, cont, inDrawer = false) => {
        const at = +new Date(e.at) || 0;
        const q = quote(e);
        const options = e.options?.length || e.check ? replyOpts(e, ei) : "";
        const resHTML = row(e, [cont, inDrawer, q, options, e.interim], () => {
          const rendered = md(e.text, e.interim);
          const media = imagesIn(e.text) + artifactsIn(e.text, rendered, e.machine === "hub" ? "" : e.machine ?? null);
          return `<div class="say${cont ? " cont" : ""}${inDrawer ? " in-proc" : ""}"><span class="avatar">${cont ? "" : `<img src="/icon.svg" alt="">`}</span><div class="msg assistant" data-id="${esc(e.id)}"${sourceAttr(e)}${at ? ` title="${esc(fullTime(at))}"` : ""}>${q}${rendered}${media}${options}${superMsgActs(e, at)}</div></div>`;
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
        const link = !hid && !xid && !pid && !past && e.ref ? workerHref(e.ref, e.at) : null;
        const href = hid ? `#/h/${encodeURIComponent(hid)}`
          : xid ? `#/x/${encodeURIComponent(xid)}`
          : pid ? `#/p/${encodeURIComponent(pid)}`
          : past ? `#/h/${encodeURIComponent(past.id)}`
          : link || "";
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
          const agentKind = resolvedEventKinds.get(e) || "";
          const leadHtml = agentKind ? renderAgentLeadHTML(agentKind, tone) : `<span class="dot ${tone}"></span>`;
          return `<div class="event ${toneCls}${isSpawnCard ? " is-dispatch" : ""}${canExpand ? " expandable" : ""}${isExp ? " expanded" : ""}" ${canExpand ? `data-ev-id="${esc(e.id)}"` : ""}${workerAttrs}><div class="ev-row">${leadHtml}<span class="when">${hhmm(e.at)}</span><span class="ev-badge">${badge}</span><span class="ev-text">${esc(rawText)}</span>${tail}</div>${detailHtml}</div>`;
        }
        const openLbl = hid ? (e.text?.includes("做梦") ? "做梦前对话 →" : "交接前对话 →") : "查看 →";
        const tail = `<span class="ev-tail">${wState ? `<span class="ev-state">${wState}</span>` : ""}<span class="ev-open">${openLbl}</span></span>`;
        const agentKind = resolvedEventKinds.get(e) || "";
        const leadHtml = agentKind ? renderAgentLeadHTML(agentKind, tone) : `<span class="dot ${tone}"></span>`;
        return `<a href="${href}" class="event ${toneCls}"><div class="ev-row">${leadHtml}<span class="when">${hhmm(e.at)}</span><span class="ev-badge">${badge}</span><span class="ev-text">${esc(rawText)}</span>${tail}</div></a>`;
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
        const procKinds = [];
        for (const ev of evList) {
          const k = resolvedEventKinds.get(ev);
          if (k && GLYPHS[k] && !procKinds.includes(k)) procKinds.push(k);
        }
        const procAgentsHtml = procKinds.length
          ? `<span class="tp-agents" aria-hidden="true">${procKinds.map((k) => `<span class="tp-agent-ico" data-agent-kind="${esc(k)}" title="${esc(agentGlyphLabel(k))}">${GLYPHS[k]}</span>`).join("")}</span>`
          : "";
        let procInner = "", procPrev = "";
        for (const { e, ei } of procItems) {
          const cont = e.role === "collie" && procPrev === "collie";
          procPrev = e.role;
          procInner += e.role === "collie" ? renderCollieSay(e, ei, cont, true) : renderEventItem(e);
        }
        pushChunk(
          `proc:${procKey}`,
          `<details class="turn-proc collie-proc" data-proc-id="${esc(procKey)}" ${openSuperProcs.has(procKey) ? "open" : ""}>`
          + `<summary><svg class="tp-chev" viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg>${procAgentsHtml}<span class="tp-title">过程</span>`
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
        const hasPlan = Array.isArray(r.plan) && r.plan.length > 0;
        if (hasPlan) {
          const planKey = JSON.stringify([r.plan, liveLabel, r.started_at || 0]);
          if (box._livePlanKey !== planKey || !box._livePlanHtml) {
            box._livePlanKey = planKey;
            box._livePlanHtml = `<div class="collie-live has-plan"><span class="avatar"><img src="/icon.svg" alt=""></span>${renderLivePlanCard(r.plan, liveLabel, r.started_at)}</div>`;
          }
          pushChunk("live", box._livePlanHtml);
        } else {
          box._livePlanKey = "";
          box._livePlanHtml = "";
          const dotSt = collieDot(r.status);
          pushChunk("live", `<div class="collie-live"><span class="avatar"><img src="/icon.svg" alt=""></span><div class="collie-live-pill"><span class="dot ${esc(dotSt)}"></span><span class="collie-live-text" title="${esc(liveLabel)}">${esc(liveLabel)}</span></div></div>`);
        }
      } else {
        box._livePlanKey = "";
        box._livePlanHtml = "";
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
        const needKind = a.name !== ROUTER ? agentGlyphKind(a.kind) : "";
        const needLead = needKind ? renderAgentLeadHTML(needKind, "blocked", "need-agent") : `<span class="dot blocked"></span>`;
        return `<a class="need" href="#/p/${encodeURIComponent(a.pane_id)}">
        ${needLead}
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
      if (box._livePlanKey) syncLivePlanElapsed(box);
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
    const askKind = agent.name !== ROUTER ? agentGlyphKind(agent.kind) : "";
    const askLead = askKind ? renderAgentLeadHTML(askKind, "blocked", "ask-agent") : `<span class="dot blocked"></span>`;
    return `<div class="ask" data-pane="${esc(agent.pane_id)}">
      <div class="ask-head">${askLead}<span class="who">${esc(title(agent))}</span><span>需要你确认</span><span class="spacer"></span>
        <a href="#/p/${encodeURIComponent(agent.pane_id)}">打开 →</a></div>
      <div class="ask-q"><div class="q">${esc(q)}</div>${body ? `<div class="ctx">${body}</div>` : ""}</div>
      ${choices.length ? `<div class="choices">${choices.map((c, i) => `<button class="choice ${c.current ? "current" : ""}" data-choice="${i}">
          <span class="n">${esc(c.text || i + 1)}</span><span class="l">${esc(c.label)}${c.desc ? `<span class="d">${esc(c.desc)}</span>` : ""}</span></button>`).join("")}</div>
        <div class="ask-keys"><button data-k="esc">Esc 取消</button></div>`
      : `<div class="ask-keys"><button data-k="up">↑</button><button data-k="down">↓</button><button data-k="esc">Esc</button><button class="go" data-k="enter">确认 ↵</button></div>`}
    </div>`;
  }

  async function stopCrewWorker(stop) {
    if (!stop) return;
    if (!confirm(`停止任务「${stop}」？`)) return;
    try {
      await api("/api/super/stop", { body: { worker: stop } });
      toast(`已停止 ${stop}`);
    } catch (err) { toast(err.message, "attn"); }
  }
  const bindCrewHoverEvents = (root) => {
    if (!root) return;
    root.addEventListener("mouseover", (e) => {
      const target = e.target?.closest?.("[data-crew-worker]");
      if (target && !crewHoverDisabled()) showCrewHoverCard(target.dataset.crewWorker, target);
    });
    root.addEventListener("mouseout", (e) => {
      const target = e.target?.closest?.("[data-crew-worker]");
      if (!target) return;
      const rel = e.relatedTarget;
      if (rel?.closest?.("[data-crew-worker]") === target || rel?.closest?.("#crew-hover-card")) return;
      hideCrewHoverCard();
    });
    root.addEventListener("focusin", (e) => {
      const target = e.target?.closest?.("[data-crew-worker]");
      if (!target || crewHoverDisabled()) return;
      if (typeof target.matches === "function" && !target.matches(":focus-visible")) return;
      showCrewHoverCard(target.dataset.crewWorker, target, { immediate: true });
    });
    root.addEventListener("focusout", (e) => {
      const target = e.target?.closest?.("[data-crew-worker]");
      if (!target) return;
      if (e.relatedTarget?.closest?.("#crew-hover-card")) return;
      hideCrewHoverCard({ immediate: true });
    });
  };
  bindCrewHoverEvents($("#crew"));
  bindCrewHoverEvents($("#crew-pop"));
  $("#crew-hover-card")?.addEventListener("mouseenter", () => {
    if (crewHoverHideTimer) { clearTimeout(crewHoverHideTimer); crewHoverHideTimer = 0; }
  });
  $("#crew-hover-card")?.addEventListener("mouseleave", () => hideCrewHoverCard());
  $("#crew")?.addEventListener("click", async (e) => {
    hideCrewHoverCard({ immediate: true });
    const stop = e.target.closest("[data-stop-worker]")?.dataset.stopWorker;
    if (stop) {
      e.preventDefault();
      e.stopPropagation();
      await stopCrewWorker(stop);
      return;
    }
    if (e.target.closest("#crew-badge-btn")) {
      e.preventDefault();
      e.stopPropagation();
      toggleCrewPop();
    }
  });
  $("#crew-pop")?.addEventListener("click", async (e) => {
    hideCrewHoverCard({ immediate: true });
    const stop = e.target.closest("[data-stop-worker]")?.dataset.stopWorker;
    if (stop) {
      e.preventDefault();
      e.stopPropagation();
      await stopCrewWorker(stop);
      return;
    }
    const link = e.target.closest(".crew-pop-link[href]");
    if (link) {
      toggleCrewPop(false, { restore: false });
    }
  });
  document.addEventListener("click", (e) => {
    if (crewPopOpen && !e.target?.closest?.("#crew, #crew-pop")) toggleCrewPop(false);
  });
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && (crewPopOpen || crewHoverName)) {
      e.preventDefault();
      if (crewHoverName) hideCrewHoverCard({ immediate: true });
      if (crewPopOpen) toggleCrewPop(false);
    }
  });
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) hideCrewHoverCard({ immediate: true });
  });
  window.addEventListener("hashchange", () => {
    hideCrewHoverCard({ immediate: true });
  });
  const syncCrewViewport = () => {
    if (view === "collie") {
      renderCrewUI((sup.workers || []).filter(workerActive));
      if (crewPopOpen) positionCrewPop();
      if (crewHoverName && crewHoverAnchor) {
        if (crewHoverDisabled()) hideCrewHoverCard({ immediate: true });
        else positionCrewHoverCard(crewHoverAnchor);
      }
      if (openInlineDecisionId) syncInlineDecisionInputs($("#super-thread"));
    } else if (crewHoverName) {
      hideCrewHoverCard({ immediate: true });
    }
  };
  window.addEventListener("resize", syncCrewViewport, { passive: true });
  matchMedia("(max-width: 760px)").addEventListener?.("change", syncCrewViewport);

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

  // Models and thinking efforts each agent offers, per computer (SWR + localStorage).
  const EFFORT_LABEL = { off: "关闭", none: "关闭", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高", ultra: "极致" };
  const MODEL_CATALOG_STORE_KEY = "modelCatalog";
  const MODEL_FRESH_TTL_MS = 10 * 60 * 1000;
  const MODEL_EMPTY_TTL_MS = 10 * 1000;
  const MODEL_STALE_RETRY_MS = 60 * 1000;
  const MODEL_PERSIST_MAX_AGE_MS = 7 * 24 * 60 * 60 * 1000;
  const MODEL_PERSIST_MAX_KEYS = 32;
  const modelInfo = {};
  let pendingModelChipRefresh = false;
  let composerPrewarmTimer = 0;
  let composerPrewarmIdleId = 0;
  let composerPrewarmScheduled = false;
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
    const defAlias = aliases.get(info.default);
    return {
      ...info,
      models,
      efforts: [],
      aliases,
      default: defAlias?.model || info.default,
      default_effort: info.default_effort || defAlias?.effort || "",
    };
  }
  function sanitizeRawModelInfo(info, kind) {
    if (!info || typeof info !== "object" || !Array.isArray(info.models)) return null;
    const models = [];
    for (const m of info.models) {
      if (!m || typeof m !== "object") continue;
      const id = typeof m.id === "string" ? m.id.trim() : "";
      if (!id) continue;
      const clean = { id };
      if (typeof m.label === "string" && m.label) clean.label = m.label;
      if (typeof m.note === "string" && m.note) clean.note = m.note;
      if (Array.isArray(m.efforts)) clean.efforts = m.efforts.filter((e) => typeof e === "string" && e);
      models.push(clean);
    }
    if (!models.length) return null;
    const out = {
      kind: engineKey(info.kind || kind) || kind,
      models,
      efforts: Array.isArray(info.efforts) ? info.efforts.filter((e) => typeof e === "string" && e) : [],
    };
    if (typeof info.default === "string" && info.default) out.default = info.default;
    if (typeof info.default_effort === "string" && info.default_effort) out.default_effort = info.default_effort;
    if (Array.isArray(info.default_efforts)) out.default_efforts = info.default_efforts.filter((e) => typeof e === "string" && e);
    return out;
  }
  function modelCatalogSig(res) {
    if (!res || typeof res !== "object") return "";
    return JSON.stringify([
      res.default || "",
      res.default_effort || "",
      Array.isArray(res.default_efforts) ? res.default_efforts : null,
      (res.models || []).map((m) => [m.id || "", m.label || "", m.note || "", Array.isArray(m.efforts) ? m.efforts : null]),
    ]);
  }
  function loadPersistedModels(kind, machine) {
    const map = store.get(MODEL_CATALOG_STORE_KEY, null);
    if (!map || typeof map !== "object") return null;
    const rec = map[kind + "@" + (machine || "")];
    if (!rec || typeof rec !== "object") return null;
    const at = Number(rec.at);
    if (!Number.isFinite(at) || at <= 0) return null;
    const now = Date.now();
    if (now - at > MODEL_PERSIST_MAX_AGE_MS) return null;
    const raw = sanitizeRawModelInfo(rec.raw || rec.info, kind);
    if (!raw) return null;
    const resolved = kind === "agy" ? agyCatalog(raw) : raw;
    if (!resolved?.models?.length) return null;
    return { at, raw, resolved, sig: modelCatalogSig(resolved) };
  }
  function savePersistedModels(kind, machine, raw, at) {
    const clean = sanitizeRawModelInfo(raw, kind);
    if (!clean) return;
    const now = Date.now();
    const prevMap = store.get(MODEL_CATALOG_STORE_KEY, null);
    const nextMap = {};
    if (prevMap && typeof prevMap === "object") {
      for (const [k, v] of Object.entries(prevMap)) {
        if (!v || typeof v !== "object") continue;
        const vAt = Number(v.at);
        if (!Number.isFinite(vAt) || vAt <= 0 || now - vAt > MODEL_PERSIST_MAX_AGE_MS) continue;
        nextMap[k] = v;
      }
    }
    nextMap[kind + "@" + (machine || "")] = { at, raw: clean };
    const entries = Object.entries(nextMap);
    if (entries.length > MODEL_PERSIST_MAX_KEYS) {
      entries.sort((a, b) => (Number(b[1]?.at) || 0) - (Number(a[1]?.at) || 0));
      const trimmed = {};
      for (const [k, v] of entries.slice(0, MODEL_PERSIST_MAX_KEYS)) trimmed[k] = v;
      store.set(MODEL_CATALOG_STORE_KEY, trimmed);
      return;
    }
    store.set(MODEL_CATALOG_STORE_KEY, nextMap);
  }
  function hydrateModelEntry(kind, machine) {
    kind = engineKey(kind);
    if (!ENGINE_KINDS.has(kind)) return null;
    const key = kind + "@" + (machine || "");
    if (modelInfo[key]) return modelInfo[key];
    const persisted = loadPersistedModels(kind, machine);
    if (!persisted) return null;
    const now = Date.now();
    const fresh = persisted.at <= now + 60000 && now - persisted.at < MODEL_FRESH_TTL_MS;
    const entry = {
      at: persisted.at,
      expires: fresh ? persisted.at + MODEL_FRESH_TTL_MS : 0,
      retryAfter: 0,
      hasCatalog: true,
      resolved: persisted.resolved,
      sig: persisted.sig,
      inflight: null,
    };
    modelInfo[key] = entry;
    return entry;
  }
  function peekModels(kind, machine) {
    const entry = hydrateModelEntry(kind, machine);
    return entry?.hasCatalog ? entry.resolved : null;
  }
  function fetchModelsNetwork(kind, machine, entry) {
    if (entry.inflight) return entry.inflight;
    const agy = kind === "agy";
    const q = new URLSearchParams({ kind });
    if (machine) q.set("machine", machine);
    const prevSig = entry.hasCatalog ? entry.sig : "";
    const req = api("/api/models?" + q).then((info) => {
      const now = Date.now();
      const raw = sanitizeRawModelInfo(info, kind);
      if (raw) {
        const res = agy ? agyCatalog(raw) : raw;
        const nextSig = modelCatalogSig(res);
        entry.at = now;
        entry.expires = now + MODEL_FRESH_TTL_MS;
        entry.retryAfter = 0;
        entry.hasCatalog = true;
        entry.resolved = res;
        entry.sig = nextSig;
        savePersistedModels(kind, machine, raw, now);
        if (prevSig && nextSig !== prevSig) {
          onModelCatalogUpdated(kind, machine, res);
        }
        return res;
      }
      if (entry.hasCatalog && entry.resolved) {
        entry.retryAfter = now + MODEL_STALE_RETRY_MS;
        return entry.resolved;
      }
      const empty = { models: [], efforts: [] };
      entry.resolved = empty;
      entry.hasCatalog = false;
      entry.sig = "";
      entry.expires = now + MODEL_EMPTY_TTL_MS;
      return empty;
    }).catch(() => {
      const now = Date.now();
      if (entry.hasCatalog && entry.resolved) {
        entry.retryAfter = now + MODEL_STALE_RETRY_MS;
        return entry.resolved;
      }
      const empty = { models: [], efforts: [] };
      entry.resolved = empty;
      entry.hasCatalog = false;
      entry.sig = "";
      entry.expires = now + MODEL_EMPTY_TTL_MS;
      return empty;
    }).finally(() => {
      if (entry.inflight === req) entry.inflight = null;
    });
    entry.inflight = req;
    return req;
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
    kind = engineKey(kind);
    if (!ENGINE_KINDS.has(kind)) return { models: [], efforts: [] };
    const key = kind + "@" + (machine || "");
    let entry = hydrateModelEntry(kind, machine);
    if (!entry) {
      entry = { at: 0, expires: 0, retryAfter: 0, hasCatalog: false, resolved: null, sig: "", inflight: null };
      modelInfo[key] = entry;
    }
    const now = Date.now();
    if (entry.resolved && now < entry.expires) {
      return entry.resolved;
    }
    if (entry.hasCatalog && entry.resolved) {
      if (!entry.inflight && now >= entry.retryAfter) {
        fetchModelsNetwork(kind, machine, entry);
      }
      return entry.resolved;
    }
    return fetchModelsNetwork(kind, machine, entry);
  }
  function resolveComposerModelMachine(t = target) {
    const lockInfo = typeof composerProjectLockInfo === "function"
      ? composerProjectLockInfo()
      : { mode: "auto", hidesMachine: false, hasPinnedMachine: false, machine: "" };
    if (lockInfo.hasPinnedMachine) return lockInfo.machine;
    if (lockInfo.mode === "github_repo") {
      return targetDefault?.machine || preferredWorkMachine("") || "";
    }
    return t?.machine === "local" ? "" : (t?.machine || targetDefault?.machine || preferredWorkMachine("") || "");
  }
  function onModelCatalogUpdated(kind, machine) {
    if (!overrideOpen || !target?.kind) return;
    if (engineKey(target.kind) !== kind) return;
    if (resolveComposerModelMachine(target) !== (machine || "")) return;
    const modSel = $("#t-model"), effSel = $("#t-effort");
    if (pickOpen && (pickOpen === modSel || pickOpen === effSel)) {
      pendingModelChipRefresh = true;
      return;
    }
    renderModelChips(target);
  }
  function schedulePendingModelChipRefresh() {
    if (!pendingModelChipRefresh) return;
    Promise.resolve().then(() => {
      if (!pendingModelChipRefresh || pickOpen) return;
      pendingModelChipRefresh = false;
      if (overrideOpen && target?.kind) renderModelChips(target);
    });
  }
  function prewarmComposerModels(explicitMachine) {
    if (!(state.machines && state.machines.length)) return;
    const mId = explicitMachine !== undefined
      ? (explicitMachine === "local" ? "" : (explicitMachine || targetDefault?.machine || preferredWorkMachine("") || ""))
      : resolveComposerModelMachine(target);
    const mObj = state.machines.find((m) => !m.hub && (m.id || "") === mId);
    if (!mObj || isAgentlessHub(mObj)) return;
    if (mObj.local ? mObj.online === false : !mObj.online) return;
    for (const kind of ["codex", "agy"]) {
      if (Array.isArray(mObj.agents) && !mObj.agents.includes(kind)) continue;
      modelsFor(kind, mId).catch(() => {});
    }
  }
  function scheduleComposerModelPrewarm(delayMs = 1200) {
    if (composerPrewarmScheduled) return;
    if (typeof isLoginVisible === "function" && isLoginVisible()) return;
    if (view !== "collie" || document.hidden) return;
    composerPrewarmScheduled = true;
    const run = () => {
      composerPrewarmScheduled = false;
      composerPrewarmTimer = 0;
      composerPrewarmIdleId = 0;
      if ((typeof isLoginVisible === "function" && isLoginVisible()) || view !== "collie" || document.hidden) return;
      prewarmComposerModels();
    };
    composerPrewarmTimer = setTimeout(() => {
      composerPrewarmTimer = 0;
      if (typeof requestIdleCallback === "function") {
        composerPrewarmIdleId = requestIdleCallback(run, { timeout: 2500 });
      } else {
        run();
      }
    }, delayMs);
  }
  // Remember last selected model & effort per agent@machine across reloads.
  const modelMemKey = (kind, machine) => (engineKey(kind) || "codex") + "@" + (machine || "");
  const getSavedModel = (kind, machine) => store.get("lastModel", {})[modelMemKey(kind, machine)] || null;
  const saveLastModel = (kind, machine, model, effort) => {
    const map = { ...(store.get("lastModel", {}) || {}) };
    map[modelMemKey(kind, machine)] = { model: model || "", effort: effort || "" };
    store.set("lastModel", map);
  };

  // Inline header quick-switcher for Collie's own computer / agent / model / effort.
  let routerPopOpen = false;
  async function toggleRouterPop(forceOpen) {
    const pop = $("#router-pop"), btn = $("#router-cfg-btn");
    if (!pop) return;
    const open = forceOpen === undefined ? !routerPopOpen : !!forceOpen;
    if (open && !routerPopOpen) {
      pop._return = document.activeElement === document.body ? btn : document.activeElement;
      toggleCrewPop(false, { restore: false });
    }
    routerPopOpen = open;
    pop.hidden = !open;
    btn?.classList.toggle("open", open);
    btn?.setAttribute("aria-expanded", String(open));
    if (!open) { restoreFocus(pop._return || btn); pop._return = null; recheckPendingBuild?.(); return; }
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
    f.router_machine.innerHTML = `<option value="" data-sub="主脑机器和模型仅由你手动切换" ${!(s.router_machine || "") ? "selected" : ""}>Hub（本机）</option>` +
      ms.map((m) => `<option value="${esc(m.id)}" data-os="${osKey(m.os)}" data-sub="${esc(m.local ? "hub" : m.os || "")}" ${m.id === (s.router_machine || "") ? "selected" : ""}>${esc(m.name)}</option>`).join("");
    const fillQuickKinds = () => {
      const selM = f.router_machine.value;
      const have = selM ? ms.find((m) => m.id === selM)?.agents
        : ms.length ? [...new Set(ms.flatMap((m) => Array.isArray(m.agents) ? m.agents : [...ENGINE_KINDS.keys()]))] : null;
      const curK = f.router_kind.dataset.init ? f.router_kind.value : (s.router_kind || "codex");
      f.router_kind.dataset.init = "1";
      f.router_kind.innerHTML = engineOptions(curK, have);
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
    if (!ENGINE_KINDS.has(engineKey(f.router_kind.value))) { toast("请先选择可用的主脑引擎", "attn"); return; }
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
      sup.router = { ...sup.router, kind: next.router_kind, machine: next.router_machine, model: next.router_model, effort: next.router_effort, pending: false };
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

  function resolveSuperUploadMachine() {
    const m = sup.router?.machine || "";
    return m === "hub" || m === "local" ? "" : m;
  }

  async function renderTarget(fresh) {
    syncComposerProjectUI?.();
    if (!targetDefault || fresh) {
      try {
        const s = (await api("/api/super/settings")).settings;
        targetDefault = { machine: s.worker_machine || "", kind: engineKey(s.worker_kind) || "codex", model: s.worker_model || "", effort: s.worker_effort || "" };
      } catch { targetDefault ||= { machine: "", kind: "codex", model: "", effort: "" }; }
    }
    const autoPill = $("#t-auto-pill"), labelEl = $("#cbar-label"), resetBtn = $("#t-reset");
    const mSel = $("#t-machine"), kSel = $("#t-kind"), modSel = $("#t-model"), effSel = $("#t-effort");
    const lockEl = $("#t-machine-lock"), lockText = $("#t-machine-lock-text"), lockBadge = $("#t-machine-lock-badge");
    const loadingEl = $("#t-model-loading");
    if (!mSel || !kSel || !modSel || !effSel) return;

    if (!overrideOpen) {
      pendingModelChipRefresh = false;
      if (autoPill) autoPill.hidden = false;
      if (labelEl) labelEl.hidden = true;
      if (resetBtn) resetBtn.hidden = true;
      if (lockEl) lockEl.hidden = true;
      if (loadingEl) loadingEl.hidden = true;
      for (const s of [mSel, kSel, modSel, effSel]) { s.hidden = true; syncPick(s); }
      return;
    }

    if (autoPill) autoPill.hidden = true;
    if (labelEl) labelEl.hidden = false;
    if (resetBtn) resetBtn.hidden = false;

    const lockInfo = typeof composerProjectLockInfo === "function"
      ? composerProjectLockInfo()
      : { mode: "auto", hidesMachine: false, hasPinnedMachine: false, machine: "" };
    const cur = target || { machine: "", kind: "", model: "", effort: "" };
    if (lockInfo.hidesMachine && cur.machine) {
      cur.machine = "";
      if (target) target.machine = "";
    }
    let ms = runnableMachines(cur.machine === "local" ? "" : cur.machine);
    if (!ms.length) ms = state.machines || [{ id: "", name: "本机", local: true }];

    const fill = (sel, html) => { if (sel._html !== html) { sel._html = html; sel.innerHTML = html; } };
    const mVal = lockInfo.hidesMachine ? "" : (cur.machine || "");
    if (lockInfo.hidesMachine) {
      mSel.value = "";
      mSel.hidden = true;
      syncPick(mSel);
      mSel._pick?.classList.remove("changed");
      if (lockEl) {
        const isOffline = Boolean(lockInfo.offline);
        let text = "";
        let badge = "";
        let tip = "";
        if (lockInfo.mode === "project") {
          const mLabel = machineName(lockInfo.machine);
          const projName = lockInfo.project?.name || "";
          text = `随项目 · ${mLabel}`;
          badge = isOffline ? "离线" : "";
          tip = `当前已选项目${projName ? `「${projName}」` : ""}绑定在 ${mLabel}${isOffline ? "（当前离线）" : ""}，清除项目锁定后可切换电脑`;
        } else if (lockInfo.mode === "temp_dir") {
          const mLabel = machineName(lockInfo.machine);
          text = `随目录 · ${mLabel}`;
          badge = isOffline ? "离线" : "";
          tip = `当前临时目录绑定在 ${mLabel}${isOffline ? "（当前离线）" : ""}，清除目录锁定后可切换电脑`;
        } else if (lockInfo.mode === "github_repo") {
          text = "仅远端仓";
          tip = "当前锁定 GitHub 仅远端仓库（无本地工作区），不可指定本地电脑；清除远端仓锁定或改选已绑定项目后可切换";
        }
        lockEl.hidden = false;
        lockEl.title = tip;
        lockEl.setAttribute?.("aria-label", tip);
        if (lockEl.dataset) lockEl.dataset.lockMode = lockInfo.mode;
        lockEl.setAttribute?.("data-lock-mode", lockInfo.mode);
        lockEl.classList?.toggle("is-offline", isOffline);
        if (lockText) lockText.textContent = text;
        if (lockBadge) {
          lockBadge.textContent = badge;
          lockBadge.hidden = !badge;
        }
      }
    } else {
      if (lockEl) lockEl.hidden = true;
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
    }

    const pickedMObj = lockInfo.hasPinnedMachine
      ? (state.machines || []).find((m) => !m.hub && (m.id || "") === lockInfo.machine)
      : lockInfo.mode === "github_repo"
        ? null
        : (mVal ? ms.find((m) => (m.local ? "local" : m.id) === mVal) : null);
    const have = pickedMObj?.agents;
    let kVal = engineKey(cur.kind);
    if (kVal && (!ENGINE_KINDS.has(kVal) || (Array.isArray(have) && have.length && !have.includes(kVal)))) {
      kVal = "";
      cur.kind = "";
      cur.model = "";
      cur.effort = "";
    }
    let kHtml = `<option value="" data-short="自动 Agent" data-sub="按项目配置或默认偏好自动选择" ${kVal === "" ? "selected" : ""}>自动选择 Agent</option>`;
    kHtml += [...ENGINE_KINDS].map(([k, l]) => {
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

  function applyModelChipsData(modSel, effSel, loadingEl, info, t) {
    if (pickOpen && (pickOpen === modSel || pickOpen === effSel)) {
      pendingModelChipRefresh = true;
      return;
    }
    if (loadingEl) loadingEl.hidden = true;
    const list = [...(info?.models || [])];
    const { model, effort } = modelChoice(info || { models: [], efforts: [] }, t.model, t.effort);
    if (t === target) Object.assign(target, { model, effort });
    if (model && !list.some((m) => m.id === model)) list.unshift({ id: model });
    const short = (id) => id.split("/").pop();
    const defShort = info?.default ? short(info.default) : "默认模型";
    let html = `<option value="" data-short="${esc(defShort)}" data-sub="${esc(info?.default ? "默认（" + info.default + "）" : "使用默认模型")}" ${!model ? "selected" : ""}>默认${info?.default ? "（" + esc(short(info.default)) + "）" : ""}</option>`;
    html += list.map((m) => `<option value="${esc(m.id)}" data-short="${esc(m.label && m.label.length <= 24 ? m.label : short(m.id))}" data-sub="${esc(m.label && m.label !== m.id ? m.id : "")}" ${m.id === model ? "selected" : ""}>${esc(m.label || m.id)}</option>`).join("");
    if (modSel._html !== html) { modSel._html = html; modSel.innerHTML = html; }
    modSel.value = model;
    modSel.hidden = false;

    const effs = effortsFor(info || { models: [], efforts: [] }, model);
    const eff = effs.includes(effort) ? effort : "";
    const defE = effs.includes(info?.default_effort) ? info.default_effort : "";
    let ehtml = `<option value="" data-short="思考 · ${esc(EFFORT_LABEL[defE] || defE || "默认")}" data-sub="默认思考强度" ${!eff ? "selected" : ""}>默认${defE ? "（" + esc(EFFORT_LABEL[defE] || defE) + "）" : ""}</option>`;
    ehtml += effs.map((e) => `<option value="${esc(e)}" data-short="思考 · ${esc(EFFORT_LABEL[e] || e)}" data-sub="${esc(e)}" ${e === eff ? "selected" : ""}>${esc(EFFORT_LABEL[e] || e)}</option>`).join("");
    if (effSel._html !== ehtml) { effSel._html = ehtml; effSel.innerHTML = ehtml; }
    effSel.value = eff;
    effSel.hidden = effs.length === 0;

    syncPick(modSel); syncPick(effSel);
    modSel._pick?.classList.toggle("changed", Boolean(model));
    effSel._pick?.classList.toggle("changed", Boolean(eff));
  }

  async function renderModelChips(resolvedT) {
    const seq = ++chipSeq;
    const modSel = $("#t-model"), effSel = $("#t-effort"), loadingEl = $("#t-model-loading");
    if (!modSel || !effSel) return;
    const t = resolvedT || target || { machine: "", kind: "", model: "", effort: "" };
    if (!overrideOpen || !t.kind) {
      pendingModelChipRefresh = false;
      if (loadingEl) loadingEl.hidden = true;
      modSel.hidden = true; effSel.hidden = true;
      syncPick(modSel); syncPick(effSel);
      return;
    }
    const queryM = resolveComposerModelMachine(t);
    const cached = peekModels(t.kind, queryM);
    const entry = hydrateModelEntry(t.kind, queryM);
    if (cached) {
      applyModelChipsData(modSel, effSel, loadingEl, cached, t);
      modelsFor(t.kind, queryM).catch(() => {});
      return;
    }
    if (entry?.resolved && Date.now() < entry.expires) {
      applyModelChipsData(modSel, effSel, loadingEl, entry.resolved, t);
      return;
    }
    if (pickOpen && (pickOpen === modSel || pickOpen === effSel)) closePick(false);
    modSel.hidden = true; effSel.hidden = true;
    syncPick(modSel); syncPick(effSel);
    if (loadingEl) loadingEl.hidden = false;
    const info = await modelsFor(t.kind, queryM).catch(() => ({ models: [], efforts: [] }));
    if (seq !== chipSeq || !overrideOpen || !target?.kind) return;
    if (loadingEl) loadingEl.hidden = true;
    applyModelChipsData(modSel, effSel, loadingEl, info, target);
  }

  const effectiveChipMachine = () => {
    const lockInfo = typeof composerProjectLockInfo === "function" ? composerProjectLockInfo() : null;
    if (lockInfo?.hasPinnedMachine) return lockInfo.machine;
    return (target?.machine === "local" ? "" : target?.machine) || "";
  };
  const pick = (o) => { target = { ...(target || { machine: "", kind: "", model: "", effort: "" }), ...o }; };
  $("#t-auto-pill")?.addEventListener("click", (e) => {
    e.preventDefault();
    overrideOpen = true;
    target = { machine: "", kind: "", model: "", effort: "" };
    renderTarget().then(() => {
      prewarmComposerModels();
      const mSel = $("#t-machine");
      const kSel = $("#t-kind");
      if (mSel && !mSel.hidden) openPick(mSel);
      else if (kSel && !kSel.hidden) openPick(kSel);
    });
  });
  $("#t-machine").addEventListener("change", (e) => {
    pick({ machine: e.target.value });
    renderTarget();
    prewarmComposerModels(e.target.value);
  });
  $("#t-kind").addEventListener("change", (e) => {
    const k = e.target.value;
    const m = effectiveChipMachine();
    const mem = k ? getSavedModel(k, m) : null;
    pick({ kind: k, model: mem?.model || "", effort: mem?.effort || "" });
    renderTarget();
  });
  $("#t-model").addEventListener("change", (e) => {
    const m = e.target.value;
    if (target?.kind) {
      saveLastModel(target.kind, effectiveChipMachine(), m, target.effort || "");
    }
    pick({ model: m });
    renderModelChips(target);
  });
  $("#t-effort").addEventListener("change", (e) => {
    const ef = e.target.value;
    if (target?.kind) {
      saveLastModel(target.kind, effectiveChipMachine(), target.model || "", ef);
    }
    pick({ effort: ef });
    renderModelChips(target);
  });
  $("#t-reset")?.addEventListener("click", () => {
    overrideOpen = false;
    target = null;
    renderTarget();
    recheckPendingBuild?.();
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
    const project = typeof snapshotComposerProject === "function" ? snapshotComposerProject() : null;
    const overrideRef = overrideOpen ? target : null;
    const override = overrideRef ? { ...overrideRef } : null;
    const draft = { revision: draftRevision, re: replyTo, override, overrideRef, project };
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
  let evalDiagSending = false;
  let confirmState = null;
  const confirmDlg = $("#confirm-dlg");
  const confirmForm = $("#confirm-form");
  const confirmTitleEl = $("#confirm-title");
  const confirmMsgEl = $("#confirm-msg");
  const confirmSubEl = $("#confirm-sub");
  const confirmOkBtn = $("#confirm-ok");
  const confirmCancelBtn = $("#confirm-cancel");
  const confirmCloseBtn = $("#confirm-close");
  function setConfirmBusy(busy, okText = "确认") {
    if (confirmOkBtn) {
      confirmOkBtn.disabled = busy;
      confirmOkBtn.textContent = busy ? "发送中…" : okText;
    }
    if (confirmCancelBtn) confirmCancelBtn.disabled = busy;
    if (confirmCloseBtn) confirmCloseBtn.disabled = busy;
  }
  function closeConfirmDialog() {
    if (evalDiagSending) return;
    confirmState = null;
    setConfirmBusy(false, confirmOkBtn?.dataset?.okText || "确认");
    if (confirmDlg?.open) confirmDlg.close();
  }
  function openConfirmDialog({ title, message, sub = "", okText = "确认", cancelText = "取消", danger = false, onConfirm }) {
    if (!confirmDlg || typeof onConfirm !== "function") return false;
    if (confirmTitleEl) confirmTitleEl.textContent = title || "确认操作";
    if (confirmMsgEl) confirmMsgEl.textContent = message || "";
    if (confirmSubEl) {
      confirmSubEl.textContent = sub || "";
      confirmSubEl.hidden = !sub;
    }
    if (confirmOkBtn) {
      confirmOkBtn.textContent = okText;
      confirmOkBtn.dataset.okText = okText;
      confirmOkBtn.classList?.toggle("danger", Boolean(danger));
    }
    if (confirmCancelBtn) confirmCancelBtn.textContent = cancelText;
    setConfirmBusy(false, okText);
    confirmState = { onConfirm, okText };
    if (!confirmDlg.open) confirmDlg.showModal();
    confirmOkBtn?.focus?.();
    return true;
  }
  confirmCancelBtn?.addEventListener("click", closeConfirmDialog);
  confirmCloseBtn?.addEventListener("click", closeConfirmDialog);
  confirmDlg?.addEventListener("click", (e) => {
    if (e.target === confirmDlg) closeConfirmDialog();
  });
  confirmDlg?.addEventListener("cancel", (e) => {
    e.preventDefault();
    closeConfirmDialog();
  });
  confirmForm?.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (evalDiagSending || !confirmState) return;
    const { onConfirm, okText } = confirmState;
    confirmState = null;
    evalDiagSending = true;
    setConfirmBusy(true, okText);
    if (confirmDlg?.open) confirmDlg.close();
    try {
      await onConfirm();
    } finally {
      evalDiagSending = false;
      setConfirmBusy(false, okText);
      recheckPendingBuild?.();
    }
  });
  async function sendCollieDiagnose(promptText) {
    const chunk = String(promptText || "").trim();
    if (!chunk) return false;
    if (location.hash !== "#/collie") location.hash = "#/collie";
    if (view !== "collie") route();
    try {
      const mine = await sendSuper(chunk, null, null, "", "", { noRestoreDraft: true });
      if (mine?.phase === "received") {
        toast("已发送诊断请求给主脑");
        return true;
      }
      toast("诊断请求发送失败：" + (mine?.lastError || "未收到回执，可在对话中点击重试"), "attn");
      return false;
    } catch (err) {
      toast(err?.message || "诊断请求发送失败，请重试", "attn");
      return false;
    }
  }
  function requestCollieDiagnose(promptText, sub = "") {
    const chunk = String(promptText || "").trim();
    if (!chunk) return false;
    if (evalDiagSending) {
      toast("诊断请求正在发送中，请稍候", "attn");
      return false;
    }
    return openConfirmDialog({
      title: "主脑问题诊断",
      message: "是否通过主脑进行问题诊断？",
      sub,
      okText: "确认诊断",
      cancelText: "取消",
      onConfirm: () => sendCollieDiagnose(chunk),
    });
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
    if (!replyTo) recheckPendingBuild?.();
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

  async function sendSuper(text, re, ov, decision = "", fileMachine = "", opts = {}) {
    const projCtx = opts?.projectContext || null;
    const sendMachine = ov?.machine || "";
    const sendKind = ov?.kind || "";
    const sendModel = sendKind ? (ov?.model || "") : "";
    const sendEffort = sendKind ? (ov?.effort || "") : "";
    const normFileMachine = String(fileMachine || "").trim();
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
      ...(normFileMachine ? { file_machine: normFileMachine } : {}),
    };
    const sendBranch = String(projCtx?.branch || "").trim();
    if (projCtx?.type === "project" && projCtx.project_id) {
      body.project_id = String(projCtx.project_id);
      if (sendBranch) body.branch = sendBranch;
      if (sendKind) {
        body.kind = sendKind;
        if (sendModel) body.model = sendModel;
        if (sendEffort) body.effort = sendEffort;
        body.override = true;
      }
    } else if (projCtx?.type === "temp_dir" && projCtx.cwd) {
      body.machine = typeof toWireMachineId === "function" ? toWireMachineId(projCtx.machine) : (projCtx.machine || "hub");
      body.cwd = String(projCtx.cwd);
      if (sendBranch) body.branch = sendBranch;
      if (sendKind) {
        body.kind = sendKind;
        if (sendModel) body.model = sendModel;
        if (sendEffort) body.effort = sendEffort;
        body.override = true;
      }
    } else if (projCtx?.type === "github_repo" && projCtx.github_repo) {
      body.github_repo = String(projCtx.github_repo);
      if (sendBranch) body.branch = sendBranch;
      if (sendKind) {
        body.kind = sendKind;
        if (sendModel) body.model = sendModel;
        if (sendEffort) body.effort = sendEffort;
        body.override = true;
      }
    } else {
      const hasOverride = Boolean(sendMachine || sendKind || sendModel || sendEffort);
      body.machine = sendMachine;
      body.kind = sendKind;
      body.model = sendModel;
      body.effort = sendEffort;
      body.override = hasOverride;
    }
    const mine = {
      id: "", role: "user", text, at: new Date().toISOString(), re: normRe, body, decision,
      ...(normFileMachine ? { machine: normFileMachine } : {}),
      ...(opts?.noRestoreDraft ? { noRestoreDraft: true } : {}),
    };
    pendingSays.push(mine);
    await postSay(mine);
    // Each picker change creates a new target. Only consume the submitted one.
    const ovRef = opts?.overrideRef || ov;
    if (ovRef && target === ovRef) {
      overrideOpen = false;
      target = null;
      renderTarget();
      recheckPendingBuild?.();
    }
    return mine;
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
      mine.lastError = err?.message || "";
      mine.phase = "uncertain";
    } finally {
      clearTimeout(timer);
      if (pick) { pick.sending = false; pick.uncertain = mine.phase === "uncertain"; }
      saveOutbox();
      renderSide();
      scheduleSuperRender();
      recheckPendingBuild?.();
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
          } else if (!mine.decision && !mine.noRestoreDraft && !$("#super-input").value) { $("#super-input").value = mine.text; $("#super-input").dispatchEvent(new Event("input")); }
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
        const inp = $(`#super-thread [data-inline-input="${CSS.escape(id)}"]`);
        if (inp) {
          growInlineInput(inp);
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
      recheckPendingBuild?.();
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
    } finally {
      recheckPendingBuild?.();
    }
  }
  $("#super-thread").addEventListener("compositionstart", (ev) => {
    const inp = ev.target.closest?.("[data-inline-input]");
    if (inp) composingInlineId = inp.dataset.inlineInput || "";
  });
  $("#super-thread").addEventListener("compositionend", (ev) => {
    const inp = ev.target.closest?.("[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput || "";
    if (composingInlineId === id) composingInlineId = "";
    inlineDecisionDrafts.set(id, inp.value);
    growInlineInput(inp);
    const btn = inp.closest("form.reply-inline")?.querySelector(".reply-inline-send");
    if (btn) btn.disabled = !inp.value.trim();
  });
  $("#super-thread").addEventListener("input", (ev) => {
    const inp = ev.target.closest?.("[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput;
    inlineDecisionDrafts.set(id, inp.value);
    growInlineInput(inp);
    const btn = inp.closest("form.reply-inline")?.querySelector(".reply-inline-send");
    if (btn) btn.disabled = !inp.value.trim();
  });
  $("#super-thread").addEventListener("keydown", (ev) => {
    const inp = ev.target.closest?.("[data-inline-input]");
    if (!inp) return;
    const id = inp.dataset.inlineInput || "";
    const composing = Boolean(ev.isComposing || ev.keyCode === 229 || (id && composingInlineId === id));
    if (composing) return;
    if (ev.key === "Escape") {
      ev.preventDefault();
      openInlineDecisionId = "";
      renderSuper();
      restoreFocus($(`[data-toggle-inline="${CSS.escape(id)}"]`));
      recheckPendingBuild?.();
      return;
    }
    if (ev.key === "Enter" && !ev.shiftKey && !ev.altKey) {
      ev.preventDefault();
      const text = (inp.value || "").trim();
      if (!text || composingInlineId === id) return;
      submitDecision(id, text, true);
    }
  });
  $("#super-thread").addEventListener("submit", async (ev) => {
    const form = ev.target.closest?.("form.reply-inline[data-inline-box]");
    if (!form) return;
    ev.preventDefault();
    const id = form.dataset.inlineBox;
    const inp = form.querySelector("[data-inline-input]");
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
    const kindLabel = role?.kind ? engineLabel(role.kind) : "";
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

  registerAutoReloadBlocker(() => {
    if (routerPopOpen) return "router-pop";
    if (replyTo) return "super-reply-quote";
    if (overrideOpen) return "super-override";
    if (openInlineDecisionId || composingInlineId) return "inline-decision-open";
    for (const v of inlineDecisionDrafts.values()) {
      if (String(v || "").trim()) return "inline-decision-draft";
    }
    if (pendingSays.some((m) => m.phase === "sending" || m.phase === "uncertain")) return "super-outbox";
    for (const p of pickedReplyOpts.values()) {
      if (p?.sending || p?.uncertain) return "decision-sending";
    }
    if (evalDiagSending) return "diagnose-sending";
    return "";
  });

  bindComposer($("#super-composer"), $("#super-input"), async (text, draft, meta = {}) => {
    const receipt = sendSuper(text, draft.re, draft.override, "", meta?.fileMachine || "", {
      projectContext: draft.project,
      overrideRef: draft.overrideRef,
    });
    // postSay has written the outbox synchronously. Reload can retry by ID.
    if (!storageWarned && draftUntouched(draft)) {
      try { sessionStorage.removeItem(SUPER_DRAFT_KEY); } catch { storageWarning(); }
    }
    await receipt;
    if (storageWarned && draftUntouched(draft) && !pendingSays.some((m) => !m.id)) saveSuperDraft();
  }, resolveSuperUploadMachine);


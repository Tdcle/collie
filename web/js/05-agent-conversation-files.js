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
    syncSplitComposerUI?.();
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
        const nextHref = "#/p/" + encodeURIComponent(r.pane_id);
        if (isSplitOpen()) openSplit({ kind: "pane", id: r.pane_id, href: nextHref });
        else location.hash = nextHref;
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
    el._drawScheduler?.cancel();
    el._drawFn = null;
  }
  function scheduleThreadDraw(el, fn) {
    if (!el || typeof fn !== "function") return;
    el._drawFn = fn;
    if (!el._drawScheduler) {
      el._drawScheduler = createFrameScheduler(STREAM_FRAME_MS, () => {
        const run = el._drawFn;
        el._drawFn = null;
        if (run) run();
      });
    }
    el._drawScheduler.schedule();
  }
  function flushForegroundDirty() {
    if (typeof superScheduler !== "undefined") superScheduler.flushOnVisible();
    const xEl = $("#x-thread");
    if (xEl?._drawScheduler) xEl._drawScheduler.flushOnVisible();
    const th = $("#thread");
    if (th?._drawScheduler) th._drawScheduler.flushOnVisible();
    if (th?._liveDirty && typeof lastLive !== "undefined" && lastLive) {
      th._liveDirty = false;
      drawLive(lastLive);
    }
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
    th._sig = ""; th._msgs = null; th._pending = null; th._streaming = null; th._blocks = null; th._older = null; th._streamMeta = null; th._liveDirty = false; showRaw = false;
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
    const alive = () => gen === paneStreamGen && es === stream && id === current && isPaneActive();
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
    es.addEventListener("patch", (e) => {
      if (!alive()) return;
      const msgs = applyPatch(th, JSON.parse(e.data));
      keepThread(key, msgs);
      if (document.hidden) scheduleThreadDraw(th, () => alive() && drawThread(threadMsgs(th)));
      else drawThread(msgs);
    });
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
    const curKey = el?.id === "thread" ? routeKeyFor("pane", current)
      : el?.id === "x-thread" ? routeKeyFor("ext", extCur)
      : routeKeyFor(view, view === "ext" ? extCur : current);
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
  const THREAD_SS_KEY = "collie.threadCache.v1";
  const THREAD_SS_MAX_SESSIONS = 6;
  const THREAD_SS_MAX_MSGS = 30;
  const THREAD_SS_MAX_TEXT_CHARS = 4000;
  const THREAD_SS_MAX_BYTES = 512 * 1024;
  const persistedThreads = new Map();
  const persistedThreadSigs = new Map();
  let threadSSHydrated = false;

  function compactThreadMsg(m) {
    if (!m || typeof m !== "object") return null;
    const out = {};
    for (const k of ["kind", "phase", "name", "input", "error", "at"]) {
      if (m[k] !== undefined) out[k] = m[k];
    }
    if (typeof m.text === "string") {
      out.text = m.text.length > THREAD_SS_MAX_TEXT_CHARS ? m.text.slice(0, THREAD_SS_MAX_TEXT_CHARS) : m.text;
    }
    if (typeof m.output === "string") {
      out.output = m.output.length > THREAD_SS_MAX_TEXT_CHARS ? m.output.slice(0, THREAD_SS_MAX_TEXT_CHARS) : m.output;
    }
    return out;
  }
  function hydrateThreadCacheFromSession() {
    if (threadSSHydrated) return;
    threadSSHydrated = true;
    try {
      if (typeof sessionStorage === "undefined" || typeof sessionStorage.getItem !== "function") return;
      const raw = sessionStorage.getItem(THREAD_SS_KEY);
      if (!raw) return;
      const parsed = JSON.parse(raw);
      if (!parsed || parsed.v !== 1 || !Array.isArray(parsed.items)) return;
      for (const entry of parsed.items.slice(-THREAD_SS_MAX_SESSIONS)) {
        if (!Array.isArray(entry) || typeof entry[0] !== "string" || !Array.isArray(entry[1]) || !entry[1].length) continue;
        const [k, msgs] = entry;
        const sliced = msgs.slice(-THREAD_SS_MAX_MSGS);
        persistedThreads.delete(k);
        persistedThreads.set(k, sliced);
        persistedThreadSigs.set(k, JSON.stringify(sliced));
        if (!threadCache.has(k)) threadCache.set(k, sliced);
      }
      while (persistedThreads.size > THREAD_SS_MAX_SESSIONS) {
        const oldest = persistedThreads.keys().next().value;
        persistedThreads.delete(oldest);
        persistedThreadSigs.delete(oldest);
      }
      while (threadCache.size > 20) threadCache.delete(threadCache.keys().next().value);
    } catch {}
  }
  function saveThreadCacheToSession() {
    try {
      if (typeof sessionStorage === "undefined" || typeof sessionStorage.setItem !== "function") return;
      while (persistedThreads.size > 0) {
        const payload = JSON.stringify({ v: 1, items: [...persistedThreads.entries()] });
        if (payload.length <= THREAD_SS_MAX_BYTES) {
          try {
            sessionStorage.setItem(THREAD_SS_KEY, payload);
            return;
          } catch {}
        }
        const oldest = persistedThreads.keys().next().value;
        persistedThreads.delete(oldest);
        persistedThreadSigs.delete(oldest);
      }
      sessionStorage.removeItem?.(THREAD_SS_KEY);
    } catch {}
  }
  function clearThreadSessionCache() {
    persistedThreads.clear();
    persistedThreadSigs.clear();
    threadCache.clear();
    threadPrefetchAt.clear();
    cancelThreadPrefetch();
    try {
      if (typeof sessionStorage !== "undefined") sessionStorage.removeItem?.(THREAD_SS_KEY);
    } catch {}
  }

  const THREAD_PREFETCH_DEBOUNCE_MS = 120;
  const THREAD_PREFETCH_TTL_MS = 15000;
  const threadPrefetchAt = new Map();
  let prefetchTimer = 0;
  let prefetchCtrl = null;
  let prefetchHoverKey = "";
  let prefetchHoverEl = null;

  function resolveSidebarPrefetchTarget(link) {
    const rawHref = link?.getAttribute?.("href") || link?.href || "";
    if (!rawHref.startsWith("#/")) return null;
    if (rawHref.startsWith("#/x/")) {
      const id = decodeURIComponent(rawHref.slice(4));
      const e = ext.find((x) => x.id === id);
      if (!e || !e.kind || !e.session || !extOnline(e)) return null;
      return { key: "x:" + id, id, kind: e.kind, session: e.session, cwd: e.cwd || "", machine: e.machine || "" };
    }
    if (rawHref.startsWith("#/h/")) {
      const hid = decodeURIComponent(rawHref.slice(4));
      const h = hist.find((x) => x.id === hid);
      if (!h || !h.kind || !h.session || !histOnline(h)) return null;
      return { key: "h:" + hid, id: "h:" + hid, kind: h.kind, session: h.session, cwd: h.cwd || "", machine: h.machine || "" };
    }
    if (rawHref.startsWith("#/p/")) {
      const paneId = decodeURIComponent(rawHref.slice(4));
      const p = find(paneId);
      if (!p || !p.kind || !p.session || !extOnline(p)) return null;
      return { key: "p:" + paneId, id: paneId, kind: p.kind, session: p.session, cwd: p.cwd || "", machine: p.machine || "" };
    }
    return null;
  }
  function isPrefetchTargetOpen(target) {
    if (!target) return false;
    if (view === "ext" && (extCur === target.id || extCur === target.key)) return true;
    if (view === "pane" && "p:" + current === target.key) return true;
    return false;
  }
  function cancelThreadPrefetch({ clearHover = true } = {}) {
    if (prefetchTimer) { clearTimeout(prefetchTimer); prefetchTimer = 0; }
    if (prefetchCtrl) {
      const ctrl = prefetchCtrl;
      prefetchCtrl = null;
      try { ctrl.abort(); } catch {}
    }
    if (clearHover) {
      prefetchHoverKey = "";
      prefetchHoverEl = null;
    }
  }
  async function runThreadPrefetch(target) {
    if (!target || isLoginVisible() || document.hidden || isPrefetchTargetOpen(target)) return;
    if (threadCache.has(target.key) && Date.now() - (threadPrefetchAt.get(target.key) || 0) < THREAD_PREFETCH_TTL_MS) return;
    const ctrl = typeof AbortController === "function" ? new AbortController() : null;
    prefetchCtrl = ctrl;
    try {
      const q = new URLSearchParams({ kind: target.kind, session: target.session, cwd: target.cwd || "" });
      if (target.machine) q.set("machine", target.machine);
      const r = await api("/api/transcript?" + q, ctrl ? { signal: ctrl.signal } : {});
      if (ctrl?.signal.aborted) return;
      if (Array.isArray(r?.messages) && r.messages.length) {
        keepThread(target.key, r.messages, { persist: false });
        threadPrefetchAt.set(target.key, Date.now());
      }
    } catch {} finally {
      if (prefetchCtrl === ctrl) prefetchCtrl = null;
    }
  }
  if (typeof sideScroller !== "undefined" && sideScroller?.addEventListener) {
    sideScroller.addEventListener("pointerenter", (ev) => {
      if (ev?.pointerType === "touch") return;
      const link = ev?.target?.closest?.('a.item[href^="#/"]');
      if (!link) return;
      const target = resolveSidebarPrefetchTarget(link);
      if (!target) return;
      if (target.key === prefetchHoverKey) return;
      cancelThreadPrefetch();
      prefetchHoverKey = target.key;
      prefetchHoverEl = link;
      prefetchTimer = setTimeout(() => {
        prefetchTimer = 0;
        if (prefetchHoverKey === target.key) runThreadPrefetch(target);
      }, THREAD_PREFETCH_DEBOUNCE_MS);
    }, { capture: true, passive: true });
    sideScroller.addEventListener("pointerleave", (ev) => {
      if (ev?.target === prefetchHoverEl || ev?.target === sideScroller) {
        cancelThreadPrefetch();
      }
    }, { capture: true, passive: true });
  }
  hydrateThreadCacheFromSession();

  const SKELETON = `<div class="thread-skel" aria-label="读取中">${["user", "a", "a short", "tools", "user short", "a", "a short"].map((c) => `<div class="sk ${c}"></div>`).join("")}</div>`;
  function primeThread(el, key) {
    hydrateThreadCacheFromSession();
    el._sig = ""; el._blocks = null; el._fresh = true;
    const got = key && threadCache.get(key);
    if (got) { drawThread(got, el); el._fresh = true; } else el.innerHTML = SKELETON;
  }
  function keepThread(key, msgs, { persist = true } = {}) {
    if (!key || !msgs || !msgs.length) return;
    threadCache.delete(key);
    threadCache.set(key, msgs.slice(-120));
    while (threadCache.size > 20) threadCache.delete(threadCache.keys().next().value);
    if (persist) {
      const compacted = msgs.slice(-THREAD_SS_MAX_MSGS).map(compactThreadMsg).filter(Boolean);
      if (compacted.length) {
        const nextSig = JSON.stringify(compacted);
        const prevSig = persistedThreadSigs.get(key);
        const lastKey = persistedThreads.size ? [...persistedThreads.keys()].at(-1) : "";
        if (prevSig !== nextSig || lastKey !== key) {
          persistedThreads.delete(key);
          persistedThreads.set(key, compacted);
          persistedThreadSigs.set(key, nextSig);
          while (persistedThreads.size > THREAD_SS_MAX_SESSIONS) {
            const oldest = persistedThreads.keys().next().value;
            persistedThreads.delete(oldest);
            persistedThreadSigs.delete(oldest);
          }
          saveThreadCacheToSession();
        }
      }
    }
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
    const sec = b.closest("section.view");
    const form = sec?.querySelector("form.composer:not([hidden])") || (sec?.classList?.contains("is-docked") ? sec.querySelector("form.composer") : null);
    const input = form?.querySelector("textarea");
    if (!form || !input || input.disabled) { toast("这里没法发消息，去电脑上回答", "attn"); return; }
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

  function splitStreamingSegments(rawText) {
    const src = String(rawText || "").replace(/\r\n?/g, "\n");
    if (!src) return { frozen: [], tail: "" };
    const lines = src.split("\n");
    const frozen = [];
    let buf = [];
    let fenceChar = "";
    let fenceLen = 0;
    let inMath = false;
    let inBracketMath = false;
    let detailsDepth = 0;
    const flushBuf = () => {
      while (buf.length && !buf[buf.length - 1].trim()) buf.pop();
      while (buf.length && !buf[0].trim()) buf.shift();
      if (buf.length) {
        frozen.push(buf.join("\n"));
        buf = [];
      }
    };
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const trimmed = line.trim();
      const isLast = i === lines.length - 1;
      if (fenceChar) {
        buf.push(line);
        const closeRe = new RegExp(`^ {0,3}${fenceChar}{${fenceLen},}\\s*$`);
        if (closeRe.test(line)) {
          fenceChar = "";
          fenceLen = 0;
          if (!isLast && !inMath && !inBracketMath && detailsDepth === 0) {
            flushBuf();
          }
        }
        continue;
      }
      const openFence = line.match(/^ {0,3}(`{3,}|~{3,})/);
      if (openFence && !inMath && !inBracketMath) {
        const ch = openFence[1][0];
        const rest = line.slice(openFence[0].length);
        if (ch !== "`" || !rest.includes("`")) {
          if (buf.length && buf[buf.length - 1].trim() && detailsDepth === 0) {
            flushBuf();
          }
          fenceChar = ch;
          fenceLen = openFence[1].length;
          buf.push(line);
          continue;
        }
      }
      if (!inBracketMath && /^\$\$/.test(trimmed)) {
        if (/^\$\$.+\$\$$/.test(trimmed) && trimmed.length > 4) {
          buf.push(line);
        } else {
          inMath = !inMath;
          buf.push(line);
          if (!inMath && !isLast && detailsDepth === 0) flushBuf();
        }
        continue;
      }
      if (!inMath && trimmed === "\\[") {
        inBracketMath = true;
        buf.push(line);
        continue;
      }
      if (inBracketMath) {
        buf.push(line);
        if (trimmed === "\\]") {
          inBracketMath = false;
          if (!isLast && detailsDepth === 0) flushBuf();
        }
        continue;
      }
      const openDet = (line.match(/<details\b/gi) || []).length;
      const closeDet = (line.match(/<\/details\s*>/gi) || []).length;
      if (openDet || closeDet) {
        detailsDepth = Math.max(0, detailsDepth + openDet - closeDet);
        buf.push(line);
        continue;
      }
      if (!inMath && !inBracketMath && detailsDepth === 0 && !trimmed) {
        if (buf.length) flushBuf();
        continue;
      }
      buf.push(line);
    }
    return { frozen, tail: buf.join("\n") };
  }
  function renderStreamingHTML(rawText) {
    const { frozen, tail } = splitStreamingSegments(rawText);
    const frozenHTML = frozen.map((seg, i) => `<div class="stream-seg" data-seg-idx="${i}">${mdRender(seg, false)}</div>`).join("");
    return `<div class="stream-frozen">${frozenHTML}</div><div class="stream-tail">${tail ? mdRender(tail, true) : ""}</div>`;
  }
  function updateStreamingBubble(node, rawText, prevFrozenHint = null) {
    if (!node) return null;
    const { frozen, tail } = splitStreamingSegments(rawText);
    let frozenEl = node.querySelector?.(".stream-frozen");
    let tailEl = node.querySelector?.(".stream-tail");
    if (!frozenEl || !tailEl) {
      node.innerHTML = `<div class="stream-frozen"></div><div class="stream-tail"></div>`;
      frozenEl = node.querySelector(".stream-frozen");
      tailEl = node.querySelector(".stream-tail");
      node._frozenTexts = [];
      node._tailText = "";
    }
    const prevFrozen = Array.isArray(node._frozenTexts)
      ? node._frozenTexts
      : (Array.isArray(prevFrozenHint) && frozenEl.children.length === prevFrozenHint.length ? prevFrozenHint : []);
    let prefix = 0;
    while (prefix < prevFrozen.length && prefix < frozen.length && prevFrozen[prefix] === frozen[prefix]) prefix++;
    while (frozenEl.children.length > prefix) frozenEl.lastElementChild.remove();
    for (let i = prefix; i < frozen.length; i++) {
      const segEl = document.createElement("div");
      segEl.className = "stream-seg";
      segEl.dataset.segIdx = String(i);
      segEl.innerHTML = mdRender(frozen[i], false);
      frozenEl.appendChild(segEl);
    }
    node._frozenTexts = frozen.slice();
    if (node._tailText !== tail) {
      node._tailText = tail;
      tailEl.innerHTML = tail ? mdRender(tail, true) : "";
    }
    return frozen;
  }

  function drawThread(msgs, el = $("#thread"), empty = "还没有对话。发一条消息开始吧。") {
    cancelScheduledThreadDraw(el);
    cancelScheduledThreadScroll(el);
    // Just opened: start at the latest message; never stick to bottom during loadEarlier().
    const was = !el._loadingEarlier && !el._restoringEarlier && (el._fresh || nearBottom(el) || !el.childElementCount);
    if (msgs.length) el._fresh = false;
    const open = new Set($$("details.tool[open], details.toolrun[open], details.turn-proc[open]", el).map((d) => d.dataset.i));
    if (!msgs.length) { el.innerHTML = `<div class="thread-empty">${empty}</div>`; el._sig = ""; el._blocks = null; el._streamMeta = null; return; }
    const threadWorking = isThreadActivelyWorking(el);
    const convKey = el?._threadKey || el?._earlierIdentity || (el?.id === "x-thread" ? extCur : "") || "";
    const endedHistory = typeof convKey === "string" && convKey.startsWith("h:");
    const blocks = [];
    const anchorCounts = new Map();
    let html = "", i = 0;
    let curTurnKey = "t0";
    let lastStreamMeta = null;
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
        curTurnKey = ak;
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
      let procGroupOrd = 0;
      let assistantOrd = 0;
      for (let k = segStart; k < segEnd; k++) {
        const mk = msgs[k];
        if (mk.kind === "ask") {
          if (procBuf.length) { flushProcessGroup(procBuf, procStart, segWorking); procGroupOrd++; procBuf = []; }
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
        if (procBuf.length) { flushProcessGroup(procBuf, procStart, segWorking); procGroupOrd++; procBuf = []; }
        const ak = `${curTurnKey}:p${procGroupOrd}:a${assistantOrd++}`;
        if (mk.streaming) {
          const splitRes = splitStreamingSegments(mk.text);
          const frozenHTML = splitRes.frozen.map((seg, idx) => `<div class="stream-seg" data-seg-idx="${idx}">${mdRender(seg, false)}</div>`).join("");
          const tailHTML = splitRes.tail ? mdRender(splitRes.tail, true) : "";
          const streamHTML = `<div class="stream-frozen">${frozenHTML}</div><div class="stream-tail">${tailHTML}</div>`;
          const extraImgs = imagesIn(mk.text);
          lastStreamMeta = { index: blocks.length, ak, text: mk.text, frozen: splitRes.frozen };
          html += `<div class="msg assistant streaming" data-anchor-key="${esc(ak)}">${streamHTML}${extraImgs}</div>`;
        } else {
          const rendered = md(mk.text, false);
          const extraImgs = imagesIn(mk.text);
          const extraArts = artifactsIn(mk.text, rendered);
          html += `<div class="msg assistant" data-anchor-key="${esc(ak)}">${rendered}${extraImgs}${extraArts}</div>`;
        }
        cut();
      }
      if (procBuf.length) { flushProcessGroup(procBuf, procStart, segWorking); procGroupOrd++; }
      i = segEnd;
    }
    if (el._loadingEarlier) {
      blocks.unshift(`<div class="earlier-row">加载中…</div>`);
      if (lastStreamMeta) lastStreamMeta.index += 1;
    }
    const old = el._blocks;
    if (old && blocks.length === old.length && blocks.every((b, idx) => b === old[idx])) return;
    const sc = scroller(el);
    // Batched read phase BEFORE DOM write when scrolled up reading history.
    const preAnchor = (!was && !el._loadingEarlier && !el._restoringEarlier) ? captureThreadAnchor(el, sc) : null;
    const canTailPatch = Boolean(
      lastStreamMeta
      && el._streamMeta
      && old
      && blocks.length === old.length
      && lastStreamMeta.index === blocks.length - 1
      && el._streamMeta.index === lastStreamMeta.index
      && el._streamMeta.ak === lastStreamMeta.ak
      && el.children.length === blocks.length
      && el.lastElementChild?.classList?.contains("streaming")
      && el.lastElementChild?.dataset?.anchorKey === lastStreamMeta.ak
      && old.slice(0, -1).every((b, idx) => b === blocks[idx])
    );
    if (canTailPatch) {
      updateStreamingBubble(el.lastElementChild, lastStreamMeta.text, el._streamMeta.frozen);
      el._blocks[lastStreamMeta.index] = blocks[lastStreamMeta.index];
      el._streamMeta = lastStreamMeta;
      el._last = el.lastElementChild;
    } else if (old && el.children.length === old.length && el.lastElementChild === el._last && typeof Node !== "undefined" && el instanceof Node) {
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
      el._blocks = blocks; el._last = el.lastElementChild;
      el._streamMeta = lastStreamMeta;
    } else {
      el.innerHTML = blocks.join("");
      el._blocks = blocks; el._last = el.lastElementChild;
      el._streamMeta = lastStreamMeta;
    }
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
    const prevLiveSt = lastLive?.status;
    const prevStream = (lastLive?.stream_phase || "") + "|" + (lastLive?.streaming || "");
    lastLive = l;
    const th = $("#thread");
    const nextText = l.status === "working" && l.streaming ? l.streaming : "";
    const nextPhase = l.stream_phase || "";
    const nextStream = nextText ? (nextPhase + "|" + nextText) : "";
    if (th) {
      th._streaming = nextText ? { text: nextText, phase: nextPhase } : null;
    }
    if (document.hidden) {
      if (th) {
        th._liveDirty = true;
        scheduleThreadDraw(th, () => {
          if (th._liveDirty && lastLive) {
            th._liveDirty = false;
            drawLive(lastLive);
          } else if (th._redraw) {
            th._redraw();
          }
        });
      }
      return;
    }
    if (th) th._liveDirty = false;
    showWorkerContext(l);
    const needRedraw = prevLiveSt !== l.status || prevStream !== nextStream;
    if (prevLiveSt !== l.status) { syncComposerBtn($("#composer")); syncSplitComposerUI?.(); }
    $("#thread").classList.toggle("asking", l.status === "blocked" && !!l.approval);
    const box = $("#live");
    const was = nearBottom(th);
    let html = "";
    const hasPlan = l.status === "working" && Array.isArray(l.plan) && l.plan.length > 0;
    if (hasPlan) {
      const summary = (l.tail || "").trim() || "正在生成回复…";
      const planKey = JSON.stringify([l.plan, summary, l.started_at || 0]);
      if (box._planKey === planKey && box._html) {
        html = box._html;
      } else {
        box._planKey = planKey;
        html = renderLivePlanCard(l.plan, summary, l.started_at);
      }
    } else if (l.status === "working" && (l.tail || (!nextText && l.meta))) {
      box._planKey = "";
      html = `<div class="live-working"><span class="dot working"></span><pre title="${esc(l.tail || "正在生成回复…")}">${esc(l.tail || "正在生成回复…")}</pre>${l.meta ? `<span class="meta">${esc(l.meta)}</span>` : ""}</div>`;
    } else if (l.status === "blocked" && l.approval) {
      box._planKey = "";
      const v = find(current);
      html = askHTML(l.approval, v ? title(v) : "agent");
    } else {
      box._planKey = "";
    }
    // Live updates arrive every second (the agent's clock ticks); redrawing
    // an unchanged card would replay its entrance and make it jump.
    const liveCardChanged = html !== box._html;
    if (liveCardChanged) {
      box._html = html;
      box.innerHTML = html;
    }
    if (hasPlan) {
      syncLivePlanElapsed(box);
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
  function inferMachineByPath(path) {
    const raw = String(path || "").trim();
    if (!raw) return undefined;
    const ms = (state.machines || []).filter((m) => m && !m.hub);
    if (!ms.length) return undefined;
    const apiId = (m) => (m.local || !m.id || m.id === "hub") ? "" : m.id;
    const isWinMachine = (m) => osKey(m.os) === "win" || /^[A-Za-z]:[\\/]/.test(String(m.home || ""));
    const slashPath = raw.replace(/\\/g, "/");

    // 1) Exact unique m.home directory-boundary prefix match.
    const homeHits = [];
    for (const m of ms) {
      const normHome = String(m.home || "").trim().replace(/\\/g, "/").replace(/\/+$/, "");
      if (!normHome) continue;
      const ci = isWinMachine(m);
      const pCmp = ci ? slashPath.toLowerCase() : slashPath;
      const hCmp = ci ? normHome.toLowerCase() : normHome;
      if (pCmp === hCmp || pCmp.startsWith(hCmp + "/")) {
        homeHits.push(m);
      }
    }
    if (homeHits.length === 1) return apiId(homeHits[0]);

    // 2) Windows drive path or Windows backslash tilde (~\) uniquely matches a single Windows machine.
    if (/^[A-Za-z]:[\\/]/.test(raw) || /^~\\/.test(raw)) {
      const winMs = ms.filter(isWinMachine);
      return winMs.length === 1 ? apiId(winMs[0]) : undefined;
    }

    // 3) POSIX absolute path uniquely matches a single non-Windows machine.
    if (raw.startsWith("/")) {
      const posixMs = ms.filter((m) => !isWinMachine(m) && Boolean(m.os || m.home || m.local));
      return posixMs.length === 1 ? apiId(posixMs[0]) : undefined;
    }
    return undefined;
  }
  function resolveFileMachine(path, el) {
    const m = fileContextMachine(el);
    if (typeof m === "string" && m.includes("!")) return m;
    const inferred = inferMachineByPath(path);
    if (inferred !== undefined) return inferred;
    if (m !== undefined) return m === "hub" ? "" : m;
    return undefined;
  }
  function fileContextMachine(el) {
    const bound = el?.closest?.("[data-file-machine]")?.dataset.fileMachine;
    if (bound !== undefined) return bound;
    if (el?.closest?.("#super-thread")) return undefined;
    if (el?.closest?.("#detail")) return find(current)?.machine ?? "";
    if (el?.closest?.("#v-ext")) {
      const id = extCur || "";
      return (id.startsWith("h:") ? hist.find((h) => h.id === id.slice(2)) : ext.find((x) => x.id === id))?.machine;
    }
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
    const res = await fetch(r.url, { signal, redirect: "manual", headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {}, credentials: r.hub ? "omit" : "same-origin" });
    if (!res.ok) {
      let e;
      try { e = await res.json(); } catch {}
      if (!r.hub) checkHubResponse(res, e, !!e);
      throw Object.assign(new Error(e?.error || "打不开这个文件"), { status: res.status });
    }
    if (!r.hub) checkHubResponse(res, null, !/^text\/html/i.test(res.headers.get("Content-Type") || ""));
    return res;
  }

  const FILE_PREVIEW_CACHE_MAX_ITEMS = 16;
  const FILE_PREVIEW_CACHE_MAX_ITEM_BYTES = 2 << 20;
  const FILE_PREVIEW_CACHE_MAX_TOTAL_BYTES = 8 << 20;
  const FILE_PREVIEW_CACHE_TTL_MS = 60 * 1000;
  const filePreviewCache = new Map();
  let filePreviewCacheBytes = 0;

  const filePreviewCacheKey = (machine, path, offset = 0, asKind = "") =>
    JSON.stringify([machine || "", path, offset || 0, asKind || ""]);
  function clearFilePreviewCache() {
    filePreviewCache.clear();
    filePreviewCacheBytes = 0;
  }
  function getCachedFilePreview(key) {
    const entry = filePreviewCache.get(key);
    if (!entry) return null;
    if (Date.now() - entry.at > FILE_PREVIEW_CACHE_TTL_MS) {
      filePreviewCache.delete(key);
      filePreviewCacheBytes = Math.max(0, filePreviewCacheBytes - entry.size);
      return null;
    }
    filePreviewCache.delete(key);
    filePreviewCache.set(key, entry);
    return entry;
  }
  function putCachedFilePreview(key, meta, f, reqPath = "") {
    const size = f?.blob?.size || 0;
    if (size > FILE_PREVIEW_CACHE_MAX_ITEM_BYTES) return;
    const prev = filePreviewCache.get(key);
    if (prev) {
      filePreviewCache.delete(key);
      filePreviewCacheBytes = Math.max(0, filePreviewCacheBytes - prev.size);
    }
    const { signal: _ms, ...cleanMeta } = meta || {};
    const { signal: _fs, text: _ft, ...cleanFile } = f || {};
    const entry = {
      meta: cleanMeta,
      f: cleanFile,
      machine: cleanMeta.machine ?? cleanFile.machine ?? "",
      reqPath: reqPath || cleanMeta.path || cleanFile.path || "",
      size,
      at: Date.now(),
    };
    filePreviewCache.set(key, entry);
    filePreviewCacheBytes += size;
    while (filePreviewCache.size > FILE_PREVIEW_CACHE_MAX_ITEMS || filePreviewCacheBytes > FILE_PREVIEW_CACHE_MAX_TOTAL_BYTES) {
      const [oldestKey, oldest] = filePreviewCache.entries().next().value;
      filePreviewCache.delete(oldestKey);
      filePreviewCacheBytes = Math.max(0, filePreviewCacheBytes - (oldest?.size || 0));
    }
  }
  function invalidateFilePreviewCache(machine, reqPath) {
    const wantMachine = machine || "";
    for (const [k, entry] of filePreviewCache.entries()) {
      if ((entry.machine || "") === wantMachine && (entry.reqPath === reqPath || entry.meta?.path === reqPath)) {
        filePreviewCache.delete(k);
        filePreviewCacheBytes = Math.max(0, filePreviewCacheBytes - (entry.size || 0));
      }
    }
  }
  function parsePreviewHeaders(res, path, machine, direct = false) {
    const hdr = (k) => res.headers?.get?.(k) || res.headers?.get?.(k.toLowerCase()) || "";
    const parseBoolHdr = (raw) => {
      if (raw === "") return null;
      if (raw === "1" || raw === "true") return true;
      if (raw === "0" || raw === "false") return false;
      return undefined;
    };
    const parseUintHdr = (raw) => {
      if (raw === "") return null;
      if (!/^\d+$/.test(raw)) return undefined;
      const n = Number(raw);
      return Number.isSafeInteger(n) && n >= 0 ? n : undefined;
    };
    const kind = hdr("X-File-Kind");
    const size = parseUintHdr(hdr("X-File-Size"));
    const version = hdr("X-File-Version");
    if (!kind || size === null || size === undefined || !version) return null;
    const rawBinary = hdr("X-File-Binary");
    const rawTruncated = hdr("X-File-Truncated");
    const rawOffset = hdr("X-File-Offset");
    const rawLength = hdr("X-File-Length");
    const rawSlices = hdr("X-File-Slices");
    if (!rawBinary && !rawLength && !rawTruncated && !rawSlices) return null;
    const parsedBinary = parseBoolHdr(rawBinary);
    const parsedTruncated = parseBoolHdr(rawTruncated);
    const parsedOffset = parseUintHdr(rawOffset);
    const parsedLength = parseUintHdr(rawLength);
    const parsedSlices = parseBoolHdr(rawSlices);
    if (
      parsedBinary === undefined ||
      parsedTruncated === undefined ||
      parsedOffset === undefined ||
      parsedLength === undefined ||
      parsedSlices === undefined
    ) return null;
    const safeDecode = (v) => { try { return decodeURIComponent(v); } catch { return v; } };
    const rawPath = hdr("X-File-Path");
    const displayPath = rawPath ? safeDecode(rawPath) : path;
    const rawName = hdr("X-File-Name");
    const displayName = rawName ? safeDecode(rawName) : (displayPath.split(/[\\/]/).pop() || path);
    const modTime = hdr("X-File-ModTime");
    const mime = hdr("X-File-Mime");
    const binary = parsedBinary !== null
      ? parsedBinary
      : ["image", "pdf", "video", "office", "archive", "binary"].includes(kind);
    const slices = parsedSlices !== null ? parsedSlices : true;
    return {
      ok: true,
      kind,
      size,
      path: displayPath || path,
      name: displayName,
      version,
      modTime,
      mime,
      binary,
      truncated: parsedTruncated,
      offset: parsedOffset,
      length: parsedLength,
      slices,
      machine,
      direct,
    };
  }
  async function trySingleRttPreview(path, machine, { offset = 0, limit = previewSlice, signal, automatic = false } = {}) {
    const params = { preview: 1, offset, limit };
    let direct = false;
    let res;
    try {
      res = await fileResponse(path, machine, params, signal);
    } catch (err) {
      if (err.status === 400) return { fallback: true, direct };
      if (automatic || err.gatewayAuth || signal?.aborted || err.status !== 403 ||
          !confirm(`文件在允许目录外或经过链接。以所有者身份直接读取此文件？\n${machineName(machine)} · ${path}`)) throw err;
      direct = true;
      try {
        res = await fileResponse(path, machine, { ...params, direct: 1 }, signal);
      } catch (err2) {
        if (err2.status === 400) return { fallback: true, direct };
        throw err2;
      }
    }
    const cancelBody = () => {
      try { res.body?.cancel?.()?.catch?.(() => {}); } catch {}
    };
    if (signal?.aborted) {
      cancelBody();
      return { fallback: false, meta: null, f: null };
    }
    const meta = parsePreviewHeaders(res, path, machine, direct);
    if (!meta) {
      cancelBody();
      return { fallback: true, direct };
    }
    const actualOffset = meta.offset ?? offset;
    const isMedia = meta.kind === "image" || meta.kind === "pdf";
    const isNonPreviewableBinary = ["office", "archive", "binary", "video"].includes(meta.kind);
    if (isNonPreviewableBinary || (meta.binary && !isMedia)) {
      cancelBody();
      const length = meta.length ?? 0;
      const truncated = meta.truncated !== null ? meta.truncated : (actualOffset < meta.size);
      const nextMeta = { ...meta, offset: actualOffset, length, truncated, signal };
      return { fallback: false, meta: nextMeta, f: { ...nextMeta, blob: null } };
    }
    if (isMedia) {
      if (meta.size > FILE_DL_MAX) {
        cancelBody();
        throw new Error("文件超过 100 MB 预览上限");
      }
      if (meta.size === 0) {
        cancelBody();
        const nextMeta = { ...meta, offset: actualOffset, length: 0, truncated: false, signal };
        return { fallback: false, meta: nextMeta, f: { ...nextMeta, blob: new Blob([], { type: meta.mime || "" }) } };
      }
      if (meta.binary || meta.length === 0 || (meta.length !== null && meta.length !== meta.size)) {
        cancelBody();
        return { fallback: false, meta: { ...meta, offset: actualOffset, signal }, f: null };
      }
      const blob = await res.blob();
      if (signal?.aborted) return { fallback: false, meta: { ...meta, offset: actualOffset, signal }, f: null };
      if (blob.size !== meta.size) {
        return { fallback: false, meta: { ...meta, offset: actualOffset, signal }, f: null };
      }
      const length = meta.length ?? blob.size;
      const truncated = meta.truncated !== null ? meta.truncated : false;
      const nextMeta = { ...meta, offset: actualOffset, length, truncated, signal };
      return { fallback: false, meta: nextMeta, f: { ...nextMeta, blob } };
    }
    const blob = await res.blob();
    if (signal?.aborted) return { fallback: false, meta: { ...meta, offset: actualOffset, signal }, f: null };
    if (meta.length !== null && blob.size !== meta.length) {
      return { fallback: false, meta: { ...meta, offset: actualOffset, signal }, f: null };
    }
    const length = meta.length ?? blob.size;
    const truncated = meta.truncated !== null ? meta.truncated : (actualOffset + length < meta.size);
    const nextMeta = { ...meta, offset: actualOffset, length, truncated, signal };
    return { fallback: false, meta: nextMeta, f: { ...nextMeta, blob } };
  }

  async function fileMeta(path, machine, signal, automatic = false, preApprovedDirect = false) {
    if (machine === "hub") machine = "";
    if (typeof machine !== "string" || !machine.includes("!")) {
      const inferred = inferMachineByPath(path);
      if (inferred !== undefined) machine = inferred;
    }
    machine ??= await chooseFileMachine(path, signal);
    if (machine === null || signal?.aborted) return null;
    if (machine === "hub") machine = "";
    let direct = Boolean(preApprovedDirect);
    let res;
    try { res = await fileResponse(path, machine, direct ? { meta: 1, direct: 1 } : { meta: 1 }, signal); }
    catch (err) {
      if (direct || automatic || err.gatewayAuth || signal?.aborted || err.status !== 403 ||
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
    return { ...f, blob, offset, length: blob.size, truncated: offset + blob.size < f.size, kind: res.headers.get("X-File-Kind") || f.kind };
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
  let lbMachine, lbCurrent = null;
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
  function closeLightboxIfPendingUrl(url) {
    if (!url) return;
    const dlg = $("#img-lightbox");
    const img = $("#ilb-img");
    const matchesCurrent = Boolean(img && (img.getAttribute?.("src") === url || img.src === url));
    const matchesGallery = lbItems.some((it) => it && typeof it === "object" && it.url === url);
    if (dlg?.open && (matchesCurrent || matchesGallery)) {
      closeImageModal();
    } else if (!dlg?.open && matchesGallery) {
      lbItems = [];
      lbIdx = 0;
    }
  }
  function closeImageModal() {
    const dlg = $("#img-lightbox");
    if (!dlg) return;
    transfers.light?.abort();
    lbSeq++;
    if (dlg.open) dlg.close();
    const img = $("#ilb-img");
    if (img) { img.removeAttribute("src"); img.hidden = true; img.classList.remove("zoomed", "is-svg"); }
    syncLbZoomUI(false);
    lbItems = [];
    lbIdx = 0;
    if (lbUrl) { URL.revokeObjectURL(lbUrl); lbUrl = ""; }
    const dl = $("#ilb-dl"), openBtn = $("#ilb-open");
    if (dl) { dl.hidden = true; dl.removeAttribute("href"); }
    if (openBtn) { openBtn.hidden = true; openBtn.removeAttribute("href"); }
    lbCurrent = null;
    syncLocalHeadButtons("ilb", null);
  }
  async function showLbAt(index) {
    if (!lbItems.length) return;
    lbIdx = ((index % lbItems.length) + lbItems.length) % lbItems.length;
    const entry = lbItems[lbIdx];
    const isObj = Boolean(entry && typeof entry === "object");
    const path = isObj ? String(entry.path || "") : String(entry || "");
    const isLocalBlob = Boolean(isObj && entry.url && !entry.path);
    const dlg = $("#img-lightbox"), img = $("#ilb-img"), note = $("#ilb-note"), dl = $("#ilb-dl"), openBtn = $("#ilb-open");
    if (!dlg || !img) return;
    const seq = ++lbSeq, signal = beginFile("light");
    const isHttp = !isLocalBlob && /^https?:\/\//i.test(path);
    const fname = (isObj && entry.title)
      ? String(entry.title)
      : ((isLocalBlob ? String(entry.url) : path).split(/[?#]/)[0].split(/[\\/]/).pop() || "image.png");
    const isSvg = /\.svg(?:$|[?#])/i.test(path) || /\.svg(?:$|[?#])/i.test(fname);
    $("#ilb-name").textContent = fname;
    $("#ilb-info").textContent = isLocalBlob
      ? (entry.info || "待发送图片")
      : (isHttp ? path : tilde(path));
    img.classList.remove("zoomed");
    img.classList.toggle("is-svg", isSvg);
    img.alt = (isObj && entry.alt) ? String(entry.alt) : fname;
    syncLbZoomUI(false);
    syncLbGalleryUI();
    dl.hidden = true;
    dl.removeAttribute("href");
    if (openBtn) { openBtn.hidden = true; openBtn.removeAttribute("href"); }
    lbCurrent = null;
    syncLocalHeadButtons("ilb", null);
    if (lbUrl) { URL.revokeObjectURL(lbUrl); lbUrl = ""; }

    const bindReady = (srcUrl, openUrl = srcUrl, dlName = fname) => {
      note.hidden = true;
      img.src = srcUrl;
      img.hidden = false;
      dl.href = srcUrl;
      dl.download = dlName;
      dl.hidden = false;
      if (openBtn) {
        if (openUrl) {
          openBtn.href = openUrl;
          openBtn.hidden = false;
        } else {
          openBtn.hidden = true;
          openBtn.removeAttribute("href");
        }
      }
    };

    if (isLocalBlob) {
      // Pending composer blob URLs belong to form._files; never store in lbUrl or revoke here.
      bindReady(entry.url, "", fname);
      if (!dlg.open) dlg.showModal();
      return;
    }

    if (isHttp) {
      bindReady(path, path);
      if (!dlg.open) dlg.showModal();
      return;
    }

    img.removeAttribute("src");
    img.hidden = true;
    note.textContent = "正在加载原图…";
    note.hidden = false;
    if (!dlg.open) dlg.showModal();
    try {
      let itemMachine = (typeof lbMachine === "string" && lbMachine.includes("!"))
        ? lbMachine
        : (inferMachineByPath(path) ?? lbMachine);
      if (itemMachine === "hub") itemMachine = "";
      if (itemMachine === undefined) {
        itemMachine = await chooseFileMachine(path, signal);
        if (seq !== lbSeq) return;
        if (itemMachine === null) { closeImageModal(); return; }
        if (itemMachine === "hub") itemMachine = "";
      }
      const cacheKey = filePreviewCacheKey(itemMachine, path, 0, "image");
      const cached = getCachedFilePreview(cacheKey);
      let meta = null, f = null;
      if (cached && cached.meta?.kind === "image" && cached.f?.blob) {
        meta = { ...cached.meta, signal };
        f = { ...cached.f, signal };
      } else {
        const oneShot = await trySingleRttPreview(path, itemMachine, { offset: 0, limit: previewSlice, signal });
        if (seq !== lbSeq) return;
        if (!oneShot.fallback) {
          meta = oneShot.meta;
          if (!meta) { closeImageModal(); return; }
          if (meta.kind !== "image") throw new Error("这个文件无法作为图片预览");
          f = oneShot.f || await readPreview(path, meta);
        } else {
          meta = await fileMeta(path, itemMachine, signal, false, oneShot.direct);
          if (seq !== lbSeq) return;
          if (!meta) { closeImageModal(); return; }
          if (meta.kind !== "image") throw new Error("这个文件无法作为图片预览");
          f = await readPreview(path, meta);
        }
        if (seq !== lbSeq || !f) return;
        putCachedFilePreview(cacheKey, meta, f, path);
      }
      if (lbMachine === undefined) lbMachine = meta.machine;
      const dlName = meta.name || fname;
      if (meta.name) $("#ilb-name").textContent = meta.name;
      lbCurrent = { path, displayPath: meta.path || path, machine: meta.machine, modTime: meta.modTime || "", mime: meta.mime || "" };
      syncLocalHeadButtons("ilb", lbCurrent);
      const where = (state.machines || []).length > 1 ? machineName(f.machine) + " · " : "";
      $("#ilb-info").textContent = where + f.path + (f.size ? " · " + fmtSize(f.size) : "");
      const ext = fname.split(".").pop().toLowerCase();
      const imgMime = (f.mime && f.mime.startsWith("image/")) ? f.mime : (IMG_TYPE[ext] || "image/" + ext);
      lbUrl = URL.createObjectURL(new Blob([f.blob], { type: imgMime }));
      bindReady(lbUrl, wideFileHash(path, f.machine || ""), dlName);
    } catch (err) {
      if (seq !== lbSeq || signal.aborted) return;
      note.textContent = err.message || "原图读取失败";
      note.hidden = false;
    }
  }
  function openPendingLightbox(items, startIdx = 0) {
    if (!Array.isArray(items) || !items.length) return false;
    lbMachine = undefined;
    lbItems = items;
    showLbAt(startIdx);
    return true;
  }
  async function openImageModal(path, triggerEl = null, machine) {
    const fallback = fileContextMachine(triggerEl);
    const normFallback = fallback === "hub" ? "" : fallback;
    lbMachine = machine !== undefined ? (machine === "hub" ? "" : machine) : normFallback;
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
    const img = $("#ilb-img");
    if (img) { img.removeAttribute("src"); img.hidden = true; img.classList.remove("zoomed", "is-svg"); }
    syncLbZoomUI(false);
    lbItems = [];
    lbIdx = 0;
    if (lbUrl) { URL.revokeObjectURL(lbUrl); lbUrl = ""; }
    const dl = $("#ilb-dl"), openBtn = $("#ilb-open");
    if (dl) { dl.hidden = true; dl.removeAttribute("href"); }
    if (openBtn) { openBtn.hidden = true; openBtn.removeAttribute("href"); }
    lbCurrent = null;
    syncLocalHeadButtons("ilb", null);
  });

  const HL = window.CollieHighlight || { HL_MAX_BYTES: 200 * 1024, HL_MAX_LINES: 5000, detectCodeLang: () => null, highlightCode: (c) => esc(c) };
  const MATH = window.CollieMath || { renderMath: (s) => esc(s), extractMathSegments: (s) => s };
  let fileRawText = "", wideRawText = "";
  let currentOpenFile = null, wideOpenFile = null;
  function syncLocalHeadButtons(prefix, info) {
    const openBtn = $("#" + prefix + "-local-open");
    const revealBtn = $("#" + prefix + "-local-reveal");
    const isLocal = Boolean(info && isLocalMachine(info.machine));
    const p = info ? (info.displayPath || info.path) : "";
    if (openBtn) openBtn.hidden = !isLocal || isBlockedLocalExec(p);
    if (revealBtn) revealBtn.hidden = !isLocal;
  }
  function setFileHead(langLabel = "", rawText = "", copyable = false) {
    fileRawText = rawText || "";
    const lEl = $("#fv-lang"), cWrap = $("#fv-copy-wrap"), cBtn = $("#fv-copy"), dlBtn = $("#fv-dl"), wideBtn = $("#fv-wide");
    if (lEl) { lEl.hidden = !langLabel; lEl.textContent = langLabel; }
    if (cWrap) cWrap.hidden = !copyable;
    if (dlBtn) dlBtn.hidden = !currentOpenFile;
    syncLocalHeadButtons("fv", currentOpenFile);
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
    syncLocalHeadButtons("rv", wideOpenFile);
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

  function openFile(path, triggerEl = null, machine) {
    if (IMG_EXT.test(path)) return openImageModal(path, triggerEl, machine);
    const resolved = machine !== undefined ? (machine === "hub" ? "" : machine) : resolveFileMachine(path, triggerEl);
    return previewFile(path, resolved, false);
  }
  function openWideFile(path, machine) {
    return previewFile(path, machine, true);
  }
  async function previewFile(path, machine, wide, previous = null, offset = 0, { bypassCache = false } = {}) {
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
      if (machine === "hub") machine = "";
      if (typeof machine !== "string" || !machine.includes("!")) {
        const inferred = inferMachineByPath(path);
        if (inferred !== undefined) machine = inferred;
      }
      machine ??= await chooseFileMachine(path, signal);
      if (!current()) return;
      if (machine === null) { body.innerHTML = readStateHTML("empty", "未选择电脑"); return; }
      if (machine === "hub") machine = "";
      const asKind = IMG_EXT.test(path) ? "image" : /\.pdf$/i.test(path) ? "pdf" : "";
      const cacheKey = filePreviewCacheKey(machine, path, offset, asKind);
      let meta = null, f = null;
      const cached = !bypassCache ? getCachedFilePreview(cacheKey) : null;
      if (cached) {
        meta = { ...cached.meta, signal };
        f = { ...cached.f, signal };
      } else {
        if (!previous) {
          const oneShot = await trySingleRttPreview(path, machine, { offset, limit: previewSlice, signal });
          if (!current()) return;
          if (!oneShot.fallback) {
            meta = oneShot.meta;
            if (!meta) { body.innerHTML = readStateHTML("empty", "未选择电脑"); return; }
            machine = meta.machine;
            f = oneShot.f || await readPreview(path, meta, offset);
          } else {
            meta = await fileMeta(path, machine, signal, false, oneShot.direct);
            if (!current()) return;
            if (!meta) { body.innerHTML = readStateHTML("empty", "未选择电脑"); return; }
            machine = meta.machine;
            f = await readPreview(path, meta, offset);
          }
        } else {
          meta = previous ? { ...previous, signal } : await fileMeta(path, machine, signal);
          if (!current()) return;
          if (!meta) { body.innerHTML = readStateHTML("empty", "未选择电脑"); return; }
          machine = meta.machine;
          f = await readPreview(path, meta, offset);
        }
        if (!current() || !f) return;
        putCachedFilePreview(filePreviewCacheKey(machine, path, offset, asKind), meta, f, path);
      }
      machine = meta.machine;
      if (f.blob && !["image","pdf"].includes(f.kind) && f.text === undefined) f.text = await f.blob.text();
      if (!current()) return;
      const displayName = f.name || meta.name;
      if (displayName) {
        $("#" + prefix + "-name").textContent = displayName;
        if (wide) document.title = displayName + " · Collie";
      }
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
        const imgMime = (f.mime && f.mime.startsWith("image/")) ? f.mime : (IMG_TYPE[ext] || "image/" + ext);
        const src = setObjectURL(new Blob([f.blob], { type: imgMime }));
        body.innerHTML = `<div class="fv-img rv-img"><img src="${src}" data-wide-img="${esc(path)}" alt="${esc(displayName || fname)}"></div>`;
      } else {
        const done = await artifactUI.renderRichFilePane(path, f, setObjectURL, { body, pathEl, setHead, codeId, wide });
        if (!current()) return;
        if (!done) await renderCodeOrTextInto(body, path, f, setHead, codeId);
      }
      if (!current()) return;
      const dl = $("#" + prefix + "-dl");
      if (dl) dl.hidden = f.kind !== "video" && f.size > FILE_DL_MAX;
      pathEl.textContent = machineName(machine) + " · " + f.path + " · " + fmtSize(f.size);
      const sliceOffset = Number.isSafeInteger(f.offset) ? f.offset : offset;
      const sliceLen = f.blob ? f.blob.size : (f.length ?? 0);
      const isTruncated = f.truncated !== undefined && f.truncated !== null
        ? (f.truncated || sliceOffset > 0)
        : (f.size > sliceLen || sliceOffset > 0);
      if (f.text !== undefined && isTruncated) {
        const end = sliceOffset + sliceLen;
        const nav = document.createElement("div");
        nav.className = "fv-toolbar";
        nav.innerHTML = `<span>已截断 · ${sliceOffset + 1}–${end} / ${f.size} B</span>`;
        if (f.slices) for (const [label, pos] of [["上一片", sliceOffset - previewSlice], ["下一片", end]]) {
          if (pos < 0 || pos >= f.size || pos === sliceOffset) continue;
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
      if (e.status === 409) invalidateFilePreviewCache(machine, path);
      body.innerHTML = readStateHTML(e.status === 409 ? "stale" : "error", e.message, "file-retry");
      const retry = body.querySelector("button");
      if (retry) retry.onclick = () => { if (current()) previewFile(path, machine, wide, null, 0, { bypassCache: true }); };
    }
  }

  const artifactUI = window.CollieArtifacts
    ? window.CollieArtifacts.initArtifacts({
        $, esc, tilde, fmtSize, toast, routeReq, findFile: (p, m, el) => fileMeta(p, m ?? resolveFileMachine(p, el)),
        resolveMachine: (p, fallback) => {
          if (typeof fallback === "string" && fallback.includes("!")) return fallback;
          const inferred = inferMachineByPath(p);
          if (inferred !== undefined) return inferred;
          return fallback === "hub" ? "" : fallback;
        },
        machineName, getMachinesCount: () => (state.machines || []).length,
        mdRender: (s) => mdRender(s), showFilePane: () => showFilePane(),
        openFile, setFileHead, HL,
        isLocalMachine, isBlockedLocalExec, openLocalFile,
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
  for (const [prefix, getInfo] of [
    ["fv", () => currentOpenFile],
    ["rv", () => wideOpenFile],
    ["ilb", () => lbCurrent],
  ]) {
    $("#" + prefix + "-local-open")?.addEventListener("click", (ev) => {
      const info = getInfo();
      if (!info) return;
      openLocalFile(info.displayPath || info.path, "open", ev.currentTarget);
    });
    $("#" + prefix + "-local-reveal")?.addEventListener("click", (ev) => {
      const info = getInfo();
      if (!info) return;
      openLocalFile(info.displayPath || info.path, "reveal", ev.currentTarget);
    });
  }
  document.addEventListener("collie:localhost", () => {
    syncLocalHeadButtons("fv", currentOpenFile);
    syncLocalHeadButtons("rv", wideOpenFile);
    syncLocalHeadButtons("ilb", lbCurrent);
    if (typeof superRows !== "undefined" && superRows?.clear) superRows.clear();
    if (typeof renderSuper === "function" && view === "collie" && sup?.entries?.length) {
      renderSuper();
    }
    if (isPaneActive() && typeof $("#thread")?._redraw === "function") $("#thread")._redraw();
    if (isExtActive() && typeof $("#x-thread")?._redraw === "function") $("#x-thread")._redraw();
  });
  // Images a message carries ("[image:~/.collie/images/….png]" or any local
  // Windows/Unix image path) show inline; tap to open the full viewer panel.
  const IMG_TOKEN = /\[image:((?:~[\\/]|\/|[A-Za-z]:[\\/])[^\]\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp))\]\n?/gi;
  const thumbs = new Map(), thumbJobs = new Map();
  let thumbBytes = 0;
  const thumbBudget = 12 << 20;
  const IMG_RUN = /(?:\[image:(?:~[\\/]|\/|[A-Za-z]:[\\/])[^\]\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp)\]\n?)+/gi;
  const thumbBtn = (p, cls = "") => `<button type="button" class="thumb${cls ? " " + cls : ""}" data-img="${esc(p)}" aria-label="点击查看大图"><img alt="" draggable="false"></button>`;
  const withImages = (html, cls = "") => html.includes("[image:") ? html.replace(IMG_RUN, (run) => `<span class="thumbs${cls ? " " + cls : ""}">${run.replace(IMG_TOKEN, (_, p) => thumbBtn(p, cls))}</span>`) : html;
  const thumbRetryDelays = [500, 1200, 2500];
  const thumbRetries = new Map();
  function clearThumbRetry(img) {
    clearTimeout(thumbRetries.get(img));
    thumbRetries.delete(img);
  }
  function retryBrokenThumbs() {
    if (document.hidden || isLoginVisible()) return;
    for (const img of thumbRetries.keys()) {
      clearThumbRetry(img);
      if (img.isConnected) loadThumb(img);
    }
  }
  async function loadThumb(img, attempt = 0) {
    clearThumbRetry(img);
    const btn = img.parentElement;
    const path = btn.dataset.img;
    const machine = resolveFileMachine(path, img);
    // Do not issue speculative cross-machine probes for ambiguous chat paths.
    if (machine == null && (state.machines?.length || 0) > 1) {
      btn.classList.add("needs-machine");
      btn.setAttribute("aria-label", "点击选择电脑查看");
      img.alt = "点击选择电脑查看";
      return;
    }
    btn.classList.remove("needs-machine");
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
      btn.classList.remove("broken");
      img.src = thumbs.get(key).url;
    } catch (err) {
      if (!live()) return;
      const transient = !err.gatewayAuth && (err.transient || err.name === "TypeError" ||
        [408, 429, 502, 503, 504].includes(err.status));
      if (transient && attempt < thumbRetryDelays.length) {
        const timer = setTimeout(() => {
          if (thumbRetries.get(img) !== timer) return;
          if (!img.isConnected) return clearThumbRetry(img);
          if (!document.hidden && !isLoginVisible()) loadThumb(img, attempt + 1);
        }, thumbRetryDelays[attempt]);
        thumbRetries.set(img, timer);
      } else {
        if (transient) thumbRetries.set(img, 0);
        btn.classList.add("broken");
      }
    } finally {
      if (thumbJobs.get(img) === job) thumbJobs.delete(img);
    }
  }
  let thumbSerial = 0;
  // Under each Collie message, on hover: copy, quote, and when it was said.
  const ICON_COPY = `<svg viewBox="0 0 24 24"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>`;
  const CODE_FOLD_THRESHOLD = 18;
  const CODE_FOLD_HEAD = 14;
  const ICON_CODE_CHEV = `<svg class="code-fold-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg>`;
  function splitHighlightedLines(html, keepLines) {
    let lineCount = 0;
    const openTags = [];
    for (let i = 0; i < html.length; ) {
      const ch = html[i];
      if (ch === "<") {
        const end = html.indexOf(">", i);
        if (end < 0) break;
        const tag = html.slice(i, end + 1);
        if (tag.startsWith("</")) openTags.pop();
        else if (!tag.endsWith("/>")) openTags.push(tag);
        i = end + 1;
        continue;
      }
      if (ch === "\n") {
        lineCount++;
        if (lineCount === keepLines) {
          const closeAll = openTags.length ? "</span>".repeat(openTags.length) : "";
          const reopenAll = openTags.join("");
          return { head: html.slice(0, i) + closeAll, tail: reopenAll + html.slice(i + 1) };
        }
      }
      i++;
    }
    return { head: html, tail: "" };
  }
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
        const fenceTag = String(fm[3] || "").trim().split(/[\s:{}]/)[0].toLowerCase().replace(/^language-/, "");
        const end = fenceEnd(lines, i, fm);
        const bodyLines = [];
        let j = i + 1;
        while (j < end) {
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
    const cf = ev.target.closest("[data-code-fold]");
    if (cf) {
      const cb = cf.closest(".codeblock[data-foldable]");
      if (cb) {
        const expanded = cb.classList.contains("is-collapsed");
        const pre = cb.querySelector("pre");
        const savedScrollLeft = pre ? pre.scrollLeft : 0;
        const tail = cb.querySelector(".code-tail");
        const lbl = cf.querySelector("[data-fold-label]");
        const total = Number(cb.dataset?.totalLines) || 0;
        const head = Number(cb.dataset?.headLines) || CODE_FOLD_HEAD;
        const remain = Math.max(0, total - head);
        cb.classList.toggle("is-collapsed", !expanded);
        cf.setAttribute("aria-expanded", String(expanded));
        if (tail) {
          if (expanded) {
            tail.removeAttribute?.("hidden");
            tail.hidden = false;
          } else {
            tail.setAttribute?.("hidden", "");
            tail.hidden = true;
          }
        }
        if (lbl) lbl.textContent = expanded ? "收起代码" : `展开剩余 ${remain} 行`;
        if (pre && savedScrollLeft) pre.scrollLeft = savedScrollLeft;
      }
      return;
    }
    const cc = ev.target.closest("[data-copy-code]");
    if (cc) {
      const codeEl = cc.closest(".codeblock")?.querySelector("code");
      const headPart = codeEl?.querySelector?.(".code-head-part");
      const tailPart = codeEl?.querySelector?.(".code-tail");
      const raw = (headPart && tailPart)
        ? (headPart.textContent || "") + "\n" + (tailPart.textContent || "")
        : (codeEl?.textContent || "");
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
    for (const img of thumbRetries.keys()) if (!img.isConnected) clearThumbRetry(img);
    for (const [img, job] of thumbJobs) if (!img.isConnected) job.abort();
    for (const img of document.querySelectorAll(".thumb img:not([src])")) if (!img.dataset.asked) { img.dataset.asked = 1; loadThumb(img); }
  }).observe(document.body, { childList: true, subtree: true });

  // Open Lightbox on the capture phase for inline thumbnail buttons so third-party
  // browser extensions calling stopPropagation()/preventDefault() on child <img>
  // nodes or ancestors during bubbling cannot swallow thumbnail clicks.
  document.addEventListener("click", (e) => {
    if (typeof e.button === "number" && e.button !== 0) return;
    const t = e.target?.closest?.(".thumb[data-img]");
    if (t) { e.preventDefault(); openImageModal(t.dataset.img, t); }
  }, true);

  document.addEventListener("click", (e) => {
    if (e.target?.closest?.(".thumb[data-img]")) return;
    const wideImg = e.target.closest(".rv-img img[data-wide-img]");
    if (wideImg) { e.preventDefault(); openImageModal(wideImg.dataset.wideImg, wideImg); return; }
    const a = e.target.closest("a.fpath");
    if (!a) return;
    if (e.defaultPrevented || (typeof e.button === "number" && e.button !== 0) || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    const p = a.dataset.path;
    if (view === "file" && !IMG_EXT.test((p || "").split(/[?#]/)[0])) {
      location.hash = wideFileHash(p, resolveFileMachine(p, a) ?? wideOpenFile?.machine ?? "");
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

  // Match a closing line, not an inline run of ticks. Markdown examples
  // may themselves contain typed fences. Code in other languages is opaque.
  function fenceEnd(lines, start, open, streaming = false) {
    const markdown = info => /^(?:language-)?(?:md|mdx|markdown)(?:[\s{:]|$)/i.test(info.trim());
    const mark = open[2][0], width = open[2].length;
    const stack = [{ width, md: markdown(open[3]) }];
    let fallback = -1;
    for (let j = start + 1; j < lines.length; j++) {
      const m = lines[j].match(/^( {0,3})(\x60{3,}|~{3,})(.*)$/);
      if (!m || m[2][0] !== mark || m[2].length < width) continue;
      const top = stack[stack.length - 1];
      if (!m[3].trim()) {
        if (stack.length === 1) return j;
        if (fallback < 0) fallback = j;
        if (m[2].length >= top.width) stack.pop();
      } else if (top.md && m[2].length >= top.width && !(mark === "\x60" && m[3].includes(mark))) {
        stack.push({ width: m[2].length, md: markdown(m[3]) });
      }
    }
    // A partial stream can still close its outer fence later.
    return !streaming && fallback >= 0 ? fallback : lines.length;
  }

  function extractCodeBlocks(text, streaming, render) {
    if (!text.includes("\x60\x60\x60") && !text.includes("~~~")) return text;
    const lines = text.split("\n"), out = [];
    for (let i = 0; i < lines.length; i++) {
      const open = lines[i].match(/^( {0,3})(\x60{3,}|~{3,})(.*)$/);
      if (!open || (open[2][0] === "\x60" && open[3].includes("\x60")) ||
          (!streaming && !open[3].trim() && /^\s*<\/details>\s*$/i.test(lines[i + 1] || ""))) {
        out.push(lines[i]);
        continue;
      }
      const end = fenceEnd(lines, i, open, streaming);
      out.push(render(open[3], lines.slice(i + 1, end).join("\n")));
      i = end;
    }
    return out.join("\n");
  }

  const ICON_TASK_BOX_DONE = `<svg class="md-task-svg" viewBox="0 0 16 16" aria-hidden="true"><rect x="1.5" y="1.5" width="13" height="13" rx="4" fill="currentColor"/><path d="M4.6 8.2 6.9 10.5 11.4 5.6" fill="none" stroke="var(--md-task-chk, var(--bg))" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
  const ICON_TASK_BOX_TODO = `<svg class="md-task-svg" viewBox="0 0 16 16" aria-hidden="true"><rect x="1.5" y="1.5" width="13" height="13" rx="4" fill="none" stroke="currentColor" stroke-width="1.4"/></svg>`;
  function measureMdIndent(str, startCol = 0) {
    let w = startCol;
    for (let i = 0; i < str.length; i++) {
      w += str[i] === "\t" ? (4 - (w % 4)) : 1;
    }
    return w - startCol;
  }
  function listItemContentIndent(line) {
    const m = line.match(/^([ \t]*)([-*+•]|\d+[.)])([ \t]+)(.*)$/);
    if (!m) return -1;
    const base = measureMdIndent(m[1]);
    const markerEnd = base + m[2].length;
    const afterCols = measureMdIndent(m[3], markerEnd);
    if (!m[4].trim() || afterCols >= 5) return markerEnd + 1;
    return markerEnd + afterCols;
  }

  const mdCache = new Map();
  const mdBudget = 4 << 20;
  let mdBytes = 0;
  let mdMachinesSig = "";
  function md(src, streaming = false) {
    const sig = (state.machines || [])
      .filter((m) => m && !m.hub)
      .map((m) => `${m.id || ""}:${m.os || ""}:${m.home || ""}:${m.local ? 1 : 0}`)
      .join("|");
    if (sig !== mdMachinesSig) {
      mdMachinesSig = sig;
      mdCache.clear();
      mdBytes = 0;
    }
    const key = String(src || "");
    if (streaming) return mdRender(key, true);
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
  function mdRender(src, streaming = false) {
    const blocks = [];
    const inlineMath = [];
    const URL_RE = /(?<![="'>\w\/])https?:\/\/[^\s<>"\u0000-\u0004，。；：、！？）」』】（「『【]+/g;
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
    const fpathHref = (rawP) => esc(wideFileHash(rawP, inferMachineByPath(rawP) || ""));
    const cleanDecodedPath = (rawP) => {
      let p = rawP.replace(/&amp;/g, "&");
      try { p = decodeURI(p); } catch {}
      return p.replace(/[\u0000-\u0004]/g, "");
    };
    const formatBold = (str) => str
      .replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>")
      .replace(/__([^_\n]+)__/g, "<strong>$1</strong>");
    const inline = (s) => {
      const codes = [];
      const spans = [];
      const hold = (h) => `\u0001${spans.push(h) - 1}\u0001`;
      const resolveLinkLabel = (label) => formatBold(label)
        .replace(/\u0002(\d+)\u0002/g, (_, i) => codes[+i]?.plainHtml ?? "");
      const resolveImgAlt = (alt) => alt
        .replace(/\u0002(\d+)\u0002/g, (_, i) => codes[+i]?.c ?? "");
      let out = s
        // 1. Extract inline code into a dedicated \u0002N\u0002 table first so
        //    link labels keep <code> without nested <a> or leaked placeholders.
        .replace(/`([^`\n]+)`/g, (_, c) => {
          const raw = unesc(c).trim();
          const plainHtml = `<code>${c}</code>`;
          let standaloneHtml = plainHtml;
          const cleanP = parseInlineCodePath(raw);
          if (cleanP) {
            const ep = esc(cleanP);
            standaloneHtml = `<a class="fpath code-fpath" href="${fpathHref(cleanP)}" data-path="${ep}" title="打开 ${ep}"><code class="code-link">${c}</code></a>`;
          } else if (isPureHttpUrl(raw)) {
            const eu = esc(raw);
            standaloneHtml = `<a class="url code-url" href="${eu}" target="_blank" rel="noopener noreferrer" title="${eu}"><code class="code-link">${c}</code></a>`;
          }
          return `\u0002${codes.push({ c, plainHtml, standaloneHtml }) - 1}\u0002`;
        })
        // 2. Parse images & Markdown links before bold so `__` inside URLs stays intact.
        .replace(/\[image:((?:~[\\/]|\/|[A-Za-z]:[\\/])[^\]\r\n\u0001\u0002]+\.(?:png|jpe?g|gif|webp|svg|bmp))\]/gi, (_, p) => {
          const raw = cleanDecodedPath(p);
          return hold(`<span class="thumbs">${thumbBtn(raw)}</span>`);
        })
        .replace(/!\[([^\]\n]*)\]\((https?:\/\/[^)\s"\u0001\u0002]+)\)/g, (_, alt, u) => hold(`<span class="thumbs"><button type="button" class="thumb" data-img="${u}" aria-label="点击查看原图"><img src="${u}" alt="${resolveImgAlt(alt)}" draggable="false"></button></span>`))
        .replace(/!\[([^\]\n]*)\]\(&lt;(?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^&#\r\n\u0001\u0002]*?(?:&amp;[^&#\r\n\u0001\u0002]*?)*\.(?:png|jpe?g|gif|webp|svg|bmp))(?:#[^&\r\n\u0001\u0002]*)?&gt;\)/gi, (_, alt, p) => {
          const raw = cleanDecodedPath(p);
          return hold(`<span class="thumbs">${thumbBtn(raw)}</span>`);
        })
        .replace(/!\[([^\]\n]*)\]\((?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^)\s"#\u0001\u0002]+\.(?:png|jpe?g|gif|webp|svg|bmp))(?:#[^)\s"\u0001\u0002]*)?\)/gi, (_, alt, p) => {
          const raw = cleanDecodedPath(p);
          return hold(`<span class="thumbs">${thumbBtn(raw)}</span>`);
        })
        .replace(/\[([^\]\n]+)\]\((https?:\/\/[^)\s"\u0001\u0002]+)\)/g, (_, l, u) => hold(`<a href="${u}" target="_blank" rel="noopener noreferrer">${resolveLinkLabel(l)}</a>`))
        // [MergeStatus.tsx](file:///…/MergeStatus.tsx#L67-L84) or [图](<C:/path with spaces/a.vsdx>):
        .replace(/\[([^\]\n]+)\]\(&lt;(?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^&#\r\n\u0001\u0002]*?(?:&amp;[^&#\r\n\u0001\u0002]*?)*)(?:#[^&\r\n\u0001\u0002]*)?&gt;\)/g, (_, label, p) => {
          p = cleanDecodedPath(p).replace(/:\d+(?:[-:]\d+)?$/, "");
          return hold(`<a class="fpath" href="${fpathHref(p)}" data-path="${esc(p)}" title="${esc(p)}">${resolveLinkLabel(label)}</a>`);
        })
        .replace(/\[([^\]\n]+)\]\((?:file:\/\/\/?)?((?:\/|~[\\/]|[A-Za-z]:[\\/])[^)\s"#\u0001\u0002]+)(?:#[^)\s"\u0001\u0002]*)?\)/g, (_, label, p) => {
          p = cleanDecodedPath(p).replace(/:\d+(?:[-:]\d+)?$/, "");
          return hold(`<a class="fpath" href="${fpathHref(p)}" data-path="${esc(p)}" title="${esc(p)}">${resolveLinkLabel(label)}</a>`);
        });
      // 3. Apply bold after links so **...** wraps held links/code cleanly.
      out = formatBold(out)
        // 4. Bare file paths & bare URLs.
        .replace(FILE_RE, (_, pre, p) => pre + hold(`<a class="fpath" href="${fpathHref(unesc(p))}" data-path="${p}" title="打开这个文件">${p}</a>`))
        .replace(URL_RE, (rawU) => {
          const [u, tail] = trimBalancedURL(rawU);
          if (!u) return rawU;
          return `<a class="url" href="${u}" target="_blank" rel="noopener noreferrer" title="${u}">${urlLabel(u)}</a>${tail}`;
        });
      // 5. Bounded multi-pass restoration guarantees zero leaked placeholders.
      for (let pass = 0; pass < 4 && /[\u0001\u0002]\d+[\u0001\u0002]/.test(out); pass++) {
        out = out
          .replace(/\u0001(\d+)\u0001/g, (_, i) => spans[+i] ?? "")
          .replace(/\u0002(\d+)\u0002/g, (_, i) => codes[+i]?.standaloneHtml ?? "");
      }
      return out;
    };

    const source = String(src || "").replace(/\r\n?/g, "\n").replace(/[\u0000-\u0004]/g, "");
    let text = extractCodeBlocks(source, streaming, (lang, raw) => {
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
      const totalLines = raw.split("\n").length;
      const collapsible = totalLines > CODE_FOLD_THRESHOLD;
      let codeBody = rendered;
      let foldBtn = "";
      if (collapsible) {
        const { head, tail } = splitHighlightedLines(rendered, CODE_FOLD_HEAD);
        if (tail) {
          const remain = totalLines - CODE_FOLD_HEAD;
          codeBody = `<span class="code-head-part">${head}</span><span class="code-tail" hidden>${tail}</span>`;
          foldBtn = `<button type="button" class="code-fold-btn" data-code-fold aria-expanded="false">${ICON_CODE_CHEV}<span data-fold-label>展开剩余 ${remain} 行</span></button>`;
        }
      }
      const isFoldable = !!foldBtn;
      blocks.push(`<div class="codeblock${isFoldable ? " is-collapsed" : ""}"${isFoldable ? ` data-foldable="1" data-total-lines="${totalLines}" data-head-lines="${CODE_FOLD_HEAD}"` : ""}><div class="code-bar"><span class="code-lang">${esc(label)}</span><button type="button" class="code-copy" data-copy-code>${ICON_COPY}<span>复制</span></button></div><div class="code-body"><pre><code${detected ? ` data-lang="${esc(detected.id)}"` : ""}>${codeBody}</code></pre></div>${foldBtn}</div>`);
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
      const MAX_LIST_DEPTH = 4;
      let list = null, para = [];
      const measureLineIndent = (ln) => measureMdIndent((ln.match(/^[ \t]*/) || [""])[0]);
      const matchTaskItem = (ln) => ln.match(/^([ \t]*)[-*+•]\s+\[([ xX])\]\s+(.*)$/);
      const matchListItem = (ln) => {
        const um = ln.match(/^([ \t]*)([-*•])([ \t]+)(.*)$/);
        if (um) {
          const indent = measureMdIndent(um[1]);
          const ci = listItemContentIndent(ln);
          return { tag: "ul", indent, contentIndent: ci > indent ? ci : indent + 2, start: 1, text: um[4] };
        }
        const om = ln.match(/^([ \t]*)(\d+)[.)]([ \t]+)(.*)$/);
        if (om) {
          const indent = measureMdIndent(om[1]);
          const ci = listItemContentIndent(ln);
          return { tag: "ol", indent, contentIndent: ci > indent ? ci : indent + 3, start: parseInt(om[2], 10) || 1, text: om[4] };
        }
        return null;
      };
      const nextNonBlankIndex = (fromIdx) => {
        for (let k = fromIdx; k < lines.length; k++) {
          if (lines[k].trim()) return k;
        }
        return -1;
      };
      const renderTaskList = (items) =>
        `<ul class="md-task-list">${items.map((it) => `<li class="md-task-item${it.done ? " is-done" : ""}"${it.depth ? ` data-depth="${it.depth}"` : ""}><span class="md-task-box" role="img" aria-label="${it.done ? "已完成" : "未完成"}">${it.done ? ICON_TASK_BOX_DONE : ICON_TASK_BOX_TODO}</span><span class="md-task-text">${inline(it.text)}</span></li>`).join("")}</ul>`;
      const renderListFrame = (frame) => {
        const startAttr = frame.tag === "ol" && frame.start > 1 ? ` start="${frame.start}"` : "";
        const body = frame.items.map((it) => {
          const blocksArr = it.blocks || [];
          const hasParaAfterLead = blocksArr.length > 1 && blocksArr[0].type === "inline" && blocksArr[1].type === "para";
          let inner = "";
          for (let bi = 0; bi < blocksArr.length; bi++) {
            const b = blocksArr[bi];
            if (b.type === "inline") {
              const html = b.lines.map(inline).join("<br>");
              inner += hasParaAfterLead ? `<p>${html}</p>` : html;
            } else if (b.type === "para") {
              inner += `<p>${b.lines.map(inline).join("<br>")}</p>`;
            } else if (b.type === "list") {
              inner += renderListFrame(b.frame);
            } else if (b.type === "task") {
              inner += renderTaskList(b.items);
            } else if (b.type === "raw" || b.type === "html") {
              inner += b.html;
            }
          }
          return `<li>${inner}</li>`;
        }).join("");
        return `<${frame.tag}${startAttr}>${body}</${frame.tag}>`;
      };
      const makeListItem = (text, contentIndent) => ({
        contentIndent,
        blocks: text.trim() ? [{ type: "inline", lines: [text] }] : [],
      });
      const makeListFrame = (tag, indent, start, firstText, contentIndent) => ({
        tag,
        indent,
        start,
        items: [makeListItem(firstText, contentIndent)],
      });
      const frameContThreshold = (frame) => {
        const active = frame.items[frame.items.length - 1];
        const ci = active ? active.contentIndent : frame.indent + 2;
        return Math.min(ci, frame.indent + 2);
      };
      const canLazyContinueItem = (it) => {
        if (!it || !it.blocks.length) return false;
        const last = it.blocks[it.blocks.length - 1];
        return last.type === "inline" || last.type === "para";
      };
      const findContOwner = (lineIndent, allowLazyOnTop) => {
        if (!list || list.kind !== "tree" || lineIndent < 2) return -1;
        const topIdx = list.stack.length - 1;
        const top = list.stack[topIdx];
        const topItem = top.items[top.items.length - 1];
        if (lineIndent >= frameContThreshold(top)) return topIdx;
        if (allowLazyOnTop && !list.pendingBlank && lineIndent > top.indent && canLazyContinueItem(topItem)) {
          return topIdx;
        }
        for (let idx = topIdx - 1; idx >= 0; idx--) {
          const f = list.stack[idx];
          if (lineIndent >= frameContThreshold(f)) return idx;
        }
        return -1;
      };
      const flushPara = () => { if (para.length) { out.push(`<p>${para.map(inline).join("<br>")}</p>`); para = []; } };
      const flushList = () => {
        if (!list) return;
        if (list.kind === "task") out.push(renderTaskList(list.items));
        else out.push(renderListFrame(list.root));
        list = null;
      };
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
        if ((m = matchTaskItem(line))) {
          flushPara();
          const indent = measureMdIndent(m[1]);
          const done = m[2] !== " ";
          const itemText = m[3];
          if (list && list.kind === "tree") {
            while (list.stack.length > 1 && indent < list.stack[list.stack.length - 2].indent + 2) {
              list.stack.pop();
            }
            const top = list.stack[list.stack.length - 1];
            if (indent >= top.indent + 2 && top.items.length > 0) {
              const parentItem = top.items[top.items.length - 1];
              const lastBlock = parentItem.blocks[parentItem.blocks.length - 1];
              if (lastBlock && lastBlock.type === "task") {
                const relIndent = Math.max(0, indent - lastBlock.baseIndent);
                if (!lastBlock.indentUnit && relIndent > 0) lastBlock.indentUnit = relIndent >= 4 ? 4 : 2;
                const relDepth = Math.min(2, Math.floor(relIndent / (lastBlock.indentUnit || 2)));
                lastBlock.items.push({ done, text: itemText, depth: relDepth });
              } else {
                parentItem.blocks.push({ type: "task", baseIndent: indent, indentUnit: 0, items: [{ done, text: itemText, depth: 0 }] });
              }
              list.pendingBlank = false;
              continue;
            }
          }
          if (!list || list.kind !== "task") { flushList(); list = { kind: "task", tag: "ul", items: [], start: 1, indentUnit: 0 }; }
          const indentLen = (m[1] || "").replace(/\t/g, "    ").length;
          if (!list.indentUnit && indentLen > 0) list.indentUnit = indentLen >= 4 ? 4 : 2;
          list.items.push({ done, text: itemText, depth: Math.min(2, Math.floor(indentLen / (list.indentUnit || 2))) });
          continue;
        }
        const listItem = matchListItem(line);
        if (listItem) {
          flushPara();
          if (!list || list.kind !== "tree") {
            flushList();
            const root = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            list = { kind: "tree", root, stack: [root], pendingBlank: false };
            continue;
          }
          list.pendingBlank = false;
          let top = list.stack[list.stack.length - 1];
          if (listItem.indent >= top.indent + 2 && top.items.length > 0 && list.stack.length - 1 < MAX_LIST_DEPTH) {
            const child = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            top.items[top.items.length - 1].blocks.push({ type: "list", frame: child });
            list.stack.push(child);
            continue;
          }
          while (list.stack.length > 1 && listItem.indent < list.stack[list.stack.length - 2].indent + 2) {
            list.stack.pop();
          }
          top = list.stack[list.stack.length - 1];
          if (top.tag === listItem.tag) {
            top.items.push(makeListItem(listItem.text, listItem.contentIndent));
          } else if (list.stack.length === 1) {
            // "2." after a few bullets carries on the numbering, as the agent wrote it.
            flushList();
            const root = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            list = { kind: "tree", root, stack: [root], pendingBlank: false };
          } else {
            list.stack.pop();
            const parent = list.stack[list.stack.length - 1];
            const sibling = makeListFrame(listItem.tag, listItem.indent, listItem.start, listItem.text, listItem.contentIndent);
            parent.items[parent.items.length - 1].blocks.push({ type: "list", frame: sibling });
            list.stack.push(sibling);
          }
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
        if (!line.trim()) {
          flushPara();
          if (list && list.kind === "tree") {
            const nextIdx = nextNonBlankIndex(li + 1);
            if (nextIdx >= 0) {
              const nextLn = lines[nextIdx];
              const nextItem = matchListItem(nextLn);
              if (nextItem && (nextItem.indent >= list.stack[0].indent + 2 || (nextItem.indent === list.root.indent && nextItem.tag === list.root.tag))) {
                list.pendingBlank = true;
                continue;
              }
              const nextTask = matchTaskItem(nextLn);
              if (nextTask && measureMdIndent(nextTask[1]) >= list.stack[0].indent + 2) {
                list.pendingBlank = true;
                continue;
              }
              const nextIndent = measureLineIndent(nextLn);
              if (nextIndent >= 2 && !/^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(nextLn) && findContOwner(nextIndent, false) >= 0) {
                list.pendingBlank = true;
                continue;
              }
            }
          }
          flushList();
          continue;
        }
        if (list && list.kind === "tree" && !para.length) {
          const lineIndent = measureLineIndent(line);
          const ownerIdx = findContOwner(lineIndent, true);
          if (ownerIdx >= 0) {
            while (list.stack.length - 1 > ownerIdx) list.stack.pop();
            const ownerItem = list.stack[ownerIdx].items[list.stack[ownerIdx].items.length - 1];
            const contText = line.trim();
            const lastBlock = ownerItem.blocks[ownerItem.blocks.length - 1];
            if (!list.pendingBlank && lastBlock && (lastBlock.type === "inline" || lastBlock.type === "para")) {
              lastBlock.lines.push(contText);
            } else if (!ownerItem.blocks.length && !list.pendingBlank) {
              ownerItem.blocks.push({ type: "inline", lines: [contText] });
            } else {
              ownerItem.blocks.push({ type: "para", lines: [contText] });
            }
            list.pendingBlank = false;
            continue;
          }
        }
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


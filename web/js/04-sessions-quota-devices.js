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
      if (isExtActive()) renderExtHead();
    } else {
      hist = rows;
      histHash = nextHash;
      if (view === "collie") scheduleSuperRender();
      if (isExtActive() && extCur?.startsWith("h:")) renderHistHead(extCur.slice(2));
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
    const canResume = !!(h && on && h.session && h.kind === "codex");
    $("#x-composer").hidden = !h;
    $("#x-input").disabled = !canResume;
    $("#x-input").placeholder = !h ? "会话已不存在" : !h.session || h.kind !== "codex" ? "只能查看历史记录" : !on ? `${machineName(h.machine)} 当前离线，上线后可直接发消息继续…` : "输入消息直接继续对话，自动继承上下文…";
    $("#x-hint").textContent = canResume && h.machine ? machineName(h.machine) : "";
    syncComposerBtn($("#x-composer"));
    renderExtChips(h?.kind, h?.machine, null, canResume && !h?.hub, "h:" + hid);
    syncSplitComposerUI?.();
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
    if (gen !== extStreamGen || !isExtActive() || extCur !== key) return;
    renderHistHead(hid);
    const h = hist.find((x) => x.id === hid);
    if (!h) { el.innerHTML = ""; return; }
    const active = historyExternal(h);
    if (active?.can_send) {
      const nextHref = "#/x/" + encodeURIComponent(active.id);
      if (isSplitOpen()) { openSplit({ kind: "ext", id: active.id, href: nextHref }); return; }
      replaceHash(nextHref); route(); return;
    }
    try {
      const q = new URLSearchParams({ kind: h.kind, session: h.session, cwd: h.cwd });
      if (h.machine) q.set("machine", h.machine);
      const r = await api("/api/transcript?" + q);
      if (gen === extStreamGen && isExtActive() && extCur === key) {
        resetEarlier(el, (c) => `/api/transcript?${q}&before=${c}`, key);
        el._msgs = r.messages || []; el._liveEarlier = r.earlier || 0;
        keepThread(key, el._msgs);
        el._redraw = () => { if (gen === extStreamGen && isExtActive() && extCur === key) drawThread(threadMsgs(el), el, "这个会话没有消息。"); };
        el._redraw();
      }
    } catch (err) {
      if (gen === extStreamGen && isExtActive() && extCur === key) el.innerHTML = `<div class="thread-empty">${esc(err.message)}</div>`;
    }
  }
  function historyExternal(h) {
    const key = canonSessKey(h.kind, h.machine, h.session);
    return key && ext.find((e) => canonSessKey(e.kind, e.machine, e.session) === key);
  }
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
    if (!h?.session || h.kind !== "codex") throw new Error("暂不支持继续这个会话");
    if (!histOnline(h)) throw new Error(`${machineName(h.machine)} 当前不在线`);
    const { model, effort } = currentExtModelChoice();
    addPendingThreadMsg($("#x-thread"), text);
    try {
      await api("/api/codex/send", { body: {
        machine: h.machine || "", thread: h.session, text, model, effort,
      } });
      await loadExternal().catch(() => {});
      const matched = historyExternal(h);
      if (matched) {
        await api(`/api/history/${encodeURIComponent(h.id)}/delete`, { body: {} }).catch(() => {});
        cancelList("hist");
        hist = hist.filter((x) => x.id !== h.id);
        histHash = "";
        renderHist();
        const nextHref = "#/x/" + encodeURIComponent(matched.id);
        if (isSplitOpen()) openSplit({ kind: "ext", id: matched.id, href: nextHref });
        else location.hash = nextHref;
      } else {
        setTimeout(() => openHist(hid), 1200);
      }
      return;
    } catch (err) {
      removePendingThreadMsg($("#x-thread"), text);
      throw err;
    }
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
      const href = wxid ? "#/x/" + encodeURIComponent(wxid)
        : w.pane_id ? "#/p/" + encodeURIComponent(w.pane_id) : "#/collie";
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
                  : "<li class=\"empty-hint\">该项目暂无会话</li>"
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
                <button type="button" class="proj-act proj-repo-btn" data-proj-repo="${esc(p.id)}" title="仓库（分支与 PR/Issue）" aria-label="打开 ${esc(p.name)} 仓库">${GH_ICO}</button>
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
    extSoonT = setTimeout(() => { extSoonT = null; if (isExtActive()) loadExternal(); }, 1500);
  }
  function extWorking(gone) {
    const box = $("#x-working");
    const e = !gone && !extCur?.startsWith("h:") && ext.find((x) => x.id === extCur);
    const st = e && e.live ? e.status : "";
    const text = { working: "正在生成回复…", blocked: "正在等待确认…" }[st];
    if (!text) {
      box.hidden = true;
      box._planKey = "";
      return;
    }
    const was = nearBottom($("#x-thread"));
    const hasPlan = Array.isArray(e.plan) && e.plan.length > 0;
    if (hasPlan) {
      const summary = (e.tail || "").trim() || text;
      const planKey = JSON.stringify([st, e.plan, summary, e.started_at || 0]);
      box.className = "working-row has-plan " + st;
      if (box._planKey !== planKey) {
        box._planKey = planKey;
        box.innerHTML = renderLivePlanCard(e.plan, summary, e.started_at);
      }
      box.hidden = false;
      syncLivePlanElapsed(box);
      stick($("#x-thread"), was);
      return;
    }
    box._planKey = "";
    box.className = "working-row " + st;
    box.innerHTML = `<span class="dot ${st}"></span><span class="working-row-text" title="${esc(text)}">${esc(text)}</span>`;
    box.hidden = false;
    stick($("#x-thread"), was);
  }
  function renderExtHead(gone, opts = {}) {
    extWorking(gone);
    if (extCur?.startsWith("h:")) return renderHistHead(extCur.slice(2));
    const e = ext.find((x) => x.id === extCur);
    if (!e) {
      const w = (sup.workers || []).find((x) => workerExtId(x) === extCur);
      if (w) {
        $("#x-name").textContent = w.name || "已结束的会话";
        $("#x-kind").textContent = KIND_LABEL[w.kind] || w.kind || "";
        const xTag = $("#x-tag");
        xTag.className = "head-collie-wrap";
        xTag.hidden = false;
        xTag.innerHTML = collieMarkHTML();
        $("#x-cwd").textContent = (w.machine ? machineName(w.machine) + " · " : "") + tilde(w.cwd || "");
        $("#x-status").textContent = w.ended || w.stopped || gone ? "已结束" : (STATUS_LABEL[workerStatus(w)] || "正在读取会话…");
        $("#x-status").className = "status " + (w.ended || w.stopped || gone ? "ended" : (workerStatus(w) || "unknown"));
      } else {
        $("#x-status").textContent = gone ? "会话已结束" : "正在读取会话…";
        $("#x-status").className = "status " + (gone ? "ended" : "unknown");
        $("#x-tag").hidden = true;
      }
      $("#x-input").disabled = true;
      if ($("#x-chips")) $("#x-chips").hidden = true;
      syncComposerBtn($("#x-composer"));
      syncSplitComposerUI?.();
      if (!gone && !(w && (w.ended || w.stopped))) extSoon();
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
    const canChat = !!(on && !busyElsewhere && e.can_send);
    $("#x-composer").hidden = false;
    $("#x-input").disabled = !canChat;
    $("#x-input").placeholder = !on ? `${machineName(e.machine)} 当前离线，上线后可直接继续对话…`
      : busyElsewhere ? (e.status === "blocked" ? `正在 ${e.app || "原窗口"} 等待确认（当前回合仍由桌面端持有，可在桌面端直接回复，或等当前回合停下后在此回复）…` : `正在 ${e.app || "原窗口"} 中执行，当前步骤完成后即可直接发消息…`)
      : extWorkingNow ? (e.kind === "codex" ? "任务执行中，可直接输入补充指令插话（实时注入当前回合）…" : "任务执行中，可直接输入补充消息（自动排队跟进）…")
      : !canChat ? e.read_only || "只能查看历史记录"
      : "输入消息继续对话…";
    $("#x-hint").textContent = canChat && e.machine ? machineName(e.machine) : "";
    syncComposerBtn($("#x-composer"));
    renderExtChips(e.kind, e.machine, e.run, canChat && !e.hub, "x:" + e.id);
    syncSplitComposerUI?.();
    if (!opts?.skipRedraw && $("#x-thread")?._redraw) $("#x-thread")._redraw();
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
    if (!e.can_send) throw new Error(e.read_only || "只能查看历史记录");
    addPendingThreadMsg($("#x-thread"), text);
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
      removePendingThreadMsg($("#x-thread"), text);
      throw err;
    }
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
  let extStreamLastAt = 0;
  let extStreamRecoverAt = 0;
  let extStreamWatchdog = 0;
  let extStreamReconnect = null;
  let extHeadDirty = false;
  let extSideDirty = false;
  function closeExt() {
    extStreamGen++;
    if (extStreamWatchdog) { clearInterval(extStreamWatchdog); extStreamWatchdog = 0; }
    extStreamReconnect = null;
    extStreamLastAt = 0;
    extHeadDirty = false;
    extSideDirty = false;
    extStream?.close();
    extStream = null;
    const el = $("#x-thread");
    cancelScheduledThreadDraw(el);
    cancelScheduledThreadScroll(el);
  }
  function recoverExtStream(reason, { force = false } = {}) {
    if (!extCur || extCur.startsWith("h:") || !isExtActive() || isLoginVisible() || typeof extStreamReconnect !== "function") return false;
    const now = Date.now();
    const quietMs = extStreamLastAt > 0 ? (now - extStreamLastAt) : 0;
    const notOpen = !extStream || extStream.readyState !== esOpenState();
    if (!force && !notOpen && quietMs < SSE_FOCUS_STALE_MS) return false;
    if (!force && now - extStreamRecoverAt < SSE_RECOVER_THROTTLE_MS) return false;
    if (now - extStreamRecoverAt < SSE_BURST_COALESCE_MS) return false;
    extStreamRecoverAt = now;
    extStreamReconnect();
    return true;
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
    if (gen !== extStreamGen || !isExtActive() || extCur !== id) return;
    renderExtHead();
    // The stream drops when the hub restarts or the computer reconnects:
    // try again in a moment, keeping what is on screen (never resetting to SKELETON).
    let tries = 0;
    const show = (msgs) => { keepThread(key, msgs); if (gen === extStreamGen && isExtActive() && extCur === id) { drawThread(msgs, el, "这个会话还没有消息。"); extWorking(); } };
    const flushExtFrame = () => {
      if (gen !== extStreamGen || !isExtActive() || extCur !== id) return;
      if (extSideDirty) { extSideDirty = false; renderExt(); }
      if (extHeadDirty) { extHeadDirty = false; renderExtHead(false, { skipRedraw: true }); }
      show(threadMsgs(el));
    };
    el._redraw = () => { if (gen === extStreamGen && isExtActive() && extCur === id) show(threadMsgs(el)); };
    const connect = () => {
      if (gen !== extStreamGen || !isExtActive() || extCur !== id) return;
      if (extStream) {
        const prev = extStream;
        extStream = null;
        try { prev.close(); } catch {}
      }
      const es = extStream = openES(`/api/external/${encodeURIComponent(id)}/chat`);
      extStreamLastAt = Date.now();
      const mine = () => gen === extStreamGen && es === extStream && isExtActive() && extCur === id;
      const touchExt = () => {
        if (!mine()) return false;
        extStreamLastAt = Date.now();
        return true;
      };
      es.onopen = () => {
        if (!touchExt()) return;
        tries = 0;
      };
      es.addEventListener("ping", () => { touchExt(); });
      es.addEventListener("reset", (ev) => {
        if (!touchExt()) return;
        if (ev.data && JSON.parse(ev.data)?.truncated && !es._gapShown) {
          es._gapShown = true;
          toast("部分消息缺失，请重新加载会话。", "attn");
        }
        el._pendingReset = true;
        el._streaming = null;
      });
      es.addEventListener("meta", (ev) => {
        if (!touchExt()) return;
        tries = 0; extSoonN = 0;
        if (!ext.some((e) => e.id === id)) loadExternal();
        if (!JSON.parse(ev.data).structured && !el.querySelector(".msg")) {
          el.innerHTML = `<div class="thread-empty">还没有找到这个会话的记录。</div>`;
        }
      });
      es.addEventListener("patch", (ev) => {
        if (!touchExt()) return;
        const msgs = applyPatch(el, JSON.parse(ev.data));
        keepThread(key, msgs);
        scheduleThreadDraw(el, flushExtFrame);
      });
      es.addEventListener("streaming", (ev) => {
        if (!touchExt()) return;
        const d = JSON.parse(ev.data);
        el._streaming = d && d.text ? { text: d.text, phase: d.phase || "" } : null;
        scheduleThreadDraw(el, flushExtFrame);
      });
      es.addEventListener("status", (ev) => {
        if (!touchExt()) return;
        const st = JSON.parse(ev.data);
        if (!st.live || st.status !== "working") el._streaming = null;
        const cur = ext.find((x) => x.id === id);
        if (cur) {
          cancelList("ext");
          cur.live = !!st.live;
          cur.status = st.status || "";
          if (typeof st.can_send === "boolean") cur.can_send = st.can_send;
          if (st.live && (st.status === "working" || st.status === "blocked") && Array.isArray(st.plan) && st.plan.length) {
            cur.plan = st.plan;
            cur.started_at = st.started_at || cur.started_at || 0;
            cur.tail = st.tail || "";
          } else {
            cur.plan = null;
            cur.started_at = 0;
            cur.tail = "";
          }
          if (document.hidden) {
            extSideDirty = true;
            extHeadDirty = true;
          } else {
            renderExt();
            renderExtHead(false, { skipRedraw: true });
          }
          scheduleThreadDraw(el, flushExtFrame);
        }
      });
      es.addEventListener("messages", (ev) => {
        if (!touchExt()) return;
        el._pendingReset = false;
        el._msgs = null;
        el._older = null;
        show(JSON.parse(ev.data));
      }); // an older computer
      es.addEventListener("gone", () => { if (!touchExt()) return; closeExt(); renderExtHead(true); });
      es.onerror = () => {
        if (es.readyState !== EventSource.CLOSED || !mine()) return;
        if (document.hidden) return;
        const curE = ext.find((x) => x.id === id);
        if (curE && !extOnline(curE)) {
          if (!el.querySelector(".msg")) {
            el.innerHTML = `<div class="thread-empty">${esc(machineName(curE.machine))} 当前离线，电脑重新连接后即可加载对话内容并继续发消息。</div>`;
          }
          setTimeout(() => { if (extStream === es && mine() && !document.hidden) connect(); }, 5000);
          return;
        }
        if (++tries > 20) { renderExtHead(true); return; }
        if (!el.querySelector(".msg")) el.innerHTML = `<div class="thread-empty">连不上那台电脑，正在重试…</div>`;
        setTimeout(() => { if (extStream === es && mine() && !document.hidden) connect(); }, Math.min(1000 * tries, 5000));
      };
    };
    extStreamReconnect = () => {
      if (gen === extStreamGen && isExtActive() && extCur === id) connect();
    };
    extStreamWatchdog = setInterval(() => {
      if (document.hidden || gen !== extStreamGen || !isExtActive() || extCur !== id || isLoginVisible()) return;
      const dead = !extStream || extStream.readyState === esClosedState();
      const zombie = extStreamLastAt > 0 && (Date.now() - extStreamLastAt) > SSE_ZOMBIE_MS;
      if (dead || zombie) recoverExtStream("watchdog", { force: true });
    }, 15000);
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
      if (rp && !rp.hidden) toggleRouterPop?.(false);
      toggleCrewPop?.(false, { restore: false });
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
        onOpen: () => {
          if (typeof toggleNotebookPop === "function") toggleNotebookPop(false);
          toggleCrewPop?.(false, { restore: false });
          const rp = $("#router-pop");
          if (rp && !rp.hidden && typeof toggleRouterPop === "function") toggleRouterPop(false);
        },
      })
    : { loadQuotas: async () => {}, toggleQuotaPop: () => {}, syncTarget: () => {} };
  const loadQuotas = (fresh = false) => quotaUI.loadQuotas(fresh);
  const toggleQuotaPop = (open) => quotaUI.toggleQuotaPop(open);

  function prefsHTML() {
    const seg = (key, cur, opts) => `<div class="seg" data-pref="${key}">${opts.map(([v, label]) =>
      `<button type="button" data-v="${v}" class="${v === cur ? "on" : ""}">${label}</button>`).join("")}</div>`;
    const sw = (key, on) => `<button type="button" class="switch" role="switch" aria-checked="${on}" data-pref="${key}"></button>`;
    const row = (title, sub, ctl, cls = "") => `<div class="pref${cls ? " " + cls : ""}"><div class="pl"><span class="pref-title">${title}</span>${sub ? `<small>${sub}</small>` : ""}</div>${ctl}</div>`;
    const perm = localHost?.notify ? "已接入 Windows 桌面原生通知"
      : hasAndroidNotify() ? "已接入 Android 原生通知"
      : !window.Notification ? "浏览器不支持通知"
      : Notification.permission === "denied" ? "浏览器已拒绝，请在站点设置开启"
      : Notification.permission === "default" ? "开启时请求浏览器通知权限"
      : "窗口在后台时提醒新回复、待确认、完成和失败";
    const notifyEnabled = prefs.notify() && (localHost?.notify || hasAndroidNotify() || window.Notification?.permission === "granted");
    const mac = /Mac|iPhone|iPad/.test(navigator.platform);
    const ico = '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg>';
    return `<div class="settings prefs">
      <section class="card set-sec prefs-card">
        <header class="set-card-head">
          <span class="set-h-ico">${ico}</span>
          <h4>本机界面与通知</h4>
          <span class="set-instant-badge">仅存本机 · 即时生效</span>
        </header>
        <div class="pref-group">
          <div class="pref-group-hd">外观与排版</div>
          <div class="pref-list">
            ${row("外观主题", "跟随系统时自动同步深浅色", seg("theme", prefs.theme(), [["system", '<span class="theme-swatch system"></span>跟随系统'], ["light", '<span class="theme-swatch light"></span>浅色'], ["dark", '<span class="theme-swatch dark"></span>深色']]))}
            ${row("对话文字字号", "调整正文与输入框字号", seg("text", prefs.text(), [["small", "紧凑"], ["normal", "标准"], ["large", "大字号"]]))}
            ${row("手机端缩放", "单屏显示更多对话内容", seg("mobileScale", prefs.mobileScale(), [["100", "100%"], ["90", "90%"], ["82", "82%"], ["75", "75%"]]))}
          </div>
        </div>
        <div class="pref-group">
          <div class="pref-group-hd">会话交互</div>
          <div class="pref-list">
            ${row("发送快捷键", "Shift + Enter 始终换行", seg("sendKey", prefs.sendKey(), [["enter", "Enter"], ["mod", mac ? "⌘ Enter" : "Ctrl Enter"]]))}
            ${row("折叠连续工具步骤", "超过 3 步自动收拢", sw("fold", prefs.fold()), "is-switch")}
          </div>
        </div>
        <div class="pref-group">
          <div class="pref-group-hd">桌面通知</div>
          <div class="pref-list">
            ${row("浏览器/桌面通知提醒", esc(perm), sw("notify", notifyEnabled), "is-switch")}
          </div>
        </div>
      </section>
    </div>`;
  }

  // ───────────────────────────── devices
  let devTimer;
  let devReqSeq = 0;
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
  const cliUpgradingKeys = new Set();
  registerAutoReloadBlocker(() => (cliUpgradingKeys.size || cliUpdateApplyingAll) ? "cli-upgrade-busy" : "");

  function applyUpdateIndicators(r, cli) {
    if (r !== undefined) collieUpdateIndicatorState = r;
    if (cli !== undefined) cliUpdateState = cli;
    const cur = collieUpdateIndicatorState;
    const cliCur = cliUpdateState;
    const pol = cur?.policy || "notify";
    const n = $("#update-note");
    const navDev = $("#nav-devices");
    const pill = $("#top-update-pill");
    const pillVer = $("#top-update-ver");
    const hasOutdated = Boolean(cur?.outdated?.length);
    const hasHubUpdate = Boolean(cur?.has_update && cur?.latest);
    const pendingIdle = Boolean(pol === "auto_idle" && cur?.pending_idle_restart);
    const collieActive = pol !== "off" && (hasOutdated || pendingIdle);
    const cliOutdated = Array.isArray(cliCur?.outdated) ? cliCur.outdated : [];

    if (n) {
      const showNote = collieActive || cliOutdated.length > 0;
      n.hidden = !showNote;
      const parts = [];
      if (collieActive) {
        if (pendingIdle) {
          parts.push(`Collie ${cur.staged_tag || cur.latest || ""} 已校验暂存，等待空闲自动重启${cur.idle_block_reason ? "（" + cur.idle_block_reason + "）" : ""}`);
        } else {
          parts.push(`Collie ${cur.latest} 已发布，可以更新：${cur.outdated.join("、")}（看「设备」页或「设置 → 自动更新」）`);
        }
      }
      if (cliOutdated.length > 0) {
        const preview = cliOutdated.slice(0, 4).map((x) => `${x.machine_name || (x.machine ? x.machine : "Hub")} ${x.kind} ${x.current}→${x.latest}${x.source === "peer" ? "(peer)" : ""}`).join("、");
        parts.push(`智能体 CLI 有 ${cliOutdated.length} 项可更新：${preview}${cliOutdated.length > 4 ? " 等" : ""}`);
      }
      n.textContent = collieActive ? "有新版" : "CLI 更新";
      const mergedTitle = parts.join("；");
      n.title = mergedTitle;
      if (navDev) navDev.title = mergedTitle || "管理已连接的电脑与节点";
    }
    if (pill) {
      if (pol === "off" || !cur) {
        pill.hidden = true;
        pill.title = "";
      } else {
        const showPill = pendingIdle || (pol === "notify" && (hasHubUpdate || hasOutdated));
        pill.hidden = !showPill;
        if (pendingIdle) {
          if (pillVer) pillVer.textContent = "待空闲升级";
          pill.title = `Collie ${cur.staged_tag || cur.latest || ""} 已校验暂存，等待空闲自动重启`;
        } else if (showPill) {
          if (pillVer) pillVer.textContent = cur.latest ? `新版 ${cur.latest}` : "有新版";
          pill.title = `发现 Collie ${cur.latest || "新版本"}，点击前往设置一键更新`;
        } else {
          pill.title = "";
        }
      }
    }
  }
  $("#top-update-pill")?.addEventListener("click", () => {
    settingsTab = "collie";
    store.set("settingsTab", "collie");
    pendingSettingsFocus = "update";
  });
  async function checkUpdates() {
    const [verRes, cliRes] = await Promise.allSettled([
      api("/api/version"),
      api("/api/cli/updates"),
    ]);
    const nextVer = verRes.status === "fulfilled" ? verRes.value : undefined;
    const rawCli = cliRes.status === "fulfilled" ? cliRes.value : undefined;
    const nextCli = rawCli && Array.isArray(rawCli.machines) && Array.isArray(rawCli.outdated)
      ? (cliUpdateAutoSaving && cliUpdateState ? { ...rawCli, auto_upgrade: cliUpdateState.auto_upgrade } : rawCli)
      : undefined;
    if (nextVer !== undefined || nextCli !== undefined) {
      applyUpdateIndicators(nextVer, nextCli);
      if (nextCli !== undefined) renderCLIUpdatesSummary?.();
    }
  }
  async function checkCLIUpdatesNow() {
    if (cliUpdateChecking || cliUpdateApplyingAll) return;
    cliUpdateChecking = true;
    renderCLIUpdatesSummary?.();
    if (view === "devices") loadDevices();
    try {
      const res = await api("/api/cli/updates/check", { body: {} });
      if (res && Array.isArray(res.machines) && Array.isArray(res.outdated)) {
        cliUpdateState = res;
        applyUpdateIndicators(undefined, res);
        toast(res.outdated_count > 0 ? `CLI 检测完成，发现 ${res.outdated_count} 项可更新` : "CLI 检测完成，当前均为最新");
      }
    } catch (err) {
      toast(err?.message || "检查 CLI 更新失败", "attn");
    } finally {
      cliUpdateChecking = false;
      renderCLIUpdatesSummary?.();
      if (view === "devices") loadDevices();
    }
  }
  function summarizeCLIApplyAllResult(res) {
    const upgraded = Array.isArray(res?.upgraded) ? res.upgraded : [];
    const skipped = Array.isArray(res?.skipped) ? res.skipped : [];
    const failed = Array.isArray(res?.failed) ? res.failed : [];
    const fmt = (it) => {
      const name = it?.machine_name || it?.machine || "Hub";
      const label = AGENT_LABEL[it?.kind] || it?.kind || "";
      return `${name} ${label}`.trim();
    };
    const parts = [];
    if (upgraded.length) {
      const detail = upgraded.slice(0, 3).map((x) => `${fmt(x)}${x.to ? "→" + x.to : ""}`).join("、");
      parts.push(`已升级 ${upgraded.length} 项（${detail}${upgraded.length > 3 ? " 等" : ""}）`);
    }
    if (skipped.length) {
      const detail = skipped.slice(0, 3).map((x) => `${fmt(x)}${x.status === "skipped_busy" ? "(忙碌)" : "(手动)"}`).join("、");
      parts.push(`跳过 ${skipped.length} 项（${detail}${skipped.length > 3 ? " 等" : ""}）`);
    }
    if (failed.length) {
      const detail = failed.slice(0, 2).map((x) => `${fmt(x)}${x.error ? ":" + x.error : ""}`).join("、");
      parts.push(`失败 ${failed.length} 项（${detail}${failed.length > 2 ? " 等" : ""}）`);
    }
    return parts.join("；") || "当前没有可自动升级的 CLI";
  }
  async function applyAllCLIUpdatesNow() {
    if (cliUpdateApplyingAll || cliUpdateChecking) return;
    const items = getAutoUpgradableCLIItems(cliUpdateState);
    if (!items.length) {
      toast("当前没有可自动升级的 CLI");
      return;
    }
    const routerItems = items.filter((x) => x.is_router);
    const preview = items.slice(0, 6).map((x) => {
      const label = AGENT_LABEL[x.kind] || x.kind;
      const ver = x.version && x.latest ? ` (${x.version} → ${x.latest})` : "";
      return `- ${x.machine_name} · ${label}${ver}${x.is_router ? " [主脑]" : ""}`;
    }).join("\n");
    const moreLine = items.length > 6 ? `\n…等共 ${items.length} 项` : "";
    let confirmRouter = false;
    if (routerItems.length > 0) {
      const msg = `将按空闲门禁批量升级以下 ${items.length} 项 CLI：\n${preview}${moreLine}\n\n注意：包含当前 Collie 主脑正在使用的引擎，升级可能会短暂中断主脑会话。\n忙碌的引擎会自动跳过而不中断其余项。确定继续吗？`;
      if (!confirm(msg)) return;
      confirmRouter = true;
    } else {
      const msg = `将按空闲门禁批量升级以下 ${items.length} 项 CLI：\n${preview}${moreLine}\n\n忙碌的引擎会自动跳过而不中断其余项。确定继续吗？`;
      if (!confirm(msg)) return;
    }
    cliUpdateApplyingAll = true;
    renderCLIUpdatesSummary?.();
    if (view === "devices") loadDevices();
    try {
      let res;
      try {
        res = await api("/api/cli/updates/apply-all", { body: { confirm_router: confirmRouter } });
      } catch (err) {
        if (err?.status === 409 && err?.data?.needs_confirm_router && !confirmRouter) {
          const rList = Array.isArray(err.data.router_items) ? err.data.router_items : [];
          const rNames = rList.map((x) => `${x.machine_name || x.machine || "Hub"} ${AGENT_LABEL[x.kind] || x.kind}`).join("、");
          if (!confirm(`${err.message}${rNames ? `\n涉及：${rNames}` : ""}\n确定继续批量升级吗？`)) return;
          res = await api("/api/cli/updates/apply-all", { body: { confirm_router: true } });
        } else {
          throw err;
        }
      }
      if (res?.status && Array.isArray(res.status.machines)) {
        cliUpdateState = res.status;
        applyUpdateIndicators(undefined, res.status);
        renderCLIUpdatesSummary?.();
      }
      const failedCount = Array.isArray(res?.failed) ? res.failed.length : 0;
      toast(summarizeCLIApplyAllResult(res), failedCount > 0 ? "attn" : undefined);
    } catch (err) {
      toast(err?.message || "批量升级 CLI 失败", "attn");
    } finally {
      cliUpdateApplyingAll = false;
      renderCLIUpdatesSummary?.();
      if (view === "devices") loadDevices();
    }
  }
  checkUpdates();
  setInterval(checkUpdates, 30 * 60 * 1000);
  let pairOS = /Windows/i.test(navigator.userAgent) ? "win" : "unix";
  const AGY_CHECK_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12a9 9 0 0 1-15.4 6.4L3 16"/><path d="M3 21v-5h5"/><path d="M3 12a9 9 0 0 1 15.4-6.4L21 8"/><path d="M21 3v5h-5"/></svg>';
  // Which agents a computer has: nothing when not known (an older node).
  const agentsTag = (list, machineId = "", machineName = "", cliMach = null) => {
    const cliOk = cliMach && cliMach.status === "ok" && cliMach.items && typeof cliMach.items === "object";
    let kindsToShow = Array.isArray(list) ? [...list] : [];
    if (cliOk) {
      for (const k of ["codex", "agy", "claude"]) {
        if (cliMach.items[k]?.installed && !kindsToShow.includes(k)) kindsToShow.push(k);
      }
    }
    if (!Array.isArray(list) && kindsToShow.length === 0) return "";
    if (!kindsToShow.length) return `<span class="tag attn" title="未找到 codex 或 agy 命令，请安装后重连">未装 Agent</span>`;
    const chips = kindsToShow.map((k) => {
      const label = AGENT_LABEL[k] || k;
      const item = cliOk ? cliMach.items[k] : null;
      if (!item || !item.installed) {
        return `<span class="agent-chip">${GLYPHS[k] || ""}<span>${esc(label)}</span></span>`;
      }
      const hasUpd = Boolean(item.has_update && item.latest && item.version);
      const upgKey = `${machineId || ""}\x00${k}`;
      const busy = cliUpgradingKeys.has(upgKey);
      const srcNote = item.latest_source === "peer"
        ? `（来源：peer ${item.latest_peer || "同网节点"}）`
        : item.latest_source === "npm" ? "（来源：npm）" : "";
      const tipParts = [`${label}${item.version ? " " + item.version : ""}`];
      if (hasUpd) tipParts.push(`发现新版本 ${item.latest}${srcNote}`);
      if (!item.can_auto_upgrade && item.upgrade_reason) tipParts.push(item.upgrade_reason);
      const verHTML = hasUpd
        ? `<span class="cli-ver mono">${esc(item.version)} → ${esc(item.latest)}</span>`
        : item.version ? `<span class="cli-ver mono">${esc(item.version)}</span>` : "";
      const upgBtn = item.can_auto_upgrade && hasUpd
        ? `<button type="button" class="cli-act-btn primary" data-cli-upgrade="${esc(k)}" data-machine="${esc(machineId || "")}" data-machine-name="${esc(machineName || "")}" data-is-router="${item.is_router ? "1" : "0"}" data-from="${esc(item.version || "")}" data-to="${esc(item.latest || "")}" ${busy || cliUpdateApplyingAll ? "disabled" : ""} title="仅在空闲时手动升级">${busy ? "升级中…" : "升级"}</button>`
        : item.can_auto_upgrade && k === "agy"
          ? `<button type="button" class="cli-icon-btn${busy ? " is-busy" : ""}" data-cli-upgrade="agy" data-machine="${esc(machineId || "")}" data-machine-name="${esc(machineName || "")}" data-is-router="${item.is_router ? "1" : "0"}" data-from="${esc(item.version || "")}" data-to="" ${busy || cliUpdateApplyingAll ? "disabled" : ""} aria-label="检查 Antigravity 更新" title="Antigravity 无远端版本列表，点击空闲时手动执行 agy update 检查">${AGY_CHECK_ICO}</button>`
          : "";
      const copyBtn = hasUpd && item.recommended_cmd
        ? `<button type="button" class="cli-act-btn" data-copy="${esc(item.recommended_cmd)}" title="${esc((item.upgrade_reason ? item.upgrade_reason + " · " : "") + "复制升级命令：" + item.recommended_cmd)}">复制命令</button>`
        : "";
      return `<span class="agent-chip ${hasUpd ? "cli-outdated" : ""}" title="${esc(tipParts.join(" · "))}">${GLYPHS[k] || ""}<span>${esc(label)}</span>${verHTML}${upgBtn}${copyBtn}</span>`;
    }).join("");
    return `<span class="agent-chips" title="这台电脑已安装的 Agent">${chips}</span>`;
  };
  const verTag = (have, latest, cmd) => !have ? "" : isOld(have, latest)
    ? `<span class="tag attn" title="${esc("更新：" + cmd)}">${esc(have)} → ${esc(latest)}</span>` : `<span class="mono">${esc(have)}</span>`;
  const updateRow = (have, latest, cmd, note, id, name) => isOld(have, latest)
    ? `<div class="update-cmd"><p class="pair-hint">发现新版本 <b>${esc(latest)}</b> <button class="btn small primary" data-update="${esc(id)}" data-name="${esc(name)}">一键升级到 ${esc(latest)}</button></p><p class="pair-hint muted">若在线升级未响应，可在该电脑终端执行${note ? "（" + esc(note) + "）" : ""}：</p><div class="code"><span>${esc(cmd)}</span><button class="icon-btn" data-copy="${esc(cmd)}" title="复制"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div></div>` : "";

  async function loadDevices() {
    const seq = ++devReqSeq;
    const body = $("#devices-body");
    const fresh = (k) => pairing[k] && pairing[k].expires - Date.now() > 15000;
    let r, cliResp;
    try {
      [r, cliResp] = await Promise.all([
        api("/api/devices"),
        api("/api/cli/updates").catch(() => null),
        !fresh("browser") ? newCode("browser").catch(() => {}) : Promise.resolve(),
      ]);
    } catch (err) {
      if (seq === devReqSeq && view === "devices" && body && !body._devSig) {
        body.innerHTML = `<p class="panel-intro">${esc(err.message)}</p>`;
      }
      return;
    }
    if (seq !== devReqSeq || view !== "devices" || !body) return;
    if (cliResp && Array.isArray(cliResp.machines) && Array.isArray(cliResp.outdated)) {
      cliUpdateState = cliUpdateAutoSaving && cliUpdateState
        ? { ...cliResp, auto_upgrade: cliUpdateState.auto_upgrade }
        : cliResp;
      applyUpdateIndicators(undefined, cliUpdateState);
      renderCLIUpdatesSummary?.();
    }
    const cliByMachine = new Map();
    for (const cm of (cliUpdateState?.machines || [])) {
      cliByMachine.set(cm.id || "", cm);
    }
    const addrs = r.addresses || [];
    if (!addrs.includes(devAddr)) devAddr = addrs[0] || location.origin;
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
    const hasLocalAgents = Array.isArray(r.hub.agents) && r.hub.agents.length > 0;
    const hubRelay = !hasLocalAgents;
    const brainId = sup.router ? (sup.router.machine || "") : null;
    const autoUpgradable = getAutoUpgradableCLIItems(cliUpdateState);
    const showUpgradeAll = cliUpdateApplyingAll || autoUpgradable.length > 0;
    const autoOn = isCLIAutoUpgradeOn(cliUpdateState);
    const cliSig = JSON.stringify([
      cliUpdateChecking,
      cliUpdateApplyingAll,
      autoOn,
      cliUpdateAutoSaving,
      [...cliUpgradingKeys].sort(),
      (cliUpdateState?.machines || []).map((m) => [
        m.id || "", m.status || "", m.probed_at || 0,
        Object.entries(m.items || {}).sort((a, b) => a[0].localeCompare(b[0])).map(([k, v]) => [
          k, Boolean(v?.installed), v?.version || "", v?.latest || "", v?.latest_source || "",
          Boolean(v?.has_update), Boolean(v?.can_auto_upgrade), v?.recommended_cmd || "",
          v?.upgrade_reason || "", Boolean(v?.is_router),
        ]),
      ]),
    ]);
    const devSig = JSON.stringify([
      r,
      devAddr,
      pairOS,
      brainId,
      pb?.code || "",
      pm?.code || "",
      cliSig,
      hubs.map((h) => [h.key, h.name, h.url, Boolean(remote.get(h.key)?.online)]),
    ]);
    if (body._devSig === devSig) {
      const bLeft = $("#pair-browser-left", body);
      if (bLeft) bLeft.textContent = pb ? left(pb) + " 内有效" : "";
      const mLeft = $("#pair-machine-left", body);
      if (mLeft) mLeft.textContent = pm ? left(pm) : "";
      return;
    }
    const typed = [...document.querySelectorAll("#add-hub input")].map((i) => i.value);
    const activeCmd = pairOS === "win" ? installWinCmd : pairOS === "cli" ? nodeCmd : installCmd;
    const onlineNodes = machines.filter((d) => d.online).length + 1;
    const totalNodes = machines.length + 1;

    body._devSig = devSig;
    body.innerHTML = `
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
          <div class="card-h"><span class="card-h-main"><svg viewBox="0 0 24 24"><rect x="7" y="2" width="10" height="20" rx="2.5"/><path d="M11 18h2"/></svg><span>连接手机或平板</span></span><span class="card-h-sub" id="pair-browser-left">${pb ? left(pb) + " 内有效" : ""}</span></div>
          <div class="qr-wrap">${pb ? `<img class="qr" alt="配对二维码" src="/api/qr?text=${encodeURIComponent(phoneURL)}">` : ""}</div>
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
               <p class="pair-hint">一次性配对码在 <b id="pair-machine-left">${left(pm)}</b> 内有效，绑定后断线或重启均自动免密重连。</p>`
             : `<div class="pair-perks">
                  <div><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg><span>支持 macOS、Windows 与 Linux 全平台原生接入</span></div>
                  <div><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg><span>节点主动外连 Hub，无需开放入站端口或配置 SSH</span></div>
                  <div><svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg><span>系统级守护进程常驻，休眠唤醒或重启后自动重连</span></div>
                </div>
                <button class="btn primary block" id="new-node-code">生成一次性接入命令</button>`}
          <p class="pair-hint muted">只需目标电脑能访问 ${esc(devAddr)} 即可。</p>
        </div>
      </div>

      <div class="card"><div class="card-h dev-list-h"><span class="card-h-main">已接入的电脑与中枢</span><span class="card-h-acts"><span class="card-h-sub">共 ${totalNodes} 台设备</span>${showUpgradeAll ? `<button type="button" class="btn small primary" id="cli-updates-apply-all-btn" data-cli-apply-all ${cliUpdateApplyingAll || cliUpdateChecking ? "disabled" : ""}>${cliUpdateApplyingAll ? "升级中…" : `全部升级 (${autoUpgradable.length})`}</button>` : ""}<button type="button" class="cli-auto-toggle" id="dev-cli-auto-toggle" role="switch" aria-checked="${autoOn ? "true" : "false"}" data-cli-auto-toggle title="${esc(CLI_AUTO_UPGRADE_TIP)}" ${cliUpdateAutoSaving ? "disabled" : ""}><span class="cli-auto-label">自动升级</span><span class="cli-auto-track" aria-hidden="true"></span></button><button type="button" class="btn small ghost" id="cli-updates-check-btn" data-cli-check ${cliUpdateChecking || cliUpdateApplyingAll ? "disabled" : ""}>${cliUpdateChecking ? "检查中…" : "检查 CLI 更新"}</button></span></div><ul class="rows">
        <li class="row dev-row">
          <span class="dev-ico">${osGlyph(r.hub.os, hubRelay)}<span class="dot online"></span></span>
          <div>
            <div class="meta"><b>${esc(r.hub.name)}</b><span class="tag">${hubRelay ? "Hub 中枢" : "Hub 服务"}</span>${hubRelay ? `<span class="tag relay">云端中继</span>` : ""}${brainId === "" ? `<span class="tag brain">Collie 大脑</span>` : ""}<span class="tag online-pill">在线</span>${r.hub.os ? `<span>${esc(r.hub.os)}</span>` : ""}${verTag(r.hub.version, r.latest, hubCmd)}</div>
            <div class="dev-sub"><span class="dev-path">${esc(tilde(r.hub.home))}</span>${hubRelay ? `<span class="muted" style="font-size:12px">负责消息路由与跨端同步</span>` : agentsTag(r.hub.agents, "", r.hub.name, cliByMachine.get(""))}</div>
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
            <div class="dev-sub">${d.home ? `<span class="dev-path">${esc(tilde(d.home))}</span>` : ""}${d.online ? agentsTag(d.agents, d.id, d.name, cliByMachine.get(d.id)) : ""}</div>
            ${updateRow(d.version, r.latest, dCmd, "", d.id, d.name)}
            ${!d.online ? (pm ? `<div class="update-cmd"><p class="pair-hint muted">在「${esc(d.name)}」终端执行以下命令即可恢复上线并配置守护进程与开机自启（自动复用原设备，不重复创建）：</p><div class="code"><span>${esc(reconnectCmd)}</span><button class="icon-btn" data-copy="${esc(reconnectCmd)}" title="复制"><svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 0 1 2-2h10"/></svg></button></div></div>` : `<div class="update-cmd"><p class="pair-hint muted">这台电脑当前离线；若需恢复上线或修复后台守护进程：<button class="btn small" data-reconnect-dev="${esc(d.id)}" data-os-hint="${esc(d.os || "")}">生成重连命令</button></p></div>`) : ""}
          </div>
          <div class="dev-acts"><button class="btn ghost small" data-rename-dev="${esc(d.id)}" data-name="${esc(d.name)}">改名</button><button class="btn ghost small" data-del-dev="${esc(d.id)}" data-name="${esc(d.name)}">移除</button></div></li>`; }).join("")}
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
  registerAutoReloadBlocker(() => {
    if (view !== "devices") return "";
    const form = $("#add-hub");
    if (!form) return "";
    const linkVal = form.querySelector?.('input[name="link"]')?.value || "";
    const nameVal = form.querySelector?.('input[name="name"]')?.value || "";
    if (String(linkVal).trim() || String(nameVal).trim()) return "devices-add-hub-draft";
    return "";
  });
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
      else if (b.dataset.copy) { await copy(b.dataset.copy); toast("已复制"); }
      else if (b.dataset.cliCheck !== undefined) { await checkCLIUpdatesNow(); }
      else if (b.dataset.cliAutoToggle !== undefined) { await toggleCLIAutoUpgrade?.(!isCLIAutoUpgradeOn()); }
      else if (b.dataset.cliApplyAll !== undefined) { await applyAllCLIUpdatesNow(); }
      else if (b.dataset.cliUpgrade) {
        const kind = b.dataset.cliUpgrade;
        const machine = b.dataset.machine || "";
        const machineName = b.dataset.machineName || (machine || "Hub");
        const label = AGENT_LABEL[kind] || kind;
        const fromVer = b.dataset.from || "";
        const toVer = b.dataset.to || "";
        const isRouter = b.dataset.isRouter === "1";
        const key = `${machine}\x00${kind}`;
        if (cliUpgradingKeys.has(key)) return;
        let confirmRouter = false;
        const verPart = fromVer && toVer && fromVer !== toVer ? `（${fromVer} → ${toVer}）` : "";
        const isAgyCheck = kind === "agy" && !toVer;
        if (isRouter) {
          if (!confirm(`「${label}」正承载 ${machineName} 上的 Collie 主脑。\n${isAgyCheck ? "执行 agy update 检查" : `升级${verPart}`}可能会短暂中断当前主脑会话，确定在空闲状态下继续吗？`)) return;
          confirmRouter = true;
        } else if (isAgyCheck) {
          if (!confirm(`在空闲状态下对「${machineName}」执行 agy update 检查并升级 ${label}${fromVer ? `（当前 ${fromVer}）` : ""}？\n若该引擎当前有活跃任务，后端会自动拒绝。`)) {
            return;
          }
        } else if (!confirm(`在空闲状态下升级「${machineName}」上的 ${label}${verPart}？\n若该引擎当前有活跃任务，后端会自动拒绝。`)) {
          return;
        }
        cliUpgradingKeys.add(key);
        loadDevices();
        try {
          let res;
          try {
            res = await api("/api/cli/updates/apply", { body: { machine, kind, confirm_router: confirmRouter } });
          } catch (err) {
            if (err?.status === 409 && err?.data?.needs_confirm_router && !confirmRouter) {
              if (!confirm(err.message + `\n确定继续升级「${machineName}」上的 ${label}${verPart} 吗？`)) return;
              res = await api("/api/cli/updates/apply", { body: { machine, kind, confirm_router: true } });
            } else {
              throw err;
            }
          }
          if (res?.status && Array.isArray(res.status.machines)) {
            cliUpdateState = res.status;
            applyUpdateIndicators(undefined, res.status);
            renderCLIUpdatesSummary?.();
          }
          toast(res?.changed ? `已升级 ${label}：${res.from || "—"} → ${res.to || "—"}` : `${label} 升级完成（当前 ${res?.to || fromVer || "—"}）`);
        } catch (err) {
          toast(err?.message || "CLI 升级失败", "attn");
        } finally {
          cliUpgradingKeys.delete(key);
          loadDevices();
        }
      }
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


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
    syncComposerProjectUI?.();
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
  const PANEL_VIEWS = new Set(["eval", "memory", "timers", "hooks", "settings", "project"]);
  let projectViewId = "";
  let pendingSettingsFocus = "";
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
  // ───────────────────────────── desktop collapsible sidebar rail
  let sideCollapsed = store.get("sideCollapsed", false) === true;
  function syncSideCollapsedUI() {
    const root = document.documentElement;
    if (root?.dataset) {
      if (sideCollapsed) root.dataset.sideCollapsed = "1";
      else delete root.dataset.sideCollapsed;
    }
    const btn = $("#side-toggle-btn");
    if (btn) {
      const expanded = !sideCollapsed;
      btn.setAttribute("aria-expanded", String(expanded));
      const label = expanded ? "折叠侧边栏" : "展开侧边栏";
      btn.title = label;
      btn.setAttribute("aria-label", label);
    }
  }
  function setSideCollapsed(next) {
    const val = Boolean(next);
    const apply = () => {
      sideCollapsed = val;
      store.set("sideCollapsed", sideCollapsed);
      syncSideCollapsedUI();
    };
    if (view === "collie" && typeof preserveSuperScrollAround === "function") {
      preserveSuperScrollAround(apply);
    } else {
      apply();
    }
  }
  function toggleSideCollapsed() {
    setSideCollapsed(!sideCollapsed);
  }
  $("#side-toggle-btn")?.addEventListener("click", (e) => {
    e.preventDefault();
    toggleSideCollapsed();
  });
  syncSideCollapsedUI();

  // ───────────────────────────── sidebar collapsible projects group
  let projectsCollapsed = store.get("projectsCollapsed", false) === true;
  function syncProjectsCollapsedUI() {
    const grp = $("#project-group"), list = $("#project-list"), btn = $("#btn-toggle-projects");
    const collapsed = Boolean(projectsCollapsed);
    grp?.classList?.toggle("is-collapsed", collapsed);
    if (list) list.hidden = collapsed;
    if (btn) {
      btn.setAttribute("aria-expanded", String(!collapsed));
      const label = collapsed ? "展开项目列表" : "折叠项目列表";
      btn.title = label;
      btn.setAttribute("aria-label", label);
    }
  }
  function toggleProjectsCollapsed() {
    projectsCollapsed = !projectsCollapsed;
    store.set("projectsCollapsed", projectsCollapsed);
    syncProjectsCollapsedUI();
  }
  $("#btn-toggle-projects")?.addEventListener("click", (e) => {
    e.preventDefault();
    toggleProjectsCollapsed();
  });
  syncProjectsCollapsedUI();

  // ───────────────────────────── desktop widescreen split pane (>= 1200px)
  function parseSplitHref(href) {
    if (!href || typeof href !== "string") return null;
    if (href.startsWith("#/p/")) return { kind: "pane", id: decodeURIComponent(href.slice(4)), href };
    if (href.startsWith("#/x/")) return { kind: "ext", id: decodeURIComponent(href.slice(4)), href };
    if (href.startsWith("#/h/")) return { kind: "ext", id: "h:" + decodeURIComponent(href.slice(4)), href };
    return null;
  }
  function syncSplitCrewHighlight() {
    const activeHref = isSplitOpen() ? splitTarget.href : "";
    const crew = $("#crew");
    if (crew?.querySelectorAll) {
      for (const wrap of crew.querySelectorAll(".chip-wrap")) {
        const a = wrap.querySelector?.("a.chip");
        wrap.classList?.toggle("is-split-active", Boolean(activeHref && a?.getAttribute?.("href") === activeHref));
      }
    }
    const pop = $("#crew-pop");
    if (pop?.querySelectorAll) {
      for (const item of pop.querySelectorAll(".crew-pop-item")) {
        const a = item.querySelector?.("a.crew-pop-link");
        item.classList?.toggle("is-split-active", Boolean(activeHref && a?.getAttribute?.("href") === activeHref));
      }
    }
    const badge = $("#crew-badge-btn");
    if (badge) {
      const anyActive = Boolean(activeHref && (sup.workers || []).filter(workerActive).some((w) => workerHref(w.name) === activeHref));
      badge.classList?.toggle("is-split-active", anyActive);
    }
  }
  function syncSplitComposerUI() {
    const paneDocked = isSplitOpen() && splitTarget.kind === "pane";
    const dBar = $("#d-observer-bar"), dForm = $("#composer");
    if (!paneDocked) {
      if (dBar) dBar.hidden = true;
      if (dForm && view === "pane") dForm.hidden = false;
    } else {
      if (dBar) dBar.hidden = splitComposerExpanded;
      if (dForm) dForm.hidden = !splitComposerExpanded;
      const v = find(current);
      const running = Boolean((v && (v.status === "working" || v.status === "starting")) || lastLive?.status === "working");
      const stopBtn = dBar?.querySelector?.("[data-split-stop]");
      if (stopBtn) stopBtn.hidden = !running;
    }

    const extDocked = isSplitOpen() && splitTarget.kind === "ext";
    const xBar = $("#x-observer-bar"), xForm = $("#x-composer");
    if (!extDocked) {
      if (xBar) xBar.hidden = true;
    } else if (extCur?.startsWith("h:")) {
      const h = hist.find((x) => x.id === extCur.slice(2));
      const canResume = !!(h && histOnline(h) && h.session && h.kind === "codex");
      const stopBtn = xBar?.querySelector?.("[data-split-stop]");
      const toggleBtn = xBar?.querySelector?.("[data-split-unfold]");
      const soText = xBar?.querySelector?.(".so-text");
      if (stopBtn) stopBtn.hidden = true;
      if (toggleBtn) toggleBtn.hidden = false;
      if (soText) soText.textContent = "会话已结束 · 点此展开继续对话";
      if (!canResume) {
        if (xBar) xBar.hidden = true;
        if (xForm) xForm.hidden = true;
      } else {
        if (xBar) xBar.hidden = splitComposerExpanded;
        if (xForm) xForm.hidden = !splitComposerExpanded;
      }
    } else {
      const e = ext.find((x) => x.id === extCur);
      const on = !!(e && extOnline(e));
      const busyElsewhere = !!(e && e.live && !e.can_send && (e.status === "working" || e.status === "blocked"));
      const canChat = !!(e && on && !busyElsewhere && e.can_send);
      const running = Boolean(e && on && e.live && e.status === "working" && (e.can_send || e.pid > 0 || e.kind === "agy"));
      const stopBtn = xBar?.querySelector?.("[data-split-stop]");
      const toggleBtn = xBar?.querySelector?.("[data-split-unfold]");
      const soText = xBar?.querySelector?.(".so-text");
      if (stopBtn) stopBtn.hidden = !running;
      if (soText) {
        soText.textContent = e?.live
          ? "旁观模式 · 点此直接插话（将绕过主控）"
          : "会话已结束 · 点此展开继续对话";
      }
      if (!e || (!canChat && !running)) {
        if (xBar) xBar.hidden = true;
        if (xForm) xForm.hidden = true;
      } else if (!canChat) {
        if (toggleBtn) toggleBtn.hidden = true;
        if (xBar) xBar.hidden = false;
        if (xForm) xForm.hidden = true;
      } else {
        if (toggleBtn) toggleBtn.hidden = false;
        if (xBar) xBar.hidden = splitComposerExpanded;
        if (xForm) xForm.hidden = !splitComposerExpanded;
      }
    }
  }
  function preserveSuperScrollAround(fn) {
    const superBox = $("#super-thread"), superSc = superBox?.parentElement;
    const hasSc = Boolean(superSc && superSc.clientHeight > 0);
    const wasAtBottom = hasSc && (superSc.scrollHeight - superSc.scrollTop - superSc.clientHeight < 80);
    const prevTop = hasSc ? superSc.scrollTop : 0;
    const anchor = (hasSc && !wasAtBottom && typeof captureSuperAnchor === "function")
      ? captureSuperAnchor(superBox, superSc) : null;
    fn();
    if (!hasSc) return;
    if (wasAtBottom) superSc.scrollTop = superSc.scrollHeight;
    else if (anchor && typeof restoreSuperAnchor === "function" && restoreSuperAnchor(superBox, superSc, anchor)) return;
    else superSc.scrollTop = prevTop;
  }
  function openSplit(target) {
    if (!target || !target.kind || !target.id) return false;
    if (view !== "collie" || !canSplit()) {
      if (target.href) location.hash = target.href;
      return false;
    }
    if (splitTarget && splitTarget.kind === target.kind && splitTarget.id === target.id) {
      syncSplitCrewHighlight();
      syncSplitComposerUI();
      return true;
    }
    preserveSuperScrollAround(() => {
      if (splitTarget?.kind === "pane" && (target.kind !== "pane" || splitTarget.id !== target.id)) {
        closeStream();
        $("#detail").hidden = true;
        $("#detail").classList.remove("is-docked");
        if ($("#d-split-acts")) $("#d-split-acts").hidden = true;
        if ($("#d-observer-bar")) $("#d-observer-bar").hidden = true;
      }
      if (splitTarget?.kind === "ext" && (target.kind !== "ext" || splitTarget.id !== target.id)) {
        closeExt();
        $("#v-ext").hidden = true;
        $("#v-ext").classList.remove("is-docked");
        if ($("#x-split-acts")) $("#x-split-acts").hidden = true;
        if ($("#x-observer-bar")) $("#x-observer-bar").hidden = true;
      }
      splitTarget = { kind: target.kind, id: target.id, href: target.href };
      splitComposerExpanded = false;
      $(".main")?.classList.add("has-split");
      if (target.kind === "pane") {
        current = target.id;
        extCur = null;
        const el = $("#detail");
        el.hidden = false;
        el.classList.add("is-docked");
        if ($("#d-split-acts")) $("#d-split-acts").hidden = false;
        $("#gone").hidden = true;
        const th = $("#thread");
        if (!(th._threadKey === "p:" + target.id && th._msgs && th.childElementCount > 0)) {
          resetChat();
        }
        renderHead();
        openStream();
      } else {
        extCur = target.id;
        current = null;
        const el = $("#v-ext");
        el.hidden = false;
        el.classList.add("is-docked");
        if ($("#x-split-acts")) $("#x-split-acts").hidden = false;
        openExt(target.id);
      }
      syncSplitCrewHighlight();
      syncSplitComposerUI();
    });
    return true;
  }
  function closeSplit({ fromRoute = false } = {}) {
    if (!splitTarget) return false;
    const prev = splitTarget;
    const run = () => {
      splitTarget = null;
      splitComposerExpanded = false;
      $(".main")?.classList.remove("has-split");
      if (prev.kind === "pane") {
        closeStream();
        const el = $("#detail");
        el?.classList.remove("is-docked");
        if (!fromRoute && el) el.hidden = true;
        if ($("#d-split-acts")) $("#d-split-acts").hidden = true;
        if ($("#d-observer-bar")) $("#d-observer-bar").hidden = true;
        if ($("#composer")) $("#composer").hidden = false;
        if (!fromRoute) current = null;
      } else {
        closeExt();
        const el = $("#v-ext");
        el?.classList.remove("is-docked");
        if (!fromRoute && el) el.hidden = true;
        if ($("#x-split-acts")) $("#x-split-acts").hidden = true;
        if ($("#x-observer-bar")) $("#x-observer-bar").hidden = true;
        if (!fromRoute) {
          if ($("#x-composer")) $("#x-composer").hidden = false;
          extCur = null;
        }
      }
      syncSplitCrewHighlight();
    };
    if (fromRoute) run();
    else preserveSuperScrollAround(run);
    return true;
  }
  function expandSplit() {
    if (!isSplitOpen() || !splitTarget?.href) return false;
    const href = splitTarget.href;
    location.hash = href;
    return true;
  }

  document.addEventListener("click", (e) => {
    if (e.target.closest(".back")) { e.preventDefault(); goBack(); return; }
    if (e.target.closest("[data-split-expand]")) { e.preventDefault(); expandSplit(); return; }
    if (e.target.closest("[data-split-close]")) { e.preventDefault(); closeSplit(); return; }
    const unfold = e.target.closest("[data-split-unfold]");
    if (unfold && isSplitOpen()) {
      e.preventDefault();
      splitComposerExpanded = true;
      syncSplitComposerUI();
      (unfold.dataset.splitUnfold === "pane" ? $("#input") : $("#x-input"))?.focus?.();
      return;
    }
    const stopBtn = e.target.closest("[data-split-stop]");
    if (stopBtn && isSplitOpen()) {
      e.preventDefault();
      const form = stopBtn.dataset.splitStop === "pane" ? $("#composer") : $("#x-composer");
      if (form && typeof doInterruptForm === "function") {
        stopBtn.disabled = true;
        Promise.resolve(doInterruptForm(form))
          .catch((err) => toast(err.message, "attn"))
          .finally(() => { stopBtn.disabled = false; syncSplitComposerUI(); });
      }
      return;
    }
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (view === "collie" && canSplit()) {
      const sa = e.target.closest('#v-collie a[href^="#/"]');
      if (sa && !e.target.closest("[data-stop-worker]")) {
        const parsed = parseSplitHref(sa.getAttribute("href"));
        if (parsed) {
          e.preventDefault();
          openSplit(parsed);
          return;
        }
      }
    }
    const a = e.target.closest('a[href^="#/"]');
    if (a && a.target !== "_blank" && a.getAttribute("href") === location.hash) e.preventDefault();
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !isSplitOpen() || e.defaultPrevented) return;
    if (e.isComposing || e.keyCode === 229 || document.activeElement?._composing) return;
    if (document.querySelector("dialog[open]") || pickOpen) return;
    if ($("#file-view")?.hidden === false) return;
    if ($("#router-pop")?.hidden === false) return;
    if ($("#crew-pop")?.hidden === false) return;
    if ($("#quota-pop")?.hidden === false) return;
    if ($("#notebook-pop")?.hidden === false) return;
    if ($("#mobile-scale-pop")?.hidden === false) return;
    if (typeof pendingOpen !== "undefined" && pendingOpen) return;
    if (typeof pendingSelQuote !== "undefined" && pendingSelQuote) return;
    if (typeof roleMentionState !== "undefined" && roleMentionState?.open) return;
    if (typeof openInlineDecisionId !== "undefined" && openInlineDecisionId) return;
    e.preventDefault();
    closeSplit();
  });

  function routeKeyFor(v, id) {
    if (v === "collie") return "collie";
    if (v === "project") return "panel:project:" + (id || projectViewId || "");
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
    else if (hPath.startsWith("#/project/")) { next = "project"; id = decodeURIComponent(hPath.slice(10)); }
    else if (hPath === "#/settings" || hPath.startsWith("#/settings/")) {
      next = "settings"; subTab = hPath.slice(11);
      if (subTab === "collie" || subTab === "local") { settingsTab = subTab; store.set("settingsTab", subTab); }
      if (hQuery?.get("focus") === "github") {
        pendingSettingsFocus = "github";
        settingsTab = "collie";
        store.set("settingsTab", "collie");
      }
    }
    else if (hPath === "#/devices") next = "devices";
    else if (!narrow()) {
      let dest = "#/collie";
      if (!booted && !h) {
        const last = store.get("last", "#/collie");
        const ok = last.startsWith("#/p/") ? !!find(decodeURIComponent(last.slice(4))) : /^#\/(collie|eval|trace|memory|timers|hooks|settings|devices|project)(\/[^?#]+)?$/.test(last);
        if (ok) dest = last;
      }
      replaceHash(dest);
      h = dest;
      if (h.startsWith("#/p/")) { next = "pane"; id = decodeURIComponent(h.slice(4)); }
      else if (h.startsWith("#/project/")) { next = "project"; id = decodeURIComponent(h.slice(10)); }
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
    if (next === view && id === (next === "ext" ? extCur : next === "project" ? projectViewId : current)) {
      if (PANEL_VIEWS.has(next) && (panelRead?.route !== location.hash || panelRead?.tab !== PANEL_META[next]?.cur?.())) {
        if ((next === "memory" || next === "settings") && panelRead?.which === next && panelRead?.tab !== PANEL_META[next]?.cur?.() && !pendingSettingsFocus) {
          switchPanelTab(next, PANEL_META[next].cur());
        } else {
          openPanel(next);
        }
      } else if (next === "settings" && pendingSettingsFocus === "github") {
        pendingSettingsFocus = "";
        focusGithubPatCard?.();
      }
      if (jumpEntry) jumpToEntry(jumpEntry);
      return;
    }
    saveCurrentScroll();
    if (splitTarget && next !== "collie") {
      closeSplit({ fromRoute: true, nextView: next, nextId: id });
    } else if (splitTarget && !canSplit()) {
      closeSplit();
    }
    if (view === "file") cancelWideFile();
    if ($("#app")?.classList.contains("has-file") && (next === "file" || matchMedia("(max-width: 1000px)").matches)) closeFilePane();
    if (view === "ext" && (next !== "ext" || id !== extCur)) { closeExt(); }
    if (view === "pane" && (next !== "pane" || id !== current)) closeStream();
    if (PANEL_VIEWS.has(view) && next !== view) { clearInterval(autoTimer); cancelPanelRead(); }
    if (view === "devices" && next !== "devices") clearInterval(devTimer);
    if (next !== "collie") { pendingOpen = false; hideSelectionQuote?.(); toggleNotebookPop?.(false); if (typeof toggleQuotaPop === "function") toggleQuotaPop(false); toggleCrewPop?.(false, { restore: false }); }
    view = next;
    projectViewId = next === "project" ? (id || "") : "";
    if (next === "collie" && splitTarget) {
      current = splitTarget.kind === "pane" ? splitTarget.id : null;
      extCur = splitTarget.kind === "ext" ? splitTarget.id : null;
    } else {
      current = next === "ext" ? null : id;
      extCur = next === "ext" ? id : null;
    }
    document.body.classList.toggle("show-main", !!next);
    document.body.classList.toggle("reader-mode", next === "file");
    $("#v-collie").hidden = next !== "collie";
    $("#v-panel").hidden = !PANEL_VIEWS.has(next);
    $("#v-devices").hidden = next !== "devices";
    $("#v-ext").hidden = !(next === "ext" || (next === "collie" && splitTarget?.kind === "ext"));
    $("#detail").hidden = !(next === "pane" || (next === "collie" && splitTarget?.kind === "pane"));
    if ($("#v-file")) $("#v-file").hidden = next !== "file";
    const activeViewEl = next === "collie" ? $("#v-collie") : PANEL_VIEWS.has(next) ? $("#v-panel") : next === "devices" ? $("#v-devices") : next === "ext" ? $("#v-ext") : next === "pane" ? $("#detail") : next === "file" ? $("#v-file") : null;
    const slot = activeViewEl?.querySelector("[data-head-slot]"), topTools = $("#top-tools");
    if (slot && topTools && topTools.parentNode !== slot) slot.append(topTools);
    renderSide();
    const saved = scrollByRoute.get(routeKeyFor(next, id));
    pendingScrollRestore = !jumpEntry && saved && !saved.atBottom ? { key: routeKeyFor(next, id), top: saved.top, until: Date.now() + 1200 } : null;
    if (next === "collie") { renderSuper({ onRouteEnter: !jumpEntry, preservePos: !!jumpEntry }); renderTarget(true); syncSuperDraftUI?.(); syncNotebookBadge?.(); prefetchNotebook?.(); scheduleComposerModelPrewarm?.(1200); if (!narrow()) $("#super-input").focus(); }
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
    recheckPendingBuild?.();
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
  const syncSplitViewport = () => {
    if (isSplitOpen() && !canSplit()) closeSplit();
  };
  addEventListener("resize", () => {
    syncSplitViewport();
    if (booted && !view && !narrow()) route();
  });
  matchMedia(`(min-width: ${SPLIT_MIN_W}px)`).addEventListener?.("change", syncSplitViewport);


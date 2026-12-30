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
    recheckPendingBuild?.();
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
          panelCache?.set?.("timers", { timers: [...timersData] });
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
    recheckPendingBuild?.();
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
      panelCache?.set?.("timers", { timers: [...timersData] });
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
            <span class="hook-ep-ico">${GH_ICO}</span>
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
          <p><b>直接忽略</b> 在网关层直接丢弃（0 Token）；<b>试跑审计</b> 仅落库标记 observed 不唤醒主脑；<b>按需判断</b> 仅在命中你的长期指令时才行动；<b>直接响应</b> 每次必唤醒 Collie 处理。</p>
          <button type="button" class="btn primary small" id="save-policies">保存过滤规则</button>
        </div>
      </div>`;
  }

  function hooksPoliciesSnapshot(root = $("#policies")) {
    if (!root || typeof root.querySelectorAll !== "function") return "";
    const rows = [...root.querySelectorAll(".policy")].map((row) => [
      $("[data-f=source]", row)?.value?.trim() || "",
      $("[data-f=action]", row)?.value || "",
      $("[data-f=allow]", row)?.value?.trim() || "",
      row.dataset?.secret || "",
    ]);
    return JSON.stringify(rows);
  }
  function isHooksDirty() {
    if (view !== "hooks") return false;
    const root = $("#policies");
    if (!root || typeof root._cleanSnap !== "string") return false;
    return hooksPoliciesSnapshot(root) !== root._cleanSnap;
  }
  registerAutoReloadBlocker(() => {
    if (timerModalState) return "timer-modal";
    if (view === "timers") {
      const form = $("#timer-form");
      if (form?.text?.value?.trim()) return "timer-draft";
      if (document.activeElement?.closest?.("#timer-form")) return "timer-focus";
      if (pickOpen && form?.contains?.(pickOpen)) return "timer-picker";
    }
    if (isHooksDirty()) return "hooks-dirty";
    return "";
  });

  function policyRow(p = { source: "webhook:", action: "candidate", allow: [] }) {
    return `<div class="policy" data-secret="${esc(p.secret || "")}">
      <input data-f="source" class="mono" value="${esc(p.source)}" placeholder="webhook:github">
      <select data-f="action" data-title="网关处理策略">${["respond", "candidate", "observe", "ignore"].map((a) => `<option value="${a}" ${p.action === a ? "selected" : ""}>${{ respond: "直接响应（必唤醒）", candidate: "按需判断（省打扰）", observe: "试跑审计（仅落库）", ignore: "直接忽略（0 Token）" }[a]}</option>`).join("")}</select>
      <input data-f="allow" value="${esc((p.allow || []).join(", "))}" placeholder="白名单账号（逗号分隔，留空不限）">
      <button type="button" class="icon-btn" data-del-policy title="删除此规则"><svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg></button></div>`;
  }


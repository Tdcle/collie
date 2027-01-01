  // ───────────────────────────── settings: grouped by what they are about
  function engineOptions(value, have, short = false) {
    const current = engineKey(value) || "codex";
    // Keep old settings visible until the user explicitly chooses a replacement.
    const legacy = ENGINE_KINDS.has(current) ? ""
      : `<option value="${esc(current)}" disabled selected>${esc(current)}（不可用）</option>`;
    return legacy + [...ENGINE_KINDS].map(([key, label]) => {
      const missing = Array.isArray(have) && !have.includes(key);
      const selected = key === current;
      const kind = short ? key : KIND_LABEL[key];
      return `<option value="${kind}" data-glyph="${key}" ${missing ? 'data-sub="所选电脑未安装"' : ""} ${missing && !selected ? "disabled" : ""} ${selected ? "selected" : ""}>${label}</option>`;
    }).join("");
  }
  let roleProfiles = [];
  let roleEditor = null; // null | { mode: "create" | "edit", index: number, draft: RoleProfile, saving: boolean, error: string }
  let roleDeletingIdx = -1;

  function normalizeRoleClient(r = {}) {
    return {
      name: String(r.name || "").trim(),
      note: String(r.note || "").trim(),
      machine: String(r.machine || "").trim(),
      kind: engineKey(r.kind) || "codex",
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
  function roleProbeMachineLabel(m) {
    if (!m) return "Hub";
    if (m.local) return m.name && m.name !== "本机" ? m.name : "Hub";
    return m.name || (m.id === "wlc" ? "Win" : m.id) || "Hub";
  }
  function roleAutoProbeTargets(kindShort) {
    const seen = new Set();
    const targets = [];
    for (const m of runnableMachines()) {
      if (!m || m.online === false) continue;
      if (Array.isArray(m.agents) && !m.agents.includes(kindShort)) continue;
      const id = m.local ? "" : (m.id || "");
      if (seen.has(id)) continue;
      seen.add(id);
      targets.push({ id, label: roleProbeMachineLabel(m), machine: m });
    }
    if (!targets.length) {
      const localM = (state.machines || []).find((m) => m && m.local && !m.hub) || null;
      targets.push({ id: "", label: roleProbeMachineLabel(localM), machine: localM });
    }
    return targets;
  }
  function mergeRoleModelInfos(entries) {
    const models = [];
    const byId = new Map();
    const aliases = new Map();
    let defModel = "";
    let defEffort = "";
    const defEfforts = [];
    for (const { target, info } of entries) {
      if (!info) continue;
      if (!defModel && info.default) defModel = info.default;
      if (!defEffort && info.default_effort) defEffort = info.default_effort;
      if (Array.isArray(info.default_efforts)) {
        for (const e of info.default_efforts) {
          if (e && !defEfforts.includes(e)) defEfforts.push(e);
        }
      }
      if (info.aliases instanceof Map) {
        for (const [k, v] of info.aliases) {
          if (!aliases.has(k)) aliases.set(k, v);
        }
      }
      for (const m of (info.models || [])) {
        if (!m || !m.id) continue;
        const existing = byId.get(m.id);
        if (existing) {
          if (Array.isArray(m.efforts)) {
            for (const e of m.efforts) {
              if (e && !existing.efforts.includes(e)) existing.efforts.push(e);
            }
          }
          if ((!existing.label || existing.label === existing.id) && m.label && m.label !== m.id) existing.label = m.label;
          if (!existing.note && m.note) existing.note = m.note;
          if (target?.label && !existing._machines.includes(target.label)) existing._machines.push(target.label);
        } else {
          const item = {
            ...m,
            efforts: Array.isArray(m.efforts) ? [...new Set(m.efforts.filter(Boolean))] : [],
            _machines: target?.label ? [target.label] : [],
          };
          byId.set(m.id, item);
          models.push(item);
        }
      }
    }
    return {
      models,
      default: defModel,
      default_effort: defEffort,
      ...(defEfforts.length ? { default_efforts: defEfforts } : {}),
      ...(aliases.size ? { aliases } : {}),
    };
  }
  async function fillRoleModels(form) {
    if (!form) return;
    const kindSel = form.role_kind || $('[name="role_kind"]', form);
    const machineSel = form.role_machine || $('[name="role_machine"]', form);
    const modelSel = form.role_model || $('[name="role_model"]', form);
    const effSel = form.role_effort || $('[name="role_effort"]', form);
    if (!kindSel || !modelSel || !effSel) return;
    enhance(modelSel); enhance(effSel);
    const kShort = engineKey(kindSel.value);
    const machineVal = String(machineSel ? machineSel.value : "").trim();
    const isAutoMachine = machineVal === "";
    const apiMachine = machineVal === "hub" ? "" : machineVal;
    const savedModel = modelSel.dataset.value ?? modelSel.value;
    const savedEffort = effSel.dataset.value ?? effSel.value;
    const seq = modelSel._loadSeq = (modelSel._loadSeq || 0) + 1;
    modelSel.innerHTML = `<option value="">读取中…</option>`;
    syncPick(modelSel);
    let info;
    let probeTargets = [];
    if (isAutoMachine) {
      probeTargets = roleAutoProbeTargets(kShort);
      const probed = await Promise.all(probeTargets.map(async (target) => ({
        target,
        info: await modelsFor(kShort, target.id).catch(() => ({ models: [], efforts: [] })),
      })));
      if (seq !== modelSel._loadSeq) return;
      info = mergeRoleModelInfos(probed);
    } else {
      info = await modelsFor(kShort, apiMachine);
      if (seq !== modelSel._loadSeq) return;
    }
    const { model: want, effort: wantEff } = modelChoice(info, savedModel, savedEffort);
    effSel.dataset.value = wantEff || savedEffort || "";
    const notice = $('[data-role-probe]', form);
    const target = isAutoMachine ? probeTargets[0]?.machine : (state.machines || []).find(m => apiMachine ? m.id === apiMachine : m.local);
    const known = (info.models || []).length > 0;
    const missing = known && want && !info.models.some(m => m.id === want);
    if (notice) {
      if (isAutoMachine) {
        const probeNames = probeTargets.map((t) => t.label).filter(Boolean);
        notice.textContent = !known ? "暂未取得模型能力，保留原选择。"
          : missing || (savedEffort && !wantEff) ? "当前在线机器未确认支持所选模型或强度，请手动核对。"
          : probeTargets.length > 1
            ? `候选模型已汇总 ${probeNames.join(" / ")}，派发时以项目所在机器为准。`
            : `候选模型来自 ${probeNames[0] || "Hub"}，派发时以项目所在机器为准。`;
      } else {
        notice.textContent = !target ? "指定机器不可用，保留原选择，请手动核对。"
          : target?.online === false ? "指定机器离线，保留原选择，派发前请检查连接。"
          : target?.agents && !target.agents.includes(kShort) ? "当前机器未提供该引擎，保留原选择，请手动核对。"
          : !known ? "暂未取得模型能力，保留原选择。"
          : missing || (savedEffort && !wantEff) ? "当前机器未确认支持所选模型或强度，请手动核对。"
          : "按指定机器和引擎派发。";
      }
    }
    const list = [...(info.models || [])];
    if (want && !list.some((m) => m.id === want)) list.unshift({ id: want });
    const availSub = (m) => (isAutoMachine && probeTargets.length > 1 && Array.isArray(m._machines) && m._machines.length > 0 && m._machines.length < probeTargets.length)
      ? "仅 " + m._machines.join(" / ")
      : "";
    const sub = (m) => [
      m.label && m.label !== m.id ? m.id : "",
      availSub(m),
      m.note && m.note !== m.id && !(m.label && m.note.startsWith(m.label)) ? m.note : "",
    ].filter(Boolean).join(" · ");
    modelSel.innerHTML = `<option value="" data-sub="${esc(info.default ? "默认 " + info.default : "继承引擎默认设置")}">继承默认${info.default ? "（" + esc(info.default.split("/").pop()) + "）" : ""}</option>`
      + list.map((m) => `<option value="${esc(m.id)}" data-sub="${esc(sub(m))}" ${m.id === want ? "selected" : ""}>${esc(m.label || m.id)}</option>`).join("")
      + `<option value="__custom" data-sub="输入列表里没有的模型名">其他…</option>`;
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
      if (modelSel.value === "__custom") {
        const prev = roleEditor?.draft?.model || "";
        const v = (prompt("模型名（照 agent 的 --model 参数写）", prev) || "").trim();
        if (v) {
          if (![...(modelSel.options || [])].some((o) => o.value === v)) {
            modelSel.add(new Option(v, v, true, true), 1);
          }
          modelSel.value = v;
        } else {
          modelSel.value = [...(modelSel.options || [])].some((o) => o.value === prev) ? prev : "";
        }
      }
      if (roleEditor) roleEditor.draft.model = modelSel.value === "__custom" ? "" : modelSel.value;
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
    const kOpts = engineOptions(d.kind, null, true);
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
    const editIco = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>';
    const delIco = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6h18M8 6V4.5A1.5 1.5 0 0 1 9.5 3h5A1.5 1.5 0 0 1 16 4.5V6M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6M10 11v6M14 11v6"/></svg>';
    const listHTML = roleProfiles.length
      ? `<div class="role-list">${roleProfiles.map((r, i) => {
          const isEditing = roleEditor && roleEditor.mode === "edit" && roleEditor.index === i;
          const isDel = roleDeletingIdx === i;
          const specParts = [
            engineLabel(r.kind),
            r.model || "继承默认",
            r.effort ? `思考 ${EFFORT_LABEL[r.effort] || r.effort}` : "默认思考",
          ];
          return `<div class="role-card${isEditing ? " is-editing" : ""}" data-role-card="${i}">
            <div class="role-line">
              <b class="role-name">${esc(r.name)}</b>
              <span class="role-chip">${esc(roleMachineLabel(r.machine))}</span>
              <div class="role-specs mono">${specParts.map((p) => `<span class="role-spec">${esc(p)}</span>`).join('<span class="role-sep" aria-hidden="true">·</span>')}</div>
              ${r.note ? `<span class="role-note" title="${esc(r.note)}">${esc(r.note)}</span>` : ""}
            </div>
            <div class="role-acts">
              <button type="button" class="icon-btn role-ico-btn" data-role-edit="${i}" aria-label="编辑身份卡" title="编辑身份卡" ${isDel ? "disabled" : ""}>${editIco}</button>
              <button type="button" class="icon-btn role-ico-btn role-del-btn" data-role-del="${i}" aria-label="${isDel ? "删除中…" : "删除身份卡"}" title="${isDel ? "删除中…" : "删除身份卡"}" ${isDel ? "disabled" : ""}>${delIco}</button>
            </div>
          </div>`;
        }).join("")}</div>`
      : (!roleEditor ? `<div class="role-empty">暂无身份卡，新增后可按用途固定引擎、模型与思考强度</div>` : "");
    return `<header class="set-card-head role-sec-head">
        <span class="set-h-ico">${roleIco}</span>
        <h4>身份卡</h4>
        <span class="set-instant-badge">即时保存</span>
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
  const WORKFLOW_STEPS = [
    { key: "plan_first", title: "方案与摸底", fastDesc: "直接开工", rigorousDesc: "先只读出方案" },
    { key: "split_roles", title: "会话分工", fastDesc: "单会话一把梭", rigorousDesc: "按身份卡拆工" },
    { key: "full_test", title: "测试力度", fastDesc: "改动定向单测", rigorousDesc: "全量与并发验证" },
    { key: "release_smoke", title: "上线核验", fastDesc: "快速编译直发", rigorousDesc: "全项现网冒烟" },
    { key: "chrome_qa", title: "界面验收", fastDesc: "直接上手看", rigorousDesc: "无头 Chrome 双视口" },
  ];
  function deriveWorkflowMode(steps = {}) {
    let rig = 0;
    for (const st of WORKFLOW_STEPS) {
      if (steps[st.key] === "rigorous") rig++;
    }
    if (rig === 0) return "fast";
    if (rig === WORKFLOW_STEPS.length) return "rigorous";
    return "custom";
  }
  function normalizeWorkflowClient(raw = {}) {
    const modeIn = String(raw?.mode || "").trim().toLowerCase();
    const stepsIn = raw?.steps && typeof raw.steps === "object" ? raw.steps : {};
    let fastCount = 0, rigCount = 0;
    const parsed = {};
    for (const st of WORKFLOW_STEPS) {
      const v = String(stepsIn[st.key] || "").trim().toLowerCase();
      if (v === "fast") { parsed[st.key] = "fast"; fastCount++; }
      else if (v === "rigorous") { parsed[st.key] = "rigorous"; rigCount++; }
      else parsed[st.key] = "";
    }
    const mixed = fastCount > 0 && rigCount > 0;
    if (!mixed && (modeIn === "fast" || modeIn === "rigorous")) {
      const aligned = {};
      for (const st of WORKFLOW_STEPS) aligned[st.key] = modeIn;
      return { mode: modeIn, steps: aligned };
    }
    const steps = {};
    for (const st of WORKFLOW_STEPS) steps[st.key] = parsed[st.key] || "fast";
    return { mode: deriveWorkflowMode(steps), steps };
  }
  function readWorkflowFromForm(form, fallback = null) {
    if (!form || !WORKFLOW_STEPS.some((st) => form["wf_" + st.key])) {
      return normalizeWorkflowClient(fallback || {});
    }
    const steps = {};
    for (const st of WORKFLOW_STEPS) {
      const el = form["wf_" + st.key];
      steps[st.key] = el?.value === "rigorous" ? "rigorous" : "fast";
    }
    return { mode: deriveWorkflowMode(steps), steps };
  }
  function syncWorkflowControls(form, displayMode = null) {
    if (!form) return;
    const wf = readWorkflowFromForm(form);
    const shownMode = displayMode === "custom" ? "custom" : wf.mode;
    if (form.workflow_mode) form.workflow_mode.value = wf.mode;
    form._wfDisplayMode = shownMode;
    const sec = $("#workflow-sec", form) || $("#workflow-sec");
    if (!sec) return;
    $$("[data-wf-mode]", sec).forEach((btn) => {
      const on = btn.dataset.wfMode === shownMode;
      btn.classList?.toggle("on", on);
      btn.setAttribute?.("aria-pressed", on ? "true" : "false");
    });
    for (const st of WORKFLOW_STEPS) {
      const curVal = wf.steps[st.key];
      const row = $(`[data-wf-row="${st.key}"]`, sec);
      if (!row) continue;
      $$(`[data-wf-step="${st.key}"]`, row).forEach((btn) => {
        const on = btn.dataset.wfVal === curVal;
        btn.classList?.toggle("on", on);
        btn.setAttribute?.("aria-pressed", on ? "true" : "false");
      });
      $(".wf-opt-fast", row)?.classList?.toggle("is-active", curVal === "fast");
      $(".wf-opt-rig", row)?.classList?.toggle("is-active", curVal === "rigorous");
    }
  }
  function settingsFormSnapshot(form) {
    if (!form) return "";
    const val = (el) => (el?.type === "checkbox" ? (el.checked ? "1" : "0") : String(el?.value ?? ""));
    return JSON.stringify([
      val(form.router_machine),
      val(form.router_kind),
      val(form.router_model),
      val(form.router_effort),
      val(form.router_args),
      val(form.worker_machine),
      val(form.worker_kind),
      val(form.worker_model),
      val(form.worker_effort),
      val(form.worker_cwd),
      val(form.rotate_pct),
      val(form.dream_at),
      val(form.notify_lark),
      val(form.notify_level),
      val(form.notify_webhook).trim(),
      ...WORKFLOW_STEPS.map((st) => val(form["wf_" + st.key])),
    ]);
  }
  function syncSettingsDirty(form = $("#settings-form")) {
    const bar = $("#settings-actions"), btn = $("#settings-save-btn"), hint = $("#settings-dirty-hint");
    if (!form) return false;
    const dirty = typeof form._cleanSnap === "string" && settingsFormSnapshot(form) !== form._cleanSnap;
    bar?.classList?.toggle("is-dirty", dirty);
    btn?.classList?.toggle("is-dirty", dirty);
    if (hint) hint.textContent = dirty ? "有未保存的更改" : "已是最新";
    if (!dirty) recheckPendingBuild?.();
    return dirty;
  }
  let autoUpdateState = null;
  let autoUpdateBusy = false;
  let autoUpdateMsg = "";
  let autoUpdateMsgKind = "";
  let collieUpdateIndicatorState = null;
  let cliUpdateState = null;
  let cliUpdateChecking = false;
  let cliUpdateApplyingAll = false;
  let cliUpdateAutoSaving = false;
  const CLI_AUTO_UPGRADE_TIP = "空闲时自动升级支持一键更新的智能体 CLI，含 Antigravity 定时检查";

  function isCLIAutoUpgradeOn(st = cliUpdateState, fallback = false) {
    if (typeof st?.auto_upgrade === "boolean") return st.auto_upgrade;
    const cached = panelCache?.get?.("settings")?.settings?.cli_auto_upgrade;
    if (typeof cached === "boolean") return cached;
    return Boolean(fallback);
  }

  function syncCLIAutoToggleUI() {
    const on = isCLIAutoUpgradeOn();
    $$("[data-cli-auto-toggle]").forEach((el) => {
      el.setAttribute("aria-checked", on ? "true" : "false");
      el.disabled = cliUpdateAutoSaving;
    });
  }

  async function toggleCLIAutoUpgrade(nextVal) {
    if (cliUpdateAutoSaving) return;
    const target = Boolean(nextVal);
    const prevAuto = isCLIAutoUpgradeOn();
    cliUpdateAutoSaving = true;
    cliUpdateState = cliUpdateState && typeof cliUpdateState === "object"
      ? { ...cliUpdateState, auto_upgrade: target }
      : { ok: true, auto_upgrade: target, outdated: [], machines: [] };
    syncCLIAutoToggleUI();
    renderCLIUpdatesSummary();
    try {
      const res = await api("/api/super/settings", { body: { settings: { cli_auto_upgrade: target } } });
      const saved = typeof res?.settings?.cli_auto_upgrade === "boolean" ? res.settings.cli_auto_upgrade : target;
      cliUpdateState = { ...(cliUpdateState || {}), auto_upgrade: saved };
      const cachedSet = panelCache?.get?.("settings");
      if (cachedSet?.settings) {
        const nextCached = { ...cachedSet, settings: { ...cachedSet.settings, cli_auto_upgrade: saved } };
        panelCache.set("settings", nextCached);
        panelCache.set("hooks", nextCached);
      }
      toast(saved ? "已开启智能体 CLI 空闲自动升级（含 Antigravity 定时检查）" : "已关闭智能体 CLI 空闲自动升级");
    } catch (err) {
      cliUpdateState = { ...(cliUpdateState || {}), auto_upgrade: prevAuto };
      toast(err?.message || "保存自动升级开关失败", "attn");
    } finally {
      cliUpdateAutoSaving = false;
      syncCLIAutoToggleUI();
      renderCLIUpdatesSummary();
      if (view === "devices") loadDevices();
    }
  }

  const UPD_POLICY_ITEMS = [
    { key: "off", label: "关闭", desc: "关闭自动检测与自动升级，仍可手动点「检查更新」。" },
    { key: "notify", label: "仅提示一键升级", desc: "每小时低频检测（含 ETag 节流与失败退避），发现新版后温和提示，由你确认一键更新。" },
    { key: "auto_idle", label: "空闲自动升级", desc: "检测到新版后后台下载并校验 SHA-256 暂存，仅在 0 活跃任务时自动写入唤醒钩子并平滑重启。" },
  ];

  function updStatusBadge(st) {
    if (!st) return { cls: "is-muted", text: "读取中…" };
    if (st.policy === "off") return { cls: "is-muted", text: "已关闭自动检测" };
    if (st.pending_idle_restart) return { cls: "is-attn", text: `待空闲升级 ${st.staged_tag || st.latest || ""}`.trim() };
    if (st.has_update) return { cls: "is-attn", text: `发现新版 ${st.latest}` };
    if (st.is_private) return { cls: "is-muted", text: "开发版保护" };
    if (st.not_found) return { cls: "is-muted", text: "暂无 Release" };
    if (st.latest) return { cls: "is-ok", text: "已是最新" };
    return { cls: "is-muted", text: "待检测" };
  }

  function autoUpdateCardInnerHTML(st = autoUpdateState) {
    const updIco = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M21 12a9 9 0 0 1-15.4 6.4L3 16"/><path d="M3 21v-5h5"/><path d="M3 12a9 9 0 0 1 15.4-6.4L21 8"/><path d="M21 3v5h-5"/></svg>';
    const policy = st?.policy || "notify";
    const badge = updStatusBadge(st);
    const curVer = st?.version || "—";
    const latestVer = st?.latest || (st?.not_found ? "暂无" : "未检测");
    const checkedAt = st?.checked_at && !String(st.checked_at).startsWith("0001-") ? fullTime(st.checked_at) : "尚未检测";
    const polMeta = UPD_POLICY_ITEMS.find((p) => p.key === policy) || UPD_POLICY_ITEMS[1];
    const customRepo = st?.custom_repo || "";
    const effectiveRepo = st?.repo || "Tdcle/collie";
    const relURL = st?.release_url && /^https?:\/\//i.test(st.release_url) ? st.release_url : "";
    const metaNotes = [];
    if (st?.pending_idle_restart && st?.idle_block_reason) metaNotes.push(`当前暂停自动重启：${st.idle_block_reason}`);
    if (st?.outdated?.length) metaNotes.push(`落后节点：${st.outdated.join("、")}`);
    if (st?.android_synced_tag) metaNotes.push(`Android OTA 已同步 ${st.android_synced_tag}`);
    if (st?.android_error) metaNotes.push(`Android OTA：${st.android_error}`);
    const errText = autoUpdateMsg ? "" : (st?.last_error || "");
    const msgText = autoUpdateMsg || errText;
    const msgCls = autoUpdateMsg ? autoUpdateMsgKind : (errText ? "attn-txt" : "muted");
    const hasTarget = Boolean(st?.latest && !st?.not_found);
    const canApply = hasTarget && !autoUpdateBusy && (st?.has_update || st?.is_private || Boolean(st?.outdated?.length));
    return `<header class="set-card-head upd-head">
        <span class="set-h-ico">${updIco}</span>
        <h4>自动更新</h4>
        <span class="set-instant-badge">即时保存</span>
        <span class="upd-pill ${badge.cls}" id="upd-status-pill">${esc(badge.text)}</span>
      </header>
      <div class="upd-summary">
        <div class="upd-meta-item">
          <span class="upd-meta-k">当前版本</span>
          <b class="upd-meta-v mono" id="upd-cur-ver">${esc(curVer)}</b>
        </div>
        <div class="upd-meta-item">
          <span class="upd-meta-k">远端最新</span>
          <b class="upd-meta-v mono" id="upd-latest-ver">${relURL ? `<a href="${esc(relURL)}" target="_blank" rel="noopener">${esc(latestVer)}</a>` : esc(latestVer)}</b>
        </div>
        <div class="upd-meta-item">
          <span class="upd-meta-k">最近检测</span>
          <b class="upd-meta-v" id="upd-checked-at">${esc(checkedAt)}</b>
        </div>
      </div>
      <div class="set-kv-row upd-policy-row">
        <div class="set-kv-k">
          <span>更新策略</span>
          <small id="upd-policy-desc">${esc(polMeta.desc)}</small>
        </div>
        <div class="seg upd-policy-seg" role="group" aria-label="自动更新策略">
          ${UPD_POLICY_ITEMS.map((item) => `<button type="button" class="${policy === item.key ? "on" : ""}" data-upd-policy="${item.key}" aria-pressed="${policy === item.key}" ${autoUpdateBusy ? "disabled" : ""}>${esc(item.label)}</button>`).join("")}
        </div>
      </div>
      <form class="upd-repo-form" id="upd-repo-form" autocomplete="off">
        <label class="upd-repo-label">
          <span>发布仓库（可选，默认 <code class="mono">Tdcle/collie</code>）</span>
          <input id="upd-repo-input" name="update_repo" class="mono" value="${esc(customRepo)}" placeholder="Tdcle/collie" spellcheck="false" ${autoUpdateBusy ? "disabled" : ""}>
        </label>
        <button type="submit" class="btn small" data-upd-act="save-repo" ${autoUpdateBusy ? "disabled" : ""}>保存仓库</button>
      </form>
      ${metaNotes.length ? `<div class="upd-meta-notes">${metaNotes.map((n) => `<span class="upd-note-chip">${esc(n)}</span>`).join("")}</div>` : ""}
      <div class="upd-acts">
        <span class="muted upd-repo-hint mono">当前源：${esc(effectiveRepo)}</span>
        <span class="grow"></span>
        <button type="button" class="btn small" id="upd-check-btn" data-upd-act="check" ${autoUpdateBusy ? "disabled" : ""}>${autoUpdateBusy ? "处理中…" : "检查更新"}</button>
        <button type="button" class="btn small primary" id="upd-apply-btn" data-upd-act="apply" ${canApply ? "" : "disabled"}>立即更新（含节点联动）</button>
      </div>
      <small class="upd-msg ${esc(msgCls)}" id="upd-msg" ${msgText ? "" : "hidden"}>${esc(msgText)}</small>`;
  }

  function renderAutoUpdateCard({ keepInput = false } = {}) {
    const sec = $("#auto-update-sec");
    if (!sec) return;
    const prevInput = $("#upd-repo-input", sec);
    const savedVal = keepInput && prevInput ? prevInput.value : null;
    const hadFocus = typeof document !== "undefined" && document.activeElement === prevInput;
    sec.innerHTML = autoUpdateCardInnerHTML(autoUpdateState);
    const nextInput = $("#upd-repo-input", sec);
    if (nextInput && savedVal !== null) nextInput.value = savedVal;
    if (nextInput && hadFocus && !nextInput.disabled) nextInput.focus?.();
  }

  function focusAutoUpdateCard() {
    const sec = $("#auto-update-sec");
    if (!sec) return;
    sec.classList?.add("is-focus");
    sec.scrollIntoView?.({ block: "center", behavior: "smooth" });
    setTimeout(() => sec.classList?.remove("is-focus"), 2400);
  }

  function getAutoUpgradableCLIItems(st = cliUpdateState) {
    const out = [];
    if (!st || !Array.isArray(st.machines)) return out;
    for (const m of st.machines) {
      if (!m || !m.online || m.status !== "ok" || !m.items || typeof m.items !== "object") continue;
      const mid = m.id || "";
      const mName = m.name || mid || "Hub";
      for (const k of ["codex", "agy", "claude"]) {
        const iv = m.items[k];
        if (!iv || !iv.installed || !iv.has_update || !iv.can_auto_upgrade) continue;
        out.push({
          machine: mid,
          machine_name: mName,
          kind: k,
          version: iv.version || "",
          latest: iv.latest || "",
          is_router: Boolean(iv.is_router),
        });
      }
    }
    return out;
  }

  function cliUpdatesSummaryInnerHTML(st = cliUpdateState, fallbackAuto = false) {
    const outdated = Array.isArray(st?.outdated) ? st.outdated : [];
    const autoUpgradable = getAutoUpgradableCLIItems(st);
    const showApplyAll = cliUpdateApplyingAll || autoUpgradable.length > 0;
    const autoOn = isCLIAutoUpgradeOn(st, fallbackAuto);
    let pillCls = "is-muted";
    let pillText = "等待检测";
    let desc = "按 6 小时缓存检测各在线机器上的 codex / agy / claude 版本";
    if (cliUpdateApplyingAll) {
      pillCls = "is-attn";
      pillText = "升级中…";
      desc = "正在按空闲门禁逐项升级可自动更新的 CLI，请勿关闭页面";
    } else if (cliUpdateChecking) {
      pillCls = "is-muted";
      pillText = "检查中…";
    } else if (outdated.length > 0) {
      pillCls = "is-attn";
      pillText = `${outdated.length} 项可更新`;
      const preview = outdated.slice(0, 2).map((x) => `${x.machine_name || (x.machine ? x.machine : "Hub")} ${x.kind} ${x.current} → ${x.latest}`).join(" · ");
      desc = outdated.length > 2 ? `${preview} 等 ${outdated.length} 项` : preview;
      if (autoUpgradable.length > 0 && autoUpgradable.length < outdated.length) {
        desc += `（${autoUpgradable.length} 项可一键升级）`;
      }
    } else if (st && Array.isArray(st.machines) && st.checked_at) {
      pillCls = "is-ok";
      pillText = "均为最新";
      desc = autoOn
        ? `最近检测：${fullTime(st.checked_at)}（空闲时自动升级，含 Antigravity 定时检查）`
        : `最近检测：${fullTime(st.checked_at)}（仅空闲时手动升级）`;
    }
    const applyAllBtn = showApplyAll
      ? `<button type="button" class="btn small primary" id="cli-upd-sum-apply-all" data-cli-set-apply-all ${cliUpdateApplyingAll || cliUpdateChecking ? "disabled" : ""}>${cliUpdateApplyingAll ? "升级中…" : `全部升级 (${autoUpgradable.length})`}</button>`
      : "";
    return `<div class="cli-upd-top">
        <div class="cli-upd-main">
          <span class="cli-upd-title">智能体 CLI 版本</span>
          <span class="upd-pill ${pillCls}" id="cli-upd-sum-pill">${esc(pillText)}</span>
          <span class="cli-upd-desc muted" id="cli-upd-sum-desc">${esc(desc)}</span>
        </div>
        <div class="cli-upd-acts">
          ${applyAllBtn}
          <button type="button" class="btn small" id="cli-upd-sum-check" data-cli-set-check ${cliUpdateChecking || cliUpdateApplyingAll ? "disabled" : ""}>${cliUpdateChecking ? "检查中…" : "立即检查"}</button>
          <a class="btn small ghost" href="#/devices">前往设备页</a>
        </div>
      </div>
      <div class="cli-upd-auto-row">
        <div class="cli-upd-auto-k">
          <span>空闲自动升级</span>
          <small class="muted">独立于 Collie 本体更新策略 · ${esc(CLI_AUTO_UPGRADE_TIP)}</small>
        </div>
        <button type="button" class="switch" id="set-cli-auto-toggle" role="switch" aria-checked="${autoOn ? "true" : "false"}" aria-label="智能体 CLI 空闲自动升级" data-cli-auto-toggle title="${esc(CLI_AUTO_UPGRADE_TIP)}" ${cliUpdateAutoSaving ? "disabled" : ""}></button>
      </div>`;
  }

  function renderCLIUpdatesSummary() {
    const el = $("#cli-updates-summary");
    if (!el) return;
    el.innerHTML = cliUpdatesSummaryInnerHTML(cliUpdateState);
  }

  async function loadCLIUpdatesStatus(req = null) {
    if (cliUpdateState) renderCLIUpdatesSummary();
    try {
      const r = await api("/api/cli/updates", req?.controller ? { signal: req.controller.signal } : {});
      if (req && typeof req.current === "function" && !req.current()) return;
      if (r && Array.isArray(r.machines) && Array.isArray(r.outdated)) {
        cliUpdateState = cliUpdateAutoSaving && cliUpdateState
          ? { ...r, auto_upgrade: cliUpdateState.auto_upgrade }
          : r;
        if (typeof applyUpdateIndicators === "function") applyUpdateIndicators(undefined, cliUpdateState);
        renderCLIUpdatesSummary();
      }
    } catch {}
  }

  async function loadAutoUpdateStatus(req = null) {
    try {
      const r = await api("/api/version", req?.controller ? { signal: req.controller.signal } : {});
      if (req && typeof req.current === "function" && !req.current()) return;
      autoUpdateState = r;
      if (typeof applyUpdateIndicators === "function") applyUpdateIndicators(r);
      renderAutoUpdateCard();
    } catch (err) {
      if (req && typeof req.current === "function" && !req.current()) return;
      autoUpdateMsg = err?.message || "读取更新状态失败";
      autoUpdateMsgKind = "err-txt";
      renderAutoUpdateCard();
    }
  }

  function summarizeApplyResult(res) {
    const parts = [];
    if (res?.latest) parts.push("Hub 已是最新版");
    else if (res?.version) parts.push(`Hub 已更新到 ${res.version}，正在平滑重启`);
    if (Array.isArray(res?.nodes) && res.nodes.length) {
      const label = { updated: "已更新", up_to_date: "最新", deferred_busy: "忙碌延后", skipped_private: "开发版跳过", error: "失败" };
      parts.push("节点：" + res.nodes.map((n) => `${n.name || n.machine_id}(${label[n.status] || n.status})`).join("、"));
    }
    if (res?.android?.synced) parts.push(`Android OTA 已同步 ${res.android.tag}`);
    else if (res?.android?.error) parts.push(`Android OTA 异常：${res.android.error}`);
    return parts.join("；") || "操作已完成";
  }

  registerAutoReloadBlocker(() => {
    if (roleEditor) return "role-editor";
    if (roleDeletingIdx >= 0) return "role-deleting";
    if (autoUpdateBusy) return "auto-update-busy";
    if (view === "settings" && settingsTab === "collie") {
      const sf = $("#settings-form");
      if (sf && typeof sf._cleanSnap === "string" && settingsFormSnapshot(sf) !== sf._cleanSnap) return "settings-dirty";
      const ri = $("#upd-repo-input");
      if (ri && autoUpdateState && String(ri.value || "").trim() !== String(autoUpdateState.custom_repo || "").trim()) return "update-repo-draft";
    }
    return "";
  });
  function bindSettings(form) {
    if (!form || form._bound) return;
    form._bound = true;
    form._userEdited = false;
    form._cleanSnap = settingsFormSnapshot(form);
    const pendingModels = [];
    for (const who of ["router", "worker"]) {
      pendingModels.push(fillModels(form, who));
      form[who + "_kind"]?.addEventListener("change", () => {
        const m = form[who + "_machine"] ? form[who + "_machine"].value : "";
        const mem = getSavedModel(form[who + "_kind"].value, m);
        form[who + "_model"].dataset.value = mem?.model || "";
        form[who + "_effort"].dataset.value = mem?.effort || "";
        fillModels(form, who);
      });
    }
    Promise.all(pendingModels).finally(() => {
      if (!form._userEdited) form._cleanSnap = settingsFormSnapshot(form);
      syncSettingsDirty(form);
    });
    form.router_machine?.addEventListener("change", () => fillModels(form, "router"));
    form.worker_machine?.addEventListener("change", () => fillModels(form, "worker"));
    const onDirty = () => {
      form._userEdited = true;
      syncSettingsDirty(form);
    };
    form.addEventListener("input", onDirty);
    form.addEventListener("change", onDirty);
    syncSettingsDirty(form);
  }

  function settingsHTML(r) {
    const s = r.settings;
    roleProfiles = Array.isArray(s?.roles) ? s.roles.map(normalizeRoleClient) : [];
    roleEditor = null;
    roleDeletingIdx = -1;
    const modelPick = (who, model, effort) => `
          <label>模型<select name="${who}_model" data-title="模型" data-value="${esc(model || "")}"><option value="${esc(model || "")}" selected>${esc(model || "默认")}</option></select></label>
          <label>思考强度<select name="${who}_effort" data-title="思考强度" data-value="${esc(effort || "")}"><option value="${esc(effort || "")}" selected>${esc(EFFORT_LABEL[effort] || effort || "默认")}</option></select></label>`;
    const rMachines = runnableMachines(s.router_machine || "");
    const wMachines = runnableMachines(s.worker_machine || "");
    const showRM = rMachines.length > 1 || (state.machines || []).some((m) => !m.local);
    const showWM = wMachines.length > 1 || (state.machines || []).some((m) => !m.local);
    const defWorkerM = s.worker_machine || preferredWorkMachine("");
    const cpuIco = '<svg viewBox="0 0 24 24"><rect x="4" y="4" width="16" height="16" rx="3"/><rect x="9" y="9" width="6" height="6" rx="1"/><path d="M9 2v2M15 2v2M9 20v2M15 20v2M2 9h2M2 15h2M20 9h2M20 15h2"/></svg>';
    const wfIco = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 6h10M18 6h2M4 12h4M12 12h8M4 18h10M18 18h2"/><circle cx="16" cy="6" r="2"/><circle cx="10" cy="12" r="2"/><circle cx="16" cy="18" r="2"/></svg>';
    const bellIco = '<svg viewBox="0 0 24 24"><path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.73 21a2 2 0 0 1-3.46 0"/></svg>';
    const wf = normalizeWorkflowClient(s?.workflow);
    const hasArgs = Boolean((s.router_args || []).length);
    setTimeout(() => bindSettings($("#settings-form")));
    return `<div class="settings-stack">
      <section class="card set-sec role-sec" id="role-profiles-sec">
        ${roleProfilesInnerHTML()}
      </section>
      <form class="settings" id="settings-form">
      <section class="card set-sec set-dispatch-sec">
        <header class="set-card-head">
          <span class="set-h-ico">${cpuIco}</span>
          <h4>核心调度</h4>
          ${r.router_dir ? `<span class="set-meta-pill mono" title="手册与记忆目录">${esc(tilde(r.router_dir))}</span>` : ""}
        </header>
        <div class="set-subsec">
          <div class="set-subhead">
            <span class="set-sub-title">Collie 协调大脑</span>
            <span class="set-sub-note">对话拆解与跨机汇总</span>
          </div>
          <div class="set-grid-4${showRM ? "" : " cols-3"}">
            ${showRM ? `<label>电脑<select name="router_machine" data-title="Collie 自己运行在哪台电脑"><option value="" data-sub="主脑机器和模型仅由你手动切换" ${!(s.router_machine || "") ? "selected" : ""}>Hub（本机）</option>${rMachines.map((m) => `<option value="${esc(m.id)}" data-os="${osKey(m.os)}" ${m.id === (s.router_machine || "") ? "selected" : ""}>${esc(m.name)}${m.local ? "（hub）" : m.online ? "" : "（离线）"}</option>`).join("")}</select></label>` : ""}
            <label>Agent<select name="router_kind" data-title="Collie 自己用的 agent">${engineOptions(s.router_kind)}</select></label>
            ${modelPick("router", s.router_model, s.router_effort)}
          </div>
        </div>
        <div class="set-subsec">
          <div class="set-subhead">
            <span class="set-sub-title">默认派活偏好</span>
            <span class="set-sub-note">自动派活兜底默认</span>
          </div>
          <div class="set-grid-4${showWM ? "" : " cols-3"}">
            ${showWM ? `<label>电脑<select name="worker_machine" data-title="派活默认在哪台电脑">${wMachines.map((m) => `<option value="${esc(m.id)}" data-os="${osKey(m.os)}" ${m.id === defWorkerM ? "selected" : ""}>${esc(m.name)}${m.local ? "（hub）" : m.online ? "" : "（离线）"}</option>`).join("")}</select></label>` : ""}
            <label>Agent<select name="worker_kind" data-title="派活默认用">${engineOptions(s.worker_kind)}</select></label>
            ${modelPick("worker", s.worker_model, s.worker_effort)}
          </div>
        </div>
        <div class="set-dispatch-extra">
          <div class="set-kv-row is-compact">
            <div class="set-kv-k"><span>默认工作目录</span></div>
            <div class="set-kv-v is-wide"><input name="worker_cwd" class="mono" value="${esc(tilde(s.worker_cwd))}"></div>
          </div>
          <details class="set-adv"${hasArgs ? " open" : ""}><summary>更多启动参数</summary>
            <label><input name="router_args" class="mono" value="${esc((s.router_args || []).join(" "))}" placeholder="例如 --permission-mode plan"><small>原样附加在启动命令末尾，一般无需填写</small></label>
          </details>
        </div>
      </section>

      <section class="card set-sec set-workflow-sec" id="workflow-sec">
        <input type="hidden" name="workflow_mode" value="${esc(wf.mode)}">
        ${WORKFLOW_STEPS.map((st) => `<input type="hidden" name="wf_${st.key}" value="${esc(wf.steps[st.key])}">`).join("")}
        <header class="set-card-head wf-head">
          <span class="set-h-ico">${wfIco}</span>
          <h4>工作流模式</h4>
          <div class="seg wf-mode-seg" role="group" aria-label="工作流模式">
            <button type="button" class="${wf.mode === "fast" ? "on" : ""}" data-wf-mode="fast" aria-pressed="${wf.mode === "fast"}">快速</button>
            <button type="button" class="${wf.mode === "rigorous" ? "on" : ""}" data-wf-mode="rigorous" aria-pressed="${wf.mode === "rigorous"}">严谨</button>
            <button type="button" class="${wf.mode === "custom" ? "on" : ""}" data-wf-mode="custom" aria-pressed="${wf.mode === "custom"}">自定义</button>
          </div>
        </header>
        <div class="wf-list">
          ${WORKFLOW_STEPS.map((st) => {
            const val = wf.steps[st.key];
            return `<div class="wf-row" data-wf-row="${st.key}">
              <div class="wf-row-k">
                <span class="wf-row-title">${esc(st.title)}</span>
                <small class="wf-row-desc"><span class="wf-opt-fast${val === "fast" ? " is-active" : ""}">${esc(st.fastDesc)}</span><span class="wf-sep" aria-hidden="true"> / </span><span class="wf-opt-rig${val === "rigorous" ? " is-active" : ""}">${esc(st.rigorousDesc)}</span></small>
              </div>
              <div class="seg wf-step-seg" role="group" aria-label="${esc(st.title)}">
                <button type="button" class="${val === "fast" ? "on" : ""}" data-wf-step="${st.key}" data-wf-val="fast" aria-pressed="${val === "fast"}">快速</button>
                <button type="button" class="${val === "rigorous" ? "on" : ""}" data-wf-step="${st.key}" data-wf-val="rigorous" aria-pressed="${val === "rigorous"}">严谨</button>
              </div>
            </div>`;
          }).join("")}
        </div>
      </section>

      <section class="card set-sec set-policy-sec">
        <header class="set-card-head">
          <span class="set-h-ico">${bellIco}</span>
          <h4>策略与通知</h4>
        </header>
        <div class="set-kv-group">
          <div class="set-subhead"><span class="set-sub-title">记忆轮转与夜间整理</span></div>
          <div class="set-kv-row">
            <div class="set-kv-k"><span>上下文自动轮转阈值</span><small>按当前模型上下文窗口容量计算</small></div>
            <div class="set-kv-v"><select name="rotate_pct" data-title="上下文达到多少时换新会话">${[50, 60, 70, 80, -1].map((p) => `<option value="${p}" ${(s.rotate_pct || 60) === p ? "selected" : ""}>${p < 0 ? "从不自动轮转" : p + "%"}</option>`).join("")}</select></div>
          </div>
          <div class="set-kv-row">
            <div class="set-kv-k"><span>每晚自动整理记忆</span><small>当天无新对话时自动跳过</small></div>
            <div class="set-kv-v"><select name="dream_at" data-title="每晚整理记忆时间">${["02:00", "04:00", "06:00", "off"].map((t) => `<option value="${t}" ${(s.dream_at || "04:00") === t ? "selected" : ""}>${t === "off" ? "关闭自动整理" : "每天 " + t}</option>`).join("")}</select></div>
          </div>
        </div>
        <div class="set-kv-group">
          <div class="set-subhead"><span class="set-sub-title">外部消息通知</span></div>
          <div class="set-kv-row is-switch">
            <div class="set-kv-k"><span>Hub lark-cli 飞书私聊</span><small id="lark-who" class="muted">${esc(larkWhoText(larkLastData))}</small></div>
            <div class="set-kv-v is-auto">
              <button type="button" class="btn small ghost" id="lark-refresh-btn" data-act="lark-refresh" title="重新检测 Hub 上的 lark-cli 登录状态" ${larkRefreshing ? "disabled" : ""}>${larkRefreshing ? "刷新中…" : "刷新"}</button>
              <label class="set-switch-wrap" aria-label="启用 Hub lark-cli 飞书私聊"><input type="checkbox" name="notify_lark" ${s.notify_lark ? "checked" : ""}><span class="switch-track"></span></label>
            </div>
          </div>
          <div class="set-kv-row">
            <div class="set-kv-k"><span>推送触发时机</span><small>前台打开页面时自动静音</small></div>
            <div class="set-kv-v"><select name="notify_level" data-title="推送触发时机"><option value="normal" ${(s.notify_level === "normal" || (!s.notify_webhook && !s.notify_lark)) ? "selected" : ""} data-sub="任务跑完、需要确认或报错时均推送飞书卡片">包含任务完成与需介入提醒</option><option value="quiet" ${(s.notify_level === "quiet" && (s.notify_webhook || s.notify_lark)) ? "selected" : ""} data-sub="平时静默，仅在任务阻塞待确认或报错时推送">仅在需要你介入时</option></select></div>
          </div>
          <div class="set-kv-row is-webhook">
            <div class="set-kv-k"><span>群机器人 Webhook</span><small id="notify-test-msg" class="muted">飞书 / Slack Webhook，测试成功将自动保存</small></div>
            <div class="set-kv-v is-webhook-ctl">
              <input name="notify_webhook" value="${esc(s.notify_webhook || "")}" placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/…">
              <button type="button" class="btn small set-test-btn" data-act="test-notify">测试</button>
            </div>
          </div>
        </div>
      </section>

      <div class="set-actions" id="settings-actions">
        <button type="button" class="btn small" data-act="router-restart">重启 Collie</button>
        <span class="set-hint" id="settings-dirty-hint">已是最新</span>
        <span class="grow"></span>
        <button type="submit" class="btn small set-save-btn" id="settings-save-btn">保存</button>
      </div>
    </form>
      <section class="card set-sec gh-pat-sec" id="github-pat-sec">
        ${githubPatCardInnerHTML()}
      </section>
      <section class="card set-sec auto-update-sec" id="auto-update-sec">
        ${autoUpdateCardInnerHTML(autoUpdateState)}
      </section>
      <section class="card set-sec cli-upd-strip" id="cli-updates-summary">
        ${cliUpdatesSummaryInnerHTML(cliUpdateState, Boolean(s?.cli_auto_upgrade))}
      </section>
    </div>`;
  }

  $("#panel-body").addEventListener("submit", async (e) => {
    const f = e.target;
    if (f.id === "gh-pat-form" || f.id === "gh-branch-create-form" || f.id === "gh-bind-form") return;
    e.preventDefault();
    try {
      if (f.id === "upd-repo-form") {
        if (autoUpdateBusy) return;
        const repoVal = String(f.update_repo?.value || $("#upd-repo-input")?.value || "").trim();
        autoUpdateBusy = true;
        autoUpdateMsg = "正在保存仓库设置…";
        autoUpdateMsgKind = "muted";
        renderAutoUpdateCard({ keepInput: true });
        try {
          await api("/api/super/settings", { body: { settings: { update_repo: repoVal } } });
          autoUpdateMsg = repoVal ? `已切换发布仓库为 ${repoVal}` : "已恢复默认发布仓库 Tdcle/collie";
          autoUpdateMsgKind = "ok-txt";
          await loadAutoUpdateStatus();
          toast(autoUpdateMsg);
        } catch (err) {
          autoUpdateMsg = err?.message || "保存仓库失败";
          autoUpdateMsgKind = "err-txt";
          toast(autoUpdateMsg, "attn");
        } finally {
          autoUpdateBusy = false;
          renderAutoUpdateCard();
        }
        return;
      }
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
        recheckPendingBuild?.();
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
        recheckPendingBuild?.();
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
        recheckPendingBuild?.();
        loadPanel("memory");
      } else if (f.classList.contains("mem-edit")) {
        const box = f.closest("[data-path]");
        const rel = box.dataset.path;
        await api("/api/super/memory", { body: { path: rel, text: f.text.value } });
        invalidateMemoryCache(box.dataset.memPath, "memory/" + rel, rel);
        memEditing = false;
        $("#panel-body")._memSig = "";
        toast("已保存");
        recheckPendingBuild?.();
        loadPanel("memory");
      } else if (f.id === "role-profile-form") {
        if (!roleEditor || roleEditor.saving) return;
        const nameEl = f.role_name || $('[name="role_name"]', f);
        const noteEl = f.role_note || $('[name="role_note"]', f);
        const machineEl = f.role_machine || $('[name="role_machine"]', f);
        const kindEl = f.role_kind || $('[name="role_kind"]', f);
        const modelEl = f.role_model || $('[name="role_model"]', f);
        const effortEl = f.role_effort || $('[name="role_effort"]', f);
        if (!ENGINE_KINDS.has(engineKey(kindEl?.value))) { toast("请为身份卡选择可用引擎", "attn"); return; }
        const nextRole = {
          name: String(nameEl?.value || "").trim(),
          note: String(noteEl?.value || "").trim(),
          machine: String(machineEl?.value || "").trim(),
          kind: String(kindEl?.value || "codex").trim(),
          model: String(modelEl?.value === "__custom" ? "" : (modelEl?.value || "")).trim(),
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
          const cachedSet = panelCache?.get?.("settings");
          if (cachedSet?.settings) cachedSet.settings = { ...cachedSet.settings, roles: roleProfiles.map((r) => ({ ...r })) };
          if (typeof syncSuperRoleHighlight === "function") syncSuperRoleHighlight();
          roleEditor = null;
          renderRoleProfilesSection();
          toast("身份卡已保存");
          recheckPendingBuild?.();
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
        if (![f.router_kind, f.worker_kind].every((sel) => ENGINE_KINDS.has(engineKey(sel.value)))) {
          toast("请为主脑和派活选择可用引擎", "attn");
          return;
        }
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
          workflow: readWorkflowFromForm(f, cur.workflow),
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
        const cachedSet = panelCache?.get?.("settings");
        if (cachedSet) {
          const nextCached = { ...cachedSet, settings: res?.settings || s };
          panelCache.set("settings", nextCached);
          panelCache.set("hooks", nextCached);
        }
        if (res?.settings?.workflow && WORKFLOW_STEPS.some((st) => f["wf_" + st.key])) {
          const savedWf = normalizeWorkflowClient(res.settings.workflow);
          for (const st of WORKFLOW_STEPS) {
            if (f["wf_" + st.key]) f["wf_" + st.key].value = savedWf.steps[st.key];
          }
          syncWorkflowControls(f);
        }
        f._cleanSnap = settingsFormSnapshot(f);
        f._userEdited = false;
        syncSettingsDirty(f);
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
    if (e.target?.matches?.("details[data-mem-archive-group]")) {
      const k = e.target.dataset.memArchiveGroup;
      if (k && Object.prototype.hasOwnProperty.call(memArchiveGroupsOpen, k)) {
        memArchiveGroupsOpen[k] = e.target.open;
      }
      const cue = e.target.querySelector(".mem-archive-cue");
      if (cue) cue.textContent = e.target.open ? "收起" : "展开";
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
        page.querySelectorAll?.(".mon-crosshair")?.forEach((el) => { el.setAttribute("hidden", ""); });
        page.querySelectorAll?.(".mon-pt.is-active")?.forEach((el) => el.classList.remove("is-active"));
        if (svg && target.dataset.monIdx != null) {
          const idx = target.dataset.monIdx;
          const chLine = svg.querySelector(".mon-crosshair");
          if (chLine && target.dataset.monX) {
            chLine.setAttribute("x1", target.dataset.monX);
            chLine.setAttribute("x2", target.dataset.monX);
            chLine.removeAttribute("hidden");
          }
          svg.querySelectorAll(`.mon-pt[data-mon-pt="${idx}"]`).forEach((el) => el.classList.add("is-active"));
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
    // Eval health panel: window switch, refresh, issue toggle, CLI copy, and one-click Collie diagnose
    const evalWinBtn = e.target.closest("[data-eval-win]");
    if (evalWinBtn) {
      const nextWin = evalWinBtn.dataset.evalWin;
      if (["24h", "7d", "all"].includes(nextWin) && nextWin !== evalWindow) {
        evalWindow = nextWin;
        evalIssuesExpanded = false;
        evalOpenIssueKeys.clear();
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
    const evalIssueToggle = e.target.closest("[data-eval-issue-toggle]");
    if (evalIssueToggle) {
      const key = evalIssueToggle.dataset.evalIssueToggle || "";
      if (key) {
        if (evalOpenIssueKeys.has(key)) evalOpenIssueKeys.delete(key);
        else evalOpenIssueKeys.add(key);
        renderEvalDOM(evalLastData, evalWindow);
      }
      return;
    }
    if (e.target.closest("[data-eval-issues-more]")) {
      evalIssuesExpanded = !evalIssuesExpanded;
      renderEvalDOM(evalLastData, evalWindow);
      return;
    }
    if (e.target.closest("[data-eval-diagnose]")) {
      const prompt = buildEvalDiagnosePrompt(evalLastData, { mode: "top" });
      requestCollieDiagnose(prompt, buildEvalDiagnoseSub(evalLastData, { mode: "top" }));
      return;
    }
    const evalDiagIssueBtn = e.target.closest("[data-eval-diagnose-issue]");
    if (evalDiagIssueBtn) {
      const key = evalDiagIssueBtn.dataset.evalDiagnoseIssue || "";
      const issue = evalLastIssues.find((it) => it.key === key);
      if (issue) {
        const prompt = buildEvalDiagnosePrompt(evalLastData, { mode: "issue", issue });
        requestCollieDiagnose(prompt, buildEvalDiagnoseSub(evalLastData, { mode: "issue", issue }));
      }
      return;
    }
    const evalDiagUtilBtn = e.target.closest("[data-eval-diagnose-util]");
    if (evalDiagUtilBtn) {
      const utilKind = evalDiagUtilBtn.dataset.evalDiagnoseUtil || "";
      const prompt = buildEvalDiagnosePrompt(evalLastData, { mode: "utility", utilKind });
      requestCollieDiagnose(prompt, buildEvalDiagnoseSub(evalLastData, { mode: "utility", utilKind }));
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
        if (key === "notify" && on && !await allowNotifications().catch(() => false)) {
          toast("浏览器未允许通知，请检查站点设置", "attn");
          loadPanel("settings");
          return;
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

    const wfModeBtn = e.target.closest("[data-wf-mode]");
    if (wfModeBtn) {
      const f = $("#settings-form");
      if (!f) return;
      const mode = wfModeBtn.dataset.wfMode;
      if (mode === "fast" || mode === "rigorous") {
        for (const st of WORKFLOW_STEPS) {
          if (f["wf_" + st.key]) f["wf_" + st.key].value = mode;
        }
        syncWorkflowControls(f);
        f._userEdited = true;
        syncSettingsDirty(f);
      } else if (mode === "custom") {
        syncWorkflowControls(f, "custom");
      }
      return;
    }
    const wfStepBtn = e.target.closest("[data-wf-step]");
    if (wfStepBtn) {
      const f = $("#settings-form");
      if (!f) return;
      const key = wfStepBtn.dataset.wfStep;
      const val = wfStepBtn.dataset.wfVal === "rigorous" ? "rigorous" : "fast";
      if (f["wf_" + key]) f["wf_" + key].value = val;
      syncWorkflowControls(f);
      f._userEdited = true;
      syncSettingsDirty(f);
      return;
    }

    const updPolicyBtn = e.target.closest("[data-upd-policy]");
    if (updPolicyBtn) {
      if (autoUpdateBusy) return;
      const nextPolicy = updPolicyBtn.dataset.updPolicy;
      if (!["off", "notify", "auto_idle"].includes(nextPolicy)) return;
      autoUpdateBusy = true;
      autoUpdateMsg = "正在保存更新策略…";
      autoUpdateMsgKind = "muted";
      renderAutoUpdateCard({ keepInput: true });
      try {
        await api("/api/super/settings", { body: { settings: { update_policy: nextPolicy } } });
        const label = UPD_POLICY_ITEMS.find((p) => p.key === nextPolicy)?.label || nextPolicy;
        autoUpdateMsg = `已切换为「${label}」`;
        autoUpdateMsgKind = "ok-txt";
        await loadAutoUpdateStatus();
        toast(autoUpdateMsg);
      } catch (err) {
        autoUpdateMsg = err?.message || "保存更新策略失败";
        autoUpdateMsgKind = "err-txt";
        toast(autoUpdateMsg, "attn");
      } finally {
        autoUpdateBusy = false;
        renderAutoUpdateCard({ keepInput: true });
      }
      return;
    }

    const cliAutoToggleBtn = e.target.closest("[data-cli-auto-toggle]");
    if (cliAutoToggleBtn) {
      toggleCLIAutoUpgrade?.(!isCLIAutoUpgradeOn());
      return;
    }

    const cliSetCheckBtn = e.target.closest("[data-cli-set-check]");
    if (cliSetCheckBtn) {
      checkCLIUpdatesNow?.();
      return;
    }

    const cliSetApplyAllBtn = e.target.closest("[data-cli-set-apply-all]");
    if (cliSetApplyAllBtn) {
      applyAllCLIUpdatesNow?.();
      return;
    }

    const updActBtn = e.target.closest("[data-upd-act]");
    if (updActBtn && updActBtn.dataset.updAct !== "save-repo") {
      if (autoUpdateBusy) return;
      const act = updActBtn.dataset.updAct;
      if (act === "check") {
        autoUpdateBusy = true;
        autoUpdateMsg = "正在检查 GitHub Release…";
        autoUpdateMsgKind = "muted";
        renderAutoUpdateCard({ keepInput: true });
        try {
          const res = await api("/api/update/check", { body: {} });
          if (res?.status) {
            autoUpdateState = res.status;
            if (typeof applyUpdateIndicators === "function") applyUpdateIndicators(res.status);
          }
          if (res?.android?.synced) {
            autoUpdateMsg = `检测完成，Android OTA 已同步 ${res.android.tag}`;
            autoUpdateMsgKind = "ok-txt";
          } else if (res?.status?.has_update) {
            autoUpdateMsg = `发现新版本 ${res.status.latest}`;
            autoUpdateMsgKind = "attn-txt";
          } else if (res?.status?.not_found) {
            autoUpdateMsg = "仓库暂无已发布的 Release";
            autoUpdateMsgKind = "muted";
          } else {
            autoUpdateMsg = "检查完成，已是最新版本";
            autoUpdateMsgKind = "ok-txt";
          }
          toast(autoUpdateMsg);
        } catch (err) {
          autoUpdateMsg = err?.message || "检查更新失败";
          autoUpdateMsgKind = "err-txt";
          toast(autoUpdateMsg, "attn");
        } finally {
          autoUpdateBusy = false;
          renderAutoUpdateCard({ keepInput: true });
        }
      } else if (act === "apply") {
        const target = autoUpdateState?.latest || "";
        if (!target) { toast("请先检查更新", "attn"); return; }
        let allowPrivate = false;
        if (autoUpdateState?.is_private) {
          if (!confirm(`当前 Hub 为私有开发版（${autoUpdateState.version}）。\n确定要显式切换到正式 Release ${target}（并联动升级空闲且版本落后的节点）吗？`)) return;
          allowPrivate = true;
        } else if (!confirm(`将 Hub 与符合条件的空闲节点联动升级到 ${target}？\n正在执行任务的节点会自动延后，绝不中断运行中助手。`)) {
          return;
        }
        autoUpdateBusy = true;
        autoUpdateMsg = "正在下载校验 SHA-256 并同步节点…";
        autoUpdateMsgKind = "muted";
        renderAutoUpdateCard({ keepInput: true });
        try {
          const res = await api("/api/update/apply", { body: { sync_nodes: true, allow_private: allowPrivate } });
          const summary = summarizeApplyResult(res);
          autoUpdateMsg = summary;
          autoUpdateMsgKind = "ok-txt";
          toast(summary);
          setTimeout(() => { loadAutoUpdateStatus(); checkUpdates(); }, 10000);
        } catch (err) {
          autoUpdateMsg = err?.message || "升级失败";
          autoUpdateMsgKind = "err-txt";
          toast(autoUpdateMsg, "attn");
        } finally {
          autoUpdateBusy = false;
          renderAutoUpdateCard({ keepInput: true });
        }
      }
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
      recheckPendingBuild?.();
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
        const cachedSet = panelCache?.get?.("settings");
        if (cachedSet?.settings) cachedSet.settings = { ...cachedSet.settings, roles: roleProfiles.map((r) => ({ ...r })) };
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
        recheckPendingBuild?.();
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
      else { $("#panel-body")._memSig = ""; recheckPendingBuild?.(); loadPanel("memory"); }
      return;
    }
    if (t.dataset.act === "mem-new-note" || t.dataset.act === "mem-cancel-new-note") {
      memCreatingNote = t.dataset.act === "mem-new-note";
      $("#panel-body")._memSig = "";
      if (memLastData) { $("#panel-body").innerHTML = memoryHTML(memLastData, memTab); enhanceSelects($("#panel-body")); }
      if (memCreatingNote) $("#mem-new-note-form input[name=slug]")?.focus();
      else recheckPendingBuild?.();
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
      else recheckPendingBuild?.();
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
      else { $("#panel-body")._memSig = ""; recheckPendingBuild?.(); loadPanel("memory"); }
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
    if (t.dataset.act === "lark-refresh") {
      if (larkRefreshing) return;
      larkRefreshing = true;
      renderLarkStatus();
      try {
        const l = await api("/api/super/lark?fresh");
        larkLastData = l;
      } catch (err) {
        toast(err.message || "检测 lark-cli 失败", "attn");
      } finally {
        larkRefreshing = false;
        renderLarkStatus();
      }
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
        if (f && typeof f._cleanSnap === "string") {
          f._cleanSnap = settingsFormSnapshot(f);
          f._userEdited = false;
          syncSettingsDirty(f);
        }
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
        ...(row.dataset.secret ? { secret: row.dataset.secret } : {}),
      })).filter((p) => p.source);
      try {
        await api("/api/super/settings", { body: { policies } });
        const cachedHooks = panelCache?.get?.("hooks");
        if (cachedHooks) {
          const nextCached = { ...cachedHooks, policies };
          panelCache.set("hooks", nextCached);
          panelCache.set("settings", nextCached);
        }
        const pol = $("#policies");
        if (pol && typeof hooksPoliciesSnapshot === "function") pol._cleanSnap = hooksPoliciesSnapshot(pol);
        toast("过滤规则已保存");
        recheckPendingBuild?.();
      } catch (err) { toast(err.message, "attn"); }
    }
  });


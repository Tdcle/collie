// Collie Top-Right Model Quota Popover Module (zero-build browser script).
// Manages multi-machine & multi-agent remaining quota collection, alert badge,
// and interactive popover rendering.
(() => {
  "use strict";

  function initQuotaUI(deps) {
    const { $, api, toast, esc, hhmm, osGlyph, GLYPHS, AGENT_LABEL, getHubs, tagged, quotaTarget, modelsFor } = deps;
    const quotaBtn = $("#quota-btn"), quotaPill = $("#quota-pill"), quotaDot = $("#quota-dot"), quotaPop = $("#quota-pop");
    let quotaData = { machines: [], updated_at: null };
    let quotaLoading = false, quotaFetchedAt = 0, quotaMachineTab = "all";
    let targetKey, target;

    function syncTarget(refreshDefault = false) {
      const t = quotaTarget();
      const key = JSON.stringify(t);
      if (key === targetKey && !(refreshDefault && t && !t.model)) return;
      targetKey = key;
      target = t && { ...t, kind: t.kind === "antigravity" ? "agy" : t.kind };
      renderQuotaBtn();
      renderQuotaPop();
      if (target && !target.model) {
        const pending = target;
        modelsFor(target.kind, target.machine).then(info => {
          if (target !== pending || !info.default) return;
          target.model = info.default;
          renderQuotaBtn();
          renderQuotaPop();
        });
      }
    }

    function currentQuota() {
      const machine = target && quotaData.machines.find(m => m.id === (target.machine || "hub"));
      const agent = machine?.agents?.find(a => a.kind === target.kind);
      const model = (target?.model || agent?.model || "").toLowerCase();
      const ids = agent?.summary_buckets || {};
      const word = model.split(/[^a-z0-9]+/).find(w => Object.hasOwn(ids, w));
      const id = ids[model] || ids[word] || ids["*"];
      const bucket = agent?.buckets?.find(b => b.id === id);
      return { machine, agent, bucket };
    }

    function formatResetEta(iso) {
      if (!iso) return "";
      const d = new Date(iso);
      if (isNaN(d)) return "";
      const diffMs = d - Date.now();
      if (diffMs <= 0) return "即将重置";
      const mins = Math.ceil(diffMs / 60000);
      if (mins < 60) return `${mins} 分钟后重置`;
      const hrs = Math.floor(mins / 60), remM = mins % 60;
      if (hrs < 24) return remM >= 10 && hrs < 6 ? `${hrs} 小时 ${remM} 分后重置` : `${hrs} 小时后重置`;
      const days = Math.floor(hrs / 24);
      if (days < 7) {
        const wk = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"][d.getDay()];
        return `${wk} ${hhmm(d)} 重置`;
      }
      return `${d.getMonth() + 1}/${d.getDate()} ${hhmm(d)} 重置`;
    }

    function pctTone(pct) {
      if (pct <= 12) return "danger";
      if (pct <= 30) return "warn";
      return "";
    }

    function renderQuotaBtn() {
      if (!quotaBtn || !quotaPill) return;
      const { machine, agent, bucket } = currentQuota();
      const exhausted = agent?.balance_ok === false || (!bucket && agent?.status === "exhausted");
      const value = bucket ? `${bucket.remaining_pct}%` : agent?.balance || (exhausted ? "不足" : "");
      const tone = exhausted ? "danger" : bucket ? pctTone(bucket.remaining_pct) : "";
      quotaPill.hidden = !value;
      quotaPill.textContent = value;
      quotaPill.className = "hq-pill" + (tone ? " " + tone : "");
      const otherIssue = quotaData.machines.some(m => m.online && m.agents?.some(a =>
        a !== agent && (a.status === "exhausted" || a.balance_ok === false)));
      if (quotaDot) quotaDot.hidden = !otherIssue;
      const details = [machine?.name, target?.model || AGENT_LABEL[target?.kind], bucket?.label,
        bucket ? "剩余 " + value : value || "配额待确认", agent?.stale || machine?.cached ? "缓存快照" : "",
        otherIssue ? "其他账户额度不足" : ""];
      quotaBtn.title = details.filter(Boolean).join(" · ") + "（点击查看各池详情）";
    }

    function positionQuotaPop() {
      if (!quotaPop || quotaPop.hidden || !quotaBtn) return;
      const r = quotaBtn.getBoundingClientRect();
      const popW = Math.min(432, innerWidth - 20);
      const left = Math.max(10, Math.min(innerWidth - popW - 10, r.right - popW));
      const top = Math.min(innerHeight - 120, Math.max(8, r.bottom + 8));
      quotaPop.style.left = `${left}px`;
      quotaPop.style.top = `${top}px`;
      quotaPop.style.maxHeight = `${Math.max(220, innerHeight - top - 14)}px`;
    }

    function renderQuotaPop() {
      if (!quotaPop || quotaPop.hidden) return;
      const ms = quotaData.machines || [];
      const selected = currentQuota().bucket;
      if (quotaMachineTab !== "all" && !ms.some((m) => (m.id || "hub") === quotaMachineTab)) {
        quotaMachineTab = "all";
      }
      const visible = quotaMachineTab === "all" ? ms : ms.filter((m) => (m.id || "hub") === quotaMachineTab);
      const updTxt = quotaLoading ? "正在刷新…" : quotaData.updated_at ? `${hhmm(quotaData.updated_at)} 更新` : "";

      const tabsHTML = ms.length > 1 ? `<div class="qp-tabs">
        <button type="button" class="qp-tab ${quotaMachineTab === "all" ? "on" : ""}" data-qtab="all">全部 (${ms.length})</button>
        ${ms.map((m) => {
          const mid = m.id || "hub";
          return `<button type="button" class="qp-tab ${quotaMachineTab === mid ? "on" : ""}" data-qtab="${esc(mid)}">${osGlyph(m.os, !!m.relay)}<span>${esc(m.name || mid)}</span></button>`;
        }).join("")}
      </div>` : "";

      const bodyHTML = !ms.length
        ? `<div class="qp-empty">${quotaLoading ? "正在读取各台电脑的模型剩余用量…" : "暂无已连接的电脑或可用 Agent"}</div>`
        : visible.map((m) => {
            const agents = m.agents || [];
            const stTxt = m.online ? "在线" : m.cached ? "离线 · 上次记录" : "离线";
            const agHTML = !agents.length
              ? `<div class="qp-agent is-muted"><div class="qp-a-head"><span class="qp-a-name">未检测到已安装的编码 Agent</span></div></div>`
              : agents.map((a) => {
                  const buckets = a.buckets || [];
                  const hasRich = buckets.length > 0 || !!a.balance || a.status === "exhausted" || a.status === "api_key";
                  const mutedCls = hasRich ? "" : " is-muted";
                  const planBadge = a.provider && a.plan && !["OpenAI", "Anthropic", "Google"].includes(a.provider)
                    ? `${a.provider} · ${a.plan}`
                    : (a.plan || (a.provider && a.status === "api_key" ? a.provider : ""));
                  const balCls = a.balance_ok === false || a.status === "exhausted" ? " bad" : "";
                  return `<div class="qp-agent${mutedCls}">
                    <div class="qp-a-head">
                      <span class="qp-a-ico">${GLYPHS[a.kind] || GLYPHS.agent}</span>
                      <span class="qp-a-name">${esc(AGENT_LABEL[a.kind] || a.kind)}</span>
                      ${planBadge ? `<span class="qp-badge">${esc(planBadge)}</span>` : ""}
                      ${a.stale ? `<span class="qp-badge" title="最近一次刷新暂失败，当前展示上次有效快照">缓存快照</span>` : ""}
                      ${a.reset_credits > 0 ? `<span class="qp-badge credit" title="拥有免费重置配额次数">可重置 ${a.reset_credits} 次</span>` : ""}
                      ${a.balance ? `<span class="qp-bal${balCls}">${esc(a.balance)}</span>` : ""}
                      ${!hasRich && a.note ? `<span class="qp-a-inline-note" title="${esc(a.note)}">${esc(a.note)}</span>` : ""}
                    </div>
                    ${buckets.length ? `<div class="qp-buckets">${buckets.map((b) => {
                      const rem = Math.max(0, Math.min(100, Number(b.remaining_pct) || 0));
                      const tone = pctTone(rem);
                      const eta = formatResetEta(b.resets_at);
                      const pctStr = Number.isInteger(rem) ? `${rem}%` : `${rem.toFixed(1)}%`;
                      return `<div class="qp-bucket">
                        <div class="qp-b-top">
                          <span class="qp-b-label" title="${esc(b.model || b.label)}">${esc(b.label)}${b === selected ? " · 当前模型" : ""}</span>
                          <span class="qp-b-meta">
                            ${eta ? `<span class="qp-b-reset">${esc(eta)}</span>` : ""}
                            <span class="qp-b-pct${tone ? " " + tone : ""}">剩余 ${pctStr}</span>
                          </span>
                        </div>
                        <div class="qp-track"><div class="qp-fill${tone ? " " + tone : ""}" style="width:${rem}%"></div></div>
                      </div>`;
                    }).join("")}</div>` : ""}
                    ${hasRich && (a.note || a.model) ? `<div class="qp-note${a.balance_ok === false || a.status === "exhausted" ? " bad" : ""}">
                      <span>${esc(a.note || "")}</span>
                      ${a.model && !(a.note || "").includes(a.model) ? `<span class="mono">${esc(a.model)}</span>` : ""}
                    </div>` : ""}
                  </div>`;
                }).join("");

            return `<section class="qp-machine">
              <header class="qp-m-head">
                <span class="qp-m-ico">${osGlyph(m.os, !!m.relay)}</span>
                <span class="qp-m-name">${esc(m.name || m.id || "本地电脑")}</span>
                <span class="qp-m-state"><span class="conn ${m.online ? "on" : "off"}"></span>${esc(stTxt)}</span>
              </header>
              <div class="qp-agents">${agHTML}</div>
            </section>`;
          }).join("");

      quotaPop.innerHTML = `<header class="qp-head">
        <div class="qp-head-left">
          <b>模型剩余用量</b>
          <span>按接入电脑与 Agent 实时汇总配额与余额（派活自动避开耗尽账户）</span>
        </div>
        <div class="qp-head-right">
          ${updTxt ? `<span class="qp-updated">${esc(updTxt)}</span>` : ""}
          <button type="button" class="qp-refresh${quotaLoading ? " spinning" : ""}" id="qp-refresh-btn" title="立即刷新实时配额">
            <svg viewBox="0 0 24 24"><path d="M21 12a9 9 0 0 1-15.4 6.4L3 16"/><path d="M3 21v-5h5"/><path d="M3 12a9 9 0 0 1 15.4-6.4L21 8"/><path d="M21 3v5h-5"/></svg>
          </button>
        </div>
      </header>
      ${tabsHTML}
      <div class="qp-body">${bodyHTML}</div>`;
      positionQuotaPop();
    }

    async function loadQuotas(fresh = false) {
      if (quotaLoading) return;
      quotaLoading = true;
      renderQuotaPop();
      try {
        const r = await api(`/api/quotas${fresh ? "?fresh=1" : ""}`);
        const list = [...(r.machines || [])];
        for (const h of (getHubs() || [])) {
          try {
            const hr = await api(`/api/quotas${fresh ? "?fresh=1" : ""}`, { hub: h });
            for (const hm of (hr.machines || [])) {
              list.push({ ...hm, id: tagged(hm.id === "hub" ? "" : hm.id, h.key), name: `${hm.name || h.name} (${h.name})` });
            }
          } catch {}
        }
        quotaData = { machines: list, updated_at: r.updated_at || new Date().toISOString() };
        quotaFetchedAt = Date.now();
        syncTarget(true);
        renderQuotaBtn();
      } catch (e) {
        if (fresh) toast(e.message, "attn");
      } finally {
        quotaLoading = false;
        renderQuotaPop();
      }
    }

    function toggleQuotaPop(open) {
      if (!quotaPop || !quotaBtn) return;
      const want = open ?? quotaPop.hidden;
      if (want && quotaPop.hidden) quotaPop._return = document.activeElement === document.body ? quotaBtn : document.activeElement;
      if (!want && !quotaPop.hidden && quotaPop.contains?.(document.activeElement)) {
        (quotaPop._return?.isConnected ? quotaPop._return : quotaBtn).focus?.({ preventScroll: true });
      }
      quotaPop.hidden = !want;
      quotaBtn.classList.toggle("active", want);
      quotaBtn.setAttribute("aria-expanded", String(want));
      if (want) {
        renderQuotaPop();
        if (!quotaFetchedAt || Date.now() - quotaFetchedAt > 30000) loadQuotas(false);
      }
    }

    quotaBtn?.addEventListener("click", (e) => {
      e.stopPropagation();
      toggleQuotaPop();
    });
    quotaPop?.addEventListener("click", (e) => {
      e.stopPropagation();
      const tab = e.target.closest("[data-qtab]")?.dataset.qtab;
      if (tab) {
        quotaMachineTab = tab;
        renderQuotaPop();
        return;
      }
      if (e.target.closest("#qp-refresh-btn")) {
        loadQuotas(true);
      }
    });
    document.addEventListener("click", (e) => {
      if (quotaPop && !quotaPop.hidden && !quotaPop.contains(e.target) && !quotaBtn?.contains(e.target)) {
        toggleQuotaPop(false);
      }
    });
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && quotaPop && !quotaPop.hidden) toggleQuotaPop(false);
    });
    addEventListener("resize", positionQuotaPop);

    return { loadQuotas, toggleQuotaPop, syncTarget };
  }

  window.CollieQuota = { initQuotaUI };
})();

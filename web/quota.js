// Collie Top-Right Model Quota Popover Module (zero-build browser script).
// Manages multi-machine & multi-agent remaining quota collection, alert badge,
// and interactive popover rendering.
(() => {
  "use strict";

  const NON_MERGE_STATUS = new Set(["unauthed", "error", "unsupported", "unavailable", "offline", "disabled", "missing"]);
  const RESET_JITTER_MS = 5000;

  const normQuotaText = (s) => String(s || "").trim().toLowerCase();
  const normQuotaKind = (k) => normQuotaText(k) === "antigravity" ? "agy" : normQuotaText(k);
  const accountLabel = (a) => typeof a?.account_label === "string" ? a.account_label.trim() : "";

  function validResetEntries(a) {
    const out = [];
    for (const b of (a?.buckets || [])) {
      if (!b?.resets_at) continue;
      const ms = Date.parse(b.resets_at);
      if (!Number.isFinite(ms)) continue;
      out.push({ id: normQuotaText(b.id), label: normQuotaText(b.label), ms });
    }
    return out;
  }

  function resetWindowsMatch(a, b) {
    const ra = validResetEntries(a);
    const rb = validResetEntries(b);
    if (!ra.length || !rb.length) return false;
    // Try matching by bucket id or label first; require at least one matched pair and zero mismatches.
    let matched = 0;
    for (const xa of ra) {
      const xb = (xa.id && rb.find((x) => x.id === xa.id)) || (xa.label && rb.find((x) => x.label === xa.label));
      if (!xb) continue;
      if (Math.abs(xa.ms - xb.ms) > RESET_JITTER_MS) return false;
      matched++;
    }
    if (matched > 0) return matched === Math.min(ra.length, rb.length);
    // Fallback when bucket ids/labels differ across machines: compare sorted timestamps if counts match.
    if (ra.length !== rb.length) return false;
    const sa = ra.map((x) => x.ms).sort((x, y) => x - y);
    const sb = rb.map((x) => x.ms).sort((x, y) => x - y);
    return sa.every((ms, i) => Math.abs(ms - sb[i]) <= RESET_JITTER_MS);
  }

  function isMergeableQuotaAgent(a) {
    if (!a) return false;
    const st = normQuotaText(a.status);
    if (NON_MERGE_STATUS.has(st)) return false;
    return st === "ok" || st === "exhausted" || st === "api_key" || Boolean((a.buckets && a.buckets.length) || a.balance);
  }

  function sameQuotaAccount(a, b) {
    if (!isMergeableQuotaAgent(a) || !isMergeableQuotaAgent(b)) return false;
    if (normQuotaKind(a.kind) !== normQuotaKind(b.kind)) return false;
    if (normQuotaText(a.provider) !== normQuotaText(b.provider)) return false;
    if (normQuotaText(a.plan) !== normQuotaText(b.plan)) return false;
    // scope.account is salted per process and cannot identify a cross-machine account.
    const idA = normQuotaText(accountLabel(a));
    const idB = normQuotaText(accountLabel(b));
    if (idA && idB) return idA === idB;
    return resetWindowsMatch(a, b);
  }

  function entryFreshnessRank(entry) {
    const online = entry.machine?.online ? 2 : 0;
    const fresh = entry.agent?.stale ? 0 : 1;
    const ts = Date.parse(entry.agent?.updated_at || entry.agent?.fetched_at || entry.machine?.updated_at || "") || 0;
    const rich = (entry.agent?.buckets?.length || 0) + (entry.agent?.balance ? 1 : 0);
    return [online + fresh, ts, rich];
  }

  function isNewerEntry(cand, cur) {
    const a = entryFreshnessRank(cand);
    const b = entryFreshnessRank(cur);
    for (let i = 0; i < a.length; i++) {
      if (a[i] !== b[i]) return a[i] > b[i];
    }
    return false;
  }

  function aggregateQuotaAccounts(machines) {
    const cards = [];
    const entries = [];
    for (const m of (machines || [])) {
      const mInfo = {
        id: m.id || "hub",
        name: m.name || m.id || "本地电脑",
        os: m.os || "",
        relay: !!m.relay,
        online: !!m.online,
        cached: !!m.cached,
      };
      for (const agent of (m.agents || [])) {
        entries.push({ machine: mInfo, agent, label: accountLabel(agent) });
      }
    }
    // Group known accounts first. A legacy node must never bridge two different
    // labels, even if it has the newest reading and both reset windows match.
    entries.sort((a, b) => Number(!!b.label) - Number(!!a.label));
    for (const entry of entries) {
      const { machine, agent, label } = entry;
      const mergeable = isMergeableQuotaAgent(agent);
      // Only named readings can attach another legacy node to a known account.
      // Otherwise repeated five-second jitter could drift beyond the window.
      const matches = mergeable ? cards.filter((c) => c.mergeable && (c.label
        ? c.entries.some((e) => e.label && sameQuotaAccount(e.agent, agent))
        : sameQuotaAccount(c.agent, agent))) : [];
      const hit = matches.length === 1 ? matches[0] : null;
      if (!hit) {
        cards.push({ mergeable, label, agent, best: entry, machines: [machine], entries: [entry] });
        continue;
      }
      if (!hit.machines.some((x) => x.id === machine.id)) hit.machines.push(machine);
      hit.entries.push(entry);
      if (isNewerEntry(entry, hit.best)) {
        hit.best = entry;
        hit.agent = agent;
      }
    }
    cards.sort((x, y) => Number(y.mergeable) - Number(x.mergeable));
    return cards;
  }

  function initQuotaUI(deps) {
    const { $, api, toast, esc, hhmm, GLYPHS, AGENT_LABEL, getHubs, tagged, quotaTarget, modelsFor, onOpen } = deps;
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
      if (hrs < 24) return remM > 0 ? `${hrs} 小时 ${remM} 分后重置` : `${hrs} 小时后重置`;
      const days = Math.floor(hrs / 24);
      if (days < 7) {
        const wk = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"][d.getDay()];
        return `${wk} ${hhmm(d)} 重置`;
      }
      return `${d.getMonth() + 1}/${d.getDate()} ${hhmm(d)} 重置`;
    }

    function formatResetEtaShort(iso) {
      if (!iso) return "";
      const d = new Date(iso);
      if (isNaN(d)) return "";
      const diffMs = d - Date.now();
      if (diffMs <= 0) return "即将";
      const mins = Math.ceil(diffMs / 60000);
      if (mins < 60) return `${mins}m`;
      const hrs = Math.floor(mins / 60), remM = mins % 60;
      if (hrs < 24) return remM > 0 ? `${hrs}h${remM}m` : `${hrs}h`;
      const days = Math.floor(hrs / 24);
      if (days < 7) {
        const wk = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"][d.getDay()];
        return `${wk} ${hhmm(d)}`;
      }
      return `${d.getMonth() + 1}/${d.getDate()} ${hhmm(d)}`;
    }

    function shortWindowToken(raw) {
      const s = String(raw || "").trim();
      if (!s) return "";
      if (/^5\s*h\s*\/\s*每周/i.test(s)) return "5h/周";
      if (/^5\s*小时/.test(s) || /^5h$/i.test(s)) return "5h";
      if (/^每周(额度|限额)?$/.test(s) || /^weekly$/i.test(s)) return "周";
      if (/^每日(额度|限额)?$/.test(s) || /^daily$/i.test(s)) return "日";
      let m = /^(\d+)\s*天(窗口|额度|限额)?$/.exec(s);
      if (m) return `${m[1]}天`;
      m = /^(\d+)\s*小时(窗口|额度|限额)?$/.exec(s);
      if (m) return `${m[1]}h`;
      m = /^(\d+)\s*分钟(窗口|额度|限额)?$/.exec(s);
      if (m) return `${m[1]}m`;
      if (s === "当前窗口") return "当前";
      return s.replace(/(窗口|额度|限额)$/, "").trim() || s;
    }

    function shortGroupPrefix(raw) {
      const s = String(raw || "").trim();
      if (!s) return "";
      const low = s.toLowerCase();
      if (low === "gemini" || low === "gemini models") return "Gemini";
      if (low === "claude / gpt" || low === "claude/gpt" || low === "claude and gpt models") return "Claude/GPT";
      if (low.includes("spark")) return "Spark";
      return s;
    }

    function shortBucketLabel(b, buckets) {
      const raw = String(b?.label || "").trim();
      if (!raw) return "当前";
      const sep = raw.indexOf(" · ");
      if (sep < 0) return shortWindowToken(raw);
      const grp = shortGroupPrefix(raw.slice(0, sep));
      const win = shortWindowToken(raw.slice(sep + 3));
      if (grp === "Claude/GPT") {
        const cgCount = (buckets || []).filter((x) => {
          const xl = String(x?.label || "");
          const xs = xl.indexOf(" · ");
          return xs >= 0 && shortGroupPrefix(xl.slice(0, xs)) === "Claude/GPT";
        }).length;
        if (cgCount <= 1) return "Claude/GPT";
      }
      return win ? `${grp} ${win}` : grp;
    }

    function pctTone(pct) {
      if (pct <= 12) return "danger";
      if (pct <= 30) return "warn";
      return "";
    }

    function renderQuotaBtn() {
      if (!quotaBtn) return;
      const { machine, agent, bucket } = currentQuota();
      const exhausted = agent?.balance_ok === false || (!bucket && agent?.status === "exhausted");
      const value = bucket ? `${bucket.remaining_pct}%` : agent?.balance || (exhausted ? "不足" : "");
      const tone = exhausted ? "danger" : bucket ? pctTone(bucket.remaining_pct) : "";
      if (quotaPill) {
        quotaPill.hidden = !value;
        quotaPill.textContent = value;
        quotaPill.className = "hq-pill" + (tone ? " " + tone : "");
      }
      const otherIssue = quotaData.machines.some(m => m.online && m.agents?.some(a =>
        a !== agent && (a.status === "exhausted" || a.balance_ok === false)));
      const anyDanger = tone === "danger" || otherIssue;
      const showDot = anyDanger || tone === "warn";
      if (quotaDot) {
        quotaDot.hidden = !showDot;
        quotaDot.className = "hq-dot" + (!anyDanger && tone === "warn" ? " warn" : "");
      }
      const details = [machine?.name, target?.model || AGENT_LABEL[target?.kind], bucket?.label,
        bucket ? "剩余 " + value : value || "配额待确认", agent?.stale || machine?.cached ? "缓存快照" : "",
        otherIssue ? "其他账户额度不足" : ""];
      quotaBtn.title = details.filter(Boolean).join(" · ") + "（点击查看各账号用量）";
    }

    function positionQuotaPop() {
      if (!quotaPop || quotaPop.hidden || !quotaBtn) return;
      const r = quotaBtn.getBoundingClientRect();
      const margin = innerWidth <= 760 ? 10 : 12;
      const popW = Math.min(392, innerWidth - margin * 2);
      const right = Math.max(margin, Math.min(innerWidth - popW - margin, innerWidth - r.right));
      const availAbove = Math.max(0, r.top - 16);
      const availBelow = Math.max(0, innerHeight - r.bottom - 16);
      quotaPop.style.left = "auto";
      quotaPop.style.right = `${right}px`;
      if (availBelow >= 180 || availBelow >= availAbove) {
        const top = Math.max(8, Math.min(r.bottom + 8, innerHeight - 120));
        quotaPop.style.bottom = "auto";
        quotaPop.style.top = `${top}px`;
        quotaPop.style.maxHeight = `${Math.min(640, Math.max(160, innerHeight - top - margin))}px`;
      } else {
        quotaPop.style.top = "auto";
        quotaPop.style.bottom = `${Math.max(8, innerHeight - r.top + 8)}px`;
        quotaPop.style.maxHeight = `${Math.min(640, Math.max(160, availAbove))}px`;
      }
    }

    function renderQuotaPop() {
      if (!quotaPop || quotaPop.hidden) return;
      const ms = quotaData.machines || [];
      const selected = currentQuota().bucket;
      if (quotaMachineTab !== "all" && !ms.some((m) => (m.id || "hub") === quotaMachineTab)) {
        quotaMachineTab = "all";
      }
      const allCards = aggregateQuotaAccounts(ms);
      const visibleCards = quotaMachineTab === "all"
        ? allCards
        : allCards.filter((c) => c.machines.some((m) => m.id === quotaMachineTab));
      const refreshTitle = quotaLoading
        ? "正在刷新实时配额…"
        : quotaData.updated_at
          ? `立即刷新实时配额（${hhmm(quotaData.updated_at)} 更新）`
          : "立即刷新实时配额";

      const tabsHTML = ms.length > 1 ? `<div class="qp-tabs">
        <button type="button" class="qp-tab ${quotaMachineTab === "all" ? "on" : ""}" data-qtab="all">全部(${allCards.length})</button>
        ${ms.map((m) => {
          const mid = m.id || "hub";
          const mLabel = m.name || mid;
          return `<button type="button" class="qp-tab ${quotaMachineTab === mid ? "on" : ""}" data-qtab="${esc(mid)}" title="${esc(mLabel)}">${esc(mLabel)}</button>`;
        }).join("")}
      </div>` : "";

      const bodyHTML = !ms.length
        ? `<div class="qp-empty">${quotaLoading ? "读取中…" : "暂无可用节点"}</div>`
        : !visibleCards.length
          ? `<div class="qp-empty">当前节点暂无用量记录</div>`
          : visibleCards.map((card) => {
              const a = card.agent;
              const buckets = a.buckets || [];
              const hasRich = buckets.length > 0 || !!a.balance || a.status === "exhausted" || a.status === "api_key";
              const mutedCls = hasRich ? "" : " is-muted";
              const planBadge = a.provider && a.plan && !["OpenAI", "Anthropic", "Google"].includes(a.provider)
                ? `${a.provider} · ${a.plan}`
                : (a.plan || (a.provider && a.status === "api_key" ? a.provider : ""));
              const balCls = a.balance_ok === false || a.status === "exhausted" ? " bad" : "";
              const headTitle = [AGENT_LABEL[a.kind] || a.kind, planBadge, a.model ? `模型 ${a.model}` : ""].filter(Boolean).join(" · ");
              const machinesHTML = `<span class="qp-acct-machines">${card.machines.map((m) =>
                `<span class="qp-m-chip${m.online ? "" : " is-off"}" title="${esc(m.name + (m.online ? " · 在线" : m.cached ? " · 离线（缓存）" : " · 离线"))}">${esc(m.name)}</span>`
              ).join("")}</span>`;
              const isSelectedBucket = (b) => b === selected || (selected && card.entries.some((en) => (en.agent?.buckets || []).includes(selected)) && b.id && selected.id && b.id === selected.id);
              const hasAnyReset = buckets.some((b) => Boolean(formatResetEtaShort(b.resets_at)));
              return `<section class="qp-account${mutedCls}">
                <div class="qp-agent${mutedCls}">
                  <div class="qp-a-head">
                    <span class="qp-a-ico" title="${esc(headTitle)}">${GLYPHS[a.kind] || GLYPHS.agent}</span>
                    <span class="qp-a-name" title="${esc(headTitle)}">${esc(AGENT_LABEL[a.kind] || a.kind)}</span>
                    ${planBadge ? `<span class="qp-plan" title="${esc(headTitle)}">${esc(planBadge)}</span>` : ""}
                    ${a.stale ? `<span class="qp-badge is-stale" title="最近一次刷新暂失败，当前展示上次有效快照">缓存</span>` : ""}
                    ${a.reset_credits > 0 ? `<span class="qp-badge credit" title="拥有免费重置配额次数">×${a.reset_credits}</span>` : ""}
                    ${a.balance ? `<span class="qp-bal${balCls}">${esc(a.balance)}</span>` : ""}
                    ${card.label ? `<span class="qp-account-label" title="${esc(card.label)}">${esc(card.label)}</span>` : ""}
                    ${machinesHTML}
                  </div>
                  ${buckets.length ? `<div class="qp-buckets${hasAnyReset ? "" : " no-reset"}">${buckets.map((b) => {
                    const rem = Math.max(0, Math.min(100, Number(b.remaining_pct) || 0));
                    const tone = pctTone(rem);
                    const shortEta = formatResetEtaShort(b.resets_at);
                    const fullEta = formatResetEta(b.resets_at);
                    const pctStr = Number.isInteger(rem) ? `${rem}%` : `${rem.toFixed(1)}%`;
                    const shortLabel = shortBucketLabel(b, buckets);
                    const cur = isSelectedBucket(b);
                    const bucketTitle = [b.label, b.model && b.model !== b.label ? `(${b.model})` : "", cur ? "当前模型" : "", `剩余 ${pctStr}`, fullEta].filter(Boolean).join(" · ");
                    return `<div class="qp-bucket${cur ? " is-current" : ""}" title="${esc(bucketTitle)}">
                      <span class="qp-b-label">${esc(shortLabel)}</span>
                      <div class="qp-track"><div class="qp-fill${tone ? " " + tone : ""}" style="width:${rem}%"></div></div>
                      <span class="qp-b-pct${tone ? " " + tone : ""}">${pctStr}</span>
                      ${hasAnyReset ? `<span class="qp-b-reset">${esc(shortEta)}</span>` : ""}
                    </div>`;
                  }).join("")}</div>` : ""}
                  ${a.note ? `<div class="qp-note${hasRich && (a.balance_ok === false || a.status === "exhausted") ? " bad" : ""}">${esc(a.note)}</div>` : ""}
                </div>
              </section>`;
            }).join("");

      quotaPop.innerHTML = `<header class="qp-head" aria-label="模型剩余用量">
        <b class="qp-title" title="模型剩余用量（按账号自动去重汇总）">用量</b>
        ${tabsHTML}
        <button type="button" class="qp-refresh${quotaLoading ? " spinning" : ""}" id="qp-refresh-btn" aria-label="刷新用量" title="${esc(refreshTitle)}">
          <svg viewBox="0 0 24 24"><path d="M21 12a9 9 0 0 1-15.4 6.4L3 16"/><path d="M3 21v-5h5"/><path d="M3 12a9 9 0 0 1 15.4-6.4L21 8"/><path d="M21 3v5h-5"/></svg>
        </button>
      </header>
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
        onOpen?.();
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

  window.CollieQuota = { initQuotaUI, aggregateQuotaAccounts, sameQuotaAccount };
})();

  // ───────────────────────────── GitHub PAT Card & Project Repository Page (#/project/<id>)
  const BRANCH_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="6" r="2.5"/><circle cx="6" cy="18" r="2.5"/><path d="M6 8.5v7M18 8.5c0 4-6 4-12 7"/></svg>';
  const GH_ICO = '<svg viewBox="0 0 24 24" fill="currentColor" stroke="none" aria-hidden="true"><path d="M12 2C6.48 2 2 6.58 2 12.26c0 4.54 2.87 8.39 6.84 9.75.5.09.68-.22.68-.49 0-.24-.01-.88-.01-1.72-2.78.62-3.37-1.37-3.37-1.37-.45-1.18-1.11-1.49-1.11-1.49-.91-.64.07-.63.07-.63 1 .07 1.53 1.05 1.53 1.05.89 1.56 2.34 1.11 2.91.85.09-.66.35-1.11.63-1.37-2.22-.26-4.56-1.14-4.56-5.07 0-1.12.39-2.03 1.03-2.75-.1-.26-.45-1.3.1-2.71 0 0 .84-.28 2.75 1.05A9.38 9.38 0 0 1 12 6.84c.85 0 1.71.12 2.51.35 1.91-1.33 2.75-1.05 2.75-1.05.55 1.41.2 2.45.1 2.71.64.72 1.03 1.63 1.03 2.75 0 3.94-2.34 4.81-4.57 5.06.36.32.68.94.68 1.9 0 1.37-.01 2.47-.01 2.81 0 .27.18.59.69.49A10.27 10.27 0 0 0 22 12.26C22 6.58 17.52 2 12 2Z"/></svg>';
  const GH_REFRESH_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.34-5.66L20 8.7M20 4v4.7h-4.7"/></svg>';
  const GH_EXT_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 17L17 7M9 7h8v8"/></svg>';

  const GITHUB_ERROR_TEXT = {
    invalid_request: "请求参数无效，请检查后重试。",
    invalid_branch: "分支名不合法，请避免空格、.. 或特殊字符。",
    invalid_repo: "仓库格式无效，请使用 owner/repo（如 Tdcle/collie）。",
    invalid_token: "GitHub Token 无效、已过期或权限不足。",
    token_required: "尚未配置 GitHub PAT，请先前往「设置 → Collie 全局配置」配置。",
    not_git_repo: "当前项目目录不是有效的 Git 仓库。",
    github_forbidden: "GitHub 拒绝访问该资源，请检查 Token 权限或仓库可见性。",
    project_not_found: "找不到该项目，可能已被移除。",
    remote_not_found: "未检测到匹配的 Git remote（如 origin）。",
    github_not_found: "GitHub 上未找到该仓库、PR 或 Issue。",
    branch_not_found: "目标分支不存在，已刷新分支列表。",
    repo_id_mismatch: "绑定仓库 ID 与远端不一致，请核对后重新绑定。",
    repo_unbound: "当前项目尚未绑定 GitHub 仓库。",
    repo_renamed: "GitHub 仓库可能已重命名或转移，请点击「刷新仓库名」。",
    project_changed: "项目机器或目录已变更，请重新加载仓库页面。",
    workspace_busy: "工作区正被运行中的任务占用，请等待当前任务结束后再操作分支。",
    head_changed: "本地 HEAD 已发生变化，已自动刷新最新状态，请确认后重新操作。",
    dirty_worktree: "工作区存在未提交改动，已禁止切换或新建分支。",
    node_upgrade_required: "该电脑上的 Collie 节点版本过旧，请升级节点后再操作分支。",
    branch_exists: "同名分支已存在，请换一个分支名。",
    client_id_conflict: "派发请求标识冲突，请重新点击确认派发。",
    rate_limited: "GitHub API 调用频率受限，请稍后再试。",
    proxy_error: "Hub 访问 GitHub 代理失败，请检查代理配置。",
    github_unreachable: "无法连接 GitHub API，请检查网络或代理。",
    github_response: "GitHub API 返回异常响应，请稍后重试。",
    git_failed: "本地 Git 命令执行失败，请检查仓库状态。",
    machine_offline: "项目所在电脑当前离线，分支操作暂不可用（PR/Issue 仍可浏览）。",
    secret_unavailable: "Hub 凭据存储当前不可用，请检查服务端密钥环境。",
    storage_error: "Hub 存储写入失败，请稍后重试。",
  };

  function githubErrorText(code, fallback = "") {
    const key = String(code || "").trim();
    if (key && GITHUB_ERROR_TEXT[key]) return GITHUB_ERROR_TEXT[key];
    return fallback || (key ? `操作失败（${key}）` : "操作失败，请稍后重试。");
  }

  function safeGithubUrl(raw) {
    const s = String(raw || "").trim();
    if (!s) return "";
    try {
      const u = new URL(s);
      if (u.protocol === "https:" && (u.hostname === "github.com" || u.hostname === "www.github.com")) {
        return u.href;
      }
    } catch {}
    return "";
  }

  function genDispatchClientId() {
    if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
      const buf = new Uint8Array(16);
      crypto.getRandomValues(buf);
      return Array.from(buf, (b) => b.toString(16).padStart(2, "0")).join("");
    }
    let out = "";
    for (let i = 0; i < 32; i++) out += Math.floor(Math.random() * 16).toString(16);
    return out;
  }

  function ghErrCodeOf(err) {
    return String(err?.error_code || err?.data?.error_code || err?.code || "").trim();
  }

  function ghStatusBadge(st) {
    if (!st) return { cls: "is-muted", text: "读取中…" };
    if (!st.configured) return { cls: "is-muted", text: "未配置" };
    if (st.ok) return { cls: "is-ok", text: st.login ? `已连接 · @${st.login}` : "已连接" };
    if (st.error_code) return { cls: "is-err", text: "连接异常" };
    return { cls: "is-muted", text: "已保存（待测试）" };
  }

  // ───────────────────────────── GitHub PAT independent card (#/settings -> Collie)
  let ghPatState = null;
  let ghPatBusy = false;
  let ghPatMsg = "";
  let ghPatMsgKind = "";

  function githubPatCardInnerHTML() {
    const st = ghPatState;
    const badge = ghStatusBadge(st);
    const metaParts = [];
    if (st?.configured && st.masked) metaParts.push(`凭据 ${st.masked}`);
    if (st?.login) metaParts.push(`账号 @${st.login}`);
    if (st?.tested_at) metaParts.push(`上次检验 ${fullTime(st.tested_at)}`);
    const statusErr = st?.error_code ? githubErrorText(st.error_code) : "";
    const msgText = ghPatMsg || statusErr;
    const msgCls = ghPatMsg ? ghPatMsgKind : (statusErr ? "err-txt" : "muted");
    const hasToken = Boolean(st?.configured);
    return `<header class="set-card-head gh-pat-head">
        <span class="set-h-ico">${GH_ICO}</span>
        <h4>GitHub PAT</h4>
        <span class="set-instant-badge">即时保存</span>
        <span class="gh-pill ${badge.cls}" id="gh-pat-badge">${esc(badge.text)}</span>
      </header>
      <p class="gh-pat-desc muted">仅保存在 Hub 服务端用于读取 PR / Issue 与 CI 状态；页面不会回显明文 Token。${metaParts.length ? ` <span class="mono">${esc(metaParts.join(" · "))}</span>` : ""}</p>
      <form class="gh-pat-form" id="gh-pat-form" autocomplete="off">
        <label class="gh-pat-label">
          <span>Personal Access Token</span>
          <input id="gh-pat-input" name="github_token" type="password" autocomplete="new-password" spellcheck="false" placeholder="${hasToken ? "已保存（如需更换请先清除或输入新 Token）" : "github_pat_… 或 ghp_…"}" ${ghPatBusy ? "disabled" : ""}>
        </label>
        <div class="gh-pat-acts">
          <button type="submit" class="btn small primary" id="gh-pat-save" ${ghPatBusy ? "disabled" : ""}>${ghPatBusy ? "处理中…" : "保存并测试"}</button>
          <button type="button" class="btn small" data-gh-pat="test" ${!hasToken || ghPatBusy ? "disabled" : ""}>测试连接</button>
          <button type="button" class="btn small danger-ghost" data-gh-pat="clear" ${!hasToken || ghPatBusy ? "disabled" : ""}>清除</button>
        </div>
      </form>
      <small class="gh-pat-msg ${esc(msgCls)}" id="gh-pat-msg" ${msgText ? "" : "hidden"}>${esc(msgText)}</small>`;
  }

  function renderGithubPatCard({ clearInput = false } = {}) {
    const sec = $("#github-pat-sec");
    if (!sec) return;
    const prevInput = $("#gh-pat-input", sec);
    const keepVal = clearInput ? "" : (prevInput ? prevInput.value : "");
    const keepFocus = typeof document !== "undefined" && document.activeElement === prevInput;
    sec.innerHTML = githubPatCardInnerHTML();
    const nextInput = $("#gh-pat-input", sec);
    if (nextInput) nextInput.value = keepVal;
    if (nextInput && keepFocus && !nextInput.disabled) nextInput.focus?.();
  }

  function focusGithubPatCard() {
    const sec = $("#github-pat-sec");
    if (!sec) return;
    sec.classList?.add("is-focus");
    sec.scrollIntoView?.({ block: "center", behavior: "smooth" });
    const inp = $("#gh-pat-input", sec);
    if (inp && !inp.disabled) inp.focus?.();
    setTimeout(() => sec.classList?.remove("is-focus"), 2400);
  }

  async function loadGithubPatStatus(req = null) {
    try {
      const st = await api("/api/github/status", req?.controller ? { signal: req.controller.signal } : {});
      if (req && typeof req.current === "function" && !req.current()) return;
      ghPatState = st;
      if (st?.configured && st.ok) {
        ghPatMsg = "";
        ghPatMsgKind = "";
      }
      renderGithubPatCard();
    } catch (err) {
      if (req && typeof req.current === "function" && !req.current()) return;
      const code = ghErrCodeOf(err);
      ghPatState = err?.data && typeof err.data.configured === "boolean" ? err.data : { configured: false, ok: false, error_code: code };
      ghPatMsg = githubErrorText(code, err?.message);
      ghPatMsgKind = "err-txt";
      renderGithubPatCard();
    }
  }

  // ───────────────────────────── Project Repository Page (#/project/<id>)
  const projRepoCache = new Map(); // projId -> state object
  const dispatchClientIds = new Map(); // `${projId}:${kind}:${number}` -> 32-hex client_id

  function emptyProjRepoState(projId) {
    return {
      projId,
      git: null,
      gitLoading: false,
      gitErrCode: "",
      gitErrMsg: "",
      gitBusy: false,
      createOpen: false,
      createName: "",
      createErr: "",
      tab: "pulls",      // "pulls" | "issues"
      filter: "open",    // "open" | "closed"
      search: "",
      page: 1,
      hasNext: false,
      items: [],
      itemsLoading: false,
      itemsErrCode: "",
      itemsErrMsg: "",
      expandedKey: "",   // `${tab}:${number}`
      details: {},       // `${tab}:${number}` -> { loading, data, errCode, errMsg }
      bindOpen: false,
      bindInput: "",
      bindBusy: false,
      bindErr: "",
      dispatchBusyKey: "",
    };
  }

  function getProjRepoState(projId) {
    let st = projRepoCache.get(projId);
    if (!st) {
      st = emptyProjRepoState(projId);
      projRepoCache.set(projId, st);
    }
    return st;
  }

  function projectById(projId) {
    return (state.projects || []).find((p) => p.id === projId) || null;
  }

  function updateProjectInState(updated) {
    if (!updated?.id) return;
    const patchList = (list) => Array.isArray(list)
      ? list.map((p) => (p.id === updated.id ? { ...p, ...updated } : p))
      : list;
    if (localState?.projects) localState = { ...localState, projects: patchList(localState.projects) };
    state = { ...state, projects: patchList(state.projects) };
    renderSide();
  }

  function repoDetectedRemote(git) {
    const rem = git?.remotes;
    if (!rem || typeof rem !== "object") return null;
    if (rem.origin) return { name: "origin", repo: String(rem.origin) };
    const keys = Object.keys(rem);
    for (const k of keys) {
      if (rem[k]) return { name: k, repo: String(rem[k]) };
    }
    return null;
  }

  function repoBranchCardHTML(proj, st) {
    const mOnline = extOnline({ machine: proj.machine });
    const g = st.git;
    const offline = !mOnline || st.gitErrCode === "machine_offline";
    const nonGit = st.gitErrCode === "not_git_repo";
    const needUpgrade = st.gitErrCode === "node_upgrade_required";
    const dirty = Boolean(g?.dirty);
    const noCommits = Boolean(g && !g.head);
    const detached = Boolean(g && g.head && !g.branch);
    const writesDisabled = st.gitBusy || st.gitLoading || offline || nonGit || needUpgrade || !g || dirty || noCommits;
    const branchLabel = g ? (g.branch || (detached ? `游离 HEAD · ${g.head.slice(0, 7)}` : "无提交")) : (st.gitLoading ? "读取中…" : "不可用");
    const branches = Array.isArray(g?.branches) ? g.branches : [];
    const selOptions = branches.length
      ? branches.map((b) => `<option value="${esc(b)}" ${b === g?.branch ? "selected" : ""}>${esc(b)}</option>`).join("")
      : `<option value="">${esc(branchLabel)}</option>`;
    const badgeHTML = g
      ? `<span class="gh-pill ${dirty ? "is-attn" : "is-ok"}">${dirty ? "有未提交改动" : "工作区干净"}</span>`
      : offline
        ? `<span class="gh-pill is-muted">电脑离线</span>`
        : nonGit
          ? `<span class="gh-pill is-muted">非 Git 目录</span>`
          : needUpgrade
            ? `<span class="gh-pill is-attn">需升级节点</span>`
            : "";
    const bannerCode = st.gitErrCode;
    const bannerText = st.gitErrMsg || (bannerCode ? githubErrorText(bannerCode) : "")
      || (dirty ? "当前工作区有未提交改动，已禁止切换或新建分支。" : "")
      || (noCommits ? "仓库尚无提交记录，暂无法切换或新建分支。" : "");
    const bannerTone = offline || nonGit ? "is-muted" : (dirty || needUpgrade || bannerCode === "head_changed" || bannerCode === "workspace_busy" ? "is-attn" : bannerCode ? "is-err" : "");
    const createFormHTML = st.createOpen
      ? `<form class="gh-branch-create" id="gh-branch-create-form" autocomplete="off">
          <input id="gh-branch-new-name" name="branch_name" type="text" placeholder="输入新分支名（例如 feat/github-ui）" value="${esc(st.createName)}" ${writesDisabled ? "disabled" : ""}>
          <button type="submit" class="btn small primary" ${writesDisabled ? "disabled" : ""}>${st.gitBusy ? "创建中…" : "创建并切换"}</button>
          <button type="button" class="btn small ghost" data-gh-act="create-cancel" ${st.gitBusy ? "disabled" : ""}>取消</button>
          ${st.createErr ? `<div class="gh-inline-err">${esc(st.createErr)}</div>` : ""}
        </form>`
      : "";
    return `<section class="card gh-card gh-branch-card${offline ? " is-offline" : ""}" id="gh-branch-card">
      <div class="gh-branch-row">
        <div class="gh-branch-meta">
          <span class="gh-ico">${BRANCH_ICO}</span>
          <span class="gh-branch-name mono" id="gh-cur-branch" title="${esc(g?.head || "")}">${esc(branchLabel)}</span>
          ${g?.head ? `<span class="gh-head-sha mono">${esc(g.head.slice(0, 7))}</span>` : ""}
          ${badgeHTML}
        </div>
        <div class="gh-branch-acts">
          <select id="gh-branch-sel" data-pick="gh-br" data-title="切换本地分支" ${writesDisabled || branches.length < 1 ? "disabled" : ""}>${selOptions}</select>
          <button type="button" class="btn small" data-gh-act="create-toggle" ${writesDisabled ? "disabled" : ""}>+ 新建</button>
          <button type="button" class="icon-btn gh-ico-btn" data-gh-act="git-refresh" title="刷新分支状态" aria-label="刷新分支状态" ${st.gitLoading || st.gitBusy ? "disabled" : ""}>${GH_REFRESH_ICO}</button>
        </div>
      </div>
      ${bannerText ? `<div class="gh-banner ${bannerTone}" id="gh-branch-banner">${esc(bannerText)}</div>` : ""}
      ${createFormHTML}
    </section>`;
  }

  function ghCIInfo(ci) {
    if (!ci || typeof ci !== "object") return null;
    const errs = ci.errors && typeof ci.errors === "object" ? Object.entries(ci.errors).filter(([, v]) => v) : [];
    const hasErr = errs.length > 0;
    const rawState = String(ci.state || "none").toLowerCase();
    const state = rawState === "failure" ? "failure"
      : (rawState === "unknown" || hasErr) ? "unknown"
      : rawState === "pending" ? "pending"
      : rawState === "success" ? "success"
      : "none";
    const meta = {
      failure: { cls: "is-err", label: "CI 失败" },
      unknown: { cls: "is-attn", label: "CI 状态未知" },
      pending: { cls: "is-signal", label: "CI 运行中" },
      success: { cls: "is-ok", label: "CI 通过" },
      none: { cls: "is-muted", label: "无 CI" },
    }[state];
    const srcParts = [];
    if (ci.sources && typeof ci.sources === "object") {
      for (const [k, v] of Object.entries(ci.sources)) {
        if (v) srcParts.push(`${k}: ${v}`);
      }
    }
    const errText = errs.map(([k, v]) => `${k}: ${githubErrorText(v, v)}`).join("；");
    return { state, hasErr, cls: meta.cls, label: meta.label, srcText: srcParts.join(" · "), errText };
  }

  function ghItemStatePill(item) {
    const s = String(item?.state || "open").toLowerCase();
    if (s === "merged" || item?.merged_at) return `<span class="gh-pill is-signal">已合并</span>`;
    if (s === "closed") return `<span class="gh-pill is-muted">已关闭</span>`;
    if (item?.draft) return `<span class="gh-pill is-muted">草稿</span>`;
    return `<span class="gh-pill is-ok">Open</span>`;
  }

  function ghItemDetailHTML(proj, st, item) {
    const key = `${st.tab}:${item.number}`;
    const det = st.details[key];
    if (!det || det.loading) {
      return `<div class="gh-acc-body"><div class="gh-empty-inline">正在读取详情…</div></div>`;
    }
    if (det.errCode || det.errMsg) {
      return `<div class="gh-acc-body">
        <div class="gh-banner is-err">${esc(det.errMsg || githubErrorText(det.errCode))}</div>
        <button type="button" class="btn small" data-gh-act="retry-detail" data-num="${item.number}">重试加载</button>
      </div>`;
    }
    const data = det.data || {};
    const fullItem = data.item || item;
    const isPR = st.tab === "pulls";
    const ci = isPR ? ghCIInfo(data.ci) : null;
    const ciFailed = ci?.state === "failure";
    const bodyText = String(fullItem.body || "").trim();
    const bodyHTML = bodyText ? `<div class="gh-md msg assistant">${md(bodyText)}</div>` : `<div class="gh-empty-inline">无正文说明</div>`;
    const comments = Array.isArray(data.comments) ? data.comments : [];
    const shownComments = comments.slice(-3);
    const hiddenComments = Math.max(0, comments.length - shownComments.length);
    const commentsErr = data.comments_error_code ? githubErrorText(data.comments_error_code) : "";
    const labels = Array.isArray(fullItem.labels) ? fullItem.labels : [];
    const extUrl = safeGithubUrl(fullItem.html_url);
    const branchMeta = isPR && (fullItem.head?.ref || fullItem.base?.ref)
      ? `<span class="gh-meta-chip mono">${esc(fullItem.head?.ref || "?")} → ${esc(fullItem.base?.ref || "?")}</span>`
      : "";
    const ciHTML = ci
      ? `<div class="gh-ci-box">
          <span class="gh-pill ${ci.cls}">${esc(ci.label)}</span>
          ${ci.srcText ? `<span class="gh-ci-src mono">${esc(ci.srcText)}</span>` : ""}
          ${ci.errText ? `<span class="gh-ci-err">${esc(ci.errText)}</span>` : ""}
        </div>`
      : "";
    const labelsHTML = labels.length
      ? `<div class="gh-labels">${labels.map((lb) => `<span class="gh-label">${esc(typeof lb === "string" ? lb : lb?.name || "")}</span>`).join("")}</div>`
      : "";
    const commentsHTML = `<div class="gh-comments">
      <div class="gh-comments-head">
        <span>最近评论${comments.length ? `（展示 ${shownComments.length} 条${hiddenComments || data.comments_has_next ? "，还有更多" : ""}）` : ""}</span>
        ${extUrl ? `<a class="gh-ext-link" href="${esc(extUrl)}" target="_blank" rel="noopener noreferrer">在 GitHub 查看${GH_EXT_ICO}</a>` : ""}
      </div>
      ${commentsErr ? `<div class="gh-banner is-attn">${esc(commentsErr)}</div>` : ""}
      ${shownComments.length
        ? shownComments.map((c) => `<div class="gh-comment">
            <div class="gh-comment-meta"><b>@${esc(c.user?.login || "unknown")}</b><span class="mono">${esc(c.created_at ? when(c.created_at) : "")}</span></div>
            <div class="gh-comment-body msg assistant">${md(c.body || "")}</div>
          </div>`).join("")
        : (!commentsErr ? `<div class="gh-empty-inline">暂无评论</div>` : "")}
    </div>`;
    const busy = st.dispatchBusyKey === key;
    const actionsHTML = isPR
      ? `<div class="gh-dispatch-bar">
          <button type="button" class="btn small ${ciFailed ? "gh-btn-ci-fail" : ""}" data-gh-dispatch="ci" data-kind="pull" data-num="${fullItem.number}" ${busy ? "disabled" : ""}>修 CI</button>
          <button type="button" class="btn small primary" data-gh-dispatch="handle" data-kind="pull" data-num="${fullItem.number}" ${busy ? "disabled" : ""}>交主脑处理</button>
          <button type="button" class="btn small" data-gh-dispatch="review" data-kind="pull" data-num="${fullItem.number}" ${busy ? "disabled" : ""}>查评审</button>
        </div>`
      : `<div class="gh-dispatch-bar">
          <button type="button" class="btn small" data-gh-dispatch="analyze" data-kind="issue" data-num="${fullItem.number}" ${busy ? "disabled" : ""}>交主脑分析</button>
          <button type="button" class="btn small primary" data-gh-dispatch="implement" data-kind="issue" data-num="${fullItem.number}" ${busy ? "disabled" : ""}>交主脑开干</button>
        </div>`;
    return `<div class="gh-acc-body">
      ${(branchMeta || labelsHTML) ? `<div class="gh-det-meta">${branchMeta}${labelsHTML}</div>` : ""}
      ${ciHTML}
      ${bodyHTML}
      ${commentsHTML}
      ${actionsHTML}
    </div>`;
  }

  function repoItemsCardHTML(proj, st) {
    const boundRepo = proj.github_repo || "";
    const detected = repoDetectedRemote(st.git);
    const detectedRemote = detected?.repo || "";
    const needToken = st.itemsErrCode === "token_required";
    const invalidToken = st.itemsErrCode === "invalid_token" || st.itemsErrCode === "github_forbidden";
    const renamed = st.itemsErrCode === "repo_renamed";
    const unbound = !boundRepo || st.itemsErrCode === "repo_unbound";

    const bindFormHTML = (unbound || st.bindOpen)
      ? `<form class="gh-bind-form" id="gh-bind-form" autocomplete="off">
          <input id="gh-bind-input" name="repo" type="text" placeholder="owner/repo（例如 Tdcle/collie）" value="${esc(st.bindInput || detectedRemote || boundRepo)}" ${st.bindBusy ? "disabled" : ""}>
          <button type="submit" class="btn small primary" ${st.bindBusy ? "disabled" : ""}>${st.bindBusy ? "绑定中…" : "绑定仓库"}</button>
          ${detected ? `<button type="button" class="btn small" data-gh-bind-remote="${esc(detected.name)}" ${st.bindBusy ? "disabled" : ""}>绑定 ${esc(detected.repo)}</button>` : ""}
          ${boundRepo ? `<button type="button" class="btn small ghost" data-gh-act="bind-cancel" ${st.bindBusy ? "disabled" : ""}>取消</button>` : ""}
          ${st.bindErr ? `<div class="gh-inline-err">${esc(st.bindErr)}</div>` : ""}
        </form>`
      : "";

    let bodyHTML = "";
    if (needToken) {
      bodyHTML = `<div class="gh-empty-state">
        <p>尚未配置 GitHub PAT，配置后即可浏览 PR / Issue 并一键派给主脑处理。</p>
        <a class="btn small primary" href="#/settings/collie?focus=github">前往配置 GitHub PAT</a>
      </div>`;
    } else if (invalidToken) {
      bodyHTML = `<div class="gh-empty-state">
        <p>${esc(githubErrorText(st.itemsErrCode, st.itemsErrMsg))}</p>
        <div class="gh-empty-acts">
          <a class="btn small primary" href="#/settings/collie?focus=github">检查 GitHub PAT</a>
          <button type="button" class="btn small" data-gh-act="items-refresh">重试</button>
        </div>
      </div>`;
    } else if (unbound) {
      const hint = st.gitErrCode === "not_git_repo"
        ? "当前目录不是 Git 仓库，可手动输入 owner/repo 绑定。"
        : detectedRemote
          ? `检测到远端仓库 ${detectedRemote}，一键绑定即可查看 PR / Issue。`
          : "当前目录未检测到 GitHub 远端，可手动输入 owner/repo 绑定。";
      bodyHTML = `<div class="gh-empty-state">
        <p>${esc(hint)}</p>
        ${bindFormHTML}
      </div>`;
    } else {
      const q = st.search.trim().toLowerCase();
      const allItems = Array.isArray(st.items) ? st.items : [];
      const filtered = q
        ? allItems.filter((it) => String(it.title || "").toLowerCase().includes(q)
          || `#${it.number}`.includes(q)
          || String(it.user?.login || "").toLowerCase().includes(q))
        : allItems;
      const errBanner = renamed
        ? `<div class="gh-banner is-attn"><span>${esc(githubErrorText("repo_renamed"))}</span><button type="button" class="btn small" data-gh-bind-refresh>刷新仓库名</button></div>`
        : (st.itemsErrCode || st.itemsErrMsg)
          ? `<div class="gh-banner is-err"><span>${esc(st.itemsErrMsg || githubErrorText(st.itemsErrCode))}</span><button type="button" class="btn small" data-gh-act="items-refresh">重试</button></div>`
          : "";
      const listHTML = st.itemsLoading && !allItems.length
        ? `<div class="gh-empty-inline">加载中…</div>`
        : filtered.length
          ? `<div class="gh-item-list">${filtered.map((it) => {
              const key = `${st.tab}:${it.number}`;
              const open = st.expandedKey === key;
              const detCi = st.tab === "pulls" ? ghCIInfo(st.details[key]?.data?.ci) : null;
              const ciChip = detCi && detCi.state !== "none" ? `<span class="gh-pill ${detCi.cls}">${esc(detCi.label)}</span>` : "";
              return `<div class="gh-item${open ? " is-open" : ""}" data-gh-row="${esc(key)}">
                <button type="button" class="gh-item-head" data-gh-item="${esc(it.number)}" aria-expanded="${open}">
                  <span class="gh-item-num mono">#${esc(it.number)}</span>
                  <span class="gh-item-title">${esc(it.title || "")}</span>
                  <span class="gh-item-meta">
                    ${ciChip}
                    ${ghItemStatePill(it)}
                    <span class="gh-item-author">${esc(it.user?.login ? "@" + it.user.login : "")}</span>
                    ${it.comments ? `<span class="gh-item-cmt mono">${esc(it.comments)} 评</span>` : ""}
                    <span class="gh-item-time mono">${esc(it.updated_at ? ago(it.updated_at) : "")}</span>
                  </span>
                </button>
                ${open ? ghItemDetailHTML(proj, st, it) : ""}
              </div>`;
            }).join("")}</div>`
          : `<div class="gh-empty-inline">${q ? "当前页没有匹配搜索词的条目。" : st.hasNext ? "本页都是已过滤条目，请点击「下一页」继续加载。" : "当前筛选下暂无记录。"}</div>`;
      const pagerHTML = (st.page > 1 || st.hasNext)
        ? `<div class="gh-pager">
            <button type="button" class="btn small" data-gh-act="page-prev" ${st.page <= 1 || st.itemsLoading ? "disabled" : ""}>上一页</button>
            <span class="mono muted">第 ${st.page} 页</span>
            <button type="button" class="btn small" data-gh-act="page-next" ${!st.hasNext || st.itemsLoading ? "disabled" : ""}>下一页</button>
          </div>`
        : "";
      bodyHTML = `${st.bindOpen ? bindFormHTML : ""}${errBanner}${listHTML}${pagerHTML}`;
    }

    return `<section class="card gh-card gh-items-card" id="gh-items-card">
      <div class="gh-items-bar">
        <div class="seg gh-seg" role="tablist" aria-label="PR 或 Issue">
          <button type="button" class="${st.tab === "pulls" ? "on" : ""}" data-gh-tab="pulls" role="tab" aria-selected="${st.tab === "pulls"}">PR</button>
          <button type="button" class="${st.tab === "issues" ? "on" : ""}" data-gh-tab="issues" role="tab" aria-selected="${st.tab === "issues"}">Issue</button>
        </div>
        <div class="seg gh-seg" role="tablist" aria-label="状态筛选">
          <button type="button" class="${st.filter === "open" ? "on" : ""}" data-gh-state="open" role="tab" aria-selected="${st.filter === "open"}">Open</button>
          <button type="button" class="${st.filter === "closed" ? "on" : ""}" data-gh-state="closed" role="tab" aria-selected="${st.filter === "closed"}">Closed</button>
        </div>
        <input type="search" class="gh-search" id="gh-search" placeholder="筛选标题、#编号或作者…" value="${esc(st.search)}" autocomplete="off" ${unbound ? "disabled" : ""}>
        <div class="gh-repo-acts">
          ${boundRepo ? `<span class="gh-repo-pill mono" title="已绑定仓库">${esc(boundRepo)}</span>
            <button type="button" class="btn small ghost" data-gh-bind-refresh title="按仓库 ID 刷新仓库名">刷新仓库</button>
            <button type="button" class="btn small ghost" data-gh-act="bind-toggle">换绑</button>
            <button type="button" class="btn small ghost danger-ghost" data-gh-unbind>解绑</button>` : ""}
          <button type="button" class="icon-btn gh-ico-btn" data-gh-act="items-refresh" title="刷新列表" aria-label="刷新列表" ${st.itemsLoading || unbound ? "disabled" : ""}>${GH_REFRESH_ICO}</button>
        </div>
      </div>
      ${bodyHTML}
    </section>`;
  }

  function renderProjectRepoDOM(projId) {
    if (view !== "project" || projectViewId !== projId) return;
    const body = $("#panel-body");
    if (!body) return;
    const proj = projectById(projId);
    if (!proj) {
      $("#panel-name").textContent = "项目仓库";
      $("#panel-sub").textContent = "";
      body.innerHTML = readStateHTML("empty", "找不到该项目，可能已被移除。");
      return;
    }
    const st = getProjRepoState(projId);
    $("#panel-name").textContent = proj.name || "项目仓库";
    $("#panel-sub").textContent = [machineName(proj.machine), tilde(proj.cwd), proj.github_repo].filter(Boolean).join(" · ");
    const prevSearch = $("#gh-search", body);
    const keepFocusSearch = prevSearch && document.activeElement === prevSearch;
    const keepSelStart = keepFocusSearch ? prevSearch.selectionStart : null;
    body.innerHTML = `<div class="gh-repo-page" data-proj-id="${esc(projId)}">
      ${repoBranchCardHTML(proj, st)}
      ${repoItemsCardHTML(proj, st)}
    </div>`;
    enhanceSelects(body);
    if (keepFocusSearch) {
      const nextSearch = $("#gh-search", body);
      if (nextSearch) {
        nextSearch.focus?.();
        if (typeof keepSelStart === "number") nextSearch.setSelectionRange?.(keepSelStart, keepSelStart);
      }
    }
  }

  async function fetchProjectGit(projId, req = null) {
    const st = getProjRepoState(projId);
    st.gitLoading = true;
    st.gitErrCode = "";
    st.gitErrMsg = "";
    renderProjectRepoDOM(projId);
    try {
      const data = await api(`/api/projects/${encodeURIComponent(projId)}/git`, req?.controller ? { signal: req.controller.signal } : {});
      if (req && typeof req.current === "function" && !req.current()) return;
      st.git = data;
      st.gitErrCode = "";
      st.gitErrMsg = "";
    } catch (err) {
      if (req && typeof req.current === "function" && !req.current()) return;
      const code = ghErrCodeOf(err);
      st.git = null;
      st.gitErrCode = code;
      st.gitErrMsg = githubErrorText(code, err?.message);
    } finally {
      st.gitLoading = false;
      renderProjectRepoDOM(projId);
    }
  }

  async function fetchProjectGithubItems(projId, req = null) {
    const proj = projectById(projId);
    const st = getProjRepoState(projId);
    if (!proj?.github_repo) {
      st.items = [];
      st.hasNext = false;
      st.itemsErrCode = "";
      st.itemsErrMsg = "";
      renderProjectRepoDOM(projId);
      return;
    }
    st.itemsLoading = true;
    st.itemsErrCode = "";
    st.itemsErrMsg = "";
    renderProjectRepoDOM(projId);
    try {
      const path = `/api/projects/${encodeURIComponent(projId)}/github/${st.tab}?state=${encodeURIComponent(st.filter)}&page=${st.page}&per_page=20`;
      const data = await api(path, req?.controller ? { signal: req.controller.signal } : {});
      if (req && typeof req.current === "function" && !req.current()) return;
      st.items = Array.isArray(data?.items) ? data.items : [];
      st.hasNext = Boolean(data?.has_next);
      st.itemsErrCode = "";
      st.itemsErrMsg = "";
    } catch (err) {
      if (req && typeof req.current === "function" && !req.current()) return;
      const code = ghErrCodeOf(err);
      st.itemsErrCode = code;
      st.itemsErrMsg = githubErrorText(code, err?.message);
      st.items = [];
      st.hasNext = false;
    } finally {
      st.itemsLoading = false;
      renderProjectRepoDOM(projId);
    }
  }

  async function fetchProjectGithubDetail(projId, kind, number) {
    const st = getProjRepoState(projId);
    const key = `${kind}:${number}`;
    st.details[key] = { loading: true, data: null, errCode: "", errMsg: "" };
    renderProjectRepoDOM(projId);
    try {
      const data = await api(`/api/projects/${encodeURIComponent(projId)}/github/${kind}/${encodeURIComponent(number)}`);
      st.details[key] = { loading: false, data, errCode: "", errMsg: "" };
    } catch (err) {
      const code = ghErrCodeOf(err);
      st.details[key] = { loading: false, data: null, errCode: code, errMsg: githubErrorText(code, err?.message) };
    }
    renderProjectRepoDOM(projId);
  }

  async function loadProjectRepoPanel(projId, req = null) {
    if (!projId) {
      renderProjectRepoDOM("");
      return;
    }
    const proj = projectById(projId);
    if (!proj) {
      renderProjectRepoDOM(projId);
      return;
    }
    renderProjectRepoDOM(projId);
    await Promise.all([
      fetchProjectGit(projId, req),
      fetchProjectGithubItems(projId, req),
    ]);
  }

  async function runGitBranchWrite(projId, action, name) {
    const st = getProjRepoState(projId);
    const expectedHead = st.git?.head || "";
    if (!expectedHead || st.git?.dirty || st.gitBusy) return;
    st.gitBusy = true;
    st.gitErrCode = "";
    st.gitErrMsg = "";
    if (action === "create") st.createErr = "";
    renderProjectRepoDOM(projId);
    try {
      const res = await api(`/api/projects/${encodeURIComponent(projId)}/git/${action}`, {
        method: "POST",
        body: { name, expected_head: expectedHead },
      });
      st.git = res;
      if (action === "create") {
        st.createOpen = false;
        st.createName = "";
        st.createErr = "";
      }
      toast(action === "create" ? `已创建并切换到 ${res.branch || name}` : `已切换到分支 ${res.branch || name}`);
    } catch (err) {
      const code = ghErrCodeOf(err);
      const msg = githubErrorText(code, err?.message);
      st.gitErrCode = code;
      st.gitErrMsg = msg;
      if (action === "create") st.createErr = msg;
      toast(msg, "attn");
      // Strictly read-only refresh on stale state; never auto-retry write operations!
      if (code === "head_changed" || code === "dirty_worktree" || code === "branch_not_found") {
        st.gitBusy = false;
        await fetchProjectGit(projId);
        st.gitErrCode = code;
        st.gitErrMsg = msg;
        renderProjectRepoDOM(projId);
        return;
      }
    } finally {
      st.gitBusy = false;
      renderProjectRepoDOM(projId);
    }
  }

  function dispatchLabelOf(action) {
    return {
      ci: "修 CI",
      handle: "交主脑处理",
      review: "查评审",
      analyze: "交主脑分析",
      implement: "交主脑开干",
    }[action] || "派发给主脑";
  }

  function confirmGithubDispatch(projId, kind, number, action) {
    const proj = projectById(projId);
    if (!proj) return;
    const st = getProjRepoState(projId);
    const label = dispatchLabelOf(action);
    const kindWord = kind === "pull" ? "PR" : "Issue";
    const rowKey = `${kind === "pull" ? "pulls" : "issues"}:${number}`;
    const dKey = `${projId}:${kind}:${number}`;
    const item = st.items.find((x) => Number(x.number) === Number(number));
    openConfirmDialog({
      title: `${label} · ${kindWord} #${number}`,
      message: `确认将 ${proj.github_repo || proj.name} 的 ${kindWord} #${number}${item?.title ? `「${item.title}」` : ""}派发给主脑？`,
      sub: "确认后将跳转到主对话查看进度，不会改动你当前的草稿输入框。",
      okText: "确认派发",
      cancelText: "取消",
      onConfirm: async () => {
        let clientId = dispatchClientIds.get(dKey);
        if (!clientId) {
          clientId = genDispatchClientId();
          dispatchClientIds.set(dKey, clientId);
        }
        st.dispatchBusyKey = rowKey;
        renderProjectRepoDOM(projId);
        try {
          await api(`/api/projects/${encodeURIComponent(projId)}/github/dispatch`, {
            method: "POST",
            body: { kind, number: Number(number), client_id: clientId },
          });
          dispatchClientIds.delete(dKey);
          toast(`已派发 ${kindWord} #${number} 给主脑`);
          location.hash = "#/collie";
        } catch (err) {
          const code = ghErrCodeOf(err);
          if (code === "client_id_conflict" || code === "invalid_request") {
            dispatchClientIds.delete(dKey);
          }
          toast(githubErrorText(code, err?.message), "attn");
        } finally {
          st.dispatchBusyKey = "";
          renderProjectRepoDOM(projId);
        }
      },
    });
  }

  // Delegated listeners on #panel-body for PAT card and Project Repository page
  $("#panel-body")?.addEventListener("submit", async (e) => {
    const f = e.target;
    if (f.id === "gh-pat-form") {
      e.preventDefault();
      if (ghPatBusy) return;
      const inp = $("#gh-pat-input", f);
      const token = String(inp?.value || "").trim();
      if (!token) {
        ghPatMsg = "请先输入 GitHub Personal Access Token。";
        ghPatMsgKind = "err-txt";
        renderGithubPatCard();
        $("#gh-pat-input")?.focus?.();
        return;
      }
      ghPatBusy = true;
      ghPatMsg = "正在保存并验证 Token…";
      ghPatMsgKind = "muted";
      renderGithubPatCard();
      let shouldClearInput = false;
      try {
        const res = await api("/api/github/token", { method: "PUT", body: { token } });
        ghPatState = res;
        ghPatMsg = res?.ok ? `已保存并验证通过${res.login ? `（@${res.login}）` : ""}` : githubErrorText(res?.error_code);
        ghPatMsgKind = res?.ok ? "ok-txt" : "err-txt";
        shouldClearInput = Boolean(res?.ok);
        toast(ghPatMsg, res?.ok ? "" : "attn");
      } catch (err) {
        const code = ghErrCodeOf(err);
        if (err?.data && typeof err.data.configured === "boolean") ghPatState = err.data;
        ghPatMsg = githubErrorText(code, err?.message);
        ghPatMsgKind = "err-txt";
        toast(ghPatMsg, "attn");
      } finally {
        ghPatBusy = false;
        renderGithubPatCard({ clearInput: shouldClearInput });
      }
      return;
    }
    if (f.id === "gh-branch-create-form" && view === "project" && projectViewId) {
      e.preventDefault();
      const inp = $("#gh-branch-new-name", f);
      const name = String(inp?.value || "").trim();
      const st = getProjRepoState(projectViewId);
      st.createName = name;
      if (!name) {
        st.createErr = "请输入新分支名。";
        renderProjectRepoDOM(projectViewId);
        return;
      }
      await runGitBranchWrite(projectViewId, "create", name);
      return;
    }
    if (f.id === "gh-bind-form" && view === "project" && projectViewId) {
      e.preventDefault();
      const st = getProjRepoState(projectViewId);
      const inp = $("#gh-bind-input", f);
      const repo = String(inp?.value || "").trim();
      st.bindInput = repo;
      if (!repo) {
        st.bindErr = "请输入 owner/repo 格式的仓库名。";
        renderProjectRepoDOM(projectViewId);
        return;
      }
      st.bindBusy = true;
      st.bindErr = "";
      renderProjectRepoDOM(projectViewId);
      try {
        const res = await api(`/api/projects/${encodeURIComponent(projectViewId)}/github/bind`, {
          method: "POST",
          body: { action: "bind", repo },
        });
        if (res?.project) updateProjectInState(res.project);
        st.bindOpen = false;
        st.bindInput = "";
        st.page = 1;
        st.expandedKey = "";
        toast(`已绑定仓库 ${res?.project?.github_repo || repo}`);
        await fetchProjectGithubItems(projectViewId);
      } catch (err) {
        st.bindErr = githubErrorText(ghErrCodeOf(err), err?.message);
        toast(st.bindErr, "attn");
      } finally {
        st.bindBusy = false;
        renderProjectRepoDOM(projectViewId);
      }
    }
  });

  $("#panel-body")?.addEventListener("change", (e) => {
    if (e.target?.id === "gh-branch-sel" && view === "project" && projectViewId) {
      const nextBranch = String(e.target.value || "").trim();
      const st = getProjRepoState(projectViewId);
      if (nextBranch && nextBranch !== st.git?.branch) {
        runGitBranchWrite(projectViewId, "switch", nextBranch);
      }
    }
  });

  $("#panel-body")?.addEventListener("input", (e) => {
    if (e.target?.id === "gh-search" && view === "project" && projectViewId) {
      const st = getProjRepoState(projectViewId);
      st.search = e.target.value;
      renderProjectRepoDOM(projectViewId);
    } else if (e.target?.id === "gh-branch-new-name" && view === "project" && projectViewId) {
      getProjRepoState(projectViewId).createName = e.target.value;
    } else if (e.target?.id === "gh-bind-input" && view === "project" && projectViewId) {
      getProjRepoState(projectViewId).bindInput = e.target.value;
    }
  });

  $("#panel-body")?.addEventListener("click", async (e) => {
    const patBtn = e.target.closest("[data-gh-pat]");
    if (patBtn) {
      const act = patBtn.dataset.ghPat;
      if (act === "test" && !ghPatBusy) {
        ghPatBusy = true;
        ghPatMsg = "正在测试 GitHub 连接…";
        ghPatMsgKind = "muted";
        renderGithubPatCard();
        try {
          const res = await api("/api/github/test", { method: "POST" });
          ghPatState = res;
          ghPatMsg = res?.ok ? `连接正常${res.login ? `（@${res.login}）` : ""}` : githubErrorText(res?.error_code);
          ghPatMsgKind = res?.ok ? "ok-txt" : "err-txt";
          toast(ghPatMsg, res?.ok ? "" : "attn");
        } catch (err) {
          if (err?.data && typeof err.data.configured === "boolean") ghPatState = err.data;
          ghPatMsg = githubErrorText(ghErrCodeOf(err), err?.message);
          ghPatMsgKind = "err-txt";
          toast(ghPatMsg, "attn");
        } finally {
          ghPatBusy = false;
          renderGithubPatCard();
        }
      } else if (act === "clear" && !ghPatBusy) {
        openConfirmDialog({
          title: "清除 GitHub PAT",
          message: "确认从 Hub 清除已保存的 GitHub Personal Access Token？",
          sub: "清除后将无法读取 PR / Issue 与 CI 状态，直到重新配置。",
          okText: "确认清除",
          cancelText: "取消",
          danger: true,
          onConfirm: async () => {
            ghPatBusy = true;
            renderGithubPatCard();
            let shouldClearInput = false;
            try {
              const res = await api("/api/github/token", { method: "DELETE" });
              ghPatState = res;
              ghPatMsg = "已清除 GitHub PAT";
              ghPatMsgKind = "muted";
              shouldClearInput = true;
              toast("已清除 GitHub PAT");
            } catch (err) {
              ghPatMsg = githubErrorText(ghErrCodeOf(err), err?.message);
              ghPatMsgKind = "err-txt";
              toast(ghPatMsg, "attn");
            } finally {
              ghPatBusy = false;
              renderGithubPatCard({ clearInput: shouldClearInput });
            }
          },
        });
      }
      return;
    }

    if (view !== "project" || !projectViewId) return;
    const projId = projectViewId;
    const st = getProjRepoState(projId);

    const tabBtn = e.target.closest("[data-gh-tab]");
    if (tabBtn) {
      const next = tabBtn.dataset.ghTab;
      if ((next === "pulls" || next === "issues") && next !== st.tab) {
        st.tab = next;
        st.page = 1;
        st.expandedKey = "";
        fetchProjectGithubItems(projId);
      }
      return;
    }
    const stateBtn = e.target.closest("[data-gh-state]");
    if (stateBtn) {
      const next = stateBtn.dataset.ghState;
      if ((next === "open" || next === "closed") && next !== st.filter) {
        st.filter = next;
        st.page = 1;
        st.expandedKey = "";
        fetchProjectGithubItems(projId);
      }
      return;
    }
    const itemBtn = e.target.closest("[data-gh-item]");
    if (itemBtn) {
      const num = Number(itemBtn.dataset.ghItem);
      const key = `${st.tab}:${num}`;
      if (st.expandedKey === key) {
        st.expandedKey = "";
        renderProjectRepoDOM(projId);
      } else {
        st.expandedKey = key;
        if (!st.details[key]?.data && !st.details[key]?.loading) {
          fetchProjectGithubDetail(projId, st.tab, num);
        } else {
          renderProjectRepoDOM(projId);
        }
      }
      return;
    }
    const dispBtn = e.target.closest("[data-gh-dispatch]");
    if (dispBtn) {
      confirmGithubDispatch(projId, dispBtn.dataset.kind, Number(dispBtn.dataset.num), dispBtn.dataset.ghDispatch);
      return;
    }
    const bindRemoteBtn = e.target.closest("[data-gh-bind-remote]");
    if (bindRemoteBtn) {
      st.bindBusy = true;
      st.bindErr = "";
      renderProjectRepoDOM(projId);
      try {
        const res = await api(`/api/projects/${encodeURIComponent(projId)}/github/bind`, {
          method: "POST",
          body: { action: "bind", remote: bindRemoteBtn.dataset.ghBindRemote || "origin" },
        });
        if (res?.project) updateProjectInState(res.project);
        st.bindOpen = false;
        st.page = 1;
        st.expandedKey = "";
        toast(`已绑定仓库 ${res?.project?.github_repo || ""}`);
        await fetchProjectGithubItems(projId);
      } catch (err) {
        st.bindErr = githubErrorText(ghErrCodeOf(err), err?.message);
        toast(st.bindErr, "attn");
      } finally {
        st.bindBusy = false;
        renderProjectRepoDOM(projId);
      }
      return;
    }
    if (e.target.closest("[data-gh-bind-refresh]")) {
      try {
        const res = await api(`/api/projects/${encodeURIComponent(projId)}/github/bind`, {
          method: "POST",
          body: { action: "refresh" },
        });
        if (res?.project) updateProjectInState(res.project);
        toast("已刷新仓库信息");
        await fetchProjectGithubItems(projId);
      } catch (err) {
        toast(githubErrorText(ghErrCodeOf(err), err?.message), "attn");
      }
      return;
    }
    if (e.target.closest("[data-gh-unbind]")) {
      const proj = projectById(projId);
      openConfirmDialog({
        title: "解绑 GitHub 仓库",
        message: `确认解除项目「${proj?.name || projId}」与 ${proj?.github_repo || "当前仓库"} 的绑定？`,
        sub: "不会影响本地 Git 分支或 GitHub 上的仓库。",
        okText: "确认解绑",
        cancelText: "取消",
        danger: true,
        onConfirm: async () => {
          try {
            const res = await api(`/api/projects/${encodeURIComponent(projId)}/github/bind`, {
              method: "POST",
              body: { action: "unbind" },
            });
            if (res?.project) updateProjectInState(res.project);
            st.items = [];
            st.hasNext = false;
            st.expandedKey = "";
            toast("已解绑 GitHub 仓库");
            renderProjectRepoDOM(projId);
          } catch (err) {
            toast(githubErrorText(ghErrCodeOf(err), err?.message), "attn");
          }
        },
      });
      return;
    }
    const actBtn = e.target.closest("[data-gh-act]");
    if (!actBtn) return;
    const act = actBtn.dataset.ghAct;
    if (act === "git-refresh") fetchProjectGit(projId);
    else if (act === "items-refresh") fetchProjectGithubItems(projId);
    else if (act === "create-toggle") {
      st.createOpen = !st.createOpen;
      st.createErr = "";
      renderProjectRepoDOM(projId);
      if (st.createOpen) $("#gh-branch-new-name")?.focus?.();
    } else if (act === "create-cancel") {
      st.createOpen = false;
      st.createErr = "";
      renderProjectRepoDOM(projId);
    } else if (act === "bind-toggle") {
      st.bindOpen = !st.bindOpen;
      st.bindErr = "";
      renderProjectRepoDOM(projId);
    } else if (act === "bind-cancel") {
      st.bindOpen = false;
      st.bindErr = "";
      renderProjectRepoDOM(projId);
    } else if (act === "page-prev" && st.page > 1) {
      st.page -= 1;
      st.expandedKey = "";
      fetchProjectGithubItems(projId);
    } else if (act === "page-next" && st.hasNext) {
      st.page += 1;
      st.expandedKey = "";
      fetchProjectGithubItems(projId);
    } else if (act === "retry-detail") {
      fetchProjectGithubDetail(projId, st.tab, Number(actBtn.dataset.num));
    }
  });

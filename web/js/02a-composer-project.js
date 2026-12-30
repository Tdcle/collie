  // ───────────────────────────── Shared GitHub helpers & Main Chat Project Capsule
  const BRANCH_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="6" r="2.5"/><circle cx="6" cy="18" r="2.5"/><path d="M6 8.5v7M18 8.5c0 4-6 4-12 7"/></svg>';
  const GH_ICO = '<svg class="ico-github" viewBox="0 0 24 24" fill="currentColor" stroke="none" aria-hidden="true"><path d="M12 2C6.48 2 2 6.58 2 12.26c0 4.54 2.87 8.39 6.84 9.75.5.09.68-.22.68-.49 0-.24-.01-.88-.01-1.72-2.78.62-3.37-1.37-3.37-1.37-.45-1.18-1.11-1.49-1.11-1.49-.91-.64.07-.63.07-.63 1 .07 1.53 1.05 1.53 1.05.89 1.56 2.34 1.11 2.91.85.09-.66.35-1.11.63-1.37-2.22-.26-4.56-1.14-4.56-5.07 0-1.12.39-2.03 1.03-2.75-.1-.26-.45-1.3.1-2.71 0 0 .84-.28 2.75 1.05A9.38 9.38 0 0 1 12 6.84c.85 0 1.71.12 2.51.35 1.91-1.33 2.75-1.05 2.75-1.05.55 1.41.2 2.45.1 2.71.64.72 1.03 1.63 1.03 2.75 0 3.94-2.34 4.81-4.57 5.06.36.32.68.94.68 1.9 0 1.37-.01 2.47-.01 2.81 0 .27.18.59.69.49A10.27 10.27 0 0 0 22 12.26C22 6.58 17.52 2 12 2Z"/></svg>';
  const GH_REFRESH_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 12a8 8 0 1 1-2.34-5.66L20 8.7M20 4v4.7h-4.7"/></svg>';
  const GH_EXT_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 17L17 7M9 7h8v8"/></svg>';
  const LOCK_ICO = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/></svg>';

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

  function projectById(projId) {
    return (state.projects || []).find((p) => p.id === projId) || null;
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

  function upsertProjectInList(list, updated) {
    if (!Array.isArray(list)) return [updated];
    let found = false;
    const next = list.map((p) => {
      if (p?.id === updated.id) {
        found = true;
        return { ...p, ...updated };
      }
      return p;
    });
    if (!found) next.push({ ...updated });
    return next;
  }

  function updateProjectInState(updated) {
    if (!updated?.id) return;
    const prev = projectById(updated.id);
    if (localState) localState = { ...localState, projects: upsertProjectInList(localState.projects, updated) };
    state = { ...state, projects: upsertProjectInList(state.projects, updated) };
    if (prev && (fromWireMachineId(prev.machine) !== fromWireMachineId(updated.machine)
      || normWorkspacePath(prev.cwd, prev.machine) !== normWorkspacePath(updated.cwd, updated.machine))) {
      cpBranchCache.delete("project:" + updated.id);
    }
    renderSide();
    syncComposerProjectUI?.();
  }

  // ───────────────────────────── Composer project state & persistence
  const COMPOSER_PROJECT_KEY = "composerProject";
  const GH_REPOS_PER_PAGE = 30;
  const GH_BRANCHES_PER_PAGE = 30;
  const CP_BRANCH_CACHE_TTL_MS = 30 * 1000;
  const CP_AUTO_STATE = Object.freeze({ type: "auto" });
  const cpBranchCache = new Map();
  const cpBranchReqSeqByKey = new Map();

  function nextBranchReqSeq(key) {
    const next = (cpBranchReqSeqByKey.get(key) || 0) + 1;
    cpBranchReqSeqByKey.set(key, next);
    return next;
  }

  function isCurrentBranchReqSeq(key, seq) {
    return (cpBranchReqSeqByKey.get(key) || 0) === seq;
  }

  function toWireMachineId(id) {
    const s = String(id || "").trim();
    return (!s || s === "local" || s === "hub") ? "hub" : s;
  }

  function fromWireMachineId(id) {
    const s = String(id || "").trim();
    return (s === "hub" || s === "local") ? "" : s;
  }

  function currentHubProjects() {
    return (state.projects || []).filter((p) => p && !p.hub && !String(p.id || "").includes("!"));
  }

  function currentHubMachines() {
    return (state.machines || []).filter((m) => m && !m.hub && !String(m.id || "").includes("!") && !isAgentlessHub(m));
  }

  function isCurrentHubMachineOnline(machineId) {
    const mId = fromWireMachineId(machineId);
    const all = (state.machines || []).filter((m) => m && !m.hub && !String(m.id || "").includes("!"));
    const m = all.find((x) => (x.id || "") === mId);
    if (!m) return !mId && state.ok !== false;
    return m.local ? m.online !== false : Boolean(m.online);
  }

  function normWorkspacePath(rawPath, machineId) {
    const mId = fromWireMachineId(machineId);
    let s = cleanPath(rawPath || "").trim();
    if (!s) return "";
    const m = (state.machines || []).find((x) => !x.hub && (x.id || "") === mId);
    const cachedHome = typeof treeMetaByMachine !== "undefined" ? (treeMetaByMachine?.get(mId)?.home || "") : "";
    const home = cleanPath(m?.home || cachedHome || "").replace(/\\/g, "/").replace(/\/+$/, "");
    let norm = s.replace(/\\/g, "/");
    if (home && (norm === "~" || norm.startsWith("~/"))) {
      norm = home + norm.slice(1);
    }
    if (norm.length > 1 && !/^[A-Za-z]:\/$/.test(norm)) norm = norm.replace(/\/+$/, "");
    const isWin = /^windows/i.test(m?.os || "") || /^[A-Za-z]:/.test(norm);
    return isWin ? norm.toLowerCase() : norm;
  }

  function findRegisteredProjectByWorkspace(machineId, cwd) {
    const mId = fromWireMachineId(machineId);
    const key = normWorkspacePath(cwd, mId);
    if (!key) return null;
    for (const p of currentHubProjects()) {
      if (fromWireMachineId(p.machine) !== mId) continue;
      if (normWorkspacePath(p.cwd, mId) === key) return p;
    }
    return null;
  }

  function loadStoredComposerProject() {
    const raw = store.get(COMPOSER_PROJECT_KEY, null);
    if (raw && typeof raw === "object" && raw.type === "project") {
      const pid = String(raw.project_id || "").trim();
      const branch = String(raw.branch || "").trim();
      if (pid && !pid.includes("!")) return { type: "project", project_id: pid, ...(branch ? { branch } : {}) };
    }
    return { ...CP_AUTO_STATE };
  }

  let composerProject = loadStoredComposerProject();
  let composerProjPillSig = "";

  function persistComposerProject(sel) {
    if (sel?.type === "project" && sel.project_id) {
      const branch = String(sel.branch || "").trim();
      store.set(COMPOSER_PROJECT_KEY, {
        type: "project",
        project_id: sel.project_id,
        ...(branch ? { branch } : {}),
      });
    } else {
      store.set(COMPOSER_PROJECT_KEY, null);
    }
  }

  function normalizeComposerProject(next) {
    if (!next || typeof next !== "object") return { ...CP_AUTO_STATE };
    const branch = String(next.branch || "").trim();
    if (next.type === "project") {
      const pid = String(next.project_id || "").trim();
      if (pid && !pid.includes("!")) return { type: "project", project_id: pid, ...(branch ? { branch } : {}) };
      return { ...CP_AUTO_STATE };
    }
    if (next.type === "temp_dir") {
      const cwd = String(next.cwd || "").trim();
      if (!cwd) return { ...CP_AUTO_STATE };
      return { type: "temp_dir", machine: fromWireMachineId(next.machine), cwd, ...(branch ? { branch } : {}) };
    }
    if (next.type === "github_repo") {
      const repo = String(next.github_repo || "").trim();
      if (!repo) return { ...CP_AUTO_STATE };
      const defaultBranch = String(next.default_branch || "").trim();
      return {
        type: "github_repo",
        github_repo: repo,
        ...(branch ? { branch } : {}),
        ...(defaultBranch ? { default_branch: defaultBranch } : {}),
      };
    }
    return { ...CP_AUTO_STATE };
  }

  function setComposerProject(next, { persist = true } = {}) {
    composerProject = normalizeComposerProject(next);
    if (persist) persistComposerProject(composerProject);
    composerProjPillSig = "";
    renderComposerProjectPill();
    if (typeof renderTarget === "function") renderTarget();
  }

  function setComposerBranch(nextBranch, { persist = true, refreshHeader = true } = {}) {
    if (composerProject.type === "auto") return;
    const branch = String(nextBranch || "").trim();
    if (String(composerProject.branch || "") === branch) return;
    if (branch) composerProject = { ...composerProject, branch };
    else {
      const copy = { ...composerProject };
      delete copy.branch;
      composerProject = copy;
    }
    if (persist) persistComposerProject(composerProject);
    composerProjPillSig = "";
    renderComposerProjectPill();
    if (refreshHeader) syncComposerDialogHeader();
  }

  function composerBranchKey(sel) {
    if (!sel || typeof sel !== "object") return "";
    if (sel.type === "project" && sel.project_id) return "project:" + sel.project_id;
    if (sel.type === "temp_dir" && sel.cwd) return "temp_dir:" + toWireMachineId(sel.machine) + ":" + sel.cwd;
    if (sel.type === "github_repo" && sel.github_repo) return "github_repo:" + String(sel.github_repo).toLowerCase();
    return "";
  }

  function mergeUniqueBranches(...lists) {
    const out = [];
    const seen = new Set();
    for (const list of lists) {
      const arr = Array.isArray(list) ? list : [list];
      for (const raw of arr) {
        const b = String(raw || "").trim();
        if (!b || seen.has(b)) continue;
        seen.add(b);
        out.push(b);
      }
    }
    return out;
  }

  function seedComposerBranchCache(sel, inspectData, { nonGit = false } = {}) {
    const key = composerBranchKey(sel);
    if (!key) return;
    if (nonGit) {
      cpBranchCache.set(key, {
        status: "non_git",
        branches: [],
        protectedSet: new Set(),
        current: "",
        dirty: false,
        page: 0,
        hasNext: false,
        loadingMore: false,
        errCode: "",
        errMsg: "",
        fetchedAt: Date.now(),
      });
      return;
    }
    if (!inspectData || !Array.isArray(inspectData.branches)) return;
    const current = String(inspectData.branch || "").trim();
    cpBranchCache.set(key, {
      status: "ready",
      branches: mergeUniqueBranches(current, inspectData.branches),
      protectedSet: new Set(),
      current,
      dirty: Boolean(inspectData.dirty),
      page: 1,
      hasNext: false,
      loadingMore: false,
      errCode: "",
      errMsg: "",
      fetchedAt: Date.now(),
    });
  }

  async function ensureGithubRepoBranches(fullName, { defaultBranch = "", force = false, appendPage = false, syncCurrent = false } = {}) {
    const repoName = String(fullName || "").trim();
    if (!repoName) return;
    const repoKey = repoName.toLowerCase();
    const key = "github_repo:" + repoKey;
    const prev = cpBranchCache.get(key) || null;
    const fallbackDefault = String(defaultBranch || prev?.current || "").trim();
    if (fallbackDefault && !cpDlgState.ghBranchByRepo.has(repoKey)) {
      cpDlgState.ghBranchByRepo.set(repoKey, fallbackDefault);
    }
    if (!force && !appendPage && prev?.status === "ready" && (Date.now() - (prev.fetchedAt || 0)) < CP_BRANCH_CACHE_TTL_MS) {
      if (!cpDlgState.ghBranchByRepo.has(repoKey)) {
        const initBranch = String(prev.current || prev.branches?.[0] || "").trim();
        if (initBranch) cpDlgState.ghBranchByRepo.set(repoKey, initBranch);
      }
      return;
    }
    if (appendPage && (!prev?.hasNext || prev.loadingMore)) return;

    const refreshDialogIfOpen = () => {
      if ($("#composer-proj-dlg")?.open) renderComposerProjectDialog();
    };
    const parts = repoName.split("/");
    if (parts.length !== 2 || !parts[0] || !parts[1]) {
      cpBranchCache.set(key, {
        status: "error",
        branches: [],
        protectedSet: new Set(),
        current: "",
        dirty: false,
        page: 0,
        hasNext: false,
        loadingMore: false,
        errCode: "invalid_repo",
        errMsg: githubErrorText("invalid_repo"),
        fetchedAt: Date.now(),
      });
      refreshDialogIfOpen();
      return;
    }

    const seq = nextBranchReqSeq(key);
    const page = appendPage ? ((prev?.page || 1) + 1) : 1;
    if (appendPage && prev) {
      cpBranchCache.set(key, { ...prev, loadingMore: true, errCode: "", errMsg: "" });
    } else {
      cpBranchCache.set(key, {
        status: "loading",
        branches: prev?.branches || [],
        protectedSet: prev?.protectedSet || new Set(),
        current: fallbackDefault,
        dirty: false,
        page: 0,
        hasNext: false,
        loadingMore: false,
        errCode: "",
        errMsg: "",
        fetchedAt: 0,
      });
    }
    refreshDialogIfOpen();

    try {
      const [owner, repo] = parts;
      const data = await api(`/api/github/repos/${encodeURIComponent(owner)}/${encodeURIComponent(repo)}/branches?page=${page}&per_page=${GH_BRANCHES_PER_PAGE}`);
      if (!isCurrentBranchReqSeq(key, seq)) return;
      const items = Array.isArray(data?.items) ? data.items : null;
      if (!items) {
        cpBranchCache.set(key, {
          status: "error",
          branches: prev?.branches || [],
          protectedSet: prev?.protectedSet || new Set(),
          current: fallbackDefault,
          dirty: false,
          page: prev?.page || 0,
          hasNext: Boolean(prev?.hasNext),
          loadingMore: false,
          errCode: "github_response",
          errMsg: githubErrorText("github_response"),
          fetchedAt: Date.now(),
        });
        refreshDialogIfOpen();
        return;
      }
      const incomingNames = [];
      const protectedSet = appendPage && prev?.protectedSet ? new Set(prev.protectedSet) : new Set();
      for (const it of items) {
        const name = String(it?.name || "").trim();
        if (!name) continue;
        incomingNames.push(name);
        if (it?.protected) protectedSet.add(name);
      }
      const branches = appendPage
        ? mergeUniqueBranches(prev?.branches, fallbackDefault, incomingNames)
        : mergeUniqueBranches(fallbackDefault, incomingNames);
      const resolvedCurrent = fallbackDefault || branches[0] || "";
      cpBranchCache.set(key, {
        status: "ready",
        branches,
        protectedSet,
        current: resolvedCurrent,
        dirty: false,
        page: Number(data?.page) || page,
        hasNext: Boolean(data?.has_next),
        loadingMore: false,
        errCode: "",
        errMsg: "",
        fetchedAt: Date.now(),
      });
      if (!cpDlgState.ghBranchByRepo.get(repoKey) && resolvedCurrent) {
        cpDlgState.ghBranchByRepo.set(repoKey, resolvedCurrent);
      }
      if (syncCurrent && composerProject.type === "github_repo" && composerBranchKey(composerProject) === key && !String(composerProject.branch || "").trim()) {
        if (resolvedCurrent) setComposerBranch(resolvedCurrent, { refreshHeader: false });
      }
    } catch (err) {
      if (!isCurrentBranchReqSeq(key, seq)) return;
      const code = ghErrCodeOf(err);
      if (code === "token_required") {
        cpBranchCache.set(key, {
          status: "token_required",
          branches: appendPage ? (prev?.branches || []) : [],
          protectedSet: appendPage ? (prev?.protectedSet || new Set()) : new Set(),
          current: appendPage ? (prev?.current || fallbackDefault) : fallbackDefault,
          dirty: false,
          page: appendPage ? (prev?.page || 0) : 0,
          hasNext: appendPage ? Boolean(prev?.hasNext) : false,
          loadingMore: false,
          errCode: code,
          errMsg: githubErrorText(code, err?.message),
          fetchedAt: Date.now(),
        });
      } else {
        cpBranchCache.set(key, {
          status: appendPage && prev?.branches?.length ? "ready" : "error",
          branches: appendPage ? (prev?.branches || []) : [],
          protectedSet: appendPage ? (prev?.protectedSet || new Set()) : new Set(),
          current: appendPage ? (prev?.current || fallbackDefault) : fallbackDefault,
          dirty: false,
          page: appendPage ? (prev?.page || 0) : 0,
          hasNext: appendPage ? Boolean(prev?.hasNext) : false,
          loadingMore: false,
          errCode: code,
          errMsg: githubErrorText(code, err?.message),
          fetchedAt: Date.now(),
        });
      }
    } finally {
      if (isCurrentBranchReqSeq(key, seq)) refreshDialogIfOpen();
    }
  }

  async function ensureComposerBranchesForCurrent({ force = false, appendPage = false } = {}) {
    const sel = composerProject;
    if (sel.type === "github_repo") {
      await ensureGithubRepoBranches(sel.github_repo, {
        defaultBranch: sel.default_branch || "",
        force,
        appendPage,
        syncCurrent: true,
      });
      return;
    }
    const key = composerBranchKey(sel);
    if (!key) return;
    const prev = cpBranchCache.get(key) || null;
    if (!force && !appendPage && prev?.status === "ready" && (Date.now() - (prev.fetchedAt || 0)) < CP_BRANCH_CACHE_TTL_MS) {
      return;
    }
    if (appendPage) return;

    const refreshDialogIfOpen = () => {
      if ($("#composer-proj-dlg")?.open) renderComposerProjectDialog();
    };
    const info = composerProjectLockInfo();
    if (info.offline) {
      cpBranchCache.set(key, {
        status: "offline",
        branches: prev?.branches || [],
        protectedSet: prev?.protectedSet || new Set(),
        current: prev?.current || "",
        dirty: false,
        page: 0,
        hasNext: false,
        loadingMore: false,
        errCode: "machine_offline",
        errMsg: githubErrorText("machine_offline"),
        fetchedAt: Date.now(),
      });
      refreshDialogIfOpen();
      return;
    }

    const seq = nextBranchReqSeq(key);
    cpBranchCache.set(key, {
      status: "loading",
      branches: prev?.branches || [],
      protectedSet: prev?.protectedSet || new Set(),
      current: prev?.current || "",
      dirty: Boolean(prev?.dirty),
      page: 0,
      hasNext: false,
      loadingMore: false,
      errCode: "",
      errMsg: "",
      fetchedAt: 0,
    });
    refreshDialogIfOpen();

    try {
      const data = sel.type === "project"
        ? await api(`/api/projects/${encodeURIComponent(sel.project_id)}/git`)
        : await api("/api/git/inspect", {
            method: "POST",
            body: { machine: toWireMachineId(sel.machine), cwd: sel.cwd },
          });
      if (!isCurrentBranchReqSeq(key, seq) || composerBranchKey(composerProject) !== key) return;
      if (!Array.isArray(data?.branches)) {
        cpBranchCache.set(key, {
          status: "error",
          branches: prev?.branches || [],
          protectedSet: new Set(),
          current: prev?.current || "",
          dirty: false,
          page: 0,
          hasNext: false,
          loadingMore: false,
          errCode: "git_failed",
          errMsg: "分支响应格式异常",
          fetchedAt: Date.now(),
        });
        refreshDialogIfOpen();
        return;
      }
      const current = String(data.branch || "").trim();
      const branches = mergeUniqueBranches(current, data.branches);
      cpBranchCache.set(key, {
        status: "ready",
        branches,
        protectedSet: new Set(),
        current,
        dirty: Boolean(data.dirty),
        page: 1,
        hasNext: false,
        loadingMore: false,
        errCode: "",
        errMsg: "",
        fetchedAt: Date.now(),
      });
      const curBranch = String(composerProject.branch || "").trim();
      if (!curBranch && current) {
        setComposerBranch(current, { refreshHeader: false });
      } else if (branches.length === 0 && !current && curBranch) {
        setComposerBranch("", { refreshHeader: false });
      }
    } catch (err) {
      if (!isCurrentBranchReqSeq(key, seq) || composerBranchKey(composerProject) !== key) return;
      const code = ghErrCodeOf(err);
      if (code === "not_git_repo" || code === "node_upgrade_required") {
        cpBranchCache.set(key, {
          status: "non_git",
          branches: [],
          protectedSet: new Set(),
          current: "",
          dirty: false,
          page: 0,
          hasNext: false,
          loadingMore: false,
          errCode: code,
          errMsg: "",
          fetchedAt: Date.now(),
        });
        if (composerProject.branch) setComposerBranch("", { refreshHeader: false });
      } else if (code === "machine_offline") {
        cpBranchCache.set(key, {
          status: "offline",
          branches: prev?.branches || [],
          protectedSet: prev?.protectedSet || new Set(),
          current: prev?.current || "",
          dirty: false,
          page: 0,
          hasNext: false,
          loadingMore: false,
          errCode: code,
          errMsg: githubErrorText(code, err?.message),
          fetchedAt: Date.now(),
        });
      } else {
        cpBranchCache.set(key, {
          status: "error",
          branches: [],
          protectedSet: new Set(),
          current: "",
          dirty: false,
          page: 0,
          hasNext: false,
          loadingMore: false,
          errCode: code,
          errMsg: githubErrorText(code, err?.message),
          fetchedAt: Date.now(),
        });
      }
    } finally {
      if (isCurrentBranchReqSeq(key, seq)) refreshDialogIfOpen();
    }
  }

  function lockRegisteredProject(pid, { branch = "" } = {}) {
    if (!pid) return;
    const explicitBranch = String(branch || "").trim();
    if (!explicitBranch && composerProject.type === "project" && composerProject.project_id === pid) {
      closeComposerProjectDialog();
      ensureComposerBranchesForCurrent();
      return;
    }
    const cached = cpBranchCache.get("project:" + pid);
    const nextBranch = explicitBranch || (cached?.status === "ready" ? String(cached.current || "").trim() : "");
    setComposerProject({ type: "project", project_id: pid, ...(nextBranch ? { branch: nextBranch } : {}) });
    closeComposerProjectDialog();
    ensureComposerBranchesForCurrent();
  }

  function snapshotComposerProject() {
    const branch = String(composerProject.branch || "").trim();
    if (composerProject.type === "project" && composerProject.project_id) {
      return { type: "project", project_id: composerProject.project_id, ...(branch ? { branch } : {}) };
    }
    if (composerProject.type === "temp_dir" && composerProject.cwd) {
      return { type: "temp_dir", machine: toWireMachineId(composerProject.machine), cwd: composerProject.cwd, ...(branch ? { branch } : {}) };
    }
    if (composerProject.type === "github_repo" && composerProject.github_repo) {
      return { type: "github_repo", github_repo: composerProject.github_repo, ...(branch ? { branch } : {}) };
    }
    return null;
  }

  function composerProjectLockInfo() {
    if (composerProject.type === "project" && composerProject.project_id) {
      const proj = currentHubProjects().find((p) => p.id === composerProject.project_id) || null;
      const mId = proj ? fromWireMachineId(proj.machine) : "";
      return {
        mode: "project",
        hidesMachine: true,
        hasPinnedMachine: true,
        machine: mId,
        offline: proj ? !isCurrentHubMachineOnline(proj.machine) : false,
        project: proj,
      };
    }
    if (composerProject.type === "temp_dir" && composerProject.cwd) {
      const mId = fromWireMachineId(composerProject.machine);
      return {
        mode: "temp_dir",
        hidesMachine: true,
        hasPinnedMachine: true,
        machine: mId,
        offline: !isCurrentHubMachineOnline(mId),
        project: null,
      };
    }
    if (composerProject.type === "github_repo" && composerProject.github_repo) {
      return {
        mode: "github_repo",
        hidesMachine: true,
        hasPinnedMachine: false,
        machine: "",
        offline: false,
        project: null,
      };
    }
    return { mode: "auto", hidesMachine: false, hasPinnedMachine: false, machine: "", offline: false, project: null };
  }

  function reconcileComposerProject() {
    if (!Array.isArray(state.projects)) return false;
    if (composerProject.type !== "project") return false;
    const exists = currentHubProjects().some((p) => p.id === composerProject.project_id);
    if (exists) return false;
    composerProject = { ...CP_AUTO_STATE };
    store.set(COMPOSER_PROJECT_KEY, null);
    composerProjPillSig = "";
    toast("已锁定的项目已被移除，已恢复自动识别", "attn");
    renderComposerProjectPill();
    if (typeof renderTarget === "function") renderTarget();
    return true;
  }

  function renderComposerProjectPill() {
    const wrap = $("#composer-proj-wrap");
    const btn = $("#composer-proj-btn");
    const ico = $("#composer-proj-ico");
    const kindEl = $("#composer-proj-kind");
    const labelEl = $("#composer-proj-label");
    const sepEl = $("#composer-proj-sep");
    const branchEl = $("#composer-proj-branch");
    const badgeEl = $("#composer-proj-badge");
    const clearBtn = $("#composer-proj-clear");
    if (!wrap || !btn || !labelEl) return;

    const info = composerProjectLockInfo();
    const branch = info.mode !== "auto" ? String(composerProject.branch || "").trim() : "";
    let icoHtml = GLYPHS.folder;
    let kindText = "";
    let labelText = "选择项目";
    let badgeText = "";
    let titleText = "选择或锁定当前对话的工作项目、本地目录或 GitHub 仓库";
    let showClear = false;
    let offline = false;

    if (info.mode === "project") {
      icoHtml = GLYPHS.folder;
      const baseLabel = info.project?.name || "项目";
      labelText = baseLabel;
      offline = Boolean(info.offline);
      badgeText = offline ? "离线" : "";
      showClear = true;
      const where = info.project
        ? [machineName(info.project.machine), tilde(info.project.cwd)].filter(Boolean).join(" · ")
        : composerProject.project_id;
      titleText = `已锁定项目 · ${baseLabel}${branch ? " · 分支 " + branch : ""}${where ? " · " + where : ""}${offline ? "（所在电脑当前离线）" : ""}`;
    } else if (info.mode === "temp_dir") {
      icoHtml = GLYPHS.folder;
      kindText = "临时";
      const t = tilde(composerProject.cwd);
      const baseLabel = base(t) || composerProject.cwd;
      labelText = baseLabel;
      offline = Boolean(info.offline);
      badgeText = offline ? "离线" : "";
      showClear = true;
      titleText = `临时目录 · ${machineName(info.machine)} · ${composerProject.cwd}${branch ? " · 分支 " + branch : ""}${offline ? "（所在电脑当前离线）" : ""}`;
    } else if (info.mode === "github_repo") {
      icoHtml = GH_ICO;
      kindText = "远端";
      labelText = composerProject.github_repo;
      showClear = true;
      titleText = `仅远端仓库（无本地工作区） · ${composerProject.github_repo}${branch ? " · 分支 " + branch : ""}`;
    }

    const hasBranch = info.mode !== "auto" && Boolean(branch);
    const sig = JSON.stringify([info.mode, icoHtml, kindText, labelText, branch, badgeText, showClear, offline, hasBranch, titleText]);
    if (sig === composerProjPillSig) return;
    composerProjPillSig = sig;

    if (wrap.dataset) {
      wrap.dataset.projMode = info.mode;
      wrap.dataset.hasBranch = hasBranch ? "1" : "0";
    }
    wrap.setAttribute?.("data-proj-mode", info.mode);
    wrap.setAttribute?.("data-has-branch", hasBranch ? "1" : "0");
    wrap.classList?.toggle("is-offline", offline);
    btn.title = titleText;
    btn.setAttribute?.("aria-label", titleText);
    if (ico) {
      ico.hidden = !icoHtml;
      ico.innerHTML = icoHtml;
    }
    if (kindEl) {
      kindEl.hidden = !kindText;
      kindEl.textContent = kindText;
    }
    labelEl.textContent = labelText;
    if (sepEl) sepEl.hidden = !hasBranch;
    if (branchEl) {
      branchEl.hidden = !hasBranch;
      branchEl.textContent = hasBranch ? branch : "";
    }
    if (badgeEl) {
      badgeEl.hidden = !badgeText;
      badgeEl.textContent = badgeText;
    }
    if (clearBtn) clearBtn.hidden = !showClear;
  }

  function syncComposerProjectUI() {
    reconcileComposerProject();
    renderComposerProjectPill();
  }

  // ───────────────────────────── Unified Project / Local Dir / GitHub Repo Dialog
  const CP_TABS = ["registered", "local", "github"];
  const cpDlgState = {
    activeTab: "registered",
    search: "",
    localMachine: "",
    localCwd: "",
    localBranch: "",
    localInspectSeq: 0,
    localInspecting: false,
    localInspect: null,
    localInspectNote: "",
    localInspectErr: "",
    localSaveName: "",
    localSaveBusy: false,
    localSaveErr: "",
    ghLoaded: false,
    ghLoading: false,
    ghPage: 0,
    ghHasNext: false,
    ghItems: [],
    ghErrCode: "",
    ghErrMsg: "",
    ghErrWasMore: false,
    ghRenamedIds: new Set(),
    ghExpandedId: 0,
    ghRefreshBusyId: "",
    ghBind: null,
    ghBranchByRepo: new Map(),
  };

  function defaultTabForComposerProject(sel = composerProject) {
    if (sel?.type === "temp_dir") return "local";
    if (sel?.type === "github_repo") return "github";
    return "registered";
  }

  let cpGhPrewarmTimer = 0;
  function cancelComposerGithubPrewarm() {
    if (cpGhPrewarmTimer) {
      clearTimeout(cpGhPrewarmTimer);
      cpGhPrewarmTimer = 0;
    }
  }
  function resetComposerGithubReposCache() {
    cancelComposerGithubPrewarm();
    cpDlgState.ghItems = [];
    cpDlgState.ghPage = 0;
    cpDlgState.ghHasNext = false;
    cpDlgState.ghLoaded = false;
    cpDlgState.ghErrCode = "";
    cpDlgState.ghErrMsg = "";
    cpDlgState.ghErrWasMore = false;
  }
  function switchComposerProjectTab(tab) {
    if (!CP_TABS.includes(tab)) return;
    cpDlgState.activeTab = tab;
    if (tab === "github") cancelComposerGithubPrewarm();
    renderComposerProjectDialog();
    if (tab === "github" && !cpDlgState.ghLoaded && !cpDlgState.ghLoading && !cpDlgState.ghErrCode) {
      fetchGithubReposPage(1, { append: false });
    }
  }

  function defaultLocalMachine() {
    const ms = currentHubMachines();
    if (composerProject.type === "temp_dir" && ms.some((m) => (m.id || "") === fromWireMachineId(composerProject.machine) && (m.local ? m.online !== false : m.online))) {
      return fromWireMachineId(composerProject.machine);
    }
    if (composerProject.type === "project") {
      const p = currentHubProjects().find((x) => x.id === composerProject.project_id);
      if (p && ms.some((m) => (m.id || "") === fromWireMachineId(p.machine) && (m.local ? m.online !== false : m.online))) {
        return fromWireMachineId(p.machine);
      }
    }
    const pref = fromWireMachineId(preferredWorkMachine(""));
    if (pref && ms.some((m) => (m.id || "") === pref && (m.local ? m.online !== false : m.online))) return pref;
    const online = ms.find((m) => m.local ? m.online !== false : m.online);
    return online ? (online.id || "") : (ms[0]?.id || "");
  }

  function defaultRepoName(fullName) {
    const s = String(fullName || "").trim();
    const parts = s.split("/").filter(Boolean);
    return parts[parts.length - 1] || s || "新项目";
  }

  function parseRenamedHeader(raw) {
    const out = [];
    for (const part of String(raw || "").split(",")) {
      const t = part.trim();
      if (/^\d+$/.test(t)) out.push(Number(t));
    }
    return out;
  }

  function matchedProjectsOfRepo(item) {
    const ids = Array.isArray(item?.project_ids) ? item.project_ids : [];
    const byId = new Map(currentHubProjects().map((p) => [p.id, p]));
    const out = [];
    const seen = new Set();
    for (const id of ids) {
      if (seen.has(id)) continue;
      const p = byId.get(id);
      if (p) {
        seen.add(id);
        out.push(p);
      }
    }
    return out;
  }

  function syncComposerTabsUI() {
    const tab = CP_TABS.includes(cpDlgState.activeTab) ? cpDlgState.activeTab : "registered";
    const tabEls = [
      ["registered", $("#cp-tab-registered")],
      ["local", $("#cp-tab-local")],
      ["github", $("#cp-tab-github")],
    ];
    for (const [key, el] of tabEls) {
      if (!el) continue;
      const active = key === tab;
      el.classList?.toggle("on", active);
      el.setAttribute?.("aria-selected", String(active));
    }
    const cntEl = $("#cp-tab-reg-cnt");
    if (cntEl) {
      const n = currentHubProjects().length;
      cntEl.hidden = n === 0;
      cntEl.textContent = n ? String(n) : "";
    }
    const searchBar = $("#cp-search-bar");
    if (searchBar) searchBar.hidden = tab === "local";
    const searchEl = $("#cp-search-input");
    if (searchEl) {
      searchEl.placeholder = tab === "github" ? "搜索已加载的 GitHub 仓库…" : "搜索已登记项目…";
    }
    const bodyEl = $("#cp-dlg-body");
    if (bodyEl) {
      bodyEl.setAttribute?.("aria-labelledby", "cp-tab-" + tab);
      bodyEl.setAttribute?.("data-cp-active-tab", tab);
    }
  }

  function syncComposerDialogHeader() {
    const curEl = $("#cp-dlg-cur");
    if (curEl) {
      const info = composerProjectLockInfo();
      const branch = String(composerProject.branch || "").trim();
      const brSuffix = branch ? ` · ${branch}` : "";
      let text = "";
      if (info.mode === "project") text = `当前：${info.project?.name || composerProject.project_id}${brSuffix}`;
      else if (info.mode === "temp_dir") text = `当前临时：${base(tilde(composerProject.cwd)) || composerProject.cwd}${brSuffix}`;
      else if (info.mode === "github_repo") text = `当前远端：${composerProject.github_repo}${brSuffix}`;
      curEl.hidden = !text;
      curEl.textContent = text;
    }
    syncComposerTabsUI();
    const scopeEl = $("#cp-search-scope");
    if (scopeEl) {
      const hasQuery = Boolean(cpDlgState.search.trim());
      if (cpDlgState.activeTab !== "github" || !hasQuery) {
        scopeEl.hidden = true;
        scopeEl.textContent = "";
      } else if (cpDlgState.ghLoaded) {
        scopeEl.hidden = false;
        scopeEl.textContent = `仅过滤已加载的 ${cpDlgState.ghItems.length} 个仓库`;
      } else {
        scopeEl.hidden = false;
        scopeEl.textContent = "未加载 GitHub 仓库";
      }
    }
  }

  function renderLocalInspectStatusHTML(stateObj, { cwd, inspecting, inspect, inspectNote, inspectErr }) {
    if (!cwd) return "";
    if (inspecting) {
      return `<div class="cp-inspect-note">正在探测目录 Git 信息…</div>`;
    }
    if (inspectErr) {
      return `<div class="gh-banner is-err">${esc(inspectErr)}</div>`;
    }
    if (inspect) {
      const remote = repoDetectedRemote(inspect);
      const branchLabel = inspect.branch || (inspect.head ? `游离 HEAD · ${inspect.head.slice(0, 7)}` : "无提交");
      return `<div class="cp-inspect-git">
        <span class="gh-pill is-ok">${BRANCH_ICO}<span>${esc(branchLabel)}</span></span>
        ${inspect.dirty ? `<span class="gh-pill is-attn">有未提交改动</span>` : ""}
        ${remote ? `<span class="gh-pill is-muted mono">${esc(remote.repo)}</span>` : ""}
      </div>`;
    }
    if (inspectNote) {
      return `<div class="cp-inspect-note">${esc(inspectNote)}</div>`;
    }
    void stateObj;
    return "";
  }

  function renderLocalSectionHTML() {
    const ms = currentHubMachines();
    if (ms.length && !ms.some((m) => (m.id || "") === cpDlgState.localMachine)) {
      cpDlgState.localMachine = defaultLocalMachine();
    }
    const mOnline = isCurrentHubMachineOnline(cpDlgState.localMachine);
    const hasDir = Boolean(cpDlgState.localCwd);
    const blocked = Boolean(cpDlgState.localInspectErr) || cpDlgState.localInspecting || !mOnline || !hasDir;
    const useNative = typeof canPickLocalDir === "function" && canPickLocalDir(cpDlgState.localMachine);

    const machineBtns = ms.length
      ? ms.map((m) => {
          const id = m.id || "";
          const on = m.local ? m.online !== false : Boolean(m.online);
          const active = id === cpDlgState.localMachine;
          return `<button type="button" class="cp-machine-btn${active ? " on" : ""}${on ? "" : " is-offline"}" data-cp-local-machine="${esc(id)}" ${on ? "" : "disabled"}>
            ${osGlyph(m.os)}<span>${esc(m.name)}</span>${m.local ? '<small>hub</small>' : ""}${on ? "" : '<span class="gh-pill is-muted">离线</span>'}
          </button>`;
        }).join("")
      : `<div class="cp-empty">暂无可用电脑</div>`;

    const localBranches = cpDlgState.localInspect && !cpDlgState.localInspecting && !cpDlgState.localInspectErr
      ? mergeUniqueBranches(cpDlgState.localInspect.branch, cpDlgState.localInspect.branches)
      : [];
    const localSelectedBranch = String(cpDlgState.localBranch || cpDlgState.localInspect?.branch || localBranches[0] || "").trim();
    const localBranchOpts = localBranches.length ? mergeUniqueBranches(localBranches, localSelectedBranch) : [];
    const localBranchHTML = localBranchOpts.length
      ? `<div class="cp-local-branch">
          <span class="cp-branch-ico" aria-hidden="true">${BRANCH_ICO}</span>
          <span class="cp-gh-branch-lbl">分支</span>
          <select id="cp-local-branch-select" class="cp-branch-select mono" data-cp-local-branch-select aria-label="选择本地分支">${localBranchOpts.map((b) => `<option value="${esc(b)}"${b === localSelectedBranch ? " selected" : ""}>${esc(b)}</option>`).join("")}</select>
        </div>`
      : "";

    const dirCard = hasDir
      ? `<div class="cp-local-card">
          <div class="cp-local-path-row">
            <span class="cp-row-ico">${GLYPHS.folderOpen}</span>
            <span class="cp-local-path mono" title="${esc(cpDlgState.localCwd)}">${esc(tilde(cpDlgState.localCwd) || cpDlgState.localCwd)}</span>
            <button type="button" class="btn small ghost" data-cp-pick-dir>换目录</button>
          </div>
          ${renderLocalInspectStatusHTML(cpDlgState, {
            cwd: cpDlgState.localCwd,
            inspecting: cpDlgState.localInspecting,
            inspect: cpDlgState.localInspect,
            inspectNote: cpDlgState.localInspectNote,
            inspectErr: cpDlgState.localInspectErr,
          })}
          ${localBranchHTML}
          <div class="cp-local-acts">
            <button type="button" class="btn small" data-cp-use-temp ${blocked || cpDlgState.localSaveBusy ? "disabled" : ""}>仅本次临时使用</button>
            <div class="cp-save-row">
              <input type="text" id="cp-local-save-name" class="cp-name-input" maxlength="60" placeholder="项目名称" value="${esc(cpDlgState.localSaveName)}" ${blocked || cpDlgState.localSaveBusy ? "disabled" : ""}>
              <button type="button" class="btn small primary" data-cp-save-local ${blocked || cpDlgState.localSaveBusy ? "disabled" : ""}>${cpDlgState.localSaveBusy ? "保存中…" : "保存为项目并使用"}</button>
            </div>
            ${cpDlgState.localSaveErr ? `<div class="gh-inline-err">${esc(cpDlgState.localSaveErr)}</div>` : ""}
          </div>
        </div>`
      : "";

    return `<section class="cp-sec" id="cp-local-sec">
      <div class="cp-sec-head">
        <span class="cp-sec-title">本地 · 先选电脑再选文件夹</span>
      </div>
      <div class="cp-machine-row">${machineBtns}</div>
      <div class="cp-pick-row">
        <button type="button" class="btn small" data-cp-pick-dir ${mOnline ? "" : "disabled"}>
          ${GLYPHS.folder}<span>选择文件夹…</span>
        </button>
        ${useNative ? `<button type="button" class="btn small ghost" data-cp-pick-dir-web ${mOnline ? "" : "disabled"}>站内浏览</button>` : ""}
      </div>
      ${dirCard}
    </section>`;
  }

  function renderGithubBindBoxHTML(item) {
    const b = cpDlgState.ghBind;
    if (!b || b.repoId !== item.id) return "";
    const ms = currentHubMachines();
    const mOnline = isCurrentHubMachineOnline(b.machine);
    const hasSaved = Boolean(b.savedProject?.id);
    const canSubmit = Boolean(hasSaved || (b.cwd && mOnline && !b.inspecting && !b.inspectErr));
    const useNative = typeof canPickLocalDir === "function" && canPickLocalDir(b.machine);
    const machineBtns = ms.map((m) => {
      const id = m.id || "";
      const on = m.local ? m.online !== false : Boolean(m.online);
      const active = id === b.machine;
      return `<button type="button" class="cp-machine-btn${active ? " on" : ""}${on ? "" : " is-offline"}" data-cp-gh-bind-machine="${esc(id)}" ${on || hasSaved ? (on ? "" : "disabled") : "disabled"}>
        ${osGlyph(m.os)}<span>${esc(m.name)}</span>${m.local ? '<small>hub</small>' : ""}${on ? "" : '<span class="gh-pill is-muted">离线</span>'}
      </button>`;
    }).join("");

    return `<div class="cp-gh-bind-box">
      ${hasSaved
        ? `<div class="gh-banner is-attn">
            <span>项目「${esc(b.savedProject.name)}」已登记，但绑定仓库失败：${esc(b.err || "请重试绑定")}</span>
            <div class="cp-bind-retry-acts">
              <button type="button" class="btn small primary" data-cp-gh-bind-retry ${b.busy ? "disabled" : ""}>${b.busy ? "重试中…" : "重试绑定"}</button>
              <button type="button" class="btn small" data-cp-lock-proj="${esc(b.savedProject.id)}">先使用已登记项目</button>
            </div>
          </div>`
        : `<div class="cp-machine-row">${machineBtns}</div>
          <div class="cp-pick-row">
            <button type="button" class="btn small" data-cp-gh-bind-pick ${mOnline && !b.busy ? "" : "disabled"}>
              ${GLYPHS.folder}<span>${b.cwd ? "更换本地文件夹…" : "选择本地文件夹…"}</span>
            </button>
            ${useNative ? `<button type="button" class="btn small ghost" data-cp-gh-bind-pick-web ${mOnline && !b.busy ? "" : "disabled"}>站内浏览</button>` : ""}
            ${b.cwd ? `<span class="cp-local-path mono" title="${esc(b.cwd)}">${esc(tilde(b.cwd) || b.cwd)}</span>` : ""}
          </div>
          ${renderLocalInspectStatusHTML(b, {
            cwd: b.cwd,
            inspecting: b.inspecting,
            inspect: b.inspect,
            inspectNote: b.inspectNote,
            inspectErr: b.inspectErr,
          })}
          <div class="cp-save-row">
            <input type="text" id="cp-gh-bind-name" class="cp-name-input" maxlength="60" placeholder="项目名称" value="${esc(b.name)}" ${b.busy ? "disabled" : ""}>
            <button type="button" class="btn small primary" data-cp-gh-bind-submit ${!canSubmit || b.busy ? "disabled" : ""}>${b.busy ? "处理中…" : "登记并绑定"}</button>
            <button type="button" class="btn small ghost" data-cp-gh-bind-cancel ${b.busy ? "disabled" : ""}>取消</button>
          </div>
          ${b.err ? `<div class="gh-inline-err">${esc(b.err)}</div>` : ""}`}
    </div>`;
  }

  function renderGithubRepoBranchHTML(item) {
    const repoKey = String(item.full_name || "").toLowerCase();
    const entry = cpBranchCache.get("github_repo:" + repoKey) || null;
    const defaultBranch = String(item.default_branch || entry?.current || "").trim();
    const pickedBranch = String(cpDlgState.ghBranchByRepo.get(repoKey) || defaultBranch || entry?.branches?.[0] || "").trim();
    const opts = mergeUniqueBranches(defaultBranch, entry?.branches || [], pickedBranch);

    let ctrlHTML = "";
    if (opts.length > 0) {
      ctrlHTML = `<select class="cp-branch-select mono" data-cp-gh-branch-select="${esc(item.id)}" aria-label="选择 ${esc(item.full_name)} 分支">${opts.map((b) => {
        const tags = [];
        if (b === defaultBranch) tags.push("默认");
        if (entry?.protectedSet?.has(b)) tags.push("保护");
        const suffix = tags.length ? ` (${tags.join(" · ")})` : "";
        return `<option value="${esc(b)}"${b === pickedBranch ? " selected" : ""}>${esc(b)}${suffix}</option>`;
      }).join("")}</select>`;
    } else if (!entry || entry.status === "loading") {
      ctrlHTML = `<span class="cp-branch-hint">加载分支…</span>`;
    } else if (entry.status === "ready") {
      ctrlHTML = `<span class="cp-branch-hint">暂无可选分支</span>`;
    }
    const loadingHint = opts.length > 0 && entry?.status === "loading"
      ? `<span class="cp-branch-hint">加载分支…</span>`
      : "";
    const moreBtn = entry?.hasNext
      ? `<button type="button" class="btn small ghost cp-branch-more" data-cp-gh-branch-more="${esc(item.id)}" ${entry.loadingMore ? "disabled" : ""}>${entry.loadingMore ? "…" : "更多"}</button>`
      : "";
    const noteHTML = entry?.status === "token_required"
      ? `<div class="cp-gh-branch-note"><span class="cp-branch-hint">需配置 GitHub PAT 才能读取分支列表</span><a class="cp-branch-link" href="#/settings/collie?focus=github" data-cp-goto-settings>去设置</a></div>`
      : (entry?.errMsg ? `<div class="cp-gh-branch-note"><span class="cp-branch-err" title="${esc(entry.errMsg)}">${esc(entry.errMsg)}</span></div>` : "");

    return `<div class="cp-gh-branch-row">
      <span class="cp-branch-ico" aria-hidden="true">${BRANCH_ICO}</span>
      <span class="cp-gh-branch-lbl">分支</span>
      ${ctrlHTML}
      ${loadingHint}
      ${moreBtn}
      <button type="button" class="icon-btn gh-ico-btn cp-branch-refresh" data-cp-gh-branch-refresh="${esc(item.id)}" title="刷新分支列表" aria-label="刷新 ${esc(item.full_name)} 分支列表" ${entry?.status === "loading" ? "disabled" : ""}>${GH_REFRESH_ICO}</button>
    </div>${noteHTML}`;
  }

  function renderGithubSectionHTML() {
    const q = cpDlgState.search.trim().toLowerCase();
    const renamedProjects = [];
    if (cpDlgState.ghRenamedIds.size > 0) {
      for (const p of currentHubProjects()) {
        const rid = Number(p.github_repo_id);
        if (rid > 0 && cpDlgState.ghRenamedIds.has(rid)) renamedProjects.push(p);
      }
    }
    const renamedHTML = renamedProjects.length
      ? renamedProjects.map((p) => `<div class="gh-banner is-attn cp-rename-banner">
          <span>项目「${esc(p.name)}」绑定的 GitHub 仓库已重命名（旧名 ${esc(p.github_repo || "#" + p.github_repo_id)}）。</span>
          <button type="button" class="btn small" data-cp-gh-refresh-bind="${esc(p.id)}" ${cpDlgState.ghRefreshBusyId === p.id ? "disabled" : ""}>${cpDlgState.ghRefreshBusyId === p.id ? "刷新中…" : "刷新绑定"}</button>
        </div>`).join("")
      : "";

    let bodyHTML = "";
    if (cpDlgState.ghLoading && !cpDlgState.ghItems.length) {
      bodyHTML = `<div class="cp-empty">正在读取 GitHub 仓库…</div>`;
    } else if (cpDlgState.ghErrCode === "token_required") {
      bodyHTML = `<div class="gh-empty-state cp-gh-token">
        <p>${esc(githubErrorText("token_required"))}</p>
        <div class="gh-empty-acts">
          <a class="btn small primary" href="#/settings/collie?focus=github" data-cp-goto-settings>前往设置配置 GitHub PAT</a>
          <button type="button" class="btn small" data-cp-gh-load>重试</button>
        </div>
      </div>`;
    } else if (!cpDlgState.ghLoaded && (cpDlgState.ghErrCode || cpDlgState.ghErrMsg)) {
      const needSettings = cpDlgState.ghErrCode === "invalid_token" || cpDlgState.ghErrCode === "github_forbidden";
      bodyHTML = `<div class="gh-empty-state cp-gh-token">
        <p>${esc(cpDlgState.ghErrMsg || githubErrorText(cpDlgState.ghErrCode))}</p>
        <div class="gh-empty-acts">
          ${needSettings ? `<a class="btn small primary" href="#/settings/collie?focus=github" data-cp-goto-settings>前往设置检查 PAT</a>` : ""}
          <button type="button" class="btn small${needSettings ? "" : " primary"}" data-cp-gh-load>重试</button>
        </div>
      </div>`;
    } else if (!cpDlgState.ghLoaded) {
      bodyHTML = `<div class="cp-gh-idle">
        <p class="muted">按需读取可访问的 GitHub 仓库（每页 ${GH_REPOS_PER_PAGE} 条，不自动翻页）。</p>
        <button type="button" class="btn small" data-cp-gh-load>${GH_ICO}<span>加载 GitHub 仓库</span></button>
      </div>`;
    } else {
      const retryAttr = cpDlgState.ghErrWasMore ? "data-cp-gh-more" : "data-cp-gh-load";
      const errBanner = cpDlgState.ghErrCode || cpDlgState.ghErrMsg
        ? `<div class="gh-banner is-err"><span>${esc(cpDlgState.ghErrMsg || githubErrorText(cpDlgState.ghErrCode))}</span><button type="button" class="btn small" ${retryAttr}>重试</button></div>`
        : "";
      const filtered = q
        ? cpDlgState.ghItems.filter((it) => String(it.full_name || "").toLowerCase().includes(q)
          || String(it.description || "").toLowerCase().includes(q))
        : cpDlgState.ghItems;

      const rowsHTML = filtered.length
        ? `<div class="cp-gh-list">${filtered.map((item) => {
            const matched = matchedProjectsOfRepo(item);
            const expanded = cpDlgState.ghExpandedId === item.id;
            const isActive = composerProject.type === "github_repo"
              && String(composerProject.github_repo || "").toLowerCase() === String(item.full_name || "").toLowerCase();
            const matchBadge = matched.length === 1
              ? `<span class="gh-pill is-ok">已关联</span>`
              : matched.length > 1
                ? `<span class="gh-pill is-signal">${matched.length} 个本地项目</span>`
                : `<span class="gh-pill is-muted">未绑定</span>`;
            const branchPickerHTML = expanded ? renderGithubRepoBranchHTML(item) : "";
            const expandHTML = expanded
              ? (matched.length === 1
                  ? `<div class="cp-gh-expand">
                      ${branchPickerHTML}
                      <div class="cp-gh-matches">
                        ${(() => {
                          const p = matched[0];
                          const off = !isCurrentHubMachineOnline(p.machine);
                          return `<button type="button" class="cp-proj-lock cp-match-btn${off ? " is-offline" : ""}" data-cp-gh-confirm-proj="${esc(p.id)}" data-cp-gh-repo-id="${esc(item.id)}">
                            <span class="cp-row-ico">${LOCK_ICO}</span>
                            <span class="cp-row-main">
                              <span class="cp-row-name">${esc(p.name)}</span>
                              <span class="cp-row-sub mono">${esc(machineName(p.machine))} · ${esc(tilde(p.cwd))}</span>
                            </span>
                            ${off ? '<span class="gh-pill is-muted">离线</span>' : ""}
                            <span class="gh-pill is-signal">确认锁定</span>
                          </button>`;
                        })()}
                      </div>
                      <div class="cp-gh-expand-acts">
                        <button type="button" class="btn small ghost" data-cp-gh-remote="${esc(item.full_name)}">仅远端使用</button>
                      </div>
                    </div>`
                  : matched.length > 1
                    ? `<div class="cp-gh-expand">
                        ${branchPickerHTML}
                        <div class="cp-gh-expand-hint">检测到多台电脑关联了此仓库，请选择要锁定的项目并应用所选分支：</div>
                        <div class="cp-gh-matches">${matched.map((p) => {
                          const off = !isCurrentHubMachineOnline(p.machine);
                          return `<button type="button" class="cp-proj-lock cp-match-btn${off ? " is-offline" : ""}" data-cp-gh-confirm-proj="${esc(p.id)}" data-cp-gh-repo-id="${esc(item.id)}">
                            <span class="cp-row-ico">${LOCK_ICO}</span>
                            <span class="cp-row-main">
                              <span class="cp-row-name">${esc(p.name)}</span>
                              <span class="cp-row-sub mono">${esc(machineName(p.machine))} · ${esc(tilde(p.cwd))}</span>
                            </span>
                            ${off ? '<span class="gh-pill is-muted">离线</span>' : ""}
                          </button>`;
                        }).join("")}</div>
                        <div class="cp-gh-expand-acts">
                          <button type="button" class="btn small ghost" data-cp-gh-remote="${esc(item.full_name)}">仅远端使用</button>
                        </div>
                      </div>`
                    : `<div class="cp-gh-expand">
                        ${branchPickerHTML}
                        <div class="cp-gh-expand-acts">
                          <button type="button" class="btn small primary" data-cp-gh-remote="${esc(item.full_name)}">确认使用此仓库</button>
                          <button type="button" class="btn small" data-cp-gh-bind-start="${esc(item.id)}">关联本地目录并绑定</button>
                        </div>
                        ${renderGithubBindBoxHTML(item)}
                      </div>`)
              : "";
            return `<div class="cp-gh-item${expanded ? " is-open" : ""}${isActive ? " is-active" : ""}" data-cp-gh-item="${esc(item.id)}">
              <button type="button" class="cp-gh-row" data-cp-gh-repo="${esc(item.id)}" aria-expanded="${expanded}">
                <span class="cp-row-ico">${GH_ICO}</span>
                <span class="cp-row-main">
                  <span class="cp-row-name mono">${esc(item.full_name)}</span>
                  <span class="cp-row-sub">
                    ${item.private ? '<span class="cp-mini-tag">Private</span>' : '<span class="cp-mini-tag">Public</span>'}
                    ${item.default_branch ? `<span class="mono">${esc(item.default_branch)}</span>` : ""}
                    ${item.pushed_at ? `<span class="mono">${esc(when(item.pushed_at))}</span>` : ""}
                  </span>
                  ${item.description ? `<span class="cp-gh-desc">${esc(item.description)}</span>` : ""}
                </span>
                ${matchBadge}
              </button>
              ${expandHTML}
            </div>`;
          }).join("")}</div>`
        : `<div class="cp-empty">${q ? `已加载的 ${cpDlgState.ghItems.length} 个仓库中没有匹配项。` : "暂无可访问的 GitHub 仓库。"}</div>`;

      const moreHTML = cpDlgState.ghHasNext
        ? `<div class="cp-gh-more">
            <button type="button" class="btn small" data-cp-gh-more ${cpDlgState.ghLoading ? "disabled" : ""}>${cpDlgState.ghLoading ? "加载中…" : "加载更多"}</button>
          </div>`
        : "";
      bodyHTML = `${errBanner}${rowsHTML}${moreHTML}`;
    }

    return `<section class="cp-sec" id="cp-github-sec">
      <div class="cp-sec-head">
        <span class="cp-sec-title">GitHub · 选仓库</span>
        ${(cpDlgState.ghLoaded || cpDlgState.ghErrCode) ? `<button type="button" class="icon-btn gh-ico-btn" data-cp-gh-load title="重新拉取第 1 页" aria-label="刷新 GitHub 仓库列表" ${cpDlgState.ghLoading ? "disabled" : ""}>${GH_REFRESH_ICO}</button>` : ""}
      </div>
      ${renamedHTML}
      ${bodyHTML}
    </section>`;
  }

  function renderComposerContextBarHTML() {
    const info = composerProjectLockInfo();
    if (info.mode === "auto") return "";
    const key = composerBranchKey(composerProject);
    const entry = cpBranchCache.get(key) || null;
    const selectedBranch = String(composerProject.branch || "").trim();

    let icoHtml = LOCK_ICO;
    let modeTag = "";
    let name = "";
    let sub = "";
    if (info.mode === "project") {
      icoHtml = LOCK_ICO;
      name = info.project?.name || composerProject.project_id;
      sub = info.project ? [machineName(info.project.machine), tilde(info.project.cwd)].filter(Boolean).join(" · ") : composerProject.project_id;
    } else if (info.mode === "temp_dir") {
      icoHtml = GLYPHS.folder;
      modeTag = "临时";
      name = base(tilde(composerProject.cwd)) || composerProject.cwd;
      sub = [machineName(info.machine), tilde(composerProject.cwd) || composerProject.cwd].filter(Boolean).join(" · ");
    } else if (info.mode === "github_repo") {
      icoHtml = GH_ICO;
      modeTag = "远端";
      name = composerProject.github_repo;
      sub = "仅远端仓库 · 无本地工作区";
    }

    let branchHTML = "";
    if (entry?.status !== "non_git") {
      let ctrlHTML = "";
      if (entry?.status === "ready") {
        const opts = mergeUniqueBranches(entry.branches, selectedBranch);
        if (opts.length > 0) {
          ctrlHTML = `<select id="cp-branch-select" class="cp-branch-select mono" data-cp-branch-select aria-label="选择目标分支">${opts.map((b) => `<option value="${esc(b)}"${b === selectedBranch ? " selected" : ""}>${esc(b)}${entry.protectedSet?.has(b) ? " (保护)" : ""}</option>`).join("")}</select>`;
          if (entry.hasNext) {
            ctrlHTML += `<button type="button" class="btn small ghost cp-branch-more" data-cp-branch-more ${entry.loadingMore ? "disabled" : ""}>${entry.loadingMore ? "…" : "更多"}</button>`;
          }
          if (entry.errMsg) {
            ctrlHTML += `<span class="cp-branch-err" title="${esc(entry.errMsg)}">${esc(entry.errMsg)}</span>`;
          }
        } else {
          ctrlHTML = `<span class="cp-branch-hint">暂无可选分支</span>`;
        }
      } else if (!entry || entry.status === "loading") {
        ctrlHTML = `${selectedBranch ? `<span class="gh-pill is-muted mono">${esc(selectedBranch)}</span>` : ""}<span class="cp-branch-hint">加载分支…</span>`;
      } else if (entry.status === "offline") {
        ctrlHTML = `${selectedBranch ? `<span class="gh-pill is-muted mono">${esc(selectedBranch)}</span>` : ""}<span class="cp-branch-hint">电脑离线，暂无法拉取分支</span>`;
      } else if (entry.status === "token_required") {
        ctrlHTML = `${selectedBranch ? `<span class="gh-pill is-muted mono">${esc(selectedBranch)}</span>` : ""}<span class="cp-branch-hint">需配置 GitHub PAT</span><a class="cp-branch-link" href="#/settings/collie?focus=github" data-cp-goto-settings>去设置</a>`;
      } else {
        ctrlHTML = `${selectedBranch ? `<span class="gh-pill is-muted mono">${esc(selectedBranch)}</span>` : ""}<span class="cp-branch-err" title="${esc(entry.errMsg || "")}">${esc(entry.errMsg || "分支加载失败")}</span>`;
      }
      const refreshDisabled = entry?.status === "loading" || info.offline;
      branchHTML = `<div class="cp-ctx-branch">
        <span class="cp-branch-ico" aria-hidden="true">${BRANCH_ICO}</span>
        ${ctrlHTML}
        <button type="button" class="icon-btn gh-ico-btn cp-branch-refresh" data-cp-branch-refresh title="刷新分支列表" aria-label="刷新分支列表" ${refreshDisabled ? "disabled" : ""}>${GH_REFRESH_ICO}</button>
      </div>`;
    }

    return `<div class="cp-ctx-bar${info.offline ? " is-offline" : ""}" data-cp-ctx-mode="${esc(info.mode)}">
      <div class="cp-ctx-main">
        <span class="cp-row-ico">${icoHtml}</span>
        <div class="cp-ctx-info">
          <div class="cp-ctx-title-row">
            <span class="cp-ctx-name${info.mode === "github_repo" ? " mono" : ""}">${esc(name)}</span>
            ${modeTag ? `<span class="cp-mini-tag">${esc(modeTag)}</span>` : ""}
            ${info.offline ? '<span class="gh-pill is-attn">离线</span>' : ""}
          </div>
          ${sub ? `<span class="cp-ctx-sub mono">${esc(sub)}</span>` : ""}
        </div>
        <button type="button" class="btn small ghost cp-ctx-clear" data-cp-auto title="清除锁定，恢复自动识别">恢复自动</button>
      </div>
      ${branchHTML}
    </div>`;
  }

  function renderRegisteredSectionHTML() {
    const q = cpDlgState.search.trim().toLowerCase();
    const isAuto = composerProject.type === "auto";
    const projs = currentHubProjects();
    const filteredProjs = q
      ? projs.filter((p) => [p.name, p.cwd, machineName(p.machine), p.github_repo].some((v) => String(v || "").toLowerCase().includes(q)))
      : projs;

    const projRowsHTML = filteredProjs.length
      ? `<div class="cp-proj-list">${filteredProjs.map((p) => {
          const locked = composerProject.type === "project" && composerProject.project_id === p.id;
          const off = !isCurrentHubMachineOnline(p.machine);
          const sub = [machineName(p.machine), tilde(p.cwd), p.github_repo].filter(Boolean).join(" · ");
          return `<div class="cp-proj-row${locked ? " is-active" : ""}${off ? " is-offline" : ""}">
            <button type="button" class="cp-proj-lock" data-cp-lock-proj="${esc(p.id)}" aria-pressed="${locked}">
              <span class="cp-row-ico">${locked ? LOCK_ICO : GLYPHS.folder}</span>
              <span class="cp-row-main">
                <span class="cp-row-name">${esc(p.name)}</span>
                <span class="cp-row-sub mono">${esc(sub)}</span>
              </span>
              ${off ? '<span class="gh-pill is-muted">离线</span>' : ""}
              ${locked ? '<span class="gh-pill is-signal">已锁定</span>' : ""}
            </button>
            <button type="button" class="icon-btn cp-proj-open" data-cp-open-repo="${esc(p.id)}" title="打开项目仓库页（不改变当前对话锁定）" aria-label="打开 ${esc(p.name)} 项目仓库页">
              ${GH_EXT_ICO}
            </button>
          </div>`;
        }).join("")}</div>`
      : `<div class="cp-empty">${q ? "没有匹配的已登记项目。" : "当前 Hub 尚未登记项目，可切换至「本地项目」或「GitHub 项目」选择。"}</div>`;

    return `
      <button type="button" class="cp-auto-row${isAuto ? " is-active" : ""}" data-cp-auto aria-pressed="${isAuto}">
        <span class="cp-row-ico"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M13 2L4 14h7l-1 8 9-12h-7z"/></svg></span>
        <span class="cp-row-main">
          <span class="cp-row-name">自动识别项目</span>
          <span class="cp-row-sub">按消息内容自动匹配已登记项目与在线电脑</span>
        </span>
        ${isAuto ? '<span class="gh-pill is-signal">当前</span>' : ""}
      </button>
      <section class="cp-sec" id="cp-registered-sec">
        <div class="cp-sec-head">
          <span class="cp-sec-title">已登记项目</span>
          <span class="cp-sec-count mono">${filteredProjs.length}</span>
        </div>
        ${projRowsHTML}
      </section>
    `;
  }

  function renderComposerProjectDialog() {
    const body = $("#cp-dlg-body");
    if (!body) return;
    syncComposerDialogHeader();
    const tab = CP_TABS.includes(cpDlgState.activeTab) ? cpDlgState.activeTab : "registered";
    const showCtxBar = composerProject.type !== "auto" && defaultTabForComposerProject(composerProject) === tab;
    const ctxBarHTML = showCtxBar ? renderComposerContextBarHTML() : "";

    let panelHTML = "";
    if (tab === "local") panelHTML = renderLocalSectionHTML();
    else if (tab === "github") panelHTML = renderGithubSectionHTML();
    else panelHTML = renderRegisteredSectionHTML();

    body.innerHTML = `${ctxBarHTML}${panelHTML}`;
  }

  function closeComposerProjectDialog() {
    cancelComposerGithubPrewarm();
    const dlg = $("#composer-proj-dlg");
    if (dlg?.open) dlg.close();
    $("#composer-proj-btn")?.setAttribute?.("aria-expanded", "false");
  }

  function openComposerProjectDialog() {
    const dlg = $("#composer-proj-dlg");
    if (!dlg) return;
    cancelComposerGithubPrewarm();
    cpDlgState.activeTab = defaultTabForComposerProject(composerProject);
    cpDlgState.search = "";
    cpDlgState.localMachine = defaultLocalMachine();
    cpDlgState.localSaveErr = "";
    cpDlgState.ghExpandedId = 0;
    const searchEl = $("#cp-search-input");
    if (searchEl) searchEl.value = "";
    renderComposerProjectDialog();
    $("#composer-proj-btn")?.setAttribute?.("aria-expanded", "true");
    if (!dlg.open) dlg.showModal();
    if (composerProject.type !== "auto") ensureComposerBranchesForCurrent();
    if (cpDlgState.activeTab === "github" && !cpDlgState.ghLoaded && !cpDlgState.ghLoading && !cpDlgState.ghErrCode) {
      fetchGithubReposPage(1, { append: false });
    } else if (!cpDlgState.ghLoaded && !cpDlgState.ghLoading && !cpDlgState.ghErrCode) {
      cpGhPrewarmTimer = setTimeout(() => {
        cpGhPrewarmTimer = 0;
        if ($("#composer-proj-dlg")?.open && !cpDlgState.ghLoaded && !cpDlgState.ghLoading && !cpDlgState.ghErrCode) {
          fetchGithubReposPage(1, { append: false, silent: true });
        }
      }, 60);
    }
  }

  async function inspectDirectoryIntoTarget(targetState, machineId, cwd, { autoLockIfRegistered = false } = {}) {
    const seq = ++targetState.localInspectSeq;
    targetState.localInspecting = true;
    targetState.localBranch = "";
    targetState.localInspect = null;
    targetState.localInspectNote = "";
    targetState.localInspectErr = "";
    renderComposerProjectDialog();
    try {
      const data = await api("/api/git/inspect", {
        method: "POST",
        body: { machine: toWireMachineId(machineId), cwd },
      });
      if (seq !== targetState.localInspectSeq) return;
      if (autoLockIfRegistered) {
        const existing = findRegisteredProjectByWorkspace(machineId, cwd);
        if (existing) {
          targetState.localInspecting = false;
          const projSel = { type: "project", project_id: existing.id };
          seedComposerBranchCache(projSel, data);
          const branch = String(data?.branch || "").trim();
          setComposerProject({ ...projSel, ...(branch ? { branch } : {}) });
          closeComposerProjectDialog();
          toast(`已锁定已有项目「${existing.name}」`);
          return;
        }
      }
      targetState.localInspect = data;
      targetState.localBranch = String(data?.branch || data?.branches?.[0] || "").trim();
    } catch (err) {
      if (seq !== targetState.localInspectSeq) return;
      const code = ghErrCodeOf(err);
      if (code === "not_git_repo" || code === "node_upgrade_required") {
        if (autoLockIfRegistered) {
          const existing = findRegisteredProjectByWorkspace(machineId, cwd);
          if (existing) {
            targetState.localInspecting = false;
            const projSel = { type: "project", project_id: existing.id };
            seedComposerBranchCache(projSel, null, { nonGit: true });
            setComposerProject(projSel);
            closeComposerProjectDialog();
            toast(`已锁定已有项目「${existing.name}」`);
            return;
          }
        }
        targetState.localInspect = null;
        targetState.localInspectNote = code === "not_git_repo"
          ? "普通目录（非 Git 仓库），可继续使用。"
          : "节点版本暂不支持 Git 探测，可按普通目录继续使用。";
      } else {
        targetState.localInspect = null;
        targetState.localInspectErr = githubErrorText(code, err?.message);
      }
    } finally {
      if (seq === targetState.localInspectSeq) {
        targetState.localInspecting = false;
        renderComposerProjectDialog();
      }
    }
  }

  async function inspectBindDir(machineId, cwd) {
    const b = cpDlgState.ghBind;
    if (!b) return;
    const seq = ++b.inspectSeq;
    b.inspecting = true;
    b.inspect = null;
    b.inspectNote = "";
    b.inspectErr = "";
    renderComposerProjectDialog();
    try {
      const data = await api("/api/git/inspect", {
        method: "POST",
        body: { machine: toWireMachineId(machineId), cwd },
      });
      if (cpDlgState.ghBind !== b || seq !== b.inspectSeq) return;
      b.inspect = data;
    } catch (err) {
      if (cpDlgState.ghBind !== b || seq !== b.inspectSeq) return;
      const code = ghErrCodeOf(err);
      if (code === "not_git_repo" || code === "node_upgrade_required") {
        b.inspect = null;
        b.inspectNote = code === "not_git_repo"
          ? "普通目录（非 Git 仓库），仍可登记并手动绑定。"
          : "节点版本暂不支持 Git 探测，仍可登记并手动绑定。";
      } else {
        b.inspect = null;
        b.inspectErr = githubErrorText(code, err?.message);
      }
    } finally {
      if (cpDlgState.ghBind === b && seq === b.inspectSeq) {
        b.inspecting = false;
        renderComposerProjectDialog();
      }
    }
  }

  async function fetchGithubReposPage(page = 1, { append = false, silent = false } = {}) {
    if (cpDlgState.ghLoading) return;
    cpDlgState.ghLoading = true;
    cpDlgState.ghErrCode = "";
    cpDlgState.ghErrMsg = "";
    cpDlgState.ghErrWasMore = false;
    if (!silent || cpDlgState.activeTab === "github") renderComposerProjectDialog();
    let renamedHeader = "";
    try {
      const data = await api(`/api/github/repos?page=${page}&per_page=${GH_REPOS_PER_PAGE}`, {
        onResponse(res) {
          renamedHeader = res?.headers?.get?.("X-Collie-Repo-Renamed") || "";
        },
      });
      const incoming = Array.isArray(data?.items) ? data.items : [];
      const seen = new Set();
      const merged = [];
      for (const it of (append ? [...cpDlgState.ghItems, ...incoming] : incoming)) {
        if (!it || seen.has(it.id)) continue;
        seen.add(it.id);
        merged.push(it);
      }
      cpDlgState.ghItems = merged;
      cpDlgState.ghPage = Number(data?.page) || page;
      cpDlgState.ghHasNext = Boolean(data?.has_next);
      cpDlgState.ghLoaded = true;
      const parsedRenamed = parseRenamedHeader(renamedHeader);
      if (!append) cpDlgState.ghRenamedIds = new Set(parsedRenamed);
      else for (const rid of parsedRenamed) cpDlgState.ghRenamedIds.add(rid);
    } catch (err) {
      const code = ghErrCodeOf(err);
      if (!silent || code === "token_required" || cpDlgState.activeTab === "github") {
        cpDlgState.ghErrCode = code;
        cpDlgState.ghErrMsg = githubErrorText(code, err?.message);
        cpDlgState.ghErrWasMore = Boolean(append);
      }
    } finally {
      cpDlgState.ghLoading = false;
      if (!silent || cpDlgState.activeTab === "github") renderComposerProjectDialog();
    }
  }

  async function saveLocalDirectoryProject() {
    if (cpDlgState.localSaveBusy || !cpDlgState.localCwd || cpDlgState.localInspectErr) return;
    const name = String($("#cp-local-save-name")?.value ?? cpDlgState.localSaveName).trim() || base(cpDlgState.localCwd) || "新项目";
    cpDlgState.localSaveName = name;
    cpDlgState.localSaveBusy = true;
    cpDlgState.localSaveErr = "";
    renderComposerProjectDialog();
    try {
      const res = await api("/api/projects", {
        method: "POST",
        body: {
          machine: toWireMachineId(cpDlgState.localMachine),
          cwd: cpDlgState.localCwd,
          name,
          create_only: true,
        },
      });
      if (!res?.project?.id) throw new Error("项目保存失败，请重试");
      updateProjectInState(res.project);
      const projSel = { type: "project", project_id: res.project.id };
      const isNonGit = Boolean(!cpDlgState.localInspect && cpDlgState.localInspectNote);
      seedComposerBranchCache(projSel, cpDlgState.localInspect, { nonGit: isNonGit });
      const branch = String(cpDlgState.localBranch || cpDlgState.localInspect?.branch || "").trim();
      setComposerProject({ ...projSel, ...(branch ? { branch } : {}) });
      closeComposerProjectDialog();
      toast(`已锁定项目「${res.project.name || name}」`);
    } catch (err) {
      cpDlgState.localSaveErr = githubErrorText(ghErrCodeOf(err), err?.message);
    } finally {
      cpDlgState.localSaveBusy = false;
      renderComposerProjectDialog();
    }
  }

  async function registerAndBindGithubRepo() {
    const b = cpDlgState.ghBind;
    if (!b || b.busy) return;
    b.busy = true;
    b.err = "";
    if (!b.savedProject) {
      const inpName = $("#cp-gh-bind-name")?.value;
      if (inpName !== undefined) b.name = String(inpName).trim() || defaultRepoName(b.fullName);
    }
    renderComposerProjectDialog();
    try {
      let proj = b.savedProject;
      if (!proj?.id) {
        const regRes = await api("/api/projects", {
          method: "POST",
          body: {
            machine: toWireMachineId(b.machine),
            cwd: b.cwd,
            name: b.name || defaultRepoName(b.fullName),
            create_only: true,
          },
        });
        proj = regRes?.project;
        if (!proj?.id) throw new Error("项目保存失败，请重试");
        b.savedProject = proj;
        updateProjectInState(proj);
      }
      const bindRes = await api(`/api/projects/${encodeURIComponent(proj.id)}/github/bind`, {
        method: "POST",
        body: { action: "bind", repo: b.fullName },
      });
      const finalProj = bindRes?.project || { ...proj, github_repo: b.fullName };
      updateProjectInState(finalProj);
      cpDlgState.ghItems = cpDlgState.ghItems.map((it) => {
        if (it.id !== b.repoId) return it;
        const nextIds = [...new Set([finalProj.id, ...(Array.isArray(it.project_ids) ? it.project_ids : [])])];
        return { ...it, project_ids: nextIds };
      });
      cpDlgState.ghBind = null;
      const projSel = { type: "project", project_id: finalProj.id };
      const isNonGit = Boolean(!b.inspect && b.inspectNote);
      if (b.inspect || isNonGit) seedComposerBranchCache(projSel, b.inspect, { nonGit: isNonGit });
      const ghItem = cpDlgState.ghItems.find((x) => x.id === b.repoId);
      const repoKey = String(b.fullName || "").toLowerCase();
      const pickedGhBranch = String(cpDlgState.ghBranchByRepo.get(repoKey) || "").trim();
      const defaultGhBranch = String(ghItem?.default_branch || "").trim();
      const branch = (pickedGhBranch && pickedGhBranch !== defaultGhBranch)
        ? pickedGhBranch
        : String(b.inspect?.branch || defaultGhBranch || "").trim();
      setComposerProject({ ...projSel, ...(branch ? { branch } : {}) });
      closeComposerProjectDialog();
      if (!b.inspect && !isNonGit) ensureComposerBranchesForCurrent();
      toast(`已绑定并锁定「${finalProj.name}」`);
    } catch (err) {
      b.err = githubErrorText(ghErrCodeOf(err), err?.message);
    } finally {
      if (cpDlgState.ghBind === b) b.busy = false;
      renderComposerProjectDialog();
    }
  }

  // Event bindings for capsule & unified dialog
  $("#composer-proj-btn")?.addEventListener("click", (e) => {
    e.preventDefault();
    openComposerProjectDialog();
  });
  $("#composer-proj-clear")?.addEventListener("click", (e) => {
    e.preventDefault();
    e.stopPropagation();
    setComposerProject({ type: "auto" });
  });
  $("#cp-dlg-close")?.addEventListener("click", () => closeComposerProjectDialog());
  $("#composer-proj-dlg")?.addEventListener("click", (e) => {
    if (e.target === $("#composer-proj-dlg")) closeComposerProjectDialog();
  });
  $("#composer-proj-dlg")?.addEventListener("close", () => {
    $("#composer-proj-btn")?.setAttribute?.("aria-expanded", "false");
  });
  $("#cp-tabs")?.addEventListener("click", (e) => {
    const tabBtn = e.target?.closest?.("[data-cp-tab]");
    const tab = tabBtn?.dataset?.cpTab;
    if (tab) switchComposerProjectTab(tab);
  });
  $("#cp-tabs")?.addEventListener("keydown", (e) => {
    const key = e.key;
    if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(key)) return;
    e.preventDefault();
    const curIdx = Math.max(0, CP_TABS.indexOf(cpDlgState.activeTab));
    let nextIdx = curIdx;
    if (key === "ArrowRight") nextIdx = (curIdx + 1) % CP_TABS.length;
    else if (key === "ArrowLeft") nextIdx = (curIdx - 1 + CP_TABS.length) % CP_TABS.length;
    else if (key === "Home") nextIdx = 0;
    else if (key === "End") nextIdx = CP_TABS.length - 1;
    const nextTab = CP_TABS[nextIdx];
    switchComposerProjectTab(nextTab);
    $("#cp-tab-" + nextTab)?.focus?.();
  });
  $("#cp-search-input")?.addEventListener("input", (e) => {
    cpDlgState.search = String(e.target?.value || "");
    renderComposerProjectDialog();
  });

  $("#cp-dlg-body")?.addEventListener("input", (e) => {
    if (e.target?.id === "cp-local-save-name") cpDlgState.localSaveName = e.target.value;
    if (e.target?.id === "cp-gh-bind-name" && cpDlgState.ghBind) cpDlgState.ghBind.name = e.target.value;
  });

  $("#cp-dlg-body")?.addEventListener("change", (e) => {
    const localSel = e.target?.closest?.("[data-cp-local-branch-select]")
      || (e.target?.matches?.("[data-cp-local-branch-select]") || e.target?.id === "cp-local-branch-select" ? e.target : null);
    if (localSel) {
      cpDlgState.localBranch = String(localSel.value || "").trim();
      return;
    }
    const ghSel = e.target?.closest?.("[data-cp-gh-branch-select]")
      || (e.target?.matches?.("[data-cp-gh-branch-select]") ? e.target : null);
    if (ghSel) {
      const id = Number(ghSel.dataset?.cpGhBranchSelect);
      const item = cpDlgState.ghItems.find((x) => x.id === id);
      if (item?.full_name) {
        cpDlgState.ghBranchByRepo.set(String(item.full_name).toLowerCase(), String(ghSel.value || "").trim());
      }
      return;
    }
    const sel = e.target?.closest?.("[data-cp-branch-select]") || (e.target?.matches?.("[data-cp-branch-select]") || e.target?.id === "cp-branch-select" ? e.target : null);
    if (sel) setComposerBranch(sel.value);
  });

  $("#cp-dlg-body")?.addEventListener("click", async (e) => {
    const t = e.target;
    if (t?.closest?.("[data-cp-branch-refresh]")) {
      await ensureComposerBranchesForCurrent({ force: true });
      return;
    }
    if (t?.closest?.("[data-cp-branch-more]")) {
      await ensureComposerBranchesForCurrent({ appendPage: true });
      return;
    }
    if (t?.closest?.("[data-cp-auto]")) {
      setComposerProject({ type: "auto" });
      closeComposerProjectDialog();
      return;
    }
    const openRepoBtn = t?.closest?.("[data-cp-open-repo]");
    if (openRepoBtn) {
      e.preventDefault();
      e.stopPropagation();
      const pid = openRepoBtn.dataset?.cpOpenRepo;
      closeComposerProjectDialog();
      if (pid) location.hash = "#/project/" + encodeURIComponent(pid);
      return;
    }
    const lockProjBtn = t?.closest?.("[data-cp-lock-proj]");
    if (lockProjBtn) {
      const pid = lockProjBtn.dataset?.cpLockProj;
      if (pid) lockRegisteredProject(pid);
      return;
    }
    const localMachineBtn = t?.closest?.("[data-cp-local-machine]");
    if (localMachineBtn) {
      const nextM = fromWireMachineId(localMachineBtn.dataset?.cpLocalMachine);
      if (nextM === cpDlgState.localMachine) return;
      const prevM = cpDlgState.localMachine;
      if (typeof clearDirTreeCache === "function") {
        clearDirTreeCache(prevM);
        clearDirTreeCache(nextM);
      }
      cpDlgState.localMachine = nextM;
      cpDlgState.localCwd = "";
      cpDlgState.localBranch = "";
      cpDlgState.localInspectSeq++;
      cpDlgState.localInspecting = false;
      cpDlgState.localInspect = null;
      cpDlgState.localInspectNote = "";
      cpDlgState.localInspectErr = "";
      cpDlgState.localSaveName = "";
      cpDlgState.localSaveErr = "";
      renderComposerProjectDialog();
      return;
    }
    const pickDirBtn = t?.closest?.("[data-cp-pick-dir]") || t?.closest?.("[data-cp-pick-dir-web]");
    if (pickDirBtn) {
      const isWeb = Boolean(t?.closest?.("[data-cp-pick-dir-web]"));
      const mId = cpDlgState.localMachine;
      const onPicked = (picked) => {
        cpDlgState.localCwd = picked;
        cpDlgState.localSaveName = base(picked) || "新项目";
        cpDlgState.localSaveErr = "";
        inspectDirectoryIntoTarget(cpDlgState, mId, picked, { autoLockIfRegistered: true });
      };
      if (typeof pickDirectoryForMachine === "function") {
        await pickDirectoryForMachine(mId, cpDlgState.localCwd || "~", { preferNative: !isWeb, onPicked });
      }
      return;
    }
    if (t?.closest?.("[data-cp-use-temp]")) {
      if (!cpDlgState.localCwd || cpDlgState.localInspectErr) return;
      const sel = { type: "temp_dir", machine: cpDlgState.localMachine, cwd: cpDlgState.localCwd };
      const isNonGit = Boolean(!cpDlgState.localInspect && cpDlgState.localInspectNote);
      seedComposerBranchCache(sel, cpDlgState.localInspect, { nonGit: isNonGit });
      const branch = String(cpDlgState.localBranch || cpDlgState.localInspect?.branch || "").trim();
      setComposerProject({ ...sel, ...(branch ? { branch } : {}) });
      closeComposerProjectDialog();
      return;
    }
    if (t?.closest?.("[data-cp-save-local]")) {
      await saveLocalDirectoryProject();
      return;
    }
    if (t?.closest?.("[data-cp-goto-settings]")) {
      closeComposerProjectDialog();
      return;
    }
    if (t?.closest?.("[data-cp-gh-load]")) {
      await fetchGithubReposPage(1, { append: false });
      return;
    }
    if (t?.closest?.("[data-cp-gh-more]")) {
      await fetchGithubReposPage((cpDlgState.ghPage || 1) + 1, { append: true });
      return;
    }
    const refreshBindBtn = t?.closest?.("[data-cp-gh-refresh-bind]");
    if (refreshBindBtn) {
      const pid = refreshBindBtn.dataset?.cpGhRefreshBind;
      if (!pid || cpDlgState.ghRefreshBusyId) return;
      cpDlgState.ghRefreshBusyId = pid;
      renderComposerProjectDialog();
      try {
        const res = await api(`/api/projects/${encodeURIComponent(pid)}/github/bind`, {
          method: "POST",
          body: { action: "refresh" },
        });
        if (res?.project) {
          updateProjectInState(res.project);
          const rid = Number(res.project.github_repo_id);
          if (rid > 0) cpDlgState.ghRenamedIds.delete(rid);
        }
        toast("已刷新仓库绑定名称");
        cpDlgState.ghRefreshBusyId = "";
        await fetchGithubReposPage(1, { append: false });
      } catch (err) {
        toast(githubErrorText(ghErrCodeOf(err), err?.message), "attn");
      } finally {
        cpDlgState.ghRefreshBusyId = "";
        renderComposerProjectDialog();
      }
      return;
    }
    const ghBrRefreshBtn = t?.closest?.("[data-cp-gh-branch-refresh]");
    if (ghBrRefreshBtn) {
      const id = Number(ghBrRefreshBtn.dataset?.cpGhBranchRefresh);
      const item = cpDlgState.ghItems.find((x) => x.id === id);
      if (item) await ensureGithubRepoBranches(item.full_name, { defaultBranch: item.default_branch || "", force: true });
      return;
    }
    const ghBrMoreBtn = t?.closest?.("[data-cp-gh-branch-more]");
    if (ghBrMoreBtn) {
      const id = Number(ghBrMoreBtn.dataset?.cpGhBranchMore);
      const item = cpDlgState.ghItems.find((x) => x.id === id);
      if (item) await ensureGithubRepoBranches(item.full_name, { defaultBranch: item.default_branch || "", appendPage: true });
      return;
    }
    const ghConfirmProjBtn = t?.closest?.("[data-cp-gh-confirm-proj]");
    if (ghConfirmProjBtn) {
      const pid = ghConfirmProjBtn.dataset?.cpGhConfirmProj;
      const repoId = Number(ghConfirmProjBtn.dataset?.cpGhRepoId);
      const item = cpDlgState.ghItems.find((x) => x.id === repoId);
      const repoKey = String(item?.full_name || "").toLowerCase();
      const pickedBranch = String(cpDlgState.ghBranchByRepo.get(repoKey) || item?.default_branch || "").trim();
      if (pid) {
        const proj = projectById(pid);
        lockRegisteredProject(pid, { branch: pickedBranch });
        toast(`已锁定已绑定项目「${proj?.name || pid}」`);
      }
      return;
    }
    const ghRepoBtn = t?.closest?.("[data-cp-gh-repo]");
    if (ghRepoBtn) {
      const id = Number(ghRepoBtn.dataset?.cpGhRepo);
      const item = cpDlgState.ghItems.find((x) => x.id === id);
      if (!item) return;
      const nextExpand = cpDlgState.ghExpandedId === id ? 0 : id;
      cpDlgState.ghExpandedId = nextExpand;
      if (cpDlgState.ghBind && cpDlgState.ghBind.repoId !== nextExpand) cpDlgState.ghBind = null;
      if (nextExpand) {
        const repoKey = String(item.full_name || "").toLowerCase();
        const isCurrent = composerProject.type === "github_repo"
          && String(composerProject.github_repo || "").toLowerCase() === repoKey;
        if (isCurrent && composerProject.branch) {
          cpDlgState.ghBranchByRepo.set(repoKey, String(composerProject.branch).trim());
        } else if (!cpDlgState.ghBranchByRepo.has(repoKey)) {
          const initBranch = String(item.default_branch || "").trim();
          if (initBranch) cpDlgState.ghBranchByRepo.set(repoKey, initBranch);
        }
        renderComposerProjectDialog();
        await ensureGithubRepoBranches(item.full_name, { defaultBranch: item.default_branch || "" });
      } else {
        renderComposerProjectDialog();
      }
      return;
    }
    const ghRemoteBtn = t?.closest?.("[data-cp-gh-remote]");
    if (ghRemoteBtn) {
      const repo = ghRemoteBtn.dataset?.cpGhRemote;
      if (repo) {
        const repoKey = String(repo).toLowerCase();
        const matchedItem = cpDlgState.ghItems.find((x) => String(x?.full_name || "").toLowerCase() === repoKey);
        const defaultBranch = String(matchedItem?.default_branch || "").trim();
        const pickedBranch = String(cpDlgState.ghBranchByRepo.get(repoKey) || defaultBranch || "").trim();
        setComposerProject({
          type: "github_repo",
          github_repo: repo,
          ...(pickedBranch ? { branch: pickedBranch } : {}),
          ...(defaultBranch ? { default_branch: defaultBranch } : {}),
        });
        closeComposerProjectDialog();
        ensureComposerBranchesForCurrent();
      }
      return;
    }
    const ghBindStartBtn = t?.closest?.("[data-cp-gh-bind-start]");
    if (ghBindStartBtn) {
      const id = Number(ghBindStartBtn.dataset?.cpGhBindStart);
      const item = cpDlgState.ghItems.find((x) => x.id === id);
      if (!item) return;
      cpDlgState.ghExpandedId = id;
      cpDlgState.ghBind = {
        repoId: item.id,
        fullName: item.full_name,
        machine: defaultLocalMachine(),
        cwd: "",
        inspectSeq: 0,
        inspecting: false,
        inspect: null,
        inspectNote: "",
        inspectErr: "",
        name: defaultRepoName(item.full_name),
        busy: false,
        err: "",
        savedProject: null,
      };
      renderComposerProjectDialog();
      return;
    }
    const ghBindMachineBtn = t?.closest?.("[data-cp-gh-bind-machine]");
    if (ghBindMachineBtn && cpDlgState.ghBind && !cpDlgState.ghBind.savedProject) {
      const nextM = fromWireMachineId(ghBindMachineBtn.dataset?.cpGhBindMachine);
      if (nextM === cpDlgState.ghBind.machine) return;
      const prevM = cpDlgState.ghBind.machine;
      if (typeof clearDirTreeCache === "function") {
        clearDirTreeCache(prevM);
        clearDirTreeCache(nextM);
      }
      cpDlgState.ghBind.machine = nextM;
      cpDlgState.ghBind.cwd = "";
      cpDlgState.ghBind.inspectSeq++;
      cpDlgState.ghBind.inspecting = false;
      cpDlgState.ghBind.inspect = null;
      cpDlgState.ghBind.inspectNote = "";
      cpDlgState.ghBind.inspectErr = "";
      cpDlgState.ghBind.err = "";
      renderComposerProjectDialog();
      return;
    }
    const ghBindPickBtn = t?.closest?.("[data-cp-gh-bind-pick]") || t?.closest?.("[data-cp-gh-bind-pick-web]");
    if (ghBindPickBtn && cpDlgState.ghBind) {
      const isWeb = Boolean(t?.closest?.("[data-cp-gh-bind-pick-web]"));
      const b = cpDlgState.ghBind;
      const onPicked = (picked) => {
        if (cpDlgState.ghBind !== b) return;
        b.cwd = picked;
        b.name = base(picked) || defaultRepoName(b.fullName);
        b.err = "";
        inspectBindDir(b.machine, picked);
      };
      if (typeof pickDirectoryForMachine === "function") {
        await pickDirectoryForMachine(b.machine, b.cwd || "~", { preferNative: !isWeb, onPicked });
      }
      return;
    }
    if (t?.closest?.("[data-cp-gh-bind-cancel]")) {
      cpDlgState.ghBind = null;
      renderComposerProjectDialog();
      return;
    }
    if (t?.closest?.("[data-cp-gh-bind-submit]") || t?.closest?.("[data-cp-gh-bind-retry]")) {
      await registerAndBindGithubRepo();
    }
  });

  renderComposerProjectPill();

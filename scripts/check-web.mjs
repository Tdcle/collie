// Runtime smoke test for Collie's zero-build frontend (highlight.js + quota.js + artifacts.js + app.js).
// Catches Temporal Dead Zone (TDZ) ReferenceErrors, missing globals, CSS class collisions,
// and render crashes across login, #/collie, CSV/PDF artifact cards, quick-reply options,
// pending confirmation bar, offline syntax highlighting, and quota popover.
import fs from "node:fs";
import vm from "node:vm";

function runScenario(authed, initHash = "#/collie?quotas=1") {
  const listeners = new Map();
  let onSuper;
  const makeEl = (id = "") => {
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} },
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!listeners.has(k)) listeners.set(k, []);
        listeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {},
      scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      showModal() { this.open = true; },
      close() { this.open = false; },
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const els = new Map();
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };

  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://101.200.80.58/" + initHash,
      origin: "https://101.200.80.58",
      pathname: "/",
      search: "",
      hash: initHash,
      hostname: "101.200.80.58",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      addEventListener(name, fn) { if (name === "super") onSuper = fn; }
      close() {}
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener() {},
    },
    fetch: async (u) => {
      if (!authed && String(u).includes("/api/session")) {
        return { ok: false, status: 401, statusText: "Unauthorized", headers: { get: () => "" }, json: async () => ({ error: "unauthorized" }) };
      }
      if (String(u).includes("/api/quotas")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            updated_at: new Date().toISOString(),
            machines: [{
              id: "mac", name: "Mac", os: "darwin/arm64", online: true,
              agents: [{ kind: "agy", status: "ok",
                summary_buckets: { gemini: "g", claude: "p", gpt: "p" },
                buckets: [{ id: "g", label: "Gemini · 每周额度", remaining_pct: 79 },
                  { id: "p", label: "Claude / GPT · 每周额度", remaining_pct: 17.4 }],
              }],
            }],
          }),
        };
      }
      if (String(u).includes("/api/super/memory")) {
        const now = new Date().toISOString();
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            dir: "~/.collie/router",
            loaded: 1850,
            up_front: 1420,
            messages_size: 430,
            breakdown: { instructions: 920, index: 500, tasks: 0, messages: 430 },
            budget: 10240,
            dream_at: "04:00",
            dreaming: false,
            last_dream: now,
            next_dream: now,
            dreams: [{ name: "2026-11-24-0530.md", size: 620, text: "精简了常驻指令\n可做成 skill：侧栏原会话续派与核验" }],
            skills: [{
              slug: "collie-resume-sidebar",
              scope: "router",
              name: "collie-resume-sidebar",
              description: "当用户明确指定已有侧栏会话继续工作时使用。",
              text: "---\nname: collie-resume-sidebar\ndescription: 当用户明确指定已有侧栏会话继续工作时使用。\n---\n# 续派到原侧栏会话\n",
              body: "# 续派到原侧栏会话",
              size: 512,
              mod: now,
            }],
            files: [
              { name: "instructions.md", size: 920, mod: now, text: "SFD-Net 返修优先续接原会话。见 notes/sfd-net.md。\n(inferred) 解释方法时先用同一张图讲流程。" },
              { name: "notes/index.md", size: 500, mod: now, text: "sfd-net.md — Windows 论文返修原会话与实验口径" },
              { name: "notes/sfd-net.md", size: 2048, mod: now, text: "# SFD-Net 项目笔记\n\n详细数据与入口。" },
              { name: "messages.md", size: 430, mod: now, text: "- 11-24 17:10 [chat:main] Hub 空间充足" },
            ],
          }),
        };
      }
      if (String(u).includes("/api/super")) {
        const now = new Date().toISOString();
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            router: { alive: true, status: "idle", kind: "agy", model: "gemini-4-neon", machine: "mac" },
            entries: [
              { id: "e1", role: "user", text: "看看上游新更新了什么，还有 https://arxiv.org/abs/2405.06803 这篇：\n第1行\n第2行\n第3行\n第4行\n第5行\n第6行\n第7行\n\n参考链接：\n- [Comparing main...lihuanyu0w0:collie:main · Tdcle/collie](https://github.com/Tdcle/collie/compare/main...lihuanyu0w0%3Acollie%3Amain)", at: now },
              { id: "e1a", role: "collie", interim: true, text: "已派 **sfd-eval** 去拉取对比，跑完向你汇总。", at: now },
              { id: "e1b", role: "event", tone: "spawn", ref: "sfd-eval", text: "sfd-eval 启动：检查上游更新", at: now },
              { id: "e1c", role: "event", tone: "done", ref: "sfd-eval", text: "sfd-eval 回报：已完成对比", at: now },
              {
                id: "e2",
                role: "collie",
                text: "**结论：共 3 项核心更新**。\n\n```metrics\n通过率 | 99.44% | +2.1%\n耗时 | 4.2s | -18%\n```\n\n```steps\n[x] Phase 0 · 基线收口 | 拆分 web/ 模块\n[~] Phase 1B · 聊天交互升级 | 正在验证\n[ ] Phase 2 · 切换验收 | 待执行\n```\n\n> [!TIP]\n> 建议先跑通 `go test` 再推进下一步。\n\n<details>\n<summary>查看详细对比</summary>\n任务｜旧纯原型｜新纯原型｜原编码器\n息肉 357 张｜327｜355（99.44%）｜350\n超声视频 72 段｜70｜72（100%）｜71\n</details>\n\n推理时，若第 \\(d\\) 个域的距离为 \\(r_{d1},r_{d2},r_{d3}\\)，则按下式选域：\n\n\\[\na_d=\\frac{1}{3}\\sum_{j=1}^{3}\\frac{1}{r_{dj}+10^{-6}},\\qquad p_d=\\frac{a_d}{\\sum_b a_b},\\qquad \\hat d=\\arg\\max_d p_d.\n\\]\n\n[5090 完成记录](~/Documents/status_5090.json) · [逐轮数据快照](<C:/Users/26422/Documents/SFD-Net 2/epochs.csv>)\n行内代码路径 `~/reports/eval.html` 与 `C:\\Users\\26422\\SFD-Net 2\\fig1.png` 以及网址 `https://tailscale.com/download`\n离线汇总表见 C:\\Users\\26422\\Documents\\SFD-Net 2\\summary.csv\n```go\nfunc main() { return }\n```\n是否继续启动评估？",
                options: ["继续启动", "先不跑"],
                at: now,
              },
              { id: "e2-stop", role: "event", tone: "info", ref: "sfd-eval", text: "sfd-eval 已停止", at: now },
              { id: "e2-supp", role: "collie", text: "**补充说明：** 刚才额外核对了第 4 组边界样本，结果一致。", at: now },
              { id: "e3-rec", role: "collie", text: "顺手确认一下旧选项（已退场仍可点）：", options: ["保留", "跳过"], pick: { state: "receded", at: now }, at: now },
              { id: "e3-sup", role: "collie", text: "旧的重复提问（已被顶替）：", options: ["继续启动", "先不跑"], pick: { state: "superseded", by: "e2", at: now }, at: now },
              { id: "e3-pick", role: "collie", text: "你拍板我们就开干？", options: ["连续推进 Phase 0 + Phase 1", "只做 Phase 0"], pick: { state: "picked", choice: "连续推进 Phase 0 + Phase 1", at: now }, at: now },
              { id: "e-dream-1", role: "event", tone: "info", ref: "h:dream01", text: "Collie 睡一会儿，回顾最近的对话、整理记忆（做梦）", at: now },
              { id: "e-dream-2", role: "event", tone: "info", text: "Collie 醒了。整理记忆：补齐了实验记录。", at: now },
            ],
            pending: [
              { id: "e2", at: now, summary: "是否继续启动评估？", options: ["继续启动", "先不跑"] },
            ],
            workers: [
              { name: "sfd-eval", kind: "codex", machine: "mac", cwd: "/tmp/sfd", task: "拉取上游变更并执行完整评估脚本", status: "gone", ended: true, session: "s-worker" },
            ],
          }),
        };
      }
      if (String(u).includes("/api/external")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({ sessions: [
            { id: "cx-newer@mac", kind: "codex", machine: "mac", session: "s-newer", title: "普通较新会话", cwd: "/tmp/a", updated: "2026-11-24T10:00:00Z" },
            { id: "cx-worker@mac", kind: "codex", machine: "mac", session: "s-worker", title: "子任务评估会话", cwd: "/tmp/w", updated: "2026-11-24T10:05:00Z" },
            { id: "cx-yesterday-worker@mac", kind: "codex", machine: "mac", session: "s-yesterday-worker", title: "昨日派出历史会话", cwd: "/tmp/yw", updated: "2026-11-23T22:00:00Z" },
            { id: "cx-older-pinned@mac", kind: "codex", machine: "mac", session: "s-pinned", title: "置顶核心会话", cwd: "/tmp/b", updated: "2026-11-20T08:00:00Z" },
          ] }),
        };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({
          ok: true,
          machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex"] }],
          agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [],
          session_meta: {
            "s:codex:mac:s-pinned": { pinned: true, pinned_at: 1795488000000 },
            "s:codex:mac:s-yesterday-worker": { collie_worker: true },
          },
        }),
      };
    },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  const jsFiles = fs.readdirSync("web/js").filter((f) => f.endsWith(".js")).sort();
  const appJS = '/* Collie — web console + super-agent for herdr. No build step, no framework. */\n(() => {\n  "use strict";\n'
    + jsFiles.map((f) => fs.readFileSync("web/js/" + f, "utf8")).join("")
    + "})();\n";
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  return { getEl, listeners, updateRouter: router => onSuper({ data: JSON.stringify({ router, workers: [], entries: [] }) }) };
}

// 1. Unauthenticated visitor must see #login!
const unauth = runScenario(false);
await new Promise((r) => setTimeout(r, 30));
if (unauth.getEl("#login").hidden !== false) {
  throw new Error("Expected #login to be visible when /api/session returns 401");
}

// 2. Authenticated user on #/collie?quotas=1 must see #app, #v-collie, non-colliding is-table CSV badge,
//    syntax-highlighted Go codeblock, quick-reply buttons, pending bar, and #quota-pop!
const auth = runScenario(true);
await new Promise((r) => setTimeout(r, 50));
if (auth.getEl("#app").hidden !== false || auth.getEl("#v-collie").hidden !== false) {
  throw new Error("Expected #app and #v-collie to be visible when authenticated");
}
const threadHTML = auth.getEl("#super-thread").innerHTML;
if (!threadHTML.includes("artifact-cards") || !threadHTML.includes("art-badge is-table")) {
  throw new Error("Expected artifact-cards with non-colliding 'art-badge is-table' for unlinked spaced CSV");
}
if (threadHTML.includes("status_5090.json") && threadHTML.includes('data-art-open="~/Documents/status_5090.json"')) {
  throw new Error("Regression: inline-linked [5090 完成记录](.../status_5090.json) must NOT render a duplicate artifact card!");
}
if (threadHTML.includes('data-art-open="C:/Users/26422/Documents/SFD-Net 2/epochs.csv"')) {
  throw new Error("Regression: inline-linked [逐轮数据快照](<.../epochs.csv>) must NOT render a duplicate artifact card!");
}
if (!fs.readFileSync("web/index.html", "utf8").includes('id="fv-dl"') || !fs.readFileSync("web/index.html", "utf8").includes('id="spm-pin"')) {
  throw new Error("Expected top-right download button #fv-dl and standalone pin menu item #spm-pin");
}
if (!threadHTML.includes('class="u-fold"') || !threadHTML.includes("展开全文（共 8 行）")) {
  throw new Error("Expected long user message (>6 lines / >260 chars) to render collapsible .u-fold with line count");
}
const sideListHTML = auth.getEl("#session-list").innerHTML;
if (!sideListHTML.includes("is-pinned") || !sideListHTML.includes("pin-mark") || sideListHTML.indexOf("置顶核心会话") > sideListHTML.indexOf("普通较新会话")) {
  throw new Error("Expected pinned standalone session to render with .pin-mark and sort above newer unpinned sessions");
}
if (!sideListHTML.includes("子任务评估会话") || !sideListHTML.includes("昨日派出历史会话") || (sideListHTML.match(/by-collie/g) || []).length < 2 || !auth.getEl("#sf-hide-collie")) {
  throw new Error("Expected both today and yesterday Collie-dispatched worker sessions to carry .by-collie badge");
}
for (const fn of (auth.listeners.get("#session-filter:click") || [])) {
  fn({ target: { closest: (s) => s === "[data-hide-collie]" ? {} : null } });
}
const filteredSideHTML = auth.getEl("#session-list").innerHTML;
if (filteredSideHTML.includes("子任务评估会话") || filteredSideHTML.includes("昨日派出历史会话") || !filteredSideHTML.includes("普通较新会话") || !filteredSideHTML.includes("置顶核心会话")) {
  throw new Error("Expected clicking #sf-hide-collie to hide both today and yesterday Collie-dispatched worker sessions while keeping user sessions");
}
if (threadHTML.includes("art-badge sheet")) {
  throw new Error("Regression: 'art-badge sheet' collides with dialog.sheet!");
}
if (!threadHTML.includes("hl-k") || !threadHTML.includes('data-lang="go"')) {
  throw new Error("Expected offline syntax highlighting in Markdown fenced codeblocks");
}
if (!threadHTML.includes("reply-opts") || !threadHTML.includes('data-opt="继续启动"') || !threadHTML.includes('data-toggle-inline="e2"')) {
  throw new Error("Expected quick-reply --opt buttons and inline free-input toggle in #super-thread");
}
if (!threadHTML.includes('class="md-metrics"') || !threadHTML.includes('class="md-steps"') || !threadHTML.includes('class="md-callout is-tip"') || !threadHTML.includes('class="md-fold"')) {
  throw new Error("Expected Phase 1B Rich Blocks (metrics, steps, callout, details fold) in #super-thread");
}
if (!threadHTML.includes("is-dispatch expandable") || !threadHTML.includes('data-ev-toggle="e1b"') || !threadHTML.includes("拉取上游变更并执行完整评估脚本")) {
  throw new Error("Expected collapsible dispatch card with toggle and detail body for spawn event");
}
if (!threadHTML.includes("decision-wrap is-receded") || !threadHTML.includes("reply-receipt is-superseded") || !threadHTML.includes('data-superseded-goto="e2"') || !threadHTML.includes("连续推进 Phase 0 + Phase 1")) {
  throw new Error("Expected smart_pending (is-receded), dup_opts (is-superseded + goto), and picked reply-receipt in #super-thread");
}
if (auth.getEl("#pending-wrap").hidden !== false || !auth.getEl("#pending-bar").innerHTML.includes("待你确认")) {
  throw new Error("Expected #pending-bar to be visible for unanswered --opt message");
}
if (!auth.getEl("#quota-pop").innerHTML.includes("模型剩余用量")) {
  throw new Error("Expected #quota-pop to render quota summary");
}
if (!threadHTML.includes("u-link-card") || !threadHTML.includes("u-url-pill")) {
  throw new Error("Expected smart user link card (u-link-card) and inline URL pill (u-url-pill)");
}
if (!threadHTML.includes('class="math-block"') || !threadHTML.includes('class="math-inline"') || !threadHTML.includes("<mfrac>") || !threadHTML.includes("<munderover>") || !threadHTML.includes('<mover accent="true">')) {
  throw new Error("Expected LaTeX display/inline MathML rendering (<mfrac>, <munderover>, <mover>)");
}
if (!threadHTML.includes("collie-proc") || !threadHTML.includes("1 条中间进展 · 2 条调度轨迹") || !threadHTML.includes("md-table")) {
  throw new Error("Expected settled Collie turn to fold interim replies & events into .collie-proc and render GFM md-table in final summary");
}
const procCloseIdx = threadHTML.indexOf("</details>");
const mainAnswerIdx = threadHTML.indexOf("结论：共 3 项核心更新");
const suppAnswerIdx = threadHTML.indexOf("刚才额外核对了第 4 组边界样本");
const dreamWakeIdx = threadHTML.indexOf("Collie 醒了。整理记忆");
if (procCloseIdx < 0 || mainAnswerIdx < procCloseIdx || suppAnswerIdx < procCloseIdx || dreamWakeIdx < procCloseIdx) {
  throw new Error("Regression: main conclusion, supplementary non-interim reply, and dream summary MUST stay outside .collie-proc!");
}
if (!threadHTML.includes('class="fpath code-fpath"') || !threadHTML.includes('data-path="~/reports/eval.html"') || !threadHTML.includes('data-path="C:\\Users\\26422\\SFD-Net 2\\fig1.png"') || !threadHTML.includes('class="url code-url"')) {
  throw new Error("Expected inline-code Unix & Windows paths (`~/reports/eval.html`, `C:\\Users\\26422\\SFD-Net 2\\fig1.png`) and URLs to render as clickable .code-fpath / .code-url links");
}
if (!auth.getEl("#v-file") || !auth.getEl("#fv-wide") || !auth.getEl("#super-jump") || !auth.getEl("#ilb-prev") || !auth.getEl("#ilb-next")) {
  throw new Error("Expected #v-file wide reader, #fv-wide button, #super-jump button, and #ilb-prev/#ilb-next lightbox gallery controls in DOM");
}
const cssFiles = fs.readdirSync("web/css").filter((f) => f.endsWith(".css")).sort();
const cssText = cssFiles.map((f) => fs.readFileSync("web/css/" + f, "utf8")).join("");
if (/\.item\.active\s*>\s*\.dot[^{]*\{[^}]*opacity:\s*0/.test(cssText)) {
  throw new Error("Regression: active sidebar session item must NOT hide working spinner (.dot)!");
}

// 3. Memory & Skills Studio (#/memory) must render SVG flowchart ONLY on active tab, compact instructions, and Hub Skills tab!
const memView = runScenario(true, "#/memory");
await new Promise((r) => setTimeout(r, 50));
const memHTML = memView.getEl("#panel-body").innerHTML;
if (!memHTML.includes("mem-flow-svg") || !memHTML.includes("mem-ins-list") || !memHTML.includes("mem-infer-tag") || !memHTML.includes("data-mem-note=\"notes/sfd-net.md\"")) {
  throw new Error("Expected #/memory active tab to render SVG flowchart, compact instructions list, inferred tag, and clickable note links");
}
for (const fn of (memView.listeners.get("#panel-body:click") || [])) {
  await fn({ target: { closest: (s) => s === "[data-mem-jump]" ? { dataset: { memJump: "skills" } } : null } });
}
const skillsHTML = memView.getEl("#panel-body").innerHTML;
if (skillsHTML.includes("mem-bento") || skillsHTML.includes("mem-flow-svg")) {
  throw new Error("Expected non-active tabs (skills/notes/archive) NOT to repeat top mem-bento or flowchart");
}
if (!skillsHTML.includes("collie-resume-sidebar") || !skillsHTML.includes("Collie 中枢自用 Skill") || !skillsHTML.includes("续派到原侧栏会话")) {
  throw new Error("Expected #/memory skills tab to render Hub-managed collie-resume-sidebar skill details");
}
const inlineBtn = { dataset: { toggleInline: "e2" } };
for (const fn of (auth.listeners.get("#super-thread:click") || [])) {
  await fn({ preventDefault() {}, target: { closest: (s) => s === "[data-toggle-inline]" ? inlineBtn : null } });
}
const openThreadHTML = auth.getEl("#super-thread").innerHTML;
if (!openThreadHTML.includes("decision-wrap is-inline-open") || openThreadHTML.includes('value="')) {
  throw new Error("Expected opened inline decision input without interpolating draft value into superSig HTML");
}
const fakeSendBtn = { disabled: true };
const fakeInp = {
  dataset: { inlineInput: "e2" },
  value: "先只跑息肉子集",
  closest: (s) => s === "input[data-inline-input]" ? fakeInp : (s === "form.reply-inline" ? { querySelector: () => fakeSendBtn } : null),
};
for (const fn of (auth.listeners.get("#super-thread:input") || [])) {
  fn({ target: fakeInp });
}
if (fakeSendBtn.disabled !== false) {
  throw new Error("Expected typing in inline decision input to enable .reply-inline-send");
}
const pill = auth.getEl("#quota-pill");
if (pill.hidden || pill.textContent !== "79%") throw new Error("Expected Gemini quota on first render");
for (const [model, value] of [["claude-opus", "17.4%"], ["unknown", ""], ["gemini-4-neon", "79%"]]) {
  auth.updateRouter({ alive: true, status: "idle", kind: "agy", machine: "mac", model });
  if (pill.textContent !== value || pill.hidden !== !value) throw new Error("Wrong quota after switch to " + model);
}
console.log("Frontend runtime smoke test passed (login + #/collie + #/memory architecture & skills + CSV is-table + syntax highlight + smart link cards + active dot + pending --opt + quotas).");

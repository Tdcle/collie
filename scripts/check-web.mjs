// Runtime smoke test for Collie's zero-build frontend (highlight.js + quota.js + artifacts.js + app.js).
// Catches Temporal Dead Zone (TDZ) ReferenceErrors, missing globals, CSS class collisions,
// and render crashes across login, #/collie, CSV/PDF artifact cards, quick-reply options,
// pending confirmation bar, offline syntax highlighting, and quota popover.
import fs from "node:fs";
import vm from "node:vm";
import assert from "node:assert/strict";

const jsFiles = fs.readdirSync("web/js").filter((f) => f.endsWith(".js")).sort();
const appJS = '/* Collie — web console + super-agent. No build step, no framework. */\n(() => {\n  "use strict";\n'
  + jsFiles.map((f) => fs.readFileSync("web/js/" + f, "utf8")).join("")
  + "})();\n";

// Preserve the actual bundle bytes, including CRLF in Windows checkouts.
function withFixture(source, fields = "mdRender, artifactUI, routeReq") {
  const boot = /  boot\(\);\r?\n\}\)\(\);\s*$/;
  assert.match(source, boot, "Missing final boot() call for the browser fixture");
  return source.replace(boot, `  window.fixture = { ${fields} };\n$&`);
}

for (const eol of ["\n", "\r\n"]) {
  const tail = '  boot();' + eol + '})();\n';
  assert.equal(withFixture(tail), "  window.fixture = { mdRender, artifactUI, routeReq };\n" + tail);
}

// The browser owns the original transfer. Stub only metadata and native
// navigation so an accidental fetch/blob path fails this check.
{
  let clicked, submitted;
  const document = {
    body: { append() {} }, addEventListener() {},
    createElement: () => ({
      fields: {}, remove() {}, click() { clicked = this; }, submit() { submitted = this; },
      append(input) { this.fields[input.name] = input.value; },
    }),
  };
  const ctx = { document, window: {}, URL, URLSearchParams };
  vm.runInNewContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx);
  const path = "~/临时 视频.MP4";
  for (const ext of ["mp4", "MOV", "webm", "m4v"]) assert(ctx.window.CollieArtifacts.isVideoPath("样本." + ext));
  assert(!ctx.window.CollieArtifacts.isVideoPath("样本.mp4.zip"));
  const deps = {
    findFile: async () => ({ kind: "video", machine: "win", size: 105000000 }),
    routeReq: url => ({ url }), toast: msg => { throw new Error(msg); },
    esc: String, tilde: String, fmtSize: String, getMachinesCount: () => 1,
  };
  const ui = ctx.window.CollieArtifacts.initArtifacts(deps);
  await ui.downloadArtifact(path);
  const q = new URL(clicked.href, "https://hub.example").searchParams;
  assert.equal(q.get("path"), path);
  assert.equal(q.get("machine"), "win");
  assert.equal(q.get("download"), "1");
  const body = { querySelector: () => null };
  await ui.renderRichFilePane(path, await deps.findFile(), null, { body, pathEl: {} });
  assert.match(body.innerHTML, /下载原件/);
  const remote = ctx.window.CollieArtifacts.initArtifacts({ ...deps, routeReq: url => ({
    url: "https://remote.example" + url, hub: { token: "test-only" },
  }) });
  await remote.downloadArtifact(path, "win");
  assert.equal(submitted.method, "post");
  assert.equal(submitted.action, "https://remote.example/api/file/download");
  assert.deepEqual(submitted.fields, { machine: "win", path, token: "test-only" });
}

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
  const timerFormEl = getEl("#timer-form");
  timerFormEl.dataset.mode = "weekdays";
  timerFormEl.clock = { value: "09:00" };
  timerFormEl.every_n = { value: "2" };
  timerFormEl.every_u = { value: "h" };
  timerFormEl.at = { value: "" };
  timerFormEl.text = { value: "" };
  timerFormEl.target = { selectedOptions: [{ textContent: "Collie" }] };

  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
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
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener(name, fn) { if (name === "super") onSuper = fn; }
      close() { this.readyState = 2; }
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
      if (String(u).includes("/api/super/eval")) {
        const win = new URL(String(u), "https://101.200.80.58").searchParams.get("window") || "24h";
        const isWarn = win === "24h";
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            window: win,
            generated_at: new Date().toISOString(),
            overall_status: isWarn ? "warn" : "healthy",
            sections: [
              {
                id: "dispatch", label: "调度闭环健康", active: true,
                metrics: [
                  { id: "dispatch_first_success", label: "派发一次成功率", value: 100, display: "100.0% (5/5)", expected: "≥95%", status: "ok", sample_count: 5, hint: "按已有启动回执统计。" },
                  { id: "unconfirmed_tasks", label: "悬挂任务", value: isWarn ? 1 : 0, display: isWarn ? "1" : "0", expected: "= 0", status: isWarn ? "warn" : "ok", sample_count: 5, hint: "检查当前 attempt 的 start/deliver 回执与节点连接。" },
                  { id: "delivery_p50_s", label: "首轮投递 P50", value: null, display: "—", expected: "<25s", status: "nodata", sample_count: 0, hint: "从派发到首次 attempt 确认收到首轮提示。" },
                ],
              },
              {
                id: "runtime", label: "底层运行水位", active: true,
                metrics: [
                  { id: "win_online_pct", label: "Windows 节点当前在线率", value: 100, display: "100.0% (1/1)", expected: "≥95%", status: "ok", sample_count: 1, hint: "分母为已知 Windows 节点。" },
                  { id: "sse_active", label: "SSE 活跃连接数", value: 2, display: "2", expected: "观察值", status: "ok", sample_count: 1, hint: "当前 Hub 上已建立的事件流。" },
                ],
              },
              { id: "memory", label: "记忆与注入效果", active: true, metrics: [] },
              { id: "delivery", label: "模型交付与效率", active: true, metrics: [{ id: "delivery_first_pass_pct", label: "首交验收通过率", display: "75.0% (3/4)", expected: "≥75%", status: "ok", sample_count: 4 }] },
            ],
            anomalies: isWarn ? [
              { id: "unconfirmed_tasks", severity: "warn", title: "悬挂任务", detail: "1（预期 = 0）。检查当前 attempt 的 start/deliver 回执与节点连接。", task_id: "t_42", cli_hint: "collie ledger events --task t_42" },
            ] : [],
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
            budget: 13 * 1024,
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
              { name: "notes/sfd-net.md", size: 2048, mod: now, text: "# SFD-Net 项目笔记\n\n**详细数据与入口**。" },
              { name: "messages.md", size: 430, mod: now, text: "# Recent replies\n\n- 11-24 17:10 [chat:main] **已修复 `main`！ ```metrics 事件日 ...\n- 11-24 17:11 [chat:main] <保留> [日报](https://example.org/trunc…" },
              { name: "tasks/done/old-task.md", size: 320, mod: now, text: "# 旧结项任务\n\n已完成验证。" },
              { name: "archive/audit-2026-12.md", size: 640, mod: now, text: "# 历史审计归档\n\n已归档摘要。" },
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
                text: "```metrics\n<metric-label> | <metric-value> | <metric-delta>\n```\n\n" + "**结论：共 3 项核心更新**。\n\n```metrics\n通过率 | 99.44% | +2.1%\n耗时 | 4.2s | -18%\n```\n\n```metrics\n目标分支 | origin/main (已同步)\n验收视口 | 桌面 1440px + 移动 390px\n```\n\n```metrics\n修改文件 | D:\\DeskBox\\文件夹\\大论文\\wlc_大论文v2.docx (4.91 MB)\n修改前备份 | D:\\DeskBox\\文件夹\\大论文\\backup\\wlc_大论文v2_收口对比口径与全稿体检前备份.docx\n公式与跨章校验 | 式 (5-1)–(5-20)、图表编号与跨章核心数值 100% 一致\n5090 D 参数消融 | 后台正常推进中（稍早 13:59 已完成 5/30 组）\n```\n\n```steps\n[x] Phase 0 · 基线收口 | 拆分 web/ 模块\n[~] Phase 1B · 聊天交互升级 | 正在验证\n[ ] Phase 2 · 切换验收 | 待执行\n```\n\n> [!TIP]\n> 建议先跑通 `go test` 再推进下一步。\n\n<details>\n<summary>查看详细对比</summary>\n任务｜旧纯原型｜新纯原型｜原编码器\n息肉 357 张｜327｜355（99.44%）｜350\n超声视频 72 段｜70｜72（100%）｜71\n</details>\n\n推理时，若第 \\(d\\) 个域的距离为 \\(r_{d1},r_{d2},r_{d3}\\)，则按下式选域：\n\n\\[\na_d=\\frac{1}{3}\\sum_{j=1}^{3}\\frac{1}{r_{dj}+10^{-6}},\\qquad p_d=\\frac{a_d}{\\sum_b a_b},\\qquad \\hat d=\\arg\\max_d p_d.\n\\]\n\n[5090 完成记录](~/Documents/status_5090.json) · [逐轮数据快照](<C:/Users/26422/Documents/SFD-Net 2/epochs.csv>)\n行内代码路径 `~/reports/eval.html` 与 `C:\\Users\\26422\\SFD-Net 2\\fig1.png` 以及网址 `https://tailscale.com/download`\n离线汇总表见 C:\\Users\\26422\\Documents\\SFD-Net 2\\summary.csv\n```go\nfunc main() { return }\n```\n是否继续启动评估？",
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
  vm.runInContext(withFixture(appJS, "mdRender, artifactUI, routeReq, evalHTML"), ctx, { filename: "web/app.js" });
  return { fixture: ctx.fixture, getEl, listeners, updateRouter: router => onSuper({ data: JSON.stringify({ router, workers: [], entries: [] }) }) };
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
// Inert fixtures: text must survive Markdown, math, file titles and CSV as text.
{
  const { mdRender, artifactUI, routeReq } = auth.fixture;
  const literal = "<sample-note> & \"quoted\"";
  const html = mdRender("# " + literal + "\n\n[标签](odd:sample)\n\n```txt\n" + literal + "\n```\n\n$\\frac{a}{\\sqrt{b}}$");
  assert(!html.includes("<sample-note>") && !html.includes('href="odd:') && html.includes("&lt;sample-note&gt;") && html.includes("<math"));
  const body = { classList: { add() {}, remove() {} }, querySelector: () => null, querySelectorAll: () => [] };
  const opts = { body, pathEl: {}, setHead() {} };
  await artifactUI.renderRichFilePane("fixture.csv", { kind: "csv", text: "head,value\ntext,<sample-note>", size: 30 }, null, opts);
  assert(body.innerHTML.includes("&lt;sample-note&gt;") && !body.innerHTML.includes("<sample-note>"));
  await artifactUI.renderRichFilePane(literal + ".html", { kind: "html", text: "<p>sample</p>", size: 13, blob: { size: 13 } }, null, opts);
  assert(body.innerHTML.includes('sandbox=""') && !body.innerHTML.includes("allow-scripts") && body.innerHTML.includes('data-html-mode="interactive"'));
  assert(!body.innerHTML.includes("<sample-note>"));
  assert.equal(routeReq("/api/file?path=a!other").hub, null);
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
if (!threadHTML.includes('data-layout="kpi" data-cols="2"') || !threadHTML.includes('data-layout="compact" data-cols="2"') || !threadHTML.includes('data-layout="list" data-cols="1"')) {
  throw new Error("Expected adaptive metrics layouts (kpi, compact, list) in #super-thread");
}
if (!threadHTML.includes('class="md-metric-delta is-pos"') || !threadHTML.includes('class="md-metric-delta is-neg"')) {
  throw new Error("Expected positive/negative delta highlight classes in metrics block");
}
for (const tag of ["metric-label", "metric-value", "metric-delta"]) {
  if (!threadHTML.includes("&lt;" + tag + "&gt;") || threadHTML.includes("<" + tag + ">")) {
    throw new Error("Expected metrics to escape markup in " + tag);
  }
}
if (!threadHTML.includes('data-path="D:\\DeskBox\\文件夹\\大论文\\wlc_大论文v2.docx"')) {
  throw new Error("Expected Chinese Windows file path inside metrics list block to render as clickable .fpath link");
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
if (!threadHTML.includes("collie-proc") || !threadHTML.includes("1 条进展 · 2 项调度") || !threadHTML.includes("md-table")) {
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
// The CSS only applies if fenced examples leave a real closing details tag.
{
  const ticks = "\x60".repeat(3);
  const { mdRender } = auth.fixture;
  const fold = (...lines) => ["<details>", "<summary>Example</summary>", ...lines, "</details>", "", "Outside"].join("\n");
  for (const mark of [ticks, "~~~"]) {
    for (const [outer, inner] of [[mark, mark], [mark, mark + mark[0]], [mark + mark[0], mark]]) {
      const src = fold(outer + "markdown", inner + "js", "let a = 1", inner, "Tail", outer);
      for (const streaming of [false, true]) {
        const html = mdRender(src, streaming);
        assert.match(html, /<details class="md-fold"><summary>Example<\/summary>[\s\S]*Tail[\s\S]*<\/code>[\s\S]*<\/details>[\s\S]*<p>Outside<\/p>/);
        assert.equal((html.match(/class="codeblock/g) || []).length, 1);
      }
    }
  }
  const partial = fold(ticks + "md", ticks + "js", "partial", ticks);
  assert.match(mdRender(partial), /<\/details>[\s\S]*<p>Outside<\/p>/);
  assert.match(mdRender(partial, true), /&lt;\/details&gt;/);
  assert.match(mdRender(fold("Text", ticks)), /<details class="md-fold">/);
  assert.match(mdRender([ticks + "js", ticks + "text", ticks, "Outside"].join("\n")), /<p>Outside<\/p>/);
}
if (!/details\.md-fold:not\(\[open\]\)\s*>\s*:not\(summary\)\s*\{\s*display:\s*none;\s*\}/.test(cssText) ||
    !/details\.md-fold:not\(\[open\]\)::details-content\s*\{\s*display:\s*none;\s*block-size:\s*0;\s*overflow:\s*clip;\s*\}/.test(cssText)) {
  throw new Error("Closed Markdown folds must hide children and collapse the details content box");
}
if (/\.item\.active\s*>\s*\.dot[^{]*\{[^}]*opacity:\s*0/.test(cssText)) {
  throw new Error("Regression: active sidebar session item must NOT hide working spinner (.dot)!");
}

// 3. Memory & Skills Studio (#/memory) must render SVG flowchart ONLY on active tab, compact instructions, and Hub Skills tab!
const memView = runScenario(true, "#/memory");
await new Promise((r) => setTimeout(r, 50));
const memHTML = memView.getEl("#panel-body").innerHTML;
assert(memHTML.includes("建议上限 13.0 KB") && memHTML.includes("任务索引") && !memHTML.includes("零 Token 消耗"), "Memory panel must use the API budget and distinguish the task digest");
if (!memHTML.includes("<p>Recent replies</p><ul><li>11-24 17:10 [chat:main] 已修复 main！ [代码块]</li><li>11-24 17:11 [chat:main] &lt;保留&gt; 日报</li></ul>")) {
  throw new Error("Expected independent, escaped plain-text replies in the legacy snapshot");
}
for (const fn of (memView.listeners.get("#panel-body:click") || [])) {
  await fn({ target: { closest: (s) => s === "[data-mem-jump]" ? { dataset: { memJump: "notes" } } : null } });
}
if (!memView.getEl("#panel-body").innerHTML.includes("<strong>详细数据与入口</strong>")) {
  throw new Error("Expected topic notes to retain Markdown formatting");
}
if (!memHTML.includes("mem-flow-svg") || !memHTML.includes("mem-ins-list") || !memHTML.includes("mem-infer-tag") || !memHTML.includes("data-mem-note=\"notes/sfd-net.md\"")) {
  throw new Error("Expected #/memory active tab to render SVG flowchart, compact instructions list, inferred tag, and clickable note links");
}
if (!memHTML.includes("云端记忆仅服务主脑；项目规范由仓库 AGENTS.md / .agents/skills/ 自带")) {
  throw new Error("Expected #/memory active tab to explain Hub memory vs repo AGENTS.md/.agents/skills/");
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
for (const fn of (memView.listeners.get("#panel-body:click") || [])) {
  await fn({ target: { closest: (s) => s === "[data-mem-jump]" ? { dataset: { memJump: "archive" } } : null } });
}
const archiveHTML = memView.getEl("#panel-body").innerHTML;
if (archiveHTML.includes("mem-bento") || archiveHTML.includes("mem-flow-svg")) {
  throw new Error("Expected #/memory archive tab NOT to repeat top mem-bento or flowchart");
}
if (!archiveHTML.includes('data-mem-archive-group="dreams"') || !archiveHTML.includes('data-mem-archive-group="done"') || !archiveHTML.includes('data-mem-archive-group="docs"')) {
  throw new Error("Expected #/memory archive tab to render collapsible groups for dreams, tasks/done, and archive docs");
}
if (!archiveHTML.includes("已归档 · 1 篇") || !archiveHTML.includes("已归档 · 1 项")) {
  throw new Error("Expected #/memory archive groups to display concise Chinese count badges");
}
if (/data-mem-archive-group="[^"]+"\s+open/.test(archiveHTML) || /<details class="mem-fold"\s+open/.test(archiveHTML)) {
  throw new Error("Expected #/memory archive groups and items to be collapsed by default");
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
  closest: (s) => s === "[data-inline-input]" ? fakeInp : (s === "form.reply-inline" ? { querySelector: () => fakeSendBtn } : null),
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
  await Promise.resolve();
  if (pill.textContent !== value || pill.hidden !== !value) throw new Error(`Wrong quota after switch to ${model}: got text=${JSON.stringify(pill.textContent)} hidden=${pill.hidden}`);
}
// 4. Named SSE ping heartbeat + foreground/zombie recovery + de1d819 receipts + de08d54 --opt inline focus & IME preservation.
async function runSSERecoveryTests() {
  const RealDate = Date;
  let nowMs = 1_800_000_000_000;
  class FakeDate extends RealDate {
    constructor(...args) { super(...(args.length ? args : [nowMs])); }
    static now() { return nowMs; }
  }

  const docListeners = new Map();
  const winListeners = new Map();
  const elListeners = new Map();
  const intervals = [];
  const esList = [];
  let superFetchCount = 0;
  let stateFetchCount = 0;

  const isoAt = (offsetMs = 0) => new RealDate(nowMs + offsetMs).toISOString();
  let superSnapshot = {
    router: { alive: true, status: "idle", kind: "agy", model: "gemini-4-neon", machine: "mac" },
    queued: 1,
    queued_router: 1,
    delivery: { u1: "queued" },
    entries: [
      { id: "u1", role: "user", text: "请核对 SSE 心跳恢复", at: isoAt(-60000) },
      { id: "e2", role: "collie", text: "是否继续执行？", options: ["继续执行", "先停一下"], at: isoAt(-30000) },
    ],
    pending: [{ id: "e2", at: isoAt(-30000), summary: "是否继续执行？", options: ["继续执行", "先停一下"] }],
    workers: [],
  };

  // Minimal DOM node with child list links so patchSuperAroundActiveInline executes for real.
  function makeNode(tag = "div", id = "") {
    const node = {
      nodeType: 1,
      tagName: tag.toUpperCase(),
      id,
      hidden: true,
      value: "",
      textContent: "",
      _innerHTML: "",
      title: "",
      href: "",
      open: false,
      disabled: false,
      className: "",
      dataset: {},
      style: { setProperty() {} },
      _classes: new Set(),
      classList: {
        add(...cs) { cs.forEach((c) => node._classes.add(c)); },
        remove(...cs) { cs.forEach((c) => node._classes.delete(c)); },
        toggle(c, force) {
          const on = force === undefined ? !node._classes.has(c) : Boolean(force);
          if (on) node._classes.add(c); else node._classes.delete(c);
          return on;
        },
        contains(c) { return node._classes.has(c); },
      },
      _children: [],
      get children() { return this._children; },
      get childElementCount() { return this._children.length; },
      get firstChild() { return this._children[0] || null; },
      get nextSibling() {
        if (!this.parentElement?._children) return null;
        const i = this.parentElement._children.indexOf(this);
        return i >= 0 && i + 1 < this.parentElement._children.length ? this.parentElement._children[i + 1] : null;
      },
      get outerHTML() { return this._outerHTML || `<${tag} id="${this.id}">${this._innerHTML}</${tag}>`; },
      get innerHTML() { return this._innerHTML; },
      set innerHTML(v) {
        this._innerHTML = String(v ?? "");
        this._children = [];
        // Parse top-level markers used by patchSuperAroundActiveInline in tests.
        const rowRe = /<div class="(?:mine|say|time-sep|event)[^"]*"[\s\S]*?(?=<div class="(?:mine|say|time-sep|event)|$)/g;
        let m;
        while ((m = rowRe.exec(this._innerHTML))) {
          const chunk = m[0];
          const row = makeNode("div");
          row._outerHTML = chunk;
          row._innerHTML = chunk;
          row.parentElement = this;
          row.parentNode = this;
          const decMatch = /data-decision="([^"]+)"/.exec(chunk);
          if (decMatch) {
            row._decisionId = decMatch[1];
            const dec = makeNode("div");
            dec.dataset.decision = decMatch[1];
            dec.parentElement = row;
            dec.parentNode = row;
            if (chunk.includes("decision-wrap is-receded") || chunk.includes("is-receded")) dec.classList.add("is-receded");
            const inp = makeNode("textarea");
            inp.dataset.inlineInput = decMatch[1];
            inp.parentElement = dec;
            inp.parentNode = dec;
            row._decEl = dec;
            row._inlineInp = inp;
          }
          this._children.push(row);
        }
      },
      scrollTop: 0, scrollHeight: 600, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${this.id}:${ev}`;
        if (!elListeners.has(k)) elListeners.set(k, []);
        elListeners.get(k).push(fn);
      },
      removeEventListener() {},
      append(...nodes) { for (const n of nodes) this.appendChild(n); },
      appendChild(n) {
        if (!n || typeof n !== "object") return n;
        n.remove?.();
        n.parentElement = this;
        n.parentNode = this;
        this._children.push(n);
        return n;
      },
      insertBefore(n, ref) {
        if (!n || typeof n !== "object") return n;
        n.remove?.();
        n.parentElement = this;
        n.parentNode = this;
        const idx = this._children.indexOf(ref);
        if (idx >= 0) this._children.splice(idx, 0, n);
        else this._children.push(n);
        return n;
      },
      after() {},
      remove() {
        const p = this.parentElement;
        if (p?._children) {
          const i = p._children.indexOf(this);
          if (i >= 0) p._children.splice(i, 1);
        }
        this.parentElement = null;
        this.parentNode = null;
      },
      contains(target) {
        let cur = target;
        while (cur) {
          if (cur === this) return true;
          cur = cur.parentElement;
        }
        return false;
      },
      insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {},
      focus() { ctx.document.activeElement = this; },
      select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 100, right: 900, bottom: 140, width: 80, height: 32 }; },
      querySelector(sel) {
        const mDec = /^\.decision-wrap\[data-decision="([^"]+)"\]$/.exec(sel);
        if (mDec) {
          const r = this._children.find((c) => c._decisionId === mDec[1]);
          return r?._decEl || null;
        }
        const mInp = /\[data-inline-input="([^"]+)"\]/.exec(sel);
        if (mInp) {
          const r = this._children.find((c) => c._decisionId === mInp[1]);
          return r?._inlineInp || null;
        }
        if (sel === ".reply-opts" || sel === ".reply-inline-send") return null;
        return getEl(sel);
      },
      querySelectorAll(sel) {
        if (sel === "[data-inline-input]") {
          return this._children.map((c) => c._inlineInp).filter(Boolean);
        }
        return [];
      },
      closest(sel) {
        if (sel === "[data-inline-input]" && this.dataset?.inlineInput) return this;
        return null;
      },
      showModal() { this.open = true; },
      close() { this.open = false; },
    };
    node.parentElement = node;
    node.parentNode = node;
    return node;
  }

  const els = new Map();
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeNode("div", s));
    return els.get(s);
  };

  class MockEventSource {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = MockEventSource.OPEN;
      this.closed = false;
      this._listeners = new Map();
      this.onopen = null;
      this.onerror = null;
      esList.push(this);
    }
    addEventListener(name, fn) {
      if (!this._listeners.has(name)) this._listeners.set(name, []);
      this._listeners.get(name).push(fn);
    }
    emit(name, data) {
      for (const fn of (this._listeners.get(name) || [])) fn({ data });
    }
    close() {
      this.closed = true;
      this.readyState = MockEventSource.CLOSED;
    }
  }

  let releaseInitialState;
  const initialState = new Promise((resolve) => { releaseInitialState = resolve; });
  let hubsStarted = false;
  const ctx = {
    console,
    Date: FakeDate,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length; },
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "MacIntel", userAgent: "iPhone", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: {
      href: "https://101.200.80.58/#/collie",
      origin: "https://101.200.80.58",
      pathname: "/",
      search: "",
      hash: "#/collie",
      hostname: "101.200.80.58",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: MockEventSource,
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) {
      if (!winListeners.has(ev)) winListeners.set(ev, []);
      winListeners.get(ev).push(fn);
    },
    document: {
      hidden: false, title: "Collie", body: makeNode("body", "body"), documentElement: makeNode("html", "html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeNode(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u) => {
      const s = String(u);
      if (s.includes("/api/super") && !s.includes("/api/super/")) {
        superFetchCount++;
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => JSON.parse(JSON.stringify(superSnapshot)) };
      }
      if (s.includes("/api/hubs")) hubsStarted = true;
      if (s.includes("/api/state")) {
        stateFetchCount++;
        if (stateFetchCount === 1) await initialState;
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({ ok: true, machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex"] }], agents: [], shells: [], projects: [], session_meta: {} }),
        };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({ ok: true, sessions: [], hubs: [], results: [], machines: [] }),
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
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 20));
  assert(hubsStarted && superFetchCount && stateFetchCount, "Boot must start all independent reads");
  assert(getEl("#super-thread").innerHTML.includes("Hub 已收件"), "Chat should render before state completes");
  releaseInitialState();
  await new Promise((r) => setTimeout(r, 40));

  const fireDoc = (ev, payload = {}) => { for (const fn of (docListeners.get(ev) || [])) fn(payload); };
  const fireWin = (ev, payload = {}) => { for (const fn of (winListeners.get(ev) || [])) fn(payload); };
  const runWatchdog = () => { for (const it of intervals) if (it.ms === 15000) it.fn(); };

  if (esList.length !== 1) throw new Error(`Expected 1 initial SSE connection, got ${esList.length}`);
  const es0 = esList[0];

  // 4a. Named `ping` refreshes activity timestamp and prevents false watchdog reconnect.
  nowMs += 25000;
  es0.emit("ping", "{}");
  nowMs += 20000; // 45s since connect, only 20s since ping (< 35s threshold)
  runWatchdog();
  if (esList.length !== 1 || es0.closed) {
    throw new Error("Expected named SSE ping event to refresh lastSSEActivityAt and prevent zombie reconnect");
  }

  // 4b. de1d819 send receipt & queue state + de08d54 --opt inline focus & IME preservation across zombie SSE recovery.
  const threadEl = getEl("#super-thread");
  if (!threadEl.innerHTML.includes("Hub 已收件 · 排队中")) {
    throw new Error("Expected de1d819 queued receipt to render before SSE drop");
  }
  // Open inline input on e2, focus it, and enter Chinese IME composition.
  const toggleBtn = { dataset: { toggleInline: "e2" } };
  for (const fn of (elListeners.get("#super-thread:click") || [])) {
    await fn({ preventDefault() {}, target: { closest: (s) => s === "[data-toggle-inline]" ? toggleBtn : null } });
  }
  const activeInp = threadEl.querySelector('[data-inline-input="e2"]');
  if (!activeInp) throw new Error("Expected live inline decision input for e2 in #super-thread");
  activeInp.focus();
  activeInp.value = "先只跑息肉";
  for (const fn of (elListeners.get("#super-thread:compositionstart") || [])) {
    fn({ target: activeInp });
  }

  // Simulate error drop -> receipt shows · 等待同步, then fake-online zombie socket (readyState still OPEN, silent > 35s).
  es0.readyState = MockEventSource.OPEN;
  await es0.onerror();
  if (getEl("#conn").className !== "conn off") {
    throw new Error("Expected #conn to turn off on SSE error");
  }
  // Next snapshot after recovery delivers u1 and adds a new Collie note (forcing DOM patch around active inline row).
  superSnapshot = {
    ...superSnapshot,
    queued: 0,
    queued_router: 0,
    delivery: { u1: "delivered" },
    entries: [
      ...superSnapshot.entries,
      { id: "e3", role: "event", tone: "info", text: "心跳恢复后补齐的轨迹", at: isoAt() },
    ],
  };
  const prevSupFetches = superFetchCount;
  const prevStateFetches = stateFetchCount;

  nowMs += 36000; // > 35s silent while readyState is still OPEN (fake-online zombie)
  runWatchdog();
  await new Promise((r) => setTimeout(r, 30));

  if (!es0.closed || esList.length !== 2) {
    throw new Error(`Expected watchdog to close zombie OPEN SSE and create 1 new connection (closed=${es0.closed}, count=${esList.length})`);
  }
  if (superFetchCount <= prevSupFetches || stateFetchCount <= prevStateFetches) {
    throw new Error("Expected SSE recovery to reconcile /api/super and /api/state snapshots");
  }
  const es1 = esList[1];
  es1.onopen?.();
  if (getEl("#conn").className !== "conn on") {
    throw new Error("Expected #conn to restore to on after new SSE onopen");
  }
  // Verify de08d54: active inline input was preserved in place with focus & IME value intact!
  if (ctx.document.activeElement !== activeInp || activeInp.value !== "先只跑息肉" || !threadEl.contains(activeInp)) {
    throw new Error("Regression (de08d54): SSE reconnect + snapshot reconciliation disrupted active --opt inline input focus or IME value");
  }
  // Verify de1d819: u1 receipt updated cleanly without · 等待同步 once connected!
  const beforeRowsHTML = threadEl._children.map((c) => c.outerHTML).join("");
  if (!beforeRowsHTML.includes("已交给 Collie") || beforeRowsHTML.includes("等待同步")) {
    throw new Error("Regression (de1d819): expected reconciled delivery receipt '已交给 Collie' without '等待同步' after SSE recovery");
  }

  // 4c. Mobile foreground resume burst (pageshow persisted + visibilitychange + focus + online within 20ms)
  //     must coalesce into a SINGLE new SSE connection and close the previous one.
  nowMs += 5000;
  fireWin("pageshow", { persisted: true });
  nowMs += 5;
  ctx.document.hidden = false;
  fireDoc("visibilitychange");
  nowMs += 5;
  fireWin("focus");
  nowMs += 5;
  fireWin("online");
  await new Promise((r) => setTimeout(r, 30));
  if (!es1.closed || esList.length !== 3) {
    throw new Error(`Expected burst-coalesced single SSE reconnect on pageshow+visibility+focus+online, got count=${esList.length}`);
  }

  // 4d. Returning from background after >= 20s triggers stale foreground recovery.
  const es2 = esList[2];
  nowMs += 4000;
  ctx.document.hidden = true;
  fireDoc("visibilitychange");
  nowMs += 25000;
  ctx.document.hidden = false;
  fireDoc("visibilitychange");
  await new Promise((r) => setTimeout(r, 30));
  if (!es2.closed || esList.length !== 4) {
    throw new Error(`Expected visibilitychange after 25s background to recycle stale SSE, got count=${esList.length}`);
  }
  // A slow reconciliation must not rewind an intervening stream frame.
  const originalFetch = ctx.fetch;
  let release;
  ctx.fetch = (u, opts) => String(u).includes("/api/super?")
    ? new Promise((resolve) => { release = () => resolve(originalFetch(u, opts)); })
    : originalFetch(u, opts);
  nowMs += 5000;
  fireWin("online");
  await Promise.resolve();
  await Promise.resolve();
  esList.at(-1).emit("super", JSON.stringify({ ...superSnapshot, entries: [
    ...superSnapshot.entries, { id: "e4", role: "collie", text: "新帧不回退", at: isoAt() },
  ] }));
  release();
  await new Promise((r) => setTimeout(r, 30));
  assert(threadEl._children.some((c) => c.outerHTML.includes("新帧不回退")));

}

await runSSERecoveryTests();

// Run the actual shared transport and watchdog in independent tab contexts.
// Use a deterministic clock so a silent OPEN socket still times out even as
// the leader continues to publish perfectly healthy transport heartbeats.
async function runSharedSSETests(secure) {
  const channels = new Set(), timers = new Map(), streams = [], storage = new Map();
  const clock = { now: 100000, serial: 0 };
  const later = (fn, ms, repeat = false) => {
    const key = ++clock.serial;
    timers.set(key, { fn, at: clock.now + ms, repeat: repeat ? ms : 0 });
    return key;
  };
  async function advance(ms) {
    const end = clock.now + ms;
    for (;;) {
      await new Promise(resolve => setImmediate(resolve));
      const next = [...timers].sort((a,b) => a[1].at - b[1].at)[0];
      if (!next || next[1].at > end) break;
      const [key, task] = next;
      clock.now = task.at;
      if (task.repeat) task.at += task.repeat;
      else timers.delete(key);
      task.fn();
    }
    clock.now = end;
  }
  let drop = false;
  class Channel {
    constructor(name) { this.name = name; channels.add(this); }
    postMessage(msg) {
      if (drop && msg.t === "ev") return;
      for (const c of channels) if (c !== this && this.name === c.name)
        queueMicrotask(() => c.onmessage?.({ data: structuredClone(msg) }));
    }
    close() { channels.delete(this); }
  }
  class Stream {
    static OPEN = 1; static CLOSED = 2;
    constructor(url) {
      assert.equal(url, "/api/events?workers=index");
      this.listeners = {};
      this.readyState = 0;
      streams.push(this);
      queueMicrotask(() => { this.readyState = 1; this.onopen?.(); });
    }
    addEventListener(k, f) { this.listeners[k] = f; }
    emit(k, data = {}) { this.listeners[k]({ data: JSON.stringify(data) }); }
    close() { this.readyState = 2; }
  }
  let lock = Promise.resolve();
  const locks = { request(name, opts, acquire) {
    assert(!(opts.steal && opts.signal));
    const got = lock.then(() => opts.signal?.aborted ? undefined : acquire());
    lock = got.catch(() => {});
    return got;
  } };
  function tab(lockAPI = locks) {
    const dot = {}, reads = [], events = {};
    const bind = (k, fn) => { events[k] = fn; };
    const ctx = {
      Date: { now: () => clock.now }, AbortController, queueMicrotask, EventSource: Stream, BroadcastChannel: Channel,
      navigator: { locks: secure ? lockAPI : undefined, standalone: true }, isSecureContext: secure, addEventListener: bind,
      localStorage: { getItem: k => storage.get(k), setItem: (k,v) => storage.set(k,v), removeItem: k => storage.delete(k) },
      setTimeout: later, clearTimeout: k => timers.delete(k), setInterval: (fn,ms) => later(fn,ms,true), clearInterval: k => timers.delete(k),
      document: { hidden: false, addEventListener: bind, removeEventListener() {} }, $: k => k === "#login" ? { hidden: true } : dot,
      cancelLists() {}, loadExternal() {}, loadHistory() {}, retryBrokenThumbs() {}, dismissHubOfflineToast() {},
      api: async path => { reads.push(path); return {}; }, normSup: v => v, setLocalState() {}, mergedState: () => ({}),
      notifyTransitions() {}, scheduleSuperRender() {}, view: null, state: {}, localState: {}, sup: {},
    };
    ctx.window = ctx;
    const src = appJS.slice(appJS.indexOf("  let _sharedSseInstSeq"), appJS.indexOf("  // A finished agent", appJS.indexOf("  function ensureSSEWatchdog")));
    vm.runInNewContext(src + "\n connect(); window.stream = liveEv; window.health = () => [sseWatchdogTimer, lastSSEActivityAt];", ctx);
    return { ctx, reads, dot, events };
  }
  const a = tab(), b = tab();
  await advance(500);
  assert.equal(streams.length, 1, "simultaneous tabs must elect a single native stream");
  const [leader, follower] = a.ctx.stream.isLeader ? [a,b] : [b,a];
  assert.equal(follower.dot.className, "conn on");
  assert.equal(leader.ctx.stream.electionMode, secure ? "locks" : "heartbeat");
  streams[0].emit("super", { n: 1 });
  await advance(1);
  assert.equal(follower.ctx.sup.n, 1);
  const count = follower.reads.length;
  drop = true;
  streams[0].emit("state");
  drop = false;
  streams[0].emit("ping");
  await advance(1);
  assert.equal(follower.reads.length, count + 2, "lost frame must reconcile both REST domains");
  leader.ctx.document.hidden = true;
  await advance(44000);
  assert.equal(streams.length, 1);
  await advance(1000);
  assert.equal(streams.length, 2, "follower watchdog must recycle a silent leader socket exactly once");
  assert.equal(streams[0].readyState, 2);
  streams[0].emit("super", { n: "stale" });
  await advance(1);
  assert.notEqual(follower.ctx.sup.n, "stale");
  leader.ctx.stream.close();
  await advance(500);
  assert(follower.ctx.stream.isLeader);
  assert.equal(streams.filter(es => es.readyState === 1).length, 1);
  const { ctx, reads, events } = follower;
  ctx.document.hidden = true;
  events.visibilitychange();
  events.pagehide();
  assert(ctx.stream.isSuspended && !ctx.stream.isLeader);
  assert.equal(ctx.health()[0], 0, "suspension must stop the zombie watchdog");
  const n = reads.length;
  await advance(60000);
  events.online();
  events.pageshow({ persisted: true });
  events.resume();
  assert(ctx.stream.isSuspended, "hidden online/pageshow/resume must not wake a stream");
  assert.equal(reads.length, n);
  assert.equal(streams.filter(es => es.readyState === 1).length, 0);
  ctx.document.hidden = false;
  events.visibilitychange();
  assert(ctx.health()[0]);
  assert.equal(ctx.health()[1], clock.now, "reset activity before lock acquisition");
  events.pageshow({ persisted: true });
  events.online();
  await advance(15001);
  assert.equal(streams.length, 4, "first watchdog tick must not kill the resumed stream");
  assert.equal(streams.filter(es => es.readyState === 1).length, 1);
  ctx.stream.close();
  if (secure) {
    const pending = [];
    const slow = tab({ request(_, opts, acquire) {
      return new Promise((resolve, reject) => pending.push({ acquire, reject, opts }));
    } });
    await advance(1);
    slow.events.freeze();
    slow.events.resume();
    assert.equal(pending.length, 2);
    pending[0].acquire();
    pending[0].reject(new Error("late rejection"));
    await advance(1);
    assert(!slow.ctx.stream.isLeader, "late pre-freeze grant took leadership");
    assert.equal(slow.ctx.stream.electionMode, "locks", "late error switched election mode");
    pending[1].acquire();
    assert(slow.ctx.stream.isLeader);
    slow.ctx.stream.close();
  }
  assert.equal(channels.size, 0);
  assert.equal(streams.filter(es => es.readyState === 1).length, 0);
}
await runSharedSSETests(true);
await runSharedSSETests(false);


// 5. Plain-text copy for Markdown tables, fenced metrics/steps, while preserving codeblock & file-preview raw copy.
async function runPlainTextCopyTests() {
  let lastCopied = "";
  const docListeners = new Map();
  const elListeners = new Map();
  const makeEl = (id = "") => {
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} },
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!elListeners.has(k)) elListeners.set(k, []);
        elListeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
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
  const timerFormEl = getEl("#timer-form");
  timerFormEl.dataset.mode = "weekdays";
  timerFormEl.clock = { value: "09:00" };
  timerFormEl.every_n = { value: "2" };
  timerFormEl.every_u = { value: "h" };
  timerFormEl.at = { value: "" };
  timerFormEl.text = { value: "" };
  timerFormEl.target = { selectedOptions: [{ textContent: "Collie" }] };
  const now = new Date().toISOString();
  const sampleEntries = [
    { id: "u-raw", role: "user", text: "| 原始列 | 值 |\n| --- | --- |\n| **保留原样** | 1 |", at: now },
    {
      id: "c-short2", role: "collie", at: now,
      text: "| 指标 | 数值 |\n| --- | ---: |\n| **QPS** | 12,400 |\n| 成功率： | 99.98% |\n| 耗时 | 约 1.5 天 |\n| 分支 | `fix/copy-plain-table` |\n| - | 兜底值 |\n| 仅首列 | |",
    },
    {
      id: "c-long2", role: "collie", at: now,
      text: "| 现状问题： | 优化方案： |\n| --- | --- |\n| 表格点复制后压成难看的 `A \\| B` 竖线串，手机上没法读。 | 按列数和文本宽度转为清晰的纯文本分段列表，彻底告别竖线拼接。 |\n| 支持换行<br>第二行说明 | 保留缩进<br>对齐清晰 |",
    },
    {
      id: "c-contrast2", role: "collie", at: now,
      text: "| 改动前 | 改动后 |\n| --- | --- |\n| 竖线拼接 | 分段列表 |",
    },
    {
      id: "c-short3", role: "collie", at: now,
      text: "| 服务 | 状态 | 延迟 |\n| --- | --- | ---: |\n| API Gateway | 正常 | 18ms |\n| Billing | 降级 | |\n| 仅主项 | | |\n| | 正常 | 12ms |",
    },
    {
      id: "c-long3", role: "collie", at: now,
      text: "| 模块 | 改动内容 | 风险与验证 |\n| --- | --- | --- |\n| `web/js/05-agent-conversation-files.js` | 重写表格与围栏的纯文本格式化逻辑，按列数自适应排版。 | 需通过现有前端回归测试。 |",
    },
    {
      id: "c-headonly", role: "collie", at: now,
      text: "| 维度 | 状态 | 延迟 |\n| --- | --- | --- |",
    },
    {
      id: "c-metrics", role: "collie", at: now,
      text: "```metrics\nTotal Records | 1.14M | +5,398\nError Rate | 0 ERROR | 18h clean\nBuild Time: 4.8s\n- 命中率｜98.5%\n```\n\n~~~metrics\nA：1\nB | 2 | ↑ 10%\n~~~\n\n```metrics\njust plain text without delimiters\n```",
    },
    {
      id: "c-steps", role: "collie", at: now,
      text: "```steps\n[x] Build artifacts | `web/app.js:120` synced\n[~] Verify views | ==mobile + desktop== via <kbd>⌘R</kbd>\n[*] Smoke test | check logs | no warnings\n[!] Blocked migration | waiting on schema lock\n[ ] Publish release | pending approval\n- [X] Done without note\n```\n\n~~~steps\nnot a step list\n~~~",
    },
    {
      id: "c-code", role: "collie", at: now,
      text: "使用 ```` ```metrics ```` 展示指标。\n\n```bash\necho a | grep b\n[x] raw | pipe\n```",
    },
  ];
  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async (t) => { lastCopied = String(t); } } },
    localStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://127.0.0.1/#/collie", origin: "https://127.0.0.1", pathname: "/", search: "",
      hash: "#/collie", hostname: "127.0.0.1", protocol: "https:", replace(h) { this.hash = h; }, reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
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
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u) => {
      if (String(u).includes("/api/super")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            router: { alive: true, status: "idle", kind: "codex", model: "gpt-5", machine: "win" },
            entries: sampleEntries, pending: [], workers: [],
          }),
        };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({ ok: true, machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [] }),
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
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));

  async function clickCopyEntry(id) {
    lastCopied = "";
    const btn = { dataset: { copy: id } };
    for (const fn of (docListeners.get("click") || [])) {
      await fn({ target: { closest: (s) => (s === "[data-copy]" ? btn : null) } });
    }
    return lastCopied;
  }

  assert.equal(await clickCopyEntry("c-short2"), [
    "• QPS：12,400",
    "• 成功率：99.98%",
    "• 耗时：约 1.5 天",
    "• 分支：fix/copy-plain-table",
    "• 数值：兜底值",
    "• 仅首列",
  ].join("\n"));

  assert.equal(await clickCopyEntry("c-long2"), [
    "• 现状问题：表格点复制后压成难看的 A | B 竖线串，手机上没法读。",
    "  优化方案：按列数和文本宽度转为清晰的纯文本分段列表，彻底告别竖线拼接。",
    "• 现状问题：支持换行",
    "  第二行说明",
    "  优化方案：保留缩进",
    "    对齐清晰",
  ].join("\n"));

  assert.equal(await clickCopyEntry("c-contrast2"), "• 改动前：竖线拼接\n  改动后：分段列表");

  assert.equal(await clickCopyEntry("c-short3"), [
    "• API Gateway（状态：正常；延迟：18ms）",
    "• Billing（状态：降级）",
    "• 仅主项",
    "• 状态：正常；延迟：12ms",
  ].join("\n"));

  assert.equal(await clickCopyEntry("c-long3"), [
    "• web/js/05-agent-conversation-files.js",
    "  改动内容：重写表格与围栏的纯文本格式化逻辑，按列数自适应排版。",
    "  风险与验证：需通过现有前端回归测试。",
  ].join("\n"));

  assert.equal(await clickCopyEntry("c-headonly"), "维度 · 状态 · 延迟");

  assert.equal(await clickCopyEntry("c-metrics"), [
    "• Total Records：1.14M（+5,398）",
    "• Error Rate：0 ERROR（18h clean）",
    "• Build Time：4.8s",
    "• 命中率：98.5%",
    "",
    "• A：1",
    "• B：2（↑ 10%）",
    "",
    "just plain text without delimiters",
  ].join("\n"));

  assert.equal(await clickCopyEntry("c-steps"), [
    "✓ Build artifacts：web/app.js:120 synced",
    "• Verify views：mobile + desktop via ⌘R",
    "• Smoke test：check logs · no warnings",
    "! Blocked migration：waiting on schema lock",
    "• Publish release：pending approval",
    "✓ Done without note",
    "",
    "not a step list",
  ].join("\n"));

  assert.equal(await clickCopyEntry("c-code"), "使用 ```metrics 展示指标。\n\necho a | grep b\n[x] raw | pipe");

  // User's own message stays raw verbatim.
  assert.equal(await clickCopyEntry("u-raw"), "| 原始列 | 值 |\n| --- | --- |\n| **保留原样** | 1 |");

  // Codeblock [data-copy-code] stays raw verbatim.
  lastCopied = "";
  const rawCode = "```metrics\nTotal | 100 | +10%\n```\necho a | grep b";
  const codeBtn = {
    classList: { add() {}, remove() {} },
    querySelector: () => ({ textContent: "复制" }),
    closest: (s) => (s === ".codeblock" ? { querySelector: () => ({ textContent: rawCode }) } : null),
  };
  for (const fn of (docListeners.get("click") || [])) {
    await fn({ target: { closest: (s) => (s === "[data-copy-code]" ? codeBtn : null) } });
  }
  assert.equal(lastCopied, rawCode);

  // File preview #fv-copy stays raw verbatim.
  lastCopied = "";
  const rawFileMd = "| ColA | ColB |\n| --- | --- |\n| 1 | 2 |\n```metrics\nA | 1\n```";
  getEl("#fv-code-src").textContent = rawFileMd;
  for (const fn of (elListeners.get("#fv-copy:click") || [])) {
    await fn({ currentTarget: getEl("#fv-copy") });
  }
  assert.equal(lastCopied, rawFileMd);
}

await runPlainTextCopyTests();

// 6. Main chat anti-jump, tall-reply smart scroll, worker history anchoring, and long --opt/path/command wrapping.
async function runScrollAndWrapTests() {
  // 6a. CSS contract checks for long --opt wrapping and Windows long path/command wrapping.
  const cssAll = fs.readdirSync("web/css").filter((f) => f.endsWith(".css")).sort()
    .map((f) => fs.readFileSync("web/css/" + f, "utf8")).join("\n");
  const optRule = cssAll.match(/\.reply-opt\s*\{[^}]+\}/)?.[0] || "";
  assert.match(optRule, /white-space:\s*normal/, "Expected .reply-opt to allow multi-line wrapping");
  assert.match(optRule, /overflow-wrap:\s*anywhere/, "Expected .reply-opt to wrap long unbroken tokens");
  assert.match(optRule, /border-radius:\s*18px/, "Expected .reply-opt to use 18px radius for multi-line pills");
  assert(!/white-space:\s*nowrap/.test(optRule), "Regression: .reply-opt must not force nowrap");
  assert.match(cssAll, /\.tool\[open\]\s*>\s*summary\s+\.targ\s*\{[^}]*overflow-wrap:\s*anywhere/, "Expected expanded tool summary .targ to wrap long commands/paths");
  assert.match(cssAll, /\.tool\s+pre\s*\{[^}]*overflow-wrap:\s*anywhere/, "Expected .tool pre to wrap long commands/paths");
  assert.match(cssAll, /\.msg\s+code\s*\{[^}]*overflow-wrap:\s*anywhere/, "Expected inline .msg code to wrap long Windows paths");
  assert.match(cssAll, /a\.fpath\s*\{[^}]*overflow-wrap:\s*anywhere/, "Expected a.fpath to wrap long Windows paths");

  // 6a-2. Mobile header two-row anti-overlap & trajectory .event > .ev-row 4-col grid contracts.
  assert.match(cssAll, /\.router-pill\s*\{[^}]*min-width:\s*0;[^}]*max-width:\s*100%;[^}]*overflow:\s*hidden/, "Expected .router-pill to clamp width and clip overflow safely");
  assert.match(cssAll, /#v-collie\s+\.d-head,\s*#detail\s+\.d-head,\s*#v-ext\s+\.d-head\s*\{[^}]*flex-wrap:\s*wrap/, "Expected mobile .d-head across #v-collie/#detail/#v-ext to use two-row flex-wrap layout");
  assert.match(cssAll, /#v-collie\s+\.router-pill\s*\{[^}]*order:\s*6;[^}]*min-width:\s*0/, "Expected #v-collie .router-pill on Row 2 with min-width:0 on mobile");
  assert.match(cssAll, /#detail\s+\.d-meta,\s*#v-ext\s+\.d-meta\s*\{[^}]*flex:\s*1\s+0\s+100%/, "Expected #detail/#v-ext .d-meta to wrap cleanly onto Row 2 on mobile");
  assert.match(cssAll, /\.event\s*>\s*\.ev-row\s*\{\s*grid-template-columns:\s*20px\s+auto\s+minmax\(0,\s*1fr\)\s+auto/, "Expected mobile .event > .ev-row to use 4-col grid so right-side status is never clipped");
  assert(!/\.event\s*\{\s*grid-template-columns:/.test(cssAll), "Regression: mobile 4-col grid must target .event > .ev-row, not .event");
  assert.match(cssAll, /\.event\s*\{\s*margin-inline:\s*0;/, "Expected mobile .event to remove negative margin-inline");
  assert.match(cssAll, /\.crew-head\s*\{/, "Expected header-integrated .crew-head rule");
  assert.match(cssAll, /\.crew-badge\s*\{/, "Expected compact .crew-badge rule");
  assert.match(cssAll, /\.crew-pop\s*\{/, "Expected .crew-pop dropdown rule");
  assert(!/^\.crew\s*\{/m.test(cssAll), "Old full-width .crew bar rule must be removed");

  // 6b. Zero-build bundle module list check against web/bundle.go + assembled app.js syntax check.
  const bundleGo = fs.readFileSync("web/bundle.go", "utf8");
  for (const f of jsFiles) {
    assert(bundleGo.includes(`"js/${f}"`), `web/bundle.go missing js/${f}`);
  }
  for (const f of fs.readdirSync("web/css").filter((x) => x.endsWith(".css")).sort()) {
    assert(bundleGo.includes(`"css/${f}"`), `web/bundle.go missing css/${f}`);
  }

  // 6c. Runtime test for main chat anti-jump (scrolled-up anchor stability + tall-reply smart scroll)
  //     and worker history scroll-up anchoring + reconnect _older preservation.
  let onSuper, onPanePatch;
  const scrollerListeners = new Map();
  let anchorTopMap = new Map();
  let tallReplyHeight = 900;
  let pendingRAFs = [];

  const makeEl = (id = "") => {
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {}, overflowAnchor: "" },
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 2000, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [], isConnected: true,
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!scrollerListeners.has(k)) scrollerListeners.set(k, []);
        scrollerListeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 600, width: 900, height: 600 }; },
      querySelector(s) {
        const dm = String(s).match(/\[data-id="([^"]+)"\]/);
        if (dm) {
          const mid = dm[1];
          if (!anchorTopMap.has(mid)) return null;
          return {
            dataset: { id: mid },
            classList: { add() {}, remove() {} },
            getBoundingClientRect: () => ({
              top: anchorTopMap.get(mid),
              bottom: anchorTopMap.get(mid) + (mid === "e-tall" ? tallReplyHeight : 80),
              height: mid === "e-tall" ? tallReplyHeight : 80,
            }),
          };
        }
        const am = String(s).match(/\[data-anchor-key="([^"]+)"\]/);
        if (am) {
          const ak = am[1];
          if (!anchorTopMap.has(ak)) return null;
          return {
            dataset: { anchorKey: ak },
            getBoundingClientRect: () => ({ top: anchorTopMap.get(ak), bottom: anchorTopMap.get(ak) + 80, height: 80 }),
          };
        }
        return getEl(s);
      },
      querySelectorAll(s) {
        if (s === "[data-id]" || s === "[data-anchor-key]") {
          const prop = s === "[data-id]" ? "id" : "anchorKey";
          const out = [];
          for (const [k, top] of anchorTopMap.entries()) {
            out.push({
              dataset: { [prop]: k },
              getBoundingClientRect: () => ({ top, bottom: top + 80, height: 80 }),
            });
          }
          return out;
        }
        return [];
      },
      closest: (s) => (s === ".viewer.chatbg" ? el.parentElement : null),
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
  const timerFormEl = getEl("#timer-form");
  timerFormEl.dataset.mode = "weekdays";
  timerFormEl.clock = { value: "09:00" };
  timerFormEl.every_n = { value: "2" };
  timerFormEl.every_u = { value: "h" };
  timerFormEl.at = { value: "" };
  timerFormEl.text = { value: "" };
  timerFormEl.target = { selectedOptions: [{ textContent: "Collie" }] };
  const superScroller = makeEl("#super-scroller");
  getEl("#super-thread").parentElement = superScroller;
  const threadScroller = makeEl("#thread-scroller");
  getEl("#thread").parentElement = threadScroller;

  const now = new Date().toISOString();
  let earlierCalls = 0;
  const ctx = {
    console,
    setTimeout: (fn, ms = 0) => { if (ms <= 50) Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { pendingRAFs.push(fn); return pendingRAFs.length; },
    cancelAnimationFrame(id) { if (id > 0 && pendingRAFs[id - 1]) pendingRAFs[id - 1] = null; },
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 390, innerHeight: 844, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://127.0.0.1/#/collie", origin: "https://127.0.0.1", pathname: "/", search: "",
      hash: "#/collie", hostname: "127.0.0.1", protocol: "https:", replace(h) { this.hash = h; }, reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor(u) { this.url = String(u); this.readyState = 1; }
      addEventListener(name, fn) {
        if (name === "super") onSuper = fn;
        if (name === "patch" && this.url.includes("/chat")) onPanePatch = fn;
      }
      close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) {
      if (!scrollerListeners.has(ev)) scrollerListeners.set(ev, []);
      scrollerListeners.get(ev).push(fn);
    },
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
      const url = String(u);
      if (url.includes("/api/super")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            router: { alive: true, status: "idle", kind: "codex", model: "gpt-5", machine: "win" },
            entries: [
              { id: "e1", role: "user", text: "历史消息 1", at: now },
              { id: "e2", role: "collie", text: "历史回复 2", at: now },
            ],
            pending: [], workers: [],
          }),
        };
      }
      if (url.includes("/earlier?before=")) {
        earlierCalls++;
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            earlier: 0,
            messages: [
              { kind: "user", text: "更早的问题 0" },
              { kind: "assistant", text: "更早的回复 0" },
            ],
          }),
        };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({
          ok: true,
          machines: [{ id: "win", name: "Win", os: "windows/amd64", online: true, agents: ["codex"] }],
          agents: [{ pane_id: "pane-1", name: "w1", kind: "codex", status: "idle", is_agent: true, cwd: "C:\\Users\\26422\\repo" }],
          shells: [], projects: [], sessions: [], hubs: [], results: [],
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
  new vm.Script(appJS, { filename: "web/app.js" });
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));

  // Case 1: Reader scrolled up reading e2 -> new SSE event must NOT yank reader to bottom.
  superScroller.scrollHeight = 2000;
  superScroller.clientHeight = 600;
  superScroller.scrollTop = 300;
  anchorTopMap = new Map([["e2", 40]]);
  onSuper({
    data: JSON.stringify({
      router: { alive: true, status: "idle", kind: "codex", model: "gpt-5", machine: "win" },
      entries: [
        { id: "e1", role: "user", text: "历史消息 1", at: now },
        { id: "e2", role: "collie", text: "历史回复 2", at: now },
        { id: "e3", role: "event", tone: "info", text: "新到达的后台事件", at: now },
      ],
      pending: [], workers: [],
    }),
  });
  for (const fn of pendingRAFs.splice(0)) fn?.();
  assert.equal(superScroller.scrollTop, 300, "Scrolled-up reader must NOT be pulled to bottom on new event");

  // Case 2: Reader at bottom -> tall new Collie reply brings its top into view instead of jumping to scrollHeight.
  await new Promise((r) => setTimeout(r, 80));
  superScroller.scrollHeight = 2400;
  superScroller.clientHeight = 600;
  superScroller.scrollTop = 1790; // atBottom (< 80px from bottom)
  anchorTopMap = new Map([["e-tall", 220]]);
  onSuper({
    data: JSON.stringify({
      router: { alive: true, status: "idle", kind: "codex", model: "gpt-5", machine: "win" },
      entries: [
        { id: "e1", role: "user", text: "历史消息 1", at: now },
        { id: "e2", role: "collie", text: "历史回复 2", at: now },
        { id: "e-tall", role: "collie", text: "这是一条非常长的结论回复，高度超过一屏。", at: now },
      ],
      pending: [], workers: [],
    }),
  });
  for (const fn of pendingRAFs.splice(0)) fn?.();
  // Expected: curTop (1790) + (er.top 220 - sr.top 0) - 20 = 1990, clamped to maxTop (1800)
  assert.equal(superScroller.scrollTop, 1800, "Tall reply while at bottom should align near reply top (clamped to maxTop) instead of raw scrollHeight");

  // Case 3: Worker conversation renders data-anchor-key and preserves _older across same-transcript full-view reconnect.
  ctx.location.hash = "#/p/pane-1";
  for (const fn of (scrollerListeners.get("hashchange") || [])) fn();
  await new Promise((r) => setTimeout(r, 30));
  const th = getEl("#thread");
  assert(onPanePatch, "Expected #/p/pane-1 to open worker chat EventSource and register patch listener");
  onPanePatch({
    data: JSON.stringify({
      base: 2, from: 2, earlier: 2,
      msgs: [
        { kind: "user", text: "检查 C:\\Users\\26422\\Documents\\ChatGPT\\Collie\\web\\js\\05-agent-conversation-files.js" },
        { kind: "assistant", text: "已完成检查" },
      ],
    }),
  });
  assert(th.innerHTML.includes("data-anchor-key="), "Expected worker conversation blocks to carry data-anchor-key");
  // Simulate scrolled up & loadEarlier() with anchor shift (+140px from prepended earlier messages)
  threadScroller.scrollHeight = 1600;
  threadScroller.clientHeight = 600;
  threadScroller.scrollTop = 20;
  const akMatch = th.innerHTML.match(/data-anchor-key="([^"]+)"/);
  assert(akMatch, "Expected at least one data-anchor-key");
  const ak = akMatch[1];
  th.childElementCount = 2;
  anchorTopMap = new Map([[ak, 36]]);
  let innerVal = th.innerHTML;
  Object.defineProperty(th, "innerHTML", {
    configurable: true,
    get() { return innerVal; },
    set(v) {
      innerVal = v;
      if (String(v).includes("更早的问题 0")) {
        // Real browser layout: prepended earlier messages shift anchored block down by +140px.
        anchorTopMap = new Map([[ak, 176]]);
      }
    },
  });
  await th._loadMore();
  assert.equal(earlierCalls, 1, "Expected loadEarlier to fetch earlier page");
  assert(th.innerHTML.includes("更早的问题 0"), "Expected earlier page messages to be prepended");
  assert.equal(threadScroller.scrollTop, 160, "Expected loadEarlier to compensate scrollTop by +140px to keep visible anchor pinned");
  // Simulate full-view SSE reconnect (from === base) overlapping existing live messages -> _older must be preserved!
  onPanePatch({
    data: JSON.stringify({
      base: 2, from: 2, earlier: 2,
      msgs: [
        { kind: "user", text: "检查 C:\\Users\\26422\\Documents\\ChatGPT\\Collie\\web\\js\\05-agent-conversation-files.js" },
        { kind: "assistant", text: "已完成检查" },
        { kind: "assistant", text: "补充新消息" },
      ],
    }),
  });
  assert(th.innerHTML.includes("更早的问题 0") && th.innerHTML.includes("补充新消息"), "Reconnect of same transcript must preserve loaded _older history");
}

await runScrollAndWrapTests();

// 5. Scheduled timers (#/timers): bidirectional spec parser/serializer, single-line list,
//    centered modal dialog with visual schedule picker, PATCH save/400 error preservation,
//    polling guard, backdrop/Esc close, delete confirmation, and desktop/mobile CSS guards.
async function runTimerEditTests() {
  const listeners = new Map();
  const intervals = [];
  const makeEl = (id = "") => {
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
      className: "",
      dataset: {}, style: { setProperty() {} },
      classList: {
        _set: new Set(),
        add(...cs) { cs.forEach((c) => this._set.add(c)); },
        remove(...cs) { cs.forEach((c) => this._set.delete(c)); },
        toggle(c, on) { if (on === undefined) { if (this._set.has(c)) this._set.delete(c); else this._set.add(c); } else if (on) this._set.add(c); else this._set.delete(c); },
        contains(c) { return this._set.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 120, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!listeners.has(k)) listeners.set(k, []);
        listeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute(k, v) { this[k] = v; }, removeAttribute() {}, focus() {}, select() {}, click() {},
      scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      showModal() { this.open = true; },
      close() {
        this.open = false;
        for (const fn of (listeners.get(`${id}:close`) || [])) fn({ target: this });
      },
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

  // Wire lightweight interactive controls inside #tm-modal-picker so readScheduleFromContainer works end-to-end.
  const modalPicker = getEl("#tm-modal-picker");
  const modalControls = {
    clock: makeEl("m-clock"),
    every_n: makeEl("m-every-n"),
    every_u: makeEl("m-every-u"),
    at_date: makeEl("m-at-date"),
    at_time: makeEl("m-at-time"),
    in_n: makeEl("m-in-n"),
    in_u: makeEl("m-in-u"),
    custom_spec: makeEl("m-custom-spec"),
  };
  const modalDayBtns = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"].map((d) => {
    const b = makeEl("day-" + d);
    b.dataset.day = d;
    return b;
  });
  let modalPickerHTML = "";
  Object.defineProperty(modalPicker, "innerHTML", {
    get() { return modalPickerHTML; },
    set(v) {
      modalPickerHTML = String(v ?? "");
      const mMode = /data-sched-root\s+data-mode="([^"]+)"/.exec(modalPickerHTML);
      modalPicker.dataset.mode = mMode ? mMode[1] : "daily";
      const mClock = /name="clock"\s+value="([^"]*)"/.exec(modalPickerHTML);
      modalControls.clock.value = mClock ? mClock[1] : "09:00";
      const mEveryN = /name="every_n"[^>]*value="([^"]*)"/.exec(modalPickerHTML);
      modalControls.every_n.value = mEveryN ? mEveryN[1] : "2";
      modalControls.every_u.value = /name="every_u"[\s\S]*?<option value="m" selected/.test(modalPickerHTML) ? "m" : "h";
      const mAtDate = /name="at_date"\s+value="([^"]*)"/.exec(modalPickerHTML);
      modalControls.at_date.value = mAtDate ? mAtDate[1] : "";
      const mAtTime = /name="at_time"\s+value="([^"]*)"/.exec(modalPickerHTML);
      modalControls.at_time.value = mAtTime ? mAtTime[1] : "09:00";
      const mInN = /name="in_n"[^>]*value="([^"]*)"/.exec(modalPickerHTML);
      modalControls.in_n.value = mInN ? mInN[1] : "30";
      modalControls.in_u.value = /name="in_u"[\s\S]*?<option value="h" selected/.test(modalPickerHTML) ? "h" : "m";
      const mCustom = /name="custom_spec"\s+value="([^"]*)"/.exec(modalPickerHTML);
      modalControls.custom_spec.value = mCustom ? mCustom[1] : "";
      for (const b of modalDayBtns) {
        const re = new RegExp(`data-day="${b.dataset.day}"\\s+class="([^"]*)"`);
        const m = re.exec(modalPickerHTML);
        b.classList.toggle("on", !!(m && m[1].includes("on")));
      }
    },
  });
  modalPicker.querySelector = (s) => {
    if (s === "[data-sched-root]") return modalPicker;
    if (s === 'input[name="clock"]') return modalControls.clock;
    if (s === 'input[name="every_n"]') return modalControls.every_n;
    if (s === 'select[name="every_u"]') return modalControls.every_u;
    if (s === 'input[name="at_date"]') return modalControls.at_date;
    if (s === 'input[name="at_time"]') return modalControls.at_time;
    if (s === 'input[name="in_n"]') return modalControls.in_n;
    if (s === 'select[name="in_u"]') return modalControls.in_u;
    if (s === 'input[name="custom_spec"]') return modalControls.custom_spec;
    return getEl(s);
  };
  modalPicker.querySelectorAll = (s) => {
    if (s === ".tm-days button") return modalDayBtns;
    return [];
  };

  let timerGetCount = 0;
  const patchCalls = [];
  const deleteCalls = [];
  let failNextPatch = false;
  let timersState = [
    {
      id: "m1",
      spec: "daily 09:00",
      text: "第一行：检查各台电脑上长耗时训练进展\n第二行：如果有报错或阻塞则汇总关键日志告诉我",
      enabled: true,
      next_run: "2026-12-05T01:00:00Z",
      last_run: "2026-12-04T01:00:00Z",
      thread: "chat:main",
      owner: "you",
      target: "",
    },
    {
      id: "m2",
      spec: "every 2h",
      text: "已暂停的巡检任务",
      enabled: false,
      next_run: "0001-01-01T00:00:00Z",
      thread: "chat:main",
      owner: "collie",
      target: "",
    },
  ];

  const ctx = {
    console,
    confirm: () => true,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length; },
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://101.200.80.58/#/timers",
      origin: "https://101.200.80.58",
      pathname: "/",
      search: "",
      hash: "#/timers",
      hostname: "101.200.80.58",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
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
    fetch: async (u, init = {}) => {
      const url = String(u);
      const method = (init.method || "GET").toUpperCase();
      if (url.includes("/api/super/timers/") && url.endsWith("/delete") && method === "POST") {
        const id = decodeURIComponent(url.split("/api/super/timers/")[1].replace(/\/delete$/, ""));
        deleteCalls.push(id);
        timersState = timersState.filter((x) => x.id !== id);
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
      }
      if (url.includes("/api/super/timers/") && method === "PATCH") {
        const id = decodeURIComponent(url.split("/api/super/timers/")[1]);
        const body = JSON.parse(init.body || "{}");
        patchCalls.push({ id, method, body });
        if (failNextPatch) {
          failNextPatch = false;
          return {
            ok: false, status: 400, statusText: "Bad Request", headers: { get: () => "" },
            json: async () => ({ error: "unexpected extra words in timer spec" }),
          };
        }
        const cur = timersState.find((x) => x.id === id);
        const updated = {
          ...cur,
          spec: body.spec,
          text: body.text,
          enabled: body.enabled,
          next_run: body.enabled ? "2026-12-06T02:30:00Z" : "0001-01-01T00:00:00Z",
        };
        timersState = timersState.map((x) => x.id === id ? updated : x);
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => updated,
        };
      }
      if (url.includes("/api/super/timers") && method === "GET") {
        timerGetCount++;
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({ timers: timersState }),
        };
      }
      if (url.includes("/api/super")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({ router: { alive: true, status: "idle", kind: "agy", model: "gemini-4-neon", machine: "win" }, entries: [], pending: [], workers: [] }),
        };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({ ok: true, machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [] }),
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
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 50));

  // 5a. Pure bidirectional unit tests for parseTimerSpec / buildTimerSpec / describeSpec
  const { parseTimerSpec, buildTimerSpec, describeSpec } = ctx.window.CollieTimers;
  const roundTripCases = [
    ["daily 09:00", "daily", "daily 09:00", "每天 09:00"],
    ["weekdays 10:30", "weekdays", "weekdays 10:30", "工作日 10:30"],
    ["weekly fri,mon,wed 08:15", "weekly", "weekly mon,wed,fri 08:15", "每周一、三、五 08:15"],
    ["every 30m", "every", "every 30m", "每隔 30 分钟"],
    ["every 2h", "every", "every 2h", "每隔 2 小时"],
    ["in 30m", "in", "in 30m", "30 分钟后（一次）"],
    ["in 3h", "in", "in 3h", "3 小时后（一次）"],
    ["at 2026-12-20 14:45", "at", "at 2026-12-20 14:45", "2026-12-20 14:45（一次）"],
    ["every 1h30m", "custom", "every 1h30m", "every 1h30m"],
    ["legacy custom expr", "custom", "legacy custom expr", "legacy custom expr"],
  ];
  for (const [input, wantMode, wantSpec, wantDesc] of roundTripCases) {
    const parsed = parseTimerSpec(input);
    assert.equal(parsed.mode, wantMode, `parseTimerSpec(${input}) mode`);
    const built = buildTimerSpec(parsed);
    assert.equal(built.err, undefined, `buildTimerSpec(${input}) unexpected err: ${built.err}`);
    assert.equal(built.spec, wantSpec, `buildTimerSpec(${input}) spec`);
    assert.equal(describeSpec(built.spec), wantDesc, `describeSpec(${built.spec})`);
  }
  assert(buildTimerSpec({ mode: "weekly", days: [], clock: "09:00" }).err, "Empty weekly days must error");
  assert(buildTimerSpec({ mode: "every", everyN: 0, everyU: "m" }).err, "every 0m must error");
  assert(buildTimerSpec({ mode: "in", inN: -5, inU: "m" }).err, "in -5m must error");
  assert(buildTimerSpec({ mode: "at", atDate: "2026-02-31", atTime: "09:00" }).err, "Invalid calendar date must error");
  assert(buildTimerSpec({ mode: "at", atDate: "2020-01-01", atTime: "09:00" }, { requireFuture: true }).err, "Past at date must error when requireFuture=true");
  assert(buildTimerSpec({ mode: "custom", customSpec: "   " }).err, "Blank custom spec must error");

  // 5b. List renders single-line rows (no inline expansion) with readable Chinese spec
  const bodyEl = getEl("#panel-body");
  const initialHTML = bodyEl.innerHTML;
  assert(initialHTML.includes('data-timer-open="m1"'), "Expected #/timers to render clickable single-line timer row");
  assert(initialHTML.includes('class="tm-summary-text"'), "Expected single-line truncated summary element .tm-summary-text");
  assert(initialHTML.includes("每天 09:00"), "Expected readable Chinese spec pill in timer list");
  assert(!initialHTML.includes("tm-detail-body"), "Timer list must NOT render inline expanded detail panel");
  assert(!initialHTML.includes("0001"), "Paused timer with Go zero-time next_run must not render year 0001");

  // 5c. Clicking row opens centered modal #timer-edit-dlg and auto-parses `daily 09:00`
  const dlg = getEl("#timer-edit-dlg");
  assert.equal(dlg.open, false);
  for (const fn of (listeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-timer-open]" ? { dataset: { timerOpen: "m1" } } : null } });
  }
  assert.equal(dlg.open, true, "Clicking timer row must open #timer-edit-dlg modal");
  assert.equal(getEl("#tm-modal-id").textContent, "m1");
  assert.equal(modalPicker.dataset.mode, "daily", "Opening m1 (daily 09:00) must auto-select daily mode");
  assert.equal(modalControls.clock.value, "09:00", "Opening m1 must prefill 09:00");
  assert(getEl("#tm-modal-text").value.includes("第二行：如果有报错或阻塞则汇总关键日志告诉我"), "Modal textarea must show full multi-line prompt");
  assert.equal(getEl("#tm-modal-preview").textContent, "每天 09:00");

  // 5d. Switch to weekly mode, toggle mon + thu, set clock 10:30, edit text
  for (const fn of (listeners.get("#timer-edit-dlg:click") || [])) {
    fn({ target: { closest: (s) => s === "#tm-modal-picker button[type=button]" ? { dataset: { mode: "weekly" } } : null } });
  }
  assert.equal(modalPicker.dataset.mode, "weekly");
  const thuBtn = modalDayBtns.find((b) => b.dataset.day === "thu");
  for (const fn of (listeners.get("#timer-edit-dlg:click") || [])) {
    fn({ target: { closest: (s) => s === "#tm-modal-picker button[type=button]" ? thuBtn : null } });
  }
  modalControls.clock.value = "10:30";
  for (const fn of (listeners.get("#timer-edit-form:input") || [])) {
    fn({ target: { name: "clock", value: "10:30" } });
  }
  getEl("#tm-modal-text").value = "修改后的每周巡检提示词内容";
  for (const fn of (listeners.get("#timer-edit-form:input") || [])) {
    fn({ target: { name: "text", value: "修改后的每周巡检提示词内容", style: {}, scrollHeight: 100 } });
  }
  assert.equal(getEl("#tm-modal-preview").textContent, "每周一、四 10:30", "Modal preview must update live to 每周一、四 10:30");

  // 5e. Polling tick while modal is open must NOT refetch, close, or overwrite user input
  const pollBefore = timerGetCount;
  const timerPoll = intervals.find((x) => x.ms === 8000);
  assert(timerPoll, "Expected 8000ms timer refresh interval");
  timerPoll.fn();
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(timerGetCount, pollBefore, "Polling refresh must pause while timer modal is open");
  assert.equal(dlg.open, true, "Polling tick must not close open timer modal");
  assert.equal(getEl("#tm-modal-text").value, "修改后的每周巡检提示词内容", "Polling tick must not overwrite user input");

  // 5f. Submit modal -> PATCH /api/super/timers/m1 succeeds, updates list, and closes modal
  for (const fn of (listeners.get("#timer-edit-form:submit") || [])) {
    await fn({ preventDefault() {} });
  }
  assert.equal(patchCalls.length, 1, "Expected 1 PATCH call on modal save");
  assert.equal(patchCalls[0].id, "m1");
  assert.deepEqual(patchCalls[0].body, {
    spec: "weekly mon,thu 10:30",
    text: "修改后的每周巡检提示词内容",
    enabled: true,
  });
  assert.equal(dlg.open, false, "Successful save must close modal");
  assert(bodyEl.innerHTML.includes("每周一、四 10:30") && bodyEl.innerHTML.includes("修改后的每周巡检提示词内容"), "Timer list must reflect saved PATCH result");

  // 5g. Reopen modal, switch to custom mode with invalid spec -> 400 keeps modal open & preserves draft
  for (const fn of (listeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-timer-open]" ? { dataset: { timerOpen: "m1" } } : null } });
  }
  assert.equal(dlg.open, true);
  assert.equal(modalPicker.dataset.mode, "weekly", "Reopening m1 must auto-parse saved weekly spec");
  for (const fn of (listeners.get("#timer-edit-dlg:click") || [])) {
    fn({ target: { closest: (s) => s === "#tm-modal-picker button[type=button]" ? { dataset: { mode: "custom" } } : null } });
  }
  assert.equal(modalControls.custom_spec.value, "weekly mon,thu 10:30", "Switching to custom must prefill current spec");
  failNextPatch = true;
  modalControls.custom_spec.value = "daily 09:00 extra";
  getEl("#tm-modal-text").value = "保留弹框内用户编辑内容";
  for (const fn of (listeners.get("#timer-edit-form:submit") || [])) {
    await fn({ preventDefault() {} });
  }
  assert.equal(patchCalls.length, 2);
  assert.equal(dlg.open, true, "Backend 400 error must keep modal open");
  assert.equal(getEl("#tm-modal-msg").hidden, false, "Backend 400 must show inline error in modal");
  assert(getEl("#tm-modal-msg").textContent.includes("unexpected extra words"));
  assert.equal(getEl("#tm-modal-save").disabled, false, "Save button must re-enable after 400");
  assert.equal(modalControls.custom_spec.value, "daily 09:00 extra", "User custom spec draft must be preserved on 400");
  assert.equal(getEl("#tm-modal-text").value, "保留弹框内用户编辑内容", "User text draft must be preserved on 400");

  // 5h. Backdrop click closes modal; reopen and test Esc (cancel) + delete
  for (const fn of (listeners.get("#timer-edit-dlg:click") || [])) {
    fn({ target: dlg });
  }
  assert.equal(dlg.open, false, "Clicking backdrop (e.target === dlg) must close modal");

  // Reopen & delete with confirmation
  for (const fn of (listeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-timer-open]" ? { dataset: { timerOpen: "m1" } } : null } });
  }
  assert.equal(dlg.open, true);
  for (const fn of (listeners.get("#timer-edit-dlg:click") || [])) {
    fn({ target: { closest: (s) => s === "#tm-modal-del" ? {} : null } });
  }
  await new Promise((r) => setTimeout(r, 30));
  assert.deepEqual(deleteCalls, ["m1"], "Delete button in modal must call /api/super/timers/m1/delete");
  assert.equal(dlg.open, false, "Deleting timer must close modal");
  assert(!bodyEl.innerHTML.includes('data-timer-open="m1"'), "Deleted timer must disappear from list");

  // 5i. Modal DOM & Desktop/Mobile (375x812) CSS contract guards
  const indexHtml = fs.readFileSync("web/index.html", "utf8");
  assert(indexHtml.includes('id="timer-edit-dlg"') && indexHtml.includes('class="sheet tm-modal"'), "Expected #timer-edit-dlg modal in web/index.html");
  assert(indexHtml.includes('id="timer-edit-form"') && indexHtml.includes('id="tm-modal-picker"') && indexHtml.includes('id="tm-modal-msg"'), "Expected modal form, visual picker mount, and error banner in web/index.html");
  const quotaCss = fs.readFileSync("web/css/04-brain-trajectory-quota.css", "utf8");
  assert(quotaCss.includes("dialog.sheet.tm-modal") && quotaCss.includes("margin: auto"), "Expected centered dialog.sheet.tm-modal CSS");
  assert(quotaCss.includes(".tm-modal-body") && quotaCss.includes("overflow-y: auto") && quotaCss.includes("overflow-x: hidden"), "Expected .tm-modal-body internal vertical scrolling without horizontal overflow");
  assert(quotaCss.includes(".tm-sched-ctrl > [hidden] { display: none !important; }"), "Expected hidden guard on .tm-sched-ctrl children");
  assert(quotaCss.includes(".tm-row-head") && quotaCss.includes("minmax(0, 1fr)"), "Expected .tm-row-head grid with minmax(0, 1fr) to prevent mobile overflow");
  assert(quotaCss.includes(".tm-summary-text") && quotaCss.includes("text-overflow: ellipsis"), "Expected .tm-summary-text single-line ellipsis");
  assert(quotaCss.includes(".tm-next-prefix { display: none; }"), "Expected compact mobile rule hiding verbose next-run prefix under 520px");
}

await runTimerEditTests();

// 6. Mobile fullscreen / immersive mode & multi-step overall scale tests + CSS/HTML contracts.
async function runMobileFullscreenScaleTests() {
  function bootMobileEnv({ initScale = null, nativeFullscreen = true } = {}) {
    const ls = new Map();
    if (initScale !== null) ls.set("collie.mobileScale", JSON.stringify(initScale));
    const elListeners = new Map();
    const docListeners = new Map();
    const winListeners = new Map();
    const toasts = [];
    let reqFsCalls = 0;
    let exitFsCalls = 0;

    const makeEl = (id = "") => {
      const classes = new Set();
      const attrs = new Map();
      const el = {
        id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
        dataset: {},
        style: { setProperty() {} },
        classList: {
          add(...cs) { cs.forEach((c) => classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, force) {
            const on = force === undefined ? !classes.has(c) : Boolean(force);
            if (on) classes.add(c); else classes.delete(c);
            return on;
          },
          contains(c) { return classes.has(c); },
        },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
        selectedOptions: [],
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          if (!elListeners.has(k)) elListeners.set(k, []);
          elListeners.get(k).push(fn);
        },
        removeEventListener() {},
        append(child) {
          if (id === "#toasts" && child?.textContent) toasts.push(child.textContent);
        },
        after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(k, String(v)); },
        getAttribute(k) { return attrs.get(k) ?? null; },
        removeAttribute(k) { attrs.delete(k); },
        focus() {}, select() {}, click() {}, scrollTo() {},
        contains() { return false; },
        getBoundingClientRect() { return { left: 0, top: 0, right: 375, bottom: 40, width: 80, height: 32 }; },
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

    const scaleBtns = ["100", "90", "82", "75"].map((v) => {
      const b = makeEl(`mscale-${v}`);
      b.dataset.mscale = v;
      return b;
    });

    const docEl = makeEl("html");
    const doc = {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: docEl, activeElement: null,
      fullscreenElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: (s) => s === "#mobile-scale-opts button[data-mscale]" ? scaleBtns : [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    };
    if (nativeFullscreen) {
      docEl.requestFullscreen = async () => {
        reqFsCalls++;
        doc.fullscreenElement = docEl;
      };
      doc.exitFullscreen = async () => {
        exitFsCalls++;
        doc.fullscreenElement = null;
      };
    }

    const ctx = {
      console,
      setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
      clearTimeout() {},
      setInterval: () => 1,
      clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; },
      cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 375, innerHeight: 812, isSecureContext: true,
      navigator: { platform: "iPhone", userAgent: "Mobile", clipboard: { writeText: async () => {} } },
      localStorage: {
        getItem: (k) => ls.has(k) ? ls.get(k) : null,
        setItem: (k, v) => { ls.set(k, String(v)); },
      },
      location: {
        href: "https://101.200.80.58/#/collie",
        origin: "https://101.200.80.58",
        pathname: "/", search: "", hash: "#/collie", hostname: "101.200.80.58", protocol: "https:",
        replace(h) { this.hash = h; }, reload() {},
      },
      history: { replaceState() {} },
      matchMedia: (q) => ({ matches: q.includes("max-width: 760px"), addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener() {}
        close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      dispatchEvent() {},
      addEventListener(ev, fn) {
        if (!winListeners.has(ev)) winListeners.set(ev, []);
        winListeners.get(ev).push(fn);
      },
      document: doc,
      fetch: async () => ({
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({ ok: true, router: { alive: true, status: "idle" }, entries: [], pending: [], workers: [], machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [] }),
      }),
    };
    ctx.window = ctx;
    ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(appJS, ctx, { filename: "web/app.js" });
    return {
      ls, doc, docEl, getEl, scaleBtns, elListeners, docListeners, toasts,
      getFsCalls: () => ({ reqFsCalls, exitFsCalls }),
      fireEl: (id, ev, payload = {}) => { for (const fn of (elListeners.get(`${id}:${ev}`) || [])) fn(payload); },
      fireDoc: (ev, payload = {}) => { for (const fn of (docListeners.get(ev) || [])) fn(payload); },
    };
  }

  // 6a. Restores saved mobileScale ("82") on boot and supports switching 82% -> 75% -> 100% + Esc close.
  const envA = bootMobileEnv({ initScale: "82", nativeFullscreen: true });
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(envA.docEl.dataset.mobileScale, "82", "Expected saved mobileScale=82 to apply to html[data-mobile-scale]");
  assert.equal(envA.getEl("#mobile-scale-btn").innerHTML, "82%", "Expected #mobile-scale-btn to show active scale 82%");
  assert.equal(envA.getEl("#mobile-scale-btn").classList.contains("is-scaled"), true);
  assert.equal(envA.getEl("#mobile-scale-val").textContent, "82%");
  assert.equal(envA.scaleBtns.find((b) => b.dataset.mscale === "82").classList.contains("on"), true);

  // Open scale popover -> pick 75%
  envA.fireEl("#mobile-scale-btn", "click", { stopPropagation() {} });
  assert.equal(envA.getEl("#mobile-scale-pop").hidden, false, "Clicking #mobile-scale-btn must open #mobile-scale-pop");
  assert.equal(envA.getEl("#mobile-scale-btn").getAttribute("aria-expanded"), "true");
  envA.fireEl("#mobile-scale-opts", "click", { target: { closest: (s) => s === "button[data-mscale]" ? { dataset: { mscale: "75" } } : null } });
  assert.equal(envA.docEl.dataset.mobileScale, "75", "Selecting 75% must update html[data-mobile-scale]");
  assert.equal(envA.ls.get("collie.mobileScale"), '"75"', "Selecting 75% must persist to localStorage");
  assert.equal(envA.getEl("#mobile-scale-btn").innerHTML, "75%");
  assert.equal(envA.getEl("#mobile-scale-pop").hidden, true, "Selecting scale must close popover");

  // Reopen and close via Escape, then reset to 100%
  envA.fireEl("#mobile-scale-btn", "click", { stopPropagation() {} });
  assert.equal(envA.getEl("#mobile-scale-pop").hidden, false);
  envA.fireDoc("keydown", { key: "Escape" });
  assert.equal(envA.getEl("#mobile-scale-pop").hidden, true, "Escape must close #mobile-scale-pop");
  envA.fireEl("#mobile-scale-opts", "click", { target: { closest: (s) => s === "button[data-mscale]" ? { dataset: { mscale: "100" } } : null } });
  assert.equal(envA.docEl.dataset.mobileScale, undefined, "Selecting 100% must remove data-mobile-scale attribute");
  assert.equal(envA.getEl("#mobile-scale-btn").classList.contains("is-scaled"), false);
  assert(envA.getEl("#mobile-scale-btn").innerHTML.includes("<svg"), "Selecting 100% must restore scale SVG icon");

  // 6b. Native Fullscreen API enter, fullscreenchange browser-exit sync, and button exit.
  envA.getEl("#router-pop").hidden = false;
  envA.fireEl("#mobile-fs-btn", "click");
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(envA.docEl.dataset.mobileImmersive, "1", "Entering fullscreen must enable data-mobile-immersive");
  assert.equal(envA.getFsCalls().reqFsCalls, 1, "Expected native requestFullscreen() to be invoked");
  assert.equal(envA.getEl("#mobile-fs-btn").getAttribute("aria-pressed"), "true");
  assert.equal(envA.getEl("#router-pop").hidden, true, "Entering immersive mode must close open #router-pop");

  // Simulate user exiting native fullscreen via browser gesture (fullscreenchange)
  envA.doc.fullscreenElement = null;
  envA.fireDoc("fullscreenchange");
  assert.equal(envA.docEl.dataset.mobileImmersive, undefined, "Native fullscreen exit must also exit immersive compact mode");
  assert.equal(envA.getEl("#mobile-fs-btn").getAttribute("aria-pressed"), "false");

  // Enter again and exit via #mobile-fs-btn -> calls exitFullscreen()
  envA.fireEl("#mobile-fs-btn", "click");
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(envA.docEl.dataset.mobileImmersive, "1");
  envA.fireEl("#mobile-fs-btn", "click");
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(envA.getFsCalls().exitFsCalls, 1, "Expected exitFullscreen() when leaving native fullscreen via button");
  assert.equal(envA.docEl.dataset.mobileImmersive, undefined);

  // 6c. iOS Safari fallback (no Fullscreen API) toggles immersive compact mode cleanly with guidance toast.
  const envIOS = bootMobileEnv({ initScale: null, nativeFullscreen: false });
  await new Promise((r) => setTimeout(r, 20));
  envIOS.fireEl("#mobile-fs-btn", "click");
  assert.equal(envIOS.docEl.dataset.mobileImmersive, "1", "iOS fallback must activate data-mobile-immersive");
  assert.equal(envIOS.getEl("#mobile-fs-btn").classList.contains("active"), true);
  assert(envIOS.toasts.some((t) => t.includes("沉浸模式")), "iOS fallback must toast immersive mode hint");
  envIOS.fireEl("#mobile-fs-btn", "click");
  assert.equal(envIOS.docEl.dataset.mobileImmersive, undefined, "Second tap must exit iOS immersive fallback");
  assert.equal(envIOS.getEl("#mobile-fs-btn").classList.contains("active"), false);

  // 6d. HTML PWA meta & CSS contracts (desktop zero-regression, no transform:scale, 75% scale & immersive selectors).
  const idxHtml = fs.readFileSync("web/index.html", "utf8");
  assert(idxHtml.includes("viewport-fit=cover"), "Expected viewport-fit=cover in web/index.html");
  assert(idxHtml.includes('name="mobile-web-app-capable" content="yes"'), "Expected mobile-web-app-capable meta in web/index.html");
  assert(idxHtml.includes('name="apple-mobile-web-app-capable" content="yes"'), "Expected apple-mobile-web-app-capable meta in web/index.html");
  assert(idxHtml.includes('id="mobile-fs-btn"') && idxHtml.includes('id="mobile-scale-btn"') && idxHtml.includes('id="mobile-scale-pop"'), "Expected mobile fullscreen and scale controls in web/index.html");
  assert(idxHtml.includes('dataset.mobileScale'), "Expected pre-paint mobileScale restore script in web/index.html");

  const mobileCss = fs.readFileSync("web/css/05-artifacts-reader-lightbox.css", "utf8");
  assert(mobileCss.includes(".mobile-only, .mobile-scale-pop { display: none; }"), "Desktop must hide mobile-only fullscreen/scale controls by default");
  assert(mobileCss.includes(':root[data-mobile-scale="90"] { --ms: 0.9; }')
    && mobileCss.includes(':root[data-mobile-scale="82"] { --ms: 0.82; }')
    && mobileCss.includes(':root[data-mobile-scale="75"] { --ms: 0.75; }'), "Expected 90%/82%/75% --ms scale variables in mobile CSS");
  assert(!mobileCss.includes("transform: scale("), "Mobile scale CSS must NOT use transform: scale()");
  assert(mobileCss.includes(':root[data-mobile-immersive="1"] #v-collie .router-pill')
    && mobileCss.includes(':root[data-mobile-immersive="1"] #v-collie .d-meta'), "Immersive mode must hide Row 2 .router-pill and .d-meta on mobile");
}

await runMobileFullscreenScaleTests();

// 7. M1.3 Eval Health view (#/eval and #/trace redirect, utility, deduped issues, diagnose handoff)
{
  const html = fs.readFileSync("web/index.html", "utf8");
  assert(html.includes('id="nav-eval" href="#/eval"') && html.includes("<span>运行健康</span>"), "Expected #nav-eval -> #/eval labeled 运行健康 in web/index.html");
  assert(!html.includes("运行监控"), "Expected old 运行监控 label to be replaced in web/index.html");
  assert(!html.includes("执行轨迹"), "Expected old 执行轨迹 label to be completely replaced in web/index.html");
  for (const jf of jsFiles) {
    const jsSrc = fs.readFileSync("web/js/" + jf, "utf8");
    assert(!jsSrc.includes("运行监控"), `Expected zero stale 运行监控 references in web/js/${jf}`);
  }
  const cmdkSrc = fs.readFileSync("web/js/06-input-launcher-boot.js", "utf8");
  assert(cmdkSrc.includes('title: "运行健康"') && cmdkSrc.includes('location.hash = "#/eval"'), "Expected command palette to list 运行健康 pointing at #/eval");

  const evalView = runScenario(true, "#/trace");
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(evalView.getEl("#panel-name").textContent, "运行健康", "Expected #/trace to redirect to 运行健康");
  for (const [ms, status] of [[null, "nodata"], [19.99, "ok"], [20, "warn"], [40, "warn"], [99.99, "warn"], [100, "err"]]) {
    const view = evalView.fixture.evalHTML({ charts: { latency: { sqlite_p95_ms: ms } } });
    assert(view.includes(`<span>SQLite 刷盘 P95</span><b class="is-${status}">`), `SQLite P95 at ${ms} ms`);
  }
  const memoryView = evalView.fixture.evalHTML({ charts: { memory: { upfront_budget: 13312, upfront_bytes: 13313 } } });
  assert(memoryView.includes('公共常驻记忆（建议上限 13.0 KB）</span><b class="is-err">'), "Monitor must use the API budget");

  // Top 5 KPIs, compact issue block (with CLI copy preserved), and zero timeline markup
  const evalHTML24 = evalView.getEl("#panel-body").innerHTML;
  assert(evalHTML24.includes("eval-overall is-warn") && evalHTML24.includes("<span>告警</span>"), "Expected overall health badge 告警 for warn status");
  for (const kpi of ["整体健康", "派发成功率", "投递 P95", "首验通过率", "待处理数"]) {
    assert(evalHTML24.includes(`<span class="mon-kpi-lbl">${kpi}</span>`), `Expected top KPI ${kpi}`);
  }
  assert(evalHTML24.includes("调度闭环健康") && evalHTML24.includes("底层运行水位"), "Expected active sections in #/eval");
  assert(evalHTML24.includes("派发一次成功率") && evalHTML24.includes("100.0% (5/5)") && evalHTML24.includes("预期 ≥95%") && evalHTML24.includes("样本 5"), "Expected metric card with display, expected, and sample count");
  assert(evalHTML24.includes("eval-dot is-nodata") && evalHTML24.includes("—"), "Expected nodata metric dot and em-dash display");
  assert(evalHTML24.includes("模型交付与效率") && evalHTML24.includes("75.0% (3/4)"), "Expected delivery metrics");
  assert(!evalHTML24.includes("eval-future") && !evalHTML24.includes("待后续阶段点亮"), "All sections active should omit the future row");
  assert(evalHTML24.includes("eval-issues") && evalHTML24.includes("待处理问题") && evalHTML24.includes("collie ledger events --task t_42") && evalHTML24.includes('data-eval-copy="collie ledger events --task t_42"'), "Expected compact issue list with copyable cli_hint");
  assert(evalHTML24.includes('data-eval-diagnose="top"') && evalHTML24.includes("一键让主脑诊断"), "Expected top one-click Collie diagnose button");
  assert(!evalHTML24.includes("trace-list") && !evalHTML24.includes("tc-steps"), "Expected zero timeline or raw event stream markup in #/eval");

  const ghCss = fs.readFileSync("web/css/06-project-github.css", "utf8");
  assert(/\.gh-branch-acts\s*:is\(select,\s*\.pick\)\s*\{[^}]*width:\s*auto;/.test(ghCss), "Desktop .gh-branch-acts picker must use width: auto so it stays on one line");
  assert(/@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*\.gh-pat-label\s*\{\s*flex:\s*0\s+0\s+auto;\s*\}/.test(ghCss), "Mobile .gh-pat-label must reset flex-basis to avoid tall blank gap");

  // Full memory-health payload, 3 live panels (主脑记忆水位 · 交接与 Dream · 仓库规范效用), zero zombie indicators, SVG explore trend, zero-denominator em-dash, and legacy Hub fallback
  const fullPayload = {
    window: "24h",
    overall_status: "warn",
    sections: [
      { id: "dispatch", label: "调度闭环健康", active: true, metrics: [
        { id: "dispatch_first_success", label: "派发一次成功率", value: 96, display: "96.0% (24/25)", expected: "≥95%", status: "ok", sample_count: 25 },
        { id: "result_delivery_p95_s", label: "系统投递 P95", value: 12.3, display: "12.300s", expected: "<30s", status: "ok", sample_count: 10 },
        { id: "result_queue_p95_s", label: "主脑排队 P95", value: 154.6, display: "154.600s", expected: "观察值", status: "ok", sample_count: 3 },
      ] },
      { id: "memory", label: "记忆健康", active: true, metrics: [
        { id: "memory_upfront_pct", label: "主脑常驻记忆水位", value: 66.7, display: "66.7% (8.0/12 KiB)", expected: "≤100%", status: "ok", sample_count: 1 },
        { id: "memory_handover_fail_pct", label: "交接失效率", value: 12.5, display: "12.5% (1/8)", expected: "= 0%", status: "warn", sample_count: 8 },
        { id: "memory_zombie_notes_pct", label: "僵尸笔记率（30 天）", value: 10.0, display: "10.0% (2/20)", expected: "<20%", status: "ok", sample_count: 20 },
      ] },
      { id: "delivery", label: "模型交付与效率", active: true, metrics: [
        { id: "delivery_first_pass_pct", label: "首交验收通过率", value: 85, display: "85.0% (17/20)", expected: "≥75%", status: "ok", sample_count: 20 },
      ] },
    ],
    charts: {
      outcomes: { accepted: 17, pending_review: 2, running: 1, cancelled: 0, failed: 1, total: 21 },
      trend: [{ label: "10:00", total: 5, completed: 5, failed: 0, cancelled: 0, p95_ms: 8200 }],
      latency: { dispatch_p50_s: 3.1, dispatch_p95_s: 9.2, result_p50_s: 4.5, result_p95_s: 12.3, sqlite_p95_ms: 6.4 },
      engines: [{ engine: "codex", tasks: 12, outcomes: 10, accepted: 9, success_pct: 90, timed_tasks: 10, total_s: 320 }],
      nodes: [{ name: "Hub", os: "linux", local: true, online: true }],
      storage: { total_bytes: 102400, wal_bytes: 4096, engine_events_bytes: 51200, entries_bytes: 30000, triggers_bytes: 10000, other_bytes: 11200, wait_count: 0, busy_count: 0, max_tx_ms: 4.2 },
      memory: { upfront_bytes: 8192, upfront_budget: 12288, total_bytes: 24576, notes_count: 20, open_tasks: 3, done_tasks: 8, dream_days: [{ label: "12-28", ran: true, at: "04:00", bytes: 512 }] },
      brain: { kind: "agy", machine: "Hub", model: "gemini-4-neon", effort: "high", queued_triggers: 0, pending_outbox: 0, dream_at: "04:00", quotas: [] },
      automation: { timers_enabled: 2, timers_total: 2, skills_count: 3, sync_conflicts: 0 },
      infra: { proxy_addr: "127.0.0.1:18793", proxy_up: true, cert_days_left: 5.2 },
    },
    utility: {
      zombie30: { bad: 2, n: 20, items: ["notes/foo.md"] },
      explore: [
        { project: "collie", day: "2026-12-27", p50: 2, p90: 6, n: 10 },
        { project: "collie", day: "2026-12-28", p50: 3, p90: 8, n: 12 },
      ],
      handover: { bad: 1, n: 8 },
      rewrite7: 2,
      dream: { abnormal: 1, restored: 1, runs: 7 },
    },
    anomalies: [
      { id: "dup_warn", severity: "warn", title: "重复告警", detail: "第一次出现 t123 e123", task_id: "t123", cli_hint: "collie ledger events --task t123" },
      { id: "dup_warn", severity: "warn", title: "重复告警", detail: "第二次出现 t123", task_id: "t123", cli_hint: "collie ledger events --task t123" },
      { id: "crit_err", severity: "crit", title: "关键异常", detail: "检测到故障 e123", task_id: "t_99", cli_hint: "collie ledger events --task t_99" },
      { id: "warn_two", severity: "warn", title: "告警二", detail: "详情二", task_id: "t_2", cli_hint: "collie eval --window 24h" },
      { id: "warn_three", severity: "warn", title: "告警三", detail: "详情三", task_id: "t_3", cli_hint: "collie eval --window 24h" },
    ],
  };

  const fullHTML = evalView.fixture.evalHTML(fullPayload);
  assert(fullHTML.includes('class="mon-kpi-lbl">系统投递 P95') && fullHTML.includes("主脑排队 P95 · 154.600s（3 条）") && fullHTML.includes("不计入系统投递"), "Expected separate system and queue timings");
  for (const [seconds, status] of [[29, "ok"], [30, "warn"], [119, "warn"], [120, "err"]]) {
    const view = evalView.fixture.evalHTML({ ...fullPayload, charts: { latency: { result_p95_s: seconds } } });
    assert(view.includes(`<span>系统投递 P95</span><b class="is-${status}">`), `Result P95 at ${seconds}s`);
  }
  const idxUtil = fullHTML.indexOf('data-eval-panel="utility"');
  const idxDeliv = fullHTML.indexOf('data-eval-panel="delivery"');
  const idxBrain = fullHTML.indexOf('data-eval-panel="brain"');
  const idxNodes = fullHTML.indexOf('data-eval-panel="nodes"');
  const idxStor = fullHTML.indexOf('data-eval-panel="storage"');
  assert(idxUtil > 0 && idxUtil < idxDeliv && idxDeliv < idxBrain && idxBrain < idxNodes && idxNodes < idxStor, "Expected 5 panels ordered: 记忆健康 -> 交付 -> 主脑 -> 节点 -> 存储");
  assert(fullHTML.includes("<h3>记忆健康</h3>") && fullHTML.includes("mon-util-stages is-3"), "Expected 3-block 记忆健康 panel");
  for (const stage of ["主脑记忆水位", "交接与 Dream", "仓库规范效用"]) {
    assert(fullHTML.includes(`<span class="mon-stage-tag">${stage}</span>`), `Expected memory health block ${stage}`);
  }
  for (const zombie of ["首包完整率", "提案采纳率", "首包预算占比 P95", "项目命中", "跨项误注", "待审提案", "噪音条目", "Evidence 失效率"]) {
    assert(!fullHTML.includes(zombie), `Zombie indicator ${zombie} must be removed from #/eval`);
  }
  assert(fullHTML.includes("mon-explore-svg") && fullHTML.includes("mon-explore-grad") && fullHTML.includes("探索步数 · 2026-12-28") && fullHTML.includes("data-mon-tip-rows="), "Expected native SVG explore trend with tooltip metadata");
  assert(fullHTML.includes("12.5%") && fullHTML.includes("异常 1/8"), "Expected handover failure rate");
  assert(fullHTML.includes("2 次") && fullHTML.includes(">7 天</span>"), "Expected rewrite7 with fixed 7d badge");
  assert(fullHTML.includes("1 异常") && fullHTML.includes("共 7 次 · 恢复 1"), "Expected dream abnormal/restored metric");
  assert(fullHTML.includes("10.0%") && fullHTML.includes("2/20 篇") && fullHTML.includes("notes/foo.md") && fullHTML.includes(">30 天</span>"), "Expected zombie30 with fixed 30d badge and item chip");

  // Dedup + severity sort + default 3-row cap
  assert(fullHTML.includes("4 项 · 已聚合 5 条"), "Expected 5 anomalies with duplicate (id,task_id) merged to 4 items");
  assert(fullHTML.includes("eval-issue-dup") && fullHTML.includes("×2"), "Expected duplicate count badge ×2");
  assert(fullHTML.indexOf("关键异常") < fullHTML.indexOf("重复告警"), "Expected crit issue sorted above warn issues");
  assert(fullHTML.includes("展开其余 1 项问题") && !fullHTML.includes("告警三"), "Expected default compact view to cap at 3 rows");

  // Zero-denominator display as "—"
  const zeroHTML = evalView.fixture.evalHTML({
    window: "24h",
    utility: {
      zombie30: { bad: 0, n: 0, items: [] },
      explore: [],
      handover: { bad: 0, n: 0 },
      rewrite7: 0,
      dream: { abnormal: 0, restored: 0, runs: 0 },
    },
  });
  assert(zeroHTML.includes("当前窗口暂无探索步数样本") && (zeroHTML.match(/mon-util-val is-nodata">—</g) || []).length >= 3, "Expected zero denominators to render em-dash");

  // Legacy Hub fallback (missing utility field)
  const legacyPayload = { ...fullPayload };
  delete legacyPayload.utility;
  const legacyHTML = evalView.fixture.evalHTML(legacyPayload);
  assert(!legacyHTML.includes("mon-util-stages") && legacyHTML.includes("mon-panel-utility is-legacy"), "Expected legacy Hub without utility to hide new utility stages");
  assert(legacyHTML.includes("公共常驻记忆（建议上限 12.0 KB）") && legacyHTML.includes("近 7 天夜间 Dream 打卡") && !legacyHTML.includes("首包预算占比 P95"), "Expected legacy Hub fallback to keep slim Memory & Dream overview");

  // Switch window to 7d (healthy, empty anomalies -> anomaly block omitted)
  for (const fn of (evalView.listeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-eval-win]" ? { dataset: { evalWin: "7d" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 40));
  const evalHTML7d = evalView.getEl("#panel-body").innerHTML;
  assert(evalHTML7d.includes("eval-overall is-ok") && evalHTML7d.includes("<span>健康</span>"), "Expected switching to 7d to render 健康 status");
  assert(!evalHTML7d.includes("eval-issues"), "Expected empty anomalies array to omit pending issues section completely");

  // Interactive test: expand 4th row, toggle detail, Alpine Slate confirm dialog (cancel/confirm/auto-send/double-click guard/failure/draft preservation)
  assert(html.includes('id="confirm-dlg"') && html.includes('id="confirm-form"') && html.includes('id="confirm-msg"'), "Expected lightweight Alpine Slate #confirm-dlg in web/index.html");
  assert(!/window\.confirm|\bconfirm\s*\(/.test(fs.readFileSync("web/js/03b-monitor-eval.js", "utf8")), "03b-monitor-eval.js must not use native window.confirm");
  assert(!/requestCollieDiagnose[\s\S]{0,600}\bconfirm\s*\(/.test(fs.readFileSync("web/js/02-collie-chat.js", "utf8")), "requestCollieDiagnose must use Alpine Slate confirm dialog, not native confirm()");

  const diagSc = (() => {
    const listeners = new Map();
    const els = new Map();
    const ss = new Map();
    const sayCalls = [];
    const toasts = [];
    let sayResponder = async () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ entry: "e901" }) });
    const makeEl = (id = "") => {
      const el = {
        id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} },
        classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
        selectedOptions: [],
        addEventListener(ev, fn) { const k = `${id}:${ev}`; if (!listeners.has(k)) listeners.set(k, []); listeners.get(k).push(fn); },
        removeEventListener() {}, append(node) { if (id === "#toasts" && node?.textContent) toasts.push(node.textContent); }, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute() {}, removeAttribute() {},
        focus() {}, setSelectionRange() {}, select() {}, click() {}, scrollTo() {},
        getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
        querySelector: (s) => getEl(s), querySelectorAll: () => [], closest: () => null,
        showModal() { this.open = true; }, close() { this.open = false; },
      };
      el.parentElement = el; el.parentNode = el;
      return el;
    };
    const getEl = (s) => { if (!els.has(s)) els.set(s, makeEl(s)); return els.get(s); };
    const ctx = {
      console,
      setTimeout: (fn, ms = 0) => { if ((ms || 0) < 1000) Promise.resolve().then(fn); return 1; }, clearTimeout() {},
      setInterval: () => 1, clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
      localStorage: { getItem: () => null, setItem() {} },
      sessionStorage: { getItem: (k) => ss.get(k) ?? null, setItem: (k, v) => ss.set(k, String(v)), removeItem: (k) => ss.delete(k) },
      location: { href: "https://101.200.80.58/#/eval", origin: "https://101.200.80.58", pathname: "/", search: "", hash: "#/eval", hostname: "101.200.80.58", protocol: "https:", replace(h) { this.hash = h; }, reload() {} },
      history: { replaceState() {} },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class { static CONNECTING = 0; static OPEN = 1; static CLOSED = 2; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
      Event: class { constructor(t) { this.type = t; } },
      dispatchEvent() {}, addEventListener() {},
      document: { hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null, hasFocus: () => true, getElementById: (id) => getEl("#" + id), querySelector: (s) => getEl(s), querySelectorAll: () => [], createElement: (t) => makeEl(t), addEventListener() {} },
      fetch: async (u, opts) => {
        if (String(u).includes("/api/super/say")) {
          const parsed = opts?.body ? JSON.parse(opts.body) : {};
          sayCalls.push(parsed);
          return sayResponder(parsed);
        }
        if (String(u).includes("/api/super/eval")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => fullPayload };
        if (String(u).includes("/api/super")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: { alive: true, status: "idle", kind: "agy", model: "gemini-4-neon" }, entries: [], pending: [], workers: [] }) };
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, machines: [{ id: "hub", name: "Hub", os: "linux", online: true, local: true }], agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [] }) };
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "evalHTML"), ctx, { filename: "web/app.js" });
    return {
      ctx, getEl, listeners, ss, sayCalls, toasts,
      setSayResponder(fn) { sayResponder = fn; },
      async clickPanel(matchSel, val) {
        for (const fn of (listeners.get("#panel-body:click") || [])) {
          await fn({ target: { closest: (s) => s === matchSel ? val : null } });
        }
      },
      async submitConfirm() {
        for (const fn of (listeners.get("#confirm-form:submit") || [])) {
          await fn({ preventDefault() {} });
        }
      },
      async cancelConfirm() {
        for (const fn of (listeners.get("#confirm-cancel:click") || [])) {
          await fn({ preventDefault() {} });
        }
      },
    };
  })();
  await new Promise((r) => setTimeout(r, 60));

  // Click expand more -> reveals 4th item 告警三
  await diagSc.clickPanel("[data-eval-issues-more]", {});
  assert(diagSc.getEl("#panel-body").innerHTML.includes("告警三") && diagSc.getEl("#panel-body").innerHTML.includes("收起至前 3 项"), "Expected clicking expand-more to reveal 4th issue");

  // Toggle detail of crit_err::t_99
  await diagSc.clickPanel("[data-eval-issue-toggle]", { dataset: { evalIssueToggle: "crit_err::t_99" } });
  assert(diagSc.getEl("#panel-body").innerHTML.includes('aria-expanded="true"') && diagSc.getEl("#panel-body").innerHTML.includes('data-eval-copy="collie ledger events --task t_99"'), "Expected toggling issue row to expand details and CLI copy");

  // Seed user draft & persist it in sessionStorage
  diagSc.getEl("#super-input").value = "保留我的草稿";
  diagSc.ss.set("collie.superDraft", JSON.stringify({ text: "保留我的草稿", re: null }));

  // 1) Cancel flow: opens #confirm-dlg with exact prompt, cancel does not navigate or send
  await diagSc.clickPanel("[data-eval-diagnose-issue]", { dataset: { evalDiagnoseIssue: "dup_warn::t123" } });
  assert.equal(diagSc.getEl("#confirm-dlg").open, true, "Clicking diagnose must open #confirm-dlg");
  assert.equal(diagSc.getEl("#confirm-msg").textContent, "是否通过主脑进行问题诊断？", "Confirm dialog message mismatch");
  assert.equal(diagSc.ctx.location.hash, "#/eval", "Must stay on #/eval before confirmation");
  assert.equal(diagSc.sayCalls.length, 0, "Must not send before confirmation");
  await diagSc.cancelConfirm();
  assert.equal(diagSc.getEl("#confirm-dlg").open, false, "Cancel must close #confirm-dlg");
  assert.equal(diagSc.ctx.location.hash, "#/eval", "Cancel must not navigate");
  assert.equal(diagSc.sayCalls.length, 0, "Cancel must not send /api/super/say");
  assert.equal(diagSc.getEl("#super-input").value, "保留我的草稿", "Cancel must preserve user draft");

  // 2) Confirm + auto-send + duplicate-submit guard + draft preservation + ID sanitization
  let releaseFirstSay;
  diagSc.setSayResponder(() => new Promise((resolve) => { releaseFirstSay = () => resolve({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ entry: "e901" }) }); }));
  await diagSc.clickPanel("[data-eval-diagnose-issue]", { dataset: { evalDiagnoseIssue: "dup_warn::t123" } });
  assert.equal(diagSc.getEl("#confirm-dlg").open, true);
  const p1 = diagSc.submitConfirm();
  const p2 = diagSc.submitConfirm(); // double-submit while sending
  await diagSc.clickPanel("[data-eval-diagnose]", { dataset: { evalDiagnose: "top" } }); // blocked while sending
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(diagSc.sayCalls.length, 1, "Double-click guard must only send one /api/super/say request");
  assert.equal(diagSc.getEl("#confirm-dlg").open, false, "Confirm must close #confirm-dlg immediately");
  assert.equal(diagSc.ctx.location.hash, "#/collie", "Confirm must navigate to #/collie");
  assert.equal(diagSc.getEl("#v-collie").hidden, false, "#v-collie must be visible after confirm");
  releaseFirstSay();
  await Promise.all([p1, p2]);
  const issueText = diagSc.sayCalls[0].text || "";
  assert(issueText.includes("24h") && issueText.includes("重复告警") && issueText.includes("已聚合 2 条"), "Expected structured issue diagnosis context in sent payload");
  assert(!/\bt123\b|\bt_99\b|\be123\b|\bt_42\b/.test(issueText), "Sent diagnosis must never leak internal t123/t_99/e123 IDs");
  assert(diagSc.toasts.some((t) => t.includes("已发送诊断请求给主脑")), "Success must surface sent toast: " + JSON.stringify(diagSc.toasts));
  assert.equal(diagSc.getEl("#super-input").value, "保留我的草稿", "Auto-send must NOT overwrite or pollute #super-input draft");
  assert((diagSc.ss.get("collie.superDraft") || "").includes("保留我的草稿"), "User draft must remain in sessionStorage");
  assert(diagSc.getEl("#super-thread").innerHTML.includes("重复告警"), "Auto-sent diagnostic message must appear in #super-thread");

  // 3) Utility item (zombie30) + top diagnose confirm flows
  diagSc.setSayResponder(async () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ entry: "e902" }) }));
  diagSc.ctx.location.hash = "#/eval";
  await diagSc.clickPanel("[data-eval-diagnose-util]", { dataset: { evalDiagnoseUtil: "zombie30" } });
  await diagSc.submitConfirm();
  const utilText = diagSc.sayCalls[1].text || "";
  assert(utilText.includes("notes/foo.md") && utilText.includes("近 30 天"), "Expected utility diagnose payload with path & fixed window");
  assert.equal(diagSc.getEl("#super-input").value, "保留我的草稿");

  diagSc.setSayResponder(async () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ entry: "e903" }) }));
  diagSc.ctx.location.hash = "#/eval";
  await diagSc.clickPanel("[data-eval-diagnose]", { dataset: { evalDiagnose: "top" } });
  await diagSc.submitConfirm();
  const topText = diagSc.sayCalls[2].text || "";
  assert(topText.includes("24h") && topText.includes("96.0% (24/25)") && topText.includes("66.7% (8.0/12 KiB)") && topText.includes("notes/foo.md"), "Expected top diagnose payload to carry window, metrics, and readable paths");
  assert(!topText.includes("conventions/a") && !topText.includes("doc:path"), "Top diagnose payload must omit removed noise/evidence items");
  assert(!/\bt123\b|\bt_99\b|\be123\b|\bt_42\b/.test(topText), "Top diagnose payload must never leak internal IDs");
  assert.equal(diagSc.getEl("#super-input").value, "保留我的草稿");

  // 4) Failure feedback: HTTP 500 surfaces clear toast and keeps draft unpolluted, and HTTP 400 resets busy lock
  diagSc.setSayResponder(async () => ({ ok: false, status: 500, statusText: "Internal Server Error", headers: { get: () => "" }, json: async () => ({ error: "boom 500" }) }));
  diagSc.ctx.location.hash = "#/eval";
  await diagSc.clickPanel("[data-eval-diagnose]", { dataset: { evalDiagnose: "top" } });
  await diagSc.submitConfirm();
  assert(diagSc.toasts.some((t) => t.includes("诊断请求发送失败") && t.includes("boom 500")), "HTTP 500 must surface clear failure toast: " + JSON.stringify(diagSc.toasts));
  assert.equal(diagSc.getEl("#super-input").value, "保留我的草稿", "500 failure must not pollute user draft");

  diagSc.setSayResponder(async () => ({ ok: false, status: 400, statusText: "Bad Request", headers: { get: () => "" }, json: async () => ({ error: "invalid body" }) }));
  diagSc.ctx.location.hash = "#/eval";
  await diagSc.clickPanel("[data-eval-diagnose]", { dataset: { evalDiagnose: "top" } });
  assert.equal(diagSc.getEl("#confirm-dlg").open, true, "Busy lock must reset after 500 so dialog re-opens cleanly");
  await diagSc.submitConfirm();
  assert(diagSc.toasts.some((t) => t.includes("发送失败") && t.includes("invalid body")), "HTTP 400 must surface clear failure toast: " + JSON.stringify(diagSc.toasts));
  assert.equal(diagSc.getEl("#super-input").value, "保留我的草稿", "400 failure must not pollute user draft");
}

// 8. P2 frontend: selection excerpt quotes + draft protection, memory meta=1 + ETag/304 cache,
//    and workers=index + ended worker on-demand detail expansion.
async function runP2FrontendTests() {
  const idxHtml = fs.readFileSync("web/index.html", "utf8");
  const convCss = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  assert(idxHtml.includes('id="sel-quote-bar"') && idxHtml.includes('id="sel-quote-pop"'), "Expected lightweight selection quote controls in web/index.html");
  assert(convCss.includes(".re.is-excerpt") && convCss.includes(".sel-quote-pop") && convCss.includes(".sel-quote-bar"), "Expected excerpt and selection quote styles in 01-conversation-composer.css");
  assert(!idxHtml.includes("sheet-backdrop") && !idxHtml.includes("drawer-sheet"), "Must not introduce upstream drawer/sheet markup");

  const listeners = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const ss = new Map();
  const els = new Map();
  const sseUrls = [];
  const sseHandlers = new Map();
  const fetchLog = [];
  let sayPayload = null, pauseSay;
  let workerDetailCalls = 0;
  let memMetaCalls = 0;
  const memFileCalls = [];
  let memEtag = '"etag-v1"';
  let memText = "# 当前概览\n\n第一版内容";

  const makeEl = (id = "") => {
    const attrs = new Map();
    const el = {
      id, hidden: false, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
      className: "", dataset: {}, style: { setProperty() {} },
      classList: {
        _set: new Set(),
        add(...cs) { cs.forEach((c) => this._set.add(c)); },
        remove(...cs) { cs.forEach((c) => this._set.delete(c)); },
        toggle(c, on) { if (on === undefined) { if (this._set.has(c)) this._set.delete(c); else this._set.add(c); } else if (on) this._set.add(c); else this._set.delete(c); },
        contains(c) { return this._set.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 120, clientHeight: 600, offsetWidth: 260, offsetHeight: 36,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!listeners.has(k)) listeners.set(k, []);
        listeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute(k, v) { attrs.set(k, String(v)); this[k] = v; },
      getAttribute(k) { return attrs.get(k) ?? null; },
      removeAttribute(k) { attrs.delete(k); delete this[k]; },
      focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 100, top: 200, right: 360, bottom: 236, width: 260, height: 36 }; },
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      contains(node) { return node === this || (node && node._parent === this); },
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };

  // Mock selection state for desktop selection quote
  const superThread = getEl("#super-thread");
  const superInput = getEl("#super-input");
  const composerForm = getEl("#super-composer");
  composerForm.querySelector = (s) => {
    if (s === "textarea") return superInput;
    if (s === "[type=submit]" || s === ".send") return getEl("#super-send");
    return getEl(s);
  };
  const msgEl = makeEl("msg-m1");
  msgEl.dataset.id = "m1";
  msgEl.classList.add("msg", "assistant");
  const bodyEl = makeEl("msg-m1-body");
  bodyEl.classList.add("body");
  bodyEl._parent = msgEl;
  const textNode = { nodeType: 3, parentElement: bodyEl, _parent: bodyEl };
  bodyEl.closest = (sel) => (sel === ".body" ? bodyEl : (sel === ".msg[data-id]" || sel === "#super-thread .msg[data-id]") ? msgEl : null);
  msgEl.closest = (sel) => ((sel === ".msg[data-id]" || sel === "#super-thread .msg[data-id]") ? msgEl : null);
  superThread.contains = (n) => n === msgEl || n === bodyEl || n === textNode;

  let activeSelection = { isCollapsed: true, rangeCount: 0, toString: () => "", removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; } };

  const initialSnap = {
    ok: true,
    router: { alive: true, status: "idle", kind: "claude", machine: "local", model: "claude-opus" },
    entries: [
      { id: "m1", role: "collie", text: "第一段重要结论，支持选段摘录引用并验证超长截断。", at: "2026-12-11T04:00:00Z" },
      { id: "m2", role: "user", text: "针对选段追问", at: "2026-12-11T04:01:00Z", re: { entry: "m1", who: "Collie", text: "第一段重要结论", excerpt: true } },
      { id: "ev1", role: "event", tone: "spawn", ref: "w_done", text: "派出 w_done", at: "2026-12-11T04:02:00Z" },
    ],
    pending: [],
    workers: [
      { name: "w_done", kind: "codex", status: "done", ended: true, detail_pending: true, dir: "/repo", machine_name: "win", started: "2026-12-11T03:50:00Z", finished: "2026-12-11T03:55:00Z" },
    ],
    machines: [{ id: "local", name: "win", online: true, local: true, os: "windows" }],
    agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [],
  };

  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    activeElement: null,
    visibilityState: "visible",
    querySelector: (s) => getEl(s),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl(tag),
    addEventListener(ev, fn) {
      if (!docListeners.has(ev)) docListeners.set(ev, []);
      docListeners.get(ev).push(fn);
    },
    removeEventListener() {},
  };

  const ctx = {
    console,
    confirm: () => true,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: {
      getItem: (k) => (ss.has(k) ? ss.get(k) : null),
      setItem: (k, v) => ss.set(k, String(v)),
      removeItem: (k) => ss.delete(k),
    },
    location: {
      href: "https://101.200.80.58/#/collie",
      origin: "https://101.200.80.58",
      pathname: "/", search: "", hash: "#/collie", hostname: "101.200.80.58", protocol: "https:",
      replace(h) { this.hash = h; }, reload() {},
    },
    history: { replaceState() {} },
    matchMedia: (q) => ({ matches: String(q || "").includes("hover: hover"), addEventListener() {} }),
    getSelection: () => activeSelection,
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor(url) { this.url = url; this.readyState = 1; sseUrls.push(url); }
      addEventListener(ev, fn) { sseHandlers.set(ev, fn); }
      close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) {
      if (!winListeners.has(ev)) winListeners.set(ev, []);
      winListeners.get(ev).push(fn);
    },
    document: doc,
    fetch: async (url, opts = {}) => {
      const u = String(url);
      fetchLog.push({ url: u, method: opts.method || "GET", headers: opts.headers || {} });
      if (u === "/api/me") return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ auth: false }) };
      if (u.startsWith("/api/super?workers=index")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => initialSnap };
      }
      if (u === "/api/super/say") {
        sayPayload = JSON.parse(opts.body || "{}");
        if (pauseSay) await pauseSay;
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, entry: "m3" }) };
      }
      if (u === "/api/super/worker/w_done") {
        workerDetailCalls++;
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            worker: {
              ...initialSnap.workers[0],
              detail_pending: false,
              task: "完整任务说明：核查内存缓存",
              last_report: "已完成 ETag 304 校验",
              note: "耗时 3m",
              last_error: "",
            },
          }),
        };
      }
      if (u.startsWith("/api/super/memory?meta=1")) {
        memMetaCalls++;
        assert(u.includes("inline=active"), `Expected #/memory to request inline=active, got ${u}`);
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            meta_mode: true,
            dir: "/mem",
            files: [
              { path: "memory/instructions.md", name: "instructions.md", text: "", size: 42, mod: "2026-12-11T04:00:00Z" },
              { path: "memory/notes/design.md", name: "notes/design.md", text: "", size: 30, mod: "2026-12-11T03:00:00Z" },
            ],
            dreams: [],
            skills: [],
            dream_at: "04:00",
          }),
        };
      }
      if (u.startsWith("/api/super/memory?file=")) {
        const reqPath = decodeURIComponent(u.slice("/api/super/memory?file=".length));
        const inm = opts.headers?.["If-None-Match"] || "";
        memFileCalls.push({ path: reqPath, inm });
        if (reqPath === "memory/instructions.md" && inm === memEtag) {
          return { ok: false, status: 304, headers: { get: (k) => (k.toLowerCase() === "etag" ? memEtag : "") }, json: async () => ({}) };
        }
        return {
          ok: true, status: 200,
          headers: { get: (k) => (k.toLowerCase() === "etag" ? memEtag : "") },
          json: async () => ({ file: { path: reqPath, name: reqPath.replace(/^memory\//, ""), text: memText, size: memText.length, mod: "2026-12-11T04:00:00Z" } }),
        };
      }
      if (u === "/api/super/memory" && (opts.method === "POST" || opts.body)) {
        const b = JSON.parse(opts.body || "{}");
        memText = b.text || "";
        memEtag = '"etag-v2"';
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [], machines: initialSnap.machines }) };
      }
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [], machines: initialSnap.machines }) };
    },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));

  // 8a. Snapshot & SSE use ?workers=index
  assert(fetchLog.some((x) => x.url === "/api/super?workers=index"), "Boot snapshot must request /api/super?workers=index");
  assert(sseUrls.includes("/api/events?workers=index"), "SSE stream must connect to /api/events?workers=index");

  // 8b. Excerpt quote rendering (even immediately after quoted message m1)
  const threadHtml = superThread.innerHTML;
  assert(threadHtml.includes('class="re is-excerpt"') && threadHtml.includes('data-goto="m1"') && threadHtml.includes("“第一段重要结论”"),
    "Excerpt reply must render .re.is-excerpt with typographic quotes and data-goto even when adjacent");

  // 8c. Ended worker with detail_pending=true expands on demand and caches result
  assert(threadHtml.includes('data-worker-name="w_done"') && threadHtml.includes('data-worker-pending="1"'),
    "Ended worker with detail_pending must render expandable spawn card");
  const mockEvRow = makeEl("ev-row-w_done");
  mockEvRow.dataset.evId = "ev1";
  mockEvRow.dataset.workerName = "w_done";
  mockEvRow.dataset.workerPending = "1";
  for (const fn of (listeners.get("#super-thread:click") || [])) {
    fn({ target: { closest: (s) => (s === ".event.expandable[data-ev-id]" ? mockEvRow : null) } });
  }
  await new Promise((r) => setTimeout(r, 40));
  assert.equal(workerDetailCalls, 1, "Expanding detail_pending worker must fetch /api/super/worker/w_done once");
  assert(superThread.innerHTML.includes("完整任务说明：核查内存缓存") && superThread.innerHTML.includes("已完成 ETag 304 校验"),
    "Loaded worker detail must populate task and last_report");
  // Re-receive SSE workers=index snapshot -> cached worker detail remains without re-fetching
  sseHandlers.get("super")?.({ data: JSON.stringify(initialSnap) });
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(workerDetailCalls, 1, "SSE workers=index update must reuse cached worker detail without re-fetching");
  assert(superThread.innerHTML.includes("完整任务说明：核查内存缓存"), "Cached worker detail must survive SSE redraw");

  // 8d. Selection excerpt quote (>300 runes clamped to 300) + draft protection across route switch & SSE + submit
  const longSelection = "测".repeat(320);
  activeSelection = {
    isCollapsed: false,
    rangeCount: 1,
    toString: () => longSelection,
    getRangeAt: () => ({
      startContainer: textNode,
      endContainer: textNode,
      getBoundingClientRect: () => ({ left: 160, top: 240, right: 320, bottom: 262, width: 160, height: 22 }),
    }),
    removeAllRanges() { this.isCollapsed = true; this.rangeCount = 0; },
  };
  for (const fn of (docListeners.get("selectionchange") || [])) fn({});
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(getEl("#sel-quote-pop").classList.contains("is-open"), true, "Text selection inside message must open #sel-quote-pop");

  for (const fn of (listeners.get("#sel-quote-btn:click") || [])) fn({ preventDefault() {}, stopPropagation() {} });
  assert.equal(getEl("#re-draft").hidden, false, "Clicking 引用选段 must show #re-draft");
  assert.equal(getEl("#re-draft").classList.contains("is-excerpt"), true, "Excerpt draft must have .is-excerpt class");
  assert.equal(Array.from(getEl(".re-t").textContent).length, 302, "Excerpt preview should be 300 runes wrapped in “...”");

  // Type draft text, navigate to #/memory and back, push SSE update -> draft & excerpt survive
  superInput.value = "这是一段跨导航保护的草稿";
  for (const fn of (listeners.get("#super-input:input") || [])) fn({ target: superInput });
  assert(ss.get("collie.superDraft")?.includes("这是一段跨导航保护的草稿"), "Draft must be saved to sessionStorage");

  ctx.location.hash = "#/memory";
  for (const fn of (winListeners.get("hashchange") || [])) fn();
  await new Promise((r) => setTimeout(r, 40));

  // 8e. Memory panel: ?meta=1&inline=active + on-demand ?file= + ETag/304 cache + save invalidation
  assert.equal(memMetaCalls, 1, "Opening #/memory must request /api/super/memory?meta=1&inline=active");
  assert(memFileCalls.some((c) => c.path === "memory/instructions.md" && c.inm === ""), "Initial active tab must fetch memory/instructions.md without If-None-Match");
  assert(getEl("#panel-body").innerHTML.includes("第一版内容"), "On-demand fetched memory text must render in panel");

  // Trigger revalidate reload -> sends If-None-Match and handles 304 seamlessly
  for (const fn of (listeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => (s === "[data-mem-reload]" ? { dataset: { memReload: "memory/instructions.md" } } : null) } });
  }
  await new Promise((r) => setTimeout(r, 30));
  assert(memFileCalls.some((c) => c.path === "memory/instructions.md" && c.inm === '"etag-v1"'), "Refreshing cached file must send If-None-Match");
  assert(getEl("#panel-body").innerHTML.includes("第一版内容"), "304 Not Modified must retain cached file text");

  // Save edited memory file -> invalidates cache and loads fresh v2 content
  const mockEditForm = {
    classList: { contains: (c) => c === "mem-edit" },
    closest: (s) => (s === "[data-path]" ? { dataset: { path: "instructions.md" } } : null),
    text: { value: "# 当前概览\n\n第二版更新内容" },
  };
  for (const fn of (listeners.get("#panel-body:submit") || [])) {
    await fn({ preventDefault() {}, target: mockEditForm });
  }
  await new Promise((r) => setTimeout(r, 40));
  assert(getEl("#panel-body").innerHTML.includes("第二版更新内容"), "Saving memory file must invalidate cache and display updated text");

  // Navigate back to #/collie and receive SSE update -> draft & excerpt still intact!
  ctx.location.hash = "#/collie";
  for (const fn of (winListeners.get("hashchange") || [])) fn();
  sseHandlers.get("super")?.({ data: JSON.stringify(initialSnap) });
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(superInput.value, "这是一段跨导航保护的草稿", "Draft text must survive route switch and SSE redraw");
  assert.equal(getEl("#re-draft").hidden, false, "Excerpt quote bar must survive route switch and SSE redraw");

  // Submit #super-composer -> sends re + quote_text (<=300 runes) and clears draft + sessionStorage
  for (const fn of (listeners.get("#super-composer:submit") || [])) {
    await fn({ preventDefault() {}, target: composerForm });
  }
  await new Promise((r) => setTimeout(r, 30));
  assert(sayPayload, "Submitting #super-composer must POST /api/super/say");
  assert.equal(sayPayload.re, "m1", "POST /api/super/say must include original message id in re");
  assert.equal(Array.from(sayPayload.quote_text || "").length, 300, "quote_text must be clamped to 300 Unicode code points");
  assert.equal(superInput.value, "", "Successful send must clear composer input");
  assert.equal(getEl("#re-draft").hidden, true, "Successful send must clear #re-draft");
  assert.equal(ss.has("collie.superDraft"), false, "Successful send must clear collie.superDraft from sessionStorage");
  let ack;
  pauseSay = new Promise((resolve) => { ack = resolve; });
  const typeDraft = (value) => {
    superInput.value = value;
    for (const fn of listeners.get("#super-input:input")) fn({ target: superInput });
  };
  typeDraft("A");
  const sending = composerForm._submit();
  await new Promise((r) => setTimeout(r, 10));
  typeDraft("B");
  ack();
  await sending;
  assert.equal(sayPayload.text, "A");
  assert.equal(JSON.parse(ss.get("collie.superDraft")).text, "B");

}

await runP2FrontendTests();

// 9. Main conversation flow must NOT render legacy .deliv-strip (superseded by top-left #notebook-pop)
async function runNoDeliverablesStripTests() {
  const els = new Map();
  const makeEl = (id = "") => {
    const classes = new Set();
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} },
      classList: {
        add(...cs) { for (const c of cs) classes.add(c); },
        remove(...cs) { for (const c of cs) classes.delete(c); },
        toggle(c, force) { const next = force === undefined ? !classes.has(c) : !!force; if (next) classes.add(c); else classes.delete(c); return next; },
        contains: (c) => classes.has(c),
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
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
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };
  const now = new Date().toISOString();
  const snap = {
    router: { alive: true, status: "idle", kind: "codex", machine: "" },
    entries: [
      { id: "d-u1", role: "user", text: "生成报告并编译", at: now },
      { id: "d-sp1", role: "event", tone: "spawn", ref: "w_win", text: "w_win 启动：编译并写报告", at: now },
      { id: "d-dn1", role: "event", tone: "done", ref: "w_win", text: "w_win 回报：已写入 C:\\Users\\26422\\proj\\report.md 与 C:\\Users\\26422\\wlc.pending.exe", at: now },
      { id: "d-c1", role: "collie", text: "已完成，详情见左上角小本本。", at: now },
    ],
    pending: [],
    workers: [
      {
        name: "w_win", kind: "codex", machine: "win", cwd: "C:\\Users\\26422\\proj", status: "gone", ended: true,
        artifacts: [{ name: "报告", uri: "report.md" }],
        last_report: "产出 C:\\Users\\26422\\proj\\report.md 和 C:\\Users\\26422\\wlc.pending.exe",
      },
    ],
  };

  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: {
      href: "https://hub.example/#/collie",
      origin: "https://hub.example",
      pathname: "/",
      search: "",
      hash: "#/collie",
      hostname: "hub.example",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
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
      const url = String(u);
      if (url.includes("/api/super")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => snap };
      }
      if (url.includes("/api/external")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ sessions: [] }) };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({
          ok: true,
          machines: [
            { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex"] },
            { id: "win", name: "Win", os: "windows", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex"] },
          ],
          agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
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
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 50));

  const html = getEl("#super-thread").innerHTML;
  assert(html.includes("已完成，详情见左上角小本本。"), "Main conversation reply must still render");
  assert(!html.includes("deliv-strip"), "Main conversation cards must NOT render legacy .deliv-strip");
}

await runNoDeliverablesStripTests();

// 10. Top-Right Floating Notebook Popover (v2) + Pin/Dock Removal
async function runNotebookTests() {
  const indexHtml = fs.readFileSync("web/index.html", "utf8");
  assert(!indexHtml.includes('id="nav-notebook"'), "web/index.html must not contain #nav-notebook");
  const dockMatch = indexHtml.match(/<nav class="side-dock"[\s\S]*?<\/nav>/);
  assert(dockMatch, "Expected .side-dock nav in web/index.html");
  const dockBtns = dockMatch[0].match(/class="dock-btn"/g) || [];
  assert.equal(dockBtns.length, 4, "Bottom .side-dock must have exactly 4 buttons");
  assert(indexHtml.includes('id="notebook-btn"') && indexHtml.includes('id="notebook-dot"') && indexHtml.includes('id="notebook-pop"'),
    "web/index.html must include top-left #notebook-btn, #notebook-dot, and #notebook-pop");

  const listeners = new Map();
  const winListeners = new Map();
  const docListeners = new Map();
  const notebookFetches = [];
  let notebookFailure = true;
  const memoryFetches = [];
  const fileFetches = [];
  const jumpedEntries = [];

  const todayDeliverables = [
    {
      path: "/home/ubuntu/out/plan.md",
      name: "plan.md",
      machine: "",
      worker: "w_hub",
      entry_id: "e42",
      source: "artifact",
      updated_at: Date.parse("2026-12-11T06:10:00Z"),
    },
    {
      path: "C:\\Users\\26422\\proj\\today.md",
      name: "today.md",
      machine: "wlc",
      worker: "w_doc",
      entry_id: "e43",
      source: "report",
      updated_at: Date.parse("2026-12-11T06:20:00Z"),
    },
  ];
  const olderDeliverables = [
    {
      path: "/home/ubuntu/out/old-hub.md",
      name: "old-hub.md",
      machine: "",
      worker: "w_hub",
      entry_id: "e20",
      source: "chat",
      updated_at: Date.parse("2026-12-10T09:00:00Z"),
    },
    {
      path: "C:\\Users\\26422\\proj\\summary.md",
      name: "summary.md",
      machine: "wlc",
      worker: "w_doc",
      entry_id: "e21",
      source: "report",
      updated_at: Date.parse("2026-12-10T08:00:00Z"),
    },
    {
      path: "C:\\Users\\26422\\proj\\deck.docx",
      name: "deck.docx",
      machine: "wlc",
      worker: "w_doc",
      entry_id: "e22",
      source: "artifact",
      updated_at: Date.parse("2026-12-09T08:00:00Z"),
    },
  ];

  let nbState = {
    date: "2026-12-11",
    active: { tasks: [], workers: [], pending: [] },
    today_deliverables: [],
    older_deliverables: [],
  };

  const snap = {
    router: { status: "idle", alive: true, kind: "codex", model: "gpt-5.4" },
    workers: [],
    entries: [
      { id: "e41", role: "user", at: "2026-12-11T06:00:00Z", text: "帮我整理发布验收结论" },
      { id: "e42", role: "collie", at: "2026-12-11T06:05:00Z", text: "发布前必须验证双端视口零横向溢出，桌面 1440x900 与手机 375x812 均通过。" },
      { id: "e43", role: "collie", at: "2026-12-11T06:15:00Z", text: "# 交付汇总\n这是第二条**重点结论**，包含 `summary.md` 的验证结果。" },
    ],
    pending: [],
    delivery: {},
  };

  const makeEl = (id = "") => {
    const classes = new Set();
    const attrs = new Map();
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} },
      className: "",
      classList: {
        add(...xs) { xs.forEach((x) => classes.add(x)); el.className = [...classes].join(" "); },
        remove(...xs) { xs.forEach((x) => classes.delete(x)); el.className = [...classes].join(" "); },
        toggle(x, f) { const on = f === undefined ? !classes.has(x) : Boolean(f); if (on) classes.add(x); else classes.delete(x); el.className = [...classes].join(" "); return on; },
        contains(x) { return classes.has(x); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 800, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!listeners.has(k)) listeners.set(k, []);
        listeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? null; },
      removeAttribute(k) { attrs.delete(k); },
      focus() {}, select() {},
      click() {
        if (this.href) fileFetches.push(this.href);
      },
      scrollTo() {},
      scrollIntoView() { if (this.dataset?.eid) jumpedEntries.push(this.dataset.eid); },
      getBoundingClientRect() { return { left: 0, top: 0, right: 1320, bottom: 48, width: 84, height: 30 }; },
      querySelector: (s) => {
        const m = /^\[data-eid="([^"]+)"\]$/.exec(s);
        if (m) {
          const target = makeEl(`entry:${m[1]}`);
          target.dataset.eid = m[1];
          return target;
        }
        return getEl(s);
      },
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
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://hub.example/#/collie",
      origin: "https://hub.example",
      pathname: "/",
      search: "",
      hash: "#/collie",
      hostname: "hub.example",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { state: null, replaceState(s, _t, h) { this.state = s; if (h) ctx.location.hash = h; } },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) {
      if (!winListeners.has(ev)) winListeners.set(ev, []);
      winListeners.get(ev).push(fn);
    },
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u) => {
      const url = String(u);
      if (url.includes("/api/session")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
      }
      if (url.includes("/api/super/notebook")) {
        notebookFetches.push(url);
        if (notebookFailure) return { ok: false, status: 500, headers: { get: () => "" }, json: async () => ({ error: "离线" }) };
        const parsed = new URL(url, "https://hub.example");
        const hasM = parsed.searchParams.has("machine");
        const mParam = parsed.searchParams.get("machine");
        const qParam = (parsed.searchParams.get("q") || "").toLowerCase();
        const machineFiltered = (nbState.older_deliverables || []).filter((d) => {
          if (!hasM) return true;
          const want = mParam === "hub" ? "" : (mParam || "");
          return (d.machine || "") === want;
        });
        const queryFiltered = machineFiltered.filter((d) => !qParam || `${d.name} ${d.path}`.toLowerCase().includes(qParam));
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            date: nbState.date,
            active: nbState.active,
            today_deliverables: nbState.today_deliverables,
            older_deliverables: queryFiltered,
            older_total: machineFiltered.length,
          }),
        };
      }
      if (url.includes("/api/super/memory?file=")) {
        memoryFetches.push(url);
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({ file: { path: "memory/tasks/release.md", text: "# 发布任务\n- [x] 验证前端\n- [~] 真机验收" } }),
        };
      }
      if (url.includes("/api/file?")) {
        fileFetches.push(url);
        return {
          ok: true, status: 200,
          headers: { get: (k) => k === "X-File-Kind" ? "markdown" : k === "X-File-Size" ? "16" : "" },
          json: async () => ({ kind: "markdown", size: 6, path: "plan.md" }),
          blob: async () => new Blob(["# plan"]),
        };
      }
      if (url.includes("/api/super")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => snap };
      }
      if (url.includes("/api/external")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ sessions: [] }) };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({
          ok: true,
          machines: [
            { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex"] },
            { id: "wlc", name: "Win", os: "windows", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex"] },
          ],
          agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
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
  vm.runInContext(withFixture(appJS, "nbCanPreview, openDeliverable"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 60));

  const emitHash = async (nextHash) => {
    ctx.location.hash = nextHash;
    for (const fn of (winListeners.get("hashchange") || [])) fn();
    await new Promise((r) => setTimeout(r, 40));
  };
  const fireClick = async (elId, matchSel, node) => {
    for (const fn of (listeners.get(`${elId}:click`) || [])) {
      await fn({
        preventDefault() {},
        stopPropagation() {},
        target: { closest: (s) => (s === matchSel ? node : null) },
      });
    }
    await new Promise((r) => setTimeout(r, 30));
  };
  const fireKey = async (key) => {
    for (const fn of (docListeners.get("keydown") || [])) {
      fn({ key, preventDefault() {} });
    }
    await new Promise((r) => setTimeout(r, 20));
  };

  // 10a. Message bubbles on #/collie must NOT have pin buttons; dot is hidden when empty
  const superHtml = getEl("#super-thread").innerHTML;
  assert(!superHtml.includes("pin-btn") && !superHtml.includes("data-pin-entry"),
    "Main chat bubbles must no longer render pin buttons");
  assert.equal(getEl("#notebook-dot").hidden, true, "Dot should be hidden when there are no active items");

  // 10b. Open popover when empty -> shows empty states and closes open #cmdk search dialog
  getEl("#cmdk").open = true;
  notebookFetches.length = 0;
  const nbBtn = getEl("#notebook-btn"), nbPop = getEl("#notebook-pop");
  nbBtn.getBoundingClientRect = () => ({ left: 320, right: 404, bottom: 112 });
  nbPop.offsetWidth = 340;
  await fireClick("#notebook-btn", "#notebook-btn", getEl("#notebook-btn"));
  assert.equal(getEl("#notebook-pop").hidden, false, "Clicking #notebook-btn should open #notebook-pop");
  assert.equal(nbPop.style.left, "320px", "Anchor to the left edge of the button in the conversation pane");
  assert.equal(nbPop.style.top, "120px", "Open below the notebook button");
  const reposition = winListeners.get("resize").find((fn) => fn.name === "positionNotebookPop");
  for (const [width, height, left, bottom, popWidth, expectedLeft] of [
    [375, 812, 16, 104, 343, 16],
    [375, 250, 0, 104, 343, 10],
    [1024, 272, 920, 120, 340, 674],
    [1440, 900, 320, 112, 340, 320],
  ]) {
    ctx.innerWidth = width;
    ctx.innerHeight = height;
    nbBtn.getBoundingClientRect = () => ({ left, right: left + 84, bottom });
    nbPop.offsetWidth = popWidth;
    reposition();
    assert.equal(nbPop.style.left, `${expectedLeft}px`, "Notebook must stay within both viewport edges");
    assert.equal(nbPop.style.top, `${bottom + 8}px`);
    assert.equal(nbPop.style.maxHeight, `${height - bottom - 8 - 14}px`, "Short viewports must scroll inside the notebook");
  }
  assert.equal(getEl("#cmdk").open, false, "Opening notebook should close #cmdk search dialog");
  assert(notebookFetches.some((u) => u === "/api/super/notebook"), "Opening notebook should fetch GET /api/super/notebook");
  const failure = getEl("#notebook-pop").innerHTML;
  assert(failure.includes("data-nb-retry") && !failure.includes("加载中…"));
  notebookFailure = false;
  await fireClick("#notebook-pop", "[data-nb-retry]", {});
  // The retry click bubbles after the old button has been detached.
  for (const fn of docListeners.get("click") || []) {
    await fn({ target: { closest: () => null }, composedPath: () => [getEl("#notebook-pop")] });
  }
  assert.equal(getEl("#notebook-pop").hidden, false, "Retry must leave the popover open");
  const emptyHtml = getEl("#notebook-pop").innerHTML;
  assert(emptyHtml.includes("小本本") && emptyHtml.includes("2026-12-11"), "Header should show 小本本 and date");
  assert(emptyHtml.includes("暂无进行中事项"), "Empty active section should show 暂无进行中事项");
  assert(emptyHtml.includes("今日暂无生成文件"), "Empty today section should show 今日暂无生成文件");
  assert(!emptyHtml.includes("nb-older-details"), "Older details should not render when older_total === 0");

  // Esc closes popover
  await fireKey("Escape");
  assert.equal(getEl("#notebook-pop").hidden, true, "Pressing Escape should close #notebook-pop");

  // 10c. Soft neutral dot when only normal active task/worker exists
  nbState = {
    date: "2026-12-11",
    active: {
      tasks: [{
        path: "memory/tasks/release.md",
        title: "双端验收",
        summary: "桌面与手机验收",
        done: 2,
        total: 4,
        steps: [
          { status: "done", text: "移除旧收藏" },
          { status: "done", text: "实现左上角浮卡" },
          { status: "active", text: "运行单测" },
          { status: "todo", text: "真 Chrome 验收" },
          { status: "todo", text: "第五条不展示" },
        ],
        updated_at: Date.parse("2026-12-11T08:00:00Z"),
      }],
      workers: [{
        name: "w_ui",
        kind: "codex",
        machine: "wlc",
        status: "working",
        task: "重构小本本浮卡",
        last_error: "",
        updated_at: Date.parse("2026-12-11T08:05:00Z"),
      }],
      pending: [],
    },
    today_deliverables: todayDeliverables,
    older_deliverables: olderDeliverables,
  };
  await fireClick("#notebook-btn", "#notebook-btn", getEl("#notebook-btn"));
  assert.equal(getEl("#notebook-dot").hidden, false, "Dot should show for normal active tasks/workers");
  assert(getEl("#notebook-dot").className.includes("is-active") && !getEl("#notebook-dot").className.includes("is-attn"),
    "Normal active work should show soft neutral is-active dot");

  // 10d. Accent dot when pending or blocked/error/failed worker exists
  await fireClick("#notebook-pop", "#nb-close", getEl("#nb-close"));
  assert.equal(getEl("#notebook-pop").hidden, true, "Clicking #nb-close should close #notebook-pop");

  nbState.active.pending = [
    { entry_id: "e42", kind: "opt", title: "是否立即发布到 Hub", updated_at: Date.parse("2026-12-11T08:10:00Z") },
    { entry_id: "e43", kind: "check", title: "确认 375px 零横向溢出", updated_at: Date.parse("2026-12-11T08:09:00Z") },
    { entry_id: "req-1", kind: "approval", title: "审批重启命令", updated_at: Date.parse("2026-12-11T08:08:00Z") },
  ];
  nbState.active.workers.push({
    name: "w_blk",
    kind: "claude",
    machine: "",
    status: "blocked",
    task: "等待权限确认",
    last_error: "需要用户授权",
    updated_at: Date.parse("2026-12-11T08:06:00Z"),
  });
  await fireClick("#notebook-btn", "#notebook-btn", getEl("#notebook-btn"));
  assert.equal(getEl("#notebook-dot").hidden, false);
  assert(getEl("#notebook-dot").className.includes("is-attn"), "Pending/blocked items should light up is-attn dot");

  const popHtml = getEl("#notebook-pop").innerHTML;
  assert(popHtml.includes("待拍板") && popHtml.includes("是否立即发布到 Hub"), "Pending opt card should render");
  assert(popHtml.includes("待确认") && popHtml.includes("确认 375px 零横向溢出"), "Pending check card should render");
  assert(popHtml.includes("待审批") && popHtml.includes("审批重启命令"), "Pending approval card should render");
  assert(popHtml.includes("w_blk") && popHtml.includes("卡住") && popHtml.includes("需要用户授权"),
    "Blocked worker should render status badge and error detail");
  assert(popHtml.includes("双端验收") && popHtml.includes("2/4") && popHtml.includes("✓") && popHtml.includes("●") && popHtml.includes("○"),
    "Open task should render title, progress 2/4, and step icons");
  assert(!popHtml.includes("第五条不展示"), "Task should only render first 4 steps");
  assert(popHtml.includes("plan.md") && popHtml.includes("today.md") && popHtml.includes(">产物<") && popHtml.includes(">汇报<"),
    "Today deliverables should render filename and Chinese source tags");
  assert(popHtml.includes('<details class="nb-older" id="nb-older-details">') && popHtml.includes("查看更早 (3)"),
    "Older deliverables <details> should be collapsed by default with count 3");

  // 10e. Clicking pending opt closes popover and jumps/flashes e42 in main chat
  await fireClick("#notebook-pop", "[data-nb-jump]", { dataset: { nbJump: "e42", nbPendingKind: "opt" } });
  assert.equal(getEl("#notebook-pop").hidden, true, "Clicking pending item should close popover");
  assert(getEl('#v-collie .msg[data-id="e42"]').classList.contains("flash"), "Clicking pending opt should jump to and highlight entry e42");

  // 10f. Clicking task opens memory file preview via /api/super/memory?file=
  await fireClick("#notebook-btn", "#notebook-btn", getEl("#notebook-btn"));
  memoryFetches.length = 0;
  await fireClick("#notebook-pop", "[data-nb-task-path]", {
    dataset: { nbTaskPath: "memory/tasks/release.md", nbTaskTitle: "双端验收" },
  });
  assert.equal(getEl("#notebook-pop").hidden, true, "Clicking task should close popover");
  assert(memoryFetches.some((u) => u.includes("memory%2Ftasks%2Frelease.md")), "Clicking task should fetch memory file");
  assert(getEl("#fv-body").innerHTML.includes("发布任务"), "Task memory preview should render into #fv-body");

  // 10g. Older fold: machine filter pills & debounced search
  await fireClick("#notebook-btn", "#notebook-btn", getEl("#notebook-btn"));
  notebookFetches.length = 0;
  await fireClick("#notebook-pop", "[data-nb-machine-filter]", { dataset: { nbMachineFilter: "" } });
  assert(notebookFetches.some((u) => u.includes("machine=hub")), "Hub pill should fetch ?machine=hub");
  assert(getEl("#notebook-pop").innerHTML.includes("old-hub.md") && !getEl("#notebook-pop").innerHTML.includes("summary.md"),
    "Hub filter should show Hub older file only");

  notebookFetches.length = 0;
  await fireClick("#notebook-pop", "[data-nb-machine-filter]", { dataset: { nbMachineFilter: "wlc" } });
  assert(notebookFetches.some((u) => u.includes("machine=wlc")), "Win pill should fetch ?machine=wlc");
  assert(getEl("#notebook-pop").innerHTML.includes("summary.md") && getEl("#notebook-pop").innerHTML.includes("deck.docx"),
    "Win filter should show Win older files");

  await fireClick("#notebook-pop", "[data-nb-machine-filter]", { dataset: { nbMachineFilter: "__all" } });
  notebookFetches.length = 0;
  for (const fn of (listeners.get("#notebook-pop:input") || [])) {
    fn({ target: { id: "nb-search", value: "summary", matches: (s) => s === "#nb-search", closest: () => null } });
  }
  await new Promise((r) => setTimeout(r, 40));
  assert(notebookFetches.some((u) => u.includes("q=summary")), "Search input should fetch ?q=summary");
  assert(getEl("#notebook-pop").innerHTML.includes("summary.md") && getEl("#notebook-pop").innerHTML.includes("查看更早 (3)"),
    "Search should filter older list while keeping older_total");

  // 10h. Preview & cross-machine download from notebook
  fileFetches.length = 0;
  await fireClick("#notebook-pop", "[data-nb-preview]", { dataset: { nbPreview: "/home/ubuntu/out/plan.md", nbMachine: "" } });
  assert(fileFetches.some((u) => u.includes("plan.md") && !u.includes("machine=wlc")),
    "Hub file preview should call openFile against Hub");

  await fireClick("#notebook-btn", "#notebook-btn", getEl("#notebook-btn"));
  fileFetches.length = 0;
  await fireClick("#notebook-pop", "[data-nb-dl]", {
    dataset: { nbDl: "C:\\Users\\26422\\proj\\deck.docx", nbMachine: "wlc" },
    classList: { add() {}, remove() {} },
  });
  assert(fileFetches.some((u) => u.includes("deck.docx") && u.includes("machine=wlc") && u.includes("download=1")),
    "Remote file download should pass machine=wlc and download=1");

  await fireClick("#notebook-pop", "[data-nb-preview]", { dataset: { nbPreview: "C:\\Users\\26422\\proj\\summary.md", nbMachine: "wlc" } });
  const previewHash = new URL(ctx.location.hash.replace(/^#/, ""), "https://hub.example");
  assert.equal(previewHash.pathname, "/file");
  assert.equal(previewHash.searchParams.get("path"), "C:\\Users\\26422\\proj\\summary.md");
  assert.equal(previewHash.searchParams.get("machine"), "wlc");

  // 10h-2. Installer deliverables are download-only (never previewed)
  for (const ext of ["apk", "APK", "exe", "msi", "dmg", "ipa", "deb", "rpm"]) {
    const p = `C:\\Users\\26422\\Downloads\\collie.${ext}`;
    assert.equal(ctx.fixture.nbCanPreview(p), false, `Installer .${ext} must not be previewable`);
    fileFetches.length = 0;
    ctx.location.hash = "#/collie";
    ctx.fixture.openDeliverable(p, "wlc", null, false);
    await new Promise((r) => setTimeout(r, 20));
    assert.equal(ctx.location.hash, "#/collie", `openDeliverable must not open preview for .${ext}`);
    assert(fileFetches.some((u) => u.includes(`collie.${ext}`) && u.includes("machine=wlc") && u.includes("download=1")),
      `openDeliverable must download .${ext} directly`);
  }
  const apkPath = "C:\\Users\\26422\\Downloads\\collie-android.apk";
  nbState.today_deliverables = [
    ...todayDeliverables,
    { path: apkPath, name: "collie-android.apk", machine: "wlc", worker: "w_android", entry_id: "e44", source: "chat", updated_at: Date.parse("2026-12-11T06:30:00Z") },
  ];
  await fireClick("#notebook-btn", "#notebook-btn", getEl("#notebook-btn"));
  const apkPopHtml = getEl("#notebook-pop").innerHTML;
  assert(apkPopHtml.includes("collie-android.apk") && apkPopHtml.includes(`data-nb-dl="${apkPath}"`) && !apkPopHtml.includes(`data-nb-preview="${apkPath}"`),
    "APK deliverable row must show download action and hide preview action");
  fileFetches.length = 0;
  await fireClick("#notebook-pop", "[data-nb-dl]", {
    dataset: { nbDl: apkPath, nbMachine: "wlc" },
    classList: { add() {}, remove() {} },
  });
  assert(fileFetches.some((u) => u.includes("collie-android.apk") && u.includes("machine=wlc") && u.includes("download=1")),
    "Clicking APK download button should pass machine=wlc and download=1");

  // 10i. Legacy #/notebook route must not activate panel view
  await emitHash("#/notebook");
  assert.equal(getEl("#v-panel").hidden, true, "Legacy #/notebook must not open #v-panel");
}

await runNotebookTests();

// 11. Settings -> Role Profiles (身份卡) CRUD, engine->model/effort linkage, empty state, and 400 error display.
async function runRoleProfilesTests() {
  const listeners = new Map();
  const winListeners = new Map();
  const docListeners = new Map();
  const els = new Map();

  const makeEl = (id = "") => {
    const classes = new Set();
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
      dataset: {}, style: { setProperty() {} },
      classList: {
        add(...xs) { xs.forEach((x) => classes.add(x)); },
        remove(...xs) { xs.forEach((x) => classes.delete(x)); },
        toggle(x, f) { if (f === undefined) { if (classes.has(x)) classes.delete(x); else classes.add(x); } else if (f) classes.add(x); else classes.delete(x); },
        contains(x) { return classes.has(x); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!listeners.has(k)) listeners.set(k, []);
        listeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, hasAttribute() { return false; },
      focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      contains: () => false,
      showModal() { this.open = true; },
      close() { this.open = false; },
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };

  // Helper to sync #role-profile-form fields from rendered HTML so bindRoleProfileForm & submit read real rendered state
  const syncRoleFormFromHTML = (html) => {
    if (!html.includes('id="role-profile-form"')) return;
    const form = getEl("#role-profile-form");
    form.id = "role-profile-form";
    form._roleBound = false;
    const clearEv = (key) => {
      for (const ev of ["change", "input", "click"]) listeners.delete(`${key}:${ev}`);
    };
    const mkField = (name, val = "", dataVal) => {
      const k = `#role-profile-form:${name}`;
      clearEv(k);
      const f = makeEl(k);
      f.name = name;
      f.value = val;
      if (dataVal !== undefined) f.dataset.value = dataVal;
      return f;
    };
    const attrVal = (re) => {
      const m = re.exec(html);
      return m ? m[1] : "";
    };
    const selVal = (name) => {
      const m = new RegExp(`<select[^>]*name="${name}"[^>]*>([\\s\\S]*?)</select>`).exec(html);
      if (!m) return "";
      const opt = /<option[^>]*value="([^"]*)"[^>]*selected/.exec(m[1]);
      return opt ? opt[1] : "";
    };
    const dataVal = (name) => {
      const m = new RegExp(`<select[^>]*name="${name}"[^>]*data-value="([^"]*)"`).exec(html);
      return m ? m[1] : undefined;
    };
    form.role_name = mkField("role_name", attrVal(/name="role_name"\s+value="([^"]*)"/));
    form.role_note = mkField("role_note", attrVal(/name="role_note"\s+value="([^"]*)"/));
    form.role_machine = mkField("role_machine", selVal("role_machine"));
    form.role_kind = mkField("role_kind", selVal("role_kind") || "codex");
    form.role_model = mkField("role_model", selVal("role_model"), dataVal("role_model"));
    form.role_effort = mkField("role_effort", selVal("role_effort"), dataVal("role_effort"));
    const errEl = getEl("#role-form-err");
    errEl.hidden = !html.includes('id="role-form-err" role="alert">') || html.includes('id="role-form-err" role="alert" hidden>');
    errEl.textContent = "";
    const saveBtn = getEl("#role-save-btn");
    saveBtn.disabled = false;
    saveBtn.textContent = "保存";
    form.querySelector = (s) => {
      if (s === '[name="role_name"]') return form.role_name;
      if (s === '[name="role_note"]') return form.role_note;
      if (s === '[name="role_machine"]') return form.role_machine;
      if (s === '[name="role_kind"]') return form.role_kind;
      if (s === '[name="role_model"]') return form.role_model;
      if (s === '[name="role_effort"]') return form.role_effort;
      if (s === "#role-form-err") return errEl;
      if (s === "#role-save-btn") return saveBtn;
      return getEl(s);
    };
  };

  // Watch #role-profiles-sec.innerHTML updates
  const roleSec = getEl("#role-profiles-sec");
  let roleSecHtml = "";
  Object.defineProperty(roleSec, "innerHTML", {
    get() { return roleSecHtml; },
    set(v) { roleSecHtml = String(v || ""); syncRoleFormFromHTML(roleSecHtml); },
  });
  const panelBody = getEl("#panel-body");
  let panelBodyHtml = "";
  Object.defineProperty(panelBody, "innerHTML", {
    get() { return panelBodyHtml; },
    set(v) {
      panelBodyHtml = String(v || "");
      const m = /<section[^>]*id="role-profiles-sec"[^>]*>([\s\S]*?)<\/section>/.exec(panelBodyHtml);
      if (m) roleSecHtml = m[1];
    },
  });

  // Also provide minimal #settings-form so bindSettings() doesn't crash
  const sf = getEl("#settings-form");
  sf.router_kind = makeEl("sf_rk"); sf.router_kind.value = "codex";
  sf.router_model = makeEl("sf_rm"); sf.router_effort = makeEl("sf_re");
  sf.worker_kind = makeEl("sf_wk"); sf.worker_kind.value = "codex";
  sf.worker_model = makeEl("sf_wm"); sf.worker_effort = makeEl("sf_we");
  sf.router_machine = makeEl("sf_rmac"); sf.worker_machine = makeEl("sf_wmac");

  let serverRoles = [
    { name: "前端", note: "负责 UI 与样式", machine: "wlc", kind: "codex", model: "gpt-5.4", effort: "high" },
    { name: "独立验收", note: "只读核验", machine: "hub", kind: "agy", model: "gemini-2.5-pro", effort: "medium" },
  ];
  let nextSaveError = "";
  const savedPayloads = [];
  const modelFetches = [];
  const projectWrites = [];

  const modelCatalogs = {
    codex: {
      default: "gpt-5.4",
      default_effort: "medium",
      models: [
        { id: "gpt-5.4", label: "GPT-5.4", efforts: ["low", "medium", "high", "xhigh"] },
        { id: "gpt-5.3-codex", label: "GPT-5.3 Codex", efforts: ["low", "medium", "high"] },
      ],
    },
    agy: {
      default: "gemini-2.5-pro",
      default_effort: "high",
      models: [
        { id: "gemini-2.5-pro-low", label: "Gemini 2.5 Pro (low)" },
        { id: "gemini-2.5-pro-medium", label: "Gemini 2.5 Pro (medium)" },
        { id: "gemini-2.5-pro-high", label: "Gemini 2.5 Pro (high)" },
        { id: "fixed", label: "Fixed", efforts: [] },
      ],
    },
  };

  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://hub.example/#/settings",
      origin: "https://hub.example",
      pathname: "/",
      search: "",
      hash: "#/settings",
      hostname: "hub.example",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { state: null, replaceState(s, _t, h) { this.state = s; if (h) ctx.location.hash = h; } },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) {
      if (!winListeners.has(ev)) winListeners.set(ev, []);
      winListeners.get(ev).push(fn);
    },
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u, opts = {}) => {
      const url = String(u);
      const method = (opts.method || "GET").toUpperCase();
      if (url.includes("/api/session")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
      }
      if (url === "/api/projects" && method === "POST") {
        projectWrites.push(JSON.parse(opts.body));
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ project: { id: "p-test" } }) };
      }
      if (url.includes("/api/super/settings")) {
        if (method === "POST") {
          const parsed = JSON.parse(opts.body || "{}");
          savedPayloads.push(parsed);
          if (nextSaveError) {
            const msg = nextSaveError;
            nextSaveError = "";
            return { ok: false, status: 400, statusText: "Bad Request", headers: { get: () => "" }, json: async () => ({ error: msg }) };
          }
          if (Array.isArray(parsed?.settings?.roles)) {
            serverRoles = parsed.settings.roles.map((r) => ({ ...r }));
          }
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              settings: { router_kind: "codex", worker_kind: "codex", worker_cwd: "~", roles: serverRoles },
              policies: [], restarted: false,
            }),
          };
        }
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            settings: {
              router_kind: "codex", router_machine: "", router_model: "gpt-5.4", router_effort: "medium",
              worker_kind: "codex", worker_machine: "wlc", worker_cwd: "~", worker_model: "gpt-5.4", worker_effort: "medium",
              reply_chars: 200, stall_minutes: 12, rotate_max_tokens: 305000, rotate_pct: 60, dream_at: "04:00",
              roles: serverRoles,
            },
            policies: [], hook_key: "abc", router_dir: "/home/ubuntu/.collie",
          }),
        };
      }
      if (url.includes("/api/models?")) {
        modelFetches.push(url);
        const q = new URL(url, "https://hub.example").searchParams;
        const kind = q.get("kind") || "codex";
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => (modelCatalogs[kind] || { models: [], efforts: [] }) };
      }
      if (url.includes("/api/super/lark")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ready: false, problem: "未登录" }) };
      }
      if (url.includes("/api/super")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [], roles: serverRoles }) };
      }
      if (url.includes("/api/external")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ sessions: [] }) };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({
          ok: true,
          machines: [
            { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex", "agy"] },
            { id: "wlc", name: "Win", os: "windows", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex", "agy"] },
          ],
          agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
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
  const roleJS = withFixture(appJS, "settingsHTML, modelsFor, engineOptions, workerExtId, historyExternal, get ext() { return ext; }");
  vm.runInContext(roleJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 80));

  const firePanelClick = async (btnAttrs = {}, dataset = {}) => {
    const btn = {
      dataset,
      hasAttribute: (a) => Boolean(btnAttrs[a]),
      closest: () => null,
    };
    for (const fn of (listeners.get("#panel-body:click") || [])) {
      await fn({
        preventDefault() {},
        stopPropagation() {},
        target: { closest: (s) => (s === "button" ? btn : null) },
      });
    }
    await new Promise((r) => setTimeout(r, 40));
  };
  const firePanelSubmit = async (formEl) => {
    for (const fn of (listeners.get("#panel-body:submit") || [])) {
      await fn({ preventDefault() {}, target: formEl });
    }
    await new Promise((r) => setTimeout(r, 40));
  };

  // 11a. Existing role profiles render inside settings page & obsolete watchdog card is removed
  const settingsBodyHtml = getEl("#panel-body").innerHTML;
  const launcher = fs.readFileSync("web/index.html", "utf8");
  // Match the actual Go mux registrations. A forwarding switch alone is not a route.
  const routes = new Set(["server", "hub"].flatMap((name) =>
    [...fs.readFileSync("internal/collie/" + name + ".go", "utf8")
      .matchAll(/(?:mux\.Handle(?:Func)?|api)\("((?:GET|POST) \/api\/[^"]+)"/g)].map(m => m[1])));
  for (const route of ["POST /api/projects", "POST /api/projects/{id}/update", "GET /api/dirs",
    "POST /api/dirs", "POST /api/codex/send", "GET /api/external/{id}/chat", "POST /api/external/{id}/send"]) {
    assert(routes.has(route), "unregistered " + route);
  }
  assert(!routes.has("POST /api/agents"));
  assert.doesNotMatch(appJS, /\/api\/agents\b|\/takeover\b|data-proj-new|data-launch-on/);
  assert.doesNotMatch(launcher, /launch-proj-start|btn-new-session|new-sess|data-open-launch="session"/);
  const submitProject = listeners.get("#launch-form:submit");
  assert.equal(submitProject?.length, 1);
  getEl("#launch").open = true;
  getEl("input[name=kind]:checked").value = "codex";
  getEl("#l-cwd").value = "~/repo";
  await submitProject[0]({ submitter: { value: "go" }, preventDefault() {} });
  assert.equal(projectWrites.length, 1);
  assert.equal(projectWrites[0].cwd, "~/repo");
  assert.equal(getEl("#launch").open, false);
  assert.equal(getEl("#launch-error").textContent, "");
  for (const [kind, driver, prefix] of [["codex", "app-server", "cx-"], ["agy", "acp", "ag-cli-"]]) {
    const session = { kind, driver, machine: "wlc", session: "test-session" };
    const id = ctx.fixture.workerExtId(session);
    assert.equal(id, prefix + "test-session@wlc");
    ctx.fixture.ext.push({ ...session, id, can_send: true });
    assert.equal(ctx.fixture.historyExternal(session).id, id);
    assert(!ctx.fixture.historyExternal({ ...session, machine: "other" }));
    ctx.fixture.ext.pop();
  }
  assert.deepEqual([...launcher.matchAll(/name="kind" value="([^"]+)"/g)].map(m => m[1]), ["codex", "antigravity"]);
  assert.match(launcher, /name="kind" value="codex" checked/);
  const optionValues = (html) => [...html.matchAll(/<option value="([^"]*)"/g)].map(m => m[1]);
  for (const who of ["router", "worker"]) {
    const opts = settingsBodyHtml.split('name="' + who + '_kind"')[1].split("</select>")[0];
    assert.deepEqual(optionValues(opts), ["codex", "antigravity"]);
  }
  assert(!settingsBodyHtml.includes("执行策略与看门狗"), "Settings should not render obsolete 执行策略与看门狗 card");
  assert(!settingsBodyHtml.includes('name="reply_chars"') && !settingsBodyHtml.includes('name="stall_minutes"') && !settingsBodyHtml.includes('name="bypass"') && !settingsBodyHtml.includes('name="paused"'),
    "Settings should not render reply_chars/stall_minutes/bypass/paused controls");
  assert(settingsBodyHtml.includes("Collie 协调大脑") && settingsBodyHtml.includes("默认派活偏好") && settingsBodyHtml.includes("记忆轮转与夜间整理") && settingsBodyHtml.includes("外部消息通知"),
    "Settings should preserve core sections after removing watchdog card");

  // Submitting #settings-form should not require or send watchdog/execution fields
  savedPayloads.length = 0;
  const settingsForm = {
    id: "settings-form",
    classList: { contains: () => false },
    router_machine: { value: "" },
    router_kind: { value: "codex" },
    router_args: { value: "" },
    router_model: { value: "gpt-5.4" },
    router_effort: { value: "medium" },
    worker_kind: { value: "codex" },
    worker_cwd: { value: "~" },
    worker_model: { value: "gpt-5.4" },
    worker_effort: { value: "medium" },
    worker_machine: { value: "wlc" },
    rotate_pct: { value: "60" },
    dream_at: { value: "04:00" },
    notify_webhook: { value: "" },
    notify_lark: { checked: false },
    notify_level: { value: "normal" },
  };
  await firePanelSubmit(settingsForm);
  assert.equal(savedPayloads.length, 1, "Submitting #settings-form should POST /api/super/settings");
  assert.equal(savedPayloads[0].settings.rotate_max_tokens, 305000, "saving settings must preserve the custom handover ceiling");
  for (const k of ["reply_chars", "stall_minutes", "ask_permissions", "paused"]) {
    assert(!(k in savedPayloads[0].settings), `Settings submit payload must omit removed field ${k}`);
  }

  assert(roleSecHtml.includes("身份卡") && roleSecHtml.includes("新增身份卡"), "Settings should render 身份卡 header and add button");
  assert(roleSecHtml.includes("前端") && roleSecHtml.includes("Win") && roleSecHtml.includes("Codex") && roleSecHtml.includes("gpt-5.4") && roleSecHtml.includes("思考 高") && roleSecHtml.includes("负责 UI 与样式"),
    "First role card should render name, machine Win, kind, model, effort, and note");
  assert(roleSecHtml.includes("独立验收") && roleSecHtml.includes("Hub") && roleSecHtml.includes("Antigravity") && roleSecHtml.includes("gemini-2.5-pro") && roleSecHtml.includes("思考 中"),
    "Second role card should render Hub machine and Antigravity spec");

  // 11b. Open inline create editor & test engine -> model/effort linkage
  await firePanelClick({ "data-role-add": true });
  assert(roleSecHtml.includes('id="role-profile-form"') && roleSecHtml.includes("跟随项目 / 自动"),
    "Clicking 新增身份卡 should open inline editor with machine dropdown including 跟随项目 / 自动");
  const form = getEl("#role-profile-form");
  assert(modelFetches.some((u) => u.includes("kind=codex")), "Codex model catalog should be loaded for settings & role editor");
  assert(form.role_model.innerHTML.includes("继承默认") && form.role_model.innerHTML.includes("gpt-5.4"),
    "Model select should include 继承默认 and codex models");
  assert(form.role_effort.innerHTML.includes("继承默认") && form.role_effort.innerHTML.includes("xhigh"),
    "Effort select should include 继承默认 and codex effort levels");

  // Switch engine from codex -> agy and verify models + efforts refresh
  modelFetches.length = 0;
  form.role_kind.value = "agy";
  for (const fn of (listeners.get("#role-profile-form:role_kind:change") || [])) fn();
  await new Promise((r) => setTimeout(r, 40));
  assert(modelFetches.some((u) => u.includes("kind=agy")), "Switching engine to agy should fetch agy models");
  assert(form.role_model.innerHTML.includes("gemini-2.5-pro") && !form.role_model.innerHTML.includes("gpt-5.4"),
    "Model select should refresh to agy models after switching engine");
  assert(form.role_effort.innerHTML.includes("high") && !form.role_effort.innerHTML.includes("xhigh"),
    "Effort select should refresh to agy effort levels after switching engine");

  const roleOpts = roleSecHtml.split('name="role_kind"')[1].split("</select>")[0];
  assert.deepEqual(optionValues(roleOpts), ["codex", "agy"]);
  form.role_model.value = "fixed";
  form.role_model.onchange();
  assert.equal(form.role_effort.disabled, true, "Fixed models disable effort selection");
  form.role_model.value = "gemini-2.5-pro";
  form.role_model.onchange();
  assert.equal(form.role_effort.disabled, false);
  assert(form.role_effort.innerHTML.includes("high"), "Reasoning models restore their effort levels");

  // 11c. Backend 400 validation error displays directly inside inline form
  nextSaveError = 'duplicate role name "前端"';
  form.role_name.value = "前端";
  form.role_note.value = "重复测试";
  form.role_machine.value = "";
  form.role_kind.value = "agy";
  form.role_model.value = "gemini-2.5-pro";
  form.role_effort.value = "high";
  savedPayloads.length = 0;
  await firePanelSubmit(form);
  assert.equal(savedPayloads.length, 1, "Submitting form should POST /api/super/settings");
  assert.equal(getEl("#role-form-err").hidden, false, "400 error should unhide #role-form-err");
  assert.equal(getEl("#role-form-err").textContent, 'duplicate role name "前端"', "400 error should display backend error text");
  assert.equal(getEl("#role-save-btn").disabled, false, "Save button should re-enable after 400 error");

  // 11d. Successful create posts atomic {settings: {roles}} and closes editor
  form.role_name.value = "后端";
  form.role_note.value = "Go 服务与单测";
  form.role_machine.value = "";
  form.role_kind.value = "agy";
  form.role_model.value = "gemini-2.5-pro";
  form.role_effort.value = "high";
  savedPayloads.length = 0;
  await firePanelSubmit(form);
  assert.equal(savedPayloads.length, 1);
  assert.deepEqual(Object.keys(savedPayloads[0]), ["settings"]);
  assert.deepEqual(Object.keys(savedPayloads[0].settings), ["roles"]);
  assert.equal(savedPayloads[0].settings.roles.length, 3);
  assert.deepEqual(savedPayloads[0].settings.roles[2], {
    name: "后端", note: "Go 服务与单测", machine: "", kind: "agy", model: "gemini-2.5-pro", effort: "high",
  });
  assert(!roleSecHtml.includes('id="role-profile-form"'), "Editor should close after save");
  assert(roleSecHtml.includes("后端") && roleSecHtml.includes("跟随项目") && roleSecHtml.includes("Go 服务与单测"),
    "Newly created role card should render with 跟随项目");

  // 11e. Edit existing role card and save
  await firePanelClick({ "data-role-edit": true }, { roleEdit: "0" });
  const editForm = getEl("#role-profile-form");
  assert.equal(editForm.role_name.value, "前端");
  editForm.role_note.value = "前端交互与响应式样式";
  editForm.role_effort.value = "xhigh";
  savedPayloads.length = 0;
  await firePanelSubmit(editForm);
  assert.equal(savedPayloads.length, 1);
  assert.equal(savedPayloads[0].settings.roles[0].note, "前端交互与响应式样式");
  assert.equal(savedPayloads[0].settings.roles[0].effort, "xhigh");
  assert(roleSecHtml.includes("前端交互与响应式样式") && roleSecHtml.includes("思考 很高"),
    "Edited role card should reflect updated note and effort");

  // 11f. Delete all role cards -> posts updated roles and renders empty state
  savedPayloads.length = 0;
  await firePanelClick({ "data-role-del": true }, { roleDel: "2" });
  assert.equal(savedPayloads[0].settings.roles.length, 2);
  await firePanelClick({ "data-role-del": true }, { roleDel: "1" });
  await firePanelClick({ "data-role-del": true }, { roleDel: "0" });
  assert.equal(savedPayloads[2].settings.roles.length, 0);
  assert(roleSecHtml.includes("暂无身份卡，新增后可按用途固定引擎、模型与思考强度"),
    "Empty state message should render when all role profiles are deleted");

  // Old or unknown engine IDs stay visible without becoming selectable or triggering model probes.
  const { settingsHTML, modelsFor, engineOptions } = ctx.fixture;
  assert.match(engineOptions("agy"), /value="antigravity"[^>]*selected/);
  for (const kind of ["pi", "claude", "constructor", 'old"><driver>']) {
    const html = settingsHTML({ settings: { router_kind: kind, worker_kind: "codex", roles: [{ name: "旧身份", kind }] } });
    const label = kind.startsWith("old") ? "old&quot;&gt;&lt;driver&gt;" : kind;
    assert(html.includes('disabled selected>' + label + '（不可用）'));
    assert(html.includes('class="role-spec">' + label + '</span>'));
    assert(!html.includes("<driver>"));
    const before = modelFetches.length;
    await modelsFor(kind, "");
    assert.equal(modelFetches.length, before);
  }
}

await runRoleProfilesTests();

// 12. Main chat composer `@` role mention autocomplete tests
async function runRoleMentionAutocompleteTests() {
  const listeners = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const els = new Map();
  let sseSuperHandler = null;
  let sayPostCount = 0;

  const makeEl = (id = "") => {
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
      selectionStart: 0, selectionEnd: 0,
      dataset: {}, style: { setProperty() {} },
      classList: {
        _set: new Set(),
        add(...cs) { cs.forEach((c) => this._set.add(c)); },
        remove(...cs) { cs.forEach((c) => this._set.delete(c)); },
        toggle(c, f) { if (f === undefined) { if (this._set.has(c)) this._set.delete(c); else this._set.add(c); } else if (f) this._set.add(c); else this._set.delete(c); },
        contains(c) { return this._set.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 40, clientHeight: 600, offsetWidth: 420,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!listeners.has(k)) listeners.set(k, []);
        listeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {},
      setSelectionRange(s, e) { this.selectionStart = s; this.selectionEnd = e; },
      scrollTo() {}, scrollIntoView() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 420, height: 32 }; },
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
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };

  const initialRoles = [
    { name: "前端视觉", note: "前端视觉设计与切图", machine: "wlc", kind: "agy", model: "gemini-2.5-pro", effort: "medium" },
    { name: "前端", note: "负责 UI 与交互实现", machine: "wlc", kind: "codex", model: "gpt-5.4", effort: "high" },
    { name: "后端", note: "Go 服务与单测", machine: "hub", kind: "codex", model: "gpt-5.4", effort: "high" },
  ];

  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://hub.example/#/collie",
      origin: "https://hub.example",
      pathname: "/",
      search: "",
      hash: "#/collie",
      hostname: "hub.example",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { state: null, replaceState(s, _t, h) { this.state = s; if (h) ctx.location.hash = h; } },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener(ev, fn) { if (ev === "super") sseSuperHandler = fn; }
      close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) {
      if (!winListeners.has(ev)) winListeners.set(ev, []);
      winListeners.get(ev).push(fn);
    },
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u, opts = {}) => {
      const url = String(u);
      const method = (opts.method || "GET").toUpperCase();
      if (url.includes("/api/session")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
      }
      if (url.includes("/api/super/say") && method === "POST") {
        sayPostCount++;
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ entry: "e-say-1" }) };
      }
      if (url.includes("/api/super")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [], roles: initialRoles }),
        };
      }
      if (url.includes("/api/external")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ sessions: [] }) };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({
          ok: true,
          machines: [
            { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex", "agy"] },
            { id: "wlc", name: "Win", os: "windows", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex", "agy"] },
          ],
          agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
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
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 80));

  const input = getEl("#super-input");
  const pop = getEl("#role-mention-pop");
  const fireInput = (val, pos = val.length) => {
    input.value = val;
    input.selectionStart = pos;
    input.selectionEnd = pos;
    for (const fn of (listeners.get("#super-input:input") || [])) fn({ target: input });
  };
  const fireKeydown = (key, extra = {}) => {
    let stopped = false;
    const ev = {
      key,
      shiftKey: false,
      metaKey: false,
      ctrlKey: false,
      isComposing: false,
      keyCode: 0,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopImmediatePropagation() { stopped = true; },
      ...extra,
    };
    for (const fn of (listeners.get("#super-input:keydown") || [])) {
      fn(ev);
      if (stopped) break;
    }
    return { ev, stopped };
  };

  // 12a. Typing `让@前` pops up filtered role mention list (Chinese prefix allowed)
  fireInput("让@前");
  assert.equal(pop.hidden, false, "Typing 让@前 should open #role-mention-pop");
  assert(pop.innerHTML.includes("@前端视觉") && pop.innerHTML.includes("Antigravity · Win") && pop.innerHTML.includes("前端视觉设计与切图"),
    "First match should display @前端视觉, Antigravity · Win, and note");
  assert(pop.innerHTML.includes("@前端") && pop.innerHTML.includes("Codex · Win"),
    "Second match should display @前端 and Codex · Win");
  assert(!pop.innerHTML.includes("@后端"), "Unmatched role @后端 should be filtered out");

  // 12b. ArrowDown + Enter selects `@前端` -> replaces with `让@前端 `, closes menu, does NOT send message
  const downRes = fireKeydown("ArrowDown");
  assert.equal(downRes.ev.defaultPrevented, true, "ArrowDown should preventDefault");
  assert(pop.innerHTML.includes('class="rm-item is-active" role="option" aria-selected="true" data-role-idx="1"'),
    "ArrowDown should highlight index 1 (@前端)");
  const enterRes = fireKeydown("Enter");
  assert.equal(enterRes.ev.defaultPrevented, true, "Enter on open mention menu must preventDefault");
  assert.equal(enterRes.stopped, true, "Enter on open mention menu must stopImmediatePropagation");
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(input.value, "让@前端 ", "Enter should replace @前 with @前端 and trailing space");
  assert.equal(input.selectionStart, "让@前端 ".length, "Cursor should sit right after trailing space");
  assert.equal(pop.hidden, true, "Mention menu should close after completion");
  assert.equal(sayPostCount, 0, "Completing mention with Enter must NOT trigger /api/super/say");

  // 12c. Email `test@example.com` must NOT open mention menu
  fireInput("test@example.com");
  assert.equal(pop.hidden, true, "Email test@example.com should not trigger role mention menu");

  // 12d. Tab & click completion + Esc / trailing space close
  fireInput("@后");
  assert.equal(pop.hidden, false, "Typing @后 should open mention menu");
  const escRes = fireKeydown("Escape");
  assert.equal(escRes.ev.defaultPrevented, true);
  assert.equal(pop.hidden, true, "Escape should close mention menu");

  fireInput("@后");
  assert.equal(pop.hidden, false);
  const tabRes = fireKeydown("Tab");
  assert.equal(tabRes.ev.defaultPrevented, true);
  assert.equal(input.value, "@后端 ", "Tab should complete @后端 ");
  assert.equal(pop.hidden, true);
  assert.equal(sayPostCount, 0, "Tab completion must not send message");

  // Clicking an option completes it
  fireInput("请@前");
  assert.equal(pop.hidden, false);
  for (const fn of (listeners.get("#role-mention-pop:click") || [])) {
    fn({
      preventDefault() {},
      stopPropagation() {},
      target: { closest: (s) => (s === "[data-role-idx]" ? { dataset: { roleIdx: "1" } } : null) },
    });
  }
  assert.equal(input.value, "请@前端 ", "Clicking mention option should complete @前端 ");
  assert.equal(pop.hidden, true);

  // 12e. When sup.roles becomes empty (via SSE super push), `@` stays silent
  assert(typeof sseSuperHandler === "function", "SSE super listener should be registered");
  sseSuperHandler({ data: JSON.stringify({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [], roles: [] }) });
  fireInput("@");
  assert.equal(pop.hidden, true, "When sup.roles is empty, @ should not open mention menu");
  fireInput("@前");
  assert.equal(pop.hidden, true, "When sup.roles is empty, @前 should not open mention menu");
  // 12f. Composer mirror highlight (#super-input-hl) + sent user bubble chip (.rm-chip)
  const idxHtml = fs.readFileSync("web/index.html", "utf8");
  const convCss = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  assert(idxHtml.includes('id="super-input-wrap"') && idxHtml.includes('id="super-input-hl"') && idxHtml.includes('<textarea id="super-input"'),
    "Composer must keep native <textarea id=\"super-input\"> paired with #super-input-wrap and #super-input-hl");
  assert(!idxHtml.includes('id="super-input" contenteditable') && !idxHtml.includes('contenteditable="true" id="super-input"'),
    "#super-input must never be converted to contenteditable");
  assert(convCss.includes(".super-input-hl mark.rm-hl") && convCss.includes(".msg.user .rm-chip"),
    "01-conversation-composer.css must define .super-input-hl mark.rm-hl and .msg.user .rm-chip");

  // Restore roles (including an ASCII role `example` and `front` to test email & suffix boundaries)
  const hlRoles = [
    ...initialRoles,
    { name: "example", note: "测试邮箱防误伤", machine: "", kind: "codex", model: "", effort: "" },
    { name: "front", note: "测试ASCII后缀边界", machine: "", kind: "codex", model: "", effort: "" },
  ];
  sseSuperHandler({
    data: JSON.stringify({
      router: { alive: true, status: "idle", kind: "codex" },
      entries: [
        {
          id: "u-rm-1",
          role: "user",
          text: "让@前端 把UI改一下，也请@前端视觉 评审，联系 test@example.com，不要改 `@前端` 和\n```\n@前端\n```",
          at: "2026-12-11T12:00:00Z",
        },
      ],
      workers: [],
      pending: [],
      roles: hlRoles,
    }),
  });

  const wrap = getEl("#super-input-wrap");
  const hl = getEl("#super-input-hl");
  const thread = getEl("#super-thread");

  // Composer: confirmed @role highlights with <mark class="rm-hl">
  fireInput("让@前端 把UI改一下");
  assert.equal(wrap.classList.contains("has-role-hl"), true, "Confirmed @前端 in #super-input should activate .has-role-hl");
  assert.equal(hl.innerHTML, '让<mark class="rm-hl">@前端</mark> 把UI改一下', "Mirror layer must wrap @前端 in <mark class=\"rm-hl\">");

  for (const fn of listeners.get("#super-input:compositionstart")) fn();
  fireInput("让@前端 输入中文");
  assert.equal(wrap.classList.contains("has-role-hl"), false, "IME needs the real textarea text");
  for (const fn of listeners.get("#super-input:compositionend")) fn();
  assert.equal(wrap.classList.contains("has-role-hl"), true);

  // Composer: longest-name-first (@前端视觉 before @前端) and ASCII suffix guard (@frontend must not match @front)
  fireInput("让@前端视觉 和 @frontend 对比");
  assert.equal(wrap.classList.contains("has-role-hl"), true);
  assert.equal(hl.innerHTML, '让<mark class="rm-hl">@前端视觉</mark> 和 @frontend 对比',
    "Mirror layer must prefer longest role name and avoid matching @front inside @frontend");

  // Composer: scrollTop syncs to mirror layer
  input.scrollTop = 48;
  for (const fn of (listeners.get("#super-input:scroll") || [])) fn({ target: input });
  assert.equal(hl.scrollTop, 48, "Mirror layer scrollTop must stay synced with #super-input");

  // Composer: email test@example.com must NOT highlight even when role `example` exists
  fireInput("联系 test@example.com 获取帮助");
  assert.equal(wrap.classList.contains("has-role-hl"), false, "Email test@example.com must not activate mirror highlight");
  assert.equal(hl.innerHTML, "", "Mirror layer must clear when no confirmed @role matches");

  // Composer: SSE roles cleared -> active highlight clears immediately
  fireInput("让@前端 把UI改一下");
  assert.equal(wrap.classList.contains("has-role-hl"), true);
  await new Promise((r) => setTimeout(r, 80));
  sseSuperHandler({ data: JSON.stringify({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [], roles: [] }) });
  assert.equal(wrap.classList.contains("has-role-hl"), false, "Clearing sup.roles via SSE must deactivate composer highlight");
  assert.equal(hl.innerHTML, "", "Clearing sup.roles via SSE must clear mirror layer HTML");

  // Sent human message bubble: renders .rm-chip for prose mentions, ignores email & inline/fenced code blocks
  await new Promise((r) => setTimeout(r, 80));
  sseSuperHandler({
    data: JSON.stringify({
      router: { alive: true, status: "idle", kind: "codex" },
      entries: [
        {
          id: "u-rm-2",
          role: "user",
          text: "让@前端 把UI改一下，也请@前端视觉 评审，联系 test@example.com，不要改 `@前端` 和\n```\n@前端\n```",
          at: "2026-12-11T12:01:00Z",
        },
      ],
      workers: [],
      pending: [],
      roles: hlRoles,
    }),
  });
  const bubbleHtml = thread.innerHTML;
  assert(bubbleHtml.includes('<span class="rm-chip">@前端</span>'), "Sent user message bubble must render .rm-chip for @前端");
  assert(bubbleHtml.includes('<span class="rm-chip">@前端视觉</span>'), "Sent user message bubble must prefer longest match @前端视觉");
  assert.equal((bubbleHtml.match(/<span class="rm-chip">@前端<\/span>/g) || []).length, 1,
    "Inline code `@前端` and fenced code block @前端 must NOT be highlighted as .rm-chip");
  assert(!bubbleHtml.includes('<span class="rm-chip">@example</span>'), "Email test@example.com must NOT be highlighted as .rm-chip in user bubble");
  assert(bubbleHtml.includes("test@example.com"), "Email address text must remain intact in user bubble");
}

await runRoleMentionAutocompleteTests();

// 13. Sidebar count & list alignment for pane-less structured workers (ACP/Codex), stopped exclusion,
//     stale non-running pane replacement, machine dropdown countFor, and blockedAll deduplication.
async function runSidebarStructuredWorkerAlignmentTests() {
  const els = new Map();
  const docListeners = new Map();
  let sseSuperHandler = null;
  let sseStateHandler = null;
  let extSessions = [];
  let stateAgents = [];

  const makeEl = (id = "") => {
    const classes = new Set();
    const el = {
      id, tagName: id === "#side-machine-sel" ? "SELECT" : "DIV",
      hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} },
      classList: {
        add(...xs) { xs.forEach((x) => classes.add(x)); },
        remove(...xs) { xs.forEach((x) => classes.delete(x)); },
        toggle(x, f) { if (f === undefined) { classes.has(x) ? classes.delete(x) : classes.add(x); } else if (f) classes.add(x); else classes.delete(x); },
        contains(x) { return classes.has(x); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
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
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };

  const now = new Date().toISOString();
  const activeWorker = {
    name: "acp-fix",
    driver: "acp",
    kind: "agy",
    machine: "win",
    cwd: "C:\\repo\\collie",
    task: "修复侧栏口径分裂",
    status: "working",
    session: "sess-acp-1",
    handle_id: "hdl-acp-1",
    created_at: now,
    ended: false,
    stopped: false,
  };
  const stoppedWorker = {
    name: "stopped-legacy",
    driver: "acp",
    kind: "agy",
    machine: "win",
    cwd: "C:\\repo\\collie",
    task: "已停止任务",
    status: "working",
    session: "sess-stopped-1",
    handle_id: "hdl-stopped-1",
    created_at: now,
    ended: false,
    stopped: true,
  };

  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", userAgent: "Chrome/130", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://101.200.80.58/#/collie",
      origin: "https://101.200.80.58",
      pathname: "/",
      search: "",
      hash: "#/collie",
      hostname: "101.200.80.58",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener(name, fn) {
        if (name === "super") sseSuperHandler = fn;
        if (name === "state") sseStateHandler = fn;
      }
      close() { this.readyState = 2; }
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
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u) => {
      const url = String(u);
      if (url.includes("/api/session")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
      }
      if (url.includes("/api/super")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            router: { alive: true, status: "idle", kind: "codex", machine: "win" },
            entries: [],
            workers: [activeWorker, stoppedWorker],
            pending: [],
            roles: [],
          }),
        };
      }
      if (url.includes("/api/external")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ sessions: extSessions, hash: String(extSessions.length) }) };
      }
      return {
        ok: true, status: 200, headers: { get: () => "" },
        json: async () => ({
          ok: true,
          machines: [
            { id: "mac", name: "Mac", os: "darwin/arm64", home: "/Users/dev", local: false, online: true, agents: ["codex", "agy"] },
            { id: "win", name: "Win", os: "windows", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex", "agy"] },
          ],
          agents: stateAgents,
          shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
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
  vm.runInContext(appJS, ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 80));

  // 13a. Before /api/external returns the ACP worker:
  //      top shows "1 个任务在跑", running badge is "1", sidebar renders exactly 1 row (acp-fix), stopped worker excluded.
  assert(getEl("#nav-collie-sub").textContent.includes("1 个任务在跑"),
    `Expected #nav-collie-sub to show '1 个任务在跑' (excluding stopped worker), got: ${getEl("#nav-collie-sub").textContent}`);
  assert.equal(String(getEl("#sf-running-cnt").textContent), "1",
    "Expected #sf-running-cnt badge to be '1' for active pane-less ACP worker before ext returns");
  const listBeforeExt = getEl("#session-list").innerHTML;
  assert.equal((listBeforeExt.match(/<li class="s-li/g) || []).length, 1,
    `Expected exactly 1 sidebar row before ext returns, got HTML: ${listBeforeExt}`);
  assert(listBeforeExt.includes("acp-fix") && listBeforeExt.includes("#/x/ag-cli-sess-acp-1%40win"),
    "Expected pane-less ACP worker row to render with clickable #/x/ conversation link");
  assert(!listBeforeExt.includes("stopped-legacy"),
    "Expected w.stopped=true worker to be excluded from sidebar list");
  assert(getEl("#side-machine-sel").innerHTML.includes("全部电脑 (1)") && getEl("#side-machine-sel").innerHTML.includes("Win (1)"),
    `Expected machine filter countFor to include pane-less ACP worker once, got: ${getEl("#side-machine-sel").innerHTML}`);

  // 13b. After /api/external returns the ACP worker AND a stale non-running pane in state.agents shares the same session:
  //      running ext must replace the stale idle pane (not be swallowed), and sup.workers fallback must NOT duplicate it.
  stateAgents = [{
    pane_id: "p-stale-1",
    name: "old-acp",
    kind: "agy",
    machine: "win",
    session: "sess-acp-1",
    cwd: "C:\\repo\\collie",
    status: "idle",
    is_agent: true,
  }];
  extSessions = [{
    id: "ag-cli-sess-acp-1@win",
    kind: "agy",
    machine: "win",
    session: "sess-acp-1",
    title: "acp-fix",
    cwd: "C:\\repo\\collie",
    live: true,
    status: "working",
    can_send: true,
    started: now,
    updated: now,
  }];
  sseStateHandler({
    data: JSON.stringify({
      ok: true,
      machines: [
        { id: "mac", name: "Mac", os: "darwin/arm64", home: "/Users/dev", local: false, online: true, agents: ["codex", "agy"] },
        { id: "win", name: "Win", os: "windows", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex", "agy"] },
      ],
      agents: stateAgents,
      shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
    }),
  });
  for (const fn of (docListeners.get("visibilitychange") || [])) fn();
  await new Promise((r) => setTimeout(r, 60));

  assert(getEl("#nav-collie-sub").textContent.includes("1 个任务在跑"),
    `Expected #nav-collie-sub to stay '1 个任务在跑' after ext returns, got: ${getEl("#nav-collie-sub").textContent}`);
  assert.equal(String(getEl("#sf-running-cnt").textContent), "1",
    "Expected #sf-running-cnt badge to remain '1' (stale idle pane must NOT swallow running ext)");
  const listAfterExt = getEl("#session-list").innerHTML;
  assert.equal((listAfterExt.match(/<li class="s-li/g) || []).length, 1,
    `Expected exactly 1 sidebar row after ext returns (no duplicate), got HTML: ${listAfterExt}`);
  assert(listAfterExt.includes("#/x/ag-cli-sess-acp-1%40win") && listAfterExt.includes("dot working"),
    "Expected running ext entry to be rendered with #/x/ link and working dot");

  // 13c. Pane-less blocked structured worker counts in blockedAll (document.title) and #sf-blocked-cnt without double-counting
  extSessions = [];
  stateAgents = [];
  sseStateHandler({
    data: JSON.stringify({
      ok: true,
      machines: [
        { id: "mac", name: "Mac", os: "darwin/arm64", home: "/Users/dev", local: false, online: true, agents: ["codex", "agy"] },
        { id: "win", name: "Win", os: "windows", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex", "agy"] },
      ],
      agents: [],
      shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
    }),
  });
  for (const fn of (docListeners.get("visibilitychange") || [])) fn();
  await new Promise((r) => setTimeout(r, 80));
  sseSuperHandler({
    data: JSON.stringify({
      router: { alive: true, status: "idle", kind: "codex", machine: "win" },
      entries: [],
      workers: [{ ...activeWorker, status: "blocked" }, { ...stoppedWorker, status: "blocked" }],
      pending: [],
      roles: [],
    }),
  });
  assert.equal(ctx.document.title, "(1) Collie",
    `Expected document.title to reflect 1 blocked pane-less worker (excluding stopped), got: ${ctx.document.title}`);
  assert.equal(String(getEl("#sf-blocked-cnt").textContent), "1",
    "Expected #sf-blocked-cnt to be '1' for blocked pane-less structured worker");
  assert.equal(String(getEl("#sf-running-cnt").textContent), "",
    "Expected #sf-running-cnt to be empty when worker is blocked");
}

await runSidebarStructuredWorkerAlignmentTests();

// 14. agyCatalog default/default_effort normalization & modelsFor empty-list short cache (10s)
async function runAgyModelCatalogTests() {
  const RealDate = Date;
  let nowMs = 1_800_000_000_000;
  class FakeDate extends RealDate {
    constructor(...args) { super(...(args.length ? args : [nowMs])); }
    static now() { return nowMs; }
  }
  const els = new Map();
  const makeEl = (id = "") => {
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} },
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
      querySelector: (s) => getEl(s), querySelectorAll: () => [], closest: () => null,
      showModal() { this.open = true; }, close() { this.open = false; },
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (s) => { if (!els.has(s)) els.set(s, makeEl(s)); return els.get(s); };
  let agyFetchCount = 0;
  let agyPayload = { kind: "agy", models: [], efforts: [] };
  const ctx = {
    console, Date: FakeDate,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; }, clearTimeout() {},
    setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    location: {
      href: "https://101.200.80.58/#/collie", origin: "https://101.200.80.58", pathname: "/", search: "", hash: "#/collie",
      hostname: "101.200.80.58", protocol: "https:", replace(h) { this.hash = h; }, reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true, getElementById: (id) => getEl("#" + id), querySelector: (s) => getEl(s),
      querySelectorAll: () => [], createElement: (t) => makeEl(t), addEventListener() {},
    },
    fetch: async (u) => {
      if (String(u).includes("/api/models")) {
        if (String(u).includes("kind=agy")) {
          agyFetchCount++;
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => agyPayload };
        }
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ kind: "codex", models: [], efforts: [] }) };
      }
      if (String(u).includes("/api/super")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] }) };
      }
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [] }) };
    },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "agyCatalog, effortsFor, modelsFor"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 30));

  const { agyCatalog, effortsFor, modelsFor } = ctx.fixture;

  // 14a. agyCatalog normalizes variant default ID to base model ID and default_effort so effortsFor(info, "") works
  const normalized = agyCatalog({
    kind: "agy",
    default: "gemini-4-neon-medium",
    models: [
      { id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)" },
      { id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)" },
      { id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)" },
    ],
    efforts: [],
  });
  assert.equal(normalized.default, "gemini-4-neon", "agyCatalog should normalize variant default to base model ID");
  assert.equal(normalized.default_effort, "medium", "agyCatalog should derive default_effort from variant alias");
  assert.deepEqual([...effortsFor(normalized, "")], ["low", "medium", "high"], "effortsFor(info, '') must return efforts for normalized default model");

  // 14b. modelsFor must only short-cache empty model lists for 10s, NOT 10 minutes
  agyFetchCount = 0;
  agyPayload = { kind: "agy", models: [], efforts: [] };
  const emptyRes = await modelsFor("agy", "hub-test");
  assert.equal(emptyRes.models.length, 0);
  assert.equal(agyFetchCount, 1);

  // Within 10s (e.g. +5s): still served from short cache
  nowMs += 5000;
  await modelsFor("agy", "hub-test");
  assert.equal(agyFetchCount, 1, "Empty models response should be short-cached for 10s");

  // After 10s (e.g. +6s, total 11s): re-fetches and recovers full catalog
  nowMs += 6000;
  agyPayload = {
    kind: "agy",
    default: "gemini-4-neon-high",
    models: [
      { id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)" },
      { id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)" },
    ],
    efforts: [],
  };
  const recovered = await modelsFor("agy", "hub-test");
  assert.equal(agyFetchCount, 2, "Empty models response must expire after 10s and re-fetch");
  assert.equal(recovered.models.length, 1);
  assert.equal(recovered.default, "gemini-4-neon");
  assert.equal(recovered.default_effort, "high");
  assert.deepEqual([...effortsFor(recovered, "")], ["low", "high"]);
}

await runAgyModelCatalogTests();

// 15. Auto-fold long Markdown codeblocks (>18 lines -> show head 14 + toggle button) & copy full text.
async function runCodeBlockFoldTests() {
  const { mdRender } = auth.fixture;
  const lines18 = Array.from({ length: 18 }, (_, i) => `const v${i + 1} = ${i + 1};`).join("\n");
  const html18 = mdRender("```js\n" + lines18 + "\n```");
  assert(!html18.includes('data-foldable="1"'), "Expected 18-line codeblock NOT to fold");
  assert(!html18.includes("data-code-fold"), "Expected no fold button for 18-line codeblock");

  const lines22 = Array.from({ length: 22 }, (_, i) => `func f${i + 1}() int { return ${i + 1} }`).join("\n");
  const html22 = mdRender("```go\n" + lines22 + "\n```");
  assert(html22.includes('class="codeblock is-collapsed"'), "Expected 22-line codeblock to start collapsed");
  assert(html22.includes('data-foldable="1" data-total-lines="22" data-head-lines="14"'), "Expected foldable metadata attributes");
  assert(html22.includes('<span class="code-head-part">') && html22.includes('<span class="code-tail" hidden>'), "Expected head/tail spans");
  assert(html22.includes('data-code-fold aria-expanded="false"') && html22.includes("展开剩余 8 行"), "Expected fold button showing remaining 8 lines");

  // Simulate click expand -> collapse on [data-code-fold] using auth's document click listeners.
  const cls = new Set(["codeblock", "is-collapsed"]);
  const tailEl = { hidden: true, attrs: { hidden: "" }, removeAttribute(k) { delete this.attrs[k]; }, setAttribute(k, v) { this.attrs[k] = v; } };
  const lblEl = { textContent: "展开剩余 8 行" };
  const btnAttrs = { "aria-expanded": "false" };
  const preEl = { scrollLeft: 12 };
  const foldBtn = {
    setAttribute(k, v) { btnAttrs[k] = v; },
    querySelector: (s) => (s === "[data-fold-label]" ? lblEl : null),
    closest: (s) => (s === ".codeblock[data-foldable]" ? cbEl : null),
  };
  const cbEl = {
    dataset: { totalLines: "22", headLines: "14" },
    classList: {
      contains: (c) => cls.has(c),
      toggle: (c, force) => (force ? cls.add(c) : cls.delete(c)),
    },
    querySelector: (s) => (s === ".code-tail" ? tailEl : s === "pre" ? preEl : null),
  };
  const docClicks = auth.docListeners?.get("click") || [];
  if (docClicks.length > 0) {
    for (const fn of docClicks) await fn({ target: { closest: (s) => (s === "[data-code-fold]" ? foldBtn : null) } });
    assert(!cls.has("is-collapsed") && btnAttrs["aria-expanded"] === "true" && tailEl.hidden === false && lblEl.textContent === "收起代码",
      "Expected first click on [data-code-fold] to expand codeblock");
    for (const fn of docClicks) await fn({ target: { closest: (s) => (s === "[data-code-fold]" ? foldBtn : null) } });
    assert(cls.has("is-collapsed") && btnAttrs["aria-expanded"] === "false" && tailEl.hidden === true && lblEl.textContent === "展开剩余 8 行",
      "Expected second click on [data-code-fold] to re-collapse codeblock");
  }

  const css01 = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  assert(css01.includes(".codeblock .code-fold-btn") && css01.includes(".codeblock.is-collapsed .code-body::after"),
    "Expected Alpine Slate code-fold CSS rules in 01-conversation-composer.css");
}

await runCodeBlockFoldTests();

// 16. Role models multi-machine union + __custom input, and main-chat file_machine + inferMachineByPath + .needs-machine fallback.
async function runRoleUnionAndImageMachineTests() {
  const probedUrls = [];
  const uploadUrls = [];
  const hubPath = "/root/.collie/uploads/20261222/abc123-shot.png";
  const fileUrls = [];
  const sayBodies = [];
  let promptReply = "custom-model-x";
  const testMachines = [
    { id: "", name: "Hub", os: "linux/amd64", home: "/root", local: true, online: true, agents: ["codex"] },
    { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\26422", local: false, online: true, agents: ["codex", "agy"] },
  ];
  const makeSelect = (name, val = "") => {
    const opts = [];
    const sel = {
      name,
      value: val,
      dataset: val ? { value: val } : {},
      disabled: false,
      _html: "",
      options: opts,
      get innerHTML() { return this._html; },
      set innerHTML(h) {
        this._html = String(h || "");
        opts.length = 0;
        const re = /<option\b([^>]*)>([\s\S]*?)<\/option>/gi;
        let m;
        while ((m = re.exec(this._html)) !== null) {
          const attrs = m[1] || "";
          const vmMatch = attrs.match(/\bvalue="([^"]*)"/i);
          const subMatch = attrs.match(/\bdata-sub="([^"]*)"/i);
          opts.push({ value: vmMatch ? vmMatch[1] : "", sub: subMatch ? subMatch[1] : "", text: m[2] || "", selected: /\bselected\b/i.test(attrs) });
        }
      },
      add(opt, idx) {
        const item = { value: opt.value, text: opt.text, selected: !!opt.selected, sub: "" };
        if (typeof idx === "number" && idx >= 0 && idx <= opts.length) opts.splice(idx, 0, item);
        else opts.push(item);
        if (opt.selected) this.value = opt.value;
      },
      addEventListener() {},
      removeEventListener() {},
      after() {},
      selectedOptions: [],
      setAttribute() {},
      removeAttribute() {},
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      closest: () => null,
      parentElement: { querySelector: () => null, append() {} },
    };
    return sel;
  };
  const makeEl = (id = "") => {
    const cls = new Set();
    const attrs = {};
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} },
      classList: {
        add(c) { cls.add(c); },
        remove(c) { cls.delete(c); },
        toggle(c, f) { if (f === undefined) cls.has(c) ? cls.delete(c) : cls.add(c); else f ? cls.add(c) : cls.delete(c); },
        contains(c) { return cls.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(type, fn) { if (type === "drop") this.drop = fn; },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute(k, v) { attrs[k] = String(v); },
      getAttribute(k) { return attrs[k]; },
      removeAttribute(k) { delete attrs[k]; },
      focus() {}, select() {}, click() {}, scrollTo() {},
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
  const getEl = (s) => { if (!els.has(s)) els.set(s, makeEl(s)); return els.get(s); };
  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    Option: class { constructor(text, value, defSel, sel) { this.text = text; this.value = value; this.defaultSelected = defSel; this.selected = sel; } },
    prompt: () => promptReply,
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Linux", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { href: "https://hub.example/#/collie", origin: "https://hub.example", pathname: "/", search: "", hash: "#/collie", hostname: "hub.example", protocol: "https:", replace() {}, reload() {} },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { static OPEN = 1; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener() {},
    },
    fetch: async (u, opts = {}) => {
      const urlStr = String(u);
      if (urlStr.includes("/api/uploads")) {
        uploadUrls.push(urlStr);
        return { ok: true, json: async () => ({ path: hubPath }) };
      }
      if (urlStr.includes("/api/models")) {
        probedUrls.push(urlStr);
        const q = new URL(urlStr, "https://hub.example").searchParams;
        const m = q.get("machine") || "";
        if (m === "wlc") {
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              kind: "codex", default: "gpt-6.3-codex", default_effort: "high",
              models: [
                { id: "gpt-6.3-codex", label: "GPT-6.3 Codex", efforts: ["medium", "high"] },
                { id: "gpt-6.3-astra", label: "GPT-6.3 Astra", efforts: ["high", "xhigh"] },
              ],
            }),
          };
        }
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            kind: "codex", default: "gpt-6.3-codex", default_effort: "medium",
            models: [
              { id: "gpt-6.3-codex", label: "GPT-6.3 Codex", efforts: ["low", "medium"] },
            ],
          }),
        };
      }
      if (urlStr.includes("/api/file")) {
        fileUrls.push(urlStr);
        const q = new URL(urlStr, "https://hub.example").searchParams;
        if (q.get("meta") === "1") {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ kind: "image", size: 4, version: "v1", path: q.get("path") }) };
        }
        return { ok: true, status: 200, headers: { get: () => "image" }, blob: async () => new Blob([new Uint8Array([1, 2, 3, 4])]) };
      }
      if (urlStr.includes("/api/super/say")) {
        sayBodies.push(JSON.parse(opts.body || "{}"));
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ entry: "e_new", trigger: "t_new" }) };
      }
      if (urlStr.includes("/api/state")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ agents: [], machines: testMachines, workspaces: [], projects: [] }) };
      if (urlStr.includes("/api/super")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: {}, entries: [], workers: [], roles: [], pending: [] }) };
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.URL = Object.assign(URL, { createObjectURL: () => "blob:mock-thumb", revokeObjectURL() {} });
  const instrumented = withFixture(
    appJS,
    "state, fillRoleModels, roleAutoProbeTargets, mergeRoleModelInfos, resolveUploadedFileMachine, inferMachineByPath, resolveFileMachine, artifactsIn, fileMeta, loadThumb, retryBrokenThumbs, checkHubResponse, api, toast, openImageModal, sendSuper, pendingSays, resolveSuperUploadMachine, setRouter(m) { sup.router = { machine: m }; }, setPane(id) { current = id; }, setDispatch() { targetDefault = target = { machine: 'wlc' }; overrideOpen = true; }"
  );
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(instrumented, ctx);
  await new Promise((r) => setTimeout(r, 0));

  const fx = ctx.window.fixture;
  const prewarmedUrls = [...probedUrls];
  probedUrls.length = 0;

  // A. Role models: auto machine ("") aggregates Hub + Win union, merges efforts, annotates Win-only model, adds __custom.
  const noticeEl = makeEl("notice");
  const form = {
    role_kind: makeSelect("role_kind", "codex"),
    role_machine: makeSelect("role_machine", ""),
    role_model: makeSelect("role_model", ""),
    role_effort: makeSelect("role_effort", ""),
    querySelector: (s) => (s === "[data-role-probe]" ? noticeEl : null),
  };
  await fx.fillRoleModels(form);
  assert(probedUrls.some((u) => !u.includes("machine=")), "Expected auto role model probe to query Hub");
  assert([...prewarmedUrls, ...probedUrls].some((u) => u.includes("machine=wlc")), "Expected auto role model probe (or #/collie idle prewarm) to query Win (wlc)");
  const optCodex = form.role_model.options.find((o) => o.value === "gpt-6.3-codex");
  const optAstra = form.role_model.options.find((o) => o.value === "gpt-6.3-astra");
  const optCustom = form.role_model.options.find((o) => o.value === "__custom");
  assert(optCodex && !optCodex.sub.includes("仅"), "Shared model should not show single-machine tag");
  assert(optAstra && optAstra.sub.includes("仅 Win"), "Win-only model gpt-6.3-astra must be visible with '仅 Win' subtitle");
  assert(optCustom, "Role model dropdown must include '__custom' (其他…) option");
  // Merged efforts for gpt-6.3-codex should include low, medium, high
  form.role_model.value = "gpt-6.3-codex";
  form.role_model.onchange();
  const codexEffVals = form.role_effort.options.map((o) => o.value).filter(Boolean);
  assert.deepEqual(codexEffVals, ["low", "medium", "high"], "Expected merged deduplicated efforts across Hub and Win");

  // Trigger __custom prompt input
  promptReply = "my-custom-codex";
  form.role_model.value = "__custom";
  form.role_model.onchange();
  assert.equal(form.role_model.value, "my-custom-codex", "Selecting __custom should add and select user-entered model");
  assert(form.role_model.options.some((o) => o.value === "my-custom-codex"), "Custom model option should be added to select");

  // Specific machine ("hub") only probes Hub and excludes Win-only gpt-6.3-astra
  probedUrls.length = 0;
  form.role_machine.value = "hub";
  form.role_model.dataset.value = "";
  form.role_model.value = "";
  await fx.fillRoleModels(form);
  assert(!form.role_model.options.some((o) => o.value === "gpt-6.3-astra"), "Explicit Hub machine must not include Win-only model");

  // B. resolveUploadedFileMachine normalization & multi-machine guard
  assert.equal(fx.resolveUploadedFileMachine([]), "");
  assert.equal(fx.resolveUploadedFileMachine([{ machine: "" }]), "hub");
  assert.equal(fx.resolveUploadedFileMachine([{ machine: "local" }]), "hub");
  assert.equal(fx.resolveUploadedFileMachine([{ machine: "wlc" }, { machine: "wlc" }]), "wlc");
  assert.equal(fx.resolveUploadedFileMachine([{ machine: "" }, { machine: "wlc" }]), "", "Mixed upload machines must not mis-assign a single machine");

  // C. sendSuper sends file_machine independently of dispatch machine override and sets optimistic mine.machine
  await fx.sendSuper("看图\n\n附件：\nC:\\Users\\26422\\.collie\\uploads\\a.png", null, null, "", "wlc");
  assert.equal(sayBodies.length, 1);
  assert.equal(sayBodies[0].file_machine, "wlc", "Expected independent file_machine in /api/super/say body");
  assert.equal(sayBodies[0].machine, "", "file_machine must not populate dispatch override field machine");

  fx.state.projects = [{ name: "DeskBox", machine: "wlc" }];
  fx.setDispatch();
  for (const m of ["", "local", "hub", undefined, "wlc"]) {
    fx.setRouter(m);
    assert.equal(fx.resolveSuperUploadMachine("DeskBox"), m === "wlc" ? "wlc" : "");
  }
  const drop = { preventDefault() {}, dataTransfer: { files: [{ name: "shot.png", type: "image/png", size: 4 }] } };
  fx.setRouter("");
  getEl("#super-input").value = "DeskBox";
  getEl("#super-composer").drop(drop);
  fx.setRouter("wlc");
  await getEl("#super-composer")._submit();
  assert.equal(uploadUrls.length, 1, "Main chat must not re-upload at submit");
  assert(!uploadUrls[0].includes("machine="));
  assert.equal(sayBodies.at(-1).file_machine, "hub");
  assert(sayBodies.at(-1).text.endsWith("附件：\n" + hubPath));
  fx.setRouter("hub");
  fx.setPane("pane@wlc");
  getEl("#composer").drop(drop);
  assert(uploadUrls.at(-1).includes("machine=wlc"), "Sidebar upload follows the pane");

  // D. inferMachineByPath deterministic rules (m.home prefix, Windows drive, Windows ~\ tilde, POSIX) & boundary checks
  assert.equal(fx.inferMachineByPath("C:\\Users\\26422\\.collie\\uploads\\20261216\\c25c67-图片.png"), "wlc");
  assert.equal(fx.inferMachineByPath("c:/users/26422/.collie/uploads/shot.png"), "wlc");
  assert.equal(fx.inferMachineByPath("D:\\work\\pic.png"), "wlc");
  assert.equal(fx.inferMachineByPath("D:\\DeskBox\\文件夹\\大论文\\图3-1.png"), "wlc");
  assert.equal(fx.inferMachineByPath("~\\DeskBox\\b.png"), "wlc", "Windows backslash tilde path must infer single Windows machine");
  assert.equal(fx.inferMachineByPath("/root/.collie/uploads/shot.png"), "", "Hub local path must infer '' (not 'hub') for /api/file");
  assert.equal(fx.inferMachineByPath("/tmp/shot.png"), "", "Unique POSIX machine must infer '' for Hub");
  assert.equal(fx.inferMachineByPath("~/uploads/ambiguous.png"), undefined, "Ambiguous forward-slash tilde path across multi-machine must return undefined");

  // D2. resolveFileMachine prioritizes deterministic path inference over container data-file-machine="" (Collie Hub reply)
  const hubMsgEl = { closest: (s) => (s === "[data-file-machine]" ? { dataset: { fileMachine: "" } } : s === "#super-thread" ? {} : null) };
  const hubAliasMsgEl = { closest: (s) => (s === "[data-file-machine]" ? { dataset: { fileMachine: "hub" } } : s === "#super-thread" ? {} : null) };
  assert.equal(fx.resolveFileMachine("D:\\DeskBox\\文件夹\\大论文\\图3-1.png", hubMsgEl), "wlc", "Collie Hub reply referencing D:\\ image must route to wlc");
  assert.equal(fx.resolveFileMachine("C:\\Users\\26422\\a.png", hubMsgEl), "wlc", "Collie Hub reply referencing C:\\ image must route to wlc");
  assert.equal(fx.resolveFileMachine("~\\DeskBox\\b.png", hubMsgEl), "wlc", "Collie Hub reply referencing ~\\ image must route to wlc");
  assert.equal(fx.resolveFileMachine("D:\\DeskBox\\大论文\\论文.docx", hubMsgEl), "wlc", "Collie Hub reply referencing .docx on Win must route to wlc");
  assert.equal(fx.resolveFileMachine("D:\\DeskBox\\大论文\\论文.pdf", hubMsgEl), "wlc", "Collie Hub reply referencing .pdf on Win must route to wlc");
  assert.equal(fx.resolveFileMachine("/root/hub-report.png", hubMsgEl), "", "Same Collie reply referencing Hub /root/... must stay on Hub");
  assert.equal(fx.resolveFileMachine("~/uploads/ambiguous.png", hubMsgEl), "", "Ambiguous path must fall back to data-file-machine=''");
  assert.equal(fx.resolveFileMachine("~/uploads/ambiguous.png", hubAliasMsgEl), "", "Ambiguous path must normalize data-file-machine='hub' to ''");

  // D3. artifactsIn labels mixed Hub + Win artifacts in a Hub Collie reply with each artifact's resolved machine
  const mixedText = "论文终稿：\nD:\\DeskBox\\大论文\\论文.docx\nD:\\DeskBox\\大论文\\论文.pdf\nHub 日志：\n/root/hub-report.pdf";
  const mixedArtHtml = fx.artifactsIn(mixedText, "", "");
  assert(mixedArtHtml.includes("Win · D:\\DeskBox\\大论文\\论文.docx"), "Win .docx artifact card must show Win machine label");
  assert(mixedArtHtml.includes("Win · D:\\DeskBox\\大论文\\论文.pdf"), "Win .pdf artifact card must show Win machine label");
  assert(mixedArtHtml.includes("Hub · ~/hub-report.pdf") || mixedArtHtml.includes("Hub · /root/hub-report.pdf"), "Hub .pdf artifact card must show Hub machine label");

  // Multi-Windows boundary test: C:\Users\264220 must not match C:\Users\26422, and ambiguous D:\ / ~\ falls back to data-file-machine
  testMachines.splice(0, testMachines.length,
    { id: "", name: "Hub", os: "linux/amd64", home: "/root", local: true, online: true },
    { id: "wlc", name: "Win1", os: "windows/amd64", home: "C:\\Users\\26422", local: false, online: true },
    { id: "win2", name: "Win2", os: "windows/amd64", home: "C:\\Users\\alice", local: false, online: true },
  );
  assert.equal(fx.inferMachineByPath("C:\\Users\\26422\\a.png"), "wlc");
  assert.equal(fx.inferMachineByPath("C:\\Users\\264220\\a.png"), undefined, "Directory boundary check must reject partial home prefix");
  assert.equal(fx.inferMachineByPath("D:\\shared\\a.png"), undefined, "Multiple Windows machines must not guess by drive letter");
  assert.equal(fx.inferMachineByPath("~\\shared\\b.png"), undefined, "Multiple Windows machines must not guess by backslash tilde");
  const win2MsgEl = { closest: (s) => (s === "[data-file-machine]" ? { dataset: { fileMachine: "win2" } } : null) };
  assert.equal(fx.resolveFileMachine("D:\\shared\\a.png", win2MsgEl), "win2", "Ambiguous multi-Win path must fall back to data-file-machine");

  // E. loadThumb: Collie reply with data-file-machine="" referencing D:\...\图3-1.png routes to wlc; historical Win path loads; ambiguous path adds .needs-machine
  testMachines.splice(0, testMachines.length,
    { id: "", name: "Hub", os: "linux/amd64", home: "/root", local: true, online: true },
    { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\26422", local: false, online: true },
  );
  fileUrls.length = 0;
  const collieWinBtn = makeEl("thumb-collie-win");
  collieWinBtn.dataset.img = "D:\\DeskBox\\文件夹\\大论文\\图3-1.png";
  const collieWinImg = { parentElement: collieWinBtn, isConnected: true, alt: "", src: "", closest: hubMsgEl.closest };
  await fx.loadThumb(collieWinImg);
  assert(!collieWinBtn.classList.contains("broken"), "Collie Hub reply Win image must not mark .broken");
  assert(fileUrls.some((u) => u.includes("machine=wlc") && u.includes("meta=1")), "Collie Hub reply Win image must route to machine=wlc");
  assert.equal(collieWinImg.src, "blob:mock-thumb", "Collie Hub reply Win image must render thumbnail");

  fileUrls.length = 0;
  // A transient Hub failure gets a bounded backoff. A permanent miss or
  // gateway challenge must not loop, or escalate into direct file access.
  const realFetch = ctx.fetch, originalTimer = ctx.setTimeout;
  const retries = [];
  ctx.setTimeout = (fn, ms) => { retries.push({ fn, ms }); return retries.length; };
  const fail = (status, data) => ({ ok: false, status, headers: { get: () => "" }, json: async () => data });
  let attempts = 0;
  ctx.fetch = async () => { attempts++; return fail(502, { code: "hub_unreachable", error: "dial tcp private:7000" }); };
  const brokenBtn = makeEl("broken");
  brokenBtn.dataset.img = "D:\\DeskBox\\restart.png";
  const brokenImg = { ...collieWinImg, parentElement: brokenBtn, src: "" };
  await fx.loadThumb(brokenImg);
  for (const ms of [500, 1200, 2500]) {
    const job = retries.shift();
    assert.equal(job?.ms, ms);
    job.fn();
    await new Promise(resolve => setImmediate(resolve));
  }
  assert.equal(attempts, 4);
  assert.equal(retries.length, 0);
  assert(brokenBtn.classList.contains("broken"));
  ctx.fetch = realFetch;
  fx.retryBrokenThumbs();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(brokenImg.src, "blob:mock-thumb");
  assert(!brokenBtn.classList.contains("broken"));
  for (const [status, data] of [[404, {}], [403, { code: "login_required" }]]) {
    ctx.fetch = async () => fail(status, data);
    await fx.loadThumb({ ...brokenImg, src: "" });
    assert.equal(retries.length, 0);
  }
  const login = getEl("#login");
  ctx.fetch = async () => fail(401, { error: "gateway" });
  await assert.rejects(fx.api("/api/session"), (e) => e.gatewayAuth && e.transient);
  assert(login.hidden, "Gateway challenges must preserve the local session");
  for (const r of [{ status: 302 }, { status: 0, type: "opaqueredirect" }, { status: 200, ok: true }]) {
    assert.throws(() => fx.checkHubResponse(r, {}, false), (e) => e.gatewayAuth);
  }
  fx.checkHubResponse(fail(403, { error: "denied" }), { error: "denied" });
  const notes = [];
  getEl("#toasts").append = el => { notes.push(el); el.remove = () => { el.removed = true; }; };
  fx.toast("dial tcp private:1234");
  fx.toast("连接 Hub 超时");
  assert.equal(notes.length, 1);
  assert(!notes[0].textContent.includes("private"));
  ctx.fetch = realFetch;
  await fx.api("/api/session");
  assert(notes[0].removed, "successful Hub response clears disconnect toast");
  ctx.setTimeout = originalTimer;
  fileUrls.length = 0;
  const winBtn = makeEl("thumb-win");
  winBtn.dataset.img = "C:\\Users\\26422\\.collie\\uploads\\20261216\\c25c67-图片.png";
  const winImg = { parentElement: winBtn, isConnected: true, alt: "", src: "", closest: (s) => (s === "#super-thread" ? {} : null) };
  await fx.loadThumb(winImg);
  assert(!winBtn.classList.contains("needs-machine"), "Inferred Win historical image must not show needs-machine");
  assert(fileUrls.some((u) => u.includes("machine=wlc") && u.includes("meta=1")), "Inferred Win historical image must fetch /api/file with machine=wlc");
  assert.equal(winImg.src, "blob:mock-thumb", "Inferred Win historical image must render thumbnail");

  const hubBtn = makeEl("thumb-hub");
  hubBtn.dataset.img = hubPath;
  const hubScope = makeEl("hub-message");
  hubScope.dataset.fileMachine = "";
  const hubImg = { parentElement: hubBtn, isConnected: true, closest: s => s === "[data-file-machine]" ? hubScope : null };
  fileUrls.length = 0;
  await fx.loadThumb(hubImg);
  assert.equal(hubImg.src, "blob:mock-thumb");
  assert(fileUrls.length && fileUrls.every(u => !new URL(u, ctx.location.href).searchParams.get("machine")));
  for (const [img, machine] of [[hubImg, ""], [winImg, "wlc"]]) {
    fileUrls.length = 0;
    await fx.openImageModal(img.parentElement.dataset.img, img);
    assert.equal(getEl("#ilb-img").hidden, false);
    assert(fileUrls.length && fileUrls.every(u => (new URL(u, ctx.location.href).searchParams.get("machine") || "") === machine));
  }

  // fileMeta also corrects an explicit Hub fallback "" when path deterministically belongs to wlc
  fileUrls.length = 0;
  const metaWin = await fx.fileMeta("D:\\DeskBox\\大论文\\论文.docx", "");
  assert.equal(metaWin.machine, "wlc", "fileMeta must override fallback '' with deterministic path machine 'wlc'");
  assert(fileUrls.some((u) => u.includes("machine=wlc") && u.includes("meta=1")), "fileMeta must query machine=wlc");

  fileUrls.length = 0;
  const ambBtn = makeEl("thumb-amb");
  ambBtn.dataset.img = "~/uploads/ambiguous.png";
  const ambImg = { parentElement: ambBtn, isConnected: true, alt: "", src: "", closest: (s) => (s === "#super-thread" ? {} : null) };
  await fx.loadThumb(ambImg);
  assert(ambBtn.classList.contains("needs-machine"), "Ambiguous multi-machine image must add .needs-machine");
  assert.equal(ambBtn.getAttribute("aria-label"), "点击选择电脑查看");
  assert.equal(fileUrls.length, 0, "Ambiguous multi-machine image must not probe /api/file");

  const css02 = fs.readFileSync("web/css/02-panels-overlays.css", "utf8");
  assert(css02.includes(":not(.needs-machine)"), "Expected thumb loading animation to stop when .needs-machine is set");
  assert(css02.includes(".thumb.needs-machine::after") && css02.includes("点击选择电脑查看"), "Expected Alpine Slate .thumb.needs-machine fallback CSS");
}

await runRoleUnionAndImageMachineTests();

async function runLivePlanCardTests() {
  const makeEl = (tag = "div") => {
    const attrs = {};
    const cls = new Set();
    const el = {
      tagName: tag.toUpperCase(),
      innerHTML: "", textContent: "", value: "", hidden: false, disabled: false, className: "",
      dataset: {}, style: { setProperty() {} },
      classList: {
        add(c) { cls.add(c); },
        remove(c) { cls.delete(c); },
        toggle(c, f) { if (f === undefined) cls.has(c) ? cls.delete(c) : cls.add(c); else f ? cls.add(c) : cls.delete(c); },
        contains(c) { return cls.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute(k, v) { attrs[k] = String(v); },
      getAttribute(k) { return attrs[k]; },
      removeAttribute(k) { delete attrs[k]; },
      focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const els = new Map();
  const getEl = (s) => { if (!els.has(s)) els.set(s, makeEl(s)); return els.get(s); };
  const ctx = {
    console,
    setTimeout: () => 1, clearTimeout() {},
    setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Linux", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { href: "https://hub.example/#/collie", origin: "https://hub.example", pathname: "/", search: "", hash: "#/collie", hostname: "hub.example", protocol: "https:", replace() {}, reload() {} },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { static OPEN = 1; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (t) => makeEl(t),
      addEventListener() {}, removeEventListener() {},
    },
    fetch: async () => ({ ok: true, status: 200, headers: new Headers(), json: async () => ({}), text: async () => "{}" }),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const instrumented = appJS.replace(
    /boot\(\);\s*\}\)\(\);\s*$/,
    `globalThis.__planFx = {
      renderLivePlanCard,
      formatPlanElapsed,
      normalizePlanStatus,
      renderSuper,
      extWorking,
      drawLive,
      setSuper(v) { liveEv = { readyState: EventSource.OPEN }; sup = v; },
      setExt(list, cur) { ext = list; extCur = cur; },
      getEl: (s) => $(s),
    };
  })();\n`,
  );
  vm.runInNewContext(instrumented, ctx, { filename: "app-live-plan-test.js" });
  const fx = ctx.__planFx;
  assert(fx && typeof fx.renderLivePlanCard === "function", "Expected renderLivePlanCard helper");

  // 1. formatPlanElapsed
  const baseNow = 1_700_000_000_000;
  assert.equal(fx.formatPlanElapsed(0, baseNow), "", "Invalid startedAt must return empty string");
  assert.equal(fx.formatPlanElapsed(baseNow - 45_000, baseNow), "45s");
  assert.equal(fx.formatPlanElapsed(baseNow - 192_000, baseNow), "3m 12s");
  assert.equal(fx.formatPlanElapsed(baseNow - 3900_000, baseNow), "1h 5m");

  // 2. renderLivePlanCard with empty / invalid plan falls back to ""
  assert.equal(fx.renderLivePlanCard([], "summary", baseNow - 5000, baseNow), "");
  assert.equal(fx.renderLivePlanCard(null, "summary", baseNow - 5000, baseNow), "");

  // 3. renderLivePlanCard renders all 5 normalized statuses + summary + elapsed
  const samplePlan = [
    { title: "Inspect repo", status: "done" },
    { title: "Implement live card", status: "in-progress" },
    { title: "Write tests", status: "pending" },
    { title: "Broken check", status: "error" },
    { title: "Optional step", status: "skipped" },
  ];
  const cardHtml = fx.renderLivePlanCard(samplePlan, "Running go test…", baseNow - 45_000, baseNow);
  assert(cardHtml.includes('class="live-plan-card"'), "Card root class missing");
  assert(cardHtml.includes('class="live-plan-step is-completed"'), "Completed step class missing");
  assert(cardHtml.includes('class="live-plan-step is-in_progress"'), "In-progress step class missing");
  assert(cardHtml.includes('class="live-plan-step is-pending"'), "Pending step class missing");
  assert(cardHtml.includes('class="live-plan-step is-failed"'), "Failed step class missing");
  assert(cardHtml.includes('class="live-plan-step is-skipped"'), "Skipped step class missing");
  assert(cardHtml.includes('class="live-plan-dot"'), "In-progress dot missing");
  assert(cardHtml.includes('class="live-plan-ring"'), "Pending ring missing");
  assert(cardHtml.includes('class="live-plan-svg"'), "Isolated plan SVG class missing");
  assert(cardHtml.includes("Running go test…"), "Summary text missing");
  assert(cardHtml.includes(">45s<"), "Elapsed text missing");

  // 4. Main chat (.collie-live): with plan vs without plan
  fx.setSuper({
    router: {
      alive: true, status: "working", kind: "codex", activity: "正在执行测试…",
      plan: [{ title: "Step 1", status: "completed" }, { title: "Step 2", status: "in_progress" }],
      started_at: Date.now() - 12_000,
    },
    entries: [{ id: "u1", role: "user", text: "帮我跑测试", at: new Date().toISOString() }],
    pending: [], workers: [],
  });
  fx.renderSuper(true);
  const superBox = fx.getEl("#super-thread");
  assert(superBox.innerHTML.includes("collie-live has-plan") && superBox.innerHTML.includes("live-plan-card"), "Main chat must render Live Plan Card when router.plan is present");
  assert(superBox.innerHTML.includes("正在执行测试…"), "Main chat Live Plan Card must preserve router.activity summary");

  fx.setSuper({
    router: { alive: true, status: "working", kind: "codex", activity: "正在思考…" },
    entries: [{ id: "u1", role: "user", text: "帮我跑测试", at: new Date().toISOString() }],
    pending: [], workers: [],
  });
  fx.renderSuper(true);
  assert(superBox.innerHTML.includes("collie-live-pill") && !superBox.innerHTML.includes("live-plan-card"), "Main chat must fall back to .collie-live-pill when router.plan is empty");

  // 5. External sidebar session (extWorking): with plan vs without plan
  fx.setExt([{
    id: "cx-1", live: true, status: "working", kind: "codex",
    plan: [{ title: "Parse logs", status: "in_progress" }],
    tail: "读取日志中…",
    started_at: Date.now() - 8_000,
  }], "cx-1");
  fx.extWorking(false);
  const xWorking = fx.getEl("#x-working");
  assert(!xWorking.hidden && xWorking.className.includes("has-plan") && xWorking.innerHTML.includes("live-plan-card"), "External session must render Live Plan Card when plan is present");
  assert(xWorking.innerHTML.includes("读取日志中…"), "External session Live Plan Card must show tail/summary");

  fx.setExt([{ id: "cx-1", live: true, status: "working", kind: "codex" }], "cx-1");
  fx.extWorking(false);
  assert(!xWorking.hidden && !xWorking.className.includes("has-plan") && !xWorking.innerHTML.includes("live-plan-card") && xWorking.innerHTML.includes("正在生成回复…"), "External session must fall back to single-line working row when plan is empty");

  // 6. Agent detail view (drawLive): with plan vs without plan
  fx.drawLive({
    status: "working",
    plan: [{ title: "Compile binary", status: "completed" }, { title: "Verify hash", status: "in_progress" }],
    tail: "go build ./...",
    started_at: Date.now() - 25_000,
  });
  const liveBox = fx.getEl("#live");
  assert(!liveBox.hidden && liveBox.innerHTML.includes("live-plan-card") && liveBox.innerHTML.includes("go build ./..."), "Agent detail drawLive must render Live Plan Card when plan is present");

  fx.drawLive({ status: "working", tail: "running tests", meta: "12s" });
  assert(!liveBox.hidden && liveBox.innerHTML.includes("live-working") && !liveBox.innerHTML.includes("live-plan-card"), "Agent detail drawLive must fall back to .live-working when plan is empty");

  // 7. CSS classes & SVG isolation check
  const css01 = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  for (const cls of [
    ".live-plan-wrap",
    ".live-plan-card",
    ".live-plan-step.is-completed",
    ".live-plan-step.is-in_progress",
    ".live-plan-step.is-pending",
    ".live-plan-step.is-failed",
    ".live-plan-step.is-skipped",
    ".live-plan-ico svg.live-plan-svg",
    ".working-row.has-plan",
  ]) {
    assert(css01.includes(cls), `Missing Live Plan Card CSS rule: ${cls}`);
  }
}

await runLivePlanCardTests();

// 13. Desktop widescreen right-side split pane (>= 1200px) regression tests
async function runDesktopSplitPaneTests() {
  const docListeners = new Map();
  const winListeners = new Map();
  const openedES = [];
  const makeEl = (id = "") => {
    const classes = new Set();
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
      dataset: {}, style: { setProperty() {} },
      classList: {
        add(...cs) { cs.forEach((c) => classes.add(c)); },
        remove(...cs) { cs.forEach((c) => classes.delete(c)); },
        toggle(c, force) {
          const on = force === undefined ? !classes.has(c) : Boolean(force);
          if (on) classes.add(c); else classes.delete(c);
          return on;
        },
        contains(c) { return classes.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 1000, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
      querySelector(s) {
        if (s === "[data-split-stop]") return getEl(id + ":stop");
        if (s === "[data-split-unfold]") return getEl(id + ":unfold");
        if (s === "[data-head-slot]") return getEl(id + ":slot");
        return getEl(s);
      },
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
  let openDialog = null;

  class MockES {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.closed = false;
      this._listeners = new Map();
      openedES.push(this);
    }
    addEventListener(name, fn) {
      if (!this._listeners.has(name)) this._listeners.set(name, []);
      this._listeners.get(name).push(fn);
    }
    close() { this.closed = true; this.readyState = 2; }
  }

  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: {
      href: "https://hub.example/#/collie",
      origin: "https://hub.example",
      pathname: "/",
      search: "",
      hash: "#/collie",
      hostname: "hub.example",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: MockES,
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) {
      if (!winListeners.has(ev)) winListeners.set(ev, []);
      winListeners.get(ev).push(fn);
    },
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => s === "dialog[open]" ? openDialog : getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u) => {
      const s = String(u);
      if (s.includes("/api/super")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            router: { alive: true, status: "idle", kind: "codex", machine: "mac" },
            entries: [{ id: "e1", role: "user", text: "派活看看", at: new Date().toISOString() }],
            pending: [],
            workers: [
              { name: "w1", kind: "codex", driver: "app-server", machine: "mac", session: "s-w1", status: "working", cwd: "/tmp/p1" },
            ],
          }),
        };
      }
      if (s.includes("/api/external")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            sessions: [
              { id: "cx-s-w1@mac", kind: "codex", machine: "mac", session: "s-w1", title: "Worker W1", cwd: "/tmp/p1", live: true, status: "working", can_send: true, updated: new Date().toISOString() },
            ],
          }),
        };
      }
      if (s.includes("/api/history")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            sessions: [
              { id: "hist-ro", kind: "agy", machine: "mac", session: "s-old", title: "只读历史", cwd: "/tmp/old", ended: new Date().toISOString() },
            ],
          }),
        };
      }
      if (s.includes("/api/transcript")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ messages: [{ kind: "assistant", text: "历史记录" }], earlier: 0 }) };
      }
      if (s.includes("/api/state")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            ok: true,
            machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex", "agy"] }],
            agents: [{ pane_id: "pane-1", name: "p-worker", is_agent: true, kind: "codex", machine: "mac", cwd: "/tmp/p2", status: "working" }],
            shells: [], projects: [], sessions: [], hubs: [], session_meta: {},
          }),
        };
      }
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, models: [], efforts: [], hubs: [] }) };
    },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "route, isSplitOpen, openSplit, closeSplit, expandSplit"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));

  const fireDocClick = (matchMap) => {
    let prevented = false;
    const ev = {
      button: 0, defaultPrevented: false,
      preventDefault() { prevented = true; this.defaultPrevented = true; },
      target: { closest: (sel) => matchMap[sel] || null },
    };
    for (const fn of (docListeners.get("click") || [])) fn(ev);
    return prevented;
  };
  const fireDocKey = (key, extra = {}) => {
    let prevented = false;
    const ev = {
      key, defaultPrevented: false,
      preventDefault() { prevented = true; this.defaultPrevented = true; },
      ...extra,
    };
    for (const fn of (docListeners.get("keydown") || [])) fn(ev);
    return prevented;
  };

  // Preserve left draft & scroll across split open/switch/close
  getEl("#super-input").value = "未发送的主控草稿";
  const superSc = getEl("#super-thread").parentElement;
  superSc.scrollTop = 240;

  // Initially no split auto-opened despite active worker
  assert.equal(ctx.fixture.isSplitOpen(), false, "Active workers must NEVER auto-open split pane");
  assert.equal(getEl(".main").classList.contains("has-split"), false);

  // 1. Widescreen click on #/x/... inside #v-collie opens right split pane without hiding #v-collie
  const preventedExt = fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/x/cx-s-w1%40mac" } });
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(preventedExt, true, "Widescreen click on #/x/... inside #v-collie must be intercepted for split");
  assert.equal(ctx.fixture.isSplitOpen(), true);
  assert.equal(ctx.location.hash, "#/collie", "Main route hash must stay #/collie when docked");
  assert.equal(getEl("#v-collie").hidden, false, "#v-collie must stay visible in split mode");
  assert.equal(getEl("#v-ext").hidden, false, "#v-ext must be visible when docked");
  assert.equal(getEl("#v-ext").classList.contains("is-docked"), true);
  assert.equal(getEl(".main").classList.contains("has-split"), true);
  assert.equal(getEl("#x-split-acts").hidden, false, "Right split header actions must be visible");
  assert.equal(getEl("#x-observer-bar").hidden, false, "Observer bar must be visible by default");
  assert.equal(getEl("#x-composer").hidden, true, "Direct composer must be collapsed by default in observer mode");
  assert.equal(getEl("#super-input").value, "未发送的主控草稿", "Left composer draft must be preserved");
  assert.equal(superSc.scrollTop, 240, "Left scroll position must be preserved");

  // 2. Clicking observer bar unfolds direct composer
  fireDocClick({ "[data-split-unfold]": { dataset: { splitUnfold: "ext" } } });
  assert.equal(getEl("#x-observer-bar").hidden, true, "Observer bar must hide after unfolding");
  assert.equal(getEl("#x-composer").hidden, false, "Direct composer must expand on click");

  // 3. Switching to another agent (#/p/pane-1) replaces right content & re-collapses observer bar
  const extEsCountBefore = openedES.filter((es) => es.url.includes("/api/external/")).length;
  fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/p/pane-1" } });
  await new Promise((r) => setTimeout(r, 20));
  assert(extEsCountBefore >= 1 && openedES.filter((es) => es.url.includes("/api/external/")).every((es) => es.closed), "Previous ext SSE stream must close on switch");
  assert.equal(getEl("#v-ext").hidden, true, "#v-ext must hide when switched to #detail");
  assert.equal(getEl("#detail").hidden, false, "#detail must show when switched to #/p/pane-1");
  assert.equal(getEl("#detail").classList.contains("is-docked"), true);
  assert.equal(getEl("#d-observer-bar").hidden, false, "Observer bar must re-collapse on agent switch");
  assert.equal(getEl("#composer").hidden, true, "#composer must be collapsed by default on agent switch");

  // 4. Read-only history (#/h/hist-ro) hides both composer and observer bar
  fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/h/hist-ro" } });
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(getEl("#v-ext").hidden, false);
  assert.equal(getEl("#x-observer-bar").hidden, true, "Read-only history must not show observer bar");
  assert.equal(getEl("#x-composer").hidden, true, "Read-only history must not show composer");

  // 5. Safe Esc: blocked by open dialog or IME composition; closes split when safe
  openDialog = { open: true };
  fireDocKey("Escape");
  assert.equal(ctx.fixture.isSplitOpen(), true, "Esc must not close split while a modal dialog is open");
  openDialog = null;
  fireDocKey("Escape", { isComposing: true });
  assert.equal(ctx.fixture.isSplitOpen(), true, "Esc must not close split during IME composition");
  fireDocKey("Escape");
  assert.equal(ctx.fixture.isSplitOpen(), false, "Safe Esc must close split pane");
  assert.equal(getEl(".main").classList.contains("has-split"), false);
  assert.equal(getEl("#v-ext").hidden, true);
  assert.equal(getEl("#super-input").value, "未发送的主控草稿", "Left draft must survive closing split");

  // 6. Full-screen expand (全屏展开 ↗) jumps to #/p/pane-1 and exits split
  fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/p/pane-1" } });
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(ctx.fixture.isSplitOpen(), true);
  fireDocClick({ "[data-split-expand]": {} });
  assert.equal(ctx.location.hash, "#/p/pane-1", "Expand must navigate hash to full-screen pane route");
  ctx.fixture.route();
  assert.equal(ctx.fixture.isSplitOpen(), false, "Route transition to #/p/pane-1 must exit split mode");
  assert.equal(getEl(".main").classList.contains("has-split"), false);
  assert.equal(getEl("#v-collie").hidden, true);
  assert.equal(getEl("#detail").hidden, false);
  assert.equal(getEl("#detail").classList.contains("is-docked"), false);
  assert.equal(getEl("#composer").hidden, false);

  // 7. Route leave cleanup (e.g. #/collie with split -> #/eval)
  ctx.location.hash = "#/collie";
  ctx.fixture.route();
  fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/p/pane-1" } });
  assert.equal(ctx.fixture.isSplitOpen(), true);
  ctx.location.hash = "#/eval";
  ctx.fixture.route();
  assert.equal(ctx.fixture.isSplitOpen(), false, "Leaving #/collie to #/eval must exit split");
  assert.equal(getEl(".main").classList.contains("has-split"), false);
  assert.equal(getEl("#detail").hidden, true);

  // 8. Narrow screen (< 1200px) fallback & resize cleanup
  ctx.location.hash = "#/collie";
  ctx.fixture.route();
  fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/p/pane-1" } });
  assert.equal(ctx.fixture.isSplitOpen(), true);
  ctx.innerWidth = 1000;
  for (const fn of (winListeners.get("resize") || [])) fn();
  assert.equal(ctx.fixture.isSplitOpen(), false, "Shrinking window below 1200px must cleanly exit split");
  assert.equal(getEl(".main").classList.contains("has-split"), false);
  assert.equal(getEl("#detail").hidden, true);
  const preventedNarrow = fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/p/pane-1" } });
  assert.equal(preventedNarrow, false, "Below 1200px, clicking agent link must NOT intercept (falls back to full-page route)");

  // 9. Static markup & CSS contract check
  const idxHTML = fs.readFileSync("web/index.html", "utf8");
  for (const needle of ['id="x-split-acts"', 'id="d-split-acts"', 'id="x-observer-bar"', 'id="d-observer-bar"', "旁观模式 · 点此直接插话（将绕过主控）"]) {
    assert(idxHTML.includes(needle), `Missing split markup in web/index.html: ${needle}`);
  }
  const css00 = fs.readFileSync("web/css/00-tokens-layout.css", "utf8");
  assert(css00.includes("@media (min-width: 1200px)") && css00.includes(".main.has-split") && css00.includes(".split-observer-bar"), "Missing widescreen split CSS rules in 00-tokens-layout.css");
}

await runDesktopSplitPaneTests();

async function runLocalOpenTests() {
  const localCalls = [];
  let dlClicks = 0;
  let docClickHandler = null;
  const document = {
    body: { append() {} },
    addEventListener(ev, fn) { if (ev === "click") docClickHandler = fn; },
    createElement: () => ({
      fields: {}, remove() {}, click() { dlClicks++; }, submit() {},
      append(input) { this.fields[input.name] = input.value; },
    }),
  };
  const ctx = { document, window: {}, URL, URLSearchParams };
  vm.runInNewContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx);
  const blocked = new Set(["exe", "bat", "ps1", "js", "lnk"]);
  const ui = ctx.window.CollieArtifacts.initArtifacts({
    $: () => null,
    esc: (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c])),
    tilde: String,
    fmtSize: (n) => `${n} B`,
    toast: (msg) => { throw new Error(msg); },
    routeReq: (url) => ({ url }),
    machineName: (m) => m === "win-local" ? "本机" : "远端",
    getMachinesCount: () => 2,
    resolveMachine: (_p, m) => m,
    findFile: async (p, m) => ({ kind: p.endsWith(".exe") ? "binary" : "office", path: p, machine: m || "remote-node", size: 2048 }),
    isLocalMachine: (m) => m === "win-local",
    isBlockedLocalExec: (p) => blocked.has(String(p).split(".").pop().toLowerCase()),
    openLocalFile: async (p, action) => { localCalls.push([p, action]); return true; },
  });

  const docxPath = "C:\\Users\\26422\\Documents\\报告 v1.docx";
  const exePath = "C:\\Users\\26422\\build\\tool.exe";

  // 1. Local .docx card
  const localDocxHTML = ui.artifactsIn(`见 ${docxPath}`, "", "win-local");
  assert(localDocxHTML.includes('data-art-local-open="'), "Local .docx card must render data-art-local-open");
  assert(localDocxHTML.includes('data-art-local-reveal="'), "Local .docx card must render data-art-local-reveal");
  assert(localDocxHTML.includes('data-art-local="1"'), "Local .docx card must set data-art-local=1");
  assert(!localDocxHTML.includes("data-art-dl="), "Local .docx card must not render data-art-dl");
  docClickHandler({
    preventDefault() {}, stopPropagation() {},
    target: { closest: (sel) => sel === "[data-art-open]" ? { dataset: { artOpen: docxPath, artLocal: "1" }, querySelector: () => null } : null },
  });
  assert.deepEqual(localCalls[0], [docxPath, "open"], "Clicking local .docx card body must call openLocalFile(path, 'open')");
  assert.equal(dlClicks, 0, "Clicking local .docx card body must not trigger download");

  // 2. Local .exe card
  const localExeHTML = ui.artifactsIn(`产物 ${exePath}`, "", "win-local");
  assert(!localExeHTML.includes("data-art-local-open="), "Local .exe card must NOT render data-art-local-open");
  assert(localExeHTML.includes('data-art-local-reveal="'), "Local .exe card must render data-art-local-reveal");
  docClickHandler({
    preventDefault() {}, stopPropagation() {},
    target: { closest: (sel) => sel === "[data-art-open]" ? { dataset: { artOpen: exePath, artLocal: "1" }, querySelector: () => null } : null },
  });
  assert.deepEqual(localCalls[1], [exePath, "reveal"], "Clicking local .exe card body must call openLocalFile(path, 'reveal')");
  assert.equal(dlClicks, 0, "Clicking local .exe card body must not trigger download");

  // 3. Local .docx and .exe renderRichFilePane
  const makeBody = () => ({ innerHTML: "", querySelector: () => null });
  const docxBody = makeBody();
  await ui.renderRichFilePane(docxPath, { kind: "office", path: docxPath, machine: "win-local", size: 2048 }, null, { body: docxBody, pathEl: {} });
  assert(docxBody.innerHTML.includes("用默认应用打开"), "Local .docx binary card must show 用默认应用打开");
  assert(docxBody.innerHTML.includes("在文件夹中显示"), "Local .docx binary card must show 在文件夹中显示");
  assert(/class="btn ghost"[^>]*data-fv-dl-btn/.test(docxBody.innerHTML) && docxBody.innerHTML.includes("下载原件"), "Local .docx binary card must keep secondary 下载原件");

  const exeBody = makeBody();
  await ui.renderRichFilePane(exePath, { kind: "binary", path: exePath, machine: "win-local", size: 4096 }, null, { body: exeBody, pathEl: {} });
  assert(!exeBody.innerHTML.includes("data-fv-local-open"), "Local .exe binary card must NOT show data-fv-local-open");
  assert(/class="btn primary"[^>]*data-fv-local-reveal/.test(exeBody.innerHTML), "Local .exe binary card must show primary 在文件夹中显示");

  // 4. Remote .docx card
  const remoteDocxHTML = ui.artifactsIn(`见 ${docxPath}`, "", "remote-node");
  assert(!remoteDocxHTML.includes("data-art-local-open="), "Remote .docx card must NOT render data-art-local-open");
  assert(!remoteDocxHTML.includes("data-art-local-reveal="), "Remote .docx card must NOT render data-art-local-reveal");
  assert(!remoteDocxHTML.includes("data-art-local="), "Remote .docx card must NOT set data-art-local");
  assert(remoteDocxHTML.includes('data-art-dl="'), "Remote .docx card must keep data-art-dl");
  docClickHandler({
    preventDefault() {}, stopPropagation() {},
    target: { closest: (sel) => sel === "[data-art-open]" ? { dataset: { artOpen: docxPath }, querySelector: () => null } : null },
  });
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(localCalls.length, 2, "Clicking remote .docx card body must NOT call openLocalFile");
  assert.equal(dlClicks, 1, "Clicking remote .docx card body must still trigger download");

  // 5. Verify strict-mode IIFE has zero TDZ for isLocalMachine / isBlockedLocalExec / probeLocalHost and loopback markup exists
  const mainCtx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { href: "http://127.0.0.1:7777/#/collie", origin: "http://127.0.0.1:7777", pathname: "/", search: "", hash: "#/collie", hostname: "127.0.0.1", protocol: "http:", replace(h) { this.hash = h; }, reload() {} },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { static CONNECTING = 0; static OPEN = 1; static CLOSED = 2; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, init) { this.type = t; this.detail = init?.detail; } },
    dispatchEvent() {}, addEventListener() {},
    document: (() => {
      const els = new Map(), dListeners = new Map();
      const mk = (id = "") => {
        const el = {
          id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
          dataset: {}, style: { setProperty() {} },
          classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
          children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260, selectedOptions: [],
          addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
          setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
          getBoundingClientRect: () => ({ left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }),
          querySelector: (s) => get(s), querySelectorAll: () => [], closest: () => null, showModal() {}, close() {},
        };
        el.parentElement = el; el.parentNode = el;
        return el;
      };
      const get = (s) => { if (!els.has(s)) els.set(s, mk(s)); return els.get(s); };
      return {
        hidden: false, title: "Collie", body: mk("body"), documentElement: mk("html"), activeElement: null, hasFocus: () => true,
        getElementById: (id) => get("#" + id), querySelector: (s) => get(s), querySelectorAll: () => [], createElement: (t) => mk(t),
        addEventListener(ev, fn) { if (!dListeners.has(ev)) dListeners.set(ev, []); dListeners.get(ev).push(fn); },
        dispatchEvent(ev) { for (const fn of (dListeners.get(ev.type) || [])) fn(ev); },
      };
    })(),
    fetch: async (u) => {
      const s = String(u);
      if (s === "/_local/info") {
        return { ok: true, status: 200, type: "basic", headers: { get: () => "" }, json: async () => ({ machine_id: "win-1", machine_name: "PC", os: "windows/amd64", can_open: true }) };
      }
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, machines: [{ id: "win-1", name: "PC", os: "windows/amd64", online: true }], agents: [], shells: [], projects: [], sessions: [], hubs: [], entries: [], workers: [], pending: [] }) };
    },
  };
  mainCtx.window = mainCtx; mainCtx.self = mainCtx;
  vm.createContext(mainCtx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), mainCtx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), mainCtx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), mainCtx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), mainCtx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "isLocalMachine, isBlockedLocalExec, probeLocalHost"), mainCtx, { filename: "web/app.js" });
  assert.equal(await mainCtx.fixture.probeLocalHost(true), true);
  assert.equal(mainCtx.fixture.isLocalMachine("win-1"), true);
  assert.equal(mainCtx.fixture.isLocalMachine("win-1!other"), false);
  assert.equal(mainCtx.fixture.isLocalMachine(""), false);
  assert.equal(mainCtx.fixture.isLocalMachine("other"), false);
  assert.equal(mainCtx.fixture.isBlockedLocalExec("C:\\a\\b.EXE?x=1"), true);
  assert.equal(mainCtx.fixture.isBlockedLocalExec("C:\\a\\b.ps1:10:2"), true);
  assert.equal(mainCtx.fixture.isBlockedLocalExec("C:\\a\\report.docx"), false);

  const idxHTML = fs.readFileSync("web/index.html", "utf8");
  for (const id of ["fv-local-open", "fv-local-reveal", "rv-local-open", "rv-local-reveal", "ilb-local-open", "ilb-local-reveal"]) {
    assert(idxHTML.includes(`id="${id}"`), `Missing local open button #${id} in web/index.html`);
  }
}

await runLocalOpenTests();

// 14. Desktop collapsible sidebar rail (persistence, aria state, split-pane synergy)
async function runSidebarCollapseTests() {
  const runInst = async (initialStore = {}) => {
    const ls = new Map(Object.entries(initialStore));
    const elListeners = new Map();
    const docListeners = new Map();
    const attrs = new Map();
    const makeEl = (id = "") => {
      const classes = new Set();
      const el = {
        id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} },
        classList: {
          add(...cs) { cs.forEach((c) => classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, force) {
            const on = force === undefined ? !classes.has(c) : Boolean(force);
            if (on) classes.add(c); else classes.delete(c);
            return on;
          },
          contains(c) { return classes.has(c); },
        },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 1000, clientHeight: 600, offsetWidth: 260,
        selectedOptions: [],
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          if (!elListeners.has(k)) elListeners.set(k, []);
          elListeners.get(k).push(fn);
        },
        removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(`${id}:${k}`, String(v)); },
        getAttribute(k) { return attrs.get(`${id}:${k}`) ?? null; },
        removeAttribute(k) { attrs.delete(`${id}:${k}`); },
        focus() {}, select() {}, click() {}, scrollTo() {},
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
      clearTimeout() {}, setInterval: () => 1, clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
      localStorage: {
        getItem: (k) => ls.has(k) ? ls.get(k) : null,
        setItem: (k, v) => { ls.set(k, String(v)); },
      },
      sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
      location: {
        href: "https://hub.example/#/collie", origin: "https://hub.example",
        pathname: "/", search: "", hash: "#/collie", hostname: "hub.example", protocol: "https:",
        replace(h) { this.hash = h; }, reload() {},
      },
      history: { replaceState() {} },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener() {} close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      dispatchEvent() {}, addEventListener() {},
      document: {
        hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn) {
          if (!docListeners.has(ev)) docListeners.set(ev, []);
          docListeners.get(ev).push(fn);
        },
      },
      fetch: async (u) => {
        const s = String(u);
        if (s.includes("/api/super")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], pending: [], workers: [] }) };
        }
        if (s.includes("/api/state")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, machines: [{ id: "mac", name: "Mac", online: true, agents: ["codex"] }], agents: [{ pane_id: "pane-1", name: "w1", is_agent: true, kind: "codex", machine: "mac", cwd: "/tmp/p", status: "working" }], shells: [], projects: [], sessions: [], hubs: [], session_meta: {} }) };
        }
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, sessions: [], models: [], efforts: [], hubs: [] }) };
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "isSplitOpen, openSplit, closeSplit, toggleSideCollapsed"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 30));
    return { ctx, getEl, elListeners, ls };
  };

  // 1. Default expanded -> click toggle -> collapsed + persisted + aria updated
  const a = await runInst();
  const rootA = a.ctx.document.documentElement;
  const btnA = a.getEl("#side-toggle-btn");
  assert.equal(rootA.dataset.sideCollapsed, undefined, "Sidebar must default to expanded");
  assert.equal(btnA.getAttribute("aria-expanded"), "true");
  assert.equal(btnA.title, "折叠侧边栏");

  // Preserve draft & scroll while toggling sidebar + split pane in combination
  a.getEl("#super-input").value = "侧栏折叠草稿保留";
  const scA = a.getEl("#super-thread").parentElement;
  scA.scrollTop = 180;

  for (const fn of (a.elListeners.get("#side-toggle-btn:click") || [])) fn({ preventDefault() {} });
  assert.equal(rootA.dataset.sideCollapsed, "1", "Clicking toggle must set data-side-collapsed='1'");
  assert.equal(btnA.getAttribute("aria-expanded"), "false");
  assert.equal(btnA.title, "展开侧边栏");
  assert.equal(a.ls.get("collie.sideCollapsed"), "true", "Collapsed state must persist in localStorage");
  assert.equal(a.getEl("#super-input").value, "侧栏折叠草稿保留");
  assert.equal(scA.scrollTop, 180);

  // 2. Open widescreen split pane while collapsed, then expand & collapse sidebar again
  a.ctx.fixture.openSplit({ kind: "pane", id: "pane-1", href: "#/p/pane-1" });
  assert.equal(a.ctx.fixture.isSplitOpen(), true);
  assert.equal(a.getEl(".main").classList.contains("has-split"), true);
  assert.equal(rootA.dataset.sideCollapsed, "1", "Opening split must preserve collapsed sidebar");

  for (const fn of (a.elListeners.get("#side-toggle-btn:click") || [])) fn({ preventDefault() {} });
  assert.equal(rootA.dataset.sideCollapsed, undefined, "Second click must expand sidebar");
  assert.equal(btnA.getAttribute("aria-expanded"), "true");
  assert.equal(a.ls.get("collie.sideCollapsed"), "false");
  assert.equal(a.ctx.fixture.isSplitOpen(), true, "Expanding sidebar must not disturb open split pane");
  assert.equal(a.getEl(".main").classList.contains("has-split"), true);
  assert.equal(a.getEl("#super-input").value, "侧栏折叠草稿保留");
  assert.equal(scA.scrollTop, 180);

  a.ctx.fixture.closeSplit();
  assert.equal(a.ctx.fixture.isSplitOpen(), false);
  assert.equal(a.getEl(".main").classList.contains("has-split"), false);

  // 3. Persisted reload restores collapsed state immediately
  const b = await runInst({ "collie.sideCollapsed": "true" });
  assert.equal(b.ctx.document.documentElement.dataset.sideCollapsed, "1", "Reload must restore collapsed state from collie.sideCollapsed");
  assert.equal(b.getEl("#side-toggle-btn").getAttribute("aria-expanded"), "false");
  assert.equal(b.getEl("#side-toggle-btn").title, "展开侧边栏");

  // 4. First-paint anti-flash script & CSS contract check
  const idxHTML = fs.readFileSync("web/index.html", "utf8");
  assert(idxHTML.includes('g("sideCollapsed") === true') && idxHTML.includes('document.documentElement.dataset.sideCollapsed = "1"'), "index.html must apply data-side-collapsed before first paint");
  assert(idxHTML.includes('id="side-toggle-btn"') && idxHTML.includes('id="nav-collie" href="#/collie" title="和 Collie 对话"'), "index.html must include #side-toggle-btn and #nav-collie tooltip");
  const css00 = fs.readFileSync("web/css/00-tokens-layout.css", "utf8");
  for (const rule of [
    "@media (max-width: 760px) { .side-toggle-btn { display: none; } }",
    "@media (min-width: 761px)",
    ':root[data-side-collapsed="1"] { --side-w: 58px; }',
    ':root[data-side-collapsed="1"] .side-scroll { display: none; }',
    ':root[data-side-collapsed="1"] .local-app { display: none !important; }',
    ':root[data-side-collapsed="1"] .side-dock',
  ]) {
    assert(css00.includes(rule), `Missing collapsed sidebar CSS rule: ${rule}`);
  }
}

await runSidebarCollapseTests();

// 15. Ended & report worker event cards render clickable session links + widescreen split + no false stop button
async function runEndedWorkerReportSplitTests() {
  const docListeners = new Map();
  const makeEl = (id = "") => {
    const classes = new Set();
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
      dataset: {}, style: { setProperty() {} },
      classList: {
        add(...cs) { cs.forEach((c) => classes.add(c)); },
        remove(...cs) { cs.forEach((c) => classes.delete(c)); },
        toggle(c, force) {
          const on = force === undefined ? !classes.has(c) : Boolean(force);
          if (on) classes.add(c); else classes.delete(c);
          return on;
        },
        contains(c) { return classes.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 1000, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
      querySelector(s) {
        if (s === "[data-split-stop]") return getEl(id + ":stop");
        if (s === "[data-split-unfold]") return getEl(id + ":unfold");
        if (s === ".so-text") return getEl(id + ":sotext");
        if (s === "[data-head-slot]") return getEl(id + ":slot");
        return getEl(s);
      },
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

  const t1 = "2026-12-28T06:00:00.000Z";
  const t2 = "2026-12-28T07:00:00.000Z";
  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: {
      href: "https://hub.example/#/collie", origin: "https://hub.example",
      pathname: "/", search: "", hash: "#/collie", hostname: "hub.example", protocol: "https:",
      replace(h) { this.hash = h; }, reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {} close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u) => {
      const s = String(u);
      if (s.includes("/api/super")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            router: { alive: true, status: "idle", kind: "codex", machine: "mac" },
            entries: [
              { id: "u1", role: "user", text: "跑两项检查", at: t1 },
              { id: "ev-spawn", role: "event", tone: "spawn", ref: "w-cx-done", text: "w-cx-done 启动：检查测试", at: t1 },
              { id: "ev-done", role: "event", tone: "done", ref: "w-cx-done", text: "w-cx-done 回报：测试全部通过", at: t1 },
              { id: "ev-err", role: "event", tone: "error", ref: "w-agy-done", text: "w-agy-done 异常：超时退出", at: t2 },
              { id: "c1", role: "collie", text: "已完成汇总。", re: { worker: "w-cx-done", who: "w-cx-done", text: "测试全部通过" }, at: t2 },
            ],
            pending: [],
            workers: [
              { name: "w-cx-done", driver: "app-server", kind: "codex", machine: "mac", session: "s-cx-1", cwd: "/tmp/cx", task: "检查测试", status: "gone", ended: true, created_at: t1, ended_at: t1 },
              { name: "w-cx-done", driver: "app-server", kind: "codex", machine: "mac", session: "s-cx-2", cwd: "/tmp/cx", task: "第二次检查", status: "gone", ended: true, created_at: t2, ended_at: t2 },
              { name: "w-agy-done", driver: "acp", kind: "agy", machine: "mac", session: "s-agy-1", cwd: "/tmp/agy", task: "页面核验", status: "gone", ended: true, created_at: t2, ended_at: t2 },
            ],
          }),
        };
      }
      if (s.includes("/api/external")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            sessions: [
              { id: "cx-s-cx-1@mac", kind: "codex", machine: "mac", session: "s-cx-1", title: "已结束 Codex 助手", cwd: "/tmp/cx", live: false, status: "idle", can_send: true, updated: t1 },
            ],
          }),
        };
      }
      if (s.includes("/api/history")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ sessions: [] }) };
      }
      if (s.includes("/api/state")) {
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            ok: true,
            machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex", "agy"] }],
            agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {},
          }),
        };
      }
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, models: [], efforts: [], hubs: [] }) };
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "workerHref, isWorker, isSplitOpen"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));

  // 1. isWorker stays active-only while workerHref resolves ended structured workers (including timestamp matching)
  assert.equal(ctx.fixture.isWorker("w-cx-done"), false, "isWorker must remain false for ended workers");
  assert.equal(ctx.fixture.isWorker("w-agy-done"), false);
  assert.equal(ctx.fixture.workerHref("w-cx-done", t1), "#/x/cx-s-cx-1%40mac", "workerHref(name, t1) must match earlier ended worker session");
  assert.equal(ctx.fixture.workerHref("w-cx-done", t2), "#/x/cx-s-cx-2%40mac", "workerHref(name, t2) must match later ended worker session");
  assert.equal(ctx.fixture.workerHref("w-agy-done", t2), "#/x/ag-cli-s-agy-1%40mac", "workerHref must resolve ended ACP agy worker to #/x/ag-cli-...");

  // 2. Super thread renders clickable session links on spawn(ended), report(done), error(ended), and quote
  const html = getEl("#super-thread").innerHTML;
  assert(html.includes('href="#/x/cx-s-cx-1%40mac"'), "Ended codex spawn/report/quote must render #/x/cx-s-cx-1@mac link");
  assert(html.includes('href="#/x/ag-cli-s-agy-1%40mac"'), "Ended agy error event must render #/x/ag-cli-s-agy-1@mac link");
  assert(html.includes("会话 →"), "Ended worker event cards must display 会话 → action link");

  // 3. Widescreen click on ended continuable codex report opens right split pane with NO stop button & ended observer text
  const fireDocClick = (matchMap) => {
    let prevented = false;
    const ev = {
      button: 0, defaultPrevented: false,
      preventDefault() { prevented = true; this.defaultPrevented = true; },
      target: { closest: (sel) => matchMap[sel] || null },
    };
    for (const fn of (docListeners.get("click") || [])) fn(ev);
    return prevented;
  };
  const intercepted = fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/x/cx-s-cx-1%40mac" } });
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(intercepted, true, "Widescreen click on ended report session link must open right split pane");
  assert.equal(ctx.fixture.isSplitOpen(), true);
  assert.equal(getEl("#v-collie").hidden, false);
  assert.equal(getEl("#v-ext").hidden, false);
  assert.equal(getEl("#x-observer-bar:stop").hidden, true, "Ended session must NEVER show stop button in observer bar");
  assert.equal(getEl("#x-observer-bar").hidden, false, "Continuable ended session must show collapsed observer bar");
  assert.equal(getEl("#x-composer").hidden, true, "Continuable ended session composer must stay collapsed until clicked");
  assert.equal(getEl("#x-observer-bar:sotext").textContent, "会话已结束 · 点此展开继续对话");

  // 4. Widescreen click on ended agy worker NOT listed in /api/external still renders clean header & hides stop/composer
  fireDocClick({ '#v-collie a[href^="#/"]': { getAttribute: () => "#/x/ag-cli-s-agy-1%40mac" } });
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(getEl("#x-name").textContent, "w-agy-done", "Fallback header must show ended worker name");
  assert.equal(getEl("#x-status").textContent, "已结束", "Fallback header must show 已结束 status");
  assert.equal(getEl("#x-observer-bar:stop").hidden, true, "Ended worker not in ext must hide stop button");
  assert.equal(getEl("#x-observer-bar").hidden, true);
  assert.equal(getEl("#x-composer").hidden, true);
}

await runEndedWorkerReportSplitTests();

// 16. Notebook silent background refresh + task archive + collapsible sidebar projects group
async function runNotebookPolishAndProjectsCollapseTests() {
  const runInst = async (initialStore = {}, { failWrite = false } = {}) => {
    const ls = new Map(Object.entries(initialStore));
    const elListeners = new Map();
    const attrs = new Map();
    const apiCalls = [];
    let resolveNotebookRefresh = null;
    let notebookFetchCount = 0;
    const makeEl = (id = "") => {
      const classes = new Set();
      const el = {
        id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} },
        classList: {
          add(...cs) { cs.forEach((c) => classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, force) {
            const on = force === undefined ? !classes.has(c) : Boolean(force);
            if (on) classes.add(c); else classes.delete(c);
            return on;
          },
          contains(c) { return classes.has(c); },
        },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 1000, clientHeight: 600, offsetWidth: 260,
        selectedOptions: [],
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          if (!elListeners.has(k)) elListeners.set(k, []);
          elListeners.get(k).push(fn);
        },
        removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(`${id}:${k}`, String(v)); },
        getAttribute(k) { return attrs.get(`${id}:${k}`) ?? null; },
        removeAttribute(k) { attrs.delete(`${id}:${k}`); },
        focus() {}, select() {}, click() {}, scrollTo() {},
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
      confirm: () => true,
      setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
      clearTimeout() {}, setInterval: () => 1, clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
      localStorage: {
        getItem: (k) => ls.has(k) ? ls.get(k) : null,
        setItem: (k, v) => { ls.set(k, String(v)); },
      },
      sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
      location: {
        href: "https://hub.example/#/collie", origin: "https://hub.example",
        pathname: "/", search: "", hash: "#/collie", hostname: "hub.example", protocol: "https:",
        replace(h) { this.hash = h; }, reload() {},
      },
      history: { replaceState() {} },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener() {} close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      dispatchEvent() {}, addEventListener() {},
      document: {
        hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener() {},
      },
      fetch: async (u, init = {}) => {
        const s = String(u);
        const method = init?.method || "GET";
        const body = init?.body ? JSON.parse(init.body) : null;
        apiCalls.push({ method, url: s, body });
        if (s.includes("/api/super/notebook")) {
          notebookFetchCount++;
          const payload = {
            date: "2026-12-28",
            active: {
              pending: [],
              workers: [],
              tasks: [{ path: "memory/tasks/long-run.md", title: "长期验收任务", done: 2, total: 3, steps: [{ status: "active", text: "收口验证" }] }],
            },
            today_deliverables: [],
            older_deliverables: [],
            older_total: 0,
          };
          if (notebookFetchCount === 2) {
            return new Promise((resolve) => {
              resolveNotebookRefresh = () => resolve({ ok: true, status: 200, headers: { get: () => "" }, json: async () => payload });
            });
          }
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => payload };
        }
        if (s.includes("/api/super/memory?file=")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ file: { path: "memory/tasks/long-run.md", text: "# 长期验收任务\n- [x] 步骤1\n" } }) };
        }
        if (s === "/api/super/memory" && method === "POST") {
          if (failWrite) return { ok: false, status: 500, statusText: "Internal Server Error", headers: { get: () => "" }, json: async () => ({ error: "disk full" }) };
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
        }
        if (s === "/api/super/memory/delete" && method === "POST") {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
        }
        if (s.includes("/api/super")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], pending: [], workers: [] }) };
        }
        if (s.includes("/api/state")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, machines: [{ id: "mac", name: "Mac", online: true, agents: ["codex"] }], agents: [], shells: [], projects: [{ id: "p1", name: "Collie", machine: "mac", cwd: "/tmp/collie", kind: "codex" }], sessions: [], hubs: [], session_meta: {} }) };
        }
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, sessions: [], models: [], efforts: [], hubs: [] }) };
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "toggleNotebookPop, notebookPopHTML, loadNotebook, archiveNotebookTask, toggleProjectsCollapsed"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 40));
    return { ctx, getEl, elListeners, ls, apiCalls, finishRefresh: () => resolveNotebookRefresh?.() };
  };

  // 1. Cached notebook background refresh must NOT show block "loading" placeholder above active tasks
  const a = await runInst();
  a.ctx.fixture.toggleNotebookPop(true);
  // Second fetch (background refresh) is now in-flight while nbLoaded === true
  const midHTML = a.ctx.fixture.notebookPopHTML();
  assert(!midHTML.includes('data-read-state="loading"'), "Background refresh with cached notebook must NOT render block loading placeholder");
  assert(midHTML.includes("长期验收任务"), "Cached task must stay visible during background refresh");
  assert(midHTML.includes("nb-sync-dot"), "Background refresh may show non-layout-shifting inline sync dot");
  assert(midHTML.includes('data-nb-task-archive="memory/tasks/long-run.md"') && midHTML.includes('title="归档关闭任务"'), "Task card must include archive button");
  a.finishRefresh();
  await new Promise((r) => setTimeout(r, 20));

  // 2. Clicking archive button writes tasks/done/<name> THEN deletes tasks/<name> without triggering preview
  let stopped = false;
  const fakeArchBtn = { dataset: { nbTaskArchive: "memory/tasks/long-run.md", nbTaskTitle: "长期验收任务" }, disabled: false };
  for (const fn of (a.elListeners.get("#notebook-pop:click") || [])) {
    await fn({
      preventDefault() {},
      stopPropagation() { stopped = true; },
      target: { closest: (sel) => sel === "[data-nb-task-archive]" ? fakeArchBtn : (sel === "[data-nb-task-path]" ? { dataset: { nbTaskPath: "memory/tasks/long-run.md" } } : null) },
    });
  }
  assert.equal(stopped, true, "Archive click must stopPropagation so task preview is not triggered");
  const saveCall = a.apiCalls.find((c) => c.url === "/api/super/memory" && c.method === "POST");
  const delCall = a.apiCalls.find((c) => c.url === "/api/super/memory/delete" && c.method === "POST");
  assert(saveCall && saveCall.body.path === "tasks/done/long-run.md" && saveCall.body.text.includes("长期验收任务"), "Archive must save content to tasks/done/long-run.md");
  assert(delCall && delCall.body.path === "tasks/long-run.md", "Archive must delete original tasks/long-run.md after saving done file");
  assert(a.apiCalls.indexOf(saveCall) < a.apiCalls.indexOf(delCall), "Write to tasks/done/ must happen BEFORE delete of tasks/");
  assert(!a.getEl("#notebook-pop").innerHTML.includes("长期验收任务"), "Archived task must be removed from active list immediately");

  // 3. If writing tasks/done/ fails, original tasks/<name> must NOT be deleted
  const failInst = await runInst({}, { failWrite: true });
  const okFail = await failInst.ctx.fixture.archiveNotebookTask("memory/tasks/long-run.md", "长期验收任务");
  assert.equal(okFail, false);
  assert(!failInst.apiCalls.some((c) => c.url === "/api/super/memory/delete"), "Failed write to tasks/done/ must NEVER delete original task file");

  // 4. Collapsible sidebar projects group (#project-group / #btn-toggle-projects + localStorage persistence)
  const grpA = a.getEl("#project-group"), listA = a.getEl("#project-list"), btnA = a.getEl("#btn-toggle-projects");
  assert.equal(listA.hidden, false, "Projects list defaults to expanded");
  assert.equal(btnA.getAttribute("aria-expanded"), "true");
  for (const fn of (a.elListeners.get("#btn-toggle-projects:click") || [])) fn({ preventDefault() {} });
  assert.equal(listA.hidden, true, "Clicking projects toggle must collapse #project-list");
  assert.equal(grpA.classList.contains("is-collapsed"), true);
  assert.equal(btnA.getAttribute("aria-expanded"), "false");
  assert.equal(btnA.title, "展开项目列表");
  assert.equal(a.ls.get("collie.projectsCollapsed"), "true");
  for (const fn of (a.elListeners.get("#btn-toggle-projects:click") || [])) fn({ preventDefault() {} });
  assert.equal(listA.hidden, false, "Second click must expand #project-list");
  assert.equal(btnA.getAttribute("aria-expanded"), "true");
  assert.equal(a.ls.get("collie.projectsCollapsed"), "false");

  const persisted = await runInst({ "collie.projectsCollapsed": "true" });
  assert.equal(persisted.getEl("#project-list").hidden, true, "Reload must restore collapsed projects group from collie.projectsCollapsed");
  assert.equal(persisted.getEl("#btn-toggle-projects").getAttribute("aria-expanded"), "false");
}

await runNotebookPolishAndProjectsCollapseTests();

// 17. Compact header/composer layout relocation + account-based quota deduplication
async function runLayoutRelocationAndQuotaDedupTests() {
  const idxHTML = fs.readFileSync("web/index.html", "utf8");
  const sideHeadMatch = /<header class="side-head">([\s\S]*?)<\/header>/.exec(idxHTML);
  assert(sideHeadMatch && sideHeadMatch[1].includes('id="nav-devices"') && sideHeadMatch[1].includes('id="fleet-status"') && sideHeadMatch[1].includes('id="side-toggle-btn"'), "#nav-devices must live inside .side-head beside Collie brand and #side-toggle-btn");

  const topToolsMatch = /<div class="top-tools" id="top-tools">([\s\S]*?)<\/div>/.exec(idxHTML);
  assert(topToolsMatch && !topToolsMatch[1].includes('id="nav-devices"'), "#top-tools must no longer contain #nav-devices");
  assert(topToolsMatch[1].includes('id="quota-btn"') && topToolsMatch[1].includes('class="icon-btn head-quota-btn"') && topToolsMatch[1].includes('id="quota-dot"') && topToolsMatch[1].includes('id="theme-btn"'),
    "#top-tools must contain #quota-btn (.icon-btn.head-quota-btn + #quota-dot) and #theme-btn");
  assert.match(topToolsMatch[1], /id="quota-btn"[\s\S]*?<\/button>\s*<button[^>]*id="theme-btn"/,
    "#quota-btn must sit immediately left of #theme-btn inside #top-tools");

  const superStageMatch = /<div class="super-stage">([\s\S]*?)<div class="viewer chatbg">/.exec(idxHTML);
  assert(superStageMatch && superStageMatch[1].includes('class="stage-floats"'), ".super-stage must contain .stage-floats above .viewer.chatbg");
  assert(superStageMatch[1].includes('id="notebook-btn"') && superStageMatch[1].includes('class="nb-float stage-float"') && superStageMatch[1].includes('id="notebook-dot"') && superStageMatch[1].includes('<span class="sf-label">小本本</span>'), "#notebook-btn must float inside .stage-floats with .sf-label and #notebook-dot");
  assert(!superStageMatch[1].includes('id="quota-btn"') && !superStageMatch[1].includes('id="quota-dot"') && !superStageMatch[1].includes("quota-float"),
    ".stage-floats must only keep #notebook-btn and no longer contain #quota-btn or #quota-dot");
  const tokensCss = fs.readFileSync("web/css/00-tokens-layout.css", "utf8");
  assert(tokensCss.includes("#quota-btn.active") && tokensCss.includes(".head-quota-btn .hq-dot"),
    "00-tokens-layout.css must define #quota-btn.active and .head-quota-btn .hq-dot");
  const quotaPopCss = fs.readFileSync("web/css/04-brain-trajectory-quota.css", "utf8");
  assert.match(quotaPopCss, /\.quota-pop\s*\{[^}]*transform-origin:\s*top right;/, ".quota-pop must set transform-origin: top right");
  const panels = fs.readFileSync("web/css/02-panels-overlays.css", "utf8");
  assert.match(panels, /\.stage-floats\s*\{[^}]*position:\s*absolute;[^}]*top:\s*12px;[^}]*left:\s*16px;[^}]*flex-direction:\s*column;[^}]*gap:\s*6px;/, ".stage-floats must stack vertically top-left with 6px gap");
  assert.doesNotMatch(panels, /\.nb-float\s*\{[^}]*\bright:/, "Mobile must not re-anchor floating buttons on the right");
  const mobilePanelsMatch = /@media\s*\(max-width:\s*760px\)\s*\{\s*(\.stage-floats\s*\{[\s\S]*?)\.nb-backdrop\s*\{/.exec(panels);
  assert(mobilePanelsMatch && /\.nb-float\s*\{[^}]*width:\s*30px;\s*height:\s*30px;\s*padding:\s*0;/.test(mobilePanelsMatch[1]), "Mobile <=760px must collapse .nb-float buttons to 30x30 icon-only");
  assert(mobilePanelsMatch[1].includes(".nb-float .sf-label { display: none; }"), "Mobile <=760px must hide .sf-label text on top-left float buttons");
  assert(!/@media\s*\(max-width:\s*420px\)\s*\{\s*\.nb-float\s*\{\s*padding:\s*0\s*8px;/.test(panels), "Narrow phone media query must not re-add horizontal padding to icon-only .nb-float");

  const cbarMatch = /<form class="composer" id="super-composer">[\s\S]*?<div class="cbar">([\s\S]*?)<\/div>\s*<\/div>/.exec(idxHTML);
  assert(cbarMatch && !cbarMatch[1].includes('id="quota-btn"') && !cbarMatch[1].includes('id="quota-dot"'), "#quota-btn and #quota-dot must be removed from #super-composer .cbar");

  // Account-based quota deduplication & compact downward popover positioning
  const qCtx = {
    window: {}, document: { addEventListener() {}, activeElement: null },
    innerWidth: 1440, innerHeight: 900, addEventListener() {},
  };
  qCtx.window = qCtx;
  vm.createContext(qCtx);
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), qCtx, { filename: "web/quota.js" });
  const { aggregateQuotaAccounts, sameQuotaAccount, initQuotaUI } = qCtx.window.CollieQuota;

  const resetA = "2027-01-03T12:00:00.000Z";
  const resetAJitter = "2027-01-03T12:00:03.000Z"; // 3s jitter <= 5s
  const resetB = "2027-01-20T00:00:00.000Z";
  const resetC = "2026-12-28T20:00:00.000Z";
  const machines = [
    {
      id: "hub", name: "Hub", os: "linux/amd64", online: true,
      agents: [
        {
          kind: "agy", provider: "Google", plan: "Pro", status: "ok", stale: true,
          scope: { account: "salted-hub-aaa" },
          updated_at: "2026-12-28T07:00:00.000Z",
          buckets: [{ id: "g", label: "Gemini · 每周额度", remaining_pct: 70, resets_at: resetA }],
        },
        {
          kind: "codex", provider: "OpenAI", plan: "Free", status: "ok",
          scope: { account: "salted-hub-free" },
          buckets: [{ id: "m", label: "30天额度", remaining_pct: 90, resets_at: resetB }],
        },
        {
          kind: "agy", provider: "Google", plan: "Pro", status: "error", note: "临时探测失败",
        },
      ],
    },
    {
      id: "wlc", name: "Win", os: "windows/amd64", online: true,
      agents: [
        {
          kind: "agy", provider: "Google", plan: "Pro", status: "ok", stale: false,
          scope: { account: "salted-win-zzz" }, // different random salt, same resets_at within 3s
          updated_at: "2026-12-28T07:10:00.000Z",
          buckets: [{ id: "g", label: "Gemini · 每周额度", remaining_pct: 84, resets_at: resetAJitter }],
        },
        {
          kind: "codex", provider: "OpenAI", plan: "Plus", status: "ok",
          scope: { account: "salted-win-plus" },
          buckets: [{ id: "w", label: "5h / 每周额度", remaining_pct: 62, resets_at: resetC }],
        },
        {
          kind: "codex", provider: "OpenAI", plan: "", status: "unauthed", note: "未登录",
        },
      ],
    },
  ];

  const cards = aggregateQuotaAccounts(machines);
  // Expect 5 cards: 1 merged agy Pro (Hub + Win), 1 Hub codex Free, 1 Win codex Plus, 1 Hub error, 1 Win unauthed
  assert.equal(cards.length, 5, "Expected 1 merged same-account card + 2 distinct plan cards + 2 isolated abnormal cards");
  const mergedAgy = cards.find((c) => c.mergeable && c.agent.kind === "agy");
  assert(mergedAgy, "Merged agy Pro card must exist");
  assert.deepEqual([...mergedAgy.machines.map((m) => m.name)], ["Hub", "Win"], "Same Google agy account across Hub & Win must merge machines");
  assert.equal(mergedAgy.agent.buckets[0].remaining_pct, 84, "Merged card must prefer freshest non-stale bucket data (84% from Win)");

  const codexCards = cards.filter((c) => c.mergeable && c.agent.kind === "codex");
  assert.equal(codexCards.length, 2, "Hub Codex Free and Win Codex Plus must stay separate account cards");
  const abnormalCards = cards.filter((c) => !c.mergeable);
  assert.equal(abnormalCards.length, 2, "error and unauthed entries must stay isolated and never merge with healthy accounts");

  const alice = { ...machines[0].agents[0], account_label: "  Alice+work@Example.org " };
  const otherWindow = { ...machines[1].agents[0], account_label: "alice+work@example.org", buckets: [] };
  const bob = { ...alice, account_label: "bob@example.org" };
  assert(sameQuotaAccount(alice, otherWindow), "Label wins over different scope and missing windows");
  assert(!sameQuotaAccount(alice, bob), "Matching scope and windows cannot override different emails");
  for (const change of [{ kind: "codex" }, { provider: "other" }, { plan: "Free" }, { status: "error" }]) {
    assert(!sameQuotaAccount(alice, { ...alice, ...change }), "Label must respect provider, kind, plan and status");
  }
  const legacy = { ...machines[1].agents[0], account_label: " " };
  const group = (...agents) => aggregateQuotaAccounts(agents.map((agent, i) => ({ id: String(i), online: true, agents: [agent] })));
  for (const mixed of [[legacy, alice, bob], [alice, legacy, bob], [bob, alice, legacy]]) {
    assert.equal(group(...mixed).length, 3, "Ambiguous legacy snapshot must not join either named account");
  }
  const mixed = group(legacy, alice, otherWindow);
  assert.equal(mixed.length, 1, "Legacy reset match should work alongside a precise label match");
  assert.equal(mixed[0].label, "Alice+work@Example.org", "Newer legacy data must not erase account identity");
  assert.equal(mixed[0].agent, legacy, "Freshest rich usage should still win");
  const drift = { ...legacy, buckets: [{ ...legacy.buckets[0], resets_at: "2027-01-03T12:00:06.000Z" }] };
  assert.equal(group(alice, legacy, drift).length, 2, "Legacy jitter must not extend a named account's match window");

  // Verify rendered popover anchors downward and right-aligned under top-right #quota-btn, stays compact, and preserves escaped labels
  machines[0].agents[0] = alice;
  const longLabel = "a".repeat(60) + "@example.org";
  machines[1].agents[1].account_label = longLabel;
  machines[0].agents[1].account_label = '"><img src=x>';
  let btnRect = { left: 1320, right: 1352, top: 14, bottom: 46, width: 32, height: 32 };
  let openedCount = 0;
  const mk = (id) => ({
    id, hidden: id === "#quota-pop" || id === "#quota-dot", innerHTML: "", title: "", className: "",
    style: {}, classList: { toggle() {} }, setAttribute() {}, addEventListener() {},
    getBoundingClientRect: () => btnRect,
  });
  const qEls = { "#quota-btn": mk("#quota-btn"), "#quota-dot": mk("#quota-dot"), "#quota-pop": mk("#quota-pop") };
  let resolveSlowFetch;
  let quotaPayload = { machines, updated_at: "2026-12-28T07:12:00.000Z" };
  let slowMode = false;
  const ui = initQuotaUI({
    $: (s) => qEls[s] || null,
    api: () => slowMode ? new Promise((res) => { resolveSlowFetch = res; }) : Promise.resolve(quotaPayload),
    toast() {}, esc: (s) => String(s).replaceAll('"', "&quot;").replaceAll("<", "&lt;").replaceAll(">", "&gt;"),
    hhmm: () => "15:12", osGlyph: () => "", GLYPHS: { agy: "", codex: "", agent: "" },
    AGENT_LABEL: { agy: "Antigravity", codex: "Codex" },
    getHubs: () => [], tagged: (x) => x,
    quotaTarget: () => ({ machine: "wlc", kind: "agy", model: "gemini" }),
    modelsFor: async () => ({}),
    onOpen: () => { openedCount++; },
  });
  await ui.loadQuotas(false);
  ui.toggleQuotaPop(true);
  assert.equal(openedCount, 1, "Opening #quota-pop must invoke onOpen to close sibling popovers");
  assert.equal(qEls["#quota-pop"].style.bottom, "auto", "Top-right quota popover must anchor downward (bottom: auto)");
  assert.equal(qEls["#quota-pop"].style.top, "54px", "Top-right quota popover must open 8px below #quota-btn");
  assert.equal(qEls["#quota-pop"].style.left, "auto", "Top-right quota popover must use right alignment");
  assert.equal(qEls["#quota-pop"].style.right, "88px", "Desktop quota popover must right-align to #quota-btn");
  const html = qEls["#quota-pop"].innerHTML;
  assert(html.includes("全部(5)") && html.includes(">Hub</button>") && html.includes(">Win</button>") && html.includes('id="qp-refresh-btn"'), "Compact single-line header must show 用量 + 全部(5) + Hub + Win + icon refresh button");
  assert(!html.includes("按账号自动去重汇总（多台电脑共用同一账号合并显示）"), "Verbose header subtitle must be removed");
  assert(!html.includes("正在刷新…"), "Header must not show verbose refreshing text");
  assert.equal((html.match(/class="qp-account-label"/g) || []).length, 3, "Omit empty labels");
  for (const label of ["Alice+work@Example.org", longLabel, "&quot;&gt;&lt;img src=x&gt;"]) {
    assert(html.includes(`<span class="qp-account-label" title="${label}">${label}</span>`), "Expected single-line escaped label and tooltip");
  }
  assert(!html.includes("<img") && !html.includes("salted-"), "Do not render markup or internal account scopes");
  assert(!/class="qp-m-chip[^"]*"[^>]*><span class="conn/.test(html), ".qp-m-chip must not render redundant conn dot");
  assert(html.includes(">30天</span>") && html.includes(">5h/周</span>"), "Codex window labels must be compacted");
  assert(!/class="qp-b-pct[^"]*">剩余 /.test(html) && !/class="qp-b-reset">[^<]*后重置/.test(html), "Compact bucket rows must omit '剩余' and '后重置' modifiers");

  // Verify loading state spins refresh button without rendering verbose "正在刷新…" text
  slowMode = true;
  const pendingLoad = ui.loadQuotas(true);
  assert(qEls["#quota-pop"].innerHTML.includes("qp-refresh spinning") && !qEls["#quota-pop"].innerHTML.includes("正在刷新…"), "Refreshing must spin icon without verbose text");
  resolveSlowFetch(quotaPayload);
  await pendingLoad;
  slowMode = false;

  // Desktop overflow clamping near right and left edges
  btnRect = { left: 1406, right: 1438, top: 14, bottom: 46, width: 32, height: 32 };
  ui.toggleQuotaPop(false);
  ui.toggleQuotaPop(true);
  assert.equal(qEls["#quota-pop"].style.right, "12px", "Desktop quota popover must clamp right edge to 12px");
  btnRect = { left: 10, right: 42, top: 14, bottom: 46, width: 32, height: 32 };
  ui.toggleQuotaPop(false);
  ui.toggleQuotaPop(true);
  assert.equal(qEls["#quota-pop"].style.right, "1036px", "Desktop quota popover must clamp left edge to 12px");

  // Mobile <=760px downward right-clamped positioning
  qCtx.innerWidth = 390;
  qCtx.innerHeight = 844;
  btnRect = { left: 294, right: 320, top: 8, bottom: 34, width: 26, height: 26 };
  qCtx.window.dispatchEvent?.();
  ui.toggleQuotaPop(false);
  ui.toggleQuotaPop(true);
  assert.equal(qEls["#quota-pop"].style.left, "auto", "Mobile quota popover must align from right");
  assert.equal(qEls["#quota-pop"].style.right, "10px", "Mobile quota popover must clamp right edge to 10px");
  assert.equal(qEls["#quota-pop"].style.top, "42px", "Mobile quota popover must open below icon button");
  assert.equal(qEls["#quota-pop"].style.bottom, "auto", "Mobile quota popover must anchor downward");

  // 3-bucket Antigravity card + Codex model without note (model must not waste standalone .qp-note row)
  const eta3h24m = new Date(Date.now() + (3 * 60 + 23) * 60000 + 30000).toISOString();
  quotaPayload = {
    updated_at: "2026-12-29T08:00:00.000Z",
    machines: [{
      id: "hub", name: "Hub", os: "linux/amd64", online: true,
      agents: [
        {
          kind: "agy", provider: "Google", plan: "Pro", status: "ok",
          account_label: "dev@example.org",
          buckets: [
            { id: "g5", label: "Gemini · 5 小时窗口", remaining_pct: 16, resets_at: eta3h24m },
            { id: "gw", label: "Gemini · 每周额度", remaining_pct: 79, resets_at: resetA },
            { id: "cw", label: "Claude / GPT · 每周额度", remaining_pct: 42, resets_at: resetB },
          ],
        },
        {
          kind: "codex", provider: "OpenAI", plan: "Free", status: "ok",
          model: "gpt-5.4",
          account_label: "free@example.org",
          buckets: [{ id: "m", label: "30天额度", remaining_pct: 90, resets_at: resetB }],
        },
      ],
    }],
  };
  await ui.loadQuotas(false);
  const denseHtml = qEls["#quota-pop"].innerHTML;
  assert(denseHtml.includes(">Gemini 5h</span>") && denseHtml.includes(">Gemini 周</span>") && denseHtml.includes(">Claude/GPT</span>"), "3-bucket Antigravity labels must compact cleanly");
  assert(denseHtml.includes(">16%</span>") && denseHtml.includes(">3h24m</span>"), "Bucket row must render compact pct and short ETA");
  assert(denseHtml.includes("Gemini · 5 小时窗口") && denseHtml.includes("剩余 16%") && denseHtml.includes("后重置"), "Full Chinese explanation must remain in title tooltip");
  assert(!denseHtml.includes('class="qp-note"') && denseHtml.includes("模型 gpt-5.4"), "a.model without a.note must move to head title instead of standalone .qp-note row");

  // CSS contract: no per-card internal clipping/max-height, single-line grid bucket row, compact 5px track
  const quotaCss = fs.readFileSync("web/css/04-brain-trajectory-quota.css", "utf8");
  const acctRule = /\.qp-account\s*\{([^}]+)\}/.exec(quotaCss)?.[1] || "";
  assert(acctRule.includes("overflow: visible") && !acctRule.includes("max-height") && !acctRule.includes("overflow: hidden"), ".qp-account must not clip or scroll internally");
  assert(/\.qp-bucket\s*\{[^}]*display:\s*grid;/.test(quotaCss), ".qp-bucket must use single-line grid layout");
  assert(/\.qp-track\s*\{[^}]*height:\s*5px;/.test(quotaCss), ".qp-track must use compact 5px height");
}

await runLayoutRelocationAndQuotaDedupTests();

// 18. Composer send-hint removal, --opt inline textarea, flat live status rows, and header #crew / #crew-pop
async function runHeaderCrewAndInlineTextareaPolishTests() {
  const idxHTML = fs.readFileSync("web/index.html", "utf8");
  const cssAll = fs.readdirSync("web/css").filter((f) => f.endsWith(".css")).sort()
    .map((f) => fs.readFileSync("web/css/" + f, "utf8")).join("\n");
  const js04 = fs.readFileSync("web/js/04-sessions-quota-devices.js", "utf8");

  // Item 1: Remove send-hint text across markup, JS, and CSS while keeping icon-only quota + send button
  assert(!idxHTML.includes("super-send-hint") && !idxHTML.includes("send-hint"), "web/index.html must not contain #super-send-hint or .send-hint");
  assert(!js04.includes("super-send-hint"), "04-sessions-quota-devices.js must not reference #super-send-hint");
  assert(!cssAll.includes(".send-hint"), "CSS must not retain .send-hint rules");
  const cbarMatch = /<form class="composer" id="super-composer">[\s\S]*?<div class="cbar">([\s\S]*?)<\/div>\s*<\/div>/.exec(idxHTML);
  assert(cbarMatch, "Missing #super-composer .cbar");
  const afterSpacer = cbarMatch[1].split('<span class="spacer"></span>')[1] || "";
  assert(!afterSpacer.includes('id="quota-btn"') && afterSpacer.includes('id="super-send"') && !afterSpacer.includes("send-hint"), "Bottom-right of #super-composer .cbar must only keep #super-send");

  // Item 2 CSS checks: fixed/full-width auto-wrapping textarea
  const inlineRule = cssAll.match(/\.reply-inline\s*\{[^}]+\}/)?.[0] || "";
  const riInputRule = cssAll.match(/\.reply-inline\s+\.ri-input\s*\{[^}]+\}/)?.[0] || "";
  assert.match(inlineRule, /max-width:\s*min\(560px,\s*100%\)/, ".reply-inline must clamp width inside message card");
  assert.match(riInputRule, /white-space:\s*pre-wrap/, ".ri-input must wrap lines");
  assert.match(riInputRule, /overflow-wrap:\s*anywhere/, ".ri-input must break long tokens");
  assert.match(riInputRule, /resize:\s*none/, ".ri-input must disable manual resize handle");

  // Item 3 CSS checks: flat live running status rows (no capsule background/border/radius/shadow, single-line ellipsis)
  for (const [sel, re] of [
    [".collie-live-pill", /^\.collie-live-pill\s*\{[^}]+\}/m],
    [".live-working", /^\.live-working\s*\{[^}]+\}/m],
    [".working-row", /^\.working-row\s*\{[^}]+\}/m],
  ]) {
    const block = cssAll.match(re)?.[0] || "";
    assert(block, `Missing CSS block for ${sel}`);
    assert.match(block, /background:\s*transparent/, `${sel} must remove background bubble`);
    assert.match(block, /border:\s*0\b/, `${sel} must remove border`);
    assert.match(block, /border-radius:\s*0\b/, `${sel} must remove border-radius`);
    assert.match(block, /box-shadow:\s*none/, `${sel} must remove box-shadow`);
  }
  assert.match(cssAll, /\.collie-live-pill\s*>\s*\.collie-live-text[\s\S]*?text-overflow:\s*ellipsis/, ".collie-live-text must ellipsis long single-line status text");
  const livePreRule = cssAll.match(/\.live-working\s+pre\s*\{[^}]+\}/)?.[0] || "";
  assert.match(livePreRule, /white-space:\s*nowrap/, ".live-working pre must stay single-line");
  assert.match(livePreRule, /text-overflow:\s*ellipsis/, ".live-working pre must ellipsis long commands");
  const workTxtRule = cssAll.match(/\.working-row\s*>\s*\.working-row-text\s*\{[^}]+\}/)?.[0] || "";
  assert.match(workTxtRule, /white-space:\s*nowrap/, ".working-row-text must stay single-line");
  assert.match(workTxtRule, /text-overflow:\s*ellipsis/, ".working-row-text must ellipsis long single-line status text");

  // Item 4 static HTML checks: #crew inside #v-collie header.d-head left of [data-head-slot], #crew-pop inside #v-collie
  const vCollieMatch = /<section class="view" id="v-collie"[^>]*>([\s\S]*?)<\/section>/.exec(idxHTML);
  assert(vCollieMatch, "Missing #v-collie section");
  const dHeadMatch = /<header class="d-head">([\s\S]*?)<\/header>/.exec(vCollieMatch[1]);
  assert(dHeadMatch, "Missing #v-collie header.d-head");
  const crewPos = dHeadMatch[1].indexOf('id="crew"');
  const slotPos = dHeadMatch[1].indexOf("data-head-slot");
  assert(crewPos > -1 && slotPos > crewPos, "#crew must live inside #v-collie header.d-head to the left of [data-head-slot]");
  assert(vCollieMatch[1].includes('id="crew-pop"'), "#crew-pop must live inside #v-collie");
  assert(vCollieMatch[1].includes('id="crew-hover-card"'), "#crew-hover-card must live inside #v-collie");
  assert(cssAll.includes(".crew-hover-card") && cssAll.includes("-webkit-line-clamp: 3") && /@media\s*\(hover:\s*none\)/.test(cssAll),
    "Expected .crew-hover-card styles with 3-line clamp and touch media guard");
  assert(!idxHTML.includes('<div class="crew" id="crew"></div>'), "Standalone full-width #crew strip must be removed from web/index.html");

  // Runtime checks for Item 2 (textarea key semantics), Item 3 (.collie-live-text), and Item 4 (0 / 1 desktop / 1 mobile / >=2 workers + hover card + Esc & outside close)
  async function bootPolish({
    isMobile = false,
    isTouch = false,
    workers = [],
    roles = [],
    projects = [],
    nowMs = 1_900_000_000_000,
    anchorRect = null,
    router = { alive: true, status: "working", kind: "codex", machine: "mac", activity: "执行超长测试命令 go test ./internal/collie/... -count=1" },
  } = {}) {
    const docListeners = new Map();
    const elListeners = new Map();
    const attrs = new Map();
    const posted = [];
    const intervals = [];
    let clearedIntervals = 0;
    let curNow = nowMs;
    const RealDate = Date;
    class FakeDate extends RealDate {
      constructor(...a) { super(...(a.length ? a : [curNow])); }
      static now() { return curNow; }
    }
    const makeEl = (id = "") => {
      const classes = new Set();
      const el = {
        id, hidden: id === "#crew" || id === "#crew-pop" || id === "#crew-hover-card" || id === "#router-pop" || id === "#quota-pop" || id === "#notebook-pop",
        value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} }, scrollHeight: 48,
        classList: {
          add(...cs) { cs.forEach((c) => classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, force) {
            const on = force === undefined ? !classes.has(c) : Boolean(force);
            if (on) classes.add(c); else classes.delete(c);
            return on;
          },
          contains(c) { return classes.has(c); },
        },
        children: [], childElementCount: 0, scrollTop: 0, clientHeight: 600, offsetWidth: 320,
        selectedOptions: [],
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          if (!elListeners.has(k)) elListeners.set(k, []);
          elListeners.get(k).push(fn);
        },
        removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(`${id}:${k}`, String(v)); },
        getAttribute(k) { return attrs.get(`${id}:${k}`) ?? null; },
        removeAttribute(k) { attrs.delete(`${id}:${k}`); },
        focus() { ctx.document.activeElement = this; }, select() {}, click() {}, scrollTo() {},
        getBoundingClientRect() {
          if (id === "#v-collie") return { left: 0, top: 0, right: isMobile ? 375 : 1440, bottom: 900, width: isMobile ? 375 : 1440, height: 900 };
          if (id === "#crew-badge-btn") return { left: 200, top: 14, right: 290, bottom: 44, width: 90, height: 30 };
          if (anchorRect && id === "#crew-hover-anchor") return anchorRect;
          return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 };
        },
        querySelector(s) {
          if (s === "[data-head-slot]") return getEl(id + ":slot");
          if (s === "[data-split-stop]") return getEl(id + ":stop");
          if (s === "[data-split-unfold]") return getEl(id + ":unfold");
          if (s === ".chc-elapsed") return getEl("#crew-hover-elapsed");
          if (s.includes("data-inline-input")) return getEl("#inline-ta-e2");
          if (s === ".reply-inline-send") return getEl("#inline-send-e2");
          return getEl(s);
        },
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
      console, Date: FakeDate,
      confirm: () => true,
      setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
      clearTimeout() {},
      setInterval: (fn, ms) => { const id = intervals.length + 1; intervals.push({ id, fn, ms, active: true }); return id; },
      clearInterval: (id) => {
        const it = intervals.find((x) => x.id === id);
        if (it && it.active) { it.active = false; clearedIntervals++; }
      },
      requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: isMobile ? 375 : 1440, innerHeight: isMobile ? 812 : 900, isSecureContext: true,
      navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
      localStorage: { getItem: () => null, setItem() {} },
      sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
      location: {
        href: "https://hub.example/#/collie", origin: "https://hub.example",
        pathname: "/", search: "", hash: "#/collie", hostname: "hub.example", protocol: "https:",
        replace(h) { this.hash = h; }, reload() {},
      },
      history: { replaceState() {} },
      matchMedia: (q) => ({
        matches: (isMobile && String(q).includes("760px")) || (isTouch && (String(q).includes("hover: none") || String(q).includes("pointer: coarse"))),
        addEventListener() {},
      }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener(name, fn) { if (name === "super") this._onSuper = fn; }
        close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      dispatchEvent() {}, addEventListener() {},
      document: {
        hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => s === "dialog[open]" ? null : getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn) {
          if (!docListeners.has(ev)) docListeners.set(ev, []);
          docListeners.get(ev).push(fn);
        },
      },
      fetch: async (u, init = {}) => {
        const s = String(u);
        if (s === "/api/super/say" && init.method === "POST") {
          posted.push(JSON.parse(init.body));
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ entry: "u-new" }) };
        }
        if (s.includes("/api/super")) {
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              router,
              roles,
              entries: [
                { id: "e1", role: "user", text: "开始执行", at: new Date().toISOString() },
                { id: "e2", role: "collie", text: "请选择方案：", options: ["方案 A", "方案 B"], at: new Date().toISOString() },
              ],
              pending: [{ id: "e2", at: new Date().toISOString(), summary: "请选择方案：", options: ["方案 A", "方案 B"] }],
              workers,
            }),
          };
        }
        if (s.includes("/api/state")) {
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              ok: true,
              machines: [
                { id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex", "agy"] },
                { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\alice", online: true, agents: ["codex", "agy"] },
              ],
              agents: [{ pane_id: "p1", name: "worker-alpha-very-long-name", is_agent: true, kind: "codex", machine: "wlc", cwd: "/tmp/a", status: "working" }],
              shells: [], projects, sessions: [], hubs: [], session_meta: {},
            }),
          };
        }
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, sessions: [], models: [], efforts: [], hubs: [] }) };
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "openSplit, isSplitOpen, toggleCrewPop, renderCrewUI, renderSuper, workerModelLine, formatWorkerElapsed"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 40));
    return {
      ctx, getEl, elListeners, docListeners, posted, attrs, intervals,
      advanceMs: (ms) => { curNow += ms; },
      getClearedIntervals: () => clearedIntervals,
    };
  }

  // Case A: 0 active workers -> #crew completely hidden & empty, live status text has .collie-live-text + title
  const zero = await bootPolish({ workers: [] });
  assert.equal(zero.getEl("#crew").hidden, true, "0 active workers must hide #crew");
  assert.equal(zero.getEl("#crew").innerHTML, "", "0 active workers must leave #crew empty");
  assert.equal(zero.getEl("#crew-pop").hidden, true, "0 active workers must keep #crew-pop hidden");
  const zThread = zero.getEl("#super-thread").innerHTML;
  assert(zThread.includes('class="collie-live-text"') && zThread.includes('title="执行超长测试命令'), "Live status row must render .collie-live-text with full title");
  assert(zThread.includes('<textarea class="ri-input" data-inline-input="e2" rows="1"') && !zThread.includes('<input type="text" class="ri-input"'), "Inline --opt custom input must render as <textarea>, not <input>");
  assert(zThread.indexOf("</div><form class=\"reply-inline\"") > -1, "form.reply-inline must sit as a sibling row after .reply-opts inside .decision-wrap");

  // Item 2 keyboard semantics: Shift+Enter does NOT submit, IME Enter does NOT submit, Escape closes, plain Enter submits
  for (const fn of (zero.elListeners.get("#super-thread:click") || [])) {
    await fn({ preventDefault() {}, target: { closest: (s) => s === "[data-toggle-inline]" ? { dataset: { toggleInline: "e2" } } : null } });
  }
  const ta = zero.getEl("#inline-ta-e2");
  ta.dataset.inlineInput = "e2";
  ta.value = "第一行\n第二行";
  ta.closest = (s) => s === "[data-inline-input]" ? ta : null;
  // Shift+Enter
  let prevented = false;
  for (const fn of (zero.elListeners.get("#super-thread:keydown") || [])) {
    fn({ key: "Enter", shiftKey: true, target: ta, preventDefault() { prevented = true; } });
  }
  assert.equal(prevented, false, "Shift+Enter in inline textarea must allow newline");
  assert.equal(zero.posted.length, 0, "Shift+Enter must not submit decision");
  // IME composing Enter
  prevented = false;
  for (const fn of (zero.elListeners.get("#super-thread:keydown") || [])) {
    fn({ key: "Enter", isComposing: true, target: ta, preventDefault() { prevented = true; } });
  }
  assert.equal(prevented, false, "Enter during IME composition must not be swallowed");
  assert.equal(zero.posted.length, 0, "Enter during IME composition must not submit");
  // Escape closes inline input
  for (const fn of (zero.elListeners.get("#super-thread:keydown") || [])) {
    fn({ key: "Escape", target: ta, preventDefault() {} });
  }
  assert(!zero.getEl("#super-thread").innerHTML.includes("is-inline-open"), "Escape must close inline decision textarea");
  // Re-open & plain Enter submits
  for (const fn of (zero.elListeners.get("#super-thread:click") || [])) {
    await fn({ preventDefault() {}, target: { closest: (s) => s === "[data-toggle-inline]" ? { dataset: { toggleInline: "e2" } } : null } });
  }
  prevented = false;
  for (const fn of (zero.elListeners.get("#super-thread:keydown") || [])) {
    fn({ key: "Enter", shiftKey: false, isComposing: false, target: ta, preventDefault() { prevented = true; } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(prevented, true, "Plain Enter must prevent newline and submit");
  assert.equal(zero.posted.length, 1, "Plain Enter must POST /api/super/say");
  assert.equal(zero.posted[0].text, "第一行\n第二行", "Submitted decision text must preserve multi-line content");

  // Case B: 1 active worker on desktop -> single compact pill WITHOUT giant native title, stop ×, split-active highlight
  const longTask = ("排查前端溢出问题与流式卡顿，请逐项核对顶栏胶囊、悬停卡片定位、深浅色主题适配及长文本截断。\n\n").repeat(18);
  const baseNow = 1_900_000_000_000;
  const oneW = [{
    name: "worker-alpha-very-long-name",
    kind: "codex",
    machine: "wlc",
    pane_id: "p1",
    status: "working",
    role: "backend",
    actual_model: "gpt-6.3-astra",
    actual_effort: "high",
    cwd: "C:\\Users\\alice\\repo\\collie",
    started_at: baseNow - (32 * 60 + 14) * 1000,
    task: longTask,
  }];
  const oneDesk = await bootPolish({
    isMobile: false,
    nowMs: baseNow,
    workers: oneW,
    roles: [{ id: "backend", name: "backend", label: "后端" }],
    projects: [{ id: "prj_c", name: "Collie", machine: "wlc", cwd: "C:\\Users\\alice\\repo\\collie" }],
    anchorRect: { left: 100, top: 14, right: 200, bottom: 44, width: 100, height: 30 },
  });
  assert.equal(oneDesk.getEl("#crew").hidden, false, "1 active worker must show #crew");
  const oneHTML = oneDesk.getEl("#crew").innerHTML;
  assert(oneHTML.includes("chip-wrap crew-single") && oneHTML.includes("chip-name") && oneHTML.includes("data-stop-worker=\"worker-alpha-very-long-name\""), "Desktop 1 worker must render compact single pill with stop button");
  assert(oneHTML.includes('data-crew-worker="worker-alpha-very-long-name"'), "Single pill must expose data-crew-worker for hover card");
  assert(!oneHTML.includes("排查前端溢出问题"), "Single pill native title must NOT contain the long task brief");
  assert(!oneHTML.includes("crew-badge-btn"), "Desktop 1 worker must NOT collapse into multi-worker badge");
  oneDesk.ctx.fixture.openSplit({ kind: "pane", id: "p1", href: "#/p/p1" });
  oneDesk.ctx.fixture.renderSuper({ forceDom: true });
  assert(oneDesk.getEl("#crew").innerHTML.includes("is-split-active"), "Single pill must carry .is-split-active when open in right split pane");

  // Hover card opens on focusin with elapsed time, node, model/effort, role, workspace, truncated summary, and viewport clamp
  const anchor = oneDesk.getEl("#crew-hover-anchor");
  anchor.dataset = { crewWorker: "worker-alpha-very-long-name" };
  anchor.matches = (s) => s === ":focus-visible";
  for (const fn of (oneDesk.elListeners.get("#crew:focusin") || [])) {
    fn({ target: { closest: (s) => s === "[data-crew-worker]" ? anchor : null } });
  }
  const hoverCard = oneDesk.getEl("#crew-hover-card");
  assert.equal(hoverCard.hidden, false, "Focusing worker pill must open #crew-hover-card");
  const hcHTML = hoverCard.innerHTML;
  assert(hcHTML.includes("worker-alpha-very-long-name") && hcHTML.includes("工作中") && hcHTML.includes("已运行 32m 14s"), "Hover card must render full name, status, and elapsed time");
  assert(hcHTML.includes("Win") && hcHTML.includes("codex · gpt-6.3-astra high") && hcHTML.includes("@backend") && hcHTML.includes("Collie"), "Hover card must render node, engine/model/effort, role, and project");
  assert(hcHTML.includes("任务摘要") && hcHTML.includes("…") && hcHTML.length < longTask.length + 1200, "Hover card must truncate long task brief");
  const cardLeft = parseInt(hoverCard.style.left, 10);
  assert(cardLeft >= 8 && cardLeft + 320 <= 1440 - 8, `Hover card left must stay within viewport, got ${hoverCard.style.left}`);

  // 1s tick refreshes only .chc-elapsed
  const elapsedEl = oneDesk.getEl("#crew-hover-elapsed");
  elapsedEl.dataset = { workerStarted: String(oneW[0].started_at) };
  oneDesk.advanceMs(2000);
  const tickIt = oneDesk.intervals.find((x) => x.ms === 1000 && x.active);
  assert(tickIt, "Expected active 1s elapsed timer while hover card is open");
  tickIt.fn();
  assert.equal(elapsedEl.textContent, "已运行 32m 16s", "1s interval must advance hover card elapsed time");

  // Escape closes hover card and clears 1s timer without closing split pane
  for (const fn of (oneDesk.docListeners.get("keydown") || [])) {
    fn({ key: "Escape", defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } });
  }
  assert.equal(hoverCard.hidden, true, "Escape must hide #crew-hover-card");
  assert.equal(oneDesk.ctx.fixture.isSplitOpen(), true, "Escape must NOT close split pane while #crew-hover-card was open");
  assert(oneDesk.getClearedIntervals() >= 1, "Hiding #crew-hover-card must clear the 1s timer");

  // Antigravity model display keeps Orchestrator (Neon) cleanly
  assert.equal(
    oneDesk.ctx.fixture.workerModelLine({ kind: "agy", actual_model: "Orchestrator (Neon)" }),
    "antigravity · Orchestrator (Neon)"
  );

  // Touch device (@media (hover: none)) must NOT open #crew-hover-card on mouseover
  const touchDesk = await bootPolish({ isMobile: false, isTouch: true, workers: oneW });
  const tAnchor = touchDesk.getEl("#crew-hover-anchor");
  tAnchor.dataset = { crewWorker: "worker-alpha-very-long-name" };
  for (const fn of (touchDesk.elListeners.get("#crew:mouseover") || [])) {
    fn({ target: { closest: (s) => s === "[data-crew-worker]" ? tAnchor : null } });
  }
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(touchDesk.getEl("#crew-hover-card").hidden, true, "Touch devices must not pop hover card on mouseover");

  // Case C: 1 active worker on mobile -> collapses into 执行中 · 1 badge button
  const oneMob = await bootPolish({ isMobile: true, workers: oneW });
  const mobHTML = oneMob.getEl("#crew").innerHTML;
  assert(mobHTML.includes("crew-badge-btn") && mobHTML.includes("执行中") && mobHTML.includes(">1<"), "Mobile 1 worker must collapse into 执行中 · 1 badge");
  assert(!mobHTML.includes("排查前端溢出问题"), "Mobile badge must NOT expose long native title");

  // Case D: >=2 active workers on desktop -> collapses into 执行中 · 2 badge, popover open/Esc/outside-click, Esc does NOT close split while pop open
  const twoW = [
    { name: "worker-alpha-very-long-name", kind: "codex", machine: "wlc", pane_id: "p1", status: "working", task: "任务一" },
    { name: "worker-beta-second", kind: "agy", machine: "mac", pane_id: "p2", status: "blocked", task: "等待审批" },
  ];
  const multi = await bootPolish({ isMobile: false, workers: twoW });
  const multiHTML = multi.getEl("#crew").innerHTML;
  assert(multiHTML.includes("crew-badge-btn") && multiHTML.includes("执行中") && multiHTML.includes(">2<"), "Desktop >=2 workers must collapse into 执行中 · 2 badge");
  assert(!multiHTML.includes("任务一") && !multiHTML.includes("等待审批"), "#crew-badge-btn must NOT contain giant native title");
  multi.ctx.fixture.openSplit({ kind: "pane", id: "p1", href: "#/p/p1" });
  // Open popover
  for (const fn of (multi.elListeners.get("#crew:click") || [])) {
    await fn({ preventDefault() {}, stopPropagation() {}, target: { closest: (s) => s === "#crew-badge-btn" ? multi.getEl("#crew-badge-btn") : null } });
  }
  assert.equal(multi.getEl("#crew-pop").hidden, false, "Clicking #crew-badge-btn must open #crew-pop");
  const popHTML = multi.getEl("#crew-pop").innerHTML;
  assert(popHTML.includes("worker-alpha-very-long-name") && popHTML.includes("worker-beta-second") && popHTML.includes("@Win") && popHTML.includes("@Mac") && popHTML.includes("antigravity") && popHTML.includes("is-split-active"), "#crew-pop must list all active workers with full name, @machine, engine, status, and split highlight");
  assert(!popHTML.includes("任务一") && !popHTML.includes("等待审批"), "#crew-pop links must NOT contain native task title");
  assert.equal((popHTML.match(/data-stop-worker=/g) || []).length, 2, "#crew-pop must include independent stop buttons for each worker");
  // Pressing Escape closes #crew-pop FIRST without closing split pane
  for (const fn of (multi.docListeners.get("keydown") || [])) {
    fn({ key: "Escape", defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } });
  }
  assert.equal(multi.getEl("#crew-pop").hidden, true, "Escape must close #crew-pop");
  assert.equal(multi.ctx.fixture.isSplitOpen(), true, "Escape must NOT close split pane while #crew-pop was open");
  // Open again & click outside closes #crew-pop
  for (const fn of (multi.elListeners.get("#crew:click") || [])) {
    await fn({ preventDefault() {}, stopPropagation() {}, target: { closest: (s) => s === "#crew-badge-btn" ? multi.getEl("#crew-badge-btn") : null } });
  }
  assert.equal(multi.getEl("#crew-pop").hidden, false);
  for (const fn of (multi.docListeners.get("click") || [])) {
    fn({ target: { closest: () => null } });
  }
  assert.equal(multi.getEl("#crew-pop").hidden, true, "Clicking outside must close #crew-pop");
}

await runHeaderCrewAndInlineTextareaPolishTests();

// 19. Real #/file routes for .fpath, mdCache machine invalidation, #ilb-open same-origin route, and no href="#" placeholders
async function runFileLinksAndLightboxOpenTests() {
  const idxHTML = fs.readFileSync("web/index.html", "utf8");
  assert(!/href=["']#["']/.test(idxHTML), "web/index.html must not contain placeholder href=\"#\"");
  for (const f of jsFiles) {
    const src = fs.readFileSync("web/js/" + f, "utf8");
    assert(!/href=["']#["']/.test(src), `web/js/${f} must not contain placeholder href="#"`);
  }

  const docListeners = new Map();
  const attrs = new Map();
  const revoked = [];
  let blobSeq = 0;
  class TestURL extends URL {
    static createObjectURL() { return `blob:mock-${++blobSeq}`; }
    static revokeObjectURL(u) { revoked.push(u); }
  }
  const makeEl = (id = "") => {
    const classes = new Set();
    const el = {
      id, hidden: id === "#local-app" || id === "#ilb-open" || id === "#ilb-dl",
      value: "", textContent: "", innerHTML: "", title: "", href: "", download: "", src: "",
      open: false, disabled: false, dataset: {}, style: { setProperty() {} },
      classList: {
        add(...cs) { cs.forEach((c) => classes.add(c)); },
        remove(...cs) { cs.forEach((c) => classes.delete(c)); },
        toggle(c, force) {
          const on = force === undefined ? !classes.has(c) : Boolean(force);
          if (on) classes.add(c); else classes.delete(c);
          return on;
        },
        contains(c) { return classes.has(c); },
      },
      addEventListener() {}, removeEventListener() {}, append() {}, after() {}, remove() {}, contains: () => false,
      setAttribute(k, v) {
        attrs.set(`${id}:${k}`, String(v));
        if (k === "href") el.href = String(v);
      },
      getAttribute(k) { return attrs.get(`${id}:${k}`) ?? null; },
      removeAttribute(k) {
        attrs.delete(`${id}:${k}`);
        if (k === "href") el.href = "";
        if (k === "src") el.src = "";
      },
      focus() {}, select() {}, click() {}, scrollTo() {},
      getBoundingClientRect: () => ({ left: 0, top: 0, right: 800, bottom: 600, width: 800, height: 600 }),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      showModal() { this.open = true; },
      close() { this.open = false; },
    };
    return el;
  };
  const els = new Map();
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };
  const pngBytes = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10]);
  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
    URL: TestURL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: {
      href: "https://hub.example/#/file?path=C%3A%5Ctmp%5Ca.png&machine=wlc",
      origin: "https://hub.example",
      pathname: "/", search: "",
      hash: "#/file?path=C%3A%5Ctmp%5Ca.png&machine=wlc",
      hostname: "hub.example", protocol: "https:",
      replace(h) { this.hash = h; }, reload() {},
    },
    history: { replaceState() {} },
    matchMedia: (q) => ({ matches: String(q).includes("pointer: fine"), addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
    },
    fetch: async (u) => {
      const s = String(u);
      if (s.startsWith("/api/local-app")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ url: "http://127.0.0.1:41234" }) };
      }
      if (s.startsWith("/api/file") && s.includes("meta=1")) {
        return {
          ok: true, status: 200, headers: { get: () => "application/json" },
          json: async () => ({ kind: "image", machine: "wlc", path: "C:\\tmp\\shot.png", size: pngBytes.length }),
        };
      }
      if (s.startsWith("/api/file")) {
        return {
          ok: true, status: 200,
          headers: { get: (k) => k.toLowerCase() === "content-type" ? "application/octet-stream" : "" },
          blob: async () => new Blob([pngBytes], { type: "image/png" }),
          arrayBuffer: async () => pngBytes.buffer,
        };
      }
      if (s.includes("/api/state")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {} }) };
      }
      if (s.includes("/api/super")) {
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: {}, entries: [], pending: [], workers: [] }) };
      }
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, sessions: [], models: [], efforts: [], hubs: [] }) };
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "md, setLocalState, openImageModal, closeImageModal, offerLocalApp"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));

  // 1) Before state.machines loads: all 4 .fpath variants emit real #/file?path=...&machine=
  const sampleMd = [
    "内联：`C:\\Users\\alice\\notes\\a.md`",
    "尖括号：[图](<C:/Users/alice/my docs/b.md#L1-L2>)",
    "普通：[说明](C:/Users/alice/c.md#L5)",
    "裸路径：C:\\Users\\alice\\bare.txt",
  ].join("\n\n");
  ctx.fixture.setLocalState({ ok: true, machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {} });
  const beforeHtml = ctx.fixture.md(sampleMd);
  assert(!beforeHtml.includes('href="#"'), "Rendered markdown must not emit href=\"#\"");
  const beforeLinks = [...beforeHtml.matchAll(/<a class="fpath[^"]*" href="([^"]+)"/g)].map((m) => m[1].replace(/&amp;/g, "&"));
  assert.equal(beforeLinks.length, 4, `Expected 4 .fpath links, got ${beforeLinks.length}: ${beforeHtml}`);
  for (const href of beforeLinks) {
    assert(href.startsWith("#/file?path=") && href.includes("&machine="), `Unexpected .fpath href: ${href}`);
  }
  assert(beforeLinks.every((h) => h.endsWith("&machine=")), "Before machines load, machine query must be empty");

  // 2) After state.machines gains a single Windows machine, md() cache must invalidate and resolve machine=wlc
  ctx.fixture.setLocalState({
    ok: true,
    machines: [
      { id: "hub", name: "Hub", os: "linux/amd64", local: true, online: true },
      { id: "wlc", name: "Win", os: "windows/amd64", online: true },
    ],
    agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {},
  });
  const afterHtml = ctx.fixture.md(sampleMd);
  const afterLinks = [...afterHtml.matchAll(/<a class="fpath[^"]*" href="([^"]+)"/g)].map((m) => m[1].replace(/&amp;/g, "&"));
  assert.equal(afterLinks.length, 4, "Expected 4 .fpath links after machine load");
  for (const href of afterLinks) {
    assert(href.endsWith("&machine=wlc"), `Expected md() cache invalidation to resolve machine=wlc, got: ${href}`);
  }

  // 3) a.fpath click handler: plain left-click prevents default; modified/middle click does not
  const fpathEl = { dataset: { path: "C:\\tmp\\a.md" }, getAttribute: () => "#/file?path=C%3A%5Ctmp%5Ca.md&machine=wlc", target: "" };
  const fireClick = (opts = {}) => {
    let prevented = false;
    const ev = {
      button: 0, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, defaultPrevented: false,
      preventDefault() { prevented = true; this.defaultPrevented = true; },
      target: { closest: (s) => s === "a.fpath" ? fpathEl : null },
      ...opts,
    };
    for (const fn of (docListeners.get("click") || [])) fn(ev);
    return prevented;
  };
  assert.equal(fireClick({ button: 0 }), true, "Plain left-click on a.fpath must preventDefault for inline preview");
  assert.equal(fireClick({ ctrlKey: true }), false, "Ctrl+click on a.fpath must keep native new-tab link behavior");
  assert.equal(fireClick({ metaKey: true }), false, "Cmd+click on a.fpath must keep native new-tab link behavior");
  assert.equal(fireClick({ shiftKey: true }), false, "Shift+click on a.fpath must keep native link behavior");
  assert.equal(fireClick({ button: 1 }), false, "Middle-click on a.fpath must keep native new-tab link behavior");

  // 4) Same-hash router click must NOT block target="_blank"
  const blankEl = { target: "_blank", getAttribute: (k) => k === "href" ? ctx.location.hash : null };
  let blankPrevented = false;
  for (const fn of (docListeners.get("click") || [])) {
    fn({
      button: 0, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, defaultPrevented: false,
      preventDefault() { blankPrevented = true; },
      target: { closest: (s) => s === 'a[href^="#/"]' ? blankEl : null },
    });
  }
  assert.equal(blankPrevented, false, "Same-hash target=\"_blank\" link must not be prevented");

  // 5) Lightbox #ilb-open uses #/file?path=...&machine=... for local images while #ilb-dl keeps blob: + download
  await ctx.fixture.openImageModal("C:\\tmp\\shot.png", null, "wlc");
  await new Promise((r) => setTimeout(r, 30));
  const openBtn = getEl("#ilb-open"), dlBtn = getEl("#ilb-dl");
  assert.equal(openBtn.hidden, false, "#ilb-open must be shown for local image");
  assert.equal(dlBtn.hidden, false, "#ilb-dl must be shown for local image");
  assert(openBtn.href.startsWith("#/file?path=") && openBtn.href.includes("machine=wlc"), `Expected #ilb-open to use #/file route, got ${openBtn.href}`);
  assert(!openBtn.href.startsWith("blob:"), "#ilb-open must NOT bind blob: URL for local images");
  assert(dlBtn.href.startsWith("blob:") && dlBtn.download === "shot.png", `Expected #ilb-dl to bind blob: + download, got href=${dlBtn.href} download=${dlBtn.download}`);

  // 6) Lightbox HTTP image keeps raw URL on #ilb-open
  await ctx.fixture.openImageModal("https://example.com/pic.png");
  assert.equal(openBtn.href, "https://example.com/pic.png", "HTTP image must keep raw URL on #ilb-open");
  assert.equal(dlBtn.href, "https://example.com/pic.png", "HTTP image must keep raw URL on #ilb-dl");

  // 7) closeImageModal hides both buttons and clears href
  ctx.fixture.closeImageModal();
  assert.equal(openBtn.hidden, true, "closeImageModal must hide #ilb-open");
  assert.equal(dlBtn.hidden, true, "closeImageModal must hide #ilb-dl");
  assert.equal(openBtn.href, "", "closeImageModal must remove #ilb-open href");
  assert.equal(dlBtn.href, "", "closeImageModal must remove #ilb-dl href");
  assert(revoked.length >= 1, "Closing local image lightbox must revoke blob URL");

  // 8) offerLocalApp sets real href on #local-app-open
  await ctx.fixture.offerLocalApp();
  assert.equal(getEl("#local-app").hidden, false, "#local-app should be visible when /api/local-app returns url");
  assert.equal(getEl("#local-app-open").href, "http://127.0.0.1:41234", "#local-app-open must bind real r.url href");
}

await runFileLinksAndLightboxOpenTests();

// 20. Compact New Project dialog + Win native/secondary dir picker + compact Settings workbench
async function runCompactLauncherDirPickerAndSettingsWorkbenchTests() {
  const idxHTML = fs.readFileSync("web/index.html", "utf8");
  const cssAll = fs.readdirSync("web/css").filter((f) => f.endsWith(".css")).sort()
    .map((f) => fs.readFileSync("web/css/" + f, "utf8")).join("\n");

  // 20a. Static HTML & CSS contract checks for compact #launch and secondary #dir-picker-dlg
  const launchMatch = /<dialog class="sheet launch-sheet" id="launch">([\s\S]*?)<\/dialog>/.exec(idxHTML);
  assert(launchMatch, "Missing #launch dialog");
  assert(!launchMatch[1].includes("sheet-note"), "#launch must remove redundant .sheet-note subtitle");
  assert(!launchMatch[1].includes('id="dir-tree"'), "#dir-tree must move out of #launch into #dir-picker-dlg");
  assert(launchMatch[1].includes('id="dir-pick-btn"') && launchMatch[1].includes('id="dir-browse-btn"'), "#launch must include #dir-pick-btn and fallback #dir-browse-btn");
  assert(launchMatch[1].includes('id="l-model-row"'), "#launch must include #l-model-row grid container");

  const dpMatch = /<dialog class="sheet dir-picker-sheet" id="dir-picker-dlg"[^>]*>([\s\S]*?)<\/dialog>/.exec(idxHTML);
  assert(dpMatch, "Missing secondary #dir-picker-dlg dialog");
  for (const id of ["dir-roots", "dir-up", "dir-mkdir-btn", "dir-crumbs", "dir-mkdir-row", "dir-tree", "dir-picker-confirm", "dir-picker-cancel", "dp-selected"]) {
    assert(dpMatch[1].includes(`id="${id}"`), `#dir-picker-dlg must contain #${id}`);
  }

  assert.match(cssAll, /dialog\.sheet\.launch-sheet\s*\{[^}]*width:\s*min\(460px,\s*94vw\)/, ".launch-sheet must use min(460px, 94vw)");
  assert.match(cssAll, /dialog\.sheet\.launch-sheet\s+\.sheet-head\s*\{[^}]*height:\s*44px/, ".launch-sheet header must be 44px");
  assert.match(cssAll, /dialog\.sheet\.launch-sheet\s+\.sheet-foot\s*\{[^}]*height:\s*52px/, ".launch-sheet footer must be 52px");
  assert.match(cssAll, /dialog\.sheet\.launch-sheet\s+\.sheet-body\s*\{[^}]*gap:\s*12px/, ".launch-sheet body field gap must be 12px");
  assert.match(cssAll, /dialog\.sheet\.launch-sheet\s+input[^\{]*\{[^}]*height:\s*34px[^}]*font-size:\s*13px[^}]*border-radius:\s*8px/, ".launch-sheet inputs/.pick must be 34px/13px/8px");
  assert.match(cssAll, /\.machine-pick\s+button\s*\{[^}]*height:\s*30px/, ".machine-pick buttons must be 30px pills");
  assert.match(cssAll, /\.kind-card\s*\{[^}]*height:\s*36px/, ".kind-card must be 36px compact horizontal pill");
  assert.match(cssAll, /dialog\.sheet\.launch-sheet\s+\.model-row\s*\{[^}]*1\.4fr\)\s+minmax\(0,\s*1fr\)/, ".launch-sheet .model-row must be 1.4fr : 1fr");
  assert.match(cssAll, /dialog\.sheet\.dir-picker-sheet\s*\{[^}]*min\(480px,\s*94vw\)[^}]*min\(440px,/, "#dir-picker-dlg must target 480x440");

  // 20b. CSS contract checks for compact Settings workbench (760px, 32px/38px, 28px seg, 34x20 switch, 4-col grid, 46px role row, sticky bar)
  assert.match(cssAll, /#v-panel\[data-panel-view="settings"\]\s+\.auto-body\s*\{[^}]*760px/, "Settings container must narrow to 760px");
  assert.match(cssAll, /#v-panel\[data-panel-view="settings"\]\s+input[^\{]*\{[^}]*height:\s*32px[^}]*font-size:\s*13px[^}]*border-radius:\s*8px/, "Settings desktop controls must be 32px/13px/8px");
  assert.match(cssAll, /@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?#v-panel\[data-panel-view="settings"\]\s+input[^\{]*\{[^}]*height:\s*38px;\s*font-size:\s*16px;/, "Settings mobile controls must stay 38px/16px");
  assert.match(cssAll, /#v-panel\[data-panel-view="settings"\]\s+\.seg\s*\{[^}]*height:\s*28px/, "Settings .seg must be 28px high");
  assert.match(cssAll, /#v-panel\[data-panel-view="settings"\]\s+\.switch\s*\{[^}]*width:\s*34px;\s*height:\s*20px/, "Settings .switch must be 34x20");
  assert.match(cssAll, /\.set-grid-4\s*\{[^}]*1\.1fr\)\s+minmax\(0,\s*1fr\)\s+minmax\(0,\s*1\.45fr\)\s+minmax\(0,\s*0\.9fr\)/, ".set-grid-4 must use 1.1fr 1fr 1.45fr 0.9fr");
  assert.match(cssAll, /\.role-card\s*\{[^}]*min-height:\s*46px/, ".role-card must be compact 46px row");
  assert.match(cssAll, /\.set-actions\s*\{[^}]*position:\s*sticky;\s*bottom:\s*0/, ".set-actions must be sticky bottom bar");

  // 20c. Runtime test harness for launcher, native pick-dir, secondary dialog, and settings workbench
  async function createHarness({ hostname = "127.0.0.1", canPickDir = true, machineId = "wlc", pickResult = { path: "D:\\Work\\Alpha", cancelled: false }, pickFail = false, hash = "#/collie", desktop = false, androidNotify = null } = {}) {
    const elListeners = new Map();
    const docListeners = new Map();
    const ls = new Map();
    const calls = { pickDir: [], dirs: [], mkdir: [], projects: [], settingsPost: [], notify: [] };
    const makeEl = (id = "") => {
      const classes = new Set();
      const el = {
        id, hidden: id === "#dir-browse-btn" || id === "#dp-machine-pill" || id === "#dir-mkdir-row" || id === "#recent",
        value: id === "#l-cwd" ? "~" : "", textContent: "", innerHTML: "", title: "", href: "",
        open: false, disabled: false, checked: false, type: "",
        dataset: {}, style: { setProperty() {} },
        classList: {
          add(...cs) { cs.forEach((c) => classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, force) {
            const on = force === undefined ? !classes.has(c) : Boolean(force);
            if (on) classes.add(c); else classes.delete(c);
            return on;
          },
          contains(c) { return classes.has(c); },
        },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 260,
        selectedOptions: [],
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          if (!elListeners.has(k)) elListeners.set(k, []);
          elListeners.get(k).push(fn);
        },
        removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute() {}, getAttribute: () => null, removeAttribute() {},
        focus() {}, select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
        getBoundingClientRect: () => ({ left: 0, top: 0, right: 800, bottom: 40, width: 120, height: 32 }),
        querySelector: (s) => {
          if (s === "span" && id === "#dir-pick-btn") return getEl("#dir-pick-btn:span");
          if (s === "small" && id === "kind-card") return getEl("kind-card:small");
          return getEl(s);
        },
        querySelectorAll: () => [],
        closest: () => null,
        showModal() { this.open = true; },
        close() { this.open = false; },
      };
      el.parentElement = el; el.parentNode = el;
      return el;
    };
    const els = new Map();
    const getEl = (s) => {
      if (!els.has(s)) els.set(s, makeEl(s));
      return els.get(s);
    };
    getEl("#dir-pick-btn:span").textContent = "选择目录";
    ls.set("collie.recentDirs:wlc", JSON.stringify(["D:\\Projects\\One", "D:\\Projects\\Two", "D:\\Projects\\Three", "D:\\Projects\\Four"]));

    const ctx = {
      console,
      confirm: () => true,
      setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
      clearTimeout() {}, setInterval: () => 1, clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
      CustomEvent: class { constructor(type) { this.type = type; } },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Win32", userAgent: "Chrome", clipboard: { writeText: async () => {} } },
      localStorage: {
        getItem: (k) => ls.has(k) ? ls.get(k) : null,
        setItem: (k, v) => ls.set(k, String(v)),
      },
      sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
      location: {
        href: `http://${hostname}:41234/${hash}`, origin: `http://${hostname}:41234`,
        pathname: "/", search: "", hash, hostname, protocol: "http:",
        replace(h) { this.hash = h; }, reload() {},
      },
      history: { state: null, replaceState(s, _t, h) { this.state = s; if (h) ctx.location.hash = h; } },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; this.listeners = {}; calls.stream = this; }
        addEventListener(k, fn) { this.listeners[k] = fn; }
        emit(k, data) { this.listeners[k]({ data: JSON.stringify(data) }); }
        close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      dispatchEvent() {}, addEventListener() {},
      document: {
        hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => s === "dialog[open]" ? null : getEl(s),
        querySelectorAll: (s) => {
          if (s === "input[name=kind]") return [getEl("kind-codex"), getEl("kind-agy")];
          return [];
        },
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn) {
          if (!docListeners.has(ev)) docListeners.set(ev, []);
          docListeners.get(ev).push(fn);
        },
        dispatchEvent(ev) {
          for (const fn of (docListeners.get(ev.type) || [])) fn(ev);
        },
      },
      fetch: async (u, init = {}) => {
        const s = String(u);
        const method = String(init.method || "GET").toUpperCase();
        if (s === "/_local/info") {
          return {
            ok: true, status: 200, type: "basic", headers: { get: () => "" },
            json: async () => ({ machine_id: machineId, machine_name: "Win", os: "windows", can_open: true, can_pick_dir: canPickDir, notify: init.headers?.["X-Collie-Desktop"] === "desk" }),
          };
        }
        if (s === "/_local/notify" && method === "POST") {
          calls.notify.push({ ...JSON.parse(init.body), headers: init.headers, credentials: init.credentials });
          return { ok: true, status: 200, json: async () => ({ ok: true }) };
        }
        if (s === "/_local/pick-dir" && method === "POST") {
          calls.pickDir.push({ body: JSON.parse(init.body || "{}"), headers: init.headers || {} });
          if (pickFail) {
            const code = typeof pickFail === "number" ? pickFail : 500;
            const msg = code === 409 ? "已有文件夹选择框打开，请先关闭它" : "picker unavailable";
            return { ok: false, status: code, headers: { get: () => "" }, json: async () => ({ error: msg }) };
          }
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => pickResult };
        }
        if (s.startsWith("/api/dirs") && method === "GET") {
          calls.dirs.push(s);
          const q = new URL(s, "http://127.0.0.1").searchParams;
          const p = q.get("path") || "~";
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              path: p === "~" ? "C:\\Users\\alice" : p,
              display: p === "~" ? "~" : p,
              parent: p === "~" ? "C:\\Users" : "D:\\",
              home: "C:\\Users\\alice",
              sep: "\\",
              drives: ["C:\\", "D:\\"],
              dirs: p === "~" ? ["Projects"] : ["Collie", "Docs"],
            }),
          };
        }
        if (s.startsWith("/api/dirs") && method === "POST") {
          const b = JSON.parse(init.body || "{}");
          calls.mkdir.push(b);
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({ path: `${b.parent}\\${b.name}`, display: `${b.parent}\\${b.name}` }),
          };
        }
        if (s === "/api/projects" && method === "POST") {
          const b = JSON.parse(init.body || "{}");
          calls.projects.push(b);
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ project: { id: "p-new", ...b } }) };
        }
        if (s.includes("/api/super/settings")) {
          if (method === "POST") {
            const b = JSON.parse(init.body || "{}");
            calls.settingsPost.push(b);
            return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ settings: b.settings, restarted: false }) };
          }
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              settings: {
                router_kind: "codex", router_machine: "", router_model: "gpt-5.4", router_effort: "medium",
                worker_kind: "codex", worker_machine: "wlc", worker_cwd: "~", worker_model: "gpt-5.4", worker_effort: "medium",
                rotate_pct: 60, dream_at: "04:00", notify_lark: true, notify_level: "normal", notify_webhook: "",
                roles: [{ name: "前端", note: "负责 UI 与样式", machine: "wlc", kind: "codex", model: "gpt-5.4", effort: "high" }],
              },
              policies: [], router_dir: "/home/ubuntu/.collie",
            }),
          };
        }
        if (s.includes("/api/models?")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ default: "gpt-5.4", default_effort: "medium", models: [{ id: "gpt-5.4", label: "GPT-5.4", efforts: ["low", "medium", "high"] }] }) };
        }
        if (s.includes("/api/super/lark")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ready: true, who: "Alice" }) };
        }
        if (s.includes("/api/super")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] }) };
        }
        if (s.includes("/api/external")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ sessions: [] }) };
        }
        return {
          ok: true, status: 200, headers: { get: () => "" },
          json: async () => ({
            ok: true,
            machines: [
              { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex", "agy"] },
              { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\alice", local: false, online: true, agents: ["codex", "agy"] },
            ],
            agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {},
          }),
        };
      },
    };
    const sf = getEl("#settings-form");
    if (desktop) ctx.collieDesktopToken = "desk";
    if (androidNotify) ctx.CollieAndroid = { notify: androidNotify };
    for (const k of ["router_machine", "router_kind", "router_model", "router_effort", "router_args", "worker_machine", "worker_kind", "worker_model", "worker_effort", "worker_cwd", "rotate_pct", "dream_at", "notify_lark", "notify_level", "notify_webhook"]) {
      sf[k] = makeEl(`sf_${k}`);
      if (k.endsWith("_kind")) sf[k].value = "codex";
    }
    const rCodex = getEl("kind-codex"); rCodex.value = "codex"; rCodex.checked = true; rCodex.closest = () => getEl("kind-card");
    const rAgy = getEl("kind-agy"); rAgy.value = "antigravity"; rAgy.checked = false; rAgy.closest = () => getEl("kind-card");
    getEl("kind-card").querySelector = () => getEl("kind-card:small");
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "openLauncher, probeLocalHost, canPickLocalDir, settingsHTML, prefsHTML, bindSettings, syncSettingsDirty, openPanel, deliverNotification"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 60));
    return { ctx, getEl, makeEl, elListeners, calls, setPickResult: (r) => { pickResult = r; }, setPickFail: (f) => { pickFail = f; } };
  }

  // Drive the real snapshot handlers, including REST bootstrap and SSE replay.
  {
    const { ctx, calls, elListeners } = await createHarness({ desktop: true });
    const { stream, notify } = calls;
    ctx.Notification = class { static permission = "denied"; };
    const prefsHtml = ctx.fixture.prefsHTML();
    assert.match(prefsHtml, /已接入 Windows 桌面原生通知/);
    assert.match(prefsHtml, /data-pref="notify"/);
    assert.doesNotMatch(prefsHtml, /data-test-notification|测试通知/);
    const entries = [];
    const push = (entry) => {
      entries.push({ id: "e" + (entries.length + 1), role: "collie", ...entry });
      stream.emit("super", { entries });
    };
    push({ text: "正在看" });
    ctx.document.hasFocus = () => false;
    push({ text: "进度", interim: true });
    push({ role: "user", text: "提问" });
    assert.equal(notify.length, 0);
    push({ text: "🐕".repeat(81) });
    stream.emit("super", { entries });
    stream.emit("super", { entries: entries.slice(0, 1) });
    stream.emit("super", { entries });
    assert.equal(notify.length, 1);
    assert.equal(notify[0].body, "🐕".repeat(80));
    assert.equal(notify[0].hash, "#/collie");
    assert.equal(notify[0].headers["X-Collie-Local"], "1");
    assert.equal(notify[0].headers["X-Collie-Desktop"], "desk");
    assert.equal(notify[0].credentials, "same-origin");
    ctx.document.hidden = true;
    ctx.document.hasFocus = () => true;
    push({ text: "请选择", options: ["继续", "停止"] });
    push({ text: "请检查", check: true });
    assert.equal(notify.length, 3);
    assert(notify.slice(1).every(n => n.title.includes("确认")));
    const state = status => stream.emit("state", { agents: [{ name: "helper", pane_id: "%1", status }], shells: [] });
    state("working"); state("blocked"); state("blocked");
    assert.equal(notify[3].hash, "#/p/%251");
    push({ role: "event", tone: "error", ref: "helper", text: "执行异常" });
    state("error"); state("failed");
    assert.equal(notify.length, 5);
    assert.equal(notify[4].body, "执行异常");
    const worker = status => stream.emit("super", { entries, workers: [{ name: "builder", status }] });
    worker("working"); worker("failed"); worker("failed");
    assert.equal(notify.length, 6);
    ctx.localStorage.setItem("collie.notify", "false");
    push({ text: "静音" });
    assert.equal(notify.length, 6);
    const button = { closest: s => s === "[data-test-notification]" ? button : null };
    for (const click of elListeners.get("#panel-body:click")) await click({ target: button });
    assert.equal(notify.length, 6);
    const notifySwitch = {
      classList: { contains: c => c === "switch" },
      dataset: { pref: "notify" },
      getAttribute: k => k === "aria-checked" ? "false" : null,
      closest: s => s.includes("button.switch[data-pref]") ? notifySwitch : null,
    };
    for (const click of elListeners.get("#panel-body:click")) await click({ target: notifySwitch });
    assert.equal(ctx.localStorage.getItem("collie.notify"), "true");
    assert.match(ctx.fixture.prefsHTML(), /aria-checked="true"[^>]*data-pref="notify"/);
    push({ text: "恢复提醒" });
    assert.equal(notify.length, 7);
    assert.equal(notify[6].body, "恢复提醒");
  }
  {
    const { ctx, calls } = await createHarness();
    const shown = [];
    ctx.Notification = class {
      static permission = "granted";
      constructor(title, opts) { this.opts = opts; shown.push(this); }
      close() {}
    };
    ctx.document.hidden = true;
    ctx.focus = () => {};
    ctx.location.hash = "#/settings";
    calls.stream.emit("super", { entries: [{ id: "e9", role: "collie", text: "浏览器" }] });
    assert.equal(shown.length, 1);
    assert.equal(calls.notify.length, 0);
    shown[0].onclick();
    assert.equal(ctx.location.hash, "#/collie");
  }
  {
    const androidCalls = [];
    let nextResult = true;
    const { ctx, calls, elListeners } = await createHarness({
      hostname: "hub.example.com",
      androidNotify: (...args) => { androidCalls.push(args); return nextResult; },
    });
    ctx.Notification = undefined;
    const prefsHtml = ctx.fixture.prefsHTML();
    assert.match(prefsHtml, /已接入 Android 原生通知/);
    assert.match(prefsHtml, /aria-checked="true"[^>]*data-pref="notify"/);
    calls.stream.emit("super", { entries: [{ id: "e1", role: "collie", text: "基线" }] });
    ctx.document.hidden = true;
    calls.stream.emit("super", { entries: [{ id: "e1", role: "collie", text: "基线" }, { id: "e2", role: "collie", text: "Android 后台回复" }] });
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(calls.notify.length, 0);
    assert.equal(androidCalls.length, 1);
    assert.deepEqual(androidCalls[0], ["Collie 新回复", "Android 后台回复", "#/collie", "collie-reply"]);
    const notifySwitch = {
      classList: { contains: c => c === "switch" },
      dataset: { pref: "notify" },
      getAttribute: k => k === "aria-checked" ? "false" : null,
      closest: s => s.includes("button.switch[data-pref]") ? notifySwitch : null,
    };
    for (const click of elListeners.get("#panel-body:click")) await click({ target: notifySwitch });
    assert.equal(ctx.localStorage.getItem("collie.notify"), "true");
    nextResult = false;
    await assert.rejects(
      () => ctx.fixture.deliverNotification("Collie 提醒", "内容", "#/collie", "tag-1"),
      /Android 通知未开启/,
    );
  }
  {
    const androidCalls = [];
    const { ctx, calls } = await createHarness({
      desktop: true,
      androidNotify: (...args) => { androidCalls.push(args); return true; },
    });
    calls.stream.emit("super", { entries: [{ id: "e1", role: "collie", text: "基线" }] });
    ctx.document.hidden = true;
    calls.stream.emit("super", { entries: [{ id: "e1", role: "collie", text: "基线" }, { id: "e2", role: "collie", text: "桌面优先" }] });
    await new Promise((r) => setTimeout(r, 10));
    assert.equal(calls.notify.length, 1);
    assert.equal(androidCalls.length, 0);
  }

  // Case 1: Native picker enabled on loopback + matching machine ("wlc") + default name "新项目" rules
  const nat = await createHarness({ hostname: "127.0.0.1", canPickDir: true, machineId: "wlc" });
  assert.equal(nat.ctx.fixture.canPickLocalDir("wlc"), true, "canPickLocalDir must be true for matching local machine");
  assert.equal(nat.ctx.fixture.canPickLocalDir(""), false, "canPickLocalDir must be false for Hub");
  nat.ctx.fixture.openLauncher();
  assert.equal(nat.getEl("#l-proj-name").value, "新项目", "New project must default name to 新项目 (not 主目录)");
  assert.equal(nat.getEl("#l-cwd").value, "~", "New project must start with cwd ~");
  assert.equal((nat.getEl("#recent").innerHTML.match(/launch-rec-chip/g) || []).length, 3, "Recent dir chips must be capped at 3");
  // Switch target machine to "wlc"
  for (const fn of (nat.elListeners.get("#l-machines:click") || [])) {
    fn({ target: { closest: (s) => s === "[data-m]" ? { dataset: { m: "wlc" } } : null } });
  }
  assert.equal(nat.getEl("#dir-browse-btn").hidden, false, "#dir-browse-btn must be visible when native picker is active");
  // Native pick returns concrete subdir -> updates cwd & leaf name
  for (const fn of (nat.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  assert.equal(nat.calls.pickDir.length, 1, "Clicking #dir-pick-btn must POST /_local/pick-dir");
  assert.equal(nat.calls.pickDir[0].headers["X-Collie-Local"], "1", "pick-dir must include X-Collie-Local: 1");
  assert.equal(nat.calls.pickDir[0].body.initial_dir, "~");
  assert.equal(nat.getEl("#l-cwd").value, "D:\\Work\\Alpha");
  assert.equal(nat.getEl("#l-proj-name").value, "Alpha", "Selecting concrete subdir must sync leaf name");
  // Native pick cancelled -> keeps path, no error
  nat.setPickResult({ cancelled: true });
  for (const fn of (nat.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  assert.equal(nat.getEl("#l-cwd").value, "D:\\Work\\Alpha", "Cancelled native pick must preserve path");
  assert.equal(nat.getEl("#launch-error").textContent, "", "Cancelled native pick must show no error");
  // Native pick returns generic root -> keeps name as 新项目 when untouched (reset first)
  nat.ctx.fixture.openLauncher();
  for (const fn of (nat.elListeners.get("#l-machines:click") || [])) {
    fn({ target: { closest: (s) => s === "[data-m]" ? { dataset: { m: "wlc" } } : null } });
  }
  nat.setPickResult({ path: "D:\\", cancelled: false });
  for (const fn of (nat.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  assert.equal(nat.getEl("#l-proj-name").value, "新项目", "Drive root must keep 新项目 default name");
  // Manual edit to project name prevents auto-overwrite
  nat.getEl("#l-proj-name").value = "我的项目";
  for (const fn of (nat.elListeners.get("#l-proj-name:input") || [])) fn();
  nat.setPickResult({ path: "D:\\Projects\\Collie", cancelled: false });
  for (const fn of (nat.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  assert.equal(nat.getEl("#l-proj-name").value, "我的项目", "Manually edited project name must not be overwritten");
  // Empty project name submission falls back to 新项目
  nat.getEl("#l-proj-name").value = "   ";
  for (const fn of (nat.elListeners.get("#launch-form:submit") || [])) {
    await fn({ submitter: { value: "go" }, preventDefault() {} });
  }
  assert.equal(nat.calls.projects[0].name, "新项目", "Submitting empty name must send 新项目");

  // Fallback link opens secondary dialog even when native picker is enabled
  nat.ctx.fixture.openLauncher();
  for (const fn of (nat.elListeners.get("#dir-browse-btn:click") || [])) fn();
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(nat.getEl("#dir-picker-dlg").open, true, "Clicking #dir-browse-btn must open secondary #dir-picker-dlg");
  assert(nat.getEl("#dir-roots").innerHTML.includes("C:") && nat.getEl("#dir-roots").innerHTML.includes("D:"), "Secondary dialog must render drive roots");
  // Switch machine back to Hub -> #dir-browse-btn hidden & #dir-pick-btn opens secondary dialog without calling pick-dir
  nat.getEl("#dir-picker-dlg").close();
  for (const fn of (nat.elListeners.get("#l-machines:click") || [])) {
    fn({ target: { closest: (s) => s === "[data-m]" ? { dataset: { m: "" } } : null } });
  }
  assert.equal(nat.getEl("#dir-browse-btn").hidden, true, "#dir-browse-btn must hide for remote/non-local machine");
  const prevPickCalls = nat.calls.pickDir.length;
  for (const fn of (nat.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  assert.equal(nat.calls.pickDir.length, prevPickCalls, "Selecting dir for Hub must NOT call /_local/pick-dir");
  assert.equal(nat.getEl("#dir-picker-dlg").open, true, "Selecting dir for Hub must open #dir-picker-dlg directly");

  // Native pick 409 (already open) shows toast without opening secondary dialog; 500 falls back to secondary dialog
  nat.ctx.fixture.openLauncher();
  for (const fn of (nat.elListeners.get("#l-machines:click") || [])) {
    fn({ target: { closest: (s) => s === "[data-m]" ? { dataset: { m: "wlc" } } : null } });
  }
  nat.getEl("#dir-picker-dlg").close();
  nat.setPickFail(409);
  for (const fn of (nat.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  assert.equal(nat.getEl("#dir-picker-dlg").open, false, "HTTP 409 from pick-dir must NOT fall back to opening secondary dialog");
  nat.setPickFail(500);
  for (const fn of (nat.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(nat.getEl("#dir-picker-dlg").open, true, "HTTP 500 from pick-dir must fall back to secondary dialog");
  nat.setPickFail(false);
  nat.getEl("#dir-picker-dlg").close();

  // Case 2: can_pick_dir === false -> opens #dir-picker-dlg directly & Cancel preserves original cwd
  const fb = await createHarness({ hostname: "127.0.0.1", canPickDir: false, machineId: "wlc" });
  fb.ctx.fixture.openLauncher();
  fb.getEl("#l-cwd").value = "D:\\KeepMe";
  for (const fn of (fb.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(fb.calls.pickDir.length, 0, "can_pick_dir=false must not call /_local/pick-dir");
  assert.equal(fb.getEl("#dir-picker-dlg").open, true, "can_pick_dir=false must open secondary dialog");
  for (const fn of (fb.elListeners.get("#dir-picker-cancel:click") || [])) fn();
  assert.equal(fb.getEl("#dir-picker-dlg").open, false);
  assert.equal(fb.getEl("#l-cwd").value, "D:\\KeepMe", "Cancelling secondary dialog must preserve #l-cwd");

  // Case 3: Remote host (non-loopback) always uses secondary dialog
  const rem = await createHarness({ hostname: "collie.example.com", canPickDir: true, machineId: "wlc" });
  rem.ctx.fixture.openLauncher();
  assert.equal(rem.getEl("#dir-browse-btn").hidden, true);
  for (const fn of (rem.elListeners.get("#dir-pick-btn:click") || [])) await fn();
  assert.equal(rem.calls.pickDir.length, 0);
  assert.equal(rem.getEl("#dir-picker-dlg").open, true);

  // Case 4: Settings compact workbench & single-card local prefs
  const setEnv = await createHarness({ hash: "#/settings" });
  await new Promise((r) => setTimeout(r, 40));
  assert.equal(setEnv.getEl("#v-panel").dataset.panelView, "settings", "#v-panel must carry data-panel-view=\"settings\"");
  const sHtml = setEnv.getEl("#panel-body").innerHTML;
  assert(sHtml.includes("set-dispatch-sec") && sHtml.includes("set-grid-4"), "Settings must render merged Core Dispatch 4-col card");
  assert(sHtml.includes("role-sec") && sHtml.includes("即时保存") && sHtml.includes("role-ico-btn"), "Role profiles must render 即时保存 badge and icon-only edit/delete buttons");
  assert(sHtml.includes("set-policy-sec") && sHtml.includes("set-kv-row") && sHtml.includes("is-webhook-ctl") && sHtml.includes(">测试<"), "Settings must merge Policy & Notifications into KV rows with inline webhook test button");
  assert(sHtml.includes('id="settings-actions"') && sHtml.includes("重启 Collie") && sHtml.includes('id="settings-save-btn"'), "Settings must render sticky bottom save bar with restart and save buttons");
  const pHtml = setEnv.ctx.fixture.prefsHTML();
  assert.equal((pHtml.match(/class="card set-sec prefs-card"/g) || []).length, 1, "Local prefs must merge 3 cards into 1 single card");
  assert.equal((pHtml.match(/class="pref-group"/g) || []).length, 3, "Single prefs card must contain 3 hairline-separated groups");

  // Dirty-state toggle verification
  const mockForm = {
    _bound: false, _userEdited: false,
    _ev: {},
    addEventListener(ev, fn) { (this._ev[ev] ||= []).push(fn); },
  };
  for (const [k, v] of [
    ["router_machine", ""], ["router_kind", "codex"], ["router_model", "gpt-5.4"], ["router_effort", "medium"], ["router_args", ""],
    ["worker_machine", "wlc"], ["worker_kind", "codex"], ["worker_model", "gpt-5.4"], ["worker_effort", "medium"], ["worker_cwd", "~"],
    ["rotate_pct", "60"], ["dream_at", "04:00"], ["notify_level", "normal"], ["notify_webhook", ""],
  ]) {
    mockForm[k] = setEnv.makeEl("mf_" + k);
    mockForm[k].value = v;
  }
  mockForm.notify_lark = { type: "checkbox", checked: true };
  setEnv.ctx.fixture.bindSettings(mockForm);
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(setEnv.getEl("#settings-actions").classList.contains("is-dirty"), false, "Fresh settings form must start clean");
  mockForm.rotate_pct.value = "70";
  for (const fn of (mockForm._ev.change || [])) fn();
  assert.equal(setEnv.getEl("#settings-actions").classList.contains("is-dirty"), true, "Editing a field must mark save bar dirty");
  assert.equal(setEnv.getEl("#settings-dirty-hint").textContent, "有未保存的更改");
}

await runCompactLauncherDirPickerAndSettingsWorkbenchTests();

// ───────────────────────────── GitHub PAT Card, Project Repo Page & Dual-State True Streaming
async function runGithubPatAndProjectRepoTests() {
  const createRepoHarness = async ({
    initHash = "#/settings",
    machines = [
      { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex", "agy"] },
      { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\alice", local: false, online: true, agents: ["codex", "agy"] },
    ],
    projects = [
      { id: "prj_1", name: "Collie", machine: "wlc", cwd: "C:\\repo\\collie", kind: "codex", github_repo: "Tdcle/collie", github_repo_id: 42 },
    ],
    patStatus = { configured: true, masked: "********", login: "tdcle", tested_at: "2026-12-29T02:00:00Z", ok: true, error_code: "" },
    gitResp = { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main", "feat/ui"], dirty: false, remotes: { origin: "Tdcle/collie" } },
    gitErr = null,
    gitWriteErr = null,
    pullsResp = { items: [], page: 1, per_page: 20, has_next: false },
    pullsErr = null,
    issuesResp = { items: [], page: 1, per_page: 20, has_next: false },
    detailMap = {},
    dispatchFailOnce = false,
  } = {}) => {
    const els = new Map();
    const docListeners = new Map();
    const elListeners = new Map();
    const calls = [];
    const sessStore = new Map();
    let curPat = { ...patStatus };
    let curGit = gitResp ? { ...gitResp } : null;
    let curProjects = projects.map((p) => ({ ...p }));
    let curGitErr = gitErr;
    let curGitWriteErr = gitWriteErr;
    let curPullsErr = pullsErr;
    let curDispatchFail = dispatchFailOnce;
    let curPutErr = null;
    let curTestResp = null;

    const makeEl = (id = "") => {
      const classes = new Set();
      const el = {
        id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 800, clientHeight: 600, offsetWidth: 260,
        selectedOptions: [], selectionStart: 0, selectionEnd: 0,
        classList: {
          add(...cs) { cs.forEach((c) => c && classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, f) { const on = f === undefined ? !classes.has(c) : Boolean(f); if (on) classes.add(c); else classes.delete(c); return on; },
          contains(c) { return classes.has(c); },
        },
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          (elListeners.get(k) || elListeners.set(k, []).get(k)).push(fn);
        },
        removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { el["attr_" + k] = String(v); },
        removeAttribute(k) { delete el["attr_" + k]; },
        focus() { ctx.document.activeElement = el; },
        select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
        setSelectionRange(s, e) { el.selectionStart = s; el.selectionEnd = e; },
        getBoundingClientRect() { return { left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }; },
        querySelector(s) {
          if (s === "#gh-pat-input") return getEl("#gh-pat-input");
          if (s === "#gh-branch-new-name") return getEl("#gh-branch-new-name");
          if (s === "#gh-bind-input") return getEl("#gh-bind-input");
          if (s === "#gh-search") return getEl("#gh-search");
          return getEl(s);
        },
        querySelectorAll: () => [],
        closest: () => null,
        showModal() { el.open = true; },
        close() { el.open = false; },
      };
      el.parentElement = el;
      el.parentNode = el;
      return el;
    };
    const getEl = (s) => {
      if (!els.has(s)) els.set(s, makeEl(s));
      return els.get(s);
    };
    for (const id of ["#app", "#login", "#v-collie", "#v-panel", "#v-devices", "#v-ext", "#detail", "#panel-body", "#confirm-dlg", "#confirm-form", "#confirm-ok", "#confirm-title", "#confirm-msg", "#confirm-sub", "#settings-form", "#settings-actions", "#settings-dirty-hint", "#super-input", "#github-pat-sec", "#gh-pat-input", "#proj-pop-menu", "#cmdk", "#cmdk-input", "#cmdk-list"]) {
      getEl(id);
    }
    const sf = getEl("#settings-form");
    for (const k of ["router_machine", "router_kind", "router_model", "router_effort", "router_args", "worker_machine", "worker_kind", "worker_model", "worker_effort", "worker_cwd", "rotate_pct", "dream_at", "notify_lark", "notify_level", "notify_webhook"]) {
      sf[k] = makeEl(`sf_${k}`);
      if (k.endsWith("_kind")) sf[k].value = "codex";
    }
    const loc = {
      href: "https://127.0.0.1/" + initHash,
      origin: "https://127.0.0.1",
      pathname: "/", search: "", hash: initHash, hostname: "127.0.0.1", protocol: "https:",
      replace(h) { this.hash = h; }, reload() {},
    };
    const ctx = {
      console,
      setTimeout: (fn, ms) => {
        if (ms >= 1000) {
          const t = globalThis.setTimeout(fn, ms);
          t.unref?.();
          return t;
        }
        return ms > 0 ? globalThis.setTimeout(fn, Math.min(ms, 5)) : (Promise.resolve().then(fn), 1);
      },
      clearTimeout: (id) => globalThis.clearTimeout(id),
      setInterval: () => 1,
      clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; },
      cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController,
      crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
      localStorage: { getItem: () => null, setItem() {} },
      sessionStorage: {
        getItem: (k) => sessStore.get(k) ?? null,
        setItem: (k, v) => sessStore.set(k, String(v)),
        removeItem: (k) => sessStore.delete(k),
      },
      location: loc,
      history: { state: { collieIdx: 0 }, replaceState(st, _, h) { if (h) loc.hash = h.startsWith("#") ? h : loc.hash; } },
      matchMedia: (q) => ({ matches: q.includes("min-width: 1200"), addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener() {}
        close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
      dispatchEvent() {},
      addEventListener() {},
      document: {
        hidden: false, title: "Collie", body: getEl("body"), documentElement: getEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn) {
          (docListeners.get(ev) || docListeners.set(ev, []).get(ev)).push(fn);
        },
        removeEventListener() {},
        dispatchEvent() {},
      },
      fetch: async (u, init = {}) => {
        const s = String(u);
        const method = String(init.method || "GET").toUpperCase();
        const body = init.body ? JSON.parse(init.body) : null;
        calls.push({ url: s, method, body });
        const jsonRes = (status, data) => ({ ok: status >= 200 && status < 300, status, statusText: String(status), type: "basic", headers: { get: () => "" }, json: async () => data });

        if (s === "/api/github/status" && method === "GET") return jsonRes(200, curPat);
        if (s === "/api/github/token" && method === "PUT") {
          if (curPutErr) return jsonRes(curPutErr.status, { ...curPat, ok: false, error_code: curPutErr.code });
          curPat = { configured: true, masked: "********", login: "octocat", tested_at: "2026-12-29T03:00:00Z", ok: true, error_code: "" };
          return jsonRes(200, curPat);
        }
        if (s === "/api/github/token" && method === "DELETE") {
          curPat = { configured: false, masked: "", login: "", tested_at: "", ok: false, error_code: "" };
          return jsonRes(200, curPat);
        }
        if (s === "/api/github/test" && method === "POST") {
          if (curTestResp) return jsonRes(curTestResp.status, curTestResp.data);
          return jsonRes(200, { ...curPat, tested_at: "2026-12-29T03:10:00Z" });
        }
        if (/\/api\/projects\/[^/]+\/git$/.test(s) && method === "GET") {
          if (curGitErr) return jsonRes(curGitErr.status, { error_code: curGitErr.code });
          return jsonRes(200, curGit);
        }
        if (/\/api\/projects\/[^/]+\/git\/(switch|create)$/.test(s) && method === "POST") {
          if (curGitWriteErr) {
            const errObj = curGitWriteErr;
            if (errObj.clearAfter) curGitWriteErr = null;
            return jsonRes(errObj.status, { error_code: errObj.code });
          }
          curGit = { ...curGit, branch: body.name, branches: [...new Set([...(curGit?.branches || []), body.name])] };
          return jsonRes(200, curGit);
        }
        if (/\/api\/projects\/[^/]+\/github\/bind$/.test(s) && method === "POST") {
          const pid = decodeURIComponent(s.split("/")[3]);
          if (body.action === "unbind") {
            curProjects = curProjects.map((p) => p.id === pid ? { ...p, github_repo: "", github_repo_id: 0 } : p);
          } else if (body.action === "refresh") {
            curProjects = curProjects.map((p) => p.id === pid ? { ...p, github_repo: "Tdcle/collie-renamed" } : p);
          } else {
            const repo = body.repo || curGit?.remotes?.[body.remote || "origin"] || "Tdcle/collie";
            curProjects = curProjects.map((p) => p.id === pid ? { ...p, github_repo: repo, github_repo_id: 42 } : p);
          }
          return jsonRes(200, { ok: true, project: curProjects.find((p) => p.id === pid) });
        }
        if (/\/api\/projects\/[^/]+\/github\/pulls\?/.test(s)) {
          if (curPullsErr) return jsonRes(curPullsErr.status, { error_code: curPullsErr.code });
          return jsonRes(200, pullsResp);
        }
        if (/\/api\/projects\/[^/]+\/github\/issues\?/.test(s)) {
          return jsonRes(200, issuesResp);
        }
        const dm = s.match(/\/api\/projects\/[^/]+\/github\/(pulls|issues)\/(\d+)$/);
        if (dm) {
          const key = `${dm[1]}:${dm[2]}`;
          return jsonRes(200, detailMap[key] || { item: { number: +dm[2], title: "Item", body: "" }, comments: [], comments_has_next: false, comments_error_code: "" });
        }
        if (/\/api\/projects\/[^/]+\/github\/dispatch$/.test(s) && method === "POST") {
          if (curDispatchFail) {
            curDispatchFail = false;
            return jsonRes(502, { error_code: "github_unreachable" });
          }
          return jsonRes(200, { entry: "e999", trigger: "t1000" });
        }
        if (s.includes("/api/super/settings")) {
          return jsonRes(200, {
            settings: {
              router_kind: "codex", router_machine: "", router_model: "gpt-5.4", router_effort: "medium",
              worker_kind: "codex", worker_machine: "wlc", worker_cwd: "~", worker_model: "gpt-5.4", worker_effort: "medium",
              rotate_pct: 60, dream_at: "04:00", notify_lark: true, notify_level: "normal", notify_webhook: "",
              roles: [],
            },
            policies: [], router_dir: "/home/ubuntu/.collie",
          });
        }
        if (s.includes("/api/models?")) return jsonRes(200, { default: "gpt-5.4", default_effort: "medium", models: [{ id: "gpt-5.4", label: "GPT-5.4", efforts: ["medium"] }] });
        if (s.includes("/api/super/lark")) return jsonRes(200, { ready: true, who: "Alice" });
        if (s.includes("/api/super")) return jsonRes(200, { router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
        if (s.includes("/api/external")) return jsonRes(200, { sessions: [] });
        if (s.includes("/api/history")) return jsonRes(200, { sessions: [] });
        if (s.includes("/api/quotas")) return jsonRes(200, { machines: [] });
        if (s.includes("/_local/info")) return jsonRes(200, { machine_id: "wlc", can_open: false, can_pick_dir: false });
        return jsonRes(200, { ok: true, machines, projects: curProjects, agents: [], shells: [], hubs: [], session_meta: {} });
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "route, openPanel, openSplit, isSplitOpen, buildCmdkItems, setReply, getProjRepoState, renderProjectRepoDOM, githubErrorText, safeGithubUrl, genDispatchClientId, bindSettings, settingsFormSnapshot, syncSettingsDirty"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 40));
    const emitPanel = async (ev, payload) => {
      if (payload?.target && typeof payload.target.closest !== "function") {
        payload.target.closest = () => null;
      }
      for (const fn of (elListeners.get(`#panel-body:${ev}`) || [])) await fn(payload);
    };
    const emitDoc = async (ev, payload) => {
      for (const fn of (docListeners.get(ev) || [])) await fn(payload);
    };
    const submitConfirm = async () => {
      assert.equal(getEl("#confirm-dlg").open, true, "Expected #confirm-dlg to open");
      for (const fn of (elListeners.get("#confirm-form:submit") || [])) await fn({ preventDefault() {} });
      await new Promise((r) => setTimeout(r, 20));
    };
    return {
      ctx, getEl, calls, sessStore, emitPanel, emitDoc, submitConfirm,
      setPutErr: (e) => { curPutErr = e; },
      setTestResp: (r) => { curTestResp = r; },
      setGit: (g) => { curGit = g; },
      setGitErr: (e) => { curGitErr = e; },
      setGitWriteErr: (e) => { curGitWriteErr = e; },
      setPullsErr: (e) => { curPullsErr = e; },
      setDispatchFail: (b) => { curDispatchFail = b; },
      setProjects: (ps) => { curProjects = ps; },
    };
  };

  // 1) GitHub PAT Card tests
  const patEnv = await createRepoHarness({ initHash: "#/settings" });
  const settingsHTML = patEnv.getEl("#panel-body").innerHTML;
  assert(settingsHTML.includes('id="github-pat-sec"') && settingsHTML.indexOf('id="github-pat-sec"') > settingsHTML.indexOf("</form>"),
    "GitHub PAT card must sit outside #settings-form");
  const patHTML = patEnv.getEl("#github-pat-sec").innerHTML;
  assert(patHTML.includes("@tdcle") && patHTML.includes("********") && patHTML.includes("上次检验"),
    "PAT card must show @login, masked suffix, and tested_at");
  assert(!patHTML.includes("ghp_"), "PAT card must never echo plaintext token");

  // PUT 400 preserves input value
  patEnv.setPutErr({ status: 400, code: "invalid_token" });
  patEnv.getEl("#gh-pat-input").value = "ghp_bad_token_value";
  await patEnv.emitPanel("submit", { target: { id: "gh-pat-form", querySelector: (s) => patEnv.getEl(s) }, preventDefault() {} });
  assert.equal(patEnv.getEl("#gh-pat-input").value, "ghp_bad_token_value", "Invalid PUT must preserve input value");

  // PUT 200 clears input value and updates @octocat
  patEnv.setPutErr(null);
  await patEnv.emitPanel("submit", { target: { id: "gh-pat-form", querySelector: (s) => patEnv.getEl(s) }, preventDefault() {} });
  assert.equal(patEnv.getEl("#gh-pat-input").value, "", "Successful PUT must clear #gh-pat-input");
  assert(patEnv.getEl("#github-pat-sec").innerHTML.includes("@octocat"), "Successful PUT must update @login badge");
  assert.equal(patEnv.getEl("#settings-actions").classList.contains("is-dirty"), false, "PAT save must not dirty #settings-form");

  // POST /api/github/test sends bodyless POST
  patEnv.setTestResp({ status: 200, data: { configured: true, masked: "********", login: "octocat", tested_at: "2026-12-29T03:20:00Z", ok: true, error_code: "" } });
  await patEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-pat]" ? { dataset: { ghPat: "test" } } : null } });
  const testCall = patEnv.calls.find((c) => c.url === "/api/github/test");
  assert(testCall && testCall.method === "POST" && testCall.body === null, "POST /api/github/test must be bodyless");

  // DELETE requires #confirm-dlg confirmation
  await patEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-pat]" ? { dataset: { ghPat: "clear" } } : null } });
  assert(!patEnv.calls.some((c) => c.method === "DELETE"), "DELETE must not fire before #confirm-dlg approval");
  await patEnv.submitConfirm();
  assert(patEnv.calls.some((c) => c.url === "/api/github/token" && c.method === "DELETE"), "DELETE must fire after #confirm-dlg approval");

  // ?focus=github highlights #github-pat-sec
  patEnv.ctx.location.hash = "#/settings/collie?focus=github";
  patEnv.ctx.fixture.route();
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(patEnv.getEl("#github-pat-sec").classList.contains("is-focus"), true, "?focus=github must highlight #github-pat-sec");

  // #/hooks remains intact
  patEnv.ctx.location.hash = "#/hooks";
  patEnv.ctx.fixture.route();
  await new Promise((r) => setTimeout(r, 25));
  assert(patEnv.getEl("#panel-body").innerHTML.includes("policies") || patEnv.getEl("#panel-body").innerHTML.includes("save-policies"),
    "#/hooks must remain untouched");

  // 2) Project Repo Page (#/project/<id>) entry points, split-pane auto-close, branch guards, PR/Issue, dispatch
  const pullsFixture = {
    items: [{
      number: 77, title: "Fix streaming flicker", state: "open", draft: false, updated_at: "2026-12-29T02:00:00Z",
      html_url: "https://github.com/Tdcle/collie/pull/77", user: { login: "alice" }, comments: 4,
      head: { ref: "feat/stream", sha: "aaaa" }, base: { ref: "main", sha: "bbbb" },
    }],
    page: 1, per_page: 20, has_next: true,
  };
  const prDetail = {
    item: { ...pullsFixture.items[0], body: "Body <script>alert(1)</script> **bold**", html_url: "https://evil.example/x" },
    comments: [
      { user: { login: "u1" }, body: "c1", created_at: "2026-12-29T01:00:00Z" },
      { user: { login: "u2" }, body: "c2", created_at: "2026-12-29T01:10:00Z" },
      { user: { login: "u3" }, body: "c3", created_at: "2026-12-29T01:20:00Z" },
      { user: { login: "u4" }, body: "c4", created_at: "2026-12-29T01:30:00Z" },
    ],
    comments_has_next: true,
    comments_error_code: "",
    ci: { state: "failure", sources: { checks: "failure" }, errors: {} },
  };
  const repoEnv = await createRepoHarness({
    initHash: "#/collie",
    pullsResp: pullsFixture,
    issuesResp: { items: [], page: 1, per_page: 20, has_next: true },
    detailMap: { "pulls:77": prDetail },
  });
  // Entry point 1: ⌘K item
  const cmdkGroups = repoEnv.ctx.fixture.buildCmdkItems("Collie");
  const repoCmd = cmdkGroups.flatMap((g) => g[1]).find((it) => it.key === "project-repo/prj_1");
  assert(repoCmd, "⌘K must include 项目仓库 entry");

  // Open desktop split pane on #/collie, then click .proj-repo-btn -> split pane auto-closes
  repoEnv.ctx.fixture.openSplit({ kind: "ext", id: "cx-1", href: "#/x/cx-1" });
  assert.equal(repoEnv.ctx.fixture.isSplitOpen(), true);
  await repoEnv.emitDoc("click", {
    defaultPrevented: false, button: 0, preventDefault() {}, stopPropagation() {},
    target: { closest: (s) => s === "[data-proj-repo]" ? { dataset: { projRepo: "prj_1" } } : null },
  });
  repoEnv.ctx.fixture.route();
  await new Promise((r) => setTimeout(r, 35));
  assert.equal(repoEnv.ctx.location.hash, "#/project/prj_1", ".proj-repo-btn must navigate to #/project/prj_1");
  assert.equal(repoEnv.ctx.fixture.isSplitOpen(), false, "Navigating to #/project/<id> must auto-close desktop split pane");

  // Entry point 2: #proj-pop-menu [data-pact="repo"]
  repoEnv.ctx.location.hash = "#/collie";
  repoEnv.ctx.fixture.route();
  await new Promise((r) => setTimeout(r, 15));
  await repoEnv.emitDoc("click", {
    defaultPrevented: false, button: 0, preventDefault() {}, stopPropagation() {},
    target: { closest: (s) => s === "[data-pmenu]" ? { dataset: { pmenu: "prj_1" }, classList: { add() {}, remove() {} }, getBoundingClientRect: () => ({ right: 100, bottom: 100, top: 80 }) } : null },
  });
  await repoEnv.emitDoc("click", {
    defaultPrevented: false, button: 0, preventDefault() {}, stopPropagation() {},
    target: { closest: (s) => s === "#proj-pop-menu [data-pact]" ? { dataset: { pact: "repo" } } : null },
  });
  repoEnv.ctx.fixture.route();
  await new Promise((r) => setTimeout(r, 35));
  assert.equal(repoEnv.ctx.location.hash, "#/project/prj_1", "#proj-pop-menu [data-pact=repo] must navigate to #/project/prj_1");

  // Verify branch switch sends exact {name, expected_head}
  await repoEnv.emitPanel("change", { target: { id: "gh-branch-sel", value: "feat/ui" } });
  await new Promise((r) => setTimeout(r, 20));
  const swCall = repoEnv.calls.find((c) => c.url.endsWith("/git/switch"));
  assert.deepEqual(swCall.body, { name: "feat/ui", expected_head: "0123456789abcdef0123456789abcdef01234567" });

  // Verify head_changed triggers ONE read-only GET refresh and NEVER auto-retries write POST
  const gitGetsBefore = repoEnv.calls.filter((c) => c.url.endsWith("/git") && c.method === "GET").length;
  const gitPostsBefore = repoEnv.calls.filter((c) => c.url.endsWith("/git/switch") && c.method === "POST").length;
  repoEnv.setGitWriteErr({ status: 409, code: "head_changed", clearAfter: true });
  await repoEnv.emitPanel("change", { target: { id: "gh-branch-sel", value: "main" } });
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(repoEnv.calls.filter((c) => c.url.endsWith("/git/switch") && c.method === "POST").length, gitPostsBefore + 1, "head_changed must NOT auto-retry write POST");
  assert.equal(repoEnv.calls.filter((c) => c.url.endsWith("/git") && c.method === "GET").length, gitGetsBefore + 1, "head_changed must perform one read-only GET refresh");
  assert(repoEnv.getEl("#panel-body").innerHTML.includes("本地 HEAD 已发生变化"), "head_changed banner must display clear Chinese message");

  // Branch error banners: dirty_worktree, workspace_busy, node_upgrade_required
  for (const [code, needle] of [
    ["dirty_worktree", "未提交改动"],
    ["workspace_busy", "正被运行中的任务占用"],
    ["node_upgrade_required", "升级节点"],
  ]) {
    repoEnv.setGitErr({ status: 409, code });
    await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-act]" ? { dataset: { ghAct: "git-refresh" } } : null } });
    await new Promise((r) => setTimeout(r, 20));
    assert(repoEnv.getEl("#panel-body").innerHTML.includes(needle), `Branch error ${code} must render message containing ${needle}`);
  }
  repoEnv.setGitErr(null);

  // Refresh must distinguish active workers from leftover changes without relaxing the guard.
  const refreshGit = async (dirty, active_workers) => {
    repoEnv.setGit({ head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main"], dirty, active_workers, remotes: { origin: "Tdcle/collie" } });
    await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-act]" ? { dataset: { ghAct: "git-refresh" } } : null } });
    await new Promise((r) => setTimeout(r, 20));
    return repoEnv.getEl("#panel-body").innerHTML;
  };
  const cleanHTML = await refreshGit(false, ["ota"]);
  assert(cleanHTML.includes("工作区干净") && !cleanHTML.includes("助手执行中"));
  const busyHTML = await refreshGit(true, ["ota", "<worker>"]);
  assert(busyHTML.includes("助手执行中") && busyHTML.includes("助手 ota、&lt;worker&gt; 正在此主工作区执行"));
  assert(!busyHTML.includes("<worker>") && busyHTML.includes("请刷新分支状态"));
  for (const workers of [[], undefined]) {
    const dirtyHTML = await refreshGit(true, workers);
    assert(dirtyHTML.includes("当前工作区有未提交改动，已禁止切换或新建分支。") && !dirtyHTML.includes("助手执行中"));
    for (const html of [dirtyHTML, busyHTML]) {
      assert.match(html, /id="gh-branch-sel"[^>]*disabled/);
      assert(html.includes('data-gh-act="create-toggle" disabled'), "Dirty worktree must disable + 新建");
    }
  }

  // Accordion PR detail: XSS-safe md(), CI failure highlights 修 CI, max 3 comments, safeGithubUrl drops evil link
  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-item]" ? { dataset: { ghItem: "77" } } : null } });
  await new Promise((r) => setTimeout(r, 30));
  const accHTML = repoEnv.getEl("#panel-body").innerHTML;
  assert(!accHTML.includes("<script>") && accHTML.includes("&lt;script&gt;"), "PR body must escape HTML safely via md()");
  assert(accHTML.includes("gh-btn-ci-fail"), "CI failure must highlight 修 CI button");
  assert(!accHTML.includes("u1") && accHTML.includes("u2") && accHTML.includes("u3") && accHTML.includes("u4"), "Must show only the last 3 comments");
  assert(!accHTML.includes("https://evil.example"), "safeGithubUrl must reject non-github.com URLs");
  assert.equal(repoEnv.ctx.fixture.safeGithubUrl("https://github.com/Tdcle/collie/pull/77"), "https://github.com/Tdcle/collie/pull/77");

  // Dispatch: preserves #super-input / replyTo / sessionStorage draft, reuses 32-hex client_id on transient failure, clears on 200
  repoEnv.getEl("#super-input").value = "keep my draft";
  repoEnv.sessStore.set("collie.superDraft", JSON.stringify({ text: "keep my draft", re: { entry: "e1", who: "Collie", text: "q" } }));
  repoEnv.ctx.fixture.setReply({ entry: "e1", who: "Collie", text: "q" }, { focus: false });
  repoEnv.setDispatchFail(true);
  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-dispatch]" ? { dataset: { ghDispatch: "ci", kind: "pull", num: "77" } } : null } });
  await repoEnv.submitConfirm();
  const d1 = repoEnv.calls.filter((c) => c.url.endsWith("/github/dispatch"))[0];
  assert.deepEqual(Object.keys(d1.body).sort(), ["client_id", "kind", "number"], "Dispatch body must contain ONLY kind, number, client_id");
  assert.match(d1.body.client_id, /^[0-9a-f]{32}$/, "client_id must be 32 lowercase hex chars");

  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-dispatch]" ? { dataset: { ghDispatch: "ci", kind: "pull", num: "77" } } : null } });
  await repoEnv.submitConfirm();
  const d2 = repoEnv.calls.filter((c) => c.url.endsWith("/github/dispatch"))[1];
  assert.equal(d2.body.client_id, d1.body.client_id, "Transient dispatch retry must reuse client_id");
  assert.equal(repoEnv.ctx.location.hash, "#/collie", "Successful dispatch must navigate to #/collie");
  assert.equal(repoEnv.getEl("#super-input").value, "keep my draft", "Dispatch must not clobber #super-input draft");
  assert(repoEnv.sessStore.get("collie.superDraft")?.includes("keep my draft"), "Dispatch must not clobber sessionStorage draft");

  // Issue tab empty-page has_next pagination
  repoEnv.ctx.location.hash = "#/project/prj_1";
  repoEnv.ctx.fixture.route();
  await new Promise((r) => setTimeout(r, 25));
  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-tab]" ? { dataset: { ghTab: "issues" } } : null } });
  await new Promise((r) => setTimeout(r, 25));
  assert(repoEnv.getEl("#panel-body").innerHTML.includes("本页都是已过滤条目"), "Empty issue page with has_next=true must show next-page hint");

  // Degraded states: token_required, invalid_token, not_git_repo, repo_renamed, Win offline (branch greyed out, PR/Issue still works)
  repoEnv.setGitErr({ status: 400, code: "not_git_repo" });
  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-act]" ? { dataset: { ghAct: "git-refresh" } } : null } });
  await new Promise((r) => setTimeout(r, 20));
  assert(repoEnv.getEl("#panel-body").innerHTML.includes("非 Git 目录"), "not_git_repo must display 非 Git 目录");
  repoEnv.setGitErr(null);

  repoEnv.setPullsErr({ status: 400, code: "token_required" });
  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-tab]" ? { dataset: { ghTab: "pulls" } } : null } });
  await new Promise((r) => setTimeout(r, 25));
  assert(repoEnv.getEl("#panel-body").innerHTML.includes("#/settings/collie?focus=github"), "token_required must link to #/settings/collie?focus=github");

  repoEnv.setPullsErr({ status: 400, code: "invalid_token" });
  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-act]" ? { dataset: { ghAct: "items-refresh" } } : null } });
  await new Promise((r) => setTimeout(r, 25));
  const invHTML = repoEnv.getEl("#panel-body").innerHTML;
  assert(invHTML.includes("检查 GitHub PAT") && invHTML.includes("#/settings/collie?focus=github"), "invalid_token must show 检查 GitHub PAT linking to #/settings/collie?focus=github");

  repoEnv.setPullsErr({ status: 409, code: "repo_renamed" });
  await repoEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-act]" ? { dataset: { ghAct: "items-refresh" } } : null } });
  await new Promise((r) => setTimeout(r, 25));
  assert(repoEnv.getEl("#panel-body").innerHTML.includes("data-gh-bind-refresh"), "repo_renamed must show refresh repo button");

  // CI unknown with ci.errors must never falsely report CI 通过
  const ciErrEnv = await createRepoHarness({
    initHash: "#/project/prj_1",
    pullsResp: pullsFixture,
    detailMap: {
      "pulls:77": {
        item: pullsFixture.items[0],
        comments: [],
        comments_has_next: false,
        comments_error_code: "",
        ci: { state: "success", sources: { statuses: "success" }, errors: { checks: "rate_limited" } },
      },
    },
  });
  await ciErrEnv.emitPanel("click", { target: { closest: (s) => s === "[data-gh-item]" ? { dataset: { ghItem: "77" } } : null } });
  await new Promise((r) => setTimeout(r, 30));
  const ciErrHTML = ciErrEnv.getEl("#panel-body").innerHTML;
  assert(ciErrHTML.includes("CI 状态未知") && ciErrHTML.includes("is-attn") && !ciErrHTML.includes("CI 通过"),
    "ci.errors must render CI 状态未知 (is-attn) and never falsely render CI 通过");

  const offEnv = await createRepoHarness({
    initHash: "#/project/prj_1",
    machines: [
      { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex"] },
      { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\alice", local: false, online: false, agents: ["codex"] },
    ],
    gitErr: { status: 503, code: "machine_offline" },
    pullsResp: pullsFixture,
  });
  const offHTML = offEnv.getEl("#panel-body").innerHTML;
  assert(offHTML.includes("gh-branch-card is-offline"), "Offline machine must grey out branch card");
  assert(offHTML.includes("Fix streaming flicker"), "Offline machine must keep PR/Issue card usable");

  // Non-origin remote bind
  const remEnv = await createRepoHarness({
    initHash: "#/project/prj_1",
    projects: [{ id: "prj_1", name: "Collie", machine: "wlc", cwd: "C:\\repo\\collie", kind: "codex" }],
    gitResp: { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main"], dirty: false, remotes: { upstream: "Tdcle/collie" } },
  });
  assert(remEnv.getEl("#panel-body").innerHTML.includes('data-gh-bind-remote="upstream"'), "Non-origin remote must bind using detected remote name");

  // CSS contract assertions (touch target >=28px, zero drawer, inline stream-tail caret)
  const ghCSS = fs.readFileSync("web/css/06-project-github.css", "utf8");
  assert(ghCSS.includes("@media (hover: none)") && ghCSS.includes("min-width: 28px") && ghCSS.includes("min-height: 28px"), "Touch .proj-act must be >=28px");
  assert(!/drawer|side-sheet/i.test(ghCSS), "Zero drawer CSS allowed");
  const convCSS = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  assert(convCSS.includes(".msg.assistant.streaming > .stream-tail"), "Streaming caret CSS must target .stream-tail");
}

async function runDualStateStreamingAndRecoveryTests() {
  // Minimal DOM node supporting real child-list identity checks (===)
  const makeNode = (tag = "div", id = "") => {
    const classes = new Set();
    const n = {
      nodeType: 1, tagName: tag.toUpperCase(), id, hidden: false, value: "", textContent: "", title: "", href: "",
      dataset: {}, style: { setProperty() {} }, scrollTop: 0, scrollHeight: 800, clientHeight: 600,
      selectedOptions: [], selectionStart: 0, selectionEnd: 0,
      children: [],
      _html: "",
      classList: {
        add(...cs) { cs.forEach((c) => c && classes.add(c)); },
        remove(...cs) { cs.forEach((c) => classes.delete(c)); },
        toggle(c, f) { const on = f === undefined ? !classes.has(c) : Boolean(f); if (on) classes.add(c); else classes.delete(c); return on; },
        contains(c) { return classes.has(c); },
      },
      get className() { return [...classes].join(" "); },
      set className(v) { classes.clear(); String(v || "").split(/\s+/).filter(Boolean).forEach((c) => classes.add(c)); },
      get childElementCount() { return n.children.length; },
      get lastElementChild() { return n.children[n.children.length - 1] || null; },
      get innerHTML() { return n._html; },
      set innerHTML(v) {
        n._html = String(v || "");
        n.children = [];
        if (n.classList.contains("msg") && n._html.includes("stream-frozen")) {
          const f = makeNode("div"); f.className = "stream-frozen";
          const t = makeNode("div"); t.className = "stream-tail";
          n.children.push(f, t);
        }
      },
      appendChild(child) { n.children.push(child); child.parentNode = n; return child; },
      append(...items) { items.forEach((it) => typeof it === "object" && it && n.appendChild(it)); },
      remove() {
        if (!n.parentNode) return;
        const idx = n.parentNode.children.indexOf(n);
        if (idx >= 0) n.parentNode.children.splice(idx, 1);
      },
      addEventListener() {}, removeEventListener() {}, setAttribute() {}, removeAttribute() {},
      after() {}, before() {}, replaceWith() {}, insertAdjacentHTML() {},
      focus() {}, blur() {}, select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      setSelectionRange(s, e) { n.selectionStart = s; n.selectionEnd = e; },
      showModal() { n.open = true; }, close() { n.open = false; },
      getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 400, width: 400, height: 40 }),
      closest: () => null,
      querySelector(s) {
        if (s === ".stream-frozen") return n.children.find((c) => c.classList.contains("stream-frozen")) || null;
        if (s === ".stream-tail") return n.children.find((c) => c.classList.contains("stream-tail")) || null;
        if (String(s || "").startsWith("[data-anchor-key")) return null;
        return getEl(`${n.id}::${s}`);
      },
      querySelectorAll: () => [],
    };
    n.parentElement = n;
    return n;
  };

  const els = new Map();
  const getEl = (s) => { if (!els.has(s)) els.set(s, makeNode("div", s)); return els.get(s); };
  getEl("#login").hidden = true;
  const docListeners = new Map();
  const winListeners = new Map();
  const esInstances = [];
  let extDrawESCount = 0;

  class FakeES {
    static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.handlers = new Map();
      this.onopen = null;
      this.onerror = null;
      esInstances.push(this);
      if (url.includes("/api/external/") && url.includes("/chat")) extDrawESCount++;
    }
    addEventListener(name, fn) { (this.handlers.get(name) || this.handlers.set(name, []).get(name)).push(fn); }
    removeEventListener() {}
    emit(name, data) { for (const fn of (this.handlers.get(name) || [])) fn({ type: name, data: typeof data === "string" ? data : JSON.stringify(data) }); }
    close() { this.readyState = 2; }
  }

  let rafSeq = 0;
  const rafQueue = [];
  const drainRAF = () => {
    while (rafQueue.length) {
      const item = rafQueue.shift();
      item.fn();
    }
  };
  let nowMs = 1_900_000_000_000;
  const RealDate = Date;
  class FakeDate extends RealDate {
    constructor(...a) { super(...(a.length ? a : [nowMs])); }
    static now() { return nowMs; }
  }
  const intervalFns = [];
  const ctx = {
    console, Date: FakeDate,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: (fn, ms) => { intervalFns.push({ fn, ms }); return intervalFns.length; },
    clearInterval() {},
    requestAnimationFrame: (fn) => { const id = ++rafSeq; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { const idx = rafQueue.findIndex((x) => x.id === id); if (idx >= 0) rafQueue.splice(idx, 1); },
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController,
    crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { href: "https://127.0.0.1/#/x/cx-1", origin: "https://127.0.0.1", pathname: "/", search: "", hash: "#/x/cx-1", hostname: "127.0.0.1", protocol: "https:", replace(h) { this.hash = h; }, reload() {} },
    history: { state: { collieIdx: 0 }, replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: FakeES,
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {},
    addEventListener(ev, fn) { (winListeners.get(ev) || winListeners.set(ev, []).get(ev)).push(fn); },
    document: {
      hidden: false, title: "Collie", body: getEl("body"), documentElement: getEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeNode(t),
      addEventListener(ev, fn) { (docListeners.get(ev) || docListeners.set(ev, []).get(ev)).push(fn); },
      removeEventListener() {},
      dispatchEvent() {},
    },
    fetch: async (u) => {
      const s = String(u);
      const res = (data) => ({ ok: true, status: 200, type: "basic", headers: { get: () => "" }, json: async () => data });
      if (s.includes("/api/external")) return res({ sessions: [{ id: "cx-1", kind: "codex", session: "s1", live: true, status: "working", can_send: true, cwd: "/tmp/a" }] });
      if (s.includes("/api/super")) return res({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
      if (s.includes("/api/models")) return res({ default: "gpt-5", models: [] });
      return res({ ok: true, machines: [{ id: "", name: "Hub", local: true, online: true }], agents: [{ pane_id: "p1", name: "w1", kind: "codex", status: "working", is_agent: true, cwd: "/tmp" }], shells: [], projects: [], hubs: [], session_meta: {} });
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "splitStreamingSegments, updateStreamingBubble, mdCache, drawThread, createFrameScheduler"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));
  drainRAF();

  // 1) splitStreamingSegments freezes completed paragraphs & closed fences, keeps open fence/tail mutable
  const seg1 = ctx.fixture.splitStreamingSegments("Para 1\n\n```js\nconst a = 1;\n```\n\nStill typing");
  assert.deepEqual([...seg1.frozen], ["Para 1", "```js\nconst a = 1;\n```"]);
  assert.equal(seg1.tail, "Still typing");
  const segOpen = ctx.fixture.splitStreamingSegments("Intro\n\n```js\nconst x = 1;");
  assert.deepEqual([...segOpen.frozen], ["Intro"]);
  assert.equal(segOpen.tail, "```js\nconst x = 1;");

  // 2) Tail-Only in-place update preserves frozen .stream-seg DOM node identity & writes zero mdCache entries
  ctx.fixture.mdCache.clear();
  const bubble = makeNode("div");
  bubble.className = "msg assistant streaming";
  ctx.fixture.updateStreamingBubble(bubble, "First para\n\nSecond growing");
  const frozenEl = bubble.querySelector(".stream-frozen");
  const tailEl = bubble.querySelector(".stream-tail");
  const firstSegNode = frozenEl.children[0];
  assert(firstSegNode, "Expected first frozen segment node");
  ctx.fixture.updateStreamingBubble(bubble, "First para\n\nSecond para done\n\nThird tail");
  assert.equal(frozenEl.children[0], firstSegNode, "Frozen .stream-seg DOM node identity must be preserved across streaming updates");
  assert.equal(frozenEl.children.length, 2, "Second completed paragraph should freeze incrementally");
  assert(tailEl.innerHTML.includes("Third tail"), "Tail should update in place");
  assert.equal(ctx.fixture.mdCache.size, 0, "Streaming bubble updates must never write to mdCache");

  // 3) 70ms throttle + document.hidden pause + single-frame foreground flush (extStream + liveEv)
  const extES = esInstances.find((e) => e.url.includes("/api/external/cx-1/chat"));
  assert(extES, "Expected extStream EventSource for cx-1");
  const xThread = getEl("#x-thread");
  nowMs += 200;
  extES.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", text: "Hi" }], earlier: 0 });
  assert.equal(rafQueue.length, 1, "First visible extStream patch must schedule 1 rAF");
  drainRAF();
  const beforeHiddenHTML = xThread.innerHTML;
  ctx.document.hidden = true;
  extES.emit("streaming", { text: "Hidden delta 1", phase: "" });
  extES.emit("streaming", { text: "Hidden delta 2", phase: "" });
  extES.emit("status", { live: true, status: "working", can_send: true });
  assert.equal(rafQueue.length, 0, "Hidden tab must not enqueue rAF redraws");
  assert.equal(xThread.innerHTML, beforeHiddenHTML, "Hidden tab must not mutate #x-thread DOM");

  // Return to foreground: flushes latest snapshot in a single frame
  ctx.document.hidden = false;
  for (const fn of (docListeners.get("visibilitychange") || [])) fn();
  assert.equal(rafQueue.length, 1, "Returning to foreground must flush dirty state in a single frame");
  drainRAF();
  assert(xThread.innerHTML.includes("Hidden delta 2") && !xThread.innerHTML.includes("Hidden delta 1"),
    "Foreground flush must paint only the latest snapshot");

  // data-anchor-key stays stable across streaming delta updates on the same turn
  const anchorOf = (html) => (html.match(/class="msg assistant streaming" data-anchor-key="([^"]+)"/) || [])[1] || "";
  const anchorBefore = anchorOf(xThread.innerHTML);
  nowMs += 200;
  extES.emit("streaming", { text: "Hidden delta 2\n\nSecond paragraph", phase: "" });
  assert.equal(rafQueue.length, 1, "Visible streaming delta must enqueue 1 rAF");
  drainRAF();
  const anchorAfter = anchorOf(xThread.innerHTML);
  assert(anchorBefore && anchorBefore === anchorAfter, `Expected stable data-anchor-key across streaming deltas, got ${anchorBefore} vs ${anchorAfter}`);

  // liveEv "state" pauses renderHead/superScheduler while hidden and flushes once on visibilitychange
  const liveES = esInstances.find((e) => e.url.includes("/api/events"));
  assert(liveES, "Expected liveEv EventSource for /api/events");
  const sessionListEl = getEl("#session-list");
  const listBefore = sessionListEl.innerHTML;
  ctx.document.hidden = true;
  liveES.emit("state", {
    machines: [{ id: "", name: "Hub", local: true, online: true }],
    agents: [{ pane_id: "p1", name: "w1-blocked", kind: "codex", status: "blocked", is_agent: true, cwd: "/tmp" }],
    shells: [], projects: [], hubs: [], session_meta: {},
  });
  assert.equal(rafQueue.length, 0, "Hidden tab must not enqueue rAF for liveEv state");
  assert.equal(sessionListEl.innerHTML, listBefore, "Hidden tab must not redraw sidebar on liveEv state");
  ctx.document.hidden = false;
  for (const fn of (docListeners.get("visibilitychange") || [])) fn();
  assert.equal(rafQueue.length, 1, "Returning to foreground must flush liveEv state in a single frame");
  drainRAF();
  assert(sessionListEl.innerHTML.includes("w1-blocked"), "Foreground flush must apply latest liveEv state snapshot");

  // 4) extStream silent recovery on pageshow (persisted), online, and watchdog without SKELETON
  const prevCount = extDrawESCount;
  nowMs += 25000;
  for (const fn of (winListeners.get("pageshow") || [])) fn({ persisted: true });
  assert.equal(extDrawESCount, prevCount + 1, "pageshow persisted must silently reconnect extStream");
  assert(!xThread.innerHTML.includes("thread-skel"), "Silent reconnect must never reset #x-thread to SKELETON");

  nowMs += 4000;
  for (const fn of (winListeners.get("online") || [])) fn();
  assert.equal(extDrawESCount, prevCount + 2, "online must silently reconnect extStream");

  nowMs += 40000;
  const wd = intervalFns.find((x) => x.ms === 15000);
  assert(wd, "Expected 15s watchdog interval");
  for (const it of intervalFns.filter((x) => x.ms === 15000)) it.fn();
  assert.equal(extDrawESCount, prevCount + 3, "Watchdog timeout must silently reconnect zombie extStream");
}

async function runComposerProjectCapsuleTests() {
  const createHarness = async ({
    localInit = {},
    machines = [
      { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex", "agy"] },
      { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\alice", local: false, online: true, agents: ["codex"] },
      { id: "mac-off", name: "Mac", os: "darwin/arm64", home: "/Users/alice", local: false, online: false, agents: ["codex", "agy"] },
    ],
    projects = [
      { id: "prj_hub", name: "CollieHub", machine: "", cwd: "/home/ubuntu/collie", kind: "codex", github_repo: "Tdcle/collie", github_repo_id: 42 },
      { id: "prj_win", name: "CollieWin", machine: "wlc", cwd: "C:\\work\\collie", kind: "codex", github_repo: "Tdcle/collie", github_repo_id: 42 },
      { id: "prj_off", name: "OfflineProj", machine: "mac-off", cwd: "/Users/alice/app", kind: "codex" },
      { id: "prj_rem!hub2", name: "RemoteHubProj", machine: "m1!hub2", cwd: "/remote/app", kind: "codex", hub: "hub2" },
    ],
    reposPages = {},
    reposHeaders = {},
    reposErr = null,
    inspectHandler = null,
    projectGitHandler = null,
    repoBranchesHandler = null,
    registerHandler = null,
    bindHandler = null,
    sayHandler = null,
  } = {}) => {
    const els = new Map();
    const docListeners = new Map();
    const elListeners = new Map();
    const localMap = new Map(Object.entries(localInit));
    const sessMap = new Map();
    const calls = [];
    let curMachines = machines.map((m) => ({ ...m }));
    let curProjects = projects.map((p) => ({ ...p }));
    let curReposErr = reposErr;
    let curReposPages = reposPages;
    let curReposHeaders = reposHeaders;
    let curInspect = inspectHandler;
    let curProjectGit = projectGitHandler;
    let curRepoBranches = repoBranchesHandler;
    let curRegister = registerHandler;
    let curBind = bindHandler;
    let curSay = sayHandler;

    const makeEl = (id = "") => {
      const classes = new Set();
      const attrs = new Map();
      const el = {
        id, hidden: false, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 800, clientHeight: 600, offsetWidth: 260,
        selectedOptions: [], selectionStart: 0, selectionEnd: 0,
        classList: {
          add(...cs) { cs.forEach((c) => c && classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, f) { const on = f === undefined ? !classes.has(c) : Boolean(f); if (on) classes.add(c); else classes.delete(c); return on; },
          contains(c) { return classes.has(c); },
        },
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          (elListeners.get(k) || elListeners.set(k, []).get(k)).push(fn);
        },
        removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(k, String(v)); el["attr_" + k] = String(v); },
        getAttribute(k) { return attrs.get(k) ?? null; },
        removeAttribute(k) { attrs.delete(k); delete el["attr_" + k]; },
        focus() { ctx.document.activeElement = el; },
        select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
        setSelectionRange(s, e) { el.selectionStart = s; el.selectionEnd = e; },
        getBoundingClientRect() { return { left: 0, top: 0, right: 200, bottom: 40, width: 80, height: 32 }; },
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        closest: () => null,
        showModal() { el.open = true; },
        close() {
          el.open = false;
          for (const fn of (elListeners.get(`${id}:close`) || [])) fn({ target: el });
        },
      };
      el.parentElement = el;
      el.parentNode = el;
      return el;
    };
    const getEl = (s) => {
      if (!els.has(s)) els.set(s, makeEl(s));
      return els.get(s);
    };
    for (const id of [
      "#app", "#login", "#v-collie", "#v-panel", "#v-devices", "#v-ext", "#detail", "#super-composer", "#super-input", "#super-thread",
      "#composer-proj-wrap", "#composer-proj-btn", "#composer-proj-ico", "#composer-proj-kind", "#composer-proj-label", "#composer-proj-sep", "#composer-proj-branch", "#composer-proj-badge", "#composer-proj-clear",
      "#composer-proj-dlg", "#cp-dlg-cur", "#cp-dlg-close", "#cp-tabs", "#cp-tab-registered", "#cp-tab-local", "#cp-tab-github", "#cp-tab-reg-cnt", "#cp-search-bar", "#cp-search-input", "#cp-search-scope", "#cp-dlg-body",
      "#dir-picker-dlg", "#dp-machine-pill", "#dir-roots", "#dir-crumbs", "#dir-tree", "#dir-mkdir-row", "#dir-picker-error", "#dp-selected",
      "#dir-picker-confirm", "#dir-picker-close", "#dir-picker-cancel", "#dir-up", "#dir-mkdir-btn", "#dir-mkdir-ok", "#dir-mkdir-cancel", "#dir-mkdir-input",
      "#t-auto-pill", "#cbar-label", "#t-reset", "#t-machine", "#t-kind", "#t-model", "#t-effort", "#re-draft", "#toasts",
      "#confirm-dlg", "#confirm-form", "#confirm-ok", "#confirm-title", "#confirm-msg", "#confirm-sub", "#panel-body",
    ]) {
      getEl(id);
    }
    getEl("#t-machine")._pick = makeEl("#t-machine-pick");
    getEl("#t-kind")._pick = makeEl("#t-kind-pick");
    getEl("#t-model")._pick = makeEl("#t-model-pick");
    getEl("#t-effort")._pick = makeEl("#t-effort-pick");
    const toastList = [];
    getEl("#toasts").append = (el) => { toastList.push(el.textContent || ""); };

    const loc = {
      href: "https://127.0.0.1/#/collie",
      origin: "https://127.0.0.1",
      pathname: "/", search: "", hash: "#/collie", hostname: "127.0.0.1", protocol: "https:",
      replace(h) { this.hash = h; }, reload() {},
    };
    const ctx = {
      console,
      setTimeout: (fn, ms) => {
        if (ms >= 1000) {
          const t = globalThis.setTimeout(fn, ms);
          t.unref?.();
          return t;
        }
        return ms > 0 ? globalThis.setTimeout(fn, Math.min(ms, 5)) : (Promise.resolve().then(fn), 1);
      },
      clearTimeout: (id) => globalThis.clearTimeout(id),
      setInterval: () => 1,
      clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; },
      cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController,
      crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
      localStorage: {
        getItem: (k) => localMap.has(k) ? localMap.get(k) : null,
        setItem: (k, v) => localMap.set(k, String(v)),
        removeItem: (k) => localMap.delete(k),
      },
      sessionStorage: {
        getItem: (k) => sessMap.has(k) ? sessMap.get(k) : null,
        setItem: (k, v) => sessMap.set(k, String(v)),
        removeItem: (k) => sessMap.delete(k),
      },
      location: loc,
      history: { state: { collieIdx: 0 }, replaceState(_, __, h) { if (h) loc.hash = h.startsWith("#") ? h : loc.hash; } },
      matchMedia: (q) => ({ matches: q.includes("min-width: 1200"), addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener() {}
        close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
      dispatchEvent() {},
      addEventListener() {},
      document: {
        hidden: false, title: "Collie", body: getEl("body"), documentElement: getEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn) { (docListeners.get(ev) || docListeners.set(ev, []).get(ev)).push(fn); },
        removeEventListener() {},
        dispatchEvent() {},
      },
      fetch: async (u, init = {}) => {
        const s = String(u);
        const method = String(init.method || "GET").toUpperCase();
        const body = init.body ? JSON.parse(init.body) : null;
        calls.push({ url: s, method, body });
        const jsonRes = (status, data, hdrs = {}) => ({
          ok: status >= 200 && status < 300,
          status,
          statusText: String(status),
          type: "basic",
          headers: { get: (k) => hdrs[k] ?? hdrs[String(k).toLowerCase()] ?? "" },
          json: async () => data,
        });
        const rbm = s.match(/^\/api\/github\/repos\/([^/]+)\/([^/]+)\/branches(?:\?(.*))?$/);
        if (rbm && method === "GET") {
          const owner = decodeURIComponent(rbm[1]);
          const repo = decodeURIComponent(rbm[2]);
          const qp = new URL(s, "https://127.0.0.1").searchParams;
          const page = Number(qp.get("page") || "1");
          const perPage = Number(qp.get("per_page") || "30");
          if (curRepoBranches) {
            const r = await curRepoBranches(owner, repo, page, perPage);
            return jsonRes(r.status, r.data);
          }
          return jsonRes(200, { items: [{ name: "main", protected: true }, { name: "dev", protected: false }], page, per_page: perPage, has_next: false });
        }
        if (s.startsWith("/api/github/repos")) {
          if (curReposErr) return jsonRes(curReposErr.status, { error_code: curReposErr.code });
          const qp = new URL(s, "https://127.0.0.1").searchParams;
          const page = qp.get("page") || "1";
          return jsonRes(200, curReposPages[page] || { items: [], page: Number(page), per_page: 30, has_next: false }, curReposHeaders);
        }
        const pgm = s.match(/^\/api\/projects\/([^/]+)\/git$/);
        if (pgm && method === "GET") {
          const pid = decodeURIComponent(pgm[1]);
          if (curProjectGit) {
            const r = await curProjectGit(pid);
            return jsonRes(r.status, r.data);
          }
          return jsonRes(200, { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main", "feat/ui"], dirty: false, remotes: { origin: "Tdcle/collie" } });
        }
        if (s === "/api/git/inspect" && method === "POST") {
          if (curInspect) {
            const r = await curInspect(body);
            return jsonRes(r.status, r.data);
          }
          return jsonRes(200, { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main"], dirty: false, remotes: { origin: "Tdcle/collie" } });
        }
        if (s === "/api/projects" && method === "POST") {
          if (curRegister) {
            const r = await curRegister(body);
            if (r.status === 200 && r.data?.project) curProjects.push(r.data.project);
            return jsonRes(r.status, r.data);
          }
          const proj = { id: "prj_new_" + (curProjects.length + 1), name: body.name || "New", machine: body.machine === "hub" ? "" : body.machine, cwd: body.cwd, kind: "codex" };
          curProjects.push(proj);
          return jsonRes(200, { ok: true, project: proj });
        }
        const bm = s.match(/^\/api\/projects\/([^/]+)\/github\/bind$/);
        if (bm && method === "POST") {
          const pid = decodeURIComponent(bm[1]);
          if (curBind) {
            const r = await curBind(pid, body);
            if (r.status === 200 && r.data?.project) {
              curProjects = curProjects.map((p) => p.id === pid ? { ...p, ...r.data.project } : p);
            }
            return jsonRes(r.status, r.data);
          }
          const target = curProjects.find((p) => p.id === pid) || { id: pid };
          const updated = body.action === "refresh"
            ? { ...target, github_repo: "Tdcle/collie-renamed" }
            : { ...target, github_repo: body.repo || target.github_repo, github_repo_id: 99 };
          curProjects = curProjects.map((p) => p.id === pid ? updated : p);
          return jsonRes(200, { ok: true, project: updated });
        }
        if (s === "/api/super/say" && method === "POST") {
          if (curSay) {
            const r = await curSay(body);
            return jsonRes(r.status, r.data);
          }
          return jsonRes(200, { entry: "e" + calls.length, trigger: "t" + calls.length });
        }
        if (s.startsWith("/api/dirs")) {
          const qp = new URL(s, "https://127.0.0.1").searchParams;
          const m = qp.get("machine") || "";
          const p = qp.get("path") || "~";
          return jsonRes(200, {
            path: m === "wlc" ? "C:\\Users\\alice" : "/home/ubuntu",
            display: p,
            home: m === "wlc" ? "C:\\Users\\alice" : "/home/ubuntu",
            sep: m === "wlc" ? "\\" : "/",
            drives: m === "wlc" ? ["C:\\"] : [],
            dirs: ["repo"],
          });
        }
        if (s.includes("/api/super/settings")) {
          return jsonRes(200, {
            settings: { router_kind: "codex", router_machine: "", worker_kind: "codex", worker_machine: "", worker_model: "", worker_effort: "", roles: [] },
          });
        }
        if (s.startsWith("/api/models?")) {
          const qp = new URL(s, "https://127.0.0.1").searchParams;
          const m = qp.get("machine") || "";
          return jsonRes(200, {
            default: m === "wlc" ? "gpt-win" : "gpt-hub",
            default_effort: "medium",
            models: [{ id: m === "wlc" ? "gpt-win" : "gpt-hub", label: m === "wlc" ? "GPT Win" : "GPT Hub", efforts: ["low", "medium", "high"] }],
          });
        }
        if (s.includes("/api/super")) return jsonRes(200, { router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
        if (s.includes("/api/external")) return jsonRes(200, { sessions: [] });
        if (s.includes("/api/history")) return jsonRes(200, { sessions: [] });
        if (s.includes("/api/quotas")) return jsonRes(200, { machines: [] });
        if (s.includes("/_local/info")) return jsonRes(200, { machine_id: "", can_open: false, can_pick_dir: false });
        return jsonRes(200, { ok: true, machines: curMachines, projects: curProjects, agents: [], shells: [], hubs: [], session_meta: {} });
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "route, setComposerProject, snapshotComposerProject, composerProjectLockInfo, openComposerProjectDialog, renderComposerProjectDialog, switchComposerProjectTab, renderTarget, renderModelChips, takeSuperDraft, sendSuper, postSay, submitDecision, sendCollieDiagnose, setLocalState, renderSide, syncComposerProjectUI, cpDlgState, setOverrideOpen(v) { overrideOpen = v; }, setTarget(t) { target = t; }, getOverrideState() { return { overrideOpen, target }; }, setDirPickerPath(p) { dirPickerPath = p; }, getPendingSays() { return pendingSays; }, getTreeCacheSize() { return treeCache.size; }"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 40));

    const emit = async (sel, ev, payload = {}) => {
      if (payload.target && typeof payload.target.closest !== "function") payload.target.closest = () => null;
      for (const fn of (elListeners.get(`${sel}:${ev}`) || [])) await fn(payload);
    };
    const clickBody = async (selectorMap) => {
      const target = {
        closest: (s) => selectorMap[s] || null,
      };
      await emit("#cp-dlg-body", "click", { target, preventDefault() {}, stopPropagation() {} });
    };
    const clickTab = async (tab) => {
      const btn = { dataset: { cpTab: tab } };
      const target = { closest: (s) => s === "[data-cp-tab]" ? btn : null };
      await emit("#cp-tabs", "click", { target, preventDefault() {}, stopPropagation() {} });
    };
    return {
      ctx, getEl, calls, localMap, toastList, emit, clickBody, clickTab,
      setMachines: (ms) => { curMachines = ms; },
      setProjects: (ps) => { curProjects = ps; },
      setReposErr: (e) => { curReposErr = e; },
      setReposPages: (p) => { curReposPages = p; },
      setReposHeaders: (h) => { curReposHeaders = h; },
      setInspect: (fn) => { curInspect = fn; },
      setProjectGit: (fn) => { curProjectGit = fn; },
      setRepoBranches: (fn) => { curRepoBranches = fn; },
      setRegister: (fn) => { curRegister = fn; },
      setBind: (fn) => { curBind = fn; },
      setSay: (fn) => { curSay = fn; },
    };
  };

  // 0) Static HTML contract: dual-layer #super-composer-shell (#composer-tray before .cbox), borderless #composer-proj-btn (folder SVG + 选择项目, no chevron), clean auto-dispatch pill, 3-tab dialog
  const indexHTML = fs.readFileSync("web/index.html", "utf8");
  const projBtnMatch = indexHTML.match(/<button[^>]*id="composer-proj-btn"[^>]*>([\s\S]*?)<\/button>/);
  assert(projBtnMatch, "web/index.html must contain #composer-proj-btn");
  assert(!projBtnMatch[1].includes("cp-chev"), "#composer-proj-btn must NOT contain a dropdown chevron");
  assert(projBtnMatch[1].includes('id="composer-proj-ico"') && projBtnMatch[1].includes("<svg") && projBtnMatch[1].includes("选择项目"),
    "#composer-proj-btn must render folder SVG inside #composer-proj-ico and default 选择项目 copy");
  assert(projBtnMatch[1].includes('id="composer-proj-sep"') && projBtnMatch[1].includes('id="composer-proj-branch"'),
    "#composer-proj-btn must include #composer-proj-sep and #composer-proj-branch");
  const autoPillMatch = indexHTML.match(/<button[^>]*id="t-auto-pill"[^>]*>([\s\S]*?)<\/button>/);
  assert(autoPillMatch, "web/index.html must contain #t-auto-pill");
  assert(autoPillMatch[1].includes("自动派活") && autoPillMatch[1].includes("<svg") && autoPillMatch[1].includes('class="da-chev"'),
    "#t-auto-pill must render icon, 自动派活, and subtle chevron");
  assert(!autoPillMatch[1].includes("<small") && !autoPillMatch[1].includes("指定本次"), "#t-auto-pill must NOT include secondary 指定本次 copy");
  const superComposerMatch = indexHTML.match(/<form[^>]*id="super-composer"[^>]*>([\s\S]*?)<\/form>/);
  assert(superComposerMatch, "web/index.html must contain #super-composer");
  const superHtml = superComposerMatch[1];
  const idxShell = superHtml.indexOf('id="super-composer-shell"');
  const idxRolePop = superHtml.indexOf('id="role-mention-pop"');
  const idxTray = superHtml.indexOf('id="composer-tray"');
  const idxProjWrap = superHtml.indexOf('id="composer-proj-wrap"');
  const idxCbox = superHtml.indexOf('<div class="cbox">');
  const idxCbar = superHtml.indexOf('<div class="cbar">');
  assert(idxShell >= 0 && idxRolePop > idxShell && idxRolePop < idxCbox && idxTray > idxShell && idxProjWrap > idxTray && idxCbox > idxProjWrap && idxCbar > idxCbox,
    "#super-composer must place #role-mention-pop and #composer-tray (with #composer-proj-wrap) inside #super-composer-shell before .cbox");
  const superCbar = superHtml.slice(idxCbar);
  const idxAttach = superCbar.indexOf('class="icon-btn attach"');
  const idxDispatch = superCbar.indexOf('id="super-dispatch-chips"');
  const idxSend = superCbar.indexOf('id="super-send"');
  assert(idxAttach >= 0 && idxDispatch > idxAttach && idxSend > idxDispatch && !superCbar.includes('id="composer-proj-wrap"'),
    "Composer .cbar order must be: attach -> #super-dispatch-chips -> #super-send (without #composer-proj-wrap)");
  for (const plainId of ["x-composer", "composer"]) {
    const plainMatch = indexHTML.match(new RegExp(`<form[^>]*id="${plainId}"[^>]*>([\\s\\S]*?)<\\/form>`));
    assert(plainMatch && !plainMatch[1].includes("composer-shell") && !plainMatch[1].includes("composer-tray"),
      `#${plainId} must NOT include .composer-shell or .composer-tray`);
  }
  assert(indexHTML.includes('id="cp-tabs"') && indexHTML.includes('role="tablist"'), "Project picker dialog must have role=tablist #cp-tabs");
  for (const label of ["已登记项目", "本地项目", "GitHub 项目"]) {
    assert(indexHTML.includes(`<span>${label}</span>`), `Project picker dialog must have tab: ${label}`);
  }
  assert(indexHTML.includes('id="cp-dlg-body" role="tabpanel"'), "Project picker body must be role=tabpanel");

  // 1) Default capsule state & registered project persistence + restore + tab auto-positioning
  const h1 = await createHarness();
  assert.equal(h1.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "auto", "Default capsule must be auto mode");
  assert.equal(h1.getEl("#composer-proj-label").textContent, "选择项目", "Default capsule label must be 选择项目");
  assert.equal(h1.getEl("#composer-proj-ico").hidden, false, "Default capsule must show folder icon");
  assert(h1.getEl("#composer-proj-ico").innerHTML.includes('<path d="M3 6.5'), "Default capsule must render folder SVG");
  assert.equal(h1.getEl("#composer-proj-sep").hidden, true, "Default capsule must hide branch separator");
  assert.equal(h1.getEl("#composer-proj-branch").hidden, true, "Default capsule must hide branch label");
  assert.equal(h1.getEl("#composer-proj-clear").hidden, true, "Default capsule must hide clear button");

  // Open dialog in auto mode: lands on registered tab, excludes remote-hub (!hub2), does NOT leak local/github sections or fetch /api/github/repos eagerly
  h1.ctx.fixture.openComposerProjectDialog();
  assert.equal(h1.ctx.fixture.cpDlgState.activeTab, "registered", "Auto mode must open registered tab");
  assert.equal(h1.getEl("#cp-search-bar").hidden, false, "Registered tab must show search bar");
  assert.equal(h1.getEl("#cp-tab-reg-cnt").textContent, "3", "Registered tab badge must show current hub project count");
  assert.equal(h1.calls.some((c) => c.url.startsWith("/api/github/repos")), false, "Opening dialog must NOT eagerly fetch GitHub repos");
  const dlgHtml = h1.getEl("#cp-dlg-body").innerHTML;
  assert(dlgHtml.includes("CollieHub") && dlgHtml.includes("CollieWin"), "Dialog must list current Hub registered projects");
  assert(!dlgHtml.includes("RemoteHubProj"), "Dialog must exclude remote-hub tagged projects");
  assert(!dlgHtml.includes('id="cp-local-sec"') && !dlgHtml.includes('id="cp-github-sec"'), "Registered tab must only render registered section");

  // Clicking ↗ opens #/project/<id> WITHOUT changing lock
  await h1.clickBody({ "[data-cp-open-repo]": { dataset: { cpOpenRepo: "prj_win" } } });
  assert.equal(h1.ctx.location.hash, "#/project/prj_win", "↗ button must navigate to #/project/<id>");
  assert.equal(h1.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "auto", "↗ button must NOT change project lock");

  // Locking prj_hub persists to localStorage and displays folder icon + name + clear button
  h1.ctx.fixture.openComposerProjectDialog();
  await h1.clickBody({ "[data-cp-lock-proj]": { dataset: { cpLockProj: "prj_hub" } } });
  assert.equal(JSON.parse(h1.localMap.get("collie.composerProject")).project_id, "prj_hub", "Locked project must persist to localStorage");
  assert.equal(h1.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "project");
  assert.equal(h1.getEl("#composer-proj-label").textContent, "CollieHub");
  assert(h1.getEl("#composer-proj-ico").innerHTML.includes('<path d="M3 6.5'), "Locked registered project must show folder SVG");
  assert.equal(h1.getEl("#composer-proj-sep").hidden, true, "Locked project without branch must hide separator");
  assert.equal(h1.getEl("#composer-proj-branch").hidden, true, "Locked project without branch must hide branch");
  assert.equal(h1.getEl("#composer-proj-clear").hidden, false, "Locked project must show clear button");

  // Auto-positioning for all 4 modes
  h1.ctx.fixture.openComposerProjectDialog();
  assert.equal(h1.ctx.fixture.cpDlgState.activeTab, "registered", "Registered project must open registered tab");
  assert(h1.getEl("#cp-dlg-body").innerHTML.includes("data-cp-auto") && h1.getEl("#cp-dlg-body").innerHTML.includes("恢复自动"), "Active context bar must include 恢复自动");
  h1.ctx.fixture.setComposerProject({ type: "temp_dir", machine: "wlc", cwd: "C:\\demo" });
  h1.ctx.fixture.openComposerProjectDialog();
  assert.equal(h1.ctx.fixture.cpDlgState.activeTab, "local", "Temp dir must open local tab");
  assert.equal(h1.getEl("#cp-search-bar").hidden, true, "Local tab must hide search bar");
  assert(h1.getEl("#cp-dlg-body").innerHTML.includes('id="cp-local-sec"') && !h1.getEl("#cp-dlg-body").innerHTML.includes('id="cp-registered-sec"'));
  h1.ctx.fixture.setComposerProject({ type: "github_repo", github_repo: "Tdcle/collie", default_branch: "main" });
  h1.ctx.fixture.openComposerProjectDialog();
  assert.equal(h1.ctx.fixture.cpDlgState.activeTab, "github", "GitHub repo must open github tab");
  assert.equal(h1.getEl("#cp-search-bar").hidden, false, "GitHub tab must show search bar");
  assert(h1.getEl("#cp-dlg-body").innerHTML.includes('id="cp-github-sec"') && !h1.getEl("#cp-dlg-body").innerHTML.includes('id="cp-registered-sec"'));
  await new Promise((r) => setTimeout(r, 25));

  // Tab keyboard navigation (ArrowRight / Home / End)
  await h1.clickTab("registered");
  await h1.emit("#cp-tabs", "keydown", { key: "ArrowRight", preventDefault() {} });
  assert.equal(h1.ctx.fixture.cpDlgState.activeTab, "local", "ArrowRight must move registered -> local");
  await h1.emit("#cp-tabs", "keydown", { key: "End", preventDefault() {} });
  assert.equal(h1.ctx.fixture.cpDlgState.activeTab, "github", "End must jump to github tab");
  await h1.emit("#cp-tabs", "keydown", { key: "Home", preventDefault() {} });
  assert.equal(h1.ctx.fixture.cpDlgState.activeTab, "registered", "Home must jump to registered tab");

  // Fresh reload restores lock; offline project keeps lock & marks offline
  const hOff = await createHarness({ localInit: { "collie.composerProject": JSON.stringify({ type: "project", project_id: "prj_off" }) } });
  assert.equal(hOff.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "project", "Reload must restore persisted project lock");
  assert.equal(hOff.getEl("#composer-proj-wrap").classList.contains("is-offline"), true, "Offline project lock must be marked offline");
  assert.equal(hOff.getEl("#composer-proj-badge").textContent, "离线");
  assert.equal(JSON.parse(hOff.localMap.get("collie.composerProject")).project_id, "prj_off", "Offline project must KEEP localStorage lock");

  // Deleted project after state snapshot clears lock + localStorage + warns
  const hDel = await createHarness({ localInit: { "collie.composerProject": JSON.stringify({ type: "project", project_id: "prj_gone" }) } });
  assert.equal(hDel.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "auto", "Deleted project must clear lock back to auto");
  assert.equal(JSON.parse(hDel.localMap.get("collie.composerProject")), null, "Deleted project must clear localStorage");
  assert(hDel.toastList.some((t) => t.includes("已恢复自动识别")), "Deleted project must show toast warning");

  // 2) Local flow: switch to local tab, switch machine clears cache, #dir-picker-dlg confirm probes git ONCE,
  //    already-registered dir auto-locks, inline branch picker works before temp/save, not_git_repo & node_upgrade_required stay usable, create_only:true
  const hLoc = await createHarness();
  hLoc.ctx.fixture.openComposerProjectDialog();
  await hLoc.clickTab("local");
  assert.equal(hLoc.ctx.fixture.cpDlgState.activeTab, "local");
  // Select Hub machine, pick ~/collie -> auto-locks prj_hub without duplicate register
  await hLoc.clickBody({ "[data-cp-local-machine]": { dataset: { cpLocalMachine: "" } } });
  await hLoc.clickBody({ "[data-cp-pick-dir]": {} });
  assert.equal(hLoc.getEl("#dir-picker-dlg").open, true, "Clicking 选择文件夹 must reuse #dir-picker-dlg");
  hLoc.ctx.fixture.setDirPickerPath("/home/ubuntu/collie");
  await hLoc.emit("#dir-picker-confirm", "click");
  await new Promise((r) => setTimeout(r, 30));
  const ins1 = hLoc.calls.filter((c) => c.url === "/api/git/inspect");
  assert.equal(ins1.length, 1, "Confirming dir must probe /api/git/inspect exactly once");
  assert.deepEqual(ins1[0].body, { machine: "hub", cwd: "/home/ubuntu/collie" }, "Hub inspect must send explicit machine:'hub'");
  assert.equal(hLoc.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "project", "Registered dir must auto-lock directly");
  assert.equal(hLoc.getEl("#composer-proj-label").textContent, "CollieHub");
  assert.equal(hLoc.getEl("#composer-proj-sep").hidden, false);
  assert.equal(hLoc.getEl("#composer-proj-branch").hidden, false);
  assert.equal(hLoc.getEl("#composer-proj-branch").textContent, "main");

  // Switch machine clears old local draft, branch, and cache
  hLoc.ctx.fixture.openComposerProjectDialog();
  await hLoc.clickTab("local");
  await hLoc.clickBody({ "[data-cp-local-machine]": { dataset: { cpLocalMachine: "wlc" } } });
  assert.equal(hLoc.ctx.fixture.cpDlgState.localCwd, "", "Switching machine must clear old localCwd");
  assert.equal(hLoc.ctx.fixture.cpDlgState.localBranch, "", "Switching machine must clear old localBranch");
  assert.equal(hLoc.ctx.fixture.getTreeCacheSize(), 0, "Switching machine must clear dir tree cache");

  // Unregistered Git dir: select branch inside local tab BEFORE confirming temp use
  hLoc.setInspect(async () => ({ status: 200, data: { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main", "feat/local-tab"], dirty: false, remotes: {} } }));
  await hLoc.clickBody({ "[data-cp-pick-dir]": {} });
  hLoc.ctx.fixture.setDirPickerPath("C:\\git-folder");
  await hLoc.emit("#dir-picker-confirm", "click");
  await new Promise((r) => setTimeout(r, 30));
  const locGitHtml = hLoc.getEl("#cp-dlg-body").innerHTML;
  assert(locGitHtml.includes('id="cp-local-branch-select"') && locGitHtml.includes('value="feat/local-tab"'), "Local Git dir must render inline branch selector");
  const locBrSel = { id: "cp-local-branch-select", value: "feat/local-tab", closest: (s) => s === "[data-cp-local-branch-select]" ? locBrSel : null };
  await hLoc.emit("#cp-dlg-body", "change", { target: locBrSel });
  await hLoc.clickBody({ "[data-cp-use-temp]": {} });
  assert.equal(hLoc.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "temp_dir");
  assert.equal(hLoc.getEl("#composer-proj-label").textContent, "git-folder");
  assert.equal(hLoc.getEl("#composer-proj-sep").hidden, false);
  assert.equal(hLoc.getEl("#composer-proj-branch").hidden, false);
  assert.equal(hLoc.getEl("#composer-proj-branch").textContent, "feat/local-tab");
  const fLocBr = hLoc.ctx.fixture.takeSuperDraft();
  await hLoc.ctx.fixture.sendSuper("loc br msg", fLocBr.re, fLocBr.override, "", "", { projectContext: fLocBr.project });
  const pLocBr = hLoc.calls.filter((c) => c.url === "/api/super/say").at(-1).body;
  assert.equal(pLocBr.cwd, "C:\\git-folder");
  assert.equal(pLocBr.branch, "feat/local-tab");

  // Save unregistered Git dir preserves selected local branch
  hLoc.ctx.fixture.openComposerProjectDialog();
  assert.equal(hLoc.ctx.fixture.cpDlgState.activeTab, "local", "Temp dir must re-open on local tab");
  await hLoc.clickBody({ "[data-cp-save-local]": {} });
  await new Promise((r) => setTimeout(r, 30));
  const regCall = hLoc.calls.find((c) => c.url === "/api/projects" && c.method === "POST");
  assert(regCall && regCall.body.create_only === true && regCall.body.machine === "wlc", "Save must send create_only:true and explicit machine");
  assert.equal(hLoc.getEl("#composer-proj-label").textContent, "git-folder");
  assert.equal(hLoc.getEl("#composer-proj-sep").hidden, false);
  assert.equal(hLoc.getEl("#composer-proj-branch").hidden, false);
  assert.equal(hLoc.getEl("#composer-proj-branch").textContent, "feat/local-tab");

  // 400 not_git_repo keeps normal directory usable and hides branch selector
  hLoc.setInspect(async () => ({ status: 400, data: { error_code: "not_git_repo" } }));
  hLoc.ctx.fixture.openComposerProjectDialog();
  await hLoc.clickTab("local");
  await hLoc.clickBody({ "[data-cp-pick-dir]": {} });
  hLoc.ctx.fixture.setDirPickerPath("C:\\plain-folder");
  await hLoc.emit("#dir-picker-confirm", "click");
  await new Promise((r) => setTimeout(r, 30));
  const ngHtml = hLoc.getEl("#cp-dlg-body").innerHTML;
  assert(ngHtml.includes("普通目录（非 Git 仓库）") && !ngHtml.includes("data-cp-use-temp disabled"), "not_git_repo must remain usable as normal dir");
  assert(!ngHtml.includes("cp-local-branch-select"), "Non-Git dir must hide inline branch selector");

  // 409 node_upgrade_required keeps normal directory usable
  hLoc.setInspect(async () => ({ status: 409, data: { error_code: "node_upgrade_required" } }));
  await hLoc.clickBody({ "[data-cp-pick-dir]": {} });
  hLoc.ctx.fixture.setDirPickerPath("C:\\old-node-dir");
  await hLoc.emit("#dir-picker-confirm", "click");
  await new Promise((r) => setTimeout(r, 30));
  const upHtml = hLoc.getEl("#cp-dlg-body").innerHTML;
  assert(upHtml.includes("节点版本暂不支持 Git 探测") && !upHtml.includes("data-cp-save-local disabled"), "node_upgrade_required must remain usable");

  // Use as temp dir -> distinct icon/kind, NOT persisted in localStorage
  await hLoc.clickBody({ "[data-cp-use-temp]": {} });
  assert.equal(hLoc.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "temp_dir");
  assert.equal(hLoc.getEl("#composer-proj-kind").textContent, "临时");
  assert.equal(JSON.parse(hLoc.localMap.get("collie.composerProject")), null, "Temp dir must NOT persist in localStorage");

  // 3) GitHub flow: auto-load on tab switch, token_required, 429 rate_limited, empty state, pagination (+ more retry),
  //    X-Collie-Repo-Renamed, search scope, inline branch picker for single/multi/unbound repos, local bind retry
  const ghPages = {
    1: {
      items: [
        { id: 42, full_name: "Tdcle/collie", private: true, default_branch: "main", pushed_at: "2026-12-28T08:00:00Z", description: "Main repo", project_ids: ["prj_hub", "prj_win"] },
        { id: 77, full_name: "Tdcle/single", private: false, default_branch: "main", pushed_at: "2026-12-27T08:00:00Z", description: "One match", project_ids: ["prj_win"] },
        { id: 88, full_name: "Tdcle/unbound", private: false, default_branch: "main", pushed_at: "2026-12-26T08:00:00Z", description: "Remote only candidate", project_ids: [] },
      ],
      page: 1, per_page: 30, has_next: true,
    },
    2: {
      items: [
        { id: 99, full_name: "Tdcle/page2-repo", private: true, default_branch: "dev", pushed_at: "2026-12-25T08:00:00Z", description: "Second page", project_ids: [] },
      ],
      page: 2, per_page: 30, has_next: false,
    },
  };
  const hGh = await createHarness({
    reposPages: ghPages,
    reposHeaders: { "X-Collie-Repo-Renamed": "42" },
    repoBranchesHandler: async (owner, repo, page, perPage) => {
      if (repo === "unbound") {
        if (page === 1) return { status: 200, data: { items: [{ name: "main", protected: true }, { name: "feat/remote", protected: false }], page: 1, per_page: perPage, has_next: true } };
        return { status: 200, data: { items: [{ name: "release/v3", protected: true }], page: 2, per_page: perPage, has_next: false } };
      }
      if (repo === "single") {
        return { status: 200, data: { items: [{ name: "main", protected: true }, { name: "hotfix/win", protected: false }], page: 1, per_page: perPage, has_next: false } };
      }
      return { status: 200, data: { items: [{ name: "main", protected: true }, { name: "dev", protected: false }], page, per_page: perPage, has_next: false } };
    },
  });
  hGh.ctx.fixture.openComposerProjectDialog();
  assert.equal(hGh.calls.filter((c) => c.url.startsWith("/api/github/repos")).length, 0, "Opening auto dialog must NOT fetch GitHub repos");

  // First test 400 token_required guide on switching to github tab
  hGh.setReposErr({ status: 400, code: "token_required" });
  await hGh.clickTab("github");
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.getEl("#cp-dlg-body").innerHTML.includes("#/settings/collie?focus=github"), "token_required must guide to #/settings/collie?focus=github");

  // Test 429 rate_limited error on initial load is NOT swallowed into idle state
  hGh.setReposErr({ status: 429, code: "rate_limited" });
  await hGh.clickBody({ "[data-cp-gh-load]": {} });
  await new Promise((r) => setTimeout(r, 25));
  const rlHtml = hGh.getEl("#cp-dlg-body").innerHTML;
  assert(rlHtml.includes("调用频率受限") && rlHtml.includes("data-cp-gh-load") && !rlHtml.includes("cp-gh-idle"), "429 rate_limited must show error + retry, not idle state");

  // Test empty state
  hGh.setReposErr(null);
  hGh.setReposPages({ 1: { items: [], page: 1, per_page: 30, has_next: false } });
  await hGh.clickBody({ "[data-cp-gh-load]": {} });
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.getEl("#cp-dlg-body").innerHTML.includes("暂无可访问的 GitHub 仓库"), "Empty repo list must show empty state");

  // Load page 1 with renamed header
  hGh.setReposPages(ghPages);
  await hGh.clickBody({ "[data-cp-gh-load]": {} });
  await new Promise((r) => setTimeout(r, 25));
  const ghHtml1 = hGh.getEl("#cp-dlg-body").innerHTML;
  assert(ghHtml1.includes("Tdcle/collie") && ghHtml1.includes("data-cp-gh-more"), "Page 1 must render repos and 加载更多 when has_next=true");
  assert(ghHtml1.includes("data-cp-gh-refresh-bind"), "X-Collie-Repo-Renamed must show refresh bind prompt");

  // Page 2 error banner retry uses data-cp-gh-more
  hGh.setReposErr({ status: 429, code: "rate_limited" });
  await hGh.clickBody({ "[data-cp-gh-more]": {} });
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.getEl("#cp-dlg-body").innerHTML.includes("调用频率受限") && hGh.getEl("#cp-dlg-body").innerHTML.includes("data-cp-gh-more"), "Page 2 failure must keep items and retry via data-cp-gh-more");

  // Load page 2 on demand
  hGh.setReposErr(null);
  await hGh.clickBody({ "[data-cp-gh-more]": {} });
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.calls.some((c) => c.url.includes("page=2&per_page=30")), "Clicking 加载更多 must fetch page=2");
  assert(hGh.getEl("#cp-dlg-body").innerHTML.includes("Tdcle/page2-repo"), "Page 2 repo must appear");

  // Search filters ONLY loaded repos without hitting /api/github/repos
  const ghCallsBeforeSearch = hGh.calls.filter((c) => c.url.startsWith("/api/github/repos")).length;
  await hGh.emit("#cp-search-input", "input", { target: { value: "page2" } });
  assert.equal(hGh.calls.filter((c) => c.url.startsWith("/api/github/repos")).length, ghCallsBeforeSearch, "Search must NOT trigger remote repo API");
  assert(hGh.getEl("#cp-search-scope").textContent.includes("仅过滤已加载的 4 个仓库"), "Search scope must clearly indicate filtering loaded repos");
  assert(hGh.getEl("#cp-dlg-body").innerHTML.includes("Tdcle/page2-repo") && !hGh.getEl("#cp-dlg-body").innerHTML.includes("Tdcle/single"));
  await hGh.emit("#cp-search-input", "input", { target: { value: "" } });

  // Refresh renamed binding sends action: "refresh"
  await hGh.clickBody({ "[data-cp-gh-refresh-bind]": { dataset: { cpGhRefreshBind: "prj_hub" } } });
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.calls.some((c) => c.url === "/api/projects/prj_hub/github/bind" && c.body?.action === "refresh"), "Refresh bind must call action:'refresh'");

  const selectGhBranch = async (repoId, val) => {
    const sel = { dataset: { cpGhBranchSelect: String(repoId) }, value: val, closest: (s) => s === "[data-cp-gh-branch-select]" ? sel : null };
    await hGh.emit("#cp-dlg-body", "change", { target: sel });
  };

  // Single match expands branch selector first, defaults to default_branch, allows switching before confirming locked project
  await hGh.clickBody({ "[data-cp-gh-repo]": { dataset: { cpGhRepo: "77" } } });
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.calls.some((c) => c.url === "/api/github/repos/Tdcle/single/branches?page=1&per_page=30"), "Expanding single-match repo must fetch branches");
  const singleHtml = hGh.getEl("#cp-dlg-body").innerHTML;
  assert(singleHtml.includes('data-cp-gh-branch-select="77"') && singleHtml.includes("main (默认") && singleHtml.includes('value="hotfix/win"'), "Single-match repo must render branch selector with default branch");
  await selectGhBranch(77, "hotfix/win");
  await hGh.clickBody({ "[data-cp-gh-confirm-proj]": { dataset: { cpGhConfirmProj: "prj_win", cpGhRepoId: "77" } } });
  assert.equal(hGh.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "project");
  assert.equal(hGh.getEl("#composer-proj-label").textContent, "CollieWin", "Confirming single-match repo must apply project name");
  assert.equal(hGh.getEl("#composer-proj-sep").hidden, false);
  assert.equal(hGh.getEl("#composer-proj-branch").hidden, false);
  assert.equal(hGh.getEl("#composer-proj-branch").textContent, "hotfix/win", "Confirming single-match repo must apply chosen branch");

  // Multi match expands branch picker + concrete project picker
  hGh.ctx.fixture.openComposerProjectDialog();
  await hGh.clickTab("github");
  await hGh.clickBody({ "[data-cp-gh-repo]": { dataset: { cpGhRepo: "42" } } });
  await new Promise((r) => setTimeout(r, 25));
  const multiHtml = hGh.getEl("#cp-dlg-body").innerHTML;
  assert(multiHtml.includes("检测到多台电脑关联了此仓库") && multiHtml.includes('data-cp-gh-branch-select="42"') && multiHtml.includes("CollieHub") && multiHtml.includes("CollieWin"), "Multi-match repo must expand branch & project picker");

  // Unbound -> fetch branches page 1 + page 2, pick non-default branch, confirm remote-only (not persisted)
  await hGh.clickBody({ "[data-cp-gh-repo]": { dataset: { cpGhRepo: "88" } } });
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.calls.some((c) => c.url === "/api/github/repos/Tdcle/unbound/branches?page=1&per_page=30"), "Expanding unbound repo must fetch branches");
  assert(hGh.getEl("#cp-dlg-body").innerHTML.includes('data-cp-gh-branch-more="88"'), "Repo branches with has_next must render 更多");
  await hGh.clickBody({ "[data-cp-gh-branch-more]": { dataset: { cpGhBranchMore: "88" } } });
  await new Promise((r) => setTimeout(r, 25));
  assert(hGh.calls.some((c) => c.url === "/api/github/repos/Tdcle/unbound/branches?page=2&per_page=30"), "Clicking branch 更多 must fetch page 2");
  await selectGhBranch(88, "release/v3");
  await hGh.clickBody({ "[data-cp-gh-remote]": { dataset: { cpGhRemote: "Tdcle/unbound" } } });
  assert.equal(hGh.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "github_repo");
  assert.equal(hGh.getEl("#composer-proj-kind").textContent, "远端");
  assert.equal(hGh.getEl("#composer-proj-label").textContent, "Tdcle/unbound");
  assert.equal(hGh.getEl("#composer-proj-sep").hidden, false);
  assert.equal(hGh.getEl("#composer-proj-branch").hidden, false);
  assert.equal(hGh.getEl("#composer-proj-branch").textContent, "release/v3");
  assert.equal(JSON.parse(hGh.localMap.get("collie.composerProject")), null, "Remote-only repo must NOT persist");

  // Unbound -> bind local: register succeeds, bind fails once -> keeps project and retries ONLY /github/bind
  let regCount = 0;
  let bindAttempts = 0;
  hGh.setRegister(async (body) => {
    regCount++;
    assert.equal(body.create_only, true, "GitHub local bind register must send create_only:true");
    return { status: 200, data: { ok: true, project: { id: "prj_bound_new", name: body.name, machine: "", cwd: body.cwd, kind: "codex" } } };
  });
  hGh.setBind(async (pid, body) => {
    bindAttempts++;
    if (bindAttempts === 1) return { status: 502, data: { error_code: "github_unreachable" } };
    return { status: 200, data: { ok: true, project: { id: pid, name: "unbound", machine: "", cwd: "/home/ubuntu/unbound", kind: "codex", github_repo: body.repo, github_repo_id: 88 } } };
  });
  hGh.ctx.fixture.openComposerProjectDialog();
  assert.equal(hGh.ctx.fixture.cpDlgState.activeTab, "github", "github_repo mode must re-open on github tab");
  await hGh.clickBody({ "[data-cp-gh-repo]": { dataset: { cpGhRepo: "88" } } });
  await new Promise((r) => setTimeout(r, 25));
  await selectGhBranch(88, "main");
  await hGh.clickBody({ "[data-cp-gh-bind-start]": { dataset: { cpGhBindStart: "88" } } });
  await hGh.clickBody({ "[data-cp-gh-bind-machine]": { dataset: { cpGhBindMachine: "" } } });
  await hGh.clickBody({ "[data-cp-gh-bind-pick]": {} });
  hGh.ctx.fixture.setDirPickerPath("/home/ubuntu/unbound");
  await hGh.emit("#dir-picker-confirm", "click");
  await new Promise((r) => setTimeout(r, 25));
  await hGh.clickBody({ "[data-cp-gh-bind-submit]": {} });
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(regCount, 1);
  assert.equal(bindAttempts, 1);
  assert(hGh.getEl("#cp-dlg-body").innerHTML.includes("data-cp-gh-bind-retry"), "Register ok + bind fail must show 重试绑定");
  await hGh.clickBody({ "[data-cp-gh-bind-retry]": {} });
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(regCount, 1, "Retry bind must NOT re-POST /api/projects");
  assert.equal(bindAttempts, 2, "Retry bind must call /github/bind again");
  assert.equal(hGh.getEl("#composer-proj-label").textContent, "unbound");
  assert.equal(hGh.getEl("#composer-proj-sep").hidden, false);
  assert.equal(hGh.getEl("#composer-proj-branch").hidden, false);
  assert.equal(hGh.getEl("#composer-proj-branch").textContent, "main");

  // 4) /api/super/say 4 payloads + retry client_id + renderTarget/renderModelChips + draft freeze + programmatic isolation
  const hSay = await createHarness();
  const sayPayloads = () => hSay.calls.filter((c) => c.url === "/api/super/say" && c.method === "POST").map((c) => c.body);

  // Auto payload
  await hSay.ctx.fixture.sendSuper("auto msg", null, null, "", "", {});
  let p0 = sayPayloads().at(-1);
  assert.match(p0.client_id, /^[0-9a-f]{32}$/);
  assert.equal(p0.project_id, undefined);
  assert.equal(p0.cwd, undefined);
  assert.equal(p0.github_repo, undefined);

  // Registered project payload (with one-off kind/model/effort + independent file_machine)
  assert.equal(hSay.getEl("#t-auto-pill").hidden, false, "Default state must show #t-auto-pill");
  hSay.ctx.fixture.setComposerProject({ type: "project", project_id: "prj_win" });
  hSay.ctx.fixture.setOverrideOpen(true);
  hSay.ctx.fixture.setTarget({ machine: "mac-off", kind: "codex", model: "gpt-win", effort: "high" });
  await hSay.ctx.fixture.renderTarget();
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(hSay.getEl("#t-auto-pill").hidden, true, "Override mode must hide #t-auto-pill");
  assert.equal(hSay.getEl("#cbar-label").hidden, false, "Override mode must show #cbar-label");
  assert.equal(hSay.getEl("#t-reset").hidden, false, "Override mode must show #t-reset");
  assert.equal(hSay.getEl("#t-machine").hidden, true, "Locked project must hide editable #t-machine");
  assert.equal(hSay.ctx.fixture.getOverrideState().target.machine, "", "Locked project must clear override machine");
  assert(hSay.calls.some((c) => c.url.includes("/api/models?") && c.url.includes("machine=wlc")), "renderModelChips must query effective project machine 'wlc'");

  // Draft freeze: capture draft, switch locked project before send completes -> sends original frozen prj_win!
  const frozen = hSay.ctx.fixture.takeSuperDraft();
  hSay.ctx.fixture.setComposerProject({ type: "github_repo", github_repo: "Tdcle/other" });
  await hSay.ctx.fixture.sendSuper("proj msg", frozen.re, frozen.override, "", "hub", { projectContext: frozen.project, overrideRef: frozen.overrideRef });
  const pProj = sayPayloads().at(-1);
  assert.equal(pProj.project_id, "prj_win", "Draft freeze must send original project_id even after switching mid-upload");
  assert.equal(pProj.machine, undefined, "Registered project payload must NOT include machine");
  assert.equal(pProj.cwd, undefined, "Registered project payload must NOT include cwd");
  assert.equal(pProj.github_repo, undefined, "Registered project payload must NOT include github_repo");
  assert.equal(pProj.file_machine, "hub", "file_machine must stay independent");
  assert.equal(pProj.kind, "codex");
  assert.equal(pProj.model, "gpt-win");
  assert.equal(pProj.effort, "high");
  assert.equal(hSay.ctx.fixture.getOverrideState().overrideOpen, false, "Post-send must reset one-off override");
  assert.equal(hSay.getEl("#composer-proj-wrap").getAttribute("data-proj-mode"), "github_repo", "Post-send must NOT reset current project lock");

  // Remote-only GitHub repo payload + does NOT imply local machine
  await hSay.ctx.fixture.renderTarget();
  const fGh = hSay.ctx.fixture.takeSuperDraft();
  await hSay.ctx.fixture.sendSuper("gh msg", fGh.re, fGh.override, "", "wlc", { projectContext: fGh.project });
  const pGh = sayPayloads().at(-1);
  assert.equal(pGh.github_repo, "Tdcle/other");
  assert.equal(pGh.project_id, undefined);
  assert.equal(pGh.machine, undefined, "Remote-only GitHub payload must NOT attach machine");
  assert.equal(pGh.cwd, undefined, "Remote-only GitHub payload must NOT attach cwd");
  assert.equal(pGh.file_machine, "wlc");

  // Temp dir payload (explicit machine: "hub" + cwd) + retry reuses client_id
  hSay.ctx.fixture.setComposerProject({ type: "temp_dir", machine: "", cwd: "/home/ubuntu/tmp" });
  const fTmp = hSay.ctx.fixture.takeSuperDraft();
  let sayFailOnce = true;
  hSay.setSay(async (body) => {
    if (sayFailOnce) { sayFailOnce = false; return { status: 503, data: { error: "busy" } }; }
    return { status: 200, data: { entry: "e_retry_ok", trigger: "t_retry_ok" } };
  });
  const mineTmp = await hSay.ctx.fixture.sendSuper("tmp msg", fTmp.re, fTmp.override, "", "", { projectContext: fTmp.project });
  assert.equal(mineTmp.phase, "uncertain");
  const pTmp1 = sayPayloads().at(-1);
  assert.equal(pTmp1.machine, "hub", "Temp dir on Hub must send explicit machine:'hub'");
  assert.equal(pTmp1.cwd, "/home/ubuntu/tmp");
  assert.equal(pTmp1.project_id, undefined);
  await hSay.ctx.fixture.postSay(mineTmp);
  const pTmp2 = sayPayloads().at(-1);
  assert.equal(pTmp2.client_id, pTmp1.client_id, "Retry must reuse identical 32-hex client_id");
  assert.equal(mineTmp.phase, "received");

  // Programmatic sends (sendCollieDiagnose & submitDecision) must NOT inherit project lock
  hSay.setSay(null);
  hSay.ctx.fixture.setComposerProject({ type: "project", project_id: "prj_win" });
  await hSay.ctx.fixture.sendCollieDiagnose("diag prompt");
  const pDiag = sayPayloads().at(-1);
  assert.equal(pDiag.project_id, undefined, "sendCollieDiagnose must NOT inherit project lock");
  assert.equal(pDiag.cwd, undefined);
  assert.equal(pDiag.github_repo, undefined);

  await hSay.ctx.fixture.submitDecision("e_card_1", "同意", false);
  const pDec = sayPayloads().at(-1);
  assert.equal(pDec.project_id, undefined, "submitDecision must NOT inherit project lock");
  assert.equal(pDec.cwd, undefined);
  assert.equal(pDec.github_repo, undefined);

  // 5) 375px / 390px narrow-screen & Alpine Slate CSS contract assertions
  const convCSS = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  const quotaCSS = fs.readFileSync("web/css/04-brain-trajectory-quota.css", "utf8");
  assert(!convCSS.includes(".cp-chev"), "01-conversation-composer.css must remove .cp-chev dropdown chevron style");
  assert(!convCSS.includes(".dispatch-auto-pill small") && !quotaCSS.includes(".dispatch-auto-pill small"),
    "CSS must remove obsolete .dispatch-auto-pill small rules");
  assert(convCSS.includes(".cbar > .send, .cbar > .attach { flex: none; }"), "Attach and send must be flex:none");
  assert(convCSS.includes(".composer-shell {") && convCSS.includes("border-radius: var(--r-composer-shell);"), "01-conversation-composer.css must define .composer-shell");
  assert(convCSS.includes(".composer-tray {") && convCSS.includes("min-height: 35px;") && convCSS.includes(".composer-tray:empty"), "01-conversation-composer.css must define .composer-tray with empty auto-hide");
  assert(convCSS.includes("#super-composer .cbar .chips:has(#t-auto-pill:not([hidden])) { -webkit-mask-image: none; mask-image: none; }"),
    "Mobile default auto-dispatch pill must disable horizontal fade mask");
  assert(convCSS.includes("#super-composer .composer-shell { border-radius: 16px;") && convCSS.includes("#super-composer .composer-tray { min-height: 32px;"),
    "01-conversation-composer.css must define compact mobile rules for .composer-shell and .composer-tray");
  assert(convCSS.includes("#super-composer .composer-proj-wrap { max-width: 100%; height: 26px; }"), "Mobile tray project trigger should use full single-line width with ellipsis");
  assert(convCSS.includes(".cp-label") && convCSS.includes("text-overflow: ellipsis; white-space: nowrap;") && convCSS.includes(".cp-branch"), "Tray project and branch labels must single-line ellipsis");
  assert(convCSS.includes("min-width: 0; flex: 0 1 auto;") && convCSS.includes("overflow-x: auto;"), ".chips must remain min-width:0 and horizontally scrollable");
  const ghCSS = fs.readFileSync("web/css/06-project-github.css", "utf8");
  assert(ghCSS.includes(".cp-tabs") && ghCSS.includes("grid-template-columns: repeat(3, minmax(0, 1fr))"), "06-project-github.css must style 3-column .cp-tabs");
  assert(ghCSS.includes("@media (max-width: 400px)") && ghCSS.includes(".cp-tab-cnt { display: none; }"), "06-project-github.css must hide .cp-tab-cnt at <=400px");
  assert(!/drawer|side-sheet/i.test(ghCSS), "06-project-github.css must not contain drawer/side-sheet");

  // 6) Branch picker: registered Git project, non-Git hiding, temp dir cache reuse, remote GitHub pagination, draft freeze & isolation
  const hBr = await createHarness({
    projectGitHandler: async (pid) => {
      if (pid === "prj_win") return { status: 400, data: { error_code: "not_git_repo" } };
      return { status: 200, data: { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main", "feat/ui"], dirty: false, remotes: { origin: "Tdcle/collie" } } };
    },
    repoBranchesHandler: async (owner, repo, page, perPage) => {
      if (repo === "no-pat") return { status: 400, data: { error_code: "token_required" } };
      if (repo === "many") {
        if (page === 1) return { status: 200, data: { items: [{ name: "main", protected: true }, { name: "dev", protected: false }], page: 1, per_page: perPage, has_next: true } };
        return { status: 200, data: { items: [{ name: "release/v2", protected: true }], page: 2, per_page: perPage, has_next: false } };
      }
      return { status: 200, data: { items: [{ name: "main", protected: true }], page: 1, per_page: perPage, has_next: false } };
    },
  });
  const brSayPayloads = () => hBr.calls.filter((c) => c.url === "/api/super/say" && c.method === "POST").map((c) => c.body);
  const changeBranch = async (val) => {
    const sel = { id: "cp-branch-select", value: val, closest: (s) => s === "[data-cp-branch-select]" ? sel : null };
    await hBr.emit("#cp-dlg-body", "change", { target: sel });
  };

  // 6a) Registered Git project: load branches, select feat/ui, persist and restore
  hBr.ctx.fixture.setComposerProject({ type: "project", project_id: "prj_hub" });
  hBr.ctx.fixture.openComposerProjectDialog();
  await new Promise((r) => setTimeout(r, 25));
  assert(hBr.calls.some((c) => c.url === "/api/projects/prj_hub/git"), "Dialog must fetch GET /api/projects/{id}/git for registered project");
  const brHtml1 = hBr.getEl("#cp-dlg-body").innerHTML;
  assert(brHtml1.includes('id="cp-branch-select"') && brHtml1.includes('value="feat/ui"'), "Registered Git project must render branch <select>");
  assert.equal(hBr.getEl("#composer-proj-label").textContent, "CollieHub");
  assert.equal(hBr.getEl("#composer-proj-branch").textContent, "main");
  await changeBranch("feat/ui");
  assert.equal(hBr.getEl("#composer-proj-label").textContent, "CollieHub");
  assert.equal(hBr.getEl("#composer-proj-sep").hidden, false);
  assert.equal(hBr.getEl("#composer-proj-branch").hidden, false);
  assert.equal(hBr.getEl("#composer-proj-branch").textContent, "feat/ui");
  assert.equal(hBr.getEl("#composer-proj-wrap").getAttribute("data-has-branch"), "1");
  assert.equal(JSON.parse(hBr.localMap.get("collie.composerProject")).branch, "feat/ui", "Selected branch for registered project must persist");

  const hBrRestore = await createHarness({ localInit: { "collie.composerProject": hBr.localMap.get("collie.composerProject") } });
  assert.equal(hBrRestore.getEl("#composer-proj-label").textContent, "CollieHub", "Reload must restore persisted project name");
  assert.equal(hBrRestore.getEl("#composer-proj-branch").textContent, "feat/ui", "Reload must restore persisted branch");

  // 6b) Draft freeze & programmatic isolation & auto mode omission
  const frozenBr = hBr.ctx.fixture.takeSuperDraft();
  await changeBranch("main");
  await hBr.ctx.fixture.sendSuper("br msg", frozenBr.re, frozenBr.override, "", "", { projectContext: frozenBr.project });
  assert.equal(brSayPayloads().at(-1).branch, "feat/ui", "takeSuperDraft must freeze selected branch");
  assert.equal(hBr.getEl("#composer-proj-label").textContent, "CollieHub");
  assert.equal(hBr.getEl("#composer-proj-branch").textContent, "main");
  await hBr.ctx.fixture.sendCollieDiagnose("diag");
  assert.equal(brSayPayloads().at(-1).branch, undefined, "sendCollieDiagnose must not inherit branch");
  await hBr.ctx.fixture.submitDecision("e_card_br", "同意", false);
  assert.equal(brSayPayloads().at(-1).branch, undefined, "submitDecision must not inherit branch");

  // 6c) Non-Git registered project hides branch selector and omits branch from /say
  hBr.ctx.fixture.setComposerProject({ type: "project", project_id: "prj_win" });
  hBr.ctx.fixture.openComposerProjectDialog();
  await new Promise((r) => setTimeout(r, 25));
  assert(!hBr.getEl("#cp-dlg-body").innerHTML.includes("cp-branch-select"), "Non-Git registered project must hide branch <select>");
  assert(!hBr.getEl("#cp-dlg-body").innerHTML.includes("cp-ctx-branch"), "Non-Git registered project must hide .cp-ctx-branch");
  const fNonGit = hBr.ctx.fixture.takeSuperDraft();
  await hBr.ctx.fixture.sendSuper("nongit msg", fNonGit.re, fNonGit.override, "", "", { projectContext: fNonGit.project });
  assert.equal(brSayPayloads().at(-1).branch, undefined);

  // 6d) Temp local Git dir reuses /api/git/inspect result without duplicate probe & never persists
  hBr.setInspect(async () => ({ status: 200, data: { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main", "topic/a"], dirty: false, remotes: {} } }));
  hBr.ctx.fixture.openComposerProjectDialog();
  await hBr.clickTab("local");
  await hBr.clickBody({ "[data-cp-local-machine]": { dataset: { cpLocalMachine: "wlc" } } });
  await hBr.clickBody({ "[data-cp-pick-dir]": {} });
  hBr.ctx.fixture.setDirPickerPath("C:\\tmp-git");
  await hBr.emit("#dir-picker-confirm", "click");
  await new Promise((r) => setTimeout(r, 25));
  const inspectCallsBeforeTemp = hBr.calls.filter((c) => c.url === "/api/git/inspect").length;
  await hBr.clickBody({ "[data-cp-use-temp]": {} });
  assert.equal(hBr.getEl("#composer-proj-label").textContent, "tmp-git");
  assert.equal(hBr.getEl("#composer-proj-branch").textContent, "main");
  hBr.ctx.fixture.openComposerProjectDialog();
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(hBr.calls.filter((c) => c.url === "/api/git/inspect").length, inspectCallsBeforeTemp, "Opening dialog must reuse fresh /api/git/inspect branch cache");
  await changeBranch("topic/a");
  assert.equal(JSON.parse(hBr.localMap.get("collie.composerProject")), null, "Temp dir branch must NOT persist");
  const fTmpBr = hBr.ctx.fixture.takeSuperDraft();
  await hBr.ctx.fixture.sendSuper("tmp br msg", fTmpBr.re, fTmpBr.override, "", "", { projectContext: fTmpBr.project });
  assert.equal(brSayPayloads().at(-1).machine, "wlc");
  assert.equal(brSayPayloads().at(-1).cwd, "C:\\tmp-git");
  assert.equal(brSayPayloads().at(-1).branch, "topic/a");

  // 6e) Non-Git temp dir hides branch selector
  hBr.setInspect(async () => ({ status: 400, data: { error_code: "not_git_repo" } }));
  await hBr.clickBody({ "[data-cp-pick-dir]": {} });
  hBr.ctx.fixture.setDirPickerPath("C:\\tmp-plain");
  await hBr.emit("#dir-picker-confirm", "click");
  await new Promise((r) => setTimeout(r, 25));
  await hBr.clickBody({ "[data-cp-use-temp]": {} });
  hBr.ctx.fixture.openComposerProjectDialog();
  await new Promise((r) => setTimeout(r, 25));
  assert(!hBr.getEl("#cp-dlg-body").innerHTML.includes("cp-branch-select"), "Non-Git temp dir must hide branch <select>");

  // 6f) Remote GitHub repo: default_branch, pagination (more), switch branch, send branch, and token_required hint
  hBr.ctx.fixture.setComposerProject({ type: "github_repo", github_repo: "Tdcle/many", branch: "main", default_branch: "main" });
  hBr.ctx.fixture.openComposerProjectDialog();
  await new Promise((r) => setTimeout(r, 25));
  assert(hBr.calls.some((c) => c.url === "/api/github/repos/Tdcle/many/branches?page=1&per_page=30"), "Remote GitHub repo must fetch branches page 1");
  assert(hBr.getEl("#cp-dlg-body").innerHTML.includes("data-cp-branch-more"), "has_next=true must render 更多 button");
  await hBr.clickBody({ "[data-cp-branch-more]": {} });
  await new Promise((r) => setTimeout(r, 25));
  assert(hBr.calls.some((c) => c.url === "/api/github/repos/Tdcle/many/branches?page=2&per_page=30"), "Clicking 更多 must fetch branches page 2");
  assert(hBr.getEl("#cp-dlg-body").innerHTML.includes('value="release/v2"'));
  await changeBranch("release/v2");
  assert.equal(hBr.getEl("#composer-proj-label").textContent, "Tdcle/many");
  assert.equal(hBr.getEl("#composer-proj-branch").textContent, "release/v2");
  const fGhBr = hBr.ctx.fixture.takeSuperDraft();
  await hBr.ctx.fixture.sendSuper("gh br msg", fGhBr.re, fGhBr.override, "", "", { projectContext: fGhBr.project });
  assert.equal(brSayPayloads().at(-1).github_repo, "Tdcle/many");
  assert.equal(brSayPayloads().at(-1).branch, "release/v2");
  assert.equal(brSayPayloads().at(-1).machine, undefined);

  hBr.ctx.fixture.setComposerProject({ type: "github_repo", github_repo: "Tdcle/no-pat", default_branch: "main" });
  hBr.ctx.fixture.openComposerProjectDialog();
  await new Promise((r) => setTimeout(r, 25));
  assert(hBr.getEl("#cp-dlg-body").innerHTML.includes("#/settings/collie?focus=github"), "token_required branch error must guide to GitHub PAT settings");

  // 6g) Auto mode omits branch
  hBr.ctx.fixture.setComposerProject({ type: "auto" });
  const fAuto = hBr.ctx.fixture.takeSuperDraft();
  await hBr.ctx.fixture.sendSuper("auto again", fAuto.re, fAuto.override, "", "", { projectContext: fAuto.project });
  assert.equal(brSayPayloads().at(-1).branch, undefined);
}

async function runWorkflowAndOctocatTests() {
  const wfKeys = ["plan_first", "split_roles", "full_test", "release_smoke", "chrome_qa"];
  const wfTitles = ["方案与摸底", "会话分工", "测试力度", "上线核验", "界面验收"];
  const savedBodies = [];
  const docListeners = new Map();
  const elListeners = new Map();
  const els = new Map();
  const makeClassList = () => {
    const s = new Set();
    return {
      add: (...xs) => xs.forEach((x) => s.add(x)),
      remove: (...xs) => xs.forEach((x) => s.delete(x)),
      toggle: (x, force) => {
        const on = force === undefined ? !s.has(x) : Boolean(force);
        if (on) s.add(x); else s.delete(x);
        return on;
      },
      contains: (x) => s.has(x),
    };
  };
  const makeEl = (id = "") => {
    const listenId = id;
    const attrs = new Map();
    const el = {
      id: id.startsWith("#") ? id.slice(1) : id,
      tagName: "DIV", hidden: false, open: false, disabled: false, value: "", checked: false,
      textContent: "", innerHTML: "", title: "", href: "", dataset: {}, classList: makeClassList(),
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 800, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [], selectionStart: 0, selectionEnd: 0,
      addEventListener(ev, fn) {
        const k = `${listenId}:${ev}`;
        if (!elListeners.has(k)) elListeners.set(k, []);
        elListeners.get(k).push(fn);
      },
      removeEventListener() {},
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      append() {}, appendChild() {}, after() {}, insertAdjacentHTML() {}, remove() {},
      focus() { ctx.document.activeElement = el; }, blur() {}, select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      setSelectionRange(s, e) { el.selectionStart = s; el.selectionEnd = e; },
      getBoundingClientRect: () => ({ top: 0, left: 0, right: 100, bottom: 30, width: 100, height: 30 }),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      showModal() { el.open = true; },
      close() { el.open = false; },
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };
  for (const id of [
    "#app", "#login", "#v-collie", "#v-panel", "#v-devices", "#v-ext", "#detail", "#panel-body",
    "#settings-form", "#settings-actions", "#settings-dirty-hint", "#settings-save-btn",
    "#github-pat-sec", "#gh-pat-input", "#workflow-sec", "#composer-proj-wrap", "#composer-proj-btn",
    "#composer-proj-ico", "#composer-proj-kind", "#composer-proj-label", "#composer-proj-sep", "#composer-proj-branch", "#composer-proj-badge",
    "#composer-proj-clear", "#super-input", "#toasts",
  ]) {
    getEl(id);
  }
  const sf = getEl("#settings-form");
  for (const k of [
    "router_machine", "router_kind", "router_model", "router_effort", "router_args",
    "worker_machine", "worker_kind", "worker_model", "worker_effort", "worker_cwd",
    "rotate_pct", "dream_at", "notify_lark", "notify_level", "notify_webhook",
    "workflow_mode", ...wfKeys.map((k2) => "wf_" + k2),
  ]) {
    sf[k] = makeEl(`sf_${k}`);
    if (k.endsWith("_kind")) sf[k].value = "codex";
    if (k.endsWith("_model")) sf[k].value = "gpt-5.4";
    if (k.endsWith("_effort")) sf[k].value = "medium";
    if (k === "worker_machine") sf[k].value = "wlc";
    if (k === "rotate_pct") sf[k].value = "60";
    if (k === "dream_at") sf[k].value = "04:00";
    if (k === "notify_level") sf[k].value = "normal";
    if (k === "worker_cwd") sf[k].value = "~";
    if (k === "workflow_mode") sf[k].value = "fast";
    if (k.startsWith("wf_")) sf[k].value = "fast";
  }
  const wfSec = getEl("#workflow-sec");
  const wfModeBtns = ["fast", "rigorous", "custom"].map((mode) => {
    const b = makeEl(`wf-mode-${mode}`);
    b.dataset.wfMode = mode;
    if (mode === "fast") b.classList.add("on");
    b.setAttribute("aria-pressed", mode === "fast" ? "true" : "false");
    return b;
  });
  const wfRows = new Map();
  for (const key of wfKeys) {
    const row = makeEl(`wf-row-${key}`);
    const fastBtn = makeEl(`wf-step-${key}-fast`);
    fastBtn.dataset.wfStep = key; fastBtn.dataset.wfVal = "fast";
    fastBtn.classList.add("on"); fastBtn.setAttribute("aria-pressed", "true");
    const rigBtn = makeEl(`wf-step-${key}-rigorous`);
    rigBtn.dataset.wfStep = key; rigBtn.dataset.wfVal = "rigorous";
    rigBtn.setAttribute("aria-pressed", "false");
    const fastDesc = makeEl(`wf-desc-fast-${key}`);
    fastDesc.classList.add("is-active");
    const rigDesc = makeEl(`wf-desc-rig-${key}`);
    row.querySelector = (s) => s === ".wf-opt-fast" ? fastDesc : s === ".wf-opt-rig" ? rigDesc : null;
    row.querySelectorAll = (s) => s === `[data-wf-step="${key}"]` ? [fastBtn, rigBtn] : [];
    wfRows.set(key, { row, fastBtn, rigBtn, fastDesc, rigDesc });
  }
  wfSec.querySelector = (s) => {
    const m = s.match(/^\[data-wf-row="([^"]+)"\]$/);
    return m ? (wfRows.get(m[1])?.row || null) : null;
  };
  wfSec.querySelectorAll = (s) => s === "[data-wf-mode]" ? wfModeBtns : [];
  sf.querySelector = (s) => s === "#workflow-sec" ? wfSec : null;

  let curSettings = {
    router_kind: "codex", router_machine: "", router_model: "gpt-5.4", router_effort: "medium",
    worker_kind: "codex", worker_machine: "wlc", worker_cwd: "~", worker_model: "gpt-5.4", worker_effort: "medium",
    rotate_pct: 60, dream_at: "04:00", notify_lark: false, notify_level: "normal", notify_webhook: "",
    roles: [],
  };
  const jsonRes = (status, data) => ({
    ok: status >= 200 && status < 300, status,
    headers: { get: () => "application/json" },
    async json() { return data; },
    async text() { return JSON.stringify(data); },
  });
  const loc = {
    href: "https://127.0.0.1/#/settings", origin: "https://127.0.0.1",
    pathname: "/", search: "", hash: "#/settings", hostname: "127.0.0.1", protocol: "https:",
    replace(h) { this.hash = h; }, reload() {},
  };
  const ctx = {
    console,
    setTimeout: (fn, ms) => {
      if (ms >= 1000) { const t = globalThis.setTimeout(fn, ms); t.unref?.(); return t; }
      return ms > 0 ? globalThis.setTimeout(fn, Math.min(ms, 5)) : (Promise.resolve().then(fn), 1);
    },
    clearTimeout: (id) => globalThis.clearTimeout(id),
    setInterval: () => 1, clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController,
    crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: loc,
    history: { state: { collieIdx: 0 }, replaceState(st, _, h) { if (h) loc.hash = h.startsWith("#") ? h : loc.hash; } },
    matchMedia: (q) => ({ matches: q.includes("min-width: 1200"), addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {} close() { this.readyState = 2; }
    },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    dispatchEvent() {},
    addEventListener() {},
    removeEventListener() {},
    document: {
      hidden: false, title: "Collie", documentElement: getEl("html"), body: getEl("body"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => els.get(s) || getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => { const e = makeEl(t); e.tagName = t.toUpperCase(); return e; },
      createDocumentFragment: () => makeEl("frag"),
      addEventListener(ev, fn) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push(fn);
      },
      removeEventListener() {},
      dispatchEvent() {},
    },
    fetch: async (url, init = {}) => {
      const s = String(url);
      const method = String(init.method || "GET").toUpperCase();
      const body = init.body && typeof init.body === "string" ? JSON.parse(init.body) : null;
      if (s.includes("/api/super/settings")) {
        if (method === "POST" || method === "PUT") {
          savedBodies.push(body);
          curSettings = { ...curSettings, ...body.settings };
          return jsonRes(200, { settings: curSettings, policies: [], restarted: false });
        }
        return jsonRes(200, { settings: curSettings, policies: [], router_dir: "/home/ubuntu/.collie" });
      }
      if (s.includes("/api/github/status")) {
        return jsonRes(200, { configured: true, masked: "****abcd", login: "tdcle", ok: true, error_code: "" });
      }
      if (s.includes("/api/models?")) return jsonRes(200, { default: "gpt-5.4", default_effort: "medium", models: [{ id: "gpt-5.4", label: "GPT-5.4", efforts: ["medium"] }] });
      if (s.includes("/api/super/lark")) return jsonRes(200, { ready: false });
      if (s.includes("/api/super")) return jsonRes(200, { router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
      if (s.includes("/api/external")) return jsonRes(200, { sessions: [] });
      if (s.includes("/api/history")) return jsonRes(200, { sessions: [] });
      if (s.includes("/api/quotas")) return jsonRes(200, { machines: [] });
      return jsonRes(200, { ok: true, machines: [{ id: "", name: "Hub", local: true, online: true, os: "linux", agents: ["codex"] }], projects: [], agents: [], shells: [], hubs: [], session_meta: {} });
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "route, settingsHTML, bindSettings, settingsFormSnapshot, syncSettingsDirty, setComposerProject, GH_ICO, LINK_ICONS"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 40));

  const emitPanel = async (ev, payload) => {
    if (payload?.target && typeof payload.target.closest !== "function") payload.target.closest = () => null;
    for (const fn of (elListeners.get(`#panel-body:${ev}`) || [])) await fn(payload);
  };
  const clickMode = (mode) => emitPanel("click", {
    target: { closest: (s) => s === "[data-wf-mode]" ? { dataset: { wfMode: mode } } : null },
  });
  const clickStep = (key, val) => emitPanel("click", {
    target: { closest: (s) => s === "[data-wf-step]" ? { dataset: { wfStep: key, wfVal: val } } : null },
  });

  // 1) Initial #/settings render defaults safely to fast mode when workflow is absent
  const renderedSettings = getEl("#panel-body").innerHTML;
  const wfIdx = renderedSettings.indexOf('id="workflow-sec"');
  assert(wfIdx > renderedSettings.indexOf('id="settings-form"') && wfIdx < renderedSettings.indexOf("</form>"),
    "#workflow-sec must sit inside #settings-form");
  for (const title of wfTitles) {
    assert(renderedSettings.includes(title), `Workflow card missing step label: ${title}`);
  }
  assert.equal(getEl("#settings-actions").classList.contains("is-dirty"), false, "Initial settings must be clean");
  assert.equal(wfModeBtns.find((b) => b.dataset.wfMode === "fast").classList.contains("on"), true);

  // 2) Top mode buttons & 5-step linkage
  await clickMode("rigorous");
  for (const k of wfKeys) assert.equal(sf["wf_" + k].value, "rigorous", `rigorous preset must set ${k}=rigorous`);
  assert.equal(wfModeBtns.find((b) => b.dataset.wfMode === "rigorous").classList.contains("on"), true);
  assert.equal(getEl("#settings-actions").classList.contains("is-dirty"), true, "Switching to rigorous must mark dirty");

  await clickMode("fast");
  for (const k of wfKeys) assert.equal(sf["wf_" + k].value, "fast", `fast preset must set ${k}=fast`);
  assert.equal(wfModeBtns.find((b) => b.dataset.wfMode === "fast").classList.contains("on"), true);
  assert.equal(getEl("#settings-actions").classList.contains("is-dirty"), false, "Reverting to fast must clear dirty");

  await clickMode("custom");
  assert.equal(wfModeBtns.find((b) => b.dataset.wfMode === "custom").classList.contains("on"), true, "custom click must highlight 自定义");
  for (const k of wfKeys) assert.equal(sf["wf_" + k].value, "fast", "custom click must keep step values unchanged");
  assert.equal(getEl("#settings-actions").classList.contains("is-dirty"), false, "custom click without step edits must not dirty");

  await clickStep("plan_first", "rigorous");
  await clickStep("chrome_qa", "rigorous");
  assert.equal(sf.workflow_mode.value, "custom");
  assert.equal(wfModeBtns.find((b) => b.dataset.wfMode === "custom").classList.contains("on"), true);
  assert.equal(getEl("#settings-actions").classList.contains("is-dirty"), true);

  await emitPanel("submit", { target: sf, preventDefault() {} });
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(savedBodies.length, 1);
  assert.equal(savedBodies[0].restart, false, "Saving workflow settings must not trigger restart");
  assert.deepEqual(savedBodies[0].settings.workflow, {
    mode: "custom",
    steps: {
      plan_first: "rigorous",
      split_roles: "fast",
      full_test: "fast",
      release_smoke: "fast",
      chrome_qa: "rigorous",
    },
  });
  assert.equal(getEl("#settings-actions").classList.contains("is-dirty"), false, "Successful save must clear dirty");

  await clickStep("split_roles", "rigorous");
  await clickStep("full_test", "rigorous");
  await clickStep("release_smoke", "rigorous");
  assert.equal(wfModeBtns.find((b) => b.dataset.wfMode === "rigorous").classList.contains("on"), true, "All 5 rigorous must auto-highlight 严谨");
  for (const k of wfKeys) await clickStep(k, "fast");
  assert.equal(wfModeBtns.find((b) => b.dataset.wfMode === "fast").classList.contains("on"), true, "All 5 fast must auto-highlight 快速");

  // 3) Octocat SVG & CSS assertions
  const ghIco = ctx.fixture.GH_ICO;
  for (const attr of ['class="ico-github"', 'viewBox="0 0 24 24"', 'fill="currentColor"', 'stroke="none"']) {
    assert(ghIco.includes(attr), `GH_ICO missing ${attr}`);
  }
  assert.equal(ctx.fixture.LINK_ICONS.github, ghIco, "LINK_ICONS.github must reuse GH_ICO");
  assert(renderedSettings.includes('class="ico-github"'), "Settings GitHub PAT card must render Octocat icon");
  ctx.fixture.setComposerProject({ type: "github_repo", github_repo: "Tdcle/collie" });
  assert(getEl("#composer-proj-ico").innerHTML.includes('class="ico-github"'), "Composer capsule must render Octocat in github_repo mode");

  const js03d = fs.readFileSync("web/js/03d-timers-hooks.js", "utf8");
  const js03f = fs.readFileSync("web/js/03f-project-github.js", "utf8");
  const js04 = fs.readFileSync("web/js/04-sessions-quota-devices.js", "utf8");
  const js06 = fs.readFileSync("web/js/06-input-launcher-boot.js", "utf8");
  assert(js03d.includes('<span class="hook-ep-ico">${GH_ICO}</span>'), "Hooks GitHub card must use GH_ICO");
  assert(js03f.includes('gh-repo-pill mono" title="已绑定仓库">${GH_ICO}'), "Project repo pill must use GH_ICO");
  assert(js04.includes('proj-repo-btn" data-proj-repo="${esc(p.id)}"') && js04.includes("${GH_ICO}</button>"), "Sidebar repo button must use GH_ICO");
  assert(js06.includes('key: "project-repo/" + p.id, ico: GH_ICO'), "CmdK project-repo entry must use GH_ICO");

  const css00 = fs.readFileSync("web/css/00-tokens-layout.css", "utf8");
  assert(css00.includes("svg.ico-github") && css00.includes("fill: currentColor !important;") && css00.includes("stroke: none !important;"),
    "00-tokens-layout.css must override fill/stroke for svg.ico-github");
  const css03 = fs.readFileSync("web/css/03-devices-pickers-memory.css", "utf8");
  assert(css03.includes(".set-workflow-sec") && css03.includes(".wf-row"), "03-devices-pickers-memory.css must style workflow mode card");
  assert(!/drawer|side-sheet/i.test(css03), "03-devices-pickers-memory.css must not introduce drawer/side-sheet");
}

function runMarkdownInlineCodeLinkAndUIPolishTests() {
  const { mdRender } = auth.fixture;
  const ctrlRe = /[\u0000-\u0004]/;
  const nestedAnchorRe = /<a\b[^>]*>[\s\S]*?<a\b/i;

  // 1. Single inline-code link (exact production reproducer)
  const single = mdRender("[`64952afe`](https://github.com/Tdcle/collie/commit/64952afe)");
  assert(!ctrlRe.test(single), `Placeholder control char leaked in single inline-code link: ${JSON.stringify(single)}`);
  assert.match(single, /<a href="https:\/\/github\.com\/Tdcle\/collie\/commit\/64952afe"[^>]*><code>64952afe<\/code><\/a>/, "Single inline-code link must render <a><code>64952afe</code></a>");

  // 2. Multiple inline-code links on the same line
  const multi = mdRender("已提交 [`64952afe`](https://github.com/Tdcle/collie/commit/64952afe) 与 [`ffeb3069`](https://github.com/Tdcle/collie/commit/ffeb3069)");
  assert(!ctrlRe.test(multi), `Placeholder control char leaked in multi inline-code links: ${JSON.stringify(multi)}`);
  assert(multi.includes('href="https://github.com/Tdcle/collie/commit/64952afe"') && multi.includes("<code>64952afe</code>"), "First inline-code commit link missing");
  assert(multi.includes('href="https://github.com/Tdcle/collie/commit/ffeb3069"') && multi.includes("<code>ffeb3069</code>"), "Second inline-code commit link missing");

  // 3. Bold wrapping inline-code link
  const boldOuter = mdRender("**[`64952afe`](https://github.com/Tdcle/collie/commit/64952afe)**");
  assert(!ctrlRe.test(boldOuter), "Control char leaked in bold-wrapped inline-code link");
  assert.match(boldOuter, /<strong><a href="https:\/\/github\.com\/Tdcle\/collie\/commit\/64952afe"[^>]*><code>64952afe<\/code><\/a><\/strong>/);

  // 4. Bold inside link label wrapping inline code
  const boldInner = mdRender("[**`64952afe`**](https://github.com/Tdcle/collie/commit/64952afe)");
  assert(!ctrlRe.test(boldInner), "Control char leaked in bold-inner inline-code link");
  assert.match(boldInner, /<a href="https:\/\/github\.com\/Tdcle\/collie\/commit\/64952afe"[^>]*><strong><code>64952afe<\/code><\/strong><\/a>/);

  // 5. Multiple inline code spans inside one link label
  const multiInLabel = mdRender("[对比 `64952afe` 与 `ffeb3069`](https://github.com/Tdcle/collie)");
  assert(!ctrlRe.test(multiInLabel), "Control char leaked in multi-code link label");
  assert.match(multiInLabel, /<a href="https:\/\/github\.com\/Tdcle\/collie"[^>]*>对比 <code>64952afe<\/code> 与 <code>ffeb3069<\/code><\/a>/);

  // 6. Inline-code path / URL inside an outer Markdown link (must NOT produce nested <a>)
  const codePathLink = mdRender("[`~/reports/eval.html`](https://github.com/Tdcle/collie)");
  const codeUrlLink = mdRender("[`https://example.com`](https://github.com/Tdcle/collie)");
  for (const [label, html, inner] of [
    ["code path in link", codePathLink, "<code>~/reports/eval.html</code>"],
    ["code url in link", codeUrlLink, "<code>https://example.com</code>"],
  ]) {
    assert(!ctrlRe.test(html), `Control char leaked in ${label}`);
    assert(!nestedAnchorRe.test(html), `Nested <a> produced in ${label}: ${html}`);
    assert(html.includes(inner), `Expected ${inner} inside ${label}: ${html}`);
  }

  // 7. File-path Markdown links with inline code label
  const fileUri = mdRender("[`bundle.go`](file:///tmp/bundle.go)");
  const angleFile = mdRender("[`epochs.csv`](<C:/Users/26422/Documents/SFD-Net 2/epochs.csv>)");
  assert(!ctrlRe.test(fileUri) && !nestedAnchorRe.test(fileUri), "Invalid output for file:// inline-code link");
  assert.match(fileUri, /<a class="fpath"[^>]*data-path="\/tmp\/bundle\.go"[^>]*><code>bundle\.go<\/code><\/a>/);
  assert(!ctrlRe.test(angleFile) && !nestedAnchorRe.test(angleFile), "Invalid output for angle-bracket file inline-code link");
  assert.match(angleFile, /<a class="fpath"[^>]*data-path="C:\/Users\/26422\/Documents\/SFD-Net 2\/epochs\.csv"[^>]*><code>epochs\.csv<\/code><\/a>/);

  // 8. Double underscores inside link URL must remain untouched
  const urlUnderscore = mdRender("[`fn`](https://example.com/a__b__c)");
  assert(!ctrlRe.test(urlUnderscore), "Control char leaked in underscore URL link");
  assert(urlUnderscore.includes('href="https://example.com/a__b__c"') && !urlUnderscore.includes("<strong>"), "Double underscore in URL corrupted by bold pass");

  // 9. Literal Markdown link inside inline code stays code
  const literalCode = mdRender("`see [a](https://example.com)`");
  assert(!ctrlRe.test(literalCode), "Control char leaked in literal code span");
  assert(literalCode.includes("<code>see [a](https://example.com)</code>"), "Literal Markdown link inside inline code must stay literal");

  // 10. Rich blocks: metrics, steps, GFM table, <details>
  const richMd = [
    "```metrics",
    "提交 | [`64952afe`](https://github.com/Tdcle/collie/commit/64952afe) | +1",
    "```",
    "",
    "```steps",
    "[x] 核验 [`64952afe`](https://github.com/Tdcle/collie/commit/64952afe) | 完成",
    "```",
    "",
    "| 项目 | 提交 |",
    "| --- | --- |",
    "| Collie | [`64952afe`](https://github.com/Tdcle/collie/commit/64952afe) |",
    "",
    "<details>",
    "<summary>明细 [`64952afe`](https://github.com/Tdcle/collie/commit/64952afe)</summary>",
    "详见 [`ffeb3069`](https://github.com/Tdcle/collie/commit/ffeb3069)",
    "</details>",
  ].join("\n");
  const richHtml = mdRender(richMd);
  assert(!ctrlRe.test(richHtml), "Control char leaked inside rich Markdown blocks");
  assert.equal((richHtml.match(/<code>64952afe<\/code>/g) || []).length, 4, "Expected all 4 inline-code links inside rich blocks to render");
  assert(richHtml.includes("<code>ffeb3069</code>"), "Expected inline-code link inside <details> body to render");

  // 11. XSS & placeholder forgery protections
  const xssHtml = mdRender("[`<img src=x onerror=alert(1)>`](https://example.com)");
  assert(!ctrlRe.test(xssHtml) && !/<img\b/i.test(xssHtml) && xssHtml.includes("&lt;img src=x onerror=alert(1)&gt;"), "XSS payload inside inline-code link must stay escaped");

  const jsUrl = mdRender("[`code`](javascript:alert(1))");
  assert(!ctrlRe.test(jsUrl) && !/href\s*=\s*"javascript:/i.test(jsUrl), "javascript: URI must never become href");

  const forgedInput = mdRender("\u00010\u0001 \u00020\u0002 [`abc`](https://example.com)");
  assert(!ctrlRe.test(forgedInput) && forgedInput.includes('href="https://example.com"') && forgedInput.includes("<code>abc</code>"), "Forged control chars must be stripped safely");

  const forgedPct = mdRender("[`a`](file:///tmp/x%010%01y.txt)");
  assert(!ctrlRe.test(forgedPct) && forgedPct.includes("<code>a</code>"), "Percent-encoded control chars in file:// URI must be stripped safely");

  const tickInUrl = mdRender("[x](https://example.com/`a`)");
  assert(!ctrlRe.test(tickInUrl) && tickInUrl.includes("<code>a</code>"), "Backtick adjacent to/inside URL must not leak control chars");

  const imgAltCode = mdRender("![`alt`](https://example.com/a.png)");
  assert(!ctrlRe.test(imgAltCode) && imgAltCode.includes('alt="alt"'), "Inline code in image alt must resolve cleanly to plain text");

  // 12. UI Radius & De-blued Alpine Slate Surface CSS contracts
  const css00 = fs.readFileSync("web/css/00-tokens-layout.css", "utf8");
  const css01 = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  const css02 = fs.readFileSync("web/css/02-panels-overlays.css", "utf8");
  const css03 = fs.readFileSync("web/css/03-devices-pickers-memory.css", "utf8");
  const css04 = fs.readFileSync("web/css/04-brain-trajectory-quota.css", "utf8");
  const cssAll = fs.readdirSync("web/css").filter((f) => f.endsWith(".css")).sort()
    .map((f) => fs.readFileSync("web/css/" + f, "utf8")).join("\n");

  for (const tok of ["--r-sm:", "--r-md:", "--r-lg:", "--r-composer-shell:", "--r-composer-card:", "--ctl-bg:", "--ctl-border:"]) {
    assert(css00.includes(tok), `00-tokens-layout.css missing token ${tok}`);
  }
  assert.equal((css00.match(/--ctl-bg:/g) || []).length, 3, "--ctl-bg must be defined for light, prefers-dark, and data-theme=dark");
  assert.equal((css00.match(/--ctl-border:/g) || []).length, 3, "--ctl-border must be defined for light, prefers-dark, and data-theme=dark");
  for (const tok of ["--composer-shell-bg:", "--composer-card-bg:", "--composer-ghost-hover:", "--composer-send-idle-bg:"]) {
    assert.equal((css00.match(new RegExp(tok, "g")) || []).length, 3, `${tok} must be defined for light, prefers-dark, and data-theme=dark`);
  }

  const ruleOf = (css, re) => (css.match(re)?.[0] || "");
  assert.match(ruleOf(css01, /^\.cbox\s*\{[^}]+\}/m), /border-radius:\s*var\(--r-composer-card\)/, ".cbox must use --r-composer-card");
  assert(!ruleOf(css01, /^\.cbox:focus-within\s*\{[^}]+\}/m).includes("var(--signal)"), ".cbox:focus-within must avoid hard blue --signal outline");
  assert.match(ruleOf(css01, /^\.cbar\s+\.chips\s*\{[^}]+\}/m), /background:\s*transparent;\s*border:\s*0;/, ".cbar .chips must be borderless with transparent background");

  for (const [name, css, re] of [
    [".composer-proj-wrap", css01, /^\.composer-proj-wrap\s*\{[^}]+\}/m],
    [".dispatch-auto-pill", css04, /^\.dispatch-auto-pill\s*\{[^}]+\}/m],
    [".router-pill", css04, /^\.router-pill\s*\{[^}]+\}/m],
    [".head-status", css00, /^\.head-status\s*\{[^}]+\}/m],
    [".nb-float", css02, /^\.nb-float\s*\{[^}]+\}/m],
    [".sf-btn", css00, /^\.sf-btn\s*\{[^}]+\}/m],
    [".pick.chip", css03, /^\.pick\.chip\s*\{[^}]+\}/m],
  ]) {
    const blk = ruleOf(css, re);
    assert(blk, `Missing CSS block for ${name}`);
    assert(!/border-radius:\s*999px/.test(blk), `${name} must not use 999px pill radius`);
  }
  for (const [name, css, re] of [
    [".composer-proj-wrap", css01, /^\.composer-proj-wrap\s*\{[^}]+\}/m],
    [".dispatch-auto-pill", css04, /^\.dispatch-auto-pill\s*\{[^}]+\}/m],
    [".pick.chip", css03, /^\.pick\.chip\s*\{[^}]+\}/m],
  ]) {
    const blk = ruleOf(css, re);
    assert(/border:\s*0;/.test(blk) && /background:\s*transparent;/.test(blk), `${name} must be borderless ghost control`);
    assert(!/--signal-soft/.test(blk), `${name} must not use blue --signal-soft fill`);
  }
  assert(!/background:\s*var\(--signal-soft\)/.test(css01.match(/\.composer-proj-wrap\[[^\]]+\]\s*\{[^}]+\}/g)?.join("\n") || ""),
    "Project trigger modes must not use blue --signal-soft fill");
  assert(cssAll.includes(".msg.assistant a:not(.re) > code"), "Expected subtle inline-code-in-link styling");
}

async function runComposerModelsSWRAndLockTests() {
  // 1) Static HTML & Alpine Slate CSS contracts
  const indexHTML = fs.readFileSync("web/index.html", "utf8");
  assert(indexHTML.includes('id="t-machine-lock"') && indexHTML.includes('id="t-machine-lock-text"') && indexHTML.includes('id="t-machine-lock-badge"'),
    "web/index.html must include readonly #t-machine-lock elements");
  assert(indexHTML.includes('id="t-model-loading"') && indexHTML.includes("加载模型中…"),
    "web/index.html must include #t-model-loading placeholder");
  const idxMachine = indexHTML.indexOf('id="t-machine"');
  const idxLock = indexHTML.indexOf('id="t-machine-lock"');
  const idxKind = indexHTML.indexOf('id="t-kind"');
  const idxLoading = indexHTML.indexOf('id="t-model-loading"');
  const idxModel = indexHTML.indexOf('id="t-model"');
  assert(idxMachine > 0 && idxLock > idxMachine && idxKind > idxLock && idxLoading > idxKind && idxModel > idxLoading,
    "Dispatch chip order must be #t-machine -> #t-machine-lock -> #t-kind -> #t-model-loading -> #t-model");

  const quotaCSS = fs.readFileSync("web/css/04-brain-trajectory-quota.css", "utf8");
  const convCSS = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  const lockRule = (quotaCSS.match(/^\.chip-lock\s*\{[^}]+\}/m)?.[0] || "");
  const loadRule = (quotaCSS.match(/^\.chip-loading\s*\{[^}]+\}/m)?.[0] || "");
  assert(lockRule.includes("border-radius: var(--r-sm)") && /border:\s*0;/.test(lockRule) && /background:\s*transparent;/.test(lockRule),
    ".chip-lock must be borderless with --r-sm and transparent background");
  assert(loadRule.includes("border-radius: var(--r-sm)") && /border:\s*0;/.test(loadRule) && /background:\s*transparent;/.test(loadRule),
    ".chip-loading must be borderless with --r-sm and transparent background");
  for (const [name, blk] of [[".chip-lock", lockRule], [".chip-loading", loadRule]]) {
    assert(!/999px/.test(blk), `${name} must not use 999px pill radius`);
    assert(!/--signal-soft/.test(blk), `${name} must not use blue --signal-soft fill`);
  }
  assert(convCSS.includes("#super-composer .chip-lock") && convCSS.includes("#super-composer .chip-loading"),
    "01-conversation-composer.css must define compact mobile rules for .chip-lock and .chip-loading");

  const createDeferred = () => {
    let resolve, reject;
    const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
    return { promise, resolve, reject };
  };

  const makeHarness = async ({
    localInit = {},
    workerMachine = "wlc",
    machines = [
      { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true, agents: ["codex"] },
      { id: "wlc", name: "Win", os: "windows/amd64", home: "C:\\Users\\alice", local: false, online: true, agents: ["codex", "agy"] },
      { id: "mac-off", name: "Mac", os: "darwin/arm64", home: "/Users/alice", local: false, online: false, agents: ["codex", "agy"] },
    ],
    projects = [
      { id: "prj_win", name: "CollieWin", machine: "wlc", cwd: "C:\\work\\collie", kind: "codex" },
      { id: "prj_off", name: "OfflineProj", machine: "mac-off", cwd: "/Users/alice/app", kind: "codex" },
    ],
    modelsHandler = null,
    initHash = "#/collie",
  } = {}) => {
    const RealDate = Date;
    let nowMs = 1_800_000_000_000;
    class FakeDate extends RealDate {
      constructor(...args) { super(...(args.length ? args : [nowMs])); }
      static now() { return nowMs; }
    }
    const els = new Map();
    const elListeners = new Map();
    const localMap = new Map(Object.entries(localInit));
    const modelCalls = [];
    let curModelsHandler = modelsHandler;

    const makeEl = (id = "") => {
      const classes = new Set();
      const attrs = new Map();
      const el = {
        id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 600, clientHeight: 600, offsetWidth: 260,
        selectedOptions: [],
        classList: {
          add(...cs) { cs.forEach((c) => c && classes.add(c)); },
          remove(...cs) { cs.forEach((c) => classes.delete(c)); },
          toggle(c, f) { const on = f === undefined ? !classes.has(c) : Boolean(f); if (on) classes.add(c); else classes.delete(c); return on; },
          contains(c) { return classes.has(c); },
        },
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          (elListeners.get(k) || elListeners.set(k, []).get(k)).push(fn);
        },
        removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(k, String(v)); },
        getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
        removeAttribute(k) { attrs.delete(k); },
        focus() { ctx.document.activeElement = el; },
        select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
        getBoundingClientRect() { return { left: 0, top: 0, right: 200, bottom: 40, width: 80, height: 32 }; },
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        closest: () => null,
        showModal() { el.open = true; },
        close() { el.open = false; },
      };
      el.parentElement = el;
      el.parentNode = el;
      return el;
    };
    const getEl = (s) => {
      if (!els.has(s)) els.set(s, makeEl(s));
      return els.get(s);
    };
    for (const id of [
      "#app", "#login", "#v-collie", "#v-panel", "#v-devices", "#v-ext", "#detail",
      "#super-composer", "#super-input", "#super-thread",
      "#t-auto-pill", "#cbar-label", "#t-reset", "#t-machine", "#t-machine-lock",
      "#t-machine-lock-text", "#t-machine-lock-badge", "#t-kind", "#t-model-loading", "#t-model", "#t-effort",
      "#composer-proj-wrap", "#composer-proj-btn", "#composer-proj-ico", "#composer-proj-kind", "#composer-proj-label", "#composer-proj-sep", "#composer-proj-branch", "#composer-proj-badge", "#composer-proj-clear",
      "#toasts",
    ]) {
      getEl(id);
    }
    for (const selId of ["#t-machine", "#t-kind", "#t-model", "#t-effort"]) {
      const sel = getEl(selId);
      const pv = makeEl(selId + "-pv");
      const pickBtn = makeEl(selId + "-pick");
      pickBtn.querySelector = (s) => s === ".pv" ? pv : makeEl(s);
      sel._pick = pickBtn;
    }

    const ctx = {
      console, Date: FakeDate,
      setTimeout: (fn, ms) => {
        if (ms >= 1000) {
          const t = globalThis.setTimeout(fn, ms);
          t.unref?.();
          return t;
        }
        return ms > 0 ? globalThis.setTimeout(fn, Math.min(ms, 5)) : (Promise.resolve().then(fn), 1);
      },
      clearTimeout: (id) => globalThis.clearTimeout(id),
      setInterval: () => 1, clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; }, cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController,
      crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
      localStorage: {
        getItem: (k) => localMap.has(k) ? localMap.get(k) : null,
        setItem: (k, v) => localMap.set(k, String(v)),
        removeItem: (k) => localMap.delete(k),
      },
      sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
      location: {
        href: "https://127.0.0.1/" + initHash, origin: "https://127.0.0.1",
        pathname: "/", search: "", hash: initHash, hostname: "127.0.0.1", protocol: "https:",
        replace(h) { this.hash = h; }, reload() {},
      },
      history: { state: { collieIdx: 0 }, replaceState() {} },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class { constructor() { this.readyState = 1; } addEventListener() {} close() {} },
      Event: class { constructor(t) { this.type = t; } },
      CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
      dispatchEvent() {}, addEventListener() {},
      document: {
        hidden: false, title: "Collie", body: getEl("body"), documentElement: getEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
      },
      fetch: async (u) => {
        const s = String(u);
        const jsonRes = (status, data) => ({
          ok: status >= 200 && status < 300, status, statusText: String(status),
          headers: { get: () => "" },
          json: async () => data,
        });
        if (s.startsWith("/api/models?")) {
          const qp = new URL(s, "https://127.0.0.1").searchParams;
          const kind = qp.get("kind") || "";
          const machine = qp.get("machine") || "";
          modelCalls.push({ url: s, kind, machine });
          if (curModelsHandler) {
            const res = await curModelsHandler({ kind, machine, url: s });
            if (res && res.status && res.status >= 400) return jsonRes(res.status, res.data || { error: "fail" });
            return jsonRes(200, res);
          }
          return jsonRes(200, { kind, models: [], efforts: [] });
        }
        if (s.includes("/api/devices")) return jsonRes(500, { error: "skip" });
        if (s.includes("/api/super/settings")) {
          return jsonRes(200, { settings: { router_kind: "codex", router_machine: "", worker_kind: "codex", worker_machine: workerMachine, worker_model: "", worker_effort: "", roles: [] } });
        }
        if (s.includes("/api/super")) return jsonRes(200, { router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
        if (s.includes("/api/external")) return jsonRes(200, { sessions: [] });
        if (s.includes("/api/history")) return jsonRes(200, { sessions: [] });
        if (s.includes("/api/quotas")) return jsonRes(200, { machines: [] });
        return jsonRes(200, { ok: true, machines, projects, agents: [], shells: [], hubs: [], session_meta: {} });
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "modelsFor, peekModels, modelChoice, effortsFor, prewarmComposerModels, scheduleComposerModelPrewarm, renderTarget, renderModelChips, setComposerProject, closePick, setPickOpen(s) { pickOpen = s; }, setOverrideOpen(v) { overrideOpen = v; }, setTarget(t) { target = t; }, getOverrideState() { return { overrideOpen, target }; }, getView() { return view; }, setView(v) { view = v; }"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 30));

    const emit = async (sel, ev, payload = {}) => {
      for (const fn of (elListeners.get(`${sel}:${ev}`) || [])) await fn(payload);
    };
    return {
      ctx, getEl, localMap, modelCalls, emit,
      getNow: () => nowMs,
      advanceMs: (ms) => { nowMs += ms; },
      setModelsHandler: (fn) => { curModelsHandler = fn; },
    };
  };

  const rawAgyV1 = {
    kind: "agy",
    default: "gemini-4-neon-medium",
    models: [
      { id: "gemini-4-neon-low", label: "Gemini 4 Neon (Low)" },
      { id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)" },
      { id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)" },
    ],
    efforts: [],
  };
  const rawAgyV2 = {
    kind: "agy",
    default: "gemini-4-neon-medium",
    models: [
      ...rawAgyV1.models,
      { id: "gemini-4-pro-low", label: "Gemini 4 Pro (Low)" },
      { id: "gemini-4-pro-high", label: "Gemini 4 Pro (High)" },
    ],
    efforts: [],
  };

  // 2) Cold loading placeholder + persistence
  const coldDef = createDeferred();
  const hCold = await makeHarness({
    modelsHandler: ({ kind, machine }) => {
      if (kind === "agy" && machine === "wlc") return coldDef.promise;
      return { kind, models: [], efforts: [] };
    },
  });
  hCold.ctx.fixture.setOverrideOpen(true);
  hCold.ctx.fixture.setTarget({ machine: "wlc", kind: "agy", model: "", effort: "" });
  const renderP = hCold.ctx.fixture.renderModelChips();
  assert.equal(hCold.getEl("#t-model-loading").hidden, false, "Cold probe must show #t-model-loading");
  assert.equal(hCold.getEl("#t-model").hidden, true, "Cold probe must hide #t-model while loading");
  assert.equal(hCold.getEl("#t-effort").hidden, true, "Cold probe must hide #t-effort while loading");
  coldDef.resolve(rawAgyV1);
  await renderP;
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(hCold.getEl("#t-model-loading").hidden, true, "Resolved probe must hide #t-model-loading");
  assert.equal(hCold.getEl("#t-model").hidden, false, "Resolved probe must show #t-model");
  assert.equal(hCold.getEl("#t-effort").hidden, false, "Resolved probe must show #t-effort");
  assert(hCold.getEl("#t-model").innerHTML.includes("Gemini 4 Neon"));
  const savedCatalogRaw = hCold.localMap.get("collie.modelCatalog");
  assert(savedCatalogRaw, "Successful non-empty probe must persist to localStorage collie.modelCatalog");
  assert.equal(JSON.parse(savedCatalogRaw)["agy@wlc"].raw.models.length, 3, "Persisted entry must keep raw pre-agyCatalog models");

  // 3) Fresh reload SWR hit (0ms synchronous render, 0 network requests, aliases Map reconstructed)
  const hFresh = await makeHarness({
    localInit: { "collie.modelCatalog": savedCatalogRaw },
    modelsHandler: ({ kind, machine }) => {
      if (kind === "agy" && machine === "wlc") {
        throw new Error("Fresh persisted cache must not hit /api/models for agy@wlc");
      }
      return { kind, models: [], efforts: [] };
    },
  });
  hFresh.ctx.fixture.setOverrideOpen(true);
  hFresh.ctx.fixture.setTarget({ machine: "wlc", kind: "agy", model: "", effort: "" });
  hFresh.ctx.fixture.renderModelChips();
  assert.equal(hFresh.getEl("#t-model-loading").hidden, true, "Fresh persisted cache must never show loading placeholder");
  assert.equal(hFresh.getEl("#t-model").hidden, false, "Fresh persisted cache must immediately show #t-model");
  assert.equal(hFresh.getEl("#t-effort").hidden, false, "Fresh persisted cache must immediately show #t-effort");
  assert(hFresh.getEl("#t-model").innerHTML.includes("Gemini 4 Neon"));
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(hFresh.modelCalls.filter((c) => c.kind === "agy" && c.machine === "wlc").length, 0, "Fresh persisted cache must trigger 0 /api/models requests for agy@wlc");
  const hydratedChoice = hFresh.ctx.fixture.modelChoice(hFresh.ctx.fixture.peekModels("agy", "wlc"), "gemini-4-neon-high", "");
  assert.equal(hydratedChoice.model, "gemini-4-neon", "Hydrated agyCatalog must reconstruct aliases Map");
  assert.equal(hydratedChoice.effort, "high", "Hydrated agyCatalog alias must recover effort");

  // 4) Stale reload SWR + singleflight dedup + open dropdown protection + failure preservation
  const staleDef = createDeferred();
  const hStale = await makeHarness({
    localInit: {
      "collie.modelCatalog": JSON.stringify({
        "agy@wlc": { at: 1_800_000_000_000 - 15 * 60 * 1000, raw: rawAgyV1 },
      }),
    },
    modelsHandler: ({ kind, machine }) => {
      if (kind === "agy" && machine === "wlc") return staleDef.promise;
      return { kind, models: [], efforts: [] };
    },
  });
  hStale.ctx.fixture.setOverrideOpen(true);
  hStale.ctx.fixture.setTarget({ machine: "wlc", kind: "agy", model: "gemini-4-neon", effort: "high" });
  hStale.ctx.fixture.renderModelChips();
  assert.equal(hStale.getEl("#t-model-loading").hidden, true, "Stale cache must render immediately without loading placeholder");
  assert.equal(hStale.getEl("#t-model").hidden, false);
  assert(hStale.getEl("#t-model").innerHTML.includes("Gemini 4 Neon"));
  await hStale.ctx.fixture.modelsFor("agy", "wlc");
  const agyStaleCalls = hStale.modelCalls.filter((c) => c.kind === "agy" && c.machine === "wlc");
  assert.equal(agyStaleCalls.length, 1, "Stale SWR background refresh must deduplicate concurrent requests");

  // Open dropdown protects DOM from sudden rewrite while browsing
  hStale.ctx.fixture.setPickOpen(hStale.getEl("#t-model"));
  staleDef.resolve(rawAgyV2);
  await new Promise((r) => setTimeout(r, 20));
  assert(!hStale.getEl("#t-model").innerHTML.includes("Gemini 4 Pro"), "Open #t-model dropdown must defer SWR DOM update");
  hStale.ctx.fixture.closePick(false);
  await new Promise((r) => setTimeout(r, 20));
  assert(hStale.getEl("#t-model").innerHTML.includes("Gemini 4 Pro"), "Closing dropdown must apply deferred SWR catalog update");
  assert.equal(hStale.ctx.fixture.getOverrideState().target.model, "gemini-4-neon", "SWR update must preserve selected model");
  assert.equal(hStale.ctx.fixture.getOverrideState().target.effort, "high", "SWR update must preserve selected effort");

  // Failed background refresh keeps existing non-empty cache intact
  hStale.advanceMs(11 * 60 * 1000);
  hStale.setModelsHandler(() => ({ status: 503, data: { error: "offline" } }));
  const preserved = await hStale.ctx.fixture.modelsFor("agy", "wlc");
  assert(preserved.models.some((m) => m.id === "gemini-4-pro"), "Stale failure must preserve existing catalog");
  await new Promise((r) => setTimeout(r, 20));
  assert(JSON.parse(hStale.localMap.get("collie.modelCatalog"))["agy@wlc"].raw.models.length === 5,
    "Stale failure must not wipe persisted catalog");

  // 5) Cold failure & empty list graceful fallback (never stuck, never persisted)
  for (const [label, handler] of [
    ["error", () => ({ status: 500, data: { error: "boom" } })],
    ["empty", () => ({ kind: "agy", models: [], efforts: [] })],
  ]) {
    const hFail = await makeHarness({ modelsHandler: handler });
    hFail.ctx.fixture.setOverrideOpen(true);
    hFail.ctx.fixture.setTarget({ machine: "wlc", kind: "agy", model: "", effort: "" });
    await hFail.ctx.fixture.renderModelChips();
    await new Promise((r) => setTimeout(r, 15));
    assert.equal(hFail.getEl("#t-model-loading").hidden, true, `Cold ${label} must clear loading placeholder`);
    assert.equal(hFail.getEl("#t-model").hidden, false, `Cold ${label} must fall back to default #t-model`);
    assert(hFail.getEl("#t-model").innerHTML.includes("默认"), `Cold ${label} must keep default option`);
    assert.equal(hFail.getEl("#t-effort").hidden, true, `Cold ${label} must hide #t-effort`);
    assert.equal(hFail.localMap.get("collie.modelCatalog"), undefined, `Cold ${label} must not persist empty catalog`);
  }

  // 6) Silent background prewarm (idle + #t-auto-pill, deduped, skips offline machines, gated to view=collie)
  const prewarmCodexDef = createDeferred();
  const prewarmAgyDef = createDeferred();
  const hPre = await makeHarness({
    modelsHandler: ({ kind, machine }) => {
      if (machine === "wlc" && kind === "codex") return prewarmCodexDef.promise;
      if (machine === "wlc" && kind === "agy") return prewarmAgyDef.promise;
      return { kind, models: [], efforts: [] };
    },
  });
  hPre.ctx.fixture.prewarmComposerModels();
  hPre.ctx.fixture.prewarmComposerModels();
  await hPre.emit("#t-auto-pill", "click", { preventDefault() {} });
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(hPre.modelCalls.filter((c) => c.machine === "wlc" && c.kind === "codex").length, 1, "Prewarm must dedupe codex@wlc");
  assert.equal(hPre.modelCalls.filter((c) => c.machine === "wlc" && c.kind === "agy").length, 1, "Prewarm must dedupe agy@wlc");
  assert.equal(hPre.modelCalls.filter((c) => c.machine === "mac-off").length, 0, "Prewarm must skip offline machine");
  prewarmCodexDef.resolve({ kind: "codex", default: "gpt-5.4", models: [{ id: "gpt-5.4", label: "GPT-5.4", efforts: ["medium"] }] });
  prewarmAgyDef.resolve(rawAgyV1);
  await new Promise((r) => setTimeout(r, 20));

  const hPreGate = await makeHarness({ initHash: "#/devices" });
  hPreGate.modelCalls.length = 0;
  hPreGate.ctx.fixture.setView("settings");
  hPreGate.ctx.fixture.scheduleComposerModelPrewarm(0);
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(hPreGate.modelCalls.length, 0, "scheduleComposerModelPrewarm must not run outside #/collie");
  hPreGate.ctx.fixture.setView("collie");
  hPreGate.ctx.fixture.scheduleComposerModelPrewarm(0);
  await new Promise((r) => setTimeout(r, 20));
  assert(hPreGate.modelCalls.some((c) => c.machine === "wlc" && c.kind === "codex"), "Idle prewarm on #/collie must warm codex@wlc");
  assert(hPreGate.modelCalls.some((c) => c.machine === "wlc" && c.kind === "agy"), "Idle prewarm on #/collie must warm agy@wlc");

  // 7) Readonly machine lock hint across auto / project / offline / temp_dir / github_repo / reset
  const hLock = await makeHarness();
  hLock.ctx.fixture.setOverrideOpen(true);
  hLock.ctx.fixture.setTarget({ machine: "", kind: "", model: "", effort: "" });
  await hLock.ctx.fixture.renderTarget();
  assert.equal(hLock.getEl("#t-machine").hidden, false, "auto mode must show editable #t-machine");
  assert.equal(hLock.getEl("#t-machine-lock").hidden, true, "auto mode must hide #t-machine-lock");

  hLock.ctx.fixture.setComposerProject({ type: "project", project_id: "prj_win" });
  await hLock.ctx.fixture.renderTarget();
  assert.equal(hLock.getEl("#t-machine").hidden, true);
  assert.equal(hLock.getEl("#t-machine-lock").hidden, false);
  assert.equal(hLock.getEl("#t-machine-lock-text").textContent, "随项目 · Win");
  assert.equal(hLock.getEl("#t-machine-lock").classList.contains("is-offline"), false);
  assert.equal(hLock.getEl("#t-machine-lock-badge").hidden, true);
  assert(hLock.getEl("#t-machine-lock").title.includes("绑定在 Win") && hLock.getEl("#t-machine-lock").title.includes("清除项目锁定后可切换电脑"));

  hLock.ctx.fixture.setComposerProject({ type: "project", project_id: "prj_off" });
  await hLock.ctx.fixture.renderTarget();
  assert.equal(hLock.getEl("#t-machine-lock-text").textContent, "随项目 · Mac");
  assert.equal(hLock.getEl("#t-machine-lock").classList.contains("is-offline"), true);
  assert.equal(hLock.getEl("#t-machine-lock-badge").hidden, false);
  assert.equal(hLock.getEl("#t-machine-lock-badge").textContent, "离线");

  hLock.ctx.fixture.setComposerProject({ type: "temp_dir", machine: "wlc", cwd: "C:\\demo" });
  await hLock.ctx.fixture.renderTarget();
  assert.equal(hLock.getEl("#t-machine-lock-text").textContent, "随目录 · Win");
  assert.equal(hLock.getEl("#t-machine-lock").dataset.lockMode, "temp_dir");

  hLock.ctx.fixture.setComposerProject({ type: "github_repo", github_repo: "Tdcle/collie" });
  await hLock.ctx.fixture.renderTarget();
  assert.equal(hLock.getEl("#t-machine").hidden, true);
  assert.equal(hLock.getEl("#t-machine-lock-text").textContent, "仅远端仓");
  assert.equal(hLock.getEl("#t-machine-lock").dataset.lockMode, "github_repo");

  hLock.ctx.fixture.setComposerProject({ type: "auto" });
  await hLock.ctx.fixture.renderTarget();
  assert.equal(hLock.getEl("#t-machine-lock").hidden, true, "Clearing project lock must hide #t-machine-lock");
  assert.equal(hLock.getEl("#t-machine").hidden, false, "Clearing project lock must restore #t-machine");

  hLock.ctx.fixture.setComposerProject({ type: "project", project_id: "prj_win" });
  await hLock.ctx.fixture.renderTarget();
  await hLock.emit("#t-reset", "click");
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(hLock.getEl("#t-machine-lock").hidden, true, "Clicking #t-reset must hide #t-machine-lock");
  assert.equal(hLock.getEl("#t-model-loading").hidden, true, "Clicking #t-reset must hide #t-model-loading");
  assert.equal(hLock.getEl("#t-auto-pill").hidden, false, "Clicking #t-reset must restore #t-auto-pill");
}

async function runAutoReloadUpdateTests() {
  async function createHarness({ initialStorage = {}, throwOnGet = false, throwOnSet = false, fetchOverride = null } = {}) {
    let now = 0;
    let nextTimerId = 1;
    let serverBuild = "b1";
    const timers = new Map();
    const docListeners = new Map();
    const winListeners = new Map();
    const elListeners = new Map();
    const storageMap = new Map(Object.entries(initialStorage));
    const els = new Map();
    let reloadCount = 0;

    const makeClassList = () => {
      const s = new Set();
      return {
        add: (...xs) => xs.forEach((x) => s.add(x)),
        remove: (...xs) => xs.forEach((x) => s.delete(x)),
        toggle: (x, force) => {
          const on = force === undefined ? !s.has(x) : Boolean(force);
          if (on) s.add(x); else s.delete(x);
          return on;
        },
        contains: (x) => s.has(x),
      };
    };
    const makeEl = (tag = "DIV", id = "") => {
      const attrs = new Map();
      const listenKey = id ? (id.startsWith("#") ? id : "#" + id) : tag;
      const el = {
        nodeType: 1,
        tagName: tag.toUpperCase(),
        id: id.startsWith("#") ? id.slice(1) : id,
        hidden: tag === "ASIDE" || id === "#login",
        open: false,
        disabled: false,
        value: "",
        checked: false,
        textContent: "",
        innerHTML: "",
        title: "",
        href: "",
        dataset: {},
        classList: makeClassList(),
        style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" },
        children: [],
        childElementCount: 0,
        scrollTop: 0, scrollHeight: 400, clientHeight: 400, offsetWidth: 260,
        selectedOptions: [],
        isConnected: true,
        addEventListener(ev, fn, opts) {
          const k = `${listenKey}:${ev}`;
          if (!elListeners.has(k)) elListeners.set(k, []);
          elListeners.get(k).push({ fn, capture: Boolean(opts && (opts === true || opts.capture)) });
        },
        removeEventListener() {},
        setAttribute(k, v) { attrs.set(k, String(v)); },
        getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
        removeAttribute(k) { attrs.delete(k); },
        append(...nodes) {
          for (const n of nodes) {
            if (n && typeof n === "object") {
              n.parentNode = el;
              n.parentElement = el;
              n.isConnected = true;
              el.children.push(n);
              if (n.id) els.set("#" + n.id, n);
            }
          }
        },
        appendChild(n) { el.append(n); return n; },
        after() {}, insertAdjacentHTML() {},
        remove() {
          el.isConnected = false;
          if (el.id && els.get("#" + el.id) === el) els.delete("#" + el.id);
          if (el.parentNode?.children) {
            const idx = el.parentNode.children.indexOf(el);
            if (idx >= 0) el.parentNode.children.splice(idx, 1);
          }
        },
        focus() { ctx.document.activeElement = el; },
        blur() { if (ctx.document.activeElement === el) ctx.document.activeElement = null; },
        select() {},
        click() { el.onclick?.({ target: el, preventDefault() {}, stopPropagation() {} }); },
        scrollTo() {}, scrollIntoView() {},
        setSelectionRange() {},
        getBoundingClientRect: () => ({ left: 0, top: 0, right: 100, bottom: 30, width: 100, height: 30 }),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        closest: () => null,
        showModal() { el.open = true; },
        close() { el.open = false; emitDoc("close", { target: el }); },
      };
      el.parentElement = el;
      el.parentNode = el;
      return el;
    };
    const getEl = (s) => {
      if (!els.has(s)) els.set(s, makeEl("DIV", s));
      return els.get(s);
    };
    const bodyEl = makeEl("BODY", "body");
    bodyEl.hidden = false;
    const htmlEl = makeEl("HTML", "html");
    htmlEl.hidden = false;
    els.set("#login", Object.assign(makeEl("SECTION", "#login"), { hidden: true }));
    els.set("#app", Object.assign(makeEl("DIV", "#app"), { hidden: false }));
    els.set("#super-composer", Object.assign(makeEl("FORM", "#super-composer"), { hidden: false, _files: [], _links: [], _sending: false }));
    els.set("#super-input", Object.assign(makeEl("TEXTAREA", "#super-input"), { hidden: false }));
    els.set("#x-composer", Object.assign(makeEl("FORM", "#x-composer"), { hidden: false, _files: [], _links: [], _sending: false }));
    els.set("#x-input", Object.assign(makeEl("TEXTAREA", "#x-input"), { hidden: false }));
    els.set("#composer", Object.assign(makeEl("FORM", "#composer"), { hidden: false, _files: [], _links: [], _sending: false }));
    els.set("#input", Object.assign(makeEl("TEXTAREA", "#input"), { hidden: false }));
    els.set("#router-pop", Object.assign(makeEl("DIV", "#router-pop"), { hidden: true }));
    const rqForm = makeEl("FORM", "#router-quick-form");
    rqForm.hidden = false;
    for (const k of ["router_machine", "router_kind", "router_model", "router_effort"]) {
      const sel = makeEl("SELECT", `#rq-${k}`);
      sel.value = "";
      sel.dataset = {};
      sel.selectedOptions = [];
      rqForm[k] = sel;
    }
    els.set("#router-quick-form", rqForm);
    els.set("#timer-edit-dlg", Object.assign(makeEl("DIALOG", "#timer-edit-dlg"), { open: false }));
    els.set("#launch", Object.assign(makeEl("DIALOG", "#launch"), { open: false }));
    els.set("#settings-form", Object.assign(makeEl("FORM", "#settings-form"), { hidden: false }));

    const emitDoc = (ev, payload = {}) => {
      for (const h of (docListeners.get(ev) || [])) h.fn(payload);
    };
    const emitWin = (ev, payload = {}) => {
      for (const h of (winListeners.get(ev) || [])) h.fn(payload);
    };
    const flushMicrotasks = async (n = 12) => {
      for (let i = 0; i < n; i++) await Promise.resolve();
    };
    const advance = async (ms) => {
      const target = now + Math.max(0, ms);
      let guard = 0;
      while (guard++ < 200) {
        let earliest = null;
        for (const t of timers.values()) {
          if (t.due <= target && (!earliest || t.due < earliest.due)) earliest = t;
        }
        if (!earliest) break;
        now = earliest.due;
        if (earliest.every > 0) earliest.due += earliest.every;
        else timers.delete(earliest.id);
        earliest.fn();
        await flushMicrotasks(6);
      }
      now = target;
      await flushMicrotasks(6);
    };
    const sessionStorageMock = {
      getItem(k) {
        if (throwOnGet) throw new Error("storage read denied");
        return storageMap.has(k) ? storageMap.get(k) : null;
      },
      setItem(k, v) {
        if (throwOnSet) throw new Error("storage write denied");
        storageMap.set(k, String(v));
      },
      removeItem(k) { storageMap.delete(k); },
    };
    const jsonRes = (data, build = serverBuild) => ({
      ok: true, status: 200, statusText: "OK",
      headers: { get: (k) => String(k || "").toLowerCase() === "x-collie-web" ? build : "" },
      async json() { return data; },
    });
    const loc = {
      href: "https://127.0.0.1/#/collie", origin: "https://127.0.0.1",
      pathname: "/", search: "", hash: "#/collie", hostname: "127.0.0.1", protocol: "https:",
      replace(h) { this.hash = h; },
      reload() { reloadCount++; },
    };
    const ctx = {
      console,
      setTimeout: (fn, ms = 0) => {
        const id = nextTimerId++;
        timers.set(id, { id, due: now + Math.max(0, Number(ms) || 0), every: 0, fn });
        return id;
      },
      clearTimeout: (id) => { timers.delete(id); },
      setInterval: (fn, ms = 0) => {
        const id = nextTimerId++;
        const step = Math.max(1, Number(ms) || 1);
        timers.set(id, { id, due: now + step, every: step, fn });
        return id;
      },
      clearInterval: (id) => { timers.delete(id); },
      requestAnimationFrame: (fn) => { fn(); return 1; },
      cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController,
      crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1280, innerHeight: 800, isSecureContext: true,
      navigator: { platform: "Win32", userAgent: "Chrome", clipboard: { writeText: async () => {} } },
      localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
      sessionStorage: sessionStorageMock,
      location: loc,
      history: { state: { collieIdx: 0 }, replaceState(_, __, h) { if (h) loc.hash = h; } },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener() {} close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
      dispatchEvent() {},
      addEventListener(ev, fn, opts) {
        if (!winListeners.has(ev)) winListeners.set(ev, []);
        winListeners.get(ev).push({ fn, capture: Boolean(opts && (opts === true || opts.capture)) });
      },
      removeEventListener() {},
      document: {
        hidden: false, title: "Collie", body: bodyEl, documentElement: htmlEl, activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => els.get("#" + id) || null,
        querySelector: (s) => els.get(s) || getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn, opts) {
          if (!docListeners.has(ev)) docListeners.set(ev, []);
          docListeners.get(ev).push({ fn, capture: Boolean(opts && (opts === true || opts.capture)) });
        },
        removeEventListener() {},
        dispatchEvent() {},
      },
      fetch: async (url, init = {}) => {
        if (fetchOverride) {
          const custom = await fetchOverride(String(url), init, jsonRes);
          if (custom) return custom;
        }
        const s = String(url);
        if (s.includes("/api/super/settings")) return jsonRes({ settings: { router_kind: "codex", worker_kind: "codex", roles: [] }, policies: [] });
        if (s.includes("/api/models?")) return jsonRes({ default: "gpt-5.4", default_effort: "medium", models: [{ id: "gpt-5.4", label: "GPT-5.4", efforts: ["medium"] }] });
        if (s.includes("/api/super/memory")) return jsonRes({ files: [], skills: [], dreams: [], up_front: 0, budget: 13312 });
        if (s.includes("/api/super")) return jsonRes({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
        if (s.includes("/api/external")) return jsonRes({ sessions: [] });
        if (s.includes("/api/history")) return jsonRes({ sessions: [] });
        if (s.includes("/api/quotas")) return jsonRes({ machines: [] });
        return jsonRes({ ok: true, machines: [], agents: [], shells: [], projects: [], hubs: [], session_meta: {} });
      },
    };
    ctx.window = ctx;
    ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    const fields = [
      "api", "noteBuild", "recheckPendingBuild", "beginPendingUpload", "endPendingUpload",
      "toggleRouterPop", "route", "syncSettingsDirty", "settingsFormSnapshot",
      "inlineDecisionDrafts",
    ].join(", ");
    const src = withFixture(appJS, `${fields}, setMemEditingForTest: (v) => { memEditing = v; }, setViewForTest: (v, tab) => { view = v; if (tab) settingsTab = tab; }`);
    vm.runInContext(src, ctx, { filename: "web/app.js" });
    await flushMicrotasks(20);
    return {
      ctx, f: ctx.fixture, els, storageMap, emitDoc, emitWin, advance, flushMicrotasks,
      setServerBuild: (v) => { serverBuild = v; },
      triggerBuild: (v) => { serverBuild = v; ctx.fixture.noteBuild(v); },
      getReloadCount: () => reloadCount,
      getUpdateBar: () => els.get("#update-bar") || null,
      getStoredBuild: () => storageMap.get("collie.autoReloadBuild") ?? null,
    };
  }

  // 1) Idle auto-reload (empty focused #super-input still counts as idle).
  {
    const h = await createHarness();
    h.els.get("#super-input").focus();
    h.f.noteBuild("b1");
    assert.equal(h.getReloadCount(), 0);
    assert.equal(h.getUpdateBar(), null);

    h.triggerBuild("b2");
    await h.advance(299);
    assert.equal(h.getReloadCount(), 0, "Must debounce ~300ms before auto-reload");
    await h.advance(1);
    assert.equal(h.getReloadCount(), 1, "Idle page must auto-reload after 300ms");
    assert.equal(h.getStoredBuild(), "b2");
  }

  // 2) Draft deferral, mid-countdown cancel, #x-input draft, inline draft, _sending.
  {
    const h = await createHarness();
    h.f.noteBuild("b1");
    const supInp = h.els.get("#super-input");
    supInp.value = "草稿不该丢失";
    h.triggerBuild("b2");
    await h.advance(1000);
    assert.equal(h.getReloadCount(), 0, "Draft in #super-input must defer auto-reload");
    assert.equal(supInp.value, "草稿不该丢失", "Draft text must be preserved");
    assert.equal(h.getStoredBuild(), null, "Must not record autoReloadBuild before reloading");
    const bar = h.getUpdateBar();
    assert(bar, "Expected deferred #update-bar while draft exists");
    assert.equal(bar.dataset.mode, "deferred");
    assert(bar.innerHTML.includes("空闲后自动刷新") && bar.innerHTML.includes("立即刷新"));

    // Clear draft -> auto-reloads after debounce.
    supInp.value = "";
    h.emitDoc("input", { target: supInp });
    await h.advance(299);
    assert.equal(h.getReloadCount(), 0);
    await h.advance(1);
    assert.equal(h.getReloadCount(), 1, "Clearing draft must resume auto-reload");
    assert.equal(h.getStoredBuild(), "b2");
  }
  {
    // Cancel during 300ms countdown when user starts typing.
    const h = await createHarness();
    h.f.noteBuild("b1");
    h.triggerBuild("b2");
    await h.advance(150);
    assert.equal(h.getReloadCount(), 0);
    const supInp = h.els.get("#super-input");
    supInp.value = "刚打的字";
    h.emitDoc("input", { target: supInp });
    await h.advance(1000);
    assert.equal(h.getReloadCount(), 0, "Typing during debounce must cancel reload");
    assert.equal(h.getUpdateBar()?.dataset.mode, "deferred");
  }
  {
    // #super-composer._sending, #x-input draft, inlineDecisionDrafts.
    const h = await createHarness();
    h.f.noteBuild("b1");
    h.els.get("#super-composer")._sending = true;
    h.triggerBuild("b2");
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "_sending must block reload");
    h.els.get("#super-composer")._sending = false;
    h.els.get("#x-input").value = "侧栏草稿";
    h.f.recheckPendingBuild();
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "#x-input draft must block reload");
    h.els.get("#x-input").value = "";
    h.f.inlineDecisionDrafts.set("e1", "补充一句");
    h.f.recheckPendingBuild();
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "inlineDecisionDrafts must block reload");
    h.f.inlineDecisionDrafts.delete("e1");
    h.f.recheckPendingBuild();
    await h.advance(300);
    assert.equal(h.getReloadCount(), 1, "Clearing all drafts/sending must reload");
  }

  // 3) Uploading and pending attachments / links defer reload.
  {
    const h = await createHarness();
    h.f.noteBuild("b1");
    h.f.beginPendingUpload();
    h.triggerBuild("b2");
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "In-flight upload must block reload");
    h.els.get("#super-composer")._files = [{ name: "a.png", path: "/tmp/a.png" }];
    h.f.endPendingUpload();
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "Uploaded attachment pending send must still block reload");
    h.els.get("#super-composer")._files = [];
    h.els.get("#super-composer")._links = [{ url: "https://example.com" }];
    h.f.recheckPendingBuild();
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "Pending link chip must block reload");
    h.els.get("#super-composer")._links = [];
    h.f.recheckPendingBuild();
    await h.advance(300);
    assert.equal(h.getReloadCount(), 1, "Removing attachments/links must trigger reload");
  }

  // 4) Editing modes, modals, #router-pop, dirty settings, and in-flight mutation + manual click.
  {
    const h = await createHarness();
    h.f.noteBuild("b1");
    h.f.setViewForTest("memory");
    h.f.setMemEditingForTest(true);
    h.triggerBuild("b2");
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "memEditing must block reload");
    h.f.setMemEditingForTest(false);

    h.els.get("#timer-edit-dlg").open = true;
    h.f.recheckPendingBuild();
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "#timer-edit-dlg open must block reload");
    h.els.get("#timer-edit-dlg").close();

    h.els.get("#launch").open = true;
    h.f.recheckPendingBuild();
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "#launch open must block reload");
    h.els.get("#launch").close();

    await h.f.toggleRouterPop(true);
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "#router-pop open must block reload");
    await h.f.toggleRouterPop(false);

    h.f.setViewForTest("settings", "collie");
    const sf = h.els.get("#settings-form");
    sf.worker_cwd = { value: "~" };
    sf._cleanSnap = h.f.settingsFormSnapshot(sf);
    sf.worker_cwd.value = "~/changed";
    h.f.syncSettingsDirty(sf);
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "Dirty #settings-form must block reload");
    sf.worker_cwd.value = "~";
    h.f.syncSettingsDirty(sf);
    await h.advance(300);
    assert.equal(h.getReloadCount(), 1, "Reverting settings dirty state must reload");
  }
  {
    // In-flight user mutation POST /api/super/say blocks until resolved.
    let resolveSay;
    const sayDone = new Promise((r) => { resolveSay = r; });
    const h = await createHarness({
      fetchOverride: async (url, _init, jsonRes) => {
        if (url.includes("/api/super/say")) return sayDone.then(() => jsonRes({ entry: "e99" }, "b2"));
        return null;
      },
    });
    h.f.noteBuild("b1");
    const p = h.f.api("/api/super/say", { body: { text: "hi", client_id: "c1" } });
    h.triggerBuild("b2");
    await h.advance(500);
    assert.equal(h.getReloadCount(), 0, "In-flight mutation must block reload");
    const bar = h.getUpdateBar();
    assert.equal(bar?.dataset.mode, "deferred");
    resolveSay();
    await p;
    await h.advance(300);
    assert.equal(h.getReloadCount(), 1, "Completing mutation must allow reload");
  }
  {
    // Manual click on deferred bar reloads immediately without waiting 300ms.
    const h = await createHarness();
    h.f.noteBuild("b1");
    h.els.get("#super-input").value = "draft";
    h.triggerBuild("b2");
    const bar = h.getUpdateBar();
    assert(bar);
    bar.click();
    assert.equal(h.getReloadCount(), 1, "Manual click on deferred #update-bar must reload immediately");
    assert.equal(h.getStoredBuild(), "b2");
  }

  // 5) sessionStorage loop guard: same build falls back to manual; newer build recovers; storage error falls back.
  {
    const h = await createHarness({ initialStorage: { "collie.autoReloadBuild": "b2" } });
    h.f.noteBuild("b1");
    h.triggerBuild("b2");
    await h.advance(10000);
    assert.equal(h.getReloadCount(), 0, "Same build already reloaded once must NOT auto-reload again");
    const bar = h.getUpdateBar();
    assert(bar && bar.dataset.mode === "manual", "Loop-guarded update must show manual #update-bar");
    assert(bar.innerHTML.includes("请手动刷新") && bar.innerHTML.includes("立即刷新"));

    // Receiving a newer build b3 resumes auto-reload and updates sessionStorage.
    h.triggerBuild("b3");
    await h.advance(300);
    assert.equal(h.getReloadCount(), 1, "Newer build b3 must resume auto-reload");
    assert.equal(h.getStoredBuild(), "b3");
  }
  {
    const h = await createHarness({ throwOnGet: true });
    h.f.noteBuild("b1");
    h.triggerBuild("b2");
    await h.advance(5000);
    assert.equal(h.getReloadCount(), 0, "Unreadable sessionStorage must block auto-reload");
    assert.equal(h.getUpdateBar()?.dataset.mode, "manual");
  }
  {
    const h = await createHarness({ throwOnSet: true });
    h.f.noteBuild("b1");
    h.triggerBuild("b2");
    await h.advance(5000);
    assert.equal(h.getReloadCount(), 0, "Unwritable sessionStorage must block auto-reload");
    assert.equal(h.getUpdateBar()?.dataset.mode, "manual");
  }

  // 6) Alpine Slate CSS assertions for #update-bar.
  const css04 = fs.readFileSync("web/css/04-brain-trajectory-quota.css", "utf8");
  const ruleMatch = css04.match(/#update-bar\s*\{([^}]+)\}/);
  assert(ruleMatch, "Missing #update-bar CSS rule in 04-brain-trajectory-quota.css");
  const rule = ruleMatch[1];
  assert(!/background:\s*var\(--signal\)/.test(rule), "#update-bar must not use high-saturation var(--signal) background");
  assert(!/border-radius:\s*999px/.test(rule), "#update-bar must not use 999px pill radius");
  assert(/border:\s*1px\s+solid\b/.test(rule), "#update-bar must use a 1px solid subtle border");
  assert(/var\(--surface\)/.test(rule), "#update-bar must use Alpine Slate surface background token");
  assert(/border-radius:\s*12px/.test(rule), "#update-bar must use restrained 12px border radius");
  assert(css04.includes("#update-bar .ub-dot") && css04.includes('#update-bar[data-mode="manual"] .ub-dot') && css04.includes("#update-bar .ub-act"),
    "Missing #update-bar inner dot/action styles");
  assert(/@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?#update-bar\s*\{/.test(css04),
    "Missing mobile @media (max-width: 760px) adaptation for #update-bar");
}

async function runNotebookSWRAndContextMenuTests() {
  const indexHtml = fs.readFileSync("web/index.html", "utf8");
  assert(indexHtml.includes('id="nb-ctx-menu"'), "web/index.html must include #nb-ctx-menu");
  const css02 = fs.readFileSync("web/css/02-panels-overlays.css", "utf8");
  assert(css02.includes(".nb-ctx-menu") && css02.includes(".nb-ctx-item") && css02.includes(".nb-deliv-row.is-ctx-open"),
    "web/css/02-panels-overlays.css must define Alpine Slate notebook context menu styles");

  const createHarness = async ({ initHash = "#/collie", initialCache = null, holdFirstNotebook = false, localOpenHandler = null, host = "http://127.0.0.1:17788" } = {}) => {
    const ls = new Map();
    if (initialCache) ls.set("collie.notebook.cache.v1", JSON.stringify(initialCache));
    const elListeners = new Map();
    const docListeners = new Map();
    const winListeners = new Map();
    const els = new Map();
    const notebookFetches = [];
    const localOpenCalls = [];
    const copied = [];
    const toasts = [];
    const dlLinks = [];
    let onSuper = null;
    let releaseFirstNotebook = null;
    let nbPayload = {
      date: "2026-12-30",
      active: { tasks: [{ path: "memory/tasks/t1.md", title: "进行中任务", done: 1, total: 2, steps: [] }], workers: [], pending: [] },
      today_deliverables: [
        { path: "C:\\Users\\26422\\docs\\spec.md", name: "spec.md", machine: "wlc", source: "chat", updated_at: Date.parse("2026-12-30T05:00:00Z") },
        { path: "C:\\Users\\26422\\Downloads\\collie-android.apk", name: "collie-android.apk", machine: "wlc", source: "chat", updated_at: Date.parse("2026-12-30T05:10:00Z") },
        { path: "/home/ubuntu/out/plan.md", name: "plan.md", machine: "", source: "artifact", updated_at: Date.parse("2026-12-30T05:20:00Z") },
      ],
      older_deliverables: [],
      older_total: 0,
    };

    const makeEl = (id = "") => {
      const classes = new Set();
      const attrs = new Map();
      const el = {
        id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} }, className: "",
        classList: {
          add(...xs) { xs.forEach((x) => classes.add(x)); el.className = [...classes].join(" "); },
          remove(...xs) { xs.forEach((x) => classes.delete(x)); el.className = [...classes].join(" "); },
          toggle(x, f) { const on = f === undefined ? !classes.has(x) : Boolean(f); if (on) classes.add(x); else classes.delete(x); el.className = [...classes].join(" "); return on; },
          contains(x) { return classes.has(x); },
        },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 800, clientHeight: 600,
        offsetWidth: id === "#nb-ctx-menu" ? 184 : 340,
        offsetHeight: id === "#nb-ctx-menu" ? 148 : 300,
        selectedOptions: [],
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          if (!elListeners.has(k)) elListeners.set(k, []);
          elListeners.get(k).push(fn);
        },
        removeEventListener() {},
        append(...nodes) {
          for (const n of nodes) {
            if (id === "#toasts" && n?.textContent) toasts.push(n.textContent);
            this.children.push(n);
          }
        },
        after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(k, String(v)); },
        getAttribute(k) { return attrs.get(k) ?? null; },
        removeAttribute(k) { attrs.delete(k); },
        focus() {}, select() {},
        click() { if (this.href) dlLinks.push(this.href); },
        scrollTo() {}, scrollIntoView() {},
        getBoundingClientRect: () => ({ left: 20, top: 80, right: 104, bottom: 112, width: 84, height: 32 }),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        closest: () => null,
        contains: () => false,
        showModal() { this.open = true; },
        close() { this.open = false; },
      };
      el.parentElement = el;
      el.parentNode = el;
      return el;
    };
    const getEl = (s) => {
      if (!els.has(s)) els.set(s, makeEl(s));
      return els.get(s);
    };

    const parsedHost = new URL(host);
    const ctx = {
      console,
      setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
      clearTimeout() {},
      setInterval: () => 1,
      clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; },
      cancelAnimationFrame() {},
      URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Win32", clipboard: { writeText: async (t) => { copied.push(String(t)); } } },
      localStorage: {
        getItem: (k) => (ls.has(k) ? ls.get(k) : null),
        setItem: (k, v) => { ls.set(k, String(v)); },
        removeItem: (k) => { ls.delete(k); },
      },
      sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
      location: {
        href: `${host}/${initHash}`, origin: parsedHost.origin, pathname: "/", search: "", hash: initHash,
        hostname: parsedHost.hostname, protocol: parsedHost.protocol,
        replace(h) { this.hash = h; }, reload() {},
      },
      history: { state: null, replaceState(s, _t, h) { this.state = s; if (h) ctx.location.hash = h; } },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      Element: class {},
      EventSource: class {
        static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
        constructor() { this.readyState = 1; }
        addEventListener(name, fn) { if (name === "super") onSuper = fn; }
        close() { this.readyState = 2; }
      },
      Event: class { constructor(t) { this.type = t; } },
      CustomEvent: class { constructor(t, init) { this.type = t; this.detail = init?.detail; } },
      dispatchEvent() {},
      addEventListener(ev, fn) {
        if (!winListeners.has(ev)) winListeners.set(ev, []);
        winListeners.get(ev).push(fn);
      },
      document: {
        hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn) {
          if (!docListeners.has(ev)) docListeners.set(ev, []);
          docListeners.get(ev).push(fn);
        },
        dispatchEvent(ev) {
          for (const fn of (docListeners.get(ev.type) || [])) fn(ev);
        },
      },
      fetch: async (u, init = {}) => {
        const url = String(u);
        if (url === "/_local/info") {
          return { ok: true, status: 200, type: "basic", headers: { get: () => "" }, json: async () => ({ machine_id: "wlc", machine_name: "WinPC", os: "windows/amd64", can_open: true, can_reveal: true }) };
        }
        if (url === "/_local/open") {
          const headers = init?.headers || {};
          const body = init?.body ? JSON.parse(init.body) : null;
          localOpenCalls.push({ headers, body });
          if (localOpenHandler) return localOpenHandler(body, headers);
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
        }
        if (url.includes("/api/session")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
        }
        if (url.includes("/api/super/notebook")) {
          notebookFetches.push(url);
          if (holdFirstNotebook && notebookFetches.length === 1) {
            return new Promise((resolve) => {
              releaseFirstNotebook = () => resolve({ ok: true, status: 200, headers: { get: () => "" }, json: async () => nbPayload });
            });
          }
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => nbPayload };
        }
        if (url.includes("/api/super/eval")) {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ window: "24h", sections: [], anomalies: [] }) };
        }
        if (url.includes("/api/super")) {
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              router: { alive: true, status: "idle", kind: "codex" },
              entries: [{ id: "e1", role: "collie", text: "初始回复", at: "2026-12-30T04:00:00Z" }],
              workers: [{ name: "w1", status: "working", ended: false, stopped: false }],
              pending: [],
            }),
          };
        }
        if (url.includes("/api/state")) {
          return {
            ok: true, status: 200, headers: { get: () => "" },
            json: async () => ({
              ok: true,
              machines: [
                { id: "", name: "Hub", os: "linux/amd64", home: "/home/ubuntu", local: true, online: true },
                { id: "wlc", name: "WinPC", os: "windows/amd64", home: "C:\\Users\\26422", local: false, online: true },
              ],
              agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {},
            }),
          };
        }
        return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, sessions: [], hubs: [], models: [], efforts: [] }) };
      },
    };
    ctx.window = ctx; ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    vm.runInContext(withFixture(appJS, "openLocalFile, probeLocalHost, toggleNotebookPop, loadNotebook"), ctx, { filename: "web/app.js" });
    await new Promise((r) => setTimeout(r, 40));

    return {
      ctx, ls, getEl, elListeners, docListeners, winListeners,
      notebookFetches, localOpenCalls, copied, toasts, dlLinks,
      setNotebookPayload: (p) => { nbPayload = p; },
      releaseFirstNotebook: () => releaseFirstNotebook?.(),
      emitSuper: (data) => onSuper?.({ data: JSON.stringify(data) }),
    };
  };

  // 1. SWR 0ms instant open from localStorage + smooth background refresh
  const seeded = {
    v: 1,
    saved_at: Date.now(),
    date: "2026-12-30",
    active: { tasks: [{ path: "memory/tasks/cached.md", title: "缓存任务", done: 1, total: 2, steps: [] }], workers: [], pending: [] },
    today_deliverables: [{ path: "C:\\Users\\26422\\docs\\cached-plan.md", name: "cached-plan.md", machine: "wlc", source: "chat", updated_at: Date.now() }],
    older_deliverables: [],
    older_total: 0,
  };
  const swr = await createHarness({ initialCache: seeded, holdFirstNotebook: true });
  swr.setNotebookPayload({
    date: "2026-12-30",
    active: { tasks: [], workers: [], pending: [] },
    today_deliverables: [
      { path: "C:\\Users\\26422\\Downloads\\fresh-build.apk", name: "fresh-build.apk", machine: "wlc", source: "chat", updated_at: Date.now() },
      { path: "C:\\Users\\26422\\docs\\spec.md", name: "spec.md", machine: "wlc", source: "chat", updated_at: Date.now() },
      { path: "/home/ubuntu/out/plan.md", name: "plan.md", machine: "", source: "artifact", updated_at: Date.now() },
    ],
    older_deliverables: [],
    older_total: 0,
  });
  swr.ctx.fixture.toggleNotebookPop(true);
  const immediateHtml = swr.getEl("#notebook-pop").innerHTML;
  assert(immediateHtml.includes("cached-plan.md"), "Opening #notebook-btn with SWR cache must render cached deliverable immediately at 0ms");
  assert(!immediateHtml.includes('data-read-state="loading"'), "SWR instant open must NOT show blocking loading spinner");
  assert(immediateHtml.includes("nb-sync-dot"), "SWR open must show subtle inline sync dot while refreshing in background");
  swr.releaseFirstNotebook();
  await new Promise((r) => setTimeout(r, 30));
  const freshHtml = swr.getEl("#notebook-pop").innerHTML;
  assert(freshHtml.includes("fresh-build.apk") && !freshHtml.includes("cached-plan.md"), "Background refresh must smoothly update DOM diff");
  const savedCache = JSON.parse(swr.ls.get("collie.notebook.cache.v1") || "null");
  assert(savedCache && savedCache.today_deliverables.some((d) => d.name === "fresh-build.apk"), "Updated default notebook response must persist into localStorage SWR cache");

  // 2. Idle prewarm on non-#/collie boot + silent refresh on SSE formal reply & worker status change
  const pre = await createHarness({ initHash: "#/eval" });
  await new Promise((r) => setTimeout(r, 40));
  assert(pre.notebookFetches.includes("/api/super/notebook"), "Booting on non-#/collie route must still idle-prewarm /api/super/notebook");
  assert(pre.ls.has("collie.notebook.cache.v1"), "Idle prewarm must write collie.notebook.cache.v1");
  const beforeReply = pre.notebookFetches.length;
  pre.emitSuper({
    router: { alive: true, status: "idle", kind: "codex" },
    entries: [
      { id: "e1", role: "collie", text: "初始回复", at: "2026-12-30T04:00:00Z" },
      { id: "e2", role: "collie", text: "新的正式回复", at: "2026-12-30T05:00:00Z" },
    ],
    workers: [{ name: "w1", status: "working", ended: false, stopped: false }],
    pending: [],
  });
  await new Promise((r) => setTimeout(r, 30));
  assert(pre.notebookFetches.length > beforeReply, "New formal Collie reply via SSE must trigger silent notebook refresh");
  const beforeWorker = pre.notebookFetches.length;
  pre.emitSuper({
    router: { alive: true, status: "idle", kind: "codex" },
    entries: [
      { id: "e1", role: "collie", text: "初始回复", at: "2026-12-30T04:00:00Z" },
      { id: "e2", role: "collie", text: "新的正式回复", at: "2026-12-30T05:00:00Z" },
    ],
    workers: [{ name: "w1", status: "done", ended: false, stopped: false }],
    pending: [],
  });
  await new Promise((r) => setTimeout(r, 30));
  assert(pre.notebookFetches.length > beforeWorker, "Worker status change via SSE must trigger silent notebook refresh");

  // 3. Alpine Slate right-click context menu (local previewable, local apk, remote, clamping, close rules)
  await swr.ctx.fixture.probeLocalHost(true);
  const fireContextMenu = async (row, clientX, clientY) => {
    for (const fn of (swr.elListeners.get("#notebook-pop:contextmenu") || [])) {
      await fn({
        clientX, clientY,
        preventDefault() {}, stopPropagation() {},
        target: { closest: (s) => s === ".nb-deliv-row[data-nb-file-path]" ? row : null },
      });
    }
  };
  const fireCtxClick = async (act) => {
    for (const fn of (swr.elListeners.get("#nb-ctx-menu:click") || [])) {
      await fn({
        preventDefault() {}, stopPropagation() {},
        target: { closest: (s) => s === "[data-nb-ctx]" ? { dataset: { nbCtx: act } } : null },
      });
    }
    await new Promise((r) => setTimeout(r, 20));
  };
  const menuEl = swr.getEl("#nb-ctx-menu");
  const localRowClasses = new Set();
  const localRow = {
    dataset: { nbFilePath: "C:\\Users\\26422\\docs\\spec.md", nbFileMachine: "wlc", nbFileName: "spec.md" },
    classList: { add: (c) => localRowClasses.add(c), remove: (c) => localRowClasses.delete(c) },
  };
  await fireContextMenu(localRow, 1420, 880);
  assert.equal(menuEl.hidden, false, "Right-clicking notebook file row must open #nb-ctx-menu");
  assert(localRowClasses.has("is-ctx-open"), "Active row must receive .is-ctx-open highlight");
  assert(parseFloat(menuEl.style.left) <= 1440 - 184 - 8 && parseFloat(menuEl.style.top) <= 900 - 148 - 8,
    `Context menu must clamp inside viewport, got left=${menuEl.style.left}, top=${menuEl.style.top}`);
  const firstRevealIdx = menuEl.innerHTML.indexOf('data-nb-ctx="reveal"');
  assert(firstRevealIdx >= 0 && menuEl.innerHTML.includes("打开所在文件夹"), "Local file context menu must include 打开所在文件夹");
  assert(firstRevealIdx < menuEl.innerHTML.indexOf('data-nb-ctx="preview"'), "打开所在文件夹 must be the first item for local files");
  assert(menuEl.innerHTML.includes("打开 / 预览") && menuEl.innerHTML.includes("下载") && menuEl.innerHTML.includes("复制路径"),
    "Local previewable file context menu must include preview, download, and copy-path");

  swr.localOpenCalls.length = 0;
  await fireCtxClick("reveal");
  assert.equal(menuEl.hidden, true, "Clicking context menu item must close menu");
  assert.equal(localRowClasses.has("is-ctx-open"), false, "Closing context menu must remove .is-ctx-open");
  assert.equal(swr.localOpenCalls.length, 1, "Clicking 打开所在文件夹 must POST /_local/open");
  assert.equal(swr.localOpenCalls[0].headers["X-Collie-Local"], "1");
  assert.deepEqual(swr.localOpenCalls[0].body, {
    path: "C:\\Users\\26422\\docs\\spec.md",
    action: "reveal",
    reveal: true,
  });

  // Local non-previewable APK
  const apkRow = { dataset: { nbFilePath: "C:\\Users\\26422\\Downloads\\collie-android.apk", nbFileMachine: "wlc", nbFileName: "collie-android.apk" }, classList: { add() {}, remove() {} } };
  await fireContextMenu(apkRow, 200, 200);
  assert(menuEl.innerHTML.includes('data-nb-ctx="reveal"') && !menuEl.innerHTML.includes('data-nb-ctx="preview"') && menuEl.innerHTML.includes('data-nb-ctx="download"') && menuEl.innerHTML.includes('data-nb-ctx="copy-path"'),
    "Local APK context menu must hide preview while showing reveal, download, and copy-path");

  // Remote/Hub non-local file
  const remoteRow = { dataset: { nbFilePath: "/home/ubuntu/out/plan.md", nbFileMachine: "", nbFileName: "plan.md" }, classList: { add() {}, remove() {} } };
  await fireContextMenu(remoteRow, 200, 200);
  assert(!menuEl.innerHTML.includes('data-nb-ctx="reveal"') && !menuEl.innerHTML.includes("打开所在文件夹"),
    "Non-local file context menu must NOT show 打开所在文件夹");
  assert(menuEl.innerHTML.includes('data-nb-ctx="preview"') && menuEl.innerHTML.includes('data-nb-ctx="download"') && menuEl.innerHTML.includes('data-nb-ctx="copy-path"'),
    "Non-local previewable file context menu must show preview, download, and copy-path");

  // Copy path action
  swr.copied.length = 0;
  swr.toasts.length = 0;
  await fireCtxClick("copy-path");
  assert.deepEqual(swr.copied, ["/home/ubuntu/out/plan.md"], "复制路径 must copy exact file path");
  assert(swr.toasts.some((t) => t.includes("已复制路径")), "复制路径 must show confirmation toast");

  // Close behaviors: Esc closes menu first (keeps #notebook-pop open), second Esc closes #notebook-pop
  await fireContextMenu(localRow, 200, 200);
  assert.equal(menuEl.hidden, false);
  for (const fn of (swr.docListeners.get("keydown") || [])) fn({ key: "Escape", preventDefault() {} });
  assert.equal(menuEl.hidden, true, "First Escape must close #nb-ctx-menu");
  assert.equal(swr.getEl("#notebook-pop").hidden, false, "First Escape must keep #notebook-pop open");

  // Outside click closes menu
  await fireContextMenu(localRow, 200, 200);
  for (const fn of (swr.docListeners.get("click") || [])) fn({ target: { closest: () => null }, composedPath: () => [] });
  assert.equal(menuEl.hidden, true, "Outside click must close #nb-ctx-menu");

  // Scroll closes menu
  swr.ctx.fixture.toggleNotebookPop(true);
  await fireContextMenu(localRow, 200, 200);
  assert.equal(menuEl.hidden, false);
  for (const fn of (swr.docListeners.get("scroll") || [])) fn({});
  assert.equal(menuEl.hidden, true, "Scroll must close #nb-ctx-menu");

  // Second Escape closes #notebook-pop
  for (const fn of (swr.docListeners.get("keydown") || [])) fn({ key: "Escape", preventDefault() {} });
  assert.equal(swr.getEl("#notebook-pop").hidden, true, "Second Escape must close #notebook-pop");

  // 4. Old un-upgraded node downgrade error toast
  for (const [label, handler] of [
    ["400 unsupported", () => ({ ok: false, status: 400, headers: { get: () => "" }, json: async () => ({ error: "不支持的操作" }) })],
    ["404 non-JSON", () => ({ ok: false, status: 404, headers: { get: () => "" }, json: async () => { throw new Error("not json"); } })],
  ]) {
    const oldNode = await createHarness({ localOpenHandler: handler });
    oldNode.toasts.length = 0;
    const ok = await oldNode.ctx.fixture.openLocalFile("C:\\Users\\26422\\Downloads\\collie-android.apk", "reveal");
    assert.equal(ok, false, `openLocalFile reveal must return false on ${label}`);
    assert(oldNode.toasts.some((t) => t.includes("当前本机节点版本较旧") && t.includes("打开所在文件夹")),
      `Expected upgrade downgrade toast on ${label}, got: ${JSON.stringify(oldNode.toasts)}`);
  }
}

function runAgentIconsPlan1Tests() {
  const codexSvg = '<svg viewBox="0 0 24 24"><path d="M15.00 10.27L15.00 16.73A4.49 4.49 0 0 1 6.45 18.67M15.00 13.73L9.41 16.96A4.49 4.49 0 0 1 3.45 10.53M12.00 15.46L6.41 12.23A4.49 4.49 0 0 1 9.00 3.86M9.00 13.73L9.00 7.27A4.49 4.49 0 0 1 17.55 5.33M9.00 10.27L14.59 7.04A4.49 4.49 0 0 1 20.55 13.47M12.00 8.54L17.59 11.77A4.49 4.49 0 0 1 15.00 20.14"/></svg>';
  const agySvg = '<svg viewBox="0 0 24 24"><path d="M4.8 19.2C7.4 13.4 9.5 4.6 12 4.6s4.6 8.8 7.2 14.6"/><path d="M7.5 15.6c2.5-1.6 6.5-1.6 9 0"/><circle cx="12" cy="18.7" r="1.2" fill="currentColor" stroke="none"/></svg>';
  const legacyCodex = "M12 2.9 19.88 7.45";
  const legacyAgy = "M12 3.4C15.1 3.4";

  const js00 = fs.readFileSync("web/js/00-core-api-auth.js", "utf8");
  assert(js00.includes(`codex: '${codexSvg}'`), "00-core-api-auth.js must define plan1 codex SVG");
  assert(js00.includes(`agy: '${agySvg}'`), "00-core-api-auth.js must define plan1 agy SVG");
  assert(js00.includes(`antigravity: '${agySvg}'`), "00-core-api-auth.js must define plan1 antigravity SVG");
  assert(!js00.includes(legacyCodex) && !js00.includes(legacyAgy), "00-core-api-auth.js must not contain legacy codex/agy paths");

  const indexHtml = fs.readFileSync("web/index.html", "utf8");
  assert.match(indexHtml, new RegExp(`class="kind-card"><input type="radio" name="kind" value="codex" checked>\\s*${codexSvg.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`),
    "web/index.html codex kind-card must use plan1 SVG");
  assert.match(indexHtml, new RegExp(`class="kind-card"><input type="radio" name="kind" value="antigravity">\\s*${agySvg.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`),
    "web/index.html antigravity kind-card must use plan1 SVG");
  assert(!indexHtml.includes(legacyCodex) && !indexHtml.includes(legacyAgy), "web/index.html must not contain legacy codex/agy paths");

  const quotaJs = fs.readFileSync("web/quota.js", "utf8");
  assert(quotaJs.includes("GLYPHS[a.kind]"), "web/quota.js must render agent icons via GLYPHS[a.kind]");
  assert(!quotaJs.includes(legacyCodex) && !quotaJs.includes(legacyAgy), "web/quota.js must not contain legacy codex/agy paths");

  const css00 = fs.readFileSync("web/css/00-tokens-layout.css", "utf8");
  assert(css00.includes('svg circle[fill="currentColor"][stroke="none"] { fill: currentColor; stroke: none; }'),
    "00-tokens-layout.css must include solid-dot defensive rule for circle[fill=\"currentColor\"][stroke=\"none\"]");
}

async function runAutoUpdateSettingsTests() {
  const versionCalls = [];
  const checkCalls = [];
  const settingsPosts = [];
  let versionResp = {
    version: "v0.2.9",
    latest: "v0.3.0",
    outdated: ["Hub"],
    policy: "notify",
    repo: "Tdcle/collie",
    custom_repo: "",
    has_update: true,
    is_private: false,
    checked_at: "2026-12-30T05:00:00Z",
    release_url: "https://github.com/Tdcle/collie/releases/tag/v0.3.0",
  };
  const els = new Map();
  const elListeners = new Map();
  const makeEl = (id = "") => {
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false, disabled: false,
      dataset: {}, style: { setProperty() {} },
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!elListeners.has(k)) elListeners.set(k, []);
        elListeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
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
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };
  const settingsFormEl = getEl("#settings-form");
  for (const name of ["router_kind", "router_model", "router_effort", "worker_kind", "worker_model", "worker_effort", "router_args", "worker_cwd", "rotate_pct", "dream_at", "notify_lark", "notify_level", "notify_webhook"]) {
    settingsFormEl[name] = makeEl(name);
  }
  settingsFormEl.router_kind.value = "codex";
  settingsFormEl.worker_kind.value = "codex";
  const ctx = {
    console,
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    confirm: () => true,
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: (k) => (k === "collie.settingsTab" ? JSON.stringify("collie") : null), setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: {
      href: "https://101.200.80.58/#/settings",
      origin: "https://101.200.80.58",
      pathname: "/",
      search: "",
      hash: "#/settings",
      hostname: "101.200.80.58",
      protocol: "https:",
      replace(h) { this.hash = h; },
      reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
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
    fetch: async (u, init = {}) => {
      const url = String(u);
      const ok = (body) => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => body });
      if (url.includes("/api/version")) {
        versionCalls.push(url);
        return ok(versionResp);
      }
      if (url.includes("/api/update/check")) {
        checkCalls.push(url);
        versionResp = { ...versionResp, checked_at: "2026-12-30T06:00:00Z" };
        return ok({ ok: true, status: versionResp });
      }
      if (url.includes("/api/super/settings")) {
        if ((init.method || "GET").toUpperCase() === "POST") {
          const parsed = JSON.parse(init.body || "{}");
          settingsPosts.push(parsed);
          if (parsed.settings?.update_policy) versionResp = { ...versionResp, policy: parsed.settings.update_policy };
          if (Object.prototype.hasOwnProperty.call(parsed.settings || {}, "update_repo")) {
            versionResp = { ...versionResp, custom_repo: parsed.settings.update_repo, repo: parsed.settings.update_repo || "Tdcle/collie" };
          }
          return ok({ settings: { update_policy: versionResp.policy, update_repo: versionResp.custom_repo } });
        }
        return ok({
          settings: {
            router_kind: "codex", worker_kind: "codex", worker_cwd: "~", notify_level: "normal",
            roles: [], workflow: { mode: "fast", steps: { plan_first: "fast", split_roles: "fast", full_test: "fast", release_smoke: "fast", chrome_qa: "fast" } },
            update_policy: versionResp.policy, update_repo: versionResp.custom_repo,
          },
          policies: [], router_dir: "~/.collie/router",
        });
      }
      if (url.includes("/api/github/status")) return ok({ configured: false, ok: false });
      if (url.includes("/api/super/lark")) return ok({ ready: false, problem: "not logged in" });
      if (url.includes("/api/super")) return ok({ router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
      return ok({ ok: true, machines: [{ id: "", name: "Hub", os: "linux/amd64", local: true, online: true, agents: ["codex"] }], agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {} });
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "applyUpdateIndicators"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 60));

  const panelHTML = getEl("#panel-body").innerHTML;
  assert(panelHTML.includes('id="auto-update-sec"') && panelHTML.includes("关闭") && panelHTML.includes("仅提示一键升级") && panelHTML.includes("空闲自动升级") && panelHTML.includes("检查更新") && panelHTML.includes("立即更新（含节点联动）"),
    "Settings page must render #auto-update-sec with 3-tier policy buttons and action buttons");
  const secHTML = getEl("#auto-update-sec").innerHTML;
  assert(secHTML.includes("v0.2.9") && secHTML.includes("v0.3.0") && secHTML.includes("Tdcle/collie"),
    "Auto-update card must display current version, latest release, and default repo Tdcle/collie");
  assert.equal(getEl("#top-update-pill").hidden, false, "Top update pill must show when policy=notify and has_update=true");
  assert(getEl("#top-update-ver").textContent.includes("v0.3.0"), "Top update pill must display latest release tag");

  // Click policy button -> auto_idle
  for (const fn of (elListeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-upd-policy]" ? { dataset: { updPolicy: "auto_idle" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert(settingsPosts.some((p) => p?.settings?.update_policy === "auto_idle"),
    `Clicking 空闲自动升级 must POST update_policy=auto_idle, got ${JSON.stringify(settingsPosts)}`);

  // Submit custom repo form -> Fork/collie
  for (const fn of (elListeners.get("#panel-body:submit") || [])) {
    await fn({ preventDefault() {}, target: { id: "upd-repo-form", update_repo: { value: "Fork/collie" } } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert(settingsPosts.some((p) => p?.settings?.update_repo === "Fork/collie"),
    `Saving custom repo must POST update_repo=Fork/collie, got ${JSON.stringify(settingsPosts)}`);

  // Click manual check button -> /api/update/check
  for (const fn of (elListeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-upd-act]" ? { dataset: { updAct: "check" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(checkCalls.length, 1, "Clicking 检查更新 must call /api/update/check");

  // policy=off hides top update pill
  ctx.fixture.applyUpdateIndicators({ policy: "off", has_update: true, latest: "v0.3.0", outdated: ["Hub"] });
  assert.equal(getEl("#top-update-pill").hidden, true, "Top update pill must stay hidden when policy=off");
  assert.equal(getEl("#update-note").hidden, true, "Sidebar update note must stay hidden when policy=off");
}

async function runTimelineAgentLeadingIconTests() {
  const codexSvg = '<svg viewBox="0 0 24 24"><path d="M15.00 10.27L15.00 16.73A4.49 4.49 0 0 1 6.45 18.67M15.00 13.73L9.41 16.96A4.49 4.49 0 0 1 3.45 10.53M12.00 15.46L6.41 12.23A4.49 4.49 0 0 1 9.00 3.86M9.00 13.73L9.00 7.27A4.49 4.49 0 0 1 17.55 5.33M9.00 10.27L14.59 7.04A4.49 4.49 0 0 1 20.55 13.47M12.00 8.54L17.59 11.77A4.49 4.49 0 0 1 15.00 20.14"/></svg>';
  const agySvg = '<svg viewBox="0 0 24 24"><path d="M4.8 19.2C7.4 13.4 9.5 4.6 12 4.6s4.6 8.8 7.2 14.6"/><path d="M7.5 15.6c2.5-1.6 6.5-1.6 9 0"/><circle cx="12" cy="18.7" r="1.2" fill="currentColor" stroke="none"/></svg>';
  const claudeSvg = '<svg viewBox="0 0 24 24"><path d="M12 2.9v5.9M12 15.2v5.9M3.35 9.19l5.61 1.82M15.04 12.99l5.61 1.82M6.65 19.36l3.47-4.77M13.88 9.41l3.47-4.77M17.35 19.36l-3.47-4.77M10.12 9.41 6.65 4.64M3.35 14.81l5.61-1.82M15.04 11.01l5.61-1.82"/></svg>';

  const els = new Map();
  const makeEl = (id = "") => {
    const cls = new Set();
    const attrs = new Map();
    const el = {
      id, hidden: false, open: false, innerHTML: "", textContent: "", value: "",
      dataset: {}, style: { setProperty() {}, removeProperty() {} },
      scrollTop: 0, scrollHeight: 400, clientHeight: 400, children: [],
      selectedOptions: [],
      parentElement: null,
      parentNode: null,
      classList: {
        add: (...xs) => xs.forEach((x) => cls.add(x)),
        remove: (...xs) => xs.forEach((x) => cls.delete(x)),
        toggle: (x, f) => (f === undefined ? (cls.has(x) ? (cls.delete(x), false) : (cls.add(x), true)) : (f ? cls.add(x) : cls.delete(x), Boolean(f))),
        contains: (x) => cls.has(x),
      },
      setAttribute: (k, v) => attrs.set(k, String(v)),
      getAttribute: (k) => attrs.get(k) ?? null,
      removeAttribute: (k) => attrs.delete(k),
      addEventListener() {},
      removeEventListener() {},
      appendChild(c) { this.children.push(c); return c; },
      append(...cs) { this.children.push(...cs); },
      after() {},
      remove() {},
      insertAdjacentHTML() {},
      focus() {},
      select() {},
      click() {},
      scrollTo() {},
      scrollIntoView() {},
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      contains: () => false,
      showModal() { this.open = true; },
      close() { this.open = false; },
      getBoundingClientRect: () => ({ top: 0, left: 0, right: 200, bottom: 32, width: 200, height: 32 }),
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (sel) => {
    if (!els.has(sel)) els.set(sel, makeEl(sel));
    return els.get(sel);
  };
  const superThread = getEl("#super-thread");
  superThread.parentElement = makeEl("#super-scroll");
  const now = "2026-12-30T06:00:00Z";
  const superPayload = {
    router: { alive: true, status: "idle", kind: "codex" },
    entries: [
      { id: "t-user", role: "user", text: "派一下任务", at: now },
      // Worker process drawer with mixed codex + agy + duplicate codex -> deduped tp-agents [codex, agy]
      { id: "t-sp-codex", role: "event", tone: "spawn", ref: "wk-pruned", kind: "codex", text: "正在启动 wk-pruned：跑测试", at: now },
      { id: "t-sp-agy-txt", role: "event", tone: "spawn", ref: "wk-legacy", text: "正在启动 wk-legacy（antigravity @ Mac）：查 UI", at: now },
      { id: "t-rp-codex", role: "event", tone: "done", ref: "wk-pruned", kind: "codex", text: "wk-pruned 回报：测试通过", at: now },
      { id: "t-rp-agy-seen", role: "event", tone: "done", ref: "wk-legacy", text: "wk-legacy 回报：UI 已核查", at: now },
      { id: "t-final-1", role: "collie", text: "第一阶段完成", re: { worker: "wk-pruned", kind: "codex", who: "wk-pruned", text: "跑测试" }, at: now },
      // Pure interim-only drawer -> MUST omit .tp-agents
      { id: "t-int-only", role: "collie", interim: true, text: "收到，我先思考一下", at: now },
      { id: "t-final-2", role: "collie", text: "思考完毕", re: { entry: "t-user", who: "你", text: "派一下任务" }, at: now },
      // Timer quote -> MUST NOT render .re-agent
      { id: "t-timer-q", role: "collie", text: "巡检提醒", re: { who: "定时", text: "每天巡检" }, at: now },
      // Collie quote -> MUST NOT render .re-agent
      { id: "t-collie-q", role: "collie", text: "补充说明", re: { entry: "t-final-2", who: "Collie", text: "思考完毕" }, at: now },
      // Live tail standalone events covering all tones + sidebar resume prefixes + system events
      { id: "t-rx-cx", role: "event", tone: "spawn", ref: "x:cx-101@mac", text: "续派至 「Codex 会话」（@ Mac）：继续修 bug", at: now },
      { id: "t-rx-ag", role: "event", tone: "spawn", ref: "x:ag-202@mac", text: "续派至 「AGY 会话」（@ Mac）：继续调样式", at: now },
      { id: "t-rx-cl", role: "event", tone: "spawn", ref: "x:cl-303@mac", text: "续派至 「Claude CLI」（@ Mac）：审 PR", at: now },
      { id: "t-rx-cd", role: "event", tone: "spawn", ref: "x:cd-404@mac", text: "续派至 「Claude Desktop」（@ Mac）：补文档", at: now },
      { id: "t-blk-rpt", role: "event", tone: "done", ref: "wk-fb", text: "wk-fb 回报：BLOCKED: 缺少密钥", at: now },
      { id: "t-attn", role: "event", tone: "blocked", ref: "wk-agy-live", text: "wk-agy-live 待核：等待审批", at: now },
      { id: "t-err", role: "event", tone: "error", ref: "wk-pruned", kind: "codex", text: "wk-pruned 执行异常：timeout", at: now },
      { id: "t-info-wt", role: "event", tone: "info", ref: "wk-fb", text: "wk-fb worktree 已保留（uncommitted）", at: now },
      { id: "t-sys-dream", role: "event", tone: "info", ref: "", text: "Collie 醒了。整理记忆：完成", at: now },
      { id: "t-sys-handover", role: "event", tone: "info", ref: "h:h01", text: "Collie 已切换新会话", at: now },
      { id: "t-sys-timer", role: "event", tone: "info", ref: "", text: "定时任务已触发", at: now },
      { id: "t-router-err", role: "event", tone: "error", ref: "collie", text: "Collie 启动异常", at: now },
    ],
    // wk-pruned and wk-legacy are intentionally absent to verify e.kind and spawn-text history resolution.
    workers: [
      { name: "wk-fb", kind: "claude", machine: "mac", status: "working", ended: false },
      { name: "wk-agy-live", kind: "agy", machine: "mac", status: "blocked", ended: false },
    ],
    pending: [],
  };
  const statePayload = {
    ok: true,
    machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex", "agy", "claude"] }],
    agents: [
      { pane_id: "p-codex", name: "ask-codex", kind: "codex", machine: "mac", cwd: "/tmp/c", status: "blocked" },
      { pane_id: "p-agy", name: "ask-agy", kind: "agy", machine: "mac", cwd: "/tmp/a", status: "blocked" },
      { pane_id: "p-claude", name: "ask-claude", kind: "claude", machine: "mac", cwd: "/tmp/l", status: "blocked" },
      { pane_id: "p-router", name: "collie", kind: "codex", machine: "mac", cwd: "/tmp/r", status: "blocked" },
    ],
    shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {},
  };

  const ctx = {
    console, URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, CSS: { escape: (s) => s }, Date, Math, JSON, Set, Map, WeakMap, RegExp, Error, Promise, Array, Object, Number, String, Boolean,
    setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {},
    requestAnimationFrame: (fn) => setTimeout(fn, 0), cancelAnimationFrame() {},
    crypto: globalThis.crypto || { getRandomValues: (a) => a.fill(1) },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "Linux" },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { href: "http://hub/#/collie", origin: "http://hub", pathname: "/", search: "", hash: "#/collie", hostname: "hub", protocol: "http:", replace() {}, reload() {} },
    history: { state: null, replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    Element: class {},
    EventSource: class { static CONNECTING = 0; static OPEN = 1; static CLOSED = 2; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, i) { this.type = t; this.detail = i?.detail; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true, getElementById: (id) => getEl("#" + id), querySelector: (s) => getEl(s), querySelectorAll: () => [],
      createElement: (t) => makeEl(t), addEventListener() {}, dispatchEvent() {},
    },
    fetch: async (u) => {
      const url = String(u);
      if (url.includes("/api/session")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
      if (url.includes("/api/super")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => superPayload };
      if (url.includes("/api/state")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => statePayload };
      if (url.includes("/ask")) return { ok: false, status: 500, headers: { get: () => "" }, json: async () => ({ error: "unavailable" }) };
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, sessions: [], hubs: [], models: [], efforts: [] }) };
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "renderSuper, superAskHTML"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 360));

  const html = superThread.innerHTML;
  const assertEvStartsWith = (snippet, wantKind, wantSvg, label) => {
    const idx = html.indexOf(snippet);
    assert(idx >= 0, `${label}: missing event text ${JSON.stringify(snippet)}`);
    const rowStart = html.lastIndexOf('<div class="ev-row">', idx);
    assert(rowStart >= 0, `${label}: missing .ev-row wrapper`);
    const lead = html.slice(rowStart, idx);
    assert(
      lead.startsWith(`<div class="ev-row"><span class="ev-agent `) &&
      lead.includes(`data-agent-kind="${wantKind}"`) &&
      lead.includes(wantSvg) &&
      !lead.includes('<span class="dot '),
      `${label}: expected leading .ev-agent (${wantKind}) at start of .ev-row, got: ${lead.slice(0, 260)}`
    );
  };
  const assertEvStartsWithDot = (snippet, label) => {
    const idx = html.indexOf(snippet);
    assert(idx >= 0, `${label}: missing event text ${JSON.stringify(snippet)}`);
    const rowStart = html.lastIndexOf('<div class="ev-row">', idx);
    assert(rowStart >= 0, `${label}: missing .ev-row wrapper`);
    const lead = html.slice(rowStart, idx);
    assert(
      lead.startsWith('<div class="ev-row"><span class="dot ') && !lead.includes("ev-agent"),
      `${label}: pure system event must keep leading .dot with no .ev-agent, got: ${lead.slice(0, 220)}`
    );
  };

  // Pruned worker via e.kind + legacy spawn text (antigravity -> agy) + seenWorkerKinds carry-over
  assertEvStartsWith("正在启动 wk-pruned：跑测试", "codex", codexSvg, "spawn(e.kind codex)");
  assertEvStartsWith("正在启动 wk-legacy（antigravity @ Mac）：查 UI", "agy", agySvg, "spawn(legacy text antigravity)");
  assertEvStartsWith("wk-pruned 回报：测试通过", "codex", codexSvg, "report(e.kind codex)");
  assertEvStartsWith("wk-legacy 回报：UI 已核查", "agy", agySvg, "report(seenWorkerKinds agy)");

  // Sidebar resume prefixes (cd- MUST resolve to claude, NOT codex)
  assertEvStartsWith("续派至 「Codex 会话」（@ Mac）：继续修 bug", "codex", codexSvg, "resume(x:cx-)");
  assertEvStartsWith("续派至 「AGY 会话」（@ Mac）：继续调样式", "agy", agySvg, "resume(x:ag-)");
  assertEvStartsWith("续派至 「Claude CLI」（@ Mac）：审 PR", "claude", claudeSvg, "resume(x:cl-)");
  assertEvStartsWith("续派至 「Claude Desktop」（@ Mac）：补文档", "claude", claudeSvg, "resume(x:cd-)");

  // Blocked report, attention, error, worker info/trajectory
  assertEvStartsWith("wk-fb 回报：BLOCKED: 缺少密钥", "claude", claudeSvg, "blocked-report(workers fallback claude)");
  assertEvStartsWith("wk-agy-live 待核：等待审批", "agy", agySvg, "attention(workers fallback agy)");
  assertEvStartsWith("wk-pruned 执行异常：timeout", "codex", codexSvg, "error(e.kind codex)");
  assertEvStartsWith("wk-fb worktree 已保留（uncommitted）", "claude", claudeSvg, "worker-info(claude)");

  // Pure system / dream / handover / timer / router error events keep plain .dot
  assertEvStartsWithDot("Collie 醒了。整理记忆：完成", "dream-wake");
  assertEvStartsWithDot("Collie 已切换新会话", "handover");
  assertEvStartsWithDot("定时任务已触发", "timer-event");
  assertEvStartsWithDot("Collie 启动异常", "router-error");

  // .collie-proc > summary .tp-agents deduped for worker drawer and omitted for interim-only drawer
  const procSummaries = [...html.matchAll(/<summary>([\s\S]*?)<\/summary>/g)].map((m) => m[1]);
  const workerProc = procSummaries.find((s) => s.includes("4 项调度"));
  assert(workerProc, "Expected worker .collie-proc summary with 4 项调度");
  const tpKinds = [...workerProc.matchAll(/class="tp-agent-ico" data-agent-kind="([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual(tpKinds, ["codex", "agy"], "Worker proc summary must render deduplicated .tp-agents [codex, agy] in order");
  assert(workerProc.includes(agySvg), "Worker proc summary AGY icon must use plan-1 SVG with solid bottom dot");
  const interimProc = procSummaries.find((s) => s.includes("1 条进展") && !s.includes("项调度"));
  assert(interimProc && !interimProc.includes("tp-agents"), "Pure interim .collie-proc summary must omit .tp-agents");

  // Worker quote starts with .re-agent; user/collie/timer quotes must NOT
  const quotes = [...html.matchAll(/<a class="re[^"]*"[^>]*>([\s\S]*?)<\/a>/g)].map((m) => m[1]);
  const workerQ = quotes.find((q) => q.includes("wk-pruned"));
  assert(workerQ && workerQ.startsWith('<span class="re-agent" data-agent-kind="codex"') && workerQ.includes(codexSvg),
    `Worker quote must lead with .re-agent codex icon, got: ${workerQ}`);
  for (const label of ["你", "Collie", "定时"]) {
    const q = quotes.find((x) => x.includes(`<span class="re-who">${label}</span>`));
    assert(q && !q.includes("re-agent"), `Quote for ${label} must not render .re-agent, got: ${q}`);
  }

  // Waiting-input .need cards: workers use .ev-agent.is-blocked, router keeps .dot.blocked
  for (const [pane, kind, svg] of [["p-codex", "codex", codexSvg], ["p-agy", "agy", agySvg], ["p-claude", "claude", claudeSvg]]) {
    const m = html.match(new RegExp(`<a class="need" href="#/p/${pane}">\\s*([\\s\\S]*?)<span class="body">`));
    assert(m && m[1].includes(`class="ev-agent is-blocked need-agent" data-agent-kind="${kind}"`) && m[1].includes(svg),
      `.need card for ${pane} must lead with .ev-agent.is-blocked (${kind})`);
  }
  const routerNeed = html.match(/<a class="need" href="#\/p\/p-router">\s*([\s\S]*?)<span class="body">/);
  assert(routerNeed && routerNeed[1].includes('<span class="dot blocked"></span>') && !routerNeed[1].includes("ev-agent"),
    ".need card for router (collie) must keep .dot.blocked");

  // superAskHTML cards: workers use .ev-agent.is-blocked.ask-agent, router keeps .dot.blocked
  const askCodex = ctx.fixture.superAskHTML({ question: "Continue?", choices: [] }, statePayload.agents[0]);
  const askAgy = ctx.fixture.superAskHTML({ question: "Continue?", choices: [] }, statePayload.agents[1]);
  const askRouter = ctx.fixture.superAskHTML({ question: "Continue?", choices: [] }, statePayload.agents[3]);
  assert(askCodex.includes('<div class="ask-head"><span class="ev-agent is-blocked ask-agent" data-agent-kind="codex"'),
    "superAskHTML for codex worker must lead with .ev-agent.is-blocked.ask-agent");
  assert(askAgy.includes('<div class="ask-head"><span class="ev-agent is-blocked ask-agent" data-agent-kind="agy"') && askAgy.includes(agySvg),
    "superAskHTML for agy worker must lead with plan-1 AGY SVG");
  assert(askRouter.includes('<div class="ask-head"><span class="dot blocked"></span>') && !askRouter.includes("ask-agent"),
    "superAskHTML for router (collie) must keep .dot.blocked");

  // CSS invariants: no override stripping AGY solid dot, mobile 4-col grid preserved, icon rules present
  const cssAll = fs.readdirSync("web/css").filter((f) => f.endsWith(".css")).sort()
    .map((f) => fs.readFileSync("web/css/" + f, "utf8")).join("\n");
  assert(!/\.(?:ev-agent|tp-agent-ico|re-agent)[^{]*circle\s*\{[^}]*(?:fill|stroke)\s*:/i.test(cssAll),
    "Leading agent icon CSS must not override circle fill/stroke (preserves AGY solid dot)");
  assert.match(cssAll, /\.ev-agent\s*\{/, "Missing .ev-agent CSS rule");
  assert.match(cssAll, /\.turn-proc\s*>\s*summary\s+\.tp-agent-ico\s*\{/, "Missing .tp-agent-ico CSS rule");
  assert.match(cssAll, /#v-collie\s+\.re-agent\s*\{/, "Missing #v-collie .re-agent CSS rule");
  assert.match(cssAll, /\.event\s*>\s*\.ev-row\s*\{\s*grid-template-columns:\s*20px\s+auto\s+minmax\(0,\s*1fr\)\s+auto/,
    "Mobile 4-col .event > .ev-row grid contract must remain intact");
}

async function runFrontendPerfAndCacheTests() {
  function createPerfHarness({ initHash = "#/collie", initialSessionStorage = {}, quotaFailOnceAt = 0, fetchImpl = null, useFakeTimers = true } = {}) {
    const els = new Map();
    const elListeners = new Map();
    const docListeners = new Map();
    const winListeners = new Map();
    const ls = new Map();
    const ss = new Map(Object.entries(initialSessionStorage));
    const timers = new Map();
    const intervals = [];
    const esList = [];
    let nextTimerId = 1;
    let now = 1_800_000_000_000;
    let setItemCalls = 0;

    class FakeDate extends Date {
      constructor(...args) { super(...(args.length ? args : [now])); }
      static now() { return now; }
    }

    const makeEl = (id = "") => {
      const classes = new Set();
      const attrs = new Map();
      let html = "";
      let htmlWrites = 0;
      const el = {
        id, hidden: true, value: "", textContent: "", title: "", href: "", open: false, disabled: false,
        dataset: {}, style: { setProperty() {} }, className: "",
        get innerHTML() { return html; },
        set innerHTML(v) { html = String(v ?? ""); htmlWrites++; el.prepended = []; },
        get _htmlWrites() { return htmlWrites; },
        resetHtmlWrites() { htmlWrites = 0; },
        prepended: [],
        classList: {
          add(...xs) { xs.forEach((x) => classes.add(x)); el.className = [...classes].join(" "); },
          remove(...xs) { xs.forEach((x) => classes.delete(x)); el.className = [...classes].join(" "); },
          toggle(x, f) { const on = f === undefined ? !classes.has(x) : Boolean(f); if (on) classes.add(x); else classes.delete(x); el.className = [...classes].join(" "); return on; },
          contains(x) { return classes.has(x); },
        },
        children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 800, clientHeight: 600,
        offsetWidth: 260, offsetHeight: 40, selectedOptions: [],
        addEventListener(ev, fn) {
          const k = `${id}:${ev}`;
          (elListeners.get(k) || elListeners.set(k, []).get(k)).push(fn);
        },
        removeEventListener() {}, append() {}, prepend(...xs) { el.prepended.push(...xs); }, after() {}, remove() {}, insertAdjacentHTML() {},
        setAttribute(k, v) { attrs.set(k, String(v)); },
        getAttribute(k) { return attrs.get(k) ?? null; },
        removeAttribute(k) { attrs.delete(k); },
        focus() { ctx.document.activeElement = el; },
        blur() { if (ctx.document.activeElement === el) ctx.document.activeElement = null; },
        select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
        setSelectionRange(s, e) { el.selectionStart = s; el.selectionEnd = e; },
        getBoundingClientRect: () => ({ left: 0, top: 0, right: 900, bottom: 40, width: 80, height: 32 }),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        closest: () => null,
        contains: () => false,
        showModal() { el.open = true; },
        close() { el.open = false; },
      };
      el.parentElement = el;
      el.parentNode = el;
      return el;
    };
    const getEl = (s) => {
      if (!els.has(s)) els.set(s, makeEl(s));
      return els.get(s);
    };
    for (const id of [
      "#app", "#login", "#v-collie", "#v-panel", "#v-devices", "#v-ext", "#detail", "#v-file",
      "#panel-body", "#panel-tabs", "#panel-tabs-bar", "#panel-name", "#panel-sub", "#devices-body",
      "#gh-items-body", "#gh-branch-card", "#gh-search", "#lark-who", "#lark-refresh-btn",
      "#pair-browser-left", "#pair-machine-left", "#github-pat-sec", "#composer-proj-dlg",
      "#cp-dlg-body", "#cp-search-input", "#cp-search-bar", "#cp-tabs", "#fv-body", "#fv-path", "#fv-name",
      "#fv-lang", "#fv-copy-wrap", "#fv-copy", "#fv-dl", "#fv-wide", "#rv-body", "#rv-path", "#rv-name",
      "#img-lightbox", "#ilb-img", "#ilb-note", "#ilb-dl", "#ilb-open", "#ilb-name", "#ilb-info",
      ".side-scroll", "#conn", "#session-list", "#project-list", "#archived-list",
    ]) {
      getEl(id);
    }

    const flushMicro = async (n = 8) => { for (let i = 0; i < n; i++) await Promise.resolve(); };
    const advance = async (ms) => {
      const end = now + ms;
      for (;;) {
        await flushMicro(4);
        const due = [...timers.values()].filter((t) => t.due <= end).sort((a, b) => a.due - b.due || a.id - b.id)[0];
        if (!due) break;
        now = due.due;
        timers.delete(due.id);
        due.fn();
      }
      now = end;
      await flushMicro(6);
    };

    class MockES {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor(url) {
        this.url = url; this.readyState = 1; this.closed = false; this._l = new Map();
        esList.push(this);
      }
      addEventListener(k, fn) { (this._l.get(k) || this._l.set(k, []).get(k)).push(fn); }
      emit(k, data) { for (const fn of (this._l.get(k) || [])) fn({ data: typeof data === "string" ? data : JSON.stringify(data) }); }
      close() { this.closed = true; this.readyState = 2; }
    }

    const loc = {
      href: `https://127.0.0.1/${initHash}`, origin: "https://127.0.0.1", pathname: "/", search: "",
      hash: initHash, hostname: "127.0.0.1", protocol: "https:",
      replace(h) { this.hash = h; }, reload() {},
    };
    const jsonRes = (status, data, hdrs = {}) => ({
      ok: status >= 200 && status < 300,
      status, statusText: String(status), type: "basic",
      headers: { get: (k) => { const low = String(k || "").toLowerCase(); for (const [hk, hv] of Object.entries(hdrs)) if (hk.toLowerCase() === low) return hv; return ""; } },
      json: async () => data,
    });
    const ctx = {
      console, Date: FakeDate,
      setTimeout: useFakeTimers
        ? (fn, ms = 0) => { const id = nextTimerId++; timers.set(id, { id, due: now + Math.max(0, Number(ms) || 0), fn }); return id; }
        : (fn, ms = 0) => globalThis.setTimeout(fn, ms),
      clearTimeout: useFakeTimers ? (id) => timers.delete(id) : (id) => globalThis.clearTimeout(id),
      setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length; },
      clearInterval() {},
      requestAnimationFrame: (fn) => { fn(); return 1; },
      cancelAnimationFrame() {},
      URL: Object.assign(URL, { createObjectURL: () => "blob:mock-perf", revokeObjectURL() {} }),
      URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController,
      crypto: globalThis.crypto, CSS: { escape: (s) => s },
      innerWidth: 1440, innerHeight: 900, isSecureContext: true,
      navigator: { platform: "Linux", clipboard: { writeText: async () => {} } },
      localStorage: {
        getItem: (k) => ls.has(k) ? ls.get(k) : null,
        setItem: (k, v) => ls.set(k, String(v)),
        removeItem: (k) => ls.delete(k),
      },
      sessionStorage: {
        getItem: (k) => ss.has(k) ? ss.get(k) : null,
        setItem: (k, v) => {
          setItemCalls++;
          if (quotaFailOnceAt > 0 && setItemCalls === quotaFailOnceAt) {
            const err = new Error("QuotaExceededError");
            err.name = "QuotaExceededError";
            throw err;
          }
          ss.set(k, String(v));
        },
        removeItem: (k) => ss.delete(k),
      },
      location: loc,
      history: { state: null, replaceState(s, _t, h) { this.state = s; if (h) loc.hash = h; } },
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      MutationObserver: class { observe() {} },
      EventSource: MockES,
      Event: class { constructor(t) { this.type = t; } },
      CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
      dispatchEvent() {},
      addEventListener(ev, fn) { (winListeners.get(ev) || winListeners.set(ev, []).get(ev)).push(fn); },
      document: {
        hidden: false, title: "Collie", body: getEl("body"), documentElement: getEl("html"), activeElement: null,
        hasFocus: () => true,
        getElementById: (id) => getEl("#" + id),
        querySelector: (s) => getEl(s),
        querySelectorAll: () => [],
        createElement: (t) => makeEl(t),
        addEventListener(ev, fn) { (docListeners.get(ev) || docListeners.set(ev, []).get(ev)).push(fn); },
        dispatchEvent() {},
      },
      fetch: async (u, init = {}) => {
        if (fetchImpl) {
          const out = await fetchImpl(String(u), init, jsonRes);
          if (out) return out;
        }
        return jsonRes(200, { ok: true, machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {}, router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
      },
    };
    ctx.window = ctx;
    ctx.self = ctx;
    vm.createContext(ctx);
    vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
    vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
    vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
    vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
    const fields = [
      "api", "recoverSSE", "openPanel", "loadPanel", "switchPanelTab", "panelCache", "openDevices", "loadDevices",
      "getProjRepoState", "projRepoCache", "renderProjectRepoDOM", "openComposerProjectDialog", "closeComposerProjectDialog",
      "keepThread", "primeThread", "threadCache", "previewFile", "openImageModal", "clearFilePreviewCache",
      "parsePreviewHeaders", "getCurrentOpenFile: () => currentOpenFile",
      "setLocalState", "setExtForTest: (list) => { ext = list; }",
      "setViewForTest: (v, pid) => { view = v; if (pid !== undefined) projectViewId = pid; }",
      "setTimersForTest: (ts) => { timersData = ts; }",
    ].join(", ");
    vm.runInContext(withFixture(appJS, fields), ctx, { filename: "web/app.js" });
    return { ctx, f: ctx.fixture, getEl, elListeners, docListeners, winListeners, ss, esList, advance, flushMicro, setNow: (v) => { now = v; }, intervals };
  }

  // 1) SSE-first 300ms fallback + api() ETag / If-None-Match / 304
  {
    const reqs = [];
    const h = createPerfHarness({
      fetchImpl: (u, init, jsonRes) => {
        reqs.push({ url: u, inm: init?.headers?.["If-None-Match"] || "" });
        if (u === "/api/etag-demo") {
          if (init?.headers?.["If-None-Match"] === '"v1"') return { ok: false, status: 304, statusText: "Not Modified", headers: { get: (k) => k.toLowerCase() === "etag" ? '"v1"' : "" }, json: async () => { throw new Error("304 has no body"); } };
          return jsonRes(200, { hello: "world", n: 1 }, { ETag: '"v1"' });
        }
        return null;
      },
    });
    await h.flushMicro(12);
    assert.equal(h.esList.length, 1, "boot() must open SSE stream immediately");
    assert(!reqs.some((r) => r.url === "/api/super?workers=index" || r.url === "/api/state"),
      "boot() must wait ~300ms before firing duplicate REST /api/super or /api/state");
    // Deliver SSE frames within 300ms -> REST must be skipped completely!
    h.esList[0].emit("super", { router: { alive: true, status: "idle", kind: "codex" }, entries: [{ id: "e1", role: "collie", text: "SSE直达" }], workers: [], pending: [] });
    h.esList[0].emit("state", { ok: true, machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex"] }], agents: [], shells: [], projects: [], session_meta: {} });
    await h.advance(350);
    assert(!reqs.some((r) => r.url === "/api/super?workers=index" || r.url === "/api/state"),
      "When initial SSE frames arrive inside 300ms, boot() must skip REST /api/super and /api/state");

    // recoverSSE(): when SSE delivers inside 300ms, skip REST; when silent past 300ms, fall back to REST!
    h.setNow(1_800_000_010_000);
    assert.equal(h.f.recoverSSE("visible", { force: true }), true);
    await h.flushMicro(6);
    assert.equal(h.esList.length, 2);
    h.esList[1].emit("super", { router: { alive: true, status: "idle", kind: "codex" }, entries: [], workers: [], pending: [] });
    h.esList[1].emit("state", { ok: true, machines: [], agents: [], shells: [], projects: [], session_meta: {} });
    await h.advance(350);
    assert(!reqs.some((r) => r.url === "/api/super?workers=index" || r.url === "/api/state"),
      "recoverSSE() must skip REST when new SSE delivers within 300ms");

    h.setNow(1_800_000_020_000);
    assert.equal(h.f.recoverSSE("watchdog", { force: true }), true);
    await h.advance(320);
    assert(reqs.some((r) => r.url === "/api/super?workers=index"), "recoverSSE() must fall back to REST /api/super?workers=index after 300ms without SSE");
    assert(reqs.some((r) => r.url === "/api/state"), "recoverSSE() must fall back to REST /api/state after 300ms without SSE");

    // api() ETag cache & 304 reuse
    const d1 = await h.f.api("/api/etag-demo");
    assert.deepEqual(d1, { hello: "world", n: 1 });
    const d2 = await h.f.api("/api/etag-demo");
    assert.deepEqual(d2, { hello: "world", n: 1 });
    const demoReqs = reqs.filter((r) => r.url === "/api/etag-demo");
    assert.equal(demoReqs[0].inm, "");
    assert.equal(demoReqs[1].inm, '"v1"', "Second GET must send If-None-Match from cached ETag");
  }

  // 2) Unified panelCache SWR + in-place tab switch + flattened memory/settings/devices waterfalls
  {
    const calls = [];
    let inlineMode = true;
    let releaseSlowMem;
    let devicesResp = {
      hub: { name: "Hub", os: "linux/amd64", home: "/root", version: "v1.0.0", agents: [] },
      addresses: ["https://hub.example"],
      devices: [{ id: "m1", kind: "machine", name: "Mac", os: "darwin/arm64", online: true, version: "v1.0.0" }],
      latest: "v1.0.0",
    };
    const h = createPerfHarness({
      fetchImpl: (u, init, jsonRes) => {
        calls.push({ url: u, method: init?.method || "GET" });
        if (u.startsWith("/api/super/memory?meta=1")) {
          const payload = inlineMode
            ? {
                meta_mode: true, dir: "~/.collie", up_front: 120, budget: 13312, dream_at: "04:00", dreams: [], skills: [],
                files: [
                  { path: "memory/instructions.md", name: "instructions.md", size: 24, mod: "2026-12-30T01:00:00Z", text: "内联长期指令内容", inlined: true },
                  { path: "memory/notes/index.md", name: "notes/index.md", size: 12, mod: "2026-12-30T01:00:00Z", text: "a.md — 摘要", inlined: true },
                  { path: "memory/notes/a.md", name: "notes/a.md", size: 30, mod: "2026-12-30T01:00:00Z", text: "" },
                ],
              }
            : {
                meta_mode: true, dir: "~/.collie", up_front: 120, budget: 13312, dream_at: "04:00", dreams: [], skills: [],
                files: [{ path: "memory/instructions.md", name: "instructions.md", size: 24, mod: "2026-12-30T01:00:00Z", text: "" }],
              };
          if (releaseSlowMem) return new Promise((resolve) => { releaseSlowMem = () => resolve(jsonRes(200, payload)); });
          return jsonRes(200, payload);
        }
        if (u.startsWith("/api/super/memory?file=")) {
          return jsonRes(200, { file: { path: "memory/instructions.md", name: "instructions.md", text: "回退懒拉指令内容", size: 24, mod: "2026-12-30T01:00:00Z" } });
        }
        if (u === "/api/super/timers") return jsonRes(200, { timers: [{ id: "t1", enabled: true, spec: "daily 09:00", text: "早检" }] });
        if (u === "/api/super/settings") return jsonRes(200, { router_dir: "~/.collie", hook_key: "k1", policies: [{ source: "webhook:github", action: "candidate", allow: [] }], settings: { router_kind: "codex", worker_kind: "codex", worker_cwd: "~", rotate_pct: 60, dream_at: "04:00", notify_lark: false, notify_level: "normal", notify_webhook: "", roles: [] } });
        if (u === "/api/github/status") return jsonRes(200, { configured: true, ok: true, login: "tdcle", masked: "****" });
        if (u.startsWith("/api/super/lark")) return jsonRes(200, { ready: true, who: "Alice" });
        if (u === "/api/devices") return jsonRes(200, devicesResp);
        if (u === "/api/pair/new") return jsonRes(200, { code: "ABCD1234", expires: new Date(1_800_000_000_000 + 180_000).toISOString() });
        return null;
      },
    });
    await h.flushMicro(10);

    // 2a. #/memory inline=active consumes inlined active files with 0 ?file= calls
    h.f.setViewForTest("memory");
    h.f.openPanel("memory");
    await h.flushMicro(15);
    assert(calls.some((c) => c.url === "/api/super/memory?meta=1&inline=active"), "#/memory must request ?meta=1&inline=active");
    assert.equal(calls.filter((c) => c.url.includes("?file=")).length, 0, "Inlined active memory files must skip ?file= requests");
    assert(h.getEl("#panel-body").innerHTML.includes("内联长期指令内容"));

    // Reopen memory with slow refresh: must render cached content immediately WITHOUT loading flash!
    releaseSlowMem = true;
    h.f.openPanel("memory");
    const swrMemHtml = h.getEl("#panel-body").innerHTML;
    assert(swrMemHtml.includes("内联长期指令内容") && !swrMemHtml.includes('data-read-state="loading"'),
      "openPanel('memory') with panelCache must immediately show cached content without loading flash");
    releaseSlowMem();
    await h.flushMicro(12);

    // In-place tab switch on #/memory must NOT re-request /api/super/memory?meta=1
    const memCallsBeforeTab = calls.filter((c) => c.url.startsWith("/api/super/memory?meta=1")).length;
    h.f.switchPanelTab("memory", "skills");
    await h.flushMicro(8);
    assert.equal(calls.filter((c) => c.url.startsWith("/api/super/memory?meta=1")).length, memCallsBeforeTab,
      "Switching #/memory tabs must redraw in-place from memory cache without reloading meta");

    // Fallback: legacy backend omits inline text -> falls back to ?file=
    calls.length = 0;
    inlineMode = false;
    h.f.panelCache.clear();
    const hLegacy = createPerfHarness({
      fetchImpl: (u, _init, jsonRes) => {
        calls.push({ url: u });
        if (u.startsWith("/api/super/memory?meta=1")) return jsonRes(200, { meta_mode: true, dir: "~/.collie", up_front: 24, budget: 13312, dream_at: "04:00", dreams: [], skills: [], files: [{ path: "memory/instructions.md", name: "instructions.md", size: 24, mod: "2026-12-30T01:00:00Z", text: "" }] });
        if (u.startsWith("/api/super/memory?file=")) return jsonRes(200, { file: { path: "memory/instructions.md", name: "instructions.md", text: "回退懒拉指令内容", size: 24, mod: "2026-12-30T01:00:00Z" } });
        return null;
      },
    });
    await hLegacy.flushMicro(10);
    hLegacy.f.setViewForTest("memory");
    hLegacy.f.openPanel("memory");
    await hLegacy.flushMicro(15);
    assert(calls.some((c) => c.url.includes("/api/super/memory?file=")), "Legacy memory meta response without inline text must fall back to ?file=");
    assert(hLegacy.getEl("#panel-body").innerHTML.includes("回退懒拉指令内容"));

    // 2b. #/timers and #/hooks SWR cache hit
    h.f.setViewForTest("timers");
    h.f.openPanel("timers");
    await h.flushMicro(12);
    assert(h.getEl("#panel-body").innerHTML.includes("早检"));
    h.f.openPanel("timers");
    assert(h.getEl("#panel-body").innerHTML.includes("早检") && !h.getEl("#panel-body").innerHTML.includes('data-read-state="loading"'));

    h.f.setViewForTest("hooks");
    h.f.openPanel("hooks");
    await h.flushMicro(12);
    assert(h.getEl("#panel-body").innerHTML.includes("webhook:github"));
    h.f.openPanel("hooks");
    assert(h.getEl("#panel-body").innerHTML.includes("webhook:github") && !h.getEl("#panel-body").innerHTML.includes('data-read-state="loading"'));

    // 2c. #/settings parallel requests (NO default ?fresh on lark), manual refresh sends ?fresh, in-place tab switch
    calls.length = 0;
    h.f.setViewForTest("settings");
    h.f.openPanel("settings");
    await h.flushMicro(15);
    assert(calls.some((c) => c.url === "/api/super/settings"), "#/settings must fetch settings");
    assert(calls.some((c) => c.url === "/api/github/status"), "#/settings must fetch github/status in parallel");
    assert(calls.some((c) => c.url === "/api/super/lark"), "#/settings must fetch /api/super/lark WITHOUT ?fresh by default");
    assert(!calls.some((c) => c.url === "/api/super/lark?fresh"), "#/settings must NOT send ?fresh on initial open");
    assert(h.getEl("#lark-who").textContent.includes("Alice"));

    const setBeforeTab = calls.filter((c) => c.url === "/api/super/settings").length;
    h.f.switchPanelTab("settings", "local");
    await h.flushMicro(6);
    h.f.switchPanelTab("settings", "collie");
    await h.flushMicro(6);
    assert.equal(calls.filter((c) => c.url === "/api/super/settings").length, setBeforeTab,
      "Switching #/settings tabs must redraw in-place from cache without re-fetching settings");
    for (const fn of (h.elListeners.get("#panel-body:click") || [])) {
      await fn({ target: { closest: (s) => s === "button" ? { dataset: { act: "lark-refresh" }, hasAttribute: () => false } : null } });
    }
    assert(calls.some((c) => c.url === "/api/super/lark?fresh"), "Manual lark refresh button must request /api/super/lark?fresh");

    // 2d. #/devices parallel /api/devices + /api/pair/new and signature diff skips innerHTML rewrite
    calls.length = 0;
    h.f.setViewForTest("devices");
    const devBody = h.getEl("#devices-body");
    devBody.resetHtmlWrites();
    await h.f.loadDevices();
    assert(calls.some((c) => c.url === "/api/devices") && calls.some((c) => c.url === "/api/pair/new"),
      "#/devices must request /api/devices and /api/pair/new in parallel");
    assert.equal(devBody._htmlWrites, 1);
    h.setNow(1_800_000_005_000);
    await h.f.loadDevices();
    assert.equal(devBody._htmlWrites, 1, "Unchanged 5s /api/devices poll must NOT rewrite #devices-body.innerHTML (prevents QR flicker)");
    assert.equal(h.getEl("#pair-browser-left").textContent, "2:55 内有效", "Countdown label must update in-place");
  }

  // 3) Project repo SWR unlocked controls, local #gh-search render, per-key list cache, composer picker prewarm
  {
    const calls = [];
    let releaseGit;
    let ghPullsCount = 0;
    const h = createPerfHarness({
      fetchImpl: (u, _init, jsonRes) => {
        calls.push(u);
        if (u === "/api/projects/p1/git") {
          const payload = { head: "0123456789abcdef0123456789abcdef01234567", branch: "main", branches: ["main", "dev"], dirty: false, remotes: { origin: "Tdcle/collie" } };
          if (releaseGit) return new Promise((resolve) => { releaseGit = () => resolve(jsonRes(200, payload)); });
          return jsonRes(200, payload);
        }
        if (u.startsWith("/api/projects/p1/github/pulls?state=open")) {
          ghPullsCount++;
          return jsonRes(200, { items: [{ number: 1, title: "Alpha PR", state: "open", user: { login: "alice" } }, { number: 2, title: "Beta PR", state: "open", user: { login: "bob" } }], has_next: false });
        }
        if (u.startsWith("/api/projects/p1/github/issues?state=open")) {
          return jsonRes(200, { items: [{ number: 10, title: "Issue Ten", state: "open", user: { login: "carol" } }], has_next: false });
        }
        if (u.startsWith("/api/github/repos?page=1")) {
          return jsonRes(200, { items: [{ id: 1, full_name: "Tdcle/collie", default_branch: "main", project_ids: ["p1"] }], page: 1, has_next: false });
        }
        return null;
      },
    });
    h.f.setLocalState({
      ok: true,
      machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true, agents: ["codex"] }],
      projects: [{ id: "p1", name: "Collie", machine: "mac", cwd: "/repo", github_repo: "Tdcle/collie" }],
      agents: [], shells: [], session_meta: {},
    });
    await h.flushMicro(10);
    h.f.setViewForTest("project", "p1");
    h.f.openPanel("project");
    await h.flushMicro(15);
    assert(h.getEl("#panel-body").innerHTML.includes("Alpha PR"));

    // Reopen with slow Git refresh: cached branch renders unlocked (no disabled on #gh-branch-sel / + 新建)
    releaseGit = true;
    h.f.openPanel("project");
    const branchHtml = h.getEl("#panel-body").innerHTML;
    assert(branchHtml.includes("main") && !branchHtml.includes('data-read-state="loading"'));
    assert(!/id="gh-branch-sel"[^>]*disabled/.test(branchHtml), "Cached project git branch selector must stay unlocked during silent refresh");
    assert(!branchHtml.includes('data-gh-act="create-toggle" disabled'), "Cached project + 新建 button must stay unlocked during silent refresh");
    releaseGit();
    await h.flushMicro(12);

    // #gh-search input updates ONLY #gh-items-body.innerHTML (NOT #panel-body.innerHTML)
    const panelBody = h.getEl("#panel-body");
    const listBody = h.getEl("#gh-items-body");
    panelBody.resetHtmlWrites();
    listBody.resetHtmlWrites();
    for (const fn of (h.elListeners.get("#panel-body:input") || [])) {
      fn({ target: { id: "gh-search", value: "Beta", closest: () => null, matches: () => false } });
    }
    assert.equal(panelBody._htmlWrites, 0, "#gh-search input must NOT rebuild #panel-body.innerHTML");
    assert.equal(listBody._htmlWrites, 1, "#gh-search input must locally re-render #gh-items-body.innerHTML");
    assert(listBody.innerHTML.includes("Beta PR") && !listBody.innerHTML.includes("Alpha PR"));
    // Reset search filter before testing tab switching cache
    for (const fn of (h.elListeners.get("#panel-body:input") || [])) {
      fn({ target: { id: "gh-search", value: "", closest: () => null, matches: () => false } });
    }

    // Per-key GitHub list cache: switch PR -> Issue -> PR shows cached PR immediately without empty flash
    for (const fn of (h.elListeners.get("#panel-body:click") || [])) {
      await fn({ target: { closest: (s) => s === "[data-gh-tab]" ? { dataset: { ghTab: "issues" } } : null } });
    }
    await h.flushMicro(12);
    assert(h.getEl("#panel-body").innerHTML.includes("Issue Ten"));
    for (const fn of (h.elListeners.get("#panel-body:click") || [])) {
      await fn({ target: { closest: (s) => s === "[data-gh-tab]" ? { dataset: { ghTab: "pulls" } } : null } });
    }
    assert(h.getEl("#panel-body").innerHTML.includes("Beta PR") && !h.getEl("#panel-body").innerHTML.includes("加载中…"),
      "Switching back to cached PR tab must render instantly without clearing items");
    assert(ghPullsCount >= 2);

    // Composer project dialog opens and prewarms /api/github/repos page 1 in background
    calls.length = 0;
    h.f.openComposerProjectDialog();
    assert(!calls.some((u) => u.startsWith("/api/github/repos?page=1")), "Prewarm should defer slightly so synchronous open stays non-blocking");
    await h.advance(80);
    assert(calls.some((u) => u.startsWith("/api/github/repos?page=1")), "Opening composer project picker must prewarm /api/github/repos page 1 in background");
  }

  // 4) Sidebar pointerenter prefetch + sessionStorage thread cache (eviction + reload) + single-RTT /api/file?preview=1 + LRU
  {
    const abortedSignals = [];
    const transcriptCalls = [];
    const extSessions = [
      { id: "x1", kind: "codex", machine: "mac", session: "s-slow", cwd: "/a", live: true },
      { id: "x2", kind: "codex", machine: "mac", session: "s-fast", cwd: "/b", live: true },
    ];
    const h = createPerfHarness({
      fetchImpl: (u, init, jsonRes) => {
        if (u.startsWith("/api/external")) {
          return jsonRes(200, { sessions: extSessions });
        }
        if (u.startsWith("/api/state")) {
          return jsonRes(200, { ok: true, machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true }], projects: [], agents: [], shells: [], session_meta: {} });
        }
        if (u.startsWith("/api/transcript?")) {
          transcriptCalls.push({ url: u, signal: init?.signal });
          init?.signal?.addEventListener?.("abort", () => abortedSignals.push(u));
          if (u.includes("s-slow")) {
            return new Promise((_resolve, reject) => {
              init?.signal?.addEventListener?.("abort", () => reject(Object.assign(new Error("Aborted"), { name: "AbortError" })));
            });
          }
          return jsonRes(200, { messages: [{ kind: "user", text: "预取问" }, { kind: "assistant", text: "预取答" }] });
        }
        return null;
      },
    });
    await h.flushMicro(10);
    h.f.setLocalState({ ok: true, machines: [{ id: "mac", name: "Mac", os: "darwin/arm64", online: true }], projects: [], agents: [], shells: [], session_meta: {} });
    h.f.setExtForTest(extSessions);
    const enterHandlers = h.elListeners.get(".side-scroll:pointerenter") || [];
    const linkOf = (href) => ({ getAttribute: (k) => k === "href" ? href : null, closest: (s) => s.includes("a.item") ? linkOf(href) : null });
    const l1 = linkOf("#/x/x1");
    const l2 = linkOf("#/x/x2");
    for (const fn of enterHandlers) fn({ pointerType: "mouse", target: l1 });
    await h.advance(50);
    assert.equal(transcriptCalls.length, 0, "Sidebar hover prefetch must debounce 120ms");
    await h.advance(80);
    assert.equal(transcriptCalls.length, 1);
    for (const fn of enterHandlers) fn({ pointerType: "mouse", target: l2 });
    await h.advance(130);
    assert.equal(abortedSignals.length, 1, "Moving hover to another session must abort in-flight prefetch request");
    assert(h.f.threadCache.has("x:x2"), "Completed hover prefetch must populate threadCache");

    // sessionStorage stores max 6 recent threads & max 30 msgs, survives QuotaExceededError, restores on new boot
    const hQuota = createPerfHarness({ quotaFailOnceAt: 1 });
    for (let i = 1; i <= 8; i++) {
      const msgs = Array.from({ length: 40 }, (_, k) => ({ kind: k % 2 ? "assistant" : "user", text: `s${i}-m${k}` }));
      hQuota.f.keepThread(`x:s${i}`, msgs);
    }
    const saved = JSON.parse(hQuota.ss.get("collie.threadCache.v1") || "null");
    assert(saved && saved.items.length === 6, `Expected 6 persisted sessions in sessionStorage, got ${saved?.items?.length}`);
    assert.equal(saved.items.at(-1)[0], "x:s8");
    assert.equal(saved.items.at(-1)[1].length, 30, "Each persisted session must keep last 30 messages");

    // Restore on fresh harness boot
    const hRestore = createPerfHarness({ initialSessionStorage: { "collie.threadCache.v1": hQuota.ss.get("collie.threadCache.v1") } });
    const elThread = hRestore.getEl("#x-thread");
    hRestore.f.primeThread(elThread, "x:s8");
    assert(elThread.innerHTML.includes("s8-m39") && !elThread.innerHTML.includes("thread-skel"),
      "Fresh boot must restore recent session messages from sessionStorage immediately");

    // Finalized 12-header /api/file?preview=1 contract (40abd45e) + fallback + LRU cache
    const makePreviewHeaders = (overrides = {}) => {
      const hdrs = {
        "x-file-kind": "text",
        "x-file-size": "11",
        "x-file-path": encodeURIComponent("/tmp/one.txt"),
        "x-file-name": "one.txt",
        "x-file-version": "v42",
        "x-file-modtime": "2026-12-30T01:02:03.123456Z",
        "x-file-mime": "text/plain; charset=utf-8",
        "x-file-binary": "0",
        "x-file-truncated": "0",
        "x-file-offset": "0",
        "x-file-length": "11",
        "x-file-slices": "1",
        ...overrides,
      };
      return { get: (k) => hdrs[String(k || "").toLowerCase()] ?? "" };
    };
    const fileCalls = [];
    let legacyMode = ""; // "", "empty", "3hdr"
    const imgBytes = new Uint8Array([137, 80, 78, 71]);
    const pdfBytes = new Uint8Array([37, 80, 68, 70, 45]);
    const mdBody = "# 标题\n012345678";
    const mdByteLen = Buffer.byteLength(mdBody, "utf8");
    const hFile = createPerfHarness({
      fetchImpl: (u) => {
        if (!u.startsWith("/api/file?")) return null;
        fileCalls.push(u);
        const q = new URL(u, "https://127.0.0.1").searchParams;
        const p = q.get("path") || "";
        if (q.get("preview") === "1" && !legacyMode) {
          if (p === "/tmp/one.txt") {
            return {
              ok: true, status: 200,
              headers: makePreviewHeaders(),
              blob: async () => new Blob(["hello world"]),
            };
          }
          if (p === "/tmp/报告.md") {
            return {
              ok: true, status: 200,
              headers: makePreviewHeaders({
                "x-file-kind": "markdown",
                "x-file-size": "102400",
                "x-file-path": encodeURIComponent("/tmp/报告.md"),
                "x-file-name": encodeURIComponent("报告.md"),
                "x-file-version": "md-v7",
                "x-file-mime": "text/markdown; charset=utf-8",
                "x-file-binary": "0",
                "x-file-truncated": "1",
                "x-file-offset": "0",
                "x-file-length": String(mdByteLen),
                "x-file-slices": "1",
              }),
              blob: async () => new Blob([mdBody]),
            };
          }
          if (p === "/tmp/clip.mp4") {
            return {
              ok: true, status: 200,
              headers: makePreviewHeaders({
                "x-file-kind": "video",
                "x-file-size": "4096",
                "x-file-path": encodeURIComponent("/tmp/clip.mp4"),
                "x-file-name": "clip.mp4",
                "x-file-version": "vid-v1",
                "x-file-mime": "video/mp4",
                "x-file-binary": "1",
                "x-file-truncated": "1",
                "x-file-offset": "0",
                "x-file-length": "0",
                "x-file-slices": "1",
              }),
              blob: async () => { throw new Error("Must not read empty video preview body"); },
            };
          }
          if (p === "/tmp/disguised.txt") {
            return {
              ok: true, status: 200,
              headers: makePreviewHeaders({
                "x-file-kind": "binary",
                "x-file-size": "128",
                "x-file-path": encodeURIComponent("/tmp/disguised.txt"),
                "x-file-name": "disguised.txt",
                "x-file-version": "bin-v1",
                "x-file-mime": "application/octet-stream",
                "x-file-binary": "1",
                "x-file-truncated": "1",
                "x-file-offset": "0",
                "x-file-length": "0",
                "x-file-slices": "1",
              }),
              blob: async () => { throw new Error("Must not read empty binary preview body"); },
            };
          }
          if (p === "/tmp/shot.png") {
            return {
              ok: true, status: 200,
              headers: makePreviewHeaders({
                "x-file-kind": "image",
                "x-file-size": String(imgBytes.length),
                "x-file-path": encodeURIComponent("/tmp/shot.png"),
                "x-file-name": "shot.png",
                "x-file-version": "img-v1",
                "x-file-mime": "image/png",
                "x-file-binary": "1",
                "x-file-truncated": "1",
                "x-file-offset": "0",
                "x-file-length": "0",
                "x-file-slices": "1",
              }),
              blob: async () => { throw new Error("Must not read empty image preview body"); },
            };
          }
          if (p === "/tmp/paper.pdf") {
            return {
              ok: true, status: 200,
              headers: makePreviewHeaders({
                "x-file-kind": "pdf",
                "x-file-size": String(pdfBytes.length),
                "x-file-path": encodeURIComponent("/tmp/paper.pdf"),
                "x-file-name": "paper.pdf",
                "x-file-version": "pdf-v1",
                "x-file-mime": "application/pdf",
                "x-file-binary": "1",
                "x-file-truncated": "1",
                "x-file-offset": "0",
                "x-file-length": "0",
                "x-file-slices": "1",
              }),
              blob: async () => { throw new Error("Must not read empty pdf preview body"); },
            };
          }
        }
        if (q.get("as") === "image" && p === "/tmp/shot.png") {
          return {
            ok: true, status: 200,
            headers: { get: (k) => k.toLowerCase() === "x-file-kind" ? "image" : "" },
            blob: async () => new Blob([imgBytes], { type: "image/png" }),
          };
        }
        if (q.get("as") === "pdf" && p === "/tmp/paper.pdf") {
          return {
            ok: true, status: 200,
            headers: { get: (k) => k.toLowerCase() === "x-file-kind" ? "pdf" : "" },
            blob: async () => new Blob([pdfBytes], { type: "application/pdf" }),
          };
        }
        if (q.get("preview") === "1" && legacyMode === "3hdr") {
          return {
            ok: true, status: 200,
            headers: {
              get: (k) => ({
                "x-file-kind": "text",
                "x-file-size": "11",
                "x-file-path": encodeURIComponent(p),
              })[String(k || "").toLowerCase()] || "",
            },
            blob: async () => new Blob(["legacy 3hdr"]),
          };
        }
        if (q.get("preview") === "1" && legacyMode === "empty") {
          return { ok: true, status: 200, headers: { get: () => "" }, blob: async () => new Blob(["legacy"]) };
        }
        if (q.get("meta") === "1") {
          return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ kind: "text", size: 11, version: "v1", slices: true, path: p }) };
        }
        return { ok: true, status: 200, headers: { get: (k) => k.toLowerCase() === "x-file-kind" ? "text" : "" }, blob: async () => new Blob(["legacy body"]) };
      },
    });
    await hFile.flushMicro(10);
    hFile.f.setLocalState({ ok: true, machines: [{ id: "", name: "Hub", os: "linux/amd64", local: true, online: true }], projects: [], agents: [], shells: [], session_meta: {} });

    // parsePreviewHeaders rejects legacy 3-header response and invalid numeric headers
    assert.equal(hFile.f.parsePreviewHeaders({ headers: { get: (k) => ({ "x-file-kind": "text", "x-file-size": "11", "x-file-path": "%2Ftmp%2Fx" })[k.toLowerCase()] || "" } }, "/tmp/x", ""), null);
    assert.equal(hFile.f.parsePreviewHeaders({ headers: { get: () => "image" } }, "/tmp/x", ""), null);

    // Test A: Small text file (1 RTT, all 12 headers parsed, no as=, LRU hit)
    await hFile.f.previewFile("/tmp/one.txt", "", false);
    assert.equal(fileCalls.length, 1, "Single-RTT preview=1 with 12 headers must fetch only ONCE");
    assert(fileCalls[0].includes("preview=1") && fileCalls[0].includes("offset=0") && fileCalls[0].includes("limit=65536") && !fileCalls[0].includes("as="),
      `Expected preview=1&offset=0&limit=65536 without as=, got ${fileCalls[0]}`);
    assert(hFile.getEl("#fv-body").innerHTML.includes("hello world"));
    const metaA = hFile.f.getCurrentOpenFile()?.meta;
    assert.equal(metaA.kind, "text");
    assert.equal(metaA.size, 11);
    assert.equal(metaA.name, "one.txt");
    assert.equal(metaA.version, "v42");
    assert.equal(metaA.modTime, "2026-12-30T01:02:03.123456Z");
    assert.equal(metaA.mime, "text/plain; charset=utf-8");
    assert.equal(metaA.binary, false);
    assert.equal(metaA.truncated, false);
    assert.equal(metaA.offset, 0);
    assert.equal(metaA.length, 11);
    assert.equal(metaA.slices, true);
    await hFile.f.previewFile("/tmp/one.txt", "", false);
    assert.equal(fileCalls.length, 1, "Repeat preview must hit frontend short LRU cache with 0 requests");

    // Test B: Truncated UTF-8 markdown (decoded X-File-Name, truncated=true, prepended slice toolbar)
    fileCalls.length = 0;
    await hFile.f.previewFile("/tmp/报告.md", "", false);
    assert.equal(fileCalls.length, 1, "Truncated markdown preview must fetch only ONCE");
    assert.equal(hFile.getEl("#fv-name").textContent, "报告.md");
    const metaB = hFile.f.getCurrentOpenFile()?.meta;
    assert.equal(metaB.truncated, true);
    assert.equal(metaB.offset, 0);
    assert.equal(metaB.length, mdByteLen);
    assert.equal(metaB.mime, "text/markdown; charset=utf-8");
    assert(hFile.getEl("#fv-body").prepended.some((n) => String(n.innerHTML || "").includes(`1–${mdByteLen} / 102400 B`)),
      "Truncated markdown preview must prepend slice toolbar using X-File-Offset/X-File-Length");

    // Test C: Non-previewable binary/video empty-body responses (1 RTT, no meta=1, no blob read)
    for (const binPath of ["/tmp/clip.mp4", "/tmp/disguised.txt"]) {
      fileCalls.length = 0;
      await hFile.f.previewFile(binPath, "", false);
      assert.equal(fileCalls.length, 1, `${binPath} preview=1 must complete in 1 RTT without meta=1 or body follow-up`);
      assert(!fileCalls.some((u) => u.includes("meta=1")));
      assert(hFile.getEl("#fv-body").innerHTML.includes("fv-binary-card"), `${binPath} must render binary/video card`);
      await hFile.f.previewFile(binPath, "", false);
      assert.equal(fileCalls.length, 1, `${binPath} repeat preview must hit LRU cache with 0 requests`);
    }

    // Test D: Media (image & pdf) under 40abd45e (empty preview=1 body -> skip meta=1, fetch as=image/as=pdf with version, LRU hit)
    fileCalls.length = 0;
    await hFile.f.openImageModal("/tmp/shot.png", null, "");
    assert.equal(fileCalls.length, 2, "Image lightbox under 40abd45e must make 2 requests (preview=1 + as=image) with zero meta=1");
    assert(!fileCalls.some((u) => u.includes("meta=1")), "Image lightbox must skip meta=1 when preview=1 returns 12 headers");
    assert(fileCalls[0].includes("preview=1") && !fileCalls[0].includes("as="));
    assert(fileCalls[1].includes("as=image") && fileCalls[1].includes("version=img-v1"));
    assert.equal(hFile.getEl("#ilb-img").hidden, false);
    assert.equal(hFile.getEl("#ilb-name").textContent, "shot.png");
    await hFile.f.openImageModal("/tmp/shot.png", null, "");
    assert.equal(fileCalls.length, 2, "Repeat image lightbox open must hit frontend short LRU cache with 0 requests");

    fileCalls.length = 0;
    await hFile.f.previewFile("/tmp/paper.pdf", "", false);
    assert.equal(fileCalls.length, 2, "PDF preview under 40abd45e must make 2 requests (preview=1 + as=pdf) with zero meta=1");
    assert(!fileCalls.some((u) => u.includes("meta=1")), "PDF preview must skip meta=1 when preview=1 returns 12 headers");
    assert(fileCalls[0].includes("preview=1") && !fileCalls[0].includes("as="));
    assert(fileCalls[1].includes("as=pdf") && fileCalls[1].includes("version=pdf-v1"));
    assert(hFile.getEl("#fv-body").innerHTML.includes('class="fv-pdf"'));
    await hFile.f.previewFile("/tmp/paper.pdf", "", false);
    assert.equal(fileCalls.length, 2, "Repeat PDF preview must hit frontend short LRU cache with 0 requests");

    // Test E: Legacy fallback (empty headers and legacy 3-header response without X-File-Version/X-File-Binary)
    for (const [mode, path] of [["empty", "/tmp/old-empty.txt"], ["3hdr", "/tmp/old-3hdr.txt"]]) {
      fileCalls.length = 0;
      legacyMode = mode;
      await hFile.f.previewFile(path, "", false);
      assert(fileCalls.some((u) => u.includes("preview=1")) && fileCalls.some((u) => u.includes("meta=1")),
        `Legacy mode ${mode} must fall back to meta=1 + body flow`);
      assert(hFile.getEl("#fv-body").innerHTML.includes("legacy body"));
    }
  }
}

async function runCLIUpdatesTests() {
  const els = new Map();
  const elListeners = new Map();
  const makeEl = (id = "") => {
    let html = "";
    let htmlWrites = 0;
    const el = {
      id, hidden: true, value: "", textContent: "", title: "", href: "", open: false, disabled: false,
      dataset: {}, style: { setProperty() {} },
      classList: { add() {}, remove() {}, toggle() {}, contains() { return false; } },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 260,
      selectedOptions: [],
      get innerHTML() { return html; },
      set innerHTML(v) { html = String(v); htmlWrites++; },
      get _htmlWrites() { return htmlWrites; },
      resetHtmlWrites() { htmlWrites = 0; },
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!elListeners.has(k)) elListeners.set(k, []);
        elListeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, focus() {}, select() {}, click() {}, scrollTo() {},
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
  const getEl = (s) => {
    if (!els.has(s)) els.set(s, makeEl(s));
    return els.get(s);
  };
  const settingsFormEl = getEl("#settings-form");
  for (const name of ["router_kind", "router_model", "router_effort", "worker_kind", "worker_model", "worker_effort", "router_args", "worker_cwd", "rotate_pct", "dream_at", "notify_lark", "notify_level", "notify_webhook"]) {
    settingsFormEl[name] = makeEl(name);
  }
  settingsFormEl.router_kind.value = "codex";
  settingsFormEl.worker_kind.value = "codex";

  const cliCheckCalls = [];
  const cliApplyCalls = [];
  const cliApplyAllCalls = [];
  const cliGetCalls = [];
  let applyAllRespStatus = null;
  let cliSnap = {
    ok: true,
    checked_at: 1800000000000,
    ttl_seconds: 21600,
    refreshing: false,
    auto_upgrade: false,
    outdated_count: 2,
    outdated: [
      { machine: "", machine_name: "Hub", kind: "codex", current: "0.177.3", latest: "0.180.0", source: "npm" },
      { machine: "", machine_name: "Hub", kind: "agy", current: "1.5.30", latest: "1.6.4", source: "peer", peer_name: "WinPC" },
    ],
    upstream: {
      codex: { kind: "codex", latest: "0.180.0", source: "npm" },
      agy: { kind: "agy", latest: "1.6.4", source: "peer", peer_machine: "win1", peer_name: "WinPC" },
      claude: { kind: "claude", latest: "2.1.358", source: "npm" },
    },
    machines: [
      {
        id: "", name: "Hub", local: true, online: true, os: "linux/amd64", status: "ok", probed_at: 1800000000000,
        items: {
          codex: {
            kind: "codex", installed: true, version: "0.177.3", latest: "0.180.0", latest_source: "npm",
            has_update: true, install_type: "launcher_wrapper", can_auto_upgrade: false,
            upgrade_reason: "检测到自定义启动脚本封装", recommended_cmd: "npm i -g @openai/codex@latest",
          },
          agy: {
            kind: "agy", installed: true, version: "1.5.30", latest: "1.6.4", latest_source: "peer", latest_peer: "WinPC",
            has_update: true, install_type: "agy_self", can_auto_upgrade: true, is_router: true, recommended_cmd: "agy update",
          },
        },
      },
      {
        id: "win1", name: "WinPC", local: false, online: true, os: "windows/amd64", status: "ok", probed_at: 1800000000000,
        items: {
          agy: {
            kind: "agy", installed: true, version: "1.6.4", has_update: false, install_type: "agy_self", can_auto_upgrade: true, recommended_cmd: "agy update",
          },
          claude: {
            kind: "claude", installed: true, version: "2.1.350", latest: "2.1.358", latest_source: "npm",
            has_update: true, install_type: "npm_global", can_auto_upgrade: true, recommended_cmd: "npm i -g @anthropic-ai/claude-code@latest",
          },
        },
      },
      {
        id: "legacy1", name: "OldNode", local: false, online: true, os: "linux/amd64", status: "unsupported", items: {},
      },
    ],
  };

  let confirmPrompts = [];
  let settingsPostCalls = [];
  let cliAutoUpgradeSetting = false;
  let nowMs = 1800000000000;
  const ctx = {
    console,
    Date: class extends Date { static now() { return nowMs; } },
    setTimeout: (fn) => { Promise.resolve().then(fn); return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame() {},
    confirm: (msg) => { confirmPrompts.push(String(msg)); return true; },
    URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, crypto: globalThis.crypto, CSS: { escape: (s) => s },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Win32", clipboard: { writeText: async () => {} } },
    localStorage: { getItem: (k) => (k === "collie.settingsTab" ? JSON.stringify("collie") : null), setItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: {
      href: "https://101.200.80.58/#/collie",
      origin: "https://101.200.80.58",
      pathname: "/", search: "", hash: "#/collie", hostname: "101.200.80.58", protocol: "https:",
      replace(h) { this.hash = h; }, reload() {},
    },
    history: { replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      constructor() { this.readyState = 1; }
      addEventListener() {}
      close() { this.readyState = 2; }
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
    fetch: async (u, init = {}) => {
      const url = String(u);
      const ok = (body) => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => body });
      if (url.includes("/api/cli/updates/check")) {
        cliCheckCalls.push(url);
        return ok(cliSnap);
      }
      if (url.includes("/api/cli/updates/apply-all")) {
        const parsed = JSON.parse(init.body || "{}");
        cliApplyAllCalls.push(parsed);
        const nextSnap = applyAllRespStatus || {
          ...cliSnap,
          outdated_count: 1,
          outdated: [{ machine: "", machine_name: "Hub", kind: "codex", current: "0.177.3", latest: "0.180.0", source: "npm" }],
          machines: cliSnap.machines.map((m) => ({
            ...m,
            items: Object.fromEntries(Object.entries(m.items || {}).map(([k, v]) => (
              v.can_auto_upgrade && v.has_update
                ? [k, { ...v, version: v.latest || v.version, has_update: false }]
                : [k, v]
            ))),
          })),
        };
        cliSnap = nextSnap;
        return ok({
          ok: true,
          total: 2,
          upgraded: [{ machine: "", machine_name: "Hub", kind: "agy", status: "upgraded", from: "1.5.30", to: "1.6.4", changed: true }],
          skipped: [{ machine: "win1", machine_name: "WinPC", kind: "claude", status: "skipped_busy", reason: "活跃任务" }],
          failed: [],
          results: [
            { machine: "", machine_name: "Hub", kind: "agy", status: "upgraded", from: "1.5.30", to: "1.6.4", changed: true },
            { machine: "win1", machine_name: "WinPC", kind: "claude", status: "skipped_busy", reason: "活跃任务" },
          ],
          counts: { upgraded: 1, skipped: 1, failed: 0 },
          status: nextSnap,
        });
      }
      if (url.includes("/api/cli/updates/apply")) {
        const parsed = JSON.parse(init.body || "{}");
        cliApplyCalls.push(parsed);
        return ok({ ok: true, machine: parsed.machine, kind: parsed.kind, from: "1.5.30", to: "1.6.4", changed: true, status: cliSnap });
      }
      if (url.includes("/api/cli/updates")) {
        cliGetCalls.push(url);
        return ok(cliSnap);
      }
      if (url.includes("/api/version")) {
        return ok({ policy: "notify", version: "v0.3.0", latest: "v0.3.1", has_update: true, outdated: ["Hub"] });
      }
      if (url.includes("/api/devices")) {
        return ok({
          hub: { name: "Hub", os: "linux/amd64", home: "/root", version: "v0.3.0", agents: ["codex", "agy"] },
          devices: [
            { id: "win1", name: "WinPC", kind: "machine", online: true, os: "windows/amd64", home: "C:\\Users\\wlc", version: "v0.3.1", agents: ["agy", "claude"] },
            { id: "legacy1", name: "OldNode", kind: "machine", online: true, os: "linux/amd64", home: "/home/u", version: "v0.2.9", agents: ["codex"] },
          ],
          addresses: ["https://101.200.80.58"],
          latest: "v0.3.1",
        });
      }
      if (url.includes("/api/pair/new")) {
        return ok({ code: "ABCD1234", expires: new Date(nowMs + 180000).toISOString() });
      }
      if (url.includes("/api/super/settings")) {
        if (init.method === "POST" || init.body) {
          const parsed = JSON.parse(init.body || "{}");
          settingsPostCalls.push(parsed);
          if (typeof parsed?.settings?.cli_auto_upgrade === "boolean") {
            cliAutoUpgradeSetting = parsed.settings.cli_auto_upgrade;
            cliSnap = { ...cliSnap, auto_upgrade: cliAutoUpgradeSetting };
          }
        }
        return ok({
          settings: {
            router_kind: "agy", router_machine: "hub", worker_kind: "codex", worker_cwd: "~", notify_level: "normal",
            roles: [], workflow: { mode: "fast", steps: { plan_first: "fast", split_roles: "fast", full_test: "fast", release_smoke: "fast", chrome_qa: "fast" } },
            update_policy: "notify", update_repo: "", cli_auto_upgrade: cliAutoUpgradeSetting,
          },
          policies: [], router_dir: "~/.collie/router",
        });
      }
      if (url.includes("/api/github/status")) return ok({ configured: false, ok: false });
      if (url.includes("/api/super/lark")) return ok({ ready: false, problem: "not logged in" });
      if (url.includes("/api/super")) return ok({ router: { alive: true, status: "idle", kind: "agy", machine: "" }, entries: [], workers: [], pending: [] });
      return ok({ ok: true, machines: [{ id: "", name: "Hub", os: "linux/amd64", local: true, online: true, agents: ["codex", "agy"] }], agents: [], shells: [], projects: [], sessions: [], hubs: [], session_meta: {} });
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "applyUpdateIndicators, loadDevices, openPanel, checkCLIUpdatesNow, setViewForTest: (v) => { view = v; }"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 60));

  // 1) Merged sidebar indicator on #update-note and #nav-devices (Collie + CLI updates)
  const note = getEl("#update-note");
  const navDev = getEl("#nav-devices");
  assert.equal(note.hidden, false, "Sidebar #update-note must show when Collie or CLI updates exist");
  assert(note.title.includes("Collie v0.3.1") && note.title.includes("智能体 CLI 有 2 项可更新") && note.title.includes("peer"),
    `Merged #update-note title must include both Collie and CLI peer updates, got: ${note.title}`);
  assert.equal(navDev.title, note.title, "#nav-devices tooltip must match merged update summary");

  // policy=off with 0 CLI updates stays hidden
  ctx.fixture.applyUpdateIndicators({ policy: "off", has_update: true, latest: "v0.3.1", outdated: ["Hub"] }, { ok: true, outdated: [], machines: [] });
  assert.equal(note.hidden, true, "Sidebar #update-note must stay hidden when policy=off and no CLI updates");

  // 2) #/devices rendering, launcher copy-only degradation, peer badge, legacy graceful fallback, devSig anti-flicker
  ctx.fixture.setViewForTest("devices");
  const devBody = getEl("#devices-body");
  devBody.resetHtmlWrites();
  await ctx.fixture.loadDevices();
  const devHTML = devBody.innerHTML;
  assert.equal(devBody._htmlWrites, 1, "Initial loadDevices must render #devices-body once");
  assert(devHTML.includes('id="cli-updates-check-btn"') && devHTML.includes("检查 CLI 更新"), "#/devices header must include CLI check button");
  assert(devHTML.includes('id="dev-cli-auto-toggle"') && devHTML.includes('aria-checked="false"') && devHTML.includes('title="空闲时自动升级支持一键更新的智能体 CLI，含 Antigravity 定时检查"'),
    "#/devices header must include compact 自动升级 toggle beside 检查 CLI 更新 with tooltip");
  assert(devHTML.includes('id="cli-updates-apply-all-btn"') && devHTML.includes("全部升级 (2)"), "#/devices header must include 全部升级 (2) beside 检查 CLI 更新");
  assert(devHTML.includes("0.177.3 → 0.180.0") && devHTML.includes("复制命令"), "Outdated launcher codex must show old → new and copyable command");
  assert(!devHTML.includes('data-cli-upgrade="codex"'), "Custom launcher wrapper codex must NOT expose auto-upgrade button");
  assert(devHTML.includes("1.5.30 → 1.6.4") && devHTML.includes('data-cli-upgrade="agy"') && devHTML.includes(">升级</button>"), "Outdated writable agy must show old → new and 升级 button");
  assert(devHTML.includes('class="cli-icon-btn"') && devHTML.includes('title="Antigravity 无远端版本列表，点击空闲时手动执行 agy update 检查"'),
    "Up-to-date agy must render quiet borderless check icon with explanatory tooltip");
  assert(!devHTML.includes(">更新</button>"), "Up-to-date agy must NOT render 更新 text button");
  assert(devHTML.includes("来源：peer WinPC"), "Peer-sourced agy update must indicate peer source");
  assert(devHTML.includes("OldNode") && devHTML.includes("Codex"), "Legacy unsupported node must still render cleanly without crashing");

  // Unchanged 5s poll must NOT rewrite #devices-body.innerHTML (QR anti-flicker)
  nowMs += 5000;
  await ctx.fixture.loadDevices();
  assert.equal(devBody._htmlWrites, 1, "Unchanged 5s poll with CLI update state must NOT rewrite #devices-body.innerHTML");

  // 2b) Click #dev-cli-auto-toggle -> POST /api/super/settings { cli_auto_upgrade: true }
  settingsPostCalls = [];
  for (const fn of (elListeners.get("#devices-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "button" ? { dataset: { cliAutoToggle: "" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(settingsPostCalls.length, 1, "Clicking #dev-cli-auto-toggle must POST /api/super/settings");
  assert.equal(settingsPostCalls[0]?.settings?.cli_auto_upgrade, true, "Toggling on from devices page must send cli_auto_upgrade: true");
  assert(devBody.innerHTML.includes('id="dev-cli-auto-toggle" role="switch" aria-checked="true"'),
    "Devices page toggle must reflect aria-checked=true after enabling");

  // 3) Click check CLI updates button -> POST /api/cli/updates/check
  for (const fn of (elListeners.get("#devices-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "button" ? { dataset: { cliCheck: "" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(cliCheckCalls.length, 1, "Clicking 检查 CLI 更新 must POST /api/cli/updates/check");

  // 4) Click upgrade on router engine agy -> prompts secondary warning and sends confirm_router=true
  confirmPrompts = [];
  for (const fn of (elListeners.get("#devices-body:click") || [])) {
    await fn({
      target: {
        closest: (s) => s === "button" ? {
          dataset: { cliUpgrade: "agy", machine: "", machineName: "Hub", isRouter: "1", from: "1.5.30", to: "1.6.4" },
        } : null,
      },
    });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(cliApplyCalls.length, 1, "Clicking agy upgrade must POST /api/cli/updates/apply");
  assert.equal(cliApplyCalls[0].confirm_router, true, "Router engine upgrade must send confirm_router=true after confirmation");
  assert(confirmPrompts.some((m) => m.includes("主脑")), "Router engine confirmation must warn about brief router interruption");

  // 5) #/settings summary strip reuses CLI update cache below #auto-update-sec
  ctx.fixture.setViewForTest("settings");
  ctx.fixture.openPanel("settings");
  await new Promise((r) => setTimeout(r, 50));
  const panelHTML = getEl("#panel-body").innerHTML;
  const autoIdx = panelHTML.indexOf('id="auto-update-sec"');
  const cliIdx = panelHTML.indexOf('id="cli-updates-summary"');
  assert(autoIdx >= 0 && cliIdx > autoIdx, "Settings must render #cli-updates-summary directly below #auto-update-sec");
  assert(panelHTML.includes("智能体 CLI 版本") && panelHTML.includes("2 项可更新") && panelHTML.includes('href="#/devices"'),
    "Settings CLI summary must display status and link to #/devices");
  assert(panelHTML.includes('id="cli-upd-sum-apply-all"') && panelHTML.includes("全部升级 (2)"),
    "Settings CLI summary must render #cli-upd-sum-apply-all when auto-upgradable items exist");
  assert(panelHTML.includes('id="set-cli-auto-toggle"') && panelHTML.includes('aria-checked="true"'),
    "Settings CLI summary must sync #set-cli-auto-toggle to aria-checked=true");
  settingsPostCalls = [];
  for (const fn of (elListeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-cli-auto-toggle]" ? { dataset: { cliAutoToggle: "" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(settingsPostCalls.length, 1, "Clicking #set-cli-auto-toggle must POST /api/super/settings");
  assert.equal(settingsPostCalls[0]?.settings?.cli_auto_upgrade, false, "Toggling off from settings page must send cli_auto_upgrade: false");
  for (const fn of (elListeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-cli-set-check]" ? { dataset: { cliSetCheck: "" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(cliCheckCalls.length, 2, "Clicking 立即检查 in settings CLI summary must call /api/cli/updates/check");

  // 6) Click [data-cli-set-apply-all] on settings summary -> merged router confirm + POST /api/cli/updates/apply-all
  confirmPrompts = [];
  for (const fn of (elListeners.get("#panel-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "[data-cli-set-apply-all]" ? { dataset: { cliSetApplyAll: "" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(cliApplyAllCalls.length, 1, "Clicking #cli-upd-sum-apply-all must POST /api/cli/updates/apply-all");
  assert.equal(cliApplyAllCalls[0].confirm_router, true, "Merged apply-all confirmation must send confirm_router=true when router engine is included");
  assert(confirmPrompts.length === 1 && confirmPrompts[0].includes("主脑"), "Apply-all must prompt once with router warning");
  assert(!getEl("#cli-updates-summary").innerHTML.includes('id="cli-upd-sum-apply-all"'),
    "Settings CLI summary must hide apply-all button once 0 auto-upgradable items remain");

  // 7) Devices page also hides #cli-updates-apply-all-btn once 0 auto-upgradable remain, and triggers apply-all when clicked
  ctx.fixture.setViewForTest("devices");
  await ctx.fixture.loadDevices();
  assert(!getEl("#devices-body").innerHTML.includes('id="cli-updates-apply-all-btn"'),
    "Devices header must hide 全部升级 button once 0 auto-upgradable items remain");
  cliSnap = {
    ...cliSnap,
    outdated_count: 1,
    outdated: [{ machine: "win1", machine_name: "WinPC", kind: "claude", current: "2.1.350", latest: "2.1.358", source: "npm" }],
    machines: cliSnap.machines.map((m) => m.id === "win1" ? {
      ...m,
      items: { ...m.items, claude: { ...m.items.claude, version: "2.1.350", latest: "2.1.358", has_update: true, can_auto_upgrade: true } },
    } : m),
  };
  await ctx.fixture.loadDevices();
  assert(getEl("#devices-body").innerHTML.includes('id="cli-updates-apply-all-btn"') && getEl("#devices-body").innerHTML.includes("全部升级 (1)"),
    "Devices header must show 全部升级 (1) for non-router upgradable item");
  confirmPrompts = [];
  for (const fn of (elListeners.get("#devices-body:click") || [])) {
    await fn({ target: { closest: (s) => s === "button" ? { dataset: { cliApplyAll: "" } } : null } });
  }
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(cliApplyAllCalls.length, 2, "Clicking data-cli-apply-all on #/devices must POST /api/cli/updates/apply-all");
  assert.equal(cliApplyAllCalls[1].confirm_router, false, "Non-router apply-all must send confirm_router=false");
  assert(!getEl("#devices-body").innerHTML.includes('id="cli-updates-apply-all-btn"'),
    "Devices header must hide 全部升级 button after refresh clears upgradable items");
}

async function runSmartListAndNestedMdTests() {
  const convCss = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  const lbCss = fs.readFileSync("web/css/05-artifacts-reader-lightbox.css", "utf8");
  for (const want of [
    "ul:not([class]) { list-style-type: disc; }",
    ":is(ul, ol):not([class]) ul:not([class]) { list-style-type: circle; }",
    ":is(ul, ol):not([class]) :is(ul, ol):not([class]) ul:not([class]) { list-style-type: square; }",
    "ol:not([class]) { list-style-type: decimal; }",
    ":is(ul, ol):not([class]) ol:not([class]) { list-style-type: lower-alpha; }",
    ":is(ul, ol):not([class]) :is(ul, ol):not([class]) ol:not([class]) { list-style-type: lower-roman; padding-left: 1.55em; }",
    "ul.md-task-list",
    'li.md-task-item[data-depth="1"]',
    'li.md-task-item[data-depth="2"]',
  ]) {
    assert(convCss.includes(want), `01-conversation-composer.css missing list rule: ${want}`);
  }
  assert(
    lbCss.includes(".msg.assistant ul:not([class])") && lbCss.includes(".msg.assistant ol:not([class])"),
    "05-artifacts-reader-lightbox.css mobile scale list rules must use :not([class])"
  );

  const els = new Map();
  const elListeners = new Map();
  let activeEl = null;
  const ssMap = new Map();
  const lsMap = new Map();
  const execCalls = [];
  let allowExec = true;

  const makeEl = (id = "") => {
    const el = {
      id, hidden: false, disabled: false, value: "", selectionStart: 0, selectionEnd: 0,
      textContent: "", innerHTML: "", title: "", href: "", open: false, type: "button",
      dataset: {}, style: { setProperty() {} },
      classList: {
        _s: new Set(),
        add(...cs) { cs.forEach((c) => c && this._s.add(c)); },
        remove(...cs) { cs.forEach((c) => this._s.delete(c)); },
        toggle(c, f) { const on = f === undefined ? !this._s.has(c) : Boolean(f); if (on) this._s.add(c); else this._s.delete(c); return on; },
        contains(c) { return this._s.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 40, clientHeight: 40, offsetWidth: 400, clientWidth: 400,
      selectedOptions: [],
      addEventListener(ev, fn) {
        const k = `${id}:${ev}`;
        if (!elListeners.has(k)) elListeners.set(k, []);
        elListeners.get(k).push(fn);
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute() {}, removeAttribute() {}, click() {}, scrollTo() {},
      focus() { activeEl = el; },
      blur() { if (activeEl === el) activeEl = null; },
      setSelectionRange(s, e) { el.selectionStart = s; el.selectionEnd = e; },
      setRangeText(rep, s, e) {
        const v = String(el.value || "");
        el.value = v.slice(0, s) + String(rep) + v.slice(e);
        el.selectionStart = el.selectionEnd = s + String(rep).length;
      },
      getBoundingClientRect: () => ({ left: 0, top: 0, right: 400, bottom: 40, width: 400, height: 40 }),
      querySelector(s) {
        if (id === "#super-composer" && s === "textarea") return getEl("#super-input");
        if (id === "#super-composer" && s === ".send") return getEl("#super-send");
        if (id === "#super-composer" && s === ".files") return getEl("#super-files");
        return getEl(s);
      },
      querySelectorAll: () => [],
      closest: () => null,
      showModal() { this.open = true; },
      close() { this.open = false; },
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (sel) => {
    if (!els.has(sel)) els.set(sel, makeEl(sel));
    return els.get(sel);
  };
  const superForm = getEl("#super-composer");
  const superInput = getEl("#super-input");
  superForm.id = "super-composer";
  superInput.id = "super-input";

  const ctx = {
    console, URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, CSS: { escape: (s) => s }, Date, Math, JSON, Set, Map, WeakMap, RegExp, Error, Promise, Array, Object, Number, String, Boolean,
    setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {},
    requestAnimationFrame: (fn) => fn(), cancelAnimationFrame() {},
    crypto: globalThis.crypto || { getRandomValues: (a) => a.fill(1) },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Linux" },
    localStorage: {
      getItem: (k) => (lsMap.has(k) ? lsMap.get(k) : null),
      setItem: (k, v) => lsMap.set(k, String(v)),
      removeItem: (k) => lsMap.delete(k),
    },
    sessionStorage: {
      getItem: (k) => (ssMap.has(k) ? ssMap.get(k) : null),
      setItem: (k, v) => ssMap.set(k, String(v)),
      removeItem: (k) => ssMap.delete(k),
    },
    location: { href: "http://hub/#/collie", origin: "http://hub", pathname: "/", search: "", hash: "#/collie", hostname: "hub", protocol: "http:", replace() {}, reload() {} },
    history: { state: null, replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { static CONNECTING = 0; static OPEN = 1; static CLOSED = 2; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"),
      get activeElement() { return activeEl; },
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener() {},
      dispatchEvent() {},
      execCommand(cmd, _ui, val) {
        execCalls.push({ cmd, val });
        if (!allowExec || cmd !== "insertText") return false;
        superInput.setRangeText(val, superInput.selectionStart, superInput.selectionEnd);
        return true;
      },
    },
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, agents: [], shells: [], projects: [], results: [], session_meta: {}, entries: [], workers: [], pending: [], machines: [], sessions: [], hubs: [], models: [], efforts: [] }) }),
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "mdRender, bindComposer, handleComposerSmartListKeydown, store, setRoleMentionOpen(on) { roleMentionState.open = on; }"), ctx, { filename: "web/app.js" });

  const { mdRender, bindComposer, handleComposerSmartListKeydown, store, setRoleMentionOpen } = ctx.fixture;
  let sent = [];
  const testForm = makeEl("#sl-form");
  const testInput = makeEl("#sl-input");
  testForm.id = "sl-form";
  testInput.id = "sl-input";
  testForm.querySelector = (s) => (s === "textarea" ? testInput : makeEl(s));
  bindComposer(testForm, testInput, async (text) => { sent.push(text); });
  const dispatchKey = (formKey, inputEl, evExtra) => {
    const ev = {
      key: "", shiftKey: false, ctrlKey: false, metaKey: false, altKey: false, isComposing: false, keyCode: 0,
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      ...evExtra,
    };
    for (const fn of (elListeners.get(`${formKey}:keydown`) || [])) fn(ev);
    return ev;
  };

  // 1) sendKey="enter": plain Enter submits, Shift+Enter continues lists / exits empty item
  store.set("sendKey", "enter");
  superInput.value = "- alpha";
  superInput.setSelectionRange(superInput.value.length, superInput.value.length);
  assert.equal(handleComposerSmartListKeydown({ key: "Enter", shiftKey: false, preventDefault() { throw new Error("must not prevent plain Enter in enter mode"); } }, superInput, superForm), false);

  execCalls.length = 0;
  allowExec = true;
  let ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true });
  assert.equal(ev.defaultPrevented, true, "Shift+Enter in enter mode must continue bullet list");
  assert.equal(superInput.value, "- alpha\n- ");
  assert.equal(superInput.selectionStart, superInput.value.length);
  assert(execCalls.length === 1 && execCalls[0].cmd === "insertText", "Should prefer execCommand('insertText') for undo stack");
  assert.equal(JSON.parse(ssMap.get("collie.superDraft") || "{}").text, "- alpha\n- ", "Smart list edit must call _syncComposerUI -> saveSuperDraft");

  // Fallback to setRangeText when execCommand returns false
  allowExec = false;
  superInput.value = "1. one\n2. two";
  superInput.setSelectionRange(6, 6);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true });
  assert.equal(ev.defaultPrevented, true);
  assert.equal(superInput.value, "1. one\n2. \n3. two", "Ordered list Enter must insert 2. and renumber subsequent item to 3.");
  assert.equal(superInput.selectionStart, 10);

  // Task list Enter always inserts unchecked box
  superInput.value = "- [x] done";
  superInput.setSelectionRange(superInput.value.length, superInput.value.length);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true });
  assert.equal(superInput.value, "- [x] done\n- [ ] ");

  // Empty indented item Shift+Enter outdents; empty top-level item clears & renumbers
  superInput.value = "1. a\n    - ";
  superInput.setSelectionRange(superInput.value.length, superInput.value.length);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true });
  assert.equal(superInput.value, "1. a\n- ");

  superInput.value = "1. a\n2. \n3. b";
  superInput.setSelectionRange(8, 8);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true });
  assert.equal(superInput.value, "1. a\n\n1. b");

  // 2) sendKey="mod": plain Enter continues list, Shift+Enter left native, Ctrl+Enter sends
  store.set("sendKey", "mod");
  superInput.value = "- item";
  superInput.setSelectionRange(superInput.value.length, superInput.value.length);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: false });
  assert.equal(ev.defaultPrevented, true);
  assert.equal(superInput.value, "- item\n- ");

  superInput.value = "- item";
  superInput.setSelectionRange(superInput.value.length, superInput.value.length);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true });
  assert.equal(ev.defaultPrevented, false, "Shift+Enter in mod mode must remain native newline");

  assert.equal(handleComposerSmartListKeydown({ key: "Enter", ctrlKey: true, preventDefault() {} }, superInput, superForm), false);

  // 3) Tab / Shift+Tab subtree indent & outdent + ordered renumbering
  superInput.value = "1. first";
  superInput.setSelectionRange(8, 8);
  ev = dispatchKey("#super-input", superInput, { key: "Tab", shiftKey: false });
  assert.equal(ev.defaultPrevented, false, "First item without preceding list item must not indent");

  superInput.value = "1. a\n2. b\n    - child\n3. c";
  superInput.setSelectionRange(9, 9);
  ev = dispatchKey("#super-input", superInput, { key: "Tab", shiftKey: false });
  assert.equal(ev.defaultPrevented, true);
  assert.equal(superInput.value, "1. a\n    1. b\n        - child\n2. c");
  assert.equal(superInput.selectionStart, 13);

  ev = dispatchKey("#super-input", superInput, { key: "Tab", shiftKey: true });
  assert.equal(ev.defaultPrevented, true);
  assert.equal(superInput.value, "1. a\n2. b\n    - child\n3. c");
  assert.equal(superInput.selectionStart, 9);

  superInput.value = "1. a";
  superInput.setSelectionRange(4, 4);
  ev = dispatchKey("#super-input", superInput, { key: "Tab", shiftKey: true });
  assert.equal(ev.defaultPrevented, false, "Shift+Tab at indent 0 must not block focus traversal");

  // 4) Backspace right after prefix: outdent if indented, strip prefix if top-level
  superInput.value = "    - sub";
  superInput.setSelectionRange(6, 6);
  ev = dispatchKey("#super-input", superInput, { key: "Backspace" });
  assert.equal(ev.defaultPrevented, true);
  assert.equal(superInput.value, "- sub");
  assert.equal(superInput.selectionStart, 2);

  superInput.value = "1. keep\n2. next";
  superInput.setSelectionRange(3, 3);
  ev = dispatchKey("#super-input", superInput, { key: "Backspace" });
  assert.equal(ev.defaultPrevented, true);
  assert.equal(superInput.value, "keep\n1. next");
  assert.equal(superInput.selectionStart, 0);

  superInput.value = "- keep";
  superInput.setSelectionRange(4, 4);
  ev = dispatchKey("#super-input", superInput, { key: "Backspace" });
  assert.equal(ev.defaultPrevented, false, "Backspace inside item text must stay native");

  // 5) IME and @role mention menu guards
  store.set("sendKey", "enter");
  superInput.value = "- guard";
  superInput.setSelectionRange(superInput.value.length, superInput.value.length);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true, isComposing: true });
  assert.equal(ev.defaultPrevented, false);
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true, keyCode: 229 });
  assert.equal(ev.defaultPrevented, false);
  superInput._composing = true;
  ev = dispatchKey("#super-input", superInput, { key: "Enter", shiftKey: true });
  assert.equal(ev.defaultPrevented, false);
  superInput._composing = false;

  setRoleMentionOpen(true);
  assert.equal(handleComposerSmartListKeydown({ key: "Tab", shiftKey: false, preventDefault() {} }, superInput, superForm), false);
  setRoleMentionOpen(false);

  // Non-super composer also gets IME guard & Enter submit
  testInput.value = "hello";
  dispatchKey("#sl-input", testInput, { key: "compositionstart" });
  for (const fn of (elListeners.get("#sl-input:compositionstart") || [])) fn({});
  assert.equal(testInput._composing, true);
  ev = dispatchKey("#sl-input", testInput, { key: "Enter" });
  assert.equal(ev.defaultPrevented, false, "IME composing must block submit on non-super composer");
  for (const fn of (elListeners.get("#sl-input:compositionend") || [])) fn({});
  assert.equal(testInput._composing, false);
  ev = dispatchKey("#sl-input", testInput, { key: "Enter" });
  assert.equal(ev.defaultPrevented, true);
  await new Promise((r) => setTimeout(r, 15));
  assert.deepEqual(sent, ["hello"]);

  // 6) mdRender multi-level & task list rendering
  const nestedMixed = mdRender("1. a\n  - b\n    1. c");
  assert.equal(nestedMixed, "<ol><li>a<ul><li>b<ol><li>c</li></ol></li></ul></li></ol>");
  const nestedUl = mdRender("- l1\n  - l2\n    - l3");
  assert.equal(nestedUl, "<ul><li>l1<ul><li>l2<ul><li>l3</li></ul></li></ul></li></ul>");
  const olStart = mdRender("2. second\n3. third");
  assert.equal(olStart, '<ol start="2"><li>second</li><li>third</li></ol>');
  const flatUl = mdRender("- x\n- y");
  assert.equal(flatUl, "<ul><li>x</li><li>y</li></ul>");

  const task4 = mdRender("- [x] root\n    - [ ] d1\n        - [x] d2");
  assert(task4.includes('class="md-task-list"') && task4.includes('is-done') && task4.includes('data-depth="1"') && task4.includes('data-depth="2"'),
    "4-space indented task list must map smoothly to depths 1 and 2: " + task4);
  assert(task4.includes('aria-label="已完成"') && task4.includes('aria-label="未完成"'));

  const task2 = mdRender("- [ ] root\n  - [x] d1\n    - [ ] d2");
  assert(task2.includes('data-depth="1"') && task2.includes('data-depth="2"'), "2-space task list must map to depths 1 and 2");

  const nestedTaskInOl = mdRender("1. parent\n    - [x] sub1\n        - [ ] sub2");
  assert(nestedTaskInOl.includes('<ol><li>parent<ul class="md-task-list">') && nestedTaskInOl.includes('data-depth="1"'),
    "Task list inside ordered list item must nest cleanly: " + nestedTaskInOl);
}

async function runPendingImageLightboxPreviewTests() {
  const convCss = fs.readFileSync("web/css/01-conversation-composer.css", "utf8");
  const overlayCss = fs.readFileSync("web/css/02-panels-overlays.css", "utf8");
  for (const want of [
    ".file[data-fi-preview]:not(.err):hover",
    ".file[data-fi-preview] > img.fi-thumb",
    ".file button[data-rm]::after",
    "prefers-reduced-motion: reduce",
  ]) {
    assert(convCss.includes(want), `01-conversation-composer.css missing preview rule: ${want}`);
  }
  assert(overlayCss.includes("#ilb-img.is-svg:not(.zoomed)"), "02-panels-overlays.css missing #ilb-img.is-svg sizing rule");

  const els = new Map();
  const elListeners = new Map();
  const docListeners = new Map();
  const createdUrls = [];
  const revokedUrls = [];
  let blobSeq = 0;

  const makeEl = (id = "") => {
    const attrs = new Map();
    const el = {
      id, hidden: true, disabled: false, value: "", files: [], textContent: "", innerHTML: "", title: "",
      href: "", download: "", alt: "", open: false, dataset: {},
      style: { setProperty() {} },
      classList: {
        _s: new Set(),
        add(...cs) { cs.forEach((c) => c && this._s.add(c)); },
        remove(...cs) { cs.forEach((c) => this._s.delete(c)); },
        toggle(c, f) { const on = f === undefined ? !this._s.has(c) : Boolean(f); if (on) this._s.add(c); else this._s.delete(c); return on; },
        contains(c) { return this._s.has(c); },
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 40, clientHeight: 40, offsetWidth: 320,
      addEventListener(ev, fn, opts) {
        const k = `${id}:${ev}`;
        if (!elListeners.has(k)) elListeners.set(k, []);
        elListeners.get(k).push({ fn, capture: Boolean(opts && (opts === true || opts.capture)) });
      },
      removeEventListener() {}, append() {}, after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "src") el.src = String(v); if (k === "href") el.href = String(v); },
      getAttribute(k) { return attrs.get(k) ?? (k === "src" ? (el.src || null) : null); },
      removeAttribute(k) { attrs.delete(k); if (k === "src") el.src = ""; if (k === "href") el.href = ""; },
      click() {}, focus() {}, blur() {}, scrollTo() {},
      getBoundingClientRect: () => ({ left: 0, top: 0, right: 320, bottom: 40, width: 320, height: 40 }),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      closest: () => null,
      showModal() { this.open = true; },
      close() {
        if (!this.open) return;
        this.open = false;
        for (const h of (elListeners.get(`${id}:close`) || [])) h.fn({ target: el });
      },
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (sel) => {
    if (!els.has(sel)) els.set(sel, makeEl(sel));
    return els.get(sel);
  };
  const form = makeEl("#img-form");
  const box = makeEl("#img-files");
  const picker = makeEl("#img-picker");
  const ta = makeEl("#img-ta");
  const attach = makeEl("#img-attach");
  const sendBtn = makeEl("#img-send");
  form.id = "img-form";
  form.querySelector = (s) => {
    if (s === ".files") return box;
    if (s === 'input[type="file"]') return picker;
    if (s === "textarea") return ta;
    if (s === ".attach") return attach;
    if (s === ".send") return sendBtn;
    return getEl(s);
  };

  class FakeURL extends URL {
    static createObjectURL(file) {
      const u = `blob:pending-${++blobSeq}`;
      createdUrls.push({ u, name: file?.name || "" });
      return u;
    }
    static revokeObjectURL(u) {
      revokedUrls.push(u);
    }
  }

  const ctx = {
    console, URL: FakeURL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, CSS: { escape: (s) => s }, Date, Math, JSON, Set, Map, WeakMap, RegExp, Error, Promise, Array, Object, Number, String, Boolean,
    setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {},
    requestAnimationFrame: (fn) => fn(), cancelAnimationFrame() {},
    crypto: globalThis.crypto || { getRandomValues: (a) => a.fill(1) },
    innerWidth: 1280, innerHeight: 800, isSecureContext: true,
    navigator: { platform: "Linux" },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { href: "http://hub/#/collie", origin: "http://hub", pathname: "/", search: "", hash: "#/collie", hostname: "hub", protocol: "http:", replace() {}, reload() {} },
    history: { state: null, replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    EventSource: class { static CONNECTING = 0; static OPEN = 1; static CLOSED = 2; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true,
      getElementById: (id) => getEl("#" + id),
      querySelector: (s) => getEl(s),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      addEventListener(ev, fn, opts) {
        if (!docListeners.has(ev)) docListeners.set(ev, []);
        docListeners.get(ev).push({ fn, capture: Boolean(opts && (opts === true || opts.capture)) });
      },
      dispatchEvent() {},
    },
    fetch: async (u) => {
      const url = String(u);
      if (url.includes("/api/uploads")) {
        if (url.includes("fail.png")) {
          return { ok: false, status: 500, headers: { get: () => "application/json" }, json: async () => ({ error: "boom" }), text: async () => "boom" };
        }
        const m = url.match(/name=([^&]+)/);
        const name = m ? decodeURIComponent(m[1]) : "up";
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ path: `/tmp/${name}` }) };
      }
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, agents: [], shells: [], projects: [], results: [], session_meta: {}, entries: [], workers: [], pending: [], machines: [], sessions: [], hubs: [], models: [], efforts: [] }) };
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "bindFiles, closeImageModal"), ctx, { filename: "web/app.js" });

  ctx.fixture.bindFiles(form, () => "");
  picker.files = [
    { name: "photo.png", type: "image/png", size: 1200 },
    { name: "doc.pdf", type: "application/pdf", size: 2400 },
    { name: "vector.svg", type: "image/svg+xml", size: 512 },
    { name: "fail.png", type: "image/png", size: 800 },
  ];
  for (const h of (elListeners.get("#img-picker:change") || [])) h.fn({});
  await new Promise((r) => setTimeout(r, 30));

  const html = box.innerHTML;
  assert(html.includes('data-fi-preview="0"') && html.includes('data-fi="0"'), "photo.png must be previewable");
  assert(!html.includes('data-fi-preview="1"'), "doc.pdf must NOT carry data-fi-preview");
  assert(html.includes('data-fi-preview="2"') && html.includes('data-fi="2"'), "vector.svg must be previewable");
  assert(html.includes('class="file err" data-fi-preview="3"'), "failed image must retain .err AND remain previewable");

  const clickBox = (matchMap) => {
    const ev = {
      defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      target: { closest: (sel) => matchMap[sel] || null },
    };
    for (const h of (elListeners.get("#img-files:click") || [])) h.fn(ev);
    return ev;
  };

  // Click vector.svg -> opens lightbox at 2 / 3 with .is-svg and hidden #ilb-open
  const dlg = getEl("#img-lightbox");
  const lbImg = getEl("#ilb-img");
  clickBox({ "[data-fi-preview]": { dataset: { fiPreview: "2" } } });
  assert.equal(dlg.open, true, "Clicking pending image chip must open #img-lightbox");
  assert.equal(getEl("#ilb-count").textContent, "2 / 3");
  assert.equal(lbImg.classList.contains("is-svg"), true, "SVG pending image must toggle .is-svg by title");
  assert.equal(lbImg.src, "blob:pending-2");
  assert.equal(getEl("#ilb-open").hidden, true, "Local blob preview must hide #ilb-open");
  assert.equal(getEl("#ilb-dl").hidden, false, "Local blob preview must keep download link");

  // ArrowRight -> fail.png (3 / 3)
  for (const h of (docListeners.get("keydown") || [])) h.fn({ key: "ArrowRight", preventDefault() {} });
  assert.equal(getEl("#ilb-count").textContent, "3 / 3");
  assert.equal(lbImg.classList.contains("is-svg"), false);
  assert(getEl("#ilb-info").textContent.includes("上传失败"), "Failed image lightbox info must show failure reason");

  // Close via closeImageModal (and ESC close event) -> must NOT revoke pending thumb URLs
  ctx.fixture.closeImageModal();
  assert.equal(dlg.open, false);
  assert.equal(revokedUrls.length, 0, "Closing lightbox must NEVER revoke pending composer blob URLs");
  assert.equal(lbImg.getAttribute("src"), null);
  assert.equal(lbImg.hidden, true);
  assert.equal(lbImg.classList.contains("is-svg"), false);

  // Re-open photo.png, then click remove on photo.png -> closes lightbox & revokes only that URL
  clickBox({ "[data-fi-preview]": { dataset: { fiPreview: "0" } } });
  assert.equal(dlg.open, true);
  clickBox({ "[data-rm]": { dataset: { rm: "0" } }, "[data-fi-preview]": { dataset: { fiPreview: "0" } } });
  assert.equal(dlg.open, false, "Removing the previewed attachment must close the lightbox");
  assert.deepEqual(revokedUrls, ["blob:pending-1"], "Removing photo.png must revoke only its own blob URL");

  // Removing doc.pdf must NOT open lightbox
  clickBox({ "[data-rm]": { dataset: { rm: "0" } } });
  assert.equal(dlg.open, false);

  // Broken thumbnail error degrades gracefully and strips data-fi-preview
  for (const h of (elListeners.get("#img-files:error") || [])) {
    h.fn({ target: { closest: (sel) => (sel === "img.fi-thumb" ? { dataset: { fi: "1" } } : null) } });
  }
  assert.equal(form._files[1].thumbFailed, true);
  assert(!box.innerHTML.includes('data-fi-preview="1"'), "Broken thumbnail must lose data-fi-preview after error");
}

async function runReplyQuoteAllowlistTests() {
  const els = new Map();
  const makeEl = (id = "") => {
    const attrs = new Map();
    const cls = new Set();
    const el = {
      id, hidden: true, value: "", textContent: "", innerHTML: "", title: "", href: "", open: false,
      dataset: {}, style: { setProperty() {} }, selectedOptions: [],
      classList: {
        add: (...xs) => xs.forEach((x) => cls.add(x)),
        remove: (...xs) => xs.forEach((x) => cls.delete(x)),
        toggle: (x, f) => (f === undefined ? (cls.has(x) ? (cls.delete(x), false) : (cls.add(x), true)) : (f ? cls.add(x) : cls.delete(x), Boolean(f))),
        contains: (x) => cls.has(x),
      },
      children: [], childElementCount: 0, scrollTop: 0, scrollHeight: 0, clientHeight: 600, offsetWidth: 320,
      addEventListener() {}, removeEventListener() {},
      appendChild(c) { this.children.push(c); return c; },
      append(...cs) { this.children.push(...cs); },
      after() {}, remove() {}, insertAdjacentHTML() {},
      setAttribute: (k, v) => attrs.set(k, String(v)),
      getAttribute: (k) => attrs.get(k) ?? null,
      removeAttribute: (k) => attrs.delete(k),
      focus() {}, blur() {}, select() {}, click() {}, scrollTo() {}, scrollIntoView() {},
      querySelector: (s) => getEl(s), querySelectorAll: () => [], closest: () => null, contains: () => false,
      showModal() { this.open = true; }, close() { this.open = false; },
      getBoundingClientRect: () => ({ top: 0, left: 0, right: 200, bottom: 32, width: 200, height: 32 }),
    };
    el.parentElement = el;
    el.parentNode = el;
    return el;
  };
  const getEl = (sel) => {
    if (!els.has(sel)) els.set(sel, makeEl(sel));
    return els.get(sel);
  };
  const superThread = getEl("#super-thread");
  superThread.parentElement = makeEl("#super-scroll");
  const now = "2026-12-31T02:00:00Z";
  const superPayload = {
    router: { alive: true, status: "idle", kind: "codex" },
    entries: [
      { id: "u1", role: "user", text: "帮我排查登录超时", at: now },
      { id: "c1", role: "collie", text: "第一段重要结论\n第二段", at: now },
      { id: "ev-hidden", role: "event", tone: "done", ref: "wk-ev", text: "internal turn-end trace", at: now },
      { id: "sep-1", role: "user", text: "继续看结果", at: now },
      { id: "q-human", role: "collie", text: "收到人类引用", re: { entry: "u1", who: "你", text: "帮我排查登录超时" }, at: now },
      { id: "q-excerpt", role: "collie", text: "针对选段回复", re: { entry: "c1", who: "Collie", text: "第一段重要结论", excerpt: true }, at: now },
      { id: "q-watchdog", role: "collie", text: "告警已收敛", re: { worker: "wk-stuck", who: "wk-stuck", text: "watchdog: worker wk-stuck no progress for 15m ('working'). Check `collie show wk-stuck`." }, at: now },
      { id: "q-system", role: "collie", text: "系统维护完成", re: { who: "system", text: "candidate queue_id=99 timeout" }, at: now },
      { id: "q-timer", role: "collie", text: "巡检完成", re: { who: "定时", text: "每隔 15 分钟检查 worker:wk-stuck 进展并执行 collie status" }, at: now },
      { id: "q-ev", role: "collie", text: "收尾完成", re: { entry: "ev-hidden", worker: "wk-ev", who: "wk-ev", text: "internal turn-end trace" }, at: now },
      { id: "q-worker", role: "collie", text: "任务回报汇总", re: { worker: "wk-ok", kind: "codex", who: "wk-ok", text: "internal task prompt secret" }, at: now },
    ],
    workers: [
      { name: "wk-ok", kind: "codex", machine: "mac", status: "working", ended: false },
    ],
    pending: [],
  };
  const ctx = {
    console, URL, URLSearchParams, Blob, TextEncoder, TextDecoder, AbortController, CSS: { escape: (s) => s }, Date, Math, JSON, Set, Map, WeakMap, RegExp, Error, Promise, Array, Object, Number, String, Boolean,
    setTimeout, clearTimeout, setInterval: () => 0, clearInterval() {},
    requestAnimationFrame: (fn) => setTimeout(fn, 0), cancelAnimationFrame() {},
    crypto: globalThis.crypto || { getRandomValues: (a) => a.fill(1) },
    innerWidth: 1440, innerHeight: 900, isSecureContext: true,
    navigator: { platform: "Linux" },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { href: "http://hub/#/collie", origin: "http://hub", pathname: "/", search: "", hash: "#/collie", hostname: "hub", protocol: "http:", replace() {}, reload() {} },
    history: { state: null, replaceState() {} },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    MutationObserver: class { observe() {} },
    Element: class {},
    EventSource: class { static CONNECTING = 0; static OPEN = 1; static CLOSED = 2; constructor() { this.readyState = 1; } addEventListener() {} close() {} },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, i) { this.type = t; this.detail = i?.detail; } },
    dispatchEvent() {}, addEventListener() {},
    document: {
      hidden: false, title: "Collie", body: makeEl("body"), documentElement: makeEl("html"), activeElement: null,
      hasFocus: () => true, getElementById: (id) => getEl("#" + id), querySelector: (s) => getEl(s), querySelectorAll: () => [],
      createElement: (t) => makeEl(t), addEventListener() {}, dispatchEvent() {},
    },
    fetch: async (u) => {
      const url = String(u);
      if (url.includes("/api/session")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true }) };
      if (url.includes("/api/super")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => superPayload };
      if (url.includes("/api/state")) return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, machines: [], agents: [], shells: [], projects: [], sessions: [], hubs: [], results: [], session_meta: {} }) };
      if (url.includes("/ask")) return { ok: false, status: 500, headers: { get: () => "" }, json: async () => ({ error: "unavailable" }) };
      return { ok: true, status: 200, headers: { get: () => "" }, json: async () => ({ ok: true, sessions: [], hubs: [], models: [], efforts: [] }) };
    },
  };
  ctx.window = ctx; ctx.self = ctx;
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync("web/highlight.js", "utf8"), ctx, { filename: "web/highlight.js" });
  vm.runInContext(fs.readFileSync("web/math.js", "utf8"), ctx, { filename: "web/math.js" });
  vm.runInContext(fs.readFileSync("web/quota.js", "utf8"), ctx, { filename: "web/quota.js" });
  vm.runInContext(fs.readFileSync("web/artifacts.js", "utf8"), ctx, { filename: "web/artifacts.js" });
  vm.runInContext(withFixture(appJS, "renderSuper"), ctx, { filename: "web/app.js" });
  await new Promise((r) => setTimeout(r, 360));

  const html = superThread.innerHTML;
  const quoteFor = (msgId) => {
    const marker = `data-id="${msgId}"`;
    const idx = html.indexOf(marker);
    assert(idx >= 0, `missing message ${msgId} (html len=${html.length}: ${html.slice(0, 200)})`);
    const end = html.indexOf("<p>", idx);
    const seg = html.slice(idx, end > idx ? end : idx + 600);
    const m = seg.match(/<a class="re[^"]*"[^>]*>[\s\S]*?<\/a>/);
    return m ? m[0] : "";
  };

  const qHuman = quoteFor("q-human");
  assert(qHuman.includes("帮我排查登录超时") && qHuman.includes('data-goto="u1"'), "Human quote must remain intact: " + qHuman);
  const qExcerpt = quoteFor("q-excerpt");
  assert(qExcerpt.includes("is-excerpt") && qExcerpt.includes("第一段重要结论") && qExcerpt.includes('data-goto="c1"'), "Excerpt quote must remain intact: " + qExcerpt);

  assert.equal(quoteFor("q-watchdog"), "", "Watchdog alert quote must be dropped completely");
  assert(!html.includes("no progress for 15m") && !html.includes("collie show wk-stuck"), "Watchdog alert text must not appear in DOM");
  assert.equal(quoteFor("q-system"), "", "System/candidate control-plane quote must be dropped completely");
  assert(!html.includes("queue_id=99"), "System control-plane text must not appear in DOM");

  const qTimer = quoteFor("q-timer");
  assert(qTimer.includes('<span class="re-who">定时</span>') && qTimer.includes('title="定时"'), "Timer quote must keep clean badge and title: " + qTimer);
  assert(!qTimer.includes("worker:wk-stuck") && !qTimer.includes("collie status"), "Timer quote must not leak raw prompt: " + qTimer);

  const qEv = quoteFor("q-ev");
  assert(qEv.includes('<span class="re-who">wk-ev</span>') && qEv.includes('title="wk-ev"'), "Hidden event quote must keep clean worker label: " + qEv);
  assert(!qEv.includes("internal turn-end trace") && !qEv.includes('data-goto="ev-hidden"'), "Hidden event quote must not leak trace text or invalid data-goto: " + qEv);

  const qWorker = quoteFor("q-worker");
  assert(qWorker.includes('class="re-agent"') && qWorker.includes('<span class="re-who">wk-ok</span>') && qWorker.includes('title="wk-ok"'),
    "Worker quote must keep .re-agent and clean label: " + qWorker);
  assert(!qWorker.includes("internal task prompt secret"), "Worker quote must not leak raw task prompt: " + qWorker);
}

await runGithubPatAndProjectRepoTests();
await runDualStateStreamingAndRecoveryTests();
await runComposerProjectCapsuleTests();
await runWorkflowAndOctocatTests();
runMarkdownInlineCodeLinkAndUIPolishTests();
await runComposerModelsSWRAndLockTests();
await runAutoReloadUpdateTests();
await runNotebookSWRAndContextMenuTests();
runAgentIconsPlan1Tests();
await runAutoUpdateSettingsTests();
await runTimelineAgentLeadingIconTests();
await runFrontendPerfAndCacheTests();
await runCLIUpdatesTests();
await runSmartListAndNestedMdTests();
await runPendingImageLightboxPreviewTests();
await runReplyQuoteAllowlistTests();

console.log("Frontend runtime smoke test passed (login + #/collie + @role mention autocomplete + sidebar structured worker alignment + top-left notebook v2 + #/settings role profiles & watchdog removal + #/eval + #/memory architecture & skills + CSV is-table + syntax highlight + smart link cards + active dot + pending --opt + quotas + SSE ping/recovery + shared SSE/watchdog + gateway/toasts + thumbnail recovery + de1d819/de08d54 + plain-text copy + scroll-anchor/wrap + timers modal/visual-picker + mobile fullscreen/scale + P2 excerpt/draft/memory-etag/workers-index + task deliverables strip + agy model catalog/short-cache + code-block auto-fold + role-model union/custom + chat image file_machine/infer/fallback + live-plan-card + desktop-split-pane + local-open + sidebar-collapse + ended-worker-report-split + notebook-polish-projects-collapse + layout-relocation-quota-dedup + header-crew-inline-textarea-polish + file-links-lightbox-open + compact-launcher-dir-picker-settings-workbench + github-pat-project-repo + dual-state-streaming-recovery + composer-project-capsule + workflow-mode-octocat + md-inline-code-link-fix-alpine-slate-radius-polish + composer-models-swr-lock + idle-safe-auto-reload + composer-dual-layer-tray-borderless + notebook-swr-prewarm-context-menu + agent-icons-plan1 + auto-update-scheme-a + timeline-agent-leading-icons + perf-swr-cache-prefetch + cli-updates-check-and-apply + smart-list-nested-md + pending-img-lightbox + reply-quote-allowlist).");

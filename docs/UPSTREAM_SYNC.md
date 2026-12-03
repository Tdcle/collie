# Upstream Sync Ledger (`lihuanyu0w0/collie` → `Tdcle/collie`)

> **定位原则**：`Tdcle/collie` `main` 是**原生控 Windows 宿主机 + Alpine Slate 极简 UI**的个人精品分支，与上游 `lihuanyu0w0/collie` 已深度分叉。
> **铁律**：**绝不执行 `git merge upstream/main`**。只通过周期性只读巡检（`scripts/check-upstream.sh`）按单点能力精准移植纯算法/可靠性改进，严守防膨胀红线。

---

## 1. 上游巡检基线

| 项 | 值 |
| :--- | :--- |
| **上游仓库** | `upstream` = `https://github.com/lihuanyu0w0/collie.git` |
| **自研主分支** | `origin/main` = `https://github.com/Tdcle/collie.git` (`main`) |
| **当前基线 Tag** | `v0.3.35` |
| **上次巡检日期** | `2026-12-03` |
| **独立上游 PR 分支（勿动）** | `fix/new-task-agent-selectors`、`fix/web-terminal-wrapped-links` |

### 代码边界约定
- **Windows 原生隔离层**：所有 Win32 API、Named Pipe、`LockFileEx`、`taskkill /T /F`、注册表代理、路径归一化严格收口在 `platform_windows.go`、`paths.go`、`daemon.go`、`birth_windows.go`。
- **核心编排层平台无关**：`super*.go`、`worker_*.go`、`background.go`、`session_guard.go`、`smart_pending.go`、`dup_opts.go` 保持纯 Go 平台无关，降低后续对比上游 diff 成本。
- **前端零构建零 Vendor**：模块化源码存于 `web/js/*.js` 与 `web/css/*.css`，由 `web/bundle.go` 在内存中虚拟拼装为 `/app.js` 与 `/app.css`，不引入任何构建链或重型第三方库。

---

## 2. 已移植 / 已收口清单

| 模块 / 能力 | 上游参考 | 状态 | Win 适配与自研备注 |
| :--- | :--- | :--- | :--- |
| **零构建前端虚拟合并** | `web/bundle.go`、`web/embed.go` (`v0.3.35`) | 已完成 (Phase 0) | 拆分为 7 个 JS + 6 个 CSS 语义模块，保留 Alpine Slate 风格与 `scripts/check-web.mjs` 冒烟测试，无 `vendor/` 与 `avatars/` |
| **配额采集超时分层与失败保底缓存** | `quota.go` 采集调度思想 (`v0.3.35`) | 已完成 (Phase 0) | 与自研 `RetrieveUserQuotaSummary` 共享配额池合并收口；`agy` 40s / `codex` 35s / `claude` 15s；瞬态失败保留 2h 内 `stale` 快照不刷白；Windows `codex app-server` 超时经 `stopProcess` (`taskkill /T /F`) 清理防孤儿进程 |
| **Codex 主脑启动就绪校验 + 退役 Gemini CLI** | 自研 (`fe91135`) | 已完成 (Phase 0) | `brain_start.go` 启动就绪检查；聚焦 Claude Code / Codex / Antigravity 三大主力 |

---

## 3. 计划移植清单（Phase 1+）

| 阶段 | 模块 / 能力 | 上游参考文件 | 关键 Win 适配点 |
| :---: | :--- | :--- | :--- |
| **Phase 1** | **Calm Router Signals + 人类优先队列 + 瞬态 Cancel 快重试** | `background.go`、`super_loop.go`、`super_router.go` | 零平台耦合，注意 trim `\r\n` |
| **Phase 1** | **Worker API 错误识别与指数退避重试** | `worker_error.go` | 零平台耦合，联动自研配额健康度（硬配额错误不重试） |
| **Phase 1** | **Worker 存活校验与 `agent_name_taken` 重绑** | `worker_liveness.go` | `shellNamesSet` 补 `cmd`/`powershell`/`pwsh`；`bareShellLineRe` 补 `PS C:\...>` / `C:\...>`；路径比对复用 `samePath()` |
| **Phase 1** | **空闲 Worker 无损休眠 GC** | `worker_gc.go` | Windows 关闭 pane 复用 `stopProcess` / `herdr`，不触发前台窗口闪烁 |
| **Phase 1** | **Session Guard 跨节点防串线 + Agy 尾流 Drain** | `session_guard.go`、`chat.go`、`agy.go` | 排除表路径与 `cwd` 经 `winClean()` + 大小写不敏感归一化 |
| **Phase 1** | **Smart Pending 自动退场 + 重复 `--opt` 覆盖** | `smart_pending.go`、`dup_opts.go` | 纯 Go 状态机，零平台耦合 |
| **Phase 2** | **飞书单向卡片标题层级优化 + 外部来源免抑制** | `lark.go`、`feishu_card_sanitize.go` | 仅增强现有 `lark-cli` 单向推送，不引入 WS SDK |
| **Phase 3** | **抽屉 50:50 宽屏分栏 / 移动端防抖 / 大视频直下** | `files.go`、局部 CSS | 保持 Alpine Slate 视觉克制，按需摘取 |

---

## 4. 永久忽略红线清单（坚决不搬）

| 忽略模块 | 典型文件 / 依赖 | 永久忽略原因 |
| :--- | :--- | :--- |
| **网页终端（Web Terminal）** | `xterm.js`、`xterm.css`、终端 Tab/PTY UI | 用户已明确删除网页终端功能，保持纯粹的对话 + 产物 + 文件控制台 |
| **飞书双向 WS 长连接** | `feishu_ws.go`、`oapi-sdk-go/v3` | 飞书通知保持轻量 `lark-cli` 单向推送，不引入 5,400+ 行 WS 状态机与外部 SDK |
| **Router 主脑自动配额降级** | `router_fallback.go` | 主脑配额切换坚持由用户手动切换，不自动静默更换主脑模型 |
| **Pals 跨用户社交互联** | `peer*.go`、`08-peers.js` | 单人工具台不需要跨用户好友互发/名片/头像同步 |
| **本地插件生态与反向代理** | `local_plugins*.go`、`agent_plugin.go`、`cli_plugin.go` | 自研仓库直接改 Go 代码更简单、更可控 |
| **多引擎第三方 Bridge / Gemini CLI** | `acp_bridge.go`、`cursor_bridge.go`、`doubao_bridge.go`、`omp_bridge.go`、`pi_rpc_bridge.go` | 已退役 Gemini CLI，聚焦 Claude Code / Codex / Antigravity 三大主力 |
| **全量 i18n 与重型前端 Vendor** | `i18n.js`、`web/vendor/*`（`katex`、`mermaid`、`xterm`） | 个人中文界面零构建极简路线，保留自研 `math.js` / `highlight.js` |
| **全家桶产品化模块** | `gitforge*.go`、`okr.go`、`notebook.go`、`briefing.go`、`identity*.go`、`custom_css.go` | 防止极简编码总控台膨胀为臃肿全家桶 |
| **非 Windows 专属模块** | `tcc_guard.go`、`external_tmux.go`、`doubao_term_*` | macOS TCC / Unix tmux 专属，原生控 Win 架构不需要 |

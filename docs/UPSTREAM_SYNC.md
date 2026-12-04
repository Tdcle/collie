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

| 模块 / 能力 | 上游参考 | 状态 | 本地 Commit | Win 适配与自研备注 |
| :--- | :--- | :--- | :--- | :--- |
| **主对话防跳、长 `--opt` 换行与 Worker 历史上翻锚定/长路径换行** | `e50c510`、`dbf5d0d`、`a4ed7db`、`414b107`、`a3ac425`（跳过 Ink Feather / 骨架屏 / 入场动画 / Pals） | 已移植 | `fix(web): stabilize chat and worker scroll anchoring and wrap long options and paths` | 主对话 `renderSuper()`/`loadOlder()` 引入 `[data-id]` 可见消息锚定、上翻手势立即取消底部对齐 rAF 与超一屏长回复顶对齐（完整保留 `de08d54` `--opt` 输入框焦点与中文 IME 保护）；`.reply-opt` 支持窄屏多行换行与 `18px` 圆角；Worker 会话引入内容无关下标的 `data-anchor-key` 读写分批锚定、有界异步重对齐与同会话重连保留 `_older`；工具卡展开命令、代码块/行内路径及 `.termcard` 启用 `overflow-wrap: anywhere` 适配 Windows 长路径。 |
| **对话复制纯文本格式化（表格 / metrics / steps）** | `f89a210` | 已移植 | `832dc22` | 主对话消息 `[data-copy]` 对 Collie 回复调用 `markdownToChatPlainText()`，按列数/文本宽度将 Markdown 表格、fenced `metrics`/`steps` 转为整洁纯文本（兼顾全角 `｜`）；代码块 `[data-copy-code]`、公式 `[data-copy-tex]`、用户原文及 `#fv-copy`/`#rv-copy` 文件预览复制保持原文不变。 |
| **Antigravity 长回复与历史翻页** | `fb1b88a` | 已移植 | `fix(agy): follow complete transcripts and keep paging cursors on their source` | 按已落盘的完整 JSONL 行数判断追平，切换后刷新会话与翻页游标。分页始终在生成游标的文件上计算并读取字节窗口。 |
| **Worker 启动失败回收空工作区** | `704e256` | 已移植 | `fix(worker): reclaim empty workspaces after confirmed launch rejection` | 仅回收本次创建、已核实为空壳的工作区。按节点、pane 和会话复核同名绑定，启动被明确拒绝时保留原绑定，超时及等待授权时保留新工作区。 |
| **大视频原件流式下载** | `3c55fbc` (`v0.3.35` / PR #13) | 已移植 (P5) | `feat(files): stream original video downloads through the hub` | MP4、MOV、WebM、M4V 普通文件可超过 100 MiB。文件侧栏仅读元数据，原件由浏览器原生下载；指定节点和 Hub 自动查找均支持流式转发。 |
| **侧栏批量发现 Codex 进程** | `f4ac7a0` (`v0.2.82`) | 已移植 (P4) | `perf(external): index Codex rollouts once per discovery pass` | 每轮扫描一次 rollout，按工作目录索引最新记录。Windows 兼容大小写、分隔符和 UNC 路径。沿用上游同目录匹配规则，每个进程独立校验启动前 5 秒的修改时间下限。 |
| **独立 Antigravity CLI 历史会话发现与续接** | `6ddde76` (`v0.2.85`) | 已移植 (P3) | `feat(agy): discover and resume standalone CLI history on its owning node` | 以 transcript 修改时间筛选最近 7 天、最多 20 条，按节点和原始会话 ID 去重。原节点复核工作目录及原生 .db/.pb 数据后才允许续接，支持 Windows 盘符和本机 file URI。复用原有 pane 会话绑定，保留 `3430995` 的免桌面配额和上下文读数。 |
| **命名 SSE `ping` 心跳 + 前台/静默假在线自动恢复** | `5eb412c` (`v0.3.33`，仅 SSE 心跳与前端重连部分) | 已移植 (P2) | `fix(sse): emit named ping heartbeat and recover stale foreground streams` | `server.go` 的 `sseWriter.comment()` 改为发送命名 `event: ping\ndata: {}\n\n`（覆盖全部 SSE 端点）；`web/js/00-core-api-auth.js` 追踪最后一次 SSE 活动时间（含 `ping`/`super`/`state`/`onopen`），通过 15s watchdog（35s 静默判定假在线）以及 `visibilitychange`/`pageshow`/`focus`/`online` 主动安全关闭旧连接并重建单一 `EventSource`（带 3s 节流与 500ms 突发合并防并发重复连接），恢复后防重入补齐 `/api/super` + `/api/state` 快照，完整兼容 `de1d819` 发送回执与 `de08d54` `--opt` 行内输入焦点/中文 IME 保护。 |
| **运行中 Worker 连续缺席判定与无名 pane 核对** | `e1fd1c8` (`v0.3.33`，仅 Worker 生命周期部分) | 已移植 (P1) | `e6d66d7` | 保留 `49fd27f` 的首轮保护；只统计所属节点成功返回的快照，连续 3 次缺席才通知退出，找回即清零。按含机器后缀的 pane ID 核对归属、agent、workspace、会话与 Windows 路径；只有目录等弱证据时保留待发消息。显式停止与休眠 GC 走原有独立流程。 |
| **零构建前端虚拟合并** | `web/bundle.go`、`web/embed.go` (`v0.3.35`) | 已完成 (Phase 0) | `eb5d0ab` | 拆分为 7 个 JS + 6 个 CSS 语义模块，保留 Alpine Slate 风格与 `scripts/check-web.mjs` 冒烟测试，无 `vendor/` 与 `avatars/` |
| **配额采集超时分层与失败保底缓存** | `quota.go` 采集调度思想 (`v0.3.35`) | 已完成 (Phase 0) | `9300745` | 与自研 `RetrieveUserQuotaSummary` 共享配额池合并收口；`agy` 40s / `codex` 35s / `claude` 15s；瞬态失败保留 2h 内 `stale` 快照不刷白；Windows `codex app-server` 超时经 `stopProcess` (`taskkill /T /F`) 清理防孤儿进程 |
| **Codex 主脑启动就绪校验 + 退役 Gemini CLI** | 自研 (`fe91135`) | 已完成 (Phase 0) | `df02518` | `brain_start.go` 启动就绪检查；聚焦 Claude Code / Codex / Antigravity 三大主力 |
| **主脑抗噪 + 人类优先队列 + 瞬态 Cancel 静默快重试** | `background.go`、`super_loop.go`、`super_router.go` (`v0.3.35`) | 已完成 (Phase 1A) | `f44273f` | `bottomNonEmptyLines` 兼容 Windows `\r\n` 行尾与边框；`routerBatchForDelivery` 保证人类 `chat:main` 优先（带 3 分钟防饥饿）；Router 瞬态 cancel 走 2s→5s 静默快重试不刷屏 |
| **Worker 稳定性三件套（API 退避重试 / 存活校验与 `agent_name_taken` 重绑 / 空闲无损休眠 GC）** | `worker_error.go`、`worker_liveness.go`、`worker_gc.go` (`v0.3.35`) | 已完成 (Phase 1A) | `c0eaf79` | `worker_error.go` 联动自研 `isAgentUnusableForDispatch` 配额健康度（硬配额错误直接失败不重试）；`worker_liveness.go` 补齐 `cmd`/`powershell`/`pwsh` `.exe`、`PS C:\...>` / `C:\...>` 裸壳识别与 `samePath()` 路径比对；`worker_gc.go` 通过 herdr Named Pipe 无弹窗关闭空闲 workspace 并保留 session 随时可 `--resume` |
| **Session Guard 跨节点防串线 + Agy 汇报尾流 Drain** | `session_guard.go`、`agy.go`、`chat.go`、`superapi.go` (`v0.3.35`) | 已完成 (Phase 1A) | `c2e96db` | 显式绑定 pane ↔ session ID 并通过 `POST /api/node/pane-context` 同步跨节点排除表；`normGuardPath()` 经 `winClean()` + 大小写不敏感归一化 Windows 路径；`superStop` 对刚汇报的 `agy` Worker 执行 `waitForPostReportDrain` 防长回复被 `Esc` 截断 |
| **Smart Pending 自动退场 + 重复 `--opt` 覆盖 + 飞书卡片层级升级** | `smart_pending.go`、`dup_opts.go`、`lark.go`、`feishu_card_sanitize.go` (`v0.3.35`) | 已完成 (Phase 1A) | `4b9acd6` | 引用回复直关卡片、5 分钟内紧邻未引用回复柔和退场（`receded`，仍可点）、重复同类 `--opt` 自动 `superseded` 并链式压缩；`lark.go` 去冗余 `Collie · ` 前缀、主题提权标题、首句/Worker 作副标题并剥离裸 IPv6；外部来源免 75s Web 活跃抑制；保持 `lark-cli` 单向推送（含 Windows `hideCmd`）零新增 Go 依赖 |
| **前端原生 Rich Blocks + Router 提示词升级** | `web/js/19-markdown-visuals.js`、`web/css/06-rich-rendering-motion.css`、`cli.go` (`v0.3.35`) | 已完成 (Phase 1B) | `37122f3` | 纯原生 JS/CSS 写入 `web/js/05-agent-conversation-files.js`、`web/css/00-tokens-layout.css`、`web/css/01-conversation-composer.css`：支持 fenced `steps` 流程时间轴、`metrics` 指标条、GitHub 5 级 Callout（`NOTE/TIP/IMPORTANT/WARNING/CAUTION`）与安全白名单 `<details><summary>` 折叠块；同步升级 `routerDoc` 提示词；零重型第三方 vendor（不引 mermaid/katex/xterm） |
| **对话框派活卡片展开/收起交互** | `web/js/04-collie-chat.js`、`web/css/01-conversation-composer.css` (`v0.3.35`) | 已完成 (Phase 1B) | `830ecbd` | 对话流派活（`spawn`）与长轨迹事件默认单行收起，补齐 `展开/收起` 按钮与内联 `.ev-detail` 元信息/任务摘要面板，点击 `会话 →` 直达会话不冲突，保持 Alpine Slate 轨迹轴整洁不刷屏 |
| **`--opt` 选项胶囊 + 自由输入 + `smart_pending` / `dup_opts` 交互收口** | `web/js/04-collie-chat.js`、`web/css/06-rich-rendering-motion.css` (`v0.3.35`) | 已完成 (Phase 1B) | `1168e17` | 底部清晰一键选项胶囊 + 内联「补充一句」自由输入框 + 可展开 `<details class="reply-receipt">` 决策回执；完整对接 Phase 1A `receded` 柔和退场（仍可点）、`superseded` 自动收起与「查看新提问 →」直跳、以及多条待确认 `全部略过`（`POST /api/super/dismiss-all`） |

---

## 3. 计划移植清单（Phase 2+）

| 阶段 | 模块 / 能力 | 上游参考文件 | 关键 Win 适配点 |
| :---: | :--- | :--- | :--- |
| **Phase 2** | **Windows 原生实测切回主力 + 定期巡检** | `scripts/check-upstream.sh` | Windows 编译运行实测验收，按需挂周期巡检 |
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

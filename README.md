<p align="center"><img src="web/icon.svg" width="72" alt="Collie"></p>

<h1 align="center">Collie</h1>

<p align="center">
<b>一个总控台，调度所有电脑上的编码 Agent。</b><br>
纯 Go 单二进制 · 云端单主脑 · 原生驱动 Codex / Antigravity · 零构建 Alpine Slate Web
</p>

<p align="center">
<a href="#架构">架构</a> ·
<a href="#核心能力">核心能力</a> ·
<a href="#与上游的分叉边界">分叉边界</a> ·
<a href="#快速上手">快速上手</a> ·
<a href="docs/AGENT_BOOTSTRAP.md">Agent 起盘手册</a> ·
<a href="#cli-速查">CLI 速查</a> ·
<a href="#开发与校验">开发与校验</a>
</p>

<p align="center">
<img src="docs/assets/demo-desktop.png" width="920" alt="Collie 桌面端：主对话、项目与独立会话侧栏、双层顶盖托盘输入栏、右上角用量入口">
</p>

<p align="center"><sub>上图为全新临时 Hub 加纯虚构数据拍摄的真实界面，不含任何现网信息。</sub></p>

Collie 把分散在多台电脑上的编码 Agent（`Codex`、`Antigravity`）收拢进同一个控制台。云端或常开机器上跑一个轻量的 **Hub**，每台工作电脑运行 `collie node` 主动外连。你只需要和主脑 **Collie** 对话：它拆解任务、跨机派活、盯进度、做独立验收，再把结论汇总给你；需要时也能点进任意会话看实时输出、插话或中止。

- **单主脑，人说了算。** 主脑在哪台电脑、用哪个 Agent 和模型由你手动决定，不静默漂移，也没有自动配额降级。
- **原生驱动，不抓屏。** 直接走 `codex app-server` 与 `agy acp` 的结构化协议，没有网页终端，也没有 PTY 抓屏。
- **主动外连，免暴露。** 节点反向拨入 Hub，宿主机不需要公网 IP、端口映射或 SSH。
- **克制极简。** 单个 `CGO_ENABLED=0` 二进制，内嵌零构建前端，SQLite WAL 单库，没有外部运行时依赖。

---

## 架构

<p align="center">
<img src="docs/assets/architecture.svg" width="100%" alt="Collie 架构：云端 Hub 经反向 yamux 加密隧道与离线幂等队列连接 Windows / Linux 节点，多端薄壳触达 Hub">
</p>

**Hub 单库事实源。** Hub 是单个 Go 二进制，内嵌前端与 `modernc.org/sqlite`。启动时用 `hub.lock` 独占数据目录；收件箱事件、对话线程、Worker 状态、任务验收台账、项目与会话元数据、定时器、续派回执和设备凭据都落在 `herd.db`（WAL，单写连接池与只读连接池分离）。云端 Hub 可以只当控制面，不安装任何本地 Agent。

**反向隧道与离线队列。** 各节点用 `yamux` 多路复用长连接主动连入 Hub，休眠唤醒或网络闪断后按退避自动重连。节点离线时侧栏仍保留项目与历史快照；发往离线目标的派活与追加指令进入幂等队列，节点恢复后按回执去重续派，不丢也不重。

**节点与原生引擎。** 节点同时负责驱动本机引擎、维护隔离 worktree（Windows 使用 `\cw\w-` 短路径规避长路径问题），并通过 `node.lock` 保证同一数据目录只会有一个节点进程。侧栏还能只读观察宿主机上已有的 Claude Code 会话并参与跨机全文检索。

**`/_local/` 本地旁路。** `collie node` 默认在回环地址 `127.0.0.1:17788` 提供指向 Hub 的同源代理（`--ui` 可改，设为 `off` 关闭）。经本地代理或桌面壳访问时，`GET /_local/info`、`POST /_local/open`（拦截可执行脚本与安装包后缀）、`POST /_local/pick-dir` 与 `POST /_local/notify`（转为 Windows 托盘通知）直接在宿主机执行，不绕云端。

**记忆边界。** Hub 记忆（`~/.collie/router/memory/` 下的 `instructions.md`、`notes/`、`tasks/` 与 Hub 维护的 `messages.md`，加上夜间 Dream 整理）**只服务主脑**，受 12 KiB 常驻预算和 4 KiB 一次性交接约束，变更历史存在本地 `router/.memory-history.git`。各代码仓库的工程约定、校验命令和专项技能一律放在仓库自己的 `AGENTS.md` 与 `.agents/skills/`，由执行任务的 Worker 就地读取；Hub 不再维护项目级记忆库。

---

## 核心能力

<table>
<tr>
<td align="center" valign="top" width="22%"><img src="docs/assets/demo-mobile.png" width="210" alt="Collie 手机端紧凑布局"><br><sub><b>手机端</b><br>同一套界面，PWA 或 Android 壳</sub></td>
<td align="center" valign="top" width="39%"><img src="docs/assets/demo-usage.png" width="400" alt="右上角用量弹窗"><br><sub><b>右上角用量入口</b><br>多机账号自动去重合并</sub></td>
<td align="center" valign="top" width="39%"><img src="docs/assets/demo-notebook.png" width="400" alt="小本本：进行中任务与今日产物"><br><sub><b>小本本</b><br>进行中任务、待拍板与今日产物</sub></td>
</tr>
</table>

| 能力 | 说明 |
|---|---|
| **主对话与双层顶盖托盘输入栏** | 输入框上方的托盘承载「项目」胶囊，下方是无框底栏。一个弹窗内切换已登记项目、临时本地目录或仅远端 GitHub 仓库，并可选分支；同时保留单次电脑 / Agent / 模型 / 思考强度覆写、`@` 身份卡补全、选区引用与图片、文件附件。 |
| **右上角用量入口与 `[quotas]` 注入** | 右上角的用量弹窗汇总各电脑上 Codex、Antigravity、Claude 与第三方网关的剩余百分比、重置倒计时和余额，同账号跨机按 `account_label` 去重合并，`/api/quotas` 不输出任何凭据。每一轮发给主脑的事件头都会自动附带 `[quotas]` 摘要，主脑能据此建议手动换模型，但永远不会自动降级。低于 `15%` 或网关欠费时可经飞书预警。 |
| **外部会话 40/20 双桶配额** | 宿主机桌面端已有的外部会话按 Agent 类型分桶展示：用户自己的会话最多 40 个、Collie 派出的会话最多 20 个；正在运行、等待输入或被托管的实时会话不占名额。 |
| **隔离 worktree 与活跃助手提示** | 派活可使用隔离 git worktree；Windows 统一落在 `\cw\w-` 短路径下。项目页会提示该项目当前仍在活跃的助手，写分支前先暂停该节点的新派发，避免与运行中的任务争抢工作区。 |
| **任务台账与独立验收** | 每个任务有可审计的验收台账，支持 `accept` / `rework`；验收可交给另一个独立会话完成，不让「做的人」给自己打分。 |
| **小本本** | 主对话左上角的浮卡集中显示进行中的任务、待拍板事项与今日产物，并自动收录安装包产物（`.apk` / `.exe` / `.msi` / `.dmg` / `.ipa` / `.deb` / `.rpm`），可预览、下载或在本机定位。 |
| **3 模式工作流与 5 环节分段** | `#/settings` 里选「快速 / 严谨 / 自定义」，并为方案与摸底、会话分工、测试力度、上线核验、界面验收分别设档，保存后以 `[Workflow: ...]` 头部带入主脑上下文。 |
| **双态真流式** | 后端按活跃状态自适应轮询；前端 70ms 节流渲染尾部增量，标签页切入后台暂停重绘、切回单帧直出，并在网络波动后静默恢复 SSE。宽屏（`>=1200px`）可在右侧分栏旁观任意会话。 |
| **零 LLM 运行健康 `#/eval`** | 完全由 SQLite 确定性统计与原生 SVG 绘制，不消耗模型调用。顶部 5 项 KPI，下设记忆健康、交付、主脑、节点、存储 **5 块面板**；原始事件仍在 `herd.db`，用 `collie eval` / `ledger` / `db` 查询。 |
| **GitHub PR / Issue 与受控切分支** | 可选只读 PAT 之后，项目页原地展开 PR / Issue、CI 汇总状态与讨论，并一键派给主脑；切分支要求 `expected_head` 且工作区干净。接口见 [docs/GITHUB_API.md](docs/GITHUB_API.md)。 |
| **多端薄壳** | **Web** 零构建、可装为 PWA；**Windows 桌面壳** `collie-desk.exe` 基于 WebView2，驻留托盘并接收原生通知；**Android 壳**直连 Hub 并支持从 Hub 在线更新（OTA，当前 `v0.2.0`）；**飞书**仅做单向推送（`lark-cli` 或群机器人 Webhook）。 |
| **全文检索与产物预览** | `⌘K` / `Ctrl+K` 跨所有在线电脑检索项目、会话标题与对话正文；图片、PDF、表格、Markdown、视频与 Office 文档以产物卡片呈现，支持灯箱、内嵌预览与跨机下载。 |
| **定时与外部触发** | `#/timers` 管理周期巡检与提醒，`#/hooks` 承接 GitHub / 飞书 / 通用 Webhook；全部汇入同一个收件箱，由主脑统一处理。 |

---

## 与上游的分叉边界

`Tdcle/collie` 是个人精品分支，已与上游 [`lihuanyu0w0/collie`](https://github.com/lihuanyu0w0/collie) 深度分叉：**不执行 `git merge upstream/main`**，只通过周期性只读巡检（`scripts/check-upstream.sh`）把单点可靠性或纯算法改进精准移植，台账见 [docs/UPSTREAM_SYNC.md](docs/UPSTREAM_SYNC.md)。

| 方向 | 本分支的取舍 |
|---|---|
| 保留并强化 | 原生控 Windows 宿主机、低饱和 Alpine Slate 零构建 Web、Windows WebView2 桌面壳、Android 直连 OTA 壳、单向飞书推送 |
| 明确不做 | 网页终端 / PTY UI、前端执行时间线、`xterm.js` / `mermaid` / `katex` 等重型 vendor、双向飞书长连接、自动配额降级、Pals 社交、插件生态与多引擎 Bridge |
| 已移除 | `herdr`、`pi` 引擎，以及 Hub 侧 `project_memory`（项目约定回归各仓库的 `AGENTS.md`） |

完整红线见 [AGENTS.md](AGENTS.md)。

---

## 快速上手

环境要求：**Go 1.25+**（源码构建）；Windows 桌面壳需要系统自带 Microsoft Edge WebView2 运行时；前端开发校验需要 **Node.js**。

### 在新环境里让 Agent 一键起盘

把这句话交给新环境里的 Agent，再按它的清单提供少量人工凭据即可：

> 请阅读并严格按 `docs/AGENT_BOOTSTRAP.md` 的 5 步顺序，在这台机器上起盘 Collie，每一步完成验收后再继续。

[`docs/AGENT_BOOTSTRAP.md`](docs/AGENT_BOOTSTRAP.md) 列出「最小人工凭据清单」（令牌、SSH 密钥、GitHub PAT、可选飞书 Webhook、可选出口代理，全部不入库），并按顺序覆盖：① 编译 Hub + systemd + Caddy HTTPS → ② 配对并常驻首个 Win / Linux 节点 → ③ 身份卡、工作流、PAT、飞书 → ④ 桌面壳与 Android 首版 OTA → ⑤ 持续自更新与健康巡检。配套的脱敏模板在 [`deploy/`](deploy/)：

| 模板 | 用途 |
|---|---|
| [`deploy/systemd/collie-hub.service.example`](deploy/systemd/collie-hub.service.example) | Hub 的 systemd 单元，含可选代理变量与平滑重启说明 |
| [`deploy/caddy/Caddyfile.example`](deploy/caddy/Caddyfile.example) | HTTPS 反向代理，SSE 零缓冲，证书自动续签说明 |
| [`deploy/windows/register-node-task.ps1.example`](deploy/windows/register-node-task.ps1.example) | Windows 节点开机自启 / 后台常驻计划任务，全参数化 |

### 1. 部署 Hub（Linux）

```bash
git clone https://github.com/Tdcle/collie.git ~/collie && cd ~/collie
CGO_ENABLED=0 go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=dev" -o ~/.local/bin/collie .

# 挂在反向代理后时，用 --url 指定对外访问地址
~/.local/bin/collie serve --addr 127.0.0.1:7788 --url https://<your-hub-host>
```

也可以用安装脚本一步装好并注册后台服务（Linux `systemd` / macOS `launchd`）：

```bash
curl -fsSL https://raw.githubusercontent.com/Tdcle/collie/main/docs/install.sh | sh -s -- hub --url https://<your-hub-host>
```

| 参数 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-addr` | `COLLIE_ADDR` | `0.0.0.0:7788` | Hub HTTP 监听地址 |
| `-token` | `COLLIE_TOKEN` | 自动生成并写入 `~/.collie/token` | Hub 主访问令牌 |
| `-url` | `COLLIE_URL` | 自动探测局域网地址 | 配对二维码、下载链接与飞书深链使用的外部基础 URL |
| — | `COLLIE_HOME` | `~/.collie` | 数据库、凭据与主脑工作目录根路径 |

| `~/.collie` 下的路径 | 说明 |
|---|---|
| `herd.db` | SQLite（WAL）：事件、线程、Worker、台账、主对话、项目与会话元数据、定时器、回执与设备令牌哈希 |
| `hub.lock` / `node.lock` | Hub / 节点进程独占数据目录的锁 |
| `node.json` | 节点配置：已绑定的 Hub 地址、节点 ID、名称与设备令牌 |
| `router/` | 主脑工作目录：`ROUTER.md`（同步写入 `AGENTS.md`）与 `memory/` |
| `releases/` | 可选本地发布镜像，供 `/dl/<asset>` 分发二进制 |

对已用 `systemd` 运行的 Linux Hub，`scripts/hub-preinstall.sh` 可按指定提交 SHA 编译校验并原子替换二进制，**不重启服务**。

### 2. 接入 Windows 节点

先在 Hub 上运行 `collie pair --computer`（或在控制台「设备与节点 → 接入一台新电脑」）取得一次性配对码，然后在 Windows 上源码编译：

```powershell
git clone https://github.com/Tdcle/collie.git "$HOME\collie"
cd "$HOME\collie"
$env:CGO_ENABLED = "0"; $env:GOOS = "windows"; $env:GOARCH = "amd64"
go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=dev" -o "$HOME\.local\bin\collie.exe" .

& "$HOME\.local\bin\collie.exe" node --hub https://<your-hub-host> --code <pairing-code> --name <machine-name>
```

Windows 首次配对后会自动启动后台守护并登记登录自启，本地代理默认监听 `127.0.0.1:17788`。Linux / macOS 节点可用 `docs/install.sh ... node --hub ... --code ...`。手机或平板运行 `collie pair` 扫码，添加到主屏幕即可作为全屏 PWA 使用。

### 3. Windows 桌面壳与 Android 壳

```powershell
# 桌面壳：单文件、无控制台窗口，复用系统 WebView2
cd desktop; .\build-win.ps1 -DesktopShortcut      # 产物 %USERPROFILE%\.local\bin\collie-desk.exe
collie-desk.exe                                    # 默认加载 http://127.0.0.1:17788
```

壳的细节见 [desktop/README.md](desktop/README.md) 与 [android/README.md](android/README.md)。Android 首版上架与后续 OTA 发布命令见 [docs/AGENT_BOOTSTRAP.md](docs/AGENT_BOOTSTRAP.md)（步骤 ④） 与 [双端发布技能](.agents/skills/collie-dual-release/SKILL.md)。

---

## CLI 速查

同一个 `collie` 二进制既运行 Hub / Node，也是用户、主脑与 Worker 共用的命令行工具：

```bash
# 服务与配对
collie serve [--addr 127.0.0.1:7788] [--url https://<your-hub-host>]
collie node [--hub https://<your-hub-host> --code <pairing-code>] [--name <machine-name>] [--ui 127.0.0.1:17788]
collie daemon <start|stop|restart|status> <hub|node>
collie pair [--computer]
collie version

# 主脑对话、派活与跟进
collie say "消息内容"
collie spawn [-kind codex|agy] [-machine <name>] [-cwd <dir>] [-name <worker>] [-thread <id>] [-subscribe] "任务描述"
collie send [--id <receipt-id>] <worker|session-id> "追加指令"
collie receipt <receipt-id>
collie queue list|cancel ...
collie exec [-machine <name>] [-cwd <dir>] "命令"
collie report "完成总结或阻塞说明"
collie accept|rework <worker> ...
collie answer <worker> <choice>
collie subscribe [--off] <worker> <thread>
collie stop <worker>

# 状态查看、定时与只读诊断
collie list [--details | --history --status failed --project <id>]
collie show <trigger|thread|worker>
collie timer add|ls|rm ...
collie hook ...
collie eval [--window 24h|7d|all]
collie ledger ...
collie db ...
```

### 主脑回复：默认使用单引号 heredoc

主脑与 Worker 通过 `collie reply` 向对话发言。正文含反引号、`$` 或多行 Markdown 时，**用单引号 heredoc（`- <<'EOF'`）从 stdin 传入**，bash 才会原样保留；只有简短纯文本才直接写成位置参数，切勿在双引号里夹带反引号或 `$`。

```bash
collie reply [--re ID] [--opt "选项 A"] [--opt "选项 B"] [--check] [--interim] - <<'EOF'
已修复 `parseReply`，并验证 `go test ./...`（`$HOME` 原样保留）。
EOF

collie reply "一句话的短回复"
```

`--re` 引用被回复的条目或 Worker，`--opt` 给出可点选的快捷答复，`--check` 标记仍待你确认，`--interim` 标记会在最终总结到达后折叠的进度更新。

---

## 开发与校验

工程约定、SQLite 并发护栏、跨平台契约、双端发布流程与自研红线都在 [AGENTS.md](AGENTS.md)；提交前请先对照检查。

**零构建 Web。** `web/` 不依赖任何前端构建工具或外部 CDN。`web/bundle.go` 运行时把 `web/js/00..06*.js` 按序包进单一严格模式闭包，拼装成虚拟 `/app.js`，并把 `web/css/00..06*.css` 按层叠顺序拼成 `/app.css`；每份 `web/js/*.js` 都必须能独立通过 `node --check`。

```bash
go test ./... -count=1                                         # Go 全量单元测试
go test -race -run <TestName> ./internal/collie -count=1       # 并发 / 锁 / SQLite 改动：低配主机只补跑相关测试
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o /dev/null .   # Windows 交叉编译校验
(cd desktop && go test ./... -count=1)                         # 桌面壳单元测试
node scripts/check-web.mjs && for f in web/js/*.js; do node --check "$f"; done   # 前端冒烟与逐文件语法
```

### 项目结构

```text
main.go · cmd/collie/     CLI 与 Hub / Node 守护进程入口
internal/collie/          核心编排：Hub / Node、yamux 隧道、原生驱动（codex / agy）、SQLite 持久化、
                          任务台账、配额采集、GitHub / Git 分支、记忆与 Dream、#/eval、/_local/ 旁路、飞书单向通知
web/                      零构建 Alpine Slate 控制台：index.html、bundle.go、js/、css/、quota.js、artifacts.js
desktop/                  Windows WebView2 单文件桌面壳（collie-desk.exe）与托盘通知桥接
android/                  极薄 Kotlin WebView 壳，直连 Hub 并支持 OTA 更新
deploy/                   脱敏部署模板：systemd、Caddy、Windows 节点计划任务
docs/                     AGENT_BOOTSTRAP.md（起盘手册）、安装脚本、API 文档、台账文档、assets/（README 图片）
scripts/                  前端冒烟、Hub 预装、多平台发布与上游只读巡检
.agents/skills/           仓库自带技能：collie-dual-release（双端发布流程）
```

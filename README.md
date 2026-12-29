<p align="center"><img src="web/icon.svg" width="72" alt="Collie"></p>

<h1 align="center">Collie</h1>

<p align="center">
纯 Go 单二进制的多机编码 Agent 控制面<br>
云端 Hub 单主脑编排 · 原生控 Windows 宿主机 · Alpine Slate 零构建 Web 控制台 · Windows WebView2 桌面壳
</p>

<p align="center">
<a href="#架构概览">架构概览</a> ·
<a href="#核心特性">核心特性</a> ·
<a href="#快速上手与部署">快速上手与部署</a> ·
<a href="#cli-参考">CLI 参考</a> ·
<a href="#开发与校验">开发与校验</a>
</p>

Collie 把分散在不同电脑上的编码 Agent（`Codex`、`Antigravity`）收拢到同一个控制台里。云端或常开机器运行一个轻量 **Hub** 作为协调中枢，Windows 宿主机（也支持 Linux / macOS）运行 `collie node` 主动外连。平时可以直接在浏览器、手机 PWA 或 Windows 桌面壳 `collie-desk.exe` 里和主脑 **Collie** 对话，让它拆解任务、跨机派活并汇总结果，也能随时点开具体会话查看实时输出、插话或中止。

---

## 架构概览

```text
  浏览器 / 手机 PWA / collie-desk.exe / 飞书单向卡片 / Webhook / 定时器
                                    │
                            HTTP + SSE（或本机 127.0.0.1:17788 代理）
                                    ▼
  ┌─────────────────────────────────────────────────────────────────────┐
  │  Hub（单 Go 二进制 + 嵌入零构建 Web + herd.db SQLite WAL）           │
  │                                                                     │
  │  Trigger 收件箱 ─▶ Collie Router（单主脑，手动指定所在电脑与模型）    │
  │                        │  collie spawn / send / exec / timer …      │
  │                        ▼                                            │
  │                  任务验收台账 · 配额聚合 · GitHub 只读集成            │
  └──────────────────────────────────▲──────────────────────────────────┘
                                     │ yamux 出站加密多路复用长连接
                                     │（宿主机无需公网 IP / 端口映射 / SSH）
  ┌──────────────────────────────────┴──────────────────────────────────┐
  │  Node（Windows / Linux / macOS，`collie node`）                      │
  │  · 原生结构化驱动：codex app-server / agy acp                        │
  │  · 侧栏只读观察：Claude Code 历史会话与全文检索                       │
  │  · 本地代理（默认 127.0.0.1:17788）与 /_local/* 本机旁路              │
  └─────────────────────────────────────────────────────────────────────┘
```

### Hub 单库事实源（SSOT）

Hub 编译为单个无外部运行依赖的 Go 二进制（发布构建统一 `CGO_ENABLED=0`），内嵌前端资源与 `modernc.org/sqlite`。启动时通过 `hub.lock` 独占数据目录，所有收件箱事件、对话线程、Worker 状态、任务验收台账、项目与会话元数据、定时器、续派回执和设备凭据都落在 `herd.db`（WAL 模式，单写连接池与只读连接池分离）。云端 Hub 可以只做控制面，不安装本地编码 Agent。

### 原生结构化驱动

Collie 通过原生结构化协议驱动 `Codex`（`codex app-server`）和 `Antigravity`（`agy acp`），直接交换会话恢复、增量输出、运行中插话（`turn/steer`）、中止、命令审批和提问卡片，不内置网页终端，也不做 PTY 抓屏。宿主机上已有的 Claude Code 会话可在侧栏只读观察并参与跨机全文检索。

### 跨机出站隧道与手动主脑控制

各端电脑运行 `collie node` 主动向 Hub 建立 `yamux` 多路复用长连接，休眠唤醒或网络闪断后按退避策略自动重连；节点离线期间，侧栏仍保留项目和历史快照。主脑运行在哪台电脑、使用哪个 Agent 与模型完全由用户手动选择，不做静默漂移或自动配额降级；主脑所在节点离线时，新消息会安全排队，节点恢复在线或手动切换后再继续处理。

### `/_local/` 本地旁路

`collie node` 启动时默认在本机回环地址 `127.0.0.1:17788`（可用 `--ui` 更改或设为 `off` 关闭）提供指向 Hub 的同源反向代理。当用户通过本地代理或 `collie-desk.exe` 访问控制台时，四个回环端点直接在宿主机本地执行，避免绕道云端：

- `GET /_local/info`：校验会话并上报本机节点信息与能力状态。
- `POST /_local/open`：调用系统默认程序打开产物文件或在文件管理器中定位，自动拦截常见可执行脚本与安装包后缀。
- `POST /_local/pick-dir`：唤起系统原生目录选择框，用于快速登记本地工作目录。
- `POST /_local/notify`：将后台主脑回复与告警交由 Windows 桌面壳转为原生系统托盘通知。

### 云端记忆边界

Hub 侧的长期记忆（位于 `~/.collie/router/memory/`，包含 `instructions.md`、`notes/`、`tasks/` 以及夜间/唤醒补跑的 Dream 整理，变更历史保存在 Hub 本地 `router/.memory-history.git`）**仅服务主脑 Router**，受公共常驻预算（12 KiB）、新会话首轮内联预算与一次性原生交接（Handover，4 KiB）约束，防止上下文无限膨胀。具体代码仓库的工程约定、校验命令和专项技能统一留在各仓库自己的 `AGENTS.md` 与 `.agents/skills/` 中，由执行任务的 Worker 就地读取，Hub 不再维护或自动注入项目级记忆库。

---

## 核心特性

### 统一项目、本地目录、GitHub 仓库与分支选择器

主对话输入框底部提供统一的「项目」胶囊，点击可在同一个弹窗里切换三种工作上下文，发送时随请求透传给主脑（清除锁定后恢复自动识别）：

- **已登记项目**：直接选中绑定好的机器、目录与关联仓库。
- **临时本地目录**：浏览指定在线电脑的远程目录树，或通过 `/_local/pick-dir` 调起本机目录选择器，不强制登记为长期项目。
- **仅远端 GitHub 仓库**：在 Hub 配置 PAT 后分页浏览可访问仓库，支持无本地工作区时直接讨论远端代码。

选中项目、本地 Git 目录或远端 GitHub 仓库后，可在胶囊内按需选择目标分支（本地 Git 分支或 GitHub 远端分支），随 `POST /api/super/say` 一并校验并写入触发器上下文。底部输入框同时保留单次指定电脑 / Agent / 模型 / 思考强度的临时覆写、`@` 身份卡补全、选区引用以及图片/文件附件上传。

### 轻量 GitHub PR / Issue 与受控切分支

在 `#/settings` 中可为 Hub 单独配置只读 GitHub PAT（未配置时仍可匿名查看公开仓库），独立于 `#/hooks` 的 Webhook 凭据。进入项目页 `#/project/<id>` 后：

- **受控 Git 分支栏**：展示当前 HEAD、分支名与脏工作区状态；切分支与建分支要求提供 `expected_head` 且工作区干净，写操作期间该节点暂时暂停派发新助手，避免与正在运行的任务竞争工作区。
- **PR / Issue 轻量浏览与派活**：在项目页内原地展开 PR / Issue 详情、CI 汇总状态（聚合 Statuses / Actions / Checks）与讨论评论，支持带幂等 `client_id` 的一键派给主脑处理。

接口字段、缓存与错误码见 [docs/GITHUB_API.md](docs/GITHUB_API.md)。

### 3 模式工作流与 5 环节分段控制

在 `#/settings` 的「工作流模式」卡片里，可以一键切换 **快速**、**严谨** 或 **自定义** 模式，也可以对以下 5 个工程环节分别指定「快速」或「严谨」：

| 环节 | 快速 | 严谨 |
|---|---|---|
| 方案与摸底 | 直接开工 | 先只读出方案 |
| 会话分工 | 单会话一把梭 | 按身份卡拆工 |
| 测试力度 | 改动定向单测 | 全量与并发验证 |
| 上线核验 | 快速编译直发 | 全项现网冒烟 |
| 界面验收 | 直接上手看 | 无头 Chrome 双视口 |

保存后，配置会以 `[Workflow: ...]` 头部自动带入主脑触发器上下文，让日常快修与严谨交付在同一套控制台里切换自如。

### 高密度左上角用量面板与多机账号去重

主对话舞台左上角并排提供「小本本」与「用量」两个悬浮入口。点击「用量」打开高密度紧凑弹窗，展示各台电脑上 Codex、Antigravity、Claude 以及第三方网关（如 DeepSeek、Moonshot、SiliconFlow、OpenRouter）的剩余配额百分比、重置倒计时与余额。

多台电脑登录同一账号时，前端按 `kind / provider / plan` 优先依据 `account_label`（辅以 5 秒容差内的重置时间窗口）自动去重合并，只保留最新鲜的有效读数，`/api/quotas` 响应中不输出任何凭据内容。配额低于 `15%` 或网关欠费时，可通过飞书单向推送发出预警。

### 双态真流式与后台切回直出

后端与前端针对实时对话流做了双态优化：

- **后端采集**：合并积压补帧、对活跃增量标记流式状态，正在观察中的运行引擎轮询提速至约 125ms，运行中的主脑独立按 275ms 轮询，在 `turn/steer` 期间保持长连接活跃。
- **前端渲染**：以 70ms `requestAnimationFrame` 节流做尾部增量渲染（流式气泡不写入 Markdown 缓存、锚点稳定防跳动）；当标签页切入后台时自动暂停重绘，切回前台瞬间单帧直出最新内容，并在网络波动后静默恢复 SSE 连接。宽屏（`>=1200px`）支持在右侧复用单一会话视图分栏旁观，默认折叠直发输入，避免与主脑双头指挥。

### 零 LLM「运行健康 `#/eval`」

`#/eval` 完全由 SQLite 确定性统计与原生 SVG 绘制，不消耗任何模型调用，也不在前端堆叠执行时间线。页面支持 `24h`、`7d`、`全部` 三个窗口：

- **顶部 5 项 KPI**：整体健康、派发成功率、投递 P95、首验通过率、待处理数。
- **去重待处理问题**：按严重度折叠展示异常项，支持一键组装诊断上下文发给主脑分析。
- **5 块健康面板**：依次呈现 **记忆健康**（预算占用、30 天僵尸笔记率、7 天规则改写、交接失效率、Dream 异常恢复与仓库规范首轮探索步数趋势）、**交付**（任务结局分布、时延与吞吐折线）、**主脑**、**节点** 与 **存储**。

原始事件与完整任务台账保留在 `herd.db` 中，排查时通过 `collie eval`、`collie ledger`、`collie db` 查询。

### Windows WebView2 桌面壳与原生托盘通知

`desktop/` 目录下提供一个纯 Go（`CGO_ENABLED=0`）编写的轻量 Windows 桌面壳 `collie-desk.exe`，基于 `github.com/wailsapp/go-webview2` 复用系统自带的 Microsoft Edge WebView2 运行时，使用 `-H=windowsgui` 编译为无控制台窗口的单文件程序：

- **托盘驻留与自动重连**：关闭窗口隐藏至系统托盘（支持资源管理器重启后 `TaskbarCreated` 自动重挂与单实例互斥唤醒）；本地代理或 Hub 重启期间展示 Alpine Slate 风格等待页，后台每 1.5 秒探测一次可达性，就绪后自动恢复页面。
- **窗口与外观体验**：记忆窗口位置、尺寸与最大化状态（存储于 `%LOCALAPPDATA%\CollieDesktop\config.json`，WebView2 Cookie 隔离保存在同目录 `WebView2\`），支持 Per-Monitor V2 DPI 与深色标题栏随系统切换，外链交给系统默认浏览器打开。
- **原生托盘通知**：与 Windows Node 同机运行并通过本地代理打开时，后台主脑回复与告警经 `/_local/notify` 路由到系统托盘通知，点击通知即可还原窗口并跳到对应会话（可在「设置 → 本机界面与通知」检查状态并发送测试通知）。

### 其他日常能力

- **跨机产物预览与下载**：对话中提及的图片、PDF、CSV/TSV、Markdown、视频及 Office 文档自动呈现为产物卡片，支持灯箱看图、内嵌预览、本地直开与跨机下载。
- **`⌘K` / `Ctrl+K` 全文检索**：跨所有在线电脑检索项目、会话标题与历史对话正文并高亮命中片段。
- **定时任务、外部触发与飞书单向通知**：`#/timers` 管理周期巡检与提醒，`#/hooks` 承接外部 Webhook；通知支持飞书单向推送（Hub 上登录 `@larksuite/cli` 发送带深链按钮的卡片，或配置自定义群机器人 Webhook）。

---

## 快速上手与部署

环境要求：**Go 1.25+**（源码构建）；Windows 桌面壳运行需要系统自带 Microsoft Edge WebView2 运行时；前端开发校验需要 **Node.js**。

### 1. 部署 Hub（Linux）

从源码编译并启动：

```bash
git clone https://github.com/Tdcle/collie.git ~/collie
cd ~/collie
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=dev" -o ~/.local/bin/collie .

# 启动 Hub（挂在反向代理后请指定外部访问地址）
~/.local/bin/collie serve --addr 0.0.0.0:7788 --url https://<your-hub-host>
```

也可以直接使用仓库自带的安装脚本安装并注册后台服务（Linux `systemd` / macOS `launchd`）：

```bash
curl -fsSL https://raw.githubusercontent.com/Tdcle/collie/main/docs/install.sh | sh -s -- hub --url https://<your-hub-host>
```

对于已使用 `systemd` 运行 `collie-hub.service` 的现网 Linux Hub，仓库提供了无重启预装脚本 `scripts/hub-preinstall.sh`，用于按指定提交 SHA 编译校验并原子替换二进制。

#### Hub 参数、环境变量与数据目录

| 参数 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `-addr` | `COLLIE_ADDR` | `0.0.0.0:7788` | Hub HTTP 监听地址 |
| `-token` | `COLLIE_TOKEN` | 自动生成并写入 `~/.collie/token` | Hub 主访问令牌 |
| `-url` | `COLLIE_URL` | 自动探测局域网地址 | 用于配对二维码、下载链接与飞书卡片深链的外部基础 URL |
| — | `COLLIE_HOME` | `~/.collie` | 数据库、凭据与主脑工作目录根路径 |

| `~/.collie` 路径 | 说明 |
|---|---|
| `herd.db` | SQLite（WAL）：事件、线程、Worker、验收台账、主对话、项目与会话元数据、定时器、回执与设备令牌哈希 |
| `hub.lock` | Hub 进程独占目录锁 |
| `node.json` | Node 专属配置：已绑定的 Hub 地址、节点 ID、名称与设备令牌 |
| `router/` | 主脑工作目录：自动生成 `ROUTER.md`（同步写入 `AGENTS.md`）与 `memory/` 长期记忆 |
| `releases/` | Hub 可选本地发布镜像目录（供 `/dl/<asset>` 分发二进制） |

### 2. 接入 Windows 宿主机（Node）

先在 Hub 终端运行 `collie pair --computer`，或打开 Web 控制台 **「设备与节点 → 接入一台新电脑」** 生成一次性配对码。

在 Windows 上从源码编译（或使用 `docs/install.ps1` 安装）：

```powershell
git clone https://github.com/Tdcle/collie.git "$HOME\collie"
cd "$HOME\collie"
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=dev" -o "$HOME\.local\bin\collie.exe" .
```

执行首次配对并启动后台守护（Windows 首次配对后默认启动后台常驻守护并配置登录自启，本地代理默认监听 `127.0.0.1:17788`，可通过 `--ui` 或 `COLLIE_UI` 调整）：

```powershell
"$HOME\.local\bin\collie.exe" node --hub https://<your-hub-host> --code <pairing-code> --name <machine-name>
```

手机或平板登录可运行 `collie pair` 或在 Web 控制台「设备与节点」扫码，添加到主屏幕即可作为全屏 PWA 使用。

### 3. 构建与运行 Windows 桌面壳（`collie-desk.exe`）

进入 `desktop/` 目录编译单文件桌面壳（无需额外携带 `WebView2Loader.dll`）：

```powershell
cd desktop
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
go build -trimpath -ldflags "-s -w -H=windowsgui" -o "$HOME\.local\bin\collie-desk.exe" .
```

也可以运行 `desktop/build-win.ps1`（支持 `-DesktopShortcut` 参数生成桌面快捷方式，产物默认输出到 `%USERPROFILE%\.local\bin\collie-desk.exe`）。

启动桌面壳：

```powershell
# 默认加载 http://127.0.0.1:17788（或 %LOCALAPPDATA%\CollieDesktop\config.json 中保存的地址）
collie-desk.exe

# 临时指定其他地址（仅支持 http:// 或 https://）
collie-desk.exe -url http://127.0.0.1:17788
```

更多桌面壳细节见 [desktop/README.md](desktop/README.md)。

### 4. 配置 GitHub 只读 PAT（可选）

1. 在 GitHub 生成一个仅授予只读权限的 Personal Access Token（如 Fine-grained PAT 中按需授予目标仓库的 `Metadata`、`Contents`、`Issues`、`Pull requests`、`Commit statuses`、`Checks`、`Actions` 只读权限）。
2. 打开控制台进入 `#/settings`，在 **GitHub 凭据** 卡片中粘贴 PAT 并保存。Hub 会先验证令牌可用性，再加密保存；随时可点击测试或移除。
3. 未配置 PAT 时仍可匿名读取公开仓库的 PR 与 Issue；配置后可在主对话「项目」胶囊中浏览私有仓库与远端分支。

---

## CLI 参考

同一个 `collie` 二进制既用于运行 Hub / Node 守护进程，也是用户、主脑与 Worker 共同使用的命令行工具：

```bash
# 服务与配对
collie serve [--addr 0.0.0.0:7788] [--url https://<your-hub-host>]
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
collie eval ...
collie ledger ...
collie db ...
```

---

## 开发与校验

完整的工程约定、SQLite 并发护栏、跨平台契约、双端发布流程与自研红线记录在 [AGENTS.md](AGENTS.md) 中，提交改动前请先对照检查。

### 零构建 Web 前端

`web/` 目录不依赖任何前端构建工具或外部 CDN。`web/bundle.go` 在运行时将 `web/js/00..06*.js` 按顺序包裹进单一严格模式闭包拼装为虚拟 `/app.js`，将 `web/css/00..06*.css` 按层叠顺序拼装为虚拟 `/app.css`。每份 `web/js/*.js` 必须独立通过 `node --check`。

### 校验命令

```bash
# Go 全量单元测试
go test ./... -count=1

# 并发 / 锁 / SQLite 改动在 Linux 上定向补跑 -race（低配云主机避免全量 -race）
go test -race -run <TestName> ./internal/collie -count=1

# Windows 交叉编译校验
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o /dev/null .

# Windows 桌面壳单元测试
(cd desktop && go test ./... -count=1)

# 前端冒烟测试与逐文件语法检查
node scripts/check-web.mjs
for f in web/js/*.js; do node --check "$f"; done
```

在 Windows PowerShell 中检查前端脚本语法：

```powershell
node scripts/check-web.mjs
Get-ChildItem web\js\*.js | ForEach-Object { node --check $_.FullName; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE } }
```

### 仓库目录

```text
main.go / cmd/collie/     CLI 与 Hub/Node 守护进程入口
internal/collie/          核心编排层：Hub/Node、yamux 隧道、原生结构化驱动（codex/agy）、
                          SQLite 持久化、任务台账、配额采集、GitHub/Git 分支、记忆与 Dream、
                          #/eval 统计、/_local/ 本地代理旁路、飞书单向通知
web/                      零构建 Alpine Slate 控制台：index.html、bundle.go、
                          web/js/00..06*.js、web/css/00..06*.css、quota.js、artifacts.js 等
desktop/                  Windows WebView2 单文件桌面壳（collie-desk.exe）与托盘通知桥接
docs/                     安装脚本（install.sh / install.ps1）、API 文档（GITHUB_API.md）、
                          台账文档与上游同步记录（UPSTREAM_SYNC.md）
scripts/                  前端冒烟（check-web.mjs）、Hub 预装（hub-preinstall.sh）、
                          多平台发布（release.sh）与上游只读巡检（check-upstream.sh）
```

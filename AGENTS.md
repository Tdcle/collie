# AGENTS.md — Tdcle/collie 工程约定

本仓库为个人自研精品分支 `Tdcle/collie`（纯 Go 单二进制 + 零构建前端 + SQLite WAL），面向原生控 Windows 宿主机与 Alpine Slate 极简控制台。

## 核心目录
- `main.go`、`cmd/collie/`：CLI 与守护进程入口（Go module `github.com/lihuanyu0w0/collie`，内置 `modernc.org/sqlite`）。
- `internal/collie/`：平台无关核心编排层（Hub/Node、原生结构化驱动 `codex app-server` / `agy acp`、SQLite 持久化、`ROUTER.md` / Dream / 验收台账）。
- `web/`：零构建前端，`web/bundle.go` 按序内存拼装 `web/js/00..06*.js` 与 `web/css/00..06*.css` 为虚拟 `/app.js`、`/app.css`（每份 `web/js/*.js` 须独立通过 `node --check`）。
- `scripts/`：`check-web.mjs`（前端冒烟）、`check-upstream.sh`（上游只读巡检）、`release.sh`（多平台构建）；`docs/UPSTREAM_SYNC.md` 同步台账；`.agents/skills/collie-dual-release/` 双端发布流程。

## 校验命令
- **单次测试**。在哪改代码，就在哪测试、提交并推送。开发端在提交前对最终代码跑一次 `go test ./... -count=1`，将结果关联到提交的完整 SHA。代码变动后重新验证。各发布端核对同一已验证 SHA 后只编译、切版和验收，不跨机重跑全量。
- 仅当开发端是无 CGO 的 Windows 且改动涉及并发、锁或 SQLite 时，由 Hub 在同一 SHA 上补跑受影响包的 `-race` 小子集，按测试名精确筛选并确认命中。2C/1.8G Hub 严禁全量 `-race`，避免内存耗尽和 Swap 抖动。
- Windows 交叉编译：`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o /dev/null .`。
- 前端校验：`node scripts/check-web.mjs` 与 `for f in web/js/*.js; do node --check "$f"; done`。

## Win / Linux 工具链差异
- **Hub（Linux）**：`/usr/local/go/bin/go` 支持 CGO 与 `-race`；系统 `/usr/bin/python3` 为 3.6（`subprocess` 无 `text=True`）；直连 GitHub SSH DNS 偶发失败时经 `127.0.0.1:18793` + `socat`（勿用 `nc`）走 `ssh.github.com:443`。
- **Win（`wlc`）**：Go 位于 `C:\Users\26422\Documents\Collie-repair-tools\go\bin\go.exe`（不在默认 PATH），无 CGO 编译器，按上面的条件补验。
- **跨平台契约**：发布二进制统一 `CGO_ENABLED=0`；前端测试与脚本须兼容 CRLF；`ROUTER.md` 渲染体积硬上限 8 KB（须兼容 Windows 长路径）。
- **SQLite 与并发护栏**：打开 `herd.db` 前独占 `hub.lock`；单写连接设 `WAL`/`busy_timeout`/`IMMEDIATE`（回执库 `FULL`），读请求走 `readDB()`，保留 16 MiB `PASSIVE` 检查点；落库遵循 `flushMu → sp.mu` 采快照并在提交前释放 `sp.mu`；Storage GC 写连接执行 `PRAGMA incremental_vacuum(256)` 须用 `QueryContext` 排空 `rows.Next()`；离线派活走 `dispatchInTx`，汇报走 `appendReportInTx` 在 `sp.mu` 外落库后复核内存。
- **主脑记忆与交接预算**：云端记忆仅服务主脑（项目规范由仓库 `AGENTS.md` / `.agents/skills/` 自带）；公共常驻预算 12 KiB，新会话首轮内联单文件 8 KiB / 合计 16 KiB，原生交接 4 KiB（一次性消费，软顶 60%/272K 后静默 5m/2m 预轮转，人工入队锁内取消）；Handover/Dream 差异存 Hub 本地 `router/.memory-history.git`；纯 webhook 批次校验 `instructions.md` SHA-256。
- **`agy` 后台探测与配额**：额度和模型探测统一走 `runAgyProbe`（仅子进程，禁浏览器/自更新），登录提示或超时退避 30m、普通失败 60s；Win 经零 CGO `CredReadW("gemini:antigravity")` 读凭据，`agyProbeEnv()` 必须剥离且禁注 `SSH_CONNECTION`/`SSH_CLIENT`/`SSH_TTY`（否则 `agy 1.6.4` 报 `please sign in`）；`/api/quotas` 绝不打印凭据，同 `kind/provider/plan` 优先按 `account_label` 合并。
- **Web 宽屏分栏**：宽屏（`>=1200px`）右侧分栏复用单一 `#detail`/`#v-ext` 视图与 SSE 管线，不复制渲染器、不引入重型抽屉，默认折叠直发输入防双头指挥。

## 分支、版本与发布约定
- 单一 `main` 分支：仅提交并推送 `Tdcle/collie` 的 `origin/main`，禁止强推，严禁 `git merge upstream/main`（上游仅经 `scripts/check-upstream.sh` 巡检后单点移植）。
- 版本打标：私有双端构建使用 `private-<7位短SHA>`，编译加 `-buildvcs=true -trimpath -ldflags "-s -w -X main.version=private-<short7>"`；正式发版由 `scripts/release.sh vX.Y.Z` 打 tag。
- 双端各自经 GitHub 拉取并本地编译，禁用 Win→Hub `scp/ssh` 传二进制，不留本地回滚备份；绝不改动 `collie-egress.service` 或 `/root/.ssh/id_ed25519`。
- Win 发布检出与在线验收：Go 1.25.14 在 linked worktree 可能省略 `vcs.revision` 且默认 CRLF 检出易踩坑，发布编译须建独立 `.git` 临时克隆（`core.autocrlf=false`、`core.eol=lf`），加 `-buildvcs=true` 编译并经 `go version -m` 核验 `vcs.revision`、`vcs.modified=false` 与 SHA-256；勿删主工作区未提交的 `switch-wlc-hidden.vbs` / `switch-wlc.ps1`（校验 `Schedule`/`taskeng` 经 `wscript` 启动会话 1）；`wlc` 机器凭据调 `GET /api/devices` 与 `/api/version` 返 403，须由所有者会话查 `GET /api/devices` 核验双端版本与在线态（流程见 `.agents/skills/collie-dual-release/SKILL.md`）。

## 自研红线
- 保持低饱和 Alpine Slate 风格、零构建零重型 vendor（不引入 `xterm.js` / `mermaid` / `katex` / 上游 drawer 体系）。
- 不要网页终端（Web Terminal / PTY UI）；不要前端执行时间线（`#/eval` 仅留 5 面板纯原生 SVG，原始事件落 `herd.db` 由 CLI 查）。
- 飞书仅保持单向推送（`lark-cli` / Webhook），不引入双向 WS 与 `oapi-sdk-go/v3`。
- 主脑节点与模型切换由用户手动决策，不引入自动配额降级（`router_fallback`）；零 `herdr`、已下线 `pi` 引擎，不引入 Pals 社交、插件生态与多引擎 Bridge。
- 克制极简、干净减法：不引入无必要依赖或冗余迁移；SQLite 保持写池 `MaxOpenConns=1` 与只读池分离，禁止持 `sp.mu` 做 DB IO。

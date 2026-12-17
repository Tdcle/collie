# AGENTS.md — Tdcle/collie 工程约定

本仓库为个人自研精品分支 `Tdcle/collie`（纯 Go 单二进制 + 零构建前端 + SQLite WAL），面向原生控 Windows 宿主机与 Alpine Slate 极简控制台。

## 核心目录
- `main.go`、`cmd/collie/`：CLI 与守护进程入口（Go module `github.com/lihuanyu0w0/collie`，内置 `modernc.org/sqlite`）。
- `internal/collie/`：平台无关核心编排层（Hub/Node、原生结构化驱动 `codex app-server` / `agy acp`、SQLite 持久化、`ROUTER.md` / Dream / 项目记忆 / 验收台账）。
- `web/`：零构建前端，`web/bundle.go` 按序内存拼装 `web/js/00..06*.js` 与 `web/css/00..05*.css` 为虚拟 `/app.js`、`/app.css`（每份 `web/js/*.js` 须独立通过 `node --check`）。
- `scripts/`：`check-web.mjs`（前端冒烟）、`check-upstream.sh`（上游只读巡检）、`release.sh`（多平台构建）；`docs/UPSTREAM_SYNC.md` 同步台账；`.agents/skills/collie-dual-release/` 双端发布流程。

## 校验命令
- Go 全量单测：`go test ./... -count=1`；并发/锁/竞态验证（Linux）：`go test -race ./... -count=1`。
- Windows 交叉编译：`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o /dev/null .`。
- 前端校验：`node scripts/check-web.mjs` 与 `for f in web/js/*.js; do node --check "$f"; done`。

## Win / Linux 工具链差异
- **Hub（Linux）**：`/usr/local/go/bin/go` 支持 CGO 与 `-race`；系统 `/usr/bin/python3` 为 3.6（`subprocess` 无 `text=True`）；直连 GitHub SSH DNS 偶发失败时经 `127.0.0.1:18793` + `socat`（勿用 `nc`）走 `ssh.github.com:443`。
- **Win（`wlc`）**：Go 位于 `C:\Users\26422\Documents\Collie-repair-tools\go\bin\go.exe`（不在默认 PATH），无 CGO 编译器，不支持 `-race`；并发改动须在 Linux 补跑 `-race`。
- **跨平台契约**：发布二进制统一 `CGO_ENABLED=0`；前端测试与脚本须兼容 CRLF；`ROUTER.md` 渲染体积硬上限 8 KB（须兼容 Windows 长路径）。

## 分支、版本与发布约定
- 单一 `main` 分支：仅提交并推送 `Tdcle/collie` 的 `origin/main`，禁止强推，严禁 `git merge upstream/main`（上游仅经 `scripts/check-upstream.sh` 巡检后单点移植）。
- 版本打标：私有双端构建使用 `private-<7位短SHA>`，编译加 `-buildvcs=true -trimpath -ldflags "-s -w -X main.version=private-<short7>"`；正式发版由 `scripts/release.sh vX.Y.Z` 打 tag。
- 双端各自经 GitHub 拉取并本地编译，禁用 Win→Hub `scp/ssh` 传二进制，不留本地回滚备份；绝不改动 `collie-egress.service` 或 `/root/.ssh/id_ed25519`。

## 自研红线
- 保持低饱和 Alpine Slate 风格、零构建零重型 vendor（不引入 `xterm.js` / `mermaid` / `katex` / 上游 drawer 体系）。
- 不要网页终端（Web Terminal / PTY UI）；不要前端执行时间线（`#/eval` 仅留 5 面板纯原生 SVG，原始事件落 `herd.db` 由 CLI 查）。
- 飞书仅保持单向推送（`lark-cli` / Webhook），不引入双向 WS 与 `oapi-sdk-go/v3`。
- 主脑节点与模型切换由用户手动决策，不引入自动配额降级（`router_fallback`）；零 `herdr`、已下线 `pi` 引擎，不引入 Pals 社交、插件生态与多引擎 Bridge。
- 克制极简、干净减法：不引入无必要依赖或冗余迁移；SQLite 保持写池 `MaxOpenConns=1` 与只读池分离，禁止持 `sp.mu` 做 DB IO。

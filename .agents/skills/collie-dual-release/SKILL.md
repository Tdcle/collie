---
name: collie-dual-release
description: 在 Tdcle/collie 的 main 分支发版时使用：支持 vX.Y.Z 正式发版（CI + Release + /api/update/apply 方案 A 自升级）与 private-<sha7> 私有预装双轨，涵盖 Hub 平滑重启、wlc 静默切版、桌面壳/Android OTA 及 Web 验收。
---

# Collie 双端发布

> 全新环境首次起盘（Hub、节点、Android OTA 首发）先走 [docs/AGENT_BOOTSTRAP.md](../../../docs/AGENT_BOOTSTRAP.md)。本流程中的安装目录、常驻仓路径、服务名、端口与代理地址取自当前 Hub 实例，换环境时先按该手册参数化再使用。

## 1. 发布轨道分流、范围与 Git 基线

遵循根目录 [AGENTS.md](../../../AGENTS.md)。Win 与 Hub 各自从 GitHub 拉取源码或 Release 资产，禁用 Win→Hub SSH/SCP。合批取各项所需步骤的并集，按同一完整 SHA 或 Release 标签验收。

### 双轨分流

| 轨道 | 适用场景 | 流程概览 |
| --- | --- | --- |
| **轨道 A：正式发版与方案 A 自升级（`vX.Y.Z`，常规首选）** | 常规功能/修复发版，Hub 与目标节点已为 `>=v0.3.0` | 推 `main` 等 [ci.yml](../../../.github/workflows/ci.yml) 全绿 → `wlc <2642268493@qq.com>` 打附注标签 `vX.Y.Z` 并推送触发 [release.yml](../../../.github/workflows/release.yml) → 核验 Release 资产与 `SHA256SUMS.txt` → 调 `POST /api/update/check` → 回合外空闲态调 `POST /api/update/apply`（或结束回合交由 `auto_idle`）升级 Hub 与空闲 `>=v0.3.0` 节点 → 核验版本与线上状态 |
| **轨道 B：私有快速预装（`private-<sha7>`，热更与兜底）** | 内部紧急热更、抢先验证未打 tag 的提交、升级 `<v0.3.0` 旧节点，或 Release 不可用时的兜底 | Hub 经 [scripts/hub-preinstall.sh](../../../scripts/hub-preinstall.sh)（或手动预装）→ 主脑手动登记 `--on-restart` 后延时重启；涉及节点时 Win 独立克隆构建并经 Session 1 隐藏计划任务静默切换 `wlc` |

**两轨衔接规则**（对齐 `internal/collie/updates.go` 的 `canUpgrade`）：
- 从 `private-<sha7>` 或 `dev` 切入正式 `vX.Y.Z` 时，`auto_idle` 自动模式会跳过私有版保护不覆盖；手动调 `POST /api/update/apply` 或 `POST /api/update` 必须显式传 `"allow_private": true`（否则返回 HTTP `400` + `needs_confirm_private: true`）。
- 自升级接口禁止版本降级（当前版本高于目标 Release 时拒绝）；需抢先回退或切到未打 tag 的热更提交时走轨道 B。

### 改动范围与动作矩阵

| 改动 | 发布动作 |
| --- | --- |
| 仅文档、技能或其切版脚本 | 核对差异、静态检查、测试、提交、推送，**不打 tag、不预装、不重启** |
| 仅 Hub 后端或内嵌 Web | 轨道 A 走 `vX.Y.Z` 自升级（可传 `sync_nodes: false` 或随节点同步）；轨道 B 仅更新 Hub，免切 Win，记录 `wlc` 原版本 |
| 涉及节点或双端共享逻辑 | 轨道 A 下 `POST /api/update/apply` 默认 `sync_nodes: true` 在升级 Hub 前先联动空闲 `>=v0.3.0` 节点，`auto_idle` 则在 Hub 升完后经巡检或节点重连补齐（忙碌节点均延后）；轨道 B 或 `<v0.3.0` 节点先暂存 `wlc` 候选，Hub 验收后再切 `wlc` |
| 涉及 `desktop/` | `release.yml` 的 `build-desktop` 会尝试产出 `collie-desk-windows-amd64.exe`（`continue-on-error: true`，需核验资产与校验和），也可在 Win 端独立构建 `collie-desk.exe`；仅改壳无需重启 Hub 或节点 |
| 涉及 `android/` | 若正式 Release 附带 `collie-android.apk` 且 `SHA256SUMS.txt` 含有效哈希，Hub 在 `check`/`apply`/定时巡检时自动同步；手工发布走 `POST /api/client/android/publish` |

### Hub 常驻仓复用、Git 基线与代理约定

- **Hub 常驻仓复用**：Hub 端改码、发版核对与打标签**优先复用常驻仓 `/root/src/collie`**（`--filter=blob:none`，已配身份 `wlc <2642268493@qq.com>`），通过 `git -C /root/src/collie fetch origin main` + `git worktree add` 隔离作业，避免反复在 `/tmp` 浅克隆。worktree 共享 stash，**严禁 `git stash pop/drop/clear`**。推送 `origin/main` 后，若 `/root/src/collie` 主工作区干净且在 `main`，顺手执行 `git -C /root/src/collie merge --ff-only origin/main` 保持同步。
- **起点核对与提交**：用 `git remote -v`、`git status --short --branch`、`git fetch origin main`、`git log --left-right --oneline HEAD...origin/main` 核对线性基线；落后且干净时先 `git merge --ff-only origin/main`，分叉或范围不明先查清。按路径暂存并检查 `git diff --cached`，以 `wlc <2642268493@qq.com>` 提交，记录最终 `git rev-parse HEAD` 的完整 40 位 SHA；私有版本固定 `private-<SHA 前 7 位>`。
- **超时与代理**：所有网络命令设显式超时。HTTPS Git 用 `git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 …`；SSH 设 `ConnectTimeout=15` 并外包 `timeout`。直连 GitHub SSH 失败时，经 `127.0.0.1:18793` + `socat`（**勿用 `nc`**）走 `ssh.github.com:443`，绝不改动 `collie-egress.service` 或 `/root/.ssh/id_ed25519`：

```bash
GIT_TERMINAL_PROMPT=0 \
  GIT_SSH_COMMAND="ssh -i /root/.ssh/id_ed25519 -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o 'ProxyCommand=socat STDIO PROXY:127.0.0.1:%h:%p,proxyport=18793'" \
  timeout 60 git push ssh://git@ssh.github.com:443/Tdcle/collie.git HEAD:main
```

- **推送核验与清理**：常规推送用 `git push origin main`（worktree 分支用 `git push origin HEAD:main`），随即用 `git ls-remote origin refs/heads/main` 核对完整 SHA；拒推时不强推。**如需建独立临时克隆，仍须确认远端推送一致后再清理本次临时目录**。不留本地回滚备份；回滚时从 Git 历史选已验收版本重新构建、部署和复验。

## 2. 开发端单次测试与公开仓 CI

在哪改代码，就在哪测试、提交并推送。开发端在提交前对最终代码跑一次根模块 `go test ./... -count=1`（改动 `desktop/` 时在该独立模块也只跑一次全量），记录开发端、测试结果与完整提交 SHA；代码变动后重新验证。各发布端核对同一已验证 SHA 后只编译/拉取资产、切版和验收，不跨机重复全量测试。发布构建一律 `CGO_ENABLED=0`。

### 公开仓免费 CI（`.github/workflows/ci.yml`）覆盖现状

推送 `main` 后，GitHub Actions 自动跑完 3 个任务：
- `go-race`：`CGO_ENABLED=1 go test -race ./... -count=1` 全量竞态测试。
- `web-check`：`web/js/*.js` 与 `web/quota.js` 逐文件语法检查 + `node scripts/check-web.mjs`。
- `build-check`：`CGO_ENABLED=0` 交叉编译 `linux/amd64` 与 `windows/amd64`。

常规正式发版等 CI 全绿即可，无需在 Hub 重跑 `-race`。**仅当走轨道 B 抢先热更（不等 CI）、开发端是无 CGO 的 Windows 且改动涉及并发、锁或 SQLite 时**，才在 Hub 核对该 SHA 后补跑受影响的 `-race` 小子集并确认命中。**2C/1.8G Hub 严禁全量 `-race`**，避免内存耗尽和 Swap 抖动：

```bash
CGO_ENABLED=1 GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 -v ./internal/collie \
  -run '^(TestChatInboxWriterContention|TestFlushUnlockedAndOrdered)$'
```

改动 Web 时跑 `node scripts/check-web.mjs` 做拼装后冒烟，并逐文件校验语法（`node --check web/js/*.js` 在 Bash 展开后只检查首个文件）：
- Bash：`for f in web/js/*.js web/quota.js; do node --check "$f" || exit 1; done`
- PowerShell：`Get-ChildItem web/js/*.js, web/quota.js | ForEach-Object { node --check $_.FullName; if ($LASTEXITCODE) { throw $_.Name } }`

## 3. 轨道 A：vX.Y.Z 正式发版与方案 A 自升级（首选）

### 3.1 待 CI 全绿后打附注标签并触发 Release

1. 确认目标完整 SHA 已推送 `origin/main` 且 [ci.yml](../../../.github/workflows/ci.yml) 的 `go-race`、`web-check`、`build-check` 全绿。
2. 标签**严格使用纯数字三段式 `vX.Y.Z`**（`internal/collie/updates.go` 的 `parseVersion` 不接受 `-rc1` 等预发布后缀，带后缀的标签不会被自升级识别，尽管 `release.yml` 正则允许）。
3. 在 `/root/src/collie` 核对身份为 `wlc <2642268493@qq.com>`，打附注标签并推送触发 [release.yml](../../../.github/workflows/release.yml)（若在干净 `main` 上希望脚本先复跑单测再打标，也可运行 `sh scripts/release.sh vX.Y.Z`，见 [scripts/release.sh](../../../scripts/release.sh)）：

```bash
TAG=v0.3.x
: "${SHA:?请先设置已验收的完整 40 位 SHA}"
git -C /root/src/collie fetch origin main --tags
git -C /root/src/collie tag -a "$TAG" "$SHA" -m "Collie $TAG"
timeout 60 git -C /root/src/collie push origin "refs/tags/$TAG"
```

### 3.2 核验 Release workflow、资产与 PAT 权限边界

- 确认 `release.yml` 的 `verify`、`build-core`、`publish` 全绿（改动 `desktop/` 时另核对 `build-desktop`；该任务设了 `continue-on-error: true`，失败不会阻断 `publish`）。
- 核验 Release `Collie vX.Y.Z` 资产完整：6 个核心二进制（`collie-linux-amd64`、`collie-linux-arm64`、`collie-darwin-arm64`、`collie-darwin-amd64`、`collie-windows-amd64.exe`、`collie-windows-arm64.exe`）+ `SHA256SUMS.txt`（及等值 `checksums.txt`），以及按需附带的 `collie-desk-windows-amd64.exe` / `collie-android.apk`。
- **PAT 权限边界**：Hub PAT 存于 `/root/.collie/secrets/github.pat`，仅具**只读**权限（缺 `actions: write`），可用于查询 CI/Release 状态并提升 API 限流额度，**不可手动触发 `workflow_dispatch`**；触发 Release 须经 Git 推送 `vX.Y.Z` 标签。严禁将 PAT 写入日志或输出。

### 3.3 调 `POST /api/update/check` 刷新版本元数据

Hub 本机所有者凭据从 `/root/.collie/addr`（无协议补 `http://`）和 `/root/.collie/token` 读取（无 `config.json`，严禁写入日志）。`wlc` 机器凭据请求 `/api/update/*`、`/api/version`、`/api/devices` 均返回 `403`。

内部行为（对齐 `updates.go` 的 `applyGitHubAPIAuth` / `fetchLatestRelease`）：请求 `https://api.github.com/repos/Tdcle/collie/releases/latest` 时自动附带 `/root/.collie/secrets/github.pat`（仅发往 `https://api.github.com`，带 `If-None-Match` ETag 节流）；遇 `403`/`429` 限流或带 PAT `401` 时，自动回退请求 `https://github.com/Tdcle/collie/releases/latest`（不自动跟随重定向）解析 `302` `Location` 提取最新标签（后续校验阶段按标准路径拉取 `SHA256SUMS.txt`）。

```bash
HUB_ADDR="$(tr -d '\r\n' </root/.collie/addr)"
case "$HUB_ADDR" in http://*|https://*) ;; *) HUB_ADDR="http://$HUB_ADDR" ;; esac
TOKEN="$(tr -d '\r\n' </root/.collie/token)"
printf 'header = "Authorization: Bearer %s"\n' "$TOKEN" | \
  curl --fail --silent --show-error --noproxy 127.0.0.1,localhost --max-time 45 \
    -K - -X POST "${HUB_ADDR%/}/api/update/check"
```

要求返回 `ok == true`、`status.latest == "vX.Y.Z"`、`status.last_error == ""`（若 Release 附带 `collie-android.apk`，一并核对 `android.synced`）。注意：`POST /api/update/check` 仅刷新远端 Release 元数据（若含 `collie-android.apk` 则顺带校验上架），不会下载暂存 Hub 二进制、不会写入 `pending_idle_restart`，也不会唤醒后台 `runUpdateLoop` 巡检循环。

### 3.4 空闲态自升级（`auto_idle` 或回合外 `POST /api/update/apply`）

> [!CAUTION]
> **严禁重复登记 `--on-restart` 钩子**：`internal/collie/updates.go` 的 `applyHubUpdate`（服务 `POST /api/update/apply` 与无 `?machine=` 的 `POST /api/update`）和 `tryAutoIdleUpgrade`（`auto_idle` 策略）都会在二进制暂存校验通过且前置空闲检查通过后、排空检查点与替换二进制前，自动调用 `addAutoUpdateRestartTimer` 写入一次性 `on-restart` 唤醒钩子（`Owner: "auto-update"`，`Thread: "chat:main"`）。前置忙碌不会提前写入；写入后若原子排空失败/并发忙碌或替换失败，自动调用 `removeTimerByID` 回滚（`POST /api/update?machine=<id>` 仅升节点，不写 Hub 钩子）。因去重仅匹配 `Owner == "auto-update"` 且文本相同的已启用钩子，**无论走下方路径一、路径二还是人工/外部终端直调，都严禁再手动执行 `collie timer add --on-restart`**，否则重启后 `fireRestartTimers` 会双重唤醒主脑。

**主脑活跃回合内同步直调必返 HTTP `409`**：`require_idle: true` 会在暂存前（`isIdleForAutoUpdate`）和写检查点前（原子 `drainDeliveriesIfIdle`）校验 Hub 全局空闲，要求同时满足：无主脑活跃态（`routerAskedAt` 非零、`routerEngine` 执行中、`routerLaunching`、`handover`、`dream`、`routerRetrying`、`routerDelivering`）、无忙碌助手、无 `queued` 待投递消息、无本机活跃引擎会话。主脑在自身活跃回合内直接同步 `curl` 该接口时，当前回合本身计入活跃任务，必返 HTTP `409`：响应体含 `"busy": true`、`"reason": "<忙碌原因>"`（常见为 `"主脑有活跃回合"` 或 `"主脑引擎正在执行回合"`）、`"error": "当前有活跃任务，已延后重启：<忙碌原因>"`，以及已先执行的 `"nodes"`/`"android"` 同步结果，但 Hub 自身不会暂存或重启（若已有升级持锁，则返 `409` + `{"error":"升级已在进行中，请稍候"}`）。因此主脑发版不得在回合内直接同步调用，须按以下两条标准路径之一执行：

#### 路径一：`auto_idle` 自动模式（常规省心）

适用于 Hub 运行正式版（`is_private == false`，`private-*`/`dev` 会被跳过）、已启用 `update_policy: "auto_idle"`（`#/settings` 或 `POST /api/super/settings`），且无需回合结束瞬间立即同步节点。

完成第 3.3 节 `POST /api/update/check` 后，查询 `GET /api/version` 核对 `policy == "auto_idle"`、`latest == "vX.Y.Z"`、`has_update == true`、`is_private == false`、`last_error == ""`，并按 `pending_idle_restart` 区分状态：
- **`staged_tag == "vX.Y.Z"` 且 `pending_idle_restart == true`**（`idle_block_reason` 指向当前主脑回合等）：后台巡检已下载校验 `.collie-stage-<tag>`，`runUpdateLoop` 已切为每 **1 分钟**（`autoIdlePollInterval`）调 `tryPendingIdleInstall` 复检空闲；**直接结束主脑回合**（无其他忙碌助手或排队消息）即可约 1 分钟内自动平滑升级并唤醒。
- **`staged_tag == ""` 且 `pending_idle_restart == false`**：`POST /api/update/check` 不会唤醒 `runUpdateLoop`（默认每 **1 小时**巡检一次，仅在 Hub 启动 15 秒后或 `POST /api/super/settings` 实际修改 `update_policy`/`update_repo` 时立即唤醒 `wakeCh`）；直接结束回合将等待下一次小时巡检自动暂存并升级。若需数秒内立即完成，改走路径二。

**节点同步时机**：`tryAutoIdleUpgrade` 仅升级 Hub 本身；Hub 升至 `vX.Y.Z` 重启后，落后且空闲的正式版节点在重连时经 `OnNodeConnected`，或在 Hub 启动 15 秒后首检及后续每小时 `runPeriodicCheck` 中经 `syncNodesToRelease` 自动同步（均 `require_idle: true, allow_private: false`，跳过 `private-*`/`dev`，忙碌节点记 `deferred_busy`）。

#### 路径二：`systemd-run` 回合外一次性延时触发 `POST /api/update/apply`

适用于需立即升级、需立即 `sync_nodes: true` 同步双端、未开启 `auto_idle`，或从 `private-*`/`dev` 切回正式版（`ALLOW_PRIVATE=true`）。主脑回合内落盘一次性脚本（`umask 077`、`chmod 700`），脚本执行时读取 `/root/.collie/addr` 与 `/root/.collie/token` 并经 `curl -K -` 从 stdin 传认证头（**token 不进 `systemd-run` 参数、`curl` 命令行参数、临时配置或日志**），使用 `--noproxy 127.0.0.1,localhost`，仅记录非敏感状态，遇 `409` 短暂忙碌最多重试 3 次（间隔 10 秒）。

```bash
TAG=v0.3.x
ALLOW_PRIVATE=false   # 当前为 private-*/dev 切正式版时改为 true
SYNC_NODES=true
RUN_ID="$(date +%Y%m%d-%H%M%S)"
APPLY_UNIT="collie-update-apply-${RUN_ID}"
APPLY_SCRIPT="/tmp/${APPLY_UNIT}.sh"
APPLY_LOG="/tmp/${APPLY_UNIT}.log"

umask 077
cat >"$APPLY_SCRIPT" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
TAG="$1"
LOG_FILE="$2"
ALLOW_PRIVATE="${3:-false}"
SYNC_NODES="${4:-true}"
BODY_FILE="$(mktemp /tmp/collie-update-body.XXXXXX)"
trap 'rm -f -- "$BODY_FILE"' EXIT

HUB_ADDR="$(tr -d '\r\n' </root/.collie/addr)"
case "$HUB_ADDR" in http://*|https://*) ;; *) HUB_ADDR="http://$HUB_ADDR" ;; esac
TOKEN="$(tr -d '\r\n' </root/.collie/token)"
PAYLOAD="{\"version\":\"${TAG}\",\"require_idle\":true,\"allow_private\":${ALLOW_PRIVATE},\"sync_nodes\":${SYNC_NODES}}"

for attempt in 1 2 3; do
  echo "$(date -Is) attempt=${attempt} target=${TAG} allow_private=${ALLOW_PRIVATE} sync_nodes=${SYNC_NODES}" >>"$LOG_FILE"
  CURL_RC=0
  HTTP_CODE="$(printf 'header = "Authorization: Bearer %s"\n' "$TOKEN" | \
    curl --silent --show-error --noproxy 127.0.0.1,localhost --max-time 180 \
      -K - -X POST -H 'Content-Type: application/json' \
      -d "$PAYLOAD" -o "$BODY_FILE" -w '%{http_code}' \
      "${HUB_ADDR%/}/api/update/apply" 2>>"$LOG_FILE")" || CURL_RC=$?
  if [ "$CURL_RC" -ne 0 ]; then
    HTTP_CODE="curl_err_${CURL_RC}"
  fi
  echo "$(date -Is) http=${HTTP_CODE} body=$(cat "$BODY_FILE" 2>/dev/null || true)" >>"$LOG_FILE"
  if [ "$HTTP_CODE" = "200" ]; then
    exit 0
  fi
  if [ "$HTTP_CODE" != "409" ] || [ "$attempt" -eq 3 ]; then
    exit 1
  fi
  sleep 10
done
EOF
chmod 700 "$APPLY_SCRIPT"

systemd-run --unit="$APPLY_UNIT" --on-active=15s --collect \
  /usr/bin/env bash "$APPLY_SCRIPT" "$TAG" "$APPLY_LOG" "$ALLOW_PRIVATE" "$SYNC_NODES"
systemctl list-timers "${APPLY_UNIT}.timer" --no-pager
```

确认定时器已挂表后**立即结束主脑回合**（勿再派活），等待延时触发、Hub 原地重启并由 `auto-update` 钩子自动唤醒；唤醒自检后按第 3.5 节清理本次脚本与状态日志。

#### 人工 / 外部终端（非主脑回合）直接调用参考

外部终端且确认无活跃主脑回合时可直接调用（`POST /api/update/apply` 省略 `sync_nodes` 默认 `true`；无 `?machine=` 的 `POST /api/update` 省略时默认 `false`；当前为 `private-*`/`dev` 时须加 `"allow_private": true`）：

```bash
TAG=v0.3.x
HUB_ADDR="$(tr -d '\r\n' </root/.collie/addr)"
case "$HUB_ADDR" in http://*|https://*) ;; *) HUB_ADDR="http://$HUB_ADDR" ;; esac
TOKEN="$(tr -d '\r\n' </root/.collie/token)"
printf 'header = "Authorization: Bearer %s"\n' "$TOKEN" | \
  curl --silent --show-error --noproxy 127.0.0.1,localhost --max-time 180 \
    -K - -X POST -H 'Content-Type: application/json' \
    -d "{\"version\":\"${TAG}\",\"require_idle\":true,\"sync_nodes\":true}" \
    "${HUB_ADDR%/}/api/update/apply"
```

- **执行链路**：`sync_nodes: true` 先经加密隧道对在线 `>=v0.3.0` 节点下发 `require_idle: true` 升级（节点自行校验 SHA-256、原地替换并重启重连，忙碌节点记 `deferred_busy`），再校验 Hub 空闲并下载校验 Hub 二进制至 `.collie-stage-<tag>`，自动写入 `on-restart` 钩子、原子排空检查点、原子替换 `/root/.local/bin/collie`，返回 `200` 后延迟约 `800ms` 调用 `restartSelf`（Linux systemd 下未设 `COLLIE_SUPERVISED=1` 时走 `syscall.Exec` 原地平滑重启）。

### 3.5 所有者视角核验版本与线上状态

1. 重启唤醒后执行 `systemctl status collie-hub.service --no-pager` 确认 `active`；取 `PID=$(systemctl show collie-hub.service -p MainPID --value)`，确认 `readlink "/proc/$PID/exe"` 严格等于 `/root/.local/bin/collie`（**无 `(deleted)` 后缀**；`syscall.Exec` 原地重启下 `MainPID` 保持不变属正常），且 `/root/.local/bin/collie --version` 输出 `collie vX.Y.Z`。
2. 所有者会话核验 `GET /api/version`（`version == "vX.Y.Z"`、`latest == "vX.Y.Z"`、`has_update == false`、`outdated == []`、`pending_idle_restart == false`、`last_error == ""`）与 `GET /api/devices`（`hub.version == "vX.Y.Z"`，`id == "wlc"` 的 `online == true` 且 `version == "vX.Y.Z"`）。
3. 若 `wlc` 尚未同步（如路径一等待 `OnNodeConnected` 或定时巡检补齐）或先前为 `deferred_busy`，待其空闲后可等待自动补升，或手动调 `POST /api/update?machine=wlc`（请求体 `{"version":"vX.Y.Z","require_idle":true}`，仅升节点、不触发 Hub 重启），再复核 `GET /api/devices`。
4. 冒烟首页与本次变更入口。
5. 若第 3.4 节走了路径二（`systemd-run` 回合外触发），核对状态日志确认无异常后清理本次创建的 `/tmp/collie-update-apply-<RUN_ID>.sh` 与 `/tmp/collie-update-apply-<RUN_ID>.log`。

## 4. 轨道 B：私有快速预装与 Win 静默切版（`private-<sha7>` / `<v0.3.0` 兜底）

### 4.1 Hub 首选脚本预装

完成开发端单测、推送和第 2 节适用的补验后，首选 [scripts/hub-preinstall.sh](../../../scripts/hub-preinstall.sh)。在 `/root/src/collie` 或工作区根目录传入已推送 `origin/main` 的完整 40 位 SHA。**构建助手只预装，绝不重启或调度重启。**

```bash
bash scripts/hub-preinstall.sh "${SHA:?请先设置已推送的完整 SHA}"
```

脚本核对服务主进程及路径，浅克隆 `main`（SSH 直连失败自动经 `127.0.0.1:18793` + `socat` 重试 `ssh.github.com:443`，可设 `HUB_GIT_ROUTE=ssh-proxy` 直接走代理），要求工作区干净且 `HEAD` 等于指定 SHA；编译校验后原子替换 `/root/.local/bin/collie` 并清理临时目录。向主脑交接输出中的 `installed`、`version`、`vcs.revision`、`vcs.modified`、`sha256` 和 `old_main_pid`（旧进程仍在运行）。成功后跳到 4.3，失败即停。

### 4.2 Hub 手动预装（脚本不可用时）

在 Hub 本机建独立克隆或独立 worktree（`HEAD == $SHA` 且 `git status --porcelain` 为空），从仓库根目录执行。版本注入用 `-X main.version=private-<sha7>`，`main.go` 将其传给 `collie.Main`。

```bash
set -euo pipefail
: "${SHA:?请先设置已推送的完整 SHA}"
VERSION="private-${SHA:0:7}"
BIN=/root/.local/bin/collie
PID=$(systemctl show collie-hub.service -p MainPID --value)
test "$(readlink "/proc/$PID/exe")" = "$BIN"
test "$(git rev-parse HEAD)" = "$SHA"
test -z "$(git status --porcelain)"
export PATH="/usr/local/go/bin:$PATH"
# 仅在符合第 2 节补验条件且该 SHA 尚未补验时，先跑受影响的 -race 小子集
STAGE=$(mktemp /root/.local/bin/.collie-release.XXXXXXXX)
trap 'rm -f -- "$STAGE"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=true -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" -o "$STAGE" .
chmod 755 "$STAGE"
test "$("$STAGE" --version)" = "collie $VERSION"
go version -m "$STAGE" | grep -F "vcs.revision=$SHA"
go version -m "$STAGE" | grep -F 'vcs.modified=false'
sha256sum "$STAGE"
mv -f -- "$STAGE" "$BIN"
trap - EXIT
```

向主脑交接完整 SHA、目标版本、SHA-256、旧 PID、校验结果和临时目录。确认远端推送一致后，退出并只清理本次创建的临时目录。

### 4.3 主脑手动登记 `--on-restart` 后延迟重启（仅轨道 B）

**仅在轨道 B 私有预装配合 `systemd-run` 执行 `systemctl restart` 时**，才先手动登记一次性唤醒钩子；确认登记成功，再延迟重启（轨道 A 自升级禁止执行本命令）。失败时查 `collie timer ls` 与调度状态，避免重复登记。

```bash
collie timer add --on-restart "<自检清单>" &&
  systemd-run --on-active=2s systemctl restart collie-hub.service
```

唤醒后核对 `systemctl status collie-hub.service --no-pager` 为 `active`，重新取 `PID=$(systemctl show collie-hub.service -p MainPID --value)`，确认 **PID 已更新**、`readlink "/proc/$PID/exe"` 指向 `/root/.local/bin/collie`、`/root/.local/bin/collie --version` 输出 `collie private-<sha7>`。由所有者会话查 `GET /api/devices`（`hub.version` 等于目标、`wlc` 在线）并冒烟变更入口，通过后再切 `wlc`。

### 4.4 Win 独立克隆编译与静默切换 `wlc`

仅私有热更或 `<v0.3.0` 旧节点走本节（`>=v0.3.0` 正式发版由第 3 节方案 A 自动切版）。

用 `git clone -c core.autocrlf=false -c core.eol=lf --branch main --single-branch https://github.com/Tdcle/collie.git <新临时目录>` 建独立 `.git` 克隆（规避 Win 端 Go 1.25.14 在 linked worktree 省略 `vcs.revision` 与默认 CRLF 检出），超时见第 1 节。在克隆根目录核对 `HEAD` 与 `git status --porcelain` 后构建候选：

```powershell
$ErrorActionPreference = 'Stop'
$kit = Join-Path $env:USERPROFILE 'Documents\Collie-repair-tools'
$env:Path = (Join-Path $kit 'go\bin') + ';' + $env:Path
$env:GOPATH = Join-Path $kit 'gopath'
$env:GOCACHE = Join-Path $kit 'gocache'
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$sha = git rev-parse HEAD
$version = 'private-' + $sha.Substring(0, 7)
$out = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ('collie-build-' + [guid]::NewGuid()))

function Get-CollieBuildHash([string]$Path) {
    $meta = go version -m $Path
    if ($LASTEXITCODE -or -not ($meta -match "^\s*build\s+vcs\.revision=$sha$") -or
        -not ($meta -match '^\s*build\s+vcs\.modified=false$')) { throw "VCS 校验失败 $Path" }
    (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash
}

$winBuild = Join-Path $out 'collie-windows-amd64.exe'
go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=$version" -o $winBuild .
if ($LASTEXITCODE) { throw 'wlc 编译失败' }
if ((& $winBuild --version) -ne "collie $version") { throw 'wlc 版本不符' }
$winHash = Get-CollieBuildHash $winBuild
$pending = Join-Path $env:USERPROFILE ".local\bin\collie-$winHash.pending.exe"
if (-not (Test-Path -LiteralPath $pending)) { [IO.File]::Copy($winBuild, $pending) }
if ((Get-FileHash -LiteralPath $pending -Algorithm SHA256).Hash -ne $winHash) { throw '暂存校验失败' }
```

Hub 验收通过后，在同一克隆根目录使用 [switch-wlc-hidden.vbs](scripts/switch-wlc-hidden.vbs) 和 [switch-wlc.ps1](scripts/switch-wlc.ps1)（保留克隆至任务结束并验收通过）。`wscript.exe` 在 Session 1 延迟 30 秒隐藏启动 VBS 与 PS1；PS1 回查 `Schedule` 服务 PID 或 `taskeng`，核对会话和候选哈希后执行 `daemon stop node`、同卷替换、复核哈希、`daemon start node --` 和 `daemon status node`。勿在发布窗格直接停 daemon、批量杀进程或用普通 `Start-Process` 代替（`taskkill /T` 会连带结束子进程）。

```powershell
$ErrorActionPreference = 'Stop'
$dir = '.agents\skills\collie-dual-release\scripts'
$switchScript = (Resolve-Path -LiteralPath "$dir\switch-wlc.ps1").Path
$hiddenLauncher = (Resolve-Path -LiteralPath "$dir\switch-wlc-hidden.vbs").Path
$session = (Get-Process -Id $PID).SessionId
if ($session -ne 1) { throw '计划任务需在 Session 1 登记' }
if ((Get-FileHash -LiteralPath $pending -Algorithm SHA256).Hash -ne $winHash) { throw '候选不符' }
$taskName = "Collie-Switch-wlc-$winHash"
$user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$taskArgs = '//B //Nologo "{0}" {1} {2}' -f $hiddenLauncher, $winHash, $session
$action = New-ScheduledTaskAction -Execute "$env:SystemRoot\System32\wscript.exe" -Argument $taskArgs
$triggerAt = (Get-Date).AddSeconds(30)
$trigger = New-ScheduledTaskTrigger -Once -At $triggerAt
$settings = New-ScheduledTaskSettingsSet -Hidden -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
Register-ScheduledTask -TaskName $taskName -Principal $principal -Action $action `
    -Trigger $trigger -Settings $settings | Out-Null
Get-ScheduledTask -TaskName $taskName -ErrorAction Stop
```

- 仅确认计划任务未登记且不会触发时，才回退本机 WMI `Win32_Process.Create`，在同一非零用户会话由 `WmiPrvSE` 启动隐藏 PowerShell（`-NoProfile -NonInteractive -WindowStyle Hidden -File "<PS1 绝对路径>" -Sha256 <winHash> -SessionId <session>`），须同时拿到 `ReturnValue=0` 和有效 `ProcessId`（返回 `5` 为拒绝访问）；失败即停并写入 `"$pending.error.log"`，不重复投递。
- 登记并查到任务或确认 WMI 启动后，才用 `collie report` 交接「已调度，待重连核验 wlc」，记录范围、完整 SHA、目标与 Hub 版本、候选路径与哈希、任务名与触发时间或 WMI PID；等待自动触发，窗格中断属预期。
- 重连后回到 Win 主工作区 `git fetch origin main`，复核交接记录、安装哈希与所有者视角 `GET /api/devices`；异常查 `collie-<SHA256>.pending.exe.error.log` 与 `~/.collie/node.log`。用 `Get-ScheduledTaskInfo -TaskName $taskName` 核对结果，确认任务结束、结果为 `0` 且验收通过后执行 `Unregister-ScheduledTask -TaskName $taskName -Confirm:$false`，并清理本次临时克隆与构建目录。

## 5. 客户端壳发布（Win 桌面壳 / Android OTA）

### 桌面壳 `collie-desk.exe`

正式 Release 的 `build-desktop`（`continue-on-error: true`）会尝试产出 `collie-desk-windows-amd64.exe`；若已完整产出且通过 `SHA256SUMS.txt` 校验，可直接下载替换。需本地构建或私有验证时，在 4.4 节的 Win 独立克隆根目录沿用 `desktop/build-win.ps1` 的 GUI 参数并显式加 `-buildvcs=true`（`desktop/go.mod` 为独立模块，根模块测试不覆盖）：

```powershell
$desk = Join-Path $out 'collie-desk.exe'
Push-Location desktop
try {
    go build -buildvcs=true -trimpath -ldflags "-s -w -H=windowsgui" -o $desk .
    if ($LASTEXITCODE) { throw '桌面壳编译失败' }
} finally { Pop-Location }
$deskHash = Get-CollieBuildHash $desk
$pe = [IO.File]::ReadAllBytes($desk)
$header = [BitConverter]::ToInt32($pe, 0x3c)
if ([BitConverter]::ToUInt32($pe, $header) -ne 0x4550 -or
    [BitConverter]::ToUInt16($pe, $header + 4) -ne 0x8664 -or
    [BitConverter]::ToUInt16($pe, $header + 24) -ne 0x20b -or
    [BitConverter]::ToUInt16($pe, $header + 24 + 68) -ne 2) { throw '非 AMD64 PE32+ WINDOWS_GUI' }
```

确认 **PE32+ WINDOWS_GUI** 后记录 `$deskHash`。安装时从托盘退出壳（关闭窗口只会隐藏），替换 `%USERPROFILE%\.local\bin\collie-desk.exe` 后复核哈希并重新打开验收，无需调用节点切版脚本。

### Android 壳 OTA

若将包名和签名一致的 `collie-android.apk` 附入正式 Release 并在 `SHA256SUMS.txt` 登记有效哈希，Hub 在 `POST /api/update/check`、`POST /api/update/apply` 或定时巡检时会自动校验并上架。手工上传则在受信任发布机用所有者凭据调用 HTTPS Hub 的 `POST /api/client/android/publish`，核对返回的 `sha256` 与 `size` 同本地一致（首次从 `v0.1.0` 升级需手动覆盖安装）：

```bash
curl --fail --silent --show-error --max-time 180 -H "Authorization: Bearer ${TOKEN:?}" \
  -F 'apk=@collie-android.apk' -F version_code=2 -F version_name=0.2.0 \
  --form-string 'notes=支持从 Hub 检查并安装更新' "${HUB%/}/api/client/android/publish"
```

## 6. 真 Chrome 双视口只读验收

无界面影响时可跳过。局部样式或文案按第 2 节检查。重大 UI 或交互变更（含合批）在目标版本上线后必须用真 Chrome 验收，优先在 Hub 用原生 CDP 驱动以下无头程序：

```text
/root/.cache/ms-playwright/chromium_headless_shell-1255/chrome-headless-shell-linux64/chrome-headless-shell
```

1. 在 `/tmp` 创建本次专用用户目录，调试端口仅监听回环。先通过所有者会话记录设备列表。Hub 运行 `collie pair`，在登录页兑换一次性浏览器配对码，核对新设备 ID。勿记录配对码、Cookie 或 Bearer。
2. 在**同一连续会话、同一标签页**开启 CDP 的 Runtime、Log 和 Network 监听。用 `Emulation.setDeviceMetricsOverride` 先检查桌面 **1440×900**，用 `Emulation.setEmulatedMedia` 分别模拟 `prefers-color-scheme` 浅色与深色，再切手机 **375×812** 并启用触控。期间不重启、不换配置、不清登录态。
3. 各视口从真实导航查看主对话、已有 Worker、变更入口及弹窗，检查滚动、返回和刷新重连。仅浏览，不发送、不提交、不修改业务数据。按视口和主题记录控制台、请求、截图与元素边界。要求 **0 报错、0 溢出、0 重叠、弹窗居中**。核对页面滚动宽度、关键控件矩形和弹窗相对视口的中心偏差。失败项修复后复验。
4. **验收成功或失败都要撤销临时设备**。用 Hub 所有者凭据对本次新增的浏览器调用 `POST /api/devices/linux-chrome/delete`。若重名分配了 `linux-chrome-2` 等 ID，按实际新增 ID 替换路径，勿删既有设备。复查 `GET /api/devices` 确认撤销，关闭本次 Chrome，清理本次 `/tmp` 用户目录、脚本和截图。

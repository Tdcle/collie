---
name: collie-dual-release
description: 在 Tdcle/collie 单项上线或多项合批发布时使用。采用「双端各自走 GitHub + 本地编译」流程：Win 端验证并仅构建暂存 wlc 后推送 origin/main，Hub 端本机拉取编译上线，Win 端无黑窗 WMI 延迟切换 wlc，重连核验并按需经一次性配对码完成真实 Chrome 双视口验收。
---

# Collie 双端发布

Win 上的 antigravity（`agy`）默认 PATH 找不到 `go.exe`。由 `agy` 写前端，`codex` 独立审查差异、构建、部署和验收。

**核心原则：**
- **双端各自走 GitHub + 本地编译**：Win 端只编 Windows 二进制并推送 `origin/main`，Hub 端本机直接拉取 GitHub 仓库本地编译上线，**彻底取消 Win→Hub 的 SSH/SCP 大文件传输**。
- **单一 `main` 分支**：只在本地 `main` 提交，只推 `Tdcle/collie` 的 `origin/main`，绝不执行 `git merge upstream/main`（见 `docs/UPSTREAM_SYNC.md`）。
- **不留本地回滚备份**：Hub 和 Win 均不保留本地备份文件。如需回滚，从 Git 历史取已验收提交重新走双端构建、部署和复验。
- **外部网络命令必须加显式超时**：所有 `git fetch`/`git push`/`git ls-remote`/`git clone`、`ssh` 等外部网络操作均需配置显式超时（如 `timeout`、`ConnectTimeout`、`http.lowSpeedLimit` + `http.lowSpeedTime`），防止无上限挂起。

## 1. Win 端准备、验证并仅编译暂存 Win 候选

- 用 `git remote -v`、`git status --short --branch`、`git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 fetch origin main`、`git log --oneline origin/main..main` 核对起点。远端领先、分叉或出现计划外提交时先厘清范围。
- 用 `git diff` 和 `git diff --cached` 核对内容，只按任务路径暂存和提交，禁用 `git add -A`。单项形成一个候选提交；批量时在本地 `main` 逐项提交、逐项跑单测，全部通过后以最终 SHA 一起发布。
- 从候选提交的干净 detached worktree 运行测试和构建；该 worktree 内 `git status --porcelain` 应为空。主工作区有他人未暂存改动时保持原样不动，用 `git worktree add --detach <仓库外临时目录> <候选SHA>` 隔离。
- 在该 detached worktree 中运行以下 PowerShell 命令：跑全量 Go 单测与 Web 冒烟测试，**仅编译 Windows 二进制** `collie-windows-amd64.exe`（私有部署沿用 `private-<短SHA>` 作为运行版本），校验版本与 SHA-256 后暂存到同卷的 `C:\Users\26422\.local\bin\collie-<SHA256>.pending.exe`（最终替换会消耗该文件）。任何一步失败即停止后续步骤。

```powershell
$kit = Join-Path $env:USERPROFILE 'Documents\Collie-repair-tools'
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    $env:Path = (Join-Path $kit 'go\bin') + ';' + $env:Path
    $env:GOPATH = Join-Path $kit 'gopath'
    $env:GOCACHE = Join-Path $kit 'gocache'
}
go version
go test ./... -count=1
if ($LASTEXITCODE -ne 0) { throw 'Go 测试失败' }
node scripts/check-web.mjs
if ($LASTEXITCODE -ne 0) { throw 'Web 冒烟测试失败' }

$sha = git rev-parse HEAD
$version = 'private-' + (git rev-parse --short HEAD)
$out = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ('collie-build-' + [guid]::NewGuid()))
$winBuild = Join-Path $out 'collie-windows-amd64.exe'
$env:CGO_ENABLED = '0'
$env:GOARCH = 'amd64'
$env:GOOS = 'windows'
go build -trimpath -ldflags "-s -w -X main.version=$version" -o $winBuild .
if ($LASTEXITCODE -ne 0) { throw 'wlc 编译失败' }
if ((& $winBuild version) -ne "collie $version") { throw 'wlc 候选版本不符' }

$winHash = (Get-FileHash -LiteralPath $winBuild -Algorithm SHA256 -ErrorAction Stop).Hash
$pending = Join-Path $env:USERPROFILE ".local\bin\collie-$winHash.pending.exe"
if (-not (Test-Path -LiteralPath $pending)) { [IO.File]::Copy($winBuild, $pending) }
if ((Get-FileHash -LiteralPath $pending -ErrorAction Stop).Hash -ne $winHash) { throw 'Win 暂存文件校验失败' }
```

- 回到本地 `main` 主工作区，用 `git worktree remove <本次临时目录>` 清理本次 detached worktree，删除 `$out` 临时构建目录，保留上述 `$pending` 暂存文件。用 `git status --porcelain` 核对主工作区状态，他人改动须保留并报告。

## 2. 推送 `origin/main`

- 确认当前分支为 `main`、`git rev-parse HEAD` 等于已验证的完整 `$sha`。
- 带显式超时执行 fetch、push 与远端 SHA 核对。若远端已对齐，直接核验即可；推送被拒时严禁强推。任何一步失败即停止后续步骤，放弃本次发布时清理 `$pending`。

```powershell
$env:GIT_SSH_COMMAND = 'ssh -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3'
git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 fetch origin main
if ($LASTEXITCODE -ne 0) { throw 'git fetch 失败' }
git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 push origin main
if ($LASTEXITCODE -ne 0) { throw 'git push 失败' }
$remoteSha = ((git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 ls-remote origin refs/heads/main) -split '\s+')[0]
if ($remoteSha -ne $sha) { throw "远端 SHA 不符: $remoteSha != $sha" }
```

## 3. Hub 端本地拉取、编译并上线

- 由 **Hub 节点本机**直接通过现有 SSH key（`/root/.ssh/id_ed25519`）浅克隆 `git@github.com:Tdcle/collie.git` 到 `/tmp/collie-hub-build-<短SHA>`，本地编译 Linux 二进制、原子替换 `/root/.local/bin/collie`、重启 `collie-hub.service`、核验运行版本并清理 `/tmp` 目录。**严禁从 Win 端通过 `scp`/`ssh` 传输编译产物到 Hub。**
- 在 Hub 节点执行以下命令（所有外部网络命令均带显式 `timeout` 与 SSH 超时参数）：

```bash
set -euo pipefail
SHA="<完整40位SHA>"
SHORT_SHA="${SHA:0:7}"
VERSION="private-${SHORT_SHA}"
BUILD_DIR="/tmp/collie-hub-build-${SHORT_SHA}"

# 确认当前运行路径为 /root/.local/bin/collie
MAIN_PID="$(systemctl show collie-hub.service -p MainPID --value)"
readlink -f "/proc/${MAIN_PID}/exe"

rm -rf "$BUILD_DIR"
STAGE=""
cleanup() {
  rm -rf "$BUILD_DIR"
  if [ -n "$STAGE" ] && [ -e "$STAGE" ]; then rm -f "$STAGE"; fi
}
trap cleanup EXIT

GIT_SSH_COMMAND="ssh -i /root/.ssh/id_ed25519 -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3" \
  timeout 120 git clone --depth 1 --branch main git@github.com:Tdcle/collie.git "$BUILD_DIR"

cd "$BUILD_DIR"
HEAD_SHA="$(git rev-parse HEAD)"
if [ "$HEAD_SHA" != "$SHA" ]; then
  echo "Hub 拉取的 SHA 不符: $HEAD_SHA != $SHA" >&2
  exit 1
fi

STAGE="$(mktemp /root/.local/bin/.collie-release.XXXXXXXX)"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o "$STAGE" .
if [ "$("$STAGE" version)" != "collie ${VERSION}" ]; then
  echo "Hub 候选版本不符" >&2
  exit 1
fi

chmod 755 "$STAGE"
mv -f "$STAGE" /root/.local/bin/collie
STAGE=""
systemctl restart collie-hub.service
systemctl is-active collie-hub.service
/root/.local/bin/collie version
```

- 绝不改动或重启 `collie-egress.service`，Mihomo 固定监听 `127.0.0.1:18793`。沿用现有 SSH 配置，绝不覆盖 `/root/.ssh/id_ed25519`。不留本地回滚备份。
- 核验 Hub 运行版本：确认 `GET /api/devices` 返回 200 且 `hub.version == $version`。此时 Win 端 `wlc` 仍运行原版本。

## 4. Win 端交接汇报与无黑窗 WMI 延迟切换

- 在可重连的发布线程通过 `collie report` 记下提交范围、完整 `$sha`、目标 `$version`、Win 候选路径与 SHA-256、Hub 实际版本及已核对的远端 SHA，注明「待切换并核验 wlc」。**完成 `collie report` 汇报后才能触发 Win 切换。**
- 使用当前用户已有配对和 HKCU Run 自启配置。在主工作区通过本机 WMI 并传入 `Win32_ProcessStartup{ShowWindow=[uint16]0}` 启动[切换脚本](scripts/switch-wlc.ps1)（确保无黑窗闪烁）。它在同一登录会话、独立于发布窗格的进程树中延迟执行 `collie.exe daemon stop node`、替换文件、`collie.exe daemon start node --` 和 `daemon status node`。窗格内直接停 daemon 可能因 Windows 的 `taskkill /T` 连带退出，普通 `Start-Process` 加隐藏窗口或延迟也不能保证脱离父进程树。

```powershell
$switchScript = (Resolve-Path -LiteralPath '.agents\skills\collie-dual-release\scripts\switch-wlc.ps1' -ErrorAction Stop).Path
$shellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$session = (Get-Process -Id $PID).SessionId
$command = '"{0}" -NoProfile -NonInteractive -WindowStyle Hidden -File "{1}" -Sha256 {2} -SessionId {3}' -f $shellExe, $switchScript, $winHash, $session
$startup = New-CimInstance -ClientOnly -CimClass (Get-CimClass Win32_ProcessStartup) -Property @{ShowWindow=[uint16]0}
$launch = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{
    CommandLine = $command
    ProcessStartupInformation = $startup
} -ErrorAction Stop
if ($launch.ReturnValue -ne 0) { throw "WMI 启动失败 ($($launch.ReturnValue))" }
```

- WMI 返回成功后等待重连并核验，勿重复投递切换命令。正常换版只需重启节点，现有 herdr 可继续使用。若节点停止时连带退出 herdr，Collie 在下次连接时会尝试拉起 `herdr server`。严禁在发布窗格按进程名批量终止 `collie` 或 `herdr`。
- **重连收尾。** Win 切换时发布助手窗格退出属预期中断。重连后由轻量核验助手读取上述交接记录，只做以下核验，**严禁整套重跑发布**：
  - 核对 `GET /api/devices` 返回 200，`hub.version` 与 `devices` 中 `id == "wlc"` 的 `version` 均等于交接的目标 `$version`，且该节点 `online == true`。
  - 在本地 `main` 主工作区带显式超时执行 `git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 fetch origin main`，核对 `git rev-parse HEAD`、`git rev-parse origin/main` 和交接的完整 SHA 三者一致。
  - 若节点迟迟未上线或版本不符，报告实际值，从本机独立终端查候选文件旁的切换错误日志（`collie-<SHA256>.pending.exe.error.log`）和 `~/.collie/node.log`，只处理失败的 Win 步骤；不要再次推送或重新部署 Hub。

## 5. 真 Chrome 双视口验收（涉及界面改动时）

- 若本次发布涉及前端或界面改动，双端重连核验通过后，由 Hub 生成一次性配对码（`collie pair`），供 Win 普通真 **Google Chrome** 登录用户平时访问的 Hub（地址可从 Win 的 `~/.collie/node.json` 仅读 `hub` 字段）。
- 打开 DevTools 的 Console 和 Network，保留日志并刷新页面。桌面 **1440×900** 和手机 **375×812** 各自从实际入口完整走一遍：
  1. 打开主对话，从侧栏或手机导航进入一个已有 Worker 会话，检查消息、滚动、返回和重连后的状态。
  2. 从对应按钮、菜单或实际深链触发本次变更的核心操作，核对结果和手机触控布局。合批时在两个视口逐项验证。
  3. 记录每个视口的入口、操作、结果及 Console 异常、失败请求。仅确认属于历史截图跨机回退查找的预期 404 可放行，记录对应请求；其他未解释的错误须定位并复验。
- 纯后端或文档改动且无界面影响时，可在验收记录中注明跳过 Chrome 双视口验收。

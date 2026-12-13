---
name: collie-dual-release
description: 在 Tdcle/collie 单项上线或多项合批发布时使用。Win 与 Hub 各自通过 GitHub 同步并本地编译，Win 静默延迟切换 wlc，重连后按界面改动范围验收。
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
- 默认用该 SSH 密钥直连 GitHub。若直连报 `Could not resolve hostname github.com`，在 Hub 设置 `export HUB_GIT_ROUTE=ssh-proxy` 后重跑拉取步骤。此路径用 `socat` 经本机 HTTP CONNECT 代理连接 `ssh.github.com:443`，仍用同一密钥，并按已核实的 GitHub 主机密钥校验。Hub 已有该仓库的 HTTPS 凭据时，也可选 `export HUB_GIT_ROUTE=https-proxy`。三条路径共用同一发布 SHA 检查。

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

repo=git@github.com:Tdcle/collie.git
export GIT_SSH_COMMAND="ssh -i /root/.ssh/id_ed25519 -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3"
git_opts=()
case "${HUB_GIT_ROUTE:-direct}" in
  direct) ;;
  ssh-proxy)
    repo=ssh://git@ssh.github.com:443/Tdcle/collie.git
    GIT_SSH_COMMAND+=" -o 'ProxyCommand=socat STDIO PROXY:127.0.0.1:%h:%p,proxyport=18793'"
    ;;
  https-proxy)
    repo=https://github.com/Tdcle/collie.git
    git_opts=(-c http.proxy=http://127.0.0.1:18793)
    ;;
  *) echo "未知的 HUB_GIT_ROUTE: $HUB_GIT_ROUTE" >&2; exit 1 ;;
esac
GIT_TERMINAL_PROMPT=0 timeout 120 git "${git_opts[@]}" clone --depth 1 --branch main "$repo" "$BUILD_DIR"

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

## 4. Win 端静默延迟切换与交接汇报

- 使用当前用户已有配对和 HKCU Run 自启配置。**严禁在未确认切换调度成功前提前执行 `collie report`**，避免调度失败被提前汇报掩盖或漏报。
- **优先使用当前用户一次性隐藏计划任务（Session 1 延迟执行）**调度[切换脚本](scripts/switch-wlc.ps1)（无黑窗闪烁）。在 `codex app-server` 下，WMI `Win32_Process.Create` 易返回退出码 `5`（拒绝访问）或即使返回 PID 仍偶发静默失败，因此以计划任务作为默认主路径，WMI 仅作显式失败回退路径且绝不吞错。脚本在独立于发布窗格的进程树中延迟执行 `collie.exe daemon stop node`、替换文件、`collie.exe daemon start node --` 和 `daemon status node`。窗格内直接停 daemon 可能因 Windows 的 `taskkill /T` 连带退出，普通 `Start-Process` 加隐藏窗口或延迟也不能保证脱离父进程树。

```powershell
$switchScript = (Resolve-Path -LiteralPath '.agents\skills\collie-dual-release\scripts\switch-wlc.ps1' -ErrorAction Stop).Path
$shellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$session = (Get-Process -Id $PID).SessionId
$switchArgs = '-NoProfile -NonInteractive -WindowStyle Hidden -File "{0}" -Sha256 {1} -SessionId {2}' -f $switchScript, $winHash, $session
$errorLog = "$pending.error.log"
$switchMethod = ''
$taskName = "Collie-Switch-wlc-$winHash"
$triggerAt = $null
$wmiPid = $null

# 1) 主路径：当前用户交互会话 1 一次性隐藏计划任务（延迟 30s，留出 collie report 窗口）
$scheduledOk = $false
$scheduleErr = $null
if ($session -eq 1) {
    try {
        $user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
        $principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
        $action = New-ScheduledTaskAction -Execute $shellExe -Argument $switchArgs
        $triggerAt = (Get-Date).AddSeconds(30)
        $trigger = New-ScheduledTaskTrigger -Once -At $triggerAt
        $settings = New-ScheduledTaskSettingsSet -Hidden -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
        Register-ScheduledTask -TaskName $taskName -Principal $principal -Action $action `
            -Trigger $trigger -Settings $settings -Force -ErrorAction Stop | Out-Null
        $registered = Get-ScheduledTask -TaskName $taskName -ErrorAction Stop
        if (-not $registered) { throw "计划任务登记后未查到: $taskName" }
        $scheduledOk = $true
        $switchMethod = "scheduled-task:$taskName@$($triggerAt.ToString('o'))"
    } catch {
        $scheduleErr = $_
        Write-Warning "计划任务登记失败，将回退 WMI: $($_.Exception.Message)"
    }
} else {
    $scheduleErr = "当前会话为 Session $session（非交互会话 1），跳过计划任务主路径"
    Write-Warning $scheduleErr
}

# 2) 回退路径：本机 WMI Win32_Process.Create（必须记录退出码与错误日志，严禁吞错）
if (-not $scheduledOk) {
    $command = '"{0}" {1}' -f $shellExe, $switchArgs
    try {
        $startup = New-CimInstance -ClientOnly -CimClass (Get-CimClass Win32_ProcessStartup) -Property @{ShowWindow=[uint16]0}
        $launch = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{
            CommandLine = $command
            ProcessStartupInformation = $startup
        } -ErrorAction Stop
    } catch {
        $msg = "[$(Get-Date -Format o)] WMI 回退调用异常 (scheduleErr=$scheduleErr): $($_.Exception.Message)"
        $msg | Set-Content -LiteralPath $errorLog -Encoding UTF8
        Write-Error $msg
        throw
    }
    $rv = $launch.ReturnValue
    $wmiPid = $launch.ProcessId
    if ($rv -ne 0 -or -not $wmiPid) {
        $hint = if ($rv -eq 5) { '（退出码 5 = 拒绝访问，常见于 codex app-server 环境）' } else { '' }
        $msg = "[$(Get-Date -Format o)] WMI 启动失败: ReturnValue=$rv$hint, ProcessId=$wmiPid, scheduleErr=$scheduleErr"
        $msg | Set-Content -LiteralPath $errorLog -Encoding UTF8
        Write-Error $msg
        throw $msg
    }
    $switchMethod = "wmi-fallback:pid=$wmiPid"
}
Write-Output "Win 切换已确认调度: $switchMethod"
```

- **确认调度成功后再执行 `collie report`**：只有在上述脚本明确输出 `Win 切换已确认调度: ...`（计划任务已登记核实，或 WMI 回退返回 `ReturnValue=0` 且拿到有效 `ProcessId`）后，才在可重连的发布线程通过 `collie report` 记下提交范围、完整 `$sha`、目标 `$version`、Win 候选路径与 SHA-256、Hub 实际版本、已核对的远端 SHA 及本次切换调度信息（`$switchMethod`），注明「切换已登记，待重连核验 wlc」。
- **若切换调度失败**：立即中止并显式回报错误（包含计划任务失败原因、WMI `ReturnValue` 及 `$errorLog` 路径），**绝不**伪装为「待切换」或静默跳过。
- 调度成功后等待自动触发与重连，勿手动启动任务或重复投递。
- 正常换版只需重启节点，严禁在发布窗格按进程名批量终止 `collie`。
- **重连收尾。** Win 切换时发布助手窗格退出属预期中断。重连后由轻量核验助手读取上述交接记录，只做以下核验，**严禁整套重跑发布**：
  - 核对 `GET /api/devices` 返回 200，`hub.version` 与 `devices` 中 `id == "wlc"` 的 `version` 均等于交接的目标 `$version`，且该节点 `online == true`。
  - 在本地 `main` 主工作区带显式超时执行 `git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 fetch origin main`，核对 `git rev-parse HEAD`、`git rev-parse origin/main` 和交接的完整 SHA 三者一致。
  - 若节点迟迟未上线或版本不符，报告实际值，从本机独立终端查候选文件旁的切换错误日志（`collie-<SHA256>.pending.exe.error.log`）和 `~/.collie/node.log`，只处理失败的 Win 步骤；不要再次推送或重新部署 Hub。
  - 若使用计划任务，按交接记录中的 Win SHA-256 还原 `$taskName = "Collie-Switch-wlc-$winHash"`，用 `Get-ScheduledTaskInfo -TaskName $taskName` 核对本次运行时间和结果。确认任务已结束、结果为 0 且节点验收通过后，用 `Unregister-ScheduledTask -TaskName $taskName -Confirm:$false` 清理本次任务。

## 5. 分级 UI 验收

- **轻量样式或单点小改**（如间距、文案、局部样式）通过 `go test ./... -count=1` 与 `node scripts/check-web.mjs` 即可按上述流程上线，无需配对或双视口验收。
- **重大页面或复杂交互**（如页面重构、导航或跨视图状态变化）必须做真 Chrome 验收。合批中含此类改动时按此档执行。双端重连核验通过后，由 Hub 运行 `collie pair` 生成一次性配对码，在 Win 的真实 **Google Chrome** 打开用户平时访问的 Hub（从 Win 的 `~/.collie/node.json` 仅读 `hub` 字段），配对一次。
- **两个视口必须在单次连续的 Chrome 会话内完成。** 打开 DevTools 的 Console 和 Network，保留日志并刷新页面。先验桌面 **1440×900**，再在同一标签页用设备工具栏切到手机 **375×812**。严禁在两个视口之间退出或重启 Chrome、切换用户配置或清除登录状态；已兑换的配对码无法复用。每个视口均从实际入口完成以下操作：
  1. 打开主对话，从侧栏或手机导航进入一个已有 Worker 会话，检查消息、滚动、返回和重连后的状态。
  2. 从对应按钮、菜单或实际深链触发本次变更的核心操作，核对结果和手机触控布局。合批时在两个视口逐项验证。
  3. 记录每个视口的入口、操作、结果及 Console 异常、失败请求。仅确认属于历史截图跨机回退查找的预期 404 可放行，记录对应请求；其他未解释的错误须定位并复验。
- 纯后端或文档改动且无界面影响时，可在验收记录中注明跳过 Chrome 双视口验收。

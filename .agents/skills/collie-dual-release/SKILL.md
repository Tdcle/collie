---
name: collie-dual-release
description: 在 Tdcle/collie 的 main 分支发布单项或合批改动时使用。按影响范围预装并平滑重启 Hub、静默切换 wlc、独立构建 Windows 桌面壳，核对线上版本并验收 Web。
---

# Collie 双端发布

## 1. 确定发布范围和提交

遵循根目录 `AGENTS.md`。Win 与 Hub 各自从 GitHub 取源码、本机编译，禁用 Win→Hub SSH/SCP。合批取各项所需步骤的并集，按同一完整 SHA 验收。

| 改动 | 发布动作 |
| --- | --- |
| 仅文档或技能 | 核对差异、提交、推送，到此结束 |
| 仅 Hub 后端或内嵌 Web | 更新 Hub，免切 Win，记录 wlc 原版本 |
| 涉及节点或双端共享逻辑 | 先暂存 wlc 候选，Hub 验收通过后再切 wlc |
| 涉及 `desktop/` | 在 Win 单独构建 `collie-desk.exe`，仅改壳时无需重启 Hub 或节点 |

- 用 `git remote -v`、`git status --short --branch`、`git fetch origin main` 和 `git log --left-right --oneline main...origin/main` 核对起点。干净且落后时先 `git merge --ff-only origin/main`。分叉或范围不明先查清，保留无关改动、未跟踪脚本和已有 worktree。
- 只在 `main` 按路径暂存，查 `git diff --cached` 后提交。提交前完成第 2 节开发端验证，记录结果与最终 `git rev-parse HEAD` 的完整 SHA。私有版本固定 `private-<SHA 前 7 位>`，不要依赖 `git rev-parse --short` 的默认长度。
- 所有网络命令设显式超时。HTTPS Git 用 `git -c http.lowSpeedLimit=1 -c http.lowSpeedTime=30 …`，SSH 设 `ConnectTimeout` 并限制总时长。核准后执行 `git push origin main`，再用 `git ls-remote origin refs/heads/main` 核对完整 SHA。拒推时不强推。**确认推送成功且远端一致后，才可清理本次用完的 `/tmp` 临时克隆**。
- 各端在干净构建目录核对 `HEAD` 等于该 SHA、`git status --porcelain` 为空。检查失败就停，不留本地回滚备份。回滚时从 Git 历史选已验收版本重新构建、部署和复验。

## 2. 开发端单次测试与 Win 候选

在哪改代码，就在哪测试、提交并推送。开发端在提交前对最终代码跑一次根模块 `go test ./... -count=1`。涉及桌面壳时，在开发端的 `desktop/` 独立模块也只跑一次全量。记录开发端、测试结果和对应的完整提交 SHA。代码变动后重新验证。各发布端核对同一已验证 SHA 后只编译、切版和验收，不跨机重复全量测试。发布构建一律 `CGO_ENABLED=0`。

仅当开发端是无 CGO 的 Windows 且改动涉及并发、锁或 SQLite 时，推送后在 Hub 核对该 SHA，切版前补跑受影响的 `-race` 小子集并记录结果。按实际改动选择包和精确测试名，检查输出确认命中。2C/1.8G Hub 严禁全量 `-race`，避免内存耗尽和 Swap 抖动。下例仅覆盖写池竞争和状态刷盘。

```bash
CGO_ENABLED=1 GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 -v ./internal/collie \
  -run '^(TestChatInboxWriterContention|TestFlushUnlockedAndOrdered)$'
```

开发端改动 Web 时跑 `node scripts/check-web.mjs` 做拼装后的运行时冒烟，另逐文件验语法。`node --check web/js/*.js` 在 Bash 展开后只检查首个文件。用 `for f in web/js/*.js; do node --check "$f" || exit 1; done`，或在 PowerShell 中执行 `Get-ChildItem web/js/*.js | ForEach-Object { node --check $_.FullName; if ($LASTEXITCODE) { throw $_.Name } }`。

### Win 构建环境

用 `git clone -c core.autocrlf=false -c core.eol=lf --branch main --single-branch https://github.com/Tdcle/collie.git <新临时目录>` 建独立 `.git` 克隆，超时同上。Win 端 Go 1.25.14 在 linked worktree 可能省略 `vcs.revision`，独立克隆可同时避免默认 CRLF 检出和缺失 `vcs.revision`。在克隆根目录核对提交后，按需选下面的构建步骤。输出放在仓库外，验收后清理本次构建目录和临时克隆。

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
```

两种产物都用 `go version -m` 确认 `vcs.revision` 等于完整 SHA、`vcs.modified=false`，并记录 SHA-256。

### wlc 节点

```powershell
$winBuild = Join-Path $out 'collie-windows-amd64.exe'
go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=$version" -o $winBuild .
if ($LASTEXITCODE) { throw 'wlc 编译失败' }
if ((& $winBuild --version) -ne "collie $version") { throw 'wlc 版本不符' }
$winHash = Get-CollieBuildHash $winBuild
$pending = Join-Path $env:USERPROFILE ".local\bin\collie-$winHash.pending.exe"
if (-not (Test-Path -LiteralPath $pending)) { [IO.File]::Copy($winBuild, $pending) }
if ((Get-FileHash -LiteralPath $pending -Algorithm SHA256).Hash -ne $winHash) { throw '暂存校验失败' }
```

记录 `$pending` 与 SHA-256。切版前保留同卷暂存文件，放弃发布时只清理本次候选。

### 桌面壳 collie-desk.exe

`desktop/go.mod` 是独立模块，根模块测试不覆盖。沿用 `desktop/build-win.ps1` 的 GUI 参数，显式加 `-buildvcs=true`，先在临时目录验产物，避免构建时直接覆盖安装文件。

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

确认产物为 **PE32+ WINDOWS_GUI** 后记录 `$deskHash`。安装时从托盘退出壳（关闭窗口只会隐藏），替换 `%USERPROFILE%\.local\bin\collie-desk.exe` 后复核哈希，重新打开验收。无需调用节点切版脚本。

## 3. Hub 预装与平滑重启

### 构建助手只做校验、编译和原子替换

**助手绝不执行 `systemctl restart collie-hub.service`，也不代为调度重启。** 确认远端 SHA 后，在 Hub 本机新建临时目录，优先浅克隆 `--depth=5`，也可用 `--filter=blob:none` 部分克隆。默认直连 GitHub，DNS 失败时设置 `HUB_GIT_ROUTE=ssh-proxy`，经固定出口 `127.0.0.1:18793` 到 `ssh.github.com:443`，必须用 `socat`，勿用 `nc`。Hub 已配置 HTTPS 凭据时也可用 `HUB_GIT_ROUTE=https-proxy`。沿用主机密钥校验，勿动 `collie-egress.service` 或 `/root/.ssh/id_ed25519`。

```bash
set -euo pipefail
: "${SHA:?请先设置已推送的完整 SHA}"
VERSION="private-${SHA:0:7}"
BIN=/root/.local/bin/collie
PID=$(systemctl show collie-hub.service -p MainPID --value)
test "$(readlink "/proc/$PID/exe")" = "$BIN"
DIR=$(mktemp -d /tmp/collie-hub-build.XXXXXXXX)
repo=git@github.com:Tdcle/collie.git
export GIT_SSH_COMMAND="ssh -i /root/.ssh/id_ed25519 -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3"
git_opts=(-c http.lowSpeedLimit=1 -c http.lowSpeedTime=30)
case "${HUB_GIT_ROUTE:-direct}" in
  direct) ;;
  ssh-proxy)
    repo=ssh://git@ssh.github.com:443/Tdcle/collie.git
    GIT_SSH_COMMAND+=" -o 'ProxyCommand=socat STDIO PROXY:127.0.0.1:%h:%p,proxyport=18793'"
    ;;
  https-proxy)
    repo=https://github.com/Tdcle/collie.git
    git_opts+=(-c http.proxy=http://127.0.0.1:18793)
    ;;
  *) exit 1 ;;
esac
GIT_TERMINAL_PROMPT=0 timeout 120 git "${git_opts[@]}" clone --depth=5 --branch main "$repo" "$DIR"
cd "$DIR"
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

向主脑交接完整 SHA、目标版本、SHA-256、旧 PID、校验结果和临时目录。此时旧进程仍在运行。按第 1 节核对推送后，退出克隆目录并只清理本次创建的目录。

### 主脑登记唤醒后再重启

主脑将实际 SHA、版本、旧 PID、冒烟入口和是否切 wlc 写入自检清单，先登记一次性唤醒。确认登记成功，才在 Hub 通过 systemd 延迟重启。失败时查 `collie timer ls` 与调度状态，避免重复登记。

```bash
collie timer add --on-restart "<自检清单>" &&
  systemd-run --on-active=2s systemctl restart collie-hub.service
```

唤醒后核对 `systemctl status collie-hub.service --no-pager` 为 active，重新取 `PID=$(systemctl show collie-hub.service -p MainPID --value)`。确认 PID 已更新，`readlink /proc/$PID/exe` 指向 `/root/.local/bin/collie`，`collie --version` 符合目标。再查在线版本、冒烟首页和本次变更入口，通过后才继续切版。

### 由所有者会话核验版本

Hub 本机从 `/root/.collie/addr` 读地址（无协议补 `http://`），从 `/root/.collie/token` 读 Bearer 凭据，无 `config.json`。仅在本机管理请求中使用，勿写入日志。

wlc 机器凭据请求 `GET /api/devices` 和 `GET /api/version` 均返回 403。由所有者会话查 `GET /api/devices`，要求 200、`hub.version` 等于目标、`devices` 中 `id == "wlc"` 的 `online == true`。切 Win 前或免切时核对 wlc 原版本，切后核对目标版本。

## 4. Win 静默切换 wlc 与重连

回到 **Win 主工作区**，沿用现有配对与 HKCU Run。在 `.agents/skills/collie-dual-release/scripts/` 核对未跟踪的 `switch-wlc-hidden.vbs` 和含本地未提交改动的 [switch-wlc.ps1](scripts/switch-wlc.ps1)。两者须同目录保留，勿删、勿还原。切换前确认本地 PS1 能经 `wscript` 回查 `Schedule` 服务 PID 或 `taskeng`。干净克隆里仅检查直接父进程的版本不支持这条启动链。

用当前用户的 Session 1 一次性隐藏计划任务，延迟 30 秒。`wscript.exe` 隐藏启动 PowerShell，等待脚本退出并返回结果。脚本校验会话、启动链和候选哈希，执行 `daemon stop node`、同卷替换、复核哈希，再执行 `daemon start node --` 和 `daemon status node`。勿在发布窗格直接停 daemon、批量杀进程或用普通 `Start-Process` 代替，`taskkill /T` 会连带结束子进程。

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

- 仅在确认计划任务未登记且不会触发时，才回退本机 WMI `Win32_Process.Create`。在同一非零用户会话由 `WmiPrvSE` 启动隐藏 PowerShell，参数为 `-NoProfile -NonInteractive -WindowStyle Hidden -File "<PS1 绝对路径>" -Sha256 <winHash> -SessionId <session>`。须同时拿到 `ReturnValue=0` 和有效 `ProcessId`，返回 5 表示拒绝访问。失败即停，将调度错误与返回值写入 `"$pending.error.log"` 并报告路径，不重复投递。
- 计划任务登记并查到，或 WMI 启动确认后，才用 `collie report` 交接「已调度，待重连核验 wlc」，记录提交范围、远端完整 SHA、目标与 Hub 实际版本、候选路径和哈希、任务名与触发时间或 WMI PID。等待自动触发，窗格中断属预期。
- 重连后先 `git fetch origin main`，只复核交接记录、`main` 与 `origin/main` 的 SHA、安装哈希和第 3 节所有者视角的版本与在线态。异常查 `collie-<SHA256>.pending.exe.error.log` 与 `~/.collie/node.log`，只处理失败步骤。用 `Get-ScheduledTaskInfo -TaskName $taskName` 核对本次运行时间及结果。任务已结束、结果为 0 且验收通过后，执行 `Unregister-ScheduledTask -TaskName $taskName -Confirm:$false`。

## 5. 真 Chrome 双视口只读验收

无界面影响时可跳过。局部样式或文案按第 2 节检查。重大 UI 或交互变更（含合批）在目标版本上线后必须用真 Chrome 验收，优先在 Hub 用原生 CDP 驱动以下无头程序。

```text
/root/.cache/ms-playwright/chromium_headless_shell-1255/chrome-headless-shell-linux64/chrome-headless-shell
```

1. 在 `/tmp` 创建本次专用用户目录，调试端口仅监听回环。先通过所有者会话记录设备列表。Hub 运行 `collie pair`，在登录页兑换一次性浏览器配对码，核对新设备 ID。勿记录配对码、Cookie 或 Bearer。
2. 在**同一连续会话、同一标签页**开启 CDP 的 Runtime、Log 和 Network 监听。用 `Emulation.setDeviceMetricsOverride` 先检查桌面 **1440×900**，用 `Emulation.setEmulatedMedia` 分别模拟 `prefers-color-scheme` 浅色与深色，再切手机 **375×812** 并启用触控。期间不重启、不换配置、不清登录态。
3. 各视口从真实导航查看主对话、已有 Worker、变更入口及弹窗，检查滚动、返回和刷新重连。仅浏览，不发送、不提交、不修改业务数据。按视口和主题记录控制台、请求、截图与元素边界。要求 **0 报错、0 溢出、0 重叠、弹窗居中**。核对页面滚动宽度、关键控件矩形和弹窗相对视口的中心偏差。失败项修复后复验。
4. **验收成功或失败都要撤销临时设备**。用 Hub 所有者凭据对本次新增的浏览器调用 `POST /api/devices/linux-chrome/delete`。若重名分配了 `linux-chrome-2` 等 ID，按实际新增 ID 替换路径，勿删既有设备。复查 `GET /api/devices` 确认撤销，关闭本次 Chrome，清理本次 `/tmp` 用户目录、脚本和截图。

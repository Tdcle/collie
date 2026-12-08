---
name: collie-dual-release
description: 在 Tdcle/collie 单项上线或多项合批发布时使用。从本地 main 构建双端，部署 Hub，经真实 Chrome 双视口验收后推送 origin/main，最后独立切换 Windows wlc 并核验。
---

# Collie 双端发布

Win 上的 antigravity（`agy`）默认 PATH 找不到 `go.exe`。由 `agy` 写前端，`codex` 独立审查差异、构建、部署和验收。

## 1. 确定提交范围并测试

- 只在本地 `main` 提交，只推 `Tdcle/collie` 的 `origin/main`。用 `git remote -v`、`git status --short --branch`、`git fetch origin main`、`git log --oneline origin/main..main` 核对起点。远端领先、分叉或出现计划外提交时，先厘清范围。绝不执行 `git merge upstream/main`（见 `docs/UPSTREAM_SYNC.md`）。
- 用 `git diff` 和 `git diff --cached` 核对内容，只按任务路径暂存和提交，禁用 `git add -A`。单项形成一个候选提交。批量时在本地 `main` 逐项提交、逐项跑单测；全部通过后才部署最终 SHA，一起验收、一次推送。
- 从候选提交的干净 worktree 运行测试和构建；`git status --porcelain` 应为空。有他人改动时保留原工作区，用 `git worktree add --detach <仓库外临时目录> <候选SHA>` 隔离。在该目录运行以下 PowerShell 命令。任何一步失败即停止后续步骤。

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
```

## 2. 从同一 SHA 构建两端

在专用 PowerShell 会话执行，交叉编译变量只对本会话生效。沿用 `scripts/release.sh` 的编译参数；直接运行该脚本会走 GitHub 标签发布流程。私有部署沿用 `private-<短SHA>` 作为运行版本。

```powershell
$sha = git rev-parse HEAD
$version = 'private-' + (git rev-parse --short HEAD)
$out = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ('collie-build-' + [guid]::NewGuid()))
$hubBuild = Join-Path $out 'collie-linux-amd64'
$winBuild = Join-Path $out 'collie-windows-amd64.exe'
$env:CGO_ENABLED = '0'
$env:GOARCH = 'amd64'
$env:GOOS = 'linux'
go build -trimpath -ldflags "-s -w -X main.version=$version" -o $hubBuild .
if ($LASTEXITCODE -ne 0) { throw 'Hub 编译失败' }
$env:GOOS = 'windows'
go build -trimpath -ldflags "-s -w -X main.version=$version" -o $winBuild .
if ($LASTEXITCODE -ne 0) { throw 'wlc 编译失败' }
if ((& $winBuild version) -ne "collie $version") { throw 'wlc 候选版本不符' }
```

## 3. 部署 Hub 并核验运行版本

**Linux Hub** 使用 SSH 别名 `collie-ecs`，系统级单元为 `collie-hub.service`。先用 `systemctl show collie-hub.service -p MainPID` 和 `readlink -f /proc/<MainPID>/exe` 确认运行路径为 `/root/.local/bin/collie`。上传到同目录临时文件，核对 SHA-256 后原子替换，仅重启 Hub。

```powershell
$stage = ssh collie-ecs 'mktemp /root/.local/bin/.collie-release.XXXXXXXX'
if ($LASTEXITCODE -ne 0) { throw 'Hub 临时文件创建失败' }
scp $hubBuild "collie-ecs:$stage"
if ($LASTEXITCODE -ne 0) { throw 'Hub 上传失败' }
$digest = (Get-FileHash -LiteralPath $hubBuild -Algorithm SHA256).Hash.ToLowerInvariant()
ssh collie-ecs "echo '$digest  $stage' | sha256sum -c - && chmod 755 '$stage' && mv -f '$stage' /root/.local/bin/collie && systemctl restart collie-hub.service && systemctl is-active collie-hub.service"
if ($LASTEXITCODE -ne 0) { throw 'Hub 校验、替换或重启失败' }
```

绝不改动或重启 `collie-egress.service`，Mihomo 固定监听 `127.0.0.1:18793`。沿用现有 SSH 配置，绝不覆盖 `/root/.ssh/id_ed25519`。

在已登录的 Hub 打开「设备与节点」，用新请求确认 `GET /api/devices` 返回 200 且 `hub.version == $version`。此时 wlc 仍运行原版本，保留节点和 herdr 供 Chrome 验收使用。

## 4. 真实 Chrome 双视口验收

用已登录的 **Google Chrome** 打开用户平时访问的 Hub（地址可从 Win 的 `~/.collie/node.json` 仅读 `hub` 字段）。打开 DevTools 的 Console 和 Network，保留日志并刷新页面。桌面 **1440×900** 和手机 **375×812** 各自从实际入口完整走一遍：

1. 打开主对话，从侧栏或手机导航进入一个已有 Worker 会话，检查消息、滚动、返回和重连后的状态。
2. 从对应按钮、菜单或实际深链触发本次变更的核心操作，核对结果和手机触控布局。合批时在两个视口逐项验证。
3. 记录每个视口的入口、操作、结果及 Console 异常、失败请求。仅确认属于历史截图跨机回退查找的预期 404 可放行，记录对应请求；其他未解释的错误须定位并复验。

## 5. 暂存 Win 候选、清理临时文件并推送

在运行中的 `collie.exe` 旁暂存同卷候选文件，记下 SHA-256。最终替换会消耗该文件。Hub 和 Win 均不留本地回滚备份。如需回滚，从 Git 历史取已验收提交重新构建、部署和复验双端。

```powershell
$winHash = (Get-FileHash -LiteralPath $winBuild -Algorithm SHA256 -ErrorAction Stop).Hash
$pending = Join-Path $env:USERPROFILE ".local\bin\collie-$winHash.pending.exe"
if (-not (Test-Path -LiteralPath $pending)) { [IO.File]::Copy($winBuild, $pending) }
if ((Get-FileHash -LiteralPath $pending -ErrorAction Stop).Hash -ne $winHash) { throw 'Win 暂存文件校验失败' }
```

1. 回到本地 `main` 主工作区，用 `git worktree remove <本次临时目录>` 清理本次创建的 detached worktree，清理本次构建目录和残留的 Hub 上传临时文件。保留上述待替换文件。用 `git status --porcelain` 确认主工作区干净，遇到他人改动须保留并报告。
2. 确认当前分支为 `main`、`git rev-parse HEAD` 等于已验收的完整 `$sha`。执行 `git fetch origin main`，重查远端基线和待推提交范围。通过后执行一次 `git push origin main`。若远端已对齐，直接核验即可。
3. 用 `git ls-remote origin refs/heads/main` 核对远端完整 SHA 等于 `$sha`。清理、工作区或远端核验失败均在切换 Win 前停止，推送被拒时严禁强推。放弃本次切换时清理本次候选文件。
4. 在可重连的发布线程记下提交范围、完整 SHA、目标 `$version`、Win 候选路径和 SHA-256、Hub 实际版本、双视口验收结果及已核对的远端 SHA，注明「待切换并核验 wlc」。完成交接后才能停 Win 进程。

## 6. 最后切换 Windows wlc

使用当前用户已有配对和 HKCU Run 自启配置。在主工作区用本机 WMI 启动[切换脚本](scripts/switch-wlc.ps1)。它在同一登录会话、独立于窗格的进程树中延迟执行 `collie.exe daemon stop node`、替换文件、`collie.exe daemon start node --` 和 `daemon status node`。窗格内直接停 daemon 可能因 Windows 的 `taskkill /T` 连带退出，普通 `Start-Process` 加隐藏窗口或延迟也不能保证脱离父进程树。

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

WMI 返回成功后等待重连并核验，勿重复投递切换命令。正常换版只需重启节点，现有 herdr 可继续使用。若节点停止时连带退出 herdr，Collie 在下次连接时会尝试拉起 `herdr server`。严禁在发布窗格按进程名批量终止 collie 或 herdr。

**重连收尾。** Win 切换时发布助手窗格退出属预期中断。重连后由轻量核验助手读取上述交接记录，只做以下核验。**严禁整套重跑发布。**

- 在已登录的 Hub 刷新「设备与节点」，等 wlc 重连后查看新返回的 `GET /api/devices`。须为 200，`hub.version` 与 `devices` 中 `id == "wlc"` 的 `version` 均等于交接的目标版本，且该节点 `online == true`。
- 在本地 `main` 主工作区执行 `git fetch origin main`，核对 `git rev-parse HEAD`、`git rev-parse origin/main` 和交接的完整 SHA 三者一致，且 `git status --porcelain` 为空。通过后回报双端实际版本、节点在线状态及 SHA。
- 若节点迟迟未上线或版本不符，报告实际值，从本机独立终端查候选文件旁的切换错误日志和 `~/.collie/node.log`，只处理失败的 Win 步骤。仓库状态不符则报告差异。不要再次推送或部署 Hub。

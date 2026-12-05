---
name: collie-dual-release
description: 在 Tdcle/collie 单项上线或多项合批发布时使用。从本地 main 构建 Linux Hub 和 Windows wlc，部署后核对运行版本，通过真实 Chrome 双视口验收，再一次推送 origin/main。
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

## 3. 部署并核验运行版本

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

**Windows wlc** 使用当前用户的隐藏 daemon 和已有配对，登录自启由 HKCU Run 调用 `.collie\autostart-node.vbs`。在能跨节点断连继续执行的本机 PowerShell 中，先停 daemon 释放文件锁，再替换并启动。

```powershell
$bin = Join-Path $env:USERPROFILE '.local\bin\collie.exe'
& $bin daemon stop node
if ($LASTEXITCODE -ne 0) { throw 'wlc 停止失败' }
Copy-Item -LiteralPath $winBuild -Destination $bin -Force -ErrorAction Stop
if ((Get-FileHash $bin).Hash -ne (Get-FileHash $winBuild).Hash) { throw 'wlc 文件校验失败' }
& $bin daemon start node --
if ($LASTEXITCODE -ne 0) { throw 'wlc 启动失败' }
& $bin daemon status node
if ($LASTEXITCODE -ne 0) { throw 'wlc daemon 未运行' }
```

等待节点重连。在已登录的 Hub 打开「设备与节点」，检查 `GET /api/devices` 返回 200、`hub.version == $version`，且 `devices` 中 `id == "wlc"` 的记录同时满足 `online == true`、`version == $version`。记录完整候选 SHA 和两个运行版本。Hub 或 Win 均不留本地回滚备份目录；需要回滚时从 Git 历史取已验收提交，重新构建、部署并复验双端。

## 4. 真实 Chrome 双视口验收

用已登录的 **Google Chrome** 打开用户平时访问的 Hub（地址可从 Win 的 `~/.collie/node.json` 仅读 `hub` 字段）。打开 DevTools 的 Console 和 Network，保留日志并刷新页面。桌面 **1440×900** 和手机 **375×812** 各自从实际入口完整走一遍：

1. 打开主对话，从侧栏或手机导航进入一个已有 Worker 会话，检查消息、滚动、返回和重连后的状态。
2. 从对应按钮、菜单或实际深链触发本次变更的核心操作，核对结果和手机触控布局。合批时在两个视口逐项验证。
3. 记录每个视口的入口、操作、结果及 Console 异常、失败请求。仅确认属于历史截图跨机回退查找的预期 404 可放行，记录对应请求；其他未解释的错误须定位并复验。

## 5. 验收后推送

回到本地 `main`，核对 `git rev-parse main` 仍为已验收的完整 `$sha`，重查远端基线和待推提交范围。全部通过后只执行一次 `git push origin main`，再用 `git ls-remote origin refs/heads/main` 核对远端完整 SHA 等于 `$sha`。推送被拒或 SHA 不符时停止并报告差异，禁止强推。清理本次临时 worktree、构建产物和残留上传临时文件；回报提交范围、双端运行版本、两个视口结果与远端 SHA。

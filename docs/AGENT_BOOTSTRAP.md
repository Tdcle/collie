# Agent 起盘手册：从零到一迁移 Collie

> 写给**新环境里的 Agent**：照本手册的 5 步顺序执行，即可在一台全新的 Linux 云主机上复现「Hub + HTTPS + 首个节点 + 桌面壳 / Android 壳 + 持续更新」整套环境。
> 仓库里**只有占位符**，所有真实地址、账号与密钥都由人工在运行时提供，**绝不入库**。

## 0. 约定

| 占位符 | 含义 |
|---|---|
| `<hub-host>` | 指向 Hub 的 DNS 名（推荐）或公网 IP，用于 HTTPS、配对二维码与飞书深链 |
| `<hub-port>` | Hub 在本机回环上的监听端口（自选空闲端口，由反向代理转发） |
| `<service-user>` / `<service-home>` | 运行 Hub 的 Linux 账号及其家目录 |
| `<install-dir>` | 存放 `collie` 二进制的目录，例如 `<service-home>/.local/bin` |
| `<pairing-code>` | 节点配对码（Hub 现场生成，一次性） |
| `<machine-name>` | 节点在控制台里显示的名字 |

执行原则：

1. 每一步先看「验收」再进入下一步；任何一步失败就停下来排查，不要跳步。
2. 凭据只经环境变量或交互输入传递，不写入仓库文件、不进命令历史之外的日志、不贴进对话。
3. 本手册只涉及**新环境**。对已有现网 Hub 的升级与重启，请改走 [`.agents/skills/collie-dual-release/SKILL.md`](../.agents/skills/collie-dual-release/SKILL.md)。

## 1. 最小人工凭据清单（全部**绝不入库**）

下面的东西必须由人提供或在现场交互完成，Agent 不应自行生成或猜测：

| 凭据 / 前置 | 用途 | 必需 | 备注 |
|---|---|---|---|
| Hub 主机的 SSH 登录与 `sudo` 权限 | 安装 systemd、Caddy | 必需 | 仅用于起盘，不写入 Collie |
| DNS 名（或公网 IP）+ 放行 80/443 | HTTPS 证书签发与访问 | 必需 | 对应 `<hub-host>` |
| 拉取源码的 GitHub 权限（SSH 密钥或 HTTPS 令牌） | 克隆私有 fork | 按需 | 公开仓库无需；密钥只放在运行 Git 的账号下 |
| Hub 访问令牌 `token` | 所有者登录、CLI、发布 OTA | 自动生成 | 首次 `collie serve` 写入 `$COLLIE_HOME/token`（权限 600），**不要复制进仓库或对话** |
| 节点配对码 | 把电脑加入 Hub | 现场生成 | `collie pair --computer`，一次性，用完即废 |
| 引擎登录态（`codex`、`agy`） | 节点原生驱动 | 必需（至少一个） | 在**节点本机**交互登录，Collie 不接触账号密码 |
| GitHub 只读 PAT | 控制台里浏览私有仓库 / PR / Issue | 可选 | 只授只读权限，粘贴进 `#/settings`，Hub 验证后加密保存 |
| 飞书 `lark-cli` 登录 或 群机器人 Webhook URL | 单向通知 | 可选 | Webhook URL 等同密钥，视同凭据 |
| 出口代理地址 | Hub 无法直连 GitHub / 模型网关时 | 可选 | 写进 systemd 单元的环境变量，不写进仓库 |
| Android 签名密钥库 | 保证 OTA 升级签名一致 | 发布 APK 时必需 | 仓库不含发布签名配置；沿用同一把密钥，妥善离线备份 |

## 2. 5 步起盘

### 步骤 ① 编译 Hub，配置 systemd 与 Caddy HTTPS

前置：Linux amd64/arm64、`git`、Go 1.25+、Caddy 2.x（从发行版或官方源安装）。

```bash
# 变量：把右侧换成你的真实取值（只在当前 shell 中使用）
export SVC_USER=...  SVC_HOME=...  INSTALL_DIR="$SVC_HOME/.local/bin"
export HUB_HOST=...  HUB_PORT=...

git clone https://github.com/Tdcle/collie.git "$SVC_HOME/collie" && cd "$SVC_HOME/collie"
mkdir -p "$INSTALL_DIR"
CGO_ENABLED=0 go build -buildvcs=true -trimpath \
  -ldflags "-s -w -X main.version=private-$(git rev-parse --short=7 HEAD)" \
  -o "$INSTALL_DIR/collie" .
"$INSTALL_DIR/collie" --version

# 渲染 systemd 单元（模板见 deploy/systemd/collie-hub.service.example）
sed -e "s|<service-user>|$SVC_USER|g" -e "s|<service-home>|$SVC_HOME|g" \
    -e "s|<install-dir>|$INSTALL_DIR|g" -e "s|<hub-port>|$HUB_PORT|g" \
    -e "s|<hub-host>|$HUB_HOST|g" -e "s|<github-owner>/<github-repo>|Tdcle/collie|g" \
    deploy/systemd/collie-hub.service.example | sudo tee /etc/systemd/system/collie-hub.service >/dev/null
sudo grep -vE '^\s*#' /etc/systemd/system/collie-hub.service | grep -nE '<[a-z][a-z-]*>' && echo "仍有占位符未替换" || echo "占位符已清零"

# 渲染 Caddyfile（模板见 deploy/caddy/Caddyfile.example；如已有 Caddy 站点，合并 site 块而不是覆盖）
sed -e "s|<hub-host>|$HUB_HOST|g" -e "s|<hub-port>|$HUB_PORT|g" \
    deploy/caddy/Caddyfile.example | sudo tee /etc/caddy/Caddyfile >/dev/null
caddy validate --config /etc/caddy/Caddyfile

sudo systemctl daemon-reload
sudo systemctl enable --now collie-hub.service
sudo systemctl reload caddy || sudo systemctl restart caddy
```

需要出口代理时，取消 `collie-hub.service` 里 `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` 三行注释并填入代理地址，再 `daemon-reload` 后重启；`NO_PROXY` 必须保留回环地址。

**验收**

```bash
systemctl is-active collie-hub.service                 # active
curl -fsS -o /dev/null -w '%{http_code}\n' "https://$HUB_HOST/"   # 200（登录页），证书由 Caddy 自动签发
TOKEN=$(sudo -u "$SVC_USER" cat "$SVC_HOME/.collie/token")        # 仅在受信任终端使用，勿打印到日志
curl -fsS -H "Authorization: Bearer $TOKEN" "https://$HUB_HOST/api/version"   # 返回 version
```

事件流必须零缓冲：用浏览器打开控制台，登录后发一条消息，回复应逐段出现而不是整块弹出；若整块弹出，检查 Caddyfile 是否保留 `flush_interval -1` 且没有启用 `encode`。

### 步骤 ② 配对并常驻首个 Win / Linux 节点

在 Hub 上生成一次性配对码：

```bash
sudo -u "$SVC_USER" env COLLIE_HOME="$SVC_HOME/.collie" "$INSTALL_DIR/collie" pair --computer
```

也可以在控制台「设备与节点 → 接入一台新电脑」获取。然后在目标电脑上执行。

**Linux 节点**（需 `loginctl enable-linger <user>` 才能在无人登录时随开机常驻）：

```bash
curl -fsSL https://raw.githubusercontent.com/Tdcle/collie/main/docs/install.sh | \
  sh -s -- node --hub "https://$HUB_HOST" --code '<pairing-code>' --name '<machine-name>'
```

**Windows 节点**（PowerShell，源码编译见 [README](../README.md#2-接入-windows-节点)）：

```powershell
& "$HOME\.local\bin\collie.exe" node --hub "https://<hub-host>" --code "<pairing-code>" --name "<machine-name>"
```

Windows 首次配对成功后会自动启动守护进程并登记登录自启。若更偏好「计划任务」形式（可见、可延迟、失败自动重试），改用 [`deploy/windows/register-node-task.ps1.example`](../deploy/windows/register-node-task.ps1.example)：复制为 `register-node-task.ps1` 后运行 `.\register-node-task.ps1 -RunNow`。

必须核对的三件事：

1. **`node.lock` 独占**：节点数据目录（默认 `~/.collie`，或 `COLLIE_HOME`）里的 `node.lock` 保证同一目录只有一个节点进程。重复启动会因冲突以退出码 `79` 结束且守护进程不再重试；设备被撤销则退出码为 `78`。看到 `79` 先找出持锁进程，不要反复拉起。
2. **引擎 CLI 探测**：节点以服务身份运行时，`PATH` 里必须能找到要使用的引擎。在**同一账号、同一环境**执行 `codex --version`、`agy --version`；缺失则安装并登录，随后在控制台「设备」页确认该节点上报了对应引擎能力。
3. **Windows 短路径 worktree**：Windows 节点会把隔离 worktree 放在 `<盘符>:\cw\w-*` 的短路径下以避开 260 字符限制；确认该盘符有写权限且未被安全软件拦截。

**验收**

```bash
collie daemon status node                                   # 节点所在电脑上：running
curl -fsS -H "Authorization: Bearer $TOKEN" "https://$HUB_HOST/api/devices"   # 新节点 online=true
```

### 步骤 ③ 配置身份卡、工作流档位、GitHub PAT 与飞书单向推送

全部在控制台 `#/settings` 完成（接口见 [GITHUB_API.md](GITHUB_API.md)），保存后立即生效：

1. **主脑位置与模型**：手动选择主脑所在电脑、Agent 与模型。这是人工决策，Collie 不会静默切换或自动降级；切换主脑前先确认目标节点在线。
2. **身份卡（Roles）**：为常用分工建立身份卡（名称、默认电脑、Agent 类型、模型与思考强度、沙盒与权限上限）。之后在输入框用 `@` 补全即可指定。
3. **工作流档位**：选择「快速 / 严谨 / 自定义」，并为方案与摸底、会话分工、测试力度、上线核验、界面验收 5 个环节分别设档。
4. **GitHub 只读 PAT（可选）**：在「GitHub 凭据」卡片粘贴，Hub 先验证再加密保存；未配置时仍可匿名读公开仓库。
5. **飞书单向推送（可选）**：二选一或并用——在 Hub 主机安装并登录 `lark-cli`（`npm i -g @larksuite/cli` 后按其向导登录）；或在通知设置里填群机器人 Webhook URL。点击「发送测试通知」确认到达。只做推送，不接收飞书消息。
6. **仓库约定留在仓库**：每个业务仓库的工程约定与技能放进它自己的 `AGENTS.md` 与 `.agents/skills/`，Hub 记忆只服务主脑。

**验收**：控制台「设置」中各卡片保存后刷新仍在；测试通知送达；在输入框「项目」胶囊里能看到已登记项目并选择分支。

### 步骤 ④ 编译桌面壳与 Android 壳并上架首版 OTA（可选）

**Windows 桌面壳**（在 Windows 节点所在电脑上；需要系统自带 WebView2 运行时）：

```powershell
cd <repo>\desktop
.\build-win.ps1 -DesktopShortcut     # 产物：%USERPROFILE%\.local\bin\collie-desk.exe
collie-desk.exe                      # 默认加载本机代理地址
```

`build-win.ps1` 假定 Go 位于脚本里写的工具目录；若你的 Go 在 `PATH` 中，直接用 README 中的 `go build ... -H=windowsgui` 命令即可。

**Android 壳**（需要 JDK 17 与 Android SDK 35，路径用环境变量传入，不要提交 `local.properties`）：

```bash
cd android && ./gradlew --no-daemon :app:testDebugUnitTest :app:assembleDebug
# 产物：android/app/build/outputs/apk/debug/app-debug.apk
```

仓库不含发布签名配置：默认产物由构建机的 Android debug 密钥库签名。**OTA 要求每个版本签名一致**，因此请固定一台构建机或把同一份密钥库妥善带到新构建机，换密钥会导致手机端拒绝安装。首个版本可直接上架；之后每次发布递增 `versionCode`。

上架首版 OTA（所有者令牌，HTTPS Hub；APK 上限 64 MiB）：

```bash
curl --fail --silent --show-error --max-time 180 -H "Authorization: Bearer ${TOKEN:?}" \
  -F 'apk=@android/app/build/outputs/apk/debug/app-debug.apk' \
  -F version_code=1 -F version_name=0.1.0 \
  --form-string 'notes=首个 Hub 直连版本' \
  "https://${HUB_HOST}/api/client/android/publish"
```

返回的 `sha256` 与 `size` 必须和本地文件一致。手机首次从旧包升级需手动覆盖安装一次，之后壳在前台会按至少 10 分钟间隔自动检查更新；长按桌面图标「检查更新」可立即检查。

**验收**：带所有者令牌请求 `GET /api/client/android/latest`，返回刚上架的版本；手机浏览器登录 Hub 并添加到主屏，或安装 APK 后能直连 Hub。

### 步骤 ⑤ 接入持续自更新与健康巡检

1. **读取仓库约定**：新环境的 Agent 先读根目录 [`AGENTS.md`](../AGENTS.md)（工程约定、校验命令、自研红线）与 [`.agents/skills/collie-dual-release/SKILL.md`](../.agents/skills/collie-dual-release/SKILL.md)（双端发布流程）。之后的所有升级都走这套流程：开发端单次测试 → 推送 → 各端按同一完整 SHA 本机编译 → 先预装、再由主脑登记唤醒、最后延迟重启。
2. **预装脚本参数化**：`scripts/hub-preinstall.sh` 与技能中的手动预装示例沿用了原 Hub 的安装目录和服务名。新环境请把其中的安装目录（`TARGET_DIR`）与服务名替换为自己的 `<install-dir>` 与 `collie-hub.service`，其余校验（版本、`vcs.revision`、`vcs.modified=false`、SHA-256）保持不变。
3. **平滑重启纪律**：构建助手只预装、绝不重启；重启前先 `collie timer add --on-restart "<重启后自检清单>"`，成功后再 `systemd-run --on-active=2s systemctl restart collie-hub.service`。
4. **健康巡检**：用定时任务让主脑周期自检，并用零 LLM 的运行健康页兜底：

```bash
# 工作日早晨让主脑巡检节点、卡住的任务与配额
collie timer add "weekdays 09:00" "检查各节点在线状态、卡住的任务与低于 15% 的配额，有异常就告诉我"
collie eval --window 24h        # 终端查看运行健康（等价于控制台 #/eval）
collie ledger ...               # 需要时查看任务台账
```

5. **健康基线**（每次发布后核对）：`systemctl is-active collie-hub.service`、`GET /api/devices` 中各节点 `online`、`#/eval` 无严重度高的去重问题、事件流在 HTTPS 下仍然逐段到达。

## 3. 常见问题

| 现象 | 原因与处理 |
|---|---|
| 页面回复整块弹出 | 反向代理缓冲了事件流：Caddy 站点块需 `flush_interval -1`，且不要对 Hub 启用 `encode` |
| 配对后节点立刻退出，退出码 `79` | 同一数据目录已有节点持有 `node.lock`；找到并停止旧进程，不要循环重启 |
| 节点在线但引擎不可用 | 服务环境的 `PATH` 里没有 `codex` / `agy`，或未登录；在同一账号下复现并修正 |
| 证书签发失败 | 检查 DNS 解析、80/443 放行与时间同步；`journalctl -u caddy` 查看 ACME 报错 |
| 手机端拒绝安装 OTA | 新旧 APK 签名或包名不一致，或 `versionCode` 未递增 |

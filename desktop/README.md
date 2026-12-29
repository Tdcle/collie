# Collie Desktop (Windows)

基于纯 Go（`CGO_ENABLED=0`）与 `github.com/wailsapp/go-webview2` 的轻量级 Windows 桌面壳，复用系统自带 Microsoft Edge WebView2 运行时。

## 特性

- **无控制台窗口**：`-H=windowsgui` 编译，独立单文件，无需随包携带 `WebView2Loader.dll`。
- **关闭即驻留托盘**：点击右上角 `×` 仅隐藏窗口并保存位置，不退出进程；托盘图标左键单击或双击还原置前。
- **托盘菜单**：`打开 Collie`、`重新加载`、`退出`。支持资源管理器重启（`TaskbarCreated`）后自动重挂托盘图标。
- **系统通知**：桌面壳和 Windows Node 在同一用户桌面运行、通过本地代理打开时，可在「设置 → 本机界面与通知」查看接入状态并发送测试通知。点击通知可还原窗口并打开对应对话。系统通知设置和勿扰模式会影响横幅显示。
- **离线等待与自动重连**：服务未启动或换版重启时显示 Alpine Slate 风格等待页（自动随系统深浅色），后台每 1.5 秒用 Go HTTP GET 探测连通性（200/302/401 均视为可达），就绪后切回主线程导航。
- **状态持久化**：窗口坐标、尺寸、最大化状态和默认 URL 保存于 `%LOCALAPPDATA%\CollieDesktop\config.json`；首次默认按主屏工作区 82% × 86% 自适应居中，拖拽缩放或最大化/还原切换时即时保存，多屏断连跑出屏幕时自动居中。
- **Cookie 隔离持久**：WebView2 数据目录位于 `%LOCALAPPDATA%\CollieDesktop\WebView2`，不污染可执行文件目录。
- **外链交由浏览器**：非目标 origin 的 `http://`/`https://` 新窗口请求通过系统默认浏览器打开，同源请求在当前窗口加载。
- **DPI 与深色标题栏**：启用 Per-Monitor V2 DPI 感知，跟随 `AppsUseLightTheme` 切换深色标题栏并监听 `WM_SETTINGCHANGE`。
- **克制边界**：单实例互斥唤醒；不注册开机自启，不注册全局快捷键；可选 `-DesktopShortcut` 创建桌面图标。

## 用法

```powershell
# 默认加载 http://127.0.0.1:17788（或配置文件中的 url）
collie-desk.exe

# 临时覆盖目标地址（仅支持 http:// 或 https://）
collie-desk.exe -url http://127.0.0.1:17788
```

## 构建与测试

```powershell
cd C:\Users\26422\collie\desktop
go test ./... -count=1
.\build-win.ps1 -DesktopShortcut
```

产物输出到 `%USERPROFILE%\.local\bin\collie-desk.exe`。

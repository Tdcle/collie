# Collie Android Shell

极薄 Kotlin Android WebView 壳（`minSdk 26` / `compileSdk 35` / `targetSdk 35`），复用 Collie Web 控制台 UI 与 Alpine Slate 配色，零重型第三方 SDK。

## 功能边界

- **首次启动配置与持久化**：首次连接与切换 Hub 共用亮暗色底部面板。首次请求支持 `?pair=` 或 `?t=` 登录，后续依靠 Cookie 保持会话。`SharedPreferences` 仅保存协议、主机、端口和路径，启动时自动清理旧地址中的查询参数和片段。
- **沉浸全屏与键盘适配**：`enableEdgeToEdge()` 适配状态栏、刘海与手势条安全区，配合 `adjustResize` 防止软键盘遮挡底部输入框。
- **手机端体验补齐**：
  - 侧滑/返回键优先关闭弹层或回退页面，顶层双击防误退。
  - 支持原生相册/多选文件上传，取消选择时正确回调 `null`。
  - 同源 Hub 地址留在 WebView 内，外站 `http/https` 链接交由系统浏览器打开。
  - 切回前台自动唤醒 WebView 并派发 `visibilitychange` / `focus`（长时间后台补充 `online`）以刷新流式连接。
- **本地通知桥（无 FCM）**：向同源页面暴露 `window.CollieAndroid.notify(title, body, hash, tag)`，后台未杀时发原生通知（Android 13+ 按需申请 `POST_NOTIFICATIONS`），点击通知拉起 `singleTop` 页面并跳转目标 `hash`。
- **轻量入口**：长按桌面图标选择「快捷菜单」或「切换 Hub 地址」。菜单支持重新加载、切换地址、在系统浏览器中打开干净基址及通知权限设置。无界面的 `ShortcutActivity` 隔离静态快捷方式的 `CLEAR_TASK` 标志，复用后台 WebView。断网时可直接重试或切换地址。

## 从 Hub 更新

首次从 v0.1.0 升级需手动覆盖安装同签名 APK。之后，壳在页面加载完成和返回前台时用 WebView 登录态检查更新，同一 Hub 自动检查间隔至少 10 分钟。长按桌面图标，选择「快捷菜单」里的「检查更新」可立即检查，包括已忽略的版本。

建议使用 HTTPS Hub。下载后先核对大小、SHA-256、包名、版本号及签名，再打开系统安装器。首次安装按提示允许 Collie 安装未知应用，返回后继续确认。发布命令见 [双端发布说明](../.agents/skills/collie-dual-release/SKILL.md#android-壳-ota)。

## 构建与测试

通过环境变量传入本地 JDK 17、Android SDK 35 与（可选）`GRADLE_USER_HOME`（勿把本机路径或代理写入仓库文件或提交 `local.properties`）：

```powershell
cd android
.\gradlew.bat --no-daemon :app:testDebugUnitTest :app:assembleDebug
```

产物位于 `android/app/build/outputs/apk/debug/app-debug.apk`。

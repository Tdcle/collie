# Collie Android Shell

极薄 Kotlin Android WebView 壳（`minSdk 26` / `compileSdk 35` / `targetSdk 35`），复用 Collie Web 控制台 UI 与 Alpine Slate 配色，零重型第三方 SDK。

## 功能边界

- **首次启动配置与持久化**：原生输入页提示 `https://<your-hub-host>`，校验 `http/https` 后存入 `SharedPreferences`；Cookie 持久免登。
- **沉浸全屏与键盘适配**：`enableEdgeToEdge()` 适配状态栏、刘海与手势条安全区，配合 `adjustResize` 防止软键盘遮挡底部输入框。
- **手机端体验补齐**：
  - 侧滑/返回键优先关闭弹层或回退页面，顶层双击防误退。
  - 支持原生相册/多选文件上传，取消选择时正确回调 `null`。
  - 同源 Hub 地址留在 WebView 内，外站 `http/https` 链接交由系统浏览器打开。
  - 切回前台自动唤醒 WebView 并派发 `visibilitychange` / `focus`（长时间后台补充 `online`）以刷新流式连接。
- **本地通知桥（无 FCM）**：向同源页面暴露 `window.CollieAndroid.notify(title, body, hash, tag)`，后台未杀时发原生通知（Android 13+ 按需申请 `POST_NOTIFICATIONS`），点击通知拉起 `singleTop` 页面并跳转目标 `hash`。
- **轻量入口**：顶部居中小横条轻点或长按可打开壳菜单（刷新、切换 Hub 地址、系统浏览器打开、通知权限设置）；桌面图标长按也提供「切换 Hub 地址」快捷入口。

## 构建与测试

通过环境变量传入本地 JDK 17、Android SDK 35 与（可选）`GRADLE_USER_HOME`（勿把本机路径或代理写入仓库文件或提交 `local.properties`）：

```powershell
cd android
.\gradlew.bat --no-daemon :app:testDebugUnitTest :app:assembleDebug
```

产物位于 `android/app/build/outputs/apk/debug/app-debug.apk`。

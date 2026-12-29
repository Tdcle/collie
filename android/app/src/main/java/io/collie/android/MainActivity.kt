package io.collie.android

import android.Manifest
import android.annotation.SuppressLint
import android.app.AlertDialog
import android.app.DownloadManager
import android.content.ActivityNotFoundException
import android.content.Intent
import android.graphics.Bitmap
import android.net.Uri
import android.net.http.SslError
import android.os.Build
import android.os.Bundle
import android.os.Environment
import android.os.Handler
import android.os.Looper
import android.os.Message
import android.os.SystemClock
import android.provider.Settings
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.webkit.CookieManager
import android.webkit.MimeTypeMap
import android.webkit.SslErrorHandler
import android.webkit.URLUtil
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.OnBackPressedCallback
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import java.util.concurrent.atomic.AtomicBoolean

class MainActivity : ComponentActivity() {
    private lateinit var store: HubStore
    private lateinit var rootContainer: FrameLayout
    private lateinit var webContainer: FrameLayout
    private lateinit var webView: WebView
    private lateinit var loadingBar: ProgressBar
    private lateinit var shellMenuHandle: View
    private lateinit var setupContainer: ScrollView
    private lateinit var hubUrlInput: EditText
    private lateinit var hubUrlError: TextView
    private lateinit var btnConnect: Button
    private lateinit var btnCancelSetup: Button
    private lateinit var errorContainer: ScrollView
    private lateinit var errorDetail: TextView
    private lateinit var btnRetry: Button
    private lateinit var btnChangeHub: Button

    private val mainHandler = Handler(Looper.getMainLooper())
    private val isCurrentPageSameOrigin = AtomicBoolean(false)

    private var currentHubUrl: String? = null
    private var mainFrameError = false
    private var pendingTargetHash: String? = null
    private var filePathCallback: ValueCallback<Array<Uri>>? = null
    private var lastBackPressMs = 0L
    private var pausedAtElapsedMs = 0L
    private var isResumedState = false

    private val resumeWakeRunnable = Runnable {
        if (!isResumedState || webContainer.visibility != View.VISIBLE || !isCurrentPageSameOrigin.get()) {
            return@Runnable
        }
        val awayMs = if (pausedAtElapsedMs > 0L) SystemClock.elapsedRealtime() - pausedAtElapsedMs else 0L
        val emitOnline = awayMs >= ONLINE_EVENT_THRESHOLD_MS
        val js = if (emitOnline) FOREGROUND_WAKE_WITH_ONLINE_JS else FOREGROUND_WAKE_JS
        webView.evaluateJavascript(js, null)
    }

    private val fileChooserLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult(),
    ) { result ->
        val callback = filePathCallback ?: return@registerForActivityResult
        filePathCallback = null
        val uris = if (result.resultCode == RESULT_OK) {
            extractSelectedUris(result.data)
        } else {
            null
        }
        callback.onReceiveValue(uris)
    }

    private val notificationPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { /* Result is checked on demand when posting notifications. */ }

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        store = HubStore(this)
        CollieNotifier.ensureChannel(this)
        bindViews()
        applyEdgeToEdgeInsets()
        configureWebView()
        bindControls()
        registerBackNavigation()

        currentHubUrl = store.hubUrl?.let { HubPolicy.normalizeHubUrl(it).getOrNull() }
        handleLaunchIntent(intent, fromCreate = true)

        val savedUrl = currentHubUrl
        when {
            intent?.action == CollieNotifier.ACTION_CHANGE_HUB -> showSetup(savedUrl, allowCancel = savedUrl != null)
            savedUrl == null -> showSetup(null, allowCancel = false)
            else -> loadHub(savedUrl, pendingTargetHash)
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleLaunchIntent(intent, fromCreate = false)
    }

    override fun onResume() {
        super.onResume()
        isResumedState = true
        webView.onResume()
        webView.resumeTimers()
        if (pausedAtElapsedMs > 0L && webContainer.visibility == View.VISIBLE && currentHubUrl != null) {
            mainHandler.removeCallbacks(resumeWakeRunnable)
            mainHandler.postDelayed(resumeWakeRunnable, RESUME_WAKE_DELAY_MS)
        }
    }

    override fun onPause() {
        isResumedState = false
        pausedAtElapsedMs = SystemClock.elapsedRealtime()
        mainHandler.removeCallbacks(resumeWakeRunnable)
        CookieManager.getInstance().flush()
        webView.onPause()
        super.onPause()
    }

    override fun onStop() {
        CookieManager.getInstance().flush()
        super.onStop()
    }

    override fun onDestroy() {
        mainHandler.removeCallbacksAndMessages(null)
        cancelPendingFileChooser()
        webView.stopLoading()
        webView.removeJavascriptInterface(JS_BRIDGE_NAME)
        webView.destroy()
        super.onDestroy()
    }

    private fun bindViews() {
        rootContainer = findViewById(R.id.root_container)
        webContainer = findViewById(R.id.web_container)
        webView = findViewById(R.id.web_view)
        loadingBar = findViewById(R.id.loading_bar)
        shellMenuHandle = findViewById(R.id.shell_menu_handle)
        setupContainer = findViewById(R.id.setup_container)
        hubUrlInput = findViewById(R.id.hub_url_input)
        hubUrlError = findViewById(R.id.hub_url_error)
        btnConnect = findViewById(R.id.btn_connect)
        btnCancelSetup = findViewById(R.id.btn_cancel_setup)
        errorContainer = findViewById(R.id.error_container)
        errorDetail = findViewById(R.id.error_detail)
        btnRetry = findViewById(R.id.btn_retry)
        btnChangeHub = findViewById(R.id.btn_change_hub)
    }

    private fun applyEdgeToEdgeInsets() {
        ViewCompat.setOnApplyWindowInsetsListener(rootContainer) { view, windowInsets ->
            val bars = windowInsets.getInsets(
                WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout(),
            )
            val ime = windowInsets.getInsets(WindowInsetsCompat.Type.ime())
            view.setPadding(bars.left, bars.top, bars.right, maxOf(bars.bottom, ime.bottom))
            WindowInsetsCompat.CONSUMED
        }
    }

    @SuppressLint("SetJavaScriptEnabled")
    private fun configureWebView() {
        val cookieManager = CookieManager.getInstance()
        cookieManager.setAcceptCookie(true)
        cookieManager.setAcceptThirdPartyCookies(webView, true)

        webView.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            databaseEnabled = true
            setSupportZoom(false)
            builtInZoomControls = false
            displayZoomControls = false
            useWideViewPort = true
            loadWithOverviewMode = true
            mediaPlaybackRequiresUserGesture = false
            mixedContentMode = WebSettings.MIXED_CONTENT_COMPATIBILITY_MODE
            allowFileAccess = false
            allowContentAccess = true
            setSupportMultipleWindows(true)
            javaScriptCanOpenWindowsAutomatically = true
        }

        webView.addJavascriptInterface(
            AndroidJsBridge { title, body, hash, tag -> handleJsNotify(title, body, hash, tag) },
            JS_BRIDGE_NAME,
        )

        webView.setDownloadListener { url, userAgent, contentDisposition, mimetype, _ ->
            handleDownload(url, userAgent, contentDisposition, mimetype)
        }

        webView.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                return handleNavigationUrl(request.url?.toString())
            }

            override fun onPageStarted(view: WebView, url: String?, favicon: Bitmap?) {
                mainFrameError = false
                isCurrentPageSameOrigin.set(HubPolicy.isSameOrigin(currentHubUrl, url))
                loadingBar.progress = 10
                loadingBar.visibility = View.VISIBLE
            }

            override fun onPageFinished(view: WebView, url: String?) {
                loadingBar.visibility = View.GONE
                CookieManager.getInstance().flush()
                val sameOrigin = HubPolicy.isSameOrigin(currentHubUrl, url)
                isCurrentPageSameOrigin.set(sameOrigin)
                if (!mainFrameError) {
                    showWeb()
                    if (sameOrigin) {
                        val hash = pendingTargetHash
                        if (hash != null) {
                            pendingTargetHash = null
                            view.evaluateJavascript(HubPolicy.buildHashJumpScript(hash), null)
                        }
                        maybeRequestNotificationPermissionOnce()
                    }
                }
            }

            override fun onReceivedError(
                view: WebView,
                request: WebResourceRequest,
                error: WebResourceError,
            ) {
                if (!request.isForMainFrame) return
                val desc = error.description?.toString().orEmpty()
                if (desc.contains("ERR_ABORTED", ignoreCase = true)) return
                mainFrameError = true
                loadingBar.visibility = View.GONE
                val failedUrl = request.url?.toString().orEmpty()
                showError("${getString(R.string.error_network_prefix)}: $desc\n$failedUrl")
            }

            override fun onReceivedSslError(
                view: WebView,
                handler: SslErrorHandler,
                error: SslError,
            ) {
                handler.cancel()
                mainFrameError = true
                loadingBar.visibility = View.GONE
                showError("${getString(R.string.error_ssl_prefix)} (${error.primaryError})\n${error.url.orEmpty()}")
            }
        }

        webView.webChromeClient = object : WebChromeClient() {
            override fun onProgressChanged(view: WebView?, newProgress: Int) {
                if (newProgress in 1..99) {
                    loadingBar.visibility = View.VISIBLE
                    loadingBar.progress = newProgress
                } else {
                    loadingBar.visibility = View.GONE
                }
            }

            override fun onCreateWindow(
                view: WebView,
                isDialog: Boolean,
                isUserGesture: Boolean,
                resultMsg: Message,
            ): Boolean {
                val transport = resultMsg.obj as? WebView.WebViewTransport ?: return false
                val tempWebView = WebView(view.context)
                val cleanup = Runnable { tempWebView.destroy() }
                tempWebView.webViewClient = object : WebViewClient() {
                    override fun shouldOverrideUrlLoading(temp: WebView, request: WebResourceRequest): Boolean {
                        val url = request.url?.toString()
                        when (HubPolicy.decideNavigation(currentHubUrl, url)) {
                            UrlAction.STAY_IN_WEBVIEW -> if (!url.isNullOrBlank()) webView.loadUrl(url)
                            UrlAction.OPEN_EXTERNAL -> openExternal(url)
                            UrlAction.IGNORE -> Unit
                        }
                        mainHandler.removeCallbacks(cleanup)
                        temp.destroy()
                        return true
                    }
                }
                transport.webView = tempWebView
                resultMsg.sendToTarget()
                mainHandler.postDelayed(cleanup, TEMP_WEBVIEW_TTL_MS)
                return true
            }

            override fun onShowFileChooser(
                view: WebView,
                callback: ValueCallback<Array<Uri>>,
                params: FileChooserParams,
            ): Boolean {
                cancelPendingFileChooser()
                filePathCallback = callback
                val intent = buildFileChooserIntent(params)
                return try {
                    fileChooserLauncher.launch(
                        Intent.createChooser(intent, getString(R.string.file_picker_title)),
                    )
                    true
                } catch (_: ActivityNotFoundException) {
                    cancelPendingFileChooser()
                    Toast.makeText(this@MainActivity, R.string.file_picker_unavailable, Toast.LENGTH_SHORT).show()
                    false
                }
            }
        }
    }

    private fun bindControls() {
        btnConnect.setOnClickListener { submitHubUrl() }
        btnCancelSetup.setOnClickListener {
            hideKeyboard()
            if (mainFrameError) showError(errorDetail.text.toString()) else showWeb()
        }
        hubUrlInput.setOnEditorActionListener { _, actionId, _ ->
            if (actionId == EditorInfo.IME_ACTION_GO || actionId == EditorInfo.IME_ACTION_DONE) {
                submitHubUrl()
                true
            } else {
                false
            }
        }
        btnRetry.setOnClickListener {
            val url = currentHubUrl
            if (url != null) loadHub(url, pendingTargetHash) else showSetup(null, allowCancel = false)
        }
        btnChangeHub.setOnClickListener {
            showSetup(currentHubUrl, allowCancel = currentHubUrl != null)
        }
        shellMenuHandle.setOnClickListener { showShellMenu() }
        shellMenuHandle.setOnLongClickListener {
            showShellMenu()
            true
        }
    }

    private fun registerBackNavigation() {
        onBackPressedDispatcher.addCallback(
            this,
            object : OnBackPressedCallback(true) {
                override fun handleOnBackPressed() {
                    handleBackPressed()
                }
            },
        )
    }

    private fun handleBackPressed() {
        if (setupContainer.visibility == View.VISIBLE) {
            if (btnCancelSetup.visibility == View.VISIBLE) {
                hideKeyboard()
                if (mainFrameError) showError(errorDetail.text.toString()) else showWeb()
            } else {
                confirmExit()
            }
            return
        }
        if (errorContainer.visibility == View.VISIBLE) {
            confirmExit()
            return
        }
        webView.evaluateJavascript(BACK_INSPECT_JS) { rawResult ->
            when (rawResult?.trim('"')) {
                "handled" -> Unit
                "top" -> confirmExit()
                else -> {
                    if (webView.canGoBack()) {
                        webView.goBack()
                    } else {
                        webView.evaluateJavascript(BACK_CLICK_FALLBACK_JS) { clicked ->
                            if (clicked != "true") confirmExit()
                        }
                    }
                }
            }
        }
    }

    private fun confirmExit() {
        val now = SystemClock.elapsedRealtime()
        if (now - lastBackPressMs <= EXIT_CONFIRM_WINDOW_MS) {
            finish()
        } else {
            lastBackPressMs = now
            Toast.makeText(this, R.string.exit_confirm_toast, Toast.LENGTH_SHORT).show()
        }
    }

    private fun submitHubUrl() {
        val normalized = HubPolicy.normalizeHubUrl(hubUrlInput.text?.toString())
        normalized.fold(
            onSuccess = { url ->
                hubUrlError.visibility = View.GONE
                hideKeyboard()
                currentHubUrl = url
                store.hubUrl = url
                pendingTargetHash = null
                loadHub(url, null)
            },
            onFailure = { err ->
                val msgRes = when (err.message) {
                    "empty" -> R.string.err_hub_empty
                    "scheme" -> R.string.err_hub_scheme
                    else -> R.string.err_hub_invalid
                }
                hubUrlError.setText(msgRes)
                hubUrlError.visibility = View.VISIBLE
            },
        )
    }

    private fun loadHub(url: String, targetHash: String?) {
        mainFrameError = false
        showWeb()
        val destination = if (targetHash != null) HubPolicy.buildHashUrl(url, targetHash) else url
        webView.loadUrl(destination)
    }

    private fun showSetup(prefillUrl: String?, allowCancel: Boolean) {
        setupContainer.visibility = View.VISIBLE
        webContainer.visibility = View.GONE
        errorContainer.visibility = View.GONE
        hubUrlError.visibility = View.GONE
        btnCancelSetup.visibility = if (allowCancel) View.VISIBLE else View.GONE
        hubUrlInput.setText(prefillUrl.orEmpty())
        hubUrlInput.setSelection(hubUrlInput.text?.length ?: 0)
        hubUrlInput.requestFocus()
    }

    private fun showError(detail: String) {
        errorDetail.text = detail
        errorContainer.visibility = View.VISIBLE
        webContainer.visibility = View.GONE
        setupContainer.visibility = View.GONE
    }

    private fun showWeb() {
        webContainer.visibility = View.VISIBLE
        setupContainer.visibility = View.GONE
        errorContainer.visibility = View.GONE
    }

    private fun showShellMenu() {
        val hub = currentHubUrl ?: return
        val items = arrayOf(
            getString(R.string.menu_reload),
            getString(R.string.menu_change_hub),
            getString(R.string.menu_open_browser),
            getString(R.string.menu_notifications),
        )
        AlertDialog.Builder(this)
            .setTitle(hub)
            .setItems(items) { _, which ->
                when (which) {
                    0 -> {
                        mainFrameError = false
                        showWeb()
                        webView.reload()
                    }
                    1 -> showSetup(hub, allowCancel = true)
                    2 -> openExternal(webView.url?.takeIf { HubPolicy.isSameOrigin(hub, it) } ?: hub)
                    3 -> openNotificationSettings()
                }
            }
            .show()
    }

    private fun handleLaunchIntent(intent: Intent?, fromCreate: Boolean) {
        if (intent == null) return
        if (intent.action == CollieNotifier.ACTION_CHANGE_HUB && !fromCreate) {
            showSetup(currentHubUrl, allowCancel = currentHubUrl != null)
            return
        }
        val rawHash = intent.getStringExtra(CollieNotifier.EXTRA_TARGET_HASH) ?: return
        val safeHash = HubPolicy.sanitizeHash(rawHash)
        if (!fromCreate && webContainer.visibility == View.VISIBLE && isCurrentPageSameOrigin.get()) {
            webView.evaluateJavascript(HubPolicy.buildHashJumpScript(safeHash), null)
        } else {
            pendingTargetHash = safeHash
        }
    }

    private fun handleNavigationUrl(url: String?): Boolean {
        return when (HubPolicy.decideNavigation(currentHubUrl, url)) {
            UrlAction.STAY_IN_WEBVIEW -> false
            UrlAction.OPEN_EXTERNAL -> {
                openExternal(url)
                true
            }
            UrlAction.IGNORE -> true
        }
    }

    private fun openExternal(url: String?) {
        val safe = url?.trim().orEmpty()
        if (safe.isEmpty()) return
        try {
            startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(safe)))
        } catch (_: ActivityNotFoundException) {
            Toast.makeText(this, R.string.open_external_failed, Toast.LENGTH_SHORT).show()
        }
    }

    private fun openNotificationSettings() {
        val intent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).apply {
                putExtra(Settings.EXTRA_APP_PACKAGE, packageName)
            }
        } else {
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS).apply {
                data = Uri.parse("package:$packageName")
            }
        }
        try {
            startActivity(intent)
        } catch (_: ActivityNotFoundException) {
            Toast.makeText(this, R.string.open_external_failed, Toast.LENGTH_SHORT).show()
        }
    }

    private fun handleJsNotify(title: String?, body: String?, hash: String?, tag: String?): Boolean {
        if (!isCurrentPageSameOrigin.get()) return false
        if (!CollieNotifier.hasPostNotificationPermission(this)) {
            runOnUiThread {
                if (isResumedState) requestNotificationPermission()
            }
            return false
        }
        return CollieNotifier.postNotification(this, title, body, hash, tag)
    }

    private fun maybeRequestNotificationPermissionOnce() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return
        if (store.askedNotificationPermission || CollieNotifier.hasPostNotificationPermission(this)) return
        store.askedNotificationPermission = true
        requestNotificationPermission()
    }

    private fun requestNotificationPermission() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }

    private fun handleDownload(
        url: String?,
        userAgent: String?,
        contentDisposition: String?,
        mimetype: String?,
    ) {
        val safeUrl = url?.trim().orEmpty()
        if (safeUrl.isEmpty()) return
        val uri = Uri.parse(safeUrl)
        val scheme = uri.scheme?.lowercase().orEmpty()
        if (scheme != "http" && scheme != "https") {
            openExternal(safeUrl)
            return
        }
        try {
            val fileName = URLUtil.guessFileName(safeUrl, contentDisposition, mimetype)
            val req = DownloadManager.Request(uri).apply {
                setTitle(fileName)
                setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
                setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, fileName)
                CookieManager.getInstance().getCookie(safeUrl)?.let { addRequestHeader("Cookie", it) }
                if (!userAgent.isNullOrBlank()) addRequestHeader("User-Agent", userAgent)
            }
            val dm = getSystemService(DownloadManager::class.java) ?: throw IllegalStateException()
            dm.enqueue(req)
            Toast.makeText(this, getString(R.string.download_started, fileName), Toast.LENGTH_SHORT).show()
        } catch (_: Exception) {
            openExternal(safeUrl)
        }
    }

    private fun buildFileChooserIntent(params: WebChromeClient.FileChooserParams): Intent {
        val mimeTypes = params.acceptTypes
            ?.mapNotNull { raw ->
                val token = raw.trim().lowercase()
                when {
                    token.isEmpty() -> null
                    token.contains('/') -> token
                    token.startsWith('.') -> MimeTypeMap.getSingleton()
                        .getMimeTypeFromExtension(token.removePrefix("."))
                    else -> null
                }
            }
            ?.distinct()
            .orEmpty()

        return Intent(Intent.ACTION_GET_CONTENT).apply {
            addCategory(Intent.CATEGORY_OPENABLE)
            type = if (mimeTypes.size == 1) mimeTypes.first() else "*/*"
            if (mimeTypes.size > 1) {
                putExtra(Intent.EXTRA_MIME_TYPES, mimeTypes.toTypedArray())
            }
            if (params.mode == WebChromeClient.FileChooserParams.MODE_OPEN_MULTIPLE) {
                putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true)
            }
        }
    }

    private fun extractSelectedUris(data: Intent?): Array<Uri>? {
        if (data == null) return null
        val clip = data.clipData
        if (clip != null && clip.itemCount > 0) {
            val out = ArrayList<Uri>(clip.itemCount)
            for (i in 0 until clip.itemCount) {
                clip.getItemAt(i)?.uri?.let(out::add)
            }
            return if (out.isEmpty()) null else out.toTypedArray()
        }
        return data.data?.let { arrayOf(it) }
    }

    private fun cancelPendingFileChooser() {
        val callback = filePathCallback
        filePathCallback = null
        callback?.onReceiveValue(null)
    }

    private fun hideKeyboard() {
        val imm = getSystemService(InputMethodManager::class.java)
        imm?.hideSoftInputFromWindow(hubUrlInput.windowToken, 0)
    }

    private companion object {
        const val JS_BRIDGE_NAME = "CollieAndroid"
        const val EXIT_CONFIRM_WINDOW_MS = 2000L
        const val RESUME_WAKE_DELAY_MS = 120L
        const val ONLINE_EVENT_THRESHOLD_MS = 5000L
        const val TEMP_WEBVIEW_TTL_MS = 3000L

        const val FOREGROUND_WAKE_JS =
            "(function(){try{document.dispatchEvent(new Event('visibilitychange'));window.dispatchEvent(new Event('focus'));}catch(e){}})();"
        const val FOREGROUND_WAKE_WITH_ONLINE_JS =
            "(function(){try{document.dispatchEvent(new Event('visibilitychange'));window.dispatchEvent(new Event('focus'));window.dispatchEvent(new Event('online'));}catch(e){}})();"

        const val BACK_INSPECT_JS = """
            (function(){
              var d = document.querySelector('dialog[open]');
              if (d) { if (d.close) d.close(); return 'handled'; }
              var app = document.getElementById('app');
              if (app && app.classList.contains('has-file')) {
                var fc = document.querySelector('[data-fv-close]');
                if (fc) { fc.click(); return 'handled'; }
              }
              var pops = ['quota-pop','notebook-pop','router-pop','crew-pop','mobile-scale-pop','role-mention-pop','sess-pop-menu','proj-pop-menu'];
              for (var i = 0; i < pops.length; i++) {
                var p = document.getElementById(pops[i]);
                if (p && !p.hidden) {
                  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
                  return 'handled';
                }
              }
              var login = document.getElementById('login');
              if (login && !login.hidden) return 'top';
              var narrow = window.matchMedia && window.matchMedia('(max-width: 760px)').matches;
              if (narrow && !document.body.classList.contains('show-main')) return 'top';
              var h = (location.hash || '').split('?')[0];
              if (!narrow && (!h || h === '#/' || h === '#/collie')) return 'top';
              return 'subview';
            })();
        """

        const val BACK_CLICK_FALLBACK_JS = """
            (function(){
              var b = document.querySelector('.view:not([hidden]) .back');
              if (b) { b.click(); return true; }
              return false;
            })();
        """
    }
}

package io.collie.android

import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.provider.Settings
import android.text.format.Formatter
import android.view.View
import android.webkit.CookieManager
import android.widget.Button
import android.widget.ProgressBar
import android.widget.TextView
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.core.content.FileProvider
import androidx.core.view.isVisible
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.withResumed
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File

internal class ShellUpdater(
    private val activity: ComponentActivity,
    private val store: HubStore,
    private val canShow: () -> Boolean,
    private val showSheet: (ShellSheet.() -> Unit) -> Unit,
) {
    private val prefs = activity.getSharedPreferences("android_updates", Context.MODE_PRIVATE)
    private val directory = File(activity.cacheDir, "updates")
    private var checkJob: Job? = null
    private var checkingHub: String? = null
    private var afterSettings: (() -> Unit)? = null

    init {
        activity.lifecycleScope.launch(Dispatchers.IO) {
            val stale = System.currentTimeMillis() - 24 * 60 * 60_000L
            directory.listFiles()?.forEach { file ->
                val code = file.name.removePrefix("collie-android-v").removeSuffix(".apk").toIntOrNull()
                if (file.extension == "part" || (code != null &&
                        (code <= BuildConfig.VERSION_CODE || file.lastModified() < stale))) {
                    file.delete()
                }
            }
        }
    }

    fun check(manual: Boolean = false) {
        val hub = store.hubUrl ?: return
        val now = System.currentTimeMillis()
        val recentlyChecked = now - prefs.getLong("checked:$hub", 0) in 0 until 600_000L
        val checking = checkingHub == hub && checkJob?.isActive == true
        if (!manual && (!canShow() || checking || recentlyChecked)) return
        checkJob?.cancel()
        checkingHub = hub
        if (manual) toast(R.string.update_checking)
        val url = AndroidUpdate.endpoint(hub, AndroidUpdate.LATEST)
        checkJob = activity.lifecycleScope.launch {
            // A pairing link can finish its login fetch after onPageFinished.
            val cookies = CookieManager.getInstance()
            if (!manual && cookies.getCookie(url).isNullOrBlank()) delay(3000)
            if (store.hubUrl != hub) return@launch
            val cookie = cookies.getCookie(url)
            if (cookie.isNullOrBlank() && !manual) return@launch
            prefs.edit().putLong("checked:$hub", System.currentTimeMillis()).apply()
            val update = try {
                withContext(Dispatchers.IO) {
                    AndroidUpdate.request(url, cookie, AndroidUpdate::latest)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (manual && store.hubUrl == hub) {
                    toast(if (e is AndroidUpdate.LoginRequired) R.string.update_login else R.string.update_failed)
                }
                return@launch
            }
            activity.lifecycle.withResumed {
                if (store.hubUrl != hub || !canShow()) return@withResumed
                val ignored = prefs.getInt("ignored:$hub", 0)
                if (update != null && update.shouldOffer(BuildConfig.VERSION_CODE, ignored, manual)) {
                    showSheet { bindUpdate(this, hub, update) }
                } else if (manual) {
                    toast(R.string.update_latest)
                }
            }
        }
    }

    private fun bindUpdate(sheet: ShellSheet, hub: String, update: AndroidUpdate) {
        val panel = requireNotNull(sheet.findViewById<View>(R.id.update_panel))
        panel.isVisible = true
        requireNotNull(sheet.findViewById<TextView>(R.id.sheet_title)).text =
            activity.getString(R.string.update_title, update.name)
        panel.findViewById<TextView>(R.id.update_info).text = activity.getString(
            R.string.update_info, BuildConfig.VERSION_NAME, Formatter.formatShortFileSize(activity, update.size),
        )
        panel.findViewById<TextView>(R.id.update_notes).apply {
            text = update.notes
            isVisible = update.notes.isNotBlank()
        }
        val progress = panel.findViewById<ProgressBar>(R.id.update_progress)
        val status = panel.findViewById<TextView>(R.id.update_status)
        val action = panel.findViewById<Button>(R.id.update_now)
        val ignore = panel.findViewById<Button>(R.id.update_ignore)
        ignore.setOnClickListener {
            prefs.edit().putInt("ignored:$hub", update.code).apply()
            sheet.dismiss()
        }
        panel.findViewById<Button>(R.id.update_later).setOnClickListener { sheet.dismiss() }
        var job: Job? = null
        sheet.onClose = {
            job?.cancel()
            afterSettings = null
        }

        fun install(file: File) {
            if (!sheet.isShowing || store.hubUrl != hub) return
            action.setText(R.string.update_continue)
            action.setOnClickListener { install(file) }
            try {
                if (!activity.packageManager.canRequestPackageInstalls()) {
                    status.setText(R.string.update_permission)
                    toast(R.string.update_permission)
                    afterSettings = {
                        if (activity.packageManager.canRequestPackageInstalls()) install(file)
                    }
                    activity.startActivity(
                        Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:${activity.packageName}")),
                    )
                    return
                }
                val uri = FileProvider.getUriForFile(activity, "${activity.packageName}.updates", file)
                status.setText(R.string.update_ready)
                activity.startActivity(Intent(Intent.ACTION_VIEW).apply {
                    setDataAndType(uri, "application/vnd.android.package-archive")
                    addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                })
            } catch (_: Exception) {
                afterSettings = null
                status.setText(R.string.update_install_failed)
            }
        }

        action.setOnClickListener {
            val url = AndroidUpdate.endpoint(hub, AndroidUpdate.APK)
            val cookie = CookieManager.getInstance().getCookie(url)
            action.isEnabled = false
            ignore.isEnabled = false
            status.isVisible = true
            status.text = activity.getString(R.string.update_downloading, 0)
            progress.progress = 0
            progress.isVisible = true
            job = activity.lifecycleScope.launch {
                try {
                    val file = withContext(Dispatchers.IO) {
                        val apk = AndroidUpdate.request(url, cookie) { input ->
                            update.saveVerified(input, directory) { percent ->
                                ensureActive()
                                launch(Dispatchers.Main) {
                                    progress.progress = percent
                                    status.text = if (percent == 100) activity.getString(R.string.update_verifying)
                                    else activity.getString(R.string.update_downloading, percent)
                                }
                            }
                        }
                        if (!matchesInstalledApp(apk, update.code)) {
                            apk.delete()
                            throw AndroidUpdate.InvalidApk()
                        }
                        apk
                    }
                    activity.lifecycle.withResumed { install(file) }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    status.setText(when (e) {
                        is AndroidUpdate.InvalidApk -> R.string.update_invalid
                        is AndroidUpdate.LoginRequired -> R.string.update_login
                        else -> R.string.update_interrupted
                    })
                    action.setText(R.string.update_retry)
                } finally {
                    action.isEnabled = true
                    ignore.isEnabled = true
                    progress.isVisible = false
                }
            }
        }
    }

    fun resumeInstall() {
        val resume = afterSettings ?: return
        afterSettings = null
        resume()
    }

    // GET_SIGNATURES also works on API 26/27. Android's installer makes the final decision.
    @Suppress("DEPRECATION")
    private fun matchesInstalledApp(file: File, code: Int): Boolean {
        val pm = activity.packageManager
        val candidate = pm.getPackageArchiveInfo(file.path, PackageManager.GET_SIGNATURES) ?: return false
        if (candidate.packageName != activity.packageName || candidate.versionCode != code) return false
        val current = pm.getPackageInfo(activity.packageName, PackageManager.GET_SIGNATURES)
        val signatures = current.signatures ?: return false
        return signatures.isNotEmpty() && signatures.toSet() == candidate.signatures?.toSet()
    }

    private fun toast(message: Int) = Toast.makeText(activity, message, Toast.LENGTH_SHORT).show()
}

package io.collie.android

import android.app.Activity
import android.content.Intent
import android.os.Bundle

internal enum class ShellShortcut(val action: String) {
    MENU("io.collie.android.action.SHOW_MENU"),
    CHANGE_HUB("io.collie.android.action.CHANGE_HUB");

    companion object {
        fun resolve(action: String?, restored: Boolean): ShellShortcut? =
            if (restored) null else entries.firstOrNull { it.action == action }
    }
}

// Static shortcuts carry CLEAR_TASK. Keep that flag away from the WebView task.
class ShortcutActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        ShellShortcut.resolve(intent.action, savedInstanceState != null)?.let { shortcut ->
            startActivity(Intent(this, MainActivity::class.java).apply {
                action = shortcut.action
                flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or
                    Intent.FLAG_ACTIVITY_SINGLE_TOP
            })
        }
        finish()
    }
}

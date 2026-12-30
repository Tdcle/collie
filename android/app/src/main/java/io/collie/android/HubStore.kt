package io.collie.android

import android.content.Context

class HubStore(context: Context) {
    private val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    var hubUrl: String?
        get() {
            val saved = prefs.getString(KEY_HUB_URL, null) ?: return null
            val base = HubPolicy.normalizeHubUrl(saved).getOrNull()
            if (base != saved) hubUrl = base // Scrub pairing links saved by earlier versions.
            return base
        }
        set(value) {
            prefs.edit().putString(KEY_HUB_URL, HubPolicy.normalizeHubUrl(value).getOrNull()).apply()
        }

    var askedNotificationPermission: Boolean
        get() = prefs.getBoolean(KEY_ASKED_NOTIF_PERM, false)
        set(value) {
            prefs.edit().putBoolean(KEY_ASKED_NOTIF_PERM, value).apply()
        }

    private companion object {
        const val PREFS_NAME = "collie_shell_prefs"
        const val KEY_HUB_URL = "hub_url"
        const val KEY_ASKED_NOTIF_PERM = "asked_notif_perm"
    }
}

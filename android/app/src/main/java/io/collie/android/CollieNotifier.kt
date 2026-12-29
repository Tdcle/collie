package io.collie.android

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.webkit.JavascriptInterface
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat

object CollieNotifier {
    const val CHANNEL_ID = "collie_alerts"
    const val ACTION_OPEN_HASH = "io.collie.android.action.OPEN_HASH"
    const val ACTION_CHANGE_HUB = "io.collie.android.action.CHANGE_HUB"
    const val EXTRA_TARGET_HASH = "target_hash"

    fun ensureChannel(context: Context) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val manager = context.getSystemService(NotificationManager::class.java) ?: return
        val channel = NotificationChannel(
            CHANNEL_ID,
            context.getString(R.string.notif_channel_name),
            NotificationManager.IMPORTANCE_HIGH,
        ).apply {
            description = context.getString(R.string.notif_channel_desc)
            setShowBadge(true)
        }
        manager.createNotificationChannel(channel)
    }

    fun hasPostNotificationPermission(context: Context): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return true
        return ContextCompat.checkSelfPermission(
            context,
            Manifest.permission.POST_NOTIFICATIONS,
        ) == PackageManager.PERMISSION_GRANTED
    }

    fun canPostNotifications(context: Context): Boolean {
        if (!hasPostNotificationPermission(context)) return false
        return NotificationManagerCompat.from(context).areNotificationsEnabled()
    }

    fun postNotification(
        context: Context,
        title: String?,
        body: String?,
        hash: String?,
        tag: String?,
    ): Boolean {
        val safeTitle = HubPolicy.sanitizeNotificationText(title, 64).ifEmpty {
            context.getString(R.string.app_name)
        }
        val safeBody = HubPolicy.sanitizeNotificationText(body, 200)
        if (safeBody.isEmpty()) return false
        if (!canPostNotifications(context)) return false

        ensureChannel(context)
        val safeHash = HubPolicy.sanitizeHash(hash)
        val notifId = HubPolicy.notificationIdForTag(tag)

        val launchIntent = Intent(context, MainActivity::class.java).apply {
            action = ACTION_OPEN_HASH
            putExtra(EXTRA_TARGET_HASH, safeHash)
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val pendingIntent = PendingIntent.getActivity(
            context,
            notifId,
            launchIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )

        val notification = NotificationCompat.Builder(context, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(safeTitle)
            .setContentText(safeBody)
            .setStyle(NotificationCompat.BigTextStyle().bigText(safeBody))
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setAutoCancel(true)
            .setContentIntent(pendingIntent)
            .build()

        return try {
            NotificationManagerCompat.from(context).notify(notifId, notification)
            true
        } catch (_: SecurityException) {
            false
        }
    }
}

class AndroidJsBridge(
    private val onNotify: (title: String?, body: String?, hash: String?, tag: String?) -> Boolean,
) {
    @JavascriptInterface
    fun notify(title: String?, body: String?, hash: String?, tag: String?): Boolean {
        return onNotify(title, body, hash, tag)
    }
}

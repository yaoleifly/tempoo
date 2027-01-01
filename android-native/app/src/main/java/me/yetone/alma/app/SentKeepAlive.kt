package me.yetone.alma.app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.ServiceCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ProcessLifecycleOwner
import me.yetone.alma.R
import me.yetone.alma.agents.SentDownloads
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log

/**
 * Keeps the phone from cutting a file off while it comes: with the app put
 * away or the screen off, Android would stop its connection within a minute.
 * On only while files are on their way, and its notification says how far.
 */
class SentKeepAlive : Service() {
    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC else 0
        runCatching { ServiceCompat.startForeground(this, NOTIFICATION_ID, notification(this), type) }
            .onFailure { Log.app.error("sent-file keep-alive failed: ${it.message}"); stopSelf() }
        // Done before the service was up.
        if (SentDownloads.running.isEmpty()) stopSelf()
        return START_NOT_STICKY
    }

    /** Android's own limit on such work, a few hours a day. */
    override fun onTimeout(startId: Int, fgsType: Int) = stopSelf()

    override fun onDestroy() {
        on = false
        super.onDestroy()
    }

    companion object {
        private const val CHANNEL = "sent-files"
        private const val NOTIFICATION_ID = 7303
        private val main = Handler(Looper.getMainLooper())
        private var on = false
        private var ticking = false

        /** A file began or ended. Most are here in a moment and need none of this. */
        fun changed(c: Context) {
            if (SentDownloads.running.isEmpty()) return stop(c)
            if (ticking) return
            ticking = true
            main.postDelayed({ tick(c) }, 700)
        }

        private fun tick(c: Context) {
            if (SentDownloads.running.isEmpty()) {
                ticking = false
                return stop(c)
            }
            if (on) runCatching { NotificationManagerCompat.from(c).notify(NOTIFICATION_ID, notification(c)) }
            // Android 12+ refuses one started from the background.
            else if (ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)) {
                runCatching { c.startForegroundService(Intent(c, SentKeepAlive::class.java)) }
                    .onSuccess { on = true }
                    .onFailure { Log.app.error("sent-file keep-alive refused: ${it.message}") }
            }
            main.postDelayed({ tick(c) }, 1_000)
        }

        private fun stop(c: Context) {
            if (!on) return
            on = false
            c.stopService(Intent(c, SentKeepAlive::class.java))
            runCatching { NotificationManagerCompat.from(c).cancel(NOTIFICATION_ID) }
        }

        private fun notification(c: Context): Notification {
            val nm = c.getSystemService(NotificationManager::class.java)
            if (nm != null && nm.getNotificationChannel(CHANNEL) == null) {
                nm.createNotificationChannel(
                    NotificationChannel(CHANNEL, L10n.tr("Files"), NotificationManager.IMPORTANCE_LOW).apply { setShowBadge(false) }
                )
            }
            val files = SentDownloads.running.sortedBy { it.name }
            val first = files.firstOrNull()
            val got = files.sumOf { it.got }
            val total = files.sumOf { it.total ?: 0 }
            val known = total > 0 && files.all { it.total != null }
            val tap = Intent(c, AlmaActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            return NotificationCompat.Builder(c, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_alma)
                .setContentTitle(first?.name.orEmpty() + if (files.size > 1) " +${files.size - 1}" else "")
                .setContentText(if (files.size == 1) first?.progress ?: L10n.tr("Downloading…") else L10n.tr("Downloading…"))
                .setPriority(NotificationCompat.PRIORITY_LOW)
                .setCategory(NotificationCompat.CATEGORY_PROGRESS)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setSilent(true)
                .setShowWhen(false)
                .setColor(LiveUpdate.ink(c))
                .setProgress(1000, if (known) (got * 1000 / total).toInt() else 0, !known)
                .setContentIntent(PendingIntent.getActivity(c, NOTIFICATION_ID, tap, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
                .build()
        }
    }
}

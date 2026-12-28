// The agents' status in the notification shade: Android's counterpart of the
// iOS Live Activity (Agents/AgentsActivity.swift + AlmaWidgets). While an
// agent on the computer works or waits on the user, an ongoing notification
// names the one that matters — the first waiting, else the first at work —
// with the counts, like the activity's lock-screen card. When they all
// stop it turns into "All done" and goes away on its own after 15 minutes,
// as the iOS activity does.
//
// iOS keeps its activity current over APNs while the phone sleeps. Android
// keeps the agents socket instead: the notification belongs to a data-sync
// foreground service for as long as agents are at work (capped), the same
// sanctioned route ReplyKeepAlive takes for a reply.
//
// While they work, Android 16 may show it as a Live Update, a chip in the
// status bar saying "Needs you" or "Working" (LiveUpdate; Discord: fan).

package me.yetone.alma.app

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
import androidx.compose.runtime.snapshotFlow
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.ServiceCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ProcessLifecycleOwner
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import me.yetone.alma.R
import me.yetone.alma.agents.AgentRoute
import me.yetone.alma.agents.AgentStatus
import me.yetone.alma.agents.HerdrPane
import me.yetone.alma.agents.HerdrSnapshot
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log

/** What the card shows; the computer's `activityState` rule (electron/herdr/live-activity.ts). */
data class AgentsActivityState(
    val working: Int,
    val blocked: Int,
    val workspace: String,
    val agent: String,
    val title: String,
    val status: String,
    val paneID: String?,
    val agents: List<Row>,
) {
    data class Row(val title: String, val workspace: String, val agent: String, val status: String)

    val active: Boolean get() = working + blocked > 0

    private val who: String get() = listOf(workspace, agent).filter { it.isNotEmpty() }.joinToString(" · ")

    val headline: String get() = who.ifEmpty { "Agents" }

    val detail: String
        get() {
            val what = L10n.tr(when (status) {
                "blocked" -> "Needs your input"
                "working" -> "Working"
                else -> "All done"
            })
            return if (title.isEmpty() || !active) what else "$what — $title"
        }

    /** "1 waiting · 2 working", the card's corner. */
    val counts: String
        get() = listOfNotNull(
            if (blocked > 0) L10n.format("%d waiting", blocked) else null,
            if (working > 0) L10n.format("%d working", working) else null,
        ).joinToString(" · ")

    companion object {
        const val LISTED = 3

        fun of(snap: HerdrSnapshot): AgentsActivityState {
            val agents = snap.panes.filter { it.agent != null }
            val blocked = agents.filter { it.agentStatus == AgentStatus.Blocked }
            val working = agents.filter { it.agentStatus == AgentStatus.Working }
            val top = blocked.firstOrNull() ?: working.firstOrNull()
            fun row(p: HerdrPane) = Row(title(p, snap), snap.workspace(p.workspaceID)?.label ?: "", cap(p.agent), p.agentStatus.raw)
            return AgentsActivityState(
                working = working.size,
                blocked = blocked.size,
                workspace = top?.let { snap.workspace(it.workspaceID)?.label } ?: "",
                agent = cap(top?.agent),
                title = top?.let { title(it, snap) } ?: "",
                status = top?.agentStatus?.raw ?: "idle",
                paneID = top?.id,
                agents = (blocked + working).take(LISTED).map(::row),
            )
        }

        /** The name someone gave the pane, else what the agent is on now (its latest turn, named by the computer), else its tab. */
        private fun title(p: HerdrPane, snap: HerdrSnapshot): String =
            p.label ?: p.turnTitle?.takeIf { it.isNotEmpty() } ?: snap.tab(p.tabID)?.displayName ?: ""

        private fun cap(s: String?): String = s?.replaceFirstChar { it.uppercase() } ?: ""
    }
}

class AgentsOngoing : Service() {
    private val handler = Handler(Looper.getMainLooper())

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        instance = this
        val n = notification(this, current ?: return stop())
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC else 0
        runCatching { ServiceCompat.startForeground(this, NOTIFICATION_ID, n, type) }
            .onFailure { Log.app.error("agents ongoing start failed: ${it.message}"); return stop() }
        handler.removeCallbacksAndMessages(null)
        // Past the cap the card stays, but the socket is let go; it goes
        // stale like an iOS activity whose pushes stopped.
        handler.postDelayed({ ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_DETACH); stopSelf() }, MAX_MS)
        return START_NOT_STICKY
    }

    private fun stop(): Int { stopSelf(); return START_NOT_STICKY }

    override fun onDestroy() {
        handler.removeCallbacksAndMessages(null)
        if (instance === this) instance = null
        running = false
        super.onDestroy()
    }

    companion object {
        private const val CHANNEL = "agents-ongoing"
        private const val NOTIFICATION_ID = 7302
        /** Hold the phone awake for agents no longer than this. */
        private const val MAX_MS = 60L * 60 * 1000
        /** An "All done" card lingers this long, like iOS's dismissal policy. */
        private const val DONE_LINGER_MS = 15L * 60 * 1000

        private var watching = false
        private var running = false
        private var current: AgentsActivityState? = null
        private var instance: AgentsOngoing? = null
        /** The card is up (ongoing or lingering "All done"). */
        private var shown = false

        /** Follows the agents snapshot for the paired computer. */
        fun watch(app: AppModel, context: Context) {
            if (watching) return
            watching = true
            val c = context.applicationContext
            app.scope.launch {
                snapshotFlow { app.agents?.let { if (it.connected) AgentsActivityState.of(it.snapshot) else null } }
                    .distinctUntilChanged()
                    .collect { s -> if (s != null) sync(c, s) else if (app.agents == null) end(c) }
            }
            ProcessLifecycleOwner.get().lifecycle.addObserver(object : androidx.lifecycle.DefaultLifecycleObserver {
                // A run that began while the app was away gets its service now.
                override fun onStart(owner: androidx.lifecycle.LifecycleOwner) { current?.let { if (it.active) start(c) } }
            })
        }

        private fun sync(c: Context, s: AgentsActivityState) {
            current = s
            if (s.active) {
                if (running) post(c, s) else start(c)
            } else if (shown) {
                // All stopped: the card says so, then leaves on its own.
                release()
                post(c, s, timeoutMs = DONE_LINGER_MS)
            }
        }

        /** Unpaired: no computer's agents to show. */
        private fun end(c: Context) {
            current = null
            release()
            if (shown) { NotificationManagerCompat.from(c).cancel(NOTIFICATION_ID); shown = false }
        }

        /** Lets the socket go but leaves the card to be rewritten, not removed. */
        private fun release() {
            if (!running) return
            running = false
            instance?.let { ServiceCompat.stopForeground(it, ServiceCompat.STOP_FOREGROUND_DETACH); it.stopSelf() }
        }

        private fun start(c: Context) {
            // Android 12+ refuses a foreground service started from the
            // background; the card then shows without holding the socket.
            if (!ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)) {
                current?.let { post(c, it) }
                return
            }
            runCatching { c.startForegroundService(Intent(c, AgentsOngoing::class.java)) }
                .onSuccess { running = true; shown = true }
                .onFailure { Log.app.error("agents ongoing refused: ${it.message}"); current?.let { s -> post(c, s) } }
        }

        private fun post(c: Context, s: AgentsActivityState, timeoutMs: Long? = null) {
            val n = notification(c, s, timeoutMs)
            runCatching { NotificationManagerCompat.from(c).notify(NOTIFICATION_ID, n) }
                .onSuccess { shown = true }
        }

        private fun notification(c: Context, s: AgentsActivityState, timeoutMs: Long? = null): android.app.Notification {
            val nm = c.getSystemService(NotificationManager::class.java)
            if (nm != null && nm.getNotificationChannel(CHANNEL) == null) {
                nm.createNotificationChannel(
                    NotificationChannel(CHANNEL, "Agents at work", NotificationManager.IMPORTANCE_LOW).apply {
                        description = "What the agents on your computer are doing, while they work."
                        setShowBadge(false)
                    }
                )
            }
            val tap = Intent(c, AlmaActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
                .let { i -> s.paneID?.let { PushInfo(AgentRoute.pane(it), "agent", null).into(i.setAction(PushInfo.ACTION_OPEN)) } ?: i }
            // BigText, not Inbox: an Inbox notification can't be a Live Update.
            val big = NotificationCompat.BigTextStyle().bigText(s.agents.joinToString("\n") { r ->
                val what = L10n.tr(when (r.status) { "blocked" -> "Needs your input"; "working" -> "Working"; else -> "Done" })
                val who = listOf(r.workspace, r.agent).filter { it.isNotEmpty() }.joinToString(" · ")
                listOf(r.title.ifEmpty { who }, what).filter { it.isNotEmpty() }.joinToString(" — ")
            })
            val b = NotificationCompat.Builder(c, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_alma)
                .setContentTitle(s.headline)
                .setContentText(s.detail)
                .setSubText(s.counts.ifEmpty { null })
                .apply { if (s.active && s.agents.size > 1) setStyle(big) }
                .setPriority(NotificationCompat.PRIORITY_LOW)
                .setCategory(NotificationCompat.CATEGORY_PROGRESS)
                .setOngoing(s.active)
                .setOnlyAlertOnce(true)
                .setSilent(true)
                .setShowWhen(false)
                .setColor(if (s.blocked > 0) LiveUpdate.WAITING else LiveUpdate.ink(c))
                .apply { if (timeoutMs != null) setTimeoutAfter(timeoutMs) }
                .setContentIntent(PendingIntent.getActivity(c, NOTIFICATION_ID, tap, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
            if (!s.active) return b.build()
            val chip = L10n.tr(if (s.blocked > 0) "Needs you" else "Working")
            return XiaomiFocus.paint(c, LiveUpdate.request(b, chip).build(), chip, waiting = s.blocked > 0)
        }
    }
}

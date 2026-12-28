// Keeps the process (and with it the thread socket) alive while a reply is
// being written, so "the reply finished" still reaches a pocketed phone.
//
// iOS gets that notification through APNs even with the app suspended.
// Android has no push path yet (no Firebase config, and the relay signs for
// APNs only), so PushCenter raises it locally from the live socket — which
// Android would otherwise freeze minutes after the app leaves the screen.
// A data-sync foreground service for exactly the length of the turn is the
// platform's sanctioned way to finish that work; it stops itself when no
// conversation is generating any more, or after a hard cap.
//
// Its notification follows the turn: the conversation's name, the step the
// reply is on (ReplyStep) or what it waits on you for, and on Android 16 it
// asks to be a Live Update, a chip in the status bar (LiveUpdate; Discord:
// fan). While it replies, Stop on it stops that reply, as the composer's
// Stop does; once
// no turn is under way it says Done for a moment, then goes (a "reply
// finished" push ends the turn too when the socket is frozen in the
// background).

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
import androidx.compose.runtime.snapshotFlow
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.RemoteInput
import androidx.core.app.ServiceCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ProcessLifecycleOwner
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import me.yetone.alma.R
import me.yetone.alma.chat.SendOutbox
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log

/** What the reply notification says: the conversation that matters, and what it waits on you for. */
internal data class ReplyLive(
    val threadId: String?, val title: String, val waiting: Waiting?, val mac: String?,
    val done: Boolean = false, val step: ReplyStep? = null,
    /** What it asks to be allowed, answered from the notification itself. */
    val ask: PendingApproval? = null,
    /** Not while a message of the chat is being rewritten: what is sent then
     *  replaces that message. */
    val canReply: Boolean = false,
    /** The chat's newest message didn't get away. */
    val unsent: Boolean = false,
) {
    enum class Waiting { Approval, Question }

    companion object {
        /** The turns under way; one that waits on you comes first. Null when none is. */
        fun of(app: AppModel, pinned: Boolean): ReplyLive? {
            val ids = app.generatingIds + app.subagentWorkingIds
            if (ids.isEmpty()) return if (pinned) ReplyLive(null, "Alma", null, null) else null
            val approval = app.pendingApprovals.firstOrNull { it.threadId in ids } ?: app.pendingApprovals.firstOrNull()
            val question = app.pendingQuestions.firstOrNull { it.threadId in ids } ?: app.pendingQuestions.firstOrNull()
            val waiting = when {
                approval != null -> Waiting.Approval
                question != null -> Waiting.Question
                else -> null
            }
            val asked = (approval?.threadId ?: question?.threadId)?.takeIf { id -> app.threads.any { it.id == id } }
            val id = asked ?: ids.firstOrNull { id -> app.threads.any { it.id == id } } ?: ids.first()
            val title = app.threads.firstOrNull { it.id == id }?.title?.trim()?.takeIf { it.isNotEmpty() } ?: "Alma"
            val model = app.openThreadModel(id)
            val step = if (waiting == null) model?.let { ReplyStep.of(it.messages) } else null
            return ReplyLive(id, title, waiting, app.pairing?.pushKey, step = step, ask = approval,
                canReply = model?.editing == null, unsent = model?.sendFailed == true)
        }
    }
}

class ReplyKeepAlive : Service() {
    private val handler = Handler(Looper.getMainLooper())

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP_REPLY) {
            // From the notification's Stop: a plain start, never a foreground one.
            val id = intent.getStringExtra(EXTRA_THREAD)
            val app = runCatching { AlmaApplication.app }.getOrNull()
            if (id != null && app != null) {
                Log.app.info("keep-alive: stop reply $id")
                app.scope.launch { runCatching { app.socket?.stopGeneration(id) } }
            }
            if (!running) stopSelf(startId)
            return START_NOT_STICKY
        }
        if (intent?.action == ACTION_REPLY) {
            val id = intent.getStringExtra(EXTRA_THREAD)
            val text = RemoteInput.getResultsFromIntent(intent)?.getCharSequence(REPLY_KEY)?.toString()?.trim().orEmpty()
            val app = runCatching { AlmaApplication.app }.getOrNull()
            if (id != null && app != null) app.scope.launch { reply(app, this@ReplyKeepAlive.applicationContext, id, text) }
            if (!running) stopSelf(startId)
            return START_NOT_STICKY
        }
        val n = notification(this, current ?: ReplyLive(null, "Alma", null, null))
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC else 0
        runCatching { ServiceCompat.startForeground(this, NOTIFICATION_ID, n, type) }
            .onFailure { Log.app.error("keep-alive start failed: ${it.message}"); stopSelf() }
        handler.removeCallbacksAndMessages(null)
        handler.postDelayed({ stopSelf() }, MAX_MS)
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        handler.removeCallbacksAndMessages(null)
        super.onDestroy()
    }

    companion object {
        /** IMPORTANCE_LOW: a MIN channel's notification can't be a Live Update. */
        private const val CHANNEL = "reply-live"
        private const val OLD_CHANNEL = "reply-keepalive"
        private const val NOTIFICATION_ID = 7301
        private const val ACTION_STOP_REPLY = "me.yetone.alma.STOP_REPLY"
        private const val ACTION_REPLY = "me.yetone.alma.REPLY"
        private const val REPLY_KEY = "text"
        private const val EXTRA_THREAD = "threadId"
        /** No turn is worth holding the phone awake longer than this. */
        private const val MAX_MS = 30L * 60 * 1000
        /** How often a turn that still looks under way is checked with the server. */
        private const val RECHECK_MS = 45_000L
        /** Steps follow each other faster than a chip can be read, and the
         *  system drops a notification updated many times a second. */
        private const val STEP_MS = 1_000L
        /** How long the chip says Done once the reply is written (Discord: fan). */
        private const val DONE_MS = 3_500L

        private var running = false
        private var watching = false
        /** A turn is under way; started once the app is in front if not yet. */
        private var wanted = false
        private var current: ReplyLive? = null
        /** Written on the notification during the turn under way, with its chat. */
        private var said: Pair<String, String>? = null
        private val main = Handler(Looper.getMainLooper())
        private var finishing: Runnable? = null

        /** Follows `generatingIds`: on while any conversation is generating. */
        fun watch(app: AppModel, context: Context) {
            if (watching) return
            watching = true
            val c = context.applicationContext
            XiaomiFocus.ask(c, app.scope)
            app.scope.launch {
                // ALMA_DEV_KEEPALIVE=1 holds it on, to test without a real turn.
                val pinned = me.yetone.alma.support.DevFlags.env("ALMA_DEV_KEEPALIVE") == "1"
                var saidAt = 0L
                snapshotFlow { ReplyLive.of(app, pinned) }.distinctUntilChanged().collectLatest { s ->
                    val was = current
                    if (s != null && was != null && running && s == was.copy(step = s.step)) {
                        // Only the step moved on: say it no more than once a
                        // second, and then the one it is on by then.
                        val early = saidAt + STEP_MS - android.os.SystemClock.elapsedRealtime()
                        if (early > 0) kotlinx.coroutines.delay(early)
                    }
                    saidAt = android.os.SystemClock.elapsedRealtime()
                    current = s
                    wanted = s != null
                    if (s?.threadId != said?.first) said = null
                    finishing?.let { main.removeCallbacks(it) }
                    finishing = null
                    if (s == null) {
                        // A reply that just finished says so on the chip a
                        // moment before it goes; a turn stopped while it
                        // waited on you simply goes.
                        if (running && was?.threadId != null && was.waiting == null) {
                            runCatching { NotificationManagerCompat.from(c).notify(NOTIFICATION_ID, notification(c, was.copy(done = true))) }
                            finishing = Runnable { finishing = null; if (current == null) stop(c) }.also { main.postDelayed(it, DONE_MS) }
                        } else stop(c)
                    }
                    else if (running) runCatching { NotificationManagerCompat.from(c).notify(NOTIFICATION_ID, notification(c, s)) }
                    else start(c)
                }
            }
            // The socket alone says when a turn ends, and a backgrounded one
            // may miss it with no push to cover (a cloud server reached
            // directly has no relay): ask the server now and then while a
            // turn has looked under way since the last ask.
            app.scope.launch {
                var seen = emptySet<String>()
                while (true) {
                    kotlinx.coroutines.delay(RECHECK_MS)
                    val now = app.generatingIds
                    val stale = now intersect seen
                    seen = now
                    if (stale.isNotEmpty()) runCatching { app.recheckGenerating(stale) }
                }
            }
            ProcessLifecycleOwner.get().lifecycle.addObserver(object : androidx.lifecycle.DefaultLifecycleObserver {
                override fun onStart(owner: androidx.lifecycle.LifecycleOwner) { if (wanted) start(c) }
            })
        }

        private fun start(c: Context) {
            if (running) return
            // Android 12+ refuses a foreground service started from the
            // background; a turn begun while away simply goes without.
            if (!ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)) return
            runCatching { c.startForegroundService(Intent(c, ReplyKeepAlive::class.java)) }
                .onSuccess { running = true; Log.app.info("keep-alive on (reply in progress)") }
                .onFailure { Log.app.error("keep-alive refused: ${it.message}") }
        }

        /** [fields]: this phone shows a button that takes words in the shade. */
        internal fun notification(c: Context, s: ReplyLive, fields: Boolean = !LiveUpdate.hidesFields() && !XiaomiFocus.on): Notification {
            val nm = c.getSystemService(NotificationManager::class.java)
            if (nm != null && nm.getNotificationChannel(CHANNEL) == null) {
                nm.createNotificationChannel(
                    NotificationChannel(CHANNEL, "Replies in progress", NotificationManager.IMPORTANCE_LOW).apply {
                        description = "Shown while a reply is being written, so it finishes with the phone in your pocket."
                        setShowBadge(false)
                    }
                )
                runCatching { nm.deleteNotificationChannel(OLD_CHANNEL) }
            }
            val tap = Intent(c, AlmaActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
                .let { i -> s.threadId?.let { PushInfo(it, "reply", s.mac).into(i.setAction(PushInfo.ACTION_OPEN)) } ?: i }
            val said = said?.takeIf { it.first == s.threadId }?.second
            val text = if (s.done) L10n.tr("Done") else if (s.unsent && s.waiting == null) L10n.tr("Couldn't send") else when (s.waiting) {
                ReplyLive.Waiting.Approval ->
                    listOfNotNull(L10n.tr("Waiting for approval"), s.ask?.asked?.replace(Regex("\\s+"), " ")?.trim()?.take(200)).joinToString(" — ")
                ReplyLive.Waiting.Question -> L10n.tr("Needs your input")
                null -> s.step?.line() ?: L10n.tr("Replying…")
            }
            val b = NotificationCompat.Builder(c, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_alma)
                .setContentTitle(s.title)
                .setContentText(text)
                .setPriority(NotificationCompat.PRIORITY_LOW)
                .setCategory(if (s.waiting != null) NotificationCompat.CATEGORY_STATUS else NotificationCompat.CATEGORY_PROGRESS)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setSilent(true)
                .setShowWhen(false)
                .apply { if (said != null) setRemoteInputHistory(arrayOf(said)) }
                .setColor(if (s.waiting != null) LiveUpdate.WAITING else LiveUpdate.ink(c))
                .apply { if (s.waiting == null && !s.done) setProgress(0, 0, true) }
                .setContentIntent(PendingIntent.getActivity(c, NOTIFICATION_ID, tap, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
                .apply {
                    if (s.waiting == ReplyLive.Waiting.Approval && s.ask != null) ApprovalActions.add(this, c, s.ask, s.mac)
                    val id = s.threadId
                    if (id != null && s.waiting == null && !s.done) {
                        val stop = Intent(c, ReplyKeepAlive::class.java).setAction(ACTION_STOP_REPLY).putExtra(EXTRA_THREAD, id)
                        addAction(0, L10n.tr("Stop"), PendingIntent.getService(c, NOTIFICATION_ID + 1, stop, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
                        if (s.canReply && !fields) {
                            val write = Intent(c, AlmaActivity::class.java)
                                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP).setAction(PushInfo.ACTION_OPEN)
                            PushInfo(id, "reply", s.mac, write = true).into(write)
                            addAction(0, L10n.tr("Reply"), PendingIntent.getActivity(c, NOTIFICATION_ID + 3, write, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
                        } else if (s.canReply) {
                            val answer = Intent(c, ReplyKeepAlive::class.java).setAction(ACTION_REPLY).putExtra(EXTRA_THREAD, id)
                            val pi = PendingIntent.getService(c, NOTIFICATION_ID + 2, answer, PendingIntent.FLAG_UPDATE_CURRENT or (if (Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else 0))
                            addAction(NotificationCompat.Action.Builder(0, L10n.tr("Reply"), pi)
                                .addRemoteInput(RemoteInput.Builder(REPLY_KEY).setLabel(L10n.tr("Message")).build())
                                .setAllowGeneratedReplies(false).build())
                        }
                    }
                }
            val chip = when {
                s.done -> L10n.tr("Done")
                s.waiting != null -> L10n.tr("Needs you")
                else -> s.step?.chip() ?: L10n.tr("Replying")
            }
            return XiaomiFocus.paint(c, LiveUpdate.request(b, chip).build(), chip, waiting = s.waiting != null)
        }

        /** Sends [text] into chat [id] as its composer would: into the turn
         *  under way, kept if it doesn't get away. The notification is posted
         *  again either way: the system shows the field as busy until it is. */
        internal suspend fun reply(app: AppModel, c: Context, id: String, text: String) {
            val model = app.openThreadModel(id)
            if (text.isNotEmpty() && model?.editing == null) {
                said = id to text
                if (model != null) model.send(text, emptyList())
                else {
                    // A chat left a while ago is no longer held here. Loading
                    // it sends what is kept for it, and tells whether a turn
                    // is under way to join.
                    SendOutbox.hold(app.pairing?.id, id, "optimistic-${System.currentTimeMillis()}", text)
                    app.threadModel(id).ensureLoaded()
                }
                Log.app.info("keep-alive: reply to $id, ${if (model == null) "chat not held here" else if (model.sendFailed) "not sent" else "sent"}")
            }
            val s = current ?: return
            if (running) runCatching { NotificationManagerCompat.from(c).notify(NOTIFICATION_ID, notification(c, s)) }
        }

        private fun stop(c: Context) {
            if (!running) return
            running = false
            c.stopService(Intent(c, ReplyKeepAlive::class.java))
            // Some skins (HyperOS's 流体云) held the chip a while after the
            // service went; take the notification down with it.
            runCatching { NotificationManagerCompat.from(c).cancel(NOTIFICATION_ID) }
            Log.app.info("keep-alive off")
        }
    }
}

// Phone notifications, the port of App/PushNotifications.swift.
//
// On iOS "the reply finished" and "Alma has a question" reach a pocketed
// phone through Apple Push: the Mac hands the notification to the relay,
// the relay signs it for APNs. Android registers an FCM token with the Mac
// instead (AppModel.registerPushDevice) and the relay forwards the same
// notification as an FCM data message (AlmaMessagingService → postRemote).
// Independently of push, this file also raises the same notifications
// locally from the live thread and question sockets while the process
// lives; both paths share one collapse key, so whichever lands second
// replaces the first silently instead of buzzing twice. It owns the three things iOS asks of the
// AppDelegate/PushCenter pair — permission, posting, and what to do when a
// notification is tapped — with the same payload (`alma` → threadId, kind,
// mac) carried in the tap intent.

package me.yetone.alma.app

import android.Manifest
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.activity.result.ActivityResultLauncher
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ProcessLifecycleOwner
import kotlinx.coroutines.CompletableDeferred
import me.yetone.alma.R
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.MessageRole
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.networking.PendingQuestion
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log
import me.yetone.alma.support.Platform
import me.yetone.alma.support.sharedStateOf

/** UNAuthorizationStatus, as far as Android can tell it. */
enum class NotificationStatus {
    NotDetermined, Denied, Authorized, Provisional, Ephemeral;

    /** `.authorized, .provisional, .ephemeral`. */
    val isOn: Boolean get() = this == Authorized || this == Provisional || this == Ephemeral
}

/** What the Mac put under `alma` in the APNs payload; here, the tap intent's extras. */
data class PushInfo(
    val threadId: String,
    val kind: String,
    /** Which paired Mac sent it (`Pairing.pushKey`); absent from older Macs. */
    val mac: String?,
    /** When the notification went up, ms (`notification.date`). */
    val at: Long? = null,
    /** A `legion` push: the operation, and the question when it is one. */
    val legionOp: String? = null,
    val legionAsk: String? = null,
    /** An agent push: the terminal's key across the computers of an hc mesh (core-ids.ts meshOf). */
    val mesh: String? = null,

    /** The tap came from a "Reply" button: the chat opens with its keyboard up. */
    val write: Boolean = false,
) {
    fun into(intent: Intent): Intent = intent.apply {
        putExtra(EXTRA_THREAD, threadId)
        putExtra(EXTRA_KIND, kind)
        if (mac != null) putExtra(EXTRA_MAC, mac)
        if (at != null) putExtra(EXTRA_AT, at)
        if (legionOp != null) putExtra(EXTRA_LEGION_OP, legionOp)
        if (legionAsk != null) putExtra(EXTRA_LEGION_ASK, legionAsk)
        if (mesh != null) putExtra(EXTRA_MESH, mesh)
        if (write) putExtra(EXTRA_WRITE, true)
    }

    companion object {
        const val ACTION_OPEN = "me.yetone.alma.OPEN_THREAD"
        private const val EXTRA_THREAD = "alma.threadId"
        private const val EXTRA_KIND = "alma.kind"
        private const val EXTRA_MAC = "alma.mac"
        private const val EXTRA_AT = "alma.at"
        private const val EXTRA_LEGION_OP = "alma.legionOp"
        private const val EXTRA_LEGION_ASK = "alma.legionAsk"
        private const val EXTRA_MESH = "alma.mesh"
        private const val EXTRA_WRITE = "alma.write"

        fun from(intent: Intent?): PushInfo? {
            val threadId = intent?.getStringExtra(EXTRA_THREAD)?.takeIf { it.isNotEmpty() } ?: return null
            val at = intent.getLongExtra(EXTRA_AT, -1L).takeIf { it > 0 }
            return PushInfo(
                threadId, intent.getStringExtra(EXTRA_KIND) ?: "reply", intent.getStringExtra(EXTRA_MAC), at,
                intent.getStringExtra(EXTRA_LEGION_OP)?.takeIf { it.isNotEmpty() }, intent.getStringExtra(EXTRA_LEGION_ASK)?.takeIf { it.isNotEmpty() },
                intent.getStringExtra(EXTRA_MESH)?.takeIf { it.isNotEmpty() },
                intent.getBooleanExtra(EXTRA_WRITE, false),
            )
        }
    }
}

/** Permission state, posting, and the tap path. Main-thread only, like `@MainActor`. */
object PushCenter {
    /** Rings Alma's chime (NotificationChime); "alma.replies" was the system sound's. */
    private const val CHANNEL = "alma.replies.chime"
    private const val LEGACY_CHANNEL = "alma.replies"
    /** No sound, no banner: Sound off in Settings, or a push the computer marks quiet. */
    private const val QUIET_CHANNEL = "alma.replies.quiet"
    /** A computer's summary of what it held back (Settings → Frequency). */
    private const val DIGEST_TAG = "digest"
    /** The system prompt has been shown at least once (Android can't say "not determined" itself). */
    private const val PROMPTED_KEY = "notifications.prompted"
    private const val TITLE_MAX = 80
    private const val BODY_MAX = 180

    var status by sharedStateOf(NotificationStatus.NotDetermined)
        private set

    private var launcher: ActivityResultLauncher<String>? = null
    private var pending: CompletableDeferred<Boolean>? = null

    private val context: Context get() = Platform.context

    /** `application(_:didFinishLaunchingWithOptions:)`: the channel exists before anything posts. */
    fun setup(c: Context) {
        val nm = c.getSystemService(NotificationManager::class.java) ?: return
        NotificationChime.ensureChannel(
            c, nm, CHANNEL, LEGACY_CHANNEL,
            "Replies and questions", "When a reply finishes or Alma has a question for you."
        )
        NotificationChime.ensureQuietChannel(nm, QUIET_CHANNEL, "Replies and questions (silent)", "Notifications that don't ring.")
        status = read()
    }

    /** The activity hosts the system prompt; it must register before it starts. */
    fun attach(activity: ComponentActivity) {
        launcher = activity.registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
            pending?.complete(granted)
            pending = null
        }
    }

    private fun read(): NotificationStatus {
        if (NotificationManagerCompat.from(context).areNotificationsEnabled()) return NotificationStatus.Authorized
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !Defaults.bool(PROMPTED_KEY)) return NotificationStatus.NotDetermined
        return NotificationStatus.Denied
    }

    /** Reads the current permission. (The FCM token is fetched by AppModel on each connection.) */
    fun refresh() {
        status = read()
    }

    /** The one-time system prompt. Returns whether the reader said yes. */
    suspend fun request(): Boolean {
        val granted = when {
            NotificationManagerCompat.from(context).areNotificationsEnabled() -> true
            Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU -> false
            ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED -> true
            else -> {
                val l = launcher
                if (l == null) false else {
                    val d = CompletableDeferred<Boolean>()
                    pending?.complete(false)
                    pending = d
                    Defaults.set(PROMPTED_KEY, true)
                    runCatching { l.launch(Manifest.permission.POST_NOTIFICATIONS) }.onFailure { d.complete(false) }
                    d.await()
                }
            }
        }
        Log.app.info("notification permission ${if (granted) "granted" else "declined"}")
        refresh()
        return granted
    }

    fun openSystemSettings() {
        val i = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
            .putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        runCatching { context.startActivity(i) }.onFailure {
            runCatching {
                context.startActivity(
                    Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, android.net.Uri.fromParts("package", context.packageName, null))
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                )
            }
        }
    }

    // MARK: Events → notifications

    /**
     * `thread_generating` going false: the reply finished. A reset broadcast
     * is not a finished turn (postmortem/012), and a turn that was never
     * seen generating has nothing to announce. Only conversations this
     * phone has opened are announced — the Mac's own at-desk policy that
     * gates iOS pushes is not visible from here.
     */
    fun noteGenerating(app: AppModel, threadId: String, wasGenerating: Boolean, on: Boolean, reason: String?) {
        if (on || !wasGenerating || reason == "reset") return
        if (app.leadMutesNotification(threadId, needsYou = false)) return
        val model = app.openThreadModel(threadId) ?: return
        val thread = app.threads.firstOrNull { it.id == threadId }
        val title = thread?.displayTitle ?: model.title.takeIf { it.isNotBlank() }?.let { ChatThread.displayTitle(it) } ?: "Alma"
        val reply = model.messages.lastOrNull { it.role == MessageRole.Assistant }?.plainText?.trim().orEmpty()
        post(app, PushInfo(threadId, "reply", app.pairing?.pushKey), title, reply.ifEmpty { "Reply finished" }, urgent = false)
    }

    /** A new handoff question: the agent waits until someone answers. */
    fun noteQuestion(app: AppModel, q: PendingQuestion) {
        val threadId = q.threadId?.takeIf { it.isNotEmpty() } ?: return
        if (app.leadMutesNotification(threadId, needsYou = true)) return
        val title = app.threads.firstOrNull { it.id == threadId }?.title?.trim()?.takeIf { it.isNotEmpty() } ?: "Alma"
        val first = q.questions.firstOrNull()
        val body = listOfNotNull(first?.header?.trim(), first?.question?.trim()).filter { it.isNotEmpty() }.joinToString(" — ")
            .ifEmpty { "Alma has a question for you" }
        post(app, PushInfo(threadId, "question", app.pairing?.pushKey), title, body, urgent = true)
    }

    /** A new tool approval request: the agent waits until someone approves or denies. */
    fun noteApproval(app: AppModel, a: PendingApproval) {
        val threadId = a.threadId?.takeIf { it.isNotEmpty() } ?: return
        if (app.leadMutesNotification(threadId, needsYou = true)) return
        val title = app.threads.firstOrNull { it.id == threadId }?.title?.trim()?.takeIf { it.isNotEmpty() } ?: "Alma"
        val body = listOfNotNull(a.title.trim().takeIf { it.isNotEmpty() }?.let { L10n.tr(it) }, a.asked?.trim()?.takeIf { it.isNotEmpty() })
            .joinToString(" — ")
            .ifEmpty { "Needs approval" }
        post(app, PushInfo(threadId, "question", app.pairing?.pushKey), title, body, urgent = true, approval = a)
    }

    /** Which request a chat's notification answers, by its thread. */
    private val approvalShown = java.util.concurrent.ConcurrentHashMap<String, String>()

    /** Answered, here or anywhere: its notification has nothing left to ask. */
    fun removeApproval(requestId: String) {
        val threadId = approvalShown.entries.firstOrNull { it.value == requestId }?.key ?: return
        approvalShown.remove(threadId)
        val tag = "question:$threadId"
        runCatching { NotificationManagerCompat.from(context).cancel(tag, tag.hashCode()) }
    }

    private val clampWsRe = Regex("\\s+")

    private fun clamp(text: String, max: Int): String {
        val t = text.replace(clampWsRe, " ").trim()
        return if (t.length <= max) t else t.take(max - 1).trimEnd() + "…"
    }

    /**
     * An FCM data message from the Mac: the `alma` keys flattened to strings,
     * plus `title`, `body` and the iOS `category`. Agent alerts go to
     * AgentNotifications so they keep their Allow / Deny / Reply buttons.
     * `quiet: "1"` goes up without a sound; `digest: "N"` is the computer's
     * summary of N held-back notifications (Settings → Frequency), one in
     * the shade, opening the newest. The phone's settings apply here too,
     * for a computer from before they existed.
     */
    fun postRemote(data: Map<String, String>) {
        val threadId = data["threadId"]?.takeIf { it.isNotEmpty() } ?: return
        val kind = data["kind"] ?: "reply"
        val title = data["title"].orEmpty()
        val body = data["body"].orEmpty()
        val paneId = data["paneId"]?.takeIf { it.isNotEmpty() }
        val quiet = data["quiet"] == "1"
        val prefs = NotifySettings.prefs
        if (data["digest"]?.toIntOrNull() != null) {
            // What was held back is news, never a question: those aren't held.
            val ring = NotifyGate.shared.remote(prefs, urgent = false, quiet = quiet)
            if (ring == Ring.None) return
            val open = if (kind == "agent" && paneId != null) me.yetone.alma.agents.AgentRoute.pane(paneId) else threadId
            show(PushInfo(open, kind, data["mac"], System.currentTimeMillis()), title.ifEmpty { "Alma" }, body, ring, tag = DIGEST_TAG)
            return
        }
        if (kind == "agent" && paneId != null) {
            me.yetone.alma.agents.AgentNotifications.postRemote(
                paneId, title.ifEmpty { "Alma" }, body, data["category"], data["screen"], data["mac"],
                mesh = data["mesh"], quiet = quiet,
            )
            return
        }
        val ask = data["legionAsk"]?.takeIf { it.isNotEmpty() }
        val ring = NotifyGate.shared.remote(prefs, NotifyGate.urgent(kind, data["category"], ask), quiet)
        val foreground = ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
        val app = AlmaApplication.app
        val visible = app.visibleThread?.threadId.takeIf { foreground }
        if (kind == "reply") {
            // New Replies, even with the app closed: the live socket that
            // would have noted the turn's end wasn't there to hear it.
            val mac = data["mac"]?.takeIf { it.isNotEmpty() }
            val pairing = if (mac == null) app.pairing?.id else app.pairings.firstOrNull { it.pushKey == mac }?.id
            val suppressed = (pairing == null || pairing == app.pairing?.id) && app.shouldSuppressLeadChildUnread(threadId)
            if (!suppressed && (mac == null || pairing != null)) app.newReplies.noteRemote(threadId, pairing, visible)
            if (pairing != null && pairing == app.pairing?.id) app.noteReplyFinishedRemotely(threadId)
        }
        if (ring == Ring.None) return
        if (kind == "legion") {
            // A squad's news or question (docs/legion.md): threadId is the
            // commander's conversation. A question still rings over it, as
            // the bar there only counts it.
            if (visible == threadId && ask == null) return
            show(PushInfo(threadId, kind, data["mac"], legionOp = data["legionOp"]?.takeIf { it.isNotEmpty() }, legionAsk = ask), title.ifEmpty { "Legion" }, body, ring)
            return
        }
        if (visible == threadId) return
        show(PushInfo(threadId, kind, data["mac"]), title, body.ifEmpty { "Reply finished" }, ring)
    }

    /** A chat read: its reply notification comes off the phone, as on iOS. */
    fun removeReply(threadId: String) {
        val tag = "reply:$threadId"
        runCatching { NotificationManagerCompat.from(context).cancel(tag, tag.hashCode()) }
    }

    /**
     * `willPresent`: the reader looking at that very conversation already
     * has the reply on screen, a banner over it would be noise.
     */
    private fun post(app: AppModel, info: PushInfo, title: String, body: String, urgent: Boolean, approval: PendingApproval? = null) {
        val foreground = ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
        if (foreground && (app.root ?: app).visibleThread?.threadId == info.threadId) return
        val ring = NotifyGate.shared.local(NotifySettings.prefs, urgent)
        if (ring == Ring.None) return
        show(info, title, body, ring, approval = approval)
    }

    private fun show(info: PushInfo, title: String, body: String, ring: Ring, tag: String? = null, approval: PendingApproval? = null) {
        refresh()
        if (!status.isOn) return
        // Each Legion question stands on its own; the rest replace their chat's last.
        val collapse = tag ?: ("${info.kind}:${info.threadId}" + (info.legionAsk?.let { ":$it" } ?: ""))
        val id = collapse.hashCode()
        val tap = info.into(
            Intent(context, AlmaActivity::class.java)
                .setAction(PushInfo.ACTION_OPEN)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        )
        val pi = PendingIntent.getActivity(context, id, tap, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        val quiet = ring == Ring.Quiet
        val n = NotificationCompat.Builder(context, if (quiet) QUIET_CHANNEL else CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_alma)
            .setContentTitle(clamp(title, TITLE_MAX).ifEmpty { "Alma" })
            .setContentText(clamp(body, BODY_MAX))
            .setStyle(NotificationCompat.BigTextStyle().bigText(clamp(body, BODY_MAX)))
            .setCategory(if (info.kind == "question" || info.legionAsk != null) NotificationCompat.CATEGORY_MESSAGE else NotificationCompat.CATEGORY_STATUS)
            .setPriority(if (quiet) NotificationCompat.PRIORITY_LOW else NotificationCompat.PRIORITY_HIGH)
            .setSilent(quiet)
            .setGroup(if (tag != null) tag else info.threadId)
            .setAutoCancel(true)
            // A summary is news of its own each time, even over the last one.
            .setOnlyAlertOnce(tag == null)
            .setContentIntent(pi)
            .apply { if (approval != null) ApprovalActions.add(this, context, approval, info.mac) }
            .build()
        // One a chat: a later question in it takes the buttons' place.
        if (tag == null && info.kind == "question") approval?.let { approvalShown[info.threadId] = it.requestId } ?: approvalShown.remove(info.threadId)
        try {
            NotificationManagerCompat.from(context).notify(collapse, id, n)
            Log.app.info("notification posted (${info.kind}) → thread ${info.threadId}")
        } catch (e: SecurityException) {
            Log.app.error("notification post failed: ${e.message}")
        }
    }

    /** `didReceive response`: a tapped notification opens its conversation. */
    fun handleTap(app: AppModel, intent: Intent?): Boolean {
        val info = PushInfo.from(intent) ?: return false
        Log.app.info("notification tapped → thread ${info.threadId}")
        val pane = info.threadId.removePrefix(me.yetone.alma.agents.AgentRoute.PANE_PREFIX)
        if (info.kind == "agent" && pane != info.threadId) app.openAgentAlert(pane, info.threadId, info.mac, info.at, info.mesh)
        else app.open(info.threadId, info.mac, write = info.write)
        // A squad's question: its battle sheet opens over the commander's chat.
        if (info.kind == "legion" && info.legionOp != null && info.legionAsk != null) {
            app.legionOpen = me.yetone.alma.legion.LegionOpenRequest(info.legionOp, info.legionAsk)
        }
        // Consumed: a recreated activity must not open it again.
        intent?.removeExtra("alma.threadId")
        return true
    }
}

// Agent notifications, the port of the agent half of App/PushNotifications.swift
// and Agents/AgentNotificationActions.swift.
//
// On iOS the Mac pushes "Claude needs you" / "Finished" through APNs; on
// Android it comes through FCM (postRemote, from app/AlmaMessagingService.kt),
// and while the process lives the same notification is also raised locally
// from the live /ws/herdr snapshot under the same id, so it replaces rather
// than doubles. The rules are the iOS ones:
//  - the words are the Mac's (electron/herdr/alert-text.ts): the latest turn
//    title, else the tab; the body says what happened, then where;
//  - a muted space or tab says nothing;
//  - no banner for the pane already on screen (91f34e70);
//  - an agent that settled, answered on the Mac or back at work, takes its
//    notification off the shade (64d48ea2);
//  - a blocked agent's yes/no question can be answered with Allow / Deny,
//    which re-read the screen first and only answer that same question; a
//    finished agent takes a Reply (e39e69cb);
//  - each paired computer is its own: what it already announced, and its
//    notifications, keyed by computer and pane, or by the terminal where a
//    meshed computer lists another's (AgentAlertLedger.kt, X: @Orz_C);
//  - the phone's Notifications settings decide what shows and rings
//    (app/NotifyPrefs.kt).

package me.yetone.alma.agents

import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.RemoteInput
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ProcessLifecycleOwner
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.R
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.NotificationChime
import me.yetone.alma.app.NotifyGate
import me.yetone.alma.app.NotifySettings
import me.yetone.alma.app.PushCenter
import me.yetone.alma.app.PushInfo
import me.yetone.alma.app.Ring
import me.yetone.alma.support.Log
import me.yetone.alma.support.Platform

object AgentNotifications {
    /** Rings Alma's chime (NotificationChime); "alma.agents" was the system sound's. */
    private const val CHANNEL = "alma.agents.chime"
    private const val LEGACY_CHANNEL = "alma.agents"
    /** No sound, no banner: Sound off, or what the computer sends quietly. */
    private const val QUIET_CHANNEL = "alma.agents.quiet"
    const val ACTION_ALLOW = "herdr.allow"
    const val ACTION_DENY = "herdr.deny"
    const val ACTION_REPLY = "herdr.reply"
    const val EXTRA_PANE = "herdr.pane"
    const val EXTRA_SCREEN = "herdr.screen"
    const val EXTRA_MAC = "herdr.mac"
    const val EXTRA_TAG = "herdr.tag"
    const val REPLY_KEY = "herdr.replyText"

    private val context: Context get() = Platform.context
    private val main = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    /** What each computer's last live snapshot had waiting on the user. */
    private val ledger = AgentAlertLedger()
    /** The notifications up, by tag, so a settled one can be taken down. */
    private val posted = HashMap<String, AgentAlertPosted>()

    private fun id(tag: String): Int = tag.hashCode()

    private fun ensureChannel() {
        val nm = context.getSystemService(NotificationManager::class.java) ?: return
        NotificationChime.ensureChannel(
            context, nm, CHANNEL, LEGACY_CHANNEL,
            "Agents", "When an agent on your computer needs you or finishes."
        )
        NotificationChime.ensureQuietChannel(nm, QUIET_CHANNEL, "Agents (silent)", "Agent notifications that don't ring.")
    }

    /** The computer [model] drives, as its notifications are keyed. */
    private fun computerOf(model: AgentsModel): String {
        val app = AlmaApplication.app
        val pairing = app.pairings.firstOrNull { it.id == model.pairingId }
        return AgentAlertKeys.computer(pairing?.pushKey, model.pairingId)
    }

    /** The push key of the computer [model] drives: what a tap or a button
     *  on its notification goes back to. */
    private fun macOf(model: AgentsModel): String? {
        val app = AlmaApplication.app
        return app.pairings.firstOrNull { it.id == model.pairingId }?.pushKey
            ?: if (model === app.agents) app.pairing?.pushKey else null
    }

    /** Takes down [model]'s notifications of these panes, and those of their
     *  terminals another computer pushed. [anyCopy]: a copy's terminal too
     *  (the user opened it), not only the ones [model]'s computer serves. */
    fun remove(model: AgentsModel, panes: Set<String>, anyCopy: Boolean = false) {
        if (panes.isEmpty() || posted.isEmpty()) return
        val mesh = AgentAlertKeys.mesh(panes.mapNotNull { model.snapshot.pane(it) }, ownOnly = !anyCopy)
        cancel(AgentAlertKeys.settled(posted, computerOf(model), panes, mesh))
    }

    private fun cancel(tags: Collection<String>) {
        if (tags.isEmpty()) return
        val nm = runCatching { NotificationManagerCompat.from(context) }.getOrNull() ?: return
        for (t in tags) if (posted.remove(t) != null) nm.cancel(t, id(t))
    }

    /** The panes of [model] another listed computer serves as its own. */
    private fun mirroredOf(model: AgentsModel): Set<String> {
        val fleet = AlmaApplication.app.agentFleet() ?: return emptySet()
        if (fleet.mirrored.isEmpty()) return emptySet()
        val member = fleet.members.firstOrNull { it.model === model } ?: return emptySet()
        return AgentAlertKeys.mirroredIn(fleet.mirrored, member.scope)
    }

    /** A live snapshot arrived: announce the panes that just started
     *  needing the user, on that computer. */
    fun sync(model: AgentsModel) {
        // The cores the computers serve come with their snapshots.
        AlmaApplication.app.notifyStateMayChange()
        val snap = model.snapshot
        // Agents that ask or finish; one that quit isn't announced.
        val waiting = snap.needsYou.filter { it.agent != null }
        // The copy of a terminal its own computer lists is that one's to tell.
        val skip = runCatching { mirroredOf(model) }.getOrDefault(emptySet())
        val fresh = ledger.fresh(computerOf(model), waiting.map { it.id }, skip).toSet()
        if (fresh.isEmpty()) return
        for (pane in waiting) {
            if (pane.id !in fresh) continue
            val tab = snap.tab(pane.tabID)
            if (snap.workspace(pane.workspaceID)?.let { model.isMuted(it) } == true) continue
            if (tab != null && model.isMuted(tab)) continue
            val foreground = ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
            if (foreground && model.visiblePane == pane.id) continue
            val ring = NotifyGate.shared.local(NotifySettings.prefs, urgent = pane.agentStatus == AgentStatus.Blocked)
            if (ring == Ring.None) continue
            if (pane.agentStatus == AgentStatus.Blocked) {
                // The question goes in the body, and the screen it came from
                // rides along so Allow/Deny can check it's still the one.
                main.launch {
                    val screen = try { model.screen(pane, ansi = false) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
                    if (model.snapshot.pane(pane.id)?.agentStatus != AgentStatus.Blocked) return@launch
                    val prompt = screen?.let { PendingPrompt.parse(it) }
                    val what = screen?.let { AlertAsk.of(it) } ?: prompt?.question?.trim()?.takeIf { it.isNotEmpty() } ?: "Needs your input"
                    val canAct = prompt != null && notificationKeys(true, prompt, prompt) != null && notificationKeys(false, prompt, prompt) != null
                    post(model, pane, what, screen.takeIf { canAct }, ring)
                }
            } else {
                post(model, pane, "Finished", null, ring)
            }
        }
    }

    /** The Mac's words for it (alert-text.ts). */
    private fun text(model: AgentsModel, pane: HerdrPane, what: String): Pair<String, String> {
        val snap = model.snapshot
        val tab = snap.tab(pane.tabID)?.displayName.orEmpty()
        val workspace = snap.workspace(pane.workspaceID)?.title.orEmpty()
        val turn = pane.turnTitle?.trim().orEmpty()
        // A pane someone named in herdr goes by that name, as in the list (X: @Orz_C).
        pane.label?.let { name -> return name to listOf(what, turn).filter { it.isNotEmpty() }.joinToString(" · ") }
        if (turn.isNotEmpty()) return turn to listOf(what, tab, workspace).filter { it.isNotEmpty() }.joinToString(" · ")
        val agent = pane.agent?.let { capitalized(it) } ?: "Agent"
        val title = tab.ifEmpty { workspace.ifEmpty { agent } }
        return title to listOf(what, if (tab.isNotEmpty()) workspace else "").filter { it.isNotEmpty() }.joinToString(" · ")
    }

    private fun post(model: AgentsModel, pane: HerdrPane, what: String, screen: String?, ring: Ring) {
        // A headless screenshot run must not stack banners over the screen it shoots.
        if (me.yetone.alma.support.DevFlags.isDevLaunch) return
        val (title, body) = text(model, pane, what)
        val actions = when {
            pane.agentStatus == AgentStatus.Blocked && screen != null -> "blocked"
            pane.agentStatus == AgentStatus.Done -> "done"
            else -> null
        }
        // The computer the pane is on, not the one on screen: a tap and
        // Allow/Deny/Reply go back to it.
        val computer = computerOf(model)
        val mesh = pane.meshKey?.first
        show(pane.id, title, body, actions, screen, macOf(model), AgentAlertPosted(computer, pane.id, mesh), ring, pane.agentStatus.raw)
    }

    /**
     * A pushed agent alert (FCM, kind `agent`): the Mac already chose the
     * words, and its category `herdr.blocked` / `herdr.done` picks the
     * buttons, as the registered UNNotificationCategory does on iOS.
     */
    fun postRemote(paneId: String, title: String, body: String, category: String?, screen: String?, mac: String?, mesh: String? = null, quiet: Boolean = false) {
        val ring = NotifyGate.shared.remote(NotifySettings.prefs, NotifyGate.urgent("agent", category, null), quiet)
        if (ring == Ring.None) return
        val foreground = ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
        val app = AlmaApplication.app
        val peer = app.peerPairing(mac)
        val model = peer?.let { app.peerAgents[it.id] } ?: app.agents
        if (foreground && model?.visiblePane == paneId) return
        val actions = when (category) {
            "herdr.blocked" -> if (screen != null) "blocked" else null
            "herdr.done" -> "done"
            else -> null
        }
        val computer = AgentAlertKeys.computer(mac, peer?.id ?: app.pairing?.id)
        show(paneId, title, body, actions, screen, mac, AgentAlertPosted(computer, paneId, mesh?.takeIf { it.isNotEmpty() }), ring, "push")
    }

    private fun show(paneId: String, title: String, body: String, actions: String?, screen: String?, mac: String?, key: AgentAlertPosted, ring: Ring, why: String) {
        PushCenter.refresh()
        if (!PushCenter.status.isOn) return
        ensureChannel()
        val tag = AgentAlertKeys.tag(key.computer, key.pane, key.mesh)
        val nid = id(tag)
        val tap = PushInfo(AgentRoute.pane(paneId), "agent", mac, System.currentTimeMillis(), mesh = key.mesh).into(
            Intent(context, AlmaActivity::class.java)
                .setAction(PushInfo.ACTION_OPEN)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        )
        val b = NotificationCompat.Builder(context, if (ring == Ring.Quiet) QUIET_CHANNEL else CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_alma)
            .setContentTitle(title)
            .setContentText(body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(body))
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setAutoCancel(true)
            .setContentIntent(PendingIntent.getActivity(context, nid, tap, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
        fun action(name: String, n: Int): Intent =
            Intent(context, AgentNotificationReceiver::class.java).setAction(name)
                .putExtra(EXTRA_PANE, paneId).putExtra(EXTRA_MAC, mac).putExtra(EXTRA_TAG, tag)
                .also { if (screen != null) it.putExtra(EXTRA_SCREEN, screen) }
                .also { it.data = android.net.Uri.parse("alma-herdr://$name/${android.net.Uri.encode(tag)}/$n") }
        if (actions == "blocked" && screen != null) {
            b.addAction(0, "Allow", PendingIntent.getBroadcast(context, nid + 1, action(ACTION_ALLOW, 1), PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
            b.addAction(0, "Deny", PendingIntent.getBroadcast(context, nid + 2, action(ACTION_DENY, 2), PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
        } else if (actions == "done") {
            // A text reply has to be filled in by the system: mutable.
            val input = RemoteInput.Builder(REPLY_KEY).setLabel("Message").build()
            val mutable = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
            val pi = PendingIntent.getBroadcast(context, nid + 3, action(ACTION_REPLY, 3), PendingIntent.FLAG_UPDATE_CURRENT or mutable)
            b.addAction(NotificationCompat.Action.Builder(0, "Reply", pi).addRemoteInput(input).setAllowGeneratedReplies(false).build())
        }
        // With the app open, a pane that finished is already on the agents
        // list: it goes to the shade without a sound or a banner. A pane that
        // needs you still rings (Discord: xiangri1124).
        if (ring == Ring.Quiet || (actions == "done" && ProcessLifecycleOwner.get().lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED))) {
            b.setSilent(true).setPriority(NotificationCompat.PRIORITY_LOW)
        }
        try {
            NotificationManagerCompat.from(context).notify(tag, nid, b.setOnlyAlertOnce(true).build())
            posted[tag] = key
            Log.app.info("agent notification posted ($why) → pane $paneId")
        } catch (e: SecurityException) {
            Log.app.error("agent notification failed: ${e.message}")
        }
    }

    /** The keys that pick `allow`'s option on `now`, when `now` is still the
     *  question the notification showed (`seen`); null otherwise. */
    fun notificationKeys(allow: Boolean, seen: PendingPrompt, now: PendingPrompt): List<String>? {
        if (!now.isSameQuestion(seen)) return null
        val index = if (allow) now.options.indexOfFirst {
            (it.number == "1" && it.label.startsWith("Yes")) || it.label == "Approve" || it.label == "Approve Once"
        }
        else now.options.indexOfFirst { it.label.startsWith("No") || it.label == "Deny" || it.label.startsWith("Deny ") }
        if (index < 0) return null
        val keys = now.options[index].keys
        if (keys != null && keys.size == 1) return keys[0]
        val steps = now.steps(now.row(index)) ?: return null
        return List(kotlin.math.abs(steps)) { if (steps < 0) "up" else "down" } + "enter"
    }

    /** Allow or Deny the question shown on `screen`. False when it is no
     *  longer on the agent's screen (answered on the Mac, or another one). */
    private suspend fun answer(agents: AgentsModel, paneID: String, allow: Boolean, screen: String): Boolean {
        val seen = PendingPrompt.parse(screen) ?: return false
        val res = agents.rpc("pane.read", mapOf("pane_id" to paneID, "source" to "visible", "format" to "text"))
        val text = res["read"]?.get("text")?.string ?: ""
        val now = PendingPrompt.parse(text) ?: return false
        if (!PendingPrompt.sameAsk(seen, screen, now, text)) return false
        val keys = notificationKeys(allow, seen, now) ?: return false
        agents.rpc("pane.send_keys", mapOf("pane_id" to paneID, "keys" to keys))
        return true
    }

    /** A button on an agent's notification. Whatever stops it from going
     *  through comes back as a notification of its own. */
    fun perform(action: String, paneID: String, mac: String?, screen: String?, text: String?, tag: String?) {
        main.launch {
            Log.app.info("notification action $action → pane $paneID")
            val was = tag?.let { posted[it] }
            if (tag != null) cancel(listOf(tag))
            val app = AlmaApplication.app
            val key = app.pairing?.pushKey
            // Another paired computer's agent: answered over its own link,
            // which stays up beside the one on screen.
            var agents = app.agents
            if (mac != null && key != null && key != mac) {
                agents = app.peerPairing(mac)?.let { app.peerAgents[it.id] }
                    ?: return@launch couldNotAnswer(paneID, mac, tag, was, "It's on another device. Open Alma to answer.")
            }
            if (agents == null) return@launch couldNotAnswer(paneID, mac, tag, was, "Alma isn't paired with this device.")
            // The tunnel may have died while the phone slept: one more go.
            for (attempt in 0 until 2) {
                try {
                    when (action) {
                        ACTION_ALLOW, ACTION_DENY -> {
                            if (screen == null) return@launch couldNotAnswer(paneID, mac, tag, was, "Open Alma to answer.")
                            if (!answer(agents, paneID, action == ACTION_ALLOW, screen)) {
                                return@launch couldNotAnswer(paneID, mac, tag, was, "The question changed. Open Alma to see it.")
                            }
                        }
                        ACTION_REPLY -> {
                            val words = text?.trim().orEmpty()
                            if (words.isEmpty()) return@launch
                            agents.prompt(paneID, words)
                        }
                    }
                    return@launch
                } catch (e: CancellationException) {
                    throw e
                } catch (e: me.yetone.alma.networking.DeliveryUnknown) {
                    // It went out and the link dropped before the answer: the
                    // agent may have it, and a second go would run it twice.
                    return@launch
                } catch (e: Throwable) {
                    if (attempt == 0) { delay(1_000); continue }
                    return@launch couldNotAnswer(paneID, mac, tag, was, e.message ?: "Something went wrong.")
                }
            }
        }
    }

    private fun couldNotAnswer(paneID: String, mac: String?, tag: String?, was: AgentAlertPosted?, why: String) {
        ensureChannel()
        val t = tag ?: AgentAlertKeys.tag(AgentAlertKeys.computer(mac, null), paneID, null)
        val nid = id(t)
        val tap = PushInfo(AgentRoute.pane(paneID), "agent", mac).into(
            Intent(context, AlmaActivity::class.java)
                .setAction(PushInfo.ACTION_OPEN)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        )
        val n = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_alma)
            .setContentTitle("Couldn't answer the agent")
            .setContentText(why)
            .setAutoCancel(true)
            .setContentIntent(PendingIntent.getActivity(context, nid, tap, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE))
            .build()
        try {
            NotificationManagerCompat.from(context).notify(t, nid, n)
            posted[t] = was ?: AgentAlertPosted(AgentAlertKeys.computer(mac, null), paneID, null)
        } catch (_: SecurityException) {
        }
    }
}

/** Allow, Deny and Reply on an agent's notification, without opening the app. */
class AgentNotificationReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val pane = intent.getStringExtra(AgentNotifications.EXTRA_PANE) ?: return
        val text = RemoteInput.getResultsFromIntent(intent)?.getCharSequence(AgentNotifications.REPLY_KEY)?.toString()
        val pending = goAsync()
        AgentNotifications.perform(
            intent.action ?: return pending.finish(),
            pane,
            intent.getStringExtra(AgentNotifications.EXTRA_MAC),
            intent.getStringExtra(AgentNotifications.EXTRA_SCREEN),
            text,
            intent.getStringExtra(AgentNotifications.EXTRA_TAG),
        )
        // The work runs on the app's own scope; the broadcast only has to
        // hand it over.
        pending.finish()
    }
}

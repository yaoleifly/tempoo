// Root observable state: pairing → backend → socket → threads. One instance
// lives for the app's lifetime (AlmaApplication.app). Port of App/AppModel.swift;
// Compose snapshot state stands in for @Observable, Dispatchers.Main for @MainActor.

package me.yetone.alma.app

import me.yetone.alma.personal.markRead
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.structuralEqualityPolicy
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentsModel
import me.yetone.alma.artifacts.TerminalScheme
import me.yetone.alma.chat.keepsSideChats
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.CompactionHeal
import me.yetone.alma.chat.ContextUsage
import me.yetone.alma.chat.ComposerSpeed
import me.yetone.alma.chat.composerSpeed
import me.yetone.alma.chat.withSpeed
import me.yetone.alma.chat.ModelInfo
import me.yetone.alma.chat.scheduledSend
import me.yetone.alma.chat.ThreadModel
import me.yetone.alma.chat.Workspace
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.AppSettings
import me.yetone.alma.networking.ProjectThreadSort
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.DesktopUpdate
import me.yetone.alma.settings.DesktopRestart
import me.yetone.alma.settings.RelaySignIn
import me.yetone.alma.networking.DirectBackend
import me.yetone.alma.networking.PendingQuestion
import me.yetone.alma.networking.QuestionAnswer
import me.yetone.alma.networking.HandoffEvent
import me.yetone.alma.networking.HandoffSocket
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.networking.RelayBackend
import me.yetone.alma.networking.ThreadEvent
import me.yetone.alma.networking.ThreadSocket
import me.yetone.alma.pairing.DeviceIdentity
import me.yetone.alma.pairing.MacIdentity
import me.yetone.alma.pairing.Pairing
import me.yetone.alma.pairing.PairingLink
import me.yetone.alma.pairing.PairingStore
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayTunnel
import me.yetone.alma.relay.DirectRoad
import me.yetone.alma.relay.TunnelRoute
import me.yetone.alma.chat.SendOutbox
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.PairingScoped
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Log
import java.time.Instant
import java.util.UUID

sealed class ConnectionStatus {
    data object Unpaired : ConnectionStatus()
    data object Connecting : ConnectionStatus()
    data object Online : ConnectionStatus()
    data class Offline(val reason: String) : ConnectionStatus()

    val isOnline: Boolean get() = this == Online
}

class AppModel private constructor(
    /** Set in one that only runs the side chats of another paired computer:
     *  the app whose computer is on screen. See [aside]. */
    internal val root: AppModel?,
) {
    constructor() : this(null)

    val isAside: Boolean get() = root != null

    internal companion object {
        /** How long an aside listens on after its last side chat closed. */
        var ASIDE_RESTS_MS = 30_000L
        /** An Alma without side chats is asked again after this: it updates. */
        const val SIDE_ANSWER_STAYS_MS = 300_000L
        /** What a computer says about chats an aside does not show. */
        val ASIDE_SKIPS = setOf(
            "lead_changed", "personal_state_changed", "bot_state_changed", "room_state_changed", "thread_read", "pats_updated",
            "legion_changed", "board_changed", "board_run_changed", "card_share_updated", "workspace_created", "workspace_updated", "workspace_deleted", "relay_sign_in",
        )
        /** A drop this soon after coming to the foreground is expected. */
        const val RESUME_DROP_WINDOW_MS = 10_000L
        /** How long a chat made ready by a touch waits for its page. */
        const val READIED_STAYS_MS = 2_000L
        /** How long an expected drop gets to come back before it is reported. */
        const val EXPECTED_DROP_HOLD_MS = 6_000L
        /** Any other drop: the Mac reconnecting to the relay, a phone
         *  network hiccup. Long enough for one to come back. */
        const val DROP_HOLD_MS = 5_000L
        const val ACTIVITY_COALESCE_MS = 20_000L
    }

    /** Main-thread scope: every state write happens here, like @MainActor. */
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    /** One thread-list fetch at a time (ListFetches); replaced with each
     *  connection, so a fetch stuck on the old link is never waited on. */
    private var listFetches = ListFetches<ListFetch>(scope)
    private var leadFetches = RetriedFetch(scope)

    var pairing by mutableStateOf<Pairing?>(null); private set
    var pairings by mutableStateOf<List<Pairing>>(emptyList()); private set
    var backend by mutableStateOf<Backend?>(null); private set
    var api by mutableStateOf<AlmaApi?>(null); private set
    var socket by mutableStateOf<ThreadSocket?>(null); private set
    /** Set when a chat's New Replies dots go back to the list, which
     *  scrolls to them and clears it. */
    var revealReplies by mutableStateOf(false)
    private var questionSocket: HandoffSocket? = null
    private var approvalSocket: HandoffSocket? = null
    private var approvalJob: Job? = null
    /** Tool calls (a Bash command, say) waiting on the user's OK, newest last. */
    var pendingApprovals by mutableStateOf<List<PendingApproval>>(emptyList()); private set
    /** What Alma's own chats may do without asking. */
    val toolModes = me.yetone.alma.chat.ToolModes()
    var agents by mutableStateOf<AgentsModel?>(null); private set
    /** The agents on every other paired computer, kept connected beside the
     *  one on screen: the agents page lists them all together, and each
     *  one's actions go to its own computer (X: @Orz_C). */
    var peerAgents by mutableStateOf<Map<String, AgentsModel>>(emptyMap()); private set
    private val peerBackends = HashMap<String, Backend>()
    private val peerApis = HashMap<String, AlmaApi>()
    /** The other computers' side chats, by pairing: see [aside]. */
    private val asides = HashMap<String, AppModel>()
    private var asideReading: Job? = null
    private var asideRest: Job? = null
    private var asideRoute: UUID? = null
    /** Whether each other computer's Alma runs side chats, as it last said,
     *  and when that was. */
    private val sideAnswers = HashMap<String, Pair<Boolean, Long>>()
    private val sideAsking = HashMap<String, kotlinx.coroutines.Deferred<Boolean?>>()
    /** Stand-in computers beside the one on screen (ALMA_DEV_HERDR_PEERS). */
    private var devPeers: List<Pairing> = emptyList()
    var pendingQuestions by mutableStateOf<List<PendingQuestion>>(emptyList()); private set
    var status by mutableStateOf<ConnectionStatus>(ConnectionStatus.Unpaired); private set
    /** The other paired computers: online or not, as the relay last said,
     *  for the device menus and Settings → Your Devices (Discord: jjb). */
    val presence = androidx.compose.runtime.mutableStateMapOf<String, me.yetone.alma.pairing.PairingPresence>()
    private var presenceAskedAt = 0L

    /** When the app last came to the foreground. Android may drop a
     *  backgrounded app's sockets, so the link often drops right after, and
     *  its full redial (TLS, the E2E handshake through the relay, the socket
     *  open) takes a few seconds: the note used to flash on nearly every
     *  unlock. */
    private var resumedAt: Long? = null
    /** When the threads socket last dropped, for the "back after" log line. */
    private var linkDownAt: Long? = null
    private var bootstrapRetry: Job? = null
    private var bootstrapRetryDelayMs = 2_000L

    private var lastRoute: TunnelRoute? = null
    var route by mutableStateOf<TunnelRoute?>(null); private set
    /** Which direct road (the LAN, Tailscale, the internet); null on the relay or while not connected. */
    var road by mutableStateOf<DirectRoad?>(null); private set
    private fun applyRoute(r: TunnelRoute?, d: DirectRoad?) {
        road = d
        if (r == route) return
        route = r
        if (r == null) return
        if (r == TunnelRoute.Direct && lastRoute == TunnelRoute.Relay && LocalRouteNotice.on) movedToLocal = Instant.now()
        lastRoute = r
        // The tunnel is back or moved: sockets dial now, not after their backoff.
        agents?.redialNow()
        socket?.redialNow()
        questionSocket?.redialNow()
        approvalSocket?.redialNow()
    }

    /** Bumped whenever the app returns to the foreground so ReconnectingNote resets sleep time. */
    var foregroundTick by mutableIntStateOf(0); private set
    private var syncConnectedGen = 0L
    private var resumeGeneration = 0L

    /** When the tunnel last moved from the relay onto the local network. */
    var movedToLocal by mutableStateOf<Instant?>(null)
    /** When a tapped herdr alert turned out to be about a chat closed since;
     *  the root says so where the reader is. */
    var herdrChatClosedAt by mutableStateOf<Instant?>(null)
    var connectionGeneration by mutableIntStateOf(0); private set

    var settings by mutableStateOf(AppSettings.from(null)); private set
    var models by mutableStateOf<List<ModelInfo>>(emptyList()); private set
    var threads by mutableStateOf<List<ChatThread>>(emptyList()); private set
    var generatingIds by mutableStateOf<Set<String>>(emptySet()); private set
    /** Alma thread IDs with an active background subagent run still streaming. */
    var subagentWorkingIds by mutableStateOf<Set<String>>(emptySet()); private set
    /** Alma thread IDs currently actively leading (Lead mode on or working/needs-you children). */
    var activeLeadIds by mutableStateOf<Set<String>>(emptySet()); private set
    /** Alma thread IDs that are Leads with at least one actively working child. */
    var workingLeadIds by mutableStateOf<Set<String>>(emptySet()); private set
    private var liveLeadParents by mutableStateOf<Map<String, String>>(emptyMap())
    /** One result for the whole selection, refreshed even when only the socket has seen a turn. */
    private val archiveHolds by derivedStateOf(structuralEqualityPolicy()) {
        withLeadsAbove(threads, workingLeadIds + generatingIds + subagentWorkingIds, liveLeadParents, leadsKnown)
    }
    /** False until this computer has said which Leads work, and again once that
     *  may be out of date: until then a chat that leads others can't be archived. */
    private var leadsKnown by mutableStateOf(false)
    /** Local Herdr pane IDs that are Leads with at least one actively working child. */
    var workingHerdrLeadPaneIds by mutableStateOf<Set<String>>(emptySet()); private set
    /** Alma thread IDs currently linked as children of any Lead session. */
    var leadChildIds by mutableStateOf<Set<String>>(emptySet()); private set
    private var subagentSnapshotIds: Set<String> = emptySet()
    private val liveSubagentRuns = HashMap<String, MutableSet<String>>()
    /** The personal agent's background runs, for the session chips on screen. */
    val personalRuns = me.yetone.alma.personal.PersonalRunStore(scope)
    /** The computer's boards (docs/board.md). */
    val boards = me.yetone.alma.agents.BoardStore(scope)
    var threadsLoaded by mutableStateOf(false); private set
    /** Bumped by a change made to the list on this phone (a chat deleted,
     *  renamed, filed elsewhere, marked read): the list shows it in the same
     *  frame, where what the computer sends gathers a moment first
     *  (ListShape). */
    var listEdits by mutableIntStateOf(0); private set

    /** "Mark as Read" on a row of the list. */
    fun markReadHere(id: String) {
        newReplies.markSeen(id)
        listEdits++
    }
    /** This computer's chats as the phone last saw them (see ThreadCache). */
    private val threadCache: me.yetone.alma.chat.ThreadCache? get() = me.yetone.alma.chat.ThreadCache.forPairing(pairing?.id)
    var workspaces by mutableStateOf<List<Workspace>>(emptyList()); private set
    /** The GTD layout's labels (GET /api/thread-labels). */
    var threadLabels by mutableStateOf<List<me.yetone.alma.chat.ThreadLabel>>(emptyList()); private set
    /** Smart Classification state (/api/smart-categories). */
    var smartCategories by mutableStateOf(me.yetone.alma.threads.SmartCategoriesState.Empty); private set
    var smartCategoriesLoaded by mutableStateOf(false); private set
    private var smartAutoTriggered = false

    var pendingPairingLink by mutableStateOf<PairingLink?>(null)

    /** The conversation on screen; its notifications stay silent, and
     *  opening it reads its new reply. */
    var visibleThread: ThreadModel? = null
        set(v) {
            field = v
            // A side chat may be on another computer ([aside]).
            if (v != null && v.pairingId == pairing?.id) { newReplies.markSeen(v.threadId); failedReplies = failedReplies - v.threadId }
        }
    /** Chats whose last reply failed while they were not on screen; a bot's
     *  avatar shows it until the chat is read or its next turn starts. */
    var failedReplies by mutableStateOf<Set<String>>(emptySet()); private set
    /** Replies that ended while their chat was closed (New Replies). */
    val newReplies = me.yetone.alma.threads.NewReplies(
        { pairing?.id }, { threads.mapTo(HashSet()) { it.id } },
        onRead = { PushCenter.removeReply(it); postReadIfNew(it) },
        onEndedInView = { postRead(it) },
        shouldSuppress = { shouldSuppressLeadChildUnread(it) },
        off = isAside,
    )

    /** Read here, read on the computer and the other phones too (Discord:
     *  Been, "已读的 Replies 电脑和移动端没有同步"): whenever the chat
     *  changed since it was last read anywhere. */
    private fun postReadIfNew(id: String) {
        val t = threads.firstOrNull { it.id == id }
        if (id in newReplies.unseen || (t != null && (t.readAt ?: java.time.Instant.EPOCH) < latestActivity(t))) postRead(id)
    }

    private fun postRead(id: String) {
        val api = api ?: return
        if (id.startsWith("draft-")) return
        scope.launch { runCatching { api.markRead(id) } }
    }
    /** A hardware-keyboard command for the chat list (KeyCommands.kt). */
    var keyRequest by mutableStateOf<KeyRequest?>(null)
    var requestedThreadId by mutableStateOf<String?>(null)
    /** Armed once per fresh process when Android killed the app in the
     *  background and dropped savedInstanceState; consumed by ThreadsView. */
    private var navRestoreArmed = false
    private var pendingSubagentRestore: me.yetone.alma.threads.SubagentRestoreSnapshot? = null

    fun armNavRestore() { navRestoreArmed = true }

    fun consumeNavRestore(): Boolean {
        val armed = navRestoreArmed
        navRestoreArmed = false
        return armed
    }

    fun stageSubagentRestore(snapshot: me.yetone.alma.threads.SubagentRestoreSnapshot?) {
        pendingSubagentRestore = snapshot
    }

    fun consumeSubagentRestore(route: String): me.yetone.alma.threads.SubagentRestoreSnapshot? {
        val snap = pendingSubagentRestore ?: return null
        if (snap.route != route) return null
        pendingSubagentRestore = null
        return snap
    }
    /** Bumped on every `legion_changed` (and on reconnecting): the squad
     *  bars read their operation again (docs/legion.md). */
    var legionTick by mutableIntStateOf(0); private set
    /** Multi-bot personal agents, collaborative rooms, and speaking-bot state. */
    val bots = me.yetone.alma.personal.BotsModel(scope)
    /** A tapped Legion question: the battle sheet of that operation opens
     *  in the conversation the tap opened (LegionBar takes it). */
    var legionOpen by mutableStateOf<me.yetone.alma.legion.LegionOpenRequest?>(null)
    /** The chat list is open over Alma's home (ThreadsView keeps this).
     *  Another computer picked from there opens on its list too, not on
     *  its home (Discord: Been). Plain fields: nothing draws from them. */
    var chatListOpen = false
    /** Set by a switch made from the chat list; the new computer's
     *  ThreadsView takes it and opens its list. */
    var landOnChatList = false
    /** Settings is up (RootView shows it). It stays up across a switch
     *  to another computer made in it (Discord: Been). */
    var settingsOpen by mutableStateOf(false)
    /** The request opens its page over the one showing (Back returns
     *  there), rather than making it the only page. */
    var requestedPush = false
    /** What a launcher shortcut asked for (Shortcuts.kt); ThreadsView
     *  opens the page and hands the composer its part. */
    var pendingIntent by mutableStateOf<PendingShortcut?>(null)
    /** Alma's conversation is on screen for a shortcut: its composer listens. */
    var composerIntent by mutableStateOf<PendingShortcut?>(null)
    /** Text shared from another app, waiting for the reader to pick its
     *  chat (ShareTarget.kt). */
    var pendingShare by mutableStateOf<me.yetone.alma.chat.SharedText?>(null)
    /** A shared text on its way into a chat's composer. */
    var shareDraft by mutableStateOf<me.yetone.alma.chat.ShareDraft?>(null)
    /** A tapped compose link (support/ComposeLink.kt) the chat list opens. */
    var composeLink by mutableStateOf<me.yetone.alma.support.ComposeLink?>(null)
    var landOnAnswerThreadId by mutableStateOf<String?>(null)

    /** The chat whose composer takes the keyboard as soon as it is there: a
     *  notification's "Reply" that couldn't take the words itself. */
    var writeIn by mutableStateOf<WriteIn?>(null)

    class WriteIn(val threadId: String, private val at: Long = android.os.SystemClock.elapsedRealtime()) {
        val expired: Boolean get() = android.os.SystemClock.elapsedRealtime() - at > 30_000
    }

    /** The model and effort picked for the computer on screen: each
     *  computer has its own providers, so each keeps its own pick. */
    var selectedModel by mutableStateOf<String?>(null); private set
    fun updateSelectedModel(v: String?) { selectedModel = v; PairingScoped.set(PairingScoped.MODEL, pairing?.id, v) }
    var reasoningEffort by mutableStateOf<String?>(null); private set
    fun updateReasoningEffort(v: String?) { reasoningEffort = v; PairingScoped.set(PairingScoped.EFFORT, pairing?.id, v) }
    /** Fast for new chats, the last one chosen (null: never chosen). */
    var fastMode by mutableStateOf<Boolean?>(null); private set
    /** That Fast was Ultrafast (Codex offers it for some models). */
    var ultrafast by mutableStateOf(false); private set
    fun updateSpeed(v: ComposerSpeed) {
        fastMode = v.isFast
        ultrafast = v == ComposerSpeed.Ultrafast
        PairingScoped.set(PairingScoped.FAST, pairing?.id, if (v.isFast) "on" else "off")
        PairingScoped.set(PairingScoped.ULTRAFAST, pairing?.id, if (ultrafast) "on" else null)
    }
    private fun loadComposerPicks() {
        selectedModel = PairingScoped.get(PairingScoped.MODEL, pairing?.id)
        reasoningEffort = PairingScoped.get(PairingScoped.EFFORT, pairing?.id)
        fastMode = PairingScoped.get(PairingScoped.FAST, pairing?.id)?.let { it == "on" }
        ultrafast = PairingScoped.get(PairingScoped.ULTRAFAST, pairing?.id) == "on"
        // Both project orders from the first frame, before the computer
        // answers (Discord: Been): the list opened in the computer's order
        // and then jumped to the phone's own.
        loadPhoneProjectOrder()
    }

    /** The connection to [pairingId], while it is the computer on screen.
     *  Work begun for one computer asks through these, so after a switch it
     *  finds nothing instead of reaching the next computer. */
    fun apiFor(pairingId: String?): AlmaApi? = if (pairingId == pairing?.id) api else null
    fun socketFor(pairingId: String?): ThreadSocket? = if (pairingId == pairing?.id) socket else null

    // Notifications (see PushNotifications.kt)

    /** The system's notification permission, as PushCenter last read it. */
    val notificationStatus: NotificationStatus get() = PushCenter.status
    /**
     * Whether the Mac can deliver a push, learned from registering the FCM
     * token (null until a Mac answered). Without it, notifications are still
     * raised locally from the live sockets while the process lives.
     */
    var pushCapable by mutableStateOf<Boolean?>(null); private set
    /** Why a push can't travel when it isn't Remote Access being off:
     *  "relay" is a self-hosted relay without push keys. */
    var pushBlocked by mutableStateOf<String?>(null); private set

    /** The computer's own Alma update, as its updater reports it (null until asked). */
    var desktopUpdate by mutableStateOf<DesktopUpdate?>(null); private set
    /** Set while the computer restarts into an update this phone asked for. */
    var desktopRestarting by mutableStateOf<DesktopRestart?>(null); private set
    /** How the computer's sign-in to the relay stands (null until known). */
    var relaySignIn by mutableStateOf<RelaySignIn?>(null); private set
    private var signInBlocks by mutableStateOf(false)
    /** The phone is offline and that sign-in is why: the relay was reached
     *  and has no such computer. */
    val relaySignInBlocks get() = signInBlocks && !status.isOnline
    /** Settings wears a dot: the computer has an update, or needs signing in
     *  to the relay again. */
    val settingsNeedsAttention
        get() = relaySignIn?.needsSignIn == true || (desktopUpdate?.needsAttention == true && desktopRestarting == null)
    private var desktopUpdatePoll: Job? = null
    /** Asks the computer until it is back from that restart. */
    private var desktopRestartPoll: Job? = null

    /** The FCM registration token, kept across launches like iOS keeps its APNs token. */
    var pushToken by mutableStateOf<String?>(Defaults.string("push.fcmToken")); private set
    private var pushRegistrationJob: Job? = null

    fun didReceivePushToken(token: String) {
        if (pushToken == token) return
        pushToken = token
        Defaults.set("push.fcmToken", token)
        registerPushDevice()
    }

    /**
     * Hand the Mac our token. Idempotent on the Mac's side, so it runs on
     * every connection and every token change; the answer says whether a
     * push can travel at all (relay tunnel, not LAN).
     */
    private fun pushDeviceBody(token: String, link: me.yetone.alma.pairing.PairingLink): JsonValue = JsonValue.of(
        "token" to token,
        "platform" to "android",
        "environment" to (if (me.yetone.alma.BuildConfig.DEBUG) "development" else "production"),
        "deviceName" to me.yetone.alma.support.Platform.deviceName,
        "appVersion" to me.yetone.alma.support.Platform.versionString,
        "deviceId" to DeviceIdentity.id(link),
        "notify" to notifyBody(),
    )

    /**
     * The phone's Notifications settings for every computer (NotifyPrefs.kt),
     * with the Herdr Cores the paired computers serve, so a meshed computer
     * leaves its copy of their terminals to them, and the UI language.
     */
    private fun notifyBody(): JsonValue {
        val snapshots = listOfNotNull(agents?.snapshot) + peerAgents.values.map { it.snapshot }
        val lang = me.yetone.alma.support.L10n.lang.takeIf { it == "zh" || it == "ko" } ?: "en"
        return NotifySettings.prefs.body(NotifyPrefs.mirrors(snapshots), lang)
    }

    /** The `notify` the computers were last given. */
    private var notifySent: String? = null
    private var notifyResend: Job? = null

    /**
     * The settings, the language or the cores changed: every computer gets
     * them again, once things settle (a snapshot comes every few seconds,
     * and a picker may be flicked through).
     */
    fun notifyStateMayChange() {
        if (pushToken == null) return
        val now = notifyBody().text
        if (now == notifySent) return
        notifyResend?.cancel()
        notifyResend = scope.launch {
            delay(1_500)
            registerPushDevice()
        }
    }

    /** Another paired computer gets the token too: its agents' alerts reach
     *  the phone whichever computer is on screen. */
    private fun registerPushOn(b: Backend, link: me.yetone.alma.pairing.PairingLink) {
        val token = pushToken ?: return
        scope.launch { runCatching { b.post("/api/mobile/push-devices", pushDeviceBody(token, link)) } }
    }

    private fun registerPushDevice() {
        notifyResend?.cancel()
        if (pushToken != null) notifySent = notifyBody().text
        for (p in peerPairings) peerBackends[p.id]?.let { registerPushOn(it, p.link) }
        val api = api ?: return
        val token = pushToken ?: return
        val link = pairing?.link ?: return
        pushRegistrationJob?.cancel()
        pushRegistrationJob = scope.launch {
            val environment = if (me.yetone.alma.BuildConfig.DEBUG) "development" else "production"
            val body = pushDeviceBody(token, link)
            try {
                val r = api.backend.post("/api/mobile/push-devices", body)
                if (r.isOK) {
                    pushCapable = r.json?.get("pushCapable")?.bool ?: false
                    pushBlocked = r.json?.get("pushBlocked")?.string
                    Log.app.info("push device registered ($environment, capable=${pushCapable == true})")
                } else {
                    // A Mac that predates Android push answers 400 "Unsupported
                    // platform"; local notifications keep working.
                    Log.app.error("push device registration rejected: HTTP ${r.status}")
                }
            } catch (e: Throwable) {
                if (e is kotlinx.coroutines.CancellationException) throw e
                Log.app.error("push device registration failed: ${e.message}")
            }
        }
    }

    suspend fun refreshNotificationStatus() { PushCenter.refresh() }

    /** The system prompt, from the Settings button. */
    suspend fun requestNotifications() {
        PushCenter.request()
        Defaults.set("notifications.asked", true)
    }

    /**
     * First successful connection on this phone: one system prompt, a beat
     * after the list has drawn. A decline is final until the reader visits
     * Settings; the app never nags on later launches.
     */
    private fun askForNotificationsOnce() {
        PushCenter.refresh()
        // Screenshot runs open on a page: a permission prompt would cover it.
        if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_SCREEN") != null) return
        if (notificationStatus != NotificationStatus.NotDetermined || Defaults.bool("notifications.asked")) return
        Defaults.set("notifications.asked", true)
        scope.launch {
            delay(1200)
            if (!status.isOnline) return@launch
            PushCenter.request()
        }
    }

    /** The live model of a conversation open on this phone, if any. */
    fun openThreadModel(id: String): ThreadModel? = threadModels[id]

    private val threadModels = HashMap<String, ThreadModel>()
    /** Closed pages' models still attached (and so still fed by the
     *  socket), for going back to them without a fetch. */
    private val warm = WarmModels<ThreadModel>(2)
    private var eventJob: Job? = null
    private var questionJob: Job? = null

    /** The phone's own project order for the computer on screen, or null
     *  to follow its sidebar. Declared before init, which loads it. */
    var phoneProjectOrder by mutableStateOf<List<String>?>(null); private set
    /** Settings were read from the computer on screen (not left from another). */
    private var settingsFresh by mutableStateOf(false)
    /** This launch has read the computer's settings. */
    val settingsKnown: Boolean get() = settingsFresh

    init {
        // Nothing of this launch is an aside's to take.
        if (root == null) launched()
    }

    private fun launched() {
        Log.app.info("launch ${Log.deviceLine}")
        NotifySettings.onChange = { notifyStateMayChange() }
        pairings = PairingStore.loadAll()
        pairing = pairings.firstOrNull { it.id == PairingStore.activeId } ?: pairings.firstOrNull()
        // Headless screenshot runs reach the Mac directly, like the iOS
        // simulator's ALMA_DEV_BASE_URL (iOS uses it only when unpaired; an
        // emulator keeps its real pairing across runs, so here it wins).
        // Never persisted. DEBUG only, via DevFlags.
        me.yetone.alma.support.DevFlags.env("ALMA_DEV_BASE_URL")?.let { dev ->
            PairingLink.parse("alma://connect?u=$dev")?.let {
                // Like an unpaired simulator: only the dev Mac is listed.
                pairings = emptyList()
                pairing = Pairing("dev", it, java.time.Instant.now())
            }
        }
        // Headless runs: switch to another paired computer 3s in.
        me.yetone.alma.support.DevFlags.env("ALMA_DEV_SWITCH")?.let { id ->
            scope.launch { kotlinx.coroutines.delay(3000); switchTo(id) }
        }
        PairingScoped.migrate(pairing?.id)
        // Pairings saved before one computer was known by its id.
        for ((old, into) in PairingStore.duplicates(pairings, pairing?.id)) {
            pairings.firstOrNull { it.id == old }?.let { retire(it, into = into) }
        }
        loadComposerPicks()
        if (pairing != null) connect()
    }

    // Pairing

    fun pair(link: PairingLink) {
        val p = PairingStore.save(link)
        pairings = PairingStore.loadAll()
        switchTo(p.id, force = true)
    }

    fun switchTo(id: String, force: Boolean = false) {
        val p = pairings.firstOrNull { it.id == id } ?: return
        if (!force && p.id == pairing?.id) return
        Log.app.info("switch to Mac ${p.id}")
        landOnChatList = chatListOpen
        undoDelete.settle()
        PairingStore.activeId = p.id
        disconnect()
        resetMacState()
        pairing = p
        loadComposerPicks()
        connect()
    }

    fun unpair() { pairing?.id?.let { forget(it) } }

    fun forget(id: String) {
        val isActive = pairing?.id == id
        // Say goodbye first: that Mac must stop pushing to a phone that no
        // longer shows its conversations.
        val api = api
        val token = pushToken
        if (isActive && api != null && token != null) {
            scope.launch { runCatching { api.backend.delete("/api/mobile/push-devices/" + java.net.URLEncoder.encode(token, "UTF-8")) } }
        }
        PairingStore.remove(id)
        PairingScoped.forget(id)
        me.yetone.alma.chat.CardShareStore.reset(id)
        me.yetone.alma.agents.AgentCache.forPairing(id)?.clear()
        me.yetone.alma.chat.ThreadCache.forPairing(id)?.clear()
        pairings = PairingStore.loadAll()
        if (!isActive) { syncPeerAgents(); return }
        val next = pairings.firstOrNull()
        if (next != null) {
            switchTo(next.id, force = true)
        } else {
            disconnect()
            resetMacState()
            pairing = null
            settingsOpen = false
            loadComposerPicks()
        }
    }

    private fun resetMacState() {
        threads = emptyList()
        settingsFresh = false
        workspaces = emptyList()
        threadLabels = emptyList()
        smartCategories = me.yetone.alma.threads.SmartCategoriesState.Empty
        smartCategoriesLoaded = false
        smartAutoTriggered = false
        threadsLoaded = false
        trash = null
        trashUnsupported = false
        models = emptyList()
        generatingIds = emptySet()
        compactingIds = emptySet()
        subagentWorkingIds = emptySet()
        activeLeadIds = emptySet()
        workingLeadIds = emptySet()
        liveLeadParents = emptyMap()
        leadsKnown = false
        workingHerdrLeadPaneIds = emptySet()
        leadChildIds = emptySet()
        subagentSnapshotIds = emptySet()
        liveSubagentRuns.clear()
        newReplies.reset()
        personalRuns.reset()
        boards.reset()
        me.yetone.alma.chat.CardShareStore.reset(null)
        pairing?.id?.let { me.yetone.alma.chat.CardShareStore.invalidateLoaded(it) }
        requestedThreadId = null
        requestedPush = false
        composerIntent = null
        shareDraft = null
        landOnAnswerThreadId = null
        visibleThread = null
        pushCapable = null
        pushBlocked = null
        desktopUpdate = null
        relaySignIn = null
        signInBlocks = false
        desktopRestarting = null
        desktopUpdatePoll?.cancel()
        desktopUpdatePoll = null
        desktopRestartPoll?.cancel()
        desktopRestartPoll = null
        movedToLocal = null
        status = ConnectionStatus.Unpaired
    }

    // Connection

    /** Tests: talk to [b] as the paired computer, with no pairing or socket. */
    @androidx.annotation.VisibleForTesting
    internal fun useBackendForTesting(b: Backend, asBackend: Boolean = false, live: ThreadSocket? = null) {
        api = AlmaApi(b)
        if (live != null) socket = live
        // [asBackend]: also as [backend], for what reads the computer
        // through it (an agent's Files).
        if (asBackend) backend = b
    }

    /** Tests: [a] as the paired computer's agents. */
    @androidx.annotation.VisibleForTesting
    internal fun useAgentsForTesting(a: AgentsModel) {
        agents = a
    }

    fun connect() {
        val pairing = pairing ?: return
        if (backend != null) return
        val b: Backend = if (pairing.link.e2e) RelayBackend(pairing.link.target, pairing.link.code) else DirectBackend(pairing.link.target)
        backend = b
        me.yetone.alma.chat.LiveTranslator.attach(b)
        route = null
        road = null
        lastRoute = null
        if (b is RelayBackend) {
            scope.launch {
                b.tunnel.observeRoute { r, d -> scope.launch { if (backend === b) applyRoute(r, d) } }
            }
        }
        val api = AlmaApi(b, pairing.id)
        this.api = api
        status = ConnectionStatus.Connecting
        listFetches = ListFetches(scope)
        leadFetches = RetriedFetch(scope)
        listen(b)
        // Whose chats the bots' and rooms' are, as last time: before the list
        // below, not after the computer has answered.
        bots.cache = threadCache
        if (!bots.loaded) bots.restore(bots.cache?.bots())
        // The list as it was last time, until the computer's own answer.
        if (!threadsLoaded && threads.isEmpty()) {
            threadCache?.list()?.let { cached ->
                api.listing = cached.listing
                threads = listed(cached.threads)
                if (workspaces.isEmpty()) workspaces = cached.workspaces
            }
        }
        val agents = AgentsModel(b, scope, me.yetone.alma.agents.AgentCache.forPairing(pairing.id), pairing.id)
        this.agents = agents
        agents.start()
        syncPeerAgents()
        scope.launch { bootstrap() }
    }

    /** The sockets a computer's news comes over. */
    private fun listen(b: Backend) {
        val socket = ThreadSocket(b)
        this.socket = socket
        connectionGeneration += 1
        eventJob = scope.launch {
            val events = socket.events()
            launch { socket.start() }
            events.collect { if (isActive) handle(it) }
        }
        if (!isAside) listenForAsks()
    }

    /** What a turn there waits on the user for. An aside listens only once
     *  one of its side chats may run commands: the computer takes a phone
     *  that listens for one that shows what every chat of it asks. */
    fun listenForAsks() {
        val b = backend ?: return
        if (questionSocket != null) return
        val qs = HandoffSocket(b, "/ws/handoff/user-questions")
        questionSocket = qs
        questionJob = scope.launch {
            val events = qs.events()
            launch { qs.start() }
            events.collect { if (isActive) handleQuestion(it) }
        }
        // While the phone listens here, a server with no desktop window (a
        // headless alma-server) asks the phone instead of refusing.
        val aps = HandoffSocket(b, "/ws/handoff/tool-approvals")
        approvalSocket = aps
        approvalJob = scope.launch {
            val events = aps.events()
            launch { aps.start() }
            events.collect { if (isActive) handleApproval(it) }
        }
    }

    @androidx.annotation.VisibleForTesting
    internal val isListening: Boolean get() = socket != null

    /** Hangs up what [listen] opened. */
    private fun stopListening(): Job {
        eventJob?.cancel(); eventJob = null
        questionJob?.cancel(); questionJob = null
        approvalJob?.cancel(); approvalJob = null
        val s = socket
        val q = questionSocket
        val ap = approvalSocket
        socket = null
        questionSocket = null
        approvalSocket = null
        pendingQuestions = emptyList()
        pendingApprovals = emptyList()
        toolModes.clear()
        return CoroutineScope(Dispatchers.IO).launch {
            runCatching { s?.stop() }
            runCatching { q?.stop() }
            runCatching { ap?.stop() }
        }
    }

    // Side chats on another computer

    /** Whether [computer]'s Alma runs side chats; null until it has said. */
    fun runsSideChats(computer: String): Boolean? {
        val (yes, at) = sideAnswers[computer] ?: return null
        return if (yes || android.os.SystemClock.elapsedRealtime() - at < SIDE_ANSWER_STAYS_MS) yes else null
    }

    suspend fun askRunsSideChats(computer: String): Boolean? {
        runsSideChats(computer)?.let { return it }
        val asking = sideAsking[computer] ?: run {
            val api = api(computer) ?: return null
            scope.async(start = kotlinx.coroutines.CoroutineStart.LAZY) {
                try {
                    // Not to be reached now says nothing about it.
                    val yes = runCatching { api.keepsSideChats() }.getOrNull() ?: return@async null
                    sideAnswers[computer] = yes to android.os.SystemClock.elapsedRealtime()
                    yes
                } finally {
                    sideAsking.remove(computer)
                }
            }.also { sideAsking[computer] = it }
        }
        return asking.await()
    }

    /** Waits for that answer, a moment at the most. */
    suspend fun settleRunsSideChats(computer: String, withinMs: Long = 4_000) {
        val asking = scope.launch { askRunsSideChats(computer) }
        kotlinx.coroutines.withTimeoutOrNull(withinMs) { asking.join() }
    }

    /**
     * A side chat about an agent on a paired computer that is not on screen
     * runs in that computer's own Alma: the session, its folder and the
     * models are there, and its desktop shows the same side chats. This is
     * the app those pages have, listening to [computer] from here on, over
     * the link the agents list keeps to it. It knows the side chats open on
     * it and nothing else: no chat list, notifications, bots or boards.
     */
    fun aside(computer: String): AppModel? {
        if (isAside) return null
        val agents = peerAgents[computer] ?: return null
        val api = api(computer) ?: return null
        val pairing = peerPairings.firstOrNull { it.id == computer } ?: return null
        val there = asides.getOrPut(computer) { AppModel(this) }
        if (there.backend !== api.backend) {
            there.closeAside()
            there.openAside(pairing, api, agents)
        }
        there.wakeAside()
        // The ask may open one kept on the computer on screen instead.
        there.restAside()
        return there
    }

    private fun openAside(p: Pairing, api: AlmaApi, agents: AgentsModel) {
        val b = api.backend
        pairing = p
        pairings = listOf(p)
        backend = b
        this.api = api
        this.agents = agents
        status = ConnectionStatus.Connecting
        loadComposerPicks()
        if (b is RelayBackend) scope.launch {
            // Back, or moved between the relay and the LAN: dial now.
            val id = b.tunnel.observeRoute { r, _ ->
                if (r != null) scope.launch {
                    if (backend !== b) return@launch
                    socket?.redialNow()
                    questionSocket?.redialNow()
                    approvalSocket?.redialNow()
                }
            }
            if (backend === b) asideRoute = id else b.tunnel.removeRouteObserver(id)
        }
    }

    private fun wakeAside() {
        asideRest?.cancel()
        asideRest = null
        val b = backend ?: return
        if (socket != null) return
        listen(b)
        if (threadModels.values.any { it.side?.canRun == true }) listenForAsks()
        scope.launch { readAside() }
    }

    /** Its models and settings, until they are here. */
    private suspend fun readAside() {
        val reading = asideReading?.takeIf { it.isActive } ?: scope.launch {
            var pause = 1_000L
            while (true) {
                val api = api ?: return@launch
                if (socket == null) return@launch
                val s = scope.async { runCatching { api.settings() }.getOrNull() }
                val m = scope.async { runCatching { api.models() }.getOrNull() }
                val settings = s.await()
                val list = m.await()
                if (settings != null && list != null && this@AppModel.api === api) {
                    adoptSettings(settings)
                    if (list.isNotEmpty()) models = list
                    if (selectedModel == null || list.none { it.id == selectedModel }) selectedModel = settings.defaultModel ?: list.firstOrNull()?.id
                    status = ConnectionStatus.Online
                    return@launch
                }
                delay(pause)
                pause = (pause * 2).coerceAtMost(10_000)
            }
        }.also { asideReading = it }
        reading.join()
    }

    /** A question asked as the page opens waits for the computer's models: a
     *  side chat made without one would not have the one picked there. */
    suspend fun asideReady() {
        if (!isAside || models.isNotEmpty()) return
        val reading = scope.launch { readAside() }
        kotlinx.coroutines.withTimeoutOrNull(8_000) { reading.join() }
    }

    /** The last side chat on it was closed: it stops listening, unless one
     *  opens again soon. */
    private fun restAside() {
        if (!isAside || socket == null || threadModels.isNotEmpty() || asideRest != null) return
        asideRest = scope.launch {
            delay(ASIDE_RESTS_MS)
            asideRest = null
            if (threadModels.isEmpty()) stopListening()
        }
    }

    /** The computer is on screen now, or no longer paired. */
    private fun closeAside() {
        val b = backend ?: return
        asideRest?.cancel()
        asideRest = null
        asideReading?.cancel()
        asideReading = null
        val quiet = stopListening()
        asideRoute?.let { id ->
            if (b is RelayBackend) CoroutineScope(Dispatchers.IO).launch { quiet.join(); runCatching { b.tunnel.removeRouteObserver(id) } }
        }
        asideRoute = null
        leaveChats()
        // What it has open reaches nothing from here on.
        pairing = null
        pairings = emptyList()
        agents = null
        api = null
        backend = null
        models = emptyList()
        threads = emptyList()
        status = ConnectionStatus.Unpaired
    }

    /** The conversations stay with their computer: what was still on its way
     *  there is held in its outbox and goes out when it is back on screen
     *  (ThreadModel.detach), never to the computer switched to. */
    private fun leaveChats() {
        for (m in threadModels.values.distinct()) m.detach()
        threadModels.clear()
        lastSideChats.clear()
        modelHolds.clear()
        warm.clear()
    }

    // Every computer's agents

    /** The agents of the computer a page belongs to: null for the one on
     *  screen, else a pairing's id. */
    fun agents(on: String?): AgentsModel? = if (on == null) agents else peerAgents[on]

    /** The backend of the computer a page belongs to. */
    fun backend(on: String?): Backend? = if (on == null) backend else peerAgents[on]?.backend

    /** Whether the computer a page belongs to has a screen Remote Desktop can show: a server said it has none. */
    fun hasScreen(on: String? = null): Boolean =
        !((if (on == null) pairing else pairings.firstOrNull { it.id == on })?.noDisplay ?: false)

    /** The API client of the computer a page belongs to (null for the active computer). */
    fun api(on: String?): AlmaApi? {
        if (on == null) return api
        val b = peerAgents[on]?.backend ?: return null
        val existing = peerApis[on]
        if (existing != null && existing.backend === b) return existing
        return AlmaApi(b, on).also { peerApis[on] = it }
    }

    /** The API client of the computer whose boards are shown ([BoardStore.computer]). */
    val boardsApi: AlmaApi? get() = api(boards.computer)

    /** Whether any connected computer has an agent waiting on user input,
     *  without allocating an [AgentFleet] or merging snapshots. */
    val anyAgentBlocked: Boolean
        get() {
            if (agents?.snapshot?.anyBlocked == true) return true
            return peerAgents.values.any { it.available != false && it.snapshot.anyBlocked }
        }

    /** The computers the agents page lists, the one on screen first: every
     *  paired one, or only [only]. Null while nothing is connected. */
    fun agentFleet(only: String? = null, held: Map<String, me.yetone.alma.agents.HerdrSnapshot>? = null): me.yetone.alma.agents.AgentFleet? {
        val agents = agents ?: return null
        val all = only.isNullOrEmpty()
        val members = mutableListOf<me.yetone.alma.agents.AgentFleet.Member>()
        val here = pairing?.id ?: ""
        if (all || only == here) members += me.yetone.alma.agents.AgentFleet.Member(here, pairing?.title ?: agents.backend.displayName, agents, null)
        for (p in peerPairings) {
            if (!all && only != p.id) continue
            // A computer whose Alma has no herdr isn't listed.
            val m = peerAgents[p.id] ?: continue
            if (m.available == false) continue
            members += me.yetone.alma.agents.AgentFleet.Member(p.id, p.title, m, p.id)
        }
        // A filter naming a computer gone since lists them all.
        if (members.isEmpty()) return if (all) null else agentFleet(null, held)
        return me.yetone.alma.agents.AgentFleet(members, held)
    }

    /** Bumped on each change of [agentsComputer], so a read of it is observed. */
    private var agentsComputerTick by mutableStateOf(0)

    /** The one paired computer whose agents the list shows, or empty for
     *  all: one setting for the list's own menu and the bar's computer
     *  picker, so picking a computer up top narrows the list too (Discord:
     *  xsw). */
    var agentsComputer: String
        get() { agentsComputerTick; return me.yetone.alma.support.Defaults.string("agents.computer") ?: "" }
        set(value) { me.yetone.alma.support.Defaults.set("agents.computer", value); agentsComputerTick++ }

    /** [agentsComputer] while it names a computer that can be listed, else empty. */
    val agentsComputerShown: String
        get() = agentsComputer.takeIf { id -> agentComputers.any { it.first == id } } ?: ""

    /** Every computer whose agents the list can show, the one on screen
     *  first: for the list's computer filter. */
    val agentComputers: List<Pair<String, String>>
        get() {
            val agents = agents ?: return emptyList()
            val out = mutableListOf((pairing?.id ?: "") to (pairing?.title ?: agents.backend.displayName))
            for (p in peerPairings) if (peerAgents[p.id]?.let { it.available != false } == true) out += p.id to p.title
            return out
        }

    /** The other paired computers, in the order they were paired. */
    val peerPairings: List<Pairing>
        get() = devPeers.ifEmpty { pairings.filter { it.id != pairing?.id } }

    /** One agents link per other paired computer: started for each new one,
     *  stopped for one forgotten or now on screen (it has the main link then). */
    fun syncPeerAgents() {
        if (devPeers.isNotEmpty()) return
        val want = peerPairings.map { it.id }.toSet()
        val next = peerAgents.toMutableMap()
        for ((id, model) in peerAgents) {
            if (id in want) continue
            model.stop()
            asides[id]?.closeAside()
            sideAnswers.remove(id)
            next.remove(id)
            peerApis.remove(id)
            val b = peerBackends.remove(id)
            CoroutineScope(Dispatchers.IO).launch { runCatching { b?.shutdown() } }
        }
        for (p in peerPairings) {
            if (next[p.id] != null) continue
            val b: Backend = if (p.link.e2e) RelayBackend(p.link.target, p.link.code) else DirectBackend(p.link.target)
            val model = AgentsModel(b, scope, me.yetone.alma.agents.AgentCache.forPairing(p.id), p.id)
            peerBackends[p.id] = b
            next[p.id] = model
            if (b is RelayBackend) {
                // Back, or moved between the relay and the LAN: dial now.
                scope.launch { b.tunnel.observeRoute { r, _ -> if (r != null) scope.launch { model.redialNow() } } }
            }
            model.start()
            registerPushOn(b, p.link)
        }
        peerAgents = next
    }

    /** The pairing a push came from when it isn't the computer on screen. */
    fun peerPairing(pushKey: String?): Pairing? {
        if (pushKey == null || pairing?.pushKey == pushKey) return null
        return pairings.firstOrNull { it.pushKey == pushKey }
    }

    /** Foreground: each other computer's link is proved, or redialled. */
    private fun resumePeers() {
        for (a in asides.values) if (a.socket != null) a.resume()
        for ((id, model) in peerAgents) {
            val b = peerBackends[id]
            if (b is RelayBackend) {
                model.recheckIfUnavailable()
                scope.launch { b.tunnel.checkAlive() }
            } else {
                model.kick()
            }
        }
    }

    /** Design mockups: a stand-in computer beside the one on screen. */
    internal fun devUsePeer(p: Pairing, model: AgentsModel, online: Boolean = true) {
        devPeers = devPeers + p
        presence[p.id] = if (online) me.yetone.alma.pairing.PairingPresence.Online else me.yetone.alma.pairing.PairingPresence.Offline
        peerAgents = peerAgents + (p.id to model)
    }

    /** Design mockups: the computer on screen's agents, with no computer;
     *  [asBackend]: its backend answers the pages too (a chat's transcript). */
    internal fun devUseAgents(model: AgentsModel, asBackend: Boolean = false) {
        agents = model
        if (asBackend) backend = model.backend
    }

    fun disconnect() {
        val b = backend
        val quiet = stopListening()
        CoroutineScope(Dispatchers.IO).launch {
            quiet.join()
            runCatching { b?.shutdown() }
        }
        agents?.stop()
        agents = null
        peerApis.clear()
        bootstrapRetry?.cancel()
        bootstrapRetry = null
        bootstrapRetryDelayMs = 2_000L
        leadFetches.stop()
        linkDownAt = null
        backend = null
        me.yetone.alma.chat.LiveTranslator.attach(null)
        route = null
        road = null
        api = null
        leaveChats()
        bots.clear()
    }

    /** Foreground / network change: the tunnel is usually dead by now. */
    fun resume() {
        if (pairing == null) return
        me.yetone.alma.relay.AppPresence.becameActive()
        foregroundTick += 1
        resumeGeneration += 1
        Log.app.info("resume (backend ${if (backend == null) "absent" else "present"})")
        if (backend == null) { connect(); return }
        resumedAt = android.os.SystemClock.elapsedRealtime()
        resumePeers()
        refreshPending()
        if (backend is RelayBackend) {
            // `checkAlive` below proves the tunnel or tears it down, and a
            // teardown ends the agents' socket so it redials on its own.
            agents?.recheckIfUnavailable()
            agents?.redialNow()
        } else {
            agents?.kick()
        }
        val b = backend
        val s = socket
        val q = questionSocket
        val ap = approvalSocket
        scope.launch {
            if (b is RelayBackend) {
                b.tunnel.checkAlive()
                s?.redialNow()
                q?.redialNow()
                ap?.redialNow()
                if (backend === b && s?.isConnected == true && status != ConnectionStatus.Online && !b.tunnel.pairingReplaced) {
                    status = ConnectionStatus.Online
                }
            } else {
                s?.kick(); q?.kick(); ap?.kick()
            }
            if (backend !== b) return@launch
            bootstrap()
            for (m in openThreadModels()) if (m.needsLoad) m.ensureLoaded()
            refreshContextUsage()
        }
    }

    /** The composer's ring asks again for every chat that shows one: its
     *  window may have been changed on the computer while the phone was away
     *  (Settings → Providers → a model's context window), and a chat left
     *  open has nothing else that refetches it (Discord: Blues). */
    private fun refreshContextUsage() {
        for (m in openThreadModels()) {
            if (m.contextUsage == null || m.isGenerating) continue
            val model = m.thread?.model ?: selectedModel
            if (model.isNullOrEmpty()) continue
            scope.launch { m.fetchContextUsage(model) }
        }
    }

    /** Explicit tap on the reconnecting banner: cancels any stalled dial,
     *  clears temporary LAN bans, and wakes every socket loop now. */
    fun retryConnection() {
        if (pairing == null) return
        me.yetone.alma.relay.AppPresence.becameActive()
        resumeGeneration += 1
        if (backend == null) { connect(); return }
        resumedAt = android.os.SystemClock.elapsedRealtime()
        resumePeers()
        refreshPending()
        if (backend is RelayBackend) {
            agents?.recheckIfUnavailable()
            agents?.redialNow()
        } else {
            agents?.kick()
        }
        val b = backend
        val s = socket
        val q = questionSocket
        val ap = approvalSocket
        scope.launch {
            if (b is RelayBackend) {
                b.tunnel.retryNow()
                s?.redialNow()
                q?.redialNow()
                ap?.redialNow()
                if (backend === b && s?.isConnected == true && status != ConnectionStatus.Online && !b.tunnel.pairingReplaced) {
                    status = ConnectionStatus.Online
                }
            } else {
                s?.kick(); q?.kick(); ap?.kick()
            }
            if (backend !== b) return@launch
            bootstrap()
            for (m in openThreadModels()) if (m.needsLoad) m.ensureLoaded()
            refreshContextUsage()
        }
    }

    private fun openThreadModels(): List<ThreadModel> = threadModels.values.distinct()

    private suspend fun bootstrap() {
        if (isAside) return readAside()
        listFetches.run(ListFetch.Bootstrap) { fetchList(it) }
        scope.launch { refreshActiveLeads() }
    }

    private suspend fun fetchList(kind: ListFetch) = when (kind) {
        ListFetch.Bootstrap -> bootstrapNow()
        ListFetch.Refresh -> refreshThreadsNow()
    }

    private suspend fun bootstrapNow() {
        val api = api ?: return
        try {
            val s = scope.async { api.settings() }
            val m = scope.async { api.models() }
            val t = scope.async { api.threads() }
            val w = scope.async { runCatching { api.workspaces() }.getOrNull() }
            val l = scope.async { runCatching { api.threadLabels() }.getOrNull() }
            val settings = s.await()
            val models = m.await()
            val threads = t.await()
            if (this.api !== api) return
            adoptSettings(settings)
            loadPhoneProjectOrder()
            TerminalScheme.noteMacThemes(settings.darkTheme, settings.lightTheme)
            this.models = models
            this.threads = listed(threads)
            this.workspaces = w.await() ?: this.workspaces
            this.threadLabels = l.await() ?: this.threadLabels
            threadsLoaded = true
            api.listing?.let { threadCache?.save(it, this.workspaces) }
            newReplies.load()
            newReplies.applyReadAt(this.threads)
            if (selectedModel == null || models.none { it.id == selectedModel }) {
                updateSelectedModel(settings.defaultModel ?: models.firstOrNull()?.id)
            }
            status = ConnectionStatus.Online
            bootstrapRetryDelayMs = 2_000L
            // Messages a switch left behind for this computer go out now,
            // not when their chat is next opened: loading the model sends
            // them (ThreadModel.restoreOutbox).
            for (id in SendOutbox.heldThreadIds(pairing?.id)) if (threadModels[id] == null) threadModel(id)
            learnMacName(api)
            bots.scheduleRefresh(api, restart = true)
            scope.launch { refreshDesktopUpdate() }
            scope.launch { refreshRelaySignIn() }
            // This Mac is reachable: tell it where to push.
            registerPushDevice()
            AlmaMessagingService.fetchToken { t -> scope.launch { didReceivePushToken(t) } }
            askForNotificationsOnce()
        } catch (e: Throwable) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            if (this.api !== api) return
            Log.app.error("bootstrap failed: ${e.message}")
            // Requests that only waited on the failed dial carry a plain
            // Closed; the tunnel itself remembers why.
            val b = api.backend
            if (e is RelayError.PairingReplaced || (b as? RelayBackend)?.tunnel?.pairingReplaced == true) {
                status = ConnectionStatus.Offline(RelayError.PairingReplaced().message ?: "Pair again")
                activePairingReplaced(b)
                return
            }
            val genBefore = syncConnectedGen
            if (socket?.isConnected == true || syncConnectedGen != genBefore) {
                // The live socket says the Mac is there: one request failing
                // is not a lost link. Reconcile Online and retry the load instead.
                if (status != ConnectionStatus.Online) status = ConnectionStatus.Online
                scheduleBootstrapRetry()
            } else if (status == ConnectionStatus.Online) {
                holdBanner("bootstrap failed", EXPECTED_DROP_HOLD_MS)
            } else {
                status = ConnectionStatus.Offline(me.yetone.alma.support.ErrorText.of(e, "Couldn't connect"))
            }
        }
    }

    // The computer's sign-in to the relay

    /**
     * Asks the computer how its sign-in stands (on every connect and
     * reconnect; `relay_sign_in` says when it changes). One too old to say
     * is asked about at the relay, when the phone is here without it.
     */
    suspend fun refreshRelaySignIn() {
        signInBlocks = false
        val api = api ?: return
        // A phone paired on the LAN alone never goes through the relay.
        if (pairing?.link?.e2e == false) return
        try {
            val s = api.relaySignIn()
            if (this.api === api) relaySignIn = s
        } catch (e: me.yetone.alma.networking.ApiError) {
            if (e.status != 404 || this.api !== api) return
            val p = pairing
            if (p == null || !p.link.e2e || route != TunnelRoute.Direct) {
                // Here through the relay: it has let the computer in.
                relaySignIn = null
                return
            }
            val r = me.yetone.alma.pairing.PairingPresenceProbe.probeWithIdentity(p.link)
            if (this.api === api) relaySignIn = RelaySignIn.settle(relaySignIn, r.presence, r.signInExpired).known
        } catch (e: Throwable) {
            if (e is kotlinx.coroutines.CancellationException) throw e
        }
    }

    /**
     * While the link is down: asks the relay whether it is the computer's
     * sign-in that keeps the phone out, not the network.
     */
    suspend fun checkRelaySignIn() {
        val p = pairing ?: return
        if (!p.link.e2e || status.isOnline) return
        val r = me.yetone.alma.pairing.PairingPresenceProbe.probeWithIdentity(p.link)
        if (pairing?.id != p.id || status.isOnline) return
        takeRelayAnswer(r.presence, r.signInExpired)
    }

    internal fun takeRelayAnswer(presence: me.yetone.alma.pairing.PairingPresence?, signInExpired: Boolean) {
        val s = RelaySignIn.settle(relaySignIn, presence, signInExpired)
        relaySignIn = s.known
        signInBlocks = s.blocks
        val known = s.known
        if (s.blocks && known != null && status is ConnectionStatus.Offline) status = ConnectionStatus.Offline(known.offlineReason)
    }

    // The computer's Alma update

    /** Asks the computer what its updater has (on every connect, reconnect and resume). */
    suspend fun refreshDesktopUpdate() {
        val api = api ?: return
        val u = runCatching { api.desktopUpdate() }.getOrNull() ?: return
        if (this.api !== api) return
        applyDesktopUpdate(u)
    }

    /**
     * Every answer of the computer's updater lands here, so none can leave a
     * finished restart on screen beside the version it brought.
     */
    private fun applyDesktopUpdate(u: DesktopUpdate) {
        desktopUpdate = u
        desktopRestarting?.let { if (it.isOver(u)) desktopRestarting = null }
        if (u.downloading || u.checking) followDesktopDownload()
    }

    /**
     * Has the computer look for an update now. A download it starts is
     * followed like one asked for; the message to show when the check
     * failed, null otherwise.
     */
    suspend fun checkDesktopUpdate(): String? {
        val api = api ?: return null
        val u = desktopUpdate ?: return null
        if (!u.canCheck || u.checking) return null
        desktopUpdate = u.copy(status = "checking")
        val failed = try {
            val (status, message) = api.checkDesktopUpdate()
            if (status == "error") message ?: "Couldn't check for updates." else null
        } catch (e: Exception) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            me.yetone.alma.support.ErrorText.of(e, "Couldn't check for updates.")
        }
        if (this.api !== api) return null
        refreshDesktopUpdate()
        return failed
    }

    /** Starts the computer's download and follows it to the end. */
    fun downloadDesktopUpdate() {
        val api = api ?: return
        val u = desktopUpdate ?: return
        if (u.downloading) return
        desktopUpdate = u.copy(status = "downloading", percent = 0.0)
        scope.launch {
            runCatching { api.downloadDesktopUpdate() }
            refreshDesktopUpdate()
        }
        followDesktopDownload()
    }

    private fun followDesktopDownload() {
        if (desktopUpdatePoll != null) return
        desktopUpdatePoll = scope.launch {
            try {
                while (isActive) {
                    delay(1500)
                    val api = api ?: break
                    val u = runCatching { api.desktopUpdate() }.getOrNull()
                    if (u != null && this@AppModel.api === api) applyDesktopUpdate(u)
                    if (desktopUpdate?.downloading != true && desktopUpdate?.checking != true) break
                }
            } finally {
                desktopUpdatePoll = null
            }
        }
    }

    /**
     * Asks the computer every two seconds until it is back from the restart:
     * nothing else would. Through the relay the phone's own link may outlive
     * the computer's restart, so no connect or resume comes to ask again, and
     * Settings said "Restarting to update…" beside the old version long after
     * the computer was back on the new one.
     */
    private fun followDesktopRestart(restart: DesktopRestart) {
        desktopRestartPoll?.cancel()
        desktopRestartPoll = scope.launch {
            val deadline = android.os.SystemClock.elapsedRealtime() + 180_000
            while (isActive && android.os.SystemClock.elapsedRealtime() < deadline) {
                delay(2000)
                if (desktopRestarting != restart) return@launch
                // Down mid-restart: the request fails, and the next one asks.
                val api = api
                val u = api?.let { a -> runCatching { a.desktopUpdate() }.getOrNull() }
                if (u != null && this@AppModel.api === api && isActive) applyDesktopUpdate(u)
                if (desktopRestarting != restart) return@launch
            }
            // Never stuck on "Restarting": a computer that doesn't come back
            // is the plain connection note's to report.
            if (!isActive || desktopRestarting != restart) return@launch
            desktopRestarting = null
            refreshDesktopUpdate()
        }
    }

    /** What Update All came to on one computer. */
    enum class DeviceUpdateOutcome { Restarting, UpToDate, AskedOnComputer, Unsupported, Unreachable, Failed }

    data class UpdateAllProgress(val done: Int, val total: Int)

    /** Update All under way: how many computers are through of how many. */
    var updatingAll by mutableStateOf<UpdateAllProgress?>(null); private set

    /**
     * Brings every paired computer to its newest Alma at once, instead of one
     * at a time from each one's own Settings (Discord: Been): each looks for
     * its update, downloads it and restarts into it, side by side. The
     * computer on screen is then followed through its restart as from its
     * own row. Port of AppModel.updateAllDevices (iOS).
     */
    suspend fun updateAllDevices(): List<DeviceUpdateOutcome> {
        if (updatingAll != null) return emptyList()
        val outcomes = ArrayList<DeviceUpdateOutcome>()
        val targets = ArrayList<Pair<String, AlmaApi>>()
        for (p in pairings) {
            val main = api
            if (p.id == pairing?.id && main != null) targets += p.id to main
            else peerBackends[p.id]?.let { targets += p.id to AlmaApi(it, p.id) } ?: outcomes.add(DeviceUpdateOutcome.Unreachable)
        }
        updatingAll = UpdateAllProgress(outcomes.size, outcomes.size + targets.size)
        coroutineScope {
            val jobs = targets.map { (id, a) ->
                async {
                    val (o, from) = updateComputer(a)
                    outcomes += o
                    updatingAll = updatingAll?.let { it.copy(done = it.done + 1) }
                    if (o == DeviceUpdateOutcome.Restarting && id == pairing?.id) {
                        val restart = DesktopRestart(from, Instant.now())
                        desktopRestarting = restart
                        followDesktopRestart(restart)
                    }
                }
            }
            jobs.forEach { it.await() }
        }
        updatingAll = null
        if (desktopRestarting == null) refreshDesktopUpdate()
        return outcomes
    }

    /** One computer through Update All, and the version it ran. */
    private suspend fun updateComputer(api: AlmaApi): Pair<DeviceUpdateOutcome, String?> {
        var u = runCatching { api.desktopUpdate() }.getOrNull() ?: return DeviceUpdateOutcome.Unreachable to null
        val from = u.current
        if (!u.supported) return DeviceUpdateOutcome.Unsupported to from
        if (!u.ready && !u.available && !u.downloading) {
            val r = runCatching { api.checkDesktopUpdate() }.getOrNull() ?: return DeviceUpdateOutcome.Unreachable to from
            if (r.first == "error") return DeviceUpdateOutcome.Failed to from
            u = runCatching { api.desktopUpdate() }.getOrNull() ?: return DeviceUpdateOutcome.Unreachable to from
        }
        // A check may start the download on its own; one it doesn't is fired
        // here (its answer comes only when it is done) and followed.
        val deadline = android.os.SystemClock.elapsedRealtime() + 20 * 60_000
        var fetching = false
        while (!u.ready) {
            if (u.status == "error") return DeviceUpdateOutcome.Failed to from
            if (u.available && !fetching) {
                fetching = true
                scope.launch { runCatching { api.downloadDesktopUpdate() } }
            } else if (!u.available && !u.downloading && !u.checking) {
                return DeviceUpdateOutcome.UpToDate to from
            }
            if (android.os.SystemClock.elapsedRealtime() > deadline) return DeviceUpdateOutcome.Failed to from
            delay(2000)
            runCatching { api.desktopUpdate() }.getOrNull()?.let { u = it }
        }
        val s = runCatching { api.installDesktopUpdate() }.getOrNull() ?: return DeviceUpdateOutcome.Unreachable to from
        return when (s) {
            "installing" -> DeviceUpdateOutcome.Restarting to from
            "not-ready", "error" -> DeviceUpdateOutcome.Failed to from
            else -> DeviceUpdateOutcome.AskedOnComputer to from
        }
    }

    sealed class DesktopInstall {
        /** The computer is restarting into the update. */
        data object Restarting : DesktopInstall()
        /** Its Alma asked at the computer instead (an older Alma). */
        data object AskedOnComputer : DesktopInstall()
        data class Failed(val message: String) : DesktopInstall()
    }

    /** Restarts the computer's Alma into the downloaded update. */
    suspend fun installDesktopUpdate(): DesktopInstall {
        val api = api
        val u = desktopUpdate
        if (api == null || u == null || !u.ready) return DesktopInstall.Failed("No update is ready on the computer.")
        return try {
            when (api.installDesktopUpdate()) {
                "installing" -> {
                    val restart = DesktopRestart(u.current, Instant.now())
                    desktopRestarting = restart
                    followDesktopRestart(restart)
                    DesktopInstall.Restarting
                }
                "not-ready" -> {
                    refreshDesktopUpdate()
                    DesktopInstall.Failed("The update isn't downloaded on the computer yet.")
                }
                else -> DesktopInstall.AskedOnComputer
            }
        } catch (e: Throwable) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            DesktopInstall.Failed(me.yetone.alma.support.ErrorText.of(e, "Couldn't restart"))
        }
    }

    private fun scheduleBootstrapRetry() {
        if (bootstrapRetry != null) return
        val b = backend
        val wait = bootstrapRetryDelayMs
        bootstrapRetryDelayMs = minOf(wait * 2, 30_000L)
        Log.app.info("bootstrap retry in ${wait / 1000}s (threads socket still connected)")
        bootstrapRetry = scope.launch {
            delay(wait)
            bootstrapRetry = null
            if (b == null || backend !== b) return@launch
            bootstrap()
        }
    }

    /**
     * The name goes on the pairing this connection was made for, and only
     * while it is still the one in use: read from `pairing` after a
     * bootstrap that outlived a switch, it named the newly chosen computer
     * after the one left (Discord: Been: two computers both "公司电脑").
     */
    private fun learnMacName(api: AlmaApi) {
        if (this.api !== api) return
        val id = api.scope ?: pairing?.id ?: return
        scope.launch {
            val identity = runCatching { api.macIdentity() }.getOrNull() ?: return@launch
            if (this@AppModel.api !== api) return@launch
            learnIdentity(identity, id)
            retireSuperseded(id)
        }
    }

    /** Asks about the paired computers not on screen, unless that was done
     *  in the last [minGapMs]: the device menus and Settings share one answer. */
    suspend fun probePresence(minGapMs: Long = 10_000L) {
        val now = android.os.SystemClock.elapsedRealtime()
        if (presenceAskedAt != 0L && now - presenceAskedAt < minGapMs) return
        presenceAskedAt = now
        // Stand-in computers (ALMA_DEV_HERDR_PEERS) have their state set.
        val others = pairings.filter { it.id != pairing?.id && !it.id.startsWith("dev-") }
        val answers = coroutineScope {
            others.map { p -> async { p.id to me.yetone.alma.pairing.PairingPresenceProbe.probeWithIdentity(p.link) } }
        }.map { it.await() }
        for ((id, r) in answers) {
            val (state, identity) = r
            if (state == null) presence.remove(id) else presence[id] = state
            // A LAN pairing names its computer here: one reached over the
            // relay too folds into a single row.
            if (identity != null) learnIdentity(identity, id)
        }
    }

    /** The line under a computer in a device menu: the one on screen says
     *  how its link is, the others what the relay last said; null while
     *  nothing is known yet. */
    fun presenceLine(p: Pairing): String? {
        if (p.id == pairing?.id) return when (status) {
            ConnectionStatus.Online -> "Online"
            ConnectionStatus.Connecting -> "Connecting…"
            else -> "Offline"
        }
        return when (presence[p.id]) {
            me.yetone.alma.pairing.PairingPresence.Online -> "Online"
            me.yetone.alma.pairing.PairingPresence.Offline -> "Offline"
            null -> null
        }
    }

    /**
     * Keep what /api/health said about a pairing's computer, then fold the
     * pairings that reach the same computer into one row (Discord: Been).
     */
    fun learnIdentity(identity: MacIdentity, id: String) {
        val i = pairings.indexOfFirst { it.id == id }
        if (i < 0) return
        val name = identity.name ?: pairings[i].name
        val deviceId = identity.deviceId ?: pairings[i].deviceId
        val noDisplay = identity.noDisplay
        if (pairings[i].name != name || pairings[i].deviceId != deviceId || pairings[i].noDisplay != noDisplay) {
            PairingStore.setIdentity(name, deviceId, noDisplay, id)
            pairings = pairings.toMutableList().also { it[i] = it[i].copy(name = name, deviceId = deviceId, noDisplay = noDisplay) }
            if (pairing?.id == id) pairing = pairing?.copy(name = name, deviceId = deviceId, noDisplay = noDisplay)
        }
        for ((old, into) in PairingStore.duplicates(pairings, pairing?.id)) {
            val p = pairings.firstOrNull { it.id == old } ?: continue
            Log.app.info("pairing $old reaches the computer of $into; folded")
            retire(p, into = into)
        }
    }

    /**
     * [id] answered with its name: an older pairing of the same computer
     * (same relay, same name, a code the Mac has since replaced) is the one
     * this re-pair replaces. It goes, and what was kept for it moves here,
     * so the dead code can never be put back on screen (a tap on its row,
     * a notification it posted, the fallback after a Forget).
     */
    private fun retireSuperseded(id: String) {
        val current = pairings.firstOrNull { it.id == id } ?: return
        for (old in PairingStore.superseded(current, pairings)) {
            scope.launch {
                val replaced = runCatching { RelayTunnel(old.link.target, old.link.code).probeReplaced() }.getOrDefault(false)
                if (!replaced) return@launch
                if (pairings.none { it.id == old.id } || pairing?.id == old.id) return@launch
                Log.app.info("pairing ${old.id} was replaced by $id (same computer, new code); dropping it")
                retire(old, into = id)
            }
        }
    }

    /** The computer on screen proved its code replaced: hand over to its re-pair if there is one. */
    private fun activePairingReplaced(b: Backend) {
        val old = pairing ?: return
        if (backend !== b) return
        val successor = pairings.firstOrNull { it.supersedes(old) } ?: return
        Log.app.info("pairing ${old.id} was replaced by ${successor.id} (same computer, new code); switching")
        switchTo(successor.id, force = true)
        retire(old, into = successor.id)
        loadComposerPicks()
    }

    private fun retire(old: Pairing, into: String) {
        PairingScoped.adopt(old.id, into)
        PairingStore.remove(old.id)
        DeviceIdentity.forget(old.link)
        me.yetone.alma.agents.AgentCache.forPairing(old.id)?.clear()
        me.yetone.alma.chat.ThreadCache.forPairing(old.id)?.clear()
        pairings = PairingStore.loadAll()
    }

    suspend fun refreshThreads() {
        listFetches.run(ListFetch.Refresh) { fetchList(it) }
        scope.launch { refreshActiveLeads() }
    }

    fun resetSmartAutoTrigger() {
        smartAutoTriggered = false
    }

    suspend fun loadSmartCategories(autoClassify: Boolean = false) {
        val api = api ?: return
        try {
            val state = api.smartCategories()
            smartCategories = state
            smartCategoriesLoaded = true
            if (autoClassify && !smartAutoTriggered && !state.running && state.errorCode != "no_tool_model") {
                val activeIds = threads.asSequence().filter { !it.isArchived && !it.isHidden }.map { it.id }.toList()
                if (state.hasUnassigned(activeIds)) {
                    smartAutoTriggered = true
                    classifySmartCategories("incremental")
                }
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
        }
    }

    suspend fun classifySmartCategories(mode: String = "recluster") {
        val api = api ?: return
        smartCategories = smartCategories.copy(running = true, error = "", errorCode = "")
        try {
            smartCategories = api.classifySmartCategories(mode, me.yetone.alma.threads.smartClassifyLanguageTag())
            smartCategoriesLoaded = true
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            smartCategories = smartCategories.copy(
                running = false,
                error = me.yetone.alma.support.ErrorText.of(e, e.message ?: "Smart classification failed."),
                errorCode = "failed",
            )
        }
    }

    suspend fun assignSmartCategory(threadId: String, categoryId: String) {
        val api = api ?: return
        try {
            smartCategories = api.assignSmartCategory(threadId, categoryId)
            smartCategoriesLoaded = true
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
        }
    }

    suspend fun renameSmartCategory(id: String, name: String) {
        val api = api ?: return
        val trimmed = name.trim()
        if (trimmed.isEmpty()) return
        try {
            smartCategories = api.renameSmartCategory(id, trimmed)
            smartCategoriesLoaded = true
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
        }
    }

    suspend fun removeSmartCategory(id: String) {
        val api = api ?: return
        try {
            smartCategories = api.removeSmartCategory(id)
            smartCategoriesLoaded = true
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
        }
    }

    fun isThreadWorking(thread: ChatThread): Boolean =
        thread.isGenerating || thread.id in generatingIds || thread.id in subagentWorkingIds || thread.id in workingLeadIds

    private fun syncSubagentWorkingIds() {
        val next = buildSet {
            addAll(subagentSnapshotIds)
            for ((tid, runs) in liveSubagentRuns) {
                if (runs.isNotEmpty()) add(tid)
            }
        }
        if (subagentWorkingIds != next) subagentWorkingIds = next
    }

    private suspend fun settleLiveSubagents(threadId: String) {
        val api = api ?: return
        val live = runCatching { api.liveSubagents(threadId) }.getOrNull() ?: return
        if (this.api !== api) return
        subagentSnapshotIds = subagentSnapshotIds - threadId
        val ids = live.mapTo(HashSet()) { it.message.id }
        if (ids.isEmpty()) {
            liveSubagentRuns.remove(threadId)
        } else {
            liveSubagentRuns[threadId] = ids
        }
        syncSubagentWorkingIds()
    }

    private fun localHerdrLeadPane(ref: String): String? {
        if (!ref.startsWith("herdr:")) return null
        val rest = ref.removePrefix("herdr:")
        if (rest.isEmpty()) return null
        val slash = rest.indexOf('/')
        if (slash == 16 && rest.substring(0, 16).all { it in '0'..'9' || it in 'a'..'f' || it in 'A'..'F' }) {
            return null
        }
        return rest
    }

    suspend fun refreshActiveLeads() = leadFetches.run { refreshActiveLeadsNow() }

    /** False: to be asked again in a while. */
    private suspend fun refreshActiveLeadsNow(): Boolean {
        val api = api ?: return true
        val (summaries, childThreads) = runCatching { me.yetone.alma.networking.LeadApi(api.backend).all() }.getOrElse { err ->
            if (this.api !== api) return true
            if (!noLeadsHere(err)) {
                leadsKnown = false
                // With the link down, the reconnect asks.
                return !status.isOnline
            }
            emptyList<me.yetone.alma.networking.LeadSummary>() to emptyList()
        }
        if (this.api !== api) return true
        val ids = HashSet<String>()
        val parents = HashMap<String, String>()
        val workingAlma = HashSet<String>()
        val workingHerdr = HashSet<String>()
        // The ones a lead has put away or handed over are on no lead's list.
        val kids = HashSet(childThreads)
        for (l in summaries) {
            kids.addAll(l.childThreadIds)
            val active = l.active || l.working > 0 || l.needsYou > 0
            if (l.ref.startsWith("alma:")) {
                val tid = l.ref.removePrefix("alma:")
                if (tid.isNotEmpty()) {
                    for (child in l.childThreadIds) parents[child] = tid
                    if (active) ids.add(tid)
                    if (l.working > 0) workingAlma.add(tid)
                }
            } else if (l.working > 0) {
                localHerdrLeadPane(l.ref)?.let { workingHerdr.add(it) }
            }
        }
        if (activeLeadIds != ids) activeLeadIds = ids
        if (workingLeadIds != workingAlma) workingLeadIds = workingAlma
        liveLeadParents = parents
        leadsKnown = true
        if (workingHerdrLeadPaneIds != workingHerdr) workingHerdrLeadPaneIds = workingHerdr
        if (leadChildIds != kids) {
            leadChildIds = kids
            newReplies.pruneSuppressed()
        }
        return true
    }

    // Linearizability: monotonic fetch sequences + API-instance identity checks
    // so slower/earlier responses (or responses from a previous computer after
    // switching) can never clobber newer state.
    private var threadsFetchSeq = 0L
    private var settingsFetchSeq = 0L
    private var modelsFetchSeq = 0L
    private var workspacesFetchSeq = 0L

    private suspend fun refreshThreadsNow() {
        val api = api ?: return
        val tSeq = ++threadsFetchSeq
        val sSeq = ++settingsFetchSeq
        val wSeq = ++workspacesFetchSeq
        val w = scope.async { runCatching { api.workspaces() }.getOrNull() }
        val s = scope.async { runCatching { api.settings() }.getOrNull() }
        val l = scope.async { runCatching { api.threadLabels() }.getOrNull() }
        val t = runCatching { api.threads() }.getOrNull()
        if (this.api !== api) return
        if (t != null && threadsFetchSeq == tSeq) {
            threads = listed(t)
            newReplies.load()
            newReplies.applyReadAt(threads)
        }
        w.await()?.let { if (this.api === api && workspacesFetchSeq == wSeq) workspaces = it }
        if (t != null && this.api === api && threadsFetchSeq == tSeq) api.listing?.let { threadCache?.save(it, workspaces) }
        s.await()?.let { if (this.api === api && settingsFetchSeq == sSeq) adoptSettings(it) }
        l.await()?.let { if (this.api === api && threadsFetchSeq == tSeq) threadLabels = it }
        bots.scheduleRefresh(api)
    }

    /** The computer's models as they are now (a provider added or removed since bootstrap). */
    suspend fun refreshModels() {
        val api = api ?: return
        val seq = ++modelsFetchSeq
        val m = runCatching { api.models() }.getOrNull()?.takeIf { it.isNotEmpty() } ?: return
        if (this.api !== api || modelsFetchSeq != seq) return
        models = m
        if (selectedModel == null || m.none { it.id == selectedModel }) {
            updateSelectedModel(settings.defaultModel ?: m.firstOrNull()?.id)
        }
    }

    suspend fun refreshSettings() {
        val api = api ?: return
        val seq = ++settingsFetchSeq
        val s = runCatching { api.settings() }.getOrNull() ?: return
        if (this.api !== api || settingsFetchSeq != seq) return
        adoptSettings(s)
    }

    suspend fun refreshWorkspaces() {
        val api = api ?: return
        runCatching { api.workspaces() }.getOrNull()?.let { workspaces = it }
    }

    /** Screenshots: a stand-in computer that answers the pages, online. */
    internal fun devUseBackend(b: Backend) {
        backend = b
        api = AlmaApi(b)
        status = ConnectionStatus.Online
    }

    /** Screenshots: models to pick from, one picked. */
    internal fun devSeedModels(m: List<ModelInfo>, selected: String, effort: String) {
        models = m
        selectedModel = selected
        reasoningEffort = effort
    }

    /** Tests and screenshots: a loaded chat list with no computer behind it
     *  (iOS devSeedThreads / devSeedUnseen). */
    fun devSeedThreads(
        threads: List<ChatThread>, workspaces: List<Workspace>, unseen: Map<String, java.time.Instant> = emptyMap(),
        approvals: List<PendingApproval> = emptyList(),
    ) {
        this.threads = listed(threads)
        if (approvals.isNotEmpty()) pendingApprovals = approvals
        this.workspaces = workspaces
        threadsLoaded = true
        status = ConnectionStatus.Online
        newReplies.devSeed(unseen)
    }

    // Project order

    private val projectOrderKey: String? get() = pairing?.let { "threads.projectOrder.${it.id}" }

    private fun loadPhoneProjectOrder() {
        phoneProjectOrder = projectOrderKey?.let { Defaults.stringList(it) }
    }

    /** The computer's sidebar order as last read, kept per computer: until
     *  this launch's settings arrive the list keeps the order it had,
     *  rather than sorting by name and then jumping (Discord: Been). */
    private val macProjectOrderKey: String? get() = pairing?.let { "threads.macProjectOrder.${it.id}" }
    private val macProjectThreadSortKey: String? get() = pairing?.let { "threads.macProjectThreadSort.${it.id}" }
    private val macShowLeadChildrenInUnreadKey: String? get() = pairing?.let { "threads.macShowLeadChildrenInUnread.${it.id}" }

    private fun adoptSettings(s: AppSettings) {
        settings = s
        settingsFresh = true
        macProjectOrderKey?.let { Defaults.setStringList(it, s.projectOrder) }
        macProjectThreadSortKey?.let { Defaults.set(it, s.projectThreadSort.wire) }
        macShowLeadChildrenInUnreadKey?.let { Defaults.set(it, s.showLeadChildrenInUnread) }
        if (!s.showLeadChildrenInUnread) newReplies.pruneSuppressed()
    }

    val projectWorkspaces: List<Workspace>
        get() = workspaces.filter { !it.isSession && !it.isTemporary && !it.isWorktree && it.parentWorkspaceId == null }
    val projectOrder: List<String> get() = phoneProjectOrder
        ?: (if (!settingsFresh) macProjectOrderKey?.let { Defaults.stringList(it) } else null)
        ?: settings.projectOrder


    /** How chats inside each project sort: recent activity (default) or manual order.
     *  Kept cached per paired computer so restarts stay consistent before settings arrive. */
    val projectThreadSort: ProjectThreadSort
        get() = if (!settingsFresh) {
            macProjectThreadSortKey?.let { Defaults.string(it) }?.let { ProjectThreadSort.from(it) } ?: settings.projectThreadSort
        } else {
            settings.projectThreadSort
        }

    fun setProjectThreadSort(mode: ProjectThreadSort) {
        settings = settings.copy(projectThreadSort = mode)
        settingsFresh = true
        macProjectThreadSortKey?.let { Defaults.set(it, mode.wire) }
        val api = api ?: return
        scope.launch {
            val updated = runCatching { api.setProjectThreadSort(mode) }.getOrNull()
            if (updated != null && this@AppModel.api === api) adoptSettings(updated) else refreshSettings()
        }
    }

    /** Whether completed Lead child sessions appear in Unread lists and badges (default false). */
    val showLeadChildrenInUnread: Boolean
        get() = if (!settingsFresh) {
            macShowLeadChildrenInUnreadKey?.let { Defaults.bool(it) } ?: settings.showLeadChildrenInUnread
        } else {
            settings.showLeadChildrenInUnread
        }

    fun setShowLeadChildrenInUnread(on: Boolean) {
        settings = settings.copy(showLeadChildrenInUnread = on)
        settingsFresh = true
        macShowLeadChildrenInUnreadKey?.let { Defaults.set(it, on) }
        if (!on) newReplies.pruneSuppressed()
        val api = api ?: return
        scope.launch {
            val updated = runCatching { api.setShowLeadChildrenInUnread(on) }.getOrNull()
            if (updated != null && this@AppModel.api === api) adoptSettings(updated) else refreshSettings()
        }
    }

    /**
     * Settings → Notifications: a Lead child's notifications. The computer
     * applies it to its pushes (server lead_mute.go); this phone to its own.
     */
    val muteLeadChildNotifications: Boolean get() = settings.muteLeadChildNotifications
    val notifyLeadChildNeedsYou: Boolean get() = settings.notifyLeadChildNeedsYou

    fun setMuteLeadChildNotifications(on: Boolean) {
        settings = settings.copy(muteLeadChildNotifications = on)
        saveUISwitch("muteLeadChildNotifications", on)
    }

    /** Whether a Lead's chats start folded under it in the chat list,
     *  the desktop sidebar's switch (ui.foldLeadThreads). */
    val foldLeadThreads: Boolean get() = settings.foldLeadThreads

    fun setFoldLeadThreads(on: Boolean) {
        settings = settings.copy(foldLeadThreads = on)
        saveUISwitch("foldLeadThreads", on)
    }

    fun setNotifyLeadChildNeedsYou(on: Boolean) {
        settings = settings.copy(notifyLeadChildNeedsYou = on)
        saveUISwitch("notifyLeadChildNeedsYou", on)
    }

    /** One feature on or off (settings/Features.kt). Two switched in a row
     *  are two whole lists: an older one's answer is dropped, or it would
     *  switch the second back. */
    fun setFeature(f: me.yetone.alma.settings.Feature, shown: Boolean) {
        val ids = me.yetone.alma.settings.Feature.setting(f, shown, settings.hiddenFeatures)
        settings = settings.copy(hiddenFeatures = ids)
        settingsFresh = true
        val edit = ++featureEdits
        val api = api ?: return
        val before = featureSave
        featureSave = scope.launch {
            before?.join()
            fun current() = edit == featureEdits && this@AppModel.api === api
            if (!current()) return@launch
            val updated = runCatching { api.setHiddenFeatures(ids) }.getOrNull()
            if (!current()) return@launch
            if (updated != null) adoptSettings(updated) else refreshSettings()
        }
    }
    private var featureEdits = 0
    private var featureSave: kotlinx.coroutines.Job? = null

    /** Settings → Tool Model or Live translation → Model
     *  (settings/BackgroundModel.kt); null: none set. Two picked in a row are
     *  saved in that order, and only the last answer is read, or the first
     *  would show the second's old model again. */
    fun setBackgroundModel(kind: me.yetone.alma.settings.BackgroundModel, id: String?) {
        settings = kind.put(settings, id)
        settingsFresh = true
        val edit = ++backgroundModelEdits
        val api = api ?: return
        val before = backgroundModelSave
        backgroundModelSave = scope.launch {
            before?.join()
            if (this@AppModel.api !== api) return@launch
            val updated = runCatching { api.setBackgroundModel(kind, id) }.getOrNull()
            if (edit != backgroundModelEdits || this@AppModel.api !== api) return@launch
            if (updated != null) adoptSettings(updated) else refreshSettings()
            me.yetone.alma.chat.LiveTranslator.refreshModel()
        }
    }
    private var backgroundModelEdits = 0
    private var backgroundModelSave: kotlinx.coroutines.Job? = null

    /** Settings → Tool calls and Fold thinking (settings/FoldSettings.kt). */
    fun setFold(change: me.yetone.alma.chat.FoldChange) {
        settingsFresh = true
        settingsFetchSeq++ // an answer asked for before this change would show the old value
        val computer = pairing?.id
        val saver = foldSaver?.takeIf { it.first == computer }?.second ?: me.yetone.alma.settings.FoldSettingsSaver(
            scope, { settings }, { settings = it },
            save = { c -> (api ?: throw me.yetone.alma.networking.ApiError(0, me.yetone.alma.support.L10n.tr("Not connected"))).setFold(c) },
            current = { pairing?.id == computer },
            adopt = { adoptSettings(it) },
            failed = { e -> foldSettingsError = me.yetone.alma.support.ErrorText.of(e, me.yetone.alma.support.L10n.tr("Not connected")) },
            refresh = { refreshSettings() },
        ).also { foldSaver = computer to it }
        saver.set(change)
    }
    private var foldSaver: Pair<String?, me.yetone.alma.settings.FoldSettingsSaver>? = null
    /** Why the last of those changes wasn't saved, until it was read. */
    var foldSettingsError by mutableStateOf<String?>(null)

    private fun saveUISwitch(key: String, on: Boolean) {
        settingsFresh = true
        val api = api ?: return
        scope.launch {
            val updated = runCatching { api.setUISwitch(key, on) }.getOrNull()
            if (updated != null && this@AppModel.api === api) adoptSettings(updated) else refreshSettings()
        }
    }

    /** Whether a notification for [threadId] stays quiet; [needsYou]: an approval or a question. */
    fun leadMutesNotification(threadId: String, needsYou: Boolean): Boolean =
        leadChildNotifyMuted(muteLeadChildNotifications, notifyLeadChildNeedsYou, isLeadChildThread(threadId), needsYou)

    fun isLeadChildThread(id: String): Boolean =
        id in leadChildIds || threads.any { it.id == id && it.leadParentId != null }

    fun shouldSuppressLeadChildUnread(id: String): Boolean =
        !showLeadChildrenInUnread && isLeadChildThread(id)

    /** As above for a chat in hand: no search of [threads], so a pass over
     *  every chat stays linear (postmortem/379). */
    fun shouldSuppressLeadChildUnread(t: ChatThread): Boolean =
        !showLeadChildrenInUnread && (t.id in leadChildIds || t.leadParentId != null)

    fun waitingKind(threadId: String): ThreadWaitingKind? = when {
        pendingApprovals.any { it.threadId == threadId } -> ThreadWaitingKind.Approval
        pendingQuestions.any { it.threadId == threadId } -> ThreadWaitingKind.Question
        else -> null
    }

    /** Threads currently waiting on tool approval or a user question (always
     *  includes Lead child sessions even when completed children are hidden from Unread). */
    val needsYouThreads: List<ChatThread>
        get() {
            if (pendingApprovals.isEmpty() && pendingQuestions.isEmpty()) return emptyList()
            val ids = HashSet<String>()
            for (a in pendingApprovals) a.threadId?.let { if (it.isNotEmpty()) ids.add(it) }
            for (q in pendingQuestions) q.threadId?.let { if (it.isNotEmpty()) ids.add(it) }
            if (ids.isEmpty()) return emptyList()
            return threads.filter { it.id in ids }
        }
    fun updatePhoneProjectOrder(ids: List<String>?) {
        phoneProjectOrder = ids
        val key = projectOrderKey ?: return
        Defaults.setStringList(key, ids)
    }

    fun workspace(thread: ChatThread): Workspace? = me.yetone.alma.threads.ThreadGrouping.project(thread, workspaces)

    // Threads

    fun threadModel(id: String): ThreadModel = threadModels.getOrPut(id) {
        ThreadModel(id, this).also { if (id in compactingIds) it.joinCompaction() }
    }

    /** Chats compacting right now, open here or not; see [CompactionHeal.compactingAfter]. */
    private var compactingIds: Set<String> = emptySet()

    /** `noProject`: a chat in the "No project" group, which the computer's
     *  default project must not claim. */
    fun newDraftThread(workspaceId: String? = null, noProject: Boolean = false, lead: Boolean = false): String {
        val id = "draft-${UUID.randomUUID().toString().uppercase()}"
        threadModels[id] = ThreadModel.draft(id, workspaceId, this, noProject, lead = lead)
        return id
    }

    /** The draft [id]'s model, made (a draft whose row waits for its first
     *  send) when there is none: a page that keeps a draft's id across its
     *  model being let go gets the draft back, not a model loading a
     *  thread the computer never had. */
    fun lazyDraftModel(id: String, title: String, setUp: (ThreadModel) -> Unit): ThreadModel =
        threadModels.getOrPut(id) { ThreadModel.draft(id, null, this, title = title, lazy = true).also(setUp) }

    fun adoptDraft(m: ThreadModel, id: String) { if (m.pairingId == pairing?.id) threadModels[id] = m }

    fun attach(m: ThreadModel) {
        if (m.pairingId != pairing?.id) return
        threadModels[m.threadId] = m
        m.draftId?.let { threadModels[it] = m }
    }

    /** How many chat pages hold each model. */
    private val modelHolds = java.util.IdentityHashMap<ThreadModel, Int>()

    /** A chat page took its model for as long as the page is composed. A
     *  second page on the same thread (a session chip pushed over a page
     *  showing it) must not drop it when it goes: the page under it would
     *  build a fresh, empty model and land at the end instead of where the
     *  reader left it. */
    fun holdThreadModel(m: ThreadModel) {
        // The page takes over the hold the touch had.
        if (m === readied) { takeReadied(); return }
        modelHolds[m] = (modelHolds[m] ?: 0) + 1
        attach(m)
        if (isAside) wakeAside()
        if (warm.remove(m) && m.stale) m.load()
    }

    /** The page holding [m] is gone. The last one out releases it. */
    fun dropThreadModel(m: ThreadModel) {
        val left = (modelHolds[m] ?: 0) - 1
        if (left > 0) { modelHolds[m] = left; return }
        modelHolds.remove(m)
        releaseThreadModel(m)
    }

    fun releaseThreadModel(m: ThreadModel) {
        if (threadModels[m.threadId] !== m) return
        // Still replying or sending: it goes once that is over (releaseSettled).
        if (m.hasPendingWork) { settling.add(m); return }
        settling.remove(m)
        // A loaded chat stays warm; the oldest warm one goes instead. An
        // aside keeps none: it stops listening once nothing is open on it.
        if (!isAside && m.loaded && m.loadError == null && (m.draftId == null || m.thread != null)) {
            for (old in warm.add(m)) forgetThreadModel(old)
            return
        }
        forgetThreadModel(m)
    }

    private fun forgetThreadModel(m: ThreadModel) {
        if (threadModels[m.threadId] !== m) return
        threadModels.remove(m.threadId)
        m.abandon()
        val d = m.draftId
        if (d != null && threadModels[d] === m) threadModels.remove(d)
        restAside()
    }

    /** Models whose pages closed while they were still at work. Each used
     *  to stay for good, its whole conversation with it: a few sessions
     *  left generating took a phone past its memory limit. */
    private val settling: MutableSet<ThreadModel> = java.util.Collections.newSetFromMap(java.util.IdentityHashMap())

    /** Let go of the closed pages' models that have finished their work. */
    private fun releaseSettled() {
        if (settling.isEmpty()) return
        val open = openThreadModels()
        for (m in open) {
            if (m !in settling) continue
            if (modelHolds.containsKey(m)) { settling.remove(m); continue }
            if (!m.hasPendingWork) releaseThreadModel(m)
        }
        // Gone some other way (deleted, unpaired): nothing left to release.
        settling.retainAll(openThreadModels().toSet())
    }

    suspend fun createThread(title: String, workspaceId: String? = null, noProject: Boolean = false, pairingId: String? = pairing?.id): ChatThread {
        val api = apiFor(pairingId) ?: throw RelayError.NotConnected()
        var t = api.createThread(title, selectedModel, reasoningEffort, workspaceId, noProject)
        // A computer from before `noProject` still files the chat under its
        // default project: take it back out. Not fatal: the row exists, and
        // a retry would make a second one.
        if (noProject && workspaceId == null && t.workspaceId != null &&
            runCatching { api.updateThread(t.id, JsonValue.Obj(mapOf("workspaceId" to JsonValue.Null, "skipUpdatedAt" to JsonValue.Bool(true)))) }.isSuccess
        ) t = t.copy(workspaceId = null)
        // The send says Fast; Ultrafast is the chat's own mark.
        if (pairingId == pairing?.id && composerSpeed == ComposerSpeed.Ultrafast && models.any { it.id == selectedModel && it.ultrafast } &&
            runCatching { api.updateThread(t.id, ComposerSpeed.Ultrafast.fields) }.isSuccess
        ) t = t.withSpeed(ComposerSpeed.Ultrafast)
        if (pairingId == pairing?.id) { upsert(t); listEdits++ }
        return t
    }

    /** A row a side chat made with its first question. */
    fun takeCreated(t: ChatThread) { upsert(t); listEdits++ }

    /** The side chat last looked at, by what it is beside: its thread, and
     *  its record for one whose thread is not here yet. */
    internal val lastSideChats = HashMap<String, Pair<String, me.yetone.alma.chat.SideChat>>()

    /** Where a session runs now: the computer (null: the one on screen), the
     *  pane, and that computer's connection. */
    class SidePane(val computer: String?, val pane: me.yetone.alma.agents.HerdrPane, val backend: Backend)

    /** Where an agent session a side chat is about runs now, on whichever
     *  computer has it: the pane it was started in, else any other one with
     *  that session. Null once no pane has it open. */
    internal fun sidePane(a: me.yetone.alma.chat.SideAgent): SidePane? {
        val named = a.host.takeIf { it != me.yetone.alma.chat.SideAgent.LOCAL_HOST }
        // A name the desktop gave another computer says nothing here: the
        // session's id does.
        for (computer in listOf(named, null) + peerAgents.keys.sorted()) {
            val on = agents(computer) ?: continue
            val panes = on.snapshot.panes.filter { it.hasChat && it.sessionID == a.session }
            val p = panes.firstOrNull { it.id == a.pane } ?: panes.firstOrNull() ?: continue
            return SidePane(computer, p, on.backend)
        }
        return null
    }

    /** Chats a list just let go of, for as long as Undo is on offer. */
    val undoDelete = me.yetone.alma.threads.UndoDelete(scope) { ids ->
        val from = api
        for (id in ids) deleteThread(id, from)
    }

    /** [from]: the computer the chat is on, when that may have been left since. */
    suspend fun deleteThread(id: String, from: AlmaApi? = api) {
        val api = from ?: return
        if (this.api !== api) { runCatching { api.deleteThread(id) }; return }
        val previous = threads.firstOrNull { it.id == id }
        val previousModel = threadModels[id]
        threadsFetchSeq++
        threads = threads.filter { it.id != id }
        listEdits++
        threadModels.remove(id)
        warm.removeIf { it.threadId == id }
        restAside()
        runCatching { api.deleteThread(id) }
            .onSuccess { deletedTick++ }
            .onFailure { err ->
                if (this.api === api && previous != null && threads.none { it.id == id }) {
                    upsert(previous)
                    if (previousModel != null) threadModels[id] = previousModel
                }
                Log.app.error("deleteThread failed: ${err.message}")
            }
    }

    // Recently Deleted: a deleted chat waits 30 days on the computer.

    /** Null until read. */
    var trash by mutableStateOf<List<me.yetone.alma.threads.TrashedThread>?>(null); private set
    /** The computer's Alma predates Recently Deleted (a 404). */
    var trashUnsupported by mutableStateOf(false); private set
    /** Bumped when a chat is deleted here or on the computer: Recently
     *  Deleted, if open, reads its list again. */
    var deletedTick by mutableStateOf(0); private set

    /** Reads it again; throws so the page can say why it couldn't. */
    suspend fun loadTrash() {
        val api = api ?: throw me.yetone.alma.networking.ApiError(0, "Not connected to the computer.")
        val pairingId = pairing?.id
        val list = try {
            api.trashedThreads()
        } catch (e: me.yetone.alma.networking.ApiError) {
            if (e.status != 404) throw e
            null
        }
        if (pairingId != pairing?.id) return
        trashUnsupported = list == null
        trash = list.orEmpty()
    }

    /** Out of Recently Deleted and back on the list at once: the computer
     *  broadcasts `thread_created` too, and both land on the same row,
     *  so a socket that is redialing still shows it. */
    suspend fun restoreThread(id: String) {
        val api = api ?: throw me.yetone.alma.networking.ApiError(0, "Not connected to the computer.")
        val pairingId = pairing?.id
        val t = api.restoreThread(id)
        if (pairingId != pairing?.id) return
        trash = trash?.filter { it.id != id }
        if (t != null) { upsert(t); listEdits++ } else refreshThreads()
    }

    /** Deleted for good. Gone already (purged elsewhere, or its 30 days
     *  ran out) counts as done. */
    suspend fun purgeThread(id: String) {
        val api = api ?: throw me.yetone.alma.networking.ApiError(0, "Not connected to the computer.")
        val pairingId = pairing?.id
        try {
            api.purgeThread(id)
        } catch (e: me.yetone.alma.networking.ApiError) {
            if (e.status != 404) throw e
        }
        if (pairingId == pairing?.id) trash = trash?.filter { it.id != id }
    }

    /** Tests and screenshots: Recently Deleted with no computer behind it. */
    fun devSeedTrash(list: List<me.yetone.alma.threads.TrashedThread>) {
        trash = list
    }

    suspend fun renameThread(id: String, title: String) {
        val name = title.trim()
        val api = api ?: return
        if (name.isEmpty()) return
        val oldTitle = threads.firstOrNull { it.id == id }?.title
        threadsFetchSeq++
        patchThread(id) { it.copy(title = name) }
        listEdits++
        threadModels[id]?.applyTitle(name)
        runCatching { api.updateThread(id, JsonValue.of("title" to name, "skipUpdatedAt" to true)) }
            .onFailure { err ->
                if (this.api === api && oldTitle != null && threads.firstOrNull { it.id == id }?.title == name) {
                    patchThread(id) { it.copy(title = oldTitle) }
                    threadModels[id]?.applyTitle(oldTitle)
                }
                Log.app.error("renameThread failed: ${err.message}")
            }
    }

    /** Set a chat's GTD status (`inbox`, `todo`, `in_progress`, `done`, `archived`).
     *  Optimistically cascades `done` / `archived` (and restores `leadStatusCascade`)
     *  across Lead descendants while the computer persists and broadcasts the same. */
    suspend fun setThreadStatus(id: String, status: String) {
        val api = api ?: return
        val before = threads.firstOrNull { it.id == id } ?: return
        val prev = before.gtdStatus
        if (prev == status) return
        if (status == "archived" && archiveBlocked(before)) return
        val snapshots = buildList {
            add(id to before.raw)
            leadDescendantIds(id).forEach { cid ->
                threads.firstOrNull { it.id == cid }?.let { add(cid to it.raw) }
            }
        }
        val wireMeta = LinkedHashMap<String, Any?>()
        wireMeta["gtdStatus"] = status
        if (status == "archived") {
            wireMeta["archivedFrom"] = prev
        } else if (prev == "archived") {
            wireMeta["archivedFrom"] = null
        }
        applyLocalMetadataPatch(id, wireMeta, clearCascade = true)
        applyLocalLeadStatusCascade(id, prev, status)
        listEdits++
        threadsFetchSeq++
        runCatching { api.updateThread(id, JsonValue.of("metadata" to wireMeta, "skipUpdatedAt" to true)) }
            .onFailure { err ->
                if (this.api === api) {
                    snapshots.forEach { (tid, raw) -> patchThread(tid) { it.apply(raw) } }
                }
                Log.app.error("setThreadStatus failed: ${err.message}")
            }
    }

    /** Archive a chat (same `gtdStatus = "archived"` + `archivedFrom` as desktop). */
    suspend fun archiveThread(id: String) = setThreadStatus(id, "archived")

    fun canArchive(t: ChatThread): Boolean = archivable(t, archiveBlocked(t))

    fun archiveBlocked(t: ChatThread): Boolean =
        isThreadWorking(t) || t.id in archiveHolds

    /** Archives picked chats Leads-first so cascade and Unarchive preserve original statuses. */
    suspend fun archiveThreads(ids: Set<String>) {
        val can = threads.filter { it.id in ids && canArchive(it) }.mapTo(HashSet()) { it.id }
        for (id in leadsFirst(threads, can)) {
            val t = threads.firstOrNull { it.id == id } ?: continue
            if (canArchive(t)) archiveThread(id)
        }
    }

    /** Back out of Archived, under the GTD status it had before
     *  (`metadata.archivedFrom`, Inbox when unknown), as the desktop's
     *  Unarchive does. Applied here at once; the computer's
     *  `thread_updated` broadcast confirms it. */
    suspend fun unarchiveThread(id: String) {
        val before = threads.firstOrNull { it.id == id }?.takeIf { it.isArchived } ?: return
        val from = before.raw["metadata"]?.get("archivedFrom")?.string.orEmpty()
        val to = if (from.isEmpty() || from == "archived") "inbox" else from
        setThreadStatus(id, to)
    }

    private fun leadDescendantIds(parentId: String): List<String> {
        val kidsByParent = HashMap<String, MutableList<String>>()
        for (t in threads) {
            val pid = t.leadParentId ?: continue
            if (pid.isNotEmpty() && pid != t.id) {
                kidsByParent.getOrPut(pid) { mutableListOf() }.add(t.id)
            }
        }
        val seen = hashSetOf(parentId)
        val out = mutableListOf<String>()
        val queue = ArrayDeque<Pair<String, Int>>()
        queue.add(parentId to 0)
        while (queue.isNotEmpty()) {
            val (cur, depth) = queue.removeFirst()
            if (depth >= 8) continue
            kidsByParent[cur]?.forEach { cid ->
                if (seen.add(cid)) {
                    out.add(cid)
                    queue.add(cid to depth + 1)
                }
            }
        }
        return out
    }

    private fun applyLocalMetadataPatch(id: String, patch: Map<String, Any?>, clearCascade: Boolean = false) {
        val cur = threads.firstOrNull { it.id == id } ?: return
        val meta = LinkedHashMap<String, JsonValue>(cur.raw["metadata"]?.obj ?: emptyMap())
        if (clearCascade && "leadStatusCascade" !in patch) {
            meta.remove("leadStatusCascade")
        }
        for ((k, v) in patch) {
            if (v == null) meta.remove(k) else meta[k] = JsonValue.wrap(v)
        }
        val next = JsonValue.Obj((cur.raw.obj ?: emptyMap()) + ("metadata" to JsonValue.Obj(meta)))
        patchThread(id) { it.apply(next) }
    }

    private fun applyLocalLeadStatusCascade(parentId: String, prevStatus: String, newStatus: String) {
        val kids = leadDescendantIds(parentId)
        if (kids.isEmpty()) return
        if (newStatus == "done" || newStatus == "archived") {
            for (cid in kids) {
                val child = threads.firstOrNull { it.id == cid } ?: continue
                val cs = child.gtdStatus
                if (newStatus == "done") {
                    if (cs == "done" || cs == "archived") continue
                } else {
                    if (cs == "archived" || child.isGenerating || cid in subagentWorkingIds) continue
                }
                val patch = LinkedHashMap<String, Any?>()
                patch["gtdStatus"] = newStatus
                patch["leadStatusCascade"] = mapOf("by" to parentId, "to" to newStatus, "from" to cs)
                if (newStatus == "archived") patch["archivedFrom"] = cs
                applyLocalMetadataPatch(cid, patch)
            }
            return
        }
        val restoringDone = prevStatus == "done" && newStatus != "done" && newStatus != "archived"
        val restoringArchived = prevStatus == "archived" && newStatus != "archived"
        if (!restoringDone && !restoringArchived) return
        for (cid in kids) {
            val child = threads.firstOrNull { it.id == cid } ?: continue
            if (child.gtdStatus != prevStatus) continue
            val cas = child.raw["metadata"]?.get("leadStatusCascade")?.obj ?: continue
            if (cas["by"]?.string != parentId || cas["to"]?.string != prevStatus) continue
            val rawFrom = cas["from"]?.string.orEmpty()
            val restoreTo = if (rawFrom.isEmpty() || rawFrom == prevStatus) "inbox" else rawFrom
            val patch = LinkedHashMap<String, Any?>()
            patch["gtdStatus"] = restoreTo
            patch["leadStatusCascade"] = null
            if (prevStatus == "archived") patch["archivedFrom"] = null
            applyLocalMetadataPatch(cid, patch)
        }
    }

    suspend fun setThreadModel(id: String, model: String) {
        val api = api ?: return
        patchThread(id) { it.copy(model = model) }
        threadModels[id]?.applyModel(model)
        // A side chat not made yet: its row takes it along.
        if (id.startsWith("draft-")) return
        runCatching { api.updateThread(id, JsonValue.of("model" to model, "skipUpdatedAt" to true)) }
            .onFailure { Log.app.error("setThreadModel failed: ${it.message}") }
    }

    suspend fun setThreadEffort(id: String, effort: String) {
        val api = api ?: return
        patchThread(id) { it.copy(reasoningEffort = effort) }
        threadModels[id]?.applyEffort(effort)
        if (id.startsWith("draft-")) return
        runCatching { api.updateThread(id, JsonValue.of("reasoningEffort" to effort, "skipUpdatedAt" to true)) }
            .onFailure { Log.app.error("setThreadEffort failed: ${it.message}") }
    }

    /** An empty chat's project (the chat menu's Project); null: No project.
     *  A draft whose row isn't made yet keeps it for the row. */
    suspend fun setThreadProject(id: String, workspaceId: String?) {
        patchThread(id) { it.copy(workspaceId = workspaceId) }
        listEdits++
        threadModels[id]?.applyProject(workspaceId)
        if (id.startsWith("draft-")) return
        val api = api ?: return
        runCatching { api.updateThread(id, JsonValue.of("workspaceId" to workspaceId, "skipUpdatedAt" to true)) }
            .onFailure { Log.app.error("setThreadProject failed: ${it.message}") }
    }

    /** Set (or, with null [text], cancel) the chat's scheduled send. Shown
     *  at once, put back if the computer says no. */
    suspend fun setScheduledSend(id: String, text: String?, at: java.time.Instant = java.time.Instant.now()): Boolean {
        val api = api ?: return false
        val m = threadModels[id]
        val before = m?.thread?.scheduledSend
        m?.applyScheduledSend(text?.let { me.yetone.alma.chat.ScheduledSend(it, at) })
        return runCatching {
            if (text == null) api.cancelScheduledSend(id) else api.setScheduledSend(id, text, at.toEpochMilli())
        }.onFailure {
            Log.app.error("setScheduledSend failed: ${it.message}")
            m?.applyScheduledSend(before)
            m?.report(it.message ?: "Couldn't schedule the send")
        }.isSuccess
    }

    /** Switch an existing chat's Fast mode, kept on the chat like its
     *  thinking level so the computer shows the same (Discord: Blues). */
    suspend fun setThreadSpeed(id: String, speed: ComposerSpeed) {
        val api = api ?: return
        patchThread(id) { it.withSpeed(speed) }
        threadModels[id]?.applySpeed(speed)
        if (id.startsWith("draft-")) return
        runCatching { api.updateThread(id, speed.fields) }
            .onFailure { Log.app.error("setThreadSpeed failed: ${it.message}") }
    }

    /** Favorite changes still on their way to the Mac, by thread id. The
     *  list shows an outlined star while one is pending. */
    var pendingFavorites by mutableStateOf<Map<String, Boolean>>(emptyMap()); private set

    /** Whether a thread is favorited, counting a change still on its way to the Mac. */
    fun isFavorited(t: ChatThread): Boolean = pendingFavorites[t.id] ?: t.isFavorited

    suspend fun toggleFavorite(t: ChatThread) {
        val api = api ?: return
        val target = !isFavorited(t)
        pendingFavorites = pendingFavorites + (t.id to target)
        runCatching { api.updateThread(t.id, JsonValue.of("isFavorited" to target)) }
            .onSuccess { patchThread(t.id) { it.copy(isFavorited = target) } }
            .onFailure { Log.app.error("toggleFavorite failed: ${it.message}") }
        // A later tap owns the pending state now.
        if (pendingFavorites[t.id] == target) pendingFavorites = pendingFavorites - t.id
    }

    /** Make a folder on the computer a project, named after the folder. */
    suspend fun createProject(path: String): Workspace {
        val api = api ?: throw RelayError.NotConnected()
        val name = path.split('/', '\\').lastOrNull { it.isNotEmpty() } ?: path
        val ws = api.createProject(path, name.ifEmpty { path })
        val i = workspaces.indexOfFirst { it.id == ws.id }
        workspaces = if (i >= 0) workspaces.toMutableList().also { it[i] = ws } else workspaces + ws
        refreshWorkspaces()
        return ws
    }

    /** Sets the more folders project [id] spans besides its own; the list
     *  the computer kept comes back (repeats and the main folder dropped). */
    suspend fun setProjectFolders(id: String, paths: List<String>): List<String> {
        val api = api ?: throw RelayError.NotConnected()
        val ws = api.setProjectFolders(id, paths)
        val i = workspaces.indexOfFirst { it.id == ws.id }
        if (i >= 0) workspaces = workspaces.toMutableList().also { it[i] = it[i].copy(additionalPaths = ws.additionalPaths) }
        return ws.folders
    }

    /**
     * The paired computer's "reply finished" push: that turn is over, though
     * the socket, frozen with the app in the background, may not have said
     * so yet. Without this the Live Update kept saying Replying until the
     * socket woke (Discord: fan).
     */
    fun noteReplyFinishedRemotely(threadId: String) {
        if (threadId !in generatingIds) return
        Log.app.info("reply finished by push: $threadId")
        generatingIds = generatingIds - threadId
        patchThread(threadId) { it.copy(isGenerating = false) }
    }

    /**
     * Asks the server which of [stale] — turns this phone has believed
     * under way since the last check — are still generating, and ends the
     * rest. A server with no relay (a cloud alma-server reached directly)
     * sends no "reply finished" push, so a turn that ended while the
     * backgrounded socket was quiet kept the Live Update on "Replying"
     * (Discord: fan).
     */
    suspend fun recheckGenerating(stale: Set<String>) {
        val a = api ?: return
        if (stale.isEmpty()) return
        val listed = runCatching { a.threads() }.getOrNull() ?: return
        val byId = listed.associateBy { it.id }
        for (id in stale) {
            val t = byId[id] ?: continue
            if (!t.isGenerating && id in generatingIds) {
                Log.app.info("reply finished by recheck: $id")
                generatingIds = generatingIds - id
                patchThread(id) { it.copy(isGenerating = false) }
            }
        }
    }

    private inline fun patchThread(id: String, f: (ChatThread) -> ChatThread) {
        val i = threads.indexOfFirst { it.id == id }
        if (i >= 0) threads = threads.toMutableList().also { it[i] = f(it[i]) }
    }

    private fun upsert(t: ChatThread) {
        threads = withThread(threads, t)
        if (t.leadParentId != null) newReplies.pruneSuppressed()
    }

    internal fun handleForTesting(e: ThreadEvent) = handle(e)

    /** Advance a thread's updatedAt monotonically on live conversation activity
     *  so recent-activity project lists move it to the top immediately (Discord: 不想睡觉). */
    private fun bumpThreadActivity(id: String, given: Instant, coalesce: Boolean = false) {
        val i = threads.indexOfFirst { it.id == id }
        if (i < 0) return
        val at = heldActivity[id]?.takeIf { it.isAfter(given) } ?: given
        if (!at.isAfter(threads[i].updatedAt)) return
        // Where the new time puts it: one move, not a sort of every chat.
        val to = (0 until i).firstOrNull { threads[it].updatedAt.isBefore(at) } ?: i
        // A message added or updated while the chat already sits where the
        // new time puts it is held back a while: every new `threads` list
        // recomposes everything that reads it (the whole chat list, under
        // the open chat too), and an agent at work updates its messages
        // several times a second.
        if (coalesce && to == i && java.time.Duration.between(threads[i].updatedAt, at).toMillis() < ACTIVITY_COALESCE_MS) {
            heldActivity[id] = at
            return
        }
        heldActivity.remove(id)
        val list = threads.toMutableList()
        val t = list.removeAt(i).copy(updatedAt = at)
        list.add(to, t)
        threads = list
    }

    /** Activity newer than a row's `updatedAt`, held back by [bumpThreadActivity]. */
    private val heldActivity = HashMap<String, Instant>()

    /** A chat's latest activity, held-back writes included. */
    private fun latestActivity(t: ChatThread): Instant = heldActivity[t.id]?.takeIf { it.isAfter(t.updatedAt) } ?: t.updatedAt

    /** A tapped notification: show this conversation next. */
    fun open(threadId: String, mac: String? = null, push: Boolean = false, write: Boolean = false) {
        if (root != null) {
            pairing?.let { if (mac == null || mac == it.pushKey) root.switchTo(it.id) }
            root.open(threadId, push = push, write = write)
            return
        }
        var threadId = threadId
        val other = if (mac != null && pairing?.pushKey != mac) pairings.firstOrNull { it.pushKey == mac } else null
        if (other != null) {
            val prefix = me.yetone.alma.agents.AgentRoute.PANE_PREFIX
            if (threadId.startsWith(prefix) && peerAgents[other.id] != null) {
                // Another computer's agent opens beside this one's, with no
                // switch: the agents list holds every computer's.
                threadId = prefix + me.yetone.alma.agents.HerdrScope.scoped(threadId.removePrefix(prefix), other.id)
            } else {
                switchTo(other.id)
            }
        }
        requestedPush = push
        requestedThreadId = threadId
        landOnAnswerThreadId = threadId
        writeIn = if (write) WriteIn(threadId) else null
        refreshPending()
    }

    /** A finger rests on the row that opens [route] (`design/BeforeTap.kt`):
     *  what this phone keeps of the chat is read and parsed off the main
     *  thread, and the tap finds it ready. Nothing is asked of the computer. */
    fun ready(route: String) {
        val panes = me.yetone.alma.agents.AgentRoute.PANE_PREFIX
        if (route.startsWith(panes)) {
            val (computer, pane) = me.yetone.alma.agents.HerdrScope.split(route.removePrefix(panes))
            agents(computer)?.chatModel(pane)
        } else if (!me.yetone.alma.agents.AgentRoute.isAgentPage(route)) {
            threadCache?.ready(route)
            readyThread(route)
        }
    }

    /** The chat's model is made now, not in the frame of the tap, so the
     *  computer has been asked for what is new while the finger is still
     *  down (postmortem/487). A real model in its slot, not a page of
     *  messages put aside: what happens in the chat meanwhile reaches it as
     *  it would an open one. The page takes over the hold; a chat not
     *  opened after all is let go of. */
    private fun readyThread(id: String) {
        if (id in threadModels || id.startsWith("draft-") || me.yetone.alma.personal.PersonalRoute.isPersonalPage(id)) return
        dropReadied()
        val m = threadModel(id)
        holdThreadModel(m)
        readied = m
        readiedEnds = scope.launch { delay(READIED_STAYS_MS); dropReadied() }
    }

    private var readied: ThreadModel? = null
    private var readiedEnds: kotlinx.coroutines.Job? = null

    /** Nobody opened it. It goes at once, a reply under way in it or not:
     *  the list has its own marks. One that found a message still to be
     *  sent goes as a closed page's does, once that is over. */
    private fun dropReadied() {
        val m = takeReadied() ?: return
        if (m.hasUnsent) { dropThreadModel(m); return }
        modelHolds.remove(m)
        forgetThreadModel(m)
    }

    private fun takeReadied(): ThreadModel? {
        readiedEnds?.cancel()
        readiedEnds = null
        return readied.also { readied = null }
    }

    /** A tapped herdr alert: its chat opens, unless herdr has closed it
     *  since, as when Alma's turn ran `alma herdr close` on the chat it had
     *  finished, along with the workspace it opened. The page then said only
     *  "Pane closed" (Discord: Lifesign); a note says so where the reader is
     *  instead. [delivered]: when the alert went up, ms; null from one
     *  posted by an older build. */
    fun openAgentAlert(paneID: String, threadId: String, mac: String?, delivered: Long?, mesh: String? = null) {
        // A terminal of an hc mesh is listed once, under the computer it
        // runs on; the alert may have come from another computer of the
        // mesh, by ids of its own the list doesn't hold, or from one this
        // phone isn't paired with: it opens the listed one (X: @Orz_C).
        val fleet = if (mesh.isNullOrEmpty()) null else agentFleet()?.snapshot
        if (fleet != null && fleet.pane(me.yetone.alma.agents.HerdrScope.scoped(paneID, peerPairing(mac)?.id)) == null) {
            val listed = fleet.panes.firstOrNull { it.meshKey?.first == mesh }
            if (listed != null) {
                open(me.yetone.alma.agents.AgentRoute.pane(listed.id), null)
                return
            }
        }
        // Another paired computer's agent: its own link, beside this one's.
        val peer = peerPairing(mac)?.let { peerAgents[it.id] }
        val agents = peer ?: agents
        if (delivered == null || (mac != null && pairing?.pushKey != mac && peer == null) || agents == null || agents.snapshot.pane(paneID) != null) {
            open(threadId, mac)
            return
        }
        scope.launch {
            // A phone woken by the tap redials: herdr's snapshot comes within
            // a moment, and only one sent after the alert can say it's gone.
            val deadline = System.currentTimeMillis() + 1500
            while (agents.snapshot.pane(paneID) == null && (agents.snapshotAt ?: Long.MIN_VALUE) < delivered && System.currentTimeMillis() < deadline) {
                delay(100)
            }
            if ((this@AppModel.agents === agents || peerAgents.values.any { it === agents }) && agents.chatClosed(paneID, delivered)) {
                Log.app.info("notification tapped → herdr chat $paneID, closed")
                herdrChatClosedAt = Instant.now()
            } else {
                open(threadId, mac)
            }
        }
    }

    // Questions

    fun pendingQuestions(threadId: String) = pendingQuestions.filter { it.threadId == threadId }

    /** What the chat [threadId] shows over its composer to answer: all it
     *  waits on, and in the [personal] chat what Alma's background runs ask. */
    fun composerQuestions(threadId: String, personal: Boolean): List<PendingQuestion> = composerAsks(pendingQuestions, threadId, personal)

    private fun <T : me.yetone.alma.networking.AsksInChat> composerAsks(all: List<T>, threadId: String, personal: Boolean): List<T> {
        if (all.isEmpty()) return emptyList()
        if (!personal) return me.yetone.alma.chat.composerApprovals(all, threadId)
        val runThreads = personalRuns.byThread.keys
        return me.yetone.alma.chat.composerApprovals(all, threadId) { t -> t in runThreads || threads.any { it.id == t && it.isBackgroundRun } }
    }

    private val questionDrafts = HashMap<String, List<QuestionAnswer>>()
    private val questionRefresh = me.yetone.alma.networking.PendingRefresh<PendingQuestion> { it.requestId }
    private val approvalRefresh = me.yetone.alma.networking.PendingRefresh<PendingApproval> { it.requestId }

    /** The answers begun for a question, one for each it asks. */
    fun questionDraft(q: PendingQuestion): List<QuestionAnswer> =
        questionDrafts[q.requestId]?.takeIf { it.size == q.questions.size } ?: q.questions.map { QuestionAnswer() }

    /** Kept until the question is over: leaving the chat, a lost link or a
     *  send that failed takes nothing away. */
    fun keepQuestionDraft(answers: List<QuestionAnswer>, requestId: String) {
        if (answers.any { it.isAnswered }) questionDrafts[requestId] = answers else questionDrafts.remove(requestId)
    }

    @androidx.annotation.VisibleForTesting
    internal fun seedQuestionsForTesting(list: List<PendingQuestion>) { pendingQuestions = list }

    @androidx.annotation.VisibleForTesting
    internal fun handleQuestion(e: HandoffEvent) {
        when (e) {
            is HandoffEvent.Connected -> scope.launch { refreshPendingQuestions() }
            is HandoffEvent.Show -> {
                val question = PendingQuestion.from(e.request) ?: return
                questionRefresh.shown(question)
                val list = pendingQuestions.toMutableList()
                val i = list.indexOfFirst { it.requestId == question.requestId }
                if (i >= 0) list[i] = question else { list.add(question); PushCenter.noteQuestion(this, question) }
                pendingQuestions = list
            }
            is HandoffEvent.Resolved -> {
                questionRefresh.resolved(e.requestId)
                pendingQuestions = pendingQuestions.filter { it.requestId != e.requestId }
                questionDrafts.remove(e.requestId)
            }
            is HandoffEvent.Mode -> {}
        }
    }

    /** What waits for an answer, asked again: a card that came while the
     *  phone slept or its socket was down is there when the chat opens. */
    private fun refreshPending() {
        // Each on its own: a list that takes a few tries doesn't hold up the other.
        scope.launch { refreshPendingApprovals() }
        scope.launch { refreshPendingQuestions() }
    }

    private suspend fun refreshPendingQuestions() {
        questionRefresh.run(ask = {
            val api = api
            api?.let { runCatching { it.pendingQuestions() }.getOrNull() }?.takeIf { this.api === api }
        }) { list ->
            pendingQuestions = list
            questionDrafts.keys.retainAll(list.mapTo(HashSet()) { it.requestId })
        }
    }

    suspend fun answerQuestion(q: PendingQuestion, answers: List<QuestionAnswer>?) {
        val api = api ?: return
        val action = if (answers == null) "decline" else "accept"
        pendingQuestions = pendingQuestions.filter { it.requestId != q.requestId }
        val res = runCatching { api.respond(q.requestId, action, answers) }
        if (res.isFailure) {
            // Optimistic rollback: keep the question reachable when the send
            // fails offline so the agent never deadlocks waiting for an answer.
            if (this.api === api && pendingQuestions.none { it.requestId == q.requestId }) {
                pendingQuestions = pendingQuestions + q
            }
            scope.launch { refreshPendingQuestions() }
        } else if (res.getOrNull() != true) {
            scope.launch { refreshPendingQuestions() }
        }
    }

    // Tool approvals

    /** The approval waiting on one of these tool calls, if any. */
    fun pendingApproval(toolCallIds: Collection<String>): PendingApproval? =
        pendingApprovals.firstOrNull { a -> a.toolCallId != null && a.toolCallId in toolCallIds }

    @androidx.annotation.VisibleForTesting
    internal fun seedApprovalsForTesting(list: List<PendingApproval>) { pendingApprovals = list }

    /** What the chat [threadId] shows over its composer to Allow or Deny:
     *  all it waits on, and in the [personal] chat what Alma's background
     *  runs wait on too (Discord: fan). */
    fun composerApprovals(threadId: String, personal: Boolean): List<PendingApproval> = composerAsks(pendingApprovals, threadId, personal)

    @androidx.annotation.VisibleForTesting
    internal fun handleApproval(e: HandoffEvent) {
        when (e) {
            is HandoffEvent.Connected -> {
                scope.launch { refreshPendingApprovals() }
                toolModes.connected()
            }
            is HandoffEvent.Show -> {
                val a = PendingApproval.from(e.request) ?: return
                approvalRefresh.shown(a)
                val list = pendingApprovals.toMutableList()
                val i = list.indexOfFirst { it.requestId == a.requestId }
                if (i >= 0) list[i] = a else { list.add(a); PushCenter.noteApproval(this, a) }
                pendingApprovals = list
            }
            is HandoffEvent.Resolved -> {
                approvalRefresh.resolved(e.requestId)
                PushCenter.removeApproval(e.requestId)
                pendingApprovals = pendingApprovals.filter { it.requestId != e.requestId }
            }
            is HandoffEvent.Mode -> me.yetone.alma.chat.ToolMode.of(e.mode)?.let { if (e.threadId.isEmpty()) toolModes.heardDefault(it) else toolModes.heard(e.threadId, it) }
        }
    }

    private suspend fun refreshPendingApprovals() {
        approvalRefresh.run(ask = {
            val api = api
            api?.let { runCatching { it.pendingApprovals() }.getOrNull() }?.takeIf { this.api === api }
        }) { pendingApprovals = it }
    }

    /** "Run every tool without asking from now on": commits optimistically at
     *  once and fires auto-approve + allow concurrently (perceived latency). */
    suspend fun approveAllTools(a: PendingApproval) {
        val api = api ?: return
        pendingApprovals = pendingApprovals.filter { it.requestId != a.requestId }
        val autoJob = scope.async { runCatching { api.setAutoApproveToolRequests(true) } }
        val allowRes = runCatching { api.respondApproval(a.requestId, "allow_once") }
        autoJob.await()
        if (allowRes.isFailure) {
            if (this.api === api && pendingApprovals.none { it.requestId == a.requestId }) {
                pendingApprovals = pendingApprovals + a
            }
            refreshPendingApprovals()
        } else if (allowRes.getOrNull() != true) {
            refreshPendingApprovals()
        }
    }

    suspend fun answerApproval(a: PendingApproval, action: String) {
        val api = api ?: return
        pendingApprovals = pendingApprovals.filter { it.requestId != a.requestId }
        val res = runCatching { api.respondApproval(a.requestId, action) }
        if (res.isFailure) {
            // Optimistic rollback: keep the approval reachable when offline so
            // the blocked tool call never deadlocks permanently.
            if (this.api === api && pendingApprovals.none { it.requestId == a.requestId }) {
                pendingApprovals = pendingApprovals + a
            }
            refreshPendingApprovals()
        } else if (res.getOrNull() != true) {
            refreshPendingApprovals()
        }
    }

    /** A drop we expect (a route or network switch, a return to the
     *  foreground) stays quiet while the socket redials; only one that is
     *  still down after `windowMs` says so. */
    private fun holdBanner(why: String, windowMs: Long) {
        Log.app.info("sync_disconnected ($why); holding the banner up to ${windowMs}ms")
        val b = backend ?: return
        val resGen = resumeGeneration
        scope.launch {
            delay(windowMs)
            val socket = socket ?: return@launch
            if (backend !== b || status != ConnectionStatus.Online) return@launch
            if (socket.isConnected) return@launch
            if (resumeGeneration != resGen) {
                val r = resumedAt
                if (r != null) {
                    val left = EXPECTED_DROP_HOLD_MS - (android.os.SystemClock.elapsedRealtime() - r)
                    if (left > 0) {
                        delay(left)
                        if (backend !== b || status != ConnectionStatus.Online || this@AppModel.socket?.isConnected == true) return@launch
                    }
                }
            }
            Log.app.info("link still down after the hold ($why)")
            status = ConnectionStatus.Offline("Reconnecting…")
        }
    }

    // Events

    private fun handle(e: ThreadEvent) {
        compactingIds = CompactionHeal.compactingAfter(compactingIds, e.type, e.data)
        if (!isAside || e.type !in ASIDE_SKIPS) when (e.type) {
            "sync_connected" -> {
                syncConnectedGen += 1
                linkDownAt?.let {
                    Log.app.info("link back after ${android.os.SystemClock.elapsedRealtime() - it}ms")
                    linkDownAt = null
                }
                Log.app.info("sync_connected; resyncing ${threadModels.size} open threads")
                status = ConnectionStatus.Online
                // The Leads may have moved on while the link was down.
                leadsKnown = false
                scope.launch { if (threadsLoaded) refreshThreads() else bootstrap() }
                // The computer may have restarted (into an update, or not)
                // while the link was down: its version and updater are asked
                // again, not kept from before.
                if (threadsLoaded) scope.launch { refreshDesktopUpdate() }
                if (threadsLoaded) scope.launch { refreshRelaySignIn() }
                if (!isAside) {
                    // Runs may have moved on while the link was down.
                    personalRuns.changed(api)
                    if (boards.computer == null) boards.refresh(api)
                    bots.scheduleRefresh(api, restart = true)
                    legionTick++
                }
            }
            "sync_disconnected" -> {
                Log.app.info("sync_disconnected")
                newReplies.disconnected()
                val now = android.os.SystemClock.elapsedRealtime()
                if (linkDownAt == null) linkDownAt = now
                if (status == ConnectionStatus.Online) {
                    val b = backend
                    val resumed = resumedAt
                    if (b is RelayBackend && b.tunnel.isSwitchingRoute) {
                        // The tunnel moved between relay and direct on purpose,
                        // or the network under it changed; the socket is back
                        // in a moment. Only say so if not.
                        holdBanner("route or network switch", RelayTunnel.ROUTE_SWITCH_WINDOW)
                    } else if (resumed != null && now - resumed < RESUME_DROP_WINDOW_MS) {
                        holdBanner("just back in the foreground", EXPECTED_DROP_HOLD_MS)
                    } else {
                        // The Mac's own link to the relay drops now and then and
                        // is back in about 2.5 s, and the relay closes every phone
                        // socket when it does; the full redial takes a few seconds
                        // more. Each one used to flash "Connection lost".
                        holdBanner("link dropped", DROP_HOLD_MS)
                    }
                }
            }
            "generating_snapshot" -> {
                val next = e.data["ids"]?.array?.mapNotNull { it.string }?.toSet() ?: emptySet()
                newReplies.snapshot(generatingIds, next, visibleThread?.threadId)
                generatingIds = next
                // Only when a row changed: every new list recomposes all
                // that reads it (postmortem 371).
                if (threads.any { it.isGenerating != (it.id in generatingIds) }) {
                    threads = threads.map { if (it.isGenerating != (it.id in generatingIds)) it.copy(isGenerating = it.id in generatingIds) else it }
                }
                val nextSub = e.data["subagents"]?.array?.mapNotNull { it.string }?.toSet() ?: emptySet()
                subagentSnapshotIds = nextSub
                for (tid in liveSubagentRuns.keys.toList()) {
                    if (tid !in nextSub) scope.launch { settleLiveSubagents(tid) }
                }
                syncSubagentWorkingIds()
                for (m in openThreadModels()) m.applyGeneratingSnapshot(e.data)
            }
            "thread_generating" -> {
                val id = e.data["id"]?.string
                if (id != null) {
                    val on = e.data["isGenerating"]?.bool ?: false
                    val was = id in generatingIds
                    PushCenter.noteGenerating(this, id, was, on, e.data["reason"]?.string)
                    // A room's round that ended with no one posting ends with
                    // reason "reset": nothing new to read there.
                    val quietRoom = e.data["reason"]?.string == "reset" && bots.room(id) != null
                    if (!on && !quietRoom) newReplies.generatingOff(id, was, visibleThread?.threadId)
                    generatingIds = if (on) generatingIds + id else generatingIds - id
                    if (on && id in failedReplies) failedReplies = failedReplies - id
                    if (!on && id in subagentWorkingIds) scope.launch { settleLiveSubagents(id) }
                    bots.handleThreadGenerating(id, on, e.data)
                    if (threads.any { it.id == id && it.isGenerating != on }) patchThread(id) { it.copy(isGenerating = on) }
                    if (e.data["reason"]?.string != "reset" && (on || was)) {
                        bumpThreadActivity(id, e.timestamp)
                    }
                }
            }
            "message_added", "message_updated" -> {
                if (e.data["parentToolCallId"]?.string == null) {
                    val tid = e.threadId
                    if (tid != null) {
                        val at = Iso.parse(e.data["updatedAt"]?.string) ?: Iso.parse(e.data["timestamp"]?.string) ?: e.timestamp
                        bumpThreadActivity(tid, at, coalesce = true)
                    }
                }
            }
            "generation_completed" -> {
                e.threadId?.let { bumpThreadActivity(it, e.timestamp) }
            }
            "generation_error" -> {
                val tid = e.threadId
                if (tid != null && visibleThread?.threadId != tid) failedReplies = failedReplies + tid
            }
            "settings_changed" -> scope.launch { refreshSettings() }
            // A provider or one of its models was changed on the computer:
            // the list to pick from, and the window the ring counts against.
            "providers_changed" -> {
                scope.launch { refreshModels() }
                refreshContextUsage()
            }
            "subagent_message_added", "subagent_message_delta" -> {
                val ctx = e.data["context"]
                val tid = ctx?.get("threadId")?.string ?: e.threadId
                val subId = ctx?.get("subagentMessageId")?.string
                if (!tid.isNullOrEmpty() && !subId.isNullOrEmpty()) {
                    liveSubagentRuns.getOrPut(tid) { HashSet() }.add(subId)
                    syncSubagentWorkingIds()
                }
            }
            "subagent_message_completed" -> {
                val ctx = e.data["context"]
                val tid = ctx?.get("threadId")?.string ?: e.threadId
                val subId = ctx?.get("subagentMessageId")?.string
                if (!tid.isNullOrEmpty()) {
                    if (!subId.isNullOrEmpty()) {
                        val set = liveSubagentRuns[tid]
                        set?.remove(subId)
                        if (set != null && set.isEmpty()) liveSubagentRuns.remove(tid)
                    }
                    if (tid in subagentSnapshotIds && tid !in liveSubagentRuns) {
                        if (api != null) {
                            scope.launch { settleLiveSubagents(tid) }
                        } else {
                            subagentSnapshotIds = subagentSnapshotIds - tid
                        }
                    }
                    syncSubagentWorkingIds()
                }
            }
            "lead_changed" -> scope.launch { refreshActiveLeads() }
            // Expired, refused or signed in again on the computer.
            "relay_sign_in" -> if (pairing?.link?.e2e != false) RelaySignIn.of(e.data)?.let { relaySignIn = it }
            "thread_created", "thread_updated" -> {
                val t = ChatThread.from(e.data)
                // A herdr follow-up posts back to the main conversation: not listed (X: @khoilv).
                // An aside lists only what was opened on it.
                if (t != null && !isHerdrFollowUp(e.data) && (!isAside || threads.any { it.id == t.id })) upsert(t)
                // Restored on another device: out of Recently Deleted.
                if (t != null && e.type == "thread_created" && trash?.any { it.id == t.id } == true) trash = trash?.filter { it.id != t.id }
            }
            "context_usage_update" -> {
                val id = e.data["threadId"]?.string
                val u = ContextUsage.of(e.data)
                if (id != null && u != null) threadModels[id]?.contextUsage = u
            }
            "thread_workspace_set" -> {
                val id = e.data["id"]?.string
                val ws = e.data["workspaceId"]?.string
                if (id != null && !ws.isNullOrEmpty()) patchThread(id) { it.copy(workspaceId = ws) }
            }
            "thread_deleted" -> e.data["id"]?.string?.let { id ->
                threads = threads.filter { it.id != id }; threadModels.remove(id); warm.removeIf { it.threadId == id }
                deletedTick++
                restAside()
            }
            "title_generated" -> {
                val id = e.data["id"]?.string
                val title = e.data["title"]?.string
                if (id != null && title != null) patchThread(id) { it.copy(title = title) }
            }
            "tool_group_summary" -> {
                me.yetone.alma.chat.ToolGroupSummaryStore.applyJson(e.data["segmentKey"]?.string, e.data["summaries"])
            }
            // A run started, moved on, finished or is waiting: the chips refetch.
            "personal_state_changed" -> personalRuns.changed(api)
            "bot_state_changed", "room_state_changed" -> {
                if (e.type == "room_state_changed") bots.handleRoomChanged(e.data)
                bots.scheduleRefresh(api)
            }
            // A card moved, a chat it follows changed, a board was added: refetch.
            "board_changed" -> boards.changed(e.data["boardId"]?.string, api)
            "board_run_changed" -> boards.runChanged(e.data["boardId"]?.string, e.data["cardId"]?.string, api)
            "card_share_updated" -> me.yetone.alma.chat.CardShareStore.applyEvent(e.data, computer = pairing?.id)
            // Read on another device: not a new reply here any more.
            "thread_read" -> e.threadId?.let { PushCenter.removeReply(it); newReplies.readElsewhere(it) }
            // A pat on her face from another device (PersonalPats).
            "pats_updated" -> {
                val tid = e.threadId
                val ms = e.data["pats"]?.array?.mapNotNull { it.double }
                if (tid != null && ms != null) me.yetone.alma.personal.PersonalPats.merge(tid, ms)
            }
            // An operation moved on (a member's state, a question, the spend): the squad bars refetch.
            "legion_changed" -> legionTick++
            "smart_categories_updated" -> {
                smartCategories = me.yetone.alma.threads.SmartCategoriesState.from(e.data)
                smartCategoriesLoaded = true
            }
            "workspace_created", "workspace_updated", "workspace_deleted" -> scope.launch { refreshWorkspaces() }
        }
        e.threadId?.let { threadModels[it]?.handle(e) }
        releaseSettled()
        // A warm model nobody is looking at fetches when it is opened again.
        if (e.type == "sync_connected") {
            for (m in openThreadModels()) if (m in warm) m.stale = true else m.resync()
            refreshContextUsage()
        }
    }
}

enum class ThreadWaitingKind { Approval, Question }

/** SwiftUI `@Environment(AppModel.self)` stand-in; provided at the root, read by message rendering. */
val LocalApp = androidx.compose.runtime.staticCompositionLocalOf<AppModel?> { null }

/**
 * A thread Alma opened to look at a herdr chat that stopped. Its result goes
 * back to the main conversation, so the server leaves it out of the thread
 * list and a live event must not bring it in (X: @khoilv). Older ones carry
 * no flag and are told by their title.
 */
internal fun isHerdrFollowUp(thread: JsonValue): Boolean {
    val run = thread["metadata"]?.get("personalRun") ?: return false
    if (run["herdrFollowUp"]?.bool == true) return true
    val title = thread["title"]?.string ?: return false
    return run["kind"]?.string == "dispatch" && (title == "herdr" || title.startsWith("herdr · "))
}

/** The server's list as [AppModel.threads] holds it: newest first, without the
 *  threads that are no conversation ([ChatThread.isHidden]). The copy the next
 *  difference applies to (`api.listing`) keeps every row. */
internal fun listed(list: List<ChatThread>): List<ChatThread> =
    list.filter { !it.isHidden }.sortedByDescending { it.updatedAt }

internal fun archivable(t: ChatThread, working: Boolean): Boolean = !t.isArchived && !t.isGenerating && !working

/** An older Alma has no leads: an empty answer. */
internal fun noLeadsHere(err: Throwable): Boolean = (err as? me.yetone.alma.networking.ApiError)?.status == 404

/** The server follows both persisted and live links. Visit each busy chat and ancestor once. */
internal fun withLeadsAbove(
    threads: List<ChatThread>, ids: Set<String>, liveParents: Map<String, String> = emptyMap(), known: Boolean = true,
): Set<String> {
    val parents = HashMap<String, String>()
    val held = ids.toHashSet()
    if (!known) held.addAll(liveParents.values)
    for (t in threads) {
        if (t.isGenerating) held.add(t.id)
        val parent = t.leadParentId ?: continue
        parents[t.id] = parent
        if (!known) held.add(parent)
    }
    val pending = ArrayDeque(held)
    while (pending.isNotEmpty()) {
        val id = pending.removeLast()
        parents[id]?.let { if (held.add(it)) pending.add(it) }
        liveParents[id]?.let { if (held.add(it)) pending.add(it) }
    }
    return held
}

internal fun leadsFirst(threads: List<ChatThread>, ids: Set<String>): List<String> {
    val parents = threads.associate { it.id to it.leadParentId }
    fun above(id: String): Int {
        var n = 0; val seen = hashSetOf(id); var up = parents[id]
        while (up != null && seen.add(up)) {
            if (up in ids) n++
            up = parents[up]
        }
        return n
    }
    return threads.filter { it.id in ids }.map { it.id }.sortedBy(::above)
}

/** [AppModel.threads] after a thread_created or thread_updated of [t]. A bot
 *  room member's own thread, or a team channel, is never listed, and one that
 *  got in goes; the same list when there is nothing to take out, so no view
 *  is drawn again for it. */
internal fun withThread(threads: List<ChatThread>, t: ChatThread): List<ChatThread> {
    val i = threads.indexOfFirst { it.id == t.id }
    if (t.isHidden) return if (i < 0) threads else threads.filter { it.id != t.id }
    val list = threads.toMutableList()
    if (i >= 0) list[i] = t else list.add(0, t)
    return list.sortedByDescending { it.updatedAt }
}

/** The Lead child notification rule, as on the computer (server lead_mute.go). */
fun leadChildNotifyMuted(mute: Boolean, keepNeedsYou: Boolean, child: Boolean, needsYou: Boolean): Boolean =
    mute && child && !(needsYou && keepNeedsYou)

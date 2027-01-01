// Per-thread live state: the message list, the streaming accumulators and
// the ledger that keeps snapshots from clobbering live writes. Port of
// Chat/ThreadModel.swift. All mutation happens on the main thread.

package me.yetone.alma.chat

import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.referentialEqualityPolicy
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import kotlinx.coroutines.launch
import me.yetone.alma.agents.HerdrScope
import me.yetone.alma.app.AppModel
import me.yetone.alma.artifacts.WorkspaceModel
import me.yetone.alma.artifacts.resolveWorkspace
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.ThreadEvent
import me.yetone.alma.networking.ThreadSocket
import me.yetone.alma.relay.RelayError
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log
import java.io.IOException
import java.time.Duration
import java.time.Instant
import kotlin.coroutines.cancellation.CancellationException

/** What a Task / Agent tool call says about the subagent it started. */
class SubagentCall(val part: Part) {
    private val input: JsonValue get() = if (part.input["args"]?.obj != null) part.input["args"]!! else part.input
    val description: String get() = input["description"]?.string?.trim()?.ifEmpty { null } ?: "Subagent"
    val prompt: String? get() = input["prompt"]?.string
    val agentType: String? get() = input["subagent_type"]?.string ?: input["agent_id"]?.string
    val model: String? get() = input["model"]?.string
    val taskId: String? get() = part.output["taskId"]?.string ?: part.output["task_id"]?.string

    companion object {
        fun isSubagent(p: Part) = p.isTool && (p.toolName == "Task" || p.toolName == "Agent")
    }
}

class ThreadModel private constructor(
    threadId: String,
    val draftId: String?,
    draftWorkspaceId: String?,
    private val app: AppModel,
    draftNoProject: Boolean = false,
    private val draftTitle: String = ChatThread.UNTITLED,
) {
    /** A draft's row was made on the computer (on the main thread). */
    var onCreated: ((ChatThread) -> Unit)? = null
    /** A new lead (docs/lead.md): the row, once made, is put in lead mode
     *  before anything is sent, so the first message is the goal. */
    var startsLead = false; private set
    /** The permission mode picked in the draft ([ToolModes]): its row takes
     *  it before the first message goes, so the first turn has it. */
    var startMode by mutableStateOf<ToolMode?>(null)
    /** In lead mode, as the chat's links last said (or a new lead): the
     *  composer asks for a goal. */
    var leading by mutableStateOf(false)
    private val christmas = Christmas.Scan()

    /** Whether a stocking hangs in the chat, and so it may snow. Not with
     *  each step of a reply's words, which looked through the whole chat
     *  again; the marker opens a reply, and those are in [ChatShape]. */
    val hasStocking: Boolean get() = christmas.finds(shape.messages)
    /** The computer this conversation lives on. Everything it sends, fetches
     *  or keeps goes there: once the phone has switched away, the model's
     *  late work finds no connection rather than another computer's. */
    val pairingId: String? = app.pairing?.id
    private val liveApi get() = app.apiFor(pairingId)
    private val liveSocket get() = app.socketFor(pairingId)
    /** This computer's chats as the phone last saw them. */
    private val cache = ThreadCache.forPairing(pairingId)

    var threadId by mutableStateOf(threadId); private set
    /** The project a draft is made in; an empty chat's project can still
     *  change (the chat menu's Project). */
    private var draftWorkspaceId by mutableStateOf(draftWorkspaceId)
    private var draftNoProject = draftNoProject
    private var threadState by mutableStateOf<ChatThread?>(null)
    var thread: ChatThread?
        get() = threadState
        private set(v) {
            threadState = v
            // The pats the Mac keeps for it (PersonalPats), with each fetch.
            val ms = v?.raw?.get("metadata")?.get("pats")?.array?.mapNotNull { it.double }
            if (v != null && ms != null) me.yetone.alma.personal.PersonalPats.merge(v.id, ms)
            takeSide()
        }
    /** What this chat is beside, for a side chat (SideChat.kt): its turns are
     *  limited by it wherever the chat is open. */
    var side: SideChat?
        get() = sideState
        private set(v) {
            sideState = v
            if (app.isAside && v?.canRun == true) app.listenForAsks()
        }
    private var sideState by mutableStateOf<SideChat?>(null)
    /** The "Can run commands" switch on its way to the computer. */
    private var sideFlip: SideRecord? = null
    /** When the computer last took one: a fetch asked for before is older. */
    private var sideFlippedAt: Instant? = null
    /** The session as a question last carried it. */
    private var sideRead: String? = null
    /** The read of the session a question is waiting for. */
    private var sideReading: Deferred<String?>? = null
    /** Questions not written to the computer yet: a stop pressed now goes
     *  out behind them, or it would stop nothing. */
    private var sideAsking = 0
    private var sideStopped = false
    /** What a side chat not made yet is set to; the chat keeps them after. */
    private var draftModel by mutableStateOf<String?>(null)
    private var draftEffort by mutableStateOf<String?>(null)
    private var draftSpeed by mutableStateOf<ComposerSpeed?>(null)
    val workspace = WorkspaceModel(threadId, app, pairingId)
    private var messagesState by mutableStateOf<List<ChatMessage>>(emptyList())
    var messages: List<ChatMessage>
        get() = messagesState
        private set(value) {
            messagesState = value
            redo = redo?.holding(value)
            recomputeHasSubagents(value)
        }
    /** The retry or edit under way, until its turn is over however it ends
     *  ([setGeneratingLive]), so it hides nothing for longer than a turn runs. */
    var redo by mutableStateOf<Redo?>(null); private set
    /** The messages as the page draws them: [messages] without what a retry
     *  or an edit is replacing. */
    val shown: List<ChatMessage> by derivedStateOf(referentialEqualityPolicy()) { redo?.shown(messagesState) ?: messagesState }
    /** The reply whose retry never reached the computer: the error row's
     *  Retry means that one, not the chat's last. */
    private var failedRetry: String? = null
    /** Retries on their way out: "idle" from the computer is not news yet. */
    private var retriesOut = 0
    /** [shown] for the page around the rows: kept while a reply only gets more words. */
    val shape: ChatShape by derivedStateOf(ChatShape) { ChatShape(shown, isGenerating) }
    /** The last message of [shape] with the words it has by now. */
    fun asWritten(m: ChatMessage): ChatMessage = shown.lastOrNull()?.takeIf { it.id == m.id } ?: m
    /** The browser extension's guide under the last turn, while it needs one. */
    private var browserGuide: BrowserGuideModel? = null
    fun guideFor(want: BrowserGuide.Want): BrowserGuideModel {
        browserGuide?.takeIf { it.messageId == want.messageId }?.let { it.need = want.need; return it }
        return BrowserGuideModel(want) { liveApi }.also { browserGuide = it }
    }
    private var subagentCacheValid = false
    private var cachedSubagentCalls: List<Part> = emptyList()
    /** Short-circuit check for UI chrome (cached so pure text streaming never scans all messages). */
    var hasSubagents by mutableStateOf(false); private set

    private fun recomputeHasSubagents(list: List<ChatMessage>) {
        subagentCacheValid = false
        hasSubagents = list.any { m -> m.parts.any { SubagentCall.isSubagent(it) } }
    }

    /** Each reply's activity segments as the reader folded them, by TurnFold.key: the user message's fold-all sets a whole turn's. */
    val segmentFold = TurnFoldState()
    /** Active-path messages before the first one held: a long thread
     *  opens with its last [TAIL_PAGE], and reaching the top fetches
     *  [EARLIER_PAGE] more (`loadEarlier`). */
    var earlierCount by mutableStateOf(0); private set
    var loadingEarlier by mutableStateOf(false); private set
    /** Every message sent on the path, while some of it is not held
     *  ([fetchTurns]): the rail built from the held messages alone left out
     *  every earlier one. null: not known (a computer too old to list them). */
    var allTurns by mutableStateOf<List<TurnRailMark>?>(null); private set
    /** What [allTurns] answers: the last message sent that is held. */
    private var turnsKey: String? = null
    var isGenerating by mutableStateOf(false); private set
    /** The running reply's speed, read by the Working capsule once a second. */
    val speed = StreamSpeed()
    /** Liveness: last wire activity during generation + stall watchdog. */
    private var lastStreamActivityMs: Long = 0L
    private var streamLivenessJob: Job? = null
    private var stopReconcileJob: Job? = null
    var loaded by mutableStateOf(false); private set
    var loadError by mutableStateOf<String?>(null); private set
    var lastError by mutableStateOf<String?>(null); private set
    /** Count of steering messages still queued when the last turn was stopped. */
    var stoppedUnprocessedSteerCount by mutableIntStateOf(0); private set
    /** Active upstream retry status (HTTP 499/5xx/429/network backoff); null outside retries. */
    var retryStatus by mutableStateOf<RetryStatus?>(null); private set
    var streamTick by mutableIntStateOf(0); private set
    private var lastRevealMs: Long = 0L

    /**
     * Another few words of the reply were written out on the page
     * (PacedText.kt); [more] are waiting there. What came in since the last
     * step is handed over in this one, so the page is composed once for
     * both: on a timer of its own each hand-over was one more frame that
     * composed the page. With nothing left to write the next batch goes
     * straight on.
     */
    fun noteReveal(more: Boolean) {
        lastRevealMs = if (more) System.currentTimeMillis() else 0L
        flushPendingDeltas()
    }
    var turnEndTick by mutableIntStateOf(0); private set
    var sendTick by mutableIntStateOf(0); private set
    /** A send's words on their way from the composer to their bubble. */
    val flight = me.yetone.alma.design.SendFlight()
    /** The composer has the keyboard (Alma's character listens). */
    var composerFocused by mutableStateOf(false)
    /** The composer's mic, drawn by the chat as a round button over the
     *  composer's corner rather than at the field's end next to Send, where
     *  a thumb on its way to Send kept starting it (Discord: Been). The
     *  composer owns the dictation; [composerMicTap] reaches it. */
    var composerMicShown by mutableStateOf(false)
    var composerMicTap: (() -> Unit)? = null

    data class EditTarget(val id: String, val text: String, val replyTo: ReplyTo? = null)
    var editing by mutableStateOf<EditTarget?>(null); private set
    /** Pure value-state for the composer's reply target and keyboard focus
     *  trigger. Monotonic [focusToken] ensures the composer focuses and pops
     *  the soft keyboard even when re-replying to the same message after the
     *  keyboard was dismissed. */
    data class ReplySelection(val replying: ReplyTo? = null, val focusToken: Int = 0) {
        fun begin(message: ChatMessage, text: String, isEditing: Boolean): ReplySelection {
            if (isEditing) return this
            val next = ReplyTo.replyingTo(message, text) ?: return this
            return ReplySelection(replying = next, focusToken = focusToken + 1)
        }

        fun begin(reply: ReplyTo, isEditing: Boolean): ReplySelection =
            if (isEditing) this else ReplySelection(replying = reply, focusToken = focusToken + 1)

        fun restore(reply: ReplyTo?): ReplySelection =
            if (reply != null) copy(replying = reply) else this

        fun cancel(): ReplySelection = copy(replying = null)

        fun clearIfMatches(messageId: String): ReplySelection =
            if (replying?.messageId == messageId) copy(replying = null) else this
    }

    private var replySelection by mutableStateOf(ReplySelection())
    /** The message the composer is replying to (Telegram-style); the
     *  composer takes it when it sends (`takeReply`). */
    val replying: ReplyTo? get() = replySelection.replying
    /** Monotonic counter incremented every time [beginReply] starts a reply. */
    val replyFocusToken: Int get() = replySelection.focusToken
    /** A reply's quote was tapped: ChatView scrolls to the original and
     *  flashes it. The token lets the same quote be tapped twice. */
    /** [flash]: light the message up once there (a quote's tap); the turn
     *  rail lands on it without. */
    data class JumpRequest(val messageId: String, val token: Int, val flash: Boolean = true)
    var jumpRequest by mutableStateOf<JumpRequest?>(null); private set

    private val ledger = ThreadLedger()
    private val accumulators = HashMap<String, DeltaAccumulator>()
    private val earlyDeltas = HashMap<String, MutableList<MessageDelta>>()
    private val dirtyStreamingIds = LinkedHashSet<String>()
    private var deltaFlushJob: Job? = null
    private var lastDeltaFlushMs: Long = 0L
    private val gapResync = GapResync()
    private val missedTurn = MissedTurn()
    private var gapResyncJob: Job? = null
    /** Streamed messages stuck behind a lost delta when the running fetch
     *  was asked for: its snapshot is their new base. */
    private var gapIds: Set<String> = emptySet()
    private var activePath: List<String> = emptyList()
    /** The server has sent an active path (an old one sends none). Only
     *  then may the path order the list: a path of just the live ids would
     *  lift them above everything else. */
    private var pathKnown = false
    private fun takeServerPath(server: List<String>, path: List<String> = server) {
        activePath = path
        if (server.isNotEmpty()) pathKnown = true
    }
    private var loadJob: Job? = null
    /** The page opened on the copy kept on disk ([ThreadCache]) and is
     *  still waiting for the computer's answer, which settles it. */
    var fromCache by mutableStateOf(false); private set
    private var cacheSave: Job? = null
    private var creation: CompletableDeferred<Boolean>? = null

    constructor(threadId: String, app: AppModel) : this(threadId, null, null, app) {
        app.threads.firstOrNull { it.id == threadId }?.let {
            thread = it
            isGenerating = it.isGenerating
            // Orders live rows that land before the first fetch does.
            takeServerPath(it.activePath)
        }
        // What this phone last saw, on screen at once; the fetch below
        // settles it against the computer through the ledger (a cached row
        // has no live write, so the snapshot replaces or drops it).
        // Only from memory here: reading the file on the main thread put
        // 3–45 ms into the frame of the tap that opened the chat
        // (postmortem/378). The list warms the newest chats' copies; any
        // other is read in the background and shown if the computer has
        // not answered first.
        val c = cache
        val hit = c?.cached(threadId)
        if (hit != null) {
            takeCached(hit)
        } else if (c != null) {
            app.scope.launch {
                c.load(threadId)?.let { takeCached(it) }
            }
        }
        Log.chat.info("model init $threadId seeded=${thread != null} cached=${messages.size} api=${liveApi != null}")
        load()
    }

    companion object {
        /** A phone screen shows a handful of rows: the first page need not
         *  be megabytes of tool output (300 was ~2 MB on a busy chat, and
         *  100 still kept a long chat spinning over the relay before its
         *  latest reply showed). Scrolling up pages the rest in. */
        const val TAIL_PAGE = 40
        const val EARLIER_PAGE = 100
        const val STREAM_STALL_MS = 25_000L
        const val STOP_RECONCILE_MS = 4_000L
        /** A refetch of a loaded chat: the rows before it are held. */
        const val RESYNC_TAIL = 40
        /** A refetch for a delta gap: only the streamed reply is needed. */
        const val GAP_TAIL = TAIL_PAGE
        /** Deltas for a row never added, past which it is fetched (as [DeltaAccumulator.isStalled]). */
        const val EARLY_DELTAS_FETCH = 20
        private const val DELTA_COALESCE_MS = 33L
        /** The same for words the page is writing out, which go with its next
         *  step ([noteReveal]): only for when none comes, the row being off
         *  the page. */
        private const val PACED_COALESCE_MS = 150L
        private const val PACED_WINDOW_MS = 250L

        /** How long a batch may wait after the last hand-over: [words] says
         *  it only adds words to the answer, [sinceReveal] how long ago the
         *  page wrote some out with more to come. */
        internal fun coalesceMs(words: Boolean, sinceReveal: Long): Long =
            if (words && sinceReveal in 0 until PACED_WINDOW_MS) PACED_COALESCE_MS else DELTA_COALESCE_MS
        private val STRUCTURAL_DELTAS = setOf("part_add", "part_update", "text_done", "tool_output_set", "metadata_update")

        /** A new chat opens instantly; the server row is created behind it,
         *  or, `lazy`, only when something needs it there (the first send). */
        fun draft(
            draftId: String,
            workspaceId: String?,
            app: AppModel,
            noProject: Boolean = false,
            title: String = ChatThread.UNTITLED,
            lazy: Boolean = false,
            lead: Boolean = false,
        ): ThreadModel {
            val m = ThreadModel(draftId, draftId, workspaceId, app, noProject, title)
            m.loaded = true
            if (lead) { m.startsLead = true; m.leading = true }
            if (!lazy) m.startCreation()
            return m
        }

        private val uploadRetryDelays = listOf(500L, 2000L)
        internal val firstLoadRetryDelays = listOf(500L, 2000L, 5000L)
        private const val MAX_AUTO_RESENDS = 2

        private fun isTunnelDrop(e: Throwable): Boolean =
            e is IOException || e is RelayError.NotConnected || e is RelayError.Timeout || e is RelayError.Closed

        private fun secs(from: Instant) = "%.2fs".format(Duration.between(from, Instant.now()).toMillis() / 1000.0)
    }

    private fun startCreation(): CompletableDeferred<Boolean> {
        val d = CompletableDeferred<Boolean>()
        creation = d
        app.scope.launch { d.complete(createOnServer()) }
        return d
    }

    private suspend fun createOnServer(): Boolean = try {
        val asked = draftWorkspaceId
        val t = side?.let { createSide(it) } ?: app.createThread(draftTitle, draftWorkspaceId, draftNoProject)
        thread = t
        val from = threadId
        threadId = t.id
        // A send waiting on this creation keeps its disk copy.
        SendOutbox.rename(pairingId, from, t.id)
        // What was sent from the draft is this chat's history now: a swipe
        // up in it brings back its first message (ComposerHistory).
        ComposerHistory.alma.rename(from, t.id)
        takeServerPath(t.activePath)
        workspace.rebind(t.id)
        app.adoptDraft(this, t.id)
        app.toolModes.created(t.id)
        // A project picked while the row was being made.
        if (draftWorkspaceId != asked) {
            val ws = draftWorkspaceId
            app.scope.launch { app.setThreadProject(t.id, ws) }
        }
        if (startsLead) startLead(t.id)
        val mode = startMode
        // The computer's default needs no row of its own. Not fatal: the
        // chat is as any new one.
        if (mode != null && mode != (app.toolModes.chats[ToolModes.NEW_CHAT]?.mode ?: ToolMode.Ask)) liveApi?.let { api ->
            runCatching { app.toolModes.set(t.id, mode, api) }.onFailure {
                if (it is CancellationException) throw it
                Log.app.error("permission mode failed ${t.id}: ${it.message}")
            }
        }
        lastError = null
        onCreated?.invoke(t)
        true
    } catch (e: CancellationException) {
        throw e
    } catch (e: Throwable) {
        lastError = e.message
        false
    }

    /** Lead mode on for the new row; a computer without leads leaves it a plain chat. */
    private suspend fun startLead(id: String) {
        val backend = liveApi?.backend ?: return
        try {
            me.yetone.alma.networking.LeadApi(backend).start("alma:$id")
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            leading = false
            Log.app.error("lead start failed: ${e.message}")
        }
    }

    private suspend fun ensureCreated(): Boolean {
        if (draftId == null || thread != null) return true
        creation?.let { if (it.await()) return true }
        return startCreation().await()
    }

    val title: String get() = thread?.title ?: ""

    fun applyTitle(title: String) { thread = thread?.copy(title = title) }
    fun applyModel(id: String) { if (isSideDraft) draftModel = id else thread = thread?.copy(model = id) }
    fun applyEffort(effort: String) { if (isSideDraft) draftEffort = effort else thread = thread?.copy(reasoningEffort = effort) }
    fun applySpeed(speed: ComposerSpeed) { if (isSideDraft) draftSpeed = speed else thread = thread?.withSpeed(speed) }
    fun applyProject(id: String?) {
        draftWorkspaceId = id
        draftNoProject = id == null
        thread = thread?.copy(workspaceId = id)
    }
    fun applyScheduledSend(send: ScheduledSend?) {
        thread = thread?.let { it.copy(raw = ScheduledSend.patched(it.raw, send)) }
    }
    fun report(message: String) { lastError = message }

    /** The chat's own model, thinking level and speed; null: never chosen
     *  here, and the composer's defaults go. */
    val ownModel: String? get() = thread?.model ?: draftModel
    val ownEffort: String? get() = thread?.reasoningEffort ?: draftEffort
    val ownSpeed: ComposerSpeed? get() = thread?.speed ?: draftSpeed

    /** The chat a model, level or speed picked here is kept with; null for a
     *  new chat, which starts at the composer's defaults. */
    val settingId: String? get() = thread?.id ?: if (isSideDraft) threadId else null

    // Side chat

    /** A side chat nothing has been asked in yet: its row is made with the
     *  first question. */
    val isSideDraft: Boolean get() = draftId != null && thread == null && side != null

    /** Its question went in with the sheet: the words kept for a blank one
     *  stay for the next. */
    var sideAsksAtOnce = false; private set

    /** Makes this draft a side chat, set as the chat it is beside is.
     *  [asks]: its first question is on its way already. */
    fun beginSide(s: SideChat, beside: ThreadModel? = null, asks: Boolean = false) {
        if (draftId == null || thread != null) return
        side = s
        sideAsksAtOnce = asks
        draftModel = beside?.ownModel
        draftEffort = beside?.ownEffort
        draftSpeed = beside?.ownSpeed
    }

    /** A side chat opened from its parent's list, known before its thread is
     *  here: its copies never show, and its turns have their limits. */
    fun expectSide(s: SideChat) {
        if (side == null && thread == null) side = s
    }

    /** The thread's record of what it is beside. Never taken away: without
     *  it the chat's turns would have no limits. */
    private fun takeSide() {
        var now = SideChat.of(threadState?.raw?.get("metadata")) ?: return
        sideFlip?.let { now = now.copy(record = it) }
        if (now != side) side = now
    }

    /** Whether its turns may run commands. Kept with the chat, so every
     *  device says the same. */
    suspend fun allowCommands(on: Boolean) {
        val before = side ?: return
        if (before.canRun == on || before.away) return
        val record = before.record.copy(run = on)
        side = before.copy(record = record)
        // Goes with the first question.
        if (thread == null) return
        val api = liveApi
        if (api == null) {
            side = before
            lastError = RelayError.NotConnected().message
            return
        }
        sideFlip = record
        try {
            api.saveSide(threadId, record)
            // Flipped again meanwhile: that one is still on its way.
            if (sideFlip !== record) return
            sideFlip = null
            sideFlippedAt = Instant.now()
            thread = thread?.withMetadata("side", record.json)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (sideFlip !== record) return
            // Off stays off here ([sideFlip] goes on winning over what the
            // computer says): no turn gets more than was asked for.
            if (on) {
                sideFlip = null
                side = before
            }
            lastError = e.message
        }
    }

    /** The row of a side chat, made with its first question: a branch of the
     *  chat it is beside, or a thread of its own about an agent's session. */
    private suspend fun createSide(s: SideChat): ChatThread {
        val api = liveApi ?: throw RelayError.NotConnected()
        val asked = messages.firstOrNull { it.role == MessageRole.User }?.plainText ?: ""
        val title = SideChat.name(asked).ifEmpty { draftTitle }
        val a = s.agent
        var copied = 0
        val last = if (a == null) lastSaid(s.record.parent, api) else null
        var t = if (a != null) {
            // Its project, so the chat reads that folder's files.
            val folder = if (!a.away && a.cwd.isNotEmpty()) quietly { api.resolveWorkspace(a.cwd).id } else null
            val made = api.createSideChat(a, title, draftModel ?: app.selectedModel, s.record.run, folder)
            if (SideAgent.from(made.raw["metadata"]?.get("sideChat")) == null) {
                // Made as a chat like any other, by an Alma that knows no
                // side chats: it would stand in the list, and run anything.
                quietly { api.deleteThread(made.id) }
                throw ApiError(0, L10n.tr("Update Alma on your computer to use side chats here."))
            }
            made
        } else if (last != null) {
            val made = api.branchSideChat(s.record.parent, last, title, s.record.run)
            copied = made.activePath.size
            if (SideRecord.from(made.raw["metadata"]?.get("side")) == null && copied == 0) copied = api.threadPage(made.id, tail = 1).total ?: 0
            made
        } else {
            // Nothing said there yet: a chat in the same project.
            val folder = app.openThreadModel(s.record.parent)?.thread?.workspaceId
            api.createThread(title, draftModel ?: app.selectedModel, draftEffort, folder, noProject = folder == null)
        }
        val fields = LinkedHashMap<String, JsonValue>()
        val meta = LinkedHashMap<String, JsonValue>()
        draftModel?.takeIf { it != t.model }?.let {
            fields["model"] = JsonValue.Str(it)
            t = t.copy(model = it)
        }
        draftEffort?.takeIf { it != t.reasoningEffort }?.let {
            fields["reasoningEffort"] = JsonValue.Str(it)
            t = t.copy(reasoningEffort = it)
        }
        draftSpeed?.takeIf { it != t.speed }?.let {
            fields.putAll(it.fields.obj ?: emptyMap())
            meta.putAll(it.fields["metadata"]?.obj ?: emptyMap())
            t = t.withSpeed(it)
        }
        // The switch as it stands now: it may have been flipped meanwhile.
        val kept = SideRecord.from(t.raw["metadata"]?.get("side"))
        val record = SideRecord(s.record.parent, kept?.base ?: copied, (side ?: s).record.run)
        if (kept != record) {
            meta["side"] = record.json
            t = t.withMetadata("side", record.json)
        }
        if (meta.isNotEmpty()) fields["metadata"] = JsonValue.Obj(meta)
        if (fields.isNotEmpty()) {
            fields["skipUpdatedAt"] = JsonValue.Bool(true)
            // Not fatal: the row exists, and a retry would make a second one.
            if (quietly { api.updateThread(t.id, JsonValue.Obj(fields)) } == null) Log.chat.error("side chat ${t.id} not set up")
        }
        app.takeCreated(t)
        return t
    }

    /** [f]'s answer; null when it failed. */
    private inline fun <R> quietly(f: () -> R): R? = try {
        f()
    } catch (e: CancellationException) {
        throw e
    } catch (e: Throwable) {
        Log.chat.error("side chat: ${e.message}")
        null
    }

    /** The last message of the chat it is beside, which a branch goes up to;
     *  null when nothing has been said there. */
    private suspend fun lastSaid(parent: String, api: AlmaApi): String? {
        val m = app.openThreadModel(parent)
        if (m != null && m.loaded) return m.messages.lastOrNull { it.id.isNotEmpty() && !it.isOptimistic }?.id
        return api.threadPage(parent, tail = 1).messages.lastOrNull()?.id
    }

    /** What the next turn is limited to and told: nothing in any other chat.
     *  About an agent's session, that session as it stands now. */
    private suspend fun sideTurn(): SideTurn {
        val asked = side ?: return SideTurn()
        val a = asked.agent ?: return asked.turn()
        val at = if (sideStopped) null else app.sidePane(a)
        var text: String? = null
        if (at != null) {
            val reading = app.scope.async { SideContext.read(at.backend, HerdrScope.local(at.pane.id), files = !a.away) }
            sideReading = reading
            // Not `await`: a stop cancels the read, not the question.
            reading.join()
            text = if (reading.isCancelled) null else reading.await()
            if (sideReading === reading) sideReading = null
        }
        if (text != null) sideRead = text
        return (side ?: asked).turn(text ?: SideChat.unread(a, sideRead))
    }

    /** A question on its way out ([ask]), its session still to be read. A
     *  stop pressed before it is written goes out behind it. */
    private suspend fun asking(ask: suspend () -> Unit) {
        if (side == null) return ask()
        sideAsking += 1
        try {
            ask()
        } finally {
            sideAsking -= 1
            if (sideAsking == 0 && sideStopped) {
                sideStopped = false
                if (isGenerating) app.scope.launch { stop() }
            }
        }
    }

    /** The copies at the head of a side chat: its branch's first messages.
     *  Kept, as a reply streaming in asks many times a second. */
    private fun sideCopies(base: Int): Set<String> {
        if (activePath.size < base) return activePath.toSet()
        sideCopied?.let { if (it.first == base && it.second == activePath[base - 1]) return it.third }
        val ids = activePath.take(base).toSet()
        sideCopied = Triple(base, activePath[base - 1], ids)
        return ids
    }
    private var sideCopied: Triple<Int, String, Set<String>>? = null

    /** What of [all] was said in the side chat itself. By id where the path
     *  is known: a new branch holds none of its copies, and a kept page only
     *  the last. */
    fun sideOwn(all: List<ChatMessage>): List<ChatMessage> {
        val s = side ?: return all
        if (s.record.base <= 0) return all
        if (!pathKnown) return all.drop(s.copies(earlierCount, all.size))
        val copies = sideCopies(s.record.base)
        return all.dropWhile { it.id in copies }
    }

    /** The messages of the side chat itself still on the computer. */
    val sideEarlier: Int get() = maxOf(0, earlierCount - (side?.record?.base ?: 0))

    /** Puts what a side chat brought back into the composer, before what is
     *  written there. */
    fun bringIn(text: String) {
        refill = Refill(text, emptyList(), (refill?.token ?: 0) + 1)
    }

    /** Puts the cursor in the composer: a side chat's, which opens to be
     *  written in. */
    var composeToken by mutableIntStateOf(0); private set
    fun focusComposer() { composeToken += 1 }

    /** How full the model's context window is (the composer's ring): asked
     *  for when the chat opens, the model changes or a reply ends, and kept
     *  current by `context_usage_update`. */
    var contextUsage by mutableStateOf<ContextUsage?>(null)

    /** Screenshots (ALMA_DEV_SCREEN=chat): a loaded chat with no computer behind it. */
    internal fun devSeed(t: ChatThread, rows: List<ChatMessage>, usage: ContextUsage?) {
        thread = t
        messages = rows
        loaded = true
        contextUsage = usage
    }

    suspend fun fetchContextUsage(model: String) {
        if (thread == null || messages.isEmpty()) return
        val api = liveApi ?: return
        try {
            contextUsage = api.contextUsage(threadId, model)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            Log.chat.error("context usage $threadId failed: ${e.message}")
        }
    }

    val workspaceId: String? get() = thread?.workspaceId ?: draftWorkspaceId

    // Skills

    private var localSkillIds by mutableStateOf<List<String>>(emptyList())
    private var skillIdsSeeded by mutableStateOf(false)
    val skillIds: List<String> get() = if (skillIdsSeeded) localSkillIds else thread?.skillIds ?: emptyList()

    suspend fun toggleSkill(id: String) {
        if (!skillIdsSeeded) { skillIdsSeeded = true; localSkillIds = thread?.skillIds ?: emptyList() }
        localSkillIds = if (id in localSkillIds) localSkillIds - id else localSkillIds + id
        val ids = localSkillIds
        if (!ensureCreated()) return
        val api = liveApi ?: return
        try {
            api.updateThread(threadId, JsonValue.of("skillIds" to ids))
            thread = thread?.copy(skillIds = ids)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            Log.chat.error("skills: update failed: ${e.message}")
        }
    }

    // Compaction

    sealed class Compaction {
        data object Running : Compaction()
        data class Done(val savedTokens: Int) : Compaction()
        data object Nothing : Compaction()
        data class Failed(val message: String) : Compaction()
    }
    var compaction by mutableStateOf<Compaction?>(null); private set
    private var compactionClear: Job? = null
    /** Dividers in view when the running compaction began; see [CompactionHeal]. */
    private var compactionBaseline: Set<String>? = null

    suspend fun compact() {
        val api = liveApi
        if ((draftId != null && thread == null) || api == null || messages.size <= 1) {
            updateCompaction(Compaction.Nothing)
            return
        }
        updateCompaction(Compaction.Running)
        try {
            val r = api.compactThread(threadId, ownModel ?: app.selectedModel)
            when {
                r.success -> updateCompaction(Compaction.Done(r.savedTokens))
                r.code == "nothing_to_compact" -> updateCompaction(Compaction.Nothing)
                else -> updateCompaction(Compaction.Failed(r.error ?: "Couldn't compact"))
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (compaction == Compaction.Running && e is RelayError.Timeout) return
            updateCompaction(Compaction.Failed(me.yetone.alma.support.ErrorText.of(e, "Couldn't compact")))
        }
        load()
    }

    private fun updateCompaction(c: Compaction?) {
        if (c == Compaction.Running) {
            if (compaction != Compaction.Running) compactionBaseline = if (loaded) CompactionHeal.indicatorIds(messages) else null
        } else {
            compactionBaseline = null
        }
        compaction = c
        compactionClear?.cancel()
        if (c == null || c == Compaction.Running) return
        compactionClear = app.scope.launch {
            delay(4000)
            compaction = null
        }
    }

    sealed class PluginNotice {
        data class Running(val name: String) : PluginNotice()
        data class Done(val name: String) : PluginNotice()
        data class Failed(val message: String) : PluginNotice()
    }
    /** Status strip for a plugin's command picked from `/`; clears itself a few seconds after it ends. */
    var pluginNotice by mutableStateOf<PluginNotice?>(null); private set
    private var pluginClear: Job? = null

    suspend fun runPluginCommand(command: PluginCommandInfo) {
        val api = liveApi
        if (api == null) {
            updatePluginNotice(PluginNotice.Failed("Not connected to your computer."))
            return
        }
        updatePluginNotice(PluginNotice.Running(command.name))
        try {
            api.runPluginCommand(command.id)
            updatePluginNotice(PluginNotice.Done(command.name))
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            // One that asks something on the computer waits for its answer
            // there, longer than the request does: it has not failed.
            if (e is RelayError.Timeout || e is java.net.SocketTimeoutException) updatePluginNotice(null)
            else updatePluginNotice(PluginNotice.Failed("${command.name}: ${me.yetone.alma.support.ErrorText.of(e, "Couldn't run the command")}"))
        }
    }

    private fun updatePluginNotice(n: PluginNotice?) {
        pluginNotice = n
        pluginClear?.cancel()
        if (n == null || n is PluginNotice.Running) return
        pluginClear = app.scope.launch {
            delay(4000)
            pluginNotice = null
        }
    }

    sealed class DedupeNotice {
        data object Running : DedupeNotice()
        data class Removed(val count: Int) : DedupeNotice()
        data object None : DedupeNotice()
        data class Failed(val message: String) : DedupeNotice()
    }
    var dedupeNotice by mutableStateOf<DedupeNotice?>(null); private set
    private var dedupeClear: Job? = null

    suspend fun dedupeReplies(messageId: String? = null) {
        val api = liveApi
        if ((draftId != null && thread == null) || api == null) {
            updateDedupeNotice(DedupeNotice.None)
            return
        }
        if (isGenerating) return
        updateDedupeNotice(DedupeNotice.Running)
        try {
            val r = api.dedupeReplies(threadId, messageId)
            if (r.removed > 0) {
                updateDedupeNotice(DedupeNotice.Removed(r.removed))
                fetch()
            } else {
                updateDedupeNotice(DedupeNotice.None)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            updateDedupeNotice(DedupeNotice.Failed(me.yetone.alma.support.ErrorText.of(e, "Couldn't remove duplicate replies")))
        }
    }

    /** The conversation this one's replies can be sent to: the routine's,
     *  when this is one of its runs (RoutinePostBack.kt). */
    val postBackTarget: String? get() = thread?.cronFor
    val postBackName: String? get() = postBackTarget?.let { app.postBackName(it) }
    var postBackNotice by mutableStateOf<PostBackNotice?>(null); private set
    private var postBackClear: Job? = null

    suspend fun postBack(messageId: String) {
        val api = liveApi ?: return
        if (postBackNotice == PostBackNotice.Sending) return
        Haptics.impact(Haptics.Impact.Light)
        updatePostBackNotice(PostBackNotice.Sending)
        try {
            val to = api.postBack(messageId)
            updatePostBackNotice(PostBackNotice.Sent(to, app.postBackName(to)))
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            updatePostBackNotice(PostBackNotice.Failed(me.yetone.alma.support.ErrorText.of(e, "Couldn't send the reply")))
        }
    }

    private fun updatePostBackNotice(n: PostBackNotice) {
        postBackNotice = n
        postBackClear?.cancel()
        if (n == PostBackNotice.Sending) return
        postBackClear = app.scope.launch {
            delay(5000)
            postBackNotice = null
        }
    }

    private fun updateDedupeNotice(n: DedupeNotice?) {
        dedupeNotice = n
        dedupeClear?.cancel()
        if (n == null || n == DedupeNotice.Running) return
        dedupeClear = app.scope.launch {
            delay(4000)
            dedupeNotice = null
        }
    }

    /**
     * The strip waits on a one-shot `context_compacted`; a socket that was down
     * when it fired never delivers it. A divider that was not there when the
     * compaction began means it finished.
     */
    private fun healCompaction() {
        if (compaction != Compaction.Running) return
        val done = CompactionHeal.finishedBy(compactionBaseline, messages) ?: return
        Log.chat.info("compaction $threadId: divider ${done.id} arrived without context_compacted; clearing")
        updateCompaction(Compaction.Done(CompactionHeal.savedTokens(done)))
    }

    /** This page opened on a chat already compacting: the start event went by before it. */
    fun joinCompaction() {
        if (compaction == null) updateCompaction(Compaction.Running)
    }

    /** The server's connect-time `generating_snapshot`, which lists the threads still generating / compacting. */
    fun applyGeneratingSnapshot(data: JsonValue) {
        data["ids"]?.array?.let { ids ->
            val on = ids.any { it.string == threadId }
            if (on) {
                setGeneratingLive(true)
                replacing(Redo.replaced(threadId, data))
            } else if (isGenerating) {
                if (ownSendInFlight) {
                    Log.chat.info("snapshot says $threadId idle; keeping generating for a send in flight")
                } else {
                    Log.chat.info("snapshot says $threadId idle; ending the turn missed while the link was down")
                    endTurnFromSync()
                }
            } else {
                retryStatus = null
            }
        }
        val compacting = CompactionHeal.snapshotSaysCompacting(data, threadId) ?: return
        if (compacting) {
            if (compaction != Compaction.Running) updateCompaction(Compaction.Running)
        } else if (compaction == Compaction.Running) {
            Log.chat.info("compaction $threadId: snapshot says idle; clearing")
            updateCompaction(null)
        }
    }

    /** The computer says which message the running turn replaces; null says
     *  nothing new (the end of the turn is what ends it). */
    private fun replacing(id: String?) {
        if (id.isNullOrEmpty() || redo?.id == id) return
        redo = Redo(id).holding(messages)
    }

    private val ownSendInFlight: Boolean get() = unacked.isNotEmpty() || retriesOut > 0
    private var generatingChangedAt: Instant? = null
    private var optimisticSeq = 0L

    private fun endTurnFromSync() {
        flushPendingDeltas()
        val hadHoles = earlyDeltas.isNotEmpty() || accumulators.values.any { it.hasGap }
        setGeneratingLive(false)
        retryStatus = null
        for (id in accumulators.keys.toList()) finalizeStreaming(id)
        earlyDeltas.clear()
        gapResyncJob?.cancel()
        gapResyncJob = null
        gapResync.resetAll()
        scheduleCacheSave()
        if (hadHoles) resync()
        drainQueue()
    }

    fun load() {
        loadJob?.cancel()
        gapIds = emptySet()
        loadJob = app.scope.launch { fetch() }
    }

    /** The page, the link or the app came back and the chat is not loaded
     *  yet. A load already on its way is kept: starting it over threw away
     *  the half-read page each time, and on a slow relay the link coming
     *  back, the app resuming and the page re-attaching restarted the same
     *  first load two or three times in a row, so it never finished and
     *  the page spun (Discord: tangcuyu). */
    fun ensureLoaded() {
        when (LoadPolicy.onAsk(loadJob?.isActive == true)) {
            LoadPolicy.Action.Start -> load()
            else -> Log.chat.info("fetch $threadId: one already on its way; keeping it")
        }
    }

    /** A loaded chat catching up. One already on its way is not thrown
     *  away and started over (a flapping link did that for every open chat
     *  on every reconnect, each time paying for a half-read page): one more
     *  follows it instead. A first load on its way is kept too, with no
     *  second one after it (see [LoadPolicy.onResync]). */
    fun resync() {
        when (LoadPolicy.onResync(loaded, loadJob?.isActive == true)) {
            LoadPolicy.Action.Start -> return load()
            LoadPolicy.Action.Keep -> {
                Log.chat.info("fetch $threadId: first load already on its way; keeping it")
                return
            }
            LoadPolicy.Action.FollowUp -> Unit
        }
        if (resyncQueued) return
        resyncQueued = true
        val running = loadJob
        app.scope.launch {
            running?.join()
            resyncQueued = false
            if (loadJob === running || loadJob?.isActive != true) load()
        }
    }
    private var resyncQueued = false

    private fun gapResyncNow(ids: Set<String>) {
        gapResyncJob?.cancel()
        gapResyncJob = null
        gapIds = ids
        loadJob = app.scope.launch { fetch(tail = GAP_TAIL) }
    }

    private fun scheduleGapResync(id: String) {
        val acc = accumulators[id]
        val immediateGap = acc != null && acc.isStalled
        val immediateEarly = (earlyDeltas[id]?.size ?: 0) >= EARLY_DELTAS_FETCH
        if ((immediateGap || immediateEarly) && loadJob?.isActive != true && gapResync.due(id)) {
            val targets = if (immediateGap) accumulators.filterValues { it.hasGap }.keys else setOf(id)
            Log.chat.info("delta gap for …${id.takeLast(6)}: resync (#${gapResync.count(id)})")
            gapResyncNow(targets)
            return
        }
        if (gapResyncJob?.isActive == true) return
        gapResyncJob = app.scope.launch {
            delay(GapResync.DEBOUNCE_MS)
            gapResyncJob = null
            if (loadJob?.isActive == true) return@launch
            val stalledIds = accumulators.filterValues { it.hasGap }.keys
            val orphanIds = earlyDeltas.filterValues { it.isNotEmpty() }.keys
            val all = stalledIds + orphanIds
            val target = all.firstOrNull { gapResync.due(it) } ?: return@launch
            Log.chat.info("delta gap timer for …${target.takeLast(6)}: resync (#${gapResync.count(target)})")
            gapResyncNow(all)
        }
    }

    /** No page holds this model any more: a first load still in flight is
     *  for nobody (the next visit builds a fresh model), so stop paying for
     *  it. A loaded model's refetch is left to finish. */
    fun abandon() {
        if (!loaded) loadJob?.cancel()
    }

    /** The phone switched to another computer: this model is done. What
     *  was on its way to this one (sent and not yet acknowledged, or failed
     *  and waiting for Retry) is held in this computer's outbox, which sends
     *  it when the computer is back on screen (`restoreOutbox`). */
    fun detach() {
        flushPendingDeltas()
        loadJob?.cancel()
        for (j in ackWatches.values) j.cancel()
        ackWatches.clear()
        val waiting = unacked.values.toList() + listOfNotNull(pendingSend)
        // A draft never created on the computer has no thread to send into.
        if (draftId == null || thread != null) {
            for (p in waiting) SendOutbox.hold(pairingId, threadId, p.optimisticId, p.text, p.voice)
        }
        unacked.clear()
        pendingSend = null
    }

    val needsLoad: Boolean get() = draftId == null && (!loaded || loadError != null)

    /** Kept warm with no page on it when the link came back: what the
     *  socket missed is fetched when a page holds it again. */
    var stale = false

    private suspend fun fetch(tail: Int? = null, attempt: Int = 0) {
        val api = liveApi
        if (api == null) {
            Log.chat.error("fetch $threadId skipped: no api")
            return
        }
        val ticket = ledger.beginFetch()
        val requestedAt = ticket.requestedAt
        try {
            // Held rows stay (see withHeldPrefix): a refetch needs only the
            // end of the path, not the whole first page again.
            val held = loaded && messages.isNotEmpty()
            val page = api.threadPage(threadId, tail = if (!held) TAIL_PAGE else tail ?: RESYNC_TAIL)
            flushPendingDeltas()
            val t = page.thread
            val w = ledger.withHeldPrefix(if (loaded) messages else emptyList(), page.messages, page.offset, t.activePath, requestedAt)
            val snapshot = w.snapshot
            val earlier = w.earlier
            // Reconciled against the live list even on the first load: rows
            // the socket wrote while this was in flight are newer than it.
            val r = ledger.applyFetch(ticket, messages, snapshot, t.activePath, activePath)
            if (r == null) {
                Log.chat.info("fetch $threadId #${ticket.seq} dropped: a newer fetch already applied (${secs(requestedAt)})")
                return
            }
            // Asked for before the computer had the switch as it stands.
            val flipped = sideFlippedAt
            val now = side
            thread = if (now != null && flipped != null && requestedAt.isBefore(flipped)) t.withMetadata("side", now.record.json) else t
            val serverGenerating = t.isGenerating || threadId in app.generatingIds
            val genChanged = generatingChangedAt
            if (genChanged == null || !genChanged.isAfter(requestedAt)) {
                if (serverGenerating || !ownSendInFlight) {
                    setGeneratingLive(serverGenerating, recordChange = false)
                }
            }
            messages = r.messages
            earlierCount = earlier
            takeServerPath(t.activePath, r.activePath)
            val rawById = snapshot.associateBy { it.id }
            // Rows streaming in whose message_added was missed: the fetch
            // brought them, with the deltas buffered for them behind.
            for (id in earlyDeltas.keys.toList()) {
                if (accumulators.containsKey(id)) continue
                val row = r.messages.firstOrNull { it.id == id } ?: continue
                val source = rawById[id] ?: row
                val acc = DeltaAccumulator(source)
                acc.adopt(earlyDeltas.remove(id) ?: emptyList(), source)
                accumulators[id] = acc
                replace(acc.message)
                if (acc.hasGap) scheduleGapResync(id) else gapResync.reset(id)
            }
            // A stream written after the request is ahead of this snapshot.
            val gap = gapIds
            gapIds = emptySet()
            for (m in r.messages) {
                val acc = accumulators[m.id] ?: continue
                // The ledger keeps the live row for a message still streaming,
                // so reconciling with it could never fill the gap: the loop
                // refetched every 3s for the rest of the turn. The gap's
                // fix is the server's copy (preferring watermarked overlays).
                val raw = rawById[m.id]
                val wm = raw?.let { DeltaAccumulator.watermarkOf(it) }
                val hasWatermark = wm != null && (wm.epoch != null || wm.hasSeq)
                val useRaw = raw != null && (m.id in gap || acc.hasGap || hasWatermark)
                if (useRaw) {
                    acc.reconcile(raw!!, authoritative = true)
                } else {
                    acc.reconcile(m, authoritative = ledger.snapshotIsCurrent(m.id, requestedAt))
                }
                replace(acc.message)
                if (acc.hasGap) scheduleGapResync(m.id) else gapResync.reset(m.id)
            }
            healCompaction()
            Log.chat.info("fetch $threadId ok: snapshot=${snapshot.size} merged=${r.messages.size} wasLoaded=$loaded title=${t.title} ${page.bytes / 1024}KB ${secs(requestedAt)}")
            val firstLoad = !loaded
            loaded = true
            fromCache = false
            loadError = null
            stale = false
            saveCache()
            scheduleToolGroupSummaries()
            if (firstLoad) restoreOutbox(snapshot)
            settleUnacked(snapshot, requestedAt)
        } catch (e: CancellationException) {
            Log.chat.info("fetch $threadId cancelled after ${secs(requestedAt)}")
            throw e
        } catch (e: Throwable) {
            Log.chat.error("fetch $threadId failed: ${e.message}")
            if (e is ApiError && e.status == 404) {
                // Gone on the computer: so is the copy.
                cache?.remove(threadId)
                if (fromCache && !hasPendingWork) {
                    fromCache = false
                    messages = emptyList()
                }
            }
            // A first load caught by a dropped tunnel (the phone just woke,
            // the network moved) asks again once the tunnel has redialed,
            // instead of leaving "Couldn't load" until Retry is tapped.
            if (!loaded && isTunnelDrop(e) && attempt < firstLoadRetryDelays.size) {
                Log.chat.info("fetch $threadId: tunnel dropped; asking again in ${firstLoadRetryDelays[attempt]}ms")
                delay(firstLoadRetryDelays[attempt])
                return fetch(tail, attempt + 1)
            }
            if (!loaded) loadError = me.yetone.alma.support.ErrorText.of(e, "Couldn't load")
        }
    }

    /** Asks the computer for every message sent on the path while part of
     *  it is not held: on opening, and again when a new one comes in. */
    suspend fun fetchTurns() {
        val api = liveApi ?: return
        if (earlierCount <= 0) return
        val key = messages.lastOrNull { it.role == MessageRole.User }?.id ?: ""
        if (key == turnsKey) return
        try {
            allTurns = api.threadTurns(threadId)
            turnsKey = key
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            Log.chat.error("turns $threadId failed: ${e.message}")
        }
    }

    /** An older message brought into the list a page at a time (at most
     *  [pages]), then gone to: a rail mark further back than the pages
     *  held. False when it isn't there (another branch, too far back). */
    suspend fun reveal(messageId: String, pages: Int = 40, flash: Boolean = true): Boolean {
        var left = pages
        while (!isListed(messageId) && earlierCount > 0 && left > 0) {
            if (loadingEarlier) {
                delay(150)
                continue
            }
            left--
            loadEarlier()
        }
        if (!isListed(messageId)) return false
        jump(messageId, flash)
        return true
    }

    /** Fetch the page before the first message held and put it above.
     *  Adding only: nothing held changes. */
    suspend fun loadEarlier(): Int {
        val api = liveApi ?: return 0
        val anchor = messages.firstOrNull()?.id ?: return 0
        if (earlierCount <= 0 || loadingEarlier) return 0
        loadingEarlier = true
        try {
            val page = api.threadPage(threadId, before = anchor, limit = EARLIER_PAGE)
            // The list changed under the request: the reader asks again.
            val offset = page.offset
            if (messages.firstOrNull()?.id != anchor || offset == null) return 0
            val held = messages.mapTo(HashSet()) { it.id }
            val add = page.messages.filter { it.id !in held && !ledger.isTombstoned(it.id) }
            messages = add + messages
            earlierCount = offset
            scheduleToolGroupSummaries()
            Log.chat.info("earlier $threadId: +${add.size}, $offset still on the computer")
            return add.size
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            Log.chat.error("earlier $threadId failed: ${e.message}")
            // The anchor left the path (a retry or an edit): the tail again.
            if (e is ApiError && e.status == 409) resync()
            return 0
        } finally {
            loadingEarlier = false
        }
    }

    private fun mergeLive(m: ChatMessage) {
        val list = messages.toMutableList()
        val before = list.size
        ledger.merge(m, list)
        // A row new to the list comes at the end, as on iOS, unless the
        // active path puts it before rows already shown; those never move.
        messages = if (list.size != before + 1 || !pathKnown) list else ThreadLedger.placedByPath(list, activePath)
    }

    // Sending

    /** [sentOn]: where and when its frame was written (unacknowledged
     *  sends); [checks]: snapshots since that lacked it, the link up throughout. */
    private data class PendingSend(
        val optimisticId: String, val text: String, val files: List<FileAttachment>, val attempt: Int = 0,
        val replyTo: ReplyTo? = null, val voice: VoiceSend? = null, val sentOn: SentOn? = null, val checks: Int = 0,
    )
    private class SentOn(val socket: ThreadSocket, val session: Long, val atMs: Long)
    // State: the unsent bubble dims when it is set.
    private var pendingSend by mutableStateOf<PendingSend?>(null)
    private val unacked = HashMap<String, PendingSend>()
    private val ackWatches = HashMap<String, Job>()

    val hasPendingWork: Boolean get() = isGenerating || hasUnsent

    /** The newest message didn't get away and waits to be sent again. */
    val sendFailed: Boolean get() = pendingSend != null

    /** A message of the user's the computer has not said it has. */
    val hasUnsent: Boolean get() = unacked.isNotEmpty() || pendingSend != null

    /** Send [text]; with [voice] it is a voice message whose words are [text]
     *  (personal chat hold-to-talk): the audio is uploaded first and rides in
     *  `userMessageMetadata.voice`. [resendOf]: the optimistic id of the
     *  bubble this sends again. A resend keeps it, so the Mac, which takes a
     *  send once per id, drops a copy it already has instead of running it
     *  again (Discord: pseudoyu). */
    suspend fun send(text: String, files: List<FileAttachment>, attempt: Int = 0, replyTo: ReplyTo? = null, voice: VoiceSend? = null, resendOf: String? = null) =
        asking { sendNow(text, files, attempt, replyTo, voice, resendOf) }

    private suspend fun sendNow(text: String, files: List<FileAttachment>, attempt: Int, replyTo: ReplyTo?, voice: VoiceSend?, resendOf: String?) {
        val t0 = Instant.now()
        val replacing = editing?.id
        // An edit changes the words only.
        var voice = if (replacing == null) voice else null
        // An edit keeps the reply the original message carried.
        val replyTo = if (replacing == null) replyTo else replyTo ?: editing?.replyTo
        editing = null
        val optimisticId = if (replacing == null) resendOf ?: "optimistic-${System.currentTimeMillis()}-${++optimisticSeq}" else null
        // Not a steer in a bot room: its members think at once, there is no
        // one turn to join, and every one of them reads the message.
        val roomBusy = isGenerating && app.bots.room(threadId) != null
        val steer = isGenerating && replacing == null && !roomBusy
        // A new turn: whatever held the queue was about the one before.
        if (!steer) holdQueue = false
        if (optimisticId != null) {
            mergeLive(ChatMessage.optimistic(optimisticId, threadId, text, files, replyTo, voice?.let { if (java.io.File(it.localPath).exists()) it.local else it.server }))
            // In the same turn the row goes in, so it is never drawn before
            // the flying words hide it. Keyed by the send key it keeps when
            // the server's copy replaces it (postmortem/364).
            flight.claim(optimisticId, text)
            // On disk from this moment, not only once the chat row exists and
            // the photos are up: on a weak network those can take long enough
            // for the app to be closed or killed, and the words lived only in
            // memory (Discord: pancras.lu.xox). The entry follows the chat to
            // its id once a draft is created.
            SendOutbox.put(pairingId, threadId, optimisticId, text, voice = voice)
        } else flight.land()
        stoppedUnprocessedSteerCount = 0
        setGeneratingLive(true)
        // An edit: what followed the message it changes is about to go.
        if (replacing != null) redo = Redo(replacing, after = true).holding(messages)
        lastError = null
        pendingSend = null
        sendTick += 1
        Log.chat.info("send: optimistic ${optimisticId ?: "none (edit)"} messages=${messages.size}")
        fun fail(reason: String) {
            pendingSend = optimisticId?.let { PendingSend(it, text, files, attempt, replyTo, voice) }
            // An edit has no bubble of its own: its words go back into the
            // field, still as the edit, instead of being gone.
            if (replacing != null) {
                redo = null
                if (editing == null) editing = EditTarget(replacing, text, replyTo)
            }
            if (!steer && !roomBusy) setGeneratingLive(false)
            lastError = reason
        }
        if (!ensureCreated()) {
            Log.chat.error("send: thread creation failed after ${secs(t0)}: ${lastError ?: ""}")
            fail(lastError ?: "Couldn't create the chat")
            return
        }
        Log.chat.info("send: thread ready after ${secs(t0)}")
        val sent = try {
            uploadInlineImages(files)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            Log.chat.error("send: image upload failed after ${secs(t0)}: ${e.message}")
            fail("Couldn't send the photo to your computer: ${e.message}")
            return
        }
        if (voice != null && voice.url == null) {
            voice = try {
                uploadVoice(voice)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Log.chat.error("send: voice upload failed after ${secs(t0)}: ${e.message}")
                fail("Couldn't send the voice message to your computer: ${e.message}")
                return
            }
            // Going as words alone: the bubble must not show audio the computer won't have.
            if (voice == null && optimisticId != null && messages.any { it.id == optimisticId && it.isOptimistic }) {
                mergeLive(ChatMessage.optimistic(optimisticId, threadId, text, files, replyTo))
            }
        }
        if (optimisticId != null) SendOutbox.put(pairingId, threadId, optimisticId, text, voice = voice)
        val socket = liveSocket
        if (socket == null) {
            Log.chat.error("send: no thread socket")
            fail(RelayError.NotConnected().message ?: "Not connected")
            return
        }
        val limits = sideTurn()
        val model = ownModel ?: app.selectedModel
        val info = app.models.firstOrNull { it.id == model }
        val effort = if (info?.reasoning == true) ownEffort ?: app.reasoningEffort else null
        val fast = if (info?.fast == true) ownSpeed?.isFast ?: app.fastMode else null
        try {
            val session = socket.generate(ThreadSocket.GenerateRequest(threadId, model, text, sent, optimisticId, null, replacing, effort, steer, replyTo, voice?.server, fastMode = fast, side = limits))
            Log.chat.info("send: ${if (steer) "steer_generation" else "generate_response"} sent after ${secs(t0)}${if (voice?.server != null) " with voice" else ""}")
            if (optimisticId != null) {
                unacked[optimisticId] = PendingSend(optimisticId, text, sent, attempt, replyTo, voice, SentOn(socket, session, System.currentTimeMillis()))
                watchAck(optimisticId)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            Log.chat.error("send: failed after ${secs(t0)}: ${e.message}")
            fail(me.yetone.alma.support.ErrorText.of(e, "Couldn't send"))
        }
    }

    private suspend fun uploadInlineImages(files: List<FileAttachment>): List<FileAttachment> {
        if (files.none { it.dataURL.startsWith("data:image/") }) return files
        val api = liveApi ?: throw RelayError.NotConnected()
        val out = files.toMutableList()
        for ((i, f) in files.withIndex()) {
            if (!f.dataURL.startsWith("data:image/")) continue
            val data = api.imageData(f.dataURL)
            val t0 = Instant.now()
            var attempt = 0
            while (true) {
                try {
                    val uploaded = api.uploadImage(data, f.mediaType)
                    out[i] = f.copy(dataURL = uploaded.url)
                    Log.chat.info("send: uploaded ${f.filename} ${data.size}B in ${secs(t0)}")
                } catch (e: ApiError) {
                    if (e.status != 404) throw e
                    Log.chat.error("send: Mac has no upload endpoint; sending ${f.filename} inline")
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    if (attempt < uploadRetryDelays.size && isTunnelDrop(e)) {
                        Log.chat.error("send: upload of ${f.filename} hit a dropped tunnel (${e.message}); retrying")
                        delay(uploadRetryDelays[attempt])
                        attempt += 1
                        continue
                    }
                    throw e
                }
                break
            }
        }
        return out
    }

    /**
     * Upload a voice message's recording. Returns it with the server's url;
     * null when it is to go as words alone: the Mac is an older Alma (404)
     * or the recording is gone from the phone.
     */
    private suspend fun uploadVoice(v: VoiceSend): VoiceSend? {
        val api = liveApi ?: throw RelayError.NotConnected()
        val file = java.io.File(v.localPath)
        val data = withContext(Dispatchers.IO) { if (file.exists()) file.readBytes() else null }
        if (data == null || data.isEmpty()) {
            Log.chat.error("send: voice recording ${file.name} is gone; sending the words")
            return null
        }
        val t0 = Instant.now()
        var attempt = 0
        while (true) {
            try {
                val up = api.uploadVoiceNote(data, v.mediaType)
                Log.chat.info("send: uploaded voice ${data.size}B in ${secs(t0)}")
                // The capsule this phone plays for that url is the file it already has.
                VoicePlayback.seed(up.url, file)
                return v.copy(url = up.url, mediaType = up.mediaType.takeIf { it.startsWith("audio/") } ?: v.mediaType)
            } catch (e: ApiError) {
                if (e.status != 404) throw e
                Log.chat.error("send: Mac has no voice-notes endpoint; sending the words")
                return null
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                if (attempt < uploadRetryDelays.size && isTunnelDrop(e)) {
                    Log.chat.error("send: voice upload hit a dropped tunnel (${e.message}); retrying")
                    delay(uploadRetryDelays[attempt])
                    attempt += 1
                    continue
                }
                throw e
            }
        }
    }

    private fun acknowledge(optimisticId: String) {
        SendOutbox.remove(pairingId, threadId, optimisticId)
        if (unacked.remove(optimisticId) == null) return
        ackWatches.remove(optimisticId)?.cancel()
        Log.chat.info("send acknowledged $optimisticId")
    }

    private fun watchAck(optimisticId: String, afterMs: Long = SendSettle.WATCH_MS) {
        ackWatches[optimisticId]?.cancel()
        ackWatches[optimisticId] = app.scope.launch {
            delay(afterMs)
            if (unacked[optimisticId] == null) return@launch
            Log.chat.error("send $optimisticId unacknowledged after ${afterMs}ms; verifying")
            fetch()
        }
    }

    private suspend fun restoreOutbox(snapshot: List<ChatMessage>) {
        val landed = snapshot.mapNotNull { it.metadata.optimisticId }.toSet()
        for (e in SendOutbox.entries(pairingId, threadId)) {
            if (e.id in landed) { SendOutbox.remove(pairingId, threadId, e.id); continue }
            if (unacked[e.id] != null || pendingSend?.optimisticId == e.id || messages.any { it.id == e.id }) continue
            if (e.held) {
                // Left behind by a switch, not failed: it goes now.
                Log.chat.info("send ${e.id} held by a switch; sending to its computer")
                SendOutbox.remove(pairingId, threadId, e.id)
                send(e.text, emptyList(), voice = e.voice)
                continue
            }
            Log.chat.error("send ${e.id} restored from the outbox: never reached the Mac")
            mergeLive(ChatMessage.optimistic(e.id, threadId, e.text, emptyList(), voice = e.voice?.let { if (java.io.File(it.localPath).exists()) it.local else it.server }))
            pendingSend = PendingSend(e.id, e.text, emptyList(), MAX_AUTO_RESENDS, voice = e.voice)
            lastError = "Your message didn't reach your computer."
        }
    }

    /** After a snapshot: a pending send the Mac does not have is sent again
     *  only when the snapshot proves it lost ([SendSettle]). A snapshot
     *  requested before the Mac could have stored it proves nothing, nor
     *  does one while the link the frame went out on is still up. Resending
     *  on those sent one message twice right after the app came back to the
     *  foreground: the resync the reconnect started was answered without
     *  the row the Mac was still storing, and the copy reached the Mac 2 s
     *  after the first (Discord: pseudoyu). */
    private suspend fun settleUnacked(snapshot: List<ChatMessage>, requestedAt: Instant) {
        if (unacked.isEmpty()) return
        val landed = snapshot.mapNotNull { it.metadata.optimisticId }.toSet()
        for (id in unacked.keys.toList()) {
            val p = unacked[id] ?: continue
            if (id in landed || messages.none { it.id == id && it.isOptimistic }) { acknowledge(id); continue }
            val on = p.sentOn
            val socket = liveSocket
            val linkUp = on != null && socket != null && socket === on.socket && socket.carries(on.session)
            when (val d = SendSettle.decide(on?.atMs ?: 0L, requestedAt.toEpochMilli(), System.currentTimeMillis(), linkUp, p.checks)) {
                SendSettle.Keep -> continue
                is SendSettle.Recheck -> {
                    if (linkUp) unacked[id]?.let { unacked[id] = it.copy(checks = it.checks + 1) }
                    Log.chat.info("send $id not in a snapshot (${if (linkUp) "its link outlived it" else "too early to prove it lost"}); checking again in ${d.afterMs}ms")
                    watchAck(id, d.afterMs)
                    continue
                }
                SendSettle.StopWatching -> {
                    Log.chat.info("send $id went out on a link that stayed up; waiting for its echo")
                    ackWatches.remove(id)?.cancel()
                    continue
                }
                SendSettle.Resend -> {}
            }
            // The echo may have come while the link was asked.
            if (unacked[id] == null) continue
            unacked.remove(id)
            ackWatches.remove(id)?.cancel()
            if (p.attempt >= MAX_AUTO_RESENDS) {
                Log.chat.error("send $id never reached the Mac after ${p.attempt} resends; waiting for Retry")
                pendingSend = p
                setGeneratingLive(false)
                lastError = "Your message didn't reach your computer."
                continue
            }
            Log.chat.error("send $id never reached the Mac; resending")
            messages = messages.filter { it.id != id }
            SendOutbox.remove(pairingId, threadId, id)
            send(p.text, p.files, p.attempt + 1, p.replyTo, p.voice, resendOf = id)
        }
    }

    suspend fun retry(assistantMessageId: String) = replyAgain(assistantMessageId)

    /** Asks the computer for a reply again: in place of [id], or a new one to
     *  the message the chat ends on. A request that can't go says so, and the
     *  reply it was to replace is back. On the app's scope: the row it was
     *  pressed on leaves the screen at the press, and took a request still on
     *  its way out with it. */
    private suspend fun replyAgain(id: String?) = app.scope.launch {
        stoppedUnprocessedSteerCount = 0
        val was = isGenerating
        setGeneratingLive(true)
        if (id != null) redo = Redo(id).holding(messages)
        lastError = null
        retriesOut += 1
        try {
            asking {
                val limits = sideTurn()
                val socket = liveSocket ?: throw RelayError.NotConnected()
                socket.generate(ThreadSocket.GenerateRequest(threadId, ownModel ?: app.selectedModel, null, retryOfMessageId = id, regenerate = id == null, side = limits))
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            Log.chat.error("retry $threadId failed: ${e.message}")
            redo = null
            if (!was) setGeneratingLive(false)
            failedRetry = id
            lastError = me.yetone.alma.support.ErrorText.of(e, "Couldn't send")
        } finally {
            retriesOut -= 1
        }
    }.join()

    /** A new chat from this one up to [messageId], opened over this one so
     *  Back returns here, as desktop's Branch does (Discord: Taichi94). */
    /** Runs on the app's scope, not the row's: a row scrolled away or
     *  recomposed cancelled it after the server had made the chat, so
     *  nothing opened and a second tap made a second copy. One at a time
     *  (Discord: Taichi94). */
    fun branch(messageId: String) {
        if (branching) return
        val api = liveApi ?: return
        branching = true
        app.scope.launch {
            try {
                val t = api.branchThread(threadId, messageId)
                Haptics.impact(Haptics.Impact.Light)
                app.open(t.id, push = true)
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                lastError = e.message
            } finally {
                branching = false
            }
        }
    }

    /** A Branch on its way: the menu's item waits for it. */
    var branching by mutableStateOf(false); private set

    suspend fun retryAfterUser(id: String) {
        val i = messages.indexOfFirst { it.id == id }
        if (i < 0) return
        val next = messages.drop(i + 1).firstOrNull { it.role == MessageRole.Assistant && !it.isOptimistic }
        if (next != null) retry(next.id) else retryLast()
    }

    /** The bubble of a send that never reached the computer and waits for
     *  Retry; Edit and Delete also apply to it. */
    val unsentId: String? get() = pendingSend?.optimisticId

    /** What an unsent message's Edit hands back to the composer. [token]
     *  lets the same words come back twice. */
    data class Refill(val text: String, val files: List<FileAttachment>, val token: Int)
    var refill by mutableStateOf<Refill?>(null); private set

    /** The unsent message goes back into the composer, to change before
     *  sending it again; its bubble goes. A spoken one comes back as words. */
    fun editUnsent() {
        val p = pendingSend ?: return
        discardUnsent()
        replySelection = replySelection.restore(p.replyTo)
        refill = Refill(p.text, p.files, (refill?.token ?: 0) + 1)
    }

    /** Drop the unsent message. It never reached the computer, so there is
     *  nothing to delete there: the bubble and the outbox copy go. */
    fun discardUnsent() {
        val p = pendingSend ?: return
        pendingSend = null
        lastError = null
        ledger.addTombstone(p.optimisticId)
        messages = messages.filter { it.id != p.optimisticId }
        SendOutbox.remove(pairingId, threadId, p.optimisticId)
    }

    suspend fun retryLast() {
        stoppedUnprocessedSteerCount = 0
        lastError = null
        val p = pendingSend
        if (p != null) {
            pendingSend = null
            messages = messages.filter { it.id != p.optimisticId }
            SendOutbox.remove(pairingId, threadId, p.optimisticId)
            send(p.text, p.files, replyTo = p.replyTo, voice = p.voice, resendOf = p.optimisticId)
            return
        }
        if (draftId != null && thread == null) { ensureCreated(); return }
        failedRetry?.let { id -> if (messages.any { it.id == id }) return retry(id) }
        val last = messages.lastOrNull { !it.isOptimistic && (it.role == MessageRole.User || it.role == MessageRole.Assistant) }
        // A turn that failed before writing its reply leaves the thread on
        // the user's message. Retrying "the last assistant" then retried the
        // reply before it: the computer cut the history back to that older
        // turn (DeepSeek refused it, "reasoning_text … must be passed back"),
        // and a success would have replaced that reply and taken the user's
        // message off the path. Reply to the user's message instead.
        when (last?.role) {
            MessageRole.User -> regenerateFromEnd()
            MessageRole.Assistant -> last?.let { retry(it.id) }
            else -> {}
        }
    }

    /** A new reply to the user message the thread ends on. */
    suspend fun regenerateFromEnd() = replyAgain(null)

    fun dismissStoppedSteerNotice() {
        stoppedUnprocessedSteerCount = 0
    }

    // Versions

    fun beginEdit(m: ChatMessage) {
        replySelection = replySelection.cancel()
        editing = EditTarget(m.id, m.plainText, m.metadata.replyTo)
    }
    fun cancelEdit() { editing = null }

    // Replies

    /** Reply to `m`, whose visible text is `text`. Not while an edit is in
     *  the field: the edit owns it (and keeps its own reply). */
    fun beginReply(m: ChatMessage, text: String) {
        replySelection = replySelection.begin(m, text, isEditing = editing != null)
    }

    /** Quote a passage of another chat: what a side chat is asked about. */
    fun beginQuote(from: ReplyTo) { replySelection = replySelection.begin(from, isEditing = editing != null) }

    fun cancelReply() { replySelection = replySelection.cancel() }

    // Deleting

    /** Delete one message, as the Mac's message menu does. Removed from the
     *  list only once the Mac has it gone: a tombstone then keeps a stale
     *  snapshot from bringing it back (the `message_deleted` broadcast that
     *  follows finds it already removed). Returns why it failed, for the
     *  row to say. */
    suspend fun delete(m: ChatMessage): String? {
        if (m.isOptimistic) return null
        val api = liveApi ?: return RelayError.NotConnected().message
        try {
            api.deleteMessage(m.id)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            return e.message ?: "The message couldn't be deleted."
        }
        ledger.addTombstone(m.id)
        dirtyStreamingIds.remove(m.id)
        messages = messages.filter { it.id != m.id }
        accumulators.remove(m.id)
        replySelection = replySelection.clearIfMatches(m.id)
        if (editing?.id == m.id) editing = null
        return null
    }

    /** The reply for the message being sent now, cleared from the composer. */
    fun takeReply(): ReplyTo? = replySelection.replying.also { replySelection = replySelection.cancel() }

    /** Whether the message a quote points at is in the list (else the quote
     *  is inert: compacted away, on another branch, or not loaded). */
    fun isListed(messageId: String): Boolean = messages.any { it.id == messageId }

    fun jump(messageId: String, flash: Boolean = true) {
        if (!isListed(messageId)) return
        jumpRequest = JumpRequest(messageId, (jumpRequest?.token ?: 0) + 1, flash)
    }

    // Reactions

    /** Put an emoji on a message, or take it back off. The list changes here
     *  first; the Mac's answer (and its message_updated to every client)
     *  settles it, and a failure puts the old list back. */
    suspend fun toggleReaction(messageId: String, emoji: String) {
        val api = liveApi ?: return
        val current = messages.firstOrNull { it.id == messageId } ?: return
        val before = current.metadata.reactions
        val add = before.none { it.emoji == emoji }
        if (add && before.size >= MessageReaction.MAX_PER_MESSAGE) return
        val next = if (add) before + MessageReaction(emoji, Instant.now().toString()) else before.filter { it.emoji != emoji }
        setReactions(next, messageId)
        try {
            api.setReaction(messageId, emoji, add)?.let { setReactions(it.metadata.reactions, messageId) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            setReactions(before, messageId)
            lastError = e.message
        }
    }

    /** Create (accept) or dismiss the skill suggested under a reply. The Mac
     *  rewrites the message's extractedSkill and sends every client the row
     *  as message_updated; until then the answer shows here too. The
     *  error's text, or null once it is done. */
    suspend fun answerSkillSuggestion(messageId: String, accept: Boolean): String? {
        val api = liveApi ?: return "Not connected"
        try {
            api.answerSkillSuggestion(messageId, accept)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            return e.message ?: "Failed"
        }
        messages = messages.map { m ->
            val skill = m.metadata.raw["extractedSkill"]?.obj
            if (m.id != messageId || skill == null) m
            else m.copy(metadata = m.metadata.merge(JsonValue.of("extractedSkill" to JsonValue.Obj(skill + if (accept) ("suggested" to JsonValue.Bool(false)) else ("dismissed" to JsonValue.Bool(true))))))
        }
        return null
    }

    private fun setReactions(list: List<MessageReaction>, messageId: String) {
        messages = messages.map {
            if (it.id == messageId) it.copy(metadata = it.metadata.merge(JsonValue.of("reactions" to JsonValue.Arr(list.map { r -> r.json })))) else it
        }
    }

    suspend fun switchVersion(messageId: String, direction: String) {
        val api = liveApi ?: return
        try {
            api.switchVersion(messageId, direction).let { takeServerPath(it) }
            fetch()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            lastError = e.message
        }
    }

    fun part(toolCallId: String): Part? {
        for (m in messages.asReversed()) m.parts.firstOrNull { it.toolCallId == toolCallId }?.let { return it }
        return null
    }

    val subagentCalls: List<Part>
        get() {
            val list = messagesState
            if (!subagentCacheValid) {
                cachedSubagentCalls = list.flatMap { m -> m.parts.filter { SubagentCall.isSubagent(it) }.map { it.withThread(m.threadId) } }
                subagentCacheValid = true
            }
            return cachedSubagentCalls
        }

    private fun noteStreamActivity() {
        lastStreamActivityMs = System.currentTimeMillis()
    }

    private fun setGeneratingLive(on: Boolean, recordChange: Boolean = true) {
        val was = isGenerating
        isGenerating = on
        if (recordChange) generatingChangedAt = Instant.now()
        if (on) failedRetry = null else redo = null
        if (on && !was) {
            lastStreamActivityMs = System.currentTimeMillis()
            streamLivenessJob?.cancel()
            streamLivenessJob = app.scope.launch {
                while (isGenerating) {
                    delay(STREAM_STALL_MS)
                    if (!isGenerating) break
                    val silent = System.currentTimeMillis() - lastStreamActivityMs
                    if (silent >= STREAM_STALL_MS) {
                        lastStreamActivityMs = System.currentTimeMillis()
                        load()
                    }
                }
            }
        } else if (!on) {
            streamLivenessJob?.cancel()
            streamLivenessJob = null
            stopReconcileJob?.cancel()
            stopReconcileJob = null
        }
    }

    suspend fun stop() {
        val socket = liveSocket ?: return
        // A reply you stopped is not one to follow up on by itself: what
        // waits behind it stays until you send it.
        if (queued.isNotEmpty()) holdQueue = true
        if (sideAsking > 0) {
            sideStopped = true
            sideReading?.cancel()
            return
        }
        runCatching { socket.stopGeneration(threadId) }
        // Liveness: if the stop frame was lost or the server was already idle,
        // reconcile after 4s so the Stop spinner can never wedge permanently.
        stopReconcileJob?.cancel()
        stopReconcileJob = app.scope.launch {
            delay(STOP_RECONCILE_MS)
            if (isGenerating) load()
        }
    }

    // Queue

    /** A message held until the running reply ends (long press on Send),
     *  as on iOS (Discord: tangcuyu). */
    class QueuedSend(val text: String, val files: List<FileAttachment>) {
        val id: String = java.util.UUID.randomUUID().toString()
    }

    /** Messages waiting for the running reply to end, oldest first. Each
     *  goes out as its own turn once the one before it has finished. */
    var queued by mutableStateOf<List<QueuedSend>>(emptyList()); private set
    /** The reply was stopped by hand, or failed: the queue waits for the reader. */
    private var holdQueue = false

    fun enqueue(text: String, files: List<FileAttachment>) {
        if (!isGenerating) {
            app.scope.launch { send(text, files) }
            return
        }
        queued = queued + QueuedSend(text, files)
    }

    fun unqueue(id: String) {
        queued = queued.filter { it.id != id }
    }

    /** Out of the queue and sent now: into the running reply, if one is. */
    suspend fun sendQueued(id: String) {
        val q = queued.firstOrNull { it.id == id } ?: return
        queued = queued.filter { it.id != id }
        send(q.text, q.files)
    }

    /** The reply finished on its own: the next message in line goes out. */
    private fun drainQueue() {
        if (holdQueue) {
            holdQueue = false
            return
        }
        val next = queued.firstOrNull() ?: return
        app.scope.launch { sendQueued(next.id) }
    }

    // Events

    fun handle(e: ThreadEvent) {
        apply(e)
        healCompaction()
        trace(e)
    }

    private val deltaCounts = HashMap<String, Int>()

    private fun trace(e: ThreadEvent) {
        when (e.type) {
            "message_delta" -> {
                val id = e.data["messageId"]?.string ?: "?"
                val n = (deltaCounts[id] ?: 0) + 1
                deltaCounts[id] = n
                if (n == 1 || n % 200 == 0) {
                    Log.chat.info("delta #$n for …${id.takeLast(6)} known=${messages.any { it.id == id }} acc=${accumulators[id] != null} early=${earlyDeltas[id]?.size ?: 0} messages=${messages.size}")
                }
            }
            "message_added", "message_updated", "message_sync", "message_streaming" -> {
                val id = e.data["id"]?.string ?: "?"
                val role = e.data["message"]?.get("role")?.string ?: "?"
                val parts = e.data["message"]?.get("parts")?.array?.size ?: -1
                Log.chat.info("${e.type} $role …${id.takeLast(6)} parts=$parts known=${messages.any { it.id == id }} messages=${messages.size} generating=$isGenerating")
            }
            "thread_generating" -> Log.chat.info("thread_generating $isGenerating reason=${e.data["reason"]?.string ?: "-"} messages=${messages.size}")
            "generation_completed", "generation_error", "message_deleted", "message_rollback", "thread_messages_reloaded", "thread_updated", "thread_workspace_set", "title_generated" ->
                Log.chat.info("${e.type} messages=${messages.size}${if (e.type == "generation_error") " error=${lastError ?: ""}" else ""}")
        }
    }

    /** The running turn's output came in; see [MissedTurn]. */
    private fun noteTurnOutput() {
        if (!missedTurn.due(isGenerating)) return
        Log.chat.info("output for $threadId while it says idle; asking the computer")
        load()
    }

    private fun apply(e: ThreadEvent) {
        when (e.type) {
            "thread_generating" -> {
                val on = e.data["isGenerating"]?.bool ?: false
                val reason = e.data["reason"]?.string
                if (!on) flushPendingDeltas()
                setGeneratingLive(on)
                if (on) {
                    replacing(e.data["replacesMessageId"]?.string)
                    stoppedUnprocessedSteerCount = 0
                    if (retryStatus?.staysWhenStarting(e.data["model"]?.string) != true) retryStatus = null
                    noteStreamActivity()
                }
                if (!on && reason != "reset") {
                    val hadHoles = earlyDeltas.isNotEmpty() || accumulators.values.any { it.hasGap }
                    retryStatus = null
                    for (id in accumulators.keys.toList()) finalizeStreaming(id)
                    earlyDeltas.clear()
                    gapResyncJob?.cancel()
                    gapResyncJob = null
                    gapResync.resetAll()
                    turnEndTick += 1
                    scheduleCacheSave()
                    if (hadHoles) resync()
                    drainQueue()
                }
            }
            "generation_retry" -> {
                noteStreamActivity()
                when (val parsed = RetryStatus.parse(e.data)) {
                    is RetryStatus.Parsed.Set -> retryStatus = parsed.status
                    RetryStatus.Parsed.Clear -> retryStatus = null
                    null -> Unit
                }
            }
            "message_added" -> {
                flushPendingDeltas()
                noteStreamActivity()
                val m = ChatMessage.from(e.data)
                if (m == null) {
                    Log.chat.error("message_added without a usable payload: ${e.data.obj?.keys?.sorted()?.joinToString(",") ?: ""}")
                    return
                }
                if (m.role == MessageRole.Assistant && RetryStatus.hasOutputToClear(m.parts)) {
                    retryStatus = null
                }
                m.metadata.optimisticId?.let { acknowledge(it) }
                ledger.markLiveWrite(m.id)
                if (m.id !in activePath) activePath = activePath + m.id
                mergeLive(m)
                if (m.role == MessageRole.Assistant) {
                    val existingAcc = accumulators[m.id]
                    val acc = if (existingAcc != null) {
                        existingAcc.reconcile(m, authoritative = false)
                        earlyDeltas.remove(m.id)?.let { existingAcc.apply(it) }
                        existingAcc
                    } else {
                        DeltaAccumulator(m).also { a ->
                            earlyDeltas.remove(m.id)?.let { a.apply(it) }
                            accumulators[m.id] = a
                        }
                    }
                    replace(acc.message)
                    if (acc.hasGap) scheduleGapResync(m.id) else gapResync.reset(m.id)
                }
            }
            "message_delta" -> {
                noteStreamActivity()
                retryStatus = null
                val id = e.data["messageId"]?.string ?: return
                val deltas = (e.data["deltas"]?.array ?: emptyList()).mapNotNull { MessageDelta.from(it) }
                if (deltas.isEmpty()) return
                if (deltas.any { it.type in MissedTurn.OUTPUT }) noteTurnOutput()
                ledger.markLiveWrite(id)
                for (d in deltas) if (d.type == "text_append") d.json["text"]?.string?.let { speed.note(it) }
                var acc = accumulators[id]
                if (acc == null) {
                    val existing = messages.firstOrNull { it.id == id }
                    if (existing == null) {
                        val early = earlyDeltas.getOrPut(id) { mutableListOf() }
                        val room = DeltaAccumulator.MAX_PENDING_DELTAS - early.size
                        if (room > 0) early.addAll(deltas.take(room))
                        // A stream sends only deltas: even a short burst for an
                        // unseen row (when message_added was dropped) triggers
                        // a debounced/backed-off refetch.
                        scheduleGapResync(id)
                        return
                    }
                    acc = DeltaAccumulator(existing)
                    accumulators[id] = acc
                }
                if (acc.apply(deltas)) {
                    val now = System.currentTimeMillis()
                    val structural = deltas.any { it.type in STRUCTURAL_DELTAS }
                    val coalesce = coalesceMs(acc.onlyWords(deltas), now - lastRevealMs)
                    if (structural || now - lastDeltaFlushMs >= coalesce) {
                        dirtyStreamingIds.remove(id)
                        if (dirtyStreamingIds.isNotEmpty()) flushPendingDeltas()
                        replace(acc.message)
                        lastDeltaFlushMs = now
                        streamTick += 1
                    } else {
                        dirtyStreamingIds.add(id)
                        if (deltaFlushJob?.isActive != true) {
                            val waitMs = (coalesce - (now - lastDeltaFlushMs)).coerceAtLeast(1L)
                            deltaFlushJob = app.scope.launch {
                                delay(waitMs)
                                flushPendingDeltas()
                            }
                        }
                    }
                }
                // Not while a fetch is in flight: restarting it every 3s
                // starves a slow (long-thread) fetch so none ever lands.
                if (acc.hasGap) scheduleGapResync(id) else gapResync.reset(id)
            }
            "message_updated", "message_sync", "message_streaming" -> {
                flushPendingDeltas()
                val m = ChatMessage.from(e.data) ?: return
                ledger.markLiveWrite(m.id)
                val hadVoice = messages.firstOrNull { it.id == m.id }?.metadata?.voice != null
                val acc = accumulators[m.id]
                if (acc != null) {
                    acc.reconcile(m, authoritative = e.type == "message_sync")
                    replace(acc.message)
                    if (acc.hasGap) scheduleGapResync(m.id) else gapResync.reset(m.id)
                } else {
                    mergeLive(m)
                }
                // A reply's voice lands after the turn has ended; its capsule
                // grows the last row, and a reader following the end stays
                // there instead of the answer sliding under the composer.
                if (!hadVoice && m.metadata.voice != null && messages.lastOrNull()?.id == m.id) streamTick += 1
            }
            "message_deleted" -> {
                val id = e.data["id"]?.string ?: return
                dirtyStreamingIds.remove(id)
                flushPendingDeltas()
                ledger.addTombstone(id)
                messages = messages.filter { it.id != id }
                accumulators.remove(id)
                scheduleCacheSave()
            }
            "message_rollback" -> {
                if (e.data["mode"]?.string == "files-and-messages") {
                    val ids = e.data["deletedMessageIds"]?.array?.mapNotNull { it.string }?.toSet() ?: emptySet()
                    dirtyStreamingIds.removeAll(ids)
                    flushPendingDeltas()
                    for (id in ids) { ledger.addTombstone(id); accumulators.remove(id) }
                    messages = messages.filter { it.id !in ids }
                }
            }
            "thread_messages_reloaded" -> load()
            "thread_updated" -> {
                val t = ChatThread.from(e.data) ?: return
                thread = t
                val live = messages.map { it.id }.toSet()
                takeServerPath(t.activePath, t.activePath + activePath.filter { it !in t.activePath && it in live })
            }
            "thread_workspace_set" -> {
                val ws = e.data["workspaceId"]?.string
                if (e.data["id"]?.string == threadId && !ws.isNullOrEmpty()) thread = thread?.copy(workspaceId = ws)
            }
            "terminal_created", "terminal_closed" -> workspace.handleTerminalEvent(e)
            "generation_error" -> {
                flushPendingDeltas()
                val hadHoles = earlyDeltas.isNotEmpty() || accumulators.values.any { it.hasGap }
                lastError = e.data["error"]?.string
                setGeneratingLive(false)
                retryStatus = null
                for (id in accumulators.keys.toList()) finalizeStreaming(id)
                earlyDeltas.clear()
                gapResyncJob?.cancel()
                gapResyncJob = null
                gapResync.resetAll()
                if (hadHoles) resync()
                // After a failed reply, what waits is the reader's to send.
                if (queued.isNotEmpty()) holdQueue = true
            }
            "generation_stopped" -> {
                flushPendingDeltas()
                retryStatus = null
                val dropped = e.data["unprocessedSteerCount"]?.int ?: 0
                if (dropped > 0) stoppedUnprocessedSteerCount = dropped
            }
            "generation_completed" -> {
                flushPendingDeltas()
                retryStatus = null
                e.data["assistantMessageId"]?.string?.let { finalizeStreaming(it) }
                turnEndTick += 1
                scheduleCacheSave()
                scheduleToolGroupSummaries()
            }
            "tool_group_summary" -> ToolGroupSummaryStore.applyJson(e.data["segmentKey"]?.string, e.data["summaries"])
            "title_generated" -> e.data["title"]?.string?.let { thread = thread?.copy(title = it) }
            "context_compaction_started" -> {
                noteTurnOutput()
                updateCompaction(Compaction.Running)
            }
            "context_compacted" -> {
                if (e.data["success"]?.bool == true) {
                    val saved = (e.data["originalTokens"]?.int ?: 0) - (e.data["compactedTokens"]?.int ?: 0)
                    updateCompaction(Compaction.Done(maxOf(saved, 0)))
                    load()
                } else if (compaction == Compaction.Running) {
                    updateCompaction(Compaction.Nothing)
                }
            }
        }
    }

    // Cache

    /** The copy on screen until the computer's first page settles it;
     *  never over a page that has that answer, or live rows. */
    private fun takeCached(cached: ThreadCache.Conversation) {
        if (cached.messages.isEmpty() || loaded || loadError != null || messages.isNotEmpty()) return
        if (thread == null) thread = cached.thread
        messages = cached.messages
        takeServerPath(cached.thread.activePath)
        fromCache = true
    }

    /** Only a page that has the computer's answer writes the copy: a
     *  cached page writing itself back would keep a stale copy alive. */
    private fun saveCache() {
        val t = thread ?: return
        if (!loaded) return
        cache?.save(t, messages)
    }

    /** After a turn, once the last rows have settled. */
    private fun scheduleCacheSave() {
        cacheSave?.cancel()
        cacheSave = app.scope.launch {
            delay(1000)
            saveCache()
        }
    }

    private fun scheduleToolGroupSummaries() {
        if (draftId != null) return
        val backend = liveApi?.backend ?: return
        val tid = threadId
        val snapshot = messages
        app.scope.launch {
            ToolGroupSummaryStore.resolveAlma(backend, tid, snapshot, pollScope = app.scope)
        }
    }

    private fun flushPendingDeltas() {
        deltaFlushJob?.cancel()
        deltaFlushJob = null
        if (dirtyStreamingIds.isEmpty()) return
        val ids = dirtyStreamingIds.toList()
        dirtyStreamingIds.clear()
        var changed = false
        for (id in ids) {
            val acc = accumulators[id] ?: continue
            replace(acc.message)
            changed = true
        }
        if (changed) {
            lastDeltaFlushMs = System.currentTimeMillis()
            streamTick += 1
        }
    }

    private fun finalizeStreaming(id: String) {
        dirtyStreamingIds.remove(id)
        if (dirtyStreamingIds.isEmpty()) {
            deltaFlushJob?.cancel()
            deltaFlushJob = null
        }
        val acc = accumulators.remove(id) ?: return
        val m = acc.message
        replace(m.copy(parts = m.parts.map { if (it.state == "streaming") it.copy(state = "done") else it }))
    }

    private fun replace(m: ChatMessage) {
        val i = messagesState.indexOfFirst { it.id == m.id }
        if (i >= 0) {
            val old = messagesState[i]
            var mm = m
            if (mm.metadata.slotId == null) mm = mm.copy(metadata = mm.metadata.withSlot(old.metadata.slotId))
            val next = messagesState.toMutableList().also { it[i] = mm }
            val subagentChanged = old.parts.size != mm.parts.size ||
                old.parts.any { SubagentCall.isSubagent(it) } ||
                mm.parts.any { SubagentCall.isSubagent(it) }
            messagesState = next
            if (subagentChanged) recomputeHasSubagents(next)
        } else {
            mergeLive(m)
        }
    }
}

/** SwiftUI `@Environment(ThreadModel.self)` (optional) stand-in; ChatView provides it, MessageRow reads it. */
val LocalThread = androidx.compose.runtime.compositionLocalOf<ThreadModel?> { null }

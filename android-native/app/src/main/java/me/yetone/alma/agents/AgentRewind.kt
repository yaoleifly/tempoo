// Rewind: Claude Code's /rewind, for every agent a chat can run. The
// computer (electron/herdr/rewind.ts, checkpoints.ts) puts the conversation
// back to before one of the user's messages (the agent goes on in a new
// session cut there), the code back to how it stood then (a snapshot of the
// worktree), or both; the message comes back for the composer.
// A sent message's menu has Rewind to Here, and /rewind in the composer
// asks which message first. Port of the desktop's hdc_rewind.go
// (desktop-native/internal/herdr/rewind.go for the API).

package me.yetone.alma.agents

import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.design.*
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.Idempotency
import me.yetone.alma.networking.isLinkDrop
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

/** A message a chat can be rewound to before. `modes`: what it can be
 *  rewound by, best first; none, it can't be. */
data class HerdrRewindPoint(val id: String, val text: String, val time: Instant?, val code: Boolean, val modes: List<String>)

/** GET /api/herdr/rewind/points. `reason`, when not supported: remote,
 *  pane_not_found, transcript_not_found… */
data class HerdrRewindInfo(val supported: Boolean, val reason: String?, val points: List<HerdrRewindPoint>)

/** What putting the code back would change; `paths` is the first few. */
data class HerdrRewindChanges(val files: Int, val insertions: Int, val deletions: Int, val paths: List<String>)

/** A rewind done: the message, for the composer, and how many files the
 *  code rewind changed. */
data class HerdrRewindResult(val text: String, val files: Int?, val sessionID: String?)

/** What POST /api/herdr/branch answered on success. */
data class HerdrBranchResult(val paneID: String, val sessionID: String?, val text: String?)

/** The computer's Alma has no rewind, or said why it couldn't; `code`
 *  is its error code (agent_busy…), when it gave one. */
class HerdrRewindError(override val message: String, val code: String? = null) : Exception(message)

object HerdrRewind {
    const val BOTH = "both"
    const val CONVERSATION = "conversation"
    const val CODE = "code"

    const val TOO_OLD = "Update Alma on that computer to rewind its chats."
    const val LOST = "Lost touch with the computer while rewinding. Check the chat."

    /** How long a rewind may take: the agent restarts on the cut session. */
    const val PATIENCE_MS = 150_000L

    /** Alma's own /rewind: every agent's chat has it, and Alma answers it
     *  rather than the agent's terminal. */
    val command = AgentCommand("rewind", "Rewind the chat and its code to before a message")

    /** The agents whose chats rewind (the desktop's BuiltinSlashCommands):
     *  the session's agent, or omp's own, whose sessions read as pi's. */
    private val agents = setOf("claude", "codex", "pi", "omp", "agy")
    /** The agents whose sessions can be forked into a new tab. */
    private val branchAgents = setOf("claude", "codex", "pi", "omp")

    const val BRANCH_TOO_OLD = "Update Alma on that computer to branch a chat."
    const val BRANCH_LOST = "Lost touch with the computer while branching. Check the chat."

    fun agentOf(pane: HerdrPane): String? =
        if (pane.agent == "omp") "omp" else pane.sessionAgent?.takeIf { it.isNotEmpty() } ?: pane.agent

    fun rewindable(pane: HerdrPane): Boolean = agentOf(pane) in agents

    fun branchable(pane: HerdrPane): Boolean = agentOf(pane) in branchAgents

    /** The answer to POST /api/herdr/branch: the result, or the error as a sentence. */
    fun parseBranchResult(status: Int, json: JsonValue?): Result<HerdrBranchResult> {
        if (status == 404) return Result.failure(HerdrRewindError(BRANCH_TOO_OLD))
        json?.get("error")?.let { e ->
            val code = e["code"]?.string ?: ""
            val detail = e["message"]?.string?.trim() ?: ""
            val msg = if (detail.isNotEmpty()) capitalize(detail) else "Couldn't create the branch."
            return Result.failure(HerdrRewindError(msg, code.ifEmpty { null }))
        }
        if (status !in 200..299 || json?.get("ok")?.bool != true) {
            return Result.failure(HerdrRewindError("The computer answered with HTTP $status."))
        }
        val paneID = json["pane_id"]?.string?.takeIf { it.isNotEmpty() }
            ?: return Result.failure(HerdrRewindError("Couldn't create the branch."))
        return Result.success(HerdrBranchResult(paneID, json["session_id"]?.string, json["text"]?.string))
    }

    /** A message that is just /rewind. */
    fun isCommand(text: String): Boolean = text.trim() == "/rewind"

    /** The "/" list with Alma's /rewind in place of the agent's own. */
    fun withCommand(list: List<AgentCommand>, command: AgentCommand = this.command): List<AgentCommand> =
        list.filter { it.name != command.name } + command

    /** With Alma's side chat, wherever the agent's session can have one. */
    fun withSide(list: List<AgentCommand>, offered: Boolean): List<AgentCommand> =
        if (offered) withCommand(list, AgentCommand("side", "Ask about this session without interrupting the agent")) else list

    fun parseInfo(json: JsonValue?): HerdrRewindInfo {
        val points = (json?.get("points")?.array ?: emptyList()).mapNotNull { p ->
            val id = p["id"]?.string?.takeIf { it.isNotEmpty() } ?: return@mapNotNull null
            HerdrRewindPoint(
                id,
                p["text"]?.string ?: "",
                Iso.parse(p["time"]?.string),
                p["code"]?.bool ?: false,
                (p["modes"]?.array ?: emptyList()).mapNotNull { it.string },
            )
        }
        return HerdrRewindInfo(json?.get("supported")?.bool ?: false, json?.get("reason")?.string, points)
    }

    fun parseChanges(json: JsonValue?): HerdrRewindChanges? {
        val c = json?.obj ?: return null
        return HerdrRewindChanges(
            c["files"]?.int ?: 0,
            c["insertions"]?.int ?: 0,
            c["deletions"]?.int ?: 0,
            (c["paths"]?.array ?: emptyList()).mapNotNull { it.string },
        )
    }

    /** The answer to POST /api/herdr/rewind: the result, or the error as a sentence. */
    fun parseResult(status: Int, json: JsonValue?): Result<HerdrRewindResult> {
        if (status == 404) return Result.failure(HerdrRewindError(TOO_OLD))
        json?.get("error")?.let { e ->
            val code = e["code"]?.string ?: ""
            return Result.failure(HerdrRewindError(errorMessage(code, e["message"]?.string ?: ""), code.ifEmpty { null }))
        }
        if (status !in 200..299 || json?.get("ok")?.bool != true) {
            return Result.failure(HerdrRewindError("The computer answered with HTTP $status."))
        }
        return Result.success(HerdrRewindResult(json["text"]?.string ?: "", json["files"]?.int, json["session_id"]?.string))
    }

    /** A computer's rewind error, as a sentence. */
    fun errorMessage(code: String, detail: String): String = when (code) {
        "agent_busy" -> "The agent is working. Stop it, then rewind."
        "no_checkpoint" -> "There's no snapshot of the code from then."
        "message_not_found" -> "That message isn't in the chat any more."
        "unsupported_agent" -> "This agent's chats can't be rewound."
        "unsupported" -> if (detail.isNotEmpty()) capitalize(detail) + "." else "This chat can't be rewound."
        "herdr_unavailable" -> "Couldn't reach the agent's terminal."
        else -> if (detail.isNotEmpty()) capitalize(detail) else "Couldn't rewind."
    }

    /** Why a chat has nothing to rewind to. */
    fun reasonText(reason: String?): String = when (reason) {
        "remote" -> "Chats on another computer can't be rewound yet."
        "pane_not_found" -> "This chat's agent isn't running any more."
        else -> "This chat has nothing to rewind to yet."
    }

    fun modeLabel(mode: String): String = when (mode) {
        CONVERSATION -> "Restore conversation"
        CODE -> "Restore code"
        else -> "Restore code and conversation"
    }

    /** The word once a rewind is done. */
    fun doneText(mode: String, files: Int?): String = when (mode) {
        CODE -> "The code is back as it was. ${files ?: 0} files changed."
        CONVERSATION -> "Rewound the conversation. Your message is back in the box."
        else -> "Rewound the conversation and the code. Your message is back in the box."
    }

    /** What putting the code back would change, in a line. */
    fun changesLine(c: HerdrRewindChanges): String {
        if (c.files == 0) return "The code hasn't changed since then."
        var paths = c.paths.joinToString(", ")
        val more = c.files - c.paths.size
        if (more > 0) paths += " +$more"
        return "${c.files} files go back (+${c.insertions} −${c.deletions}): $paths"
    }

    /** The message as its row shows it: what was typed, its first line. */
    fun summary(text: String): String {
        val t = quoted(text)
        return t.lineSequence().firstOrNull { it.isNotBlank() }?.trim() ?: t
    }

    /** The message as the sheet quotes it. */
    fun quoted(text: String): String =
        me.yetone.alma.chat.RelayNote.shown(BoardContext.split(AgentQueued.display(text)).first.trim())

    /** A failed request worth sending again with its key: the answer didn't
     *  come back in time, or the link dropped under it. The computer runs
     *  the keyed rewind once and answers a retry with its result. */
    fun retryable(e: Throwable): Boolean =
        e !is CancellationException && (e.isLinkDrop || e is java.io.InterruptedIOException || e is me.yetone.alma.relay.RelayError.Upstream)

    private fun capitalize(s: String): String = s.replaceFirstChar { it.uppercaseChar() }
}

// MARK: - The computer

suspend fun Backend.rewindPoints(paneID: String): HerdrRewindInfo {
    val r = get("/api/herdr/rewind/points?pane=${queryEncode(paneID)}")
    if (r.status == 404) throw HerdrRewindError(HerdrRewind.TOO_OLD)
    if (!r.isOK) throw HerdrRewindError("The computer answered with HTTP ${r.status}.")
    return HerdrRewind.parseInfo(r.json)
}

/** What putting the code back to before the message would change now; null
 *  when there's no snapshot from then. */
suspend fun Backend.rewindPreview(paneID: String, messageID: String): HerdrRewindChanges? {
    val r = get("/api/herdr/rewind/preview?pane=${queryEncode(paneID)}&message=${queryEncode(messageID)}")
    if (!r.isOK) return null
    return HerdrRewind.parseChanges(r.json?.get("changes"))
}

/** Rewinds the pane's chat to before the message. It can take a couple of
 *  minutes (the agent restarts on the cut session): longer than a request
 *  waits for its answer, so it goes keyed and is asked again on a timeout,
 *  which waits for the run under way (or gets its answer). */
suspend fun Backend.rewind(paneID: String, messageID: String, mode: String, patienceMs: Long = HerdrRewind.PATIENCE_MS, backoffMs: Long = 1_000): HerdrRewindResult {
    val body = JsonValue.of("pane_id" to paneID, "message_id" to messageID, "mode" to mode)
    val key = Idempotency.newKey()
    val deadline = System.currentTimeMillis() + patienceMs
    while (true) {
        val r = try {
            post("/api/herdr/rewind", body, key)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (!HerdrRewind.retryable(e)) throw e
            if (System.currentTimeMillis() + backoffMs > deadline) throw HerdrRewindError(HerdrRewind.LOST)
            delay(backoffMs)
            continue
        }
        return HerdrRewind.parseResult(r.status, r.json).getOrThrow()
    }
}

/** Forks the pane's chat at [messageID] into a new tab (POST /api/herdr/branch). */
suspend fun Backend.branch(
    paneID: String,
    messageID: String,
    mode: String,
    patienceMs: Long = HerdrRewind.PATIENCE_MS,
    backoffMs: Long = 1_000,
): HerdrBranchResult {
    val body = JsonValue.of("pane_id" to paneID, "message_id" to messageID, "mode" to mode)
    val key = Idempotency.newKey()
    val deadline = System.currentTimeMillis() + patienceMs
    while (true) {
        val r = try {
            post("/api/herdr/branch", body, key)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (!HerdrRewind.retryable(e)) throw e
            if (System.currentTimeMillis() + backoffMs > deadline) throw HerdrRewindError(HerdrRewind.BRANCH_LOST)
            delay(backoffMs)
            continue
        }
        return HerdrRewind.parseBranchResult(r.status, r.json).getOrThrow()
    }
}

// MARK: - State

/** The rewind sheet, as the chat holds it: opened at a message, or at the
 *  list of them (/rewind). Runs on the page's scope, so a rewind under way
 *  finishes whether or not the sheet is still up. */
class AgentRewindState(private val scope: CoroutineScope) {
    var open by mutableStateOf(false); private set
    /** Each opening, so a late answer to an old one is dropped. */
    private var seq = 0
    private var backend: Backend? = null
    private var paneID = ""

    var loading by mutableStateOf(false); private set
    var info by mutableStateOf(HerdrRewindInfo(false, null, emptyList())); private set
    var infoError by mutableStateOf<String?>(null); private set
    /** Opened by /rewind: the message is chosen here. */
    var picking by mutableStateOf(false); private set
    /** The chosen message; null while choosing. */
    var message by mutableStateOf<String?>(null); private set
    var mode by mutableStateOf<String?>(null)
    var preview by mutableStateOf<HerdrRewindChanges?>(null); private set
    private var previewFor: String? = null
    var previewLoading by mutableStateOf(false); private set
    var busy by mutableStateOf(false); private set
    var error by mutableStateOf<String?>(null); private set

    /** The chat's messages, newest first. */
    val newestFirst: List<HerdrRewindPoint> get() = info.points.asReversed()
    val point: HerdrRewindPoint? get() = message?.let { m -> info.points.firstOrNull { it.id == m } }

    fun open(backend: Backend, paneID: String, messageID: String?) {
        if (busy) return
        seq += 1
        val my = seq
        this.backend = backend
        this.paneID = paneID
        open = true
        loading = true
        info = HerdrRewindInfo(false, null, emptyList())
        infoError = null
        picking = messageID == null
        message = messageID
        mode = null
        preview = null
        previewFor = null
        previewLoading = false
        error = null
        scope.launch {
            val got = try {
                Result.success(backend.rewindPoints(paneID))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Result.failure(e)
            }
            if (seq != my) return@launch
            loading = false
            got.onFailure { infoError = (it as? HerdrRewindError)?.message ?: ErrorText.of(it, "Couldn't rewind.") }
            got.onSuccess { i ->
                info = i
                if (!i.supported) infoError = HerdrRewind.reasonText(i.reason)
                else if (!picking) messageID?.let { choose(it) }
            }
        }
    }

    /** Put away; a rewind under way goes on, and its word lands all the same. */
    fun close() {
        open = false
    }

    /** Back to the list, from a message chosen in it. */
    fun back() {
        if (busy) return
        message = null
        error = null
    }

    /** Picks the message, its best mode, and asks what its code would change. */
    fun choose(id: String) {
        message = id
        error = null
        val pt = point
        if (pt == null) {
            infoError = HerdrRewind.errorMessage("message_not_found", "")
            return
        }
        mode = pt.modes.firstOrNull()
        if (previewFor == id || !(HerdrRewind.CODE in pt.modes || HerdrRewind.BOTH in pt.modes)) return
        val b = backend ?: return
        val my = seq
        preview = null
        previewFor = id
        previewLoading = true
        scope.launch {
            val ch = try { b.rewindPreview(paneID, id) } catch (e: CancellationException) { throw e } catch (_: Throwable) { null }
            if (seq == my && previewFor == id) {
                preview = ch
                previewLoading = false
            }
        }
    }

    /** Rewinds; `done` gets the mode and the result once it's through. */
    fun run(done: (String, HerdrRewindResult) -> Unit) {
        val b = backend ?: return
        val msg = message ?: return
        val m = mode ?: return
        if (busy) return
        busy = true
        error = null
        val my = seq
        val pane = paneID
        scope.launch {
            val got = try {
                Result.success(b.rewind(pane, msg, m))
            } catch (e: CancellationException) {
                busy = false
                throw e
            } catch (e: Throwable) {
                Result.failure(e)
            }
            busy = false
            if (seq != my) return@launch
            got.onFailure {
                Haptics.notify(Haptics.Notify.Error)
                error = (it as? HerdrRewindError)?.message ?: ErrorText.of(it, "Couldn't rewind.")
                // Put away meanwhile: back up, to say why.
                open = true
            }
            got.onSuccess {
                Haptics.notify(Haptics.Notify.Success)
                open = false
                done(m, it)
            }
        }
    }
}

/** The chat's Rewind to Here; null where the chat can't rewind. */
val LocalHerdrRewind = compositionLocalOf<((String) -> Unit)?> { null }

// MARK: - The sheet

private val dayTime = DateTimeFormatter.ofLocalizedDateTime(FormatStyle.SHORT)
private val clockTime = DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT)

private fun Instant.pointTime(): String {
    val at = atZone(ZoneId.systemDefault())
    return if (at.toLocalDate() == LocalDate.now()) clockTime.format(at) else dayTime.format(at)
}

/** User text, drawn as is: never looked up in the UI language's table. */
@Composable
private fun RawText(text: String, style: androidx.compose.ui.text.TextStyle, color: androidx.compose.ui.graphics.Color, modifier: Modifier = Modifier, maxLines: Int = Int.MAX_VALUE) =
    Text(text, modifier, color = color, style = style, maxLines = maxLines, overflow = TextOverflow.Ellipsis)

@Composable
internal fun AgentRewindSheet(state: AgentRewindState, onDone: (String, HerdrRewindResult) -> Unit) {
    if (!state.open) return
    val choosing = state.message == null
    val pt = state.point
    val can = pt != null && state.mode != null && !state.loading && state.infoError == null
    IosSheet({ state.close() }, background = Theme.Surface.grouped, medium = true) {
        NavBar(
            title = { NavTitle("Rewind") },
            leading = {
                if (state.picking && !choosing) NavCircleButton("chevron.left", "Back", enabled = !state.busy) { state.back() }
                else NavTextButton("Cancel", enabled = !state.busy) { state.close() }
            },
            trailing = {
                when {
                    choosing -> {}
                    state.busy -> Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
                    else -> NavTextButton("Rewind", enabled = can, weight = FontWeight.SemiBold) { state.run(onDone) }
                }
            },
        )
        LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(top = 8.dp, bottom = iosBottomInset)) {
            val err = state.infoError
            when {
                state.loading -> item { Box(Modifier.fillMaxWidth().padding(vertical = 32.dp), contentAlignment = Alignment.Center) { Spinner() } }
                err != null -> item { IosSection { IosRow(separator = false) { T(err, IosFont.body, Theme.Text.secondary, Modifier.weight(1f)) } } }
                choosing -> rewindItems(state.newestFirst) { Haptics.selection(); state.choose(it) }
                pt != null -> item { Column { RewindOptions(state, pt) } }
            }
            state.error?.let { e ->
                item { IosSection { IosRow(separator = false) { T(e, IosFont.body, Theme.Text.destructive, Modifier.weight(1f)) } } }
            }
        }
    }
}

/** The chat's messages to choose from, newest first. A long chat has hundreds; those near the screen are made. */
internal fun LazyListScope.rewindItems(pts: List<HerdrRewindPoint>, onChoose: (String) -> Unit) {
    if (pts.isEmpty()) {
        item { IosSection { IosRow(separator = false) { T(HerdrRewind.reasonText(null), IosFont.body, Theme.Text.secondary, Modifier.weight(1f)) } } }
        return
    }
    iosSection(pts, { it.id }) { i, p ->
        IosRow(onClick = { onChoose(p.id) }, separator = i < pts.lastIndex) {
            RawText(HerdrRewind.summary(p.text), IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            p.time?.let {
                Spacer(Modifier.width(10.dp))
                RawText(it.pointTime(), IosFont.subheadline, Theme.Text.secondary, maxLines = 1)
            }
        }
    }
}

/** The message and the ways back. */
@Composable
private fun RewindOptions(state: AgentRewindState, pt: HerdrRewindPoint) {
    IosSection {
        IosRow(separator = false) {
            RawText(HerdrRewind.quoted(pt.text), IosFont.subheadline, Theme.Text.secondary, Modifier.weight(1f), maxLines = 4)
        }
    }
    if (pt.modes.isEmpty()) {
        IosSection { IosRow(separator = false) { T("This message can't be rewound to.", IosFont.body, Theme.Text.secondary, Modifier.weight(1f)) } }
        return
    }
    val mode = state.mode
    val footer = when {
        mode == HerdrRewind.CONVERSATION -> null
        state.previewLoading -> "Checking the code…"
        else -> state.preview?.let { HerdrRewind.changesLine(it) }
    }
    IosSection(footer = footer) {
        pt.modes.forEachIndexed { i, m ->
            IosRow(
                onClick = if (state.busy) null else ({ Haptics.selection(); state.mode = m }),
                separator = i < pt.modes.lastIndex,
            ) {
                T(HerdrRewind.modeLabel(m), IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                Spacer(Modifier.width(SettingsGrid.checkGapX))
                Sym("checkmark", IosFont.body.semibold, Theme.accent, Modifier.alpha(if (m == mode) 1f else 0f))
            }
        }
    }
}

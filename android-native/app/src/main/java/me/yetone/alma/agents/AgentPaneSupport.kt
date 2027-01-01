// What the agent pane page reads off a pane and keeps for it: the status
// line above the agent's input box, a restart in progress, the composer's
// unsent draft, and Alma at her laptop while the agent works.
// Port of parts of Agents/AgentModels.swift and Agents/AgentPaneView.swift.

package me.yetone.alma.agents

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.res.imageResource
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import me.yetone.alma.R
import me.yetone.alma.chat.FieldSelection
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.ambientFrame
import me.yetone.alma.design.onScreen
import me.yetone.alma.design.rememberOnScreen
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.PairingScoped
import java.time.Instant
import java.util.UUID

// MARK: - Pane

/** Whether a message is a slash command the chat can't follow: pi, Codex
 *  and agy keep their commands out of the session, and most open a picker
 *  on the terminal. A message that starts with a path isn't one. */
private val SLASH_CMD_RE = Regex("""^/[A-Za-z][\w:.\-]*(\s|$)""")

fun HerdrPane.commandShowsOnScreen(message: String): Boolean {
    if (agent != "pi" && agent != "omp" && agent != "codex" && agent != "agy" && agent != "opencode" && agent != "grok") return false
    return SLASH_CMD_RE.containsMatchIn(message.trimStart())
}

/** pi's commands the chat follows though they start with "/": a skill
 *  (`/skill:<name>`, omp's too) goes into the session as the user's message,
 *  and pi's `/model` switches at once or opens its list, which the chat
 *  shows as a question. The chat flipped to the terminal for them
 *  (X: @Oxidane1). */
private val PI_CHAT_CMD_RE = Regex("""^/skill:\S""")
private val PI_INCHAT_CMD_RE = Regex("""^/(?:model|thinking)(\s|$)""")
private val OMP_INCHAT_CMD_RE = Regex("""^/(?:switch|effort)(\s|$)""")
private val GROK_INCHAT_CMD_RE = Regex("""^/(?:model|effort)(\s|$)""")
private val AGY_INCHAT_CMD_RE = Regex("""^/(?:model|effort)\s+\S""")
private val OPENCODE_INCHAT_CMD_RE = Regex("""^/(?:model|effort)\s+\S+\s*$""")

/** Whether sending a command takes the person to the terminal: one the
 *  chat can't follow, but not one pi's chat shows itself. [switchesModel]:
 *  the computer switches the chat's model itself ([AgentChatModel.switchesModel]). */
fun HerdrPane.commandOpensScreen(message: String, switchesModel: Boolean = false): Boolean {
    if (!commandShowsOnScreen(message)) return false
    val m = message.trimStart()
    if ((agent == "pi" || agent == "omp") && PI_CHAT_CMD_RE.containsMatchIn(m)) return false
    if (agent == "pi" && PI_INCHAT_CMD_RE.containsMatchIn(m)) return false
    // omp's /switch is pi's /model there: its sheet of models is read as a
    // question too (X: @Orz_C). omp's own /model is a full-screen hub.
    if (agent == "omp" && OMP_INCHAT_CMD_RE.containsMatchIn(m)) return false
    if (agent == "grok" && GROK_INCHAT_CMD_RE.containsMatchIn(m)) return false
    if (agent == "agy" && AGY_INCHAT_CMD_RE.containsMatchIn(m)) return false
    if (agent == "opencode" && switchesModel && OPENCODE_INCHAT_CMD_RE.containsMatchIn(m)) return false
    // Codex switches at once with the model named, as Alma's own picker
    // names it: the chat flipped to the terminal (X: @Tomyu_2034).
    if (agent == "codex" && CodexModelSwitch.isSwitch(message)) return false
    return true
}

/** Whether the computer can quit the agent and open its session again
 *  (OpenCode and Grok Build can't yet). */
val HerdrPane.canRestart: Boolean get() = hasChat && agent != null && agent != "opencode" && agent != "grok"

private val PERMISSION_MODE_AGENTS = setOf(
    "claude", "codex", "agy", "pi", "omp", "opencode", "gemini", "grok", "devin", "amp", "codebuddy",
)

/** The supported agent kind whose remembered permission mode applies to this pane.
 *  Checks [HerdrPane.agent] before [HerdrPane.sessionAgent] so `omp` (whose session
 *  reports `pi`) saves under `omp`. */
val HerdrPane.permissionAgentKind: String?
    get() = (agent?.takeIf { it in PERMISSION_MODE_AGENTS }
        ?: if (sleeping) sessionAgent?.takeIf { it in PERMISSION_MODE_AGENTS } else null)

/** Whether this pane's agent supports per-pane permission levels. */
val HerdrPane.supportsPermissionMode: Boolean
    get() = permissionAgentKind != null

/** Whether the user can change this pane's permission level right now. */
val HerdrPane.canSetPermission: Boolean
    get() = supportsPermissionMode && (agent != null || sleeping)

/** Effective permission level ("ask", "auto", or "bypass") for a supported pane. */
val HerdrPane.effectivePermissionMode: String?
    get() = when {
        !supportsPermissionMode -> null
        permissionMode == "bypass" -> "bypass"
        permissionMode == "auto" -> "auto"
        else -> "ask"
    }

/** The agent's name in a sentence ("Restart Claude"). omp's session
 *  comes as pi's, but it's still omp. */
val HerdrPane.agentName: String
    get() = when (val a = if (agent == "omp") agent else sessionAgent ?: agent) {
        "claude" -> "Claude"
        "codex" -> "Codex"
        "pi" -> "pi"
        "omp" -> "omp"
        "amp" -> "Amp"
        "opencode" -> "OpenCode"
        "grok" -> "Grok"
        "codebuddy" -> "CodeBuddy"
        "devin" -> "Devin"
        "hermes" -> "Hermes"
        "agy" -> "Antigravity"
        "gemini" -> "Gemini"
        null -> "the agent"
        else -> capitalized(a)
    }

// MARK: - Status line

/** The line a working agent shows above its input box: Claude Code's
 *  spinner ("✽ Compacting conversation… (40s · ↓ 2.6k tokens)", "✻ Waiting
 *  for 3 background agents to finish") or Codex's "• Working (12s • esc to
 *  interrupt)", the text without the counters, which the bar shows itself.
 *  Compaction, hooks and waiting on agents leave no transcript item, so this
 *  is the only place they show. */
data class AgentStatusLine(
    val text: String,
    /** The agent's own counter in brackets ("3m 12s"): how long this step has run, in seconds. */
    val elapsed: Double?,
    /** Counters in brackets: the spinner is running, not a finished turn's summary. */
    val live: Boolean,
) {
    companion object {
        /** Claude Code's, Codex's •, and CodeBuddy's ✶✸✹✺✷. */
        private val spinners = setOf('·', '✢', '✳', '✶', '✻', '✽', '*', '•', '✸', '✹', '✺', '✷')
        private val ompSpinners = setOf('⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏', '◜', '◠', '◝', '◞', '◡', '◟')
        private const val edge = "│  "
        private val brackets = Regex("""\s*\(([^()]*)\)?\s*$""")
        private val counters = Regex("""\d+s|interrupt|tokens|to cancel""")
        private val closedCounters = Regex("""\([^()]*(?:\d+s|interrupt|tokens|to cancel)[^()]*\)""")
        private val wideGap = Regex("""\s{3,}""")
        private val boxDrawing = Regex("""\s*[\u2500-\u257F].*$""")
        private val counter = Regex("""^\s*(?:(\d+)h\s*)?(?:(\d+)m\s*)?(?:(\d+)s)?""")

        private val lineSplit = Regex("\r\n|\n|\r")

        private fun trimEdge(s: String): String = s.trim { it in edge || it.isWhitespace() }

        private fun ompWorkingText(line: String): String? {
            val rest = when {
                line.startsWith("⎋ ") -> line.drop(2).trim()
                line.startsWith("Esc ") -> {
                    val r = line.drop(4).trim()
                    val low = r.lowercase()
                    if (low.startsWith("to ") || low.startsWith("again") || low.startsWith(":")) return null
                    r
                }
                else -> return null
            }
            return rest.ifEmpty { null }
        }

        fun parse(screen: String): AgentStatusLine? {
            val lines = screen.split(lineSplit).map { raw ->
                // herdr's side panel sits to the right of a │ on the same rows.
                val line = trimEdge(raw)
                trimEdge(line.substringBefore('│'))
            }
            val usual = lines.indexOfLast { it.startsWith("❯") || it.startsWith("›") || it == "╰─" || it.startsWith("╰─ ") }
            // CodeBuddy's input box is a > between two rules.
            val box = lines.indices.lastOrNull { i ->
                (lines[i] == ">" || lines[i].startsWith("> ")) && i > maxOf(0, usual) &&
                    lines[i - 1].isNotEmpty() && lines[i - 1].all { it == '─' }
            }
            val input = box ?: usual
            if (input < 0) return null
            val ompBand = box == null && (lines[input] == "╰─" || lines[input].startsWith("╰─ "))
            val lower = maxOf(0, input - 8)
            for (idx in (input - 1) downTo lower) {
                val line = lines[idx]
                // Its tip and the messages that wait stand between the two.
                if (box != null && (line.startsWith("└ ") || line.startsWith("↳ ") || line.startsWith("Messages to be submitted"))) continue
                if (line.isEmpty() || line.startsWith("⎿") || line.all { it in "─━═╭╮╰╯" }) continue
                // omp's default `band` composer puts its status band right above `╰─`
                // and active background-job child lines (`└─` / `├─`) under the working row.
                if (ompBand && (idx == input - 1 || line.startsWith("└─") || line.startsWith("├─"))) continue
                ompWorkingText(line)?.let { rawOmp ->
                    val text = rawOmp.split(wideGap, 2)[0].trim()
                    return if (text.isEmpty()) null else AgentStatusLine(text, null, true)
                }
                val glyph = line.first()
                val isOmpSpin = glyph in ompSpinners
                if (glyph !in spinners && !isOmpSpin) return null
                var text = line.drop(1).trim()
                // Codex draws its output with the same bullet; only its status line can be interrupted.
                if (glyph == '•' && !text.contains("interrupt")) return null
                // Whatever box drawing shares the row (a rule, a panel's border) is not the status.
                text = text.replace(boxDrawing, "")
                // Cells of earlier frames can linger on the row ("… (4s · ↓ 145 tokens)    22985   else {"):
                // the status ends at its counters, or at a wide gap.
                closedCounters.find(text)?.let { text = text.substring(0, it.range.last + 1) }
                text = text.split(wideGap, 2)[0]
                // The counters in brackets, cut off at the edge when the pane is narrow.
                var elapsed: Double? = null
                var live = false
                val m = brackets.find(text)
                if (m != null && counters.containsMatchIn(m.groupValues[1])) {
                    elapsed = counter(m.groupValues[1])
                    live = true
                    text = text.substring(0, m.range.first)
                }
                if (isOmpSpin && !live) return null
                text = text.trim()
                return if (text.isEmpty()) null else AgentStatusLine(text, elapsed, live)
            }
            return null
        }

        /** "1h 2m 3s" / "45s" at the start of the counters. */
        private fun counter(s: String): Double? {
            val m = counter.find(s) ?: return null
            val (h, mi, sec) = m.destructured
            if (h.isEmpty() && mi.isEmpty() && sec.isEmpty()) return null
            return ((h.toDoubleOrNull() ?: 0.0) * 60 + (mi.toDoubleOrNull() ?: 0.0)) * 60 + (sec.toDoubleOrNull() ?: 0.0)
        }
    }
}

// MARK: - Restart

/** A restart of a pane's agent, as the phone follows it. */
data class AgentRestart(
    val phase: Phase = Phase.Quitting,
    val agentName: String,
    val thenPrompt: String?,
    val started: Instant = Instant.now(),
    val finished: Instant? = null,
    /** The request was cut off, so the snapshot says when it's done. */
    val lost: Boolean = false,
    val afterItemID: String? = null,
    val anchored: Boolean = false,
) {
    sealed class Phase {
        data object Quitting : Phase()
        data object Reopening : Phase()
        /** Back, shown for a moment before the bar goes. */
        data object Ready : Phase()
        data object Done : Phase()
        data class Failed(val message: String) : Phase()
    }

    val running: Boolean get() = phase == Phase.Quitting || phase == Phase.Reopening

    companion object {
        fun message(code: String?, detail: String?, name: String): String = when (code) {
            "quit_timeout" -> "Timed out waiting for $name to exit. Check the terminal before retrying."
            "start_failed" -> "$name quit but didn't open again" + (detail?.let { ": $it" } ?: ".")
            "no_agent_session" -> "$name has no session to open again yet."
            "unsupported_agent" -> "$name can't be restarted from the phone."
            "pane_not_found" -> "This pane is no longer open."
            else -> detail ?: "The restart didn't work."
        }
    }
}

// MARK: - Composer drafts

internal class ComposerAttachment(
    /** A photo's thumbnail; a file shows its name instead. */
    thumbnail: ImageBitmap?,
    name: String?,
    val isVideo: Boolean = false,
    val id: String = UUID.randomUUID().toString(),
) {
    var thumbnail by mutableStateOf(thumbnail)
    var name by mutableStateOf(name)
    var path by mutableStateOf<String?>(null)
    /** A picture back from a message sent before (AgentQueueEdit.kt): only its
     *  path is known here, and the tile gets it. */
    var fetches by mutableStateOf(false)

    companion object {
        /** A file that went out with a message and is back with it. */
        fun sent(path: String): ComposerAttachment {
            val name = path.trimEnd('/', '\\').substringAfterLast('/').substringAfterLast('\\')
            return ComposerAttachment(null, name).apply {
                this.path = path
                fetches = name.substringAfterLast('.', "").lowercase() in HerdrMedia.extensions
            }
        }
    }
}

/** What's typed and attached in an agent's composer but not sent, per pane,
 *  so leaving the chat and coming back finds it there. The text is also
 *  kept across launches; attachments (already on the computer, or still
 *  going up) last while the app runs. */
internal object AgentComposerDrafts {
    private val kept = HashMap<String, Pair<String, List<ComposerAttachment>>>()

    /** Pane ids are only unique on one computer: the drafts are kept per
     *  computer (PairingScoped), by the computer the pane is on. */
    private fun keptKey(pairingId: String?, pane: String) = "${pairingId.orEmpty()}/$pane"

    private fun all(pairingId: String?): MutableMap<String, String> =
        (runCatching { PairingScoped.get(PairingScoped.AGENT_DRAFTS, pairingId)?.let { JsonValue.parse(it) }?.obj }.getOrNull() ?: emptyMap())
            .mapNotNull { (k, v) -> v.string?.let { k to it } }.toMap().toMutableMap()

    fun load(pairingId: String?, pane: String): Pair<String, List<ComposerAttachment>> {
        kept[keptKey(pairingId, pane)]?.let { return it }
        return (all(pairingId)[pane] ?: "") to emptyList()
    }

    /** Fast check for information scent in AgentsHomeView tab rows. */
    fun hasDraft(scopedPaneId: String, activePairingId: String?): Boolean {
        val (scope, local) = HerdrScope.split(scopedPaneId)
        val pid = scope ?: activePairingId
        // One can come back to a chat nobody has open.
        AgentUnsent.given
        kept[keptKey(pid, local)]?.let { (t, atts) ->
            return t.isNotBlank() || atts.isNotEmpty()
        }
        return all(pid)[local]?.isNotBlank() == true
    }

    fun save(pairingId: String?, pane: String, text: String, attachments: List<ComposerAttachment>) {
        val k = keptKey(pairingId, pane)
        if (text.isEmpty() && attachments.isEmpty()) kept.remove(k) else kept[k] = text to attachments
        saveText(pairingId, pane, text)
    }

    fun saveText(pairingId: String?, pane: String, text: String) {
        val all = runCatching { all(pairingId) }.getOrNull() ?: return
        if (text.isBlank()) {
            if (all.remove(pane) == null) return
        } else {
            if (all[pane] == text) return
            all[pane] = text
        }
        runCatching { PairingScoped.set(PairingScoped.AGENT_DRAFTS, pairingId, if (all.isEmpty()) null else JsonValue.wrap(all).text) }
    }

    private val blanks = HashMap<String, FieldSelection>()

    /** The blank selected in a saved draft, for the composer that loads it next. */
    fun giveBlank(pairingId: String?, pane: String, blank: FieldSelection) { blanks[keptKey(pairingId, pane)] = blank }

    fun takeBlank(pairingId: String?, pane: String): FieldSelection? = blanks.remove(keptKey(pairingId, pane))

    /** An upload that ends after the composer has gone lands in the kept draft.
     *  Attachments are shared objects, so a path set on one shows in both;
     *  only a dropped one needs taking out here. */
    fun drop(pairingId: String?, pane: String, id: String) {
        val k = keptKey(pairingId, pane)
        val draft = kept[k] ?: return
        val list = draft.second.filter { it.id != id }
        if (draft.first.isEmpty() && list.isEmpty()) kept.remove(k) else kept[k] = draft.first to list
    }
}

// MARK: - Alma busy

/** The busy sprite sheet (768×384), decoded once for the process.
 *  `imageResource` decodes again for every new composition of its call
 *  site, so every agent chat opened while its agent worked decoded the PNG
 *  on the main thread (PM-392). */
internal object AlmaBusySheet {
    @Volatile private var sheet: ImageBitmap? = null
    fun get(res: android.content.res.Resources): ImageBitmap =
        sheet ?: ImageBitmap.imageResource(res, R.drawable.alma_busy).also { sheet = it }
}

/** Alma at her laptop, typing away: 32 frames of a 4-second loop, laid
 *  out 8 by 4 on one sheet. Still on the first frame with visual effects
 *  off or under Remove animations. */
@Composable
fun AlmaBusy(side: Dp = 24.dp, modifier: Modifier = Modifier) {
    val res = androidx.compose.ui.platform.LocalContext.current.resources
    val sheet = remember { AlmaBusySheet.get(res) }
    val still = me.yetone.alma.design.plainEffects
    var frame by remember { mutableIntStateOf(0) }
    val shown = rememberOnScreen()
    LaunchedEffect(still) {
        if (still) { frame = 0; return@LaunchedEffect }
        // Eight a second, woken for each one (a frame callback every vsync
        // kept the app up at the display's rate for an 8 fps sprite).
        while (true) {
            shown.onScreen()
            ambientFrame(Ambient.Move) { frame = ((System.currentTimeMillis() / 125) % 32).toInt() }
            kotlinx.coroutines.delay(125 - System.currentTimeMillis() % 125)
        }
    }
    Box(
        modifier.size(side).drawBehind {
            val fw = sheet.width / 8
            val fh = sheet.height / 4
            val f = frame
            drawImage(
                sheet,
                srcOffset = IntOffset((f % 8) * fw, (f / 8) * fh),
                srcSize = IntSize(fw, fh),
                dstSize = IntSize(size.width.toInt(), size.height.toInt()),
                filterQuality = FilterQuality.High,
            )
        },
    )
}

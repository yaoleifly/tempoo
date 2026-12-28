package me.yetone.alma.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Motion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Theme
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import me.yetone.alma.design.semibold
import me.yetone.alma.lead.LeadL
import me.yetone.alma.markdown.MarkdownText
import me.yetone.alma.support.Haptics

/**
 * Alma writes to a lead's chat when its threads stop (`<lead-report>`) and to
 * a commander's as its operation goes (`<legion-op>`). The agent must get
 * those as a message, and its transcript has them as one the user sent; but
 * the user never typed them, so they are no bubble of theirs. Each is a quiet
 * chip in the middle, named for what it brings, with the threads' last words
 * under it (X: KoKoQwQ46). Twins: RelayNote.swift, relay_note.go.
 */
data class RelayNote(
    /** From an operation; otherwise a lead's report. */
    val fromOperation: Boolean = false,
    /** The operation's opening brief. */
    val isBrief: Boolean = false,
    val threads: List<Thread> = emptyList(),
    /** An operation's words, or a report worded another way. */
    val body: String = "",
) {
    /** One thread in a lead's report. [state]: a lead's states (LeadL.state).
     *  [body]: its last reply, what it asks, its pull request. */
    data class Thread(val number: String, val title: String, val state: String, val body: String = "")

    /** What the chip says. */
    val title: String
        get() = when {
            isBrief -> LeadL.noteBrief
            fromOperation -> LeadL.noteUpdate
            threads.size == 1 -> "${threads[0].title} · ${LeadL.state(threads[0].state)}"
            threads.size > 1 -> LeadL.noteThreads(threads.size)
            else -> LeadL.noteReport
        }

    companion object {
        private const val REPORT_OPEN = "<lead-report>"
        private const val REPORT_CLOSE = "</lead-report>"
        private const val OP_OPEN = "<legion-op "
        private const val OP_CLOSE = "</legion-op>"
        private const val BRIEF_START = "You command the squad "

        private val head = Regex("""^#(\d+) "(.*)" \([^()]*(?:\([^()]*\)[^()]*)*\) (is starting|is working|needs the user \(a permission prompt or a question\)|finished|stopped with an error|stopped|was stopped|is gone \(its chat was closed\))\.$""")
        private val count = Regex("""^<lead-report> (?:A thread|(\d+) threads) of yours stopped\.""")
        private val pull = Regex("""^PR #\d+ (?:merged|closed|draft|open)[^(]*\(https?://""")
        private val op = Regex("""^<legion-op id="[^"]*">\n?""")

        private fun state(words: String) = when (words) {
            "is starting" -> "starting"
            "is working" -> "working"
            "finished" -> "done"
            "stopped" -> "idle"
            "stopped with an error" -> "error"
            "was stopped" -> "stopped"
            "is gone (its chat was closed)" -> "missing"
            else -> "needs_you"
        }

        private class Kept(val note: RelayNote?)
        private val kept = me.yetone.alma.support.Lru<String, Kept>(256)

        /** Whether a text could be a note at all: every message is asked. */
        private fun starts(text: String): Boolean {
            val i = text.indexOfFirst { !it.isWhitespace() }
            return i >= 0 && (text.startsWith(REPORT_OPEN, i) || text.startsWith(OP_OPEN, i))
        }

        /** The note a message is, null for one the user wrote. The whole
         *  message must be Alma's: words before or after it are the user's. */
        fun of(text: String): RelayNote? {
            if (!starts(text)) return null
            val t = text.trim()
            return kept.getOrPut(t) { Kept(if (t.startsWith(OP_OPEN)) operation(t) else report(t)) }.note
        }

        /** The note an Alma chat's message is, null for one with anything of
         *  the user's own (a file, a voice note, more words). */
        fun of(message: ChatMessage): RelayNote? {
            if (message.role != MessageRole.User || !starts(message.plainText) || message.metadata.voice != null) return null
            if (message.parts.any { it.kind == PartKind.File }) return null
            if (message.parts.count { it.kind == PartKind.Text && !it.text.isNullOrBlank() } != 1) return null
            return of(message.plainText)
        }

        /** A sent message as a list names it: a note by its title. */
        fun shown(text: String): String {
            if (!starts(text)) return text
            return (of(text) ?: cut(text))?.title ?: text
        }

        private fun report(t: String): RelayNote? {
            if (!t.endsWith(REPORT_CLOSE)) return null
            val inner = t.removePrefix(REPORT_OPEN).removeSuffix(REPORT_CLOSE).trim()
            val lines = inner.split("\n")
            // The last two lines are the count still at work and what the
            // lead is to do next: words for the lead.
            var end = lines.size
            for (i in lines.size - 1 downTo maxOf(1, lines.size - 3)) {
                if (lines[i] == "No other thread is working." || lines[i].endsWith(" still working.")) { end = i; break }
            }
            val threads = mutableListOf<Thread>()
            val said = mutableListOf<String>()
            fun flush() {
                if (threads.isNotEmpty()) threads[threads.lastIndex] = threads.last().copy(body = said(said))
                said.clear()
            }
            for (i in 1 until end) {
                val m = if (lines[i - 1].isEmpty()) head.find(lines[i]) else null
                if (m == null) { said.add(lines[i]); continue }
                flush()
                threads.add(Thread(m.groupValues[1], m.groupValues[2], state(m.groupValues[3])))
            }
            flush()
            // Another version's wording: what it says, whole.
            return RelayNote(threads = threads, body = if (threads.isEmpty()) inner else "")
        }

        /** A thread's part of a report without the labels it carries for the lead. */
        private fun said(lines: List<String>): String = lines.mapNotNull {
            when (it) {
                "Its last reply:" -> null
                "It asks the user:" -> ""
                // Alma's own line on the pull request, not a part of a list
                // that ends the reply.
                else -> if (pull.containsMatchIn(it)) "\n$it" else it
            }
        }.joinToString("\n").trim()

        /** One or more operation messages sent together. */
        private fun operation(text: String): RelayNote? {
            var t = text
            val parts = mutableListOf<String>()
            while (t.isNotEmpty()) {
                val open = op.find(t)?.value ?: return null
                val close = t.indexOf(OP_CLOSE, open.length)
                if (close < 0) return null
                t.substring(open.length, close).trim().let { if (it.isNotEmpty()) parts.add(it) }
                t = t.substring(close + OP_CLOSE.length).trim()
            }
            val body = parts.joinToString("\n\n")
            return RelayNote(fromOperation = true, isBrief = body.startsWith(BRIEF_START), body = body)
        }

        /** A note whose end is missing, as far as its title goes: the
         *  computer lists the messages of a chat's rail by their first 400
         *  characters. */
        private fun cut(text: String): RelayNote? {
            val t = text.trim()
            op.find(t)?.let { open ->
                if (OP_CLOSE in t) return null
                return RelayNote(fromOperation = true, isBrief = t.substring(open.value.length).trim().startsWith(BRIEF_START))
            }
            val m = count.find(t) ?: return null
            if (REPORT_CLOSE in t) return null
            if (m.groupValues[1].isNotEmpty()) {
                val n = m.groupValues[1].toIntOrNull()?.coerceAtMost(999) ?: 999
                return RelayNote(threads = List(n) { Thread("${it + 1}", "", "idle") })
            }
            val h = t.split("\n").getOrNull(2)?.let { head.find(it) } ?: return RelayNote()
            return RelayNote(threads = listOf(Thread(h.groupValues[1], h.groupValues[2], state(h.groupValues[3]))))
        }
    }
}

/** The chip, centred in the column, and its card on a tap. */
@Composable
fun RelayNoteRow(note: RelayNote, initiallyOpen: Boolean = false) {
    var open by remember { mutableStateOf(initiallyOpen) }
    val turn by animateFloatAsState(if (open) 180f else 0f, tween(200, easing = Motion.move), label = "relay-chevron")
    val shape = RoundedCornerShape(14.dp)
    Column(
        Modifier.fillMaxWidth().animateContentSize(Motion.settleSize),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        CompositionLocalProvider(LocalContentColor provides Theme.Text.secondary) {
            Row(
                Modifier
                    .clip(CircleShape)
                    .background(Theme.Surface.code)
                    .pressable(scale = 1f, dim = 0.5f) {
                        Haptics.selection()
                        open = !open
                    }
                    .semantics(mergeDescendants = true) { contentDescription = note.title }
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Sym(if (note.fromOperation) "flag" else "point.3.connected.trianglepath.dotted", IosFont.caption.medium)
                // A thread's own title, not looked up in the UI language.
                Text(
                    note.title, Modifier.weight(1f, fill = false),
                    style = IosFont.caption.semibold, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                Sym("chevron.down", IosFont.caption2.semibold, Theme.Text.tertiary, Modifier.rotate(turn))
            }
        }
        AnimatedVisibility(open, enter = fadeIn(tween(200, easing = Motion.enter)), exit = fadeOut(tween(150, easing = Motion.enter))) {
            Column(
                Modifier.padding(top = 8.dp).fillMaxWidth().clip(shape)
                    .background(Theme.Surface.code.copy(alpha = 0.5f))
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                CompositionLocalProvider(LocalContentColor provides Theme.Text.secondary) {
                    if (note.threads.isEmpty()) MarkdownText(note.body)
                    for (t in note.threads) {
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                Text(t.title, Modifier.weight(1f).alignByBaseline(), color = Theme.Text.primary, style = IosFont.subheadline.semibold)
                                Text(LeadL.state(t.state), Modifier.alignByBaseline(), color = Theme.Text.tertiary, style = IosFont.caption, maxLines = 1)
                            }
                            if (t.body.isNotEmpty()) MarkdownText(t.body)
                        }
                    }
                }
            }
        }
    }
}

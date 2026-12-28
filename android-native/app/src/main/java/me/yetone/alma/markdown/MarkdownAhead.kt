package me.yetone.alma.markdown

import androidx.compose.runtime.Composable
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFontFamilyResolver
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.MultiParagraphIntrinsics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextDirection
import androidx.compose.ui.unit.Density
import me.yetone.alma.chat.ChatMessage
import me.yetone.alma.chat.LiveProseMemo
import me.yetone.alma.chat.LiveTranslator
import me.yetone.alma.chat.MessageRole
import me.yetone.alma.chat.PartKind
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.support.Lru
import me.yetone.alma.support.readableEverywhere
import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.node.FencedCodeBlock
import org.commonmark.node.Heading
import org.commonmark.node.Node
import org.commonmark.node.Paragraph

/**
 * Does off the main thread what a reply's first drawing does inside a
 * frame: splits and parses its markdown, colours its code, tells its
 * language, and measures its words once so the text engine has them. All of
 * it is kept by text (the memos MarkdownText and LiveProse read anyway), so
 * a page built after it only looks things up.
 *
 * For the end of a conversation, which is what opening one shows: a finger
 * resting on its row ([me.yetone.alma.design.beforeTap]) and a page read from
 * disk or the computer both come here (postmortem/422).
 */
object MarkdownAhead {
    /** What the measured widths and the code's colours depend on. */
    class Look(val dark: Boolean, val density: Density, val fonts: FontFamily.Resolver)

    @Volatile var look: Look? = null

    /** Under the app's theme: keeps [look] as it is on screen. */
    @Composable
    fun KeepLook() {
        val dark = LocalDark.current
        val density = LocalDensity.current
        val fonts = LocalFontFamilyResolver.current
        SideEffect {
            val l = look
            if (l == null || l.dark != dark || l.density != density || l.fonts !== fonts) look = Look(dark, density, fonts)
        }
    }

    /** What has been read ahead, for which look. */
    private val done = Lru<Pair<String, Look>, Unit>(64)

    /** Replies read ahead: a phone shows two or three at the end of a chat. */
    private const val REPLIES = 4

    /** Alma's chats: the last replies' text. */
    fun conversation(messages: List<ChatMessage>) {
        var left = REPLIES
        for (m in messages.asReversed()) {
            if (left == 0) return
            if (m.role != MessageRole.Assistant || m.metadata.isCompactionSummary) continue
            var any = false
            for (p in m.parts) if (p.kind == PartKind.Text && p.text.isNotEmpty()) {
                reply(me.yetone.alma.chat.MessageText.replyWords(p.text))
                any = true
            }
            if (any) left--
        }
    }

    /** An agent's chat: the last replies' text. */
    fun replies(texts: Sequence<String>) = texts.filter { it.isNotEmpty() }.take(REPLIES).forEach(::reply)

    fun reply(text: String) {
        // One too long for a row is shown in pieces, the last ones at the foot.
        val shown = if (LongText.head(text) == null) listOf(text) else LongText.rows(text)?.takeLast(2) ?: return
        for (t in shown) {
            // Read ahead already, for the look that is still on screen.
            val l = look
            if (l != null && done.get(t to l) != null) continue
            runCatching { piece(t, l) }
            if (l != null) done.getOrPut(t to l) {}
        }
    }

    private fun piece(text: String, look: Look?) {
        val onDemand = !LiveTranslator.active && !LiveTranslator.same
        for (block in MdCache.blocks(text)) when (block.kind) {
            // Laid out a few rows at a time as they are drawn: only the colours are made here.
            MdKind.Code -> if (look != null) parseFence(block.text).let { (language, code) -> CodePaint.ahead(code, language, look.dark) }
            MdKind.Prose -> {
                if (onDemand) LiveProseMemo.foreign(block.text, LiveTranslator.source, LiveTranslator.target)
                val doc = MdCache.doc(block.text)
                if (look != null) measure(doc, look)
            }
            else -> {}
        }
    }

    private fun code(fence: String, look: Look?) {
        val (language, code) = parseFence(fence)
        if (look == null || code.length > 20_000) return
        look.measure(MdCache.highlighted(code, language, look.dark), IosFont.code)
    }

    private fun measure(parent: Node, look: Look) {
        var n = parent.firstChild
        while (n != null) {
            when (n) {
                is Paragraph -> look.measure(measuredText(n), paragraphStyle)
                is TableBlock -> look.table(n)
                is Heading -> look.measure(measuredText(n), headingStyle(n.level))
                is FencedCodeBlock -> code(fenceText(n), look)
                else -> measure(n, look)
            }
            n = n.next
        }
    }

    private fun Look.table(table: TableBlock) =
        readableEverywhere { TableWords.ahead(table, density, fonts, TableWords.Look(Theme.accent(dark), Theme.Surface.inlineCode(dark))) }

    private fun Look.measure(text: AnnotatedString, style: TextStyle) {
        if (text.isEmpty() || text.length > 4_000) return
        // The first text measured in the process makes a state of Compose's own
        // (whether the emoji font has loaded). Made here, it must not be newer
        // than a frame being composed on the main thread (postmortem/462).
        readableEverywhere {
            MultiParagraphIntrinsics(text, style.copy(textDirection = TextDirection.Ltr), emptyList(), density, fonts).maxIntrinsicWidth
        }
    }
}

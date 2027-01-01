// A bot room or a bot's DM reads like a messenger (Feishu, iMessage): plain
// bubbles either side, a name only over the first of a run, and a time where
// the conversation paused. No reasoning fold, no tool card, no step list, no
// activity bar: a room bot's work stays on the Mac.
//
// The rules — which messages draw a row, how runs group, where a time
// separator lands — are plain functions up here so they can be tested
// without a screen (BotIMChatTest).

package me.yetone.alma.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import me.yetone.alma.app.LocalApp
import me.yetone.alma.support.Haptics
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.contextMenuAnchor
import me.yetone.alma.design.rememberContextMenuAnchor
import me.yetone.alma.design.semibold
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.SendFlightBubble
import me.yetone.alma.design.sendFlightTarget
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.personal.BotAuthorMeta
import me.yetone.alma.personal.BotAvatarCircle
import me.yetone.alma.personal.HerdrChatMade
import me.yetone.alma.personal.PersonalHerdrCard
import me.yetone.alma.support.RemoteImage

/** One message of the messenger stream. */
data class BotIMRow(
    val message: ChatMessage,
    /** The words the bubble shows: text parts only, tool chatter stripped. */
    val text: String,
    /** A greeting at Christmas: the bubble hangs a stocking (Christmas.kt). */
    val stocking: Boolean = false,
    /** The pictures and files the bubble carries. */
    val files: List<Part>,
    /** The reader's own message: right-aligned, the chat's user bubble, no avatar. */
    val self: Boolean,
    /** The herdr chats a bot's reply handed work to or pointed at, drawn as
     *  cards under the bubble: the line `alma herdr new|send|card` prints is
     *  in a tool output, which these threads never draw (yetone, 12-22: the
     *  main conversation, now Alma's DM, lost them). */
    val chats: List<HerdrChatMade> = emptyList(),
    /** Interactive artifact cards (widgetRenderer / `alma send widget`) emitted by the bot. */
    val widgets: List<Part> = emptyList(),
    /** The bot that wrote it, for the avatar and the name row. */
    val author: BotAuthorMeta?,
    /** The first of its run: it carries the avatar and the name. */
    val head: Boolean,
    /** The last of its run: its bubble keeps the tightened corner. */
    val tail: Boolean,
    /** Room above this row, in dp: 4 inside a run, 16 between runs. */
    val gap: Int,
    /** "15:49" over the row where the conversation paused, else null. */
    val stamp: String?,
)

object BotIMChat {
    /** Same sender, no pause: one run. */
    const val RUN_GAP_SECONDS = 120L
    /** A pause longer than this earns a time separator. */
    const val STAMP_GAP_SECONDS = 300L

    /** A gap inside a run of one sender's messages. */
    const val GAP_IN_RUN = 4
    /** A gap between runs — a new speaker, or a pause. */
    const val GAP_BETWEEN = 16

    /** A room's face and the gap after it, in dp. */
    const val FACE = 24
    const val FACE_GAP = 8
    /** What stays clear beside a bot's bubble, and beside the reader's own,
     *  in dp: the main conversation's (PersonalBubble, UserRow). */
    const val CLEAR_THEIRS = 40
    const val CLEAR_MINE = 48

    /**
     * A bubble's widest, in dp, in a column [column] wide: as wide as the
     * main conversation's, less the face in a room. It was 72% of the
     * column, so on a phone a short reply took a line more than the same
     * words in the main conversation (X: @zzzjjyxx).
     */
    fun bubbleMax(column: Float, self: Boolean, group: Boolean): Float {
        val clear = if (self) CLEAR_MINE else if (group) CLEAR_THEIRS + FACE + FACE_GAP else CLEAR_THEIRS
        return (column - clear).coerceAtLeast(0f)
    }

    private val stampFormat = DateTimeFormatter.ofPattern("HH:mm")

    /**
     * A bot's reply that carries Markdown (bold, a table, a list, a code
     * span, an HTML tag such as a stray `</p>`) draws through the chat's
     * Markdown renderer, as in Alma's normal chat; plain words keep the
     * light bubble text with its @mention chips. Same cue as desktop's
     * botIMMarkdownRe and iOS's BotIMLayout.readsAsMarkdown
     * (X: @MindfulReturn).
     */
    fun readsAsMarkdown(text: String): Boolean = markdownCue.containsMatchIn(text)

    private val markdownCue = Regex(
        """^\s*\|.*\|\s*$|`|\]\(|\*\*|__|~~|</?[A-Za-z][A-Za-z0-9-]*(?:\s[^<>]*)?/?>|^\s{0,3}(?:#{1,6}\s|[-*+]\s|\d+[.)]\s|>)""",
        RegexOption.MULTILINE,
    )

    /**
     * One row per message (null where the message draws nothing: a reply
     * that is only tool calls, a step start, a machine notice), so the list
     * keeps its message-for-item indexing.
     */
    fun rows(messages: List<ChatMessage>, zone: ZoneId = ZoneId.systemDefault(), room: Boolean = false): List<BotIMRow?> {
        val out = ArrayList<BotIMRow?>(messages.size)
        // The last message that drew a row: a tool-only reply between two of
        // a bot's messages leaves them one run.
        var prev: ChatMessage? = null
        var prevKey = ""
        for (m in messages) {
            val text = visibleText(m)
            val files = files(m)
            val chats = if (m.role == MessageRole.Assistant) HerdrChatMade.find(m.parts) else emptyList()
            val widgets = if (m.role == MessageRole.Assistant) m.parts.filter { it.widgetHTML != null } else emptyList()
            val stocking = Christmas.marked(m)
            // A voice note, or a reply read aloud, is a bubble even with no
            // words (Discord: October); a reply that only ran `alma herdr`
            // or sent a widget card draws as its cards.
            if (m.role == MessageRole.System || hidden(m) || (text.isEmpty() && files.isEmpty() && m.metadata.voice == null && chats.isEmpty() && widgets.isEmpty() && !stocking)) {
                out.add(null)
                continue
            }
            val key = senderKey(m, room)
            val before = prev
            val gapSeconds = if (before == null) Long.MAX_VALUE else Duration.between(before.createdAt, m.createdAt).seconds
            val stamp = if (before == null || gapSeconds > STAMP_GAP_SECONDS || dayChanged(before.createdAt, m.createdAt, zone)) {
                stampLabel(m.createdAt, zone)
            } else {
                null
            }
            val same = before != null && stamp == null && key == prevKey && gapSeconds <= RUN_GAP_SECONDS
            out.add(
                BotIMRow(
                    message = m,
                    text = text,
                    stocking = stocking,
                    files = files,
                    self = m.role == MessageRole.User,
                    chats = chats,
                    widgets = widgets,
                    author = if (m.role == MessageRole.Assistant) BotAuthorMeta.from(m.metadata.raw["botAuthor"]) else null,
                    head = !same,
                    tail = true,
                    gap = if (same) GAP_IN_RUN else GAP_BETWEEN,
                    stamp = stamp,
                )
            )
            prev = m
            prevKey = key
        }
        // The tightened corner lands once, on a run's last bubble.
        var nextHead = true
        for (i in out.indices.reversed()) {
            val row = out[i] ?: continue
            out[i] = row.copy(tail = nextHead)
            nextHead = row.head
        }
        return out
    }

    /** What the chat list hides draws no bubble either, as on iOS
     *  (BotIMLayout.draws) and desktop (botIMVisible): a compaction's summary
     *  and indicator, a silent or repeated reply, and the Mac's reminder to
     *  keep a promise (personalNudge), whose "[System: Your last message
     *  told the user…" showed as the user's own bubble (Discord: junjie), and
     *  startup recovery's envelope (RecoveryMessage.kt), whose "[System: The
     *  app was restarted…" did the same (yetone, 12-22). */
    fun hidden(m: ChatMessage): Boolean =
        m.metadata.isCompactionSummary || m.metadata.isCompactionIndicator || m.isSilentReply || m.isHiddenRepeat ||
            (m.role == MessageRole.User && m.metadata.raw["personalNudge"]?.bool == true) || m.isRecoveryInjected

    /** The words a bubble shows: text parts (and a completion's answer), with
     *  the model's tool-placeholder lines taken out. */
    fun visibleText(m: ChatMessage): String =
        m.parts
            .mapNotNull { p ->
                when {
                    p.kind == PartKind.Text -> p.text
                    p.isCompletion -> p.completionResult
                    else -> null
                }
            }
            .map { if (m.role == MessageRole.Assistant) Christmas.words(it) else it }
            .joinToString("\n\n")
            .let { MessageText.stripToolPlaceholderLines(it) }
            .trim()

    /** The pictures and files a bubble carries, in the order sent. */
    fun files(m: ChatMessage): List<Part> = m.parts.filter { it.kind == PartKind.File }

    /** Who wrote it, for the grouping rules: the two sides of the room, and
     *  one key per bot. In a [room] it is also what the reply was written
     *  with, as the run's head names both. */
    fun senderKey(m: ChatMessage, room: Boolean = false): String {
        if (m.role == MessageRole.User) return "self"
        if (m.role == MessageRole.System) return "system"
        val author = BotAuthorMeta.from(m.metadata.raw["botAuthor"])
        return if (author != null) "bot:" + author.botId + (author.ran?.takeIf { room }?.let { "\n$it" } ?: "") else "assistant"
    }

    /** "15:49", the separator's one line. */
    fun stampLabel(at: Instant, zone: ZoneId): String = stampFormat.format(at.atZone(zone))

    private fun dayChanged(a: Instant, b: Instant, zone: ZoneId): Boolean =
        a.atZone(zone).toLocalDate() != b.atZone(zone).toLocalDate()
}

// MARK: - The stream

/** One message of a bot room (`group`: others carry an avatar and a name) or
 *  of a bot's DM (no avatar, no name, the tail corner on the other side).
 *  [live]: the bot is still writing it. */
@Composable
fun BotIMRowView(row: BotIMRow, group: Boolean, live: Boolean = false) {
    val thread = LocalThread.current
    val message = row.message
    // A bubble that can be answered: in a thread, and already on the Mac.
    val actionable = thread != null && !message.isOptimistic
    var menu by remember { mutableStateOf(false) }
    var selecting by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    Column(Modifier.fillMaxWidth().padding(top = row.gap.dp)) {
        row.stamp?.let { stamp ->
            Box(Modifier.fillMaxWidth().padding(bottom = 12.dp), contentAlignment = Alignment.Center) {
                T(stamp, IosFont.caption2, Theme.Text.tertiary, maxLines = 1)
            }
        }
        // A swipe to the left replies to the bubble, as in the chat.
        SwipeToReply(
            enabled = actionable && thread?.editing == null,
            onReply = { thread?.beginReply(message, row.text) },
            modifier = Modifier.fillMaxWidth(),
        ) {
        BoxWithConstraints(Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter)) {
            val bubbleMax = BotIMChat.bubbleMax(maxWidth.value, row.self, group).dp
            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = if (row.self) Arrangement.End else Arrangement.Start,
                verticalAlignment = Alignment.Top,
            ) {
                if (group && !row.self) {
                    val author = row.author
                    if (row.head && author != null) {
                        BotAvatarCircle(
                            avatar = author.avatar,
                            colorHex = author.color,
                            size = BotIMChat.FACE.dp,
                            seed = author.slug.ifEmpty { author.name },
                        )
                    } else {
                        // The run's later bubbles line up under the head's.
                        Spacer(Modifier.size(BotIMChat.FACE.dp))
                    }
                    Spacer(Modifier.width(BotIMChat.FACE_GAP.dp))
                }
                Column(
                    // A herdr or widget card keeps 40dp clear at its end; the room lets
                    // it show wider than a short bubble.
                    Modifier.widthIn(max = if (row.chats.isEmpty() && row.widgets.isEmpty()) bubbleMax else bubbleMax + 40.dp),
                    horizontalAlignment = if (row.self) Alignment.End else Alignment.Start,
                ) {
                    val author = row.author
                    if (group && !row.self && row.head && author != null) {
                        Row(
                            Modifier.padding(start = 2.dp, bottom = 4.dp),
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            T(author.name, IosFont.caption, Theme.Text.secondary, Modifier.alignByBaseline(), maxLines = 1)
                            // The harness and the model it was written with: a
                            // room said only who (X: @ycyc0421).
                            author.ran?.let {
                                T(it, IosFont.caption2, Theme.Text.tertiary, Modifier.weight(1f, fill = false).alignByBaseline(), maxLines = 1)
                            }
                        }
                    }
                    if (row.text.isNotEmpty() || row.stocking || row.files.isNotEmpty() || message.metadata.voice != null) {
                        IMBubble(row, group, live, Modifier.widthIn(max = bubbleMax).contextMenuAnchor(anchor).longPressMenu { menu = true })
                    }
                    row.chats.forEach { Box(Modifier.padding(top = 6.dp)) { PersonalHerdrCard(it) } }
                    row.widgets.forEach { part ->
                        part.widgetHTML?.let { html ->
                            Box(Modifier.fillMaxWidth().padding(top = 6.dp)) { WidgetView(part, html) }
                        }
                    }
                    // The emoji put on it, under the bubble; a tap takes one off.
                    if (message.metadata.reactions.isNotEmpty()) {
                        Box(Modifier.padding(top = 4.dp)) { ReactionChips(message) }
                    }
                }
            }
        }
        }
    }
    if (anchor.nearing || menu) {
        // The bubble's long press: when it was sent, the emoji row, Reply and
        // Quote…, then Copy, Select Text and Share. Before, it did nothing.
        val items = buildList {
            if (!message.isOptimistic) add(MenuItem(me.yetone.alma.personal.ReplyTime.label(message.createdAt), header = true))
            if (actionable) {
                add(MenuItem("Reply", "arrowshape.turn.up.left") {
                    Haptics.selection()
                    thread?.beginReply(message, row.text)
                })
                if (row.text.isNotEmpty()) add(quoteMenuItem { selecting = true })
                add(MenuItem.Divider)
            }
            addAll(MessageMenu(row.text) { selecting = true })
        }
        MessageContextMenu(
            { menu }, items, alignEnd = row.self, anchor = anchor, onDismiss = { menu = false },
            header = if (actionable) { d -> ReactionPalette(message, d) } else null,
        ) {
            MessagePreview(row.text, user = row.self)
        }
    }
    if (selecting) {
        SelectTextSheet(
            row.text,
            onQuote = if (actionable) { s -> thread?.beginReply(message, s) } else null,
        ) { selecting = false }
    }
}

/** Who wrote the message a reply quotes: nobody named for your own words
 *  (the bar marks the quote), else the bot that wrote it — its author, or
 *  the bot whose 1:1 this is. */
@Composable
private fun quoteName(reply: ReplyTo): String? {
    if (reply.role == MessageRole.User) return null
    val thread = LocalThread.current
    val original = thread?.messages?.firstOrNull { it.id == reply.messageId }
    BotAuthorMeta.from(original?.metadata?.raw?.get("botAuthor"))?.name?.takeIf { it.isNotEmpty() }?.let { return it }
    val app = LocalApp.current
    thread?.threadId?.let { id -> app?.bots?.dmBot(id)?.name?.takeIf { it.isNotEmpty() }?.let { return it } }
    return "Alma"
}

/** The message a reply answers, at the top of the reply's bubble: a bar,
 *  who wrote it and two lines of it. A tap scrolls to the original and
 *  flashes it; once it is gone from the list it is just a quote. */
@Composable
private fun IMQuote(reply: ReplyTo, self: Boolean) {
    val thread = LocalThread.current
    val listed = thread?.isListed(reply.messageId) == true
    val name = quoteName(reply)
    val ink = Theme.accent
    val body = Theme.Text.secondary
    val fill = Theme.Text.primary.copy(alpha = 0.06f)
    Row(
        Modifier
            .alpha(if (listed) 1f else 0.75f)
            .clip(RoundedCornerShape(8.dp))
            .background(fill)
            .clickable(enabled = listed) { Haptics.selection(); thread?.jump(reply.messageId) }
            .height(IntrinsicSize.Min)
            .semantics { contentDescription = "Reply to ${name ?: "your message"}: ${reply.excerpt}" },
    ) {
        Box(Modifier.padding(vertical = 5.dp).padding(start = 6.dp).width(3.dp).fillMaxHeight().clip(RoundedCornerShape(50)).background(ink.copy(alpha = 0.7f)))
        Column(Modifier.padding(start = 8.dp, end = 10.dp, top = 5.dp, bottom = 5.dp), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            if (name != null) T(name, IosFont.caption.semibold, ink, maxLines = 1)
            T(reply.excerpt.ifEmpty { "Attachment" }, IosFont.caption, body, maxLines = 2)
        }
    }
}

/** The type of a bubble's words. */
private val imType: TextStyle get() = IosFont.footnote.copy(fontSize = 14.sp, lineHeight = 21.sp)

/** What a message just sent here flies into (SendFlight): the reader's own
 *  bubble, as [IMBubble] draws it. */
internal val imFlight: SendFlightBubble
    @Composable get() = SendFlightBubble(12.dp, 8.dp, 14.dp, Theme.Bubble.user, imType)

/** The words on their way there. */
@Composable
internal fun IMFlyingWords(text: String, lineHeight: TextUnit) {
    androidx.compose.material3.Text(text, color = Theme.Bubble.userText, style = imType.copy(lineHeight = lineHeight))
}

@Composable
private fun IMBubble(row: BotIMRow, group: Boolean, live: Boolean, modifier: Modifier = Modifier) {
    // A bot's words are written out as they come and the bubble grows with
    // them, instead of a block dropped in whole after the wait (PacedText.kt;
    // Discord: fan). It never shows empty: the first letter is there at once.
    val id = row.message.id
    val clock = remember { me.yetone.alma.markdown.WritingClock() }
    val shown = if (row.self || row.text.isEmpty()) row.text else {
        rememberPacedText("$id/im", row.text, live, reply = id, watchedIn = id, clock = clock)
            .ifEmpty { row.text.substring(0, row.text.offsetByCodePoints(0, 1)) }
    }
    // The reader's own bubble is the chat's user bubble (Theme.Bubble), not
    // the accent: in dark mode that is a near-white, and a long message
    // glared beside the stream's dark bubbles (yetone, 2026-12-22).
    val fill = if (row.self) Theme.Bubble.user else Theme.Surface.card
    val ink = if (row.self) Theme.Bubble.userText else Theme.Text.primary
    // A room's others tighten the corner towards their avatar (bottom left);
    // a DM, with no avatar, tightens the other side. Once per run.
    val shape = RoundedCornerShape(
        topStart = 14.dp,
        topEnd = 14.dp,
        bottomStart = if (group && !row.self && row.tail) 4.dp else 14.dp,
        bottomEnd = if (!group && !row.self && row.tail) 4.dp else 14.dp,
    )
    // The composer's words fly into the reader's own bubble; under a quote
    // only the words do, and the bubble round them shows at once.
    val flightKey = if (row.self) row.message.sendKey else null
    val quoted = row.message.metadata.replyTo != null
    Column(
        modifier.sendFlightTarget(if (quoted) null else flightKey)
            .clip(shape).background(fill).padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        row.message.metadata.replyTo?.let { IMQuote(it, row.self) }
        row.message.metadata.voice?.let { VoiceCapsule(it, ink, fill) }
        row.files.forEachIndexed { k, p ->
            androidx.compose.runtime.key(p.id) {
                if (p.isPicture) {
                    messagePictureAt(row.files, k)?.let {
                        Box(Modifier.clip(RoundedCornerShape(12.dp))) { RemoteImage(it.url, parts = it.parts) }
                    }
                } else {
                    ChatFilePart(p)
                }
            }
        }
        if (row.stocking) ChristmasStocking()
        if (!row.self && BotIMChat.readsAsMarkdown(row.text)) {
            // The chat's renderer sets its body at 17sp; the bubble's words
            // are 14sp, so scale the type (not the layout) to match.
            val d = androidx.compose.ui.platform.LocalDensity.current
            androidx.compose.runtime.CompositionLocalProvider(
                androidx.compose.ui.platform.LocalDensity provides androidx.compose.ui.unit.Density(d.density, d.fontScale * 14f / 17f),
                androidx.compose.material3.LocalContentColor provides ink,
                me.yetone.alma.markdown.LocalWritingClock provides clock.during(live || shown.length < row.text.length),
            ) {
                me.yetone.alma.markdown.MarkdownText(shown, live || shown.length < row.text.length)
            }
        } else if (row.text.isNotEmpty()) {
            val skills = row.message.metadata.slashSelectedSkills
            val text = imText(shown, skills, ink, row.self)
            androidx.compose.material3.Text(
                text,
                Modifier.sendFlightTarget(if (quoted) flightKey else null, bare = true),
                color = ink,
                style = imType,
            )
        }
    }
}

/** The bubble's words: an @mention keeps its `@name` inline, highlighted. */
@Composable
private fun imText(text: String, skills: Set<String>, ink: Color, self: Boolean): AnnotatedString {
    val parsed = remember(text, skills) { MessageText.cached(text, skills) }
    val accent = Theme.accent
    val wash = Theme.accent.copy(alpha = 0.12f)
    return remember(parsed, accent, wash) {
        buildAnnotatedString {
            for (seg in parsed.segments) {
                when (seg) {
                    is MessageText.Segment.Text -> append(seg.text)
                    is MessageText.Segment.Ref ->
                        withStyle(SpanStyle(color = accent, fontWeight = FontWeight.Medium, background = wash)) { append("@${seg.label}") }
                    is MessageText.Segment.Skill ->
                        withStyle(SpanStyle(color = accent, fontWeight = FontWeight.Medium, background = wash)) { append(seg.name) }
                }
            }
        }
    }
}

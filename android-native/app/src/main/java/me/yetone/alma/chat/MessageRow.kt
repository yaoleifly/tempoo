// One message in the transcript: the user's bubble (with the cards the
// composer wrapped around it), the assistant's reply grouped into text,
// thinking, tool rows, widgets and images, and the compaction seam.
// Port of Chat/MessageRow.swift.

package me.yetone.alma.chat

import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.key
import me.yetone.alma.artifacts.CodeSelection
import me.yetone.alma.artifacts.DiffSides
import me.yetone.alma.artifacts.codeItems
import me.yetone.alma.artifacts.diffItems
import me.yetone.alma.artifacts.rememberCode
import me.yetone.alma.artifacts.rememberDiffLook
import me.yetone.alma.artifacts.rememberDiffs
import me.yetone.alma.artifacts.rememberRowLook
import me.yetone.alma.personal.LocalPersonalChat
import me.yetone.alma.personal.typingDotsLeave
import me.yetone.alma.markdown.paragraphStyle
import androidx.compose.ui.platform.LocalDensity
import me.yetone.alma.personal.PersonalBubble
import me.yetone.alma.personal.PersonalRoutineCard
import me.yetone.alma.personal.PersonalRoutineReply
import me.yetone.alma.personal.RoutineMade
import me.yetone.alma.personal.PersonalStampView
import me.yetone.alma.personal.PersonalNotice
import me.yetone.alma.personal.PersonalNoticeBar
import me.yetone.alma.personal.HerdrChatMade
import me.yetone.alma.personal.PersonalHerdrCard
import me.yetone.alma.personal.PersonalSessionChips
import me.yetone.alma.personal.PersonalSessionRef
import me.yetone.alma.personal.isPostedWhole
import me.yetone.alma.personal.BotAuthorHeader
import me.yetone.alma.personal.BotAuthorMeta
import me.yetone.alma.personal.PersonalNoticeText
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.design.sendFlightTarget
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.iosBottomInset
import me.yetone.alma.design.ContextMenuAnchor
import me.yetone.alma.design.IosContextMenu
import me.yetone.alma.design.contextMenuAnchor
import me.yetone.alma.design.rememberContextMenuAnchor
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.graphics.Typeface
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.AbsoluteSizeSpan
import android.text.style.StyleSpan
import android.text.style.TypefaceSpan
import android.text.style.URLSpan
import android.text.util.Linkify
import android.util.TypedValue
import android.widget.TextView
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.ui.unit.sp
import me.yetone.alma.app.LocalApp
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.LocalContentColor
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.core.content.res.ResourcesCompat
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.ui.unit.em
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.BuildConfig
import me.yetone.alma.R
import me.yetone.alma.artifacts.FileKind
import me.yetone.alma.artifacts.WorkspaceRoute
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosSheet
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Motion
import me.yetone.alma.design.NavBar
import me.yetone.alma.design.NavTextButton
import me.yetone.alma.design.NavTitle
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.SpinnerSize
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.bold
import me.yetone.alma.design.medium
import me.yetone.alma.design.monospaced
import me.yetone.alma.design.pressable
import me.yetone.alma.design.pressableRow
import me.yetone.alma.design.semibold
import me.yetone.alma.markdown.LocalMarkdownSelectable
import me.yetone.alma.markdown.LocalWritingClock
import me.yetone.alma.markdown.MarkdownText
import me.yetone.alma.markdown.WritingClock
import me.yetone.alma.support.L10n
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.RemoteImage
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/** `.monospacedDigit()`. */
private val androidx.compose.ui.text.TextStyle.tabular get() = copy(fontFeatureSettings = "tnum")

/**
 * [stamped]: the personal look's centered time above this message.
 * [pats]: the pats on her face just before it (PersonalPats).
 * [turnFold]: a user message's turn, the activity segments of the replies
 * to it, which its fold-all button folds or opens (TurnFold).
 */
@Composable
fun MessageRow(message: ChatMessage, isLast: Boolean, generating: Boolean, stamped: Boolean = false, pats: List<java.time.Instant> = emptyList(), turnFold: List<TurnFold.Segment> = emptyList(), recoveryRepeat: Boolean = false, compaction: ChatMessage? = null, compactionInlined: Boolean = false, steerState: SteeringDeliveryState? = null) {
    ChatStats.rows += 1
    if (message.isSilentReply(streaming = isLast && generating && !message.isPostedWhole) || message.isHiddenRepeat) {
        // A reply of just "（无输出）" says nothing (a background run's
        // notice, or a turn the model answered with only that; held back
        // while it streams, so it never shows and then vanishes), and a
        // reply the Mac marked as restating the one before it says it
        // twice: show nothing.
        return
    } else if (message.isRecoveryInjected) {
        // Startup recovery's envelope (RecoveryMessage.kt): one chip for a
        // run of them, never the text.
        if (!recoveryRepeat) RecoveryRow()
        return
    } else if (stamped || pats.isNotEmpty()) {
        // A pat long before the message goes above its time, one just
        // before it (the check-in it started) under it.
        val early = pats.count { message.createdAt.epochSecond - it.epochSecond > 30 * 60 }
        Column(verticalArrangement = Arrangement.spacedBy(Theme.Spacing.messageGap)) {
            repeat(early) { me.yetone.alma.personal.PersonalPatLine() }
            if (stamped) PersonalStampView(message.createdAt)
            repeat(pats.size - early) { me.yetone.alma.personal.PersonalPatLine() }
            MessageBody(message, isLast, generating, turnFold, compaction, compactionInlined, steerState)
        }
    } else {
        MessageBody(message, isLast, generating, turnFold, compaction, compactionInlined, steerState)
    }
}

@Composable
/** [compaction]: one in the middle of this reply, drawn where it happened; [compactionInlined]: this indicator's reply draws it (CompactionInline). */
private fun MessageBody(message: ChatMessage, isLast: Boolean, generating: Boolean, turnFold: List<TurnFold.Segment>, compaction: ChatMessage?, compactionInlined: Boolean, steerState: SteeringDeliveryState?) {
    if (message.metadata.isCompactionSummary) {
        // Model-facing context; the indicator row is the reader's view of it.
        return
    } else if (message.role == MessageRole.User && message.metadata.raw["personalNudge"]?.bool == true) {
        // The Mac reminding Alma to keep a promise: not something the user said.
        return
    } else if (message.metadata.isCompactionIndicator) {
        if (!compactionInlined) CompactionRow(message)
        return
    }
    // A lead's report or an operation's words: Alma's, not the user's (RelayNote.kt).
    val note = remember(message) { RelayNote.of(message) }
    if (note != null) {
        val thread = LocalThread.current
        Column(
            Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            RelayNoteRow(note)
            thread?.segmentFold?.control(turnFold, foldDefaults())?.let {
                TurnFoldButton(it, Modifier.align(Alignment.End))
            }
        }
    } else {
        when (message.role) {
            MessageRole.User -> UserRow(message, generating, turnFold, steerState)
            // A message the Mac posts whole (a side reply sent while she is
            // busy, a result) is never the one being written, even when it
            // lands last in a turn that is still going.
            MessageRole.Assistant -> {
                val streaming = isLast && generating && !message.isPostedWhole
                // A reply the chat showed "Thinking…" for is watched from its
                // first frame; one drawn while its turn runs, from the next
                // (so opening a chat mid-reply doesn't write it out again).
                // Its parts that then show up finished are still written out
                // (PacedText.kt, Discord: fan).
                remember(message.id) {
                    if (isLast && !message.isPostedWhole && TextPace.awaited(message.threadId)) TextPace.watch(message.id)
                }
                LaunchedEffect(message.id, streaming) { if (streaming) TextPace.watch(message.id) }
                AssistantRow(message, streaming = streaming, generating = generating, compaction = compaction)
            }
            MessageRole.System -> {}
        }
    }
}

// MARK: - Compaction

/**
 * Where the conversation was folded: a quiet seam across the thread,
 * the summary on tap. Mirrors the desktop's CompactionDivider.
 */
@Composable
private fun CompactionRow(message: ChatMessage) {
    val meta = message.metadata
    val detail = run {
        val bits = mutableListOf<String>()
        meta.compactedMessageCount?.let { n -> if (n > 0) bits.add(if (n == 1) "1 message" else "$n messages") }
        val o = meta.originalTokens
        val c = meta.compactedTokens
        if (o != null && c != null && o > c) bits.add("${compactionTokens(o - c)} saved")
        bits.joinToString(" · ")
    }
    CompactionMark(meta.compactionSummary, detail, Modifier.padding(horizontal = Theme.Spacing.gutter))
}

/** The seam itself, in Alma's own chats and in a coding agent's. [summary] is null when it wasn't handed over. */
@Composable
internal fun CompactionMark(summary: String?, detail: String = "", modifier: Modifier = Modifier) {
    var showSummary by remember { mutableStateOf(false) }
    Row(
        modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        CompactionSeam(Modifier.weight(1f))
        CompositionLocalProvider(LocalContentColor provides Theme.Text.secondary) {
            Row(
                Modifier
                    .clip(CircleShape)
                    .background(Theme.Surface.code)
                    .pressable(enabled = summary != null, scale = 1f, dim = 0.5f) {
                        if (summary == null) return@pressable
                        Haptics.selection()
                        showSummary = true
                    }
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Sym("rectangle.compress.vertical", IosFont.caption.medium)
                T("Context compacted", IosFont.caption.semibold, maxLines = 1)
                if (detail.isNotEmpty()) T(detail, IosFont.caption, Theme.Text.tertiary, maxLines = 1)
            }
        }
        CompactionSeam(Modifier.weight(1f))
    }
    if (showSummary) {
        CompactionSummarySheet(summary ?: "", detail) { showSummary = false }
    }
}

@Composable
private fun CompactionSeam(modifier: Modifier) {
    Box(modifier.height(1.dp).background(Theme.Surface.separator))
}

/**
 * The compaction seam's twin: "Picked up where it left off", a line of
 * explanation on tap, never the injected text (RecoveryMessage.kt).
 */
@Composable
internal fun RecoveryRow() {
    var open by remember { mutableStateOf(false) }
    val turn by animateFloatAsState(if (open) 180f else 0f, tween(200, easing = me.yetone.alma.design.Motion.move), label = "recovery-chevron")
    Column(
        Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
            CompactionSeam(Modifier.weight(1f))
            CompositionLocalProvider(LocalContentColor provides Theme.Text.secondary) {
                Row(
                    Modifier
                        .clip(CircleShape)
                        .background(Theme.Surface.code)
                        .pressable(scale = 1f, dim = 0.5f) {
                            Haptics.selection()
                            open = !open
                        }
                        .padding(horizontal = 12.dp, vertical = 6.dp),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Sym("arrow.counterclockwise", IosFont.caption.medium)
                    T("Picked up where it left off", IosFont.caption.semibold, maxLines = 1)
                    Sym("chevron.down", IosFont.caption2.semibold, Theme.Text.tertiary, Modifier.rotate(turn))
                }
            }
            CompactionSeam(Modifier.weight(1f))
        }
        AnimatedVisibility(open, enter = fadeIn(tween(200, easing = me.yetone.alma.design.Motion.enter)), exit = fadeOut(tween(150, easing = me.yetone.alma.design.Motion.enter))) {
            T(
                "Alma restarted while this task was running, so it continued from where it stopped. Nothing you need to do.",
                IosFont.caption,
                Theme.Text.secondary,
                modifier = Modifier.widthIn(max = 420.dp).clip(RoundedCornerShape(10.dp)).background(Theme.Surface.code.copy(alpha = 0.5f)).padding(horizontal = 12.dp, vertical = 8.dp),
                align = TextAlign.Center,
            )
        }
    }
}

/** 3,882,723 → "3.9M tokens"; 1,657 → "1.7K tokens". */
internal fun compactionTokens(n: Int): String {
    val s = when {
        n >= 1_000_000 -> String.format(java.util.Locale.US, "%.1fM", n / 1_000_000.0).replace(".0M", "M")
        n >= 1_000 -> String.format(java.util.Locale.US, "%.1fK", n / 1_000.0).replace(".0K", "K")
        else -> "$n"
    }
    return "$s tokens"
}

@Composable
private fun CompactionSummarySheet(summary: String, detail: String, onDismiss: () -> Unit) {
    IosSheet(onDismiss, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Surface.background) {
        NavBar(
            principal = true,
            title = {
                if (detail.isNotEmpty()) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(1.dp)) {
                        T("Compacted context", IosFont.headline, Sys.label, maxLines = 1)
                        T(detail, IosFont.caption, Theme.Text.secondary, maxLines = 1)
                    }
                } else {
                    NavTitle("Compacted context")
                }
            },
            leading = { NavTextButton("Done") { onDismiss() } },
        )
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
                .padding(horizontal = Theme.Spacing.gutter, vertical = 12.dp)
                .iosBottomSafeArea(),
        ) {
            MarkdownText(summary)
        }
    }
}


enum class SteeringDeliveryState {
    Queued,
    Delivered,
    Dropped;

    companion object {
        fun resolve(message: ChatMessage, hasAssistantAfter: Boolean, generating: Boolean): SteeringDeliveryState? {
            if (message.role != MessageRole.User || message.isOptimistic) return null
            if (message.metadata.raw["steering"]?.bool != true) return null
            if (message.metadata.raw["personalBusy"]?.bool == true || message.metadata.raw["personalDispatch"] != null) return null
            return when (message.metadata.raw["steeringState"]?.string) {
                "delivered" -> Delivered
                "dropped" -> if (hasAssistantAfter || generating) Delivered else Dropped
                "queued" -> when {
                    hasAssistantAfter -> Delivered
                    generating -> Queued
                    else -> Dropped
                }
                else -> if (generating && !hasAssistantAfter) Queued else null
            }
        }

        fun states(messages: List<ChatMessage>, generating: Boolean): Map<String, SteeringDeliveryState> {
            val out = LinkedHashMap<String, SteeringDeliveryState>()
            var hasAssistantAfter = false
            for (i in messages.lastIndex downTo 0) {
                val m = messages[i]
                if (m.role == MessageRole.Assistant) {
                    hasAssistantAfter = true
                    continue
                }
                resolve(m, hasAssistantAfter, generating)?.let { out[m.id] = it }
            }
            return out
        }
    }
}

@Composable
private fun SteerDeliveryBadge(state: SteeringDeliveryState) {
    Row(
        Modifier.padding(end = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when (state) {
            SteeringDeliveryState.Queued -> {
                Box(Modifier.size(5.dp).clip(CircleShape).background(Theme.Text.tertiary))
                T("Received · waiting for model", IosFont.caption2, Theme.Text.secondary)
            }
            SteeringDeliveryState.Delivered -> {
                Sym("checkmark", 9.dp, Theme.Text.tertiary)
                T("Sent to model", IosFont.caption2, Theme.Text.tertiary)
            }
            SteeringDeliveryState.Dropped -> {
                Sym("exclamationmark.circle", 10.dp, Theme.Personal.ochre)
                T("Stopped · not sent to model", IosFont.caption2, Theme.Personal.ochre)
            }
        }
    }
}
// MARK: - User

@Composable
private fun UserRow(message: ChatMessage, generating: Boolean, turnFold: List<TurnFold.Segment>, steerState: SteeringDeliveryState?) {
    val thread = LocalThread.current
    var selecting by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    val scope = rememberCoroutineScope()
    val files = message.parts.filter { it.kind == PartKind.File }
    val skills = message.metadata.slashSelectedSkills
    val parsed = remember(message.plainText, skills) { MessageText.cached(message.plainText, skills) }
    val personal = LocalPersonalChat.current

    val canSwipeReply = SwipeReplyMetrics.canReply(
        hasThread = thread != null,
        isOptimistic = message.isOptimistic,
        isStreaming = false,
        isEditing = thread?.editing != null,
        role = message.role,
        replyText = parsed.plain,
    )

    SwipeToReply(
        enabled = canSwipeReply,
        onReply = { thread?.beginReply(message, parsed.plain) },
        modifier = Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter),
    ) {
    Row(
        Modifier.fillMaxWidth().contextMenuAnchor(anchor).longPressMenu { menu = true },
        verticalAlignment = Alignment.Bottom,
        horizontalArrangement = Arrangement.End,
    ) {
        // `Spacer(minLength: 48)`: the bubble may take what is left after
        // 48pt, no more. (A weighted Spacer is measured last and gets
        // nothing, so a long message ran edge to edge.)
        Spacer(Modifier.width(48.dp))
        Column(
            // Only a message that never left dims; one on its way looks sent
            // (the flight lands it as it will stay).
            Modifier.weight(1f, fill = false).alpha(if (thread != null && thread.unsentId == message.id) 0.7f else 1f),
            horizontalAlignment = Alignment.End,
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            message.metadata.replyTo?.let { ReplyQuote(it) }
            messagePictures(files).forEach { p ->
                androidx.compose.runtime.key(p.id) { RemoteImage(p.url, maxHeight = 220.dp, parts = p.parts) }
            }
            files.filter { !(it.mediaType ?: "").startsWith("image/") }.forEach { p ->
                androidx.compose.runtime.key(p.id) { ChatFilePart(p) }
            }
            parsed.quote?.let { QuoteCard(it) }
            parsed.notes.forEach { note -> androidx.compose.runtime.key(note.id) { NoteCard(note) } }
            parsed.imageEdit?.let { ImageEditCard(it) }
            if (parsed.pickedElements.isNotEmpty()) PickedElementsCard(parsed.pickedElements)
            val voice = message.metadata.voice
            if (voice != null) {
                // A voice message: the audio, its words under it.
                Column(
                    Modifier
                        .clip(RoundedCornerShape(20.dp)).background(Theme.Personal.glassLight)
                        .padding(start = 8.dp, end = 14.dp, top = 8.dp, bottom = if (parsed.plain.isEmpty()) 8.dp else 10.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    VoiceCapsule(voice, Theme.Personal.ink, Theme.Personal.onPrimary)
                    if (parsed.plain.isNotEmpty()) {
                        MentionBody(parsed.segments, IosFont.footnote, Theme.Personal.muted, Modifier.padding(start = 4.dp))
                    }
                }
            } else if (parsed.plain.isNotEmpty() && parsed.imageEdit == null) {
                // A paste of tens of thousands of characters: its head, and
                // the rest in a sheet (markdown/LongText.kt).
                val head = remember(parsed.plain) { me.yetone.alma.markdown.LongText.head(parsed.plain) }
                if (head != null) {
                    Column(
                        Modifier
                            .clip(RoundedCornerShape(20.dp)).background(Theme.Personal.glassLight)
                            .padding(horizontal = 15.dp, vertical = 10.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        androidx.compose.material3.Text(head, style = IosFont.message, color = Theme.Personal.ink)
                        me.yetone.alma.markdown.LongTextNote(parsed.plain, head)
                    }
                } else {
                    MentionBody(
                        parsed.segments,
                        IosFont.message,
                        Theme.Personal.ink,
                        Modifier
                            .sendFlightTarget(message.sendKey)
                            .clip(RoundedCornerShape(20.dp)).background(Theme.Personal.glassLight)
                            .padding(horizontal = 15.dp, vertical = 10.dp),
                    )
                }
            }
            steerState?.let { SteerDeliveryBadge(it) }
            ReactionChips(message)
            if ((message.metadata.versionCount ?: 1) > 1) {
                VersionPager(message, locked = generating)
            }
            // The turn's fold-all button, under the message whose replies it folds.
            thread?.segmentFold?.control(turnFold, foldDefaults())?.let {
                TurnFoldButton(it, Modifier.offset(x = 2.dp))
            }
        }
    }
    }
    if (anchor.nearing || menu) {
        val isGen = thread?.isGenerating == true || generating
        val menuItems = buildList {
            // Alma's conversation shows no time beside each message, as in a
            // messenger: a long press says when it was sent (Discord: ian).
            if (personal && !message.isOptimistic) add(MenuItem.Header(me.yetone.alma.personal.ReplyTime.label(message.createdAt)))
            if (thread != null && !message.isOptimistic) {
                add(MenuItem("Reply", "arrowshape.turn.up.left") {
                    Haptics.selection()
                    thread.beginReply(message, parsed.plain)
                })
                if (parsed.plain.isNotEmpty()) add(quoteMenuItem { selecting = true })
            }
            if (thread != null && !message.isOptimistic) {
                if (!isGen) {
                    add(MenuItem("Edit", "pencil") {
                        Haptics.selection()
                        thread.beginEdit(message)
                    })
                    add(MenuItem("Retry", "arrow.clockwise") {
                        Haptics.impact(Haptics.Impact.Light)
                        scope.launch { thread.retryAfterUser(message.id) }
                    })
                }
                // Branch copies the conversation up to here: a turn running (in
                // Alma's own conversation, often a routine) doesn't stop it, as
                // on desktop (Discord: Taichi94).
                add(MenuItem(if (thread.branching) "Branching…" else "Branch", "arrow.triangle.branch", enabled = !thread.branching) {
                    Haptics.selection()
                    thread.branch(message.id)
                })
                add(MenuItem.Divider)
            }
            val unsent = thread != null && thread.unsentId == message.id
            if (unsent) {
                // Never reached the computer: send it again, change it, or drop it.
                add(MenuItem("Retry", "arrow.clockwise") {
                    Haptics.impact(Haptics.Impact.Light)
                    scope.launch { thread!!.retryLast() }
                })
                add(MenuItem("Edit", "pencil") {
                    Haptics.selection()
                    thread!!.editUnsent()
                })
                add(MenuItem.Divider)
            }
            addAll(MessageMenu(parsed.plain) { selecting = true })
            if (thread != null && !isGen && !message.isOptimistic) addAll(deleteMenuItems { deleting = true })
            else if (unsent) addAll(deleteMenuItems { thread!!.discardUnsent() })
        }
        MessageContextMenu(
            { menu }, menuItems, alignEnd = true, anchor = anchor, onDismiss = { menu = false },
            header = if (thread != null && !message.isOptimistic) { d -> ReactionPalette(message, d) } else null,
        ) {
            MessagePreview(parsed.plain, user = true)
        }
    }
    if (selecting) {
        SelectTextSheet(
            parsed.plain,
            onQuote = if (thread != null && !message.isOptimistic) { s -> thread.beginReply(message, s) } else null,
            onAskSide = if (thread != null && !message.isOptimistic) LocalSideChatDoor.current?.asks(message) else null,
        ) { selecting = false }
    }
    DeleteMessageConfirm(message, thread, deleting) { deleting = false }
}

@Composable
private fun T(
    text: AnnotatedString,
    style: androidx.compose.ui.text.TextStyle,
    color: Color,
    modifier: Modifier = Modifier,
    inlineContent: Map<String, androidx.compose.foundation.text.InlineTextContent> = emptyMap(),
) {
    androidx.compose.material3.Text(text, modifier, color = color, style = style, inlineContent = inlineContent)
}

/** The typed text, each ``` fence a block of its own (markdown/UserCode.kt parts), as iOS. */
@Composable
internal fun MentionBody(
    segments: List<MessageText.Segment>,
    style: androidx.compose.ui.text.TextStyle,
    color: Color,
    modifier: Modifier = Modifier,
) {
    val pieces = remember(segments) { mentionPieces(segments) }
    if (pieces.none { it is MentionPiece.Fence }) {
        T(mentionText(segments, Theme.Surface.inlineCode), style, color, modifier, skillIcon(color))
        return
    }
    Column(modifier, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        for (piece in pieces) {
            when (piece) {
                is MentionPiece.Words -> T(mentionText(piece.segments, Theme.Surface.inlineCode), style, color, inlineContent = skillIcon(color))
                is MentionPiece.Fence -> androidx.compose.material3.Text(
                    piece.code,
                    Modifier
                        .clip(RoundedCornerShape(10.dp)).background(Theme.Surface.inlineCode)
                        .padding(horizontal = 10.dp, vertical = 8.dp),
                    color = color,
                    style = style.copy(fontFamily = FontFamily.Monospace, fontSize = style.fontSize * 0.9f),
                )
            }
        }
    }
}

private sealed class MentionPiece {
    data class Words(val segments: List<MessageText.Segment>) : MentionPiece()
    data class Fence(val code: String) : MentionPiece()
}

private fun mentionPieces(segments: List<MessageText.Segment>): List<MentionPiece> {
    val out = ArrayList<MentionPiece>()
    val words = ArrayList<MessageText.Segment>()
    for (seg in segments) {
        if (seg !is MessageText.Segment.Text) { words.add(seg); continue }
        for (part in me.yetone.alma.markdown.UserCode.parts(seg.text)) {
            when (part) {
                is me.yetone.alma.markdown.UserCode.Part.Text -> words.add(MessageText.Segment.Text(part.text))
                is me.yetone.alma.markdown.UserCode.Part.Fence -> {
                    if (words.isNotEmpty()) out.add(MentionPiece.Words(words.toList()))
                    words.clear()
                    out.add(MentionPiece.Fence(part.code))
                }
            }
        }
    }
    if (words.isNotEmpty()) out.add(MentionPiece.Words(words.toList()))
    return out
}

private const val SKILL_ICON = "skill-icon"

/** The wand set before a skill's name, as desktop's skill badge (Wand2). */
private fun skillIcon(tint: Color): Map<String, androidx.compose.foundation.text.InlineTextContent> = mapOf(
    SKILL_ICON to androidx.compose.foundation.text.InlineTextContent(
        androidx.compose.ui.text.Placeholder(1.05.em, 1.em, androidx.compose.ui.text.PlaceholderVerticalAlign.TextCenter),
    ) {
        androidx.compose.material3.Icon(
            me.yetone.alma.design.symbol("wand.and.rays"),
            null,
            Modifier.fillMaxSize(),
            tint = tint,
        )
    },
)

/** The typed text with `@[label](alma://…)` mentions set as `@label`, `<skill>` tokens as a wand + name, and
 *  its web links tappable (after T3Code #36966), as WebLinks finds them. */
private fun mentionText(segments: List<MessageText.Segment>, codeFill: Color): AnnotatedString = buildAnnotatedString {
    for (seg in segments) {
        when (seg) {
            // Code in it reads as code (markdown/UserCode.kt); a link is never made inside code.
            is MessageText.Segment.Text -> for (run in me.yetone.alma.markdown.UserCode.runs(seg.text)) {
                if (run.code) {
                    withStyle(SpanStyle(fontFamily = FontFamily.Monospace, fontSize = 0.9.em, background = codeFill)) { append(run.text) }
                    continue
                }
                var at = 0
                if (run.text.contains("://")) {
                    for (m in me.yetone.alma.markdown.WebLinks.matches(run.text)) {
                        append(run.text.substring(at, m.range.first))
                        withLink(LinkAnnotation.Url(m.url, TextLinkStyles(SpanStyle(textDecoration = TextDecoration.Underline)))) { append(m.url) }
                        at = m.range.last + 1
                    }
                }
                append(run.text.substring(at))
            }
            is MessageText.Segment.Ref -> withStyle(SpanStyle(fontWeight = FontWeight.SemiBold)) { append("@" + seg.label) }
            // A `/` skill pick (`<name>` in the text): the wand and the name, not the raw tag.
            is MessageText.Segment.Skill -> withStyle(SpanStyle(fontWeight = FontWeight.SemiBold)) {
                appendInlineContent(SKILL_ICON, "/")
                append("\u2009" + seg.name)
            }
        }
    }
}

/**
 * A hidden block the composer or server put in the message (a system
 * reminder, a picked element): one quiet line, the body on tap.
 */
@Composable
private fun NoteCard(note: MessageText.Note) {
    var open by remember { mutableStateOf(false) }
    val rotation by animateFloatAsState(if (open) 90f else 0f, Motion.snappy(), label = "note-chevron")
    Column(
        Modifier.fillMaxWidth()
            .clip(RoundedCornerShape(Theme.Radius.code))
            .background(Theme.Surface.code),
    ) {
        CompositionLocalProvider(LocalContentColor provides Theme.Text.secondary) {
            Row(
                Modifier.fillMaxWidth()
                    .pressable(scale = 1f, dim = 0.5f) {
                        Haptics.selection()
                        open = !open
                    }
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Sym(note.symbol, IosFont.caption.medium)
                T(note.label, IosFont.caption.semibold, maxLines = 1)
                // The summary takes all the free width (a second weighted
                // Spacer would halve it and truncate early).
                Box(Modifier.weight(1f)) {
                    if (!open) T(note.summary, IosFont.caption, Theme.Text.tertiary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                Sym("chevron.right", IosFont.caption2.semibold, Theme.Text.tertiary, Modifier.rotate(rotation))
            }
        }
        AnimatedVisibility(open, enter = fadeIn(Motion.snappy()) + expandVertically(Motion.snappy()), exit = fadeOut(Motion.snappy()) + shrinkVertically(Motion.snappy())) {
            Column {
                Box(Modifier.fillMaxWidth().height(0.5.dp).background(Theme.Surface.separator))
                Box(Modifier.fillMaxWidth().heightIn(max = 260.dp).verticalScroll(rememberScrollState())) {
                    SelectionContainer {
                        T(note.content, IosFont.caption.monospaced, Theme.Text.secondary, Modifier.fillMaxWidth().padding(12.dp))
                    }
                }
            }
        }
    }
}

/** The header shared by the request cards: a tinted glyph square and a title. */
@Composable
private fun RequestCardHeader(symbol: String, title: String) {
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(
            Modifier.size(24.dp).clip(RoundedCornerShape(7.dp)).background(Theme.accent.copy(alpha = 0.12f)),
            contentAlignment = Alignment.Center,
        ) { Sym(symbol, IosFont.caption.semibold, Theme.accent) }
        T(title, IosFont.subheadline.medium, Theme.Text.primary)
    }
}

/**
 * Numbered marks drawn on an image (or a diagram) and what to change at
 * each: the marks' own colours, so they read against the picture above.
 */
@Composable
private fun ImageEditCard(edit: MessageText.ImageEdit) {
    Column(
        Modifier.fillMaxWidth()
            .clip(RoundedCornerShape(Theme.Radius.code))
            .background(Theme.Surface.code)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        RequestCardHeader("paintbrush.pointed", if (edit.isDiagram) "Edit diagram" else "Edit image")
        Column(verticalArrangement = Arrangement.spacedBy(7.dp)) {
            edit.regions.forEach { r ->
                androidx.compose.runtime.key(r.id) {
                    Row(horizontalArrangement = Arrangement.spacedBy(9.dp), verticalAlignment = Alignment.Top) {
                        val c = hexColor(r.colorHex) ?: Theme.accent
                        Box(Modifier.size(20.dp).clip(CircleShape).background(c), contentAlignment = Alignment.Center) {
                            T("${r.index}", IosFont.caption2.bold, if (c.isLight) Color.Black.copy(alpha = 0.85f) else Color.White)
                        }
                        SelectionContainer {
                            T(r.label.ifEmpty { "Edit this area" }, IosFont.subheadline, Theme.Text.primary)
                        }
                    }
                }
            }
        }
        edit.note?.let { note ->
            Box(Modifier.fillMaxWidth().height(0.5.dp).background(Theme.Surface.separator))
            SelectionContainer { T(note, IosFont.caption, Theme.Text.secondary) }
        }
    }
}

/** Elements picked in the preview, each with the change asked of it. */
@Composable
private fun PickedElementsCard(elements: List<MessageText.PickedElement>) {
    val multi = elements.size > 1
    Column(
        Modifier.fillMaxWidth()
            .clip(RoundedCornerShape(Theme.Radius.code))
            .background(Theme.Surface.code)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        RequestCardHeader("square.dashed", if (multi) "${elements.size} element edits" else "Element edit")
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            elements.forEach { el ->
                androidx.compose.runtime.key(el.id) {
                    Row(horizontalArrangement = Arrangement.spacedBy(9.dp), verticalAlignment = Alignment.Top) {
                        if (multi) {
                            Box(Modifier.size(20.dp).clip(CircleShape).background(Theme.accent.copy(alpha = 0.12f)), contentAlignment = Alignment.Center) {
                                T("${el.id + 1}", IosFont.caption2.semibold, Theme.accent)
                            }
                        }
                        val sh = el.thumbnail
                        if (!sh.isNullOrEmpty()) {
                            Box(Modifier.size(64.dp, 44.dp).clip(RoundedCornerShape(6.dp)), contentAlignment = Alignment.Center) {
                                RemoteImage(sh, maxHeight = 44.dp)
                            }
                        }
                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                                T(
                                    el.label, IosFont.caption.monospaced.medium, Theme.Text.primary,
                                    Modifier.weight(1f, fill = false)
                                        .clip(RoundedCornerShape(5.dp))
                                        .background(Theme.Palette.border.copy(alpha = 0.5f))
                                        .padding(horizontal = 5.dp, vertical = 2.dp),
                                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                                )
                                el.source?.let { T(it, IosFont.caption2.monospaced, Theme.Text.tertiary, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.Ellipsis) }
                                el.box?.let { T(it, IosFont.caption2.monospaced, Theme.Text.tertiary) }
                            }
                            val n = el.change
                            if (!n.isNullOrEmpty()) SelectionContainer { T(n, IosFont.subheadline, Theme.Text.primary) }
                        }
                    }
                }
            }
        }
    }
}

/** `Color(hex:)`: `#rrggbb` (or `#rgb`); null for anything else. */
fun hexColor(hex: String): Color? {
    var h = hex.trim()
    if (h.startsWith("#")) h = h.drop(1)
    if (h.length == 3) h = h.map { "$it$it" }.joinToString("")
    if (h.length != 6) return null
    val v = h.toLongOrNull(16) ?: return null
    return Color(
        red = ((v shr 16) and 0xff) / 255f,
        green = ((v shr 8) and 0xff) / 255f,
        blue = (v and 0xff) / 255f,
    )
}

/** Whether black text reads better on it than white. */
val Color.isLight: Boolean get() = 0.299 * red + 0.587 * green + 0.114 * blue > 0.63

/** Lines quoted from a file, sent ahead of the question about them. */
@Composable
private fun QuoteCard(quote: MessageText.Quote) {
    val lines = if (quote.startLine == quote.endLine) "L${quote.startLine}" else "L${quote.startLine}-${quote.endLine}"
    Column(
        Modifier.fillMaxWidth()
            .clip(RoundedCornerShape(Theme.Radius.code))
            .background(Theme.Surface.code),
    ) {
        CompositionLocalProvider(LocalContentColor provides Theme.Text.secondary) {
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Sym("text.quote", IosFont.caption.medium)
                Box(Modifier.weight(1f)) {
                    T(quote.filePath.substringAfterLast('/'), IosFont.caption.semibold, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
                }
                T(lines, IosFont.caption2.tabular, Theme.Text.tertiary)
            }
        }
        Box(Modifier.fillMaxWidth().height(0.5.dp).background(Theme.Surface.separator))
        SelectionContainer {
            T(quote.content, IosFont.caption.monospaced, Theme.Text.primary, Modifier.fillMaxWidth().padding(12.dp), maxLines = 12, overflow = TextOverflow.Ellipsis)
        }
    }
}

/** A document the user sent along: icon, name, and what kind of thing it is
 *  ([detail] in its place when given). Also an agent's sent files (agents/AgentSentFiles.kt),
 *  with what they were said to be: a [caption] stands there as long as it is,
 *  and keeps its room while [detail] covers it. */
@Composable
internal fun FileChip(name: String, mediaType: String, modifier: Modifier = Modifier, detail: String? = null, busy: Boolean = false, caption: String? = null) {
    val said = caption?.ifEmpty { null }
    Row(
        Modifier.widthIn(max = if (said == null) 240.dp else 300.dp)
            .then(modifier)
            .clip(RoundedCornerShape(Theme.Radius.chip))
            .background(Theme.Surface.code)
            .padding(horizontal = 12.dp, vertical = if (said == null) 8.dp else 10.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        // A long caption leaves the icon by the name.
        verticalAlignment = if (said == null) Alignment.CenterVertically else Alignment.Top,
    ) {
        Sym(FileKind.of(name, isDirectory = false).symbol, IosFont.body, Theme.accent)
        Column(Modifier.weight(1f, fill = false), verticalArrangement = Arrangement.spacedBy(if (said == null) 1.dp else 2.dp)) {
            T(name, IosFont.subheadline.medium, Sys.label, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            if (said == null) {
                T(detail ?: fileKindLabel(name, mediaType), IosFont.caption2, Sys.secondaryLabel, maxLines = 2)
            } else {
                Box {
                    T(said, IosFont.footnote, Theme.Text.secondary, Modifier.alpha(if (detail == null) 1f else 0f))
                    if (detail != null) T(detail, IosFont.footnote.tabular, Theme.Text.secondary)
                }
            }
        }
        if (busy) Spinner(SpinnerSize.mini, Sys.secondaryLabel)
    }
}

internal fun fileKindLabel(name: String, mediaType: String): String {
    val base = name.substringAfterLast('/')
    val ext = if (base.contains('.') && !base.startsWith('.')) base.substringAfterLast('.').uppercase() else ""
    if (ext.isNotEmpty()) return ext
    return mediaType.split('/').lastOrNull { true }?.takeIf { it.isNotEmpty() }?.uppercase() ?: "File"
}

// MARK: - Versions

/**
 * ‹ 1/2 › under a message that has sibling versions (retries and edits).
 * Stays in the layout while a turn is running (merely locked): removing it
 * and putting it back would move everything around it just as the reply
 * finishes, which reads as the conversation jumping under the composer.
 */
@Composable
fun VersionPager(message: ChatMessage, locked: Boolean = false, modifier: Modifier = Modifier) {
    val thread = LocalThread.current
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val index = (message.metadata.versionIndex ?: 0) + 1
    val count = message.metadata.versionCount ?: 1
    val opacity by animateFloatAsState(if (locked) 0.45f else 1f, Motion.snappy(), label = "pager-lock")

    @Composable
    fun arrow(symbol: String, enabled: Boolean, direction: String) {
        val active = enabled && !busy && !locked
        Box(
            Modifier.size(28.dp).pressable(enabled = active, scale = 1f, dim = 0.5f) {
                if (thread == null || busy || locked) return@pressable
                Haptics.selection()
                busy = true
                scope.launch {
                    try { thread.switchVersion(message.id, direction) } finally { busy = false }
                }
            },
            contentAlignment = Alignment.Center,
        ) {
            Sym(symbol, IosFont.caption2.bold, if (enabled) Theme.Text.secondary else Theme.Text.tertiary)
        }
    }

    Row(
        modifier.alpha(opacity).clearAndSetSemantics { contentDescription = "Version $index of $count" },
        horizontalArrangement = Arrangement.spacedBy(2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        arrow("chevron.left", index > 1, "prev")
        AnimatedContent(
            index,
            transitionSpec = {
                val up = targetState > initialState
                (slideInVertically(Motion.snappyOffset) { if (up) it else -it } + fadeIn(Motion.snappy())) togetherWith
                    (slideOutVertically(Motion.snappyOffset) { if (up) -it else it } + fadeOut(Motion.snappy()))
            },
            label = "pager-index",
        ) { i ->
            T("$i/$count", IosFont.caption.tabular, Sys.secondaryLabel)
        }
        arrow("chevron.right", index < count, "next")
    }
}

// MARK: - Assistant

internal sealed class Group {
    data class Text(val p: Part) : Group()
    data class Reasoning(val ps: List<Part>) : Group()
    data class Tools(val ps: List<Part>) : Group()
    data class Activity(val ps: List<Part>) : Group()
    data class Image(val p: Part) : Group()
    /** A file that isn't a picture: a video, or a card that opens it (ChatFileParts.kt). */
    data class File(val p: Part) : Group()
    data class Question(val p: Part) : Group()
    data class Completion(val p: Part) : Group()
    data class Widget(val p: Part, val html: String) : Group()

    val id: String
        get() = when (this) {
            is Widget -> "w${p.toolCallId ?: p.index.toString()}"
            is Text -> "p${p.index}"
            is Image -> "p${p.index}"
            is File -> "p${p.index}"
            is Completion -> "p${p.index}"
            is Question -> "q${p.toolCallId ?: p.index.toString()}"
            is Reasoning -> "r${ps.firstOrNull()?.index ?: 0}"
            is Tools -> "t${ps.firstOrNull()?.index ?: 0}"
            is Activity -> "a${ps.firstOrNull()?.index ?: 0}"
        }

    /** The index of its first part. */
    val start: Int
        get() = when (this) {
            is Text -> p.index
            is Image -> p.index
            is File -> p.index
            is Question -> p.index
            is Completion -> p.index
            is Widget -> p.index
            is Reasoning -> ps.firstOrNull()?.index ?: 0
            is Tools -> ps.firstOrNull()?.index ?: 0
            is Activity -> ps.firstOrNull()?.index ?: 0
        }
}

/** A mid-turn compaction kept the reply from [cut]: no group runs across it. */
private fun crosses(a: Int?, b: Int, cut: Int?): Boolean = cut != null && a != null && a < cut && b >= cut

/**
 * The work log's grouping, as the desktop's groupPartsForRendering: a run
 * of thinking and plain tool calls is one activity segment, however they
 * interleave. Text, images, questions, widgets and completions end the run.
 */
private fun foldedActivity(groups: List<Group>, cut: Int? = null): List<Group> {
    val out = mutableListOf<Group>()
    for (g in groups) {
        val parts = when (g) {
            is Group.Reasoning -> g.ps
            is Group.Tools -> g.ps
            else -> { out.add(g); continue }
        }
        val last = out.lastOrNull()
        // Appended in place (each Activity's list is its own, made here):
        // `last.ps + parts` copied the run again per group, O(n²) in a long
        // agent turn, and TurnFold.turns runs this for every reply per flush.
        if (last is Group.Activity && !crosses(last.start, parts.firstOrNull()?.index ?: 0, cut)) (last.ps as ArrayList<Part>).addAll(parts) else out.add(Group.Activity(ArrayList(parts)))
    }
    return out
}

internal fun activitySegmentsOf(message: ChatMessage): List<List<Part>> {
    val cut = CompactionInline.cut(message)
    return foldedActivity(groupedParts(message, cut), cut)
        .filterIsInstance<Group.Activity>()
        .map { it.ps }
}

/**
 * Each user message's turn: the activity segments of every reply up to the
 * next user message, keyed as the replies key their folds. The turn still
 * streaming has its button too (Discord: lxcontract): its segments show
 * open until the reader folds them.
 */
fun TurnFold.turns(messages: List<ChatMessage>, generating: Boolean): Map<String, List<TurnFold.Segment>> {
    val out = HashMap<String, List<TurnFold.Segment>>()
    var user: String? = null
    var segs = mutableListOf<TurnFold.Segment>()
    fun flush() {
        val u = user
        if (u != null && segs.isNotEmpty()) out[u] = segs
    }
    messages.forEachIndexed { i, m ->
        when (m.role) {
            MessageRole.User -> {
                flush()
                user = m.id
                segs = mutableListOf()
            }
            MessageRole.Assistant -> {
                if (user == null) return@forEachIndexed
                // A room bot's thinking stays folded while it streams too (ActivitySegment foldedWhileLive).
                val live = generating && i == messages.lastIndex && !m.isPostedWhole && BotAuthorMeta.from(m.metadata.raw["botAuthor"]) == null
                for (g in foldedActivity(groupedParts(m))) {
                    if (g is Group.Activity) segs.add(TurnFold.Segment(key(m.id, g.id), g.ps.any { it.state == "approval-requested" }, g.ps.size, live, g.ps.all { it.kind == PartKind.Reasoning }))
                }
            }
            MessageRole.System -> {}
        }
    }
    flush()
    return out
}

/** Adjacent reasoning parts fold into one row; adjacent tools into one stack. */
internal fun groupedParts(message: ChatMessage, cut: Int? = null): List<Group> {
    val out = mutableListOf<Group>()
    for (p in message.parts) {
        val joins = !crosses(out.lastOrNull()?.start, p.index, cut)
        when {
            p.kind == PartKind.Text && p.text.isNotEmpty() -> out.add(Group.Text(p))
            p.kind == PartKind.Reasoning -> {
                val last = out.lastOrNull()
                if (joins && last is Group.Reasoning) (last.ps as ArrayList<Part>).add(p) else out.add(Group.Reasoning(arrayListOf(p)))
            }
            p.kind == PartKind.Tool && p.isQuestion -> out.add(Group.Question(p))
            p.kind == PartKind.Tool && p.widgetHTML != null -> out.add(Group.Widget(p, p.widgetHTML!!))
            p.kind == PartKind.Tool && p.isCompletion -> {
                // AttemptCompletion carries the turn's final answer (Gemini
                // delivers it this way): it is the reply, not a tool row.
                if (p.completionResult != null) out.add(Group.Completion(p))
            }
            p.kind == PartKind.Tool -> {
                val last = out.lastOrNull()
                if (joins && last is Group.Tools) (last.ps as ArrayList<Part>).add(p) else out.add(Group.Tools(arrayListOf(p)))
            }
            p.kind == PartKind.File && (p.mediaType ?: "").startsWith("image/") -> out.add(Group.Image(p))
            ChatFileParts.isFile(p) -> out.add(Group.File(p))
            else -> {}
        }
    }
    return out
}

/**
 * Where the reply itself begins: the first text after the last
 * thinking or tool row. A tapped notification lands here, so the
 * reader starts at the answer, not at the work that led to it.
 */
private fun answerStart(groups: List<Group>): String? {
    val lastWork = groups.indexOfLast { it is Group.Reasoning || it is Group.Tools || it is Group.Activity }
    val from = if (lastWork >= 0) lastWork + 1 else 0
    return groups.drop(from).firstOrNull { it is Group.Text || it is Group.Completion }?.id
}

/** "N tools used" (or "Thought"), in the UI language: a work-only reply's long-press preview. */
private fun workSummary(message: ChatMessage): String {
    val n = message.parts.count { it.kind == PartKind.Tool }
    return me.yetone.alma.support.L10n.tr(if (n == 0) "Thought" else if (n == 1) "1 tool used" else "$n tools used")
}

@Composable
private fun AssistantRow(message: ChatMessage, streaming: Boolean, generating: Boolean, compaction: ChatMessage? = null) {
    val thread = LocalThread.current
    var selecting by remember { mutableStateOf(false) }
    // The words the long press began on (GroupView's text and completion
    // parts): Select Text and Quote show them, not every part of the turn,
    // and in the messenger look the menu is the bubble's (Discord: tangcuyu).
    var pressed by remember { mutableStateOf<String?>(null) }
    var menuText by remember { mutableStateOf<String?>(null) }
    val onTextPress = remember { { t: String -> pressed = t } }
    var deleting by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    val scope = rememberCoroutineScope()
    // Each activity segment's fold by the reader, kept by the thread so the
    // user message's button folds a whole turn (TurnFold).
    val ownFold = remember { TurnFoldState() }
    val segmentFold = thread?.segmentFold ?: ownFold
    // Not the reply still being written: its id and text are not final.
    val quotable = thread != null && !streaming && !message.isOptimistic
    // Only the work so far (tool calls, thinking): no words, picture or
    // widget. Its long press has no emoji, reply or copy (nothing to react
    // to or copy), and lifts a line saying what it did, not an empty bubble.
    // Derived once per message object (a stream's flush replaces only the
    // live one), not on every recomposition: each ran the text through the
    // tool-placeholder regex.
    val workOnly = remember(message) {
        MessageText.stripToolPlaceholderLines(message.plainText).isBlank() &&
            message.parts.none { it.kind == PartKind.File || it.widgetHTML != null } &&
            !Christmas.marked(message)
    }

    val notice = remember(message) { PersonalNotice.from(message.metadata.raw["personal"]) }
    val strippedReplyText = remember(message, notice) {
        MessageText.stripToolPlaceholderLines(
            if (notice == null) message.plainText else PersonalNoticeText.stripRunLink(message.plainText),
        )
    }
    val canSwipeRow = SwipeReplyMetrics.canReply(
        hasThread = thread != null,
        isOptimistic = message.isOptimistic,
        isStreaming = streaming,
        isEditing = thread?.editing != null,
        role = message.role,
        replyText = strippedReplyText,
    )

    val personalMenu = LocalPersonalChat.current
    fun hasMenu() = !workOnly || quotable || (thread != null && !(thread.isGenerating || generating))

    CompositionLocalProvider(LocalMarkdownSelectable provides false, LocalOnTextPress provides onTextPress) {
        Column(
            Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).contextMenuAnchor(anchor)
                // Before the parts (Initial goes outside in): a press off
                // the words leaves no part behind from an earlier one.
                .pointerInput(Unit) { awaitEachGesture { awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial); pressed = null } }
                .longPressMenu {
                    if (hasMenu()) { menuText = pressed; menu = true }
                },
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            val botAuthor = remember(message) { BotAuthorMeta.from(message.metadata.raw["botAuthor"]) }
            if (botAuthor != null) {
                BotAuthorHeader(
                    botAuthor,
                    mood = when {
                        streaming -> me.yetone.alma.personal.BotMood.THINKING
                        thread?.lastError != null && thread.messages.lastOrNull()?.id == message.id -> me.yetone.alma.personal.BotMood.ERROR
                        else -> me.yetone.alma.personal.BotMood.IDLE
                    },
                )
            }
            val personal = LocalPersonalChat.current
            val cut = remember(message, compaction) { if (compaction == null) null else CompactionInline.cut(message) }
            val groups = remember(message, cut, personal) { groupedParts(message, cut).let { if (personal) it else foldedActivity(it, cut) } }
            val answer = remember(groups) { answerStart(groups) }
            // The compaction's seam opens the first group of the kept tail.
            val seamAt = cut?.let { c -> groups.firstOrNull { it.start >= c }?.id }
            if (notice != null && notice.isRoutineReply && !streaming) {
                SwipeToReply(
                    enabled = canSwipeRow,
                    onReply = { thread?.beginReply(message, strippedReplyText) },
                    modifier = Modifier.fillMaxWidth(),
                ) {
                    PersonalRoutineReply(notice, message.plainText, message.createdAt)
                }
            } else if (LocalPersonalChat.current) {
                PersonalBody(message, groups, answer, streaming, strippedReplyText, canSwipeRow)
                compaction?.let { CompactionRow(it) }
            } else {
                SwipeToReply(
                    enabled = canSwipeRow,
                    onReply = { thread?.beginReply(message, strippedReplyText) },
                    modifier = Modifier.fillMaxWidth(),
                ) {
                    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        groups.forEach { group ->
                            if (group.id == seamAt) compaction?.let { CompactionRow(it) }
                            androidx.compose.runtime.key(group.id) {
                                // A marker, not the row's key: the row keeps its
                                // identity when a later tool call moves the answer on.
                                Box((if (group.id == answer) Modifier.answerAnchor(message.id) else Modifier).arrivesLive(streaming)) {
                                    GroupView(
                                        message, group, streaming, isLast = group.id == groups.lastOrNull()?.id,
                                        fold = segmentFold,
                                    )
                                }
                            }
                        }
                        if (cut != null && seamAt == null) compaction?.let { CompactionRow(it) }
                    }
                }
            }
            // Thinking until something shows: a turn's first parts are often
            // ones that draw nothing (a step start, a text part with no words
            // yet), and gating on no parts at all left a blank between the
            // orb and a reply that then landed whole (Discord: fan). It fades
            // as the first words fade in, not cut.
            if (generating) {
                androidx.compose.animation.AnimatedVisibility(
                    streaming && groups.isEmpty() && !LocalPersonalChat.current && thread?.retryStatus == null &&
                        thread?.compaction != ThreadModel.Compaction.Running,
                    enter = fadeIn(tween(200, easing = me.yetone.alma.design.Motion.enter)),
                    exit = fadeOut(tween(150, easing = me.yetone.alma.design.Motion.enter)) +
                        androidx.compose.animation.shrinkVertically(tween(180, easing = me.yetone.alma.design.Motion.enter), shrinkTowards = Alignment.Top),
                ) { ThinkingIndicator() }
            }
            // A routine she made this turn ends the reply as a card.
            if (LocalPersonalChat.current && !streaming) {
                remember(message.parts) { RoutineMade.find(message.parts) }?.let { PersonalRoutineCard(it) }
            }
            // So does a chat she handed coding work to in herdr (or showed),
            // in every conversation, as on the desktop: the line in the tool
            // output is all that says which chat "this one" is (Discord: 阿肥).
            if (!streaming) {
                remember(message.parts) { HerdrChatMade.find(message.parts) }.forEach { PersonalHerdrCard(it) }
            }
            // The sessions this message stands for, read once it is whole.
            if (!streaming) PersonalSessionChips(remember(message.parts, notice) { PersonalSessionRef.find(notice, message.parts, message.threadId) })
            if (notice != null && notice.hasBar && !notice.isRoutineReply && !streaming) {
                PersonalNoticeBar(notice)
            }
            // A long reply the list goes on with in items of its own ends
            // in the last of them (LongReplyRow).
            if (!streaming && me.yetone.alma.markdown.LocalLongReplyRows.current == null) LongReplyEnd(message, personal)
            if ((message.metadata.versionCount ?: 1) > 1) {
                VersionPager(message, locked = generating, modifier = Modifier.offset(x = (-8).dp))
            }
        }
    }
    if ((anchor.nearing && hasMenu()) || menu) {
        val isGen = thread?.isGenerating == true || generating
        // The part under the finger. No press reaches the row while its menu is up.
        val words = pressed
        val menuItems = buildList {
            if (personalMenu && quotable) add(MenuItem.Header(me.yetone.alma.personal.ReplyTime.label(message.createdAt)))
            if (thread != null && quotable && !workOnly) {
                add(MenuItem("Reply", "arrowshape.turn.up.left") {
                    Haptics.selection()
                    thread.beginReply(message, if (personalMenu) words ?: strippedReplyText else strippedReplyText)
                })
                if (message.plainText.isNotEmpty()) add(quoteMenuItem { selecting = true })
            }
            if (thread != null && (!isGen || quotable)) {
                if (!isGen) add(MenuItem("Retry", "arrow.clockwise") {
                    Haptics.impact(Haptics.Impact.Light)
                    scope.launch { thread.retry(message.id) }
                })
                // Not the reply being written: Branch, whatever is running.
                if (quotable) add(MenuItem(if (thread.branching) "Branching…" else "Branch", "arrow.triangle.branch", enabled = !thread.branching) {
                    Haptics.selection()
                    thread.branch(message.id)
                })
                if (quotable && !workOnly) postBackMenuItem(thread, message, scope)?.let { add(it) }
                if (!workOnly) add(MenuItem.Divider)
            }
            if (!workOnly) addAll(MessageMenu(if (personalMenu) words ?: message.plainText else message.plainText) { selecting = true })
            if (quotable && !isGen) {
                add(MenuItem("Remove Duplicate Replies", "sparkles.rectangle.stack") {
                    Haptics.impact(Haptics.Impact.Light)
                    scope.launch { thread!!.dedupeReplies(message.id) }
                })
                addAll(deleteMenuItems { deleting = true })
            }
        }
        MessageContextMenu(
            { menu }, menuItems, alignEnd = false, anchor = anchor, onDismiss = { menu = false },
            header = if (thread != null && !streaming && !workOnly) { d -> ReactionPalette(message, d) } else null,
        ) {
            MessagePreview(if (workOnly) workSummary(message) else if (personalMenu) words ?: message.plainText else message.plainText, user = false)
        }
    }
    if (selecting) {
        SelectTextSheet(
            menuText?.takeIf { it.isNotBlank() } ?: message.plainText,
            onQuote = if (quotable) { s -> thread?.beginReply(message, s) } else null,
            onAskSide = if (quotable) LocalSideChatDoor.current?.asks(message) else null,
        ) { selecting = false }
    }
    DeleteMessageConfirm(message, thread, deleting) { deleting = false }
}

/**
 * The cards, reactions and time under a finished reply. A routine's reply
 * carries its own time. Not in the personal conversation: there, as in a
 * messenger, one centered stamp opens each run of messages (PersonalStamp),
 * and a time under every reply stacked up when she sent several in a row.
 */
@Composable
private fun LongReplyEnd(message: ChatMessage, personal: Boolean) {
    EndResourceCards(message.endResources, if (personal) Modifier.padding(start = 4.dp) else Modifier)
    SkillExtractionCard(message, if (personal) Modifier.padding(start = 4.dp) else Modifier)
    ReactionChips(message)
    val notice = PersonalNotice.from(message.metadata.raw["personal"])
    if (!personal && !message.isOptimistic && !(notice?.isRoutineReply ?: false)) {
        me.yetone.alma.personal.ReplyTimeLabel(message.createdAt, Modifier.offset(y = (-4).dp))
    }
}

/** Whether [text] is cut into rows of its own (LongText.rows): the rows
 *  after the first are up already, so it isn't written out above them. */
@Composable
private fun inRows(text: String): Boolean = me.yetone.alma.markdown.LocalLongReplyRows.current == text

/**
 * The words a finished reply ends with when they are too long for one row
 * ([me.yetone.alma.markdown.LongText.rows]): the chat list goes on with
 * them in items of their own after the reply (Discord: Been). Null when
 * something comes after them, or for a routine's reply.
 */
internal fun longReplyTail(message: ChatMessage, personal: Boolean): String? {
    if (message.role != MessageRole.Assistant || message.plainText.length * 3 <= me.yetone.alma.markdown.LongText.CAP) return null
    val notice = PersonalNotice.from(message.metadata.raw["personal"])
    if (notice?.isRoutineReply == true) return null
    if (RoutineMade.find(message.parts) != null || HerdrChatMade.find(message.parts).isNotEmpty()) return null
    var groups = groupedParts(message)
    if (personal) groups = withoutRepeats(sent(groups, streaming = false))
    val text = when (val g = groups.lastOrNull()) {
        is Group.Text -> MessageText.replyWords(if (notice == null) g.p.text else PersonalNoticeText.stripRunLink(g.p.text))
        is Group.Completion -> Christmas.words(g.p.completionResult ?: "")
        else -> return null
    }
    return if (me.yetone.alma.markdown.LongText.rows(text) == null) null else text
}

/** One of a long reply's rows after the reply's own; the last carries the
 *  reply's end (cards, reactions, time). */
@Composable
internal fun LongReplyRow(text: String, message: ChatMessage, last: Boolean, personal: Boolean) {
    var selecting by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    CompositionLocalProvider(LocalMarkdownSelectable provides false) {
        Column(
            Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter).contextMenuAnchor(anchor).longPressMenu { menu = true },
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            androidx.compose.runtime.CompositionLocalProvider(LocalLiveTranslatable provides true) {
                if (personal) me.yetone.alma.personal.PersonalBubble { MarkdownText(text) } else MarkdownText(text)
            }
            if (last) LongReplyEnd(message, personal)
        }
    }
    if (anchor.nearing || menu) {
        MessageContextMenu({ menu }, MessageMenu(text) { selecting = true }, alignEnd = false, anchor = anchor, onDismiss = { menu = false }) {
            MessagePreview(text, user = false)
        }
    }
    if (selecting) SelectTextSheet(
        text, onAskSide = if (personal || message.isOptimistic) null else LocalSideChatDoor.current?.asks(message),
    ) { selecting = false }
}

/**
 * What she has sent so far. Her words once finished; what she shows or
 * asks (images, widgets, a question). Never a step: one that waits on the
 * user's OK asks over the composer. The last group of a streaming turn is
 * still being written.
 */
private fun sent(groups: List<Group>, streaming: Boolean): List<Group> {
    val out = mutableListOf<Group>()
    groups.forEachIndexed { i, g ->
        val writing = streaming && i == groups.size - 1
        when (g) {
            is Group.Reasoning, is Group.Tools, is Group.Activity -> {}
            is Group.Text, is Group.Completion, is Group.Widget -> if (!writing) out.add(g)
            is Group.Image, is Group.File, is Group.Question -> out.add(g)
        }
    }
    return out
}

/**
 * Her bubbles without the ones that only say again what an earlier bubble
 * of the same message said. A reply that writes, calls a tool, then restates
 * its first paragraph ("还没做…" → tool → "我查了，确实还没做…") showed two
 * bubbles saying the same thing. A later bubble keeps its new paragraphs;
 * one with nothing new is dropped.
 */
private fun withoutRepeats(groups: List<Group>): List<Group> {
    val said = mutableListOf<String>()
    val out = mutableListOf<Group>()
    for (g in groups) {
        if (g !is Group.Text) { out.add(g); continue }
        // Inside a code fence a blank line is not a paragraph break: compare it whole.
        val paragraphs = if (g.p.text.contains("```")) listOf(g.p.text) else DuplicateReply.paragraphs(g.p.text)
        val fresh = paragraphs.filter { para -> said.none { DuplicateReply.isNearDuplicate(it, para) } }
        said.addAll(paragraphs)
        if (fresh.isEmpty()) continue
        out.add(if (fresh.size < paragraphs.size) Group.Text(g.p.copy(text = fresh.joinToString("\n\n"))) else g)
    }
    return out
}

/** The visible words one of Alma's personal-chat bubbles shows. */
private fun personalBubbleText(message: ChatMessage, group: Group): String? = when (group) {
    is Group.Text -> {
        val raw = if (message.metadata.raw["personal"]?.get("type")?.string == null) group.p.text
        else PersonalNoticeText.stripRunLink(group.p.text)
        MessageText.replyWords(raw).takeIf { it.isNotBlank() }
    }
    is Group.Completion -> group.p.completionResult?.let { Christmas.words(it) }?.takeIf { it.isNotBlank() }
    else -> null
}

/**
 * The messenger look: she texts, she doesn't show her work. Thinking and
 * tool calls never appear; a message comes once she has finished it (the
 * text before a tool call is finished when the call starts) and is written
 * out in its bubble; until the turn ends she murmurs by her badge.
 */
@Composable
private fun PersonalBody(
    message: ChatMessage,
    groups: List<Group>,
    answer: String?,
    streaming: Boolean,
    strippedReplyText: String,
    canSwipeVoice: Boolean,
) {
    val thread = LocalThread.current
    val shown = withoutRepeats(sent(groups, streaming))
    // With a routine card under the reply, the last bubble stretches to the
    // same width so the two line up.
    val made = if (streaming) null else remember(message.parts) { RoutineMade.find(message.parts) }
    val chats = if (streaming) emptyList() else remember(message.parts) { HerdrChatMade.find(message.parts) }
    val lastText = if (made == null && chats.isEmpty()) null else shown.lastOrNull { it is Group.Text }?.id
    // Her speaker (VoiceOut.kt) sits in the last bubble of a finished reply.
    val spoken = if (streaming) null else remember(message.parts) { message.plainText.takeIf { SpeechText.hasContent(it) } }
    val speakerAt = if (spoken == null) null else shown.lastOrNull { it is Group.Text }?.id
    // Her reply read aloud on the computer: the audio sits above the words.
    // It lands after the reply (a metadata merge), so it pops in then, not
    // when the row merely scrolls back into view.
    val voiceAtFirstSight = remember(message.id) { message.metadata.voice != null }
    message.metadata.voice?.let { voice ->
        val appear = remember(message.id) { Animatable(if (voiceAtFirstSight) 1f else 0f) }
        LaunchedEffect(voice.url) { appear.animateTo(1f, Motion.snappy()) }
        val still = me.yetone.alma.design.LocalReduceMotion.current
        Box(
            Modifier.graphicsLayer {
                val k = if (still) 1f else 0.94f + 0.06f * appear.value
                scaleX = k; scaleY = k; alpha = appear.value
                transformOrigin = TransformOrigin(0f, 1f)
            },
        ) {
            SwipeToReply(
                enabled = canSwipeVoice,
                onReply = { thread?.beginReply(message, strippedReplyText) },
                modifier = Modifier.fillMaxWidth(),
            ) {
                PersonalBubble { VoiceCapsule(voice, Theme.Personal.ink, Theme.Personal.onPrimary) }
            }
        }
    }
    shown.forEach { g ->
        androidx.compose.runtime.key(g.id) {
            // Each message pops in from her side once she has finished it,
            // and its words are written out in it (PacedText.kt). The last
            // one is finished by the turn's end, so [streaming] is already
            // false when it comes: going by that alone, the bubble most
            // replies consist of was dropped in whole, without its tap
            // (Discord: fan).
            // Not a widget: fading one in draws its WebView into an
            // offscreen layer, which crashes the app on Vulkan (see ChatView).
            val appear = remember {
                val fresh = g !is Group.Widget && (streaming || TextPace.watched(message.id)) && TextPace.land("${message.id}/${g.id}")
                Animatable(if (fresh) 0f else 1f)
            }
            LaunchedEffect(Unit) {
                // A bubble she has just sent lands with a soft tap (Discord: fan).
                if (appear.value < 1f) Haptics.impact(TextPace.LANDED)
                appear.animateTo(1f, Motion.snappy())
            }
            val still = me.yetone.alma.design.LocalReduceMotion.current
            // Her words take over the dots' bubble, which stands where they
            // land: the glass is there from the first frame and only the
            // dots and the letters change places. Coming up from nothing
            // after the dots had gone, it blinked (Discord: fan).
            val says = g is Group.Text || g is Group.Completion
            // The speaker comes once the words are all there: beside words
            // still being written it slid along with every one of them.
            var written by remember { mutableStateOf(appear.value >= 1f) }
            Box(
                (if (g.id == answer) Modifier.answerAnchor(message.id) else Modifier).graphicsLayer {
                    val k = if (still) 1f else 0.94f + 0.06f * appear.value
                    scaleX = k; scaleY = k; alpha = if (says) 1f else appear.value
                    transformOrigin = TransformOrigin(0f, 1f)
                },
            ) {
                if (g is Group.Text || g is Group.Completion) {
                    val words = personalBubbleText(message, g)
                    val canSwipeBubble = SwipeReplyMetrics.canReply(
                        hasThread = thread != null,
                        isOptimistic = message.isOptimistic,
                        isStreaming = streaming,
                        isEditing = thread?.editing != null,
                        role = message.role,
                        replyText = words,
                    )
                    SwipeToReply(
                        enabled = canSwipeBubble,
                        onReply = { if (words != null) thread?.beginReply(message, words) },
                        modifier = Modifier.fillMaxWidth(),
                    ) {
                        // Its first line's room is there before the first letter is:
                        // a frame later, the bubble grew under the reader.
                        val line = if (says) Modifier.heightIn(min = with(LocalDensity.current) { paragraphStyle.lineHeight.toDp() } - 3.dp) else Modifier
                        PersonalBubble(fill = g.id == lastText, modifier = Modifier.typingDotsLeave { appear.value }) {
                            if (g.id == speakerAt && spoken != null) {
                                val speaker by animateFloatAsState(if (written) 1f else 0f, tween(200, easing = Motion.enter), label = "speaker")
                                Box(Modifier.widthIn(min = 64.dp)) {
                                    Box(Modifier.padding(bottom = 18.dp).then(line)) { GroupView(message, g, streaming, isLast = false) { written = true } }
                                    SpeakButton(message.id, spoken, Modifier.align(Alignment.BottomEnd).offset(x = 8.dp, y = 6.dp).graphicsLayer { alpha = speaker })
                                }
                            } else {
                                Box(line) { GroupView(message, g, streaming, isLast = false) { written = true } }
                            }
                        }
                    }
                } else {
                    GroupView(message, g, streaming, isLast = false)
                }
            }
        }
    }
}

/**
 * Her work stays out of view, but a long turn still says what she is on
 * right now (Discord: "派发任务的时候…疑惑当前是在做什么"): the live edge of
 * the desktop's activity segment, one line at the foot of the conversation.
 * It sits under the list, not inside her reply, so a message sent while she
 * works (a second voice message, queued or steering) doesn't take it away
 * (Discord: "如果有两条信息发送，就会没有状态提示").
 */
@Composable
fun PersonalLiveStepRow(messages: List<ChatMessage>, generating: Boolean, modifier: Modifier = Modifier) {
    val step = personalTailStep(messages, generating) ?: return
    val appear = remember { Animatable(0f) }
    LaunchedEffect(Unit) { appear.animateTo(1f, Motion.snappy()) }
    if (step.kind == PartKind.Reasoning) {
        // Thinking: her bubble with the dots, where the reply will land.
        me.yetone.alma.personal.PersonalTypingBubble(modifier.graphicsLayer { alpha = appear.value })
    } else {
        ActivityLiveStep(step, modifier.padding(start = 4.dp, end = 40.dp).graphicsLayer { alpha = appear.value })
    }
}

/**
 * Whether her reply being written has no bubble yet. Its row is there with
 * nothing in it, and the list puts its gap on both sides of it: the dots
 * then stood a gap too low, and the bubble came above where they had been.
 */
internal fun personalShowsNothing(message: ChatMessage): Boolean =
    message.role == MessageRole.Assistant && message.metadata.voice == null && sent(groupedParts(message, null), streaming = true).isEmpty()

/** "Thinking", for a turn with nothing of its own to show yet. */
internal val personalThinkingStep = Part(index = -1, kind = PartKind.Reasoning, state = "streaming")

/**
 * The step at the foot of her conversation while it is generating,
 * whichever message is last. With her reply last, its live step (the dots
 * while she writes, up to the bubble). With a message of the user's after it
 * (queued, or sent into the running turn), or none of hers yet, the turn is
 * still hers to answer: the step her reply is on, else "Thinking".
 */
internal fun personalTailStep(messages: List<ChatMessage>, generating: Boolean): Part? {
    if (!generating) return null
    val i = messages.indexOfLast {
        it.role == MessageRole.Assistant && !it.isPostedWhole && !it.isSilentReply &&
            !it.metadata.isCompactionSummary && !it.metadata.isCompactionIndicator
    }
    val step = messages.getOrNull(i)?.let { personalLiveStep(it.parts) }
    val hersIsLast = i >= 0 && messages.drop(i + 1).none { it.role == MessageRole.User }
    return if (hersIsLast) step else step ?: personalThinkingStep
}

/**
 * The step a running turn of hers is on: her thinking, or the tool call
 * she is in. The dots also while she writes: her words come once she has
 * finished them, and without the dots the chat stood empty until they did
 * (Discord: fan). None for what already shows as its own card (a question,
 * a widget, a step awaiting OK, over the composer).
 */
internal fun personalLiveStep(parts: List<Part>): Part? {
    val p = parts.lastOrNull {
        (it.kind == PartKind.Text && it.text.isNotEmpty()) || it.kind == PartKind.Reasoning || it.kind == PartKind.Tool
    } ?: return personalThinkingStep
    return when {
        p.kind == PartKind.Reasoning -> p
        p.kind == PartKind.Text || p.isCompletion -> personalThinkingStep
        p.kind == PartKind.Tool && !p.isQuestion && p.widgetHTML == null && p.state != "approval-requested" -> p
        else -> null
    }
}

@Composable
private fun GroupView(
    message: ChatMessage,
    group: Group,
    streaming: Boolean,
    isLast: Boolean,
    fold: TurnFoldState? = null,
    /** Told once the words are all on screen (PacedText.kt). */
    onWritten: (() -> Unit)? = null,
) {
    when (group) {
        is Group.Text -> {
            // A personal-agent notice links its run with a mention; the bar
            // below the text opens it instead.
            val raw = if (message.metadata.raw["personal"]?.get("type")?.string == null) group.p.text else PersonalNoticeText.stripRunLink(group.p.text)
            ChristmasText(raw) { words ->
                val text = MessageText.stripToolPlaceholderLines(words)
                val live = streaming && group.p.state == "streaming"
                // Her bubbles come in with a tap of their own (PersonalBody).
                val reply = if (LocalPersonalChat.current) null else message.id
                val clock = remember { WritingClock() }
                val paced = if (inRows(text)) text else rememberPacedText("${message.id}/${group.id}", text, live, reply = reply, watchedIn = message.id, clock = clock, onStep = LocalThread.current?.let { t -> { more: Boolean -> t.noteReveal(more) } })
                if (onWritten != null && paced.length >= text.length) LaunchedEffect(Unit) { onWritten() }
                androidx.compose.runtime.CompositionLocalProvider(LocalLiveTranslatable provides true, LocalWritingClock provides clock.during(live || paced.length < text.length)) {
                    Box(Modifier.notesTextPress(text)) { MarkdownText(paced, live || paced.length < text.length) }
                }
            }
        }
        is Group.Reasoning -> {
            val stamped = group.ps.mapNotNull { it.reasoningDuration }
            // Some providers (DeepSeek through OpenAI-compatible proxies) close
            // and reopen a reasoning part per chunk, so between chunks the
            // last part reads "done" and the label flipped Thinking…/Thought.
            // While the reply streams, the reasoning group nothing has followed
            // yet is the one still thinking.
            ReasoningRow(
                group.ps,
                streaming = streaming && isLast,
                duration = if (stamped.isEmpty()) message.metadata.reasoningDuration else stamped.sum(),
            )
        }
        // What a chat waits on is over its composer (ComposerApprovals.kt). A
        // subagent's page has none: there the card sits under the step.
        is Group.Tools -> Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            ToolGroupRow(group.ps.map { it.withThread(message.threadId) })
            if (LocalThread.current == null) ApprovalCards(group.ps)
        }
        is Group.Activity -> Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            ActivitySegment(
                group.ps.map { it.withThread(message.threadId) },
                live = streaming && isLast,
                holdOpen = streaming,
                messageDuration = message.metadata.reasoningDuration,
                fold = fold?.let { it to TurnFold.key(message.id, group.id) },
                foldedWhileLive = BotAuthorMeta.from(message.metadata.raw["botAuthor"]) != null,
            )
            if (LocalThread.current == null) ApprovalCards(group.ps)
        }
        is Group.Widget -> WidgetView(group.p, group.html)
        is Group.Completion -> androidx.compose.runtime.CompositionLocalProvider(LocalLiveTranslatable provides true) {
            ChristmasText(group.p.completionResult ?: "") { text ->
                val live = streaming && group.p.state == "input-streaming"
                val clock = remember { WritingClock() }
                val paced = if (inRows(text)) text else rememberPacedText("${message.id}/${group.id}", text, live, watchedIn = message.id, clock = clock)
                if (onWritten != null && paced.length >= text.length) LaunchedEffect(Unit) { onWritten() }
                androidx.compose.runtime.CompositionLocalProvider(LocalWritingClock provides clock.during(live || paced.length < text.length)) {
                    Box(Modifier.notesTextPress(text)) { MarkdownText(paced, live || paced.length < text.length) }
                }
            }
        }
        is Group.Question -> QuestionCard(group.p.withThread(message.threadId))
        is Group.Image -> RemoteImage(group.p.url ?: "")
        is Group.File -> ChatFilePart(group.p)
    }
}

// MARK: - Reply & reactions

/**
 * The message a user message answers, Telegram-style: an accent bar, who
 * wrote it, two lines of it. Tapping jumps there while it is still listed.
 */
@Composable
private fun ReplyQuote(reply: ReplyTo) {
    val thread = LocalThread.current
    val listed = thread?.isListed(reply.messageId) == true
    Row(
        Modifier.widthIn(max = 320.dp)
            .alpha(if (listed) 1f else 0.75f)
            .clip(RoundedCornerShape(12.dp))
            .background(Theme.Surface.code)
            .clickable(enabled = listed) { Haptics.selection(); thread?.jump(reply.messageId) }
            .height(androidx.compose.foundation.layout.IntrinsicSize.Min),
    ) {
        Box(Modifier.width(3.dp).fillMaxHeight().background(Theme.accent))
        Column(Modifier.padding(start = 8.dp, end = 10.dp, top = 6.dp, bottom = 6.dp), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            // Your own words need no name over them: the bar marks the quote (Discord: Wakkana).
            if (reply.role != MessageRole.User) T("Alma", IosFont.caption.semibold, Theme.accent, maxLines = 1)
            T(reply.excerpt.ifEmpty { "Attachment" }, IosFont.caption, Sys.secondaryLabel, maxLines = 2)
        }
    }
}

/** The emoji on a message, each a capsule; tapping one takes it off. */
@Composable
internal fun ReactionChips(message: ChatMessage) {
    val reactions = message.metadata.reactions
    if (reactions.isEmpty()) return
    val thread = LocalThread.current
    val app = LocalApp.current ?: return
    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        reactions.forEach { r ->
            androidx.compose.runtime.key(r.emoji) {
                Box(
                    Modifier.height(26.dp)
                        .clip(RoundedCornerShape(50))
                        .background(Theme.accent.copy(alpha = 0.12f))
                        .border(0.5.dp, Theme.accent.copy(alpha = 0.3f), RoundedCornerShape(50))
                        .clickable(enabled = thread != null) {
                            Haptics.selection()
                            app.scope.launch { thread?.toggleReaction(message.id, r.emoji) }
                        }
                        .padding(horizontal = 8.dp)
                        .semantics { contentDescription = "Remove ${r.emoji}" },
                    contentAlignment = Alignment.Center,
                ) { androidx.compose.material3.Text(r.emoji, fontSize = 15.sp) }
            }
        }
    }
}

/** The quick emoji row at the top of a message's long-press menu. */
@Composable
internal fun ReactionPalette(message: ChatMessage, dismiss: () -> Unit) {
    val thread = LocalThread.current ?: return
    val app = LocalApp.current ?: return
    val active = message.metadata.reactions.map { it.emoji }.toSet()
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 10.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        MessageReaction.quick.forEach { emoji ->
            val on = emoji in active
            Box(
                Modifier.size(36.dp).clip(CircleShape)
                    .background(if (on) Theme.accent.copy(alpha = 0.18f) else Color.Transparent)
                    .clickable {
                        Haptics.selection()
                        dismiss()
                        app.scope.launch { thread.toggleReaction(message.id, emoji) }
                    }
                    .semantics { contentDescription = if (on) "Remove $emoji" else "React with $emoji" },
                contentAlignment = Alignment.Center,
            ) { androidx.compose.material3.Text(emoji, fontSize = 22.sp) }
        }
    }
}

// MARK: - Context menu

/** The message's links (linkMenuItems), then Copy, Select Text, Share:
 *  the shared tail of every message's menu. */
@Composable
fun MessageMenu(text: String, onSelect: (() -> Unit)? = null): List<MenuItem> {
    val context = LocalContext.current
    val links = me.yetone.alma.markdown.linkMenuItems(text)
    return buildList {
        addAll(links)
        add(MenuItem("Copy", "doc.on.doc") {
            copyToClipboard(context, text)
            Haptics.impact(Haptics.Impact.Light)
        })
        if (onSelect != null && text.isNotEmpty()) {
            add(MenuItem("Select Text", "character.cursor.ibeam") { onSelect() })
        }
        add(MenuItem("Share", "square.and.arrow.up") {
            val send = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, text)
            runCatching { context.startActivity(Intent.createChooser(send, null).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
        })
        // chat/LiveTranslate.kt: every agent reply, not just this one.
        add(MenuItem("Live translation", "globe", subtitle = LiveTranslator.mode.label, children = LiveMode.entries.map { m ->
            MenuItem(m.label, checked = LiveTranslator.mode == m) { LiveTranslator.choose(m) }
        }))
    }
}

internal fun copyToClipboard(context: Context, text: String) {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    cm.setPrimaryClip(ClipData.newPlainText(null, text))
}

/** "Quote…": pick a passage of the message to reply with (the Select Text
 *  sheet, whose Quote action fills the composer's reply). */
internal fun quoteMenuItem(open: () -> Unit) = MenuItem("Quote…", "text.quote") { open() }

/** "Delete" at the bottom of a message's long-press menu, as on the Mac. */
private fun deleteMenuItems(ask: () -> Unit) = listOf(MenuItem.Divider, MenuItem("Delete", "trash", destructive = true) { ask() })

/** Asks before deleting (it can't be undone, and it leaves the Mac's copy
 *  gone too), then says so if the Mac refused. Always composed with its row
 *  (the `.modifier` on iOS): the delete outlives the dialog closing. */
@Composable
private fun DeleteMessageConfirm(message: ChatMessage, thread: ThreadModel?, isPresented: Boolean, onDismiss: () -> Unit) {
    val scope = rememberCoroutineScope()
    var failure by remember { mutableStateOf<String?>(null) }
    if (isPresented) {
        me.yetone.alma.design.IosConfirmationDialog(
            title = "Delete this message?",
            message = "It's removed from this chat on your computer too. This can't be undone.",
            buttons = listOf(
                me.yetone.alma.design.AlertButton("Delete", me.yetone.alma.design.AlertButton.Role.Destructive) {
                    Haptics.impact(Haptics.Impact.Medium)
                    scope.launch { failure = thread?.delete(message) }
                },
                me.yetone.alma.design.AlertButton("Cancel", me.yetone.alma.design.AlertButton.Role.Cancel),
            ),
            onDismiss = onDismiss,
        )
    }
    failure?.let { msg ->
        me.yetone.alma.design.IosAlert(
            title = "Couldn't delete the message",
            message = msg,
            buttons = listOf(me.yetone.alma.design.AlertButton("OK", me.yetone.alma.design.AlertButton.Role.Cancel)),
            onDismiss = { failure = null },
        )
    }
}

/**
 * A long press anywhere on the row (`.contextMenu`). It does not take taps
 * from the buttons inside; once it fires, the rest of the touch is swallowed
 * so the button under the finger does not also act.
 *
 * It waits as long as iOS's context menu (the system's 400ms caught a finger
 * that rested a moment before a scroll), and a touch that lands while the
 * list is still moving only stops it, as on iOS (Discord: sukkk).
 */
internal fun Modifier.longPressMenu(onLongPress: () -> Unit): Modifier = composed {
    val scrolling = rememberUpdatedState(LocalListScrolling.current)
    pointerInput(Unit) { longPressGesture({ scrolling.value() }, onLongPress) }
}

/** Told which part's words a press in AssistantRow began on. */
private val LocalOnTextPress = androidx.compose.runtime.staticCompositionLocalOf<((String) -> Unit)?> { null }

/** Tells AssistantRow a press began on [text], without taking the press:
 *  links, the long press and scrolling all still get it. */
@Composable
private fun Modifier.notesTextPress(text: String): Modifier {
    val note = LocalOnTextPress.current ?: return this
    return pointerInput(text, note) {
        awaitEachGesture {
            awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
            note(text)
        }
    }
}

/** Whether the list a row sits in is scrolling (a fling a touch may stop). */
internal val LocalListScrolling = androidx.compose.runtime.staticCompositionLocalOf<() -> Boolean> { { false } }

internal const val LONG_PRESS_MENU_MS = 550L

private suspend fun androidx.compose.ui.input.pointer.PointerInputScope.longPressGesture(scrolling: () -> Boolean, onLongPress: () -> Unit) {
    awaitEachGesture {
        val down = awaitFirstDown(requireUnconsumed = false)
        if (scrolling()) return@awaitEachGesture
        val slop = viewConfiguration.touchSlop
        var ended = false
        withTimeoutOrNull(maxOf(viewConfiguration.longPressTimeoutMillis, LONG_PRESS_MENU_MS)) {
            while (true) {
                val ev = awaitPointerEvent()
                val c = ev.changes.firstOrNull { it.id == down.id }
                if (c == null || !c.pressed || c.isConsumed || (c.position - down.position).getDistance() > slop) {
                    ended = true
                    return@withTimeoutOrNull
                }
            }
        }
        if (ended) return@awaitEachGesture
        Haptics.impact(Haptics.Impact.Medium)
        onLongPress()
        // Swallow the rest of this finger's touch before the children see
        // it — this finger's only, and only while it is down. Swallowing
        // every pointer until none was pressed held on to the row when the
        // menu took the touch away or another finger stayed: every touch
        // after landed in this loop, was consumed before the list saw it,
        // and the thread wouldn't scroll again (X: @Orz_C).
        while (true) {
            val ev = awaitPointerEvent(PointerEventPass.Initial)
            val c = ev.changes.firstOrNull { it.id == down.id } ?: break
            c.consume()
            if (!c.pressed) break
        }
    }
}

/**
 * The lifted message over a dimmed thread with the menu under it — what
 * `.contextMenu(menuItems:preview:)` shows.
 */
@Composable
internal fun MessageContextMenu(
    /** Read here, so that showing a menu made ready leaves the row alone. */
    expanded: () -> Boolean,
    items: List<MenuItem>, alignEnd: Boolean, anchor: ContextMenuAnchor, onDismiss: () -> Unit,
    header: (@Composable (dismiss: () -> Unit) -> Unit)? = null,
    preview: @Composable () -> Unit,
) {
    // iOS `.contextMenu { } preview: { }` on a message: the preview stands
    // over the message, its text where the message's was (the preview's
    // 16pt padding above it), the menu centred under it.
    IosContextMenu(
        expanded(), onDismiss, items, anchor,
        previewBackground = Color.Transparent, previewShape = RoundedCornerShape(18.dp),
        menuCentered = true, ownSize = true, previewEnd = alignEnd, previewTop = if (alignEnd) 0.dp else (-16).dp,
        menuHeader = header,
        preview = preview,
    )
}


/**
 * What a long press lifts: the message at reading size, cut off with a
 * fade when it runs long. Lifting the row itself shrank a long answer
 * (tool calls and all) into an unreadable thumbnail.
 */
@Composable
fun MessagePreview(text: String, user: Boolean) {
    val maxHeight = 380.dp
    val fill = if (user) Theme.Bubble.user else Theme.Surface.background
    val width = min(LocalConfiguration.current.screenWidthDp - 32, 560).dp
    var tall by remember { mutableStateOf(false) }
    Box(
        Modifier
            // Outside `.layout`, so it sees the capped height: inside, it drew the
            // fade at the bottom of the full message, where the clip hid it.
            .drawWithContent {
                drawContent()
                // Only a message past the cap fades out, saying there is more.
                if (tall) {
                    val fade = 56.dp.toPx()
                    drawRect(
                        Brush.verticalGradient(listOf(fill.copy(alpha = 0f), fill), startY = size.height - fade, endY = size.height),
                        topLeft = androidx.compose.ui.geometry.Offset(0f, size.height - fade),
                        size = androidx.compose.ui.geometry.Size(size.width, fade),
                    )
                }
            }
            .layout { m, c ->
                val p = m.measure(c.copy(maxHeight = Constraints.Infinity))
                // Under its own cap, and under the room the menu leaves it.
                val cap = min(maxHeight.roundToPx(), c.maxHeight)
                tall = p.height > cap
                val h = min(p.height, cap)
                layout(p.width, h) { p.place(0, 0) }
            }
            .clipToBounds()
            .background(fill),
    ) {
        if (user) {
            // A short message keeps its bubble width; a long one wraps.
            // What the user typed, never looked up as a UI string: through `T`,
            // "Message 18 …" came out as 「给 18 … 发消息」 in Chinese.
            // A long paste is laid out only as far as can show.
            androidx.compose.material3.Text(PreviewHead.of(text), Modifier.widthIn(max = width).padding(horizontal = 14.dp, vertical = 9.dp), color = Theme.Bubble.userText, style = IosFont.message, maxLines = PreviewHead.LINES)
        } else {
            Box(Modifier.width(width).padding(16.dp)) {
                CompositionLocalProvider(LocalMarkdownSelectable provides false, me.yetone.alma.markdown.LocalMarkdownHead provides maxHeight) {
                    MarkdownText(remember(text) { MessageText.stripToolPlaceholderLines(text) })
                }
            }
        }
    }
}

/** What a preview can show of a plain text: more of it than 380 dp ever holds. */
internal object PreviewHead {
    /** Lines are over 13 dp tall at the smallest text size. */
    const val LINES = 60
    private const val CHARS = 8_000

    fun of(text: String): String {
        if (text.length <= CHARS) return text
        return text.substring(0, if (Character.isHighSurrogate(text[CHARS - 1])) CHARS - 1 else CHARS)
    }
}

// MARK: - Select Text

private const val QUOTE_ACTION_ID = 0x51A0
private const val ASK_SIDE_ACTION_ID = 0x51A1

/** The message as plain selectable text: drag the handles to copy any part,
 *  or quote it: [onQuote] replies to the message with just that passage
 *  (null where the message can't be replied to: still streaming, not saved).
 *  [onQuoteSelection] is the same with where the passage was picked, so a
 *  passage that shows more than once is quoted from that place.
 *  [onAskSide] asks about the passage beside the chat (SideChatPage.kt). */
@Composable
fun SelectTextSheet(
    text: String,
    onQuote: ((String) -> Unit)? = null,
    onQuoteSelection: ((QuotedSelection) -> Unit)? = null,
    onAskSide: ((String) -> Unit)? = null,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    var selection by remember { mutableStateOf(QuotedSelection()) }
    val wants = onQuoteSelection ?: onQuote?.let { q -> { s: QuotedSelection -> q(s.text) } }
    val quote: ((QuotedSelection) -> Unit)? = wants?.let { q -> { s: QuotedSelection -> Haptics.selection(); q(s); onDismiss() } }
    val askSide: ((QuotedSelection) -> Unit)? = onAskSide?.let { ask -> { s: QuotedSelection -> Haptics.selection(); ask(s.text); onDismiss() } }
    IosSheet(onDismiss, background = Theme.Surface.background) {
        NavBar(
            title = { NavTitle("Select Text") },
            leading = {
                NavTextButton("Copy All") {
                    copyToClipboard(context, text)
                    Haptics.impact(Haptics.Impact.Light)
                    onDismiss()
                }
            },
            trailing = { NavTextButton("Done") { onDismiss() } },
        )
        SelectableText(text, Modifier.fillMaxWidth().weight(1f), onSelection = { selection = it }, onQuote = quote, onAskSide = askSide)
        if (quote != null || askSide != null) {
            val enabled = selection.text.isNotEmpty()
            // One under the other where the two don't fit on a line.
            FlowRow(
                Modifier.fillMaxWidth().navigationBarsPadding().padding(horizontal = Theme.Spacing.gutter, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (quote != null) SelectionPill("text.quote", if (enabled) "Quote Selection" else "Select a passage to quote", enabled) { quote(selection) }
                // Until something is selected there is one hint, not two.
                if (askSide != null && (enabled || quote == null)) {
                    SelectionPill("plus.bubble", "Ask in Side Chat", enabled, Modifier.testTag("askInSideChat")) { askSide(selection) }
                }
            }
        }
    }
}

/** What to do with the passage selected, under the text. */
@Composable
private fun SelectionPill(icon: String, title: String, enabled: Boolean, modifier: Modifier = Modifier, action: () -> Unit) {
    Row(
        modifier
            .clip(RoundedCornerShape(50))
            .background(Sys.fill)
            .pressable(enabled = enabled, onClick = action)
            .padding(horizontal = 18.dp, vertical = 11.dp)
            .alpha(if (enabled) 1f else 0.4f),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Sym(icon, 17.dp, Theme.accent)
        T(title, IosFont.body, Theme.accent)
    }
}

/** What the reader selected to quote, and where (UTF-16, in the sheet's
 *  text, [SelectableTextStyle.plain]): [start] until [end], or -1 with no
 *  selection. */
data class QuotedSelection(val text: String = "", val start: Int = -1, val end: Int = -1)

@Composable
private fun SelectableText(text: String, modifier: Modifier, onSelection: (QuotedSelection) -> Unit = {}, onQuote: ((QuotedSelection) -> Unit)? = null, onAskSide: ((QuotedSelection) -> Unit)? = null) {
    val label = Sys.label.toArgb()
    val link = Theme.accent.toArgb()
    val currentSelection by rememberUpdatedState(onSelection)
    val currentQuote by rememberUpdatedState(onQuote)
    val currentAskSide by rememberUpdatedState(onAskSide)
    // The TextView scrolls itself (SelectableScrollText): wrapped in
    // Compose's verticalScroll it took every touch and never scrolled, and
    // inside a NestedScrollView a selection could not be dragged past what
    // showed (Discord: flyingcrp, twice).
    AndroidView(
        factory = { ctx ->
            fun TextView.selected(): QuotedSelection {
                val a = selectionStart.coerceAtLeast(0)
                val b = selectionEnd.coerceAtLeast(0)
                if (a == b) return QuotedSelection()
                val s = this.text.subSequence(minOf(a, b), maxOf(a, b)).toString().trim()
                return if (s.isEmpty()) QuotedSelection() else QuotedSelection(s, minOf(a, b), maxOf(a, b))
            }
            val textView = object : SelectableScrollText(ctx) {
                override fun onSelectionChanged(selStart: Int, selEnd: Int) {
                    super.onSelectionChanged(selStart, selEnd)
                    currentSelection(selected())
                }
            }.apply {
                // "Quote" first in the menu over a selection, next to Copy.
                customSelectionActionModeCallback = object : android.view.ActionMode.Callback {
                    override fun onCreateActionMode(mode: android.view.ActionMode, menu: android.view.Menu): Boolean {
                        if (currentQuote != null) menu.add(android.view.Menu.NONE, QUOTE_ACTION_ID, 0, "Quote")
                        if (currentAskSide != null) menu.add(android.view.Menu.NONE, ASK_SIDE_ACTION_ID, 1, L10n.tr("Ask in Side Chat"))
                        return true
                    }
                    override fun onPrepareActionMode(mode: android.view.ActionMode, menu: android.view.Menu) = false
                    override fun onActionItemClicked(mode: android.view.ActionMode, item: android.view.MenuItem): Boolean {
                        val act = when (item.itemId) {
                            QUOTE_ACTION_ID -> currentQuote
                            ASK_SIDE_ACTION_ID -> currentAskSide
                            else -> return false
                        }
                        val s = selected()
                        if (s.text.isNotEmpty()) act?.invoke(s)
                        mode.finish()
                        return true
                    }
                    override fun onDestroyActionMode(mode: android.view.ActionMode) {}
                }
                setTextIsSelectable(true)
                setTextSize(TypedValue.COMPLEX_UNIT_SP, 17f)
                typeface = runCatching { ResourcesCompat.getFont(ctx, R.font.inter_regular) }.getOrNull() ?: Typeface.DEFAULT
                val d = ctx.resources.displayMetrics.density
                setPadding((16 * d).toInt(), (12 * d).toInt(), (16 * d).toInt(), (32 * d).toInt())
                setLineSpacing(3 * d, 1f)
                autoLinkMask = 0
                movementMethod = KeepSelection
            }
            textView
        },
        update = { view ->
            view.setTextColor(label)
            view.setLinkTextColor(link)
            if (view.tag != text) {
                view.tag = text
                val styled = SelectableTextStyle.styled(text, view.context)
                Linkify.addLinks(styled, Linkify.WEB_URLS)
                view.setText(styled, TextView.BufferType.SPANNABLE)
            }
        },
        modifier = modifier,
    )
}

/**
 * Markdown read as text: headings bold, emphasis and code set in their
 * faces, the markup characters gone. What is copied is what is seen.
 */
internal object SelectableTextStyle {
    private val heading = Regex("""^(#{1,6})\s+(.*)$""")
    /** `code`, **strong**, __strong__, *em*, _em_, [text](url) — inline only, whitespace kept. */
    private val inlineToken = Regex("""`([^`]+)`|\*\*(.+?)\*\*|__(.+?)__|\*([^*\s][^*]*?)\*|(?<![\w])_([^_\s][^_]*?)_(?![\w])|\[([^\]]+)\]\(([^)\s]+)\)""")

    /** The text [styled] makes, without its looks: what the sheet shows,
     *  character for character. */
    fun plain(markdown: String): String {
        val out = StringBuilder()
        var inFence = false
        for (raw in markdown.split("\n")) {
            val trimmed = raw.trim(' ', '\t')
            if (trimmed.startsWith("```")) { inFence = !inFence; continue }
            if (trimmed.isEmpty() && !inFence) continue
            if (out.isNotEmpty()) out.append("\n")
            if (inFence) {
                out.append(raw)
            } else {
                val m = heading.find(trimmed)
                inlinePlain(if (m != null) m.groupValues[2] else raw, out)
            }
        }
        return out.toString()
    }

    private fun inlinePlain(text: String, out: StringBuilder) {
        var i = 0
        for (m in inlineToken.findAll(text)) {
            out.append(text, i, m.range.first)
            val g = m.groups
            when {
                g[1] != null -> out.append(g[1]!!.value)
                g[2] != null || g[3] != null -> inlinePlain((g[2] ?: g[3])!!.value, out)
                g[4] != null || g[5] != null -> inlinePlain((g[4] ?: g[5])!!.value, out)
                g[6] != null -> inlinePlain(g[6]!!.value, out)
            }
            i = m.range.last + 1
        }
        out.append(text, i, text.length)
    }

    fun styled(markdown: String, context: Context): SpannableStringBuilder {
        val bodySp = 17f
        val out = SpannableStringBuilder()
        var inFence = false
        for (raw in markdown.split("\n")) {
            val trimmed = raw.trim(' ', '\t')
            if (trimmed.startsWith("```")) { inFence = !inFence; continue }
            // Paragraph spacing already parts the blocks; a blank line on top doubles it.
            if (trimmed.isEmpty() && !inFence) continue
            if (out.isNotEmpty()) out.append("\n")
            val start = out.length
            if (inFence) {
                out.append(raw)
                out.setSpan(TypefaceSpan("monospace"), start, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                out.setSpan(AbsoluteSizeSpan((bodySp * 0.92f).roundToInt(), true), start, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            } else {
                val m = heading.find(trimmed)
                if (m != null) {
                    val level = m.groupValues[1].length
                    inlineMd(m.groupValues[2], out, bodySp)
                    val size = bodySp + max(0, 4 - level) * 2
                    out.setSpan(AbsoluteSizeSpan(size.roundToInt(), true), start, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                    out.setSpan(StyleSpan(Typeface.BOLD), start, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                } else {
                    inlineMd(raw, out, bodySp)
                }
            }
            // Paragraph spacing 10 after each line.
            out.setSpan(ParagraphGap(context), start, out.length, Spanned.SPAN_INCLUSIVE_EXCLUSIVE)
        }
        return out
    }

    /** `NSParagraphStyle.paragraphSpacing = 10` on the line's last row. */
    private class ParagraphGap(context: Context) : android.text.style.LineHeightSpan {
        private val gap = (10 * context.resources.displayMetrics.density).roundToInt()
        override fun chooseHeight(text: CharSequence, start: Int, end: Int, spanstartv: Int, lineHeight: Int, fm: android.graphics.Paint.FontMetricsInt) {
            val spanEnd = (text as? Spanned)?.getSpanEnd(this) ?: return
            if (end >= spanEnd) { fm.descent += gap; fm.bottom += gap }
        }
    }

    private fun inlineMd(text: String, out: SpannableStringBuilder, bodySp: Float) {
        var i = 0
        for (m in inlineToken.findAll(text)) {
            out.append(text, i, m.range.first)
            val s = out.length
            val g = m.groups
            when {
                g[1] != null -> {
                    out.append(g[1]!!.value)
                    out.setSpan(TypefaceSpan("monospace"), s, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                    out.setSpan(AbsoluteSizeSpan((bodySp * 0.92f).roundToInt(), true), s, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                }
                g[2] != null || g[3] != null -> {
                    inlineMd((g[2] ?: g[3])!!.value, out, bodySp)
                    out.setSpan(StyleSpan(Typeface.BOLD), s, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                }
                g[4] != null || g[5] != null -> {
                    inlineMd((g[4] ?: g[5])!!.value, out, bodySp)
                    out.setSpan(StyleSpan(Typeface.ITALIC), s, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                }
                g[6] != null -> {
                    inlineMd(g[6]!!.value, out, bodySp)
                    out.setSpan(URLSpan(g[7]!!.value), s, out.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                }
            }
            i = m.range.last + 1
        }
        out.append(text, i, text.length)
    }
}

// MARK: - Reasoning

@Composable
fun ReasoningRow(parts: List<Part>, streaming: Boolean, duration: Double?) {
    var expanded by remember { mutableStateOf(DevFlags.expandAll) }
    val label = when {
        streaming -> "Thinking…"
        duration != null && duration > 0 -> "Thought for ${ReasoningText.format(duration)}"
        else -> "Thought"
    }
    val spec = Motion.spring<Float>(0.22, 1.0)
    val rotation by animateFloatAsState(if (expanded) 90f else 0f, spec, label = "reasoning-chevron")
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(
            Modifier.pressable(scale = 1f, dim = 0.5f) {
                expanded = !expanded
                Haptics.selection()
            },
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            T(label, IosFont.subheadline.medium, Sys.secondaryLabel, Modifier.shimmer(streaming))
            Sym("chevron.right", IosFont.caption2.semibold, Sys.tertiaryLabel, Modifier.rotate(rotation))
        }
        AnimatedVisibility(
            expanded,
            enter = fadeIn(Motion.spring(0.22, 1.0)) + expandVertically(Motion.spring(0.22, 1.0)),
            exit = fadeOut(Motion.spring(0.22, 1.0)) + shrinkVertically(Motion.spring(0.22, 1.0)),
        ) {
            val bar = Theme.Surface.separator
            Box(
                Modifier.drawWithContent {
                    drawContent()
                    drawRect(bar, size = androidx.compose.ui.geometry.Size(2.dp.toPx(), size.height))
                }.padding(start = 12.dp),
            ) {
                LiveThinking(ReasoningText.joined(parts.map { it.text }), streaming, IosFont.subheadline, Sys.secondaryLabel)
            }
        }
    }
}

object ReasoningText {
    /**
     * Mirrors the desktop `joinReasoningParts`: summary parts are whole
     * paragraphs and keep a blank line between them, but some OpenAI-compatible
     * proxies open a new reasoning part per streamed token, so a short
     * single-line fragment on either side of a seam is glued back verbatim.
     */
    fun joined(texts: List<String>): String {
        val fragmentMax = 32
        fun isFragment(t: String) = t.length <= fragmentMax && !t.contains("\n")
        fun opensParagraph(t: String): Boolean {
            val s = t.trimStart()
            return s.startsWith("**") || s.startsWith("#")
        }
        val out = StringBuilder()
        var prev: String? = null
        for (text in texts) {
            if (text.isEmpty()) continue
            val p = prev
            if (p != null) {
                if (out.endsWith("\n") || text.startsWith("\n") || (!opensParagraph(text) && (isFragment(p) || isFragment(text)))) {
                    out.append(text)
                } else {
                    out.append("\n\n").append(text)
                }
            } else {
                out.setLength(0)
                out.append(text)
            }
            prev = text
        }
        return out.toString()
    }

    fun format(seconds: Double): String =
        if (seconds < 60) "${Math.round(seconds)}s" else "${(seconds / 60).toInt()}m ${(seconds % 60).toInt()}s"
}

// MARK: - Tools

@Composable
fun ToolGroupRow(parts: List<Part>) {
    var selected by remember { mutableStateOf<Part?>(null) }
    var autoOpened by remember { mutableStateOf(false) }
    val thread = LocalThread.current
    val workspace = thread?.workspace
    val openSubagentPart = LocalOpenSubagentPart.current

    /**
     * A finished Write/Edit whose file the panel knows about opens its
     * diff there instead of the raw tool sheet.
     */
    fun changesRoute(p: Part): WorkspaceRoute? {
        if ((p.toolName ?: "") !in listOf("Write", "Edit", "MultiEdit") || p.state != "output-available") return null
        val path = p.input["file_path"]?.string ?: p.input["path"]?.string ?: return null
        return workspace?.routeForWrite(path)
    }

    fun open(p: Part) {
        Haptics.selection()
        val route = changesRoute(p)
        if (route != null && workspace != null) workspace.openRequest = route
        else if (SubagentCall.isSubagent(p) && openSubagentPart != null) openSubagentPart(p.id)
        else selected = p
    }

    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Theme.Surface.code)) {
        parts.forEach { p ->
            androidx.compose.runtime.key(p.id) {
                Box(Modifier.pressableRow { open(p) }) { ToolLine(p) }
                if (p.id != parts.lastOrNull()?.id) {
                    Box(Modifier.fillMaxWidth().padding(start = 30.dp).height(0.5.dp).background(Sys.separator))
                }
            }
        }
    }
    selected?.let { p ->
        // A delegated agent opens on its own work, not the Task call's JSON.
        val threadId = p.threadIdHint ?: thread?.threadId
        if (SubagentCall.isSubagent(p) && threadId != null) {
            SubagentSheet(p, threadId) { selected = null }
        } else {
            ToolDetailSheet(p) { selected = null }
        }
    }
    LaunchedEffect(if (BuildConfig.DEBUG) DevFlags.toolAutoOpenEpoch.intValue else 0) {
        if (BuildConfig.DEBUG) {
            val first = parts.firstOrNull()
            // iOS presents only the first group's sheet (a second .sheet is
            // refused while one is up); here each would stack its own window.
            if (DevFlags.openFirstTool && !autoOpened && first != null && DevFlags.claimToolAutoOpen()) { autoOpened = true; selected = first }
        }
    }
    // A group the list scrolled away takes its sheet with it: hand the
    // launch open on to one still on screen.
    DisposableEffect(Unit) { onDispose { if (autoOpened) DevFlags.releaseToolAutoOpen() } }
}

/**
 * The one-line reading of a tool call, mirroring the desktop terse row
 * (rowForToolPart in activity-segment.tsx): a verb, the thing it acted
 * on, and for edits the added/removed line counts. "Ran List the
 * workspace" and "Used skill academy-guide" instead of "Bash ls -la" and
 * a bare "Skill".
 */
data class ToolRowLabel(
    var verb: String,
    var `object`: String,
    /** The object is code-ish (a command, path, pattern, url): set in mono. */
    var mono: Boolean = false,
    var plus: Int? = null,
    var minus: Int? = null,
) {
    companion object {
        private val toolNameSepRe = Regex("[_-]+")
        private val spaces = Regex("\\s+")

        /**
         * mcp_list-files as words. A name that has spaces already is an ACP
         * agent's title for the call, often a command: it only goes on one
         * line, for split at its dashes `scp -o` read `scp  o`.
         */
        fun spoken(name: String): String =
            if (name.any { it.isWhitespace() }) name.take(300).trim().replace(spaces, " ")
            else name.replace(toolNameSepRe, " ")

        fun lines(s: String?): Int? {
            if (s.isNullOrEmpty()) return null
            return s.count { it == '\n' } + 1
        }

        /** Up to three trailing path segments, like the desktop shortenPath. */
        fun shortenPath(raw: String): String {
            val segs = raw.split("/").filter { it.isNotEmpty() }
            if (segs.size <= 3) return segs.joinToString("/")
            return segs.takeLast(3).joinToString("/")
        }

        fun from(part: Part): ToolRowLabel {
            val name = part.toolName ?: "tool"
            // ACP providers nest the real arguments under `args`.
            val input = if (part.input["args"]?.obj != null) part.input["args"]!! else part.input
            fun str(k: String): String? {
                val v = input[k]?.string?.trim() ?: return null
                return v.ifEmpty { null }
            }
            fun path(vararg keys: String): String {
                for (k in keys) str(k)?.let { return shortenPath(it) }
                return ""
            }
            return when (name) {
                "Read" -> ToolRowLabel("Read", path("file_path", "path"), mono = true)
                "Glob" -> ToolRowLabel("Globbed", str("pattern") ?: "", mono = true)
                "Grep" -> ToolRowLabel("Searched", str("pattern") ?: "", mono = true)
                "WebSearch" -> ToolRowLabel("Searched web", str("query") ?: "")
                "WebFetch" -> ToolRowLabel("Fetched", str("url") ?: "", mono = true)
                "Edit" -> ToolRowLabel("Edited", path("file_path", "path"), mono = true, plus = lines(str("new_string")), minus = lines(str("old_string")))
                "MultiEdit" -> {
                    var plus = 0
                    var minus = 0
                    for (e in input["edits"]?.array ?: emptyList()) {
                        plus += lines(e["new_string"]?.string) ?: 0
                        minus += lines(e["old_string"]?.string) ?: 0
                    }
                    ToolRowLabel("Edited", path("file_path", "path"), mono = true, plus = if (plus > 0) plus else null, minus = if (minus > 0) minus else null)
                }
                "Write" -> ToolRowLabel("Wrote", path("file_path", "path"), mono = true, plus = lines(str("content")))
                "NotebookEdit" -> ToolRowLabel("Edited", path("file_path", "notebook_path"), mono = true)
                "Bash" -> {
                    val d = str("description")
                    if (d != null) ToolRowLabel("Ran", d) else ToolRowLabel("Ran", (str("command") ?: "").take(80), mono = true)
                }
                "run_script" -> ToolRowLabel("Ran", str("description") ?: "code script")
                "BashOutput" -> ToolRowLabel("Checked", "shell output")
                "TaskOutput" -> {
                    val id = str("task_id") ?: str("taskId") ?: ""
                    ToolRowLabel("Checked", if (id.isEmpty()) "task" else "task ${id.take(9)}", mono = id.isNotEmpty())
                }
                "KillShell" -> ToolRowLabel("Killed", "shell")
                "Skill" -> ToolRowLabel("Used skill", str("skill") ?: str("name") ?: "")
                "TodoWrite" -> ToolRowLabel("Updated", "todos")
                "Task", "Agent" -> ToolRowLabel("Delegated", str("description") ?: str("prompt") ?: "")
                else -> {
                    // Unknown tools read as their name, plus the first short string
                    // argument as the object — the desktop's generic fallback.
                    val verb = spoken(name)
                    var obj = ""
                    input.obj?.let { o ->
                        for (k in o.keys.sorted()) {
                            val v = o[k]?.string
                            if (!v.isNullOrEmpty() && v.length < 200) { obj = v; break }
                        }
                    }
                    ToolRowLabel(verb, obj)
                }
            }
        }
    }
}

@Composable
fun ToolLine(part: Part) {
    val icon = when (part.toolName ?: "") {
        "Bash", "run_script", "BashOutput", "KillShell" -> "terminal"
        "Read" -> "doc.text"
        "Write", "Edit", "MultiEdit", "NotebookEdit" -> "pencil"
        "Grep", "Glob", "WebSearch" -> "magnifyingglass"
        "WebFetch" -> "globe"
        "Task", "Agent", "TaskOutput" -> "person.2"
        "TodoWrite" -> "checklist"
        "Skill" -> "book.closed"
        else -> "wrench"
    }
    val status: Pair<String, Color>? = when (part.state) {
        "output-error" -> "xmark.circle.fill" to Theme.Text.destructive
        "output-available" -> "checkmark.circle.fill" to Sys.secondaryLabel
        "approval-requested" -> "hand.raised.fill" to Theme.Status.waiting
        else -> null
    }
    val label = ToolRowLabel.from(part)
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 9.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.width(18.dp), contentAlignment = Alignment.Center) { Sym(icon, IosFont.footnote, Sys.secondaryLabel) }
        Row(Modifier.weight(1f), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            T(label.verb, IosFont.subheadline.medium, Sys.label, maxLines = 1)
            if (label.`object`.isNotEmpty()) {
                T(
                    label.`object`,
                    if (label.mono) IosFont.subheadline.monospaced else IosFont.subheadline,
                    Sys.secondaryLabel,
                    Modifier.weight(1f, fill = false),
                    maxLines = 1,
                    overflow = if (label.mono) TextOverflow.MiddleEllipsis else TextOverflow.Ellipsis,
                )
            }
            if (label.plus != null || label.minus != null) {
                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    label.plus?.let { T("+$it", IosFont.caption.tabular, Theme.accent) }
                    label.minus?.let { T("-$it", IosFont.caption.tabular, Theme.Text.destructive) }
                }
            }
        }
        Spacer(Modifier.width(4.dp))
        if (status != null) {
            Sym(status.first, IosFont.footnote, status.second)
        } else {
            Spinner(SpinnerSize.mini)
        }
    }
}

/** Shell-style outputs ({stdout, stderr, exitCode}) read as a terminal transcript; anything else falls back to JSON. */
private data class ShellResult(
    val stdout: String,
    val stderr: String,
    val exitCode: Int?,
    val durationMs: Double?,
    val timedOut: Boolean,
    // BashOutput reads a background shell that may still be going, or that
    // a signal ended (electron/tools/bashOutput.ts).
    val running: Boolean = false,
    val signal: String? = null,
)

/** A BashOutput read's run time, from its start and finish stamps. */
private fun shellDurationMs(o: Map<String, JsonValue>): Double? {
    val start = o["startedAt"]?.string?.let { runCatching { java.time.Instant.parse(it) }.getOrNull() } ?: return null
    val end = o["finishedAt"]?.string?.let { runCatching { java.time.Instant.parse(it) }.getOrNull() } ?: return null
    return (end.toEpochMilli() - start.toEpochMilli()).toDouble()
}

private fun shellResult(part: Part): ShellResult? {
    val so = part.streamingOutput
    if (so != null && part.output.isNull) return ShellResult(so.stdout, so.stderr, null, null, false)
    val o = part.output.obj ?: return null
    if (o["stdout"] == null && o["stderr"] == null) return null
    return ShellResult(
        stdout = o["stdout"]?.string ?: "",
        stderr = o["stderr"]?.string ?: "",
        exitCode = o["exitCode"]?.int,
        durationMs = o["durationMs"]?.double ?: shellDurationMs(o),
        timedOut = o["timedOut"]?.bool ?: false,
        running = o["running"]?.bool ?: false,
        signal = o["signal"]?.string,
    )
}

/** A titled box of code in the tool sheet. */
private class CodePart(val key: String, val title: String, val text: String, val error: Boolean = false)

@Composable
fun ToolDetailSheet(part: Part, onDismiss: () -> Unit) {
    val shell = shellResult(part)
    val outputText: String = run {
        part.output.string?.let { return@run it }
        if (part.output.isNull) return@run ""
        // A tool that returns a document (WebFetch's `markdown`) reads as that
        // document. Pretty JSON put it on one escaped line tens of thousands of
        // characters wide, which drew nothing (Discord report: an empty Output).
        part.output.obj?.let { o ->
            for (key in listOf("markdown", "content", "text", "output", "result")) {
                val v = o[key]?.string
                if (!v.isNullOrEmpty()) return@run v
            }
        }
        part.output.prettyText
    }
    // The one input that matters gets the code box; the rest are a quiet key/value list.
    // ACP providers nest the real arguments under `args`.
    val input: JsonValue = if (part.input["args"]?.obj != null) part.input["args"]!! else part.input
    val primaryInput: Pair<String, String>? = run {
        for (key in listOf("command", "code", "content", "new_string", "query", "pattern", "prompt", "url", "file_path", "path")) {
            val v = input[key]?.string
            if (!v.isNullOrEmpty()) return@run key to v
        }
        null
    }
    val label = ToolRowLabel.from(part)
    val changes = remember(part.toolName, input, part.output) { EditChange.of(part.toolName, input, part.output) }
    val secondaryInputs: List<Pair<String, String>> = run {
        // A background shell's id and wait time say nothing to a reader.
        if (part.toolName == "BashOutput") return@run emptyList()
        val o = input.obj ?: return@run emptyList()
        val headline = label.`object`
        o.keys.sorted().mapNotNull { k ->
            if (k == primaryInput?.first) return@mapNotNull null
            // The diff above already shows them.
            if (changes != null && k in setOf("old_string", "new_string", "content", "edits")) return@mapNotNull null
            val v = o[k]!!
            // Already shown as the sheet's headline (Bash description, skill name…).
            if (v.string?.trim() == headline) return@mapNotNull null
            val text = v.string ?: (if (v.isNull) "" else v.prettyText)
            if (text.isEmpty()) null else k to text
        }
    }

    // The code this sheet shows, as titled boxes in the order they stand in.
    val sections = buildList {
        if (changes == null) {
            if (primaryInput != null) add(CodePart("in", primaryInput.first.replace("_", " ").split(" ").joinToString(" ") { w -> w.lowercase().replaceFirstChar { it.uppercase() } }, primaryInput.second))
            else if (!input.isNull && input.obj == null) add(CodePart("in", "Input", input.string ?: input.prettyText))
        }
        if (shell != null) {
            add(CodePart("out", "Output", shell.stdout))
            add(CodePart("err", "Errors", shell.stderr, error = true))
        } else add(CodePart("out", "Output", outputText))
    }.filter { it.text.isNotEmpty() }
    val changesTitle = if (part.toolName == "Write") "Content" else "Changes"
    val headline = label.`object`.takeIf { it.isNotEmpty() && it != primaryInput?.second?.trim() }

    IosSheet(onDismiss, rememberSheetState(skipPartiallyExpanded = false), twoDetents = true, background = Theme.Surface.background) {
        NavBar(
            title = { NavTitle(label.verb) },
            trailing = { NavTextButton("Done") { onDismiss() } },
        )
        val sides = remember(changes) { changes.orEmpty().map { DiffSides(it.old, it.new, it.start) } }
        val diffs = rememberDiffs(input["file_path"]?.string ?: input["path"]?.string ?: "", sides)
        val diffScrolls = remember(sides.size) { sides.map { ScrollState(0) } }
        val diffLook = rememberDiffLook()
        val code = sections.map { key(it.key) { rememberCode(it.text) to rememberScrollState() } }
        val codeLook = rememberRowLook(IosFont.code)
        val red = Theme.Text.destructive
        // Everything the sheet says, a paragraph each: what "Select all" copies.
        val all = {
            buildList {
                headline?.let { add(it) }
                part.errorText?.let { add(it) }
                if (sides.isNotEmpty()) add(L10n.tr(changesTitle) + "\n" + sides.joinToString("\n\n") { it.text() })
                val texts = sections.map { it.key to L10n.tr(it.title) + "\n" + it.text }
                texts.filter { it.first == "in" }.forEach { add(it.second) }
                if (secondaryInputs.isNotEmpty()) add(secondaryInputs.joinToString("\n") { (k, v) -> "$k: $v" })
                texts.filter { it.first != "in" }.forEach { add(it.second) }
            }.joinToString("\n\n")
        }
        // A list, its code a few lines to an item: a file written whole, or a
        // command's long output, was laid out to its end before the sheet could move.
        CodeSelection(all, Modifier.weight(1f, fill = false)) {
            LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(Theme.Spacing.gutter)) {
                // The row's reading ("Show working tree status…") leads the
                // sheet unless it is literally the primary input shown below.
                if (headline != null) item("headline") {
                    T(headline, if (label.mono) IosFont.body.monospaced else IosFont.body.medium, Sys.label, Modifier.padding(bottom = 18.dp))
                }
                item("status") { ToolStatusLine(part, shell) }
                part.errorText?.let { item("error") { T(it, IosFont.callout, Theme.Text.destructive, Modifier.padding(top = 18.dp)) } }
                if (diffs.isNotEmpty()) {
                    item("changes") { T(changesTitle, IosFont.caption.semibold, Sys.secondaryLabel, Modifier.padding(top = 18.dp)) }
                    diffs.forEachIndexed { i, diff -> diffItems("change-$i", diff, diffLook, diffScrolls[i], top = 6.dp) }
                }
                fun box(i: Int) = codeItems(
                    sections[i].key, sections[i].title, code[i].first.value, codeLook, code[i].second,
                    top = 18.dp, tint = if (sections[i].error) red else null,
                )
                sections.indices.filter { sections[it].key == "in" }.forEach { box(it) }
                if (secondaryInputs.isNotEmpty()) item("inputs") {
                    Column(Modifier.padding(top = 18.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        secondaryInputs.forEach { (k, v) ->
                            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                ToolArgKey(k)
                                T(v, IosFont.callout, Sys.label)
                            }
                        }
                    }
                }
                sections.indices.filter { sections[it].key != "in" }.forEach { box(it) }
                if (shell != null && shell.stdout.isEmpty() && shell.stderr.isEmpty() && part.state == "output-available") {
                    item("none") { T("No output", IosFont.callout, Sys.tertiaryLabel, Modifier.padding(top = 18.dp)) }
                }
                item("bottom") { Spacer(Modifier.iosBottomSafeArea()) }
            }
        }
    }
}

/**
 * One change an Edit, MultiEdit or Write call makes, drawn as the
 * desktop's EditToolDiff: a line diff numbered from the line it starts at,
 * rather than the raw old/new strings (Discord: tangcuyu).
 */
data class EditChange(val old: String, val new: String, val start: Int) {
    companion object {
        /** A Write past this many lines stays the plain Content box. */
        const val WRITE_DIFF_MAX_LINES = 3000

        fun of(tool: String?, input: JsonValue, output: JsonValue): List<EditChange>? = when (tool) {
            "Write" -> input["content"]?.string
                ?.takeIf { c -> c.count { it == '\n' } < WRITE_DIFF_MAX_LINES }
                ?.let { listOf(EditChange("", it, 1)) }
            // The result names the line the replacement starts at
            // (electron/tools/edit.ts), as the desktop numbers it.
            "Edit" -> {
                val o = input["old_string"]?.string
                val n = input["new_string"]?.string
                if (o != null && n != null) listOf(EditChange(o, n, maxOf(1, output["start_line"]?.int ?: 1))) else null
            }
            "MultiEdit" -> input["edits"]?.array.orEmpty().mapNotNull { e ->
                val o = e["old_string"]?.string
                val n = e["new_string"]?.string
                if (o != null && n != null) EditChange(o, n, 1) else null
            }.ifEmpty { null }
            else -> null
        }
    }
}

@Composable
private fun ToolStatusLine(part: Part, sh: ShellResult?) {
    CompositionLocalProvider(LocalContentColor provides Sys.secondaryLabel) {
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            val style = IosFont.subheadline
            when (part.state) {
                "output-error" -> {
                    Sym("xmark.circle.fill", style, Theme.Text.destructive)
                    T("Failed", style)
                }
                "output-available" -> {
                    val code = sh?.exitCode
                    if (sh != null && sh.running) {
                        Sym("clock", style, Sys.secondaryLabel)
                        T("Running", style)
                    } else if (sh != null && (sh.timedOut || (code != null && code != 0) || sh.signal != null)) {
                        Sym("exclamationmark.circle.fill", style, Theme.Status.waiting)
                        T(if (sh.timedOut) "Timed out" else if (code != null && code != 0) "Exit $code" else "Killed by ${sh.signal}", style)
                    } else {
                        Sym("checkmark.circle.fill", style, Theme.accent)
                        T("Done", style)
                    }
                }
                "approval-requested" -> {
                    Sym("hand.raised.fill", style, Theme.Status.waiting)
                    T("Waiting for approval", style)
                }
                else -> {
                    Spinner(SpinnerSize.small)
                    T("Running", style)
                }
            }
            sh?.durationMs?.let { ms ->
                T("·", style, Sys.tertiaryLabel)
                T(if (ms < 1000) "${ms.toInt()} ms" else String.format(java.util.Locale.US, "%.1f s", ms / 1000), style)
            }
        }
    }
}

// MARK: - Shimmer

/**
 * A highlight that sweeps across the text, like the desktop's
 * `.shimmer-text`. The band moves inside the text's own frame and the text
 * masks it there.
 *
 * [rest] below 1: text at full colour (a paragraph being translated,
 * chat/LiveTranslate.kt) rests at that opacity, and the band brings it
 * back up as it passes; with visual effects off (or Remove animations), or
 * not [active], it only rests.
 */
fun Modifier.shimmer(active: Boolean, rest: Float = 1f): Modifier = composed {
    val plain = me.yetone.alma.design.plainEffects
    if (!active || plain) return@composed if (rest < 1f) graphicsLayer { alpha = rest } else this
    /** Seconds per sweep, the desktop's `shimmerTextSweep` period. */
    val period = 2000
    // 60 fps, as on iOS (postmortem 371): at 30 the band stepped while the
    // chat scrolled under it at 120, and at 120 a sweep that runs as long as
    // a tool does redrew the window twice as often. Read only where it is
    // drawn, so a step redraws the row, never recomposes it.
    val phaseState = remember { androidx.compose.runtime.mutableFloatStateOf(0f) }
    val shown = me.yetone.alma.design.rememberOnScreen()
    androidx.compose.runtime.LaunchedEffect(Unit) {
        var start = -1L
        me.yetone.alma.design.ambientFrames(shown, me.yetone.alma.design.Ambient.Move) { t ->
            if (start < 0) start = t
            phaseState.floatValue = ((t - start) / 1_000_000L % period).toFloat() / period
        }
    }
    val highlight = Sys.label.copy(alpha = 0.75f)
    this
        .graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }
        .drawWithContent {
            drawContent()
            val band = max(size.width * 0.4f, 32.dp.toPx())
            // Fully off the leading edge to fully off the trailing one.
            val x = -band + phaseState.floatValue * (size.width + band)
            if (rest < 1f) {
                // The text's own colour, kept at `rest` off the band.
                val dim = Color.Black.copy(alpha = rest)
                drawRect(Brush.horizontalGradient(listOf(dim, Color.Black, dim), startX = x, endX = x + band), blendMode = BlendMode.DstIn)
            } else {
                drawRect(
                    Brush.horizontalGradient(listOf(Color.Transparent, highlight, Color.Transparent), startX = x, endX = x + band),
                    blendMode = BlendMode.SrcAtop,
                )
            }
        }
}


/** A tool-argument key in its 96pt column. iOS (TextKit) hyphenates a
 *  snake_case key inside its words ("run_in_back-" / "ground"); Android's
 *  hyphenator won't look inside a token with underscores, so the key is laid
 *  out here: whole `word_` pieces fill a line, and the piece that overflows
 *  is handed to the hyphenator alone to find where it may be split. */
@Composable
private fun ToolArgKey(key: String) {
    val style = IosFont.caption.semibold
    val measurer = androidx.compose.ui.text.rememberTextMeasurer()
    val maxPx = with(androidx.compose.ui.platform.LocalDensity.current) { 96.dp.roundToPx() }
    val text = remember(key, maxPx, style) { hyphenateKey(key, style, maxPx, measurer) }
    T(text, style, Sys.secondaryLabel, Modifier.width(96.dp).padding(top = 3.dp))
}

private val keyPieceRe = Regex("[^_]+_*|_+")

private fun hyphenateKey(key: String, style: androidx.compose.ui.text.TextStyle, maxPx: Int, m: androidx.compose.ui.text.TextMeasurer): String {
    fun w(s: String) = if (s.isEmpty()) 0 else m.measure(s, style, maxLines = 1, softWrap = false).size.width
    if (w(key) <= maxPx) return key
    val hyphenated = style.copy(hyphens = androidx.compose.ui.text.style.Hyphens.Auto)
    val plain = style.copy(hyphens = androidx.compose.ui.text.style.Hyphens.None)
    val lines = mutableListOf<String>()
    var cur = ""
    var pieces = keyPieceRe.findAll(key).map { it.value }.toMutableList()
    while (pieces.isNotEmpty()) {
        val p = pieces.removeAt(0)
        if (w(cur + p) <= maxPx) { cur += p; continue }
        val word = p.trimEnd('_')
        val room = maxPx - w(cur)
        if (word.length >= 5 && room > 0) {
            val c = androidx.compose.ui.unit.Constraints(maxWidth = room)
            val h = m.measure(word, hyphenated, constraints = c)
            val split = h.getLineEnd(0)
            // A real hyphenation point, not the character break a too-narrow
            // line falls back to, and at least two letters on each side.
            if (h.lineCount > 1 && split in 2..word.length - 2 && split != m.measure(word, plain, constraints = c).getLineEnd(0)) {
                lines += cur + word.substring(0, split) + "-"
                cur = ""
                pieces.add(0, p.substring(split))
                continue
            }
        }
        if (cur.isNotEmpty()) { lines += cur; cur = ""; pieces.add(0, p) } else { lines += p }
    }
    if (cur.isNotEmpty()) lines += cur
    return lines.joinToString("\n")
}

/**
 * A part that appears while the reply streams fades in and settles a few
 * points up, instead of landing at once; one already there when the row is
 * built stays put. Read in the draw phase only.
 */
@Composable
private fun Modifier.arrivesLive(live: Boolean): Modifier {
    val reduce = me.yetone.alma.design.LocalReduceMotion.current
    val arrives = remember { live }
    val a = remember { androidx.compose.animation.core.Animatable(if (arrives) 0f else 1f) }
    LaunchedEffect(Unit) { if (arrives) a.animateTo(1f, tween(240, easing = me.yetone.alma.design.Motion.enter)) }
    if (!arrives) return this
    return this.graphicsLayer {
        alpha = a.value
        if (!reduce) translationY = (1f - a.value) * 6.dp.toPx()
    }
}

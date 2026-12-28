// The personal conversation reads like a messenger, not a work log:
// Alma's words sit in left bubbles and the reader's in right ones,
// and a centered time marks where the day picks up again. Like a person
// texting, she shows no work and no half-written words: a murmur by her
// badge while she's at it, then each message whole.
// Port of Personal/PersonalChatStyle.swift.

package me.yetone.alma.personal

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.SizeTransform
import androidx.compose.animation.core.tween
import androidx.compose.animation.scaleIn
import androidx.compose.animation.togetherWith
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.layout.layout
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.Constraints
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.LocalReduceMotion
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.semantics.contentDescription
import kotlin.math.floor
import kotlin.math.sin
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.LocalContentColor
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import me.yetone.alma.chat.ChatMessage
import me.yetone.alma.chat.MessageRole
import me.yetone.alma.chat.Part
import me.yetone.alma.chat.PartKind
import me.yetone.alma.chat.ToolRowLabel
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Spinner
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.ambientFrames
import me.yetone.alma.design.pressable
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.time.format.TextStyle
import java.time.temporal.ChronoUnit
import java.util.Locale

/** Set by the personal home: the conversation draws in the messenger look. */
val LocalPersonalChat = staticCompositionLocalOf { false }

/** "Today 07:30" between turns that are far apart. */
object PersonalStamp {
    /** A stamp opens the conversation and any message after a quiet half
     *  hour; the messages in between share it. Only messages that draw
     *  something count: a stamp over an empty row reads as a stray time. */
    fun stamped(messages: List<ChatMessage>): Set<String> {
        val out = HashSet<String>()
        var last: Instant? = null
        for (m in messages) {
            if (m.metadata.isCompactionSummary || m.isSilentReply || m.isHiddenRepeat || m.isBlankInPersonalChat) continue
            val prev = last
            if (prev == null || m.createdAt.epochSecond - prev.epochSecond > 30 * 60) out.add(m.id)
            last = m.createdAt
        }
        return out
    }

    fun label(date: Instant, now: Instant = Instant.now()): String {
        val zone = ZoneId.systemDefault()
        val at = date.atZone(zone)
        val day = at.toLocalDate()
        val today = LocalDate.now(zone)
        val time = at.format(DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT))
        if (day == today) return "Today $time"
        if (day == today.minusDays(1)) return "Yesterday $time"
        if (ChronoUnit.DAYS.between(date, now) < 7) {
            return at.dayOfWeek.getDisplayName(TextStyle.FULL, Locale.getDefault()) + " " + time
        }
        return at.format(DateTimeFormatter.ofPattern("MMM d", Locale.getDefault())) + " " + time
    }
}

@Composable
fun PersonalStampView(date: Instant) {
    T(
        PersonalStamp.label(date),
        IosFont.caption.copy(fontWeight = FontWeight.Medium),
        Theme.Personal.mutedOnPage,
        Modifier.fillMaxWidth().padding(top = 4.dp).semantics { heading() },
        align = TextAlign.Center,
    )
}

/**
 * Alma's bubble: the regular glass, flat on the page. `fill` stretches it
 * to the column, so a card under it (a routine she just made) lines up
 * with it edge to edge.
 */
@Composable
fun PersonalBubble(fill: Boolean = false, modifier: Modifier = Modifier, content: @Composable () -> Unit) {
    Box(Modifier.fillMaxWidth().padding(end = 40.dp), contentAlignment = Alignment.CenterStart) {
        Box(
            (if (fill) Modifier.fillMaxWidth() else Modifier.wrapContentWidth(Alignment.Start))
                .personalGlass(RoundedCornerShape(20.dp), GlassWeight.Regular, shadow = false, blur = false)
                .then(modifier)
                .padding(horizontal = 15.dp, vertical = 10.dp),
        ) {
            CompositionLocalProvider(LocalContentColor provides Theme.Personal.ink) { content() }
        }
    }
}

/**
 * What she mutters while a turn is under way, in a small glass bubble at
 * the top right of her badge, so the page has one Alma, not a second one
 * typing at the bottom. Quiet for the first moment, then a word or two
 * every few seconds, never the same one twice running. Reduced motion
 * keeps her quiet; her badge already says she's thinking.
 *
 * Takes no room of its own: its bottom left sits where [modifier] puts
 * its top left, so it floats out of the badge without moving her.
 */
@Composable
fun PersonalMurmurBubble(active: Boolean, modifier: Modifier = Modifier) {
    val reduceMotion = LocalReduceMotion.current
    var murmur by remember { mutableStateOf<String?>(null) }
    val on = active && !reduceMotion
    LaunchedEffect(on) {
        murmur = null
        if (!on) return@LaunchedEffect
        val start = System.nanoTime()
        fun elapsed() = (System.nanoTime() - start) / 1e9
        val bag = PersonalMurmurs.Bag(PersonalMurmurs.language())
        var next = PersonalMurmurs.FIRST_DELAY
        while (true) {
            val wait = next - elapsed()
            if (wait > 0) delay((wait * 1000).toLong())
            val e = elapsed()
            murmur = bag.next(late = e > PersonalMurmurs.LATE_AFTER)
            next = e + PersonalMurmurs.interval(e, bag.drawn)
        }
    }
    Box(
        modifier
            .layout { m, _ ->
                val p = m.measure(Constraints())
                layout(0, 0) { p.place(0, -p.height) }
            }
            .clearAndSetSemantics { },
    ) {
        AnimatedContent(
            murmur,
            transitionSpec = {
                (fadeIn(tween(240, easing = me.yetone.alma.design.Motion.enter)) + scaleIn(tween(240, easing = me.yetone.alma.design.Motion.enter), initialScale = 0.92f, transformOrigin = TransformOrigin(0f, 1f)))
                    .togetherWith(fadeOut(tween(160, easing = me.yetone.alma.design.Motion.enter)))
                    .using(SizeTransform(clip = false))
            },
            contentAlignment = Alignment.BottomStart,
            label = "murmur",
        ) { line ->
            if (line != null) {
                T(
                    line,
                    IosFont.footnote,
                    Theme.Personal.ink,
                    Modifier
                        .personalGlass(CircleShape, GlassWeight.Regular, shadow = false)
                        .padding(horizontal = 11.dp, vertical = 6.dp),
                    maxLines = 1,
                )
            }
        }
    }
}

/** What she says to herself while she works. Short, plain, no pep talk. */
object PersonalMurmurs {
    enum class Language { En, Zh, ZhHant, Ja, Ko }

    const val FIRST_DELAY = 2.5
    /** After this she's clearly on something longer; the lines change. */
    const val LATE_AFTER = 15.0

    fun language(preferred: List<String> = preferredLanguages()): Language {
        val first = preferred.firstOrNull() ?: "en"
        if (me.yetone.alma.support.L10n.isTraditional(java.util.Locale.forLanguageTag(first.replace('_', '-')))) return Language.ZhHant
        if (first.startsWith("zh")) return Language.Zh
        if (first.startsWith("ja")) return Language.Ja
        if (first.startsWith("ko")) return Language.Ko
        return Language.En
    }

    private fun preferredLanguages(): List<String> {
        val list = androidx.core.os.LocaleListCompat.getAdjustedDefault()
        return (0 until list.size()).mapNotNull { list[it]?.toLanguageTag() }
    }

    fun lines(lang: Language, late: Boolean): List<String> = when (lang) {
        Language.Zh -> if (!late) listOf("嗯…", "我看一下", "稍等", "想想…", "让我理一理") else listOf("还在看", "有点绕", "再确认一下", "别急，在弄", "嗯…快了")
        Language.ZhHant -> if (!late) listOf("嗯…", "我看一下", "稍等", "想想…", "讓我整理一下") else listOf("還在看", "有點複雜", "再確認一下", "別急，在處理了", "嗯…快了")
        Language.Ja -> if (!late) listOf("うーん…", "ちょっと見てみる", "少し待って", "考え中…", "整理してる") else listOf("まだ見てる", "ちょっとややこしい", "もう一回確認", "もう少し", "うん…")
        Language.Ko -> if (!late) listOf("음…", "한번 볼게", "잠깐만", "생각 중…", "정리하는 중") else listOf("아직 보는 중", "좀 까다롭네", "다시 확인하는 중", "조금만 더", "음… 거의 다 됐어")
        Language.En -> if (!late) listOf("Hmm…", "Let me look", "One sec", "Thinking…", "Sorting it out") else listOf("Still on it", "Bit tricky", "Double-checking", "Hang on", "Hmm, nearly")
    }

    /**
     * Seconds until the next line: a little quicker at first, slower once
     * the wait is long, jittered so it never ticks like a clock.
     */
    fun interval(elapsed: Double, seed: Int): Double {
        val base = if (elapsed > LATE_AFTER) 5.5 else 3.8
        val s = sin(seed * 12.9898) * 43758.5453
        return base + 1.6 * (s - floor(s))
    }

    /**
     * Draws every line of a set in shuffled order before any comes back,
     * and never repeats the line just shown — not even across a reshuffle
     * or the switch to the later lines.
     */
    class Bag(val language: Language) {
        private var pending = ArrayList<String>()
        private var pendingLate = false
        var last: String? = null; private set
        var drawn = 0; private set

        fun next(late: Boolean): String {
            if (pending.isEmpty() || pendingLate != late) {
                pending = ArrayList(lines(language, late).shuffled())
                pendingLate = late
                if (pending.size > 1 && pending.last() == last) java.util.Collections.swap(pending, 0, pending.size - 1)
            }
            val line = pending.removeAt(pending.size - 1)
            last = line
            drawn += 1
            return line
        }
    }
}

/** The small time under a reply: the clock alone today, the day too before
 *  that (the desktop shows the clock beside the message's actions, under
 *  its day divider). */
object ReplyTime {
    fun label(date: Instant, now: Instant = Instant.now()): String {
        val zone = ZoneId.systemDefault()
        val at = date.atZone(zone)
        if (at.toLocalDate() == LocalDate.now(zone)) return at.format(DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT))
        return PersonalStamp.label(date, now)
    }
}

@Composable
fun ReplyTimeLabel(date: Instant, modifier: Modifier = Modifier) {
    T(ReplyTime.label(date), IosFont.caption2.copy(fontFeatureSettings = "tnum"), Theme.Text.tertiary, maxLines = 1, modifier = modifier)
}

/**
 * Her bubble while she thinks: three dots in the same glass as her reply,
 * rising one after another, where that reply will land (Discord: fan,
 * after Muse). The step row it replaces was a still icon by a word, which
 * then vanished and left a gap before the bubble came. Reduced motion
 * keeps the dots still.
 */
@Composable
fun PersonalTypingBubble(modifier: Modifier = Modifier) {
    val reduceMotion = LocalReduceMotion.current
    var t by remember { mutableFloatStateOf(0f) }
    if (!reduceMotion) {
        val shown = me.yetone.alma.design.rememberOnScreen()
        LaunchedEffect(Unit) {
            // 60 fps is plenty for three dots; `t` is read only in the
            // draw, so a frame is a redraw, never a recomposition.
            // On one clock for all of them, so the bubble that takes over
            // goes on with the same wave ([typingDotsLeave]).
            ambientFrames(shown, Ambient.Move) { n -> t = TypingDots.beat(n) }
        }
    }
    val ink = Theme.Personal.ink
    Box(modifier.fillMaxWidth().padding(end = 40.dp), contentAlignment = Alignment.CenterStart) {
        Box(
            Modifier
                .personalGlass(RoundedCornerShape(20.dp), GlassWeight.Regular, shadow = false, blur = false)
                .padding(horizontal = 16.dp, vertical = 14.dp)
                .clearAndSetSemantics { contentDescription = "Thinking" },
        ) {
            Canvas(Modifier.size(width = TypingDots.WIDTH.dp, height = TypingDots.HEIGHT.dp)) {
                TypingDots.drawnAt = System.nanoTime()
                typingDots(ink, t, 1f)
            }
        }
    }
}

private fun DrawScope.typingDots(ink: Color, t: Float, alpha: Float) {
    val px = density
    for (i in 0 until 3) {
        val lift = TypingDots.lift(t, i)
        val r = TypingDots.DOT / 2 * px
        drawCircle(
            ink.copy(alpha = (0.35f + 0.45f * lift) * alpha),
            r,
            Offset((TypingDots.DOT / 2 + i * (TypingDots.DOT + TypingDots.GAP)) * px, TypingDots.HEIGHT * px - r - lift * TypingDots.RISE * px),
        )
    }
}

/**
 * On her bubble as it takes over from the dots: they go on in it where they
 * stood and fade as [arrived] goes from 0 to 1 and the first letters come
 * up. Cut in one frame, with the bubble coming up from nothing after them,
 * her reply began with a blink (Discord: fan). Nothing when no dots were
 * on screen just before.
 */
@Composable
fun Modifier.typingDotsLeave(arrived: () -> Float): Modifier {
    val had = remember { arrived() < 1f && System.nanoTime() - TypingDots.drawnAt < TypingDots.JUST_NOW_NS }
    if (!had) return this
    val ink = Theme.Personal.ink
    return drawWithContent {
        drawContent()
        val left = 1f - 2f * arrived()
        // Counted from the bottom, which is what the two bubbles share.
        if (left > 0f) translate(16.dp.toPx(), size.height - (14 + TypingDots.HEIGHT).dp.toPx()) { typingDots(ink, TypingDots.beat(System.nanoTime()), left) }
    }
}

/** The typing dots' shape and beat. */
object TypingDots {
    const val DOT = 6.5f
    const val GAP = 4.5f
    const val RISE = 3.5f
    const val WIDTH = DOT * 3 + GAP * 2
    const val HEIGHT = DOT + RISE
    /** One wave across the three dots, then a rest. */
    const val PERIOD = 1.3f
    /** Each dot starts this much of a period after the one before. */
    const val STAGGER = 0.14f
    /** The part of a period a dot spends up. */
    const val UP = 0.42f

    /** When they were last on screen; a slow phone builds the bubble for a while after. */
    @Volatile var drawnAt = 0L
    const val JUST_NOW_NS = 600_000_000L

    /** The seconds into the wave at a frame's time. */
    fun beat(nanos: Long): Float = (nanos / 1_000_000 % (PERIOD * 1_000).toLong()) / 1_000f

    /** 0 at rest, 1 at the top of its hop, for dot `i` at `t` seconds. */
    fun lift(t: Float, i: Int): Float {
        val local = ((t / PERIOD - i * STAGGER) % 1f + 1f) % 1f
        if (local >= UP) return 0f
        return sin(Math.PI * local / UP).toFloat()
    }
}

package me.yetone.alma.chat

import androidx.compose.foundation.Canvas
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.requiredSize
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.widthIn
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.unit.toSize
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.Sym
import me.yetone.alma.design.medium
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import me.yetone.alma.artifacts.Dictation
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.monospaced
import me.yetone.alma.design.semibold
import me.yetone.alma.personal.personalGlass

/**
 * Hold to talk in Alma's conversation (iOS: HoldToTalk.swift). The resting
 * field is the button, as in WeChat: a press held [HOLD_AFTER_MS] starts
 * listening and recording; sliding up [CANCEL_DISTANCE_DP] or onto the
 * card's Cancel and letting go drops it, onto Edit puts the words in the
 * field, anywhere else sends them as a voice message. A hold shorter than
 * [MINIMUM_HOLD_MS] was a slip and says nothing; with text on the
 * clipboard it, or a hold under [PASTE_HOLD_MS] that heard nothing, brings
 * up the field's Paste instead, the long press that was likely meant.
 */
object HoldToTalk {
    const val HOLD_AFTER_MS = 250L
    const val MINIMUM_HOLD_MS = 500L
    const val PASTE_HOLD_MS = 1_500L
    const val CANCEL_DISTANCE_DP = 60
    /** Coyote time for button aims on lift-off (120ms, matching iOS). */
    const val AIM_COYOTE_MS = 120L

    enum class Aim {
        /** Anywhere else: send. */
        None,
        /** Slid up past the cancel distance, not on a button: cancel. */
        SlideCancel,
        CancelButton,
        EditButton,
        PolishButton;

        val cancels: Boolean get() = this == SlideCancel || this == CancelButton
        val onButton: Boolean get() = this == CancelButton || this == EditButton || this == PolishButton
    }

    /** Preserves intentional Cancel/Edit/Polish aim across brief lift-off thumb drift. */
    class AimCoyote {
        var latched: Aim = Aim.None; private set
        var latchedAtMs: Long? = null; private set

        fun record(aim: Aim, nowMs: Long = System.currentTimeMillis()) {
            when {
                aim.onButton -> {
                    latched = aim
                    latchedAtMs = nowMs
                }
                aim == Aim.SlideCancel -> {
                    latched = Aim.None
                    latchedAtMs = null
                }
            }
        }

        fun resolve(current: Aim, nowMs: Long = System.currentTimeMillis()): Aim {
            if (current != Aim.None) return current
            val at = latchedAtMs ?: return Aim.None
            return if (latched.onButton && nowMs - at <= AIM_COYOTE_MS) latched else Aim.None
        }

        fun reset() {
            latched = Aim.None
            latchedAtMs = null
        }
    }

    enum class Outcome { Tap, TooShort, Cancel, Edit, Polish, Send }

    /** What letting go at [aim] after [heldMs] does. */
    fun outcome(aim: Aim, heldMs: Long): Outcome = when {
        aim.cancels -> Outcome.Cancel
        aim == Aim.EditButton -> Outcome.Edit
        aim == Aim.PolishButton -> Outcome.Polish
        heldMs < MINIMUM_HOLD_MS -> Outcome.TooShort
        else -> Outcome.Send
    }

    /**
     * Where the finger is: on one of the panel's buttons (with a little
     * slop; the nearest when two reach), past the cancel line and out of
     * the semicircle, or neither. Inside the semicircle letting go sends,
     * however far the finger rose to get there.
     */
    fun aim(
        finger: Offset, dy: Float, cancelDistancePx: Float,
        cancelButton: Rect?, editButton: Rect?, slopPx: Float,
        polishButton: Rect? = null, arc: Rect? = null,
    ): Aim {
        val hit = listOf(Aim.CancelButton to cancelButton, Aim.EditButton to editButton, Aim.PolishButton to polishButton)
            .mapNotNull { (a, r) -> if (r != null && r.inflate(slopPx).contains(finger)) a to (r.center - finger).getDistance() else null }
            .minByOrNull { it.second }
        if (hit != null) return hit.first
        if (dy <= -cancelDistancePx && !(arc != null && inEllipse(arc, finger))) return Aim.SlideCancel
        return Aim.None
    }

    /** Whether [p] is inside the ellipse [frame] is drawn as. */
    fun inEllipse(frame: Rect, p: Offset): Boolean {
        val rx = frame.width / 2
        val ry = frame.height / 2
        if (rx <= 0f || ry <= 0f) return false
        val x = (p.x - frame.center.x) / rx
        val y = (p.y - frame.center.y) / ry
        return x * x + y * y <= 1f
    }

    object Words {
        private fun p(en: String, zh: String, ko: String) = when (me.yetone.alma.support.L10n.lang) { "zh" -> me.yetone.alma.support.L10n.zh(zh); "ko" -> ko; else -> en }
        val placeholder: String get() = p("Hold to talk", "按住 说话", "길게 눌러 말하기")
        val release: String get() = p("Release to send", "松开 发送", "손을 떼면 보내기")
        val releaseToCancel: String get() = p("Release to cancel", "松开 取消", "손을 떼면 취소")
        val releaseToEdit: String get() = p("Release to edit", "松开 编辑", "손을 떼면 편집")
        val releaseToPolish: String get() = p("Release to polish", "松开 润色", "손을 떼면 다듬기")
        val polish: String get() = p("Polish", "润色", "다듬기")
        val polishing: String get() = p("Polishing…", "正在润色…", "다듬는 중…")
        val polishFailed: String get() = p("Couldn't polish; these are your own words", "没能润色，放入的是原话", "다듬지 못해 원래 말을 그대로 넣었어요")
        val cancel: String get() = p("Cancel", "取消", "취소")
        val edit: String get() = p("Edit", "编辑", "편집")
        val starting: String get() = p("Starting…", "正在准备…", "시작하는 중…")
        val listening: String get() = p("Listening…", "正在听…", "듣는 중…")
        val sending: String get() = p("Finishing…", "正在识别…", "마무리하는 중…")
    }
}

/**
 * The press that owns a hold: a tap (let go before [HoldToTalk.HOLD_AFTER_MS])
 * is [onTap]; a press that moves first is left to the list's scroll. Past
 * the delay [onBegin] starts the hold (false: it couldn't, e.g. no
 * microphone permission yet), then every move reports the finger in screen
 * coordinates and how far it rose; letting go is [onRelease], and a
 * gesture taken away (the system's back swipe, the view leaving) is
 * [onInterrupted].
 */
fun Modifier.holdToTalkZone(
    onTap: () -> Unit,
    onBegin: () -> Boolean,
    onMove: (finger: Offset, dy: Float) -> Unit,
    onRelease: () -> Unit,
    onInterrupted: () -> Unit,
    /** The field's top on screen, in px: the panel's semicircle rises just past it. */
    onPlaced: (top: Float) -> Unit = {},
): Modifier = composed {
    val origin = remember { arrayOf(Offset.Zero) }
    val view = LocalView.current
    val screen = remember { IntArray(2) }
    val tap by rememberUpdatedState(onTap)
    val begin by rememberUpdatedState(onBegin)
    val move by rememberUpdatedState(onMove)
    val release by rememberUpdatedState(onRelease)
    val interrupted by rememberUpdatedState(onInterrupted)
    val placed by rememberUpdatedState(onPlaced)
    Modifier
        .onGloballyPositioned {
            // On screen, as the panel (a window of its own) places its buttons.
            view.getLocationOnScreen(screen)
            origin[0] = it.positionInRoot() + Offset(screen[0].toFloat(), screen[1].toFloat())
            placed(origin[0].y)
        }
        .pointerInput(Unit) {
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false)
                // 1: let go (a tap); 2: moved or taken (a scroll); null: held.
                val early: Int? = withTimeoutOrNull(HoldToTalk.HOLD_AFTER_MS) {
                    var r = 0
                    while (r == 0) {
                        val c = awaitPointerEvent().changes.firstOrNull { it.id == down.id }
                        r = when {
                            c == null -> 2
                            !c.pressed -> 1
                            (c.position - down.position).getDistance() > viewConfiguration.touchSlop -> 2
                            else -> 0
                        }
                    }
                    r
                }
                when (early) {
                    1 -> { tap(); return@awaitEachGesture }
                    2 -> return@awaitEachGesture
                }
                if (!begin()) {
                    // Swallow the rest of this press.
                    while (awaitPointerEvent().changes.any { it.pressed }) {}
                    return@awaitEachGesture
                }
                down.consume()
                var ended = false
                try {
                    while (true) {
                        val e = awaitPointerEvent()
                        val c = e.changes.firstOrNull { it.id == down.id }
                        if (c == null || !c.pressed) {
                            c?.consume()
                            ended = true
                            release()
                            break
                        }
                        c.consume()
                        move(origin[0] + c.position, c.position.y - down.position.y)
                    }
                } finally {
                    if (!ended) interrupted()
                }
            }
        }
}

/** Stands in the field while held: the voice's level as it comes, and the time. */
@Composable
fun HoldToTalkStrip(dictation: Dictation, startedAt: Long, cancelArmed: Boolean, modifier: Modifier = Modifier) {
    val levels = remember { mutableStateListOf<Float>() }
    var elapsed by remember { mutableLongStateOf(0L) }
    val level by rememberUpdatedState(dictation.level)
    LaunchedEffect(startedAt) {
        levels.clear()
        while (isActive) {
            elapsed = android.os.SystemClock.uptimeMillis() - startedAt
            levels.add(level.toFloat())
            if (levels.size > 64) levels.removeAt(0)
            delay(60)
        }
    }
    val tint = if (cancelArmed) Sys.red else Theme.Personal.ink
    Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Box(Modifier.padding(start = 6.dp).size(8.dp).background(tint, CircleShape))
        T(VoiceNote.clock(elapsed), IosFont.subheadline.monospaced, tint)
        Canvas(Modifier.weight(1f).height(22.dp)) {
            val w = 2.5.dp.toPx()
            val gap = 2.dp.toPx()
            val minH = 3.dp.toPx()
            val count = ((size.width + gap) / (w + gap)).toInt().coerceAtLeast(1)
            // Newest at the right edge, older ones scrolling left.
            val shown = levels.takeLast(count)
            val start = size.width - shown.size * (w + gap) + gap
            for ((i, l) in shown.withIndex()) {
                val h = minH + (size.height - minH) * l.coerceIn(0f, 1f)
                drawRoundRect(
                    tint.copy(alpha = 0.85f),
                    topLeft = Offset(start + i * (w + gap), (size.height - h) / 2),
                    size = Size(w, h),
                    cornerRadius = CornerRadius(w / 2, w / 2),
                )
            }
        }
    }
}

/** Where the panel's Cancel, Edit, Polish and semicircle are, on screen. */
class HoldToTalkTargets {
    var cancel by mutableStateOf<Rect?>(null)
    var edit by mutableStateOf<Rect?>(null)
    var polish by mutableStateOf<Rect?>(null)
    var arc by mutableStateOf<Rect?>(null)
    /** The field's top on screen, px; 0: not measured. Kept across holds. */
    var fieldTop by mutableStateOf(0f)

    fun clear() { cancel = null; edit = null; polish = null; arc = null }
}

private val PanelOut = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)
private const val PANEL_ENTER_MS = 280
private const val PANEL_EXIT_MS = 180
/** How far the semicircle's top stands over the field's. */
private val DOME_OVER = 18.dp
/** The buttons and the words come up this long after the semicircle starts. */
private val RISE_DELAYS_MS = intArrayOf(40, 70, 100)
private const val WORDS_DELAY_MS = 70

/**
 * The hold-to-talk panel, as Alex asked (Discord), as on iOS: the whole
 * screen dims (no blur: the chat stays readable behind it, to look back
 * at while finding the words, Discord: ivan_lu); a semicircle rises from
 * the bottom under the finger (let go in it: send what was heard); above it Cancel, Edit and
 * Polish, left to right (slide onto one and let go there); above them, in
 * the middle of the screen, the words as they stream in. The semicircle is
 * low, its top just over the field's (Discord: Alex: the first one rose
 * too high), and the panel comes up in steps: the semicircle, then the
 * buttons one after another, rising into place, and the words. A window of its own over everything, which
 * takes no focus: the holding finger stays with the composer's window.
 * Kept up a moment after [active] ends, to fade out.
 */
@Composable
fun HoldToTalkPanel(
    active: Boolean,
    dictation: Dictation,
    aim: HoldToTalk.Aim,
    sending: Boolean,
    polishing: Boolean,
    settledWords: String?,
    targets: HoldToTalkTargets,
    onSkipPolish: () -> Unit,
    onStopWaiting: () -> Unit,
) {
    var mounted by remember { mutableStateOf(false) }
    // Up in the frame the hold is recognised, not one an effect asks for.
    if (active && !mounted) mounted = true
    LaunchedEffect(active) {
        if (!active && mounted) {
            targets.clear()
            delay(PANEL_EXIT_MS.toLong())
            mounted = false
        }
    }
    if (!mounted) return
    androidx.compose.ui.window.Dialog(
        onDismissRequest = { if (polishing) onSkipPolish() },
        properties = androidx.compose.ui.window.DialogProperties(
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false,
            dismissOnClickOutside = false,
        ),
    ) {
        val view = LocalView.current
        val window = (view.parent as? androidx.compose.ui.window.DialogWindowProvider)?.window
        val density = LocalDensity.current
        val arriving = me.yetone.alma.design.rememberArriving()
        arriving.targetState = active
        val up = androidx.compose.animation.core.rememberTransition(arriving, label = "hold")
        val reduce = LocalReduceMotion.current
        val progress by panelRise(up, 0, "hold-panel")
        // Each button and the words a little after the semicircle; all go at once.
        val buttonRise = RISE_DELAYS_MS.mapIndexed { i, d -> panelRise(up, d, "hold-button-$i") }
        val wordsRise by panelRise(up, WORDS_DELAY_MS, "hold-words")
        var panelBottom by remember { mutableStateOf(0f) }
        SideEffect {
            val w = window ?: return@SideEffect
            w.setDimAmount(0f)
            w.clearFlags(android.view.WindowManager.LayoutParams.FLAG_DIM_BEHIND)
            w.addFlags(android.view.WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE)
            w.setBackgroundDrawable(android.graphics.drawable.ColorDrawable(android.graphics.Color.TRANSPARENT))
        }
        me.yetone.alma.design.DialogBarGlyphs(darkTop = true)
        val screen = remember { IntArray(2) }
        fun place(c: androidx.compose.ui.layout.LayoutCoordinates): Rect {
            view.getLocationOnScreen(screen)
            return Rect(c.positionInRoot() + Offset(screen[0].toFloat(), screen[1].toFloat()), c.size.toSize())
        }
        val busy = sending || polishing
        // The computer is still working the words out, which can take a
        // while: Cancel stays, to stop waiting for them.
        val stoppable = sending && !polishing && dictation.wordsAfter
        // Letting go here sends.
        val lit = aim == HoldToTalk.Aim.None && !busy
        val failed = dictation.state as? Dictation.State.Failed
        val words = settledWords ?: dictation.transcript
        val status = when {
            polishing -> HoldToTalk.Words.polishing
            sending -> HoldToTalk.Words.sending
            aim.cancels -> HoldToTalk.Words.releaseToCancel
            aim == HoldToTalk.Aim.EditButton -> HoldToTalk.Words.releaseToEdit
            aim == HoldToTalk.Aim.PolishButton -> HoldToTalk.Words.releaseToPolish
            dictation.state == Dictation.State.Starting -> HoldToTalk.Words.starting
            else -> HoldToTalk.Words.release
        }
        val aimEase = tween<Color>(PANEL_EXIT_MS, easing = PanelOut)
        val look = HoldLook.of(me.yetone.alma.design.LocalDark.current)
        val domeFill by animateColorAsState(if (lit) look.dome else look.domeOff, aimEase, label = "dome")
        val domeInk by animateColorAsState(if (lit) look.domeInk else Color.White.copy(alpha = 0.85f), aimEase, label = "dome-ink")
        val bubbleFill by animateColorAsState(look.bubble.copy(alpha = look.bubble.alpha * if (aim.cancels) 0.58f else 1f), aimEase, label = "bubble")
        val buttonsAlpha by animateFloatAsState(if (busy) 0f else 1f, tween(150, easing = PanelOut), label = "hold-buttons")
        val cancelAlpha by animateFloatAsState(if (busy && !stoppable) 0f else 1f, tween(150, easing = PanelOut), label = "hold-cancel")
        val bottomInset = with(density) { WindowInsets.navigationBars.getBottom(this).toDp() }
        val topInset = with(density) { WindowInsets.statusBars.getTop(this).toDp() }

        me.yetone.alma.design.AtTextSize { BoxWithConstraints(
            Modifier.fillMaxSize().semantics { testTagsAsResourceId = true }.testTag("holdToTalkPanel")
                .onGloballyPositioned { panelBottom = place(it).bottom },
            contentAlignment = Alignment.BottomCenter,
        ) {
            val w = maxWidth
            // Just over the field; never lower than its words need, never
            // taller than the first one was.
            val cap = minOf(w * 0.42f, 176.dp) + bottomInset
            val fieldRise = with(density) { (panelBottom - targets.fieldTop).toDp() }
            val dome = if (targets.fieldTop > 0f && panelBottom > 0f && fieldRise > 0.dp) {
                minOf(maxOf(fieldRise + DOME_OVER, bottomInset + 84.dp), cap)
            } else cap
            // The dim; a tap on it while Polish works takes the words as said.
            Box(
                Modifier.fillMaxSize()
                    .graphicsLayer { alpha = progress }
                    .background(Color.Black.copy(alpha = 0.5f))
                    .then(
                        if (polishing) Modifier.pointerInput(Unit) { detectTapGestures { onSkipPolish() } }
                        else Modifier
                    ),
            )
            Column(
                Modifier.fillMaxSize().padding(top = topInset + 24.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.Bottom,
            ) {
                // The words, in the middle of what is left above the buttons.
                Spacer(Modifier.weight(1f))
                Box(
                    Modifier.padding(horizontal = 24.dp)
                        .graphicsLayer {
                            alpha = wordsRise
                            val k = if (reduce) 1f else 0.94f + 0.06f * wordsRise
                            scaleX = k; scaleY = k
                            translationY = if (reduce) 0f else (1f - wordsRise) * 10.dp.toPx()
                        }
                        .widthIn(min = 120.dp)
                        .background(bubbleFill, RoundedCornerShape(22.dp))
                        .padding(horizontal = 18.dp, vertical = 14.dp),
                ) {
                    when {
                        failed != null -> T(failed.message, IosFont.message, Sys.red, maxLines = 9)
                        words.isEmpty() -> T(
                            // An engine that gives its words only at the end is
                            // still at work after letting go.
                            when {
                                dictation.state == Dictation.State.Starting -> HoldToTalk.Words.starting
                                sending -> HoldToTalk.Words.sending
                                else -> HoldToTalk.Words.listening
                            },
                            IosFont.message, look.ink.copy(alpha = 0.45f),
                        )
                        // The newest words stay in sight: a long run shows its end.
                        else -> T(
                            if (words.length > 600) "…" + words.takeLast(600) else words,
                            IosFont.message, look.ink.copy(alpha = if (aim.cancels) 0.4f else 0.88f),
                            Modifier.testTag("holdToTalkWords"), maxLines = 9, overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                Spacer(Modifier.weight(1f).heightIn(min = 24.dp))
                // Cancel, Edit, Polish: one after another, rising into place.
                fun Modifier.rising(i: Int) = graphicsLayer {
                    val p = buttonRise[i].value
                    alpha = p
                    val k = if (reduce) 1f else 0.9f + 0.1f * p
                    scaleX = k; scaleY = k
                    transformOrigin = androidx.compose.ui.graphics.TransformOrigin(0.5f, 1f)
                    translationY = if (reduce) 0f else (1f - p) * 22.dp.toPx()
                }
                Row(
                    Modifier.fillMaxWidth()
                        .padding(bottom = 18.dp)
                        .padding(horizontal = maxOf(12.dp, w * 0.06f)),
                    verticalAlignment = Alignment.Top,
                ) {
                    PanelButton(
                        HoldToTalk.Words.cancel, "xmark", aim == HoldToTalk.Aim.CancelButton, "holdToTalkCancel",
                        Modifier.weight(1f).rising(0).graphicsLayer { alpha = cancelAlpha }
                            .then(if (stoppable) Modifier.pointerInput(Unit) { detectTapGestures { onStopWaiting() } } else Modifier),
                    ) { targets.cancel = place(it) }
                    PanelButton(HoldToTalk.Words.edit, "character.cursor.ibeam", aim == HoldToTalk.Aim.EditButton, "holdToTalkEdit", Modifier.weight(1f).rising(1).graphicsLayer { alpha = buttonsAlpha }) { targets.edit = place(it) }
                    PanelButton(HoldToTalk.Words.polish, "wand.and.rays", aim == HoldToTalk.Aim.PolishButton, "holdToTalkPolish", Modifier.weight(1f).rising(2).graphicsLayer { alpha = buttonsAlpha }) { targets.polish = place(it) }
                }
                // The semicircle: the top half of an ellipse wider than the screen.
                Box(
                    Modifier.fillMaxWidth().height(dome).clipToBounds()
                        .graphicsLayer {
                            alpha = progress
                            translationY = if (reduce) 0f else (1f - progress) * dome.toPx()
                        },
                    contentAlignment = Alignment.TopCenter,
                ) {
                    Canvas(
                        Modifier.requiredSize(w * 1.3f, dome * 2)
                            .onGloballyPositioned { targets.arc = place(it) },
                    ) { drawOval(domeFill) }
                    Column(
                        Modifier.padding(top = maxOf(20.dp, (dome - bottomInset) * 0.24f)),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        T(status, IosFont.footnote.medium, domeInk)
                        me.yetone.alma.artifacts.LevelMeter(
                            dictation.level,
                            active = dictation.state == Dictation.State.Listening && !busy && !aim.cancels,
                            tint = domeInk,
                            modifier = Modifier.height(24.dp).graphicsLayer { scaleX = 1.3f; scaleY = 1.3f },
                        )
                    }
                }
            }
        } }
    }
}

/**
 * The panel's light parts, the semicircle and the words' bubble: white in a
 * light theme; a raised grey with light words in a dark one, where a white
 * slab glared out of the dark app (Discord: tangcuyu). Same as iOS.
 */
internal data class HoldLook(val dome: Color, val domeOff: Color, val domeInk: Color, val bubble: Color, val ink: Color) {
    companion object {
        private val light = HoldLook(
            dome = Color.White.copy(alpha = 0.94f), domeOff = Color.White.copy(alpha = 0.14f), domeInk = Color.Black.copy(alpha = 0.72f),
            bubble = Color.White.copy(alpha = 0.94f), ink = Color.Black,
        )
        private val dark = HoldLook(
            dome = Color(0xFF48484A), domeOff = Color.White.copy(alpha = 0.08f), domeInk = Color.White.copy(alpha = 0.92f),
            bubble = Color(0xFF3A3A3C), ink = Color.White,
        )
        fun of(dark: Boolean) = if (dark) this.dark else light
    }
}

/** 0 to 1 as the panel comes up, [delayMs] after the semicircle starts; back at once as it goes. */
@Composable
private fun panelRise(up: androidx.compose.animation.core.Transition<Boolean>, delayMs: Int, label: String) = up.animateFloat(
    { if (targetState) tween(PANEL_ENTER_MS, delayMillis = delayMs, easing = PanelOut) else tween(PANEL_EXIT_MS, easing = PanelOut) },
    label = label,
) { if (it) 1f else 0f }

/** Cancel, Edit or Polish: a round button with its name under it, lit
 *  (white, a size up) while the holding finger is on it. */
@Composable
private fun PanelButton(
    title: String, symbol: String, armed: Boolean, tag: String, modifier: Modifier,
    onPlaced: (androidx.compose.ui.layout.LayoutCoordinates) -> Unit,
) {
    val ease = tween<Color>(PANEL_EXIT_MS, easing = PanelOut)
    val fill by animateColorAsState(if (armed) Color.White else Color.White.copy(alpha = 0.14f), ease, label = "btn-fill")
    val ink by animateColorAsState(if (armed) Color.Black else Color.White, ease, label = "btn-ink")
    val scale by animateFloatAsState(if (armed) 1.12f else 1f, tween(PANEL_EXIT_MS, easing = PanelOut), label = "btn-scale")
    Column(modifier.testTag(tag), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Box(
            Modifier.size(64.dp)
                .onGloballyPositioned(onPlaced)
                .graphicsLayer { scaleX = scale; scaleY = scale }
                .background(fill, CircleShape),
            contentAlignment = Alignment.Center,
        ) { Sym(symbol, 21.dp, ink) }
        T(title, IosFont.caption.medium, Color.White.copy(alpha = if (armed) 1f else 0.72f))
    }
}

/** A word under the field after a hold that sent nothing (a failure). */
@Composable
fun HoldToTalkNote(text: String) {
    T(text, IosFont.footnote, Theme.Personal.muted, Modifier.fillMaxWidth().padding(horizontal = 24.dp), maxLines = 2)
}

/**
 * The field's text toolbar while a hold is on: [held] true, nothing shows
 * and what was showing goes away; otherwise it is the system's.
 */
class HoldAwareTextToolbar(
    private val system: androidx.compose.ui.platform.TextToolbar,
    private val held: () -> Boolean,
) : androidx.compose.ui.platform.TextToolbar {
    override val status get() = system.status

    override fun showMenu(
        rect: androidx.compose.ui.geometry.Rect,
        onCopyRequested: (() -> Unit)?,
        onPasteRequested: (() -> Unit)?,
        onCutRequested: (() -> Unit)?,
        onSelectAllRequested: (() -> Unit)?,
    ) {
        if (held()) { system.hide(); return }
        system.showMenu(rect, onCopyRequested, onPasteRequested, onCutRequested, onSelectAllRequested)
    }

    override fun showMenu(
        rect: androidx.compose.ui.geometry.Rect,
        onCopyRequested: (() -> Unit)?,
        onPasteRequested: (() -> Unit)?,
        onCutRequested: (() -> Unit)?,
        onSelectAllRequested: (() -> Unit)?,
        onAutofillRequested: (() -> Unit)?,
    ) {
        if (held()) { system.hide(); return }
        system.showMenu(rect, onCopyRequested, onPasteRequested, onCutRequested, onSelectAllRequested, onAutofillRequested)
    }

    override fun hide() = system.hide()
}

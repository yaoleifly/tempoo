// Motion nobody asked for: the marks that say something is at work (a
// spinner, a breathing dot, the shimmer over a running tool). They run for as
// long as the work does, so what they cost is what Alma costs while you wait.
//
// Left to themselves each redraws the window at the screen's rate, 120 times
// a second, or at its own lower rate but on frames of its own: eight agents
// at 25 a second, begun at different moments, still had the window drawn
// some hundred times a second. Here they share one beat, so however many are
// up, they are drawn on the same frames (postmortem 431).
//
// Once nobody has touched the phone for a while the beat halves: an agent
// works for minutes with the screen left on, and the marks were all that had
// the window drawn. The first touch brings it back (postmortem 748).

package me.yetone.alma.design

import android.view.View
import androidx.compose.animation.core.withInfiniteAnimationFrameNanos
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.LongState
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.State
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.MotionDurationScale
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import java.lang.ref.WeakReference
import kotlin.math.abs

/** How often a mark steps. [restMs]: how long its loop sleeps after a step,
 *  so the frames it skips don't wake the app; a little short of the next.
 *  [slowMs]: the same while the phone lies untouched and the beat is halved. */
enum class Ambient(internal val restMs: Long, internal val slowMs: Long) {
    /** 60 a second, for what moves: a spinner, a sweep (postmortem 371: at
     *  30 it steps beside text scrolling at 120). */
    Move(9, 25),

    /** 30 a second, for what only fades: a breath over a second or more
     *  changes by less than the eye can tell between two of these. */
    Fade(25, 58),
}

/** The beat every mark steps on. The main thread's only. */
internal class AmbientBeat {
    private var moveAt = 0L
    private var fadeAt = 0L
    private var awakeUntil = 0L
    private var slow = false

    /** Whether the phone is in use though nothing touched the window: asked
     *  once, as the beat would slow. */
    var inUse: () -> Boolean = { false }

    /** Full pace from [t] on for [nanos]. */
    fun wake(t: Long, nanos: Long) {
        awakeUntil = maxOf(awakeUntil, t + nanos)
        slow = false
    }

    /** Whether the beat is halved at [t]. */
    private fun slowAt(t: Long): Boolean {
        if (t < awakeUntil) return false
        if (!slow) {
            if (inUse()) wake(t, WORDS_NANOS) else slow = true
        }
        return slow
    }

    /** How long a mark's loop sleeps after its step. */
    fun restMs(step: Ambient): Long = if (slow) step.slowMs else step.restMs

    /** Whether a mark steps on the frame at [t] (nanos). Every mark asking on
     *  a frame gets the same answer, and a fade steps only where a move may.
     *  A clock that went back (another window's, a test's) starts anew. */
    fun take(step: Ambient, t: Long): Boolean = when (step) {
        Ambient.Move -> when {
            t == moveAt -> true
            t - moveAt in 0 until (if (slowAt(t)) FRAME_30_NANOS else Motion.FRAME_60_NANOS) -> false
            else -> { moveAt = t; true }
        }
        Ambient.Fade -> when {
            t == fadeAt -> true
            t - fadeAt in 0 until (if (slowAt(t)) FRAME_15_NANOS else FRAME_30_NANOS) -> false
            !take(Ambient.Move, t) -> false
            else -> { fadeAt = t; true }
        }
    }

    companion object {
        /** A little under 1/30 s, so the 4th of four 8.3 ms vsyncs passes. */
        private const val FRAME_30_NANOS = 31_000_000L

        /** And under 1/15 s, for the 8th. */
        private const val FRAME_15_NANOS = 64_000_000L

        /** How long after a touch the beat slows. */
        const val TOUCH_NANOS = 10_000_000_000L

        /** After a step of words being written out, or a title gliding by. */
        const val WORDS_NANOS = 1_000_000_000L
    }
}

private val beat = AmbientBeat()

/** The phone is in use: a touch, a key, the window coming to the front. Told
 *  before the touch is handled, so what it starts runs at full pace. */
fun ambientTouched() = beat.wake(System.nanoTime(), AmbientBeat.TOUCH_NANOS)

/** Typing goes to the keyboard's own window, never through ours: while it is
 *  up over [page]'s window the beat stays at full pace. */
fun ambientKeyboardOf(page: View) {
    val seen = WeakReference(page)
    beat.inUse = {
        seen.get()?.let(ViewCompat::getRootWindowInsets)?.isVisible(WindowInsetsCompat.Type.ime()) == true
    }
}

/** [onFrame] on the next frame marks of this [step] are drawn on. [steady]:
 *  for what glides across the screen, which the beat never slows under. */
suspend fun ambientFrame(step: Ambient, steady: Boolean = false, onFrame: (Long) -> Unit) {
    while (!withInfiniteAnimationFrameNanos { t ->
            if (steady) beat.wake(t, AmbientBeat.WORDS_NANOS)
            beat.take(step, t).also { if (it) onFrame(t) }
        }
    ) Unit
}

/**
 * The same for what comes to an end by itself, words being written out: it
 * steps on the frames the marks are drawn on instead of asking for frames of
 * its own between them (postmortem 436). Unlike a mark it is something a
 * Compose test waits for, and the beat never slows under it.
 */
suspend fun beatFrame(step: Ambient, onFrame: (Long) -> Unit) {
    while (!withFrameNanos { t ->
            beat.wake(t, AmbientBeat.WORDS_NANOS)
            beat.take(step, t).also { if (it) onFrame(t) }
        }
    ) Unit
}

/** Whether the half of a page it is in is the one on the screen: on a phone
 *  the chats and the agents share a page, and the half not picked stays built. */
val LocalHalfShown = compositionLocalOf { true }

/**
 * Whether what the caller draws can be seen. A page with another one over it
 * stays built, as does the half beside the one picked and the page under a
 * picture that fills the screen, and a mark stepping on it has the whole window
 * drawn again for nothing (postmortem 748). Watched in a scope of its own: a
 * page sliding over another composes no row again.
 */
@Composable
fun rememberOnScreen(): State<Boolean> {
    val shown = remember { mutableStateOf(true) }
    OnScreenProbe(shown)
    return shown
}

@Composable
private fun OnScreenProbe(shown: MutableState<Boolean>) {
    val now = LocalLayerActive.current && LocalHalfShown.current && !CoversUp.over(LocalCoverNumber.current)
    SideEffect { shown.value = now }
}

/** Returns once it is on the screen; at once if it is. */
suspend fun State<Boolean>.onScreen() {
    if (!value) snapshotFlow { value }.first { it }
}

/** [onFrame] with the frame's time, on every step for as long as the caller
 *  lives and is [shown] ([rememberOnScreen]). */
suspend fun ambientFrames(shown: State<Boolean>, step: Ambient, onFrame: (Long) -> Unit): Nothing {
    while (true) {
        shown.onScreen()
        ambientFrame(step, onFrame = onFrame)
        delay(beat.restMs(step))
    }
}

/**
 * Nanoseconds since this mark began, stepping with every other mark; 0 while
 * not [running], and holding still while its page isn't on the screen. Read
 * it where the mark is drawn (a draw or layer block): read in composition, it
 * recomposes on every step. Follows the system's
 * animation speed, and holds at 0 while that is off, as Compose's own
 * infinite animations do.
 */
@Composable
fun rememberAmbient(step: Ambient, running: Boolean = true): LongState {
    val at = remember { mutableLongStateOf(0L) }
    val shown = rememberOnScreen()
    LaunchedEffect(step, running) {
        at.longValue = 0L
        if (!running) return@LaunchedEffect
        val speed = currentCoroutineContext()[MotionDurationScale]
        var last = 0L
        while (true) {
            val scale = speed?.scaleFactor ?: 1f
            if (scale <= 0f) {
                at.longValue = 0L
                last = 0L
                snapshotFlow { speed?.scaleFactor ?: 1f }.first { it > 0f }
                continue
            }
            if (!shown.value) {
                shown.onScreen()
                last = 0L
            }
            ambientFrame(step) { t ->
                if (last != 0L) at.longValue += ((t - last) / scale).toLong()
                last = t
            }
            delay(beat.restMs(step))
        }
    }
    return at
}

/** Where a loop of [ms] is at [nanos]: 0 up to 1, then from 0 again. */
fun ambientLoop(nanos: Long, ms: Int): Float {
    val whole = ms * 1_000_000L
    return (nanos % whole).toFloat() / whole
}

/** There and back, [ms] each way: 0 up to 1, down to 0. */
fun ambientSwing(nanos: Long, ms: Int): Float = 1f - abs(2f * ambientLoop(nanos, 2 * ms) - 1f)

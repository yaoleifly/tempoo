// Live bot avatars, after Bloub (github.com/meowsora/bloub, MIT), as on
// desktop (desktop-native/internal/app/bots_avatar_live.go) and iOS
// (ios-native/Alma/Personal/BotAvatarLive.swift): the face is a blob that
// morphs with what the bot is doing. Its outline is a radial profile, 72
// radii at equal angles around a centre, so two poses morph by easing each
// radius; it draws as a closed Catmull-Rom curve. At rest the shape's own
// path draws, so an idle face is exactly the `f:<shape>:<expr>` one.
//
//   - idle: the face.
//   - thinking: the body draws in to a dot between two more, pulsing in turn.
//   - notify: a blue badge pops at the top right, cut out of the body, and
//     the eyes look up at it.
//   - error: the body becomes an exclamation mark that shakes, then stays.
//   - sleep: the body shrinks to a small dot bobbing slowly.
//
// Everything is in the 32×32 space the shapes are drawn in.

package me.yetone.alma.personal

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.unit.Dp
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.LocalReduceMotion
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.floor
import kotlin.math.max
import kotlin.math.sin
import kotlin.math.sqrt
import me.yetone.alma.design.ambientFrames

enum class BotMood { IDLE, THINKING, NOTIFY, ERROR, SLEEP }

interface BotPathSink {
    fun moveTo(x: Float, y: Float)
    fun lineTo(x: Float, y: Float)
    fun cubicTo(x1: Float, y1: Float, x2: Float, y2: Float, x3: Float, y3: Float)
    fun close()
}

data class BotBlob(val x: Float = 0f, val y: Float = 0f, val r: Float = 0f, val a: Float = 0f)

class BotPose(
    val r: FloatArray,
    var cx: Float = 0f,
    var cy: Float = 0f,
    var alpha: Float = 1f,
    var danger: Float = 0f,
    var eyes: Float = 0f,
    var gx: Float = 0f,
    var gy: Float = 0f,
    val dots: Array<BotBlob> = arrayOf(BotBlob(), BotBlob()),
    var badge: BotBlob = BotBlob(),
    var mark: BotBlob = BotBlob(),
)

object BotLive {
    const val N = 72
    const val BLOB_R = 12.4f
    const val MORPH_SEC = 0.45
    private val DOT_X = floatArrayOf(-0.557f, -0.013f, 0.532f)
    private const val DOT_R = 0.2f * BLOB_R
    private const val BADGE_R = 0.2f * BLOB_R
    private const val BADGE_GAP = 1.1f
    private const val BADGE_ANGLE = -42.0 * PI / 180
    const val MARK_SCALE = 14f
    private const val SLEEP_R = 0.21f * BLOB_R
    val badgeColor = Color(0xFF2496E8)
    /** How far a rimmed body's dots lean toward the rim's ink. */
    const val RIM_INK = 0.4f

    fun angle(k: Int): Double = k * 2 * PI / N

    val shapeProfiles: List<FloatArray> by lazy {
        BotAvatarShape.entries.map { rayProfile(flatten(it), 16f, 16f) }
    }

    val markProfile: FloatArray by lazy {
        val s = MARK_SCALE
        val cy = -0.1875f * s
        val pts = ArrayList<FloatArray>()
        for (c in listOf(floatArrayOf(0f, -0.505f * s, 0.132f * s), floatArrayOf(0f, 0.13f * s, 0.075f * s))) {
            for (i in 0 until 48) {
                val a = i * 2 * PI / 48
                pts.add(floatArrayOf(c[0] + c[2] * cos(a).toFloat(), c[1] - cy + c[2] * sin(a).toFloat()))
            }
        }
        rayProfile(convexHull(pts), 0f, 0f)
    }

    fun flatten(shape: BotAvatarShape): List<FloatArray> {
        val pts = ArrayList<FloatArray>()
        var cx = 0f
        var cy = 0f
        shape.trace(object : BotPathSink {
            override fun moveTo(x: Float, y: Float) { cx = x; cy = y; pts.add(floatArrayOf(x, y)) }
            override fun lineTo(x: Float, y: Float) = moveTo(x, y)
            override fun cubicTo(x1: Float, y1: Float, x2: Float, y2: Float, x3: Float, y3: Float) {
                for (i in 1..24) {
                    val t = i / 24f
                    val u = 1 - t
                    val a = u * u * u
                    val b = 3 * u * u * t
                    val c = 3 * u * t * t
                    val d = t * t * t
                    pts.add(floatArrayOf(a * cx + b * x1 + c * x2 + d * x3, a * cy + b * y1 + c * y2 + d * y3))
                }
                cx = x3; cy = y3
            }
            override fun close() {}
        })
        return pts
    }

    /** Casts N rays from (cx, cy) and keeps how far each meets the closed polygon at its farthest. */
    fun rayProfile(poly: List<FloatArray>, cx: Float, cy: Float): FloatArray {
        val out = FloatArray(N)
        val m = poly.size
        if (m < 2) return out
        for (k in 0 until N) {
            val a = angle(k)
            val dx = cos(a).toFloat()
            val dy = sin(a).toFloat()
            var best = 0f
            for (i in 0 until m) {
                val p = poly[i]
                val q = poly[(i + 1) % m]
                val ex = q[0] - p[0]
                val ey = q[1] - p[1]
                val den = dx * ey - dy * ex
                if (den == 0f) continue
                val wx = p[0] - cx
                val wy = p[1] - cy
                val t = (wx * ey - wy * ex) / den
                val s = (wx * dy - wy * dx) / den
                if (t > best && s >= -1e-4f && s <= 1 + 1e-4f) best = t
            }
            out[k] = best
        }
        return out
    }

    fun convexHull(pts: List<FloatArray>): List<FloatArray> {
        val p = pts.sortedWith(compareBy<FloatArray>({ it[0] }, { it[1] }))
        fun cross(o: FloatArray, a: FloatArray, b: FloatArray) = (a[0] - o[0]) * (b[1] - o[1]) - (a[1] - o[1]) * (b[0] - o[0])
        val h = ArrayList<FloatArray>()
        for (pt in p) {
            while (h.size >= 2 && cross(h[h.size - 2], h[h.size - 1], pt) <= 0) h.removeAt(h.size - 1)
            h.add(pt)
        }
        val lo = h.size + 1
        for (i in p.size - 2 downTo 0) {
            while (h.size >= lo && cross(h[h.size - 2], h[h.size - 1], p[i]) <= 0) h.removeAt(h.size - 1)
            h.add(p[i])
        }
        h.removeAt(h.size - 1)
        return h
    }

    fun profileAt(r: FloatArray, a: Double): Float {
        var f = a / (2 * PI) * N
        f -= floor(f / N) * N
        val i = f.toInt()
        val t = (f - i).toFloat()
        return r[i % N] * (1 - t) + r[(i + 1) % N] * t
    }

    fun clamp01(x: Double) = x.coerceIn(0.0, 1.0)
    fun easeOutQuint(t: Double): Double { val u = 1 - t; return 1 - u * u * u * u * u }
    fun easeOutCubic(t: Double): Double { val u = 1 - t; return 1 - u * u * u }

    /** Bloub's: each dot swells for half of a 1.5s cycle, 0.5s after the one before it. */
    fun dotPulse(t: Double, i: Int): Float {
        var p = (t - i * 0.5) / 1.5
        if (p < 0) return 0f
        p -= floor(p)
        if (p >= 0.5) return 0f
        return (0.5 - 0.5 * cos(p * 4 * PI)).toFloat()
    }

    fun popCurve(t: Double): Float {
        val p = clamp01(t / 0.45)
        return (1 + 0.14 * sin(p * PI) * (1 - 0.35 * p)).toFloat()
    }

    /** The pose of mood t seconds after it began; still freezes what moves. */
    fun pose(mood: BotMood, shape: Int, tIn: Double, still: Boolean): BotPose {
        val si = if (shape in shapeProfiles.indices) shape else 0
        val t = if (still) 10.0 else tIn
        val ps = BotPose(shapeProfiles[si].copyOf())
        when (mood) {
            BotMood.THINKING -> {
                val k = FloatArray(3) { if (still) 0f else dotPulse(t, it) }
                ps.r.fill(DOT_R * (1 + 0.25f * k[1]))
                ps.cx = DOT_X[1] * BLOB_R
                ps.alpha = if (still) 1f else 0.55f + 0.45f * k[1]
                val grow = easeOutCubic(clamp01(t / 0.3)).toFloat()
                intArrayOf(0, 2).forEachIndexed { j, i ->
                    ps.dots[j] = BotBlob(16 + DOT_X[i] * BLOB_R, 16f, DOT_R * (1 + 0.25f * k[i]) * (0.3f + 0.7f * grow), if (still) 1f else 0.55f + 0.45f * k[i])
                }
            }
            BotMood.NOTIFY -> {
                val d = profileAt(ps.r, BADGE_ANGLE) * 0.93f
                val bx = 16 + d * cos(BADGE_ANGLE).toFloat()
                val by = 16 + d * sin(BADGE_ANGLE).toFloat()
                cutNotch(ps.r, bx - 16, by - 16, BADGE_R + BADGE_GAP)
                ps.badge = BotBlob(bx, by, BADGE_R * popCurve(t), 1f)
                ps.eyes = 1f
                ps.gx = 0.9f
                ps.gy = -0.8f
            }
            BotMood.ERROR -> {
                markProfile.copyInto(ps.r)
                ps.cy = -0.1875f * MARK_SCALE
                ps.danger = 1f
                var mark = BotBlob(16 - 0.012f * MARK_SCALE, 16 + 0.526f * MARK_SCALE, 0.113f * MARK_SCALE, 1f)
                if (t < 0.6) {
                    val dx = (sin(t * 2 * PI * 6) * 1.4 * (1 - t / 0.6)).toFloat()
                    ps.cx += dx
                    mark = mark.copy(x = mark.x + dx)
                }
                ps.mark = mark
            }
            BotMood.SLEEP -> {
                ps.r.fill(SLEEP_R)
                ps.alpha = 0.8f
                // Lowered, and still: a bob kept the frame clock going for as
                // long as a bot was off (postmortem 371).
                if (!still) ps.cy = 0.06f * BLOB_R
            }
            BotMood.IDLE -> ps.eyes = 1f
        }
        return ps
    }

    fun cutNotch(prof: FloatArray, bx: Float, by: Float, r: Float) {
        for (k in 0 until N) {
            val a = angle(k)
            val dx = cos(a).toFloat()
            val dy = sin(a).toFloat()
            val b = dx * bx + dy * by
            val c = bx * bx + by * by - r * r
            val disc = b * b - c
            if (disc <= 0) continue
            val t = b - sqrt(disc)
            if (t > 0 && t < prof[k]) prof[k] = max(t, 0.5f)
        }
    }

    fun lerp(a: BotBlob, b: BotBlob, e: Float): BotBlob = when {
        a.a == 0f && b.a == 0f -> BotBlob()
        a.a == 0f -> BotBlob(b.x, b.y, b.r * e, b.a * e)
        b.a == 0f -> BotBlob(a.x, a.y, a.r * (1 - e), a.a * (1 - e))
        else -> BotBlob(a.x + (b.x - a.x) * e, a.y + (b.y - a.y) * e, a.r + (b.r - a.r) * e, a.a + (b.a - a.a) * e)
    }

    fun lerp(a: BotPose, b: BotPose, e: Float): BotPose {
        fun l(x: Float, y: Float) = x + (y - x) * e
        return BotPose(
            FloatArray(N) { l(a.r[it], b.r[it]) },
            l(a.cx, b.cx), l(a.cy, b.cy), l(a.alpha, b.alpha), l(a.danger, b.danger), l(a.eyes, b.eyes),
            l(a.gx, b.gx), l(a.gy, b.gy),
            arrayOf(lerp(a.dots[0], b.dots[0], e), lerp(a.dots[1], b.dots[1], e)),
            lerp(a.badge, b.badge, e), lerp(a.mark, b.mark, e),
        )
    }

    /** The closed Catmull-Rom curve (tension 1/6) through the pose's profile. */
    fun profilePath(ps: BotPose, path: Path) {
        val px = FloatArray(N)
        val py = FloatArray(N)
        for (k in 0 until N) {
            val a = angle(k)
            px[k] = 16 + ps.cx + ps.r[k] * cos(a).toFloat()
            py[k] = 16 + ps.cy + ps.r[k] * sin(a).toFloat()
        }
        path.reset()
        path.moveTo(px[0], py[0])
        for (k in 0 until N) {
            val i0 = (k + N - 1) % N
            val i2 = (k + 1) % N
            val i3 = (k + 2) % N
            path.cubicTo(
                px[k] + (px[i2] - px[i0]) / 6, py[k] + (py[i2] - py[i0]) / 6,
                px[i2] - (px[i3] - px[k]) / 6, py[i2] - (py[i3] - py[k]) / 6,
                px[i2], py[i2],
            )
        }
        path.close()
    }
}

/** What a live avatar keeps between frames: its mood, since when (seconds), and the pose it morphs from. */
class BotLiveAnim(val mood: BotMood, val since: Double, val from: BotPose? = null) {
    fun pose(shape: Int, now: Double, still: Boolean): Pair<BotPose, Boolean> {
        val t = now - since
        val target = BotLive.pose(mood, shape, t, still)
        val from = from
        if (from == null || still || t >= BotLive.MORPH_SEC) return target to false
        return BotLive.lerp(from, target, BotLive.easeOutQuint(BotLive.clamp01(t / BotLive.MORPH_SEC)).toFloat()) to true
    }

    /** Whether frames must keep coming at now: while a change plays, and
     *  while it thinks (its dots pulse). Asleep it holds still. */
    fun moving(now: Double): Boolean =
        mood == BotMood.THINKING || now - since < 0.62
}

private fun mixColor(a: Color, b: Color, k: Float): Color =
    Color(a.red + (b.red - a.red) * k, a.green + (b.green - a.green) * k, a.blue + (b.blue - a.blue) * k)

private fun nowSec(): Double = System.nanoTime() / 1e9

/** A face whose pose follows mood, morphing when it changes. */
@Composable
internal fun BotLiveFace(spec: BotAvatarSpec, body: Color, size: Dp, mood: BotMood, modifier: Modifier = Modifier) {
    val dark = LocalDark.current
    val still = LocalReduceMotion.current
    val si = spec.shape.ordinal
    // Shown already in its mood: nothing to play (lists compose rows anew as they scroll).
    var anim by remember { mutableStateOf(BotLiveAnim(mood, -1e9)) }
    var clock by remember { mutableDoubleStateOf(nowSec()) }
    val shown = me.yetone.alma.design.rememberOnScreen()
    LaunchedEffect(mood, still) {
        // One clock throughout: the frame clock (System.nanoTime's on a
        // device, the test clock under compose tests).
        val t = withFrameNanos { it / 1e9 }
        if (anim.mood != mood) {
            val (from, _) = anim.pose(si, t, still)
            anim = BotLiveAnim(mood, t, if (still) null else from)
        }
        clock = t
        if (still) return@LaunchedEffect
        while (anim.moving(clock)) {
            // A change of mood at the screen's rate; then, thinking, its dots
            // only pulse: 30 a second, as on iOS.
            if (mood != BotMood.THINKING || clock - anim.since < BotLive.MORPH_SEC) withFrameNanos { clock = it / 1e9 }
            else ambientFrames(shown, Ambient.Fade) { clock = it / 1e9 }
        }
    }
    val path = remember { Path() }
    val arcPath = remember { Path() }
    val shapePath = remember(spec.shape) { spec.shape.buildPath() }
    Canvas(modifier.size(size)) {
        val (ps, morphing) = anim.pose(si, clock, still)
        val settled = anim.mood == BotMood.IDLE && !morphing
        val lum = botLuminance(body)
        val danger = if (dark) Color(0xFFF28B82) else Color(0xFFD64545)
        // A body that needs a rim to stand off the page drops it as it
        // shrinks to dots (a ring round a dot reads as a hole) and takes on
        // some of the rim's ink instead, so the dots still show.
        val rimInk = when {
            !dark && lum > 0.80f -> Color(0xFF1F1F23)
            dark && lum < 0.22f -> Color(0xFFFAF9F6)
            else -> null
        }
        val fill = if (rimInk != null) mixColor(body, rimInk, (1 - ps.eyes) * BotLive.RIM_INK) else body
        val bodyCol = mixColor(fill, danger, ps.danger)
        val s = minOf(this.size.width, this.size.height) / 32f
        withTransform({ scale(s, s, Offset.Zero) }) {
            val p = if (settled) shapePath else path.also { BotLive.profilePath(ps, it) }
            drawPath(p, bodyCol.copy(alpha = ps.alpha))
            if (ps.danger < 1f && rimInk != null) {
                val rim = ps.alpha * (1 - ps.danger) * ps.eyes * (if (dark) 0.34f else 0.22f)
                drawPath(p, rimInk.copy(alpha = rim), style = Stroke(width = 1.2f))
            }
            if (ps.eyes > 0.02f) {
                val eye = if (lum > 0.62f) Color(0xFF1F1F23) else Color(0xFFFAF9F6)
                drawBotEyes(spec.shape, spec.expr, false, ps.gx, ps.gy, eye.copy(alpha = ps.eyes), arcPath)
            }
            fun blob(b: BotBlob, c: Color) {
                if (b.a <= 0.01f || b.r <= 0.05f) return
                drawCircle(c.copy(alpha = b.a), b.r, Offset(b.x, b.y))
            }
            for (d in ps.dots) blob(d, fill)
            blob(ps.mark, bodyCol)
            blob(ps.badge, BotLive.badgeColor)
        }
    }
}

/**
 * What a bot is doing, as its avatar shows it: asleep while turned off;
 * thinking while it replies, in its 1:1 chat or in a room; failed while its
 * last 1:1 reply failed unseen; with news while that chat has unread
 * replies; else idle. As desktop's botMoodOf.
 */
fun me.yetone.alma.app.AppModel.botMood(bot: BotProfile): BotMood {
    if (!bot.enabled) return BotMood.SLEEP
    val dm = bot.dmThreadId
    if (dm != null && dm in generatingIds) return BotMood.THINKING
    if (bots.speakingByThread.any { (tid, a) -> a.botId == bot.id && tid in generatingIds }) return BotMood.THINKING
    if (dm == null || visibleThread?.threadId == dm || dm !in newReplies.unseen || shouldSuppressLeadChildUnread(dm)) return BotMood.IDLE
    return if (dm in failedReplies) BotMood.ERROR else BotMood.NOTIFY
}

/** A room member's: thinking while it has the floor, asleep while the room is paused. */
fun botMemberMood(room: BotRoom, speaking: Boolean): BotMood = when {
    speaking -> BotMood.THINKING
    room.paused -> BotMood.SLEEP
    else -> BotMood.IDLE
}

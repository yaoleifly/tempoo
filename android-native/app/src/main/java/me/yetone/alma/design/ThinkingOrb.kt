// The desktop's thinking orb, drawn natively. A dotted sphere whose bands
// scramble a quarter turn at a time and then click back solved — the
// `solving` state of the `thinking-orbs` canvas the desktop shows beside
// "Thinking…" (src/components/ui/loading-orb.tsx). Same geometry, same
// inline-size tuning (the 20px preset shown at 16), same monochrome ink:
// dark dots on light, light dots on dark, nearer dots larger and darker.
// Plain filled circles on a Canvas — no gradients, no blur, no shading.
// Port of Design/ThinkingOrb.swift.

package me.yetone.alma.design

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.floor
import kotlin.math.max
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.sin

@Composable
fun ThinkingOrb(size: Dp = 16.dp) {
    val dark = LocalDark.current
    // Visual effects off (or Remove animations): one still frame.
    val reduceMotion = plainEffects
    var now by remember { mutableDoubleStateOf((System.nanoTime() - OrbSolving.start) / 1e9) }
    if (!reduceMotion) {
        val shown = rememberOnScreen()
        LaunchedEffect(Unit) {
            // 60 fps, as on iOS (postmortem 371): 30 stepped beside text
            // scrolling at 120, and 120 redrew the window twice as often for
            // a 16dp dot. `now` is read only in the canvas's draw, so a frame
            // is a redraw, never a recomposition.
            ambientFrames(shown, Ambient.Move) { now = (System.nanoTime() - OrbSolving.start) / 1e9 }
        }
    }
    Canvas(Modifier.size(size).alpha(0.8f).clearAndSetSemantics {}) {
        // Reduced motion: the same representative frame the desktop freezes on.
        val t = if (reduceMotion) 0.6 else now * OrbSolving.speed
        val scale = (this.size.width / OrbSolving.canvas).toFloat()
        for (dot in OrbSolving.frame(t)) {
            val grey = (if (dark) 1 - dot.ink else dot.ink).toFloat()
            drawCircle(Color(grey, grey, grey), (dot.r * scale).toFloat(), Offset((dot.x * scale).toFloat(), (dot.y * scale).toFloat()))
        }
    }
}

/**
 * Pure geometry for one frame of the solving orb. Ported line for line from
 * the library's `rubik` renderer with its size-20 preset already folded in,
 * so the phone and the desktop show the same object at the same tempo.
 */
object OrbSolving {
    internal val start = System.nanoTime()

    /** The library renders this state on a 20px canvas and lets CSS shrink it. */
    const val canvas: Double = 20.0
    /** Time multiplier from the 20px preset. */
    const val speed: Double = 1.95

    // 20px preset: dot counts scaled by sqrt(0.088), dot radii by 1.9.
    private const val latRings = 4
    private const val lonDensity = 12
    private const val rBase = 0.6 * 1.9
    private const val rDepth = 1.7 * 1.9
    private const val rActive = 0.3 * 1.9
    private const val rMin = 0.3
    private const val inkFar = 0.62
    private const val inkSpan = 0.54
    private const val moveCount = 14
    /** Radius scale for the canvas size: (n / 300) ^ 0.6. */
    private val radiusScale = (canvas / 300).pow(0.6)

    /** `ink`: 0 = full ink, 1 = paper. Flipped for dark backgrounds by the caller. */
    data class Dot(val x: Double, val y: Double, val z: Double, val r: Double, val ink: Double)

    /** One quarter-turn of a 0.5-wide slab along one axis. */
    private class Move(val axis: Int, val lo: Double, val hi: Double, val angle: Double)

    /** Deterministic hash, identical to the library's so the move sequence matches the desktop's. */
    private fun hash(a: Double, b: Double): Double {
        val s = sin(a * 12.9898 + b * 78.233) * 43758.5453
        return s - floor(s)
    }

    private val moves: List<Move> = (0 until moveCount).map { i ->
        val s = i.toDouble()
        val axis = min(2, floor(hash(s, 2.3) * 3).toInt())
        val lo = -1 + 0.5 * min(3, floor(hash(s, 5.9) * 4).toInt()).toDouble()
        val dir = if (hash(s, 7.7) < 0.5) 1.0 else -1.0
        Move(axis, lo, lo + 0.5, dir * Math.PI / 2)
    }

    private class Progress(val amount: DoubleArray, val active: Int)

    /**
     * How far each move has progressed at time `t`: scramble all fourteen in
     * order, undo them in reverse, rest, repeat. Eased so each click lands.
     */
    private fun progress(t: Double): Progress {
        val step = 0.42
        val pause = 1.2
        val n = moveCount.toDouble()
        val total = 2 * n * step + pause
        // Wrap into [0, total) even for a negative t.
        var e = t % total
        if (e < 0) e += total
        val amount = DoubleArray(moveCount)
        var active = -1
        if (e < 2 * n * step) {
            val l = floor(e / step).toInt()
            val v = (e - l * step) / step
            val x = 1 - (1 - min(1.0, v / 0.7)).pow(3)
            if (l < moveCount) {
                for (g in 0 until l) amount[g] = 1.0
                amount[l] = x
                active = l
            } else {
                val g = 2 * moveCount - 1 - l
                for (u in 0 until g) amount[u] = 1.0
                amount[g] = 1 - x
                active = g
            }
        }
        return Progress(amount, active)
    }

    private class Scrambled(val a: Double, val b: Double, val c: Double, val touched: Boolean)

    /** Apply every in-progress move to a point on the unit sphere. */
    private fun scramble(pa: Double, pb: Double, pc: Double, prog: Progress): Scrambled {
        var a = pa
        var b = pb
        var c = pc
        var touched = false
        moves.forEachIndexed { r, m ->
            if (prog.amount[r] <= 0) return@forEachIndexed
            val v = if (m.axis == 0) a else if (m.axis == 1) b else c
            if (v < m.lo || v >= m.hi) return@forEachIndexed
            if (r == prog.active) touched = true
            val ang = m.angle * prog.amount[r]
            val x = cos(ang)
            val g = sin(ang)
            when (m.axis) {
                0 -> { val u = b * x - c * g; c = b * g + c * x; b = u }
                1 -> { val u = a * x + c * g; c = -a * g + c * x; a = u }
                else -> { val u = a * x - b * g; b = a * g + b * x; a = u }
            }
        }
        return Scrambled(a, b, c, touched)
    }

    fun frame(t: Double): List<Dot> {
        val cx = canvas / 2
        val cy = canvas / 2
        val radius = canvas / 2 * 0.82
        val yaw = t * 0.55
        val tilt = 0.35 + 0.1 * sin(t * 0.9)
        val sy = sin(yaw)
        val cyaw = cos(yaw)
        val st = sin(tilt)
        val ct = cos(tilt)
        val prog = progress(t)
        val dots = ArrayList<Dot>(40)
        for (k in 0..latRings) {
            val lat = -Math.PI / 2 + k.toDouble() / latRings * Math.PI
            val cl = cos(lat)
            val sl = sin(lat)
            val count = max(1, Math.round(abs(cl) * lonDensity).toInt())
            for (p in 0 until count) {
                val lon = p.toDouble() / count * 2 * Math.PI
                val s = scramble(cl * cos(lon), sl, cl * sin(lon), prog)
                // Yaw around the vertical axis, then tilt toward the viewer.
                val g = s.a * cyaw + s.c * sy
                val u = -s.a * sy + s.c * cyaw
                val h = s.b * ct - u * st
                val z = s.b * st + u * ct
                val depth = (z + 1) / 2
                val r = (rBase + rDepth * depth + (if (s.touched) rActive else 0.0)) * radiusScale
                dots.add(
                    Dot(
                        x = cx + g * radius,
                        y = cy - h * radius,
                        z = z,
                        r = max(rMin, r),
                        ink = min(1.0, max(0.0, inkFar - inkSpan * depth - (if (s.touched) 0.14 else 0.0))),
                    ),
                )
            }
        }
        dots.sortBy { it.z }
        return dots
    }
}

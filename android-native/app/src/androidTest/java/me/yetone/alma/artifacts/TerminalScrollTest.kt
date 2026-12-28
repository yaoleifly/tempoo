package me.yetone.alma.artifacts

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Typeface
import android.os.SystemClock
import android.view.MotionEvent
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/** Reading back through a terminal follows the finger, not row by row. */
@RunWith(AndroidJUnit4::class)
class TerminalScrollTest {
    private val inst = InstrumentationRegistry.getInstrumentation()
    private val w = 800
    private val h = 600

    private fun <T> onMain(block: () -> T): T {
        var out: Result<T>? = null
        inst.runOnMainSync { out = runCatching(block) }
        return out!!.getOrThrow()
    }

    private fun host(lines: Int = 200) = TerminalHostView(inst.targetContext, 40, 12).apply {
        measure(w, h)
        layout(0, 0, w, h)
        mirrorFeed((1..lines).joinToString("\r\n") { "line $it ${"#".repeat(it % 23)}" })
    }

    private fun TerminalHostView.shot(): Bitmap =
        Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888).also { draw(Canvas(it)) }

    /** A finger going down and moving by [steps], one event each. */
    private class Finger(private val view: TerminalHostView, private var y: Float) {
        private val down = SystemClock.uptimeMillis()
        private var at = down

        init { send(MotionEvent.ACTION_DOWN) }

        fun move(dy: Float) { y += dy; at += 8; send(MotionEvent.ACTION_MOVE) }

        /** Held still first, so that no fling follows. */
        fun up() { at += 400; send(MotionEvent.ACTION_MOVE); at += 8; send(MotionEvent.ACTION_UP) }

        private fun send(action: Int) {
            val e = MotionEvent.obtain(down, at, action, 300f, y, 0)
            view.onTouchEvent(e)
            e.recycle()
        }
    }

    /** By how many pixels [b] shows [a]'s picture lower, looking at its middle. */
    private fun shift(a: Bitmap, b: Bitmap): Int? {
        fun row(m: Bitmap, y: Int) = IntArray(w).also { m.getPixels(it, 0, w, 0, y, w, 1) }
        val band = 200 until 400
        val from = band.map { row(a, it) }
        return (0..150).firstOrNull { d -> from.indices.all { from[it].contentEquals(row(b, band.first + it + d)) } }
    }

    @Test fun theHistoryMovesWithTheFinger() = onMain {
        val view = host()
        val finger = Finger(view, 150f)
        // Past the touch slop, into the history.
        finger.move(100f)
        finger.move(100f)
        var last = view.shot()
        for (step in listOf(3, 5, 1, 7, 4, 2, 9, 6)) {
            finger.move(step.toFloat())
            val now = view.shot()
            assertEquals("a finger that moved $step px", step, shift(last, now))
            last = now
        }
        finger.up()
    }

    @Test fun outputUnderTheReaderLeavesTheTextWhereItIs() = onMain {
        val view = host()
        val finger = Finger(view, 150f)
        finger.move(100f)
        finger.move(103f)
        val before = view.shot()
        view.mirrorFeed("\r\none more\r\nand another")
        assertEquals(0, shift(before, view.shot()))
        finger.up()
    }

    @Test fun theBottomShowsWholeRows() = onMain {
        val view = host()
        val still = view.shot()
        val finger = Finger(view, 150f)
        finger.move(100f)
        finger.move(57f)
        finger.move(-60f)
        finger.move(-200f)
        assertTrue("back at the bottom", still.sameAs(view.shot()))
        finger.up()
    }

    @Test fun widthsAreTheFontsOwn() {
        val paint = Paint().apply { typeface = Typeface.MONOSPACE; textSize = 31f }
        val widths = CharWidths(paint)
        for (s in listOf("a", "W", " ", "中", "─", "é", "😀", "☃")) {
            val c = s.toCharArray()
            repeat(2) { assertEquals(s, paint.measureText(c, 0, c.size), widths.of(s.codePointAt(0), c, 0, c.size), 0f) }
        }
        paint.textSize = 62f
        widths.clear()
        assertEquals(paint.measureText("W"), widths.of('W'.code, charArrayOf('W'), 0, 1), 0f)
    }

    /** Between two rows a tap still means the row it is on. */
    @Test fun aTapBetweenRowsHitsWhatIsUnderIt() {
        val opened = mutableListOf<String>()
        val view = onMain {
            TerminalHostView(inst.targetContext, 40, 12).apply {
                onOpenLink = { opened += it }
                measure(w, h)
                layout(0, 0, w, h)
                mirrorFeed((1..200).joinToString("\r\n") { "https://alma.now/$it" })
            }
        }
        onMain { Finger(view, 150f).apply { move(100f); move(113f); up() } }
        // Down the view in small steps: the rows come one after the other,
        // each as tall as the next.
        val hits = onMain {
            (30 until 560 step 2).mapNotNull { y ->
                opened.clear()
                // Far enough apart not to be double taps.
                val t = SystemClock.uptimeMillis() + y * 1000L
                for (action in listOf(MotionEvent.ACTION_DOWN, MotionEvent.ACTION_UP)) {
                    val e = MotionEvent.obtain(t, t + 20, action, 60f, y.toFloat(), 0)
                    view.onTouchEvent(e)
                    e.recycle()
                }
                opened.lastOrNull()?.substringAfterLast('/')?.toInt()?.let { y to it }
            }
        }
        val picture = onMain { view.shot() }
        assertTrue("${hits.size} taps opened a link", hits.size > 200)
        assertEquals(hits.map { it.second }.sorted(), hits.map { it.second })
        // Where the number changes is where the picture has a row's edge.
        val edges = hits.zipWithNext().filter { (a, b) -> a.second != b.second }.map { it.second.first }
        val gaps = edges.zipWithNext { a, b -> b - a }
        assertTrue("$gaps", gaps.max() - gaps.min() <= 2)
        val paper = picture.getPixel(w - 2, h / 2)
        for (e in edges) assertTrue("ink on the edge at $e", (0 until 300).all { x -> (e - 2..e).any { picture.getPixel(x, it) == paper } })
    }
}

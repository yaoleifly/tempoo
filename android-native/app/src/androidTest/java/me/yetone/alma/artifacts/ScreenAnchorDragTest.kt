package me.yetone.alma.artifacts

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.LocalApp
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import kotlin.math.abs

/**
 * One finger held on the picture, a second one dragging: a drag on the Mac
 * (left button down, moved, up) — touch mode from where the second finger
 * landed, the trackpad from the pointer. Two fingers landing together still
 * pinch, and nothing here clicks. Real multi-pointer input through Compose's
 * test injection, into the same surfaces the Computer page uses (iOS:
 * AnchorDragSurfaceTests).
 */
@RunWith(AndroidJUnit4::class)
class ScreenAnchorDragTest {
    @get:Rule val rule = createComposeRule()

    private val box = Size(320f, 200f)
    private val page = Size(1600f, 1000f)

    private fun touchSurface(events: MutableList<PageTouchSurface.Event>) {
        rule.setContent {
            Box(Modifier.size(box.width.dp, box.height.dp).testTag("pad")) {
                PageTouchSurface(
                    size = box, pageSize = page, zoom = PageZoom(), onZoom = {}, longPress = true, tapDrag = true,
                    perAxis = true, anchorDrag = true, onEvent = { events += it }, modifier = Modifier.size(box.width.dp, box.height.dp),
                )
            }
        }
        rule.waitForIdle()
    }

    /** Page point of a box point (dp), at 1×. */
    private fun page(p: Offset) = Offset(p.x * page.width / box.width, p.y * page.height / box.height)

    private fun near(a: Offset, b: Offset, tol: Float = 8f) = abs(a.x - b.x) <= tol && abs(a.y - b.y) <= tol

    /** Hold `a`, land `b0` a moment later and drag it to `b1`, lift it, lift `a`. */
    private fun holdAndDrag(a: Offset, b0: Offset, b1: Offset) {
        rule.onNodeWithTag("pad").performTouchInput {
            val px = { p: Offset -> Offset(p.x.dp.toPx(), p.y.dp.toPx()) }
            down(0, px(a))
            advanceEventTime(400)
            down(1, px(b0))
            for (i in 1..20) {
                advanceEventTime(16)
                val k = i / 20f
                moveTo(1, px(b0 + (b1 - b0) * k))
            }
            advanceEventTime(50)
            up(1)
            advanceEventTime(100)
            up(0)
        }
        rule.waitForIdle()
    }

    @Test fun touchHeldFingerAndDragDrags() {
        val events = mutableListOf<PageTouchSurface.Event>()
        touchSurface(events)
        val b0 = Offset(100f, 60f); val b1 = Offset(240f, 80f)
        holdAndDrag(Offset(60f, 160f), b0, b1)
        val downs = events.filterIsInstance<PageTouchSurface.Event.MouseDown>()
        val ups = events.filterIsInstance<PageTouchSurface.Event.MouseUp>()
        assertEquals("one press: $events", 1, downs.size)
        assertEquals("one lift: $events", 1, ups.size)
        assertTrue("down where the finger landed: ${downs[0]}", near(downs[0].at, page(b0)))
        assertTrue("up where it lifted: ${ups[0]}", near(ups[0].at, page(b1)))
        assertTrue("moved between: $events", events.count { it is PageTouchSurface.Event.MouseMove } >= 5)
        assertTrue("no click, right-click or scroll: $events", events.none {
            it is PageTouchSurface.Event.Tap || it is PageTouchSurface.Event.LongPress || it is PageTouchSurface.Event.Scroll
        })
    }

    @Test fun touchPinchIsNoDrag() {
        val events = mutableListOf<PageTouchSurface.Event>()
        var zoomed = PageZoom()
        rule.setContent {
            Box(Modifier.size(box.width.dp, box.height.dp).testTag("pad")) {
                PageTouchSurface(
                    size = box, pageSize = page, zoom = zoomed, onZoom = { zoomed = it }, longPress = true, tapDrag = true,
                    perAxis = true, anchorDrag = true, onEvent = { events += it }, modifier = Modifier.size(box.width.dp, box.height.dp),
                )
            }
        }
        rule.waitForIdle()
        rule.onNodeWithTag("pad").performTouchInput {
            val px = { p: Offset -> Offset(p.x.dp.toPx(), p.y.dp.toPx()) }
            down(0, px(Offset(150f, 90f)))
            advanceEventTime(20)
            down(1, px(Offset(170f, 110f)))
            for (i in 1..20) {
                advanceEventTime(16)
                val k = i / 20f
                moveTo(0, px(Offset(150f - 60f * k, 90f - 40f * k)))
                moveTo(1, px(Offset(170f + 60f * k, 110f + 40f * k)))
            }
            up(0); up(1)
        }
        rule.waitForIdle()
        assertTrue("a pinch pressed: $events", events.none { it is PageTouchSurface.Event.MouseDown || it is PageTouchSurface.Event.Tap })
        assertTrue("the pinch zoomed: $zoomed", zoomed.scale > 1.2f)
    }

    /** Two fingers sliding up side by side, over a picture zoomed in to its
     *  middle: the page scrolls, the picture stays (X: @sun76790508). */
    @Test fun twoFingersScrollTheZoomedPage() {
        val events = mutableListOf<PageTouchSurface.Event>()
        val start = PageZoom(2f, Offset(-160f, -100f))
        var zoomed = start
        rule.setContent {
            Box(Modifier.size(box.width.dp, box.height.dp).testTag("pad")) {
                PageTouchSurface(
                    size = box, pageSize = page, zoom = zoomed, onZoom = { zoomed = it }, longPress = true, tapDrag = true,
                    perAxis = true, anchorDrag = true, onEvent = { events += it }, modifier = Modifier.size(box.width.dp, box.height.dp),
                )
            }
        }
        rule.waitForIdle()
        rule.onNodeWithTag("pad").performTouchInput {
            val px = { p: Offset -> Offset(p.x.dp.toPx(), p.y.dp.toPx()) }
            down(0, px(Offset(130f, 150f)))
            advanceEventTime(20)
            down(1, px(Offset(190f, 150f)))
            for (i in 1..20) {
                advanceEventTime(16)
                updatePointerTo(0, px(Offset(130f, 150f - 5f * i)))
                updatePointerTo(1, px(Offset(190f, 150f - 5f * i)))
                move()
            }
            up(0); up(1)
        }
        rule.waitForIdle()
        val scrolls = events.filterIsInstance<PageTouchSurface.Event.Scroll>()
        assertEquals("the picture stays", start, zoomed)
        assertTrue("only scrolls: $events", events.size == scrolls.size)
        // 100 dp up, less what it took to tell: 2.5 page points a dp at 2×.
        val dy = scrolls.sumOf { it.by.y.toDouble() }
        assertTrue("scrolled down with the fingers: $dy", dy in 200.0..250.5)
        assertTrue("not sideways", abs(scrolls.sumOf { it.by.x.toDouble() }) < 1)
    }

    @Test fun trackpadHeldFingerAndDragDrags() {
        val sent = mutableListOf<JsonValue>()
        val app = AlmaApplication.app
        val live = ScreenLiveModel(app)
        InstrumentationRegistry.getInstrumentation().runOnMainSync {
            live.debugReceive(JsonValue.of("type" to "status", "bound" to true, "width" to 1600, "height" to 1000))
            live.debugSent = { sent += it }
        }
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app) {
                Box(Modifier.size(box.width.dp, box.height.dp).testTag("pad")) {
                    ScreenTrackpad(live = live, size = box, viewport = box, zoom = PageZoom(), onZoom = {},
                        modifier = Modifier.size(box.width.dp, box.height.dp))
                }
            }
        }
        rule.waitForIdle()
        holdAndDrag(Offset(60f, 160f), Offset(100f, 80f), Offset(220f, 80f))
        rule.waitForIdle()
        val pointer = sent.filter { it["type"]?.string == "pointer" && it["action"]?.string != "move" }
        val actions = pointer.map { it["action"]?.string }
        assertEquals("press, then lift: $actions", listOf("down", "up"), actions)
        val dx = pointer[1]["x"]!!.double!! - pointer[0]["x"]!!.double!!
        val dy = pointer[1]["y"]!!.double!! - pointer[0]["y"]!!.double!!
        assertTrue("dragged right: dx $dx dy $dy", dx > 0.1 && abs(dy) < 0.03)
    }
}

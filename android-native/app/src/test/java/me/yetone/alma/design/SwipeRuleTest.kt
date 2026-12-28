package me.yetone.alma.design

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Swiped past the middle and let go, a row runs its first action; before that it only opens. */
class SwipeRuleTest {
    // A 360dp phone at 1px a dp.
    private val width = 360f
    private val rule = SwipeRule(button = 74f, fling = 1200f, far = 240f, past = 40f)

    private fun end(offset: Float, velocity: Float = 0f, lead: Int = 1, trail: Int = 1, full: Boolean = true) =
        rule.end(offset, velocity, width, lead, trail, full)

    @Test fun pastTheMiddleTheFirstActionRunsOnEitherSide() {
        assertEquals(SwipeEnd.RunTrailing, end(-181f))
        assertEquals(SwipeEnd.RunLeading, end(181f))
    }

    @Test fun shortOfTheMiddleTheButtonsStayOpen() {
        assertEquals(SwipeEnd.Trailing, end(-179f))
        assertEquals(SwipeEnd.Leading, end(179f))
        assertEquals(SwipeEnd.Closed, end(-20f))
    }

    // A flick through the list deleted chats once (Discord: SleepyJoe).
    @Test fun speedAloneNeverRunsAnAction() {
        for (x in listOf(-30f, -60f, -120f, -179f)) assertEquals(SwipeEnd.Trailing, end(x, velocity = -9_000f))
        for (x in listOf(30f, 120f, 179f)) assertEquals(SwipeEnd.Leading, end(x, velocity = 9_000f))
    }

    @Test fun thrownBackAtTheLastMomentNothingRuns() {
        assertEquals(SwipeEnd.Closed, end(-300f, velocity = 2_000f))
        assertEquals(SwipeEnd.Closed, end(300f, velocity = -2_000f))
        // A finger that only wavers as it lifts still means it.
        assertEquals(SwipeEnd.RunTrailing, end(-300f, velocity = 300f))
    }

    @Test fun aRowWithoutTheFullSwipeOnlyOpens() {
        assertEquals(SwipeEnd.Trailing, end(-359f, full = false))
        assertEquals(SwipeEnd.Leading, end(359f, full = false))
    }

    @Test fun aSideWithNothingOnItNeverRuns() {
        assertEquals(0, rule.armed(300f, width, 0, 1, true))
        assertEquals(0, rule.armed(-300f, width, 1, 0, true))
        assertEquals(SwipeEnd.Closed, end(0f, lead = 0, trail = 0))
    }

    @Test fun thePointIsAlwaysPastTheOpenButtonsAndWithinReach() {
        // Three buttons are wider than half of a phone.
        assertEquals(262f, rule.runAt(width, 3), 0f)
        assertEquals(180f, rule.runAt(width, 1), 0f)
        // A tablet's list doesn't ask for half a metre.
        assertEquals(240f, rule.runAt(900f, 1), 0f)
        for (w in listOf(280f, 320f, 360f, 411f, 600f, 1200f)) for (n in 1..3) {
            assertTrue("$w/$n", rule.runAt(w, n) <= w * 0.8f)
            if (w >= 360f) assertTrue("$w/$n", rule.runAt(w, n) > 74f * n)
        }
    }

    @Test fun theFirstButtonTakesTheWholeWidth() {
        assertEquals(100f, swipeShareOf(300f, 3, 0, 0f), 0f)
        assertEquals(100f, swipeShareOf(300f, 3, 2, 0f), 0f)
        assertEquals(300f, swipeShareOf(300f, 3, 0, 1f), 0f)
        assertEquals(0f, swipeShareOf(300f, 3, 1, 1f), 0f)
        for (s in listOf(0f, 0.3f, 0.8f, 1f)) assertEquals(300f, (0..2).map { swipeShareOf(300f, 3, it, s) }.sum(), 0.01f)
        assertEquals(0f, swipeShareOf(-20f, 2, 0, 1f), 0f)
    }
}

package me.yetone.alma.design

import org.junit.Assert.assertEquals
import org.junit.Test

/** Where the top layer of a navigation stack is drawn, also in a frame its composition is behind the stack. */
class NavSlideTest {
    private fun at(drawn: List<String>, shown: List<String>, progress: Float, waiting: Boolean = false) = slide(drawn, shown, waiting, progress)

    @Test fun aPageInTheStackGoesWithTheFinger() {
        assertEquals(0.4f, at(listOf("list", "chat"), listOf("list", "chat"), 0.4f), 0f)
        assertEquals(1f, at(listOf("list"), listOf("list"), 1f), 0f)
        assertEquals("not in yet", 0f, at(listOf("list", "chat"), listOf("list", "chat"), 1f, waiting = true), 0f)
    }

    /** The page just left covered the list for a frame (alma-releases #1106). */
    @Test fun aPageThatWasPoppedStaysAway() {
        for (progress in listOf(0f, 0.5f, 1f)) {
            assertEquals(0f, at(listOf("list", "chat"), listOf("list"), progress), 0f)
            assertEquals(0f, at(listOf("chat"), emptyList(), progress), 0f)
            assertEquals("both at once", 0f, at(listOf("list", "chat"), emptyList(), progress), 0f)
        }
    }

    @Test fun aPageAboutToBeCoveredStaysInPlace() {
        assertEquals(1f, at(listOf("list"), listOf("list", "chat"), 0f, waiting = true), 0f)
        assertEquals(1f, at(emptyList(), listOf("chat"), 0f, waiting = true), 0f)
    }

    /** One page in place of another: the new one is on top all along. */
    @Test fun theOldPageDropsOutUnderTheNewOne() {
        assertEquals(1f, at(listOf("list", "a", "b"), listOf("list", "b"), 1f), 0f)
    }
}

package me.yetone.alma.design

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A page pushed is composed at once and brings its rows over a few frames (postmortem/424). */
class ArrivalTest {
    private fun frames(nanos: Long): Int {
        var share = 0f
        var n = 0
        while (share < 1f) { share = arrivedAfter(share, nanos); n++; assertTrue(n < 20) }
        return n
    }

    @Test fun rowsTakeTheSameTimeAtEveryRefreshRate() {
        assertEquals(4, frames(8_333_333))
        assertEquals(3, frames(11_111_111))
        assertEquals(2, frames(16_666_667))
    }

    @Test fun aLateFrameBringsNoMoreThanHalf() {
        assertEquals(0.5f, arrivedAfter(0f, 200_000_000), 0f)
        assertTrue(arrivedAfter(0f, 0) > 0f)
    }

    @Test fun heightLaidOut() {
        assertEquals(0, arrivedHeight(0f, 2000))
        assertEquals(500, arrivedHeight(0.25f, 2000))
        assertEquals(2001, arrivedHeight(1f, 2001))
    }

    /** Another layout of a list: in halves only where a frame is short (postmortem/673). */
    @Test fun aListTurnsOverInHalvesOnAFastScreen() {
        val t = ListTurn()
        assertEquals(1f, t.arrival.share, 0f)
        t.begin(60f)
        assertEquals(1f, t.arrival.share, 0f)
        t.begin(120f)
        assertEquals(0.5f, t.arrival.share, 0f)
    }

    @Test fun whatSlidesIn() {
        assertEquals(listOf("a"), pushed(emptyList(), listOf("a")))
        assertEquals(listOf("a", "b"), pushed(listOf("a"), listOf("a", "b")))
        // One page in place of another: over the old one.
        assertEquals(listOf("a", "b", "c"), pushed(listOf("a", "b"), listOf("a", "c")))
        // Back, nothing new, or another path altogether: no slide in.
        assertNull(pushed(listOf("a", "b"), listOf("a")))
        assertNull(pushed(listOf("a"), listOf("a")))
        assertNull(pushed(emptyList(), emptyList()))
        assertNull(pushed(listOf("a", "b"), listOf("c", "d", "e")))
        assertNull(pushed(listOf("a", "b", "c"), listOf("a", "c")))
    }
}

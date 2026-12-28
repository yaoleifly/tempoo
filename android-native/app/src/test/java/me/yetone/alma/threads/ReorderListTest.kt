package me.yetone.alma.threads

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Where a dragged row lands, who makes way and when the list moves on (postmortem 702). */
class ReorderListTest {
    @Test fun aRowLandsOnTheNearestPlace() {
        assertEquals(0, landingPlace(top = -40f, first = 100f, rowH = 50f, last = 9))
        assertEquals(1, landingPlace(top = 130f, first = 100f, rowH = 50f, last = 9))
        assertEquals(9, landingPlace(top = 5_000f, first = 100f, rowH = 50f, last = 9))
        // Scrolled far down the first row is far above the screen.
        assertEquals(300, landingPlace(top = 210f, first = 200f - 300 * 50f, rowH = 50f, last = 419))
    }

    /** The rows between make way by one, and with the row put where it lands every place is taken once. */
    @Test fun everyPlaceIsTakenOnce() {
        for (from in 0..5) for (target in 0..5) {
            val places = (0..5).map { if (it == from) target else it + makesWay(it, from, target) }
            assertEquals("$from to $target", (0..5).toList(), places.sorted())
            val ids = (0..5).toMutableList().apply { add(target, removeAt(from)) }
            for (i in 0..5) assertEquals("$from to $target", ids.indexOf(i), places[i])
        }
    }

    @Test fun theListMovesOnOnlyNearItsEnds() {
        assertEquals(0f, edgePull(500f, 1000f, 72f), 0f)
        assertEquals(0f, edgePull(72f, 1000f, 72f), 0f)
        assertEquals(-1f, edgePull(-30f, 1000f, 72f), 0f)
        assertEquals(1f, edgePull(1000f, 1000f, 72f), 0f)
        assertTrue(edgePull(990f, 1000f, 72f) > edgePull(960f, 1000f, 72f))
        // A list lower than two such ends still has a middle.
        assertEquals(0f, edgePull(50f, 100f, 72f), 0f)
    }
}

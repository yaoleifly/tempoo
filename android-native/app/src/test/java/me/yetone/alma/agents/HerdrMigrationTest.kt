package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The note about moving old herdr chats into Herdr Core (X: @Orz_C). */
class HerdrMigrationTest {
    private fun m(s: String) = HerdrMigration.from(JsonValue.parse(s)!!)

    @Test fun beforeAnyMoveItOffersTheButton() {
        val m = m("""{"type":"migrate","legacy":3,"core":"running"}""")
        assertTrue(m.shown(false))
        assertFalse(m.shown(true))
        assertFalse(m.started)
        assertEquals(HerdrMigration.Go("Move to Herdr Core…", HerdrMigration.Way.Core, asks = true), m.button)
        assertEquals("3 chats are in the herdr TUI", m.title)
        assertEquals("Move 3 chats to Herdr Core?", m.question(HerdrMigration.Way.Core).first)
        assertNotNull(m.detail)
    }

    @Test fun aComputerWithoutHerdrCoreShowsNothing() {
        assertFalse(m("""{"legacy":3,"core":"unsupported"}""").shown(false))
        assertFalse(m("""{"legacy":3,"core":""}""").shown(false))
        assertFalse(m("""{"legacy":0,"core":"running"}""").shown(false))
    }

    @Test fun runningShowsProgressAndNoButton() {
        val m = m("""{"legacy":3,"core":"running","state":{"running":true,"total":3,"done":1,"moved":1,"current":"fix tests"}}""")
        assertTrue(m.running)
        assertNull(m.button)
        assertEquals("Moving to Herdr Core… 1/3", m.title)
        assertEquals("fix tests", m.detail)
    }

    @Test fun onceAskedTheBusyOnesWaitAndTheStuckAreListed() {
        val m = m("""{"legacy":3,"core":"running","auto":true,"stuck":[{"pane_id":"p1","title":"pi","reason":"unsupported"}],"state":{"running":false,"total":3,"done":3,"moved":0,"finished_at":1}}""")
        assertEquals(2, m.waiting)
        assertNull(m.button)
        assertTrue(m.showsLeft)
        assertEquals(listOf("p1"), m.left.map { it.paneID })
    }

    @Test fun aFailedStartSaysWhy() {
        val m = m("""{"legacy":3,"core":"running"}""").begun().failed(HerdrMigration.Way.Core, "herdr is not running")
        assertEquals("Couldn't move to Herdr Core", m.title)
        assertEquals("herdr is not running", m.detail)
        assertEquals(HerdrMigration.Go("Move the rest", HerdrMigration.Way.Core, asks = false), m.button)
    }

    @Test fun allMoved() {
        val m = m("""{"legacy":0,"core":"running","state":{"running":false,"total":2,"done":2,"moved":2,"finished_at":1}}""")
        assertTrue(m.allMoved)
        assertTrue(m.shown(false))
        assertNull(m.button)
    }

    // Everything back into the herdr TUI (X: @darkodeve).

    @Test fun afterAMoveItOffersTheWayBack() {
        val m = m("""{"legacy":0,"core":"running","on_core":6,"state":{"running":false,"total":6,"done":6,"moved":6,"finished_at":1}}""")
        assertTrue(m.canReturn)
        assertEquals(HerdrMigration.Go("Move back…", HerdrMigration.Way.Tui, asks = true), m.button)
        assertEquals("Move 6 chats to the herdr TUI?", m.question(HerdrMigration.Way.Tui).first)
        val begun = m.begun(HerdrMigration.Way.Tui)
        assertTrue(begun.busy)
        assertEquals("Moving to the herdr TUI… 0/6", begun.title)
        val failed = begun.failed(HerdrMigration.Way.Tui, "herdr is not running")
        assertEquals("Couldn't move to the herdr TUI", failed.title)
        assertEquals("herdr is not running", failed.detail)
        assertEquals(HerdrMigration.Go("Move the rest", HerdrMigration.Way.Tui, asks = false), failed.button)
    }

    @Test fun movingBackShowsProgressThenWhatStayed() {
        val going = m("""{"legacy":2,"core":"running","on_core":4,"stay":true,"back":{"running":true,"total":6,"done":2,"moved":2,"current":"fix tests"}}""")
        assertTrue(going.shown(false))
        assertFalse(going.canReturn)
        assertFalse(going.canStart)
        assertNull(going.button)
        assertEquals("Moving to the herdr TUI… 2/6", going.title)
        assertEquals("fix tests", going.detail)
        val done = m("""{"legacy":5,"core":"running","on_core":1,"stay":true,"back":{"running":false,"total":6,"done":6,"moved":5,"finished_at":1,"skipped":[{"pane_id":"hc:p1","title":"pi","reason":"busy"}]}}""")
        assertEquals("Moved 5 to the herdr TUI", done.title)
        assertEquals("1 stayed on Herdr Core:", done.detail)
        assertTrue(done.showsLeft)
        assertEquals(listOf("hc:p1"), done.left.map { it.paneID })
        assertEquals(HerdrMigration.Go("Move the rest", HerdrMigration.Way.Tui, asks = false), done.button)
    }

    /** Someone who keeps their chats in the TUI isn't asked to leave it. */
    @Test fun stayingInTheTuiShowsNoNote() {
        val m = m("""{"legacy":5,"core":"running","stay":true}""")
        assertFalse(m.shown(false))
        assertTrue(m.canStart)
    }

    @Test fun moved() {
        val m = HerdrMoved.from(JsonValue.parse("""{"type":"moved","moved":{"from_pane":"a","from_tab":"t1","from_workspace":"w1","to_pane":"b","to_tab":"t2","to_workspace":"w2"}}""")!!)
        assertEquals("t2", m?.toTab)
        assertNull(HerdrMoved.from(JsonValue.parse("""{"type":"moved","moved":{"from_pane":"a"}}""")!!))
    }
}

package me.yetone.alma.agents

import me.yetone.alma.chat.ToolExpand
import org.junit.Assert.assertEquals
import org.junit.Test

/** What shows under a run of steps, and what a tap makes of it: a live run
 *  folded by hand still showed its last steps (X: @elespitter). */
class StepsFoldTest {
    private fun shown(choice: Boolean?, live: Boolean, mode: ToolExpand = ToolExpand.Auto) = StepsShown.of(choice, live, mode)

    @Test
    fun aRunNobodyTouchedKeepsItsLastStepsThenItsLine() {
        assertEquals(StepsShown.Tail, shown(null, live = true))
        assertEquals(StepsShown.Line, shown(null, live = false))
    }

    /** From the last steps to the line, and from the line to all of it. */
    @Test
    fun aLiveRunFoldsToItsLine() {
        var choice: Boolean? = shown(null, live = true).tapped
        assertEquals(StepsShown.Line, shown(choice, live = true))
        choice = shown(choice, live = true).tapped
        assertEquals(StepsShown.All, shown(choice, live = true))
        choice = shown(choice, live = true).tapped
        assertEquals(StepsShown.Line, shown(choice, live = true))
    }

    /** The reader's fold stays when the run is done. */
    @Test
    fun aFoldStaysWhenTheRunSettles() {
        assertEquals(StepsShown.Line, shown(false, live = false))
        assertEquals(StepsShown.All, shown(true, live = false))
        assertEquals(true, shown(false, live = false).tapped)
        assertEquals(false, shown(true, live = false).tapped)
    }

    /** Settings → Tool calls says how it starts, live or done. */
    @Test
    fun theSettingIsOnlyTheStart() {
        for (live in listOf(true, false)) {
            assertEquals(StepsShown.All, shown(null, live, ToolExpand.Always))
            assertEquals(StepsShown.Line, shown(null, live, ToolExpand.Never))
            for (mode in ToolExpand.entries) {
                assertEquals("a tap wins", StepsShown.Line, shown(false, live, mode))
                assertEquals("a tap wins", StepsShown.All, shown(true, live, mode))
                val before = shown(null, live, mode)
                assertEquals(
                    "a tap on $before",
                    if (before == StepsShown.Line) StepsShown.All else StepsShown.Line,
                    shown(before.tapped, live, mode),
                )
            }
        }
    }
}

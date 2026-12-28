package me.yetone.alma.agents

import org.junit.Assert.assertEquals
import org.junit.Test

class AgentErrorTest {
    /** The server's sentence is English and long: a chat open in another app
     *  is said in the phone's own words, everything else as it came. */
    @Test
    fun openElsewhere() {
        assertEquals(
            "This conversation is open in another app, such as ChatGPT on that computer, so Codex can't write to it here. Close it there, then send again.",
            AgentError("open in another app", "open_elsewhere").message,
        )
        assertEquals("pane not found", AgentError("pane not found", "pane_not_found").message)
    }
}

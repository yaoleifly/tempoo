package me.yetone.alma.agents

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** A row of the agents list says one thing at its end, and Unread Only keeps
 *  what is new with whatever it is under. iOS: `AgentRowTests`. */
class AgentRowTest {
    @Test
    fun unreadOnlyKeepsWhatIsUnreadOrOverIt() {
        val read = AgentAttention.read(listOf("a", "b", "b1", "b2", "c", "c1"), unread = listOf("a", "b2"), under = mapOf("b1" to "b", "b2" to "b", "c1" to "c"))
        // b2 is unread: its lead stays, with the others under it.
        assertEquals(setOf("c", "c1"), read)
    }

    @Test
    fun unreadOnlyWithNothingUnreadLeavesNothing() {
        assertEquals(setOf("a", "b"), AgentAttention.read(listOf("a", "b"), unread = emptyList(), under = emptyMap()))
        assertEquals(setOf("a", "b"), AgentAttention.read(listOf("a", "b"), unread = listOf("gone"), under = emptyMap()))
    }

    @Test
    fun rowEnd() {
        val idle = RowSlot.of(AgentStatus.Idle, note = null, hasPR = true, hasLoop = false, hasTime = true)
        assertTrue(idle.pr && idle.time && !idle.loop)
        // The next run stands where the time would.
        val loop = RowSlot.of(AgentStatus.Idle, note = null, hasPR = false, hasLoop = true, hasTime = true)
        assertTrue(loop.loop && !loop.time)
        // At work, the spinner says when; finished and unread, the dot does.
        assertFalse(RowSlot.of(AgentStatus.Working, note = null, hasPR = true, hasLoop = false, hasTime = true).time)
        assertFalse(RowSlot.of(AgentStatus.Done, note = null, hasPR = true, hasLoop = false, hasTime = true).time)
        // What waits on you says only that.
        for (slot in listOf(
            RowSlot.of(AgentStatus.Blocked, note = null, hasPR = true, hasLoop = true, hasTime = true),
            RowSlot.of(AgentStatus.Idle, note = RowNote.Approval, hasPR = true, hasLoop = true, hasTime = true),
        )) assertFalse(slot.pr || slot.loop || slot.time)
    }

    @Test
    fun theTitlePicksTheWorkspaceUnlessAnotherStyleWasPicked() {
        assertEquals(WorkspaceStyle.Title, WorkspaceStyle.from(null))
        assertEquals(WorkspaceStyle.Chips, WorkspaceStyle.from("chips"))
    }
}

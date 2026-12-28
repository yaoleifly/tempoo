package me.yetone.alma.threads

import me.yetone.alma.personal.BotProfile
import me.yetone.alma.personal.BotRoom
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Bots and Rooms on top of the chat list: the rules iOS's BotsSidebarTests hold. */
class BotsSidebarTest {
    private fun bot(id: String, enabled: Boolean = true, main: Boolean = false, dm: String? = null): BotProfile =
        BotProfile.from(JsonValue.parse(
            """{"id":"$id","slug":"$id","name":"$id","enabled":$enabled,"isDefault":$main${dm?.let { ",\"dmThreadId\":\"$it\"" } ?: ""}}""",
        )!!)!!

    private fun room(id: String, vararg members: String): BotRoom =
        BotRoom.from(JsonValue.parse(
            """{"threadId":"$id","title":"$id","mode":"group","members":[${members.joinToString(",") { """{"botId":"$it","slug":"$it","name":"$it"}""" }}]}""",
        )!!)!!

    @Test fun listsEnabledBotsWithAlmaFirst() {
        val bots = listOf(bot("writer"), bot("alma", main = true), bot("off", enabled = false), bot("designer"))
        assertEquals(listOf("alma", "writer", "designer"), BotsSidebar.shownBots(bots).map { it.id })
        // Under her own card she isn't a row too.
        assertEquals(listOf("writer", "designer"), BotsSidebar.shownBots(bots, hidingAlma = true).map { it.id })
    }

    /** Never a disabled bot's chat (it has no row) nor Alma's. */
    @Test fun rowsOnTopLeaveTheChatList() {
        val bots = listOf(bot("alma", main = true, dm = "t-alma"), bot("designer", dm = "t-d"), bot("pm"), bot("off", enabled = false, dm = "t-off"))
        assertEquals(setOf("t-d", "r1", "r2"), BotsSidebar.cardThreadIds(bots, listOf(room("r1", "designer", "pm"), room("r2", "pm"))))
    }

    @Test fun showsOnceTheComputerAnswersWithABotOn() {
        val bots = listOf(bot("alma", main = true))
        assertTrue(BotsSidebar.shows(supported = true, loaded = true, bots = bots))
        assertFalse(BotsSidebar.shows(supported = true, loaded = false, bots = bots))
        assertFalse(BotsSidebar.shows(supported = false, loaded = true, bots = bots))
        assertFalse(BotsSidebar.shows(supported = true, loaded = true, bots = listOf(bot("off", enabled = false))))
    }

    /** Alma first, then whoever spoke last; the silent keep the computer's order. */
    @Test fun facesStandByWhoSpokeLast() {
        val at = java.time.Instant.ofEpochSecond(1_800_000_000)
        val bots = listOf(bot("alma", main = true, dm = "t-alma"), bot("quiet", dm = "t-q"), bot("designer", dm = "t-d"), bot("new"))
        val rooms = listOf(room("r1", "designer"), room("r2", "designer"))
        val spoke = mapOf("t-d" to at, "r2" to at.plusSeconds(60), "r1" to at.minusSeconds(60))
        assertEquals(listOf("bot-alma", "room-r2", "bot-designer", "room-r1", "bot-quiet", "bot-new"),
            BotsSidebar.faces(bots, rooms, spoke).map { it.key })
        assertEquals(listOf("bot-alma", "bot-quiet", "bot-designer", "bot-new", "room-r1", "room-r2"),
            BotsSidebar.faces(bots, rooms, emptyMap()).map { it.key })
    }

    /** Put in order by a person, the bots stand still whoever speaks; the
     *  rooms after them go by who spoke last. */
    @Test fun arrangedBotsStandAsPut() {
        val at = java.time.Instant.ofEpochSecond(1_800_000_000)
        val bots = listOf(bot("quiet", dm = "t-q"), bot("alma", main = true), bot("designer", dm = "t-d"))
        val rooms = listOf(room("r1", "designer"), room("r2", "designer"))
        assertEquals(listOf("bot-alma", "bot-quiet", "bot-designer", "room-r2", "room-r1"),
            BotsSidebar.faces(bots, rooms, mapOf("t-d" to at, "r2" to at), arranged = true).map { it.key })
    }

    /** The bots named change places among themselves; one switched off, or
     *  made since, stays where it is. */
    @Test fun anOrderMovesOnlyWhomItNames() {
        val bots = listOf(bot("alma", main = true), bot("a"), bot("off", enabled = false), bot("b"), bot("c"))
        fun order(vararg ids: String) = BotsSidebar.inOrder(bots, ids.toList()).map { it.id }
        assertEquals(listOf("alma", "c", "off", "a", "b"), order("c", "a", "b"))
        assertEquals(listOf("alma", "b", "off", "a", "c"), order("b", "a", "b", "gone"))
        assertEquals(bots.map { it.id }, order())
    }
}

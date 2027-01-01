package me.yetone.alma.threads

import me.yetone.alma.chat.ChatThread
import me.yetone.alma.networking.ProjectThreadSort
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId

class SmartCategoriesTest {
    private val zone = ZoneId.of("Asia/Shanghai")
    private val today = LocalDate.of(2026, 12, 26)
    private fun at(hour: Int) = today.atTime(hour, 0).atZone(zone).toInstant()

    private fun thread(id: String, hour: Int = 10) = ChatThread.from(
        JsonValue.of(
            "id" to id,
            "title" to "Thread $id",
            "createdAt" to at(hour).toString(),
            "updatedAt" to at(hour).toString(),
        ),
    )!!

    @Test
    fun parseGroupAndUnassigned() {
        val raw = JsonValue.of(
            "version" to 1,
            "categories" to JsonValue.Arr(
                listOf(
                    JsonValue.of("id" to "c2", "name" to "Docs", "icon" to "book", "order" to 2),
                    JsonValue.of("id" to "c1", "name" to "Bugs", "icon" to "bug", "order" to 1),
                ),
            ),
            "assignments" to JsonValue.of(
                "t1" to JsonValue.of("categoryId" to "c1", "locked" to true),
                "t2" to JsonValue.of("categoryId" to "c2"),
                "t3" to JsonValue.of("categoryId" to "stale-cat"),
            ),
            "running" to false,
            "error" to "",
            "errorCode" to "",
        )
        val st = SmartCategoriesState.from(raw)
        assertEquals(listOf("c1", "c2"), st.orderedCategories.map { it.id })
        assertEquals("exclamationmark.triangle", st.orderedCategories[0].symbol)
        assertEquals("book.closed", st.orderedCategories[1].symbol)
        assertTrue(st.assignments["t1"]?.locked == true)

        val (buckets, uncat) = st.group(listOf("t1", "t2", "t3", "t4")) { it }
        assertEquals(listOf("c1" to listOf("t1"), "c2" to listOf("t2")), buckets.map { it.first.id to it.second })
        assertEquals(listOf("t3", "t4"), uncat)
        assertTrue(st.hasUnassigned(listOf("t1", "t3")))
        assertFalse(st.hasUnassigned(listOf("t1", "t2")))
    }

    @Test
    fun chatLinesSmartLayoutAndBanners() {
        val threads = listOf(thread("t1", 12), thread("t2", 11), thread("t3", 10))
        val smart = SmartCategoriesState(
            categories = listOf(SmartCategory("c1", "Debugging", icon = "bug", order = 0)),
            assignments = mapOf("t1" to SmartAssignment("c1")),
            running = true,
        )
        val shape = ListShape.of(
            ListShape.Live(
                threads = threads,
                loaded = true,
                workspaces = emptyList(),
                labels = emptyList(),
                waitingIds = emptySet(),
                unseen = emptyMap(),
                subagentWorkingIds = emptySet(),
                workingLeadIds = emptySet(),
                activeLeadIds = emptySet(),
                leadChildIds = emptySet(),
                smart = smart,
            ),
            ListShape.Pick(
                pairingId = "mac",
                edits = 0,
                query = "",
                layout = ThreadsLayout.Smart,
                hiddenId = null,
                favorites = emptyMap(),
                showLeadUnread = false,
                scope = emptySet(),
                projectOrder = emptyList(),
                threadOrder = emptyMap(),
                threadSort = ProjectThreadSort.entries.first(),
                projectsSort = null,
                gtdSort = ChatSort.entries.first(),
            ),
        )
        val lines = ChatLines.of(shape, ChatLines.Look(today = today, zone = zone)) { false }
        assertTrue(lines.first() is ChatLine.SmartBanner)
        assertEquals(ChatLine.SmartBanner.Kind.Classifying, (lines.first() as ChatLine.SmartBanner).kind)
        val groups = lines.filterIsInstance<ChatLine.Group>()
        assertEquals(listOf("smart:c1", "smart:uncategorized"), groups.map { it.id })
        assertEquals(listOf("c1", null), groups.map { it.smartCategoryId })
        assertEquals(listOf("exclamationmark.triangle", "tray"), groups.map { it.symbol })
        assertEquals(emptyList<ChatSort>(), ChatSort.options(ThreadsLayout.Smart))
        assertNull(ChatSort.options(ThreadsLayout.Smart).firstOrNull())
    }
}

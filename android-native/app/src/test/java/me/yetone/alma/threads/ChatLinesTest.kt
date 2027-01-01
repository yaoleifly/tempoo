package me.yetone.alma.threads

import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.Workspace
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

/** The chat list, line by line (iOS ChatDaysTests, ChatLinesTests). */
class ChatLinesTest {
    private val zone = ZoneId.of("Asia/Shanghai")
    private val today = LocalDate.of(2026, 12, 26)
    private fun at(day: Int, hour: Int = 8, minute: Int = 0) = LocalDate.of(2026, 12, day).atTime(hour, minute).atZone(zone).toInstant()

    private fun chat(
        id: String, at: Instant = at(26), project: String? = null, lead: String? = null, status: String? = null,
        pin: Int? = null, run: Boolean = false, group: String? = null,
    ) = ChatThread.from(JsonValue.of(
        "id" to id, "title" to "Chat $id", "workspaceId" to project, "sidebarPinSlot" to pin,
        "createdAt" to at.toString(), "updatedAt" to at.toString(),
        "metadata" to JsonValue.of("gtdStatus" to status, "leadParentId" to lead, "personalRun" to (if (run) JsonValue.of("id" to "r") else null),
            "threadGroup" to (if (group != null) JsonValue.of("id" to group, "name" to group) else null)),
    ))!!

    private val projects = (1..3).mapNotNull { Workspace.from(JsonValue.of("id" to "w$it", "name" to "P$it", "path" to "/p/$it")) }

    private fun shape(
        threads: List<ChatThread>, layout: ThreadsLayout = ThreadsLayout.Recents, query: String = "", waiting: Set<String> = emptySet(),
        unseen: Set<String> = emptySet(), loaded: Boolean = true, hub: Set<String> = emptySet(),
    ) = ListShape.of(
        ListShape.Live(threads, loaded, projects, emptyList(), waiting, unseen.associateWith { at(26) }, emptySet(), emptySet(), emptySet(), emptySet()),
        ListShape.Pick("mac", 0, query, layout, null, emptyMap(), false, emptySet(), emptyList(), emptyMap(), ProjectThreadSort.entries.first(), null,
            ChatSort.entries.first(), hubIds = hub),
    )

    private fun look(
        collapsed: Set<String> = emptySet(), revealed: Set<String> = emptySet(), filters: Map<String, Int> = emptyMap(), openId: String? = null, online: Boolean = true,
    ) = ChatLines.Look(collapsed, revealed, filters, openId, online, today, zone)

    private fun lines(s: ListShape, l: ChatLines.Look = look(), folded: (ThreadGrouping.NestedThread) -> Boolean = { false }) = ChatLines.of(s, l, folded)

    /** A line in a word: a chat's id, a label in brackets, the foot after "/". */
    private fun words(l: List<ChatLine>) = l.map {
        when (it) {
            is ChatLine.Chat -> "  ".repeat(it.depth) + it.thread.id
            is ChatLine.Threads -> "<${it.group.name} ${it.count}${if (it.collapsed) " folded" else ""}>"
            is ChatLine.Day -> "[${it.date.dayOfMonth}]"
            is ChatLine.Pinned -> "[pinned]"
            is ChatLine.Group -> "[${it.id}]"
            is ChatLine.SmartBanner -> "!${it.kind}"
            is ChatLine.More -> if (it.revealed) "less" else "+${it.hidden}"
            is ChatLine.FilterEmpty -> "none"
            is ChatLine.Skeleton -> "..."
            is ChatLine.Empty -> "empty ${it.why}"
            is ChatLine.Foot -> "/${it.what}${it.count?.let { n -> " $n" } ?: ""}"
        }
    }

    private fun chats(l: List<ChatLine>) = words(l.filterNot { it is ChatLine.Foot })

    @Test fun recentsStandByDay() {
        val l = lines(shape(listOf(chat("a"), chat("b", at(26, 7)), chat("c", at(25, 23, 59)), chat("d", at(20)), chat("e", at(25, 0)))))
        assertEquals(listOf("[26]", "a", "b", "[25]", "c", "e", "[20]", "d", "/Trash"), words(l))
        assertEquals("only the list's first label is close to the titles", listOf(true, false, false), l.filterIsInstance<ChatLine.Label>().map { it.first })
        assertTrue("the label says the day, a row no time", l.filterIsInstance<ChatLine.Chat>().all { it.tail == ChatLine.Tail.None })
    }

    @Test fun aLeadsChatsStayUnderItWhateverTheirDay() {
        val threads = listOf(chat("lead"), chat("kid", at(20), lead = "lead"), chat("b", at(25)))
        assertEquals(listOf("[26]", "lead", "  kid", "[25]", "b"), chats(lines(shape(threads))))
        val folded = lines(shape(threads)) { it.thread.id == "lead" }
        assertEquals(listOf("[26]", "lead", "[25]", "b"), chats(folded))
        assertEquals("what waits for you shows through the fold", listOf("[26]", "lead", "  kid", "[25]", "b"),
            chats(lines(shape(threads, waiting = setOf("kid"))) { it.thread.id == "lead" }))
        assertEquals("and so does the chat that is open", listOf("[26]", "lead", "  kid", "[25]", "b"),
            chats(lines(shape(threads), look(openId = "kid")) { it.thread.id == "lead" }))
    }

    @Test fun aThreadGroupStandsInOnePiece() {
        val threads = listOf(chat("a"), chat("g1", at(25), group = "G"), chat("g2", at(20), group = "G"), chat("b", at(24)))
        assertEquals(listOf("[26]", "a", "[25]", "<G 2>", "  g1", "  g2", "[24]", "b"), chats(lines(shape(threads))))
        assertEquals(listOf("[26]", "a", "[25]", "<G 2 folded>", "[24]", "b"),
            chats(lines(shape(threads), look(collapsed = setOf(threadGroupKey("G"))))))
    }

    @Test fun projectsShowTheRecentFiveAndNeverHideWhatWaits() {
        val threads = (1..9).map { chat("t$it", at(26, 20 - it), project = "w1") } + chat("loose", at(26, 1))
        val s = shape(threads, ThreadsLayout.Projects)
        val l = lines(s)
        assertEquals(listOf("[w1]", "t1", "t2", "t3", "t4", "t5", "+4"), chats(l).take(7))
        assertTrue(l.filterIsInstance<ChatLine.Chat>().all { it.tail == ChatLine.Tail.Time })
        assertEquals(listOf("/NewProject", "/Trash"), words(l).takeLast(2))
        assertEquals("less", chats(lines(s, look(revealed = setOf("w1"))))[10])
        assertTrue("t8" in chats(lines(shape(threads, ThreadsLayout.Projects, waiting = setOf("t8")))))
        assertEquals("a phone offline can't make a project", listOf("/Trash"), words(lines(s, look(online = false))).takeLast(1))
        assertFalse("/NewProject" in words(lines(s, look(online = false))))
    }

    @Test fun aFoldedProjectSaysWhatItHoldsForYou() {
        val threads = listOf(chat("a", project = "w1"), chat("b", project = "w1"), chat("c", project = "w2"))
        val fold = look(collapsed = setOf("w1"))
        fun group(s: ListShape, l: ChatLines.Look = fold) = lines(s, l).filterIsInstance<ChatLine.Group>().first { it.id == "w1" }
        val quiet = group(shape(threads, ThreadsLayout.Projects))
        assertEquals(2 to true, quiet.count to quiet.collapsed)
        assertNull(quiet.news)
        assertEquals(FaceMark.Unread, group(shape(threads, ThreadsLayout.Projects, unseen = setOf("b"))).news)
        assertEquals("a question comes first", FaceMark.Waiting, group(shape(threads, ThreadsLayout.Projects, waiting = setOf("a"), unseen = setOf("b"))).news)
        assertNull("open, its rows say it", group(shape(threads, ThreadsLayout.Projects, unseen = setOf("b")), look()).news)
        assertFalse(group(shape(threads, ThreadsLayout.Projects)).allFolded)
    }

    @Test fun aFilterKeepsTheOpenChatAndSaysWhenItHidesAll() {
        val threads = listOf(chat("a", project = "w1"), chat("b", project = "w1"))
        val filters = mapOf("w1" to ProjectChatFilter.WAITING)
        assertEquals(listOf("[w1]", "none"), chats(lines(shape(threads, ThreadsLayout.Projects), look(filters = filters))))
        assertEquals(listOf("[w1]", "b"), chats(lines(shape(threads, ThreadsLayout.Projects), look(filters = filters, openId = "b"))))
        assertEquals(listOf("[w1]", "a"), chats(lines(shape(threads, ThreadsLayout.Projects, waiting = setOf("a")), look(filters = filters))))
    }

    @Test fun projectsWithNoProjectReadAsRecents() =
        assertEquals(listOf("[26]", "a", "[25]", "b"), chats(lines(shape(listOf(chat("a"), chat("b", at(25))), ThreadsLayout.Projects))))

    @Test fun pinnedChatsLeadTheProjects() {
        val l = lines(shape(listOf(chat("a", project = "w1"), chat("p", project = "w1", pin = 1)), ThreadsLayout.Projects))
        assertEquals(listOf("[pinned]", "p"), chats(l).take(2))
        assertEquals("one label first, and every line a key of its own", l.size, l.map { it.key }.toSet().size)
    }

    @Test fun gtdFoldsByStatus() {
        val threads = listOf(chat("a"), chat("t", status = "todo"), chat("d", status = "done"))
        val s = shape(threads, ThreadsLayout.Gtd)
        val open = lines(s)
        val first = open.filterIsInstance<ChatLine.Group>().first()
        assertTrue(first.id.startsWith("gtd:"))
        val folded = lines(s, look(collapsed = setOf(first.id)))
        assertEquals(open.size - first.count, folded.size)
    }

    @Test fun aSearchIgnoresFoldsAndNamesTheProject() {
        val threads = listOf(chat("lead", project = "w1"), chat("kid", project = "w1", lead = "lead"), chat("run", run = true))
        val l = lines(shape(threads, query = "chat")) { true }
        assertEquals(listOf("lead", "kid", "run"), l.filterIsInstance<ChatLine.Chat>().map { it.thread.id })
        assertEquals(listOf("P1", "P1", null), l.filterIsInstance<ChatLine.Chat>().map { it.project })
        assertFalse("no way to the deleted ones under a search", l.any { it is ChatLine.Foot })
    }

    @Test fun anEmptyListSaysWhy() {
        assertEquals(List(ChatLines.SKELETONS) { "..." }, words(lines(shape(emptyList(), loaded = false))))
        assertEquals(listOf("empty None"), chats(lines(shape(emptyList()))))
        assertEquals(listOf("empty Search"), chats(lines(shape(listOf(chat("a")), query = "zzz"))))
        assertEquals("only bots' chats so far", listOf("empty Filter"), chats(lines(shape(listOf(chat("dm")), hub = setOf("dm")))))
    }

    @Test fun theFootListsWhatIsThere() {
        val l = lines(shape(listOf(chat("a"), chat("old", status = "archived"), chat("run", run = true))))
        assertEquals(listOf("/Sessions 1", "/Archived 1", "/Trash"), words(l).takeLast(3))
        assertEquals(listOf(true, false, false), l.filterIsInstance<ChatLine.Foot>().map { it.first })
    }

    // MARK: Switching layouts

    @Test fun aSwitchWithTheFacesInViewMovesNothing() {
        val p = ListPlaces()
        assertEquals(0 to 40, p.next(ThreadsLayout.Recents, ThreadsLayout.Projects, 0 to 40, above = 1))
        assertEquals(0 to 40, p.next(ThreadsLayout.Projects, ThreadsLayout.Recents, 0 to 40, above = 1))
    }

    @Test fun eachLayoutComesBackToItsPlace() {
        val p = ListPlaces()
        assertEquals("never above its own titles", 1 to 0, p.next(ThreadsLayout.Recents, ThreadsLayout.Projects, 30 to 12, above = 1))
        p.scrolled()
        assertEquals(30 to 12, p.next(ThreadsLayout.Projects, ThreadsLayout.Recents, 9 to 3, above = 1))
        assertEquals(9 to 3, p.next(ThreadsLayout.Recents, ThreadsLayout.Projects, 30 to 12, above = 1))
    }

    /** GTD with three chats can't scroll that far: the faces are back in
     *  view, though nobody scrolled up to them. */
    @Test fun aShortLayoutBetweenDoesNotLoseThePlace() {
        val p = ListPlaces()
        p.next(ThreadsLayout.Recents, ThreadsLayout.Gtd, 30 to 12, above = 1)
        assertEquals(30 to 12, p.next(ThreadsLayout.Gtd, ThreadsLayout.Recents, 0 to 20, above = 1))
    }

    @Test fun aSidebarsListHasNothingAboveIt() {
        val p = ListPlaces()
        assertEquals(0 to 0, p.next(ThreadsLayout.Recents, ThreadsLayout.Gtd, 0 to 5, above = 0))
        p.scrolled()
        assertEquals(0 to 5, p.next(ThreadsLayout.Gtd, ThreadsLayout.Recents, 7 to 0, above = 0))
    }

    // MARK: The working sign

    @Test fun theWorkingDotsNeverGoOut() {
        for (i in 0 until 9) for (h in 0..80) {
            val a = gridAlpha(i, h / 10f)
            assertTrue("$i at $h: $a", a in 0.28f..1f)
        }
    }
}

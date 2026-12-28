package me.yetone.alma.threads

import androidx.compose.foundation.MutatePriority
import androidx.compose.foundation.gestures.ScrollScope
import androidx.compose.foundation.gestures.ScrollableState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.currentTime
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ThreadLabel
import me.yetone.alma.chat.Workspace
import me.yetone.alma.design.ListHand
import me.yetone.alma.networking.ProjectThreadSort
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.time.Instant
import kotlin.coroutines.EmptyCoroutineContext

/** What the list shows, worked out off the main thread and handed over a
 *  few times a second at most (postmortem/414). */
@OptIn(ExperimentalCoroutinesApi::class)
class ListShapeTest {
    private val start = Instant.ofEpochSecond(1_800_000_000)

    private fun chat(
        id: String, title: String = "Chat $id", project: String? = null, status: String? = null, lead: String? = null,
        favorite: Boolean = false, pin: Int? = null, run: Boolean = false, generating: Boolean = false, labels: List<String> = emptyList(), age: Long = 0,
    ) = ChatThread.from(JsonValue.of(
        "id" to id, "title" to title, "workspaceId" to project, "isFavorited" to favorite, "isGenerating" to generating, "sidebarPinSlot" to pin,
        "createdAt" to start.minusSeconds(age).toString(), "updatedAt" to start.minusSeconds(age).toString(),
        "metadata" to JsonValue.of("gtdStatus" to status, "leadParentId" to lead, "personalRun" to (if (run) JsonValue.of("id" to "r") else null), "labelIds" to labels),
    ))!!

    private val projects = (0 until 5).mapNotNull { Workspace.from(JsonValue.of("id" to "w$it", "name" to "Project $it", "path" to "/p/$it")) }

    private fun live(
        threads: List<ChatThread>, loaded: Boolean = true, waiting: Set<String> = emptySet(), unseen: Map<String, Instant> = emptyMap(),
        labels: List<ThreadLabel> = emptyList(), subagents: Set<String> = emptySet(), kids: Set<String> = emptySet(), leads: Set<String> = emptySet(),
    ) = ListShape.Live(threads, loaded, projects, labels, waiting, unseen, subagents, emptySet(), leads, kids)

    private fun pick(
        layout: ThreadsLayout = ThreadsLayout.Recents, query: String = "", hidden: String? = null, favorites: Map<String, Boolean> = emptyMap(),
        leadUnread: Boolean = false, scope: Set<String> = emptySet(), edits: Int = 0,
    ) = ListShape.Pick(
        "mac", edits, query, layout, hidden, favorites, leadUnread, scope, listOf("w3", "w1"), emptyMap(), ProjectThreadSort.entries.first(), null, ChatSort.entries.first(),
    )

    private fun ids(l: List<ChatThread>) = l.map { it.id }

    /** A bot's chat and a room stand on top of the list, never in it too. */
    @Test fun botsAndRoomsOnTopLeaveTheList() {
        val l = live(listOf(chat("a"), chat("dm"), chat("room"), chat("b")))
        assertEquals(listOf("a", "b"), ids(ListShape.of(l, pick().copy(hubIds = setOf("dm", "room"))).filtered))
        assertEquals(4, ListShape.of(l, pick()).filtered.size)
    }

    /** Swiped away, Undo still on offer: nowhere on the page, in no count, found by no search. */
    @Test fun aChatJustDeletedIsNowhere() {
        val l = live(listOf(chat("a"), chat("b"), chat("old", status = "archived"), chat("new")), unseen = mapOf("new" to start))
        val s = ListShape.of(l, pick().copy(gone = setOf("a", "old", "new")))
        assertEquals(listOf("b"), ids(s.filtered))
        assertEquals(0, s.archivedCount)
        assertEquals(emptySet<String>(), s.unreadIds)
        assertEquals(emptyList<String>(), ids(ListShape.of(l, pick(query = "Chat a").copy(gone = setOf("a"))).filtered))
        assertEquals("Undo puts it back", listOf("a", "b", "new"), ids(ListShape.of(l, pick()).filtered))
    }

    @Test fun theListLeavesOutWhatHasItsOwnPlace() {
        val threads = listOf(
            chat("home"), chat("a", project = "w1"), chat("old", status = "archived"), chat("run", run = true),
            chat("kept", run = true, favorite = true), chat("asks"), chat("new"), chat("kid", lead = "a"), chat("pinned", pin = 1),
            chat("again", generating = true),
        )
        val seen = mapOf("new" to start, "kid" to start, "again" to start)
        val s = ListShape.of(live(threads, waiting = setOf("asks"), unseen = seen), pick(hidden = "home"))
        assertEquals("a Lead's chat is not unread, nor one at work again", setOf("new"), s.unreadIds)
        assertEquals(1, s.archivedCount)
        assertEquals("a kept run is on the list", 1, s.backgroundCount)
        assertEquals("what waits and what is new stay where they are", setOf("a", "kept", "asks", "new", "kid", "pinned", "again"), ids(s.filtered).toSet())
        assertEquals(listOf("pinned"), ids(s.pinned))
        assertEquals("pinned leads what is read ahead", "pinned", s.warmIds.first())
        assertEquals("asked for, it is unread too", setOf("new", "kid"),
            ListShape.of(live(threads, waiting = setOf("asks"), unseen = seen), pick(leadUnread = true)).unreadIds)
    }

    /** A bot's chat is off the list, and its last message still orders its face. */
    @Test fun aHubChatSaysWhenItSpoke() {
        val l = live(listOf(chat("a"), chat("dm", age = 60), chat("room")))
        assertEquals(mapOf("dm" to start.minusSeconds(60), "room" to start), ListShape.of(l, pick().copy(hubIds = setOf("dm", "room", "gone"))).spoke)
    }

    @Test fun aSearchFindsEverythingByNameOrProject() {
        val threads = listOf(chat("a", "Fix the parser", project = "w1"), chat("b", "Parser notes", status = "archived"), chat("c", "Else", run = true, project = "w2"))
        val byName = ListShape.of(live(threads, waiting = setOf("a"), unseen = mapOf("b" to start)), pick(query = " parser "))
        assertEquals(listOf("a", "b"), ids(byName.filtered))
        assertEquals("nothing stands on top of a search", 0, byName.pinned.size + byName.backgroundCount + byName.archivedCount)
        assertEquals(listOf("c"), ids(ListShape.of(live(threads), pick(query = "project 2")).filtered))
    }

    // Worked out ahead of the frame that needs it (postmortem/673).

    private fun shown(l: ListShape.Live, p: ListShape.Pick) = ListShapes().also { it.show(ListShape.of(l, p)) }
    private fun never(): ListShape.Live = throw AssertionError("worked out in the frame")

    @Test fun aLayoutUnderAFingerIsThereForItsTap() {
        val l = live(listOf(chat("a", project = "w1"), chat("b", status = "done")))
        val s = shown(l, pick())
        s.ready(ThreadsLayout.Projects)
        val p = pick(layout = ThreadsLayout.Projects)
        val made = s.start(p, ::never)
        assertEquals(p, made.pick)
        assertEquals(ListShape.of(l, p).groups.map { it.id to ids(it.threads) }, made.groups.map { it.id to ids(it.threads) })
        s.show(made)
        // The finger went elsewhere, or something else changed with it: in place.
        s.ready(ThreadsLayout.Gtd)
        var asked = 0
        assertEquals(1, s.start(pick(layout = ThreadsLayout.Gtd, edits = 1)) { asked++; l }.pick.edits)
        assertEquals(1, asked)
    }

    @Test fun aLayoutMadeReadyFromAnOlderListIsNotUsed() {
        val s = shown(live(listOf(chat("a"))), pick())
        s.ready(ThreadsLayout.Gtd)
        val newer = live(listOf(chat("a"), chat("b")))
        s.show(ListShape.of(newer, pick()))
        assertEquals(listOf("a", "b"), ids(s.start(pick(layout = ThreadsLayout.Gtd)) { newer }.filtered))
    }

    @Test fun wordsTypedKeepTheRowsUntilTheirOwnAreFound() {
        val l = live(listOf(chat("a"), chat("b")))
        val s = shown(l, pick())
        val was = s.last!!
        assertTrue(was === s.start(pick(query = "a"), ::never))
        // Taken away again: the other way round.
        s.show(ListShape.of(l, pick(query = "a")))
        assertEquals("a", s.start(pick(), ::never).pick.query)
        // A chat deleted while words are there leaves in that frame.
        assertEquals(1, s.start(pick(query = "a", edits = 1)) { l }.pick.edits)
        // Another computer's chats are never shown for this one.
        assertEquals("else", s.start(pick(query = "b").copy(pairingId = "else")) { l }.pick.pairingId)
    }

    @Test fun aPageOpensWithTheListItWasLeftWithButNoSearch() {
        val l = live(listOf(chat("a")))
        val s = shown(l, pick())
        val was = s.last!!
        assertTrue(was === s.open().start(pick(), ::never))
        s.show(ListShape.of(l, pick(query = "zzz")))
        assertEquals(listOf("a"), ids(s.open().start(pick()) { l }.filtered))
    }

    @Test fun projectsAndStatusesAreThoseOfTheGroupingItself() {
        val threads = (0 until 60).map { i ->
            chat("t$i", project = if (i % 4 == 0) null else "w${i % 5}", status = listOf(null, "todo", "archived", "done")[i % 4], favorite = i % 9 == 0,
                lead = if (i % 10 == 7) "t${i - 1}" else null, labels = if (i % 6 == 0) listOf("l1") else emptyList(), age = i * 60L)
        }
        val labels = listOf(ThreadLabel("l1", "Label", "#fff", 0))
        val stars = mapOf("t1" to true, "t9" to false)
        fun starred(t: ChatThread) = stars[t.id] ?: t.isFavorited

        val p = pick(ThreadsLayout.Projects, favorites = stars)
        val s = ListShape.of(live(threads, labels = labels), p)
        val on = threads.filter { !it.isArchived }
        assertEquals(ids(on), ids(s.filtered))
        assertEquals(ThreadGrouping.groups(on, projects, p.projectOrder, p.threadOrder, p.threadSort, null, ::starred), s.groups)
        assertEquals(s.groups.associate { it.id to ThreadGrouping.nested(it.threads) }, s.nestedGroups)
        assertEquals("only the projects picked", listOf("w1"), ListShape.of(live(threads), pick(ThreadsLayout.Projects, scope = setOf("w1"))).groups.map { it.id })
        assertTrue("a layout not shown is not worked out", s.gtd.isEmpty() && s.nestedGtd.isEmpty())

        val g = ListShape.of(live(threads, labels = labels, leads = setOf("t6")), pick(ThreadsLayout.Gtd, favorites = stars))
        assertEquals("GTD lists the archived ones itself", 60 to 0, g.filtered.size to g.archivedCount)
        assertEquals(ThreadGrouping.gtdSections(threads, labels, setOf("t6"), emptySet(), ChatSort.entries.first(), ::starred), g.gtd)
        assertTrue(g.groups.isEmpty())
    }

    // MARK: When it is shown

    private class Page(scope: TestScope, private val s: TestScope = scope) {
        /** Below 0: nothing there yet. */
        var live by mutableStateOf(0)
        var shown = 0
        val at = mutableListOf<Pair<Long, Int>>()
        val pace = ListPace { s.currentTime }

        init {
            s.backgroundScope.launch {
                pace.follow({ live }, { shown }, { a, b -> (a < 0) != (b < 0) }, EmptyCoroutineContext, { it }) { shown = it; at += s.currentTime to it }
            }
            s.backgroundScope.launch { pace.hand.watch() }
            s.runCurrent()
        }

        fun set(n: Int) { live = n; settle() }
        fun cover(on: Boolean) { pace.cover(on); settle() }
        fun after(ms: Long) { s.advanceTimeBy(ms); settle() }
        fun settle() { Snapshot.sendApplyNotifications(); s.runCurrent() }
    }

    @Test fun theFirstChangeShowsAtOnceAndTheRestGather() = runTest {
        val p = Page(this)
        p.after(1_000)
        p.set(1)
        assertEquals(listOf(1_000L to 1), p.at)
        repeat(10) { p.after(20); p.set(2 + it) }
        assertEquals("ten changes in 200 ms wait", 1, p.at.size)
        p.after(60)
        assertEquals("then show as one, the last of them", listOf(1_000L to 1, 1_250L to 11), p.at)
        p.after(5_000)
        assertEquals("nothing changed, nothing is done", 2, p.at.size)
    }

    @Test fun underAPageItIsBroughtUpToDateEveryTwoSeconds() = runTest {
        val p = Page(this)
        p.after(1_000)
        p.cover(true)
        for (i in 1..120) { p.after(83); p.set(i) }
        assertTrue("ten seconds of changes: ${p.at}", p.at.size in 4..6)
        assertTrue("none during the page's slide", p.at.first().first >= 1_000 + ListPace.SLIDE_MS)
    }

    @Test fun backOnTheListItCatchesUpAfterTheSlide() = runTest {
        val p = Page(this)
        p.after(1_000)
        p.cover(true)
        p.after(600); p.set(1)
        p.after(100); p.set(2)
        assertEquals(1, p.shown)
        p.after(100)
        val back = testScheduler.currentTime
        p.cover(false)
        p.after(ListPace.SLIDE_MS - 10)
        assertEquals("the slide keeps its frames", 1, p.shown)
        p.after(20)
        assertEquals("not the two seconds it had left", 2, p.shown)
        assertTrue(p.at.last().first - back <= ListPace.SLIDE_MS + 10)
    }

    @Test fun noRowMovesWhileTheListScrolls() = runTest {
        val p = Page(this)
        val list = Scrolled().also { p.pace.hand.list = it }
        p.after(1_000)
        list.moving = true; p.settle()
        for (i in 1..60) { p.after(100); p.set(i) }
        assertEquals("nothing while it scrolls, however long", 0, p.at.size)
        list.moving = false; p.settle()
        p.after(ListHand.BEAT_MS - 50)
        assertEquals("the reader aims now", 0, p.at.size)
        p.after(60)
        assertEquals("all of it once left alone", listOf(7_000L + ListHand.BEAT_MS to 60), p.at)

        list.moving = true; p.settle()
        p.set(-1)
        assertEquals("another computer's list doesn't wait for it", -1, p.shown)
    }

    @Test fun noRowMovesUnderARestingFinger() = runTest {
        val p = Page(this)
        val hand = p.pace.hand
        p.after(1_000)
        hand.land(); p.settle()
        p.set(1)
        p.after(5_000)
        assertEquals("nothing under the thumb", 0, p.at.size)
        hand.lift(tap = true); p.settle()
        assertEquals("at once after a tap", listOf(6_000L to 1), p.at)

        p.after(1_000)
        hand.land(); p.settle()
        p.set(2)
        hand.lift(tap = false); p.settle()
        p.after(500)
        assertEquals("a swipe, or a touch taken away", 1, p.at.size)
        p.after(400)
        assertEquals(2, p.shown)
    }

    /** Stops the list, then picks a row: two touches, one hold. */
    @Test fun theTapThatStopsTheListPicksNothingYet() = runTest {
        val p = Page(this)
        val hand = p.pace.hand
        val list = Scrolled().also { hand.list = it }
        p.after(1_000)
        list.moving = true; p.settle()
        p.set(1)
        hand.land(); p.settle()
        list.moving = false; p.settle()
        hand.lift(tap = true); p.settle()
        p.after(400)
        assertEquals("moved as the reader aimed", 0, p.at.size)
        hand.land(); p.settle()
        p.after(2_000)
        assertEquals(0, p.at.size)
        hand.lift(tap = true); p.settle()
        assertEquals(1, p.shown)
    }

    /** A finger that comes down while the change is worked out. */
    @Test fun aFingerLandingMeanwhileKeepsTheOldOrder() = runTest {
        val pace = ListPace { currentTime }
        var live by mutableStateOf(0)
        var shown = 0
        var lands = true
        backgroundScope.launch {
            pace.follow({ live }, { shown }, { _, _ -> false }, EmptyCoroutineContext, { if (lands) pace.hand.land(); it }) { shown = it }
        }
        fun settle() { Snapshot.sendApplyNotifications(); runCurrent() }
        advanceTimeBy(1_000); settle()
        live = 1; settle()
        advanceTimeBy(1_000); settle()
        assertEquals(0, shown)
        lands = false
        pace.hand.lift(tap = true); settle()
        assertEquals(1, shown)
    }

    @Test fun aPageOverTheListLetsGoOfTheFinger() = runTest {
        val p = Page(this)
        p.after(1_000)
        p.pace.hand.land(); p.settle()
        p.set(1)
        p.cover(true)
        p.after(ListPace.SLIDE_MS + 10)
        assertEquals("held by a finger on another page", 1, p.shown)
    }

    private class Scrolled : ScrollableState {
        var moving by mutableStateOf(false)
        override val isScrollInProgress get() = moving
        override fun dispatchRawDelta(delta: Float) = 0f
        override suspend fun scroll(scrollPriority: MutatePriority, block: suspend ScrollScope.() -> Unit) {}
    }

    @Test fun aListThatComesOrGoesWaitsForNothing() = runTest {
        val p = Page(this)
        p.after(1_000)
        p.cover(true)
        p.set(-1)
        assertEquals("another computer's: during the slide too", listOf(1_000L to -1), p.at)
        p.after(30); p.set(5)
        assertEquals("and in the two seconds after a change", listOf(1_000L to -1, 1_030L to 5), p.at)
    }

    /** The page itself reads the shape. A read of `app.threads` there runs
     *  all of it again for each message in any chat. */
    @Test fun thePageNeverReadsTheChatsItself() {
        val src = File("src/main/java/me/yetone/alma/threads/ThreadsView.kt").readText()
        val page = src.substringAfter("fun ThreadsView(app: AppModel) {").substringBefore("\n}\n")
        val reads = page.lines().filter { "app.threads" in it && !it.trim().startsWith("//") }
        assertEquals("only the Select bar, while selecting: $reads", 1, reads.size)
        assertTrue(reads.single().contains("it.id in picked"))
        val home = File("src/main/java/me/yetone/alma/personal/PersonalHomeView.kt").readText()
        assertTrue("home watches the list from an effect", "app.threads.map" !in home && "snapshotFlow { app.threads }" in home)
    }
}

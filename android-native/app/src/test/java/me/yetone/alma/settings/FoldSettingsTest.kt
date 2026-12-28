package me.yetone.alma.settings

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.chat.FoldChange
import me.yetone.alma.chat.FoldDefaults
import me.yetone.alma.chat.ToolExpand
import me.yetone.alma.networking.AppSettings
import me.yetone.alma.support.JsonValue
import kotlinx.coroutines.CoroutineScope
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Settings → Tool calls and Fold thinking: what is read from the computer,
 *  what goes back, and what a chat starts with. */
class FoldSettingsTest {
    private fun settings(json: String) = AppSettings.from(JsonValue.parse(json))

    @Test
    fun readFromTheComputersSettings() {
        assertEquals("no settings yet", ToolExpand.Auto, AppSettings.from(null).toolCardDefaultExpand)
        assertEquals("missing", ToolExpand.Auto, settings("""{"ui":{},"chat":{}}""").toolCardDefaultExpand)
        assertEquals("one this app doesn't know", ToolExpand.Auto, settings("""{"ui":{"toolCardDefaultExpand":"sometimes"}}""").toolCardDefaultExpand)
        for (v in ToolExpand.entries) {
            assertEquals(v, settings("""{"ui":{"toolCardDefaultExpand":"${v.wire}"}}""").toolCardDefaultExpand)
        }
        val s = settings("""{"ui":{"toolCardDefaultExpand":"never"},"chat":{"autoCollapseReasoning":true}}""")
        assertEquals(FoldDefaults(ToolExpand.Never, foldThinking = true), FoldDefaults.of(s))
        assertEquals(FoldDefaults(), FoldDefaults.of(null))
    }

    /** The one key: the computer merges it in, and a second one would undo
     *  what another window set meanwhile. */
    @Test
    fun onlyTheChangedKeyIsSent() {
        assertEquals(JsonValue.parse("""{"ui":{"toolCardDefaultExpand":"always"}}"""), FoldChange(tools = ToolExpand.Always).body())
        assertEquals(JsonValue.parse("""{"chat":{"autoCollapseReasoning":true}}"""), FoldChange(foldThinking = true).body())
        assertEquals(JsonValue.parse("""{"chat":{"autoCollapseReasoning":false}}"""), FoldChange(foldThinking = false).body())
    }

    /** One of Alma's own segments. */
    @Test
    fun whatASegmentStartsAs() {
        val auto = FoldDefaults()
        assertTrue(auto.opens(thinkingOnly = false, live = true))
        assertFalse(auto.opens(thinkingOnly = false, live = false))
        val folded = FoldDefaults(foldThinking = true)
        assertFalse("as today: the running turn folds, tools and all", folded.opens(thinkingOnly = false, live = true))
        assertFalse(folded.opens(thinkingOnly = true, live = true))
        for (live in listOf(true, false)) {
            assertTrue(FoldDefaults(ToolExpand.Always).opens(thinkingOnly = false, live = live))
            assertTrue(FoldDefaults(ToolExpand.Always, foldThinking = true).opens(thinkingOnly = false, live = live))
            assertFalse(FoldDefaults(ToolExpand.Never).opens(thinkingOnly = false, live = live))
        }
        // No tool call in it: only Fold thinking is about it.
        assertTrue(FoldDefaults(ToolExpand.Never).opens(thinkingOnly = true, live = true))
        assertFalse(FoldDefaults(ToolExpand.Always).opens(thinkingOnly = true, live = false))
        assertFalse(FoldDefaults(ToolExpand.Always, foldThinking = true).opens(thinkingOnly = true, live = true))
    }

    // MARK: saving

    /** A computer whose answers wait to be let go. */
    private inner class Rig(var now: AppSettings = AppSettings.from(null)) {
        val sent = mutableListOf<FoldChange>()
        val answers = mutableListOf<CompletableDeferred<AppSettings>>()
        val failures = mutableListOf<String?>()
        var refreshed = 0
        var here = true
        val saver = FoldSettingsSaver(
            CoroutineScope(Dispatchers.Unconfined), { now }, { now = it },
            save = { c -> sent += c; CompletableDeferred<AppSettings>().also { answers += it }.await() },
            current = { here }, adopt = { now = it }, failed = { failures += it.message }, refresh = { refreshed++ },
        )
        fun takes(i: Int, json: String) = answers[i].complete(settings(json))
        fun refuses(i: Int, why: String) = answers[i].completeExceptionally(IllegalStateException(why))
    }

    @Test
    fun aChangeShowsAtOnceAndIsSaved() = runBlocking {
        val r = Rig()
        r.saver.set(FoldChange(tools = ToolExpand.Never))
        assertEquals(ToolExpand.Never, r.now.toolCardDefaultExpand)
        assertEquals(listOf(FoldChange(tools = ToolExpand.Never)), r.sent)
        r.takes(0, """{"ui":{"toolCardDefaultExpand":"never"},"chat":{"autoCollapseReasoning":true}}""")
        assertEquals(ToolExpand.Never, r.now.toolCardDefaultExpand)
        assertTrue("the answer is the computer's word on the rest", r.now.autoCollapseReasoning)
        assertEquals(emptyList<String?>(), r.failures)
        assertEquals(0, r.refreshed)
    }

    @Test
    fun aChangeTheComputerDidntTakeGoesBackAndSaysWhy() = runBlocking {
        val r = Rig(settings("""{"ui":{"toolCardDefaultExpand":"always"}}"""))
        r.saver.set(FoldChange(tools = ToolExpand.Never))
        r.refuses(0, "The disk is full")
        assertEquals(ToolExpand.Always, r.now.toolCardDefaultExpand)
        assertEquals(listOf<String?>("The disk is full"), r.failures)
        assertEquals(1, r.refreshed)
    }

    /** Two in a row: the first one's answer still has the second's old value. */
    @Test
    fun onlyTheLastAnswerIsRead() = runBlocking {
        val r = Rig()
        r.saver.set(FoldChange(tools = ToolExpand.Never))
        r.saver.set(FoldChange(foldThinking = true))
        assertEquals("one after the other", 1, r.sent.size)
        r.takes(0, """{"ui":{"toolCardDefaultExpand":"never"}}""")
        assertTrue("the second one stays on screen", r.now.autoCollapseReasoning)
        assertEquals(2, r.sent.size)
        r.refuses(1, "gone")
        assertFalse(r.now.autoCollapseReasoning)
        assertEquals("the first one was saved", ToolExpand.Never, r.now.toolCardDefaultExpand)
    }

    /** The same key again: the first one's failure doesn't undo the second. */
    @Test
    fun aNewerChangeOfTheSameKeyStays() = runBlocking {
        val r = Rig()
        r.saver.set(FoldChange(tools = ToolExpand.Never))
        r.saver.set(FoldChange(tools = ToolExpand.Always))
        r.refuses(0, "gone")
        assertEquals(ToolExpand.Always, r.now.toolCardDefaultExpand)
        r.refuses(1, "gone")
        assertEquals("back to what the computer has, not to the one that failed", ToolExpand.Auto, r.now.toolCardDefaultExpand)
    }

    @Test
    fun anotherComputersSettingsAreLeftAlone() = runBlocking {
        val r = Rig()
        r.saver.set(FoldChange(tools = ToolExpand.Never))
        r.here = false
        r.now = settings("""{"ui":{"toolCardDefaultExpand":"always"}}""")
        r.refuses(0, "gone")
        assertEquals(ToolExpand.Always, r.now.toolCardDefaultExpand)
        assertEquals(emptyList<String?>(), r.failures)
    }
}

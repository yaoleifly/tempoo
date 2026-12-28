package me.yetone.alma.chat

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.setMain
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** The block cutting matches src/lib/liveTranslateChunks.ts on the shared
 *  golden file: the computer caches translations by block text, so a block
 *  cut differently here would be paid for twice. */
class LiveTranslateTest {
    @Test
    fun goldenBlocks() {
        val file = generateSequence(File("").absoluteFile) { it.parentFile }
            .map { File(it, "shared/lib/__fixtures__/live-translate-chunks.json") }
            .first { it.exists() }
        val cases = JsonValue.parse(file.readText())!!.array!!
        assertTrue(cases.size > 10)
        for (c in cases) {
            val name = c["name"]?.string ?: "?"
            val got = LiveChunks.blocks(c["source"]!!.string!!, c["streaming"]?.bool ?: false)
            val want = c["blocks"]!!.array!!
            assertEquals("$name: ${got.map { it.text }}", want.size, got.size)
            for ((g, w) in got.zip(want)) {
                assertEquals(name, w["text"]?.string, g.text)
                assertEquals(name, w["done"]?.bool, g.done)
                assertEquals(name, w["translate"]?.bool, g.translate)
            }
        }
    }

    @Test
    fun translationTakesEachBlocksPlace() {
        val text = "First line.\n\n- item one\n- item two"
        val blocks = LiveChunks.blocks(text, false)
        val got = mapOf("First line." to "第一行。", "- item two" to "- 第二项")
        assertEquals("第一行。\n\n- item one\n- 第二项", LiveCompose.replacing(text, blocks, got))
        assertEquals("第一行。\n\n- 第二项", LiveCompose.joined(blocks, got))
    }

    @Test
    fun skippedBlocksAreNeverAskedAgainAndShowNoLine() {
        val text = "Fixed the flicker in the sidebar.\n\n我先确认了一下：只在流式输出结束时出现。\n\nAll tests pass now."
        val blocks = LiveChunks.blocks(text, false)
        val texts = blocks.filter { it.translate }.map { it.text }
        assertEquals(3, texts.size)
        val (none, failed) = LiveTranslator.take(
            texts,
            listOf("修好了侧边栏的闪烁。", null, null),
            listOf(false, true, false),
        )
        assertEquals(1, none)
        assertEquals(1, failed)
        // The Chinese block is in the skip set: never asked again, no translation.
        assertTrue(LiveTranslator.isSkipped(texts[1]))
        assertFalse(LiveTranslator.needsAsking(texts[1]))
        assertNull(LiveTranslator.got[texts[1]])
        // A failed one waits two minutes, then is asked again.
        assertFalse(LiveTranslator.needsAsking(texts[2]))
        assertTrue(LiveTranslator.needsAsking(texts[2], System.currentTimeMillis() + 121_000))
        // Bilingual: only the translated block has a line, no blank or placeholder for the skipped one.
        val got = texts.mapNotNull { t -> LiveTranslator.got[t]?.let { t to it } }.toMap()
        assertEquals("修好了侧边栏的闪烁。", LiveCompose.joined(blocks, got))
        // Translation: the skipped block stays as written.
        assertEquals(
            "修好了侧边栏的闪烁。\n\n我先确认了一下：只在流式输出结束时出现。\n\nAll tests pass now.",
            LiveCompose.replacing(text, blocks, got),
        )
    }

    /** A block is "translating" from want until its answer, a failure, or
     *  release; the original shimmers meanwhile (LiveProse). */
    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    /**
     * The thinking is drawn a paragraph at a time: cut that way, a text asks
     * for the same blocks as whole (the computer keeps translations by them).
     */
    @Test
    fun paragraphsAskForTheSameBlocks() {
        assertEquals(listOf("One.\nStill one.", " Two."), LiveChunks.paragraphs("One.\nStill one.\n\n\n Two.\n"))
        assertEquals(
            listOf("Look:\n```swift\na()\n\nb()\n```", "Done."),
            LiveChunks.paragraphs("Look:\n```swift\na()\n\nb()\n```\n\nDone."),
        )
        assertEquals(emptyList<String>(), LiveChunks.paragraphs("  \n\n"))
        val file = generateSequence(java.io.File("").absoluteFile) { it.parentFile }
            .map { java.io.File(it, "shared/lib/__fixtures__/live-translate-chunks.json") }.first { it.exists() }
        for (c in JsonValue.parse(file.readText())!!.array!!) {
            val source = c["source"]?.string ?: ""
            assertEquals(
                c["name"]?.string,
                LiveChunks.blocks(source, false).map { it.text },
                LiveChunks.paragraphs(source).flatMap { p -> LiveChunks.blocks(p, false).map { it.text } },
            )
        }
    }

    @Test
    fun translatingFromWantUntilAnswered() = runTest {
        Dispatchers.setMain(StandardTestDispatcher(testScheduler))
        val was = LiveTranslator.mode
        try {
            val server = HeldBackend()
            LiveTranslator.attach(server)
            LiveTranslator.mode = LiveMode.Bilingual
            val texts = listOf("Translating one, the answer.", "Translating two, a failure.", "Translating three, already Chinese.")
            texts.forEach { assertFalse(LiveTranslator.isTranslating(it)) }

            LiveTranslator.want(texts)
            texts.forEach { assertTrue("queued: $it", LiveTranslator.isTranslating(it)) }
            // The batch goes out and waits on the server: still translating.
            advanceTimeBy(300)
            runCurrent()
            assertEquals(1, server.asked)
            texts.forEach { assertTrue("in flight: $it", LiveTranslator.isTranslating(it)) }

            LiveTranslator.take(texts, listOf("翻译一。", null, null), listOf(false, false, true))
            texts.forEach { assertFalse("answered: $it", LiveTranslator.isTranslating(it)) }

            // A block that goes off screen before it is sent stops too.
            val gone = listOf("Translating four, scrolled away.")
            LiveTranslator.want(gone)
            assertTrue(LiveTranslator.isTranslating(gone[0]))
            LiveTranslator.release(gone)
            assertFalse(LiveTranslator.isTranslating(gone[0]))
        } finally {
            // Drops the batch still out, quietly (release would log it).
            LiveTranslator.attach(null)
            LiveTranslator.mode = was
            Dispatchers.resetMain()
        }
    }

    /**
     * A reply in English and Chinese, auto → 简体中文: only the English block
     * is asked for; the Chinese one is skipped before it is asked, so it never
     * shimmers as "translating" (it used to until the server's answer).
     */
    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    @Test
    fun mixedReplyAsksOnlyForTheForeignBlock() = runTest {
        Dispatchers.setMain(StandardTestDispatcher(testScheduler))
        val was = LiveTranslator.mode
        try {
            assertEquals("auto", LiveTranslator.source)
            assertEquals("zh-Hans", LiveTranslator.target)
            val server = HeldBackend()
            LiveTranslator.attach(server)
            LiveTranslator.mode = LiveMode.Bilingual
            val text = "Mixed: I traced the flicker to the reset broadcast in the sidebar.\n\n" +
                "混合：我先确认了一下，这个问题只在线程结束流式输出时出现。\n"
            val texts = LiveChunks.blocks(text, false).filter { it.done && it.translate }.map { it.text }
            assertEquals(2, texts.size)
            val (english, chinese) = texts

            LiveTranslator.want(texts)
            assertTrue(LiveTranslator.isTranslating(english))
            assertFalse(LiveTranslator.isTranslating(chinese))
            assertTrue(LiveTranslator.isSkipped(chinese))
            assertFalse(LiveTranslator.needsAsking(chinese))

            advanceTimeBy(300)
            runCurrent()
            assertEquals(1, server.asked)
            assertEquals(listOf(english), server.segments)
            assertTrue(LiveTranslator.isTranslating(english))
            assertFalse(LiveTranslator.isTranslating(chinese))
            assertNull(LiveTranslator.got[chinese])

            // Shown again (another view): still never asked.
            LiveTranslator.want(listOf(chinese))
            advanceTimeBy(300)
            runCurrent()
            assertEquals(1, server.asked)
            assertFalse(LiveTranslator.isTranslating(chinese))
        } finally {
            LiveTranslator.attach(null)
            LiveTranslator.mode = was
            Dispatchers.resetMain()
        }
    }

    /** A server that holds every request until the test is over. */
    private class HeldBackend : Backend {
        var asked = 0
        /** The blocks of every batch asked for, in order. */
        val segments = ArrayList<String>()
        override val displayName = "held"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (method == "POST") {
                asked++
                JsonValue.parse(body!!)?.get("segments")?.array?.mapNotNull { it.string }?.let { segments += it }
                awaitCancellation()
            }
            return HttpResponse(404, emptyMap(), ByteArray(0))
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw UnsupportedOperationException()
        override suspend fun socket(path: String) = throw UnsupportedOperationException()
        override suspend fun shutdown() {}
    }

    @Test
    fun sameLanguageTurnsItOff() {
        assertTrue(LiveLang.same("ja", "ja"))
        assertFalse(LiveLang.same("auto", "zh-Hans"))
        assertFalse(LiveLang.same("en", "zh-Hans"))
        assertFalse(LiveTranslator.active(LiveMode.Bilingual, "zh-Hans", "zh-Hans"))
        assertFalse(LiveTranslator.active(LiveMode.Translation, "en", "en"))
        assertFalse(LiveTranslator.active(LiveMode.Original, "en", "ja"))
        assertTrue(LiveTranslator.active(LiveMode.Bilingual, "auto", "zh-Hans"))
        assertTrue(LiveTranslator.active(LiveMode.Translation, "en", "ja"))
    }

    @Test
    fun requestCarriesTheLanguages() {
        val body = LiveTranslator.request(listOf("Hello there."), "en", "ja")
        assertEquals(listOf("Hello there."), body["segments"]?.array?.map { it.string })
        assertEquals("en", body["source"]?.string)
        assertEquals("ja", body["target"]?.string)
        assertEquals("auto", LiveTranslator.request(listOf("x"), "auto", "zh-Hans")["source"]?.string)
    }

    @Test
    fun languageLists() {
        assertEquals(listOf("auto", "en", "zh-Hans", "zh-Hant", "ja", "ko", "es", "fr", "de"), LiveLang.sources.map { it.code })
        assertEquals(setOf("zh-Hans", "zh-Hant", "ja", "ko", "en", "fr", "de", "es"), LiveLang.targets.map { it.code }.toSet())
        assertEquals("日本語", LiveLang.name("ja"))
    }

    @Test
    fun noModelIsSaid() {
        assertFalse(LiveModelInfo.from(JsonValue.parse("""{"model":"p1:x","from":"toolModel","label":"magpie:x"}""")).missing)
        assertTrue(LiveModelInfo.from(JsonValue.parse("""{"model":null}""")).missing)
        assertTrue(LiveModelInfo.from(null).missing)

        // The Chinese UI: the same keys, through the app's string table.
        val t = me.yetone.alma.support.L10n.Table().apply {
            for (f in listOf("zh-Hans.strings", "zh-Hans.android.strings")) load(File("src/main/assets/l10n/$f").readText())
        }
        assertEquals("没有可用的翻译模型：请先设置工具模型", t.lookup("No model to translate with: set a tool model"))
        assertEquals("源语言和目标语言相同，不会翻译", t.lookup("Source and target are the same language, so nothing is translated"))
    }

    /** The translate button under a block shows only for prose the computer would translate (LiveLangDetect.shouldTranslate). */
    @Test
    fun foreign() {
        assertTrue(LiveChunks.foreign("I traced the flicker to the cache.", "zh-Hans"))
        assertFalse(LiveChunks.foreign("我追到了闪烁的原因。", "zh-Hans"))
        assertFalse(LiveChunks.foreign("用 React 写一个 `useEffect(() => {})` 钩子，见 https://react.dev/reference", "zh-Hans"))
        assertTrue(LiveChunks.foreign("キャッシュを確認しました。", "zh-Hans"))
        assertFalse(LiveChunks.foreign("キャッシュを確認しました。", "ja"))
        assertTrue(LiveChunks.foreign("我追到了闪烁的原因。", "en"))
        assertTrue(LiveChunks.foreign("캐시를 확인했습니다.", "zh-Hant"))
        // French is another language than English: the computer translates it, so it gets the button.
        assertTrue(LiveChunks.foreign("J'ai vérifié le cache.", "en"))
        // With a source set, only prose in it.
        assertFalse(LiveChunks.foreign("キャッシュを確認しました。", "zh-Hans", "en"))
        assertTrue(LiveChunks.foreign("I traced the flicker to the cache.", "zh-Hans", "en"))
        assertFalse(LiveChunks.foreign("`npm run build`", "zh-Hans"))
    }
}

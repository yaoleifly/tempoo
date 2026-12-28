package me.yetone.alma.chat

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.agents.AgentChatGroup
import me.yetone.alma.agents.AgentChatGroupView
import me.yetone.alma.agents.HerdrChatItem
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.design.LocalSectionFill
import me.yetone.alma.design.Sys
import me.yetone.alma.networking.DirectBackend
import me.yetone.alma.settings.LiveTranslateSection
import me.yetone.alma.support.L10n
import org.junit.Assume.assumeTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.net.URI

/** An agent's English reply translated live, against a real Alma (the
 *  `translateUrl` instrumentation argument, e.g. http://10.0.2.2:23002),
 *  as PNGs in the app's files/lt-shots. Skipped without it. */
@RunWith(AndroidJUnit4::class)
class LiveTranslateShotTest {
    @get:Rule val rule = createComposeRule()

    private val reply = "The menu test taps Settings before the menu has finished opening, so on a slow runner the tap lands on nothing.\n\n" +
        "- **What fails:** `MenuUITests.testOpensSettings`, 3 runs in 20, only on CI.\n" +
        "- **Why:** the menu animates in for 0.25 s and the test taps the button as soon as the menu exists, not when it can be hit.\n" +
        "- **Fix:** wait for the button itself with `waitForExistence(timeout: 2)` before tapping it.\n\n" +
        "```swift\nXCTAssertTrue(app.buttons[\"Settings\"].waitForExistence(timeout: 2))\napp.buttons[\"Settings\"].tap()\n```\n\n" +
        "Next I'll run the whole UI suite once to make sure nothing else taps a menu too early.\n"

    @Test fun threeModes() {
        val url = InstrumentationRegistry.getArguments().getString("translateUrl")
        assumeTrue("no translateUrl", url != null)
        val items = listOf(
            HerdrChatItem("u1", HerdrChatItem.Kind.User, "Find why it flakes and fix it.", emptyList(), null, false),
            HerdrChatItem("a1", HerdrChatItem.Kind.Assistant, reply, emptyList(), null, false),
        )
        val groups = AgentChatGroup.grouping(items)
        LiveTranslator.attach(DirectBackend(URI(url!!)))
        var dark by mutableStateOf(false)
        rule.runOnUiThread { LiveTranslator.choose(LiveMode.Bilingual) }
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(
                    Modifier.fillMaxSize().background(Theme.Surface.background).verticalScroll(rememberScrollState())
                        .padding(top = 48.dp, bottom = 24.dp, start = 16.dp, end = 16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) { groups.forEach { AgentChatGroupView(it) } }
            }
        }
        rule.waitUntil(60_000) { LiveTranslator.got.size >= 5 }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            Thread.sleep(700)
            val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            for (m in listOf(LiveMode.Bilingual, LiveMode.Translation, LiveMode.Original)) {
                rule.runOnUiThread { LiveTranslator.choose(m) }
                save("android-lt-${m.name.lowercase()}-$scheme")
            }
            rule.runOnUiThread { LiveTranslator.choose(LiveMode.Bilingual) }
            rule.waitUntil(30_000) { LiveTranslator.got.size >= 5 }
        }
    }

    // desktop-native/internal/app/lt_e2e_test.go ltMixedReply: English and
    // Chinese blocks in one reply.
    private val mixed = "I traced the flicker to the reset broadcast: the sidebar re-sorts the whole list on every `thread_generating:false`, even a reset.\n\n" +
        "我先确认了一下：这个问题只在线程结束流式输出时出现，重新进入会话不会复现。\n\n" +
        "- The reset broadcast now carries `reason: 'reset'`, and nothing re-sorts on it.\n" +
        "- 侧边栏只在真正的回合切换时才重新排序，`src/lib/threadStateLedger.ts` 里加了测试。\n\n" +
        "```ts\nif (!generating && reason !== 'reset') {\n  onTurnDone(threadId);\n}\n```\n\n" +
        "All 48 tests pass now, and the row no longer jumps when a thread finishes.\n"

    /**
     * The languages: the mixed reply auto → 简体中文 (only the English
     * blocks get a line), en → 日本語 (only the English ones, in Japanese),
     * the same language on both sides (no lines, Settings says why), and
     * Settings in Chinese with the model line. The languages are set here
     * only: the computer's settings are left as they are.
     */
    @Test fun languages() {
        val url = InstrumentationRegistry.getArguments().getString("translateUrl")
        assumeTrue("no translateUrl", url != null)
        val items = listOf(
            HerdrChatItem("u1", HerdrChatItem.Kind.User, "Why does the sidebar flicker? 顺便用中文说一下你确认了什么。", emptyList(), null, false),
            HerdrChatItem("a1", HerdrChatItem.Kind.Assistant, mixed, emptyList(), null, false),
        )
        val groups = AgentChatGroup.grouping(items)
        val blocks = LiveChunks.blocks(mixed, false).filter { it.translate }.map { it.text }
        LiveTranslator.attach(DirectBackend(URI(url!!)))
        kotlinx.coroutines.runBlocking { LiveTranslator.settingsJob?.join() }
        val was = Triple(LiveTranslator.source, LiveTranslator.target, L10n.choice)
        var dark by mutableStateOf(false)
        var settings by mutableStateOf(false)
        rule.runOnUiThread { LiveTranslator.choose(LiveMode.Bilingual); LiveTranslator.adopt("auto", "zh-Hans"); L10n.set(L10n.EN) }
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(
                    Modifier.fillMaxSize().background(if (settings) Theme.Surface.grouped else Theme.Surface.background).verticalScroll(rememberScrollState())
                        .padding(top = 48.dp, bottom = 24.dp, start = if (settings) 0.dp else 16.dp, end = if (settings) 0.dp else 16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    if (settings) CompositionLocalProvider(LocalSectionFill provides Sys.tertiarySystemBackground) { LiveTranslateSection() }
                    else groups.forEach { AgentChatGroupView(it) }
                }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            Thread.sleep(700)
            val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        fun settled() = blocks.all { LiveTranslator.got.containsKey(it) || LiveTranslator.isSkipped(it) }
        try {
            // (a) auto → 简体中文: the English blocks translated, the Chinese ones as they are.
            rule.waitUntil(90_000) { settled() }
            val english = listOf(0, 2, 4).map { blocks[it] }
            val chinese = listOf(1, 3).map { blocks[it] }
            check(english.all { LiveTranslator.got.containsKey(it) }) { "English blocks untranslated: ${english.filterNot { LiveTranslator.got.containsKey(it) }}" }
            check(chinese.all { LiveTranslator.isSkipped(it) }) { "Chinese blocks not skipped" }
            save("android-lt-mixed-auto-zh-light")
            dark = true
            save("android-lt-mixed-auto-zh-dark")
            dark = false

            // (b) en → 日本語.
            rule.runOnUiThread { LiveTranslator.adopt("en", "ja") }
            rule.waitUntil(90_000) { settled() }
            check(english.all { LiveTranslator.got.containsKey(it) }) { "en → ja: English blocks untranslated" }
            save("android-lt-mixed-en-ja-light")

            // (c) the same language on both sides: nothing asked, no lines; Settings says why.
            rule.runOnUiThread { LiveTranslator.adopt("en", "en") }
            rule.waitForIdle()
            Thread.sleep(1500)
            check(LiveTranslator.got.isEmpty()) { "translated with source = target" }
            save("android-lt-same-chat-light")
            settings = true
            rule.waitUntil(20_000) { LiveTranslator.model != null }
            save("android-lt-same-settings-light")

            // (d) Settings in Chinese, auto → 简体中文, with the model line.
            rule.runOnUiThread { LiveTranslator.adopt("auto", "zh-Hans"); L10n.set(L10n.ZH) }
            save("android-lt-settings-zh-light")
            dark = true
            save("android-lt-settings-zh-dark")
        } finally {
            rule.runOnUiThread { LiveTranslator.adopt(was.first, was.second); L10n.set(was.third) }
        }
    }

    /**
     * While a reply is on its way to the computer: the originals shimmer
     * (`-translating`, twice, the band further along; `-reduced`: Reduce
     * Motion, dimmed only), then the translation fades in (`-arriving`, part
     * way; `-translated`). Against a stand-in computer that holds the batch
     * until told, so it needs no Alma.
     */
    @Test fun translatingThenTranslated() {
        val bilingual = "The sidebar re-sorted the whole list whenever a thread stopped streaming, even on a reset.\n\n" +
            "Now it only re-sorts on a real turn change, and a test covers the reset case.\n"
        val replacing = "The upload failed because the token had expired while the file was still being read.\n\n" +
            "It now refreshes the token first and retries the upload once.\n"
        val zh = mapOf(
            "The sidebar re-sorted the whole list whenever a thread stopped streaming, even on a reset." to "每当线程停止流式输出时，侧边栏都会把整个列表重新排序，即使是重置也一样。",
            "Now it only re-sorts on a real turn change, and a test covers the reset case." to "现在只在真正的回合切换时才重新排序，并且有测试覆盖了重置的情况。",
            "The upload failed because the token had expired while the file was still being read." to "上传失败，是因为文件还在读取时令牌已经过期。",
            "It now refreshes the token first and retries the upload once." to "现在会先刷新令牌，再重试一次上传。",
        )
        val server = HeldBackend(zh)
        LiveTranslator.attach(server)
        var reply by mutableStateOf(bilingual)
        var dark by mutableStateOf(false)
        var reduce by mutableStateOf(false)
        val was = LiveTranslator.mode
        rule.runOnUiThread { LiveTranslator.mode = LiveMode.Bilingual }
        // The clock moves only when told: the shimmer never lets the UI idle.
        rule.mainClock.autoAdvance = false
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, me.yetone.alma.design.LocalReduceMotion provides reduce) {
                val items = listOf(
                    HerdrChatItem("u1", HerdrChatItem.Kind.User, "Why does the sidebar jump?", emptyList(), null, false),
                    HerdrChatItem("a1", HerdrChatItem.Kind.Assistant, reply, emptyList(), null, false),
                )
                Column(
                    Modifier.fillMaxSize().background(Theme.Surface.background)
                        .padding(top = 48.dp, bottom = 24.dp, start = 16.dp, end = 16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) { AgentChatGroup.grouping(items).forEach { AgentChatGroupView(it) } }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        fun until(what: String, cond: () -> Boolean) {
            val end = System.currentTimeMillis() + 20_000
            while (true) {
                var ok = false
                rule.runOnUiThread { ok = cond() }
                if (ok) return
                check(System.currentTimeMillis() < end) { "timed out: $what" }
                rule.mainClock.advanceTimeByFrame()
                Thread.sleep(30)
            }
        }
        fun blocks() = LiveChunks.blocks(reply, false).filter { it.translate }.map { it.text }
        try {
            for ((mode, text) in listOf(LiveMode.Bilingual to bilingual, LiveMode.Translation to replacing)) {
                val name = mode.name.lowercase()
                rule.runOnUiThread { LiveTranslator.mode = mode; reply = text; server.hold() }
                until("$name asked") { server.waiting >= 1 && blocks().all { LiveTranslator.isTranslating(it) } }
                // Past the dim's 450ms wait and 250ms ease, counted from the request.
                rule.mainClock.advanceTimeBy(900)
                save("android-lt-$name-translating-light")
                rule.mainClock.advanceTimeBy(500)
                save("android-lt-$name-translating-light-2")
                dark = true
                rule.mainClock.advanceTimeBy(300)
                save("android-lt-$name-translating-dark")
                dark = false
                reduce = true
                rule.mainClock.advanceTimeBy(300)
                save("android-lt-$name-translating-reduced-light")
                reduce = false
                rule.mainClock.advanceTimeBy(300)
                server.answer()
                until("$name translated") { blocks().all { LiveTranslator.got.containsKey(it) } }
                rule.mainClock.advanceTimeByFrame()
                rule.mainClock.advanceTimeBy(64)
                save("android-lt-$name-arriving-light")
                rule.mainClock.advanceTimeBy(600)
                save("android-lt-$name-translated-light")
                check(blocks().none { LiveTranslator.isTranslating(it) }) { "still translating after the answer" }
            }
        } finally {
            rule.runOnUiThread { LiveTranslator.mode = was; LiveTranslator.attach(null) }
        }
    }

    /**
     * Bilingual with the translation as the text to read (X: @Tinwung11): the
     * original stays faded, but not in a list with an item already in Chinese,
     * which has no translation. Needs no Alma.
     */
    @Test fun translationStandsOut() {
        val zh = mapOf(
            "The sidebar re-sorted the whole list whenever a thread stopped streaming." to "每当对话停止输出，侧边栏就会把整个列表重新排序。",
            "- Only a real turn change re-sorts the list now." to "- 现在只有真正换了回合才会重新排序。",
        )
        val reply = zh.keys.joinToString("\n\n") + "\n- 这一条本来就是中文，不需要翻译。\n"
        val server = HeldBackend(zh).apply { answer() }
        val was = LiveTranslator.mode
        val wasFirst = LiveTranslator.translationFirst
        LiveTranslator.attach(server)
        rule.runOnUiThread { LiveTranslator.mode = LiveMode.Bilingual; LiveTranslator.translationFirst = false }
        var dark by mutableStateOf(false)
        var settings by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(
                    Modifier.fillMaxSize().background(Theme.Surface.background).padding(top = 48.dp, bottom = 24.dp, start = 16.dp, end = 16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    if (settings) me.yetone.alma.settings.LiveTranslateSection {}
                    else AgentChatGroup.grouping(listOf(
                        HerdrChatItem("u1", HerdrChatItem.Kind.User, "Why does the sidebar jump?", emptyList(), null, false),
                        HerdrChatItem("a1", HerdrChatItem.Kind.Assistant, reply, emptyList(), null, false),
                    )).forEach { AgentChatGroupView(it) }
                }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            Thread.sleep(500)
            val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        try {
            rule.waitUntil(20_000) { zh.keys.all { LiveTranslator.got.containsKey(it) } }
            for (first in listOf(false, true)) for (d in listOf(false, true)) {
                rule.runOnUiThread { LiveTranslator.translationFirst = first; dark = d }
                save("android-lt-emphasis-${if (first) "translation" else "original"}-${if (d) "dark" else "light"}")
            }
            rule.runOnUiThread { settings = true; dark = false }
            save("android-lt-emphasis-settings")
        } finally {
            rule.runOnUiThread { LiveTranslator.mode = was; LiveTranslator.translationFirst = wasFirst; LiveTranslator.attach(null) }
        }
    }

    /**
     * A reply in English and Chinese, auto → 简体中文, while its batch is out:
     * the English paragraph shimmers, the Chinese one beside it stays still
     * and undimmed (it is never asked for), then only the English one gets a
     * line. Against the stand-in computer, so it needs no Alma.
     */
    @Test fun mixedTranslating() {
        val english = "I traced the jump to the reset broadcast: the sidebar sorted the list again whenever a thread went quiet."
        val chinese = "我先确认了一下：这个问题只在线程结束流式输出时出现，重新进入会话不会复现。"
        val last = "The list now keeps its order on a reset, and a new test covers that case."
        val mixedReply = "$english\n\n$chinese\n\n$last\n"
        val zh = mapOf(
            english to "我把跳动追到了重置广播上：每当线程安静下来，侧边栏就会把列表重新排序一遍。",
            last to "现在重置时列表保持原来的顺序，并且新加了一个测试覆盖这种情况。",
        )
        val server = HeldBackend(zh)
        LiveTranslator.attach(server)
        var dark by mutableStateOf(false)
        val was = Triple(LiveTranslator.mode, LiveTranslator.source, LiveTranslator.target)
        rule.runOnUiThread { LiveTranslator.adopt("auto", "zh-Hans"); LiveTranslator.mode = LiveMode.Bilingual; server.hold() }
        rule.mainClock.autoAdvance = false
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                val items = listOf(
                    HerdrChatItem("u1", HerdrChatItem.Kind.User, "Why does the sidebar jump? 顺便用中文说一下你确认了什么。", emptyList(), null, false),
                    HerdrChatItem("a1", HerdrChatItem.Kind.Assistant, mixedReply, emptyList(), null, false),
                )
                Column(
                    Modifier.fillMaxSize().background(Theme.Surface.background)
                        .padding(top = 48.dp, bottom = 24.dp, start = 16.dp, end = 16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) { AgentChatGroup.grouping(items).forEach { AgentChatGroupView(it) } }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        fun until(what: String, cond: () -> Boolean) {
            val end = System.currentTimeMillis() + 20_000
            while (true) {
                var ok = false
                rule.runOnUiThread { ok = cond() }
                if (ok) return
                check(System.currentTimeMillis() < end) { "timed out: $what" }
                rule.mainClock.advanceTimeByFrame()
                Thread.sleep(30)
            }
        }
        val blocks = LiveChunks.blocks(mixedReply, false).filter { it.translate }.map { it.text }
        val others = blocks.filter { it != chinese }
        try {
            until("asked") { server.waiting >= 1 && others.all { LiveTranslator.isTranslating(it) } }
            check(!LiveTranslator.isTranslating(chinese) && LiveTranslator.isSkipped(chinese)) { "the Chinese block is translating" }
            check(chinese !in server.segments) { "the Chinese block was asked for: ${server.segments}" }
            rule.mainClock.advanceTimeBy(900)
            save("android-lt-mixed-translating-light")
            dark = true
            rule.mainClock.advanceTimeBy(500)
            save("android-lt-mixed-translating-dark")
            dark = false
            server.answer()
            until("translated") { others.all { LiveTranslator.got.containsKey(it) } }
            rule.mainClock.advanceTimeBy(600)
            save("android-lt-mixed-translated-light")
            check(LiveTranslator.got[chinese] == null) { "the Chinese block got a translation" }
        } finally {
            rule.runOnUiThread { LiveTranslator.mode = was.first; LiveTranslator.adopt(was.second, was.third); LiveTranslator.attach(null) }
        }
    }

    /** A computer that holds each translation batch until [answer]. */
    private class HeldBackend(private val zh: Map<String, String>) : me.yetone.alma.networking.Backend {
        @Volatile var waiting = 0
        /** Every block asked for. */
        val segments = java.util.Collections.synchronizedList(ArrayList<String>())
        private var gate = kotlinx.coroutines.CompletableDeferred<Unit>()
        fun hold() { gate = kotlinx.coroutines.CompletableDeferred(); waiting = 0 }
        fun answer() { gate.complete(Unit) }
        override val displayName = "held"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): me.yetone.alma.networking.HttpResponse {
            if (method != "POST" || path != "/api/translate/live") return me.yetone.alma.networking.HttpResponse(404, emptyMap(), ByteArray(0))
            val segments = me.yetone.alma.support.JsonValue.parse(body!!)!!["segments"]!!.array!!.map { it.string!! }
            this.segments += segments
            waiting++
            gate.await()
            val out = me.yetone.alma.support.JsonValue.Obj(mapOf("translations" to me.yetone.alma.support.JsonValue.Arr(segments.map { me.yetone.alma.support.JsonValue.Str(zh[it] ?: it) })))
            return me.yetone.alma.networking.HttpResponse(200, emptyMap(), out.encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw UnsupportedOperationException()
        override suspend fun socket(path: String) = throw UnsupportedOperationException()
        override suspend fun shutdown() {}
    }
}

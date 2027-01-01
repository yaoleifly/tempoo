package me.yetone.alma.chat

import android.graphics.Bitmap
import android.os.SystemClock
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.MutableState
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.ConnectionStatus
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.ThreadEvent
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** Export in a chat's More menu (X: @Karmiator): the whole chat is asked
 *  for, written as a Markdown file and offered to the system's share sheet
 *  (iOS: ThreadExportUITests). Shots in lt-shots/. */
@RunWith(AndroidJUnit4::class)
class ThreadExportShareTest {
    @get:Rule val rule = createComposeRule()

    private object Mac : Backend {
        @Volatile var asked = 0
        override val displayName = "Mac"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (method != "GET" || path != "/api/threads/x1") return HttpResponse(404, emptyMap(), "{}".toByteArray())
            asked++
            val rows = """[{"id":"u","threadId":"x1","createdAt":"2026-12-28T10:00:00Z","metadata":{},"message":{"role":"user","parts":[{"type":"text","text":"Why did it fail?"}]}},
                {"id":"a","threadId":"x1","createdAt":"2026-12-28T10:00:05Z","metadata":{},"message":{"role":"assistant","parts":[{"type":"text","text":"The slice was missing."}]}}]"""
            return HttpResponse(200, emptyMap(), """{"id":"x1","title":"The failed archive","createdAt":"2026-12-28T10:00:00Z","updatedAt":"2026-12-28T10:00:05Z","messages":$rows}""".toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun shot(name: String) {
        SystemClock.sleep(900)
        val i = InstrumentationRegistry.getInstrumentation()
        val bmp = i.uiAutomation.takeScreenshot()
        File(i.targetContext.getExternalFilesDir("lt-shots")!!, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun message(id: String, role: String, text: String) = ThreadEvent.local(
        "message_added",
        JsonValue.parse("""{"id":"$id","threadId":"x1","createdAt":"2026-12-28T10:00:00Z","metadata":{},"message":{"role":"$role","parts":[{"type":"text","text":"$text","state":"done"}]}}""")!!,
    )

    /** Sets the Compose state behind a property that only its class writes. */
    @Suppress("UNCHECKED_CAST")
    private fun <T> put(owner: Any, name: String, value: T) {
        val f = owner.javaClass.getDeclaredField("$name\$delegate").apply { isAccessible = true }
        (f.get(owner) as MutableState<T>).value = value
    }

    @Test fun exportOpensTheShareSheet() {
        val i = InstrumentationRegistry.getInstrumentation()
        val app = AppModel()
        app.useBackendForTesting(Mac)
        val model = ThreadModel.draft("x1", null, app, lazy = true)
        rule.runOnUiThread {
            put<ConnectionStatus>(app, "status", ConnectionStatus.Online)
            put(model, "threadState", ChatThread.from(JsonValue.parse("""{"id":"x1","title":"The failed archive","createdAt":"2026-12-28T10:00:00Z","updatedAt":"2026-12-28T10:00:05Z"}""")))
        }
        model.handle(message("u", "user", "Why did it fail?"))
        model.handle(message("a", "assistant", "The slice was missing."))
        model.handle(ThreadEvent.local("thread_generating", JsonValue.parse("""{"isGenerating":false}""")!!))
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides false) { ProvideGlass { ChatView(app, model) } }
        }
        rule.waitForIdle(); rule.mainClock.advanceTimeBy(2000); rule.waitForIdle()
        rule.onNodeWithContentDescription("More").performClick()
        rule.mainClock.advanceTimeBy(1000); rule.waitForIdle()
        shot("export-more")
        rule.onNodeWithText("Export").performClick()
        rule.mainClock.advanceTimeBy(1000); rule.waitForIdle()
        shot("export-kinds")
        rule.onNodeWithText("Markdown with thinking and tools").assertExists()
        rule.onNodeWithText("Markdown").performClick()
        val end = SystemClock.uptimeMillis() + 15_000
        while (Mac.asked == 0 && SystemClock.uptimeMillis() < end) SystemClock.sleep(100)
        assertEquals("the whole chat is asked for once", 1, Mac.asked)
        SystemClock.sleep(2500)
        shot("export-share")
        val top = i.uiAutomation.rootInActiveWindow?.packageName?.toString().orEmpty()
        assertTrue("the share sheet is up, not $top", top.isNotEmpty() && top != i.targetContext.packageName)
        i.uiAutomation.performGlobalAction(android.accessibilityservice.AccessibilityService.GLOBAL_ACTION_BACK)
    }
}

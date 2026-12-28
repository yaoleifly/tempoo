package me.yetone.alma.threads

import android.graphics.Bitmap
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.pressKey
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.KeyRequest
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.Workspace
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant

/** The chat list with replies not read yet, by day and by project, light and
 *  dark; then Ctrl+K's palette and Ctrl+F's search. */
@OptIn(ExperimentalTestApi::class)
@RunWith(AndroidJUnit4::class)
class NewRepliesShotTest {
    @get:Rule val rule = createComposeRule()

    private val now = Instant.now()
    private fun t(id: String, title: String, minutesAgo: Long, ws: String? = null, generating: Boolean = false) = ChatThread.from(JsonValue.of(
        "id" to id, "title" to title, "isGenerating" to generating, "workspaceId" to ws,
        "createdAt" to now.minusSeconds(minutesAgo * 60 + 3600).toString(), "updatedAt" to now.minusSeconds(minutesAgo * 60).toString(),
    ))!!

    private val threads = listOf(
        t("t1", "Fix the release checksum mismatch", 2, "w1"),
        t("t2", "Plan the Tokyo trip", 9),
        t("t3", "Refactor the sync ledger", 1, "w1", generating = true),
        t("t4", "Summarize the Q3 survey", 25, "w2"),
        t("t5", "Port the composer to Android", 48, "w1"),
        t("t6", "Weekly grocery list", 130),
        t("t7", "Why does the build cache miss?", 300, "w2"),
        t("t8", "Draft the launch tweet", 1500),
    )
    private val workspaces = listOf(
        Workspace("w1", "alma", "/Users/me/alma", false, false, false, null, 3),
        Workspace("w2", "research", "/Users/me/research", false, false, false, null, 2),
    )
    private val unseen = mapOf("t2" to now.minusSeconds(60), "t4" to now.minusSeconds(240))

    private val dir: File
        get() = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("newreplies-shots")!!

    private fun save(name: String) {
        rule.mainClock.advanceTimeBy(1_000)
        rule.waitForIdle()
        Thread.sleep(900)
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun listAndShortcuts() {
        Defaults.set("home.personal", "false")
        Defaults.set("threads.layout", "recents")
        val app = AppModel()
        app.devSeedThreads(threads, workspaces, unseen)
        var dark by mutableStateOf(false)
        var round by mutableIntStateOf(0)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                ProvideGlass { key(round) { ThreadsView(app) } }
            }
        }
        for (layout in listOf("recents", "projects")) {
            for (scheme in listOf("light", "dark")) {
                Defaults.set("threads.layout", layout)
                dark = scheme == "dark"
                round++
                save("replies-$layout-$scheme")
                // A chat stands in its place, once: a dot says its reply is new.
                rule.onAllNodesWithText("New Replies").assertCountEquals(0)
                rule.onAllNodesWithText("Plan the Tokyo trip").assertCountEquals(1)
                rule.onNodeWithText("Plan the Tokyo trip").assertIsDisplayed()
                if (layout == "projects") rule.onNodeWithText("research").assertIsDisplayed()
            }
        }

        // Ctrl+K: the palette over the list; Esc puts it away.
        dark = false
        Defaults.set("threads.layout", "recents")
        round++
        rule.waitForIdle()
        app.keyRequest = KeyRequest(KeyRequest.Command.Palette)
        rule.waitForIdle()
        rule.onNodeWithTag("paletteField").assertIsDisplayed()
        save("palette-light")
        dark = true
        save("palette-dark")
        dark = false
        rule.waitForIdle()
        rule.onNodeWithTag("paletteField").performKeyInput { pressKey(Key.Escape) }
        rule.waitForIdle()
        assertEquals(0, rule.onAllNodesWithText("Go to a chat").fetchSemanticsNodes().size)
        // The same key twice toggles it.
        app.keyRequest = KeyRequest(KeyRequest.Command.Palette)
        rule.waitForIdle()
        app.keyRequest = KeyRequest(KeyRequest.Command.Palette)
        rule.waitForIdle()
        Thread.sleep(400)
        rule.waitForIdle()
        assertEquals(0, rule.onAllNodesWithText("Go to a chat").fetchSemanticsNodes().size)

        // Ctrl+F: the search field takes the keys.
        app.keyRequest = KeyRequest(KeyRequest.Command.Search)
        rule.waitForIdle()
        Thread.sleep(300)
        rule.onNode(hasSetTextAction()).assertIsFocused()
        save("search-light")
    }
}

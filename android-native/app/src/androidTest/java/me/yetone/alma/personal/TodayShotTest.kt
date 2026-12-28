package me.yetone.alma.personal

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeUp
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.support.L10n
import org.junit.After
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/**
 * The Today tab as the home page shows it (the header over it, on the
 * Today tab): with output, with nothing yet (only quiet runs), and with
 * three that need the user; light and dark, at the device's width and at
 * 360dp, the narrowest phones. Plus Earlier and the quiet runs unfolded.
 */
@RunWith(AndroidJUnit4::class)
class TodayShotTest {
    @get:Rule val rule = createComposeRule()

    private val dir: File
        get() = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("today-shots")!!

    private val before = L10n.choice

    @After fun restore() = L10n.set(before)

    private fun save(name: String) {
        rule.waitForIdle()
        val bmp = rule.onNodeWithTag("page").captureToImage().asAndroidBitmap()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    /** The proportions of one user's week, the names made up. */
    private fun week(): TodayPage {
        val end = java.time.LocalDate.now().minusDays(2).atTime(23, 40).atZone(java.time.ZoneId.systemDefault()).toInstant()
        val names = listOf("Morning brief", "Release watch", "Mail sweep", "Backup check", "Weekly plan")
        fun rows(n: Int, id: String, status: String, everyMinutes: Long) = (0 until n).map { i ->
            TodayRow("$id$i", "routine", names[i % names.size], status, "Looked at ${i + 2} things and wrote the short of it down", end.minusSeconds(i * everyMinutes * 60))
        }
        return TodayPage(rows(5, "a", "failed", 900), rows(74, "i", "done", 130), rows(204, "q", "done", 47), running = 0)
    }

    @Test fun states() {
        L10n.set(L10n.ZH)
        val app = AppModel()
        var dark by mutableStateOf(false)
        var width by mutableStateOf<Dp?>(null)
        var model by mutableStateOf(TodayModel())
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides dark) {
                val w = width
                Box(Modifier.fillMaxSize()) {
                    Box((if (w == null) Modifier.fillMaxWidth() else Modifier.width(w)).fillMaxHeight().background(Theme.Personal.page).testTag("page")) {
                        key(model) { TodayContent(model, top = PersonalHeaderHeight) {} }
                        PersonalHeader(app, PersonalTab.Today, null, onSearch = {}, onMemory = {}, runs = PersonalRunsModel(), onRuns = {}, setTab = {}, columnButton = false)
                    }
                }
            }
        }
        for (w in listOf<Dp?>(null, 360.dp)) {
            width = w
            val tag = if (w == null) "device" else "360"
            for (state in listOf("inbox", "full", "empty", "attention")) {
                for (scheme in listOf("light", "dark")) {
                    dark = scheme == "dark"
                    model = TodayModel().also { it.seed(TodaySpan.Today, TodaySamples.page(state)) }
                    rule.waitForIdle()
                    when (state) {
                        "empty" -> rule.onNodeWithText("今天还没有产出").assertExists()
                        "attention", "inbox" -> rule.onNodeWithText("需要你处理").assertExists()
                    }
                    rule.onNodeWithText("今日").assertExists()
                    // A failed run is said in words, never its raw error.
                    if (state == "inbox") rule.onNodeWithText("失败  ·  请求太频繁，被限流了").assertExists()
                    save("today-$state-$tag-$scheme")
                }
            }
        }
        // The quiet runs unfolded, and the week under Earlier.
        width = null
        dark = false
        model = TodayModel().also { it.seed(TodaySpan.Today, TodaySamples.page("attention")) }
        rule.waitForIdle()
        rule.onNodeWithText("还有 3 条没有新内容").performClick()
        rule.mainClock.advanceTimeBy(600)
        save("today-quiet-open-device-light")
        model = TodayModel().also { it.seed(TodaySpan.Earlier, TodaySamples.earlier); it.span = TodaySpan.Earlier }
        rule.waitForIdle()
        save("today-earlier-device-light")
        // A real week: 5 waiting, 74 with something to say, 204 with nothing.
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            model = TodayModel().also { it.seed(TodaySpan.Earlier, week()); it.span = TodaySpan.Earlier }
            rule.waitForIdle()
            save("today-week-top-$scheme")
            for (i in 1..14) rule.onNodeWithTag("page").performTouchInput { swipeUp(startY = height * 0.85f, endY = height * 0.35f, durationMillis = 600) }
            save("today-week-end-$scheme")
            rule.onNodeWithText("还有 204 条没有新内容").performClick()
            rule.mainClock.advanceTimeBy(700)
            save("today-week-open-$scheme")
            for (i in 1..2) rule.onNodeWithTag("page").performTouchInput { swipeUp(startY = height * 0.85f, endY = height * 0.35f, durationMillis = 600) }
            save("today-week-quiet-$scheme")
        }
        dark = false
        // English, once: the tab reads "Today", the span under it "Today" too.
        L10n.set(L10n.EN)
        model = TodayModel().also { it.seed(TodaySpan.Today, TodaySamples.page("attention")) }
        rule.waitForIdle()
        rule.onNodeWithText("Needs you").assertExists()
        rule.onNodeWithText("3 more with nothing to report").assertExists()
        save("today-attention-device-light-en")
        assertTrue(File(dir, "today-full-360-dark.png").exists())
    }
}

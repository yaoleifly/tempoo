package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** An asleep chat's row carries the small green leaf; an awake one doesn't. */
@RunWith(AndroidJUnit4::class)
class SleepLeafShotTest {
    @get:Rule val rule = createComposeRule()

    private fun tab(id: String, label: String) =
        JsonValue.of("tab_id" to id, "workspace_id" to "w1", "label" to label, "agent_status" to "idle")

    private fun pane(id: String, tab: String, asleep: Boolean) = JsonValue.of(
        *listOfNotNull(
            "pane_id" to id, "workspace_id" to "w1", "tab_id" to tab, "agent" to "claude", "agent_status" to "idle",
            "cwd" to "/Users/me/alma", "turn_title" to "Tidy the settings page",
            if (asleep) "sleeping" to true else null,
        ).toTypedArray(),
    )

    private val snapshot = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
            "tabs" to JsonValue.Arr(listOf(tab("t1", "Release notes"), tab("t2", "Settings polish"))),
            "panes" to JsonValue.Arr(listOf(pane("a", "t1", asleep = true), pane("b", "t2", asleep = false))),
        ),
    )

    @Test fun leaf() {
        assertTrue(snapshot.pane("a")!!.sleeping)
        assertFalse(snapshot.pane("b")!!.sleeping)
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
                    Column(Modifier.fillMaxWidth().statusBarsPadding().padding(top = 44.dp)) {
                        FoldHeader("Settled", 2, false) {}
                        for ((i, id) in listOf("t1", "t2").withIndex()) {
                            TabListRow(
                                snapshot.tab(id)!!, snapshot, muted = false, read = true, note = null, pr = null,
                                open = {}, rename = {}, close = {}, mute = null, pin = null,
                                leading = emptyList(), prItems = emptyList(),
                            )
                        }
                    }
                }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("leaf-shots")!!
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            rule.waitForIdle()
            Thread.sleep(600)
            val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
            File(dir, "leaf-$scheme.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
    }
}

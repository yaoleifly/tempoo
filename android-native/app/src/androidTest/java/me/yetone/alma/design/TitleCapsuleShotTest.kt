package me.yetone.alma.design

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.agents.AgentGlyph
import me.yetone.alma.agents.AgentStatus
import me.yetone.alma.agents.AgentStatusDot
import me.yetone.alma.agents.WorkspaceMark
import me.yetone.alma.personal.BotAvatarCircle
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** Amp's header: the chat's and the agent pane's title capsules in the bar,
 *  a short title and one that has to truncate, to look at by eye. */
@RunWith(AndroidJUnit4::class)
class TitleCapsuleShotTest {
    @get:Rule val rule = createComposeRule()

    @Test fun capsules() {
        var dark by mutableStateOf(false)
        val logo = Bitmap.createBitmap(64, 64, Bitmap.Config.ARGB_8888).apply { eraseColor(0xff2973db.toInt()) }.asImageBitmap()
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(Modifier.fillMaxSize().background(Theme.Surface.background), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    NavBar(
                        principal = true,
                        title = {
                            TitleCapsule("顺序调用 20 个工具", 240.dp) {
                                TitleToken("alma", "folder.fill")
                                TitleToken("Claude Opus 4.5", firm = true) { ModelMark("anthropic:claude-opus-4-5") }
                                Sym("pin.fill", 9.dp, Theme.Text.secondary)
                            }
                        },
                        leading = { NavCircleButton("chevron.left", "Back") {} },
                        trailing = { NavCircleButton("folder", "Workspace") {} },
                    )
                    // A bot's own chat: its face and its name.
                    for (name in listOf("eee", "A bot whose name runs on past the bar")) {
                        NavBar(
                            principal = true,
                            title = {
                                TitleCapsule(name, 200.dp, marquee = true, face = {
                                    BotAvatarCircle("f:shield:calm", "#52647a", TITLE_FACE, seed = "eee")
                                }) {}
                            },
                            leading = { NavCircleButton("chevron.left", "Back") {} },
                            trailing = { NavCircleButton("folder", "Workspace") {} },
                        )
                    }
                    NavBar(
                        principal = true,
                        title = {
                            TitleCapsule("Fix the iOS archive on CI since the target went to 17", 200.dp, chevron = true) {
                                TitleToken(AgentStatus.Blocked.label, firm = true) { AgentStatusDot(AgentStatus.Blocked) }
                                TitleToken("alma") { WorkspaceMark(null, "A") }
                                AgentGlyph("claude", size = 10.dp)
                            }
                        },
                        leading = { NavCircleButton("chevron.left", "Back") {} },
                        trailing = {
                            NavButtonGroup {
                                NavGroupIcon("magnifyingglass") {}
                                NavGroupIcon("terminal") {}
                                NavGroupIcon("ellipsis") {}
                            }
                        },
                    )
                    // An agent chat's project: its logo, its letter, and the
                    // folder it wore before, all in glass of one height.
                    val marks = listOf<@androidx.compose.runtime.Composable () -> Unit>(
                        { WorkspaceMark(logo, "A") }, { WorkspaceMark(null, "A") }, { Sym("folder.fill", 9.dp, Theme.Text.secondary) },
                    )
                    marks.forEachIndexed { i, mark ->
                        TitleCapsule("Fix the login", 240.dp, Modifier.testTag("mark$i"), chevron = true) {
                            TitleToken(AgentStatus.Working.label, firm = true) { AgentStatusDot(AgentStatus.Working) }
                            TitleToken("alma", icon = mark)
                            AgentGlyph("claude", size = 10.dp)
                        }
                    }
                }
            }
        }
        val boxes = (0..2).map { rule.onNodeWithTag("mark$it").fetchSemanticsNode().size }
        assertEquals(boxes[2].height, boxes[0].height)
        assertEquals(boxes[2].height, boxes[1].height)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("title-shots")!!
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            rule.waitForIdle()
            Thread.sleep(500)
            val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
            File(dir, "capsule-$scheme.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
    }
}

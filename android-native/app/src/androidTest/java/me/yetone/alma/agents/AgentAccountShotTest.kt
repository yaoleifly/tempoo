package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.onLast
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** The login a new agent chat starts on (X: @denia37x), picked in its More
 *  menu where the computer has more than one. Shots in lt-shots/. */
@RunWith(AndroidJUnit4::class)
class AgentAccountShotTest {
    @get:Rule val rule = createEmptyComposeRule()

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(700)
        val i = InstrumentationRegistry.getInstrumentation()
        val bmp = i.uiAutomation.takeScreenshot()
        File(i.targetContext.getExternalFilesDir("lt-shots")!!, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun count(text: String) = rule.onAllNodes(hasText(text)).fetchSemanticsNodes().size
    private fun waitText(text: String) = rule.waitUntil(15_000) { count(text) > 0 }

    private fun page(accounts: List<HerdrAccount>, body: (AgentLaunchChoice) -> Unit) {
        val launch = AgentLaunchChoice(AgentKind.Claude, listAccounts = { accounts }) { null }
        launch.chooseAccount(null)
        launch.devSet(DevHerdrFixture.launchCatalog(AgentKind.Claude))
        val t = PendingTabs.begin("alma", "main", null, agentName = "Claude", lazy = true, worktree = false, agent = AgentKind.Claude, launch = launch) { _, _, _ -> null }
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a -> a.setContent { CompositionLocalProvider(LocalApp provides AppModel()) { AgentPendingTabView(t.route) } } }
            waitText("Message Claude")
            body(launch)
        }
    }

    private fun more() {
        rule.onNode(hasContentDescription("More")).performClick()
        waitText("Full access")
    }

    @Test fun theLoginIsPickedInTheMenu() = page(listOf(HerdrAccount("a1", "Work", "claude"), HerdrAccount("a2", "Personal", "claude"))) { launch ->
        more()
        assertEquals(1, count("Default account"))
        save("account-1-menu")
        rule.onAllNodes(hasText("Work")).onLast().performClick()
        waitText("Message Claude (Work)")
        save("account-2-picked")
        assertEquals("a1", launch.account?.id)
        more()
        rule.onAllNodes(hasText("Default account")).onLast().performClick()
        waitText("Message Claude")
        assertEquals(null, launch.account)
    }

    @Test fun withOneLoginTheMenuIsAsBefore() = page(emptyList()) {
        more()
        assertEquals(0, count("Default account"))
        assertEquals(0, count("Account"))
    }
}

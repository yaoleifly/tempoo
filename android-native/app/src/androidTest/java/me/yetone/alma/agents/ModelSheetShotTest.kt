package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import me.yetone.alma.support.JsonValue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** An agent whose list came empty: the model sheet says why, and a model can
 *  still be typed (alma-releases #1087). Shot in model-shots/. */
@RunWith(AndroidJUnit4::class)
class ModelSheetShotTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    @Test fun anEmptyListSaysWhy() {
        val launch = AgentLaunchChoice(AgentKind.Omp) {
            AgentLaunchCatalog.decode(JsonValue.parse("""{"models":[],"launch":{"model":["--model","{model}"]},
                "problem":{"code":"failed","command":"omp models --json","detail":"pi_natives is 19.8.6, omp needs 19.8.11"}}"""))
        }
        rule.runOnUiThread { launch.load(CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)) }
        rule.runOnUiThread { rule.activity.enableEdgeToEdge() }
        rule.setContent { AgentModelSheet(launch, onDismiss = {}) }
        rule.onNodeWithText("pi_natives is 19.8.6", substring = true).assertExists()
        rule.onNodeWithText("No results").assertDoesNotExist()
        rule.onNodeWithText("Custom model…").assertExists()
        rule.waitForIdle()
        Thread.sleep(400)
        val shot = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        val dir = File(rule.activity.getExternalFilesDir(null), "model-shots").apply { mkdirs() }
        File(dir, "empty.png").outputStream().use { shot.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }
}

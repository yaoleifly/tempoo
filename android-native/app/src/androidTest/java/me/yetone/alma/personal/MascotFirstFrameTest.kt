package me.yetone.alma.personal

import android.graphics.Bitmap
import android.view.View
import android.view.ViewGroup
import android.webkit.WebView
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import me.yetone.alma.design.LocalLayerActive
import java.io.File
import kotlin.math.abs

/** The first frame of her home starts no web engine: her picture stands
 *  there, and her page takes over once it has drawn her, looking the same
 *  (postmortem 529). */
@RunWith(AndroidJUnit4::class)
class MascotFirstFrameTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun web(view: View = rule.activity.window.decorView): WebView? = when (view) {
        is WebView -> view
        is ViewGroup -> (0 until view.childCount).firstNotNullOfOrNull { web(view.getChildAt(it)) }
        else -> null
    }

    private fun shot(name: String): Bitmap = rule.onNodeWithTag("ground").captureToImage().asAndroidBitmap().also { b ->
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("personal-shots")!!
        File(dir, "$name.png").outputStream().use { b.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun herPictureStandsUntilHerPageHasDrawn() {
        rule.mainClock.autoAdvance = false
        rule.setContent {
            Box(Modifier.background(Color(0xFFE8C9A8)).testTag("ground")) {
                MascotView(MascotMood.Idle, 0, Modifier.size(90.dp), clip = Triple(48f, 45f, 38f), still = true)
            }
        }
        assertNull("the first frame made a WebView", rule.runOnUiThread { web() })
        val picture = shot("first-picture")
        val ink = (0 until picture.width).sumOf { x -> (0 until picture.height).count { y -> picture.getPixel(x, y) != 0xFFE8C9A8.toInt() } }
        assertTrue("nothing of her in the first frame", ink > picture.width * picture.height / 20)

        rule.mainClock.autoAdvance = true
        rule.waitUntil(20_000) { rule.onAllNodesWithTag("mascot-picture").fetchSemanticsNodes().isEmpty() }
        assertEquals("drawn", rule.runOnUiThread { web()?.title })
        val page = shot("first-page")
        assertEquals(picture.width, page.width)
        var off = 0L
        for (x in 0 until page.width) for (y in 0 until page.height) {
            val a = picture.getPixel(x, y); val b = page.getPixel(x, y)
            off += maxOf(abs((a shr 16 and 255) - (b shr 16 and 255)), abs((a shr 8 and 255) - (b shr 8 and 255)), abs((a and 255) - (b and 255)))
        }
        val mean = off.toDouble() / (page.width * page.height)
        android.util.Log.i("MascotFirstFrame", "picture against page: mean difference $mean of 255")
        // Half a pixel to the side is 7, a whole one 19, two percent larger 14.
        assertTrue("the picture no longer looks like her page's first frame ($mean): render it again", mean < 10)
    }

    /** Her row in the chat list under her home, say: nobody sees it. */
    @Test fun underAnotherPageSheMakesNoPage() {
        val active = mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalLayerActive provides active.value) {
                MascotView(MascotMood.Idle, 0, Modifier.size(40.dp), clip = Triple(20f, 20f, 18f), still = true)
            }
        }
        Thread.sleep(1500)
        assertNull("a WebView for a row nobody sees", rule.runOnUiThread { web() })
        rule.runOnUiThread { active.value = true }
        rule.waitUntil(20_000) { rule.onAllNodesWithTag("mascot-picture").fetchSemanticsNodes().isEmpty() }
        assertEquals("drawn", rule.runOnUiThread { web()?.title })
    }

    /** Under a chat her page is a web process nobody sees: it goes after a
     *  while, and her picture and a new page are there on the way back. */
    @Test fun herPageGoesWhenNobodyHasSeenHerForAWhile() {
        val before = mascotPatienceMs
        mascotPatienceMs = 1500
        try {
            val active = mutableStateOf(true)
            rule.setContent {
                CompositionLocalProvider(LocalLayerActive provides active.value) {
                    MascotView(MascotMood.Idle, 0, Modifier.size(40.dp), clip = Triple(20f, 20f, 18f), still = true)
                }
            }
            fun drawn() = rule.waitUntil(20_000) { rule.onAllNodesWithTag("mascot-picture").fetchSemanticsNodes().isEmpty() }
            drawn()
            val first = rule.runOnUiThread { web() }

            // A glance away and back: the same page.
            rule.runOnUiThread { active.value = false }
            Thread.sleep(300)
            rule.runOnUiThread { active.value = true }
            Thread.sleep(2000)
            assertTrue("a glance away cost her page", first === rule.runOnUiThread { web() })

            rule.runOnUiThread { active.value = false }
            rule.waitUntil(10_000) { rule.onAllNodesWithTag("mascot-picture").fetchSemanticsNodes().isNotEmpty() }
            assertNull("her page is still there", rule.runOnUiThread { web() })

            rule.runOnUiThread { active.value = true }
            drawn()
            assertEquals("drawn", rule.runOnUiThread { web()?.title })
        } finally {
            mascotPatienceMs = before
        }
    }
}

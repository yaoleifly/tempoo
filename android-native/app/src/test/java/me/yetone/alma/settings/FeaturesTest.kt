package me.yetone.alma.settings

import me.yetone.alma.agents.AgentDockTab
import me.yetone.alma.artifacts.WorkspaceSheet
import me.yetone.alma.networking.AppSettings
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Settings → Features to Show follows the computer's general.hiddenFeatures (X: @Ecc1esia_). */
class FeaturesTest {
    private fun settings(ids: String) = AppSettings.from(JsonValue.parse("""{"general":{"hiddenFeatures":$ids}}"""))

    @Test fun everythingShowsUntilHidden() {
        val fresh = AppSettings.from(JsonValue.parse("{}"))
        assertTrue(Feature.entries.all(fresh::shows))
        assertEquals("All", Feature.summary(fresh.hiddenFeatures, lang = "en"))
        val s = settings("""["boards","gallery",true]""")
        assertFalse(s.shows(Feature.Boards))
        assertTrue(s.shows(Feature.Legion))
        // The desktop's own gallery is not one of the phone's.
        assertEquals("1 hidden", Feature.summary(s.hiddenFeatures, lang = "en"))
        assertEquals("已隐藏 1 个", Feature.summary(s.hiddenFeatures, lang = "zh"))
        assertEquals("1개 숨김", Feature.summary(s.hiddenFeatures, lang = "ko"))
    }

    /** The phones' own check: the desktop keeps the id with the rest. */
    @Test fun shipHidesByItself() {
        val s = settings("""["ship"]""")
        assertFalse(s.shows(Feature.Ship))
        assertEquals(listOf(Feature.Ship), Feature.entries.filter { !s.shows(it) })
        assertEquals(emptyList<String>(), Feature.setting(Feature.Ship, true, s.hiddenFeatures))
    }

    @Test fun settingKeepsTheOtherIds() {
        val hidden = Feature.setting(Feature.Terminal, false, listOf("gallery", "fromTheFuture"))
        assertEquals(listOf("gallery", "fromTheFuture", "terminal"), hidden)
        assertEquals(hidden, Feature.setting(Feature.Terminal, false, hidden))
        assertEquals(listOf("gallery", "fromTheFuture"), Feature.setting(Feature.Terminal, true, hidden))
    }

    @Test fun everyFeatureIsInOneGroup() {
        val listed = Feature.groups.flatMap { it.second }
        assertEquals(Feature.entries.size, listed.size)
        assertEquals(Feature.entries.toSet(), listed.toSet())
    }

    @Test fun tabsKnowTheirCheck() {
        val s = settings("""["git","browser"]""")
        assertEquals(listOf("Files", "Terminal", "Outputs"), AgentDockTab.entries.filter { it.feature?.let(s::shows) != false }.map { it.name })
        assertEquals(listOf("Files", "Terminal", "Screen"), WorkspaceSheet.Tab.entries.filter { it.feature?.let(s::shows) != false }.map { it.name })
    }
}

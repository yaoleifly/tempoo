package me.yetone.alma.app

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The description beside a notification that Xiaomi's island is drawn from
 *  (Discord: jwaitq: the card kept the wallpaper's colour). */
class XiaomiFocusTest {
    private fun card(waiting: Boolean = false, buttons: List<Pair<String, Int>> = listOf("停止" to 3, "回复" to 1), title: String = "周报", text: String = "正在思考…") =
        JsonValue.parse(XiaomiFocus.param(title, text, "回复中", waiting, buttons))!!["param_v2"]!!

    private fun JsonValue?.str(vararg path: String): String? = (path.fold(this) { v, k -> v?.get(k) } as? JsonValue.Str)?.value

    @Test
    fun theCardIsNeutralAndCarriesTheAppIcon() {
        val c = card()
        assertEquals("miui.focus.pic_alma", c.str("iconTextInfo", "animIconInfo", "src"))
        assertEquals("miui.focus.pic_alma", c.str("param_island", "smallIslandArea", "picInfo", "pic"))
        assertEquals("周报", c.str("iconTextInfo", "title"))
        assertEquals("正在思考…", c.str("iconTextInfo", "content"))
        assertEquals("#FFFFFF", c.str("iconTextInfo", "colorTitleDark"))
        assertNull(c.str("param_island", "highlightColor"))
        assertTrue("no colour but greys", Regex("#([0-9A-F]{6})").findAll(c.text).all { m ->
            val v = m.groupValues[1].chunked(2).map { it.toInt(16) }
            v.max() - v.min() <= 6
        })
    }

    @Test
    fun bothButtonsAreNamedAndKeepWhatTheyOpen() {
        val b = card()["textButton"]!!
        assertEquals("停止", b[0].str("actionTitle"))
        assertEquals("miui.focus.action_0", b[0].str("actionIntent"))
        assertEquals(JsonValue.Num(3.0), b[0]!!["actionIntentType"])
        assertEquals("回复", b[1].str("actionTitle"))
        assertEquals("miui.focus.action_1", b[1].str("action"))
        assertNull("a finished reply has no buttons", card(buttons = emptyList())["textButton"])
    }

    @Test
    fun orangeOnlyWhileItWaits() {
        val c = card(waiting = true, buttons = listOf("允许" to 2, "拒绝" to 2))
        assertEquals("#FF9500", c.str("param_island", "highlightColor"))
        assertEquals("#FF9500", c.str("iconTextInfo", "colorContent"))
        assertEquals("#1C1C1E", c["textButton"]!![0].str("actionBgColor"))
        assertEquals("#E9E9EB", c["textButton"]!![1].str("actionBgColor"))
    }

    @Test
    fun theIslandStaysShutAndComesBack() {
        val c = card()
        assertEquals(JsonValue.Bool(false), c["islandFirstFloat"])
        assertEquals(JsonValue.Bool(false), c["enableFloat"])
        assertEquals("reopen", c.str("reopen"))
    }

    @Test
    fun longWordsAreCut() {
        val s = XiaomiFocus.param("标题".repeat(200), "一段很长的命令 ".repeat(200), "等你处理", true, listOf("允许" to 2, "拒绝" to 2))
        assertTrue("${s.toByteArray().size} bytes", s.toByteArray().size < 3072)
    }
}

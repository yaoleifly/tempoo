package me.yetone.alma.agents

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Test

/** The project in an agent chat's title: its logo, else its letter. */
class PaneSpaceTest {
    private class Logo(override val width: Int = 1, override val height: Int = 1) : androidx.compose.ui.graphics.ImageBitmap {
        override val colorSpace get() = androidx.compose.ui.graphics.colorspace.ColorSpaces.Srgb
        override val hasAlpha = true
        override val config get() = androidx.compose.ui.graphics.ImageBitmapConfig.Argb8888
        override fun prepareToDraw() {}
        override fun readPixels(buffer: IntArray, startX: Int, startY: Int, width: Int, height: Int, bufferOffset: Int, stride: Int) {}
    }

    @Test fun logoComesFromTheWorkspaceOrOneFoldedIntoIt() {
        val logo = Logo()
        val ws = HerdrWorkspace("w1", "alma", 1, also = listOf("w9"))
        assertSame(logo, PaneSpace.of(ws, mapOf("w1" to logo)).icon)
        assertSame(logo, PaneSpace.of(ws, mapOf("w9" to logo)).icon)
        assertNull(PaneSpace.of(ws, mapOf("w2" to logo)).icon)
    }

    @Test fun withoutALogoItWearsItsLetter() {
        val here = PaneSpace.of(HerdrWorkspace("w1", "alma", 1), emptyMap())
        assertEquals("A", here.letter)
        assertEquals("alma", here.title)
        // Another machine's: named with it, lettered by the project alone.
        val there = PaneSpace.of(HerdrWorkspace("w2", "magpie", 1, machine = "studio"), emptyMap())
        assertEquals("M", there.letter)
        assertEquals("magpie · studio", there.title)
    }

    @Test fun letterIsAWholeCharacter() {
        assertEquals("", spaceLetter(""))
        assertEquals("~", spaceLetter("~/work"))
        assertEquals("项", spaceLetter("项目"))
        assertEquals("\uD83D\uDC1F", spaceLetter("\uD83D\uDC1F fish"))
    }
}

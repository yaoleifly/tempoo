package me.yetone.alma.artifacts

import java.io.File
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The font picker sets its sample line in faces cut down to that line's
 * characters (postmortem 679). A character they lack would be drawn in the
 * system's face, so a new sample needs new faces: `pyftsubset <face>_regular.ttf
 * --unicodes=… --layout-features='*' --hinting --notdef-outline --no-recalc-bounds`.
 */
class TerminalSampleFaceTest {
    private val fonts = File("src/main/res/font")

    /** `java.awt.Font` reads a font file here; it isn't in the Android SDK these tests compile against. */
    private fun canDisplay(file: File): (Int) -> Boolean {
        val type = Class.forName("java.awt.Font")
        val font = type.getMethod("createFont", Int::class.java, File::class.java).invoke(null, 0, file)
        val can = type.getMethod("canDisplay", Int::class.java)
        return { can.invoke(font, it) as Boolean }
    }

    @Test
    fun aSampleFaceHasEveryCharacterOfTheSample() {
        for (name in listOf("hacknerdfontmono", "caskaydiacovenerdfontmono")) {
            val file = File(fonts, "${name}_sample.ttf")
            val can = canDisplay(file)
            val missing = TerminalFont.sample.codePoints().toArray().filterNot(can).map { "U+%04X".format(it) }
            assertEquals(name, emptyList<String>(), missing)
            assertTrue("$name is ${file.length()} bytes", file.length() < 32_000)
        }
    }

    @Test
    fun jetBrainsMonoHasThemToo() {
        val can = canDisplay(File(fonts, "jetbrainsmononerdfontmono_regular.ttf"))
        assertTrue(TerminalFont.sample.codePoints().toArray().all(can))
    }
}

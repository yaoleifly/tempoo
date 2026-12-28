package me.yetone.alma.support

import java.io.File
import java.util.zip.GZIPInputStream
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The list of code R8 puts first in the dex (postmortem/545) names classes
 * exactly, and a name that is gone is passed over in silence. When too many
 * are, the list has to be recorded again: app/profile/README.md says how.
 */
class StartupProfileTest {
    @Test
    fun mostOfItsClassesAreStillThere() {
        val named = HashSet<String>()
        GZIPInputStream(File("profile/startup-prof.txt.gz").inputStream()).bufferedReader().forEachLine { line ->
            val from = line.indexOf("Lme/yetone/alma/")
            if (from >= 0) named.add(line.substring(from + 1, line.indexOf(';', from)))
        }
        assertTrue("only ${named.size} classes named", named.size > 1000)
        val loader = StartupProfileTest::class.java.classLoader!!
        val gone = named.filter { loader.getResource("$it.class") == null }
        assertTrue(
            "${gone.size} of ${named.size} classes are gone, such as ${gone.take(5)}: record the list again (app/profile/README.md)",
            gone.size * 4 < named.size,
        )
    }
}

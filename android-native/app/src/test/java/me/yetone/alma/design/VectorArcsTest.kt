package me.yetone.alma.design

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

/** An SVG may write an arc's two flags run together ("a5 5 0 00-3 2"); the
 *  vector parser here reads them as one number and draws another shape. Every
 *  drawable spells them out. */
class VectorArcsTest {
    private val number = Regex("""[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?""")

    @Test fun arcsAreSpelledOut() {
        val files = File("src/main/res/drawable").listFiles { f -> f.extension == "xml" }.orEmpty()
        assertTrue(files.any { it.name == "agent_hermes.xml" })
        val bad = files.filter { f ->
            Regex("pathData=\"([^\"]+)\"").findAll(f.readText()).any { d ->
                Regex("[aA]([^a-zA-Z]*)").findAll(d.groupValues[1]).any { arc ->
                    val n = number.findAll(arc.groupValues[1]).map { it.value }.toList()
                    n.size % 7 != 0 || n.chunked(7).any { it[3] !in listOf("0", "1") || it[4] !in listOf("0", "1") }
                }
            }
        }.map { it.name }
        assertEquals(emptyList<String>(), bad)
    }
}

package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** #814: an ACP agent's title for a shell call is the whole script. */
class LongToolNameTest {
    private fun part(name: String, type: String = "tool-$name"): Part = Part.from(
        JsonValue.Obj(
            mapOf(
                "type" to JsonValue.Str(type), "toolName" to JsonValue.Str(name), "toolCallId" to JsonValue.Str("c1"),
                "state" to JsonValue.Str("output-available"),
                "input" to JsonValue.Obj(mapOf("command" to JsonValue.Str(name))),
            ),
        ),
    )

    @Test
    fun theNameIsCutAndTheScriptIsKept() {
        val script = "cat > notes.md <<'EOF'\n" + "一行 and more 👩‍💻\n".repeat(4000) + "EOF"
        for (type in listOf("tool-$script", "dynamic-tool")) {
            val p = part(script, type)
            val name = p.toolName!!
            assertTrue(name.length <= Part.NAME_MAX + 1)
            assertTrue(script.startsWith(name.dropLast(1)))
            assertFalse(name[name.length - 2].isHighSurrogate())
            assertEquals(script, p.input["command"]?.string)
            assertEquals(script, p.raw["toolName"]?.string)
        }
        assertEquals("Bash", part("Bash").toolName)
    }

    @Test
    fun aCutNeverSplitsAnEmoji() {
        val name = "x".repeat(Part.NAME_MAX - 1) + "😀 and the rest"
        assertEquals("x".repeat(Part.NAME_MAX - 1) + "…", Part.cutName(name))
    }

    @Test
    fun aTitleKeepsItsDashes() {
        assertEquals("scp -o StrictHostKeyChecking=no a_b.txt", ToolRowLabel.spoken("scp -o StrictHostKeyChecking=no\n  a_b.txt"))
        assertEquals("mcp list files", ToolRowLabel.spoken("mcp_list-files"))
        assertTrue(ToolRowLabel.spoken("ab ".repeat(5000)).length <= 300)
    }
}

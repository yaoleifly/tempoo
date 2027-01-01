package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Test

/** The same cases as iOS's ThreadExportTests.swift and the desktop's
 *  ex_thread_export_test.go. */
class ThreadExportTest {
    private fun message(role: String, parts: String): ChatMessage =
        ChatMessage.from(JsonValue.parse("""{"id":"m-$role","threadId":"t1","message":{"id":"m-$role","role":"$role","parts":$parts}}""")!!)!!

    private val name = "n".repeat(1200)

    private fun chat(): List<ChatMessage> = listOf(
        message("system", """[{"type":"text","text":"Rules"}]"""),
        message("user", """[{"type":"text","text":" Why does it fail? "},{"type":"file","mediaType":"image/png","filename":"shot.png","url":"data:image/png;base64,AAAA"},{"type":"file","mediaType":"text/plain","url":"https://example.com/a.txt"}]"""),
        message(
            "assistant",
            """[{"type":"step-start"},{"type":"reasoning","text":"Look at the log."},""" +
                """{"type":"tool-Bash","toolCallId":"c1","state":"output-available","input":{"list":[1,{}],"command":"make a/b"},"output":"${"x".repeat(ThreadExport.TOOL_OUTPUT_MAX + 5)}"},""" +
                """{"type":"dynamic-tool","toolName":"$name","toolCallId":"c2","state":"output-error","input":{},"errorText":"no `such` file"},""" +
                """{"type":"text","text":"It needs ``` fixed."}]""",
        ),
    )

    @Test fun wordsOnly() {
        assertEquals("# Fix it\n\n## You\n\nWhy does it fail?\n\n## Assistant\n\nIt needs ``` fixed.\n", ThreadExport.markdown(" Fix it ", chat(), false))
        assertEquals("## You", ThreadExport.markdown("", chat(), false).take(6))
    }

    @Test fun everyPart() {
        val want = "# Fix it\n\n## You\n\nWhy does it fail?\n\nFile: shot.png\n\n[text/plain](https://example.com/a.txt)\n\n## Assistant\n\n" +
            "<details>\n<summary>Thinking</summary>\n\nLook at the log.\n\n</details>\n\n" +
            "**Tool: Bash**\n\n```json\n{\n  \"command\": \"make a/b\",\n  \"list\": [\n    1,\n    {}\n  ]\n}\n```\n\nOutput:\n\n```\n" +
            "x".repeat(ThreadExport.TOOL_OUTPUT_MAX) + "\n… (5 more characters)\n```\n\n" +
            "**Tool: $name**\n\n```json\n{}\n```\n\nError:\n\n```\nno `such` file\n```\n\nIt needs ``` fixed.\n"
        assertEquals(want, ThreadExport.markdown("Fix it", chat(), true))
    }

    /** A fence is longer than any run of backticks in what it holds. */
    @Test fun fence() {
        val m = message("assistant", """[{"type":"tool-Read","toolCallId":"c1","state":"output-available","input":null,"output":"a ```` b"}]""")
        assertEquals("## Assistant\n\n**Tool: Read**\n\nOutput:\n\n`````\na ```` b\n`````\n", ThreadExport.markdown("", listOf(m), true))
    }

    @Test fun fileName() {
        for ((title, want) in listOf(
            "Fix: the build / again" to "Fix the build again.md", "  " to "Conversation.md", "..hidden" to "hidden.md",
            "对话：一\n二" to "对话：一 二.md", "长".repeat(90) to "长".repeat(80) + ".md",
        )) assertEquals(want, ThreadExport.fileName(title))
        val dir = kotlin.io.path.createTempDirectory("export").toFile()
        try {
            val f = ThreadExport.write(dir, "words\n", "a/b")
            assertEquals("a b.md", f.name)
            assertEquals("words\n", f.readText())
        } finally {
            dir.deleteRecursively()
        }
    }
}

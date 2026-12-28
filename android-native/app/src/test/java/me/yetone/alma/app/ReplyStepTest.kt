package me.yetone.alma.app

import me.yetone.alma.chat.ChatMessage
import me.yetone.alma.chat.MessageMetadata
import me.yetone.alma.chat.MessageRole
import me.yetone.alma.chat.Part
import me.yetone.alma.chat.PartKind
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.time.Instant

/** The reply notification says the step the reply is really on (Discord: fan). */
class ReplyStepTest {
    private fun text(i: Int, t: String) = Part(index = i, kind = PartKind.Text, text = t)
    private fun reasoning(i: Int) = Part(index = i, kind = PartKind.Reasoning, text = "hm", state = "streaming")
    private fun tool(i: Int, name: String, state: String? = "input-available", vararg input: Pair<String, String>) = Part(
        index = i, kind = PartKind.Tool, toolName = name, toolCallId = "c$i", state = state,
        input = JsonValue.Obj(input.associate { it.first to JsonValue.Str(it.second) }),
    )
    private fun msg(id: String, role: MessageRole, vararg parts: Part) =
        ChatMessage(id, "t1", role, parts.toList(), MessageMetadata(JsonValue.Obj(emptyMap())), Instant.EPOCH)
    private fun zh(vararg parts: Part) = ReplyStep.ofParts(parts.toList()).line(lang = "zh")
    private fun chip(vararg parts: Part) = ReplyStep.ofParts(parts.toList()).chip(lang = "zh")

    @Test fun unknownWithNothingLoaded() = assertNull(ReplyStep.of(emptyList()))

    @Test fun thinkingUntilTheReplyBegins() {
        val old = msg("a0", MessageRole.Assistant, text(0, "上一轮的回答"))
        assertEquals("正在思考…", ReplyStep.of(listOf(old, msg("u1", MessageRole.User, text(0, "查一下"))))!!.line(lang = "zh"))
        assertEquals("正在思考…", zh(reasoning(0)))
        // What a finished call brought back is being read.
        assertEquals("正在思考…", zh(text(0, "看看"), tool(1, "Bash", "output-available")))
    }

    @Test fun theCallUnderWay() {
        assertEquals("正在查资料：杭州 天气", zh(tool(0, "WebSearch", "input-available", "query" to "杭州\n天气")))
        assertEquals("正在读取 example.com", zh(tool(0, "WebFetch", "input-available", "url" to "https://www.example.com/a?token=x")))
        assertEquals("正在读取 Main.kt", zh(tool(0, "Read", "input-available", "file_path" to "/Users/me/app/src/Main.kt")))
        assertEquals("正在修改 Main.kt", zh(tool(0, "Edit", "input-available", "file_path" to "/Users/me/app/src/Main.kt")))
        assertEquals("正在分派任务：写周报", zh(tool(0, "Task", "input-available", "description" to "写周报")))
        assertEquals("正在使用 send mail", zh(tool(0, "send_mail")))
        assertEquals("用工具", chip(tool(0, "send_mail")))
    }

    @Test fun aCommandIsNamedByItsDescriptionOnly() {
        assertEquals("Run the tests", zh(tool(0, "Bash", "input-available", "command" to "make test", "description" to "Run the tests")))
        // Its text can hold a secret, and this shows on the lock screen.
        assertEquals("正在执行命令…", zh(tool(0, "Bash", "input-available", "command" to "curl -H 'Authorization: abc'")))
        assertEquals("正在读取文件…", zh(tool(0, "Read", "input-streaming")))
    }

    @Test fun ofSeveralTheOneStillGoing() {
        assertEquals("查资料", chip(tool(0, "WebSearch"), tool(1, "Read", "output-available")))
        assertEquals("读取中", chip(tool(0, "WebSearch"), tool(1, "Read")))
    }

    @Test fun writingOnceItWrites() {
        assertEquals("正在写回复…", zh(tool(0, "Bash", "output-available"), text(1, "好了")))
        // A call that never got its result doesn't hold the words up.
        assertEquals("撰写中", chip(tool(0, "Bash"), text(1, "好了")))
        assertEquals("撰写中", chip(tool(0, "AttemptCompletion")))
        // An empty text part is not writing yet.
        assertEquals("思考中", chip(reasoning(0), text(1, " ")))
    }

    @Test fun longWordsAreCut() {
        val s = ReplyStep.ofParts(listOf(tool(0, "WebSearch", "input-available", "query" to "长".repeat(200))))
        assertEquals(60, s.detail.length)
    }
}

package me.yetone.alma.chat

import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.networking.PendingQuestion
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ComposerApprovalsTest {
    private fun ask(id: String, thread: String?, call: String? = "call-$id") =
        PendingApproval(id, thread, call, "Allow Bash Command?", "ls", null, false)

    @Test fun aChatShowsAllItWaitsOnWhateverStepAsked() {
        val all = listOf(ask("a", "other"), ask("b", "t", null), ask("c", "t"), ask("d", null))
        assertEquals(listOf("b", "c"), composerApprovals(all, "t").map { it.requestId })
        assertTrue(composerApprovals(all, "quiet").isEmpty())
    }

    @Test fun itsOwnComeBeforeItsBackgroundRuns() {
        val all = listOf(ask("run", "r"), ask("own", "main"), ask("else", "x"))
        assertEquals(listOf("own", "run"), composerApprovals(all, "main") { it == "r" }.map { it.requestId })
        // Never the same one twice.
        assertEquals(listOf("own"), composerApprovals(all, "main") { it == "main" }.map { it.requestId })
    }

    /** The same rule for what a chat is asked (postmortem/782). */
    @Test fun aChatShowsItsQuestionsWhicheverToolAsked() {
        fun q(id: String, thread: String?, call: String?) = PendingQuestion(id, thread, call, "acp", emptyList())
        val all = listOf(q("a", "other", "c"), q("b", "bot", null), q("c", "bot", "not-here"))
        assertEquals(listOf("b", "c"), composerApprovals(all, "bot").map { it.requestId })
    }

    @Test fun anAcpRequestSaysWhatItAsks() {
        val a = PendingApproval.from(
            JsonValue.parse(
                """{"requestId":"q","source":"acp","title":"Allow ACP Tool Permission?","message":"ACP requested permission for tool: Write","type":"warning",
                   "threadId":"t","metadata":{"toolCallId":"c","toolName":"Write"}}""",
            ),
        )!!
        assertEquals("ACP requested permission for tool: Write", a.message)
        assertEquals(null, a.command)
    }

    @Test fun aStepThatWaitsIsNoBubbleOfHers() {
        val waits = Part(index = 0, kind = PartKind.Tool, toolName = "Bash", toolCallId = "c", state = "approval-requested")
        val m = ChatMessage("a", "main", MessageRole.Assistant, listOf(waits), MessageMetadata(JsonValue.parse("{}")!!), java.time.Instant.EPOCH)
        assertTrue(personalShowsNothing(m))
    }
}

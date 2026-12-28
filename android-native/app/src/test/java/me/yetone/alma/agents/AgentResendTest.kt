package me.yetone.alma.agents

import java.time.Instant
import kotlinx.coroutines.runBlocking
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

/** Retry and Edit on a sent message (AgentResend.kt), as the desktop's
 *  herdr/resend.go has them. */
class AgentResendTest {
    /** A clock the sleeps move on. */
    private class Clock {
        var now = 0L
        val sleeps = mutableListOf<Long>()
        suspend fun sleep(ms: Long) { sleeps += ms; now += ms }
    }

    @Test fun sendNowPressesTheAgentsOwnKey() {
        val q = HerdrQueuedMessage.list(JsonValue.parse("""[{"id":"a","text":"one"},{"id":"b","text":"two","send_keys":["alt+m"]}]"""))
        assertEquals(listOf("alt+m"), AgentQueued.sendNowKeys("agy", q))
        assertEquals("on its way already", null, AgentQueued.sendNowKeys("agy", q.take(1)))
        assertEquals(listOf("ctrl+x", "ctrl+s"), AgentQueued.sendNowKeys("claude", q.take(1)))
    }

    @Test fun rewindErrorKeepsItsCode() {
        val busy = HerdrRewind.parseResult(409, JsonValue.parse("""{"error":{"code":"agent_busy","message":"agent is working"}}""")).exceptionOrNull()
        assertTrue(HerdrResend.busy(busy!!))
        assertEquals("The agent is working. Stop it, then rewind.", HerdrResend.errorText(busy))
        val other = HerdrRewind.parseResult(400, JsonValue.parse("""{"error":{"code":"no_checkpoint"}}""")).exceptionOrNull()!!
        assertFalse(HerdrResend.busy(other))
        assertFalse(HerdrResend.busy(HerdrRewindError(HerdrRewind.TOO_OLD)))
    }

    @Test fun goneIsOnlyTheMissingMessage() {
        assertTrue(HerdrResend.gone(HerdrRewindError("x", "message_not_found")))
        assertFalse(HerdrResend.gone(HerdrRewindError("x", "agent_busy")))
        assertFalse(HerdrResend.gone(IllegalStateException("message_not_found")))
    }

    @Test fun notReadyIsTheAgentStarting() {
        assertTrue(HerdrResend.notReady(AgentError("agent is not ready", "agent_not_ready")))
        assertFalse(HerdrResend.notReady(AgentError("t13 is blocked (permission)", "agent_blocked")))
        assertFalse(HerdrResend.notReady(IllegalStateException("x")))
    }

    @Test fun offeredOnSentMessagesOnly() {
        assertTrue(HerdrResend.offered("u1", queued = false))
        assertFalse(HerdrResend.offered("sending-abc", queued = false))
        assertFalse(HerdrResend.offered("u1", queued = true))
    }

    @Test fun retriesWhileBusyThenSucceeds() = runBlocking {
        val clock = Clock()
        var calls = 0
        val got = HerdrResend.retrying(HerdrResend::busy, now = { clock.now }, sleep = clock::sleep) {
            calls += 1
            if (calls < 4) throw HerdrRewindError("busy", "agent_busy")
            "done"
        }
        assertEquals("done", got)
        assertEquals(4, calls)
        assertEquals(listOf(500L, 500L, 500L), clock.sleeps)
    }

    @Test fun givesUpAfterTheWait() = runBlocking {
        val clock = Clock()
        var calls = 0
        try {
            HerdrResend.retrying<Unit>(HerdrResend::busy, now = { clock.now }, sleep = clock::sleep) {
                calls += 1
                throw HerdrRewindError("busy", "agent_busy")
            }
            fail("expected the busy error")
        } catch (e: HerdrRewindError) {
            assertEquals("agent_busy", e.code)
        }
        // 15s in 0.5s steps: the first ask and one after each step.
        assertEquals(31, calls)
        assertEquals(HerdrResend.WAIT_MS, clock.now)
    }

    @Test fun otherErrorsAreNotAskedAgain() = runBlocking {
        val clock = Clock()
        var calls = 0
        try {
            HerdrResend.retrying<Unit>(HerdrResend::notReady, now = { clock.now }, sleep = clock::sleep) {
                calls += 1
                throw AgentError("gone", "pane_not_found")
            }
            fail("expected the error")
        } catch (e: AgentError) {
            assertEquals("pane_not_found", e.code)
        }
        assertEquals(1, calls)
        assertTrue(clock.sleeps.isEmpty())
    }

    @Test fun oneResendPerPane() {
        assertTrue(HerdrResend.begin("p-test"))
        assertFalse(HerdrResend.begin("p-test"))
        assertTrue(HerdrResend.begin("p-other"))
        HerdrResend.end("p-test")
        HerdrResend.end("p-other")
        assertTrue(HerdrResend.begin("p-test"))
        HerdrResend.end("p-test")
    }

    @Test fun branchableAndBranchResult() {
        fun pane(agent: String?, sessionAgent: String? = null) = HerdrPane(
            id = "p1", workspaceID = "w1", tabID = "t1", cwd = null,
            agent = agent, title = null, turnTitle = null, label = null,
            agentStatus = AgentStatus.Idle, sessionAgent = sessionAgent,
            sessionKind = null, sessionID = null,
        )
        assertTrue(HerdrRewind.branchable(pane("claude", "claude")))
        assertTrue(HerdrRewind.branchable(pane("codex")))
        assertTrue(HerdrRewind.branchable(pane("pi")))
        assertTrue(HerdrRewind.branchable(pane("omp", "pi")))
        assertFalse(HerdrRewind.branchable(pane("agy")))
        assertFalse(HerdrRewind.branchable(pane("gemini")))

        val ok = HerdrRewind.parseBranchResult(200, JsonValue.parse("""{"ok":true,"pane_id":"w1:p9","session_id":"s2","text":"hello"}""")).getOrThrow()
        assertEquals(HerdrBranchResult("w1:p9", "s2", "hello"), ok)
        assertEquals(HerdrRewind.BRANCH_TOO_OLD, HerdrRewind.parseBranchResult(404, null).exceptionOrNull()?.message)
        assertTrue(HerdrRewind.parseBranchResult(200, JsonValue.parse("""{"error":{"code":"unsupported_agent","message":"agy can't be branched"}}""")).isFailure)
    }

    @Test fun turnEndAndTurnUsersTrackOpeningUserMessage() {
        val t0 = Instant.ofEpochSecond(1_765_000_000L)
        fun item(id: String, kind: HerdrChatItem.Kind, text: String, time: Instant? = null, queued: Boolean = false) =
            HerdrChatItem(id = id, kind = kind, text = text, images = emptyList(), tool = null, queued = queued, time = time)
        val items = listOf(
            item("u1", HerdrChatItem.Kind.User, "first", t0),
            item("a1", HerdrChatItem.Kind.Assistant, "step one", t0.plusSeconds(2)),
            item("a2", HerdrChatItem.Kind.Assistant, "final answer", t0.plusSeconds(15)),
            item("u2", HerdrChatItem.Kind.User, "second", t0.plusSeconds(30)),
            item("q1", HerdrChatItem.Kind.User, "queued", t0.plusSeconds(32), queued = true),
            item("a3", HerdrChatItem.Kind.Assistant, "reply two", t0.plusSeconds(45)),
        )
        val ends = AgentTurnEnd.ends(items, working = false)
        assertEquals("a2", ends["a2"]?.id)
        assertEquals("u1", ends["a2"]?.user?.messageID)
        assertEquals("u2", ends["a3"]?.user?.messageID)
        val tu = AgentTurnEnd.turnUsers(items)
        assertEquals("u1", tu["a1"]?.messageID)
        assertEquals("u1", tu["a2"]?.messageID)
        assertEquals("u2", tu["a3"]?.messageID)
    }

    @Test fun plainTextReplyQuoteAndUserCite() {
        fun item(id: String, kind: HerdrChatItem.Kind, text: String) =
            HerdrChatItem(id = id, kind = kind, text = text, images = emptyList(), tool = null, queued = false)
        assertEquals("Title\nBold and code with link", HerdrQuote.plainText("## Title\n**Bold** and `code` with [link](https://example.com)"))
        val q = HerdrQuote.replyQuote("a1", "**Done!** All tests pass.", "p1")
        assertNotNull(q)
        assertEquals("a1", q?.cite?.messageId)
        assertEquals("Done! All tests pass.", q?.text)

        val items = listOf(
            item("u1", HerdrChatItem.Kind.User, "Align Herdr chat message cards"),
            item("a1", HerdrChatItem.Kind.Assistant, "Working on it."),
            item("u2", HerdrChatItem.Kind.User, "> Align Herdr chat message cards\n\nInclude Android too."),
        )
        val cites = HerdrQuote.cites(items, "p1")
        assertEquals("u1", cites["u2"]?.firstOrNull()?.messageId)
    }
}

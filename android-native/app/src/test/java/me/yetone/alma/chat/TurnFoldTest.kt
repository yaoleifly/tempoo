package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.Assert.*
import org.junit.Test
import java.time.Instant

/** One tap folds or opens every activity segment of a turn (Discord: lxcontract), as iOS's TurnFoldTests. */
class TurnFoldTest {
    private val a = TurnFold.Segment("a0", waitsOnApproval = false)
    private val b = TurnFold.Segment("a4", waitsOnApproval = false)

    @Test fun everyTurnWithABlockHasTheButton() {
        assertFalse(TurnFold.shows(emptyList()))
        // A lone call too: a turn without it read as a bug (Discord: lxcontract).
        assertTrue(TurnFold.shows(listOf(a)))
        assertTrue(TurnFold.shows(listOf(a, b)))
        assertNull(TurnFoldState().control(emptyList(), FoldDefaults()))
        assertNotNull(TurnFoldState().control(listOf(a), FoldDefaults()))
    }

    /** One segment of several calls: the usual turn (Discord: lxcontract). */
    @Test fun oneSegmentOfSeveralCallsHasTheButton() {
        val one = TurnFold.Segment("a0", waitsOnApproval = false, units = 3)
        assertTrue(TurnFold.shows(listOf(one)))
        assertNotNull(TurnFoldState().control(listOf(one), FoldDefaults()))
    }

    @Test fun aFinishedTurnOpensFoldedAndTheTapOpensItAll() {
        assertFalse(TurnFold.anyOpen(listOf(a, b), emptyMap(), FoldDefaults()))
        val open = TurnFold.toggled(listOf(a, b), emptyMap(), FoldDefaults())
        assertEquals(mapOf("a0" to true, "a4" to true), open)
        assertTrue(TurnFold.anyOpen(listOf(a, b), open, FoldDefaults()))
    }

    @Test fun oneOpenSegmentMakesTheTapFoldThemAll() {
        assertEquals(mapOf("a0" to false, "a4" to false), TurnFold.toggled(listOf(a, b), mapOf("a4" to true), FoldDefaults()))
    }

    @Test fun whileTheTurnStreamsTheTapFoldsItsOpenRails() {
        val folded = TurnFold.toggled(listOf(a, b), emptyMap(), FoldDefaults(expandAll = true))
        assertEquals(mapOf("a0" to false, "a4" to false), folded)
        assertFalse(TurnFold.anyOpen(listOf(a, b), folded, FoldDefaults(expandAll = true)))
    }

    @Test fun aSegmentWaitingOnApprovalStaysOpen() {
        val waiting = TurnFold.Segment("a4", waitsOnApproval = true)
        assertTrue(TurnFold.isOpen(waiting, mapOf("a4" to false), FoldDefaults()))
        // It can't fold, so the button still offers to open the rest.
        assertFalse(TurnFold.anyOpen(listOf(a, waiting), emptyMap(), FoldDefaults()))
    }

    @Test fun theButtonSnapsAndASegmentHeaderPutsTheMotionBack() {
        val state = TurnFoldState()
        val control = state.control(listOf(a, b), FoldDefaults())!!
        assertFalse(control.anyOpen)
        control.toggle()
        assertTrue(state.instant)
        assertEquals(mapOf("a0" to true, "a4" to true), state.choices.toMap())
        assertTrue(state.control(listOf(a, b), FoldDefaults())!!.anyOpen)

        state.set("a0", false)
        assertFalse(state.instant)
        assertEquals(false, state.choices["a0"])
        assertEquals(true, state.choices["a4"])
    }

    private val say = """{"type":"text","text":"ok"}"""
    private val think = """{"type":"reasoning","text":"hm","state":"done"}"""
    private val bash = """{"type":"tool-Bash","toolCallId":"c1","state":"output-available","input":{"command":"ls"}}"""
    private fun msg(id: String, role: MessageRole, vararg parts: String, meta: String = "{}") = ChatMessage(
        id = id,
        threadId = "t1",
        role = role,
        parts = parts.mapIndexed { i, p -> Part.from(JsonValue.parse(p)!!, i) },
        metadata = MessageMetadata(JsonValue.parse(meta)!!),
        createdAt = Instant.EPOCH,
    )

    /** The user message's button folds every reply up to the next user message. */
    @Test fun aTurnSpansItsReplies() {
        val ms = listOf(
            msg("u1", MessageRole.User, say), msg("a1", MessageRole.Assistant, think, say), msg("a2", MessageRole.Assistant, bash, say),
            msg("u2", MessageRole.User, say), msg("a3", MessageRole.Assistant, think, say),
        )
        val turns = TurnFold.turns(ms, generating = false)
        assertEquals(listOf("a1/a0", "a2/a0"), turns["u1"]?.map { it.id })
        assertEquals(listOf("a3/a0"), turns["u2"]?.map { it.id })
        assertTrue(TurnFold.shows(turns["u1"].orEmpty()))
        assertTrue(TurnFold.shows(turns["u2"].orEmpty()))
    }

    /** The turn still streaming has its button (Discord: lxcontract): open until folded, and the fold holds. */
    @Test fun theLiveTurnFolds() {
        val ms = listOf(msg("u1", MessageRole.User, say), msg("a1", MessageRole.Assistant, think, say, bash))
        val live = TurnFold.turns(ms, generating = true)["u1"].orEmpty()
        assertTrue(TurnFold.shows(live))
        assertTrue(live.all { it.openByDefault })
        assertTrue(TurnFold.anyOpen(live, emptyMap(), FoldDefaults()))
        val folded = TurnFold.toggled(live, emptyMap(), FoldDefaults())
        assertFalse(TurnFold.anyOpen(live, folded, FoldDefaults()))
        assertTrue(TurnFold.turns(ms, generating = false)["u1"].orEmpty().none { it.openByDefault })
    }

    /** A room bot's live thinking reads folded until tapped (yetone, room "all"). */
    @Test fun aRoomBotsLiveTurnStaysFolded() {
        val bot = """{"botAuthor":{"botId":"bot_pm","slug":"pm","name":"PM"}}"""
        val ms = listOf(msg("u1", MessageRole.User, say), msg("a1", MessageRole.Assistant, think, say, meta = bot))
        val live = TurnFold.turns(ms, generating = true)["u1"].orEmpty()
        assertTrue(TurnFold.shows(live))
        assertTrue(live.none { it.openByDefault })
        assertFalse(TurnFold.anyOpen(live, emptyMap(), FoldDefaults()))
    }

    /** Settings → Tool calls: the button says what the segments show. */
    @Test fun theSettingsSayHowASegmentStarts() {
        val live = TurnFold.Segment("a0", waitsOnApproval = false, openByDefault = true)
        val always = FoldDefaults(ToolExpand.Always)
        val never = FoldDefaults(ToolExpand.Never)
        assertTrue(TurnFold.isOpen(a, emptyMap(), always))
        assertFalse(TurnFold.isOpen(live, emptyMap(), never))
        assertEquals("a tap wins", false, TurnFold.isOpen(a, mapOf("a0" to false), always))
        assertEquals("a tap wins", true, TurnFold.isOpen(live, mapOf("a0" to true), never))
        assertEquals(mapOf("a0" to false, "a4" to false), TurnFold.toggled(listOf(a, b), emptyMap(), always))
        assertEquals(mapOf("a0" to true), TurnFold.toggled(listOf(live), emptyMap(), never))
        // Folded while it runs by Fold thinking: the button offers to open it.
        assertFalse(TurnFold.anyOpen(listOf(live), emptyMap(), FoldDefaults(foldThinking = true)))
        val thought = TurnFold.Segment("a0", waitsOnApproval = false, openByDefault = true, thinkingOnly = true)
        assertTrue("no tool call in it", TurnFold.isOpen(thought, emptyMap(), never))
    }
}

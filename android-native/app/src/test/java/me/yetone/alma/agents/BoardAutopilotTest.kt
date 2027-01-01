package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class BoardAutopilotTest {
    @Test
    fun unlocksAllCodingAgents() {
        assertTrue(BoardAgents.containsAll(listOf(AgentKind.Claude, AgentKind.Codex, AgentKind.Pi, AgentKind.Agy, AgentKind.OpenCode)))
    }

    @Test
    fun decodesBoardVerifyAutopilotAndRunSummary() {
        val boardJson = JsonValue.wrap(
            mapOf(
                "id" to "b_1",
                "name" to "Perf",
                "parallel" to 2,
                "follow" to false,
                "worktrees" to true,
                "worktreeBase" to "origin/main",
                "verify" to mapOf(
                    "command" to "go test -run=^$ -bench=. ./...",
                    "timeoutSec" to 180,
                    "frozenPaths" to listOf("*_test.go"),
                    "simplicityBias" to true,
                    "reviewGate" to mapOf("enabled" to true),
                    "metric" to mapOf(
                        "name" to "ns/op",
                        "unit" to "ns",
                        "parser" to "go-bench",
                        "direction" to "lower",
                        "target" to 1200.0,
                    ),
                ),
                "autopilot" to mapOf(
                    "enabled" to true,
                    "keepOrRevert" to true,
                    "tracks" to listOf(mapOf("id" to "t1"), mapOf("id" to "t2")),
                    "syncMode" to "evolve",
                    "maxAttempts" to 25,
                ),
            ),
        )
        val board = Board.from(boardJson)
        assertNotNull(board)
        assertEquals(true, board!!.worktrees)
        assertEquals("origin/main", board.worktreeBase)
        assertEquals("go test -run=^$ -bench=. ./...", board.verify?.command)
        assertEquals(1200.0, board.verify?.metric?.target)
        assertEquals(true, board.verify?.reviewGateEnabled)
        assertEquals(2, board.autopilot?.tracksCount)
        assertEquals("evolve", board.autopilot?.syncMode)

        val cardJson = JsonValue.wrap(
            mapOf(
                "id" to "c_1",
                "boardId" to "b_1",
                "title" to "Speed up parser",
                "column" to "doing",
                "chat" to mapOf(
                    "paneId" to "hc:p1",
                    "agent" to "claude",
                    "status" to "working",
                    "progress" to mapOf("tool" to "Bash", "target" to "go test ./...", "step" to 3),
                ),
                "runSummary" to mapOf(
                    "runId" to "run_1",
                    "cardId" to "c_1",
                    "boardId" to "b_1",
                    "cardTitle" to "Speed up parser",
                    "status" to "running",
                    "metricName" to "ns/op",
                    "baselineMetric" to 2000.0,
                    "bestMetric" to 1450.0,
                    "totalAttempts" to 5,
                    "keptCount" to 2,
                    "undoneCount" to 3,
                ),
            ),
        )
        val card = BoardCard.from(cardJson)
        assertNotNull(card)
        assertEquals("Bash · go test ./...", card!!.chat?.progress?.line)
        assertEquals(2, card.runSummary?.keptCount)
        assertEquals(1450.0, card.runSummary?.bestMetric)
    }

    @Test
    fun decodesRunDetailAndAttemptDetail() {
        val detailJson = JsonValue.wrap(
            mapOf(
                "run" to mapOf(
                    "id" to "run_1",
                    "boardId" to "b_1",
                    "cardId" to "c_1",
                    "cardTitle" to "Optimize",
                    "status" to "running",
                    "totalAttempts" to 2,
                    "keptCount" to 1,
                    "undoneCount" to 1,
                    "tracks" to listOf(mapOf("id" to "t1", "label" to "Track 1", "state" to "editing", "branch" to "alma/c_1-t1")),
                    "nextQueue" to listOf(mapOf("id" to "q_1", "text" to "Try pooling")),
                    "etag" to "run_1-3",
                ),
                "attempts" to listOf(
                    mapOf(
                        "id" to "att_1",
                        "seq" to 1,
                        "trackId" to "t1",
                        "status" to "kept",
                        "hypothesis" to "Pool buffers",
                        "metric" to 0.99,
                        "diffStat" to mapOf("files" to 1, "insertions" to 10, "deletions" to 4),
                    ),
                ),
            ),
        )
        val detail = BoardRunDetail.from(detailJson)
        assertEquals(1, detail.run?.tracks?.size)
        assertEquals("Try pooling", detail.run?.nextQueue?.first()?.text)
        assertEquals(10, detail.attempts.first().diffStat.insertions)
    }
}

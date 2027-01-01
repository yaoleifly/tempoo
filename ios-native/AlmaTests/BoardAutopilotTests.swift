import XCTest
@testable import Alma

final class BoardAutopilotTests: XCTestCase {
    func testDecodesAutopilotPayloads() throws {
        let boardJSON = try XCTUnwrap(JSONValue.parse(Data("""
        {
            "id": "b_1",
            "name": "Perf",
            "parallel": 2,
            "follow": false,
            "worktrees": true,
            "worktreeBase": "origin/main",
            "verify": {
                "command": "go test -run=^$ -bench=. ./...",
                "timeoutSec": 180,
                "frozenPaths": ["*_test.go"],
                "simplicityBias": true,
                "reviewGate": {"enabled": true},
                "metric": {
                    "name": "ns/op",
                    "unit": "ns",
                    "parser": "go-bench",
                    "direction": "lower",
                    "target": 1200.0
                }
            },
            "autopilot": {
                "enabled": true,
                "keepOrRevert": true,
                "tracks": [{"id": "t1"}, {"id": "t2"}],
                "syncMode": "evolve",
                "maxAttempts": 20
            }
        }
        """.utf8)))
        let board = try XCTUnwrap(Board(boardJSON))
        XCTAssertTrue(board.worktrees)
        XCTAssertEqual(board.worktreeBase, "origin/main")
        XCTAssertEqual(board.verify?.command, "go test -run=^$ -bench=. ./...")
        XCTAssertEqual(board.verify?.metric?.target, 1200.0)
        XCTAssertEqual(board.verify?.reviewGateEnabled, true)
        XCTAssertEqual(board.autopilot?.enabled, true)
        XCTAssertEqual(board.autopilot?.tracksCount, 2)
        XCTAssertEqual(board.autopilot?.syncMode, "evolve")

        let cardJSON = try XCTUnwrap(JSONValue.parse(Data("""
        {
            "id": "c_1",
            "boardId": "b_1",
            "title": "Speed up parser",
            "column": "doing",
            "chat": {
                "paneId": "hc:p1",
                "agent": "claude",
                "status": "working",
                "progress": {"tool": "Bash", "target": "go test ./...", "step": 4}
            },
            "runSummary": {
                "runId": "run_1",
                "cardId": "c_1",
                "boardId": "b_1",
                "cardTitle": "Speed up parser",
                "status": "running",
                "metricName": "ns/op",
                "baselineMetric": 2000.0,
                "bestMetric": 1450.0,
                "totalAttempts": 5,
                "keptCount": 2,
                "undoneCount": 3
            }
        }
        """.utf8)))
        let card = try XCTUnwrap(BoardCard(cardJSON))
        XCTAssertEqual(card.chat?.progress?.line, "Bash · go test ./...")
        XCTAssertEqual(card.runSummary?.keptCount, 2)
        XCTAssertEqual(card.runSummary?.bestMetric, 1450.0)
    }

    func testDecodesRunDetail() throws {
        let j = try XCTUnwrap(JSONValue.parse(Data("""
        {
            "run": {
                "id": "run_1",
                "boardId": "b_1",
                "cardId": "c_1",
                "cardTitle": "Optimize",
                "status": "running",
                "totalAttempts": 2,
                "keptCount": 1,
                "undoneCount": 1,
                "tracks": [{"id": "t1", "label": "Track 1", "state": "editing", "branch": "alma/c_1-t1"}],
                "nextQueue": [{"id": "q_1", "text": "Try pooling"}],
                "etag": "run_1-3"
            },
            "attempts": [
                {"id": "att_1", "seq": 1, "trackId": "t1", "status": "kept", "hypothesis": "Pool buffers", "metric": 0.99, "diffStat": {"files": 1, "insertions": 10, "deletions": 4}}
            ]
        }
        """.utf8)))
        let detail = BoardRunDetail(j)
        XCTAssertEqual(detail.run?.tracks.count, 1)
        XCTAssertEqual(detail.run?.nextQueue.first?.text, "Try pooling")
        XCTAssertEqual(detail.attempts.first?.diffStat.insertions, 10)
    }
}

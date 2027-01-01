import XCTest
@testable import Alma

/// What Needs You holds beyond herdr's status: what a blocked agent waits
/// for, an agent that quit mid-turn, and what the user swiped away.
@MainActor
final class HerdrNeedsYouTests: XCTestCase {
    private final class NoBackend: Backend, @unchecked Sendable {
        var displayName: String { "fake" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            HTTPResponse(status: 200, headers: [:], body: Data("{}".utf8))
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    private static func snapshot(_ panes: [JSONValue]) -> JSONValue {
        .object([
            "type": "snapshot",
            "seq": 1,
            "snapshot": .object([
                "workspaces": .array([.object(["workspace_id": "w1", "label": "alma"])]),
                "tabs": .array(["t1", "t2", "t3"].map { .object(["tab_id": .string($0), "workspace_id": "w1"]) }),
                "panes": .array(panes),
            ]),
        ])
    }

    private static let asking: JSONValue = .object(["pane_id": "a", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "blocked", "blocked_kind": "ask"])
    private static let finished: JSONValue = .object(["pane_id": "b", "workspace_id": "w1", "tab_id": "t2", "agent": "codex", "agent_status": "done"])
    private static let quit: JSONValue = .object(["pane_id": "c", "workspace_id": "w1", "tab_id": "t3", "agent_status": "unknown", "agent_exited": .object(["agent": "claude", "at": 1_700_000_000_000])])

    func testReadsWhatAnAgentWaitsForAndOneThatQuit() {
        let snap = HerdrSnapshot(Self.snapshot([Self.asking, Self.finished, Self.quit])["snapshot"]!)
        XCTAssertEqual(snap.pane("a")?.blockedKind, "ask")
        XCTAssertEqual(snap.pane("c")?.exited, true)
        XCTAssertEqual(snap.pane("c")?.exitedAgent, "claude")
        // Questions, then agents that quit, then finished ones.
        XCTAssertEqual(snap.needsYou.map(\.id), ["a", "c", "b"])
    }

    func testHandledLeavesNeedsYouUntilThePaneWaitsAgain() {
        let model = AgentsModel(backend: NoBackend())
        _ = model.apply(Self.snapshot([Self.asking, Self.finished, Self.quit]))
        // A finished agent is news, not a request: it waits in Settled.
        XCTAssertEqual(model.needsYou.map(\.id), ["a", "c"])

        let key = model.markHandled(model.snapshot.pane("a")!)
        model.markHandled(model.snapshot.pane("c")!)
        XCTAssertEqual(model.needsYou.map(\.id), [])
        model.unmarkHandled(key!)
        XCTAssertEqual(model.needsYou.map(\.id), ["a"])

        // Back at work, then asking again: it is news again.
        model.markHandled(model.snapshot.pane("a")!)
        let working: JSONValue = .object(["pane_id": "a", "workspace_id": "w1", "tab_id": "t1", "agent": "claude", "agent_status": "working"])
        _ = model.apply(Self.snapshot([working, Self.finished, Self.quit]))
        _ = model.apply(Self.snapshot([Self.asking, Self.finished, Self.quit]))
        XCTAssertEqual(model.needsYou.map(\.id), ["a"])
    }

    func testOpeningAPaneWhoseAgentQuitIsSeeingIt() {
        let model = AgentsModel(backend: NoBackend())
        _ = model.apply(Self.snapshot([Self.quit]))
        model.markRead("c")
        XCTAssertEqual(model.needsYou.map(\.id), [])
    }

    func testAChatMarkedDoneIsNoNews() {
        let model = AgentsModel(backend: NoBackend())
        _ = model.apply(Self.snapshot([Self.asking, Self.finished, Self.quit]))
        XCTAssertEqual(model.queue.map(\.id), ["a", "c", "b"])
        _ = model.apply(["type": "done", "tabs": ["t2": 1_700_000_000_000, "t3": 1_700_000_000_000]])
        XCTAssertEqual(model.needsYou.map(\.id), ["a"])
        XCTAssertEqual(model.doneUnread.map(\.id), [])
        XCTAssertEqual(model.queue.map(\.id), ["a"])
        // The host takes them out again: they are back as they were.
        _ = model.apply(["type": "done", "tabs": [:]])
        XCTAssertEqual(model.queue.map(\.id), ["a", "c", "b"])
    }

    func testDoneTakesTheChatsListedUnderItAlong() {
        let at = Date(timeIntervalSince1970: 1_700_000_000)
        let under = ["worker": "lead", "other": "busy"]
        XCTAssertEqual(AgentAttention.away(done: [:], under: under), [])
        XCTAssertEqual(AgentAttention.away(done: ["lead": at, "alone": at], under: under), ["lead", "worker", "alone"])
        // A worker goes where its lead is, whatever its own mark.
        XCTAssertEqual(AgentAttention.away(done: ["other": at], under: under), [])
        XCTAssertEqual(AgentAttention.newestFirst(["a": at, "b": at.addingTimeInterval(1), "c": at]), ["b", "a", "c"])
    }

    func testOnlyAChatThatHasStoppedCanBeMarkedDone() {
        func pane(_ id: String, _ tab: String, _ status: String, _ more: [String: JSONValue] = [:]) -> JSONValue {
            .object(["pane_id": .string(id), "workspace_id": "w1", "tab_id": .string(tab), "agent": "claude", "agent_status": .string(status)].merging(more) { _, b in b })
        }
        func can(_ tab: String, _ panes: [JSONValue], under: [String: String] = [:], leads: Set<String> = []) -> Bool {
            AgentAttention.canSettle(tab, HerdrSnapshot(Self.snapshot(panes)["snapshot"]!), under: under, activeLeadPanes: leads)
        }
        XCTAssertTrue(can("t1", [pane("a", "t1", "idle")]))
        XCTAssertTrue(can("t1", [pane("a", "t1", "done")]))
        XCTAssertFalse(can("t1", [pane("a", "t1", "working")]))
        XCTAssertFalse(can("t1", [pane("a", "t1", "blocked")]))
        XCTAssertFalse(can("t1", [pane("a", "t1", "idle"), pane("b", "t1", "working")]), "another agent of the tab works")
        XCTAssertFalse(can("t1", [pane("a", "t1", "idle"), pane("b", "t2", "working")], under: ["t2": "t1"]), "one listed under it works")
        XCTAssertFalse(can("t2", [pane("a", "t1", "idle"), pane("b", "t2", "idle")], under: ["t2": "t1"]), "it goes with its lead")
        XCTAssertFalse(can("t1", [pane("a", "t1", "idle")], leads: ["a"]), "its lead chat is running")
        XCTAssertTrue(can("t1", [pane("a", "t1", "blocked", ["usage_limit": ["message": "Limit reached"]])]), "out of quota, it has stopped")
    }

    func testLaterOffersAnHourTonightAndTomorrowMorning() {
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = TimeZone(identifier: "Asia/Shanghai")!
        let morning = cal.date(from: DateComponents(year: 2026, month: 11, day: 15, hour: 10))!
        let choices = LaterChoice.all(from: morning, calendar: cal)
        XCTAssertEqual(choices.count, 3)
        XCTAssertEqual(choices[0].date, morning.addingTimeInterval(3600))
        XCTAssertEqual(cal.component(.hour, from: choices[1].date), 20)
        XCTAssertEqual(cal.component(.day, from: choices[2].date), 16)
        XCTAssertEqual(cal.component(.hour, from: choices[2].date), 9)
        // Late in the evening, this evening is gone.
        let late = cal.date(from: DateComponents(year: 2026, month: 11, day: 15, hour: 19))!
        XCTAssertEqual(LaterChoice.all(from: late, calendar: cal).count, 2)
    }

    func testSnoozedPaneParsedAndExcludedFromNeedsYou() {
        let futureMs = (Date().timeIntervalSince1970 + 2 * 3600 + 15 * 60) * 1000
        let snoozed: JSONValue = .object([
            "pane_id": "s1",
            "workspace_id": "w1",
            "tab_id": "t2",
            "agent": "codex",
            "agent_status": "blocked",
            "blocked_kind": "usage_limit",
            "usage_limit": .object([
                "message": "You've hit your usage limit",
                "reset_text": "3:06 PM",
                "reset_at": .number(futureMs - 30_000),
            ]),
            "scheduled_resume": .object([
                "send_at": .number(futureMs),
                "text": "Continue",
                "auto": .bool(true),
                "reason": "usage_limit",
            ]),
        ])
        let snap = HerdrSnapshot(Self.snapshot([Self.asking, snoozed])["snapshot"]!)
        let p = snap.pane("s1")
        XCTAssertNotNil(p)
        XCTAssertEqual(p?.blockedKind, "usage_limit")
        XCTAssertEqual(p?.usageLimit?.resetText, "3:06 PM")
        XCTAssertEqual(p?.scheduledResume?.auto, true)
        XCTAssertEqual(p?.scheduledResume?.reason, "usage_limit")
        XCTAssertEqual(p?.isSnoozed(), true)
        XCTAssertEqual(snap.needsYou.map(\.id), ["a"])

        let now = Date(timeIntervalSince1970: 1_797_339_600)
        XCTAssertEqual(HerdrSnoozeFormat.countdown(until: now.addingTimeInterval(2 * 3600 + 15 * 60), now: now), "2h 15m")
        XCTAssertEqual(HerdrSnoozeFormat.countdown(until: now.addingTimeInterval(45 * 60), now: now), "45m")
        XCTAssertEqual(HerdrSnoozeFormat.countdown(until: now.addingTimeInterval(30), now: now), "30s")
        XCTAssertEqual(HerdrSnoozeFormat.countdown(until: now.addingTimeInterval(27 * 3600), now: now), "1d 3h")
    }

    /// Codex's transcript says "gpt-6.3-astra" for a gateway's
    /// "gate-one/codex/gpt-6.3-astra"; a level goes out with the listed name.
    func testCodexEffortKeepsTheGatewayPrefix() {
        let one = AgentLaunchModel(id: "gate-one/codex/gpt-6.3-astra", label: "Astra", group: nil, efforts: ["low", "ultra"])
        let two = AgentLaunchModel(id: "gate-two/gpt-6.3-astra", label: "Astra", group: nil, efforts: ["low"])
        func sent(_ launch: AgentLaunch?, _ model: String?) -> String? {
            AgentPickerState.effortCommand(agent: "codex", level: "ultra", currentModel: AgentPickerState.listedName(model, in: launch))
        }
        let listed = "/model gate-one/codex/gpt-6.3-astra --reasoning=ultra"
        XCTAssertEqual(sent(AgentLaunch(models: [one], efforts: ["low"]), "gpt-6.3-astra"), listed)
        XCTAssertEqual(sent(AgentLaunch(models: [one], efforts: ["low"]), "gate-one/codex/gpt-6.3-astra"), listed)
        // Two gateways have it and nothing says which: as the transcript has it.
        XCTAssertEqual(sent(AgentLaunch(models: [two, one], efforts: ["low"]), "gpt-6.3-astra"), "/model gpt-6.3-astra --reasoning=ultra")
        XCTAssertEqual(sent(nil, "gpt-6.3-astra"), "/model gpt-6.3-astra --reasoning=ultra")
        XCTAssertEqual(sent(nil, nil), "/model --reasoning=ultra")
    }

    func testUnifiedRunningModelSwitchAndPiProxyEfforts() {
        let launch = AgentLaunch(
            models: [
                AgentLaunchModel(
                    id: "magpie/workbuddy-ai/deepseek-v4.1-flash",
                    label: "workbuddy-ai/deepseek-v4.1-flash",
                    group: "magpie",
                    efforts: ["off", "low", "high", "max"]
                ),
            ],
            efforts: AgentPickerState.piEfforts
        )
        XCTAssertEqual(
            AgentPickerState.matchInCatalog("workbuddy-ai/deepseek-v4.1-flash", in: launch),
            "magpie/workbuddy-ai/deepseek-v4.1-flash"
        )
        let settings = HerdrAgentSettings(model: "workbuddy-ai/deepseek-v4.1-flash", effort: "high")
        let state = AgentPickerState.unifiedRunning(settings, agent: "pi", launch: launch)
        XCTAssertEqual(state.model, "magpie/workbuddy-ai/deepseek-v4.1-flash")
        XCTAssertEqual(state.efforts, ["off", "low", "high", "max"])

        XCTAssertEqual(AgentPickerState.modelCommand(agent: "pi", id: "magpie/workbuddy-ai/deepseek-v4.1-flash", custom: false), "/model magpie/workbuddy-ai/deepseek-v4.1-flash")
        XCTAssertEqual(AgentPickerState.effortCommand(agent: "pi", level: "high", currentModel: nil), "/thinking high")
        XCTAssertEqual(AgentPickerState.modelCommand(agent: "omp", id: "magpie/workbuddy-ai/deepseek-v4.1-flash", custom: false), "/switch magpie/workbuddy-ai/deepseek-v4.1-flash")
        XCTAssertEqual(AgentPickerState.effortCommand(agent: "omp", level: "xhigh", currentModel: nil), "/effort xhigh")
        XCTAssertEqual(AgentPickerState.effortCommand(agent: "codex", level: "high", currentModel: "gpt-6.2-sol"), "/model gpt-6.2-sol --reasoning=high")
        XCTAssertTrue(AgentPickerState.supportsMidChatSwitch("pi"))
        XCTAssertTrue(AgentPickerState.supportsMidChatSwitch("omp"))
        XCTAssertTrue(AgentPickerState.supportsMidChatSwitch("codex"))
        XCTAssertTrue(AgentPickerState.supportsMidChatSwitch("grok"))
        XCTAssertTrue(AgentPickerState.supportsMidChatSwitch("codebuddy"))
    }
}

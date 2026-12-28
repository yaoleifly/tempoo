import XCTest
@testable import Alma

/// OpenCode's model and level (X: @elespitter): a new chat starts on the
/// picked ones, and a running chat is switched by the computer, where it
/// says it can (AgentLaunch.canSwitch).
@MainActor
final class OpencodeModelTests: XCTestCase {
    /// The simulator may run in another language.
    private func L(_ s: String.LocalizationValue) -> String { String(localized: s) }
    private func json(_ s: String) -> JSONValue { JSONValue.parse(Data(s.utf8))! }

    /// OpenCode 2's answer; `more` goes on its end.
    private func two(_ more: String = #","switch":true"#) -> AgentLaunch {
        AgentLaunch(json("""
        {"models":[{"id":"anthropic/claude-opus-5-5","label":"Claude Opus 5.5","group":"anthropic","efforts":["low","high","max"]},
                   {"id":"work/claude-opus-5-5","label":"Opus at work","group":"work","efforts":["high"]},
                   {"id":"openrouter/z-ai/glm-5","label":"GLM 5","group":"openrouter","efforts":[]}],
         "efforts":[],"launch":{"model":["--model","{model}"],"effort":["--variant","{effort}"]}\(more)}
        """))
    }

    private func settings(_ s: String) -> HerdrAgentSettings { HerdrAgentSettings(json(s)) }

    private func running(_ s: String, _ launch: AgentLaunch? = nil) -> AgentPickerState? {
        AgentPickerState.midChat(settings(s), agent: "opencode", launch: launch ?? two())
    }

    func testANewChatStartsOnThePickedModelAndLevel() throws {
        let name = "OpencodeModelTests-\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: name))
        defer { defaults.removePersistentDomain(forName: name) }
        let picker = AgentLaunchPicker(agent: .opencode, defaults: defaults, launch: two())
        XCTAssertTrue(picker.shown)
        XCTAssertTrue(picker.showsModel)
        XCTAssertEqual(picker.args, [])
        XCTAssertEqual(picker.state.efforts, [], "no model picked, no levels: they are each model's own")
        picker.choose(model: "anthropic/claude-opus-5-5")
        XCTAssertEqual(picker.state.modelName, "Claude Opus 5.5")
        XCTAssertEqual(picker.state.efforts, ["low", "high", "max"])
        XCTAssertTrue(picker.state.offersDefaultEffort)
        XCTAssertNil(picker.state.effort)
        picker.choose(effort: "high")
        XCTAssertEqual(picker.args, ["--model", "anthropic/claude-opus-5-5", "--variant", "high"])
        picker.choose(effort: nil)
        XCTAssertEqual(picker.args, ["--model", "anthropic/claude-opus-5-5"], "Default is a way back from a level")
        picker.choose(effort: "high")
        picker.choose(model: "openrouter/z-ai/glm-5")
        XCTAssertEqual(picker.args, ["--model", "openrouter/z-ai/glm-5"], "a model without levels takes none")
    }

    /// OpenCode 1's has no levels, and a model of the config the list
    /// doesn't hold shows without its provider.
    func testANewChatOnOpenCodeOne() throws {
        let name = "OpencodeModelTests-\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: name))
        defer { defaults.removePersistentDomain(forName: name) }
        let one = AgentLaunch(json("""
        {"models":[{"id":"anthropic/claude-opus-5-5","label":"claude-opus-5-5","group":"anthropic"}],
         "efforts":[],"launch":{"model":["--model","{model}"]},"current":{"model":"mine/big-pickle"}}
        """))
        let picker = AgentLaunchPicker(agent: .opencode, defaults: defaults, launch: one)
        XCTAssertEqual(picker.state.modelName, "big-pickle")
        picker.choose(model: "anthropic/claude-opus-5-5")
        XCTAssertEqual(picker.args, ["--model", "anthropic/claude-opus-5-5"])
        XCTAssertEqual(picker.state.efforts, [])
    }

    func testARunningChatSwitchesOnlyWhereTheComputerDoesIt() {
        XCTAssertTrue(two().canSwitch)
        XCTAssertFalse(two("").canSwitch)
        let on = #"{"model":"claude-opus-5-5","modelProvider":"anthropic","effort":"high"}"#
        XCTAssertNotNil(running(on))
        XCTAssertNil(running(on, two("")), "an older Alma, or OpenCode 1")
        XCTAssertNil(AgentPickerState.midChat(settings(on), agent: "opencode", launch: nil), "not asked yet")
        XCTAssertNil(AgentPickerState.midChat(settings(on), agent: "opencode", launch: AgentLaunch(json(#"{"models":[],"switch":true}"#))))
        // The others need no such word, list or none: Grok has no built-in
        // commands here, and its button works all the same.
        XCTAssertEqual(AgentCommand.builtIn("grok"), [])
        for a in ["claude", "codex", "agy", "pi", "omp", "grok"] {
            XCTAssertNotNil(AgentPickerState.midChat(settings("{}"), agent: a, launch: nil), a)
        }
        XCTAssertNil(AgentPickerState.midChat(settings("{}"), agent: "amp", launch: two()))
    }

    /// Two providers have the same model: the session's own is checked.
    func testTheProviderCountsFirst() {
        for (provider, name) in [("anthropic", "Claude Opus 5.5"), ("work", "Opus at work")] {
            let s = running(#"{"model":"claude-opus-5-5","modelProvider":"\#(provider)"}"#)
            XCTAssertEqual(s?.model, "\(provider)/claude-opus-5-5")
            XCTAssertEqual(s?.modelName, name)
            XCTAssertNil(s?.unlisted)
        }
        XCTAssertEqual(running(#"{"model":"claude-opus-5-5","modelProvider":"work"}"#)?.efforts, ["high"], "the levels are that model's own")
        // No provider said (an older computer): matched as before.
        XCTAssertNil(running(#"{"model":"claude-opus-5-5"}"#)?.model, "either of two")
        XCTAssertEqual(running(#"{"model":"z-ai/glm-5"}"#)?.model, "openrouter/z-ai/glm-5")
        XCTAssertEqual(running(#"{"model":"z-ai/glm-5"}"#)?.efforts, [], "a model without levels offers none")
    }

    func testAnUnlistedModelShowsWithoutItsProvider() {
        let s = running(#"{"model":"big-pickle","modelProvider":"mine","effort":"high"}"#)
        XCTAssertNil(s?.model)
        XCTAssertEqual(s?.unlisted, "big-pickle")
        XCTAssertEqual(s?.modelName, "big-pickle")
        XCTAssertEqual(s?.efforts, [], "no list of its levels, and none made up")
        // Nothing said by the session yet: the config's, by its bare name.
        XCTAssertEqual(running("{}", two(#","switch":true,"current":{"model":"mine/big-pickle"}"#))?.modelName, "big-pickle")
    }

    /// A session that names its model and no level is on Default, whatever
    /// the config or its start says.
    func testNoLevelIsTheDefaultRow() {
        let launch = two(#","switch":true,"current":{"model":"anthropic/claude-opus-5-5","effort":"max"}"#)
        let s = running(#"{"model":"claude-opus-5-5","modelProvider":"anthropic","models":{"effort":"high"}}"#, launch)
        XCTAssertEqual(s?.offersDefaultEffort, true)
        XCTAssertNil(s?.effort)
        XCTAssertEqual(s?.effortName, L("Default"))
        XCTAssertEqual(s?.efforts, ["low", "high", "max"], "Default is no level of its own")
        XCTAssertEqual(running("{}", launch)?.effort, "max", "before the session says anything, the config's")

        var picked: [String] = []
        let rows = ComposerEffortButton.rows(levels: s?.efforts ?? [], selection: s?.effort,
                                             onDefault: { picked.append("default") }, onSelect: { picked.append($0) })
        XCTAssertEqual(rows.first?.title, L("Default"))
        XCTAssertEqual(rows.map(\.checked), [true, false, false, false])
        rows.forEach { $0.action() }
        XCTAssertEqual(picked, ["default", "max", "high", "low"])
        XCTAssertEqual(ComposerEffortButton.rows(levels: ["low", "high"], selection: "low", onDefault: nil, onSelect: { _ in }).map(\.checked), [false, true])
        // The other agents' levels have no such row.
        XCTAssertEqual(AgentPickerState.midChat(settings(#"{"model":"grok-4.7"}"#), agent: "grok", launch: nil)?.offersDefaultEffort, false)
    }

    func testCommands() throws {
        XCTAssertEqual(AgentPickerState.modelCommand(agent: "opencode", id: "openrouter/z-ai/glm-5", custom: false), "/model openrouter/z-ai/glm-5")
        XCTAssertEqual(AgentPickerState.effortCommand(agent: "opencode", level: "high", currentModel: nil), "/effort high")
        XCTAssertEqual(AgentPickerState.effortCommand(agent: "opencode", level: nil, currentModel: nil), "/effort default")
        XCTAssertNil(AgentPickerState.effortCommand(agent: "grok", level: nil, currentModel: nil))
        XCTAssertEqual(AgentPickerState.defaultEfforts(for: "opencode"), [])

        let pane = try XCTUnwrap(HerdrPane(json(#"{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"opencode"}"#)))
        for m in ["/model openrouter/z-ai/glm-5", "/effort default", " /effort high "] {
            XCTAssertTrue(pane.commandShowsOnScreen(m), m)
            XCTAssertFalse(pane.commandOpensScreen(m, hostSwitches: true), m)
            XCTAssertTrue(pane.commandOpensScreen(m), "\(m): OpenCode's own, where the computer doesn't take it")
        }
        for m in ["/model", "/model ", "/models", "/effort", "/model a b", "/new"] { XCTAssertTrue(pane.commandOpensScreen(m, hostSwitches: true), m) }
        XCTAssertFalse(AgentPickerState.opensPicker("/model", agent: "opencode"), "a bare /model is OpenCode's own")
    }

    /// What was picked shows at once, and a refusal takes it back.
    func testAPickShowsAtOnceAndARefusalTakesItBack() {
        let chat = AgentChatModel(paneID: "w1:p1")
        chat.assume(model: "claude-opus-5-5", provider: "anthropic", effort: "high")
        let before = chat.settings
        chat.assume(picked: "openrouter/z-ai/glm-5", agent: "opencode")
        XCTAssertEqual(chat.settings.model, "z-ai/glm-5")
        XCTAssertEqual(chat.settings.modelProvider, "openrouter")
        chat.takeBack(chat.settings, to: before)
        XCTAssertEqual(chat.settings.model, "claude-opus-5-5")
        XCTAssertEqual(chat.settings.modelProvider, "anthropic")
        chat.assume(level: nil, agent: "opencode")
        XCTAssertNil(chat.settings.effort)
        chat.takeBack(chat.settings, to: before)
        XCTAssertEqual(chat.settings.effort, "high")
        chat.assume(level: nil, agent: "claude")
        XCTAssertEqual(chat.settings.effort, "auto")
    }

    /// The computer's reason is said as it is: nothing went "back in the
    /// field" for a pick.
    func testTheRefusalIsTheComputersOwnWords() {
        let why = "This OpenCode runs on a server of its own. Use /models in its terminal"
        guard case .notSent(let said) = HerdrSendOutcome.of(AgentError(message: why, code: "opencode_model")) else { return XCTFail("sent") }
        XCTAssertEqual(said, why)
        guard case .notSent(let other) = HerdrSendOutcome.of(AgentError(message: "herdr is gone", code: "x")) else { return XCTFail("sent") }
        XCTAssertNotEqual(other, "herdr is gone")
    }
}

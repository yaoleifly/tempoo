import XCTest
@testable import Alma

/// X (@Orz_C): three Magpie routing groups with no name of their own were
/// listed as " · routing group" and the picker showed three identical rows.
/// A blank or source-only name shows the model id in its place.
final class ModelNameTests: XCTestCase {
    private func name(_ id: String, _ name: String?) throws -> String {
        var o: [String: Any] = ["providerId": "magpie", "id": id]
        if let name { o["name"] = name }
        let data = try JSONSerialization.data(withJSONObject: o)
        let json = try XCTUnwrap(JSONValue.parse(String(decoding: data, as: UTF8.self)))
        return try XCTUnwrap(ModelInfo(json)).name
    }

    func testNamelessGroupsShowTheirIds() throws {
        let names = try [
            name("group/fast", " · routing group"),
            name("group/cheap", "· routing group"),
            name("auto/deepseek-flash", " · routing group"),
        ]
        XCTAssertEqual(names, ["fast · routing group", "cheap · routing group", "deepseek-flash · routing group"])
        XCTAssertEqual(Set(names).count, 3)
    }

    func testNamedModelsStayAsListed() throws {
        XCTAssertEqual(try name("opencode-go/deepseek-v4-pro", "DeepSeek V4 Pro · OpenCode Go"), "DeepSeek V4 Pro · OpenCode Go")
        XCTAssertEqual(try name("group/fast", "Fast · routing group"), "Fast · routing group")
    }

    func testBlankNameIsTheId() throws {
        XCTAssertEqual(try name("m", ""), "m")
        XCTAssertEqual(try name("m", "   "), "m")
        XCTAssertEqual(try name("m", nil), "m")
        XCTAssertEqual(try name("group/fast", " · "), "group/fast")
        XCTAssertEqual(try name("opencode-go/x", " · OpenCode Go"), "opencode-go/x · OpenCode Go")
    }

    // X (@iamforu_): the picker cut a Magpie model's "· <source>" off its
    // one line, and models of one name from different vendors read alike.
    private func model(_ id: String, _ name: String, provider: String = "magpie") throws -> ModelInfo {
        let data = try JSONSerialization.data(withJSONObject: ["providerId": provider, "id": id, "name": name])
        return try XCTUnwrap(ModelInfo(XCTUnwrap(JSONValue.parse(String(decoding: data, as: UTF8.self)))))
    }

    func testPickerPutsTheSourceOnItsOwnLine() throws {
        let m = try model("opencode-go/deepseek-v4-pro", "DeepSeek V4 Pro · OpenCode Go")
        let text = ModelPickerView.rowText(m, shared: ModelPickerView.sharedNames([m]))
        XCTAssertEqual(text.title, "DeepSeek V4 Pro")
        XCTAssertEqual(text.detail, "OpenCode Go")
    }

    func testPickerTellsSameNamedModelsApartByID() throws {
        let a = try model("openai/gpt-5", "GPT-5")
        let b = try model("azure/gpt-5", "GPT-5")
        let other = try model("gpt-5", "GPT-5", provider: "openai")
        let lone = try model("anthropic/claude-sonnet-4.5", "Claude Sonnet 4.5")
        let shared = ModelPickerView.sharedNames([a, b, other, lone])
        XCTAssertEqual(ModelPickerView.rowText(a, shared: shared).detail, "openai/gpt-5")
        XCTAssertEqual(ModelPickerView.rowText(b, shared: shared).detail, "azure/gpt-5")
        // Another provider's model of that name is not a twin: its section says which.
        XCTAssertNil(ModelPickerView.rowText(other, shared: shared).detail)
        XCTAssertNil(ModelPickerView.rowText(lone, shared: shared).detail)
    }

    // The composer's button (postmortem/605): the names worked out once for a
    // whole list are what each model said when they were worked out alone.
    func testTheButtonsNamesOfAWholeList() throws {
        let list = [
            try model("openai/gpt-5", "GPT-5"), try model("azure/gpt-5", "GPT-5"),
            try model("gpt-5", "GPT-5", provider: "openai"),
            try model("a/fast", "Fast · Router A"), try model("b/fast", "Fast · Router B"),
            try model("c/slow", "Slow · Router C"), try model("anthropic/claude-sonnet-4.5", "Claude Sonnet 4.5"),
        ]
        let names = ModelPickerView.buttonNames(list)
        XCTAssertEqual(names.count, list.count)
        let shared = ModelPickerView.sharedNames(list)
        for m in list {
            let row = ModelPickerView.rowText(m, shared: shared)
            let twin = list.filter { ModelPickerView.rowText($0, shared: shared).title == row.title }.count > 1
            XCTAssertEqual(names[m.id], .init(title: row.title, detail: twin ? row.detail : nil), m.id)
        }
        XCTAssertEqual(names[list[3].id], .init(title: "Fast", detail: "Router A"))
        XCTAssertEqual(names[list[5].id], .init(title: "Slow", detail: nil))
    }

    @MainActor func testANewListOfModelsGetsNewNames() throws {
        let app = AppModel()
        let alone = try model("a/fast", "Fast · Router A")
        app.devSeedModels([alone], selected: alone.id, effort: "")
        XCTAssertEqual(app.modelName(alone.id), .init(title: "Fast", detail: nil))
        XCTAssertNil(app.modelName("b/fast"))
        app.devSeedModels([alone, try model("b/fast", "Fast · Router B")], selected: alone.id, effort: "")
        XCTAssertEqual(app.modelName(alone.id), .init(title: "Fast", detail: "Router A"))
    }

    // Discord (jjb): every row of a Fireworks provider read
    // "accounts/fireworks/routers/deep…", so its models could not be told apart.
    func testAResourcePathIsDropped() {
        for (name, id, want) in [
            ("", "accounts/fireworks/models/deepseek-v4p1-flash-1017", "deepseek-v4p1-flash-1017"),
            ("", "accounts/fireworks/routers/deepseek-v4p1-flash-1017", "deepseek-v4p1-flash-1017 · router"),
            ("accounts/fireworks/models/kimi-k3", "accounts/fireworks/models/kimi-k3", "kimi-k3"),
            ("accounts/fireworks/models/kimi-k3 · Fireworks", "fireworks/kimi-k3", "kimi-k3 · Fireworks"),
            (" · Fireworks", "accounts/fireworks/models/kimi-k3", "kimi-k3 · Fireworks"),
            ("Kimi K3", "accounts/fireworks/models/kimi-k3", "Kimi K3"),
            ("", "accounts/me/models/my-tune", "me/my-tune"),
            ("", "accounts/me/models/a/b", "me/a/b"),
            ("", "accounts/fireworks", "accounts/fireworks"),
            ("", "accounts/fireworks/models/", "accounts/fireworks/models/"),
            ("", "accounts/fireworks/users/x", "accounts/fireworks/users/x"),
            ("", "deepseek/deepseek-v4", "deepseek/deepseek-v4"),
        ] {
            XCTAssertEqual(ModelInfo.displayName(name, id: id), want)
        }
    }

    func testPickerPutsRouterOnItsOwnLine() throws {
        let m = try model("accounts/fireworks/routers/deepseek-v4p1", "")
        let text = ModelPickerView.rowText(m, shared: ModelPickerView.sharedNames([m]))
        XCTAssertEqual(text.title, "deepseek-v4p1")
        XCTAssertEqual(text.detail, "router")
    }
}

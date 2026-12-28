import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// What Alma writes to a lead or a commander is a chip, never a bubble of
/// the user's (RelayNote.swift). The same texts as relay_note_test.go.
@MainActor
final class RelayNoteTests: XCTestCase {
    static let one = "<lead-report> A thread of yours stopped.\n\n#1 \"小明：接口核对\" (Claude Code) finished.\nIts last reply:\n两个接口都对上了，**12 个用例全部通过**。\n\n- `go test ./api` 通过\n- 没有动数据库\nPR #7 open, CI passed (https://github.com/me/app/pull/7).\n\nNo other thread is working.\nDecide what comes next. A thread that says it is done without saying what it ran and what that showed goes back (`alma lead send #n`). </lead-report>"
    static let two = "<lead-report> 2 threads of yours stopped.\n\n#1 \"Bolt: the battle panel (desktop)\" (Codex on my.local) needs the user (a permission prompt or a question).\nIts last reply:\nThe panel is drawn.\nIt asks the user:\nMay I delete the old one?\n\n#2 \"Cleo: \"quoted\" title\" (Alma) stopped with an error.\n\n1 other thread is still working.\nDecide what comes next. </lead-report>"
    static let tell = "<legion-op id=\"op_1\">\nBolt failed. Standing orders say halt: tell no member anything new.\n</legion-op>\n\n<legion-op id=\"op_1\">\nThe user lifted the pause: carry on.\n</legion-op>"
    static let brief = "<legion-op id=\"op_1\">\nYou command the squad \"First Squad\" (formation: line) in /Users/me/app.\n\nTask: tidy the API\n</legion-op>"

    private func w(_ en: String, _ zh: String) -> String {
        Bundle.main.preferredLocalizations.first?.hasPrefix("zh") == true ? zh : en
    }

    private func message(_ texts: [String], role: String = "user", file: Bool = false) -> ChatMessage {
        var parts: [JSONValue] = texts.map { .object(["type": .string("text"), "text": .string($0)]) }
        if file { parts.append(.object(["type": .string("file"), "mediaType": .string("image/png"), "url": .string("data:,")])) }
        return ChatMessage(.object([
            "id": .string("m\(texts.hashValue)"), "threadId": .string("t1"), "createdAt": .string("2026-12-26T08:00:00Z"),
            "message": .object(["role": .string(role), "parts": .array(parts)]),
        ]))!
    }

    func testReports() throws {
        let one = try XCTUnwrap(RelayNote.of(Self.one))
        XCTAssertEqual(one.threads.map(\.title), ["小明：接口核对"])
        XCTAssertEqual(one.threads[0].state, .done)
        XCTAssertTrue(one.threads[0].body.hasPrefix("两个接口都对上了"), one.threads[0].body)
        XCTAssertTrue(one.threads[0].body.hasSuffix("\n\nPR #7 open, CI passed (https://github.com/me/app/pull/7)."), one.threads[0].body)
        XCTAssertFalse(one.threads[0].body.contains("No other thread"))
        XCTAssertFalse(one.threads[0].body.contains("Decide what"))
        XCTAssertEqual(one.title, "小明：接口核对 · " + w("Done", "已完成"))

        let two = try XCTUnwrap(RelayNote.of("\n" + Self.two + "\n"))
        XCTAssertEqual(two.threads.map(\.title), ["Bolt: the battle panel (desktop)", "Cleo: \"quoted\" title"])
        XCTAssertEqual(two.threads.map(\.state), [.needsYou, .error])
        XCTAssertEqual(two.threads.map(\.number), ["1", "2"])
        XCTAssertEqual(two.threads[0].body, "The panel is drawn.\n\nMay I delete the old one?")
        XCTAssertEqual(two.threads[1].body, "")
        XCTAssertEqual(two.title, w("2 threads reported", "2 个线程有了结果"))

        let other = try XCTUnwrap(RelayNote.of("<lead-report> Something new.\nMore. </lead-report>"))
        XCTAssertEqual(other.body, "Something new.\nMore.")
        XCTAssertEqual(other.title, w("Thread report", "线程回报"))
    }

    func testOperations() throws {
        let tell = try XCTUnwrap(RelayNote.of(Self.tell))
        XCTAssertEqual(tell.body, "Bolt failed. Standing orders say halt: tell no member anything new.\n\nThe user lifted the pause: carry on.")
        XCTAssertEqual(tell.title, w("Operation update", "行动通知"))
        let brief = try XCTUnwrap(RelayNote.of(Self.brief))
        XCTAssertTrue(brief.isBrief)
        XCTAssertEqual(brief.title, w("Operation brief", "作战简报"))
    }

    /// Anything the user typed stays theirs.
    func testWordsOfTheUser() {
        for s in ["plain", "", "why <lead-report>?", Self.one + "\nwhat is this", "see " + Self.one,
                  Self.tell + "\nand go on", "<legion-op id=\"op_1\">\nnever closed"] {
            XCTAssertNil(RelayNote.of(s), s)
        }
        XCTAssertNotNil(RelayNote.of(message([Self.one])))
        XCTAssertNil(RelayNote.of(message([Self.one], role: "assistant")))
        XCTAssertNil(RelayNote.of(message([Self.one], file: true)))
        XCTAssertNil(RelayNote.of(message([Self.tell, Self.tell])))
    }

    /// The rail's list has a message's first 400 characters.
    func testCutShort() {
        let long = String(repeating: "words ", count: 40)
        XCTAssertEqual(RelayNote.shown(String(Self.one.prefix(120))), "小明：接口核对 · " + w("Done", "已完成"))
        XCTAssertEqual(RelayNote.shown(String(Self.two.prefix(120))), w("2 threads reported", "2 个线程有了结果"))
        XCTAssertEqual(RelayNote.shown("<legion-op id=\"op_1\">\nBolt failed. " + long), w("Operation update", "行动通知"))
        XCTAssertEqual(RelayNote.shown("<legion-op id=\"op_1\">\nYou command the squad \"First Squad\" " + long), w("Operation brief", "作战简报"))
        XCTAssertEqual(RelayNote.shown("<lead-report> A thread of yours stopped.\n\n#1 \"A title cut in the mid"), w("Thread report", "线程回报"))
        for s in ["why <lead-report>?", "<lead-report> is a tag I saw", Self.one + "\nwhat is this", Self.tell + "\nand go on"] {
            XCTAssertEqual(RelayNote.shown(s), s)
        }
        XCTAssertEqual(TurnRailMark(id: "a", text: Self.two).text, w("2 threads reported", "2 个线程有了结果"))
    }

    /// Both chats, closed and opened, light and dark: for the eye.
    func testShots() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let dir = "/tmp/relay-note"
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let folds = RowFolds()
        for id in ["o1", "o2"] { folds.open["\(id)/relay"] = true }
        func item(_ id: String, _ kind: String, _ text: String) -> HerdrChatItem? {
            HerdrChatItem(.object(["id": .string(id), "kind": .string(kind), "text": .string(text)]))
        }
        let items = [
            item("u1", "user", "把接口核对一遍"), item("c1", "user", Self.brief), item("o1", "user", Self.two),
            item("o2", "user", Self.one), item("a1", "assistant", "两个线程都有结果了。"),
        ].compactMap { $0 }
        XCTAssertEqual(items.count, 5)
        let alma = [message(["Tidy the API"]), message([Self.brief]), message([Self.one]), message([Self.two])]
        for style in [UIUserInterfaceStyle.light, .dark] {
            for (name, view) in [
                ("agent", AnyView(VStack(spacing: 14) { ForEach(items, id: \.id) { AgentChatItemView(item: $0) } }.padding(.horizontal, 16))),
                ("alma", AnyView(VStack(spacing: 14) { ForEach(alma) { MessageRow(message: $0, isLast: false, generating: false) } })),
            ] {
                let window = UIWindow(windowScene: scene)
                window.overrideUserInterfaceStyle = style
                window.frame = CGRect(x: 0, y: 0, width: 393, height: 760)
                window.rootViewController = UIHostingController(rootView: VStack { view; Spacer(minLength: 0) }
                    .padding(.top, 20)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Theme.Surface.background)
                    .environment(\.rowFolds, folds))
                window.makeKeyAndVisible()
                RunLoop.main.run(until: Date().addingTimeInterval(0.6))
                window.layoutIfNeeded()
                let img = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
                try? img.pngData()?.write(to: URL(fileURLWithPath: "\(dir)/\(name)-\(style == .dark ? "dark" : "light").png"))
                window.isHidden = true
            }
        }
    }
}

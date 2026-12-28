import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A picked prompt with a {{blank}} waits in the field with the first one
/// selected; one without is sent as before (Discord: IceCodeNew).
@MainActor
final class PromptBlankTests: XCTestCase {
    private func prompt(_ content: String) throws -> PromptInfo {
        try XCTUnwrap(PromptInfo(.object(["id": .string("p"), "name": .string("n"), "content": .string(content)])))
    }

    private func blank(of prompt: String, in text: String) -> String? {
        PromptBlank.first(of: prompt, in: text).map { (text as NSString).substring(with: $0) }
    }

    func testTheFirstBlankIsFound() {
        XCTAssertEqual(PromptBlank.first(of: "fix {{file}} on {{branch}}", in: "fix {{file}} on {{branch}}"), NSRange(location: 4, length: 8))
    }

    /// A text view counts UTF-16 units: the emoji are two and eleven, each
    /// of the Chinese characters one.
    func testEmojiAndChineseBeforeTheBlank() {
        let text = "😀👨‍👩‍👧‍👦清理 {{branch name}} 分支"
        XCTAssertEqual(PromptBlank.first(of: text, in: text), NSRange(location: 16, length: 15))
        XCTAssertEqual(blank(of: "清理 {{分支}}", in: "请🙏 清理 {{分支}}"), "{{分支}}")
    }

    func testABlankTypedBeforeThePromptIsNotItsOwn() {
        XCTAssertEqual(PromptBlank.first(of: "b {{two}}\n", in: "a {{one}} b {{two}}\n"), NSRange(location: 12, length: 7))
    }

    func testWhatIsNoBlank() {
        for t in ["", "  \n", "no blank", "{{}}", "{one}", "{{a\nb}}", "{{" + String(repeating: "x", count: 81) + "}}"] {
            XCTAssertNil(PromptBlank.first(of: t, in: t), t)
        }
        XCTAssertNil(PromptBlank.first(of: "{{a}}", in: "something else"))
    }

    func testAPickedPromptTakesTheRunsPlace() throws {
        let at = try XCTUnwrap(ComposerTrigger.detect(in: "👍 please /rev"))
        let waits = PickedPrompt(try prompt("review {{file}}"), in: "👍 please /rev now", at: at)
        XCTAssertEqual(waits.text, "👍 please review {{file}} now")
        XCTAssertEqual(waits.blank?.range, NSRange(location: 17, length: 8))
        let twice = PickedPrompt(try prompt("review {{file}}"), in: "/rev review {{file}}", at: .slash(query: "rev", start: 0))
        XCTAssertEqual(twice.blank?.range, NSRange(location: 7, length: 8), "the one just picked")
        let sent = PickedPrompt(try prompt("review the diff"), in: "👍 please /rev", at: at)
        XCTAssertEqual(sent.text, "👍 please review the diff")
        XCTAssertNil(sent.blank, "without a blank it is sent")
    }

    /// Picked inside a draft, one without a blank isn't sent with the rest
    /// of the draft unfinished: it waits, and the next blank is selected.
    func testAPromptPickedInsideADraftWaits() throws {
        let at = ComposerTrigger.slash(query: "ti", start: 9)
        let next = PickedPrompt(try prompt("Tidy the diff"), in: "👍 Review /ti on {{branch}} by {{day}}", at: at)
        XCTAssertEqual(next.text, "👍 Review Tidy the diff on {{branch}} by {{day}}")
        XCTAssertEqual(next.blank?.text, next.text)
        XCTAssertEqual((next.text as NSString).substring(with: try XCTUnwrap(next.blank).range), "{{branch}}")
        let caret = PickedPrompt(try prompt("Tidy the diff"), in: "👍 Review /ti now", at: at)
        XCTAssertEqual(caret.text, "👍 Review Tidy the diff now")
        XCTAssertEqual(caret.blank?.range, NSRange(location: 23, length: 0), "after the prompt")
        // A reference in it is a chip, as in any text that waits.
        let chip = PickedPrompt(try prompt("Compare @[main.go](alma://file/m)"), in: "/ti\n{{file}}", at: .slash(query: "ti", start: 0))
        XCTAssertEqual(chip.text, "Compare @main.go\n{{file}}")
        XCTAssertEqual(chip.references.map(\.label), ["main.go"])
        XCTAssertEqual(chip.blank?.range, NSRange(location: 17, length: 8))
    }

    /// The caret stops behind a prompt that ends in a "/" or "@" word: that
    /// is no list being asked for.
    func testAPromptsOwnLastWordOpensNoList() throws {
        func run(_ content: String, _ tail: String = " now") throws -> ComposerTrigger? {
            PickedPrompt(try prompt(content), in: "👍 /ti" + tail, at: .slash(query: "ti", start: 2)).run
        }
        XCTAssertEqual(try run("Then run /review"), .slash(query: "review", start: 11))
        XCTAssertEqual(try run("Ask @alice about it"), .at(query: "alice about it", start: 6))
        XCTAssertNil(try run("Tidy the diff"))
        XCTAssertNil(try run("Then run /review", " {{file}}"), "a blank is selected")
        XCTAssertNil(try run("Then run /review", ""), "sent")
    }

    /// Its references are chips; the selection is for the text with them.
    func testAPickedPromptsReferences() throws {
        let picked = PickedPrompt(try prompt("Compare @[main.go](alma://file/m) with {{file}}"), in: "/", at: .slash(query: "", start: 0))
        XCTAssertEqual(picked.text, "Compare @main.go with {{file}}")
        XCTAssertEqual(picked.references.map(\.label), ["main.go"])
        XCTAssertEqual((picked.text as NSString).substring(with: try XCTUnwrap(picked.blank).range), "{{file}}")
    }

    /// As on the desktop (cmpSlashJoinTail).
    func testWhatFollowsAPickStays() {
        let (head, tail) = ComposerTrigger.at(query: "no", start: 4).around("ask @no briefly")
        XCTAssertEqual(head, "ask "); XCTAssertEqual(tail, " briefly")
        XCTAssertEqual(ComposerTrigger.join("a ", " b"), "a b")
        XCTAssertEqual(ComposerTrigger.join("a", "b"), "a b")
        XCTAssertEqual(ComposerTrigger.join("a", "\nb"), "a\nb")
        XCTAssertEqual(ComposerTrigger.join("", "b"), "b")
        XCTAssertEqual(ComposerTrigger.join("a ", ""), "a ")
    }

    /// The caret goes to the head's length: past the line break if the
    /// pick's space were dropped there.
    func testAPickAtTheEndOfALineKeepsItsSpace() {
        XCTAssertEqual(ComposerTrigger.join("a ", "\nb"), "a \nb")
        XCTAssertEqual(ComposerTrigger.join("a ", "\r\nb"), "a \r\nb")
        XCTAssertEqual(ComposerTrigger.join("a ", "\tb"), "a\tb")
    }

    /// Picking a skill turns it on or off, so its token goes wherever it
    /// stands: added again, the text would show a skill that is off.
    func testAPickedSkillsTokenIsFoundOnBothSidesOfTheCaret() throws {
        let skill = try XCTUnwrap(SkillInfo(.object(["id": .string("d"), "name": .string("design")])))
        func pick(_ draft: String, _ start: Int) -> String {
            let (head, tail) = ComposerTrigger.slash(query: "des", start: start).around(draft)
            let picked = ComposerSkills.toggle(skill, head: head, tail: tail)
            return ComposerTrigger.join(picked.head, picked.tail)
        }
        XCTAssertEqual(pick("/des <design> fix the page", 0), "fix the page")
        XCTAssertEqual(pick("fix /des the <design> page", 4), "fix the page")
        XCTAssertEqual(pick("<design> fix /des the page", 13), "fix the page")
        XCTAssertEqual(pick("fix /des the page", 4), "fix <design> the page")
        XCTAssertEqual(pick("/des", 0), "<design> ")
        // Only the token and one space go, not line breaks or indents.
        XCTAssertEqual(pick("/des look\n<design> fix it", 0), "look\nfix it")
        XCTAssertEqual(pick("/des look\r\n<design> fix it", 0), "look\r\nfix it")
        XCTAssertEqual(pick("/des <design> fix\n    a  = 1", 0), "fix\n    a  = 1")
        XCTAssertEqual(pick("    a <design>\n    /des b", 19), "    a\n    b")
        XCTAssertEqual(pick("/des a <design> <design> b", 0), "a b")
        XCTAssertEqual(pick("/des if x:\n\t<design> y", 0), "if x:\n\ty")
    }

    /// A mention typed over the blank is looked for by itself, not with the
    /// rest of the prompt; the selected blank opens no list.
    func testAMentionInTheBlankIsReadUpToTheCaret() throws {
        let page = Page(), caret = FieldCaret()
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: ChatHost(page: page, caret: caret))
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        spin(0.3)
        let field = try XCTUnwrap(find(window))
        XCTAssertTrue(field.becomeFirstResponder())
        XCTAssertEqual(caret.head(of: "not in the field", pending: nil), "not in the field")
        page.text = "Ask @{{person}} about 👍"
        page.selection = FieldSelection(blankOf: page.text, in: page.text)
        XCTAssertNil(caret.head(of: page.text, pending: page.selection), "before the field has it")
        spin { field.selectedRange.length == 10 }
        XCTAssertNil(caret.head(of: page.text, pending: page.selection))
        field.insertText("@")
        spin { page.text == "Ask @@ about 👍" }
        XCTAssertEqual(caret.head(of: page.text, pending: page.selection), "Ask @@")
        let between = FieldSelection(text: page.text, range: NSRange(location: 4, length: 0))
        XCTAssertEqual(caret.head(of: page.text, pending: between), "Ask ", "where the caret is about to go")
    }

    private final class Page: ObservableObject {
        @Published var text = ""
        @Published var selection: FieldSelection?
        @Published var tick = 0
    }

    private struct ChatHost: View {
        @ObservedObject var page: Page
        var caret: FieldCaret?
        var body: some View {
            ChatComposerField(text: $page.text, accessibilityLabel: "Message \(page.tick)", selection: page.selection, caret: caret, onPastePayloads: { _ in })
        }
    }

    private struct AgentHost: View {
        @ObservedObject var page: Page
        var body: some View {
            AgentComposerField(text: $page.text, placeholder: "Message \(page.tick)", selection: page.selection, onPasteImages: { _ in })
        }
    }

    private func find(_ v: UIView) -> PastingTextView? { (v as? PastingTextView) ?? v.subviews.lazy.compactMap { self.find($0) }.first }

    private func spin(_ s: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(s)) }

    /// The first keyboard on a new simulator can hold the main thread past a
    /// short fixed wait.
    private func spin(until done: () -> Bool) {
        let end = Date().addingTimeInterval(10)
        while !done(), Date() < end { spin(0.02) }
    }

    private func withComposer(_ check: (ThreadModel, PastingTextView) throws -> Void) throws {
        let app = AppModel()
        let model = ThreadModel(threadId: UUID().uuidString, app: app)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: ComposerView(model: model).environment(app))
        window.makeKeyAndVisible()
        defer {
            window.isHidden = true
            ComposerDrafts.save(model.threadId, "", mac: model.mac)
        }
        spin { self.find(window) != nil }
        let field = try XCTUnwrap(find(window))
        XCTAssertTrue(field.becomeFirstResponder())
        try check(model, field)
    }

    /// Escape is consumed only while a list is open. Return sends the edit
    /// and restores the draft without an intervening empty-field update.
    func testSendingAnEditDoesNotCloseTheDraftsMention() throws {
        try withComposer { model, field in
            model.devTurn = true
            field.insertText("@draft")
            spin { ComposerDrafts.load(model.threadId, mac: model.mac) == "@draft" }
            XCTAssertEqual(field.onEscape?(), true)
            model.beginEdit(ChatMessage(optimisticId: "old", threadId: model.threadId, text: "@edit", files: []))
            spin { field.text == "@edit" }
            XCTAssertEqual(field.text, "@edit")
            XCTAssertEqual(field.onEscape?(), true)
            field.hardwareReturn = true
            XCTAssertEqual(field.delegate?.textView?(field, shouldChangeTextIn: field.selectedRange, replacementText: "\n"), false)
            spin { model.editing == nil && field.text == "@draft" }
            XCTAssertNil(model.editing)
            XCTAssertEqual(field.text, "@draft")
            // With the keyboard put away after the send, focus loss must
            // not count as closing a list on the restored draft.
            XCTAssertTrue(field.resignFirstResponder())
            spin { !model.composerFocused || field.isFirstResponder }
            XCTAssertTrue(field.becomeFirstResponder())
            field.insertText("s")
            spin { ComposerDrafts.load(model.threadId, mac: model.mac) == "@drafts" }
            XCTAssertEqual(field.text, "@drafts")
            XCTAssertEqual(field.onEscape?(), true, "the restored draft offers mentions again")
        }
    }

    func testReplacingTheClosedMentionStartsANewSearch() throws {
        try withComposer { model, field in
            @MainActor func type(_ words: String, expecting text: String) {
                XCTAssertEqual(field.delegate?.textView?(field, shouldChangeTextIn: field.selectedRange, replacementText: words), true)
                field.insertText(words)
                spin { ComposerDrafts.load(model.threadId, mac: model.mac) == text }
                XCTAssertEqual(field.text, text)
            }
            type("😀 @ed", expecting: "😀 @ed")
            XCTAssertEqual(field.onEscape?(), true)
            type("it", expecting: "😀 @edit")
            XCTAssertEqual(field.onEscape?(), false, "still the same word")
            field.selectedRange = NSRange(location: 3, length: 5)
            type("@draft", expecting: "😀 @draft")
            XCTAssertEqual(field.onEscape?(), true, "a different word at the same offset")
        }
    }

    private func check(_ page: Page, _ root: some View) throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: root)
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        spin(0.3)
        let field = try XCTUnwrap(find(window))
        XCTAssertTrue(field.becomeFirstResponder())
        field.insertText("/re")
        spin { page.text == "/re" }
        page.text = "😀 fix {{file}} on {{branch}}"
        page.selection = FieldSelection(blankOf: "fix {{file}} on {{branch}}", in: page.text)
        spin { field.selectedRange.length == 8 }
        XCTAssertEqual(field.selectedRange, NSRange(location: 7, length: 8))

        // Moved by the reader, it stays where it was put.
        field.selectedRange = NSRange(location: 0, length: 0)
        page.tick += 1
        spin(0.3)
        XCTAssertEqual(field.selectedRange, NSRange(location: 0, length: 0), "selected once")

        page.selection = FieldSelection(blankOf: page.text, in: page.text)
        spin { field.selectedRange.length == 8 }
        XCTAssertEqual(field.selectedRange, NSRange(location: 7, length: 8), "picked again, the text the same")
        field.insertText("a.swift")
        spin { page.text.contains("a.swift") }
        XCTAssertEqual(page.text, "😀 fix a.swift on {{branch}}")
        XCTAssertEqual(field.selectedRange, NSRange(location: 14, length: 0))
    }

    func testTheChatsFieldSelectsItOnce() throws {
        let page = Page()
        try check(page, ChatHost(page: page))
    }

    func testTheAgentsFieldSelectsItOnce() throws {
        let page = Page()
        try check(page, AgentHost(page: page))
    }

    /// One name, a command and a prompt: the agent page's "/" list has both.
    func testCommandsAndPromptsAreBothListed() throws {
        let commands = AgentCommand.matching("rev", in: [AgentCommand("compact", ""), AgentCommand("review", "Look it over")])
        XCTAssertEqual(commands.map(\.name), ["review"])
        func named(_ id: String, _ name: String, _ content: String) throws -> PromptInfo {
            try XCTUnwrap(PromptInfo(.object(["id": .string(id), "name": .string(name), "content": .string(content)])))
        }
        let all = try [named("1", "ship", "commit, then review it"), named("2", "Review", "review {{file}}"), named("3", "tidy", "clean up")]
        XCTAssertEqual(PromptInfo.matching("rev", in: all).map(\.id), ["2", "1"], "by name, then by what it says")
        XCTAssertEqual(PromptInfo.matching("", in: all).map(\.id), ["1", "2", "3"])
    }

    /// A computer that doesn't answer for its prompts leaves the commands
    /// listed, and is asked again at the next "/".
    func testPromptsThatFailLeaveTheCommandsAndAreAskedForAgain() async throws {
        final class Asked { var times = 0 }
        let asked = Asked(), saved = try prompt("review {{file}}")
        let s = WorktreeCreations()
        let route = s.begin(
            title: "alma", base: "", lazy: true,
            make: { _, _, _ in nil }, open: { _, _ in }, failedAway: { _ in },
            loadCommands: { [AgentCommand("review", "")] },
            loadPrompts: { asked.times += 1; return asked.times == 1 ? nil : [saved] }
        )
        let c = try XCTUnwrap(s.items[String(route.dropFirst(AgentRoute.creatingPrefix.count))])
        func wait(_ done: () -> Bool) async { for _ in 0..<500 where !done() { try? await Task.sleep(for: .milliseconds(5)) } }
        await wait { c.ownCommands != nil }
        XCTAssertEqual(asked.times, 0, "not before \"/\" is typed")
        s.loadPrompts(c)
        await wait { asked.times == 1 && !c.loadingPrompts }
        XCTAssertNil(c.prompts)
        XCTAssertEqual(c.ownCommands?.map(\.name), ["review"])
        s.loadPrompts(c)
        await wait { c.prompts != nil }
        XCTAssertEqual(c.prompts, [saved])
        s.loadPrompts(c)
        XCTAssertFalse(c.loadingPrompts, "kept once read")
    }
}

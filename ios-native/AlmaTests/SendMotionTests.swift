import SwiftUI
import XCTest
@testable import Alma

/// A message sent to an agent is one bubble from the press of Send to its
/// place in the transcript, by way of the agent's queue when it waits there
/// (postmortem/629).
@MainActor
final class SendMotionTests: XCTestCase {
    private var runs: [Task<Void, Never>] = []
    override func tearDown() async throws {
        runs.forEach { $0.cancel() }
        runs = []
    }

    private func wait(_ timeout: TimeInterval = 5, until done: () -> Bool) async {
        let limit = Date().addingTimeInterval(timeout)
        while !done(), Date() < limit { try? await Task.sleep(for: .milliseconds(10)) }
    }

    /// p3's chat, open and read.
    private func open() async -> (AgentChatModel, FakeHerdrBackend) {
        let backend = FakeHerdrBackend(reachable: true)
        backend.keepsChats = true
        let model = AgentChatModel(paneID: "p3")
        runs.append(Task { await model.run(backend) })
        await wait { model.phase == .ready }
        // The stream opens a moment after the page is read.
        try? await Task.sleep(for: .milliseconds(200))
        XCTAssertEqual(model.phase, .ready)
        return (model, backend)
    }

    private func user(_ id: String, _ text: String) -> JSONValue {
        ["id": .string(id), "kind": "user", "text": .string(text)]
    }

    private func rows(_ model: AgentChatModel) -> [AgentRowPayload] {
        var c = AgentListContent()
        c.live = AgentChatGroup.grouping(model.items)
        c.sending = model.chatSending
        c.sentAs = model.sentAs
        return c.rows()
    }

    func testTheRowIsTheSameOnceTheTranscriptHasIt() async throws {
        let (model, backend) = await open()
        let sent = model.send("Move it up a line")
        XCTAssertEqual(rows(model).last?.id, sent)
        let count = rows(model).count
        backend.say(user("u9", "Move it up a line"), in: "p3", end: 5000)
        await wait { model.items.last?.id == "u9" }
        XCTAssertTrue(model.sending.isEmpty)
        XCTAssertEqual(rows(model).count, count)
        XCTAssertEqual(rows(model).last?.id, sent, "the row it was shown in is the row it stays in")
        XCTAssertEqual(rows(model).last?.messageID, "u9", "jumps, marks and the rail go by the transcript's id")
    }

    /// The bar over the composer counts from the message that set the agent
    /// to work, though the transcript has only the one before.
    func testTheTurnCountsFromTheMessageOnItsWay() async throws {
        let (model, _) = await open()
        let before = try XCTUnwrap(model.turnAsked ?? .distantPast)
        let pressed = Date.now
        _ = model.send("Move it up a line")
        model.setWorking(true)
        let asked = try XCTUnwrap(model.turnAsked)
        XCTAssertGreaterThan(asked, before)
        XCTAssertGreaterThanOrEqual(asked, pressed)
        // One sent to it at work doesn't start the count again.
        try? await Task.sleep(for: .milliseconds(20))
        _ = model.send("Then the release notes")
        XCTAssertEqual(model.turnAsked, asked)
    }

    func testIntoTheQueueAndOutOfItAsOne() async throws {
        let (model, backend) = await open()
        let sent = model.send("Then the release notes")
        XCTAssertTrue(model.waiting.isEmpty, "nothing waits: it is a message of the chat until the agent says otherwise")
        backend.queue([.init(id: "q1", text: "Then the release notes")], in: "p3")
        await wait { !model.queued.isEmpty }
        XCTAssertTrue(model.sending.isEmpty)
        XCTAssertEqual(model.waiting.map { model.chipKey($0.id) }, [sent])

        // The transcript has it while the queue still does.
        backend.say(user("u9", "Then the release notes"), in: "p3", end: 5000)
        await wait { model.items.last?.id == "u9" }
        XCTAssertTrue(model.waiting.isEmpty, "never in both places at once")
        XCTAssertEqual(rows(model).last?.id, sent)
        // Said again by the Mac before it lets go, and then not.
        backend.queue([.init(id: "q1", text: "Then the release notes")], in: "p3")
        try? await Task.sleep(for: .milliseconds(100))
        XCTAssertTrue(model.waiting.isEmpty)
        backend.queue([], in: "p3")
        try? await Task.sleep(for: .milliseconds(100))
        // The same words again are another message.
        backend.queue([.init(id: "q2", text: "Then the release notes")], in: "p3")
        await wait { !model.waiting.isEmpty }
        XCTAssertEqual(model.waiting.map(\.id), ["q2"])
    }

    /// With one waiting already, the next is a chip under it at once: it
    /// went into the chat, then out of it into the queue half a second later.
    func testTheNextJoinsThoseThatWaitAtOnce() async throws {
        let (model, backend) = await open()
        backend.queue([.init(id: "q1", text: "First")], in: "p3")
        await wait { !model.queued.isEmpty }
        let sent = model.send("Second")
        XCTAssertEqual(model.waiting.map(\.id), ["q1", sent])
        XCTAssertTrue(model.chatSending.isEmpty)
        backend.queue([.init(id: "q1", text: "First"), .init(id: "q2", text: "Second")], in: "p3")
        await wait { model.sending.isEmpty }
        XCTAssertEqual(model.waiting.map { model.chipKey($0.id) }, ["q1", sent], "the same chip")
        XCTAssertTrue(model.asChip.isEmpty)
        // A picture and a command are not lines of the queue.
        for text in ["/tmp/a.png look", "/compact"] {
            let other = model.send(text)
            XCTAssertEqual(model.chatSending.map(\.id), [other], text)
            model.unsend(other)
        }
        let back = model.send("Third")
        XCTAssertEqual(model.waiting.count, 3)
        model.unsend(back)
        XCTAssertEqual(model.waiting.count, 2, "one that never left goes from where it was shown")
        XCTAssertTrue(model.asChip.isEmpty)
    }

    /// agy's queue ids count from the front: the ones behind get others as
    /// the first leaves. They are the same chips all the same.
    func testIDsThatShiftKeepTheirChips() async throws {
        let (model, backend) = await open()
        backend.queue([.init(id: "a-0", text: "One"), .init(id: "a-1", text: "Two")], in: "p3")
        await wait { model.queued.count == 2 }
        backend.say(user("u9", "One"), in: "p3", end: 5000)
        await wait { model.items.last?.id == "u9" }
        XCTAssertEqual(model.waiting.map(\.text), ["Two"])
        backend.queue([.init(id: "a-0", text: "Two")], in: "p3")
        await wait { model.queued.first?.id == "a-0" }
        XCTAssertEqual(model.waiting.map { model.chipKey($0.id) }, ["a-1"])
    }

    /// Claude Code writes that the message left its queue some milliseconds
    /// before the message itself, and a read can come between the two: it is
    /// still the chip it was, and sets out from there once the transcript has it.
    func testTheQueueLetsGoBeforeTheTranscriptHasIt() async throws {
        let (model, backend) = await open()
        backend.queue([.init(id: "q1", text: "One"), .init(id: "q2", text: "Two")], in: "p3")
        await wait { model.queued.count == 2 }
        backend.queue([.init(id: "q2", text: "Two")], in: "p3")
        await wait { model.queued.first?.id != "q1" }
        XCTAssertEqual(model.waiting.map { model.chipKey($0.id) }, ["q1", "q2"], "the same two, in their places")
        backend.say(user("u9", "One"), in: "p3", end: 5000)
        await wait { model.items.last?.id == "u9" }
        XCTAssertEqual(model.waiting.map(\.id), ["q2"])
        XCTAssertEqual(rows(model).last?.id, "q1")
    }

    /// Taken back rather than taken in: it goes, a moment later.
    func testWhatTheQueueDropsGoes() async throws {
        let (model, backend) = await open()
        backend.queue([.init(id: "q1", text: "One")], in: "p3")
        await wait { !model.queued.isEmpty }
        backend.queue([], in: "p3")
        await wait { model.queued.first?.id != "q1" }
        XCTAssertEqual(model.queued.count, 1)
        await wait(2) { model.queued.isEmpty }
        XCTAssertTrue(model.queued.isEmpty)
        XCTAssertTrue(model.sentAs.isEmpty)
    }

    /// Edit: what waits stays on the page until its words are here, and the
    /// queue, said once more by a Mac that lags, doesn't bring it back.
    func testTakenBackItStaysUntilTheWordsAreHere() async throws {
        let (model, backend) = await open()
        let two: [HerdrQueuedMessage] = [.init(id: "q1", text: "One", editable: true), .init(id: "q2", text: "Two", editable: true)]
        backend.queue(two, in: "p3")
        await wait { model.queued.count == 2 }
        XCTAssertTrue(HerdrQueue.canEdit(model.queued))
        model.takeBack()
        backend.queue([], in: "p3")
        try? await Task.sleep(for: .milliseconds(900))
        XCTAssertEqual(model.waiting.map(\.id), ["q1", "q2"], "nowhere else yet")
        model.tookBack(true)
        XCTAssertTrue(model.waiting.isEmpty)

        backend.queue([two[1]], in: "p3")
        await wait { !model.queued.isEmpty }
        model.takeBack()
        model.tookBack(true)
        XCTAssertTrue(model.waiting.isEmpty, "the Mac still has it waiting")
        backend.queue([two[1]], in: "p3")
        try? await Task.sleep(for: .milliseconds(100))
        XCTAssertTrue(model.waiting.isEmpty)
        // Sent again as it was, it waits again.
        backend.queue([], in: "p3")
        backend.queue([.init(id: "q3", text: "Two", editable: true)], in: "p3")
        await wait { !model.waiting.isEmpty }
        XCTAssertEqual(model.waiting.map(\.id), ["q3"])
    }

    /// The agent took it in meanwhile: it goes as it always does.
    func testNotTakenBackTheQueueIsAsTheMacSays() async throws {
        let (model, backend) = await open()
        backend.queue([.init(id: "q1", text: "One", editable: true)], in: "p3")
        await wait { !model.queued.isEmpty }
        model.takeBack()
        backend.queue([], in: "p3")
        try? await Task.sleep(for: .milliseconds(100))
        model.tookBack(false)
        backend.say(user("u9", "One"), in: "p3", end: 5000)
        await wait { model.items.last?.id == "u9" }
        XCTAssertTrue(model.waiting.isEmpty)
        XCTAssertEqual(rows(model).last?.id, "q1")
    }

    func testWhatTheComputerAnswersToEdit() async throws {
        XCTAssertFalse(HerdrQueue.canEdit([]))
        XCTAssertFalse(HerdrQueue.canEdit([.init(id: "a", text: "a", editable: true), .init(id: "b", text: "b")]), "they come back together")
        XCTAssertEqual(HerdrQueuedMessage(["id": "a", "text": "a", "editable": true])?.editable, true)
        XCTAssertEqual(HerdrQueuedMessage(["id": "a", "text": "a"])?.editable, false, "an older Mac")

        XCTAssertEqual(try HerdrQueue.taken(status: 200, json: ["ok": true, "text": "a\nb", "attachments": ["/d/uploads/1.png"]]),
                       .init(text: "a\nb", files: ["/d/uploads/1.png"]))
        XCTAssertThrowsError(try HerdrQueue.taken(status: 200, json: ["error": ["code": "queue_empty", "message": "x"]])) {
            XCTAssertEqual(($0 as? HerdrQueue.Failure)?.taken, true)
        }
        XCTAssertThrowsError(try HerdrQueue.taken(status: 200, json: ["error": ["code": "queue_kept", "message": "it kept it"]])) {
            XCTAssertEqual($0 as? HerdrQueue.Failure, .init(message: "it kept it"))
        }
        XCTAssertThrowsError(try HerdrQueue.taken(status: 404, json: nil))

        // The link drops with the words on their way: asked again, not lost.
        let backend = FakeHerdrBackend(reachable: true)
        let tries = Tries()
        backend.gives = {
            if await tries.next() == 1 { throw URLError(.networkConnectionLost) }
            return ["ok": true, "text": "One", "attachments": []]
        }
        let back = try await HerdrQueue.take(backend, pane: "p3")
        XCTAssertEqual(back.text, "One")
        let asked = await tries.count
        XCTAssertEqual(asked, 2)
    }

    private actor Tries {
        var count = 0
        func next() -> Int { count += 1; return count }
    }

    /// Two that waited are taken in as one message with both in it.
    func testSeveralTakenInAsOne() async throws {
        let (model, backend) = await open()
        backend.queue([.init(id: "q1", text: "One"), .init(id: "q2", text: "Two")], in: "p3")
        await wait { model.queued.count == 2 }
        backend.queue([], in: "p3")
        await wait { model.queued.first?.id != "q1" }
        backend.say(user("u9", "One\nTwo"), in: "p3", end: 5000)
        await wait { model.items.last?.id == "u9" }
        XCTAssertTrue(model.waiting.isEmpty)
        XCTAssertEqual(rows(model).last?.id, "q1")
    }

    /// agy gives the next message the id the last one had. Two rows with one
    /// id bring the list down.
    func testAnIDUsedAgainIsAnotherMessage() async throws {
        let (model, backend) = await open()
        backend.queue([.init(id: "a-0", text: "One")], in: "p3")
        await wait { !model.queued.isEmpty }
        backend.say(user("u9", "One"), in: "p3", end: 5000)
        await wait { model.items.last?.id == "u9" }
        backend.queue([], in: "p3")
        backend.queue([.init(id: "a-0", text: "Two")], in: "p3")
        await wait { !model.waiting.isEmpty }
        XCTAssertEqual(rows(model).last?.id, "a-0")
        XCTAssertNotEqual(model.waiting.first.map { model.chipKey($0.id) }, "a-0")
    }

    func testWhichOfTheQueueIsWhich() {
        func q(_ all: (String, String)...) -> [HerdrQueuedMessage] { all.map { .init(id: $0.0, text: $0.1) } }
        typealias M = AgentChatModel
        XCTAssertEqual(M.paired(q(("a", "One"), ("b", "Two")), q(("a", "Two"))), [0: 1], "by its words before its id")
        XCTAssertEqual(M.paired(q(("a", "One")), q(("a", "One and more"))), [0: 0], "said another way")
        XCTAssertEqual(M.paired(q(("a", "One")), q(("a", "Two")), sent: ["Two"]), [:], "one just sent isn't one that waited")
        XCTAssertEqual(M.paired(q(("a", "go on"), ("b", "go on")), q(("b", "go on"), ("a", "go on"))), [0: 1, 1: 0])
    }

    func testWhatTheTranscriptTookIsHiddenForAMoment() {
        typealias Taken = AgentChatModel.TakenIn
        let now = ContinuousClock.now, soon = now + .seconds(1)
        func q(_ words: String...) -> [HerdrQueuedMessage] { words.enumerated().map { .init(id: "\($0)", text: $1) } }
        func shown(_ list: [HerdrQueuedMessage], _ taken: [Taken], at: ContinuousClock.Instant? = nil) -> [String] {
            AgentChatModel.untaken(list, taken, now: at ?? now).shown.map(\.id)
        }
        let one = [Taken(words: "go on", had: 1, until: soon)]
        XCTAssertEqual(shown(q("go on", "next"), one), ["1"])
        XCTAssertEqual(shown(q("next"), one), ["0"])
        XCTAssertEqual(shown(q("go on"), one, at: soon), ["0"], "still there a second on: said again")
        // "go on" twice, one of them taken: one is left, before the queue lets go and after.
        let two = [Taken(words: "go on", had: 2, until: soon)]
        XCTAssertEqual(shown(q("go on", "go on"), two), ["1"])
        XCTAssertEqual(shown(q("go on"), two), ["0"])
        // Both taken, one after the other.
        let both = two + [Taken(words: "go on", had: 1, until: soon)]
        XCTAssertEqual(shown(q("go on", "go on"), both), [])
        XCTAssertEqual(shown(q("go on"), both), [])
    }

    // MARK: The way between

    private typealias Look = BubbleHandover.Look

    func testTheBubbleArrivesWhereTheOtherIs() {
        let chip = Look(box: CGRect(x: 200, y: 600, width: 150, height: 34), place: .queue)
        let row = CGRect(x: 180, y: 500, width: 190, height: 42)
        let there = chip.going(to: row, in: .chat, 1)
        XCTAssertEqual(there.box, row)
        XCTAssertEqual(there.chip, 0)
        XCTAssertEqual(there.bubbleWords, row.width - 28)
        XCTAssertEqual(chip.going(to: row, in: .chat, 0).box, chip.box, "and starts where it was")
        // The page still has 60 to go up: aimed at where the row will be.
        XCTAssertEqual(chip.going(to: row.offsetBy(dx: 0, dy: 60), in: .chat, toCome: 60, 0.5).box.minY, 565, accuracy: 0.01)
    }

    /// The first of the queue comes up growing. Its words were set as wide as
    /// it was drawn, and broke into a line more until it was there.
    func testTheWordsAreSetAsTheChipIsLaidOut() {
        let bubble = Look(box: CGRect(x: 180, y: 500, width: 190, height: 42), place: .chat)
        let growing = CGRect(x: 203, y: 601, width: 144, height: 33)
        let way = bubble.going(to: growing, laid: 150, in: .queue, 0.5)
        XCTAssertEqual(way.chipWords, 150 - 24)
        XCTAssertEqual(way.box.width, 167, "the bubble itself goes to what is there")
        XCTAssertEqual(Look(box: growing, laid: 150, place: .queue).chipWords, 150 - 24)
    }

    /// A message that couldn't be sent: its words come out of the bubble and
    /// end where the field has them.
    func testTheWayBackEndsAsTheFieldHasTheWords() {
        let field = BubbleHandover.End(box: CGRect(x: 64, y: 700, width: 250, height: 22), laid: 250, scrolled: 40)
        for (place, box, inset) in [(BubbleHandover.Place.chat, CGRect(x: 180, y: 500, width: 190, height: 42), Look.bubbleInset),
                                    (.queue, CGRect(x: 200, y: 600, width: 150, height: 34), Look.chipInset)] {
            let look = Look(box: box, place: place)
            let set = look.back(to: field, 0)
            XCTAssertEqual(set.box, box, "it starts where it was")
            XCTAssertEqual(set.inset, inset)
            XCTAssertEqual(set.filled, 1)
            let there = look.back(to: field, 1)
            XCTAssertEqual(there.box, field.box)
            XCTAssertEqual(there.inset, .zero)
            XCTAssertEqual(there.bare, 1)
            XCTAssertEqual(there.chip, 0)
            XCTAssertEqual(there.filled, 0)
            XCTAssertEqual(there.scrolled, 40)
            XCTAssertEqual(there.fieldWords, 250, "in the field's own lines")
            // Down first, then over; the pill gone before the words are there.
            let half = look.back(to: field, 0.5), late = look.back(to: field, 0.8)
            XCTAssertLessThan((box.minX - half.box.minX) / (box.minX - field.box.minX), 0.3)
            XCTAssertLessThan(late.filled, 0.1)
        }
    }

    func testTheClockWaitsForTheRowAndNeverHangs() {
        let clock = BubbleHandoverClock()
        var now: TimeInterval = 10
        XCTAssertEqual(clock.tick(now, found: false), .init(p: 0, alpha: 1))
        now += 1 / 60.0
        XCTAssertEqual(clock.tick(now, found: true).p, 0, accuracy: 0.001, "it sets out from rest")
        var last: CGFloat = 0, frames = 0
        while last < 1, frames < 200 {
            now += 1 / 60.0
            let p = clock.tick(now, found: true).p
            XCTAssertGreaterThan(p, last)
            XCTAssertLessThan(p - last, 0.2, "no frame carries it a fifth of the way")
            last = p
            frames += 1
        }
        XCTAssertLessThan(Double(frames) / 60, 0.45)

        let lost = BubbleHandoverClock()
        var alpha = 1.0
        for i in 0..<20 { alpha = lost.tick(Double(i) / 60, found: false).alpha }
        XCTAssertEqual(alpha, 0, "no row to go to: it goes out")
    }

    // MARK: The page

    func testThePageGlidesDownAsItDoesUp() {
        typealias List = AgentChatListController
        XCTAssertTrue(List.shouldGlide(from: 152, to: 100, viewport: 800, reduceMotion: false))
        XCTAssertTrue(List.shouldGlide(from: 100, to: 152, viewport: 800, reduceMotion: false))
        XCTAssertFalse(List.shouldGlide(from: 152, to: 100, viewport: 800, reduceMotion: true))
        XCTAssertFalse(List.shouldGlide(from: 900, to: 100, viewport: 800, reduceMotion: false))
        var up: (y: CGFloat, v: CGFloat) = (0, 0), down: (y: CGFloat, v: CGFloat) = (100, 0)
        for _ in 0..<40 {
            up = List.glideStep(from: up.y, velocity: up.v, to: 50, dt: 1 / 60.0)
            let was = down.y
            down = List.glideStep(from: down.y, velocity: down.v, to: 50, dt: 1 / 60.0)
            XCTAssertLessThanOrEqual(down.y, was)
            XCTAssertEqual(down.y - 50, 50 - up.y, accuracy: 0.001)
        }
        XCTAssertEqual(down.y, 50, accuracy: 0.5)
    }
}

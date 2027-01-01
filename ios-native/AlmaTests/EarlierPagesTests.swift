import XCTest
@testable import Alma

/// When a list asks for the page before its first row (EarlierPages).
@MainActor
final class EarlierPagesTests: XCTestCase {
    private var asked = 0

    private func settle(_ ms: Int) async { try? await Task.sleep(for: .milliseconds(ms)) }

    func testOneAtATime() async {
        let pages = EarlierPages()
        var near = true
        pages.wanted = { near }
        pages.load = { [self] in
            asked += 1
            await settle(200)
            near = false
            return true
        }
        for _ in 0..<20 {
            pages.look()
            await settle(5)
        }
        await settle(300)
        XCTAssertEqual(asked, 1)
        near = true
        pages.look()
        await settle(50)
        XCTAssertEqual(asked, 2)
    }

    /// Noticed in the middle of a pass that ends with the page elsewhere.
    func testNotAskedForOnceTheListHasMovedOn() async {
        let pages = EarlierPages()
        var near = true
        pages.wanted = { near }
        pages.load = { [self] in
            asked += 1
            return true
        }
        pages.look()
        near = false
        await settle(50)
        XCTAssertEqual(asked, 0)
    }

    func testAPressDoesNotWait() async {
        let pages = EarlierPages()
        pages.wanted = { true }
        pages.load = { [self] in
            asked += 1
            return false
        }
        pages.look()
        await settle(50)
        pages.look()
        await settle(50)
        XCTAssertEqual(asked, 1)
        pages.press()
        await settle(50)
        XCTAssertEqual(asked, 2)
    }

    /// The page another chat waits for holds nothing up here.
    func testAnotherConversationStartsOver() async {
        let pages = EarlierPages()
        pages.wanted = { true }
        pages.load = { [self] in
            asked += 1
            return false
        }
        pages.look()
        await settle(50)
        pages.startOver()
        pages.look()
        await settle(50)
        XCTAssertEqual(asked, 2)
    }
}

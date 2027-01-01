import XCTest
@testable import Alma

final class SectionBarTests: XCTestCase {
    private let zh = ["文件", "改动", "Git", "终端", "产物"]
    private let en = ["Files", "Changes", "Git", "Terminal", "Outputs"]

    private func fits(_ labels: [String], page: CGFloat, done: String, duo: Bool = false) -> Bool {
        SectionBarFit.needed(labels) <= SectionBarFit.likelyRoom(page: page, done: done, duo: duo)
    }

    func testShortWordsFitAPhonesBar() {
        XCTAssertTrue(fits(zh, page: 402, done: "完成"))
        XCTAssertFalse(fits(en, page: 402, done: "Done"))
        XCTAssertFalse(fits(en, page: 440, done: "Done"))
    }

    /// 669pt, its last 145 the camera's and the status icons'.
    func testBothFitAnOpenedOutDuo() {
        XCTAssertTrue(fits(zh, page: 669, done: "完成", duo: true))
        XCTAssertTrue(fits(en, page: 669, done: "Done", duo: true))
    }

    func testWidthTakesTheRoomUpToAPoint() {
        XCTAssertEqual(SectionBarFit.width(count: 5, room: 228), 228)
        XCTAssertEqual(SectionBarFit.width(count: 5, room: 900), 440)
    }
}

import XCTest
@testable import Alma

/// What she mutters by her badge while a turn runs: in the app's language,
/// short, and never the same line twice running.
final class PersonalMurmursTests: XCTestCase {
    func testMurmursFollowTheLanguage() {
        XCTAssertEqual(PersonalMurmurs.language(["zh-Hans-CN"]), .zh)
        XCTAssertEqual(PersonalMurmurs.language(["ja-JP"]), .ja)
        XCTAssertEqual(PersonalMurmurs.language(["ko-KR"]), .ko)
        XCTAssertEqual(PersonalMurmurs.language(["en-US", "zh-Hans"]), .en)
        XCTAssertEqual(PersonalMurmurs.language([]), .en)
    }

    /// Traditional Chinese (Taiwan, Hong Kong, Macau) has its own lines.
    func testMurmursInTraditionalChinese() {
        for tag in ["zh-Hant-TW", "zh-TW", "zh-HK", "zh-Hant", "zh_TW"] {
            XCTAssertEqual(PersonalMurmurs.language([tag]), .zhHant, tag)
            XCTAssertTrue(HoldToTalkWords.isTraditional(tag), tag)
        }
        for tag in ["zh", "zh-Hans-CN", "zh-CN", "zh-Hans-TW", "ja-TW", "en-TW"] {
            XCTAssertFalse(HoldToTalkWords.isTraditional(tag), tag)
        }
        XCTAssertEqual(PersonalMurmurs.lines(.zhHant, late: false).count, PersonalMurmurs.lines(.zh, late: false).count)
        XCTAssertTrue(PersonalMurmurs.lines(.zhHant, late: true).contains("還在看"))
    }

    func testMurmursNeverRepeatBackToBack() {
        for lang in [PersonalMurmurs.Language.en, .zh, .zhHant, .ja, .ko] {
            var bag = PersonalMurmurs.Bag(language: lang)
            var prev: String?
            for i in 0..<200 {
                let line = bag.next(late: i > 40 && i % 7 != 0)
                XCTAssertNotEqual(line, prev)
                XCTAssertLessThanOrEqual(line.count, 16, "short, not a sentence")
                prev = line
            }
        }
    }
}

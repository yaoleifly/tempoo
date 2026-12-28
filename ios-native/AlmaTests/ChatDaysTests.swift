import XCTest
@testable import Alma

/// The chat list by day: which day a chat stands under, what a day is
/// called, and what the end of a row says.
final class ChatDaysTests: XCTestCase {
    private var calendar: Calendar = {
        var c = Calendar(identifier: .gregorian)
        c.timeZone = TimeZone(identifier: "Asia/Shanghai")!
        return c
    }()
    private let zh = Locale(identifier: "zh_CN"), en = Locale(identifier: "en_US")
    /// Saturday 26 December 2026, 08:40 in Shanghai: still Friday in UTC.
    private lazy var now = at(26, 8, 40)

    private func at(_ day: Int, _ hour: Int, _ minute: Int = 0, month: Int = 12, year: Int = 2026) -> Date {
        calendar.date(from: DateComponents(year: year, month: month, day: day, hour: hour, minute: minute))!
    }

    private func chat(_ id: String, _ date: Date, group: String? = nil, depth: Int = 0) -> ThreadGrouping.NestedThread {
        var o: [String: JSONValue] = ["id": .string(id), "title": .string(id), "updatedAt": .string(date.ISO8601Format()), "createdAt": .string(date.ISO8601Format())]
        if let group { o["metadata"] = ["threadGroup": ["id": .string(group), "name": .string(group)]] }
        return .init(thread: ChatThread(.object(o))!, depth: depth, kids: 0)
    }

    private func ids(_ rows: [ThreadGrouping.GroupedRow]) -> [String] {
        rows.map { row in
            switch row {
            case let .header(g, _, _): "[\(g.id)]"
            case let .thread(n, _): n.thread.id
            }
        }
    }

    func testChatsStandUnderTheirOwnDayNewestFirst() {
        // A chat pinned to the top of an older day must not split that day.
        let rows: [ThreadGrouping.GroupedRow] = [
            .thread(chat("a", at(26, 8)), indent: 0),
            .thread(chat("b", at(26, 0, 1)), indent: 0),
            .thread(chat("c", at(25, 23, 59)), indent: 0),
            .thread(chat("d", at(20, 12)), indent: 0),
            .thread(chat("e", at(25, 9)), indent: 0),
        ]
        let days = ChatDays.days(rows, calendar: calendar)
        XCTAssertEqual(days.map(\.start), [at(26, 0), at(25, 0), at(20, 0)])
        XCTAssertEqual(days.map { ids($0.rows) }, [["a", "b"], ["c", "e"], ["d"]])
    }

    /// Chats under a Lead, or in a thread group, stay with their first one
    /// whatever day they are from.
    func testNestedAndGroupedChatsStayTogether() throws {
        let one = chat("g1", at(25, 10), group: "G"), two = chat("g2", at(21, 10), group: "G")
        let group = try XCTUnwrap(one.thread.threadGroup)
        let open: [ThreadGrouping.GroupedRow] = [
            .thread(chat("lead", at(26, 7)), indent: 0),
            .thread(chat("kid", at(22, 7), depth: 1), indent: 0),
            .header(group, count: 2, collapsed: false),
            .thread(one, indent: 1),
            .thread(two, indent: 1),
        ]
        let dates = ChatDays.groupDates([one, two])
        XCTAssertEqual(dates["G"], at(25, 10), "a group is as new as its newest chat")
        var days = ChatDays.days(open, groupDates: dates, calendar: calendar)
        XCTAssertEqual(days.map { ids($0.rows) }, [["lead", "kid"], ["[G]", "g1", "g2"]])

        // Folded, its chats aren't in the rows: its day is still known.
        days = ChatDays.days([.header(group, count: 2, collapsed: true), .thread(chat("x", at(25, 1)), indent: 0)], groupDates: dates, calendar: calendar)
        XCTAssertEqual(days.map(\.start), [at(25, 0)])
        XCTAssertEqual(days.map { ids($0.rows) }, [["[G]", "x"]])
    }

    func testDayNames() {
        func title(_ d: Date, _ l: Locale) -> String { ChatDays.title(d, now: now, calendar: calendar, locale: l) }
        XCTAssertEqual([at(26, 0), at(25, 0), at(24, 0), at(23, 0)].map { title($0, zh) }, ["今天", "昨天", "前天", "12月23日"])
        // English has no word for the day before yesterday: it gets its date.
        XCTAssertEqual([at(26, 0), at(25, 0), at(24, 0)].map { title($0, en) }, ["Today", "Yesterday", "December 24"])
        XCTAssertEqual(title(at(30, 0, year: 2025), en), "December 30, 2025", "another year says so")
        // A computer whose clock is ahead: not "tomorrow".
        XCTAssertEqual(title(at(27, 0), en), "Today")
    }

    func testTheEndOfARow() {
        func short(_ d: Date, _ l: Locale) -> String { ChatDays.short(d, now: now, calendar: calendar, locale: l) }
        XCTAssertEqual(short(at(26, 8, 5), zh), "08:05")
        XCTAssertEqual(short(at(25, 23, 59), zh), "昨天")
        XCTAssertEqual(short(at(24, 1), zh), "前天")
        XCTAssertEqual(short(at(22, 1), zh), "周二")
        XCTAssertEqual(short(at(19, 1), zh), "12月19日", "a week ago is a date: its day's name would be today's")
        XCTAssertEqual(short(at(22, 1), en), "Tue")
        XCTAssertEqual(short(at(1, 1, month: 3), en), "Mar 1")
        XCTAssertEqual(short(at(1, 1, month: 3, year: 2025), en), "Mar 1, 2025")
    }
}

import Foundation

// The chat list's days: Recents stands under 今天, 昨天, 前天 and dates, and
// the grouped layouts say a chat's day or hour at the end of its row.

enum ChatDays {
    /// One day of a list, its rows in the order they came.
    struct Day: Equatable {
        /// Midnight at its start.
        let start: Date
        var rows: [ThreadGrouping.GroupedRow]
    }

    /// Rows gathered by day, the newest day first. A chat with chats nested
    /// under it, or a thread group with its chats, stays in one piece, under
    /// the day of its first chat; `groupDates` has a folded group's, whose
    /// chats aren't in the rows.
    static func days(_ rows: [ThreadGrouping.GroupedRow], groupDates: [String: Date] = [:], calendar: Calendar = .current) -> [Day] {
        var out: [Day] = []
        var at: [Date: Int] = [:]
        // The day the last chat fell on: a list is mostly in order, so most
        // chats are placed by two comparisons, not by the calendar.
        var span: DateInterval?
        func start(_ d: Date) -> Date {
            if let s = span, d >= s.start, d < s.end { return s.start }
            let s = calendar.dateInterval(of: .day, for: d) ?? DateInterval(start: calendar.startOfDay(for: d), duration: 86_400)
            span = s
            return s.start
        }
        var i = 0
        while i < rows.count {
            var end = i + 1
            var date: Date
            switch rows[i] {
            case let .header(g, _, _):
                while end < rows.count, case .thread(_, indent: 1) = rows[end] { end += 1 }
                date = groupDates[g.id] ?? .distantPast
                if groupDates[g.id] == nil, end > i + 1, case let .thread(n, _) = rows[i + 1] { date = n.thread.updatedAt }
            case let .thread(n, _):
                while end < rows.count, case let .thread(k, indent: 0) = rows[end], k.depth > 0 { end += 1 }
                date = n.thread.updatedAt
            }
            let day = start(date)
            if let k = at[day] {
                out[k].rows += rows[i..<end]
            } else {
                at[day] = out.count
                out.append(Day(start: day, rows: Array(rows[i..<end])))
            }
            i = end
        }
        return out.sorted { $0.start > $1.start }
    }

    /// Each thread group's newest chat, for `days`.
    static func groupDates(_ items: [ThreadGrouping.NestedThread]) -> [String: Date] {
        var out: [String: Date] = [:]
        for n in items where n.depth == 0 {
            guard let g = n.thread.threadGroup else { continue }
            out[g.id] = max(out[g.id] ?? .distantPast, n.thread.updatedAt)
        }
        return out
    }

    /// 今天, 昨天, 前天 (where the language has a word for it), else the date.
    static func title(_ day: Date, now: Date = .now, calendar: Calendar = .current, locale: Locale = .current) -> String {
        if let near = near(day, now: now, calendar: calendar, locale: locale) { return near }
        let sameYear = calendar.isDate(day, equalTo: now, toGranularity: .year)
        return formatter(sameYear ? "MMMMd" : "yMMMMd", calendar, locale).string(from: day)
    }

    /// The end of a row: the hour today, the day's name this week, else the
    /// date.
    static func short(_ date: Date, now: Date = .now, calendar: Calendar = .current, locale: Locale = .current) -> String {
        let away = daysAgo(date, now: now, calendar: calendar)
        if away <= 0 { return formatter("jmm", calendar, locale).string(from: date) }
        if let near = near(date, now: now, calendar: calendar, locale: locale) { return near }
        if away < 7 { return formatter("EEE", calendar, locale).string(from: date) }
        let sameYear = calendar.isDate(date, equalTo: now, toGranularity: .year)
        return formatter(sameYear ? "MMMd" : "yMMMd", calendar, locale).string(from: date)
    }

    private static func daysAgo(_ d: Date, now: Date, calendar: Calendar) -> Int {
        calendar.dateComponents([.day], from: calendar.startOfDay(for: d), to: calendar.startOfDay(for: now)).day ?? 0
    }

    /// Today and the two days before it, in the words the system has.
    private static func near(_ d: Date, now: Date, calendar: Calendar, locale: Locale) -> String? {
        let away = daysAgo(d, now: now, calendar: calendar)
        // A computer's clock a little ahead: a chat from tomorrow is today's.
        guard away <= 2 else { return nil }
        let words = RelativeDateTimeFormatter()
        words.locale = locale
        words.calendar = calendar
        words.dateTimeStyle = .named
        words.formattingContext = .beginningOfSentence
        let text = words.localizedString(from: DateComponents(day: -max(0, away)))
        // "2 days ago" is a count, not a day's name.
        return text.contains(where: \.isNumber) ? nil : text
    }

    /// Making a formatter costs far more than using one, and each row asks.
    private nonisolated(unsafe) static let formatters = NSCache<NSString, DateFormatter>()

    private static func formatter(_ template: String, _ calendar: Calendar, _ locale: Locale) -> DateFormatter {
        let key = "\(template)|\(locale.identifier)|\(calendar.timeZone.identifier)|\(calendar.identifier)" as NSString
        if let f = formatters.object(forKey: key) { return f }
        let f = DateFormatter()
        f.locale = locale
        f.calendar = calendar
        f.timeZone = calendar.timeZone
        f.setLocalizedDateFormatFromTemplate(template)
        formatters.setObject(f, forKey: key)
        return f
    }
}

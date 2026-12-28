import Foundation

/// What an Alma that knows `patch=1` sends of a pushed screen: the rows that
/// changed since the one before.
enum ScreenPatch {
    /// The text a patch makes of the one before: a string is a new row,
    /// `[start, n]` are n rows of `before` from start (ScreenPatched in
    /// terminal_rows.go). Nil for a patch that doesn't fit it.
    static func text(_ patch: [JSONValue], on before: String) -> String? {
        let old = before.utf8.split(separator: UInt8(ascii: "\n"), omittingEmptySubsequences: false)
        var out = ""
        out.reserveCapacity(before.utf8.count + 256)
        var first = true
        func add(_ row: Substring) {
            if !first { out.append("\n") }
            first = false
            out.append(contentsOf: row)
        }
        for p in patch {
            if let row = p.string {
                add(row[...])
                continue
            }
            guard let run = p.array, run.count == 2, let s = run[0].double, let c = run[1].double,
                  s >= 0, c >= 0, s + c <= Double(old.count) else { return nil }
            guard c > 0 else { continue }
            let (start, n) = (Int(s), Int(c))
            // Rows next to each other come over in one piece.
            add(before[old[start].startIndex..<old[start + n - 1].endIndex])
        }
        return out
    }
}

import Foundation

// Searching the chats as you type. Every letter goes over every chat there
// is, thousands of titles, before the list can show what it found, so both
// questions asked of a chat (is it in the title, is it in the project's
// name) have to be answered in far less than a frame for all of them.

/// Words to look for, whatever their case: the answers of
/// `localizedCaseInsensitiveContains`, which takes about a microsecond a
/// title. Titles of plain letters and Chinese, Japanese or Korean, nearly all
/// there are, are compared byte by byte here; anything with a case or a
/// spelling of its own (é, ß, full-width letters, joined emoji) is left to
/// the system, and so is every digit but 0–9: to the system １, ❶ and 1 are
/// the same.
struct SearchWords: Sendable {
    let text: String
    /// The words in UTF-8, A–Z as a–z; nil: the system compares.
    private let plain: [UInt8]?

    init(_ text: String, locale: Locale = .current) {
        self.text = text
        // An I has another small letter in these languages.
        let ownI: Set<String> = ["tr", "az", "lt"]
        if text.isEmpty || ownI.contains(locale.language.languageCode?.identifier ?? "") {
            plain = nil
        } else {
            let bytes = Array(text.utf8)
            plain = bytes.withUnsafeBufferPointer(Self.isPlain) ? bytes.map(Self.small) : nil
        }
    }

    func isIn(_ s: String) -> Bool {
        if let plain {
            let answer = s.utf8.withContiguousStorageIfAvailable { t in
                Self.isPlain(t) ? plain.withUnsafeBufferPointer { Self.find($0, in: t) } : nil
            }
            if case let .some(.some(found)) = answer { return found }
        }
        return s.localizedCaseInsensitiveContains(text)
    }

    @inline(__always)
    private static func small(_ b: UInt8) -> UInt8 { b &- 0x41 < 26 ? b | 0x20 : b }

    private static func find(_ words: UnsafeBufferPointer<UInt8>, in t: UnsafeBufferPointer<UInt8>) -> Bool {
        let n = words.count
        guard t.count >= n else { return false }
        let first = words[0]
        for i in 0...(t.count - n) where small(t[i]) == first {
            var k = 1
            while k < n, small(t[i + k]) == words[k] { k += 1 }
            if k == n { return true }
        }
        return false
    }

    /// Whether every character stands for itself: no case but A–Z's, nothing
    /// that joins the one before it, no second way of writing it.
    static func isPlain(_ t: UnsafeBufferPointer<UInt8>) -> Bool {
        var i = 0
        let n = t.count
        while i < n {
            let b = t[i]
            if b < 0x80 {
                if (b < 0x20 && b != 0x0A && b != 0x09) || b == 0x7F { return false }
                i += 1
                continue
            }
            if b == 0xC2 { // ·
                guard i + 1 < n, t[i + 1] == 0xB7 else { return false }
                i += 2
                continue
            }
            guard i + 2 < n else { return false }
            let c = t[i + 1], d = t[i + 2]
            switch b {
            case 0xE4...0xE9: // Chinese characters
                break
            case 0xE3: // their punctuation, kana, but not the marks set on a letter
                if c == 0x82, d == 0x99 || d == 0x9A { return false }
                if (c == 0x80 && (d == 0x87 || d >= 0xA1)) || (c >= 0x88 && c <= 0x8F) { return false } // 〇, 〡, ㊀
            case 0xEA: // Korean syllables start in here
                if c < 0xB0 { return false }
            case 0xEB, 0xEC:
                break
            case 0xED: // and end in here
                if c > 0x9E || (c == 0x9E && d > 0xA3) { return false }
            case 0xE2: // dashes, quotes, …; arrows; boxes, shapes, signs
                let ok = (c == 0x80 && d >= 0x90 && d <= 0xA7) || (c == 0x86 && d >= 0x90) || c == 0x87 || (c >= 0x94 && c <= 0x9E)
                if !ok || (c == 0x9D && d >= 0xB6) || (c == 0x9E && d <= 0x93) { return false } // ❶
            case 0xEF: // ， ： ？ but not the full-width digits and letters
                if c != 0xBC || d < 0x81 || d > 0xA0 || (d >= 0x90 && d <= 0x99) { return false }
            case 0xF0: // emoji, but not flags, letters in boxes and skin tones
                guard i + 3 < n, c == 0x9F, d >= 0x8C, d <= 0xAB else { return false }
                if d == 0x8F, t[i + 3] >= 0xBB { return false }
                i += 1
            default:
                return false
            }
            i += 3
        }
        return true
    }
}

/// The projects of a computer's chats: each workspace's root, worked out once
/// for a list of workspaces. Asked of every chat in the list, so it may not
/// go through the workspaces again.
struct ThreadProjects: Sendable {
    private let roots: [String: Workspace]

    init(_ workspaces: [Workspace]) {
        let map = Dictionary(workspaces.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        roots = map.compactMapValues { $0.parentWorkspaceId == nil ? $0 : map[ThreadGrouping.rootId(of: $0.id, in: map)] }
    }

    /// The project a thread shows under, or nil for the "No project" group.
    func project(for thread: ChatThread) -> Workspace? {
        thread.workspaceId.flatMap { roots[$0] }
    }

    /// The workspaces whose project has the words in its name.
    func ids(named words: SearchWords) -> Set<String> {
        var out: Set<String> = []
        for (id, root) in roots where words.isIn(root.displayName) { out.insert(id) }
        return out
    }
}

/// What a search finds: chats by their title or by their project's name.
struct ChatSearch {
    let words: SearchWords
    private let inProjects: Set<String>

    init(_ text: String, projects: ThreadProjects? = nil) {
        words = SearchWords(text)
        inProjects = projects?.ids(named: words) ?? []
    }

    func finds(_ t: ChatThread) -> Bool {
        if let w = t.workspaceId, inProjects.contains(w) { return true }
        return words.isIn(t.displayTitle)
    }
}

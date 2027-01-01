import CryptoKit
import Foundation

/// The files agents sent, on this phone's disk. A transfer that stops keeps
/// what came and goes on from there; a file that is here is opened from here.
/// Android's twin is agents/SentStore.kt.
///
/// Each has a folder of its own, `<hash of key>/`, with the file under its
/// own name (the share sheet hands it out as it is), `.part` while it comes,
/// and `.about`: what the computer said of the file, so that the rest is only
/// ever added to the same file. A computer that says nothing of the kind (an
/// Alma before 0.4.3222, of a file on a machine it reaches over SSH) has its
/// file fetched whole every time.
///
/// One transfer per key at a time: SentDownloads sees to that.
struct SentStore: Sendable {
    typealias Answer = (RelayResponseHead, AsyncThrowingStream<Data, Error>)
    typealias Open = @Sendable ([String: String]) async throws -> Answer
    typealias Progress = @Sendable (Int64, Int64?) -> Void

    let root: URL
    var cap: Int64 = 1 << 30
    var quick: Duration = .seconds(4)

    /// Under Caches: the system may clear it, and it isn't backed up.
    static let shared = SentStore(root: URL.cachesDirectory.appending(path: "sent", directoryHint: .isDirectory))

    /// What the computer said of the file: `tag` an ETag, else `modified`.
    struct About: Equatable {
        var tag: String?
        var modified: String?
        var total: Int64?
        var done = false

        var known: Bool { tag != nil || modified != nil }
        var text: String { "1\n\(tag ?? "")\n\(modified ?? "")\n\(total.map(String.init) ?? "")\n\(done ? "done" : "")\n" }

        init(tag: String?, modified: String?, total: Int64?, done: Bool = false) {
            (self.tag, self.modified, self.total, self.done) = (tag, modified, total, done)
        }

        init?(_ text: String) {
            let l = text.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
            guard l.count >= 5, l[0] == "1" else { return nil }
            self.init(tag: l[1].isEmpty ? nil : l[1], modified: l[2].isEmpty ? nil : l[2], total: Int64(l[3]), done: l[4] == "done")
        }
    }

    /// Where one key's file lives.
    private struct Place {
        let dir, file, part, note: URL

        init(_ dir: URL, name: String) {
            self.dir = dir
            part = dir.appendingPathComponent(".part")
            note = dir.appendingPathComponent(".about")
            // A name is one path component; the two of ours stay ours.
            let own = (name as NSString).lastPathComponent
            file = dir.appendingPathComponent([".part", ".about", "", ".", "..", "/"].contains(own) ? "file" + own.replacingOccurrences(of: "/", with: "") : own)
        }

        var had: Int64 { (try? FileManager.default.attributesOfItem(atPath: part.path)[.size] as? NSNumber)?.int64Value ?? 0 }
        var about: About? { (try? String(contentsOf: note, encoding: .utf8)).flatMap(About.init) }
        var hasFile: Bool { FileManager.default.fileExists(atPath: file.path) }

        func touch() { try? FileManager.default.setAttributes([.modificationDate: Date()], ofItemAtPath: dir.path) }
        func dropPart() { try? FileManager.default.removeItem(at: part) }
    }

    private func dir(_ key: String) -> URL {
        let hash = Insecure.SHA1.hash(data: Data(key.utf8)).prefix(12).map { String(format: "%02x", $0) }.joined()
        return root.appendingPathComponent(hash, isDirectory: true)
    }

    /// The file, whole. One try: when the link drops, what came stays and the
    /// error is thrown; calling again goes on from there. `open` asks the
    /// computer for the file with these headers. `progress`: the bytes here
    /// and, when known, of how many, only while the file is coming.
    func fetch(key: String, name: String, fixed: Bool = false, open: @escaping Open, progress: @escaping Progress = { _, _ in }) async throws -> URL {
        let at = Place(dir(key), name: name)
        try FileManager.default.createDirectory(at: at.dir, withIntermediateDirectories: true)
        var about = at.about
        // The last byte came, and the app went before it could say so.
        if let a = about, !a.done, a.total != nil, a.total == at.had, FileManager.default.fileExists(atPath: at.part.path) {
            about = try finish(at, a)
        }
        if let a = about, a.done, a.known || fixed, at.hasFile {
            if fixed {
                at.touch()
                return at.file
            }
            // Here already: a quick look whether the computer's is another by
            // now. One that can't be asked, or has it no longer, leaves this.
            let ask = Self.plain.merging(a.tag.map { ["If-None-Match": $0] } ?? ["If-Modified-Since": a.modified!]) { $1 }
            let now = await Self.within(quick) { try await open(ask) }
            try Task.checkCancellation()
            guard let now, (200 ..< 300).contains(now.0.status) else {
                at.touch()
                return at.file
            }
            return try await whole(at, now, progress)
        }
        let had = at.had
        if had > 0, let a = about, a.known {
            let got = try await open(Self.plain.merging(["Range": "bytes=\(had)-", "If-Range": a.tag ?? a.modified!]) { $1 })
            switch got.0.status {
            case 206:
                if let r = Self.range(got.0.header("content-range")), r.from == had, a.total == nil || r.of == nil || r.of == a.total {
                    return try await take(at, About(tag: a.tag, modified: a.modified, total: r.of ?? a.total), had: had, got.1, progress)
                }
                // Another piece than the one asked for: whole, below.
            case 416: break
            // Not the same file any more, or a refusal.
            default: return try await whole(at, got, progress)
            }
        }
        at.dropPart()
        return try await whole(at, try await open(Self.plain), progress)
    }

    private func whole(_ at: Place, _ got: Answer, _ progress: Progress) async throws -> URL {
        let (head, body) = got
        guard (200 ..< 300).contains(head.status) else {
            var said = Data()
            do { for try await chunk in body where said.count < 64 << 10 { said += chunk } } catch {}
            throw HerdrSent.refusal(status: head.status, body: said)
        }
        at.dropPart()
        // A weak tag doesn't promise the same bytes.
        let tag = head.header("etag").flatMap { $0.hasPrefix("W/") || $0.contains(where: \.isNewline) ? nil : $0 }
        let modified = head.header("last-modified").flatMap { $0.contains(where: \.isNewline) ? nil : $0 }
        return try await take(at, About(tag: tag, modified: modified, total: head.header("content-length").flatMap(Int64.init)), had: 0, body, progress)
    }

    /// Writes the body after the `had` bytes that are here.
    private func take(_ at: Place, _ about: About, had: Int64, _ body: AsyncThrowingStream<Data, Error>, _ progress: Progress) async throws -> URL {
        var got = had
        do {
            // Said before the first byte: a part nobody can tell the file of is no use.
            try Data(about.text.utf8).write(to: at.note, options: .atomic)
            if had == 0 { try Data().write(to: at.part) }
            let out = try FileHandle(forWritingTo: at.part)
            defer { try? out.close() }
            try out.seekToEnd()
            progress(got, about.total)
            for try await chunk in body {
                try out.write(contentsOf: chunk)
                got += Int64(chunk.count)
                progress(got, about.total)
            }
            // A reader that is told to stop sees the body just end.
            try Task.checkCancellation()
            if let total = about.total, got != total {
                if got > total { at.dropPart() }
                throw Short()
            }
        } catch {
            if !about.known { at.dropPart() }
            throw error
        }
        _ = try finish(at, about)
        return at.file
    }

    private func finish(_ at: Place, _ about: About) throws -> About {
        try? FileManager.default.removeItem(at: at.file)
        try FileManager.default.moveItem(at: at.part, to: at.file)
        var done = about
        done.done = true
        try Data(done.text.utf8).write(to: at.note, options: .atomic)
        at.touch()
        return done
    }

    /// Down to 90 % of the cap when over it, those used longest ago first;
    /// `busy` stay.
    func trim(busy: [String]) async {
        let fm = FileManager.default
        let stay = Set(busy.map { dir($0).lastPathComponent })
        let all = ((try? fm.contentsOfDirectory(at: root, includingPropertiesForKeys: nil)) ?? []).map { d in
            let names = (try? fm.contentsOfDirectory(atPath: d.path)) ?? []
            let size = names.reduce(Int64(0)) { sum, n in
                sum + ((try? fm.attributesOfItem(atPath: d.appendingPathComponent(n).path)[.size] as? NSNumber)?.int64Value ?? 0)
            }
            return (dir: d, size: size, at: (try? fm.attributesOfItem(atPath: d.path)[.modificationDate] as? Date) ?? .distantPast)
        }
        var sum = all.reduce(Int64(0)) { $0 + $1.size }
        guard sum > cap else { return }
        for one in all.sorted(by: { $0.at < $1.at }) {
            if sum <= cap / 10 * 9 { break }
            if stay.contains(one.dir.lastPathComponent) { continue }
            try? fm.removeItem(at: one.dir)
            sum -= one.size
        }
    }

    /// The body ended before (or after) the file's length.
    struct Short: LocalizedError {
        var errorDescription: String? { String(localized: "Connection lost") }
    }

    // The length is the file's own only when nothing packs the body on its way.
    private static let plain = ["Accept-Encoding": "identity"]

    /// `bytes 100-199/200`: where the piece starts, and the file's size.
    static func range(_ value: String?) -> (from: Int64, of: Int64?)? {
        guard let m = value?.wholeMatch(of: /\s*bytes\s+(\d+)-\d+\/(\d+|\*)\s*/), let from = Int64(m.1) else { return nil }
        return (from, Int64(m.2))
    }

    /// The answer, or nil when it fails or isn't here in time.
    private static func within(_ limit: Duration, _ ask: @escaping @Sendable () async throws -> Answer) async -> Answer? {
        await withTaskGroup(of: Answer?.self) { group in
            group.addTask { try? await ask() }
            group.addTask {
                try? await Task.sleep(for: limit)
                return nil
            }
            defer { group.cancelAll() }
            return await group.next() ?? nil
        }
    }
}

private extension RelayResponseHead {
    func header(_ name: String) -> String? {
        let v = headers.first { $0.key.caseInsensitiveCompare(name) == .orderedSame }?.value.trimmingCharacters(in: .whitespaces)
        return v?.isEmpty == false ? v : nil
    }
}

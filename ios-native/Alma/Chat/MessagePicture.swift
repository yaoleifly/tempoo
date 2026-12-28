import Foundation

/// One picture a message shows. The desktop sends a long picture as
/// overlapping parts ("shot (1 of 3).jpg"…) so that a model can read it; a
/// person sent one picture, and sees one: the server lays the parts over
/// each other again (`url`). A server that can't has no such picture, and
/// then each of `parts` is shown by itself.
struct MessagePicture: Identifiable, Equatable {
    let id: String
    let url: String
    var parts: [String] = []

    /// The pictures of a message's file parts, in order.
    static func all(of files: [Part]) -> [MessagePicture] {
        var out: [MessagePicture] = []
        var k = 0
        while k < files.count {
            if let whole = cut(files, at: k) {
                out.append(whole)
                k += whole.parts.count
                continue
            }
            if (files[k].mediaType ?? "").hasPrefix("image/") {
                out.append(MessagePicture(id: files[k].id, url: files[k].url ?? ""))
            }
            k += 1
        }
        return out
    }

    /// The picture whose first part is `files[k]`.
    private static func cut(_ files: [Part], at k: Int) -> MessagePicture? {
        guard let first = cutName(files[k].filename), first.i == 1, (2...8).contains(first.n), k + first.n <= files.count else { return nil }
        var urls: [String] = [], stored: [String] = []
        for j in 0..<first.n {
            guard let name = cutName(files[k + j].filename), name.base == first.base, name.i == j + 1, name.n == first.n,
                  let url = files[k + j].url, let cache = url.range(of: "/api/gallery/cache/"),
                  j == 0 || urls[0].hasPrefix(url[..<cache.upperBound]) else { return nil }
            let file = url[cache.upperBound...]
            guard !file.isEmpty, !file.contains(where: { "/?#%,".contains($0) }) else { return nil }
            urls.append(url)
            stored.append(String(file))
        }
        let server = urls[0].dropLast(stored[0].count)
        return MessagePicture(id: files[k].id, url: server + "joined/" + stored.joined(separator: ","), parts: urls)
    }

    /// "<base> (i of n).jpg", as the desktop names a part.
    private static func cutName(_ name: String?) -> (base: String, i: Int, n: Int)? {
        guard let name, name.hasSuffix(").jpg") || name.hasSuffix(").png"),
              let open = name.range(of: " (", options: .backwards) else { return nil }
        let words = name[open.upperBound...].dropLast(5).split(separator: " ", omittingEmptySubsequences: false)
        guard words.count == 3, words[1] == "of", let i = Int(words[0]), let n = Int(words[2]) else { return nil }
        return (String(name[..<open.lowerBound]), i, n)
    }
}

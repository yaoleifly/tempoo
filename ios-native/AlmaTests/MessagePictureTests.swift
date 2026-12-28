import XCTest
@testable import Alma

/// A long picture the desktop sent as parts is one picture in the chat.
final class MessagePictureTests: XCTestCase {
    private let cache = "http://localhost:23001/api/gallery/cache/"

    private func file(_ name: String?, _ stored: String, type: String = "image/jpeg", at: String? = nil) -> Part {
        var o: [String: JSONValue] = ["type": "file", "mediaType": .string(type), "url": .string((at ?? cache) + stored)]
        if let name { o["filename"] = .string(name) }
        return Part(.object(o))
    }

    private func urls(_ files: Part...) -> [String] {
        MessagePicture.all(of: files).map { $0.url.replacingOccurrences(of: cache, with: "") }
    }

    func testACutPictureIsOne() {
        let files = [
            file("a.png", "z.png", type: "image/png"),
            file("page (1 of 3).jpg", "a.jpg"), file("page (2 of 3).jpg", "b.jpg"), file("page (3 of 3).jpg", "c.jpg"),
            file("notes.pdf", "n.pdf", type: "application/pdf"),
        ]
        let shown = MessagePicture.all(of: files)
        XCTAssertEqual(shown.map(\.url), [cache + "z.png", cache + "joined/a.jpg,b.jpg,c.jpg"])
        XCTAssertEqual(shown.last?.parts, [cache + "a.jpg", cache + "b.jpg", cache + "c.jpg"])
    }

    func testTwoCutPicturesStayTwo() {
        XCTAssertEqual(
            urls(file("x (1 of 2).jpg", "a.jpg"), file("x (2 of 2).jpg", "b.jpg"),
                 file("x (1 of 2).jpg", "c.jpg"), file("x (2 of 2).jpg", "d.jpg")),
            ["joined/a.jpg,b.jpg", "joined/c.jpg,d.jpg"])
    }

    func testAnythingElseStaysAsSent() {
        // A part is missing, out of order, of another picture, or stored elsewhere.
        XCTAssertEqual(urls(file("x (1 of 2).jpg", "a.jpg")), ["a.jpg"])
        XCTAssertEqual(urls(file("x (2 of 2).jpg", "b.jpg")), ["b.jpg"])
        XCTAssertEqual(urls(file("x (2 of 2).jpg", "b.jpg"), file("x (1 of 2).jpg", "a.jpg")), ["b.jpg", "a.jpg"])
        XCTAssertEqual(urls(file("x (1 of 2).jpg", "a.jpg"), file("y (2 of 2).jpg", "b.jpg")), ["a.jpg", "b.jpg"])
        XCTAssertEqual(urls(file("x (1 of 1).jpg", "a.jpg"), file(nil, "b.jpg")), ["a.jpg", "b.jpg"])
        XCTAssertEqual(
            urls(file("x (1 of 2).jpg", "a.jpg"), file("x (2 of 2).jpg", "AA==", at: "data:image/jpeg;base64,")),
            ["a.jpg", "data:image/jpeg;base64,AA=="])
    }
}

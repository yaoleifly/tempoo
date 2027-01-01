import XCTest
@testable import Alma

/// Image paths in agent text, shown as the pictures they name.
final class HerdrMediaTests: XCTestCase {
    func testFindsAPathAfterCJKPunctuationAndStopsAtIt() {
        XCTAssertEqual(HerdrMedia.imagePaths(in: "- 全开：/private/tmp/a-b/wide-top.png\n- 半开：/tmp/book.png。"), ["/private/tmp/a-b/wide-top.png", "/tmp/book.png"])
        XCTAssertEqual(HerdrMedia.imagePaths(in: "截图在 `/tmp/a.png`，和 ~/Desktop/b.JPG"), ["/tmp/a.png", "~/Desktop/b.JPG"])
        XCTAssertEqual(HerdrMedia.imagePaths(in: "(/tmp/x.webp)"), ["/tmp/x.webp"])
    }

    func testLeavesURLsWordsAndOtherFilesAlone() {
        XCTAssertEqual(HerdrMedia.imagePaths(in: "https://example.com/a.png and src/b.png and /tmp/a.png.bak and /tmp/notes.txt"), [])
    }

    /// The quick check before the pattern lets every extension through, in any case.
    func testEveryExtensionInAnyCase() {
        for ext in ["png", "JPG", "Jpeg", "gif", "WEBP", "heic"] {
            XCTAssertEqual(HerdrMedia.imagePaths(in: "see /tmp/a.\(ext)"), ["/tmp/a.\(ext)"], ext)
        }
        XCTAssertEqual(HerdrMedia.imagePaths(in: "rg -n \"step 1\" src/ and a.pn"), [])
        XCTAssertEqual(HerdrMedia.imagePaths(in: "/tmp/a."), [])
    }

    // MARK: a chat on another computer (postmortem/798)

    private static let shot = "/Users/me/Library/Application Support/alma/herdr/uploads/20261230-0101-ab.png"

    func testAPictureIsReadFromTheComputerTheChatRunsOn() {
        XCTAssertEqual(HerdrMedia.url(for: "/tmp/a b+c&d.png", machine: "studio"), "/api/herdr/machine/read?machine=studio&path=/tmp/a%20b%2Bc%26d.png")
        for here in [nil, ""] as [String?] {
            XCTAssertEqual(HerdrMedia.url(for: "/tmp/a.png", machine: here), "/api/herdr/file?path=/tmp/a.png")
        }
        // The server's own pictures, and a home it knows only as its own.
        XCTAssertEqual(HerdrMedia.url(for: "/api/herdr/image/1.png", machine: "studio"), "/api/herdr/image/1.png")
        XCTAssertEqual(HerdrMedia.url(for: "~/a.png", machine: "studio"), "/api/herdr/file?path=~/a.png")
    }

    /// Pictures sent before uploads went there are still on this computer;
    /// any other file of the same path here is another picture.
    func testOnlyAnUploadFallsBackToThisComputer() {
        XCTAssertEqual(HerdrMedia.fallback(for: Self.shot, machine: "studio"), [HerdrMedia.url(for: Self.shot, machine: nil)])
        XCTAssertEqual(HerdrMedia.fallback(for: Self.shot, machine: nil), [])
        XCTAssertEqual(HerdrMedia.fallback(for: "/tmp/a.png", machine: "studio"), [])
    }

    /// The lightbox finds the picture tapped by its URL.
    func testTheGalleryHasTheRowsURLs() {
        let item = HerdrChatItem(.object(["id": "u1", "kind": "user", "text": .string("look at \(Self.shot.replacingOccurrences(of: " ", with: "_")) and /tmp/b.png")]))!
        let refs = HerdrMedia.imagePaths(in: item.text ?? "")
        XCTAssertEqual(refs.count, 2)
        for machine in [nil, "studio"] as [String?] {
            XCTAssertEqual(item.imageURLs(machine: machine), refs.map { HerdrMedia.url(for: $0, machine: machine) })
        }
    }
}

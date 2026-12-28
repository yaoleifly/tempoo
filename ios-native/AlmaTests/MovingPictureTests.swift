import ImageIO
import SwiftUI
import UniformTypeIdentifiers
import XCTest

@testable import Alma

/// A GIF plays where it is opened (postmortem 597).
final class MovingPictureTests: XCTestCase {
    /// Red, then blue, a tenth of a second each; `frames` of them.
    private func picture(_ type: UTType, _ w: Int, _ h: Int, frames: Int) -> Data {
        let data = NSMutableData()
        let out = CGImageDestinationCreateWithData(data, type.identifier as CFString, frames, nil)!
        for n in 0..<frames {
            let c = CGContext(data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: 0, space: CGColorSpace(name: CGColorSpace.sRGB)!,
                              bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
            c.setFillColor(n % 2 == 0 ? CGColor(srgbRed: 1, green: 0, blue: 0, alpha: 1) : CGColor(srgbRed: 0, green: 0, blue: 1, alpha: 1))
            c.fill(CGRect(x: 0, y: 0, width: w, height: h))
            let props: [CFString: Any] = type == .gif
                ? [kCGImagePropertyGIFDictionary: [kCGImagePropertyGIFDelayTime: 0.1]]
                : type == .png && frames > 1 ? [kCGImagePropertyPNGDictionary: [kCGImagePropertyAPNGDelayTime: 0.1]] : [:]
            CGImageDestinationAddImage(out, c.makeImage()!, props as CFDictionary)
        }
        XCTAssertTrue(CGImageDestinationFinalize(out))
        return data as Data
    }

    func testOnlyOneThatMovesIsPlayed() {
        XCTAssertTrue(MovingPicture.moves(picture(.gif, 30, 20, frames: 2)))
        XCTAssertTrue(MovingPicture.moves(picture(.png, 30, 20, frames: 2)))
        XCTAssertFalse(MovingPicture.moves(picture(.gif, 30, 20, frames: 1)))
        XCTAssertFalse(MovingPicture.moves(picture(.png, 30, 20, frames: 1)))
        XCTAssertFalse(MovingPicture.moves(picture(.jpeg, 30, 20, frames: 1)))
        // Several pictures in one file, but no frames.
        XCTAssertFalse(MovingPicture.moves(picture(.tiff, 30, 20, frames: 2)))
        XCTAssertFalse(MovingPicture.moves(picture(.gif, 2100, 2100, frames: 2)), "too large to unpack over and over")
        XCTAssertFalse(MovingPicture.moves(Data("GIF89a".utf8)))
        XCTAssertFalse(MovingPicture.moves(Data()))
    }

    @MainActor private func window(_ view: some View) throws -> UIWindow {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UIHostingController(rootView: view.ignoresSafeArea())
        window.makeKeyAndVisible()
        return window
    }

    /// "red", "blue" or "" in the middle of the window.
    @MainActor private func middle(_ window: UIWindow, save: String) -> String {
        let image = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
        }
        var px = [UInt8](repeating: 0, count: 4)
        let c = CGContext(data: &px, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 4, space: CGColorSpace(name: CGColorSpace.sRGB)!,
                          bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
        let cg = image.cgImage!
        c.draw(cg, in: CGRect(x: -cg.width / 2, y: -cg.height / 2, width: cg.width, height: cg.height))
        let found = px[0] > 180 && px[2] < 90 ? "red" : px[2] > 180 && px[0] < 90 ? "blue" : ""
        if ProcessInfo.processInfo.environment["GIF_SHOTS"] != nil {
            try? image.pngData()?.write(to: URL(fileURLWithPath: "/tmp/gif-\(save)-\(found).png"))
        }
        return found
    }

    @MainActor private func seen(_ window: UIWindow, save: String, for seconds: Double = 2) async throws -> Set<String> {
        var found = Set<String>()
        let end = Date.now.addingTimeInterval(seconds)
        while Date.now < end {
            try await Task.sleep(for: .milliseconds(60))
            found.insert(middle(window, save: save))
        }
        return found
    }

    @MainActor func testItPlaysFittedInItsPage() async throws {
        let gif = picture(.gif, 60, 40, frames: 2)
        let window = try window(VStack { PlayingImage(image: UIImage(data: gif)!, moving: gif) })
        let found = try await seen(window, save: "page")
        XCTAssertEqual(found, ["red", "blue"])
        // As wide as the page, as tall as the picture's shape says.
        let player = try XCTUnwrap(all(MovingPicture.Player.self, in: window).first)
        XCTAssertEqual(player.bounds.width, window.bounds.width, accuracy: 1)
        XCTAssertEqual(player.bounds.height, window.bounds.width * 40 / 60, accuracy: 1)
    }

    @MainActor func testTheViewerPlaysTheOpenPicture() async throws {
        let gif = picture(.gif, 60, 40, frames: 2)
        // A workspace's file: its path alone doesn't lead to it.
        let item = Lightbox.Item(image: UIImage(data: gif)!, url: "clips/blink.gif", urls: ["clips/blink.gif"], data: gif)
        let window = try window(ImageLightboxView(item: item, dismiss: {}))
        let found = try await seen(window, save: "viewer")
        XCTAssertTrue(found.isSuperset(of: ["red", "blue"]), "\(found)")
    }

    @MainActor func testItRestsOnceItIsGone() async throws {
        let gif = picture(.gif, 60, 40, frames: 2)
        let window = try window(PlayingImage(image: UIImage(data: gif)!, moving: gif))
        _ = try await seen(window, save: "rest", for: 0.5)
        weak var player = all(MovingPicture.Player.self, in: window).first
        XCTAssertNotNil(player)
        window.rootViewController = nil
        window.isHidden = true
        for _ in 0..<40 where player != nil { try await Task.sleep(for: .milliseconds(50)) }
        XCTAssertNil(player, "the frames still coming hold it")
    }

    @MainActor private func all<V: UIView>(_ kind: V.Type, in view: UIView) -> [V] {
        ((view as? V).map { [$0] } ?? []) + view.subviews.flatMap { all(kind, in: $0) }
    }
}

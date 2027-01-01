import SwiftUI
import XCTest
@testable import Alma

/// A bot's own picture as its avatar.
final class BotPictureTests: XCTestCase {
    private static let id = "0123456789abcdef0123456789abcdef"

    /// A wide photo whose middle square is blue with a pale disc.
    private static func photo() -> Data {
        let f = UIGraphicsImageRendererFormat()
        f.scale = 1
        f.opaque = true
        return UIGraphicsImageRenderer(size: CGSize(width: 1800, height: 1200), format: f).pngData { ctx in
            UIColor.systemRed.setFill()
            ctx.fill(CGRect(x: 0, y: 0, width: 1800, height: 1200))
            UIColor(red: 0.15, green: 0.43, blue: 0.75, alpha: 1).setFill()
            ctx.fill(CGRect(x: 300, y: 0, width: 1200, height: 1200))
            UIColor(red: 0.96, green: 0.84, blue: 0.66, alpha: 1).setFill()
            ctx.cgContext.fillEllipse(in: CGRect(x: 500, y: 200, width: 800, height: 800))
        }
    }

    func testTheTokenKeepsTheFace() {
        let full = "f:cloud:happy:\(Self.id)"
        let spec = BotAvatarSpec.resolve(avatar: full, seed: "x")
        XCTAssertEqual(spec.picture, Self.id)
        XCTAssertEqual(spec.shape, .cloud)
        XCTAssertEqual(spec.expr, .happy)
        XCTAssertEqual(spec.token, full)
        XCTAssertEqual(BotAvatarSpec.resolve(avatar: "f:cloud:happy", seed: "x").token, "f:cloud:happy")
        for bad in ["f:cloud:happy:../soul", "f:cloud:happy:", "f:cloud:happy:\(Self.id.uppercased())", "f:cloud:happy:\(Self.id):x"] {
            XCTAssertEqual(BotAvatarSpec.resolve(avatar: bad, seed: "x").picture, "", bad)
        }
    }

    func testSentAsASmallSquare() async throws {
        let square = try XCTUnwrap(BotPicture.square(Self.photo()))
        let image = try XCTUnwrap(UIImage(data: square)?.cgImage)
        XCTAssertEqual(image.width, BotPicture.side)
        XCTAssertEqual(image.height, BotPicture.side)
        XCTAssertLessThan(square.count, 60_000)
        XCTAssertNil(BotPicture.square(Data("words".utf8)))

        let b = PictureBackend(square)
        let id = try await AlmaAPI(backend: b).saveBotPicture(square)
        XCTAssertEqual(id, Self.id)
        XCTAssertEqual(b.sent, square)
        // An older computer has no such route.
        b.old = true
        do {
            _ = try await AlmaAPI(backend: b).saveBotPicture(square)
            XCTFail("saved on a computer that keeps no pictures")
        } catch {
            XCTAssertTrue(error.localizedDescription.contains("Alma"), error.localizedDescription)
        }
    }

    /// Shown once read, and the face when the picture is gone.
    @MainActor
    func testShown() async throws {
        let square = try XCTUnwrap(BotPicture.square(Self.photo()))
        let gone = "ffffffffffffffffffffffffffffffff"
        let app = AppModel()
        app.useBackendForTesting(PictureBackend(square))
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        for dark in [false, true] {
            let window = UIWindow(windowScene: scene)
            window.overrideUserInterfaceStyle = dark ? .dark : .light
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 420)
            let moods: [BotMood] = [.idle, .thinking, .notify, .error, .sleep]
            window.rootViewController = UIHostingController(rootView: VStack(alignment: .leading, spacing: 12) {
                ForEach([18, 24, 40, 56], id: \.self) { size in
                    HStack(spacing: 14) {
                        ForEach(moods, id: \.rawValue) { mood in
                            BotAvatarCircle(avatar: "f:cloud:happy:\(Self.id)", colorHex: "#ec4899", size: CGFloat(size), mood: mood)
                        }
                    }
                }
                BotAvatarCircle(avatar: "f:cloud:happy:\(gone)", colorHex: "#ec4899", size: 56)
            }
            .padding(20)
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(Theme.Surface.background)
            .environment(app))
            window.isHidden = false
            var image = UIImage()
            for _ in 0..<40 {
                try await Task.sleep(for: .milliseconds(100))
                image = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
                if ImageCache.shared.cached(BotPicture.path(Self.id)) != nil { break }
            }
            try await Task.sleep(for: .milliseconds(400))
            image = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
            XCTAssertNotNil(ImageCache.shared.cached(BotPicture.path(Self.id)))
            if let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] {
                try image.pngData()?.write(to: URL(fileURLWithPath: dir).appendingPathComponent("bot-picture-\(dark ? "dark" : "light").png"))
            }
            window.isHidden = true
        }
    }

    /// Alma's own picture stands where her face does, with the dot that says
    /// she is at work; her own face without one (X: @LockUrLep, #387).
    @MainActor
    func testAlmasOwnPicture() async throws {
        func alma(_ avatar: String?, enabled: Bool = true) throws -> BotProfile {
            var j: [String: JSONValue] = ["id": "alma", "slug": "alma", "name": "Alma", "isDefault": true, "enabled": .bool(enabled)]
            if let avatar { j["avatar"] = .string(avatar) }
            return try XCTUnwrap(BotProfile(.object(j)))
        }
        let other = try XCTUnwrap(BotProfile(["id": "mia", "slug": "mia", "name": "Mia", "enabled": true, "avatar": .string("f:cloud:happy:\(Self.id)")]))
        let square = try XCTUnwrap(BotPicture.square(Self.photo()))
        let app = AppModel()
        app.useBackendForTesting(PictureBackend(square))
        for (avatar, want) in [(nil, nil), ("f:pebble:calm", nil), ("✨", nil), ("f:pebble:calm:\(Self.id)", Self.id)] as [(String?, String?)] {
            app.bots.devSeed([other, try alma(avatar)])
            XCTAssertEqual(app.bots.defaultPicture, want, avatar ?? "none")
        }
        app.bots.devSeed([try alma("f:pebble:calm:\(Self.id)", enabled: false)])
        XCTAssertNil(app.bots.defaultPicture)

        app.bots.devSeed([try alma("f:pebble:calm:\(Self.id)")])
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 200, height: 200)
        window.rootViewController = UIHostingController(rootView: MascotBadge(model: nil, size: 100)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(Theme.Surface.background)
            .ignoresSafeArea()
            .environment(app))
        window.isHidden = false
        defer { window.isHidden = true }
        var middle = [UInt8](repeating: 0, count: 4)
        for _ in 0..<50 {
            try await Task.sleep(for: .milliseconds(100))
            let shot = UIGraphicsImageRenderer(bounds: window.bounds).image { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
            let one = try XCTUnwrap(CGContext(data: &middle, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 4,
                                              space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue))
            one.draw(try XCTUnwrap(shot.cgImage), in: CGRect(x: -99.5, y: -99.5, width: 200, height: 200))
            if middle[0] > 235, middle[2] < 190 { break }
        }
        // The pale disc in the middle of the photo.
        XCTAssertEqual(Double(middle[0]), 245, accuracy: 8)
        XCTAssertEqual(Double(middle[1]), 214, accuracy: 8)
        XCTAssertEqual(Double(middle[2]), 168, accuracy: 10)
    }

    /// The picker with a picture chosen, to look at (DESIGN_SHOTS_DIR).
    @MainActor
    func testPickerShot() async throws {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { throw XCTSkip("no DESIGN_SHOTS_DIR") }
        let app = AppModel()
        app.useBackendForTesting(PictureBackend(try XCTUnwrap(BotPicture.square(Self.photo()))))
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        for avatar in ["f:cloud:happy:\(Self.id)", "f:cloud:happy"] {
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 620)
            window.rootViewController = UIHostingController(rootView: Form {
                Section("Avatar") { BotAvatarPickerView(avatar: .constant(avatar), color: .constant("#ec4899"), seed: "mia") }
            }.environment(app).environment(\.locale, Locale(identifier: "zh-Hans")))
            window.isHidden = false
            try await Task.sleep(for: .seconds(2))
            let png = UIGraphicsImageRenderer(bounds: window.bounds).pngData { _ in window.drawHierarchy(in: window.bounds, afterScreenUpdates: true) }
            try png.write(to: URL(fileURLWithPath: dir).appendingPathComponent(avatar.count > 20 ? "bot-picker-picture.png" : "bot-picker-face.png"))
            window.isHidden = true
        }
    }
}

private final class PictureBackend: Backend, @unchecked Sendable {
    private static let id = "0123456789abcdef0123456789abcdef"
    private let lock = NSLock()
    private let picture: Data
    private var got: Data?
    private var refuses = false
    var sent: Data? { lock.withLock { got } }
    var old: Bool {
        get { lock.withLock { refuses } }
        set { lock.withLock { refuses = newValue } }
    }
    var displayName: String { "Test" }
    var isEncrypted: Bool { false }

    init(_ picture: Data) { self.picture = picture }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        if method == "POST", path == "/api/bots/pictures", !old {
            let data = body.flatMap { JSONValue.parse($0)?["data"]?.string }.flatMap { Data(base64Encoded: $0) }
            lock.withLock { got = data }
            return HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: JSONValue.object(["id": .string(Self.id)]).encoded())
        }
        if method == "GET", path == "/api/bots/pictures/\(Self.id)" {
            return HTTPResponse(status: 200, headers: ["content-type": "image/jpeg"], body: picture)
        }
        return HTTPResponse(status: 404, headers: ["content-type": "application/json"], body: Data("{}".utf8))
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.timedOut)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.timedOut) }
    func shutdown() async {}
}

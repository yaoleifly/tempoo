import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// SwiftUI draws a yellow block with a no-entry sign where a shader's layer
/// holds a UIKit view. While a send's words fly, their bubble has one behind
/// it (SendFlightMark), and with Chat water on its text is such a layer: the
/// mark has to stay outside the water. Reported by Been on Discord.
@MainActor
final class SendFlightSignTests: XCTestCase {
    private var water = false
    override func setUp() async throws {
        water = EffectsPrefs.shared.chatWater
        EffectsPrefs.shared.chatWater = true
    }
    override func tearDown() async throws { EffectsPrefs.shared.chatWater = water }

    private let words = "Look at why the archive fails again"

    private func mine(_ quote: Bool = false) -> ChatMessage {
        var meta: [String: JSONValue] = [:]
        if quote { meta["replyTo"] = .object(["messageId": "m0", "text": "Which one?", "author": "Alma"]) }
        return ChatMessage(.object([
            "id": "sent", "threadId": "t1", "createdAt": "2026-12-27T08:00:00Z", "metadata": .object(meta),
            "message": .object(["role": "user", "parts": .array([.object(["type": "text", "text": .string(words)])])]),
        ]))!
    }

    func testAlmasOwnChat() async throws {
        try await fly("alma", MessageRow(message: mine(), isLast: true, generating: false))
        try await fly("alma-personal", MessageRow(message: mine(), isLast: true, generating: false).environment(\.personalChat, true))
    }

    func testABotsChat() async throws {
        for quote in [false, true] {
            let message = mine(quote)
            let row = try XCTUnwrap(BotIMLayout.rows(for: [message], kind: .dm).first)
            try await fly(quote ? "bot-quote" : "bot", BotIMRow(info: row, message: message))
        }
    }

    func testAnAgentsChat() async throws {
        // On its way ("sending-…") its bubble has a mark all along, for the
        // queue it may yet go to (BubbleHandover).
        for id in ["sent", "sending-1"] {
            let item = try XCTUnwrap(HerdrChatItem(.object(["id": .string(id), "kind": "user", "text": .string(words)])))
            try await fly("agent-\(id)", AgentChatItemView(item: item), key: id)
        }
    }

    /// Sends the words from under `row`, whose bubble they fly into, and
    /// looks at the page before, on the way and after.
    private func fly(_ name: String, _ row: some View, key: String = "sent") async throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let flight = SendFlight()
        let origin = SendFlightOrigin()
        let window = UIWindow(windowScene: scene)
        window.overrideUserInterfaceStyle = .light
        window.frame = CGRect(x: 0, y: 0, width: 402, height: 420)
        window.rootViewController = UIHostingController(rootView: VStack {
            row
            Spacer(minLength: 0)
            Text(words).sendFlightOrigin(origin)
        }
        .padding(.vertical, 70)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Color.white)
        .environment(\.sendRippleLeaves, true)
        .environment(\.touchRipples, TouchRipples())
        .environment(BubbleHandover())
        .environment(flight))
        window.makeKeyAndVisible()
        defer { window.isHidden = true }
        try await Task.sleep(for: .milliseconds(500))
        XCTAssertEqual(yellow(shot(window, "\(name)-before")), 0, "\(name): before")
        flight.start(text: words, from: origin)
        XCTAssertNotNil(flight.launch, name)
        flight.claim(key, text: words)
        for _ in 0..<20 where flight.row == nil { try await Task.sleep(for: .milliseconds(20)) }
        XCTAssertNotNil(flight.row, "\(name): the words never found their bubble")
        XCTAssertEqual(yellow(shot(window, "\(name)-flying")), 0, "\(name): a no-entry sign instead of the bubble")
        flight.land()
        try await Task.sleep(for: .milliseconds(100))
        XCTAssertEqual(yellow(shot(window, "\(name)-landed")), 0, "\(name): after")
    }

    private func shot(_ window: UIWindow, _ name: String) -> UIImage {
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let image = UIGraphicsImageRenderer(bounds: window.bounds, format: format).image { _ in
            window.drawHierarchy(in: window.bounds, afterScreenUpdates: true)
        }
        let a = XCTAttachment(image: image)
        a.name = "sign-\(name)"
        a.lifetime = .keepAlways
        add(a)
        return image
    }

    /// Points of the sign's yellow: nothing on these pages is near it.
    private func yellow(_ image: UIImage) -> Int {
        guard let cg = image.cgImage else { return -1 }
        let (w, h) = (cg.width, cg.height)
        var px = [UInt8](repeating: 0, count: w * h * 4)
        let ctx = CGContext(data: &px, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4,
                            space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)
        ctx?.draw(cg, in: CGRect(x: 0, y: 0, width: w, height: h))
        return stride(from: 0, to: px.count, by: 4).count { px[$0] > 200 && px[$0 + 1] > 170 && px[$0 + 2] < 90 }
    }
}

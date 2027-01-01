import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// The project in an agent chat's title: its logo, else its letter, where a
/// folder stood.
@MainActor
final class WorkspaceMarkTests: XCTestCase {
    private func logo(_ color: UIColor = .blue) -> UIImage {
        UIGraphicsImageRenderer(size: CGSize(width: 24, height: 24)).image { c in
            color.setFill()
            c.fill(CGRect(x: 0, y: 0, width: 24, height: 24))
        }
    }

    private func workspace(_ id: String, _ label: String, also: [String] = [], machine: String? = nil) throws -> HerdrWorkspace {
        var ws = try XCTUnwrap(HerdrWorkspace(["workspace_id": .string(id), "label": .string(label)]))
        ws.also = also
        ws.machine = machine
        return ws
    }

    func testLogoComesFromTheWorkspaceOrOneFoldedIntoIt() throws {
        let img = logo()
        let ws = try workspace("w1", "alma", also: ["w9"])
        XCTAssertIdentical(AgentPaneView.Space(ws, icons: ["w1": img]).icon, img)
        XCTAssertIdentical(AgentPaneView.Space(ws, icons: ["w9": img]).icon, img)
        XCTAssertNil(AgentPaneView.Space(ws, icons: ["w2": img]).icon)
    }

    func testWithoutALogoItWearsItsLetter() throws {
        let here = AgentPaneView.Space(try workspace("w1", "alma"), icons: [:])
        XCTAssertEqual(here.letter, "A")
        XCTAssertEqual(here.title, "alma")
        // Another machine's: named with it, lettered by the project alone.
        let there = AgentPaneView.Space(try workspace("w2", "magpie", machine: "studio"), icons: [:])
        XCTAssertEqual(there.letter, "M")
        XCTAssertEqual(there.title, "magpie · studio")
    }

    /// The mark keeps the glass as tall as the folder left it, in the bar
    /// and in the short strip an iPhone Duo leaves, at any type size.
    func testTheMarkKeepsTheGlassItsHeight() {
        let saved = SlotRoom.last
        defer { SlotRoom.last = saved }
        func size<M: View>(_ type: DynamicTypeSize, @ViewBuilder _ mark: () -> M) -> CGSize {
            UIHostingController(rootView: TitleCapsule(title: "Fix the login", chevron: true, maxWidth: 334) {
                TitleToken(text: "alma", icon: mark)
            }.dynamicTypeSize(type)).sizeThatFits(in: CGSize(width: 1000, height: 200))
        }
        for slot in [SlotRoom(kind: .free), SlotRoom(kind: .clipped(33))] {
            SlotRoom.last = slot
            for type in [DynamicTypeSize.xSmall, .large, .xxxLarge] {
                let folder = size(type) { Image(systemName: "folder.fill") }
                for icon in [logo(), nil] {
                    let marked = size(type) { WorkspaceMark(icon: icon, letter: "A") }
                    XCTAssertEqual(marked.height, folder.height, accuracy: 0.5, "\(slot) \(type)")
                    XCTAssertEqual(marked.width, folder.width, accuracy: 6, "\(slot) \(type)")
                }
            }
        }
    }

    func testTheLogoIsDrawnInItsOwnColours() throws {
        let r = ImageRenderer(content: WorkspaceMark(icon: logo(UIColor(red: 0, green: 0, blue: 1, alpha: 1)), letter: "A").foregroundStyle(.red))
        r.scale = 3
        let img = try XCTUnwrap(r.cgImage)
        var px = [UInt8](repeating: 0, count: 4)
        let c = try XCTUnwrap(CGContext(data: &px, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 4,
                                        space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue))
        c.draw(img, in: CGRect(x: -CGFloat(img.width) / 2, y: -CGFloat(img.height) / 2, width: CGFloat(img.width), height: CGFloat(img.height)))
        XCTAssertGreaterThan(px[2], 200)
        XCTAssertLessThan(px[0], 60)
    }
}

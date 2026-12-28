import XCTest
@testable import Alma

/// The terminal faces are registered when first asked for, not by Info.plist (PM-523).
@MainActor
final class TerminalFontTests: XCTestCase {
    func testEveryFaceComesFromItsOwnFilesWithoutInfoPlist() throws {
        XCTAssertNil(Bundle.main.object(forInfoDictionaryKey: "UIAppFonts"), "opened at every launch when listed there")
        let names = [TerminalFont.jetbrains: "JetBrainsMonoNFM", .hack: "HackNFM", .cascadia: "CaskaydiaCoveNFM"]
        for face in TerminalFont.allCases {
            let font = face.uiFont(size: 12), name = try XCTUnwrap(names[face])
            XCTAssertEqual(font.fontName, name + "-Regular")
            // SwiftTerm finds the bold through the trait.
            let bold = try XCTUnwrap(font.fontDescriptor.withSymbolicTraits(.traitBold))
            XCTAssertEqual(UIFont(descriptor: bold, size: 12).fontName, name + "-Bold")
        }
    }
}

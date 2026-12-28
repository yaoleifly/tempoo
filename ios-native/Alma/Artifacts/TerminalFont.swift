// The Terminal tab's typeface. The Mac's prompt is full of Nerd Font glyphs
// (git branch, folder, powerline arrows); iOS ships no font that has them,
// so the app bundles a few patched monospace families and draws the
// prompt the way the Mac does. The system face is not offered: SwiftTerm
// derives its bold from the base font's descriptor, and a fallback
// cascade attached to a system font does not survive that, so every
// bold prompt segment would box out.

import CoreText
import UIKit

enum TerminalFont: String, CaseIterable, Identifiable, Sendable {
    case jetbrains, hack, cascadia

    var id: String { rawValue }

    var title: String {
        switch self {
        case .jetbrains: "JetBrains Mono"
        case .hack: "Hack"
        case .cascadia: "Cascadia Code"
        }
    }

    /// PostScript name of the bundled regular face; the bold face sits
    /// next to it and SwiftTerm finds it through the bold trait.
    private var postScriptName: String {
        switch self {
        case .jetbrains: "JetBrainsMonoNFM-Regular"
        case .hack: "HackNFM-Regular"
        case .cascadia: "CaskaydiaCoveNFM-Regular"
        }
    }

    static let defaultsKey = "terminal.font"
    static let changed = Notification.Name("TerminalFont.changed")

    /// A prompt line with the glyphs a Nerd Font is for.
    static let sample = "\u{E711} \u{E0A0} main  ~/alma \u{276F} ls"

    static var current: TerminalFont {
        get { Stored.string(defaultsKey).flatMap(TerminalFont.init) ?? .jetbrains }
        set {
            guard newValue != current else { return }
            UserDefaults.standard.set(newValue.rawValue, forKey: defaultsKey)
            NotificationCenter.default.post(name: changed, object: nil)
        }
    }

    func uiFont(size: CGFloat) -> UIFont {
        load()
        return UIFont(name: postScriptName, size: size) ?? UIFont.monospacedSystemFont(ofSize: size, weight: .regular)
    }

    /// Registers the face's two files the first time it is asked for. In
    /// Info.plist, iOS opened all six (16 MB) at every launch, before the
    /// app's first line ran, for people who never open a terminal too (PM-523).
    /// From any thread; FirstUse asks once the first screen is up.
    func load() {
        switch self {
        case .jetbrains: Files.jetbrains
        case .hack: Files.hack
        case .cascadia: Files.cascadia
        }
    }

    private enum Files {
        static let jetbrains: Void = register("JetBrainsMonoNerdFontMono")
        static let hack: Void = register("HackNerdFontMono")
        static let cascadia: Void = register("CaskaydiaCoveNerdFontMono")

        private static func register(_ family: String) {
            for weight in ["Regular", "Bold"] {
                guard let url = Bundle.main.url(forResource: "\(family)-\(weight)", withExtension: "ttf") else { continue }
                CTFontManagerRegisterFontsForURL(url as CFURL, .process, nil)
            }
        }
    }
}

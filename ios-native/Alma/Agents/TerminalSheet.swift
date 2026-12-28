// The rows of a pane's page on the screen, a layer each: made as they come
// near, and only moved by a scroll.

import SwiftUI
import UIKit

/// Terminal output on a fixed grid: lines never wrap, and every character
/// keeps its column, so boxes and TUIs look as they do on the Mac.
///
/// All rows are one height, so where each belongs is known without making
/// it, and only those near the screen are made. A history of 20,000 lines
/// was that many `Text`s: the page stood still for a second when it came,
/// and held up to 1.7 GB (postmortem/557).
struct TerminalGrid: View {
    let page: TerminalPage
    let fontSize: CGFloat
    let columns: Int
    var scheme: TerminalScheme?
    /// While typing, a long press is the arrow keys' (AgentScreenView), not a copy's.
    var selectable = true

    @Environment(\.displayScale) private var scale

    var body: some View {
        let face = TerminalRowFace(font: TerminalFont.current.uiFont(size: fontSize), scheme: scheme, scale: scale)
        Sheet(page: page, face: face, selectable: selectable)
            .frame(width: CGFloat(max(columns, page.widest)) * face.cell, height: CGFloat(page.rows.count) * face.height)
    }

    private struct Sheet: UIViewRepresentable {
        let page: TerminalPage
        let face: TerminalRowFace
        let selectable: Bool

        func makeUIView(context: Context) -> TerminalSheet { TerminalSheet() }
        func updateUIView(_ sheet: TerminalSheet, context: Context) { sheet.show(page, face: face, selectable: selectable) }
    }
}

/// What a row is drawn with.
struct TerminalRowFace: Equatable {
    let font: UIFont
    let scheme: TerminalScheme?
    /// One cell's width.
    let cell: CGFloat
    /// A row's height: the font's, on whole pixels.
    let height: CGFloat
    /// Where a row's letters stand, from its top.
    let baseline: CGFloat
    let scale: CGFloat

    @MainActor init(font: UIFont, scheme: TerminalScheme?, scale: CGFloat) {
        self.font = font
        self.scheme = scheme
        self.scale = max(scale, 1)
        cell = TerminalCells.cell(font)
        height = Self.height(font, scale: scale)
        baseline = (font.ascender * self.scale).rounded() / self.scale
    }

    static func height(_ font: UIFont, scale: CGFloat) -> CGFloat {
        let scale = max(scale, 1)
        return max(1, (font.lineHeight * scale).rounded(.up)) / scale
    }
}

/// The page's rows, in the scroll view it finds itself in.
final class TerminalSheet: UIView, @preconcurrency UIEditMenuInteractionDelegate, UIGestureRecognizerDelegate {
    private var page = TerminalPage()
    private var ink: TerminalInk?
    /// The rows that are made, by number.
    private(set) var rows: [Int: TerminalRowLayer] = [:]
    private var spare: [TerminalRowLayer] = []
    /// The rows last asked for, so that a scroll within them does nothing.
    private var made: Range<Int>?

    private weak var scroll: UIScrollView?
    private var watches: [NSKeyValueObservation] = []

    /// Rows are made this far before they are seen, and let go this far
    /// after: a keyboard that comes up moves the page at once and slides it
    /// afterwards, over rows that must still be there.
    private static let ahead: CGFloat = 60
    private static let behind: CGFloat = 480

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        addInteraction(menu)
        press.delegate = self
        press.cancelsTouchesInView = false
        addGestureRecognizer(press)
        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (sheet: TerminalSheet, _: UITraitCollection) in
            guard let face = sheet.ink?.face else { return }
            sheet.draw(with: face)
        }
    }

    required init?(coder: NSCoder) { fatalError() }

    // MARK: Rows

    func show(_ page: TerminalPage, face: TerminalRowFace, selectable: Bool) {
        press.isEnabled = selectable
        self.page = page
        if face != ink?.face {
            draw(with: face)
        } else if let ink {
            for (n, layer) in rows {
                if let row = row(n) { layer.take(row, ink: ink) } else { letGo(n) }
            }
        }
        made = nil
        setNeedsLayout()
    }

    private func row(_ n: Int) -> TerminalPage.Row? {
        let i = n - page.first
        return page.rows.indices.contains(i) ? page.rows[i] : nil
    }

    private func draw(with face: TerminalRowFace) {
        for n in Array(rows.keys) { letGo(n) }
        ink = TerminalInk(face: face, traits: traitCollection)
        made = nil
        setNeedsLayout()
    }

    private func letGo(_ n: Int) {
        guard let layer = rows.removeValue(forKey: n) else { return }
        layer.clear()
        if spare.count < 48 { spare.append(layer) } else { layer.removeFromSuperlayer() }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        settle()
    }

    /// Makes the rows that have come near and lets go of those far away.
    private func settle() {
        guard let ink, window != nil || scroll == nil else { return }
        let height = ink.face.height
        let seen = scroll.map { $0.convert($0.bounds, to: self) } ?? bounds
        let all = page.first..<page.end
        let want = Self.near(seen.insetBy(dx: 0, dy: -Self.ahead), first: page.first, height: height).clamped(to: all)
        guard want != made else { return }
        let moved = made == nil
        made = want
        if moved {
            for (n, layer) in rows { layer.stand(at: CGFloat(n - page.first) * height) }
        } else {
            // Not when the page itself changed: a history that lands above
            // is scrolled past only after this, and the rows on the screen
            // would be made twice.
            let keep = Self.near(seen.insetBy(dx: 0, dy: -Self.behind), first: page.first, height: height)
            for n in Array(rows.keys) where !keep.contains(n) { letGo(n) }
        }
        for n in want where rows[n] == nil {
            let layer = spare.popLast() ?? TerminalRowLayer()
            if layer.superlayer == nil { self.layer.addSublayer(layer) }
            layer.take(page.rows[n - page.first], ink: ink)
            layer.stand(at: CGFloat(n - page.first) * height)
            rows[n] = layer
        }
        mark()
    }

    /// The numbers of the rows that `part` of the page touches, past its
    /// ends too.
    nonisolated static func near(_ part: CGRect, first: Int, height: CGFloat) -> Range<Int> {
        guard height > 0, part.minY.isFinite, part.maxY.isFinite, part.height > 0 else { return first..<first }
        return first + Int((part.minY / height).rounded(.down))..<first + Int((part.maxY / height).rounded(.up))
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        var above = superview
        while let view = above, !(view is UIScrollView) { above = view.superview }
        scroll = window == nil ? nil : above as? UIScrollView
        watches = scroll.map { scroll in
            [scroll.observe(\.contentOffset) { [weak self] _, _ in MainActor.assumeIsolated { self?.scrolled() } },
             scroll.observe(\.frame) { [weak self] _, _ in MainActor.assumeIsolated { self?.scrolled() } }]
        } ?? []
        if window == nil {
            // Another page is over this one.
            for n in Array(rows.keys) { letGo(n) }
            for layer in spare { layer.removeFromSuperlayer() }
            spare = []
        }
        made = nil
        setNeedsLayout()
    }

    private func scrolled() {
        // A new page is laid out first, and its place settled with it.
        if made != nil { settle() }
    }

    // MARK: Copying a row

    private lazy var menu = UIEditMenuInteraction(delegate: self)
    private lazy var press = UILongPressGestureRecognizer(target: self, action: #selector(pressed))
    private var picked: (number: Int, text: String)?
    private var marker: StillLayer?

    @objc private func pressed() {
        guard press.state == .began, let height = ink?.face.height else { return }
        let at = press.location(in: self)
        let n = page.first + Int((at.y / height).rounded(.down))
        guard let text = row(n)?.plain, Self.saysSomething(text) else { return }
        picked = (n, text)
        Haptics.impact(.medium)
        mark()
        menu.presentEditMenu(with: UIEditMenuConfiguration(identifier: nil, sourcePoint: at))
    }

    /// Whether a row holds more than spaces and the sides of a box.
    nonisolated static func saysSomething(_ text: String) -> Bool {
        text.unicodeScalars.contains { !$0.properties.isWhitespace && !(0x2500...0x259F).contains($0.value) }
    }

    /// Paints the row whose menu is open.
    private func mark() {
        guard let picked, let layer = rows[picked.number] else {
            marker?.removeFromSuperlayer()
            marker = nil
            return
        }
        let marker = marker ?? StillLayer()
        marker.backgroundColor = tintColor.withAlphaComponent(0.35).cgColor
        marker.zPosition = 2
        marker.frame = layer.cells
        if marker.superlayer == nil { self.layer.addSublayer(marker) }
        self.marker = marker
    }

    func editMenuInteraction(_ interaction: UIEditMenuInteraction, menuFor configuration: UIEditMenuConfiguration,
                             suggestedActions: [UIMenuElement]) -> UIMenu? {
        guard let text = picked?.text else { return nil }
        return UIMenu(children: [
            UIAction(title: String(localized: "Copy")) { _ in UIPasteboard.general.string = text },
            UIAction(title: String(localized: "Share")) { [weak self] _ in self?.share(text) },
        ])
    }

    func editMenuInteraction(_ interaction: UIEditMenuInteraction, targetRectFor configuration: UIEditMenuConfiguration) -> CGRect {
        guard let picked, let layer = rows[picked.number] else { return .null }
        // Over the finger, not over the middle of a line wider than the phone.
        return CGRect(x: configuration.sourcePoint.x, y: layer.cells.minY, width: 1, height: layer.cells.height)
    }

    func editMenuInteraction(_ interaction: UIEditMenuInteraction, willDismissMenuFor configuration: UIEditMenuConfiguration,
                             animator: any UIEditMenuInteractionAnimating) {
        picked = nil
        mark()
    }

    private func share(_ text: String) {
        var page = window?.rootViewController
        while let next = page?.presentedViewController { page = next }
        let sheet = UIActivityViewController(activityItems: [text], applicationActivities: nil)
        sheet.popoverPresentationController?.sourceView = self
        sheet.popoverPresentationController?.sourceRect = CGRect(origin: press.location(in: self), size: CGSize(width: 1, height: 1))
        page?.present(sheet, animated: true)
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer,
                           shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool { true }

    // MARK: VoiceOver

    private final class Spoken: UIAccessibilityElement {
        var row: TerminalPage.Row?
    }

    private var spoken: [Int: Spoken] = [:]

    override var isAccessibilityElement: Bool {
        get { false }
        set {}
    }

    /// The rows on the screen and a screenful around them, a line of text
    /// each. Made only when something asks.
    override var accessibilityElements: [Any]? {
        get {
            guard let face = ink?.face else { return nil }
            let seen = scroll.map { $0.convert($0.bounds, to: self) } ?? bounds
            let near = Self.near(seen.insetBy(dx: 0, dy: -seen.height), first: page.first, height: face.height).clamped(to: page.first..<page.end)
            spoken = spoken.filter { near.contains($0.key) }
            return near.compactMap { n in
                let row = page.rows[n - page.first]
                let one = spoken[n] ?? Spoken(accessibilityContainer: self)
                if one.row != row {
                    one.row = row
                    one.accessibilityLabel = row.plain
                    one.accessibilityTraits = .staticText
                }
                spoken[n] = one
                guard one.accessibilityLabel?.isEmpty == false else { return nil }
                one.accessibilityFrameInContainerSpace = CGRect(x: 0, y: CGFloat(n - page.first) * face.height, width: bounds.width, height: face.height)
                return one
            }
        }
        set {}
    }
}

extension TerminalPage.Row {
    /// Its characters, without the blanks at the end.
    var plain: String {
        let text = ANSIText.scan(text).text
        guard let last = text.lastIndex(where: { !$0.isWhitespace }) else { return "" }
        return String(text[...last])
    }
}

/// One row as it is drawn.
struct TerminalRowDrawing {
    struct Span: Equatable {
        var x: CGFloat
        var width: CGFloat
        var color: CGColor
    }

    /// nil when the row has nothing but blanks.
    var line: CTLine?
    /// The cells painted behind it.
    var spans: [Span] = []
    /// How many cells have something to see.
    var cells = 0
    /// Characters that may reach over their row: Chinese, emoji, accents.
    var tall = false
}

/// Draws rows in one face: its fonts and colours, looked up once.
@MainActor final class TerminalInk {
    let face: TerminalRowFace
    private let traits: UITraitCollection
    private var looks: [ANSIText.Style: Look] = [:]
    private var fits: [Character: TerminalCells.Fit] = [:]

    private struct Look {
        var letters: [NSAttributedString.Key: Any]
        var back: CGColor?
        /// Something shows even where there is only a space.
        var fills: Bool
    }

    init(face: TerminalRowFace, traits: UITraitCollection) {
        self.face = face
        self.traits = traits
    }

    private func look(_ style: ANSIText.Style) -> Look {
        if let look = looks[style] { return look }
        func cg(_ color: Color) -> CGColor { UIColor(color).resolvedColor(with: traits).cgColor }
        let (fg, bg) = ANSIText.colors(style, face.scheme)
        let plain = face.scheme.map { Color(uiColor: $0.foregroundColor) } ?? Theme.Text.primary
        var letters: [NSAttributedString.Key: Any] = [
            .font: font(bold: style.bold, italic: style.italic),
            NSAttributedString.Key(kCTForegroundColorAttributeName as String): cg(fg ?? plain),
        ]
        if style.underline { letters[.underlineStyle] = NSUnderlineStyle.single.rawValue }
        let look = Look(letters: letters, back: bg.map(cg), fills: bg != nil || style.underline)
        looks[style] = look
        return look
    }

    private func fit(_ ch: Character) -> TerminalCells.Fit {
        if let fit = fits[ch] { return fit }
        let fit = TerminalCells.fit(ch, in: face.font)
        fits[ch] = fit
        return fit
    }

    private func font(bold: Bool, italic: Bool) -> UIFont {
        var traits: UIFontDescriptor.SymbolicTraits = []
        if bold { traits.insert(.traitBold) }
        if italic { traits.insert(.traitItalic) }
        guard !traits.isEmpty else { return face.font }
        let base = face.font.fontDescriptor
        // A face without italics keeps its weight.
        guard let descriptor = base.withSymbolicTraits(traits) ?? (bold ? base.withSymbolicTraits(.traitBold) : nil) else { return face.font }
        return UIFont(descriptor: descriptor, size: face.font.pointSize)
    }

    /// The row's text, each character on its cells, and the cells painted
    /// behind it.
    func drawing(_ row: TerminalPage.Row) -> TerminalRowDrawing {
        let scan = ANSIText.scan(row.text, from: row.style)
        var out = TerminalRowDrawing()
        guard !scan.text.isEmpty else { return out }
        let text = NSMutableAttributedString(string: scan.text)
        let looks = scan.styles.map(look)
        /// The stretch being read: its style, and where it began.
        var style = -1, from = (unit: 0, cell: 0)
        var unit = 0, scalar = 0, cell = 0, run = 0
        var letters = false
        /// Characters drawn in another font than their style's.
        var others: [(UIFont, NSRange)] = []

        func close() {
            guard unit > from.unit else { return }
            text.addAttributes(looks[style].letters, range: NSRange(location: from.unit, length: unit - from.unit))
            guard let back = looks[style].back else { return }
            let x = CGFloat(from.cell) * face.cell, width = CGFloat(cell - from.cell) * face.cell
            if let last = out.spans.last, last.color == back, abs(last.x + last.width - x) < 0.01 {
                out.spans[out.spans.count - 1].width += width
            } else {
                out.spans.append(.init(x: x, width: width, color: back))
            }
        }

        text.beginEditing()
        for ch in scan.text {
            while run < scan.runs.count, scan.runs[run].hi <= scalar { run += 1 }
            let now = run < scan.runs.count && scan.runs[run].lo <= scalar ? scan.runs[run].style : 0
            if now != style {
                close()
                style = now
                from = (unit, cell)
            }
            let start = unit
            if ch.isASCII {
                unit += ch.utf16.count
                scalar += ch.unicodeScalars.count
                cell += 1
            } else {
                for s in ch.unicodeScalars {
                    unit += UTF16.width(s)
                    scalar += 1
                    if s.value >= 0x250, !(0x2500...0x259F).contains(s.value) { out.tall = true }
                }
                cell += TerminalCells.width(of: ch)
                let fit = fit(ch), range = NSRange(location: start, length: unit - start)
                if abs(fit.kern) >= 0.01 { text.addAttribute(.kern, value: fit.kern, range: range) }
                if let font = fit.font { others.append((font, range)) }
            }
            if ch != " " {
                letters = true
                out.cells = cell
            } else if looks[style].fills {
                out.cells = cell
                if looks[style].back == nil { letters = true }
            }
        }
        close()
        for (font, range) in others { text.addAttribute(.font, value: font, range: range) }
        text.endEditing()
        if letters { out.line = CTLineCreateWithAttributedString(text) }
        return out
    }
}

/// One row, drawn again only when it or what it is drawn with changes: a
/// frame usually changes a line or two, and a scroll none.
final class TerminalRowLayer: StillLayer {
    private var row: TerminalPage.Row?
    private var drawing = TerminalRowDrawing()
    private var height: CGFloat = 0
    private var baseline: CGFloat = 0
    /// Room above and below for letters that reach over the row.
    private var margin: CGFloat = 0
    private var cell: CGFloat = 0

    override init() {
        super.init()
        anchorPoint = .zero
        contentsFormat = .RGBA8Uint
    }
    override init(layer: Any) { super.init(layer: layer) }
    required init?(coder: NSCoder) { fatalError() }

    /// The part of the page its cells take.
    var cells: CGRect {
        CGRect(x: position.x, y: position.y + margin, width: CGFloat(drawing.cells) * cell, height: height)
    }

    @MainActor func take(_ row: TerminalPage.Row, ink: TerminalInk) {
        guard row != self.row else { return }
        self.row = row
        let face = ink.face
        let top = position.y + margin
        drawing = ink.drawing(row)
        height = face.height
        baseline = face.baseline
        cell = face.cell
        margin = drawing.tall ? (height / 3 * face.scale).rounded(.up) / face.scale : 0
        zPosition = drawing.tall ? 1 : 0
        contentsScale = face.scale
        stand(at: top)
        isHidden = drawing.cells == 0
        guard !isHidden else { return contents = nil }
        // A cell to spare, for a letter wider than its own; in steps, so that
        // a line that grows keeps its picture's size.
        let columns = CGFloat((drawing.cells + 8) / 8 * 8)
        let size = CGSize(width: (columns * cell * face.scale).rounded(.up) / face.scale, height: height + margin * 2)
        if bounds.size != size { bounds.size = size }
        setNeedsDisplay()
    }

    func stand(at top: CGFloat) {
        let at = CGPoint(x: 0, y: top - margin)
        if position != at { position = at }
    }

    func clear() {
        row = nil
        drawing = TerminalRowDrawing()
        contents = nil
        isHidden = true
    }

    override func draw(in context: CGContext) {
        for span in drawing.spans {
            context.setFillColor(span.color)
            context.fill(CGRect(x: span.x, y: margin, width: span.width, height: height))
        }
        guard let line = drawing.line else { return }
        context.textMatrix = CGAffineTransform(scaleX: 1, y: -1)
        context.textPosition = CGPoint(x: 0, y: margin + baseline)
        CTLineDraw(line, context)
    }
}

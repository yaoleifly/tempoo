import CoreText
import SwiftUI
import UIKit

/// The text of a long block of code, of which only the lines near the screen
/// are drawn.
///
/// As Texts it was made whole: a file of 300 lines an agent wrote held the
/// chat up for a tenth of a second when its card was opened and kept 140 MB
/// of pictures, one of 2,000 lines 250 MB (postmortem/567). A row of a chat
/// is its full height, so the block is too; how high every line is is known
/// beforehand, and the lists above say what can be seen (`CodeSheet`).
///
/// The lines stand where Text puts them, to the pixel: a reply that streams
/// goes from one to the other at its 41st line.
struct LongCode: View {
    let code: String
    let language: String
    let wraps: Bool
    let streaming: Bool
    /// When Copy was last pressed.
    var copiedAt: Date?

    @PlainEffects private var plain
    @Environment(\.colorScheme) private var scheme
    @Environment(\.dynamicTypeSize) private var type
    @Environment(\.legibilityWeight) private var weight
    @Environment(\.displayScale) private var scale
    @State private var kept = Kept()
    /// Counts the colours that have come.
    @State private var painted = 0

    /// Short ones stay Texts.
    nonisolated static let lines = 40
    /// So do wrapped ones up to here; a paragraph is one line.
    nonisolated static let characters = 3000

    nonisolated static func takes(_ code: String) -> Bool {
        if code.utf8.count > characters { return true }
        var ends = 0
        for unit in code.utf8 where unit == 0x0A {
            ends += 1
            if ends >= lines { return true }
        }
        return false
    }

    var body: some View {
        let dark = scheme == .dark
        let page = kept.page(code, face: .of(type, bold: weight == .bold, scale: scale), wraps: wraps)
        let key = streaming ? 0 : Highlighter.key(code, language: language, dark: dark)
        let _ = painted
        let paint = streaming ? nil : kept.paint(key)
        Sheet(page: page, paint: paint, copiedAt: copiedAt, plain: plain)
            .task(id: streaming || paint != nil ? 0 : key) {
                guard !streaming, paint == nil else { return }
                guard let made = await CodePaint.make(code, language: language, dark: dark), !Task.isCancelled else { return }
                CodePaint.known.setObject(made, forKey: key as NSNumber, cost: made.length)
                kept.take(made, for: key)
                painted += 1
            }
    }

    /// What was worked out for the block, for the next time it is asked.
    @MainActor private final class Kept {
        private var page: CodePage?
        private var paint: (key: Int, text: NSAttributedString)?

        nonisolated init() {}

        func page(_ code: String, face: CodeFace, wraps: Bool) -> CodePage {
            if let page, page.face == face, page.wraps == wraps, page.code == code { return page }
            let next = CodePage(code, face: face, wraps: wraps, after: page)
            page = next
            return next
        }

        func paint(_ key: Int) -> NSAttributedString? {
            if let paint, paint.key == key { return paint.text }
            guard let known = CodePaint.known.object(forKey: key as NSNumber) else { return nil }
            paint = (key, known)
            return known
        }

        func take(_ text: NSAttributedString, for key: Int) { paint = (key, text) }
    }

    private struct Sheet: UIViewRepresentable {
        let page: CodePage
        let paint: NSAttributedString?
        let copiedAt: Date?
        let plain: Bool

        func makeUIView(context: Context) -> CodeSheet { CodeSheet() }
        func updateUIView(_ sheet: CodeSheet, context: Context) {
            sheet.show(page, paint: paint)
            sheet.sweep(copiedAt, plain: plain, dark: context.environment.colorScheme == .dark)
        }
        func sizeThatFits(_ proposal: ProposedViewSize, uiView: CodeSheet, context: Context) -> CGSize? {
            let width = proposal.width.flatMap { $0.isFinite ? $0 : nil } ?? page.natural
            return CGSize(width: width, height: page.height(for: width))
        }
    }
}

/// The colours of code, worked out on a background thread.
enum CodePaint {
    /// The last ones, by `Highlighter.key`, for a block that scrolls back in.
    nonisolated(unsafe) static let known: NSCache<NSNumber, NSAttributedString> = {
        let cache = NSCache<NSNumber, NSAttributedString>()
        cache.countLimit = 24
        cache.totalCostLimit = 1_000_000
        return cache
    }()

    /// None for a text without a language, one that is very long, or one
    /// the highlighter gave back changed.
    static func make(_ code: String, language: String, dark: Bool) async -> NSAttributedString? {
        let language = language.trimmingCharacters(in: .whitespaces)
        guard !language.isEmpty, code.utf8.count <= 400_000 else { return nil }
        let ours = Task.detached(priority: .userInitiated) { () -> Colours? in
            NativeHighlighter.painted(code, language: language, dark: dark).map(Colours.init)
        }
        if let made = await ours.value { return made.text }
        // The other highlighter runs a JavaScript engine: short texts only.
        guard code.utf8.count <= 20_000 else { return nil }
        let theirs = await Highlighter.shared.highlight(code, language: language, dark: dark)
        let made = await Task.detached(priority: .userInitiated) { Colours(NSAttributedString(theirs)) }.value.text
        return made.length == code.utf16.count ? made : nil
    }

    /// Nobody writes to it once it is made.
    private struct Colours: @unchecked Sendable {
        let text: NSAttributedString
        init(_ text: NSAttributedString) { self.text = text }
    }
}

/// The code font at one text size, and how Text stands its lines.
struct CodeFace: Equatable {
    let font: UIFont
    let scale: CGFloat
    /// One column.
    let column: CGFloat
    /// From one line to the next, and what a line takes by itself: there is
    /// no gap under the last.
    let pitch: CGFloat
    let line: CGFloat
    let baseline: CGFloat

    /// Text puts its tabs here whatever the font.
    static let tab: CGFloat = 28

    func height(_ rows: Int) -> CGFloat { rows > 0 ? CGFloat(rows - 1) * pitch + line : 0 }

    private struct Key: Hashable {
        let type: DynamicTypeSize
        let bold: Bool
        let scale: CGFloat
    }
    @MainActor private static var known: [Key: CodeFace] = [:]

    @MainActor static func of(_ type: DynamicTypeSize, bold: Bool = false, scale: CGFloat) -> CodeFace {
        let key = Key(type: type, bold: bold, scale: scale)
        if let hit = known[key] { return hit }
        let traits = UITraitCollection(preferredContentSizeCategory: UIContentSizeCategory(type))
        let size = UIFont.preferredFont(forTextStyle: .callout, compatibleWith: traits).pointSize
        let font = UIFont.monospacedSystemFont(ofSize: size, weight: bold ? .semibold : .regular)
        func up(_ v: CGFloat) -> CGFloat { (v * scale).rounded(.up) / scale }
        // The gap is the text style's, which only SwiftUI knows: asked once.
        func height(_ lines: Int) -> CGFloat {
            let text = Text(verbatim: Array(repeating: "0", count: lines).joined(separator: "\n")).font(.code).fixedSize()
                .dynamicTypeSize(type).environment(\.displayScale, scale)
            return UIHostingController(rootView: text).sizeThatFits(in: CGSize(width: 1000, height: 10_000)).height
        }
        let line = up(font.ascender - font.descender)
        let pitch = (height(9) - height(1)) / 8
        let made = CodeFace(font: font, scale: scale, column: ("0" as NSString).size(withAttributes: [.font: font]).width,
                            pitch: pitch, line: line,
                            baseline: (font.ascender * scale).rounded() / scale)
        known[key] = made
        return made
    }
}

/// A text cut into the rows it is drawn in.
@MainActor final class CodePage {
    let code: String
    let face: CodeFace
    let wraps: Bool
    let text: NSString
    let lines: [Line]

    struct Line: Equatable {
        /// In UTF-16 units, without its end.
        let start: Int32
        let length: Int32
        /// Every unit is one column wide.
        let plain: Bool
    }

    struct Row: Equatable {
        let start: Int32
        let length: Int32
        var range: NSRange { NSRange(location: Int(start), length: Int(length)) }
    }

    nonisolated static let inset: CGFloat = 12

    private struct Cut {
        let width: CGFloat
        let rows: [Row]
        /// The first row of each line.
        let firsts: [Int32]
    }
    private var cut: Cut?

    init(_ code: String, face: CodeFace, wraps: Bool, after last: CodePage? = nil) {
        self.code = code
        self.face = face
        self.wraps = wraps
        text = NSString(string: code)
        let units = Array(code.utf16)
        lines = Self.lines(units)
        // A reply that grows: the lines before its last are cut already.
        if wraps, let last, last.wraps, last.face == face, let done = last.cut, last.lines.count > 1,
           lines.count >= last.lines.count, code.utf8.starts(with: last.code.utf8) {
            let same = last.lines.count - 1
            cut = make(done.width, from: Cut(width: done.width, rows: Array(done.rows[..<Int(done.firsts[same])]), firsts: Array(done.firsts[..<same])))
        }
    }

    /// The lines as Text breaks them: an end at the very end begins one more.
    nonisolated static func lines(_ units: [UInt16]) -> [Line] {
        units.withUnsafeBufferPointer { u in
            var out: [Line] = []
            out.reserveCapacity(u.count / 32 + 1)
            var start = 0, i = 0, plain = true
            while i < u.count {
                let c = u[i]
                if c < 0x20 {
                    if c == 0x0A || c == 0x0D || c == 0x0C {
                        out.append(Line(start: Int32(start), length: Int32(i - start), plain: plain))
                        if c == 0x0D, i + 1 < u.count, u[i + 1] == 0x0A { i += 1 }
                        start = i + 1
                        plain = true
                    } else {
                        plain = false
                    }
                } else if c >= 0x7F {
                    if c == 0x85 || c == 0x2028 || c == 0x2029 {
                        out.append(Line(start: Int32(start), length: Int32(i - start), plain: plain))
                        start = i + 1
                        plain = true
                    } else {
                        plain = false
                    }
                }
                i += 1
            }
            out.append(Line(start: Int32(start), length: Int32(u.count - start), plain: plain))
            return out
        }
    }

    /// The rows for a box this wide.
    func rows(for width: CGFloat) -> [Row] {
        guard wraps else {
            if let cut { return cut.rows }
            let made = Cut(width: 0, rows: lines.map { Row(start: $0.start, length: $0.length) }, firsts: [])
            cut = made
            return made.rows
        }
        if let cut, abs(cut.width - width) < 0.01 { return cut.rows }
        let made = make(width, from: Cut(width: width, rows: [], firsts: []))
        cut = made
        return made.rows
    }

    private func make(_ width: CGFloat, from done: Cut) -> Cut {
        let room = max(face.column * 4, width - Self.inset * 2)
        let columns = Int((room / face.column + 0.001).rounded(.down))
        var rows = done.rows, firsts = done.firsts
        rows.reserveCapacity(rows.count + lines.count)
        firsts.reserveCapacity(lines.count)
        for line in lines[firsts.count...] {
            firsts.append(Int32(rows.count))
            // No character is under a third of a column wide but those that
            // join others.
            if Int(line.length) <= (line.plain ? columns : columns / 3) {
                rows.append(Row(start: line.start, length: line.length))
                continue
            }
            let setter = CTTypesetterCreateWithAttributedString(string(NSRange(location: Int(line.start), length: Int(line.length)), paint: nil))
            var at = 0
            while at < Int(line.length) {
                let count = min(Int(line.length) - at, max(1, CTTypesetterSuggestLineBreak(setter, at, Double(room))))
                rows.append(Row(start: line.start + Int32(at), length: Int32(count)))
                at += count
            }
        }
        return Cut(width: width, rows: rows, firsts: firsts)
    }

    /// The box's height, its inset in it.
    func height(for width: CGFloat) -> CGFloat {
        // Asked how narrow it can be.
        guard !wraps || width > Self.inset * 2 + face.column else { return face.height(lines.count) + Self.inset * 2 }
        return face.height(rows(for: width).count) + Self.inset * 2
    }

    /// What its widest line takes, the inset at both ends in it.
    private(set) lazy var natural: CGFloat = {
        var plain = 0
        var others: [(estimate: CGFloat, line: Line)] = []
        for line in lines {
            if line.plain { plain = max(plain, Int(line.length)) } else { others.append((estimate(line), line)) }
        }
        var most = CGFloat(plain) * face.column
        // An estimate is good to a few per cent; the widest are measured.
        others.sort { $0.estimate > $1.estimate }
        for (estimate, line) in others.prefix(8) where estimate * 1.2 > most {
            let range = NSRange(location: Int(line.start), length: Int(line.length))
            most = max(most, CTLineGetTypographicBounds(CTLineCreateWithAttributedString(string(range, paint: nil)), nil, nil, nil))
        }
        return (most * face.scale).rounded(.up) / face.scale + Self.inset * 2
    }()

    private func estimate(_ line: Line) -> CGFloat {
        var units = [UInt16](repeating: 0, count: Int(line.length))
        text.getCharacters(&units, range: NSRange(location: Int(line.start), length: Int(line.length)))
        var x: CGFloat = 0
        for part in units.split(separator: 0x09, omittingEmptySubsequences: false).enumerated() {
            if part.offset > 0 { x = ((x / CodeFace.tab).rounded(.down) + 1) * CodeFace.tab }
            x += CodeWidth.columns(part.element, wide: face.font.pointSize / face.column) * face.column
        }
        return x
    }

    private nonisolated(unsafe) static let tabs: CTParagraphStyle = {
        var interval = CodeFace.tab
        let none = [CTTextTab]() as CFArray
        return withUnsafePointer(to: none) { stops in
            withUnsafePointer(to: &interval) { interval in
                CTParagraphStyleCreate([
                    CTParagraphStyleSetting(spec: .tabStops, valueSize: MemoryLayout<CFArray>.size, value: stops),
                    CTParagraphStyleSetting(spec: .defaultTabInterval, valueSize: MemoryLayout<CGFloat>.size, value: interval),
                ], 2)
            }
        }
    }()

    /// A piece of the text for CoreText, in its colours or `ink`.
    func string(_ range: NSRange, paint: NSAttributedString?, ink: CGColor? = nil) -> NSAttributedString {
        let out = NSMutableAttributedString(string: text.substring(with: range), attributes: [
            .font: face.font,
            NSAttributedString.Key(kCTParagraphStyleAttributeName as String): Self.tabs,
        ])
        let key = NSAttributedString.Key(kCTForegroundColorAttributeName as String)
        if let ink { out.addAttribute(key, value: ink, range: NSRange(location: 0, length: range.length)) }
        guard let paint, range.location + range.length <= paint.length else { return out }
        paint.enumerateAttribute(.foregroundColor, in: range) { value, part, _ in
            guard let color = value as? UIColor else { return }
            out.addAttribute(key, value: color.cgColor, range: NSRange(location: part.location - range.location, length: part.length))
        }
        return out
    }
}

/// Draws the rows of a `CodePage` that are on the screen or close to it,
/// and scrolls sideways when they are wider than the box.
final class CodeSheet: UIScrollView {
    private(set) var page: CodePage?
    private var paint: NSAttributedString?
    private var rows: [CodePage.Row] = []
    /// The pieces that are made, by number: `size` rows each.
    private(set) var pieces: [Int: CodePiece] = [:]
    /// What was last asked for, so that a scroll within it does nothing.
    private var made: (pieces: Range<Int>, columns: Range<Int>)?

    /// The lists this is in, which say what of it can be seen.
    private var lists: [UIScrollView] = []
    private var watches: [NSKeyValueObservation] = []
    /// In a row that is made ahead of its place (RowsAhead).
    private static let waiting = NSHashTable<CodeSheet>.weakObjects()

    /// Rows in a piece, and how wide a picture of one is at most.
    nonisolated static let size = 4
    nonisolated static let across: CGFloat = 480
    /// Pieces are made this far before they are seen, and let go this far
    /// after: a keyboard that comes up moves the page at once and slides it
    /// afterwards, over rows that must still be there.
    private static let ahead: CGFloat = 120
    private static let behind: CGFloat = 400

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        showsHorizontalScrollIndicator = false
        showsVerticalScrollIndicator = false
        scrollsToTop = false
        contentInsetAdjustmentBehavior = .never
        // The page's own list has the blur under its top; a block near it got a second one.
        if #available(iOS 26.0, *) {
            for edge in [topEdgeEffect, bottomEdgeEffect, leftEdgeEffect, rightEdgeEffect] { edge.isHidden = true }
        }
        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (sheet: CodeSheet, _: UITraitCollection) in
            sheet.drop()
            sheet.setNeedsLayout()
        }
    }

    required init?(coder: NSCoder) { fatalError() }

    func show(_ page: CodePage, paint: NSAttributedString?) {
        guard page !== self.page || paint !== self.paint else { return }
        if page.face != self.page?.face { drop() }
        self.page = page
        self.paint = paint
        spoken = nil
        made = nil
        rows = []
        setNeedsLayout()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        guard let page else { return }
        let next = page.rows(for: bounds.width)
        let size = CGSize(width: page.wraps ? bounds.width : max(bounds.width, page.natural), height: page.face.height(next.count) + CodePage.inset * 2)
        if contentSize != size { contentSize = size }
        let scrolls = size.width > bounds.width + 0.5
        if isScrollEnabled != scrolls { isScrollEnabled = scrolls }
        if !scrolls, contentOffset.x != 0 { contentOffset.x = 0 }
        if made == nil || next.count != rows.count || page.wraps && next != rows {
            rows = next
            made = nil
            freshen()
        }
        settle()
    }

    private func range(_ piece: Int) -> Range<Int> { (piece * Self.size..<(piece + 1) * Self.size).clamped(to: rows.indices) }

    /// The pieces that are made say what the page says now.
    private func freshen() {
        guard let page else { return }
        for (n, piece) in pieces {
            let part = range(n)
            if part.isEmpty { letGo(n) } else { piece.take(rows[part], of: page, paint: paint, ink: ink) }
        }
    }

    private var ink: CGColor { UIColor.label.resolvedColor(with: traitCollection).cgColor }

    private func letGo(_ n: Int) { pieces.removeValue(forKey: n)?.remove() }

    private func drop() {
        for n in Array(pieces.keys) { letGo(n) }
        made = nil
    }

    /// The part of the box, from top to bottom, the lists show.
    private var seen: ClosedRange<CGFloat>? {
        guard window != nil, !(lists.first is RowRoom) else { return nil }
        var low = -CGFloat.infinity, high = CGFloat.infinity
        for list in lists {
            let part = list.convert(list.bounds, to: self)
            low = max(low, part.minY)
            high = min(high, part.maxY)
        }
        if lists.isEmpty { (low, high) = (0, contentSize.height) }
        guard low.isFinite, high.isFinite, low < high else { return nil }
        return low...high
    }

    /// The pieces `part` of the box touches.
    nonisolated static func near(_ part: ClosedRange<CGFloat>, reach: CGFloat, pitch: CGFloat, count: Int) -> Range<Int> {
        let high = pitch * CGFloat(size)
        guard high > 0, count > 0 else { return 0..<0 }
        let last = (count + size - 1) / size
        let first = ((part.lowerBound - reach - CodePage.inset) / high).rounded(.down)
        let end = ((part.upperBound + reach - CodePage.inset) / high).rounded(.up)
        guard end > 0, first < CGFloat(last) else { return 0..<0 }
        return max(0, Int(first))..<min(last, Int(end))
    }

    /// Makes the pieces that have come near and lets go of those far away.
    private func settle() {
        guard let page else { return }
        guard let seen else { return drop() }
        let pitch = page.face.pitch
        let want = Self.near(seen, reach: Self.ahead, pitch: pitch, count: rows.count)
        let left = max(0, bounds.minX - CodePage.inset - 60), right = max(left, bounds.maxX - CodePage.inset + 60)
        let columns = Int(left / Self.across)..<Int((right / Self.across).rounded(.up))
        if let made, made.pieces == want, made.columns == columns { return }
        made = (want, columns)
        let keep = Self.near(seen, reach: Self.behind, pitch: pitch, count: rows.count)
        for n in Array(pieces.keys) where !keep.contains(n) { letGo(n) }
        for n in want {
            let piece = pieces[n] ?? CodePiece(top: CodePage.inset + CGFloat(n * Self.size) * pitch)
            if pieces[n] == nil {
                piece.take(rows[range(n)], of: page, paint: paint, ink: ink)
                pieces[n] = piece
            }
            piece.show(columns, in: layer)
        }
    }

    // MARK: What can be seen

    override func didMoveToWindow() {
        super.didMoveToWindow()
        look()
    }

    private func look() {
        watches = []
        lists = []
        var above = window == nil ? nil : superview
        while let view = above {
            if let list = view as? UIScrollView { lists.append(list) }
            above = view.superview
        }
        if lists.first is RowRoom { Self.waiting.add(self) } else { Self.waiting.remove(self) }
        for list in lists {
            watches.append(list.observe(\.contentOffset) { [weak self] _, _ in MainActor.assumeIsolated { self?.scrolled() } })
            watches.append(list.observe(\.frame) { [weak self] _, _ in MainActor.assumeIsolated { self?.setNeedsLayout() } })
            // A row above that grew: the rows stand elsewhere after the
            // list's next layout, and this one's comes after it.
            watches.append(list.observe(\.contentSize) { [weak self] _, _ in MainActor.assumeIsolated { self?.setNeedsLayout() } })
        }
        // Another page is over this one.
        if window == nil { drop() }
        made = nil
        setNeedsLayout()
    }

    private func scrolled() {
        // A new page is laid out first.
        if made != nil { settle() }
    }

    /// A row made ahead is in its place now: its views moved with it, and
    /// UIKit tells them nothing within one window.
    static func landed() {
        for sheet in waiting.allObjects { sheet.look() }
    }

    // MARK: Copied

    private var swept: Date?
    private var bands: [CALayer] = []

    /// The cascade `copySweep` runs down a short block, over the part of
    /// this one that shows. The render server moves it.
    func sweep(_ at: Date?, plain: Bool, dark: Bool) {
        guard let at, at != swept else { return }
        swept = at
        for band in bands { band.removeFromSuperlayer() }
        bands = []
        let whole = CodePage.inset - 2...max(CodePage.inset, contentSize.height - CodePage.inset + 2)
        guard let seen, seen.lowerBound < whole.upperBound, seen.upperBound > whole.lowerBound else { return }
        let part = seen.clamped(to: whole), tall = part.upperBound - part.lowerBound
        let count = plain ? 1 : min(Motion.sweepMaxBands, max(1, Int((tall / 20).rounded(.up))))
        let high = tall / CGFloat(count), side = plain ? 0 : min(8, bounds.width * 0.04)
        let total = plain ? Motion.sweepReduceTotal : Motion.sweepTotal, steps = Int(total * 60)
        let peak = dark ? 0.125 : 0.105
        for n in 0..<count {
            let band = StillLayer()
            band.frame = CGRect(x: bounds.minX + side, y: part.lowerBound + CGFloat(n) * high,
                                width: bounds.width - side * 2, height: high - (count > 1 && high > 6 ? 1 : 0))
            band.cornerRadius = plain ? 0 : 4
            band.backgroundColor = ink
            band.opacity = 0
            band.zPosition = 1
            let fade = CAKeyframeAnimation(keyPath: "opacity")
            fade.values = (0...steps).map { peak * Motion.copySweepAlpha(elapsed: total * Double($0) / Double(steps), index: n, count: count, reduce: plain) }
            fade.duration = total
            band.add(fade, forKey: "sweep")
            layer.addSublayer(band)
            bands.append(band)
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + total + 0.1) { [weak self] in
            guard let self, swept == at else { return }
            for band in bands { band.removeFromSuperlayer() }
            bands = []
        }
    }

    // MARK: VoiceOver

    private var spoken: [Any]?

    /// Twenty rows at a time, made when something asks.
    override var accessibilityElements: [Any]? {
        get {
            if let spoken { return spoken }
            guard let page else { return nil }
            let rows = page.rows(for: bounds.width)
            let made: [Any] = stride(from: 0, to: rows.count, by: 20).map { from in
                let to = min(from + 20, rows.count)
                let element = UIAccessibilityElement(accessibilityContainer: self)
                let start = Int(rows[from].start)
                element.accessibilityLabel = page.text.substring(with: NSRange(location: start, length: Int(rows[to - 1].start + rows[to - 1].length) - start))
                element.accessibilityTraits = .staticText
                element.accessibilityFrameInContainerSpace = CGRect(x: CodePage.inset, y: CodePage.inset + CGFloat(from) * page.face.pitch,
                                                                    width: max(1, contentSize.width - CodePage.inset * 2), height: page.face.height(to - from))
                return element
            }
            spoken = made
            return made
        }
        set { spoken = newValue }
    }
}

/// A few rows of code, drawn in one picture, or more side by side where the
/// lines are long.
@MainActor final class CodePiece {
    private let top: CGFloat
    private var texts: [NSAttributedString] = []
    private var lines: [CTLine?] = []
    private var width: CGFloat = 0
    private var face: CodeFace?
    /// Room above and below for letters that reach over their row.
    private var margin: CGFloat = 0
    private(set) var tiles: [Int: CodeTile] = [:]

    init(top: CGFloat) { self.top = top }

    func take(_ rows: ArraySlice<CodePage.Row>, of page: CodePage, paint: NSAttributedString?, ink: CGColor) {
        let next = rows.map { page.string($0.range, paint: paint, ink: ink) }
        guard next != texts || page.face != face else { return }
        texts = next
        face = page.face
        lines = next.map { $0.length > 0 ? CTLineCreateWithAttributedString($0) : nil }
        width = 0
        for line in lines { if let line { width = max(width, CTLineGetTypographicBounds(line, nil, nil, nil) - CTLineGetTrailingWhitespaceWidth(line)) } }
        let plain = next.allSatisfy { $0.string.utf8.allSatisfy { $0 < 0x80 } }
        margin = plain ? 0 : (page.face.pitch / 3).rounded(.up)
        for tile in tiles.values { place(tile) }
    }

    func show(_ columns: Range<Int>, in layer: CALayer) {
        for (n, tile) in tiles where !columns.contains(n) {
            tile.removeFromSuperlayer()
            tiles[n] = nil
        }
        for n in columns where tiles[n] == nil && CGFloat(n) * CodeSheet.across < width {
            let tile = CodeTile()
            tile.number = n
            place(tile)
            layer.addSublayer(tile)
            tiles[n] = tile
        }
    }

    func remove() {
        for tile in tiles.values { tile.removeFromSuperlayer() }
        tiles = [:]
    }

    private func place(_ tile: CodeTile) {
        guard let face else { return }
        let start = CGFloat(tile.number) * CodeSheet.across
        // A little over the ends of the line, for a letter that leans out.
        let from = tile.number == 0 ? -4 : start
        let to = min(start + CodeSheet.across, width + 4)
        guard to > from else {
            tile.contents = nil
            tile.isHidden = true
            return
        }
        tile.isHidden = false
        tile.contentsScale = face.scale
        tile.lines = lines
        tile.face = face
        tile.from = from
        tile.margin = margin
        let size = CGSize(width: ((to - from) * face.scale).rounded(.up) / face.scale, height: CGFloat(CodeSheet.size) * face.pitch + margin * 2)
        if tile.bounds.size != size { tile.bounds.size = size }
        tile.position = CGPoint(x: CodePage.inset + from, y: top - margin)
        tile.setNeedsDisplay()
    }
}

final class CodeTile: StillLayer {
    var number = 0
    fileprivate var lines: [CTLine?] = []
    fileprivate var face: CodeFace?
    fileprivate var from: CGFloat = 0
    fileprivate var margin: CGFloat = 0

    override init() {
        super.init()
        anchorPoint = .zero
        contentsFormat = .RGBA8Uint
    }
    override init(layer: Any) { super.init(layer: layer) }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(in context: CGContext) {
        guard let face else { return }
        context.textMatrix = CGAffineTransform(scaleX: 1, y: -1)
        for (n, line) in lines.enumerated() {
            guard let line else { continue }
            context.textPosition = CGPoint(x: -from, y: margin + CGFloat(n) * face.pitch + face.baseline)
            CTLineDraw(line, context)
        }
    }
}

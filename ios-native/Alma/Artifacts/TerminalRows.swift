import SwiftTerm
import UIKit

/// The terminal's text, one layer for each row on screen.
///
/// SwiftTerm draws every row again for every step of a scroll and for every
/// chunk of output: at 120 frames a second that is half of each frame. The
/// text of a row doesn't change because it moved, so each row keeps its
/// picture: a scroll moves the pictures and draws the row or two that came
/// into view, output draws the rows it wrote to.
///
/// The drawing itself stays SwiftTerm's (`MirrorTerminalView.drawRow`), so a
/// row looks as it always did.
@MainActor final class TerminalRows {
    /// Holds the rows, in the coordinates of the scrolled content, under the
    /// caret and the selection's handles.
    private let page = StillLayer()
    /// By the line shown, not by its number: once the scrollback is full,
    /// every new line moves all the others up one.
    private var live: [ObjectIdentifier: RowLayer] = [:]
    private var spare: [RowLayer] = []
    /// The whole screen as one picture, for what doesn't keep to its row
    /// (Sixel, iTerm and Kitty images hang over the rows below).
    private var screen: ScreenLayer?
    /// Goes up when every row has to be drawn again: colours, font,
    /// selection.
    private var look: UInt64 = 1
    private var shownLook: UInt64 = 0
    private var colours: Colours?

    struct Colours: Equatable {
        var background: CGColor
        var text: UIColor
    }

    /// Rows drawn since the start, for the tests.
    private(set) var drawn = 0
    var rowsShown: Int { live.count }

    init(under view: UIView) {
        view.layer.insertSublayer(page, at: 0)
    }

    func lookChanged() { look &+= 1 }

    /// Puts the rows where the view is scrolled to, and draws the ones whose
    /// text isn't what their picture shows. `wrote`: output came in since the
    /// last time.
    func place(in view: MirrorTerminalView, wrote: Bool) {
        let t = view.getTerminal()
        let cell = view.cellSize
        let seen = view.bounds
        guard cell.height > 0, cell.width > 0, seen.height > 0 else { return }
        // Output can turn the colours over too (OSC 10 and 11, reverse video).
        if shownLook != look || wrote {
            let colours = view.drawnColours()
            if colours != self.colours {
                self.colours = colours
                view.layer.backgroundColor = colours.background
                lookChanged()
            }
        }
        guard !view.drawsWhole else {
            dropRows()
            place(screenIn: view, seen: seen, redraw: wrote || shownLook != look)
            shownLook = look
            return
        }
        if let screen {
            screen.removeFromSuperlayer()
            self.screen = nil
        }
        shownLook = look

        let trimmed = t.buffer.totalLinesTrimmed
        let first = max(0, Int((seen.minY / cell.height).rounded(.down)))
        let last = Int((seen.maxY / cell.height).rounded(.up)) - 1
        var lines: [(row: Int, line: BufferLine)] = []
        if first <= last {
            lines.reserveCapacity(last - first + 1)
            for row in first...last {
                guard let line = t.getScrollInvariantLine(row: row + trimmed) else { break }
                lines.append((row, line))
            }
        }

        // The rows that left go first: the ones coming in take their place.
        var next: [ObjectIdentifier: RowLayer] = [:]
        next.reserveCapacity(lines.count)
        for (_, line) in lines {
            let id = ObjectIdentifier(line)
            if let row = live.removeValue(forKey: id) { next[id] = row }
        }
        for row in live.values { retire(row) }

        let scale = view.layer.contentsScale
        let full = view.selectionActive || view.hasDoubledRows
        let after = view.holdsRightToLeft && last >= 0 ? t.getScrollInvariantLine(row: last + 1 + trimmed) : nil
        for (i, (number, line)) in lines.enumerated() {
            let id = ObjectIdentifier(line)
            // Right-to-left text turns the whole paragraph around, the rows
            // of it that hold none too.
            let below = i + 1 < lines.count ? lines[i + 1].line : after
            let turned = line.bidiState.fallbackDirection == .rightToLeft
                || (view.holdsRightToLeft && (line.isWrapped || below?.isWrapped == true))
            let row: RowLayer
            if let known = next[id] {
                row = known
            } else {
                row = spare.popLast() ?? RowLayer()
                row.shows = 0
                row.cells = []
                next[id] = row
                if row.superlayer == nil { page.addSublayer(row) }
            }
            row.view = view
            row.line = line
            row.number = number
            if row.contentsScale != scale {
                row.contentsScale = scale
                row.shows = 0
            }
            let stale = row.shows != look || row.generation != line.generation || row.turned != turned
                || (wrote && (row.leansOnOthers || turned))
            if stale {
                let cells = line.getData()
                // A program that repaints its screen writes most rows as they
                // were: nothing to draw then.
                let same = row.shows == look && !row.leansOnOthers && !turned && !row.turned && row.keepsText && !view.hasDoubledRows && Self.same(cells, row.cells)
                row.generation = line.generation
                row.shows = look
                row.turned = turned
                if !same {
                    row.take(cells, TerminalRowShape(cells, in: t), cell: cell, columns: t.cols, full: full || turned)
                    if !row.isHidden {
                        row.setNeedsDisplay()
                        drawn += 1
                    }
                }
            }
            row.settle(cell: cell)
        }
        live = next
        // One or two in hand are enough for the next step of a scroll.
        while spare.count > 2 { spare.removeLast().removeFromSuperlayer() }
    }

    private func place(screenIn view: MirrorTerminalView, seen: CGRect, redraw: Bool) {
        let screen = self.screen ?? ScreenLayer()
        if self.screen == nil {
            self.screen = screen
            page.addSublayer(screen)
        }
        screen.view = view
        let scale = view.layer.contentsScale
        // Whole pixels: a picture that ends halfway through one is stretched
        // to fit, and all of it comes out soft.
        let frame = CGRect(origin: seen.origin, size: CGSize(width: (seen.width * scale).rounded(.up) / scale,
                                                             height: (seen.height * scale).rounded(.up) / scale))
        let moved = screen.frame != frame
        if screen.contentsScale != scale { screen.contentsScale = scale }
        if moved { screen.frame = frame }
        if moved || redraw || screen.contents == nil { screen.setNeedsDisplay() }
    }

    private func dropRows() {
        for row in live.values { row.removeFromSuperlayer() }
        for row in spare { row.removeFromSuperlayer() }
        live = [:]
        spare = []
    }

    private func retire(_ row: RowLayer) {
        row.line = nil
        row.isHidden = true
        spare.append(row)
    }

    /// The same cells, bit for bit.
    private static func same(_ a: [CharData], _ b: [CharData]) -> Bool {
        guard a.count == b.count, !a.isEmpty else { return false }
        return a.withUnsafeBytes { x in
            b.withUnsafeBytes { y in memcmp(x.baseAddress!, y.baseAddress!, x.count) == 0 }
        }
    }
}

/// What a row's text asks of its picture.
struct TerminalRowShape: Equatable {
    /// Cells up to the last one with anything in it.
    var used = 0
    /// Holds characters that may reach over the cell's edge (emoji, CJK, marks
    /// from a fallback font): the picture gets a margin.
    var tall = false
    /// Looks different when another row changes (right-to-left text is laid
    /// out by the paragraph), or shows a part of a picture.
    var leansOnOthers = false
    /// Every cell says itself what it shows; a cluster's cell only names an
    /// entry of the emulator's table.
    var plain = true

    init(_ cells: [CharData], in terminal: Terminal) {
        for (i, cell) in cells.enumerated() {
            if cell.isSimpleRune {
                let c = cell.getCharacter().unicodeScalars.first?.value ?? 0
                let style = cell.attribute.style
                if c <= 0x20, cell.attribute.bg == .defaultColor, style.isEmpty,
                   cell.attribute.underlineStyle == .none, !cell.hasPayload { continue }
                see(c)
                // The library turns it on and off on a clock of its own.
                if style.contains(.blink) { leansOnOthers = true }
            } else {
                plain = false
                tall = true
                for scalar in terminal.getCharacter(for: cell).unicodeScalars { see(scalar.value) }
            }
            used = i + max(1, Int(cell.width))
        }
    }

    private mutating func see(_ c: UInt32) {
        guard c >= 0x250 else { return }
        // Box drawing and blocks fill their cell and no more.
        if !(0x2500...0x259f).contains(c) { tall = true }
        if Self.leans(c) { leansOnOthers = true }
    }

    private static func leans(_ c: UInt32) -> Bool {
        switch c {
        case 0x590...0x8ff, 0xfb1d...0xfdff, 0xfe70...0xfeff, 0x10800...0x10fff, 0x1e800...0x1efff: true
        case 0x200f, 0x202b, 0x202e, 0x2067: true
        case 0x10eeee: true
        default: false
        }
    }
}

/// Moves and changes at once: a layer of its own fades and slides.
class StillLayer: CALayer {
    override func action(forKey event: String) -> (any CAAction)? { NSNull() }
}

private final class RowLayer: StillLayer {
    weak var view: MirrorTerminalView?
    /// Held, so that its identity can't come back as another line's.
    var line: BufferLine?
    var number = 0
    /// What the picture shows: the line's own count of its changes, and the
    /// look it was drawn in (0: nothing yet).
    var generation: UInt64 = 0
    var shows: UInt64 = 0
    var cells: [CharData] = []
    var leansOnOthers = false
    /// Part of a paragraph that runs from right to left.
    var turned = false
    var keepsText = false
    var margin: CGFloat = 0

    override init() {
        super.init()
        anchorPoint = .zero
    }
    override init(layer: Any) { super.init(layer: layer) }
    required init?(coder: NSCoder) { fatalError() }

    /// Sizes the picture to the text: most rows are half empty.
    @MainActor func take(_ cells: [CharData], _ shape: TerminalRowShape, cell: CGSize, columns: Int, full: Bool) {
        self.cells = shape.plain ? cells : []
        keepsText = shape.plain
        leansOnOthers = shape.leansOnOthers
        // Right-to-left text is set against the far edge, not after its cells.
        let used = full || shape.leansOnOthers ? columns : shape.used
        guard shape.used > 0 || full else {
            isHidden = true
            contents = nil
            return
        }
        isHidden = false
        // In steps, so that a row passed on to another line mostly keeps its
        // size, and with room for a slanted last letter.
        let step = 8
        let wide = min(columns, (used / step + 1) * step)
        margin = shape.tall ? (cell.height / 3).rounded(.up) : 0
        let size = CGSize(width: cell.width * CGFloat(wide), height: cell.height + margin * 2)
        if bounds.size != size { bounds.size = size }
        isOpaque = !shape.tall
        zPosition = shape.tall ? 1 : 0
    }

    @MainActor func settle(cell: CGSize) {
        let at = CGPoint(x: 0, y: CGFloat(number) * cell.height - margin)
        if position != at { position = at }
    }

    override func draw(in context: CGContext) {
        // Our layers are drawn on the main thread, as any view's.
        nonisolated(unsafe) let ctx = context, me = self
        MainActor.assumeIsolated {
            guard let view = me.view else { return }
            view.drawRow(me.number, in: ctx, at: me.margin, filled: me.margin == 0)
            // Lines moved on between the layout and now: take them up again.
            let t = view.getTerminal()
            let now = t.getScrollInvariantLine(row: me.number + t.buffer.totalLinesTrimmed)
            if now !== me.line || now?.generation != me.generation {
                me.shows = 0
                view.setNeedsLayout()
            }
        }
    }
}

private final class ScreenLayer: StillLayer {
    weak var view: MirrorTerminalView?

    override init() {
        super.init()
        isOpaque = true
    }
    override init(layer: Any) { super.init(layer: layer) }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(in context: CGContext) {
        nonisolated(unsafe) let ctx = context, me = self
        MainActor.assumeIsolated { me.view?.drawScreen(in: ctx) }
    }
}

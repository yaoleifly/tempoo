import SwiftUI
import UIKit

/// What a tool printed, in a box that grows to 260 points and scrolls from
/// there on.
///
/// As a Text it was laid out whole, and more than once: to see whether it
/// fits, again for the ScrollView around it and again to be drawn, so that a
/// card with a hundred lines stopped the chat for four frames each time it
/// was opened (postmortem/574). A text view lays out the lines that show.
struct ToolOutput: View {
    let text: String
    let color: Color

    /// The box's height at most.
    nonisolated static let most: CGFloat = 260

    var body: some View {
        if Self.short(text) {
            Text(CodeURL.linked(text, color: color))
                .font(.terminalFace(size: Self.size))
                .foregroundStyle(color)
                .modifier(SelectableUnlessLinked(linked: CodeURL.mayHold(text) && !CodeURL.words(in: text).isEmpty))
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
        } else {
            Box(text: text, color: color, font: TerminalFont.current.uiFont(size: Self.size))
                .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private static let size: CGFloat = 12

    /// So few rows that a Text of them costs less than a text view, and far
    /// from the box's height on the narrowest phone: a row holds 34 letters
    /// there, or 20 of the wide ones, which are 3 bytes each.
    nonisolated static func short(_ text: String) -> Bool {
        guard text.utf8.count <= 400 else { return false }
        var rows = 1, line = 0
        for byte in text.utf8 {
            if byte == 0x0A { rows += 1; line = 0 } else { line += 1; if line > 34 { rows += 1; line = 1 } }
        }
        return rows <= 9
    }

    private struct Box: UIViewRepresentable {
        let text: String
        let color: Color
        let font: UIFont

        func makeUIView(context: Context) -> OutputView { OutputView() }
        func updateUIView(_ view: OutputView, context: Context) {
            view.open = context.environment.openURL
            view.show(text, color: color, font: font)
        }
        func sizeThatFits(_ proposal: ProposedViewSize, uiView: OutputView, context: Context) -> CGSize? {
            let width = proposal.width.flatMap { $0.isFinite ? $0 : nil } ?? 320
            return CGSize(width: width, height: uiView.height(for: width))
        }
    }
}

/// Text to read, select and scroll, of which only the lines that show are
/// laid out.
final class OutputView: UITextView, UITextViewDelegate {
    /// How the page opens a link.
    var open: OpenURLAction?

    private var shown = ""
    private var color: Color?
    private var face: UIFont?
    private var measured: (width: CGFloat, height: CGFloat)?

    init() {
        super.init(frame: .zero, textContainer: nil)
        backgroundColor = .clear
        isEditable = false
        textContainerInset = .zero
        textContainer.lineFragmentPadding = 0
        scrollsToTop = false
        contentInsetAdjustmentBehavior = .never
        delegate = self
        // The page's own list has the blur under its top.
        if #available(iOS 26.0, *) {
            for edge in [topEdgeEffect, bottomEdgeEffect, leftEdgeEffect, rightEdgeEffect] { edge.isHidden = true }
        }
    }

    required init?(coder: NSCoder) { fatalError() }

    func show(_ text: String, color: Color, font face: UIFont) {
        let looks = color != self.color || face != self.face
        guard looks || text != shown else { return }
        measured = nil
        let ink = UIColor(color)
        if looks {
            linkTextAttributes = [
                .foregroundColor: ink,
                .underlineStyle: NSUnderlineStyle.single.rawValue,
                .underlineColor: UIColor(color.opacity(0.45)),
            ]
        }
        let next = NSMutableAttributedString(attributedString: CodeURL.linked(text))
        next.addAttributes([.font: face, .foregroundColor: ink], range: NSRange(location: 0, length: next.length))
        // More of the same output, or the same in other colours: what was
        // picked stays picked, and the place stays.
        let keeps = !shown.isEmpty && text.hasPrefix(shown), picked = selectedRange, place = contentOffset
        shown = text
        self.color = color
        self.face = face
        attributedText = next
        if keeps {
            if picked.length > 0 { selectedRange = picked }
            contentOffset = place
        }
        setNeedsLayout()
    }

    /// Output that fits has nothing to scroll: a drag on it is the page's,
    /// also where rounding leaves a part of a point over.
    override func layoutSubviews() {
        let scrolls = height(for: bounds.width) >= ToolOutput.most
        if isScrollEnabled != scrolls { isScrollEnabled = scrolls }
        super.layoutSubviews()
    }

    /// Its text's height at this width, or the box's where there is more:
    /// what is below the box is not laid out.
    func height(for width: CGFloat) -> CGFloat {
        if let measured, abs(measured.width - width) < 0.01 { return measured.height }
        guard width > 40, let manager = textLayoutManager else { return ToolOutput.most }
        textContainer.size = CGSize(width: width, height: .greatestFiniteMagnitude)
        var end: CGFloat = 0
        manager.enumerateTextLayoutFragments(from: manager.documentRange.location, options: [.ensuresLayout, .ensuresExtraLineFragment]) {
            end = $0.layoutFragmentFrame.maxY
            return end < ToolOutput.most
        }
        let scale = max(1, traitCollection.displayScale)
        let height = min(ToolOutput.most, (end * scale).rounded(.up) / scale)
        measured = (width, height)
        return height
    }

    func textView(_ textView: UITextView, primaryActionFor item: UITextItem, defaultAction: UIAction) -> UIAction? {
        guard case .link(let url) = item.content, let open else { return defaultAction }
        return UIAction { _ in open(url) }
    }

    /// Held, a link offers what the system offers, without the page's
    /// picture; the computer's own address would open nothing here.
    func textView(_ textView: UITextView, menuConfigurationFor item: UITextItem, defaultMenu: UIMenu) -> UITextItem.MenuConfiguration? {
        if case .link(let url) = item.content, CodeURL.loopback(url) { return nil }
        return UITextItem.MenuConfiguration(preview: nil, menu: defaultMenu)
    }
}

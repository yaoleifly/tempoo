// The composer's text field. SwiftUI's TextField pastes text only, so a
// screenshot on the clipboard could not reach the agent; this text view
// takes images from Paste (the keyboard toolbar, edit menu, item providers
// or a hardware ⌘V) as attachments and grows with its text like the field
// it replaces.

import SwiftUI
import UIKit
import UniformTypeIdentifiers

struct AgentComposerField: UIViewRepresentable {
    @Binding var text: String
    var placeholder: String
    var maxLines = 8
    /// Raised to put the cursor in the field.
    var focusRequest = 0
    /// The agent this field writes to: it takes the keyboard over from the
    /// page its chat was started on (ChatHandOver).
    var paneID: String? = nil
    /// Selected once `text` is the text it is for.
    var selection: FieldSelection? = nil
    /// Return on a hardware keyboard; Shift-Return still breaks the line.
    var onReturn: (() -> Void)? = nil
    /// Esc on a hardware keyboard; true when it was used.
    var onEscape: (() -> Bool)? = nil
    /// The cursor left the field (a tap outside put the keyboard away).
    var onEndEditing: (() -> Void)? = nil
    /// The commands and mentions in the text, drawn as badges.
    var pieces: (String) -> [ComposerMarks.Mark] = { _ in [] }
    var onPasteImages: ([UIImage]) -> Void
    /// Words the agent never got, on their way back here.
    @Environment(BubbleHandover.self) private var handover: BubbleHandover?

    func makeUIView(context: Context) -> PastingTextView {
        let view = PastingTextView()
        view.delegate = context.coordinator
        view.backgroundColor = .clear
        view.font = .preferredFont(forTextStyle: .body)
        view.adjustsFontForContentSizeCategory = true
        view.textContainerInset = .zero
        view.textContainer.lineFragmentPadding = 0
        view.isScrollEnabled = false
        view.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        // What's typed here is often a command or a path (`cd some/dir`).
        // The keyboard's help rewrites it: an inline prediction is taken on
        // Space, so a path it learned gains a directory level; autocorrect,
        // capitals and smart quotes break commands the same way.
        view.autocorrectionType = .no
        view.autocapitalizationType = .none
        view.spellCheckingType = .no
        view.smartQuotesType = .no
        view.smartDashesType = .no
        view.smartInsertDeleteType = .no
        view.inlinePredictionType = .no
        view.onPasteImages = onPasteImages
        view.onEscape = onEscape
        view.paneID = paneID
        view.placeholder.text = placeholder
        view.marks.pieces = pieces
        view.text = text
        context.coordinator.attach(view)
        return view
    }

    func updateUIView(_ view: PastingTextView, context: Context) {
        context.coordinator.parent = self
        view.onPasteImages = onPasteImages
        view.onEscape = onEscape
        if context.coordinator.focusRequest != focusRequest {
            context.coordinator.focusRequest = focusRequest
            DispatchQueue.main.async {
                if view.window != nil { view.becomeFirstResponder() }
            }
        }
        view.placeholder.text = placeholder
        view.updatePlaceholder()
        view.marks.pieces = pieces
        let had = view.text
        context.coordinator.update(text)
        view.marks.refresh()
        let returning = handover?.returning
        if let returning { handover?.mark(returning.to, view) }
        view.returning = returning?.text
        if returning == nil, context.transaction.bringsWordsBack, view.text != had { view.fadeIn() }
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView view: PastingTextView, context: Context) -> CGSize? {
        let width = proposal.width ?? 200
        let line = view.font?.lineHeight ?? 22
        let fitting = view.fit(width: width)
        // Past the cap, or the room offered (a keyboard up on a short
        // screen), the text scrolls inside the field: the view turns its
        // scrolling on from the height it ends up with (`layoutSubviews`).
        var height = min(max(fitting, line), line * CGFloat(maxLines))
        if let offered = proposal.height, offered.isFinite { height = max(min(height, offered), line) }
        return CGSize(width: width, height: ceil(height))
    }

    func makeCoordinator() -> Coordinator { Coordinator(parent: self) }

    final class Coordinator: NSObject, UITextViewDelegate {
        var parent: AgentComposerField
        var focusRequest: Int
        private var lastBoundText: String
        private var boundTextChanged = false
        private var typedText: TypedText?
        private let selector: FieldSelector
        private weak var view: PastingTextView?

        init(parent: AgentComposerField) {
            self.parent = parent
            focusRequest = parent.focusRequest
            lastBoundText = parent.text
            selector = FieldSelector(parent.selection)
        }

        func attach(_ view: PastingTextView) {
            self.view = view
            typedText = TypedText(
                binding: { [weak self] in self?.parent.$text },
                shown: { [weak view] in view?.text },
                write: { [weak self, weak view] text, last in
                    guard let self, let view, view.markedTextRange == nil || last || boundTextChanged else { return }
                    view.text = text
                    // Typing undo recorded against the old text must not outlive it:
                    // undone after the text was set here (cleared after a send), it
                    // edits ranges past the end and aborts in NSTextStorage
                    // (TestFlight crash, iPad 26.7, the shortcut bar's Undo).
                    view.undoManager?.removeAllActions()
                    view.updatePlaceholder()
                    view.invalidateIntrinsicContentSize()
                    view.marks.refresh()
                    view.selectHandedBlank()
                    selector.apply(parent.selection, to: view)
                })
        }

        func update(_ text: String) {
            boundTextChanged = text != lastBoundText
            lastBoundText = text
            typedText?.update(text)
            // The text may be in the field already, with nothing to write.
            if let view { selector.apply(parent.selection, to: view) }
        }

        func textView(_ view: UITextView, shouldChangeTextIn range: NSRange, replacementText text: String) -> Bool {
            // The on-screen keyboard's Return types a newline as before; a
            // hardware one, as on a Mac, sends.
            guard text == "\n", let view = view as? PastingTextView, view.hardwareReturn, let onReturn = parent.onReturn else { return true }
            view.hardwareReturn = false
            onReturn()
            return false
        }

        func textViewDidEndEditing(_ view: UITextView) {
            parent.onEndEditing?()
        }

        func textViewDidChange(_ view: UITextView) {
            self.view?.handedBlank = nil
            selector.drop(parent.selection)
            typedText?.type(view.text ?? "")
            (view as? PastingTextView)?.updatePlaceholder()
            (view as? PastingTextView)?.marks.refresh()
            view.invalidateIntrinsicContentSize()
        }

        func textViewDidChangeSelection(_ view: UITextView) {
            (view as? PastingTextView)?.marks.caretMoved()
        }
    }
}

extension Transaction {
    /// Words come back to the field they were sent from.
    @Entry var bringsWordsBack = false
}

final class PastingTextView: UITextView, UITextPasteDelegate {
    /// One was made this launch (FirstUse makes the first if no page has).
    private(set) static var made = false
    var pasteboard: UIPasteboard = .general
    var onPastePayloads: (([PastedImage]) -> Void)? {
        didSet { updatePasteConfiguration() }
    }
    var onPasteImages: (([UIImage]) -> Void)? {
        didSet { updatePasteConfiguration() }
    }
    var onEscape: (() -> Bool)?
    var paneID: String?
    let placeholder = UILabel()
    /// A bare Return is down on a hardware keyboard, with no word being
    /// composed: the newline it is about to type is a send instead. While
    /// an input method composes, Return commits the word, not a newline.
    var hardwareReturn = false
    /// Links, commands and mentions drawn as one piece each.
    private(set) lazy var marks = ComposerMarksPainter(self)
    /// The height the text needs at each width asked about since it last
    /// changed. UIKit keeps only the last answer, and a page asks about a few
    /// widths in turn on every pass: a keyboard on its way up laid the same
    /// words out again each time (PM-472).
    private var fits: [CGFloat: CGFloat] = [:]
    nonisolated(unsafe) private var edits: (any NSObjectProtocol)?

    private var acceptsImages: Bool { onPastePayloads != nil || onPasteImages != nil }

    fileprivate var handedBlank: FieldSelection?

    override func didMoveToWindow() {
        super.didMoveToWindow()
        guard window != nil, let paneID, let focus = ComposerFocus.take(paneID) else { return }
        becomeFirstResponder()
        handedBlank = focus.blank
        selectHandedBlank()
    }

    // The draft can arrive after the field takes the keyboard.
    fileprivate func selectHandedBlank() {
        guard let blank = handedBlank, !text.isEmpty else { return }
        handedBlank = nil
        guard text == blank.text, NSMaxRange(blank.range) <= textStorage.length else { return }
        selectedRange = blank.range
        scrollRangeToVisible(blank.range)
    }

    override func pressesBegan(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        if markedTextRange == nil, presses.contains(where: { $0.key?.keyCode == .keyboardEscape }), onEscape?() == true { return }
        if let key = presses.first(where: { $0.key?.keyCode == .keyboardReturnOrEnter })?.key {
            hardwareReturn = key.modifierFlags.isDisjoint(with: [.shift, .alternate, .control, .command]) && markedTextRange == nil
        }
        super.pressesBegan(presses, with: event)
    }

    override func pressesEnded(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        if presses.contains(where: { $0.key?.keyCode == .keyboardReturnOrEnter }) { hardwareReturn = false }
        super.pressesEnded(presses, with: event)
    }

    override func pressesCancelled(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        if presses.contains(where: { $0.key?.keyCode == .keyboardReturnOrEnter }) { hardwareReturn = false }
        super.pressesCancelled(presses, with: event)
    }

    override init(frame: CGRect, textContainer: NSTextContainer?) {
        super.init(frame: frame, textContainer: textContainer)
        Self.made = true
        placeholder.font = .preferredFont(forTextStyle: .body)
        placeholder.adjustsFontForContentSizeCategory = true
        placeholder.textColor = .placeholderText
        placeholder.numberOfLines = 1
        placeholder.translatesAutoresizingMaskIntoConstraints = false
        addSubview(placeholder)
        NSLayoutConstraint.activate([
            placeholder.leadingAnchor.constraint(equalTo: frameLayoutGuide.leadingAnchor),
            placeholder.centerYAnchor.constraint(equalTo: frameLayoutGuide.centerYAnchor),
            placeholder.widthAnchor.constraint(lessThanOrEqualTo: frameLayoutGuide.widthAnchor),
        ])
        pasteDelegate = self
        updatePasteConfiguration()
        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (view: PastingTextView, _) in view.marks.draw() }
        registerForTraitChanges([UITraitPreferredContentSizeCategory.self, UITraitLegibilityWeight.self]) { (view: PastingTextView, _) in view.fits = [:] }
        // Typing, a paste, a word being composed, a badge's drawing: all of
        // them go through the storage.
        edits = NotificationCenter.default.addObserver(forName: NSTextStorage.didProcessEditingNotification, object: textStorage, queue: nil) { [weak self] _ in
            MainActor.assumeIsolated { self?.fits = [:] }
        }
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) is not used") }

    deinit { edits.map(NotificationCenter.default.removeObserver) }

    override var font: UIFont? { didSet { fits = [:] } }

    /// The height all of the text needs at this width.
    func fit(width: CGFloat) -> CGFloat {
        if let known = fits[width] { return known }
        let height = sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude)).height
        fits[width] = height
        return height
    }

    // MARK: Words on their way back (BubbleHandover)

    /// These are in the text already, in front, and drawn elsewhere until
    /// they are here: nothing shows of the field but what is under them.
    var returning: String? {
        // The same words again too: the text may only have got them now.
        didSet { if returning != nil || oldValue != nil { hideReturning() } }
    }

    private func hideReturning() {
        guard let words = returning, let lines = lines(of: words) else {
            if layer.mask != nil { layer.mask = nil }
            return
        }
        let mask = layer.mask ?? {
            let mask = CALayer()
            mask.backgroundColor = UIColor.black.cgColor
            mask.actions = ["position": NSNull(), "bounds": NSNull()]
            return mask
        }()
        // The caret reaches a little under its line. With nothing under the
        // words there is nothing to show.
        let all = textStorage.mutableString
        let after = NSMaxRange(all.range(of: words))
        let alone = all.substring(from: min(after, all.length)).allSatisfy(\.isWhitespace)
        mask.frame = CGRect(x: -100, y: alone ? 100_000 : lines.maxY + 2, width: bounds.width + 200, height: 100_000)
        if layer.mask !== mask { layer.mask = mask }
    }

    /// The words at the front of the text, as laid out.
    private func lines(of words: String) -> CGRect? {
        let all = textStorage.mutableString
        let at = all.range(of: words)
        guard at.location != NSNotFound, bounds.width > 1,
              all.substring(to: at.location).allSatisfy(\.isWhitespace) else { return nil }
        let lines = marks.frames(of: at)
        guard let first = lines.first else { return nil }
        return lines.dropFirst().reduce(first) { $0.union($1) }.offsetBy(dx: textContainerInset.left, dy: textContainerInset.top)
    }

    /// Where `words` are drawn, in the window: as much of them as shows.
    func shown(_ words: String) -> BubbleHandover.End? {
        guard let field = drawnFrame, let lines = lines(of: words) else { return nil }
        let top = lines.minY - contentOffset.y, foot = min(lines.maxY - contentOffset.y, bounds.height)
        return .init(box: CGRect(x: field.minX, y: field.minY + max(top, 0), width: bounds.width, height: max(foot - max(top, 0), 1)),
                     laid: bounds.width, scrolled: max(-top, 0))
    }

    /// Words that came back from nowhere to be seen.
    func fadeIn() {
        let fade = CATransition()
        fade.type = .fade
        fade.duration = BubbleHandoverClock.out
        fade.timingFunction = CAMediaTimingFunction(controlPoints: 0.23, 1, 0.32, 1)
        layer.add(fade, forKey: "wordsBack")
    }

    func updatePlaceholder() {
        placeholder.isHidden = !text.isEmpty || (placeholder.text?.isEmpty ?? true)
    }

    private func updatePasteConfiguration() {
        pasteConfiguration = ClipboardImagePaste.pasteConfiguration(acceptingImages: acceptsImages)
    }

    private func deliverPastedImages(_ payloads: [PastedImage]) {
        guard !payloads.isEmpty else { return }
        if let onPastePayloads {
            onPastePayloads(payloads)
            return
        }
        if let onPasteImages {
            let images = payloads.compactMap { $0.uiImage() }
            if !images.isEmpty { onPasteImages(images) }
        }
    }

    /// Scrolls exactly when the text is taller than the field as laid out.
    /// Deciding from the line cap left the field unscrollable whenever it was
    /// given less room than that: what was below its edge could not be
    /// reached, and only the start of a long message showed.
    override func layoutSubviews() {
        super.layoutSubviews()
        guard bounds.width > 0 else { return }
        defer {
            marks.draw()
            if returning != nil { hideReturning() }
        }
        let needed = fit(width: bounds.width)
        let scrolls = needed > bounds.height + 0.5
        guard isScrollEnabled != scrolls else { return }
        isScrollEnabled = scrolls
        if scrolls {
            // Where the cursor is stays in view as the field starts scrolling.
            if isFirstResponder { scrollRangeToVisible(selectedRange) }
        } else {
            contentOffset = .zero
        }
    }

    override var text: String! {
        didSet { updatePlaceholder() }
    }

    override func caretRect(for position: UITextPosition) -> CGRect {
        marks.caret(super.caretRect(for: position), at: position)
    }

    override func canPerformAction(_ action: Selector, withSender sender: Any?) -> Bool {
        // `pasteboardHasImages` inspects only `hasImages` and `types`, so iOS
        // shows no paste permission notice.
        if action == #selector(paste(_:)), acceptsImages, ClipboardImagePaste.pasteboardHasImages(pasteboard) {
            return true
        }
        return super.canPerformAction(action, withSender: sender)
    }

    override func paste(_ sender: Any?) {
        if acceptsImages, ClipboardImagePaste.pasteboardHasImages(pasteboard) {
            let payloads = ClipboardImagePaste.extractImages(from: pasteboard)
            if !payloads.isEmpty {
                // A copied image often carries its file name or URL as text too;
                // the image is what was meant.
                deliverPastedImages(payloads)
                return
            }
        }
        super.paste(sender)
    }

    override func canPaste(_ itemProviders: [NSItemProvider]) -> Bool {
        if acceptsImages, itemProviders.contains(where: ClipboardImagePaste.hasImage) {
            return true
        }
        return super.canPaste(itemProviders)
    }

    override func paste(itemProviders: [NSItemProvider]) {
        if acceptsImages {
            let imageProviders = itemProviders.filter(ClipboardImagePaste.hasImage)
            if !imageProviders.isEmpty {
                ClipboardImagePaste.loadImages(from: imageProviders) { [weak self] payloads in
                    self?.deliverPastedImages(payloads)
                }
                return
            }
        }
        super.paste(itemProviders: itemProviders)
    }

    func textPasteConfigurationSupporting(
        _ textPasteConfigurationSupporting: any UITextPasteConfigurationSupporting,
        transform item: any UITextPasteItem
    ) {
        guard acceptsImages, ClipboardImagePaste.hasImage(item.itemProvider) else {
            item.setDefaultResult()
            return
        }
        item.setNoResult()
        ClipboardImagePaste.loadImages(from: [item.itemProvider]) { [weak self] payloads in
            self?.deliverPastedImages(payloads)
        }
    }
}

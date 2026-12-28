import SwiftUI

/// A message sent to an agent at work is drawn in two places, one after the
/// other: among the messages until the queue has it, over the composer while
/// it waits, and among the messages again once the agent takes it in. Each
/// used to fade or pop in as the other went, so one message was seen as
/// three (postmortem/629). Here it is one bubble that moves: at the moment
/// the model hands it on (`move`) the one that leaves is gone, the one it
/// becomes is there and hidden, and what is drawn is the bubble on its way
/// between them (`BubbleHandoverLayer`, over the page), its look going over
/// to the other's as it goes. Down, the real one shows in the same frame.
///
/// One the agent never got goes back the way it came: out of its bubble and
/// into the field its words were written in, which has them already and
/// shows them once they are there (`leave`).
///
/// Both ends move while it does (the page glides to its end, the band over
/// the composer grows), so the end is asked for on every frame, as
/// `SendFlight` asks for its own.
@MainActor
@Observable
final class BubbleHandover {
    enum Place: Hashable { case chat, queue, field }

    /// One of the places a message is drawn in. `key` is the message's own,
    /// the same in all of them.
    struct Spot: Hashable {
        let place: Place
        let key: String
    }

    /// The bubble as drawn in one instant.
    struct Look: Equatable {
        /// In the window.
        var box: CGRect
        /// 0: a message's bubble. 1: a chip of the queue.
        var chip: CGFloat
        /// How much of its fill has come in: less than 1 while the words are
        /// still on their way from the composer.
        var filled: CGFloat = 1
        /// How wide its words are set, as a bubble and as a chip.
        var bubbleWords: CGFloat
        var chipWords: CGFloat
        /// 1: the words alone, as the field has them.
        var bare: CGFloat = 0
        /// How wide the field sets them, and how far it has scrolled them up.
        var fieldWords: CGFloat = 0
        var scrolled: CGFloat = 0
    }

    /// Where a bubble goes to: the one there, or the words in the field.
    struct End: Equatable {
        /// In the window: of the words, as much of them as shows.
        var box: CGRect
        /// How wide it is laid out. One that comes up growing (the first of
        /// the queue, `floatUp`) is drawn narrower, and its words don't fit.
        var laid: CGFloat
        var scrolled: CGFloat = 0
    }

    struct Move: Identifiable, Equatable {
        let id: Int
        let to: Spot
        let text: String
        let from: Look
    }

    private(set) var moves: [Move] = []
    /// Chips whose message has moved on. They don't go out as well.
    private(set) var left: Set<String> = []
    /// The page draws the moves. Without it a hidden end would stay hidden.
    @ObservationIgnored var isShown = false
    @ObservationIgnored private var seq = 0
    @ObservationIgnored private var marks: [Spot: [Mark]] = [:]
    /// Where each move was drawn last.
    @ObservationIgnored private var drawn: [Int: Look] = [:]

    private struct Mark { weak var view: UIView? }

    nonisolated init() {}

    /// The words a message is drawn as in both places; nil for one that isn't
    /// the same bubble in both (a picture, a quote, a card's task).
    nonisolated static func words(_ text: String) -> String? {
        let said = AgentQueuedStack.display(text)
        guard !said.isEmpty, HerdrMedia.imagePaths(in: said).isEmpty, BoardContext.split(said).1 == nil,
              RelayNote.of(said) == nil, HerdrQuote.splitAll(said) == nil else { return nil }
        return said
    }

    /// The message at `from` is at `to` now. Called before either is drawn
    /// again, so the one that leaves is still on the page to be measured.
    /// With Reduce Motion nothing goes anywhere (`flies`): both only fade.
    func move(from: Spot, to: Spot, text: String, flight: SendFlight) {
        guard isShown, let words = Self.words(text), SendFlight.flies(words), let look = look(at: from, flight: flight) else { return }
        if flight.hides(from.key) { flight.land() }
        seq &+= 1
        let id = seq
        marks[to] = nil
        moves.removeAll { $0.to == from || $0.to == to }
        moves.append(Move(id: id, to: to, text: words, from: look))
        drawn = [id: look].merging(drawn.filter { d in moves.contains { $0.id == d.key } }) { a, _ in a }
        if from.place == .queue { left.insert(from.key) }
        if to.place == .queue { left.remove(to.key) }
        Task { @MainActor [weak self] in
            // Whatever became of the page, nothing stays hidden.
            try? await Task.sleep(for: .milliseconds(800))
            self?.land(id)
            if from.place == .queue { self?.left.remove(from.key) }
        }
    }

    /// The message at `from` surely never went, and is about to leave the
    /// page. `back`: its words are the field's again, and go there. The rest
    /// (a picture, a quote, a command) goes out where it is.
    func leave(_ from: Spot, text: String, back: Bool, flight: SendFlight) {
        if back {
            move(from: from, to: .init(place: .field, key: from.key), text: text, flight: flight)
            if hides(.init(place: .field, key: from.key)) { return }
        }
        // A chip goes out by itself (AgentQueuedStack).
        guard isShown, from.place == .chat, !flight.hides(from.key), let view = view(at: from) else { return }
        Self.fade(rowOf: view)
    }

    /// The words on their way into the field, which keeps them hidden.
    var returning: Move? { moves.first { $0.to.place == .field } }

    /// The row goes at once, and the ones after it with the page: what it
    /// looked like stays among them for as long as it takes to go out.
    private static func fade(rowOf view: UIView) {
        let above = sequence(first: view, next: \.superview)
        guard let cell = above.first(where: { $0 is UICollectionViewCell }), let list = cell.superview,
              let picture = cell.snapshotView(afterScreenUpdates: false) else { return }
        picture.frame = cell.frame
        picture.isUserInteractionEnabled = false
        picture.accessibilityElementsHidden = true
        list.addSubview(picture)
        let out = UIViewPropertyAnimator(duration: BubbleHandoverClock.out, controlPoint1: CGPoint(x: 0.23, y: 1), controlPoint2: CGPoint(x: 0.32, y: 1)) {
            picture.alpha = 0
        }
        out.addCompletion { _ in picture.removeFromSuperview() }
        out.startAnimation()
    }

    func hides(_ spot: Spot) -> Bool { moves.contains { $0.to == spot } }

    /// The bubble is down: the real one shows in the frame it goes.
    func land(_ id: Int) {
        guard moves.contains(where: { $0.id == id }) else { return }
        var t = Transaction()
        t.disablesAnimations = true
        withTransaction(t) { moves.removeAll { $0.id == id } }
        drawn[id] = nil
    }

    func landAll() { for move in moves { land(move.id) } }

    // MARK: Where the two ends are

    func mark(_ spot: Spot, _ view: UIView) {
        var here = marks[spot, default: []].filter { $0.view != nil }
        guard !here.contains(where: { $0.view === view }) else { return }
        here.append(Mark(view: view))
        marks[spot] = here
        if marks.count > 24 { marks = marks.filter { $0.value.contains { $0.view != nil } } }
    }

    /// Where the bubble at `spot` is drawn now; nil while it isn't.
    private func bubble(at spot: Spot) -> End? {
        guard let view = view(at: spot), let box = view.drawnFrame else { return nil }
        return End(box: box, laid: view.bounds.width)
    }

    /// Where `move` goes to, as it is drawn now; nil while it isn't there.
    func end(of move: Move) -> End? {
        guard move.to.place == .field else { return bubble(at: move.to) }
        return (view(at: move.to) as? PastingTextView)?.shown(move.text)
    }

    private func view(at spot: Spot) -> UIView? {
        marks[spot, default: []].last { $0.view?.isOnPage == true && $0.view?.drawnFrame != nil }?.view
    }

    private func look(at spot: Spot, flight: SendFlight) -> Look? {
        if let move = moves.first(where: { $0.to == spot }) { return drawn[move.id] ?? move.from }
        // Its words are still on their way from the composer: on from there.
        if flight.hides(spot.key), let drawn = flight.drawn { return Look(drawn, place: spot.place) }
        return bubble(at: spot).map { Look(box: $0.box, laid: $0.laid, place: spot.place) }
    }

    func note(_ id: Int, _ look: Look) { drawn[id] = look }
}

extension BubbleHandover.Look {
    static let bubbleInset = CGSize(width: 14, height: 10)
    static let chipInset = CGSize(width: 12, height: 8)
    static let chipRadius: CGFloat = 16

    /// The chip's type against the bubble's.
    @MainActor static var chipType: CGFloat {
        UIFont.preferredFont(forTextStyle: .subheadline).pointSize / UIFont.preferredFont(forTextStyle: .body).pointSize
    }

    @MainActor
    init(box: CGRect, laid: CGFloat? = nil, place: BubbleHandover.Place) {
        self.box = box
        let wide = laid ?? box.width
        switch place {
        case .chat, .field:
            chip = 0
            bubbleWords = wide - Self.bubbleInset.width * 2
            chipWords = bubbleWords * Self.chipType
        case .queue:
            chip = 1
            chipWords = wide - Self.chipInset.width * 2
            bubbleWords = chipWords / Self.chipType
        }
    }

    /// The words of a send on their way from the composer. Its padding comes
    /// in as it goes: here it is whole, round the words where they are.
    @MainActor
    init(_ drawn: SendFlight.Drawn, place: BubbleHandover.Place) {
        let inset = place == .queue ? Self.chipInset : Self.bubbleInset
        self.init(box: drawn.box.insetBy(dx: -inset.width * (1 - drawn.grown), dy: -inset.height * (1 - drawn.grown)), place: place)
        filled = drawn.filled
    }

    /// The room round the words.
    var inset: CGSize {
        let a = Self.bubbleInset, b = Self.chipInset
        return CGSize(width: (a.width + (b.width - a.width) * chip) * (1 - bare), height: (a.height + (b.height - a.height) * chip) * (1 - bare))
    }

    /// `p` of the way back to the field, where the words are at `end`: the
    /// way a send comes (SendFlightPath), the other way round. Down first,
    /// then over to the field's side, with the pill gone from round them
    /// before they are there.
    func back(to end: BubbleHandover.End, _ p: CGFloat) -> Self {
        func mix(_ a: CGFloat, _ b: CGFloat, _ p: CGFloat) -> CGFloat { a + (b - a) * p }
        let words = box.insetBy(dx: inset.width, dy: inset.height), over = p * p * p
        var out = self
        out.chip = mix(chip, 0, p)
        out.bare = 1 - SendFlightBubble.grown(1 - p)
        out.filled = filled * SendFlightBubble.filled(1 - p)
        out.fieldWords = end.laid
        out.scrolled = end.scrolled * p
        let at = CGRect(x: mix(words.minX, end.box.minX, over), y: mix(words.minY, end.box.minY, p),
                        width: mix(words.width, end.box.width, over), height: mix(words.height, end.box.height, p))
        out.box = at.insetBy(dx: -out.inset.width, dy: -out.inset.height)
        return out
    }

    /// `p` of the way to the bubble at `end`. `toCome`: how far that one is
    /// still carried up by the page gliding to its end. It is aimed at where
    /// it is going, or the bubble would dip after it first.
    func going(to end: CGRect, laid: CGFloat? = nil, in place: BubbleHandover.Place, toCome: CGFloat = 0, _ p: CGFloat) -> Self {
        func mix(_ a: CGFloat, _ b: CGFloat) -> CGFloat { a + (b - a) * p }
        let y = end.minY - toCome * (1 - p)
        var out = self
        out.box = CGRect(x: mix(box.minX, end.minX), y: mix(box.minY, y), width: mix(box.width, end.width), height: mix(box.height, end.height))
        out.chip = mix(chip, place == .queue ? 1 : 0)
        out.filled = mix(filled, 1)
        let wide = laid ?? end.width
        switch place {
        case .chat, .field: out.bubbleWords = wide - Self.bubbleInset.width * 2
        case .queue: out.chipWords = wide - Self.chipInset.width * 2
        }
        return out
    }
}

extension SendFlightBubble {
    /// The words of a send to an agent: into the chat, or among those that
    /// wait in its queue.
    static var sent: Self {
        .init(inset: BubbleHandover.Look.bubbleInset, radius: Theme.Radius.bubble, fill: Theme.Bubble.user)
    }

    @MainActor static var queued: Self {
        var bubble = Self(inset: BubbleHandover.Look.chipInset, radius: BubbleHandover.Look.chipRadius, fill: .clear,
                          type: (UIFont.preferredFont(forTextStyle: .subheadline).pointSize, 0))
        bubble.glass = true
        return bubble
    }
}

extension EnvironmentValues {
    /// The id of the chat's row a message is in (AgentRowPayload.id).
    @Entry var agentRowID: String?
}

/// How far a move is, a frame at a time.
final class BubbleHandoverClock {
    private var last: TimeInterval?
    private var waited: TimeInterval = 0
    private var gone: TimeInterval = 0
    private var started = false

    /// A row takes a frame or two to be on the page. Longer than this and it
    /// isn't going to be: the reader is somewhere else in the conversation.
    static let patience: TimeInterval = 0.1
    static let fade: TimeInterval = 0.12
    static let response = 0.3
    /// What goes out without going anywhere.
    static let out: TimeInterval = 0.18

    struct Time: Equatable {
        var p: CGFloat = 0
        /// Nothing to go to: it goes out where it is.
        var alpha: Double = 1
        var landed: Bool { p >= 1 || alpha <= 0 }
    }

    /// `found`: the bubble it goes to is on the page.
    func tick(_ now: TimeInterval, found: Bool) -> Time {
        let dt = last.map { min(max(now - $0, 0), 0.05) } ?? 0
        last = now
        if started || found {
            if started { gone += dt }
            started = true
            // From rest and back to it, and never past its end.
            let p = SendFlightClock.spring(gone, response: Self.response)
            return Time(p: p > 0.995 ? 1 : p)
        }
        waited += dt
        guard waited > Self.patience else { return Time() }
        return Time(alpha: max(0, 1 - (waited - Self.patience) / Self.fade))
    }
}

extension View {
    /// One of the places a sent message is drawn in: hidden while its bubble
    /// is on its way here. `leaves`: one may set out from here too.
    func bubbleSpot(_ place: BubbleHandover.Place, _ key: String, leaves: Bool) -> some View {
        modifier(BubbleSpot(spot: .init(place: place, key: key), leaves: leaves))
    }
}

private struct BubbleSpot: ViewModifier {
    let spot: BubbleHandover.Spot
    let leaves: Bool
    @Environment(BubbleHandover.self) private var handover: BubbleHandover?

    func body(content: Content) -> some View {
        let coming = handover?.hides(spot) == true
        let hidden = coming || spot.place == .queue && handover?.left.contains(spot.key) == true
        content
            .opacity(hidden ? 0 : 1)
            .animation(nil, value: hidden)
            .background {
                if leaves || coming { SendFlightMark { handover?.mark(spot, $0) } }
            }
    }
}

/// Draws the bubbles on their way. Over the whole page, composer included.
struct BubbleHandoverLayer: View {
    let handover: BubbleHandover
    /// How far the page still glides to its end.
    let toCome: () -> CGFloat
    @State private var origin = SendFlightOrigin()

    var body: some View {
        ZStack(alignment: .topLeading) {
            SendFlightMark { [origin] in origin.mark = $0 }
            ForEach(handover.moves) { move in
                MovingBubble(handover: handover, move: move, layer: origin, toCome: toCome)
            }
        }
        .allowsHitTesting(false)
        .accessibilityHidden(true)
        .onAppear { handover.isShown = true }
        .onDisappear {
            handover.isShown = false
            handover.landAll()
        }
    }
}

private struct MovingBubble: View {
    let handover: BubbleHandover
    let move: BubbleHandover.Move
    let layer: SendFlightOrigin
    let toCome: () -> CGFloat
    @State private var clock = BubbleHandoverClock()
    @State private var end = End()

    /// Where the end was last seen: held to if its row is gone.
    private final class End { var seen: BubbleHandover.End? }

    var body: some View {
        TimelineView(.animation) { context in
            let _ = { if let now = handover.end(of: move) { end.seen = now } }()
            let time = clock.tick(context.date.timeIntervalSinceReferenceDate, found: end.seen != nil)
            let look = end.seen.map { look(to: $0, time.p) } ?? move.from
            let _ = handover.note(move.id, look)
            let origin = layer.drawn?.origin ?? .zero
            BubbleHandoverFrame(text: move.text, look: look)
                .opacity(time.alpha)
                .offset(x: look.box.minX - origin.x, y: look.box.minY - origin.y)
                .onChange(of: time.landed) { _, landed in
                    if landed { handover.land(move.id) }
                }
        }
    }

    private func look(to end: BubbleHandover.End, _ p: CGFloat) -> BubbleHandover.Look {
        switch move.to.place {
        case .field: move.from.back(to: end, p)
        case .chat: move.from.going(to: end.box, laid: end.laid, in: .chat, toCome: toCome(), p)
        case .queue: move.from.going(to: end.box, laid: end.laid, in: .queue, p)
        }
    }
}

/// The bubble part of the way between a message's, a chip's and the bare
/// words in the field.
struct BubbleHandoverFrame: View {
    let text: String
    let look: BubbleHandover.Look

    var body: some View {
        let t = look.chip, bare = look.bare
        let small = BubbleHandover.Look.chipType
        let inset = look.inset
        let radius = (Theme.Radius.bubble + (BubbleHandover.Look.chipRadius - Theme.Radius.bubble) * t) * (1 - bare)
        let pill = RoundedRectangle(cornerRadius: radius, style: .continuous)
        ZStack(alignment: .topLeading) {
            // Set as the bubble has them, as the chip does and as the field
            // does, one over the other and drawn at the same size, so the
            // letters stay put while one goes over into the other. Each gives
            // way late: with both at a half, the words went pale on the way.
            LinkedText(text: text)
                .font(.message)
                .foregroundStyle(Theme.Bubble.userText)
                .tint(Theme.Bubble.userText)
                .set(look.bubbleWords, scale: 1 + (small - 1) * t)
                .opacity((1 - t * t) * (1 - bare * bare))
            Text(text)
                .font(.subheadline)
                .foregroundStyle(Theme.Text.secondary)
                .lineLimit(3)
                .set(look.chipWords, scale: 1 + (1 / small - 1) * (1 - t))
                .opacity((1 - (1 - t) * (1 - t)) * (1 - bare * bare))
            if bare > 0 {
                Text(text)
                    .font(.message)
                    .foregroundStyle(Color(uiColor: .label))
                    .set(look.fieldWords, scale: 1 + (small - 1) * t)
                    .opacity(1 - (1 - bare) * (1 - bare))
            }
        }
        .offset(x: inset.width, y: inset.height - look.scrolled)
        .frame(width: max(1, look.box.width), height: max(1, look.box.height), alignment: .topLeading)
        // The field's lines are longer than the bubble's.
        .clipShape(Pill(radius: radius, beyond: bare * 60))
        .background {
            ZStack {
                Color.clear.floatingChrome(pill, interactive: false).opacity(t * look.filled)
                pill.fill(Theme.Bubble.user).opacity((1 - t) * look.filled)
            }
        }
    }

    /// The pill, reaching further out to both sides.
    private struct Pill: Shape {
        let radius: CGFloat
        let beyond: CGFloat

        func path(in rect: CGRect) -> Path {
            RoundedRectangle(cornerRadius: radius, style: .continuous).path(in: rect.insetBy(dx: -beyond, dy: 0))
        }
    }
}

private extension View {
    /// Set in lines `width` wide and drawn at `scale`.
    func set(_ width: CGFloat, scale: CGFloat) -> some View {
        frame(width: max(1, width + 0.5), alignment: .leading)
            .fixedSize(horizontal: false, vertical: true)
            .scaleEffect(scale, anchor: .topLeading)
    }
}

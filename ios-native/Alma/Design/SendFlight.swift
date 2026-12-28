import SwiftUI

/// The words of a send fly from the composer to where their bubble lands,
/// as one piece of text (ChatGPT does this): the composer clears, the same
/// glyphs lift off, the bubble's pill grows in around them on the way, and
/// they settle exactly where the real bubble is drawn, which then takes
/// their place in the same frame. Nothing fades in, nothing jumps.
///
/// It only draws (`SendFlightLayer`, over the whole chat, composer
/// included); the row stays where layout puts it, hidden while the words
/// fly (`sendFlightTarget`). Both ends go on moving during a flight: the
/// page scrolls to its pin, and the keyboard goes away under it. So each
/// frame asks where the field and the row are drawn at that instant
/// (`SendFlightMark`). A geometry reader won't do: it tells where a layout
/// ends up, a few hundred points ahead of the screen.
///
/// A flight that never finds its bubble (an edit, a send that didn't add
/// a row, a chat closed mid-way) lands on its own: the words never hang.
@MainActor
@Observable
final class SendFlight {
    struct Launch: Equatable {
        let id: Int
        let text: String
        /// The composer's text box, in the window.
        let from: CGRect
        /// The page follows its end, and is about to fall with the keyboard.
        let falls: Bool
    }

    private(set) var launch: Launch?
    /// The row the words land in, hidden until they do.
    private(set) var key: String?
    @ObservationIgnored private var seq = 0
    /// The field the words left.
    @ObservationIgnored private(set) var field: SendFlightOrigin?
    /// The marks in that row's bubble, oldest first. A list may give a row
    /// a new cell mid-flight, and the old one lingers off the page.
    @ObservationIgnored private var marks: [Mark] = []
    /// Where the bubble was last seen: held to if its cell is gone.
    @ObservationIgnored private var seen: Row?
    /// The marks lie behind the words alone, in a bubble that shows already
    /// (one with a quote over them): no pill comes in round these.
    @ObservationIgnored private(set) var bare = false
    /// The words and their pill as last drawn: where another bubble takes
    /// over from this one (BubbleHandover).
    @ObservationIgnored fileprivate(set) var drawn: Drawn?

    struct Drawn {
        /// The pill, in the window.
        var box: CGRect
        /// How wide the words in it are set.
        var words: CGFloat
        /// How much of its padding and of its fill has come in, 0 to 1.
        var grown: CGFloat
        var filled: CGFloat
    }

    private struct Mark { weak var view: UIView? }

    /// The bubble, in the window.
    struct Row: Equatable {
        /// Where it is drawn now.
        var drawn: CGRect
        /// Where the layout has it, and it is on its way to.
        var rest: CGRect

        func insetBy(_ d: CGSize) -> Row {
            Row(drawn: drawn.insetBy(dx: d.width, dy: d.height), rest: rest.insetBy(dx: d.width, dy: d.height))
        }
    }

    /// Asked for on each frame of the flight.
    var row: Row? {
        for mark in marks.reversed() {
            if let view = mark.view, view.isOnPage, let drawn = view.drawnFrame {
                seen = Row(drawn: drawn, rest: view.convert(view.bounds, to: nil))
                break
            }
        }
        return seen
    }

    nonisolated init() {}

    /// Words worth flying: typed, not a paste of pages.
    static func flies(_ text: String) -> Bool {
        !text.isEmpty && text.count <= 600 && !UIAccessibility.isReduceMotionEnabled
    }

    /// The composer is sending `text` from `origin`. The send then claims it
    /// for its row (`claim`) in the same turn the row is added.
    func start(text: String, from origin: SendFlightOrigin, falls: Bool = false) {
        guard Self.flies(text), let from = origin.drawn else { return land() }
        seq &+= 1
        let id = seq
        launch = Launch(id: id, text: text, from: from, falls: falls)
        field = origin
        key = nil
        marks = []
        seen = nil
        drawn = nil
        bare = false
        Task { @MainActor [weak self] in
            // No bubble to fly to: drop the words rather than leave them.
            try? await Task.sleep(for: .milliseconds(450))
            guard let self, self.launch?.id == id else { return }
            if self.row == nil { return self.land(id) }
            try? await Task.sleep(for: .milliseconds(1550))
            self.land(id)
        }
    }

    /// The row `key` shows these words.
    func claim(_ key: String, text: String) {
        guard let launch, self.key == nil, launch.text == text else { return }
        self.key = key
    }

    func hides(_ key: String) -> Bool { launch != nil && self.key == key }

    /// The row's bubble is on the page; `bare`: its words are.
    func found(_ key: String, mark: UIView, bare: Bool = false) {
        guard hides(key), !marks.contains(where: { $0.view === mark }) else { return }
        self.bare = bare
        marks.append(Mark(view: mark))
    }

    /// The row went away mid-flight (the real message replaced the shown
    /// one): the words go with it.
    func vanished(_ key: String) {
        if launch != nil, key == self.key { land() }
    }

    /// The words are down: the row shows in the same frame they go.
    func land(_ id: Int? = nil) {
        guard launch != nil, id == nil || launch?.id == id else { return }
        var t = Transaction()
        t.disablesAnimations = true
        withTransaction(t) {
            launch = nil
            key = nil
            marks = []
            seen = nil
            drawn = nil
            field = nil
        }
    }

    /// Returns with the words down, or in the time that takes at most.
    func down() async {
        let end = Date().addingTimeInterval(0.8)
        while launch != nil, Date() < end {
            try? await Task.sleep(for: .milliseconds(16))
        }
    }
}

/// The flight's bubble: what the row draws around its words.
struct SendFlightBubble {
    var inset: CGSize
    var corners: RectangleCornerRadii
    var fill: Color
    /// The bubble's type, where it isn't the field's: its point size, and the
    /// room it puts between lines. The words shrink into it on their way.
    var type: (size: CGFloat, leading: CGFloat)?
    /// Of glass over the page rather than filled.
    var glass = false

    init(inset: CGSize, corners: RectangleCornerRadii, fill: Color, type: (size: CGFloat, leading: CGFloat)? = nil) {
        self.inset = inset
        self.corners = corners
        self.fill = fill
        self.type = type
    }

    init(inset: CGSize, radius: CGFloat, fill: Color, type: (size: CGFloat, leading: CGFloat)? = nil) {
        self.init(inset: inset, corners: RectangleCornerRadii(topLeading: radius, bottomLeading: radius, bottomTrailing: radius, topTrailing: radius), fill: fill, type: type)
    }

    /// The pill comes in round the words once they are under way, and has
    /// its full padding by the time they arrive.
    static func grown(_ rise: CGFloat) -> CGFloat { smoothstep(0.3, 0.8, rise) }
    static func filled(_ rise: CGFloat) -> CGFloat { smoothstep(0.25, 0.6, rise) }

    private static func smoothstep(_ a: CGFloat, _ b: CGFloat, _ x: CGFloat) -> CGFloat {
        let t = min(max((x - a) / (b - a), 0), 1)
        return t * t * (3 - 2 * t)
    }

    /// The pill as drawn round words in `box`, `rise` of the way there.
    func drawn(_ rise: CGFloat, words box: CGRect) -> SendFlight.Drawn {
        let grown = Self.grown(rise), scale = Self.scale(takeoff: takeoff, rise: rise)
        return SendFlight.Drawn(
            box: CGRect(x: box.minX - inset.width * grown, y: box.minY - inset.height * grown,
                        width: box.width * scale + inset.width * grown * 2, height: box.height * scale + inset.height * grown * 2),
            words: box.width, grown: grown, filled: Self.filled(rise))
    }

    /// How much larger than the bubble's the field's type is
    /// (ChatComposerField).
    var takeoff: CGFloat {
        guard let size = type?.size, size > 0 else { return 1 }
        return UIFont.preferredFont(forTextStyle: .body).pointSize / size
    }

    /// How large the words are drawn, against the bubble's own type: the
    /// field's size as they leave it, their own once they are there.
    static func scale(takeoff: CGFloat, rise: CGFloat) -> CGFloat {
        1 + (takeoff - 1) * (1 - rise)
    }
}

extension View {
    /// A sent bubble the words fly into: hidden while they do, and telling
    /// the flight where it is. nil: not a bubble words fly into. `bare`: on
    /// the words alone, whose bubble shows already.
    func sendFlightTarget(_ key: String?, bare: Bool = false) -> some View {
        modifier(SendFlightTarget(key: key, bare: bare))
    }
}

private struct SendFlightTarget: ViewModifier {
    let key: String?
    let bare: Bool
    @Environment(SendFlight.self) private var flight: SendFlight?

    func body(content: Content) -> some View {
        let hidden = key.map { flight?.hides($0) == true } ?? false
        content
            // Never a branch: the row's text stays the same view.
            .opacity(hidden ? 0 : 1)
            .background {
                if hidden, let key { SendFlightMark { flight?.found(key, mark: $0, bare: bare) } }
            }
            .onDisappear { if let key { flight?.vanished(key) } }
    }
}

/// Draws the flight over the chat. Put it over the view that holds both
/// the conversation and the composer.
struct SendFlightLayer<Words: View>: View {
    let flight: SendFlight
    let bubble: SendFlightBubble
    let words: (String) -> Words
    @State private var origin = SendFlightOrigin()

    init(flight: SendFlight, bubble: SendFlightBubble, @ViewBuilder words: @escaping (String) -> Words) {
        self.flight = flight
        self.bubble = bubble
        self.words = words
    }

    var body: some View {
        ZStack(alignment: .topLeading) {
            SendFlightMark { [origin] in origin.mark = $0 }
            if let launch = flight.launch {
                SendFlightWords(flight: flight, launch: launch, layer: origin, bubble: bubble, words: words(launch.text))
                    .id(launch.id)
            }
        }
        .allowsHitTesting(false)
        .accessibilityHidden(true)
        .onDisappear { flight.land() }
    }
}

private struct SendFlightWords<Words: View>: View {
    let flight: SendFlight
    let launch: SendFlight.Launch
    let layer: SendFlightOrigin
    let bubble: SendFlightBubble
    let words: Words
    @State private var clock = SendFlightClock()

    var body: some View {
        // Driven by the frame clock, not by an animation: an animation
        // started from here only got going a quarter of a second later on
        // the busy frames right after a send (the row laying out, the
        // keyboard going down), so the words sat in the emptied field. The
        // clock moves them from the first frame they are drawn.
        TimelineView(.animation) { context in
            let origin = layer.drawn?.origin ?? .zero
            let field = flight.field?.drawn ?? launch.from
            let bare = flight.bare
            let row = flight.row?.insetBy(bare ? .zero : bubble.inset)
            let falls = launch.falls && SendFlightPath.together(field: field, row: row?.drawn)
            let time = clock.tick(context.date.timeIntervalSinceReferenceDate, found: row != nil,
                                  held: falls && field.maxY < launch.from.maxY + 1)
            let box = SendFlightPath.box(time, from: launch.from, field: field, row: falls ? row?.drawn : row?.rest, falls: falls, takeoff: bubble.takeoff)
            let _ = flight.drawn = bubble.drawn(time.rise, words: box)
            SendFlightFrame(rise: time.rise, box: box.offsetBy(dx: -origin.x, dy: -origin.y), bubble: bubble, bare: bare, words: words)
                .onChange(of: time.landed) { _, landed in
                    if landed { flight.land(launch.id) }
                }
        }
    }
}

/// The flight's time, a frame at a time. It keeps to the clock through
/// the long frames right after a send (the keyboard going down holds the
/// main thread for most of a hundred milliseconds), so the words arrive on
/// time rather than stopping dead and starting again; only a frame longer
/// than that counts short, so a real stall never jumps them home.
final class SendFlightClock {
    private var last: TimeInterval?
    private var flown: TimeInterval = 0
    /// When the bubble was found, in flown time; nil before.
    private var foundAt: TimeInterval?
    /// The flight had barely begun when the bubble was found: no blend.
    private var foundAtStart = false
    /// When the words were let go of the field's line, in flown time.
    private var riseAt: TimeInterval?

    /// The longest the words wait for the field to start falling.
    static let patience: TimeInterval = 0.2

    /// How far along each part of the way is, 0 to 1.
    struct Time: Equatable {
        /// Over to the bubble's side.
        var across: CGFloat = 0
        /// From the field's line to the bubble's.
        var rise: CGFloat = 0
        /// From the guessed end over to the bubble once it is found.
        var joined: CGFloat = 0

        var landed: Bool { across >= 1 && rise >= 1 && joined >= 1 }
    }

    /// Fast, without overshoot: measured off ChatGPT's recording, ~55% of
    /// the way at 100ms and ~94% at 250ms (a critically damped spring,
    /// response 0.34s).
    static func spring(_ t: TimeInterval, response: Double) -> CGFloat {
        let w = 2 * Double.pi / response * t
        return CGFloat(1 - (1 + w) * exp(-w))
    }

    /// `held`: the words keep to the field's line for now. A bubble that
    /// rests right above a field about to fall is below where the words
    /// are, so rising to it first only to come down with the page looked
    /// like a stumble: they go across, and up once the page is falling.
    func tick(_ now: TimeInterval, found: Bool, held: Bool = false) -> Time {
        if let last { flown += min(max(now - last, 0), 0.05) }
        last = now
        if riseAt == nil {
            if !held { riseAt = flown } else if flown >= Self.patience { riseAt = flown }
        }
        var time = Time(across: Self.progress(flown, response: 0.34),
                        rise: riseAt.map { Self.progress(flown - $0, response: 0.34) } ?? 0)
        guard found else { return time }
        if foundAt == nil {
            foundAt = flown
            foundAtStart = time.rise < 0.02
        }
        // Moving the end over in time, not at once, keeps the words' place
        // continuous when the bubble is found mid-flight.
        time.joined = foundAtStart ? 1 : Self.progress(flown - (foundAt ?? flown), response: 0.18)
        return time
    }

    private static func progress(_ t: TimeInterval, response: Double) -> CGFloat {
        let p = spring(t, response: response)
        return p > 0.998 ? 1 : p
    }
}

/// Where the words' box is, for how far along they are. All in the window.
enum SendFlightPath {
    /// The least the words end above the field.
    static let gap: CGFloat = 16

    /// Whether the bubble rests right above the field, so that the two go
    /// down as one. The first messages of a conversation are far above it,
    /// and stay where they are.
    static func together(field: CGRect, row: CGRect?) -> Bool {
        row.map { $0.maxY > field.minY - 120 } ?? true
    }

    /// `from`: the box they left. `field`: the field as drawn now, emptied
    /// and maybe on its way down. `row`: the bubble's words as drawn now.
    /// `falls`: field and bubble are going down together, and the words
    /// with them. Off to a bubble at the top they start from where they
    /// were: carried down by the field they dipped before they rose.
    /// `takeoff`: the field's type against the bubble's. The width is the
    /// one the words are set at, in the bubble's type, before they are drawn
    /// larger: divided by how large they are, a line that just fits its
    /// bubble dropped its last word to a second line on the way.
    static func box(_ time: SendFlightClock.Time, from: CGRect, field: CGRect, row: CGRect?, falls: Bool, takeoff: CGFloat = 1) -> CGRect {
        let set = from.width / takeoff
        // By the field's foot, and only down: while a long draft clears the
        // field is drawn a line up for a frame, and the words hopped with it.
        let start = falls ? from.offsetBy(dx: 0, dy: max(0, field.maxY - from.maxY)) : from
        // Until the bubble is known, a guess straight above the field.
        let guess = start.offsetBy(dx: 0, dy: -(from.height + 96))
        var end = CGRect(x: guess.minX, y: guess.minY, width: set, height: guess.height)
        if let row {
            // Never below the field: a new row is first laid out at the end
            // of the list, under the keyboard, and only then scrolled up
            // into place. Aiming at it there, the words sank behind the
            // keyboard and were gone for a moment. The field as it is now,
            // so this falls with it and never holds the words up.
            let y = min(row.minY, field.minY - row.height - gap)
            let j = time.joined
            end = CGRect(x: guess.minX + (row.minX - guess.minX) * j,
                         y: guess.minY + (y - guess.minY) * j,
                         width: set + (row.width - set) * j,
                         height: row.height)
        }
        // Across leads up: the words swing over to the bubble's side early,
        // then rise (as in ChatGPT's).
        let across = 1 - pow(1 - time.across, 3)
        // Drawn larger than they will be, they reach further right, so it is
        // their right edge that swings over: led by the left one, a wide
        // bubble touched the screen's edge.
        let reach = (row?.width ?? 0) * (takeoff - 1) * (across - time.rise) * time.joined
        return CGRect(x: start.minX + (end.minX - start.minX) * across - reach,
                      y: start.minY + (end.minY - start.minY) * time.rise,
                      width: max(1, end.width), height: end.height)
    }
}

private struct SendFlightFrame<Words: View>: View {
    let rise: CGFloat
    let box: CGRect
    let bubble: SendFlightBubble
    let bare: Bool
    let words: Words

    var body: some View {
        let grow = SendFlightBubble.grown(rise)
        let shown = SendFlightBubble.filled(rise)
        let inset = CGSize(width: bubble.inset.width * grow, height: bubble.inset.height * grow)
        // Set in the bubble's type and drawn larger on the way, not set
        // anew at each size: the letters keep their places, and the last
        // frame is the bubble's own.
        let scale = SendFlightBubble.scale(takeoff: bubble.takeoff, rise: rise)
        words
            .lineSpacing((bubble.type?.leading ?? 0) * rise)
            .frame(width: box.width, alignment: .leading)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal, inset.width / scale)
            .padding(.vertical, inset.height / scale)
            .background {
                if !bare {
                    let pill = UnevenRoundedRectangle(cornerRadii: bubble.corners.scaled(1 / scale), style: .continuous)
                    if bubble.glass {
                        Color.clear.floatingChrome(pill, interactive: false).opacity(shown)
                    } else {
                        pill.fill(bubble.fill.opacity(shown))
                    }
                }
            }
            .scaleEffect(scale, anchor: .topLeading)
            .offset(x: box.minX - inset.width, y: box.minY - inset.height)
    }
}

private extension RectangleCornerRadii {
    func scaled(_ k: CGFloat) -> RectangleCornerRadii {
        RectangleCornerRadii(topLeading: topLeading * k, bottomLeading: bottomLeading * k,
                             bottomTrailing: bottomTrailing * k, topTrailing: topTrailing * k)
    }
}

/// Where a text field's words are, for a flight to start from. Read only
/// while one flies, so it never re-renders anything.
@MainActor
final class SendFlightOrigin {
    weak var mark: UIView?

    nonisolated init() {}

    /// The frame on screen now, in the window; nil when it isn't on one.
    var drawn: CGRect? { mark?.drawnFrame }
}

extension View {
    /// Tells `origin` where this view is drawn.
    func sendFlightOrigin(_ origin: SendFlightOrigin) -> some View {
        background(SendFlightMark { origin.mark = $0 })
    }
}

/// An empty view the size of what it lies behind, to ask where that is.
struct SendFlightMark: UIViewRepresentable {
    let made: (UIView) -> Void

    func makeUIView(context: Context) -> UIView {
        let view = UIView()
        view.isUserInteractionEnabled = false
        made(view)
        return view
    }

    func updateUIView(_ view: UIView, context: Context) { made(view) }
}

extension UIView {
    /// In a window, and not in a cell a list has put aside.
    var isOnPage: Bool {
        guard window != nil else { return false }
        return sequence(first: self, next: \.superview).allSatisfy { !$0.isHidden }
    }

    /// The frame on screen in this instant, in the window: part of the way,
    /// while an animation takes the view (or anything it is in) somewhere.
    /// nil before it has a size or a window.
    var drawnFrame: CGRect? {
        guard let window, bounds.width > 1 else { return nil }
        let own = layer.presentation() ?? layer
        return own.convert(own.bounds, to: window.layer.presentation() ?? window.layer)
    }
}

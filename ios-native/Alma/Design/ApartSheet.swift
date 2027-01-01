import SwiftUI

// A sheet from a window of its own.
//
// A sheet raised from a page tells that page about it, twice when it opens
// and twice when it goes: UIKit dims its tint, lifts its glass (a trait), and
// SwiftUI answers by drawing every hosted view on it again. On the chat list
// that was 35 to 40 ms of the main thread at the start of each opening and
// each closing, while the sheet was meant to be moving (postmortem/593).
// From a window above the page the sheet looks and pulls down the same, and
// the page behind is left alone.
//
// Plain phones from iOS 26 on: before it the page behind shrinks into a card
// as a sheet comes up, which a page in another window can't do, and on an
// iPad or an iPhone Duo a sheet isn't the whole screen. Those keep SwiftUI's.
//
// A chat behind a sheet costs as much as the chat list does: choosing a model
// there opens and closes this way too (postmortem/605).
//
// What a sheet takes from the page it is on doesn't cross to another window,
// so the page here is one that stands by itself: it gets the app, links, text
// size and light or dark (see `AppSurroundings`), which chat it is about (its
// computer, and whether it is the personal one), and nothing else of the view
// that shows it. What that view hands it by value is kept up to date while
// the sheet is open, as SwiftUI does.

extension View {
    /// `sheet(isPresented:)` for a page that stands by itself. A page that
    /// sets its own `presentationDetents` says them here as well: UIKit
    /// raises the sheet, and doesn't hear them from the page.
    ///
    /// `inRow`: on a row of a list, where the view the sheet is asked from is
    /// made only for a sheet that is open. Elsewhere it is there from the
    /// start, and the sheet comes up in the frame it was asked in.
    ///
    /// `background`: `presentationBackground` with a colour, which UIKit
    /// doesn't hear from the page either.
    func apartSheet<Page: View>(isPresented: Binding<Bool>, stage: SheetStage? = nil, size: SheetSize = .full, background: Color? = nil, inRow: Bool = false, onDismiss: (() -> Void)? = nil, @ViewBuilder content: @escaping () -> Page) -> some View {
        modifier(ApartSheet(isPresented: isPresented, size: size, fill: background, inRow: inRow, dismissed: onDismiss, page: content, stage: stage ?? SheetStage()))
    }

    /// `sheet(item:)`, the same way.
    func apartSheet<Item: Identifiable, Page: View>(item: Binding<Item?>, size: SheetSize = .full, background: Color? = nil, onDismiss: (() -> Void)? = nil, @ViewBuilder content: @escaping (Item) -> Page) -> some View {
        modifier(ApartItemSheet(item: item, size: size, fill: background, dismissed: onDismiss, page: content))
    }
}

extension EnvironmentValues {
    /// The colour words are in where nothing else is said. A foreground style
    /// can't be read back, and a sheet in a window of its own needs it: its
    /// buttons and its quieter words are drawn from it.
    @Entry fileprivate var pageInk: Color? = nil
    /// A half sheet in a window of its own, on glass.
    @Entry fileprivate var ownGlass = false
}

extension View {
    /// `foregroundStyle`, for a whole page and the sheets that come up over it.
    func pageInk(_ color: Color) -> some View { foregroundStyle(color).environment(\.pageInk, color) }
}

extension View {
    /// For what stands in the `NavigationStack` of a half sheet, and for each
    /// page pushed there. The stack lays the system's page colour behind it, and
    /// iOS mixes that into the glass: white in light, a lighter grey in dark.
    /// SwiftUI takes it away in sheets of its own only.
    func clearOnGlass() -> some View { modifier(ClearOnGlass()) }
}

private struct ClearOnGlass: ViewModifier {
    @Environment(\.ownGlass) private var ownGlass

    func body(content: Content) -> some View {
        // Never changes while the page is up.
        if #available(iOS 18, *), ownGlass {
            content.containerBackground(.clear, for: .navigation)
        } else {
            content
        }
    }
}

private struct HandedInk: ViewModifier {
    /// The same for as long as the sheet is up.
    let color: Color?

    func body(content: Content) -> some View {
        if let color { content.pageInk(color) } else { content }
    }
}

/// How far up a sheet comes.
enum SheetSize {
    /// All the way, with a bar of its own to close it.
    case full
    /// All the way, with a grabber.
    case tall
    /// Halfway, with a grabber to pull it all the way.
    case half
    /// Halfway and no further, for a page with a field or two.
    case short

    /// On glass, as iOS 26 has every sheet that isn't all the way up.
    var onGlass: Bool { self == .half || self == .short }
}

/// A page's hold on the sheet it stands in, when that is one of these.
@MainActor
private final class SheetGrip {
    weak var host: UIViewController?

    func raise() {
        guard let sheet = host?.sheetPresentationController, sheet.selectedDetentIdentifier != .large else { return }
        sheet.animateChanges { sheet.selectedDetentIdentifier = .large }
    }
}

extension EnvironmentValues {
    @Entry fileprivate var sheetGrip: SheetGrip? = nil
}

extension View {
    /// Pulls a half sheet all the way up once `raised` is true: what a page
    /// does through `presentationDetents(_:selection:)` in a sheet of
    /// SwiftUI's.
    func raisesSheet(_ raised: Bool) -> some View { modifier(RaisesSheet(raised: raised)) }
}

private struct RaisesSheet: ViewModifier {
    let raised: Bool
    @Environment(\.sheetGrip) private var grip

    func body(content: Content) -> some View {
        content.onChange(of: raised) { _, up in if up { grip?.raise() } }
    }
}

private struct ApartSheet<Page: View>: ViewModifier {
    @Binding var isPresented: Bool
    let size: SheetSize
    let fill: Color?
    let inRow: Bool
    let dismissed: (() -> Void)?
    let page: () -> Page
    /// One for the life of the view.
    @State var stage: SheetStage

    func body(content: Content) -> some View {
        // Fixed for the life of the app, so the page never changes branches.
        if SheetStage.applies {
            content.background {
                if isPresented || !inRow {
                    SheetAsk(isPresented: $isPresented, size: size, fill: fill, dismissed: dismissed, page: { [page] in AnyView(page()) }, stage: stage)
                }
            }
        } else {
            content.sheet(isPresented: $isPresented, onDismiss: dismissed, content: page)
        }
    }
}

private struct ApartItemSheet<Item: Identifiable, Page: View>: ViewModifier {
    @Binding var item: Item?
    let size: SheetSize
    let fill: Color?
    let dismissed: (() -> Void)?
    let page: (Item) -> Page
    @State private var stage = SheetStage()

    func body(content: Content) -> some View {
        if SheetStage.applies {
            content.background {
                SheetAsk(isPresented: Binding { item != nil } set: { if !$0 { item = nil } }, size: size, fill: fill, dismissed: dismissed,
                         page: item.map { shown in { [page] in AnyView(page(shown).id(shown.id)) } }, stage: stage)
            }
        } else {
            content.sheet(item: $item, onDismiss: dismissed, content: page)
        }
    }
}

/// Tells the stage what is asked of it, from the page's own window.
private struct SheetAsk: View {
    @Binding var isPresented: Bool
    let size: SheetSize
    let fill: Color?
    let dismissed: (() -> Void)?
    /// Nil once the item it is about is gone: the sheet goes with the page it
    /// had.
    let page: (() -> AnyView)?
    let stage: SheetStage
    @AppEnvironment private var app
    @Environment(\.scenePhase) private var phase
    @Environment(\.herdrComputer) private var computer
    @Environment(\.herdrMachine) private var machine
    @Environment(\.openOnComputer) private var openOnComputer
    @Environment(\.personalChat) private var personalChat
    @Environment(\.pageInk) private var ink

    var body: some View {
        // The stage keeps these: naming `self` or the stage in them would
        // keep both, and the chat they come from, for good.
        SheetAnchor(stage: stage, size: size, fill: fill, page: page, room: { [app, computer, machine, openOnComputer, personalChat, ink, size, weak stage] in
            AnyView(stage.map {
                ApartPage(stage: $0)
                    .environment(\.herdrComputer, computer)
                    .environment(\.herdrMachine, machine)
                    .environment(\.openOnComputer, openOnComputer)
                    .environment(\.personalChat, personalChat)
                    .environment(\.ownGlass, size.onGlass)
                    .modifier(HandedInk(color: ink))
                    .modifier(AppSurroundings(app: app))
            })
        }, closed: { [shown = $isPresented] in shown.wrappedValue = false }, dismissed: dismissed)
            .onChange(of: isPresented, initial: true) { _, open in
                // Before the first draw, whichever of the two comes first.
                if let page { stage.page = page }
                stage.wants(open)
            }
            .onChange(of: phase, initial: true) { _, now in stage.phase = now }
    }
}

/// The page with what SwiftUI hands down only inside the app's own scene.
private struct ApartPage: View {
    let stage: SheetStage

    var body: some View {
        stage.page?().environment(\.scenePhase, stage.phase)
    }
}

/// Where the sheet is asked from: its window's scene and look are the sheet's.
private struct SheetAnchor: UIViewRepresentable {
    let stage: SheetStage
    let size: SheetSize
    let fill: Color?
    let page: (() -> AnyView)?
    let room: () -> AnyView
    let closed: () -> Void
    let dismissed: (() -> Void)?

    final class Spot: UIView {
        var stage: SheetStage?

        override func didMoveToWindow() {
            super.didMoveToWindow()
            // Asked for before the page was on the screen.
            guard window != nil else { return }
            DispatchQueue.main.async { [stage] in stage?.settle() }
        }
    }

    func makeUIView(context: Context) -> Spot {
        let view = Spot()
        view.isUserInteractionEnabled = false
        view.isAccessibilityElement = false
        view.stage = stage
        stage.anchor = view
        tell()
        return view
    }

    func updateUIView(_ view: Spot, context: Context) { tell() }

    private func tell() {
        if let page { stage.page = page }
        stage.hasPage = page != nil
        stage.room = room
        stage.size = size
        stage.fill = fill
        stage.closed = closed
        stage.dismissed = dismissed
    }

    /// The view that asked is gone, and its sheet goes with it.
    static func dismantleUIView(_ view: Spot, coordinator: ()) {
        guard let stage = view.stage, stage.anchor === view else { return }
        stage.wants(false)
    }
}

/// Opens and closes one sheet.
@MainActor @Observable
final class SheetStage {
    static let settings = SheetStage()

    static let applies: Bool = {
        guard #available(iOS 26, *) else { return false }
        return PhoneWidth.applies
    }()

    fileprivate var phase: ScenePhase = .active
    @ObservationIgnored fileprivate weak var anchor: UIView?
    @ObservationIgnored fileprivate var room: (() -> AnyView)?
    /// Observed: a sheet on show is drawn from the newest one.
    fileprivate var page: (() -> AnyView)?
    @ObservationIgnored fileprivate var size = SheetSize.full
    @ObservationIgnored fileprivate var fill: Color?
    @ObservationIgnored fileprivate var closed: (() -> Void)?
    @ObservationIgnored fileprivate var dismissed: (() -> Void)?
    /// Whether the view still hands it a page.
    @ObservationIgnored fileprivate var hasPage = false
    @ObservationIgnored private var wanted = false
    /// The sheet on show.
    @ObservationIgnored private var stand: Stand?

    fileprivate func wants(_ open: Bool) {
        wanted = open
        settle()
    }

    /// Brings the screen to what is asked for.
    fileprivate func settle() {
        guard wanted != (stand != nil) else { return }
        guard wanted else {
            let leaving = stand
            stand = nil
            leaving?.close()
            return
        }
        guard let next = make() else { return }
        stand = next
        next.show { [weak self, weak next] in
            // Closed on the page itself: the binding hears of it here.
            guard let self, self.stand === next else { return }
            self.stand = nil
            self.wanted = false
            self.closed?()
        } left: { [weak self] in
            guard let self else { return }
            // An item's page isn't held on to until the next one.
            if stand == nil, !hasPage { page = nil }
            dismissed?()
        }
    }

    private func make() -> Stand? {
        guard let room, let behind = anchor?.window, let scene = behind.windowScene else { return nil }
        return Stand(page: room(), size: size, fill: fill, scene: scene, behind: behind)
    }

    /// One opening: the window, its empty floor, and the page raised from it.
    @MainActor
    private final class Stand {
        private let window: UIWindow
        private let floor = UIViewController()
        private let host: Host
        private weak var behind: UIWindow?

        init(page: AnyView, size: SheetSize, fill: Color?, scene: UIWindowScene, behind: UIWindow) {
            self.behind = behind
            window = UIWindow(windowScene: scene)
            window.windowLevel = behind.windowLevel + 1
            window.backgroundColor = .clear
            // The app's own light or dark, text size and tint, before the first draw.
            window.overrideUserInterfaceStyle = behind.overrideUserInterfaceStyle
            if behind.traitOverrides.contains(UITraitPreferredContentSizeCategory.self) {
                window.traitOverrides.preferredContentSizeCategory = behind.traitOverrides.preferredContentSizeCategory
            }
            window.tintColor = behind.tintColor
            // VoiceOver stays on the sheet, as it does on any other.
            window.accessibilityViewIsModal = true
            floor.view.backgroundColor = .clear
            window.rootViewController = floor
            let grip = SheetGrip()
            host = Host(rootView: AnyView(page.environment(\.sheetGrip, grip)))
            grip.host = host
            // Its own would be the system's page colour, which iOS mixes into the glass of a half sheet:
            // white in light, a lighter grey in dark. A sheet of SwiftUI's has none.
            host.view.backgroundColor = fill.map { UIColor($0) }
            if size != .full, let sheet = host.sheetPresentationController {
                sheet.detents = switch size {
                case .half: [.medium(), .large()]
                case .short: [.medium()]
                case .tall, .full: [.large()]
                }
                sheet.prefersGrabberVisible = size != .short
                // With only a painted view the sheet is still glass underneath, with glass's
                // darker rim. SwiftUI's `presentationBackground` has neither.
                if #available(iOS 26.1, *), let fill {
                    for detent in sheet.detents { detent.backgroundEffect = UIColorEffect(color: UIColor(fill)) }
                }
            }
        }

        func show(gone: @escaping () -> Void, left: @escaping () -> Void) {
            host.leaving = { [self] in
                host.leaving = nil
                // The page behind takes touches as the sheet goes, not after.
                window.isUserInteractionEnabled = false
                behind?.makeKey()
                gone()
            }
            host.left = { [self] in
                window.isHidden = true
                window.rootViewController = nil
                host.left = nil
                // UIKit may hold on to it for a while, and the next opening
                // would be drawn in this one too.
                host.rootView = AnyView(EmptyView())
                left()
            }
            window.makeKeyAndVisible()
            floor.present(host, animated: true)
        }

        /// Asked to go while still on its way up, it goes once it is there:
        /// UIKit drops a dismissal that comes in between.
        func close() {
            guard host.isBeingPresented, let coordinator = host.transitionCoordinator else { return floor.dismiss(animated: true) }
            coordinator.animate(alongsideTransition: nil) { [floor] _ in MainActor.assumeIsolated { floor.dismiss(animated: true) } }
        }
    }

    /// Says when the sheet is on its way out (pulled down past the point of
    /// no return, or closed by a button), and when it is off the screen.
    /// Something shown over it isn't the sheet leaving.
    private final class Host: UIHostingController<AnyView> {
        var leaving: (() -> Void)?
        var left: (() -> Void)?

        override func viewWillDisappear(_ animated: Bool) {
            super.viewWillDisappear(animated)
            guard isBeingDismissed else { return }
            guard let coordinator = transitionCoordinator, coordinator.isInteractive else { leaving?(); return }
            coordinator.notifyWhenInteractionChanges { [weak self] context in
                let cancelled = context.isCancelled
                MainActor.assumeIsolated { if !cancelled { self?.leaving?() } }
            }
        }

        override func viewDidDisappear(_ animated: Bool) {
            super.viewDidDisappear(animated)
            guard presentingViewController == nil || isBeingDismissed else { return }
            leaving?()
            left?()
        }
    }
}

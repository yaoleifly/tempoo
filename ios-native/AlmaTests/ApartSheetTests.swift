import SwiftUI
import XCTest
@testable import Alma

/// A sheet from a window of its own (postmortem/593): what is asked for is
/// what is on the screen, however it is opened and closed, and nothing is
/// left over the app afterwards.
@MainActor
final class ApartSheetTests: XCTestCase {
    @Observable final class Asked { var open = false; var over = false; var phase = ScenePhase.active; var word = "first"; var chat = true }

    private struct Page: View {
        let asked: Asked
        @Environment(\.dismiss) private var dismiss
        @Environment(\.scenePhase) private var phase
        static var leave: (() -> Void)?
        static var phase: ScenePhase?
        var body: some View {
            Color.gray
                .onAppear { Self.leave = { dismiss() }; Self.phase = phase }
                .onChange(of: phase) { Self.phase = $1 }
                .sheet(isPresented: Bindable(asked).over) { Text("Over") }
        }
    }

    private struct Home: View {
        let asked: Asked
        let stage: SheetStage
        var body: some View {
            Color.white.apartSheet(isPresented: Bindable(asked).open, stage: stage) {
                Page(asked: asked)
            }
            // A window made by a test has no phase of its own.
            .environment(\.scenePhase, asked.phase)
        }
    }

    /// Chats, each with a sheet of its own and something only it keeps.
    private final class Kept {}
    private struct Chats: View {
        let asked: Asked
        var body: some View {
            HStack {
                if asked.chat { Chat(asked: asked, kept: Kept()) }
                Color.white.apartSheet(isPresented: .constant(false)) { Text("Another") }
            }
        }
    }
    private struct Chat: View {
        let asked: Asked
        @State var kept: Kept
        static weak var last: Kept?
        static var shown: String?
        var body: some View {
            let word = asked.word
            Color.white
                .onAppear { Self.last = kept }
                .apartSheet(isPresented: Bindable(asked).open, size: .half) { [kept] in
                    Text(word).onChange(of: word, initial: true) { Self.shown = $1; _ = kept }
                }
        }
    }
    /// Pages about one thing at a time, and a row that asks for one
    /// (postmortem/625).
    @Observable final class Things {
        struct Thing: Identifiable { let id: String }
        var thing: Thing?
        var row = false
        var heard: [String] = []
    }
    private struct Pages: View {
        let things: Things
        static var drawn: [String] = []
        static var computer: String?
        var body: some View {
            VStack {
                Color.white
                    .apartSheet(item: Bindable(things).thing, size: .tall) { [things] in
                        things.heard.append("item gone")
                    } content: { thing in
                        if thing.id == "ink" { Rectangle().fill(.primary).ignoresSafeArea() } else { Words(word: thing.id) }
                    }
                Color.white
                    .apartSheet(isPresented: Bindable(things).row, size: .half, inRow: true) { [things] in
                        things.heard.append("row's gone")
                    } content: { Words(word: "row") }
            }
            .environment(\.herdrComputer, "studio")
            .pageInk(Color(red: 1, green: 1, blue: 0))
        }
    }
    private struct Words: View {
        let word: String
        @Environment(\.herdrComputer) private var computer
        @Environment(\.dismiss) private var dismiss
        static var leave: (() -> Void)?
        var body: some View {
            Text(word)
                .padding(.top, 80)
                .frame(maxHeight: .infinity, alignment: .top)
                .ignoresSafeArea()
                .onAppear { Pages.drawn.append(word); Pages.computer = computer; Self.leave = { dismiss() } }
        }
    }
    private func showPages() -> Things {
        let things = Things()
        Pages.drawn = []
        Pages.computer = nil
        window.rootViewController = UIHostingController(rootView: Pages(things: things).environment(AppModel()))
        pause(0.3)
        return things
    }
    private var up: Bool { above.first?.rootViewController?.presentedViewController?.isBeingPresented == false }
    /// What the sheet on the screen says.
    private var said: Bool {
        // The whole window's picture: words over glass aren't in the page's own.
        guard let sheets = above.first, let page = sheets.rootViewController?.presentedViewController?.view,
              let shown = page.layer.presentation(), let all = sheets.layer.presentation() else { return false }
        // Where its words are, however far it has gone: near the top, the
        // last of it to leave.
        let place = shown.convert(shown.bounds, to: all)
        let words = CGRect(x: place.minX + place.width * 0.3, y: place.minY + 50, width: place.width * 0.4, height: 80)
        guard sheets.bounds.contains(words) else { return false }
        return UIGraphicsImageRenderer(bounds: words).image { _ in sheets.drawHierarchy(in: sheets.bounds, afterScreenUpdates: false) }.hasInk
    }

    func testAPageAboutAThingGoesWithItsWords() throws {
        let things = showPages()
        things.thing = .init(id: "one")
        wait("on the screen") { up }
        XCTAssertEqual(Pages.drawn, ["one"])
        XCTAssertEqual(Pages.computer, "studio", "the chat's computer goes along")
        let sheet = try XCTUnwrap(above[0].rootViewController?.presentedViewController?.sheetPresentationController)
        XCTAssertEqual(sheet.detents.map(\.identifier), [.large])
        XCTAssertTrue(sheet.prefersGrabberVisible)
        XCTAssertTrue(said)
        things.thing = nil
        pause(0.12)
        XCTAssertEqual(above.count, 1, "still going")
        XCTAssertTrue(said, "it doesn't go blank on its way out")
        XCTAssertEqual(things.heard, [], "said once it is off the screen, as SwiftUI does")
        wait("gone") { above.isEmpty }
        wait("told once") { things.heard == ["item gone"] }
        // Another one: its own page, not the last one's.
        things.thing = .init(id: "two")
        wait("on the screen") { up }
        XCTAssertEqual(Pages.drawn, ["one", "two"])
        Words.leave?()
        wait("the app hears it closed itself", 0.4) { things.thing == nil }
        wait("gone") { above.isEmpty }
        wait("told again") { things.heard == ["item gone", "item gone"] }
    }

    /// Without it the buttons and the quieter words of a sheet came out
    /// darker than they were.
    func testItsWordsAreInTheColourOfThePageUnderIt() throws {
        let things = showPages()
        things.thing = .init(id: "ink")
        wait("on the screen") { up }
        pause(0.2)
        let sheets = above[0]
        let dot = CGRect(x: sheets.bounds.midX, y: sheets.bounds.midY, width: 1, height: 1)
        let picture = UIGraphicsImageRenderer(bounds: dot).image { _ in sheets.drawHierarchy(in: sheets.bounds, afterScreenUpdates: false) }
        var rgba = [UInt8](repeating: 0, count: 4)
        let image = try XCTUnwrap(picture.cgImage), space = try XCTUnwrap(CGColorSpace(name: CGColorSpace.sRGB))
        rgba.withUnsafeMutableBytes { bytes in
            CGContext(data: bytes.baseAddress, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 4, space: space, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)?
                .draw(image, in: CGRect(x: 0, y: 0, width: 1, height: 1))
        }
        XCTAssertGreaterThan(rgba[0], 240, "\(rgba)")
        XCTAssertLessThan(rgba[2], 20, "\(rgba)")
        things.thing = nil
        wait("gone") { above.isEmpty }
    }

    func testARowAsksOnlyWhenItsSheetIsWanted() {
        let things = showPages()
        func spots() -> Int { window.rootViewController!.view.count { String(describing: type(of: $0)) == "Spot" } }
        XCTAssertEqual(spots(), 1, "the row has none of its own yet")
        things.row = true
        wait("on the screen") { up }
        XCTAssertEqual(Pages.drawn, ["row"])
        XCTAssertEqual(spots(), 2)
        XCTAssertTrue(said)
        things.row = false
        pause(0.12)
        XCTAssertTrue(said, "it doesn't go blank on its way out")
        wait("gone") { above.isEmpty }
        wait("told once") { things.heard == ["row's gone"] }
        things.row = true
        wait("a second time") { up }
        Words.leave?()
        wait("the app hears it closed itself", 0.4) { !things.row }
        wait("gone") { above.isEmpty }
        wait("told again") { things.heard == ["row's gone", "row's gone"] }
        XCTAssertEqual(spots(), 1)
    }

    /// One page in a sheet of this size, up and at rest. `lower()` before the
    /// test ends: one still up would be the first the next test finds, and
    /// `tearDown` can't wait for it, as nothing on the main queue runs in there.
    private func raise(_ size: SheetSize, background: Color? = nil, @ViewBuilder _ page: @escaping () -> some View) {
        window.rootViewController = UIHostingController(rootView: Raised(asked: asked, size: size, fill: background, page: page).environment(AppModel()))
        asked.open = true
        wait("on the screen") { up }
    }

    private func lower() {
        asked.open = false
        wait("gone") { above.isEmpty }
    }

    private struct Raised<Page: View>: View {
        @Bindable var asked: Asked
        let size: SheetSize
        let fill: Color?
        let page: () -> Page
        var body: some View { Color.clear.apartSheet(isPresented: $asked.open, size: size, background: fill, content: page) }
    }

    private func showChats() {
        window.rootViewController = UIHostingController(rootView: Chats(asked: asked).environment(AppModel()))
        pause(0.3)
    }

    private var window: UIWindow!
    private let asked = Asked()
    private let stage = SheetStage()

    override func setUp() async throws {
        try XCTSkipUnless(SheetStage.applies, "plain phones from iOS 26 on")
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        window = UIWindow(windowScene: scene)
        window.overrideUserInterfaceStyle = .dark
        window.rootViewController = UIHostingController(rootView: Home(asked: asked, stage: stage).environment(AppModel()))
        window.makeKeyAndVisible()
        pause(0.4)
    }

    override func tearDown() async throws {
        window?.isHidden = true
        window = nil
    }

    private func pause(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }
    /// Windows over the page's own that take part in the screen.
    private var above: [UIWindow] {
        (window.windowScene?.windows ?? []).filter { !$0.isHidden && $0.windowLevel == window.windowLevel + 1 && $0 !== window }
    }
    private func wait(_ what: String, _ seconds: TimeInterval = 3, until done: () -> Bool) {
        let end = Date().addingTimeInterval(seconds)
        while !done(), Date() < end { pause(0.02) }
        XCTAssertTrue(done(), what)
    }

    func testItOpensAboveAndClosesFromTheApp() {
        asked.open = true
        wait("on the screen") { above.count == 1 && above[0].rootViewController?.presentedViewController?.isBeingPresented == false }
        XCTAssertTrue(above[0].isKeyWindow)
        XCTAssertNil(window.rootViewController?.presentedViewController, "the page behind isn't told of it")
        XCTAssertEqual(above[0].traitCollection.userInterfaceStyle, .dark, "the app's own look, not the phone's")
        XCTAssertEqual(Page.phase, .active)
        asked.phase = .inactive
        wait("the page hears the app being left") { Page.phase == .inactive }
        asked.open = false
        wait("nothing left over the app") { above.isEmpty }
        XCTAssertTrue(window.isKeyWindow)
    }

    func testDoneOnThePageIsHeardAtOnce() {
        asked.open = true
        wait("on the screen") { above.first?.rootViewController?.presentedViewController?.isBeingPresented == false }
        Page.leave?()
        wait("the app knows while it is still going", 0.4) { !asked.open }
        XCTAssertFalse(above.first?.isUserInteractionEnabled ?? false, "the page behind takes touches again")
        wait("gone") { above.isEmpty }
        // And again: one that went by itself can be opened like the first.
        asked.open = true
        wait("a second time") { above.count == 1 }
        asked.open = false
        wait("gone again") { above.isEmpty }
    }

    func testClosedWhileStillComingUp() {
        asked.open = true
        wait("on its way") { above.first?.rootViewController?.presentedViewController != nil }
        pause(0.05)
        asked.open = false
        wait("nothing left over the app") { above.isEmpty }
        pause(0.5)
        XCTAssertTrue(above.isEmpty)
        XCTAssertFalse(asked.open)
    }

    func testOpenedAgainWhileTheLastOneGoes() {
        asked.open = true
        wait("on the screen") { above.first?.rootViewController?.presentedViewController?.isBeingPresented == false }
        asked.open = false
        pause(0.1)
        asked.open = true
        wait("one sheet, the new one") { above.count == 1 && above[0].rootViewController?.presentedViewController?.isBeingPresented == false }
        XCTAssertTrue(asked.open)
        asked.open = false
        wait("nothing left") { above.isEmpty }
    }

    /// The model picker of a chat (postmortem/605): halfway, with a grabber,
    /// drawn from what the chat says now, one stage to each.
    func testHalfwayAndKeptUpToDate() throws {
        showChats()
        asked.open = true
        wait("on the screen") { above.first?.rootViewController?.presentedViewController?.isBeingPresented == false }
        XCTAssertEqual(above.count, 1)
        let sheet = try XCTUnwrap(above[0].rootViewController?.presentedViewController?.sheetPresentationController)
        XCTAssertEqual(sheet.detents.map(\.identifier), [.medium, .large])
        XCTAssertTrue(sheet.prefersGrabberVisible)
        XCTAssertEqual(Chat.shown, "first")
        asked.word = "second"
        wait("the open sheet follows the chat") { Chat.shown == "second" }
        XCTAssertNil(sheet.presentedViewController.view.backgroundColor, "a colour of its own is mixed into the glass")
        asked.open = false
        wait("gone") { above.isEmpty }
    }

    /// Halfway and no further, plain rather than glass when it has a colour.
    func testAShortSheetHasOneStopAndItsOwnColour() throws {
        raise(.short, background: .red) { Text("Page") }
        defer { lower() }
        let page = try XCTUnwrap(above.first?.rootViewController?.presentedViewController)
        let sheet = try XCTUnwrap(page.sheetPresentationController)
        XCTAssertEqual(sheet.detents.map(\.identifier), [.medium])
        XCTAssertFalse(sheet.prefersGrabberVisible)
        XCTAssertEqual(page.view.backgroundColor, UIColor(Color.red))
        if #available(iOS 26.1, *) { XCTAssertTrue(sheet.detents[0].backgroundEffect is UIColorEffect) }
    }

    /// Going a level in gives the page the whole height, and coming back keeps it.
    func testAPageCanPullItsSheetUp() throws {
        let typed = Typed()
        raise(.half) { Browsing(typed: typed) }
        defer { lower() }
        let sheet = try XCTUnwrap(above.first?.rootViewController?.presentedViewController?.sheetPresentationController)
        XCTAssertNotEqual(sheet.selectedDetentIdentifier, .large)
        typed.some = true
        wait("all the way up") { sheet.selectedDetentIdentifier == .large }
        typed.some = false
        RunLoop.main.run(until: Date().addingTimeInterval(0.2))
        XCTAssertEqual(sheet.selectedDetentIdentifier, .large)
    }

    /// A page with something typed in it isn't lost to a stray pull.
    func testAPageCanKeepItsSheetFromBeingPulledDown() throws {
        let typed = Typed()
        raise(.half) { Typing(typed: typed) }
        defer { lower() }
        let page = try XCTUnwrap(above.first?.rootViewController?.presentedViewController)
        XCTAssertFalse(page.isModalInPresentation, "nothing typed yet")
        typed.some = true
        wait("held") { page.isModalInPresentation }
        typed.some = false
        wait("let go") { !page.isModalInPresentation }
    }
    @Observable final class Typed { var some = false }
    private struct Browsing: View {
        let typed: Typed
        var body: some View { Text("Folders").raisesSheet(typed.some) }
    }

    private struct Typing: View {
        let typed: Typed
        var body: some View {
            NavigationStack { Text("Typing").interactiveDismissDisabled(typed.some) }
        }
    }

    /// A `NavigationStack` lays the page colour of the system behind what it
    /// shows, unless it stands in a sheet of SwiftUI's.
    func testNothingIsPaintedUnderAHalfSheetsPage() throws {
        try XCTAssertEqual(painted { ScheduledSendSheet(current: nil, schedule: { _, _ in true }, cancel: {}) }, [])
        try XCTAssertEqual(painted { WorktreeSheet(title: "alma", initial: .init()) { _, _ in .init() } }, [])
        try XCTAssertEqual(painted { MoreFoldersSheet(title: "alma", initial: ["/Users/me/notes"]) { $0 } }, [])
        try XCTAssertEqual(painted { BoardSettingsSheet(board: nil) { _ in } }, [])
    }

    private func painted(@ViewBuilder _ page: @escaping () -> some View) throws -> [String] {
        raise(.half, page)
        defer { lower() }
        let sheet = try XCTUnwrap(above.first?.rootViewController?.presentedViewController?.view)
        var painted: [String] = [], seen = 0
        func look(_ view: UIView) {
            seen += 1
            if view.bounds.width > 300, view.bounds.height > 300, view.backgroundColor == .systemBackground { painted.append("\(type(of: view))") }
            view.subviews.forEach(look)
        }
        look(sheet)
        XCTAssertGreaterThan(seen, 20)
        return painted
    }

    func testAChatThatGoesTakesItsSheetAndIsLetGo() {
        showChats()
        asked.open = true
        wait("on the screen") { above.first?.rootViewController?.presentedViewController?.isBeingPresented == false }
        XCTAssertNotNil(Chat.last)
        asked.chat = false
        wait("its sheet goes too") { above.isEmpty }
        wait("nothing keeps the chat") { Chat.last == nil }
    }

    func testASheetOverItDoesNotCloseIt() {
        asked.open = true
        wait("on the screen") { above.first?.rootViewController?.presentedViewController?.isBeingPresented == false }
        asked.over = true
        wait("one over it") { above.first?.rootViewController?.presentedViewController?.presentedViewController?.isBeingPresented == false }
        asked.over = false
        wait("back on the page") { above.first?.rootViewController?.presentedViewController?.presentedViewController == nil }
        XCTAssertTrue(asked.open)
        XCTAssertEqual(above.count, 1)
        asked.open = false
        wait("gone") { above.isEmpty }
    }
}

private extension UIView {
    func count(where matches: (UIView) -> Bool) -> Int {
        (matches(self) ? 1 : 0) + subviews.reduce(0) { $0 + $1.count(where: matches) }
    }
}

private extension UIImage {
    /// Whether anything is written on it: not one colour from edge to edge.
    var hasInk: Bool {
        guard let image = cgImage, let space = CGColorSpace(name: CGColorSpace.sRGB) else { return false }
        let wide = 480, high = 900
        var dots = [UInt8](repeating: 0, count: wide * high * 4)
        dots.withUnsafeMutableBytes { bytes in
            CGContext(data: bytes.baseAddress, width: wide, height: high, bitsPerComponent: 8, bytesPerRow: wide * 4, space: space, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)?
                .draw(image, in: CGRect(x: 0, y: 0, width: wide, height: high))
        }
        let green = stride(from: 1, to: dots.count, by: 4).map { Int(dots[$0]) }
        return (green.max() ?? 0) - (green.min() ?? 0) > 60
    }
}

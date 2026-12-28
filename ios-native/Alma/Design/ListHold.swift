import SwiftUI
import UIKit

/// Keeps a list's order still while the reader has a hand on it.
///
/// Both lists sort themselves by what the chats are doing, so a row could
/// move just as the thumb came down on it, and another chat opened
/// (X: @typebymarco). While a finger rests on the list or it scrolls,
/// whoever draws it hands back the order it has (`held`) and leaves word
/// here (`missed`); the word is passed on once the list is left alone.
///
/// Not observed: a touch must not redraw anything.
@MainActor
final class ListHold {
    /// How long the order still stands after a scroll came to rest: the
    /// reader has just found the row and is about to tap it.
    static let beat: TimeInterval = 0.8
    private static let step: TimeInterval = 0.1

    private(set) weak var list: UIScrollView?
    /// Made with the list: a view's state is made again on every pass of
    /// the page around it, and thrown away.
    private var watch: HandWatch?
    /// A finger is on the list; `moved`: it has scrolled it.
    private var down = false
    private var moved = false
    private var until = Date.distantPast
    private var waiting: [(key: AnyHashable, tell: () -> Void)] = []
    private var timer: Timer?

    init() {}

    /// The order stands: whatever changed is shown later.
    var held: Bool { down || gliding || Date.now < until }

    /// Within a screen of its top: a slide back there is a short one.
    var nearTop: Bool {
        guard let list else { return false }
        return list.contentOffset.y + list.adjustedContentInset.top < list.bounds.height
    }

    /// The list whose touches count. A list built anew takes over.
    func follow(_ list: UIScrollView) {
        guard self.list !== list else { return }
        let watch = watch ?? HandWatch()
        self.watch = watch
        self.list?.removeGestureRecognizer(watch)
        letGo()
        self.list = list
        watch.landed = { [weak self] in self?.land() }
        watch.slid = { [weak self] in self?.slide() }
        watch.lifted = { [weak self] tap in self?.lift(tap: tap) }
        list.addGestureRecognizer(watch)
    }

    /// Something changed while held: `tell` runs once, when it is over.
    func missed(_ key: AnyHashable, _ tell: @escaping () -> Void) {
        waiting.removeAll { $0.key == key }
        waiting.append((key, tell))
        // A trackpad's scroll puts no finger down to be lifted.
        if !down { wait() }
    }

    func land() {
        down = true
        // A finger that stops a gliding list was scrolling.
        moved = gliding
    }

    func slide() { if gliding { moved = true } }

    func lift(tap: Bool) {
        guard down else { return }
        slide()
        down = false
        if tap, !moved {
            // The tap has found its row. What it did (a chat pinned or
            // archived) shows at once, and what was missed with it.
            until = .distantPast
            DispatchQueue.main.async { [weak self] in self?.look() }
        } else {
            until = .now + Self.beat
            wait()
        }
    }

    private var gliding: Bool { list.map { $0.isDragging || $0.isDecelerating } ?? false }

    private func wait() {
        guard timer == nil else { return }
        // In the common modes: the run loop is tracking while a list scrolls.
        let t = Timer(timeInterval: Self.step, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated { self?.look() }
        }
        RunLoop.main.add(t, forMode: .common)
        timer = t
    }

    /// Passes on what was missed, unless the hand is still there.
    private func look() {
        if gliding, !down { until = .now + Self.beat }
        guard !held else {
            // The finger that is down starts the watch again as it lifts.
            if down { stop() } else { wait() }
            return
        }
        stop()
        let told = waiting
        waiting = []
        for w in told { w.tell() }
    }

    private func letGo() {
        down = false
        moved = false
        until = .distantPast
        if !waiting.isEmpty { wait() }
    }

    private func stop() {
        timer?.invalidate()
        timer = nil
    }
}

/// Sees the fingers on the list. Never recognizes, so it can neither win a
/// touch nor hold one up.
final class HandWatch: UIGestureRecognizer {
    var landed: @MainActor () -> Void = {}
    var slid: @MainActor () -> Void = {}
    /// The last finger is off; false when the system took the touch away
    /// (a row's menu, a page swiped back).
    var lifted: @MainActor (Bool) -> Void = { _ in }
    private var fingers = Set<UITouch>()

    init() {
        super.init(target: nil, action: nil)
        cancelsTouchesInView = false
        delaysTouchesBegan = false
        delaysTouchesEnded = false
    }

    override func canPrevent(_ other: UIGestureRecognizer) -> Bool { false }
    override func canBePrevented(by other: UIGestureRecognizer) -> Bool { false }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        if fingers.isEmpty { landed() }
        fingers.formUnion(touches)
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent) { slid() }
    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent) { off(touches, tap: true) }
    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent) { off(touches, tap: false) }

    /// Also told when it is taken off its view with a finger still down.
    override func reset() {
        guard !fingers.isEmpty else { return }
        fingers = []
        lifted(false)
    }

    private func off(_ touches: Set<UITouch>, tap: Bool) {
        fingers.subtract(touches)
        guard fingers.isEmpty else { return }
        lifted(tap)
        state = .failed
    }
}

// The swarm's Graph tab: who talks to whom. The coordinator in the middle,
// its workers on an oval that takes the page, their helpers outside beside
// them, the person on top when they took part, each name where the fewest
// lines run through it; an edge per direction, wider for more posts and
// darker for recent ones. A new post travels its edge as a dot; Replay
// runs the board again, a post every 260 ms. The desktop's is
// hdcSwarmDrawGraph in desktop-native/internal/app/hdc_swarm.go.

import SwiftUI

struct SwarmNode {
    var name: String
    var p: CGPoint
    var r: CGFloat
    var state: String
    var done: Bool
}

/// Where a member's name goes in the graph, and whether a line runs through
/// it there all the same.
struct SwarmGraphLabel {
    var at: CGRect
    var crossed: Bool
}

enum SwarmGraphMath {
    static let replayStep = 0.26
    static let flight = 0.9

    static func layout(_ s: SwarmSnapshot, _ size: CGSize) -> [String: SwarmNode] {
        var nodes: [String: SwarmNode] = [:]
        // The person's row on top, and a name under the lowest circle.
        let top: CGFloat = 26, foot: CGFloat = 44
        let withYou = s.posts.contains { $0.agent == Swarm.you || $0.names(Swarm.you) }
        var ring: [SwarmSnapshot.Member] = []
        var kids: [String: [SwarmSnapshot.Member]] = [:]
        for m in s.members where !m.isKilled && !m.isCoordinator {
            if m.parent.isEmpty || m.parent == Swarm.coordinator || s.member(m.parent).map({ $0.isKilled || $0.isCoordinator }) ?? true {
                ring.append(m)
            } else {
                kids[m.parent, default: []].append(m)
            }
        }
        func rings(_ parent: String, _ d: Int) -> Int {
            guard d < 6, let ks = kids[parent] else { return d - 1 }
            return ks.map { rings($0.name, d + 1) }.max() ?? d
        }
        let deepest = ring.map { rings($0.name, 2) }.max() ?? 1
        // An oval of the page's own shape, though never a thin one: on a
        // phone it stands, on an iPad it lies.
        let room = CGSize(width: size.width / 2 - 52, height: (size.height - top - foot) / 2 - 18)
        var rx = max(60, min(room.width, 250)), ry = max(60, min(room.height, 250))
        rx = min(rx, ry * 1.5)
        ry = min(ry, rx * 1.35)
        if deepest == 1 { (rx, ry) = (rx * 0.92, ry * 0.88) }
        let lift: CGFloat = withYou ? 54 : 0
        let c = CGPoint(x: size.width / 2, y: max(top + lift + ry, min(size.height - foot - ry, (size.height + lift) / 2)))
        func at(_ d: Int, _ t: Double) -> CGPoint {
            // The outermost ring keeps the room there is; the ones inside
            // share what is left.
            let f = deepest > 1 ? 0.62 + 0.38 * CGFloat(d - 1) / CGFloat(deepest - 1) : 1
            return CGPoint(x: c.x + rx * f * cos(t), y: c.y + ry * f * sin(t))
        }
        if let m = s.members.first(where: { $0.isCoordinator && !$0.isKilled }) {
            nodes[m.name] = SwarmNode(name: m.name, p: c, r: 22, state: m.state, done: s.info.done != nil)
        }
        var angle: [String: Double] = [:]
        for (i, m) in ring.enumerated() {
            // Half a step on: the top is the person's.
            let t = -Double.pi / 2 + 2 * .pi * (Double(i) + 0.5) / Double(ring.count)
            angle[m.name] = t
            nodes[m.name] = SwarmNode(name: m.name, p: at(1, t), r: 18, state: m.state, done: m.done)
        }
        func place(_ parent: String, _ d: Int) {
            guard d < 6, let ks = kids[parent] else { return }
            let base = angle[parent] ?? 0
            let spread = 0.42 / Double(d)
            for (i, k) in ks.enumerated() {
                let t = base + spread * (Double(i) - Double(ks.count - 1) / 2)
                angle[k.name] = t
                nodes[k.name] = SwarmNode(name: k.name, p: at(d, t), r: 14, state: k.state, done: k.done)
                place(k.name, d + 1)
            }
        }
        for m in ring { place(m.name, 2) }
        if withYou {
            nodes[Swarm.you] = SwarmNode(name: Swarm.you, p: CGPoint(x: c.x, y: max(top, c.y - ry - lift)), r: 16, state: "you", done: false)
        }
        return nodes
    }

    /// Finds where each member's name goes: beside its circle, on the side
    /// away from the middle, or where the fewest lines run through it.
    /// Under every circle, as they were, the names sat on the lines and hid
    /// their arrowheads.
    static func labels(_ nodes: [String: SwarmNode], _ edges: [SwarmSnapshot.Edge], _ size: CGSize, measure: (String) -> CGSize) -> [String: SwarmGraphLabel] {
        let names = nodes.keys.sorted()
        var line: [CGPoint] = []
        for e in edges {
            guard let a = nodes[e.from], let b = nodes[e.to], a.name != b.name else { continue }
            let (p0, q, p1) = curve(a, b)
            for i in 0...20 { line.append(quad(p0, q, p1, CGFloat(i) / 20)) }
        }
        let c = nodes[Swarm.coordinator]?.p ?? CGPoint(x: size.width / 2, y: size.height / 2)
        var out: [String: SwarmGraphLabel] = [:]
        for k in names {
            guard let n = nodes[k] else { continue }
            let s = measure(k)
            let away = CGPoint(x: n.p.x - c.x, y: n.p.y - c.y)
            let l = max(1, hypot(away.x, away.y))
            let sides: [(CGFloat, CGFloat, CGPoint)] = [
                (0, 1, CGPoint(x: n.p.x - s.width / 2, y: n.p.y + n.r + 5)),
                (1, 0, CGPoint(x: n.p.x + n.r + 7, y: n.p.y - s.height / 2)),
                (-1, 0, CGPoint(x: n.p.x - n.r - 7 - s.width, y: n.p.y - s.height / 2)),
                (0, -1, CGPoint(x: n.p.x - s.width / 2, y: n.p.y - n.r - 4 - s.height)),
            ]
            var best = CGFloat.greatestFiniteMagnitude
            for (ux, uy, origin) in sides {
                let at = CGRect(origin: origin, size: s)
                var cost = 3 * (1 - (away.x * ux + away.y * uy) / l), crossed = false
                if at.minX < 6 || at.minY < 4 || at.maxX > size.width - 6 || at.maxY > size.height - 4 { cost += 1000 }
                let near = at.insetBy(dx: -3, dy: -1)
                for q in line where near.contains(q) {
                    cost += 4
                    crossed = true
                }
                for o in names {
                    if o != k, let m = nodes[o] {
                        // The nearest the name comes to the other's circle.
                        let ex = max(at.minX - m.p.x, 0, m.p.x - at.maxX), ey = max(at.minY - m.p.y, 0, m.p.y - at.maxY)
                        if hypot(ex, ey) < m.r + 4 { cost += 200 }
                    }
                    if let other = out[o]?.at, at.insetBy(dx: -4, dy: 0).intersects(other) { cost += 100 }
                }
                if cost < best {
                    best = cost
                    out[k] = SwarmGraphLabel(at: at, crossed: crossed)
                }
            }
        }
        return out
    }

    /// The bend an edge takes from a to b: to its left, so the two
    /// directions between a pair run apart.
    static func curve(_ a: SwarmNode, _ b: SwarmNode) -> (CGPoint, CGPoint, CGPoint) {
        let dx = b.p.x - a.p.x, dy = b.p.y - a.p.y
        let l = hypot(dx, dy)
        guard l > 0 else { return (a.p, a.p, b.p) }
        let ux = dx / l, uy = dy / l
        let p0 = CGPoint(x: a.p.x + ux * (a.r + 3), y: a.p.y + uy * (a.r + 3))
        let p1 = CGPoint(x: b.p.x - ux * (b.r + 4), y: b.p.y - uy * (b.r + 4))
        let bend = l * 0.14
        let q = CGPoint(x: (p0.x + p1.x) / 2 - uy * bend, y: (p0.y + p1.y) / 2 + ux * bend)
        return (p0, q, p1)
    }

    static func quad(_ p0: CGPoint, _ q: CGPoint, _ p1: CGPoint, _ t: CGFloat) -> CGPoint {
        let u = 1 - t
        return CGPoint(x: u * u * p0.x + 2 * u * t * q.x + t * t * p1.x, y: u * u * p0.y + 2 * u * t * q.y + t * t * p1.y)
    }
}

/// The names' places, found once for a snapshot: the graph is drawn thirty
/// times a second while someone works.
private final class SwarmGraphSpots {
    private var key = ""
    private var labels: [String: SwarmGraphLabel] = [:]

    func at(_ key: String, find: () -> [String: SwarmGraphLabel]) -> [String: SwarmGraphLabel] {
        if key != self.key { (self.key, labels) = (key, find()) }
        return labels
    }
}

struct SwarmGraph: View {
    let model: SwarmModel
    let snap: SwarmSnapshot
    let open: (SwarmSnapshot.Member) -> Void
    @State private var replay: Date?
    @State private var size: CGSize = .zero
    @State private var spots = SwarmGraphSpots()
    /// Visual effects off (or Reduce Motion): no pulse, no posts in flight.
    @PlainEffects private var reduceMotion

    private var replayEnd: Double { Double(snap.posts.count + 4) * SwarmGraphMath.replayStep }

    var body: some View {
        TimelineView(.animation(minimumInterval: 1.0 / 30, paused: !animating)) { tl in
            let now = tl.date
            let replaying = replay.map { now.timeIntervalSince($0) < replayEnd } ?? false
            ZStack(alignment: .bottom) {
                Canvas { ctx, size in
                    draw(&ctx, size, now: now, replay: replaying ? replay : nil)
                }
                if replaying, let replay {
                    let i = Int(now.timeIntervalSince(replay) / SwarmGraphMath.replayStep)
                    if i >= 0, i < snap.posts.count {
                        let p = snap.posts[i]
                        Text("#\(p.seq)  \(Swarm.displayName(p.agent)): \(p.text.replacingOccurrences(of: "\n", with: " "))")
                            .font(.footnote)
                            .foregroundStyle(Theme.Text.secondary)
                            .lineLimit(1)
                            .padding(.horizontal, 20)
                            .padding(.vertical, 10)
                            .frame(maxWidth: .infinity)
                            .background(Theme.Surface.background.opacity(0.9))
                            .allowsHitTesting(false)
                    }
                }
            }
            .overlay(alignment: .topTrailing) { replayButton(replaying) }
        }
        .onGeometryChange(for: CGSize.self) { $0.size } action: { size = $0 }
        .task(id: replay) {
            guard replay != nil else { return }
            try? await Task.sleep(for: .seconds(replayEnd))
            if !Task.isCancelled { replay = nil }
        }
        .contentShape(Rectangle())
        .gesture(SpatialTapGesture().onEnded { tap(at: $0.location) })
        .accessibilityElement(children: .contain)
    }

    /// Frames are drawn only while something moves.
    private var animating: Bool {
        if replay != nil { return true }
        if reduceMotion { return false }
        if !model.arrived.isEmpty { return true }
        return snap.members.contains { $0.state == "working" }
    }

    private func replayButton(_ replaying: Bool) -> some View {
        Button {
            Haptics.selection()
            replay = replaying ? nil : .now
        } label: {
            Label(replaying ? String(localized: "swarm.stopReplay", defaultValue: "Stop") : String(localized: "swarm.replay", defaultValue: "Replay"),
                  systemImage: replaying ? "stop.fill" : "clock.arrow.circlepath")
                .font(.footnote.weight(.medium))
                .foregroundStyle(Theme.Text.primary)
                .padding(.horizontal, 12)
                .frame(height: 30)
                .background(Theme.Palette.muted, in: Capsule())
                .contentShape(Capsule())
        }
        .buttonStyle(.pressable)
        .padding(.trailing, Theme.Spacing.gutter)
        .padding(.top, 4)
        .disabled(snap.posts.isEmpty)
    }

    private func tap(at point: CGPoint) {
        let nodes = SwarmGraphMath.layout(snap, size)
        guard let n = nodes.values.first(where: { hypot($0.p.x - point.x, $0.p.y - point.y) <= $0.r + 10 }),
              let m = snap.member(n.name) else { return }
        Haptics.selection()
        open(m)
    }

    private func draw(_ ctx: inout GraphicsContext, _ size: CGSize, now: Date, replay: Date?) {
        let s = snap
        let nodes = SwarmGraphMath.layout(s, size)
        let fg = Theme.Text.primary, accent = Theme.accent
        var edges = s.edges
        var top = s.posts.map(\.seq).max() ?? 0
        var flights: [(from: String, to: String, t: Double)] = []
        if let replay {
            let upto = Int(floor(now.timeIntervalSince(replay) / SwarmGraphMath.replayStep))
            edges = []
            var at: [String: Int] = [:]
            for (i, p) in s.posts.enumerated() where i <= upto {
                for to in p.to {
                    let k = p.agent + "\u{1}" + to
                    if let j = at[k] {
                        edges[j].count += 1
                        edges[j].last = p.seq
                    } else {
                        at[k] = edges.count
                        edges.append(.init(from: p.agent, to: to, count: 1, last: p.seq))
                    }
                }
                if i >= upto - 3 {
                    let t = (now.timeIntervalSince(replay) - Double(i) * SwarmGraphMath.replayStep) / SwarmGraphMath.flight
                    if t >= 0, t <= 1 { for to in p.to { flights.append((p.agent, to, t)) } }
                }
            }
            top = upto >= 0 && upto < s.posts.count ? s.posts[upto].seq : s.posts.last?.seq ?? 0
        } else if !reduceMotion {
            for p in s.posts {
                guard let at = model.arrived[p.seq] else { continue }
                let t = now.timeIntervalSince(at) / SwarmGraphMath.flight
                if t >= 0, t <= 1 { for to in p.to { flights.append((p.agent, to, t)) } }
            }
        }

        // Edges: wider for more posts, darker for recent ones.
        for e in edges {
            guard let a = nodes[e.from], let b = nodes[e.to], a.name != b.name else { continue }
            let rec = max(0, min(1, 1 - Double(max(0, top - e.last)) / 24))
            let you = e.from == Swarm.you || e.to == Swarm.you
            let col = you ? accent.opacity(0.18 + 0.4 * rec) : fg.opacity(0.10 + 0.32 * rec)
            let w = 1 + CGFloat(min(2.5, log2(Double(max(1, e.count))) * 0.8))
            let (p0, q, p1) = SwarmGraphMath.curve(a, b)
            var path = Path()
            path.move(to: p0)
            path.addQuadCurve(to: p1, control: q)
            ctx.stroke(path, with: .color(col), style: StrokeStyle(lineWidth: w, lineCap: .round))
            let tx = p1.x - q.x, ty = p1.y - q.y, tl = hypot(tx, ty)
            if tl > 0 {
                let ux = tx / tl, uy = ty / tl, sz = 4.5 + w
                var head = Path()
                head.move(to: p1)
                head.addLine(to: CGPoint(x: p1.x - ux * sz - uy * sz * 0.55, y: p1.y - uy * sz + ux * sz * 0.55))
                head.addLine(to: CGPoint(x: p1.x - ux * sz + uy * sz * 0.55, y: p1.y - uy * sz - ux * sz * 0.55))
                head.closeSubpath()
                ctx.fill(head, with: .color(col))
            }
        }

        // The posts on their way.
        for f in flights {
            guard let a = nodes[f.from], let b = nodes[f.to], a.name != b.name else { continue }
            let (p0, q, p1) = SwarmGraphMath.curve(a, b)
            let at = SwarmGraphMath.quad(p0, q, p1, CGFloat(1 - pow(1 - f.t, 3)))
            let col = f.to == Swarm.you ? accent : fg
            let fade = f.t > 0.85 ? (1 - f.t) / 0.15 : 1
            circle(&ctx, at, 7, col.opacity(0.14 * fade))
            circle(&ctx, at, 3.25, col.opacity(fade))
        }

        // The members, each with its state on its shoulder.
        for (i, n) in nodes.values.sorted(by: { $0.name < $1.name }).enumerated() {
            let you = n.name == Swarm.you, lead = snap.member(n.name)?.isCoordinator == true
            let fill = you ? accent : lead ? fg : Theme.Palette.muted
            let ink = you ? Theme.Palette.primaryForeground : lead ? Theme.Surface.background : n.done ? Theme.Text.secondary : fg.opacity(0.85)
            circle(&ctx, n.p, n.r, fill)
            ctx.draw(Text(Swarm.initial(n.name)).font(.system(size: n.r * 0.82, weight: .semibold)).foregroundColor(ink), at: n.p)
            if !you { mark(&ctx, n, now: now, phase: Double(i) * 0.21) }
        }
        // Their names, over the lines: one that a line runs through all the
        // same is set on the page's own colour.
        func name(_ k: String) -> GraphicsContext.ResolvedText {
            ctx.resolve(Text(Swarm.displayName(k)).font(.system(size: 12, weight: .medium))
                .foregroundColor(nodes[k]?.state == "stopped" ? Theme.Text.secondary : fg.opacity(0.85)))
        }
        // By all of its lines, in a replay too, so no name moves in it.
        let labels = spots.at("\(s.info.id) \(s.etag) \(size) \(nodes.count)") {
            SwarmGraphMath.labels(nodes, s.edges, size) { name($0).measure(in: CGSize(width: 150, height: 20)) }
        }
        for (k, l) in labels {
            if l.crossed {
                ctx.fill(Path(roundedRect: l.at.insetBy(dx: -3, dy: -1), cornerRadius: 4), with: .color(Theme.Surface.background.opacity(0.9)))
            }
            ctx.draw(name(k), in: l.at)
        }
        if nodes.count <= 1 {
            ctx.draw(Text(String(localized: "swarm.noGraph", defaultValue: "Mentions between members show up here"))
                .font(.subheadline).foregroundColor(Theme.Text.secondary), at: CGPoint(x: size.width / 2, y: size.height - 40))
        }
    }

    /// A member's state, cut out of the page: a dot that breathes while it
    /// works, a tick once it is done (SwarmMark in the Members tab).
    private func mark(_ ctx: inout GraphicsContext, _ n: SwarmNode, now: Date, phase: Double) {
        let at = CGPoint(x: n.p.x + n.r * 0.7, y: n.p.y + n.r * 0.7)
        if n.done {
            circle(&ctx, at, 8, Theme.Surface.background)
            circle(&ctx, at, 6, Theme.Text.primary)
            var tick = Path()
            tick.move(to: CGPoint(x: at.x - 2.5, y: at.y + 0.2))
            tick.addLine(to: CGPoint(x: at.x - 0.6, y: at.y + 2.1))
            tick.addLine(to: CGPoint(x: at.x + 2.6, y: at.y - 1.7))
            ctx.stroke(tick, with: .color(Theme.Surface.background), style: StrokeStyle(lineWidth: 1.4, lineCap: .round, lineJoin: .round))
            return
        }
        let col = Swarm.stateColor(n.state)
        circle(&ctx, at, 5.75, Theme.Surface.background)
        if n.state == "working" && !reduceMotion {
            let v = Swarm.pulse(now, phase)
            circle(&ctx, at, 4 + 3.5 * v, col.opacity(0.22 * (1 - v)))
        }
        circle(&ctx, at, 3.75, col)
    }

    private func circle(_ ctx: inout GraphicsContext, _ c: CGPoint, _ r: CGFloat, _ color: Color) {
        ctx.fill(Path(ellipseIn: CGRect(x: c.x - r, y: c.y - r, width: 2 * r, height: 2 * r)), with: .color(color))
    }
}

import SwiftUI

// The top of the chat list: a strip of faces (Alma, the bots, the rooms)
// standing on the page, then Recents, Projects and GTD in a quiet line over
// the list they name. No cards, no rules, no fills: the user
// on what stood here before, "狗皮膏药似的", "一点都不精致".

enum ChatHome {
    /// The page's left edge: the computer's name, the first face, the
    /// titles, the chats and the search field all start on it.
    static let margin: CGFloat = 20
    /// One face's column, wider than the face: the first is moved left by
    /// the difference, to stand on the margin.
    static let faceColumn: CGFloat = 66
    static let face: CGFloat = 46
}

extension EnvironmentValues {
    /// What the list stands on: the ring round a face's dot is cut out of it.
    @Entry var chatPage: Color = Theme.Surface.background
    /// The disc behind a face (Alma, a room), and the line around the +.
    @Entry var faceDisc: Color = Theme.Personal.mascotDisc
    @Entry var faceRing: Color = Theme.Personal.hairline
}

/// What a face says at its corner.
enum FaceMark: Equatable, Sendable {
    case waiting, unread, working

    var color: Color {
        switch self {
        case .waiting: Theme.Status.waiting
        case .unread: Theme.Personal.blue
        case .working: Theme.Personal.teal
        }
    }

    var spoken: LocalizedStringKey {
        switch self {
        case .waiting: "Needs approval"
        case .unread: "Unread"
        case .working: "Working…"
        }
    }
}

/// The strip: scrolls sideways past the column's edge, where it fades out
/// instead of being cut.
struct FaceStrip<Content: View>: View {
    @ViewBuilder let content: () -> Content
    /// Scrolled off its start: the left edge fades too.
    @State private var moved = false

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(alignment: .top, spacing: 0) { content() }
                .padding(.leading, ChatHome.margin - (ChatHome.faceColumn - ChatHome.face) / 2)
                .padding(.trailing, 12)
                .onGeometryChange(for: Bool.self) { $0.frame(in: .scrollView(axis: .horizontal)).minX < -1 } action: { moved = $0 }
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .mask {
            HStack(spacing: 0) {
                LinearGradient(colors: [.black.opacity(moved ? 0 : 1), .black], startPoint: .leading, endPoint: .trailing).frame(width: 24)
                Color.black
                LinearGradient(colors: [.black, .clear], startPoint: .leading, endPoint: .trailing).frame(width: 24)
            }
            // The mark at a face's corner reaches past the row.
            .padding(.vertical, -6)
        }
    }
}

/// One face with its name under it. The button is the column, so the space
/// between two faces is a part of them. Held, it opens its own menu: a
/// `contextMenu` won't do, for a List gives its row one, the first in it,
/// and every face came up with Alma's.
struct FaceButton<Face: View, Items: View>: View {
    let name: String
    var mark: FaceMark?
    var picked = false
    /// The finger is down: its chat is made ready.
    var ready: @MainActor () -> Void = {}
    let action: () -> Void
    @ViewBuilder let face: () -> Face
    @ViewBuilder let menu: () -> Items
    @ScaledMetric(relativeTo: .caption) private var nameSize: CGFloat = 11.5

    var body: some View {
        Menu { menu() } label: {
            VStack(spacing: 5) {
                face()
                    .frame(width: 50, height: 48)
                    .overlay(alignment: .topTrailing) { if let mark { FaceDot(mark: mark) } }
                Text(name)
                    .font(.system(size: nameSize, weight: picked || mark == .unread || mark == .waiting ? .medium : .regular))
                    .foregroundStyle(picked || mark == .unread || mark == .waiting ? Theme.Text.primary : Theme.Text.secondary)
                    .lineLimit(1)
                    .padding(.horizontal, 3)
            }
            .frame(width: ChatHome.faceColumn)
            .contentShape(Rectangle())
        } primaryAction: {
            Haptics.selection()
            action()
        }
        .buttonStyle(FacePress())
        .beforeTap(ready)
        .accessibilityLabel(Text(name))
        .accessibilityValue(mark.map { Text($0.spoken) } ?? Text(verbatim: ""))
        .accessibilityAddTraits(picked ? [.isButton, .isSelected] : .isButton)
    }
}

private struct FacePress: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.95 : 1)
            .opacity(configuration.isPressed ? 0.8 : 1)
            .animation(.timingCurve(0.23, 1, 0.32, 1, duration: 0.14), value: configuration.isPressed)
    }
}

/// The dot at a face's corner, cut out of the page around it.
private struct FaceDot: View {
    @Environment(\.chatPage) private var page
    let mark: FaceMark

    var body: some View {
        Circle()
            .fill(mark.color)
            .frame(width: 11, height: 11)
            .padding(2.5)
            .background(Circle().fill(page))
            .offset(x: 1, y: -2)
            .transition(.opacity)
    }
}

/// A room: its members' faces together in one disc.
struct RoomFace: View {
    @Environment(\.faceDisc) private var disc
    let members: [BotRoomMember]

    var body: some View {
        let shown = Array(members.prefix(3))
        ZStack {
            Circle().fill(disc)
            ForEach(Array(shown.enumerated()), id: \.element.id) { i, m in
                BotAvatarCircle(avatar: m.avatar, fallback: m.slug, colorHex: m.color, size: Self.size(shown.count))
                    .offset(Self.place(i, of: shown.count))
            }
            if shown.isEmpty {
                Image(systemName: "number")
                    .font(.system(size: 17, weight: .medium))
                    .foregroundStyle(Theme.Text.secondary)
            }
        }
        .frame(width: ChatHome.face, height: ChatHome.face)
    }

    private static func size(_ count: Int) -> CGFloat { count == 1 ? 28 : 18 }

    /// One in the middle, two side by side, three as a triangle.
    private static func place(_ i: Int, of count: Int) -> CGSize {
        switch count {
        case 1: .zero
        case 2: CGSize(width: i == 0 ? -10 : 10, height: 0)
        default: [CGSize(width: 0, height: -9), CGSize(width: -9.5, height: 6.5), CGSize(width: 9.5, height: 6.5)][i]
        }
    }
}

/// The strip's end: a new bot or a new room. A dot says that bots have
/// proposed something, which its menu opens.
struct FaceAdd<Items: View>: View {
    @Environment(\.faceRing) private var ring
    var proposals = 0
    @ViewBuilder let items: () -> Items
    @ScaledMetric(relativeTo: .caption) private var nameSize: CGFloat = 11.5

    var body: some View {
        Menu { items() } label: {
            VStack(spacing: 5) {
                Circle()
                    .strokeBorder(ring, lineWidth: 1)
                    .frame(width: ChatHome.face, height: ChatHome.face)
                    .overlay { Image(systemName: "plus").font(.system(size: 17, weight: .regular)).foregroundStyle(Theme.Text.secondary) }
                    .frame(width: 50, height: 48)
                    .overlay(alignment: .topTrailing) { if proposals > 0 { FaceDot(mark: .waiting) } }
                Text("New")
                    .font(.system(size: nameSize))
                    .foregroundStyle(Theme.Text.secondary)
                    .lineLimit(1)
            }
            .frame(width: ChatHome.faceColumn)
            .contentShape(Rectangle())
        }
        .buttonStyle(FacePress())
        .accessibilityLabel(Text("New Bot or Room"))
        .accessibilityIdentifier("threadsNewBot")
    }
}

// MARK: Recents, Projects, GTD

/// The three layouts over the list. Every state has one size and one weight,
/// so a switch moves nothing: only the ink changes. A step under the chats'
/// own 16.5: at 23 semibold they were the page's one heavy thing (the user:
/// "这些文字太大了，增加了整个页面的粗糙感").
struct LayoutTitles<Trailing: View>: View {
    @Binding var selection: ThreadsLayout
    @ViewBuilder let trailing: () -> Trailing
    @ScaledMetric(relativeTo: .subheadline) private var size: CGFloat = 15

    var body: some View {
        HStack(spacing: 8) {
            // A narrow column beside a page, or large text: smaller, whole.
            ViewThatFits(in: .horizontal) {
                titles(size, gap: 18)
                titles(size * 0.86, gap: 16)
                titles(size * 0.72, gap: 13)
                titles(size * 0.6, gap: 10)
            }
            Spacer(minLength: 0)
            // Its room is there in every layout: where the titles have to be
            // smaller to fit beside it, they are so without it too.
            ZStack(alignment: .trailing) { trailing() }.frame(width: 44, height: 32)
        }
        .frame(minHeight: 32)
    }

    private func titles(_ size: CGFloat, gap: CGFloat) -> some View {
        HStack(spacing: gap) {
            ForEach(ThreadsLayout.allCases, id: \.self) { l in
                let on = l == selection
                Button {
                    guard !on else { return }
                    Haptics.selection()
                    selection = l
                } label: {
                    Text(l.label)
                        .font(.system(size: size, weight: .medium))
                        .foregroundStyle(on ? Theme.Text.primary : Theme.Text.unpicked)
                        .lineLimit(1)
                        .fixedSize()
                        .padding(.vertical, 6)
                        // To the middle of the gap on either side.
                        .contentShape(Rectangle().inset(by: -gap / 2))
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(on ? .isSelected : [])
                .accessibilityIdentifier("threadsLayout.\(l.rawValue)")
            }
        }
        .animation(.easeInOut(duration: 0.15), value: selection)
    }
}

// MARK: Marks

/// A chat at work: nine dots, a light going round them. Played by the
/// render server (FrameLoop), so a list of them costs the page nothing.
struct WorkingGrid: View {
    private static let around = [0, 1, 2, 5, 8, 7, 6, 3]
    private static let side: CGFloat = 14

    var body: some View {
        FrameLoop(clip: .init(name: "working.grid", side: Self.side, count: Self.around.count, period: 0.9) { cg, head in
            let dot: CGFloat = 3, gap: CGFloat = 2.5
            for i in 0..<9 {
                var alpha = 0.42
                if let k = Self.around.firstIndex(of: i) {
                    alpha = max(0.28, 1 - Double((head - k + Self.around.count) % Self.around.count) * 0.17)
                }
                cg.setFillColor(gray: 0, alpha: alpha)
                cg.fillEllipse(in: CGRect(x: CGFloat(i % 3) * (dot + gap), y: CGFloat(i / 3) * (dot + gap), width: dot, height: dot))
            }
        })
        .foregroundStyle(Theme.Text.primary.opacity(0.8))
        .accessibilityElement()
        .accessibilityLabel(Text("Working…"))
        .accessibilityAddTraits(.updatesFrequently)
    }
}

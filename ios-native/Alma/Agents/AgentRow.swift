import SwiftUI

/// The measures every row of the Agents list shares: one line, a mark at the
/// left, the title, and one thing at the right. Android: `AgentRowMetrics`.
enum AgentRowMetrics {
    /// The column the mark stands in the middle of: an agent's, a
    /// workspace's or a folder's, so that every title starts on one line.
    static let mark: CGFloat = 20
    static let gap: CGFloat = 11
    /// Where a title starts; an agent under its chat stands this far in.
    static var lead: CGFloat { mark + gap }
    /// An agent's logo in the column.
    static let logo: CGFloat = 17
    /// A row at the default text size, for guesses made without measuring.
    static let height: CGFloat = 44
}

/// Where a row keeps room for its fold button: before what the row says at
/// its end, so that the galaxies, dots and times of every row stand on one
/// line down the list. The button can't stand in the row itself, which is one
/// button: the row lays out a seat (`foldSeat`), and the button lies over it
/// (`foldButton`).
extension HorizontalAlignment {
    private enum FoldSeat: AlignmentID {
        static func defaultValue(in d: ViewDimensions) -> CGFloat { d[HorizontalAlignment.center] }
    }
    static let foldSeat = HorizontalAlignment(FoldSeat.self)
}

extension VerticalAlignment {
    private enum FoldSeat: AlignmentID {
        static func defaultValue(in d: ViewDimensions) -> CGFloat { d[VerticalAlignment.center] }
    }
    static let foldSeat = VerticalAlignment(FoldSeat.self)
}

extension View {
    /// The room a fold button takes in its row, given what the button draws.
    func foldSeat() -> some View {
        hidden()
            .accessibilityHidden(true)
            .alignmentGuide(HorizontalAlignment.foldSeat) { $0[HorizontalAlignment.center] }
            .alignmentGuide(VerticalAlignment.foldSeat) { $0[VerticalAlignment.center] }
    }

    /// Lays the row's fold button over its seat.
    func foldButton(@ViewBuilder _ button: () -> some View) -> some View {
        overlay(alignment: Alignment(horizontal: .foldSeat, vertical: .foldSeat), content: button)
    }
}

/// What stands at the left of a chat's row: in a list of every workspace's
/// chats, whose it is; within one, what runs it.
enum RowMark {
    case agent
    case workspace(icon: UIImage?, name: String)
}

/// What a chat's row says at its right: one thing, the most telling. Words
/// for one that waits on you leave no room for more; the galaxy of one at
/// work and the dot of one unread take the time's place.
struct RowSlot: Equatable {
    var pr = false, loop = false, time = false

    init(status: AgentStatus, note: RowNote?, hasPR: Bool, hasLoop: Bool, hasTime: Bool) {
        guard note == nil, status != .blocked else { return }
        pr = hasPR
        loop = hasLoop
        time = hasTime && !hasLoop && (status == .idle || status == .unknown)
    }
}

/// An agent's logo in the mark column; a terminal for a plain shell or an
/// agent this version doesn't know.
struct AgentRowMark: View {
    let agent: String?

    var body: some View {
        if let agent, let kind = AgentKind(rawValue: agent) {
            Image(kind.image)
                .resizable()
                .scaledToFit()
                .frame(width: AgentRowMetrics.logo, height: AgentRowMetrics.logo)
                .accessibilityLabel(kind.title)
        } else {
            Image(systemName: "terminal")
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(Theme.Text.secondary)
                .accessibilityLabel(agent.map { Text(verbatim: $0) } ?? Text("Terminal"))
        }
    }
}

/// A workspace in the mark column: the project's own logo, or its letter on
/// a quiet tile (`WorkspaceMark` is the one beside small type).
struct WorkspaceTile: View {
    let icon: UIImage?
    let name: String
    var size: CGFloat = AgentRowMetrics.mark

    var body: some View {
        picture
            .accessibilityElement()
            .accessibilityLabel(Text(verbatim: name))
    }

    @ViewBuilder
    private var picture: some View {
        if let icon {
            Image(uiImage: icon)
                .resizable()
                .interpolation(.high)
                .scaledToFit()
                .frame(width: size, height: size)
                .clipShape(RoundedRectangle(cornerRadius: size / 4, style: .continuous))
        } else {
            RoundedRectangle(cornerRadius: size / 4, style: .continuous)
                .fill(Theme.Surface.composer)
                .frame(width: size, height: size)
                .overlay {
                    Text(verbatim: WorkspaceFace.letter(name))
                        .font(.system(size: size * 0.55, weight: .semibold))
                        .foregroundStyle(Theme.Text.secondary)
                }
        }
    }

    @MainActor private static let drawn = NSCache<AnyObject, UIImage>()

    /// The same mark for a menu's row, which takes a picture only: a letter
    /// as a template, so that the menu inks it for light and dark.
    @MainActor static func menuImage(icon: UIImage?, name: String, size: CGFloat = 22) -> UIImage {
        let letter = WorkspaceFace.letter(name)
        let key: AnyObject = icon ?? ("\(letter)·\(size)" as NSString)
        if let done = drawn.object(forKey: key) { return done }
        let rect = CGRect(x: 0, y: 0, width: size, height: size)
        let image = UIGraphicsImageRenderer(size: rect.size).image { ctx in
            let shape = UIBezierPath(roundedRect: rect, cornerRadius: size / 4)
            if let icon {
                shape.addClip()
                ctx.cgContext.interpolationQuality = .high
                let k = min(size / max(icon.size.width, 1), size / max(icon.size.height, 1))
                let w = icon.size.width * k, h = icon.size.height * k
                icon.draw(in: CGRect(x: (size - w) / 2, y: (size - h) / 2, width: w, height: h))
            } else {
                UIColor.black.withAlphaComponent(0.12).setFill()
                shape.fill()
                let text = NSAttributedString(string: letter, attributes: [.font: UIFont.systemFont(ofSize: size * 0.55, weight: .semibold), .foregroundColor: UIColor.black])
                let s = text.size()
                text.draw(at: CGPoint(x: (size - s.width) / 2, y: (size - s.height) / 2))
            }
        }.withRenderingMode(icon == nil ? .alwaysTemplate : .alwaysOriginal)
        drawn.setObject(image, forKey: key)
        return image
    }
}

/// One line of the list: the mark, the title with its small marks, and what
/// it says at the right. With very large text that goes under the title,
/// which would be left no room beside it.
struct AgentRowLine<Mark: View, Marks: View, Slot: View, Under: View>: View {
    let title: String
    var strong = false
    @ViewBuilder var mark: Mark
    @ViewBuilder var marks: Marks
    @ViewBuilder var slot: Slot
    /// A second line, of the words a search found.
    @ViewBuilder var under: Under
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let big = typeSize.isAccessibilitySize
        let line = big ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4)) : AnyLayout(HStackLayout(spacing: 10))
        HStack(spacing: AgentRowMetrics.gap) {
            mark
                .frame(width: AgentRowMetrics.mark, height: AgentRowMetrics.mark)
            VStack(alignment: .leading, spacing: 2) {
                line {
                    HStack(spacing: 5) {
                        Text(title)
                            .font(.callout.weight(strong ? .medium : .regular))
                            .foregroundStyle(Theme.Text.primary)
                            .lineLimit(big ? 2 : 1)
                            .truncationMode(.tail)
                        marks
                            .fixedSize()
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    HStack(spacing: 9) { slot }
                }
                under
            }
        }
    }
}

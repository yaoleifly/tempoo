import SwiftUI

/// One row's strip of a card: the whole card's glass, drawn past the row
/// where the card goes on and cut at the row's edge, so a card of a
/// hundred rows needs only the rows in view. Today's page (postmortem/703)
/// and the running tasks (postmortem/729).
struct CardSlice: ViewModifier {
    let radius: CGFloat
    let first: Bool
    let last: Bool
    /// Past the corner, which a continuous curve starts well before its
    /// radius.
    private var over: CGFloat { -2 * radius }

    func body(content: Content) -> some View {
        content
            .padding(.horizontal, TodayMetrics.inset)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background {
                Color.clear
                    .personalGlass(RoundedRectangle(cornerRadius: radius, style: .continuous))
                    .padding(.top, first ? 0 : over)
                    .padding(.bottom, last ? 0 : over)
                    .clipped()
            }
    }
}

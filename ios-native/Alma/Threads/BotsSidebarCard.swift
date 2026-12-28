// Small pieces of the chat list: a bot at work, and the fade under the
// bottom search field.

import SwiftUI

/// Quiet teal pulse for an active bot, room, or working chat — unmistakably
/// alive, never mistaken for a stray grey punctuation dot.
struct BotActivityDot: View {
    var body: some View {
        BreathingDot(color: Theme.Personal.teal, size: 6.5, breathing: true)
    }
}

/// Smooth eased fade placed behind the floating bottom search capsule so
/// scrolling thread rows dissolve completely above the search bar instead
/// of ghosting behind the translucent search glass.
struct ListSearchBottomFade: View {
    let color: Color

    var body: some View {
        VStack(spacing: 0) {
            LinearGradient(
                stops: [
                    .init(color: color.opacity(0), location: 0),
                    .init(color: color.opacity(0.38), location: 0.35),
                    .init(color: color.opacity(0.82), location: 0.72),
                    .init(color: color, location: 1),
                ],
                startPoint: .top,
                endPoint: .bottom
            )
            .frame(height: 28)
            color
        }
        .padding(.top, -20)
        .padding(.bottom, -60)
        .ignoresSafeArea(edges: [.bottom, .horizontal])
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}

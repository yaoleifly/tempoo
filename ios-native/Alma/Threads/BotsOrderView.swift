// Arrange the bots. Unlike the projects' order (ProjectOrderView) this one is
// kept by the computer: its sidebar and every phone show the same.

import SwiftUI

extension AppModel {
    /// The computer answers, keeps an order of bots, and has two to arrange.
    var canOrderBots: Bool {
        status.isOnline && bots.arranged != nil && BotsSidebar.shownBots(bots.bots, hidingAlma: true).count > 1
    }
}

struct BotsOrderView: View {
    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @State private var errorText: String?

    /// The main bot is first everywhere, and no part of this.
    private var bots: [BotProfile] { BotsSidebar.shownBots(app.bots.bots, hidingAlma: true) }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    ForEach(bots) { bot in
                        HStack(spacing: 12) {
                            BotAvatarCircle(avatar: bot.avatar, fallback: bot.slug, colorHex: bot.color, size: 28)
                            Text(bot.name)
                                .foregroundStyle(Theme.Text.primary)
                                .lineLimit(1)
                                .frame(maxWidth: .infinity, alignment: .leading)
                        }
                        .listRowBackground(Theme.Surface.cell)
                    }
                    .onMove { from, to in
                        var ids = bots.map(\.id)
                        ids.move(fromOffsets: from, toOffset: to)
                        if ids != bots.map(\.id) { order(ids) }
                    }
                } footer: {
                    if let errorText { Text(errorText).foregroundStyle(Theme.Text.destructive) }
                }
                Section {
                    Button("Restore Default Order") { order([]) }
                        .disabled(app.bots.arranged != true)
                        .listRowBackground(Theme.Surface.cell)
                }
            }
            .environment(\.editMode, .constant(.active))
            .scrollContentBackground(.hidden)
            .background(Theme.Surface.grouped)
            .navigationTitle("Arrange Bots")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } }
            }
        }
        .presentationDetents([.medium, .large])
        .tint(Theme.accent)
    }

    private func order(_ ids: [String]) {
        Haptics.selection()
        errorText = nil
        withAnimation(Motion.snappy) {
            app.bots.order(ids, app.api) { why in withAnimation(Motion.snappy) { errorText = why } }
        }
    }
}

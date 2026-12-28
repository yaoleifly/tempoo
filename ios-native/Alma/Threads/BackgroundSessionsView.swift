// The chats Alma started on her own: dispatched background runs and herdr
// follow-ups (`metadata.personalRun`). They used to fill the main list
// with near-identical "herdr · <space>" rows; the list now keeps them one
// row away ("Background sessions") and they are all here, newest first.
// Favorite one and it goes back on the main list.

import SwiftUI

struct BackgroundSessionsView: View {
    @AppEnvironment private var app
    @State private var query = ""

    private var sessions: [ChatThread] {
        let q = query.trimmingCharacters(in: .whitespaces)
        let search = ChatSearch(q, projects: app.threadProjects)
        return app.threads
            .filter { $0.isBackgroundRun && !app.isFavorited($0) && $0.sidebarPinSlot == nil }
            .filter { q.isEmpty || search.finds($0) }
            .sorted { $0.updatedAt > $1.updatedAt }
    }

    var body: some View {
        List {
            if sessions.isEmpty {
                ContentUnavailableView(query.isEmpty ? "No background sessions" : "No results",
                                       systemImage: query.isEmpty ? "clock.arrow.circlepath" : "magnifyingglass",
                                       description: Text(query.isEmpty ? "Chats Alma starts for background tasks show up here." : "Try another search."))
                    .listRowBackground(Color.clear)
            } else {
                Section {
                    ForEach(sessions) { t in
                        NavigationLink(value: t.id) {
                            ThreadRow(thread: t, project: app.workspace(for: t)?.displayName, favoritePending: app.pendingFavorites[t.id])
                                .beforeTap { app.readyThread(t.id) }
                        }
                        .listRowInsets(EdgeInsets(top: 9, leading: Theme.Spacing.gutter, bottom: 9, trailing: Theme.Spacing.gutter))
                        .contextMenu {
                            Button { Task { await app.toggleFavorite(t) } } label: {
                                Label("Keep on Main List", systemImage: "star")
                            }
                            Button(role: .destructive) { Task { await app.deleteThread(t.id) } } label: { Label("Delete", systemImage: "trash") }
                        }
                        .swipeActions(edge: .trailing, allowsFullSwipe: true) {
                            Button(role: .destructive) {
                                Haptics.impact(.medium)
                                Task { await app.deleteThread(t.id) }
                            } label: { Label("Delete", systemImage: "trash") }
                            .tint(Theme.Swipe.destructive)
                        }
                        .swipeActions(edge: .leading) {
                            Button {
                                Haptics.selection()
                                Task { await app.toggleFavorite(t) }
                            } label: { Label("Favorite", systemImage: "star") }
                            .tint(Theme.Swipe.pin)
                        }
                    }
                } footer: {
                    Text("Chats Alma started for background tasks and herdr follow-ups. Favorite one to keep it on the main list.")
                }
            }
        }
        .listStyle(.insetGrouped)
        .environment(\.defaultMinListRowHeight, 0)
        .scrollContentBackground(.hidden)
        .background(Theme.Surface.grouped.ignoresSafeArea())
        .searchable(text: $query, prompt: "Search")
        .navigationTitle("Background Sessions")
        .navigationBarTitleDisplayMode(.inline)
    }
}

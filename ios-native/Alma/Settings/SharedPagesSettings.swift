// Settings → Shared web pages: the cards published from the active computer,
// each opening its share sheet, and the server they go to under a fold.

import SwiftUI
import UIKit

enum ShareServerURLValidator {
    /// Normalizes a user-entered share server URL. Empty resets to default ("").
    /// Returns nil when non-empty input is not a valid http:// or https:// URL with a host.
    static func normalize(_ raw: String) -> String? {
        var trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty { return "" }
        while trimmed.hasSuffix("/") { trimmed.removeLast() }
        guard let url = URL(string: trimmed),
              let scheme = url.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              let host = url.host, !host.isEmpty else {
            return nil
        }
        return trimmed
    }
}

struct SharedPagesSettings: View {
    @AppEnvironment private var app
    @State private var loading = false
    @State private var listError: String?
    @State private var activityURL: URL?
    @State private var managing: CardShareInfo?
    @State private var stopping: CardShareInfo?

    @State private var serverURLInput = ""
    @State private var tokenInput = ""
    @State private var savingConfig = false
    @State private var showsServer = false
    @State private var localConfigError: String?
    @State private var configSynced = false

    private var computer: String? { app.pairing?.id }
    private var backend: (any Backend)? { app.api?.backend }

    var body: some View {
        let store = CardShareStore.shared
        let items = store.sortedShares(for: computer)
        let config = store.config(for: computer)
        let configError = localConfigError ?? store.configError(for: computer)

        List {
            Section {
                if loading && items.isEmpty && !store.isLoaded(computer: computer) {
                    ProgressView().frame(maxWidth: .infinity)
                } else if items.isEmpty {
                    if listError == nil {
                        VStack(alignment: .leading, spacing: SettingsGrid.subtitleGapY) {
                            Text("No shared web pages yet")
                            Text("Share an interactive card from a chat to publish it as a web link.")
                                .font(.footnote)
                                .foregroundStyle(Theme.Text.secondary)
                        }
                    }
                } else {
                    ForEach(items) { share in
                        shareRow(share)
                            .swipeActions(edge: .trailing) {
                                Button("Stop sharing", role: .destructive) { stopping = share }
                                    .tint(Theme.Swipe.destructive)
                            }
                            .contextMenu { shareMenu(share) }
                    }
                }
                if let listError {
                    Text(listError).foregroundStyle(Theme.Text.destructive)
                }
            }

            Section {
                FoldRow("Share server", isExpanded: $showsServer) {
                    TextField(config?.defaultShareServerUrl ?? CardShareConfig.defaultURL, text: $serverURLInput)
                        .keyboardType(.URL)
                        .autocorrectionDisabled()
                        .textInputAutocapitalization(.never)
                        .submitLabel(.done)
                        .onSubmit { saveServerConfig() }
                        .accessibilityLabel("Server URL")
                        .accessibilityIdentifier("sharedPages.serverUrl")
                    SecureField(config?.hasToken == true ? "••••••••" : String(localized: "API token (optional)"), text: $tokenInput)
                        .textContentType(.password)
                        .autocorrectionDisabled()
                        .textInputAutocapitalization(.never)
                        .submitLabel(.done)
                        .onSubmit { saveServerConfig() }
                        .accessibilityLabel("API token")
                        .accessibilityIdentifier("sharedPages.apiToken")
                    if hasConfigChanges(config) {
                        Button("Save") { saveServerConfig() }
                            .disabled(savingConfig)
                            .accessibilityIdentifier("sharedPages.saveConfig")
                    } else if config?.shareServerUrl.isEmpty == false || config?.hasToken == true {
                        Button("Reset to default", role: .destructive) { resetServerConfig() }
                            .disabled(savingConfig)
                            .accessibilityIdentifier("sharedPages.resetConfig")
                    }
                    if let configError {
                        Text(configError).foregroundStyle(Theme.Text.destructive)
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .background(Theme.Surface.grouped)
        .listRowBackground(Theme.Surface.cell)
        .navigationTitle("Shared web pages")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Button {
                    Task { await reload() }
                } label: {
                    if store.isRefreshing(computer: computer) {
                        ProgressView().controlSize(.small)
                    } else {
                        Label("Refresh", systemImage: "arrow.clockwise")
                    }
                }
                .disabled(store.isRefreshing(computer: computer) || backend == nil)
                .accessibilityLabel(Text("Refresh"))
            }
        }
        .refreshable {
            await reload()
        }
        .task(id: computer) {
            configSynced = false
            await reload()
        }
        .sheet(item: $managing) { share in
            WidgetShareManageSheet(
                title: displayTitle(share),
                sourceKey: share.sourceKey,
                computer: computer,
                backend: backend,
                hasUpdate: share.hasUpdate(),
                onUpdate: nil,
                onSystemShare: { url in
                    managing = nil
                    activityURL = url
                }
            )
            .presentationDetents([.medium, .large])
        }
        .sheet(item: Binding(
            get: { activityURL.map { ExportedFiles(urls: [$0]) } },
            set: { if $0 == nil { activityURL = nil } }
        )) { item in
            ActivitySheet(urls: item.urls)
        }
        .confirmationDialog(
            String(localized: "Stop sharing \"\(stopping.map(displayTitle) ?? "")\"?"),
            isPresented: Binding(get: { stopping != nil }, set: { if !$0 { stopping = nil } }),
            titleVisibility: .visible,
            presenting: stopping
        ) { share in
            Button("Stop sharing", role: .destructive) {
                guard let b = backend else { return }
                Task {
                    let ok = await CardShareStore.shared.unshare(
                        backend: b,
                        computer: computer,
                        sourceKey: share.sourceKey,
                        slug: share.slug
                    )
                    Haptics.notify(ok ? .success : .error)
                }
            }
        } message: { _ in
            Text("Anyone with the link will no longer be able to view this page.")
        }
    }

    private func displayTitle(_ share: CardShareInfo) -> String {
        let t = share.title.trimmingCharacters(in: .whitespacesAndNewlines)
        return t.isEmpty ? String(localized: "Interactive card") : t
    }

    /// The page's name over one quiet line; the sheet it opens has the rest.
    private func shareRow(_ share: CardShareInfo) -> some View {
        let store = CardShareStore.shared
        return Button {
            Haptics.selection()
            managing = share
        } label: {
            HStack(spacing: SettingsGrid.inlineGapX) {
                VStack(alignment: .leading, spacing: SettingsGrid.subtitleGapY) {
                    Text(displayTitle(share))
                        .foregroundStyle(Theme.Text.primary)
                        .lineLimit(1)
                    Text(CardShareFormat.about(share))
                        .font(.footnote)
                        .foregroundStyle(Theme.Text.secondary)
                    if let error = store.error(for: share.sourceKey, computer: computer) {
                        Text(error)
                            .font(.footnote)
                            .foregroundStyle(Theme.Text.destructive)
                    }
                }
                Spacer(minLength: 0)
                if store.isBusy(share.sourceKey, computer: computer) {
                    ProgressView().controlSize(.small)
                } else {
                    Image(systemName: "chevron.right")
                        .font(.footnote.weight(.semibold))
                        .foregroundStyle(.tertiary)
                }
            }
            .contentShape(Rectangle())
        }
    }

    @ViewBuilder
    private func shareMenu(_ share: CardShareInfo) -> some View {
        Button {
            UIPasteboard.general.string = share.shareUrl
            Haptics.notify(.success)
        } label: { Label("Copy Link", systemImage: "doc.on.doc") }
        if let url = URL(string: share.shareUrl) {
            Button { activityURL = url } label: { Label("Share", systemImage: "square.and.arrow.up") }
            Button { UIApplication.shared.open(url) } label: { Label("Open", systemImage: "safari") }
        }
        Button(role: .destructive) { stopping = share } label: { Label("Stop sharing", systemImage: "trash") }
    }

    private func hasConfigChanges(_ config: CardShareConfig?) -> Bool {
        serverURLInput.trimmingCharacters(in: .whitespacesAndNewlines) != (config?.shareServerUrl ?? "") || !tokenInput.isEmpty
    }

    private func reload() async {
        guard let b = backend else {
            listError = RelayError.notConnected.localizedDescription
            return
        }
        loading = true
        defer { loading = false }

        async let sharesErr = CardShareStore.shared.refresh(backend: b, computer: computer)
        async let loadedConfig = CardShareStore.shared.loadConfig(backend: b, computer: computer)
        listError = await sharesErr
        if let cfg = await loadedConfig, !configSynced {
            serverURLInput = cfg.shareServerUrl
            tokenInput = ""
            configSynced = true
        }
    }

    private func saveServerConfig() {
        guard let b = backend else {
            localConfigError = RelayError.notConnected.localizedDescription
            return
        }
        guard let normalized = ShareServerURLValidator.normalize(serverURLInput) else {
            localConfigError = String(localized: "Enter a valid http:// or https:// URL.")
            Haptics.notify(.error)
            return
        }
        localConfigError = nil
        savingConfig = true
        let token = tokenInput.trimmingCharacters(in: .whitespacesAndNewlines)

        Task {
            defer { savingConfig = false }
            if let updated = await CardShareStore.shared.saveConfig(
                backend: b,
                computer: computer,
                shareServerUrl: normalized,
                shareToken: token.isEmpty ? nil : token,
                clearToken: false
            ) {
                serverURLInput = updated.shareServerUrl
                tokenInput = ""
                configSynced = true
                Haptics.notify(.success)
            } else {
                Haptics.notify(.error)
            }
        }
    }

    private func resetServerConfig() {
        guard let b = backend else {
            localConfigError = RelayError.notConnected.localizedDescription
            return
        }
        localConfigError = nil
        savingConfig = true
        let hadToken = CardShareStore.shared.config(for: computer)?.hasToken == true

        Task {
            defer { savingConfig = false }
            if let updated = await CardShareStore.shared.saveConfig(
                backend: b,
                computer: computer,
                shareServerUrl: "",
                shareToken: nil,
                clearToken: hadToken
            ) {
                serverURLInput = updated.shareServerUrl
                tokenInput = ""
                configSynced = true
                Haptics.notify(.success)
            } else {
                Haptics.notify(.error)
            }
        }
    }
}

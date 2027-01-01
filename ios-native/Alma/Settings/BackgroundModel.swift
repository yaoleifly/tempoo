// Settings → Tool Model, and Live translation → Model: the computer's two
// models that work behind the chats. They could only be set on the computer,
// so with the phone alone a slow or unpaid tool model stayed as it was
// (Discord: ajian).

import SwiftUI

enum BackgroundModel: String, Sendable {
    /// Titles, memory and the other background tasks (desktop Settings →
    /// General → Models → Tool Model). None set: the computer picks one.
    case tool
    /// Agents' replies in the reader's language. None set: the tool model.
    case translation

    /// The settings group that holds it, as "model".
    var group: String { self == .tool ? "toolModel" : "liveTranslation" }

    var title: String {
        self == .tool ? String(localized: "Tool model") : String(localized: "Model")
    }

    /// The page's own title, away from the section that gives "Model" its
    /// meaning.
    var pageTitle: String {
        self == .tool ? title : String(localized: "Live translation")
    }

    /// The page's first row and the setting's value when none is set.
    var none: String {
        self == .tool ? String(localized: "Automatic") : String(localized: "Tool model")
    }

    /// What PUT /api/settings sends: that one key, so the group's others
    /// (the translation's languages) stay. "" is none, as on the desktop.
    func body(_ id: String?) -> JSONValue {
        .object([group: .object(["model": .string(id ?? "")])])
    }

    /// The setting's value in the settings list.
    func value(in settings: AppSettings, models: [ModelInfo]) -> String {
        settings.backgroundModel(self).map { Self.name($0, in: models) } ?? none
    }

    /// A model's name, or its id without the provider when the phone doesn't
    /// list it: the computer also offers models its chats don't.
    static func name(_ id: String, in models: [ModelInfo]) -> String {
        if let m = models.first(where: { $0.id == id }) { return ModelPickerView.rowText(m, shared: []).title }
        guard let colon = id.firstIndex(of: ":"), id.index(after: colon) < id.endIndex else { return id }
        return String(id[id.index(after: colon)...])
    }

    /// An ACP agent answers chats only (desktop a2PickModels).
    static func offered(_ models: [ModelInfo]) -> [ModelInfo] { models.filter { !$0.agent } }
}

struct BackgroundModelPicker: View {
    let kind: BackgroundModel
    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    var body: some View {
        let offered = BackgroundModel.offered(app.models)
        let shared = ModelPickerView.sharedNames(offered)
        let current = app.settings.backgroundModel(kind)
        let groups = ModelPickerView.groups(offered, favorites: app.settings.favoriteModels, query: query)
        List {
            if query.isEmpty {
                Section {
                    row(kind.none, detail: standIn, chosen: current == nil) { pick(nil) }
                        .accessibilityIdentifier("backgroundModel.none")
                    if let current, !offered.contains(where: { $0.id == current }) {
                        row(BackgroundModel.name(current, in: app.models), detail: nil, chosen: true) { dismiss() }
                    }
                } footer: {
                    if offered.isEmpty, !app.models.isEmpty {
                        Text("ACP agents can't run background tasks. Add an API provider to pick a tool model.")
                    }
                }
            }
            ForEach(groups, id: \.key) { group in
                Section(group.title) {
                    ForEach(group.models) { m in
                        let text = ModelPickerView.rowText(m, shared: shared)
                        row(text.title, detail: text.detail, chosen: m.id == current) { pick(m.id) }
                    }
                }
            }
        }
        .overlay {
            if groups.isEmpty, !query.isEmpty { ContentUnavailableView.search(text: query) }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .background(Theme.Surface.grouped)
        .searchable(text: $query, prompt: "Search models")
        .navigationTitle(kind.pageTitle)
        .navigationBarTitleDisplayMode(.inline)
        .task {
            LiveTranslator.shared.refreshModel()
            await app.refreshModels()
            await app.refreshSettings()
        }
    }

    /// The model that works while none is set here, where the computer says
    /// (GET /api/translate/live/model follows the same order).
    private var standIn: String? {
        guard let live = LiveTranslator.shared.model, let id = live.model, !id.isEmpty else { return nil }
        guard live.from == "toolModelAuto" || (kind == .translation && live.from == "toolModel") else { return nil }
        return BackgroundModel.name(id, in: app.models)
    }

    private func pick(_ id: String?) {
        Haptics.selection()
        if id != app.settings.backgroundModel(kind) { app.setBackgroundModel(kind, id) }
        dismiss()
    }

    private func row(_ title: String, detail: String?, chosen: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: SettingsGrid.rowGapX) {
                VStack(alignment: .leading, spacing: SettingsGrid.sampleGapY) {
                    Text(title)
                        .font(.body)
                        .foregroundStyle(Theme.Text.primary)
                        .lineLimit(2)
                    if let detail {
                        Text(detail)
                            .font(.caption)
                            .foregroundStyle(Theme.Text.secondary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                }
                Spacer(minLength: SettingsGrid.trailingMinX)
                Image(systemName: "checkmark")
                    .font(.body.weight(.semibold))
                    .foregroundStyle(Theme.accent)
                    .opacity(chosen ? 1 : 0)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(chosen ? .isSelected : [])
    }
}

/// The setting's row: its name, what it is set to, and the list behind it.
struct BackgroundModelRow: View {
    let kind: BackgroundModel
    @AppEnvironment private var app

    var body: some View {
        NavigationLink {
            BackgroundModelPicker(kind: kind)
        } label: {
            LabeledContent(kind.title) {
                Text(app.settingsKnown ? kind.value(in: app.settings, models: app.models) : "")
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .accessibilityIdentifier("settings.model.\(kind.rawValue)")
    }
}

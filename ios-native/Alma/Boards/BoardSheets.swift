// The board's forms: a new card, a card's page, and a board's settings.
// Each shows what is set often; where a chat opens and which agent runs it
// fold under Advanced, since the board already says both.

import SwiftUI

// MARK: - Place and agent

/// The coding agents a board can start (all Herdr coding agents).
private let boardAgents: [AgentKind] = AgentKind.allCases

/// Where chats open: one of herdr's workspaces, or a folder when none is
/// picked. A value herdr doesn't list (a folder, an old label) stays a choice.
private struct BoardPlaceFields: View {
    @AppEnvironment private var app
    /// `BoardModelRules.place`: its name, and its folder when known.
    @Binding var workspace: String
    @Binding var folder: String
    /// The choice for "nothing set here": the board's place, or none.
    let inherit: LocalizedStringKey

    var body: some View {
        let snapshot = app.agents(on: app.boards.computer)?.snapshot
        let choices = BoardModelRules.places(in: snapshot)
        let now = BoardModelRules.placeNow(workspace, in: snapshot)
        Picker("Workspace", selection: Binding(get: { now }, set: { workspace = $0 })) {
            Text(inherit).tag("")
            ForEach(choices) { Text($0.title).tag($0.id) }
            if !now.isEmpty, !choices.contains(where: { $0.id == now }) {
                Text(BoardModelRules.split(now).workspace).tag(now)
            }
        }
        if workspace.isEmpty {
            TextField("Folder", text: $folder, prompt: Text("~/projects/app"))
                .font(.body.monospaced())
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
        }
    }
}

private struct BoardAgentPicker: View {
    @Binding var agent: String
    let inherit: LocalizedStringKey

    var body: some View {
        Picker("Agent", selection: $agent) {
            Text(inherit).tag("")
            ForEach(boardAgents) { agent in Label { Text(agent.title) } icon: { agent.menuIcon }.tag(agent.rawValue) }
        }
    }
}

/// The model a board or card starts its agent on (`--model`): empty uses the
/// board's model (on a card running the board's agent) or the agent's own
/// default. Prefetches `GET /api/herdr/models?agent=` so the row resolves
/// labels and the picker opens immediately.
private struct BoardModelField: View {
    @AppEnvironment private var app
    let agent: String
    /// The folder it would start in, "" when unknown.
    let cwd: String
    let inheritedModel: String?
    let inheritTitle: String
    @Binding var model: String

    private var catalog: AgentLaunch? { app.boards.launch(agent, cwd: cwd) }

    var body: some View {
        NavigationLink {
            BoardModelPicker(agent: agent, cwd: cwd, inheritedModel: inheritedModel, inheritTitle: inheritTitle, selection: $model)
        } label: {
            LabeledContent("Model") {
                Text(BoardModelRules.displayName(model: model, inheritedModel: inheritedModel, inheritLabel: inheritTitle, catalog: catalog))
                    .foregroundStyle(Theme.Text.secondary)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .task(id: [agent, cwd]) {
            // A folder being typed: ask for the one it settles on.
            if !cwd.isEmpty, catalog == nil {
                try? await Task.sleep(for: .milliseconds(350))
                if Task.isCancelled { return }
            }
            await app.boards.loadModels(agent: agent, cwd: cwd, api: app.boardsAPI)
        }
    }
}

/// The thinking level a card's agent starts on (its effort flag): empty is
/// the agent's or model's own. Offers the levels the effective model takes,
/// and hides while it takes none (desktop: bdEffortField; Discord: Taichi94).
private struct BoardEffortField: View {
    @AppEnvironment private var app
    let agent: String
    let cwd: String
    /// The model the card starts on: its own, else the board's; nil = the agent's default.
    let model: String?
    @Binding var effort: String

    private var catalog: AgentLaunch? { app.boards.launch(agent, cwd: cwd) }

    private var levels: [String] {
        guard let catalog else { return [] }
        var out = catalog.efforts(for: model)
        if !effort.isEmpty, !out.contains(effort) { out.append(effort) }
        return out
    }

    var body: some View {
        Group {
            if !levels.isEmpty {
                Picker("Thinking effort", selection: $effort) {
                    Text("Default").tag("")
                    ForEach(levels, id: \.self) { Text(AgentLaunch.effortName($0)).tag($0) }
                }
            }
        }
        .onChange(of: [agent, model ?? "", catalog == nil ? "" : "loaded"]) {
            effort = Self.kept(effort, agent: agent, model: model, catalog: catalog)
        }
    }

    /// `effort` while the agent and model take it; "" once the catalog says
    /// they don't (it stays while the catalog is unknown).
    static func kept(_ effort: String, agent: String, model: String?, catalog: AgentLaunch?) -> String {
        guard !effort.isEmpty, let catalog, !catalog.efforts(for: model).contains(effort) else { return effort }
        return ""
    }
}

/// Searchable list of models returned by `GET /api/herdr/models?agent=`, plus
/// a default option and custom model ID entry (for unlisted models or hosts
/// without a model catalog).
private struct BoardModelPicker: View {
    @AppEnvironment private var app
    let agent: String
    /// The folder it would start in, "" when unknown.
    let cwd: String
    let inheritedModel: String?
    let inheritTitle: String
    @Binding var selection: String

    @Environment(\.dismiss) private var dismiss
    @State private var loading = false
    @State private var query = ""
    @State private var typing = false
    @State private var typed = ""

    private var catalog: AgentLaunch? { app.boards.launch(agent, cwd: cwd) }
    private var long: Bool {
        guard let catalog else { return false }
        return catalog.models.count > 12 || catalog.sections.count > 1
    }

    var body: some View {
        ScrollViewReader { proxy in
            list
                .onAppear {
                    if long, let picked = Optional(selection).trimmedNonEmpty {
                        let target = catalog?.listed(picked)?.id ?? picked
                        proxy.scrollTo(target, anchor: .center)
                    }
                }
        }
        .clearOnGlass()
        .navigationTitle("Model")
        .navigationBarTitleDisplayMode(.inline)
        .task(id: [agent, cwd]) {
            guard catalog == nil else { return }
            loading = true
            defer { loading = false }
            await app.boards.loadModels(agent: agent, cwd: cwd, api: app.boardsAPI)
        }
        .alert("Custom model", isPresented: $typing) {
            TextField("Model ID", text: $typed)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            Button("Use") {
                let id = typed.trimmingCharacters(in: .whitespacesAndNewlines)
                guard BoardModelRules.validModel(id) else { return }
                choose(id)
            }
            .disabled(!BoardModelRules.validModel(typed))
            Button("Cancel", role: .cancel) {}
        }
    }

    @ViewBuilder
    private var list: some View {
        let q = query.trimmingCharacters(in: .whitespaces)
        let sections = (catalog?.sections ?? []).compactMap { s -> (group: String?, models: [AgentLaunchModel])? in
            let ms = s.models.filter { AgentLaunch.matches($0, q) }
            return ms.isEmpty ? nil : (s.group, ms)
        }
        let picked = Optional(selection).trimmedNonEmpty
        let pickedListed = picked.flatMap { catalog?.listed($0)?.id }
        let typedID = q.isEmpty || catalog?.model(q) != nil || !BoardModelRules.validModel(q) ? nil : q
        let rows = List {
            if q.isEmpty {
                Section {
                    row(BoardModelRules.defaultRowLabel(inheritedModel: inheritedModel, inheritLabel: inheritTitle, catalog: catalog),
                        id: nil, description: nil, checked: picked == nil) {
                        choose("")
                    }
                    if let m = picked, pickedListed == nil {
                        let name = HerdrAgentSettings.displayName(m)
                        row(name, id: name == m ? nil : m, description: nil, checked: true, mono: name == m) {
                            dismiss()
                        }
                        .id(m)
                    }
                }
            }
            if loading && (catalog?.models.isEmpty ?? true) {
                Section {
                    ProgressView().frame(maxWidth: .infinity)
                }
            }
            ForEach(sections, id: \.group) { s in
                Section {
                    ForEach(s.models) { m in
                        row(m.name,
                            id: m.label == nil || m.label == m.id ? nil : m.id,
                            description: m.description,
                            checked: m.id == pickedListed || m.id == picked) {
                            choose(m.id)
                        }
                    }
                } header: {
                    if let g = s.group {
                        Text(g)
                            .font(.footnote.weight(.medium))
                            .foregroundStyle(Theme.Text.secondary)
                            .textCase(nil)
                    }
                }
            }
            if let typedID {
                Section {
                    row("\(String(localized: "Use")) “\(typedID)”", id: nil, description: nil, checked: false) {
                        choose(typedID)
                    }
                }
            } else if !long {
                Section {
                    row(String(localized: "Custom model…"), id: nil, description: nil, checked: false) {
                        typed = pickedListed == nil ? (picked ?? "") : ""
                        typing = true
                    }
                }
            }
            if !q.isEmpty && sections.isEmpty && typedID == nil {
                Section {
                    Text("No results")
                        .foregroundStyle(Theme.Text.secondary)
                }
            }
        }
        .listStyle(.insetGrouped)
        if long {
            rows.searchable(text: $query, placement: .navigationBarDrawer(displayMode: .always), prompt: "Search models")
        } else {
            rows
        }
    }

    private func choose(_ value: String) {
        Haptics.selection()
        selection = value
        dismiss()
    }

    private func row(_ name: String, id: String?, description: String?, checked: Bool, mono: Bool = false, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(name)
                        .font(mono ? .body.monospaced() : .body)
                        .foregroundStyle(Theme.Text.primary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    if let id {
                        Text(id)
                            .font(.caption.monospaced())
                            .foregroundStyle(Theme.Text.secondary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                    if let description {
                        Text(description)
                            .font(.footnote)
                            .foregroundStyle(Theme.Text.secondary)
                            .lineLimit(2)
                    }
                }
                Spacer(minLength: 8)
                if checked {
                    Image(systemName: "checkmark")
                        .font(.body.weight(.semibold))
                        .foregroundStyle(Theme.accent)
                }
            }
            .contentShape(Rectangle())
        }
        .foregroundStyle(Theme.Text.primary)
    }
}

// MARK: - New card

struct BoardCardSheet: View {
    @AppEnvironment private var app
    let board: Board
    let added: () -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var title = ""
    @State private var detail = ""
    @State private var workspace = ""
    @State private var folder = ""
    @State private var agent = ""
    @State private var model = ""
    @State private var effort = ""
    @State private var advanced = false
    @State private var saving = false
    @State private var error: String?
    @FocusState private var titleFocused: Bool

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Title", text: $title, axis: .vertical)
                        .lineLimit(1...3)
                        .focused($titleFocused)
                    TextField("What to do", text: $detail, axis: .vertical)
                        .lineLimit(4...12)
                }
                Section {
                    FoldRow("Advanced", isExpanded: $advanced) {
                        BoardPlaceFields(workspace: $workspace, folder: $folder, inherit: "Board’s")
                        BoardAgentPicker(agent: agentBinding, inherit: "Board’s")
                        BoardModelField(
                            agent: BoardModelRules.effectiveAgent(card: agent, board: board.agent),
                            cwd: startFolder,
                            inheritedModel: BoardModelRules.inheritedModel(cardAgent: agent, board: board),
                            inheritTitle: BoardModelRules.inheritsBoard(cardAgent: agent, boardAgent: board.agent)
                                ? String(localized: "Board’s")
                                : String(localized: "Default"),
                            model: $model
                        )
                        BoardEffortField(
                            agent: BoardModelRules.effectiveAgent(card: agent, board: board.agent),
                            cwd: startFolder,
                            model: Optional(model).trimmedNonEmpty ?? BoardModelRules.inheritedModel(cardAgent: agent, board: board),
                            effort: $effort
                        )
                    }
                }
                if let error {
                    Section { Text(error).foregroundStyle(Theme.Text.destructive) }
                }
            }
            .clearOnGlass()
            .navigationTitle("New Card")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    if saving {
                        ProgressView()
                    } else {
                        Button("Add", action: add)
                            .fontWeight(.semibold)
                            .disabled(title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }
                }
            }
            .interactiveDismissDisabled(saving || !title.isEmpty)
            .onAppear { titleFocused = true }
        }
        .presentationDetents([.medium, .large])
    }

    private var agentBinding: Binding<String> {
        Binding(
            get: { agent },
            set: { next in
                let was = BoardModelRules.effectiveAgent(card: agent, board: board.agent)
                let now = BoardModelRules.effectiveAgent(card: next, board: board.agent)
                agent = next
                if was != now { model = ""; effort = "" }
            }
        )
    }

    /// Where the card's agent would start.
    private var startFolder: String {
        BoardModelRules.folder(workspace: workspace, folder: folder, board: board, in: app.agents(on: app.boards.computer)?.snapshot)
    }

    private func add() {
        var fields: [String: JSONValue] = ["title": .string(title.trimmingCharacters(in: .whitespacesAndNewlines))]
        let body = detail.trimmingCharacters(in: .whitespacesAndNewlines)
        if !body.isEmpty { fields["body"] = .string(body) }
        if !workspace.isEmpty {
            fields.merge(BoardModelRules.fields(workspace)) { $1 }
        } else if let f = Optional(folder).trimmedNonEmpty {
            fields["cwd"] = .string(f)
        }
        if !agent.isEmpty { fields["agent"] = .string(agent) }
        if let m = Optional(model).trimmedNonEmpty { fields["model"] = .string(m) }
        let ag = BoardModelRules.effectiveAgent(card: agent, board: board.agent)
        let lv = BoardEffortField.kept(effort, agent: ag, model: Optional(model).trimmedNonEmpty ?? BoardModelRules.inheritedModel(cardAgent: agent, board: board), catalog: app.boards.launch(ag, cwd: startFolder))
        if !lv.isEmpty { fields["reasoningEffort"] = .string(lv) }
        saving = true
        error = nil
        Task {
            defer { saving = false }
            do {
                try await app.boards.addCard(.object(fields), api: app.boardsAPI)
                Haptics.notify(.success)
                added()
                dismiss()
            } catch {
                Haptics.notify(.error)
                withAnimation(Motion.snappy) { self.error = error.localizedDescription }
            }
        }
    }
}

// MARK: - Card

/// A card's page: its task to edit, what its chat is doing and said last,
/// and what can be done with it from where it stands.
struct BoardCardDetail: View {
    @AppEnvironment private var app
    let cardID: String
    /// Opens the card's chat once this sheet is gone.
    let openChat: (String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var title = ""
    @State private var detail = ""
    @State private var workspace = ""
    @State private var folder = ""
    @State private var agent = ""
    @State private var model = ""
    @State private var effort = ""
    @State private var loaded = false
    @State private var editingDetail = false
    @State private var advanced = false
    @State private var note = ""
    @State private var busy = false
    @State private var error: String?
    @State private var confirmingDelete = false
    @State private var lightbox = Lightbox()

    private var card: BoardCard? { app.boards.card(cardID) }

    var body: some View {
        NavigationStack {
            Group {
                if let card {
                    form(card)
                } else {
                    ContentUnavailableView("This card is gone", systemImage: "rectangle.slash")
                }
            }
            .navigationTitle(card?.column.title ?? "")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    if busy {
                        ProgressView()
                    } else {
                        Button("Done", action: save).fontWeight(.semibold)
                    }
                }
            }
            .alert("Delete this card?", isPresented: $confirmingDelete) {
                Button("Delete", role: .destructive, action: delete)
                Button("Cancel", role: .cancel) {}
            } message: {
                Text(card?.chat == nil ? "It is removed from the board." : "It is removed from the board. Its chat stays open.")
            }
        }
        .environment(lightbox)
        .fullScreenCover(item: $lightbox.item) { item in
            ImageLightboxView(item: item, dismiss: { lightbox.item = nil })
                .environment(app)
        }
        .presentationDetents([.large])
        .onAppear(perform: load)
    }

    @ViewBuilder
    private func form(_ card: BoardCard) -> some View {
        Form {
            Section {
                TextField("Title", text: $title, axis: .vertical)
                    .lineLimit(1...4)
                    .font(.headline)
                // Markdown, as the chat draws it; its source behind a pencil
                // (BoardText.swift, X: @JonahFu).
                BoardCardText(text: $detail, editing: $editingDetail)
            }
            BoardAttachmentsSection(card: card, lightbox: lightbox)
            // Board issue sync (X: @JonahFu)
            if let issue = card.issue, let url = issue.url {
                Section {
                    Link(destination: url) {
                        HStack {
                            Text(verbatim: issue.tag).monospacedDigit()
                                .strikethrough(issue.closed)
                            Spacer(minLength: 8)
                            Text(verbatim: issue.remote.repo)
                                .foregroundStyle(Theme.Text.secondary)
                                .lineLimit(1)
                        }
                    }
                }
            }
            // A card waiting on you says so where its chat is, and the one
            // button there answers it.
            if let e = card.error {
                Section {
                    Label(e, systemImage: "exclamationmark.triangle.fill")
                        .foregroundStyle(Theme.Text.destructive)
                }
            }
            if let chat = card.chat {
                Section("Chat") {
                    HStack(spacing: 10) {
                        if card.needsYou {
                            NeedsYouBadge()
                        } else {
                            BoardChatLine(card: card, detailed: false, font: .subheadline)
                        }
                        Spacer(minLength: 0)
                        if card.chatState != .closed {
                            Button(card.needsYou ? "Answer in Chat" : "Open Chat") { leave(to: chat.paneId) }
                        }
                    }
                    if let turn = chat.title {
                        Text(turn).foregroundStyle(Theme.Text.secondary)
                    }
                }
            }
            if let reply = card.lastReply {
                Section("Last Reply") {
                    MarkdownText(text: reply.trimmingCharacters(in: .whitespacesAndNewlines))
                        .equatable()
                }
            }
            actions(card)
            if card.column == .todo {
                let board = app.boards.board
                Section {
                    FoldRow("Advanced", isExpanded: $advanced) {
                        BoardPlaceFields(workspace: $workspace, folder: $folder, inherit: "Board’s")
                        BoardAgentPicker(agent: agentBinding(boardAgent: board?.agent), inherit: "Board’s")
                        BoardModelField(
                            agent: BoardModelRules.effectiveAgent(card: agent, board: board?.agent),
                            cwd: startFolder,
                            inheritedModel: BoardModelRules.inheritedModel(cardAgent: agent, board: board),
                            inheritTitle: BoardModelRules.inheritsBoard(cardAgent: agent, boardAgent: board?.agent)
                                ? String(localized: "Board’s")
                                : String(localized: "Default"),
                            model: $model
                        )
                        BoardEffortField(
                            agent: BoardModelRules.effectiveAgent(card: agent, board: board?.agent),
                            cwd: startFolder,
                            model: Optional(model).trimmedNonEmpty ?? BoardModelRules.inheritedModel(cardAgent: agent, board: board),
                            effort: $effort
                        )
                    }
                }
            }
            if let error {
                Section { Text(error).foregroundStyle(Theme.Text.destructive) }
            }
            Section {
                Menu {
                    ForEach(BoardColumn.allCases.filter { $0 != card.column }) { c in
                        Button(c.title, systemImage: c.systemImage) { move(card, to: c) }
                    }
                } label: {
                    Label("Move to", systemImage: "arrow.right.square")
                }
                if card.issue == nil, app.boards.board?.issueRemote != nil {
                    Button("Create Issue", systemImage: "plus.circle") { createIssue(card) }
                }
                if app.boards.board?.canAddToProject(card) == true {
                    Button("Add to Project", systemImage: "rectangle.stack.badge.plus") { addToProject(card) }
                }
                Button("Delete Card", systemImage: "trash", role: .destructive) { confirmingDelete = true }
                    .foregroundStyle(Theme.Text.destructive)
            }
        }
        .disabled(busy)
    }

    @ViewBuilder
    private func actions(_ card: BoardCard) -> some View {
        switch card.column {
        case .todo:
            Section {
                Button("Start", systemImage: "play.fill") { start(card) }
            }
        case .review:
            Section {
                TextField("Not yet: what’s left", text: $note, axis: .vertical)
                    .lineLimit(2...8)
                Button("Send Back", systemImage: "arrow.uturn.backward") { sendBack(card) }
                    .disabled(note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || card.chat == nil)
            }
            Section {
                Button("Accept", systemImage: "checkmark.circle.fill") { move(card, to: .done) }
            }
        case .doing, .done:
            EmptyView()
        }
    }

    // MARK: Actions

    private func load() {
        guard !loaded, let card else { return }
        loaded = true
        title = card.title
        detail = card.body
        // A card with no text opens on the field; one with text, drawn.
        editingDetail = card.body.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        workspace = BoardModelRules.place(card.workspace, card.workspaceFolder)
        folder = card.cwd ?? ""
        agent = card.agent ?? ""
        model = card.model ?? ""
        effort = card.reasoningEffort ?? ""
    }

    private func agentBinding(boardAgent: String?) -> Binding<String> {
        Binding(
            get: { agent },
            set: { next in
                let was = BoardModelRules.effectiveAgent(card: agent, board: boardAgent)
                let now = BoardModelRules.effectiveAgent(card: next, board: boardAgent)
                agent = next
                if was != now { model = ""; effort = "" }
            }
        )
    }

    /// Where the card's agent would start.
    private var startFolder: String {
        BoardModelRules.folder(workspace: workspace, folder: folder, board: app.boards.board, in: app.agents(on: app.boards.computer)?.snapshot)
    }

    /// The fields edited here, as a PATCH; nil when nothing changed.
    private func edits(_ card: BoardCard) -> JSONValue? {
        var f: [String: JSONValue] = [:]
        let t = title.trimmingCharacters(in: .whitespacesAndNewlines)
        if !t.isEmpty, t != card.title { f["title"] = .string(t) }
        if detail != card.body { f["body"] = .string(detail) }
        if card.column == .todo {
            if workspace != BoardModelRules.place(card.workspace, card.workspaceFolder) { f.merge(BoardModelRules.fields(workspace)) { $1 } }
            let cwd = workspace.isEmpty ? (Optional(folder).trimmedNonEmpty ?? "") : ""
            if cwd != (card.cwd ?? "") { f["cwd"] = .string(cwd) }
            if agent != (card.agent ?? "") { f["agent"] = .string(agent) }
            let m = Optional(model).trimmedNonEmpty ?? ""
            if m != (card.model ?? "") { f["model"] = .string(m) }
            let board = app.boards.board
            let ag = BoardModelRules.effectiveAgent(card: agent, board: board?.agent)
            let lv = BoardEffortField.kept(effort, agent: ag, model: m.isEmpty ? BoardModelRules.inheritedModel(cardAgent: agent, board: board) : m, catalog: app.boards.launch(ag, cwd: startFolder))
            if lv != (card.reasoningEffort ?? "") { f["reasoningEffort"] = .string(lv) }
        }
        return f.isEmpty ? nil : .object(f)
    }

    /// Saves what was edited, then does `then`; stays open on a failure.
    private func perform(_ work: @escaping @MainActor () async throws -> String?, close: Bool = true) {
        busy = true
        error = nil
        Task {
            defer { busy = false }
            do {
                if let card, let e = edits(card) { try await app.boards.updateCard(card.id, e, api: app.boardsAPI) }
                if let why = try await work() {
                    Haptics.notify(.error)
                    withAnimation(Motion.snappy) { error = why }
                    return
                }
                if close { dismiss() }
            } catch {
                Haptics.notify(.error)
                withAnimation(Motion.snappy) { self.error = error.localizedDescription }
            }
        }
    }

    private func save() { perform { nil } }

    private func start(_ card: BoardCard) {
        Haptics.impact(.light)
        perform { try await app.boards.run(card.id, api: app.boardsAPI) }
    }

    private func sendBack(_ card: BoardCard) {
        let text = note.trimmingCharacters(in: .whitespacesAndNewlines)
        Haptics.impact(.light)
        perform {
            let why = try await app.boards.send(card.id, text: text, api: app.boardsAPI)
            if why == nil { note = "" }
            return why
        }
    }

    private func move(_ card: BoardCard, to column: BoardColumn) {
        Haptics.impact(.light)
        perform { try await app.boards.move(card.id, to: column, api: app.boardsAPI) }
    }

    /// Stays open: the card's new `#123` shows here, or the CLI's error does.
    private func createIssue(_ card: BoardCard) {
        Haptics.impact(.light)
        perform({
            try await app.boards.createIssue(card.id, api: app.boardsAPI)
            Haptics.notify(.success)
            return nil
        }, close: false)
    }

    /// Stays open, as Create Issue does (Board project sync, X: @JonahFu).
    private func addToProject(_ card: BoardCard) {
        Haptics.impact(.light)
        perform({
            try await app.boards.addToProject(card.id, api: app.boardsAPI)
            Haptics.notify(.success)
            return nil
        }, close: false)
    }

    private func delete() {
        busy = true
        Task {
            defer { busy = false }
            do {
                try await app.boards.deleteCard(cardID, api: app.boardsAPI)
                dismiss()
            } catch {
                Haptics.notify(.error)
                withAnimation(Motion.snappy) { self.error = error.localizedDescription }
            }
        }
    }

    /// To the card's chat: the edits are saved, the sheet goes, then the chat opens.
    private func leave(to pane: String) {
        perform {
            openChat(pane)
            return nil
        }
    }
}

// MARK: - Board settings

/// A new board (`board` nil) or one's settings.
struct BoardSettingsSheet: View {
    @AppEnvironment private var app
    let board: Board?
    /// The board saved, by id.
    let saved: (String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var workspace = ""
    @State private var folder = ""
    @State private var agent = ""
    @State private var model = ""
    /// Auto-run is a switch: on means `parallel` > 0. New boards start on,
    /// as the Mac makes them.
    @State private var autoRun = true
    /// How many cards auto-run keeps in progress at once (the server takes
    /// 1–20). With only the switch it was always five (Discord: lwaay).
    @State private var parallel = 5
    @State private var follow = false
    /// Kept in its project's `.alma/boards.json` rather than Alma's own file.
    @State private var project = false
    // Board issue sync (X: @JonahFu)
    @State private var syncIssues = false
    @State private var issueLabel = ""
    @State private var closeIssues = true
    // Board project sync (X: @JonahFu)
    @State private var syncProject: BoardProject?
    // Board Autopilot & deterministic verification
    @State private var worktrees = false
    @State private var worktreeBase = ""
    @State private var verifyGoal = ""
    @State private var verifyCmd = ""
    @State private var autopilotOn = false
    @State private var metricName = ""
    @State private var metricTarget = ""
    @State private var keepOrRevert = false
    @State private var reviewGate = false
    @State private var tracksCount = 1
    @State private var advanced = false
    @State private var saving = false
    @State private var error: String?
    @State private var confirmingDelete = false
    @FocusState private var nameFocused: Bool

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Name", text: $name)
                        .focused($nameFocused)
                        .submitLabel(.done)
                    BoardPlaceFields(workspace: $workspace, folder: $folder, inherit: "None")
                }
                Section {
                    FoldRow("Advanced", isExpanded: $advanced) {
                        BoardAgentPicker(agent: agentBinding, inherit: "Default")
                        BoardModelField(agent: agent, cwd: startFolder, inheritedModel: nil, inheritTitle: String(localized: "Default"), model: $model)
                        Toggle("Auto-run To do", isOn: $autoRun)
                            .toggleStyle(.almaSwitch)
                        if autoRun {
                            Stepper(value: $parallel, in: 1...20) {
                                HStack {
                                    Text("At once")
                                    Spacer()
                                    Text("\(parallel)").monospacedDigit().foregroundStyle(.secondary)
                                }
                            }
                        }
                        Toggle("Personal agent follows", isOn: $follow)
                            .toggleStyle(.almaSwitch)
                        Toggle("A Git worktree for each card", isOn: $worktrees)
                            .toggleStyle(.almaSwitch)
                        if worktrees {
                            TextField("Worktree base ref", text: $worktreeBase, prompt: Text("origin/main"))
                                .font(.body.monospaced())
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                        }
                        Toggle("Autopilot (AI auto-verifies)", isOn: $autopilotOn)
                            .toggleStyle(.almaSwitch)
                        if autopilotOn {
                            Toggle("Keep improvements, undo regressions", isOn: $keepOrRevert)
                                .toggleStyle(.almaSwitch)
                            Toggle("Independent code review", isOn: $reviewGate)
                                .toggleStyle(.almaSwitch)
                            Stepper(value: $tracksCount, in: 1...8) {
                                HStack {
                                    Text("Parallel branches")
                                    Spacer()
                                    Text("\(tracksCount)").monospacedDigit().foregroundStyle(.secondary)
                                }
                            }
                            TextField("Acceptance goal (optional)", text: $verifyGoal, prompt: Text("Describe in plain language what counts as passing"))
                            TextField("Custom verify command", text: $verifyCmd, prompt: Text("Auto — chosen & tested by AI"))
                                .font(.body.monospaced())
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                            if !verifyCmd.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                TextField("Target metric (optional)", text: $metricName, prompt: Text("p99_ms / ns/op"))
                                    .textInputAutocapitalization(.never)
                                    .autocorrectionDisabled()
                                if !metricName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                    TextField("Target value", text: $metricTarget, prompt: Text("40"))
                                        .keyboardType(.decimalPad)
                                }
                            }
                        }
                        if hasPlace {
                            Toggle("Store in project", isOn: $project)
                                .toggleStyle(.almaSwitch)
                        }
                        // Board issue sync (X: @JonahFu): only for a board
                        // whose folder has a GitHub or Gitea remote.
                        if board?.issueRemote != nil {
                            Toggle("Sync issues", isOn: $syncIssues)
                                .toggleStyle(.almaSwitch)
                            if syncIssues {
                                TextField("Label", text: $issueLabel, prompt: Text("All issues"))
                                    .textInputAutocapitalization(.never)
                                    .autocorrectionDisabled()
                                Toggle("Close issues when done", isOn: $closeIssues)
                                    .toggleStyle(.almaSwitch)
                            }
                        }
                        // Board project sync (X: @JonahFu): through the same remote.
                        if let board, board.canSyncProject {
                            NavigationLink {
                                BoardProjectPicker(boardID: board.id, selection: $syncProject)
                            } label: {
                                LabeledContent("Sync with Project", value: syncProject?.name ?? String(localized: "Off"))
                            }
                        }
                    }
                }
                if let error {
                    Section { Text(error).foregroundStyle(Theme.Text.destructive) }
                }
                if board != nil {
                    Section {
                        Button("Delete Board", role: .destructive) { confirmingDelete = true }
                            .foregroundStyle(Theme.Text.destructive)
                    }
                }
            }
            .clearOnGlass()
            .navigationTitle(board == nil ? "New Board" : "Board Settings")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    if saving {
                        ProgressView()
                    } else {
                        Button(board == nil ? "Create" : "Save", action: save)
                            .fontWeight(.semibold)
                            .disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
                    }
                }
            }
            .interactiveDismissDisabled(saving)
            .alert("Delete this board?", isPresented: $confirmingDelete) {
                Button("Delete", role: .destructive, action: delete)
                Button("Cancel", role: .cancel) {}
            } message: {
                Text("Its cards are deleted too. Their chats stay open.")
            }
            .onAppear {
                guard let board else { nameFocused = true; return }
                name = board.name
                workspace = BoardModelRules.place(board.workspace, board.workspaceFolder)
                folder = board.cwd ?? ""
                agent = board.agent ?? ""
                model = board.model ?? ""
                autoRun = board.parallel > 0
                if board.parallel > 0 { parallel = board.parallel }
                follow = board.follow
                project = board.projectDir != nil
                syncIssues = board.issues != nil
                issueLabel = board.issues?.label ?? ""
                closeIssues = board.issues?.close ?? true
                syncProject = board.projectSync.map { BoardProject($0) }
                worktrees = board.worktrees
                worktreeBase = board.worktreeBase ?? ""
                verifyGoal = board.verify?.goal ?? ""
                verifyCmd = board.verify?.command ?? ""
                metricName = board.verify?.metric?.name ?? ""
                if let t = board.verify?.metric?.target { metricTarget = String(t) }
                reviewGate = board.verify?.reviewGateEnabled ?? false
                autopilotOn = board.autopilot?.enabled ?? false
                keepOrRevert = board.autopilot?.keepOrRevert ?? false
                tracksCount = max(1, board.autopilot?.tracksCount ?? 1)
            }
        }
        .presentationDetents([.medium, .large])
    }

    private var agentBinding: Binding<String> {
        Binding(
            get: { agent },
            set: { next in
                let changed = next != agent
                agent = next
                if changed { model = "" }
            }
        )
    }

    /// Where the board's agents would start.
    private var startFolder: String {
        BoardModelRules.folder(workspace: workspace, folder: folder, board: nil, in: app.agents(on: app.boards.computer)?.snapshot)
    }

    /// A board keeps itself in a project only when it has a place to find one.
    private var hasPlace: Bool {
        !workspace.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || !folder.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    /// On sends the count picked (the board's own, else 5); off is 0.
    private var parallelToSend: Int { autoRun ? min(20, max(1, parallel)) : 0 }

    private func save() {
        var f: [String: JSONValue] = [
            "name": .string(name.trimmingCharacters(in: .whitespaces)),
            "parallel": .number(Double(parallelToSend)),
            "follow": .bool(follow),
            "worktrees": .bool(worktrees),
        ]
        let wtBase = worktreeBase.trimmingCharacters(in: .whitespacesAndNewlines)
        if !wtBase.isEmpty || board != nil { f["worktreeBase"] = .string(wtBase) }
        let vGoal = verifyGoal.trimmingCharacters(in: .whitespacesAndNewlines)
        let vCmd = verifyCmd.trimmingCharacters(in: .whitespacesAndNewlines)
        let mName = metricName.trimmingCharacters(in: .whitespacesAndNewlines)
        let metric = mName.isEmpty ? nil : BoardMetricSpec(name: mName, target: Double(metricTarget.trimmingCharacters(in: .whitespacesAndNewlines)))
        if !vGoal.isEmpty || !vCmd.isEmpty || reviewGate || metric != nil {
            f["verify"] = BoardVerifySpec(goal: vGoal, command: vCmd, metric: metric, reviewGateEnabled: reviewGate).json
        } else if board?.verify != nil {
            f["verify"] = .null
        }
        if autopilotOn || board?.autopilot != nil {
            f["autopilot"] = BoardAutopilotPolicy(enabled: autopilotOn, keepOrRevert: keepOrRevert ? true : nil, tracksCount: tracksCount).json
        }
        let cwd = workspace.isEmpty ? (Optional(folder).trimmedNonEmpty ?? "") : ""
        let m = Optional(model).trimmedNonEmpty ?? ""
        if board == nil {
            if !workspace.isEmpty { f.merge(BoardModelRules.fields(workspace)) { $1 } }
            if !cwd.isEmpty { f["cwd"] = .string(cwd) }
            if !agent.isEmpty { f["agent"] = .string(agent) }
            if !m.isEmpty { f["model"] = .string(m) }
            if project && hasPlace { f["project"] = .bool(true) }
        } else {
            // "" clears.
            f.merge(BoardModelRules.fields(workspace)) { $1 }
            f["cwd"] = .string(cwd)
            f["agent"] = .string(agent)
            f["model"] = .string(m)
            if let board, project != (board.projectDir != nil), hasPlace || !project {
                f["project"] = .bool(project)
            }
            if let board, board.issueRemote != nil || board.issues != nil,
               let issues = BoardIssueSync.patch(was: board.issues, on: syncIssues, label: issueLabel, close: closeIssues) {
                f["issues"] = issues
            }
            if let board, board.canSyncProject,
               let link = BoardProjectSync.patch(was: board.projectSync, picked: syncProject) {
                f["projectSync"] = link
            }
        }
        saving = true
        error = nil
        Task {
            defer { saving = false }
            do {
                if let board {
                    try await app.boards.updateBoard(board.id, .object(f), api: app.boardsAPI)
                    saved(board.id)
                } else {
                    let b = try await app.boards.createBoard(.object(f), api: app.boardsAPI)
                    saved(b.id)
                }
                Haptics.notify(.success)
                dismiss()
            } catch {
                Haptics.notify(.error)
                withAnimation(Motion.snappy) { self.error = error.localizedDescription }
            }
        }
    }

    private func delete() {
        guard let board else { return }
        saving = true
        Task {
            defer { saving = false }
            do {
                try await app.boards.deleteBoard(board.id, api: app.boardsAPI)
                dismiss()
            } catch {
                Haptics.notify(.error)
                withAnimation(Motion.snappy) { self.error = error.localizedDescription }
            }
        }
    }
}

// MARK: - Project picker (Board project sync, X: @JonahFu)

/// The projects of the board's repo owner, "Off" first; picking one goes
/// back to the settings, which link it on Save.
private struct BoardProjectPicker: View {
    @AppEnvironment private var app
    let boardID: String
    @Binding var selection: BoardProject?

    @Environment(\.dismiss) private var dismiss
    @State private var projects: [BoardProject]?
    @State private var error: String?

    /// The list, with the one linked first when the list lacks it.
    private var shown: [BoardProject] {
        let list = projects ?? []
        guard let selection, !list.contains(where: { $0.id == selection.id }) else { return list }
        return [selection] + list
    }

    var body: some View {
        Form {
            Section {
                row(nil)
                ForEach(shown) { row($0) }
            }
            if let error {
                Section {
                    Text(error)
                        .foregroundStyle(Theme.Text.secondary)
                        .textSelection(.enabled)
                }
            } else if projects == nil {
                Section {
                    ProgressView().frame(maxWidth: .infinity)
                }
            } else if projects?.isEmpty == true {
                Section {
                    Text("No projects").foregroundStyle(Theme.Text.secondary)
                }
            }
        }
        .clearOnGlass()
        .navigationTitle("Sync with Project")
        .navigationBarTitleDisplayMode(.inline)
        .task { await load() }
    }

    private func row(_ p: BoardProject?) -> some View {
        Button {
            Haptics.selection()
            selection = p
            dismiss()
        } label: {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text(p?.name ?? String(localized: "Off"))
                    if let p {
                        Text(verbatim: p.ref)
                            .font(.footnote)
                            .foregroundStyle(Theme.Text.secondary)
                    }
                }
                Spacer(minLength: 8)
                if selection?.id == p?.id {
                    Image(systemName: "checkmark").foregroundStyle(Theme.accent)
                }
            }
            .contentShape(Rectangle())
        }
        .foregroundStyle(Theme.Text.primary)
    }

    private func load() async {
        do {
            projects = try await app.boards.projects(boardID, api: app.boardsAPI)
            error = nil
        } catch {
            guard !error.isCancellation else { return }
            self.error = error.localizedDescription
        }
    }
}

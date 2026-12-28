// Settings → Tool calls and Fold thinking: whether the steps of a turn start
// open or folded, in Alma's chats and the agents' alike. The computer keeps
// both (ui.toolCardDefaultExpand and chat.autoCollapseReasoning, desktop
// Settings → Chat). They only say how a run starts: once the reader folds or
// opens one, that stays.

import SwiftUI

struct ActivityFolding: Equatable, Sendable {
    /// settings.ui.toolCardDefaultExpand
    enum Tools: String, CaseIterable, Sendable {
        /// Open while the turn is on them, then one line.
        case auto
        /// Every step under its line; what each did still waits for a tap.
        case always
        /// One line, live too.
        case never

        // Keys of their own: "Expanded" alone is a state (已展开) elsewhere.
        var label: String {
            switch self {
            case .auto: return String(localized: "Automatic")
            case .always: return String(localized: "settings.toolCalls.expanded", defaultValue: "Expanded")
            case .never: return String(localized: "settings.toolCalls.folded", defaultValue: "Folded")
            }
        }
    }

    var tools: Tools = .auto
    /// settings.chat.autoCollapseReasoning: a thought's words wait for a tap.
    var foldsThinking = false

    /// A transcript opened to be read through (a subagent's): "Expanded"
    /// would lay out every step it took, a wall to scroll past.
    var readOnly: ActivityFolding {
        ActivityFolding(tools: tools == .always ? .auto : tools, foldsThinking: foldsThinking)
    }

    // MARK: An agent's chat

    /// What a run of steps has under its line.
    enum Steps: Equatable {
        case all
        /// The last few, while the turn is on them.
        case tail
        /// Nothing: the line alone.
        case line
    }

    /// `choice` is the reader's: true opened, false folded, nil neither yet.
    /// A folded live run used to go on showing its last steps, so the tap
    /// turned the chevron and nothing else (X: @elespitter).
    func steps(choice: Bool?, live: Bool) -> Steps {
        if let choice { return choice ? .all : .line }
        switch tools {
        case .always: return .all
        case .auto: return live ? .tail : .line
        case .never: return .line
        }
    }

    // MARK: Alma's own chat

    /// Whether a run nobody touched shows its steps. `running`: its turn
    /// still streams.
    func opensRun(running: Bool, thinkingOnly: Bool) -> Bool {
        switch tools {
        case .always: return !(foldsThinking && thinkingOnly)
        // Folded thinking folds the running turn whole, tools and all, as on
        // desktop: gated on thinking alone, the first tool call laid the
        // whole thinking out until the turn ended (Discord: Freedom, #869).
        case .auto: return running && !foldsThinking
        case .never: return false
        }
    }

    // MARK: Settings

    /// One of the two rows, changed.
    enum Change: Equatable, Sendable {
        case tools(Tools)
        case foldsThinking(Bool)

        /// What PUT /api/settings sends: that one key, the rest stays.
        var body: JSONValue {
            switch self {
            case .tools(let t): return .object(["ui": .object(["toolCardDefaultExpand": .string(t.rawValue)])])
            case .foldsThinking(let on): return .object(["chat": .object(["autoCollapseReasoning": .bool(on)])])
            }
        }
    }

    init(tools: Tools = .auto, foldsThinking: Bool = false) {
        self.tools = tools
        self.foldsThinking = foldsThinking
    }

    /// From the computer's settings; what it doesn't say, or says in words
    /// from a newer one, is Automatic.
    init(_ json: JSONValue?) {
        tools = json?["ui"]?["toolCardDefaultExpand"]?.string.flatMap(Tools.init(rawValue:)) ?? .auto
        foldsThinking = json?["chat"]?["autoCollapseReasoning"]?.bool ?? false
    }

    mutating func apply(_ change: Change) {
        switch change {
        case .tools(let t): tools = t
        case .foldsThinking(let on): foldsThinking = on
        }
    }
}

extension EnvironmentValues {
    /// How runs of steps start in the agent chat around a row.
    @Entry var activityFolding = ActivityFolding()
}

/// The two rows in Settings.
struct ActivityFoldingRows: View {
    @AppEnvironment private var app
    @State private var failed = false

    var body: some View {
        Picker("Tool calls", selection: Binding(
            get: { app.folding.tools },
            set: { save(.tools($0)) }
        )) {
            ForEach(ActivityFolding.Tools.allCases, id: \.self) { Text($0.label).tag($0) }
        }
        .accessibilityIdentifier("settings.toolCalls")
        .alert("Couldn't save", isPresented: $failed) {
            Button("OK", role: .cancel) {}
        } message: {
            Text("Check the connection to your computer and try again.")
        }
        Toggle("Fold thinking", isOn: Binding(
            get: { app.folding.foldsThinking },
            set: { Haptics.selection(); save(.foldsThinking($0)) }
        ))
        .toggleStyle(.almaSwitch)
        .accessibilityIdentifier("settings.foldThinking")
    }

    private func save(_ change: ActivityFolding.Change) {
        Task { if await !app.setFolding(change) { failed = true } }
    }
}

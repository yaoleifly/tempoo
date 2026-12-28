import SwiftUI

/// How fast a chat's model answers. Fast is the chat's `fastMode`; Ultrafast,
/// which Codex offers for some models, is `fastMode` with
/// `metadata.ultrafast`, so a client that doesn't know it shows Fast.
enum ComposerSpeed: String, CaseIterable, Identifiable {
    case standard, fast, ultrafast

    var id: Self { self }
    var isFast: Bool { self != .standard }

    var title: LocalizedStringKey {
        switch self {
        case .standard: "Standard"
        case .fast: "Fast"
        case .ultrafast: "Ultrafast"
        }
    }

    /// One update carries both: the server takes `fastMode` alone as plain
    /// Fast.
    var fields: [String: JSONValue] {
        var f: [String: JSONValue] = ["fastMode": .bool(isFast), "skipUpdatedAt": .bool(true)]
        if self == .ultrafast { f["metadata"] = .object(["ultrafast": .bool(true)]) }
        return f
    }
}

extension ChatThread {
    /// The chat's own speed; nil: never chosen.
    var speed: ComposerSpeed? {
        get {
            guard let fastMode else { return nil }
            guard fastMode else { return .standard }
            return raw["metadata"]?["ultrafast"]?.bool == true ? .ultrafast : .fast
        }
        set {
            fastMode = newValue?.isFast
            var o = raw.object ?? [:]
            var meta = o["metadata"]?.object ?? [:]
            meta["ultrafast"] = newValue == .ultrafast ? .bool(true) : nil
            o["metadata"] = .object(meta)
            raw = .object(o)
        }
    }
}

extension AppModel {
    /// The last speed chosen, which a new chat starts at.
    var composerSpeed: ComposerSpeed? {
        get { fastMode.map { $0 ? (ultrafast ? .ultrafast : .fast) : .standard } }
        set {
            fastMode = newValue?.isFast
            ultrafast = newValue == .ultrafast
        }
    }
}

/// The Fast switch, or the three speeds for a model that has Ultrafast.
struct SpeedRow: View {
    @Binding var speed: ComposerSpeed
    let ultrafast: Bool

    var body: some View {
        if ultrafast {
            VStack(alignment: .leading, spacing: 8) {
                Text("Speed")
                    .font(.body)
                    .foregroundStyle(Theme.Text.primary)
                Picker("Speed", selection: $speed) {
                    ForEach(ComposerSpeed.allCases) { Text($0.title).tag($0) }
                }
                .pickerStyle(.segmented)
                .labelsHidden()
            }
            .padding(.vertical, 10)
        } else {
            Toggle(isOn: Binding(get: { speed.isFast }, set: { speed = $0 ? .fast : .standard })) {
                Text("Fast")
                    .font(.body)
                    .foregroundStyle(Theme.Text.primary)
            }
            .toggleStyle(.almaSwitch)
            .frame(minHeight: 44)
        }
    }
}

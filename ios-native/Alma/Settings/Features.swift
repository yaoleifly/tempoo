// Settings → Features to Show: the computer's Settings → General →
// Features to show (desktop features_shown.go), for what the phone has of
// them. The unchecked ones are the computer's general.hiddenFeatures; an
// unchecked one only loses its button here (X: @Ecc1esia_).

import SwiftUI

/// A feature the phone can leave out, by its id on the desktop.
enum Feature: String, CaseIterable, Identifiable {
    case bots, boards, legion, quota
    case goals, permissionMode, scheduledSend, promptOptimize, sideChat
    /// Ship and its menu over an agent chat's composer; the desktop has none.
    case ship
    case git, terminal, browser, outputs, simulator

    var id: String { rawValue }

    static var groups: [(title: LocalizedStringKey, items: [Feature])] {
        [
            ("Lists", [.bots, .boards, .legion, .quota]),
            ("Chat", [.goals, .permissionMode, .scheduledSend, .promptOptimize, .sideChat, .ship]),
            ("Tools", [.git, .terminal, .browser, .outputs, .simulator]),
        ]
    }

    var label: String {
        switch self {
        case .bots: String(localized: "Bots & Rooms")
        case .boards: String(localized: "Boards")
        case .legion: String(localized: "legion.home.title", defaultValue: "Legion")
        case .quota: String(localized: "Quota left")
        case .goals: String(localized: "Goals & Loops")
        case .permissionMode: String(localized: "Permission mode")
        case .scheduledSend: String(localized: "Schedule a Send")
        case .promptOptimize: String(localized: "Optimize prompt")
        case .sideChat: String(localized: "Side Chat")
        case .ship: String(localized: "Ship")
        case .git: String(localized: "Changes & Git")
        case .terminal: String(localized: "Terminal")
        case .browser: String(localized: "Browser")
        case .outputs: String(localized: "Outputs")
        case .simulator: String(localized: "Simulators")
        }
    }

    /// hidden with f shown or not, every other id (a newer Alma's, the
    /// desktop's own) as it was.
    static func setting(_ f: Feature, shown: Bool, in hidden: [String]) -> [String] {
        let rest = hidden.filter { $0 != f.rawValue }
        return shown ? rest : rest + [f.rawValue]
    }

    /// How many of the phone's own are left out.
    static func hiddenCount(_ hidden: [String]) -> Int {
        allCases.filter { hidden.contains($0.rawValue) }.count
    }
}

extension AppSettings {
    func shows(_ f: Feature) -> Bool { !hiddenFeatures.contains(f.rawValue) }
}

extension AlmaAPI {
    func setHiddenFeatures(_ ids: [String]) async throws -> AppSettings {
        let r = try check(await backend.put("/api/settings", json: .object(["general": .object(["hiddenFeatures": .array(ids.map { .string($0) })])])))
        return AppSettings(r.json)
    }
}

struct FeaturesSettings: View {
    @AppEnvironment private var app

    var body: some View {
        Form {
            ForEach(Array(Feature.groups.enumerated()), id: \.offset) { _, group in
                Section(group.title) {
                    ForEach(group.items) { f in
                        Toggle(f.label, isOn: Binding(
                            get: { app.settings.shows(f) },
                            set: { Haptics.selection(); app.setFeature(f, shown: $0) }
                        ))
                        .toggleStyle(.almaSwitch)
                        .accessibilityIdentifier("features.\(f.rawValue)")
                    }
                }
            }
        }
        .navigationTitle("Features to show")
        .navigationBarTitleDisplayMode(.inline)
    }
}

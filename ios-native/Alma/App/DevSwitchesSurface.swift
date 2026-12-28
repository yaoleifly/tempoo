#if DEBUG
import SwiftUI

/// `ALMA_DEV_SCREEN=switches`: a switch in a plain Form, one in a Menu, and
/// the worktree sheet over them — the screens' graphite tint around each.
/// Read by SwitchesUITests: every switch is green when on, and the Menu's
/// toggle is still a checkmark item (Design/Switch.swift).
struct DevSwitchesSurface: View {
    @State private var plain = true
    @State private var hidden = true
    @State private var sheet = ProcessInfo.processInfo.environment["ALMA_DEV_SWITCHES_SHEET"] == "1"

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    Toggle(isOn: $plain) { Label("Plain switch", systemImage: "eye") }
                        .toggleStyle(.almaSwitch)
                        .accessibilityIdentifier("switches.plain")
                }
                Button("Worktree") { sheet = true }
            }
            .navigationTitle("Switches")
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Menu {
                        Toggle("Show Hidden Files", isOn: $hidden)
                        Button("Refresh") {}
                    } label: { Label("Options", systemImage: "ellipsis.circle") }
                    .accessibilityIdentifier("switches.menu")
                }
            }
        }
        .tint(Theme.accent)
        .sheet(isPresented: $sheet) {
            WorktreeSheet(title: "alma", initial: WorktreeSetting(on: true)) { on, base in WorktreeSetting(on: on, base: base) }
        }
    }
}
#endif

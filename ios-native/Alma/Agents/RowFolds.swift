import SwiftUI

/// Which cards of an agent's conversation the reader opened. A list builds a
/// row again when it scrolls back into view, and a `@State` starts over with
/// it: a tool call opened, scrolled past and come back to was folded again.
@MainActor
final class RowFolds {
    var open: [String: Bool] = [:]
}

extension EnvironmentValues {
    @Entry var rowFolds: RowFolds? = nil
    /// The chat item (or run of steps) a card belongs to.
    @Entry var rowFoldKey: String = ""
}

/// What the reader chose for a card: opened, folded, or nil while they
/// haven't touched it and its default holds. Kept in the list's `RowFolds`
/// under its row; anywhere else (a subagent's sheet) it is plain view state.
///
///     @KeptChoice("steps") private var choice
@MainActor
@propertyWrapper
struct KeptChoice: DynamicProperty {
    @Environment(\.rowFolds) private var folds
    @Environment(\.rowFoldKey) private var row
    @State private var local: Bool?
    private let name: String

    init(_ name: String) { self.name = name }

    private var slot: String { "\(row)/\(name)" }

    var wrappedValue: Bool? {
        get { local ?? folds?.open[slot] }
        nonmutating set {
            local = newValue
            folds?.open[slot] = newValue
        }
    }
}

/// A `KeptChoice` with a default that never changes.
///
///     @KeptFold("job") private var open = false
@MainActor
@propertyWrapper
struct KeptFold: DynamicProperty {
    private var choice: KeptChoice
    private let initial: Bool

    init(wrappedValue: Bool, _ name: String) {
        choice = KeptChoice(name)
        initial = wrappedValue
    }

    var wrappedValue: Bool {
        get { choice.wrappedValue ?? initial }
        nonmutating set { choice.wrappedValue = newValue }
    }
}

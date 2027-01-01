// Smart Classification models & client-side grouping shared by Alma Chat
// (/api/smart-categories) and Herdr Chat (/api/herdr/smart-categories).

import Foundation

struct SmartCategory: Sendable, Equatable, Identifiable, Hashable {
    let id: String
    var name: String
    var icon: String
    var description: String
    var order: Int

    init(id: String, name: String, icon: String = "layers", description: String = "", order: Int = 0) {
        self.id = id
        self.name = name
        self.icon = icon
        self.description = description
        self.order = order
    }

    init?(_ json: JSONValue?) {
        guard let o = json?.object,
              let id = o["id"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty,
              let name = o["name"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines), !name.isEmpty else {
            return nil
        }
        self.id = id
        self.name = name
        self.icon = o["icon"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines).nonEmpty ?? "layers"
        self.description = o["description"]?.string ?? ""
        self.order = o["order"]?.int ?? 0
    }

    var symbol: String {
        switch icon.lowercased() {
        case "bug": "ladybug"
        case "sparkles": "sparkles"
        case "code": "chevron.left.forwardslash.chevron.right"
        case "rocket": "paperplane"
        case "book": "book"
        case "palette": "paintpalette"
        case "wrench": "wrench"
        case "message": "bubble.left"
        default: "square.stack.3d.up"
        }
    }
}

struct SmartAssignment: Sendable, Equatable, Hashable {
    var categoryId: String
    var fingerprint: String
    var assignedAt: Double
    var locked: Bool

    init(categoryId: String, fingerprint: String = "", assignedAt: Double = 0, locked: Bool = false) {
        self.categoryId = categoryId
        self.fingerprint = fingerprint
        self.assignedAt = assignedAt
        self.locked = locked
    }

    init?(_ json: JSONValue?) {
        guard let o = json?.object,
              let cid = o["categoryId"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines), !cid.isEmpty else {
            return nil
        }
        self.categoryId = cid
        self.fingerprint = o["fingerprint"]?.string ?? ""
        self.assignedAt = o["assignedAt"]?.double ?? 0
        self.locked = o["locked"]?.bool ?? false
    }
}

struct SmartCategoriesState: Sendable, Equatable {
    static let empty = SmartCategoriesState()

    var version: Int = 1
    var categories: [SmartCategory] = []
    var assignments: [String: SmartAssignment] = [:]
    var updatedAt: Double = 0
    var model: String = ""
    var running: Bool = false
    var error: String = ""
    var errorCode: String = ""

    init() {}

    init(_ json: JSONValue?) {
        guard let o = json?.object else { return }
        version = o["version"]?.int ?? 1
        categories = (o["categories"]?.array ?? []).compactMap(SmartCategory.init)
        var map: [String: SmartAssignment] = [:]
        if let raw = o["assignments"]?.object {
            for (k, v) in raw {
                let tid = k.trimmingCharacters(in: .whitespacesAndNewlines)
                if !tid.isEmpty, let a = SmartAssignment(v) {
                    map[tid] = a
                }
            }
        }
        assignments = map
        updatedAt = o["updatedAt"]?.double ?? 0
        model = o["model"]?.string ?? ""
        running = o["running"]?.bool ?? false
        error = o["error"]?.string ?? ""
        errorCode = o["errorCode"]?.string ?? ""
    }

    var orderedCategories: [SmartCategory] {
        categories.sorted {
            if $0.order != $1.order { return $0.order < $1.order }
            return $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending
        }
    }

    func group<T>(_ items: [T], id: (T) -> String) -> (buckets: [(category: SmartCategory, items: [T])], uncategorized: [T]) {
        let ordered = orderedCategories
        guard !ordered.isEmpty else { return ([], items) }
        let valid = Set(ordered.map(\.id))
        var byCat: [String: [T]] = [:]
        var uncat: [T] = []
        for item in items {
            let key = id(item)
            if let asg = assignments[key], valid.contains(asg.categoryId) {
                byCat[asg.categoryId, default: []].append(item)
            } else {
                uncat.append(item)
            }
        }
        let buckets: [(category: SmartCategory, items: [T])] = ordered.compactMap { cat in
            guard let list = byCat[cat.id], !list.isEmpty else { return nil }
            return (cat, list)
        }
        return (buckets, uncat)
    }

    func hasUnassigned(ids: [String]) -> Bool {
        guard !ids.isEmpty else { return false }
        if categories.isEmpty { return true }
        let valid = Set(categories.map(\.id))
        return ids.contains { id in
            guard let asg = assignments[id] else { return true }
            return !valid.contains(asg.categoryId)
        }
    }
}

private extension String {
    var nonEmpty: String? { isEmpty ? nil : self }
}

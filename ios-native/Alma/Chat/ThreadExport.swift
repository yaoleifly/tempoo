// A chat as a Markdown file for the share sheet (Save to Files, Notes,
// another app). The text is the desktop's Export
// (desktop-native/internal/app/ex_thread_export.go) and Android's
// ThreadExport.kt: change the three together. (X: @Karmiator)

import SwiftUI

enum ThreadExport {
    /// A tool's output is cut here, as on the desktop.
    static let toolOutputMax = 8000

    /// `full`: thinking and tool calls too, not only the words.
    static func markdown(title: String, _ messages: [ChatMessage], full: Bool) -> String {
        var out = ""
        let title = trim(title)
        if !title.isEmpty { out = "# \(title)\n" }
        for m in messages where m.role != .system {
            let body = full
                ? m.parts.map { part($0, assistant: m.role == .assistant) }.filter { !$0.isEmpty }.joined(separator: "\n\n")
                : trim(m.plainText)
            if body.isEmpty { continue }
            if !out.isEmpty { out += "\n" }
            out += "## \(m.role == .user ? "You" : "Assistant")\n\n\(body)\n"
        }
        return out
    }

    /// The title, made safe for a file.
    static func fileName(_ title: String) -> String {
        let unsafe = Set("\\/:*?\"<>|".unicodeScalars)
        var s = String.UnicodeScalarView()
        for u in title.unicodeScalars { s.append(unsafe.contains(u) || u.value < 0x20 ? " " : u) }
        var name = String(s).split(whereSeparator: \.isWhitespace).joined(separator: " ")
        name = trim(String(String.UnicodeScalarView(name.unicodeScalars.prefix(80))))
        name = String(name.drop { $0 == "." })
        return (name.isEmpty ? "Conversation" : name) + ".md"
    }

    private static func trim(_ s: String) -> String { s.trimmingCharacters(in: .whitespacesAndNewlines) }

    private static func part(_ p: Part, assistant: Bool) -> String {
        switch p.kind {
        case .text:
            return trim(assistant ? Christmas.words(p.text, near: false) : p.text)
        case .reasoning:
            let t = trim(p.text)
            return t.isEmpty ? "" : "<details>\n<summary>Thinking</summary>\n\n\(t)\n\n</details>"
        case .file:
            let name = p.filename.flatMap { $0.isEmpty ? nil : $0 } ?? p.mediaType ?? ""
            // A data: URL is the file itself.
            if let url = p.url, url.hasPrefix("http://") || url.hasPrefix("https://") { return "[\(name)](\(url))" }
            return "File: \(name)"
        case .tool:
            var out = "**Tool: \(toolName(p))**"
            let input = jsonText(p.input)
            if !input.isEmpty { out += "\n\n" + fence(input, "json") }
            let failed = !(p.errorText ?? "").isEmpty
            var result = failed ? p.errorText! : jsonText(p.output)
            guard !result.isEmpty else { return out }
            let n = result.unicodeScalars.count
            if n > toolOutputMax {
                result = String(String.UnicodeScalarView(result.unicodeScalars.prefix(toolOutputMax))) + "\n… (\(n - toolOutputMax) more characters)"
            }
            return out + "\n\n\(failed ? "Error" : "Output"):\n\n" + fence(result, "")
        case .stepStart, .other:
            return ""
        }
    }

    /// The whole name: `Part.toolName` is cut for the screen.
    private static func toolName(_ p: Part) -> String {
        let type = p.raw["type"]?.string ?? ""
        return type == "dynamic-tool" ? p.raw["toolName"]?.string ?? "tool" : String(type.dropFirst(5))
    }

    /// A string as it is, anything else indented.
    private static func jsonText(_ v: JSONValue) -> String {
        if case .null = v { return "" }
        if let s = v.string { return trim(s) }
        var out = ""
        indent(v, "", &out)
        return out
    }

    private static func indent(_ v: JSONValue, _ pad: String, _ out: inout String) {
        let inner = pad + "  "
        switch v {
        case .object(let o) where !o.isEmpty:
            out += "{\n"
            for (i, k) in o.keys.sorted().enumerated() {
                out += (i > 0 ? ",\n" : "") + inner + JSONValue.string(k).text + ": "
                indent(o[k]!, inner, &out)
            }
            out += "\n\(pad)}"
        case .array(let a) where !a.isEmpty:
            out += "[\n"
            for (i, x) in a.enumerated() {
                out += (i > 0 ? ",\n" : "") + inner
                indent(x, inner, &out)
            }
            out += "\n\(pad)]"
        default:
            out += v.text
        }
    }

    /// Backticks longer than any run inside `s`.
    private static func fence(_ s: String, _ lang: String) -> String {
        var longest = 0, run = 0
        for b in s.utf8 {
            run = b == UInt8(ascii: "`") ? run + 1 : 0
            longest = max(longest, run)
        }
        let ticks = String(repeating: "`", count: max(3, longest + 1))
        return "\(ticks)\(lang)\n\(s)\n\(ticks)"
    }

    /// Writes the file where the share sheet can take it from.
    static func write(_ text: String, title: String) throws -> URL {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("export", isDirectory: true)
            .appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let url = dir.appendingPathComponent(fileName(title))
        try Data(text.utf8).write(to: url, options: .atomic)
        return url
    }
}

/// One chat's export under way: the whole chat is fetched (the page holds
/// its last messages only), written, and offered to the share sheet.
@MainActor @Observable
final class ThreadExportDoor {
    private(set) var busy = false
    var file: ExportedFiles?
    var failed: String?

    func open(_ api: AlmaAPI?, _ id: String, title: String, full: Bool) {
        guard let api, !busy else { return }
        busy = true
        Task {
            defer { busy = false }
            do {
                let (_, messages) = try await api.thread(id)
                let url = try await Task.detached(priority: .userInitiated) {
                    try ThreadExport.write(ThreadExport.markdown(title: title, messages, full: full), title: title)
                }.value
                file = ExportedFiles(urls: [url])
            } catch {
                failed = error.localizedDescription
            }
        }
    }
}

extension View {
    func threadExport(_ door: ThreadExportDoor) -> some View { modifier(ThreadExportSheet(door: door)) }
}

private struct ThreadExportSheet: ViewModifier {
    @Bindable var door: ThreadExportDoor

    func body(content: Content) -> some View {
        content
            .sheet(item: $door.file) { ActivitySheet(urls: $0.urls).presentationDetents([.medium, .large]) }
            .alert("Couldn't export the chat", isPresented: Binding(get: { door.failed != nil }, set: { if !$0 { door.failed = nil } })) {
                Button("OK", role: .cancel) {}
            } message: {
                Text(door.failed ?? "")
            }
    }
}

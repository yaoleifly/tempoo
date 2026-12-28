// The files an agent in a herdr pane sends the user with `alma send
// file|photo|widget …` (electron/herdr/send-skill.ts) show under the steps
// that sent them, as on the desktop (desktop-native/internal/app/hdc_filecards.go):
// a picture for an image, a widget's page drawn as Alma's chat draws
// widgetRenderer, otherwise a card that opens the file. The Mac
// serves only what a call in the pane's own transcript sent
// (GET /api/herdr/sent, server-go/internal/herdr/sent.go).

import SwiftUI

enum HerdrSent {
    /// One file an `alma send` gave the user; a widget's is a page to
    /// draw, titled by the words after its path.
    struct Sent: Hashable {
        var path: String
        var widget = false
        var title = ""
    }

    /// The files a call sent, in order.
    static func files(_ tool: HerdrToolCall) -> [String] {
        tool.sent.map(\.path)
    }

    /// What a call sent, in order (`HerdrToolCall.sent`), read as
    /// hdcSentCalls on the desktop does: what `alma send` printed says it,
    /// whatever the command line looks like (`"$A" send file …`, `"$F"`, a
    /// script), and even when a later step failed. Without that, as with an
    /// older CLI, the command line of a finished, successful shell call does.
    static func sends(_ tool: HerdrToolCall) -> [Sent] {
        guard tool.done else { return [] }
        let command = tool.name == "Bash" ? tool.string("command") : nil
        var said = sends(output: tool.result ?? "")
        if said.isEmpty {
            return tool.isError ? [] : command.map { sends(command: $0) } ?? []
        }
        guard said.contains(where: \.widget) else { return said }
        // A widget's page runs, and can write to the agent. Words in a file
        // the agent only read must not draw one: it stays a card.
        let named = command.map { sends(command: $0) } ?? []
        let asked = command?.contains("send widget") ?? false
        for i in said.indices where said[i].widget {
            said[i].widget = asked
            if let n = named.first(where: { $0.widget && $0.path == said[i].path }) { said[i].title = n.title }
        }
        return said
    }

    /// What the lines `alma send` prints in a herdr pane (bin/alma) say was
    /// sent, in order. An older CLI's bare file name says too little.
    static func sends(output: String) -> [Sent] {
        guard holds(output, "their Alma chat") else { return [] }
        let kinds = [(" to the user: it shows in their Alma chat as a file they can open.", false),
                     (" to the user: their Alma chat draws it as a live widget.", true)]
        var out: [Sent] = []
        // CRLF is one Character, and a newline.
        for line in output.split(whereSeparator: \.isNewline) where line.hasPrefix("✅ Sent ") {
            var said = line.dropFirst("✅ Sent ".count)
            while let c = said.last, c.isWhitespace { said.removeLast() }
            for (end, widget) in kinds where said.hasSuffix(end) {
                let path = String(said.dropLast(end.count))
                if isAbsolute(path) { out.append(Sent(path: path, widget: widget)) }
            }
        }
        return out
    }

    /// Whether `text` has `word` in it, by bytes: every call of a chat is
    /// asked as it is read, and `contains` goes Character by Character.
    private static func holds(_ text: String, _ word: StaticString) -> Bool {
        var text = text
        return text.withUTF8 { t in
            guard let base = t.baseAddress else { return false }
            return memmem(base, t.count, word.utf8Start, word.utf8CodeUnitCount) != nil
        }
    }

    static func files(command cmd: String) -> [String] {
        sends(command: cmd).map(\.path)
    }

    /// The files a shell command sends with `alma send file|photo …`: the
    /// paths as written when absolute or `~/…` (the Mac expands `~`), in
    /// order. Reads a command as SentFiles in server-go and hdcSentCalls on
    /// the desktop do.
    static func sends(command cmd: String) -> [Sent] {
        guard cmd.contains("send") else { return [] }
        let words = shellWords(cmd)
        let ops: Set<String> = ["&&", "||", ";", "|", "&"]
        var out: [Sent] = []
        var i = 0
        while i + 2 < words.count {
            defer { i += 1 }
            let w = words[i]
            guard w == "alma" || w.hasSuffix("/alma"), words[i + 1] == "send" else { continue }
            // A command, not a word of another's.
            if i > 0, !ops.contains(words[i - 1]) { continue }
            switch words[i + 2] {
            case "file", "document", "doc", "photo", "image", "audio", "music", "video", "widget": break
            default: continue
            }
            let widget = words[i + 2] == "widget"
            var j = i + 3
            while j < words.count {
                let a = words[j]
                if ops.contains(a) { break }
                if a == "--chat" || a == "--thread" || a == "--text" {
                    j += 2
                    continue
                }
                if isAbsolute(a) {
                    var sent = Sent(path: a, widget: widget)
                    if widget {
                        sent.title = words[(j + 1)...].prefix { !ops.contains($0) }.joined(separator: " ")
                    }
                    out.append(sent)
                }
                break
            }
        }
        return out
    }

    /// Absolute on the computer that ran it: `/…`, `~/…`, or `C:\…`.
    static func isAbsolute(_ p: String) -> Bool {
        if p.hasPrefix("/") || p.hasPrefix("~/") { return true }
        let u = p.utf8
        guard u.count >= 3 else { return false }
        let b0 = u[u.startIndex]
        let b1 = u[u.index(after: u.startIndex)]
        let b2 = u[u.index(u.startIndex, offsetBy: 2)]
        let isAlpha = (b0 >= 65 && b0 <= 90) || (b0 >= 97 && b0 <= 122)
        return isAlpha && b1 == 58 && (b2 == 47 || b2 == 92)
    }

    /// The file's name, whichever separator the computer uses.
    static func name(_ path: String) -> String {
        path.split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? path
    }

    /// The route that serves a file this pane's agent sent.
    static func url(pane: String, path: String) -> String {
        var c = URLComponents()
        c.path = "/api/herdr/sent"
        c.queryItems = [URLQueryItem(name: "pane", value: pane), URLQueryItem(name: "path", value: path)]
        // URLComponents leaves "+" alone, which a query decodes as a space.
        c.percentEncodedQuery = c.percentEncodedQuery?.replacingOccurrences(of: "+", with: "%2B")
        return c.string ?? c.path
    }

    /// Splits a command line as a shell would its words: quotes and
    /// backslashes, with && || ; | & and newlines words of their own, and
    /// redirections left out.
    static func shellWords(_ s: String) -> [String] {
        var words: [String] = []
        var b = String.UnicodeScalarView()
        var inWord = false
        // Part of the word was quoted, so its digits are no descriptor.
        var quoted = false
        // The next word is where a redirection goes.
        var target = false
        func flush() {
            if inWord {
                if !target { words.append(String(b)) }
                b = String.UnicodeScalarView()
                inWord = false
                quoted = false
                target = false
            }
        }
        let rs = Array(s.unicodeScalars)
        let escapable: Set<Unicode.Scalar> = ["\"", "\\", "$", "`"]
        var i = 0
        while i < rs.count {
            let r = rs[i]
            switch r {
            case "'":
                inWord = true
                quoted = true
                i += 1
                while i < rs.count, rs[i] != "'" {
                    b.append(rs[i])
                    i += 1
                }
            case "\"":
                inWord = true
                quoted = true
                i += 1
                while i < rs.count, rs[i] != "\"" {
                    if rs[i] == "\\", i + 1 < rs.count, escapable.contains(rs[i + 1]) { i += 1 }
                    b.append(rs[i])
                    i += 1
                }
            case "\\" where i + 1 < rs.count:
                i += 1
                if rs[i] != "\n" {
                    inWord = true
                    quoted = true
                    b.append(rs[i])
                }
            case " ", "\t":
                flush()
            case "\n", ";":
                flush()
                target = false
                words.append(";")
            case "<", ">":
                // 2>&1, >/dev/null, &>log: the digits right before it are its own.
                if inWord, !quoted, b.allSatisfy({ ("0"..."9").contains($0) }) {
                    b = String.UnicodeScalarView()
                    inWord = false
                }
                flush()
                while i + 1 < rs.count, ["<", ">", "&", "|"].contains(rs[i + 1]) { i += 1 }
                target = true
            case "&" where i + 1 < rs.count && rs[i + 1] == ">":
                flush()
            case "&", "|":
                flush()
                target = false
                var op = String(r)
                if i + 1 < rs.count, rs[i + 1] == r {
                    op += String(r)
                    i += 1
                }
                words.append(op)
            default:
                inWord = true
                b.append(r)
            }
            i += 1
        }
        flush()
        return words
    }

    /// Fetches a sent file, or says why it can't be had in a line.
    static func fetch(_ backend: any Backend, pane: String, path: String) async throws -> Data {
        try await fetch(backend, route: url(pane: pane, path: path))
    }

    /// Fetches a file the Mac serves at `route` (a herdr send, or a file a
    /// reply hands over in metadata.endResources), or says why it can't.
    static func fetch(_ backend: any Backend, route: String) async throws -> Data {
        let r = try await backend.get(route)
        if r.isOK { return r.body }
        switch r.status {
        case 404 where r.json?["error"]?.string == "Route not found":
            throw APIError(status: 404, message: String(localized: "Update Alma on your computer to open files agents send."))
        case 404:
            throw APIError(status: 404, message: String(localized: "This file is no longer on your computer."))
        case 413:
            throw APIError(status: 413, message: String(localized: "This file is too large to open on the phone."))
        default:
            throw APIError(status: r.status, message: "HTTP \(r.status)")
        }
    }
}

extension HerdrChatItem {
    /// The pictures this call sent, for paging in the lightbox.
    func sentImageURLs(pane: String) -> [String] {
        guard kind == .tool, let tool else { return [] }
        return HerdrSent.files(tool).filter { FileKind.isImage(HerdrSent.name($0)) }.map { HerdrSent.url(pane: pane, path: $0) }
    }
}

/// Under a group of steps, the files its calls sent: pictures as
/// pictures, other files as cards.
struct AgentSentFiles: View {
    let tools: [HerdrToolCall]
    @Environment(\.herdrPaneID) private var paneID

    var body: some View {
        var seen = Set<String>()
        let files = tools.flatMap(\.sent).filter { seen.insert($0.path).inserted }
        if let paneID, !files.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(files, id: \.path) { sent in
                    let path = sent.path
                    if sent.widget {
                        AgentSentWidget(paneID: paneID, path: path, title: sent.title)
                    } else if FileKind.isImage(HerdrSent.name(path)) {
                        RemoteImage(url: HerdrSent.url(pane: paneID, path: path))
                    } else {
                        SentFileCard(name: HerdrSent.name(path), route: HerdrSent.url(pane: paneID, path: path))
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

/// A page the agent sent with `alma send widget`, brought over from the Mac
/// and drawn as Alma's chat draws a widgetRenderer call. Its sendPrompt goes
/// to the pane's agent. A page that can't be had or drawn stays a file card.
struct AgentSentWidget: View {
    let paneID: String
    let path: String
    let title: String
    @Environment(AppModel.self) private var app: AppModel?
    /// The pane's computer: a second paired one serves its own files.
    @Environment(\.herdrComputer) private var computer
    @Environment(\.herdrSendPrompt) private var sendPrompt
    @State private var html: String?
    @State private var asFile = false

    /// Pages as last fetched, so a row scrolled back shows at once.
    @MainActor private static var pages: [String: String] = [:]

    private var route: String { HerdrSent.url(pane: paneID, path: path) }

    var body: some View {
        Group {
            if asFile {
                SentFileCard(name: HerdrSent.name(path), route: route)
            } else {
                VStack(alignment: .leading, spacing: 6) {
                    if !title.isEmpty {
                        Text(title)
                            .font(.footnote.weight(.medium))
                            .foregroundStyle(Theme.Text.secondary)
                            .lineLimit(1)
                    }
                    if let html {
                        WidgetView(html: html, onPrompt: sendPrompt) { asFile = true }
                    } else {
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .fill(Theme.Surface.code)
                            .frame(maxWidth: .infinity)
                            .frame(height: 120)
                            .overlay { ProgressView() }
                    }
                }
            }
        }
        .task(id: route) { await load() }
    }

    private func load() async {
        if let page = Self.pages[route] { html = page }
        guard let backend = app?.backend(on: computer) else { return }
        do {
            // Fetched again each time it shows: the chat shows what the file holds now.
            let data = try await HerdrSent.fetch(backend, route: route)
            guard let page = String(data: data, encoding: .utf8), !page.isEmpty else {
                asFile = true
                return
            }
            Self.pages[route] = page
            html = page
        } catch is CancellationError {
        } catch {
            if html == nil { asFile = true }
        }
    }
}

/// A sent file's card: a tap brings it over from `route` (a backend path, or
/// a chat file part's url) and opens it in the file preview, or the share
/// sheet for what the phone can't show itself.
struct SentFileCard: View {
    let name: String
    let route: String
    var detail: String? = nil
    /// A one-line capsule (the Today page's rows) instead of the card.
    var compact = false
    /// A list row (a form's section) instead of the card: no surface of its own.
    var row = false
    @Environment(AppModel.self) private var app: AppModel?
    /// The pane's computer: a second paired one serves its own files.
    @Environment(\.herdrComputer) private var computer
    @State private var loading = false
    @State private var preview: SentFileSource?
    @State private var shared: ExportedFiles?
    @State private var failure: String?

    var body: some View {
        Button(action: open) {
            if compact {
                HStack(spacing: 5) {
                    Image(systemName: FileKind.of(name: name, isDirectory: false).symbol)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(Theme.accent)
                        .opacity(loading ? 0 : 1)
                        .overlay { if loading { ProgressView().controlSize(.mini) } }
                    Text(name)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(Theme.Personal.ink)
                        .lineLimit(1)
                }
                .padding(.horizontal, 9)
                .frame(maxWidth: 150)
                .frame(height: 28)
                .background(Theme.Personal.well, in: Capsule())
            } else if row {
                HStack(spacing: 12) {
                    Image(systemName: FileKind.of(name: name, isDirectory: false).symbol)
                        .font(.title3)
                        .foregroundStyle(Theme.accent)
                        .frame(width: 28)
                        .opacity(loading ? 0 : 1)
                        .overlay { if loading { ProgressView().controlSize(.small) } }
                    VStack(alignment: .leading, spacing: 1) {
                        Text(name)
                            .foregroundStyle(Theme.Text.primary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        if let detail {
                            Text(detail).font(.caption).foregroundStyle(Theme.Text.secondary)
                        }
                    }
                    Spacer(minLength: 0)
                }
                .contentShape(Rectangle())
            } else {
                FileChip(name: name, mediaType: "", loading: loading, detail: detail)
            }
        }
        .buttonStyle(.pressable)
        .disabled(loading)
        .accessibilityLabel(Text(name))
        .accessibilityHint(Text("Open file"))
        .sheet(item: $preview) { source in
            NavigationStack {
                FilePreviewView(ws: source, path: source.name)
                    .toolbar {
                        ToolbarItem(placement: .topBarLeading) {
                            Button("Done") { preview = nil }.fontWeight(.semibold)
                        }
                    }
            }
            .tint(Theme.accent)
            .presentationDragIndicator(.visible)
        }
        .sheet(item: $shared) { ActivitySheet(urls: $0.urls) }
        .alert("Couldn't open", isPresented: Binding(get: { failure != nil }, set: { if !$0 { failure = nil } })) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(failure ?? "")
        }
    }

    private func open() {
        guard let backend = app?.backend(on: computer), !loading else { return }
        Haptics.selection()
        loading = true
        Task {
            defer { loading = false }
            do {
                let data: Data
                if route.hasPrefix("/") {
                    data = try await HerdrSent.fetch(backend, route: route)
                } else if let path = AlmaAPI.backendImagePath(for: route) {
                    // A chat's file part: the Mac's own URL (localhost) or a file on it.
                    data = try await HerdrSent.fetch(backend, route: path)
                } else if let api = app?.api(on: computer) {
                    // A data: URL, or a file on the open web.
                    data = try await api.imageData(url: route)
                } else {
                    return
                }
                let source = SentFileSource(name: name, data: data)
                if source.previewable {
                    preview = source
                } else {
                    let url = try source.copy()
                    shared = ExportedFiles(urls: [url])
                }
            } catch {
                failure = error.localizedDescription
            }
        }
    }
}

/// One sent file, already on the phone, as the file preview reads files.
@MainActor
final class SentFileSource: FileSource, Identifiable {
    let name: String
    let data: Data
    let id = UUID()

    init(name: String, data: Data) {
        self.name = name
        self.data = data
    }

    /// The preview shows documents, media, pages, and text; anything else
    /// (an archive, an installer) goes to the share sheet instead.
    var previewable: Bool {
        FileKind.isDocument(name) || FileKind.isMedia(name) || FileKind.isImage(name) || FileKind.isPage(name) || text != nil
    }

    private var text: String? {
        guard !data.contains(0) else { return nil }
        return String(data: data, encoding: .utf8)
    }

    /// The bytes under the file's own name, in a folder of their own.
    func copy() throws -> URL {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("sent", isDirectory: true)
            .appendingPathComponent(id.uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let url = dir.appendingPathComponent(name)
        try data.write(to: url, options: .atomic)
        return url
    }

    var hasNoFolder: Bool { true }
    var filesLoaded: Bool { true }
    var filesError: String? { nil }
    func children(of path: String?) -> [FileNode] { [] }
    func loadFiles() async {}

    func fileContent(_ path: String) async throws -> FileContent {
        guard path == name, let text else { throw APIError(status: 404, message: String(localized: "This file is no longer on your computer.")) }
        let limit = 400_000
        let shown = text.utf8.count > limit ? String(decoding: Data(text.utf8.prefix(limit)), as: UTF8.self) : text
        return FileContent([
            "content": .string(shown),
            "language": .string((name as NSString).pathExtension.lowercased()),
            "size": .number(Double(data.count)),
            "truncated": .bool(shown.utf8.count < text.utf8.count),
        ])
    }

    func fileBytes(_ path: String) async throws -> Data {
        guard path == name else { throw APIError(status: 404, message: String(localized: "This file is no longer on your computer.")) }
        return data
    }

    func version(of path: String) -> Int? { nil }
}

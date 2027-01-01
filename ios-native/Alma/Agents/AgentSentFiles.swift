// The files an agent in a herdr pane sends the user with `alma send
// file|photo|widget …` (electron/herdr/send-skill.ts) show under the steps
// that sent them, as on the desktop (desktop-native/internal/app/hdc_filecards.go):
// a picture for an image, a widget's page drawn as Alma's chat draws
// widgetRenderer, otherwise a card that opens the file. The Mac
// serves only what a call in the pane's own transcript sent
// (GET /api/herdr/sent, server-go/internal/herdr/sent.go).

import SwiftUI

enum HerdrSent {
    /// One file an `alma send` gave the user, and what the agent said it is
    /// (its caption); a widget's is a page to draw, titled by its caption.
    struct Sent: Hashable {
        var path: String
        var widget = false
        var caption = ""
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
    /// The caption is on the line after it; a CLI from before captions printed
    /// none, and there it is the words the command line has after the path.
    static func sends(_ tool: HerdrToolCall) -> [Sent] {
        guard tool.done else { return [] }
        let command = tool.name == "Bash" ? tool.string("command") : nil
        var said = sends(output: tool.result ?? "")
        if said.isEmpty {
            return tool.isError ? [] : command.map { sends(command: $0) } ?? []
        }
        // A widget's page runs, and can write to the agent. Words in a file
        // the agent only read must not draw one: it stays a card.
        let asked = command?.contains("send widget") ?? false
        var named = command.map { sends(command: $0) } ?? []
        for i in said.indices {
            // One send, one line.
            if let n = named.firstIndex(where: { $0.path == said[i].path && $0.widget == said[i].widget }) {
                if said[i].caption.isEmpty { said[i].caption = named[n].caption }
                named.remove(at: n)
            }
            if said[i].widget { said[i].widget = asked }
        }
        return said
    }

    /// What several calls sent, each file once, where it first came: a
    /// caption said later is the one that counts.
    static func once(_ sent: [Sent]) -> [Sent] {
        var out: [Sent] = []
        var at: [String: Int] = [:]
        for s in sent {
            if let i = at[s.path] {
                if !s.caption.isEmpty { out[i].caption = s.caption }
            } else {
                at[s.path] = out.count
                out.append(s)
            }
        }
        return out
    }

    /// What the lines `alma send` prints in a herdr pane (bin/alma) say was
    /// sent, in order. An older CLI's bare file name says too little.
    static func sends(output: String) -> [Sent] {
        guard holds(output, "their Alma chat") else { return [] }
        let kinds = [(" to the user: it shows in their Alma chat as a file they can open.", false),
                     (" to the user: their Alma chat draws it as a live widget.", true)]
        var out: [Sent] = []
        // The line before was a send's: this one may say what it is.
        var after = false
        // CRLF is one Character, and a newline.
        for line in output.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline) {
            let captioned = after
            after = false
            if captioned, line.hasPrefix("Caption: ") {
                out[out.count - 1].caption = line.dropFirst("Caption: ".count).trimmingCharacters(in: .whitespaces)
                continue
            }
            guard line.hasPrefix("✅ Sent ") else { continue }
            var said = line.dropFirst("✅ Sent ".count)
            while let c = said.last, c.isWhitespace { said.removeLast() }
            for (end, widget) in kinds where said.hasSuffix(end) {
                let path = String(said.dropLast(end.count))
                if isAbsolute(path) {
                    out.append(Sent(path: path, widget: widget))
                    after = true
                }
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
            // As bin/alma reads them: the path, then the caption's words,
            // with flags anywhere among them.
            var said: [String] = []
            var flag = ""
            var j = i + 3
            while j < words.count, !ops.contains(words[j]) {
                defer { j += 1 }
                guard valued.contains(words[j]) else {
                    said.append(words[j])
                    continue
                }
                if j + 1 < words.count, !ops.contains(words[j + 1]) {
                    if words[j] == "--caption" { flag = words[j + 1] }
                    j += 1
                }
            }
            guard let path = said.first, isAbsolute(path) else { continue }
            let caption = (flag.isEmpty ? said.dropFirst().joined(separator: " ") : flag)
                .split(whereSeparator: \.isWhitespace).joined(separator: " ")
            // "$NOTE" is what the shell was told, not what was said.
            out.append(Sent(path: path, widget: words[i + 2] == "widget", caption: shellFills(caption) ? "" : caption))
        }
        return out
    }

    /// `alma send`'s flags that take a value.
    private static let valued: Set<String> = [
        "--caption", "--chat", "--thread", "--text", "--asset", "--desc", "--description", "--id", "--card-id",
    ]

    /// Whether the shell still had to fill something in: `$NOTE`, `${…}`,
    /// `$(…)`, a backtick. `$5` is a price.
    private static func shellFills(_ text: String) -> Bool {
        text.range(of: #"\$[A-Za-z_{(]|`"#, options: .regularExpression) != nil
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
        throw refusal(status: r.status, body: r.body)
    }

    /// Why the Mac didn't hand the file over.
    static func refusal(status: Int, body: Data) -> APIError {
        let r = HTTPResponse(status: status, headers: [:], body: body)
        switch status {
        case 404 where r.json?["error"]?.string == "Route not found":
            return APIError(status: 404, message: String(localized: "Update Alma on your computer to open files agents send."))
        case 404:
            return APIError(status: 404, message: String(localized: "This file is no longer on your computer."))
        case 413:
            return APIError(status: 413, message: String(localized: "This file is too large to open on the phone."))
        default:
            return APIError(status: status, message: "HTTP \(status)")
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

/// What the sender said a picture or a video is, right under it.
struct SentCaption: View {
    let text: String

    init(_ text: String?) { self.text = text ?? "" }

    var body: some View {
        if !text.isEmpty {
            Text(text)
                .font(.footnote)
                .foregroundStyle(Theme.Text.secondary)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: 300, alignment: .leading)
                .padding(.horizontal, 2)
                // Its picture's, not the next one's.
                .padding(.bottom, 6)
        }
    }
}

/// Under a group of steps, the files its calls sent: pictures as
/// pictures, videos as video cards, widgets drawn, other files as cards,
/// each with what the agent said it is.
struct AgentSentFiles: View {
    let tools: [HerdrToolCall]
    @Environment(\.herdrPaneID) private var paneID

    var body: some View {
        let files = HerdrSent.once(tools.flatMap(\.sent))
        if let paneID, !files.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(files, id: \.path) { sent in
                    let path = sent.path
                    let name = HerdrSent.name(path)
                    let route = HerdrSent.url(pane: paneID, path: path)
                    if sent.widget {
                        AgentSentWidget(paneID: paneID, path: path, title: sent.caption)
                    } else if FileKind.isImage(name) {
                        VStack(alignment: .leading, spacing: 5) {
                            RemoteImage(url: route)
                            SentCaption(sent.caption)
                        }
                    } else if ChatFilePart.isVideoName(name) {
                        VStack(alignment: .leading, spacing: 5) {
                            ChatVideoCard(url: route, name: name)
                            SentCaption(sent.caption)
                        }
                    } else {
                        SentFileCard(name: name, route: route, caption: sent.caption)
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
                SentFileCard(name: HerdrSent.name(path), route: route, caption: title)
            } else if let html {
                WidgetView(
                    html: html,
                    titleOverride: title.isEmpty ? HerdrSent.name(path) : title,
                    herdrPane: paneID,
                    herdrPath: path,
                    computer: computer,
                    onPrompt: sendPrompt
                ) { asFile = true }
            } else {
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .fill(Theme.Surface.code)
                    .frame(maxWidth: .infinity)
                    .frame(height: 120)
                    .overlay { ProgressView() }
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
/// sheet for what the phone can't show itself. A tap meanwhile holds it, and
/// the next goes on from there; the file comes whether or not the card is
/// still on screen (SentDownloads).
struct SentFileCard: View {
    let name: String
    let route: String
    var detail: String? = nil
    /// What the sender said the file is, in full on the card.
    var caption: String? = nil
    /// A one-line capsule (the Today page's rows) instead of the card.
    var compact = false
    /// A list row (a form's section) instead of the card: no surface of its own.
    var row = false
    @Environment(AppModel.self) private var app: AppModel?
    /// The pane's computer: a second paired one serves its own files.
    @Environment(\.herdrComputer) private var computer
    /// Bringing over what isn't a file of the computer's (a data: URL, the web).
    @State private var reading = false
    @State private var preview: SentFileSource?
    @State private var shared: ExportedFiles?
    @State private var failure: String?
    @State private var onScreen = false

    /// The computer's own path of the file: a chat's file part has the Mac's
    /// URL (localhost) or a file on it.
    private var path: String? { AlmaAPI.backendImagePath(for: route) }

    var body: some View {
        let item = path.flatMap { SentDownloads.shared[SentDownloads.key(computer, $0, in: app)] }
        let loading = reading || item?.phase == .running
        let detail = item?.note ?? detail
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
                            Text(detail).font(.caption.monospacedDigit()).foregroundStyle(Theme.Text.secondary)
                        }
                    }
                    Spacer(minLength: 0)
                }
                .contentShape(Rectangle())
            } else {
                FileChip(name: name, mediaType: "", loading: loading, detail: detail, caption: caption, note: item?.note)
            }
        }
        .buttonStyle(.pressable)
        .disabled(reading)
        .accessibilityLabel(Text(name))
        .accessibilityValue(Text(item?.note ?? caption ?? ""))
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
        .onAppear { onScreen = true }
        .onDisappear { onScreen = false }
        .alert("Couldn't open", isPresented: Binding(get: { failure != nil }, set: { if !$0 { failure = nil } })) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(failure ?? "")
        }
    }

    private func open() {
        guard let app, !reading else { return }
        guard let path else { return readElsewhere(app) }
        let downloads = SentDownloads.shared
        if let item = downloads[SentDownloads.key(computer, path, in: app)], item.phase == .running {
            // Not the second tap of a double one.
            guard item.startedAt < .now - 0.6 else { return }
            Haptics.selection()
            downloads.pause(item)
            return
        }
        Haptics.selection()
        let item = downloads.start(name: name, route: path, on: computer, in: app)
        let run = item.run
        Task {
            if let file = await run?.value {
                // Left meanwhile: it is here, for the next tap.
                guard onScreen else { return }
                do { show(try SentFileSource(file: file)) } catch { failure = error.localizedDescription }
            } else if item.phase == .failed {
                Haptics.notify(.error)
                failure = item.error
            }
        }
    }

    /// A data: URL, or a file on the open web.
    private func readElsewhere(_ app: AppModel) {
        guard let api = app.api(on: computer) else { return }
        Haptics.selection()
        reading = true
        Task {
            defer { reading = false }
            do {
                show(try SentFileSource(name: name, data: await api.imageData(url: route)))
            } catch {
                failure = error.localizedDescription
            }
        }
    }

    private func show(_ source: SentFileSource) {
        if source.previewable {
            preview = source
        } else {
            do { shared = ExportedFiles(urls: [try source.copy()]) } catch { failure = error.localizedDescription }
        }
    }
}

/// One sent file, already on the phone, as the file preview reads files.
@MainActor
final class SentFileSource: FileSource, Identifiable {
    let name: String
    let data: Data
    let id = UUID()
    /// Where it is on the disk, under its own name.
    private let file: URL?

    init(name: String, data: Data) {
        self.name = name
        self.data = data
        file = nil
    }

    /// One SentStore keeps: read from there as it is needed, not into memory.
    init(file: URL) throws {
        name = file.lastPathComponent
        data = try Data(contentsOf: file, options: .mappedIfSafe)
        self.file = file
    }

    /// The preview shows documents, media, pages, and text; anything else
    /// (an archive, an installer) goes to the share sheet instead.
    var previewable: Bool {
        FileKind.isDocument(name) || FileKind.isMedia(name) || FileKind.isImage(name) || FileKind.isPage(name) || text != nil
    }

    /// The file as text, as much of it as the preview shows.
    private var text: String? {
        let head = data.prefix(400_000)
        guard !head.contains(0) else { return nil }
        // Cut off, the last character may be only half there.
        return (0 ... (head.count < data.count ? 3 : 0)).lazy.compactMap { String(data: head.dropLast($0), encoding: .utf8) }.first
    }

    /// The bytes under the file's own name, in a folder of their own.
    func copy() throws -> URL {
        if let file { return file }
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
        return FileContent([
            "content": .string(text),
            "language": .string((name as NSString).pathExtension.lowercased()),
            "size": .number(Double(data.count)),
            "truncated": .bool(text.utf8.count < data.count),
        ])
    }

    func fileBytes(_ path: String) async throws -> Data {
        guard path == name else { throw APIError(status: 404, message: String(localized: "This file is no longer on your computer.")) }
        return data
    }

    func version(of path: String) -> Int? { nil }
}

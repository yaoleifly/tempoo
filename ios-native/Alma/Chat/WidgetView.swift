// Generative-UI widgets (the widgetRenderer tool and `alma send widget`):
// flowcharts, charts, reports, screenshot showcases, and small interactive
// pages. Every finished card is framed in an Artifact Card container with a
// compact header bar (title, full-screen open button, and one-click web share
// button backed by share.alma.now / self-hosted share-server). Companion local
// assets (`./assets/...` or Herdr sibling images) are transparently fetched
// over the active LAN/Relay backend via a custom `alma-card://` scheme handler.

import SwiftUI
import UIKit
import WebKit

extension Part {
    /// A finished widgetRenderer call with markup to show.
    var widgetHTML: String? {
        guard isTool, toolName == "widgetRenderer", state != "input-streaming",
              let html = input["html"]?.string, !html.isEmpty else { return nil }
        return html
    }

    var widgetTitle: String { input["title"]?.string ?? "" }
    var widgetDescription: String { input["description"]?.string ?? "" }
    var widgetCardID: String { input["cardId"]?.string ?? "" }
    var widgetVersion: Int { Int(input["version"]?.double ?? 0) }
    var widgetSeamless: Bool { input["seamless"]?.bool == true }
}

// MARK: - Share state store

struct CardShareInfo: Equatable, Sendable {
    let sourceKey: String
    let cardId: String
    let slug: String
    let shareUrl: String
    let title: String
    let expiresAt: String
    let updatedAt: String

    init?(_ v: JSONValue?) {
        guard let sk = v?["sourceKey"]?.string, !sk.isEmpty,
              let slug = v?["slug"]?.string, !slug.isEmpty,
              let url = v?["shareUrl"]?.string, !url.isEmpty else { return nil }
        sourceKey = sk
        cardId = v?["cardId"]?.string ?? ""
        self.slug = slug
        shareUrl = url
        title = v?["title"]?.string ?? ""
        expiresAt = v?["expiresAt"]?.string ?? ""
        updatedAt = v?["updatedAt"]?.string ?? ""
    }
}

@MainActor
@Observable
final class CardShareStore {
    static let shared = CardShareStore()
    var shares: [String: CardShareInfo] = [:]
    var busy: Set<String> = []
    var errors: [String: String] = [:]
    private var loaded = false

    func applyEvent(_ data: JSONValue) {
        guard let sk = data["sourceKey"]?.string, !sk.isEmpty else { return }
        if data["revoked"]?.bool == true {
            shares.removeValue(forKey: sk)
            return
        }
        if let info = CardShareInfo(data["share"]) {
            shares[sk] = info
        }
    }

    func loadIfNeeded(backend: any Backend) async {
        guard !loaded else { return }
        loaded = true
        do {
            let r = try await backend.get("/api/cards/shares")
            guard r.isOK, let arr = r.json?["shares"]?.array else { return }
            var map: [String: CardShareInfo] = [:]
            for item in arr {
                if let info = CardShareInfo(item) { map[info.sourceKey] = info }
            }
            shares = map
        } catch {
            loaded = false
        }
    }

    func share(
        backend: any Backend,
        sourceKey: String,
        cardID: String,
        title: String,
        description: String,
        html: String,
        herdrPane: String,
        herdrPath: String,
        dark: Bool,
        expiresInDays: Int = 0
    ) async -> CardShareInfo? {
        guard !busy.contains(sourceKey) else { return shares[sourceKey] }
        busy.insert(sourceKey)
        errors.removeValue(forKey: sourceKey)
        defer { busy.remove(sourceKey) }

        var obj: [String: JSONValue] = [
            "sourceKey": .string(sourceKey),
            "dark": .bool(dark),
            "expiresInDays": .number(Double(expiresInDays)),
        ]
        if !cardID.isEmpty { obj["cardId"] = .string(cardID) }
        if !title.isEmpty { obj["title"] = .string(title) }
        if !description.isEmpty { obj["description"] = .string(description) }
        if !html.isEmpty { obj["html"] = .string(html) }
        if !herdrPane.isEmpty { obj["herdrPane"] = .string(herdrPane) }
        if !herdrPath.isEmpty { obj["herdrPath"] = .string(herdrPath) }

        do {
            let r = try await backend.post("/api/cards/share", json: .object(obj))
            if r.isOK, let info = CardShareInfo(r.json) {
                shares[sourceKey] = info
                return info
            }
            errors[sourceKey] = r.json?["error"]?.string ?? "Share failed (\(r.status))"
        } catch {
            errors[sourceKey] = error.localizedDescription
        }
        return nil
    }

    func updateExpiry(backend: any Backend, sourceKey: String, slug: String, days: Int) async {
        guard !busy.contains(sourceKey) else { return }
        busy.insert(sourceKey)
        errors.removeValue(forKey: sourceKey)
        defer { busy.remove(sourceKey) }
        let body: JSONValue = .object([
            "sourceKey": .string(sourceKey),
            "slug": .string(slug),
            "expiresInDays": .number(Double(days)),
        ])
        do {
            let r = try await backend.request("PATCH", "/api/cards/share", headers: ["content-type": "application/json"], body: body.encoded())
            if r.isOK, let info = CardShareInfo(r.json) {
                shares[sourceKey] = info
            } else {
                errors[sourceKey] = r.json?["error"]?.string ?? "Failed to update expiry"
            }
        } catch {
            errors[sourceKey] = error.localizedDescription
        }
    }

    func unshare(backend: any Backend, sourceKey: String, slug: String) async {
        guard !busy.contains(sourceKey) else { return }
        busy.insert(sourceKey)
        errors.removeValue(forKey: sourceKey)
        defer { busy.remove(sourceKey) }
        var comps = URLComponents()
        comps.path = "/api/cards/share"
        comps.queryItems = [
            URLQueryItem(name: "sourceKey", value: sourceKey),
            URLQueryItem(name: "slug", value: slug),
        ]
        do {
            let r = try await backend.delete(comps.string ?? "/api/cards/share")
            if r.isOK {
                shares.removeValue(forKey: sourceKey)
            } else {
                errors[sourceKey] = r.json?["error"]?.string ?? "Failed to stop sharing"
            }
        } catch {
            errors[sourceKey] = error.localizedDescription
        }
    }
}

@MainActor
private final class WidgetDocumentCache {
    static let shared = WidgetDocumentCache()
    var documents: [String: String] = [:]
    /// Last measured height, so a row scrolled back into view keeps its size.
    var heights: [String: CGFloat] = [:]
    /// Keys the backend could not render (an older Mac without the endpoint).
    var unsupported: Set<String> = []

    static func key(_ html: String, cardID: String, dark: Bool) -> String {
        "\(dark ? "d" : "l")|\(cardID)|\(html.hashValue)"
    }
}

/// Rewrites relative `./assets/<name>` URLs to `alma-card://local/api/cards/<id>/assets/<name>`
/// so WKWebView fetches companion assets cleanly over LAN or E2E Relay.
enum WidgetAssetRewrite {
    private static let assetRe = try! NSRegularExpression(pattern: #"\./assets/([a-zA-Z0-9._-]+)"#)
    private static let attrRe = try! NSRegularExpression(pattern: #"(?i)\b(src|poster)\s*=\s*(?:"([^"]*)"|'([^']*)')"#)

    static func cardAssets(_ html: String, cardID: String) -> String {
        guard !cardID.isEmpty, html.contains("./assets/") else { return html }
        let encodedID = cardID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? cardID
        let ns = html as NSString
        let matches = assetRe.matches(in: html, range: NSRange(location: 0, length: ns.length))
        var result = html
        for m in matches.reversed() {
            let name = ns.substring(with: m.range(at: 1))
            let encName = name.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? name
            let replacement = "alma-card://local/api/cards/\(encodedID)/assets/\(encName)"
            if let range = Range(m.range, in: result) {
                result.replaceSubrange(range, with: replacement)
            }
        }
        return result
    }

    static func herdrAssets(_ html: String, pane: String, htmlPath: String) -> String {
        guard !pane.isEmpty, !htmlPath.isEmpty else { return html }
        let dir = (htmlPath as NSString).deletingLastPathComponent
        let ns = html as NSString
        let matches = attrRe.matches(in: html, range: NSRange(location: 0, length: ns.length))
        var result = html
        for m in matches.reversed() {
            let attr = ns.substring(with: m.range(at: 1))
            let hasDouble = m.range(at: 2).location != NSNotFound
            let quote = hasDouble ? "\"" : "'"
            let val = ns.substring(with: hasDouble ? m.range(at: 2) : m.range(at: 3)).trimmingCharacters(in: .whitespacesAndNewlines)
            let lv = val.lowercased()
            if val.isEmpty || val.hasPrefix("#") || val.hasPrefix("//") ||
                lv.hasPrefix("http://") || lv.hasPrefix("https://") ||
                lv.hasPrefix("data:") || lv.hasPrefix("blob:") ||
                val.hasPrefix("/api/") || lv.hasPrefix("alma-card://") {
                continue
            }
            var ref = val
            if lv.hasPrefix("file://"), let u = URL(string: val) { ref = u.path }
            if !ref.hasPrefix("/") { ref = (dir as NSString).appendingPathComponent(ref) }
            var comps = URLComponents()
            comps.scheme = "alma-card"
            comps.host = "local"
            comps.path = "/api/cards/herdr/asset"
            comps.queryItems = [
                URLQueryItem(name: "pane", value: pane),
                URLQueryItem(name: "path", value: htmlPath),
                URLQueryItem(name: "ref", value: ref),
            ]
            if let urlStr = comps.string, let range = Range(m.range, in: result) {
                result.replaceSubrange(range, with: "\(attr)=\(quote)\(urlStr)\(quote)")
            }
        }
        return result
    }
}

struct WidgetView: View {
    /// The widgetRenderer call, shown as its tool row on a Mac that can't
    /// render widgets; nil for a page a herdr agent sent (AgentSentWidget).
    var part: Part? = nil
    let html: String
    /// Optional explicit metadata for Herdr sent widgets.
    var titleOverride: String? = nil
    var descriptionOverride: String? = nil
    var sourceKeyOverride: String? = nil
    var herdrPane: String = ""
    var herdrPath: String = ""
    var computer: String? = nil
    /// Takes the page's sendPrompt; nil, the chat's thread does.
    var onPrompt: ((String) -> Void)? = nil
    /// Told when the Mac can't render widgets, for a stand-in of the caller's.
    var onUnsupported: (() -> Void)? = nil

    @AppEnvironment private var app
    @Environment(ThreadModel.self) private var thread: ThreadModel?
    @Environment(\.colorScheme) private var scheme
    @State private var document: String?
    @State private var height: CGFloat = 0
    @State private var unsupported = false
    @State private var showFullScreen = false
    @State private var showShareSheet = false
    @State private var activityURL: URL?

    private var cardID: String { part?.widgetCardID ?? "" }
    private var version: Int { part?.widgetVersion ?? 0 }
    private var seamless: Bool { part?.widgetSeamless ?? false }
    private var title: String {
        let t = (titleOverride ?? part?.widgetTitle ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return t.isEmpty ? String(localized: "Interactive Card") : t
    }
    private var subtitle: String {
        (descriptionOverride ?? part?.widgetDescription ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
    }
    private var sourceKey: String {
        if let s = sourceKeyOverride, !s.isEmpty { return s }
        if !cardID.isEmpty { return "card:\(cardID)" }
        if !herdrPane.isEmpty && !herdrPath.isEmpty { return "herdr:\(herdrPane):\(herdrPath)" }
        if let id = part?.toolCallId, !id.isEmpty { return "widget:\(id)" }
        return "widget:\(html.hashValue)"
    }
    private var resolvedHTML: String {
        if !cardID.isEmpty { return WidgetAssetRewrite.cardAssets(html, cardID: cardID) }
        if !herdrPane.isEmpty && !herdrPath.isEmpty { return WidgetAssetRewrite.herdrAssets(html, pane: herdrPane, htmlPath: herdrPath) }
        return html
    }
    private var key: String { WidgetDocumentCache.key(resolvedHTML, cardID: cardID, dark: scheme == .dark) }
    private var activeBackend: (any Backend)? {
        if let computer, let b = app.backend(on: computer) { return b }
        return app.api?.backend
    }

    var body: some View {
        cardRoot
            .task(id: key) {
                if let b = activeBackend { await CardShareStore.shared.loadIfNeeded(backend: b) }
                await load()
            }
            .sheet(isPresented: $showFullScreen) {
                if let document {
                    WidgetFullScreenSheet(
                        title: title,
                        document: document,
                        backend: activeBackend,
                        onShare: {
                            showFullScreen = false
                            if CardShareStore.shared.shares[sourceKey] != nil {
                                showShareSheet = true
                            } else {
                                Task { await publishAndShare() }
                            }
                        },
                        onMessage: { handle($0) }
                    )
                }
            }
            .sheet(isPresented: $showShareSheet) {
                WidgetShareManageSheet(
                    title: title,
                    sourceKey: sourceKey,
                    backend: activeBackend,
                    onUpdate: { Task { _ = await publish() } },
                    onSystemShare: { url in
                        showShareSheet = false
                        activityURL = url
                    }
                )
                .presentationDetents([.medium])
            }
            .sheet(item: Binding(
                get: { activityURL.map { ExportedFiles(urls: [$0]) } },
                set: { if $0 == nil { activityURL = nil } }
            )) { item in
                ActivitySheet(urls: item.urls)
            }
    }

    @ViewBuilder
    private var cardRoot: some View {
        if unsupported {
            if let part { ToolGroupRow(parts: [part]) }
        } else if seamless {
            webBody
        } else {
            cardContainer
        }
    }

    private var cardContainer: some View {
        VStack(alignment: .leading, spacing: 0) {
            cardHeader
            Divider().overlay(Theme.Surface.separator)
            if !subtitle.isEmpty {
                Text(subtitle)
                    .font(.footnote)
                    .foregroundStyle(Theme.Text.secondary)
                    .padding(.horizontal, 14)
                    .padding(.top, 8)
            }
            webBody.padding(8)
        }
        .background(Theme.Surface.card)
        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay {
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(Theme.Surface.separator, lineWidth: 1)
        }
    }

    private var cardHeader: some View {
        let store = CardShareStore.shared
        let share = store.shares[sourceKey]
        let isBusy = store.busy.contains(sourceKey)

        return HStack(spacing: 8) {
            HStack(spacing: 6) {
                Text(title)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(Theme.Text.primary)
                    .lineLimit(1)
                if version > 1 {
                    Text("v\(version)")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(Theme.Text.secondary)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(Theme.Surface.code, in: Capsule())
                }
                if share != nil {
                    Button {
                        Haptics.selection()
                        showShareSheet = true
                    } label: {
                        HStack(spacing: 4) {
                            Circle().fill(Color.green).frame(width: 6, height: 6)
                            Text("Shared")
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(Color.green)
                        }
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2)
                        .background(Color.green.opacity(0.14), in: Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            HStack(spacing: 4) {
                Button {
                    Haptics.selection()
                    showFullScreen = true
                } label: {
                    Image(systemName: "arrow.up.right.square")
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(Theme.Text.secondary)
                        .frame(width: 30, height: 30)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(Text("Open card full screen"))

                Button {
                    Haptics.impact(.light)
                    if share != nil {
                        showShareSheet = true
                    } else {
                        Task { await publishAndShare() }
                    }
                } label: {
                    Group {
                        if isBusy {
                            ProgressView().controlSize(.mini)
                        } else {
                            Image(systemName: "square.and.arrow.up")
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(share != nil ? Theme.accent : Theme.Text.secondary)
                        }
                    }
                    .frame(width: 30, height: 30)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isBusy)
                .accessibilityLabel(Text(share != nil ? "Manage shared link" : "Share as web page"))
            }
        }
        .padding(.leading, 14)
        .padding(.trailing, 8)
        .frame(height: 40)
        .background(Theme.Surface.code.opacity(0.55))
    }

    @ViewBuilder
    private var webBody: some View {
        if let document {
            WidgetWebView(document: document, backend: activeBackend, scrollable: false) { message in
                handle(message)
            }
            .frame(height: max(height, 1))
            .opacity(height > 0 ? 1 : 0)
            .overlay { if height == 0 { placeholder } }
        } else {
            placeholder
        }
    }

    private var placeholder: some View {
        RoundedRectangle(cornerRadius: 10, style: .continuous)
            .fill(Theme.Surface.code)
            .frame(maxWidth: .infinity)
            .frame(height: 120)
            .overlay { ProgressView() }
    }

    private func publish() async -> CardShareInfo? {
        guard let b = activeBackend else { return nil }
        return await CardShareStore.shared.share(
            backend: b,
            sourceKey: sourceKey,
            cardID: cardID,
            title: title,
            description: subtitle,
            html: html,
            herdrPane: herdrPane,
            herdrPath: herdrPath,
            dark: scheme == .dark
        )
    }

    private func publishAndShare() async {
        if let info = await publish(), let url = URL(string: info.shareUrl) {
            UIPasteboard.general.string = info.shareUrl
            Haptics.notify(.success)
            activityURL = url
        } else {
            Haptics.notify(.error)
            showShareSheet = true
        }
    }

    private func load() async {
        let cache = WidgetDocumentCache.shared
        if cache.unsupported.contains(key) { unsupported = true; onUnsupported?(); return }
        height = cache.heights[key] ?? 0
        if let doc = cache.documents[key] { document = doc; return }
        guard let backend = activeBackend else { return }
        let body: JSONValue = .object(["html": .string(resolvedHTML), "isDark": .bool(scheme == .dark)])
        do {
            let r = try await backend.post("/api/generative-ui/document", json: body)
            guard r.isOK, let doc = r.json?["document"]?.string else {
                if r.status == 404 { cache.unsupported.insert(key); unsupported = true; onUnsupported?() }
                return
            }
            cache.documents[key] = doc
            document = doc
        } catch {
            // Tunnel hiccup: leave the placeholder; the task reruns when the row returns.
        }
    }

    private func handle(_ message: [String: Any]) {
        switch message["type"] as? String {
        case "widget-resize":
            guard let h = (message["height"] as? NSNumber)?.doubleValue, h > 0 else { return }
            let next = ceil(CGFloat(h))
            guard abs(next - height) >= 1 else { return }
            height = next
            WidgetDocumentCache.shared.heights[key] = next
        case "open-link":
            guard let s = message["url"] as? String, let url = URL(string: s),
                  ["http", "https"].contains(url.scheme?.lowercased() ?? "") else { return }
            UIApplication.shared.open(url)
        case "send-prompt":
            guard let text = message["text"] as? String, !text.isEmpty else { return }
            if let onPrompt {
                Haptics.impact(.light)
                onPrompt(text)
                return
            }
            guard let thread else { return }
            Haptics.impact(.light)
            Task { await thread.send(text: text, files: []) }
        default:
            break
        }
    }
}

// MARK: - Full-Screen Modal & Share Management Sheet

private struct WidgetFullScreenSheet: View {
    let title: String
    let document: String
    let backend: (any Backend)?
    let onShare: () -> Void
    let onMessage: ([String: Any]) -> Void
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            WidgetWebView(document: document, backend: backend, scrollable: true, onMessage: onMessage)
                .ignoresSafeArea(edges: .bottom)
                .navigationTitle(title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .topBarLeading) {
                        Button("Done") { dismiss() }.fontWeight(.semibold)
                    }
                    ToolbarItem(placement: .topBarTrailing) {
                        Button(action: onShare) {
                            Image(systemName: "square.and.arrow.up")
                        }
                    }
                }
        }
        .tint(Theme.accent)
    }
}

private struct WidgetShareManageSheet: View {
    let title: String
    let sourceKey: String
    let backend: (any Backend)?
    let onUpdate: () -> Void
    let onSystemShare: (URL) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var copied = false

    var body: some View {
        let store = CardShareStore.shared
        let share = store.shares[sourceKey]
        let isBusy = store.busy.contains(sourceKey)
        let err = store.errors[sourceKey]

        NavigationStack {
            List {
                if let err {
                    Section {
                        Text(err).foregroundStyle(.red).font(.footnote)
                    }
                }
                if let share {
                    Section("Public Web Link") {
                        Text(share.shareUrl)
                            .font(.footnote.monospaced())
                            .textSelection(.enabled)
                        Button {
                            UIPasteboard.general.string = share.shareUrl
                            Haptics.notify(.success)
                            copied = true
                        } label: {
                            Label(copied ? "Copied" : "Copy Link", systemImage: copied ? "checkmark" : "doc.on.doc")
                        }
                        if let url = URL(string: share.shareUrl) {
                            Button {
                                onSystemShare(url)
                            } label: {
                                Label("Share…", systemImage: "square.and.arrow.up")
                            }
                            Button {
                                UIApplication.shared.open(url)
                            } label: {
                                Label("Open in Safari", systemImage: "safari")
                            }
                        }
                    }
                    Section("Manage") {
                        Button(action: onUpdate) {
                            Label("Update Published Page", systemImage: "arrow.clockwise")
                        }
                        .disabled(isBusy)

                        Menu {
                            Button("Never expires") {
                                guard let b = backend else { return }
                                Task { await store.updateExpiry(backend: b, sourceKey: sourceKey, slug: share.slug, days: 0) }
                            }
                            Button("7 days") {
                                guard let b = backend else { return }
                                Task { await store.updateExpiry(backend: b, sourceKey: sourceKey, slug: share.slug, days: 7) }
                            }
                            Button("30 days") {
                                guard let b = backend else { return }
                                Task { await store.updateExpiry(backend: b, sourceKey: sourceKey, slug: share.slug, days: 30) }
                            }
                        } label: {
                            Label(
                                share.expiresAt.isEmpty ? "Expiration: Never" : "Expiration: \(String(share.expiresAt.prefix(10)))",
                                systemImage: "clock"
                            )
                        }
                        .disabled(isBusy)

                        Button(role: .destructive) {
                            guard let b = backend else { return }
                            Task {
                                await store.unshare(backend: b, sourceKey: sourceKey, slug: share.slug)
                                if store.shares[sourceKey] == nil { dismiss() }
                            }
                        } label: {
                            Label("Stop Sharing", systemImage: "trash")
                        }
                        .disabled(isBusy)
                    }
                }
            }
            .navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Done") { dismiss() }
                }
            }
        }
    }
}

// MARK: - Custom URL scheme handler for companion card assets over Relay/LAN

private final class WidgetCardSchemeHandler: NSObject, WKURLSchemeHandler {
    var backend: (any Backend)?
    private var tasks: [ObjectIdentifier: Task<Void, Never>] = [:]

    init(backend: (any Backend)?) { self.backend = backend }

    func webView(_ webView: WKWebView, start urlSchemeTask: any WKURLSchemeTask) {
        guard let url = urlSchemeTask.request.url, let backend else {
            urlSchemeTask.didFailWithError(URLError(.resourceUnavailable))
            return
        }
        var path = url.path
        if let q = url.query, !q.isEmpty { path += "?\(q)" }
        let id = ObjectIdentifier(urlSchemeTask as AnyObject)
        tasks[id] = Task { [weak self] in
            defer { Task { @MainActor in self?.tasks.removeValue(forKey: id) } }
            do {
                let r = try await backend.get(path)
                guard !Task.isCancelled else { return }
                let mime = r.headers["content-type"]?.split(separator: ";").first.map(String.init) ?? "application/octet-stream"
                let resp = URLResponse(url: url, mimeType: mime, expectedContentLength: r.body.count, textEncodingName: nil)
                await MainActor.run {
                    guard self?.tasks[id] != nil else { return }
                    urlSchemeTask.didReceive(resp)
                    urlSchemeTask.didReceive(r.body)
                    urlSchemeTask.didFinish()
                }
            } catch {
                guard !Task.isCancelled else { return }
                await MainActor.run {
                    guard self?.tasks[id] != nil else { return }
                    urlSchemeTask.didFailWithError(error)
                }
            }
        }
    }

    func webView(_ webView: WKWebView, stop urlSchemeTask: any WKURLSchemeTask) {
        let id = ObjectIdentifier(urlSchemeTask as AnyObject)
        tasks.removeValue(forKey: id)?.cancel()
    }
}

/// The widget document posts to `window.parent`; at the top level that is the
/// page itself, so a listener relays those messages to the app.
private struct WidgetWebView: UIViewRepresentable {
    let document: String
    let backend: (any Backend)?
    let scrollable: Bool
    let onMessage: ([String: Any]) -> Void

    static let bridge = """
    window.addEventListener('message', function (e) {
      var d = e.data;
      if (d && typeof d === 'object' && typeof d.type === 'string') {
        try { window.webkit.messageHandlers.widget.postMessage(d); } catch (err) { /* handler gone during teardown */ }
      }
    });
    """

    /// A widget is tapped, not hovered: no grey tap box over the hit area,
    /// and a `:hover` look holds only for a pointer (`@media (hover: hover)`),
    /// so a tapped button doesn't keep its hover colour until the next tap.
    static let touch = """
    (function () {
      var st = document.createElement('style');
      st.textContent = 'html{-webkit-tap-highlight-color:transparent}';
      (document.head || document.documentElement).appendChild(st);
      document.addEventListener('touchstart', function () {}, { passive: true });
      function gate(rules, owner) {
        for (var i = rules.length - 1; i >= 0; i--) {
          var r = rules[i];
          if (r.type === 1 && r.selectorText && r.selectorText.indexOf(':hover') >= 0) {
            var sel = r.selectorText, body = r.cssText.slice(r.cssText.indexOf('{'));
            var parts = sel.indexOf('(') < 0 ? sel.split(',') : [sel];
            var hover = parts.filter(function (p) { return p.indexOf(':hover') >= 0; });
            var rest = parts.filter(function (p) { return p.indexOf(':hover') < 0; });
            try {
              owner.deleteRule(i);
              owner.insertRule('@media (hover: hover){' + hover.join(',') + body + '}', i);
              if (rest.length) owner.insertRule(rest.join(',') + body, i);
            } catch (e) {}
          } else if ((r.type === 4 && !/hover/.test(r.conditionText || (r.media && r.media.mediaText) || '')) || r.type === 12) {
            gate(r.cssRules, r);
          }
        }
      }
      function run() {
        for (var k = 0; k < document.styleSheets.length; k++) {
          try { gate(document.styleSheets[k].cssRules, document.styleSheets[k]); } catch (e) {}
        }
      }
      document.addEventListener('DOMContentLoaded', run);
      window.addEventListener('load', run);
    })();
    """

    func makeCoordinator() -> Coordinator { Coordinator(onMessage: onMessage, backend: backend) }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        let controller = WKUserContentController()
        controller.addUserScript(WKUserScript(source: Self.bridge, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        controller.addUserScript(WKUserScript(source: Self.touch, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        controller.add(context.coordinator, name: "widget")
        config.userContentController = controller
        config.setURLSchemeHandler(context.coordinator.schemeHandler, forURLScheme: "alma-card")
        let web = WKWebView(frame: .zero, configuration: config)
        web.isOpaque = false
        web.backgroundColor = .clear
        web.scrollView.backgroundColor = .clear
        web.scrollView.isScrollEnabled = scrollable
        web.scrollView.bounces = scrollable
        web.scrollView.contentInsetAdjustmentBehavior = scrollable ? .automatic : .never
        web.navigationDelegate = context.coordinator
        web.loadHTMLString(document, baseURL: URL(string: "alma-card://local/"))
        context.coordinator.loaded = document
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {
        context.coordinator.onMessage = onMessage
        context.coordinator.schemeHandler.backend = backend
        if context.coordinator.loaded != document {
            context.coordinator.loaded = document
            web.loadHTMLString(document, baseURL: URL(string: "alma-card://local/"))
        }
    }

    static func dismantleUIView(_ web: WKWebView, coordinator: Coordinator) {
        web.configuration.userContentController.removeScriptMessageHandler(forName: "widget")
    }

    final class Coordinator: NSObject, WKScriptMessageHandler, WKNavigationDelegate {
        var onMessage: ([String: Any]) -> Void
        let schemeHandler: WidgetCardSchemeHandler
        var loaded: String?

        init(onMessage: @escaping ([String: Any]) -> Void, backend: (any Backend)?) {
            self.onMessage = onMessage
            self.schemeHandler = WidgetCardSchemeHandler(backend: backend)
        }

        func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
            guard let body = message.body as? [String: Any] else { return }
            MainActor.assumeIsolated { onMessage(body) }
        }

        /// Plain link taps leave the widget for the system browser; the document itself never navigates.
        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
            if action.navigationType == .linkActivated, let url = action.request.url {
                if ["http", "https"].contains(url.scheme?.lowercased() ?? "") { UIApplication.shared.open(url) }
                decisionHandler(.cancel)
                return
            }
            decisionHandler(.allow)
        }
    }
}

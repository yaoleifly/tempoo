// A bot's own picture. The token is a face's with the picture's id after it,
// `f:<shape>:<expr>:<id>`, so an app that knows no pictures draws the face.
// The computer keeps the picture (/api/bots/pictures); its id is its hash,
// so what an id shows never changes.

import SwiftUI

enum BotPicture {
    /// The square's side, as the server keeps it.
    static let side = 320

    static func isID(_ s: some StringProtocol) -> Bool {
        s.utf8.count == 32 && s.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }

    static func path(_ id: String) -> String { "/api/bots/pictures/\(id)" }

    /// The middle square of a photo, small enough to send over any line.
    /// Nil when it isn't a picture.
    nonisolated static func square(_ data: Data) -> Data? {
        // Twice the side: the middle of a wide photo still has all the pixels.
        guard let cg = ImageCache.decode(data, maxPixels: side * 4)?.cgImage else { return nil }
        let cut = min(cg.width, cg.height), out = min(cut, side)
        guard cut > 0, let middle = cg.cropping(to: CGRect(x: (cg.width - cut) / 2, y: (cg.height - cut) / 2, width: cut, height: cut)),
              let small = ImageCache.shrink(middle, long: out) else { return nil }
        let opaque = [CGImageAlphaInfo.none, .noneSkipFirst, .noneSkipLast].contains(cg.alphaInfo)
        return opaque ? small.jpegData(compressionQuality: 0.88) : small.pngData()
    }
}

extension AlmaAPI {
    /// Keeps a bot's picture on the computer; its id goes into the avatar.
    func saveBotPicture(_ data: Data) async throws -> String {
        let r = try await backend.post("/api/bots/pictures", json: ["data": .string(data.base64EncodedString())])
        if r.status == 404 || r.status == 405 {
            throw APIError(status: r.status, message: String(localized: "Update Alma on your computer to give a bot a picture."))
        }
        guard let id = try check(r).json?["id"]?.string, BotPicture.isID(id) else {
            throw APIError(status: 500, message: String(localized: "Couldn't save"))
        }
        return id
    }
}

/// The picture in a circle: a quiet disc while it comes, the bot's face when
/// it can't be had. A picture shows its mood with a dot on the rim, where a
/// face has its badge.
struct BotPictureCircle<Face: View>: View {
    let id: String
    let size: CGFloat
    let mood: BotMood
    @ViewBuilder let face: () -> Face

    @Environment(AppModel.self) private var app: AppModel?
    @Environment(\.herdrComputer) private var computer
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var loaded: (id: String, image: UIImage)?
    @State private var missing = false

    var body: some View {
        if let image = loaded?.id == id ? loaded?.image : ImageCache.shared.cached(BotPicture.path(id), scope: app?.api(on: computer)?.scope) {
            Image(uiImage: image)
                .resizable()
                .interpolation(.high)
                .scaledToFill()
                .frame(width: size, height: size)
                .clipShape(Circle())
                .opacity(mood == .sleep ? 0.55 : 1)
                .overlay { dot }
                .accessibilityHidden(true)
        } else {
            Group {
                if missing {
                    face()
                } else {
                    Circle().fill(Color.primary.opacity(0.06)).frame(width: size, height: size)
                }
            }
            // Asked again when the computer is back.
            .task(id: "\(id)\n\(app?.api(on: computer)?.scope ?? "")\n\(app?.status == .online)") { await load() }
        }
    }

    private func load() async {
        guard let api = app?.api(on: computer) else {
            missing = app == nil
            return
        }
        for wait in [0, 1, 4] {
            if wait > 0 {
                missing = true
                try? await Task.sleep(for: .seconds(wait))
            }
            guard !Task.isCancelled else { return }
            switch await ImageCache.shared.load(url: BotPicture.path(id), api: api) {
            case .loaded(let image):
                loaded = (id, image)
                return
            case .retryable:
                continue
            case .notFound, .permanent:
                missing = true
                return
            }
        }
    }

    @ViewBuilder private var dot: some View {
        switch mood {
        case .idle, .sleep:
            EmptyView()
        case .notify:
            dot(BotLive.badge)
        case .error:
            dot(Theme.Text.destructive)
        case .thinking:
            if reduceMotion {
                dot(.primary)
            } else {
                TimelineView(.animation(minimumInterval: 1 / 30)) { tl in
                    let t = tl.date.timeIntervalSinceReferenceDate / 1.6
                    dot(.primary.opacity(0.65 + 0.35 * sin(t * 2 * .pi)))
                }
            }
        }
    }

    private func dot(_ color: Color) -> some View {
        let r = max(2.5, size * 0.14)
        return Circle().fill(color)
            .frame(width: r * 2, height: r * 2)
            .background(Circle().fill(Theme.Surface.background).padding(-max(1, size * 0.05)))
            .position(x: size * 0.86, y: size * 0.14)
    }
}

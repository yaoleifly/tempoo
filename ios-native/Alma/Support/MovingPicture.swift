import ImageIO
import SwiftUI

/// A picture at its fitted size, playing when it is one that moves: a GIF,
/// an animated WebP or PNG. `image` stands there until the first frame does,
/// and stays when the iPhone is told not to play such pictures.
struct PlayingImage: View {
    let image: UIImage
    /// The picture as sent, when it moves.
    let moving: Data?
    @Environment(\.accessibilityPlayAnimatedImages) private var plays

    var body: some View {
        if let moving, plays, image.size.width > 0, image.size.height > 0 {
            Color.clear
                .aspectRatio(image.size, contentMode: .fit)
                .overlay { MovingPicture(data: moving, still: image) }
        } else {
            Image(uiImage: image).resizable().aspectRatio(contentMode: .fit)
        }
    }
}

/// Unpacks a frame when its time comes, never the whole picture: a screen
/// recording of ten seconds is a gigabyte unpacked.
struct MovingPicture: UIViewRepresentable {
    let data: Data
    let still: UIImage

    /// The most pixels a frame has that is unpacked over and over (16 MB).
    nonisolated static let pixelLimit = 4 << 20

    /// Whether `data` is a picture that moves and that can be played.
    nonisolated static func moves(_ data: Data) -> Bool {
        guard let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
              let type = CGImageSourceGetType(source) as String?,
              // The other kinds with several pictures in them (an icon's sizes,
              // the depth of a photo, a fax's pages) have no frames.
              ["com.compuserve.gif", "org.webmproject.webp", "public.png"].contains(type),
              CGImageSourceGetCount(source) > 1,
              let info = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
              let w = info[kCGImagePropertyPixelWidth] as? Int, let h = info[kCGImagePropertyPixelHeight] as? Int
        else { return false }
        return w * h <= pixelLimit
    }

    func makeUIView(context: Context) -> Player {
        let view = Player(data: data)
        view.image = still
        view.contentMode = .scaleAspectFit
        view.setContentHuggingPriority(.defaultLow, for: .horizontal)
        view.setContentHuggingPriority(.defaultLow, for: .vertical)
        view.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        view.setContentCompressionResistancePriority(.defaultLow, for: .vertical)
        return view
    }

    func updateUIView(_ view: Player, context: Context) { view.play(data) }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: Player, context: Context) -> CGSize? {
        proposal.replacingUnspecifiedDimensions(by: still.size)
    }

    static func dismantleUIView(_ view: Player, coordinator: ()) { view.stop() }

    /// Plays while it is in a window.
    final class Player: UIImageView {
        private final class Run { var over = false }

        private var data: Data
        private var run: Run?

        init(data: Data) {
            self.data = data
            super.init(frame: .zero)
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { fatalError("not from a nib") }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            if window == nil { stop() } else { start() }
        }

        func play(_ next: Data) {
            guard next != data else { return }
            data = next
            stop()
            if window != nil { start() }
        }

        func stop() {
            run?.over = true
            run = nil
        }

        private func start() {
            guard run == nil else { return }
            let run = Run()
            self.run = run
            let forever = [kCGImageAnimationLoopCount: kCFNumberPositiveInfinity as Any] as CFDictionary
            // Its block runs on the main queue.
            CGAnimateImageDataWithBlock(data as CFData, forever) { [weak self] _, frame, stop in
                guard let self, !run.over else {
                    stop.pointee = true
                    return
                }
                self.image = UIImage(cgImage: frame)
            }
        }
    }
}

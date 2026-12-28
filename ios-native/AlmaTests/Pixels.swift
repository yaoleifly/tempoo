import SwiftUI
import UIKit
import XCTest

/// Two drawings of the same thing, held against each other.
@MainActor
extension XCTestCase {
    /// `settles`: for a view whose pictures come a moment after it, which
    /// may be wider with them.
    func shot(_ view: some View, dark: Bool, fit: CGSize? = nil, settles: Bool = false) -> UIImage {
        let host = UIHostingController(rootView: view)
        host.safeAreaRegions = []
        host.overrideUserInterfaceStyle = dark ? .dark : .light
        host.view.backgroundColor = dark ? .black : .white
        let scene = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first
        let window = scene.map(UIWindow.init(windowScene:)) ?? UIWindow()
        window.rootViewController = host
        if settles {
            window.frame = CGRect(x: 0, y: 0, width: 1200, height: 900)
            window.isHidden = false
            window.layoutIfNeeded()
            RunLoop.main.run(until: Date().addingTimeInterval(0.3))
        }
        let fit = fit ?? host.sizeThatFits(in: CGSize(width: 4000, height: 4000))
        window.frame = CGRect(origin: .zero, size: fit)
        window.isHidden = false
        window.layoutIfNeeded()
        RunLoop.main.run(until: Date().addingTimeInterval(0.05))
        defer { window.isHidden = true }
        return UIGraphicsImageRenderer(size: fit).image { _ in host.view.drawHierarchy(in: CGRect(origin: .zero, size: fit), afterScreenUpdates: true) }
    }

    /// How many pixels are not the same, by more than a rounding error.
    func unlike(_ a: UIImage, _ b: UIImage) -> Int {
        func pixels(_ image: UIImage) -> CGContext? {
            guard let cg = image.cgImage,
                  let ctx = CGContext(data: nil, width: cg.width, height: cg.height, bitsPerComponent: 8, bytesPerRow: cg.width * 4,
                                      space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else { return nil }
            ctx.draw(cg, in: CGRect(x: 0, y: 0, width: cg.width, height: cg.height))
            return ctx
        }
        guard let a = pixels(a), let b = pixels(b), a.width == b.width, a.height == b.height,
              let x = a.data?.assumingMemoryBound(to: UInt8.self), let y = b.data?.assumingMemoryBound(to: UInt8.self) else { return .max }
        var n = 0
        let row = a.width * 4
        // Rows that are the same are passed over whole: a test build looks at
        // single bytes slowly.
        for r in 0..<a.height where memcmp(x + r * row, y + r * row, row) != 0 {
            var i = r * row
            while i < (r + 1) * row {
                if abs(Int(x[i]) - Int(y[i])) > 3 || abs(Int(x[i + 1]) - Int(y[i + 1])) > 3 || abs(Int(x[i + 2]) - Int(y[i + 2])) > 3 { n += 1 }
                i += 4
            }
        }
        return n
    }
}

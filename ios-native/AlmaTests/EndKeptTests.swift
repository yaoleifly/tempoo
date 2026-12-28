import UIKit
import XCTest
@testable import Alma

/// A page opened at its end whose rows turn out lower than they were taken to
/// be stays where the pass put it: nothing scrolls it afterwards
/// (postmortem/742).
@MainActor
final class EndKeptTests: XCTestCase {
    private final class Row: UICollectionViewCell {
        var tall: CGFloat = 0
        override func preferredLayoutAttributesFitting(_ a: UICollectionViewLayoutAttributes) -> UICollectionViewLayoutAttributes {
            a.size.height = tall
            return a
        }
    }

    private final class Page: NSObject, UICollectionViewDataSource, UICollectionViewDelegate {
        var rows: [CGFloat]
        /// Every place the page is taken to outside a pass.
        var moved: [CGFloat] = []
        init(_ rows: [CGFloat]) { self.rows = rows }
        func collectionView(_ v: UICollectionView, numberOfItemsInSection section: Int) -> Int { rows.count }
        func collectionView(_ v: UICollectionView, cellForItemAt at: IndexPath) -> UICollectionViewCell {
            let cell = v.dequeueReusableCell(withReuseIdentifier: "row", for: at) as! Row
            cell.tall = rows[at.item]
            return cell
        }
        func scrollViewDidScroll(_ v: UIScrollView) {
            if (v as? ChatListCollectionView)?.isLayingOut == false { moved.append(v.contentOffset.y) }
        }
    }

    private func layout() -> UICollectionViewLayout {
        let size = NSCollectionLayoutSize(widthDimension: .fractionalWidth(1), heightDimension: .estimated(ChatListCollectionView.rowEstimate))
        let section = NSCollectionLayoutSection(group: .vertical(layoutSize: size, subitems: [NSCollectionLayoutItem(layoutSize: size)]))
        section.interGroupSpacing = 12
        return UICollectionViewCompositionalLayout(section: section)
    }

    func testNothingScrollsThePageOnceItIsLaidOut() throws {
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        var glided: [String] = []
        for heights in [
            [CGFloat](repeating: 60, count: 12),
            [CGFloat](repeating: 150, count: 12),
            (0..<14).map { $0 % 2 == 0 ? 44 : 260 },
            (0..<14).map { $0 % 2 == 0 ? 260 : 44 },
            [120, 160, 120, 160, 120, 160, 300, 120],
        ] {
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 874)
            let list = ChatListCollectionView(frame: window.bounds, collectionViewLayout: layout())
            let page = Page(heights)
            list.contentInsetAdjustmentBehavior = .never
            list.contentInset = UIEdgeInsets(top: 100, left: 0, bottom: 120, right: 0)
            list.register(Row.self, forCellWithReuseIdentifier: "row")
            list.dataSource = page
            list.delegate = page
            window.addSubview(list)
            window.isHidden = false
            defer { window.isHidden = true }
            // The layout takes in the rows, as high as they are taken to be.
            XCTAssertNotNil(list.layoutAttributesForItem(at: IndexPath(item: heights.count - 1, section: 0)))
            list.contentOffset.y = list.collectionViewLayout.collectionViewContentSize.height + 120 - 874
            page.moved = []
            list.layoutIfNeeded()
            let landed = list.contentOffset.y
            RunLoop.main.run(until: Date().addingTimeInterval(0.5))
            if page.moved.count > 1 || abs(list.contentOffset.y - landed) > 1 {
                glided.append("\(heights.count) rows of \(Int(heights[0])): \(page.moved.count) steps, \(landed) -> \(list.contentOffset.y)")
            }
        }
        XCTAssertEqual(glided, [])
    }
}

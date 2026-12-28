import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// A table on the whole screen is read ahead and only its near rows are made
/// (postmortem/595), and looks as it did.
@MainActor
final class FullTableTests: XCTestCase {
    private static let sentence = "先把下载好的安装包校验一遍，再替换旧的版本，最后重新启动，整个过程里正在进行的对话都不会断开 and nothing that is running gets lost on the way"
    private static let tables = PlainTableTests.tables.filter { $0.0 != "links" } + [
        ("links", "| what | where |\n| --- | --- |\n| [mail](mailto:hi@alma.now) | see `Row.swift` |\n| **[chat](alma://thread/1)** is up | done |"),
        ("sentences", "| 步骤 | 说明 | n |\n| --- | --- | ---: |\n| 更新 | \(sentence) | 12 |\n| 完成 | 好了 | 3 |\n| `code` | **\(sentence)** | 4 |"),
        ("aligned", "| a | b | c |\n| :-- | :-: | --: |\n| \(sentence) | \(sentence) | \(sentence) |"),
    ]

    private func model(_ markdown: String) throws -> MarkdownTableModel {
        try XCTUnwrap(MarkdownTableModel.parse(MarkdownCache.content(markdown, store: false).renderMarkdown()))
    }

    private func long(_ rows: Int) -> String {
        "| file | what | why |\n| --- | --- | ---: |\n" + (1...rows).map { "| `Row\($0).swift` | **\($0)** \($0 % 3 == 0 ? Self.sentence : "short") | \($0 * 7) ms |" }.joined(separator: "\n")
    }

    private func same(_ size: DynamicTypeSize, room: CGFloat, dark: Bool = false) throws {
        for (name, markdown) in Self.tables {
            let model = try model(markdown), table = FullTable(model, typeSize: size)
            XCTAssertTrue(table.plain, "\(name) is text")
            func look(_ view: some View, fit: CGSize? = nil) -> UIImage {
                // The header's old pin looks at the window's top.
                shot(view.padding(.top, 130).frame(maxHeight: .infinity, alignment: .top)
                    .environment(\.dynamicTypeSize, size).environment(\.colorScheme, dark ? .dark : .light), dark: dark, fit: fit, settles: markdown.contains("https://"))
            }
            let before = look(FullscreenStickyTableView(table: model, typeSize: size, minViewportWidth: room).fixedSize())
            // Its height is a guess until the last row is there.
            let after = look(FullTableGrid(table: table, room: room), fit: before.size)
            XCTAssertEqual(table.widths(room).reduce(0, +), before.size.width, accuracy: 0.5, "\(name) at \(size), \(room)")
            let off = unlike(before, after)
            // The old header's column line could be a pixel off the rows'.
            XCTAssertLessThan(off, 400, "\(name) at \(size), \(room): pixels that differ")
            if off >= 400 { keep([(before, "\(name)-\(size)-\(Int(room))-before"), (after, "\(name)-\(size)-\(Int(room))-after")]) }
        }
    }

    private func keep(_ images: [(UIImage, String)]) {
        for (image, name) in images {
            let shown = XCTAttachment(image: image)
            shown.name = name
            shown.lifetime = .keepAlways
            add(shown)
        }
    }

    override func setUp() async throws { PlainTableTests.putIcons() }

    /// A web link has its site's icon before it, and is words all the same.
    func testASitesIconIsBeforeItsLink() throws {
        let table = FullTable(try model("| site | n |\n| --- | --- |\n| https://alma.now/full | 1 |"), typeSize: .large)
        XCTAssertTrue(table.plain)
        XCTAssertEqual(table.sites, ["alma.now"])
        XCTAssertEqual(table.rows[1][0]?.pieces?.map(\.site), ["alma.now"])
        XCTAssertNil(try XCTUnwrap(table.rows[1][1]).pieces)
    }

    func testLooksAsItDid() throws { try same(.large, room: 750) }
    func testOnANarrowScreen() throws { try same(.large, room: 361) }
    func testInTheDark() throws { try same(.large, room: 750, dark: true) }
    func testAtOtherTextSizes() throws { for size in [DynamicTypeSize.xSmall, .xLarge, .accessibility1] { try same(size, room: 750) } }

    /// The rows by the screen are there and the others are not; the header
    /// stays when the rows go past it.
    func testOnlyNearRowsAreMade() throws {
        let markdown = long(200), model = try model(markdown)
        func page(_ view: some View) throws -> (UIWindow, UIScrollView) {
            let host = UIHostingController(rootView: ScrollView([.horizontal, .vertical]) { view }.coordinateSpace(name: "tableFullScroll").environment(\.dynamicTypeSize, .large))
            let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 402, height: 700)
            window.rootViewController = host
            window.isHidden = false
            window.layoutIfNeeded()
            RunLoop.main.run(until: Date().addingTimeInterval(0.1))
            func find(_ v: UIView) -> UIScrollView? { (v as? UIScrollView) ?? v.subviews.lazy.compactMap(find).first }
            return (window, try XCTUnwrap(find(host.view)))
        }
        func layers(_ l: CALayer) -> Int { 1 + (l.sublayers ?? []).reduce(0) { $0 + layers($1) } }
        func picture(_ w: UIWindow) -> UIImage {
            UIGraphicsImageRenderer(size: w.bounds.size).image { _ in w.drawHierarchy(in: w.bounds, afterScreenUpdates: true) }
        }
        let clock = ContinuousClock()
        var old: (UIWindow, UIScrollView)!, new: (UIWindow, UIScrollView)!
        let before = try clock.measure { old = try page(FullscreenStickyTableView(table: model, typeSize: .large, minViewportWidth: 402)) }
        let after = try clock.measure { new = try page(FullTableGrid(table: FullTable(model, typeSize: .large), room: 402)) }
        let made = (layers(old.0.layer), layers(new.0.layer))
        print("FULLTABLE 200 rows: \(before) → \(after); layers \(made.0) → \(made.1); height \(old.1.contentSize.height) \(new.1.contentSize.height); width \(old.1.contentSize.width) \(new.1.contentSize.width)")
        XCTAssertLessThan(made.1 * 4, made.0)
        XCTAssertEqual(old.1.contentSize.width, new.1.contentSize.width, accuracy: 0.5)
        for y in [CGFloat(0), 300, 900] {
            for page in [old!, new!] { page.1.showsVerticalScrollIndicator = false; page.1.showsHorizontalScrollIndicator = false; page.1.contentOffset.y = y - page.1.adjustedContentInset.top }
            RunLoop.main.run(until: Date().addingTimeInterval(0.2))
            let a = picture(old.0), b = picture(new.0), off = unlike(a, b)
            XCTAssertEqual(off, 0, "scrolled by \(y): pixels that differ")
            if off != 0 { keep([(a, "scrolled-\(Int(y))-before"), (b, "scrolled-\(Int(y))-after")]) }
        }
        old.0.isHidden = true
        new.0.isHidden = true
    }

    /// An address in code looks as it does in the chat's table.
    func testAddressInCode() throws {
        let table = FullTable(try model("| a |\n| --- |\n| `http://127.0.0.1:8799/full` |"), typeSize: .large)
        XCTAssertNotNil(table.rows[1][0]?.words.runs.first?.backgroundColor)
    }

    /// A picture or a formula in a cell: the table is MarkdownUI's, as before.
    func testMoreThanWords() throws {
        XCTAssertFalse(FullTable(try model("| a |\n| --- |\n| ![x](https://alma.now/a.png) |"), typeSize: .large).plain)
    }
}

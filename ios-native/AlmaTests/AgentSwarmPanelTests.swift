import XCTest
@testable import Alma

/// What the Swarm panel's pages are laid out by: where a worker stands, which posts go under the one before them, which are long, and where the graph's circles and names go.
final class AgentSwarmPanelTests: XCTestCase {
    private func snap(_ posts: String = "") throws -> SwarmSnapshot {
        let json = """
        {"etag":"e1","total":3,
         "swarm":{"id":"s1","title":"","done":null,"counts":{"working":1}},
         "members":[
           {"name":"coordinator","role":"coordinator","state":"waiting"},
           {"name":"api","parent":"coordinator","state":"working"},
           {"name":"api-h1","parent":"api","state":"blocked"},
           {"name":"web","parent":"coordinator","state":"waiting","done":true},
           {"name":"loose","state":"starting"}
         ],
         "posts":[
           {"seq":1,"agent":"coordinator","text":"@you one","to":["you"]},
           {"seq":2,"agent":"api","text":"two","to":["coordinator"]}\(posts)
         ],
         "edges":[{"from":"coordinator","to":"you","count":1,"last":1},{"from":"api","to":"coordinator","count":1,"last":2}]}
        """
        return try XCTUnwrap(SwarmSnapshot(JSONValue.parse(json)))
    }

    func testWorkersAreInLineWithTheirCoordinator() throws {
        let rows = try snap().tree()
        XCTAssertEqual(rows.map(\.member.name), ["coordinator", "api", "api-h1", "web", "loose"])
        XCTAssertEqual(rows.map(\.depth), [0, 0, 1, 0, 0])
    }

    func testStandings() throws {
        let by = Dictionary(uniqueKeysWithValues: try snap().members.map { ($0.name, Swarm.standing($0)) })
        XCTAssertEqual(by, ["coordinator": "waiting", "api": "working", "api-h1": "blocked", "web": "done", "loose": "working"])
    }

    func testPostsInARowGoUnderOneHead() throws {
        let p = try snap("""
        ,{"seq":3,"agent":"api","text":"a","to":[],"time":"2026-12-28T10:00:00Z"}
        ,{"seq":4,"agent":"api","text":"b","to":[],"time":"2026-12-28T10:01:00Z"}
        ,{"seq":5,"agent":"api","text":"c","to":[],"time":"2026-12-28T10:05:00Z"}
        ,{"seq":6,"agent":"web","text":"d","to":[],"time":"2026-12-28T10:05:10Z"}
        ,{"seq":7,"agent":"web","text":"e","to":[],"time":"2026-12-28T10:05:20Z","kind":"done"}
        ,{"seq":8,"agent":"web","text":"f","to":[],"time":"2026-12-28T10:05:30Z","kind":"done"}
        ,{"seq":9,"agent":"web","text":"g","to":[],"time":"2026-12-28T10:05:40Z","kind":"done","channel":"ops"}
        """).posts.filter { $0.seq > 2 }
        let under = zip(p, p.dropFirst()).filter { Swarm.grouped($0, $1) }.map(\.1.seq)
        XCTAssertEqual(under, [4])
    }

    func testLongPosts() {
        XCTAssertFalse(Swarm.isLong("short", width: 300, font: 15))
        XCTAssertFalse(Swarm.isLong(Array(repeating: "a line", count: 9).joined(separator: "\n"), width: 300, font: 15))
        XCTAssertTrue(Swarm.isLong(Array(repeating: "a line", count: 10).joined(separator: "\n"), width: 300, font: 15))
        // 40 columns at 300 wide: a wide character takes two.
        XCTAssertFalse(Swarm.isLong(String(repeating: "a", count: 360), width: 300, font: 15))
        XCTAssertTrue(Swarm.isLong(String(repeating: "字", count: 200), width: 300, font: 15))
    }

    func testTheGraphStaysOnItsPage() throws {
        let s = try snap()
        for size in [CGSize(width: 400, height: 400), CGSize(width: 393, height: 560), CGSize(width: 360, height: 480), CGSize(width: 900, height: 640)] {
            let page = CGRect(origin: .zero, size: size)
            let nodes = SwarmGraphMath.layout(s, size)
            XCTAssertEqual(Set(nodes.keys), ["coordinator", "api", "api-h1", "web", "loose", "you"])
            for n in nodes.values {
                XCTAssertTrue(page.contains(CGRect(x: n.p.x - n.r, y: n.p.y - n.r, width: 2 * n.r, height: 2 * n.r)), "\(n.name) at \(size)")
            }
            let labels = SwarmGraphMath.labels(nodes, s.edges, size) { CGSize(width: CGFloat($0.count) * 7, height: 15) }
            XCTAssertEqual(Set(labels.keys), Set(nodes.keys))
            for (name, l) in labels {
                XCTAssertTrue(page.contains(l.at), "\(name) at \(size)")
                for n in nodes.values where n.name != name {
                    let x = min(max(n.p.x, l.at.minX), l.at.maxX) - n.p.x
                    let y = min(max(n.p.y, l.at.minY), l.at.maxY) - n.p.y
                    XCTAssertGreaterThan(x * x + y * y, n.r * n.r, "\(name) over \(n.name) at \(size)")
                }
            }
        }
    }
}

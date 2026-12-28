import XCTest
@testable import Alma

/// A tailnet that keeps failing (a phone in China whose Tailscale reaches the
/// Mac only through a far DERP server) is left out longer each time, instead
/// of being switched back to at every direct check.
final class TailnetBenchTests: XCTestCase {
    private let t0 = ContinuousClock.now

    func testEachFailureInARowWaitsLonger() {
        var b = TailnetBench()
        XCTAssertFalse(b.benched(now: t0))
        b.strike(now: t0)
        XCTAssertTrue(b.benched(now: t0 + .seconds(299)))
        XCTAssertFalse(b.benched(now: t0 + .seconds(300)))
        let t1 = t0 + .seconds(400)
        b.strike(now: t1, lived: .seconds(60))
        XCTAssertTrue(b.benched(now: t1 + .seconds(899)))
        XCTAssertFalse(b.benched(now: t1 + .seconds(900)))
        let t2 = t1 + .seconds(1000)
        b.strike(now: t2)
        b.strike(now: t2)
        XCTAssertEqual(b.strikes, 4)
        XCTAssertTrue(b.benched(now: t2 + .seconds(3599)), "capped at the last step")
        XCTAssertFalse(b.benched(now: t2 + .seconds(3600)))
    }

    func testALinkThatHeldUpStartsOver() {
        var b = TailnetBench()
        b.strike(now: t0)
        b.strike(now: t0)
        b.strike(now: t0, lived: TailnetBench.healthyAfter)
        XCTAssertEqual(b.strikes, 1)
        XCTAssertFalse(b.benched(now: t0 + .seconds(300)))
    }

    func testPreferenceGatesTheRoads() {
        XCTAssertTrue(RoutePreference.automatic.allowsDirect)
        XCTAssertTrue(RoutePreference.automatic.allowsTailnet)
        XCTAssertTrue(RoutePreference.noTailnet.allowsDirect)
        XCTAssertFalse(RoutePreference.noTailnet.allowsTailnet)
        XCTAssertFalse(RoutePreference.relayOnly.allowsDirect)
        XCTAssertFalse(RoutePreference.relayOnly.allowsTailnet)
        XCTAssertTrue(RoutePreference.relayOnly.allowsRelay)
        XCTAssertTrue(RoutePreference.automatic.allowsRelay)
    }

    /// The tailnet list holds the computer's addresses on other virtual
    /// networks too; only Tailscale's are called Tailscale (X: databottle).
    func testRoadNamesTheNetwork() {
        for host in ["100.64.0.1", "100.101.7.3", "100.127.255.254", "mac.tail12ab.ts.net", "Mac.Tail12ab.TS.net."] {
            XCTAssertEqual(DirectRoad.ofTailnet(host: host), .tailscale, host)
        }
        XCTAssertEqual(DirectRoad.ofTailnet(host: nil), .tailscale)
        for host in ["10.126.126.3", "10.147.17.5", "100.128.0.1", "100.64.0", "desk.lan", "ts.net.example.com", "100.64.0.300"] {
            XCTAssertEqual(DirectRoad.ofTailnet(host: host), .vpn, host)
        }
    }

    /// "Tailscale only" dials the Mac's tailnet addresses and nothing else:
    /// no LAN host, no public address, never the relay (Discord: wk_apollo).
    func testTailscaleOnlyKeepsTheTailnetAlone() {
        XCTAssertTrue(RoutePreference.tailnetOnly.allowsDirect)
        XCTAssertTrue(RoutePreference.tailnetOnly.allowsTailnet)
        XCTAssertFalse(RoutePreference.tailnetOnly.allowsRelay)
        let c = LanCandidates(port: 23001, hosts: ["192.168.1.5"], tailnet: ["100.101.1.2", "mac.tail1.ts.net"], publicHosts: ["203.0.113.9"])
        let alone = c.tailnetAlone
        XCTAssertEqual(alone?.hosts, [])
        XCTAssertEqual(alone?.publicHosts, [])
        XCTAssertEqual(alone?.tailnet, ["100.101.1.2", "mac.tail1.ts.net"])
        XCTAssertEqual(alone?.port, 23001)
        XCTAssertNil(LanCandidates(port: 23001, hosts: ["192.168.1.5"]).tailnetAlone)
    }
}

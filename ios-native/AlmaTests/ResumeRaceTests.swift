import CryptoKit
import Network
import XCTest
@testable import Alma

/// Coming back to the app on a relay link that may be dead (X: ZhiLinBu).
final class ResumeRaceTests: XCTestCase {
    private func dial(_ after: Duration, _ link: String = "new") -> @Sendable () async -> Task<String, Error> {
        { Task { try await Task.sleep(for: after); return link } }
    }

    func testALivingLinkIsKeptWithoutADial() async {
        let dials = Counter()
        let out = await ResumeRace.run(headStart: .milliseconds(600), prove: { try? await Task.sleep(for: .milliseconds(50)); return nil }) {
            dials.add()
            return Task { "new" }
        }
        XCTAssertEqual(out, .alive)
        XCTAssertEqual(dials.value, 0)
    }

    /// The report: 5 s of silence, and only then a dial.
    func testTheNewLinkDoesNotWaitForTheSilenceToEnd() async {
        let began = ContinuousClock.now
        let out = await ResumeRace.run(headStart: .milliseconds(100), prove: { try? await Task.sleep(for: .seconds(5)); return "silent" }, dial: dial(.milliseconds(200)))
        XCTAssertEqual(out, .fresh("new"))
        XCTAssertLessThan(ContinuousClock.now - began, .milliseconds(2500))
    }

    func testTheOldLinkWinsWhenItAnswersFirst() async {
        let out = await ResumeRace.run(headStart: .zero, prove: { try? await Task.sleep(for: .milliseconds(150)); return nil }, dial: dial(.seconds(3)))
        XCTAssertEqual(out, .alive)
    }

    func testADialStillOnItsWayOutlivesTheDeadLink() async throws {
        let kept = Kept()
        let out = await ResumeRace.run(headStart: .zero, prove: { try? await Task.sleep(for: .milliseconds(100)); return "silent" }) {
            let task = Task<String, Error> { try await Task.sleep(for: .milliseconds(600)); return "new" }
            kept.set(task)
            return task
        }
        XCTAssertEqual(out, .dead("silent"))
        let link = try await kept.task?.value
        XCTAssertEqual(link, "new")
    }

    func testAFailedDialLeavesTheVerdictToTheOldLink() async {
        struct NoRoute: Error {}
        let out = await ResumeRace.run(headStart: .zero, prove: { try? await Task.sleep(for: .milliseconds(150)); return nil }) {
            Task<String, Error> { throw NoRoute() }
        }
        XCTAssertEqual(out, .alive)
    }

    func testALongAbsenceDialsAtOnce() {
        XCTAssertEqual(ResumeRace.headStart(away: .zero), ResumeRace.headStart)
        XCTAssertEqual(ResumeRace.headStart(away: .seconds(29)), ResumeRace.headStart)
        XCTAssertEqual(ResumeRace.headStart(away: ResumeRace.longAway), .zero)
    }

    // MARK: The tunnel itself, against a relay and a Mac on this machine

    /// The old link says nothing any more: a new one takes over in about the
    /// head start, not after the 5 s of silence plus a dial.
    func testASilentRelayLinkIsReplacedWithoutWaitingItOut() async throws {
        let mac = try await FakeMac(code: "resume-race-silent")
        defer { mac.stop() }
        let tunnel = RelayTunnel(origin: mac.origin, code: mac.code)
        try await tunnel.connect()
        XCTAssertEqual(mac.links, 1)
        mac.silence()
        let began = ContinuousClock.now
        await tunnel.checkAlive()
        let took = ContinuousClock.now - began
        try await tunnel.connect()
        print("resume-race: replaced in \(took)")
        XCTAssertLessThan(took, .milliseconds(3500))
        XCTAssertEqual(mac.links, 2)
        let (head, _) = try await tunnel.request(method: "GET", path: "/api/health", headers: [:], body: nil)
        XCTAssertEqual(head.status, 200)
        await tunnel.close()
    }

    /// Frames the phone took in before it slept are read on waking: they are
    /// no sign that the link still lives.
    func testFramesFromBeforeTheSleepAreNoSignOfLife() async throws {
        let mac = try await FakeMac(code: "resume-race-leftover")
        defer { mac.stop() }
        let tunnel = RelayTunnel(origin: mac.origin, code: mac.code)
        try await tunnel.connect()
        mac.silence()
        mac.talk(times: 1, every: 0.3)
        let began = ContinuousClock.now
        await tunnel.checkAlive()
        let took = ContinuousClock.now - began
        try await tunnel.connect()
        print("resume-race: leftover frame, replaced in \(took)")
        XCTAssertLessThan(took, .milliseconds(3500))
        let (head, _) = try await tunnel.request(method: "GET", path: "/api/health", headers: [:], body: nil)
        XCTAssertEqual(head.status, 200)
        XCTAssertTrue(mac.firstEnded)
        await tunnel.close()
    }

    /// A long answer still coming in holds the pong back: the link stays.
    func testALinkStillDeliveringIsKept() async throws {
        let mac = try await FakeMac(code: "resume-race-busy")
        defer { mac.stop() }
        let tunnel = RelayTunnel(origin: mac.origin, code: mac.code)
        try await tunnel.connect()
        mac.silence()
        mac.talk(times: 40, every: 0.1)
        await tunnel.checkAlive()
        guard case .ready = await tunnel.state else { return XCTFail("the tunnel is gone") }
        XCTAssertFalse(mac.firstEnded)
        await tunnel.close()
    }

    /// The old link still answers: it stays, and nothing is dialed.
    func testALivingRelayLinkIsKept() async throws {
        let mac = try await FakeMac(code: "resume-race-alive")
        defer { mac.stop() }
        let tunnel = RelayTunnel(origin: mac.origin, code: mac.code)
        try await tunnel.connect()
        await tunnel.checkAlive()
        XCTAssertEqual(mac.links, 1)
        guard case .ready = await tunnel.state else { return XCTFail("the tunnel is gone") }
        await tunnel.close()
    }

    /// The new link takes longer than the silence: the connect that follows
    /// goes on with it instead of starting over.
    func testASlowNewLinkIsHandedOn() async throws {
        let mac = try await FakeMac(code: "resume-race-slow")
        defer { mac.stop() }
        let tunnel = RelayTunnel(origin: mac.origin, code: mac.code)
        try await tunnel.connect()
        mac.silence()
        mac.answerAfter = 5
        let began = ContinuousClock.now
        await tunnel.checkAlive()
        try await tunnel.connect()
        let took = ContinuousClock.now - began
        print("resume-race: handed on in \(took)")
        // 1.5 s head start + 5 s; starting over would be 5 s + 5 s.
        XCTAssertLessThan(took, .milliseconds(8500))
        await tunnel.close()
    }
}

private final class Counter: @unchecked Sendable {
    private let lock = NSLock()
    private var n = 0
    var value: Int { lock.withLock { n } }
    func add() { lock.withLock { n += 1 } }
}

private final class Kept: @unchecked Sendable {
    private let lock = NSLock()
    private var stored: Task<String, Error>?
    var task: Task<String, Error>? { lock.withLock { stored } }
    func set(_ t: Task<String, Error>) { lock.withLock { stored = t } }
}

/// A relay with the Mac behind it, in one: answers the E2E handshake and
/// every request, until it is told to go silent.
private final class FakeMac: @unchecked Sendable {
    private final class Peer {
        let link: NWConnection
        var send: AeadStream?
        var recv: AeadStream?
        var silent = false
        var ended = false
        init(_ link: NWConnection) { self.link = link }
    }

    let code: String
    private let listener: NWListener
    private let queue = DispatchQueue(label: "fake-mac")
    private var peers: [Peer] = []
    private var delay: Double = 0

    var origin: URL { URL(string: "http://127.0.0.1:\(listener.port!.rawValue)")! }
    var links: Int { queue.sync { peers.count } }
    var firstEnded: Bool { queue.sync { peers[0].ended } }
    var answerAfter: Double {
        get { queue.sync { delay } }
        set { queue.sync { delay = newValue } }
    }

    init(code: String) async throws {
        self.code = code
        let ws = NWProtocolWebSocket.Options()
        ws.autoReplyPing = false
        let params = NWParameters.tcp
        params.requiredInterfaceType = .loopback
        params.defaultProtocolStack.applicationProtocols.insert(ws, at: 0)
        listener = try NWListener(using: params)
        listener.newConnectionHandler = { [weak self] in self?.accept($0) }
        await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
            listener.stateUpdateHandler = { [listener] state in
                guard case .ready = state else { return }
                listener.stateUpdateHandler = nil
                c.resume()
            }
            listener.start(queue: queue)
        }
    }

    /// Every link so far stops answering, pings included. Nothing is closed.
    func silence() { queue.sync { peers.forEach { $0.silent = true } } }

    /// The first link says something nobody asked for, and still answers nothing.
    func talk(times: Int, every: Double) {
        for i in 1...times {
            queue.asyncAfter(deadline: .now() + Double(i) * every) { [self] in seal(["t": "noop"], peers[0]) }
        }
    }

    func stop() {
        listener.cancel()
        queue.sync { peers.forEach { $0.link.cancel() } }
    }

    private func accept(_ link: NWConnection) {
        let peer = Peer(link)
        peers.append(peer)
        link.start(queue: queue)
        next(peer)
    }

    private func next(_ peer: Peer) {
        peer.link.receiveMessage { [weak self] data, context, _, error in
            guard let self, error == nil, let context else { peer.ended = true; return }
            let meta = context.protocolMetadata(definition: NWProtocolWebSocket.definition) as? NWProtocolWebSocket.Metadata
            if !peer.silent { self.got(data ?? Data(), meta?.opcode, peer) }
            self.next(peer)
        }
    }

    private func got(_ data: Data, _ opcode: NWProtocolWebSocket.Opcode?, _ peer: Peer) {
        switch opcode {
        case .ping: put(data, .pong, peer)
        case .text:
            guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any], obj["t"] as? String == "hi" else { return }
            queue.asyncAfter(deadline: .now() + delay) { self.greet(obj, peer) }
        case .binary:
            guard let plain = try? peer.recv?.open(data),
                  let obj = try? JSONSerialization.jsonObject(with: plain) as? [String: Any],
                  obj["t"] as? String == "hreq", let id = obj["id"] else { return }
            seal(["t": "hres", "id": id, "status": 200, "headers": ["content-type": "application/json"]], peer)
            seal(["t": "hend", "id": id], peer)
        default: return
        }
    }

    private func greet(_ hi: [String: Any], _ peer: Peer) {
        guard let epk = (hi["epk"] as? String).flatMap(Base64URL.decode), let n = (hi["n"] as? String).flatMap(Base64URL.decode) else { return }
        let key = P256.KeyAgreement.PrivateKey()
        let nonce = RelayCrypto.randomNonce16()
        guard let k = try? RelayCrypto.deriveSessionKeys(
            privateKey: key, peerPublicKeyRaw: epk, code: code,
            initiatorPublicKeyRaw: epk, responderPublicKeyRaw: key.publicKey.x963Representation,
            initiatorNonce: n, responderNonce: nonce
        ) else { return }
        peer.send = AeadStream(key: k.s2c)
        peer.recv = AeadStream(key: k.c2s)
        let answer: [String: Any] = [
            "t": "hi", "epk": Base64URL.encode(key.publicKey.x963Representation),
            "n": Base64URL.encode(nonce), "cr": Base64URL.encode(k.confirmResponder),
        ]
        if let body = try? JSONSerialization.data(withJSONObject: answer) { put(body, .text, peer) }
    }

    private func seal(_ frame: [String: Any], _ peer: Peer) {
        guard let body = try? JSONSerialization.data(withJSONObject: frame), let sealed = try? peer.send?.seal(body) else { return }
        put(sealed, .binary, peer)
    }

    private func put(_ data: Data, _ opcode: NWProtocolWebSocket.Opcode, _ peer: Peer) {
        let context = NWConnection.ContentContext(identifier: "frame", metadata: [NWProtocolWebSocket.Metadata(opcode: opcode)])
        peer.link.send(content: data, contentContext: context, isComplete: true, completion: .idempotent)
    }
}

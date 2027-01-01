import XCTest
@testable import Alma

/// The computer's sign-in to the relay, said on the phone while it still
/// reaches the computer, and named instead of the network when it doesn't
/// (postmortem 790).
@MainActor
final class RelaySignInTests: XCTestCase {
    private final class FakeBackend: Backend, @unchecked Sendable {
        private let lock = NSLock()
        private var _answer: (Int, JSONValue)
        var answer: (Int, JSONValue) {
            get { lock.withLock { _answer } }
            set { lock.withLock { _answer = newValue } }
        }
        init(_ status: Int, _ json: JSONValue) { _answer = (status, json) }
        var displayName: String { "fake" }
        var isEncrypted: Bool { true }
        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            guard path == "/api/mobile-relay/sign-in" else { return HTTPResponse(status: 200, headers: [:], body: Data("{}".utf8)) }
            let (status, json) = answer
            if status == 0 { throw RelayError.notConnected }
            return HTTPResponse(status: status, headers: [:], body: json.encoded())
        }
        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw RelayError.notConnected
        }
        func socket(path: String) async throws -> any BackendSocket { throw RelayError.notConnected }
        func shutdown() async {}
    }

    private func json(_ state: String, needs: Bool, reason: JSONValue = .null) -> JSONValue {
        .object(["state": .string(state), "expiresAt": .number(1_798_380_360_000), "reason": reason, "needsSignIn": .bool(needs)])
    }

    func testReadsTheComputersAnswer() async {
        let backend = FakeBackend(200, json("expired", needs: true))
        let app = AppModel()
        app.useBackendForTesting(backend)
        await app.refreshRelaySignIn()
        XCTAssertEqual(app.relaySignIn?.state, "expired")
        XCTAssertEqual(app.relaySignIn?.needsSignIn, true)
        XCTAssertEqual(app.relaySignIn?.expiresAt, Date(timeIntervalSince1970: 1_798_380_360))
        XCTAssertFalse(app.relaySignInBlocks, "the phone reaches the computer")

        // A request that fails says nothing new.
        backend.answer = (0, .null)
        await app.refreshRelaySignIn()
        XCTAssertEqual(app.relaySignIn?.state, "expired")

        // Signed in again.
        backend.answer = (200, json("ok", needs: false))
        await app.refreshRelaySignIn()
        XCTAssertEqual(app.relaySignIn?.needsSignIn, false)
    }

    func testAnOlderComputerSaysNothing() async {
        let app = AppModel()
        app.useBackendForTesting(FakeBackend(404, .object(["error": "Not found"])))
        await app.refreshRelaySignIn()
        XCTAssertNil(app.relaySignIn)
    }

    func testSettle() {
        let expired = RelaySignIn(state: "expired", needsSignIn: true)
        let refused = RelaySignIn(state: "refused", needsSignIn: true)
        let ahead = RelaySignIn(state: "expiring", needsSignIn: true)
        let ok = RelaySignIn(state: "ok", needsSignIn: false)
        func check(_ known: RelaySignIn?, _ presence: PairingPresence?, _ marked: Bool, _ want: RelaySignIn?, _ blocks: Bool, line: UInt = #line) {
            let r = RelaySignIn.settle(known, presence: presence, expired: marked)
            XCTAssertEqual(r.known, want, line: line)
            XCTAssertEqual(r.blocks, blocks, line: line)
        }
        // The relay says so: believed whatever was known.
        check(nil, .offline, true, .expiredAtRelay, true)
        check(ok, .offline, true, .expiredAtRelay, true)
        check(ahead, .offline, true, .expiredAtRelay, true)
        check(refused, .offline, true, refused, true)
        // The computer said so at home, and the relay hasn't got it.
        check(expired, .offline, false, expired, true)
        // A computer that is only away: nothing to do with its sign-in.
        check(nil, .offline, false, nil, false)
        check(ok, .offline, false, ok, false)
        check(ahead, .offline, false, ahead, false)
        // The relay takes back what it said, or has the computer again.
        check(.expiredAtRelay, .offline, false, nil, false)
        check(expired, .online, false, nil, false)
        check(ahead, .online, false, ahead, false)
        // The relay wasn't reached: it may well be the network.
        check(expired, nil, false, expired, false)
        check(.expiredAtRelay, nil, false, .expiredAtRelay, false)
    }

    func testTheRelaysRefusalIsReadFromItsOwn502Only() {
        func http(_ status: Int, _ headers: [String: String]) -> HTTPURLResponse {
            HTTPURLResponse(url: URL(string: "https://relay.alma.now/c/x/__alma_presence__")!, statusCode: status, httpVersion: nil, headerFields: headers)!
        }
        XCTAssertTrue(PairingPresenceProbe.signInExpired(http(502, ["x-alma-tunnel-offline": "1", "X-Alma-Desktop-Sign-In": "expired"])))
        XCTAssertFalse(PairingPresenceProbe.signInExpired(http(502, ["x-alma-tunnel-offline": "1"])))
        XCTAssertFalse(PairingPresenceProbe.signInExpired(http(502, ["x-alma-desktop-sign-in": "ok"])))
        XCTAssertFalse(PairingPresenceProbe.signInExpired(http(403, ["x-alma-desktop-sign-in": "expired"])))
        XCTAssertFalse(PairingPresenceProbe.signInExpired(nil))
    }

    func testTheTunnelsOwnReasonNamesTheSignIn() {
        let e = URLError(.badServerResponse)
        XCTAssertEqual(RelayTunnel.dialFailureReason(status: 502, signInExpired: true, error: e), RelaySignIn.expiredReason)
        XCTAssertNotEqual(RelayTunnel.dialFailureReason(status: 502, error: e), RelaySignIn.expiredReason)
    }

    func testANoteComesOnceADayPerComputerAndState() {
        let morning = Calendar.current.startOfDay(for: .now).addingTimeInterval(3600)
        let key = RelaySignInNote.key(computer: "a", state: "expired", on: morning)
        XCTAssertEqual(key, RelaySignInNote.key(computer: "a", state: "expired", on: morning.addingTimeInterval(3600)))
        XCTAssertNotEqual(key, RelaySignInNote.key(computer: "a", state: "expired", on: morning.addingTimeInterval(86_400)))
        XCTAssertNotEqual(key, RelaySignInNote.key(computer: "b", state: "expired", on: morning))
        XCTAssertNotEqual(key, RelaySignInNote.key(computer: "a", state: "expiring", on: morning))
    }

    func testEveryStateHasItsWords() {
        let states = [
            RelaySignIn(state: "expired", needsSignIn: true), RelaySignIn(state: "refused", needsSignIn: true),
            RelaySignIn(state: "refused", reason: "relay_key", needsSignIn: true), RelaySignIn(state: "expiring", needsSignIn: true),
        ]
        XCTAssertEqual(Set(states.map(\.title)).count, 4)
        for lang in ["zh-Hans", "zh-Hant", "ko"] {
            let bundle = Bundle(path: Bundle.main.path(forResource: lang, ofType: "lproj")!)!
            for key in ["The computer's Remote Access sign-in has expired",
                        "This phone won't be able to connect away from your network. Sign in again on the computer: Settings → Remote Access.",
                        "It isn't your network. Sign in again on the computer: Settings → Remote Access.",
                        "The computer's Remote Access sign-in has expired. It isn't your network: sign in again on the computer, in Settings → Remote Access."] {
                XCTAssertNotEqual(bundle.localizedString(forKey: key, value: nil, table: nil), key, "\(lang): \(key)")
            }
        }
    }
}

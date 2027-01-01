import XCTest
@testable import Alma

@MainActor
final class CardShareStoreTests: XCTestCase {
    private final class ScriptedBackend: Backend, @unchecked Sendable {
        var routes: [String: (Int, JSONValue)] = [:]
        private(set) var calls: [String] = []
        private(set) var bodies: [String: JSONValue] = [:]

        var displayName: String { "test-mac" }
        var isEncrypted: Bool { false }

        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            let key = "\(method) \(path)"
            calls.append(key)
            if let body, let j = JSONValue.parse(body) { bodies[key] = j }
            guard let route = routes[key] else {
                return HTTPResponse(status: 404, headers: [:], body: Data("not found".utf8))
            }
            return HTTPResponse(status: route.0, headers: ["content-type": "application/json"], body: route.1.encoded())
        }

        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw URLError(.unsupportedURL)
        }

        func socket(path: String) async throws -> any BackendSocket { throw URLError(.unsupportedURL) }
        func shutdown() async {}
    }

    private func makeShareJSON(
        sourceKey: String = "card:c1",
        cardId: String = "c1",
        slug: String = "abc123",
        shareUrl: String = "https://share.alma.now/s/abc123",
        serverUrl: String = "https://share.alma.now",
        title: String = "Demo Card",
        publishedHash: String = "hash_pub",
        currentHash: String? = "hash_pub",
        visibility: String = "unlisted",
        viewCount: Int = 5,
        expiresAt: String = "",
        createdAt: String = "2026-12-28T10:00:00Z",
        updatedAt: String = "2026-12-28T11:00:00Z"
    ) -> JSONValue {
        var obj: [String: JSONValue] = [
            "sourceKey": .string(sourceKey),
            "cardId": .string(cardId),
            "slug": .string(slug),
            "shareUrl": .string(shareUrl),
            "serverUrl": .string(serverUrl),
            "title": .string(title),
            "publishedHash": .string(publishedHash),
            "visibility": .string(visibility),
            "viewCount": .number(Double(viewCount)),
            "expiresAt": .string(expiresAt),
            "createdAt": .string(createdAt),
            "updatedAt": .string(updatedAt),
        ]
        if let currentHash { obj["currentHash"] = .string(currentHash) }
        return .object(obj)
    }

    override func tearDown() async throws {
        CardShareStore.shared.clearAll()
        try await super.tearDown()
    }

    func testPerComputerBucketingAndEventIsolation() async {
        let store = CardShareStore()
        let macA = ScriptedBackend()
        let macB = ScriptedBackend()

        macA.routes["GET /api/cards/shares"] = (200, [
            "shares": [makeShareJSON(sourceKey: "card:a1", slug: "slugA", shareUrl: "https://share.alma.now/s/slugA", title: "Mac A Card", viewCount: 3)],
            "serverUrl": "https://share.alma.now",
        ])
        macB.routes["GET /api/cards/shares"] = (200, [
            "shares": [makeShareJSON(sourceKey: "card:b1", slug: "slugB", shareUrl: "https://share.alma.now/s/slugB", title: "Mac B Card", viewCount: 9)],
            "serverUrl": "https://custom.example.com",
        ])

        await store.loadIfNeeded(backend: macA, computer: "mac-a")
        XCTAssertTrue(store.isLoaded(computer: "mac-a"))
        XCTAssertFalse(store.isLoaded(computer: "mac-b"))
        XCTAssertFalse(store.isLoaded(computer: nil))

        // Loading Mac B must not be skipped by Mac A's loaded flag.
        await store.loadIfNeeded(backend: macB, computer: "mac-b")
        XCTAssertTrue(store.isLoaded(computer: "mac-b"))
        XCTAssertEqual(store.share(for: "card:a1", computer: "mac-a")?.slug, "slugA")
        XCTAssertNil(store.share(for: "card:a1", computer: "mac-b"))
        XCTAssertEqual(store.share(for: "card:b1", computer: "mac-b")?.slug, "slugB")
        XCTAssertNil(store.share(for: "card:b1", computer: "mac-a"))

        // Event for Mac A only mutates Mac A's bucket.
        store.applyEvent([
            "sourceKey": "card:a2",
            "share": makeShareJSON(sourceKey: "card:a2", slug: "slugA2", shareUrl: "https://share.alma.now/s/slugA2"),
        ], computer: "mac-a")
        XCTAssertNotNil(store.share(for: "card:a2", computer: "mac-a"))
        XCTAssertNil(store.share(for: "card:a2", computer: "mac-b"))

        // Revocation for Mac A leaves Mac B untouched.
        store.applyEvent(["sourceKey": "card:b1", "revoked": true], computer: "mac-a")
        XCTAssertNotNil(store.share(for: "card:b1", computer: "mac-b"))
        store.applyEvent(["sourceKey": "card:b1", "revoked": true], computer: "mac-b")
        XCTAssertNil(store.share(for: "card:b1", computer: "mac-b"))

        // Invalidate resets loaded only for that computer; clear drops only that computer.
        store.invalidate(computer: "mac-a")
        XCTAssertFalse(store.isLoaded(computer: "mac-a"))
        XCTAssertTrue(store.isLoaded(computer: "mac-b"))
        store.clear(computer: "mac-a")
        XCTAssertTrue(store.shares(for: "mac-a").isEmpty)
        XCTAssertTrue(store.isLoaded(computer: "mac-b"))
    }

    func testRefreshCallsQueryParamAndUpdatesMetadata() async {
        let store = CardShareStore()
        let mac = ScriptedBackend()
        mac.routes["GET /api/cards/shares?refresh=1"] = (200, [
            "shares": [makeShareJSON(
                sourceKey: "card:c1",
                slug: "abc123",
                publishedHash: "old_hash",
                currentHash: "new_hash",
                visibility: "passcode",
                viewCount: 42,
                expiresAt: "2027-01-15T00:00:00Z"
            )],
            "serverUrl": "https://share.alma.now",
        ])

        let err = await store.refresh(backend: mac, computer: "mac-1")
        XCTAssertNil(err)
        XCTAssertEqual(mac.calls, ["GET /api/cards/shares?refresh=1"])

        let info = store.share(for: "card:c1", computer: "mac-1")
        XCTAssertEqual(info?.viewCount, 42)
        XCTAssertEqual(info?.visibility, "passcode")
        XCTAssertEqual(info?.isPasscodeProtected, true)
        XCTAssertEqual(info?.hasUpdate(), true)
        XCTAssertEqual(info?.expiresAt, "2027-01-15T00:00:00Z")
    }

    func testUpdatePasscodeAndExpirySendDistinctPatchPayloads() async {
        let store = CardShareStore()
        let mac = ScriptedBackend()

        mac.routes["PATCH /api/cards/share"] = (200, makeShareJSON(
            sourceKey: "card:c1",
            slug: "abc123",
            visibility: "passcode",
            viewCount: 7
        ))

        let setOK = await store.updatePasscode(
            backend: mac,
            computer: "mac-1",
            sourceKey: "card:c1",
            slug: "abc123",
            passcode: "secret42"
        )
        XCTAssertTrue(setOK)
        let setBody = mac.bodies["PATCH /api/cards/share"]
        XCTAssertEqual(setBody?["sourceKey"]?.string, "card:c1")
        XCTAssertEqual(setBody?["slug"]?.string, "abc123")
        XCTAssertEqual(setBody?["passcode"]?.string, "secret42")
        XCTAssertNil(setBody?["expiresInDays"], "passcode PATCH must omit expiresInDays to preserve existing expiry")
        XCTAssertEqual(store.share(for: "card:c1", computer: "mac-1")?.isPasscodeProtected, true)

        // Remove passcode sends empty string.
        mac.routes["PATCH /api/cards/share"] = (200, makeShareJSON(
            sourceKey: "card:c1",
            slug: "abc123",
            visibility: "unlisted",
            viewCount: 7
        ))
        let clearOK = await store.updatePasscode(
            backend: mac,
            computer: "mac-1",
            sourceKey: "card:c1",
            slug: "abc123",
            passcode: ""
        )
        XCTAssertTrue(clearOK)
        XCTAssertEqual(mac.bodies["PATCH /api/cards/share"]?["passcode"]?.string, "")
        XCTAssertEqual(store.share(for: "card:c1", computer: "mac-1")?.isPasscodeProtected, false)

        // Expiry PATCH omits passcode to preserve existing passcode.
        let expOK = await store.updateExpiry(
            backend: mac,
            computer: "mac-1",
            sourceKey: "card:c1",
            slug: "abc123",
            days: 7
        )
        XCTAssertTrue(expOK)
        let expBody = mac.bodies["PATCH /api/cards/share"]
        XCTAssertEqual(expBody?["expiresInDays"]?.int, 7)
        XCTAssertNil(expBody?["passcode"], "expiry PATCH must omit passcode to preserve existing passcode")
    }

    func testShareOmitsOptionalPasscodeAndExpiryWhenNil() async {
        let store = CardShareStore()
        let mac = ScriptedBackend()
        mac.routes["POST /api/cards/share"] = (200, makeShareJSON(sourceKey: "widget:1", cardId: ""))

        let result = await store.share(
            backend: mac,
            computer: "mac-1",
            sourceKey: "widget:1",
            cardID: "",
            title: "Chart",
            description: "",
            html: "<div>hi</div>",
            herdrPane: "",
            herdrPath: "",
            dark: true
        )
        XCTAssertNotNil(result)
        let body = mac.bodies["POST /api/cards/share"]
        XCTAssertNil(body?["expiresInDays"])
        XCTAssertNil(body?["passcode"])
        XCTAssertEqual(body?["sourceKey"]?.string, "widget:1")
        XCTAssertEqual(body?["dark"]?.bool, true)
    }

    func testLoadAndSaveConfig() async {
        let store = CardShareStore()
        let mac = ScriptedBackend()
        mac.routes["GET /api/cards/config"] = (200, [
            "shareServerUrl": "https://cards.example.com",
            "defaultShareServerUrl": "https://share.alma.now",
            "hasToken": true,
        ])
        mac.routes["PUT /api/cards/config"] = (200, [
            "shareServerUrl": "",
            "defaultShareServerUrl": "https://share.alma.now",
            "hasToken": false,
        ])

        let cfg = await store.loadConfig(backend: mac, computer: "mac-1")
        XCTAssertEqual(cfg?.shareServerUrl, "https://cards.example.com")
        XCTAssertEqual(cfg?.defaultShareServerUrl, "https://share.alma.now")
        XCTAssertEqual(cfg?.effectiveServerUrl, "https://cards.example.com")
        XCTAssertEqual(cfg?.hasToken, true)

        let updated = await store.saveConfig(
            backend: mac,
            computer: "mac-1",
            shareServerUrl: "",
            shareToken: nil,
            clearToken: true
        )
        XCTAssertEqual(updated?.shareServerUrl, "")
        XCTAssertEqual(updated?.effectiveServerUrl, "https://share.alma.now")
        XCTAssertEqual(updated?.hasToken, false)
        let putBody = mac.bodies["PUT /api/cards/config"]
        XCTAssertEqual(putBody?["shareServerUrl"]?.string, "")
        XCTAssertEqual(putBody?["clearToken"]?.bool, true)
        XCTAssertNil(putBody?["shareToken"])
    }

    func testHasUpdateForCurrentHashAndRawHTML() throws {
        // Card with server currentHash matching publishedHash -> no update.
        let upToDate = try XCTUnwrap(CardShareInfo(makeShareJSON(publishedHash: "aaa", currentHash: "aaa")))
        XCTAssertFalse(upToDate.hasUpdate())

        // Card with server currentHash differing -> update available.
        let outdated = try XCTUnwrap(CardShareInfo(makeShareJSON(publishedHash: "aaa", currentHash: "bbb")))
        XCTAssertTrue(outdated.hasUpdate())

        // Raw HTML widget without cardId/currentHash: compare SHA-256 of raw HTML.
        let html = "<div>hello</div>"
        let sha = CardShareInfo.sha256Hex(html)
        let rawSame = try XCTUnwrap(CardShareInfo(makeShareJSON(sourceKey: "widget:1", cardId: "", publishedHash: sha, currentHash: nil)))
        XCTAssertFalse(rawSame.hasUpdate(rawHTML: html))
        XCTAssertTrue(rawSame.hasUpdate(rawHTML: "<div>changed</div>"))

        // Older server without publishedHash -> never falsely outdated.
        let legacy = try XCTUnwrap(CardShareInfo(makeShareJSON(publishedHash: "", currentHash: nil)))
        XCTAssertFalse(legacy.hasUpdate(rawHTML: html))
    }

    func testShareServerURLValidator() {
        XCTAssertEqual(ShareServerURLValidator.normalize(""), "")
        XCTAssertEqual(ShareServerURLValidator.normalize("   "), "")
        XCTAssertEqual(ShareServerURLValidator.normalize("https://share.alma.now///"), "https://share.alma.now")
        XCTAssertEqual(ShareServerURLValidator.normalize("http://localhost:8787/"), "http://localhost:8787")
        XCTAssertNil(ShareServerURLValidator.normalize("ftp://example.com"))
        XCTAssertNil(ShareServerURLValidator.normalize("not-a-url"))
        XCTAssertNil(ShareServerURLValidator.normalize("https://"))
    }
}

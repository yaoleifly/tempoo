package me.yetone.alma.chat

import java.io.File
import java.time.Instant
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class WidgetCardShareTest {
    private class FakeBackend(
        private val handler: (method: String, path: String, body: JsonValue?) -> HttpResponse,
    ) : Backend {
        data class RecordedCall(val method: String, val path: String, val body: JsonValue?)
        val calls = mutableListOf<RecordedCall>()

        override val displayName: String = "Fake Mac"
        override val isEncrypted: Boolean = true

        override suspend fun request(
            method: String,
            path: String,
            headers: Map<String, String>,
            body: ByteArray?,
        ): HttpResponse {
            val parsed = body?.takeIf { it.isNotEmpty() }?.let { JsonValue.parse(it) }
            calls += RecordedCall(method, path, parsed)
            return handler(method, path, parsed)
        }

        override suspend fun stream(
            method: String,
            path: String,
            headers: Map<String, String>,
            body: ByteArray?,
        ): Pair<RelayResponseHead, TunnelBody> = throw UnsupportedOperationException()

        override suspend fun socket(path: String): BackendSocket = throw UnsupportedOperationException()
        override suspend fun shutdown() {}
    }

    private fun jsonResponse(status: Int, json: String): HttpResponse =
        HttpResponse(status, mapOf("content-type" to "application/json"), json.toByteArray(Charsets.UTF_8))

    @Before
    fun setUp() {
        CardShareStore.resetAll()
    }

    @Test
    fun parsesFullCardShareContract() {
        val raw = JsonValue.parse(
            """
            {
              "sourceKey": "card:c_123",
              "cardId": "c_123",
              "slug": "abc999",
              "shareUrl": "https://share.alma.now/s/abc999",
              "serverUrl": "https://share.alma.now",
              "title": "Q4 Revenue",
              "publishedHash": "deadbeef",
              "currentHash": "cafebabe",
              "visibility": "passcode",
              "viewCount": 42,
              "expiresAt": "2027-01-05T00:00:00Z",
              "createdAt": "2026-12-20T10:00:00Z",
              "updatedAt": "2026-12-28T12:00:00Z"
            }
            """.trimIndent(),
        )
        val info = CardShareInfo.from(raw)
        assertNotNull(info)
        info!!
        assertEquals("card:c_123", info.sourceKey)
        assertEquals("c_123", info.cardId)
        assertEquals("abc999", info.slug)
        assertEquals("https://share.alma.now/s/abc999", info.shareUrl)
        assertEquals("https://share.alma.now", info.serverUrl)
        assertEquals("Q4 Revenue", info.title)
        assertEquals("deadbeef", info.publishedHash)
        assertEquals("cafebabe", info.currentHash)
        assertEquals("passcode", info.visibility)
        assertTrue(info.isPasscodeProtected)
        assertEquals(42, info.viewCount)
        assertEquals("2027-01-05T00:00:00Z", info.expiresAt)
        assertEquals("2026-12-20T10:00:00Z", info.createdAt)
        assertEquals("2026-12-28T12:00:00Z", info.updatedAt)
        assertTrue(info.hasLocalUpdate())
    }

    @Test
    fun detectsStaleContentViaCurrentHashOrRawHtmlSha256() {
        val html = "<div>Hello Alma</div>"
        val hash = sha256Hex(html)

        // Managed card: compares currentHash vs publishedHash.
        val managedUpToDate = CardShareInfo(
            sourceKey = "card:1",
            cardId = "1",
            slug = "s1",
            shareUrl = "https://share.alma.now/s/s1",
            title = "Managed",
            publishedHash = "aaa",
            currentHash = "aaa",
            expiresAt = "",
            updatedAt = "",
        )
        assertFalse(managedUpToDate.hasLocalUpdate(rawHtml = "<div>ignored</div>"))
        assertTrue(managedUpToDate.copy(currentHash = "bbb").hasLocalUpdate())
        assertFalse(managedUpToDate.copy(currentHash = "").hasLocalUpdate(rawHtml = "<div>ignored</div>"))

        // Raw HTML widget (cardId empty): compares SHA-256(rawHtml) vs publishedHash.
        val rawWidget = CardShareInfo(
            sourceKey = "widget:w1",
            cardId = "",
            slug = "s2",
            shareUrl = "https://share.alma.now/s/s2",
            title = "Widget",
            publishedHash = hash,
            expiresAt = "",
            updatedAt = "",
        )
        assertFalse(rawWidget.hasLocalUpdate(rawHtml = html))
        assertTrue(rawWidget.hasLocalUpdate(rawHtml = "<div>Updated Alma</div>"))
        assertFalse(rawWidget.copy(publishedHash = "").hasLocalUpdate(rawHtml = html))
    }

    @Test
    fun bucketsSharesAndEventsByComputerWithoutLeaking() = runBlocking {
        val macA = FakeBackend { _, path, _ ->
            assertEquals("/api/cards/shares", path)
            jsonResponse(
                200,
                """{"serverUrl":"https://share.alma.now","shares":[{"sourceKey":"card:shared","cardId":"c1","slug":"slug-a","shareUrl":"https://share.alma.now/s/slug-a","title":"Mac A Card","visibility":"unlisted","viewCount":3,"expiresAt":"","updatedAt":"2026-12-28T10:00:00Z"}]}""",
            )
        }
        val macB = FakeBackend { _, path, _ ->
            assertEquals("/api/cards/shares", path)
            jsonResponse(
                200,
                """{"serverUrl":"https://custom.example","shares":[{"sourceKey":"card:shared","cardId":"c2","slug":"slug-b","shareUrl":"https://custom.example/s/slug-b","title":"Mac B Card","visibility":"passcode","viewCount":9,"expiresAt":"","updatedAt":"2026-12-28T11:00:00Z"}]}""",
            )
        }

        CardShareStore.loadIfNeeded(macA, computer = null)
        CardShareStore.loadIfNeeded(macB, computer = "mac-b")

        assertEquals(CardShareStore.PRIMARY_BACKEND_KEY, CardShareStore.backendKey(null))
        assertEquals("mac-b", CardShareStore.backendKey("mac-b"))
        assertTrue(CardShareStore.isLoaded(null))
        assertTrue(CardShareStore.isLoaded("mac-b"))
        assertFalse(CardShareStore.isLoaded("mac-c"))

        assertEquals("slug-a", CardShareStore.shareFor(null, "card:shared")?.slug)
        assertEquals("slug-b", CardShareStore.shareFor("mac-b", "card:shared")?.slug)
        assertNull(CardShareStore.shareFor("mac-c", "card:shared"))

        // Event revoking Mac A's card does not touch Mac B's bucket.
        CardShareStore.applyEvent(
            JsonValue.of("sourceKey" to "card:shared", "revoked" to true),
            computer = null,
        )
        assertNull(CardShareStore.shareFor(null, "card:shared"))
        assertEquals("slug-b", CardShareStore.shareFor("mac-b", "card:shared")?.slug)

        // Resetting Mac B clears only Mac B.
        CardShareStore.reset("mac-b")
        assertFalse(CardShareStore.isLoaded("mac-b"))
        assertTrue(CardShareStore.sharesFor("mac-b").isEmpty())
        assertTrue(CardShareStore.isLoaded(null))
    }

    @Test
    fun refreshReconcilesBucketAndUpdatesMetadata() = runBlocking {
        CardShareStore.applyEvent(
            JsonValue.parse(
                """{"sourceKey":"card:stale","share":{"sourceKey":"card:stale","cardId":"s","slug":"old","shareUrl":"https://share.alma.now/s/old","title":"Old","expiresAt":"","updatedAt":"2026-12-20T00:00:00Z"}}""",
            )!!,
            computer = "mac-1",
        )
        CardShareStore.applyEvent(
            JsonValue.parse(
                """{"sourceKey":"card:other","share":{"sourceKey":"card:other","cardId":"o","slug":"other","shareUrl":"https://share.alma.now/s/other","title":"Other Mac","expiresAt":"","updatedAt":"2026-12-20T00:00:00Z"}}""",
            )!!,
            computer = "mac-2",
        )

        val backend = FakeBackend { method, path, _ ->
            assertEquals("GET", method)
            assertEquals("/api/cards/shares?refresh=1", path)
            jsonResponse(
                200,
                """{"serverUrl":"https://share.alma.now","shares":[{"sourceKey":"card:live","cardId":"l","slug":"live","shareUrl":"https://share.alma.now/s/live","title":"Live","visibility":"passcode","viewCount":17,"expiresAt":"","updatedAt":"2026-12-28T12:00:00Z"}]}""",
            )
        }

        assertTrue(CardShareStore.refresh(backend, computer = "mac-1"))
        assertNull(CardShareStore.shareFor("mac-1", "card:stale"))
        val live = CardShareStore.shareFor("mac-1", "card:live")
        assertNotNull(live)
        assertEquals(17, live!!.viewCount)
        assertTrue(live.isPasscodeProtected)
        // mac-2 bucket remains untouched.
        assertNotNull(CardShareStore.shareFor("mac-2", "card:other"))
    }

    @Test
    fun patchPasscodeAndExpiryPreserveUnmentionedFields() = runBlocking {
        val backend = FakeBackend { method, path, body ->
            assertEquals("PATCH", method)
            assertEquals("/api/cards/share", path)
            val pass = body?.get("passcode")?.string
            val vis = if (!pass.isNullOrEmpty()) "passcode" else "unlisted"
            jsonResponse(
                200,
                """{"sourceKey":"card:1","cardId":"1","slug":"s1","shareUrl":"https://share.alma.now/s/s1","title":"T","visibility":"$vis","viewCount":5,"expiresAt":"","updatedAt":"2026-12-28T12:00:00Z"}""",
            )
        }

        // Set passcode: must include passcode and omit expiresInDays.
        val locked = CardShareStore.updatePasscode(backend, "mac-1", "card:1", "s1", "secret123")
        assertNotNull(locked)
        assertTrue(locked!!.isPasscodeProtected)
        assertEquals("secret123", backend.calls[0].body?.get("passcode")?.string)
        assertNull(backend.calls[0].body?.get("expiresInDays"))

        // Remove passcode: must send empty passcode "" and omit expiresInDays.
        val unlocked = CardShareStore.updatePasscode(backend, "mac-1", "card:1", "s1", "")
        assertNotNull(unlocked)
        assertFalse(unlocked!!.isPasscodeProtected)
        assertEquals("", backend.calls[1].body?.get("passcode")?.string)
        assertNull(backend.calls[1].body?.get("expiresInDays"))

        // Update expiry: must include expiresInDays and omit passcode.
        CardShareStore.updateExpiry(backend, "card:1", "s1", 7, computer = "mac-1")
        assertEquals(7, backend.calls[2].body?.get("expiresInDays")?.int)
        assertNull(backend.calls[2].body?.get("passcode"))
    }

    @Test
    fun loadAndSaveConfigUseContractFields() = runBlocking {
        var currentUrl = ""
        var hasToken = false
        val backend = FakeBackend { method, path, body ->
            assertEquals("/api/cards/config", path)
            when (method) {
                "GET" -> jsonResponse(
                    200,
                    """{"shareServerUrl":"$currentUrl","defaultShareServerUrl":"https://share.alma.now","hasToken":$hasToken}""",
                )
                "PUT" -> {
                    body?.get("shareServerUrl")?.string?.let { currentUrl = it }
                    if (body?.get("clearToken")?.bool == true) hasToken = false
                    if (!body?.get("shareToken")?.string.isNullOrEmpty()) hasToken = true
                    jsonResponse(
                        200,
                        """{"shareServerUrl":"$currentUrl","defaultShareServerUrl":"https://share.alma.now","hasToken":$hasToken}""",
                    )
                }
                else -> jsonResponse(405, "{}")
            }
        }

        val initial = CardShareStore.loadConfig(backend, "mac-1").getOrThrow()
        assertEquals("", initial.shareServerUrl)
        assertEquals("https://share.alma.now", initial.effectiveServerUrl)
        assertFalse(initial.hasToken)

        val saved = CardShareStore.saveConfig(
            backend,
            computer = "mac-1",
            shareServerUrl = "https://cards.example.com",
            shareToken = "tok_live_123",
        ).getOrThrow()
        assertEquals("https://cards.example.com", saved.shareServerUrl)
        assertTrue(saved.hasToken)
        assertEquals("https://cards.example.com", backend.calls[1].body?.get("shareServerUrl")?.string)
        assertEquals("tok_live_123", backend.calls[1].body?.get("shareToken")?.string)
        assertNull(backend.calls[1].body?.get("clearToken"))

        val cleared = CardShareStore.saveConfig(backend, computer = "mac-1", clearToken = true).getOrThrow()
        assertFalse(cleared.hasToken)
        assertEquals(true, backend.calls[2].body?.get("clearToken")?.bool)
        assertNull(backend.calls[2].body?.get("shareServerUrl"))
        assertNull(backend.calls[2].body?.get("shareToken"))

        val reset = CardShareStore.saveConfig(backend, computer = "mac-1", shareServerUrl = "").getOrThrow()
        assertEquals("", reset.shareServerUrl)
        assertEquals("https://share.alma.now", reset.effectiveServerUrl)
        assertEquals("", backend.calls[3].body?.get("shareServerUrl")?.string)
    }

    @Test
    fun formatsViewCountAndExpiryLabels() {
        assertEquals("0 views", formatViewCount(0))
        assertEquals("1 view", formatViewCount(1))
        assertEquals("12 views", formatViewCount(12))

        val now = Instant.parse("2026-12-28T12:00:00Z")
        assertEquals(ShareExpiryLabel("Never expires", false), formatShareExpiry("", now))
        assertEquals(ShareExpiryLabel("Expired", true), formatShareExpiry("2026-12-27T12:00:00Z", now))
        assertEquals(ShareExpiryLabel("Expires today", false), formatShareExpiry("2026-12-28T20:00:00Z", now))
        assertEquals(ShareExpiryLabel("Expires in 1 day", false), formatShareExpiry("2026-12-29T18:00:00Z", now))
        assertEquals(ShareExpiryLabel("Expires in 7 days", false), formatShareExpiry("2027-01-04T15:00:00Z", now))
    }

    @Test
    fun cardAndSharedPagesStringsAreLocalized() {
        val zhHans = L10n.Table().apply {
            load(File("src/main/assets/l10n/zh-Hans.strings").readText())
            load(File("src/main/assets/l10n/zh-Hans.android.strings").readText())
        }
        val zhHant = L10n.Table().apply {
            load(File("src/main/assets/l10n/zh-Hant.strings").readText())
            load(File("src/main/assets/l10n/zh-Hant.android.strings").readText())
        }
        val ko = L10n.Table().apply {
            load(File("src/main/assets/l10n/ko.strings").readText())
            load(File("src/main/assets/l10n/ko.android.strings").readText())
        }

        assertEquals("已分享网页", zhHans.lookup("Shared web pages"))
        assertEquals("已分享網頁", zhHant.lookup("Shared web pages"))
        assertEquals("공유된 웹 페이지", ko.lookup("Shared web pages"))

        assertEquals("12 次浏览", zhHans.lookup("12 views"))
        assertEquals("12 次瀏覽", zhHant.lookup("12 views"))
        assertEquals("조회 12회", ko.lookup("12 views"))

        assertEquals("1 次浏览", zhHans.lookup("1 view"))
        assertEquals("7 天后过期", zhHans.lookup("Expires in 7 days"))
        assertEquals("7일 후 만료", ko.lookup("Expires in 7 days"))

        assertEquals("访问密码保护", zhHans.lookup("Passcode protection"))
        assertEquals("存取密碼保護", zhHant.lookup("Passcode protection"))
        assertEquals("암호 보호", ko.lookup("Passcode protection"))

        assertEquals("停止分享“Revenue”？", zhHans.lookup("Stop sharing “Revenue”?"))
        assertEquals("停止分享「Revenue」？", zhHant.lookup("Stop sharing “Revenue”?"))
        assertEquals("“Revenue” 공유를 중지할까요?", ko.lookup("Stop sharing “Revenue”?"))
    }
}

package me.yetone.alma.settings

import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.pairing.PairingLink
import me.yetone.alma.pairing.PairingPresence
import me.yetone.alma.pairing.PairingPresenceProbe
import me.yetone.alma.relay.RelayCrypto
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.RelayTunnel
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.File
import java.net.ServerSocket
import java.net.URI
import java.time.Instant
import java.time.LocalDate
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.concurrent.thread

/**
 * The computer's sign-in to the relay, said on the phone while it still
 * reaches the computer, and named instead of the network when it doesn't
 * (postmortem 790). Port of RelaySignInTests.swift.
 */
class RelaySignInTest {
    private class FakeBackend(val status: Int, val json: String) : Backend {
        override val displayName = "fake"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            assertEquals("/api/mobile-relay/sign-in", path)
            return HttpResponse(status, emptyMap(), json.toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    @Test fun readsTheComputersAnswer() = runBlocking {
        val s = AlmaApi(FakeBackend(200, """{"state":"expired","expiresAt":1798380360000,"reason":null,"needsSignIn":true}""")).relaySignIn()!!
        assertEquals("expired", s.state)
        assertTrue(s.needsSignIn)
        assertFalse(s.fromRelay)
        assertEquals(Instant.ofEpochSecond(1_798_380_360), s.expiresAt)
        val none = RelaySignIn.of(JsonValue.parse("""{"state":"none","expiresAt":null,"reason":null,"needsSignIn":false}"""))!!
        assertNull(none.expiresAt)
        assertFalse(none.needsSignIn)
        assertNull(RelaySignIn.of(JsonValue.parse("{}")))
    }

    @Test fun anOlderComputerAnswers404() = runBlocking {
        try {
            AlmaApi(FakeBackend(404, """{"error":"Not found"}""")).relaySignIn()
            fail("it answered")
        } catch (e: ApiError) {
            assertEquals(404, e.status)
        }
    }

    @Test fun settle() {
        val expired = RelaySignIn("expired", needsSignIn = true)
        val refused = RelaySignIn("refused", needsSignIn = true)
        val ahead = RelaySignIn("expiring", needsSignIn = true)
        val ok = RelaySignIn("ok", needsSignIn = false)
        val atRelay = RelaySignIn.EXPIRED_AT_RELAY
        fun check(known: RelaySignIn?, presence: PairingPresence?, marked: Boolean, want: RelaySignIn?, blocks: Boolean) =
            assertEquals("$known $presence $marked", RelaySignIn.Settled(want, blocks), RelaySignIn.settle(known, presence, marked))
        val away = PairingPresence.Offline
        // The relay says so: believed whatever was known.
        check(null, away, true, atRelay, true)
        check(ok, away, true, atRelay, true)
        check(ahead, away, true, atRelay, true)
        check(refused, away, true, refused, true)
        // The computer said so at home, and the relay hasn't got it.
        check(expired, away, false, expired, true)
        // A computer that is only away: nothing to do with its sign-in.
        check(null, away, false, null, false)
        check(ok, away, false, ok, false)
        check(ahead, away, false, ahead, false)
        // The relay takes back what it said, or has the computer again.
        check(atRelay, away, false, null, false)
        check(expired, PairingPresence.Online, false, null, false)
        check(ahead, PairingPresence.Online, false, ahead, false)
        // The relay wasn't reached: it may well be the network.
        check(expired, null, false, expired, false)
        check(atRelay, null, false, atRelay, false)
    }

    @Test fun theRelaysRefusalIsReadFromItsOwn502Only() {
        assertTrue(PairingPresenceProbe.signInExpired(502, "expired"))
        assertFalse(PairingPresenceProbe.signInExpired(502, null))
        assertFalse(PairingPresenceProbe.signInExpired(502, "ok"))
        assertFalse(PairingPresenceProbe.signInExpired(403, "expired"))
        assertFalse(PairingPresenceProbe.signInExpired(null, "expired"))
    }

    /** A relay that refuses every request for a tunnel, as alma-relay 1.10.0 does. */
    private fun relay(marked: Boolean, asked: MutableList<String>): ServerSocket = ServerSocket(0).also { server ->
        thread(isDaemon = true) {
            while (!server.isClosed) {
                val s = runCatching { server.accept() }.getOrNull() ?: break
                thread(isDaemon = true) {
                    s.use {
                        val lines = s.getInputStream().bufferedReader()
                        asked += lines.readLine() ?: return@use
                        while (!lines.readLine().isNullOrEmpty()) Unit
                        val mark = if (marked) "x-alma-desktop-sign-in: expired\r\n" else ""
                        s.getOutputStream().write("HTTP/1.1 502 Bad Gateway\r\nx-alma-tunnel-offline: 1\r\n${mark}content-length: 0\r\nconnection: close\r\n\r\n".toByteArray())
                    }
                }
            }
        }
    }

    @Test fun theProbeReadsTheRelaysMarker() = runBlocking {
        for (marked in listOf(true, false)) {
            val asked = CopyOnWriteArrayList<String>()
            relay(marked, asked).use { server ->
                val at = URI("http://127.0.0.1:${server.localPort}")
                val r = PairingPresenceProbe.probeWithIdentity(PairingLink(at, true, "abc123"))
                assertEquals(PairingPresence.Offline, r.presence)
                assertEquals(marked, r.signInExpired)
                assertEquals(marked, PairingPresenceProbe.signInExpired(at, "abc123"))
                // Asked by the tunnel's routing token alone, never the pairing code.
                assertTrue(asked.all { RelayCrypto.routingToken("abc123") in it && "abc123" !in it })
            }
        }
    }

    @Test fun theTunnelsOwnReasonNamesTheSignIn() {
        val e = Exception("Invalid status code received: 502")
        assertEquals(RelaySignIn.EXPIRED_REASON, RelayTunnel.dialFailureReason(502, e, signInExpired = true))
        assertNotEquals(RelaySignIn.EXPIRED_REASON, RelayTunnel.dialFailureReason(502, e))
        assertEquals("The relay refused the connection (HTTP 403).", RelayTunnel.dialFailureReason(403, e))
        assertTrue(RelayTunnel.dialFailureReason(null, e).startsWith("Couldn't reach the relay: "))
    }

    @Test fun aNoteComesOnceADayPerComputerAndState() {
        val day = LocalDate.of(2026, 12, 29)
        val key = RelaySignIn.noteKey("a", "expired", day)
        assertEquals(key, RelaySignIn.noteKey("a", "expired", day))
        assertNotEquals(key, RelaySignIn.noteKey("a", "expired", day.plusDays(1)))
        assertNotEquals(key, RelaySignIn.noteKey("b", "expired", day))
        assertNotEquals(key, RelaySignIn.noteKey("a", "expiring", day))
    }

    @Test fun everyStateHasItsWordsInEveryLanguage() {
        val states = listOf(
            RelaySignIn("expired", needsSignIn = true), RelaySignIn("refused", needsSignIn = true),
            RelaySignIn("refused", reason = "relay_key", needsSignIn = true), RelaySignIn("expiring", needsSignIn = true),
        )
        assertEquals(4, states.map { it.title }.toSet().size)
        for (f in listOf("zh-Hans.strings", "zh-Hant.strings", "ko.strings")) {
            val t = L10n.Table().apply { load(File("src/main/assets/l10n/$f").readText()) }
            for (s in states) for (words in listOf(s.title, s.caption, s.downCaption, s.offlineReason)) {
                val said = t.lookup(words)
                assertTrue("$f: $words", said != null && said != words)
            }
        }
    }
}

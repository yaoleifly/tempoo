package me.yetone.alma.pairing

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import me.yetone.alma.relay.RelayCrypto
import me.yetone.alma.support.JsonValue
import okhttp3.OkHttpClient
import okhttp3.Request
import java.net.URI
import java.util.concurrent.TimeUnit

/**
 * Port of Pairing/PairingPresence.swift: whether a paired computer the phone
 * is not showing is online, for the dots in Settings → Your Devices (Discord:
 * jjb). The relay answers for a desktop that is away itself, with a 502 that
 * carries `x-alma-tunnel-offline`; any other answer came from the desktop
 * (which turns away a plain request on an E2E pairing with a 403). A LAN
 * pairing is asked for /api/health directly.
 *
 * Since alma-relay 1.10.0 the 502 also says when the desktop is away because
 * the relay turned it down: its sign-in there has run out.
 */
enum class PairingPresence { Online, Offline }

/**
 * What /api/health says about the computer behind a pairing: its name, its
 * own id (servers from 0.4.1540 on), and whether it has no desktop to show
 * (`display: false`, a server nobody is signed in to).
 */
data class MacIdentity(val name: String?, val deviceId: String?, val noDisplay: Boolean = false) {
    companion object {
        fun of(json: JsonValue?): MacIdentity? {
            json ?: return null
            return MacIdentity(json["name"]?.string?.trim()?.ifEmpty { null }, json["deviceId"]?.string?.trim()?.ifEmpty { null }, json["display"]?.bool == false)
        }
    }
}

object PairingPresenceProbe {
    const val OFFLINE_HEADER = "x-alma-tunnel-offline"
    const val SIGN_IN_HEADER = "x-alma-desktop-sign-in"
    private const val TIMEOUT_S = 8L

    private val client by lazy {
        OkHttpClient.Builder()
            .connectTimeout(TIMEOUT_S, TimeUnit.SECONDS)
            .readTimeout(TIMEOUT_S, TimeUnit.SECONDS)
            .callTimeout(TIMEOUT_S, TimeUnit.SECONDS)
            .build()
    }

    fun url(link: PairingLink): String? {
        val t = link.target
        if (link.e2e) return relayUrl(t, link.code)
        return t.toString().trimEnd('/') + "/api/health"
    }

    private fun relayUrl(relay: URI, code: String): String? {
        if (relay.host == null) return null
        val scheme = if (relay.scheme == "http" || relay.scheme == "ws") "http" else "https"
        return relayClientUri(relay, scheme, "/c/${RelayCrypto.routingToken(code)}/__alma_presence__").toString()
    }

    /** null: no answer (no network, the relay unreachable): nothing is known. */
    fun classify(e2e: Boolean, status: Int?, offlineHeader: Boolean): PairingPresence? {
        if (status == null) return if (e2e) null else PairingPresence.Offline
        if (e2e) return if (offlineHeader) PairingPresence.Offline else PairingPresence.Online
        return if (status in 200..299) PairingPresence.Online else PairingPresence.Offline
    }

    suspend fun probe(link: PairingLink): PairingPresence? = probeWithIdentity(link).presence

    /**
     * Whether the relay's own refusal says the desktop's sign-in has run
     * out. Only a refusal can: any other answer came from the desktop.
     */
    fun signInExpired(status: Int?, header: String?): Boolean = status == 502 && header == "expired"

    /** The same, asked of the relay for a tunnel it just refused. */
    suspend fun signInExpired(relay: URI, code: String): Boolean = withContext(Dispatchers.IO) {
        val url = relayUrl(relay, code) ?: return@withContext false
        runCatching {
            client.newCall(Request.Builder().url(url).get().build()).execute().use { signInExpired(it.code, it.header(SIGN_IN_HEADER)) }
        }.getOrDefault(false)
    }

    data class Answer(
        val presence: PairingPresence?,
        val identity: MacIdentity? = null,
        /** The relay says the computer's sign-in there has run out. */
        val signInExpired: Boolean = false,
    )

    /** The probe, with what a LAN pairing's /api/health said about the computer (a relay probe never reaches it). */
    suspend fun probeWithIdentity(link: PairingLink): Answer = withContext(Dispatchers.IO) {
        val url = url(link) ?: return@withContext Answer(null)
        try {
            client.newCall(Request.Builder().url(url).get().build()).execute().use { r ->
                val state = classify(link.e2e, r.code, r.header(OFFLINE_HEADER) != null)
                val identity = if (!link.e2e && state == PairingPresence.Online) {
                    runCatching { MacIdentity.of(JsonValue.parse(r.body?.string() ?: "")) }.getOrNull()
                } else {
                    null
                }
                Answer(state, identity, link.e2e && signInExpired(r.code, r.header(SIGN_IN_HEADER)))
            }
        } catch (_: Exception) {
            Answer(classify(link.e2e, null, false))
        }
    }
}

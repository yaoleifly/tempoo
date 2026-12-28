// The phone talks to exactly one Alma backend at a time. Direct = a URL the
// phone can reach (LAN / dev), Relay = the E2E tunnel. Port of
// Networking/Backend.swift.

package me.yetone.alma.networking

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.RelayTunnel
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.relay.TunneledSocket
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Log
import okhttp3.Call
import okhttp3.Callback
import okhttp3.MediaType.Companion.toMediaTypeOrNull
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import java.io.IOException
import java.net.URI
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/**
 * `interrupted`: the link dropped after the request went out and the
 * answer came from sending it again (keyed, so the Mac ran it once).
 */
class HttpResponse(val status: Int, val headers: Map<String, String>, val body: ByteArray, val interrupted: Boolean = false) {
    /** Read once, however often it is asked for. */
    val json: JsonValue? by lazy(LazyThreadSafetyMode.PUBLICATION) { JsonValue.parse(body) }
    val isOK: Boolean get() = status in 200..299

    /**
     * What [decode] makes of the body, worked out off the caller's thread
     * when it's long: a chat list over a megabyte, or a page of messages,
     * read on the main thread froze the slide or the scroll it came in
     * during (postmortem/411).
     */
    suspend fun <T> read(decode: (JsonValue?) -> T): T =
        if (body.size < READ_HERE_MAX) decode(json) else withContext(Dispatchers.Default) { decode(json) }

    companion object {
        /** Under this many bytes a body is read in less time than the hop to another thread takes. */
        const val READ_HERE_MAX = 4_096
    }
}

/**
 * A request through a backend that was shut down (the user switched to
 * another computer). Work that still holds the old backend (a poll
 * mid-flight, a socket redialing, a notification's action) gets this
 * instead of reaching the old computer again: the relay one would redial
 * its tunnel and keep it open for good. A cancellation, so it ends that
 * work quietly (iOS f864e267e).
 */
class BackendShutDown : kotlinx.coroutines.CancellationException("This computer's connection was closed")

interface BackendSocket {
    val messages: ReceiveChannel<SocketMessage>
    suspend fun send(text: String)
    suspend fun close()
}

interface Backend {
    val displayName: String
    val isEncrypted: Boolean
    suspend fun request(method: String, path: String, headers: Map<String, String> = emptyMap(), body: ByteArray? = null): HttpResponse
    suspend fun stream(method: String, path: String, headers: Map<String, String> = emptyMap(), body: ByteArray? = null): Pair<RelayResponseHead, TunnelBody>
    suspend fun socket(path: String): BackendSocket
    suspend fun shutdown()

    suspend fun get(path: String): HttpResponse {
        val r = request("GET", path)
        // Whoever asked reads it on the main thread, most often: a long one is read here first.
        if (r.headers["content-type"]?.contains("json") == true) r.read { }
        return r
    }
    suspend fun post(path: String, json: JsonValue) = request("POST", path, mapOf("content-type" to "application/json"), json.encoded())
    /** A POST the Mac runs once however often it is sent (see [Idempotency]). */
    suspend fun post(path: String, json: JsonValue, idempotencyKey: String) =
        request("POST", path, mapOf("content-type" to "application/json", Idempotency.HEADER to idempotencyKey), json.encoded())
    suspend fun put(path: String, json: JsonValue) = request("PUT", path, mapOf("content-type" to "application/json"), json.encoded())
    suspend fun delete(path: String) = request("DELETE", path)
}

// MARK: - Idempotency

/**
 * A request that changes something on the Mac (a prompt to an agent) and
 * may be sent twice: the first time, and again on the next link when the
 * tunnel dropped (a relay blip, a switch between the relay and the direct
 * road) after it went out but before its answer came back. The Mac runs one
 * key once and answers its retries with the first answer
 * (server-go/internal/idempotent, electron/idempotent-requests.ts).
 */
object Idempotency {
    const val HEADER = "X-Alma-Idempotency-Key"
    fun newKey(): String = java.util.UUID.randomUUID().toString()
}

/**
 * A keyed request went out, the link dropped before its answer, and no new
 * link came up in time to ask again: the Mac may well have it. Never read as
 * "not sent": putting a prompt back to be sent again would run it twice.
 */
class DeliveryUnknown(val reason: String) : Exception("The connection dropped; the message may have reached the computer.")

/**
 * Runs [attempt] and, when the link drops under it, again on the next link.
 * Unsent (the frame never left the phone) goes again whatever it is; Closed
 * (it went out) goes again only when [keyed], and then a request that can't
 * be asked about again within [windowMs] ends in [DeliveryUnknown].
 * Port of RelayBackend.deliver (Backend.swift).
 */
suspend fun deliverAcrossDrops(
    keyed: Boolean,
    windowMs: Long,
    backoffMs: Long = 250,
    alive: () -> Boolean = { true },
    log: (String) -> Unit = { Log.relay.info(it) },
    safe: Boolean = false,
    connect: suspend () -> Unit,
    attempt: suspend () -> HttpResponse,
): HttpResponse {
    val deadline = System.nanoTime() + windowMs * 1_000_000
    var mayHaveArrived = false
    var tries = 0
    var closedReadRetries = 0
    fun backoff() = minOf(backoffMs shl minOf(tries - 1, 3), 2_000L)
    fun timeLeft(wait: Long) = System.nanoTime() + wait * 1_000_000 < deadline
    while (true) {
        tries += 1
        currentCoroutineContext().ensureActive()
        try {
            connect()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (!mayHaveArrived) throw e
            val wait = backoff()
            if (!alive() || !timeLeft(wait)) throw DeliveryUnknown(e.message ?: "")
            delay(wait)
            continue
        }
        val failure: RelayError = try {
            val r = attempt()
            if (tries > 1) log("request answered on try $tries${if (mayHaveArrived) " (sent again after the link dropped)" else ""}")
            return if (mayHaveArrived) HttpResponse(r.status, r.headers, r.body, interrupted = true) else r
        } catch (e: RelayError) {
            e
        }
        val resend = when (failure) {
            is RelayError.Unsent -> true
            is RelayError.Closed -> when {
                keyed -> { mayHaveArrived = true; true }
                safe && closedReadRetries < 2 -> { closedReadRetries += 1; true }
                else -> false
            }
            else -> false
        }
        val wait = backoff()
        if (!resend || !alive() || !timeLeft(wait)) {
            if (mayHaveArrived) throw DeliveryUnknown(failure.message ?: "")
            throw failure
        }
        log("request cut off (${failure.message}); sending it again${if (keyed) " (keyed)" else ""}")
        delay(wait)
    }
}

// MARK: - Direct

class DirectBackend(base: URI) : Backend {
    val base: String = base.toString().trimEnd('/')
    private val host = base.host
    private val client = OkHttpClient.Builder()
        .connectTimeout(30, TimeUnit.SECONDS)
        .readTimeout(30, TimeUnit.SECONDS)
        .callTimeout(600, TimeUnit.SECONDS)
        .build()
    private val socketClient = client.newBuilder()
        .pingInterval(15, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.SECONDS)
        .callTimeout(0, TimeUnit.SECONDS)
        .build()
    @Volatile private var closed = false

    private fun enter() {
        if (closed) throw BackendShutDown()
    }

    override val displayName: String get() = host ?: base
    override val isEncrypted: Boolean get() = base.startsWith("https")

    private fun makeRequest(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Request {
        val b = Request.Builder().url(base + path)
        headers.forEach { (k, v) -> b.header(k, v) }
        val m = method.uppercase()
        val rb = when {
            body != null -> body.toRequestBody(headers.entries.firstOrNull { it.key.equals("content-type", true) }?.value?.toMediaTypeOrNull())
            m == "POST" || m == "PUT" || m == "PATCH" -> ByteArray(0).toRequestBody(null)
            else -> null
        }
        return b.method(m, rb).build()
    }

    private suspend fun execute(req: Request): Response = suspendCancellableCoroutine { cont ->
        val call = client.newCall(req)
        cont.invokeOnCancellation { call.cancel() }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) = cont.resumeWithException(e)
            override fun onResponse(call: Call, response: Response) = cont.resume(response)
        })
    }

    private fun headersOf(r: Response) = r.headers.toMultimap().mapKeys { it.key.lowercase() }.mapValues { it.value.joinToString(", ") }

    override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = OwnTraffic.on {
        enter()
        val r = execute(makeRequest(method, path, headers, body))
        r.use { withContext(Dispatchers.IO) { HttpResponse(it.code, headersOf(it), it.body?.bytes() ?: ByteArray(0)) } }
    }

    override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> {
        enter()
        val r = execute(makeRequest(method, path, headers, body))
        val chunks = Channel<ByteArray>(Channel.UNLIMITED)
        val reader = Thread {
            try {
                r.body?.byteStream()?.use { s ->
                    val buf = ByteArray(4096)
                    while (true) {
                        val n = s.read(buf)
                        if (n < 0) break
                        chunks.trySend(buf.copyOf(n))
                    }
                }
                chunks.close()
            } catch (e: Throwable) {
                chunks.close(e)
            } finally {
                r.close()
            }
        }
        reader.isDaemon = true
        reader.start()
        return RelayResponseHead(r.code, headersOf(r)) to TunnelBody(chunks) { runCatching { r.close() } }
    }

    override suspend fun socket(path: String): BackendSocket {
        enter()
        val wsBase = when {
            base.startsWith("https") -> "wss" + base.removePrefix("https")
            base.startsWith("http") -> "ws" + base.removePrefix("http")
            else -> base
        }
        return DirectSocket(socketClient, wsBase + path)
    }

    override suspend fun shutdown() {
        closed = true
        client.dispatcher.cancelAll()
        socketClient.dispatcher.cancelAll()
    }
}

class DirectSocket(client: OkHttpClient, url: String) : BackendSocket {
    private val channel = Channel<SocketMessage>(Channel.UNLIMITED)
    override val messages: ReceiveChannel<SocketMessage> get() = channel
    private val ws: WebSocket = client.newWebSocket(Request.Builder().url(url).build(), object : WebSocketListener() {
        override fun onMessage(webSocket: WebSocket, text: String) {
            channel.trySend(SocketMessage.Text(text))
        }

        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
            channel.trySend(SocketMessage.Data(bytes.toByteArray()))
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(1000, null)
            channel.close()
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            channel.close()
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            channel.close()
        }
    })

    override suspend fun send(text: String) {
        if (!ws.send(text)) throw IOException("socket closed")
    }

    override suspend fun close() {
        ws.close(1000, null)
        channel.close()
    }
}

// MARK: - Relay

class RelayBackend(origin: URI, code: String) : Backend {
    val tunnel = RelayTunnel(origin, code)
    val host: String = origin.host ?: origin.toString()
    override val displayName: String get() = host
    override val isEncrypted: Boolean get() = true

    @Volatile private var closed = false
    private val etagCache = RelayETagCache()

    private fun enter() {
        if (closed) throw BackendShutDown()
    }

    override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
        enter()
        val upper = method.uppercase()
        val hasCallerConditional = headers.keys.any {
            it.equals("if-none-match", ignoreCase = true) ||
                it.equals("range", ignoreCase = true) ||
                it.equals("authorization", ignoreCase = true)
        }
        val useETag = upper == "GET" && path != "/__alma_lan__" && !hasCallerConditional
        val cached = if (useETag) etagCache.get(path) else null
        val reqHeaders = buildMap {
            putAll(headers)
            put(GZIP_HEADER, "1")
            if (useETag) {
                put(ETAG_HEADER, "1")
                if (cached != null) put("If-None-Match", cached.etag)
            }
        }
        val response = OwnTraffic.on {
            deliverAcrossDrops(
                keyed = headers.containsKey(Idempotency.HEADER),
                windowMs = RESEND_WINDOW_MS,
                alive = { !closed },
                safe = upper == "GET" || upper == "HEAD",
                connect = { tunnel.connect() },
            ) {
                val (head, stream) = tunnel.request(method, path, reqHeaders, body)
                unpacked(HttpResponse(head.status, head.headers, stream.readAll()))
            }
        }
        if (useETag && response.status == 304 && cached != null) {
            val merged = cached.headers.toMutableMap()
            val etKey = response.headers.keys.firstOrNull { it.equals("etag", ignoreCase = true) }
            val et = etKey?.let { response.headers[it] }
            if (!et.isNullOrEmpty()) merged["etag"] = et
            return HttpResponse(200, merged, cached.body)
        }
        if (useETag && response.status == 200 && !response.interrupted) {
            val et = response.headers.entries.firstOrNull { it.key.equals("etag", ignoreCase = true) }?.value
            val ct = response.headers.entries.firstOrNull { it.key.equals("content-type", ignoreCase = true) }?.value?.lowercase().orEmpty()
            val cc = response.headers.entries.firstOrNull { it.key.equals("cache-control", ignoreCase = true) }?.value?.lowercase().orEmpty()
            if (!et.isNullOrEmpty() && !ct.contains("text/event-stream") && !cc.contains("no-store")) {
                etagCache.put(path, et, response.headers, response.body)
            }
        }
        return response
    }

    companion object {
        /** How long a request cut off by a dropped link keeps trying for a new one. */
        const val RESEND_WINDOW_MS = 30_000L

        /** Asks the computer to gzip a whole JSON or text answer: nothing in
         *  the tunnel is compressed otherwise, and a Herdr chat page is half a
         *  megabyte of JSON that gzip makes a fifth of (Discord: Sloan). An
         *  older Alma ignores it and answers as before. */
        const val GZIP_HEADER = "x-alma-gzip"
        const val ETAG_HEADER = "x-alma-etag"

        /** The answer as the server wrote it: a gzipped body unpacked, its
         *  encoding and length dropped from the headers. */
        fun unpacked(r: HttpResponse): HttpResponse {
            val key = r.headers.keys.firstOrNull { it.equals("content-encoding", ignoreCase = true) } ?: return r
            if (!r.headers[key].equals("gzip", ignoreCase = true)) return r
            val body = java.util.zip.GZIPInputStream(r.body.inputStream()).use { it.readBytes() }
            val headers = r.headers.filterKeys { !it.equals("content-encoding", ignoreCase = true) && !it.equals("content-length", ignoreCase = true) }
            return HttpResponse(r.status, headers, body, r.interrupted)
        }
    }

    override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> {
        enter()
        return tunnel.request(method, path, headers, body)
    }

    override suspend fun socket(path: String): BackendSocket {
        enter()
        return TunnelBackendSocket(tunnel.openSocket(path))
    }

    /** For good: the tunnel refuses to dial again (see BackendShutDown). */
    override suspend fun shutdown() {
        closed = true
        tunnel.close()
    }
}

private class TunnelBackendSocket(private val s: TunneledSocket) : BackendSocket {
    override val messages: ReceiveChannel<SocketMessage> get() = s.messages
    override suspend fun send(text: String) = s.send(text)
    override suspend fun close() = s.close(1000, "")
}

private class RelayETagCache(
    private val maxEntries: Int = 64,
    private val maxBytes: Int = 16 * 1024 * 1024,
    private val maxEntryBytes: Int = 2 * 1024 * 1024,
) {
    class Entry(val etag: String, val headers: Map<String, String>, val body: ByteArray)

    private val lock = Any()
    private val map = LinkedHashMap<String, Entry>(16, 0.75f, true)
    private var totalBytes = 0

    fun get(key: String): Entry? = synchronized(lock) { map[key] }

    fun put(key: String, etag: String, headers: Map<String, String>, body: ByteArray) {
        if (etag.isEmpty() || body.size > maxEntryBytes) return
        val copy = Entry(etag, HashMap(headers), body)
        synchronized(lock) {
            map.remove(key)?.let { totalBytes -= it.body.size }
            map[key] = copy
            totalBytes += body.size
            val it = map.entries.iterator()
            while ((map.size > maxEntries || totalBytes > maxBytes) && it.hasNext()) {
                val eldest = it.next()
                totalBytes -= eldest.value.body.size
                it.remove()
            }
        }
    }
}

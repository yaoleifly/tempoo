package me.yetone.alma.relay

import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import java.time.Instant
import java.util.UUID

/**
 * Why a tunnel went away. Logged with every teardown and reported to the
 * Mac (its mobile-relay.log) over the next link, so "the relay keeps
 * dropping" can be told apart: the relay or the Mac closed it, the phone
 * changed networks, the heartbeat found it dead, ... Port of
 * LinkDropJournal.swift.
 */
enum class LinkDropCause(val wire: String) {
    /** The far end closed the socket with a close frame (code in the detail). */
    ServerClosed("server-closed"),
    /** The socket died without a close frame on the same network. */
    SocketError("socket-error"),
    NetworkChange("network-change"),
    RouteSwitch("route-switch"),
    /** Two heartbeat pings in a row went unanswered. */
    Heartbeat("heartbeat"),
    ResumeCheck("resume-check"),
    Stalled("stalled"),
    Handshake("handshake"),
    DialFailed("dial-failed"),
    Client("client"),
    /** The socket died while the app was backgrounded/dozing: not a road outage. */
    Suspended("suspended");

    /** Not an outage: nothing to look into. */
    val expected: Boolean get() = this == RouteSwitch || this == Client

    companion object {
        fun of(wire: String?): LinkDropCause? = entries.firstOrNull { it.wire == wire }

        /**
         * A socket that ended on its own. 1006 (and Java-WebSocket's
         * negative codes) mean no close frame came: the path went away.
         */
        fun ofClosedSocket(code: Int, reason: String, networkMoved: Boolean, backgrounded: Boolean = false): Pair<LinkDropCause, String> {
            if (code > 0 && code != 1006 && code != 1005) {
                val r = reason.trim()
                return ServerClosed to (if (r.isEmpty()) "close $code" else "close $code $r")
            }
            val detail = reason.trim().ifEmpty { "closed ($code)" }
            if (networkMoved) return NetworkChange to detail
            return (if (backgrounded) Suspended else SocketError) to detail
        }
    }
}

data class LinkDrop(
    val at: Long,
    val cause: LinkDropCause,
    val detail: String,
    /** relay, direct, or none (a dial that never got a link). */
    val route: String,
    /** Seconds the link had been up. */
    val lived: Double?,
    val network: String,
    val id: String = UUID.randomUUID().toString(),
) {
    fun json(): JsonValue = JsonValue.of(
        "at" to Instant.ofEpochMilli(at).toString(),
        "cause" to cause.wire,
        "detail" to detail,
        "route" to route,
        "network" to network,
        "lived" to lived?.let { Math.round(it * 10) / 10.0 },
    )

    internal fun stored(): JsonValue = JsonValue.of(
        "id" to id, "at" to at, "cause" to cause.wire, "detail" to detail, "route" to route, "lived" to lived, "network" to network,
    )

    internal companion object {
        fun fromStored(v: JsonValue): LinkDrop? {
            val cause = LinkDropCause.of(v["cause"]?.string) ?: return null
            return LinkDrop(
                at = v["at"]?.long ?: return null,
                cause = cause,
                detail = v["detail"]?.string.orEmpty(),
                route = v["route"]?.string ?: "none",
                lived = v["lived"]?.double,
                network = v["network"]?.string.orEmpty(),
                id = v["id"]?.string ?: UUID.randomUUID().toString(),
            )
        }
    }
}

/** The drops not yet reported to the Mac, kept across launches. */
class LinkDropJournal(private val persist: Boolean = true) {
    private val all = mutableListOf<LinkDrop>()
    val drops: List<LinkDrop> get() = all.toList()

    init {
        if (persist) runCatching {
            Defaults.json(KEY)?.array?.mapNotNull { LinkDrop.fromStored(it) }?.let { all.addAll(it) }
        }
    }

    fun record(drop: LinkDrop) {
        if (drop.cause.expected) return
        all.add(drop)
        while (all.size > LIMIT) all.removeAt(0)
        save()
    }

    /** The Mac has these. */
    fun reported(ids: Set<String>) {
        all.removeAll { it.id in ids }
        save()
    }

    fun body(device: String): ByteArray =
        JsonValue.of("device" to device, "drops" to all.map { it.json() }).encoded()

    private fun save() {
        if (persist) runCatching { Defaults.setJson(KEY, JsonValue.wrap(all.map { it.stored() })) }
    }

    companion object {
        const val LIMIT = 40
        const val PATH = "/api/mobile-relay/link-drops"
        private const val KEY = "relay.linkDrops"
    }
}

/**
 * Whether the app is currently in the background and how many times it has
 * been there. Port of `AppPresence` in `LinkDropJournal.swift`.
 */
object AppPresence {
    data class Stamp(val backgroundings: Int, val inBackground: Boolean)

    private val lock = Any()
    private var count = 0
    private var bg = false
    private var leftAt = 0L
    private var away = 0L

    /** How long the app was away the last time it came back (ms). */
    val lastAway: Long get() = synchronized(lock) { away }
    val backgroundings: Int get() = synchronized(lock) { count }
    val inBackground: Boolean get() = synchronized(lock) { bg }

    fun capture(): Stamp = synchronized(lock) { Stamp(count, bg) }

    fun wasBackgrounded(since: Stamp): Boolean =
        synchronized(lock) { bg || since.inBackground || count != since.backgroundings }

    fun wentToBackground() {
        synchronized(lock) {
            if (!bg) {
                bg = true
                count += 1
                leftAt = System.currentTimeMillis()
            }
        }
    }

    fun becameActive() {
        synchronized(lock) {
            // The wall clock: the others stop while the phone sleeps.
            if (bg) away = (System.currentTimeMillis() - leftAt).coerceAtLeast(0)
            bg = false
        }
    }
}

// The E2E tunnel: one WebSocket to the relay, a three-message handshake,
// then AEAD-sealed JSON frames that multiplex HTTP requests and WebSockets
// to the Mac's local Alma server. Port of Relay/RelayTunnel.swift. On the
// Mac's own network the same WebSocket goes straight to the Mac instead (see
// LanDirect.kt); everything above the dial is unchanged.
//
// Actor confinement: every mutable field below is touched only on `actor`, a
// one-at-a-time view of Dispatchers.Default. Suspension points inside it
// interleave like Swift actor reentrancy, which the epoch checks guard.

package me.yetone.alma.relay

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.TimeoutCancellationException
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Log
import java.net.URI
import java.util.UUID

sealed class TunnelState {
    data object Idle : TunnelState()
    data object Connecting : TunnelState()
    data object Ready : TunnelState()
    data class Closed(val reason: String) : TunnelState()
}

class RelayResponseHead(val status: Int, val headers: Map<String, String>)

sealed class SocketMessage {
    class Text(val text: String) : SocketMessage()
    class Data(val data: ByteArray) : SocketMessage()
}

/** A WebSocket carried inside the tunnel. */
class TunneledSocket internal constructor(val id: String, private val tunnel: RelayTunnel) {
    private val channel = Channel<SocketMessage>(Channel.UNLIMITED)
    val messages: ReceiveChannel<SocketMessage> get() = channel

    suspend fun send(text: String) = tunnel.sendWsText(id, text)
    suspend fun send(data: ByteArray) = tunnel.sendWsBinary(id, data)
    suspend fun close(code: Int = 1000, reason: String = "") {
        runCatching { tunnel.sendFrame(JsonValue.of("t" to "wclose", "id" to id, "code" to code, "reason" to reason)) }
        tunnel.forgetSocket(id)
        channel.close()
    }

    internal fun deliver(m: SocketMessage) {
        channel.trySend(m)
    }

    internal fun finish() {
        channel.close()
    }
}

/** A response body streaming in from the Mac. Cancel it to tell the Mac to stop. */
class TunnelBody internal constructor(val chunks: ReceiveChannel<ByteArray>, private val onCancel: () -> Unit) {
    /** The whole body, or the caller's cancellation: a read cut short by a
     *  newer load never passes for a complete body, and the Mac is told to
     *  stop sending the rest (iOS RelayBackend.readBody). */
    suspend fun readAll(): ByteArray {
        val out = java.io.ByteArrayOutputStream()
        try {
            for (c in chunks) out.write(c)
            kotlin.coroutines.coroutineContext.ensureActive()
        } catch (e: CancellationException) {
            cancel()
            throw e
        }
        return out.toByteArray()
    }

    fun cancel() = onCancel()
}

/**
 * Response body bytes taken in but not yet acknowledged to the Mac (the
 * response window, `rw: 1`). The Mac keeps at most 256 KB unacknowledged
 * over every response together; acknowledging in 64 KB steps keeps it
 * sending, and what is left at the end of a response goes out with it.
 * Bytes of a response nobody waits for any more count all the same, or the
 * Mac's window would shrink by every cancelled request.
 */
class ResponseAcks {
    var pending = 0
        private set

    /** `n` more body bytes arrived: the count to acknowledge now, if any. */
    fun received(n: Int): Int? {
        pending += n
        return if (pending >= STEP) flush() else null
    }

    /** A response ended: whatever is left. */
    fun flush(): Int? {
        if (pending <= 0) return null
        val n = pending
        pending = 0
        return n
    }

    companion object {
        const val STEP = 64 * 1024
    }
}

/** What an unanswered heartbeat ping means (see [RelayTunnel.missedPong]). */
enum class MissedPong { Closed, Busy, AskAgain }

@OptIn(ExperimentalCoroutinesApi::class)
class RelayTunnel(private val origin: URI, private val code: String) {
    private val actor = Dispatchers.Default.limitedParallelism(1)
    private val scope = CoroutineScope(SupervisorJob() + actor)

    private var link: TunnelLink? = null
    private var receiveLoop: Job? = null
    private var heartbeat: Job? = null
    /** The dials in progress (the connect races two), cancelled by a teardown. */
    private val dialing = mutableSetOf<Job>()
    /** A relay dial begun on resume beside a link that hadn't answered yet
     *  (see [ResumeRace]); when that link fails, the next connect takes it. */
    private var resumeDial: Deferred<Link>? = null
    private var epoch = 0
    private var lastBulkSend: Long? = null
    private var lastProgress = now()
    /** Links that went away, not yet reported to the Mac (LinkDropJournal). */
    private val drops = LinkDropJournal()
    private var reportingDrops = false

    var state: TunnelState = TunnelState.Idle
        private set
    private val readyWaiters = mutableListOf<CompletableDeferred<Unit>>()
    private val stateObservers = mutableMapOf<UUID, (TunnelState) -> Unit>()

    var route: TunnelRoute? = null
        private set
    /** Which direct road (null on the relay or while not ready). */
    var road: DirectRoad? = null
        private set
    private val routeObservers = mutableMapOf<UUID, (TunnelRoute?, DirectRoad?) -> Unit>()
    private val network by lazy { NetworkWatch() }
    private var watchingNetwork = false
    private var lastNetwork: NetworkSnapshot? = null
    private val lanFailures = mutableMapOf<String, Long>()
    /** Network key → the relay's last handshake round trip there (ms) and when. */
    private val relayRtts = mutableMapOf<String, Pair<Long, Long>>()
    /** Network key → when its tailnet road was last found slower than the relay. */
    private val tailnetSlow = mutableMapOf<String, Long>()
    /** Network key → the tailnet's failures there (see [TailnetBench]). */
    private val tailnetBench = mutableMapOf<String, TailnetBench>()
    private val preferenceListener: () -> Unit = { scope.launch { routePreferenceChanged() } }
    /** The ready link runs across the internet (the Mac's tailnet or public address). */
    private var onTailnet = false
    /** ...and to its tailnet proper: the road "Skip Tailscale" turns off. */
    private var onTailscale = false
    /** The ready link is a WebRTC data channel ([RtcLink]). */
    private var onRtc = false
    /** Network key → when a WebRTC hole failed there, or was slower than the relay. */
    private val rtcFailures = mutableMapOf<String, Long>()
    /** When the Mac last said it takes no WebRTC offer (an older Alma, or it's off). */
    private var rtcRefusedAt: Long? = null
    /** The network the ready direct link is bound to (null when unbound over a hotspot). */
    private var directNetwork: android.net.Network? = null
    private var directHotspotSubnets: List<Ipv4Subnet> = emptyList()
    private var directRtts = listOf<Long>()
    private var relayCheck: Job? = null
    /** When the current link was installed; null while there is none. */
    private var installedAt: Long? = null
    private var installPresence: AppPresence.Stamp = AppPresence.capture()
    private var lanUpgrade: Job? = null
    private var tryingDirect = false
    /** The epoch whose dial is on the relay (see [dropRelayDialIfMacNearby]). */
    private var relayDialEpoch: Int? = null
    /** Which of the relay's addresses the next relay handshake dials (see [relayAddress]). */
    private val relayAddressTurn = java.util.concurrent.atomic.AtomicInteger()
    /** The Mac proved this code was replaced: every dial from now on is pointless. */
    @Volatile var pairingReplaced = false
        private set
    val routeSwitch = RouteSwitchMarker()
    val isSwitchingRoute: Boolean get() = routeSwitch.active

    private var sendStream: AeadStream? = null
    private var recvStream: AeadStream? = null
    /** The Mac paces response bodies by our acknowledgements (`rw: 1`). */
    private var responseWindow = false
    /** The Mac agreed to strict order (`so: 1`): frames must arrive numbered
     *  with none missing, and its `sync` gets our `synced`. */
    private var strictOrder = false
    /** Frames the replay window dropped on this tunnel (logged at 1, 2, 4…). */
    private var replayedFrames = 0
    /** The Mac agreed to binary inner frames (`bin: 1`): payloads go raw after
     *  the 5-byte binary header instead of Base64URL-inside-JSON. */
    private var binaryFrames = false
    /** The Mac accepts streamed request bodies (`sb: 1`): bodies above
     *  [STREAM_BODY_THRESHOLD] travel as `hbody` chunks paced by `hack`. */
    private var streamedBodies = false
    /** The Mac agreed to raw-deflate compressed binary `wmsg` text frames (`gz: 1`). */
    private var compressFrames = false
    private var responseAcks = ResponseAcks()
    /** Closed for good (its backend was shut down on a computer switch):
     *  work that still holds this tunnel must not dial the old computer again. */
    private var shutDown = false

    private var counter = 0
    private val httpCalls = mutableMapOf<String, HttpCall>()
    private val sockets = mutableMapOf<String, TunneledSocket>()
    private val pendingOpens = mutableMapOf<String, CompletableDeferred<Unit>>()
    /** Streamed uploads in flight: request id → body bytes the Mac has acknowledged. */
    private val uploads = mutableMapOf<String, Int>()
    /** An upload waiting for room in its window. */
    private val uploadWaiters = mutableMapOf<String, CompletableDeferred<Unit>>()
    /** Old links kept open briefly on route switch so in-flight HTTP responses drain without dropping. */
    private val retiredLinks = mutableSetOf<RetiredLink>()
    private var probing = false

    /** `wrote`: the `hreq` frame went to the socket, so the Mac may have it. */
    private class HttpCall(var head: CompletableDeferred<RelayResponseHead>?, val body: Channel<ByteArray>, var wrote: Boolean = false)

    private class RetiredLink(
        val ws: TunnelLink,
        val send: AeadStream,
        val recv: AeadStream,
        val responseWindow: Boolean,
        val strictOrder: Boolean,
        val responseAcks: ResponseAcks,
        val calls: MutableMap<String, HttpCall>,
        var job: Job? = null,
    ) {
        fun closeAll(reason: String) {
            job?.cancel()
            job = null
            ws.cancel()
            for (call in calls.values) {
                val err = RelayError.Closed(reason)
                call.head?.completeExceptionally(err)
                call.body.close(err)
            }
            calls.clear()
        }
    }

    companion object {
        const val HEARTBEAT_INTERVAL = 20_000L
        const val PONG_TIMEOUT = 10_000L
        /** The second ping a missed pong gets before the tunnel is given up. */
        const val PONG_RETRY_TIMEOUT = 8_000L
        /** How long a socket found closed by the heartbeat waits for the
         *  receive loop to report the close itself. */
        const val CLOSED_REPORT_WAIT = 1_500L

        /** Whether a direct link bound to [bound] outlives a network change
         *  to [network] (with [vpn] the default VPN): only when its network
         *  is still the one the phone reaches the Mac on. [remoteRoad]: the
         *  link runs to a tailnet or public address, reachable on cellular too,
         *  so off Wi-Fi it survives as long as its network stays the default. */
        fun directSurvives(bound: Any?, network: Any?, vpn: Any?, local: Boolean, remoteRoad: Boolean = false): Boolean =
            bound != null && (if (local) bound == network || bound == vpn else remoteRoad && bound == network)

        /** What an unanswered heartbeat ping means. A closed socket is a
         *  close, not an unresponsive link; frames that arrived since the
         *  ping (any data from the computer) prove the link alive. */
        fun missedPong(closed: Boolean, busy: Boolean): MissedPong = when {
            closed -> MissedPong.Closed
            busy -> MissedPong.Busy
            else -> MissedPong.AskAgain
        }

        const val SEND_GRACE = 120_000L
        const val BULK_FRAME_BYTES = 64 * 1024
        const val HEAD_TIMEOUT = 45_000L
        const val SLOW_UPLINK_BYTES_PER_SECOND = 16 * 1024
        fun headTimeout(bodyBytes: Int): Long = HEAD_TIMEOUT + (bodyBytes / SLOW_UPLINK_BYTES_PER_SECOND) * 1000L
        const val STALL_PROBE_AFTER = 10_000L
        const val PROBE_TIMEOUT = 8_000L
        /** Densest at first: a Mac whose relay link dropped is back in
         *  about 2.5 s, and a phone that waited 1 + 2 s found it only at 3 s. */
        val DIAL_RETRY_DELAYS = longArrayOf(500, 700, 1_000, 1_000, 2_000, 3_000)
        const val RELAY_HANDSHAKE_TIMEOUT = 20_000L
        /** A relay handshake still pending after this gets a second
         *  connection alongside it, then a third, and the first to finish
         *  wins. On cellular (worse through a proxy app) one stalled flow
         *  otherwise held the first connect for the whole
         *  [RELAY_HANDSHAKE_TIMEOUT]. */
        const val RELAY_HEDGE_DELAY = 2_000L
        const val RELAY_DIAL_ATTEMPTS = 3
        /** While waiting to switch off a busy relay, if zero frames arrive for
         *  this long and no upload is draining, treat the relay as stalled and
         *  switch immediately (mirrors iOS stalledRelaySwitchAfter). */
        const val STALLED_RELAY_SWITCH_AFTER = 6_000L
        /** How far past its own timeout a dial may run before it is settled
         *  without the handshake (see HedgedDial.kt). */
        const val DIAL_DEADLINE_SLACK = 2_000L
        const val LAN_PROBE_TIMEOUT = 700L
        const val LAN_HANDSHAKE_TIMEOUT = 3_000L
        /** Through a VPN on cellular the Mac sits a mobile round trip or two
         *  away (Surge's Ponte goes through a server), so wait longer there. */
        const val TUNNEL_PROBE_TIMEOUT = 1_500L
        const val TUNNEL_HANDSHAKE_TIMEOUT = 6_000L
        fun probeTimeout(net: NetworkSnapshot): Long = if (net.tunnelOnly) TUNNEL_PROBE_TIMEOUT else LAN_PROBE_TIMEOUT
        /** A tailnet handshake crosses the internet (often an ocean, or a
         *  DERP relay) even from Wi-Fi, so it gets the tunnel's longer wait. */
        fun handshakeTimeout(net: NetworkSnapshot, tailnet: Boolean = false): Long =
            if (tailnet || net.tunnelOnly) TUNNEL_HANDSHAKE_TIMEOUT else LAN_HANDSHAKE_TIMEOUT
        const val LAN_UPGRADE_INTERVAL = 60_000L
        /** The first looks for the Mac nearby come sooner than the interval. */
        val LAN_UPGRADE_DELAYS = listOf(10_000L, 20_000L, 30_000L)
        /** How long a switch waits for a moment with nothing in flight. */
        const val LAN_SWITCH_WAIT = 15_000L
        const val LAN_FAILURE_MEMORY = 180_000L
        /** A tailnet road found slower than the relay is left out of the
         *  direct checks on that network for this long. */
        const val TAILNET_SLOW_MEMORY = 300_000L
        /** How long a network where the hole couldn't be punched is left
         *  alone: its NATs rarely change, and each try costs a few STUN packets. */
        const val RTC_FAILURE_MEMORY = 600_000L
        /** A Mac that refused the offer is asked again after this (it may update). */
        const val RTC_REFUSED_MEMORY = 1_800_000L
        /** Gathering on both sides (up to 6 s each), the offer through the relay and the ICE checks. */
        const val RTC_DIAL_TIMEOUT = 20_000L
        const val RTC_HANDSHAKE_TIMEOUT = 8_000L
        /** Off: never punch a hole (tests). */
        @Volatile var rtcEnabled = true
        /** How long a direct link gets to answer a ping when the app comes back. */
        const val DIRECT_RESUME_PING_TIMEOUT = 1_500L
        /** Frames this far apart are still one answer coming in ([stillBusy]). */
        const val STILL_COMING = 1_000L
        /** A relay round trip older than this no longer speaks for the relay. */
        const val RELAY_RTT_MAX_AGE = 900_000L
        /** On the tailnet road, when to time the relay against it. */
        val RELAY_CHECK_DELAYS = listOf(15_000L)
        const val RELAY_CHECK_INTERVAL = 300_000L
        /**
         * A direct link that dies this soon after its handshake counts as a
         * direct failure too. The handshake alone proves little: when the LAN
         * socket dropped right after it (a firewall or access point killing
         * the flow, a responder erroring on the first frame), the phone
         * redialed direct, handshook again and dropped again, forever, and
         * never fell back to a relay that would have worked.
         */
        const val DIRECT_FLAP_WINDOW = 30_000L

        /** Whether a failure of the ready tunnel marks this network's direct road as failed. */
        fun directLinkFlapped(route: TunnelRoute?, installedAt: Long?, now: Long): Boolean =
            route == TunnelRoute.Direct && installedAt != null && now - installedAt < DIRECT_FLAP_WINDOW
        /** Coming back to the app, whether to look for the Mac on the LAN
         *  to replace the dial in flight: only while this connect's own
         *  relay dial is still pending and direct is allowed. */
        fun shouldProbeForPendingRelayDial(state: TunnelState, relayDialEpoch: Int?, epoch: Int, tryingDirect: Boolean, shutDown: Boolean, allowsDirect: Boolean): Boolean =
            state == TunnelState.Connecting && relayDialEpoch == epoch && !tryingDirect && !shutDown && allowsDirect

        /** The address a relay handshake dials: each one takes the next of
         *  the relay's addresses, so a retry or the hedged second attempt
         *  doesn't go back to the one that just stalled. */
        fun <T> pickRelayAddress(addresses: List<T>, turn: Int): T? =
            if (addresses.isEmpty()) null else addresses[Math.floorMod(turn, addresses.size)]

        const val ROUTE_SWITCH_WINDOW = 8_000L
        const val ROUTE_SWITCH_REASON = "Switching connection route"
        /** Why a "Tailscale only" connect found no road. */
        const val TAILNET_ONLY_FAILURE = "Tailscale / VPN only: the computer didn't answer on its Tailscale or VPN address. Check that the VPN is on, on the phone and on the computer."
        /** Max time a retired link stays alive to finish draining in-flight HTTP calls on route switch. */
        const val RETIRED_DRAIN_TIMEOUT = 30_000L
        /** Request bodies strictly larger than this stream as `hbody` chunks when `sb: 1` is negotiated. */
        const val STREAM_BODY_THRESHOLD = 256 * 1024
        const val BODY_CHUNK_BYTES = 64 * 1024
        const val BODY_WINDOW_BYTES = 1024 * 1024

        // Suspension

        /** Android freezes a cached app's process. A timer that spans the
         *  freeze wakes already expired, and a timeout fired that way
         *  condemned a path the app never got to watch: a ping sent just
         *  before the lock, or a request in flight, "timed out" the instant
         *  the phone was unlocked and tore down a tunnel that may well have
         *  been fine. A wait that comes back this much later than asked was
         *  frozen, and only counts what it asked. */
        const val FROZEN_SLACK = 2_000L

        /** Sleep until `ms` of the app's own running time has passed. */
        suspend fun sleepAwake(ms: Long) {
            var left = ms
            while (left > 0 && kotlin.coroutines.coroutineContext.isActive) {
                val step = minOf(5_000L, left)
                val started = now()
                delay(step)
                left -= awakeTime(step, now() - started)
            }
        }

        /** The part of a `step`-long wait that the app was running for. */
        fun awakeTime(step: Long, took: Long): Long = if (took > step + FROZEN_SLACK) step else took

        fun dialFailureReason(status: Int?, error: Throwable, signInExpired: Boolean = false): String = when {
            signInExpired -> me.yetone.alma.settings.RelaySignIn.EXPIRED_REASON
            status == 502 || status == 503 -> "Your computer isn't connected to the relay right now. Make sure it's awake with Alma running, then try again."
            status == null -> "Couldn't reach the relay: ${error.message?.takeIf { it.isNotBlank() } ?: WsLink.describe(error)}"
            else -> "The relay refused the connection (HTTP $status)."
        }

        private fun now() = System.nanoTime() / 1_000_000

        /** Handshake `hi` field that offers / accepts the response window:
         *  we acknowledge the `hchunk` bytes we take in with `hrack {n}`, and
         *  the Mac keeps only a window of response body unacknowledged. */
        const val RESPONSE_WINDOW_FIELD = "rw"
        /** Handshake `hi` field that offers / accepts strict order: sealed
         *  frames must arrive numbered 0, 1, 2… with none missing. The Mac
         *  then keeps our tunnel across a drop of its own relay link
         *  (alma-relay 1.5.0 resume) and sends `sync`, which we answer with
         *  `synced`; a frame lost meanwhile fails the tunnel. */
        const val STRICT_ORDER_FIELD = "so"
    }

    // MARK: State

    suspend fun observeState(handler: (TunnelState) -> Unit): UUID = withContext(actor) {
        val id = UUID.randomUUID()
        stateObservers[id] = handler
        handler(state)
        id
    }

    suspend fun removeObserver(id: UUID) = withContext(actor) { stateObservers.remove(id); Unit }

    /** [handler] gets the route now and on every change, with which direct road when it is direct. */
    suspend fun observeRoute(handler: (TunnelRoute?, DirectRoad?) -> Unit): UUID = withContext(actor) {
        val id = UUID.randomUUID()
        routeObservers[id] = handler
        handler(route, road)
        id
    }

    suspend fun removeRouteObserver(id: UUID) = withContext(actor) { routeObservers.remove(id); Unit }

    suspend fun currentState(): TunnelState = withContext(actor) { state }

    private fun setState(s: TunnelState) {
        Log.relay.info("tunnel state ${describe(s)} (epoch $epoch)")
        state = s
        stateObservers.values.toList().forEach { it(s) }
        if (s is TunnelState.Ready) {
            val waiters = readyWaiters.toList()
            readyWaiters.clear()
            waiters.forEach { it.complete(Unit) }
        }
    }

    private fun describe(s: TunnelState) = when (s) {
        TunnelState.Idle -> "idle"
        TunnelState.Connecting -> "connecting"
        TunnelState.Ready -> "ready"
        is TunnelState.Closed -> "closed(\"${s.reason}\")"
    }

    private fun setRoute(r: TunnelRoute?, d: DirectRoad? = null) {
        val road = if (r == TunnelRoute.Direct) d else null
        if (route == r && this.road == road) return
        route = r
        this.road = road
        routeObservers.values.toList().forEach { it(r, road) }
    }

    // MARK: Connect

    suspend fun connect(): Unit = withContext(actor) {
        when (state) {
            TunnelState.Ready -> return@withContext
            TunnelState.Connecting -> return@withContext waitReady()
            else -> Unit
        }
        if (pairingReplaced) throw RelayError.PairingReplaced()
        if (shutDown) throw RelayError.Closed("Client disconnected")
        epoch += 1
        val myEpoch = epoch
        setState(TunnelState.Connecting)
        // The dial is the tunnel's, not the caller's: a screen or request
        // that started it and then went away used to cancel it in a few ms,
        // and with no teardown to settle it the tunnel sat in Connecting
        // with every later request waiting behind it (Discord: Kano).
        val dial = scope.async { dialTunnel(myEpoch) }
        try {
            dial.await()
        } catch (e: CancellationException) {
            if (dial.isCancelled && epoch == myEpoch && state == TunnelState.Connecting) {
                fail("Encrypted relay connection was interrupted", LinkDropCause.DialFailed, "relay dial cancelled")
            }
            throw e
        } catch (e: Throwable) {
            // Anything else the dial threw past its own handling (installing
            // the link, a store it reads) left no teardown behind it either:
            // without one the tunnel sat in Connecting and every later
            // connect, request and socket waited on it until the process died.
            if (epoch == myEpoch && state == TunnelState.Connecting) {
                fail("Encrypted relay connection failed", LinkDropCause.DialFailed, "dial threw ${e.javaClass.simpleName}: ${e.message}")
            }
            throw e
        }
    }

    private suspend fun dialTunnel(myEpoch: Int) {
        watchNetwork()
        val started = now()
        val net = network.refresh() ?: network.current(300)
        val plan = directPlan(net)
        // "Tailscale only": the relay is never dialed, so a tailnet that
        // doesn't answer ends the connect with that reason.
        val useRelay = RoutePreference.current.allowsRelay
        Log.relay.info("tunnel dialing (epoch $myEpoch) on ${net ?: "no network"}: ${plan.note}")
        if (!useRelay && plan.direct == null) {
            Log.relay.info("connect (epoch $myEpoch): no road — ${plan.note}")
            if (epoch != myEpoch) throw RelayError.Closed("Client disconnected")
            throw relayFailed(RelayDialFailure.Down(TAILNET_ONLY_FAILURE))
        }

        // The relay and the direct road are dialed at once and the first
        // link to finish its handshake is used; the other dial is cancelled.
        // (They used to run in turn: every connect paid for the direct try
        // first, and after the Mac restarted the phone sat on it while the
        // relay was the road that would answer.)
        // No direct dial in the race: the first time the relay fails, the
        // direct road is tried after all ([RelayFallback]).
        val fallback = if (plan.direct == null && useRelay) fallbackPlan(net) else null
        val relayDown = CompletableDeferred<Unit>()
        val log = mutableListOf<String>()
        val results = Channel<RaceResult>(3)
        var winner: Link? = null
        var relayFailure: Throwable? = null
        coroutineScope {
            val jobs = mutableListOf<Job>()
            val direct = plan.direct
            if (direct != null && net != null) jobs += launch { results.send(RaceResult.Direct(dialDirect(myEpoch, net, direct))) }
            if (fallback != null && net != null) jobs += launch {
                relayDown.await()
                results.send(RaceResult.Fallback(dialFallback(myEpoch, net, fallback)))
            }
            if (useRelay) jobs += launch {
                results.send(
                    try {
                        RaceResult.Relay(dialRelay(myEpoch) { relayDown.complete(Unit) }, null)
                    } catch (e: RelayDialFailure) {
                        RaceResult.Relay(null, e)
                    },
                )
            }
            var open = jobs.size
            while (winner == null && open > 0) {
                val r = results.receive()
                open -= 1
                val took = now() - started
                when (r) {
                    is RaceResult.Direct -> if (r.link != null) {
                        log += "direct ${r.link.reach?.host ?: "?"} ok in ${took}ms"
                        winner = r.link
                    } else log += "direct failed in ${took}ms"
                    is RaceResult.Fallback -> if (r.link != null) {
                        log += "direct fallback ${r.link.reach?.host ?: "?"} ok in ${took}ms"
                        winner = r.link
                    } else log += "direct fallback failed in ${took}ms"
                    is RaceResult.Relay -> if (r.link != null) {
                        log += "relay ok in ${took}ms"
                        winner = r.link
                    } else {
                        relayFailure = r.failure
                        if (fallback != null && net != null) {
                            // Only a relay that is down sends the connect to the
                            // fallback; a replaced pairing or a teardown ends it.
                            if (relayDown.isCompleted && r.failure is RelayDialFailure.Down) log += "relay failed in ${took}ms, direct fallback still dialing"
                            else {
                                log += "relay failed in ${took}ms"
                                if (!relayDown.isCompleted) open -= 1 else open = 0
                            }
                        } else log += "relay failed in ${took}ms"
                    }
                }
            }
            jobs.forEach { it.cancel() }
            jobs.joinAll()
            // The loser may have finished in the same instant: close it.
            while (true) {
                val late = results.tryReceive().getOrNull() ?: break
                when (late) {
                    is RaceResult.Direct -> late.link?.let { it.ws.cancel(); log += "direct also ok (closed)" }
                    is RaceResult.Fallback -> late.link?.let { it.ws.cancel(); log += "direct fallback also ok (closed)" }
                    is RaceResult.Relay -> late.link?.let { it.ws.cancel(); log += "relay also ok (closed)" }
                }
            }
        }
        val l = winner
        if (l == null) {
            Log.relay.info("connect (epoch $myEpoch): no road after ${now() - started}ms — ${log.joinToString(", ")}")
            if (epoch != myEpoch) throw RelayError.Closed("Client disconnected")
            throw relayFailed(relayFailure ?: if (!useRelay) RelayDialFailure.Down(TAILNET_ONLY_FAILURE) else null)
        }
        if (epoch != myEpoch) {
            l.ws.cancel()
            throw RelayError.Closed("Client disconnected")
        }
        Log.relay.info("connect (epoch $myEpoch): ${l.route.name.lowercase()} in ${now() - started}ms — ${log.joinToString(", ")}")
        install(l)
    }

    private sealed class RaceResult {
        class Direct(val link: Link?) : RaceResult()
        /** The direct road tried after the relay failed (no direct dial raced it). */
        class Fallback(val link: Link?) : RaceResult()
        class Relay(val link: Link?, val failure: Throwable?) : RaceResult()
    }

    /** Whether this connect races a direct dial, and why (for the log). */
    private class DirectPlan(val direct: Dial?, val note: String) {
        class Dial(val candidates: LanCandidates, val remembered: LanProbe.Reach?)
    }

    /** The direct road is left out of the race off Wi-Fi/Ethernet (a VPN on
     *  cellular checks direct only after the relay is up), without cached
     *  candidates, where it failed a moment ago, and on a network where the
     *  relay was the road last time ([RouteMemory]); `tryDirect` still looks
     *  for the Mac once the relay is ready. */
    private fun directPlan(net: NetworkSnapshot?): DirectPlan {
        if (!RoutePreference.current.allowsDirect) return DirectPlan(null, "relay only (set in Settings)")
        if (RoutePreference.current == RoutePreference.TailnetOnly) {
            // Let the probe decide reachability, even on a network that
            // routes the tailnet without an Android VPN.
            val candidates = directCandidates()
                ?: return DirectPlan(null, "Tailscale only (set in Settings), but the Mac's Tailscale addresses aren't known yet")
            if (net?.remoteNetwork == null) return DirectPlan(null, "Tailscale only (set in Settings), offline")
            return DirectPlan(DirectPlan.Dial(candidates, null), "Tailscale only (set in Settings): ${candidates.tailnet.joinToString(", ")}:${candidates.port}")
        }
        val candidates = directCandidates() ?: return DirectPlan(null, "relay (no LAN addresses from the Mac yet; direct is checked once ready)")
        if (net == null || !net.local) {
            val remote = candidates.remote
            val note = if (remote.isEmpty()) "" else "; checking ${remote.joinToString(", ")} once ready"
            return DirectPlan(null, "relay (not on Wi-Fi/Ethernet or a VPN$note)")
        }
        lanFailures[net.key]?.let { failed ->
            if (now() - failed < LAN_FAILURE_MEMORY) return DirectPlan(null, "relay (direct failed on this network ${now() - failed}ms ago)")
        }
        // A VPN on cellular rarely reaches the Mac, and a proxy app answers
        // TCP for any address, so a direct try there could hold a connect
        // for seconds. The relay first; `tryDirect` moves over once ready.
        if (net.tunnelOnly) return DirectPlan(null, "relay first (VPN on cellular; direct is checked once ready)")
        val effectiveCandidates = if (net.hotspotOnly) {
            val matched = net.hotspotCandidates(candidates)
            if (matched.isEmpty()) {
                return DirectPlan(null, "relay (hotspot active, no Mac address on hotspot subnet yet; direct is checked once ready)")
            }
            candidates.copy(hosts = matched)
        } else candidates
        val last = RouteMemory.last(code, net.key)
        if (last != null && last.route == TunnelRoute.Relay) {
            return DirectPlan(null, "relay (the road last time on this network, ${last.age}; direct is checked once ready)")
        }
        val remembered = last?.takeIf { it.host != null && it.host in effectiveCandidates.allHosts }?.let { m ->
            val host = m.host!!
            val remote = m.tailnet || host in effectiveCandidates.publicHosts
            if (!remote && !m.viaVpn && net.hotspot && net.matchesHotspot(host)) {
                LanProbe.Reach(host, null, tailnet = false, address = m.address)
            } else {
                val road = when {
                    remote -> net.remoteNetwork
                    m.viaVpn -> net.vpn
                    else -> net.network
                }
                road?.let { LanProbe.Reach(host, it, tailnet = remote, address = m.address) }
            }
        }
        val order = remembered?.let { "direct via ${it.host} (last time on this network)" }
            ?: "direct probe ${effectiveCandidates.allHosts.joinToString(", ")}:${effectiveCandidates.port}"
        return DirectPlan(DirectPlan.Dial(effectiveCandidates, remembered), "racing $order against the relay")
    }

    /** The Mac's last candidates, less the tailnet when Settings skips it
     *  (its public addresses stay: they are not Tailscale's). */
    private fun directCandidates(): LanCandidates? {
        val c = LanCandidateStore.load(code) ?: return null
        val pref = RoutePreference.current
        if (pref == RoutePreference.TailnetOnly) return c.tailnetAlone()
        return if (pref.allowsTailnet) c else c.withoutTailnet()
    }

    /** Why the relay dial gave up, settled by [connect] once the direct
     *  road has had its say too. */
    private sealed class RelayDialFailure(message: String) : Exception(message) {
        class InvalidPairing : RelayDialFailure("invalid pairing")
        class Replaced : RelayDialFailure("pairing replaced")
        class Down(val reason: String) : RelayDialFailure(reason)
        class Cancelled : RelayDialFailure("cancelled")
    }

    /** Both roads failed: the relay's failure is the one the app hears. */
    private fun relayFailed(failure: Throwable?): Throwable = when (failure) {
        is RelayDialFailure.InvalidPairing -> {
            fail("Invalid pairing", LinkDropCause.Handshake)
            RelayError.InvalidPairing()
        }
        is RelayDialFailure.Replaced -> {
            pairingReplaced = true
            val replaced = RelayError.PairingReplaced()
            fail(replaced.message ?: "pairing replaced", LinkDropCause.Handshake, "pairing replaced")
            replaced
        }
        is RelayDialFailure.Down -> {
            // Both roads are down, so a direct failure remembered from
            // before (often the Mac restarting) proves nothing any more.
            // Kept, it left the direct road out of the next connects while
            // the Mac sat on the same Wi-Fi (iOS 9eb085184).
            lanFailures.clear()
            fail(failure.reason, LinkDropCause.DialFailed)
            RelayError.Closed(failure.reason)
        }
        else -> {
            // Called only while this connect's epoch stands, so no teardown
            // settled the waiters: settle them, or Connecting stays for good.
            if (state == TunnelState.Connecting) fail("Encrypted relay connection was interrupted", LinkDropCause.DialFailed, "relay dial ended without a result")
            RelayError.Closed("Client disconnected")
        }
    }

    private val relayURL: URI?
        get() = try {
            val token = RelayCrypto.routingToken(code)
            val scheme = if (origin.scheme == "http") "ws" else "wss"
            me.yetone.alma.pairing.relayClientUri(origin, scheme, "/c/$token/__alma_e2e__")
        } catch (_: Throwable) {
            null
        }

    /** Set by tests in place of the relay's own answer. */
    internal var askSignIn: (suspend () -> Boolean)? = null

    private suspend fun signInExpiredAtRelay(): Boolean =
        me.yetone.alma.pairing.PairingPresenceProbe.signInExpired(origin, code)

    /** [onFailure] hears every failed attempt, the first one before any retry. */
    private suspend fun dialRelay(myEpoch: Int, onFailure: () -> Unit = {}): Link {
        val url = relayURL ?: throw RelayDialFailure.InvalidPairing()
        relayDialEpoch = myEpoch
        var attempt = 0
        while (true) {
            try {
                val started = now()
                // The round trip a slow relay shows up in (Discord: starryard:
                // behind a Cloudflare proxy, every chat opened slowly).
                val begun = resumeDial?.takeIf { it.isActive || ResumeRace.up(it) != null }
                resumeDial = null
                val link = if (begun != null) awaitDial(begun) else dial(url, TunnelRoute.Relay, RELAY_HANDSHAKE_TIMEOUT, null)
                return link.also {
                    Log.relay.info("route: relay ${url.host}${if (url.port > 0) ":${url.port}" else ""} in ${now() - started}ms (rtt ${it.rttMs}ms)")
                }
            } catch (e: DialError.Unreachable) {
                if (epoch != myEpoch || !currentCoroutineContext().isActive) throw RelayDialFailure.Cancelled()
                onFailure()
                if (attempt < DIAL_RETRY_DELAYS.size) {
                    Log.relay.info("tunnel dial failed (status ${e.status ?: "none"}): ${e.cause?.message}; retrying")
                    try {
                        delay(DIAL_RETRY_DELAYS[attempt])
                    } catch (_: CancellationException) {
                        throw RelayDialFailure.Cancelled()
                    }
                    attempt += 1
                    if (epoch != myEpoch) throw RelayDialFailure.Cancelled()
                    continue
                }
                // The socket keeps nothing of a refusal but its status: the
                // relay is asked over plain HTTPS whether the computer's
                // sign-in is why it isn't there.
                val expired = e.status == 502 && (askSignIn ?: { signInExpiredAtRelay() })()
                if (epoch != myEpoch) throw RelayDialFailure.Cancelled()
                throw RelayDialFailure.Down(dialFailureReason(e.status, e.cause ?: e, expired))
            } catch (e: DialError.Replaced) {
                if (epoch != myEpoch) throw RelayDialFailure.Cancelled()
                throw RelayDialFailure.Replaced()
            } catch (e: DialError.Failed) {
                if (epoch != myEpoch) throw RelayDialFailure.Cancelled()
                onFailure()
                throw RelayDialFailure.Down(e.message ?: "Relay tunnel closed")
            } catch (e: Throwable) {
                // Cancelled: by a teardown, or the direct road won the race.
                throw RelayDialFailure.Cancelled()
            }
        }
    }

    /** The direct side of the connect's race, or null to leave it to the
     *  relay. Never throws: anything wrong here just means "not now". The
     *  address that worked last time on this network is dialed at once,
     *  without probing the others first. */
    private suspend fun dialDirect(myEpoch: Int, net: NetworkSnapshot, plan: DirectPlan.Dial): Link? {
        val candidates = plan.candidates
        val started = now()
        val dialPresence = AppPresence.capture()
        val reach = plan.remembered?.takeUnless { it.tailnet && tailnetLeftOut(net) } ?: run {
            if (plan.remembered != null) return null
            val why = mutableListOf<String>()
            val found = LanProbe.reach(candidates, net, probeTimeout(net), lanOnly = tailnetLeftOut(net), failures = why)
            if (found == null) {
                if (!currentCoroutineContext().isActive) return null
                val suspended = AppPresence.wasBackgrounded(dialPresence)
                Log.relay.info("route: Mac not reachable on the LAN, port ${candidates.port}, on $net, probed in ${now() - started}ms${if (suspended) " (suspended)" else ""}: ${why.joinToString("; ")}")
                if (!suspended) noteLanFailure(net)
                return null
            }
            found
        }
        val host = reach.host
        if (epoch != myEpoch || !currentCoroutineContext().isActive) return null
        val url = candidates.url(reach.dialHost) ?: return null
        return try {
            val l = dial(url, TunnelRoute.Direct, handshakeTimeout(net, reach.tailnet), net.copy(network = reach.network)).also { it.tailnet = reach.tailnet; it.reach = reach }
            lanFailures.remove(net.key)
            if (reach.tailnet && RoutePreference.current.allowsRelay && !RouteChoice.preferTailnet(l.rttMs, relayRtt(net))) {
                Log.relay.info("route: relay (${candidates.roadLabel(host)} $host answers in ${l.rttMs}ms, the relay in ${relayRtt(net)}ms)")
                tailnetSlow[net.key] = now()
                l.ws.cancel()
                return null
            }
            Log.relay.info("route: direct via $host${if (reach.address != null) " (${reach.address})" else ""}:${candidates.port}${if (net.besideDefault) " on the Wi-Fi beside cellular" else ""} in ${now() - started}ms (rtt ${l.rttMs}ms${if (reach.tailnet) ", ${candidates.roadLabel(host)}" else ""})")
            l
        } catch (e: Throwable) {
            if (epoch != myEpoch || e is CancellationException || !currentCoroutineContext().isActive) return null
            val suspended = AppPresence.wasBackgrounded(dialPresence)
            Log.relay.info("route: direct handshake with $host failed after ${now() - started}ms${if (suspended) " (suspended)" else ""}: ${describeError(e)}")
            if (!suspended) {
                if (plan.remembered != null) RouteMemory.forget(code, net.key)
                noteLanFailure(net)
                if (reach.tailnet) benchTailnet(net, null)
            }
            null
        }
    }

    /** What the relay failing on this connect falls back to, if anything. */
    private fun fallbackPlan(net: NetworkSnapshot?): RelayFallback.Plan? {
        val pref = RoutePreference.current
        return RelayFallback.plan(net, LanCandidateStore.load(code), pref.allowsDirect, pref.allowsTailnet)
    }

    /** The direct road tried because the relay failed on a connect that
     *  raced none ([fallbackPlan]). Null when the Mac doesn't answer there either. */
    private suspend fun dialFallback(myEpoch: Int, net: NetworkSnapshot, plan: RelayFallback.Plan): Link? {
        val started = now()
        val candidates = plan.candidates
        if (epoch != myEpoch || !currentCoroutineContext().isActive) return null
        Log.relay.info("route: the relay failed; trying direct (${candidates.allHosts.joinToString(", ")}:${candidates.port}) on $net")
        val why = mutableListOf<String>()
        val reach = LanProbe.reach(candidates, net, probeTimeout(net), lanOnly = plan.lanOnly, failures = why)
        if (reach == null) {
            if (currentCoroutineContext().isActive) Log.relay.info("route: no direct answer either, probed in ${now() - started}ms: ${why.joinToString("; ")}")
            return null
        }
        val host = reach.host
        if (epoch != myEpoch || !currentCoroutineContext().isActive) return null
        val url = candidates.url(reach.dialHost) ?: return null
        return try {
            val l = dial(url, TunnelRoute.Direct, handshakeTimeout(net, reach.tailnet), net.copy(network = reach.network)).also { it.tailnet = reach.tailnet; it.reach = reach }
            lanFailures.remove(net.key)
            // The relay is down: a tailnet slower than it is still the faster road.
            if (reach.tailnet) tailnetSlow.remove(net.key)
            Log.relay.info("route: direct via $host:${candidates.port} after the relay failed, in ${now() - started}ms (rtt ${l.rttMs}ms${if (reach.tailnet) ", ${candidates.roadLabel(host)}" else ""})")
            l
        } catch (e: Throwable) {
            if (epoch != myEpoch || e is CancellationException || !currentCoroutineContext().isActive) return null
            Log.relay.info("route: direct handshake with $host after the relay failed: ${describeError(e)}")
            null
        }
    }

    private fun noteLanFailure(net: NetworkSnapshot) {
        lanFailures[net.key] = now()
    }

    /** The relay's round trip on this network, while it is recent enough to count. */
    private fun relayRtt(net: NetworkSnapshot): Long? =
        relayRtts[net.key]?.takeIf { now() - it.second < RELAY_RTT_MAX_AGE }?.first

    /** The tailnet is left out of the direct checks on this network: turned
     *  off in Settings, slower than the relay a moment ago, or benched after
     *  failing ([TailnetBench]). */
    private fun tailnetLeftOut(net: NetworkSnapshot): Boolean {
        // "Tailscale only" has no other road to leave it out for.
        if (RoutePreference.current == RoutePreference.TailnetOnly) return false
        if (tailnetBench[net.key]?.benched(now()) == true) return true
        return tailnetSlow[net.key]?.let { now() - it < TAILNET_SLOW_MEMORY } ?: false
    }

    /** A tailnet road failed here: leave it out for a while, longer each
     *  time in a row. Without this a phone whose tailnet reached the Mac only
     *  through a far DERP server fell back to the relay, then switched to the
     *  tailnet again at the next direct check, and failed again. */
    private fun benchTailnet(net: NetworkSnapshot, lived: Long?) {
        val bench = tailnetBench.getOrPut(net.key) { TailnetBench() }
        bench.strike(now(), lived)
        Log.relay.info("route: tailnet failed on this network (${bench.strikes} in a row); left out for ${((bench.until ?: now()) - now()) / 1000}s")
    }

    private suspend fun waitReady() {
        when (val s = state) {
            TunnelState.Ready -> return
            is TunnelState.Closed -> throw RelayError.Closed(s.reason)
            else -> Unit
        }
        val d = CompletableDeferred<Unit>()
        readyWaiters.add(d)
        try {
            d.await()
        } finally {
            readyWaiters.remove(d)
        }
    }

    /** Closes the tunnel for good: later requests fail instead of dialing again. */
    suspend fun close() = withContext(actor) {
        shutDown = true
        RoutePreference.removeListener(preferenceListener)
        retiredLinks.toList().forEach { it.closeAll("Client disconnected") }
        retiredLinks.clear()
        teardown("Client disconnected", LinkDropCause.Client)
        // Its two ConnectivityManager callbacks stayed registered after every
        // computer switch, forget and closed peer tunnel; Android allows an
        // app about a hundred, and past that a new tunnel's watch registers
        // nothing and never sees the network (no direct road at all).
        if (watchingNetwork) network.close()
    }

    /**
     * One handshake through the relay, only to learn whether the Mac has
     * replaced this code (it answers a retired code with a signed
     * pairing-replaced). Anything else, a working handshake included, is
     * false; the link is dropped either way and nothing is installed.
     */
    suspend fun probeReplaced(): Boolean = withContext(actor) {
        if (pairingReplaced) return@withContext true
        if (shutDown) return@withContext false
        val url = relayURL ?: return@withContext false
        try {
            dial(url, TunnelRoute.Relay, RELAY_HANDSHAKE_TIMEOUT, null).ws.cancel()
            false
        } catch (e: DialError.Replaced) {
            pairingReplaced = true
            true
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            false
        }
    }

    /** `unresponsive`: the link stopped answering while the app watched it
     *  (heartbeat, stalled request), not just a socket found dead on resume. */
    private fun fail(reason: String, cause: LinkDropCause, detail: String? = null, unresponsive: Boolean = false) {
        Log.relay.error("tunnel failed [${cause.wire}]: ${detail ?: reason}")
        val since = installedAt
        val net = network.current
        val frozen = cause == LinkDropCause.Suspended || cause == LinkDropCause.ResumeCheck
        val flapped = !frozen && directLinkFlapped(route, since, now())
        if (since != null && net != null && flapped) {
            Log.relay.info("route: direct link died ${now() - since}ms after its handshake; relay on this network for now")
            noteLanFailure(net)
            RouteMemory.forget(code, net.key)
        }
        if (route == TunnelRoute.Direct && onTailnet && (flapped || unresponsive) && !routeSwitch.active && since != null && net != null) {
            benchTailnet(net, now() - since)
        }
        if (route == TunnelRoute.Direct && onRtc && (flapped || unresponsive) && !routeSwitch.active && net != null) {
            Log.relay.info("route: WebRTC hole failed on this network; left out for ${RTC_FAILURE_MEMORY / 1000}s")
            rtcFailures[net.key] = now()
        }
        // A new relay link already on its way serves the connect that follows:
        // what it has waited so far isn't waited again.
        val begun = resumeDial.takeIf { state == TunnelState.Ready }
        if (begun != null) resumeDial = null
        teardown(reason, cause, detail)
        if (begun != null) {
            resumeDial = begun
            scope.launch { runCatching { connect() } }
        }
    }

    /** `cause` says why, for the log and the Mac (see [LinkDropCause]). */
    private fun teardown(reason: String, cause: LinkDropCause, detail: String? = null) {
        val lived = installedAt?.let { now() - it }
        val dropped = LinkDrop(
            at = System.currentTimeMillis(),
            cause = cause,
            detail = detail ?: reason,
            route = route?.name?.lowercase() ?: "none",
            lived = lived?.let { it / 1000.0 },
            network = (network.current ?: lastNetwork)?.toString() ?: "unknown",
        )
        if (lived != null || cause == LinkDropCause.DialFailed || cause == LinkDropCause.Handshake) drops.record(dropped)
        epoch += 1
        dialing.toList().forEach { it.cancel() }; dialing.clear()
        dropResumeDial()
        receiveLoop?.cancel(); receiveLoop = null
        heartbeat?.cancel(); heartbeat = null
        lanUpgrade?.cancel(); lanUpgrade = null
        relayCheck?.cancel(); relayCheck = null
        onTailnet = false
        onTailscale = false
        onRtc = false
        directNetwork = null
        directHotspotSubnets = emptyList()
        directRtts = emptyList()
        link?.cancel(); link = null
        sendStream = null
        recvStream = null
        responseWindow = false
        strictOrder = false
        binaryFrames = false
        streamedBodies = false
        compressFrames = false
        responseAcks = ResponseAcks()
        uploads.clear()
        val pendingUploads = uploadWaiters.values.toList()
        uploadWaiters.clear()
        pendingUploads.forEach { it.complete(Unit) }
        val waiters = readyWaiters.toList()
        readyWaiters.clear()
        waiters.forEach { it.completeExceptionally(RelayError.Closed(reason)) }
        val wrote = httpCalls.values.count { it.wrote }
        Log.relay.info("tunnel teardown [${cause.wire}] ${dropped.route}, up ${lived?.let { "${it}ms" } ?: "-"}: ${detail ?: reason}; dropping ${httpCalls.size} requests ($wrote already sent, ${httpCalls.size - wrote} not yet), ${pendingOpens.size} pending opens, ${sockets.size} sockets")
        // One whose frame never went out is Unsent (safe to send again); one
        // that did may have reached the Mac, and only a keyed caller may
        // send it again (RelayBackend.deliver).
        for (call in httpCalls.values) {
            val error = if (call.wrote) RelayError.Closed(reason) else RelayError.Unsent(reason)
            call.head?.completeExceptionally(error)
            call.body.close(error)
        }
        httpCalls.clear()
        pendingOpens.values.forEach { it.completeExceptionally(RelayError.Closed(reason)) }
        pendingOpens.clear()
        sockets.values.forEach { it.finish() }
        sockets.clear()
        installedAt = null
        setRoute(null)
        setState(TunnelState.Closed(reason))
    }

    /**
     * Make-before-break route switch: detaches the current socket and any
     * already-sent HTTP calls into a short-lived [RetiredLink] collector (up to
     * [RETIRED_DRAIN_TIMEOUT]) so the new link installs immediately with zero
     * wait and in-flight HTTP responses finish without dropping. WebSockets and
     * unsent requests close immediately so they reopen on the faster road.
     */
    private fun retireCurrentLink(reason: String, cause: LinkDropCause) {
        val oldWs = link
        val oldSend = sendStream
        val oldRecv = recvStream
        val draining = mutableMapOf<String, HttpCall>()
        for ((id, call) in httpCalls) {
            if (call.wrote) draining[id] = call
            else {
                val err = RelayError.Unsent(reason)
                call.head?.completeExceptionally(err)
                call.body.close(err)
            }
        }
        if (oldWs == null || oldSend == null || oldRecv == null || draining.isEmpty()) {
            teardown(reason, cause)
            return
        }
        val lived = installedAt?.let { now() - it }
        val dropped = LinkDrop(
            at = System.currentTimeMillis(),
            cause = cause,
            detail = "$reason (draining ${draining.size} request(s))",
            route = route?.name?.lowercase() ?: "none",
            lived = lived?.let { it / 1000.0 },
            network = (network.current ?: lastNetwork)?.toString() ?: "unknown",
        )
        if (lived != null) drops.record(dropped)
        epoch += 1
        dialing.toList().forEach { it.cancel() }; dialing.clear()
        dropResumeDial()
        receiveLoop?.cancel(); receiveLoop = null
        heartbeat?.cancel(); heartbeat = null
        lanUpgrade?.cancel(); lanUpgrade = null
        relayCheck?.cancel(); relayCheck = null
        onTailnet = false
        onTailscale = false
        onRtc = false
        directNetwork = null
        directHotspotSubnets = emptyList()
        directRtts = emptyList()
        val retired = RetiredLink(oldWs, oldSend, oldRecv, responseWindow, strictOrder, responseAcks, draining)
        link = null
        sendStream = null
        recvStream = null
        responseWindow = false
        strictOrder = false
        binaryFrames = false
        streamedBodies = false
        compressFrames = false
        responseAcks = ResponseAcks()
        uploads.clear()
        val pendingUploads = uploadWaiters.values.toList()
        uploadWaiters.clear()
        pendingUploads.forEach { it.complete(Unit) }
        val waiters = readyWaiters.toList()
        readyWaiters.clear()
        waiters.forEach { it.completeExceptionally(RelayError.Closed(reason)) }
        httpCalls.clear()
        Log.relay.info("tunnel retire [${cause.wire}] ${dropped.route}, up ${lived?.let { "${it}ms" } ?: "-"}: draining ${draining.size} request(s), closing ${pendingOpens.size} pending opens, ${sockets.size} sockets")
        pendingOpens.values.forEach { it.completeExceptionally(RelayError.Closed(reason)) }
        pendingOpens.clear()
        sockets.values.forEach { it.finish() }
        sockets.clear()
        installedAt = null
        setRoute(null)
        setState(TunnelState.Closed(reason))

        retiredLinks.add(retired)
        val timeoutJob = scope.launch {
            sleepAwake(RETIRED_DRAIN_TIMEOUT)
            if (retiredLinks.remove(retired)) {
                Log.relay.info("retired link drain timed out with ${retired.calls.size} request(s) left")
                retired.closeAll(reason)
            }
        }
        retired.job = scope.launch {
            try {
                for (m in retired.ws.incoming) {
                    if (m is WsIn.Closed) break
                    if (m !is WsIn.Binary) continue
                    val plaintext = try {
                        if (retired.strictOrder) retired.recv.openInOrder(m.data) else retired.recv.open(m.data)
                    } catch (_: Throwable) {
                        break
                    } ?: continue
                    val decoded = try { InnerFrame.decode(plaintext) } catch (_: Throwable) { break } ?: continue
                    val frame = decoded.header
                    val t = frame["t"]?.string ?: continue
                    if (t == "sync") {
                        runCatching { retired.ws.sendBinary(retired.send.seal(JsonValue.of("t" to "synced").encoded())) }
                        continue
                    }
                    val idv = frame["id"] ?: continue
                    val id = idv.string ?: idv.long?.toString() ?: continue
                    when (t) {
                        "hres" -> {
                            val call = retired.calls[id] ?: continue
                            val status = frame["status"]?.int ?: 200
                            val headers = frame["headers"]?.obj?.entries?.associate { (k, v) -> k.lowercase() to (v.string ?: v.text) } ?: emptyMap()
                            call.head?.complete(RelayResponseHead(status, headers))
                            call.head = null
                        }
                        "hchunk" -> {
                            val bytes = decoded.bytes ?: frame["b"]?.string?.let { Base64URL.decode(it) } ?: continue
                            if (retired.responseWindow) {
                                retired.responseAcks.received(bytes.size)?.let { n ->
                                    runCatching { retired.ws.sendBinary(retired.send.seal(JsonValue.of("t" to "hrack", "n" to n).encoded())) }
                                }
                            }
                            retired.calls[id]?.body?.trySend(bytes)
                        }
                        "hend" -> {
                            if (retired.responseWindow) {
                                retired.responseAcks.flush()?.let { n ->
                                    runCatching { retired.ws.sendBinary(retired.send.seal(JsonValue.of("t" to "hrack", "n" to n).encoded())) }
                                }
                            }
                            val call = retired.calls.remove(id)
                            call?.head?.completeExceptionally(RelayError.Upstream("Upstream ended before response head"))
                            call?.body?.close()
                            if (retired.calls.isEmpty()) break
                        }
                        "herr" -> {
                            if (retired.responseWindow) {
                                retired.responseAcks.flush()?.let { n ->
                                    runCatching { retired.ws.sendBinary(retired.send.seal(JsonValue.of("t" to "hrack", "n" to n).encoded())) }
                                }
                            }
                            val call = retired.calls.remove(id)
                            val msg = frame["message"]?.string ?: "Upstream error"
                            call?.head?.completeExceptionally(RelayError.Upstream(msg))
                            call?.body?.close(RelayError.Upstream(msg))
                            if (retired.calls.isEmpty()) break
                        }
                    }
                }
            } finally {
                timeoutJob.cancel()
                retiredLinks.remove(retired)
                retired.ws.cancel()
                for (call in retired.calls.values) {
                    val err = RelayError.Closed(reason)
                    call.head?.completeExceptionally(err)
                    call.body.close(err)
                }
                retired.calls.clear()
            }
        }
    }

    // MARK: Dial

    /** `rttMs`: from sending our hello to the Mac's, one round trip to the Mac. */
    private class Link(
        val ws: TunnelLink,
        val route: TunnelRoute,
        val send: AeadStream,
        val recv: AeadStream,
        val responseWindow: Boolean,
        val strictOrder: Boolean,
        val binaryFrames: Boolean,
        val streamedBodies: Boolean,
        val compressFrames: Boolean,
        val rttMs: Long,
    ) {
        /** Dialled to the Mac's tailnet address. */
        var tailnet = false
        /** The network a direct link's socket is bound to. */
        var network: android.net.Network? = null
        /** Where a direct link was dialled (for [RouteMemory]). */
        var reach: LanProbe.Reach? = null
        /** Over a WebRTC data channel ([RtcLink]), a hole punched through both NATs. */
        var rtc = false
    }

    private sealed class DialError(message: String, cause: Throwable? = null) : Exception(message, cause) {
        class Unreachable(val status: Int?, cause: Throwable) : DialError("unreachable", cause)
        class Failed(message: String) : DialError(message)
        /** The Mac proved it replaced this pairing code. */
        class Replaced : DialError("pairing replaced")
    }

    private fun describeError(e: Throwable): String = when (e) {
        is DialError.Unreachable -> "unreachable (status ${e.status ?: "none"}): ${e.cause?.message}"
        is DialError.Failed -> e.message ?: "failed"
        else -> e.message?.takeIf { it.isNotBlank() } ?: WsLink.describe(e)
    }

    /** Open `url` and run the handshake over it, relay or direct alike.
     *  Cancelled by a teardown while in flight. Settles by `timeoutMs` (plus
     *  [DIAL_DEADLINE_SLACK]) whatever the socket does, and on the relay a
     *  second and a third attempt join, [RELAY_HEDGE_DELAY] apart (see
     *  HedgedDial.kt). */
    private suspend fun dial(url: URI, route: TunnelRoute, timeoutMs: Long, net: NetworkSnapshot?): Link =
        awaitDial(startDial(url, route, timeoutMs, net))

    private fun startDial(url: URI, route: TunnelRoute, timeoutMs: Long, net: NetworkSnapshot?): Deferred<Link> {
        val attempts = if (route == TunnelRoute.Relay) RELAY_DIAL_ATTEMPTS else 1
        return scope.async(Dispatchers.IO) {
            try {
                HedgedDial.run(
                    attempts = attempts,
                    staggerMs = RELAY_HEDGE_DELAY,
                    deadlineMs = timeoutMs + DIAL_DEADLINE_SLACK,
                    discard = { it.ws.cancel() },
                    onLaunch = { n -> if (n > 0) Log.relay.info("${route.name.lowercase()} handshake slow; trying another connection alongside") },
                ) { handshake(url, route, timeoutMs, net) }
            } catch (e: HedgedDial.Timeout) {
                throw DialError.Failed(if (route == TunnelRoute.Relay) "Encrypted relay connection timed out" else "Direct connection timed out")
            }
        }
    }

    private suspend fun awaitDial(attempt: Deferred<Link>): Link {
        dialing.add(attempt)
        try {
            return attempt.await()
        } catch (e: CancellationException) {
            // The connect's race cancels the losing road's dial.
            attempt.cancel()
            throw e
        } finally {
            dialing.remove(attempt)
        }
    }

    private suspend fun handshake(url: URI, route: TunnelRoute, timeoutMs: Long, net: NetworkSnapshot?): Link {
        // Bind a direct socket to the same network that answered the probe.
        val address = if (route == TunnelRoute.Relay) relayAddress(url) else null
        val ws = WsLink(url, if (route == TunnelRoute.Direct) net?.network?.socketFactory else null, address)
        return handshake(ws, route, timeoutMs, net) {
            ws.connect()
            try {
                ws.opened.await()
            } catch (e: WsLink.DialFailure) {
                throw DialError.Unreachable(e.status, e)
            }
        }
    }

    /** The E2E handshake over a link [start] opens (or that is open). */
    private suspend fun handshake(ws: TunnelLink, route: TunnelRoute, timeoutMs: Long, net: NetworkSnapshot?, start: suspend () -> Unit): Link {
        val closed = if (route == TunnelRoute.Relay) "Relay tunnel closed" else "Direct connection closed"
        try {
            return withTimeout(timeoutMs) {
                start()
                val kp = RelayCrypto.generateKeyPair()
                val myPub = RelayCrypto.rawPublicKey(kp)
                val myNonce = RelayCrypto.randomNonce16()
                // `rw`: offer the response window; `so`: strict order; `bin`: binary inner frames; `sb`: streamed request bodies.
                val hi = JsonValue.of(
                    "t" to "hi",
                    "epk" to Base64URL.encode(myPub),
                    "n" to Base64URL.encode(myNonce),
                    RESPONSE_WINDOW_FIELD to 1,
                    STRICT_ORDER_FIELD to 1,
                    InnerFrame.BINARY_FIELD to 1,
                    InnerFrame.STREAMED_BODIES_FIELD to 1,
                    InnerFrame.COMPRESS_FIELD to 1,
                )
                if (!ws.sendText(hi.text)) throw DialError.Unreachable(null, Exception("send failed"))
                val helloSent = now()
                while (true) {
                    val m = ws.incoming.receiveCatching().getOrNull() ?: run {
                        Log.relay.error("tunnel receive failed during handshake")
                        throw DialError.Failed(closed)
                    }
                    if (m is WsIn.Closed) {
                        Log.relay.error("tunnel receive failed during handshake: ${m.reason}")
                        throw DialError.Failed(closed)
                    }
                    val text = (m as? WsIn.Text)?.text ?: continue
                    val obj = JsonValue.parse(text) ?: continue
                    when (obj["t"]?.string) {
                        "hi" -> {
                            val rtt = now() - helloSent
                            val epk = obj["epk"]?.string?.let { Base64URL.decode(it) }
                            val n = obj["n"]?.string?.let { Base64URL.decode(it) }
                            val cr = obj["cr"]?.string?.let { Base64URL.decode(it) }
                            if (epk == null || n == null || cr == null) throw DialError.Failed("Malformed handshake")
                            val k = try {
                                RelayCrypto.deriveSessionKeys(kp, epk, code, myPub, epk, myNonce, n)
                            } catch (e: Throwable) {
                                throw DialError.Failed("Handshake failed: ${e.message}")
                            }
                            if (!RelayCrypto.timingSafeEqual(cr, k.confirmResponder)) {
                                ws.sendText(JsonValue.of("t" to "err", "message" to "auth-failed").text)
                                throw DialError.Failed("Handshake authentication failed (wrong code or man-in-the-middle)")
                            }
                            if (!ws.sendText(JsonValue.of("t" to "ok", "ci" to Base64URL.encode(k.confirmInitiator)).text)) {
                                throw DialError.Failed(closed)
                            }
                            // An older Mac ignores the offer and doesn't echo it: no window.
                            val windowed = obj[RESPONSE_WINDOW_FIELD]?.int == 1
                            val strict = obj[STRICT_ORDER_FIELD]?.int == 1
                            val binary = obj[InnerFrame.BINARY_FIELD]?.int == 1
                            val streamed = obj[InnerFrame.STREAMED_BODIES_FIELD]?.int == 1
                            val compress = binary && obj[InnerFrame.COMPRESS_FIELD]?.int == 1
                            return@withTimeout Link(ws, route, AeadStream(k.c2s), AeadStream(k.s2c), windowed, strict, binary, streamed, compress, rtt).also {
                                if (route == TunnelRoute.Direct) it.network = net?.network
                            }
                        }
                        "err" -> {
                            if (RelayCrypto.isPairingReplaced(obj, code, myNonce)) throw DialError.Replaced()
                            throw DialError.Failed("Peer rejected handshake: ${obj["message"]?.string ?: "unknown"}")
                        }
                        else -> continue
                    }
                }
                @Suppress("UNREACHABLE_CODE")
                throw IllegalStateException()
            }
        } catch (e: TimeoutCancellationException) {
            ws.cancel()
            throw DialError.Failed(if (route == TunnelRoute.Relay) "Encrypted relay connection timed out" else "Direct connection timed out")
        } catch (e: Throwable) {
            ws.cancel()
            throw e
        }
    }

    /**
     * One of the relay's addresses, a different one each handshake. The
     * socket library dials only the first address the resolver gives, and
     * Android keeps that order for the record's lifetime, so with one of the
     * relay's addresses unreachable from this network (a carrier dropping
     * one edge IP) every dial, retry and hedge went to it, for as long as
     * the cached record lived, relaunches included. iOS and OkHttp move on
     * to the next address. Null leaves the lookup to the library.
     */
    private suspend fun relayAddress(url: URI): java.net.InetAddress? {
        val host = url.host ?: return null
        val all = try {
            kotlinx.coroutines.runInterruptible(Dispatchers.IO) { java.net.InetAddress.getAllByName(host).toList() }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            // The socket library looks the name up again by itself; this
            // says the phone's own lookup failed, and why (Discord: starryard).
            Log.relay.info("relay lookup of $host failed: ${WsLink.describe(e)}")
            return null
        }
        if (all.isEmpty()) Log.relay.info("relay lookup of $host returned no address")
        val picked = pickRelayAddress(all, relayAddressTurn.getAndIncrement())
        if (all.size > 1) Log.relay.debug("relay handshake via ${picked?.hostAddress} (${all.size} addresses)")
        return picked
    }

    private fun install(l: Link) {
        val myEpoch = epoch
        dropResumeDial()
        link = l.ws
        sendStream = l.send
        recvStream = l.recv
        responseWindow = l.responseWindow
        strictOrder = l.strictOrder
        replayedFrames = 0
        binaryFrames = l.binaryFrames
        streamedBodies = l.streamedBodies
        compressFrames = l.compressFrames
        responseAcks = ResponseAcks()
        lastProgress = now()
        installedAt = now()
        onTailnet = l.route == TunnelRoute.Direct && l.tailnet
        onTailscale = onTailnet && l.reach?.host?.let { h -> LanCandidateStore.load(code)?.tailnet?.contains(h) } != false
        directNetwork = if (l.route == TunnelRoute.Direct) l.network else null
        directHotspotSubnets = if (l.route == TunnelRoute.Direct && l.network == null && !l.tailnet && !l.rtc) network.current?.hotspotSubnets ?: emptyList() else emptyList()
        directRtts = if (l.route == TunnelRoute.Direct) listOf(l.rttMs) else emptyList()
        if (l.route == TunnelRoute.Relay) network.current?.let { relayRtts[it.key] = l.rttMs to now() }
        onRtc = l.route == TunnelRoute.Direct && l.rtc
        // A punched hole is not a road to dial next time: the relay comes
        // first, and the hole is punched again from it.
        if (!l.rtc) network.current?.let { n ->
            val r = l.reach
            val viaVpn = r != null && r.network != null && r.network == n.vpn && r.network != n.network
            RouteMemory.remember(code, n.key, l.route, r?.host, r?.address, r?.tailnet == true, viaVpn)
        }
        val closed = if (l.route == TunnelRoute.Relay) "Relay tunnel closed" else "Direct connection closed"
        installPresence = AppPresence.capture()
        receiveLoop = scope.launch {
            for (m in l.ws.incoming) {
                if (epoch != myEpoch) return@launch
                if (m is WsIn.Closed) {
                    Log.relay.error("tunnel receive failed: ${m.reason.ifEmpty { "closed (${m.code})" }}")
                    val moved = markIfNetworkMoved()
                    val (cause, detail) = LinkDropCause.ofClosedSocket(
                        m.code,
                        m.reason,
                        moved,
                        backgrounded = AppPresence.wasBackgrounded(installPresence),
                    )
                    fail(closed, cause, detail)
                    return@launch
                }
                noteProgress()
                handle(m)
            }
            if (epoch == myEpoch) {
                val bg = AppPresence.wasBackgrounded(installPresence)
                fail(closed, if (bg) LinkDropCause.Suspended else LinkDropCause.SocketError, "the socket's stream ended")
            }
        }
        setRoute(l.route, when {
            onRtc || (onTailnet && !onTailscale) -> DirectRoad.Internet
            onTailscale -> DirectRoad.ofTailnet(l.reach?.host)
            else -> DirectRoad.Lan
        })
        setState(TunnelState.Ready)
        startHeartbeat()
        scope.launch { afterReady(myEpoch) }
    }

    // MARK: Route switching

    private suspend fun afterReady(e: Int) {
        refreshLanCandidates()
        scope.launch { reportDrops(e) }
        if (epoch == e && route == TunnelRoute.Direct && (onTailnet || onRtc)) startRelayCheck(e)
        if (epoch != e || route != TunnelRoute.Relay) return
        tryDirect("ready")
        if (epoch != e || route != TunnelRoute.Relay) return
        lanUpgrade?.cancel()
        lanUpgrade = scope.launch {
            var round = 0
            while (isActive) {
                delay(LAN_UPGRADE_DELAYS.getOrElse(round) { LAN_UPGRADE_INTERVAL })
                round += 1
                if (epoch != e) return@launch
                tryDirect("periodic")
            }
        }
    }

    /**
     * Tells the Mac about the links that went away since the last report,
     * into its mobile-relay.log (LinkDropJournal.swift's reportDrops).
     */
    private suspend fun reportDrops(e: Int) {
        if (reportingDrops || epoch != e || state != TunnelState.Ready || drops.drops.isEmpty()) return
        reportingDrops = true
        try {
            val ids = drops.drops.map { it.id }.toSet()
            val (head, body) = requestInternal("POST", LinkDropJournal.PATH, mapOf("Content-Type" to "application/json"), drops.body(android.os.Build.MODEL ?: "Android"))
            body.readAll()
            // 404: a Mac from before the report; it never takes them.
            if (head.status != 200 && head.status != 204 && head.status != 404) {
                Log.relay.info("link drops: the Mac answered HTTP ${head.status}; keeping ${ids.size} for the next link")
                return
            }
            drops.reported(ids)
            Log.relay.info("link drops: reported ${ids.size} to the Mac (HTTP ${head.status})")
        } catch (e: CancellationException) {
            throw e
        } catch (t: Throwable) {
            Log.relay.info("link drops: report failed (${t.message}); keeping them")
        } finally {
            reportingDrops = false
        }
    }

    private suspend fun refreshLanCandidates() {
        if (state != TunnelState.Ready) return
        try {
            val (head, body) = requestInternal("GET", "/__alma_lan__", emptyMap(), null)
            val data = body.readAll()
            if (head.status != 200 && head.status != 404) return
            val json = if (head.status == 200) JsonValue.parse(data) else null
            val candidates = LanCandidates.from(json)
            if (candidates != LanCandidateStore.load(code)) {
                Log.relay.info("LAN candidates: ${candidates?.let { "${it.allHosts.joinToString(", ")}:${it.port}" } ?: "none"}")
                lanFailures.clear()
            }
            LanCandidateStore.save(candidates, code)
        } catch (e: Throwable) {
            Log.relay.debug("LAN candidates fetch failed: ${e.message}")
        }
    }

    /** The last direct check's failure, so a repeat goes to logcat only. */
    private var lastProbeFailure: String? = null

    private suspend fun tryDirect(trigger: String) {
        tryAddresses(trigger)
        tryRtc(trigger)
    }

    /** The Mac's own addresses (LAN, tailnet, public); see [tryDirect]. */
    private suspend fun tryAddresses(trigger: String) {
        if (state != TunnelState.Ready || route != TunnelRoute.Relay || tryingDirect || !RoutePreference.current.allowsDirect) return
        val net = network.refresh() ?: network.current ?: return
        if (trigger != "ready" && (net.local || !directCandidates()?.remote.isNullOrEmpty())) {
            refreshLanCandidates()
        }
        val stored = directCandidates() ?: return
        val lanOnly = tailnetLeftOut(net)
        val candidates = net.probeCandidates(stored, remoteAvailable = !lanOnly && net.remoteNetwork != null) ?: return
        // Over cellular (a VPN on it, or a remote address), a road that just
        // failed is left alone for a while: the check costs mobile data and
        // a few seconds of radio.
        if (net.tunnelOnly || !net.local) lanFailures[net.key]?.let { if (now() - it < LAN_FAILURE_MEMORY) return }
        // itself waits for a quiet moment (a busy page polls all the time,
        // and skipping on any request in flight never found one).
        tryingDirect = true
        try {
            val myEpoch = epoch
            val why = mutableListOf<String>()
            val reach = LanProbe.reach(candidates, net, probeTimeout(net), lanOnly = lanOnly, failures = why)
            if (reach == null) {
                // In the exported log once per distinct answer: the check
                // runs every minute, and the same reasons each time say nothing new.
                val line = "direct check ($trigger): Mac not reachable on the LAN, port ${candidates.port}, on $net: ${why.joinToString("; ")}"
                val gist = "$net ${why.joinToString("; ")}"
                if (gist != lastProbeFailure) Log.relay.info(line) else Log.relay.debug(line)
                lastProbeFailure = gist
                noteLanFailure(net)
                return
            }
            val host = reach.host
            if (epoch != myEpoch) return
            val url = candidates.url(reach.dialHost) ?: return
            val l = try {
                dial(url, TunnelRoute.Direct, handshakeTimeout(net, reach.tailnet), net.copy(network = reach.network)).also { it.tailnet = reach.tailnet; it.reach = reach }
            } catch (e: Throwable) {
                if (epoch != myEpoch) return
                Log.relay.info("direct check ($trigger): handshake with $host failed: ${describeError(e)}")
                noteLanFailure(net)
                if (reach.tailnet) benchTailnet(net, null)
                return
            }
            lanFailures.remove(net.key)
            if (reach.tailnet && !RouteChoice.preferTailnet(l.rttMs, relayRtt(net))) {
                Log.relay.info("direct check ($trigger): ${candidates.roadLabel(host)} $host answers in ${l.rttMs}ms, the relay in ${relayRtt(net)}ms; staying on the relay")
                tailnetSlow[net.key] = now()
                l.ws.cancel()
                return
            }
            switchOffRelay(l, myEpoch, "$host:${candidates.port}", trigger)
        } finally {
            tryingDirect = false
        }
    }

    /** Moves from the relay onto [l] once nothing is mid-flight. */
    private suspend fun switchOffRelay(l: Link, myEpoch: Int, via: String, trigger: String) {
        val canRetireImmediately = epoch == myEpoch && state == TunnelState.Ready && route == TunnelRoute.Relay && !uploading && pendingOpens.isEmpty()
        if (!canRetireImmediately && !waitForSwitchWindow(myEpoch, TunnelRoute.Relay)) {
            Log.relay.info("direct check ($trigger): reachable via $via, but the tunnel stayed busy; staying on the relay for now")
            l.ws.cancel()
            return
        }
        Log.relay.info("route: relay → direct via $via ($trigger)")
        routeSwitch.mark(ROUTE_SWITCH_WINDOW)
        if (httpCalls.isNotEmpty() && !uploading) {
            retireCurrentLink(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch)
        } else {
            teardown(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch)
        }
        install(l)
    }

    /** Still on the relay after [tryAddresses]: punch a hole to the Mac with
     *  WebRTC ([RtcLink]), offered through the relay itself, and move onto it
     *  when it is not slower than the relay. */
    private suspend fun tryRtc(trigger: String) {
        val pref = RoutePreference.current
        if (!rtcEnabled || state != TunnelState.Ready || route != TunnelRoute.Relay || tryingDirect) return
        if (!pref.allowsDirect || pref == RoutePreference.TailnetOnly) return
        val net = network.current ?: return
        rtcRefusedAt?.let { if (now() - it < RTC_REFUSED_MEMORY) return }
        rtcFailures[net.key]?.let { if (now() - it < RTC_FAILURE_MEMORY) return }
        tryingDirect = true
        try {
            val myEpoch = epoch
            val started = now()
            val l = try {
                dialRtc()
            } catch (e: CancellationException) {
                throw e
            } catch (e: RtcError.Refused) {
                if (epoch != myEpoch) return
                Log.relay.info("WebRTC check ($trigger): the Mac answered HTTP ${e.status}")
                if (e.status == 404) rtcRefusedAt = now() else rtcFailures[net.key] = now()
                return
            } catch (e: Throwable) {
                if (epoch != myEpoch) return
                Log.relay.info("WebRTC check ($trigger): no hole after ${now() - started}ms: ${describeError(e)}")
                rtcFailures[net.key] = now()
                return
            }
            if (epoch != myEpoch) { l.ws.cancel(); return }
            if (!RouteChoice.preferTailnet(l.rttMs, relayRtt(net))) {
                Log.relay.info("WebRTC check ($trigger): the hole answers in ${l.rttMs}ms, the relay in ${relayRtt(net)}ms; staying on the relay")
                rtcFailures[net.key] = now()
                l.ws.cancel()
                return
            }
            switchOffRelay(l, myEpoch, "a WebRTC hole (${l.rttMs}ms)", trigger)
        } finally {
            tryingDirect = false
        }
    }

    /** Offer, answer through the tunnel, data channel, E2E handshake. */
    private suspend fun dialRtc(): Link {
        val attempt = scope.async(Dispatchers.IO) {
            val ws = RtcLink.connect(RTC_DIAL_TIMEOUT) { offer -> signalRtc(offer) }
            handshake(ws, TunnelRoute.Direct, RTC_HANDSHAKE_TIMEOUT, null) {}.also { it.rtc = true }
        }
        dialing.add(attempt)
        try {
            return attempt.await()
        } catch (e: CancellationException) {
            attempt.cancel()
            throw e
        } finally {
            dialing.remove(attempt)
        }
    }

    /** POST /__alma_rtc__ {sdp: offer} through the tunnel → the Mac's answer. */
    private suspend fun signalRtc(offer: String): String {
        val (head, body) = withContext(actor) {
            requestInternal("POST", RtcLink.SIGNAL_PATH, mapOf("Content-Type" to "application/json"), JsonValue.of("sdp" to offer).text.toByteArray())
        }
        val data = body.readAll()
        if (head.status != 200) throw RtcError.Refused(head.status)
        return JsonValue.parse(data)?.get("sdp")?.string?.takeIf { it.isNotEmpty() }
            ?: throw RtcError.Failed("the Mac's WebRTC answer is malformed")
    }

    /** Waits up to [LAN_SWITCH_WAIT] for [isIdle]; also switches early when
     *  zero frames arrived for [STALLED_RELAY_SWITCH_AFTER] with no upload draining. */
    private suspend fun waitForSwitchWindow(myEpoch: Int, from: TunnelRoute): Boolean {
        val started = now()
        val deadline = started + LAN_SWITCH_WAIT
        while (true) {
            if (epoch != myEpoch || state != TunnelState.Ready || route != from) return false
            if (isIdle) return true
            val current = now()
            if (from == TunnelRoute.Relay && !uploading && lastProgress < started && current - started >= STALLED_RELAY_SWITCH_AFTER) {
                Log.relay.info("direct check: the relay sent nothing for ${STALLED_RELAY_SWITCH_AFTER}ms with ${httpCalls.size} requests and ${pendingOpens.size} opens waiting; switching anyway")
                return true
            }
            if (current >= deadline) return false
            delay(200)
        }
    }

    private val isIdle: Boolean get() = httpCalls.isEmpty() && pendingOpens.isEmpty() && !uploading

    /** On the tailnet road, time the relay now and then: a Tailscale path
     *  that fell back to DERP far from home can be slower than the relay. */
    private fun startRelayCheck(e: Int) {
        relayCheck?.cancel()
        relayCheck = scope.launch {
            var round = 0
            while (isActive) {
                delay(RELAY_CHECK_DELAYS.getOrElse(round) { RELAY_CHECK_INTERVAL })
                round += 1
                if (epoch != e) return@launch
                tryRelay()
            }
        }
    }

    /** Dial the relay beside the tailnet link and take it if it is clearly
     *  faster ([RouteChoice.relayClearlyFaster]); otherwise drop it. */
    private suspend fun tryRelay() {
        if (state != TunnelState.Ready || route != TunnelRoute.Direct || !(onTailnet || onRtc) || tryingDirect || !RoutePreference.current.allowsRelay) return
        val net = network.current ?: return
        val url = relayURL ?: return
        val directRtt = directRtts.minOrNull() ?: return
        tryingDirect = true
        try {
            val myEpoch = epoch
            val l = try {
                dial(url, TunnelRoute.Relay, RELAY_HANDSHAKE_TIMEOUT, null)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                Log.relay.debug("relay check: dial failed: ${describeError(e)}")
                return
            }
            if (epoch != myEpoch) { l.ws.cancel(); return }
            relayRtts[net.key] = l.rttMs to now()
            if (!RouteChoice.relayClearlyFaster(directRtt, l.rttMs)) {
                Log.relay.debug("relay check: tailnet ${directRtt}ms, relay ${l.rttMs}ms; staying on the tailnet")
                l.ws.cancel()
                return
            }
            if (onRtc) rtcFailures[net.key] = now() else tailnetSlow[net.key] = now()
            val canRetireImmediately = epoch == myEpoch && state == TunnelState.Ready && route == TunnelRoute.Direct && !uploading && pendingOpens.isEmpty()
            if (!canRetireImmediately && !waitForSwitchWindow(myEpoch, TunnelRoute.Direct)) {
                Log.relay.info("relay check: the relay is faster, but the tunnel stayed busy; staying on the tailnet for now")
                l.ws.cancel()
                return
            }
            Log.relay.info("route: tailnet → relay (tailnet ${directRtt}ms, relay ${l.rttMs}ms)")
            routeSwitch.mark(ROUTE_SWITCH_WINDOW)
            if (httpCalls.isNotEmpty() && !uploading) {
                retireCurrentLink(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch)
            } else {
                teardown(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch)
            }
            install(l)
        } finally {
            tryingDirect = false
        }
    }

    private fun noteDirectRtt(ms: Long, e: Int) {
        if (epoch != e || route != TunnelRoute.Direct) return
        directRtts = (directRtts + ms).takeLast(3)
    }

    private fun watchNetwork() {
        if (watchingNetwork) return
        watchingNetwork = true
        // The handler first: a change landing between the two would
        // otherwise go unseen, and the next one read as "unknown → …".
        network.onChange { snap -> scope.launch { networkChanged(snap) } }
        lastNetwork = network.current
        RoutePreference.onChange(preferenceListener)
    }

    /** Settings changed which roads the tunnel may take. A road now turned
     *  off is left at once (a redial picks an allowed one); one turned on is
     *  looked for now rather than at the next periodic check. */
    private suspend fun routePreferenceChanged() {
        val pref = RoutePreference.current
        Log.relay.info("route preference: ${pref.raw}")
        tailnetBench.clear()
        lanFailures.clear()
        if (state != TunnelState.Ready || shutDown) return
        when (route) {
            TunnelRoute.Direct -> {
                if (pref.allowsDirect && (!onTailscale || pref.allowsTailnet) && (onTailscale || pref != RoutePreference.TailnetOnly)) return
                Log.relay.info("route: leaving direct (turned off in Settings); redialing")
                routeSwitch.mark(ROUTE_SWITCH_WINDOW)
                teardown(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch, "direct turned off in Settings")
                scope.launch { runCatching { connect() } }
            }
            TunnelRoute.Relay -> if (pref.allowsRelay) tryDirect("setting") else {
                Log.relay.info("route: leaving the relay (Tailscale only in Settings); redialing")
                routeSwitch.mark(ROUTE_SWITCH_WINDOW)
                teardown(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch, "relay turned off in Settings")
                scope.launch { runCatching { connect() } }
            }
            null -> Unit
        }
    }

    private suspend fun networkChanged(snap: NetworkSnapshot) {
        val previous = lastNetwork
        lastNetwork = snap
        if (previous == snap && previous.remoteNetwork == snap.remoteNetwork) return
        Log.relay.info("network changed: ${previous ?: "unknown"} → $snap")
        // Whatever road the tunnel is on, a socket bound to the old network
        // is about to die and redial on the new one (Wi-Fi → cellular on the
        // relay closes it outright): that drop is a switch, not an outage.
        if (state != TunnelState.Idle) routeSwitch.mark(ROUTE_SWITCH_WINDOW)
        if (state != TunnelState.Ready) return
        when (route) {
            TunnelRoute.Direct -> {
                // A VPN's link properties flap (a Wi-Fi joining or leaving
                // under it, its routes rewritten) while the network the
                // direct socket is bound to stays up: that socket is fine,
                // and the heartbeat still catches it if it isn't.
                val survives = if (directHotspotSubnets.isNotEmpty()) snap.hotspot && snap.hotspotSubnets == directHotspotSubnets
                else directSurvives(directNetwork, snap.network ?: snap.upstream, snap.vpn, snap.local, remoteRoad = onTailnet)
                if (survives) {
                    Log.relay.info("route: staying direct (its network is still up)")
                    return
                }
                Log.relay.info("route: leaving direct (network changed); redialing")
                routeSwitch.mark(ROUTE_SWITCH_WINDOW)
                teardown(ROUTE_SWITCH_REASON, LinkDropCause.NetworkChange, "left the direct road's network: ${previous ?: "unknown"} → $snap")
                scope.launch { runCatching { connect() } }
            }
            TunnelRoute.Relay -> {
                if (!snap.local && directCandidates()?.remote.isNullOrEmpty()) return
                delay(1000)
                tryDirect("network change")
            }
            null -> Unit
        }
    }

    /** The socket died on an interface change whose callback hasn't
     *  reached `networkChanged` yet: mark the switch now, before the
     *  teardown tells the sockets, so the drop reads as one. */
    private fun markIfNetworkMoved(): Boolean {
        val now = network.current ?: return false
        val last = lastNetwork ?: return false
        if (now == last) return false
        Log.relay.info("tunnel closed during a network change ($last → $now)")
        routeSwitch.mark(ROUTE_SWITCH_WINDOW)
        return true
    }

    // MARK: Inbound

    private fun handle(m: WsIn) {
        when (m) {
            is WsIn.Text -> {
                val obj = JsonValue.parse(m.text)
                if (obj?.get("t")?.string == "err") fail("Peer rejected handshake: ${obj["message"]?.string ?: "unknown"}", LinkDropCause.Handshake)
            }
            is WsIn.Binary -> {
                val stream = recvStream ?: return
                try {
                    val plaintext = if (strictOrder) stream.openInOrder(m.data) else stream.open(m.data)
                    if (plaintext == null) {
                        // A frame the relay sent again (or one a window old): drop it, keep the tunnel.
                        replayedFrames += 1
                        if (replayedFrames and (replayedFrames - 1) == 0) {
                            Log.relay.info("dropped a replayed or too-old E2E frame #${AeadStream.counterOf(m.data).toULong()} ($replayedFrames so far)")
                        }
                        return
                    }
                    InnerFrame.decode(plaintext)?.let { dispatch(it.header, it.bytes, it.textPayload) }
                } catch (e: Throwable) {
                    fail("E2E session failed: ${e.message}", LinkDropCause.Handshake)
                }
            }
            is WsIn.Closed -> Unit
        }
    }

    private fun startHeartbeat() {
        heartbeat?.cancel()
        val myEpoch = epoch
        val ws = link ?: return
        heartbeat = scope.launch {
            while (isActive) {
                delay(HEARTBEAT_INTERVAL)
                if (epoch != myEpoch) return@launch
                val pinged = now()
                val alive = ping(ws, PONG_TIMEOUT) { noteDirectRtt(it, myEpoch) }
                if (epoch != myEpoch) return@launch
                if (alive) {
                    Log.relay.debug("heartbeat ok (epoch $myEpoch)")
                    continue
                }
                when (missedPong(ws.closed || !ws.isOpen, isBusy(pinged))) {
                    MissedPong.Closed -> {
                        // The socket closed under the ping (the relay dropped
                        // it because the computer went away, or the VPN
                        // rebuilt its tunnel): not a silent link. The receive
                        // loop reports it with the close's own reason.
                        Log.relay.info("heartbeat: the socket closed under the ping; the receive loop reports why")
                        delay(CLOSED_REPORT_WAIT)
                        if (epoch == myEpoch) fail(if (route == TunnelRoute.Direct) "Direct connection closed" else "Relay tunnel closed", LinkDropCause.SocketError, "the socket closed under a heartbeat ping")
                        return@launch
                    }
                    MissedPong.Busy -> {
                        Log.relay.info("heartbeat pong late while the link is busy; keeping the tunnel")
                        continue
                    }
                    MissedPong.AskAgain -> Unit
                }
                // One pong lost on cellular or through a VPN can be a segment
                // the radio is still retransmitting: ask once more, and take
                // anything that arrives meanwhile as the link being alive.
                Log.relay.info("heartbeat pong late; asking again before giving up")
                val again = ping(ws, PONG_RETRY_TIMEOUT)
                if (epoch != myEpoch) return@launch
                if (again || isBusy(pinged)) {
                    Log.relay.info("heartbeat: the link answered the second time; keeping the tunnel")
                    continue
                }
                if (ws.closed || !ws.isOpen) {
                    delay(CLOSED_REPORT_WAIT)
                    if (epoch == myEpoch) fail(if (route == TunnelRoute.Direct) "Direct connection closed" else "Relay tunnel closed", LinkDropCause.SocketError, "the socket closed under a heartbeat ping")
                    return@launch
                }
                fail("Relay tunnel unresponsive", LinkDropCause.Heartbeat, "no pong to two pings (${now() - pinged}ms)", unresponsive = true)
                return@launch
            }
        }
    }

    /** Foreground / network change: prove the tunnel is still there before anything is sent over it. */
    suspend fun checkAlive() = withContext(actor) {
        val ws = link
        if (state != TunnelState.Ready || ws == null) {
            dropRelayDialIfMacNearby()
            return@withContext
        }
        val myEpoch = epoch
        val pinged = now()
        val url = relayURL
        if (route == TunnelRoute.Relay && !uploading && url != null && RoutePreference.current.allowsRelay) {
            return@withContext checkRelayAlive(ws, url, myEpoch, pinged)
        }
        // A direct socket answers from the Mac itself within milliseconds
        // or not at all (the Mac restarted, the phone left its Wi-Fi). Its
        // Wi-Fi glyph stays up while this runs, so the old 5 s + 6 s showed
        // a dead road as connected for up to 11 s after every update.
        val direct = route == TunnelRoute.Direct
        val alive = ping(ws, if (direct) DIRECT_RESUME_PING_TIMEOUT else 5_000)
        if (epoch != myEpoch) return@withContext
        if (!alive && !stillBusy(pinged)) {
            Log.relay.info("resume: the ${route?.name?.lowercase() ?: "?"} link did not answer in ${now() - pinged}ms")
            fail(if (direct) "Direct connection unresponsive after resume" else "Relay tunnel unresponsive after resume", LinkDropCause.ResumeCheck, "no pong in ${now() - pinged}ms after resume")
            return@withContext
        }
        // A direct link's answer already came from the Mac.
        if (!direct && !uploading && !macAnswers(6_000)) {
            if (epoch != myEpoch) return@withContext
            fail("The computer stopped answering through the relay", LinkDropCause.ResumeCheck, "the relay answered, the Mac did not in 6s after resume")
            return@withContext
        }
        aliveAfterResume()
    }

    private fun aliveAfterResume() {
        Log.relay.info("tunnel alive after resume")
        if (!AppPresence.inBackground) installPresence = AppPresence.capture()
        // Back in the app, maybe back home: look for the Mac nearby now
        // rather than at the next periodic check (as iOS does).
        if (route == TunnelRoute.Relay) scope.launch { tryDirect("resume") }
    }

    /** [checkAlive] on the relay: a new link is dialed beside the check, so
     *  that a dead one costs the longer of the two waits, not their sum. */
    private suspend fun checkRelayAlive(ws: TunnelLink, url: URI, myEpoch: Int, pinged: Long) {
        dropResumeDial()
        val away = AppPresence.lastAway
        var mine: Deferred<Link>? = null
        val outcome = try {
            ResumeRace.run(
                headStartMs = ResumeRace.headStart(away),
                prove = { silenceAfterResume(ws, pinged) },
                dial = {
                    Log.relay.info("resume: back after ${away / 1000}s, the relay link has not answered yet; dialing a new one beside it")
                    startDial(url, TunnelRoute.Relay, RELAY_HANDSHAKE_TIMEOUT, null).also { mine = it; if (epoch == myEpoch) resumeDial = it else it.cancel() }
                },
            )
        } catch (e: CancellationException) {
            if (epoch == myEpoch && resumeDial === mine) dropResumeDial()
            throw e
        }
        // The old link ended by itself meanwhile: its [fail] handed the new
        // one to a connect. Or the network changed, and it is gone.
        if (epoch != myEpoch) return
        when (outcome) {
            ResumeOutcome.Alive -> {
                dropResumeDial()
                aliveAfterResume()
            }
            is ResumeOutcome.Dead -> fail("Relay tunnel unresponsive after resume", LinkDropCause.ResumeCheck, outcome.why)
            is ResumeOutcome.Fresh -> {
                // A second check (or a connect) took over: it settles this.
                if (resumeDial !== mine) return
                if (stillBusy(pinged)) {
                    // Frames are coming in, or a large body went out, after all.
                    dropResumeDial()
                    return aliveAfterResume()
                }
                Log.relay.info("resume: a new relay link was ready in ${now() - pinged}ms, before the old one answered")
                resumeDial = null
                routeSwitch.mark(ROUTE_SWITCH_WINDOW)
                teardown(ROUTE_SWITCH_REASON, LinkDropCause.ResumeCheck, "no answer in ${now() - pinged}ms after resume, and a new relay link was ready")
                install(outcome.link)
            }
        }
    }

    /** Null when the relay and the Mac both answer over [ws], else what
     *  stayed silent. Both are asked at once: one round trip, not two. */
    private suspend fun silenceAfterResume(ws: TunnelLink, pinged: Long): String? {
        if (ws.closed) return "the socket was closed on resume"
        return coroutineScope {
            val mac = async { uploading || macAnswers(6_000) }
            if (!ping(ws, 5_000) && !stillBusy(pinged)) {
                mac.cancel()
                "no pong in ${now() - pinged}ms after resume"
            } else if (mac.await() || uploading || stillBusy(pinged)) {
                null
            } else {
                "the relay answered, the Mac did not in 6s after resume"
            }
        }
    }

    private fun dropResumeDial() {
        val dial = resumeDial ?: return
        resumeDial = null
        dial.cancel()
        ResumeRace.up(dial)?.ws?.cancel()
    }

    /** Explicit tap on "Tap to retry": clears cached LAN bans and restarts any pending dial immediately. */
    suspend fun retryNow() = withContext(actor) {
        lanFailures.clear()
        when (state) {
            TunnelState.Ready -> checkAlive()
            TunnelState.Connecting -> {
                Log.relay.info("retryNow: cancelling pending dial to start fresh")
                routeSwitch.mark(ROUTE_SWITCH_WINDOW)
                teardown(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch, "manual retry requested")
                scope.launch { runCatching { connect() } }
            }
            TunnelState.Idle, is TunnelState.Closed -> {
                scope.launch { runCatching { connect() } }
            }
        }
    }

    /**
     * Back in the app while a relay handshake is still pending (up to
     * [RELAY_HANDSHAKE_TIMEOUT] a try, retried): if the Mac answers on this
     * network, drop the relay dial and connect again, direct this time,
     * instead of waiting it out. Port of iOS `dropRelayDialIfMacNearby`.
     */
    private suspend fun dropRelayDialIfMacNearby() {
        lanFailures.clear()
        if (!shouldProbeForPendingRelayDial(state, relayDialEpoch, epoch, tryingDirect, shutDown, RoutePreference.current.allowsDirect)) return
        val candidates = LanCandidateStore.load(code) ?: return
        val net = network.refresh() ?: network.current(300) ?: return
        if (!net.local || net.tunnelOnly) return
        val probeCandidates = if (net.hotspotOnly) {
            val matched = net.hotspotCandidates(candidates)
            if (matched.isEmpty()) return
            candidates.copy(hosts = matched)
        } else candidates
        tryingDirect = true
        try {
            val myEpoch = epoch
            val reach = LanProbe.reach(probeCandidates, net, probeTimeout(net), lanOnly = true) ?: return
            if (epoch != myEpoch || state != TunnelState.Connecting || shutDown) return
            Log.relay.info("route: Mac answers at ${reach.host} on the LAN; dropping the pending relay dial")
            // "Relay last time on this network" would leave the direct road
            // out of the redial again; the Mac just answered here.
            RouteMemory.forget(code, net.key)
            routeSwitch.mark(ROUTE_SWITCH_WINDOW)
            teardown(ROUTE_SWITCH_REASON, LinkDropCause.RouteSwitch, "Mac found on the LAN while the relay dialled")
            scope.launch { runCatching { connect() } }
        } finally {
            tryingDirect = false
        }
    }

    private val uploading: Boolean get() = uploads.isNotEmpty() || (lastBulkSend?.let { now() - it < SEND_GRACE } ?: false)

    private suspend fun probeIfStalled(id: String, sent: Long) {
        if (state != TunnelState.Ready || httpCalls[id]?.head == null || lastProgress >= sent || uploading || probing) return
        val myEpoch = epoch
        Log.relay.info("request $id silent for ${STALL_PROBE_AFTER / 1000}s; probing the Mac")
        if (reachesMac(PROBE_TIMEOUT)) return
        if (epoch != myEpoch) return
        fail("The computer stopped answering through the relay", LinkDropCause.Stalled, "request $id heard nothing in ${STALL_PROBE_AFTER}ms and /api/health went unanswered for ${PROBE_TIMEOUT}ms", unresponsive = true)
    }

    private suspend fun reachesMac(timeoutMs: Long): Boolean {
        if (probing) return true
        probing = true
        try {
            val started = now()
            scope.launch { runCatching { requestInternal("GET", "/api/health", emptyMap(), null).second.readAll() } }
            // Counted in running time (see FROZEN_SLACK).
            var awake = 0L
            while (awake < timeoutMs) {
                if (lastProgress >= started) return true
                val t0 = now()
                delay(200)
                awake += awakeTime(200, now() - t0)
            }
            return lastProgress >= started
        } finally {
            probing = false
        }
    }

    /** Does the Mac answer this very question? After a sleep any frame will not
     *  do, as it does for [reachesMac]: see [stillBusy]. */
    private suspend fun macAnswers(timeoutMs: Long): Boolean {
        var answered = false
        scope.launch {
            runCatching {
                val body = requestInternal("GET", "/api/health", emptyMap(), null).second
                answered = true
                body.readAll()
            }
        }
        var awake = 0L
        while (!answered && awake < timeoutMs) {
            val t0 = now()
            delay(100)
            awake += awakeTime(100, now() - t0)
        }
        return answered
    }

    private fun noteProgress() {
        lastProgress = now()
    }

    private fun isBusy(pinged: Long): Boolean {
        if (lastProgress >= pinged) return true
        val b = lastBulkSend ?: return false
        return now() - b < SEND_GRACE
    }

    /** [isBusy] after a sleep. What the phone took in before it slept is read
     *  on waking, just after the ping: that says nothing about the link now,
     *  so frames must still be coming. */
    private fun stillBusy(pinged: Long): Boolean =
        uploading || (isBusy(pinged) && now() - lastProgress < STILL_COMING)

    /** True when the edge answers the ping in time; polled, never awaited. */
    private suspend fun ping(ws: TunnelLink, timeoutMs: Long, rtt: ((Long) -> Unit)? = null): Boolean {
        val sentAt = ws.ping() ?: return false
        // Counted in running time: a ping sent just before the app froze
        // gets its full timeout after the thaw (see FROZEN_SLACK).
        var awake = 0L
        while (awake < timeoutMs) {
            if (ws.lastPongAt >= sentAt) {
                rtt?.invoke((ws.lastPongAt - sentAt) / 1_000_000)
                return true
            }
            if (ws.closed) return false
            val t0 = now()
            delay(100)
            awake += awakeTime(100, now() - t0)
        }
        return ws.lastPongAt >= sentAt
    }

    private fun dispatch(frame: JsonValue, binBytes: ByteArray? = null, binText: String? = null) {
        val t = frame["t"]?.string ?: return
        if (t == "sync") {
            // The Mac's relay link dropped and came back with this tunnel
            // kept: answering proves nothing from us was lost (strict order
            // on its side), as `sync` arriving in order proved it here.
            runCatching { sendEncodedLocked(JsonValue.of("t" to "synced").encoded()) }
            return
        }
        val idv = frame["id"] ?: return
        val id = idv.string ?: idv.long?.toString() ?: return
        when (t) {
            "hres" -> {
                val call = httpCalls[id] ?: return
                val status = frame["status"]?.int ?: 200
                val headers = frame["headers"]?.obj?.entries?.associate { (k, v) -> k.lowercase() to (v.string ?: v.text) } ?: emptyMap()
                call.head?.complete(RelayResponseHead(status, headers))
                call.head = null
            }
            "hchunk" -> {
                val bytes = binBytes ?: frame["b"]?.string?.let { Base64URL.decode(it) } ?: return
                if (responseWindow) acknowledge(responseAcks.received(bytes.size))
                httpCalls[id]?.body?.trySend(bytes)
            }
            "hack" -> {
                val acked = uploads[id] ?: return
                val n = frame["n"]?.int ?: return
                if (n <= 0) return
                uploads[id] = acked + n
                uploadWaiters.remove(id)?.complete(Unit)
            }
            "hend" -> {
                wakeUpload(id)
                if (responseWindow) acknowledge(responseAcks.flush())
                val call = httpCalls.remove(id) ?: return
                call.head?.completeExceptionally(RelayError.Upstream("Upstream ended before response head"))
                call.body.close()
            }
            "herr" -> {
                wakeUpload(id)
                if (responseWindow) acknowledge(responseAcks.flush())
                val call = httpCalls.remove(id) ?: return
                val msg = frame["message"]?.string ?: "Upstream error"
                call.head?.completeExceptionally(RelayError.Upstream(msg))
                call.body.close(RelayError.Upstream(msg))
            }
            "wopened" -> pendingOpens.remove(id)?.complete(Unit)
            "werr" -> {
                val msg = frame["message"]?.string ?: "Desktop could not open the socket"
                Log.relay.error("socket $id werr: $msg")
                pendingOpens.remove(id)?.completeExceptionally(RelayError.Upstream(msg))
                sockets.remove(id)?.finish()
            }
            "wmsg" -> {
                val s = sockets[id] ?: return
                val text = binText ?: frame["s"]?.string
                if (text != null) s.deliver(SocketMessage.Text(text))
                else (binBytes ?: frame["b"]?.string?.let { Base64URL.decode(it) })?.let { s.deliver(SocketMessage.Data(it)) }
            }
            "wclose" -> {
                Log.relay.info("socket $id closed by desktop")
                pendingOpens.remove(id)?.completeExceptionally(RelayError.Closed("Socket closed"))
                sockets.remove(id)?.finish()
            }
        }
    }

    private fun acknowledge(n: Int?) {
        if (n == null) return
        runCatching { sendEncodedLocked(JsonValue.of("t" to "hrack", "n" to n).encoded()) }
    }

    // MARK: Outbound

    suspend fun sendFrame(obj: JsonValue) = sendEncoded(obj.encoded())

    suspend fun sendWsText(id: String, text: String) = withContext(actor) {
        val encoded = InnerFrame.encode(listOf("t" to "wmsg", "id" to id), binary = binaryFrames, textPayload = text, compress = compressFrames)
        sendEncodedLocked(encoded)
    }

    suspend fun sendWsBinary(id: String, data: ByteArray) = withContext(actor) {
        val encoded = InnerFrame.encode(listOf("t" to "wmsg", "id" to id), binary = binaryFrames, bytes = data)
        sendEncodedLocked(encoded)
    }

    suspend fun sendEncoded(plaintext: ByteArray) = withContext(actor) { sendEncodedLocked(plaintext) }

    private fun sendEncodedLocked(plaintext: ByteArray) {
        val stream = sendStream
        val ws = link
        if (state != TunnelState.Ready || stream == null || ws == null) throw RelayError.NotConnected()
        val sealed = stream.seal(plaintext)
        if (sealed.size >= BULK_FRAME_BYTES) lastBulkSend = now()
        if (!ws.sendBinary(sealed)) throw RelayError.NotConnected()
    }

    // MARK: HTTP

    /** Send an HTTP request through the tunnel. The body yields chunks as the Mac produces them. */
    suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
        withContext(actor) { requestInternal(method, path, headers, body) }

    private suspend fun requestInternal(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> {
        connect()
        counter += 1
        val id = "h$counter"
        val m = method.uppercase()
        val rawBody = if (body != null && m != "GET" && m != "HEAD") body else null
        val streamed: ByteArray?
        val pairs = ArrayList<Pair<String, Any?>>(6)
        pairs.add("t" to "hreq")
        pairs.add("id" to id)
        pairs.add("method" to m)
        pairs.add("path" to path)
        pairs.add("headers" to headers)
        val inlineBytes: ByteArray?
        if (rawBody != null && streamedBodies && rawBody.size > STREAM_BODY_THRESHOLD) {
            pairs.add("stream" to true)
            streamed = rawBody
            inlineBytes = null
        } else {
            streamed = null
            inlineBytes = rawBody
        }
        val encoded = InnerFrame.encode(pairs, binary = binaryFrames, bytes = inlineBytes)
        val sent = now()
        val head = CompletableDeferred<RelayResponseHead>()
        val chunks = Channel<ByteArray>(Channel.UNLIMITED)
        httpCalls[id] = HttpCall(head, chunks)
        val myEpoch = epoch
        try {
            sendEncodedLocked(encoded)
            httpCalls[id]?.wrote = true
            if (streamed != null) {
                uploads[id] = 0
                scope.launch {
                    try {
                        uploadBody(id, streamed, myEpoch)
                    } catch (_: CancellationException) {
                        // Cancelled cleanly.
                    } catch (e: Throwable) {
                        failCall(id, e)
                    }
                }
            }
        } catch (e: Throwable) {
            failCall(id, RelayError.Unsent(e.message ?: "Not connected"))
        }
        scope.launch {
            sleepAwake(STALL_PROBE_AFTER)
            probeIfStalled(id, sent)
        }
        scope.launch {
            sleepAwake(headTimeout(encoded.size + (streamed?.size ?: 0)))
            timeOutHead(id)
        }
        val h = try {
            head.await()
        } catch (e: CancellationException) {
            cancelRequest(id)
            throw e
        }
        return h to TunnelBody(chunks) { scope.launch { cancelRequest(id) } }
    }

    /** Send a streamed body after its `hreq`: `hbody` chunks paced by `hack` up to [BODY_WINDOW_BYTES], then `hreqend`. */
    private suspend fun uploadBody(id: String, body: ByteArray, myEpoch: Int) {
        try {
            var offset = 0
            while (offset < body.size) {
                val end = minOf(offset + BODY_CHUNK_BYTES, body.size)
                while (true) {
                    val acked = uploads[id] ?: return
                    if (epoch != myEpoch || httpCalls[id] == null) return
                    if (end - acked <= BODY_WINDOW_BYTES) break
                    val waiter = CompletableDeferred<Unit>()
                    uploadWaiters[id] = waiter
                    waiter.await()
                }
                if (epoch != myEpoch || httpCalls[id] == null || uploads[id] == null) return
                val slice = body.copyOfRange(offset, end)
                sendEncodedLocked(InnerFrame.encode(listOf("t" to "hbody", "id" to id), binary = binaryFrames, bytes = slice))
                offset = end
            }
            if (epoch != myEpoch || httpCalls[id] == null) return
            sendEncodedLocked(JsonValue.of("t" to "hreqend", "id" to id).encoded())
        } finally {
            uploads.remove(id)
            uploadWaiters.remove(id)?.complete(Unit)
        }
    }

    private fun wakeUpload(id: String) {
        uploads.remove(id)
        uploadWaiters.remove(id)?.complete(Unit)
    }

    private fun timeOutHead(id: String) {
        val call = httpCalls[id]
        if (call != null) {
            if (call.head == null) return
            Log.relay.error("request $id timed out waiting for the Mac")
            failCall(id, RelayError.Upstream("The computer did not respond in time"))
            return
        }
        val retired = retiredLinks.firstOrNull { it.calls[id]?.head != null } ?: return
        Log.relay.error("retired request $id timed out waiting for the Mac")
        val rc = retired.calls.remove(id) ?: return
        val err = RelayError.Upstream("The computer did not respond in time")
        rc.head?.completeExceptionally(err)
        rc.body.close(err)
        if (retired.calls.isEmpty()) {
            retiredLinks.remove(retired)
            retired.closeAll(ROUTE_SWITCH_REASON)
        }
    }

    private fun failCall(id: String, error: Throwable) {
        val call = httpCalls.remove(id) ?: return
        wakeUpload(id)
        call.head?.completeExceptionally(error)
        call.body.close(error)
    }

    private fun cancelRequest(id: String) {
        if (httpCalls.remove(id) != null) {
            wakeUpload(id)
            runCatching { sendEncodedLocked(JsonValue.of("t" to "hcancel", "id" to id).encoded()) }
            return
        }
        val retired = retiredLinks.firstOrNull { it.calls.remove(id) != null } ?: return
        runCatching { retired.ws.sendBinary(retired.send.seal(JsonValue.of("t" to "hcancel", "id" to id).encoded())) }
        if (retired.calls.isEmpty()) {
            retiredLinks.remove(retired)
            retired.closeAll(ROUTE_SWITCH_REASON)
        }
    }

    // MARK: WebSocket

    suspend fun openSocket(path: String): TunneledSocket = withContext(actor) {
        connect()
        counter += 1
        val id = "w$counter"
        val socket = TunneledSocket(id, this@RelayTunnel)
        sockets[id] = socket
        Log.relay.info("socket $id opening $path")
        val opened = CompletableDeferred<Unit>()
        pendingOpens[id] = opened
        try {
            sendEncodedLocked(JsonValue.of("t" to "wopen", "id" to id, "path" to path).encoded())
        } catch (e: Throwable) {
            failOpen(id, e)
        }
        scope.launch {
            sleepAwake(HEAD_TIMEOUT)
            if (pendingOpens[id] == null) return@launch
            Log.relay.error("socket $id open timed out")
            failOpen(id, RelayError.Upstream("The computer did not open the socket in time"))
        }
        try {
            opened.await()
        } catch (e: CancellationException) {
            failOpen(id, e)
            throw e
        }
        socket
    }

    private fun failOpen(id: String, error: Throwable) {
        pendingOpens.remove(id)?.completeExceptionally(error)
        sockets.remove(id)?.finish()
    }

    suspend fun forgetSocket(id: String) = withContext(actor) { sockets.remove(id); Unit }
}

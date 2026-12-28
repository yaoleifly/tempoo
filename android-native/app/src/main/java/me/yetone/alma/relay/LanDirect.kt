// LAN-direct: when the phone shares a network with the Mac, the tunnel skips
// the relay and dials the Mac's own E2E WebSocket (ws://host:port/__alma_e2e__).
// Same handshake, same frames; the pairing code still authenticates. Away
// from home the same socket may answer over the internet, at the Mac's
// Tailscale or public addresses ("the internet road"). Port of
// Relay/LanDirect.swift.

package me.yetone.alma.relay

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Platform
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.NetworkInterface
import java.net.SocketTimeoutException
import java.net.URI
import java.net.UnknownHostException
import javax.net.SocketFactory
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

/** Which road the tunnel is on. */
enum class TunnelRoute { Direct, Relay }

/** Which kind of direct road: the Mac's LAN address, its Tailscale address,
 *  its address on another virtual network the phone is on through its VPN
 *  (EasyTier, ZeroTier, WireGuard; X: databottle), or across the open
 *  internet (its public address, or a WebRTC hole). */
enum class DirectRoad {
    Lan, Tailscale, Vpn, Internet;

    companion object {
        /** The road to one of the candidates' `tailnet` addresses:
         *  Tailscale's own are 100.64.0.0/10 and *.ts.net names. */
        fun ofTailnet(host: String?): DirectRoad {
            val h = host?.lowercase()?.removeSuffix(".") ?: return Tailscale
            if (h.endsWith(".ts.net")) return Tailscale
            val parts = h.split('.').map { it.toIntOrNull()?.takeIf { n -> n in 0..255 } }
            return if (parts.size == 4 && null !in parts && parts[0] == 100 && parts[1] in 64..127) Tailscale else Vpn
        }
    }
}

/** Where the Mac's LAN server listens: `<hostname>.local` first, then its
 *  private IPv4s. [tailnet]: its Tailscale addresses, tried only when no
 *  [hosts] entry answers (a proxy app answers TCP for any address, so mixed
 *  in they could win the race at home and fail the handshake).
 *  [publicHosts] (`public` in the JSON): its addresses on the open internet,
 *  a global IPv6 of its own or the router's IPv4 forwarded to it by UPnP.
 *  The same kind of road as the tailnet ([remote]), but kept when Settings
 *  skips Tailscale. */
data class LanCandidates(
    val port: Int,
    val hosts: List<String>,
    val tailnet: List<String> = emptyList(),
    val publicHosts: List<String> = emptyList(),
) {
    /** The addresses across the internet: the tailnet, then the public ones. */
    val remote: List<String> get() = tailnet + publicHosts

    /** Every address, for logs. */
    val allHosts: List<String> get() = hosts + remote

    /** The "Skip Tailscale" setting: the same candidates without the tailnet. */
    fun withoutTailnet(): LanCandidates = copy(tailnet = emptyList())

    /** The "Tailscale only" setting: the tailnet addresses alone, or null
     *  when the Mac has reported none. */
    fun tailnetAlone(): LanCandidates? = if (tailnet.isEmpty()) null else LanCandidates(port, emptyList(), tailnet, emptyList())

    /** What kind of road [host] is, for the log: "tailnet", "public" or "". */
    fun roadLabel(host: String): String = when (host) {
        in tailnet -> "tailnet"
        in publicHosts -> "public"
        else -> ""
    }

    fun url(host: String): URI? = try {
        val h = if (host.contains(':') && !host.startsWith("[")) "[$host]" else host
        URI("ws://$h:$port/__alma_e2e__")
    } catch (_: Throwable) {
        null
    }

    fun toJson(): JsonValue {
        val fields = mutableListOf<Pair<String, Any?>>("port" to port, "hosts" to hosts)
        if (tailnet.isNotEmpty()) fields += "tailnet" to tailnet
        if (publicHosts.isNotEmpty()) fields += "public" to publicHosts
        return JsonValue.of(*fields.toTypedArray())
    }

    companion object {
        /** The body of GET /__alma_lan__: an object, or `null` when there's no LAN server. */
        fun from(json: JsonValue?): LanCandidates? {
            val port = json?.get("port")?.int ?: return null
            if (port !in 1..65535) return null
            val hosts = json["hosts"]?.array?.mapNotNull { it.string }?.filter { it.isNotEmpty() } ?: return null
            if (hosts.isEmpty()) return null
            val tailnet = json["tailnet"]?.array?.mapNotNull { it.string }?.filter { it.isNotEmpty() } ?: emptyList()
            val public = json["public"]?.array?.mapNotNull { it.string }?.filter { it.isNotEmpty() } ?: emptyList()
            return LanCandidates(port, hosts, tailnet, public)
        }
    }
}

/** The last candidates each pairing's Mac reported, keyed by a hash of its routing token. */
object LanCandidateStore {
    private fun key(code: String): String {
        val digest = RelayCrypto.sha256(RelayCrypto.routingToken(code).toByteArray())
        return "relay.lan." + digest.take(8).joinToString("") { "%02x".format(it) }
    }

    fun load(code: String): LanCandidates? = LanCandidates.from(Defaults.json(key(code)))

    fun save(c: LanCandidates?, code: String) = Defaults.setJson(key(code), c?.toJson())
}

/**
 * The road that last connected on each network, kept across launches: after
 * the Mac restarts (an update) or the app comes back, a connect on the same
 * network dials the Mac's address that worked there without probing every
 * candidate first, or goes straight to the relay where the relay was the
 * road. Keyed per pairing; a network is its [NetworkSnapshot.key].
 */
object RouteMemory {
    class Last(val route: TunnelRoute, val host: String?, val address: String?, val tailnet: Boolean, val viaVpn: Boolean, val at: Long) {
        val age: String
            get() {
                val s = (System.currentTimeMillis() - at) / 1000
                return if (s < 120) "${s}s ago" else if (s < 7200) "${s / 60}m ago" else "${s / 3600}h ago"
            }
    }

    /** Older than this, a network's road is probed afresh. */
    const val MAX_AGE = 7 * 24 * 3600 * 1000L
    /** Networks kept per pairing (the newest). */
    const val MAX_NETWORKS = 16

    private fun key(code: String): String {
        val digest = RelayCrypto.sha256(RelayCrypto.routingToken(code).toByteArray())
        return "relay.route." + digest.take(8).joinToString("") { "%02x".format(it) }
    }

    private fun load(code: String): Map<String, JsonValue> = Defaults.json(key(code))?.obj ?: emptyMap()

    private fun store(all: Map<String, JsonValue>, code: String) {
        val kept = all.entries.sortedByDescending { it.value["at"]?.long ?: 0L }.take(MAX_NETWORKS)
        Defaults.setJson(key(code), JsonValue.wrap(kept.associate { it.key to it.value }))
    }

    fun last(code: String, network: String, now: Long = System.currentTimeMillis()): Last? {
        val e = load(code)[network] ?: return null
        val at = e["at"]?.long ?: return null
        if (now - at >= MAX_AGE) return null
        val route = when (e["route"]?.string) {
            "direct" -> TunnelRoute.Direct
            "relay" -> TunnelRoute.Relay
            else -> return null
        }
        return Last(route, e["host"]?.string, e["address"]?.string, e["tailnet"]?.bool == true, e["vpn"]?.bool == true, at)
    }

    fun remember(code: String, network: String, route: TunnelRoute, host: String?, address: String?, tailnet: Boolean, viaVpn: Boolean, now: Long = System.currentTimeMillis()) {
        val all = load(code).toMutableMap()
        val direct = route == TunnelRoute.Direct
        all[network] = JsonValue.of(
            "route" to if (direct) "direct" else "relay",
            "host" to host?.takeIf { direct },
            "address" to address?.takeIf { direct },
            "tailnet" to (direct && tailnet),
            "vpn" to (direct && viaVpn),
            "at" to now,
        )
        store(all, code)
    }

    fun forget(code: String, network: String) {
        val all = load(code).toMutableMap()
        if (all.remove(network) == null) return
        store(all, code)
    }
}

/**
 * An active IPv4 subnet on a local hotspot/tethering interface (e.g. `ap0`
 * `192.168.43.1/24`, `swlan0`, `wlan1`, `rndis0`). Used to recognize Mac
 * candidates sitting on this phone's own hotspot and keep unrelated private
 * addresses off cellular (Discord: flydreamu2).
 */
data class Ipv4Subnet(val iface: String, val address: String, val prefixLength: Int) {
    fun contains(host: String): Boolean {
        if (prefixLength !in 1..32) return false
        val net = parseIpv4(address) ?: return false
        val target = parseIpv4(host) ?: return false
        val mask = if (prefixLength == 32) -1 else (-1 shl (32 - prefixLength))
        return (net and mask) == (target and mask)
    }

    companion object {
        private val HOTSPOT_IFACE_RE = Regex(
            """^(wlan\d+|swlan\d+|softap\d*|sap\d+|ap\d+|ap_br_\w+|rndis\d+|usb\d+|ncm\d+|bt-pan|tether\w*|bridge\d+)$""",
            RegexOption.IGNORE_CASE,
        )

        fun isHotspotInterfaceName(name: String): Boolean = HOTSPOT_IFACE_RE.matches(name)

        fun parseIpv4(host: String): Int? {
            val parts = host.split('.')
            if (parts.size != 4) return null
            var out = 0
            for (p in parts) {
                if (p.isEmpty() || p.length > 3) return null
                val n = p.toIntOrNull() ?: return null
                if (n !in 0..255) return null
                out = (out shl 8) or n
            }
            return out
        }

        fun isPrivateIpv4(ip: Int): Boolean {
            val a = (ip ushr 24) and 0xff
            val b = (ip ushr 16) and 0xff
            return a == 10 || (a == 172 && b in 16..31) || (a == 192 && b == 168)
        }

        /** Active private IPv4 subnets on hotspot/tethering interfaces not already
         *  owned by ConnectivityManager's upstream Wi-Fi/Ethernet STA networks. */
        fun activeHotspotSubnets(excludeIfaces: Set<String> = emptySet()): List<Ipv4Subnet> = runCatching {
            val out = mutableListOf<Ipv4Subnet>()
            val en = NetworkInterface.getNetworkInterfaces() ?: return emptyList()
            while (en.hasMoreElements()) {
                val nif = en.nextElement()
                val name = nif.name ?: continue
                if (name in excludeIfaces || !isHotspotInterfaceName(name)) continue
                if (!nif.isUp || nif.isLoopback || nif.isVirtual) continue
                for (ia in nif.interfaceAddresses) {
                    val addr = ia.address as? Inet4Address ?: continue
                    val host = addr.hostAddress ?: continue
                    val ip = parseIpv4(host) ?: continue
                    val prefix = ia.networkPrefixLength.toInt()
                    if (isPrivateIpv4(ip) && prefix in 8..30) {
                        out += Ipv4Subnet(name, host, prefix)
                    }
                }
            }
            out.sortWith(compareBy<Ipv4Subnet> { it.iface }.thenBy { it.address }.thenBy { it.prefixLength })
            out
        }.getOrDefault(emptyList())
    }
}

/**
 * The phone's current network, as far as LAN-direct cares.
 *
 * [local]: the Mac may be reachable directly: the default network runs over
 * Wi-Fi or Ethernet, or through a VPN on the phone (Surge, Clash, Tailscale,
 * a WireGuard tunnel), or the phone is hosting a Mobile Hotspot / USB tether
 * ([hotspotSubnets]). A VPN over Wi-Fi still has the Wi-Fi under it; one
 * over cellular may route to the Mac's network (Surge's Ponte, a home
 * WireGuard), so it is worth a probe too. Cellular alone can still reach
 * remote addresses, but is never a LAN.
 *
 * [tunnelOnly]: through a VPN with no Wi-Fi/Ethernet or hotspot under it. The
 * direct road, if any, rides the VPN over cellular, so [network] is the VPN itself.
 */
data class NetworkSnapshot(
    val local: Boolean,
    val key: String,
    val network: Network?,
    val tunnelOnly: Boolean = false,
    /** The VPN when one is the default network, while [network] may be
     *  the Wi-Fi under it. LAN hosts are tried through it too when Wi-Fi fails. */
    val vpn: Network? = null,
    /** [network] is a Wi-Fi or Ethernet that is up but not the default
     *  network: Android put the phone's traffic on cellular (the Wi-Fi
     *  "has no internet" to its check, which in mainland China often just
     *  means Google's check URL is unreachable, or "switch to mobile data"
     *  judged it slow). The LAN is still there; iOS keeps using it. */
    val besideDefault: Boolean = false,
    /** Active Mobile Hotspot / tethering IPv4 subnets on this phone. */
    val hotspotSubnets: List<Ipv4Subnet> = emptyList(),
    /** Hotspot is the only local LAN (no upstream Wi-Fi/Ethernet or VPN). */
    val hotspotOnly: Boolean = false,
    /** The default upstream network (cellular) when [network] is left null
     *  for hotspot-only LAN sockets so remote hosts still have a road. */
    val upstream: Network? = null,
) {
    val hotspot: Boolean get() = hotspotSubnets.isNotEmpty()

    /** A router or transparent proxy can route the tailnet without Android
     *  reporting a VPN. Prefer the VPN when present, otherwise try the
     *  same network as for a public address. */
    val remoteNetwork: Network? get() = LanProbe.remoteRoad(network, vpn, upstream)

    fun matchesHotspot(host: String): Boolean = hotspotSubnets.any { it.contains(host) }

    fun hotspotCandidates(c: LanCandidates): List<String> =
        if (hotspotSubnets.isEmpty()) emptyList() else c.hosts.filter { matchesHotspot(it) }

    override fun equals(other: Any?): Boolean =
        other is NetworkSnapshot && other.local == local && other.key == key &&
            other.tunnelOnly == tunnelOnly && other.besideDefault == besideDefault &&
            other.hotspotOnly == hotspotOnly && other.hotspotSubnets == hotspotSubnets
    override fun hashCode(): Int =
        (((key.hashCode() * 31 + local.hashCode()) * 31 + tunnelOnly.hashCode()) * 31 + hotspotSubnets.hashCode())
    override fun toString(): String =
        "${if (local) "local" else "not local"}${if (tunnelOnly) " (VPN on cellular)" else ""}${if (besideDefault) " (Wi-Fi beside a cellular default)" else ""}${if (hotspot) " (hotspot)" else ""} [$key]"

    companion object {
        val offline = NetworkSnapshot(false, "offline", null)

        /** [lanUnderVpn]: a VPN app (Surge, Clash, a WireGuard tunnel) is the
         *  default network, but Wi-Fi or Ethernet is up under it. The phone is
         *  still on the LAN, so it counts as local; the probe keeps cellular
         *  out (iOS d6ff4843). A VPN with no LAN under it counts as local too,
         *  [tunnelOnly] (iOS 8cafc10e5). */
        fun of(
            network: Network?,
            caps: NetworkCapabilities?,
            props: LinkProperties?,
            lanUnderVpn: Boolean = false,
            hotspotSubnets: List<Ipv4Subnet> = emptyList(),
        ): NetworkSnapshot {
            if (network == null || caps == null) return offline
            val gateways = props?.routes?.filter { it.hasGateway() }?.map { it.gateway?.hostAddress ?: "" } ?: emptyList()
            return make(
                network,
                usesLan = caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET),
                usesVpn = caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN),
                lanUnderVpn = lanUnderVpn,
                iface = props?.interfaceName,
                gateways = gateways,
                hotspotSubnets = hotspotSubnets,
            )
        }

        /** [of] without the Android types, for tests. */
        fun make(
            network: Network?,
            usesLan: Boolean,
            usesVpn: Boolean,
            lanUnderVpn: Boolean,
            iface: String?,
            gateways: List<String>,
            hotspotSubnets: List<Ipv4Subnet> = emptyList(),
        ): NetworkSnapshot {
            val hasHotspot = hotspotSubnets.isNotEmpty()
            val hotspotOnly = hasHotspot && !usesLan && !usesVpn
            val tunnelOnly = usesVpn && !usesLan && !lanUnderVpn && !hasHotspot
            val local = usesLan || usesVpn || hasHotspot
            val key = when {
                hasHotspot && !usesLan && !lanUnderVpn -> {
                    val hs = listOf("hotspot") + hotspotSubnets.map { "${it.iface},${it.address}/${it.prefixLength}" }
                    if (usesVpn) (hs + listOf("tunnel") + listOfNotNull(iface)).joinToString(",")
                    else hs.joinToString(",")
                }
                tunnelOnly -> (listOf("tunnel") + listOfNotNull(iface)).joinToString(",")
                else -> (listOfNotNull(if (local) iface else null) + "gw" + gateways.sorted()).joinToString(",")
            }
            val useUnboundHotspot = hasHotspot && !usesLan && !lanUnderVpn
            return NetworkSnapshot(
                local = local,
                key = key,
                network = if (useUnboundHotspot) null else network,
                tunnelOnly = tunnelOnly,
                hotspotSubnets = hotspotSubnets,
                hotspotOnly = hotspotOnly,
                upstream = if (useUnboundHotspot) network else null,
            )
        }
    }
}

/** The default network, readable from anywhere, with changes going to one handler. */
class NetworkWatch {
    private val cm = Platform.context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
    @Volatile var current: NetworkSnapshot? = null
        private set
    @Volatile private var handler: ((NetworkSnapshot) -> Unit)? = null
    private var caps: NetworkCapabilities? = null
    private var props: LinkProperties? = null
    private var network: Network? = null

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(n: Network) = synchronized(this@NetworkWatch) {
            network = n; caps = cm.getNetworkCapabilities(n); props = cm.getLinkProperties(n); publish()
        }
        override fun onCapabilitiesChanged(n: Network, c: NetworkCapabilities) = synchronized(this@NetworkWatch) {
            network = n; caps = c; publish()
        }
        override fun onLinkPropertiesChanged(n: Network, lp: LinkProperties) = synchronized(this@NetworkWatch) {
            network = n; props = lp; publish()
        }
        override fun onLost(n: Network) = synchronized(this@NetworkWatch) {
            if (network == n) { network = null; caps = null; props = null }
            publish()
        }
    }

    /** Wi-Fi and Ethernet coming and going while they aren't the default
     *  network (see [NetworkSnapshot.besideDefault]). */
    private val lanCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(n: Network) = synchronized(this@NetworkWatch) { publish() }
        override fun onCapabilitiesChanged(n: Network, c: NetworkCapabilities) = synchronized(this@NetworkWatch) { publish() }
        override fun onLinkPropertiesChanged(n: Network, lp: LinkProperties) = synchronized(this@NetworkWatch) { publish() }
        override fun onLost(n: Network) = synchronized(this@NetworkWatch) { publish() }
    }

    init {
        runCatching { cm.registerDefaultNetworkCallback(callback) }
        runCatching {
            val request = NetworkRequest.Builder()
                .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET)
                .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                .build()
            cm.registerNetworkCallback(request, lanCallback)
        }
    }

    private fun publish() {
        val lan = lanUnderVpn()
        val beside = if (lan == null && caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) != true) lanBesideDefault() else null
        val staIfaces = buildSet {
            if (caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true || caps?.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) == true) {
                props?.interfaceName?.let { add(it) }
            }
            lan?.let { cm.getLinkProperties(it)?.interfaceName?.let { name -> add(name) } }
            beside?.let { cm.getLinkProperties(it)?.interfaceName?.let { name -> add(name) } }
        }
        val hotspots = Ipv4Subnet.activeHotspotSubnets(excludeIfaces = staIfaces)
        var s = NetworkSnapshot.of(network, caps, props, lan != null, hotspots)
        // Under a VPN the probe and the direct socket go out on the Wi-Fi
        // itself first: through the VPN a proxy app may send 192.168.x.x to
        // its server, or nowhere. The VPN is the second road (see
        // LanProbe.lanRoads), for one that keeps apps off the Wi-Fi.
        if (lan != null && s.local) s = NetworkSnapshot(true, s.key, lan, vpn = network, hotspotSubnets = hotspots)
        else if (s.tunnelOnly || (s.hotspot && caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true)) s = s.copy(vpn = network)
        else if (!s.local && beside != null) {
            // Cellular is the default, but the Wi-Fi is still up: the probe
            // and the direct socket go out on it, bound to it.
            val besideSnap = NetworkSnapshot.of(beside, cm.getNetworkCapabilities(beside), cm.getLinkProperties(beside), hotspotSubnets = hotspots)
            if (besideSnap.local) s = besideSnap.copy(besideDefault = true)
        }
        val changed = current != s || current?.network != s.network || current?.vpn != s.vpn || current?.upstream != s.upstream
        current = s
        if (changed) handler?.invoke(s)
    }

    /** Re-reads local hotspot/tethering interfaces (toggling Mobile Hotspot does
     *  not fire ConnectivityManager callbacks because the upstream stays cellular). */
    fun refresh(): NetworkSnapshot? = synchronized(this) {
        if (network != null || caps != null) publish()
        current
    }

    /** The Wi-Fi or Ethernet network up under a VPN that is the default network. */
    private fun lanUnderVpn(): Network? {
        if (caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) != true) return null
        return anyLan()
    }

    /** A Wi-Fi or Ethernet network up while something else (cellular) is the default. */
    private fun lanBesideDefault(): Network? {
        if (caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true) return null
        return anyLan()?.takeIf { it != network }
    }

    private fun anyLan(): Network? {
        @Suppress("DEPRECATION")
        return runCatching {
            cm.allNetworks.firstOrNull { n ->
                val c = cm.getNetworkCapabilities(n) ?: return@firstOrNull false
                !c.hasTransport(NetworkCapabilities.TRANSPORT_VPN) &&
                    (c.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || c.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))
            }
        }.getOrNull()
    }

    fun onChange(h: (NetworkSnapshot) -> Unit) {
        handler = h
    }

    suspend fun current(waitingUpToMs: Long): NetworkSnapshot? {
        val deadline = System.currentTimeMillis() + waitingUpToMs
        while (System.currentTimeMillis() < deadline) {
            current?.let { return it }
            delay(20)
        }
        return current
    }

    fun close() {
        runCatching { cm.unregisterNetworkCallback(callback) }
        runCatching { cm.unregisterNetworkCallback(lanCallback) }
    }
}

object LanProbe {
    /** Where the direct road goes: the host that answered, and the network to reach it on. */
    /** [tailnet]: the host is across the internet (the Mac's tailnet or public address). */
    data class Reach(val host: String, val network: Network?, val tailnet: Boolean = false, val address: String? = null) {
        /** What the direct socket dials: [address] when [host] is a name. */
        val dialHost: String get() = address ?: host
    }

    /**
     * The networks the LAN [LanCandidates.hosts] are tried on, in order: the
     * Wi-Fi under a VPN first, then the VPN itself. A VPN that doesn't allow
     * bypassing it (FlClash, Clash Meta and others, unless set otherwise)
     * lets no app socket onto the Wi-Fi below: binding one fails with EPERM,
     * and Android destroys the ones already bound when the VPN comes up. Set
     * to leave private addresses out of the tunnel, that VPN still sends
     * 192.168.x.x straight onto the LAN, the way the phone's browser
     * reaches the computer; tried only on Wi-Fi alone, the phone settled
     * on the relay at home (Discord: flyingcrp, Xiaomi + FlClash). A proxy
     * that accepts TCP for any address can't win the probe ([knock] wants
     * the computer's HTTP answer, and a fake-ip stand-in for `.local` is
     * left out); the handshake, which the pairing code authenticates,
     * turns away anything else.
     */
    fun <N> lanRoads(network: N?, vpn: N?): List<N> = listOfNotNull(network, vpn?.takeIf { it != network })

    /** The network for both the remote probe and its WebSocket. */
    fun <N> remoteRoad(network: N?, vpn: N?, upstream: N?): N? = vpn ?: network ?: upstream

    /** The first of [roads] on which [probe] finds a host, in order: a later
     *  road is tried only when every earlier one found none. */
    suspend fun <N, A> firstOnRoads(roads: List<N>, probe: suspend (N) -> A?): Pair<A, N>? {
        for (n in roads) probe(n)?.let { return it to n }
        return null
    }

    /** A tailnet address is a road through the internet, often across an
     *  ocean or through Tailscale's DERP: its TCP connect can take most of a
     *  second where a LAN host answers in a few ms, so it gets its own,
     *  longer wait (never shorter than the LAN one). */
    const val TAILNET_PROBE_TIMEOUT = 2_500L

    fun tailnetTimeout(lanTimeoutMs: Long): Long = maxOf(lanTimeoutMs, TAILNET_PROBE_TIMEOUT)

    /** The LAN [LanCandidates.hosts] over [lanRoads], and beside them the
     *  tailnet and public addresses over [NetworkSnapshot.remoteNetwork];
     *  a LAN host that answers wins. `lanOnly` leaves the internet road out
     *  (it was slower than the relay a moment ago). Why each candidate
     *  failed goes into [failures] ("host: reason"), for the log. */
    suspend fun reach(
        c: LanCandidates,
        net: NetworkSnapshot,
        timeoutMs: Long,
        lanOnly: Boolean = false,
        failures: MutableList<String>? = null,
    ): Reach? {
        val roads = if (net.local) lanRoads(net.network, net.vpn) else emptyList()
        val hotspotHosts = net.hotspotCandidates(c)
        val remote = net.remoteNetwork
        val far = mutableListOf<suspend () -> Reach?>()
        if (!lanOnly && remote != null) {
            for ((label, hosts) in listOf("tailnet" to c.tailnet, "public" to c.publicHosts)) {
                if (hosts.isEmpty()) continue
                far += {
                    val p = firstReachable(c.copy(hosts = hosts), remote, tailnetTimeout(timeoutMs))
                    if (p.answer == null) failures?.let { f -> synchronized(f) { f.addAll(p.describe(label)) } }
                    p.answer?.let { Reach(it.host, remote, tailnet = true, address = it.address) }
                }
            }
        }
        val tailnet: (suspend () -> Reach?)? = when (far.size) {
            0 -> null
            1 -> far[0]
            else -> ({ firstOf(far) })
        }
        return lanBeforeTailnet(
            lan = {
                if (hotspotHosts.isNotEmpty()) {
                    val p = firstReachableUnbound(c.copy(hosts = hotspotHosts), timeoutMs)
                    if (p.answer != null) {
                        return@lanBeforeTailnet Reach(p.answer.host, null, address = p.answer.address)
                    }
                    failures?.let { f -> synchronized(f) { f.addAll(p.describe("hotspot")) } }
                }
                firstOnRoads(roads) { n ->
                    val p = firstReachable(c, n, timeoutMs)
                    if (p.answer == null) failures?.let { f -> synchronized(f) { f.addAll(p.describe(if (roads.size > 1 && n == net.vpn) "via the VPN" else null)) } }
                    p.answer
                }?.let { (a, n) -> Reach(a.host, n, address = a.address) }
            },
            tailnet = tailnet,
        )
    }

    /** [lan] and [tailnet] at once: a LAN answer is taken as soon as it
     *  comes, a tailnet one once the LAN has none. The tailnet used to be
     *  probed only after every LAN road had timed out, and with the LAN's
     *  short wait, so away from home it lost to a relay that then failed
     *  (X: tokensflow). */
    suspend fun <R : Any> lanBeforeTailnet(lan: suspend () -> R?, tailnet: (suspend () -> R?)?): R? {
        if (tailnet == null) return lan()
        return coroutineScope {
            val far = async { tailnet() }
            val near = lan()
            if (near != null) {
                far.cancel()
                near
            } else far.await()
        }
    }

    /** The first of [probes], all run at once, to come back with an answer. */
    suspend fun <R : Any> firstOf(probes: List<suspend () -> R?>): R? = coroutineScope {
        val result = CompletableDeferred<R?>()
        val left = AtomicInteger(probes.size)
        val jobs = probes.map { p ->
            launch {
                p()?.let { result.complete(it) }
                if (left.decrementAndGet() == 0) result.complete(null)
            }
        }
        if (probes.isEmpty()) result.complete(null)
        try {
            result.await()
        } finally {
            jobs.forEach { it.cancel() }
        }
    }

    /** The host that answered, and the address it answered on (a `.local`
     *  name is dialled by that address: resolved again off the network it
     *  was found on, it may not resolve at all). */
    data class Answer(val host: String, val address: String?)

    /** One probe round: who answered, and why each of the others didn't. */
    data class Probed<A>(val answer: A?, val failures: Map<String, String>) {
        fun describe(road: String?): List<String> =
            failures.map { (h, why) -> if (road == null) "$h: $why" else "$h ($road): $why" }
    }

    /** The first candidate host that accepts a TCP connection within `timeoutMs`,
     *  all tried at once over the selected network. */
    suspend fun firstReachable(c: LanCandidates, network: Network?, timeoutMs: Long): Probed<Answer> {
        if (network == null) return Probed(null, c.hosts.associateWith { "no local network to try it on" })
        return firstAnswering(c.hosts, timeoutMs) { host -> reachable(host, c.port, network, timeoutMs) }
    }

    /** Probes hotspot subnet hosts over an unbound default socket: Android's
     *  tethering/SoftAP interface has no ConnectivityManager Network handle, and
     *  binding to the cellular Network would bypass the local hotspot route. */
    suspend fun firstReachableUnbound(c: LanCandidates, timeoutMs: Long): Probed<Answer> =
        firstAnswering(c.hosts, timeoutMs) { host -> reachableUnbound(host, c.port, timeoutMs) }

    /**
     * Runs [probe] on every host at once; the first to return [Outcome.Ok]
     * wins, as soon as it does. The others are left to finish on their own:
     * a blocking connect or a `.local` lookup can't be interrupted, and
     * waiting for them (a `coroutineScope` joins its children) let one dead
     * address, or a `.local` name the phone's resolver sat on, outlast the
     * timeout and throw away the address that had answered in 20ms. The
     * phone then took the relay while iOS, on the same Wi-Fi, went direct.
     */
    suspend fun <A> firstAnswering(hosts: List<String>, timeoutMs: Long, probe: suspend (String) -> Outcome<A>): Probed<A> {
        if (hosts.isEmpty()) return Probed(null, emptyMap())
        val failures = ConcurrentHashMap<String, String>()
        val winner = CompletableDeferred<A?>()
        val left = AtomicInteger(hosts.size)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        for (host in hosts) {
            scope.launch {
                val o = try {
                    probe(host)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    Outcome.Failed(describe(e, timeoutMs))
                }
                when (o) {
                    is Outcome.Ok -> winner.complete(o.value)
                    is Outcome.Failed -> failures[host] = o.why
                }
                if (left.decrementAndGet() == 0) winner.complete(null)
            }
        }
        val answer = try {
            withTimeoutOrNull(timeoutMs) { winner.await() }
        } finally {
            // Also when the caller gave up on this round (a LAN host beat the tailnet).
            scope.cancel()
        }
        val why = LinkedHashMap<String, String>()
        if (answer == null) for (h in hosts) why[h] = failures[h] ?: "no answer in ${timeoutMs}ms"
        return Probed(answer, why)
    }

    sealed class Outcome<out A> {
        class Ok<A>(val value: A) : Outcome<A>()
        class Failed(val why: String) : Outcome<Nothing>()
    }

    private val errnoRe = Regex("""\b(E[A-Z]{3,})\b""")

    /** A probe failure in a few words: the errno when there is one. */
    fun describe(e: Throwable, timeoutMs: Long): String = when (e) {
        is SocketTimeoutException -> "no answer in ${timeoutMs}ms"
        is UnknownHostException -> "name not resolved"
        is SecurityException -> "not allowed (${e.message ?: "SecurityException"})"
        else -> {
            val m = e.message.orEmpty()
            val errno = errnoRe.find(m)?.groupValues?.get(1)
            errno ?: m.ifEmpty { e.javaClass.simpleName }
        }
    }

    private suspend fun reachable(host: String, port: Int, network: Network, timeoutMs: Long): Outcome<Answer> = withContext(Dispatchers.IO) {
        val addr = network.getAllByName(host).firstOrNull() ?: return@withContext Outcome.Failed("name not resolved")
        if (isProxyStandIn(addr)) return@withContext Outcome.Failed("resolved to ${addr.hostAddress}, a proxy's stand-in address")
        network.socketFactory.createSocket().use { s ->
            knock(s, InetSocketAddress(addr, port), host, timeoutMs.toInt())?.let { return@withContext Outcome.Failed(it) }
        }
        Outcome.Ok(Answer(host, addr.hostAddress?.takeIf { it != host }))
    }

    private suspend fun reachableUnbound(host: String, port: Int, timeoutMs: Long): Outcome<Answer> = withContext(Dispatchers.IO) {
        val addr = InetAddress.getAllByName(host).firstOrNull() ?: return@withContext Outcome.Failed("name not resolved")
        if (isProxyStandIn(addr)) return@withContext Outcome.Failed("resolved to ${addr.hostAddress}, a proxy's stand-in address")
        SocketFactory.getDefault().createSocket().use { s ->
            knock(s, InetSocketAddress(addr, port), host, timeoutMs.toInt())?.let { return@withContext Outcome.Failed(it) }
        }
        Outcome.Ok(Answer(host, addr.hostAddress?.takeIf { it != host }))
    }

    /**
     * Whether [addr] is one a proxy's DNS hands out in place of the real
     * one (Clash/mihomo, FlClash, Surge "fake-ip": 198.18.0.0/15). Through
     * such a VPN `<computer>.local` came back as 198.18.x.x, which the
     * proxy's TUN accepted at once: it won the probe over the computer's
     * real 192.168.x.x, failed the handshake, and the phone stayed on the
     * relay (Discord: flyingcrp, FlClash).
     */
    fun isProxyStandIn(addr: java.net.InetAddress): Boolean {
        val b = addr.address
        if (b.size != 4) return false
        return (b[0].toInt() and 0xff) == 198 && (b[1].toInt() and 0xfe) == 18
    }

    /**
     * Connects [socket] and asks the computer's LAN server for a page it
     * answers with a 404. A connect alone proves nothing under a VPN: a
     * proxy app's TUN completes the TCP handshake for any address before
     * it tries to reach it, so every candidate "answered" at once and the
     * race went to whichever came first, often one that isn't the computer.
     * Only Alma's server, or a proxy that really reaches it, answers HTTP.
     * Null when it did; otherwise why not, for the log.
     */
    fun knock(socket: java.net.Socket, address: InetSocketAddress, host: String, timeoutMs: Int): String? {
        socket.connect(address, timeoutMs)
        socket.soTimeout = timeoutMs
        val h = if (host.contains(':') && !host.startsWith("[")) "[$host]" else host
        socket.getOutputStream().apply {
            write("GET $KNOCK_PATH HTTP/1.1\r\nHost: $h:${address.port}\r\nConnection: close\r\n\r\n".toByteArray(Charsets.US_ASCII))
            flush()
        }
        val head = ByteArray(5)
        var got = 0
        val input = socket.getInputStream()
        while (got < head.size) {
            val n = input.read(head, got, head.size - got)
            if (n < 0) break
            got += n
        }
        if (got == head.size && String(head, Charsets.US_ASCII) == "HTTP/") return null
        return if (got == 0) "connected, then closed without an answer (a VPN's proxy?)" else "connected, but not Alma's server answering"
    }

    /** Any path the LAN server isn't upgrading answers 404 (lan-direct-server.ts). */
    private const val KNOCK_PATH = "/__alma_e2e__"
}

/** A window during which a tunnel close is the tunnel changing roads on purpose. */
class RouteSwitchMarker {
    private val until = AtomicLong(0)
    fun mark(forMs: Long) = until.set(System.currentTimeMillis() + forMs)
    val active: Boolean get() = System.currentTimeMillis() < until.get()
}

package me.yetone.alma.relay

/**
 * LAN hosts always win over the relay. A tailnet address is a road through
 * the internet, often relayed by Tailscale's DERP far from home, and can be
 * slower than Alma's relay: it is taken only when its round trip (the
 * handshake's hi → hi, the same measure the relay's dial gives) is no slower
 * than the relay's, and left again only when the relay is clearly faster, so
 * two close roads don't flap.
 */
object RouteChoice {
    /** The tailnet must be this much slower than the relay before the tunnel leaves it. */
    const val SWITCH_BACK_MARGIN = 1.3

    /** Take the tailnet over the relay? Unmeasured relay: yes, as before (the
     *  check on the tailnet road measures it and moves if it must). */
    fun preferTailnet(tailnetRttMs: Long, relayRttMs: Long?): Boolean =
        relayRttMs == null || tailnetRttMs <= relayRttMs

    /** On the tailnet: is the relay faster by more than the margin? */
    fun relayClearlyFaster(directRttMs: Long, relayRttMs: Long): Boolean =
        directRttMs > relayRttMs * SWITCH_BACK_MARGIN
}

/** Shared by the ready relay's direct check and its fallback on failure.
 *  Keep stale LAN names and private IPs off cellular. When tethering,
 *  only hosts on the phone's own hotspot subnet are local. */
fun NetworkSnapshot.probeCandidates(c: LanCandidates, remoteAvailable: Boolean): LanCandidates? {
    if (local && !hotspotOnly) return c
    val hosts = hotspotCandidates(c)
    if (hosts.isEmpty() && (!remoteAvailable || c.remote.isEmpty())) return null
    return c.copy(hosts = hosts)
}

/**
 * The relay failed on a connect that raced no direct dial. The memories
 * that kept the direct road out of the race (the relay was the road last
 * time, direct failed a moment ago, the tailnet was slower than the relay, a
 * VPN on cellular) choose between two roads; with the relay down only one is
 * left, so only the Settings switches count. Before this a relay that
 * failed at once ended the connect without the tailnet ever being tried
 * (X: tokensflow, iOS "relay failed in 28ms").
 */
object RelayFallback {
    data class Plan(val candidates: LanCandidates, val lanOnly: Boolean)

    fun plan(net: NetworkSnapshot?, c: LanCandidates?, allowsDirect: Boolean, allowsTailnet: Boolean): Plan? {
        if (!allowsDirect || net == null || c == null) return null
        // "Skip Tailscale" drops the tailnet; the Mac's public addresses stay.
        val allowed = if (allowsTailnet) c else c.withoutTailnet()
        if (allowed.hosts.isEmpty() && allowed.remote.isEmpty()) return null
        val candidates = net.probeCandidates(allowed, remoteAvailable = net.remoteNetwork != null) ?: return null
        return Plan(candidates, lanOnly = false)
    }
}

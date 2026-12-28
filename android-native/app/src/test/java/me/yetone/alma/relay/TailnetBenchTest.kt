package me.yetone.alma.relay

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** A tailnet that keeps failing is left out longer each time (same as iOS TailnetBenchTests). */
class TailnetBenchTest {
    @Test fun eachFailureInARowWaitsLonger() {
        val b = TailnetBench()
        assertFalse(b.benched(0))
        b.strike(0)
        assertTrue(b.benched(299_999))
        assertFalse(b.benched(300_000))
        b.strike(400_000, lived = 60_000)
        assertTrue(b.benched(400_000 + 899_999))
        assertFalse(b.benched(400_000 + 900_000))
        b.strike(2_000_000)
        b.strike(2_000_000)
        assertEquals(4, b.strikes)
        assertTrue("capped at the last step", b.benched(2_000_000 + 3_599_999))
        assertFalse(b.benched(2_000_000 + 3_600_000))
    }

    @Test fun aLinkThatHeldUpStartsOver() {
        val b = TailnetBench()
        b.strike(0); b.strike(0)
        b.strike(0, lived = TailnetBench.HEALTHY_AFTER)
        assertEquals(1, b.strikes)
        assertFalse(b.benched(300_000))
    }

    @Test fun preferenceGatesTheRoads() {
        assertTrue(RoutePreference.Automatic.allowsTailnet)
        assertTrue(RoutePreference.NoTailnet.allowsDirect)
        assertFalse(RoutePreference.NoTailnet.allowsTailnet)
        assertFalse(RoutePreference.RelayOnly.allowsDirect)
        assertTrue(RoutePreference.RelayOnly.allowsRelay)
        assertTrue(RoutePreference.Automatic.allowsRelay)
    }

    /** The tailnet list holds the computer's addresses on other virtual
     *  networks too; only Tailscale's are called Tailscale (X: databottle). */
    @Test
    fun roadNamesTheNetwork() {
        for (host in listOf(null, "100.64.0.1", "100.101.7.3", "100.127.255.254", "mac.tail12ab.ts.net", "Mac.Tail12ab.TS.net."))
            assertEquals(host, DirectRoad.Tailscale, DirectRoad.ofTailnet(host))
        for (host in listOf("10.126.126.3", "10.147.17.5", "100.128.0.1", "100.64.0", "desk.lan", "ts.net.example.com", "100.64.0.300"))
            assertEquals(host, DirectRoad.Vpn, DirectRoad.ofTailnet(host))
    }

    /** "Tailscale only" dials the Mac's tailnet addresses and nothing else:
     *  no LAN host, no public address, never the relay (Discord: wk_apollo). */
    @Test fun tailscaleOnlyKeepsTheTailnetAlone() {
        assertTrue(RoutePreference.TailnetOnly.allowsDirect)
        assertTrue(RoutePreference.TailnetOnly.allowsTailnet)
        assertFalse(RoutePreference.TailnetOnly.allowsRelay)
        val c = LanCandidates(23001, listOf("192.168.1.5"), listOf("100.101.1.2", "mac.tail1.ts.net"), listOf("203.0.113.9"))
        assertEquals(LanCandidates(23001, emptyList(), listOf("100.101.1.2", "mac.tail1.ts.net"), emptyList()), c.tailnetAlone())
        assertEquals(null, LanCandidates(23001, listOf("192.168.1.5")).tailnetAlone())
    }
}

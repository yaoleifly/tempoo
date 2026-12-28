package me.yetone.alma.relay

import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** Which network the LAN-direct probe goes out on (Discord: flyingcrp, FlClash on a Xiaomi). */
class LanRoadsTest {
    private val wifi = "wlan0"
    private val vpn = "tun0"

    @Test fun underAVpnTheWifiComesFirstThenTheVpn() {
        assertEquals(listOf(wifi, vpn), LanProbe.lanRoads(wifi, vpn))
    }

    @Test fun aVpnOnCellularOrWifiAloneIsOneRoad() {
        // VPN on cellular: the snapshot's network is the VPN itself.
        assertEquals(listOf(vpn), LanProbe.lanRoads(vpn, vpn))
        assertEquals(listOf(wifi), LanProbe.lanRoads(wifi, null))
        assertEquals(listOf(vpn), LanProbe.lanRoads(null, vpn))
        assertEquals(emptyList<String>(), LanProbe.lanRoads<String>(null, null))
    }

    @Test fun aTailnetCanBeRoutedWithoutAnAndroidVpn() {
        val cell = "rmnet0"
        assertEquals(cell, LanProbe.remoteRoad(cell, null, null))
        assertEquals(wifi, LanProbe.remoteRoad(wifi, null, null))
        assertEquals(vpn, LanProbe.remoteRoad(wifi, vpn, null))
        assertEquals(cell, LanProbe.remoteRoad(null, null, cell))
        assertNull(LanProbe.remoteRoad<String>(null, null, null))
    }

    @Test fun aVpnThatKeepsAppsOffTheWifiStillReachesTheLanThroughItself() = runBlocking {
        // FlClash with "bypass private addresses": binding to the Wi-Fi fails
        // (EPERM), while the tunnel sends 192.168.1.12 straight onto the LAN.
        val tried = mutableListOf<String>()
        val r = LanProbe.firstOnRoads(LanProbe.lanRoads(wifi, vpn)) { n ->
            tried += n
            if (n == vpn) "192.168.1.12" else null
        }
        assertEquals("192.168.1.12" to vpn, r)
        assertEquals(listOf(wifi, vpn), tried)
    }

    @Test fun theWifiAnsweringKeepsTheProbeOffTheVpn() = runBlocking {
        val tried = mutableListOf<String>()
        val r = LanProbe.firstOnRoads(LanProbe.lanRoads(wifi, vpn)) { n -> tried += n; "192.168.1.12" }
        assertEquals("192.168.1.12" to wifi, r)
        assertEquals(listOf(wifi), tried)
    }

    @Test fun noRoadAnsweringIsTheRelay() = runBlocking {
        assertNull(LanProbe.firstOnRoads(LanProbe.lanRoads(wifi, vpn)) { null })
    }
}

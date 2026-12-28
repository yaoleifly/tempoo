package me.yetone.alma.app

import me.yetone.alma.R
import org.junit.Assert.assertEquals
import org.junit.Test

class LiveUpdateMarkTest {
    @Test
    fun aBlackIslandGetsTheWhiteDrawing() {
        assertEquals(R.drawable.ic_stat_alma_live, LiveUpdate.mark("OnePlus"))
        assertEquals(R.drawable.ic_stat_alma_live, LiveUpdate.mark("samsung"))
    }

    @Test
    fun xiaomisIslandAndCardShareTheOutlines() {
        assertEquals(R.drawable.ic_stat_alma_line, LiveUpdate.mark("Xiaomi"))
    }

    @Test
    fun onlyXiaomisLiveUpdateLeavesOutFields() {
        assertEquals(true, LiveUpdate.hidesFields("Xiaomi", 36))
        assertEquals("before Android 16 it is an ordinary notification", false, LiveUpdate.hidesFields("Xiaomi", 35))
        assertEquals(false, LiveUpdate.hidesFields("OnePlus", 36))
    }

    @Test
    fun aPixelsLightChipKeepsTheDarkOne() {
        assertEquals(R.drawable.ic_stat_alma, LiveUpdate.mark("Google"))
        assertEquals(R.drawable.ic_stat_alma, LiveUpdate.mark("google"))
    }
}

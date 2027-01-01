package me.yetone.alma.artifacts

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The picture's room on the full page, one calculation for every layout
 *  (iOS: ScreenPictureAreaTests). */
class ScreenPictureAreaTest {
    /** The page is what the top bar leaves: the picture at its top (the
     *  bar's bottom edge), never under the bar. */
    @Test
    fun uprightPhoneGetsThePictureAtThePagesTopAndAPadBelow() {
        val s = ScreenPictureArea.shaped(412f, 640f, 1.6f)!!
        assertEquals(0f, s.pictureTop, 0.01f)
        assertEquals(257f, s.pictureHeight, 0.01f)
        assertEquals(269f, s.belowTop, 0.01f)
        assertEquals(359f, s.padHeight!!, 0.01f)
    }

    @Test
    fun noPadWhenTheRoomBelowIsTooShort() {
        assertNull(ScreenPictureArea.shaped(915f, 300f, 1.6f))
        // 100 + 12 + 139 + 12
        assertNull(ScreenPictureArea.shaped(160f, 263f, 1.6f))
        assertNotNull(ScreenPictureArea.shaped(160f, 264f, 1.6f))
    }

    @Test
    fun noPadWithoutAShape() {
        assertNull(ScreenPictureArea.shaped(412f, 640f, 0f))
        assertNull(ScreenPictureArea.shaped(0f, 640f, 1.6f))
    }

    /** Fitting the phone the picture starts at the top bar's bottom: the
     *  Mac's display is made at what shows, so the bar covers none of it
     *  (the top bar over the Mac's menu bar, 2026-11-30). */
    @Test
    fun fittingThePhoneThePictureTakesThePageFromTheBarDownToTheLeastPad() {
        val s = ScreenPictureArea.fitted(412f, 700f, 700f, 80f)!!
        assertEquals(80f, s.pictureTop, 0.01f)
        assertEquals(700f - 12f - 140f - 12f - 80f, s.pictureHeight, 0.01f)
        assertEquals(s.pictureTop + s.pictureHeight + 12f, s.belowTop, 0.01f)
        assertEquals(140f, s.padHeight!!, 0.01f)
    }

    @Test
    fun fittingTheKeyboardCoversThePadNotThePicture() {
        val up = ScreenPictureArea.fitted(412f, 400f, 700f, 80f)!!
        assertEquals(ScreenPictureArea.fitted(412f, 700f, 700f, 80f)!!.pictureHeight, up.pictureHeight, 0.01f)
        assertNull(up.padHeight)
    }

    /** A pad is its least height or not there: the keys bar over a pad laid
     *  out to the bar-less room left a sliver (iOS photo, 2026-11-29). */
    @Test
    fun fittingNeverASliverOfAPad() {
        for (h in 250..700) {
            val s = ScreenPictureArea.fitted(466f, h.toFloat(), 700f, 80f)!!
            s.padHeight?.let { assertTrue(it >= ScreenPictureArea.MIN_PAD) }
        }
    }

    @Test
    fun fittingNoSplitWithoutRoom() {
        assertNull(ScreenPictureArea.fitted(412f, 250f, 250f, 0f))
        assertNull(ScreenPictureArea.fitted(20f, 700f, 700f, 0f))
    }

    /** Half folded: the lid from the top bar's bottom edge down to the
     *  fold, the keys below it; the bar never over the lid (iOS photo, the
     *  bar over Chrome's tabs, 2026-11-29 21:45). */
    @Test
    fun halfFoldedTheLidRunsFromTheBarsBottomToTheFold() {
        val lid = ScreenPictureArea.lid(barBottom = 66f, foldTop = 420f, foldBottom = 432f)
        assertEquals(66f, lid.pictureTop, 0.01f)
        assertEquals(420f - 66f, lid.pictureHeight, 0.01f)
        assertEquals(432f, lid.belowTop, 0.01f)
        assertNull(lid.padHeight)
        // However tall the bar's band (a status bar, a cutout), the lid is
        // under it and never past the fold.
        for (bar in 0..500 step 5) {
            val l = ScreenPictureArea.lid(bar.toFloat(), 420f, 432f)
            assertTrue(l.pictureTop >= bar)
            assertTrue(l.pictureTop + l.pictureHeight <= maxOf(420f, bar.toFloat()) + 0.01f)
            assertTrue(l.belowTop >= l.pictureTop + l.pictureHeight)
        }
    }

    // The keys-and-trackpad panel (iOS: ScreenPictureAreaTests). The
    // phone's keyboard came up over the pad and the pad went: there was
    // never a keyboard and a trackpad at once (a user's email, 2026-12-30).

    /** Fitting the phone the pad takes two fifths of what it shares with
     *  the picture; the keys sit between them. */
    @Test
    fun panelFittingThePhoneSharesThePictureAndThePadAroundTheKeys() {
        val a = ScreenPictureArea.stacked(402f, 0f, 796f, 205f, null)!!
        assertEquals(0f, a.pictureTop, 0.01f)
        assertEquals(338f, a.pictureHeight, 0.01f)
        assertEquals(346f, a.keysTop!!, 0.01f)
        assertEquals(559f, a.belowTop, 0.01f)
        assertEquals(225f, a.padHeight!!, 0.01f)
    }

    @Test
    fun panelKeepsTheMacsShapeAcrossTheTop() {
        val a = ScreenPictureArea.stacked(402f, 0f, 796f, 205f, 1.6f)!!
        assertEquals(251f, a.pictureHeight, 0.01f)
        assertEquals(259f, a.keysTop!!, 0.01f)
        assertEquals(472f, a.belowTop, 0.01f)
        assertEquals(312f, a.padHeight!!, 0.01f)
        // The pad always ends 12 above the keys row where it rests.
        for (floor in 500..900 step 7) {
            val s = ScreenPictureArea.stacked(402f, 30f, floor.toFloat(), 205f, 1.6f) ?: continue
            assertTrue(s.pictureTop >= 30f)
            assertTrue(s.pictureHeight >= 100f)
            assertTrue(s.padHeight!! >= ScreenPictureArea.MIN_PAD)
            assertTrue(s.belowTop + s.padHeight!! <= floor - ScreenPictureArea.GAP + 0.01f)
            assertTrue(s.keysTop!! + 205f < s.belowTop)
        }
    }

    /** Too short for a picture of 100 and a pad of 140: the page as it was. */
    @Test
    fun panelNeedsRoomForAllThree() {
        assertNull(ScreenPictureArea.stacked(402f, 0f, 470f, 205f, null))
        assertNull(ScreenPictureArea.stacked(402f, 0f, 470f, 205f, 1.6f))
        val a = ScreenPictureArea.stacked(402f, 0f, 500f, 205f, null)!!
        assertEquals(127f, a.pictureHeight, 0.01f)
        assertEquals(ScreenPictureArea.MIN_PAD, a.padHeight!!, 0.01f)
        assertNull(ScreenPictureArea.stacked(402f, 0f, 796f, 0f, null))
    }

    /** The phone's keyboard up: the pad in the keys' place down to the
     *  keys bar over it, while it is a pad's height; never outside the panel. */
    @Test
    fun panelPadOverThePhonesKeyboard() {
        val a = ScreenPictureArea.stacked(402f, 0f, 796f, 205f, 1.6f)!!
        val keysTop = a.keysTop!!
        assertEquals(kotlin.math.floor(450f - ScreenPictureArea.GAP - keysTop), a.typingPad(450f)!!, 0.01f)
        val low = keysTop + ScreenPictureArea.GAP + ScreenPictureArea.TYPING_MIN_PAD
        assertEquals(ScreenPictureArea.TYPING_MIN_PAD, a.typingPad(low)!!, 0.01f)
        assertNull(a.typingPad(low - 1f))
        assertNull(ScreenPictureArea.shaped(402f, 796f, 1.6f)!!.typingPad(600f))
    }

    /** A phone keyboard's rows, 30 to 38 dp; five, no function row, strip or dock. */
    @Test
    fun panelKeysAreAPhoneKeyboards() {
        assertEquals(37f, ScreenLaptopMetrics.panelKeyHeight(874f), 0.01f)
        assertEquals(30f, ScreenLaptopMetrics.panelKeyHeight(568f), 0.01f)
        assertEquals(38f, ScreenLaptopMetrics.panelKeyHeight(1000f), 0.01f)
        val m = ScreenLaptopMetrics.panel(402f, 37f)
        assertEquals(false, m.function)
        assertEquals(205f, m.keysHeight, 0.01f)
        assertEquals(394f, m.keyboardWidth, 0.01f)
        assertEquals(0f, m.strip, 0.01f)
        assertEquals(0f, m.dock, 0.01f)
    }
}

package me.yetone.alma.artifacts

import androidx.compose.ui.geometry.Size
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** "Fit to phone screen": what the phone tells the Mac, and when (iOS: ScreenPhoneFitTests). */
class ScreenPhoneFitTest {
    private val phone = Size(393f, 852f)

    @Test fun turnedOnAsksOnceForTheStageShape() {
        val f = ScreenPhoneFit()
        // The stage isn't laid out yet: nothing to ask for.
        assertNull(f.ask(on = true, offered = true))
        f.canvas = phone
        assertEquals(ScreenPhoneFit.Ask(phone), f.ask(on = true, offered = true))
        // Every status after it: asked already.
        assertNull(f.ask(on = true, offered = true))
        assertNull(f.ask(on = true, offered = true))
    }

    @Test fun turnedOffSaysSoOnceAndNeverIfItWasNeverOn() {
        val f = ScreenPhoneFit().apply { canvas = phone }
        assertNull(f.ask(on = false, offered = true))
        assertEquals(ScreenPhoneFit.Ask(phone), f.ask(on = true, offered = true))
        assertEquals(ScreenPhoneFit.Ask(null), f.ask(on = false, offered = true))
        assertNull(f.ask(on = false, offered = true))
    }

    /** The keyboard up takes the room's bottom: the Mac's display keeps
     *  its shape, and gets the room's again only if it is another once the
     *  keyboard is down (iOS: testTheKeyboardNeverReshapes). */
    @Test fun theKeyboardNeverReshapes() {
        val f = ScreenPhoneFit().apply { canvas = phone }
        assertEquals(ScreenPhoneFit.Ask(phone), f.ask(on = true, offered = true))
        f.keyboardUp = true
        f.canvas = Size(393f, 520f)
        assertNull(f.ask(on = true, offered = true))
        // Turned while it is up: another shape, told.
        f.canvas = Size(852f, 200f)
        assertEquals(ScreenPhoneFit.Ask(Size(852f, 200f)), f.ask(on = true, offered = true))
        f.canvas = Size(852f, 393f)
        assertNull(f.ask(on = true, offered = true))
        f.keyboardUp = false
        assertEquals(ScreenPhoneFit.Ask(Size(852f, 393f)), f.ask(on = true, offered = true))
        // Up and down with nothing else changed: nothing told.
        f.keyboardUp = true
        f.canvas = Size(852f, 150f)
        assertNull(f.ask(on = true, offered = true))
        f.keyboardUp = false
        f.canvas = Size(852f, 393f)
        assertNull(f.ask(on = true, offered = true))
        // Switched off while it is up: told.
        f.keyboardUp = true
        assertEquals(ScreenPhoneFit.Ask(null), f.ask(on = false, offered = true))
    }

    @Test fun aNewSocketAsksAgain() {
        val f = ScreenPhoneFit().apply { canvas = phone }
        f.ask(on = true, offered = true)
        f.sent = null // reconnected: the Mac took the display away when the old socket went
        assertEquals(ScreenPhoneFit.Ask(phone), f.ask(on = true, offered = true))
    }

    @Test fun aMacThatCantIsNeverAsked() {
        val f = ScreenPhoneFit().apply { canvas = phone }
        assertNull(f.ask(on = true, offered = false))
        assertNull(f.sent)
    }

    @Test fun theKeyboardDoesNotReshapeTheMacsDisplay() {
        var c = ScreenPhoneFit.steady(null, Size(393.4f, 852f))
        assertEquals(phone, c)
        c = ScreenPhoneFit.steady(c, Size(393f, 520f)) // the keyboard came up
        assertEquals(phone, c)
        c = ScreenPhoneFit.steady(c, Size(852f, 393f)) // turned
        assertEquals(Size(852f, 393f), c)
    }

    @Test fun theOldShapeHoldsUntilAFrameOfTheNewOne() {
        val mac = Size(1512f, 982f)
        val vd = Size(786f, 1704f)
        assertTrue(ScreenPhoneFit.reshapes(mac, vd))
        assertFalse(ScreenPhoneFit.reshapes(mac, mac))
        assertFalse(ScreenPhoneFit.reshapes(Size.Zero, vd))
        assertFalse(ScreenPhoneFit.drawn(3024, 1964, vd))
        assertTrue(ScreenPhoneFit.drawn(1572, 3408, vd))
        assertTrue(ScreenPhoneFit.drawn(786, 1702, vd))
    }

    @Test fun theHelpersGivingUpIsSaidInThePhonesWords() {
        assertTrue(ScreenPhoneFit.reasonText("this Mac's screen is another app's virtual display (a remote-desktop tool's, perhaps); a display of Alma's beside it can make that app drop it").startsWith("The Mac's Alma is too old"))
        assertTrue(ScreenPhoneFit.reasonText("this Mac keeps making the phone's display its main one: put back beside the main display 3 times, undone each time (another app, such as a remote-desktop tool, rearranges the displays); the Mac's own display is shown").startsWith("Something on the Mac kept making"))
        assertTrue(ScreenPhoneFit.reasonText("display 7: CGVirtualDisplay failed").endsWith("CGVirtualDisplay failed"))
    }

    @Test fun thePageOnTopSaysTheShapeAndHandsItBack() {
        val f = ScreenPhoneFit()
        val tab = Any(); val page = Any()
        assertEquals(Size(393f, 640f), f.note(Size(393.2f, 640f), tab))
        assertEquals(Size(393f, 300f), f.note(Size(393f, 300f), page)) // the full page, picture over the pad
        // The tab's stage under it moving (the keyboard) changes nothing.
        assertNull(f.note(Size(393f, 600f), tab))
        assertEquals(Size(393f, 300f), f.canvas)
        // The page closed: the tab's shape, as it is now.
        assertEquals(Size(393f, 600f), f.drop(page))
    }

    @Test fun aStageUnderThePageTellsNothing() {
        val f = ScreenPhoneFit()
        val tab = Any(); val page = Any()
        f.note(Size(393f, 640f), tab)
        f.drop(tab) // the page came up over it
        assertEquals(Size(466f, 500f), f.note(Size(466f, 500f), page))
        assertNull(f.drop(page)) // nothing left to say
        assertEquals(Size(393f, 640f), f.note(Size(393f, 640f), tab))
    }

    @Test fun tinyRoomsAreIgnored() {
        val f = ScreenPhoneFit()
        assertNull(f.note(Size(99f, 640f), Any()))
        assertNull(f.canvas)
    }

    @Test fun foldingOverAndOverWaitsForTheHandToRest() {
        val f = ScreenPhoneFit()
        f.canvas = phone
        // Nothing made lately: told a moment after a change.
        assertEquals(ScreenPhoneFit.CALM_HOLD_MS, f.hold(0))
        assertEquals(ScreenPhoneFit.Ask(phone), f.ask(on = true, offered = true, nowMs = 0))
        // A new shape a second after the Mac made a display: it holds a while.
        assertEquals(ScreenPhoneFit.BUSY_HOLD_MS, f.hold(1000))
        // Still on the move after that, though the display is older: still.
        assertEquals(ScreenPhoneFit.BUSY_HOLD_MS, f.hold(4500))
        // The hand still for a few seconds: a moment again.
        assertEquals(ScreenPhoneFit.CALM_HOLD_MS, f.hold(9000))
        // Turning it off makes no display: it doesn't count.
        assertEquals(ScreenPhoneFit.Ask(null), f.ask(on = false, offered = true, nowMs = 9500))
        assertEquals(ScreenPhoneFit.CALM_HOLD_MS, f.hold(10000))
    }

    /** The Duo on mac2 (iOS e2e, 2026-11-29): folded into the laptop and held
     *  8s, then opened and folded five times a second apart, left folded.
     *  The Mac made 13 displays for it; it should make one per rest. */
    @Test fun theDuoFoldedFiveTimesMakesADisplayPerRest() {
        val tab = Size(450f, 389f); val sides = Size(382f, 678f)
        val lid = Size(382f, 334f); val flat = Size(466f, 678f)
        val trace = mutableListOf(0L to tab, 11000L to sides, 11100L to lid, 20000L to sides, 20380L to flat)
        var t = 21700L
        repeat(5) {
            trace += listOf(t to sides, t + 300 to lid); t += 1650
            trace += listOf(t to sides, t + 380 to flat); t += 1650
        }
        trace += listOf(t to sides, t + 300 to lid)
        val told = replay(trace)
        assertEquals(listOf(tab, lid, flat, lid), told.map { it.second })
        assertTrue(told.last().first > t + 300 + 2900)
    }

    /** Plays shapes through ScreenPhoneFit as ScreenLiveModel does (the first
     *  at once, each later one after its hold, a newer one starting the hold
     *  again), on a made-up clock: what the Mac was told, and when. */
    private fun replay(trace: List<Pair<Long, Size>>): List<Pair<Long, Size>> {
        val f = ScreenPhoneFit(); val stage = Any()
        val told = mutableListOf<Pair<Long, Size>>()
        var due: Long? = null
        fun fire(at: Long) { f.ask(on = true, offered = true, nowMs = at)?.size?.let { told += at to it } }
        for ((at, size) in trace) {
            due?.let { if (it <= at) { fire(it); due = null } }
            val first = f.canvas == null
            f.note(size, stage) ?: continue
            if (first) { fire(at); continue }
            due = at + f.hold(at)
        }
        due?.let { fire(it) }
        return told
    }

    @Test
    fun theDisplaySizeKeepsTheShapeWithMoreRoom() {
        val lid = Size(466f, 526f)
        assertEquals(lid, ScreenFitSize.Larger.points(lid))
        assertEquals(Size(606f, 684f), ScreenFitSize.Balanced.points(lid))
        assertEquals(Size(746f, 842f), ScreenFitSize.More.points(lid))
        // A big tablet stays within the Mac's 4096-pixel display at 2×.
        assertEquals(Size(2000f, 1500f), ScreenFitSize.More.points(Size(1376f, 1032f)))
        // A new size is a new ask for the same canvas.
        val f = ScreenPhoneFit().apply { canvas = lid }
        assertEquals(ScreenPhoneFit.Ask(lid), f.ask(on = true, offered = true, size = ScreenFitSize.Larger))
        assertEquals(ScreenPhoneFit.Ask(Size(606f, 684f)), f.ask(on = true, offered = true, size = ScreenFitSize.Balanced))
        assertNull(f.ask(on = true, offered = true, size = ScreenFitSize.Balanced))
    }

    /** The `?fit=` a new socket asks with before its stage has said its room:
     *  the room last noted in a window of the same size, never another's. */
    @Test fun remembersTheStageRoomPerWindowSize() {
        val window = androidx.compose.ui.unit.IntSize(411, 914)
        assertEquals(Size(395f, 800f), parseFitCanvas("395x800@411x914", window))
        // Turned, or another window (split screen): not this room.
        assertNull(parseFitCanvas("395x800@914x411", window))
        assertNull(parseFitCanvas(null, window))
        assertNull(parseFitCanvas("garbage", window))
        assertNull(parseFitCanvas("20x800@411x914", window))
    }

    /** Each window keeps its own room: a fold closed and opened, turned.
     *  One kept only the last, and each fold's first socket asked with
     *  nothing, showing the computer's own screen first. */
    @Test fun remembersARoomForEachWindow() {
        val folded = androidx.compose.ui.unit.IntSize(411, 914)
        val open = androidx.compose.ui.unit.IntSize(841, 701)
        val turned = androidx.compose.ui.unit.IntSize(914, 411)
        // The old single entry still reads.
        var v = withFitCanvas("395x800@411x914", Size(825f, 650f), open)
        assertEquals("825x650@841x701;395x800@411x914", v)
        assertEquals(Size(395f, 800f), parseFitCanvas(v, folded))
        assertEquals(Size(825f, 650f), parseFitCanvas(v, open))
        assertNull(parseFitCanvas(v, turned))
        // A window noted again takes the front, once.
        v = withFitCanvas(v, Size(395f, 780f), folded)
        assertEquals("395x780@411x914;825x650@841x701", v)
        // A bad entry goes; the oldest go past the cap.
        v = withFitCanvas("garbage;$v", Size(880f, 380f), turned)
        assertEquals("880x380@914x411;395x780@411x914;825x650@841x701", v)
        for (w in 1..10) v = withFitCanvas(v, Size(300f, 300f + w), androidx.compose.ui.unit.IntSize(320, 600 + w))
        assertEquals(ScreenFitPhone.REMEMBERED_WINDOWS, v.split(";").size)
        assertEquals(Size(300f, 310f), parseFitCanvas(v, androidx.compose.ui.unit.IntSize(320, 610)))
        assertNull(parseFitCanvas(v, folded))
    }
}

package me.yetone.alma.design

import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import me.yetone.alma.agents.herdrSendFlies
import me.yetone.alma.chat.sendFlies
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** A send's words fly to their bubble, which hides only while they do. */
class SendFlightTest {
    private val field = SendFlightOrigin().apply { rect = Rect(20f, 900f, 300f, 940f) }

    @Test fun theRowItClaimsHidesUntilItLands() {
        val f = SendFlight()
        f.start("hello", field)
        assertFalse(f.hides("optimistic-1"))
        f.claim("optimistic-1", "hello")
        assertTrue(f.hides("optimistic-1"))
        assertFalse(f.hides("optimistic-2"))
        f.report("optimistic-1", Rect(200f, 400f, 330f, 444f))
        assertEquals(Rect(200f, 400f, 330f, 444f), f.target)
        f.land(f.launch!!.id)
        assertFalse(f.hides("optimistic-1"))
        assertNull(f.target)
    }

    @Test fun otherWordsOrASecondRowNeverClaimIt() {
        val f = SendFlight()
        f.start("hello", field)
        f.claim("optimistic-1", "something else")
        assertNull(f.key)
        f.claim("optimistic-1", "hello")
        f.claim("optimistic-2", "hello")
        assertEquals("optimistic-1", f.key)
    }

    @Test fun anOldFlightsLandingLeavesTheNewOne() {
        val f = SendFlight()
        f.start("one", field)
        val first = f.launch!!.id
        f.start("two", field)
        f.land(first)
        assertEquals("two", f.launch?.text)
    }

    @Test fun theRowGoingAwayLandsIt() {
        val f = SendFlight()
        f.start("hello", field)
        f.claim("sending-1", "hello")
        f.vanished("sending-2")
        assertTrue(f.hides("sending-1"))
        f.vanished("sending-1")
        assertNull(f.launch)
    }

    @Test fun noFieldOrAPageOfTextDoesNotFly() {
        val f = SendFlight()
        f.start("hello", SendFlightOrigin())
        assertNull(f.launch)
        f.start("x".repeat(601), field)
        assertNull(f.launch)
    }

    @Test fun onlyPlainWordsFly() {
        assertTrue(sendFlies("Where did we leave the release?"))
        assertFalse(sendFlies("run `ls` there"))
        assertFalse(sendFlies("```\ncode\n```"))
        assertTrue(herdrSendFlies("fix the test"))
        assertFalse(herdrSendFlies("do this" + "\n\n---\n[Board context]\ncard 1"))
    }

    /** A bot chat's bubble is set smaller than the composer: the words leave
     *  at the field's size and arrive at the bubble's (postmortem 622). */
    @Test fun theWordsShrinkIntoASmallerBubble() {
        val type = IosFont.footnote.copy(fontSize = 14.sp, lineHeight = 21.sp)
        val bot = SendFlightBubble(12.dp, 8.dp, 14.dp, Color.Black, type)
        assertEquals(17f / 14f, bot.scale(0f), 1e-6f)
        assertEquals(1f, bot.scale(1f), 1e-6f)
        assertEquals(21.sp, bot.lineHeight(1f))
        // Drawn at the field's size, its lines are as far apart as the field's.
        assertEquals(IosFont.message.lineHeight.value, bot.lineHeight(0f).value * bot.scale(0f), 0.2f)

        val chat = SendFlightBubble(15.dp, 10.dp, 20.dp, Color.Black)
        assertEquals(1f, chat.scale(0f), 0f)
    }

    /** Drawn larger than they will be, the words' pill never reaches past
     *  the bubble's right edge, where a wide one touched the screen's; and
     *  they leave from the field and arrive with no jump. */
    @Test fun wideWordsKeepInsideTheBubblesEdge() {
        val bot = SendFlightBubble(12.dp, 8.dp, 14.dp, Color.Black, IosFont.footnote.copy(fontSize = 14.sp, lineHeight = 21.sp))
        for (width in listOf(132f, 268f, 306f)) {
            val end = Rect(384f - width, 150f, 384f, 171f)
            var last = 36f
            for (i in 0..100) {
                val p = i / 100f
                val left = bot.left(36f, end, p)
                assertTrue("jumps at p=$p", kotlin.math.abs(left - last) < 12f)
                last = left
                if (p < 0.25f) continue // no pill yet
                val pill = left + width * bot.scale(p) + 12f * smoothstep(0.3f, 0.8f, p)
                assertTrue("p=$p", pill <= end.right + 12.5f)
            }
            assertEquals(36f, bot.left(36f, end, 0f), 0.01f)
            assertEquals(end.left, bot.left(36f, end, 1f), 0.01f)
        }
        // The chat's own bubble, set in the field's type, is never held back.
        val chat = SendFlightBubble(15.dp, 10.dp, 20.dp, Color.Black)
        assertEquals(36f, chat.left(36f, Rect(20f, 150f, 384f, 171f), 0f), 0f)
    }

    /** Under a quote the words alone are the target, and the next flight
     *  starts with a pill of its own again. */
    @Test fun aQuotedBubbleTakesTheWordsAlone() {
        val f = SendFlight()
        f.start("hello", field)
        f.claim("optimistic-1", "hello")
        f.report("optimistic-1", Rect(200f, 400f, 330f, 421f), bare = true)
        assertTrue(f.bare)
        f.land(f.launch!!.id)
        f.start("again", field)
        assertFalse(f.bare)
    }

    @Test fun smoothstepIsFlatOutsideItsRange() {
        assertEquals(0f, smoothstep(0.3f, 0.8f, 0.1f))
        assertEquals(1f, smoothstep(0.3f, 0.8f, 0.9f))
        assertEquals(0.5f, smoothstep(0.3f, 0.8f, 0.55f), 1e-6f)
    }
}

package me.yetone.alma.design

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SectionBarFitTest {
    private fun fits(longest: Float, page: Float, word: Float) =
        SectionBarFit.needed(5, longest) <= SectionBarFit.room(page, word)

    @Test fun shortWordsFitAPhonesBar() {
        assertTrue(fits(longest = 26f, page = 411f, word = 34f))
        assertTrue(fits(longest = 26f, page = 360f, word = 34f))
        assertFalse(fits(longest = 56f, page = 411f, word = 43f))
    }

    @Test fun longerWordsFitAWidePage() = assertTrue(fits(longest = 56f, page = 673f, word = 43f))

    @Test fun theSectionsTakeTheRoomUpToAPoint() {
        assertEquals(SectionBarFit.room(411f, 34f), SectionBarFit.width(5, 411f, 34f), 0.01f)
        assertEquals(440f, SectionBarFit.width(5, 800f, 34f), 0.01f)
    }

    /** Never wider than what is between the two buttons. */
    @Test fun neverUnderTheButtons() {
        for (page in 320..1300 step 7) {
            assertTrue(SectionBarFit.width(5, page.toFloat(), 40f) <= SectionBarFit.room(page.toFloat(), 40f))
        }
    }
}

package me.yetone.alma.support

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ChatImagePixelsTest {
    // Pixel 9: 2424 px long side, 260 dp at 2.625 = 682 px tall.
    private fun px(w: Int, h: Int) = ImageCache.chatPixels(w, h, 1600, 2424, 682)

    @Test fun ordinaryAndTallPicturesKeepTheFloor() {
        assertEquals(1600, px(4032, 3024))
        assertEquals(1600, px(1290, 2796))
    }

    @Test fun aWideScreenshotKeepsWhatTheScreenCanShow() {
        assertEquals(2026, px(3096, 1042))
        assertEquals(2424, px(8000, 1000))
    }

    @Test fun aScrolledPageIsSharpAtTheWidthItIsCroppedTo() {
        // 682 * 0.4 = 272 px wide, eight times as long.
        assertEquals(2182, px(1000, 8000))
        assertEquals(4096, px(1000, 40000))
    }

    @Test fun neverMoreThanTheOriginal() {
        assertEquals(800, px(800, 600))
        assertEquals(1600, ImageCache.chatPixels(0, 0, 1600, 2424, 682))
    }

    @Test fun subsamplingLeavesRoomToFilter() {
        assertEquals(1, ImageCache.sampleSize(3096, 2026))
        assertEquals(2, ImageCache.sampleSize(8000, 1600))
        val s = ImageCache.sampleSize(12000, 1600)
        assertTrue(12000 / s >= 3200)
    }
}

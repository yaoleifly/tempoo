package me.yetone.alma.artifacts

import androidx.compose.ui.unit.IntSize
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** What a video is drawn into, at any size it is shown in. */
class VideoBufferTest {
    private val hd = IntSize(1920, 1080)

    @Test fun smallViewsDrawAtTheirOwnSize() {
        assertEquals(IntSize(1080, 607), videoBuffer(IntSize(1080, 607), hd))
        assertEquals(IntSize(320, 180), videoBuffer(IntSize(320, 180), hd))
        assertEquals(hd, videoBuffer(hd, hd))
    }

    @Test fun aMagnifiedPictureDrawsNoMoreThanItsFrames() {
        // 4× in landscape: 9696×5454 was 210 MB a buffer.
        assertEquals(hd, videoBuffer(IntSize(9600, 5400), hd))
        assertEquals(IntSize(3840, 2160), videoBuffer(IntSize(9600, 5400), IntSize(3840, 2160)))
    }

    @Test fun theBufferKeepsTheViewsShape() {
        // A view not quite the frames' shape: the renderer crops to it.
        for (view in listOf(IntSize(4320, 2431), IntSize(5000, 5000), IntSize(2424, 4320))) {
            val b = videoBuffer(view, hd)
            assertEquals(view.width.toFloat() / view.height, b.width.toFloat() / b.height, 0.002f)
            assertTrue(b.width >= hd.width || b.height >= hd.height)
            assertTrue(b.width <= view.width && b.height <= view.height)
        }
    }

    @Test fun beforeTheFirstFrameTheViewsOwnSize() {
        assertEquals(IntSize(4000, 2000), videoBuffer(IntSize(4000, 2000), IntSize.Zero))
        assertEquals(IntSize.Zero, videoBuffer(IntSize.Zero, hd))
    }
}

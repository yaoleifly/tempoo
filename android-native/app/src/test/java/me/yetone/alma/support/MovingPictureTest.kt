package me.yetone.alma.support

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class MovingPictureTest {
    private fun webp(kind: String, flags: Int) =
        "RIFF".toByteArray() + ByteArray(4) + "WEBP$kind".toByteArray() + ByteArray(4) + byteArrayOf(flags.toByte()) + ByteArray(9)

    @Test fun onlyAGIFOrAMovingWebPIsAskedForItsFrames() {
        assertTrue(canMove("GIF89a".toByteArray() + ByteArray(20)))
        assertTrue(canMove("GIF87a".toByteArray() + ByteArray(20)))
        assertTrue(canMove(webp("VP8X", 0x02)))
        assertTrue(canMove(webp("VP8X", 0x12)))
        // A still WebP with an alpha channel has the same long header.
        assertFalse(canMove(webp("VP8X", 0x10)))
        assertFalse(canMove(webp("VP8 ", 0x02)))
        assertFalse(canMove(byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A)))
        assertFalse(canMove("GIF".toByteArray()))
        assertFalse(canMove("RIFF".toByteArray()))
        assertFalse(canMove(ByteArray(0)))
    }
}

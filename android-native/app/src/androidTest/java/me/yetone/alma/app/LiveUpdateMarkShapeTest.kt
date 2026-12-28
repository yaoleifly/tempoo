package me.yetone.alma.app

import android.graphics.Bitmap
import android.graphics.Canvas
import androidx.core.content.ContextCompat
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.R
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/** The chip's mark is white ink on a black island: what is under her chin has
 *  to be ink, or she is a head without a body. */
@RunWith(AndroidJUnit4::class)
class LiveUpdateMarkShapeTest {
    @Test
    fun theWhiteDrawingHasShoulders() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        val mark = ContextCompat.getDrawable(context, R.drawable.ic_stat_alma_live)!!
        val side = 96
        val drawn = Bitmap.createBitmap(side, side, Bitmap.Config.ARGB_8888)
        mark.setBounds(0, 0, side, side)
        mark.draw(Canvas(drawn))
        val rows = side * 85 / 100 until side * 95 / 100
        var ink = 0
        for (y in rows) for (x in 0 until side) if (drawn.getPixel(x, y) ushr 24 > 128) ink++
        val share = ink.toDouble() / (rows.count() * side)
        assertTrue("$share of the rows under the chin is ink", share > 0.25)
    }

    /** Xiaomi puts it in a circle at the left of the card. */
    @Test
    fun theOutlinesStayInsideACircle() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        val mark = ContextCompat.getDrawable(context, R.drawable.ic_stat_alma_line)!!
        val side = 96
        val drawn = Bitmap.createBitmap(side, side, Bitmap.Config.ARGB_8888)
        mark.setBounds(0, 0, side, side)
        mark.draw(Canvas(drawn))
        var ink = 0
        var cut = 0
        for (y in 0 until side) for (x in 0 until side) if (drawn.getPixel(x, y) ushr 24 > 128) {
            ink++
            if (Math.hypot(x + 0.5 - side / 2.0, y + 0.5 - side / 2.0) > side / 2.0) cut++
        }
        assertTrue("lines, not a filled shape: $ink", ink in side * side / 20..side * side / 3)
        assertTrue("$cut pixels outside the circle", cut == 0)
    }
}

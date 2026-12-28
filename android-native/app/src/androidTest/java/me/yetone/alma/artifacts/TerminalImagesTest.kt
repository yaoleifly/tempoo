package me.yetone.alma.artifacts

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.util.Base64
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayOutputStream

/**
 * Images a program on the Mac shows in its terminal, as Sixel or iTerm2's
 * inline files, show on the phone's mirror of it too.
 */
@RunWith(AndroidJUnit4::class)
class TerminalImagesTest {
    private fun render(output: String): Bitmap {
        val inst = InstrumentationRegistry.getInstrumentation()
        lateinit var bitmap: Bitmap
        inst.runOnMainSync {
            val view = TerminalHostView(inst.targetContext, 40, 12)
            view.measure(800, 600)
            view.layout(0, 0, 800, 600)
            view.mirrorFeed(output)
            bitmap = Bitmap.createBitmap(800, 600, Bitmap.Config.ARGB_8888)
            view.draw(Canvas(bitmap))
        }
        return bitmap
    }

    private fun count(b: Bitmap, match: (Int) -> Boolean): Int {
        var n = 0
        for (y in 0 until b.height step 2) for (x in 0 until b.width step 2) if (match(b.getPixel(x, y))) n++
        return n
    }

    private val red = { c: Int -> Color.red(c) > 200 && Color.green(c) < 60 && Color.blue(c) < 60 }
    private val green = { c: Int -> Color.green(c) > 200 && Color.red(c) < 60 && Color.blue(c) < 60 }

    @Test fun aSixelImageShows() {
        // 60×60 of red: ten bands of six rows.
        val bands = (1..10).joinToString("-") { "#1!60~" }
        val shot = render("\u001bPq\"1;1;60;60#1;2;100;0;0$bands\u001b\\done\r\n")
        assertTrue("no red pixels", count(shot, red) > 300)
    }

    @Test fun anITermImageShows() {
        val src = Bitmap.createBitmap(48, 48, Bitmap.Config.ARGB_8888).apply { eraseColor(Color.rgb(0, 255, 0)) }
        val png = ByteArrayOutputStream().also { src.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray()
        val b64 = Base64.encodeToString(png, Base64.NO_WRAP)
        val shot = render("\u001b]1337;File=inline=1:$b64\u0007done\r\n")
        assertTrue("no green pixels", count(shot, green) > 200)
    }

    /**
     * A picture sent the Kitty way (agy's avatars) isn't drawn here, but its
     * placeholder cells are empty, not boxes with a "?".
     */
    @Test fun aKittyPlaceholderCellIsEmpty() {
        val cell = String(Character.toChars(0x10EEEE))
        val row0 = "$cell\u0305\u0305$cell\u0305\u030d"
        val row1 = "$cell\u030d\u0305$cell\u030d\u030d"
        val sent = render(
            "\u001b_Ga=t,f=24,s=1,v=1,i=42,q=2;/wAA\u001b\\\u001b_Ga=p,U=1,i=42,c=2,r=2,q=2\u001b\\" +
                "\u001b[38;5;42m$row0\u001b[39m one\r\n\u001b[38;5;42m$row1\u001b[39m two\r\n",
        )
        assertTrue("the cells are not empty", sent.sameAs(render("   one\r\n   two\r\n")))
    }
}

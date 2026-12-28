package me.yetone.alma.app

import android.app.Notification
import android.content.Context
import android.graphics.Bitmap
import android.graphics.drawable.BitmapDrawable
import android.graphics.drawable.Icon
import android.os.Parcel
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/** What travels beside a notification for Xiaomi's island: the app icon and
 *  buttons that do what the notification's own do. */
@RunWith(AndroidJUnit4::class)
class XiaomiFocusCardTest {
    private val context: Context = InstrumentationRegistry.getInstrumentation().targetContext

    private fun card(fields: Boolean) =
        ReplyKeepAlive.notification(context, ReplyLive("t", "Release notes", null, null, canReply = true), fields = fields)

    @Suppress("DEPRECATION")
    @Test
    fun theIconAndTheButtonsGoAlong() {
        val n = card(fields = false)
        XiaomiFocus.add(context, n, "Replying", waiting = false)
        // As the system gets it: written out and read back.
        val p = Parcel.obtain()
        n.writeToParcel(p, 0)
        assertTrue("${p.dataSize()} bytes", p.dataSize() < 500_000)
        p.setDataPosition(0)
        val got = Notification.CREATOR.createFromParcel(p)
        p.recycle()

        val v2 = JsonValue.parse(got.extras.getString("miui.focus.param")!!)!!["param_v2"]!!
        val buttons = got.extras.getBundle("miui.focus.actions")!!
        assertEquals(2, (v2["textButton"] as JsonValue.Arr).value.size)
        assertEquals(listOf(JsonValue.Num(3.0), JsonValue.Num(1.0)), listOf(0, 1).map { v2["textButton"]!![it]!!["actionIntentType"] })
        for (i in 0..1) {
            val key = (v2["textButton"]!![i]!!["action"] as JsonValue.Str).value
            val a = buttons.getParcelable<Notification.Action>(key)!!
            assertEquals(got.actions[i].title.toString(), a.title.toString())
            assertEquals(got.actions[i].actionIntent, a.actionIntent)
        }

        val icon = got.extras.getBundle("miui.focus.pics")!!.getParcelable<Icon>("miui.focus.pic_alma")!!
        val pic = (icon.loadDrawable(context) as BitmapDrawable).bitmap.copy(Bitmap.Config.ARGB_8888, false)
        assertEquals(224, pic.width)
        assertEquals("round corners", 0, pic.getPixel(0, 0) ushr 24)
        assertEquals("the picture itself", 255, pic.getPixel(112, 112) ushr 24)
        File(context.getExternalFilesDir("focus"), "icon.png").outputStream().use { pic.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test
    fun otherPhonesGetTheNotificationAsItWas() {
        assertFalse(XiaomiFocus.on)
        val n = card(fields = true)
        assertNull(n.extras.getString("miui.focus.param"))
        assertNull(n.extras.getBundle("miui.focus.pics"))
        assertEquals(1, n.actions[1].remoteInputs.size)
    }
}

// Xiaomi's own island. Its system draws the card of Android's Live Update
// from the wallpaper's colours and tints the small icon to one of them,
// whatever the notification asks for (Discord: jwaitq). The card is the
// app's to paint only through Xiaomi's focus notification: the ordinary
// notification with a description beside it in its extras, which other
// systems don't read.
//
// https://dev.mi.com/xiaomihyperos/documentation/detail?pId=2131
//
// Xiaomi decides per app whether it is drawn. Where it isn't, nothing is
// added and the Live Update stays as it is.

package me.yetone.alma.app

import android.app.Notification
import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Shader
import android.graphics.drawable.Icon
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import androidx.compose.ui.graphics.asAndroidBitmap
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Log

object XiaomiFocus {
    /** Island templates came with the third version of the protocol. */
    private const val ISLANDS = 3
    private const val PARAM = "miui.focus.param"
    private const val PICS = "miui.focus.pics"
    private const val ACTIONS = "miui.focus.actions"
    private const val ICON = "miui.focus.pic_alma"
    private const val ACTION = "miui.focus.action_"
    private const val ICON_PX = 224

    /** What the phone answered; null until it has been asked. */
    @Volatile
    private var allowed: Boolean? = null

    @Volatile
    private var icon: Pair<Int, Bitmap>? = null

    /** This phone draws Alma's card, whose buttons take no words. */
    val on: Boolean get() = allowed == true

    /** Asks the phone once whether Alma may draw its island, off the main
     *  thread: Xiaomi calls the question slow. */
    fun ask(c: Context, scope: CoroutineScope) {
        if (allowed != null || !Build.MANUFACTURER.equals("Xiaomi", ignoreCase = true)) return
        scope.launch(Dispatchers.IO) {
            val protocol = runCatching { Settings.System.getInt(c.contentResolver, "notification_focus_protocol", 0) }.getOrDefault(0)
            val answer = runCatching {
                c.contentResolver.call(
                    Uri.parse("content://miui.statusbar.notification.public"), "canShowFocus", null,
                    Bundle().apply { putString("package", c.packageName) },
                )?.getBoolean("canShowFocus", false)
            }
            Log.app.info("xiaomi island: protocol $protocol, allowed ${answer.getOrNull() ?: answer.exceptionOrNull()?.javaClass?.simpleName}")
            allowed = protocol >= ISLANDS && answer.getOrNull() == true
        }
    }

    /** [n] with Alma's own card, where the phone draws one. [chip]: the few
     *  words on the island; [waiting]: somebody has to answer. */
    fun paint(c: Context, n: Notification, chip: String, waiting: Boolean): Notification {
        if (!on) return n
        runCatching { add(c, n, chip, waiting) }.onFailure { Log.app.error("xiaomi island: ${it.message}") }
        return n
    }

    internal fun add(c: Context, n: Notification, chip: String, waiting: Boolean) {
        val title = n.extras.getCharSequence(Notification.EXTRA_TITLE)?.toString().orEmpty()
        val text = n.extras.getCharSequence(Notification.EXTRA_TEXT)?.toString().orEmpty()
        // The card has room for two.
        val buttons = n.actions.orEmpty().take(2)
        n.extras.putString(PARAM, param(title, text, chip, waiting, buttons.map { it.title.toString() to kind(it) }))
        n.extras.putBundle(PICS, Bundle().apply { putParcelable(ICON, Icon.createWithBitmap(picture(c))) })
        // A notification's own buttons have no icon; this card asks for one.
        val none = Icon.createWithResource(c, android.R.color.transparent)
        n.extras.putBundle(ACTIONS, Bundle().apply {
            buttons.forEachIndexed { i, a -> putParcelable(ACTION + i, Notification.Action.Builder(none, a.title, a.actionIntent).build()) }
        })
    }

    /** What a button's intent opens, in Xiaomi's numbers. */
    private fun kind(a: Notification.Action): Int = when {
        Build.VERSION.SDK_INT < 31 -> 1
        a.actionIntent.isBroadcast -> 2
        a.actionIntent.isActivity -> 1
        else -> 3
    }

    /** The card's description. White, black and grey; orange only while it
     *  waits on somebody. */
    internal fun param(title: String, text: String, chip: String, waiting: Boolean, buttons: List<Pair<String, Int>>): String {
        val pic = mapOf("type" to 1, "pic" to ICON)
        val answer = if (waiting) ORANGE else null
        return JsonValue.of("param_v2" to listOfNotNull(
            "protocol" to ISLANDS,
            "business" to "alma_reply",
            "updatable" to true,
            // Without these the island springs open by itself, and a chat
            // that starts again is not shown a second time.
            "islandFirstFloat" to false,
            "enableFloat" to false,
            "reopen" to "reopen",
            "ticker" to chip,
            "tickerPic" to ICON,
            "tickerPicDark" to ICON,
            "aodTitle" to chip,
            "aodPic" to ICON,
            "param_island" to listOfNotNull(
                "islandProperty" to 1,
                answer?.let { "highlightColor" to it },
                "bigIslandArea" to mapOf(
                    "imageTextInfoLeft" to mapOf("type" to 1, "picInfo" to pic),
                    "textInfo" to mapOf("title" to chip, "useHighLight" to waiting),
                ),
                "smallIslandArea" to mapOf("picInfo" to pic),
            ).toMap(),
            "iconTextInfo" to mapOf(
                "animIconInfo" to mapOf("type" to 0, "src" to ICON),
                "title" to short(title, 60),
                "content" to short(text, 120),
                "colorTitle" to INK,
                "colorTitleDark" to WHITE,
                "colorContent" to (answer ?: "#6E6E73"),
                "colorContentDark" to (answer ?: "#AEAEB2"),
            ),
            buttons.mapIndexed { i, (word, kind) ->
                // An approval's first button is the answer it asks for.
                val main = waiting && i == 0
                mapOf(
                    "type" to 1,
                    "actionTitle" to word,
                    "actionBgColor" to if (main) INK else "#E9E9EB",
                    "actionBgColorDark" to if (main) WHITE else "#3A3A3C",
                    "actionTitleColor" to if (main) WHITE else INK,
                    "actionTitleColorDark" to if (main) INK else WHITE,
                    "actionIntentType" to kind,
                    "actionIntent" to ACTION + i,
                    "action" to ACTION + i,
                )
            }.takeIf { it.isNotEmpty() }?.let { "textButton" to it },
        ).toMap()).text
    }

    private const val INK = "#1C1C1E"
    private const val WHITE = "#FFFFFF"
    private const val ORANGE = "#FF9500"

    private fun short(s: String, max: Int): String = if (s.length <= max) s else s.take(max - 1).trimEnd() + "…"

    /** The app icon chosen in Settings, with the corners Xiaomi asks for: a
     *  quarter of its size. */
    private fun picture(c: Context): Bitmap {
        val night = c.resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES
        val res = AppIconManager.displayDrawableRes(night)
        icon?.takeIf { it.first == res }?.let { return it.second }
        val src = AppIconImages.get(res, ICON_PX, c.resources).asAndroidBitmap()
        val small = Bitmap.createScaledBitmap(src, ICON_PX, ICON_PX, true)
        val out = Bitmap.createBitmap(ICON_PX, ICON_PX, Bitmap.Config.ARGB_8888)
        val side = ICON_PX.toFloat()
        Canvas(out).drawRoundRect(0f, 0f, side, side, side / 4, side / 4, Paint(Paint.ANTI_ALIAS_FLAG).apply {
            shader = BitmapShader(small, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP)
        })
        icon = res to out
        return out
    }
}

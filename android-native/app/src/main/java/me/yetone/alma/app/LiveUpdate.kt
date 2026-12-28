// Android 16 Live Updates: an ongoing notification the system may promote
// to a chip in the status bar and the top of the lock screen, so a reply
// under way or an agent waiting on you is seen without opening the shade
// (Discord: fan, asking for HyperOS's island). Xiaomi's own island is in
// XiaomiFocus.kt; this is the platform's route.
//
// The system promotes only a notification that is ongoing, has a title,
// uses no style or BigText/Progress/Call, isn't colorized, and sits on a
// channel above IMPORTANCE_MIN; the user may still turn it off per app.

package me.yetone.alma.app

import android.content.Context
import android.content.res.Configuration
import android.os.Build
import android.os.Bundle
import androidx.core.app.NotificationCompat
import me.yetone.alma.R

object LiveUpdate {
    // Notification.EXTRA_REQUEST_PROMOTED_ONGOING and EXTRA_SHORT_CRITICAL_TEXT
    // (API 36), set as Notification.Builder sets them.
    private const val EXTRA_PROMOTED = "android.requestPromotedOngoing"
    private const val EXTRA_CHIP = "android.shortCriticalText"

    /** Asks for promotion, with [chip] as the status-bar chip's few words. */
    fun request(b: NotificationCompat.Builder, chip: String?): NotificationCompat.Builder {
        if (Build.VERSION.SDK_INT < 36) return b
        return b.setSmallIcon(mark(Build.MANUFACTURER)).addExtras(Bundle().apply {
            putBoolean(EXTRA_PROMOTED, true)
            chip?.trim()?.takeIf { it.isNotEmpty() }?.let { putString(EXTRA_CHIP, it) }
        })
    }

    /** The mark in the chip and on the card, tinted by the system to one
     *  colour. Phone makers draw the chip as a black island with white ink,
     *  where a mark made for dark ink is a negative: white hair round a black
     *  face. There it is mascot_still, white with dark lines: her shirt is
     *  white, so the shoulders show too (the launcher's black dress is lost on
     *  the island and leaves a head without a body). A Pixel's chip is light
     *  with dark ink. Xiaomi shows the same mark twice, in white ink on the
     *  island and in dark ink in a circle at the left of the card: it gets
     *  the app icon's outlines alone, which are the right way round in both
     *  and stay inside the circle (Discord: jwaitq). */
    internal fun mark(maker: String): Int = when {
        maker.equals("Google", ignoreCase = true) -> R.drawable.ic_stat_alma
        maker.equals("Xiaomi", ignoreCase = true) -> R.drawable.ic_stat_alma_line
        else -> R.drawable.ic_stat_alma_live
    }

    /** Whether this phone leaves out a button that opens a field for words:
     *  Xiaomi's card of a Live Update shows the plain ones only. */
    internal fun hidesFields(maker: String = Build.MANUFACTURER, sdk: Int = Build.VERSION.SDK_INT): Boolean =
        sdk >= 36 && maker.equals("Xiaomi", ignoreCase = true)

    /** The card's circle, bar and buttons: white in the dark, near black in
     *  the light. Xiaomi's card takes the wallpaper's colour all the same. */
    internal fun ink(c: Context): Int {
        val night = c.resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES
        return if (night) 0xFFFFFFFF.toInt() else 0xFF1C1C1E.toInt()
    }

    /** Somebody has to answer. */
    internal val WAITING = 0xFFFF9500.toInt()
}

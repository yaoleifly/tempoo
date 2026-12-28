// A phone-width window turns with the phone, upside down aside. A page may
// narrow that while it is on show (the simulator view stays upright, the
// Mac screen's rotate button pins landscape) and hands it back to `base`
// when it goes. Port of Support/OrientationLock.swift: UIKit asks the app
// delegate what the window may show; on Android the activity's requested
// orientation is that answer. A tablet (the iPad's counterpart) keeps every
// orientation.

package me.yetone.alma.support

import android.app.Activity
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import java.lang.ref.WeakReference
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch

object OrientationLock {
    /** UIInterfaceOrientationMask, the cases the app uses. */
    enum class Mask { Portrait, Landscape, LandscapeLeft, LandscapeRight, AllButUpsideDown, All }

    /** What a phone-width window allows when no page narrows it. */
    val base = Mask.AllButUpsideDown

    var mask: Mask = base
        private set

    private var activity: WeakReference<Activity>? = null

    /** MainActivity registers itself so the lock can reach its window. */
    fun attach(a: Activity) {
        activity = WeakReference(a)
        // Before its first frame, so it never shows the wrong way up.
        val first = allowed(a)
        asked = first
        if (a.requestedOrientation != first) a.requestedOrientation = first
    }

    /**
     * A window that turns freely (`isFree`): a tablet, and any foldable.
     * A foldable is never locked, as iOS never locks the iPhone Duo: open,
     * its inner display lies landscape, and a portrait answer given while
     * it was still the folded outer screen set the inner one upright under
     * a phone held sideways.
     */
    private fun isTablet(a: Activity) = a.resources.configuration.smallestScreenWidthDp >= 600 || isFoldable(a)

    private var foldable: Boolean? = null

    /** A hinge-angle sensor is what every Android foldable has; ALMA_DEV_DUO stands one in. */
    fun isFoldable(a: Activity): Boolean = foldable ?: (
        DevFlags.env("ALMA_DEV_DUO") != null ||
            (android.os.Build.VERSION.SDK_INT >= 30 && a.packageManager.hasSystemFeature(android.content.pm.PackageManager.FEATURE_SENSOR_HINGE_ANGLE))
        ).also { foldable = it }

    /** `supportedInterfaceOrientationsFor`: the iPad (here, a tablet) keeps every orientation. */
    private fun allowed(a: Activity): Int = if (isTablet(a)) ActivityInfo.SCREEN_ORIENTATION_FULL_USER else userOrientation(mask)

    /**
     * The window changed size (a foldable folded or opened, a tablet's
     * window resized): what it may show changes with it. Folded back to a
     * phone-width screen, a phone held sideways turns upright unless a page
     * allows otherwise.
     */
    fun configurationChanged(a: Activity) = apply(a, allowed(a))

    /**
     * What the mask allows, honouring the phone's rotation lock the way iOS
     * does. A landscape-only mask is not the lock's to overrule: iOS turns
     * an interface that has no portrait sideways with the lock on, so it is
     * SENSOR_LANDSCAPE (either side, by the sensor, lock or not), never
     * USER_LANDSCAPE, which under the lock some phones (HyperOS, One UI)
     * answer with the locked portrait, and AOSP with the other side.
     */
    internal fun userOrientation(m: Mask): Int = when (m) {
        Mask.Portrait -> ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
        Mask.Landscape -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        Mask.LandscapeLeft -> ActivityInfo.SCREEN_ORIENTATION_REVERSE_LANDSCAPE
        Mask.LandscapeRight -> ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE
        Mask.AllButUpsideDown -> ActivityInfo.SCREEN_ORIENTATION_USER
        Mask.All -> ActivityInfo.SCREEN_ORIENTATION_FULL_USER
    }

    // UIKit names a landscape by where the home button ends up: landscapeRight
    // has it on the right, the phone turned anticlockwise with its left edge
    // down, which is Android's plain LANDSCAPE (as video players turn). The
    // two were crossed, so the rotate button laid the phone on its right edge.

    /** A turn forced whatever the rotation lock says. */
    internal fun forcedOrientation(m: Mask): Int = when (m) {
        Mask.Portrait -> ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
        Mask.Landscape -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        Mask.LandscapeLeft -> ActivityInfo.SCREEN_ORIENTATION_REVERSE_LANDSCAPE
        Mask.LandscapeRight -> ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE
        Mask.AllButUpsideDown -> ActivityInfo.SCREEN_ORIENTATION_SENSOR
        Mask.All -> ActivityInfo.SCREEN_ORIENTATION_FULL_SENSOR
    }

    /** What the activity was last asked for. */
    @Volatile private var asked: Int? = null

    /** One at a time, in the order they were asked. */
    @OptIn(ExperimentalCoroutinesApi::class)
    private val turns = CoroutineScope(SupervisorJob() + Dispatchers.IO.limitedParallelism(1))

    /**
     * Asked from another thread: the system works out the whole turn before
     * it answers, 14 to 25 ms on an emulator in which the page that asked
     * stood still, at the very start of its opening or closing
     * (postmortem/606). Nothing here waits for the answer; the turn itself
     * comes back as a configuration change.
     */
    private fun apply(a: Activity, orientation: Int) {
        if (asked == orientation) return
        asked = orientation
        turns.launch { if (asked == orientation) a.requestedOrientation = orientation }
    }

    /**
     * Widen or narrow what the window may show. Back to portrait-only: a
     * phone lying on its side turns upright now rather than on its next move
     * (SCREEN_ORIENTATION_PORTRAIT does that by itself).
     */
    fun allow(m: Mask) {
        if (m == mask) return
        mask = m
        val a = activity?.get() ?: return
        apply(a, allowed(a))
    }

    /**
     * The rotate button: narrow to [m] and turn toward [toward] in one
     * answer. Two answers in a row (the mask's, then the turn's) made the
     * window turn one way and then the other, and the mask's answer at the
     * next configuration change took the turn back.
     */
    fun pin(m: Mask, toward: Mask) {
        mask = m
        val a = activity?.get() ?: return
        if (isTablet(a)) apply(a, allowed(a)) else apply(a, forcedOrientation(toward))
    }

    /** A window that turns with the device by itself (a tablet, a foldable): no rotate button. */
    val turnsFreely: Boolean
        get() = activity?.get()?.let { isTablet(it) } ?: false

    /** What the window shows right now, read from the activity rather than a size a view may still hold. */
    val isSideways: Boolean
        get() = activity?.get()?.resources?.configuration?.orientation == Configuration.ORIENTATION_LANDSCAPE

    /**
     * Turn the interface now, whatever the phone's rotation lock says: the
     * rotate button on the Mac screen, and screenshot runs on an emulator
     * nobody rotates. The next `allow` hands control back to the mask.
     */
    fun request(m: Mask) {
        val a = activity?.get()
        if (a == null) {
            Log.view.debug("[OrientationLock] request failed: no activity")
            return
        }
        if (isTablet(a) && m == Mask.All) return
        apply(a, forcedOrientation(m))
    }
}

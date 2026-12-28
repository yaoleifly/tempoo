// A cover over the whole page (a picture, a table) in the page's own window,
// as menus, alerts and sheets are (PageLayer, postmortem 455).
//
// A Dialog is another window: its first frame waits for the system to make
// one, it has three screens' worth of buffers of its own, and it hands the
// focus over and back. In the page's window the bars belong to the page, so
// what a cover asks of them is kept here and given back as it goes.

package me.yetone.alma.design

import android.view.ViewGroup
import android.view.Window
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCompositionContext
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import kotlinx.coroutines.delay
import me.yetone.alma.support.sharedIntStateOf

private const val COVER_IN_MS = 200L

@Composable
internal fun PageCover(host: ViewGroup, onDismiss: () -> Unit, darkTop: Boolean, darkBottom: Boolean, content: @Composable () -> Unit) {
    val parent = rememberCompositionContext()
    val hidden = remember { mutableStateOf(false) }
    val number = remember { CoversUp.next() }
    val body by rememberUpdatedState<@Composable () -> Unit> {
        KeyboardAsLeft()
        CompositionLocalProvider(LocalHaze provides null, LocalCoverStatusBar provides hidden, LocalCoverNumber provides number) { Box(Modifier.fillMaxSize()) { content() } }
    }
    val layer = remember(host) { PageLayerView(host, parent, modal = true, leaveMs = 150, beside = {}, typesInto = true) { body() } }
    // Before the content's own, which it asks first.
    BackHandler { onDismiss() }
    DisposableEffect(layer) {
        layer.arrive()
        onDispose { CoversUp.hides(number, false); layer.dropKeyboard(); layer.leave() }
    }
    SideEffect { layer.show(fadeMs = COVER_IN_MS) }

    val window = PageLayers.activity(host)?.window ?: return
    DisposableEffect(window, darkTop, darkBottom) {
        val mine = PageBars.Cover(darkTop, darkBottom)
        PageBars.over(window, mine)
        onDispose { PageBars.off(window, mine) }
    }
    DisposableEffect(window, hidden.value) {
        val away = hidden.value
        if (away) PageBars.status(window, false)
        onDispose { if (away) PageBars.status(window, true) }
    }
}

/** Set by a cover's content to put the status bar away; null in a cover with a window of its own. */
private val LocalCoverStatusBar = staticCompositionLocalOf<MutableState<Boolean>?> { null }

/** The status bar is away while [hidden], in either kind of cover. */
@Composable
internal fun CoverStatusBar(hidden: Boolean) {
    val page = LocalCoverStatusBar.current
    val window = (LocalView.current.parent as? DialogWindowProvider)?.window
    SideEffect {
        if (page != null) page.value = hidden
        else if (window != null) PageBars.status(window, !hidden)
    }
}

/** Whose glyphs the page's window has on the system bars: the theme's, or
 *  those of the cover on top, black under them in either theme. */
internal object PageBars {
    class Cover(val darkTop: Boolean, val darkBottom: Boolean)

    private var dark = false
    /** What a page that isn't the app's own colour put under the bars. */
    private var ground: Boolean? = null
    private val covers = ArrayList<Cover>()

    fun page(window: Window, dark: Boolean) { this.dark = dark; apply(window) }
    fun ground(window: Window, dark: Boolean?) { ground = dark; apply(window) }
    fun over(window: Window, c: Cover) { covers += c; apply(window) }
    fun off(window: Window, c: Cover) { covers -= c; apply(window) }

    private fun apply(window: Window) = WindowCompat.getInsetsController(window, window.decorView).run {
        val top = covers.lastOrNull()
        val dark = ground ?: dark
        isAppearanceLightStatusBars = !(dark || top?.darkTop == true)
        isAppearanceLightNavigationBars = !(dark || top?.darkBottom == true)
    }

    fun status(window: Window, shown: Boolean) = WindowCompat.getInsetsController(window, window.decorView).run {
        val bar = WindowInsetsCompat.Type.statusBars()
        if (shown) show(bar) else hide(bar)
    }
}

/** The covers that hide all there is under them at this moment, by the order they came up in. */
internal object CoversUp {
    private var last = 0
    private val hiding = HashSet<Int>()
    private val top = sharedIntStateOf(0)

    fun next(): Int = ++last

    fun hides(number: Int, yes: Boolean) {
        if (yes) hiding += number else hiding -= number
        top.intValue = hiding.maxOrNull() ?: 0
    }

    /** Whether a cover hides what cover [number] shows, or the page's own at 0. */
    fun over(number: Int): Boolean = top.intValue > number
}

/** The cover a composable is in; 0 on the page itself. */
internal val LocalCoverNumber = staticCompositionLocalOf { 0 }

/**
 * Said by a cover that fills the screen: while [solid], the marks on what it
 * covers rest (postmortem 748). Not while it fades in, nor while a pull shows
 * the page again.
 */
@Composable
internal fun HidesWhatItCovers(solid: () -> Boolean = { true }) {
    val number = LocalCoverNumber.current
    val now by rememberUpdatedState(solid)
    if (number == 0) return
    LaunchedEffect(number) {
        delay(COVER_IN_MS + 100)
        snapshotFlow { now() }.collect { CoversUp.hides(number, it) }
    }
    DisposableEffect(number) { onDispose { CoversUp.hides(number, false) } }
}

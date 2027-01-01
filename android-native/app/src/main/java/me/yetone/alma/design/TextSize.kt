package me.yetone.alma.design

import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Density
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.sharedStateOf

/** Settings → Appearance → Text Size: Alma's text a step smaller or larger
 *  than the phone's own size (Discord: Sam, EC), as on iOS (Design/TextSize.swift):
 *  body text 15, 17, 19 or 21 at the phone's standard size. */
enum class TextSize(val key: String, val scale: Float, val title: String) {
    SMALL("small", 15f / 17f, "Small"),
    STANDARD("standard", 1f, "Standard"),
    LARGE("large", 19f / 17f, "Large"),
    XLARGE("xlarge", 21f / 17f, "Extra large"),
}

object TextSizePref {
    const val KEY = "textSize"
    var current by sharedStateOf(TextSize.entries.firstOrNull { it.key == Defaults.string(KEY) } ?: TextSize.STANDARD)
        private set

    fun set(v: TextSize) { current = v; Defaults.set(KEY, v.key) }
}

/**
 * [content] at Alma's text size, on top of the phone's own font size. Every
 * composition with a view of its own starts from the phone's LocalDensity
 * again: a layer over the page, a sheet, a menu, an alert, a cover. Each has
 * to ask for the size itself, or it stays as the phone has it while the page
 * under it changes (Discord: fan, Settings; postmortem 495). Counted from the
 * phone's size, so one inside another is not scaled twice.
 */
@Composable
fun AtTextSize(content: @Composable () -> Unit) {
    val phone = phoneDensity()
    val scale = TextSizePref.current.scale
    val scaled = remember(phone, scale) { Density(phone.density, phone.fontScale * scale) }
    CompositionLocalProvider(LocalDensity provides scaled, content = content)
}

/** The phone's own density and font size, without Alma's. Around a window
 *  rather than in it: Compose makes a sheet's window anew for a new density. */
@Composable
internal fun phoneDensity(): Density {
    val density = LocalDensity.current.density
    val fontScale = LocalConfiguration.current.fontScale
    return remember(density, fontScale) { Density(density, fontScale) }
}

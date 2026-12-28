package me.yetone.alma.artifacts

import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.medium
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Theme
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue

/** The remote screen's video presets, after Airhand's presets.ts: how many
 *  pixels (the picture's short edge), frames and bits the Mac may spend.
 *  The Mac also never sends more pixels than the phone shows the picture
 *  in (`noteView`), so a preset is a ceiling, not a promise. iOS: ScreenQuality.swift. */
enum class ScreenQuality(val title: String, private val shape: String, val maxShort: Int, val fps: Int, val kbps: Int) {
    Saver("Data Saver", "720p · 24 fps", 720, 24, 1200),
    Balanced("Balanced", "1080p · 30 fps", 1080, 30, 4000),
    Smooth("Smooth", "1080p · 60 fps", 1080, 60, 8000),
    Hd("HD", "1440p · 60 fps", 1440, 60, 16000),
    Native("Native", "Full · 60 fps", 0, 60, 30000);

    /** Its pixels, frames and bits per second, the bits shown too so a
     *  choice reads as what it costs (Discord: deepdream). */
    val detail: String get() = "${me.yetone.alma.support.L10n.tr(shape)} · ${mbps(kbps)}"

    /** The stored raw value, the same strings as iOS. */
    val raw: String get() = name.lowercase()

    /** HD and Native are picked to stay sharp: on a slow link the Mac keeps
     *  their size and sends fewer pictures (Discord: Axel Burks). It goes
     *  with the preset, whichever menu it was picked in (X: @eddieInCodding). */
    val holds: Boolean get() = this == Hd || this == Native

    val json: JsonValue get() =
        if (holds) JsonValue.of("fps" to fps, "kbps" to kbps, "maxShort" to maxShort, "hold" to true)
        else JsonValue.of("fps" to fps, "kbps" to kbps, "maxShort" to maxShort)

    companion object {
        const val KEY = "screen.quality"
        fun of(raw: String?): ScreenQuality = entries.firstOrNull { it.raw == raw } ?: Smooth
        /** The last preset that wasn't Data Saver: what Automatic goes back to. */
        const val LAST_FULL_KEY = "screen.qualityFull"
        val lastFull: ScreenQuality get() = of(me.yetone.alma.support.Defaults.string(LAST_FULL_KEY))
        /** 1200 → "1.2 Mbps", 8000 → "8 Mbps". */
        fun mbps(kbps: Int): String =
            if (kbps % 1000 == 0) "${kbps / 1000} Mbps" else "${kbps / 1000}.${(kbps % 1000) / 100} Mbps"
    }
}

/** The preset picker on the status line, while video streams. */
@Composable
fun ScreenQualityMenu(live: ScreenLiveModel, side: Dp = 28.dp, modifier: Modifier = Modifier) {
    var open by remember { mutableStateOf(false) }
    Box(modifier) {
        Box(
            Modifier.size(side)
                .clickable(remember { MutableInteractionSource() }, null) { open = true }
                .semanticsLabel("Quality"),
            contentAlignment = Alignment.Center,
        ) { Sym("gauge.with.dots.needle.33percent", IosFont.footnote.medium, Theme.Text.primary) }
        IosMenu(
            open, { open = false },
            ScreenQuality.entries.map { q ->
                MenuItem(q.title, checked = q == live.quality, subtitle = q.detail) {
                    Haptics.selection()
                    live.chooseQuality(q)
                }
            },
            alignment = Alignment.TopEnd,
        )
    }
}

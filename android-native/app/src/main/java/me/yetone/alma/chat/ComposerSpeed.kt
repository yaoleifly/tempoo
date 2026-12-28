package me.yetone.alma.chat

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosToggle
import me.yetone.alma.design.SegmentedPicker
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n

/**
 * How fast a chat's model answers. Fast is the chat's `fastMode`; Ultrafast,
 * which Codex offers for some models (Discord: jimmy), is `fastMode` with
 * `metadata.ultrafast`, so a client that doesn't know it shows Fast.
 */
enum class ComposerSpeed(val title: String) {
    Standard("Standard"), Fast("Fast"), Ultrafast("Ultrafast");

    val isFast: Boolean get() = this != Standard

    /** One update carries both: the server takes `fastMode` alone as plain Fast. */
    val fields: JsonValue
        get() = JsonValue.Obj(
            buildMap {
                put("fastMode", JsonValue.Bool(isFast))
                put("skipUpdatedAt", JsonValue.Bool(true))
                if (this@ComposerSpeed == Ultrafast) put("metadata", JsonValue.Obj(mapOf("ultrafast" to JsonValue.Bool(true))))
            },
        )

    companion object {
        fun of(fast: Boolean?, ultrafast: Boolean): ComposerSpeed? = when (fast) {
            null -> null
            false -> Standard
            true -> if (ultrafast) Ultrafast else Fast
        }
    }
}

/** The chat's own speed; null: never chosen. */
val ChatThread.speed: ComposerSpeed?
    get() = ComposerSpeed.of(fastMode, raw["metadata"]?.get("ultrafast")?.bool == true)

fun ChatThread.withSpeed(speed: ComposerSpeed): ChatThread {
    val o = LinkedHashMap(raw.obj ?: emptyMap())
    val meta = LinkedHashMap(o["metadata"]?.obj ?: emptyMap())
    if (speed == ComposerSpeed.Ultrafast) meta["ultrafast"] = JsonValue.Bool(true) else meta.remove("ultrafast")
    o["metadata"] = JsonValue.Obj(meta)
    return copy(fastMode = speed.isFast, raw = JsonValue.Obj(o))
}

/** The last speed chosen, which a new chat starts at. */
val AppModel.composerSpeed: ComposerSpeed? get() = ComposerSpeed.of(fastMode, ultrafast)

/** The Fast switch, or the three speeds for a model that has Ultrafast. */
@Composable
internal fun SpeedRow(speed: ComposerSpeed, ultrafast: Boolean, onSpeed: (ComposerSpeed) -> Unit, modifier: Modifier = Modifier) {
    if (ultrafast) {
        Column(modifier.fillMaxWidth().padding(vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            T(L10n.tr("Speed"), IosFont.body, Theme.Text.primary)
            SegmentedPicker(ComposerSpeed.entries, speed, { L10n.tr(it.title) }, onSpeed)
        }
    } else {
        Row(modifier.fillMaxWidth().heightIn(min = 44.dp), verticalAlignment = Alignment.CenterVertically) {
            T(L10n.tr("Fast"), IosFont.body, Theme.Text.primary, Modifier.weight(1f))
            IosToggle(speed.isFast, { on -> onSpeed(if (on) ComposerSpeed.Fast else ComposerSpeed.Standard) })
        }
    }
}

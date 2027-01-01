// Settings → Appearance → App Icon (Discord: Alex): port of iOS
// Settings/AppIconSettings.swift. Switches Android launcher <activity-alias>
// components through AppIconManager while updating in-app icon previews live.

package me.yetone.alma.settings

import androidx.compose.foundation.Image
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.AppIconChoice
import me.yetone.alma.app.AppIconImages
import me.yetone.alma.app.AppIconManager
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosRow
import me.yetone.alma.design.IosSection
import me.yetone.alma.design.SettingsGrid
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Platform
import kotlin.math.roundToInt
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch

private val AppIconPreviewSize = 56.dp
private val AppIconRowRuleInset = SettingsGrid.cardPadX + AppIconPreviewSize + SettingsGrid.rowGapX

/**
 * A crisp rounded-square preview of an app icon choice, with a hairline border
 * so white-background icons remain distinct on light grouped cells.
 */
@Composable
internal fun AppIconThumbnail(choice: AppIconChoice, size: Dp) {
    val shape = RoundedCornerShape(size * 0.225f)
    Image(
        painter = me.yetone.alma.app.appIconPainter(choice.pickerDrawableRes, size),
        contentDescription = null,
        contentScale = ContentScale.Crop,
        modifier = Modifier
            .size(size)
            .clip(shape)
            .border(0.5.dp, Theme.Surface.separator, shape),
    )
}

/** The pictures of [AppIconPicker], decoded while the finger is still on its row (postmortem 679). */
internal fun warmAppIcons() {
    val resources = Platform.context.resources
    val px = (AppIconPreviewSize.value * resources.displayMetrics.density).roundToInt()
    AlmaApplication.app.scope.launch(Dispatchers.IO) {
        AppIconChoice.entries.forEach { AppIconImages.get(it.pickerDrawableRes, px, resources) }
    }
}

/** Settings → Appearance → App Icon. */
@Composable
internal fun AppIconPicker() {
    val context = LocalContext.current
    var error by remember { mutableStateOf<String?>(null) }
    val current = AppIconManager.current
    val choices = AppIconChoice.entries

    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) { AppIconManager.refresh(context) }

    SettingsPageScaffold("App icon") {
        IosSection(
            footer = "Changes Alma's icon on your Home Screen and in the app. Your launcher may take a moment to update.",
        ) {
            choices.forEachIndexed { index, choice ->
                val selected = choice == current
                IosRow(
                    onClick = {
                        Haptics.selection()
                        if (choice != current) {
                            AppIconManager.select(choice, context).onFailure { err ->
                                error = err.message ?: "Failed"
                            }
                        }
                    },
                    separator = index < choices.lastIndex,
                    separatorInset = AppIconRowRuleInset,
                ) {
                    AppIconThumbnail(choice, AppIconPreviewSize)
                    Spacer(Modifier.width(SettingsGrid.rowGapX))
                    Column(
                        Modifier.weight(1f),
                        verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY),
                    ) {
                        T(choice.title, IosFont.body, Theme.Text.primary, maxLines = 1)
                        T(choice.subtitle, IosFont.caption, Theme.Text.secondary)
                    }
                    Spacer(Modifier.width(SettingsGrid.checkGapX))
                    Sym(
                        "checkmark",
                        IosFont.body.semibold,
                        Theme.accent,
                        Modifier.alpha(if (selected) 1f else 0f),
                    )
                }
            }
        }
    }

    error?.let { message ->
        IosAlert(
            title = "Couldn't change app icon",
            message = message,
            buttons = listOf(AlertButton("OK") { error = null }),
            onDismiss = { error = null },
        )
    }
}

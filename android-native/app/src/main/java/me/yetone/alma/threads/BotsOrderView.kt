// Arrange the bots. Unlike the projects' order (ProjectOrderView) this one is
// kept by the computer: its sidebar and every phone show the same.
// Port of Threads/BotsOrderView.swift.

package me.yetone.alma.threads

import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.personal.BotAvatarCircle
import me.yetone.alma.support.Haptics

@Composable
fun BotsOrderView(app: AppModel, onDismiss: () -> Unit) {
    // The main bot is first everywhere, and no part of this.
    val bots = BotsSidebar.shownBots(app.bots.bots, hidingAlma = true)
    var errorText by remember { mutableStateOf<String?>(null) }

    fun order(ids: List<String>) {
        Haptics.selection()
        errorText = null
        app.bots.order(ids, app.api) { errorText = it }
    }

    IosSheet(onDismiss = onDismiss, background = Theme.Surface.grouped, medium = true) {
        Box(Modifier.fillMaxWidth().height(46.dp).padding(horizontal = 16.dp)) {
            Box(Modifier.align(Alignment.Center)) { NavTitle("Arrange Bots") }
            Box(Modifier.align(Alignment.CenterEnd)) { NavTextButton("Done") { onDismiss() } }
        }
        ReorderList(
            bots.map { it.id to it.name },
            faceWidth = 28.dp,
            contentPadding = PaddingValues(top = 42.dp, bottom = iosBottomInset),
            face = { id ->
                bots.firstOrNull { it.id == id }?.let { BotAvatarCircle(avatar = it.avatar, colorHex = it.color, size = 28.dp, seed = it.slug) }
            },
            after = {
                item {
                    errorText?.let {
                        T(it, IosFont.footnote, Theme.Text.destructive, Modifier.padding(horizontal = SettingsGrid.pagePadX + SettingsGrid.cardPadX, vertical = 7.dp))
                    }
                    IosSection(modifier = Modifier.padding(top = 22.dp)) {
                        val arranged = app.bots.arranged == true
                        IosRow(onClick = if (arranged) ({ order(emptyList()) }) else null, separator = false) {
                            T("Restore Default Order", IosFont.body, if (arranged) Theme.accent else Sys.secondaryLabel)
                        }
                    }
                }
            },
            onMove = ::order,
        )
    }
}

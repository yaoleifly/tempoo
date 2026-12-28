// Arrange projects for this phone. The list follows the Mac's sidebar
// order until the reader drags something here; from then on the phone
// keeps its own order (the Mac's is left alone) until "Restore Computer Order".
// Port of Threads/ProjectOrderView.swift.

package me.yetone.alma.threads

import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.support.Haptics

@Composable
fun ProjectOrderView(app: AppModel, onDismiss: () -> Unit) {
    val projects = ThreadGrouping.ordered(app.projectWorkspaces, app.projectOrder, { it.id }, { it.displayName })
    val followsMac = app.phoneProjectOrder == null

    IosSheet(onDismiss = onDismiss, background = Theme.Surface.grouped, medium = true) {
        // Measured at the medium detent: title centred 37pt below the
        // sheet's top edge, the list 102pt below it.
        Box(Modifier.fillMaxWidth().height(46.dp).padding(horizontal = 16.dp)) {
            Box(Modifier.align(Alignment.Center)) { NavTitle("Projects") }
            Box(Modifier.align(Alignment.CenterEnd)) { NavTextButton("Done") { onDismiss() } }
        }
        ReorderList(
            projects.map { it.id to it.displayName },
            footer = if (followsMac) "Following the order on your computer. Drag to arrange projects for this device only."
            else "Arranged on this device. Your computer keeps its own order.",
            contentPadding = PaddingValues(top = 42.dp, bottom = iosBottomInset),
            after = {
                item {
                    IosSection {
                        IosRow(onClick = if (followsMac) null else ({ Haptics.selection(); app.updatePhoneProjectOrder(null) }), separator = false) {
                            // A disabled List button reads secondaryLabel on iOS (measured 140 over white), not tertiary.
                            T("Restore Computer Order", IosFont.body, if (followsMac) Sys.secondaryLabel else Theme.accent)
                        }
                    }
                }
            },
        ) { ids ->
            Haptics.selection()
            app.updatePhoneProjectOrder(ids)
        }
    }
}

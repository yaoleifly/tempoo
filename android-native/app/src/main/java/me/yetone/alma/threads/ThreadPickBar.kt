package me.yetone.alma.threads

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Sym
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.floatingChrome
import me.yetone.alma.design.pressable

/** The chats list's select mode, at the foot of the list: how many are
 *  picked, Favorite (Unfavorite when every one already is), Delete, and Done.
 *  The desktop sidebar's Select Mode on a phone (Discord: ɴᴇᴋᴏ); iOS's
 *  ThreadPickBar. */
@Composable
internal fun ThreadPickBar(count: Int, allFavorited: Boolean, canArchive: Boolean, modifier: Modifier = Modifier, favorite: () -> Unit, archive: () -> Unit, delete: () -> Unit, done: () -> Unit) {
    Row(
        modifier.height(48.dp).floatingChrome(CircleShape).padding(start = 18.dp, end = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        T("$count selected", IosFont.subheadline.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary, maxLines = 1)
        Spacer(Modifier.width(12.dp))
        PickIcon(if (allFavorited) "star.slash" else "star", if (allFavorited) "Unfavorite" else "Favorite", Theme.Text.primary, count > 0, favorite)
        PickIcon("archivebox", "Archive", Theme.Text.primary, canArchive, archive)
        PickIcon("trash", "Delete", Theme.Text.destructive, count > 0, delete)
        PickIcon("xmark", "Done", Theme.Text.primary, true, done)
    }
}

@Composable
private fun PickIcon(name: String, label: String, tint: Color, enabled: Boolean, onClick: () -> Unit) {
    Box(
        Modifier.size(40.dp).pressable(enabled = enabled, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Sym(name, IosFont.body, if (enabled) tint else tint.copy(alpha = 0.35f), contentDescription = me.yetone.alma.support.L10n.tr(label))
    }
}

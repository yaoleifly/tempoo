// Every change the agent made to one file, oldest first, each as a line
// diff. A rewrite with a known previous version diffs against it; a fresh
// write shows all lines as added; an edit diffs old string against new.

package me.yetone.alma.artifacts

import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.iosBottomInset
import android.text.format.DateFormat
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.ContentUnavailable
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalNav
import me.yetone.alma.design.NavCircleButton
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.semibold
import java.util.Date

@Composable
fun FileChangesView(ws: WorkspaceModel, filePath: String) {
    val nav = LocalNav.current
    val group = ws.groups.firstOrNull { it.filePath == filePath }
    val context = LocalContext.current
    val changes = remember(group) { group?.writes.orEmpty().map { diffSides(it) } }
    val diffs = rememberDiffs(filePath, changes)
    val scrolls = remember(group) { HashMap<String, ScrollState>() }
    val look = rememberDiffLook()
    WorkspacePage(
        filePath.substringAfterLast('/'),
        trailing = {
            val rel = group?.relativePath
            if (rel != null && ws.workspaceId != null) {
                NavCircleButton("doc.text", "Open file") { nav?.push(WorkspaceRoute.File(rel)) }
            }
        },
    ) {
        if (group == null) {
            Box(Modifier.fillMaxSize().iosBottomSafeArea(), contentAlignment = Alignment.Center) {
                ContentUnavailable("No changes", "pencil.slash")
            }
            return@WorkspacePage
        }
        val timeFormat = remember(context) { DateFormat.getTimeFormat(context) }
        // A lazy list, with the diffs and their colours worked out off the main
        // thread: a file written whole (a few thousand lines, several times
        // over) composed at once froze the app until Android closed it.
        LazyColumn(
            Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 12.dp, bottom = 12.dp + iosBottomInset),
        ) {
            item(key = "summary") {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    DiffCount(group.added, group.removed, IosFont.footnote)
                    if (group.folder.isNotEmpty()) {
                        me.yetone.alma.design.PathLine(group.folder, IosFont.footnote, Sys.secondaryLabel)
                    }
                }
            }
            group.writes.forEachIndexed { i, w ->
                item(key = "h-${w.id}") {
                    Row(
                        Modifier.padding(top = 20.dp, bottom = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Sym(if (w.isEdit) "pencil.line" else "square.and.pencil", IosFont.caption.semibold, Sys.label)
                        T(if (w.isEdit) "Edited" else "Wrote", IosFont.subheadline.semibold, Sys.label)
                        T(timeFormat.format(Date.from(w.timestamp)), IosFont.footnote, Sys.secondaryLabel)
                        Spacer(Modifier.weight(1f))
                        if (group.writes.size > 1) {
                            T(
                                "${i + 1} of ${group.writes.size}",
                                IosFont.caption.copy(fontFeatureSettings = "tnum"), Sys.tertiaryLabel,
                            )
                        }
                    }
                }
                diffItems("r-${w.id}", diffs.getOrNull(i), look, scrolls.getOrPut(w.id) { ScrollState(0) }, outlined = false)
            }
        }
    }
}

private fun diffSides(w: FileWrite): DiffSides = when (val k = w.kind) {
    is FileWrite.Kind.Write -> DiffSides(k.previous ?: "", k.content)
    is FileWrite.Kind.Edit -> DiffSides(k.old, k.new)
}

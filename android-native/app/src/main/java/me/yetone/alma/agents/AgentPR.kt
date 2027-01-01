// The pull request an agent's folder is on, as on iOS (AgentPR.swift):
// the `#N` badge on a row, its Open / Fix CI / Merge actions, and the
// confirmation before a merge.

package me.yetone.alma.agents

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.UriHandler
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosConfirmationDialog
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.Sys
import me.yetone.alma.design.Theme
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.L10n

/** `#N` on a row: green when the checks passed, red when they failed, amber
 *  while they run, lavender once merged, grey for a draft or a closed one. */
@Composable
fun PRBadge(
    pr: HerdrPR,
    modifier: Modifier = Modifier,
    /** On a chat's row: the bare number, coloured only while the pull request is open. */
    quiet: Boolean = false,
) {
    val label = L10n.tr(prLabel(pr))
    if (quiet) {
        androidx.compose.material3.Text(
            "#${pr.number}",
            modifier.semantics { contentDescription = label },
            color = if (pr.state == HerdrPR.State.Open && !pr.draft) prTint(pr) else Theme.Text.tertiary,
            style = IosFont.footnote.copy(fontFeatureSettings = "tnum"),
            maxLines = 1,
        )
        return
    }
    val tint = prTint(pr)
    androidx.compose.material3.Text(
        "#${pr.number}",
        modifier
            .semantics { contentDescription = label }
            // Only the number carries the colour; the capsule is the same quiet
            // grey on every row, as on iOS (Discord: Alex).
            .background(me.yetone.alma.design.Theme.Text.primary.copy(alpha = 0.06f), CircleShape)
            .padding(horizontal = 5.dp, vertical = 1.dp),
        color = tint,
        style = IosFont.caption2.copy(fontWeight = FontWeight.SemiBold, fontFeatureSettings = "tnum"),
        maxLines = 1,
    )
}

@Composable
fun prTint(pr: HerdrPR): Color = when (pr.state) {
    HerdrPR.State.Merged -> Theme.Status.merged
    HerdrPR.State.Closed -> Sys.gray
    HerdrPR.State.Open -> when {
        pr.draft -> Sys.gray
        pr.checks == HerdrPR.Checks.Failure -> Theme.Status.failed
        pr.checks == HerdrPR.Checks.Pending -> Theme.Status.waiting
        else -> Theme.Status.done
    }
}

private fun prLabel(pr: HerdrPR): String = when (pr.state) {
    HerdrPR.State.Merged -> "Pull request ${pr.number}, merged"
    HerdrPR.State.Closed -> "Pull request ${pr.number}, closed"
    HerdrPR.State.Open -> when {
        pr.draft -> "Pull request ${pr.number}, draft"
        pr.checks == HerdrPR.Checks.Failure -> "Pull request ${pr.number}, checks failing"
        pr.checks == HerdrPR.Checks.Pending -> "Pull request ${pr.number}, checks running"
        else -> "Pull request ${pr.number}"
    }
}

/** Whether a chat's work is in origin's default branch, in words for its
 *  row's menu, as on iOS (LandedMark.summary). */
fun landedSummary(l: HerdrLanded): String {
    val base = l.base.ifEmpty { "origin" }
    return L10n.tr(
        when (l.state) {
            HerdrLanded.State.Dirty -> "Uncommitted changes in ${l.changes} files, not in $base yet"
            HerdrLanded.State.Ahead -> "Not merged into $base: ${l.ahead} commits ahead"
            HerdrLanded.State.Landed -> "Merged into $base"
        },
    )
}

/** A PR and the pane whose folder is on it: what the actions act on. */
data class PRTarget(
    val pr: HerdrPR,
    val pane: HerdrPane,
    /** The pane's computer, when the list holds several; the pane is as it knows it. */
    val agents: AgentsModel? = null,
) {
    val id: String get() = "${pane.id}#${pr.number}"
}

/** Open, Fix CI and Merge, for a row's context menu or a pane's More menu. */
fun prMenuItems(
    target: PRTarget,
    agents: AgentsModel,
    scope: CoroutineScope,
    uri: UriHandler,
    merge: (PRTarget) -> Unit,
): List<MenuItem> {
    val pr = target.pr
    val out = mutableListOf(
        MenuItem(L10n.tr("Open Pull Request #${pr.number}"), "arrow.triangle.pull", subtitle = pr.title.ifEmpty { null }) {
            runCatching { uri.openUri(pr.url) }
        },
    )
    if (pr.failing && target.pane.agent != null) {
        out += MenuItem("Fix CI", "wrench.and.screwdriver") {
            Haptics.selection()
            scope.launch {
                try {
                    (target.agents ?: agents).fixCI(pr, target.pane)
                    Haptics.notify(Haptics.Notify.Success)
                } catch (e: kotlinx.coroutines.CancellationException) {
                    throw e
                } catch (_: Throwable) {
                    Haptics.notify(Haptics.Notify.Error)
                }
            }
        }
    }
    if (pr.canMerge) out += MenuItem("Merge Pull Request…", "arrow.triangle.merge") { merge(target) }
    return out
}

/** Asks before a merge, then runs it on the computer and says if it failed. */
@Composable
fun PRMergeDialog(agents: AgentsModel?, merging: PRTarget?, setMerging: (PRTarget?) -> Unit) {
    val scope = rememberCoroutineScope()
    var failure by remember { mutableStateOf<String?>(null) }
    merging?.let { target ->
        IosConfirmationDialog(
            title = L10n.tr("Merge pull request #${target.pr.number}?"),
            message = "${target.pr.title}\n${target.pr.branch} → ${target.pr.base}",
            buttons = listOf(
                AlertButton("Merge") {
                    scope.launch {
                        try {
                            (target.agents ?: agents)?.mergePR(target.pr, target.pane)
                            Haptics.notify(Haptics.Notify.Success)
                        } catch (e: kotlinx.coroutines.CancellationException) {
                            throw e
                        } catch (e: Throwable) {
                            Haptics.notify(Haptics.Notify.Error)
                            failure = e.message ?: e.toString()
                        }
                    }
                },
                AlertButton("Cancel", AlertButton.Role.Cancel),
            ),
            onDismiss = { setMerging(null) },
        )
    }
    failure?.let { msg ->
        IosAlert("Couldn't merge", msg, listOf(AlertButton("OK", AlertButton.Role.Cancel)), onDismiss = { failure = null })
    }
}

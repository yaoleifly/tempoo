// Native Android Runs / Autopilot view for Boards (docs/board-autopilot.md):
// Morning digest KPI card, tappable Attempt Strip, Compose Canvas Progress
// Curve, Trying / Kept / Next keyboard-safe LazyColumn (PM-708), Diff sheet,
// inline idea queue, 10s Replay, and Merge / Open PR actions.

package me.yetone.alma.agents

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.design.*
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import java.util.Locale

private val KeptGreen = Color(0xFF62846D)
private val KeptGreenDark = Color(0xFF8DB19A)
private val BadRose = Color(0xFF9B6E6A)
private val BadRoseDark = Color(0xFFBE9392)

private enum class RunTab(val label: String) {
    Trying("Trying"), Kept("Kept"), Next("Next")
}

@Composable
private fun RunText(
    text: String,
    style: TextStyle,
    color: Color,
    modifier: Modifier = Modifier,
    maxLines: Int = Int.MAX_VALUE,
) {
    Text(text, modifier, color = color, style = style, maxLines = maxLines, overflow = TextOverflow.Ellipsis)
}

@Composable
internal fun BoardRunsContent(
    boardId: String,
    api: AlmaApi?,
    store: BoardStore,
    topPadding: Dp,
    selectedCardId: String?,
    onSelectCard: (String) -> Unit,
    openPane: (String) -> Unit,
    openSettings: () -> Unit,
    onAlert: (String, String) -> Unit,
) {
    val scope = rememberCoroutineScope()
    val keptColor = if (LocalDark.current) KeptGreenDark else KeptGreen
    var tab by remember { mutableStateOf(RunTab.Trying) }
    var showUndone by remember { mutableStateOf(false) }
    var newIdea by remember { mutableStateOf("") }
    var acting by remember { mutableStateOf(false) }
    var diffDetail by remember { mutableStateOf<BoardAttemptDetail?>(null) }
    var replayCount by remember { mutableStateOf<Int?>(null) }

    val overview = store.runsOverviews[boardId]
    val activeCardId = selectedCardId ?: overview?.runs?.firstOrNull()?.cardId
    val runDetail = activeCardId?.let { store.runDetails[it] }

    LaunchedEffect(boardId, store.runRevision, api, activeCardId) {
        val a = api ?: return@LaunchedEffect
        runCatching {
            val ov = a.boardRuns(boardId)
            store.runsOverviews[boardId] = ov
            val cid = activeCardId ?: ov.runs.firstOrNull()?.cardId
            if (cid != null) {
                if (selectedCardId == null) onSelectCard(cid)
                val det = a.cardRun(cid, store.runDetails[cid]?.run?.etag)
                if (!det.unchanged) store.runDetails[cid] = det
            }
        }
    }

    fun doAction(title: String, block: suspend (AlmaApi) -> Unit) {
        val a = api ?: return
        if (acting) return
        acting = true
        scope.launch {
            try {
                block(a)
                store.runsOverviews[boardId] = a.boardRuns(boardId)
                activeCardId?.let { cid ->
                    val det = a.cardRun(cid, null)
                    if (!det.unchanged) store.runDetails[cid] = det
                }
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                Haptics.notify(Haptics.Notify.Error)
                onAlert(title, ErrorText.of(e, e.toString()))
            } finally {
                acting = false
            }
        }
    }

    fun openAttemptDiff(cardId: String, attemptId: String) {
        val a = api ?: return
        scope.launch {
            runCatching { a.attemptDetail(cardId, attemptId) }
                .onSuccess { if (it != null) diffDetail = it }
                .onFailure { onAlert("Diff", ErrorText.of(it, it.toString())) }
        }
    }

    val run = runDetail?.run
    if (run == null) {
        Box(Modifier.fillMaxSize().padding(top = topPadding), contentAlignment = Alignment.Center) {
            ContentUnavailable(
                "No Autopilot runs yet",
                "waveform.path.ecg",
                "Enable Autopilot on the board or start it on any card — AI automatically chooses and tests the right check.",
            ) {
                BorderedButton("Board Settings") { openSettings() }
            }
        }
        return
    }

    val allAttempts = runDetail.attempts
    val visibleAttempts = remember(allAttempts, replayCount) {
        val n = replayCount
        if (n == null || n >= allAttempts.size) allAttempts else allAttempts.take(n.coerceAtLeast(1))
    }
    val kept = remember(visibleAttempts) { visibleAttempts.filter { it.status == "kept" }.reversed() }
    val undone = remember(visibleAttempts) {
        visibleAttempts.filter { it.status in setOf("undone", "rework", "crash", "rejected") }.reversed()
    }

    LaunchedEffect(replayCount, allAttempts.size) {
        val cur = replayCount ?: return@LaunchedEffect
        if (allAttempts.size <= 1 || cur >= allAttempts.size) {
            replayCount = null
            return@LaunchedEffect
        }
        val stepMs = (10_000L / allAttempts.size.coerceAtLeast(1)).coerceIn(120L, 600L)
        delay(stepMs)
        replayCount = cur + 1
    }

    LazyColumn(
        modifier = Modifier.fillMaxSize().imePadding(),
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = topPadding + 10.dp, bottom = 28.dp + iosBottomInset),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        // Run selector strip when multiple cards have runs
        val runs = overview?.runs.orEmpty()
        if (runs.size > 1) {
            item("run-picker") {
                Row(
                    Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    for (rs in runs) {
                        val sel = rs.cardId == run.cardId
                        Row(
                            Modifier
                                .clip(CircleShape)
                                .background(if (sel) Theme.Text.primary.copy(alpha = 0.12f) else Theme.Surface.card)
                                .clickable {
                                    Haptics.selection()
                                    replayCount = null
                                    onSelectCard(rs.cardId)
                                }
                                .padding(horizontal = 12.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Box(Modifier.size(6.dp).clip(CircleShape).background(runStatusColor(rs.status, keptColor)))
                            RunText(rs.cardTitle, IosFont.footnote.copy(fontWeight = if (sel) FontWeight.SemiBold else FontWeight.Normal), Theme.Text.primary, maxLines = 1)
                            RunText("${rs.keptCount}/${rs.totalAttempts}", IosFont.caption, Theme.Text.secondary, maxLines = 1)
                        }
                    }
                }
            }
        }

        // Morning Digest KPI Card
        item("kpi") {
            Column(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(Theme.Surface.card).padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Box(Modifier.size(8.dp).clip(CircleShape).background(runStatusColor(run.status, keptColor)))
                    RunText(run.cardTitle, IosFont.headline, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    RunText(runStatusLabel(run.status), IosFont.caption.semibold, runStatusColor(run.status, keptColor), maxLines = 1)
                }
                val metric = run.verify?.metric
                if (metric != null && run.bestMetric != null) {
                    val headline = if (run.baselineMetric != null) {
                        "${metric.name}: ${metric.format(run.baselineMetric)} → ${metric.format(run.bestMetric)}"
                    } else {
                        "${metric.name}: ${metric.format(run.bestMetric)}"
                    }
                    RunText(headline, IosFont.subheadline.semibold, Theme.Text.primary, maxLines = 1)
                }
                val costStr = if (run.costUsd > 0) " · ${String.format(Locale.US, "$%.2f", run.costUsd)}" else ""
                RunText("${run.totalAttempts} attempts · ${run.keptCount} kept · ${run.undoneCount} undone$costStr", IosFont.footnote, Theme.Text.secondary, maxLines = 1)
                run.statusReason?.let { RunText(it, IosFont.footnote, Theme.Text.secondary, maxLines = 2) }
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (run.status == "running") {
                        BorderedButton("Pause") { if (!acting) doAction("Pause") { it.pauseCardRun(run.cardId, false) } }
                    } else if (run.status == "paused" || run.status == "needs_you") {
                        BorderedButton("Resume") { if (!acting) doAction("Resume") { it.pauseCardRun(run.cardId, true) } }
                    }
                    if (run.status in setOf("running", "paused", "needs_you")) {
                        BorderedButton("Stop") { if (!acting) doAction("Stop") { it.stopCardRun(run.cardId) } }
                    }
                    Spacer(Modifier.weight(1f))
                    if (allAttempts.size > 1) {
                        BorderedButton(if (replayCount == null) "Replay" else "Stop") {
                            replayCount = if (replayCount == null) 1 else null
                        }
                    }
                }
            }
        }

        // Attempt Strip + Progress Curve
        item("viz") {
            Column(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(Theme.Surface.card).padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    T("Attempt timeline", IosFont.footnote.semibold, Theme.Text.secondary, Modifier.weight(1f))
                    run.verify?.command?.let { RunText(it, IosFont.caption.monospaced, Theme.Text.tertiary, Modifier.widthIn(max = 180.dp), maxLines = 1) }
                }
                Row(
                    Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    for (att in visibleAttempts) {
                        Box(
                            Modifier
                                .size(width = 16.dp, height = 20.dp)
                                .clip(RoundedCornerShape(3.dp))
                                .background(attemptTileColor(att.status, keptColor))
                                .clickable {
                                    Haptics.selection()
                                    openAttemptDiff(run.cardId, att.id)
                                },
                        )
                    }
                }
                val metric = run.verify?.metric
                if (metric != null) {
                    ProgressCurveCanvas(visibleAttempts, metric, keptColor, Theme.Text.primary, Theme.Text.tertiary)
                }
            }
        }

        // Sub-tabs: Trying | Kept | Next
        item("tabs") {
            Row(
                Modifier.fillMaxWidth().height(36.dp).clip(CircleShape).background(Theme.Palette.secondary).padding(2.dp),
            ) {
                for (t in RunTab.entries) {
                    val on = tab == t
                    Box(
                        Modifier
                            .weight(1f)
                            .fillMaxHeight()
                            .clip(CircleShape)
                            .background(if (on) Theme.Surface.card else Color.Transparent)
                            .clickable { Haptics.selection(); tab = t },
                        contentAlignment = Alignment.Center,
                    ) {
                        T(t.label, IosFont.footnote.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Medium), if (on) Theme.Text.primary else Theme.Text.secondary)
                    }
                }
            }
        }

        when (tab) {
            RunTab.Trying -> {
                items(run.tracks, key = { "tr:${it.id}" }) { tr ->
                    Column(
                        Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Theme.Surface.card).padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                            RunText(tr.label, IosFont.subheadline.semibold, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                            RunText(tr.state, IosFont.caption, Theme.Text.secondary, maxLines = 1)
                        }
                        tr.progress?.let { RunText(it.line, IosFont.footnote, Theme.Text.secondary, maxLines = 1) }
                        tr.branch?.let { RunText(it, IosFont.caption.monospaced, Theme.Text.tertiary, maxLines = 1) }
                        tr.error?.let { RunText(it, IosFont.footnote, Sys.red, maxLines = 2) }
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            tr.paneId?.let { pane -> BorderedButton("Open Chat") { openPane(pane) } }
                            if (run.status == "running" && tr.state == "editing") {
                                BorderedButton("Verify Now") {
                                    if (!acting) doAction("Verify") { it.checkCardRun(run.cardId, tr.id) }
                                }
                            }
                        }
                    }
                }
                if (undone.isNotEmpty()) {
                    item("undone-header") {
                        Row(
                            Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Theme.Surface.card)
                                .clickable { showUndone = !showUndone }.padding(horizontal = 14.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            RunText("${undone.size} undone", IosFont.footnote.semibold, Theme.Text.secondary, Modifier.weight(1f))
                            Sym(if (showUndone) "chevron.down" else "chevron.right", 11.dp, Theme.Text.tertiary)
                        }
                    }
                    if (showUndone) {
                        items(undone.take(15), key = { "un:${it.id}" }) { att ->
                            Column(
                                Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Theme.Surface.card)
                                    .clickable { openAttemptDiff(run.cardId, att.id) }.padding(12.dp),
                                verticalArrangement = Arrangement.spacedBy(3.dp),
                            ) {
                                Row(Modifier.fillMaxWidth()) {
                                    RunText("#${att.seq} · ${att.status}", IosFont.caption.semibold, Theme.Text.secondary, Modifier.weight(1f))
                                    val metric = run.verify?.metric
                                    if (att.metric != null && metric != null) {
                                        RunText(metric.format(att.metric), IosFont.caption, Theme.Text.secondary)
                                    }
                                }
                                (att.hypothesis ?: att.reason)?.let { RunText(it, IosFont.footnote, Theme.Text.tertiary, maxLines = 2) }
                            }
                        }
                    }
                }
            }

            RunTab.Kept -> {
                if (kept.isNotEmpty()) {
                    item("land-actions") {
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            BorderedButton("Merge") {
                                if (!acting) doAction("Land") {
                                    val res = it.landCardRun(run.cardId, run.bestTrackId, "merge", true)
                                    Haptics.notify(Haptics.Notify.Success)
                                    onAlert("Landed", res)
                                }
                            }
                            BorderedButton("Open PR") {
                                if (!acting) doAction("Open PR") {
                                    val res = it.landCardRun(run.cardId, run.bestTrackId, "pr", false)
                                    Haptics.notify(Haptics.Notify.Success)
                                    onAlert("Pull Request", res)
                                }
                            }
                        }
                    }
                }
                if (kept.isEmpty()) {
                    item("no-kept") {
                        T("No improvements kept yet.", IosFont.subheadline, Theme.Text.secondary, Modifier.padding(8.dp))
                    }
                } else {
                    items(kept, key = { "kp:${it.id}" }) { att ->
                        Column(
                            Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Theme.Surface.card)
                                .border(1.dp, keptColor.copy(alpha = 0.3f), RoundedCornerShape(14.dp))
                                .clickable { openAttemptDiff(run.cardId, att.id) }.padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                RunText("#${att.seq}", IosFont.subheadline.semibold, keptColor)
                                val metric = run.verify?.metric
                                if (att.metric != null && metric != null) {
                                    RunText(metric.format(att.metric), IosFont.subheadline.semibold, Theme.Text.primary)
                                }
                                Spacer(Modifier.weight(1f))
                                if (att.diffStat.files > 0) {
                                    RunText("+${att.diffStat.insertions} -${att.diffStat.deletions}", IosFont.caption, Theme.Text.secondary)
                                }
                            }
                            (att.hypothesis ?: att.reason)?.let { RunText(it, IosFont.footnote, Theme.Text.primary, maxLines = 2) }
                        }
                    }
                }
            }

            RunTab.Next -> {
                item("add-idea") {
                    IosSection {
                        IosRow(separator = false) {
                            FormField(newIdea, { newIdea = it }, "Queue next idea…", Modifier.weight(1f), ImeAction.Send)
                            Spacer(Modifier.width(8.dp))
                            BorderedButton("Add") {
                                if (newIdea.isNotBlank() && !acting) {
                                    val txt = newIdea.trim()
                                    newIdea = ""
                                    doAction("Queue") { it.queueCardIdea(run.cardId, text = txt) }
                                }
                            }
                        }
                    }
                }
                items(run.nextQueue, key = { "q:${it.id}" }) { q ->
                    Row(
                        Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Theme.Surface.card).padding(12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        RunText(q.text, IosFont.subheadline, Theme.Text.primary, Modifier.weight(1f), maxLines = 3)
                        Box(Modifier.size(28.dp).pressable { doAction("Remove") { it.queueCardIdea(run.cardId, removeId = q.id) } }, contentAlignment = Alignment.Center) {
                            Sym("xmark", 12.dp, Theme.Text.tertiary)
                        }
                    }
                }
            }
        }
    }

    diffDetail?.let { det ->
        BoardAttemptDiffSheet(det, keptColor) { diffDetail = null }
    }
}

@Composable
private fun ProgressCurveCanvas(
    attempts: List<BoardAttemptRecord>,
    metric: BoardMetricSpec,
    keptColor: Color,
    lineColor: Color,
    mutedColor: Color,
) {
    Canvas(Modifier.fillMaxWidth().height(110.dp)) {
        val pts = attempts.mapIndexedNotNull { i, a ->
            val v = a.metric ?: return@mapIndexedNotNull null
            Triple(i, v, a.status == "kept" || a.status == "baseline")
        }
        if (pts.isEmpty()) return@Canvas
        var minV = pts.minOf { it.second }
        var maxV = pts.maxOf { it.second }
        metric.target?.let {
            minV = minOf(minV, it)
            maxV = maxOf(maxV, it)
        }
        val span = (maxV - minV).coerceAtLeast(1e-9)
        val pad = 8.dp.toPx()
        val cw = (size.width - pad * 2).coerceAtLeast(1f)
        val ch = (size.height - pad * 2).coerceAtLeast(1f)
        fun toX(i: Int) = if (attempts.size <= 1) size.width / 2f else pad + cw * i.toFloat() / (attempts.size - 1).toFloat()
        fun toY(v: Double) = pad + ch * (1.0 - (v - minV) / span).toFloat()

        metric.target?.let { t ->
            val ty = toY(t)
            drawLine(
                color = keptColor.copy(alpha = 0.45f),
                start = Offset(pad, ty),
                end = Offset(size.width - pad, ty),
                strokeWidth = 1.dp.toPx(),
                pathEffect = PathEffect.dashPathEffect(floatArrayOf(10f, 8f)),
            )
        }

        val path = Path()
        var started = false
        var best = 0.0
        var lastY = 0f
        for ((idx, v, isKept) in pts) {
            if (!isKept) continue
            val x = toX(idx)
            if (!started) {
                best = v
                val y = toY(best)
                path.moveTo(x, y)
                started = true
                lastY = y
            } else {
                val better = if (metric.direction == "higher") v > best else v < best
                if (better) best = v
                val y = toY(best)
                path.lineTo(x, lastY)
                path.lineTo(x, y)
                lastY = y
            }
        }
        if (started) {
            path.lineTo(toX(attempts.lastIndex), lastY)
            drawPath(path, color = lineColor.copy(alpha = 0.82f), style = Stroke(width = 1.8.dp.toPx()))
        }
        for ((idx, v, isKept) in pts) {
            val r = if (isKept) 3.dp.toPx() else 2.dp.toPx()
            drawCircle(
                color = if (isKept) keptColor else mutedColor.copy(alpha = 0.45f),
                radius = r,
                center = Offset(toX(idx), toY(v)),
            )
        }
    }
}

@Composable
private fun BoardAttemptDiffSheet(detail: BoardAttemptDetail, keptColor: Color, onDismiss: () -> Unit) {
    val badColor = if (LocalDark.current) BadRoseDark else BadRose
    val statusTitle = when (detail.attempt.status) {
        "kept" -> "Kept"
        "undone" -> "Undone"
        "baseline" -> "Baseline"
        "crash" -> "Failed"
        "rejected" -> "Rejected"
        else -> detail.attempt.status
    }
    IosSheet(onDismiss, background = Theme.Surface.grouped, medium = false) {
        NavBar(
            title = { NavTitle("#${detail.attempt.seq} · $statusTitle") },
            trailing = { NavTextButton("Done", weight = FontWeight.SemiBold) { onDismiss() } },
        )
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(16.dp).iosBottomSafeArea(),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            (detail.attempt.hypothesis ?: detail.attempt.reason)?.let { RunText(it, IosFont.subheadline, Theme.Text.primary) }
            if (detail.diff.isNotEmpty()) {
                T("Git Diff", IosFont.caption.semibold, Theme.Text.secondary)
                SelectionContainer {
                    Column(
                        Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)).background(Theme.Surface.card)
                            .horizontalScroll(rememberScrollState()).padding(vertical = 8.dp),
                    ) {
                        for (rawLine in detail.diff.lineSequence().take(400)) {
                            val line = rawLine.replace("\t", "    ")
                            val col = when {
                                line.startsWith("+") && !line.startsWith("+++") -> keptColor
                                line.startsWith("-") && !line.startsWith("---") -> badColor
                                line.startsWith("@@") -> Theme.Text.secondary
                                else -> Theme.Text.primary
                            }
                            val bg = when {
                                line.startsWith("+") && !line.startsWith("+++") -> keptColor.copy(alpha = 0.12f)
                                line.startsWith("-") && !line.startsWith("---") -> badColor.copy(alpha = 0.12f)
                                line.startsWith("@@") -> Theme.Text.primary.copy(alpha = 0.04f)
                                else -> Color.Transparent
                            }
                            Text(
                                line,
                                color = col,
                                style = IosFont.caption.monospaced,
                                softWrap = false,
                                modifier = Modifier.fillMaxWidth().background(bg).padding(horizontal = 10.dp, vertical = 1.dp),
                            )
                        }
                    }
                }
            }
            if (detail.log.isNotEmpty()) {
                T("Verification Output", IosFont.caption.semibold, Theme.Text.secondary)
                SelectionContainer {
                    Text(
                        detail.log.replace("\t", "    "),
                        color = Theme.Text.secondary,
                        style = IosFont.caption.monospaced,
                        modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)).background(Theme.Surface.card).padding(10.dp),
                    )
                }
            }
        }
    }
}

@Composable
private fun runStatusColor(status: String, keptColor: Color): Color = when (status) {
    "running" -> keptColor
    "needs_you" -> Theme.Status.waiting
    "completed" -> keptColor
    else -> Color.Gray
}

private fun runStatusLabel(status: String): String = when (status) {
    "running" -> "Running"
    "paused" -> "Paused"
    "needs_you" -> "Needs You"
    "completed" -> "Completed"
    "stopped" -> "Stopped"
    else -> status
}

private fun attemptTileColor(status: String, keptColor: Color): Color = when (status) {
    "kept" -> keptColor.copy(alpha = 0.85f)
    "baseline" -> Color.Gray.copy(alpha = 0.45f)
    "crash", "rejected" -> BadRose.copy(alpha = 0.65f)
    else -> Color.Gray.copy(alpha = 0.18f)
}

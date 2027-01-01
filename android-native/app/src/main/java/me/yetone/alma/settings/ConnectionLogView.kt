// The phone's own account of its tunnel and thread socket, for the moments
// a message fails to land and there is no Mac console to look at.
// Port of Settings/ConnectionLogView.swift.

package me.yetone.alma.settings

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.ConnectionStatus
import me.yetone.alma.design.*
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Log
import me.yetone.alma.support.LogEntry
import me.yetone.alma.support.LogStore
import android.app.DatePickerDialog
import android.app.TimePickerDialog
import android.content.Intent
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.File
import java.time.Duration
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

@Composable
fun ConnectionLogView(app: AppModel) {
    var entries by remember { mutableStateOf(LogStore.snapshot()) }
    var copied by remember { mutableStateOf(false) }
    var exportMenu by remember { mutableStateOf(false) }
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val nav = LocalNav.current

    LaunchedEffect(Unit) {
        while (isActive) {
            delay(1000)
            val fresh = LogStore.snapshot()
            if (fresh != entries) entries = fresh
        }
    }

    fun header(): String {
        val status = when (val s = app.status) {
            ConnectionStatus.Online -> app.route?.let { "connected (${it.name.lowercase()}${app.road?.let { d -> ", ${d.name.lowercase()}" } ?: ""})" } ?: "connected"
            ConnectionStatus.Connecting -> "connecting"
            is ConnectionStatus.Offline -> "offline: ${s.reason}"
            ConnectionStatus.Unpaired -> "unpaired"
        }
        val now = ZonedDateTime.now(ZoneId.systemDefault()).format(DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.MEDIUM))
        return "${Log.deviceLine} · $status · $now"
    }

    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        Column(Modifier.fillMaxSize()) {
            Spacer(Modifier.height(SettingsGrid.navBarH))
            if (entries.isEmpty()) {
                Box(Modifier.fillMaxWidth().weight(1f), contentAlignment = Alignment.Center) {
                    ContentUnavailable("Nothing logged yet", "waveform.path", "Connection and send activity shows up here.")
                }
            } else {
                val list = rememberLazyListState(initialFirstVisibleItemIndex = (entries.size - 1).coerceAtLeast(0))
                // `.onAppear { proxy.scrollTo(last.id, anchor: .bottom) }`
                LaunchedEffect(Unit) { list.scrollToItem((entries.size - 1).coerceAtLeast(0)) }
                LazyColumn(
                    Modifier.fillMaxWidth().weight(1f).glassSource(),
                    state = list,
                    contentPadding = PaddingValues(bottom = iosBottomInset),
                ) {
                    items(entries, key = { it.id }) { e ->
                        // A plain List row: the 6pt insets plus ~1.5pt more each side, and
                        // a one-line entry still takes the 52pt row (measured on iOS 26).
                        Row(e, Modifier.padding(horizontal = SettingsGrid.pagePadX, vertical = SettingsGrid.plainRowPadY).heightIn(min = SettingsGrid.plainRowMinH))
                    }
                }
            }
        }
        NavBar(
            title = { NavTitle("Connection log") },
            leading = { NavCircleButton("chevron.left", "Back") { nav?.pop() } },
            trailing = {
                Box {
                    NavCircleButton("square.and.arrow.up", "Export log") { exportMenu = true }
                    IosMenu(exportMenu, { exportMenu = false }, listOf(
                        MenuItem.Header("Export"),
                        MenuItem("Last hour", "clock") { scope.launch { exportLog(context, header(), Duration.ofHours(1)) } },
                        MenuItem("Last 6 hours", "clock") { scope.launch { exportLog(context, header(), Duration.ofHours(6)) } },
                        MenuItem("Last 24 hours", "clock") { scope.launch { exportLog(context, header(), Duration.ofHours(24)) } },
                        MenuItem("Everything", "doc.on.doc") { scope.launch { exportLog(context, header(), null) } },
                        MenuItem.Divider,
                        MenuItem("Custom range…", "calendar") {
                            pickRange(context) { from, to -> scope.launch { exportLog(context, header(), from, to) } }
                        },
                    ), alignment = Alignment.TopEnd)
                }
                Box(
                    Modifier.size(44.dp).floatingChrome(CircleShape)
                        .pressable(entries.isNotEmpty()) {
                            val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                            cm.setPrimaryClip(ClipData.newPlainText("Connection log", header() + "\n" + LogStore.text()))
                            Haptics.selection()
                            copied = true
                            scope.launch { delay(1500); copied = false }
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    AnimatedContent(
                        copied,
                        transitionSpec = { (fadeIn(Motion.snappy()) + scaleIn(Motion.snappy(), 0.8f)) togetherWith (fadeOut(Motion.snappy()) + scaleOut(Motion.snappy(), 0.8f)) },
                        label = "copy",
                    ) { done ->
                        Sym(if (done) "checkmark" else "doc.on.doc", 17.dp, if (entries.isEmpty()) Sys.tertiaryLabel else Sys.label, contentDescription = "Copy log")
                    }
                }
            },
            // The sheet already sits below the status bar.
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.background,
            inSheet = true,
        )
    }
}

@Composable
private fun Row(entry: LogEntry, modifier: Modifier = Modifier) {
    Column(modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(SettingsGrid.plainRowGapY, Alignment.CenterVertically)) {
        androidx.compose.foundation.layout.Row(horizontalArrangement = Arrangement.spacedBy(SettingsGrid.plainRowGapX), verticalAlignment = Alignment.CenterVertically) {
            T(LogStore.stamp.format(entry.at), IosFont.caption2.monospaced, Theme.Text.tertiary, maxLines = 1)
            T(
                entry.category, IosFont.caption2.monospaced, Theme.Text.tertiary,
                Modifier.clip(RoundedCornerShape(SettingsGrid.tagRadius)).background(Theme.Surface.code).padding(horizontal = SettingsGrid.tagPadX, vertical = SettingsGrid.tagPadY),
                maxLines = 1,
            )
        }
        SelectionContainer {
            T(entry.message, IosFont.caption.monospaced, if (entry.level == LogEntry.Level.Error) Theme.Text.destructive else Theme.Text.primary)
        }
    }
}

/** The log from [from] to [to] (now when null) as a .txt in the share sheet. */
private suspend fun exportLog(context: Context, header: String, ago: Duration?) =
    exportLog(context, header, ago?.let { Instant.now().minus(it) }, null)

private suspend fun exportLog(context: Context, header: String, from: Instant?, to: Instant?) {
    val file = withContext(Dispatchers.IO) {
        val lines = LogStore.range(from, to)
        val range = "${from?.let { LogStore.fullStamp.format(it) } ?: "…"} – ${LogStore.fullStamp.format(to ?: Instant.now())}"
        val dir = File(context.cacheDir, "share").apply { mkdirs() }
        val name = "alma-connection-log-${DateTimeFormatter.ofPattern("yyyyMMdd-HHmmss").withZone(ZoneId.systemDefault()).format(Instant.now())}.txt"
        File(dir, name).also { f ->
            f.writeText(buildString {
                append(header).append('\n')
                append(range).append(" · ").append(lines.size).append(" lines\n\n")
                for (e in lines) append(LogStore.format(e, full = true)).append('\n')
            })
        }
    }
    Log.app.info("connection log exported: ${file.length()} B")
    val uri = FileProvider.getUriForFile(context, "${context.packageName}.files", file)
    val send = Intent(Intent.ACTION_SEND).apply {
        type = "text/plain"
        putExtra(Intent.EXTRA_STREAM, uri)
        putExtra(Intent.EXTRA_SUBJECT, file.name)
        clipData = ClipData.newRawUri(file.name, uri)
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    context.startActivity(Intent.createChooser(send, null).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
}

/** Start, then end: a date and a time each, as the platform pickers ask. */
private fun pickRange(context: Context, done: (Instant, Instant) -> Unit) {
    val now = LocalDateTime.now()
    fun pick(title: String, initial: LocalDateTime, then: (LocalDateTime) -> Unit) {
        DatePickerDialog(context, { _, y, m, d ->
            TimePickerDialog(context, { _, h, min -> then(LocalDateTime.of(y, m + 1, d, h, min)) }, initial.hour, initial.minute, true)
                .apply { setTitle(title) }.show()
        }, initial.year, initial.monthValue - 1, initial.dayOfMonth).apply {
            setTitle(title)
            datePicker.maxDate = System.currentTimeMillis()
        }.show()
    }
    val zone = ZoneId.systemDefault()
    pick(me.yetone.alma.support.L10n.tr("From"), now.minusHours(1)) { start ->
        pick(me.yetone.alma.support.L10n.tr("To"), now) { end ->
            val a = start.atZone(zone).toInstant()
            val b = end.atZone(zone).toInstant().plusSeconds(59)
            if (b.isAfter(a)) done(a, b) else done(b, a)
        }
    }
}

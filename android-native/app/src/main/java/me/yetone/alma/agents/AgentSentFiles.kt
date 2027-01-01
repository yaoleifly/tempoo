// The files an agent sends the user with `alma send file|photo|widget …`
// (electron/herdr/send-skill.ts) show under its steps as the desktop shows
// them (desktop-native/internal/app/hdc_filecards.go, hdcSentCards): a
// picture as a picture, a widget's page drawn as Alma's chat draws
// widgetRenderer, any other file as a card that opens it. The
// computer serves them from GET /api/herdr/sent, and only a path a call in
// the pane's own transcript sent (server-go/internal/herdr/sent.go).

package me.yetone.alma.agents

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.webkit.MimeTypeMap
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.core.content.FileProvider
import kotlinx.coroutines.CancellationException
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ChatFileParts
import me.yetone.alma.chat.ChatVideoCard
import me.yetone.alma.chat.FileChip
import me.yetone.alma.chat.WidgetPlaceholder
import me.yetone.alma.chat.WidgetView
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.pressable
import me.yetone.alma.support.RemoteImage
import java.io.File

object HerdrSent {
    /** One file an `alma send` gave the user, and what the agent said it is
     *  (its caption); a widget's is a page to draw, titled by its caption. */
    data class Sent(val path: String, val widget: Boolean = false, val caption: String = "")

    /** The files a call sent the user, in order. */
    fun files(tool: HerdrToolCall?): List<String> = sends(tool).map { it.path }

    /** What a call sent the user, in order. */
    fun sends(tool: HerdrToolCall?): List<Sent> = tool?.sent ?: emptyList()

    /**
     * Reads what a call sent ([HerdrToolCall.sent]) as hdcSentCalls on the
     * desktop does: what `alma send` printed says it, whatever the command
     * line looks like (`"$A" send file …`, `"$F"`, a script), and even when a
     * later step failed. Without that, as with an older CLI, the command line
     * of a finished, successful shell call does. The caption is on the line
     * after it; a CLI from before captions printed none, and there it is the
     * words the command line has after the path.
     */
    internal fun read(tool: HerdrToolCall): List<Sent> {
        if (!tool.done) return emptyList()
        val command = if (tool.name == "Bash") tool.string("command") else null
        val said = said(tool.result ?: "")
        if (said.isEmpty()) return if (tool.isError || command == null) emptyList() else sends(command)
        // A widget's page runs, and can write to the agent. Words in a file
        // the agent only read must not draw one: it stays a card.
        val asked = command != null && command.contains("send widget")
        val named = (command?.let { sends(it) } ?: emptyList()).toMutableList()
        return said.map { s ->
            // One send, one line.
            val n = named.indexOfFirst { it.path == s.path && it.widget == s.widget }
            val fromCommand = if (n >= 0) named.removeAt(n).caption else ""
            s.copy(widget = s.widget && asked, caption = s.caption.ifEmpty { fromCommand })
        }
    }

    /** What several calls sent, each file once, where it first came: a
     *  caption said later is the one that counts. */
    internal fun once(sent: List<Sent>): List<Sent> {
        val out = LinkedHashMap<String, Sent>()
        for (s in sent) {
            val had = out[s.path]
            if (had == null) out[s.path] = s
            else if (s.caption.isNotEmpty()) out[s.path] = had.copy(caption = s.caption)
        }
        return out.values.toList()
    }

    /** What the lines `alma send` prints in a herdr pane (bin/alma) say was
     *  sent, in order. An older CLI's bare file name says too little. */
    internal fun said(output: String): List<Sent> {
        if (!output.contains("their Alma chat")) return emptyList()
        val out = ArrayList<Sent>()
        // The line before was a send's: this one may say what it is.
        var after = false
        for (line in output.lineSequence()) {
            val captioned = after
            after = false
            if (captioned && line.startsWith(CAPTION)) {
                out[out.size - 1] = out[out.size - 1].copy(caption = line.substring(CAPTION.length).trim())
                continue
            }
            if (!line.startsWith(SENT)) continue
            val l = line.trimEnd()
            val widget = l.endsWith(AS_WIDGET)
            if (!widget && !l.endsWith(AS_FILE)) continue
            val path = l.substring(SENT.length, l.length - (if (widget) AS_WIDGET else AS_FILE).length)
            if (path.startsWith("/")) out.add(Sent(clean(path), widget))
            else if (windowsPath.containsMatchIn(path)) out.add(Sent(path, widget))
            else continue
            after = true
        }
        return out
    }

    private const val SENT = "✅ Sent "
    private const val CAPTION = "Caption: "
    private const val AS_FILE = " to the user: it shows in their Alma chat as a file they can open."
    private const val AS_WIDGET = " to the user: their Alma chat draws it as a live widget."
    private val windowsPath = Regex("""^[A-Za-z]:[/\\]""")

    fun files(cmd: String): List<String> = sends(cmd).map { it.path }

    private val kinds = setOf("file", "document", "doc", "photo", "image", "audio", "music", "video", "widget")
    private val ops = setOf("&&", "||", ";", "|", "&")

    /**
     * The files a shell command sends with `alma send file|photo …`, in
     * order: absolute paths, and `~/…` ones as written (the computer
     * expands them). Reads a command as SentFiles does on the computer.
     */
    fun sends(cmd: String): List<Sent> {
        if (!cmd.contains("send")) return emptyList()
        val words = shellWords(cmd)
        val out = ArrayList<Sent>()
        var i = 0
        while (i + 2 < words.size) {
            val w = words[i]
            val at = i
            i++
            if ((w != "alma" && !w.endsWith("/alma")) || words[at + 1] != "send") continue
            if (at > 0 && words[at - 1] !in ops) continue // a command, not a word of another's
            if (words[at + 2] !in kinds) continue
            // As bin/alma reads them: the path, then the caption's words,
            // with flags anywhere among them.
            val said = ArrayList<String>()
            var flag = ""
            var j = at + 3
            while (j < words.size && words[j] !in ops) {
                if (words[j] !in valued) {
                    said.add(words[j])
                } else if (j + 1 < words.size && words[j + 1] !in ops) {
                    if (words[j] == "--caption") flag = words[j + 1]
                    j++
                }
                j++
            }
            val a = said.firstOrNull() ?: continue
            val path = when {
                a.startsWith("~/") -> a
                a.startsWith("/") -> clean(a)
                else -> continue
            }
            val caption = flag.ifEmpty { said.drop(1).joinToString(" ") }.trim().replace(spaces, " ")
            // "$NOTE" is what the shell was told, not what was said.
            out.add(Sent(path, words[at + 2] == "widget", if (shellFills.containsMatchIn(caption)) "" else caption))
        }
        return out
    }

    /** `alma send`'s flags that take a value. */
    private val valued = setOf("--caption", "--chat", "--thread", "--text", "--asset", "--desc", "--description", "--id", "--card-id")
    private val spaces = Regex("\\s+")

    /** What the shell still had to fill in: `$NOTE`, `${…}`, `$(…)`, a
     *  backtick. `$5` is a price. */
    private val shellFills = Regex("[$][A-Za-z_{(]|`")

    /** filepath.Clean for an absolute path. */
    internal fun clean(p: String): String {
        val out = ArrayList<String>()
        for (seg in p.split('/')) when (seg) {
            "", "." -> {}
            ".." -> if (out.isNotEmpty()) out.removeAt(out.size - 1)
            else -> out.add(seg)
        }
        return "/" + out.joinToString("/")
    }

    /** Splits a command line as a shell would its words: quotes and
     *  backslashes, with && || ; | & and newlines words of their own, and
     *  redirections left out. */
    fun shellWords(s: String): List<String> {
        val words = ArrayList<String>()
        val b = StringBuilder()
        var inWord = false
        // Part of the word was quoted, so its digits are no descriptor.
        var quoted = false
        // The next word is where a redirection goes.
        var target = false
        fun flush() {
            if (inWord) {
                if (!target) words.add(b.toString())
                b.setLength(0)
                inWord = false
                quoted = false
                target = false
            }
        }
        var i = 0
        while (i < s.length) {
            val r = s[i]
            when {
                r == '\'' -> {
                    inWord = true
                    quoted = true
                    i++
                    while (i < s.length && s[i] != '\'') { b.append(s[i]); i++ }
                }
                r == '"' -> {
                    inWord = true
                    quoted = true
                    i++
                    while (i < s.length && s[i] != '"') {
                        if (s[i] == '\\' && i + 1 < s.length && s[i + 1] in "\"\\$`") i++
                        b.append(s[i])
                        i++
                    }
                }
                r == '\\' && i + 1 < s.length -> {
                    i++
                    if (s[i] != '\n') {
                        inWord = true
                        quoted = true
                        b.append(s[i])
                    }
                }
                r == ' ' || r == '\t' -> flush()
                r == '\n' || r == ';' -> {
                    flush()
                    target = false
                    words.add(";")
                }
                r == '<' || r == '>' -> {
                    // 2>&1, >/dev/null, &>log: the digits right before it are its own.
                    if (inWord && !quoted && b.all { it in '0'..'9' }) {
                        b.setLength(0)
                        inWord = false
                    }
                    flush()
                    while (i + 1 < s.length && s[i + 1] in "<>&|") i++
                    target = true
                }
                r == '&' && i + 1 < s.length && s[i + 1] == '>' -> flush()
                r == '&' || r == '|' -> {
                    flush()
                    target = false
                    if (i + 1 < s.length && s[i + 1] == r) {
                        words.add("$r$r")
                        i++
                    } else {
                        words.add(r.toString())
                    }
                }
                else -> {
                    inWord = true
                    b.append(r)
                }
            }
            i++
        }
        flush()
        return words
    }

    fun name(path: String): String =
        path.trimEnd('/', '\\').substringAfterLast('/').substringAfterLast('\\')
            .takeUnless { it.isEmpty() || it == "." || it == ".." } ?: "file"

    fun isImage(path: String): Boolean = name(path).substringAfterLast('.', "").lowercase() in HerdrMedia.extensions

    fun url(pane: String, path: String): String = "/api/herdr/sent?pane=" + queryEncode(pane) + "&path=" + queryEncode(path)

    /** What a card says when the computer won't hand the file over. */
    internal fun failure(status: Int, error: String?): String = when {
        // An older Alma's catch-all.
        status == 404 && error == "Route not found" -> "Update Alma on your computer to do this from here."
        status == 404 -> "No longer on the computer"
        status == 413 -> "Too large to open here"
        else -> "Couldn't open"
    }

    /** Opens the file in the app that views its kind; with none, the share sheet. */
    fun open(context: Context, file: File) {
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.files", file)
        val type = MimeTypeMap.getSingleton().getMimeTypeFromExtension(file.extension.lowercase()) ?: "application/octet-stream"
        val view = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, type)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        try {
            context.startActivity(view)
        } catch (_: ActivityNotFoundException) {
            val send = Intent(Intent.ACTION_SEND).apply {
                this.type = type
                putExtra(Intent.EXTRA_STREAM, uri)
                clipData = ClipData.newRawUri(file.name, uri)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            }
            context.startActivity(Intent.createChooser(send, null).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
    }
}

/** What the sender said a picture or a video is, right under it. */
@Composable
internal fun SentCaption(text: String?) {
    if (text.isNullOrEmpty()) return
    // The room below keeps it to its picture, not the next one's.
    T(text, IosFont.footnote, Theme.Text.secondary, Modifier.widthIn(max = 300.dp).padding(start = 2.dp, end = 2.dp, bottom = 6.dp))
}

/** Under a group of steps, the files its calls sent: pictures as
 *  pictures, videos as video cards, widgets drawn, other files as cards,
 *  each with what the agent said it is. */
@Composable
fun AgentSentFiles(sent: List<HerdrSent.Sent>) {
    val pane = LocalHerdrPaneID.current ?: return
    val images = sent.filter { !it.widget && HerdrSent.isImage(it.path) }
    val others = sent.filter { it.widget || !HerdrSent.isImage(it.path) }
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (images.none { it.caption.isNotEmpty() }) {
            if (images.isNotEmpty()) Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                images.forEach { key(it.path) { RemoteImage(HerdrSent.url(pane, it.path), 200.dp) } }
            }
        } else {
            // One below the other: words need more room than a tall picture's width.
            images.forEach {
                key(it.path) {
                    Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                        RemoteImage(HerdrSent.url(pane, it.path))
                        SentCaption(it.caption)
                    }
                }
            }
        }
        others.forEach {
            key(it.path) {
                val route = HerdrSent.url(pane, it.path)
                val name = HerdrSent.name(it.path)
                when {
                    it.widget -> AgentSentWidget(pane, it.path, it.caption)
                    ChatFileParts.isVideo(name, null) -> Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                        ChatVideoCard(route, name)
                        SentCaption(it.caption)
                    }
                    else -> SentFileCard(route, it.path, caption = it.caption)
                }
            }
        }
    }
}

/** Pages as last fetched, so a row scrolled back shows at once. */
private val sentPages = HashMap<String, String>()

/**
 * A page the agent sent with `alma send widget`, brought over from the
 * computer and drawn as Alma's chat draws a widgetRenderer call. Its
 * sendPrompt goes to the pane's agent. A page that can't be had or drawn
 * stays a file card.
 */
@Composable
fun AgentSentWidget(pane: String, path: String, title: String) {
    val app = LocalApp.current
    // The pane's own computer, which may not be the one on screen.
    val computer = LocalHerdrComputer.current
    val sendPrompt = LocalHerdrSendPrompt.current
    val route = HerdrSent.url(pane, path)
    var html by remember(route) { mutableStateOf(sentPages[route]) }
    var asFile by remember(route) { mutableStateOf(false) }
    LaunchedEffect(route) {
        val backend = app?.backend(computer) ?: return@LaunchedEffect
        // Fetched again each time it shows: the chat shows what the file holds now.
        try {
            val r = backend.get(route)
            val page = if (r.isOK) r.body.toString(Charsets.UTF_8) else ""
            if (page.isEmpty()) {
                if (html == null) asFile = true
                return@LaunchedEffect
            }
            sentPages[route] = page
            html = page
        } catch (e: CancellationException) {
            throw e
        } catch (_: Throwable) {
            if (html == null) asFile = true
        }
    }
    if (asFile) {
        SentFileCard(route, path, caption = title)
        return
    }
    val page = html
    if (page == null) {
        WidgetPlaceholder()
    } else {
        WidgetView(
            part = null,
            html = page,
            titleOverride = title.ifEmpty { HerdrSent.name(path) },
            herdrPane = pane,
            herdrPath = path,
            computer = computer,
            onPrompt = sendPrompt,
        ) { SentFileCard(route, path, caption = title) }
    }
}

/** One sent file, with what it was said to be: a tap fetches it from the
 *  computer (`route`) and opens it. */
@Composable
fun SentFileCard(route: String, path: String, title: String? = null, caption: String? = null) {
    val app = LocalApp.current
    val computer = LocalHerdrComputer.current
    val file = rememberSentFile(route, path, computer) { app?.backend(computer) }
    val name = title ?: HerdrSent.name(path)
    FileChip(
        name, "",
        Modifier.semantics { contentDescription = name }.pressable(onClick = file.tap),
        detail = file.note,
        caption = caption,
        busy = file.busy,
    )
}

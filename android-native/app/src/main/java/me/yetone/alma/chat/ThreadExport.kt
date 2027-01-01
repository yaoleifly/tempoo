package me.yetone.alma.chat

import android.content.Context
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import me.yetone.alma.agents.AgentFileExport
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosAlert
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.JsonValue
import java.io.File
import java.util.UUID

/**
 * A chat as a Markdown file for the share sheet. The text is the desktop's
 * Export (desktop-native/internal/app/ex_thread_export.go) and iOS's
 * ThreadExport.swift: change the three together. (X: @Karmiator)
 */
object ThreadExport {
    /** A tool's output is cut here, as on the desktop. */
    const val TOOL_OUTPUT_MAX = 8000

    /** [full]: thinking and tool calls too, not only the words. */
    fun markdown(title: String, messages: List<ChatMessage>, full: Boolean): String {
        val out = StringBuilder()
        title.trim().let { if (it.isNotEmpty()) out.append("# ").append(it).append('\n') }
        for (m in messages) {
            if (m.role == MessageRole.System) continue
            val assistant = m.role == MessageRole.Assistant
            val body = if (full) m.parts.map { part(it, assistant) }.filter { it.isNotEmpty() }.joinToString("\n\n")
            else words(m.plainText, assistant)
            if (body.isEmpty()) continue
            if (out.isNotEmpty()) out.append('\n')
            out.append("## ").append(if (m.role == MessageRole.User) "You" else "Assistant").append("\n\n").append(body).append('\n')
        }
        return out.toString()
    }

    /** The title, made safe for a file. */
    fun fileName(title: String): String {
        val name = title.map { if (it in "\\/:*?\"<>|" || it < ' ' || it.isWhitespace()) ' ' else it }.joinToString("")
            .split(' ').filter { it.isNotEmpty() }.joinToString(" ")
        val cut = if (name.codePointCount(0, name.length) > 80) name.substring(0, name.offsetByCodePoints(0, 80)) else name
        return cut.trim().trimStart('.').ifEmpty { "Conversation" } + ".md"
    }

    private fun words(s: String, assistant: Boolean): String = (if (assistant) Christmas.words(s) { false } else s).trim()

    private fun part(p: Part, assistant: Boolean): String = when (p.kind) {
        PartKind.Text -> words(p.text, assistant)
        PartKind.Reasoning -> p.text.trim().let { if (it.isEmpty()) "" else "<details>\n<summary>Thinking</summary>\n\n$it\n\n</details>" }
        PartKind.File -> {
            val name = p.filename?.ifEmpty { null } ?: p.mediaType ?: ""
            val url = p.url.orEmpty()
            // A data: URL is the file itself.
            if (url.startsWith("http://") || url.startsWith("https://")) "[$name]($url)" else "File: $name"
        }
        PartKind.Tool -> tool(p)
        else -> ""
    }

    private fun tool(p: Part): String {
        val out = StringBuilder("**Tool: ${toolName(p)}**")
        val input = jsonText(p.input)
        if (input.isNotEmpty()) out.append("\n\n").append(fence(input, "json"))
        val failed = !p.errorText.isNullOrEmpty()
        var result = if (failed) p.errorText!! else jsonText(p.output)
        if (result.isEmpty()) return out.toString()
        val n = result.codePointCount(0, result.length)
        if (n > TOOL_OUTPUT_MAX) {
            result = result.substring(0, result.offsetByCodePoints(0, TOOL_OUTPUT_MAX)) + "\n… (${n - TOOL_OUTPUT_MAX} more characters)"
        }
        return out.append("\n\n").append(if (failed) "Error" else "Output").append(":\n\n").append(fence(result, "")).toString()
    }

    /** The whole name: `Part.toolName` is cut for the screen. */
    private fun toolName(p: Part): String {
        val type = p.raw["type"]?.string.orEmpty()
        return if (type == "dynamic-tool") p.raw["toolName"]?.string ?: "tool" else type.removePrefix("tool-")
    }

    /** A string as it is, anything else indented. */
    private fun jsonText(v: JsonValue): String {
        if (v.isNull) return ""
        v.string?.let { return it.trim() }
        return StringBuilder().also { indent(v, "", it) }.toString()
    }

    private fun indent(v: JsonValue, pad: String, out: StringBuilder) {
        val inner = "$pad  "
        val o = v.obj
        val a = v.array
        when {
            !o.isNullOrEmpty() -> {
                out.append("{\n")
                o.keys.sorted().forEachIndexed { i, k ->
                    if (i > 0) out.append(",\n")
                    out.append(inner).append(JsonValue.Str(k).text).append(": ")
                    indent(o.getValue(k), inner, out)
                }
                out.append('\n').append(pad).append('}')
            }
            !a.isNullOrEmpty() -> {
                out.append("[\n")
                a.forEachIndexed { i, x ->
                    if (i > 0) out.append(",\n")
                    out.append(inner)
                    indent(x, inner, out)
                }
                out.append('\n').append(pad).append(']')
            }
            else -> out.append(v.text)
        }
    }

    /** Backticks longer than any run inside [s]. */
    private fun fence(s: String, lang: String): String {
        var longest = 0
        var run = 0
        for (c in s) {
            run = if (c == '`') run + 1 else 0
            if (run > longest) longest = run
        }
        val ticks = "`".repeat(maxOf(3, longest + 1))
        return "$ticks$lang\n$s\n$ticks"
    }

    /** Writes the file where the FileProvider serves it
     *  (xml/workspace_file_paths); yesterday's go. */
    fun write(cache: File, text: String, title: String): File {
        val root = File(cache, "share/export")
        val old = System.currentTimeMillis() - 24 * 3600_000L
        root.listFiles()?.forEach { if (it.lastModified() < old) it.deleteRecursively() }
        val dir = File(root, UUID.randomUUID().toString())
        dir.mkdirs()
        return File(dir, fileName(title)).also { it.writeText(text) }
    }
}

/** One chat's export under way: the whole chat is fetched (the page holds
 *  its last messages only), written, and offered to the share sheet. */
class ThreadExportDoor {
    var busy by mutableStateOf(false)
        private set
    var failed by mutableStateOf<String?>(null)

    suspend fun open(context: Context, api: AlmaApi?, id: String, title: String, full: Boolean) {
        if (api == null || busy) return
        busy = true
        try {
            val (_, messages) = api.thread(id)
            val file = withContext(Dispatchers.IO) {
                ThreadExport.write(context.cacheDir, ThreadExport.markdown(title, messages, full), title)
            }
            AgentFileExport.share(context, file, "text/markdown")
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            failed = ErrorText.of(e, e.toString())
        } finally {
            busy = false
        }
    }
}

@Composable
fun ThreadExportFailed(door: ThreadExportDoor) {
    val why = door.failed ?: return
    IosAlert(
        "Couldn't export the chat", why,
        listOf(AlertButton("OK", AlertButton.Role.Cancel)),
        onDismiss = { door.failed = null },
    )
}

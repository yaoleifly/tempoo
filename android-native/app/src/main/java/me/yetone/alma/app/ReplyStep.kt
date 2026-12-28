// What a reply under way is doing right now, for its notification and the
// status-bar chip (ColorOS's 流体云 takes the Live Update's): thinking,
// looking something up, running a command, writing. Read from the reply
// itself as it streams in, so it is the real step and never a made-up
// progress (Discord: fan). A conversation with no page open this session
// has no reply to read, and keeps "Replying…".

package me.yetone.alma.app

import me.yetone.alma.chat.ChatMessage
import me.yetone.alma.chat.MessageRole
import me.yetone.alma.chat.Part
import me.yetone.alma.chat.PartKind
import me.yetone.alma.chat.ToolRowLabel
import me.yetone.alma.support.L10n

/** The step a reply is on. [detail]: what it acts on (a file's name, the
 *  words searched for), empty when there is nothing short to say. */
internal data class ReplyStep(val kind: Kind, val detail: String = "") {
    enum class Kind { Thinking, Searching, Reading, Editing, Running, Delegating, Tool, Writing }

    private fun p(lang: String, en: String, zh: String, ko: String) = when (lang) { "zh" -> L10n.zh(zh); "ko" -> ko; else -> en }

    /** The chip's few letters: it has room for about four Chinese characters. */
    fun chip(lang: String = L10n.lang): String = when (kind) {
        Kind.Thinking -> p(lang, "Thinking", "思考中", "생각 중")
        Kind.Searching -> p(lang, "Searching", "查资料", "검색 중")
        Kind.Reading -> p(lang, "Reading", "读取中", "읽는 중")
        Kind.Editing -> p(lang, "Editing", "改文件", "편집 중")
        Kind.Running -> p(lang, "Running", "执行中", "실행 중")
        Kind.Delegating -> p(lang, "Delegating", "分派中", "맡기는 중")
        Kind.Tool -> p(lang, "Using tool", "用工具", "툴 사용")
        Kind.Writing -> p(lang, "Writing", "撰写中", "작성 중")
    }

    fun line(lang: String = L10n.lang): String {
        val zh = lang == "zh"
        val verb = when (kind) {
            Kind.Thinking -> return p(lang, "Thinking…", "正在思考…", "생각 중…")
            Kind.Writing -> return p(lang, "Writing the reply…", "正在写回复…", "답변 작성 중…")
            Kind.Searching -> p(lang, "Searching", "正在查资料", "검색 중")
            Kind.Reading -> p(lang, "Reading", "正在读取", "읽는 중")
            Kind.Editing -> p(lang, "Editing", "正在修改", "편집 중")
            Kind.Running -> p(lang, "Running", "正在执行", "실행 중")
            Kind.Delegating -> p(lang, "Delegating", "正在分派任务", "작업 맡기는 중")
            Kind.Tool -> p(lang, "Using", "正在使用", "사용 중")
        }
        // A command's description is a phrase of its own ("Run the tests").
        if (kind == Kind.Running && detail.isNotEmpty()) return detail
        if (detail.isNotEmpty() && lang == "ko") return "$verb: $detail"
        if (detail.isNotEmpty()) return if (zh && kind in setOf(Kind.Searching, Kind.Delegating)) "$verb：$detail" else "$verb $detail"
        return when (kind) {
            Kind.Reading -> p(lang, "Reading a file…", "正在读取文件…", "파일 읽는 중…")
            Kind.Editing -> p(lang, "Editing a file…", "正在修改文件…", "파일 편집 중…")
            Kind.Running -> p(lang, "Running a command…", "正在执行命令…", "명령 실행 중…")
            Kind.Tool -> p(lang, "Using a tool…", "正在使用工具…", "툴 사용 중…")
            else -> "$verb…"
        }
    }

    companion object {
        private const val DETAIL_MAX = 60
        private val done = setOf("output-available", "output-error", "output-denied")
        private val spaces = Regex("\\s+")

        /** The step of the reply under way in [messages]. Null: not known
         *  (nothing loaded). */
        fun of(messages: List<ChatMessage>): ReplyStep? {
            if (messages.isEmpty()) return null
            val i = messages.indexOfLast { it.role == MessageRole.Assistant && !it.metadata.isCompactionSummary && !it.metadata.isCompactionIndicator }
            // Nothing of this turn's yet: the last word is the user's.
            if (i < 0 || messages.drop(i + 1).any { it.role == MessageRole.User }) return ReplyStep(Kind.Thinking)
            return ofParts(messages[i].parts)
        }

        fun ofParts(parts: List<Part>): ReplyStep {
            // Of several calls at once, the last one still going. One that is
            // over is behind the reply (it reads what came back), and so is
            // one it has written on past.
            val said = parts.indexOfLast { it.kind == PartKind.Text && it.text.isNotBlank() }
            for (k in parts.indices.reversed()) {
                if (k <= said) break
                val p = parts[k]
                if (p.kind != PartKind.Tool || p.state in done) continue
                return if (p.isCompletion) ReplyStep(Kind.Writing) else ofTool(p)
            }
            val last = parts.lastOrNull { it.kind == PartKind.Tool || it.kind == PartKind.Reasoning || (it.kind == PartKind.Text && it.text.isNotBlank()) }
            return ReplyStep(if (last?.kind == PartKind.Text) Kind.Writing else Kind.Thinking)
        }

        private fun ofTool(p: Part): ReplyStep {
            val name = p.toolName ?: ""
            val label = ToolRowLabel.from(p)
            // A command without words of its own stays off the lock screen.
            fun words(s: String) = s.replace(spaces, " ").trim().let { if (it.length > DETAIL_MAX) it.take(DETAIL_MAX - 1) + "…" else it }
            return when (name) {
                "WebSearch", "Grep", "Glob" -> ReplyStep(Kind.Searching, words(label.`object`))
                "WebFetch" -> ReplyStep(Kind.Reading, host(label.`object`))
                "Read" -> ReplyStep(Kind.Reading, words(label.`object`.substringAfterLast('/')))
                "Edit", "MultiEdit", "Write", "NotebookEdit" -> ReplyStep(Kind.Editing, words(label.`object`.substringAfterLast('/')))
                "Bash", "run_script" -> ReplyStep(Kind.Running, if (label.mono || label.`object` == "code script") "" else words(label.`object`))
                "BashOutput", "KillShell" -> ReplyStep(Kind.Running)
                "Task", "Agent", "TaskOutput" -> ReplyStep(Kind.Delegating, if (name == "TaskOutput") "" else words(label.`object`))
                "" -> ReplyStep(Kind.Tool)
                else -> ReplyStep(Kind.Tool, words(label.verb))
            }
        }

        private fun host(url: String): String =
            url.substringAfter("://", url).substringBefore('/').substringBefore('?').removePrefix("www.").take(DETAIL_MAX)
    }
}

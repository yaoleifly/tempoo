package me.yetone.alma.agents

/**
 * What a blocked agent waits for, in the one line a notification has: the
 * command and what it is for ("Run: git push --force (Publish the fix)"),
 * the files, or the question with its choices. The computer's words for its
 * pushes (electron/herdr/prompt.ts alertAsk, server-go's AlertAsk), for the
 * notifications this phone makes itself; all three are held to
 * server-go/internal/herdr/testdata/alertask-screens.json.
 */
internal object AlertAsk {
    /** Characters of the command, of what it is for, and of the whole line. */
    private const val WHAT = 90
    private const val WHY = 60
    private const val ALL = 160

    private val firstYes = Regex("""^\s*│?\s*(?:[❯›]\s*)?1\.\s+Yes\b""")
    private val codexNo = Regex("""\bNo, and tell Codex\b""")
    private val codexHead = Regex("""^\s*Would you like to\b""")
    private val destination = Regex("""^Destination:\s*(.*)$""")
    private val skipped = Regex("""^(?:Environment|Description): """)
    private val agyCall = Regex("""^\s*┃\s*●\s+(\S.*)$""")
    private val leave = Regex("""^(?:Yes|Approve)\b""")
    private val refuse = Regex("""^(?:No|Deny)\b""")
    private val other = Regex("""^(?:Chat about this|Skip|Write-in)\b""")
    private val recommended = Regex("""^\(Recommended\)\s*""")
    private val oneOfOne = Regex("""^Question 1/1: """)
    private val danger = Regex("""^(?:Dangerous|Critical)\b""")
    private val shellTitle = Regex("""(?i)\b(?:command|bash|shell|powershell)\b""")
    private val shellPanel = Regex("""(?i)^(?:Bash|PowerShell|Shell)\b.*\bcommand\b""")
    private val leaveFor = Regex("""^Requesting permission for:?$""")
    private val aboutCommand = Regex("""\bcommand\b""")

    /** A question that doesn't say what it is about. */
    private val blind = Regex("""(?i)\bproceed\?|\bthis (?:command|content|file|tool|action|operation|request|connection)\b|^Allow tool\b""")

    private val login = Regex("""://[^/\s:@]+:[^/\s@]+@""")
    private val key = Regex("""\b(?:[spr]k[-_]|gh[opsu]_|github_pat_|glpat-|xox[abprs]-|AKIA|AIza)[-_A-Za-z0-9]{12,}""")
    private val token = Regex("""(?i)(\bbearer\s+|(?:token|api[_-]?key|secret|password|passwd)["']?[=:]\s*|\s--?[\w-]*(?:token|key|secret|password|passwd)\s+)(["']?)[^\s"'$][^\s"']{7,}""")

    private fun flat(s: String): String = s.split { it.isWhitespace() }.joinToString(" ")

    private inline fun String.split(on: (Char) -> Boolean): List<String> {
        val out = ArrayList<String>()
        var from = -1
        for (i in indices) {
            if (on(this[i])) {
                if (from >= 0) out.add(substring(from, i))
                from = -1
            } else if (from < 0) from = i
        }
        if (from >= 0) out.add(substring(from))
        return out
    }

    private fun cut(s: String, n: Int): String {
        if (s.codePointCount(0, s.length) <= n) return s
        return s.substring(0, s.offsetByCodePoints(0, n - 1)).trimEnd() + "…"
    }

    /** The keys and passwords in it, not for a lock screen. */
    fun hideSecrets(s: String): String =
        s.replace(login, "://•••@").replace(key, "•••").replace(token) { it.groupValues[1] + it.groupValues[2] + "•••" }

    private fun ask(verb: String, what: String, why: String, clipped: Boolean = false): String {
        var w = hideSecrets(flat(what))
        w = if (clipped) {
            val drop = maxOf(0, w.codePointCount(0, w.length) - WHAT + 1)
            "…" + w.substring(w.offsetByCodePoints(0, drop)).trimStart()
        } else cut(w, WHAT)
        val y = cut(hideSecrets(flat(why)), WHY)
        return if (y.isEmpty()) "$verb: $w" else "$verb: $w ($y)"
    }

    private fun about(question: String, what: String): String {
        val w = cut(hideSecrets(flat(what)), WHAT)
        return if (w.isEmpty()) question else "$question ($w)"
    }

    /** Rows of one command: a row the terminal ended at a `/` goes on in
     *  the next without a space. */
    private fun join(rows: List<String>): String =
        rows.fold("") { s, r -> if (s.isEmpty() || s.endsWith("/")) s + r else "$s $r" }

    /** Codex's "Would you like to run the following command?": what it runs
     *  or which files it changes, and the reason it gives. */
    private fun codex(lines: List<String>): String? {
        val one = lines.indexOfLast { firstYes.containsMatchIn(it) }
        if (one < 1 || !codexNo.containsMatchIn(flat(lines.drop(one).joinToString(" ")))) return null
        val head = (one - 1 downTo maxOf(0, one - 60)).firstOrNull { codexHead.containsMatchIn(lines[it]) }
        if (head == null) {
            // Taller than the pane: the end of what it asks about.
            var end = one
            while (end > 0 && lines[end - 1].isBlank()) end--
            var from = end
            while (from > 0 && lines[from - 1].isNotBlank()) from--
            val rows = lines.subList(from, end).map { it.trim() }
            return if (rows.isEmpty() || rows.any { it.startsWith("Destination:") }) null else ask("Run", join(rows), "", clipped = true)
        }
        var i = head
        val question = ArrayList<String>()
        while (i < one && lines[i].isNotBlank()) question.add(lines[i++])
        val why = ArrayList<String>()
        val command = ArrayList<String>()
        val files = ArrayList<String>()
        var part = ""
        while (i < one) {
            val t = lines[i++].trim()
            val to = destination.find(t)
            when {
                part == "command" -> if (t.isNotEmpty()) command.add(t)
                t.startsWith("$ ") -> { part = "command"; command.add(t.drop(2).trim()) }
                t.startsWith("Reason: ") -> { part = "why"; why.add(t.removePrefix("Reason: ")) }
                to != null -> { part = "file"; files.add(to.groupValues[1]) }
                t.isEmpty() || skipped.containsMatchIn(t) -> part = ""
                part == "why" -> why.add(t)
                part == "file" -> files[files.size - 1] += t
            }
        }
        if (command.isNotEmpty()) return ask("Run", join(command), why.joinToString(" "))
        if (files.isNotEmpty()) {
            val names = files.map { it.substringAfterLast('/').substringAfterLast('\\') }.filter { it.isNotEmpty() }
            val more = if (names.size > 3) " and ${names.size - 3} more" else ""
            return ask("Edit", names.take(3).joinToString(", ") + more, why.joinToString(" "))
        }
        return about(flat(question.joinToString(" ")), why.joinToString(" "))
    }

    /** The words for `screen`, null when it asks nothing this can read. */
    fun of(screen: String): String? {
        val lines = screen.split("\n").map { it.trimEnd() }.dropLastWhile { it.isBlank() }
        val agy = PendingPrompt.agyApprovalRow(lines)
        if (agy >= 0) {
            // A subagent's: "┃ self needs approval for Bash", "┃ ● Bash(touch a)".
            val call = (agy - 1 downTo maxOf(0, agy - 12)).firstNotNullOfOrNull { agyCall.find(lines[it]) } ?: return null
            return ask("Allow", call.groupValues[1], "")
        }
        codex(lines)?.let { return it }
        val p = PendingPrompt.parse(lines.joinToString("\n")) ?: return null
        var question = flat(p.question.orEmpty())
        // agy's trust screen: "Accessing workspace:", the folder, then the question.
        if ('?' !in question) p.context?.detail?.firstOrNull { it.trimEnd().endsWith("?") }?.let { question = flat(it) }
        if (question.isEmpty()) return null
        if (p.options.none { leave.containsMatchIn(it.label) } || p.options.none { refuse.containsMatchIn(it.label) }) {
            val choices = p.options.filterIndexed { i, o -> !p.isFreeText(i) && !other.containsMatchIn(o.label) }
                .map { cut(flat(it.label.replace(recommended, "")), 30) }
            return cut("${cut(question.replace(oneOfOne, ""), ALL - 40)} ${choices.joinToString(" / ")}".trim(), ALL)
        }
        val c = p.context
        if (c == null || !blind.containsMatchIn(question)) return cut(question, ALL)
        val detail = c.detail.firstOrNull { !it.startsWith("Tip:") }.orEmpty()
        val command = c.command
        if (!command.isNullOrBlank()) {
            val shell = c.title.isEmpty() || shellTitle.containsMatchIn(c.title)
            return ask(if (shell) "Run" else c.title, command, c.notes.firstOrNull { danger.containsMatchIn(it) } ?: detail, c.clipped)
        }
        val rows = c.raw.orEmpty().split("\n").map { flat(it) }.filter { !it.startsWith("Tip:") }
        val from = rows.indexOfFirst { leaveFor.containsMatchIn(it) }
        if (from >= 0 && aboutCommand.containsMatchIn(question)) {
            val rest = rows.drop(from + 1)
            val what = rest.takeWhile { it.isNotEmpty() && !it.startsWith("Reason:") }.joinToString(" ")
            if (what.isNotEmpty()) return ask("Run", what, rest.firstOrNull { it.startsWith("Reason:") }.orEmpty().removePrefix("Reason:"))
        }
        val shown = rows.filter { it.isNotEmpty() && it != "Command:" }
        if (shown.size > 1 && shellPanel.containsMatchIn(shown[0])) {
            // The panel without its rules (Windows): the command, then what it is for.
            val said = if (shown.size > 2) shown.last() else ""
            return ask("Run", shown.subList(1, if (said.isEmpty()) shown.size else shown.size - 1).joinToString(" "), said)
        }
        if (c.clipped) return cut(question, ALL)
        return about(cut(question, ALL), detail.ifEmpty { c.title.ifEmpty { shown.firstOrNull().orEmpty() } })
    }
}

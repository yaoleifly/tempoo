package me.yetone.alma.agents

import java.text.Normalizer

/** The agents list's search: a chat matches when every word typed is in
 *  what its row says (the title, the line under it, the agent) or in its
 *  workspace's name, ignoring case and accents. */
object AgentSearch {
    private val marks = Regex("\\p{M}+")
    private val space = Regex("\\s+")

    /** Lowercased, accents taken off ("Café" → "cafe"). */
    fun fold(s: String): String {
        // Plain letters have no accents to take off.
        if (s.all { it.code < 0x80 }) return s.lowercase()
        return marks.replace(Normalizer.normalize(s, Normalizer.Form.NFD), "").lowercase()
    }

    /** The query's words, folded; none for a blank query. */
    fun terms(query: String): List<String> = query.trim().split(space).filter { it.isNotEmpty() }.map(::fold)

    /** Whether every term is somewhere in the fields. */
    fun matches(terms: List<String>, fields: List<String?>): Boolean {
        if (terms.isEmpty()) return true
        val hay = hay(fields)
        return terms.all { hay.contains(it) }
    }

    /** The fields as one folded text, for words to be looked for in. */
    fun hay(fields: List<String?>): String = fold(fields.filterNotNull().joinToString("\n"))

    /** What each chat can be found by, folded once while a search is open:
     *  the next letter only looks through it. */
    class Words {
        private val kept = HashMap<String, Pair<List<String?>, String>>()

        fun matches(terms: List<String>, id: String, fields: List<String?>): Boolean {
            if (terms.isEmpty()) return true
            val had = kept[id]
            val hay = if (had != null && had.first == fields) had.second else hay(fields).also { kept[id] = fields to it }
            return terms.all { hay.contains(it) }
        }
    }

    /** What a tab's row and its workspace say about it; the branch of its
     *  pull request. */
    fun fields(snapshot: HerdrSnapshot, tab: HerdrTab, pr: HerdrPR? = null): List<String?> {
        val panes = snapshot.panes(tab)
        val ws = snapshot.workspace(tab.workspaceID)
        val out = mutableListOf<String?>(tab.displayName, ws?.label, ws?.machine)
        for (p in panes) {
            out += p.label
            out += p.turnTitle
            out += p.title
            out += p.cwd
            out += p.agent?.let { a -> AgentKind.entries.firstOrNull { it.raw == a }?.title ?: a }
        }
        if (pr != null) out += listOf(pr.branch, pr.title, "#${pr.number}")
        return out
    }

    /** Where each word of the query is in `text`, ignoring case and
     *  accents, as ranges of `text`'s own characters (a snippet's words to
     *  pick out). */
    fun ranges(text: String, query: String): List<IntRange> {
        val terms = terms(query)
        if (terms.isEmpty() || text.isEmpty()) return emptyList()
        // The folded text, and for each of its characters the one it came from.
        val folded = StringBuilder()
        val from = ArrayList<Int>(text.length)
        for ((i, c) in text.withIndex()) {
            val f = fold(c.toString())
            folded.append(f)
            repeat(f.length) { from += i }
        }
        val hay = folded.toString()
        val out = mutableListOf<IntRange>()
        for (t in terms) {
            var at = hay.indexOf(t)
            while (at >= 0) {
                out += from[at]..from[at + t.length - 1]
                at = hay.indexOf(t, at + t.length)
            }
        }
        return out.sortedBy { it.first }
    }

    /** The tabs among these (in their order, each once) that match. */
    fun filter(snapshot: HerdrSnapshot, tabs: List<HerdrTab>, query: String): List<HerdrTab> {
        val t = terms(query)
        val seen = HashSet<String>()
        return tabs.filter { seen.add(it.id) && matches(t, fields(snapshot, it)) }
    }
}

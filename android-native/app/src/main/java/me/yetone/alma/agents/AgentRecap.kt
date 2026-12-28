// Recaps of an idle herdr chat, for every agent (POST/GET /api/herdr/recap):
// coming back to a chat whose agent has been idle a while, the computer's
// Alma sums up where things stand and what's next, as Claude Code does in
// its own terminal (its `away_summary`, the chat's Recap rows). Claude Code
// writes one only when someone comes back to its terminal; Codex, pi, Grok,
// agy and the rest never do, so Alma writes them, from the transcript, with
// its tool model. The computer decides whether one is due; the phone only
// says when the chat came into view.
//
// A recap is not a row of the transcript: it shows under the row it follows
// (`after`), drawn in that row's slot, so the chat's paging, the rail, find
// and every index into the list stay as the transcript has them. Mirrors
// iOS (AgentRecap.swift).

package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue

/** One recap Alma wrote of a chat: [after] is the id of the item it follows,
 *  [ask] what the user first asked of the session (null from an older
 *  computer, or when none was found). */
data class HerdrRecap(val id: String, val text: String, val time: java.time.Instant?, val after: String, val ask: String? = null) {
    /** As a chat row, for the Recap view Claude Code's own recaps use. */
    fun asItem(): HerdrChatItem = HerdrChatItem(
        id = "recap:$id", kind = HerdrChatItem.Kind.Recap, text = text, images = emptyList(), tool = null, queued = false, time = time, ask = ask,
    )

    companion object {
        fun from(j: JsonValue?): HerdrRecap? {
            if (j == null) return null
            val id = j["id"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val text = j["text"]?.string?.trim()?.takeIf { it.isNotEmpty() } ?: return null
            val after = j["after"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val time = j["time"]?.string?.let { runCatching { java.time.Instant.parse(it) }.getOrNull() }
            val ask = j["ask"]?.string?.trim()?.takeIf { it.isNotEmpty() }
            return HerdrRecap(id, text, time, after, ask)
        }
    }
}

/** A chat's recaps, as the computer answered: the session they are of. */
data class HerdrRecaps(val session: String?, val recaps: List<HerdrRecap>) {
    companion object {
        /** The route's answer; null when it isn't one (an error, a web page). */
        fun from(j: JsonValue?): HerdrRecaps? {
            if (j == null || j["error"] != null) return null
            val list = j["recaps"]?.array ?: return null
            return HerdrRecaps(j["session_id"]?.string?.takeIf { it.isNotEmpty() }, list.mapNotNull { HerdrRecap.from(it) })
        }

        /** Whether recaps of session [recaps] belong in the chat showing
         *  [shown]. A rewound agy chat is shown as `<session>~<branch>`; its
         *  recaps are the conversation's. Unknown on either side: no. */
        fun sameSession(shown: String?, recaps: String?): Boolean {
            if (shown.isNullOrEmpty() || recaps.isNullOrEmpty()) return false
            return shown == recaps || shown.substringBefore('~') == recaps.substringBefore('~')
        }

        /** Each group's recap, by group id: the newest of those whose item
         *  is in it. A recap whose item isn't loaded shows nowhere. */
        fun byGroup(groups: List<AgentChatGroup>, recaps: List<HerdrRecap>): Map<String, HerdrRecap> {
            if (recaps.isEmpty()) return emptyMap()
            val groupOf = HashMap<String, String>()
            for (g in groups) for (item in g.items) groupOf[item.id] = g.id
            val out = LinkedHashMap<String, HerdrRecap>()
            // Oldest first, so a later one in the same group takes its place.
            for (r in recaps.sortedWith(compareBy(nullsFirst()) { it.time })) {
                val g = groupOf[r.after] ?: continue
                out[g] = r
            }
            return out
        }
    }
}

/** When a chat may ask for a recap: once a minute per pane at most, and
 *  never while an ask is still out. */
class RecapThrottle(private val everyMs: Long = 60_000L, private val now: () -> Long = System::currentTimeMillis) {
    private val asked = HashMap<String, Long>()
    private val out = HashSet<String>()

    /** Takes the pane's turn: true when it may ask now. */
    fun take(pane: String): Boolean {
        if (pane in out) return false
        val t = now()
        val last = asked[pane]
        if (last != null && t - last < everyMs) return false
        asked[pane] = t
        out += pane
        return true
    }

    /** The ask for [pane] came back (or failed). */
    fun done(pane: String) { out -= pane }
}

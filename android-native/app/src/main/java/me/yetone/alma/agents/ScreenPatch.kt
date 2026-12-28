package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue

/** The text a patch of the pushed screen makes of the one before: a string is
 *  a new row, `[start, n]` are n rows of [before] from start (ScreenPatched in
 *  terminal_rows.go). Null for a patch that doesn't fit it. */
internal fun screenPatched(before: String, patch: List<JsonValue>): String? {
    val old = before.split('\n')
    val out = ArrayList<String>(old.size + patch.size)
    for (p in patch) {
        val row = p.string
        if (row != null) {
            out += row
            continue
        }
        val run = p.array ?: return null
        val start = run.getOrNull(0)?.double?.toInt() ?: return null
        val n = run.getOrNull(1)?.double?.toInt() ?: return null
        if (run.size != 2 || start < 0 || n < 0 || start > old.size - n) return null
        for (i in start until start + n) out += old[i]
    }
    return out.joinToString("\n")
}

// Thread groups made on the computer (`metadata.threadGroup = {id, name}`,
// the desktop sidebar's sb_groups.go) in the phone's chat lists: a group's
// chats gather where its most recent one is, under a row with the group's
// name and count that folds them (Discord: Daniel). Mirrors iOS
// ThreadGroupRows.swift.

package me.yetone.alma.threads

import me.yetone.alma.chat.ThreadGroup
import me.yetone.alma.threads.ThreadGrouping.NestedThread

/** One row of a list with thread groups: a group's heading, or a chat
 *  (indented one step under a heading). */
sealed interface GroupedRow {
    val key: String

    data class Header(val group: ThreadGroup, val count: Int, val collapsed: Boolean) : GroupedRow {
        override val key get() = threadGroupKey(group.id)
    }

    data class Thread(val item: NestedThread, val indent: Int) : GroupedRow {
        override val key get() = item.thread.id
    }
}

/** The key a group's fold is kept under, beside the projects'. */
fun threadGroupKey(id: String) = "tg:$id"

/** A chat with the chats nested under it (a Lead's). */
private fun blocks(items: List<NestedThread>): List<List<NestedThread>> {
    val out = ArrayList<MutableList<NestedThread>>()
    for (it in items) {
        if (it.depth == 0 || out.isEmpty()) out.add(mutableListOf(it)) else out.last().add(it)
    }
    return out
}

private fun List<NestedThread>.hasThreadGroups() = any { it.depth == 0 && it.thread.threadGroup != null }

/** [items] with each group's chats moved up to its first one, so a group
 *  reads as one place in the list. The rest keep their order. */
fun gatherThreadGroups(items: List<NestedThread>): List<NestedThread> {
    if (!items.hasThreadGroups()) return items
    val byKey = LinkedHashMap<String, MutableList<NestedThread>>()
    for (b in blocks(items)) {
        val key = b[0].thread.threadGroup?.let { threadGroupKey(it.id) } ?: "t:${b[0].thread.id}"
        byKey.getOrPut(key) { mutableListOf() }.addAll(b)
    }
    return byKey.values.flatten()
}

/** How many chats each group holds in [items] (top-level ones). */
fun threadGroupCounts(items: List<NestedThread>): Map<String, Int> {
    val out = HashMap<String, Int>()
    for (it in items) {
        if (it.depth != 0) continue
        val g = it.thread.threadGroup ?: continue
        out[g.id] = (out[g.id] ?: 0) + 1
    }
    return out
}

/** The rows for [items] (gathered, then cut to what the list shows): a
 *  heading before each group's first chat, its chats one step in, none
 *  while it is folded but the open chat and those in [keep], which stay. */
fun threadGroupRows(
    items: List<NestedThread>,
    counts: Map<String, Int>,
    isCollapsed: (String) -> Boolean,
    openId: String?,
    keep: Set<String> = emptySet(),
): List<GroupedRow> {
    if (!items.hasThreadGroups()) return items.map { GroupedRow.Thread(it, 0) }
    val out = ArrayList<GroupedRow>(items.size + 4)
    val headed = HashSet<String>()
    for (b in blocks(items)) {
        val g = b[0].thread.threadGroup
        if (b[0].depth != 0 || g == null) {
            b.mapTo(out) { GroupedRow.Thread(it, 0) }
            continue
        }
        val folded = isCollapsed(g.id)
        if (headed.add(g.id)) out.add(GroupedRow.Header(g, counts[g.id] ?: 1, folded))
        for (it in b) if (!folded || it.thread.id == openId || it.thread.id in keep) out.add(GroupedRow.Thread(it, 1))
    }
    return out
}

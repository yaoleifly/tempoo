package me.yetone.alma.agents

import androidx.compose.runtime.Immutable

/**
 * One row of an agent's chat: a group of its transcript, or a message sent
 * from here the transcript doesn't have yet.
 *
 * A message is one row from the press of Send on. Listed as two, the row being
 * sent and then the transcript's, it was taken down and put up again the
 * moment the agent had it: the words blinked, and an open menu closed.
 */
@Immutable
internal data class AgentRow(
    /** What the list knows the row by: for a message sent from here, what it
     *  was sent as ([AgentChatModel.sentAs]), before and after the transcript
     *  has it. */
    val key: String,
    val group: AgentChatGroup,
    /** On its way: nothing is told of it yet but its words. */
    val sending: Boolean,
) {
    companion object {
        fun rows(groups: List<AgentChatGroup>, sending: List<HerdrChatItem>, sentAs: Map<String, String>): List<AgentRow> {
            val out = ArrayList<AgentRow>(groups.size + sending.size)
            // Two rows of one key close the app, whatever a computer says.
            val taken = HashSet<String>((groups.size + sending.size) * 2)
            fun free(key: String, own: String): String {
                if (taken.add(key)) return key
                if (taken.add(own)) return own
                var n = 2
                while (!taken.add("$own#$n")) n += 1
                return "$own#$n"
            }
            for (g in groups) out += AgentRow(free(sentAs[g.id] ?: g.id, g.id), g, false)
            for (s in sending) out += AgentRow(free(s.id, s.id), AgentChatGroup(listOf(s)), true)
            return out
        }
    }
}

/** Sent from here, whether the transcript has it by now or not. */
internal val AgentRow.fromHere: Boolean get() = key.startsWith("sending-")

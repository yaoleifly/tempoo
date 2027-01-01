// Tool approvals on the phone: a Bash command (or another tool) waiting on
// the user's OK. The server raises the card; the phone learns about it over
// /ws/handoff/tool-approvals (`{type:"show", request}` /
// `{type:"resolved", decision}`), lists what is pending over
// GET /api/handoff/tool-approvals, and answers with POST
// {requestId, response: {action}}. Port of Networking/HandoffApprovals.swift.

package me.yetone.alma.networking

import me.yetone.alma.support.JsonValue

data class PendingApproval(
    val requestId: String,
    override val threadId: String?,
    val toolCallId: String?,
    val title: String,
    val command: String?,
    val description: String?,
    val danger: Boolean,
    /** What it asks, in the server's words: all there is to read for a
     *  request without a [command] (an ACP agent's, a script's). */
    val message: String? = null,
) : AsksInChat {
    /** What there is to read before answering: the command, else the
     *  server's words when no [description] says it. */
    val asked: String? get() = command?.takeIf { it.isNotEmpty() } ?: message?.takeIf { it.isNotEmpty() && description.isNullOrEmpty() }

    companion object {
        fun from(json: JsonValue?): PendingApproval? {
            val rid = json?.get("requestId")?.string ?: return null
            val meta = json["metadata"]
            return PendingApproval(
                rid,
                json["threadId"]?.string,
                meta?.get("toolCallId")?.string,
                json["title"]?.string ?: "",
                meta?.get("command")?.string,
                meta?.get("description")?.string,
                json["type"]?.string == "danger",
                json["message"]?.string,
            )
        }
    }
}

// What the composer's `/` and `@` pickers show. Port of Chat/ComposerModels.swift.

package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue

data class SkillInfo(val id: String, val name: String, val description: String, val enabled: Boolean) {
    companion object {
        fun from(j: JsonValue?): SkillInfo? {
            val id = j?.get("id")?.string ?: return null
            val name = j["name"]?.string ?: return null
            return SkillInfo(id, name, j["description"]?.string ?: "", j["enabled"]?.bool ?: true)
        }
    }
}

data class PromptInfo(val id: String, val name: String, val content: String) {
    companion object {
        fun from(j: JsonValue?): PromptInfo? {
            val id = j?.get("id")?.string ?: return null
            val name = j["name"]?.string ?: return null
            return PromptInfo(id, name, j["content"]?.string ?: "")
        }

        /** The saved prompts a `/` menu lists for what is typed after it. */
        fun matching(query: String, all: List<PromptInfo>): List<PromptInfo> {
            val q = query.lowercase()
            return all.map { it to slashScore(q, it.name, it.content) }.filter { it.second < 3 }.sortedBy { it.second }.map { it.first }
        }
    }
}

/** 0 = name prefix, 1 = name substring, 2 = body only, 3 = no match — the
 *  desktop's ranking, so "desi" puts `design` above a skill that merely
 *  mentions designing. [q] is lowercase. */
internal fun slashScore(q: String, name: String, body: String): Int {
    if (q.isEmpty()) return 0
    val n = name.lowercase()
    if (n.startsWith(q)) return 0
    if (n.contains(q)) return 1
    if (body.lowercase().contains(q)) return 2
    return 3
}

/** A command one of the computer's plugins registered. It runs there. */
data class PluginCommandInfo(val id: String, val title: String, val description: String) {
    val name: String get() = title.ifEmpty { id }
    val subtitle: String? get() = description.ifEmpty { title }.ifEmpty { null }

    companion object {
        fun from(j: JsonValue?): PluginCommandInfo? {
            val id = j?.get("id")?.string?.ifEmpty { null } ?: return null
            return PluginCommandInfo(id, j["title"]?.string ?: "", j["description"]?.string ?: "")
        }
    }
}

/** One kind of object a message can point at, with the scope its search covers. */
data class ReferenceKindInfo(
    val kind: String,
    val label: String,
    val prefixes: List<String>,
    val order: Int,
    val scope: String,
    val available: Boolean,
) {
    val id: String get() = kind

    val scopeLabel: String
        get() = when (scope) {
            "thread" -> "this chat"
            "project" -> "project"
            else -> "everywhere"
        }

    private fun normalizeAlias(raw: String): String =
        raw.trim().lowercase().replace(" ", "")

    private val allAliases: List<String>
        get() = listOf(kind, label) + prefixes

    fun matches(alias: String): Boolean {
        val a = normalizeAlias(alias)
        if (a.isEmpty()) return false
        return allAliases.any { normalizeAlias(it) == a }
    }

    /** Whether a typed head (without colon) starts any alias of this kind, e.g. `@sub` → Subagent. */
    fun matchesPrefix(typed: String): Boolean {
        val t = normalizeAlias(typed)
        if (t.isEmpty()) return false
        return allAliases.any { normalizeAlias(it).startsWith(t) }
    }

    val symbol: String get() = symbol(kind)

    companion object {
        fun from(j: JsonValue?): ReferenceKindInfo? {
            val kind = j?.get("kind")?.string ?: return null
            return ReferenceKindInfo(
                kind,
                j["label"]?.string ?: kind,
                j["prefixes"]?.array?.mapNotNull { it.string } ?: emptyList(),
                j["order"]?.int ?: 0,
                j["scope"]?.string ?: "global",
                j["available"]?.bool ?: true,
            )
        }

        /** SF Symbol name per kind; the design layer maps symbols to icons. */
        fun symbol(kind: String): String = when (kind) {
            "date" -> "calendar"
            "file" -> "doc"
            "project" -> "folder"
            "host" -> "server.rack"
            "agent" -> "person.circle"
            "skill" -> "wand.and.rays"
            "prompt" -> "text.quote"
            "thread" -> "bubble.left"
            "message" -> "text.bubble"
            "snippet" -> "quote.opening"
            "mission" -> "flag"
            "plan" -> "list.bullet.indent"
            "mcp" -> "powerplug"
            "model" -> "cpu"
            "memory" -> "brain"
            "artifact" -> "square.stack.3d.up"
            "tool" -> "terminal"
            "task" -> "checklist"
            "provider" -> "shippingbox"
            "cron" -> "clock"
            "module" -> "square.grid.2x2"
            "mail" -> "envelope"
            "rearview" -> "signpost.right"
            "crystal" -> "diamond"
            "bundle" -> "square.stack"
            "scratch" -> "paperclip"
            else -> "doc"
        }
    }
}

/** A search hit the reader can turn into a mention. */
data class ReferenceCandidate(val uri: String, val kind: String, val title: String, val subtitle: String?) {
    val id: String get() = uri

    companion object {
        fun from(j: JsonValue?): ReferenceCandidate? {
            val uri = j?.get("uri")?.string ?: return null
            val kind = j["kind"]?.string ?: return null
            val sub = j["subtitle"]?.string?.trim()
            return ReferenceCandidate(uri, kind, j["title"]?.string ?: uri, if (sub.isNullOrEmpty()) null else sub)
        }
    }
}

data class CompactResult(val success: Boolean, val compactedCount: Int, val savedTokens: Int, val code: String?, val error: String?) {
    companion object {
        fun from(j: JsonValue?) = CompactResult(
            j?.get("success")?.bool ?: false,
            j?.get("compactedCount")?.int ?: 0,
            j?.get("savedTokens")?.int ?: 0,
            j?.get("code")?.string,
            j?.get("error")?.string,
        )
    }
}

/** A subagent task as the Mac's task registry has it. */
data class SubagentTaskStatus(val status: String, val result: String?, val error: String?) {
    val isRunning: Boolean get() = status in RUNNING

    companion object {
        val RUNNING = setOf("created", "resumed", "running", "async_launched", "queued", "pending", "in_progress")
        val TERMINAL = setOf("completed", "failed", "error", "cancelled", "canceled", "killed", "stopped", "interrupted", "not_found")
        fun from(j: JsonValue?): SubagentTaskStatus? {
            val status = j?.get("status")?.string ?: return null
            return SubagentTaskStatus(status, j["result"]?.get("result")?.string, j["result"]?.get("error")?.string)
        }
    }
}

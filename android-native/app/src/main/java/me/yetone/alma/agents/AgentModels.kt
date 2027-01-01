// herdr's view of the Mac's terminals: workspaces, tabs, panes and the
// coding agents running in them, as /ws/herdr reports it. Named Herdr* so
// they never clash with Alma's own workspaces. Port of Agents/AgentModels.swift.

package me.yetone.alma.agents

import androidx.compose.runtime.Immutable
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import java.net.URLEncoder
import java.text.Collator

/** The lifecycle state herdr reports for an agent. */
enum class AgentStatus(val raw: String) {
    Blocked("blocked"), Working("working"), Done("done"), Idle("idle"), Unknown("unknown");

    /** Lower sorts first: what needs the user comes before what doesn't. */
    val rank: Int
        get() = when (this) {
            Blocked -> 0
            Done -> 1
            Working -> 2
            Idle -> 3
            Unknown -> 4
        }

    val needsYou: Boolean get() = this == Blocked || this == Done

    /** Whether a row draws anything for it. */
    val shows: Boolean get() = this != Idle && this != Unknown

    val label: String
        get() = when (this) {
            Blocked -> "Needs input"
            Working -> "Working"
            Done -> "Done"
            Idle -> "Idle"
            Unknown -> "—"
        }

    companion object {
        fun of(json: JsonValue?): AgentStatus = json?.string?.let { s -> entries.firstOrNull { it.raw == s } } ?: Unknown
        val byRank: Comparator<AgentStatus> = compareBy { it.rank }
    }
}

@Immutable
/** A further login of Claude Code or Codex kept on the computer, besides the
 *  one it was set up with (`/api/herdr/agents`; the server's
 *  herdr/accounts.go). Added on the desktop, in Settings → General. */
data class HerdrAccount(val id: String, val name: String, val agent: String) {
    companion object {
        fun from(j: JsonValue): HerdrAccount? {
            val id = j["id"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val name = j["name"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return HerdrAccount(id, name, j["agent"]?.string ?: return null)
        }

        /** An agent's name with the login it is on: "Claude (Work)". */
        fun named(agent: String, account: String?): String = if (account == null) agent else "$agent ($account)"
    }
}

data class HerdrWorkspace(
    val id: String,
    val label: String,
    val tabCount: Int,
    /** The other workspaces of this name folded into this one
     *  (`HerdrSnapshot.fold`); their tabs and panes read as this one's. */
    val also: List<String> = emptyList(),
    /** The folders it spans besides its own, which the computer's Alma
     *  keeps and hands every agent started in it (--add-dir; `extra_dirs`,
     *  electron/herdr/workspace-dirs.ts). */
    val extraDirs: List<String> = emptyList(),
    /** Its folder is in a git repository: its new chats can each have a
     *  worktree of their own (`git_repo`, electron/herdr/worktree.ts). */
    val gitRepo: Boolean = false,
    /** Whether they do, and the branch they start from; the computer's
     *  Alma remembers both per workspace (`worktree_setting`). */
    val worktree: WorktreeSetting = WorktreeSetting(),
    /** The other machine (`hc machine`) this workspace runs on; null for this computer's. */
    val machine: String? = null,
    /** The workspace's configured root directory from herdr (`space.folder` /
     *  worktree root); null from older servers or spaces without one. */
    val folder: String? = null,
) {
    /** New chats here open in a worktree. */
    val worktreeOn: Boolean get() = gitRepo && worktree.on

    /** Its id and those folded into it. */
    val ids: List<String> get() = listOf(id) + also

    /** The workspace's display name with its remote `hc` machine when set. */
    val title: String get() = if (machine.isNullOrEmpty()) label else "$label · $machine"

    val shortFolder: String? get() = HerdrPane.shortenCwd(folder)

    companion object {
        fun from(j: JsonValue): HerdrWorkspace? {
            val id = j["workspace_id"]?.string ?: return null
            val dirs = j["extra_dirs"]?.array.orEmpty().mapNotNull { it.string?.takeIf { d -> d.isNotEmpty() } }
            val wt = j["worktree_setting"]
            val wto = j["worktree"]
            val folder = j["folder"]?.string?.takeIf { it.isNotEmpty() }
                ?: wto?.get("checkout_path")?.string?.takeIf { it.isNotEmpty() }
                ?: wto?.get("repo_root")?.string?.takeIf { it.isNotEmpty() }
            return HerdrWorkspace(
                id, j["label"]?.string ?: id, j["tab_count"]?.int ?: 0, extraDirs = dirs,
                gitRepo = j["git_repo"]?.bool == true,
                worktree = WorktreeSetting.from(wt),
                machine = j["machine"]?.string?.takeIf { it.isNotEmpty() },
                folder = folder,
            )
        }
    }
}

/** A workspace's worktree choice: on or off, and the branch new worktrees
 *  start from ("" for the repository's default branch). */
@Immutable
data class WorktreeSetting(val on: Boolean = false, val base: String = "") {
    companion object {
        fun from(j: JsonValue?): WorktreeSetting =
            if (j == null) WorktreeSetting() else WorktreeSetting(j["on"]?.bool == true, j["base"]?.string.orEmpty())
    }
}

@Immutable
data class HerdrTab(val id: String, val workspaceID: String, val number: Int, val label: String, val agentStatus: AgentStatus) {
    /** Whether someone named the tab: herdr labels an unnamed one with its
     *  number ("3"), which says nothing about the conversation. */
    val isNamed: Boolean get() {
        // Every list asks this of every chat: most labels are told from "3"
        // and "tab 3" by their first letter, without the pattern.
        val c = label.firstOrNull() ?: return false
        if (c in 'a'..'z' && c != 't' || c in 'A'..'Z' && c != 'T' || c in '\u4e00'..'\u9fff') return true
        return label.isNotBlank() && !GENERIC_LABEL.matches(label.trim())
    }
    val displayName: String get() = if (isNamed) label.trim() else "Tab $number"

    companion object {
        fun from(j: JsonValue): HerdrTab? {
            val id = j["tab_id"]?.string ?: return null
            val ws = j["workspace_id"]?.string ?: return null
            return HerdrTab(id, ws, j["number"]?.int ?: 0, j["label"]?.string ?: "", AgentStatus.of(j["agent_status"]))
        }
    }
}

@Immutable
data class HerdrUsageLimit(
    val message: String,
    val resetText: String? = null,
    val resetAt: java.time.Instant? = null,
    val windowKind: String? = null,
) {
    val windowLabel: String?
        get() = when (windowKind?.trim()?.lowercase()) {
            "5h" -> L10n.tr("5-hour limit")
            "session" -> L10n.tr("Session limit")
            "daily" -> L10n.tr("Daily limit")
            "weekly" -> L10n.tr("Weekly limit")
            "monthly" -> L10n.tr("Monthly limit")
            else -> null
        }

    fun formattedReset(
        now: java.time.Instant = java.time.Instant.now(),
        zone: java.time.ZoneId = java.time.ZoneId.systemDefault(),
    ): String? = resetAt?.let { HerdrSnoozeFormat.target(it, now, zone) } ?: resetText

    fun title(
        now: java.time.Instant = java.time.Instant.now(),
        zone: java.time.ZoneId = java.time.ZoneId.systemDefault(),
    ): String {
        val reset = formattedReset(now, zone)
        val kind = windowLabel
        if (kind != null) {
            return if (reset != null) L10n.tr("$kind · resets $reset") else kind
        }
        return if (reset != null) L10n.tr("Usage limit reached · Resets at $reset") else L10n.tr("Usage limit reached")
    }

    companion object {
        fun from(j: JsonValue?): HerdrUsageLimit? {
            if (j == null) return null
            val message = j["message"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val resetText = j["reset_text"]?.string?.takeIf { it.isNotEmpty() }
            val resetAt = j["reset_at"]?.double?.takeIf { it > 0.0 }?.let { java.time.Instant.ofEpochMilli(it.toLong()) }
            val windowKind = j["window_kind"]?.string?.takeIf { it.isNotEmpty() }
            return HerdrUsageLimit(message, resetText, resetAt, windowKind)
        }
    }
}

@Immutable
data class HerdrScheduledResume(
    val sendAt: java.time.Instant,
    val text: String = "",
    val auto: Boolean = false,
    val reason: String = "usage_limit",
    val snoozedAt: java.time.Instant? = null,
    val windowKind: String? = null,
) {
    val isManualWakeOnly: Boolean get() = reason == "manual" && text.isEmpty()

    companion object {
        fun from(j: JsonValue?): HerdrScheduledResume? {
            if (j == null) return null
            val ms = j["send_at"]?.double?.takeIf { it > 0.0 } ?: return null
            val text = j["text"]?.string ?: ""
            val auto = j["auto"]?.bool == true
            val reason = j["reason"]?.string?.takeIf { it.isNotEmpty() } ?: "usage_limit"
            val snoozedAt = j["snoozed_at"]?.double?.takeIf { it > 0.0 }?.let { java.time.Instant.ofEpochMilli(it.toLong()) }
            val windowKind = j["window_kind"]?.string?.takeIf { it.isNotEmpty() }
            return HerdrScheduledResume(java.time.Instant.ofEpochMilli(ms.toLong()), text, auto, reason, snoozedAt, windowKind)
        }
    }
}

/** A message the chat types in by itself later (`scheduled_send` on the
 *  pane; `/api/herdr/scheduled-send`): the herdr side of the thread's
 *  [me.yetone.alma.chat.ScheduledSend], one per chat. */
object HerdrScheduledSend {
    const val PATH = "/api/herdr/scheduled-send"

    fun from(j: JsonValue?): me.yetone.alma.chat.ScheduledSend? {
        if (j == null) return null
        val text = j["text"]?.string?.takeIf { it.isNotBlank() } ?: return null
        val at = j["at"]?.double?.takeIf { it > 0.0 } ?: return null
        return me.yetone.alma.chat.ScheduledSend(text, java.time.Instant.ofEpochMilli(at.toLong()))
    }

    /** PUT's body: an [at] in the past sends it once the agent is idle. */
    fun body(paneID: String, text: String, at: java.time.Instant): JsonValue =
        JsonValue.of("pane_id" to paneID, "text" to text, "at" to at.toEpochMilli().toDouble())

    /** DELETE's (and GET's) address. */
    fun path(paneID: String): String = "$PATH?pane_id=" + java.net.URLEncoder.encode(paneID, "UTF-8").replace("+", "%20")
}

object HerdrSnoozeFormat {
    fun target(
        until: java.time.Instant,
        now: java.time.Instant = java.time.Instant.now(),
        zone: java.time.ZoneId = java.time.ZoneId.systemDefault(),
        locale: java.util.Locale = java.util.Locale.getDefault(),
    ): String {
        val targetZ = until.atZone(zone)
        val nowZ = now.atZone(zone)
        val timeText = java.time.format.DateTimeFormatter.ofLocalizedTime(java.time.format.FormatStyle.SHORT)
            .withLocale(locale)
            .format(targetZ)
        if (targetZ.toLocalDate() == nowZ.toLocalDate()) {
            return timeText
        }
        val dateText = java.time.format.DateTimeFormatter.ofPattern("MMM d", locale).format(targetZ)
        return "$dateText, $timeText"
    }

    fun countdown(until: java.time.Instant, now: java.time.Instant = java.time.Instant.now()): String {
        val secs = java.time.Duration.between(now, until).seconds
        if (secs <= 0L) return L10n.tr("soon")
        if (secs < 60L) return "${secs}s"
        val totalMin = (secs + 30L) / 60L
        if (totalMin < 60L) return "${totalMin}m"
        val totalHours = totalMin / 60L
        val remMin = totalMin % 60L
        if (totalHours < 24L) {
            return if (remMin == 0L) "${totalHours}h" else "${totalHours}h ${remMin}m"
        }
        val days = totalHours / 24L
        val remHours = totalHours % 24L
        return if (remHours == 0L) "${days}d" else "${days}d ${remHours}h"
    }

    fun subtitle(until: java.time.Instant, autoResume: Boolean, now: java.time.Instant = java.time.Instant.now()): String {
        val cd = countdown(until, now)
        return if (autoResume) L10n.tr("Snoozed · resumes in $cd") else L10n.tr("Snoozed · wakes in $cd")
    }

    fun subtitleWithTarget(
        until: java.time.Instant,
        autoResume: Boolean,
        now: java.time.Instant = java.time.Instant.now(),
        zone: java.time.ZoneId = java.time.ZoneId.systemDefault(),
        locale: java.util.Locale = java.util.Locale.getDefault(),
    ): String = "${subtitle(until, autoResume, now)} (${target(until, now, zone, locale)})"
}

@Immutable
data class HerdrPane(
    val id: String,
    val workspaceID: String,
    val tabID: String,
    val cwd: String?,
    val agent: String?,
    val title: String?,
    val agentStatus: AgentStatus,
    val sessionAgent: String?,
    val sessionKind: String?,
    /** What the session's latest turn was about, named by the Mac's tool model.
     *  The terminal title is set once, from the session's first message. */
    val turnTitle: String? = null,
    val sessionID: String? = null,
    /** What a blocked agent waits for: "ask", an answer to its question,
     *  or "approve", leave to go on. An older Mac doesn't say. */
    val blockedKind: String? = null,
    /** The agent that left this pane mid-turn (crashed, killed), and when. */
    val exitedAgent: String? = null,
    val exitedAt: Double? = null,
    /** When the chat last moved: someone used it, or its agent wrote to its
     *  session, to the minute. An older Mac doesn't say. */
    val lastActive: java.time.Instant? = null,
    /** Asleep: the Mac quit its idle agent and kept the tab (herdr/sleep.ts);
     *  the first message wakes it on the same session. */
    val sleeping: Boolean = false,
    /** The Herdr Core terminal it shows: `t7`, or `box/t7` for one on the
     *  machine this computer's hc calls box. */
    val terminalID: String? = null,
    /** The Herdr Core that terminal lives on, by its permanent id
     *  (electron/herdr/core-ids.ts). An older Mac doesn't say. */
    val machineID: String? = null,
    /** The name someone gave the pane in herdr (Herdr.app's pane rename, the
     *  old herdr's `pane rename`); null when nobody did. */
    val label: String? = null,
    /** The pane of the agent that started this one (`parent_pane_id`:
     *  Herdr Core's `hc run --bg` helpers); null for one a person opened. */
    val parentPaneID: String? = null,
    /** Per-pane permission level: "ask" (confirm each time), "auto" (Claude
     *  auto mode), or "bypass" (full access). Null for unsupported agents or an
     *  older host. */
    val permissionMode: String? = null,
    /** The login it runs on (HerdrAccount), by name; null on the default one. */
    val accountName: String? = null,
    /** Provider/plan usage limit detected on this pane. */
    val usageLimit: HerdrUsageLimit? = null,
    /** Server-side scheduled auto-resume or manual snooze on this pane. */
    val scheduledResume: HerdrScheduledResume? = null,
    /** The message waiting to go in by itself (HerdrScheduledSend). */
    val scheduledSend: me.yetone.alma.chat.ScheduledSend? = null,
) {
    fun isSnoozed(now: java.time.Instant = java.time.Instant.now()): Boolean =
        scheduledResume != null && scheduledResume.sendAt.isAfter(now)
    /** The terminal as one key across computers (its core and its address
     *  there), and whether it lives on the computer listing it; null where
     *  the Mac doesn't say. */
    val meshKey: Pair<String, Boolean>?
        get() {
            val m = machineID?.takeIf { it.isNotEmpty() } ?: return null
            val t = terminalID?.takeIf { it.isNotEmpty() } ?: return null
            val slash = t.indexOf('/')
            return if (slash < 0) "$m|$t" to true else "$m|${t.substring(slash + 1)}" to false
        }

    /** Its agent quit mid-turn and nothing runs there now: someone should look. */
    val exited: Boolean get() = agent == null && exitedAgent != null

    /** What the pane waits on the user for, as a key that changes when it
     *  waits for something new; null while it waits for nothing. */
    val attentionKey: String?
        get() {
            if (exited) return "$id|exited|${(exitedAt ?: 0.0).toLong()}"
            if (agent == null) return null
            return when (agentStatus) {
                AgentStatus.Blocked -> "$id|blocked"
                AgentStatus.Done -> "$id|done"
                else -> null
            }
        }

    /** Needs You's order: questions, then agents that quit, then finished ones. */
    val urgency: Int
        get() = if (exited) 1 else if (agentStatus == AgentStatus.Blocked) 0 else 2

    /** Whether the pane can be shown as a chat rather than a screen. */
    val hasChat: Boolean
        get() = ((sessionAgent == "claude" || sessionAgent == "codex" || sessionAgent == "agy" || sessionAgent == "opencode" || sessionAgent == "grok" || sessionAgent == "codebuddy") && sessionKind == "id") || (sessionAgent == "pi" && sessionKind != null)

    /** Whether the pane opens as a chat: one with a session, or a new one
     *  whose agent keeps chats. Codex names its session only with the
     *  first message, so its new tab starts with an empty chat to write in.
     *  omp (oh-my-pi) keeps pi's session files, and the computer reads it as pi. */
    val opensInChat: Boolean
        get() = hasChat || agent == "claude" || agent == "codex" || agent == "pi" || agent == "omp" || agent == "agy" || agent == "opencode" || agent == "grok" || agent == "codebuddy"

    /** Whether the terminal title only names the agent ("Claude Code",
     *  pi's "π - folder"), which a row's agent mark already says. */
    val titleIsAgentName: Boolean
        get() {
            val title = title ?: return false
            return when (agent) {
                "claude" -> title == "Claude Code"
                "pi", "omp" -> title == "π" || title.startsWith("π - ")
                else -> false
            }
        }

    /** The terminal title when it says what the conversation is about —
     *  not the agent's or shell's own name (PowerShell on Windows leaves its
     *  powershell.exe path up). */
    val topicTitle: String?
        get() {
            val t = title?.trimStart { c ->
                c.isWhitespace() || c in '\u2800'..'\u28FF' || c in "✳✽✻✶✢✴✵✸✹✷∗✦✧·•●○◐◑◒◓★☆▪▫▸▹▶▷◆◇❖⏳⌛"
            }?.trim() ?: return null
            return if (t.isEmpty() || GENERIC_TITLE.matches(t)) null else t
        }

    val displayName: String
        get() {
            if (!title.isNullOrEmpty()) return title
            if (agent != null) return capitalized(agent)
            return cwd?.let { lastPathComponent(it) } ?: id
        }

    val shortCwd: String?
        get() = shortenCwd(cwd)

    companion object {
        fun shortenCwd(raw: String?): String? {
            val cwd = raw?.takeIf { it.isNotEmpty() } ?: return null
            val home = "/Users/"
            if (cwd.startsWith(home)) {
                val slash = cwd.indexOf('/', home.length)
                if (slash >= 0) return "~" + cwd.substring(slash)
            }
            return cwd
        }

        fun from(j: JsonValue): HerdrPane? {
            val id = j["pane_id"]?.string ?: return null
            val ws = j["workspace_id"]?.string ?: return null
            val tab = j["tab_id"]?.string ?: return null
            return HerdrPane(
                id, ws, tab,
                cwd = j["cwd"]?.string,
                agent = j["agent"]?.string,
                title = j["terminal_title_stripped"]?.string?.takeUnless { isPastePlaceholder(it) },
                agentStatus = AgentStatus.of(j["agent_status"]),
                sessionAgent = j["agent_session"]?.get("agent")?.string,
                sessionKind = j["agent_session"]?.get("kind")?.string,
                turnTitle = j["turn_title"]?.string?.takeUnless { isPastePlaceholder(it) },
                label = j["label"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                sessionID = j["agent_session"]?.get("value")?.string,
                blockedKind = j["blocked_kind"]?.string,
                exitedAgent = j["agent_exited"]?.get("agent")?.string,
                exitedAt = j["agent_exited"]?.get("at")?.double,
                lastActive = j["last_active"]?.double?.let { java.time.Instant.ofEpochMilli(it.toLong()) },
                sleeping = j["sleeping"]?.bool == true,
                terminalID = j["terminal_id"]?.string,
                machineID = j["machine_id"]?.string,
                parentPaneID = j["parent_pane_id"]?.string?.takeIf { it.isNotEmpty() },
                permissionMode = j["permission_mode"]?.string?.takeIf { it == "ask" || it == "auto" || it == "bypass" },
                accountName = j["account"]?.get("name")?.string?.takeIf { it.isNotEmpty() },
                usageLimit = HerdrUsageLimit.from(j["usage_limit"]),
                scheduledResume = HerdrScheduledResume.from(j["scheduled_resume"]),
                scheduledSend = HerdrScheduledSend.from(j["scheduled_send"]),
            )
        }
    }
}

/** `String.capitalized`: every word's first letter upper case, the rest lower. */
internal fun capitalized(s: String): String =
    s.split(" ").joinToString(" ") { w -> w.lowercase().replaceFirstChar { it.titlecase() } }

/** `NSString.lastPathComponent`. */
internal fun lastPathComponent(p: String): String {
    if (p == "/") return "/"
    val t = p.trimEnd('/')
    return t.substringAfterLast('/')
}

@Immutable
data class HerdrSnapshot(
    val version: String? = null,
    val workspaces: List<HerdrWorkspace> = emptyList(),
    val tabs: List<HerdrTab> = emptyList(),
    val panes: List<HerdrPane> = emptyList(),
) {
    // Derived O(1) lookup indices matching iOS HerdrSnapshot.Positions: avoids
    // quadratic O(tabs * panes) scans across the Agents page when dozens of
    // tabs and panes are open. Excluded from data-class equals/hashCode/copy.
    private val tabsByWorkspace: Map<String, List<HerdrTab>> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        tabs.groupBy { it.workspaceID }
    }
    private val panesByTab: Map<String, List<HerdrPane>> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        panes.groupBy { it.tabID }
    }
    private val panesByWorkspace: Map<String, List<HerdrPane>> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        panes.groupBy { it.workspaceID }
    }
    private val tabById: Map<String, HerdrTab> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        buildMap(tabs.size) { for (t in tabs) putIfAbsent(t.id, t) }
    }
    private val paneById: Map<String, HerdrPane> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        buildMap(panes.size) { for (p in panes) putIfAbsent(p.id, p) }
    }
    private val workspaceById: Map<String, HerdrWorkspace> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        buildMap(workspaces.size) {
            for (w in workspaces) {
                putIfAbsent(w.id, w)
                for (a in w.also) putIfAbsent(a, w)
            }
        }
    }

    /** In herdr's order, which is the order on screen. `number` can lag
     *  behind a tab that was moved, so it isn't used for sorting. */
    fun tabs(workspace: HerdrWorkspace): List<HerdrTab> = tabsByWorkspace[workspace.id] ?: emptyList()
    fun panes(tab: HerdrTab): List<HerdrPane> = panesByTab[tab.id] ?: emptyList()
    fun pane(id: String): HerdrPane? = paneById[id]
    fun tab(id: String): HerdrTab? = tabById[id]
    fun workspace(id: String): HerdrWorkspace? = workspaceById[id]

    /** The workspace's configured root directory, falling back to its first
     *  tab's first pane cwd only when the server didn't report one
     *  (Discord: humorce). */
    fun workspaceFolder(ws: HerdrWorkspace): String? {
        ws.folder?.takeIf { it.isNotEmpty() }?.let { return it }
        workspace(ws.id)?.folder?.takeIf { it.isNotEmpty() }?.let { return it }
        tabs(ws).firstOrNull()?.let { panes(it).firstOrNull()?.cwd }?.takeIf { it.isNotEmpty() }?.let { return it }
        return panes.firstOrNull { it.workspaceID in ws.ids && !it.cwd.isNullOrEmpty() }?.cwd
    }

    /** What to call a pane: the tab's name when someone named it, else the
     *  pane's (renamed in herdr, X: @Orz_C), else the terminal title's topic,
     *  else the latest turn's, else "Tab N" — as on the Mac. */
    fun name(pane: HerdrPane): String {
        val tab = tab(pane.tabID)
        if (tab != null && tab.isNamed) return tab.label.trim()
        pane.label?.let { return it }
        pane.topicTitle?.let { return it }
        pane.turnTitle?.trim()?.takeIf { it.isNotEmpty() }?.let { return it }
        return tab?.displayName ?: pane.displayName
    }

    /** Agents waiting on the user, most urgent first. */
    val needsYou: List<HerdrPane> by lazy(LazyThreadSafetyMode.PUBLICATION) {
        panes.filter { !it.isSnoozed() && ((it.agent != null && it.agentStatus.needsYou) || it.exited) }.sortedBy { it.urgency }
    }

    val anyBlocked: Boolean by lazy(LazyThreadSafetyMode.PUBLICATION) {
        panes.any { it.agent != null && it.agentStatus == AgentStatus.Blocked }
    }

    /** When the tab's chat last moved: its latest pane's. */
    fun lastActive(tab: HerdrTab): java.time.Instant? {
        var best: java.time.Instant? = null
        for (p in panes(tab)) {
            val t = p.lastActive ?: continue
            if (best == null || t.isAfter(best)) best = t
        }
        return best
    }

    /** Whether the Mac says when chats last moved (an older one doesn't). */
    val knowsTimes: Boolean by lazy(LazyThreadSafetyMode.PUBLICATION) {
        panes.any { it.lastActive != null }
    }

    /** The lead pane a tab shows: a root agent pane in the tab (not a child
     *  of another pane in the same tab, preferring one that is itself a
     *  parent), else a parent pane in the tab, else any agent pane, else the
     *  first pane. */
    fun leadPane(tab: HerdrTab): HerdrPane? {
        val list = panes(tab)
        if (list.isEmpty()) return null
        val inTab = list.map { it.id }.toHashSet()
        val isParent = HashSet<String>()
        for (p in list) {
            val par = p.parentPaneID
            if (par != null && par in inTab) isParent += par
        }
        var rootAgent: HerdrPane? = null
        var parentPane: HerdrPane? = null
        var anyAgent: HerdrPane? = null
        for (p in list) {
            val isRoot = p.parentPaneID == null || p.parentPaneID !in inTab
            if (p.agent != null && isRoot) {
                if (p.id in isParent) return p
                if (rootAgent == null) rootAgent = p
            }
            if (p.id in isParent && parentPane == null) parentPane = p
            if (p.agent != null && anyAgent == null) anyAgent = p
        }
        return rootAgent ?: parentPane ?: anyAgent ?: list.firstOrNull()
    }

    /** The row's title: the tab's name when someone gave it one, else what
     *  its lead agent's chat is about (`name(pane)`), else its number. */
    fun title(tab: HerdrTab): String {
        if (tab.isNamed) return tab.label.trim()
        val lead = leadPane(tab) ?: return tab.displayName
        return name(lead)
    }

    /** What the tab's agents named their sessions and latest turns, the lead
     *  pane first, without the tab's own label or a title that only names the
     *  agent or the shell: the names the rename sheet offers in a tap. */
    fun sessionTitles(tab: HerdrTab): List<String> {
        val panes = panes(tab)
        val lead = leadPane(tab)
        val label = tab.label.trim()
        val seen = HashSet<String>()
        val out = ArrayList<String>()
        fun add(raw: String?) {
            val title = raw?.trim() ?: return
            if (title.isEmpty() || title == label || GENERIC_TITLE.matches(title) || !seen.add(title)) return
            out.add(title)
        }
        for (pane in listOfNotNull(lead) + panes) {
            add(pane.topicTitle)
            add(pane.turnTitle)
        }
        return out
    }

    fun workspaces(sort: AgentSort, pinned: List<String> = emptyList()): List<HerdrWorkspace> {
        val base = when (sort) {
            // sortedWith is stable: ties keep their order.
            AgentSort.Herdr -> workspaces
            AgentSort.Status -> workspaces.sortedWith(compareBy { status(it).rank })
            AgentSort.Name -> workspaces.sortedWith { a, b -> localizedStandardCompare(a.label, b.label) }
        }
        if (pinned.isEmpty()) return base
        val rank = HashMap<String, Int>(pinned.size)
        pinned.forEachIndexed { i, id -> rank.putIfAbsent(id, i) }
        fun wsRank(ws: HerdrWorkspace): Int = ws.ids.mapNotNull { rank[it] }.minOrNull() ?: Int.MAX_VALUE
        return base.sortedWith(compareBy { wsRank(it) })
    }

    fun tabs(workspace: HerdrWorkspace, sort: AgentSort): List<HerdrTab> {
        val tabs = tabs(workspace)
        return when (sort) {
            AgentSort.Herdr -> tabs
            AgentSort.Status -> tabs.sortedWith(compareBy { it.agentStatus.rank })
            AgentSort.Name -> tabs.sortedWith { a, b -> localizedStandardCompare(a.displayName, b.displayName) }
        }
    }

    /** The most pressing status among a workspace's panes. */
    private fun status(workspace: HerdrWorkspace): AgentStatus {
        val list = panesByWorkspace[workspace.id] ?: return AgentStatus.Unknown
        var best: AgentStatus? = null
        for (p in list) {
            val s = p.agentStatus
            if (best == null || s.rank < best.rank) best = s
        }
        return best ?: AgentStatus.Unknown
    }

    /** Whether any workspace in this snapshot lives on a remote `hc` machine. */
    val hasRemoteMachine: Boolean get() = workspaces.any { !it.machine.isNullOrEmpty() }

    companion object {
        val empty = HerdrSnapshot()

        fun from(j: JsonValue): HerdrSnapshot {
            val (spaces, into) = fold((j["workspaces"]?.array ?: emptyList()).mapNotNull { HerdrWorkspace.from(it) })
            return HerdrSnapshot(
                version = j["version"]?.string,
                workspaces = spaces,
                tabs = (j["tabs"]?.array ?: emptyList()).mapNotNull { HerdrTab.from(it) }
                    .map { t -> into[t.workspaceID]?.let { t.copy(workspaceID = it) } ?: t },
                panes = (j["panes"]?.array ?: emptyList()).mapNotNull { HerdrPane.from(it) }
                    .map { p -> into[p.workspaceID]?.let { p.copy(workspaceID = it) } ?: p },
            )
        }

        /** The old herdr's workspace and Herdr Core's of the same name are
         *  one project while its chats move from one to the other, as on the
         *  Mac; so are the copies an early move made in Herdr Core. The one
         *  standing for them is Herdr Core's with the most tabs, in the place
         *  of the first. `into` maps each folded id to the one it went into. */
        private fun normFoldFolder(folder: String?): String {
            val s = folder?.trim()?.replace('\\', '/') ?: ""
            if (s.isEmpty() || s == "/") return s
            if (s.length >= 2 && s[1] == ':') {
                val drive = s[0].lowercaseChar()
                val rest = s.substring(2).trimEnd('/')
                return if (rest.isEmpty()) "$drive:/" else "$drive:$rest"
            }
            return s.trimEnd('/')
        }

        fun fold(list: List<HerdrWorkspace>): Pair<List<HerdrWorkspace>, Map<String, String>> {
            fun core(w: HerdrWorkspace) = w.id.startsWith("hc:")
            fun baseKey(w: HerdrWorkspace) = "${w.machine.orEmpty()}\u0000${w.label}"
            val folders = mutableMapOf<String, MutableSet<String>>()
            for (w in list) {
                val f = normFoldFolder(w.folder)
                if (f.isNotEmpty()) folders.getOrPut(baseKey(w)) { mutableSetOf() }.add(f)
            }
            fun key(w: HerdrWorkspace): String {
                val b = baseKey(w)
                return if ((folders[b]?.size ?: 0) > 1) "$b\u0000${normFoldFolder(w.folder)}" else b
            }
            val named = list.filter(::core).map(::key).toSet()
            val lead = mutableMapOf<String, HerdrWorkspace>()
            for (w in list) {
                val wk = key(w)
                if (wk !in named) continue
                val l = lead[wk]
                if (l == null || (core(w) && (!core(l) || w.tabCount > l.tabCount))) lead[wk] = w
            }
            val out = mutableListOf<HerdrWorkspace>()
            val at = mutableMapOf<String, Int>()
            val into = mutableMapOf<String, String>()
            for (w in list) {
                val wk = key(w)
                val l = lead[wk]
                if (l == null) {
                    out.add(w)
                    continue
                }
                val k = at.getOrPut(wk) {
                    out.add(l.copy(also = emptyList(), tabCount = 0))
                    out.size - 1
                }
                val cur = out[k]
                out[k] = cur.copy(
                    tabCount = cur.tabCount + w.tabCount,
                    also = if (w.id != l.id) cur.also + w.id else cur.also,
                    folder = cur.folder?.takeIf { it.isNotEmpty() } ?: w.folder?.takeIf { it.isNotEmpty() },
                )
                if (w.id != l.id) into[w.id] = l.id
            }
            return out to into
        }
    }
}

/** Whether a pane's folder has landed in the remote's default branch, as
 *  the computer's git sees it (GET /api/herdr/landed): uncommitted changes,
 *  commits origin's default branch lacks, or neither. As iOS's HerdrLanded. */
@Immutable
data class HerdrLanded(
    val state: State,
    val branch: String = "",
    /** The branch compared against, e.g. "origin/main". */
    val base: String = "",
    val ahead: Int = 0,
    val changes: Int = 0,
) {
    enum class State(val raw: String) { Dirty("dirty"), Ahead("ahead"), Landed("landed") }

    /** Shown beside a PR's badge only for uncommitted changes: the badge
     *  already tells an open branch from a merged one. */
    fun shown(withPR: Boolean): Boolean = !withPR || state == State.Dirty

    companion object {
        fun from(j: JsonValue): HerdrLanded? {
            val st = j["state"]?.string?.let { s -> State.entries.firstOrNull { it.raw == s } } ?: return null
            return HerdrLanded(
                state = st,
                branch = j["branch"]?.string ?: "",
                base = j["base"]?.string ?: "",
                ahead = j["ahead"]?.int ?: 0,
                changes = j["changes"]?.int ?: 0,
            )
        }
    }
}

/** A folder's pull request, as the Mac's `gh` reports it for the
 *  branch checked out there. */
@Immutable
data class HerdrPR(
    val number: Int,
    val url: String,
    val title: String = "",
    val state: State = State.Open,
    val draft: Boolean = false,
    val branch: String = "",
    val base: String = "",
    val checks: Checks? = null,
    /** MERGEABLE, CONFLICTING or UNKNOWN. */
    val mergeable: String = "UNKNOWN",
) {
    enum class State(val raw: String) { Open("OPEN"), Merged("MERGED"), Closed("CLOSED") }
    enum class Checks(val raw: String) { Pending("pending"), Success("success"), Failure("failure") }

    val isOpen: Boolean get() = state == State.Open
    val failing: Boolean get() = isOpen && checks == Checks.Failure
    /** Open, ready, not in conflict, checks passed (or none): Merge is offered. */
    val canMerge: Boolean
        get() = isOpen && !draft && mergeable != "CONFLICTING" && (checks == null || checks == Checks.Success)

    companion object {
        fun from(j: JsonValue): HerdrPR? {
            val n = j["number"]?.int ?: return null
            val u = j["url"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return HerdrPR(
                number = n,
                url = u,
                title = j["title"]?.string ?: "",
                state = j["state"]?.string?.let { s -> State.entries.firstOrNull { it.raw == s } } ?: State.Open,
                draft = j["draft"]?.bool ?: false,
                branch = j["branch"]?.string ?: "",
                base = j["base"]?.string ?: "",
                checks = j["checks"]?.string?.let { s -> Checks.entries.firstOrNull { it.raw == s } },
                mergeable = j["mergeable"]?.string ?: "UNKNOWN",
            )
        }
    }
}

private val collator: Collator by lazy { Collator.getInstance().apply { strength = Collator.SECONDARY } }

/** Finder-like ordering (`localizedStandardCompare`): case-insensitive, digit runs by value. */
internal fun localizedStandardCompare(a: String, b: String): Int {
    var i = 0
    var j = 0
    while (i < a.length && j < b.length) {
        val ca = a[i]
        val cb = b[j]
        if (ca.isDigit() && cb.isDigit()) {
            var ei = i
            while (ei < a.length && a[ei].isDigit()) ei++
            var ej = j
            while (ej < b.length && b[ej].isDigit()) ej++
            val na = a.substring(i, ei).trimStart('0')
            val nb = b.substring(j, ej).trimStart('0')
            if (na.length != nb.length) return na.length - nb.length
            val c = na.compareTo(nb)
            if (c != 0) return c
            i = ei
            j = ej
        } else {
            var ei = i
            while (ei < a.length && !a[ei].isDigit()) ei++
            var ej = j
            while (ej < b.length && !b[ej].isDigit()) ej++
            val c = collator.compare(a.substring(i, ei), b.substring(j, ej))
            if (c != 0) return c
            i = ei
            j = ej
        }
    }
    return (a.length - i) - (b.length - j)
}

// Chat

/** An image the transcript refers to, as a path the backend serves. */
@Immutable
data class HerdrImage(val url: String) {
    companion object {
        fun from(j: JsonValue): HerdrImage? = j["url"]?.string?.let { HerdrImage(it) }
    }
}

@Immutable
data class HerdrToolCall(
    val id: String,
    val name: String,
    val summary: String?,
    val input: Map<String, JsonValue>,
    val result: String?,
    val resultImages: List<HerdrImage>,
    val isError: Boolean,
    val done: Boolean,
    /** A background job's start, so its card can say how long it ran. */
    val startedAt: java.time.Instant? = null,
) {
    /** The files it gave the user with `alma send`. Read once: the chat asks
     *  each time it draws. */
    val sent: List<HerdrSent.Sent> by lazy(LazyThreadSafetyMode.PUBLICATION) { HerdrSent.read(this) }

    fun string(key: String): String? = input[key]?.string

    companion object {
        fun from(j: JsonValue): HerdrToolCall? {
            val id = j["id"]?.string ?: return null
            val name = j["name"]?.string ?: return null
            return HerdrToolCall(
                id, name,
                summary = j["summary"]?.string,
                input = j["input"]?.obj ?: emptyMap(),
                result = j["result"]?.string,
                resultImages = (j["result_images"]?.array ?: emptyList()).mapNotNull { HerdrImage.from(it) },
                isError = j["is_error"]?.bool ?: false,
                done = j["done"]?.bool ?: false,
                startedAt = j["started_at"]?.string?.let { runCatching { java.time.Instant.parse(it) }.getOrNull() },
            )
        }
    }
}

@Immutable
data class HerdrChatItem(
    val id: String,
    val kind: Kind,
    val text: String?,
    val images: List<HerdrImage>,
    val tool: HerdrToolCall?,
    /** A message the user sent while the agent was working, which it took
     *  in mid-turn rather than as a new turn. */
    val queued: Boolean,
    /** `teammate`: who sent it. */
    val from: String? = null,
    /** `teammate`: the sender's one-line summary, if any. */
    val summary: String? = null,
    /** When the agent wrote it, if the transcript says. */
    val time: java.time.Instant? = null,
    /** `notice`: "input" for a slash command the person ran, "output" for
     *  what it printed. */
    val command: String? = null,
    /** `recap`, when Alma made it: what the user first asked of the session. */
    val ask: String? = null,
) {
    /** `Recap`: Claude Code's summary of where an idle session stands.
     *  `Teammate`: a message an agent-teams teammate sent to this (lead) session. */
    enum class Kind(val raw: String) {
        User("user"), Assistant("assistant"), Thinking("thinking"), Tool("tool"), Notice("notice"), Recap("recap"), Teammate("teammate")
    }

    companion object {
        /** The chat, read from the agent's own session file, has it at work
         *  on its next step with no call of its waiting: nothing on its
         *  screen is a question for the person, whatever a reading of the
         *  screen says, or an Alma that read it (agy shows the message sent
         *  last above its input box, "esc to cancel" under it: it read as a
         *  choice, X: @Orz_C). A question, or a leave to run something, is a
         *  call written before the agent waits. The newest item says: the
         *  person's message, thinking, or a call with its result → at work;
         *  a call waiting, an answer, a notice (an interruption), or a chat
         *  untouched for 10 minutes → it may ask. As the desktop's
         *  herdr.ChatBusy and iOS's HerdrChatItem.busy. */
        fun busy(items: List<HerdrChatItem>, now: java.time.Instant = java.time.Instant.now()): Boolean {
            val it = items.lastOrNull() ?: return false
            val time = it.time ?: return false
            if (java.time.Duration.between(time, now).seconds > 600) return false
            return when (it.kind) {
                Kind.User, Kind.Thinking -> true
                Kind.Tool -> it.tool?.done == true
                else -> false
            }
        }

        fun from(j: JsonValue): HerdrChatItem? {
            val id = j["id"]?.string ?: return null
            val k = j["kind"]?.string ?: return null
            val kind = Kind.entries.firstOrNull { it.raw == k } ?: return null
            return HerdrChatItem(
                id, kind,
                text = j["text"]?.string,
                images = (j["images"]?.array ?: emptyList()).mapNotNull { HerdrImage.from(it) },
                tool = j["tool"]?.let { HerdrToolCall.from(it) },
                queued = j["queued"]?.bool ?: false,
                from = j["from"]?.string,
                summary = j["summary"]?.string,
                time = j["time"]?.string?.let { runCatching { java.time.Instant.parse(it) }.getOrNull() },
                command = j["command"]?.string,
            )
        }
    }
}

/** A message sent in a herdr chat, as `/api/herdr/chat/turns` lists every
 *  one of the session for the rail: the id its chat item has, its text cut
 *  to 400 characters. */
@Immutable
data class HerdrChatTurn(val id: String, val text: String) {
    companion object {
        fun from(j: JsonValue): HerdrChatTurn? {
            val id = j["id"]?.string ?: return null
            return HerdrChatTurn(id, j["text"]?.string.orEmpty())
        }
    }
}

/** A message waiting in the agent's queue until it takes it. */
@Immutable
data class HerdrQueuedMessage(
    val id: String,
    val text: String,
    /** The keys that have the agent take what waits at its next step, read off
     *  its screen (agy's alt+m); Claude Code's are [AgentQueued.claudeKeys]. */
    val sendKeys: List<String> = emptyList(),
    /** The agent gives it back to be changed (AgentQueueEdit.kt). An older
     *  computer never says so. */
    val editable: Boolean = false,
) {
    companion object {
        fun from(j: JsonValue): HerdrQueuedMessage? {
            val id = j["id"]?.string ?: return null
            val text = j["text"]?.string ?: return null
            return HerdrQueuedMessage(id, text, j["send_keys"]?.array.orEmpty().mapNotNull { it.string }, j["editable"]?.bool ?: false)
        }

        fun list(j: JsonValue?): List<HerdrQueuedMessage> = (j?.array ?: emptyList()).mapNotNull { from(it) }
    }
}

/** What a Claude Code session runs on, as the computer reads it from the
 *  transcript (`readAgentSettings` in electron/herdr/transcript.ts). */
@Immutable
data class HerdrAgentSettings(
    /** A model ID ("claude-opus-5-5") or the name `/model` printed ("Opus 5.5"). */
    val model: String? = null,
    val effort: String? = null,
    /** Who serves [model], where one model comes from several (OpenCode). */
    val modelProvider: String? = null,
    /** Whether the computer reads them at all: one older than 0.4.383 doesn't. */
    val known: Boolean = false,
    /** What each alias runs where the user pointed it elsewhere (Claude Code
     *  routed to another provider: `ANTHROPIC_DEFAULT_SONNET_MODEL=glm-4.6`).
     *  The computer reads them from the session's environment and settings
     *  files (electron/herdr/claude-models.ts); an older one sends none. */
    val aliases: Map<String, String> = emptyMap(),
    /** Other model IDs the user configured (ANTHROPIC_MODEL, settings `model`…). */
    val configured: List<String> = emptyList(),
    /** What the session starts on, for before its first reply names the
     *  model: an alias as the model it maps to. */
    val defaultModel: String? = null,
    /** What the session was started on (`models.start`), an alias as is
     *  ("opus"), and the level (`models.effort`); an older computer sends neither. */
    val start: String? = null,
    val startEffort: String? = null,
    /** Tokens in the context as of the latest reply; null when nobody says
     *  (an older computer, or right after compacting). */
    val contextTokens: Int? = null,
    /** How many the context holds, where the agent's transcript says (Codex). */
    val contextWindow: Int? = null,
) {
    companion object {
        fun from(j: JsonValue?): HerdrAgentSettings {
            val config = j?.get("models")
            val aliases = (config?.get("aliases")?.obj ?: emptyMap()).mapNotNull { (k, v) -> v.string?.trim()?.takeIf { it.isNotEmpty() }?.let { k to it } }.toMap()
            val configured = (config?.get("configured")?.array ?: emptyList()).mapNotNull { it.string?.trim()?.takeIf { s -> s.isNotEmpty() } }
            val text = { v: JsonValue? -> v?.string?.trim()?.takeIf { it.isNotEmpty() } }
            return HerdrAgentSettings(
                j?.get("model")?.string, j?.get("effort")?.string, text(j?.get("modelProvider")), known = j != null, aliases = aliases, configured = configured,
                defaultModel = config?.get("default")?.string,
                start = text(config?.get("start")),
                startEffort = text(config?.get("effort"))?.lowercase(),
                contextTokens = j?.get("contextTokens")?.int?.takeIf { it > 0 },
                contextWindow = j?.get("contextWindow")?.int?.takeIf { it > 0 },
            )
        }

        private val claudeModelRe = Regex("""claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?(\[1m\])?""")

        fun displayName(model: String): String {
            val m = claudeModelRe.matchEntire(model) ?: return model
            val g = m.groupValues
            val version = listOf(g[2], g[3]).filter { it.isNotEmpty() }.joinToString(".")
            return g[1].replaceFirstChar { it.uppercase() } + " " + version + (if (g[4].isEmpty()) "" else " (1M)")
        }

        /** A model ID typed in for `/model`, or null when it can't be one. */
        fun customModel(typed: String): String? = typed.trim().takeIf { it.isNotEmpty() && it.none(Char::isWhitespace) }

        /** The aliases Claude Code's `/model` takes. */
        val models = listOf("fable" to "Fable", "opus" to "Opus", "sonnet" to "Sonnet", "haiku" to "Haiku")
    }
}

@Immutable
class HerdrChatPage(val items: List<HerdrChatItem>, val start: Long, val end: Long) {
    /** Parses the last replies before they are shown; off the main thread. */
    fun readAhead() {
        runCatching {
            me.yetone.alma.markdown.MarkdownAhead.replies(
                items.asReversed().asSequence().filter { it.kind == HerdrChatItem.Kind.Assistant }.mapNotNull { it.text },
            )
        }
    }

    companion object {
        fun from(j: JsonValue?): HerdrChatPage? {
            if (j == null) return null
            val start = j["start"]?.double ?: return null
            val end = j["end"]?.double ?: return null
            return HerdrChatPage((j["items"]?.array ?: emptyList()).mapNotNull { HerdrChatItem.from(it) }, start.toLong(), end.toLong())
        }
    }
}

object HerdrMedia {
    val extensions = setOf("png", "jpg", "jpeg", "gif", "webp", "heic")

    /** What RemoteImage fetches for an image the chat refers to: the
     *  backend's own `/api/herdr/image/…` URL, or a file on the computer the
     *  chat runs on. [machine] is that computer as herdr-core names it, null
     *  for the one the phone is connected to (postmortem/798). */
    fun url(ref: String, machine: String?): String {
        if (ref.startsWith("/api/")) return ref
        if (!machine.isNullOrEmpty() && ref.startsWith("/")) {
            return "/api/herdr/machine/read?machine=" + queryEncode(machine) + "&path=" + queryEncode(ref)
        }
        return "/api/herdr/file?path=" + queryEncode(ref)
    }

    /** What to show when the chat's computer has no such picture: one sent
     *  from a phone before uploads went there is still on the computer the
     *  phone was connected to. Only for uploads: any other file of the same
     *  path there is another picture. */
    fun fallback(ref: String, machine: String?): List<String> {
        val far = url(ref, machine)
        val near = url(ref, null)
        return if (far != near && "/alma/herdr/uploads/" in ref) listOf(near) else emptyList()
    }

    /** Where a file for a chat goes: [machine] as in [url]. */
    fun uploadPath(query: List<Pair<String, String>>, machine: String?): String {
        val all = if (machine.isNullOrEmpty()) query else query + ("machine" to machine)
        return "/api/herdr/upload" + if (all.isEmpty()) "" else all.joinToString("&", "?") { (k, v) -> k + "=" + queryEncode(v) }
    }

    private val imagePattern = Regex(
        """(?:^|[^A-Za-z0-9_./~\\-])(~?/(?!/)[^\s`)\]"'<>，。；、！？）」》]+\.(?:png|jpe?g|gif|webp|heic))(?![A-Za-z0-9_-]|\.[A-Za-z0-9])""",
        RegexOption.IGNORE_CASE,
    )

    /** Absolute image paths mentioned in a piece of text, for showing the
     *  screenshots an agent talks about. A path may follow any punctuation
     *  ("全开：/tmp/a.png") but not a word or another path, and "//" is a
     *  URL's, not a path; CJK punctuation ends one. */
    fun imagePaths(text: String): List<String> {
        if (text.isEmpty()) return emptyList()
        synchronized(pathsSeen) { pathsSeen[text] }?.let { return it }
        val seen = HashSet<String>()
        val out = imagePattern.findAll(text).mapNotNull { m ->
            val p = m.groupValues[1]
            if (seen.add(p)) p else null
        }.toList()
        synchronized(pathsSeen) { pathsSeen[text] = out }
        return out
    }
    /** The paths last found, by text: every row on screen looked through its
     *  whole message again on each frame it was composed (X: @Orz_C). */
    private val pathsSeen = object : java.util.LinkedHashMap<String, List<String>>(64, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, List<String>>?) = size > 128
    }
}

/** URLComponents' query encoding: spaces as %20, `/` kept. */
internal fun queryEncode(s: String): String =
    URLEncoder.encode(s, "UTF-8").replace("+", "%20").replace("%2F", "/").replace("%3A", ":").replace("%7E", "~")

/** What sits typed in Claude Code's input box. Interrupted before it
 *  answers, Claude Code puts the prompt (and any queued ones) back there;
 *  left in place, the next message the phone sends is typed onto its end
 *  and goes as one, and each stop and send after that adds another. */
object ClaudeInput {
    private class Cell(val char: Char, val dim: Boolean, val inverse: Boolean)
    private val lineSplit = Regex("\r\n|[\n\r\u000B\u000C\u0085\u2028\u2029]")

    /** The typed text, its rows as drawn (a long line wraps), or null when
     *  the box is empty or shows only dim text (a suggestion, a placeholder). */
    fun typedRows(ansi: String): List<String>? {
        val rows = ansi.split(lineSplit).map { cells(it) }
        val top = rows.indexOfLast { it.firstOrNull()?.char == '❯' }
        if (top < 0) return null
        // The box closes with a rule under it; no rule, no box.
        val bottom = (top + 1 until rows.size).firstOrNull { isRule(rows[it]) } ?: return null
        val lines = mutableListOf<String>()
        var typed = false
        for (n in top until bottom) {
            // "❯ " opens the first row; the rest are indented to match.
            var cells = rows[n].drop(if (n == top) 1 else 0)
            repeat(2) { if (cells.firstOrNull()?.let { it.char == ' ' || it.char == '\u00a0' } == true) cells = cells.drop(1) }
            // A panel drawn beside the pane on the same rows is not the box's.
            val chars = cells.map { it.char }
            val bar = chars.indices.firstOrNull { chars[it] == '│' && it >= 2 && chars[it - 1] == ' ' && chars[it - 2] == ' ' }
            if (bar != null) cells = cells.take(bar)
            val kept = cells.filter { !it.dim }
            if (kept.any { !it.inverse && !it.char.isWhitespace() }) typed = true
            lines.add(String(kept.map { it.char }.toCharArray()).replace('\u00a0', ' ').trim())
        }
        if (!typed) return null
        while (lines.lastOrNull()?.isEmpty() == true) lines.removeAt(lines.lastIndex)
        return lines
    }

    /** The text to give back for `rows`: the sent messages it is, verbatim,
     *  when it matches the last of them (Claude Code joins queued prompts
     *  with a newline, and wraps long ones), else the rows as lines. */
    fun restored(rows: List<String>, sent: List<String>): String {
        val shown = squeezed(rows.joinToString(""))
        for (k in minOf(sent.size, 6) downTo 1) {
            val tail = sent.takeLast(k)
            if (squeezed(tail.joinToString("")) == shown) return tail.joinToString("\n")
        }
        return rows.joinToString("\n")
    }

    private fun squeezed(s: String) = s.filterNot { it.isWhitespace() }

    private fun isRule(row: List<Cell>): Boolean {
        val first = row.firstOrNull { !it.char.isWhitespace() } ?: return false
        return first.char == '─' || first.char == '━'
    }

    /** A row's characters with whether each is drawn dim or inverted (a
     *  drawn cursor), its SGR codes read and dropped. */
    private fun cells(row: String): List<Cell> {
        val out = ArrayList<Cell>(row.length)
        var dim = false
        var inverse = false
        var i = 0
        while (i < row.length) {
            if (row[i] == '\u001b') {
                val next = i + 1
                if (next >= row.length || row[next] != '[') { i = next; continue }
                var j = next + 1
                while (j < row.length && !(row[j].isLetter() || row[j] == '~')) j++
                if (j >= row.length) break
                if (row[j] == 'm') {
                    val params = row.substring(next + 1, j).split(';').map { it.toIntOrNull() ?: 0 }
                    var p = 0
                    while (p < params.size) {
                        when (params[p]) {
                            0 -> { dim = false; inverse = false }
                            2 -> dim = true
                            22 -> dim = false
                            7 -> inverse = true
                            27 -> inverse = false
                            // A colour's own numbers are not codes.
                            38, 48, 58 -> p += if (p + 1 < params.size && params[p + 1] == 2) 4 else 2
                        }
                        p++
                    }
                }
                i = j + 1
                continue
            }
            out.add(Cell(row[i], dim, inverse))
            i++
        }
        return out
    }
}

/** The prompt Claude Code suggests next. It draws it as dim text on an
 *  empty prompt line (`❯ ` then SGR 2), which the transcript never sees. */
object ClaudeSuggestion {
    // Herdr Core's repaint writes dim as "ESC[0;2m".
    private val dim = Regex("(?:\u001b\\[0m)?\u001b\\[(?:0;)?2m([^\u001b]+)\u001b\\[0m\\s*")
    private val lineSplit = Regex("\r\n|\n|\r")

    fun parse(ansi: String): String? {
        val lines = ansi.split(lineSplit).filter { it.isNotEmpty() }
        for (line in lines.asReversed()) {
            if (!(line.startsWith("❯ ") || line.startsWith("❯ "))) continue
            val rest = line.substring(2)
            // Only dim text: anything the user typed draws in plain colors.
            val m = dim.matchEntire(rest) ?: return null
            val text = m.groupValues[1].trim(' ', '\t', ' ')
            return text.ifEmpty { null }
        }
        return null
    }
}

/** An agent the phone can start in a new tab; the raw value is its command. */
enum class AgentKind(val raw: String) {
    Claude("claude"), Codex("codex"), Pi("pi"),
    /** oh-my-pi: pi's fork, whose sessions are pi's, so it opens as a chat. */
    Omp("omp"),
    /** Sourcegraph's Amp: shown as its terminal, Alma reads no transcript of it. */
    Amp("amp"),
    /** OpenCode: shown as its terminal, Alma reads no transcript of it. */
    OpenCode("opencode"),
    /** Cognition's Devin CLI: shown as its terminal, Alma reads no transcript of it. */
    Devin("devin"),
    /** Nous Research's Hermes: shown as its terminal, Alma reads no transcript of it. */
    Hermes("hermes"),
    /** Antigravity's CLI: its chat is read from the transcript of the
     *  conversation the computer finds by the lock agy holds. */
    Agy("agy"),
    /** xAI's Grok Build (its command is grok): its chat is read from its
     *  chat_history.jsonl on the computer. */
    Grok("grok"),
    /** Tencent's CodeBuddy Code: its chat is read from its session file on
     *  the computer. */
    CodeBuddy("codebuddy");

    val id: String get() = raw

    val title: String
        get() = when (this) {
            Claude -> "Claude Code"
            Codex -> "Codex"
            Pi -> "pi"
            Omp -> "omp"
            Amp -> "Amp"
            OpenCode -> "OpenCode"
            Devin -> "Devin"
            Hermes -> "Hermes"
            Agy -> "Antigravity"
            Grok -> "Grok Build"
            CodeBuddy -> "CodeBuddy Code"
        }

    /** Whether Alma shows this agent as a chat with a composer rather than a terminal only. */
    val hasChat: Boolean
        get() = when (this) {
            Claude, Codex, Pi, Omp, Agy, OpenCode, Grok, CodeBuddy -> true
            Amp, Devin, Hermes -> false
        }

    /** The agent's short name in a sentence ("Starting Claude…", "Message Claude"). */
    val shortName: String
        get() = when (this) {
            Claude -> "Claude"
            Codex -> "Codex"
            Pi -> "pi"
            Omp -> "omp"
            Amp -> "Amp"
            OpenCode -> "OpenCode"
            Devin -> "Devin"
            Hermes -> "Hermes"
            Agy -> "Antigravity"
            Grok -> "Grok"
            CodeBuddy -> "CodeBuddy"
        }

    /** The agent's monochrome mark (an SF-style symbol name AgentGlyph draws). */
    val image: String
        get() = when (this) {
            Claude -> "AgentClaude"
            Codex -> "AgentCodex"
            Pi, Omp -> "AgentPi"
            Amp -> "AgentAmp"
            OpenCode -> "AgentOpenCode"
            Devin -> "AgentDevin"
            Hermes -> "AgentHermes"
            Agy -> "AgentAgy"
            Grok -> "AgentGrok"
            CodeBuddy -> "AgentCodeBuddy"
        }

    /** The template mark, tinted by whoever draws it. */
    val drawable: Int
        get() = when (this) {
            Claude -> me.yetone.alma.R.drawable.agent_claude
            Codex -> me.yetone.alma.R.drawable.agent_codex
            Pi, Omp -> me.yetone.alma.R.drawable.agent_pi
            Amp -> me.yetone.alma.R.drawable.agent_amp
            OpenCode -> me.yetone.alma.R.drawable.agent_opencode
            Devin -> me.yetone.alma.R.drawable.agent_devin
            Hermes -> me.yetone.alma.R.drawable.agent_hermes
            Agy -> me.yetone.alma.R.drawable.agent_agy
            Grok -> me.yetone.alma.R.drawable.agent_grok
            CodeBuddy -> me.yetone.alma.R.drawable.agent_codebuddy
        }

    /** The agent's mark in its own colours, padded to an SF Symbol's size,
     *  for menus and pickers: there a template image takes the accent tint
     *  and fills the whole slot. */
    val menuDrawable: Int
        get() = when (this) {
            Claude -> me.yetone.alma.R.drawable.agent_claude_menu
            Codex -> me.yetone.alma.R.drawable.agent_codex_menu
            Pi, Omp -> me.yetone.alma.R.drawable.agent_pi_menu
            Amp -> me.yetone.alma.R.drawable.agent_amp_menu
            OpenCode -> me.yetone.alma.R.drawable.agent_opencode_menu
            Devin -> me.yetone.alma.R.drawable.agent_devin_menu
            Agy -> me.yetone.alma.R.drawable.agent_agy_menu
            // One ink, so they take the menu's text colour (AgentMenuMark).
            Hermes -> me.yetone.alma.R.drawable.agent_hermes
            Grok -> me.yetone.alma.R.drawable.agent_grok
            CodeBuddy -> me.yetone.alma.R.drawable.agent_codebuddy
        }

    companion object {
        fun of(raw: String?): AgentKind? = entries.firstOrNull { it.raw == raw }
    }
}

/** How the home page lists chats and spaces. */
enum class AgentSort(val raw: String) {
    /** The order on the Mac. */
    Herdr("herdr"),
    /** What needs the user first. */
    Status("status"),
    Name("name");

    val id: String get() = raw

    val title: String
        get() = when (this) {
            Herdr -> "As on Computer"
            Status -> "Needs You First"
            Name -> "Name"
        }

    val icon: String
        get() = when (this) {
            Herdr -> "desktopcomputer"
            Status -> "exclamationmark.bubble"
            Name -> "textformat"
        }

    companion object {
        fun of(raw: String?): AgentSort = entries.firstOrNull { it.raw == raw } ?: Herdr
    }
}

private val GENERIC_LABEL = Regex("(?i)^(\\d+|tab \\d+)$")

private val PASTE_PLACEHOLDER = Regex("""(?i)^(?:</?\\?pasted[_ -]?content\b[^>]*>?|\[pasted text #[0-9]+(?: \+[0-9]+ lines?)?\])$""")

/** A title that only stands in for pasted text: the `<pasted_content id="…">`
 *  tag a long task sent with `alma herdr new` came wrapped in (a server that
 *  named the turn after it sent `<pasted content id="bb30"`), or Claude Code's
 *  `[Pasted text #1 +20 lines]`. It says nothing about the conversation, so
 *  it counts as no title at all. */
fun isPastePlaceholder(title: String): Boolean = PASTE_PLACEHOLDER.matches(title.trim())
private val GENERIC_TITLE = Regex("(?i)^(lead mode is (on|off) for this conversation.*|<?lead-report>.*|claude( code)?|codex|pi|omp|agy|antigravity|opencode|amp|devin|hermes|codebuddy( code)?|π( - .*)?|zsh|bash|fish|sh|pwsh|powershell|cmd|~.*|/.*|[a-z]:\\\\.*|.*\\.exe( .*)?)$")

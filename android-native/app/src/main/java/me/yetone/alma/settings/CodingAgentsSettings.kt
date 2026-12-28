// The computer's coding agents: which are installed, their versions, and
// installing or updating them from the phone (Discord: jjb). The computer
// looks the versions up and runs each CLI's own update command
// (GET /api/herdr/agents/versions, POST …/update), as desktop's Settings →
// General does. Port of Settings/CodingAgentsSettings.swift.

package me.yetone.alma.settings

import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AgentGlyph
import me.yetone.alma.agents.AgentKind
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue

/** One agent as the computer lists it. */
internal data class CodingAgent(
    val kind: String,
    val name: String,
    val installed: Boolean,
    val installable: Boolean,
    val version: String,
    val latest: String,
    /** Whether [latest] is newer than [version]. */
    val update: Boolean,
    /** "", "queued", "installing", "updating" or "failed". */
    val phase: String,
    /** A download's part done, 0…1. */
    val progress: Double?,
    val error: String,
    val code: String,
) {
    val busy get() = phase == "queued" || phase == "installing" || phase == "updating"
    val failed get() = phase == "failed"

    /** What it runs, and what it can be updated to. */
    val versionText: String
        get() = if (update && version.isNotEmpty() && latest.isNotEmpty()) "$version → $latest" else version

    /** Why it failed and what to do about it, in desktop's words. */
    val failure: Pair<String, String>
        get() = when (code) {
            "network" -> "Couldn't reach the download server" to "Check the computer's internet connection or proxy, then try again."
            "region" -> "$name isn't available in your region" to "Its download was refused where the computer is."
            "checksum" -> "The download was damaged" to "This usually passes. Try again."
            "disk" -> "Not enough disk space" to "Free up some space on the computer, then try again."
            "permission" -> "Alma couldn't write the files" to "A folder on the computer isn't writable."
            "timeout" -> "It took too long" to "The connection may be slow. Try again."
            "unsupported" -> "This computer isn't supported yet" to ""
            "needs" -> "Something the installer needs is missing" to error
            else -> "Something went wrong" to error
        }

    companion object {
        fun from(j: JsonValue): CodingAgent? {
            val kind = j["kind"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return CodingAgent(
                kind = kind,
                name = AgentKind.of(kind)?.title ?: j["name"]?.string ?: kind,
                installed = j["installed"]?.bool ?: false,
                installable = j["installable"]?.bool ?: false,
                version = j["version"]?.string.orEmpty(),
                latest = j["latest"]?.string.orEmpty(),
                update = j["update"]?.bool ?: false,
                phase = j["phase"]?.string.orEmpty(),
                progress = j["progress"]?.double,
                error = j["error"]?.string.orEmpty(),
                code = j["code"]?.string.orEmpty(),
            )
        }

        /** The ones to list, in the order of the app's agent menus. */
        fun sorted(list: List<CodingAgent>): List<CodingAgent> {
            val order = AgentKind.entries.withIndex().associate { (i, k) -> k.raw to i }
            return list.filter { it.installed || it.installable || it.busy || it.failed }
                .sortedWith(compareBy({ order[it.kind] ?: Int.MAX_VALUE }, { it.kind }))
        }
    }
}

/** The computer's coding agents. */
internal suspend fun AlmaApi.codingAgents(): List<CodingAgent> =
    codingAgents(check(backend.get("/api/herdr/agents/versions")))

/** Updates [kinds], or installs the ones that aren't there. Answers at once
 *  with the list as it starts. */
internal suspend fun AlmaApi.updateCodingAgents(kinds: List<String>): List<CodingAgent> =
    codingAgents(check(backend.post("/api/herdr/agents/update", JsonValue.wrap(mapOf("kinds" to kinds)))))

private fun codingAgents(r: HttpResponse): List<CodingAgent> =
    CodingAgent.sorted(r.json?.get("agents")?.array.orEmpty().mapNotNull(CodingAgent::from))

/** The page's list, asked for again while something is under way. */
@Stable
internal class CodingAgentsStore {
    /** Null until the computer has said. */
    var agents by mutableStateOf<List<CodingAgent>?>(null)
        private set
    /** Its Alma is from before this page. */
    var old by mutableStateOf(false)
        private set
    var failure by mutableStateOf<String?>(null)
        private set
    /** Counts the questions; an answer to one asked before the last update
     *  was sent is out of date. */
    private var asked = 0
    private var floor = 0

    val busy get() = agents.orEmpty().any { it.busy }
    val outdated get() = agents.orEmpty().filter { it.installed && it.update && !it.busy }

    suspend fun load(api: AlmaApi?) {
        api ?: return
        val n = ++asked
        try {
            take(api.codingAgents(), n)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            fail(e)
        }
    }

    suspend fun update(kinds: List<String>, api: AlmaApi?) {
        if (api == null || kinds.isEmpty()) return
        // Seen at once: the answer comes a moment later.
        val before = agents
        agents = before?.map { if (it.kind in kinds && !it.busy) it.copy(phase = "queued", error = "", code = "") else it }
        val n = ++asked
        floor = n
        try {
            take(api.updateCodingAgents(kinds), n)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Throwable) {
            if (n == floor) agents = before
            fail(e)
        }
    }

    /** Asks again while something is under way, until the page is left. */
    suspend fun follow(every: Long = 1500, api: () -> AlmaApi?) {
        while (currentCoroutineContext().isActive) {
            delay(every)
            if (busy) load(api())
        }
    }

    private fun take(list: List<CodingAgent>, n: Int) {
        if (n < floor) return
        agents = list
        failure = null
    }

    private fun fail(e: Throwable) {
        // An Alma from before this page, or a server with no agents of its own.
        if (e is ApiError && (e.status == 404 || e.status == 400)) old = true
        else failure = ErrorText.of(e, "Failed")
    }
}

/** Settings → Coding Agents. */
@Composable
internal fun CodingAgentsSettings(app: AppModel, store: CodingAgentsStore = remember { CodingAgentsStore() }) {
    LaunchedEffect(Unit) {
        store.load(app.api)
        store.follow { app.api }
    }
    fun update(kinds: List<String>) {
        Haptics.selection()
        app.scope.launch { store.update(kinds, app.api) }
    }
    SettingsPageScaffold(
        "Coding Agents",
        trailing = {
            val outdated = store.outdated
            if (outdated.size > 1) NavTextButton("Update All") { update(outdated.map { it.kind }) }
        },
    ) {
        val list = store.agents
        when {
            store.old -> IosSection {
                IosRow(separator = false) { T("Update Alma on your computer to do this from here.", IosFont.body, Sys.secondaryLabel) }
            }
            list != null -> {
                val (there, others) = list.partition { it.installed }
                if (there.isNotEmpty()) IosSection {
                    there.forEachIndexed { i, a -> CodingAgentRow(a, separator = i < there.size - 1) { update(listOf(a.kind)) } }
                }
                if (others.isNotEmpty()) IosSection(header = "Not Installed") {
                    others.forEachIndexed { i, a -> CodingAgentRow(a, separator = i < others.size - 1) { update(listOf(a.kind)) } }
                }
            }
            store.failure == null -> Box(Modifier.fillMaxWidth().padding(24.dp), contentAlignment = Alignment.Center) { Spinner() }
        }
        store.failure?.let { f ->
            IosSection {
                IosRow(separator = list == null) { T(f, IosFont.body, Theme.Text.destructive) }
                if (list == null) IosRow(onClick = { app.scope.launch { store.load(app.api) } }, separator = false) {
                    T("Try Again", IosFont.body, Theme.accent, maxLines = 1)
                }
            }
        }
    }
}

@Composable
private fun CodingAgentRow(a: CodingAgent, separator: Boolean, act: () -> Unit) {
    IosRow(Modifier.testTag("agents.${a.kind}"), separator = separator) {
        AgentGlyph(a.kind, tint = if (a.installed) Theme.Text.primary else Theme.Text.secondary, size = 20.dp)
        Spacer(Modifier.width(SettingsGrid.rowGapX))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            T(a.name, IosFont.body, Theme.Text.primary, maxLines = 1)
            if (a.failed) {
                val (title, hint) = a.failure
                T(title, IosFont.footnote, Theme.Text.destructive)
                if (hint.isNotEmpty()) T(hint, IosFont.footnote, Sys.secondaryLabel, maxLines = 4)
            } else if (a.versionText.isNotEmpty()) {
                T(a.versionText, IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
            }
        }
        Spacer(Modifier.width(SettingsGrid.accessoryGapX))
        when {
            a.busy -> {
                val p = a.progress
                T(
                    when {
                        a.phase == "queued" -> "Waiting"
                        a.phase == "installing" && p != null && p > 0 && p < 1 -> "${(p * 100).toInt()}%"
                        a.phase == "installing" -> "Installing"
                        else -> "Updating"
                    },
                    IosFont.footnote, Sys.secondaryLabel, maxLines = 1,
                )
                if (a.phase != "queued") {
                    Spacer(Modifier.width(SettingsGrid.inlineGapX))
                    Spinner(SpinnerSize.small)
                }
            }
            a.failed -> BorderedButton("Try Again", tint = Theme.Text.primary, fill = 0.08f, onClick = act)
            !a.installed -> BorderedButton("Install", tint = Theme.Text.primary, fill = 0.08f, onClick = act)
            a.update -> BorderedButton("Update", tint = Theme.Text.primary, fill = 0.08f, onClick = act)
        }
    }
}

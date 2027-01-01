// ALMA_DEV_SCREEN=herdr: the agents list with no computer, for screenshot
// runs (iOS's DevHerdrSurface). ALMA_DEV_HERDR_PEERS=Studio,Old iMac! adds
// more paired computers beside the one on screen, with herdr's same ids
// (t1, p1, w1…) over other work; one ending in "!" doesn't answer, its last
// state kept. ALMA_DEV_HERDR_GROUP=1 lists by workspace;
// ALMA_DEV_HERDR_COMPUTER=<pairing id> filters to one computer;
// ALMA_DEV_HERDR_STYLE=title|chips|cards|deck|tree picks the workspace style.
// ALMA_DEV_HERDR_AGYCRON=1 adds an idle agy chat with a cron job waiting
// (its loop mark). ALMA_DEV_HERDR_SPLIT=1 shows the app's own home (on a
// tablet the split view, ALMA_DEV_PANE opening a page beside the list).
// ALMA_DEV_HERDR_OPEN=<pane> opens that agent's page; with
// ALMA_DEV_HERDR_RAIL=1, p3's chat is a long one for the turn rail.
// ALMA_DEV_HERDR_NEWWS=1|dirs|browse opens New Workspace (dirs: with its
// more folders shown); ALMA_DEV_HERDR_FOLDERS=<workspace id> its Folders sheet.
// ALMA_DEV_HERDR_PENDING=<n>: a new tab's Creating worktree page, the
// computer's first n steps told (all six: 6), still at it.
// ALMA_DEV_HERDR_PICK=menu|sheet: an open Claude chat's brain menu (model
// and level) or model sheet, open.
// ALMA_DEV_HERDR_ICONS=1: a logo was found in alma's folder (w1); the other
// workspaces wear their letter.
// ALMA_DEV_HERDR_DONE=<tab>[,…]: those chats are marked Done, the first one
// last; =none: the computer is too old to keep any (404).
// ALMA_DEV_HERDR_LAUNCH=<agent>[:menu|:sheet]: a new chat's page for that
// agent with its brain menu by + (a fixture's models), the menu or the
// model sheet open.
// ALMA_DEV_HERDR_SCHEDSEND=1|sheet: p3 has a send scheduled for 15:00 (its
// strip over the composer); sheet opens its Schedule a Send sheet too.

package me.yetone.alma.agents

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asImageBitmap
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import me.yetone.alma.app.AppModel
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.pairing.Pairing
import me.yetone.alma.pairing.PairingLink
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.JsonValue
import java.net.URI
import java.time.Instant

@Composable
fun DevHerdrSurface(app: AppModel) {
    remember {
        Defaults.set("agents.groupByWorkspace", DevFlags.env("ALMA_DEV_HERDR_GROUP") == "1")
        Defaults.set("agents.computer", DevFlags.env("ALMA_DEV_HERDR_COMPUTER") ?: "")
        Defaults.set("agents.workspaceStyle", DevFlags.env("ALMA_DEV_HERDR_STYLE") ?: WorkspaceStyle.Title.raw)
        val scope = CoroutineScope(Dispatchers.Main)
        val here = AgentsModel(DevHerdrFixture.Offline("Mac mini"), scope)
        here.devShow(DevHerdrFixture.here())
        if (DevHerdrEcho.on) DevHerdrEcho.onStatus = { here.devShow(DevHerdrFixture.here()) }
        // ALMA_DEV_HERDR_ARCHIVED=<n>: that many chats are archived.
        DevFlags.env("ALMA_DEV_HERDR_ARCHIVED")?.toIntOrNull()?.let { here.devArchived(it) }
        // Each chat's work against origin/main: uncommitted, 3 commits
        // ahead, merged, 1 ahead. ALMA_DEV_HERDR_LANDED=none: no marks.
        if (DevFlags.env("ALMA_DEV_HERDR_LANDED") != "none") {
            val states = listOf(
                HerdrLanded(HerdrLanded.State.Dirty, "fleet", "origin/main", ahead = 1, changes = 2),
                HerdrLanded(HerdrLanded.State.Ahead, "fleet-android", "origin/main", ahead = 3),
                HerdrLanded(HerdrLanded.State.Landed, "main", "origin/main"),
                HerdrLanded(HerdrLanded.State.Ahead, "settings", "origin/main", ahead = 1),
            )
            here.devLanded(here.snapshot.panes.zip(states).associate { (p, l) -> p.id to l })
        }
        // ALMA_DEV_HERDR_ALMA_LEAD=1: most of the chats work for an Alma chat, in GET /api/lead/all's words.
        if (DevFlags.env("ALMA_DEV_HERDR_ALMA_LEAD") == "1") {
            val children = here.snapshot.panes.filterIndexed { i, _ -> i % 4 != 2 }.map { JsonValue.Str("herdr:" + it.id) }
            here.devAlmaLeads(JsonValue.Arr(listOf(JsonValue.of("ref" to "alma:release", "title" to "Ship the spring release", "children" to JsonValue.Arr(children)))))
        }
        if (DevFlags.env("ALMA_DEV_HERDR_AGYCRON") == "1") {
            // Its 10:00 run is next: what GET /api/herdr/ongoing answers.
            val next = java.time.ZonedDateTime.now().plusDays(1).withHour(10).withMinute(0).withSecond(0).withNano(0).toInstant().toEpochMilli()
            val loop = JsonValue.of("prompt" to "Summarize yesterday's commits", "every" to null, "cron" to "0 10 * * *", "next" to next.toDouble(), "runs" to 3, "since" to (System.currentTimeMillis() - 3 * 86_400_000L).toDouble(), "last" to null)
            here.devGoalLoops(JsonValue.of("ongoing" to JsonValue.of("p5" to JsonValue.of("goal" to null, "loop" to loop))))
        }
        DevHerdrFixture.doneTabs?.let(here::devDone)
        if (DevFlags.env("ALMA_DEV_HERDR_ICONS") == "1") here.devIcons(mapOf("w1" to DevHerdrFixture.logo()))
        app.devUseAgents(here, asBackend = DevFlags.env("ALMA_DEV_HERDR_RAIL") == "1")
        for ((i, raw) in (DevFlags.env("ALMA_DEV_HERDR_PEERS") ?: "").split(',').filter { it.isNotBlank() }.withIndex()) {
            val offline = raw.endsWith("!")
            val name = raw.trim('!', ' ')
            val model = AgentsModel(DevHerdrFixture.Offline(name), scope)
            model.devShow(DevHerdrFixture.peer(i), live = !offline)
            val link = PairingLink(URI("https://peer$i.local"), e2e = false, code = "")
            app.devUsePeer(Pairing("dev-peer-$i", link, Instant.now(), name), model, online = !offline)
        }
        true
    }
    androidx.compose.runtime.CompositionLocalProvider(me.yetone.alma.app.LocalApp provides app) {
        val open = DevFlags.env("ALMA_DEV_HERDR_OPEN")
        val pending = DevFlags.env("ALMA_DEV_HERDR_PENDING")?.toIntOrNull()?.let { n ->
            remember {
                val t = PendingTabs.begin("alma", "origin/main", null) { _, _, onStep ->
                    listOf(
                        "repo" to "alma", "fetch" to "origin", "base" to "origin/main",
                        "dir" to "~/alma/worktrees/alma/brave-otter", "branch" to "brave-otter", "open" to "brave-otter",
                    ).take(n).forEach { (step, detail) ->
                        kotlinx.coroutines.delay(500)
                        onStep(WorktreeStep(step, detail))
                    }
                    kotlinx.coroutines.awaitCancellation()
                }
                t.run(app.scope)
                t
            }
        }
        // ALMA_DEV_HERDR_STARTING=<n>[:fail]: a new worktree chat whose first
        // message went, its first n steps reported (and the last failing),
        // for shots of the card under it.
        val starting = DevFlags.env("ALMA_DEV_HERDR_STARTING")?.let { raw ->
            val n = raw.substringBefore(':').toIntOrNull() ?: return@let null
            val fail = raw.endsWith(":fail")
            remember {
                val t = PendingTabs.begin("alma", "main", null, agentName = "Claude", lazy = true, agent = AgentKind.Claude) { _, _, onStep ->
                    listOf(
                        Triple("repo", "alma", 300L), Triple("fetch", "origin", 1200L), Triple("base", "main", 300L),
                        Triple("dir", "~/dev/wt/alma-claude-3f2a", 350L), Triple("branch", "claude/3f2a", 400L),
                        Triple("open", "", 400L), Triple("agent", "Claude", 500L), Triple("send", "", 500L),
                    ).take(n).forEach { (step, detail, wait) ->
                        onStep(WorktreeStep(step, detail))
                        kotlinx.coroutines.delay(wait)
                    }
                    if (fail) error("fatal: a branch named 'claude/3f2a' already exists")
                    kotlinx.coroutines.awaitCancellation()
                }
                t.submit(app.scope, "Fix the flaky login test")
                t
            }
        }
        val launchPage = DevFlags.env("ALMA_DEV_HERDR_LAUNCH")?.let { raw ->
            remember {
                val kind = AgentKind.entries.firstOrNull { it.raw == raw.substringBefore(':') } ?: AgentKind.Claude
                val launch = AgentLaunchChoice(kind) { null }
                launch.devOpen = raw.substringAfter(':', "").ifEmpty { null }
                launch.devSet(DevHerdrFixture.launchCatalog(kind))
                PendingTabs.begin("alma", "origin/main", null, agentName = kind.shortName, lazy = true, worktree = false, agent = kind, launch = launch) { _, _, _ ->
                    kotlinx.coroutines.awaitCancellation()
                }
            }
        }
        Box(Modifier.fillMaxSize()) {
            // ALMA_DEV_HERDR_SIDE=1: as over a phone's chats, with the switch.
            val side: ((me.yetone.alma.threads.SidebarSide) -> Unit)? = if (DevFlags.env("ALMA_DEV_HERDR_SIDE") == "1") ({}) else null
            androidx.compose.runtime.CompositionLocalProvider(me.yetone.alma.threads.LocalSidePick provides side) {
                if (DevFlags.env("ALMA_DEV_HERDR_SPLIT") == "1") me.yetone.alma.threads.ThreadsView(app)
                else if (starting != null) AgentPendingTabView(starting.route)
                else if (launchPage != null) AgentPendingTabView(launchPage.route)
                else if (pending != null) AgentPendingTabView(pending.route)
                else if (open != null) AgentRoute.Page(app, AgentRoute.PANE_PREFIX + open) else AgentsHomeView()
            }
        }
    }
}

internal object DevHerdrFixture {
    /** A project's logo, as the computer's Alma finds one in its folder. */
    fun logo(): androidx.compose.ui.graphics.ImageBitmap {
        val bmp = android.graphics.Bitmap.createBitmap(64, 64, android.graphics.Bitmap.Config.ARGB_8888)
        bmp.eraseColor(0xff2973db.toInt())
        android.graphics.Canvas(bmp).drawCircle(32f, 32f, 16f, android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply { color = android.graphics.Color.WHITE })
        return bmp.asImageBitmap()
    }

    /** What a computer answers for GET /api/herdr/models?agent=: Claude's
     *  short list, or pi's long one grouped by provider. */
    fun launchCatalog(kind: AgentKind): AgentLaunchCatalog = AgentLaunchCatalog.decode(launchJson(kind))!!

    fun launchJson(kind: AgentKind): JsonValue {
        return if (kind == AgentKind.Pi || kind == AgentKind.Omp) {
            val providers = listOf(
                "anthropic" to listOf("claude-opus-4-5" to "Claude Opus 4.5", "claude-sonnet-4-5" to "Claude Sonnet 4.5", "claude-haiku-4-5" to "Claude Haiku 4.5"),
                "openai" to listOf("gpt-5.1" to "GPT-5.1", "gpt-5.1-codex" to "GPT-5.1 Codex", "gpt-5-mini" to "GPT-5 mini", "o4-mini" to "o4-mini"),
                "google" to listOf("gemini-3-pro-preview" to "Gemini 3 Pro", "gemini-2.5-flash" to "Gemini 2.5 Flash"),
                "openrouter" to listOf("deepseek/deepseek-v3.2" to "DeepSeek V3.2", "moonshotai/kimi-k2" to "Kimi K2", "qwen/qwen3-coder" to "Qwen3 Coder", "z-ai/glm-4.6" to "GLM 4.6"),
            )
            val models = providers.flatMap { (group, ms) ->
                ms.map { (id, label) ->
                    val m = mutableListOf<Pair<String, Any?>>("id" to "$group/$id", "label" to label, "group" to group)
                    if (id == "gpt-5-mini") m += "efforts" to emptyList<String>()
                    JsonValue.of(*m.toTypedArray())
                }
            }
            JsonValue.of(
                "models" to models,
                "efforts" to listOf("off", "minimal", "low", "medium", "high", "xhigh"),
                "launch" to JsonValue.of("model" to listOf("--model", "{model}"), "effort" to listOf("--thinking", "{effort}")),
            )
        } else {
            JsonValue.of(
                "models" to listOf(
                    JsonValue.of("id" to "opus", "label" to "Opus", "description" to "The most capable model, for complex work"),
                    JsonValue.of("id" to "sonnet", "label" to "Sonnet", "description" to "Fast and capable, for everyday work"),
                    JsonValue.of("id" to "haiku", "label" to "Haiku", "description" to "The fastest, for quick answers", "efforts" to listOf("low", "medium", "high")),
                ),
                "efforts" to listOf("low", "medium", "high", "xhigh", "max"),
                "launch" to JsonValue.of("model" to listOf("--model", "{model}"), "effort" to listOf("--effort", "{effort}")),
                // What Claude's config starts on, for Default's name.
                "current" to JsonValue.of("model" to "opus", "effort" to "xhigh"),
            )
        }
    }

    /** A computer that never answers: the list shows what it was given. */
    /** The chats marked Done on the stand-in computer; null: too old. */
    var doneTabs: Map<String, Instant>? = DevFlags.env("ALMA_DEV_HERDR_DONE").orEmpty().let { set ->
        if (set == "none") null else set.split(',').filter { it.isNotBlank() }.withIndex().associate { (i, t) -> t to Instant.now().minusSeconds(60L * i) }
    }

    class Offline(override val displayName: String) : Backend {
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (path == "/api/herdr/done" && doneTabs != null) {
                body?.takeIf { method == "PUT" }?.let { JsonValue.parse(it) }?.let { b ->
                    val tab = b["tab"]?.string.orEmpty()
                    val at = b["done"]?.double?.let { Instant.ofEpochMilli(it.toLong()) } ?: Instant.now().takeIf { b["done"]?.bool == true }
                    doneTabs = doneTabs.orEmpty() - tab + listOfNotNull(at?.let { tab to it })
                }
                val tabs = JsonValue.Obj(LinkedHashMap(doneTabs.orEmpty().mapValues { JsonValue.Num(it.value.toEpochMilli().toDouble()) }))
                return HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.of("tabs" to tabs).encoded())
            }
            if (path.startsWith("/api/herdr/chat") && path.contains("pane=p3") && DevFlags.env("ALMA_DEV_HERDR_RAIL") == "1") {
                // A Claude session the computer reads as Opus 5.5 at high.
                val settings = JsonValue.of("model" to "claude-opus-5-5", "effort" to "high", "contextTokens" to 48200)
                return HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.of("page" to (if (DevHerdrEcho.on) DevHerdrEcho.page(railChat()["items"]?.array.orEmpty()) else railChat()), "session_id" to "dev-rail", "settings" to settings).encoded())
            }
            // The running chat's brain menu: Claude's list, as the computer answers it.
            if (path.startsWith("/api/herdr/models") && DevFlags.env("ALMA_DEV_HERDR_RAIL") == "1") {
                return HttpResponse(200, mapOf("content-type" to "application/json"), launchJson(AgentKind.Claude).encoded())
            }
            // ALMA_DEV_HERDR_RECAP=1 (with the rail's chat): a recap Alma wrote
            // of it, after its last answer.
            if (path.startsWith("/api/herdr/recap") && DevFlags.env("ALMA_DEV_HERDR_RAIL") == "1" && DevFlags.env("ALMA_DEV_HERDR_RECAP") == "1") {
                return HttpResponse(200, mapOf("content-type" to "application/json"), recapAnswer().encoded())
            }
            if (path == "/api/herdr/rpc" && DevHerdrEcho.on) {
                val call = body?.let { JsonValue.parse(it) }
                val params = call?.get("params")
                if (call?.get("method")?.string == "agent.prompt" && params?.get("target")?.string == DevHerdrEcho.PANE) {
                    val text = params["text"]?.string.orEmpty()
                    DevHerdrEcho.fails(text)?.let { after ->
                        kotlinx.coroutines.delay(after)
                        return HttpResponse(200, mapOf("content-type" to "application/json"),
                            JsonValue.of("error" to JsonValue.of("message" to "No such pane", "code" to "gone")).encoded())
                    }
                    kotlinx.coroutines.delay(120)
                    DevHerdrEcho.sent(text)
                    return HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.of("result" to JsonValue.of("ok" to true)).encoded())
                }
            }
            if (path == "/api/herdr/queue/take" && DevHerdrEcho.on) {
                return HttpResponse(200, mapOf("content-type" to "application/json"), DevHerdrEcho.take().encoded())
            }
            // A pane's terminal, in the colours a program prints.
            if (path == "/api/herdr/rpc" && body?.decodeToString()?.contains("pane.read") == true) {
                return HttpResponse(200, mapOf("content-type" to "application/json"),
                    JsonValue.of("result" to JsonValue.of("read" to JsonValue.of("text" to colorScreen()))).encoded())
            }
            if (path.startsWith("/api/legion/op") && path.contains("p3") && DevFlags.env("ALMA_DEV_LEGION") != null) {
                return HttpResponse(200, mapOf("content-type" to "application/json"), me.yetone.alma.legion.DevLegion.json.toByteArray())
            }
            throw RelayError.NotConnected()
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw RelayError.NotConnected()
        override suspend fun socket(path: String): BackendSocket =
            if (DevHerdrEcho.on && path.startsWith("/ws/herdr/chat") && path.contains("pane=${DevHerdrEcho.PANE}")) DevHerdrEcho.open()
            else throw RelayError.NotConnected()
        override suspend fun shutdown() {}
    }

    /** The 16 colours, then a few lines as a shell prints them. */
    private fun colorScreen(): String {
        val e = "\u001b["
        val names = listOf("black", "red", "green", "yellow", "blue", "magenta", "cyan", "white")
        return buildString {
            names.forEachIndexed { i, n ->
                append("${e}3${i}m${n.padEnd(9)}${e}0m${e}9${i}m${n.padEnd(9)}${e}0m${e}4${i}m   ${e}10${i}m   ${e}0m\n")
            }
            append("\n${e}1;32m~/alma${e}0m ${e}34mmain${e}0m ❯ git status\nChanges not staged for commit:\n")
            append("  ${e}31mmodified:   app/Main.kt${e}0m\n  ${e}2muse git add to stage${e}0m\n${e}7m inverse ${e}0m plain ${e}4munderlined${e}0m\n")
        }
    }

    fun recapAnswer(): JsonValue = JsonValue.of(
        "session_id" to "dev-rail",
        "made" to true,
        "recaps" to JsonValue.Arr(listOf(
            JsonValue.of(
                "id" to "rc1", "time" to Instant.now().minusSeconds(60).toString(), "after" to "r11a",
                "ask" to "Find out why the git hook burns CPU while idle; later, fix the flaky watcher test too",
                "text" to "Cutting the hook's idle CPU from 10–20% toward 5%. The daemon now polls less and caches git status between polls; the flaky watcher test is fixed and pushed. Next: profile the fsevents watcher again, since Activity Monitor still shows spikes.",
            ),
        )),
    )

    /** A long chat: twelve messages sent, each answered after a few steps. */
    fun railChat(): JsonValue {
        val asks = listOf(
            "Can you improve the performance of the hook generally? Right now when we are working the CPU sits at 10% to 20%. Can you lower that to 5% or less, with everything working as it is now?",
            "Commit",
            "feels still at 10% from activity monitor",
            "Is the new hook running now?",
            "Profile it with sample for 8 seconds",
            "What about the fsevents watcher?",
            "Cache the git status between polls",
            "Run the whole test suite",
            "Fix the flaky watcher test",
            "Push it",
            "Did you leave the handoff WIP alone?",
            "still sometimes high… can you push more",
        )
        val now = Instant.now()
        fun iso(ago: Long) = now.minusSeconds(ago).toString()
        val items = mutableListOf<JsonValue>()
        for ((i, ask) in asks.withIndex()) {
            val t = 3600L - i * 280L
            items += JsonValue.of("id" to "r${i}u", "kind" to "user", "time" to iso(t), "text" to ask)
            items += JsonValue.of("id" to "r${i}t", "kind" to "thinking", "time" to iso(t - 20), "text" to "Looking at where the time goes.")
            items += JsonValue.of(
                "id" to "r${i}b", "kind" to "tool", "time" to iso(t - 30),
                "tool" to JsonValue.of(
                    "id" to "r${i}k", "name" to "Bash", "done" to true,
                    "input" to JsonValue.of("command" to "rg -n \"poll\" internal/gateway"),
                    "result" to "internal/gateway/watch.go:88: poll",
                ),
            )
            items += JsonValue.of("id" to "r${i}a", "kind" to "assistant", "time" to iso(t - 60), "text" to "Done with step ${i + 1}. The daemon now polls less and caches what it read, so an idle pane costs next to nothing; the rest of the work is unchanged.")
        }
        return JsonValue.of("start" to 0, "end" to 4000, "items" to items)
    }

    private class Chat(val ws: String, val agent: String, val status: String, val title: String, val kind: String? = null, val asleep: Boolean = false)

    private fun snapshot(spaces: List<Pair<String, String>>, chats: List<Chat>, minutesFrom: Int, session: String): HerdrSnapshot {
        val now = System.currentTimeMillis()
        val tabs = mutableListOf<JsonValue>()
        val panes = mutableListOf<JsonValue>()
        for ((n, c) in chats.withIndex()) {
            val id = "${n + 1}"
            val folder = spaces.firstOrNull { it.first == c.ws }?.second ?: "work"
            tabs += JsonValue.of("tab_id" to "t$id", "workspace_id" to c.ws, "number" to n + 1, "label" to c.title, "agent_status" to c.status)
            val pane = mutableListOf<Pair<String, Any?>>(
                "pane_id" to "p$id", "tab_id" to "t$id", "workspace_id" to c.ws, "agent" to c.agent,
                "agent_status" to (DevHerdrEcho.status?.takeIf { DevHerdrEcho.on && session == "here" && "p$id" == DevHerdrEcho.PANE } ?: c.status), "cwd" to "/Users/me/$folder", "turn_title" to c.title,
                "agent_session" to JsonValue.of("agent" to c.agent, "kind" to "id", "value" to "$session-p$id"),
                "last_active" to (now - (n * 7 + 3 + minutesFrom) * 60_000L).toDouble(),
            )
            if (c.kind != null) pane += "blocked_kind" to c.kind
            if (c.asleep) pane += "sleeping" to true
            if (session == "here" && id == "3" && DevFlags.env("ALMA_DEV_HERDR_SCHEDSEND") != null) {
                val at = java.time.ZonedDateTime.now().withHour(15).withMinute(0).withSecond(0).withNano(0)
                    .let { if (it.toInstant().toEpochMilli() < now) it.plusDays(1) else it }.toInstant().toEpochMilli()
                pane += "scheduled_send" to JsonValue.of("text" to "Continue where you left off and run the tests", "at" to at.toDouble(), "created_at" to now.toDouble())
            }
            panes += JsonValue.of(*pane.toTypedArray())
        }
        return HerdrSnapshot.from(
            JsonValue.of(
                "version" to "0.9.0",
                "workspaces" to spaces.map { (id, label) ->
                    val ws = mutableListOf<Pair<String, Any?>>("workspace_id" to id, "label" to label, "tab_count" to chats.count { it.ws == id })
                    // The first space spans more folders (Folders…).
                    if (session == "here" && id == "w1") ws += "extra_dirs" to listOf("~/projects/alma-web", "/Users/me/shared/design-tokens")
                    // …and is a git repository whose new chats get a worktree (Worktree…).
                    if (session == "here" && id == "w1") {
                        ws += "git_repo" to true
                        ws += "worktree_setting" to JsonValue.of("on" to true, "base" to "main")
                    }
                    JsonValue.of(*ws.toTypedArray())
                },
                "tabs" to tabs,
                "panes" to panes,
            ),
        )
    }

    /** The computer on screen. */
    fun here(): HerdrSnapshot {
        // ALMA_DEV_HERDR_SPACES=1: a computer with many workspaces, for the
        // workspace styles (chips, cards, deck), as on iOS; =deep has them in
        // folders in folders, for the Tree style.
        val many = if (DevFlags.env("ALMA_DEV_HERDR_SPACES") in listOf("1", "deep"))
            listOf("nextai-translator", "x-rewind", "x-hands", "naive-ai", "glean", "airpods", "cumora")
                .zip(if (DevFlags.env("ALMA_DEV_HERDR_SPACES") == "deep") listOf("lab/", "lab/x/", "lab/x/", "work/", "work/", "", "work/airpods/") else List(7) { "" })
                .mapIndexed { i, (n, over) -> "w${i + 3}" to over + n }
        else emptyList()
        return snapshot(
            listOf("w1" to "alma", "w2" to "magpie") + many,
            listOf(
                Chat("w1", "claude", "blocked", "Ship the multi-computer list", "approve"),
                Chat("w1", "codex", "working", "Port the fleet to Android"),
                Chat("w2", "claude", "done", "Relay reconnect metrics"),
                Chat("w2", "claude", "idle", "Tidy the settings page", asleep = true),
            ) + (if (DevFlags.env("ALMA_DEV_HERDR_AGYCRON") == "1") listOf(Chat("w1", "agy", "idle", "Daily commit digest")) else emptyList()) +
                many.map { (id, n) -> Chat(id, "claude", "idle", "Look around $n") },
            minutesFrom = 0, session = "here",
        )
    }

    /** Another paired computer: herdr's own ids, the same as the first's. */
    fun peer(i: Int): HerdrSnapshot = when (i % 2) {
        0 -> snapshot(
            listOf("w1" to "ml-lab", "w2" to "infra"),
            listOf(
                Chat("w1", "codex", "blocked", "Train the reranker on the new set", "approve"),
                Chat("w1", "claude", "working", "Profile the eval loop"),
                Chat("w2", "claude", "done", "Rotate the TLS certificates"),
            ),
            minutesFrom = i * 40, session = "s$i",
        )
        else -> snapshot(
            listOf("w1" to "photos"),
            listOf(
                Chat("w1", "claude", "done", "Dedupe the 2019 library"),
                Chat("w1", "codex", "idle", "Tag the trip albums", asleep = true),
            ),
            minutesFrom = i * 40, session = "s$i",
        )
    }
}

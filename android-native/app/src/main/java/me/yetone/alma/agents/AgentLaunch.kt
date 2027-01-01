// The model and thinking level a new herdr agent is started on, picked on
// its new chat's page before the first message (AgentLaunchPicker.kt).
// GET /api/herdr/models?agent= lists the models the agent can run on and,
// from a computer that can start it on a pick, the flags that do it
// (electron/herdr/agent-models.ts, server-go/internal/herdr/agent_models.go):
//
//   { "models": [{ "id", "label"?, "group"?, "description"?, "efforts"?, "defaultEffort"? }],
//     "efforts": ["low", …], "launch"?: { "model"?: ["--model", "{model}"], "effort"?: [...] },
//     "current"?: { "model"?, "effort"? }, "switch"?: true }
//
// No `launch` (an older computer, or an agent that can't be started on
// one): no pickers. The flags go after any of the computer's own
// in agent.start's `args`; "Default" passes none. `current` is what the
// agent starts on with no flags, from its own config, so Default can say
// what it is ("Default · Opus"); an older computer doesn't send it.
//
// A running chat uses the same list and brain menu (AgentSessionPick):
// there a pick sends `/model` or `/effort` instead. `switch`: the computer
// changes a running OpenCode 2 session's model when it is sent one.

package me.yetone.alma.agents

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import me.yetone.alma.support.DefaultsKeyValue
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.KeyValue
import me.yetone.alma.support.L10n

/** A model the agent can be started on. */
data class AgentModelOption(
    val id: String,
    val label: String? = null,
    /** Its provider, for pi and omp's long lists. */
    val group: String? = null,
    val description: String? = null,
    /** Its own thinking levels, least to most; empty: it doesn't think;
     *  null: the agent's. */
    val efforts: List<String>? = null,
    val defaultEffort: String? = null,
) {
    val title: String get() = label?.trim()?.takeIf { it.isNotEmpty() } ?: id

    companion object {
        fun from(j: JsonValue): AgentModelOption? {
            val id = j["id"]?.string?.trim()?.takeIf { it.isNotEmpty() } ?: return null
            return AgentModelOption(
                id = id,
                label = j["label"]?.string?.takeIf { it.isNotBlank() },
                group = j["group"]?.string?.takeIf { it.isNotBlank() },
                description = j["description"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                efforts = j["efforts"]?.array?.mapNotNull { it.string?.takeIf { s -> s.isNotBlank() } },
                defaultEffort = j["defaultEffort"]?.string?.takeIf { it.isNotBlank() },
            )
        }
    }
}

/** What's picked: null is "Default", no flag. */
data class AgentLaunchPick(
    val model: String? = null,
    val effort: String? = null,
    /** The model was typed in, not picked from the list: kept even where
     *  the computer doesn't list it. */
    val custom: Boolean = false,
    /** Remembered per-agent permission mode ("ask" or "bypass"); null defers to host default. */
    val permissionMode: String? = null,
) {
    val isDefault: Boolean get() = model == null && effort == null && permissionMode == null

    fun encoded(): String = JsonValue.of(
        "model" to model,
        "effort" to effort,
        "custom" to (if (custom) true else null),
        "permissionMode" to permissionMode,
    ).text

    companion object {
        fun decode(text: String?): AgentLaunchPick? {
            val j = text?.let { JsonValue.parse(it) } ?: return null
            if (j !is JsonValue.Obj) return null
            val model = j["model"]?.string?.takeIf { it.isNotBlank() }
            val perm = j["permissionMode"]?.string?.takeIf { it == "ask" || it == "bypass" }
            return AgentLaunchPick(
                model,
                j["effort"]?.string?.takeIf { it.isNotBlank() },
                custom = model != null && j["custom"]?.bool == true,
                permissionMode = perm,
            )
        }
    }
}

/** What the agent starts on with no flags, as its own config says
 *  (`current`): a model id or alias as written there, and a level. */
data class AgentLaunchCurrent(val model: String? = null, val effort: String? = null) {
    companion object {
        fun from(j: JsonValue?): AgentLaunchCurrent? {
            if (j !is JsonValue.Obj) return null
            val c = AgentLaunchCurrent(
                j["model"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                j["effort"]?.string?.trim()?.lowercase()?.takeIf { it.isNotEmpty() },
            )
            return c.takeIf { it.model != null || it.effort != null }
        }
    }
}

/** `problem` of an empty list: the command the computer asked, and how it
 *  went (missing, timeout, empty or failed). */
data class AgentLaunchProblem(val code: String, val command: String, val detail: String = "") {
    val text: String
        get() = when (code) {
            "missing" -> L10n.tr("“${command.substringBefore(' ')}” isn't installed there")
            "timeout" -> L10n.tr("“$command” took too long")
            "empty" -> L10n.tr("“$command” listed no models")
            else -> L10n.tr("“$command” failed") + if (detail.isEmpty()) "" else ": $detail"
        }

    companion object {
        fun from(j: JsonValue?): AgentLaunchProblem? {
            val code = j?.get("code")?.string?.takeIf { it.isNotBlank() } ?: return null
            val command = j["command"]?.string?.takeIf { it.isNotBlank() } ?: return null
            return AgentLaunchProblem(code, command, j["detail"]?.string.orEmpty())
        }
    }
}

/** GET /api/herdr/models?agent=, decoded. */
data class AgentLaunchCatalog(
    val models: List<AgentModelOption>,
    /** The agent's thinking levels, least to most. */
    val efforts: List<String> = emptyList(),
    /** `launch.model`: the flags that start it on a model, `{model}` in them. */
    val modelArgs: List<String>? = null,
    /** `launch.effort`: the flags that set its thinking level, `{effort}` in them. */
    val effortArgs: List<String>? = null,
    /** What it starts on with nothing picked; null where the computer doesn't say. */
    val current: AgentLaunchCurrent? = null,
    /** True when fast=1 returned `current` immediately while a cold CLI
     *  model listing (e.g. `agy models`) is still running in the background. */
    val loading: Boolean = false,
    /** Global default permission mode reported by the host ("ask" or "bypass")
     *  for Claude Code and Codex; null for other agents or older hosts. */
    val defaultPermissionMode: String? = null,
    /** The computer switches a running chat's model and level itself (OpenCode
     *  2); an older one, or OpenCode 1, doesn't say so. */
    val switch: Boolean = false,
    /** Why there is no model to pick; null where there are some, or an older
     *  computer doesn't say. */
    val problem: AgentLaunchProblem? = null,
) {
    fun model(id: String?): AgentModelOption? = id?.let { m -> models.firstOrNull { it.id == m } }

    /** The listed model that is [model]'s version by the name the computer
     *  gives it: the alias `sonnet` for claude-sonnet-5-6 where it is listed
     *  as "Sonnet 5.6" (X: @liukaybee). */
    fun listedVersion(model: String): AgentModelOption? {
        val v = claudeVersion(model) ?: return null
        return models.firstOrNull { claudeVersion(it.title) == v && oneM(it.id) == oneM(model) }
    }

    /** The listed model [name] is: by its id (in any case), else, for
     *  Claude's full ids and the names `/model` prints ("claude-opus-5-5",
     *  "Opus 5.5"), the one named by that version, else the alias of its
     *  family — the 1M one where it says so — unless that is named by another
     *  version: "Sonnet 5.6" isn't what a session on Sonnet 5.5 is on. */
    fun listed(name: String?): AgentModelOption? {
        val n = name?.trim()?.takeIf { it.isNotEmpty() } ?: return null
        model(n)?.let { return it }
        val lower = n.lowercase()
        models.firstOrNull { it.id.lowercase() == lower }?.let { return it }
        listedVersion(n)?.let { return it }
        val family = models.filter { FAMILY.matches(it.id) && lower.contains(it.id) }.maxByOrNull { it.id.length } ?: return null
        val version = claudeVersion(n)
        val other = { m: AgentModelOption -> claudeVersion(m.title).let { it != null && version != null && it != version } }
        if (oneM(lower)) model(family.id + "[1m]")?.takeUnless(other)?.let { return it }
        return family.takeUnless(other)
    }

    /** What to call [model]: the list's name for that id, else Claude's id
     *  read as a name ("claude-opus-5-5" is "Opus 5.5"), else the id. */
    fun name(model: String): String =
        (model(model) ?: models.firstOrNull { it.id.equals(model, ignoreCase = true) })?.title ?: HerdrAgentSettings.displayName(model)

    /** The model Default starts, by name; null where the config doesn't say. */
    val currentModelName: String? get() = current?.model?.let(::name)

    /** The level the agent thinks at with [model] picked (null: Default)
     *  and no level picked: its config's, where the model takes it, else
     *  the model's own default (the one Default starts, with none picked). */
    fun currentEffort(model: String?): String? {
        val levels = efforts(model)
        current?.effort?.takeIf { it in levels }?.let { return it }
        val m = if (model != null) this.model(model) else listed(current?.model)
        return m?.defaultEffort?.takeIf { levels.isEmpty() || it in levels }
    }

    /** The model picker shows. */
    val canPickModel: Boolean get() = modelArgs != null && (models.isNotEmpty() || current?.model != null)

    /** The thinking levels [model] takes (null: the default model): its own
     *  when it says, the agent's otherwise. */
    fun efforts(model: String?): List<String> = (if (model != null) model(model) else listed(current?.model))?.efforts ?: efforts

    /** The thinking-level picker shows with [model] picked. */
    fun canPickEffort(model: String?): Boolean = effortArgs != null && efforts(model).isNotEmpty()

    /** Normalizes `agy models`' per-level entries ("gemini-4-neon-high",
     *  "Gemini 4 Neon (High)") for a new chat's pickers: one entry per model
     *  family whose id is the base id (`--model` + `--effort` conflict on a
     *  suffixed variant id), with that family's exact levels, and `current`
     *  mapped onto that family (desktop: herdr.AgyLaunchModels). */
    fun agyLaunchNormalized(): AgentLaunchCatalog {
        if (models.isEmpty()) {
            val cur = current ?: return this
            val cm = cur.model ?: return this
            val (base, lv) = AgentAgyModels.split(cm)
            return copy(current = AgentLaunchCurrent(base, cur.effort ?: lv))
        }
        class Group(val name: String, val base: String, val first: String) {
            val ids = HashMap<String, String>()
        }
        val groups = LinkedHashMap<String, Group>()
        for (m in models) {
            val (name, lv) = AgentAgyModels.nameLevel(m)
            val base = AgentAgyModels.base(m.id)
            val g = groups.getOrPut(name.lowercase()) { Group(name, base, m.id) }
            if (lv != null) g.ids.putIfAbsent(lv, m.id)
        }
        val curRaw = current?.model
        val (curBase, curLv) = curRaw?.let(AgentAgyModels::split) ?: ("" to null)
        var nextModel = curRaw
        val nextEffort = current?.effort ?: curLv
        val normalized = groups.values.map { g ->
            val id = if (g.ids.isEmpty()) g.first else g.base
            val levels = AgentAgyModels.ALL_LEVELS.filter { it in g.ids }
            val defEffort = if ("medium" in levels) "medium" else levels.firstOrNull()
            if (curRaw != null && (listOf(g.first, g.base, g.name).any { it.equals(curRaw, true) } ||
                    listOf(g.base, g.name).any { it.equals(curBase, true) })) {
                nextModel = id
            }
            AgentModelOption(id, g.name, efforts = levels, defaultEffort = defEffort)
        }
        val nextCurrent = if (nextModel != null || nextEffort != null) AgentLaunchCurrent(nextModel, nextEffort) else null
        return copy(models = normalized, current = nextCurrent)
    }

    /** The flags [pick] starts the agent with, after the computer's own. A
     *  model id with spaces or control characters, or a level the model
     *  doesn't take, passes nothing. */
    fun args(pick: AgentLaunchPick): List<String> {
        val out = mutableListOf<String>()
        val m = pick.model
        if (m != null && modelArgs != null && validModelId(m)) out += modelArgs.map { it.replace("{model}", m) }
        val e = pick.effort
        if (e != null && effortArgs != null && e in efforts(m)) out += effortArgs.map { it.replace("{effort}", e) }
        return out
    }

    /** A remembered pick, as far as this computer still has it: a model it
     *  no longer lists goes back to Default, and so does a level the model
     *  doesn't take. */
    fun restore(saved: AgentLaunchPick?): AgentLaunchPick {
        if (saved == null) return AgentLaunchPick()
        val m = saved.model?.takeIf { canPickModel && validModelId(it) && (model(it) != null || saved.custom) }
        val effort = saved.effort?.takeIf { effortArgs != null && it in efforts(m) }
        val perm = saved.permissionMode?.takeIf { it == "ask" || it == "bypass" }
        return AgentLaunchPick(m, effort, custom = m != null && saved.custom && model(m) == null, permissionMode = perm)
    }

    /** [pick] with [model] chosen: its level kept when the new model takes
     *  it. A [custom] one is typed in: kept though the list doesn't have it. */
    fun withModel(pick: AgentLaunchPick, model: String?, custom: Boolean = false): AgentLaunchPick {
        val m = model?.takeIf { validModelId(it) }
        val effort = pick.effort?.takeIf { it in efforts(m) }
        return AgentLaunchPick(m, effort, custom = m != null && custom && model(m) == null, permissionMode = pick.permissionMode)
    }

    /** The models in the picker's sections: those with no provider first,
     *  then each provider's, in the order the computer listed them. */
    fun sections(query: String = ""): List<Pair<String?, List<AgentModelOption>>> {
        val q = query.trim().lowercase()
        val shown = if (q.isEmpty()) models else models.filter {
            it.id.lowercase().contains(q) || it.title.lowercase().contains(q) ||
                (it.group?.lowercase()?.contains(q) == true) || (it.description?.lowercase()?.contains(q) == true)
        }
        val groups = LinkedHashMap<String?, MutableList<AgentModelOption>>()
        shown.filter { it.group == null }.takeIf { it.isNotEmpty() }?.let { groups[null] = it.toMutableList() }
        for (m in shown) if (m.group != null) groups.getOrPut(m.group) { mutableListOf() } += m
        return groups.map { it.key to it.value }
    }

    companion object {
        /** An old computer's answer (`{models}` alone) decodes with no flags. */
        fun decode(j: JsonValue?): AgentLaunchCatalog? {
            if (j !is JsonValue.Obj) return null
            val models = j["models"]?.array.orEmpty().mapNotNull { AgentModelOption.from(it) }.distinctBy { it.id }
            val efforts = j["efforts"]?.array.orEmpty().mapNotNull { it.string?.takeIf { s -> s.isNotBlank() } }
            val launch = j["launch"]
            fun template(key: String, slot: String): List<String>? {
                val a = launch?.get(key)?.array ?: return null
                val parts = a.map { it.string ?: return null }
                return parts.takeIf { p -> p.isNotEmpty() && p.any { slot in it } }
            }
            return AgentLaunchCatalog(
                models,
                efforts,
                template("model", "{model}"),
                template("effort", "{effort}"),
                AgentLaunchCurrent.from(j["current"]),
                loading = j["loading"]?.bool == true,
                defaultPermissionMode = j["defaultPermissionMode"]?.string?.takeIf { it == "ask" || it == "bypass" },
                switch = j["switch"]?.bool == true,
                problem = if (models.isEmpty() && j["loading"]?.bool != true) AgentLaunchProblem.from(j["problem"]) else null,
            )
        }

        private val VERSION_ID = Regex("""claude-([a-z]+)-(\d+)(?:-(\d{1,2})(?!\d))?""")
        private val VERSION_NAME = Regex("""([a-z]+ \d+(?:\.\d+)?)(?: \(1m.*\))?""")

        /** The Claude version a model's id or a list's name says
         *  ("claude-sonnet-5-6", "Sonnet 5.6"), its 1M context aside; null
         *  when it says none ("Sonnet", "Sonnet · glm-4.6"). */
        fun claudeVersion(s: String): String? {
            val low = s.trim().lowercase()
            VERSION_ID.find(low)?.groupValues?.let { g -> return g[1] + " " + listOf(g[2], g[3]).filter { it.isNotEmpty() }.joinToString(".") }
            return VERSION_NAME.matchEntire(low)?.groupValues?.get(1)
        }

        private fun oneM(s: String): Boolean = s.lowercase().let { it.endsWith("[1m]") || "(1m" in it }

        /** A Claude family's alias ("opus"): what a full id is matched by. */
        private val FAMILY = Regex("[a-z]{4,}")

        /** Claude Code's `/model` aliases and `/effort` levels, for a
         *  running chat on a computer too old to list them. */
        val claudeFallback = AgentLaunchCatalog(
            HerdrAgentSettings.models.map { (id, name) -> AgentModelOption(id, name) },
            listOf("low", "medium", "high", "xhigh", "max"),
        )

        /** A model id fit for a command line's argument, never read as a flag. */
        fun validModelId(id: String): Boolean =
            id.isNotEmpty() && !id.startsWith("-") && id.length <= 200 && id.none { it.isWhitespace() || it.isISOControl() }

        /** A model string safe to display as the configured default (allows
         *  spaces for display labels like `"Gemini 4 Neon"` while a cold catalog
         *  loads; CLI args still validate with [validModelId]). */
        fun validDisplayModel(id: String): Boolean =
            id.isNotEmpty() && !id.startsWith("-") && id.length <= 200 && id.none { it == '\n' || it == '\r' || it.isISOControl() }

        /** Applies an explicit permission mode to raw CLI args (fallback for older hosts). */
        fun applyPermissionMode(mode: String?, args: List<String>, agent: AgentKind): List<String> {
            if (mode != "ask" && mode != "bypass") return args
            val cleaned = if (agent == AgentKind.Claude || agent == AgentKind.CodeBuddy) {
                buildList {
                    var i = 0
                    while (i < args.size) {
                        val a = args[i]
                        if (a == "--") {
                            addAll(args.subList(i, args.size))
                            break
                        }
                        if (a == "--permission-mode" && i + 1 < args.size) {
                            val v = args[i + 1].lowercase()
                            if (mode == "bypass" || v == "bypasspermissions" || v == "dontask" || v == "auto") {
                                i += 2
                                continue
                            }
                            add(a)
                            add(args[i + 1])
                            i += 2
                            continue
                        }
                        if (a.startsWith("--permission-mode=")) {
                            val v = a.removePrefix("--permission-mode=").lowercase()
                            if (mode == "bypass" || v == "bypasspermissions" || v == "dontask" || v == "auto") {
                                i += 1
                                continue
                            }
                        }
                        if (a == "--dangerously-skip-permissions" || (agent == AgentKind.CodeBuddy && a == "-y")) {
                            i += 1
                            continue
                        }
                        add(a)
                        i += 1
                    }
                }
            } else args
            if (mode == "ask") {
                return when (agent) {
                    AgentKind.Omp -> {
                        val hasMode = cleaned.any { it == "--approval-mode" || it.startsWith("--approval-mode=") }
                        if (hasMode) cleaned else listOf("--approval-mode", "always-ask") + cleaned
                    }
                    AgentKind.Devin -> {
                        val hasMode = cleaned.any { it == "--permission-mode" || it.startsWith("--permission-mode=") }
                        if (hasMode) cleaned else listOf("--permission-mode", "auto") + cleaned
                    }
                    else -> cleaned
                }
            }
            return when (agent) {
                AgentKind.Claude, AgentKind.Agy, AgentKind.CodeBuddy ->
                    if ("--dangerously-skip-permissions" in cleaned) cleaned else cleaned + "--dangerously-skip-permissions"
                AgentKind.Codex ->
                    if ("--dangerously-bypass-approvals-and-sandbox" in cleaned) cleaned else cleaned + "--dangerously-bypass-approvals-and-sandbox"
                AgentKind.Omp ->
                    if ("--auto-approve" in cleaned) cleaned else cleaned + "--auto-approve"
                AgentKind.Pi ->
                    if ("--approve" in cleaned) cleaned else cleaned + "--approve"
                AgentKind.OpenCode ->
                    if ("--auto" in cleaned) cleaned else cleaned + "--auto"
                AgentKind.Grok ->
                    if ("--always-approve" in cleaned) cleaned else cleaned + "--always-approve"
                AgentKind.Devin -> {
                    val hasMode = cleaned.any { it == "--permission-mode" || it.startsWith("--permission-mode=") }
                    if (hasMode) cleaned else cleaned + listOf("--permission-mode", "dangerous")
                }
                AgentKind.Amp ->
                    if ("--dangerously-allow-all" in cleaned) cleaned else cleaned + "--dangerously-allow-all"
                AgentKind.Hermes ->
                    if ("--yolo" in cleaned) cleaned else cleaned + "--yolo"
            }
        }
    }
}

/** The last pick per agent, `herdr.launch.<agent>`. */
object AgentLaunchPrefs {
    /** Tests swap it. */
    internal var store: KeyValue = DefaultsKeyValue

    fun key(agent: AgentKind) = "herdr.launch." + agent.raw

    fun keyForRaw(agentRaw: String) = "herdr.launch.$agentRaw"

    fun load(agent: AgentKind): AgentLaunchPick? = AgentLaunchPick.decode(store.get(key(agent)))

    fun loadPermissionMode(agent: AgentKind): String? = load(agent)?.permissionMode

    fun save(agent: AgentKind, pick: AgentLaunchPick) = store.set(key(agent), if (pick.isDefault) null else pick.encoded())

    /** The login last picked for the agent (HerdrAccount), by its id. */
    fun loadAccount(agent: AgentKind): String? = store.get("herdr.account." + agent.raw)

    fun saveAccount(agent: AgentKind, id: String?) = store.set("herdr.account." + agent.raw, id)

    fun savePermissionMode(agentRaw: String, mode: String) {
        if (mode != "ask" && mode != "bypass") return
        val k = keyForRaw(agentRaw)
        val cur = AgentLaunchPick.decode(store.get(k)) ?: AgentLaunchPick()
        store.set(k, cur.copy(permissionMode = mode).encoded())
    }
}

/** What the brain menu by + and the model sheet work on
 *  (AgentLaunchPicker.kt): a new chat's pick before it starts
 *  ([AgentLaunchChoice]), or a running Claude chat's `/model` and
 *  `/effort` ([AgentSessionPick]). */
interface AgentModelPicking {
    /** The list; null until the computer answers. */
    val catalog: AgentLaunchCatalog?
    val canPickModel: Boolean
    val canPickEffort: Boolean
    /** Anything to pick at all. */
    val available: Boolean get() = canPickModel || canPickEffort
    /** The levels the model takes, least to most. */
    val efforts: List<String>
    /** The model checked: the pick, else what the agent runs on by itself
     *  (a listed id, or one the list doesn't hold); null where nobody says. */
    val checkedModel: String?
    /** The level checked: the pick, else the one it runs at, where the
     *  model takes it; null where nobody says. */
    val checkedEffort: String?
    /** What the model is called; null: "Default", nothing being known. */
    val modelLabel: String?
    /** The level it thinks at; null: "Default". */
    val effortLevel: String?
    /** What Default runs, for "Default · Opus"; null where nobody says. */
    val defaultModelName: String?
    val defaultEffort: String?
    /** A Default row: only where the computer is too old to say what the
     *  agent starts on, so the menu names what runs, never "Default". */
    val offersDefault: Boolean get() = false
    /** A Default row above the levels: where no level at all is a choice of
     *  its own (OpenCode), or there'd be no way back to it. */
    val offersDefaultEffort: Boolean get() = false
    /** The computer is too old to say which model is in use. */
    val outdated: Boolean get() = false
    /** Said under the custom model's field. */
    val customNote: String? get() = null
    fun chooseModel(id: String?, custom: Boolean = false)
    fun chooseEffort(level: String?)
    /** Screenshot rigs: "menu" opens the brain menu at once, "sheet" the
     *  model sheet. */
    val devOpen: String? get() = null
}

/** One new chat's pick, while its page waits for the first message. */
class AgentLaunchChoice(
    val agent: AgentKind,
    private val fetchFull: (suspend () -> AgentLaunchCatalog?)? = null,
    private val listAccounts: () -> List<HerdrAccount> = { emptyList() },
    private val fetch: suspend () -> AgentLaunchCatalog?,
) : AgentModelPicking {
    /** What the computer offers; null until it answers (or if it can't). */
    override var catalog by mutableStateOf<AgentLaunchCatalog?>(null)
        private set
    var pick by mutableStateOf(AgentLaunchPick())
        private set
    /** Explicit per-chat permission override ("ask" or "bypass"); null defers to the host default. */
    var permissionMode by mutableStateOf<String?>(AgentLaunchPrefs.loadPermissionMode(agent))
        private set
    private var pickedAccount by mutableStateOf(AgentLaunchPrefs.loadAccount(agent))
    /** The logins the chat can start on besides the default one. */
    val accounts: List<HerdrAccount> get() = listAccounts()
    /** The one it starts on; null: the default (also when the computer no
     *  longer has the one last picked). */
    val account: HerdrAccount? get() = pickedAccount?.let { id -> accounts.firstOrNull { it.id == id } }
    /** The user picked something here: an answer that arrives late doesn't
     *  overwrite it with the remembered one. */
    private var touched = false
    private var permTouched = false
    private var loading = false

    override val canPickModel: Boolean get() = catalog?.canPickModel == true
    override val canPickEffort: Boolean get() = catalog?.canPickEffort(pick.model) == true
    val supportsPermissionMode: Boolean get() = true
    val effectivePermissionMode: String get() = permissionMode ?: catalog?.defaultPermissionMode ?: "ask"
    override val available: Boolean get() = canPickModel || canPickEffort || (supportsPermissionMode && catalog?.defaultPermissionMode != null)
    override val efforts: List<String> get() = catalog?.efforts(pick.model).orEmpty()
    val model: AgentModelOption? get() = catalog?.model(pick.model)

    /** The model the agent starts on with no flag, as the computer says. */
    private val currentModel: String? get() = catalog?.current?.model?.takeIf { AgentLaunchCatalog.validDisplayModel(it) }

    override val checkedModel: String? get() = pick.model ?: currentModel?.let { cur ->
        catalog?.models?.firstOrNull { it.id.equals(cur, ignoreCase = true) }?.id ?: cur
    }
    override val checkedEffort: String? get() = effortLevel?.takeIf { it in efforts }
    override val offersDefault: Boolean get() = currentModel == null
    override val offersDefaultEffort: Boolean get() = agent == AgentKind.OpenCode && defaultEffort == null
    /** The pick's name, else the model the agent starts on by itself. */
    override val modelLabel: String? get() = pick.model?.let { catalog?.name(it) ?: it } ?: defaultModelName
    override val effortLevel: String? get() = pick.effort ?: defaultEffort
    override val defaultModelName: String? get() = catalog?.currentModelName
    override val defaultEffort: String? get() = catalog?.currentEffort(pick.model)

    /** The flags the agent starts with. */
    val args: List<String> get() = catalog?.args(pick).orEmpty()

    private fun normalize(c: AgentLaunchCatalog): AgentLaunchCatalog =
        if (agent == AgentKind.Agy) c.agyLaunchNormalized() else c

    private fun restoreFor(c: AgentLaunchCatalog, saved: AgentLaunchPick?): AgentLaunchPick {
        var s = saved
        if (agent == AgentKind.Agy && s?.model != null && c.model(s.model) == null) {
            val (base, lv) = AgentAgyModels.split(s.model)
            if (c.model(base) != null) {
                s = s.copy(model = base, effort = s.effort ?: lv)
            }
        }
        return c.restore(s)
    }

    /** Asks the computer once (again after a failure), and follows up once
     *  when a fast=1 cold response returns `loading = true`. */
    fun load(scope: CoroutineScope) {
        if (catalog != null || loading) return
        loading = true
        scope.launch {
            try {
                val c = fetch()?.let(::normalize) ?: return@launch
                catalog = c
                val saved = AgentLaunchPrefs.load(agent)
                if (!permTouched) permissionMode = saved?.permissionMode
                if (!touched) {
                    val restored = restoreFor(c, saved)
                    pick = if (permTouched) restored.copy(permissionMode = permissionMode) else restored
                } else if (!permTouched) {
                    pick = pick.copy(permissionMode = permissionMode)
                }
                if (c.loading && fetchFull != null) {
                    val full = fetchFull.invoke()?.let(::normalize)
                    if (full != null) {
                        catalog = full
                        val fullSaved = AgentLaunchPrefs.load(agent)
                        if (!permTouched) permissionMode = fullSaved?.permissionMode
                        if (!touched) {
                            val restored = restoreFor(full, fullSaved)
                            pick = if (permTouched) restored.copy(permissionMode = permissionMode) else restored
                        } else if (!permTouched) {
                            pick = pick.copy(permissionMode = permissionMode)
                        }
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
            } finally {
                loading = false
            }
        }
    }

    override fun chooseModel(id: String?, custom: Boolean) {
        val c = catalog ?: return
        touched = true
        // The model the agent starts on anyway is no pick: no flag, so a
        // later change to its config still counts.
        val current = c.current?.model
        val m = id?.takeUnless { current != null && (it.equals(current, ignoreCase = true) || c.listed(current)?.id == it) }
        val perm = permissionMode ?: AgentLaunchPrefs.loadPermissionMode(agent)
        pick = c.withModel(pick, m, custom).copy(permissionMode = perm)
        AgentLaunchPrefs.save(agent, pick)
    }

    override fun chooseEffort(level: String?) {
        val c = catalog ?: return
        touched = true
        // Likewise the level it starts on anyway.
        val e = level?.takeIf { it in c.efforts(pick.model) }
        val perm = permissionMode ?: AgentLaunchPrefs.loadPermissionMode(agent)
        pick = pick.copy(effort = e?.takeUnless { it == c.currentEffort(pick.model) }, permissionMode = perm)
        AgentLaunchPrefs.save(agent, pick)
    }

    fun chooseAccount(account: HerdrAccount?) {
        pickedAccount = account?.id
        AgentLaunchPrefs.saveAccount(agent, account?.id)
    }

    fun choosePermissionMode(mode: String) {
        if (supportsPermissionMode && (mode == "ask" || mode == "bypass")) {
            permTouched = true
            permissionMode = mode
            pick = pick.copy(permissionMode = mode)
            AgentLaunchPrefs.savePermissionMode(agent.raw, mode)
        }
    }

    override var devOpen: String? = null
        internal set

    /** Test and screenshot rigs: a catalog as if the computer had answered. */
    internal fun devSet(c: AgentLaunchCatalog, p: AgentLaunchPick? = null) {
        val norm = normalize(c)
        catalog = norm
        val saved = AgentLaunchPrefs.load(agent)
        if (!permTouched) permissionMode = p?.permissionMode ?: saved?.permissionMode
        pick = p ?: restoreFor(norm, saved)
    }
}

/** A running Claude chat's model and level, read against the picker's
 *  list: what the transcript says, else what the session was started on
 *  (`models.start` / `models.effort`), else what Claude's config starts on
 *  (`current`). An older computer that lists nothing gets Claude's aliases. */
/** A running chat's list and what it is on, as its picker shows them. */
interface AgentRunningModels {
    val catalog: AgentLaunchCatalog
    val checkedModel: String?
    val efforts: List<String>
    val checkedEffort: String?
    val modelLabel: String?
    val effortLevel: String?
    val defaultEffort: String?
}

class AgentSessionModels(server: AgentLaunchCatalog?, val settings: HerdrAgentSettings) : AgentRunningModels {
    /** The list: aliases the user pointed elsewhere named with what they
     *  run ("Sonnet → glm-4.6"; a newer host has named it already, "Sonnet ·
     *  glm-4.6"), then the other models configured, unless the list has none
     *  of the aliases: a `modelPicker` that replaces them is the whole list. */
    override val catalog: AgentLaunchCatalog = run {
        val base = server?.takeIf { it.models.isNotEmpty() } ?: AgentLaunchCatalog.claudeFallback.copy(current = server?.current)
        val named = base.models.map { m ->
            settings.aliases[m.id]?.takeIf { m.label?.contains(" · ") != true }?.let { t -> m.copy(label = m.title + " → " + HerdrAgentSettings.displayName(t)) } ?: m
        }
        val taken = (base.models.map { it.id } + settings.aliases.values).map { it.lowercase() }.toSet()
        val builtIn = base.models.any { AgentLaunchCatalog.claudeFallback.model(it.id) != null }
        val extra = settings.configured.filter { builtIn && it.lowercase() !in taken }.distinctBy { it.lowercase() }
            .filter { AgentLaunchCatalog.validModelId(it) }
            // Not the alias the computer names by this version again.
            .filter { HerdrAgentSettings.displayName(it) == it || base.listedVersion(it) == null }
            .map { AgentModelOption(it, HerdrAgentSettings.displayName(it).takeIf { n -> n != it }) }
        base.copy(models = named + extra)
    }

    /** The model the session runs on; null on Default (`/model default`). */
    val model: String? = settings.model.let { m ->
        if (m != null) m.trim().takeUnless { it.isEmpty() || it.equals("default", ignoreCase = true) }
        else settings.start ?: settings.defaultModel
    }

    /** What runs: the session's model, else what Claude starts on by
     *  itself (`current`), so the menu checks it instead of "Default". */
    private val inUse: String? = model ?: catalog.current?.model

    /** The row it is: the alias pointed at it, else the listed one (an
     *  alias pointed elsewhere never by its family's name), else itself. */
    override val checkedModel: String? = inUse?.let { m ->
        settings.aliases.entries.firstOrNull { it.value.equals(m, ignoreCase = true) && catalog.model(it.key) != null }?.key
            ?: catalog.listed(m)?.takeIf { it.id.equals(m, ignoreCase = true) || settings.aliases[it.id.removeSuffix("[1m]")] == null }?.id
            ?: m
    }

    /** The listed model it is, for the levels it takes. */
    private val listedID: String? get() = checkedModel?.takeIf { catalog.model(it) != null }

    /** The level it runs at; null on Default (`/effort auto`). */
    val effort: String? = settings.effort.let { e ->
        if (e != null) e.trim().lowercase().takeUnless { it.isEmpty() || it == "auto" } else settings.startEffort
    }

    override val efforts: List<String> get() = catalog.efforts(listedID)
    override val modelLabel: String? get() = model?.let(catalog::name) ?: catalog.currentModelName
    override val defaultEffort: String? get() = catalog.currentEffort(listedID)
    override val effortLevel: String? get() = effort ?: defaultEffort
    /** The level checked: in use, else the default one, where the model takes it. */
    override val checkedEffort: String? get() = effortLevel?.takeIf { it in efforts }

    companion object {
        /** `/model`'s argument for a pick: the id (null: "default"), or a
         *  typed one when it can be one. */
        fun modelCommand(id: String?, custom: Boolean): String? {
            if (id == null) return "/model default"
            val m = if (custom) HerdrAgentSettings.customModel(id) else id.takeIf { AgentLaunchCatalog.validModelId(it) }
            return m?.let { "/model $it" }
        }

        fun effortCommand(level: String?): String = "/effort " + (level ?: "auto")
    }
}

/** A running Antigravity (agy) chat's list: `agy models` lists a model
 *  once per level ("Gemini 4 Neon (High)", gemini-4-neon-high); here each
 *  model is listed once, its id the one at the level in use where it
 *  takes it (so a switch keeps the level), with its own levels. agy takes
 *  `/model <id>` and `/effort <level>` mid-chat (X: @liukaybee; iOS:
 *  AgentPickerState.agyRunning). */
class AgentAgyModels(server: AgentLaunchCatalog?, settings: HerdrAgentSettings) : AgentRunningModels {
    private val inUse: String? = settings.model?.trim()?.takeIf { it.isNotEmpty() } ?: settings.start ?: settings.defaultModel
    private val level: String? = settings.effort?.trim()?.lowercase()?.takeIf { it.isNotEmpty() } ?: settings.startEffort

    override val catalog: AgentLaunchCatalog
    override val checkedModel: String?

    init {
        val l = server ?: AgentLaunchCatalog(emptyList(), LEVELS)
        val groups = LinkedHashMap<String, Group>()
        for (m in l.models) {
            val (name, lv) = nameLevel(m)
            val g = groups.getOrPut(name.lowercase()) { Group(name, base(m.id), m.id) }
            if (lv != null) g.ids.putIfAbsent(lv, m.id)
        }
        var checked: String? = null
        val models = groups.values.map { g ->
            val id = level?.let { g.ids[it] } ?: g.ids["high"] ?: g.first
            val m = inUse
            if (checked == null && m != null && (listOf(g.name, g.base, g.first).any { it.equals(m, true) } || base(m).equals(g.base, true))) checked = id
            AgentModelOption(id, g.name, efforts = LEVELS.filter { it in g.ids })
        }
        catalog = l.copy(models = models)
        checkedModel = checked ?: inUse
    }

    private val listed: AgentModelOption? get() = catalog.model(checkedModel)
    override val efforts: List<String> get() = listed?.efforts ?: if (level != null) LEVELS else emptyList()
    override val modelLabel: String? get() = listed?.title ?: inUse
    override val effortLevel: String? get() = level
    override val defaultEffort: String? get() = null
    override val checkedEffort: String? get() = level?.takeIf { it in efforts }

    private class Group(val name: String, val base: String, val first: String) {
        val ids = HashMap<String, String>()
    }

    companion object {
        /** The levels agy's `/effort` takes, lowest first. */
        val LEVELS = listOf("low", "medium", "high", "xhigh", "max")
        /** The levels agy's `--effort` takes, lowest first. */
        val ALL_LEVELS = listOf("none", "low", "medium", "high", "xhigh", "max")
        private val LABEL_LEVEL = Regex("""^(.*\S)\s*\(([A-Za-z]+)\)$""")
        private val ID_LEVEL = Regex("""^(.+)-([a-z]+)$""")

        /** Splits an agy model id or display label into its base name/id and thinking level. */
        fun split(raw: String): Pair<String, String?> {
            LABEL_LEVEL.find(raw)?.let { g ->
                val lv = g.groupValues[2].lowercase()
                if (lv in ALL_LEVELS) return g.groupValues[1].trim() to lv
            }
            if (raw.none { it.isWhitespace() }) {
                ID_LEVEL.find(raw)?.let { g ->
                    if (g.groupValues[2] in ALL_LEVELS) return g.groupValues[1] to g.groupValues[2]
                }
            }
            return raw to null
        }

        /** A listed model's name and level: the label's "(High)", else the
         *  id's "-high"; no level for one listed without any. */
        fun nameLevel(m: AgentModelOption): Pair<String, String?> {
            var name = m.label?.trim()?.takeIf { it.isNotEmpty() }
            var level: String? = null
            LABEL_LEVEL.find(name ?: "")?.let { g ->
                val lv = g.groupValues[2].lowercase()
                if (lv in ALL_LEVELS) { name = g.groupValues[1]; level = lv }
            }
            ID_LEVEL.find(m.id)?.takeIf { it.groupValues[2] in ALL_LEVELS }?.let { g ->
                if (name == null) name = g.groupValues[1]
                if (level == null) level = g.groupValues[2]
            }
            return (name ?: m.id) to level
        }

        /** An agy id without its level. */
        fun base(id: String): String = ID_LEVEL.find(id)?.takeIf { it.groupValues[2] in ALL_LEVELS }?.groupValues?.get(1) ?: id
    }
}

/** Unified running-chat model/effort list for pi, omp, codex, and grok
 *  (matching Desktop hdc_picker.go and iOS AgentPickerState.unifiedRunning). */
class AgentUnifiedModels(
    server: AgentLaunchCatalog?,
    settings: HerdrAgentSettings,
    private val defaultEfforts: List<String>,
) : AgentRunningModels {
    private val inUse: String? = settings.model?.trim()?.takeIf { it.isNotEmpty() }
        ?: settings.start
        ?: settings.defaultModel
        ?: server?.current?.model
    private val level: String? = settings.effort?.trim()?.lowercase()?.takeIf { it.isNotEmpty() }
        ?: settings.startEffort
        ?: server?.current?.effort

    override val catalog: AgentLaunchCatalog = server ?: AgentLaunchCatalog(emptyList(), defaultEfforts)
    override val checkedModel: String? = inUse?.let { matchInCatalog(it, catalog) ?: it }
    private val listed: AgentModelOption? get() = catalog.model(checkedModel)
    override val efforts: List<String> get() = listed?.efforts ?: catalog.efforts.ifEmpty { defaultEfforts }
    override val modelLabel: String? get() = listed?.title ?: inUse
    override val effortLevel: String? get() = level
    override val defaultEffort: String? get() = listed?.defaultEffort
    override val checkedEffort: String? get() = level?.takeIf { it in efforts }

    companion object {
        val PI_EFFORTS = listOf("off", "minimal", "low", "medium", "high", "xhigh", "max")
        val CODEX_EFFORTS = listOf("low", "medium", "high", "xhigh")
        val GROK_EFFORTS = listOf("low", "medium", "high", "xhigh")

        /** Matches a running model ID against [l]: exact match, else unique
         *  `"/<model>"` suffix match (handling proxy IDs like
         *  `"magpie/workbuddy-ai/deepseek-v4.1-flash"` whose transcript records
         *  `"workbuddy-ai/deepseek-v4.1-flash"`). */
        fun matchInCatalog(model: String, l: AgentLaunchCatalog): String? {
            val m = model.trim()
            if (m.isEmpty()) return null
            l.listed(m)?.let { return it.id }
            val suffix = "/" + m.lowercase()
            var found: String? = null
            var multi = false
            for (item in l.models) {
                if (item.id.lowercase().endsWith(suffix)) {
                    if (found != null) { multi = true; break }
                    found = item.id
                }
            }
            if (found != null && !multi) return found
            if (multi) {
                val cur = l.current?.model
                if (cur != null && cur.lowercase().endsWith(suffix)) {
                    l.listed(cur)?.let { return it.id }
                }
            }
            return null
        }
    }
}

/** A running OpenCode chat's model and level. Its ids are "provider/model",
 *  and the session names the two apart (`modelProvider`, `model`): one model
 *  is listed by several providers. A model's levels are its own variants,
 *  with none of them a level of its own ("Default"). */
class AgentOpenCodeModels(server: AgentLaunchCatalog?, settings: HerdrAgentSettings) : AgentRunningModels {
    override val catalog: AgentLaunchCatalog = server ?: AgentLaunchCatalog(emptyList())

    /** The session's own model; null before it has one. */
    private val named: String? = settings.model?.trim()?.takeIf { it.isNotEmpty() }
    private val configured: String? = settings.start ?: settings.defaultModel ?: catalog.current?.model

    private val listed: AgentModelOption? =
        (if (named != null) settings.modelProvider?.let { catalog.model("$it/$named") } else null)
            ?: (named ?: configured)?.let { AgentUnifiedModels.matchInCatalog(it, catalog) }?.let(catalog::model)

    /** Its name where the list doesn't have it, without the provider. */
    private val bare: String? = named ?: configured?.substringAfter('/')

    private val level: String? = settings.effort.let { e ->
        when {
            !e.isNullOrBlank() -> e.trim().lowercase()
            // A session with a model and no level runs on the model's own,
            // whatever OpenCode's config starts a new one at.
            e != null || named != null -> null
            else -> settings.startEffort ?: catalog.current?.effort
        }
    }?.takeUnless { it == DEFAULT }

    override val checkedModel: String? = listed?.id ?: bare
    override val efforts: List<String> get() = listed?.efforts.orEmpty()
    override val modelLabel: String? get() = listed?.title ?: bare
    override val effortLevel: String? get() = level
    override val defaultEffort: String? get() = null
    override val checkedEffort: String? get() = level?.takeIf { it in efforts }

    companion object {
        /** `/effort`'s word for no level. */
        const val DEFAULT = "default"
    }
}

/** A running chat's picker: the same list and menu as a new chat,
 *  where a pick sends the agent's own mid-chat model/effort slash command
 *  (`/model`, omp's `/switch`, pi's `/thinking`, codex's `/model --reasoning=`,
 *  or `/effort`) and the chat assumes it until the transcript says so itself. */
class AgentSessionPick(
    private val fetch: suspend () -> AgentLaunchCatalog?,
    private val chat: AgentChatModel,
    /** agy's list (AgentAgyModels), else [agent]'s list. */
    private val agy: Boolean = false,
    private val agent: String = if (agy) "agy" else "claude",
    /** Sends the command; the second is called should the agent never take
     *  it, and what the chat assumed goes back. */
    private val send: (String, () -> Unit) -> Unit,
) : AgentModelPicking {
    private var server by mutableStateOf<AgentLaunchCatalog?>(null)
    private var loading = false

    private val resolvedAgent: String = (if (agy) "agy" else agent).trim().lowercase()

    private val now: AgentRunningModels
        get() = when (resolvedAgent) {
            "agy" -> AgentAgyModels(server, chat.settings)
            "claude" -> AgentSessionModels(server, chat.settings)
            "opencode" -> AgentOpenCodeModels(server, chat.settings)
            else -> AgentUnifiedModels(server, chat.settings, defaultEfforts(resolvedAgent))
        }

    override val catalog: AgentLaunchCatalog get() = now.catalog
    /** OpenCode takes no model from its own command line: only a computer
     *  that switches it itself has the picker. */
    override val canPickModel: Boolean get() = resolvedAgent != "opencode" || server?.switch == true
    override val canPickEffort: Boolean get() = canPickModel && now.efforts.isNotEmpty()
    override val offersDefaultEffort: Boolean get() = resolvedAgent == "opencode"
    override val efforts: List<String> get() = now.efforts
    override val checkedModel: String? get() = now.checkedModel
    override val checkedEffort: String? get() = now.checkedEffort
    override val modelLabel: String? get() = now.modelLabel
    override val effortLevel: String? get() = now.effortLevel
    override val defaultModelName: String? get() = now.catalog.currentModelName
    override val defaultEffort: String? get() = now.defaultEffort
    override val outdated: Boolean get() = !chat.settings.known && resolvedAgent != "opencode"
    override val customNote: String? get() = if (resolvedAgent == "claude") "A model ID your provider takes, such as glm-4.6. Claude Code checks it before switching." else null

    /** Asks the computer once (again after a failure). */
    fun load(scope: CoroutineScope) {
        if (server != null || loading) return
        loading = true
        scope.launch {
            try {
                fetch().let {
                    server = it
                    chat.switchesModel = it?.switch == true
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Throwable) {
            } finally {
                loading = false
            }
        }
    }

    override fun chooseModel(id: String?, custom: Boolean) {
        val command = modelCommand(resolvedAgent, id, custom) ?: return
        sendAssuming(command) {
            // A typed id Claude Code checks with the provider before it
            // switches: nothing is assumed.
            if (custom) return@sendAssuming
            if (resolvedAgent == "opencode" && id != null) {
                // The level stays where the new model has it.
                val level = now.effortLevel
                val stays = level == null || level in catalog.model(id)?.efforts.orEmpty()
                chat.assume(model = id.substringAfter('/'), effort = if (stays) null else AgentOpenCodeModels.DEFAULT, modelProvider = id.substringBefore('/', ""))
            } else chat.assume(model = id?.let { chat.settings.aliases[it] ?: if (resolvedAgent == "agy") AgentAgyModels.base(it) else it } ?: "default")
        }
    }

    override fun chooseEffort(level: String?) {
        val cur = now.checkedModel ?: chat.settings.model
        val command = effortCommand(resolvedAgent, level, cur) ?: return
        sendAssuming(command) { chat.assume(effort = level ?: if (resolvedAgent == "opencode") AgentOpenCodeModels.DEFAULT else "auto") }
    }

    private fun sendAssuming(command: String, assume: () -> Unit) {
        val before = chat.settings
        var assumed: HerdrAgentSettings? = null
        send(command) { assumed?.let { chat.takeBack(it, before) } }
        assume()
        assumed = chat.settings
    }

    override var devOpen: String? = null
        internal set

    /** Test and screenshot rigs: the list as if the computer had answered. */
    internal fun devSet(c: AgentLaunchCatalog?) {
        server = c
        chat.switchesModel = c?.switch == true
    }

    companion object {
        fun kindFor(agent: String?): AgentKind? = when (agent?.trim()?.lowercase()) {
            "claude" -> AgentKind.Claude
            "codex" -> AgentKind.Codex
            "agy" -> AgentKind.Agy
            "pi" -> AgentKind.Pi
            "omp" -> AgentKind.Omp
            "grok" -> AgentKind.Grok
            "opencode" -> AgentKind.OpenCode
            "codebuddy" -> AgentKind.CodeBuddy
            else -> null
        }

        /** Whether `/model` by itself opens Alma's list: Codex and agy show
         *  theirs on the terminal only, and Alma's own holds the same models. */
        fun opensPicker(message: String, agent: String?): Boolean =
            (agent == "codex" || agent == "agy") && message.trim() == "/model"

        fun supportsMidChatSwitch(agent: String?): Boolean = kindFor(agent) != null

        fun defaultEfforts(agent: String): List<String> = when (agent.lowercase()) {
            "pi", "omp" -> AgentUnifiedModels.PI_EFFORTS
            "codex" -> AgentUnifiedModels.CODEX_EFFORTS
            "grok" -> AgentUnifiedModels.GROK_EFFORTS
            "agy" -> AgentAgyModels.LEVELS
            "opencode" -> emptyList()
            else -> AgentLaunchCatalog.claudeFallback.efforts
        }

        fun modelCommand(agent: String, id: String?, custom: Boolean): String? {
            val a = agent.lowercase()
            if (a == "claude") return AgentSessionModels.modelCommand(id, custom)
            if (id == null) return null
            val m = if (custom) HerdrAgentSettings.customModel(id) else id.takeIf { AgentLaunchCatalog.validModelId(it) }
            return m?.let { if (a == "omp") "/switch $it" else "/model $it" }
        }

        fun effortCommand(agent: String, level: String?, currentModel: String?): String? {
            val a = agent.lowercase()
            if (a == "claude") return AgentSessionModels.effortCommand(level)
            val lv = level?.trim()?.takeIf { it.isNotEmpty() }
                ?: (if (a == "opencode") AgentOpenCodeModels.DEFAULT else return null)
            return when (a) {
                "pi" -> "/thinking $lv"
                "codex" -> {
                    val m = currentModel?.trim()?.takeIf { it.isNotEmpty() }
                    if (m != null) "/model $m --reasoning=$lv" else "/model --reasoning=$lv"
                }
                else -> "/effort $lv"
            }
        }
    }
}

/** A command line's word for a shell: quoted unless it is plain. */
internal fun shellWord(s: String): String =
    if (s.isNotEmpty() && s.all { it.isLetterOrDigit() && it.code < 128 || it in "-_./=:,@%+" }) s
    else "'" + s.replace("'", "'\\''") + "'"

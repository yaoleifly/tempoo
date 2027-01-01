// Settings → Providers: the computer's model providers, as the desktop's
// Settings → Providers and iOS's ProvidersSettings.swift: add one, switch
// it on or off, change its key and address, pick which of its models show,
// add a model by hand, delete it. The phone only showed how many models
// there were (X: @iamforu_). Sign-in providers (Copilot, Claude
// Subscription) and command-line (ACP) ones are set up on the computer.

package me.yetone.alma.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.agents.AdvancedSection
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.shortModelName
import me.yetone.alma.design.*
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue

/** One provider, as GET /api/providers gives it. The key is never shown
 *  or logged: `hasKey` and its last four characters are all the page uses. */
internal data class ProviderConfig(
    val id: String,
    val name: String,
    val type: String,
    val baseURL: String,
    val apiFormat: String,
    val enabled: Boolean,
    /** Enabled model ids. */
    val models: List<String>,
    /** Every model the provider offers, as stored (sent back whole when one
     *  is added or removed, so its options survive). */
    val available: List<JsonValue>,
    val hasKey: Boolean,
    val keyHint: String,
) {
    val isPlugin get() = type == "plugin"
    val isACP get() = type == "acp"
    /** An OpenAI-compatible endpoint of the user's own: its API format is theirs to pick. */
    val isCustom get() = type == "custom"

    /** Every model to list: the provider's own, then enabled ones it no
     *  longer lists (or the defaults it was created with). */
    val modelRows: List<ProviderModelRow>
        get() {
            val seen = HashSet<String>()
            val rows = ArrayList<ProviderModelRow>()
            for (m in available) {
                val id = m["id"]?.string ?: continue
                if (!seen.add(id)) continue
                rows += ProviderModelRow(id, rowName(m["name"]?.string, id), m["isManual"]?.bool == true)
            }
            for (id in models) if (seen.add(id)) rows += ProviderModelRow(id, rowName(null, id), false)
            return rows
        }

    /** The name above the id in a row; null when it would only repeat the id. */
    private fun rowName(name: String?, id: String): String? =
        shortModelName(name.orEmpty().ifEmpty { id }).takeIf { it != id }

    companion object {
        fun from(j: JsonValue): ProviderConfig? {
            val id = j["id"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val key = j["apiKey"]?.string.orEmpty()
            return ProviderConfig(
                id = id,
                name = j["name"]?.string ?: id,
                type = j["type"]?.string.orEmpty(),
                baseURL = j["baseURL"]?.string.orEmpty(),
                apiFormat = j["apiFormat"]?.string.orEmpty(),
                enabled = j["enabled"]?.bool ?: true,
                models = j["models"]?.array.orEmpty().mapNotNull { it.string ?: it["id"]?.string },
                available = j["availableModels"]?.array.orEmpty().filter { !it["id"]?.string.isNullOrEmpty() },
                hasKey = key.isNotEmpty(),
                keyHint = if (key.length > 8) key.takeLast(4) else "",
            )
        }
    }
}

internal data class ProviderModelRow(val id: String, val name: String?, val manual: Boolean)

/** A provider the Add page offers: the desktop's predefined ones that take
 *  a key (PREDEFINED_PROVIDERS), then an endpoint of one's own. */
internal data class ProviderKind(
    val id: String,
    val name: String,
    val type: String,
    val baseURL: String,
    val needsBaseURL: Boolean = false,
    val noKey: Boolean = false,
) {
    val isCustomKind get() = id.isEmpty()

    /** POST /api/providers, as the desktop's provPredefBody / provCreateCustom. */
    fun createBody(name: String, apiKey: String, baseURL: String, apiFormat: String): JsonValue {
        var key = apiKey.trim()
        if (key.isEmpty()) {
            if (id == "magpie") key = "magpie-alma" else if (type == "ollama") key = "ollama"
        }
        val body = linkedMapOf<String, Any?>(
            "name" to name.trim(),
            "type" to type,
            "apiKey" to key,
            "models" to emptyList<String>(),
            "enabled" to true,
        )
        if (id.isNotEmpty()) body["id"] = id
        val url = baseURL.trim()
        if (url.isNotEmpty()) body["baseURL"] = url
        if (type == "custom") body["apiFormat"] = apiFormat.ifEmpty { "openai-chat" }
        return JsonValue.wrap(body)
    }

    companion object {
        val custom = ProviderKind("", "Custom (OpenAI-compatible)", "custom", "", needsBaseURL = true)

        val predefined = listOf(
            ProviderKind("magpie", "Magpie", "custom", "http://127.0.0.1:3425/v1", noKey = true),
            ProviderKind("openai", "OpenAI", "openai", "https://api.openai.com/v1"),
            ProviderKind("anthropic", "Anthropic", "anthropic", ""),
            ProviderKind("gemini", "Google Gemini", "google", ""),
            ProviderKind("deepseek", "DeepSeek", "deepseek", "https://api.deepseek.com"),
            ProviderKind("openrouter", "OpenRouter", "openrouter", "https://openrouter.ai/api/v1"),
            ProviderKind("moonshot", "Moonshot", "moonshot", "https://api.moonshot.cn/v1"),
            ProviderKind("aihubmix", "AiHubMix", "aihubmix", "https://api.inferera.com/v1"),
            ProviderKind("zai-coding-plan", "Z.AI Coding Plan", "zai-coding-plan", "https://api.z.ai/api/coding/paas/v4"),
            ProviderKind("kimi-coding-plan", "Kimi Coding Plan", "kimi-coding-plan", "https://api.kimi.com/coding/v1"),
            ProviderKind("opencode-go", "OpenCode Go", "opencode-go", "https://opencode.ai/inference/go/v1"),
            ProviderKind("volcengine", "Volcengine", "volcengine", "https://ark.cn-beijing.volces.com/api/v3"),
            ProviderKind("azure", "Azure OpenAI", "azure", "", needsBaseURL = true),
            ProviderKind("ollama", "Ollama", "ollama", "http://localhost:11434/v1", noKey = true),
            ProviderKind("cloudflare-ai-gateway", "Cloudflare AI Gateway", "cloudflare-ai-gateway", "", needsBaseURL = true),
        )

        /** The ones not set up yet, then Custom (always: one can have many). */
        fun offered(existing: List<ProviderConfig>): List<ProviderKind> {
            val ids = existing.mapTo(HashSet()) { it.id }
            return predefined.filter { it.id !in ids } + custom
        }

        /** Whether the Add page has all it needs for `kind`. */
        fun canAdd(kind: ProviderKind, name: String, key: String, baseURL: String): Boolean {
            val n = (if (kind.isCustomKind) name else kind.name).trim()
            val needsKey = !kind.noKey && kind.type != "custom"
            return n.isNotEmpty() && (!kind.needsBaseURL || baseURL.isNotBlank()) && (!needsKey || key.isNotBlank())
        }
    }
}

internal object ProviderAPIFormat {
    val all = listOf(
        "openai-chat" to "Chat Completions",
        "openai-responses" to "Responses",
        "anthropic" to "Anthropic Messages",
    )
    fun title(id: String) = all.firstOrNull { it.first == id }?.second ?: id
}

private fun providerPath(id: String, rest: String = "") = "/api/providers/" + AlmaApi.encode(id) + rest

internal suspend fun AlmaApi.providers(): List<ProviderConfig> =
    check(backend.get("/api/providers")).json?.array.orEmpty().mapNotNull { ProviderConfig.from(it) }

internal suspend fun AlmaApi.createProvider(body: JsonValue) {
    check(backend.post("/api/providers", body))
}

internal suspend fun AlmaApi.updateProvider(id: String, vararg patch: Pair<String, Any?>) {
    check(backend.put(providerPath(id), JsonValue.of(*patch)))
}

internal suspend fun AlmaApi.deleteProvider(id: String) {
    check(backend.delete(providerPath(id)))
}

/** PUT /api/providers/:id/models: the enabled ids, and the whole list when one was added or removed. */
internal suspend fun AlmaApi.setProviderModels(id: String, enabled: List<String>, available: List<JsonValue>? = null) {
    val body = if (available != null) JsonValue.of("models" to enabled, "availableModels" to available) else JsonValue.of("models" to enabled)
    check(backend.put(providerPath(id, "/models"), body))
}

/** POST /api/providers/:id/models/fetch: asks the provider for its models
 *  now; the server stores them. The warning, if it gave one. */
internal suspend fun AlmaApi.fetchProviderModels(id: String): String? =
    check(backend.post(providerPath(id, "/models/fetch"), JsonValue.Obj(emptyMap()))).json?.get("warning")?.string

internal data class ProviderTest(val ok: Boolean, val latencyMs: Int?, val error: String?)

/** POST /api/providers/:id/test. */
internal suspend fun AlmaApi.testProvider(id: String, model: String?): ProviderTest {
    val r = backend.post(providerPath(id, "/test"), if (model != null) JsonValue.of("modelId" to model) else JsonValue.Obj(emptyMap()))
    val j = r.json
    val ok = r.isOK && j?.get("success")?.bool == true
    return ProviderTest(ok, j?.get("latencyMs")?.int, if (ok) null else (j?.get("error")?.string ?: "HTTP ${r.status}"))
}

/** The list the Providers pages share: the list, a provider's page and Add. */
internal class ProvidersStore {
    var list by mutableStateOf<List<ProviderConfig>?>(null)
    var failure by mutableStateOf<String?>(null)

    suspend fun load(app: AppModel) {
        val api = app.api ?: run { failure = "Not connected"; return }
        try {
            list = api.providers()
            failure = null
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            failure = ErrorText.of(e, "Failed")
        }
    }

    fun edit(id: String, change: (ProviderConfig) -> ProviderConfig) {
        list = list?.map { if (it.id == id) change(it) else it }
    }

    companion object {
        const val PAGE = "providers"
        const val ADD = "providers.add"
        const val DETAIL = "provider:"
    }
}

/** Settings → Providers. */
@Composable
internal fun ProvidersSettings(app: AppModel, store: ProvidersStore) {
    val nav = LocalNav.current
    var deleting by remember { mutableStateOf<ProviderConfig?>(null) }
    LaunchedEffect(Unit) { store.load(app) }
    SettingsPageScaffold(
        "Providers",
        trailing = {
            NavCircleButton("plus", "Add provider", enabled = store.list != null && app.status.isOnline) {
                nav?.push(ProvidersStore.ADD)
            }
        },
    ) {
        val list = store.list
        if (list != null) {
            IosSection {
                if (list.isEmpty()) {
                    IosRow(separator = false) { T("No providers yet", IosFont.body, Sys.secondaryLabel) }
                }
                list.forEachIndexed { i, p ->
                    val row = @Composable {
                        IosRow(
                            Modifier.background(LocalSectionFill.current ?: Theme.Surface.cell).testTag("provider.${p.id}"),
                            onClick = { nav?.push(ProvidersStore.DETAIL + p.id) },
                            separator = i < list.size - 1,
                        ) {
                            T(p.name, IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                            Spacer(Modifier.width(SettingsGrid.accessoryGapX))
                            if (!p.enabled) T("Off", IosFont.body, Sys.secondaryLabel, maxLines = 1)
                            else if (p.models.isNotEmpty()) T("${p.models.size}", IosFont.body, Sys.secondaryLabel, maxLines = 1)
                            Spacer(Modifier.width(SettingsGrid.accessoryGapX))
                            Disclosure()
                        }
                    }
                    if (p.isPlugin) row()
                    else SwipeRow(trailing = listOf(SwipeAction("Delete", "trash", Sys.red, stays = true) { deleting = p }), always = true) { row() }
                }
            }
        } else if (store.failure == null) {
            Box(Modifier.fillMaxWidth().padding(24.dp), contentAlignment = Alignment.Center) { Spinner() }
        }
        store.failure?.let { f ->
            IosSection { IosRow(separator = false) { T(f, IosFont.body, Theme.Text.destructive) } }
        }
    }
    deleting?.let { p ->
        IosConfirmationDialog(
            title = "Delete “${p.name}”?",
            buttons = listOf(
                AlertButton("Delete", AlertButton.Role.Destructive) {
                    deleting = null
                    val api = app.api ?: return@AlertButton
                    store.list = store.list?.filter { it.id != p.id }
                    app.scope.launch {
                        try {
                            api.deleteProvider(p.id)
                            Haptics.impact()
                        } catch (e: kotlinx.coroutines.CancellationException) {
                            throw e
                        } catch (e: Throwable) {
                            store.failure = ErrorText.of(e, "Failed")
                        }
                        store.load(app)
                        app.refreshModels()
                    }
                },
                AlertButton("Cancel", AlertButton.Role.Cancel),
            ),
            onDismiss = { deleting = null },
        )
    }
}

/** One provider: on or off, its key and address, its models. */
@Composable
internal fun ProviderDetail(app: AppModel, store: ProvidersStore, id: String) {
    val nav = LocalNav.current
    val p = store.list?.firstOrNull { it.id == id }
    var key by remember { mutableStateOf("") }
    var baseURL by remember(p != null) { mutableStateOf(p?.baseURL.orEmpty()) }
    var busy by remember { mutableStateOf<String?>(null) }
    var note by remember { mutableStateOf<String?>(null) }
    var failure by remember { mutableStateOf<String?>(null) }
    var addingModel by remember { mutableStateOf(false) }
    var newModel by remember { mutableStateOf("") }
    var query by remember { mutableStateOf("") }
    var confirmDelete by remember { mutableStateOf(false) }
    var advanced by remember { mutableStateOf(false) }
    val online = app.status.isOnline

    LaunchedEffect(Unit) { if (store.list == null) store.load(app) }

    // Each change goes to the computer at once; the list follows what it
    // answers, so a failure puts the page back.
    fun send(models: Boolean = false, work: suspend (AlmaApi) -> Unit) {
        val api = app.api
        if (api == null) { failure = "Not connected"; return }
        app.scope.launch {
            try {
                work(api)
                failure = null
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                failure = ErrorText.of(e, "Failed")
            }
            store.load(app)
            if (models) app.refreshModels()
        }
    }

    fun saveKey() {
        val k = key.trim()
        if (k.isEmpty()) return
        key = ""
        note = null
        send(models = true) { it.updateProvider(id, "apiKey" to k) }
    }

    fun saveBaseURL() {
        val u = baseURL.trim()
        if (u == p?.baseURL) return
        send(models = true) { it.updateProvider(id, "baseURL" to u) }
    }

    fun setModel(model: String, on: Boolean) {
        val cur = p ?: return
        Haptics.selection()
        val next = cur.models.filter { it != model } + listOfNotNull(model.takeIf { on })
        store.edit(id) { it.copy(models = next) }
        send(models = true) { it.setProviderModels(id, next) }
    }

    fun addModel() {
        val m = newModel.trim()
        newModel = ""
        val cur = p ?: return
        if (m.isEmpty() || cur.modelRows.any { it.id == m }) return
        val available = cur.available + JsonValue.of("id" to m, "name" to m, "isManual" to true)
        val enabled = cur.models + m
        store.edit(id) { it.copy(available = available, models = enabled) }
        send(models = true) { it.setProviderModels(id, enabled, available) }
    }

    fun removeModel(model: String) {
        val cur = p ?: return
        val available = cur.available.filter { it["id"]?.string != model }
        val enabled = cur.models.filter { it != model }
        store.edit(id) { it.copy(available = available, models = enabled) }
        send(models = true) { it.setProviderModels(id, enabled, available) }
    }

    SettingsPageScaffold(p?.name ?: "") {
        if (p == null) {
            if (store.failure == null) Box(Modifier.fillMaxWidth().padding(24.dp), contentAlignment = Alignment.Center) { Spinner() }
            return@SettingsPageScaffold
        }
        if (!p.isPlugin) {
            IosSection {
                IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                    T("Enabled", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(p.enabled, { on ->
                        Haptics.selection()
                        store.edit(id) { it.copy(enabled = on) }
                        send(models = true) { it.updateProvider(id, "enabled" to on) }
                    })
                }
            }
        }
        if (!p.isPlugin && !p.isACP) {
            IosSection {
                val keyPrompt = if (p.hasKey) (if (p.keyHint.isEmpty()) "••••••••" else "••••" + p.keyHint) else "API key"
                SettingsField(key, { key = it }, keyPrompt, secure = true, tag = "provider.apiKey", onDone = ::saveKey)
                val dirty = key.isNotEmpty() || baseURL != p.baseURL
                SettingsField(baseURL, { baseURL = it }, "Base URL", url = true, separator = dirty, onDone = ::saveBaseURL)
                if (dirty) {
                    IosRow(
                        onClick = {
                            if (key.isNotEmpty()) saveKey()
                            if (baseURL != p.baseURL) saveBaseURL()
                        },
                        separator = false,
                    ) { T("Save", IosFont.body, Theme.accent, maxLines = 1) }
                }
            }
        }

        val rows = p.modelRows
        val q = query.trim()
        val shown = if (q.isEmpty()) rows else rows.filter { it.id.contains(q, true) || it.name.orEmpty().contains(q, true) }
        val enabled = p.models.toSet()
        if (rows.size > 8) {
            SearchField(query, { query = it }, "Search models", Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
        }
        val count = rows.count { it.id in enabled }
        IosSection(header = if (rows.isEmpty()) "Models" else "Models ($count/${rows.size})") {
            val actions = q.isEmpty()
            if (shown.isEmpty() && !actions) {
                IosRow(separator = false) { T("No results", IosFont.body, Sys.secondaryLabel) }
            }
            shown.forEachIndexed { i, m ->
                val last = i == shown.size - 1 && !actions
                val row = @Composable {
                    IosRow(
                        Modifier.background(LocalSectionFill.current ?: Theme.Surface.cell),
                        separator = !last,
                        contentPadding = SettingsGrid.controlRowPadding,
                    ) {
                        Column(Modifier.weight(1f)) {
                            T(m.name ?: m.id, IosFont.body, Theme.Text.primary, maxLines = 1)
                            if (m.name != null) T(m.id, IosFont.footnote, Sys.secondaryLabel, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
                        }
                        Spacer(Modifier.width(SettingsGrid.accessoryGapX))
                        IosToggle(m.id in enabled, { setModel(m.id, it) })
                    }
                }
                if (m.manual) SwipeRow(trailing = listOf(SwipeAction("Delete", "trash", Sys.red) { removeModel(m.id) }), always = true) { row() }
                else row()
            }
            if (q.isEmpty()) {
                if (!p.isACP) {
                    IosRow(
                        onClick = {
                            if (busy != null || !online) return@IosRow
                            note = null
                            busy = "fetch"
                            val api = app.api ?: run { busy = null; return@IosRow }
                            app.scope.launch {
                                try {
                                    api.fetchProviderModels(id)?.takeIf { it.isNotEmpty() }?.let { note = it }
                                    failure = null
                                } catch (e: kotlinx.coroutines.CancellationException) {
                                    throw e
                                } catch (e: Throwable) {
                                    failure = ErrorText.of(e, "Failed")
                                }
                                busy = null
                                store.load(app)
                                app.refreshModels()
                            }
                        },
                        separator = !p.isPlugin,
                    ) {
                        T("Fetch models", IosFont.body, if (busy == null && online) Theme.accent else Sys.tertiaryLabel, Modifier.weight(1f), maxLines = 1)
                        if (busy == "fetch") Spinner()
                    }
                }
                if (!p.isPlugin) {
                    IosRow(onClick = { if (online) addingModel = true }, separator = false) {
                        T("Add model…", IosFont.body, if (online) Theme.accent else Sys.tertiaryLabel, maxLines = 1)
                    }
                }
            }
        }

        AdvancedSection(advanced, { advanced = !advanced }) {
            if (p.isCustom) {
                var open by remember { mutableStateOf(false) }
                val format = p.apiFormat.ifEmpty { "openai-chat" }
                Box {
                    IosRow(onClick = { open = true }) {
                        T("API format", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                        T(ProviderAPIFormat.title(format), IosFont.body, Sys.secondaryLabel, maxLines = 1)
                        Spacer(Modifier.width(SettingsGrid.menuGlyphGapX))
                        Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
                    }
                    IosMenu(
                        open, { open = false },
                        ProviderAPIFormat.all.map { (fid, title) ->
                            MenuItem(title, checked = fid == format) {
                                Haptics.selection()
                                store.edit(id) { it.copy(apiFormat = fid) }
                                send { it.updateProvider(id, "apiFormat" to fid) }
                            }
                        },
                        offset = DpOffset(SettingsGrid.rowMenuOffsetX, SettingsGrid.rowMenuOffsetY),
                        alignment = Alignment.TopEnd,
                        width = SettingsGrid.rowMenuW,
                    )
                }
            }
            IosRow(
                onClick = {
                    if (busy != null || !online) return@IosRow
                    val api = app.api ?: return@IosRow
                    busy = "test"
                    note = null
                    app.scope.launch {
                        try {
                            val r = api.testProvider(id, p.models.firstOrNull())
                            if (r.ok) {
                                Haptics.notify(Haptics.Notify.Success)
                                note = r.latencyMs?.let { "Connected · $it ms" } ?: "Connected"
                                failure = null
                            } else {
                                Haptics.notify(Haptics.Notify.Error)
                                failure = r.error
                            }
                        } catch (e: kotlinx.coroutines.CancellationException) {
                            throw e
                        } catch (e: Throwable) {
                            failure = ErrorText.of(e, "Failed")
                        }
                        busy = null
                    }
                },
                separator = !p.isPlugin,
            ) {
                T("Test connection", IosFont.body, if (busy == null && online) Theme.accent else Sys.tertiaryLabel, Modifier.weight(1f), maxLines = 1)
                if (busy == "test") Spinner()
            }
            if (!p.isPlugin) {
                IosRow(onClick = { confirmDelete = true }, separator = false) {
                    T("Delete provider", IosFont.body, Sys.red, maxLines = 1)
                }
            }
        }
        note?.let { IosSection { IosRow(separator = false) { T(it, IosFont.body, Sys.secondaryLabel) } } }
        failure?.let { IosSection { IosRow(separator = false) { T(it, IosFont.body, Theme.Text.destructive) } } }
    }

    if (addingModel) {
        IosAlert(
            title = "Add model",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel) { newModel = ""; addingModel = false },
                AlertButton("Add") { addingModel = false; addModel() },
            ),
            onDismiss = { newModel = ""; addingModel = false },
            field = AlertField("Model ID", newModel, { newModel = it }, autocap = false),
        )
    }
    if (confirmDelete && p != null) {
        IosConfirmationDialog(
            title = "Delete “${p.name}”?",
            buttons = listOf(
                AlertButton("Delete", AlertButton.Role.Destructive) {
                    confirmDelete = false
                    val api = app.api ?: return@AlertButton
                    app.scope.launch {
                        try {
                            api.deleteProvider(id)
                            Haptics.impact()
                            nav?.pop()
                            store.load(app)
                            app.refreshModels()
                        } catch (e: kotlinx.coroutines.CancellationException) {
                            throw e
                        } catch (e: Throwable) {
                            failure = ErrorText.of(e, "Failed")
                        }
                    }
                },
                AlertButton("Cancel", AlertButton.Role.Cancel),
            ),
            onDismiss = { confirmDelete = false },
        )
    }
}

/** Add Provider: which one, its key, and the address where it needs one. */
@Composable
internal fun AddProviderPage(app: AppModel, store: ProvidersStore) {
    val nav = LocalNav.current
    val kinds = remember { ProviderKind.offered(store.list.orEmpty()) }
    var kind by remember { mutableStateOf(kinds.first()) }
    var name by remember { mutableStateOf("") }
    var key by remember { mutableStateOf("") }
    var baseURL by remember { mutableStateOf(kinds.first().baseURL) }
    var apiFormat by remember { mutableStateOf("openai-chat") }
    var busy by remember { mutableStateOf(false) }
    var failure by remember { mutableStateOf<String?>(null) }
    val canAdd = !busy && ProviderKind.canAdd(kind, name, key, baseURL)

    fun add() {
        val api = app.api ?: run { failure = "Not connected"; return }
        val k = kind
        busy = true
        app.scope.launch {
            try {
                api.createProvider(k.createBody(if (k.isCustomKind) name else k.name, key, baseURL, apiFormat))
                Haptics.notify(Haptics.Notify.Success)
                store.load(app)
                nav?.pop()
                app.refreshModels()
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                failure = ErrorText.of(e, "Failed")
            }
            busy = false
        }
    }

    SettingsPageScaffold(
        "Add provider",
        trailing = {
            if (busy) Box(Modifier.size(44.dp), contentAlignment = Alignment.Center) { Spinner() }
            else NavTextButton("Add", prominent = true, enabled = canAdd) { if (canAdd) add() }
        },
    ) {
        IosSection(footer = "Sign-in and command-line providers are set up on your computer.") {
            var open by remember { mutableStateOf(false) }
            Box {
                IosRow(onClick = { open = true }, modifier = Modifier.testTag("addProvider.kind")) {
                    T("Provider", IosFont.body, Theme.Text.primary, maxLines = 1)
                    Spacer(Modifier.width(SettingsGrid.accessoryGapX).weight(1f))
                    T(kind.name, IosFont.body, Sys.secondaryLabel, maxLines = 1)
                    Spacer(Modifier.width(SettingsGrid.menuGlyphGapX))
                    Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
                }
                IosMenu(
                    open, { open = false },
                    kinds.map { k ->
                        MenuItem(k.name, checked = k == kind) {
                            kind = k
                            baseURL = k.baseURL
                            failure = null
                        }
                    },
                    offset = DpOffset(SettingsGrid.rowMenuOffsetX, SettingsGrid.rowMenuOffsetY),
                    alignment = Alignment.TopEnd,
                    width = SettingsGrid.rowMenuW,
                )
            }
            val showKey = !kind.noKey || kind.id == "magpie"
            val showURL = kind.needsBaseURL || kind.baseURL.isNotEmpty()
            if (kind.isCustomKind) SettingsField(name, { name = it }, "Name", words = true, tag = "addProvider.name", separator = showKey || showURL)
            if (showKey) SettingsField(key, { key = it }, if (kind.noKey) "API key (optional)" else "API key", secure = true, tag = "addProvider.apiKey", separator = showURL)
            if (showURL) SettingsField(baseURL, { baseURL = it }, "Base URL", url = true, tag = "addProvider.baseURL", separator = false)
        }
        if (kind.isCustomKind) {
            IosSection {
                var open by remember { mutableStateOf(false) }
                Box {
                    IosRow(onClick = { open = true }, separator = false) {
                        T("API format", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                        T(ProviderAPIFormat.title(apiFormat), IosFont.body, Sys.secondaryLabel, maxLines = 1)
                        Spacer(Modifier.width(SettingsGrid.menuGlyphGapX))
                        Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
                    }
                    IosMenu(
                        open, { open = false },
                        ProviderAPIFormat.all.map { (fid, title) -> MenuItem(title, checked = fid == apiFormat) { apiFormat = fid } },
                        offset = DpOffset(SettingsGrid.rowMenuOffsetX, SettingsGrid.rowMenuOffsetY),
                        alignment = Alignment.TopEnd,
                        width = SettingsGrid.rowMenuW,
                    )
                }
            }
        }
        failure?.let { IosSection { IosRow(separator = false) { T(it, IosFont.body, Theme.Text.destructive) } } }
    }
}

/** A text field filling a row, its prompt shown while empty. */
@Composable
internal fun SettingsField(
    value: String,
    onChange: (String) -> Unit,
    placeholder: String,
    secure: Boolean = false,
    url: Boolean = false,
    words: Boolean = false,
    tag: String? = null,
    separator: Boolean = true,
    onDone: () -> Unit = {},
) {
    IosRow(separator = separator, contentPadding = SettingsGrid.controlRowPadding) {
        BasicTextField(
            value, { onChange(it.replace("\n", "")) },
            Modifier.weight(1f).heightIn(min = 28.dp).let { if (tag != null) it.testTag(tag) else it },
            singleLine = true,
            textStyle = IosFont.body.copy(color = Theme.Text.primary),
            cursorBrush = SolidColor(Theme.accent),
            visualTransformation = if (secure) PasswordVisualTransformation() else VisualTransformation.None,
            keyboardOptions = KeyboardOptions(
                capitalization = if (words) KeyboardCapitalization.Words else KeyboardCapitalization.None,
                autoCorrectEnabled = false,
                keyboardType = when {
                    secure -> KeyboardType.Password
                    url -> KeyboardType.Uri
                    else -> KeyboardType.Text
                },
                imeAction = ImeAction.Done,
            ),
            keyboardActions = KeyboardActions(onDone = { onDone() }),
            decorationBox = { inner ->
                Box(contentAlignment = Alignment.CenterStart) {
                    if (value.isEmpty()) T(placeholder, IosFont.body, Sys.tertiaryLabel, maxLines = 1)
                    inner()
                }
            },
        )
    }
}

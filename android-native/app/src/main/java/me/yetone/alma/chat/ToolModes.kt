package me.yetone.alma.chat

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import me.yetone.alma.agents.PermissionMark
import me.yetone.alma.agents.permissionSymbol
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.rememberMenuToggle
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.shows
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log

/** The permission mode of one of Alma's own chats (server-go
 *  internal/toolapproval/mode.go; iOS's ToolModes.swift): what its tools do
 *  before they run. */
enum class ToolMode(val id: String, private val title: String, private val about: String) {
    Ask("ask", "Ask every time", "Tools ask before they run"),
    Auto("auto", "Auto mode", "Only dangerous commands ask"),
    Bypass("bypass", "Full access", "Nothing asks in this chat");

    val label: String get() = L10n.tr(title)
    val detail: String get() = L10n.tr(about)
    val symbol: String get() = permissionSymbol(id)

    companion object {
        fun of(id: String?): ToolMode? = entries.firstOrNull { it.id == id }
    }
}

/** Called on the main thread only, as the rest of [AppModel]'s state. */
class ToolModes {
    /** [asks]: whether a tool here would ask at all: not with "Auto-approve
     *  all tool requests" on, in a trusted project or a routine's chat. */
    data class Chat(val mode: ToolMode, val asks: Boolean)

    /** What the computer says about one chat, and its default for all. */
    data class Answer(val chat: Chat, val base: ToolMode?, val everything: Boolean = false)

    /** By chat, [NEW_CHAT] for one with no row yet. None: not asked about
     *  yet, or a server older than the modes. */
    var chats by mutableStateOf<Map<String, Chat>>(emptyMap()); private set
    /** The computer's "Default permission mode", which every chat nobody
     *  picked a mode for follows. null: not asked yet, or a server without
     *  it. */
    var base by mutableStateOf<ToolMode?>(null); private set
    /** "Auto-approve all tool requests" is on over there: no chat asks,
     *  whatever its mode. */
    var everything by mutableStateOf(false); private set

    /** The default as Settings shows it; null where there is none to pick. */
    val shownDefault: ToolMode?
        get() = base?.let { if (everything) ToolMode.Bypass else it.takeIf { chats[NEW_CHAT]?.asks == true } }
    /** Goes up with each connection: what is on screen asks again. */
    var connects by mutableIntStateOf(0); private set

    // Changes heard or made, by chat: an answer asked for before one is old.
    private val changes = HashMap<String, Int>()
    private val sending = HashMap<String, Int>()
    private var baseChanges = 0
    private var baseSending = 0
    // Another computer's chats after each clear.
    private var epoch = 0

    private fun changed(id: String): Int = ((changes[id] ?: 0) + 1).also { changes[id] = it }
    private fun put(id: String, chat: Chat?) {
        if (chats[id] != chat) chats = if (chat == null) chats - id else chats + (id to chat)
    }

    fun connected() { connects += 1 }

    /** A dev screen's chat (ALMA_DEV_TOOL_MODE). */
    internal fun devSeed(id: String, mode: ToolMode) = put(id, Chat(mode, asks = true))

    fun clear() {
        epoch += 1
        chats = emptyMap()
        sending.clear()
        base = null
        everything = false
        baseSending = 0
    }

    /** A new chat got its row: shown as before until it is asked about. */
    fun created(id: String) {
        val new = chats[NEW_CHAT] ?: return
        if (chats[id] == null) put(id, new)
    }

    /** A chat's mode changed on the server: here, on the desktop, or by
     *  "Allow in This Chat". */
    fun heard(id: String, mode: ToolMode) {
        changed(id)
        if (sending[id] == null) chats[id]?.let { put(id, it.copy(mode = mode)) }
    }

    /** The default changed on the computer: any chat may follow it, so what
     *  is on screen asks again. */
    fun heardDefault(mode: ToolMode) {
        baseChanges += 1
        if (baseSending == 0) adoptBase(mode)
        connected()
    }

    /** A chat with no row yet has no mode of its own. */
    private fun adoptBase(mode: ToolMode) {
        base = mode
        chats[NEW_CHAT]?.let { put(NEW_CHAT, it.copy(mode = mode)) }
    }

    suspend fun refresh(id: String, api: AlmaApi) {
        val at = epoch
        repeat(3) {
            val seen = changes[id]
            val seenBase = baseChanges
            val answer = runCatching { api.toolMode(id) }.getOrElse { return }
            if (at != epoch) return
            // Set or heard meanwhile: the answer may be from before it.
            if (changes[id] != seen || sending[id] != null || baseChanges != seenBase || baseSending > 0) return@repeat
            base = answer?.base
            everything = answer?.everything == true
            return put(id, answer?.chat)
        }
    }

    /** Shown at once, and put back when the server didn't take it. */
    suspend fun set(id: String, mode: ToolMode, api: AlmaApi) {
        val before = chats[id]
        val at = epoch
        put(id, Chat(mode, before?.asks ?: true))
        val turn = changed(id)
        sending[id] = turn
        try {
            api.setToolMode(id, mode)
        } catch (e: Throwable) {
            if (at == epoch && sending[id] == turn) put(id, before)
            throw e
        } finally {
            changed(id)
            if (at == epoch && sending[id] == turn) sending.remove(id)
        }
    }

    private fun approveAll(on: Boolean) {
        everything = on
        chats[NEW_CHAT]?.let { put(NEW_CHAT, it.copy(asks = !on)) }
    }

    /** As [set], for every chat with no mode of its own. "Auto-approve all"
     *  goes off with it: left on, it would outrank the mode just picked. */
    suspend fun setDefault(mode: ToolMode, api: AlmaApi) {
        val before = base
        val all = everything
        val at = epoch
        baseChanges += 1
        baseSending += 1
        val turn = baseChanges
        adoptBase(mode)
        if (all) approveAll(false)
        try {
            api.setDefaultToolMode(mode, approveAllOff = all)
        } catch (e: Throwable) {
            if (at == epoch && baseChanges == turn && before != null) {
                adoptBase(before)
                if (all) approveAll(true)
            }
            throw e
        } finally {
            if (at == epoch) {
                baseChanges += 1
                baseSending -= 1
                // The chats that follow it are the computer's to say.
                connected()
            }
        }
    }

    companion object {
        const val NEW_CHAT = ""

        /** The chat asked about: one with no row yet has no id there. */
        internal fun key(model: ThreadModel): String =
            if (model.thread == null && model.draftId != null) NEW_CHAT else model.threadId

        /** null where there is nothing to pick: no tool here would ask, or
         *  the computer's Alma has no modes. */
        internal fun of(app: AppModel, model: ThreadModel): ToolMode? {
            if (!app.settings.shows(Feature.PermissionMode) || model.isSideDraft) return null
            val key = key(model)
            val chat = app.toolModes.chats[key]?.takeIf { it.asks } ?: return null
            return if (key == NEW_CHAT) model.startMode ?: chat.mode else chat.mode
        }

        internal fun rows(app: AppModel, model: ThreadModel, now: ToolMode): List<MenuItem> = ToolMode.entries.map { m ->
            MenuItem(m.label, m.symbol, checked = m == now, enabled = app.status.isOnline, subtitle = m.detail) { pick(app, model, m) }
        }

        private fun pick(app: AppModel, model: ThreadModel, mode: ToolMode) {
            Haptics.impact(Haptics.Impact.Medium)
            val id = key(model)
            if (id == NEW_CHAT) { model.startMode = mode; return }
            val api = app.api ?: return
            app.scope.launch {
                runCatching { app.toolModes.set(id, mode, api) }.onFailure {
                    Log.app.error("setToolMode failed: ${it.message}")
                    model.report(it.message ?: "")
                }
            }
        }
    }
}

/** Settings: what a chat does until a mode is picked in it. Not there while
 *  nothing asks anyway, or on a computer without the setting. */
internal fun defaultToolModeShown(app: AppModel): ToolMode? =
    app.toolModes.shownDefault?.takeIf { app.api != null }

internal fun pickDefaultToolMode(app: AppModel, mode: ToolMode) {
    Haptics.selection()
    val api = app.api
    if (api == null || mode == app.toolModes.shownDefault) return
    app.scope.launch {
        runCatching { app.toolModes.setDefault(mode, api) }.onFailure { Log.app.error("default permission mode failed: ${it.message}") }
    }
}

/** Asks for the shown chat's mode, and again when the link comes back. */
@Composable
internal fun ToolModeRefresh(app: AppModel, model: ThreadModel) {
    if (model.isSideDraft) return
    ToolModeRefresh(app, ToolModes.key(model))
}

@Composable
internal fun ToolModeRefresh(app: AppModel, id: String) {
    val online = app.status.isOnline
    LaunchedEffect(id, online, app.toolModes.connects) {
        val api = app.api
        if (online && api != null) app.toolModes.refresh(id, api)
    }
}

/** The composer's shield, there only while the chat doesn't ask every time:
 *  what it may do shows without opening More, and a tap changes it. */
@Composable
internal fun ComposerPermissionButton(app: AppModel, model: ThreadModel, modifier: Modifier = Modifier) {
    val mode = ToolModes.of(app, model)?.takeIf { it != ToolMode.Ask } ?: return
    val menu = rememberMenuToggle()
    Box(modifier) {
        ToolFace(Modifier, L10n.tr("Permission mode") + ", " + mode.label, menu::toggle) { PermissionMark(mode.id, 16.dp) }
        IosMenu(
            menu.open, menu::dismiss, if (menu.open) ToolModes.rows(app, model, mode) else emptyList(),
            offset = aboveTools, alignment = Alignment.BottomStart, focusable = false,
        )
        BackHandler(enabled = menu.open) { menu.dismiss() }
    }
}

/** The chat's mode; null from a server that has none. [ToolModes.NEW_CHAT]
 *  asks for a chat not made yet. */
suspend fun AlmaApi.toolMode(threadId: String): ToolModes.Answer? {
    val path = "/api/handoff/tool-approvals/grants"
    val r = check(backend.get(if (threadId.isEmpty()) path else path + AlmaApi.query("threadId" to threadId)))
    val modes = r.json?.get("modes")?.obj ?: return null
    val base = ToolMode.of(r.json?.get("defaultMode")?.string)
    return ToolModes.Answer(ToolModes.Chat(ToolMode.of(modes[threadId]?.string) ?: base ?: ToolMode.Ask, r.json?.get("asks")?.bool ?: false), base,
        r.json?.get("autoApprove")?.bool == true)
}

suspend fun AlmaApi.setDefaultToolMode(mode: ToolMode, approveAllOff: Boolean = false) {
    val security = if (approveAllOff) JsonValue.of("defaultToolMode" to mode.id, "autoApproveToolRequests" to false)
    else JsonValue.of("defaultToolMode" to mode.id)
    check(backend.put("/api/settings", JsonValue.of("security" to security)))
}

suspend fun AlmaApi.setToolMode(threadId: String, mode: ToolMode) {
    check(backend.put("/api/handoff/tool-approvals/grants", JsonValue.of("threadId" to threadId, "mode" to mode.id)))
}

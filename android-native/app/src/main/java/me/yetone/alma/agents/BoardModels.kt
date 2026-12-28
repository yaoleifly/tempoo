// Boards: herdr chats scheduled from a kanban (docs/board.md). The computer
// moves and starts the cards; the phone shows them, edits them and asks for
// moves. Models, the REST calls and the store the screens read.

package me.yetone.alma.agents

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.DefaultsKeyValue
import me.yetone.alma.support.Iso
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.KeyValue
import java.net.URLEncoder
import java.time.Instant

enum class BoardColumn(val raw: String, val title: String) {
    Todo("todo", "To do"), Doing("doing", "In progress"), Review("review", "Review"), Done("done", "Done");

    companion object {
        fun of(raw: String?): BoardColumn = entries.firstOrNull { it.raw == raw } ?: Todo
    }
}

data class BoardCounts(val todo: Int = 0, val doing: Int = 0, val review: Int = 0, val done: Int = 0, val needsYou: Int = 0) {
    operator fun get(c: BoardColumn): Int = when (c) {
        BoardColumn.Todo -> todo
        BoardColumn.Doing -> doing
        BoardColumn.Review -> review
        BoardColumn.Done -> done
    }

    companion object {
        fun from(j: JsonValue?): BoardCounts = BoardCounts(
            j?.get("todo")?.int ?: 0, j?.get("doing")?.int ?: 0, j?.get("review")?.int ?: 0,
            j?.get("done")?.int ?: 0, j?.get("needsYou")?.int ?: 0,
        )

        fun of(cards: List<BoardCard>) = BoardCounts(
            cards.count { it.column == BoardColumn.Todo }, cards.count { it.column == BoardColumn.Doing },
            cards.count { it.column == BoardColumn.Review }, cards.count { it.column == BoardColumn.Done },
            cards.count { it.needsYou },
        )
    }
}

// Board issue sync (X: @JonahFu): a board takes its repo's GitHub or Gitea
// issues as To do cards and closes them when their cards reach Done
// (docs/board.md, Issues). The computer runs `gh`/`gt`/`tea`; the phone
// switches it on and shows the links.

/** A GitHub or Gitea repo: the board folder's git remote. */
data class IssueRemote(val provider: String, val host: String, val repo: String) {
    companion object {
        fun from(j: JsonValue?): IssueRemote? {
            val repo = j?.get("repo")?.string?.takeIf { it.isNotBlank() } ?: return null
            return IssueRemote(j["provider"]?.string ?: "github", j["host"]?.string ?: "", repo)
        }
    }
}

/** A board's issue sync: its repo, the label it takes (null: every open
 *  issue) and whether a card reaching Done closes its issue. */
data class BoardIssues(val remote: IssueRemote, val label: String? = null, val close: Boolean = true) {
    companion object {
        fun from(j: JsonValue?): BoardIssues? {
            val remote = IssueRemote.from(j) ?: return null
            return BoardIssues(remote, j?.get("label")?.string?.trim()?.takeIf { it.isNotEmpty() }, j?.get("close")?.bool != false)
        }

        /** The PATCH value that turns sync on, or updates it. */
        fun patch(label: String, close: Boolean): Map<String, Any?> = mapOf("label" to label.trim(), "close" to close)
    }
}

/** The issue a card came from, or was opened from it. */
data class CardIssue(val remote: IssueRemote, val number: Int, val url: String, val closed: Boolean = false) {
    companion object {
        fun from(j: JsonValue?): CardIssue? {
            val remote = IssueRemote.from(j) ?: return null
            val number = j?.get("number")?.int?.takeIf { it > 0 } ?: return null
            return CardIssue(remote, number, j["url"]?.string ?: "", j["closed"]?.bool ?: false)
        }
    }
}

// Board project sync (X: @JonahFu): a board follows one GitHub Project or
// Gitea project board, its cards moving with their items' Status both ways
// (docs/board.md, Projects). The computer runs `gh`/`gt`; the phone links a
// project, adds a card to it and shows why a sync failed.

/** The project a board syncs with. `field` and `map` are the CLI's. */
data class BoardProjectSync(
    val provider: String,
    val host: String,
    val owner: String,
    val number: Int,
    val repo: String? = null,
    val title: String? = null,
) {
    /** The project as the picker lists it. */
    val project: BoardProject get() = BoardProject(owner, number, title ?: "", repo)

    companion object {
        fun from(j: JsonValue?): BoardProjectSync? {
            val owner = j?.get("owner")?.string?.takeIf { it.isNotBlank() } ?: return null
            val number = j["number"]?.int?.takeIf { it > 0 } ?: return null
            return BoardProjectSync(
                j["provider"]?.string ?: "github", j["host"]?.string ?: "", owner, number,
                j["repo"]?.string?.takeIf { it.isNotBlank() }, j["title"]?.string?.trim()?.takeIf { it.isNotEmpty() },
            )
        }
    }
}

/** A project the board's owner has: `GET /api/boards/:id/projects`. */
data class BoardProject(
    val owner: String,
    val number: Int,
    val title: String,
    val repo: String? = null,
    val url: String? = null,
    val closed: Boolean = false,
) {
    /** owner/number, or owner/repo/number for a Gitea repo's own project
     *  (`repo` comes as owner/repo). */
    val ref: String
        get() = when {
            repo == null -> "$owner/$number"
            '/' in repo -> "$repo/$number"
            else -> "$owner/$repo/$number"
        }

    /** The same project as [link], whatever their titles say. */
    fun isLinked(link: BoardProjectSync?): Boolean =
        link != null && link.owner.equals(owner, ignoreCase = true) && link.number == number && (link.repo ?: "").equals(repo ?: "", ignoreCase = true)

    /** The PATCH value that links it. */
    val patch: Map<String, Any?>
        get() = buildMap {
            put("owner", owner)
            put("number", number)
            repo?.let { put("repo", it) }
            put("title", title)
        }

    companion object {
        fun from(j: JsonValue?): BoardProject? {
            val owner = j?.get("owner")?.string?.takeIf { it.isNotBlank() } ?: return null
            val number = j["number"]?.int?.takeIf { it > 0 } ?: return null
            return BoardProject(
                owner, number, j["title"]?.string?.trim() ?: "", j["repo"]?.string?.takeIf { it.isNotBlank() },
                j["url"]?.string?.takeIf { it.isNotBlank() }, j["closed"]?.bool ?: false,
            )
        }
    }
}

/** A card's item in its board's project; `status` is the option both sides
 *  last agreed on. */
data class CardItem(val id: String, val status: String? = null) {
    companion object {
        fun from(j: JsonValue?): CardItem? {
            val id = j?.get("id")?.string?.takeIf { it.isNotEmpty() } ?: return null
            return CardItem(id, j["status"]?.string?.takeIf { it.isNotEmpty() })
        }
    }
}

/** The agents a board can start. Absent = the user's coding agent setting. */
val BoardAgents = listOf(AgentKind.Claude, AgentKind.Codex, AgentKind.Pi)

data class Board(
    val id: String,
    val name: String,
    val workspace: String? = null,
    val cwd: String? = null,
    val agent: AgentKind? = null,
    /** The model its cards start on (`--model`); null = the agent's own default. */
    val model: String? = null,
    val parallel: Int = 0,
    val follow: Boolean = false,
    val counts: BoardCounts = BoardCounts(),
    val updatedAt: Instant? = null,
    /** The project folder whose `.alma/boards.json` keeps the board; null =
     *  kept only in Alma's own boards.json. */
    val projectDir: String? = null,
    /** Its issue sync; null = off. */
    val issues: BoardIssues? = null,
    /** The repo whose issues it can sync; null when its folder has none. */
    val issueRemote: IssueRemote? = null,
    /** Why the last sync failed, with the command that fixes it. */
    val issuesError: String? = null,
    /** The project it syncs with; null = none. */
    val projectSync: BoardProjectSync? = null,
    /** Why the last project sync failed, with the command that fixes it. */
    val projectSyncError: String? = null,
    /** The folder [workspace] had when it was picked: two can share a name. */
    val workspaceFolder: String? = null,
) {
    /** "Sync with Project" shows where "Sync issues" does, and wherever a
     *  board is linked already (to unlink it). */
    val canSyncProject: Boolean get() = issueRemote != null || projectSync != null

    /** Why its syncs failed, issues first: a quiet line each. */
    val syncErrors: List<String> get() = listOfNotNull(issuesError, projectSyncError).distinct()

    companion object {
        fun from(j: JsonValue?): Board? {
            val id = j?.get("id")?.string ?: return null
            return Board(
                id, j["name"]?.string ?: id,
                j["workspace"]?.string?.takeIf { it.isNotBlank() }, j["cwd"]?.string?.takeIf { it.isNotBlank() },
                AgentKind.of(j["agent"]?.string), j["model"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                j["parallel"]?.int ?: 0, j["follow"]?.bool ?: false,
                BoardCounts.from(j["counts"]), Iso.parse(j["updatedAt"]?.string),
                j["projectDir"]?.string?.takeIf { it.isNotBlank() },
                BoardIssues.from(j["issues"]), IssueRemote.from(j["issueRemote"]),
                j["issuesError"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                BoardProjectSync.from(j["projectSync"]),
                j["projectSyncError"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                j["workspaceFolder"]?.string?.takeIf { it.isNotBlank() },
            )
        }
    }
}

/** herdr's live status of a card's pane, or Gone once the pane is closed. */
enum class BoardChatStatus(val raw: String) {
    Working("working"), Blocked("blocked"), Done("done"), Idle("idle"), Unknown("unknown"), Gone("gone");

    companion object {
        fun of(raw: String?): BoardChatStatus = entries.firstOrNull { it.raw == raw } ?: Unknown
    }
}

data class BoardChat(
    val paneId: String,
    val workspaceId: String?,
    val workspace: String?,
    val agent: AgentKind?,
    val status: BoardChatStatus,
    val title: String?,
) {
    companion object {
        fun from(j: JsonValue?): BoardChat? {
            val pane = j?.get("paneId")?.string ?: return null
            return BoardChat(
                pane, j["workspaceId"]?.string, j["workspace"]?.string, AgentKind.of(j["agent"]?.string),
                BoardChatStatus.of(j["status"]?.string), j["title"]?.string?.trim()?.takeIf { it.isNotEmpty() },
            )
        }
    }
}

/** A file on a card (docs/board.md, Attachments). It lives on the computer
 *  the server runs on; the phone only shows it, fetched through the backend:
 *  a thumbnail for an image, the file itself to open. */
data class BoardAttachment(
    val id: String,
    val name: String,
    /** Where it is on the server's computer (what the card's chat opens). */
    val path: String = "",
    val isImage: Boolean = false,
    val bytes: Long = 0,
    val mime: String? = null,
) {
    /** "1.2 MB". */
    val size: String get() = me.yetone.alma.support.ByteCount.file(bytes)

    companion object {
        fun from(j: JsonValue?): BoardAttachment? {
            val id = j?.get("id")?.string ?: return null
            return BoardAttachment(
                id, j["name"]?.string ?: "", j["path"]?.string ?: "", j["kind"]?.string == "image",
                j["bytes"]?.long ?: 0, j["mime"]?.string?.takeIf { it.isNotBlank() },
            )
        }

        /** Where a card's file is fetched: the file, or a JPEG of an image
         *  whose long side is at most [thumb] (256, 512 or 1024). */
        fun route(card: String, attachment: String, thumb: Int? = null): String =
            "/api/boards/cards/${enc(card)}/attachments/${enc(attachment)}" + (thumb?.let { "?thumb=$it" } ?: "")
    }
}

data class BoardCard(
    val id: String,
    val boardId: String,
    val title: String,
    val body: String = "",
    val column: BoardColumn = BoardColumn.Todo,
    val order: Double = 0.0,
    val workspace: String? = null,
    val cwd: String? = null,
    val agent: AgentKind? = null,
    /** The model its chat starts on (`--model`); null = board's model or agent default. */
    val model: String? = null,
    val chat: BoardChat? = null,
    val needsYou: Boolean = false,
    val lastReply: String? = null,
    val error: String? = null,
    val updatedAt: Instant? = null,
    /** Oldest first; empty from a computer whose Alma predates them. */
    val attachments: List<BoardAttachment> = emptyList(),
    val issue: CardIssue? = null,
    /** Its item in the board's project; null = not in it. */
    val item: CardItem? = null,
    /** Put on the board from an agent chat that was already running (Sync
     *  from Agents), not started by it. */
    val tracked: Boolean = false,
    /** The thinking level its agent starts on; null = the agent's or model's own. */
    val reasoningEffort: String? = null,
    val workspaceFolder: String? = null,
) {
    /** The pane to open, unless it was closed. */
    val openPane: String? get() = chat?.takeIf { it.status != BoardChatStatus.Gone }?.paneId

    /** "Add to Project": the board syncs with one and the card isn't in it. */
    fun canAddToProject(board: Board?): Boolean = board?.projectSync != null && item == null

    companion object {
        fun from(j: JsonValue?): BoardCard? {
            val id = j?.get("id")?.string ?: return null
            return BoardCard(
                id, j["boardId"]?.string ?: "", j["title"]?.string ?: "", j["body"]?.string ?: "",
                BoardColumn.of(j["column"]?.string), j["order"]?.double ?: 0.0,
                j["workspace"]?.string?.takeIf { it.isNotBlank() }, j["cwd"]?.string?.takeIf { it.isNotBlank() },
                AgentKind.of(j["agent"]?.string), j["model"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                BoardChat.from(j["chat"]), j["needsYou"]?.bool ?: false,
                j["lastReply"]?.string?.trim()?.takeIf { it.isNotEmpty() }, j["error"]?.string?.takeIf { it.isNotBlank() },
                Iso.parse(j["updatedAt"]?.string),
                j["attachments"]?.array?.mapNotNull { BoardAttachment.from(it) } ?: emptyList(),
                CardIssue.from(j["issue"]), CardItem.from(j["item"]),
                j["tracked"]?.bool ?: false,
                j["reasoningEffort"]?.string?.trim()?.takeIf { it.isNotEmpty() },
                j["workspaceFolder"]?.string?.takeIf { it.isNotBlank() },
            )
        }
    }
}

data class BoardDetail(val board: Board, val cards: List<BoardCard>) {
    fun cards(c: BoardColumn): List<BoardCard> = cards.filter { it.column == c }.sortedBy { it.order }

    /** [card] put in its column at [index] (null: the bottom), as the
     *  computer will once it answers. */
    fun moving(card: BoardCard, to: BoardColumn, index: Int? = null): BoardDetail {
        val others = cards(to).filter { it.id != card.id }
        val at = (index ?: others.size).coerceIn(0, others.size)
        val placed = others.toMutableList().apply { add(at, card.copy(column = to)) }
            .mapIndexed { i, c -> c.copy(order = i.toDouble()) }
        val rest = cards.filter { it.column != to && it.id != card.id }
        val all = rest + placed
        return copy(cards = all, board = board.copy(counts = BoardCounts.of(all)))
    }

    fun replacing(card: BoardCard): BoardDetail {
        val all = if (cards.any { it.id == card.id }) cards.map { if (it.id == card.id) card else it } else cards + card
        return copy(cards = all, board = board.copy(counts = BoardCounts.of(all)))
    }

    fun removing(id: String): BoardDetail {
        val all = cards.filter { it.id != id }
        return copy(cards = all, board = board.copy(counts = BoardCounts.of(all)))
    }
}

/** Model validation and inheritance for boards and cards (matching
 *  `server-go/internal/board/board.go`'s `modelOf` and `CardModel`). */
object BoardModelRules {
    /** Matches server `modelMax = 100`. */
    const val MAX_LENGTH = 100

    /** Whether [raw] is a single model identifier accepted by the board API
     *  (trimmed non-empty, <= 100 chars, no leading `-`, no whitespace/controls). */
    fun validModel(raw: String): Boolean {
        val s = raw.trim()
        return s.isNotEmpty() && s.length <= MAX_LENGTH && !s.startsWith("-") && s.none { it.isWhitespace() || it.isISOControl() }
    }

    /** Trims [raw]; returns null when blank. */
    fun normalize(raw: String): String? = raw.trim().takeIf { it.isNotEmpty() }

    /** Which agent's models to fetch for a card (`""` = computer's default coding agent). */
    fun effectiveAgent(card: AgentKind?, board: AgentKind?): String = (card ?: board)?.raw ?: ""

    /** Whether a card runs the board's agent (so leaving model blank inherits `board.model`). */
    fun inheritsBoard(cardAgent: AgentKind?, boardAgent: AgentKind?): Boolean = cardAgent == null || cardAgent == boardAgent

    /** The model a card inherits when its own model is unset: the board's
     *  model while the card runs the board's agent, else null. */
    fun inheritedModel(cardAgent: AgentKind?, board: Board?): String? =
        if (board != null && inheritsBoard(cardAgent, board.agent)) board.model else null

    /** The folder a form's agent would start in: the place it names, else its
     *  board's. "" when that isn't known. One inside WSL has the distro's
     *  agents and models, not Windows' (Discord: jym, krin). */
    fun folder(workspace: String, cwd: String, board: Board?, snapshot: HerdrSnapshot): String {
        val place = normalize(workspace) ?: normalize(cwd)
            ?: board?.let { normalize(place(it.workspace, it.workspaceFolder)) } ?: board?.cwd?.let(::normalize) ?: return ""
        val (name, kept) = split(placeNow(place, snapshot))
        val ws = snapshot.workspaces.firstOrNull { (it.label == name || it.id == name) && (kept.isEmpty() || it.folder == kept) }
        val folder = if (ws != null) snapshot.workspaceFolder(ws).orEmpty() else kept.ifEmpty { name }
        return folder.takeIf { absolute.containsMatchIn(it) }.orEmpty()
    }

    // Two workspaces can share a name, so a form keeps the one picked as its
    // name with the folder it has, on a second line.

    fun place(workspace: String?, folder: String?): String = when {
        workspace.isNullOrBlank() -> ""
        folder.isNullOrBlank() -> workspace.trim()
        else -> workspace.trim() + "\n" + folder.trim()
    }

    fun split(place: String): Pair<String, String> = place.substringBefore('\n').trim() to place.substringAfter('\n', "").trim()

    /** The place as the list has it: a workspace set by its name alone, or
     *  its id, is the open one it names. */
    fun placeNow(place: String, snapshot: HerdrSnapshot): String {
        if (place.isBlank() || '\n' in place) return place
        snapshot.workspaces.firstOrNull { it.id == place }?.let { return place(it.label, it.folder) }
        val named = snapshot.workspaces.filter { it.label == place }.map { place(it.label, it.folder) }.distinct()
        return named.singleOrNull() ?: place // more: which one isn't known
    }

    /** The computer's workspaces to pick from, place to title; those that
     *  share a name say their folder too. */
    fun places(snapshot: HerdrSnapshot): List<Pair<String, String>> {
        val all = snapshot.workspaces.filter { it.label.isNotBlank() }.distinctBy { place(it.label, it.folder) }
        return all.map { w ->
            val short = w.shortFolder?.takeIf { all.count { it.label == w.label } > 1 }
            place(w.label, w.folder) to (if (short != null) "${w.label} · $short" else w.label)
        }
    }

    /** What a request says for a place; a null clears it. */
    fun fields(place: String): Map<String, Any?> {
        val (name, folder) = split(place)
        return buildMap {
            put("workspace", name.ifEmpty { null })
            if (folder.isNotEmpty()) put("workspaceFolder", folder)
        }
    }

    /** As its computer names it: `/…`, a Windows drive, a WSL share. */
    private val absolute = Regex("""^(/|\\\\|[A-Za-z]:[\\/])""")

    /** Summary shown on the form's Model row. */
    fun displayName(model: String, inheritedModel: String?, inheritLabel: String, catalog: AgentLaunchCatalog?): String {
        val m = normalize(model)
        if (m != null) return catalog?.name(m) ?: m
        val inh = inheritedModel?.trim()?.takeIf { it.isNotEmpty() }
        if (inh != null) return "$inheritLabel · ${catalog?.name(inh) ?: inh}"
        return inheritLabel
    }

    /** Title of the default (unset) row inside the model picker. */
    fun defaultRowLabel(inheritedModel: String?, inheritLabel: String, catalog: AgentLaunchCatalog?): String {
        val inh = inheritedModel?.trim()?.takeIf { it.isNotEmpty() }
        if (inh != null) return "$inheritLabel · ${catalog?.name(inh) ?: inh}"
        val cur = catalog?.current?.model?.trim()?.takeIf { it.isNotEmpty() }
        if (cur != null) return "$inheritLabel · ${catalog.name(cur)}"
        return inheritLabel
    }
}

/**
 * What the computer's Alma adds under a card's task when it starts the
 * card's chat or sends it more work: the board and column, the cards beside
 * it and the `alma board` commands. The agent reads it; the person sees their
 * own words, the rest folded under the bubble.
 */
object BoardContext {
    const val MARKER = "\n\n---\n[Board context]"

    /** The text before the marker, and what follows it (null when there's none). */
    fun split(text: String): Pair<String, String?> {
        val at = text.indexOf(MARKER)
        if (at < 0) return text to null
        val context = text.substring(at + MARKER.length).trim()
        return text.substring(0, at) to context.ifEmpty { null }
    }
}

/** A chat started from a card: the card and its board. */
data class PaneBoard(val card: BoardCard, val board: Board)

/** A card the computer saved, and why it could not start it, if it couldn't
 *  (the card is back in To do then). */
data class CardResult(val card: BoardCard, val error: String?)

/** What Sync from Agents did (`POST /api/boards/:id/gather`, X: @Orz_C):
 *  the board after, the cards new on it, the chat sent to word them, and why
 *  that chat couldn't be sent (the cards still came). */
data class BoardGather(
    val board: Board?,
    val added: Int = 0,
    val cards: List<String> = emptyList(),
    val paneId: String? = null,
    val error: String? = null,
) {
    companion object {
        fun from(j: JsonValue): BoardGather {
            val err = j["error"]
            return BoardGather(
                Board.from(j["board"]), j["added"]?.int ?: 0,
                j["cards"]?.array?.mapNotNull { it.string } ?: emptyList(),
                j["paneId"]?.string?.takeIf { it.isNotBlank() },
                (err?.get("message")?.string ?: err?.string)?.takeIf { it.isNotBlank() },
            )
        }
    }
}

// MARK: - REST

private fun enc(s: String) = URLEncoder.encode(s, "UTF-8").replace("+", "%20")

/** The board routes answer `{ error: { code, message } }`, sometimes with a
 *  200 (herdr refused), which `check` would take for success. */
private fun boardCheck(r: HttpResponse): JsonValue {
    val j = r.json
    val err = j?.get("error")
    val message = err?.get("message")?.string ?: err?.string
    if (!r.isOK) throw ApiError(r.status, message ?: "HTTP ${r.status}")
    if (j == null) throw ApiError(r.status, "HTTP ${r.status}")
    if (message != null && j["card"] == null && j["board"] == null) throw ApiError(r.status, message)
    return j
}

private fun cardResult(j: JsonValue): CardResult {
    val card = BoardCard.from(j["card"]) ?: throw ApiError(200, "No card in the answer")
    val err = j["error"]
    return CardResult(card, err?.get("message")?.string ?: err?.string)
}

private suspend fun AlmaApi.json(method: String, path: String, body: JsonValue) =
    backend.request(method, path, mapOf("content-type" to "application/json"), body.encoded())

/** The computer's Alma predates boards: the 404 of a route it doesn't have
 *  (the board routes' own 404s carry an error code), or a page that isn't a
 *  board list. Anything else that fails says nothing about boards. */
class BoardsUnsupported : Exception("No boards on this computer")

suspend fun AlmaApi.boards(): List<Board> {
    val r = backend.get("/api/boards")
    val j = r.json
    if (r.status == 404 && j?.get("error")?.get("code")?.string == null) throw BoardsUnsupported()
    if (r.isOK && (j == null || (j["boards"] == null && j["error"] == null))) throw BoardsUnsupported()
    val list = boardCheck(r)["boards"]?.array ?: throw ApiError(r.status, "Not a board list")
    return list.mapNotNull { Board.from(it) }
}

suspend fun AlmaApi.board(id: String): BoardDetail {
    val j = boardCheck(backend.get("/api/boards/${enc(id)}"))
    val board = Board.from(j["board"]) ?: throw ApiError(404, "Board not found")
    return BoardDetail(board, j["cards"]?.array?.mapNotNull { BoardCard.from(it) } ?: emptyList())
}

/** Fields of a board to save: name, workspace, workspaceFolder, cwd, agent, parallel, follow,
 *  project (true = keep it in its project's `.alma/boards.json`). A null
 *  clears it. */
suspend fun AlmaApi.createBoard(fields: Map<String, Any?>): Board =
    Board.from(boardCheck(json("POST", "/api/boards", JsonValue.wrap(fields)))["board"]) ?: throw ApiError(200, "No board in the answer")

suspend fun AlmaApi.updateBoard(id: String, fields: Map<String, Any?>): Board =
    Board.from(boardCheck(json("PATCH", "/api/boards/${enc(id)}", JsonValue.wrap(fields)))["board"]) ?: throw ApiError(200, "No board in the answer")

suspend fun AlmaApi.deleteBoard(id: String) { boardCheck(backend.delete("/api/boards/${enc(id)}")) }

suspend fun AlmaApi.addCard(boardId: String, fields: Map<String, Any?>): CardResult =
    cardResult(boardCheck(json("POST", "/api/boards/${enc(boardId)}/cards", JsonValue.wrap(fields))))

/** title, body, column, index, workspace, workspaceFolder, cwd, agent, model. */
suspend fun AlmaApi.updateCard(id: String, fields: Map<String, Any?>): CardResult =
    cardResult(boardCheck(json("PATCH", "/api/boards/cards/${enc(id)}", JsonValue.wrap(fields))))

/** The models [agent] (empty = computer's default coding agent) can start on
 *  here, in [cwd] where it is known (`GET /api/herdr/models?agent=`); null when
 *  unreachable or unsupported. */
suspend fun AlmaApi.boardModels(agent: String, cwd: String = ""): AgentLaunchCatalog? {
    val path = "/api/herdr/models?agent=" + enc(agent) + if (cwd.isEmpty()) "" else "&cwd=" + enc(cwd)
    val r = try { backend.get(path) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (_: Throwable) { null }
    if (r == null || !r.isOK) return null
    return AgentLaunchCatalog.decode(r.json)
}

suspend fun AlmaApi.deleteCard(id: String) { boardCheck(backend.delete("/api/boards/cards/${enc(id)}")) }

suspend fun AlmaApi.runCard(id: String): CardResult =
    cardResult(boardCheck(json("POST", "/api/boards/cards/${enc(id)}/run", JsonValue.of())))

suspend fun AlmaApi.sendCard(id: String, text: String): CardResult =
    cardResult(boardCheck(json("POST", "/api/boards/cards/${enc(id)}/send", JsonValue.of("text" to text))))

/** Syncs the board's issues now: the board as it is after (its
 *  `issuesError` says why a sync failed). */
suspend fun AlmaApi.syncIssues(boardId: String): Board =
    Board.from(boardCheck(json("POST", "/api/boards/${enc(boardId)}/issues/sync", JsonValue.of()))["board"])
        ?: throw ApiError(200, "No board in the answer")

/** Sync from Agents (X: @Orz_C): every agent chat no card holds becomes a
 *  card on the board, and a chat is sent to word them. */
suspend fun AlmaApi.gather(boardId: String): BoardGather =
    BoardGather.from(boardCheck(json("POST", "/api/boards/${enc(boardId)}/gather", JsonValue.of())))

/** Opens an issue from the card (its title and body) and links the two. */
suspend fun AlmaApi.createIssue(cardId: String): BoardCard =
    BoardCard.from(boardCheck(json("POST", "/api/boards/cards/${enc(cardId)}/issue", JsonValue.of()))["card"])
        ?: throw ApiError(200, "No card in the answer")

/** The projects the board's repo owner has, to link one. */
suspend fun AlmaApi.boardProjects(boardId: String): List<BoardProject> {
    val j = boardCheck(backend.get("/api/boards/${enc(boardId)}/projects"))
    val list = j["projects"]?.array ?: throw ApiError(200, "Not a project list")
    return list.mapNotNull { BoardProject.from(it) }
}

/** Syncs the board with its project now: the board as it is after (its
 *  `projectSyncError` says why a sync failed). */
suspend fun AlmaApi.syncProject(boardId: String): Board =
    Board.from(boardCheck(json("POST", "/api/boards/${enc(boardId)}/project/sync", JsonValue.of()))["board"])
        ?: throw ApiError(200, "No board in the answer")

/** Adds the card to its board's project, at its column's status. */
suspend fun AlmaApi.addToProject(cardId: String): BoardCard =
    BoardCard.from(boardCheck(json("POST", "/api/boards/cards/${enc(cardId)}/item", JsonValue.of()))["card"])
        ?: throw ApiError(200, "No card in the answer")

/** The card whose chat is [pane], and its board; null when the pane isn't a
 *  card's, or the computer's Alma predates the lookup (404). */
suspend fun AlmaApi.boardByPane(pane: String): PaneBoard? {
    val j = try {
        boardCheck(backend.get("/api/boards/by-pane/${enc(pane)}"))
    } catch (e: ApiError) {
        if (e.status == 404) return null
        throw e
    }
    val card = BoardCard.from(j["card"]) ?: return null
    val board = Board.from(j["board"]) ?: return null
    return PaneBoard(card, board)
}

// MARK: - Store

/**
 * The boards of the computer the agents list shows, refetched on
 * `board_changed`. [supported] is that computer's last answer, this launch
 * or an earlier one (kept per pairing in [memory]): null until it ever
 * answered, false when it has no boards API (an older desktop), and the
 * Boards entry is hidden only then. A fetch that fails (the link still
 * coming up, a relay hiccup) changes nothing, and is asked again
 * ([probe]) (X: @JonahFu). Port of iOS BoardStore.
 */
class BoardStore(private val scope: CoroutineScope, private val memory: KeyValue? = DefaultsKeyValue) {
    /** Whose boards these are: null for the computer on screen, else a
     *  paired computer's id (HerdrScope), the one the agents list shows. */
    var computer by mutableStateOf<String?>(null); private set
    var boards by mutableStateOf<List<Board>>(emptyList()); private set
    var supported by mutableStateOf<Boolean?>(null); private set
    /** How many boards it has: the list once fetched, else what it had last time. */
    var knownCount by mutableStateOf<Int?>(null); private set
    /** The pairing whose answers are kept. */
    private var pairing: String? = null
    /** The boards shown, kept so a board opens on what it had. */
    val details = mutableStateMapOf<String, BoardDetail>()
    /** Bumped per board on each `board_changed`; screens refetch on it. */
    val revisions = mutableStateMapOf<String, Int>()
    /** Each herdr pane started from a card: the card and its board, as last
     *  looked up (a pane known not to be a card's is absent). */
    val panes = mutableStateMapOf<String, PaneBoard>()
    /** Cached `GET /api/herdr/models?agent=` catalogs for the current computer,
     *  by agent raw value (`""` = the computer's default coding agent) and folder. */
    val models = mutableStateMapOf<Pair<String, String>, AgentLaunchCatalog>()
    /** What [agent] can start on in [cwd] ("" = no folder known), once asked. */
    fun launch(agent: String, cwd: String = ""): AgentLaunchCatalog? = models[agent to cwd]
    /** Bumped on every `board_changed`, so an open chat looks its card up again. */
    var revision by mutableIntStateOf(0); private set
    private var listJob: Job? = null

    fun revision(id: String): Int = revisions[id] ?: 0

    companion object {
        /** Waits between asks that found no answer: the link coming up after
         *  a launch or a reconnect takes seconds, a relay route longer. */
        val RETRIES = listOf(2_000L, 5_000L, 15_000L, 30_000L, 60_000L)

        fun memoryKey(pairing: String) = "boards.known.$pairing"
    }

    /** The boards of [computer] (null: the one on screen), whose pairing is
     *  [pairing]: another computer's list is dropped, and what this one said
     *  last time stands until it answers again. */
    fun show(computer: String?, pairing: String?) {
        if (computer == this.computer && pairing == this.pairing) return
        listJob?.cancel()
        this.computer = computer
        this.pairing = pairing
        boards = emptyList()
        details.clear()
        revisions.clear()
        models.clear()
        val kept = pairing?.let { memory?.get(memoryKey(it))?.toIntOrNull() }
        supported = kept?.let { it >= 0 }
        knownCount = kept?.takeIf { it >= 0 }
    }

    /** -1: no boards on this computer's Alma; else how many it has. */
    private fun remember(value: Int) {
        val p = pairing ?: return
        memory?.set(memoryKey(p), value.toString())
    }

    enum class Answer {
        /** The list came. */
        Boards,
        /** The computer's Alma predates boards. */
        Unsupported,
        /** No answer (no link yet, a relay hiccup, a timeout): ask again. */
        Unreachable,
    }

    suspend fun refreshList(api: AlmaApi?): Answer {
        api ?: return Answer.Unreachable
        val asked = computer to pairing
        return try {
            val list = api.boards()
            // The list moved to another computer meanwhile.
            if (asked != computer to pairing) return Answer.Unreachable
            boards = list
            supported = true
            knownCount = list.size
            remember(list.size)
            Answer.Boards
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: BoardsUnsupported) {
            if (asked != computer to pairing) return Answer.Unreachable
            supported = false
            knownCount = null
            remember(-1)
            Answer.Unsupported
        } catch (_: Throwable) {
            // Unreachable for now (or a server error): say nothing new about it.
            Answer.Unreachable
        }
    }

    fun refresh(api: AlmaApi?, delayMs: Long = 0) {
        api ?: return
        listJob?.cancel()
        listJob = scope.launch {
            if (delayMs > 0) delay(delayMs)
            refreshList(api)
        }
    }

    /** Asks for the list until the computer answers, either way: an ask
     *  that failed is made again after each of [retries] (ms), with the
     *  computer's client read afresh (the link may have been dialled again). */
    suspend fun probe(retries: List<Long> = RETRIES, api: () -> AlmaApi?) {
        if (refreshList(api()) != Answer.Unreachable) return
        for (wait in retries) {
            delay(wait)
            if (refreshList(api()) != Answer.Unreachable) return
        }
    }

    /** `board_changed`: a null id means the list changed. [computer] is whose
     *  word it is (null: the one on screen); another computer's says nothing
     *  about the boards shown. Asked about even before the computer has
     *  answered: one that broadcasts boards has them. */
    fun changed(boardId: String?, api: AlmaApi?, computer: String? = null) {
        revision++
        if (computer != this.computer) return
        if (boardId != null) revisions[boardId] = revision(boardId) + 1
        refresh(api, 150)
    }

    /** Which card's chat [pane] is, if any. A failed lookup keeps what was known. */
    suspend fun lookUp(api: AlmaApi, pane: String) {
        val found = try {
            api.boardByPane(pane)
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Throwable) {
            return
        }
        if (found == null) panes.remove(pane) else if (panes[pane] != found) panes[pane] = found
    }

    /** Fetches and caches `GET /api/herdr/models?agent=` for the current computer
     *  (`""` = its default coding agent) in [cwd]. Failures and still-loading responses
     *  are not cached so the next open retries. */
    suspend fun loadModels(agent: String, api: AlmaApi?, cwd: String = ""): AgentLaunchCatalog? {
        launch(agent, cwd)?.let { return it }
        api ?: return null
        val asked = computer to pairing
        val catalog = api.boardModels(agent, cwd) ?: return null
        if (asked != computer to pairing) return null
        if (!catalog.loading) models[agent to cwd] = catalog
        return catalog
    }

    suspend fun load(api: AlmaApi, id: String): BoardDetail {
        val d = api.board(id)
        put(id, d)
        return d
    }

    fun put(key: String, d: BoardDetail) {
        details[key] = d
        boards = boards.map { if (it.id == d.board.id) d.board else it }
    }

    fun forget(id: String) {
        details.remove(id)
        boards = boards.filter { it.id != id }
    }

    fun added(b: Board) {
        boards = boards.filter { it.id != b.id } + b
        supported = true
        knownCount = boards.size
        remember(boards.size)
    }

    fun reset() {
        listJob?.cancel()
        computer = null
        pairing = null
        boards = emptyList()
        supported = null
        knownCount = null
        details.clear()
        revisions.clear()
        panes.clear()
        models.clear()
    }
}

package me.yetone.alma.agents

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.test.runTest
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayError
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Boards as docs/board.md has the computer send them, and a card moved
 *  ahead of the computer's answer. */
class BoardModelsTest {
    private fun card(id: String, column: String, order: Double, vararg more: Pair<String, Any?>) = BoardCard.from(
        JsonValue.of("id" to id, "boardId" to "b1", "title" to id, "column" to column, "order" to order, *more),
    )!!

    /** What Alma adds under a card's task splits off at the marker; a
     *  message without it stays whole. */
    @Test fun splitsBoardContext() {
        val task = "Fix the archive.\n\n---\nA rule the person typed stays."
        val context = " Added by Alma; the task is everything above the line.\nYou are the chat of card c4 \"Fix\" on the board \"Alma\" (b1), in the column In progress (doing)."
        val (said, ctx) = BoardContext.split(task + "\n\n---\n[Board context]" + context)
        assertEquals(task, said)
        assertEquals(context.trim(), ctx)
        // A follow-up from `alma board send`: the note, then one line.
        val send = BoardContext.split("Also run the UI tests.\n\n---\n[Board context] Card c4 \"Fix\" is back In progress.")
        assertEquals("Also run the UI tests.", send.first)
        assertEquals("Card c4 \"Fix\" is back In progress.", send.second)
        for (plain in listOf("Just a message", "Talk about [Board context] here", "a\n---\n[Board context] b", "")) {
            assertEquals(plain, BoardContext.split(plain).first)
            assertNull(BoardContext.split(plain).second)
        }
    }

    @Test fun parsesBoard() {
        val b = Board.from(
            JsonValue.of(
                "id" to "b1", "name" to "Alma", "workspace" to "alma", "cwd" to "", "agent" to "codex",
                "parallel" to 2, "follow" to true,
                "counts" to JsonValue.of("todo" to 3, "doing" to 1, "review" to 0, "done" to 4, "needsYou" to 1),
            ),
        )!!
        assertEquals("Alma", b.name)
        assertEquals("alma", b.workspace)
        assertNull(b.cwd)
        assertEquals(AgentKind.Codex, b.agent)
        assertEquals(2, b.parallel)
        assertTrue(b.follow)
        assertEquals(3, b.counts[BoardColumn.Todo])
        assertEquals(1, b.counts.needsYou)
        assertNull(b.projectDir)
    }

    @Test fun parsesProjectDir() {
        val b = Board.from(JsonValue.of("id" to "b2", "name" to "App", "cwd" to "~/code/app", "projectDir" to "/Users/me/code/app"))!!
        assertEquals("/Users/me/code/app", b.projectDir)
        assertNull(Board.from(JsonValue.of("id" to "b3", "projectDir" to ""))!!.projectDir)
    }

    @Test fun parsesCardAndChat() {
        val c = card(
            "c1", "review", 2.0, "needsYou" to false, "lastReply" to "  Done.  ", "error" to "",
            "chat" to JsonValue.of("paneId" to "p1", "workspaceId" to "w1", "agent" to "claude", "status" to "done", "title" to "Fix it"),
        )
        assertEquals(BoardColumn.Review, c.column)
        assertEquals("Done.", c.lastReply)
        assertNull(c.error)
        assertEquals(BoardChatStatus.Done, c.chat!!.status)
        assertEquals("p1", c.openPane)
        val gone = card("c2", "doing", 0.0, "chat" to JsonValue.of("paneId" to "p2", "status" to "gone"))
        assertNull(gone.openPane)
        assertEquals(BoardColumn.Todo, card("c3", "nowhere", 0.0).column)
    }

    /** Sync from Agents (X: @Orz_C): a card put on the board from a running
     *  chat says so; the gather answer keeps its cards and the chat's error. */
    @Test fun parsesGather() {
        assertTrue(card("t1", "doing", 0.0, "tracked" to true).tracked)
        assertTrue(!card("t2", "doing", 0.0).tracked)
        val g = BoardGather.from(
            JsonValue.of(
                "board" to JsonValue.of("id" to "b1", "name" to "Alma"), "added" to 2,
                "cards" to listOf("c1", "c2"), "paneId" to "p9",
            ),
        )
        assertEquals("b1", g.board!!.id)
        assertEquals(2, g.added)
        assertEquals(listOf("c1", "c2"), g.cards)
        assertEquals("p9", g.paneId)
        assertNull(g.error)
        val failed = BoardGather.from(JsonValue.of("board" to JsonValue.of("id" to "b1"), "added" to 1, "cards" to listOf("c3"), "error" to "herdr is not running"))
        assertEquals("herdr is not running", failed.error)
        assertNull(failed.paneId)
        assertEquals(0, BoardGather.from(JsonValue.of("board" to JsonValue.of("id" to "b1"))).added)
    }

    private val detail = BoardDetail(
        Board("b1", "Alma"),
        listOf(card("a", "todo", 0.0), card("b", "todo", 1.0), card("c", "todo", 2.0), card("d", "doing", 0.0)),
    )

    @Test fun movesAcrossColumnsToTheBottom() {
        val d = detail.moving(detail.cards.first { it.id == "a" }, BoardColumn.Doing)
        assertEquals(listOf("b", "c"), d.cards(BoardColumn.Todo).map { it.id })
        assertEquals(listOf("d", "a"), d.cards(BoardColumn.Doing).map { it.id })
        assertEquals(2, d.board.counts.todo)
        assertEquals(2, d.board.counts.doing)
    }

    @Test fun movesWithinAColumn() {
        val d = detail.moving(detail.cards.first { it.id == "c" }, BoardColumn.Todo, 0)
        assertEquals(listOf("c", "a", "b"), d.cards(BoardColumn.Todo).map { it.id })
        val e = detail.moving(detail.cards.first { it.id == "a" }, BoardColumn.Todo, 99)
        assertEquals(listOf("b", "c", "a"), e.cards(BoardColumn.Todo).map { it.id })
    }

    @Test fun replacesAndRemoves() {
        val moved = card("a", "doing", 5.0, "needsYou" to true)
        val d = detail.replacing(moved)
        assertEquals(BoardColumn.Doing, d.cards.first { it.id == "a" }.column)
        assertEquals(1, d.board.counts.needsYou)
        assertEquals(3, d.removing("b").cards.size)
        assertEquals(2, d.removing("b").board.counts.doing)
    }

    /** A card's files as the computer lists them; an older computer sends
     *  none, and an entry without an id is skipped. */
    @Test fun parsesAttachments() {
        val c = card(
            "c1", "todo", 0.0,
            "attachments" to JsonValue.Arr(
                listOf(
                    JsonValue.of(
                        "id" to "a_1", "name" to "shot.png", "path" to "/Users/me/Alma/boards/b1/attachments/c1/shot.png",
                        "kind" to "image", "bytes" to 1_234_567, "mime" to "image/png", "addedAt" to "2026-11-29T10:00:00.000Z",
                    ),
                    JsonValue.of("id" to "a_2", "name" to "spec.pdf", "path" to "/x/spec.pdf", "kind" to "file", "bytes" to 2048),
                    JsonValue.of("name" to "no id"),
                ),
            ),
        )
        assertEquals(listOf("a_1", "a_2"), c.attachments.map { it.id })
        val img = c.attachments[0]
        assertTrue(img.isImage)
        assertEquals("shot.png", img.name)
        assertEquals("/Users/me/Alma/boards/b1/attachments/c1/shot.png", img.path)
        assertEquals(1_234_567L, img.bytes)
        assertEquals("image/png", img.mime)
        assertEquals("1.2 MB", img.size)
        val pdf = c.attachments[1]
        assertEquals(false, pdf.isImage)
        assertNull(pdf.mime)
        assertEquals("2 KB", pdf.size)
        assertEquals(emptyList<BoardAttachment>(), card("c2", "todo", 0.0).attachments)
        assertEquals(emptyList<BoardAttachment>(), card("c3", "todo", 0.0, "attachments" to null).attachments)
    }

    @Test fun attachmentRoutes() {
        assertEquals("/api/boards/cards/c_1/attachments/a_2", BoardAttachment.route("c_1", "a_2"))
        assertEquals("/api/boards/cards/c_1/attachments/a_2?thumb=512", BoardAttachment.route("c_1", "a_2", thumb = 512))
    }

    /** Board issue sync (docs/board.md, Issues): the board's sync and repo,
     *  a card's issue, and what older computers leave out. */
    @Test fun parsesIssues() {
        val b = Board.from(
            JsonValue.of(
                "id" to "b1", "name" to "Alma",
                "issues" to JsonValue.of("provider" to "gitea", "host" to "gitea.example.com", "repo" to "me/app", "label" to "agent", "close" to false, "skip" to listOf(3, 4)),
                "issueRemote" to JsonValue.of("provider" to "gitea", "host" to "gitea.example.com", "repo" to "me/app"),
                "issuesError" to "gt is not signed in to gitea.example.com: run `gt auth login --host https://gitea.example.com`",
            ),
        )!!
        val sync = b.issues!!
        assertEquals(IssueRemote("gitea", "gitea.example.com", "me/app"), sync.remote)
        assertEquals("agent", sync.label)
        assertEquals(false, sync.close)
        assertEquals(sync.remote, b.issueRemote)
        assertTrue(b.issuesError!!.contains("gt auth login"))

        // Absent close means on; a blank label means every issue.
        val on = Board.from(JsonValue.of("id" to "b2", "issues" to JsonValue.of("provider" to "github", "host" to "github.com", "repo" to "o/r", "label" to " ")))!!
        assertTrue(on.issues!!.close)
        assertNull(on.issues!!.label)
        assertNull(on.issueRemote)
        assertNull(on.issuesError)

        // An older computer: none of it.
        val old = Board.from(JsonValue.of("id" to "b3"))!!
        assertNull(old.issues)
        assertNull(old.issueRemote)
        assertNull(Board.from(JsonValue.of("id" to "b4", "issues" to JsonValue.of("provider" to "github")))!!.issues)

        val c = card(
            "c1", "todo", 0.0,
            "issue" to JsonValue.of("provider" to "github", "host" to "github.com", "repo" to "o/r", "number" to 123, "url" to "https://github.com/o/r/issues/123", "sig" to "abc", "closed" to true),
        )
        val i = c.issue!!
        assertEquals(123, i.number)
        assertEquals("https://github.com/o/r/issues/123", i.url)
        assertTrue(i.closed)
        assertEquals("o/r", i.remote.repo)
        assertNull(card("c2", "todo", 1.0).issue)
        assertNull(card("c3", "todo", 2.0, "issue" to JsonValue.of("repo" to "o/r")).issue)
    }

    /** What the settings sheet sends for the sync: nothing when unchanged,
     *  false to turn it off, { label, close } to turn it on or change it. */
    @Test fun issuesPatch() {
        val remote = IssueRemote("github", "github.com", "o/r")
        val off = Board("b1", "A", issueRemote = remote)
        assertNull(issuesChange(off, false, "", true))
        assertEquals(mapOf("label" to "", "close" to true), issuesChange(off, true, "", true))
        val on = off.copy(issues = BoardIssues(remote, "agent", close = true))
        assertNull(issuesChange(on, true, " agent ", true))
        assertEquals(false, issuesChange(on, false, "agent", true))
        assertEquals(mapOf("label" to "", "close" to true), issuesChange(on, true, "", true))
        assertEquals(mapOf("label" to "agent", "close" to false), issuesChange(on, true, "agent", false))
        // No repo, or a new board: never.
        assertNull(issuesChange(Board("b2", "B"), true, "", true))
        assertNull(issuesChange(null, true, "", true))
    }

    /** Board project sync (docs/board.md, Projects): the board's link and
     *  error, a card's item, the projects list, and what older computers
     *  leave out. */
    @Test fun parsesProjectSync() {
        val b = Board.from(
            JsonValue.of(
                "id" to "b1", "name" to "Alma",
                "projectSync" to JsonValue.of(
                    "provider" to "github", "host" to "github.com", "owner" to "acme", "number" to 7, "title" to " Roadmap ",
                    "field" to "Stage", "map" to JsonValue.of("doing" to "Building"), "skip" to listOf("PVTI_1"),
                ),
                "projectSyncError" to "`gh` may not use GitHub Projects yet: run `gh auth refresh -s project`",
            ),
        )!!
        val link = b.projectSync!!
        assertEquals(BoardProjectSync("github", "github.com", "acme", 7, null, "Roadmap"), link)
        assertEquals(BoardProject("acme", 7, "Roadmap"), link.project)
        assertTrue(b.projectSyncError!!.contains("gh auth refresh -s project"))
        assertEquals(listOf(b.projectSyncError), b.syncErrors)

        val gitea = BoardProjectSync.from(JsonValue.of("provider" to "gitea", "host" to "gitea.example.com", "owner" to "me", "number" to 3, "repo" to "me/app"))!!
        assertEquals("me/app", gitea.repo)
        assertNull(gitea.title)
        assertEquals("me/app/3", gitea.project.ref)
        // No owner or number: not a link.
        assertNull(BoardProjectSync.from(JsonValue.of("provider" to "github", "number" to 7)))
        assertNull(BoardProjectSync.from(JsonValue.of("owner" to "acme", "number" to 0)))

        // An older computer: none of it.
        val old = Board.from(JsonValue.of("id" to "b2", "issuesError" to "x"))!!
        assertNull(old.projectSync)
        assertNull(old.projectSyncError)
        assertEquals(listOf("x"), old.syncErrors)

        val c = card("c1", "doing", 0.0, "item" to JsonValue.of("id" to "PVTI_9", "status" to "In Progress", "movedAt" to "2026-12-11T05:00:00.000Z", "sig" to "s"))
        assertEquals(CardItem("PVTI_9", "In Progress"), c.item)
        assertNull(card("c2", "todo", 1.0).item)
        assertNull(card("c3", "todo", 2.0, "item" to JsonValue.of("status" to "Todo")).item)

        val list = JsonValue.of(
            "projects" to listOf(
                JsonValue.of("owner" to "acme", "number" to 7, "title" to "Roadmap", "url" to "https://github.com/orgs/acme/projects/7"),
                JsonValue.of("owner" to "me", "repo" to "me/app", "number" to 3, "title" to "Sprint", "closed" to true),
                JsonValue.of("owner" to "me", "title" to "No number"),
            ),
        )["projects"]!!.array!!.mapNotNull { BoardProject.from(it) }
        assertEquals(2, list.size)
        assertEquals("acme/7", list[0].ref)
        assertEquals("https://github.com/orgs/acme/projects/7", list[0].url)
        assertEquals("me/app/3", list[1].ref)
        assertTrue(list[1].closed)
        assertTrue(list[0].isLinked(link))
        assertTrue(BoardProject("ACME", 7, "other title").isLinked(link))
        assertTrue(!list[1].isLinked(link))
        assertTrue(list[1].isLinked(gitea))
    }

    /** What the settings sheet sends for the project picked: its link,
     *  false to unlink, nothing when it's the one the board has. */
    @Test fun projectSyncPatch() {
        val remote = IssueRemote("github", "github.com", "acme/app")
        val off = Board("b1", "A", issueRemote = remote)
        val roadmap = BoardProject("acme", 7, "Roadmap", url = "https://github.com/orgs/acme/projects/7")
        assertNull(projectSyncChange(off, null))
        assertEquals(mapOf("owner" to "acme", "number" to 7, "title" to "Roadmap"), projectSyncChange(off, roadmap))
        val on = off.copy(projectSync = BoardProjectSync("github", "github.com", "acme", 7, title = "Roadmap"))
        assertNull(projectSyncChange(on, roadmap))
        assertNull(projectSyncChange(on, on.projectSync!!.project))
        assertEquals(false, projectSyncChange(on, null))
        assertEquals(
            mapOf("owner" to "me", "number" to 3, "repo" to "me/app", "title" to "Sprint"),
            projectSyncChange(on, BoardProject("me", 3, "Sprint", repo = "me/app")),
        )
        // Linked without a repo now: it can still be unlinked.
        val linkedOnly = Board("b2", "B", projectSync = on.projectSync)
        assertEquals(false, projectSyncChange(linkedOnly, null))
        // No repo and no link, or a new board: never.
        assertNull(projectSyncChange(Board("b3", "C"), roadmap))
        assertNull(projectSyncChange(null, roadmap))
    }

    /** "Sync with Project" shows with a repo or a link; "Add to Project"
     *  only on a linked board's cards that aren't in it. */
    @Test fun projectGates() {
        val link = BoardProjectSync("github", "github.com", "acme", 7)
        assertTrue(!Board("b1", "A").canSyncProject)
        assertTrue(Board("b1", "A", issueRemote = IssueRemote("github", "github.com", "acme/app")).canSyncProject)
        assertTrue(Board("b1", "A", projectSync = link).canSyncProject)

        val linked = Board("b1", "A", projectSync = link)
        val fresh = card("c1", "todo", 0.0)
        val inIt = card("c2", "todo", 1.0, "item" to JsonValue.of("id" to "PVTI_1"))
        assertTrue(fresh.canAddToProject(linked))
        assertTrue(!inIt.canAddToProject(linked))
        assertTrue(!fresh.canAddToProject(Board("b1", "A", issueRemote = IssueRemote("github", "github.com", "acme/app"))))
        assertTrue(!fresh.canAddToProject(null))
    }

    @Test fun parsesBoardAndCardModel() {
        val board = Board.from(JsonValue.of("id" to "b1", "name" to "Alma", "agent" to "claude", "model" to "  opus  "))!!
        assertEquals("opus", board.model)
        assertNull(Board.from(JsonValue.of("id" to "b2", "name" to "Plain", "model" to "   "))!!.model)
        assertNull(Board.from(JsonValue.of("id" to "b3", "name" to "Old"))!!.model)

        assertEquals("gpt-5.5", card("c1", "todo", 0.0, "model" to " gpt-5.5 ").model)
        assertNull(card("c2", "todo", 1.0, "model" to "").model)
        assertNull(card("c3", "todo", 2.0).model)
    }

    @Test fun boardModelRules() {
        assertTrue(BoardModelRules.validModel("opus"))
        assertTrue(BoardModelRules.validModel("  openai/gpt-5.5  "))
        assertFalse(BoardModelRules.validModel(""))
        assertFalse(BoardModelRules.validModel("   "))
        assertFalse(BoardModelRules.validModel("-flag"))
        assertFalse(BoardModelRules.validModel("opus --dangerously"))
        assertFalse(BoardModelRules.validModel("a".repeat(101)))

        assertEquals("codex", BoardModelRules.effectiveAgent(null, AgentKind.Codex))
        assertEquals("claude", BoardModelRules.effectiveAgent(AgentKind.Claude, AgentKind.Codex))
        assertEquals("", BoardModelRules.effectiveAgent(null, null))

        val board = Board("b1", "Alma", agent = AgentKind.Claude, model = "opus")
        assertTrue(BoardModelRules.inheritsBoard(null, board.agent))
        assertTrue(BoardModelRules.inheritsBoard(AgentKind.Claude, board.agent))
        assertFalse(BoardModelRules.inheritsBoard(AgentKind.Codex, board.agent))
        assertEquals("opus", BoardModelRules.inheritedModel(null, board))
        assertEquals("opus", BoardModelRules.inheritedModel(AgentKind.Claude, board))
        assertNull(BoardModelRules.inheritedModel(AgentKind.Codex, board))

        val catalog = AgentLaunchCatalog(
            models = listOf(AgentModelOption("opus", "Opus"), AgentModelOption("sonnet", "Sonnet")),
            current = AgentLaunchCurrent(model = "sonnet"),
        )
        assertEquals("Opus", BoardModelRules.displayName("opus", "sonnet", "Default", catalog))
        assertEquals("Default · Opus", BoardModelRules.displayName("", "opus", "Default", catalog))
        assertEquals("Default", BoardModelRules.displayName("", null, "Default", catalog))
        assertEquals("Default · Opus", BoardModelRules.defaultRowLabel("opus", "Default", catalog))
        assertEquals("Default · Sonnet", BoardModelRules.defaultRowLabel(null, "Default", catalog))
    }

    @Test fun roundTripsCardModelAndCachesCatalogs() = runTest {
        val routes = HashMap<String, Pair<Int, String>>()
        val calls = mutableListOf<String>()
        val bodies = HashMap<String, JsonValue>()
        val backend = object : Backend {
            override val displayName = "test"
            override val isEncrypted = false
            override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
                val key = "$method $path"
                calls += key
                if (body != null) JsonValue.parse(body.decodeToString())?.let { bodies[key] = it }
                val hit = routes[key] ?: return HttpResponse(404, emptyMap(), "Not found".toByteArray())
                return HttpResponse(hit.first, mapOf("content-type" to "application/json"), hit.second.toByteArray())
            }
            override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
                throw RelayError.NotConnected()
            override suspend fun socket(path: String): BackendSocket = throw RelayError.NotConnected()
            override suspend fun shutdown() {}
        }

        routes["GET /api/herdr/models?agent=codex"] = 200 to """{"models":[{"id":"gpt-5.5","label":"GPT-5.5"},{"id":"gpt-5.5-mini","label":"GPT-5.5 Mini"}],"current":{"model":"gpt-5.5"}}"""
        routes["GET /api/herdr/models?agent="] = 200 to """{"models":[{"id":"opus","label":"Opus"}],"loading":true}"""
        routes["POST /api/boards/b1/cards"] = 200 to """{"card":{"id":"c1","boardId":"b1","title":"Task","column":"todo","order":0,"model":"gpt-5.5-mini"}}"""
        routes["PATCH /api/boards/cards/c1"] = 200 to """{"card":{"id":"c1","boardId":"b1","title":"Task","column":"todo","order":0}}"""

        val api = AlmaApi(backend)
        val store = BoardStore(CoroutineScope(Dispatchers.Unconfined), memory = null)
        store.show(null, "mac1")

        val codex = store.loadModels("codex", api)
        assertEquals(listOf("gpt-5.5", "gpt-5.5-mini"), codex?.models?.map { it.id })
        store.loadModels("codex", api)
        assertEquals(1, calls.count { it == "GET /api/herdr/models?agent=codex" })

        val loading = store.loadModels("", api)
        assertEquals(true, loading?.loading)
        assertNull(store.launch(""))

        // A folder inside WSL has the distro's models, not Windows' (Discord: jym, krin).
        routes["GET /api/herdr/models?agent=codex&cwd=" + """%5C%5Cwsl.localhost%5CUbuntu%5Csrv%5Capp"""] =
            200 to """{"models":[{"id":"gpt-distro","label":"GPT distro"}]}"""
        val share = """\\wsl.localhost\Ubuntu\srv\app"""
        assertEquals(listOf("gpt-distro"), store.loadModels("codex", api, share)?.models?.map { it.id })
        assertEquals(listOf("gpt-distro"), store.launch("codex", share)?.models?.map { it.id })
        assertEquals(listOf("gpt-5.5", "gpt-5.5-mini"), store.launch("codex")?.models?.map { it.id })

        val added = api.addCard("b1", mapOf("title" to "Task", "model" to "gpt-5.5-mini"))
        assertEquals("gpt-5.5-mini", bodies["POST /api/boards/b1/cards"]?.get("model")?.string)
        assertEquals("gpt-5.5-mini", added.card.model)

        val updated = api.updateCard("c1", mapOf("model" to null))
        assertTrue(bodies["PATCH /api/boards/cards/c1"]?.obj?.containsKey("model") == true)
        assertNull(updated.card.model)

        store.show("peer2", "mac2")
        assertTrue(store.models.isEmpty())
    }

    /** A form's agent starts in the place it names, else its board's. */
    @Test fun aFormsFolder() {
        val share = """\\wsl.localhost\Ubuntu\srv\app"""
        val snap = HerdrSnapshot(workspaces = listOf(HerdrWorkspace("w1", "app", 1, folder = share), HerdrWorkspace("w2", "bare", 0)))
        val board = Board("b1", "Board", workspace = "app")
        fun at(workspace: String = "", cwd: String = "", b: Board? = null) = BoardModelRules.folder(workspace, cwd, b, snap)
        assertEquals(share, at(b = board))
        assertEquals(share, at(workspace = "w1"))
        assertEquals("/srv/other", at(cwd = " /srv/other ", b = board))
        assertEquals("""C:\src""", at(cwd = """C:\src"""))
        assertEquals("D:/src", at(b = Board("b2", "Board", cwd = "D:/src")))
        // Not known: a home folder, a workspace without one, a name herdr doesn't list.
        for (w in listOf("bare", "gone")) assertEquals("", at(workspace = w))
        for (f in listOf("", "~/app", "src", "C:")) assertEquals("", at(cwd = f))
    }

    /** Two workspaces share a name: the one picked keeps its folder. */
    @Test fun placesOfOneName() {
        val snap = HerdrSnapshot(workspaces = listOf(
            HerdrWorkspace("w1", "app", 1, folder = "/srv/one/app"), HerdrWorkspace("w2", "app", 1, folder = "/srv/two/app"),
            HerdrWorkspace("w3", "site", 1, folder = "/srv/site"), HerdrWorkspace("w4", "bare", 0)))
        val two = "app\n/srv/two/app"
        assertEquals(
            listOf("app\n/srv/one/app" to "app · /srv/one/app", two to "app · /srv/two/app", "site\n/srv/site" to "site", "bare" to "bare"),
            BoardModelRules.places(snap))
        assertEquals("/srv/two/app", BoardModelRules.folder(two, "", null, snap))
        assertEquals("/srv/two/app", BoardModelRules.folder("", "", Board("b1", "Board", workspace = "app", workspaceFolder = "/srv/two/app"), snap))
        assertEquals("/srv/gone", BoardModelRules.folder("app\n/srv/gone", "", null, snap))
        // Set by its name or id alone.
        assertEquals("site\n/srv/site", BoardModelRules.placeNow("site", snap))
        assertEquals(two, BoardModelRules.placeNow("w2", snap))
        for (p in listOf("", "app", "gone", "site\n/srv/old")) assertEquals(p, BoardModelRules.placeNow(p, snap))
        // What is sent.
        assertEquals(mapOf("workspace" to "app", "workspaceFolder" to "/srv/two/app"), BoardModelRules.fields(two))
        assertEquals(mapOf("workspace" to "bare"), BoardModelRules.fields("bare"))
        assertEquals(mapOf("workspace" to null), BoardModelRules.fields(""))
        // Read back.
        val b = Board.from(JsonValue.parse("""{"id":"b1","name":"B","workspace":"app","workspaceFolder":"/srv/two/app"}"""))
        assertEquals(two, BoardModelRules.place(b?.workspace, b?.workspaceFolder))
        val c = BoardCard.from(JsonValue.parse("""{"id":"c1","workspace":"app","workspaceFolder":"/srv/two/app"}"""))
        assertEquals(two, BoardModelRules.place(c?.workspace, c?.workspaceFolder))
    }
}

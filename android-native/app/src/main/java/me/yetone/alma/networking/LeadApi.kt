// Leads (docs/lead.md): a conversation that directs threads — Alma chats
// and herdr agents, here or on another computer — instead of doing the work.
// The typed surface of /api/lead/* over a Backend: the computer a chat is on
// answers for it (a herdr chat on a paired computer asks that computer).
// Every field is read leniently; a server without leads answers 404.

package me.yetone.alma.networking

import me.yetone.alma.agents.HerdrPR
import me.yetone.alma.support.JsonValue

/** A computer as the server knows it; null in [LeadOpen]/[LeadChild] is the server's own. */
data class LeadComputer(val id: String, val label: String)

/** What a client opens: an Alma chat, or a herdr chat on [computer]. */
data class LeadOpen(val threadId: String? = null, val pane: String? = null, val computer: LeadComputer? = null)

data class LeadChild(
    val ref: String,
    val n: Int,
    /** alma, claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok. */
    val agent: String,
    /** alma or herdr. */
    val kind: String,
    val computer: LeadComputer?,
    val title: String,
    /** spawn, handoff, attach. */
    val origin: String,
    /** starting, working, needs_you, done, idle, error, stopped, missing. */
    val state: String,
    val lastReply: String?,
    /** ms, the last state change. */
    val updatedAt: Long,
    val archived: Boolean,
    val open: LeadOpen,
    /** The computer's Alma can delete it (POST /api/lead/delete). */
    val deletable: Boolean = false,
    /** What it waits on the person for; null when it doesn't, or when the
     *  computer's Alma doesn't say. */
    val ask: LeadAsk? = null,
    /** review, merging, settled, ci_failed: where the work of a thread at
     *  rest stands (docs/lead.md, Pull requests); null when the computer's
     *  Alma doesn't say. */
    val phase: String? = null,
    /** The pull request of its branch. */
    val pr: HerdrPR? = null,
) {
    private val restingPhase: String? get() = phase.takeIf { state == "done" || state == "idle" }

    /** Its state as shown: at rest, where its work stands, when the server
     *  knows; needs_you when its pull request's CI still fails after the
     *  thread's own tries. */
    val stands: String
        get() = when (val p = restingPhase) {
            "review", "merging", "settled" -> p
            "ci_failed" -> "needs_you"
            else -> state
        }

    /** Why it waits, when that is the CI. */
    val ciFailed: Boolean get() = restingPhase == "ci_failed"
}

/** What a thread asks the person (docs/lead.md, The thread's ask). */
data class LeadAsk(
    val id: String,
    val source: Source,
    val title: String,
    val detail: String,
    val code: String,
    val danger: Boolean,
    val questions: List<Question>,
) {
    /** AskUserQuestion, a tool's approval, or the choice on an agent's screen. */
    enum class Source(val raw: String) { Question("question"), Approval("approval"), Screen("screen") }

    /** What an option does, where Alma knows. */
    enum class Kind(val raw: String) { AllowOnce("allow_once"), AllowAlways("allow_always"), Deny("deny"), Text("text") }

    data class Option(val label: String, val detail: String = "", val kind: Kind? = null, val checked: Boolean = false)

    data class Question(
        val header: String,
        val text: String,
        val multi: Boolean,
        /** Takes the person's own words. */
        val custom: Boolean,
        val secret: Boolean,
        val options: List<Option>,
    )

    /** One question with one answer: a tap on an option is all of it. */
    val atOnce: Boolean get() = questions.size == 1 && !questions[0].multi

    /** The ask in one line, for the thread's card. */
    val line: String
        get() {
            fun one(s: String) = s.split(spaces).filter { it.isNotEmpty() }.joinToString(" ")
            if (source == Source.Question) questions.firstOrNull { it.text.isNotEmpty() }?.let { return one(it.text) }
            val parts = listOf(title, code).map(::one).filter { it.isNotEmpty() }
            return if (parts.isEmpty()) one(questions[0].text) else parts.joinToString(" · ")
        }

    private companion object { val spaces = Regex("\\s+") }
}

/** One question's answer: the options picked (from 1) and the person's own words. */
data class LeadAskAnswer(val selected: List<Int> = emptyList(), val text: String = "") {
    val json: JsonValue
        get() = if (text.isEmpty()) JsonValue.of("selected" to selected) else JsonValue.of("selected" to selected, "text" to text)
}

/** A thread opened in the lead's sheet: GET /api/lead/detail. */
data class LeadDetail(
    val child: LeadChild,
    /** Its last message, whole. */
    val says: String?,
    val pr: HerdrPR?,
)

data class LeadInfo(val ref: String, val title: String, val goal: String, val active: Boolean, val createdAt: Long, val open: LeadOpen)

data class LeadLinkRef(val ref: String, val agent: String, val kind: String, val computer: LeadComputer?, val title: String, val at: Long, val open: LeadOpen)

/** Everything a chat view shows: GET /api/lead/links. */
data class LeadLinks(
    val etag: String,
    val ref: String,
    val lead: LeadInfo?,
    val children: List<LeadChild>,
    val ledBy: LeadInfo?,
    val handoffFrom: LeadLinkRef?,
    val handoffTo: List<LeadLinkRef>,
) {
    val shown: List<LeadChild> get() = children.filter { !it.archived }
    val archived: List<LeadChild> get() = children.filter { it.archived }
    /** Something to show at all: threads, or a banner. */
    val isEmpty: Boolean get() = lead == null && children.isEmpty() && ledBy == null && handoffFrom == null && handoffTo.isEmpty()

    /** The same links with one thread's row as an answer gave it. */
    fun with(child: LeadChild): LeadLinks =
        if (children.none { it.ref == child.ref && it != child }) this
        else copy(children = children.map { if (it.ref == child.ref) child else it })
}

sealed class LeadLinksReply {
    data object Unchanged : LeadLinksReply()
    data class Full(val links: LeadLinks) : LeadLinksReply()
}

data class LeadSummary(val ref: String, val title: String, val goal: String, val active: Boolean, val open: LeadOpen, val total: Int, val working: Int, val needsYou: Int, val done: Int, val childThreadIds: List<String> = emptyList())

data class LeadAgentOption(val id: String, val label: String, val installed: Boolean)
data class LeadComputerOption(
    val id: String,
    val label: String,
    val state: String,
    val agents: List<LeadAgentOption>? = null,
)

/** What the Hand off dialog offers, prefilled from the source. */
data class LeadTargets(
    val agents: List<LeadAgentOption>,
    val computers: List<LeadComputerOption>,
    val cwd: String?,
    val projectId: String?,
    val defaultAgent: String,
    val computer: String? = null,
)

data class LeadHandoffResult(val target: LeadLinkRef, val child: LeadChild?)

/** Where a handoff goes: POST /api/lead/handoff's `to`. */
data class LeadHandoffTo(
    val agent: String,
    val computer: String? = null,
    val cwd: String? = null,
    val workspace: String? = null,
    val projectId: String? = null,
    val model: String? = null,
)

object LeadJson {
    private fun JsonValue?.str(): String? = this?.string?.takeIf { it.isNotEmpty() }

    fun computer(j: JsonValue?): LeadComputer? {
        if (j?.obj == null) return null
        val id = j["id"].str() ?: return null
        return LeadComputer(id, j["label"].str() ?: id)
    }

    fun open(j: JsonValue?): LeadOpen =
        if (j?.obj == null) LeadOpen() else LeadOpen(j["threadId"].str(), j["pane"].str(), computer(j["computer"]))

    fun child(j: JsonValue?): LeadChild? {
        if (j?.obj == null) return null
        val ref = j["ref"].str() ?: return null
        return LeadChild(
            ref = ref,
            n = j["n"]?.int ?: 0,
            agent = j["agent"].str() ?: if (ref.startsWith("alma:")) "alma" else "claude",
            kind = j["kind"].str() ?: if (ref.startsWith("alma:")) "alma" else "herdr",
            computer = computer(j["computer"]),
            title = j["title"]?.string ?: "",
            origin = j["origin"].str() ?: "spawn",
            state = j["state"].str() ?: "idle",
            lastReply = j["lastReply"].str(),
            updatedAt = j["updatedAt"]?.long ?: 0L,
            archived = j["archived"]?.bool ?: false,
            open = open(j["open"]),
            deletable = j["deletable"]?.bool ?: false,
            ask = ask(j["ask"]),
            phase = j["phase"].str(),
            pr = j["pr"]?.let(HerdrPR::from),
        )
    }

    /** null: there is none, or it has nothing to answer. */
    fun ask(j: JsonValue?): LeadAsk? {
        if (j?.obj == null) return null
        val id = j["id"].str() ?: return null
        fun words(k: String) = j[k]?.string?.trim() ?: ""
        val questions = j["questions"]?.array.orEmpty().map { q ->
            LeadAsk.Question(
                header = q["header"]?.string ?: "",
                text = q["question"]?.string?.trim() ?: "",
                multi = q["multi"]?.bool ?: false,
                custom = q["custom"]?.bool ?: false,
                secret = q["secret"]?.bool ?: false,
                options = q["options"]?.array.orEmpty().map { o ->
                    LeadAsk.Option(
                        o["label"]?.string ?: "", o["description"]?.string ?: "",
                        LeadAsk.Kind.entries.firstOrNull { it.raw == o["kind"]?.string }, o["checked"]?.bool ?: false,
                    )
                },
            )
        }
        if (questions.isEmpty()) return null
        return LeadAsk(
            id, LeadAsk.Source.entries.firstOrNull { it.raw == j["source"]?.string } ?: LeadAsk.Source.Question,
            words("title"), words("detail"), words("code"), j["danger"]?.bool ?: false, questions,
        )
    }

    fun detail(j: JsonValue?): LeadDetail? {
        val c = child(j?.get("child")) ?: return null
        return LeadDetail(c, j?.get("says")?.string?.trim()?.takeIf { it.isNotEmpty() }, j?.get("pr")?.takeIf { it.obj != null }?.let(HerdrPR::from))
    }

    fun info(j: JsonValue?): LeadInfo? {
        if (j?.obj == null) return null
        val ref = j["ref"].str() ?: return null
        return LeadInfo(ref, j["title"]?.string ?: "", j["goal"]?.string ?: "", j["active"]?.bool ?: false, j["createdAt"]?.long ?: 0L, open(j["open"]))
    }

    fun linkRef(j: JsonValue?): LeadLinkRef? {
        if (j?.obj == null) return null
        val ref = j["ref"].str() ?: return null
        return LeadLinkRef(
            ref, j["agent"].str() ?: "alma", j["kind"].str() ?: if (ref.startsWith("alma:")) "alma" else "herdr",
            computer(j["computer"]), j["title"]?.string ?: "", j["at"]?.long ?: 0L, open(j["open"]),
        )
    }

    /** An answer of GET /api/lead/links; null when it isn't one. */
    fun links(j: JsonValue?): LeadLinksReply? {
        if (j?.obj == null) return null
        if (j["unchanged"]?.bool == true) return LeadLinksReply.Unchanged
        return LeadLinksReply.Full(
            LeadLinks(
                etag = j["etag"].str() ?: "",
                ref = j["ref"].str() ?: "",
                lead = info(j["lead"]),
                children = j["children"]?.array.orEmpty().mapNotNull { child(it) }.sortedBy { it.n },
                ledBy = info(j["ledBy"]),
                handoffFrom = linkRef(j["handoffFrom"]),
                handoffTo = j["handoffTo"]?.array.orEmpty().mapNotNull { linkRef(it) },
            )
        )
    }

    /** The id of every Alma chat a lead has started, put away ones too (none from an older Alma). */
    fun childThreads(j: JsonValue?): List<String> = j?.get("childThreads")?.array.orEmpty().mapNotNull { it.string }

    fun all(j: JsonValue?): List<LeadSummary> = j?.get("leads")?.array.orEmpty().mapNotNull { l ->
        val ref = l["ref"].str() ?: return@mapNotNull null
        val c = l["counts"]
        val selfAlma = if (ref.startsWith("alma:")) ref.removePrefix("alma:") else null
        val childThreadIds = l["children"]?.array.orEmpty().mapNotNull { v ->
            val s = v.string ?: return@mapNotNull null
            if (!s.startsWith("alma:")) return@mapNotNull null
            val tid = s.removePrefix("alma:")
            if (tid.isNotEmpty() && tid != selfAlma) tid else null
        }
        LeadSummary(
            ref, l["title"]?.string ?: "", l["goal"]?.string ?: "", l["active"]?.bool ?: false, open(l["open"]),
            c?.get("total")?.int ?: 0, c?.get("working")?.int ?: 0, c?.get("needs_you")?.int ?: 0, c?.get("done")?.int ?: 0,
            childThreadIds = childThreadIds,
        )
    }

    private fun agentOptions(arr: List<JsonValue>?): List<LeadAgentOption> = arr.orEmpty().mapNotNull { a ->
        val id = a["id"].str() ?: return@mapNotNull null
        LeadAgentOption(id, a["label"].str() ?: id, a["installed"]?.bool ?: true)
    }

    fun targets(j: JsonValue?): LeadTargets = LeadTargets(
        agents = agentOptions(j?.get("agents")?.array),
        computers = j?.get("computers")?.array.orEmpty().mapNotNull { c ->
            val id = c["id"].str() ?: return@mapNotNull null
            val remote = c["agents"]?.array?.let(::agentOptions)
            LeadComputerOption(id, c["label"].str() ?: id, c["state"].str() ?: "", remote)
        },
        cwd = j?.get("cwd").str(),
        projectId = j?.get("projectId").str(),
        defaultAgent = j?.get("defaultAgent").str() ?: "alma",
        computer = j?.get("computer").str(),
    )

    fun handoffBody(from: String, to: LeadHandoffTo, note: String?): JsonValue {
        val target = buildList<Pair<String, Any?>> {
            add("agent" to to.agent)
            to.computer?.let { add("computer" to it) }
            to.cwd?.takeIf { it.isNotBlank() }?.let { add("cwd" to it.trim()) }
            to.workspace?.let { add("workspace" to it) }
            to.projectId?.let { add("projectId" to it) }
            to.model?.let { add("model" to it) }
        }
        val pairs = mutableListOf<Pair<String, Any?>>("from" to from, "to" to JsonValue.of(*target.toTypedArray()))
        note?.trim()?.takeIf { it.isNotEmpty() }?.let { pairs += "note" to it }
        return JsonValue.of(*pairs.toTypedArray())
    }
}

/** The lead endpoints (/api/lead/...) on one computer. Calls throw [ApiError] on a non-2xx answer
 *  (its `{error}` as the message). */
class LeadApi(val backend: Backend) {
    private fun q(s: String) = java.net.URLEncoder.encode(s, "UTF-8").replace("+", "%20")

    private fun check(r: HttpResponse): JsonValue? {
        if (!r.isOK) {
            val e = r.json?.get("error")
            throw ApiError(r.status, e?.string ?: e?.get("message")?.string ?: "HTTP ${r.status}")
        }
        return r.json
    }

    /** null: the server has no leads (404), or the answer wasn't one. */
    suspend fun links(ref: String, etag: String? = null): LeadLinksReply? {
        val r = backend.get("/api/lead/links?ref=" + q(ref) + (etag?.takeIf { it.isNotEmpty() }?.let { "&etag=" + q(it) } ?: ""))
        if (r.status == 404) return null
        return LeadJson.links(check(r))
    }

    /** Every lead, and the Alma chats leads have started ([LeadJson.childThreads]). */
    suspend fun all(): Pair<List<LeadSummary>, List<String>> {
        val j = check(backend.get("/api/lead/all"))
        return LeadJson.all(j) to LeadJson.childThreads(j)
    }

    suspend fun start(ref: String, goal: String? = null, title: String? = null): LeadInfo? =
        LeadJson.info(check(backend.post("/api/lead/start", JsonValue.of("ref" to ref, "goal" to goal, "title" to title).dropNulls())))

    suspend fun stop(ref: String): LeadInfo? = LeadJson.info(check(backend.post("/api/lead/stop", JsonValue.of("ref" to ref))))

    suspend fun goal(ref: String, goal: String): LeadInfo? = LeadJson.info(check(backend.post("/api/lead/goal", JsonValue.of("ref" to ref, "goal" to goal))))

    suspend fun spawn(
        lead: String, title: String, brief: String, agent: String? = null, computer: String? = null,
        cwd: String? = null, workspace: String? = null, projectId: String? = null, model: String? = null,
    ): LeadChild? = LeadJson.child(check(backend.post("/api/lead/spawn", JsonValue.of(
        "lead" to lead, "title" to title, "brief" to brief, "agent" to agent, "computer" to computer,
        "cwd" to cwd, "workspace" to workspace, "projectId" to projectId, "model" to model,
    ).dropNulls())))

    /** false: the herdr chat is mid-turn (409). */
    suspend fun send(child: String, text: String, lead: String? = null): Boolean {
        val r = backend.post("/api/lead/send", JsonValue.of("child" to child, "text" to text, "lead" to lead).dropNulls())
        if (r.status == 409) return false
        check(r)
        return true
    }

    suspend fun read(child: String, limit: Int = 20): String =
        check(backend.get("/api/lead/read?child=" + q(child) + "&limit=$limit"))?.get("text")?.string ?: ""

    /** One thread, with what it asks and its pull request. */
    suspend fun detail(lead: String, child: String): LeadDetail =
        LeadJson.detail(check(backend.get("/api/lead/detail?lead=" + q(lead) + "&child=" + q(child)))) ?: throw ApiError(0, "Unexpected answer")

    /** Answers what a thread asks, one answer per question. 409: it asks
     *  something else by now, and nothing was sent. */
    suspend fun answer(lead: String, child: String, ask: String, answers: List<LeadAskAnswer>): LeadChild =
        LeadJson.child(check(backend.post("/api/lead/answer", JsonValue.of(
            "lead" to lead, "child" to child, "ask" to ask, "answers" to answers.map { it.json },
        )))) ?: throw ApiError(0, "Unexpected answer")

    suspend fun attach(lead: String, child: String): LeadChild? = LeadJson.child(check(backend.post("/api/lead/attach", JsonValue.of("lead" to lead, "child" to child))))

    suspend fun archive(lead: String, child: String, archived: Boolean = true): LeadChild? =
        LeadJson.child(check(backend.post("/api/lead/archive", JsonValue.of("lead" to lead, "child" to child, "archived" to archived))))

    /** Deletes a lead's thread with its chat. */
    suspend fun delete(lead: String, child: String) {
        check(backend.post("/api/lead/delete", JsonValue.of("lead" to lead, "child" to child)))
    }

    suspend fun handoff(from: String, to: LeadHandoffTo, note: String? = null): LeadHandoffResult {
        val j = check(backend.post("/api/lead/handoff", LeadJson.handoffBody(from, to, note)))
        val target = LeadJson.linkRef(j?.get("target")) ?: throw ApiError(0, "The computer didn't say where the conversation went.")
        return LeadHandoffResult(target, LeadJson.child(j?.get("child")))
    }

    suspend fun targets(ref: String? = null, computer: String? = null): LeadTargets {
        val qs = buildList {
            ref?.takeIf { it.isNotEmpty() }?.let { add("ref=" + q(it)) }
            computer?.takeIf { it.isNotEmpty() }?.let { add("computer=" + q(it)) }
        }
        val suffix = if (qs.isEmpty()) "" else "?" + qs.joinToString("&")
        return LeadJson.targets(check(backend.get("/api/lead/targets$suffix")))
    }
}

private fun JsonValue.dropNulls(): JsonValue = obj?.let { m -> JsonValue.Obj(m.filterValues { !it.isNull }) } ?: this

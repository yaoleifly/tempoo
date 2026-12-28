// Legion (docs/legion.md, "The battle"): a squad of coding agents under a
// Lead commander. The phone watches the battle and answers questions: the
// operation a conversation commands or serves in (GET /api/legion/op?ref=),
// and the few things it can say (answer, pause, go). Every field is read
// leniently; a server without legions answers 404, as does a conversation
// in no operation.

package me.yetone.alma.networking

import me.yetone.alma.support.JsonValue

/** An axial hex coordinate (pointy top). */
data class LegionCell(val q: Int, val r: Int)

/** A project folder on the board. [state]: idle, active, taken, conflict. */
data class LegionRegion(
    val dir: String,
    val kind: String,
    val cells: List<LegionCell>,
    val scouted: Boolean,
    val owner: String?,
    val state: String,
    val progress: Double,
    val tests: String?,
)

data class LegionMember(
    val callsign: String,
    /** cmd, eng, rev, sco. */
    val role: String,
    /** alma, claude, codex, pi, agy. */
    val agent: String,
    val model: String?,
    /** Its conversation once started: a Lead child ref. */
    val ref: String?,
    /** pending, starting, working, needs_you, done, idle, error, stopped, missing, withdrawn. */
    val state: String,
    val area: String?,
    val base: String?,
    val round: Int?,
    val cost: Double,
    val reworked: Boolean,
    val reinforces: String?,
)

/** A question for the user; open while it has no [answeredAt]. */
data class LegionAsk(
    val id: String,
    /** A callsign (a member's, or the commander's). */
    val from: String,
    val text: String,
    /** Answers to pick; none: the user opens the conversation. */
    val options: List<String>,
    val at: Long,
    val answer: String?,
    val answeredAt: Long?,
    val auto: Boolean,
    /** budget (raise/end), rework (once_more/withdraw), or none. */
    val kind: String?,
) {
    val open: Boolean get() = answeredAt == null
}

data class LegionTask(val callsign: String, val what: String, val area: String?, val est: Double?)

data class LegionRound(val title: String, val tasks: List<LegionTask>)

data class LegionOp(
    val id: String,
    val task: String,
    /** The commander's conversation: `alma:<thread>` or `herdr:<pane>`. */
    val lead: String,
    /** active, won, lost. */
    val state: String,
    /** briefing or battle; absent on operations from before the battle. */
    val phase: String?,
    val paused: Boolean,
    /** The round in progress, 1-based; 0 before the first. */
    val round: Int,
    val rounds: List<LegionRound>,
    val members: List<LegionMember>,
    val asks: List<LegionAsk>,
    val regions: List<LegionRegion>,
    val cost: Double,
) {
    val active: Boolean get() = state == "active"
    val briefing: Boolean get() = phase == "briefing"
    val openAsks: List<LegionAsk> get() = asks.filter { it.open }
}

data class LegionSquad(val id: String, val name: String, val formation: String, val budget: Double)

/** An operation with what a battle panel needs around it. */
data class LegionView(val op: LegionOp, val squad: LegionSquad, val progress: Map<String, Double>) {
    /** A member's share of its cells taken, 0..1. */
    fun progressOf(callsign: String): Double = (progress[callsign] ?: 0.0).coerceIn(0.0, 1.0)
}

object LegionJson {
    private fun JsonValue?.str(): String? = this?.string?.takeIf { it.isNotEmpty() }

    fun cell(j: JsonValue?): LegionCell? {
        if (j?.obj == null) return null
        return LegionCell(j["q"]?.int ?: return null, j["r"]?.int ?: return null)
    }

    fun region(j: JsonValue?): LegionRegion? {
        if (j?.obj == null) return null
        return LegionRegion(
            dir = j["dir"]?.string ?: "",
            kind = j["kind"].str() ?: "dir",
            cells = j["cells"]?.array.orEmpty().mapNotNull { cell(it) },
            scouted = j["scouted"]?.bool ?: false,
            owner = j["owner"].str(),
            state = j["state"].str() ?: "idle",
            progress = (j["progress"]?.double ?: 0.0).coerceIn(0.0, 1.0),
            tests = j["tests"].str(),
        )
    }

    fun member(j: JsonValue?): LegionMember? {
        if (j?.obj == null) return null
        val callsign = j["callsign"].str() ?: return null
        return LegionMember(
            callsign = callsign,
            role = j["role"].str() ?: "eng",
            agent = j["agent"].str() ?: "claude",
            model = j["model"].str(),
            ref = j["ref"].str(),
            state = j["state"].str() ?: "pending",
            area = j["area"].str(),
            base = j["base"].str(),
            round = j["round"]?.int,
            cost = j["cost"]?.double ?: 0.0,
            reworked = j["reworked"]?.bool ?: false,
            reinforces = j["reinforces"].str(),
        )
    }

    fun ask(j: JsonValue?): LegionAsk? {
        if (j?.obj == null) return null
        val id = j["id"].str() ?: return null
        return LegionAsk(
            id = id,
            from = j["from"]?.string ?: "",
            text = j["text"]?.string ?: "",
            options = j["options"]?.array.orEmpty().mapNotNull { it.str() },
            at = j["at"]?.long ?: 0L,
            answer = j["answer"].str(),
            answeredAt = j["answeredAt"]?.long,
            auto = j["auto"]?.bool ?: false,
            kind = j["kind"].str(),
        )
    }

    fun round(j: JsonValue?): LegionRound? {
        if (j?.obj == null) return null
        return LegionRound(
            title = j["title"]?.string ?: "",
            tasks = j["tasks"]?.array.orEmpty().mapNotNull { t ->
                val c = t["callsign"].str() ?: return@mapNotNull null
                LegionTask(c, t["what"]?.string ?: "", t["area"].str(), t["est"]?.double)
            },
        )
    }

    fun op(j: JsonValue?): LegionOp? {
        if (j?.obj == null) return null
        val id = j["id"].str() ?: return null
        return LegionOp(
            id = id,
            task = j["task"]?.string ?: "",
            lead = j["lead"]?.string ?: "",
            state = j["state"].str() ?: "active",
            phase = j["phase"].str(),
            paused = j["paused"]?.bool ?: false,
            round = j["round"]?.int ?: 0,
            rounds = j["rounds"]?.array.orEmpty().mapNotNull { round(it) },
            members = j["members"]?.array.orEmpty().mapNotNull { member(it) },
            asks = j["asks"]?.array.orEmpty().mapNotNull { ask(it) },
            regions = j["board"]?.get("regions")?.array.orEmpty().mapNotNull { region(it) },
            cost = j["cost"]?.double ?: 0.0,
        )
    }

    /** An OpView: `{op, squad, progress}`; null when it isn't one. */
    fun view(j: JsonValue?): LegionView? {
        val op = op(j?.get("op")) ?: return null
        val s = j?.get("squad")
        val squad = LegionSquad(
            id = s?.get("id").str() ?: "",
            name = s?.get("name")?.string ?: "",
            formation = s?.get("formation").str() ?: "relay",
            budget = s?.get("orders")?.get("budget")?.double ?: 0.0,
        )
        val progress = j?.get("progress")?.obj.orEmpty().mapNotNull { (k, v) -> v.double?.let { k to it } }.toMap()
        return LegionView(op, squad, progress)
    }
}

/** The battle's endpoints (/api/legion/...) on one computer. Calls throw
 *  [ApiError] on a non-2xx answer (its `{error}` as the message). */
class LegionApi(val backend: Backend) {
    private fun q(s: String) = java.net.URLEncoder.encode(s, "UTF-8").replace("+", "%20")

    private fun check(r: HttpResponse): JsonValue? {
        if (!r.isOK) {
            val e = r.json?.get("error")
            throw ApiError(r.status, e?.string ?: e?.get("message")?.string ?: "HTTP ${r.status}")
        }
        return r.json
    }

    /** The operation [ref] commands or serves in; null when there is none
     *  (404, also from an Alma without legions). */
    suspend fun op(ref: String): LegionView? {
        val r = backend.get("/api/legion/op?ref=" + q(ref))
        if (r.status == 404) return null
        return LegionJson.view(check(r))
    }

    suspend fun answer(op: String, ask: String, answer: String): LegionView? =
        LegionJson.view(check(backend.post("/api/legion/answer", JsonValue.of("op" to op, "ask" to ask, "answer" to answer))))

    /** Closes a question without an answer here: it was given in the chat. */
    suspend fun closeAsk(op: String, ask: String): LegionView? =
        LegionJson.view(check(backend.post("/api/legion/answer", JsonValue.of("op" to op, "ask" to ask, "dismiss" to true))))

    suspend fun pause(op: String, paused: Boolean): LegionView? =
        LegionJson.view(check(backend.post("/api/legion/pause", JsonValue.of("op" to op, "paused" to paused))))

    suspend fun confirm(op: String): LegionView? =
        LegionJson.view(check(backend.post("/api/legion/confirm", JsonValue.of("op" to op))))

    /** Every operation in progress. */
    suspend fun active(): List<LegionView> =
        check(backend.get("/api/legion/active"))?.get("ops")?.array.orEmpty().mapNotNull { LegionJson.view(it) }

    /** Every squad; null from an Alma without legions. */
    suspend fun squads(): List<LegionSquadRow>? {
        val r = backend.get("/api/legion/squads")
        if (r.status == 404) return null
        return check(r)?.get("squads")?.array.orEmpty().mapNotNull { LegionSquadRow.from(it) }
    }

    /** Starts an operation: the commander's ref and the operation's id. */
    suspend fun deploy(squad: String, task: String): Pair<String, String?> {
        val j = check(backend.post("/api/legion/deploy", JsonValue.of("squad" to squad, "task" to task)))
        return (j?.get("lead")?.string ?: "") to j?.get("op")?.get("id")?.string
    }
}

/** A squad as the legion page lists it. */
data class LegionSquadRow(
    val id: String,
    val name: String,
    val cwd: String,
    val members: Int,
    /** The operation in progress and its commander, if any. */
    val activeOp: String?,
    val activeLead: String?,
) {
    /** The folder's own name. */
    val folder: String get() = cwd.trimEnd('/').substringAfterLast('/')

    companion object {
        fun from(j: JsonValue?): LegionSquadRow? {
            j ?: return null
            val id = j["id"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            val active = j["activeOp"]
            return LegionSquadRow(
                id = id,
                name = j["name"]?.string?.takeIf { it.isNotEmpty() } ?: id,
                cwd = j["cwd"]?.string ?: "",
                members = j["slots"]?.array.orEmpty().count { !it["unitId"]?.string.isNullOrEmpty() },
                activeOp = active?.get("id")?.string?.takeIf { it.isNotEmpty() },
                activeLead = active?.get("lead")?.string?.takeIf { it.isNotEmpty() },
            )
        }
    }
}

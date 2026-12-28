// Multi-bot personal agents, collaborative bot rooms, goal blackboards,
// and group chat memberships (/api/bots, /api/groups, /api/rooms).
// Port of ios-native/Alma/Personal/BotsAPI.swift.

package me.yetone.alma.personal

import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.Iso
import me.yetone.alma.support.L10n
import java.net.URLEncoder
import java.time.Instant
import java.time.ZoneId
import java.time.temporal.ChronoUnit

data class BotAuthorMeta(
    val botId: String,
    val slug: String,
    val name: String,
    val avatar: String?,
    val color: String?,
    /** What this message was written with, as the computer recorded it: the
     *  harness that ran the bot ("Claude Code", or "Alma" for its own loop)
     *  and the model. Null on a message from before it did. */
    val harness: String? = null,
    val modelName: String? = null,
) {
    val badgeText: String
        get() = avatar?.takeIf { it.isNotEmpty() } ?: name.take(1).uppercase().ifEmpty { "B" }

    /** "Claude Code · Opus 5.6", beside the name. */
    val ran: String? get() = BotRoomModels.ran(name, harness, modelName)

    companion object {
        fun from(j: JsonValue?): BotAuthorMeta? {
            j ?: return null
            val id = j["botId"]?.string ?: j["id"]?.string ?: ""
            val name = j["name"]?.string ?: ""
            if (id.isEmpty() && name.isEmpty()) return null
            val slug = j["slug"]?.string ?: id
            return BotAuthorMeta(
                botId = id,
                slug = slug,
                name = name.ifEmpty { slug },
                avatar = j["avatar"]?.string?.takeIf { it.isNotEmpty() },
                color = j["color"]?.string?.takeIf { it.isNotEmpty() },
                harness = j["harness"]?.string?.takeIf { it.isNotEmpty() },
                modelName = j["modelName"]?.string?.takeIf { it.isNotEmpty() },
            )
        }
    }
}

data class BotProfile(
    val id: String,
    val slug: String,
    val name: String,
    val avatar: String?,
    val color: String?,
    val description: String,
    val model: String?,
    val workspaceId: String?,
    val dmThreadId: String?,
    val isDefault: Boolean,
    val enabled: Boolean,
    val dailyBudgetUsd: Double?,
    val permissions: Map<String, PersonalRules.Mode>?,
    /** Chats that belong to the bot: their messages continue its DM thread. */
    val channels: List<BotChannelBinding> = emptyList(),
    /** "Text you first": a check-in routine wakes it a few times a day. */
    val proactive: Boolean = false,
) {
    val badgeText: String
        get() = avatar?.takeIf { it.isNotEmpty() } ?: name.take(1).uppercase().ifEmpty { "B" }

    companion object {
        fun from(j: JsonValue): BotProfile? {
            val id = j["id"]?.string ?: return null
            val slug = j["slug"]?.string ?: id
            val rawPerms = j["permissions"]?.obj
            val perms = rawPerms?.mapNotNull { (k, v) ->
                val raw = v.string ?: return@mapNotNull null
                val mode = PersonalRules.Mode.entries.firstOrNull { it.raw == raw } ?: return@mapNotNull null
                k to mode
            }?.toMap()?.takeIf { it.isNotEmpty() }
            return BotProfile(
                id = id,
                slug = slug,
                name = j["name"]?.string ?: slug,
                avatar = j["avatar"]?.string?.takeIf { it.isNotEmpty() },
                color = j["color"]?.string?.takeIf { it.isNotEmpty() },
                description = j["description"]?.string ?: "",
                model = j["model"]?.string?.takeIf { it.isNotEmpty() },
                workspaceId = j["workspaceId"]?.string?.takeIf { it.isNotEmpty() },
                dmThreadId = j["dmThreadId"]?.string?.takeIf { it.isNotEmpty() },
                isDefault = j["isDefault"]?.bool ?: (id == "alma"),
                enabled = j["enabled"]?.bool ?: true,
                dailyBudgetUsd = j["dailyBudgetUsd"]?.double,
                permissions = perms,
                channels = j["channels"]?.array.orEmpty().mapNotNull { BotChannelBinding.from(it) },
                proactive = j["proactive"]?.bool ?: false,
            )
        }
    }
}

/**
 * A Telegram/Discord/Feishu/Lark/WeChat chat that belongs to a bot: one
 * conversation with the bot in the app and in that chat (X: Ari_Yin_).
 */
data class BotChannelBinding(
    val platform: String,
    val chatId: String,
    val name: String,
    val botId: String,
) {
    val id: String get() = "$platform:$chatId"
    val displayName: String get() = name.ifEmpty { chatId }

    companion object {
        fun from(j: JsonValue): BotChannelBinding? {
            val platform = j["platform"]?.string ?: return null
            val chatId = j["chatId"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return BotChannelBinding(platform, chatId, j["name"]?.string ?: "", j["botId"]?.string ?: "")
        }
    }
}

data class BotTemplate(
    val id: String,
    val name: String,
    val slug: String,
    val summary: String,
    val avatar: String?,
    val color: String?,
    val model: String?,
) {
    companion object {
        fun from(j: JsonValue): BotTemplate? {
            val id = j["id"]?.string ?: return null
            return BotTemplate(
                id = id,
                name = j["name"]?.string ?: id,
                slug = j["slug"]?.string ?: id,
                summary = j["description"]?.string ?: j["summary"]?.string ?: "",
                avatar = j["avatar"]?.string?.takeIf { it.isNotEmpty() },
                color = j["color"]?.string?.takeIf { it.isNotEmpty() },
                model = j["model"]?.string?.takeIf { it.isNotEmpty() },
            )
        }
    }
}

data class BotProposal(
    val id: String,
    val name: String,
    val slug: String,
    val description: String,
    val reason: String,
    val avatar: String?,
    val color: String?,
    val soul: String?,
    val proposedByBotId: String?,
    val status: String,
) {
    companion object {
        fun from(j: JsonValue): BotProposal? {
            val id = j["id"]?.string ?: return null
            val inp = j["input"] ?: j
            return BotProposal(
                id = id,
                name = inp["name"]?.string ?: j["name"]?.string ?: "New Bot",
                slug = inp["slug"]?.string ?: j["slug"]?.string ?: "",
                description = inp["description"]?.string ?: j["description"]?.string ?: "",
                reason = j["reason"]?.string ?: "",
                avatar = (inp["avatar"]?.string ?: j["avatar"]?.string)?.takeIf { it.isNotEmpty() },
                color = (inp["color"]?.string ?: j["color"]?.string)?.takeIf { it.isNotEmpty() },
                soul = inp["soul"]?.string ?: j["soul"]?.string,
                proposedByBotId = j["proposedByBotId"]?.string,
                status = j["status"]?.string ?: "pending",
            )
        }
    }
}

data class BotGroupMembership(
    val id: String,
    val botId: String,
    val targetKind: String,
    val platform: String,
    val targetId: String,
    val targetName: String,
    val mode: String,
    val enabled: Boolean,
) {
    val modeLabel: String
        get() = when (mode) {
            "active" -> "Active"
            "silent" -> "Silent"
            else -> "On @mention"
        }

    companion object {
        fun from(j: JsonValue): BotGroupMembership? {
            val id = j["id"]?.string ?: return null
            val targetId = j["targetId"]?.string ?: ""
            return BotGroupMembership(
                id = id,
                botId = j["botId"]?.string ?: "",
                targetKind = j["targetKind"]?.string ?: "external_group",
                platform = j["platform"]?.string ?: "telegram",
                targetId = targetId,
                targetName = j["targetName"]?.string?.takeIf { it.isNotEmpty() } ?: targetId,
                mode = j["mode"]?.string ?: "on_mention",
                enabled = j["enabled"]?.bool ?: true,
            )
        }
    }
}

data class GroupTarget(
    val targetKind: String,
    val platform: String,
    val targetId: String,
    val targetName: String,
) {
    val id: String get() = "$targetKind:$platform:$targetId"

    companion object {
        fun from(j: JsonValue): GroupTarget? {
            val targetId = j["targetId"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return GroupTarget(
                targetKind = j["targetKind"]?.string ?: "external_group",
                platform = j["platform"]?.string ?: "team",
                targetId = targetId,
                targetName = j["targetName"]?.string?.takeIf { it.isNotEmpty() } ?: targetId,
            )
        }
    }
}

data class BotRoomMember(
    val botId: String,
    val slug: String,
    val name: String,
    val avatar: String?,
    val color: String?,
    val role: String,
) {
    val badgeText: String
        get() = avatar?.takeIf { it.isNotEmpty() } ?: name.take(1).uppercase().ifEmpty { "B" }

    companion object {
        fun from(j: JsonValue): BotRoomMember? {
            val botId = j["botId"]?.string ?: return null
            val slug = j["slug"]?.string ?: botId
            return BotRoomMember(
                botId = botId,
                slug = slug,
                name = j["name"]?.string ?: slug,
                avatar = j["avatar"]?.string?.takeIf { it.isNotEmpty() },
                color = j["color"]?.string?.takeIf { it.isNotEmpty() },
                role = j["role"]?.string ?: "member",
            )
        }
    }
}

data class BotGoalDecision(
    val text: String,
    val byBotId: String?,
    val at: String,
) {
    companion object {
        fun from(j: JsonValue): BotGoalDecision? {
            val text = j["text"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return BotGoalDecision(
                text = text,
                byBotId = j["byBotId"]?.string,
                at = j["at"]?.string ?: "",
            )
        }
    }
}

data class BotGoalTask(
    val id: String,
    val goalId: String,
    val title: String,
    val description: String,
    val ownerBotId: String,
    val dependsOn: List<String>,
    val status: String,
    val runId: String?,
    val runThreadId: String?,
    val herdrPaneId: String?,
    val resultSummary: String?,
) {
    companion object {
        fun from(j: JsonValue): BotGoalTask? {
            val id = j["id"]?.string ?: return null
            return BotGoalTask(
                id = id,
                goalId = j["goalId"]?.string ?: "",
                title = j["title"]?.string ?: "",
                description = j["description"]?.string ?: "",
                ownerBotId = j["ownerBotId"]?.string ?: "",
                dependsOn = j["dependsOn"]?.array.orEmpty().mapNotNull { it.string },
                status = j["status"]?.string ?: "todo",
                runId = j["runId"]?.string?.takeIf { it.isNotEmpty() },
                runThreadId = j["runThreadId"]?.string?.takeIf { it.isNotEmpty() },
                herdrPaneId = j["herdrPaneId"]?.string?.takeIf { it.isNotEmpty() },
                resultSummary = j["resultSummary"]?.string?.takeIf { it.isNotEmpty() },
            )
        }
    }
}

data class BotGoal(
    val id: String,
    val roomThreadId: String,
    val title: String,
    val objective: String,
    val acceptanceCriteria: List<String>,
    val decisions: List<BotGoalDecision>,
    val status: String,
    val leadBotId: String?,
    val tasks: List<BotGoalTask>,
) {
    companion object {
        fun from(j: JsonValue?): BotGoal? {
            val id = j?.get("id")?.string ?: return null
            return BotGoal(
                id = id,
                roomThreadId = j["roomThreadId"]?.string ?: "",
                title = j["title"]?.string ?: "",
                objective = j["objective"]?.string ?: "",
                acceptanceCriteria = j["acceptanceCriteria"]?.array.orEmpty().mapNotNull { it.string },
                decisions = j["decisions"]?.array.orEmpty().mapNotNull { BotGoalDecision.from(it) },
                status = j["status"]?.string ?: "planning",
                leadBotId = j["leadBotId"]?.string?.takeIf { it.isNotEmpty() },
                tasks = j["tasks"]?.array.orEmpty().mapNotNull { BotGoalTask.from(it) },
            )
        }
    }
}

data class BotRoom(
    val threadId: String,
    val title: String,
    val description: String,
    val mode: String,
    val maxConsecutiveTurns: Int,
    val consecutiveBotTurns: Int,
    val budgetUsd: Double?,
    val spentUsd: Double,
    val paused: Boolean,
    val pauseReason: String?,
    val members: List<BotRoomMember>,
    val activeGoal: BotGoal?,
    /** The bots waiting their turn behind the one now speaking, from a Mac
     *  whose rooms took turns. */
    val queuedBotIds: List<String> = emptyList(),
    /** Every member thinking now, longest first (`runtime.thinkingBotIds`):
     *  a room's members think at once. null from a Mac before that, which
     *  only says who is speaking. */
    val thinkingBotIds: List<String>? = null,
) {
    /** [ids] as the room's members, each once, in that order; a bot that is
     *  no longer a member is dropped. */
    fun authors(ids: List<String>): List<BotAuthorMeta> =
        ids.distinct().mapNotNull { id ->
            members.firstOrNull { it.botId == id || it.slug == id }?.let {
                BotAuthorMeta(it.botId, it.slug, it.name, it.avatar, it.color)
            }
        }

    companion object {
        fun from(j: JsonValue): BotRoom? {
            val threadId = j["threadId"]?.string ?: return null
            return BotRoom(
                threadId = threadId,
                title = j["title"]?.string ?: "Bot Room",
                description = j["description"]?.string ?: "",
                mode = j["mode"]?.string ?: "lead",
                maxConsecutiveTurns = j["maxConsecutiveTurns"]?.int ?: 8,
                consecutiveBotTurns = j["runtime"]?.get("consecutiveBotTurns")?.int ?: j["consecutiveBotTurns"]?.int ?: 0,
                budgetUsd = j["budgetUsd"]?.double,
                spentUsd = j["spentUsd"]?.double ?: 0.0,
                paused = j["paused"]?.bool ?: false,
                pauseReason = j["pauseReason"]?.string?.takeIf { it.isNotEmpty() },
                members = j["members"]?.array.orEmpty().mapNotNull { BotRoomMember.from(it) },
                activeGoal = BotGoal.from(j["goal"] ?: j["activeGoal"]),
                queuedBotIds = (j["runtime"]?.get("queuedBotIds") ?: j["queuedBotIds"])?.array.orEmpty()
                    .mapNotNull { it.string?.takeIf { id -> id.isNotEmpty() } },
                thinkingBotIds = j["runtime"]?.get("thinkingBotIds")?.array
                    ?.mapNotNull { it.string?.takeIf { id -> id.isNotEmpty() } },
            )
        }
    }
}

data class BotsOverviewPayload(
    val bots: List<BotProfile>,
    val templates: List<BotTemplate>,
    val proposals: List<BotProposal>,
    /** The bots as the computer sent them, for the phone's copy. */
    val raw: JsonValue = JsonValue.Arr(emptyList()),
    /** Whether the bots stand in an order a person gave them. Null from a
     *  computer that can't be given one. */
    val arranged: Boolean? = null,
)

data class RoomsPayload(val rooms: List<BotRoom>, val raw: JsonValue)

data class BotDetailPayload(
    val bot: BotProfile,
    val soul: String,
    /** The bot's own USER.md, "" when it reads the owner's; null when it
     *  can't have one (the default bot, or an older server). */
    val user: String?,
    val groups: List<BotGroupMembership>,
)

data class GroupTargetsPayload(
    val targets: List<GroupTarget>,
    val memberships: List<BotGroupMembership>,
    val bindings: List<BotChannelBinding> = emptyList(),
)

private fun encodeSeg(s: String): String = URLEncoder.encode(s, "UTF-8").replace("+", "%20")

/** null when the Mac's Alma predates multi-bot support (404). */
suspend fun AlmaApi.botsOverview(): BotsOverviewPayload? {
    val r = backend.get("/api/bots?all=1")
    if (r.status == 404) return null
    val j = check(r).json
    val list = j?.get("bots")?.array ?: throw unreadableBots()
    val bots = list.mapNotNull { BotProfile.from(it) }
    val proposals = j?.get("proposals")?.array.orEmpty().mapNotNull { BotProposal.from(it) }
    var templates = j?.get("templates")?.array.orEmpty().mapNotNull { BotTemplate.from(it) }
    if (templates.isEmpty()) {
        val tr = runCatching { backend.get("/api/bots/templates") }.getOrNull()
        if (tr != null && tr.isOK) {
            templates = tr.json?.get("templates")?.array.orEmpty().mapNotNull { BotTemplate.from(it) }
        }
    }
    return BotsOverviewPayload(bots, templates, proposals, JsonValue.Arr(list), j["arranged"]?.bool)
}

/** An answer without the list it was asked for is no empty list. */
private fun unreadableBots() = ApiError(500, L10n.tr("The computer's answer couldn't be read."))

suspend fun AlmaApi.botDetail(id: String): BotDetailPayload {
    val j = check(backend.get("/api/bots/${encodeSeg(id)}")).json
    val bot = (j?.get("bot") ?: j)?.let { BotProfile.from(it) } ?: throw ApiError(500, "Bad bot payload")
    val soul = j?.get("soul")?.string ?: ""
    val groups = j?.get("groups")?.array.orEmpty().mapNotNull { BotGroupMembership.from(it) }
    return BotDetailPayload(bot, soul, j?.get("user")?.string, groups)
}

suspend fun AlmaApi.createBot(body: JsonValue): BotProfile {
    val j = check(backend.post("/api/bots", body)).json
    return j?.let { BotProfile.from(it) } ?: throw ApiError(500, "Bad bot payload")
}

suspend fun AlmaApi.createBotFromTemplate(templateId: String): BotProfile {
    val j = check(backend.post("/api/bots/from-template", JsonValue.of("templateId" to templateId))).json
    return j?.let { BotProfile.from(it) } ?: throw ApiError(500, "Bad bot payload")
}

suspend fun AlmaApi.updateBot(id: String, body: JsonValue): BotProfile {
    val j = check(backend.put("/api/bots/${encodeSeg(id)}", body)).json
    return j?.let { BotProfile.from(it) } ?: throw ApiError(500, "Bad bot payload")
}

suspend fun AlmaApi.deleteBot(id: String) {
    check(backend.delete("/api/bots/${encodeSeg(id)}"))
}

/** The order the bots stand in, for the computer and every phone; an empty
 *  one goes back to the computer's own. */
suspend fun AlmaApi.orderBots(ids: List<String>) {
    check(backend.put("/api/bots/order", JsonValue.of("ids" to ids)))
}

suspend fun AlmaApi.updateBotSoul(id: String, content: String) {
    check(backend.put("/api/bots/${encodeSeg(id)}/soul", JsonValue.of("content" to content)))
}

suspend fun AlmaApi.updateBotUser(id: String, content: String) {
    check(backend.put("/api/bots/${encodeSeg(id)}/user", JsonValue.of("content" to content)))
}

suspend fun AlmaApi.openBotDM(id: String): String {
    val j = check(backend.post("/api/bots/${encodeSeg(id)}/dm", JsonValue.Obj(emptyMap()))).json
    return j?.get("threadId")?.string?.takeIf { it.isNotEmpty() } ?: throw ApiError(500, "Missing DM threadId")
}

/** The bot's new chat in the place of its current one (BotNewChat). */
suspend fun AlmaApi.newBotDM(id: String): String {
    val j = check(backend.post("/api/bots/${encodeSeg(id)}/dm/new", JsonValue.Obj(emptyMap()))).json
    return j?.get("threadId")?.string?.takeIf { it.isNotEmpty() } ?: throw ApiError(500, "Missing DM threadId")
}

suspend fun AlmaApi.decideBotProposal(id: String, approve: Boolean) {
    check(backend.post("/api/bots/proposals/${encodeSeg(id)}", JsonValue.of("decision" to if (approve) "approve" else "deny")))
}

suspend fun AlmaApi.groupTargets(): GroupTargetsPayload {
    val r = backend.get("/api/groups/targets")
    if (r.status == 404) return GroupTargetsPayload(emptyList(), emptyList())
    val j = check(r).json
    return GroupTargetsPayload(
        targets = j?.get("targets")?.array.orEmpty().mapNotNull { GroupTarget.from(it) },
        memberships = j?.get("memberships")?.array.orEmpty().mapNotNull { BotGroupMembership.from(it) },
        bindings = j?.get("bindings")?.array.orEmpty().mapNotNull { BotChannelBinding.from(it) },
    )
}

/** Makes the chat belong to the bot (taking it from any other bot). */
suspend fun AlmaApi.bindBotChannel(botId: String, platform: String, chatId: String, name: String): BotProfile {
    val j = check(backend.post("/api/bots/${encodeSeg(botId)}/channels", JsonValue.of("platform" to platform, "chatId" to chatId, "name" to name))).json
    return j?.let { BotProfile.from(it) } ?: throw ApiError(500, "Bad bot payload")
}

/** Lets the chat go back to a thread of its own. */
suspend fun AlmaApi.unbindBotChannel(botId: String, platform: String, chatId: String) {
    check(backend.delete("/api/bots/${encodeSeg(botId)}/channels?platform=${encodeSeg(platform)}&chatId=${encodeSeg(chatId)}"))
}

suspend fun AlmaApi.joinBotGroup(botId: String, body: JsonValue): BotGroupMembership {
    val j = check(backend.post("/api/bots/${encodeSeg(botId)}/groups", body)).json
    return j?.let { BotGroupMembership.from(it) } ?: throw ApiError(500, "Bad group membership")
}

suspend fun AlmaApi.leaveBotGroup(botId: String, targetOrMembershipId: String) {
    check(backend.delete("/api/bots/${encodeSeg(botId)}/groups/${encodeSeg(targetOrMembershipId)}"))
}

suspend fun AlmaApi.rooms(): RoomsPayload {
    val r = backend.get("/api/rooms")
    val list = if (r.status == 404) emptyList() else check(r).json?.get("rooms")?.array ?: throw unreadableBots()
    return RoomsPayload(list.mapNotNull { BotRoom.from(it) }, JsonValue.Arr(list))
}

suspend fun AlmaApi.createRoom(body: JsonValue): BotRoom {
    val j = check(backend.post("/api/rooms", body)).json
    return j?.let { BotRoom.from(it) } ?: throw ApiError(500, "Bad room payload")
}

suspend fun AlmaApi.updateRoom(threadId: String, body: JsonValue): BotRoom {
    val j = check(backend.put("/api/rooms/${encodeSeg(threadId)}", body)).json
    return j?.let { BotRoom.from(it) } ?: throw ApiError(500, "Bad room payload")
}

suspend fun AlmaApi.deleteRoom(threadId: String, deleteThread: Boolean = false) {
    val suffix = if (deleteThread) "?deleteThread=1" else ""
    check(backend.delete("/api/rooms/${encodeSeg(threadId)}$suffix"))
}

suspend fun AlmaApi.addRoomMember(threadId: String, botId: String, role: String = "member"): BotRoom {
    val j = check(backend.post("/api/rooms/${encodeSeg(threadId)}/members", JsonValue.of("botId" to botId, "role" to role))).json
    return j?.let { BotRoom.from(it) } ?: throw ApiError(500, "Bad room payload")
}

suspend fun AlmaApi.removeRoomMember(threadId: String, botId: String): BotRoom {
    val j = check(backend.delete("/api/rooms/${encodeSeg(threadId)}/members/${encodeSeg(botId)}")).json
    return j?.let { BotRoom.from(it) } ?: throw ApiError(500, "Bad room payload")
}

suspend fun AlmaApi.pauseRoom(threadId: String): BotRoom {
    val j = check(backend.post("/api/rooms/${encodeSeg(threadId)}/pause", JsonValue.Obj(emptyMap()))).json
    return j?.let { BotRoom.from(it) } ?: throw ApiError(500, "Bad room payload")
}

suspend fun AlmaApi.resumeRoom(threadId: String): BotRoom {
    val j = check(backend.post("/api/rooms/${encodeSeg(threadId)}/resume", JsonValue.Obj(emptyMap()))).json
    return j?.let { BotRoom.from(it) } ?: throw ApiError(500, "Bad room payload")
}

suspend fun AlmaApi.setRoomGoal(threadId: String, body: JsonValue): BotGoal {
    val j = check(backend.put("/api/rooms/${encodeSeg(threadId)}/goal", body)).json
    return BotGoal.from(j) ?: throw ApiError(500, "Bad goal payload")
}

suspend fun AlmaApi.startRoomGoal(threadId: String): BotGoal {
    val j = check(backend.post("/api/rooms/${encodeSeg(threadId)}/goal/start", JsonValue.Obj(emptyMap()))).json
    return BotGoal.from(j?.get("goal") ?: j) ?: throw ApiError(500, "Bad goal payload")
}

suspend fun AlmaApi.updateRoomGoalStatus(threadId: String, status: String): BotGoal {
    val j = check(backend.post("/api/rooms/${encodeSeg(threadId)}/goal/status", JsonValue.of("status" to status))).json
    return BotGoal.from(j) ?: throw ApiError(500, "Bad goal payload")
}

suspend fun AlmaApi.addRoomGoalTask(threadId: String, body: JsonValue): BotGoalTask {
    val j = check(backend.post("/api/rooms/${encodeSeg(threadId)}/goal/tasks", body)).json
    return j?.let { BotGoalTask.from(it) } ?: throw ApiError(500, "Bad task payload")
}

suspend fun AlmaApi.updateRoomGoalTask(threadId: String, taskId: String, body: JsonValue): BotGoalTask {
    val j = check(backend.put("/api/rooms/${encodeSeg(threadId)}/goal/tasks/${encodeSeg(taskId)}", body)).json
    return j?.let { BotGoalTask.from(it) } ?: throw ApiError(500, "Bad task payload")
}

/**
 * The name a room left unnamed takes, from its bots' names in the order
 * picked: "Ada", "Ada & Bo", "Ada, Bo & Cy", "Ada, Bo & 3 more" — the
 * desktop's New room and iOS name it the same way. Built here rather than
 * through [L10n.tr]: "%@ & %@" is all slots, which the table skips.
 */
fun botGroupRoomTitle(names: List<String>, lang: String = L10n.lang): String = when {
    names.isEmpty() -> ""
    names.size == 1 -> names[0]
    lang == "ko" -> if (names.size <= 3) names.joinToString(", ") else "${names[0]}, ${names[1]} 외 ${names.size - 2}명"
    names.size == 2 -> if (lang == "zh") "${names[0]} 和 ${names[1]}" else "${names[0]} & ${names[1]}"
    names.size == 3 -> if (lang == "zh") "${names[0]}、${names[1]} 和 ${names[2]}" else "${names[0]}, ${names[1]} & ${names[2]}"
    else -> if (lang == "zh") "${names[0]}、${names[1]} 和另外 ${names.size - 2} 位"
    else "${names[0]}, ${names[1]} & ${names.size - 2} more"
}

// MARK: - A bot's routines and memory (first-class bots)

/** One daily note in a bot's memory/ folder. */
data class BotMemoryNote(val date: String, val path: String, val size: Long) {
    companion object {
        fun from(j: JsonValue): BotMemoryNote? {
            val date = j["date"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return BotMemoryNote(date, j["path"]?.string ?: "", j["size"]?.long ?: 0L)
        }
    }
}

/** One profile in a bot's people/ folder. */
data class BotMemoryPerson(val name: String, val path: String) {
    companion object {
        fun from(j: JsonValue): BotMemoryPerson? {
            val name = j["name"]?.string?.takeIf { it.isNotEmpty() } ?: return null
            return BotMemoryPerson(name, j["path"]?.string ?: "")
        }
    }
}

/** `GET /api/bots/:id/memory`: MEMORY.md, the daily notes (newest first), people. */
data class BotMemory(
    val dir: String,
    val memoryPath: String,
    val memory: String,
    val notes: List<BotMemoryNote>,
    val people: List<BotMemoryPerson>,
) {
    companion object {
        fun from(j: JsonValue?): BotMemory? {
            j ?: return null
            if (j["memory"] == null && j["notes"] == null && j["dir"] == null) return null
            return BotMemory(
                dir = j["dir"]?.string ?: "",
                memoryPath = j["memoryPath"]?.string ?: "",
                memory = j["memory"]?.string ?: "",
                notes = j["notes"]?.array.orEmpty().mapNotNull { BotMemoryNote.from(it) },
                people = j["people"]?.array.orEmpty().mapNotNull { BotMemoryPerson.from(it) },
            )
        }
    }
}

/** A memory search hit: a line in one of the bot's files, or a stored memory. */
data class BotMemoryHit(
    val source: String,
    val path: String?,
    val line: Int?,
    val text: String,
    val score: Double?,
) {
    /** The daily note the hit is in ("2026-12-20"), when it is in one. */
    val noteDate: String?
        get() {
            val p = path ?: return null
            val m = NOTE_PATH.find(p) ?: return null
            return m.groupValues[1]
        }

    /** Where it is: "memory/2026-12-20.md:12", "MEMORY.md:3", or null for a stored memory. */
    val place: String?
        get() {
            val p = path?.takeIf { it.isNotEmpty() } ?: return null
            val parts = p.split('/')
            val short = if (parts.size >= 2 && parts[parts.size - 2] in setOf("memory", "people")) parts.takeLast(2).joinToString("/") else parts.last()
            return if (line != null && line > 0) "$short:$line" else short
        }

    companion object {
        private val NOTE_PATH = Regex("""(?:^|/)memory/(\d{4}-\d{2}-\d{2})\.md$""")

        fun from(j: JsonValue): BotMemoryHit? {
            val source = j["source"]?.string ?: if (j["path"] != null) "file" else "memory"
            val text = (j["text"]?.string ?: j["content"]?.string)?.trim()?.takeIf { it.isNotEmpty() } ?: return null
            return BotMemoryHit(
                source = source,
                path = j["path"]?.string?.takeIf { it.isNotEmpty() },
                line = j["line"]?.int,
                text = text,
                score = j["score"]?.double,
            )
        }
    }
}

/**
 * What the routine editor edits: what the bot does, when, and where the
 * result goes. Daily and cron schedules are cron expressions in the phone's
 * time zone; Every is an interval ("30m", "2h", "1d"); Once is an ISO time.
 */
data class BotRoutineDraft(
    val name: String = "",
    val prompt: String = "",
    val mode: Mode = Mode.Daily,
    val hour: Int = 9,
    val minute: Int = 0,
    val everyN: Int = 1,
    /** 'm', 'h' or 'd'. */
    val everyUnit: Char = 'h',
    val cron: String = "0 9 * * *",
    val at: Instant? = null,
    /** A bound chat (platform + chatId); both null: the bot's 1:1 chat. */
    val deliveryPlatform: String? = null,
    val deliverTo: String? = null,
    val model: String? = null,
    val reasoningEffort: String? = null,
) {
    enum class Mode { Daily, Every, Cron, Once }

    val toChannel: Boolean get() = !deliverTo.isNullOrEmpty()

    val scheduleType: String
        get() = when (mode) {
            Mode.Daily, Mode.Cron -> "cron"
            Mode.Every -> "every"
            Mode.Once -> "at"
        }

    val schedule: String
        get() = when (mode) {
            Mode.Daily -> "$minute $hour * * *"
            Mode.Cron -> cron.trim().split(Regex("\\s+")).joinToString(" ")
            Mode.Every -> "${everyN.coerceAtLeast(1)}$everyUnit"
            Mode.Once -> (at ?: Instant.now()).truncatedTo(ChronoUnit.MINUTES).toString()
        }

    /** The name it is saved under: the one typed, else the first words of what it does. */
    val effectiveName: String
        get() = name.trim().ifEmpty {
            val first = prompt.trim().lineSequence().firstOrNull()?.trim().orEmpty()
            if (first.length <= 40) first else first.take(39).trimEnd() + "…"
        }

    /** Why it can't be saved yet, or null when it can. */
    fun problem(now: Instant = Instant.now()): String? = when {
        prompt.isBlank() -> "Say what to do"
        mode == Mode.Every && everyN < 1 -> "Pick an interval"
        mode == Mode.Cron && CronExpr.parse(schedule) == null -> "Not a cron expression"
        mode == Mode.Once && (at == null || !at.isAfter(now)) -> "Pick a time in the future"
        else -> null
    }

    /** A routine the editor shows as if saved, for the schedule summary. */
    fun preview(): Routine = Routine(
        id = "draft", name = effectiveName,
        kind = when (mode) { Mode.Every -> Routine.Kind.Every; Mode.Once -> Routine.Kind.At; else -> Routine.Kind.Cron },
        schedule = schedule, enabled = true, prompt = prompt, timezone = null,
        lastRunAt = null, lastRunResult = null, runCount = 0,
    )

    private fun payload(botId: String, timezone: String, patch: Boolean): Map<String, Any?> {
        val p = linkedMapOf<String, Any?>("botId" to botId, "agentTurn" to prompt.trim())
        if (scheduleType == "cron") p["timezone"] = timezone
        if (toChannel) {
            p["deliverTo"] = deliverTo
            p["deliveryPlatform"] = deliveryPlatform
        } else if (patch) {
            // Merged into the old payload: clear a chat it posted to before.
            p["deliverTo"] = null
            p["deliveryPlatform"] = null
        }
        if (model != null) p["model"] = model else if (patch) p["model"] = null
        if (reasoningEffort != null) p["reasoningEffort"] = reasoningEffort else if (patch) p["reasoningEffort"] = ""
        return p
    }

    /** `POST /api/cron/jobs`: the bot's 1:1 chat runs it in the main mode, a bound chat isolated. */
    fun createBody(botId: String, timezone: String = ZoneId.systemDefault().id): JsonValue = JsonValue.of(
        "name" to effectiveName,
        "scheduleType" to scheduleType,
        "schedule" to schedule,
        "executionMode" to if (toChannel) "isolated" else "main",
        "payload" to payload(botId, timezone, patch = false),
    )

    /** `PUT /api/cron/jobs/:id`: the whole draft; the payload is merged on the computer. */
    fun patchBody(botId: String, timezone: String = ZoneId.systemDefault().id): JsonValue = JsonValue.of(
        "name" to effectiveName,
        "scheduleType" to scheduleType,
        "schedule" to schedule,
        "executionMode" to if (toChannel) "isolated" else "main",
        "payload" to payload(botId, timezone, patch = true),
    )

    companion object {
        /** A saved routine back in the editor: a single daily time reads as Daily. */
        fun from(r: Routine): BotRoutineDraft {
            val base = BotRoutineDraft(
                name = r.name, prompt = r.prompt,
                deliveryPlatform = r.deliveryPlatform, deliverTo = r.deliverTo,
                model = r.model, reasoningEffort = r.reasoningEffort,
            )
            return when (r.kind) {
                Routine.Kind.Every -> {
                    val unit = r.schedule.lastOrNull()?.takeIf { it in "mhd" }
                    val n = r.schedule.dropLast(1).toIntOrNull()
                    if (unit != null && n != null) base.copy(mode = Mode.Every, everyN = n, everyUnit = unit)
                    else base.copy(mode = Mode.Cron, cron = r.schedule)
                }
                Routine.Kind.At -> base.copy(mode = Mode.Once, at = Iso.parse(r.schedule))
                Routine.Kind.Cron -> {
                    val f = r.schedule.trim().split(Regex("\\s+"))
                    val m = f.getOrNull(0)?.toIntOrNull()
                    val h = f.getOrNull(1)?.toIntOrNull()
                    if (f.size == 5 && m != null && h != null && m in 0..59 && h in 0..23 && f.drop(2).all { it == "*" })
                        base.copy(mode = Mode.Daily, hour = h, minute = m, cron = r.schedule)
                    else base.copy(mode = Mode.Cron, cron = r.schedule)
                }
            }
        }
    }
}

/**
 * A bot routine's line in a list: when it runs, and the chat it posts to
 * when that isn't the bot's 1:1 chat ("Daily 09:00 · Design review").
 */
fun botRoutineSummary(r: Routine, channels: List<BotChannelBinding>): String {
    val time = RoutineSchedule.describe(r)
    val to = r.deliverTo ?: return time
    val ch = channels.firstOrNull { it.chatId == to && (r.deliveryPlatform == null || it.platform == r.deliveryPlatform) }
    return "$time · ${ch?.displayName ?: to}"
}

/** The bot's routines; null when the computer's Alma predates them (404). */
suspend fun AlmaApi.botRoutines(id: String): List<Routine>? {
    val r = backend.get("/api/bots/${encodeSeg(id)}/routines")
    if (r.status == 404) return null
    return check(r).json?.get("routines")?.array.orEmpty().mapNotNull { Routine.from(it) }
}

suspend fun AlmaApi.createBotRoutine(botId: String, draft: BotRoutineDraft): Routine? =
    check(backend.post("/api/cron/jobs", draft.createBody(botId))).json?.let { Routine.from(it) }

suspend fun AlmaApi.updateBotRoutine(id: String, botId: String, draft: BotRoutineDraft): Routine? =
    updateRoutine(id, draft.patchBody(botId))

/** The bot's memory; null when the computer's Alma predates it (404). */
suspend fun AlmaApi.botMemory(id: String): BotMemory? {
    val r = backend.get("/api/bots/${encodeSeg(id)}/memory")
    if (r.status == 404) return null
    return BotMemory.from(check(r).json)
}

suspend fun AlmaApi.saveBotMemory(id: String, content: String): BotMemory? =
    BotMemory.from(check(backend.put("/api/bots/${encodeSeg(id)}/memory", JsonValue.of("content" to content))).json)

/** One daily note's text; null when there is none for that day. */
suspend fun AlmaApi.botMemoryNote(id: String, date: String): String? {
    val r = backend.get("/api/bots/${encodeSeg(id)}/memory/notes/${encodeSeg(date)}")
    if (r.status == 404) return null
    return check(r).json?.get("content")?.string
}

suspend fun AlmaApi.searchBotMemory(id: String, query: String, limit: Int = 20): List<BotMemoryHit> {
    val path = "/api/bots/${encodeSeg(id)}/memory/search" + AlmaApi.query("q" to query, "limit" to limit.toString())
    return check(backend.get(path)).json?.get("results")?.array.orEmpty().mapNotNull { BotMemoryHit.from(it) }
}

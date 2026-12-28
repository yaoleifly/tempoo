package me.yetone.alma.personal

import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.ModelInfo
import me.yetone.alma.chat.shortModelName

/** Which model each bot of a room answers with, in the order the computer
 *  picks it (server-go botTurnModel): the bot's own, else the room's, else the
 *  default one (port of BotRoomModels.swift). */
object BotRoomModels {
    fun key(bot: String?, room: String?, fallback: String?): String? =
        listOf(bot, room, fallback).firstNotNullOfOrNull { it?.trim()?.takeIf(String::isNotEmpty) }

    /** The model's name as the pickers write it. A bot's own model may be
     *  typed without its provider: it is then the one model of that id. */
    fun name(key: String, models: List<ModelInfo>): String {
        return model(key, models)?.name ?: shortModelName(key.substringAfter(':'))
    }

    private fun model(key: String, models: List<ModelInfo>): ModelInfo? =
        models.firstOrNull { it.id == key } ?: models.filter { it.modelId == key }.singleOrNull()

    /** The harness a model runs in: an ACP agent's own ("Claude Code"), or
     *  Alma's loop for every other model. The computer's botRan. */
    fun harness(m: ModelInfo): String =
        if (m.agent) m.providerName.replace("(ACP)", "").trim().ifEmpty { m.providerId } else "Alma"

    /** "Claude Code · Opus 5.6": what runs a bot. A name is never said twice:
     *  the bot called Alma on Alma's own loop gives its model alone, and an
     *  agent whose model has only the agent's name gives that. Desktop's
     *  botRanLabel. */
    fun ran(bot: String, harness: String?, model: String?): String? = when {
        harness.isNullOrEmpty() -> null
        model.isNullOrEmpty() || model == harness -> harness.takeIf { it != bot }
        harness == bot -> model
        else -> "$harness · $model"
    }

    /** What a bot with this model runs on now. A model that is not on offer
     *  has no harness to name, only itself. */
    fun runs(bot: String, key: String?, models: List<ModelInfo>): String? {
        key ?: return null
        val m = model(key, models) ?: return name(key, models)
        return ran(bot, harness(m), m.name)
    }

    /** The line under a member's name. */
    fun caption(slug: String, role: String?, model: String?): String =
        listOfNotNull("@$slug", role, model).joinToString(" · ")
}

/** What a bot is set to run on: its [model], else its chat's, else the
 *  default (desktop's botRunsLabel). */
fun AppModel.botRuns(name: String, model: String?, dmThreadId: String?): String? {
    val own = model?.trim()?.ifEmpty { null }
    val chat = if (own != null || dmThreadId == null) null else threads.firstOrNull { it.id == dmThreadId }?.model
    return BotRoomModels.runs(name, BotRoomModels.key(own, chat, settings.defaultModel), models)
}

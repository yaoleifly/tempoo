package me.yetone.alma.threads

import androidx.compose.runtime.*
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.personal.AlmaThreadMenu
import me.yetone.alma.personal.BotAvatarCircle
import me.yetone.alma.personal.BotMood
import me.yetone.alma.personal.BotNewChat
import me.yetone.alma.personal.BotProfile
import me.yetone.alma.personal.BotRoom
import me.yetone.alma.personal.MascotBadge
import me.yetone.alma.personal.PersonalRoute
import me.yetone.alma.personal.botMood
import me.yetone.alma.personal.personalPast
import java.time.Instant

/**
 * Alma, the bots and the rooms on top of the chat list, as on iOS
 * (ThreadsView.faces): every enabled bot one tap from its 1:1 chat, whoever
 * spoke last first.
 */
object BotsSidebar {
    /** The bots listed: the enabled ones, Alma (the main one) first; none
     *  of her when her own card is already on top of the list. */
    fun shownBots(bots: List<BotProfile>, hidingAlma: Boolean = false): List<BotProfile> {
        val on = bots.filter { it.enabled }
        return (if (hidingAlma) emptyList() else on.filter { it.isDefault }) + on.filter { !it.isDefault }
    }

    /** Chats the chat list leaves to the rows above it, so none is there
     *  twice: every room's, and each listed bot's 1:1 chat (Alma's is her
     *  conversation, which has a place of its own). A search finds them all. */
    fun cardThreadIds(bots: List<BotProfile>, rooms: List<BotRoom>): Set<String> =
        rooms.mapTo(HashSet()) { it.threadId }.apply {
            shownBots(bots).filter { !it.isDefault }.mapNotNullTo(this) { it.dmThreadId }
        }

    /** The groups show once the computer answers for bots and has one on. */
    fun shows(supported: Boolean, loaded: Boolean, bots: List<BotProfile>): Boolean =
        supported && loaded && shownBots(bots).isNotEmpty()

    /** A face of the strip, and the chat it opens. */
    internal sealed interface Face {
        val key: String
        val threadId: String?

        data class Bot(val bot: BotProfile) : Face {
            override val key get() = "bot-${bot.id}"
            override val threadId get() = bot.dmThreadId
        }

        data class Room(val room: BotRoom) : Face {
            override val key get() = "room-${room.threadId}"
            override val threadId get() = room.threadId
        }
    }

    /**
     * The default bot first, then whoever spoke last; those that never did
     * keep the computer's order, after the others. [arranged] by a person,
     * the bots stand as they were put, whoever speaks, with the rooms after
     * them.
     */
    internal fun faces(bots: List<BotProfile>, rooms: List<BotRoom>, spoke: Map<String, Instant>, arranged: Boolean = false): List<Face> {
        val (first, others) = bots.partition { it.isDefault }
        fun lastSpoke(list: List<Face>) = list.sortedByDescending { f -> f.threadId?.let { spoke[it] } ?: Instant.MIN }
        val own = others.map { Face.Bot(it) }
        val shared = rooms.map { Face.Room(it) }
        return first.map { Face.Bot(it) } + if (arranged) own + lastSpoke(shared) else lastSpoke(own + shared)
    }

    /** [bots] with the ones [ids] names in that order, in the places they
     *  had between them; the others stay where they are. */
    fun inOrder(bots: List<BotProfile>, ids: List<String>): List<BotProfile> {
        val byId = bots.associateBy { it.id }
        val named = ids.distinct().mapNotNull { byId[it] }
        val moved = named.mapTo(HashSet()) { it.id }
        val next = named.iterator()
        return bots.map { if (it.id in moved) next.next() else it }
    }
}

/** What the faces on top of the list do. */
@Stable
internal class BotsHubActions(
    val openBot: (BotProfile) -> Unit,
    val openThread: (String) -> Unit,
    val newChat: (BotProfile) -> Unit,
    val newBot: () -> Unit,
    /** New Room, with the bot already in it when one is given. */
    val newRoom: (BotProfile?) -> Unit,
    val manage: () -> Unit,
    /** The order the bots stand in. */
    val arrange: () -> Unit,
)

/** Whether there are bots to put in order, and a computer to keep it. */
internal val AppModel.canOrderBots: Boolean
    get() = status.isOnline && bots.arranged != null && BotsSidebar.shownBots(bots.bots).count { !it.isDefault } > 1

/** Alma's own face, before the others: her conversation beside the list. */
@Immutable
internal class AlmaFace(val threadId: String?, val open: () -> Unit, val newChat: (String) -> Unit)

/** The strip on top of the list. [bots] is off where the computer has none. */
@Composable
internal fun BotFaces(app: AppModel, alma: AlmaFace?, faces: List<BotsSidebar.Face>, bots: Boolean, a: BotsHubActions) {
    val online = app.status.isOnline
    FaceStrip(remember(alma != null, faces) { listOfNotNull(if (alma != null) "alma" else null) + faces.map { it.key } }) {
        if (alma != null) item(key = "alma", contentType = "alma") { AlmaFaceButton(app, alma) }
        for (f in faces) item(key = f.key, contentType = if (f is BotsSidebar.Face.Bot) "bot" else "room") {
            when (f) {
                is BotsSidebar.Face.Bot -> BotFaceButton(app, f.bot, a)
                is BotsSidebar.Face.Room -> RoomFaceButton(app, f.room, a)
            }
        }
        if (bots && online) item(key = "new", contentType = "new") {
            FaceAdd(app.bots.pendingProposals.size, listOf(
                MenuItem("New Bot", "face.smiling") { a.newBot() },
                MenuItem("New Room", "number") { a.newRoom(null) },
                MenuItem.Divider,
                MenuItem("Manage Bots", "person.2") { a.manage() },
            ))
        }
    }
}

/** What a face says at its corner; a bot at work shows it on its face. */
private fun AppModel.faceMark(id: String?, room: Boolean = false): FaceMark? = when {
    id == null -> null
    waitingKind(id) != null -> FaceMark.Waiting
    id in generatingIds || room && bots.thinkingBots(id).isNotEmpty() -> if (room) FaceMark.Working else null
    id in newReplies.unseen && !shouldSuppressLeadChildUnread(id) && visibleThread?.threadId != id -> FaceMark.Unread
    else -> null
}

@Composable
private fun AlmaFaceButton(app: AppModel, alma: AlmaFace) {
    KeepInStrip()
    val id = alma.threadId
    FaceButton(
        "Alma", app.faceMark(id), picked = LocalSidebarSelection.current == PersonalRoute.HOME, onClick = alma.open,
        ready = { if (id != null) app.ready(id) }, spoken = "Alma, your conversation",
        menu = { open, dismiss -> AlmaThreadMenu(app, open, dismiss, id, alma.newChat, faceMenuOffset) },
    ) { MascotBadge(id?.let { app.threadModel(it) }, size = ChatHome.face) }
}

@Composable
private fun BotFaceButton(app: AppModel, bot: BotProfile, a: BotsHubActions) {
    val dm = bot.dmThreadId
    val selected = LocalSidebarSelection.current
    FaceButton(
        bot.name, app.faceMark(dm), picked = dm != null && selected == dm, onClick = { a.openBot(bot) },
        ready = { if (dm != null) app.ready(dm) },
        menu = { open, dismiss -> BotFaceMenu(app, bot, open, dismiss, a) },
    ) {
        // The dot at the corner says what is unread: one sign for it.
        val mood = app.botMood(bot).let { if (it == BotMood.NOTIFY) BotMood.IDLE else it }
        BotAvatarCircle(avatar = bot.avatar, colorHex = bot.color, size = ChatHome.face, seed = bot.slug, mood = mood)
    }
}

@Composable
private fun BotFaceMenu(app: AppModel, bot: BotProfile, open: Boolean, dismiss: () -> Unit, a: BotsHubActions) {
    // Looked up as the menu opens. Alma's are her own past conversations.
    var past by remember(bot.id) { mutableStateOf<List<Pair<String, String>>>(emptyList()) }
    LaunchedEffect(open) {
        if (!open) return@LaunchedEffect
        past = if (bot.isDefault) {
            runCatching { app.api?.personalPast() }.getOrNull()?.take(BotNewChat.PAST_MAX)
                ?.map { it.threadId to it.title.ifEmpty { "New Chat" } } ?: past
        } else {
            BotNewChat.past(bot, app.threads).map { it.id to BotNewChat.title(it.title, bot) }
        }
    }
    val online = app.status.isOnline
    IosMenu(open, dismiss, listOfNotNull(
        if (online) MenuItem("New Chat", "square.and.pencil") { a.newChat(bot) } else null,
        if (past.isNotEmpty()) MenuItem("Past Chats", "clock.arrow.circlepath", children = past.map { (id, title) ->
            MenuItem(title, "bubble.left") { a.openThread(id) }
        }) else null,
        if (online) MenuItem("New Room with @${bot.slug}", "plus") { a.newRoom(bot) } else null,
        if (app.canOrderBots) MenuItem("Arrange Bots", "arrow.up.arrow.down") { a.arrange() } else null,
        MenuItem("Manage Bots", "person.2") { a.manage() },
    ), offset = faceMenuOffset)
}

@Composable
private fun RoomFaceButton(app: AppModel, room: BotRoom, a: BotsHubActions) {
    val id = room.threadId
    FaceButton(
        room.title, app.faceMark(id, room = true), picked = LocalSidebarSelection.current == id, onClick = { a.openThread(id) },
        ready = { app.ready(id) },
        menu = { open, dismiss -> IosMenu(open, dismiss, listOf(MenuItem("Manage Bots", "person.2") { a.manage() }), offset = faceMenuOffset) },
    ) { RoomFace(room) }
}

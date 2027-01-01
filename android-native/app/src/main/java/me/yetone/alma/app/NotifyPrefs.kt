// How much the phone says (X: @Orz_C, bombarded all day by several meshed
// computers): what to notify about, whether it rings, and how often. Kept on
// the phone and handed to every paired computer with the push token
// (POST /api/mobile/push-devices `notify`), which holds and batches its own
// pushes by it; the notifications this process raises itself from the live
// sockets follow the same rules (NotifyGate).

package me.yetone.alma.app

import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import me.yetone.alma.agents.HerdrSnapshot
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.sharedStateOf

/** What reaches the phone. */
enum class NotifyLevel(val raw: String) {
    /** Everything: replies, finished agents, questions. */
    All("all"),
    /** Only what waits on the user: questions, blocked agents, a squad's ask. */
    Needs("needs"),
    Off("off");

    companion object {
        fun of(raw: String?): NotifyLevel = entries.firstOrNull { it.raw == raw } ?: All
    }
}

/** The settings as one value. [batch]: minutes non-urgent news is held and
 *  sent as one summary; 0 sends each at once. */
data class NotifyPrefs(val level: NotifyLevel = NotifyLevel.All, val sound: Boolean = true, val batch: Int = 0) {
    /** The `notify` object of a push-device registration. */
    fun body(mirrors: List<String>, lang: String): JsonValue = JsonValue.of(
        "level" to level.raw,
        "sound" to sound,
        "batch" to batch,
        "mirrors" to mirrors,
        "lang" to lang,
    )

    companion object {
        /** The Frequency choices, in minutes. */
        val BATCHES = listOf(0, 5, 15, 60)

        /** A batch from storage or anywhere else: one of [BATCHES]. */
        fun batchOf(m: Int?): Int = if (m != null && m in BATCHES) m else 0

        /**
         * The Herdr Cores of the computers this phone is paired with: every
         * core a paired computer serves terminals of as its own. The server
         * leaves out a meshed computer's copy of those, since the phone hears
         * of them from their own computer. Sorted, at most [MAX_MIRRORS].
         */
        fun mirrors(snapshots: List<HerdrSnapshot>): List<String> =
            snapshots.flatMap { s -> s.panes.mapNotNull { p -> p.meshKey?.takeIf { it.second }?.let { p.machineID } } }
                .filter { it.isNotEmpty() }.toSortedSet().take(MAX_MIRRORS)

        const val MAX_MIRRORS = 32
    }
}

/** The stored settings, observed by Settings. */
object NotifySettings {
    private const val LEVEL_KEY = "notify.level"
    private const val SOUND_OFF_KEY = "notify.soundOff"
    private const val BATCH_KEY = "notify.batch"

    var prefs by sharedStateOf(
        runCatching {
            NotifyPrefs(
                NotifyLevel.of(Defaults.string(LEVEL_KEY)),
                !Defaults.bool(SOUND_OFF_KEY),
                NotifyPrefs.batchOf(Defaults.string(BATCH_KEY)?.toIntOrNull()),
            )
        }.getOrDefault(NotifyPrefs())
    )
        private set

    /** Told of every change: the computers get the new settings. */
    var onChange: (() -> Unit)? = null

    fun set(p: NotifyPrefs) {
        if (p == prefs) return
        prefs = p
        Defaults.set(LEVEL_KEY, p.level.raw)
        Defaults.set(SOUND_OFF_KEY, !p.sound)
        Defaults.set(BATCH_KEY, NotifyPrefs.batchOf(p.batch).toString())
        onChange?.invoke()
    }

    /** "Notification frequency" as the row says it. */
    fun batchLabel(m: Int): String = when (m) {
        0 -> "Immediately"
        60 -> "Every hour"
        else -> "Every $m min"
    }

    fun levelLabel(l: NotifyLevel): String = when (l) {
        NotifyLevel.All -> "All"
        NotifyLevel.Needs -> "Only when needed"
        NotifyLevel.Off -> "Off"
    }
}

/** How a notification goes up: not at all, in the shade only, or ringing. */
enum class Ring { None, Quiet, Sound }

/**
 * The rules for a notification the phone raises or receives, by the
 * settings. [urgent]: it waits on the user (a question, a blocked agent).
 * Batching is the computer's for pushes; for the ones raised here from the
 * live sockets, at most one non-urgent one rings in each window and the
 * rest go to the shade quietly. Not thread-safe: main thread only.
 */
class NotifyGate(private val clock: () -> Long = System::currentTimeMillis) {
    private var lastRingAt: Long? = null

    /** Whether to show it at all; nothing is recorded. */
    fun allows(p: NotifyPrefs, urgent: Boolean): Boolean = when (p.level) {
        NotifyLevel.Off -> false
        NotifyLevel.Needs -> urgent
        NotifyLevel.All -> true
    }

    /** A push from a computer, which already batched it; [quiet]: it said so. */
    fun remote(p: NotifyPrefs, urgent: Boolean, quiet: Boolean): Ring = when {
        !allows(p, urgent) -> Ring.None
        quiet || !p.sound -> Ring.Quiet
        else -> Ring.Sound
    }

    /** One raised here from a live socket. */
    fun local(p: NotifyPrefs, urgent: Boolean): Ring {
        if (!allows(p, urgent)) return Ring.None
        if (!p.sound) return Ring.Quiet
        if (urgent || p.batch <= 0) return Ring.Sound
        val now = clock()
        val last = lastRingAt
        if (last != null && now - last < p.batch * 60_000L) return Ring.Quiet
        lastRingAt = now
        return Ring.Sound
    }

    companion object {
        /** A pushed notification's urgency, from its FCM data. */
        fun urgent(kind: String, category: String?, legionAsk: String?): Boolean = when (kind) {
            "question" -> true
            // A blocked agent comes with herdr.blocked or (no yes/no on its
            // screen) no category; a finished one with herdr.done.
            "agent" -> category != "herdr.done"
            "legion" -> legionAsk != null
            else -> false
        }

        /** The one gate of this process. */
        val shared = NotifyGate()
    }
}

// New Replies (iOS AppModel "MARK: New Replies"): a reply that ends while
// its chat is off screen leaves the chat unread on the list (bold, a dot)
// until it is opened. Kept on the phone, per computer, as `threads.unseen.<pairing>`
// in the same `id\tseconds` lines iOS keeps its Later list in.

package me.yetone.alma.threads

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.support.PairingScoped
import java.time.Instant

class NewReplies(
    /** The computer on screen, whose list this is. */
    private val pairingId: () -> String?,
    /** Every chat the list knows; an empty set means not loaded yet. */
    private val known: () -> Set<String>,
    private val now: () -> Instant = Instant::now,
    /** A chat was read: its reply notification comes off the phone. */
    private val onRead: (String) -> Unit = {},
    /** A reply ended with its chat on screen: read there and then. */
    private val onEndedInView: (String) -> Unit = {},
    /** Whether a chat's completed reply should be suppressed from Unread (e.g. Lead children). */
    private val shouldSuppress: (String) -> Boolean = { false },
    /** Keeps nothing: the app of another computer's side chats. */
    private val off: Boolean = false,
) {
    /** Chat id → when its reply ended. */
    var unseen by mutableStateOf<Map<String, Instant>>(emptyMap()); private set

    /** Whether the running set was heard since the link came up, so a
     *  snapshot's missing ids are replies that ended, not a first look. */
    private var generatingCurrent = false

    private val key get() = PairingScoped.key(KEY, pairingId())

    fun load() {
        if (off) return
        val ids = known()
        val stored = decode(PairingScoped.store.get(key) ?: "")
        unseen = stored.filterKeys { (ids.isEmpty() || it in ids) && !shouldSuppress(it) }
        // A chat deleted or archived since its reply ended is gone for good:
        // dropped from the store too, not only hidden until the next launch.
        if (unseen.size != stored.size) save()
    }

    /** A reply ended; unless its chat is on screen, it waits under New Replies. */
    fun noteEnded(id: String, visibleId: String?) {
        if (off) return
        if (visibleId == id) return onEndedInView(id)
        if (shouldSuppress(id)) return
        if (unseen.isEmpty()) load()
        unseen = unseen + (id to now())
        save()
    }

    /** Drop suppressed entries (e.g. Lead children once toggle is off or lead links arrive). */
    fun pruneSuppressed() {
        if (unseen.isEmpty()) return
        val next = unseen.filterKeys { !shouldSuppress(it) }
        if (next.size != unseen.size) {
            unseen = next
            save()
        }
    }

    /**
     * A reply's push (FCM): it comes whether or not the app is running, so
     * a reply that ended while the app was closed still waits under New
     * Replies. `forPairing` is the computer that sent it, which may not be
     * the one on screen; its list is written where it will be read.
     */
    fun noteRemote(id: String, forPairing: String?, visibleId: String?) {
        if (forPairing == null || forPairing == pairingId()) return noteEnded(id, visibleId)
        val other = PairingScoped.key(KEY, forPairing)
        PairingScoped.store.set(other, encode(decode(PairingScoped.store.get(other) ?: "") + (id to now())))
    }

    fun markSeen(id: String) {
        if (off) return
        onRead(id)
        if (id !in unseen) return
        unseen = unseen - id
        save()
    }

    /** Read on another device (thread_read, Discord: Been): no longer new
     *  here, without telling the others again. */
    fun readElsewhere(id: String) {
        if (unseen.isEmpty()) load()
        if (id !in unseen) return
        unseen = unseen - id
        save()
    }

    /** After a list load: a reply read anywhere since it ended (`readAt`). */
    fun applyReadAt(threads: List<ChatThread>) {
        val read = threads.filter { t -> unseen[t.id]?.let { at -> t.readAt?.let { it.epochSecond >= at.epochSecond } } == true }
        if (read.isEmpty()) return
        unseen = unseen - read.map { it.id }.toSet()
        save()
    }

    /** Another computer is on screen: its list loads after bootstrap. */
    fun reset() {
        unseen = emptyMap()
        generatingCurrent = false
    }

    /** `generating_snapshot`: what stopped running since the last one ended. */
    fun snapshot(before: Set<String>, next: Set<String>, visibleId: String?) {
        if (generatingCurrent) for (id in before - next) noteEnded(id, visibleId)
        generatingCurrent = true
    }

    /** `thread_generating` off for a chat that was running. */
    fun generatingOff(id: String, wasRunning: Boolean, visibleId: String?) {
        if (wasRunning) noteEnded(id, visibleId)
    }

    /** `sync_disconnected`: what ran meanwhile is unknown until a snapshot. */
    fun disconnected() { generatingCurrent = false }

    /** Screenshots: a list as it would be, not kept. */
    fun devSeed(m: Map<String, Instant>) { unseen = m }

    private fun save() = PairingScoped.store.set(key, encode(unseen))

    companion object {
        const val KEY = "threads.unseen"

        fun decode(raw: String): Map<String, Instant> = buildMap {
            for (line in raw.split('\n')) {
                val f = line.split('\t')
                val s = f.getOrNull(1)?.toDoubleOrNull()
                if (f.size == 2 && f[0].isNotEmpty() && s != null) put(f[0], Instant.ofEpochMilli((s * 1000).toLong()))
            }
        }

        fun encode(m: Map<String, Instant>): String =
            m.entries.sortedBy { it.key }.joinToString("\n") { "${it.key}\t${it.value.epochSecond}" }

        /** Replies that ended while their chat was closed, newest on top;
         *  none while searching, and none that runs again. */
        fun section(
            threads: List<ChatThread>,
            unseen: Map<String, Instant>,
            searching: Boolean,
            workingIds: Set<String> = emptySet(),
            excludeIds: Set<String> = emptySet(),
        ): List<ChatThread> {
            if (searching || unseen.isEmpty()) return emptyList()
            return threads.filter { unseen[it.id] != null && !it.isGenerating && it.id !in workingIds && it.id !in excludeIds }.sortedByDescending { unseen[it.id] }
        }
    }
}

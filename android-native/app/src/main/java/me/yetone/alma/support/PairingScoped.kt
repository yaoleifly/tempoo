// Stored state that belongs to one paired computer: its unsent messages,
// composer drafts, the model picked for it, its herdr workspace. Each lives
// under `<key>.<pairingId>`, so switching computers never shows (or sends)
// one computer's work on another. Before several computers could be
// switched from the thread list these were global; the first launch with
// this code moves the global values to the computer on screen.

package me.yetone.alma.support

/** The few string preferences the per-computer stores need; tests swap it. */
interface KeyValue {
    fun get(key: String): String?
    fun set(key: String, value: String?)
    fun contains(key: String): Boolean
}

object DefaultsKeyValue : KeyValue {
    override fun get(key: String) = Defaults.string(key)
    override fun set(key: String, value: String?) = Defaults.set(key, value)
    override fun contains(key: String) = Defaults.contains(key)
}

object PairingScoped {
    /** Every key that is kept per computer. */
    const val OUTBOX = "chat.outbox"
    const val DRAFTS = "composer.drafts"
    const val MODEL = "composer.model"
    const val EFFORT = "composer.effort"
    const val FAST = "composer.fast"
    const val ULTRAFAST = "composer.ultrafast"
    const val AGENT_WORKSPACE = "agents.workspace"
    const val AGENT_DRAFTS = "agent.composer.drafts"
    const val NAV_STATE = "nav.lastState"
    const val NAV_SUBAGENT = "nav.lastSubagent"
    val keys = listOf(OUTBOX, DRAFTS, MODEL, EFFORT, FAST, AGENT_WORKSPACE, AGENT_DRAFTS, NAV_STATE, NAV_SUBAGENT)

    /** Where `MIGRATED` says the global values were already moved. */
    private const val MIGRATED = "pairingScoped.migrated"

    @Volatile var store: KeyValue = DefaultsKeyValue

    /** `pairingId` null (nothing paired, a dev base URL): the bare key. */
    fun key(base: String, pairingId: String?): String = if (pairingId.isNullOrEmpty()) base else "$base.$pairingId"

    fun get(base: String, pairingId: String?): String? = store.get(key(base, pairingId))
    fun set(base: String, pairingId: String?, value: String?) = store.set(key(base, pairingId), value)

    /**
     * Once: hand the global values to [activeId], the computer they were
     * written for (only one was ever shown at a time). A value the computer
     * already has wins; the global key is dropped either way so it can never
     * be read for another computer.
     */
    fun migrate(activeId: String?) {
        val s = store
        if (activeId.isNullOrEmpty() || s.get(MIGRATED) == "1") return
        for (k in keys) {
            val v = s.get(k) ?: continue
            val scoped = key(k, activeId)
            if (!s.contains(scoped)) s.set(scoped, v)
            s.set(k, null)
        }
        s.set(MIGRATED, "1")
        me.yetone.alma.chat.ComposerDrafts.invalidate(activeId)
    }

    /**
     * A computer paired again under a new code: what was kept for its old
     * pairing (unsent messages, drafts, picks) moves to the new one. A value
     * the new pairing already has wins; the old keys are dropped.
     */
    fun adopt(fromId: String, toId: String) {
        if (fromId.isEmpty() || toId.isEmpty() || fromId == toId) return
        val s = store
        for (k in keys) {
            val v = s.get(key(k, fromId)) ?: continue
            val target = key(k, toId)
            if (!s.contains(target)) s.set(target, v)
            s.set(key(k, fromId), null)
        }
        me.yetone.alma.chat.ComposerDrafts.invalidate(fromId)
        me.yetone.alma.chat.ComposerDrafts.invalidate(toId)
    }

    /** A forgotten computer's stored state goes with it. */
    fun forget(pairingId: String) {
        if (pairingId.isEmpty()) return
        me.yetone.alma.chat.ComposerDrafts.invalidate(pairingId)
        for (k in keys) store.set(key(k, pairingId), null)
    }
}

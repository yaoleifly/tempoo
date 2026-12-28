package me.yetone.alma.artifacts

import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.sharedStateOf

/** "Privacy screen" (the Session sheet's settings): while the phone has the
 *  computer's screen, the computer's own monitors go black so people near it
 *  can't see; the phone still sees the real desktop. Someone at the computer
 *  lifts it by holding Esc. The phone's choice is kept and asked for again on
 *  every connection. Off by default. iOS: ScreenLiveModel.privacyScreenKey. */
object ScreenPrivacyScreen {
    const val KEY = "screen.privacyScreen"

    var on by sharedStateOf(Defaults.bool(KEY))
        private set

    fun set(value: Boolean) {
        on = value
        Defaults.set(KEY, value)
    }
}

/** What the phone has told the computer about the privacy screen on this
 *  socket. The status's `privacyScreen`: "off" | "on" | "dismissed" (lifted
 *  at the computer) | "unsupported"; absent from a computer without it.
 *  Told once a connection, then only when the switch flips: the computer
 *  answers with a status, and asking on every status would put the curtain
 *  straight back up after someone at the computer lifted it.
 *  iOS: ScreenPrivacyScreen. */
class ScreenPrivacy {
    /** The phone's choice went out on this socket (or needn't). */
    var asked = false

    /** A new socket: the choice goes out again on its first status. */
    fun reconnected() { asked = false }

    /** A status came with [raw]: the state as the phone keeps it (null for
     *  absent or unknown), and whether `{"type":"privacy_screen","on":true}`
     *  goes out now — on the connection's first status that knows of it,
     *  the choice on. One already lifted at the computer stays lifted. */
    fun status(raw: String?, choice: Boolean): Pair<String?, Boolean> {
        val state = raw?.takeIf { it in STATES }
        if (state == null || asked) return state to false
        asked = true
        return state to (choice && state != UNSUPPORTED && state != DISMISSED)
    }

    /** The switch flipped to [on]: the state as the phone now expects it,
     *  until the computer's status says. */
    fun flipped(state: String?, on: Boolean): String? {
        asked = true
        return if (offered(state)) (if (on) "on" else "off") else state
    }

    companion object {
        const val UNSUPPORTED = "unsupported"
        const val DISMISSED = "dismissed"
        private val STATES = setOf("off", "on", DISMISSED, UNSUPPORTED)

        /** The switch shows: the computer knows of the curtain. Also where it
         *  couldn't put it up, or a choice left on could never be seen or
         *  turned off (Discord: SayaGoodBye); [failed] says so under it. */
        fun offered(state: String?): Boolean = state != null

        /** Asked for, and the computer couldn't put it up. */
        fun failed(choice: Boolean, state: String?): Boolean = choice && state == UNSUPPORTED

        /** The switch's value: the choice, but off while lifted at the computer. */
        fun shownOn(choice: Boolean, state: String?): Boolean = choice && state != DISMISSED
    }
}

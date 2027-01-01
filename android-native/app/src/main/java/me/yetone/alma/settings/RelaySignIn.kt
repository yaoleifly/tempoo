// The computer's own sign-in to the relay, as the phone sees it. It runs out
// (or is refused) without a word at home, where the phone reaches the
// computer directly, and away from home nothing connects: told here while
// there is still time, and named instead of the network once it is too late
// (postmortem 790). Port of Settings/RelaySignIn.swift.

package me.yetone.alma.settings

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.ConnectionStatus
import me.yetone.alma.design.*
import me.yetone.alma.pairing.PairingPresence
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.JsonValue
import java.time.Instant
import java.time.LocalDate

data class RelaySignIn(
    /** none (Remote Access is off), ok, renewing, expiring, expired, refused. */
    val state: String,
    val expiresAt: Instant? = null,
    /** Why it was refused: "relay_key" is a self-hosted relay's own key. */
    val reason: String? = null,
    /** Only the user can put it right, at the computer. */
    val needsSignIn: Boolean,
    /** Learnt from the relay's answer: the computer was away, or too old to
     *  say so itself. */
    val fromRelay: Boolean = false,
) {
    /** Still accepted for now. */
    val isAhead get() = state == "expiring"
    private val isKey get() = reason == "relay_key"

    val title: String
        get() = when {
            isAhead -> "The computer's Remote Access sign-in runs out soon"
            state == "expired" -> "The computer's Remote Access sign-in has expired"
            isKey -> "The relay refused the computer's access key"
            else -> "The relay refused the computer's sign-in"
        }

    /** Under the title while the phone still reaches the computer. */
    val caption: String
        get() = when {
            isAhead -> "After that, this phone won't be able to connect away from your network. Sign in again on the computer: Settings → Remote Access."
            isKey -> "This phone won't be able to connect away from your network. Check the relay's access key on the computer: Settings → Remote Access."
            else -> "This phone won't be able to connect away from your network. Sign in again on the computer: Settings → Remote Access."
        }

    /** Under the title when the phone is out and can't connect. */
    val downCaption: String
        get() = if (isKey) "It isn't your network. Check the relay's access key on the computer: Settings → Remote Access."
        else "It isn't your network. Sign in again on the computer: Settings → Remote Access."

    /** Why the phone is offline, where one sentence says it. */
    val offlineReason get() = if (state == "expired") EXPIRED_REASON else title

    data class Settled(val known: RelaySignIn?, val blocks: Boolean)

    companion object {
        const val EXPIRED_REASON =
            "The computer's Remote Access sign-in has expired. It isn't your network: sign in again on the computer, in Settings → Remote Access."

        /** What the relay's answer says when it turned the computer away. */
        val EXPIRED_AT_RELAY = RelaySignIn("expired", needsSignIn = true, fromRelay = true)

        fun of(json: JsonValue?): RelaySignIn? {
            val state = json?.get("state")?.string ?: return null
            return RelaySignIn(
                state = state,
                expiresAt = json["expiresAt"]?.double?.let { Instant.ofEpochMilli(it.toLong()) },
                reason = json["reason"]?.string,
                needsSignIn = json["needsSignIn"]?.bool == true,
            )
        }

        /**
         * What is known once the relay has been asked for the computer, and
         * whether the sign-in is what keeps the phone out. [presence] null:
         * the relay wasn't reached, so it may well be the network.
         */
        fun settle(known: RelaySignIn?, presence: PairingPresence?, expired: Boolean): Settled {
            val refused = known?.needsSignIn == true && !known.isAhead
            if (expired) return Settled(if (refused) known else EXPIRED_AT_RELAY, true)
            return when (presence) {
                // The relay has the computer: whatever was wrong is over.
                PairingPresence.Online -> Settled(if (refused) null else known, false)
                PairingPresence.Offline -> if (known?.fromRelay == true) Settled(null, false) else Settled(known, refused)
                null -> Settled(known, false)
            }
        }

        /** ALMA_DEV_RELAY_SIGNIN=expired|refused|key|expiring|away: the
         *  notice without a computer in that state (away: as seen from outside). */
        val dev: RelaySignIn?
            get() = when (DevFlags.env("ALMA_DEV_RELAY_SIGNIN")) {
                "expired", "away" -> RelaySignIn("expired", needsSignIn = true)
                "refused" -> RelaySignIn("refused", reason = "account_banned", needsSignIn = true)
                "key" -> RelaySignIn("refused", reason = "relay_key", needsSignIn = true)
                "expiring" -> RelaySignIn("expiring", needsSignIn = true)
                else -> null
            }

        val devAway get() = DevFlags.env("ALMA_DEV_RELAY_SIGNIN") == "away"

        /** One note a day for each computer and state. */
        fun noteKey(computer: String, state: String, day: LocalDate) = "$computer|$state|$day"
    }
}

/** The notice itself: what is wrong, and what to do about it. */
@Composable
fun RelaySignInCard(title: String, caption: String, modifier: Modifier = Modifier, onSwipeUp: (() -> Unit)? = null, onClick: () -> Unit) {
    val shape = RoundedCornerShape(20.dp)
    Column(
        modifier
            .widthIn(max = 420.dp)
            .floatingChrome(shape)
            // Text passing under it stays out of the words.
            .background(Theme.Surface.background.copy(alpha = 0.72f), shape)
            .then(if (onSwipeUp == null) Modifier else Modifier.pointerInput(Unit) {
                var moved = 0f
                detectVerticalDragGestures(onDragStart = { moved = 0f }, onDragEnd = { if (moved < 0) onSwipeUp() }) { c, dy -> moved += dy; c.consume() }
            })
            .clickable(remember { MutableInteractionSource() }, null, onClick = onClick)
            .semantics(mergeDescendants = true) {}
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        T(title, IosFont.subheadline.semibold, Theme.Text.primary)
        T(caption, IosFont.footnote, Sys.secondaryLabel)
    }
}

/**
 * Drops in under the status bar while the phone is connected, once a day per
 * computer: the time to put it right is before going out. A tap opens
 * Settings, where it stays; a swipe up puts it away.
 */
@Composable
fun RelaySignInNote(app: AppModel, enter: androidx.compose.animation.EnterTransition, exit: androidx.compose.animation.ExitTransition) {
    var shown by remember { mutableStateOf<RelaySignIn?>(null) }
    // What it said stays on it while it leaves.
    var last by remember { mutableStateOf<RelaySignIn?>(null) }
    val pairing = app.pairing
    val due = app.relaySignIn?.takeIf { it.needsSignIn && app.status == ConnectionStatus.Online }
    val announce = if (pairing != null && due != null) RelaySignIn.noteKey(pairing.id, due.state, LocalDate.now()) else null
    LaunchedEffect(announce) {
        RelaySignIn.dev?.let {
            if (!RelaySignIn.devAway) { last = it; shown = it }
            return@LaunchedEffect
        }
        val key = announce ?: run { shown = null; return@LaunchedEffect }
        val seen = Defaults.string(SEEN_KEY)?.split('\n')?.filter { it.isNotEmpty() } ?: emptyList()
        if (key in seen) return@LaunchedEffect
        delay(1000)
        Defaults.set(SEEN_KEY, (seen + key).takeLast(20).joinToString("\n"))
        last = due
        shown = due
        Haptics.selection()
        delay(10_000)
        shown = null
    }
    AnimatedVisibility(shown != null, enter = enter, exit = exit) {
        val s = last ?: return@AnimatedVisibility
        RelaySignInCard(s.title, s.caption, Modifier.padding(horizontal = 12.dp).padding(top = 6.dp), onSwipeUp = { shown = null }) {
            shown = null
            app.settingsOpen = true
        }
    }
}

private const val SEEN_KEY = "relaySignInNoteSeen"

/** First under the computer's connection in Settings for as long as it lasts. */
@Composable
fun RelaySignInRow(app: AppModel) {
    val s = RelaySignIn.dev ?: app.relaySignIn?.takeIf { it.needsSignIn } ?: return
    IosRow {
        Column(verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
            T(s.title, IosFont.body, Theme.Status.waiting)
            T(if (app.relaySignInBlocks) s.downCaption else s.caption, IosFont.footnote, Sys.secondaryLabel)
        }
    }
}

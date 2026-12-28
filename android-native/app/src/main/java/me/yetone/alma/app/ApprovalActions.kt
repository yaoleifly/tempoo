// Allow and Deny on what tells you a tool waits on you: the reply's live
// notification (HyperOS's island, Android 16's chip) and the one that rings.
// The answer goes out without opening the app (Discord: fan; postmortem/540).

package me.yetone.alma.app

import android.app.KeyguardManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.widget.Toast
import androidx.compose.runtime.snapshotFlow
import androidx.core.app.NotificationCompat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.support.L10n
import me.yetone.alma.support.Log

internal object ApprovalActions {
    const val EXTRA_REQUEST = "approvalRequest"
    const val EXTRA_ANSWER = "approvalAnswer"
    const val EXTRA_MAC = "approvalMac"

    /** The two buttons. Allow asks a locked phone to be unlocked first: it
     *  runs a command on the computer. */
    fun add(b: NotificationCompat.Builder, c: Context, a: PendingApproval, mac: String?) {
        fun answer(word: String) = PendingIntent.getBroadcast(
            c, 0,
            // The data tells one request's buttons from another's.
            Intent(c, ApprovalReceiver::class.java).setData(Uri.Builder().scheme("alma-approval").authority(word).appendPath(a.requestId).build())
                .putExtra(EXTRA_REQUEST, a.requestId).putExtra(EXTRA_ANSWER, word).putExtra(EXTRA_MAC, mac),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        b.addAction(NotificationCompat.Action.Builder(0, L10n.tr("Allow"), answer("allow_once")).setAuthenticationRequired(true).build())
        b.addAction(NotificationCompat.Action.Builder(0, L10n.tr("Deny"), answer("deny")).build())
    }

    /** Answers [requestId] on the computer that asked ([mac], its push key). */
    fun answer(app: AppModel, c: Context, requestId: String, word: String, mac: String?) {
        Log.app.info("approval answered from a notification: $word")
        app.scope.launch {
            // The app holds one computer's link: another's request waits
            // until that one is opened.
            if (mac != null && app.pairing != null && app.pairing?.pushKey != mac) {
                return@launch say(app, c, "It's on another device. Open Alma to answer.")
            }
            app.pendingApprovals.firstOrNull { it.requestId == requestId }
                ?.let { return@launch app.answerApproval(it, word) }
            // The tap may have started the app: its link comes up first.
            val api = withTimeoutOrNull(CONNECT_MS) { snapshotFlow { app.apiFor(app.pairing?.id) }.first { it != null } }
            val sent = runCatching { api?.respondApproval(requestId, word) }
            if (sent.getOrNull() == null) {
                Log.app.error("approval answer failed: ${sent.exceptionOrNull()?.message ?: "no link"}")
                say(app, c, "Open Alma to answer.")
            }
        }
    }

    private fun say(app: AppModel, c: Context, text: String) {
        app.scope.launch(Dispatchers.Main) {
            Toast.makeText(c, L10n.tr(text), Toast.LENGTH_LONG).show()
        }
    }

    private const val CONNECT_MS = 20_000L
}

class ApprovalReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val id = intent.getStringExtra(ApprovalActions.EXTRA_REQUEST) ?: return
        val word = intent.getStringExtra(ApprovalActions.EXTRA_ANSWER) ?: return
        // The shade unlocks the phone before it sends an Allow; Xiaomi's own
        // card may not.
        if (XiaomiFocus.on && word != "deny" && context.getSystemService(KeyguardManager::class.java)?.isDeviceLocked == true) {
            Toast.makeText(context, L10n.tr("Open Alma to answer."), Toast.LENGTH_LONG).show()
            return
        }
        PushCenter.removeApproval(id)
        ApprovalActions.answer(AlmaApplication.app, context.applicationContext, id, word, intent.getStringExtra(ApprovalActions.EXTRA_MAC))
    }
}

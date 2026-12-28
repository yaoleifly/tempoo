// ALMA_DEV_SCREEN=threads: the chat list of a made-up computer with bots, a
// room, two projects and chats of the last days in every state, for looking
// at the page. ALMA_DEV_LAYOUT picks its layout.

package me.yetone.alma.threads

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import me.yetone.alma.app.AppModel
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ComposerDrafts
import me.yetone.alma.chat.Workspace
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.personal.DevBotBackend
import me.yetone.alma.support.JsonValue
import java.time.Instant

@Composable
internal fun DevThreadsSurface(app: AppModel) {
    remember {
        val now = Instant.now()
        fun chat(id: String, title: String, minutes: Long, project: String? = null, status: String? = null, generating: Boolean = false) =
            ChatThread.from(JsonValue.of(
                "id" to id, "title" to title, "workspaceId" to project, "isGenerating" to generating,
                "createdAt" to now.minusSeconds(minutes * 60 + 600).toString(),
                "updatedAt" to now.minusSeconds(minutes * 60).toString(),
                "metadata" to JsonValue.of("gtdStatus" to status),
            ))
        val day = 24 * 60L
        app.devSeedThreads(
            listOfNotNull(
                chat("t-writer", "Writer", 4), chat("r1", "Release room", 9), chat("t-pm", "Product manager", 40),
                chat("c1", "Fix the archive on CI", 2, "w1", generating = true),
                chat("c2", "Weekend trip to Hakone", 30),
                chat("c3", "Settings redesign review", 160, "w1"),
                chat("c4", "Flaky UI tests on the Mac mini", day + 5, "w1"),
                chat("c5", "Pricing table for the docs, with a title too long for one line of a phone", day + 90, "w2"),
                chat("c6", "Tax receipts for October", 3 * day),
                chat("c7", "Tidy the photo folders", 5 * day, status = "done"),
                chat("c8", "Keyboard shortcuts for the editor", 5 * day + 40, "w2"),
                chat("c9", "Notes from the design review", 9 * day, "w2"),
                chat("c10", "A name for the new feature", 12 * day, "w1", status = "in_progress"),
                chat("c11", "Compare the two search libraries", 13 * day, "w1"),
                chat("c12", "Move the build cache", 20 * day, "w1"),
                chat("c13", "Garden plan for spring", 40 * day),
                chat("c14", "An old one", 50 * day, status = "archived"),
            ),
            listOfNotNull(
                Workspace.from(JsonValue.of("id" to "w1", "name" to "alma", "path" to "/Users/me/alma")),
                Workspace.from(JsonValue.of("id" to "w2", "name" to "website", "path" to "/Users/me/website")),
            ),
            unseen = mapOf("c4" to now, "t-pm" to now),
            approvals = listOf(PendingApproval("a1", "c5", null, "Run a command", "npm run deploy", null, false)),
        )
        ComposerDrafts.save(app.pairing?.id, "c2", "Which train")
        val colors = mapOf("designer" to "#8b5cf6", "pm" to "#f59e0b", "tester" to "#0ea5a4")
        fun member(id: String, name: String) = mapOf("botId" to id, "slug" to id, "name" to name, "color" to colors[id])
        app.devUseBackend(DevBotBackend(
            rooms = listOf(mapOf(
                "threadId" to "r1", "title" to "Release room", "mode" to "group",
                "members" to listOf(member("designer", "Designer"), member("pm", "Product manager")),
            )),
            more = listOf("designer" to "Designer", "pm" to "Product manager", "tester" to "Tester").map { (id, name) ->
                mapOf("id" to id, "slug" to id, "name" to name, "color" to colors[id], "isDefault" to false, "enabled" to true, "dmThreadId" to "t-$id")
            },
        ))
        true
    }
    LaunchedEffect(Unit) { app.bots.refresh(app.api) }
    ThreadsView(app)
}

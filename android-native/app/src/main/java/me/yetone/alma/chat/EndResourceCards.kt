// The files and pages a reply hands over (metadata.endResources): what an
// agent sends with `alma send file` into a chat (POST
// /api/threads/:id/send-document), and a turn's deliverables. The desktop
// shows them as cards at the bottom of the message
// (src/components/ChatMessageEndResources.tsx); the phone showed nothing,
// so a reply that was only files came through as an empty row.

package me.yetone.alma.chat

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.unit.dp
import me.yetone.alma.agents.HerdrSent
import me.yetone.alma.agents.SentCaption
import me.yetone.alma.agents.SentFileCard
import me.yetone.alma.design.pressable
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.RemoteImage

data class EndResource(val isFile: Boolean, val target: String, val title: String?, val about: String?) {
    /** What the card is called: the given title, or the file's name. */
    val name: String get() = title ?: if (isFile) HerdrSent.name(target) else target

    val isImage: Boolean get() = isFile && HerdrSent.isImage(target)

    /** The computer's route for the file (`/api/files-abs-binary`, as the
     *  desktop's own previews read files on disk). */
    val route: String? get() = if (isFile) AlmaApi.backendImagePath(target) else null

    /** A page the phone can open itself; a dev server on the computer it can't. */
    val webUrl: String?
        get() {
            if (isFile) return null
            val u = runCatching { java.net.URI(target) }.getOrNull() ?: return null
            val scheme = u.scheme?.lowercase()
            val host = u.host?.lowercase() ?: return null
            if (scheme != "http" && scheme != "https") return null
            if (host == "localhost" || host == "127.0.0.1" || host == "0.0.0.0") return null
            return target
        }

    companion object {
        private val DRIVE = Regex("^[A-Za-z]:[\\\\/]")

        fun from(j: JsonValue): EndResource? {
            fun text(key: String) = j[key]?.string?.trim()?.ifEmpty { null }
            return when (j["type"]?.string) {
                "file" -> {
                    val path = text("path") ?: return null
                    if (!path.startsWith("/") && !path.startsWith("~/") && !DRIVE.containsMatchIn(path)) return null
                    EndResource(true, path, text("title"), text("description"))
                }
                "website" -> EndResource(false, text("target") ?: return null, text("title"), text("description"))
                else -> null
            }
        }
    }
}

/** Under a reply, what it hands over: pictures as pictures, other files as
 *  cards that open them, pages as links, each with what it was said to be. */
@Composable
fun EndResourceCards(resources: List<EndResource>, modifier: Modifier = Modifier) {
    if (resources.isEmpty()) return
    val uri = LocalUriHandler.current
    Column(modifier, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        resources.forEach { r ->
            key(r.target) {
                val route = r.route
                val web = r.webUrl
                when {
                    r.isImage && route != null -> Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                        RemoteImage(route)
                        SentCaption(r.about)
                    }
                    route != null -> SentFileCard(route, r.target, r.name, r.about)
                    web != null -> FileChip(
                        r.name, "", Modifier.pressable { runCatching { uri.openUri(web) } },
                        detail = if (r.about == null) runCatching { java.net.URI(web).host }.getOrNull() else null, caption = r.about,
                    )
                }
            }
        }
    }
}

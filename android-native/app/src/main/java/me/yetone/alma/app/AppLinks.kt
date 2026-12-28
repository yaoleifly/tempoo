package me.yetone.alma.app

import android.content.Context
import me.yetone.alma.chat.FileViewer
import me.yetone.alma.markdown.InAppBrowser
import me.yetone.alma.support.ComposeLink
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.SafeUriHandler
import me.yetone.alma.support.threadLinkId

/**
 * Opens a link tapped in a page of [app]: a file from [app]'s computer, a
 * chat there. The activity provides the one of the computer on screen; a side
 * chat on another computer provides its own.
 *
 * A tapped link never takes the app down (support/SafeUriHandler.kt).
 * A chat's link tapped in a message opens over the page it was tapped on, so
 * Back returns there; sent out as an intent it came back as a chat to land
 * on, the only page over the list, and Back went to the list (Discord: Been).
 */
fun appLinks(context: Context, app: AppModel): SafeUriHandler = SafeUriHandler(context, fileLink = { link ->
    FileViewer.linkPath(link)?.let { FileViewer.openLink(context, app, it); true } ?: false
}) { link ->
    // A reply's compose link: its chat, the words in its composer.
    ComposeLink.parse(link)?.let {
        Haptics.impact(Haptics.Impact.Light)
        (app.root ?: app).composeLink = it
        return@SafeUriHandler true
    }
    // A light tap as the chat comes in, so the jump is felt (Discord: Been).
    threadLinkId(link)?.let {
        Haptics.impact(Haptics.Impact.Light)
        app.open(it, push = true)
        true
    } ?: run {
        // A web page opens in the app (a Custom Tab), over the chat it was
        // tapped in; the browser is one tap further, in the tab's menu
        // (Discord: EC).
        val scheme = runCatching { android.net.Uri.parse(link).scheme?.lowercase() }.getOrNull()
        if (scheme == "http" || scheme == "https") {
            InAppBrowser.open(context, link)
            true
        } else false
    }
}

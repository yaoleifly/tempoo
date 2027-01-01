// Which road the phone takes to the Mac, as a small glyph beside a root
// screen's title: Wi-Fi for the local network, a globe for the relay.

package me.yetone.alma.app

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.layoutId
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import me.yetone.alma.design.*
import me.yetone.alma.relay.DirectRoad
import me.yetone.alma.relay.TunnelRoute

@Composable
fun RouteTitle(
    app: AppModel,
    title: String,
    chevron: Boolean = false,
    modifier: Modifier = Modifier,
    /** A template mark before the title (the agents page's herdr mark):
     *  20pt, 1pt more room after it. */
    mark: Int? = null,
    /** The chat list's: the dot first and the name in grey, under faces and
     *  titles that are the page's heading (iOS ComputerLine). */
    quiet: Boolean = false,
    /** What the title picks, on the page whose title picks a workspace. */
    face: TitleFace? = null,
) {
    val route: TunnelRoute? = app.shownRoute
    // A row of mark, title, chevron and route glyph, 5dp apart. Squeezed
    // (a narrow phone's chat list: back button and two groups, OnePlus
    // 13T), the route glyph goes first, since the computer button beside
    // it badges the same road, and the title truncates after that; a
    // title left a lone "…" beside its glyphs read as broken.
    androidx.compose.ui.layout.Layout(
        modifier = modifier,
        content = {
            if (face?.name != null) {
                me.yetone.alma.agents.WorkspaceTile(face.icon, face.name, Modifier.layoutId("mark"))
            } else if (mark != null) {
                androidx.compose.foundation.Image(
                    androidx.compose.ui.res.painterResource(mark), null,
                    Modifier.layoutId("mark").padding(end = 1.dp).size(20.dp),
                    colorFilter = androidx.compose.ui.graphics.ColorFilter.tint(Theme.Text.primary),
                )
            }
            T(title, if (quiet) IosFont.callout else IosFont.headline, if (quiet) Theme.Text.secondary else Theme.Text.primary, Modifier.layoutId("title"), maxLines = 1)
            if (chevron) Sym("chevron.down", 9.dp, Sys.secondaryLabel, Modifier.layoutId("chevron"))
            AnimatedVisibility(route != null, Modifier.layoutId("route"), enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
                Sym(routeSymbol(route, app.shownRoad), 11.dp, Sys.secondaryLabel, Modifier.padding(start = 2.dp),
                    contentDescription = routeSpoken(route, app.shownRoad))
            }
            if (face?.waits == true) {
                androidx.compose.foundation.layout.Box(
                    Modifier.layoutId("waits").size(6.dp)
                        .background(Theme.Status.waiting, androidx.compose.foundation.shape.CircleShape)
                        .semantics { contentDescription = me.yetone.alma.support.L10n.tr("Another workspace needs you") },
                )
            }
            // A link that is up goes without saying there.
            app.shownLinkDot?.takeIf { face == null || it != LinkDot.Up }?.let { dot ->
                val color by androidx.compose.animation.animateColorAsState(dot.color(), Motion.snappy(), label = "linkDot")
                androidx.compose.foundation.layout.Box(
                    Modifier.layoutId("dot").size(6.dp)
                        .background(color, androidx.compose.foundation.shape.CircleShape)
                        .semantics { contentDescription = me.yetone.alma.support.L10n.tr(dot.spoken) },
                )
            }
        },
    ) { ms, c ->
        val gap = (if (quiet) 7.dp else 5.dp).roundToPx()
        val loose = c.copy(minWidth = 0, minHeight = 0)
        fun m(id: String) = ms.firstOrNull { it.layoutId == id }
        val markP = m("mark")?.measure(loose)
        val chevP = m("chevron")?.measure(loose)
        val routeP = m("route")?.measure(loose)?.takeIf { it.width > 0 }
        val waitsP = m("waits")?.measure(loose)
        val dotP = m("dot")?.measure(loose)
        val titleM = m("title")!!
        fun span(vararg ps: androidx.compose.ui.layout.Placeable?) = ps.filterNotNull().sumOf { it.width + gap }
        val fixed = span(markP, chevP, waitsP, dotP)
        val natural = titleM.maxIntrinsicWidth(c.maxHeight)
        // The route glyph stays while the title keeps a word's worth (or all of itself).
        val keepRoute = routeP != null && (c.maxWidth == androidx.compose.ui.unit.Constraints.Infinity ||
            c.maxWidth - fixed - span(routeP) >= minOf(natural, 56.dp.roundToPx()))
        val shownRoute = if (keepRoute) routeP else null
        val titleMax = if (c.maxWidth == androidx.compose.ui.unit.Constraints.Infinity) c.maxWidth
            else (c.maxWidth - fixed - span(shownRoute)).coerceAtLeast(0)
        val titleP = titleM.measure(loose.copy(maxWidth = titleMax))
        val parts = if (quiet) listOfNotNull(dotP, markP, titleP, chevP, shownRoute) else listOfNotNull(markP, titleP, chevP, waitsP, shownRoute, dotP)
        val w = (parts.sumOf { it.width } + gap * (parts.size - 1)).coerceIn(c.minWidth, c.maxWidth)
        val h = parts.maxOf { it.height }.coerceIn(c.minHeight, c.maxHeight)
        layout(w, h) {
            var x = 0
            for (p in parts) { p.place(x, (h - p.height) / 2); x += p.width + gap }
        }
    }
}

/** What stands with the title of a page whose title picks a workspace: the
 *  one chosen, by its mark, and whether another waits on you. */
class TitleFace(val name: String? = null, val icon: androidx.compose.ui.graphics.ImageBitmap? = null, val waits: Boolean = false)

/** The road to the Mac while there is one. Screenshot runs may pin it with
 *  ALMA_DEV_ROUTE=direct | relay (other values of that flag are herdr routes). */
val AppModel.shownRoute: TunnelRoute?
    get() {
        when (me.yetone.alma.support.DevFlags.env("ALMA_DEV_ROUTE")) {
            "direct" -> return TunnelRoute.Direct
            "relay" -> return TunnelRoute.Relay
        }
        return if (status.isOnline) route else null
    }

/** The link to the Mac as a dot after a root screen's title, so its colour
 *  answers at a glance whether the phone can reach the computer (Discord:
 *  CHENTUOYAN): green connected, amber connecting, red cut off. Port of
 *  iOS `LinkDot`. */
enum class LinkDot(val spoken: String) {
    Up("Connected"), Connecting("Connecting…"), Down("Not connected");

    @Composable
    fun color(): androidx.compose.ui.graphics.Color = when (this) {
        Up -> Theme.Status.done
        Connecting -> Theme.Status.waiting
        Down -> Theme.Status.failed
    }
}

/** The title's dot; none before a computer is paired. */
val AppModel.shownLinkDot: LinkDot?
    get() {
        if (shownRoute != null) return LinkDot.Up
        return when (status) {
            ConnectionStatus.Online -> LinkDot.Up
            ConnectionStatus.Connecting -> LinkDot.Connecting
            is ConnectionStatus.Offline -> LinkDot.Down
            else -> null
        }
    }

/** Which direct road while the Mac is reached directly. Screenshot runs pin
 *  it with ALMA_DEV_ROAD=lan | tailscale | vpn | internet beside ALMA_DEV_ROUTE=direct. */
val AppModel.shownRoad: DirectRoad?
    get() {
        if (me.yetone.alma.support.DevFlags.env("ALMA_DEV_ROUTE") == "direct") {
            return when (me.yetone.alma.support.DevFlags.env("ALMA_DEV_ROAD")) {
                "lan" -> DirectRoad.Lan
                "tailscale" -> DirectRoad.Tailscale
                "vpn" -> DirectRoad.Vpn
                "internet" -> DirectRoad.Internet
                else -> null
            }
        }
        return if (shownRoute == TunnelRoute.Direct) road else null
    }

/** The title's glyph for the road: Wi-Fi on the LAN, linked nodes straight
 *  across the internet (Tailscale, a public address, a WebRTC hole), a globe
 *  through the relay. Port of `TunnelRoute.symbol`. */
internal fun routeSymbol(route: TunnelRoute?, road: DirectRoad?): String = when {
    route != TunnelRoute.Direct -> "globe"
    road == DirectRoad.Tailscale || road == DirectRoad.Vpn || road == DirectRoad.Internet -> "point.3.connected.trianglepath.dotted"
    else -> "wifi"
}

internal fun routeSpoken(route: TunnelRoute?, road: DirectRoad?): String = when {
    route != TunnelRoute.Direct -> "Via relay"
    road == DirectRoad.Tailscale -> "Direct over Tailscale"
    road == DirectRoad.Vpn -> "Direct over VPN"
    road == DirectRoad.Internet -> "Direct over the internet"
    else -> "Local network"
}

/**
 * The road as a badge on the computer's own button: shown on the
 * computer's screen, centred in it, one glyph rather than a sticker pressed
 * against the frame. The screen's middle is 1.5pt above the "display"
 * glyph's, its stand taking the bottom. Port of `RouteBadge`.
 */
@Composable
fun RouteBadge(app: AppModel, content: @Composable () -> Unit) {
    val route = app.shownRoute
    androidx.compose.foundation.layout.Box(contentAlignment = Alignment.Center) {
        content()
        AnimatedVisibility(route != null, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy()),
            modifier = Modifier.offset(y = (-1.5).dp)) {
            Sym(routeSymbol(route, app.shownRoad), 7.dp, Sys.secondaryLabel,
                contentDescription = routeSpoken(route, app.shownRoad))
        }
    }
}

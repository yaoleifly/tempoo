// The computer whose Alma the thread list drives, in the list's navigation
// bar: the title opens a menu of every paired computer (the one on screen
// checked) and Add a Device. Picking one switches the whole app to it, as
// Settings' device list does.

package me.yetone.alma.threads

import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import me.yetone.alma.agents.AgentRoute
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.RouteTitle
import me.yetone.alma.design.*
import me.yetone.alma.pairing.PairingView
import me.yetone.alma.support.Haptics

/** The menu's rows: every computer, All Computers (herdr's merged list,
 *  when several computers have herdr), then Add a Device. */
internal fun computerMenuItems(app: AppModel, agents: Boolean = false, add: () -> Unit): List<MenuItem> {
    // Over herdr's list with several computers in it, the pick is the list's
    // computer: All Computers, or the one picked (Discord: xsw).
    val listed = agents && app.agentComputers.size > 1
    val shown = app.agentsComputerShown
    return app.pairings.map { p ->
        // Online or not under each name, so a computer that is away is seen
        // before it is picked (Discord: jjb).
        MenuItem(p.title, "desktopcomputer", checked = if (listed) shown == p.id else p.id == app.pairing?.id, subtitle = app.presenceLine(p)) {
            Haptics.selection()
            // Picking one computer narrows herdr's list to it, as its own
            // menu does: a Mac picked up top that left every Mac's agents
            // listed read as the filter being broken.
            if (app.agentComputers.size > 1 && app.agentComputers.any { it.first == p.id }) app.agentsComputer = p.id
            if (p.id != app.pairing?.id) app.switchTo(p.id)
        }
    } + allComputersItem(app, listed && shown.isEmpty()) + MenuItem.Divider + MenuItem("Add a device", "plus") { add() }
}

/** Chats are each computer's own, but herdr lists every computer's agents
 *  as one: that list is a pick here too, not a detour through one
 *  computer's herdr page (X: @Orz_C). */
private fun allComputersItem(app: AppModel, checked: Boolean): List<MenuItem> =
    if (app.agentComputers.size < 2) emptyList()
    else listOf(
        MenuItem("All Computers", "square.stack", checked = checked) {
            Haptics.selection()
            app.agentsComputer = ""
            app.requestedThreadId = AgentRoute.HOME
        },
    )

/** The bar's title. With more than one computer it names the one on screen. */
@Composable
fun ComputerTitle(
    app: AppModel, title: String, device: Boolean = false, agents: Boolean = false, quiet: Boolean = false,
    /** Said in place of the computer's name: the workspace chosen in it. */
    chosen: String? = null,
    face: me.yetone.alma.app.TitleFace? = null,
    /** After the computers in its menu. */
    more: List<MenuItem> = emptyList(),
) {
    var open by remember { mutableStateOf(false) }
    var adding by remember { mutableStateOf(false) }
    val several = app.pairings.size > 1
    val opens = app.pairing != null || more.isNotEmpty()
    // Over herdr's list the title names the computers it lists.
    val listed = if (agents && app.agentComputers.size > 1) app.agentsComputerShown.let { id ->
        if (id.isEmpty()) "All Computers" else app.agentComputers.firstOrNull { it.first == id }?.second
    } else null
    Box {
        RouteTitle(
            app, chosen ?: listed ?: if (several || device) app.pairing?.title ?: title else title, chevron = opens, quiet = quiet, face = face,
            modifier = Modifier.clickable(remember { MutableInteractionSource() }, null, enabled = opens) {
                Haptics.selection()
                open = true
            },
        )
        IosMenu(open, { open = false }, computerMenuItems(app, agents) { adding = true } + (if (more.isEmpty()) emptyList() else listOf(MenuItem.Divider) + more), offset = DpOffset(0.dp, 30.dp), alignment = if (quiet) Alignment.TopStart else Alignment.TopCenter)
    }
    if (adding) AddDeviceSheet(app) { adding = false }
}

/** A sidebar's bar has no room for a title: the computer gets a row of its
 *  own above the list. With one computer too, since the dot after the name is
 *  the only place the page tells whether the phone reaches it (Discord:
 *  CHENTUOYAN), and iOS's sidebar names it as well. */
@Composable
fun ComputerRow(app: AppModel, modifier: Modifier = Modifier) {
    if (app.pairing == null) return
    var open by remember { mutableStateOf(false) }
    var adding by remember { mutableStateOf(false) }
    Box(modifier) {
        Row(
            Modifier.clickable(remember { MutableInteractionSource() }, null) {
                Haptics.selection()
                open = true
            }.padding(vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Sym("desktopcomputer", 15.dp, Theme.Text.secondary)
            Spacer(Modifier.width(7.dp))
            RouteTitle(app, app.pairing?.title ?: "", chevron = true)
        }
        IosMenu(open, { open = false }, computerMenuItems(app) { adding = true }, offset = DpOffset(0.dp, 30.dp))
    }
    if (adding) AddDeviceSheet(app) { adding = false }
}

@Composable
private fun AddDeviceSheet(app: AppModel, done: () -> Unit) {
    IosSheet(onDismiss = done, grabber = false) {
        Box(Modifier.fillMaxSize()) {
            PairingView(app, onDone = done)
        }
    }
}

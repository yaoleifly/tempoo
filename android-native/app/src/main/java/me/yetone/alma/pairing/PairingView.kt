// First run: camera-first pairing gate. Scan the QR from the Mac's
// Settings → Remote Access, or paste the link. Settings presents it again
// to add another Mac.

package me.yetone.alma.pairing

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import me.yetone.alma.R
import me.yetone.alma.app.AppModel
import me.yetone.alma.design.*
import me.yetone.alma.support.Haptics

@Composable
fun PairingView(app: AppModel, onDone: (() -> Unit)? = null) {
    var scanning by remember { mutableStateOf(false) }
    var pasting by remember { mutableStateOf(false) }
    var pasted by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }

    fun apply(raw: String) {
        val link = PairingLink.parse(raw)
        if (link == null) {
            error = "That isn't an Alma pairing link."
            Haptics.notify(Haptics.Notify.Error)
            return
        }
        try {
            app.pair(link)
            Haptics.notify(Haptics.Notify.Success)
            onDone?.invoke()
        } catch (e: Throwable) {
            error = me.yetone.alma.support.ErrorText.of(e, e.toString())
        }
    }

    Box(Modifier.fillMaxSize().background(Theme.Surface.background).systemBarsPadding()) {
        Column(Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
            Spacer(Modifier.weight(1f))
            Image(
                me.yetone.alma.app.appIconPainter(me.yetone.alma.app.AppIconManager.displayDrawableRes(LocalDark.current), 88.dp),
                contentDescription = null,
                modifier = Modifier.size(88.dp).clip(RoundedCornerShape(22.dp)),
            )
            Spacer(Modifier.height(28.dp))
            T(if (onDone == null) "Alma" else "Add a device", sysFont(34, FontWeight.Bold), Sys.label)
            Spacer(Modifier.height(6.dp))
            T(
                if (onDone == null) "Your computer's agent, in your pocket." else "Switch between your devices in Settings.",
                IosFont.body, Sys.secondaryLabel,
            )
            Spacer(Modifier.weight(1f))
            Column(Modifier.padding(horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp)) {
                // `.frame(height: 50)` plus the bordered style's 7pt above and below:
                // measured 64pt on iOS.
                ProminentButton(Modifier.fillMaxWidth(), radius = 14.dp, height = 64.dp, onClick = { scanning = true }) {
                    IosLabel("Scan QR code", "qrcode.viewfinder", IosFont.body.semibold)
                }
                T(
                    "Paste a pairing link", IosFont.subheadline.medium, Sys.secondaryLabel,
                    Modifier.pressable { pasting = true }.padding(vertical = 6.dp),
                )
            }
            T(
                "On your computer, open Alma → Settings → Remote Access.", IosFont.footnote, Sys.tertiaryLabel,
                Modifier.padding(top = 18.dp, bottom = 24.dp), align = TextAlign.Center,
            )
        }
        if (onDone != null) {
            Box(
                Modifier.align(Alignment.TopEnd).padding(16.dp).size(30.dp).clip(CircleShape)
                    .background(Sys.primary.copy(alpha = 0.07f)).pressable { onDone() },
                contentAlignment = Alignment.Center,
            ) { Sym("xmark", 13.dp, Sys.secondaryLabel, contentDescription = "Close") }
        }
    }

    FullScreenCover(scanning, { scanning = false }, darkTop = true) {
        QRScannerView(onCode = { code -> scanning = false; apply(code) }, onCancel = { scanning = false })
    }
    if (pasting) {
        IosAlert(
            title = "Paste pairing link",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel) { pasted = "" },
                AlertButton("Connect") { apply(pasted); pasted = "" },
            ),
            onDismiss = { pasting = false },
            field = AlertField("alma://connect?…", pasted, { pasted = it }, autocap = false),
        )
    }
    error?.let { msg ->
        IosAlert("Couldn't pair", msg, listOf(AlertButton("OK") { error = null }), onDismiss = { error = null })
    }
}

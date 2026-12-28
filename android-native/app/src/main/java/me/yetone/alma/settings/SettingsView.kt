// Phone settings are deliberately small: everything else belongs to the Mac.
// Port of Settings/SettingsView.swift: a large sheet holding its own
// navigation stack (Terminal Font, Color Scheme, Connection log pages).

package me.yetone.alma.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.pulltorefresh.PullToRefreshDefaults
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.AppIconManager
import me.yetone.alma.app.Appearance
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.ConnectionStatus
import me.yetone.alma.app.NotificationStatus
import me.yetone.alma.app.PushCenter
import me.yetone.alma.artifacts.TerminalFont
import me.yetone.alma.artifacts.TerminalScheme
import me.yetone.alma.design.*
import me.yetone.alma.design.rememberSheetState
import me.yetone.alma.pairing.Pairing
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.Row
import me.yetone.alma.pairing.PairingView
import me.yetone.alma.pairing.PairingPresence
import me.yetone.alma.pairing.PairingPresenceProbe
import me.yetone.alma.relay.DirectRoad
import me.yetone.alma.relay.TunnelRoute
import me.yetone.alma.support.L10n
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.AppUpdate
import me.yetone.alma.support.Platform
import kotlin.math.roundToInt
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import me.yetone.alma.support.sharedStateOf

private object SettingsPage {
    const val APP_ICON = "app.icon"
    const val FONT = "terminal.font"
    const val SCHEME = "terminal.scheme"
    const val LOG = "connection.log"
    const val VOICE = "voice.input"
    const val PHRASES = "quick.phrases"
    const val SKILLS = "skills"
    const val BOTS = "personal.bots"
    const val FEATURES = "features"
    const val AGENTS = "coding.agents"
    const val QUOTA = "quota"
    const val USAGE = "usage"
    const val MODEL = "model."
}


@Composable
fun SettingsView(app: AppModel, onDismiss: () -> Unit) {
    val sheet = rememberSheetState()
    val providers = remember(app.pairing?.id) { ProvidersStore() }
    val scope = rememberCoroutineScope()
    /** `dismiss()`: the sheet slides away, then leaves the composition. */
    fun dismiss() {
        scope.launch { sheet.hide() }.invokeOnCompletion { onDismiss() }
    }
    // The Mac a Forget is waiting to be confirmed for.
    var forgetting by remember { mutableStateOf<Pairing?>(null) }
    var adding by remember { mutableStateOf(DevFlags.env("ALMA_DEV_SCREEN") == "addmac") }
    val path = rememberNavPath()

    LaunchedEffect(Unit) { app.refreshNotificationStatus() }
    LaunchedEffect(Unit) { app.refreshDesktopUpdate() }
    // Dev: open straight onto Settings → Voice Input.
    LaunchedEffect(Unit) {
        when (DevFlags.env("ALMA_DEV_SCREEN")) {
            "appicon" -> path.push(SettingsPage.APP_ICON)
            "voiceinput" -> path.push(SettingsPage.VOICE)
            "termfont" -> path.push(SettingsPage.FONT)
            "scheme" -> path.push(SettingsPage.SCHEME)
            "connlog" -> path.push(SettingsPage.LOG)
            "features" -> path.push(SettingsPage.FEATURES)
            "codingagents" -> path.push(SettingsPage.AGENTS)
            "quota" -> path.push(SettingsPage.QUOTA)
            "usage" -> path.push(SettingsPage.USAGE)
            "toolmodel" -> path.push(SettingsPage.MODEL + BackgroundModel.Tool.name)
            "translationmodel" -> path.push(SettingsPage.MODEL + BackgroundModel.Translation.name)
        }
        if (DevFlags.env("ALMA_DEV_CONFIRM") == "forget") forgetting = app.pairing ?: app.pairings.firstOrNull()
    }
    // Coming back from the system's notification settings or launcher.
    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) {
        PushCenter.refresh()
        AppIconManager.refresh()
    }

    IosSheet(onDismiss = onDismiss, state = sheet, background = Theme.Surface.grouped, grabber = false) {
        androidx.compose.runtime.CompositionLocalProvider(me.yetone.alma.design.LocalSectionFill provides Sys.tertiarySystemBackground) {
        Box(Modifier.fillMaxSize()) {
            NavStack(
                path,
                background = Theme.Surface.grouped,
                root = {
                    SettingsRoot(
                        app,
                        dismiss = ::dismiss,
                        forget = { forgetting = it },
                        add = { adding = true },
                        push = { path.push(it) },
                    )
                },
                page = { id ->
                    if (id.startsWith(ProvidersStore.DETAIL)) ProviderDetail(app, providers, id.removePrefix(ProvidersStore.DETAIL))
                    else if (id.startsWith(SettingsPage.MODEL)) BackgroundModelPicker(app, BackgroundModel.valueOf(id.removePrefix(SettingsPage.MODEL)))
                    else when (id) {
                        SettingsPage.APP_ICON -> AppIconPicker()
                        SettingsPage.FONT -> TerminalFontPicker()
                        SettingsPage.SCHEME -> TerminalSchemePicker()
                        SettingsPage.LOG -> ConnectionLogView(app)
                        SettingsPage.VOICE -> VoiceInputSettings()
                        SettingsPage.PHRASES -> QuickPhrasesEditor()
                        SettingsPage.SKILLS -> SkillsSettings(app)
                        SettingsPage.FEATURES -> FeaturesSettings(app)
                        SettingsPage.AGENTS -> CodingAgentsSettings(app)
                        SettingsPage.QUOTA -> QuotaPage(app)
                        SettingsPage.USAGE -> UsagePage(app)
                        ProvidersStore.PAGE -> ProvidersSettings(app, providers)
                        ProvidersStore.ADD -> AddProviderPage(app, providers)
                        SettingsPage.BOTS -> me.yetone.alma.personal.BotsDirectoryPage(app) { tid ->
                            dismiss()
                            app.requestedPush = true
                            app.requestedThreadId = tid
                        }
                    }
                },
            )
        }
        }
    }

    forgetting?.let { p ->
        IosConfirmationDialog(
            title = "Forget ${p.title}?",
            message = "You'll need to scan the QR code again to reconnect.",
            buttons = listOf(
                AlertButton("Cancel", AlertButton.Role.Cancel),
                AlertButton("Forget", AlertButton.Role.Destructive) {
                    // Leaving the Mac on screen rebuilds the list behind this sheet.
                    if (p.id == app.pairing?.id) dismiss()
                    app.forget(p.id)
                },
            ),
            onDismiss = { forgetting = null },
        )
    }

    if (adding) {
        IosSheet(onDismiss = { adding = false }, grabber = false) {
            Box(Modifier.fillMaxSize()) {
                PairingView(app, onDone = { adding = false; dismiss() })
            }
        }
    }
}

@Composable
private fun SettingsRoot(
    app: AppModel,
    dismiss: () -> Unit,
    forget: (Pairing) -> Unit,
    add: () -> Unit,
    push: (String) -> Unit,
) {
    val pairings = app.pairings
    val current = app.pairing
    val status = app.notificationStatus
    // `@AppStorage`: the pickers bump these counters on every change.
    @Suppress("UNUSED_VARIABLE") val fontTick = TerminalFont.changed
    @Suppress("UNUSED_VARIABLE") val schemeTick = TerminalScheme.changed
    val fontTitle = TerminalFont.current.title
    val schemeTitle = TerminalScheme.title(TerminalScheme.choice)
    // The other paired devices: online or not, as the relay last said; asked
    // now and every 20 s while Settings is open (Discord: jjb).
    val presence = app.presence
    LaunchedEffect(pairings.map { it.id }, current?.id) {
        while (isActive) {
            app.probePresence(minGapMs = 5_000L)
            delay(20_000)
        }
    }

    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        Staged {
        Column(
            Modifier.fillMaxSize().glassSource().verticalScroll(rememberScrollState())
                .padding(top = SettingsGrid.sheetTop + SettingsGrid.navBarH + SettingsGrid.rootTop).iosBottomSafeArea(),
        ) {
            IosSection(
                header = if (pairings.size > 1) "Your Devices" else "Your Device",
                footer = if (pairings.size > 1) "Alma shows one device at a time. Notifications arrive from all of them; tapping one opens its device." else null,
            ) {
                pairings.forEach { p ->
                    val active = p.id == current?.id
                    SwipeRow(trailing = listOf(SwipeAction("Forget", "trash", Sys.red) { forget(p) }), fullSwipe = false, always = true) {
                        IosRow(
                            Modifier.background(LocalSectionFill.current ?: Theme.Surface.cell),
                                onClick = {
                                if (!active) {
                                    Haptics.selection()
                                    // Settings stays open on the computer
                                    // picked (Discord: Been): RootView holds it.
                                    app.switchTo(p.id)
                                }
                            },
                            separatorInset = SettingsGrid.iconRowRuleInset,
                        ) {
                            Box(Modifier.width(SettingsGrid.iconWidth), contentAlignment = Alignment.Center) {
                                Sym("desktopcomputer", 17.dp, Sys.secondaryLabel)
                            }
                            Spacer(Modifier.width(SettingsGrid.rowGapX))
                            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
                                T(p.title, IosFont.body, Theme.Text.primary, maxLines = 1)
                                val state = presence[p.id]
                                if (active) Row(verticalAlignment = Alignment.CenterVertically) {
                                    PresenceDot(statusDot(app))
                                    Spacer(Modifier.width(5.dp))
                                    StatusText(app)
                                } else if (state != null) Row(verticalAlignment = Alignment.CenterVertically) {
                                    PresenceDot(if (state == PairingPresence.Online) Theme.Status.done else Sys.gray3)
                                    Spacer(Modifier.width(5.dp))
                                    T(if (state == PairingPresence.Online) "Online" else "Offline", IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                                }
                                else T("Paired ${dateOnly(p.pairedAt)}", IosFont.footnote, Sys.secondaryLabel, maxLines = 1)
                            }
                            // HStack(spacing: 12) around Spacer(minLength: 8).
                            Spacer(Modifier.width(if (active) SettingsGrid.checkGapX else SettingsGrid.trailingGapX))
                            if (active) Sym("checkmark", 15.dp, Theme.accent)
                        }
                    }
                }
                IosRow(onClick = add, separator = pairings.size > 1) {
                    IosLabel("Add a Device", "plus", IosFont.body, Theme.Text.primary, listRow = true)
                }
                if (pairings.size > 1) UpdateAllDevicesRow(app)
            }

            if (current != null) {
                IosSection(header = if (pairings.size > 1) current.title else "Connection") {
                    Labeled("Host", current.link.host)
                    Labeled("Encryption", if (current.link.e2e) "End-to-end" else "Transport only")
                    Labeled("Paired", dateTime(current.pairedAt))
                    DesktopUpdateRows(app)
                    IosRow(onClick = { forget(current) }, separator = false) {
                        T("Forget This Device", IosFont.body, Sys.red)
                    }
                }
            }

            if (current != null) {
                // Automatic: the LAN, then Tailscale, then the relay (iOS: Settings → Advanced).
                IosSection {
                    RoutePreferenceRow(separator = true)
                    IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                        T("Local Wi-Fi notice", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                        IosToggle(me.yetone.alma.app.LocalRouteNotice.on, { me.yetone.alma.app.LocalRouteNotice.set(it) })
                    }
                }
            }

            IosSection(header = "Notifications", footer = notificationsFooter(app)) {
                val leadRows = current != null
                when {
                    status.isOn -> {
                        NotifyRows(last = app.pushCapable != false && !leadRows)
                        if (app.pushCapable == false) Labeled("Delivery", if (app.pushBlocked == "relay") "Not supported by this relay" else "Needs Remote Access", valueColor = Theme.Status.waiting, separator = leadRows)
                    }
                    status == NotificationStatus.Denied -> {
                        Labeled("Notifications", "Off")
                        IosRow(onClick = { PushCenter.openSystemSettings() }, separator = leadRows) {
                            T("Turn on in Android Settings", IosFont.body, Theme.accent)
                        }
                    }
                    else -> {
                        val scope = rememberCoroutineScope()
                        IosRow(onClick = { scope.launch { app.requestNotifications() } }, separator = leadRows) {
                            T("Enable notifications", IosFont.body, Theme.accent)
                        }
                    }
                }
                if (leadRows) LeadMuteRows(app)
            }

            if (app.bots.supported) {
                IosSection(header = "Personal Bots & Rooms") {
                    val pending = app.bots.pendingProposals.size
                    val subtitle = if (pending > 0) {
                        when (L10n.lang) { "zh" -> L10n.zh("$pending 个新提案"); "ko" -> "새 제안 ${pending}개"; else -> "$pending new" }
                    } else {
                        "${app.bots.bots.size} bots · ${app.bots.rooms.size} rooms"
                    }
                    IosRow(onClick = { push(SettingsPage.BOTS) }, separator = false) {
                        Sym("person.2", 17.dp, Theme.accent)
                        Spacer(Modifier.width(10.dp))
                        T("Bots & Rooms", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                        T(
                            subtitle,
                            IosFont.footnote,
                            if (pending > 0) Theme.accent else Sys.secondaryLabel,
                            maxLines = 1,
                        )
                        Spacer(Modifier.width(6.dp))
                        Disclosure()
                    }
                }
            }
            // What the phone shows of the computer on screen (ThreadsView):
            // herdr only opens on herdr, and Alma only can't open on it
            // (Discord: royce).
            val shownNow = (if (PhoneUse.choice != PhoneUse.COMPUTER || app.settingsKnown) PhoneUse.shown(app.settings, app.agents?.available) else null)
                ?: me.yetone.alma.support.Defaults.string(PhoneUse.shownKey(app.pairing?.id)) ?: PhoneUse.BOTH
            IosSection(footer = if (shownNow == PhoneUse.BOTH) "herdr opens on the agent you had open last." else null) {
                MenuRow(
                    "Use", PhoneUse.label(PhoneUse.choice),
                    PhoneUse.ALL.map { v -> MenuItem(PhoneUse.label(v), checked = v == PhoneUse.choice) { PhoneUse.set(v) } },
                )
                var launch by remember { mutableStateOf(me.yetone.alma.support.Defaults.string(LaunchPage.KEY) ?: LaunchPage.HOME) }
                if (shownNow != PhoneUse.HERDR) IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                    T("Open at Launch", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    Box(Modifier.width(SettingsGrid.inlinePickerW)) {
                        SegmentedPicker(
                            if (shownNow == PhoneUse.BOTH) listOf(LaunchPage.HOME, LaunchPage.CHATS, LaunchPage.HERDR) else listOf(LaunchPage.HOME, LaunchPage.CHATS),
                            if (shownNow == PhoneUse.ALMA && launch == LaunchPage.HERDR) LaunchPage.HOME else launch,
                            { when (it) { LaunchPage.HERDR -> "herdr"; LaunchPage.CHATS -> "Chats"; else -> "Alma" } },
                            { launch = it; me.yetone.alma.support.Defaults.set(LaunchPage.KEY, it) },
                        )
                    }
                }
                // The computer's own setting (agents/HerdrSleepSetting.kt).
                app.agents?.let { AgentSleepRow(it) }
                // The hint over a working agent offering a game (X: @Orz_C).
                IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                    T("Games hint", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(!me.yetone.alma.agents.GamesHint.off, { me.yetone.alma.agents.GamesHint.turnOff(!it) })
                }
            }

            if (current != null) {
                // How the chats inside a project card and a GTD section sort,
                // as iOS's Chat Order: Pinned and Recent are this phone's;
                // Manual order is the computer's dragged order (X: @iamforu_).
                val projectsSort = me.yetone.alma.threads.ChatSortPrefs.projects(app)
                val gtdSort = me.yetone.alma.threads.ChatSortPrefs.gtd
                IosSection(
                    header = "Chat Order",
                    footer = if (projectsSort == me.yetone.alma.threads.ChatSort.Manual) "Keep the order you dragged chats into on your computer. Synced with desktop." else null,
                ) {
                    for ((layout, title) in listOf(me.yetone.alma.threads.ThreadsLayout.Projects to "Projects", me.yetone.alma.threads.ThreadsLayout.Gtd to "GTD")) {
                        val sort = if (layout == me.yetone.alma.threads.ThreadsLayout.Gtd) gtdSort else projectsSort
                        MenuRow(
                            title, sort.label,
                            me.yetone.alma.threads.ChatSort.options(layout, paired = true).map { o ->
                                MenuItem(o.label, o.symbol, checked = o == sort) {
                                    Haptics.selection(); me.yetone.alma.threads.ChatSortPrefs.set(app, layout, o)
                                }
                            },
                            separator = layout == me.yetone.alma.threads.ThreadsLayout.Projects,
                        )
                    }
                }
                IosSection(
                    footer = "By default, only the main Lead chat appears in Unread; child chats stay expandable under it, and approval or question alerts always show. Synced with desktop.",
                ) {
                    IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                        T("Fold a Lead's Chats Under It", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        IosToggle(app.foldLeadThreads, { Haptics.selection(); app.setFoldLeadThreads(it) })
                    }
                    IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                        T("Show Lead child chats in Unread", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
                        IosToggle(app.showLeadChildrenInUnread, { Haptics.selection(); app.setShowLeadChildrenInUnread(it) })
                    }
                }
            }

            if (app.api != null) FoldSection(app)

            IosSection {
                Labeled("Quick Phrases", "", disclosure = true) { push(SettingsPage.PHRASES) }
                Labeled("Skills", "", disclosure = true) { push(SettingsPage.SKILLS) }
                if (app.api != null) Labeled("Features to Show", Feature.summary(app.settings.hiddenFeatures), Sys.secondaryLabel, disclosure = true) { push(SettingsPage.FEATURES) }
                Labeled("Providers", "", separator = app.api != null, disclosure = true) { push(ProvidersStore.PAGE) }
                if (app.api != null) Labeled("Coding Agents", "", disclosure = true) { push(SettingsPage.AGENTS) }
                if (app.api != null) Labeled("Quota Left", "", disclosure = true) { push(SettingsPage.QUOTA) }
                if (app.api != null) Labeled("Usage", "", disclosure = true) { push(SettingsPage.USAGE) }
                if (app.api != null) BackgroundModelRow(app, BackgroundModel.Tool) { push(SettingsPage.MODEL + it.name) }
            }

            IosSection(header = "Appearance") {
                // iOS: a 61pt row, the control's top 15pt in (equal-size shots).
                Box(Modifier.fillMaxWidth().padding(SettingsGrid.pickerRowPadding)) {
                    SegmentedPicker(
                        listOf("system", "light", "dark"), Appearance.raw,
                        { when (it) { "light" -> "Light"; "dark" -> "Dark"; else -> "System" } },
                        { Appearance.set(it) },
                    )
                }
                ListSeparator(Modifier.padding(horizontal = SettingsGrid.cardPadX))
                IosRow(Modifier.beforeTap(::warmAppIcons), onClick = { push(SettingsPage.APP_ICON) }) {
                    T("App Icon", IosFont.body, Theme.Text.primary, maxLines = 1)
                    Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
                    T(AppIconManager.current.title, IosFont.body, Sys.secondaryLabel, maxLines = 1)
                    Spacer(Modifier.width(SettingsGrid.inlineGapX))
                    AppIconThumbnail(AppIconManager.current, 24.dp)
                    Spacer(Modifier.width(SettingsGrid.accessoryGapX))
                    Disclosure()
                }
                // Text Size (Discord: Sam, EC): every text in Alma a step smaller or larger.
                Column(Modifier.fillMaxWidth().padding(SettingsGrid.pickerRowPadding)) {
                    T("Text Size", IosFont.body, Theme.Text.primary, Modifier.padding(bottom = 10.dp), maxLines = 1)
                    SegmentedPicker(
                        me.yetone.alma.design.TextSize.entries.toList(), me.yetone.alma.design.TextSizePref.current,
                        { it.title },
                        { me.yetone.alma.design.TextSizePref.set(it) },
                    )
                }
                // The phone's own font instead of Inter (Discord: jym).
                IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                    T("System font", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.design.SystemFont.on, { me.yetone.alma.design.SystemFont.set(it) })
                }
                IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                    T("Visual effects", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.design.VisualEffects.on, { me.yetone.alma.design.VisualEffects.set(it) })
                }
                // The water alone (design/Effects.kt: ChatWater).
                IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                    val effects = me.yetone.alma.design.VisualEffects.on
                    T("Chat water", IosFont.body, if (effects) Theme.Text.primary else Theme.Text.tertiary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.design.ChatWater.on, { me.yetone.alma.design.ChatWater.set(it) }, enabled = effects)
                }
                // Off, list rows don't swipe; long-press keeps their actions (Discord: SleepyJoe).
                IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                    T("Swipe actions", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.design.SwipeActions.on, { me.yetone.alma.design.SwipeActions.set(it) })
                }
            }

            IosSection {
                MenuRow(
                    "Language", L10n.title(L10n.choice),
                    L10n.CHOICES.map { c -> MenuItem(L10n.title(c), checked = c == L10n.choice) { L10n.set(c); app.notifyStateMayChange() } },
                    separator = false,
                )
            }

            // chat/LiveTranslate.kt: agents' English replies, in Chinese as they stream.
            LiveTranslateSection(app) { push(SettingsPage.MODEL + it.name) }

            IosSection(
                header = "Terminal",
                footer = "Type a whole line on the phone and send it with Return, for slow connections. Off, every key goes to the computer as you press it, for programs like vim.",
            ) {
                Labeled("Font", fontTitle, disclosure = true) { push(SettingsPage.FONT) }
                Labeled("Color scheme", schemeTitle, disclosure = true) { push(SettingsPage.SCHEME) }
                TerminalTextSizeRow()
                // Same switch as the one at the end of the terminal strip (51189ba8).
                IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                    T("Line input", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.artifacts.TerminalInput.lineMode, { me.yetone.alma.artifacts.TerminalInput.setLineMode(it) })
                }
            }

            // The Mac makes a display at the phone's shape for it: no black
            // bars. Off, or when the Mac can't, the picture is the Mac's own
            // display, as before (iOS: Settings → Advanced).
            val fitError = me.yetone.alma.artifacts.ScreenFitPhone.error
            IosSection(header = "Remote screen", footer = if (me.yetone.alma.artifacts.ScreenFitPhone.on) fitError else null) {
                IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                    T("Fit to phone screen", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.artifacts.ScreenFitPhone.on, { me.yetone.alma.artifacts.ScreenFitPhone.set(it) })
                }
                if (me.yetone.alma.artifacts.ScreenFitPhone.on) {
                    // Nimvo's sizes: the same shape, more or less room (iOS: Display size).
                    Box(Modifier.fillMaxWidth().padding(SettingsGrid.pickerRowPadding)) {
                        SegmentedPicker(
                            me.yetone.alma.artifacts.ScreenFitSize.entries.toList(), me.yetone.alma.artifacts.ScreenFitPhone.size,
                            { it.title },
                            { me.yetone.alma.artifacts.ScreenFitPhone.chooseSize(it) },
                        )
                    }
                }
            }

            IosSection(header = "Voice", footer = "On, her reply to each message you send is read out. Her speaker reads any reply.") {
                Labeled("Engine", DictationEngine.current.title, disclosure = true) { push(SettingsPage.VOICE) }
                IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                    T("Read Alma's replies aloud", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.chat.VoiceOut.autoRead, { me.yetone.alma.chat.VoiceOut.autoRead = it })
                }
                IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                    T("Read with the phone's voice", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(me.yetone.alma.chat.VoiceOut.phoneFirst, { me.yetone.alma.chat.VoiceOut.phoneFirst = it })
                }
            }

            IosSection(header = "About") {
                VersionRow()
                UpdateRow()
                IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                    T("Download updates on Wi-Fi", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(AppUpdate.autoDownload, { AppUpdate.autoDownload = it })
                }
                Labeled("Models available", "${app.models.size}")
                IosRow(onClick = { push(SettingsPage.LOG) }, separator = false) {
                    T("Connection log", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    Disclosure()
                }
            }
        }
        }
        NavBar(
            title = { NavTitle("Settings") },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            trailing = { NavTextButton("Done") { dismiss() } },
        )
    }
}

/** The current device's dot: green connected, amber connecting, grey offline. */
@Composable
private fun statusDot(app: AppModel): Color = when (app.status) {
    ConnectionStatus.Online -> Theme.Status.done
    ConnectionStatus.Connecting -> Theme.Status.waiting
    else -> Sys.gray3
}

@Composable
private fun PresenceDot(color: Color) {
    Box(Modifier.size(7.dp).background(color, CircleShape))
}

@Composable
private fun StatusText(app: AppModel) {
    val (text, color) = when (val s = app.status) {
        ConnectionStatus.Online -> when (app.route) {
            TunnelRoute.Direct -> when (app.road) {
                DirectRoad.Lan -> "Connected · Local network"
                DirectRoad.Tailscale -> "Connected · Direct over Tailscale"
                DirectRoad.Vpn -> "Connected · Direct over VPN"
                DirectRoad.Internet -> "Connected · Direct over the internet"
                null -> "Connected · Direct"
            } to Theme.accent
            TunnelRoute.Relay -> "Connected · Via relay" to Theme.accent
            null -> "Connected" to Theme.accent
        }
        ConnectionStatus.Connecting -> "Connecting…" to Sys.secondaryLabel
        is ConnectionStatus.Offline -> s.reason to Theme.Status.waiting
        ConnectionStatus.Unpaired -> "Not paired" to Sys.secondaryLabel
    }
    T(text, IosFont.footnote, color, maxLines = 1)
}

/**
 * One sentence that says when the phone will hear from the Mac, and the
 * one thing standing in the way when something does.
 */
private fun notificationsFooter(app: AppModel): String = when {
    app.notificationStatus == NotificationStatus.Denied ->
        "Alma can't tell you when a reply finishes or it has a question while you're away from your computer."
    app.notificationStatus.isOn && app.pushBlocked == "relay" ->
        "Your computer uses a self-hosted relay without push keys, so it can't notify this phone. Notifications reach the Alma app only through the Alma relay."
    app.notificationStatus.isOn && app.pushCapable == false ->
        "Notifications travel through Remote Access. Turn it on in Alma on your computer (Settings → Remote Access) and pair again."
    else -> "Alma tells you when a reply finishes or it has a question, while you're away from your computer."
}

/** The version row. Held, it copies the version: it is what people paste
 *  into a bug report (iOS 06b37428). A tap does nothing, as on iOS. */
@Composable
private fun VersionRow() {
    val context = androidx.compose.ui.platform.LocalContext.current
    var menu by remember { mutableStateOf(false) }
    val anchor = rememberContextMenuAnchor()
    Box(
        Modifier.contextMenuAnchor(anchor).pointerInput(Unit) {
            detectTapGestures(onLongPress = { Haptics.impact(Haptics.Impact.Light); menu = true })
        },
    ) {
        Labeled("Version", Platform.versionString)
    }
    IosContextMenu(
        menu, { menu = false },
        listOf(MenuItem("Copy", "doc.on.doc") {
            val cm = context.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as android.content.ClipboardManager
            cm.setPrimaryClip(android.content.ClipData.newPlainText("Version", Platform.versionString))
        }),
        anchor,
    ) {
        Row(Modifier.fillMaxSize().padding(horizontal = SettingsGrid.cardPadX), verticalAlignment = Alignment.CenterVertically) {
            T("Version", IosFont.body, Theme.Text.primary, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
            T(Platform.versionString, IosFont.body, Theme.Text.primary, maxLines = 1)
        }
    }
}

/** Under the version: the newer release when there is one (downloading, then a restart), else a check. Opening Settings checks too. */
@Composable
private fun UpdateRow() {
    val scope = rememberCoroutineScope()
    LaunchedEffect(Unit) { AppUpdate.check(manual = true) }
    val release = AppUpdate.available
    val progress = AppUpdate.progress
    IosRow(onClick = {
        if (release != null) AppUpdate.update(release) else scope.launch { AppUpdate.check(manual = true) }
    }) {
        val title = when {
            release == null -> "Check for Updates"
            AppUpdate.failed -> "Download ${release.version}"
            AppUpdate.ready || AppUpdate.installing -> "Restart to Update"
            else -> "Update to ${release.version}"
        }
        T(title, IosFont.body, Theme.accent, Modifier.weight(1f), maxLines = 1)
        when {
            AppUpdate.checking || AppUpdate.installing -> Spinner(SpinnerSize.mini)
            progress != null -> T("${(progress * 100).toInt()}%", IosFont.body, Sys.secondaryLabel, maxLines = 1)
            release != null && AppUpdate.ready -> T(release.version, IosFont.body, Sys.secondaryLabel, maxLines = 1)
            release == null && AppUpdate.upToDate -> T("Up to date", IosFont.body, Sys.secondaryLabel, maxLines = 1)
            release == null && AppUpdate.checkFailed -> T("Couldn't check", IosFont.body, Sys.secondaryLabel, maxLines = 1)
        }
    }
    AppUpdate.problem?.let { problem ->
        IosRow { T(problem, IosFont.footnote, Sys.red) }
    }
}

/**
 * Settings → Live translation (iOS: SettingsView's Live translation
 * section): the mode, the languages from → into, the model the computer
 * translates with, and why nothing is translated when the languages are the
 * same.
 */
@Composable
internal fun LiveTranslateSection(app: AppModel? = null, pick: (BackgroundModel) -> Unit = {}) {
    val lt = me.yetone.alma.chat.LiveTranslator
    LaunchedEffect(Unit) { lt.refreshModel() }
    IosSection(header = "Live translation", footer = if (lt.model?.missing == true) "No model to translate with: set a tool model" else null) {
        Box(Modifier.fillMaxWidth().padding(SettingsGrid.pickerRowPadding)) {
            SegmentedPicker(
                me.yetone.alma.chat.LiveMode.entries.toList(), lt.mode,
                { it.label },
                { lt.choose(it) },
            )
        }
        ListSeparator(Modifier.padding(horizontal = SettingsGrid.cardPadX))
        if (lt.mode == me.yetone.alma.chat.LiveMode.Bilingual) {
            MenuRow("Emphasize", if (lt.translationFirst) "Translation" else "Original", listOf(
                MenuItem("Original", checked = !lt.translationFirst) { lt.emphasize(false) },
                MenuItem("Translation", checked = lt.translationFirst) { lt.emphasize(true) },
            ))
        }
        LiveLangRow("Translate from", lt.source, me.yetone.alma.chat.LiveLang.sources, separator = true) { lt.setLanguages(it, lt.target) }
        LiveLangRow("Translate into", lt.target, me.yetone.alma.chat.LiveLang.targets, separator = lt.same || app?.api != null) { lt.setLanguages(lt.source, it) }
        if (app?.api != null) BackgroundModelRow(app, BackgroundModel.Translation, separator = lt.same, pick)
        if (lt.same) {
            IosRow(separator = false) {
                T("Source and target are the same language, so nothing is translated", IosFont.footnote, Sys.red)
            }
        }
    }
}

/** The road to the Mac: a menu row, as on iOS (four choices don't fit a
 *  segmented control on a phone; "Tailscale only", Discord: wk_apollo). */
@Composable
private fun RoutePreferenceRow(separator: Boolean = false) {
    var pref by remember { mutableStateOf(me.yetone.alma.relay.RoutePreference.current) }
    var open by remember { mutableStateOf(false) }
    val label = { p: me.yetone.alma.relay.RoutePreference ->
        when (p) {
            me.yetone.alma.relay.RoutePreference.Automatic -> "Automatic"
            me.yetone.alma.relay.RoutePreference.NoTailnet -> "Skip Tailscale / VPN"
            me.yetone.alma.relay.RoutePreference.RelayOnly -> "Relay only"
            me.yetone.alma.relay.RoutePreference.TailnetOnly -> "Tailscale / VPN only"
        }
    }
    Box {
        IosRow(onClick = { open = true }, separator = separator) {
            T("Connection route", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            T(label(pref), IosFont.body, Sys.secondaryLabel, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.menuGlyphGapX))
            Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
        }
        IosMenu(
            open, { open = false },
            me.yetone.alma.relay.RoutePreference.entries.map { p ->
                MenuItem(label(p), checked = p == pref) { pref = p; me.yetone.alma.relay.RoutePreference.set(p) }
            },
            offset = androidx.compose.ui.unit.DpOffset(SettingsGrid.rowMenuOffsetX, SettingsGrid.rowMenuOffsetY),
            alignment = Alignment.TopEnd,
            width = SettingsGrid.rowMenuW,
        )
    }
}

/** What reaches the phone, whether it rings, and how often (X: @Orz_C):
 *  the phone's own settings, which every paired computer is given
 *  (app/NotifyPrefs.kt). Off leaves only the one row. */
@Composable
private fun NotifyRows(last: Boolean) {
    val p = me.yetone.alma.app.NotifySettings.prefs
    val on = p.level != me.yetone.alma.app.NotifyLevel.Off
    MenuRow(
        "Notify", me.yetone.alma.app.NotifySettings.levelLabel(p.level),
        me.yetone.alma.app.NotifyLevel.entries.map { l ->
            MenuItem(me.yetone.alma.app.NotifySettings.levelLabel(l), checked = l == p.level) { me.yetone.alma.app.NotifySettings.set(p.copy(level = l)) }
        },
        separator = on || !last,
    )
    if (!on) return
    IosRow(contentPadding = SettingsGrid.controlRowPadding) {
        T("Sound", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
        IosToggle(p.sound, { me.yetone.alma.app.NotifySettings.set(p.copy(sound = it)) })
    }
    MenuRow(
        "Frequency", me.yetone.alma.app.NotifySettings.batchLabel(p.batch),
        me.yetone.alma.app.NotifyPrefs.BATCHES.map { m ->
            MenuItem(me.yetone.alma.app.NotifySettings.batchLabel(m), checked = m == p.batch) { me.yetone.alma.app.NotifySettings.set(p.copy(batch = m)) }
        },
        separator = !last,
    )
}

/**
 * Settings → Notifications: a Lead's child threads, read by the computer for
 * its pushes (server lead_mute.go). iOS: SettingsView's Notifications section.
 */
@Composable
private fun LeadMuteRows(app: AppModel) {
    val mute = app.muteLeadChildNotifications
    IosRow(separator = mute, contentPadding = SettingsGrid.controlRowPadding) {
        T("Mute Lead child threads", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 2)
        IosToggle(mute, { Haptics.selection(); app.setMuteLeadChildNotifications(it) })
    }
    if (!mute) return
    IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
            T("Still notify when a child needs me", IosFont.body, Theme.Text.primary, maxLines = 2)
            T("Approvals, questions and errors", IosFont.footnote, Sys.secondaryLabel, maxLines = 2)
        }
        IosToggle(app.notifyLeadChildNeedsYou, { Haptics.selection(); app.setNotifyLeadChildNeedsYou(it) })
    }
}

/** A row whose value is picked from a menu. */
@Composable
internal fun MenuRow(title: String, value: String, items: List<MenuItem>, separator: Boolean = true) {
    var open by remember { mutableStateOf(false) }
    Box {
        IosRow(onClick = { open = true }, separator = separator) {
            T(title, IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            T(value, IosFont.body, Sys.secondaryLabel, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.menuGlyphGapX))
            Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
        }
        IosMenu(
            open, { open = false }, items,
            offset = androidx.compose.ui.unit.DpOffset(SettingsGrid.rowMenuOffsetX, SettingsGrid.rowMenuOffsetY),
            alignment = Alignment.TopEnd,
            width = SettingsGrid.rowMenuW,
        )
    }
}

/** Put idle agents to sleep: the computer's setting, once it answered. */
@Composable
private fun AgentSleepRow(agents: me.yetone.alma.agents.AgentsModel) {
    LaunchedEffect(agents) { agents.loadSleepSetting() }
    val scope = rememberCoroutineScope()
    var open by remember { mutableStateOf(false) }
    val s = agents.sleepSetting ?: return
    val label = { c: Int -> me.yetone.alma.agents.HerdrSleepSetting.label(c) }
    Box {
        IosRow(onClick = { open = true }) {
            T("Put idle agents to sleep", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
            T(label(s.choice), IosFont.body, Sys.secondaryLabel, maxLines = 1)
            Spacer(Modifier.width(SettingsGrid.menuGlyphGapX))
            Sym("chevron.up.chevron.down", IosFont.footnote, Sys.secondaryLabel)
        }
        IosMenu(
            open, { open = false },
            s.choices.map { c -> MenuItem(label(c), checked = c == s.choice) { scope.launch { agents.setSleep(c) } } },
            offset = androidx.compose.ui.unit.DpOffset(SettingsGrid.rowMenuOffsetX, SettingsGrid.rowMenuOffsetY),
            alignment = Alignment.TopEnd,
            width = SettingsGrid.rowMenuW,
        )
    }
}

@Composable
private fun LiveLangRow(title: String, code: String, langs: List<me.yetone.alma.chat.LiveLang>, separator: Boolean, pick: (String) -> Unit) =
    MenuRow(title, me.yetone.alma.chat.LiveLang.name(code), langs.map { l -> MenuItem(l.name, checked = l.code == code) { pick(l.code) } }, separator)

/** `LabeledContent(title, value:)`: the title leading, the value trailing in secondary. */
@Composable
private fun Labeled(
    title: String,
    value: String,
    valueColor: Color = Color.Unspecified,
    separator: Boolean = true,
    disclosure: Boolean = false,
    onClick: (() -> Unit)? = null,
) {
    IosRow(onClick = onClick, separator = separator) {
        T(title, IosFont.body, Theme.Text.primary, maxLines = 1)
        Spacer(Modifier.width(SettingsGrid.valueGapX).weight(1f))
        T(value, IosFont.body, if (valueColor == Color.Unspecified) Theme.Text.primary else valueColor, maxLines = 1)
        if (disclosure) {
            Spacer(Modifier.width(SettingsGrid.accessoryGapX))
            Disclosure()
        }
    }
}

private fun dateOnly(i: Instant): String =
    DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM).withZone(ZoneId.systemDefault()).format(i)

/**
 * `pairedAt.formatted(date: .abbreviated, time: .shortened)`: Apple joins a
 * medium date and a short time with CLDR's "at" glue ("Nov 2, 2026 at
 * 12:14 AM"); java.time's medium style uses a comma. ICU's long date-time
 * pattern carries that glue, so the medium date is swapped into it.
 */
private fun dateTime(i: Instant): String {
    val loc = java.util.Locale.getDefault()
    val pattern = runCatching {
        val long = (android.icu.text.DateFormat.getDateTimeInstance(android.icu.text.DateFormat.LONG, android.icu.text.DateFormat.SHORT, loc) as android.icu.text.SimpleDateFormat).toPattern()
        val longDate = (android.icu.text.DateFormat.getDateInstance(android.icu.text.DateFormat.LONG, loc) as android.icu.text.SimpleDateFormat).toPattern()
        val mediumDate = (android.icu.text.DateFormat.getDateInstance(android.icu.text.DateFormat.MEDIUM, loc) as android.icu.text.SimpleDateFormat).toPattern()
        if (long.contains(longDate)) long.replace(longDate, mediumDate) else null
    }.getOrNull()
    if (pattern == null) {
        return DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT).withZone(ZoneId.systemDefault()).format(i)
    }
    return android.icu.text.SimpleDateFormat(pattern, loc).format(java.util.Date.from(i))
}


/** A pushed page in the settings stack: the grouped list under an inline bar with a back button. */
@Composable
internal fun SettingsPageScaffold(title: String, trailing: @Composable RowScope.() -> Unit = {}, content: @Composable ColumnScope.() -> Unit) =
    SettingsPageFrame(title, trailing) {
        Column(
            Modifier.fillMaxSize().glassSource().verticalScroll(rememberScrollState())
                .padding(top = SettingsGrid.sheetTop + SettingsGrid.navBarH + SettingsGrid.pushedTop).iosBottomSafeArea(),
        ) {
            // A header-less first section sits lower on iOS (measured), as in VoiceInputSettings.
            content()
        }
    }

/** [SettingsPageScaffold] for a page with a long list on it: only the rows near the screen are made (postmortem 679). */
@Composable
internal fun SettingsListScaffold(
    title: String,
    trailing: @Composable RowScope.() -> Unit = {},
    /** False where the page is the whole sheet, with nothing to go back to. */
    back: Boolean = true,
    /** `.refreshable`. */
    onRefresh: (suspend () -> Unit)? = null,
    content: LazyListScope.() -> Unit,
) = SettingsPageFrame(title, trailing, back) {
    val bar = SettingsGrid.sheetTop + SettingsGrid.navBarH
    val list = @Composable {
        LazyColumn(
            Modifier.fillMaxSize().glassSource(),
            contentPadding = PaddingValues(top = bar + SettingsGrid.pushedTop, bottom = iosBottomInsets.asPaddingValues().calculateBottomPadding()),
            content = content,
        )
    }
    if (onRefresh == null) list() else Refreshable(bar, onRefresh, list)
}

/** `.refreshable` over a list that runs under a bar [top] tall. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun Refreshable(top: Dp, onRefresh: suspend () -> Unit, list: @Composable () -> Unit) {
    val scope = rememberCoroutineScope()
    var refreshing by remember { mutableStateOf(false) }
    val pull = rememberPullToRefreshState()
    PullToRefreshBox(
        isRefreshing = refreshing,
        onRefresh = {
            refreshing = true
            scope.launch {
                try { onRefresh() } finally { refreshing = false }
            }
        },
        modifier = Modifier.fillMaxSize(),
        state = pull,
        indicator = {
            PullToRefreshDefaults.Indicator(pull, refreshing, Modifier.align(Alignment.TopCenter).padding(top = top))
        },
    ) { list() }
}

@Composable
private fun SettingsPageFrame(title: String, trailing: @Composable RowScope.() -> Unit, back: Boolean = true, list: @Composable () -> Unit) {
    val nav = LocalNav.current
    Box(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
        list()
        NavBar(
            title = { NavTitle(title) },
            modifier = Modifier.consumeWindowInsets(WindowInsets.statusBars),
            scrollEdge = Theme.Surface.grouped,
            inSheet = true,
            leading = { if (back) NavCircleButton("chevron.left", "Back") { nav?.pop() } },
            trailing = trailing,
        )
    }
}

/**
 * The faces the Terminal tab can use, each previewed as a prompt line so
 * the Nerd Font glyphs are the thing being chosen.
 */
@Composable
private fun TerminalFontPicker() {
    var selected by remember { mutableStateOf(TerminalFont.current) }

    SettingsPageScaffold("Terminal Font") {
        IosSection(footer = "Every face has the Nerd Font symbols, so a prompt that draws icons on your computer draws them here too.") {
            val faces = TerminalFont.entries
            faces.forEachIndexed { i, face ->
                IosRow(
                    onClick = {
                        Haptics.selection()
                        selected = face
                        // A terminal open behind this page takes the face as soon as it
                        // is chosen: unpacked first, so nothing of it is read on this
                        // thread. In the app's scope, for the page may be left at once.
                        AlmaApplication.app.scope.launch {
                            withContext(Dispatchers.IO) { face.unpack(Platform.context) }
                            if (selected == face) TerminalFont.current = face
                        }
                    },
                    separator = i < faces.lastIndex,
                ) {
                    // 5.33, not 5: JetBrains Mono's line sits a pixel short of
                    // SF Mono's, and rows pitched 70.3pt against iOS's 70.7.
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.monoSampleGapY)) {
                        T(face.title, IosFont.body, Theme.Text.primary, maxLines = 1)
                        T(
                            TerminalFont.sample,
                            TextStyle(fontFamily = face.sampleFamily, fontSize = 13.sp, letterSpacing = 0.em),
                            Theme.Text.secondary, maxLines = 1,
                        )
                    }
                    // HStack(spacing: 12) around Spacer(minLength: 8): 32pt before the check.
                    Spacer(Modifier.width(SettingsGrid.checkGapX))
                    Sym("checkmark", IosFont.body.semibold, Theme.accent, Modifier.alpha(if (face == selected) 1f else 0f))
                }
            }
        }
    }
}

/**
 * The palettes the Terminal tab can paint with: the Mac's own theme, Alma's
 * stock look, or any of the desktop's base46 themes.
 */
@Composable
private fun TerminalSchemePicker() {
    @Suppress("UNUSED_VARIABLE") val tick = TerminalScheme.changed
    val choice = TerminalScheme.choice
    val dark = LocalDark.current

    @Composable
    fun row(value: TerminalScheme.Choice, title: String, subtitle: String?, preview: TerminalScheme, separator: Boolean) {
        IosRow(
            onClick = {
                Haptics.selection()
                TerminalScheme.choice = value
            },
            separator = separator,
            separatorInset = SettingsGrid.swatchRowRuleInset,
        ) {
            SchemeSwatch(preview)
            Spacer(Modifier.width(SettingsGrid.rowGapX))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(SettingsGrid.subtitleGapY)) {
                T(title, IosFont.body, Theme.Text.primary, maxLines = 1)
                if (subtitle != null) T(subtitle, IosFont.caption, Theme.Text.secondary, maxLines = 1)
            }
            // HStack(spacing: 12) around Spacer(minLength: 8): 32pt before the check.
            Spacer(Modifier.width(SettingsGrid.checkGapX))
            Sym("checkmark", IosFont.body.semibold, Theme.accent, Modifier.alpha(if (choice == value) 1f else 0f))
        }
    }

    val macName = if (dark) TerminalScheme.macDarkTheme else TerminalScheme.macLightTheme
    val macSubtitle = when {
        macName == null -> "The computer uses Alma's stock look"
        else -> TerminalScheme.base46(macName)?.title ?: "The computer's theme is not here yet"
    }

    SettingsListScaffold("Color Scheme") {
        item {
            IosSection(footer = "Same as Computer paints the theme the computer has chosen for this appearance, so both terminals look alike.") {
                row(
                    TerminalScheme.Choice.Mac, "Same as Computer", macSubtitle,
                    TerminalScheme.base46(macName) ?: TerminalScheme.alma(dark), separator = true,
                )
                row(TerminalScheme.Choice.Alma, "Alma", "Follows this device's appearance", TerminalScheme.alma(dark), separator = false)
            }
        }
        for ((header, list) in listOf("Dark" to TerminalScheme.darkSchemes, "Light" to TerminalScheme.lightSchemes)) {
            iosSection(list, { "$header/${it.id}" }, header = header) { i, s ->
                row(TerminalScheme.Choice.Scheme(s.id), s.title, null, s, i < list.lastIndex)
            }
        }
    }
}

/** A scheme at a glance: its page with a prompt line and the six accents. */
@Composable
private fun SchemeSwatch(scheme: TerminalScheme) {
    val shape = RoundedCornerShape(SettingsGrid.Swatch.radius)
    Column(
        Modifier.size(SettingsGrid.Swatch.width, SettingsGrid.Swatch.height).clip(shape).background(scheme.backgroundColor)
            .border(SettingsGrid.Swatch.border, Theme.Surface.separator, shape)
            .padding(horizontal = SettingsGrid.Swatch.padX),
        verticalArrangement = Arrangement.spacedBy(SettingsGrid.Swatch.lineGapY, Alignment.CenterVertically),
    ) {
        T("❯ ls", sysFont(9, FontWeight.Medium, mono = true), scheme.foregroundColor, maxLines = 1)
        // Six dots and their gaps run 51pt, a point past the padding; SwiftUI
        // lets them overhang rather than squeeze the last one.
        Row(Modifier.wrapContentWidth(Alignment.Start, unbounded = true), horizontalArrangement = Arrangement.spacedBy(SettingsGrid.Swatch.dotGapX)) {
            scheme.accents.forEach { c -> Box(Modifier.size(SettingsGrid.Swatch.dot).clip(CircleShape).background(c)) }
        }
    }
}

/** Where the app opens: Alma's home, or herdr for those who come to drive their agents. */
object LaunchPage {
    const val KEY = "launch.page"
    const val HOME = "home"
    const val HERDR = "herdr"
    /** The chat list over Alma's conversation, for those who don't use her page (Discord: flydreamu2). */
    const val CHATS = "chats"
    /** The herdr pane or tab open last, for a launch that opens on herdr. */
    const val LAST_AGENT_KEY = "launch.lastAgentPage"
    /** The launch page is opened once a run, not each time the list returns. */
    var launched = false
}

/** Use on this phone: Alma, herdr or both, or the same as the computer's
 *  Settings → General → Use (the default). The phone's own choice, kept
 *  here and never sent to the computer (Discord: royce). */
object PhoneUse {
    const val KEY = "phone.use"
    const val COMPUTER = "computer"
    const val BOTH = "both"
    const val ALMA = "alma"
    const val HERDR = "herdr"
    val ALL = listOf(COMPUTER, BOTH, ALMA, HERDR)

    var choice by sharedStateOf(runCatching { me.yetone.alma.support.Defaults.string(KEY) }.getOrNull() ?: COMPUTER)
        private set

    fun set(v: String) { choice = v; me.yetone.alma.support.Defaults.set(KEY, v) }

    fun label(v: String) = when (v) {
        BOTH -> "Alma and herdr"
        ALMA -> "Alma only"
        HERDR -> "herdr only"
        else -> "Same as computer"
    }

    fun alma(s: me.yetone.alma.networking.AppSettings) = when (choice) {
        BOTH, ALMA -> true
        HERDR -> false
        else -> s.almaEnabled
    }

    fun herdr(s: me.yetone.alma.networking.AppSettings) = when (choice) {
        BOTH, HERDR -> true
        ALMA -> false
        else -> s.herdrEnabled
    }

    /** What the phone shows: BOTH, ALMA or HERDR (never COMPUTER). herdr
     *  only while herdr is there, so the app never opens on nothing; null
     *  while herdr has yet to answer. */
    fun shown(s: me.yetone.alma.networking.AppSettings, herdrAvailable: Boolean?): String? = when {
        !herdr(s) -> ALMA
        herdrAvailable == null -> null
        !herdrAvailable -> ALMA
        alma(s) -> BOTH
        else -> HERDR
    }

    /** Where `shown` was last read, per computer. */
    fun shownKey(pairingId: String?) = if (pairingId.isNullOrEmpty()) "launch.shown" else "launch.shown.$pairingId"
}

/** Settings → Skills: the computer's skills and whether Alma draws new ones
 *  from finished chats (iOS: SkillsSettings; Discord: Taichi94). */
@Composable
private fun SkillsSettings(app: AppModel) {
    var skills by remember { mutableStateOf<List<me.yetone.alma.networking.ManagedSkill>?>(null) }
    var prefs by remember { mutableStateOf<me.yetone.alma.networking.SkillExtractionPrefs?>(null) }
    var failure by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(Unit) {
        val api = app.api ?: run { failure = "Not connected"; return@LaunchedEffect }
        try {
            coroutineScope {
                val p = async { api.skillExtractionPrefs() }
                val s = async { api.managedSkills() }
                prefs = p.await()
                skills = s.await()
            }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Throwable) {
            failure = e.message ?: "Failed"
        }
    }
    fun setPref(key: String, on: Boolean, next: me.yetone.alma.networking.SkillExtractionPrefs) {
        val api = app.api ?: return
        val before = prefs
        prefs = next
        app.scope.launch {
            try { api.setSkillExtraction(key, on) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (e: Throwable) {
                prefs = before
                failure = e.message ?: "Failed"
            }
        }
    }
    fun setEnabled(id: String, on: Boolean) {
        val api = app.api ?: return
        skills = skills?.map { if (it.id == id) it.copy(enabled = on) else it }
        app.scope.launch {
            try { api.setSkill(id, on) } catch (e: kotlinx.coroutines.CancellationException) { throw e } catch (e: Throwable) {
                skills = skills?.map { if (it.id == id) it.copy(enabled = !on) else it }
                failure = e.message ?: "Failed"
            }
        }
    }
    SettingsListScaffold("Skills") {
        prefs?.let { p ->
            item(key = "learn") { IosSection(
                footer = if (p.autoSave) "After a chat with many tool calls, Alma saves what it learned as a skill."
                else "After a chat with many tool calls, Alma suggests a skill under the reply for you to create or dismiss.",
            ) {
                IosRow(separator = p.enabled, contentPadding = SettingsGrid.controlRowPadding) {
                    T("Learn skills from chats", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                    IosToggle(p.enabled, { setPref("enabled", it, p.copy(enabled = it)) })
                }
                if (p.enabled) {
                    IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                        T("Save without asking", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                        IosToggle(p.autoSave, { setPref("autoSave", it, p.copy(autoSave = it)) })
                    }
                }
            } }
        }
        val list = skills
        if (list != null) {
            if (list.isEmpty()) {
                item(key = "none") { IosSection(header = "Skills") { IosRow(separator = false) { T("No skills yet", IosFont.body, Sys.secondaryLabel) } } }
            } else iosSection(list, { "skill/" + it.id }, header = "Skills") { i, s ->
                IosRow(separator = i < list.size - 1, contentPadding = SettingsGrid.controlRowPadding) {
                    Column(Modifier.weight(1f)) {
                        T(s.name, IosFont.body, Theme.Text.primary, maxLines = 1)
                        if (s.description.isNotEmpty()) T(s.description, IosFont.footnote, Sys.secondaryLabel, maxLines = 2)
                    }
                    Spacer(Modifier.width(SettingsGrid.accessoryGapX))
                    IosToggle(s.enabled, { setEnabled(s.id, it) })
                }
            }
        } else if (failure == null) {
            item(key = "wait") { Box(Modifier.fillMaxWidth().padding(24.dp), contentAlignment = Alignment.Center) { Spinner() } }
        }
        failure?.let { f ->
            item(key = "failure") { IosSection { IosRow(separator = false) { T(f, IosFont.body, Theme.Text.destructive) } } }
        }
    }
}

/** Settings → Quick Phrases: the list the hold on Send offers (iOS: QuickPhrasesEditor). */
@Composable
private fun QuickPhrasesEditor() {
    var phrases by remember { mutableStateOf(me.yetone.alma.chat.QuickPhrases.phrases) }
    var draft by remember { mutableStateOf("") }
    fun save(list: List<String>) {
        phrases = list
        me.yetone.alma.chat.QuickPhrases.set(list)
    }
    SettingsPageScaffold("Quick Phrases") {
        val sends = me.yetone.alma.chat.QuickPhrases.sends
        IosSection(footer = if (sends) "Hold Send, slide up to a phrase and let go to send it." else "Hold Send, slide up to a phrase and let go to put it in the message.") {
            phrases.forEachIndexed { i, p ->
                IosRow(contentPadding = SettingsGrid.controlRowPadding) {
                    androidx.compose.foundation.text.BasicTextField(
                        p, { v -> save(phrases.toMutableList().also { it[i] = v.replace('\n', ' ') }) },
                        Modifier.weight(1f),
                        singleLine = true,
                        textStyle = IosFont.body.copy(color = Theme.Text.primary),
                        cursorBrush = androidx.compose.ui.graphics.SolidColor(Theme.accent),
                    )
                    Spacer(Modifier.width(SettingsGrid.accessoryGapX))
                    Box(
                        Modifier.size(28.dp).pressable {
                            Haptics.selection()
                            save(phrases.filterIndexed { j, _ -> j != i })
                        }.semantics { contentDescription = "Delete" },
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(Modifier.size(20.dp).clip(CircleShape).background(Sys.red), contentAlignment = Alignment.Center) {
                            Sym("minus", 12.dp, Color.White)
                        }
                    }
                }
            }
            if (phrases.size < me.yetone.alma.chat.QuickPhrases.LIMIT) {
                IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                    Box(Modifier.weight(1f)) {
                        if (draft.isEmpty()) T("Add a phrase", IosFont.body, Sys.tertiaryLabel, maxLines = 1)
                        androidx.compose.foundation.text.BasicTextField(
                            draft, { draft = it.replace('\n', ' ') }, Modifier.fillMaxWidth(),
                            singleLine = true,
                            textStyle = IosFont.body.copy(color = Theme.Text.primary),
                            cursorBrush = androidx.compose.ui.graphics.SolidColor(Theme.accent),
                            keyboardOptions = androidx.compose.foundation.text.KeyboardOptions(imeAction = androidx.compose.ui.text.input.ImeAction.Done),
                            keyboardActions = androidx.compose.foundation.text.KeyboardActions(onDone = {
                                val t = draft.trim()
                                if (t.isNotEmpty()) { save(phrases + t); draft = "" }
                            }),
                        )
                    }
                }
            }
        }
        IosSection {
            IosRow(separator = false, contentPadding = SettingsGrid.controlRowPadding) {
                T("Send Right Away", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
                IosToggle(sends, { Haptics.selection(); me.yetone.alma.chat.QuickPhrases.sends = it })
            }
        }
        if (me.yetone.alma.chat.QuickPhrases.edited) {
            IosSection {
                IosRow(separator = false, onClick = {
                    me.yetone.alma.chat.QuickPhrases.set(null)
                    phrases = me.yetone.alma.chat.QuickPhrases.phrases
                }) { T("Restore Defaults", IosFont.body, Theme.accent) }
            }
        }
    }
}

/** Settings → Terminal → Text Size: the size an agent's screen and the
 *  Terminal tab draw at, a point a step, as iOS's Stepper (X: @Orz_C — the
 *  screen's text was tiny and nothing set it). */
@Composable
private fun TerminalTextSizeRow() {
    val prefs = me.yetone.alma.agents.AgentScreenPrefs
    val size = prefs.fontSize
    IosRow(contentPadding = SettingsGrid.controlRowPadding) {
        T("Text Size", IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1)
        T("${size.roundToInt()} pt", IosFont.body.copy(fontFeatureSettings = "tnum"), Sys.secondaryLabel, Modifier.padding(end = 12.dp), maxLines = 1)
        Row(
            Modifier.height(32.dp).clip(RoundedCornerShape(8.dp)).background(Sys.tertiaryFill),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            val smaller = size > me.yetone.alma.agents.TerminalTextSize.MIN
            val larger = size < me.yetone.alma.agents.TerminalTextSize.MAX
            Box(
                Modifier.size(width = 47.dp, height = 32.dp).alpha(if (smaller) 1f else 0.3f)
                    .pressable(enabled = smaller) { Haptics.selection(); prefs.updateFontSize(me.yetone.alma.agents.TerminalTextSize.stepped(size, -1)) },
                contentAlignment = Alignment.Center,
            ) { Sym("minus", 15.dp, Theme.Text.primary, contentDescription = "Smaller Text") }
            Box(Modifier.size(width = 1.dp, height = 18.dp).background(Sys.separator))
            Box(
                Modifier.size(width = 47.dp, height = 32.dp).alpha(if (larger) 1f else 0.3f)
                    .pressable(enabled = larger) { Haptics.selection(); prefs.updateFontSize(me.yetone.alma.agents.TerminalTextSize.stepped(size, 1)) },
                contentAlignment = Alignment.Center,
            ) { Sym("plus", 15.dp, Theme.Text.primary, contentDescription = "Larger Text") }
        }
    }
}

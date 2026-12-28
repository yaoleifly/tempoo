// A new tab before its real herdr pane takes over. Chat-capable agents open
// lazily (lazy = true) with an immediately usable chat page and wait to
// create the tab (in a worktree when the workspace makes one per chat),
// start the agent, and send the prompt until the first message is sent;
// meanwhile the page offers the model and thinking level the agent starts
// on (AgentLaunchPicker.kt). Bare terminals create the worktree immediately.
// Desktop: hds_worktree.go (hdsCreating); iOS: WorktreeCreatingView.swift.

package me.yetone.alma.agents

import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.ImageDecoder
import android.net.Uri
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.Crossfade
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.SizeTransform
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.MutableTransitionState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.disabled
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.design.*
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.ui.layout.layoutId
import me.yetone.alma.chat.ComposerBarLayout
import me.yetone.alma.chat.ComposerMarks
import me.yetone.alma.chat.ComposerMoreButton
import me.yetone.alma.chat.FieldSelection
import me.yetone.alma.chat.PromptInfo
import me.yetone.alma.chat.aboveTools
import me.yetone.alma.design.Ambient
import me.yetone.alma.design.ambientLoop
import me.yetone.alma.design.ambientSwing
import me.yetone.alma.design.rememberAmbient
import me.yetone.alma.markdown.LinkedText
import me.yetone.alma.support.ErrorText
import me.yetone.alma.support.Haptics
import java.io.ByteArrayOutputStream
import java.nio.ByteBuffer
import kotlin.math.abs
import me.yetone.alma.support.sharedStateMapOf
import me.yetone.alma.support.sharedStateOf

private const val MAX_PENDING_ATTACHMENTS = 6

private val WtStepEase = CubicBezierEasing(0.23f, 1f, 0.32f, 1f)

/** A step the computer took making a worktree, as its worktree_progress
 *  said it: repo, fetch, base, dir, branch, then open (electron/herdr/worktree.ts);
 *  a lazy chat's page adds agent (starting it) and send (its first message). */
data class WorktreeStep(val step: String, val detail: String) {
    /** The step as the page's log says it; null for one this app doesn't know. */
    val text: String?
        get() = when (step) {
            "repo" -> "Checking repository $detail"
            "fetch" -> "Pulling the latest from $detail"
            "base" -> "Starting from $detail"
            "dir" -> "Creating folder $detail"
            "branch" -> "Checking out branch $detail"
            "open" -> "Opening the tab"
            "agent" -> "Starting $detail"
            "send" -> "Sending message"
            else -> null
        }
}

/** A step as reported, at [atMs]: the step before it took until then. */
internal data class WorktreeLogLine(val index: Int, val step: WorktreeStep, val atMs: Long = System.currentTimeMillis())

/** One new worktree tab awaiting the first message or on its way. [create]
 *  opens it (with a worktree or not); when `prompt` is non-null it also waits
 *  for the agent to launch and sends that prompt. */
internal class PendingTab(
    val id: String,
    /** The workspace's name: the page's title. */
    val title: String,
    /** Short name of the chat agent when known ("Claude", "Codex", …). */
    val agentName: String?,
    /** The branch the worktree starts from; empty for the one the computer picks. */
    val base: String,
    /** True for chat-capable agents: wait for the first message before creating. */
    val lazy: Boolean,
    /** Whether the tab is asked for in a worktree of its own (the
     *  workspace's choice); a lazy chat in a plain workspace says false. */
    val wantsWorktree: Boolean = true,
    /** The agent, when known. */
    val agent: AgentKind? = null,
    /** The model and thinking level the agent starts on, on a lazy page. */
    val launch: AgentLaunchChoice? = null,
    /** The stack the page was pushed on. */
    val launchedFrom: NavPath?,
    private val create: suspend (worktree: Boolean, prompt: String?, onStep: (WorktreeStep) -> Unit) -> CreatedTab?,
    private val onFollowUpDraft: (paneID: String, draft: String, blank: FieldSelection?) -> Unit = { _, _, _ -> },
    val uploadData: (suspend (data: ByteArray, mimeType: String, name: String?) -> String)? = null,
    val uploadFile: (suspend (file: java.io.File, mimeType: String, name: String) -> String)? = null,
    val loadCommands: (suspend () -> List<AgentCommand>)? = null,
    val loadMentions: (suspend () -> List<AgentCommand>)? = null,
    val loadPrompts: (suspend () -> List<PromptInfo>?)? = null,
) {
    var ownCommands by mutableStateOf<List<AgentCommand>?>(null)
    var mentions by mutableStateOf<List<AgentCommand>?>(null)
    /** The computer's saved prompts, read once "/" is typed. */
    var prompts by mutableStateOf<List<PromptInfo>?>(null)
    val route: String get() = AgentRoute.NEW_PREFIX + id
    var worktree by mutableStateOf(true)
        private set
    /** The first message as sent from a lazy page. */
    data class First(
        /** Its bubble's key: another one, sent after a try that failed, is another bubble. */
        val key: String,
        /** The full wire prompt (quoted attachment paths + trimmed text). */
        val prompt: String,
        /** What it shows as: the thumbnails and names in place of raw paths. */
        val text: String,
        val images: List<ImageBitmap> = emptyList(),
        val fileNames: List<String> = emptyList(),
    )
    var first by mutableStateOf<First?>(null)
        private set
    private var sends = 0
    val pendingPrompt: String? get() = first?.prompt
    /** Its words on their way from the composer to their bubble. */
    val flight = SendFlight()
    /** Live draft in the composer (first message before submit, or follow-up while preparing). */
    var draft by mutableStateOf("")
    /** The blank of a prompt just picked, for the field to select. */
    var blankSelection by mutableStateOf<FieldSelection?>(null)
        private set
    /** What is selected in the page's field; null while no keyboard is up. */
    var selected: TextRange? = null

    fun pickPrompt(prompt: PromptInfo) {
        draft = prompt.content
        blankSelection = FieldSelection.ofBlank(prompt.content, prompt.content)
    }

    /** The picked blank as it is in [followUp], if it is still selected: the
     *  outer whitespace is gone there, and attachment paths may come first. */
    private fun blankIn(followUp: String): FieldSelection? =
        blankSelection?.takeIf { shown > 0 && it.range == selected }?.let { FieldSelection.ofBlank(it.text, followUp) }

    /** Attachments staged in the lazy composer. */
    val attachments = mutableStateListOf<ComposerAttachment>()
    /** Last attachment upload error shown above the composer. */
    var uploadError by mutableStateOf<String?>(null)
    val canUpload: Boolean get() = uploadData != null
    val canSend: Boolean
        get() = !busy && pane == null && attachments.all { it.path != null } &&
            (draft.isNotBlank() || attachments.isNotEmpty())
    /** Steps streamed for the active (or just-failed) attempt, oldest first. */
    var steps by mutableStateOf<List<WorktreeLogLine>>(emptyList())
        private set
    /** The last try, for the card under the first message: what it shows of a
     *  try goes on showing it while the next one's takes its place. */
    data class Try(val number: Int, val worktree: Boolean, val steps: List<WorktreeLogLine>, val startedAtMs: Long, val failed: String?)
    val lastTry: Try get() = Try(attempt, worktree, steps, startedAtMs, failed)
    /** The steps alone, oldest first. */
    val log: List<WorktreeStep> get() = steps.map { it.step }
    var startedAtMs by mutableStateOf(0L)
        private set
    /** Why the last try failed; null while it runs or once it worked. */
    var failed by mutableStateOf<String?>(null)
        private set
    /** Post-`tab.create` start/prompt error when the user navigated away. */
    internal var awayError: String? = null
        private set
    /** The tab's page, once it is open. */
    var pane by mutableStateOf<String?>(null)
        private set
    /** Pages showing it now. */
    var shown = 0
    /** The tab's page took this one's place. */
    var swapped = false
    /** The stack the page sits in, as the page last saw it. */
    var nav: NavPath? = null
    private var attempt by mutableIntStateOf(0)
    private var job: Job? = null
    val busy: Boolean get() = job?.isActive == true
    /** The first message is out and its chat on the way. */
    val starting: Boolean get() = first != null && failed == null
    /** The cursor is in the page's composer. */
    var focused = false
    /** What is typed goes there: the keyboard is up for it. */
    var typing: () -> Boolean = { false }

    /** Uploads raw attachment bytes to the workspace's computer. */
    suspend fun uploadBytes(thumbnail: ImageBitmap?, data: ByteArray, mimeType: String, name: String? = null) {
        val uploader = uploadData ?: return
        if (attachments.size >= MAX_PENDING_ATTACHMENTS) return
        uploadError = null
        val attachment = ComposerAttachment(thumbnail, name)
        attachments.add(attachment)
        try {
            attachment.path = uploader(data, mimeType, name)
        } catch (e: CancellationException) {
            attachments.removeAll { it.id == attachment.id }
            throw e
        } catch (e: Throwable) {
            attachments.removeAll { it.id == attachment.id }
            uploadError = ErrorText.of(e, e.toString())
        }
    }

    /** Submits [text] (default: [draft]) and uploaded attachments on a lazy page and starts creating the worktree. */
    fun submit(scope: CoroutineScope, text: String? = null): Boolean {
        if (busy || pane != null || attachments.any { it.path == null }) return false
        val trimmed = (text ?: draft).trim()
        val message = PendingTabs.composeMessage(attachments.mapNotNull { it.path }, trimmed)
        if (message.isEmpty()) return false
        sends += 1
        first = First(
            key = "first-$sends",
            prompt = message,
            text = trimmed,
            images = attachments.mapNotNull { it.thumbnail },
            fileNames = attachments.mapNotNull { if (it.thumbnail == null) (it.name ?: "File") else null },
        )
        draft = ""
        attachments.clear()
        uploadError = null
        run(scope, worktree = wantsWorktree)
        return true
    }

    /** Asks for the tab: [worktree] false opens it without one. */
    fun run(scope: CoroutineScope, worktree: Boolean = wantsWorktree) {
        if (busy || pane != null) return
        val cur = ++attempt
        this.worktree = worktree
        failed = null
        awayError = null
        steps = emptyList()
        startedAtMs = System.currentTimeMillis()
        val prompt = if (lazy) pendingPrompt else null
        job = scope.launch {
            val error = try {
                val out = create(worktree, prompt) { st ->
                    // Only this try's, while it runs (a late one after a failure goes nowhere).
                    if (attempt == cur && failed == null && pane == null && steps.size < 12 && st.text != null) {
                        steps = steps + WorktreeLogLine(steps.size, st)
                    }
                }
                if (out != null) {
                    if (out.promptError == null) {
                        val followUp = PendingTabs.composeMessage(attachments.mapNotNull { it.path }, draft)
                        if (followUp.isNotEmpty()) onFollowUpDraft(out.paneID, followUp, blankIn(followUp))
                    }
                    awayError = out.promptError
                    // A tab made faster than the words come down waits for them:
                    // its page has them in their place, and they were seen twice.
                    flight.down()
                    pane = AgentRoute.pane(out.paneID)
                    null
                } else "That computer isn't answering."
            } catch (e: CancellationException) {
                throw e
            } catch (e: Throwable) {
                ErrorText.of(e, e.toString())
            }
            failed = error
            PendingTabs.settled(this@PendingTab)
        }
    }
}

/** Every new tab awaiting send, whose page is up, or whose computer is still at it. */
internal object PendingTabs {
    private val all = sharedStateMapOf<String, PendingTab>()
    private var next = 0L
    /** A failure nobody saw: the user left the page before it came. The
     *  agents list shows it. */
    var lost by sharedStateOf<String?>(null)

    operator fun get(id: String): PendingTab? = all[id]

    fun begin(
        title: String,
        base: String,
        nav: NavPath?,
        agentName: String? = null,
        lazy: Boolean = false,
        worktree: Boolean = true,
        agent: AgentKind? = null,
        launch: AgentLaunchChoice? = null,
        onFollowUpDraft: (paneID: String, draft: String, blank: FieldSelection?) -> Unit = { _, _, _ -> },
        uploadData: (suspend (data: ByteArray, mimeType: String, name: String?) -> String)? = null,
        uploadFile: (suspend (file: java.io.File, mimeType: String, name: String) -> String)? = null,
        loadCommands: (suspend () -> List<AgentCommand>)? = null,
        loadMentions: (suspend () -> List<AgentCommand>)? = null,
        loadPrompts: (suspend () -> List<PromptInfo>?)? = null,
        create: suspend (worktree: Boolean, prompt: String?, onStep: (WorktreeStep) -> Unit) -> CreatedTab?,
    ): PendingTab {
        val t = PendingTab(
            id = "wt" + (++next).toString(36) + "-" + System.nanoTime().toString(36),
            title = title,
            agentName = agentName,
            base = base.trim(),
            lazy = lazy,
            wantsWorktree = worktree,
            agent = agent,
            launch = launch,
            launchedFrom = nav,
            create = create,
            onFollowUpDraft = onFollowUpDraft,
            uploadData = uploadData,
            uploadFile = uploadFile,
            loadCommands = loadCommands,
            loadMentions = loadMentions,
            loadPrompts = loadPrompts,
        )
        all[t.id] = t
        return t
    }

    fun composeMessage(paths: List<String>, text: String): String {
        val quoted = paths.map { if (' ' in it) "\"$it\"" else it }
        val trimmed = text.trim()
        return (quoted + trimmed).filter { it.isNotEmpty() }.joinToString(" ")
    }

    /** A try ended: the tab's page takes the pending one's place; with
     *  the page gone, the tab just stays in the list, or the failure goes
     *  to [lost]. */
    fun settled(t: PendingTab) {
        val pane = t.pane
        if (pane != null) {
            if (swapPage(t.nav, t.route, pane) || swapPage(t.launchedFrom, t.route, pane)) {
                t.swapped = true
                if (t.typing()) ComposerFocus.give(pane.removePrefix(AgentRoute.PANE_PREFIX))
                return
            }
            if (t.shown == 0) {
                all.remove(t.id)
                if (t.awayError != null) lost = t.awayError
            }
            return
        }
        if (t.shown == 0) {
            all.remove(t.id)
            lost = t.failed
        }
    }

    /** The page left the screen. */
    fun left(t: PendingTab) {
        if (t.shown == 0 && !t.busy) all.remove(t.id)
    }

    fun stepText(st: WorktreeStep): String = st.text ?: ""

    internal fun clear() { all.clear(); lost = null }
}

/** The cursor and the keyboard, from a new chat's composer to that of the chat
 *  it became: whoever typed on goes on typing. */
internal object ComposerFocus {
    private var given: Pair<String, Long>? = null

    fun give(paneID: String) { given = HerdrScope.local(paneID) to System.nanoTime() }

    /** Whether [paneID]'s composer is the one to type in: said once. */
    fun take(paneID: String): Boolean {
        if (given?.first != HerdrScope.local(paneID)) return false
        return isFor(paneID).also { given = null }
    }

    /** The same, asked by the page around that composer. It leaves the focus
     *  where it is: taken for itself first, the keyboard went down and came
     *  up again with every new chat. */
    fun isFor(paneID: String): Boolean {
        val (pane, at) = given ?: return false
        return pane == HerdrScope.local(paneID) && System.nanoTime() - at < 2_000_000_000L
    }
}

/** Puts page [to] where [from] is on top of [nav], without a slide (the
 *  same page, ready): false when [from] isn't the page shown there. */
internal fun swapPage(nav: NavPath?, from: String, to: String): Boolean {
    if (nav == null) return false
    if (nav is SidebarPath) {
        if (nav.shown != from) return false
        nav.handOver(from, to)
        return true
    }
    val ids = nav.ids
    if (ids.lastOrNull() != from) return false
    nav.handOver(from, to)
    return true
}

/** The page of a new tab awaiting deferred worktree creation or while its worktree is made. */
@Composable
fun AgentPendingTabView(route: String) {
    val nav = LocalNav.current
    val t = PendingTabs[route.removePrefix(AgentRoute.NEW_PREFIX)]
    if (t == null) {
        // Nothing on its way (the app was rebuilt under it): back to the list.
        LaunchedEffect(Unit) { if (nav != null && nav.ids.lastOrNull() == route) nav.pop() }
        Box(Modifier.fillMaxSize().background(Theme.Surface.background))
        return
    }
    val app = me.yetone.alma.app.LocalApp.current
    SideEffect { t.nav = nav }
    DisposableEffect(t) {
        t.shown++
        onDispose {
            t.shown--
            PendingTabs.left(t)
        }
    }
    val pane = t.pane
    // With the tab's page in its place, this one stays as it is till that
    // shows in full (NavPath.handOver).
    if (pane != null && !t.swapped) {
        // Not swapped (another page went on top meanwhile): the tab's page, here.
        CompositionLocalProvider(LocalHerdrComputer provides AgentRoute.computer(pane)) {
            val local = HerdrScope.local(pane.removePrefix(AgentRoute.PANE_PREFIX))
            AgentPaneSeen(local)
            AgentPaneView(paneID = local)
        }
        return
    }
    val failed = t.failed
    LaunchedEffect(failed) { if (failed != null) Haptics.notify(Haptics.Notify.Error) }
    val own = rememberCoroutineScope()
    // The app's: a try outlives the page (Back while it runs).
    val scope = app?.scope ?: own
    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
        if (t.lazy) {
            LazyPendingTabBody(t, scope)
        } else {
            CenteredPendingTabBody(t, failed, scope, Modifier.align(Alignment.Center))
        }
        NavBar(
            title = {
                if (t.lazy) {
                    Column(horizontalAlignment = Alignment.Start) {
                        Text(t.title, color = Theme.Text.primary, style = IosFont.headline, maxLines = 1, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis)
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            if (t.wantsWorktree) {
                                Sym("arrow.triangle.branch", IosFont.caption2, Theme.Text.secondary)
                                val branch = t.base.ifEmpty { "worktree" }
                                val sub = if (!t.agentName.isNullOrEmpty()) "${t.agentName} · $branch" else branch
                                T(sub, IosFont.caption, Theme.Text.secondary, maxLines = 1)
                            } else {
                                AgentGlyph(t.agent?.raw, Theme.Text.secondary, 11.dp)
                                T(t.agent?.title ?: t.agentName ?: "", IosFont.caption, Theme.Text.secondary, maxLines = 1)
                            }
                        }
                    }
                } else {
                    NavTitle(t.title)
                }
            },
            leading = {
                if (nav != null && nav.canPop) NavCircleButton("chevron.left", "Back") { nav.pop() }
                SidebarBackButton()
            },
        )
    }
}

@Composable
private fun CenteredPendingTabBody(t: PendingTab, failed: String?, scope: CoroutineScope, modifier: Modifier) {
    Crossfade(failed, modifier, animationSpec = tween(200, easing = me.yetone.alma.design.Motion.enter), label = "pending") { error ->
        Column(
            Modifier.widthIn(max = 340.dp).padding(horizontal = 24.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            if (error == null) {
                Sym("arrow.triangle.branch", IosFont.title3, Theme.Text.secondary.copy(alpha = 0.75f))
                Spacer(Modifier.height(8.dp))
                T("Creating worktree…", IosFont.body.medium, Theme.Text.primary, maxLines = 1)
                Spacer(Modifier.height(4.dp))
                T(fromText(t), IosFont.footnote, Theme.Text.secondary, maxLines = 1)
                Spacer(Modifier.height(16.dp))
                WorktreeProgress(Modifier.size(160.dp, 2.dp))
                Spacer(Modifier.height(16.dp))
                WorktreeStepLog(t.steps, maxRows = 6, reserveHeight = true, failed = false, modifier = Modifier.widthIn(max = 320.dp).fillMaxWidth())
            } else {
                Sym("exclamationmark.triangle", IosFont.title3, Theme.Text.destructive)
                Spacer(Modifier.height(8.dp))
                T("Couldn't create the worktree", IosFont.body.medium, Theme.Text.primary, align = TextAlign.Center)
                Spacer(Modifier.height(6.dp))
                SelectionContainer {
                    T(error, IosFont.footnote, Theme.Text.secondary, maxLines = 6, align = TextAlign.Center)
                }
                Spacer(Modifier.height(20.dp))
                ProminentButton(height = 44.dp, radius = 22.dp, padding = 22.dp, onClick = { t.run(scope) }) {
                    T("Try again", IosFont.body.medium, LocalContentColor.current)
                }
                Spacer(Modifier.height(14.dp))
                UnavailableActionButton("Open without worktree") { t.run(scope, worktree = false) }
            }
        }
    }
}

@Composable
private fun LazyPendingTabBody(t: PendingTab, scope: CoroutineScope) {
    var focusRequest by remember { mutableIntStateOf(0) }
    LaunchedEffect(t.id) {
        if (t.first == null) focusRequest += 1
    }
    val topInset = LocalSheetToolbarInset.current + 54.dp
    CompositionLocalProvider(LocalSendFlight provides t.flight) {
        Column(
            // The insets the chat's own composer has: it takes this one's place.
            Modifier.fillMaxSize()
                .statusBarsPadding()
                .padding(top = topInset)
                .iosBottomSafeArea()
                .imePadding(),
        ) {
            // The message that stood here when the page came, if any: it
            // was sent before.
            val stood = remember(t.id) { t.first?.key }
            Box(Modifier.weight(1f).fillMaxWidth()) {
                NewChatHint(t) { focusRequest += 1 }
                t.first?.let { FirstMessage(t, it, stood, scope) }
            }
            LazyComposerBar(t, scope, focusRequest) { focusRequest += 1 }
        }
    }
    // The first message's words, on their way from the field to their
    // bubble: over the composer too, which they leave from.
    SendFlightLayer(t.flight, SendFlightBubble(14.dp, 10.dp, Theme.Radius.bubble, Theme.Bubble.user)) { words, _ ->
        LinkedText(words, IosFont.message, Theme.Bubble.userText)
    }
}

/** What the page says until the first message goes. */
@Composable
private fun NewChatHint(t: PendingTab, onTap: () -> Unit) {
    AnimatedVisibility(t.first == null, enter = EnterTransition.None, exit = fadeOut(tween(160, easing = Motion.enter))) {
        Column(
            Modifier.fillMaxSize()
                .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null, onClick = onTap)
                .padding(horizontal = 24.dp),
            verticalArrangement = Arrangement.Center,
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            if (t.wantsWorktree) {
                Sym("arrow.triangle.branch", IosFont.title3, Theme.Text.secondary.copy(alpha = 0.7f))
                Spacer(Modifier.height(8.dp))
                T("New worktree chat", IosFont.headline, Theme.Text.primary, align = TextAlign.Center)
                Spacer(Modifier.height(6.dp))
                T(readyDetail(t), IosFont.subheadline, Theme.Text.secondary, Modifier.widthIn(max = 320.dp), align = TextAlign.Center)
            } else {
                // A plain new chat: the agent's mark and name, nothing to explain.
                AgentGlyph(t.agent?.raw, Theme.Text.secondary.copy(alpha = 0.7f), 26.dp)
                Spacer(Modifier.height(10.dp))
                T(t.agent?.title ?: t.agentName ?: "", IosFont.headline, Theme.Text.primary, align = TextAlign.Center)
            }
        }
    }
}

/** The first message where the chat it starts will have it, and under it how
 *  that start goes. */
@Composable
private fun FirstMessage(t: PendingTab, first: PendingTab.First, stood: String?, scope: CoroutineScope) {
    val reduce = LocalReduceMotion.current
    val scroll = rememberScrollState()
    LaunchedEffect(t.steps.size, t.failed) {
        scroll.animateScrollTo(scroll.maxValue)
    }
    // The steps come in once the words are on their way.
    val card = remember { Animatable(if (first.key == stood) 1f else 0f) }
    LaunchedEffect(Unit) {
        if (card.value < 1f) card.animateTo(1f, tween(240, delayMillis = if (t.flight.hides(first.key)) 140 else 40, easing = WtStepEase))
    }
    Column(
        // The paddings of the chat's own list: its first message stands here too.
        Modifier.fillMaxSize()
            .verticalScroll(scroll)
            .padding(horizontal = Theme.Spacing.gutter, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        // Another one, after a try that failed: the old one goes as it comes.
        AnimatedContent(
            first,
            Modifier.fillMaxWidth(),
            transitionSpec = {
                EnterTransition.None togetherWith fadeOut(tween(160, easing = Motion.enter)) using
                    SizeTransform(clip = false) { _, _ -> if (reduce) snap() else tween(240, easing = Motion.move) }
            },
            contentAlignment = Alignment.TopEnd,
            contentKey = { it.key },
            label = "first-message",
        ) { FirstMessageBubble(it, sent = it.key != stood) }
        InlineWorktreeCard(
            t = t,
            scope = scope,
            modifier = Modifier.graphicsLayer {
                alpha = card.value
                translationY = if (reduce) 0f else (1f - card.value) * 8.dp.toPx()
            },
        )
    }
}

@Composable
private fun FirstMessageBubble(first: PendingTab.First, /** Just now, on this page. */ sent: Boolean) {
    val flight = LocalSendFlight.current
    val reduce = LocalReduceMotion.current
    // Words that flew in are here with the frame they land in.
    val enter = remember { Animatable(if (sent && flight?.hides(first.key) != true) 0f else 1f) }
    LaunchedEffect(Unit) { if (enter.value < 1f) enter.animateTo(1f, tween(240, easing = WtStepEase)) }
    Row(
        Modifier.fillMaxWidth().graphicsLayer {
            alpha = enter.value
            translationY = if (reduce) 0f else (1f - enter.value) * 10.dp.toPx()
        },
        horizontalArrangement = Arrangement.End,
    ) {
        Spacer(Modifier.width(48.dp))
        Column(
            Modifier.weight(1f, fill = false),
            horizontalAlignment = Alignment.End,
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            first.images.forEach { img ->
                Image(
                    bitmap = img,
                    contentDescription = null,
                    contentScale = ContentScale.Fit,
                    modifier = Modifier.sizeIn(maxWidth = 220.dp, maxHeight = 220.dp)
                        .clip(RoundedCornerShape(Theme.Radius.bubble)),
                )
            }
            first.fileNames.forEach { name ->
                Row(
                    Modifier.clip(RoundedCornerShape(10.dp))
                        .background(Theme.Text.primary.copy(alpha = 0.06f))
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Sym("doc", IosFont.caption, Theme.Text.secondary)
                    Text(name, color = Theme.Text.primary, style = IosFont.footnote, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
                }
            }
            if (first.text.isNotEmpty()) {
                LinkedText(
                    first.text, IosFont.message, Theme.Bubble.userText,
                    Modifier.sendFlightTarget(first.key)
                        .background(Theme.Bubble.user, RoundedCornerShape(Theme.Radius.bubble))
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                )
            }
        }
    }
}

/** The steps under the queued first message: no box and no progress bar,
 *  a title with the time so far and the steps strung on a hairline, each
 *  done one keeping how long it took (desktop: hdsLazyCard, iOS: inlineCard). */
@Composable
private fun InlineWorktreeCard(t: PendingTab, scope: CoroutineScope, modifier: Modifier = Modifier) {
    // A new try starts its steps over: the last one's go as they come.
    AnimatedContent(
        t.lastTry,
        modifier.widthIn(max = 420.dp).fillMaxWidth(),
        transitionSpec = {
            fadeIn(tween(200, easing = Motion.enter)) togetherWith fadeOut(tween(140, easing = Motion.enter)) using SizeTransform(clip = false) { _, _ -> snap() }
        },
        contentKey = { it.number },
        label = "try",
    ) { TryCard(t, it, scope) }
}

@Composable
private fun TryCard(t: PendingTab, now: PendingTab.Try, scope: CoroutineScope) {
    val error = now.failed
    val failed = error != null
    Column(Modifier.fillMaxWidth()) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AnimatedContent(
                if (failed) (if (now.worktree) "Couldn't create the worktree" else "Couldn't open the chat") else cardTitle(t, now),
                transitionSpec = {
                    fadeIn(tween(180, easing = Motion.enter)) togetherWith fadeOut(tween(120, easing = Motion.enter)) using SizeTransform(clip = false) { _, _ -> snap() }
                },
                label = "title",
            ) { T(it, IosFont.subheadline.medium, Theme.Text.primary, maxLines = 1) }
            // The rest of the row: the time so far sits at its end.
            Box(Modifier.weight(1f)) {
                if (now.worktree) T(fromText(t), IosFont.caption, Theme.Text.secondary.copy(alpha = 0.7f), maxLines = 1)
            }
            if (!failed && now.startedAtMs > 0L) {
                ElapsedText(now.startedAtMs)
            }
        }
        if (now.steps.isNotEmpty()) {
            Spacer(Modifier.height(6.dp))
            WorktreeTimeline(now.steps, failed = failed, modifier = Modifier.fillMaxWidth())
        }
        if (error != null) {
            val shown = remember { Animatable(0f) }
            LaunchedEffect(Unit) { shown.animateTo(1f, tween(200, easing = Motion.enter)) }
            Column(Modifier.padding(start = WtTextInset).graphicsLayer { alpha = shown.value }) {
                if (error.isNotEmpty()) {
                    Spacer(Modifier.height(8.dp))
                    SelectionContainer {
                        T(error, IosFont.footnote, Theme.Text.secondary, maxLines = 6)
                    }
                }
                Spacer(Modifier.height(12.dp))
                @OptIn(ExperimentalLayoutApi::class)
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                    itemVerticalAlignment = Alignment.CenterVertically,
                ) {
                    ProminentButton(height = 36.dp, radius = 18.dp, padding = 16.dp, enabled = !t.busy, onClick = { t.run(scope, worktree = t.wantsWorktree) }) {
                        T("Try again", IosFont.footnote.medium, LocalContentColor.current)
                    }
                    if (t.wantsWorktree) UnavailableActionButton("Open without worktree") { if (!t.busy) t.run(scope, worktree = false) }
                }
            }
        }
    }
}

private val WtMark = 12.dp
private val WtRow = 24.dp

/** Where a timeline step's words start: past its mark. */
private val WtTextInset = WtMark + 10.dp

/** The steps on a hairline: a check on each done one with how long it took
 *  on the right, a breathing dot on the one in hand, or a cross when it
 *  failed (desktop: hdsWtTimeline, iOS: StepTimeline). */
@Composable
private fun WorktreeTimeline(lines: List<WorktreeLogLine>, failed: Boolean, modifier: Modifier = Modifier) {
    val rail = Theme.Text.primary.copy(alpha = 0.13f)
    Column(modifier, horizontalAlignment = Alignment.Start) {
        lines.forEachIndexed { idx, line ->
            key(line.index) {
                val last = idx == lines.lastIndex
                AnimatedVisibility(
                    visibleState = me.yetone.alma.design.rememberArriving(),
                    enter = fadeIn(tween(220, easing = WtStepEase)) + slideInVertically(tween(220, easing = WtStepEase)) { it / 6 },
                    exit = fadeOut(tween(120)),
                ) {
                    Row(
                        Modifier.fillMaxWidth().height(WtRow).drawBehind {
                            if (idx > 0) {
                                // The hairline from the mark above, stopping short of both.
                                val gap = (WtRow - WtMark).toPx() / 2
                                val x = WtMark.toPx() / 2
                                drawLine(rail, Offset(x, -gap + 3.dp.toPx()), Offset(x, gap - 3.dp.toPx()), strokeWidth = 1.dp.toPx())
                            }
                        },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Box(Modifier.size(WtMark), contentAlignment = Alignment.Center) {
                            when {
                                last && failed -> Sym("xmark", 9.dp, Theme.Text.destructive.copy(alpha = 0.85f))
                                last -> BreathingDot()
                                else -> Sym("checkmark", 10.dp, Theme.Text.secondary.copy(alpha = 0.65f))
                            }
                        }
                        val color = when {
                            last && failed -> Theme.Text.destructive.copy(alpha = 0.85f)
                            last -> Theme.Text.primary.copy(alpha = 0.9f)
                            else -> Theme.Text.secondary
                        }
                        T(PendingTabs.stepText(line.step), IosFont.caption, color, Modifier.weight(1f), maxLines = 1)
                        if (!last) {
                            T(
                                wtStepDuration(lines[idx + 1].atMs - line.atMs),
                                IosFont.caption2.copy(fontFeatureSettings = "tnum"),
                                Theme.Text.secondary.copy(alpha = 0.6f),
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
        }
    }
}

/** How long a step took: tenths of a second under a minute, then minutes
 *  and seconds. */
internal fun wtStepDuration(ms: Long): String {
    val t = ms.coerceAtLeast(0L)
    if (t < 60_000L) return "%.1fs".format(java.util.Locale.ROOT, t / 1000.0)
    val sec = t / 1000L
    return "%dm %02ds".format(java.util.Locale.ROOT, sec / 60, sec % 60)
}


private fun pendingThumbnail(bitmap: Bitmap): ImageBitmap {
    val scale = minOf(1f, 192f / maxOf(bitmap.width, bitmap.height))
    val small = if (scale < 1f) Bitmap.createScaledBitmap(bitmap, maxOf(1, (bitmap.width * scale).toInt()), maxOf(1, (bitmap.height * scale).toInt()), true) else bitmap
    return small.asImageBitmap()
}

private suspend fun attachPendingBitmap(t: PendingTab, image: Bitmap) {
    val png = withContext(Dispatchers.Default) { ByteArrayOutputStream().also { image.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray() }
    val thumb = pendingThumbnail(image)
    if (png.size < 8_000_000) {
        t.uploadBytes(thumb, png, "image/png")
    } else {
        val jpeg = withContext(Dispatchers.Default) { ByteArrayOutputStream().also { image.compress(Bitmap.CompressFormat.JPEG, 85, it) }.toByteArray() }
        t.uploadBytes(thumb, jpeg, "image/jpeg")
    }
}

private suspend fun attachPendingPhoto(context: Context, t: PendingTab, uri: Uri) {
    val resolver = context.contentResolver
    val data = withContext(Dispatchers.IO) { runCatching { resolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull() } ?: return
    val image = withContext(Dispatchers.Default) {
        runCatching { ImageDecoder.decodeBitmap(ImageDecoder.createSource(ByteBuffer.wrap(data))) { d, _, _ -> d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE } }.getOrNull()
    } ?: return
    val thumb = pendingThumbnail(image)
    if (resolver.getType(uri) == "image/png") {
        t.uploadBytes(thumb, data, "image/png")
    } else {
        val jpeg = withContext(Dispatchers.Default) { ByteArrayOutputStream().also { image.compress(Bitmap.CompressFormat.JPEG, 85, it) }.toByteArray() }
        t.uploadBytes(thumb, jpeg, "image/jpeg")
    }
}

private suspend fun attachPendingVideo(context: Context, t: PendingTab, uri: Uri) {
    val uploader = t.uploadFile ?: return
    if (t.attachments.size >= MAX_PENDING_ATTACHMENTS) return
    t.uploadError = null
    val attachment = ComposerAttachment(null, null, isVideo = true)
    t.attachments.add(attachment)
    var video: me.yetone.alma.chat.ExportedVideo? = null
    try {
        val v = me.yetone.alma.chat.VideoExport.mp4(context, uri)
        video = v
        if (v.bytes > 200_000_000) throw AgentError("${v.name} is over 200 MB.")
        if (t.attachments.none { it.id == attachment.id }) return
        attachment.thumbnail = v.thumbnail?.let { pendingThumbnail(it) }
        attachment.name = v.name
        attachment.path = uploader(v.file, "video/mp4", v.name)
    } catch (e: CancellationException) {
        t.attachments.removeAll { it.id == attachment.id }
        throw e
    } catch (e: Throwable) {
        t.attachments.removeAll { it.id == attachment.id }
        t.uploadError = ErrorText.of(e, e.toString())
    } finally {
        video?.let { v -> withContext(NonCancellable + Dispatchers.IO) { v.discard() } }
    }
}

private suspend fun attachPendingFile(context: Context, t: PendingTab, uri: Uri) {
    val resolver = context.contentResolver
    val name = withContext(Dispatchers.IO) {
        runCatching {
            resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
                if (c.moveToFirst()) c.getString(0) else null
            }
        }.getOrNull()
    } ?: uri.lastPathSegment?.substringAfterLast('/') ?: "file"
    val data = withContext(Dispatchers.IO) { runCatching { resolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull() }
    if (data == null) {
        t.uploadError = "Couldn't read $name."
        return
    }
    if (data.size > 30_000_000) {
        t.uploadError = "$name is over 30 MB."
        return
    }
    val ext = name.substringAfterLast('.', "").lowercase()
    val mime = resolver.getType(uri)
        ?: MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext)
        ?: "application/octet-stream"
    t.uploadBytes(null, data, mime, name)
}

@Composable
private fun LazyComposerBar(t: PendingTab, scope: CoroutineScope, focusRequest: Int, onRequestFocus: () -> Unit) {
    val context = LocalContext.current
    val attachMenu = rememberMenuToggle()
    var takingPhoto by remember { mutableStateOf(false) }
    val photos = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia(MAX_PENDING_ATTACHMENTS)) { uris ->
        val room = (MAX_PENDING_ATTACHMENTS - t.attachments.size).coerceAtLeast(0)
        for (uri in uris.take(room)) {
            Haptics.selection()
            scope.launch {
                if (context.contentResolver.getType(uri)?.startsWith("video/") == true) attachPendingVideo(context, t, uri)
                else attachPendingPhoto(context, t, uri)
            }
        }
    }
    val files = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        val room = (MAX_PENDING_ATTACHMENTS - t.attachments.size).coerceAtLeast(0)
        for (uri in uris.take(room)) {
            Haptics.selection()
            scope.launch { attachPendingFile(context, t, uri) }
        }
    }
    val busy = t.starting
    val canSend = t.canSend
    val placeholder = if (!t.agentName.isNullOrEmpty()) "Message ${HerdrAccount.named(t.agentName, t.launch?.account?.name)}" else "Message"
    // Where the field's words are, for the first message's flight to leave from.
    val wordsOrigin = remember { SendFlightOrigin() }
    val reduceMotion = LocalReduceMotion.current
    val submit = {
        if (t.canSend) {
            Haptics.impact(Haptics.Impact.Light)
            val words = t.draft.trim()
            if (!reduceMotion && t.attachments.isEmpty() && herdrSendFlies(words)) t.flight.start(words, wordsOrigin)
            if (t.submit(scope)) t.first?.let { t.flight.claim(it.key, words) }
        }
    }
    // Whether the cursor is here and typing goes to it, for the chat's own
    // composer to go on with.
    val ime = WindowInsets.ime
    val density = LocalDensity.current
    val hardware = LocalConfiguration.current.let { it.keyboard == Configuration.KEYBOARD_QWERTY && it.hardKeyboardHidden == Configuration.HARDKEYBOARDHIDDEN_NO }
    DisposableEffect(t, ime, density, hardware) {
        val typing = { t.focused && (hardware || ime.getBottom(density) > 0) }
        t.typing = typing
        onDispose { if (t.typing === typing) t.typing = { false } }
    }
    var slashClosed by remember(t.id) { mutableStateOf(false) }
    val agentRaw = t.agent?.raw
    val mentionSigil = AgentCommand.mentionSigil(agentRaw)
    LaunchedEffect(t.id) {
        if (t.ownCommands == null && t.loadCommands != null) t.ownCommands = t.loadCommands.invoke()
    }
    LaunchedEffect(t.id, mentionSigil) {
        if (t.mentions == null && t.loadMentions != null) t.mentions = t.loadMentions.invoke()
    }
    LaunchedEffect(t.draft) {
        if (slashClosed && AgentCommand.slashQuery(t.draft) == null &&
            mentionSigil?.let { AgentCommand.mentionQuery(t.draft, it) } == null
        ) {
            slashClosed = false
        }
    }
    val slash = if (slashClosed) null else AgentCommand.slashQuery(t.draft)
    // Asked again at the next "/" when the computer didn't answer.
    LaunchedEffect(t.id, slash != null) {
        if (slash != null && t.prompts == null && t.loadPrompts != null) t.prompts = t.loadPrompts.invoke()
    }
    val mention = if (slashClosed || slash != null || mentionSigil == null) null else AgentCommand.mentionQuery(t.draft, mentionSigil)
    val matchedSlash = if (slash != null) {
        val own = t.ownCommands.orEmpty()
        val ownNames = own.map { it.name }.toSet()
        val all = AgentCommand.builtIn(agentRaw).filter { it.name !in ownNames } + own
        AgentCommand.matching(slash, all)
    } else {
        emptyList()
    }
    val matchedPrompts = if (slash != null) PromptInfo.matching(slash, t.prompts.orEmpty()) else emptyList()
    val matchedMentions = if (mention != null && mentionSigil != null) {
        AgentCommand.matchingMentions(mention.first, t.mentions.orEmpty(), mentionSigil)
    } else {
        emptyList()
    }
    val listShown = matchedSlash.isNotEmpty() || matchedPrompts.isNotEmpty() || matchedMentions.isNotEmpty()
    Column(Modifier.fillMaxWidth().padding(vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        AnimatedVisibility(matchedSlash.isNotEmpty() || matchedPrompts.isNotEmpty(), enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
            SlashCommandList(
                matchedSlash,
                prompts = matchedPrompts,
                // It fills the field, its first {{blank}} selected; Send sends it.
                pickPrompt = { prompt ->
                    Haptics.selection()
                    t.pickPrompt(prompt)
                    // One that is itself a "/name" would hold the list open.
                    slashClosed = true
                    onRequestFocus()
                },
            ) { cmd ->
                Haptics.selection()
                t.draft = "/${cmd.name} "
            }
        }
        AnimatedVisibility(mention != null && mentionSigil != null && matchedMentions.isNotEmpty(), enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
            val sigil = mentionSigil ?: '@'
            SlashCommandList(matchedMentions, sigil.toString()) { cmd ->
                Haptics.selection()
                val at = AgentCommand.mentionQuery(t.draft, sigil)?.second ?: return@SlashCommandList
                t.draft = t.draft.substring(0, at) + AgentCommand.mentionText(cmd.name, sigil) + " "
            }
        }
        t.uploadError?.let { err ->
            T(err, IosFont.caption, Theme.Text.destructive, Modifier.fillMaxWidth().padding(horizontal = 16.dp))
        }
        if (t.attachments.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                t.attachments.forEach { a ->
                    key(a.id) {
                        val appear = remember { MutableTransitionState(false) }.apply { targetState = true }
                        AnimatedVisibility(appear, enter = scaleIn(Motion.snappy(), initialScale = 0.7f) + fadeIn(Motion.snappy())) {
                            Box(Modifier.padding(top = 6.dp, end = 6.dp)) {
                                Box(contentAlignment = Alignment.Center) {
                                    AttachmentPreview(a)
                                    if (a.path == null) Spinner()
                                }
                                Box(
                                    Modifier.align(Alignment.TopEnd).offset(6.dp, (-6).dp).size(20.dp)
                                        .clip(CircleShape).background(Color.Black.copy(alpha = 0.6f))
                                        .pressable { t.attachments.removeAll { it.id == a.id } }
                                        .semantics { contentDescription = if (a.isVideo) "Remove video" else if (a.thumbnail == null) "Remove file" else "Remove photo" },
                                    contentAlignment = Alignment.Center,
                                ) { Sym("xmark", 10.dp, Color.White) }
                            }
                        }
                    }
                }
            }
        }
        AgentComposerCard(onTap = onRequestFocus) {
            Box(Modifier.fillMaxWidth().heightIn(min = 36.dp), contentAlignment = Alignment.CenterStart) {
                AgentComposerField(
                    text = t.draft,
                    onTextChange = { t.draft = it },
                    placeholder = placeholder,
                    modifier = Modifier.fillMaxWidth().agentCardField()
                        // Inside the padding: the words' own box.
                        .onGloballyPositioned { wordsOrigin.rect = it.windowRect() }
                        .onFocusChanged { t.focused = it.hasFocus },
                    focusRequest = focusRequest,
                    select = t.blankSelection,
                    onSelected = { t.selected = it },
                    pieces = { ComposerMarks.agentPieces(it, AgentCommand.builtIn(t.agent?.raw) + t.ownCommands.orEmpty(), mentionSigil, t.mentions.orEmpty()) },
                    onReturn = submit,
                    onEscape = {
                        if (!listShown) false else { slashClosed = true; true }
                    },
                    onFocusLost = { if (listShown) slashClosed = true },
                    onPasteImages = { images ->
                        if (!t.canUpload) return@AgentComposerField
                        val room = (MAX_PENDING_ATTACHMENTS - t.attachments.size).coerceAtLeast(0)
                        for (image in images.take(room)) {
                            Haptics.selection()
                            scope.launch { attachPendingBitmap(t, image) }
                        }
                    },
                )
            }
            if (t.canUpload) {
                Box(Modifier.layoutId(ComposerBarLayout.LEADING)) {
                    AgentAttachButton(attachMenu, enabled = t.attachments.size < MAX_PENDING_ATTACHMENTS)
                    IosMenu(
                        attachMenu.open,
                        attachMenu::dismiss,
                        buildList {
                            add(MenuItem("Photos & Videos", "photo.on.rectangle") {
                                photos.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
                            })
                            if (context.packageManager.hasSystemFeature(android.content.pm.PackageManager.FEATURE_CAMERA_ANY)) {
                                add(MenuItem("Take Photo", "camera") { takingPhoto = true })
                            }
                            add(MenuItem("Files", "folder") { files.launch(arrayOf("*/*")) })
                        },
                        offset = aboveTools, alignment = Alignment.BottomStart, focusable = false,
                    )
                    BackHandler(enabled = attachMenu.open) { attachMenu.dismiss() }
                    FullScreenCover(takingPhoto, onDismiss = { takingPhoto = false }, darkTop = true) {
                        me.yetone.alma.chat.CameraPicker { bmp ->
                            takingPhoto = false
                            if (bmp != null) {
                                Haptics.selection()
                                scope.launch {
                                    val jpeg = withContext(Dispatchers.Default) { me.yetone.alma.chat.AttachmentImage.jpeg(bmp) } ?: return@launch
                                    t.uploadBytes(pendingThumbnail(bmp), jpeg, "image/jpeg")
                                }
                            }
                        }
                    }
                }
            }
            // What the agent starts on: the same row a running chat has. With
            // the first message gone it stands as it is, dimmed, until the
            // chat's own takes its place, or the start fails and it can be
            // changed again.
            val launch = t.launch?.takeIf { it.available }
            if (launch != null) {
                if (launch.supportsPermissionMode) {
                    ComposerMoreButton(
                        {
                            val cur = launch.effectivePermissionMode
                            listOf(
                                MenuItem.Header("Permission mode"),
                                MenuItem("Ask every time", checked = cur == "ask") {
                                    Haptics.selection()
                                    launch.choosePermissionMode("ask")
                                },
                                MenuItem("Full access", checked = cur == "bypass") {
                                    Haptics.selection()
                                    launch.choosePermissionMode("bypass")
                                },
                            ) + accountItems(launch)
                        },
                        Modifier.layoutId(ComposerBarLayout.LEADING).held(busy),
                    )
                }
                AgentEffortButton(launch, Modifier.layoutId(ComposerBarLayout.YIELDS).held(busy))
                AgentModelButton(launch, Modifier.layoutId(ComposerBarLayout.FLEXIBLE).held(busy))
            }
            AgentSendButton(canSend, busy, submit)
        }
    }
}

/** Not to be used for now: dimmed, and a touch does nothing. */
private fun Modifier.held(held: Boolean): Modifier = composed {
    val shown by animateFloatAsState(if (held) 0.4f else 1f, tween(160, easing = Motion.enter), label = "held")
    graphicsLayer { alpha = shown }.then(
        if (!held) Modifier else Modifier.semantics { disabled() }.pointerInput(Unit) {
            awaitPointerEventScope { while (true) awaitPointerEvent(PointerEventPass.Initial).changes.forEach { it.consume() } }
        },
    )
}

/** The logins to start on, while the computer has more than the default. */
private fun accountItems(launch: AgentLaunchChoice): List<MenuItem> {
    val accounts = launch.accounts
    if (accounts.isEmpty()) return emptyList()
    val cur = launch.account
    fun row(title: String, account: HerdrAccount?) = MenuItem(title, checked = cur == account) {
        Haptics.selection()
        launch.chooseAccount(account)
    }
    return listOf(MenuItem.Divider, MenuItem.Header("Account"), row("Default account", null)) + accounts.map { row(it.name, it) }
}

@Composable
private fun ElapsedText(sinceMs: Long) {
    var sec by remember(sinceMs) { mutableIntStateOf(((System.currentTimeMillis() - sinceMs) / 1000L).toInt().coerceAtLeast(0)) }
    LaunchedEffect(sinceMs) {
        while (true) {
            delay(1000L)
            sec = ((System.currentTimeMillis() - sinceMs) / 1000L).toInt().coerceAtLeast(0)
        }
    }
    if (sec >= 1) {
        val label = if (sec < 60) "${sec}s" else "%dm %02ds".format(sec / 60, sec % 60)
        T(label, IosFont.caption.copy(fontFeatureSettings = "tnum"), Theme.Text.secondary.copy(alpha = 0.75f), maxLines = 1)
    }
}

@Composable
private fun WorktreeStepLog(
    lines: List<WorktreeLogLine>,
    maxRows: Int,
    reserveHeight: Boolean,
    failed: Boolean,
    modifier: Modifier = Modifier,
) {
    val rowHeight = 20.dp
    val shown = if (lines.size > maxRows) lines.takeLast(maxRows) else lines
    Column(
        modifier.then(if (reserveHeight) Modifier.heightIn(min = rowHeight * maxRows) else Modifier),
        horizontalAlignment = Alignment.Start,
    ) {
        shown.forEachIndexed { idx, line ->
            key(line.index) {
                val last = idx == shown.lastIndex
                AnimatedVisibility(
                    visibleState = me.yetone.alma.design.rememberArriving(),
                    enter = fadeIn(tween(220, easing = WtStepEase)) + slideInVertically(tween(220, easing = WtStepEase)) { it / 3 },
                    exit = fadeOut(tween(120)),
                ) {
                    Row(
                        Modifier.fillMaxWidth().height(rowHeight),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(7.dp),
                    ) {
                        Box(Modifier.size(12.dp), contentAlignment = Alignment.Center) {
                            when {
                                last && failed -> Sym("xmark", 9.dp, Theme.Text.destructive.copy(alpha = 0.85f))
                                last -> BreathingDot()
                                else -> Sym("checkmark", 10.dp, Theme.Text.secondary.copy(alpha = 0.65f))
                            }
                        }
                        val color = when {
                            last && failed -> Theme.Text.destructive.copy(alpha = 0.85f)
                            last -> Theme.Text.primary.copy(alpha = 0.85f)
                            else -> Theme.Text.secondary.copy(alpha = 0.65f)
                        }
                        T(PendingTabs.stepText(line.step), IosFont.caption, color, Modifier.weight(1f), maxLines = 1)
                    }
                }
            }
        }
    }
}

@Composable
private fun BreathingDot() {
    val reduce = LocalReduceMotion.current
    val at = rememberAmbient(Ambient.Fade, running = !reduce)
    val ink = Theme.Text.primary
    Box(Modifier.size(4.5.dp).drawBehind { drawCircle(ink.copy(alpha = if (reduce) 0.6f else 0.35f + 0.35f * ambientSwing(at.longValue, 700))) })
}

internal fun fromText(t: PendingTab): String =
    if (t.base.isEmpty()) "From the base branch" else "From ${t.base}"

internal fun readyDetail(t: PendingTab): String =
    if (t.base.isEmpty()) "A fresh worktree from the base branch will be created when you send your first message."
    else "A fresh worktree from ${t.base} will be created when you send your first message."

private fun cardTitle(t: PendingTab, now: PendingTab.Try): String {
    when (now.steps.lastOrNull()?.step?.step) {
        "send" -> return "Sending message…"
        "agent" -> if (!t.agentName.isNullOrEmpty()) return "Starting ${t.agentName}…"
    }
    return if (now.worktree) "Creating worktree…" else "Opening chat…"
}

/** An indeterminate bar: a third of it sweeps across, steadily. */
@Composable
private fun WorktreeProgress(modifier: Modifier = Modifier) {
    val reduce = LocalReduceMotion.current
    val at = rememberAmbient(if (reduce) Ambient.Fade else Ambient.Move)
    val ink = Theme.Text.primary
    Box(
        modifier.clip(RoundedCornerShape(1.dp)).background(ink.copy(alpha = 0.08f))
            .drawBehind {
                val p = ambientLoop(at.longValue, 1200)
                if (reduce) {
                    val alpha = 0.15f + 0.3f * (1f - abs(2f * p - 1f))
                    drawRect(ink.copy(alpha = alpha), Offset.Zero, size)
                    return@drawBehind
                }
                val w = size.width / 3
                drawRect(ink.copy(alpha = 0.5f), Offset(-w + p * (size.width + w), 0f), Size(w, size.height))
            },
    )
}

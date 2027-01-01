// One rounded field, a + for photos and files, and a round send/stop
// button. Photos are downscaled and inlined as data URLs; other files are
// inlined as-is (text-like ones become text on the Mac side).
// Port of Chat/ComposerView.swift.

package me.yetone.alma.chat

import me.yetone.alma.design.sysFont
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import me.yetone.alma.design.windowRect
import me.yetone.alma.design.iosBottomSafeArea
import me.yetone.alma.design.iosBottomInset
import android.Manifest
import android.app.Activity
import android.content.ClipboardManager
import android.content.Context
import android.content.ContextWrapper
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.ImageDecoder
import android.net.Uri
import android.provider.OpenableColumns
import android.util.Base64
import android.webkit.MimeTypeMap
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageCapture
import androidx.camera.core.ImageCaptureException
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.ui.layout.layoutId
import androidx.compose.ui.unit.DpOffset
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.expandHorizontally
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.shrinkHorizontally
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.draganddrop.dragAndDropTarget
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.layout.heightIn
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.font.FontWeight
import me.yetone.alma.personal.personalGlass
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.content.contentReceiver
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.input.InputTransformation
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draganddrop.DragAndDropEvent
import androidx.compose.ui.draganddrop.DragAndDropTarget
import androidx.compose.ui.draganddrop.mimeTypes
import androidx.compose.ui.draganddrop.toAndroidDragEvent
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalTextToolbar
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.settings.Feature
import me.yetone.alma.settings.shows
import me.yetone.alma.artifacts.ComputerSheet
import me.yetone.alma.artifacts.FileKind
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.FullScreenCover
import me.yetone.alma.design.IosAlert
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.MenuItem
import me.yetone.alma.support.L10n
import me.yetone.alma.design.Motion
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.personal.BotNewChat
import me.yetone.alma.personal.BotProfile
import me.yetone.alma.personal.LocalPersonalChat
import me.yetone.alma.design.Sym
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.bold
import me.yetone.alma.design.medium
import me.yetone.alma.design.pressable
import androidx.compose.ui.platform.testTag
import me.yetone.alma.design.semibold
import me.yetone.alma.support.Haptics
import me.yetone.alma.support.Log
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isAltPressed
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import me.yetone.alma.design.isFromHardwareKeyboard
import androidx.compose.ui.input.key.type
import java.io.ByteArrayOutputStream
import java.nio.ByteBuffer
import java.util.UUID
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/** A pending attachment: a photo thumbnail or a document chip. */
class ComposerAttachment(
    val kind: Kind,
    val dataURL: String,
    val mediaType: String,
    val filename: String,
) {
    sealed class Kind {
        /** [bitmap] is the small one the chip shows; null while it is being made.
         *  What is sent, and what the viewer opens, is the data URL. */
        class Image(bitmap: Bitmap?) : Kind() {
            var bitmap by mutableStateOf(bitmap)
        }
        class File(val bytes: Int) : Kind()
    }
    val id: String = UUID.randomUUID().toString()
}

/**
 * Files bigger than this stay on the phone; the relay is not a file
 * transfer channel.
 */
private const val MAX_FILE_BYTES = 20 * 1024 * 1024

/** A video rides in the message itself (ComposerView.swift's 15 MB). */
private const val MAX_VIDEO_BYTES = 15 * 1024 * 1024

/** Unsent attachments per thread, beside the text ComposerDrafts keeps, so
 *  leaving the chat doesn't drop them. Held while the app runs (eeaf2a20). */
private object KeptAttachments {
    val byThread = mutableMapOf<String, List<ComposerAttachment>>()
    /** Per computer, like the text. */
    fun key(pairingId: String?, threadId: String) = "${pairingId.orEmpty()}/$threadId"
}

private enum class HoldPhase { Recording, Sending }

/**
 * [more]: the chat's own items for the More menu, asked for only when it
 * opens. A list built by the chat was a new one each time the chat redid
 * itself, so the composer redid itself with it, on every flush of a reply
 * and every tap that touched the chat (postmortem/383).
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ComposerView(model: ThreadModel, placeholder: String? = null, more: () -> List<MenuItem> = { emptyList() }) {
    ChatStats.composer += 1
    val app: AppModel = LocalApp.current ?: return
    val lightbox = LocalLightbox.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val focusManager = LocalFocusManager.current
    val softKeyboard = androidx.compose.ui.platform.LocalSoftwareKeyboardController.current
    val windowInfo = androidx.compose.ui.platform.LocalWindowInfo.current

    var text by remember { mutableStateOf("") }
    // TextFieldState backing BasicTextField so Modifier.contentReceiver
    // accepts keyboard/clipboard image paste directly into attachments.
    // Starts empty like `text`; passing `text` here read it on every
    // composition, so each key typed recomposed the whole composer.
    val fieldState = rememberTextFieldState("")
    var lastEmittedText by remember { mutableStateOf("") }
    var attachments by remember { mutableStateOf<List<ComposerAttachment>>(emptyList()) }
    // "+" toggles its menu: a second tap on it closes it (X: @iamforu_).
    val attachMenu = me.yetone.alma.design.rememberMenuToggle()
    var showSendMenu by remember { mutableStateOf(false) }
    var showModelPicker by remember { mutableStateOf(false) }
    // The computer's screen, from the + menu: a tap from the chat instead of
    // the chats list's button or the agents' More menu (Discord: EC).
    var desktop by remember { mutableStateOf<me.yetone.alma.artifacts.ScreenLiveModel?>(null) }
    var showCamera by remember { mutableStateOf(false) }
    var attachError by remember { mutableStateOf<String?>(null) }
    var startingNewChat by remember { mutableStateOf(false) }
    var newChatError by remember { mutableStateOf<String?>(null) }
    val promptOptimizer = remember(model.threadId) { PromptOptimizer() }
    DisposableEffect(promptOptimizer) {
        onDispose { promptOptimizer.cancel(clearUndo = false) }
    }
    var dropTargeted by remember { mutableStateOf(false) }
    var focused by remember { mutableStateOf(false) }
    val focusRequester = remember { FocusRequester() }
    // What was just sent, for an input method that commits its composing
    // words back once the field was cleared (see `primaryAction`).
    var justSent by remember { mutableStateOf<SentEcho?>(null) }
    // Coyote-time guard & stopping patience for the morphing Stop ↔ Send button.
    val stopGuard = remember(model.threadId) { StopSendGuard() }
    var stopGuardTick by remember { mutableStateOf(0) }
    var stopGuardJob by remember { mutableStateOf<Job?>(null) }
    var wasGenerating by remember(model.threadId) { mutableStateOf(model.isGenerating) }
    // Where the field's words are, for a send's flight to leave from.
    val wordsOrigin = remember { me.yetone.alma.design.SendFlightOrigin() }
    // The field in its view's coordinates, for the Paste menu a hold that
    // said nothing brings up (offerPaste).
    val fieldInRoot = remember { arrayOf(androidx.compose.ui.geometry.Rect.Zero) }
    var pasteOffered by remember { mutableStateOf(0) }
    val reduceMotion = me.yetone.alma.design.LocalReduceMotion.current

    // `/` and `@` (see ComposerPickers.kt)
    var trigger by remember { mutableStateOf<ComposerTrigger?>(null) }
    // Start offset of an `@` run the reader closed or completed: it stays
    // closed until a new `@` begins.
    var dismissedAtStart by remember { mutableStateOf<Int?>(null) }
    // Start offset of the `/` whose list the reader closed (Esc, a tap
    // outside, Back): it stays closed until a fresh `/` (ComposerTrigger.open).
    var dismissedSlashStart by remember { mutableStateOf<Int?>(null) }
    var tokens by remember { mutableStateOf<List<ComposerReferenceToken>>(emptyList()) }
    var skills by remember { mutableStateOf<List<SkillInfo>?>(null) }
    var prompts by remember { mutableStateOf<List<PromptInfo>?>(null) }
    var plugins by remember { mutableStateOf<List<PluginCommandInfo>?>(null) }
    var kinds by remember { mutableStateOf<List<ReferenceKindInfo>>(emptyList()) }
    var results by remember { mutableStateOf<List<ReferenceCandidate>>(emptyList()) }
    var searching by remember { mutableStateOf(false) }
    var searchTask by remember { mutableStateOf<Job?>(null) }
    var catalogTask by remember { mutableStateOf<Job?>(null) }
    var kindsTask by remember { mutableStateOf<Job?>(null) }

    // What the body needs of the text: whether it's empty, blank or has
    // words. Read as the text itself, every key typed redid the whole
    // composer (its tools row, menus and field) to come out the same.
    val textEmpty by remember { derivedStateOf { text.isEmpty() } }
    val textBlank by remember { derivedStateOf { text.isBlank() } }
    val textTyped by remember { derivedStateOf { text.trim().isNotEmpty() } }
    val canSend = textTyped || attachments.isNotEmpty()
    val currentModel = app.models.firstOrNull { it.id == (model.ownModel ?: app.selectedModel) }
    val hasVision = currentModel?.vision ?: true
    // Where this thread's unsent text is kept; a new chat has none until its row exists.
    // Words written in a side chat nobody asked anything in yet are kept
    // under what it is beside: each blank one is another draft.
    val draftKey: String? = when {
        model.isSideDraft -> if (model.sideAsksAtOnce) null else model.side?.let { "side:" + it.record.parent }
        model.draftId == null || model.thread != null -> model.threadId
        else -> null
    }
    val sideChatDoor = LocalSideChatDoor.current
    // Why "/side" opened nothing.
    var sideNote by remember { mutableStateOf<String?>(null) }
    // While a reply streams, an empty field offers Stop; typed text turns
    // the button back into Send, which steers the running turn. Talking
    // with Alma herself there is no Stop: you just keep texting, and what
    // you send joins the turn she is on.
    val personalChat = LocalPersonalChat.current
    val showsStop = model.isGenerating && !canSend && !personalChat
    // A conversation (not Alma's own): the field, and under it the tools
    // row, as on the desktop (Discord: Alex): +, More, reasoning effort,
    // the model, then the context ring and a larger send.
    val tools = !personalChat
    val modelId = model.ownModel ?: app.selectedModel
    val effort = model.ownEffort ?: app.reasoningEffort ?: "medium"
    // Alma's own conversation too: its + menu says it beside the model (Discord: ian).
    // Watched, not read here: a streaming reply replaces the message list on
    // every flush, and the list (even its size through derivedStateOf) read
    // in the composer's own body redid the whole composer each time
    // (postmortem/383).
    LaunchedEffect(model, modelId) {
        snapshotFlow { Triple(model.isGenerating, model.threadId, model.messages.size) }
            .distinctUntilChanged()
            .collectLatest { (generating, _, _) ->
                if (!generating && !modelId.isNullOrEmpty()) model.fetchContextUsage(modelId)
            }
    }

    // Hold to talk (HoldToTalk.kt), in Alma's conversation: the resting
    // field is the button; what is said goes as a voice message.
    val dictation = remember { me.yetone.alma.artifacts.Dictation() }
    var hold by remember { mutableStateOf<HoldPhase?>(null) }
    // A hold is a long press on the field, so the field's own long press
    // (Android's text toolbar: Paste, Autofill…) fires under it unless the
    // hold takes its toolbar away (Discord: tangcuyu, "自动填充" popping up
    // while talking). Kept off a moment after letting go, for the toolbar
    // the selection re-shows.
    val lastHeldAt = remember { longArrayOf(0L) }
    if (hold != null) SideEffect { lastHeldAt[0] = android.os.SystemClock.uptimeMillis() }
    val systemToolbar = LocalTextToolbar.current
    val holdToolbar = remember(systemToolbar) {
        HoldAwareTextToolbar(systemToolbar) {
            hold != null || android.os.SystemClock.uptimeMillis() - lastHeldAt[0] < 800
        }
    }
    var holdStartedAt by remember { mutableStateOf(0L) }
    var holdAim by remember { mutableStateOf(HoldToTalk.Aim.None) }
    val holdAimCoyote = remember { HoldToTalk.AimCoyote() }
    val holdTargets = remember { HoldToTalkTargets() }
    // Polish at work on the words said (shown in the panel till it answers).
    var holdPolishing by remember { mutableStateOf(false) }
    var holdSettled by remember { mutableStateOf<String?>(null) }
    var holdNote by remember { mutableStateOf<String?>(null) }
    // The hold is owned by the zone over the resting field (the focused
    // field's long press selects text, never talks).
    var holdByZone by remember { mutableStateOf(true) }
    var holdByFieldMic by remember { mutableStateOf(false) }
    // The field holds words said by hold to talk (its Edit): when they are
    // sent, Alma's reply is read out, as it is when letting go sends them.
    var heldWords by remember { mutableStateOf(false) }
    // Listening for a launcher shortcut (Shortcuts.kt): no finger is on the
    // field, so the pill's ↑ sends what was said, as letting go would.
    var handsFree by remember { mutableStateOf(false) }
    // The microphone button (DictateButton, as in the Agents pane): the pill
    // takes the field's place, and its ✓ puts the words in the field.
    var tapped by remember { mutableStateOf(false) }
    val tapDictating = tapped && hold == null && dictation.state != me.yetone.alma.artifacts.Dictation.State.Idle
    // The field is back once the pill's words are in it: focus it then.
    var refocus by remember { mutableStateOf(0) }
    LaunchedEffect(refocus) { if (refocus > 0) runCatching { focusRequester.requestFocus() } }
    val density = androidx.compose.ui.platform.LocalDensity.current
    val micPermission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (!granted) {
            holdNote = "Allow Alma to use the microphone in Settings."
            handsFree = false
            tapped = false
        } else if ((handsFree || tapped) && hold == null && !dictation.isActive) {
            dictation.start()
        }
    }
    DisposableEffect(Unit) { onDispose { dictation.cancel() } }
    // Speech ready before the field is held.
    LaunchedEffect(Unit) { me.yetone.alma.artifacts.Dictation.prewarm() }
    // Cleared field: what is typed next is typed.
    LaunchedEffect(textBlank) { if (textBlank) heldWords = false }
    // Holding the empty field talks in every conversation, keyboard up or
    // not, as on iOS: only Alma's own had it, so a thread's empty field had
    // no way to talk and its long press brought up Autofill (Discord:
    // tangcuyu). Not with TalkBack or for an edit. A running reply no
    // longer turns it off: a send then steers the reply, so what is said
    // steers it too; turned off, the long press fell to the field and
    // brought up Autofill once a chat had started (Discord: tangcuyu).
    val touchExploring = remember(context) {
        (context.getSystemService(android.content.Context.ACCESSIBILITY_SERVICE) as? android.view.accessibility.AccessibilityManager)
            ?.isTouchExplorationEnabled == true
    }
    val holdAvailable = !touchExploring && model.editing == null && !tapDictating
    // Text on the clipboard: with the keyboard up, holding the empty field
    // is the field's own long press, which offers Paste; holding talked and
    // nothing could be pasted (Discord: fan). Keyboard down, it still talks,
    // and the mic at the field's end dictates either way.
    var clipHasText by remember { mutableStateOf(false) }
    DisposableEffect(context) {
        val clip = context.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as? android.content.ClipboardManager
        clipHasText = clipboardHasText(clip)
        val l = android.content.ClipboardManager.OnPrimaryClipChangedListener { clipHasText = clipboardHasText(clip) }
        clip?.addPrimaryClipChangedListener(l)
        onDispose { clip?.removePrimaryClipChangedListener(l) }
    }
    // A copy made in another app reaches no listener: look again on focus.
    LaunchedEffect(focused) {
        if (focused) clipHasText = clipboardHasText(context.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as? android.content.ClipboardManager)
    }
    val holdOnField = holdAvailable && !(focused && clipHasText)
    // Words typed: the field's long press is the text's, and talking is
    // the mic at the field's end (iOS's micShown).
    val micInField = hold == null && !tapDictating && !handsFree && model.editing == null &&
        !textEmpty
    // The empty field's own mic, at its end: one tap dictates, with no word
    // typed first (Discord: watsonldac). Held, it talks and sends as the
    // field does. Alma's own chat has the big one in Send's place already.
    val fieldMic = tools && if (hold != null) holdByFieldMic else !tapDictating && !handsFree && model.editing == null && textEmpty
    val showOptimize = hold == null && !tapDictating && !handsFree &&
        (promptOptimizer.isOptimizing || !textBlank && app?.settings?.shows(Feature.PromptOptimize) != false)
    val showOptimizeUndo = hold == null && !tapDictating && !handsFree && promptOptimizer.canUndo
    // Over the tools row the last of them stands on the middle of Send, not
    // past it to the right (X: @LockUrLep).
    val trailingInset = if (tools) (ComposerTools.sendSize - 30.dp) / 2 else 0.dp
    val trailingAccessoryDp = listOf(showOptimize, showOptimizeUndo, fieldMic).count { it }
        .let { if (it == 0) 0.dp else 30.dp * it + trailingInset }
    LaunchedEffect(holdNote) {
        if (holdNote != null) {
            delay(3000)
            holdNote = null
        }
    }
    // Hands-free listening ends with the dictation: sent, dropped (×), or
    // failed (said why, briefly).
    LaunchedEffect(dictation.state) {
        if (!handsFree || hold != null) return@LaunchedEffect
        when (val st = dictation.state) {
            is me.yetone.alma.artifacts.Dictation.State.Failed -> {
                handsFree = false
                holdNote = st.message
                dictation.dismissFailure()
            }
            me.yetone.alma.artifacts.Dictation.State.Idle -> handsFree = false
            else -> {}
        }
    }
    // A tapped dictation ends the same way: its words used, dropped, or failed.
    LaunchedEffect(dictation.state) {
        if (!tapped || hold != null) return@LaunchedEffect
        when (val st = dictation.state) {
            is me.yetone.alma.artifacts.Dictation.State.Failed -> {
                tapped = false
                holdNote = st.message
                dictation.dismissFailure()
            }
            me.yetone.alma.artifacts.Dictation.State.Idle -> tapped = false
            else -> {}
        }
    }
    fun startTapDictation() {
        if (hold != null || handsFree || dictation.isActive) return
        holdNote = null
        tapped = true
        if (me.yetone.alma.support.DevFlags.dictationSample) { dictation.startSample("明天早上九点提醒我给妈妈打电话"); return }
        if (me.yetone.alma.artifacts.Dictation.authorized()) dictation.start()
        else micPermission.launch(Manifest.permission.RECORD_AUDIO)
    }

    // MARK: attachments

    // Shrinks and encodes off the main thread: a full-size photo decoded,
    // redrawn and base64'd on it would freeze the composer.
    fun addImage(make: () -> ByteArray?) {
        scope.launch {
            val encoded = withContext(Dispatchers.Default) {
                val jpeg = runCatching { make() }.getOrNull() ?: return@withContext null
                val preview = AttachmentImage.chip(jpeg) ?: return@withContext null
                Triple(jpeg, "data:image/jpeg;base64," + Base64.encodeToString(jpeg, Base64.NO_WRAP), preview)
            }
            if (encoded == null) {
                attachError = "The photo couldn't be read."
                return@launch
            }
            val (jpeg, dataURL, preview) = encoded
            Log.view.debug("attached photo ${jpeg.size} bytes")
            Haptics.selection()
            val n = attachments.size + 1
            attachments = attachments + ComposerAttachment(ComposerAttachment.Kind.Image(preview), dataURL, "image/jpeg", "photo-$n.jpg")
        }
    }

    suspend fun addData(data: ByteArray, filename: String) {
        if (data.size > MAX_FILE_BYTES) {
            attachError = "$filename is larger than 20 MB."
            return
        }
        val mime = AttachmentImage.mimeType(filename)
        if (mime.startsWith("image/") && AttachmentImage.isDecodable(data)) {
            addImage { AttachmentImage.jpeg(data) }
            return
        }
        // 20 MB of base64 is long enough to feel on the main thread.
        val dataURL = withContext(Dispatchers.Default) { "data:$mime;base64," + Base64.encodeToString(data, Base64.NO_WRAP) }
        Haptics.selection()
        attachments = attachments + ComposerAttachment(ComposerAttachment.Kind.File(data.size), dataURL, mime, filename)
    }

    fun addFile(uri: Uri) {
        val name = displayName(context, uri)
        scope.launch {
            val data = withContext(Dispatchers.IO) {
                runCatching { context.contentResolver.openInputStream(uri)?.use { it.readBytes() } }.getOrNull()
            }
            if (data == null) {
                attachError = "$name couldn't be read."
                return@launch
            }
            addData(data, name)
        }
    }

    // A video rides in the message itself, so it goes small: 540p, and
    // lower still when that is too big for the trip to the computer.
    fun addVideo(uri: Uri) {
        scope.launch {
            try {
                for (preset in listOf(VideoExport.Preset.P960x540, VideoExport.Preset.MediumQuality)) {
                    val video = VideoExport.mp4(context, uri, preset)
                    try {
                        if (video.bytes > MAX_VIDEO_BYTES) continue
                        val data = withContext(Dispatchers.IO) { video.file.readBytes() }
                        addData(data, video.name)
                        return@launch
                    } finally { withContext(kotlinx.coroutines.NonCancellable + Dispatchers.IO) { video.discard() } }
                }
                attachError = "This video is too long to send. Try a shorter clip."
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Throwable) {
                attachError = e.localizedMessage ?: "The video couldn't be read."
            }
        }
    }

    fun addImageUri(uri: Uri) {
        addImage {
            val data = context.contentResolver.openInputStream(uri)?.use { it.readBytes() } ?: return@addImage null
            AttachmentImage.jpeg(data)
        }
    }

    fun addMediaUri(uri: Uri) {
        val type = context.contentResolver.getType(uri) ?: ""
        if (type.startsWith("video/")) addVideo(uri) else addImageUri(uri)
    }

    // The edit menu offers no Paste for an image alone, so the + menu does.
    fun clipboardImages(): List<Uri> {
        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return emptyList()
        val desc = cm.primaryClipDescription ?: return emptyList()
        if (!desc.hasMimeType("image/*")) return emptyList()
        val clip = cm.primaryClip ?: return emptyList()
        return (0 until clip.itemCount).mapNotNull { clip.getItemAt(it).uri }
    }

    fun pasteImages() {
        for (uri in clipboardImages()) addImageUri(uri)
    }

    val currentOnPasteImageBytes by rememberUpdatedState<(List<ByteArray>) -> Unit> { images ->
        if (!hasVision) {
            attachError = "This model can't read images."
            return@rememberUpdatedState
        }
        for (bytes in images) addImage { AttachmentImage.jpeg(bytes) }
    }
    val imageReceiver = remember(context) {
        ClipboardImagePaste.receiveContentListener(context) { images ->
            currentOnPasteImageBytes(images)
        }
    }

    // Watched, not read in the body (see textEmpty).
    LaunchedEffect(fieldState) {
        snapshotFlow { text }.collect { t ->
            if (t != lastEmittedText && fieldState.text.toString() != t) {
                lastEmittedText = t
                fieldState.setTextAndPlaceCursorAtEnd(t)
            }
        }
    }
    LaunchedEffect(fieldState) {
        snapshotFlow { fieldState.text.toString() }.collect { new ->
            if (new == lastEmittedText && new == text) return@collect
            when (justSent?.judge(new, android.os.SystemClock.uptimeMillis())) {
                SentEcho.Verdict.Drop -> {
                    justSent = null
                    lastEmittedText = ""
                    text = ""
                    if (fieldState.text.isNotEmpty()) fieldState.setTextAndPlaceCursorAtEnd("")
                }
                SentEcho.Verdict.Disarm -> {
                    justSent = null
                    lastEmittedText = new
                    text = new
                }
                else -> {
                    lastEmittedText = new
                    text = new
                }
            }
        }
    }

    // A file the user copied (a PDF or Word document from another app's
    // Copy): the edit menu offers no Paste for it either. Only the
    // document's own content URI is read, not the text (its name) some
    // apps put next to it.
    fun clipboardFiles(): List<Uri> {
        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return emptyList()
        val desc = cm.primaryClipDescription ?: return emptyList()
        val described = (0 until desc.mimeTypeCount).map { desc.getMimeType(it) }
        if (described.none(::isPastedFileType)) return emptyList()
        val clip = cm.primaryClip ?: return emptyList()
        return (0 until clip.itemCount).mapNotNull { clip.getItemAt(it).uri }.filter { uri ->
            val type = runCatching { context.contentResolver.getType(uri) }.getOrNull()
            if (type != null) isPastedFileType(type) else uri.scheme == "content"
        }.take(8)
    }

    fun pasteFiles() {
        val files = clipboardFiles()
        for (uri in files) addFile(uri)
        if (files.isEmpty()) attachError = "The copied file couldn't be read."
    }

    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia(4)) { uris ->
        for (uri in uris) addMediaUri(uri)
    }
    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        for (uri in uris) addFile(uri)
    }

    fun remove(a: ComposerAttachment) {
        Haptics.selection()
        attachments = attachments.filter { it.id != a.id }
    }

    // A different draft can have an unrelated trigger at the same offset.
    fun replaceDraft(new: String) {
        dismissedAtStart = null
        dismissedSlashStart = null
        trigger = null
        text = new
    }

    // Put the thread's unsent text and attachments back into the field.
    fun restoreDraft() {
        val key = draftKey ?: return
        if (attachments.isEmpty()) KeptAttachments.byThread[KeptAttachments.key(model.pairingId, key)]?.let { attachments = it }
        val saved = ComposerDrafts.load(model.pairingId, key) ?: return
        val (plain, refs) = ComposerReferences.unmaterialize(saved)
        justSent = null
        tokens = refs
        replaceDraft(plain)
    }

    fun cancelEdit() {
        Haptics.selection()
        model.cancelEdit()
        text = ""
        tokens = emptyList()
        restoreDraft()
        focused = false
        focusManager.clearFocus()
    }

    fun cancelReply() {
        Haptics.selection()
        model.cancelReply()
    }

    LaunchedEffect(model.isGenerating) {
        val now = model.isGenerating
        stopGuard.generationChanged(wasGenerating, now)
        wasGenerating = now
        stopGuardTick += 1
        stopGuardJob?.cancel()
        stopGuard.remainingGuardMs(now)?.let { rem ->
            stopGuardJob = scope.launch {
                delay(rem + 20L)
                stopGuardTick += 1
            }
        }
    }

    // What was typed after /new goes along to the new chat's field. It
    // leaves this one only once the new chat is there.
    fun startNewChat(bot: BotProfile, draft: String) {
        if (startingNewChat) return
        startingNewChat = true
        Haptics.impact(Haptics.Impact.Light)
        app.scope.launch {
            try {
                val tid = BotNewChat.start(app, bot, draft)
                text = ""
                tokens = emptyList()
                if (draftKey != null) {
                    ComposerDrafts.save(model.pairingId, draftKey, "")
                    ComposerDrafts.flush()
                }
                // Alma's own page follows her new conversation by itself.
                if (!(bot.isDefault && personalChat)) app.open(tid)
            } catch (e: Exception) {
                newChatError = e.message ?: "Request failed"
            } finally {
                startingNewChat = false
            }
        }
    }

    // "/side" and "/btw": what follows is asked beside this chat, which hears
    // nothing of it, along with the passage quoted here.
    fun startSideChat(question: String) {
        val door = sideChatDoor
        if (model.side != null || door == null) {
            sideNote = "Side chats cannot start side chats."
            return
        }
        if (model.thread == null || model.messages.isEmpty()) {
            sideNote = "Side chats start after the first message."
            return
        }
        val typed = text.trim()
        justSent = SentEcho(typed, android.os.SystemClock.uptimeMillis())
        if (typed.isNotEmpty()) ComposerHistory.alma.add(model.threadId, typed)
        promptOptimizer.cancel(clearUndo = true)
        text = ""
        tokens = emptyList()
        if (draftKey != null) {
            ComposerDrafts.save(model.pairingId, draftKey, "")
            ComposerDrafts.flush()
        }
        door.open(model.takeReply(), question)
    }

    fun primaryAction(voice: VoiceSend? = null, spoken: Boolean = false, byKey: Boolean = false) {
        if (model.isGenerating && !(text.trim().isNotEmpty() || attachments.isNotEmpty())) {
            if (!stopGuard.beginStop(model.isGenerating)) return
            stopGuardTick += 1
            Haptics.impact(Haptics.Impact.Rigid)
            stopGuardJob?.cancel()
            stopGuardJob = scope.launch {
                delay(StopSendGuard.STOP_PATIENCE_MS + 50L)
                stopGuardTick += 1
            }
            scope.launch { model.stop() }
            return
        }
        if (!byKey && !spoken && stopGuard.isTapGuarded(model.isGenerating)) return
        if (!(text.trim().isNotEmpty() || attachments.isNotEmpty())) return
        val t = ComposerReferences.materialize(text.trim(), tokens)
        if (voice == null && model.editing == null && attachments.isEmpty()) {
            val rest = BotNewChat.command(t)
            val bot = if (rest != null) app.bots.dmBot(model.threadId) else null
            if (rest != null && bot != null) return startNewChat(bot, rest)
            val question = if (sideChatDoor != null || model.side != null) SideChat.command(t) else null
            if (question != null) return startSideChat(question)
        }
        val files = attachments.map { FileAttachment(it.mediaType, it.dataURL, it.filename) }
        val wasEditing = model.editing != null
        // Typed words fly to their bubble; the send claims the flight for
        // its row. Read before the field and its tokens clear.
        if (!wasEditing && voice == null && files.isEmpty() && tokens.isEmpty() && !reduceMotion && sendFlies(t)) {
            model.flight.start(t, wordsOrigin)
        }
        // A voice input method (Doubao) can still hold its words as
        // composing text; clearing the field alone let it commit them back
        // once the message had gone.
        justSent = SentEcho(text.trim(), android.os.SystemClock.uptimeMillis())
        promptOptimizer.cancel(clearUndo = true)
        text = ""
        tokens = emptyList()
        attachments = emptyList()
        // Sending an edit leaves the unsent draft where it was. Anything
        // else is the draft going out: it leaves the disk here, not only in
        // the LaunchedEffect on `text`, so a composer rebuilt before that
        // runs can never restore words that were sent.
        if (wasEditing) {
            restoreDraft()
        } else if (draftKey != null) {
            ComposerDrafts.save(model.pairingId, draftKey, "")
            ComposerDrafts.flush()
            KeptAttachments.byThread.remove(KeptAttachments.key(model.pairingId, draftKey))
        }
        Haptics.impact(Haptics.Impact.Light)
        ComposerHistory.alma.add(model.threadId, justSent?.text.orEmpty()) // a swipe up brings it back (as typed, @labels and all)
        val reply = model.takeReply()
        // Settings → Voice → Read Alma's replies aloud: the reply to a
        // message sent here, said or typed, in any chat, is read out when
        // the turn ends, as on desktop (Discord: tangcuyu).
        VoiceOut.expectReply(model.threadId, model.messages)
        heldWords = false
        app.scope.launch { model.send(t, files, replyTo = reply, voice = voice) }
    }

    /** A quick phrase picked off Send's hold fills the field, and Send sends
     *  it (X: @iamforu_). With Quick Phrases → Send Right Away on it goes out
     *  as if typed and sent (into a running reply, it steers it). */
    fun sendPhrase(phrase: String) {
        if (text.trim().isNotEmpty() || attachments.isNotEmpty() || model.editing != null) return
        text = phrase
        tokens = emptyList()
        if (!QuickPhrases.sends) { refocus += 1; return }
        primaryAction()
    }

    /** Long press on Send while a reply runs: the message waits for the
     *  reply to end, then goes out as a turn of its own (iOS's queueDraft). */
    fun queueDraft() {
        if (!(text.trim().isNotEmpty() || attachments.isNotEmpty())) return
        val t = ComposerReferences.materialize(text.trim(), tokens)
        val files = attachments.map { FileAttachment(it.mediaType, it.dataURL, it.filename) }
        justSent = SentEcho(text.trim(), android.os.SystemClock.uptimeMillis())
        ComposerHistory.alma.add(model.threadId, text.trim())
        promptOptimizer.cancel(clearUndo = true)
        text = ""
        tokens = emptyList()
        attachments = emptyList()
        if (draftKey != null) {
            ComposerDrafts.save(model.pairingId, draftKey, "")
            ComposerDrafts.flush()
            KeptAttachments.byThread.remove(KeptAttachments.key(model.pairingId, draftKey))
        }
        Haptics.impact(Haptics.Impact.Light)
        model.enqueue(t, files)
    }

    // MARK: hold to talk

    fun beginHold(byZone: Boolean): Boolean {
        if (hold != null || dictation.isActive) return false
        if (!me.yetone.alma.artifacts.Dictation.authorized()) {
            // Asked once; the next hold talks.
            micPermission.launch(Manifest.permission.RECORD_AUDIO)
            return false
        }
        Haptics.impact(Haptics.Impact.Medium)
        // As in WeChat, the keyboard goes away for the recording.
        focusManager.clearFocus()
        holdNote = null
        holdAim = HoldToTalk.Aim.None
        holdAimCoyote.reset()
        holdPolishing = false
        holdSettled = null
        holdStartedAt = android.os.SystemClock.uptimeMillis()
        holdByZone = byZone
        holdByFieldMic = false
        hold = HoldPhase.Recording
        dictation.start(record = true)
        return true
    }

    fun aimHold(finger: androidx.compose.ui.geometry.Offset, dy: Float) {
        if (hold != HoldPhase.Recording) return
        val aim = with(density) {
            HoldToTalk.aim(
                finger, dy, HoldToTalk.CANCEL_DISTANCE_DP.dp.toPx(), holdTargets.cancel, holdTargets.edit, 8.dp.toPx(),
                polishButton = holdTargets.polish, arc = holdTargets.arc,
            )
        }
        holdAimCoyote.record(aim)
        if (aim == holdAim) return
        holdAim = aim
        if (aim.onButton) Haptics.impact(Haptics.Impact.Rigid) else Haptics.selection()
    }

    /** The words heard, put after what was typed. Said again just after
     *  sending the same, they are new words, not the keyboard putting the
     *  sent message back: the echo guard stands down. */
    fun withHeard(words: String): String {
        justSent = null
        val typed = text.trim()
        return if (typed.isEmpty()) words else text + (if (text.last().isWhitespace()) "" else " ") + words
    }

    // MARK: shortcuts (app/Shortcuts.kt)

    /** Said rather than typed: sent at once, and her reply read out. With
     *  the Mac out of reach it waits in the outbox; the reader is told
     *  why nothing comes back yet. */
    fun sendSpoken(words: String) {
        if (!app.status.isOnline) holdNote = me.yetone.alma.app.ShortcutWords.offline
        text = withHeard(words)
        primaryAction(spoken = true)
    }

    /** As if the field were being held, with nothing to hold: the pill
     *  listens, its ↑ sends, its × drops it. */
    suspend fun listenForShortcut(lifecycle: androidx.lifecycle.Lifecycle) {
        if (hold != null || dictation.isActive) return
        focusManager.clearFocus()
        holdNote = null
        if (app.status is me.yetone.alma.app.ConnectionStatus.Offline) {
            // Words can be taken down without the Mac; say where they go.
            holdNote = me.yetone.alma.app.ShortcutWords.offline
            app.resume()
        }
        handsFree = true
        Haptics.impact(Haptics.Impact.Medium)
        // A cold launch shows this page before the activity is resumed, and
        // the microphone hears only silence for an app in the background.
        kotlinx.coroutines.withTimeoutOrNull(3000) {
            lifecycle.currentStateFlow.first { it.isAtLeast(androidx.lifecycle.Lifecycle.State.RESUMED) }
        }
        if (!handsFree || hold != null) return
        if (!me.yetone.alma.artifacts.Dictation.authorized()) {
            micPermission.launch(Manifest.permission.RECORD_AUDIO)
            return
        }
        dictation.start()
    }

    // A shortcut or widget may arrive before this composer exists (a cold
    // launch), and waits till then. PersonalChat / VoiceChat belong to Alma's
    // own conversation; NewChat focuses the newly opened draft composer.
    val shortcutLifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(app.writeIn, model.threadId) {
        val asked = app.writeIn?.takeIf { it.threadId == model.threadId } ?: return@LaunchedEffect
        // The shade is still closing over the page: a keyboard asked for
        // before the window has the focus doesn't come.
        if (!asked.expired) kotlinx.coroutines.withTimeoutOrNull(3000) {
            snapshotFlow { windowInfo.isWindowFocused }.first { it }
        }
        if (app.writeIn === asked) app.writeIn = null
        if (asked.expired) return@LaunchedEffect
        runCatching { focusRequester.requestFocus() }
        softKeyboard?.show()
    }
    LaunchedEffect(app.composerIntent, personalChat, model.draftId) {
        val intent = app.composerIntent ?: return@LaunchedEffect
        if (intent.expired) {
            app.composerIntent = null
            return@LaunchedEffect
        }
        val match = when (intent.action) {
            me.yetone.alma.app.PendingShortcut.Action.VoiceChat,
            me.yetone.alma.app.PendingShortcut.Action.PersonalChat -> personalChat
            me.yetone.alma.app.PendingShortcut.Action.NewChat -> !personalChat && model.draftId != null
            me.yetone.alma.app.PendingShortcut.Action.Agents -> false
        }
        if (!match) return@LaunchedEffect
        app.composerIntent = null
        when (intent.action) {
            me.yetone.alma.app.PendingShortcut.Action.VoiceChat -> listenForShortcut(shortcutLifecycle)
            me.yetone.alma.app.PendingShortcut.Action.NewChat,
            me.yetone.alma.app.PendingShortcut.Action.PersonalChat -> {
                kotlinx.coroutines.withTimeoutOrNull(3000) {
                    shortcutLifecycle.currentStateFlow.first { it.isAtLeast(androidx.lifecycle.Lifecycle.State.RESUMED) }
                }
                runCatching { focusRequester.requestFocus() }
            }
            me.yetone.alma.app.PendingShortcut.Action.Agents -> Unit
        }
    }

    // What another app shared, placed in this chat (ShareTarget.kt): the
    // words after the chat's own draft, images and files as attachments,
    // for the reader to add a word and send.
    LaunchedEffect(app.shareDraft, model.threadId) {
        val share = app.shareDraft ?: return@LaunchedEffect
        if (share.threadId != model.threadId || model.editing != null) return@LaunchedEffect
        app.shareDraft = null
        if (text.isEmpty() && attachments.isEmpty()) restoreDraft()
        if (share.text.isNotEmpty()) text = if (text.isEmpty()) share.text else text + "\n" + share.text
        for (uri in share.uris) {
            val type = runCatching { context.contentResolver.getType(uri) }.getOrNull().orEmpty()
            when {
                type.startsWith("image/") && type != "image/svg+xml" -> addImageUri(uri)
                type.startsWith("video/") -> addVideo(uri)
                else -> addFile(uri)
            }
        }
        runCatching { focusRequester.requestFocus() }
    }

    /** The words as the panel's Polish left them (null: it couldn't; the
     *  words as said) go into the field to look over, as Edit puts them. */
    fun placePolished(polished: String?) {
        if (hold != HoldPhase.Sending || !holdPolishing) return
        val words = holdSettled ?: return
        holdPolishing = false
        holdSettled = null
        hold = null
        text = withHeard(polished ?: words)
        heldWords = true
        runCatching { focusRequester.requestFocus() }
        if (polished == null) {
            Haptics.notify(Haptics.Notify.Warning)
            holdNote = HoldToTalk.Words.polishFailed
        }
    }

    /** A hold that failed, at the start or after the release: the panel goes
     *  and the reason stands above the field for a moment. */
    fun sayWhyFailed(): Boolean {
        val failed = dictation.state as? me.yetone.alma.artifacts.Dictation.State.Failed ?: return false
        hold = null
        holdNote = failed.message
        dictation.dismissFailure()
        Haptics.notify(Haptics.Notify.Error)
        return true
    }

    /** Let go on Polish: the computer's model cleans the words up
     *  (POST /api/dictation/polish), the panel saying so; a tap on it, 20s
     *  or a Mac without it puts the words in as said. */
    fun polishHold() {
        Haptics.selection()
        hold = HoldPhase.Sending
        scope.launch {
            val words = dictation.finish()
            dictation.takeRecording()?.file?.delete()
            if (hold != HoldPhase.Sending || sayWhyFailed()) return@launch
            if (words.isEmpty()) { hold = null; return@launch }
            holdSettled = words
            holdPolishing = true
            val api = app.api
            val polished = if (api == null) null else kotlinx.coroutines.withTimeoutOrNull(20_000) {
                runCatching { api.polishDictation(words) }.getOrNull()
            }
            placePolished(polished?.trim()?.takeIf { it.isNotEmpty() })
        }
    }

    // A hold let go with nothing said, text on the clipboard: the field's
    // own long press was meant, so its Paste comes up over the field.
    // Holding the empty field only ever talked, and with the keyboard down
    // nothing could be pasted there (Discord: Blues).
    fun offerPaste() {
        if (text.isNotEmpty() || fieldInRoot[0].isEmpty) return
        val clip = context.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as? android.content.ClipboardManager
        if (!clipboardHasText(clip)) return
        systemToolbar.showMenu(fieldInRoot[0], null, {
            val pasted = runCatching { clip?.primaryClip?.getItemAt(0)?.coerceToText(context)?.toString() }.getOrNull()
            if (!pasted.isNullOrEmpty()) {
                text = pasted
                refocus += 1
            }
        }, null, null)
        pasteOffered += 1
    }
    // Not taken, it goes by itself: the field has no selection to drop it.
    LaunchedEffect(pasteOffered) {
        if (pasteOffered == 0) return@LaunchedEffect
        kotlinx.coroutines.delay(4_000)
        if (hold == null) systemToolbar.hide()
    }

    fun endHold() {
        if (hold != HoldPhase.Recording) return
        val finalAim = holdAimCoyote.resolve(holdAim)
        holdAimCoyote.reset()
        val heldMs = android.os.SystemClock.uptimeMillis() - holdStartedAt
        val outcome = HoldToTalk.outcome(finalAim, heldMs)
        holdAim = HoldToTalk.Aim.None
        // Couldn't listen (no model, no recognizer): say why, briefly.
        if (sayWhyFailed()) return
        when (outcome) {
            HoldToTalk.Outcome.Send, HoldToTalk.Outcome.Tap -> {
                hold = HoldPhase.Sending
                scope.launch {
                    val words = dictation.finish()
                    val rec = dictation.takeRecording()
                    if (hold != HoldPhase.Sending) { rec?.file?.delete(); return@launch }
                    if (sayWhyFailed()) { rec?.file?.delete(); return@launch }
                    hold = null
                    // Nothing heard, nothing sent; a short one may have
                    // been after Paste.
                    if (words.isEmpty()) {
                        rec?.file?.delete()
                        if (heldMs < HoldToTalk.PASTE_HOLD_MS) offerPaste()
                        return@launch
                    }
                    // A voice message is the words alone; said after typed
                    // words or with attachments, it all goes as text.
                    val voiceOnly = text.isBlank() && attachments.isEmpty()
                    val voice = if (voiceOnly && rec != null) VoiceSend(rec.file.absolutePath, rec.durationMs, rec.waveform) else null
                    if (voice == null) rec?.file?.delete()
                    text = withHeard(words)
                    primaryAction(voice, spoken = true)
                }
            }
            HoldToTalk.Outcome.Edit -> {
                Haptics.selection()
                hold = HoldPhase.Sending
                scope.launch {
                    val words = dictation.finish()
                    dictation.takeRecording()?.file?.delete()
                    if (hold != HoldPhase.Sending || sayWhyFailed()) return@launch
                    hold = null
                    if (words.isEmpty()) return@launch
                    text = withHeard(words)
                    heldWords = true
                    runCatching { focusRequester.requestFocus() }
                }
            }
            HoldToTalk.Outcome.Polish -> polishHold()
            HoldToTalk.Outcome.Cancel -> {
                Haptics.selection()
                dictation.cancel()
                hold = null
            }
            // A slip: nothing is said (Paste, if that was what was meant).
            HoldToTalk.Outcome.TooShort -> {
                dictation.cancel()
                hold = null
                offerPaste()
            }
        }
    }

    fun interruptHold() {
        if (hold != HoldPhase.Recording) return
        holdAim = HoldToTalk.Aim.None
        holdAimCoyote.reset()
        dictation.cancel()
        hold = null
    }

    // MARK: `/` and `@`

    fun loadCatalog() {
        if (!(skills == null || prompts == null || plugins == null) || catalogTask != null) return
        val api = app.api ?: return
        val path = app.workspaces.firstOrNull { it.id == model.workspaceId }?.path
        catalogTask = scope.launch {
            val s = async { runCatching { api.skills(path) }.getOrNull() }
            val p = async { runCatching { api.prompts() }.getOrNull() }
            val c = async { runCatching { api.pluginCommands() }.getOrNull() }
            skills = s.await()?.filter { it.enabled } ?: emptyList()
            prompts = p.await() ?: emptyList()
            plugins = c.await() ?: emptyList()
            catalogTask = null
        }
    }

    fun loadKinds() {
        if (kinds.isNotEmpty() || kindsTask?.isActive == true) return
        val api = app.api ?: return
        kindsTask = scope.launch { kinds = runCatching { api.referenceKinds() }.getOrNull() ?: emptyList() }
    }

    fun search(query: String) {
        searchTask?.cancel()
        val api = app.api ?: return
        val rs = ReferenceScope(query, kinds)
        val threadId = if (model.draftId == null || model.thread != null) model.threadId else null
        val workspaceId = model.workspaceId
        searching = true
        searchTask = scope.launch {
            // The desktop picker's debounce; a keystroke burst is one request.
            delay(120)
            if (!isActive) return@launch
            val limit = if (rs.kind != null) 40 else if (rs.text.isEmpty()) 4 else 6
            val found = runCatching {
                api.searchReferences(rs.text, rs.kind?.let { listOf(it.kind) } ?: emptyList(), threadId, workspaceId, limit)
            }.getOrNull() ?: emptyList()
            if (!isActive) return@launch
            results = found
            searching = false
        }
    }

    fun textChanged(new: String) {
        // A pasted reference (`@[label](alma://…)`, e.g. from Copy Reference)
        // becomes an @ chip like a picked one.
        if (new.contains("](alma://")) {
            val (plain, refs) = ComposerReferences.unmaterialize(new)
            val merged = tokens.toMutableList()
            for (r in refs) if (r !in merged) merged.add(r)
            tokens = merged
            text = plain
            return
        }
        tokens = ComposerReferences.prune(tokens, new)
        // Only what is before the caret: a blank being filled in has the rest
        // of its prompt after it. A selected blank is no place to look, and
        // text the field doesn't hold yet ends with the caret.
        val caret = fieldState.selection
        val head = when {
            fieldState.text.toString() != new -> new
            !caret.collapsed -> ""
            else -> new.substring(0, caret.end)
        }
        val (opened, closedSlash) = ComposerTrigger.open(head, dismissedSlashStart)
        dismissedSlashStart = closedSlash
        val (next, closedAt) = ComposerTrigger.openAt(opened, dismissedAtStart, tokens.map { it.label })
        dismissedAtStart = closedAt
        if (next != trigger) trigger = next
        when (next) {
            is ComposerTrigger.Slash -> loadCatalog()
            is ComposerTrigger.At -> {
                loadKinds()
                search(next.query)
            }
            null -> {
                searchTask?.cancel()
                searching = false
                if (results.isNotEmpty()) results = emptyList()
            }
        }
    }

    // Esc, a tap outside or Back: the open list goes, and stays gone while
    // the same `/` or `@` is typed after.
    fun closeTrigger() {
        when (val t = trigger) {
            is ComposerTrigger.Slash -> dismissedSlashStart = t.start
            is ComposerTrigger.At -> dismissedAtStart = t.start
            null -> return
        }
        trigger = null
        searchTask?.cancel()
        searching = false
    }

    // Text and selection as one edit: the collector that brings `text` to the
    // field puts the caret at the end, and does nothing when the field holds
    // the text already.
    fun fill(new: String, selected: TextRange) {
        text = new
        lastEmittedText = new
        fieldState.edit {
            replace(0, length, new)
            selection = selected
        }
    }

    // A pick with text behind it: the caret goes between the two.
    fun putBefore(tail: String, head: String) {
        if (tail.isEmpty()) text = head else fill(ComposerTrigger.join(head, tail), TextRange(head.length))
    }

    // Replace the run the trigger covers (from its `/` or `@` to the caret).
    fun replaceRun(replacement: String) {
        val (head, tail) = (trigger ?: return).around(text)
        putBefore(tail, head + replacement)
    }

    fun pickSkill(skill: SkillInfo) {
        Haptics.selection()
        val (base, tail) = trigger?.around(text) ?: (text to "")
        val (head, rest) = ComposerSkills.toggle(skill, base, tail)
        putBefore(rest, head)
        app.scope.launch { model.toggleSkill(skill.id) }
    }

    // A saved prompt is sent as the message. One with a {{blank}} stays in
    // the field, its first blank selected to type over, as on the desktop
    // (Discord: IceCodeNew). So does one picked inside a draft: what follows
    // the caret may have blanks of its own.
    fun pickPrompt(prompt: PromptInfo) {
        // The list closes with the pick; a second tap while it slides away
        // would send the draft with its blank unfilled.
        val run = trigger ?: return
        Haptics.selection()
        val picked = PickedPrompt(prompt, text, run)
        tokens = tokens + picked.references.filter { it !in tokens }
        trigger = picked.run
        closeTrigger()
        val blank = picked.blank
        if (blank == null) {
            text = picked.text
            primaryAction()
            return
        }
        fill(blank.text, blank.range)
        runCatching { focusRequester.requestFocus() }
        softKeyboard?.show()
    }

    // A plugin's command runs on the computer; what is typed stays, as on the desktop.
    fun pickPlugin(command: PluginCommandInfo) {
        Haptics.impact(Haptics.Impact.Light)
        replaceRun("")
        text = text.trim(' ', '\t')
        trigger = null
        app.scope.launch { model.runPluginCommand(command) }
    }

    fun runCompact() {
        Haptics.impact(Haptics.Impact.Light)
        replaceRun("")
        text = text.trim(' ', '\t')
        trigger = null
        app.scope.launch { model.compact() }
    }

    fun runNew() {
        val bot = app.bots.dmBot(model.threadId) ?: return
        replaceRun("")
        trigger = null
        startNewChat(bot, ComposerReferences.materialize(text.trim(), tokens))
    }

    fun runSide() {
        replaceRun("")
        trigger = null
        startSideChat(ComposerReferences.materialize(text.trim(), tokens))
    }

    fun pickKind(kind: ReferenceKindInfo) {
        Haptics.selection()
        replaceRun("@${kind.kind}:")
    }

    fun clearKind() {
        Haptics.selection()
        replaceRun("@")
    }

    fun pickReference(c: ReferenceCandidate) {
        Haptics.selection()
        val t = trigger ?: return
        val label = ComposerReferences.allocateLabel(c.title, c.uri, tokens)
        if (tokens.none { it.uri == c.uri && it.label == label }) {
            tokens = tokens + ComposerReferenceToken(label, c.uri, c.kind)
        }
        dismissedAtStart = t.start
        replaceRun("@$label ")
    }

    // Photos dragged in from another app (split screen, desktop mode)
    // attach like picked ones. Images are read as images first so a
    // photo drag never arrives as an opaque file.
    fun accept(event: DragAndDropEvent): Boolean {
        val drag = event.toAndroidDragEvent()
        val clip = drag.clipData ?: return false
        context.findActivity()?.requestDragAndDropPermissions(drag)
        var accepted = false
        for (i in 0 until min(clip.itemCount, 8)) {
            val uri = clip.getItemAt(i).uri ?: continue
            val type = context.contentResolver.getType(uri) ?: clip.description.getMimeType(0) ?: ""
            if (type.startsWith("image/")) {
                if (!hasVision) {
                    attachError = "This model can't read images."
                    continue
                }
                accepted = true
                addImageUri(uri)
            } else {
                accepted = true
                addFile(uri)
            }
        }
        return accepted
    }

    // A lambda, not `::accept`: two references to a local function are equal
    // whatever each captured, so the state would keep the first one (and its
    // model's `hasVision`) for good.
    val acceptLatest = rememberUpdatedState<(DragAndDropEvent) -> Boolean> { accept(it) }
    val dropTarget = remember {
        object : DragAndDropTarget {
            override fun onEntered(event: DragAndDropEvent) { dropTargeted = true }
            override fun onExited(event: DragAndDropEvent) { dropTargeted = false }
            override fun onEnded(event: DragAndDropEvent) { dropTargeted = false }
            override fun onDrop(event: DragAndDropEvent): Boolean {
                dropTargeted = false
                return acceptLatest.value(event)
            }
        }
    }

    // MARK: effects

    // The keyboard put away keeps the `/` or `@` list open (Discord:
    // TheSiren): putting it away is how to make room for a long list, and
    // the field keeps its focus. Back with the keyboard already down closes
    // the list before it leaves the page.
    BackHandler(enabled = trigger != null) { closeTrigger() }

    // The text this composer opened with, as LaunchedEffect(text)'s first
    // run took it: a draft restored after that still counts as typed.
    var lastSeenText by remember { mutableStateOf<String?>(androidx.compose.runtime.snapshots.Snapshot.withoutReadObservation { text }) }
    val onTyped by rememberUpdatedState { t: String ->
        textChanged(t)
        promptOptimizer.syncDraft(t)
        // Text being edited is the old message, not the draft.
        if (model.editing == null && draftKey != null) ComposerDrafts.save(model.pairingId, draftKey, ComposerReferences.materialize(t, tokens))
    }
    // Watched, not read in the body (see textEmpty).
    LaunchedEffect(Unit) {
        snapshotFlow { text }.collect { t ->
            val previous = lastSeenText
            lastSeenText = t
            if (previous == null || previous == t) return@collect
            onTyped(t)
        }
    }
    LaunchedEffect(attachments.map { it.id }) {
        val key = draftKey ?: return@LaunchedEffect
        if (model.editing != null) return@LaunchedEffect
        val kept = KeptAttachments.key(model.pairingId, key)
        if (attachments.isEmpty()) KeptAttachments.byThread.remove(kept) else KeptAttachments.byThread[kept] = attachments
    }
    androidx.compose.runtime.DisposableEffect(model.pairingId, draftKey) {
        onDispose { ComposerDrafts.flush() }
    }
    LaunchedEffect(Unit) {
        if (text.isEmpty() && attachments.isEmpty() && model.editing == null) restoreDraft()
        // Headless runs (iOS parity): ALMA_DEV_COMPOSER_TEXT types a draft, never sent.
        me.yetone.alma.support.DevFlags.env("ALMA_DEV_COMPOSER_TEXT")?.let { text = it }
    }
    // Headless runs (iOS parity): ALMA_DEV_ATTACH / ALMA_DEV_DROP hand the
    // composer files on launch, as a pick or a drag would.
    LaunchedEffect(Unit) {
        for (f in me.yetone.alma.support.DevFlags.attachFiles) {
            if (attachments.isNotEmpty() && attachments.any { it.filename == f.name }) continue
            val bytes = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { runCatching { f.readBytes() }.getOrNull() }
            if (bytes == null) attachError = "${f.name} couldn't be read." else addData(bytes, f.name)
        }
        if (attachments.isEmpty()) for (f in me.yetone.alma.support.DevFlags.dropFiles) {
            val bytes = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { runCatching { f.readBytes() }.getOrNull() } ?: continue
            addData(bytes, f.name)
        }
    }
    var lastEditing by remember { mutableStateOf(model.editing) }
    LaunchedEffect(model.editing) {
        val editing = model.editing
        if (editing == lastEditing) return@LaunchedEffect
        lastEditing = editing
        // Entering edit mode moves the message into the field.
        if (editing != null) {
            val (plain, refs) = ComposerReferences.unmaterialize(editing.text)
            // The words put here on purpose are not a keyboard's echo.
            justSent = null
            tokens = refs
            replaceDraft(plain)
            runCatching { focusRequester.requestFocus() }
        }
    }

    // An unsent message's Edit: its words (and files) back in the field.
    var lastRefill by remember { mutableStateOf(model.refill) }
    LaunchedEffect(model.refill) {
        val refill = model.refill ?: return@LaunchedEffect
        if (refill == lastRefill) return@LaunchedEffect
        lastRefill = refill
        val (plain, refs) = ComposerReferences.unmaterialize(refill.text)
        justSent = null
        if (text.isBlank()) {
            tokens = refs
            replaceDraft(plain)
        } else {
            tokens = tokens + refs
            replaceDraft(plain + "\n" + text)
        }
        // The files are back with the words; a photo's chip is drawn from its
        // data off the main thread and lands in the chip already there.
        val back = refill.files.map { f ->
            val kind = if (f.mediaType.startsWith("image/")) ComposerAttachment.Kind.Image(null)
            else ComposerAttachment.Kind.File(AttachmentImage.bytesIn(f.dataURL))
            ComposerAttachment(kind, f.dataURL, f.mediaType, f.filename)
        }
        attachments = back + attachments
        // Its own job: the next refill must not leave these chips empty.
        scope.launch {
            for (a in back) {
                val kind = a.kind as? ComposerAttachment.Kind.Image ?: continue
                val chip = withContext(Dispatchers.Default) {
                    runCatching { AttachmentImage.chip(Base64.decode(a.dataURL.substringAfter(','), Base64.DEFAULT)) }.getOrNull()
                }
                if (chip != null) kind.bitmap = chip
                else attachments = attachments.map {
                    if (it !== a) it
                    else ComposerAttachment(ComposerAttachment.Kind.File(AttachmentImage.bytesIn(a.dataURL)), a.dataURL, a.mediaType, a.filename)
                }
            }
        }
        runCatching { focusRequester.requestFocus() }
    }

    // Replying puts the cursor in the field and opens the soft keyboard,
    // even when re-replying to the same message or when the field kept focus
    // after the user dismissed the keyboard.
    LaunchedEffect(model.replyFocusToken) {
        if (model.replyFocusToken > 0 && model.replying != null) {
            runCatching { focusRequester.requestFocus() }
            softKeyboard?.show()
        }
    }
    OnChange(model.composeToken) { _, _ ->
        runCatching { focusRequester.requestFocus() }
        softKeyboard?.show()
    }

    // MARK: layout

    val enterBottom = slideInVertically(Motion.snappyOffset) { it } + fadeIn(Motion.snappy())
    val exitBottom = slideOutVertically(Motion.snappyOffset) { it } + fadeOut(Motion.snappy())

    Column(
        Modifier.fillMaxWidth().dragAndDropTarget(
            shouldStartDragAndDrop = { e -> e.mimeTypes().isNotEmpty() },
            target = dropTarget,
        ),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        val editing = model.editing
        AnimatedVisibility(editing != null, enter = enterBottom, exit = exitBottom) {
            val shown = remember(editing) { editing }
            if (shown != null) EditingStrip(ComposerReferences.unmaterialize(shown.text).first) { cancelEdit() }
        }
        val replying = model.replying
        AnimatedVisibility(replying != null && editing == null, enter = enterBottom, exit = exitBottom) {
            var last by remember { mutableStateOf(replying) }
            if (replying != null) last = replying
            last?.let { ReplyStrip(it) { cancelReply() } }
        }
        // While it runs the conversation itself says so; the personal chat and
        // a bot's have no such line.
        val inChat = !LocalPersonalChat.current && app.bots.room(model.threadId) == null && app.bots.dmBot(model.threadId) == null
        val compaction = model.compaction.takeUnless { inChat && it == ThreadModel.Compaction.Running }
        AnimatedVisibility(compaction != null, enter = enterBottom, exit = exitBottom) {
            var last by remember { mutableStateOf(compaction) }
            if (compaction != null) last = compaction
            last?.let { CompactionStrip(it) }
        }
        val dedupe = model.dedupeNotice
        AnimatedVisibility(dedupe != null, enter = enterBottom, exit = exitBottom) {
            var last by remember { mutableStateOf(dedupe) }
            if (dedupe != null) last = dedupe
            last?.let { DedupeStrip(it) }
        }
        val sent = model.postBackNotice
        AnimatedVisibility(sent != null, enter = enterBottom, exit = exitBottom) {
            var last by remember { mutableStateOf(sent) }
            if (sent != null) last = sent
            last?.let { s -> PostBackStrip(s) { app.open(it, push = true) } }
        }
        val plugin = model.pluginNotice
        AnimatedVisibility(plugin != null, enter = enterBottom, exit = exitBottom) {
            var last by remember { mutableStateOf(plugin) }
            if (plugin != null) last = plugin
            last?.let { PluginStrip(it) }
        }
        for (q in model.queued) key(q.id) {
            QueuedStrip(q.text.ifEmpty { "Attachment" }, sendNow = {
                Haptics.impact(Haptics.Impact.Light)
                app.scope.launch { model.sendQueued(q.id) }
            }, remove = {
                Haptics.selection()
                model.unqueue(q.id)
            })
        }
        val tr = trigger
        AnimatedVisibility(tr is ComposerTrigger.Slash, enter = enterBottom, exit = exitBottom) {
            val q = (tr as? ComposerTrigger.Slash)?.query ?: ""
            Box(Modifier.padding(top = 6.dp)) {
                SlashMenu(
                    q, skills, prompts, plugins, model.skillIds.toSet(), model.messages.size > 1,
                    canNew = app.bots.dmBot(model.threadId) != null,
                    onSkill = ::pickSkill, onPrompt = ::pickPrompt, onPlugin = ::pickPlugin, onCompact = ::runCompact,
                    onNew = ::runNew,
                    canSide = sideChatDoor != null && model.thread != null && model.messages.isNotEmpty(),
                    onSide = ::runSide,
                )
            }
        }
        AnimatedVisibility(tr is ComposerTrigger.At, enter = enterBottom, exit = exitBottom) {
            val q = (tr as? ComposerTrigger.At)?.query ?: ""
            val rs = ReferenceScope(q, kinds)
            Box(Modifier.padding(top = 6.dp)) {
                ReferencePanel(
                    rs.text, kinds, rs.kind, results, searching,
                    matchingKinds = rs.matchingKinds,
                    onKind = ::pickKind, onClearKind = ::clearKind, onPick = ::pickReference,
                )
            }
        }
        if (attachments.isNotEmpty()) {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState())
                    .padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 4.dp + 6.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                attachments.forEach { a -> AttachmentThumb(a, lightbox) { remove(a) } }
            }
        }
        HoldToTalkPanel(
            active = hold != null, dictation = dictation, aim = holdAim,
            sending = hold == HoldPhase.Sending, polishing = holdPolishing, settledWords = holdSettled,
            targets = holdTargets, onSkipPolish = { placePolished(null) },
            // The computer still working the words out, and the reader done waiting.
            onStopWaiting = {
                if (hold == HoldPhase.Sending && !holdPolishing) {
                    Haptics.selection()
                    dictation.cancel()
                    hold = null
                }
            },
        )
        AnimatedVisibility(handsFree && hold == null && dictation.state != me.yetone.alma.artifacts.Dictation.State.Idle, enter = enterBottom, exit = exitBottom) {
            me.yetone.alma.artifacts.DictationPill(
                dictation,
                onSend = { words ->
                    handsFree = false
                    sendSpoken(words)
                },
                modifier = Modifier.fillMaxWidth().padding(horizontal = Theme.Spacing.gutter, vertical = 4.dp),
                sendSymbol = "arrow.up",
                sendLabel = "Send",
            )
        }
        AnimatedVisibility(holdNote != null && hold == null, enter = fadeIn(Motion.snappy()), exit = fadeOut(Motion.snappy())) {
            var last by remember { mutableStateOf(holdNote) }
            if (holdNote != null) last = holdNote
            last?.let { HoldToTalkNote(it) }
        }
        // One glass capsule: the field, then + and send inside it. A
        // conversation's is a card, the tools row under the field; Alma's
        // own stays a pill at every length, + and send beside the field
        // that only grows taller. Words that wrapped used to make it a
        // card, + and send jumping from the sides to below and back as the
        // draft crossed a line (X: @Alex540545947).
        // A hold keeps the bar's shape: a conversation's card turning into
        // the pill under the holding finger took the press away, and the
        // hold ended as it began (Discord: tangcuyu).
        val card = !tapDictating && tools
        val barRadius by animateDpAsState(
            if (card) ComposerBarLayout.cardRadius else ComposerBarLayout.pillRadius,
            ComposerBarLayout.spec(LocalReduceMotion.current), label = "bar-radius",
        )
        val capsule = RoundedCornerShape(barRadius)
        val strokeAlpha by animateFloatAsState(if (dropTargeted) 1f else 0f, Motion.snappy(), label = "drop")
        ComposerBar(
            card,
            Modifier.fillMaxWidth()
                .padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, bottom = 8.dp,
                    top = if (attachments.isEmpty() && model.editing == null && model.replying == null) 6.dp else 0.dp)
                .heightIn(min = 52.dp)
                .christmasPile(barRadius) { model.hasStocking }
                .personalGlass(capsule)
                .border(1.5.dp, Theme.accent.copy(alpha = strokeAlpha), capsule)
                .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null) {
                    if (!tapDictating) runCatching { focusRequester.requestFocus() }
                }
                .padding(8.dp),
        ) {
            if (tapDictating) {
                // Tapped: the words gather here, then go into the field to
                // read over and send (iOS's DictationPill in the composer).
                me.yetone.alma.artifacts.DictationPill(
                    dictation,
                    onSend = { words ->
                        val typed = text.trim()
                        text = if (typed.isEmpty()) words else "$typed $words"
                        refocus += 1
                    },
                    modifier = Modifier.fillMaxWidth().height(36.dp),
                    sendSymbol = "checkmark",
                    sendLabel = "Use these words",
                    plain = true,
                )
            } else
            // The model lives in the title; the field is just a field.
            Box(
                Modifier.fillMaxWidth().animateContentSize(Motion.snappy()).heightIn(min = 36.dp).padding(start = if (card) 12.dp else 4.dp, top = 7.dp, bottom = 7.dp)
                    .historySwipe { up ->
                        if (hold != null || model.editing != null) return@historySwipe
                        val s = ComposerHistory.alma.step(model.threadId, older = up, text = text) ?: return@historySwipe
                        Haptics.selection()
                        justSent = null
                        replaceDraft(s)
                    },
                contentAlignment = Alignment.CenterStart,
            ) {
                if (textEmpty && hold == null) {
                    T(
                        if (model.editing != null) "Edit message" else if (model.leading) me.yetone.alma.lead.LeadL.placeholder else placeholder ?: if (holdOnField) HoldToTalk.Words.placeholder else "Message Alma",
                        IosFont.message, Sys.tertiaryLabel, maxLines = 1,
                    )
                }
                if (hold != null) {
                    HoldToTalkStrip(dictation, holdStartedAt, holdAim.cancels, Modifier.fillMaxWidth())
                }
                CompositionLocalProvider(LocalTextToolbar provides holdToolbar) {
                // Links, picked skills and picked mentions each drawn as one piece.
                val skillNames = remember(skills) { skills.orEmpty().mapTo(HashSet()) { it.name } }
                val marks = rememberComposerMarks(fieldState) { ComposerMarks.chatPieces(it, tokens, skillNames) }
                BasicTextField(
                    state = fieldState,
                    inputTransformation = remember {
                        InputTransformation {
                            // Replacing the marker starts a new run. Editing its query doesn't.
                            for (i in 0 until changes.changeCount) {
                                val replaced = changes.getOriginalRange(i)
                                if (dismissedAtStart?.let { it in replaced } == true) dismissedAtStart = null
                                if (dismissedSlashStart?.let { it in replaced } == true) dismissedSlashStart = null
                            }
                        }
                    },
                    modifier = Modifier.fillMaxWidth().padding(end = trailingAccessoryDp)
                        .alpha(if (hold == null) 1f else 0f).focusRequester(focusRequester)
                        .contentReceiver(imageReceiver)
                        .onGloballyPositioned {
                            wordsOrigin.rect = it.windowRect()
                            fieldInRoot[0] = it.boundsInRoot()
                        }
                        .onFocusChanged {
                        // A tap in the conversation clears the focus; the
                        // `/` or `@` list goes with it.
                        if (focused && !it.isFocused) closeTrigger()
                        focused = it.isFocused
                    }
                        // Return on a hardware keyboard sends, as on a Mac;
                        // Shift-Return breaks the line (f1763f84). The on-screen
                        // keyboard's Return breaks the line too: many input
                        // methods send it as an Enter key event, so only a
                        // physical keyboard's Enter is taken here.
                        .onPreviewKeyEvent { e ->
                            val k = e.key
                            if (k == Key.Escape && trigger != null) {
                                if (e.type == KeyEventType.KeyDown) closeTrigger()
                                return@onPreviewKeyEvent true
                            }
                            if (k == Key.Escape && model.replying != null && model.editing == null) {
                                if (e.type == KeyEventType.KeyDown) cancelReply()
                                return@onPreviewKeyEvent true
                            }
                            if (k != Key.Enter && k != Key.NumPadEnter) return@onPreviewKeyEvent false
                            if (!e.isFromHardwareKeyboard) return@onPreviewKeyEvent false
                            if (e.isCtrlPressed || e.isAltPressed || e.isMetaPressed || e.isShiftPressed) return@onPreviewKeyEvent false
                            // Never Stop: an empty field's Return does nothing.
                            if (e.type == KeyEventType.KeyDown && canSend) primaryAction(byKey = true)
                            true
                        },
                    textStyle = IosFont.message.copy(color = Theme.Personal.ink),
                    cursorBrush = SolidColor(Theme.accent),
                    lineLimits = TextFieldLineLimits.MultiLine(minHeightInLines = 1, maxHeightInLines = 6),
                    outputTransformation = marks.transformation,
                    onTextLayout = marks.onLayout,
                    scrollState = marks.scroll,
                    decorator = marks.decorator(Theme.Personal.ink),
                )
                }
                // The empty field is the hold-to-talk button, keyboard up or
                // not (iOS's FocusedFieldHold); with words in it, the text
                // owns its touches — a long press selects, never talks
                // (Discord: tangcuyu), and the mic at its end talks then.
                if ((hold != null && holdByZone) || (hold == null && holdOnField && textEmpty)) {
                    Box(
                        Modifier.matchParentSize().holdToTalkZone(
                            onTap = {
                                runCatching { focusRequester.requestFocus() }
                                softKeyboard?.show() // focused already, the keyboard may be down
                            },
                            onBegin = { beginHold(byZone = true) },
                            onMove = ::aimHold,
                            onRelease = ::endHold,
                            onInterrupted = ::interruptHold,
                            onPlaced = { holdTargets.fieldTop = it },
                        ),
                    )
                }
                // Words in the field: quiet monochrome prompt optimize + undo
                // right beside the mic at the field's end.
                if (showOptimize || showOptimizeUndo || fieldMic) {
                    Row(
                        Modifier.align(Alignment.BottomEnd).padding(end = trailingInset),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        if (showOptimizeUndo) {
                            Box(
                                Modifier.size(30.dp, 24.dp)
                                    .pressable {
                                        Haptics.selection()
                                        promptOptimizer.popUndo()?.let { (orig, origTokens) ->
                                            tokens = origTokens
                                            replaceDraft(orig)
                                        }
                                    }
                                    .semantics { contentDescription = L10n.tr("Undo optimization") },
                                contentAlignment = Alignment.Center,
                            ) { Sym("arrow.uturn.backward", sysFont(17), Theme.Personal.ink.copy(alpha = 0.55f)) }
                        }
                        if (showOptimize) {
                            val running = promptOptimizer.isOptimizing
                            Box(
                                Modifier.size(30.dp, 24.dp)
                                    .pressable {
                                        Haptics.impact(Haptics.Impact.Light)
                                        val api = app.api
                                        val tid = model.thread?.id
                                        val mod = modelId
                                        promptOptimizer.toggleOptimize(
                                            scope = scope,
                                            draft = text,
                                            tokens = tokens,
                                            run = { prompt ->
                                                if (api == null) throw IllegalStateException(L10n.tr("Failed to optimize prompt"))
                                                api.optimizePrompt(prompt, model = mod, threadId = tid, mode = "chat")
                                            },
                                            currentText = { text },
                                            apply = { optimized, nextTokens ->
                                                tokens = nextTokens
                                                replaceDraft(optimized)
                                            },
                                        )
                                    }
                                    .semantics {
                                        contentDescription = L10n.tr(if (running) "Optimizing prompt… Tap to cancel" else "Optimize prompt")
                                    },
                                contentAlignment = Alignment.Center,
                            ) {
                                if (running) {
                                    me.yetone.alma.design.Spinner(me.yetone.alma.design.SpinnerSize.mini, Theme.Personal.ink.copy(alpha = 0.7f))
                                } else {
                                    Sym("sparkles", sysFont(17), Theme.Personal.ink.copy(alpha = 0.55f))
                                }
                            }
                        }
                        if (fieldMic) {
                            fun dictate() {
                                Haptics.impact(Haptics.Impact.Light)
                                focusManager.clearFocus()
                                startTapDictation()
                            }
                            Box(
                                Modifier.size(30.dp, 24.dp).testTag("composerFieldMic")
                                    .holdToTalkZone(
                                        onTap = ::dictate,
                                        onBegin = { beginHold(byZone = true).also { holdByFieldMic = it } },
                                        onMove = ::aimHold,
                                        onRelease = ::endHold,
                                        onInterrupted = ::interruptHold,
                                    )
                                    // A node of its own: the field around it
                                    // merges what it holds, and TalkBack
                                    // would never find the mic.
                                    .semantics(mergeDescendants = true) {
                                        contentDescription = L10n.tr("Dictate")
                                        role = androidx.compose.ui.semantics.Role.Button
                                        onClick { dictate(); true }
                                    },
                                contentAlignment = Alignment.Center,
                            ) { if (hold == null) Sym("mic", sysFont(17), Theme.Personal.ink.copy(alpha = 0.55f)) }
                        }
                    }
                }
            }

            if (hold == null && !tapDictating) Box(Modifier.layoutId(ComposerBarLayout.LEADING)) {
                Box(
                    Modifier.size(if (tools) ComposerTools.size else 36.dp).pressable { attachMenu.toggle() }.semantics { contentDescription = "Attach" },
                    contentAlignment = Alignment.Center,
                ) { Sym("plus", sysFont(if (tools) 18 else 19), Theme.Personal.ink) }
                // Read when the menu opens (not cached with the view), so a
                // file copied while Alma sat in the background shows too.
                val pasteable = attachMenu.open && clipboardImages().isNotEmpty()
                val pasteableFiles = attachMenu.open && clipboardFiles().isNotEmpty()
                IosMenu(
                    expanded = attachMenu.open,
                    onDismiss = attachMenu::dismiss,
                    items = buildList {
                        add(MenuItem("Photos & Videos", "photo.on.rectangle", enabled = hasVision) {
                            photoPicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo))
                        })
                        add(MenuItem("Take Photo", "camera", enabled = hasVision) {
                            if (context.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)) showCamera = true
                            else photoPicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                        })
                        add(MenuItem("Choose File", "folder") { filePicker.launch(arrayOf("*/*")) })
                        if (pasteable) add(MenuItem("Paste Image", "doc.on.clipboard", enabled = hasVision) { pasteImages() })
                        if (pasteableFiles) add(MenuItem("Paste File", "doc.on.clipboard") { pasteFiles() })
                        if (app.hasScreen()) add(MenuItem.Divider)
                        if (app.hasScreen()) add(MenuItem("Control Computer", "display.menu", enabled = app.status.isOnline) {
                            Haptics.selection()
                            desktop = me.yetone.alma.artifacts.ScreenLiveModel(app)
                        })
                        // The main conversation has no title bar: its model is switched here,
                        // under a name that says so, the current model beneath it (a row
                        // titled only with the model's name went unnoticed; Discord: ferock).
                        if (personalChat) {
                            add(MenuItem.Divider)
                            val current = app.models.firstOrNull { it.id == (model.ownModel ?: app.selectedModel) }
                            // And how full its context is, which the ring says elsewhere (Discord: ian).
                            val usage = model.contextUsage?.takeIf { model.messages.isNotEmpty() }
                            val sub = listOfNotNull(current?.name, usage?.let { L10n.tr("Context") + " ${it.shown}%" }).joinToString(" · ").ifEmpty { null }
                            add(MenuItem("Change Model", "cpu", subtitle = sub) { showModelPicker = true })
                        }
                    },
                    // Above the button, so the field and what is typed stay in
                    // sight; the keyboard stays up while it is open (X: @Xezn_w).
                    alignment = Alignment.BottomEnd,
                    offset = DpOffset(0.dp, (-44).dp),
                    focusable = false,
                )
                BackHandler(enabled = attachMenu.open) { attachMenu.dismiss() }
                if (showModelPicker) {
                    ModelPickerView(model.settingId, model.ownModel, model.ownEffort, model.ownSpeed) { showModelPicker = false }
                }
                desktop?.let { d -> ComputerSheet(d) { desktop = null } }
            }
            if (tools && hold == null && !tapDictating) {
                val lead = Modifier.layoutId(ComposerBarLayout.LEADING)
                ComposerMoreButton(
                    {
                        val chat = more()
                        listOf(
                            MenuItem("Skills", "sparkles") {
                                if (text.isEmpty()) text = "/"
                                refocus += 1
                            },
                        ) + if (chat.isEmpty()) emptyList() else listOf(MenuItem.Divider) + chat
                    },
                    lead,
                )
                ComposerPermissionButton(app, model, lead)
                if (currentModel?.reasoning == true) {
                    ComposerEffortButton(modelLevels(currentModel), effort, { level ->
                        app.updateReasoningEffort(level)
                        val id = model.settingId
                        if (id != null) app.scope.launch { app.setThreadEffort(id, level) } else model.applyEffort(level)
                    }, Modifier.layoutId(ComposerBarLayout.YIELDS))
                }
                // Under the name only what tells it from another of that name.
                val named = remember(currentModel, app.models) {
                    currentModel?.let { m ->
                        val shared = ModelRowText.sharedNames(app.models)
                        val text = ModelRowText.of(m, shared)
                        val twin = app.models.count { ModelRowText.of(it, shared).title == text.title } > 1
                        text.title to (if (twin) text.detail else null)
                    }
                }
                ComposerModelButton(modelId, named?.first ?: L10n.tr("Model"), named?.second, { showModelPicker = true },
                    Modifier.layoutId(ComposerBarLayout.FLEXIBLE))
                val usage = model.contextUsage
                if (usage != null) ComposerContextRingIfMessages(model, usage)
            }

            // An empty field offers the microphone where Send would be, as
            // the Agents pane's composer does; Stop keeps the slot while a
            // reply runs. Each one's width goes with its scale and fade, so on
            // a send the two cross in one slot and nothing beside them jumps
            // (each held its full width to the end of its exit before; iOS
            // gives send the same width-following slot).
            AnimatedVisibility(
                !tools && hold == null && !tapDictating && !handsFree && dictation.state == me.yetone.alma.artifacts.Dictation.State.Idle &&
                    !canSend && !(model.isGenerating && !personalChat),
                enter = scaleIn(Motion.snappy(), 0.6f) + fadeIn(Motion.snappy()) + expandHorizontally(Motion.snappy(), clip = false),
                exit = scaleOut(Motion.snappy(), 0.6f) + fadeOut(Motion.snappy()) + shrinkHorizontally(Motion.snappy(), clip = false),
            ) {
                me.yetone.alma.artifacts.DictateButton(
                    ::startTapDictation,
                    Modifier.size(36.dp).clip(CircleShape).background(Theme.Personal.primary),
                    Theme.Personal.onPrimary,
                )
            }
            // Send stays in the bar (Discord: Alex): dimmed while there is
            // nothing to send, and held it offers the quick phrases.
            AnimatedVisibility(
                hold == null && !tapDictating,
                enter = scaleIn(Motion.snappy(), 0.6f) + fadeIn(Motion.snappy()) + expandHorizontally(Motion.snappy(), clip = false),
                exit = scaleOut(Motion.snappy(), 0.6f) + fadeOut(Motion.snappy()) + shrinkHorizontally(Motion.snappy(), clip = false),
            ) {
                // A tap still steers the running reply; held, the message
                // can wait for the reply to end instead (as on iOS).
                val canQueue = model.isGenerating && canSend && !personalChat && model.editing == null
                Box {
                IosMenu(
                    expanded = showSendMenu && canQueue,
                    onDismiss = { showSendMenu = false },
                    items = listOf(
                        MenuItem("Send Now", "arrow.up") { primaryAction() },
                        MenuItem("Send After This Reply", "clock") { queueDraft() },
                    ),
                    alignment = Alignment.BottomEnd,
                )
                @Suppress("UNUSED_VARIABLE") val tick = stopGuardTick
                val stopping = stopGuard.isStopping(model.isGenerating)
                val guarded = !showsStop && stopGuard.isTapGuarded(model.isGenerating)
                val live = (canSend && !guarded) || (showsStop && !stopping)
                val sendLabel = if (stopping) "Stopping…" else if (showsStop) "Stop" else if (model.isGenerating) "Send to the running reply" else "Send"
                val symbol: @Composable () -> Unit = {
                    if (stopping) {
                        me.yetone.alma.design.Spinner(me.yetone.alma.design.SpinnerSize.mini, Theme.Personal.onPrimary)
                    } else {
                        AnimatedContent(
                            showsStop,
                            transitionSpec = { (scaleIn(Motion.snappy(), 0.5f) + fadeIn(Motion.snappy())) togetherWith (scaleOut(Motion.snappy(), 0.5f) + fadeOut(Motion.snappy())) },
                            label = "send-symbol",
                        ) { stop -> Sym(if (stop) "stop.fill" else "arrow.up.bold", sysFont(15, FontWeight.Bold), if (live || tools) Theme.Personal.onPrimary else Theme.Personal.ink.copy(alpha = 0.4f)) }
                    }
                }
                if (canQueue) {
                    Box(
                        Modifier.size(if (tools) ComposerTools.sendSize else 36.dp).clip(CircleShape).background(Theme.Personal.primary)
                            .pressable(onLongClick = { Haptics.impact(Haptics.Impact.Medium); showSendMenu = true }) { primaryAction() }
                            .semantics { contentDescription = sendLabel },
                        contentAlignment = Alignment.Center,
                    ) { symbol() }
                } else {
                    PhraseSendButton(
                        phrases = if (canSend || model.editing != null) emptyList() else QuickPhrases.phrases,
                        onTap = {
                            if (stopping || guarded) return@PhraseSendButton
                            if (live) primaryAction() else runCatching { focusRequester.requestFocus() }
                        },
                        onPhrase = ::sendPhrase,
                        // In the tools row send is always filled, the one
                        // control in the page's opposite tone; dimmed at rest.
                        modifier = Modifier.size(if (tools) ComposerTools.sendSize else 36.dp).clip(CircleShape)
                            .background(if (live || stopping) Theme.Personal.primary.copy(alpha = if (stopping) 0.65f else 1f) else if (tools) Theme.Personal.primary.copy(alpha = 0.35f) else Theme.Personal.ink.copy(alpha = 0.07f))
                            .semantics { contentDescription = sendLabel },
                    ) { symbol() }
                }
                }
            }
        }
        // Alma's character listens while the composer has the keyboard.
        LaunchedEffect(focused) { model.composerFocused = focused }
        // The mic itself is the chat's, over the composer's corner (Discord: Been).
        SideEffect { model.composerMicTap = { Haptics.impact(Haptics.Impact.Light); startTapDictation() } }
        LaunchedEffect(micInField) { model.composerMicShown = micInField }
    }

    FullScreenCover(showCamera, onDismiss = { showCamera = false }, darkTop = true) {
        CameraPicker { bmp ->
            showCamera = false
            if (bmp != null) addImage { AttachmentImage.jpeg(bmp) }
        }
    }

    sideNote?.let { note ->
        IosAlert(
            title = note,
            message = null,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { sideNote = null },
        )
    }

    newChatError?.let { msg ->
        IosAlert(
            title = "Couldn't start a new chat",
            message = msg,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { newChatError = null },
        )
    }

    attachError?.let { msg ->
        IosAlert(
            title = "Couldn't attach",
            message = msg,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { attachError = null },
        )
    }

    promptOptimizer.errorMessage?.let { msg ->
        IosAlert(
            title = "Couldn't optimize prompt",
            message = msg,
            buttons = listOf(AlertButton("OK", AlertButton.Role.Cancel)),
            onDismiss = { promptOptimizer.errorMessage = null },
        )
    }
}

private tailrec fun Context.findActivity(): Activity? = when (this) {
    is Activity -> this
    is ContextWrapper -> baseContext.findActivity()
    else -> null
}

/** Text on the clipboard, read from its description only (no "pasted"
 *  notice from the system). */
internal fun clipboardHasText(clip: android.content.ClipboardManager?): Boolean = try {
    clip?.hasPrimaryClip() == true && clip.primaryClipDescription?.let {
        it.hasMimeType(android.content.ClipDescription.MIMETYPE_TEXT_PLAIN) ||
            it.hasMimeType(android.content.ClipDescription.MIMETYPE_TEXT_HTML)
    } == true
} catch (_: Throwable) {
    false
}

/** A document's own type (PDF, docx, zip…), not the text, picture or link
 *  an app may put next to it (Paste File; images have Paste Image). */
internal fun isPastedFileType(mime: String): Boolean {
    val m = mime.lowercase()
    if (m.isEmpty() || m == "*/*") return false
    if (m.startsWith("text/") || m.startsWith("image/")) return false
    // Contacts and other provider rows, and an Intent copied as a clip.
    if (m.startsWith("vnd.android.cursor.") || m == "text/vnd.android.intent") return false
    return '/' in m
}

private fun displayName(context: Context, uri: Uri): String {
    runCatching {
        context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
            if (c.moveToFirst()) c.getString(0)?.let { return it }
        }
    }
    return uri.lastPathSegment?.substringAfterLast('/') ?: "file"
}

/**
 * `@kind:query` (or full-width `：` from a CJK keyboard) narrows the search to
 * one kind; the prefix is any of the kind's aliases (id, label, short
 * prefixes). Without a colon, [matchingKinds] offers kind pills whose alias
 * starts with the typed query (e.g. `@sub` → Subagent).
 */
class ReferenceScope(query: String, kinds: List<ReferenceKindInfo>) {
    val kind: ReferenceKindInfo?
    val text: String
    val matchingKinds: List<ReferenceKindInfo>

    init {
        val colon = query.indexOfFirst { it == ':' || it == '：' }
        val k = if (colon > 0) kinds.firstOrNull { it.available && it.matches(query.substring(0, colon)) } else null
        if (k != null) {
            kind = k
            text = query.substring(colon + 1).trim(' ', '\t')
            matchingKinds = emptyList()
        } else {
            kind = null
            val trimmed = query.trim(' ', '\t')
            text = trimmed
            matchingKinds = if (trimmed.isEmpty()) emptyList() else kinds.filter { it.available && it.matchesPrefix(trimmed) }
        }
    }
}

/** A message waiting for the running reply to end, in the editing and
 *  reply banners' frame. Send now steers the running turn with it instead. */
@Composable
private fun QueuedStrip(text: String, sendNow: () -> Unit, remove: () -> Unit) {
    Row(
        Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(Theme.Surface.code)
            .padding(start = 12.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym("clock", IosFont.caption.semibold, Theme.accent)
        Box(Modifier.weight(1f)) { T(text, IosFont.caption, Sys.secondaryLabel, maxLines = 1) }
        Box(
            Modifier.size(28.dp).pressable { sendNow() }.semantics { contentDescription = "Send now" },
            contentAlignment = Alignment.Center,
        ) { Sym("arrow.up", IosFont.caption.bold, Theme.accent) }
        Box(
            Modifier.size(28.dp).pressable { remove() }.semantics { contentDescription = "Remove from queue" },
            contentAlignment = Alignment.Center,
        ) { Sym("xmark", IosFont.caption.bold, Sys.secondaryLabel) }
    }
}

/** "Editing" banner above the field: what is being rewritten, and a way out. */
@Composable
private fun EditingStrip(text: String, cancel: () -> Unit) {
    Row(
        Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(Theme.Surface.code)
            .padding(start = 12.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym("pencil", IosFont.caption.semibold, Theme.accent)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            T("Editing", IosFont.caption.semibold, Theme.accent)
            T(text, IosFont.caption, Sys.secondaryLabel, maxLines = 1)
        }
        Box(
            Modifier.size(28.dp).pressable { cancel() }.semantics { contentDescription = "Cancel editing" },
            contentAlignment = Alignment.Center,
        ) { Sym("xmark", IosFont.caption.bold, Sys.secondaryLabel) }
    }
}

/** "Replying to" banner above the field: the quoted message, and a way out. */
@Composable
private fun ReplyStrip(reply: ReplyTo, cancel: () -> Unit) {
    ReplyStrip(if (reply.role == MessageRole.User) "Replying to yourself" else "Replying to Alma", cancel) {
        T(reply.excerpt.ifEmpty { "Attachment" }, IosFont.caption, Sys.secondaryLabel, maxLines = 1)
    }
}

/** The quote a message being written answers, over the composer: Alma's
 *  chats and an agent's alike. [title] is whose it is, [content] the quote. */
@Composable
fun ReplyStrip(title: String, cancel: () -> Unit, content: @Composable () -> Unit) {
    Row(
        Modifier.padding(start = Theme.Spacing.gutter, end = Theme.Spacing.gutter, top = 6.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(Theme.Surface.code)
            .padding(start = 12.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym("arrowshape.turn.up.left", IosFont.caption.semibold, Theme.accent)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            T(title, IosFont.caption.semibold, Theme.accent)
            content()
        }
        Box(
            Modifier.size(28.dp).pressable { cancel() }.semantics { contentDescription = "Cancel reply" },
            contentAlignment = Alignment.Center,
        ) { Sym("xmark", IosFont.caption.bold, Sys.secondaryLabel) }
    }
}

/**
 * A pending attachment: a photo thumbnail or a document chip, with a
 * remove button in the corner.
 */
@Composable
private fun AttachmentThumb(attachment: ComposerAttachment, lightbox: Lightbox?, remove: () -> Unit) {
    val context = LocalContext.current
    Box {
        when (val k = attachment.kind) {
            // A picked photo opens full screen on a tap (Discord: watsonldac).
            is ComposerAttachment.Kind.Image -> {
                val bitmap = k.bitmap
                if (bitmap == null) Box(Modifier.size(64.dp).clip(RoundedCornerShape(10.dp)).background(Theme.Surface.code))
                else Image(
                    remember(bitmap) { bitmap.asImageBitmap() }, null,
                    Modifier.size(64.dp).clip(RoundedCornerShape(10.dp))
                        .then(if (lightbox != null) Modifier.pressable { lightbox.item = Lightbox.Item(image = bitmap, url = attachment.dataURL) } else Modifier)
                        .testTag("composerAttachmentImage"),
                    contentScale = ContentScale.Crop,
                )
            }
            is ComposerAttachment.Kind.File -> Row(
                Modifier.height(64.dp).widthIn(max = 200.dp)
                    .clip(RoundedCornerShape(10.dp)).background(Theme.Surface.code)
                    .padding(horizontal = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Sym(FileKind.of(attachment.filename, false).symbol, IosFont.title3, Theme.accent)
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    T(attachment.filename, IosFont.caption.medium, Theme.Text.primary, maxLines = 1)
                    T(me.yetone.alma.support.ByteCount.file(k.bytes.toLong()), IosFont.caption2, Sys.secondaryLabel)
                }
            }
        }
        Box(
            Modifier.align(Alignment.TopEnd).offset(6.dp, (-6).dp)
                .pressable { remove() }
                .semantics { contentDescription = "Remove attachment" },
            contentAlignment = Alignment.Center,
        ) {
            // `.foregroundStyle(.white, .black.opacity(0.6))`: a dark disc, a white cross.
            Box(Modifier.size(17.dp).clip(CircleShape).background(Color.Black.copy(alpha = 0.6f)))
            Sym("xmark", 10.dp, Color.White)
        }
    }
}

/**
 * Photos leave the phone at most 1600 px on the long side, as JPEG.
 * Sizes are in pixels.
 */
object AttachmentImage {
    const val maxPixels = 1600

    private val textExtensions = setOf(
        "txt", "log", "md", "markdown", "mdx", "csv", "json", "yaml", "yml", "toml", "xml", "plist", "lock", "env", "ini", "cfg",
        "swift", "ts", "tsx", "js", "jsx", "mjs", "cjs", "py", "rb", "go", "rs", "java", "kt", "c", "cc", "cpp", "h", "hpp", "m", "mm",
        "cs", "php", "sh", "zsh", "bash", "fish", "lua", "sql", "html", "vue", "svelte", "dart", "scala", "ex", "exs", "zig", "css", "scss", "less",
    )

    /** The MIME type a file name implies; text-like files without one are text/plain. */
    fun mimeType(filename: String): String {
        val ext = filename.substringAfterLast('.', "").lowercase()
        MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext)?.let { return it }
        return if (ext in textExtensions) "text/plain" else "application/octet-stream"
    }

    fun isDecodable(data: ByteArray): Boolean {
        val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(data, 0, data.size, o)
        return o.outWidth > 0 && o.outHeight > 0
    }

    /** How much a [w] x [h] picture is skipped as it is decoded for a chip
     *  whose square has [side] pixels, filled by the picture's short side. */
    fun chipSample(w: Int, h: Int, side: Int): Int {
        var s = 1
        while (min(w, h) / (s * 2) >= side) s *= 2
        return s
    }

    /** The picture for an attachment's 64 dp chip. The whole photo stayed in
     *  memory behind it: 7.3 MB for each one attached. */
    fun chip(data: ByteArray): Bitmap? {
        val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(data, 0, data.size, o)
        if (o.outWidth <= 0 || o.outHeight <= 0) return null
        val side = (64 * android.content.res.Resources.getSystem().displayMetrics.density).roundToInt()
        val opts = BitmapFactory.Options().apply { inSampleSize = chipSample(o.outWidth, o.outHeight, side) }
        return BitmapFactory.decodeByteArray(data, 0, data.size, opts)
    }

    /** The bytes a base64 data URL holds, counted without unpacking it. */
    fun bytesIn(dataURL: String): Int {
        val from = dataURL.indexOf(',') + 1
        val pad = when { dataURL.endsWith("==") -> 2; dataURL.endsWith("=") -> 1; else -> 0 }
        return ((dataURL.length - from) / 4 * 3 - pad).coerceAtLeast(0)
    }

    /**
     * Decodes straight to the target size, so a 48 MP original is never
     * held in memory at full resolution. Honors EXIF orientation.
     */
    fun jpeg(data: ByteArray): ByteArray? = runCatching {
        val source = ImageDecoder.createSource(ByteBuffer.wrap(data))
        val bmp = ImageDecoder.decodeBitmap(source) { decoder, info, _ ->
            decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
            val w = info.size.width
            val h = info.size.height
            val k = min(1.0, maxPixels.toDouble() / max(w, h))
            if (k < 1.0) decoder.setTargetSize(max(1, (w * k).roundToInt()), max(1, (h * k).roundToInt()))
        }
        compress(bmp)
    }.getOrNull()

    /** For camera captures, which arrive as a decoded bitmap. */
    fun jpeg(image: Bitmap): ByteArray? {
        val width = image.width
        val height = image.height
        if (width <= 0 || height <= 0) return null
        val k = min(1.0, maxPixels.toDouble() / max(width, height))
        val scaled = if (k < 1.0) Bitmap.createScaledBitmap(image, (width * k).roundToInt(), (height * k).roundToInt(), true) else image
        return compress(scaled)
    }

    private fun compress(bmp: Bitmap): ByteArray {
        val out = ByteArrayOutputStream()
        bmp.compress(Bitmap.CompressFormat.JPEG, 85, out)
        return out.toByteArray()
    }
}

/** The camera, full screen: a preview, a shutter and Cancel (UIImagePickerController's camera). */
@Composable
fun CameraPicker(onImage: (Bitmap?) -> Unit) {
    val context = LocalContext.current
    val owner = LocalLifecycleOwner.current
    var granted by remember {
        mutableStateOf(ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED)
    }
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        granted = ok
        if (!ok) onImage(null)
    }
    LaunchedEffect(Unit) { if (!granted) launcher.launch(Manifest.permission.CAMERA) }
    // When this preview can't start (a phone whose camera CameraX won't
    // bind, or a capture that fails), the system camera takes the photo
    // instead and it comes straight back here, not by way of the gallery
    // (Discord: oreoft).
    val shot = remember { java.io.File(context.cacheDir, "share/camera-shot.jpg") }
    val system = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { ok ->
        val bmp = if (ok) runCatching {
            ImageDecoder.decodeBitmap(ImageDecoder.createSource(shot)) { d, _, _ -> d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE }
        }.getOrNull() else null
        shot.delete()
        onImage(bmp)
    }
    var fallback by remember { mutableStateOf(false) }
    LaunchedEffect(fallback) {
        if (!fallback) return@LaunchedEffect
        runCatching {
            shot.parentFile?.mkdirs()
            system.launch(androidx.core.content.FileProvider.getUriForFile(context, "${context.packageName}.files", shot))
        }.onFailure {
            Log.view.error("system camera failed: ${it.message}")
            onImage(null)
        }
    }
    val capture = remember { ImageCapture.Builder().setCaptureMode(ImageCapture.CAPTURE_MODE_MINIMIZE_LATENCY).build() }
    var provider by remember { mutableStateOf<ProcessCameraProvider?>(null) }
    var busy by remember { mutableStateOf(false) }
    DisposableEffect(Unit) { onDispose { provider?.unbindAll() } }

    Box(Modifier.fillMaxSize().background(Color.Black)) {
        if (granted) {
            AndroidView(
                factory = { ctx ->
                    val view = PreviewView(ctx).apply { scaleType = PreviewView.ScaleType.FIT_CENTER }
                    val future = ProcessCameraProvider.getInstance(ctx)
                    future.addListener({
                        runCatching {
                            val p = future.get()
                            provider = p
                            val preview = Preview.Builder().build().also { it.surfaceProvider = view.surfaceProvider }
                            p.unbindAll()
                            p.bindToLifecycle(owner, CameraSelector.DEFAULT_BACK_CAMERA, preview, capture)
                        }.onFailure {
                            Log.view.error("camera bind failed: ${it.message}")
                            fallback = true
                        }
                    }, ContextCompat.getMainExecutor(ctx))
                    view
                },
                modifier = Modifier.fillMaxSize(),
            )
        }
        Row(
            Modifier.align(Alignment.BottomCenter).fillMaxWidth().iosBottomSafeArea().padding(horizontal = 24.dp, vertical = 24.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            T("Cancel", IosFont.body, Color.White, Modifier.pressable { onImage(null) }.padding(8.dp))
            Spacer(Modifier.weight(1f))
            Box(
                Modifier.size(72.dp).border(4.dp, Color.White, CircleShape).padding(8.dp).clip(CircleShape)
                    .background(Color.White.copy(alpha = if (busy) 0.5f else 1f))
                    .pressable(enabled = granted && !busy) {
                        busy = true
                        capture.takePicture(ContextCompat.getMainExecutor(context), object : ImageCapture.OnImageCapturedCallback() {
                            override fun onCaptureSuccess(image: ImageProxy) {
                                val rotation = image.imageInfo.rotationDegrees
                                val raw = image.toBitmap()
                                image.close()
                                val bmp = if (rotation == 0) raw else {
                                    val m = android.graphics.Matrix().apply { postRotate(rotation.toFloat()) }
                                    Bitmap.createBitmap(raw, 0, 0, raw.width, raw.height, m, true)
                                }
                                onImage(bmp)
                            }
                            override fun onError(exception: ImageCaptureException) {
                                Log.view.error("camera capture failed: ${exception.message}")
                                busy = false
                                fallback = true
                            }
                        })
                    }
                    .semantics { contentDescription = "Take Photo" },
            )
            Spacer(Modifier.weight(1f))
            Spacer(Modifier.size(64.dp, 1.dp).alpha(0f))
        }
        Spacer(Modifier.statusBarsPadding())
    }
}

/** Only plain words fly: anything the bubble draws as more than its text
 *  (a card, a fence, code, a mention, a skill) lands as it always has. */
internal fun sendFlies(t: String): Boolean {
    if (!me.yetone.alma.design.SendFlight.flies(t) || '`' in t) return false
    val p = MessageText.parse(t)
    return p.segments == listOf(MessageText.Segment.Text(t)) && p.quote == null && p.notes.isEmpty() &&
        p.imageEdit == null && p.pickedElements.isEmpty()
}

/** The ring, once the chat has a message: read in its own scope, so a reply's
 *  flushes redo this and not the composer (postmortem/383). */
@Composable
private fun ComposerContextRingIfMessages(model: ThreadModel, usage: ContextUsage) {
    if (model.messages.isNotEmpty()) ComposerContextRing(usage)
}

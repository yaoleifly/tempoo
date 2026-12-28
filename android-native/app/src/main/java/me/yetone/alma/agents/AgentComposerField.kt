// The composer's text field. A plain text field pastes text only, so a
// screenshot on the clipboard could not reach the agent; this field takes
// images from Paste (the context menu, the keyboard's clipboard or a
// hardware Ctrl+V) as attachments and grows with its text like the field it
// replaces.
// Port of Agents/AgentComposerField.swift.

package me.yetone.alma.agents

import android.graphics.Bitmap
import android.graphics.ImageDecoder
import android.net.Uri
import androidx.compose.animation.core.animate
import androidx.compose.foundation.content.MediaType
import androidx.compose.foundation.content.ReceiveContentListener
import androidx.compose.foundation.content.consume
import androidx.compose.foundation.content.contentReceiver
import androidx.compose.foundation.content.hasMediaType
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.InputTransformation
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Paint
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.withSaveLayer
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import me.yetone.alma.chat.ComposerMarks
import me.yetone.alma.chat.FieldSelection
import me.yetone.alma.chat.decorator
import me.yetone.alma.chat.rememberComposerMarks
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Motion
import me.yetone.alma.design.SendFlightOrigin
import me.yetone.alma.design.Sys
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.design.isFromHardwareKeyboard
import me.yetone.alma.design.windowRect

/** What came back to the field the [id]th time. */
data class AgentWordsBack(val id: Int, val text: String)

@Composable
fun AgentComposerField(
    text: String,
    onTextChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    maxLines: Int = 8,
    /** Raised to put the cursor in the field. */
    focusRequest: Int = 0,
    /** Selected once, when [text] is the text it is for. */
    select: FieldSelection? = null,
    /** What is selected, as it changes; null while no keyboard is up. */
    onSelected: (TextRange?) -> Unit = {},
    /** A hardware keyboard's Return: sends, as in Alma's own chats.
     *  Shift-Return and the on-screen keyboard's Return break the line. */
    onReturn: (() -> Unit)? = null,
    /** ⌃ is armed on the key strip: the next character typed goes to
     *  `onControl`, not into the field. */
    ctrlArmed: Boolean = false,
    onControl: (String) -> Unit = {},
    /** Esc on a hardware keyboard; true when it was used. */
    onEscape: (() -> Boolean)? = null,
    /** The cursor left the field (a tap outside put the keyboard away). */
    onFocusLost: (() -> Unit)? = null,
    /** The commands and mentions in the text, drawn as badges. */
    pieces: (String) -> List<ComposerMarks.Mark> = { emptyList() },
    /** Words back in front of the text that the agent never got. */
    cameBack: AgentWordsBack? = null,
    onPasteImages: (List<Bitmap>) -> Unit,
) {
    val context = LocalContext.current
    val state = rememberTextFieldState(text)
    val focus = remember { FocusRequester() }
    // Read as it is now: the collector below outlives every change of it.
    val currentText by rememberUpdatedState(text)
    val currentOnChange by rememberUpdatedState(onTextChange)
    val currentOnPaste by rememberUpdatedState(onPasteImages)
    val currentOnReturn by rememberUpdatedState(onReturn)
    val currentOnEscape by rememberUpdatedState(onEscape)
    val currentOnFocusLost by rememberUpdatedState(onFocusLost)
    val currentOnSelected by rememberUpdatedState(onSelected)
    var hadFocus by remember { mutableStateOf(false) }
    var lastFocusRequest by remember { mutableIntStateOf(focusRequest) }
    val currentCtrlArmed by rememberUpdatedState(ctrlArmed)
    val currentOnControl by rememberUpdatedState(onControl)
    // One keystroke while ⌃ is armed is the chord's (a paste or a rewrite
    // is not): it is taken back out before the field shows it.
    val ctrlChord = remember {
        InputTransformation {
            if (!currentCtrlArmed) return@InputTransformation
            val ch = ControlKey.typedCharacter(originalText.toString(), asCharSequence().toString())
                ?: return@InputTransformation
            revertAllChanges()
            currentOnControl(ch)
        }
    }

    // The binding, both ways: what's typed goes up, a cleared or replaced
    // draft comes down.
    LaunchedEffect(text) {
        if (state.text.toString() != text) state.setTextAndPlaceCursorAtEnd(text)
    }
    // After the effect above, which puts the caret at the end of a new text.
    // Once: the caret is the reader's from then on.
    val keyboard = LocalSoftwareKeyboardController.current
    var lastSelect by remember { mutableStateOf(select) }
    LaunchedEffect(text, select) {
        if (select == null || select === lastSelect || select.text != text) return@LaunchedEffect
        lastSelect = select
        if (state.text.toString() != text) return@LaunchedEffect
        state.edit { this.selection = select.range }
        runCatching { focus.requestFocus() }
        keyboard?.show()
    }
    LaunchedEffect(state) {
        snapshotFlow { state.text.toString() }.collect { if (it != currentText) currentOnChange(it) }
    }
    val ime = WindowInsets.ime
    val density = LocalDensity.current
    val hardware by rememberUpdatedState(me.yetone.alma.artifacts.hardwareKeyboardAttached())
    LaunchedEffect(state, ime, density) {
        // The field keeps its focus, and the selection, under a keyboard
        // closed with Back.
        snapshotFlow { if (hardware || ime.getBottom(density) > 0) state.selection else null }.collect { currentOnSelected(it) }
    }
    LaunchedEffect(focusRequest) {
        if (lastFocusRequest != focusRequest) {
            lastFocusRequest = focusRequest
            runCatching { focus.requestFocus() }
        }
    }

    val receiver = remember(context) {
        ReceiveContentListener { content ->
            if (!content.hasMediaType(MediaType.Image)) return@ReceiveContentListener content
            val images = ArrayList<Bitmap>()
            val rest = content.consume { item ->
                val uri: Uri = item.uri ?: return@consume false
                val bitmap = runCatching {
                    ImageDecoder.decodeBitmap(ImageDecoder.createSource(context.contentResolver, uri)) { d, _, _ ->
                        d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                    }
                }.getOrNull() ?: return@consume false
                images.add(bitmap)
                true
            }
            if (images.isEmpty()) return@ReceiveContentListener rest
            // A copied image often carries its file name or URL as text too;
            // the image is what was meant.
            currentOnPaste(images)
            null
        }
    }

    val style = IosFont.body.copy(color = Theme.Text.primary)
    val marks = rememberComposerMarks(state, pieces)
    // They come from their bubble, which draws them until they are here, or
    // come in where they are.
    val handover = LocalBubbleHandover.current
    val box = remember { SendFlightOrigin() }
    DisposableEffect(handover, marks) {
        val field: (String) -> BubbleHandover.End? = field@{ words ->
            val (top, bottom) = marks.lines(words) ?: return@field null
            val at = box.rect
            if (at.width <= 1f) return@field null
            val from = top.coerceAtLeast(0f)
            BubbleHandover.End(
                Rect(at.left, at.top + from, at.right, at.top + maxOf(minOf(bottom, at.height), from + 1f)),
                scrolled = (-top).coerceAtLeast(0f),
            )
        }
        handover?.field = field
        onDispose { if (handover?.field === field) handover.field = null }
    }
    var comingIn by remember { mutableStateOf<String?>(null) }
    var shownIn by remember { mutableFloatStateOf(1f) }
    var lastBack by remember { mutableStateOf(cameBack) }
    LaunchedEffect(cameBack) {
        if (cameBack == null || lastBack == cameBack) return@LaunchedEffect
        lastBack = cameBack
        if (handover?.returning != null) return@LaunchedEffect
        shownIn = 0f
        comingIn = cameBack.text
        try {
            animate(0f, 1f, animationSpec = Motion.easeOut(BubbleHandoverClock.OUT_MS)) { v, _ -> shownIn = v }
        } finally {
            comingIn = null
        }
    }
    BasicTextField(
        state = state,
        outputTransformation = marks.transformation,
        onTextLayout = marks.onLayout,
        scrollState = marks.scroll,
        inputTransformation = ctrlChord,
        modifier = modifier.fillMaxWidth().focusRequester(focus).contentReceiver(receiver)
            .onFocusChanged {
                if (hadFocus && !it.isFocused) currentOnFocusLost?.invoke()
                hadFocus = it.isFocused
            }
            .onPreviewKeyEvent { e ->
                if (e.key == Key.Escape) {
                    val escape = currentOnEscape ?: return@onPreviewKeyEvent false
                    // Both halves of the press go to whoever took the Down.
                    return@onPreviewKeyEvent if (e.type == KeyEventType.KeyDown) escape() else false
                }
                val send = currentOnReturn
                if (send == null || (e.key != Key.Enter && e.key != Key.NumPadEnter) || e.isShiftPressed) return@onPreviewKeyEvent false
                // The on-screen keyboard's Return (often sent as an Enter key
                // event) breaks the line; only a physical keyboard's sends.
                if (!e.isFromHardwareKeyboard) return@onPreviewKeyEvent false
                // Both halves of the press are taken, so the Up doesn't type
                // a newline after the field has cleared.
                if (e.type == KeyEventType.KeyDown) send()
                true
            }
            .onGloballyPositioned { box.rect = it.windowRect() }
            .drawWithContent {
                val words = handover?.returning?.text
                val bottom = (words ?: comingIn)?.let { marks.lines(it) }?.second ?: return@drawWithContent drawContent()
                val out = 60.dp.toPx()
                clipRect(left = -out, top = bottom, right = size.width + out, bottom = maxOf(bottom, size.height)) { this@drawWithContent.drawContent() }
                if (words != null) return@drawWithContent
                val above = Rect(-out, 0f, size.width + out, bottom)
                drawContext.canvas.withSaveLayer(above, Paint().apply { alpha = shownIn }) {
                    clipRect(above.left, above.top, above.right, above.bottom) { this@drawWithContent.drawContent() }
                }
            },
        textStyle = style,
        cursorBrush = SolidColor(Theme.accent),
        // What's typed here is often a command or a path (`cd some/dir`).
        // The keyboard's help rewrites it: a suggestion taken on Space turns
        // a path it learned into another; autocorrect and capitals break
        // commands the same way.
        keyboardOptions = KeyboardOptions(
            capitalization = KeyboardCapitalization.None,
            autoCorrectEnabled = false,
            keyboardType = KeyboardType.Text,
        ),
        // Past the cap the text scrolls inside the field.
        lineLimits = TextFieldLineLimits.MultiLine(minHeightInLines = 1, maxHeightInLines = maxLines),
        decorator = marks.decorator(Theme.Text.primary) { inner ->
            Box {
                if (state.text.isEmpty()) {
                    T(placeholder, IosFont.body, Sys.tertiaryLabel, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                inner()
            }
        },
    )
}

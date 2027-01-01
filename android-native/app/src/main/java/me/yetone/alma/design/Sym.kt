// SF Symbols → Lucide. SF Symbols cannot ship on Android (Apple license), so
// each name the iOS app uses maps to the closest Lucide glyph (ISC; thin
// round-capped outlines, the nearest open set to SF regular weight), generated
// into SymIcons.kt by android-native/tools/gen_sym_icons.py. Views keep calling
// `Sym("…")` with the iOS name so the port reads 1:1.

package me.yetone.alma.design

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.requiredSize
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.material3.LocalContentColor
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

fun symbol(name: String): ImageVector = when (name) {
    "xmark" -> SymIcons.X
    "flame" -> SymIcons.Flame
    "gamecontroller" -> SymIcons.GameController
    "circle.grid.2x2" -> SymIcons.CircleGrid2x2
    "circle.hexagongrid" -> SymIcons.CircleHexagonGrid
    "cat" -> SymIcons.Cat
    "xmark.circle" -> SymIcons.CircleX
    "xmark.circle.fill" -> SymIcons.CircleXFill
    "checkmark" -> SymIcons.Check
    "checkmark.circle" -> SymIcons.CircleCheck
    "checkmark.circle.fill" -> SymIcons.CircleCheckFill
    "folder" -> SymIcons.Folder
    "tray" -> SymIcons.Tray
    "folder.fill" -> SymIcons.FolderFill
    "folder.badge.plus" -> SymIcons.FolderPlus
    "folder.badge.questionmark" -> SymIcons.FolderQuestion
    "wifi" -> SymIcons.Wifi
    "wifi.exclamationmark" -> SymIcons.WifiOff
    "plus" -> SymIcons.Plus
    "number" -> SymIcons.Hash
    "face.smiling" -> SymIcons.Smile
    "plus.square" -> SymIcons.SquarePlus
    "minus" -> SymIcons.Minus
    "pencil" -> SymIcons.Pencil
    "bell" -> SymIcons.Bell
    "timer" -> SymIcons.Timer
    "waveform.path.ecg" -> SymIcons.Ecg
    "point.3.connected.trianglepath.dotted" -> SymIcons.Points3
    "stop.circle.fill" -> SymIcons.CircleStopFill
    "gearshape.2" -> SymIcons.Settings
    "bell.slash" -> SymIcons.BellSlash
    "pencil.line" -> SymIcons.PencilLine
    "pencil.slash" -> SymIcons.PencilOff
    "square.and.pencil" -> SymIcons.SquarePen
    "chevron.right" -> SymIcons.ChevronRight
    "chevron.left" -> SymIcons.ChevronLeft
    "chevron.left.toolbar" -> SymIcons.ChevronLeftBold
    "chevron.down" -> SymIcons.ChevronDown
    "chevron.up" -> SymIcons.ChevronUp
    "chevron.left.forwardslash.chevron.right" -> SymIcons.CodeXml
    "arrow.clockwise" -> SymIcons.RotateCw
    "arrow.counterclockwise" -> SymIcons.RotateCcw
    "arrow.clockwise.circle" -> SymIcons.RotateCwCircle
    "trash" -> SymIcons.Trash
    "square.and.arrow.up" -> SymIcons.Share
    "sparkle" -> SymIcons.Sparkle
    "sparkles" -> SymIcons.Sparkles
    "sparkles.rectangle.stack" -> SymIcons.SparklesRectangleStack
    "exclamationmark.triangle" -> SymIcons.TriangleAlert
    "exclamationmark.triangle.fill" -> SymIcons.TriangleAlertFill
    "exclamationmark.circle" -> SymIcons.CircleAlert
    "exclamationmark.circle.fill" -> SymIcons.CircleAlertFill
    "display.trianglebadge.exclamationmark" -> SymIcons.MonitorX
    "terminal" -> SymIcons.AppleTerminal
    "stop.circle" -> SymIcons.CircleStop
    "stop.fill" -> SymIcons.SquareFill
    "square.stack" -> SymIcons.SquareStack
    "square.stack.3d.up" -> SymIcons.Layers
    "square.stack.3d.up.slash" -> SymIcons.LayersSlash
    "rectangle.slash" -> SymIcons.RectangleSlash
    "photo.on.rectangle" -> SymIcons.PhotoOnRectangle
    "photo" -> SymIcons.Image
    "person.2" -> SymIcons.Person2
    "person.circle" -> SymIcons.CircleUserRound
    "line.3.horizontal" -> SymIcons.Menu
    "ellipsis" -> SymIcons.Ellipsis
    "ellipsis.circle" -> SymIcons.CircleEllipsis
    "doc.on.clipboard" -> SymIcons.Clipboard
    "doc.on.doc" -> SymIcons.DocOnDoc
    "doc" -> SymIcons.File
    "doc.text" -> SymIcons.FileText
    "doc.badge.plus" -> SymIcons.FilePlus
    "doc.richtext" -> SymIcons.FileImage
    "doc.zipper" -> SymIcons.FileArchive
    "doc.questionmark" -> SymIcons.FileQuestion
    "delete.left" -> SymIcons.Delete
    "arrow.up.arrow.down" -> SymIcons.ArrowUpDown
    "arrow.up.bold" -> SymIcons.ArrowUpBold
    "arrow.up" -> SymIcons.ArrowUp
    "arrow.down" -> SymIcons.ArrowDown
    "arrow.left" -> SymIcons.ArrowLeft
    "arrow.right" -> SymIcons.ArrowRight
    "arrow.up.circle.fill" -> SymIcons.CircleArrowUpFill
    "arrow.down.circle.fill" -> SymIcons.CircleArrowDownFill
    "arrow.up.right" -> SymIcons.ArrowUpRight
    "arrow.uturn.forward" -> SymIcons.Redo2
    "arrow.uturn.backward" -> SymIcons.Undo2
    "arrowshape.turn.up.left" -> SymIcons.Reply
    "arrow.up.left.and.arrow.down.right" -> SymIcons.Maximize2
    "waveform.path" -> SymIcons.AudioWaveform
    "text.quote" -> SymIcons.TextQuote
    "quote.opening" -> SymIcons.Quote
    "text.line.first.and.arrowtriangle.forward" -> SymIcons.ListIndentIncrease
    "text.bubble" -> SymIcons.MessageSquareText
    "text.alignleft" -> SymIcons.TextAlignStart
    "star" -> SymIcons.Star
    "star.fill" -> SymIcons.StarFill
    "safari" -> SymIcons.Compass
    "globe" -> SymIcons.Globe
    "return" -> SymIcons.CornerDownLeft
    "rectangle.compress.vertical" -> SymIcons.FoldVertical
    "rectangle.and.text.magnifyingglass" -> SymIcons.TextSearch
    "magnifyingglass" -> SymIcons.Search
    "qrcode.viewfinder" -> SymIcons.ScanQrCode
    "pause.circle" -> SymIcons.CirclePause
    "pause.circle.fill" -> SymIcons.CirclePauseFill
    "paperplane.fill" -> SymIcons.SendFill
    "paperplane" -> SymIcons.Send
    "person.crop.circle" -> SymIcons.CircleUserRound
    "circle.dotted" -> SymIcons.CircleDotDashed
    "arrow.triangle.2.circlepath" -> SymIcons.RefreshCw
    "hand.raised.fill" -> SymIcons.HandFill
    "gearshape" -> SymIcons.Settings
    "cpu" -> SymIcons.Cpu
    "clock" -> SymIcons.Clock
    "calendar" -> SymIcons.Calendar
    "character.cursor.ibeam" -> SymIcons.CharacterCursor
    "cursorarrow" -> SymIcons.CursorArrow
    "hand.point.up.left" -> SymIcons.HandPointUp
    "camera" -> SymIcons.Camera
    "camera.fill" -> SymIcons.CameraFill
    "bubble.left" -> SymIcons.MessageCircle
    "bubble.left.fill" -> SymIcons.MessageCircleFill
    "bubble.left.and.bubble.right", "bubble.left.and.text.bubble.right" -> SymIcons.MessagesSquare
    "bubble.left.and.text.bubble.right.fill" -> SymIcons.MessagesSquareFill
    "checkmark.message" -> SymIcons.MessageSquareCheck
    "plus.bubble" -> SymIcons.MessageSquarePlus
    "arrow.turn.up.left" -> SymIcons.CornerUpLeft
    "ellipsis.bubble" -> SymIcons.MessageCircleMore
    "at" -> SymIcons.AtSign
    "display.2" -> SymIcons.Monitors
    "display" -> SymIcons.Display
    // Menus render SF symbols monochrome: no hierarchical screen fill.
    "display.menu" -> SymIcons.DisplayOutline
    "desktopcomputer" -> SymIcons.Monitor
    "macwindow" -> SymIcons.MacWindow
    "mac" -> SymIcons.Laptop
    "laptopcomputer" -> SymIcons.Laptop
    "lock.fill" -> SymIcons.LockFill
    "lock" -> SymIcons.LockOpen
    "rectangle.landscape.rotate" -> RotateSymbols.Landscape
    "rectangle.portrait.rotate" -> RotateSymbols.Portrait
    "keyboard" -> SymIcons.Keyboard
    "text.cursor" -> SymIcons.TextCursorInput
    "keyboard.chevron.compact.down" -> SymIcons.KeyboardHide
    "mic" -> SymIcons.Mic
    "mic.fill" -> SymIcons.MicFill
    "info.circle" -> SymIcons.Info
    "scope" -> SymIcons.Crosshair
    "target" -> SymIcons.Target
    "server.rack" -> SymIcons.Server
    "wand.and.rays" -> SymIcons.WandSparkles
    "flag" -> SymIcons.Flag
    "list.bullet.indent", "list.bullet" -> SymIcons.List
    "tag", "tag.fill" -> SymIcons.Tag
    "powerplug" -> SymIcons.Plug
    "brain" -> BrainSymbol.Brain
    "checklist" -> SymIcons.ListChecks
    "shippingbox" -> SymIcons.Package
    "envelope", "envelope.fill", "envelope.badge" -> SymIcons.Mail
    "line.3.horizontal.decrease", "line.3.horizontal.decrease.circle", "line.3.horizontal.decrease.circle.fill" -> SymIcons.ListFilter
    "person", "person.fill" -> SymIcons.User
    "airplane" -> SymIcons.Plane
    "sun.max.fill", "sun.max" -> SymIcons.Sun
    "moon.fill", "moon" -> SymIcons.Moon
    "heart.fill", "heart" -> SymIcons.Heart
    "fork.knife" -> SymIcons.Utensils
    "archivebox.fill", "archivebox" -> SymIcons.Archive
    "arrow.triangle.branch" -> SymIcons.GitBranch
    "pin.fill", "pin" -> SymIcons.Pin
    "pin.slash" -> SymIcons.PinOff
    "arrow.triangle.pull" -> SymIcons.GitPullRequest
    "arrow.triangle.merge" -> SymIcons.GitMerge
    "gauge.with.dots.needle.33percent" -> SymIcons.Gauge
    "pause.fill" -> SymIcons.Pause
    "play.fill" -> SymIcons.PlayFill
    "book.fill" -> SymIcons.Book
    "clock.fill" -> SymIcons.Clock
    "signpost.right" -> SymIcons.Signpost
    "diamond" -> SymIcons.Diamond
    "paperclip" -> SymIcons.Paperclip
    "book.closed" -> SymIcons.Book
    "puzzlepiece.extension" -> SymIcons.Puzzle
    "wrench.and.screwdriver", "wrench" -> SymIcons.Wrench
    "circle" -> SymIcons.Circle
    "circle.dotted.circle" -> SymIcons.CircleDotDashed
    "rectangle" -> SymIcons.RectangleHorizontal
    "sidebar.left" -> SymIcons.PanelLeft
    "scribble" -> ScribbleSymbol.Scribble
    "paintbrush.pointed", "paintbrush" -> SymIcons.Paintbrush
    "square.dashed" -> SymIcons.SquareDashed
    "arrow.down.to.line" -> SymIcons.ArrowDownToLine
    "pencil.and.outline" -> SymIcons.PencilAndOutline
    "text.bubble.fill" -> SymIcons.MessageSquareTextFill
    "square" -> SymIcons.Square
    "checkmark.square.fill" -> SymIcons.SquareCheckFill
    "curlybraces" -> SymIcons.Braces
    "command" -> SymIcons.Command
    "textformat" -> SymIcons.ALargeSmall
    "arrow.left.and.right" -> SymIcons.MoveHorizontal
    "arrow.right.and.line.vertical.and.arrow.left" -> SymIcons.FoldHorizontal
    "text.justify.left" -> SymIcons.TextAlignJustify
    "chevron.up.chevron.down" -> SymIcons.ChevronsUpDown
    "chevron.down.chevron.up" -> SymIcons.ChevronsDownUp
    "exclamationmark.bubble" -> SymIcons.MessageCircleWarning
    "infinity" -> SymIcons.Infinity
    "clock.arrow.circlepath" -> SymIcons.History
    "text.badge.plus" -> SymIcons.ListPlus
    "checkmark.shield" -> SymIcons.ShieldCheck
    "shield.lefthalf.filled" -> SymIcons.ShieldHalf
    "shield.slash" -> SymIcons.ShieldOff
    "eye" -> SymIcons.Eye
    "link" -> SymIcons.Link
    else -> SimulatorSymbols[name] ?: DeckSymbols[name] ?: SymIcons.CircleHelp
}

/**
 * Layout box of a symbol at point size S (SF's glyph bounds run ~1.1–1.25·S).
 */
private const val SYM_BOX = 1.25f

/**
 * Drawn size of the 24-unit Lucide canvas. Lucide's ink fills ~20/24 of it.
 * Measured on iOS 26: an inline SF glyph at S is ~1.12·S across
 * (magnifyingglass at 15pt ≈ 17pt, terminal at 13pt ≈ 15pt), so the canvas
 * is 1.35·S. Toolbar buttons draw at the large image scale instead; see
 * [TOOLBAR_SYMBOL].
 */
internal const val SYM_CANVAS = 1.35f

/**
 * SF's enclosed circle glyphs (`checkmark.circle.fill`, `xmark.circle`, …)
 * are drawn at the point size itself (13pt → 13pt across, measured), while
 * Lucide's circle is 20/24 of its canvas plus stroke: draw those smaller.
 */
private const val SYM_CANVAS_CIRCLE = 1.15f

/**
 * SF's `chevron.down`/`chevron.up` is wider than its point size (8pt bold
 * inks 8.7×5pt, caption2 bold 12×7pt), while Lucide's is half its canvas
 * across: those two take a canvas of 2.15·S.
 */
private const val SYM_CANVAS_VCHEVRON = 2.15f

/**
 * Symbol size in an iOS 26 toolbar button: body (17pt) at the large image
 * scale. Measured: ellipsis.circle 21.7pt across, gearshape ≈ 23pt and
 * square.and.pencil ≈ 21pt wide; Lucide's open glyphs run larger than SF's
 * against its circles, so the two get their own sizes.
 */
fun toolbarSymbolSize(name: String): Dp = when {
    isCircleGlyph(name) -> 21.5.dp
    // The back chevron reads 10.7×18.3pt on iOS; Lucide's is a third smaller.
    name == "chevron.left" || name == "chevron.right" -> 25.dp
    name == "chevron.left.forwardslash.chevron.right" -> 24.7.dp
    // SF person.2 is wide: 30pt across in a toolbar.
    name == "person.2" -> 23.4.dp
    // SF gearshape is 22.7pt across in a toolbar (equal-size shots); Lucide's cog at 19 is 20.6.
    name == "gearshape" -> 20.9.dp
    else -> 19.dp
}

internal fun isCircleGlyph(name: String) =
    name == "circle" || name == "target" || name.contains(".circle") || name.startsWith("circle.")

/** `Image(systemName:)` sized like SF Symbols at a text point size. */
@Composable
fun Sym(name: String, size: Dp = 17.dp, tint: Color = Color.Unspecified, modifier: Modifier = Modifier, contentDescription: String? = null) {
    Box(modifier.size(size * SYM_BOX), contentAlignment = Alignment.Center) {
        Icon(
            symbol(name),
            contentDescription,
            Modifier.requiredSize(size * when { isCircleGlyph(name) -> SYM_CANVAS_CIRCLE; name == "chevron.down" || name == "chevron.up" -> SYM_CANVAS_VCHEVRON; else -> SYM_CANVAS }),
            tint = if (tint == Color.Unspecified) LocalContentColor.current else tint,
        )
    }
}

/** A symbol at a text style's size, e.g. `Sym("wifi", IosFont.caption2)`. */
@Composable
fun Sym(name: String, style: TextStyle, tint: Color = Color.Unspecified, modifier: Modifier = Modifier, contentDescription: String? = null) {
    val dp = with(LocalDensity.current) { style.fontSize.toDp() }
    Sym(name, dp, tint, modifier, contentDescription)
}

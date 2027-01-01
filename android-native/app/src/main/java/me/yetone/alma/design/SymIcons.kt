// GENERATED FILE - do not edit by hand.
//
// Lucide icons (https://lucide.dev, ISC license, Copyright (c) Lucide
// Contributors) converted to Compose ImageVectors; Sym.kt maps SF Symbol names
// onto them. SF `.fill` variants are composed from the outlines (solid body
// with knocked-out marks). Regenerate with
//   uv run --with shapely python -I android-native/tools/gen_sym_icons.py <lucide-static>/icons <this file>
// (see the script's docstring for the full steps).

package me.yetone.alma.design

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathFillType
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.unit.dp

/** Stroke width in the 24-unit viewport (Lucide draws at 2; SF regular reads thinner). */
internal const val SYM_STROKE = 1.55f

private val Ink = SolidColor(Color.Black)

private inline fun icon(name: String, build: ImageVector.Builder.() -> Unit): ImageVector =
    ImageVector.Builder(
        name = name,
        defaultWidth = 24.dp,
        defaultHeight = 24.dp,
        viewportWidth = 24f,
        viewportHeight = 24f,
    ).apply(build).build()

/** Outline stroke, Lucide style. */
private fun ImageVector.Builder.s(d: String) {
    addPath(addPathNodes(d), stroke = Ink, strokeLineWidth = SYM_STROKE, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round)
}

/** Stroked and filled (Lucide's solid dots). */
private fun ImageVector.Builder.sf(d: String) {
    addPath(addPathNodes(d), fill = Ink, stroke = Ink, strokeLineWidth = SYM_STROKE, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round)
}

/** A see-through fill under the outline (SF's tinted screens): [alpha] of the tint. */
private fun ImageVector.Builder.tint(d: String, alpha: Float) {
    addPath(addPathNodes(d), fill = Ink, fillAlpha = alpha)
}

/** Solid shape; holes are even-odd knock-outs. */
private fun ImageVector.Builder.f(d: String) {
    addPath(addPathNodes(d), fill = Ink, pathFillType = PathFillType.EvenOdd)
}

/** Built lazily, so only the glyphs a screen draws are ever parsed. */
internal object SymIcons {
    /** SF `flame`: Lucide's flame. */
    val GameController: ImageVector by lazy { icon("gamepad-2") { s("M6 11H10M8 9V13M15 12H15.01M18 10H18.01"); s("M17.32 5H6.68A4 4 0 0 0 2.70 8.59C2.69 8.64 2.69 8.69 2.68 8.74C2.60 9.42 2 14.46 2 16A3 3 0 0 0 5 19C6 19 6.5 18.5 7 18L8.41 16.59A2 2 0 0 1 9.83 16H14.17A2 2 0 0 1 15.59 16.59L17 18C17.5 18.5 18 19 19 19A3 3 0 0 0 22 16C22 14.46 21.40 9.42 21.32 8.74C21.31 8.69 21.30 8.64 21.30 8.59A4 4 0 0 0 17.32 5Z") } }
    val Flame: ImageVector by lazy { icon("flame") { s("M8.5 14.5A2.5 2.5 0 0 0 11 12C11 10.62 10.5 10 10 9C8.93 6.86 9.78 4.95 12 3C12.5 5.5 14 7.9 16 9.5C18 11.1 19 13 19 15A7 7 0 1 1 5 15C5 13.85 5.43 12.71 6 12A2.5 2.5 0 0 0 8.5 14.5Z") } }
    /** SF `circle.hexagongrid`: a ring with seven dots in a hexagon (the cookie game). */
    val CircleHexagonGrid: ImageVector by lazy { icon("circle-hexagongrid") { s("M3 12A9 9 0 1 0 21 12A9 9 0 1 0 3 12Z"); sf("M11.10 12.00A0.9 0.9 0 1 0 12.90 12.00A0.9 0.9 0 1 0 11.10 12.00ZM15.08 14.30A0.9 0.9 0 1 0 16.88 14.30A0.9 0.9 0 1 0 15.08 14.30ZM11.10 16.60A0.9 0.9 0 1 0 12.90 16.60A0.9 0.9 0 1 0 11.10 16.60ZM7.12 14.30A0.9 0.9 0 1 0 8.92 14.30A0.9 0.9 0 1 0 7.12 14.30ZM7.12 9.70A0.9 0.9 0 1 0 8.92 9.70A0.9 0.9 0 1 0 7.12 9.70ZM11.10 7.40A0.9 0.9 0 1 0 12.90 7.40A0.9 0.9 0 1 0 11.10 7.40ZM15.08 9.70A0.9 0.9 0 1 0 16.88 9.70A0.9 0.9 0 1 0 15.08 9.70Z") } }
    /** SF `cat`: Lucide's cat (the Catch the Cat game). */
    val Cat: ImageVector by lazy { icon("cat") { s("M12 5C12.67 5 13.35 5.09 14 5.26C15.78 3.26 19.03 2.42 20.42 3C21.82 3.58 20 10 20 10C20.57 11.07 21 12.24 21 13.44C21 17.9 16.97 21 12 21C7.03 21 3 18 3 13.44C3 12.19 3.5 11.04 4 10C4 10 2.11 3.58 3.5 3C4.89 2.42 8.22 3.23 10 5.23A9.04 9.04 0 0 1 12 5Z"); s("M8 14V14.5M16 14V14.5M11.25 16.25H12.75L12 17L11.25 16.25Z") } }
    /** SF `circle.grid.2x2`: four rings in a square. */
    val CircleGrid2x2: ImageVector by lazy { icon("circle-grid-2x2") { s("M3.5 7.5A4 4 0 1 0 11.5 7.5A4 4 0 1 0 3.5 7.5ZM12.5 7.5A4 4 0 1 0 20.5 7.5A4 4 0 1 0 12.5 7.5ZM3.5 16.5A4 4 0 1 0 11.5 16.5A4 4 0 1 0 3.5 16.5ZM12.5 16.5A4 4 0 1 0 20.5 16.5A4 4 0 1 0 12.5 16.5Z") } }
    val X: ImageVector by lazy { icon("x") { s("M18 6L6 18M6 6L18 18") } }
    val CircleX: ImageVector by lazy { icon("circle-x") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM15 9L9 15M9 9L15 15") } }
    val CircleXFill: ImageVector by lazy { icon("CircleXFill") { f("M1.226 12.156L1.285 13.137L1.462 14.245L1.71 15.196L2.098 16.249L2.526 17.133L3.118 18.1L3.8 18.99L4.471 19.709L5.314 20.449L6.112 21.024L7.081 21.587L7.976 21.995L9.037 22.359L9.993 22.586L11.104 22.738L12.087 22.775L13.206 22.707L14.177 22.553L15.262 22.269L16.185 21.929L17.194 21.44L18.033 20.928L18.928 20.252L19.757 19.479L20.406 18.741L21.061 17.83L21.555 16.98L22.021 15.96L22.34 15.03L22.599 13.939L22.732 12.965L22.774 11.844L22.715 10.863L22.538 9.755L22.244 8.66L21.897 7.741L21.401 6.735L20.882 5.9L20.2 5.01L19.529 4.291L18.686 3.551L17.888 2.976L16.919 2.413L16.024 2.005L14.963 1.641L14.007 1.414L12.896 1.262L11.913 1.225L10.794 1.293L9.823 1.447L8.738 1.731L7.815 2.071L6.806 2.56L5.843 3.157L5.063 3.755L4.243 4.521L3.594 5.259L2.939 6.17L2.445 7.02L1.979 8.04L1.66 8.97L1.401 10.061L1.268 11.035ZM8.397 14.397L10.794 12L8.291 9.474L8.164 9.166L8.164 8.834L8.291 8.526L8.526 8.291L8.674 8.212L9 8.147L9.326 8.212L9.474 8.291L12 10.794L14.526 8.291L14.834 8.164L15.166 8.164L15.474 8.291L15.709 8.526L15.788 8.674L15.853 9L15.788 9.326L15.709 9.474L13.206 12L15.709 14.526L15.836 14.834L15.836 15.166L15.709 15.474L15.474 15.709L15.326 15.788L15 15.853L14.674 15.788L14.526 15.709L12 13.206L9.603 15.603L9.326 15.788L9 15.853L8.674 15.788L8.526 15.709L8.291 15.474L8.212 15.326L8.147 15L8.212 14.674Z") } }
    /** SF `checkmark`: measured at `.body.semibold` on iOS 26 as 15 x 14.3pt of
     *  ~2.2pt strokes, its vertex left of centre (Lucide's is wide and flat). */
    val Check: ImageVector by lazy {
        icon("check") { addPath(addPathNodes("M5.1 12.6L9.9 18.4L18.9 5.6"), stroke = Ink, strokeLineWidth = 2.4f, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round) }
    }
    val CircleCheck: ImageVector by lazy { icon("circle-check") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM16 9L10.5 14.5L8 12") } }
    val CircleCheckFill: ImageVector by lazy { icon("CircleCheckFill") { f("M1.226 12.156L1.285 13.137L1.462 14.245L1.71 15.196L2.098 16.249L2.526 17.133L3.118 18.1L3.8 18.99L4.471 19.709L5.314 20.449L6.112 21.024L7.081 21.587L7.976 21.995L9.037 22.359L9.993 22.586L11.104 22.738L12.087 22.775L13.206 22.707L14.177 22.553L15.262 22.269L16.185 21.929L17.194 21.44L18.033 20.928L18.928 20.252L19.757 19.479L20.406 18.741L21.061 17.83L21.555 16.98L22.021 15.96L22.34 15.03L22.599 13.939L22.732 12.965L22.774 11.844L22.715 10.863L22.538 9.755L22.244 8.66L21.897 7.741L21.401 6.735L20.882 5.9L20.2 5.01L19.529 4.291L18.686 3.551L17.888 2.976L16.919 2.413L16.024 2.005L14.963 1.641L14.007 1.414L12.896 1.262L11.913 1.225L10.794 1.293L9.823 1.447L8.738 1.731L7.815 2.071L6.806 2.56L5.843 3.157L5.063 3.755L4.243 4.521L3.594 5.259L2.939 6.17L2.445 7.02L1.979 8.04L1.66 8.97L1.401 10.061L1.268 11.035ZM15.397 8.397L15.674 8.212L16 8.147L16.326 8.212L16.474 8.291L16.709 8.526L16.836 8.834L16.836 9.166L16.709 9.474L11.103 15.103L10.826 15.288L10.5 15.353L10.174 15.288L10.026 15.209L7.397 12.603L7.212 12.326L7.164 12.166L7.164 11.834L7.291 11.526L7.397 11.397L7.674 11.212L8 11.147L8.166 11.164L8.474 11.291L8.603 11.397L10.5 13.294Z") } }
    /** SF `folder`: a tab, a body and the inner flap line (Lucide's has no flap); traced from iOS, 16×13pt at 15pt. */
    /** SF `tray`: an in-tray, sloped sides over a box, a notch in its lip. */
    val Tray: ImageVector by lazy { icon("tray") { s("M2.85 12L6.0 6.4Q6.5 5.45 7.6 5.45L16.4 5.45Q17.5 5.45 18.0 6.4L21.15 12L21.15 16.2A2.35 2.35 0 0 1 18.8 18.55L5.2 18.55A2.35 2.35 0 0 1 2.85 16.2ZM2.85 12L8.6 12Q9.2 12 9.4 12.6A2.7 2.7 0 0 0 14.6 12.6Q14.8 12 15.4 12L21.15 12") } }
    val Folder: ImageVector by lazy { icon("folder") { s("M3.19 15.93L3.19 6.76A1.78 1.78 0 0 1 4.98 4.98L8.07 4.98Q8.79 4.98 9.26 5.57L10.1 6.47L18.66 6.47A2.14 2.14 0 0 1 20.81 8.61L20.81 15.93A2.86 2.86 0 0 1 17.95 18.78L6.05 18.78A2.86 2.86 0 0 1 3.19 15.93ZM5.46 9.14L18.66 9.14") } }
    val FolderFill: ImageVector by lazy { icon("FolderFill") { f("M20.03 20.774L20.464 20.735L21.034 20.575L21.476 20.35L21.825 20.09L22.129 19.779L22.458 19.287L22.629 18.886L22.745 18.404L22.775 18L22.768 7.813L22.691 7.323L22.486 6.768L22.262 6.394L21.94 6.017L21.606 5.738L21.09 5.448L20.677 5.309L20.248 5.237L12.111 5.225L11.722 5.171L11.464 5.058L11.173 4.822L10.142 3.326L9.706 2.869L9.363 2.624L9.126 2.496L8.733 2.344L8.321 2.253L7.93 2.225L4 2.225L3.596 2.255L3.172 2.352L2.768 2.514L2.394 2.738L2.017 3.06L1.738 3.394L1.448 3.91L1.309 4.323L1.232 4.813L1.225 18L1.295 18.618L1.448 19.09L1.738 19.606L2.06 19.983L2.524 20.35L2.91 20.552L3.382 20.705L3.813 20.768Z") } }
    /** SF `folder.badge.plus`: the folder, its top-right corner given to a
     *  solid badge with the plus knocked out of it. */
    val FolderPlus: ImageVector by lazy { icon("folder-badge-plus") {
        s("M15.3 6.47L10.1 6.47L9.26 5.57Q8.79 4.98 8.07 4.98L4.98 4.98A1.78 1.78 0 0 0 3.19 6.76L3.19 15.93A2.86 2.86 0 0 0 6.05 18.78L17.95 18.78A2.86 2.86 0 0 0 20.81 15.93L20.81 14.0M5.46 9.14L14.7 9.14")
        f("M15.9 8.9A4 4 0 1 0 23.9 8.9A4 4 0 1 0 15.9 8.9ZM19.25 6.55L20.55 6.55L20.55 8.25L22.25 8.25L22.25 9.55L20.55 9.55L20.55 11.25L19.25 11.25L19.25 9.55L17.55 9.55L17.55 8.25L19.25 8.25Z")
    } }
    val FolderQuestion: ImageVector by lazy { icon("FolderQuestion") { s("M20 20A2 2 0 0 0 22 18L22 8A2 2 0 0 0 20 6L12.1 6A2 2 0 0 1 10.41 5.1L9.6 3.9A2 2 0 0 0 7.93 3L4 3A2 2 0 0 0 2 5L2 18A2 2 0 0 0 4 20ZM10.254 10.8A1.8 1.8 0 0 1 13.752 11.4C13.752 12.6 11.952 13.2 11.952 13.2M12 15.6L12.006 15.6") } }
    val Wifi: ImageVector by lazy { icon("wifi") { s("M12 20L12.01 20M2 8.82A15 15 0 0 1 22 8.82M5 12.859A10 10 0 0 1 19 12.859M8.5 16.429A5 5 0 0 1 15.5 16.429") } }
    val WifiOff: ImageVector by lazy { icon("wifi-off") { s("M12 20L12.01 20M8.5 16.429A5 5 0 0 1 15.5 16.429M5 12.859A10 10 0 0 1 10.17 10.169M19 12.859A10 10 0 0 0 16.993 11.336M2 8.82A15 15 0 0 1 6.177 6.177M22 8.82A15 15 0 0 0 10.712 5.056M2 2L22 22") } }
    val Plus: ImageVector by lazy { icon("plus") { s("M5 12L19 12M12 5L12 19") } }
    val Hash: ImageVector by lazy { icon("hash") { s("M4 9L20 9M4 15L20 15M10 3L8 21M16 3L14 21") } }
    val Smile: ImageVector by lazy { icon("smile") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM8 14C8 14 9.5 16 12 16C14.5 16 16 14 16 14M9 9L9.01 9M15 9L15.01 9") } }
    val SquarePlus: ImageVector by lazy { icon("square-plus") { s("M5 3L19 3A2 2 0 0 1 21 5L21 19A2 2 0 0 1 19 21L5 21A2 2 0 0 1 3 19L3 5A2 2 0 0 1 5 3ZM8 12L16 12M12 8L12 16") } }
    val Minus: ImageVector by lazy { icon("minus") { s("M5 12L19 12") } }
    /** SF `character.cursor.ibeam`: a capital A, a text cursor beside it. */
    val CharacterCursor: ImageVector by lazy { icon("character.cursor.ibeam") { s("M3.2 18.5L8 5.5L12.8 18.5M5 13.7L11 13.7M17.6 5L17.6 19M15.4 4.2Q17.6 4.2 17.6 5.4Q17.6 4.2 19.8 4.2M15.4 19.8Q17.6 19.8 17.6 18.6Q17.6 19.8 19.8 19.8") } }
    /** SF `cursorarrow`: the Mac's arrow pointer, upright, tip at top left. */
    val CursorArrow: ImageVector by lazy { icon("cursorarrow") { s("M7 3.2L7 18.7L10.6 15.4L13.1 20.8L15.3 19.8L12.9 14.6L17.8 14.4Z") } }
    /** SF `hand.point.up.left`: a hand, its index finger raised (Lucide `pointer`). */
    val HandPointUp: ImageVector by lazy { icon("hand.point.up.left") { s("M22 14A8 8 0 0 1 14 22M18 11L18 10A2 2 0 0 0 14 10M14 10L14 9A2 2 0 0 0 10 9L10 10M10 9.5L10 4A2 2 0 0 0 6 4L6 14M18 11A2 2 0 1 1 22 11L22 14A8 8 0 0 1 14 22L12 22C9.2 22 7.5 21.14 6.01 19.66L2.41 16.06A2 2 0 0 1 5.24 13.24L7 15") } }
    /** SF `timer`: a dial with its crown and one hand. */
    val Timer: ImageVector by lazy { icon("timer") { s("M10 2L14 2M12 14L15 11M4 14A8 8 0 1 0 20 14A8 8 0 1 0 4 14Z") } }
    /** SF `waveform.path.ecg`: a heartbeat trace. */
    val Ecg: ImageVector by lazy { icon("waveform.path.ecg") { s("M2 12L6 12L9 4L15 20L18 12L22 12") } }
    /** SF `point.3.connected.trianglepath.dotted`: three nodes joined in a triangle. */
    val Points3: ImageVector by lazy { icon("point.3.connected.trianglepath.dotted") { s("M12 4.5m-2.2 0a2.2 2.2 0 1 0 4.4 0a2.2 2.2 0 1 0 -4.4 0M4.8 18.5m-2.2 0a2.2 2.2 0 1 0 4.4 0a2.2 2.2 0 1 0 -4.4 0M19.2 18.5m-2.2 0a2.2 2.2 0 1 0 4.4 0a2.2 2.2 0 1 0 -4.4 0M10.6 7.6L10.1 8.6M8.7 11.3L8.2 12.3M6.8 15L6.3 16M13.4 7.6L13.9 8.6M15.3 11.3L15.8 12.3M17.2 15L17.7 16M8.2 18.5L9.2 18.5M11.5 18.5L12.5 18.5M14.8 18.5L15.8 18.5") } }
    /** SF `stop.circle.fill`: a solid disc, a square cut out of it. */
    val CircleStopFill: ImageVector by lazy { icon("stop.circle.fill") { f("M1.5 12A10.5 10.5 0 1 1 22.5 12A10.5 10.5 0 1 1 1.5 12ZM9.4 8.6L9.4 15.4L14.6 15.4Q15.4 15.4 15.4 14.6L15.4 9.4Q15.4 8.6 14.6 8.6Z") } }
    /** SF `bell`: a dome flaring to a flat rim, the clapper under it. */
    val Bell: ImageVector by lazy { icon("bell") { s("M12 3.3L12 4.9M5.0 17.3L19.0 17.3Q17.5 15.9 17.3 13.9L17.1 10.3A5.1 5.1 0 0 0 6.9 10.3L6.7 13.9Q6.5 15.9 5.0 17.3ZM9.8 19.7A2.25 2.25 0 0 0 14.2 19.7") } }
    /** SF `bell.slash`: the bell, struck through from its top left. */
    val BellSlash: ImageVector by lazy { icon("bell.slash") { s("M12 3.3L12 4.9M8.0 6.6A5.1 5.1 0 0 1 17.1 10.3L17.3 13.9Q17.4 15.0 17.9 15.9M15.6 17.3L5.0 17.3Q6.5 15.9 6.7 13.9L6.9 10.3M9.8 19.7A2.25 2.25 0 0 0 14.2 19.7M3.8 3.6L20.2 20.0") } }
    /** SF `pencil`: a slim solid shaft, a sharp tip, and the eraser cap apart from it. */
    val Pencil: ImageVector by lazy { icon("pencil") { f("M3.60 20.40L6.96 18.95L17.71 8.20L15.80 6.29L5.05 17.04ZM18.41 7.50L19.40 6.51A1.35 1.35 0 0 0 17.49 4.60L16.50 5.59Z") } }
    /** SF `pencil.and.outline`: a pencil across an open ring (Markup). */
    val PencilAndOutline: ImageVector by lazy { icon("PencilAndOutline") { s("M16.5 4.21A9 9 0 1 0 18.89 17.79M8.5 15.5L9.3 12.9L18.2 4A1.3 1.3 0 0 1 20 5.8L11.1 14.7Z") } }
    val PencilLine: ImageVector by lazy { icon("pencil-line") { s("M13 21L21 21M15 5L19 9M21.174 6.812A1 1 0 0 0 17.188 2.825L3.842 16.174A2 2 0 0 0 3.342 17.004L2.021 21.356A0.5 0.5 0 0 0 2.644 21.978L6.997 20.658A2 2 0 0 0 7.827 20.161Z") } }
    val PencilOff: ImageVector by lazy { icon("pencil-off") { s("M10 10L3.843 16.162A2 2 0 0 0 3.343 16.995L2.021 21.355A0.5 0.5 0 0 0 2.643 21.979L7.001 20.656A2 2 0 0 0 7.831 20.156L14 13.982M12.829 7.172L17.188 2.826A1 1 0 1 1 21.174 6.812L16.821 11.165M15 5L19 9M2 2L22 22") } }
    val SquarePen: ImageVector by lazy { icon("square-pen") { s("M12 3L5 3A2 2 0 0 0 3 5L3 19A2 2 0 0 0 5 21L19 21A2 2 0 0 0 21 19L21 12M18.375 2.625A1 1 0 0 1 21.375 5.625L12.362 14.639A2 2 0 0 1 11.509 15.144L8.636 15.984A0.5 0.5 0 0 1 8.016 15.364L8.856 12.491A2 2 0 0 1 9.362 11.639Z") } }
    val ChevronRight: ImageVector by lazy { icon("chevron-right") { s("M9 18L15 12L9 6") } }
    val ChevronLeft: ImageVector by lazy { icon("chevron-left") { s("M15 18L9 12L15 6") } }
    val ChevronDown: ImageVector by lazy { icon("chevron-down") { s("M6 9L12 15L18 9") } }
    val ChevronUp: ImageVector by lazy { icon("chevron-up") { s("M18 15L12 9L6 15") } }
    /** SF `link`: two chain links (Lucide link). */
    val Link: ImageVector by lazy { icon("link") { s("M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71") } }
    /** SF's `chevron.left.forwardslash.chevron.right` is wide and flat (30×20pt in a toolbar, measured), not Lucide's square; drawn 1.3× larger with a stroke thinned to match. */
    val CodeXml: ImageVector by lazy { icon("code-xml") { addPath(addPathNodes("M6.6 8L1.5 12L6.6 16M17.4 8L22.5 12L17.4 16M14 5.4L10 18.6"), stroke = Ink, strokeLineWidth = SYM_STROKE / 1.3f, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round) } }
    /** SF `arrow.clockwise.circle`: the clockwise arrow, smaller, in a ring. */
    val RotateCwCircle: ImageVector by lazy { icon("RotateCwCircle") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM16.4 12A4.4 4.4 0 1 1 12 7.6C13.2 7.6 14.4 8.1 15.2 8.9L16.3 10M16.3 7.4L16.3 10L13.7 10") } }
    val RotateCcw: ImageVector by lazy { icon("rotate-ccw") { s("M3 12A9 9 0 1 0 12 3C9.48 3 7.07 4 5.26 5.74L3 8M3 3L3 8L8 8") } }
    val RotateCw: ImageVector by lazy { icon("rotate-cw") { s("M21 12A9 9 0 1 1 12 3C14.52 3 16.93 4 18.74 5.74L21 8M21 3L21 8L16 8") } }
    val Trash: ImageVector by lazy { icon("trash") { s("M10 11L10 17M14 11L14 17M19 6L19 20A2 2 0 0 1 17 22L7 22A2 2 0 0 1 5 20L5 6M3 6L21 6M8 6L8 4A2 2 0 0 1 10 2L14 2A2 2 0 0 1 16 4L16 6") } }
    val Share: ImageVector by lazy { icon("share") { s("M12 2L12 15M16 6L12 2L8 6M4 12L4 20A2 2 0 0 0 6 22L18 22A2 2 0 0 0 20 20L20 12") } }
    /** SF `sparkle`: one solid four-point star, its sides drawn in. */
    val Sparkle: ImageVector by lazy { icon("sparkle") { f("M12 1.8Q13.3 10.7 22.2 12Q13.3 13.3 12 22.2Q10.7 13.3 1.8 12Q10.7 10.7 12 1.8Z") } }
    /** SF `square.stack`: a rounded square, two shorter edges stacked behind it. */
    val SquareStack: ImageVector by lazy { icon("square.stack") { s("M6.5 8.8L17.5 8.8A2 2 0 0 1 19.5 10.8L19.5 19.8A2 2 0 0 1 17.5 21.8L6.5 21.8A2 2 0 0 1 4.5 19.8L4.5 10.8A2 2 0 0 1 6.5 8.8ZM6.3 5.6L17.7 5.6M8.2 2.4L15.8 2.4") } }
    /** SF `sparkles`: three solid four-point stars, traced from the iOS 26 suggestion bar. */
    val Sparkles: ImageVector by lazy { icon("sparkles") { f("M11.67 7.7Q12.84 13.03 18.17 14.2Q12.84 15.37 11.67 20.7Q10.5 15.37 5.17 14.2Q10.5 13.03 11.67 7.7ZM6.08 5.38Q6.64 7.92 9.18 8.48Q6.64 9.04 6.08 11.58Q5.52 9.04 2.98 8.48Q5.52 7.92 6.08 5.38ZM9.96 1.29Q10.36 3.09 12.16 3.49Q10.36 3.89 9.96 5.69Q9.56 3.89 7.76 3.49Q9.56 3.09 9.96 1.29Z") } }
    val SparklesRectangleStack: ImageVector by lazy { icon("SparklesRectangleStack") { f("M6.46 1L18.01 1A0.62 0.62 0 0 1 18.63 1.62L18.63 1.63A0.62 0.62 0 0 1 18.01 2.25L6.46 2.25A0.62 0.62 0 0 1 5.84 1.63L5.84 1.62A0.62 0.62 0 0 1 6.46 1ZM4.43 3.65L19.57 3.65A0.62 0.62 0 0 1 20.19 4.27L20.19 4.28A0.62 0.62 0 0 1 19.57 4.9L4.43 4.9A0.62 0.62 0 0 1 3.81 4.28L3.81 4.27A0.62 0.62 0 0 1 4.43 3.65ZM4.08 6.77L20.08 6.77A2.6 2.6 0 0 1 22.68 9.37L22.68 20.39A2.6 2.6 0 0 1 20.08 22.99L4.08 22.99A2.6 2.6 0 0 1 1.48 20.39L1.48 9.37A2.6 2.6 0 0 1 4.08 6.77ZM4.35 8.48L19.81 8.48A1 1 0 0 1 20.81 9.48L20.81 20.11A1 1 0 0 1 19.81 21.11L4.35 21.11A1 1 0 0 1 3.35 20.11L3.35 9.48A1 1 0 0 1 4.35 8.48ZM12.39 9.73Q12.98 13.66 16.91 14.25Q12.98 14.84 12.39 18.77Q11.8 14.84 7.87 14.25Q11.8 13.66 12.39 9.73ZM8.49 16.44Q8.97 18.14 10.67 18.62Q8.97 19.1 8.49 20.8Q8.01 19.1 6.31 18.62Q8.01 18.14 8.49 16.44Z") } }
    val TriangleAlert: ImageVector by lazy { icon("triangle-alert") { s("M21.73 18L13.73 4A2 2 0 0 0 10.25 4L2.25 18A2 2 0 0 0 4 21L20 21A2 2 0 0 0 21.73 18M12 9L12 13M12 17L12.01 17") } }
    val TriangleAlertFill: ImageVector by lazy { icon("TriangleAlertFill") { f("M14.403 3.615L14.016 3.09L13.754 2.844L13.412 2.604L12.842 2.345L12.436 2.248L12.17 2.217L11.81 2.217L11.396 2.276L11.138 2.345L10.751 2.503L10.226 2.844L9.925 3.133L9.702 3.416L1.577 17.615L1.409 17.961L1.283 18.358L1.213 18.827L1.235 19.393L1.325 19.799L1.5 20.24L1.714 20.598L2.085 21.025L2.41 21.286L2.77 21.496L3.157 21.649L3.563 21.743L3.978 21.775L20.031 21.774L20.669 21.692L21.272 21.465L21.806 21.105L22.07 20.846L22.33 20.504L22.534 20.125L22.633 19.869L22.762 19.238L22.743 18.594L22.664 18.233L22.514 17.83ZM11.147 13L11.164 8.834L11.291 8.526L11.526 8.291L11.834 8.164L12.166 8.164L12.474 8.291L12.603 8.397L12.709 8.526L12.836 8.834L12.836 13.166L12.709 13.474L12.603 13.603L12.326 13.788L12 13.853L11.674 13.788L11.397 13.603L11.212 13.326ZM12.01 17.852L11.674 17.788L11.397 17.603L11.212 17.326L11.147 17L11.212 16.674L11.397 16.397L11.674 16.212L12 16.148L12.336 16.212L12.613 16.397L12.798 16.674L12.863 17L12.798 17.326L12.613 17.603L12.336 17.788Z") } }
    val CircleAlert: ImageVector by lazy { icon("circle-alert") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM12 8L12 12M12 16L12.01 16") } }
    val CircleAlertFill: ImageVector by lazy { icon("CircleAlertFill") { f("M1.226 12.156L1.285 13.137L1.462 14.245L1.71 15.196L2.098 16.249L2.526 17.133L3.118 18.1L3.8 18.99L4.471 19.709L5.314 20.449L6.112 21.024L7.081 21.587L7.976 21.995L9.037 22.359L9.993 22.586L11.104 22.738L12.087 22.775L13.206 22.707L14.177 22.553L15.262 22.269L16.185 21.929L17.194 21.44L18.033 20.928L18.928 20.252L19.757 19.479L20.406 18.741L21.061 17.83L21.555 16.98L22.021 15.96L22.34 15.03L22.599 13.939L22.732 12.965L22.774 11.844L22.715 10.863L22.538 9.755L22.244 8.66L21.897 7.741L21.401 6.735L20.882 5.9L20.2 5.01L19.529 4.291L18.686 3.551L17.888 2.976L16.919 2.413L16.024 2.005L14.963 1.641L14.007 1.414L12.896 1.262L11.913 1.225L10.794 1.293L9.823 1.447L8.738 1.731L7.815 2.071L6.806 2.56L5.843 3.157L5.063 3.755L4.243 4.521L3.594 5.259L2.939 6.17L2.445 7.02L1.979 8.04L1.66 8.97L1.401 10.061L1.268 11.035ZM11.147 12L11.164 7.834L11.291 7.526L11.526 7.291L11.834 7.164L12.166 7.164L12.474 7.291L12.603 7.397L12.709 7.526L12.836 7.834L12.836 12.166L12.709 12.474L12.603 12.603L12.326 12.788L12 12.853L11.674 12.788L11.397 12.603L11.212 12.326ZM12.01 16.852L11.674 16.788L11.397 16.603L11.212 16.326L11.147 16L11.212 15.674L11.397 15.397L11.674 15.212L12 15.148L12.336 15.212L12.613 15.397L12.798 15.674L12.863 16L12.798 16.326L12.613 16.603L12.336 16.788Z") } }
    val MonitorX: ImageVector by lazy { icon("monitor-x") { s("M14.5 12.5L9.5 7.5M9.5 12.5L14.5 7.5M4 3L20 3A2 2 0 0 1 22 5L22 15A2 2 0 0 1 20 17L4 17A2 2 0 0 1 2 15L2 5A2 2 0 0 1 4 3ZM12 17L12 21M8 21L16 21") } }
    /** SF `terminal`: a landscape window (measured 55x43pt at 46pt), prompt top-left. */
    val AppleTerminal: ImageVector by lazy { icon("AppleTerminal") { s("M2.1 6.75A2.5 2.5 0 0 1 4.6 4.25L19.4 4.25A2.5 2.5 0 0 1 21.9 6.75L21.9 17.25A2.5 2.5 0 0 1 19.4 19.75L4.6 19.75A2.5 2.5 0 0 1 2.1 17.25ZM6 7.5L8.5 9L6 10.5M10.5 10.7L13.5 10.7") } }
    val SquareTerminal: ImageVector by lazy { icon("square-terminal") { s("M7 11L9 9L7 7M11 13L15 13M5 3L19 3A2 2 0 0 1 21 5L21 19A2 2 0 0 1 19 21L5 21A2 2 0 0 1 3 19L3 5A2 2 0 0 1 5 3Z") } }
    val CircleStop: ImageVector by lazy { icon("circle-stop") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM10 9L14 9A1 1 0 0 1 15 10L15 14A1 1 0 0 1 14 15L10 15A1 1 0 0 1 9 14L9 10A1 1 0 0 1 10 9Z") } }
    val SquareFill: ImageVector by lazy { icon("SquareFill") { f("M4.813 2.232L4.323 2.309L3.91 2.448L3.394 2.738L3.06 3.017L2.738 3.394L2.514 3.768L2.352 4.172L2.237 4.752L2.232 19.187L2.295 19.618L2.425 20.034L2.619 20.424L2.871 20.779L3.221 21.129L3.768 21.486L4.382 21.705L5 21.775L19.187 21.768L19.618 21.705L20.034 21.575L20.424 21.381L20.779 21.129L21.129 20.779L21.486 20.232L21.705 19.618L21.775 19L21.768 4.813L21.705 4.382L21.575 3.966L21.381 3.576L21.129 3.221L20.779 2.871L20.232 2.514L19.677 2.309L19.187 2.232Z") } }
    val Layers: ImageVector by lazy { icon("layers") { s("M12.83 2.18A2 2 0 0 0 11.17 2.18L2.6 6.08A1 1 0 0 0 2.6 7.91L11.18 11.82A2 2 0 0 0 12.84 11.82L21.42 7.92A1 1 0 0 0 21.42 6.09ZM2 12A1 1 0 0 0 2.58 12.91L11.18 16.82A2 2 0 0 0 12.83 16.82L21.41 12.92A1 1 0 0 0 22 12M2 17A1 1 0 0 0 2.58 17.91L11.18 21.82A2 2 0 0 0 12.83 21.82L21.41 17.92A1 1 0 0 0 22 17") } }
    val LayersSlash: ImageVector by lazy { icon("LayersSlash") { s("M12.83 2.18A2 2 0 0 0 11.17 2.18L2.6 6.08A1 1 0 0 0 2.6 7.91L11.18 11.82A2 2 0 0 0 12.84 11.82L21.42 7.92A1 1 0 0 0 21.42 6.09ZM2 12A1 1 0 0 0 2.58 12.91L11.18 16.82A2 2 0 0 0 12.83 16.82L21.41 12.92A1 1 0 0 0 22 12M2 17A1 1 0 0 0 2.58 17.91L11.18 21.82A2 2 0 0 0 12.83 21.82L21.41 17.92A1 1 0 0 0 22 17M2 2L22 22") } }
    val RectangleSlash: ImageVector by lazy { icon("RectangleSlash") { s("M4 6L20 6A2 2 0 0 1 22 8L22 16A2 2 0 0 1 20 18L4 18A2 2 0 0 1 2 16L2 8A2 2 0 0 1 4 6ZM3 3L21 21") } }
    val Images: ImageVector by lazy { icon("images") { s("M22 11L20.704 9.704A2.4 2.4 0 0 0 17.296 9.704L11 16M4 8A2 2 0 0 0 2 10L2 20A2 2 0 0 0 4 22L14 22A2 2 0 0 0 16 20"); sf("M12 7A1 1 0 1 0 14 7A1 1 0 1 0 12 7Z"); s("M10 2L20 2A2 2 0 0 1 22 4L22 14A2 2 0 0 1 20 16L10 16A2 2 0 0 1 8 14L8 4A2 2 0 0 1 10 2Z") } }
    /** SF `photo.on.rectangle`: a framed photo, its hills solid and a sun,
     *  over a second frame up and left (only its top-left corner shows). */
    val PhotoOnRectangle: ImageVector by lazy { icon("photo-on-rectangle") {
        s("M3.0 16.4L2.9 16.4A2.4 2.4 0 0 1 0.5 14L0.5 4.95A2.4 2.4 0 0 1 2.9 2.55L16.1 2.55A2.4 2.4 0 0 1 18.5 4.95L18.5 5.2")
        s("M7.5 7L20.9 7A2.6 2.6 0 0 1 23.5 9.6L23.5 18.85A2.6 2.6 0 0 1 20.9 21.45L7.5 21.45A2.6 2.6 0 0 1 4.9 18.85L4.9 9.6A2.6 2.6 0 0 1 7.5 7Z")
        f("M4.9 18.4L10.3 14.0L13.4 16.6L18.0 12.2L23.5 17.4L23.5 18.85A2.6 2.6 0 0 1 20.9 21.45L7.5 21.45A2.6 2.6 0 0 1 4.9 18.85Z")
        f("M9.8 11.75A1.9 1.9 0 1 0 13.6 11.75A1.9 1.9 0 1 0 9.8 11.75Z")
    } }
    val Image: ImageVector by lazy { icon("image") { s("M5 3L19 3A2 2 0 0 1 21 5L21 19A2 2 0 0 1 19 21L5 21A2 2 0 0 1 3 19L3 5A2 2 0 0 1 5 3ZM7 9A2 2 0 1 0 11 9A2 2 0 1 0 7 9ZM21 15L17.914 11.914A2 2 0 0 0 15.086 11.914L6 21") } }
    val Users: ImageVector by lazy { icon("users") { s("M16 21L16 19A4 4 0 0 0 12 15L6 15A4 4 0 0 0 2 19L2 21M16 3.128A4 4 0 0 1 16 10.872M22 21L22 19A4 4 0 0 0 19 15.13M5 7A4 4 0 1 0 13 7A4 4 0 1 0 5 7Z") } }
    val CircleUserRound: ImageVector by lazy { icon("circle-user-round") { s("M17.925 20.056A6 6 0 0 0 6.074 20.057M8 11A4 4 0 1 0 16 11A4 4 0 1 0 8 11ZM2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12Z") } }
    val Menu: ImageVector by lazy { icon("menu") { s("M4 5L20 5M4 12L20 12M4 19L20 19") } }
    val Ellipsis: ImageVector by lazy { icon("ellipsis") { s("M11 12A1 1 0 1 0 13 12A1 1 0 1 0 11 12ZM18 12A1 1 0 1 0 20 12A1 1 0 1 0 18 12ZM4 12A1 1 0 1 0 6 12A1 1 0 1 0 4 12Z") } }
    val CircleEllipsis: ImageVector by lazy { icon("CircleEllipsis") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12Z"); f("M5.55 12A1.45 1.45 0 1 0 8.45 12A1.45 1.45 0 1 0 5.55 12ZM10.55 12A1.45 1.45 0 1 0 13.45 12A1.45 1.45 0 1 0 10.55 12ZM15.55 12A1.45 1.45 0 1 0 18.45 12A1.45 1.45 0 1 0 15.55 12Z") } }
    val Clipboard: ImageVector by lazy { icon("clipboard") { s("M9 2L15 2A1 1 0 0 1 16 3L16 5A1 1 0 0 1 15 6L9 6A1 1 0 0 1 8 5L8 3A1 1 0 0 1 9 2ZM16 4L18 4A2 2 0 0 1 20 6L20 20A2 2 0 0 1 18 22L6 22A2 2 0 0 1 4 20L4 6A2 2 0 0 1 6 4L8 4") } }
    /** SF `doc.on.doc`: two dog-eared pages, the back one up and right. */
    val DocOnDoc: ImageVector by lazy { icon("DocOnDoc") { s("M2.5 8.5A1.5 1.5 0 0 1 4 7L10.5 7L14.5 11L14.5 20.5A1.5 1.5 0 0 1 13 22L4 22A1.5 1.5 0 0 1 2.5 20.5ZM10.5 7L10.5 11L14.5 11M9.8 7L9.8 3.5A1.5 1.5 0 0 1 11.3 2L17.8 2L21.8 6L21.8 15.5A1.5 1.5 0 0 1 20.3 17L14.5 17M17.8 2L17.8 6L21.8 6") } }
    val Copy: ImageVector by lazy { icon("copy") { s("M10 8L20 8A2 2 0 0 1 22 10L22 20A2 2 0 0 1 20 22L10 22A2 2 0 0 1 8 20L8 10A2 2 0 0 1 10 8ZM4 16C2.9 16 2 15.1 2 14L2 4C2 2.9 2.9 2 4 2L14 2C15.1 2 16 2.9 16 4") } }
    val File: ImageVector by lazy { icon("file") { s("M6 22A2 2 0 0 1 4 20L4 4A2 2 0 0 1 6 2L14 2A2.4 2.4 0 0 1 15.704 2.706L19.292 6.294A2.4 2.4 0 0 1 20 8L20 20A2 2 0 0 1 18 22ZM14 2L14 7A1 1 0 0 0 15 8L20 8") } }
    val FilePlus: ImageVector by lazy { icon("file-plus") { s("M6 22A2 2 0 0 1 4 20L4 4A2 2 0 0 1 6 2L14 2A2.4 2.4 0 0 1 15.704 2.706L19.292 6.294A2.4 2.4 0 0 1 20 8L20 20A2 2 0 0 1 18 22ZM14 2L14 7A1 1 0 0 0 15 8L20 8M9 15L15 15M12 18L12 12") } }
    val FileText: ImageVector by lazy { icon("file-text") { s("M6 22A2 2 0 0 1 4 20L4 4A2 2 0 0 1 6 2L14 2A2.4 2.4 0 0 1 15.704 2.706L19.292 6.294A2.4 2.4 0 0 1 20 8L20 20A2 2 0 0 1 18 22ZM14 2L14 7A1 1 0 0 0 15 8L20 8M10 9L8 9M16 13L8 13M16 17L8 17") } }
    val FileImage: ImageVector by lazy { icon("file-image") { s("M6 22A2 2 0 0 1 4 20L4 4A2 2 0 0 1 6 2L14 2A2.4 2.4 0 0 1 15.704 2.706L19.292 6.294A2.4 2.4 0 0 1 20 8L20 20A2 2 0 0 1 18 22ZM14 2L14 7A1 1 0 0 0 15 8L20 8M8 12A2 2 0 1 0 12 12A2 2 0 1 0 8 12ZM20 17L18.704 15.704A2.41 2.41 0 0 0 15.296 15.704L9 22") } }
    val FileArchive: ImageVector by lazy { icon("file-archive") { s("M13.659 22L18 22A2 2 0 0 0 20 20L20 8A2.4 2.4 0 0 0 19.294 6.294L15.706 2.706A2.4 2.4 0 0 0 14 2L6 2A2 2 0 0 0 4 4L4 15.5M14 2L14 7A1 1 0 0 0 15 8L20 8M8 12L8 11M8 18L8 16M8 7L8 6M6 20A2 2 0 1 0 10 20A2 2 0 1 0 6 20Z") } }
    // SF doc.questionmark: a plain rounded page (no folded corner), a "?"
    // over two text lines. Traced from the iOS 26 render.
    val FileQuestion: ImageVector by lazy { icon("doc-questionmark") { s("M7.7 2.76L16.3 2.76A2.62 2.62 0 0 1 18.93 5.38L18.93 18.62A2.62 2.62 0 0 1 16.3 21.24L7.7 21.24A2.62 2.62 0 0 1 5.07 18.62L5.07 5.38A2.62 2.62 0 0 1 7.7 2.76ZM10.32 7.49A1.68 1.68 0 0 1 13.68 7.49C13.68 8.64 12 8.85 12 10M12 11.74L12 11.74M8.75 14.31L15.25 14.31M8.75 17.04L11.58 17.04") } }
    // SF person.2: two heads over two domed shoulders, the back one cut off
    // where the front one starts. Traced from the iOS 26 toolbar render
    // (30pt wide at the toolbar size); SF's stroke there reads ~1.4pt.
    val Person2: ImageVector by lazy {
        icon("person-2") {
            addPath(
                addPathNodes("M6.62 5.62A2.92 2.92 0 1 0 6.62 11.46A2.92 2.92 0 1 0 6.62 5.62ZM16.23 5.23A3.08 3.08 0 1 0 16.23 11.39A3.08 3.08 0 1 0 16.23 5.23ZM10.35 18.54L22.5 18.54Q23 18.54 23 18.04A6.575 4.35 0 0 0 9.85 18.04Q9.85 18.54 10.35 18.54ZM8.15 18.54L1.5 18.54Q1 18.54 1 18.04A4.85 4.35 0 0 1 8.92 14.67"),
                stroke = Ink, strokeLineWidth = 1.1f, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round,
            )
        }
    }
    /** The toolbar back chevron: iOS draws it a weight heavier than body glyphs. */
    val ChevronLeftBold: ImageVector by lazy {
        icon("chevron-left-bold") { addPath(addPathNodes("M15 18L9 12L15 6"), stroke = Ink, strokeLineWidth = 1.75f, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round) }
    }
    val Delete: ImageVector by lazy { icon("delete") { s("M10 5A2 2 0 0 0 8.656 5.519L2.328 11.259A1 1 0 0 0 2.328 12.74L8.656 18.481A2 2 0 0 0 10 19L20 19A2 2 0 0 0 22 17L22 7A2 2 0 0 0 20 5ZM12 9L18 15M18 9L12 15") } }
    val ArrowUpDown: ImageVector by lazy { icon("arrow-up-down") { s("M21 16L17 20L13 16M17 20L17 4M3 8L7 4L11 8M7 4L7 20") } }
    val ArrowUp: ImageVector by lazy { icon("arrow-up") { s("M5 12L12 5L19 12M12 19L12 5") } }
    /** The send button's arrow (`arrow.up` at `.body.bold`): measured on iOS 26 as
     *  13.3pt wide, 16pt tall, strokes 2.67pt. */
    val ArrowUpBold: ImageVector by lazy {
        icon("arrow-up-bold") { addPath(addPathNodes("M6.4 10.6L12 5L17.6 10.6M12 19L12 5"), stroke = Ink, strokeLineWidth = 2.8f, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round) }
    }
    val ArrowDown: ImageVector by lazy { icon("arrow-down") { s("M12 5L12 19M19 12L12 19L5 12") } }
    val ArrowLeft: ImageVector by lazy { icon("arrow-left") { s("M12 19L5 12L12 5M19 12L5 12") } }
    val ArrowRight: ImageVector by lazy { icon("arrow-right") { s("M5 12L19 12M12 5L19 12L12 19") } }
    val CircleArrowUpFill: ImageVector by lazy { icon("CircleArrowUpFill") { f("M1.226 12.156L1.285 13.137L1.462 14.245L1.71 15.196L2.098 16.249L2.526 17.133L3.118 18.1L3.8 18.99L4.471 19.709L5.314 20.449L6.112 21.024L7.081 21.587L7.976 21.995L9.037 22.359L9.993 22.586L11.104 22.738L12.087 22.775L13.206 22.707L14.177 22.553L15.262 22.269L16.185 21.929L17.194 21.44L18.033 20.928L18.928 20.252L19.757 19.479L20.406 18.741L21.061 17.83L21.555 16.98L22.021 15.96L22.34 15.03L22.599 13.939L22.732 12.965L22.774 11.844L22.715 10.863L22.538 9.755L22.244 8.66L21.897 7.741L21.401 6.735L20.882 5.9L20.2 5.01L19.529 4.291L18.686 3.551L17.888 2.976L16.919 2.413L16.024 2.005L14.963 1.641L14.007 1.414L12.896 1.262L11.913 1.225L10.794 1.293L9.823 1.447L8.738 1.731L7.815 2.071L6.806 2.56L5.843 3.157L5.063 3.755L4.243 4.521L3.594 5.259L2.939 6.17L2.445 7.02L1.979 8.04L1.66 8.97L1.401 10.061L1.268 11.035ZM12.603 7.397L16.603 11.397L16.788 11.674L16.852 12L16.836 12.166L16.709 12.474L16.474 12.709L16.326 12.788L16 12.853L15.674 12.788L15.397 12.603L12.853 10.058L12.836 16.166L12.709 16.474L12.603 16.603L12.326 16.788L12 16.852L11.674 16.788L11.397 16.603L11.291 16.474L11.164 16.166L11.147 10.058L8.603 12.603L8.326 12.788L8 12.853L7.674 12.788L7.526 12.709L7.291 12.474L7.164 12.166L7.147 12L7.212 11.674L7.397 11.397L11.397 7.397L11.674 7.212L12 7.147L12.326 7.212Z") } }
    /** SF `arrow.down.circle.fill`: [CircleArrowUpFill] mirrored top to bottom. */
    val CircleArrowDownFill: ImageVector by lazy { icon("CircleArrowDownFill") { f("M1.226 11.844L1.285 10.863L1.462 9.755L1.71 8.804L2.098 7.751L2.526 6.867L3.118 5.9L3.8 5.01L4.471 4.291L5.314 3.551L6.112 2.976L7.081 2.413L7.976 2.005L9.037 1.641L9.993 1.414L11.104 1.262L12.087 1.225L13.206 1.293L14.177 1.447L15.262 1.731L16.185 2.071L17.194 2.56L18.033 3.072L18.928 3.748L19.757 4.521L20.406 5.259L21.061 6.17L21.555 7.02L22.021 8.04L22.34 8.97L22.599 10.061L22.732 11.035L22.774 12.156L22.715 13.137L22.538 14.245L22.244 15.34L21.897 16.259L21.401 17.265L20.882 18.1L20.2 18.99L19.529 19.709L18.686 20.449L17.888 21.024L16.919 21.587L16.024 21.995L14.963 22.359L14.007 22.586L12.896 22.738L11.913 22.775L10.794 22.707L9.823 22.553L8.738 22.269L7.815 21.929L6.806 21.44L5.843 20.843L5.063 20.245L4.243 19.479L3.594 18.741L2.939 17.83L2.445 16.98L1.979 15.96L1.66 15.03L1.401 13.939L1.268 12.965ZM12.603 16.603L16.603 12.603L16.788 12.326L16.852 12L16.836 11.834L16.709 11.526L16.474 11.291L16.326 11.212L16 11.147L15.674 11.212L15.397 11.397L12.853 13.942L12.836 7.834L12.709 7.526L12.603 7.397L12.326 7.212L12 7.148L11.674 7.212L11.397 7.397L11.291 7.526L11.164 7.834L11.147 13.942L8.603 11.397L8.326 11.212L8 11.147L7.674 11.212L7.526 11.291L7.291 11.526L7.164 11.834L7.147 12L7.212 12.326L7.397 12.603L11.397 16.603L11.674 16.788L12 16.853L12.326 16.788Z") } }
    val ArrowUpRight: ImageVector by lazy { icon("arrow-up-right") { s("M7 7L17 7L17 17M7 17L17 7") } }
    val Redo2: ImageVector by lazy { icon("redo-2") { s("M15 14L20 9L15 4M20 9L9.5 9A5.5 5.5 0 0 0 4 14.5A5.5 5.5 0 0 0 9.5 20L13 20") } }
    val Reply: ImageVector by lazy { icon("reply") { s("M9 17L4 12L9 7M20 18L20 16A4 4 0 0 0 16 12L4 12") } }
    val Undo2: ImageVector by lazy { icon("undo-2") { s("M9 14L4 9L9 4M4 9L14.5 9A5.5 5.5 0 0 1 20 14.5A5.5 5.5 0 0 1 14.5 20L11 20") } }
    val Maximize2: ImageVector by lazy { icon("maximize-2") { s("M15 3L21 3L21 9M21 3L14 10M3 21L10 14M9 21L3 21L3 15") } }
    val AudioWaveform: ImageVector by lazy { icon("audio-waveform") { s("M2 13A2 2 0 0 0 4 11L4 7A2 2 0 0 1 8 7L8 20A2 2 0 0 0 12 20L12 4A2 2 0 0 1 16 4L16 17A2 2 0 0 0 20 17L20 13A2 2 0 0 1 22 11") } }
    val Quote: ImageVector by lazy { icon("quote") { s("M16 3A2 2 0 0 0 14 5L14 11A2 2 0 0 0 16 13A1 1 0 0 1 17 14L17 15A2 2 0 0 1 15 17A1 1 0 0 0 14 18L14 20A1 1 0 0 0 15 21A6 6 0 0 0 21 15L21 5A2 2 0 0 0 19 3ZM5 3A2 2 0 0 0 3 5L3 11A2 2 0 0 0 5 13A1 1 0 0 1 6 14L6 15A2 2 0 0 1 4 17A1 1 0 0 0 3 18L3 20A1 1 0 0 0 4 21A6 6 0 0 0 10 15L10 5A2 2 0 0 0 8 3Z") } }
    val TextQuote: ImageVector by lazy { icon("text-quote") { s("M17 5L3 5M21 12L8 12M21 19L8 19M3 12L3 19") } }
    val ListIndentIncrease: ImageVector by lazy { icon("list-indent-increase") { s("M21 5L11 5M21 12L11 12M21 19L11 19M3 8L7 12L3 16") } }
    val MessageSquareText: ImageVector by lazy { icon("message-square-text") { s("M22 17A2 2 0 0 1 20 19L6.828 19A2 2 0 0 0 5.414 19.586L3.212 21.788A0.71 0.71 0 0 1 2 21.286L2 5A2 2 0 0 1 4 3L20 3A2 2 0 0 1 22 5ZM7 11L17 11M7 15L13 15M7 7L15 7") } }
    val MessageSquareTextFill: ImageVector by lazy { icon("MessageSquareTextFill") { f("M22.774 4.97L22.735 4.536L22.575 3.966L22.35 3.524L21.983 3.06L21.606 2.738L21.232 2.514L20.828 2.352L20.248 2.237L3.97 2.226L3.536 2.265L3.114 2.371L2.576 2.619L2.221 2.871L1.871 3.221L1.514 3.768L1.309 4.323L1.226 4.97L1.225 21.286L1.246 21.52L1.329 21.826L1.574 22.24L1.928 22.546L2.372 22.73L2.839 22.763L3.305 22.644L3.58 22.487L3.76 22.336L6.033 20.069L6.36 19.869L6.637 19.791L20.187 19.768L20.618 19.705L21.034 19.575L21.424 19.381L21.779 19.129L22.129 18.779L22.458 18.287L22.691 17.677L22.768 17.187ZM15 7.853L6.834 7.836L6.526 7.709L6.291 7.474L6.164 7.166L6.164 6.834L6.212 6.674L6.397 6.397L6.674 6.212L7 6.147L15.166 6.164L15.474 6.291L15.603 6.397L15.788 6.674L15.853 7L15.788 7.326L15.603 7.603L15.326 7.788ZM17.166 11.836L7 11.853L6.674 11.788L6.397 11.603L6.212 11.326L6.147 11L6.212 10.674L6.397 10.397L6.674 10.212L7 10.147L17 10.147L17.326 10.212L17.474 10.291L17.709 10.526L17.836 10.834L17.836 11.166L17.709 11.474L17.474 11.709ZM13.166 15.836L6.834 15.836L6.526 15.709L6.291 15.474L6.164 15.166L6.164 14.834L6.291 14.526L6.526 14.291L6.674 14.212L7 14.147L13.166 14.164L13.474 14.291L13.603 14.397L13.788 14.674L13.853 15L13.788 15.326L13.603 15.603L13.474 15.709Z") } }
    val TextAlignStart: ImageVector by lazy { icon("text-align-start") { s("M21 5L3 5M15 12L3 12M17 19L3 19") } }
    val TextAlignJustify: ImageVector by lazy { icon("text-align-justify") { s("M3 5L21 5M3 12L21 12M3 19L21 19") } }
    val Star: ImageVector by lazy { icon("star") { s("M11.525 2.295A0.53 0.53 0 0 1 12.475 2.295L14.785 6.974A2.123 2.123 0 0 0 16.38 8.134L21.546 8.89A0.53 0.53 0 0 1 21.84 9.794L18.104 13.432A2.123 2.123 0 0 0 17.493 15.31L18.375 20.45A0.53 0.53 0 0 1 17.604 21.01L12.986 18.582A2.122 2.122 0 0 0 11.013 18.582L6.396 21.01A0.53 0.53 0 0 1 5.626 20.45L6.507 15.311A2.122 2.122 0 0 0 5.896 13.432L2.16 9.795A0.53 0.53 0 0 1 2.454 8.889L7.619 8.134A2.122 2.122 0 0 0 9.216 6.974Z") } }
    val StarFill: ImageVector by lazy { icon("StarFill") { f("M8.527 6.618L8.359 6.883L8.145 7.093L7.89 7.251L7.606 7.348L2.342 8.122L2.064 8.198L1.706 8.405L1.531 8.578L1.367 8.819L1.239 9.213L1.23 9.505L1.271 9.748L1.373 10.021L1.54 10.26L5.345 13.977L5.545 14.22L5.711 14.584L5.76 14.88L5.741 15.194L4.862 20.319L4.857 20.73L4.935 21.011L5.045 21.231L5.316 21.542L5.672 21.752L6.075 21.841L6.486 21.798L6.757 21.696L11.361 19.275L11.653 19.16L12.05 19.115L12.346 19.16L12.638 19.275L17.353 21.743L17.632 21.828L18.047 21.833L18.328 21.753L18.548 21.642L18.778 21.463L19.02 21.126L19.144 20.73L19.15 20.438L18.259 15.193L18.24 14.88L18.29 14.584L18.455 14.22L18.655 13.977L22.381 10.349L22.562 10.122L22.728 9.745L22.768 9.503L22.731 9.093L22.567 8.715L22.293 8.407L22.051 8.246L21.777 8.15L16.507 7.369L16.203 7.29L15.937 7.152L15.642 6.883L15.473 6.618L13.106 1.846L12.93 1.615L12.703 1.435L12.485 1.323L12.206 1.242L11.794 1.242L11.402 1.37L11.07 1.615L10.894 1.846Z") } }
    val Compass: ImageVector by lazy { icon("compass") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM16.24 7.76L14.436 13.171A2 2 0 0 1 13.171 14.436L7.76 16.24L9.564 10.829A2 2 0 0 1 10.829 9.564Z") } }
    val Globe: ImageVector by lazy { icon("globe") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM12 2A14.5 14.5 0 0 0 12 22A14.5 14.5 0 0 0 12 2M2 12L22 12") } }
    val CornerDownLeft: ImageVector by lazy { icon("corner-down-left") { s("M20 4L20 11A4 4 0 0 1 16 15L4 15M9 10L4 15L9 20") } }
    val FoldVertical: ImageVector by lazy { icon("fold-vertical") { s("M12 22L12 16M12 8L12 2M4 12L2 12M10 12L8 12M16 12L14 12M22 12L20 12M15 19L12 16L9 19M15 5L12 8L9 5") } }
    val TextSearch: ImageVector by lazy { icon("text-search") { s("M21 5L3 5M10 12L3 12M10 19L3 19M14 15A3 3 0 1 0 20 15A3 3 0 1 0 14 15ZM21 19L19.1 17.1") } }
    val Search: ImageVector by lazy { icon("search") { s("M21 21L16.66 16.66M3 11A8 8 0 1 0 19 11A8 8 0 1 0 3 11Z") } }
    val ScanQrCode: ImageVector by lazy { icon("scan-qr-code") { s("M17 12L17 16A1 1 0 0 1 16 17L12 17M17 3L19 3A2 2 0 0 1 21 5L21 7M17 8L17 7M21 17L21 19A2 2 0 0 1 19 21L17 21M3 7L3 5A2 2 0 0 1 5 3L7 3M7 17L7.01 17M7 21L5 21A2 2 0 0 1 3 19L3 17M8 7L11 7A1 1 0 0 1 12 8L12 11A1 1 0 0 1 11 12L8 12A1 1 0 0 1 7 11L7 8A1 1 0 0 1 8 7Z") } }
    val CirclePause: ImageVector by lazy { icon("circle-pause") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM10 15L10 9M14 15L14 9") } }
    val CirclePauseFill: ImageVector by lazy { icon("CirclePauseFill") { f("M1.226 12.156L1.285 13.137L1.462 14.245L1.71 15.196L2.098 16.249L2.526 17.133L3.118 18.1L3.8 18.99L4.471 19.709L5.314 20.449L6.112 21.024L7.081 21.587L7.976 21.995L9.037 22.359L9.993 22.586L11.104 22.738L12.087 22.775L13.206 22.707L14.177 22.553L15.262 22.269L16.185 21.929L17.194 21.44L18.033 20.928L18.928 20.252L19.757 19.479L20.406 18.741L21.061 17.83L21.555 16.98L22.021 15.96L22.34 15.03L22.599 13.939L22.732 12.965L22.774 11.844L22.715 10.863L22.538 9.755L22.244 8.66L21.897 7.741L21.401 6.735L20.882 5.9L20.2 5.01L19.529 4.291L18.686 3.551L17.888 2.976L16.919 2.413L16.024 2.005L14.963 1.641L14.007 1.414L12.896 1.262L11.913 1.225L10.794 1.293L9.823 1.447L8.738 1.731L7.815 2.071L6.806 2.56L5.843 3.157L5.063 3.755L4.243 4.521L3.594 5.259L2.939 6.17L2.445 7.02L1.979 8.04L1.66 8.97L1.401 10.061L1.268 11.035ZM10.853 9L10.836 15.166L10.709 15.474L10.474 15.709L10.166 15.836L9.834 15.836L9.526 15.709L9.397 15.603L9.212 15.326L9.147 15L9.164 8.834L9.291 8.526L9.397 8.397L9.674 8.212L10 8.147L10.326 8.212L10.603 8.397L10.788 8.674ZM14.853 9L14.836 15.166L14.709 15.474L14.474 15.709L14.166 15.836L13.834 15.836L13.526 15.709L13.397 15.603L13.212 15.326L13.147 15L13.164 8.834L13.291 8.526L13.397 8.397L13.674 8.212L14 8.147L14.326 8.212L14.603 8.397L14.788 8.674Z") } }
    val Send: ImageVector by lazy { icon("send") { s("M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11zM21.854 2.147l-10.94 10.939") } }
    val RefreshCw: ImageVector by lazy { icon("refresh-cw") { s("M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8M21 3v5h-5M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16M8 16H3v5") } }
    val SendFill: ImageVector by lazy { icon("SendFill") { f("M13.946 22.21L14.206 22.493L14.402 22.622L14.65 22.726L15.033 22.774L15.412 22.706L15.754 22.528L16.027 22.255L16.16 22.021L22.706 2.913L22.777 2.523L22.698 2.061L22.69 2.313L22.642 2.473L22.457 2.75L11.517 13.689L11.24 13.874L11.08 13.922L10.748 13.922L10.533 13.845L10.643 14.057L13.817 21.974ZM21.942 1.303L21.477 1.223L21.087 1.294L2.087 7.794L1.845 7.911L1.656 8.049L1.472 8.246L1.34 8.48L1.264 8.701L1.226 8.967L1.251 9.235L1.315 9.46L1.435 9.701L1.608 9.906L1.79 10.054L2.026 10.183L9.941 13.358L10.156 13.467L10.078 13.252L10.078 12.92L10.126 12.76L10.311 12.483L21.251 1.544L21.528 1.359L21.688 1.311Z") } }
    val HandFill: ImageVector by lazy { icon("HandFill") { f("M14.648 3.172L14.486 2.768L14.262 2.394L13.983 2.06L13.606 1.738L13.09 1.448L12.677 1.309L12.187 1.232L11.752 1.237L11.323 1.309L10.91 1.448L10.524 1.65L10.175 1.91L9.871 2.221L9.619 2.576L9.425 2.966L9.265 3.531L8.886 3.371L8.464 3.265L8.187 3.232L7.752 3.237L7.323 3.309L6.966 3.425L6.576 3.619L6.221 3.871L5.871 4.221L5.619 4.576L5.371 5.114L5.255 5.596L5.225 6L5.225 12.285L4.693 12.063L4.072 11.951L3.44 11.982L2.833 12.156L2.28 12.463L1.812 12.887L1.451 13.405L1.217 13.992L1.159 14.256L1.12 14.676L1.138 15.039L1.218 15.453L1.36 15.85L1.482 16.091L1.862 16.608L5.565 20.309L6.326 20.979L7.032 21.483L7.667 21.846L8.349 22.155L9.081 22.403L10.044 22.621L11.075 22.743L11.814 22.774L14.339 22.768L15.166 22.697L15.983 22.548L16.782 22.322L17.556 22.022L18.429 21.575L19.259 21.025L19.91 20.486L20.607 19.775L21.219 18.989L21.73 18.152L22.151 17.249L22.426 16.451L22.673 15.331L22.768 14.339L22.775 8L22.695 7.339L22.584 6.99L22.4 6.608L22.122 6.212L21.706 5.812L21.299 5.548L20.764 5.333L20.289 5.24L19.711 5.24L19.236 5.333L18.735 5.532L18.629 5.114L18.486 4.768L18.129 4.221L17.655 3.773L17.09 3.448L16.618 3.295L15.97 3.226L15.323 3.309L14.735 3.531ZM13.45 10L13.45 4.3L13.492 4.09L13.611 3.911L13.79 3.792L14 3.75L14.21 3.792L14.389 3.911L14.508 4.09L14.55 4.3L14.55 10L14.508 10.21L14.389 10.389L14.21 10.508L14 10.55L13.79 10.508L13.611 10.389L13.492 10.21ZM9.461 10.607L9.45 4.3L9.492 4.09L9.611 3.911L9.79 3.792L10 3.75L10.21 3.792L10.389 3.911L10.508 4.09L10.55 4.3L10.55 10.5L10.508 10.71L10.389 10.889L10.21 11.008L10 11.05L9.79 11.008L9.694 10.957L9.543 10.806ZM17.461 11.107L17.461 6.193L17.543 5.994L17.694 5.843L17.893 5.761L18.107 5.761L18.21 5.792L18.389 5.911L18.508 6.09L18.55 6.3L18.539 11.107L18.508 11.21L18.389 11.389L18.21 11.508L18 11.55L17.79 11.508L17.611 11.389L17.492 11.21Z") } }
    val Settings: ImageVector by lazy { icon("settings") { s("M9.671 4.136A2.34 2.34 0 0 1 14.33 4.136A2.34 2.34 0 0 0 17.649 6.051A2.34 2.34 0 0 1 19.979 10.084A2.34 2.34 0 0 0 19.979 13.915A2.34 2.34 0 0 1 17.649 17.948A2.34 2.34 0 0 0 14.33 19.863A2.34 2.34 0 0 1 9.671 19.863A2.34 2.34 0 0 0 6.351 17.948A2.34 2.34 0 0 1 4.021 13.915A2.34 2.34 0 0 0 4.021 10.084A2.34 2.34 0 0 1 6.35 6.051A2.34 2.34 0 0 0 9.669 4.136M9 12A3 3 0 1 0 15 12A3 3 0 1 0 9 12Z") } }
    val Cpu: ImageVector by lazy { icon("cpu") { s("M12 20L12 22M12 2L12 4M17 20L17 22M17 2L17 4M2 12L4 12M2 17L4 17M2 7L4 7M20 12L22 12M20 17L22 17M20 7L22 7M7 20L7 22M7 2L7 4M6 4L18 4A2 2 0 0 1 20 6L20 18A2 2 0 0 1 18 20L6 20A2 2 0 0 1 4 18L4 6A2 2 0 0 1 6 4ZM9 8L15 8A1 1 0 0 1 16 9L16 15A1 1 0 0 1 15 16L9 16A1 1 0 0 1 8 15L8 9A1 1 0 0 1 9 8Z") } }
    val Clock: ImageVector by lazy { icon("clock") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM12 6L12 12L16 14") } }
    val Calendar: ImageVector by lazy { icon("calendar") { s("M8 2L8 5M16 2L16 5M5 3L19 3A2 2 0 0 1 21 5L21 19A2 2 0 0 1 19 21L5 21A2 2 0 0 1 3 19L3 5A2 2 0 0 1 5 3ZM3 9L21 9") } }
    val TextCursorInput: ImageVector by lazy { icon("text-cursor-input") { s("M12 20L11 20A2 2 0 0 1 9 18A2 2 0 0 1 7 20L6 20M13 8L20 8A2 2 0 0 1 22 10L22 14A2 2 0 0 1 20 16L13 16M5 16L4 16A2 2 0 0 1 2 14L2 10A2 2 0 0 1 4 8L5 8M6 4L7 4A2 2 0 0 1 9 6A2 2 0 0 1 11 4L12 4M9 6L9 18") } }
    val Camera: ImageVector by lazy { icon("camera") { s("M13.997 4A2 2 0 0 1 15.757 5.05L16.243 5.95A2 2 0 0 0 18.003 7L20 7A2 2 0 0 1 22 9L22 18A2 2 0 0 1 20 20L4 20A2 2 0 0 1 2 18L2 9A2 2 0 0 1 4 7L5.997 7A2 2 0 0 0 7.756 5.952L8.245 5.048A2 2 0 0 1 10.004 4ZM9 13A3 3 0 1 0 15 13A3 3 0 1 0 9 13Z") } }
    val CameraFill: ImageVector by lazy { icon("CameraFill") { f("M9.974 3.226L9.55 3.263L8.993 3.416L8.609 3.601L8.213 3.881L7.91 4.179L7.689 4.471L6.972 5.741L6.777 5.944L6.541 6.097L6.277 6.192L6.091 6.221L3.813 6.232L3.382 6.295L3.114 6.371L2.576 6.619L2.175 6.91L1.773 7.345L1.514 7.768L1.309 8.323L1.226 8.97L1.225 18L1.255 18.404L1.352 18.828L1.514 19.232L1.738 19.606L2.175 20.09L2.713 20.458L3.323 20.691L3.97 20.774L20.03 20.774L20.464 20.735L20.886 20.629L21.287 20.458L21.606 20.262L22.09 19.825L22.458 19.287L22.691 18.677L22.768 18.187L22.768 8.813L22.735 8.536L22.629 8.114L22.486 7.768L22.262 7.394L21.983 7.06L21.606 6.738L21.09 6.448L20.677 6.309L20.03 6.226L17.909 6.221L17.633 6.167L17.458 6.097L17.222 5.943L17.027 5.74L16.346 4.524L16.053 4.137L15.573 3.716L15.205 3.502L14.865 3.365L14.451 3.263L14.027 3.226ZM8.152 12.826L8.265 12.055L8.532 11.323L8.851 10.782L9.362 10.193L9.944 9.742L10.642 9.395L11.395 9.195L12.174 9.152L12.945 9.265L13.677 9.532L14.341 9.941L14.807 10.362L15.281 10.981L15.605 11.642L15.805 12.395L15.848 13.174L15.735 13.945L15.468 14.677L15.149 15.218L14.638 15.807L14.019 16.281L13.318 16.62L12.562 16.811L11.826 16.848L11.055 16.735L10.323 16.468L9.659 16.059L9.193 15.638L8.719 15.019L8.395 14.358L8.195 13.605ZM9.856 13.109L9.921 13.538L10.027 13.847L10.238 14.227L10.521 14.556L10.864 14.822L11.254 15.014L11.675 15.122L12.109 15.144L12.538 15.079L12.946 14.928L13.314 14.698L13.629 14.399L13.877 14.042L14.049 13.643L14.136 13.217L14.144 12.891L14.079 12.462L13.928 12.054L13.698 11.686L13.479 11.444L13.136 11.178L12.746 10.986L12.325 10.878L11.891 10.856L11.568 10.897L11.153 11.027L10.773 11.238L10.444 11.521L10.178 11.864L9.986 12.254L9.878 12.675Z") } }
    val MessageCircle: ImageVector by lazy { icon("message-circle") { s("M2.992 16.342A2 2 0 0 1 3.086 17.509L2.021 20.799A1 1 0 0 0 3.257 21.967L6.67 20.969A2 2 0 0 1 7.769 21.061A10 10 0 1 0 2.992 16.342") } }
    /** SF `bubble.left.fill`: [MessageCircle] filled. */
    val MessageCircleFill: ImageVector by lazy { icon("MessageCircleFill") { sf("M2.992 16.342A2 2 0 0 1 3.086 17.509L2.021 20.799A1 1 0 0 0 3.257 21.967L6.67 20.969A2 2 0 0 1 7.769 21.061A10 10 0 1 0 2.992 16.342Z") } }
    val MessagesSquare: ImageVector by lazy { icon("messages-square") { s("M16 10A2 2 0 0 1 14 12L6.828 12A2 2 0 0 0 5.414 12.586L3.212 14.788A0.71 0.71 0 0 1 2 14.286L2 4A2 2 0 0 1 4 2L14 2A2 2 0 0 1 16 4ZM20 9A2 2 0 0 1 22 11L22 21.286A0.71 0.71 0 0 1 20.788 21.788L18.586 19.586A2 2 0 0 0 17.172 19L10 19A2 2 0 0 1 8 17L8 16") } }
    val AtSign: ImageVector by lazy { icon("at-sign") { s("M8 12A4 4 0 1 0 16 12A4 4 0 1 0 8 12ZM16 8L16 13A3 3 0 0 0 22 13L22 12A10 10 0 1 0 18 20") } }
    /** `display.2`: a second monitor behind the first. */
    val Monitors: ImageVector by lazy { icon("monitors") { s("M4 8L15 8A2 2 0 0 1 17 10L17 16A2 2 0 0 1 15 18L4 18A2 2 0 0 1 2 16L2 10A2 2 0 0 1 4 8ZM9.5 18L9.5 21M6.5 21L12.5 21M7 8L7 5A2 2 0 0 1 9 3L20 3A2 2 0 0 1 22 5L22 11A2 2 0 0 1 20 13L17 13") } }
    /** SF `macwindow`: a window with its title bar and three traffic lights. */
    val MacWindow: ImageVector by lazy { icon("macwindow") {
        s("M5 4L19 4A2.5 2.5 0 0 1 21.5 6.5L21.5 17.5A2.5 2.5 0 0 1 19 20L5 20A2.5 2.5 0 0 1 2.5 17.5L2.5 6.5A2.5 2.5 0 0 1 5 4ZM2.5 8.6L21.5 8.6")
        f("M4.6 6.3A0.75 0.75 0 1 0 6.1 6.3A0.75 0.75 0 1 0 4.6 6.3ZM7.1 6.3A0.75 0.75 0 1 0 8.6 6.3A0.75 0.75 0 1 0 7.1 6.3ZM9.6 6.3A0.75 0.75 0 1 0 11.1 6.3A0.75 0.75 0 1 0 9.6 6.3Z")
    } }
    val Monitor: ImageVector by lazy { icon("monitor") { s("M4 3L20 3A2 2 0 0 1 22 5L22 15A2 2 0 0 1 20 17L4 17A2 2 0 0 1 2 15L2 5A2 2 0 0 1 4 3ZM8 21L16 21M12 17L12 21") } }
    /**
     * SF `display` on iOS 26, traced from the toolbar render: a 25.3x17.6pt
     * screen filled at 25% of the ink (measured light and dark) over a solid
     * stand 7.3pt wide flaring to 8.7pt — wider than Lucide's monitor.
     */
    val Display: ImageVector by lazy {
        icon("Display") {
            val screen = "M2.95 2.45L21.05 2.45A2 2 0 0 1 23.05 4.45L23.05 15.55A2 2 0 0 1 21.05 17.55L2.95 17.55A2 2 0 0 1 0.95 15.55L0.95 4.45A2 2 0 0 1 2.95 2.45Z"
            tint(screen, 0.25f)
            s(screen)
            f("M8.45 18.3L15.55 18.3L15.55 21.1L16.25 21.5L16.25 22.55L7.75 22.55L7.75 21.5L8.45 21.1Z")
        }
    }
    /** SF `display` as a menu row draws it: monochrome, the screen left empty. */
    val DisplayOutline: ImageVector by lazy {
        icon("DisplayOutline") {
            s("M2.95 3.45L21.05 3.45A2 2 0 0 1 23.05 5.45L23.05 15.55A2 2 0 0 1 21.05 17.55L2.95 17.55A2 2 0 0 1 0.95 15.55L0.95 5.45A2 2 0 0 1 2.95 3.45Z")
            f("M10.2 18.3L13.8 18.3L13.8 20.6L14.6 21.1L14.6 21.9L9.4 21.9L9.4 21.1L10.2 20.6Z")
        }
    }
    val Laptop: ImageVector by lazy { icon("laptop") { s("M18 5A2 2 0 0 1 20 7L20 15.526A2 2 0 0 0 20.212 16.423L21.28 18.55A1 1 0 0 1 20.38 20L3.62 20A1 1 0 0 1 2.72 18.55L3.788 16.423A2 2 0 0 0 4 15.526L4 7A2 2 0 0 1 6 5ZM20.054 15.987L3.946 15.987") } }
    val LockFill: ImageVector by lazy { icon("LockFill") { f("M4.813 10.232L4.323 10.309L3.91 10.448L3.394 10.738L3.06 11.017L2.738 11.394L2.514 11.768L2.352 12.172L2.237 12.752L2.225 20L2.255 20.404L2.371 20.886L2.65 21.476L3.017 21.94L3.394 22.262L3.768 22.486L4.114 22.629L4.536 22.735L4.97 22.774L19.03 22.774L19.677 22.691L20.287 22.458L20.825 22.09L21.262 21.606L21.458 21.287L21.629 20.886L21.735 20.464L21.768 20.187L21.768 12.813L21.691 12.323L21.458 11.713L21.09 11.175L20.606 10.738L20.232 10.514L19.828 10.352L19.404 10.255L19.03 10.226Z"); s("M7 11L7 7A5 5 0 0 1 17 7L17 11") } }
    val LockOpen: ImageVector by lazy { icon("lock") { s("M5 11L19 11A2 2 0 0 1 21 13L21 20A2 2 0 0 1 19 22L5 22A2 2 0 0 1 3 20L3 13A2 2 0 0 1 5 11ZM7 11L7 7A5 5 0 0 1 17 7L17 11") } }
    val RotateCwSquare: ImageVector by lazy { icon("rotate-cw-square") { s("M12 5L6 5A2 2 0 0 0 4 7L4 10M9 8L12 5L9 2M4 14L4 18A2 2 0 0 0 6 20L18 20A2 2 0 0 0 20 18L20 7A2 2 0 0 0 18 5L16 5") } }
    val Keyboard: ImageVector by lazy { icon("keyboard") { s("M10 8L10.01 8M12 12L12.01 12M14 8L14.01 8M16 12L16.01 12M18 8L18.01 8M6 8L6.01 8M7 16L17 16M8 12L8.01 12M4 4L20 4A2 2 0 0 1 22 6L22 18A2 2 0 0 1 20 20L4 20A2 2 0 0 1 2 18L2 6A2 2 0 0 1 4 4Z") } }
    val KeyboardHide: ImageVector by lazy { icon("KeyboardHide") { s("M10.4 5.5L10.408 5.5M12 8.7L12.008 8.7M13.6 5.5L13.608 5.5M15.2 8.7L15.208 8.7M16.8 5.5L16.808 5.5M7.2 5.5L7.208 5.5M8 11.9L16 11.9M8.8 8.7L8.808 8.7M5.6 2.3L18.4 2.3A1.6 1.6 0 0 1 20 3.9L20 13.5A1.6 1.6 0 0 1 18.4 15.1L5.6 15.1A1.6 1.6 0 0 1 4 13.5L4 3.9A1.6 1.6 0 0 1 5.6 2.3ZM9 19.5L12 22L15 19.5") } }
    val Mic: ImageVector by lazy { icon("mic") { s("M12 19L12 22M19 10L19 12A7 7 0 0 1 5 12L5 10M12 2L12 2A3 3 0 0 1 15 5L15 12A3 3 0 0 1 12 15L12 15A3 3 0 0 1 9 12L9 5A3 3 0 0 1 12 2Z") } }
    val MicFill: ImageVector by lazy { icon("MicFill") { f("M11.828 1.229L11.259 1.299L10.707 1.453L10.185 1.69L9.705 2.003L9.278 2.385L8.913 2.827L8.62 3.32L8.404 3.851L8.272 4.409L8.225 4.98L8.225 12.02L8.306 12.779L8.539 13.507L8.891 14.14L9.385 14.722L9.987 15.193L10.671 15.533L11.409 15.728L12.02 15.775L12.591 15.728L13.149 15.596L13.68 15.38L14.173 15.087L14.615 14.722L14.997 14.295L15.31 13.815L15.547 13.293L15.701 12.741L15.771 12.172L15.775 4.98L15.694 4.221L15.461 3.493L15.109 2.86L14.615 2.278L14.013 1.807L13.329 1.467L12.591 1.272Z"); s("M12 19L12 22M19 10L19 12A7 7 0 0 1 5 12L5 10") } }
    val Info: ImageVector by lazy { icon("info") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM12 16L12 12M12 8L12.01 8") } }
    val Crosshair: ImageVector by lazy { icon("crosshair") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM22 12L18 12M6 12L2 12M12 6L12 2M12 22L12 18") } }
    val Server: ImageVector by lazy { icon("server") { s("M4 2L20 2A2 2 0 0 1 22 4L22 8A2 2 0 0 1 20 10L4 10A2 2 0 0 1 2 8L2 4A2 2 0 0 1 4 2ZM4 14L20 14A2 2 0 0 1 22 16L22 20A2 2 0 0 1 20 22L4 22A2 2 0 0 1 2 20L2 16A2 2 0 0 1 4 14ZM6 6L6.01 6M6 18L6.01 18") } }
    val WandSparkles: ImageVector by lazy { icon("wand-sparkles") { s("M21.64 3.64L20.36 2.36A1.21 1.21 0 0 0 18.64 2.36L2.36 18.64A1.21 1.21 0 0 0 2.36 20.36L3.64 21.64A1.2 1.2 0 0 0 5.36 21.64L21.64 5.36A1.2 1.2 0 0 0 21.64 3.64M14 7L17 10M5 6L5 10M19 14L19 18M10 2L10 4M7 8L3 8M21 16L17 16M11 3L9 3") } }
    val Flag: ImageVector by lazy { icon("flag") { s("M4 22L4 4A1 1 0 0 1 4.4 3.2A6 6 0 0 1 8 2C11 2 13 4 15.333 4Q17.333 4 18.4 3.2A1 1 0 0 1 20 4L20 14A1 1 0 0 1 19.6 14.8A6 6 0 0 1 16 16C13 16 11 14 8 14A6 6 0 0 0 4 15.528") } }
    val List: ImageVector by lazy { icon("list") { s("M3 5L3.01 5M3 12L3.01 12M3 19L3.01 19M8 5L21 5M8 12L21 12M8 19L21 19") } }
    // Lucide "tag" (the GTD list's label sections).
    val Tag: ImageVector by lazy { icon("tag") { s("M12.586 2.586A2 2 0 0 0 11.172 2H4A2 2 0 0 0 2 4V11.172A2 2 0 0 0 2.586 12.586L11.29 21.29A2.426 2.426 0 0 0 14.71 21.29L21.29 14.71A2.426 2.426 0 0 0 21.29 11.29ZM7.5 7.5L7.51 7.5") } }
    val Plug: ImageVector by lazy { icon("plug") { s("M12 22L12 17M15 8L15 2M17 8A1 1 0 0 1 18 9L18 13A4 4 0 0 1 14 17L10 17A4 4 0 0 1 6 13L6 9A1 1 0 0 1 7 8ZM9 8L9 2") } }
    val Brain: ImageVector by lazy { icon("brain") { s("M12 18L12 5M15 13A4.17 4.17 0 0 1 12 9A4.17 4.17 0 0 1 9 13M17.707 6.294A3 3 0 1 0 12 5A3 3 0 1 0 6.293 6.294M17.996 5.125A4 4 0 0 1 20.522 10.895M18 18A4 4 0 0 0 20 10.535M19.967 17.482A4 4 0 1 1 12 17.999A4 4 0 1 1 4.033 17.482M6 18A4 4 0 0 1 4 10.535M6.004 5.125A4 4 0 0 0 3.478 10.895") } }
    val ListChecks: ImageVector by lazy { icon("list-checks") { s("M13 5L21 5M13 12L21 12M13 19L21 19M3 17L5 19L9 15M3 7L5 9L9 5") } }
    val Package: ImageVector by lazy { icon("package") { s("M11 21.73A2 2 0 0 0 13 21.73L20 17.73A2 2 0 0 0 21 16L21 8A2 2 0 0 0 20 6.27L13 2.27A2 2 0 0 0 11 2.27L4 6.27A2 2 0 0 0 3 8L3 16A2 2 0 0 0 4 17.73ZM12 22L12 12M3.29 7L12 12L20.71 7M7.5 4.27L16.5 9.42") } }
    val ListFilter: ImageVector by lazy { icon("list-filter") { s("M3 6L21 6M7 12L17 12M10 18L14 18") } }
    val Mail: ImageVector by lazy { icon("mail") { s("M22 7L13.009 12.727A2 2 0 0 1 11 12.727L2 7M4 4L20 4A2 2 0 0 1 22 6L22 18A2 2 0 0 1 20 20L4 20A2 2 0 0 1 2 18L2 6A2 2 0 0 1 4 4Z") } }
    val Signpost: ImageVector by lazy { icon("signpost") { s("M12 13L12 21M12 3L12 6M2.354 10.354A1.207 1.207 0 0 1 2.354 8.646L4.414 6.586A2 2 0 0 1 5.828 6L18.172 6A2 2 0 0 1 19.586 6.586L21.646 8.646A1.207 1.207 0 0 1 21.646 10.354L19.586 12.414A2 2 0 0 1 18.172 13L5.828 13A2 2 0 0 1 4.414 12.414Z") } }
    val Diamond: ImageVector by lazy { icon("diamond") { s("M2.7 10.3A2.41 2.41 0 0 0 2.7 13.71L10.29 21.3A2.41 2.41 0 0 0 13.7 21.3L21.29 13.71A2.41 2.41 0 0 0 21.29 10.3L13.7 2.71A2.41 2.41 0 0 0 10.29 2.71Z") } }
    val Paperclip: ImageVector by lazy { icon("paperclip") { s("M16 6L7.586 14.586A2 2 0 0 0 10.415 17.415L18.829 8.829A4 4 0 1 0 13.172 3.172L4.793 11.723A6 6 0 1 0 13.278 20.208L21.657 11.657") } }
    val Book: ImageVector by lazy { icon("book") { s("M4 19.5L4 4.5A2.5 2.5 0 0 1 6.5 2L19 2A1 1 0 0 1 20 3L20 21A1 1 0 0 1 19 22L6.5 22A1 1 0 0 1 6.5 17L20 17") } }
    val Puzzle: ImageVector by lazy { icon("puzzle") { s("M15.39 4.39A1 1 0 0 0 17.07 3.916A2.5 2.5 0 1 1 20.084 6.931A1 1 0 0 0 19.61 8.611L21.293 10.293A2.414 2.414 0 0 1 21.293 13.707L19.61 15.39A1 1 0 0 1 17.93 14.916A2.5 2.5 0 1 0 14.916 17.931A1 1 0 0 1 15.39 19.611L13.707 21.293A2.414 2.414 0 0 1 10.293 21.293L8.61 19.61A1 1 0 0 0 6.93 20.084A2.5 2.5 0 1 1 3.916 17.069A1 1 0 0 0 4.39 15.389L2.707 13.707A2.414 2.414 0 0 1 2.707 10.293L4.39 8.61A1 1 0 0 1 6.07 9.084A2.5 2.5 0 1 0 9.084 6.069A1 1 0 0 1 8.61 4.389L10.293 2.707A2.414 2.414 0 0 1 13.707 2.707Z") } }
    val Wrench: ImageVector by lazy { icon("wrench") { s("M14.7 6.3A1 1 0 0 0 14.7 7.7L16.3 9.3A1 1 0 0 0 17.7 9.3L20.806 6.195C21.126 5.873 21.669 5.975 21.789 6.413A6 6 0 0 1 13.53 13.47L5.62 21.38A1 1 0 0 1 2.621 18.38L10.531 10.47A6 6 0 0 1 17.588 2.211C18.026 2.331 18.128 2.873 17.807 3.195Z") } }
    val Circle: ImageVector by lazy { icon("circle") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12Z") } }
    val CircleDotDashed: ImageVector by lazy { icon("circle-dot-dashed") { s("M10.1 2.18A9.93 9.93 0 0 1 13.9 2.18M17.6 3.71A9.95 9.95 0 0 1 20.29 6.41M21.82 10.1A9.93 9.93 0 0 1 21.82 13.9M20.29 17.6A9.95 9.95 0 0 1 17.59 20.29M13.9 21.82A9.94 9.94 0 0 1 10.1 21.82M6.4 20.29A9.95 9.95 0 0 1 3.71 17.59M2.18 13.9A9.93 9.93 0 0 1 2.18 10.1M3.71 6.4A9.95 9.95 0 0 1 6.41 3.71M11 12A1 1 0 1 0 13 12A1 1 0 1 0 11 12Z") } }
    val Target: ImageVector by lazy { icon("target") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM6 12A6 6 0 1 0 18 12A6 6 0 1 0 6 12ZM10 12A2 2 0 1 0 14 12A2 2 0 1 0 10 12Z") } }
    val RectangleHorizontal: ImageVector by lazy { icon("rectangle-horizontal") { s("M4 6L20 6A2 2 0 0 1 22 8L22 16A2 2 0 0 1 20 18L4 18A2 2 0 0 1 2 16L2 8A2 2 0 0 1 4 6Z") } }
    val PanelLeft: ImageVector by lazy { icon("panel-left") { s("M5 3L19 3A2 2 0 0 1 21 5L21 19A2 2 0 0 1 19 21L5 21A2 2 0 0 1 3 19L3 5A2 2 0 0 1 5 3ZM9 3L9 21") } }
    val LineSquiggle: ImageVector by lazy { icon("line-squiggle") { s("M7 3.5C12 1.5 14 6 10 7.5C1.5 10 2 15 5 16C10 18 14 6 19 9C24 12 19.5 22.5 15 21C10 18.5 15.5 10 21 19") } }
    val Paintbrush: ImageVector by lazy { icon("paintbrush") { s("M14.622 17.897L3.942 14.984M18.376 2.622A1 1 0 1 1 21.378 5.624L17.36 9.643A0.5 0.5 0 0 0 17.36 10.35L18.304 11.294A2.41 2.41 0 0 1 18.304 14.702L17.36 15.646A0.5 0.5 0 0 1 16.653 15.646L8.354 7.348A0.5 0.5 0 0 1 8.354 6.641L9.298 5.697A2.41 2.41 0 0 1 12.706 5.697L13.65 6.641A0.5 0.5 0 0 0 14.357 6.641ZM9 8C7.196 10.71 5.03 11.46 2.417 11.948A0.507 0.507 0 0 0 2.115 12.767L9.435 21.65A1 1 0 0 0 10.62 21.854C12.735 20.405 16 16.792 16 15") } }
    val SquareDashed: ImageVector by lazy { icon("square-dashed") { s("M5 3A2 2 0 0 0 3 5M19 3A2 2 0 0 1 21 5M21 19A2 2 0 0 1 19 21M5 21A2 2 0 0 1 3 19M9 3L10 3M9 21L10 21M14 3L15 3M14 21L15 21M3 9L3 10M21 9L21 10M3 14L3 15M21 14L21 15") } }
    val ArrowDownToLine: ImageVector by lazy { icon("arrow-down-to-line") { s("M12 17L12 3M6 11L12 17L18 11M19 21L5 21") } }
    val PenLine: ImageVector by lazy { icon("pen-line") { s("M13 21L21 21M21.174 6.812A1 1 0 0 0 17.188 2.825L3.842 16.174A2 2 0 0 0 3.342 17.004L2.021 21.356A0.5 0.5 0 0 0 2.644 21.978L6.997 20.658A2 2 0 0 0 7.827 20.161Z") } }
    val Square: ImageVector by lazy { icon("square") { s("M5 3L19 3A2 2 0 0 1 21 5L21 19A2 2 0 0 1 19 21L5 21A2 2 0 0 1 3 19L3 5A2 2 0 0 1 5 3Z") } }
    val SquareCheckFill: ImageVector by lazy { icon("SquareCheckFill") { f("M4.752 2.237L4.172 2.352L3.768 2.514L3.394 2.738L3.017 3.06L2.65 3.524L2.448 3.91L2.309 4.323L2.237 4.752L2.232 19.187L2.295 19.618L2.425 20.034L2.619 20.424L2.871 20.779L3.221 21.129L3.768 21.486L4.382 21.705L5 21.775L19.187 21.768L19.618 21.705L20.034 21.575L20.424 21.381L20.779 21.129L21.129 20.779L21.486 20.232L21.705 19.618L21.775 19L21.768 4.813L21.705 4.382L21.575 3.966L21.381 3.576L21.129 3.221L20.779 2.871L20.232 2.514L19.677 2.309L19.187 2.232ZM15.397 8.397L15.674 8.212L16 8.147L16.326 8.212L16.474 8.291L16.709 8.526L16.836 8.834L16.836 9.166L16.709 9.474L11.103 15.103L10.826 15.288L10.5 15.353L10.174 15.288L10.026 15.209L7.397 12.603L7.212 12.326L7.164 12.166L7.164 11.834L7.291 11.526L7.397 11.397L7.674 11.212L8 11.147L8.166 11.164L8.474 11.291L8.603 11.397L10.5 13.294Z") } }
    val Braces: ImageVector by lazy { icon("braces") { s("M8 3L7 3A2 2 0 0 0 5 5L5 10A2 2 0 0 1 3 12A2 2 0 0 1 5 14L5 19C5 20.1 5.9 21 7 21L8 21M16 21L17 21A2 2 0 0 0 19 19L19 14C19 12.9 19.9 12 21 12A2 2 0 0 1 19 10L19 5A2 2 0 0 0 17 3L16 3") } }
    val Command: ImageVector by lazy { icon("command") { s("M15 6L15 18A3 3 0 1 0 18 15L6 15A3 3 0 1 0 9 18L9 6A3 3 0 1 0 6 9L18 9A3 3 0 1 0 15 6") } }
    val ALargeSmall: ImageVector by lazy { icon("a-large-small") { s("M15 16L17.536 8.672A1.02 1.02 1 0 1 19.464 8.672L22 16M15.697 14L21.303 14M2 16L6.039 6.31A0.5 0.5 0 0 1 6.962 6.31L11 16M3.304 13L9.696 13") } }
    val MoveHorizontal: ImageVector by lazy { icon("move-horizontal") { s("M18 8L22 12L18 16M2 12L22 12M6 8L2 12L6 16") } }
    val FoldHorizontal: ImageVector by lazy { icon("fold-horizontal") { s("M2 12L8 12M22 12L16 12M12 2L12 4M12 8L12 10M12 14L12 16M12 20L12 22M19 9L16 12L19 15M5 15L8 12L5 9") } }
    val ChevronsUpDown: ImageVector by lazy { icon("chevrons-up-down") { s("M7 15L12 20L17 15M7 9L12 4L17 9") } }
    val ChevronsDownUp: ImageVector by lazy { icon("chevrons-down-up") { s("M7 20L12 15L17 20M7 4L12 9L17 4") } }
    val MessageCircleWarning: ImageVector by lazy { icon("message-circle-warning") { s("M2.992 16.342A2 2 0 0 1 3.086 17.509L2.021 20.799A1 1 0 0 0 3.257 21.967L6.67 20.969A2 2 0 0 1 7.769 21.061A10 10 0 1 0 2.992 16.342M12 8L12 12M12 16L12.01 16") } }
    val CircleHelp: ImageVector by lazy { icon("circle-help") { s("M2 12A10 10 0 1 0 22 12A10 10 0 1 0 2 12ZM9.09 9A3 3 0 0 1 14.92 10C14.92 12 11.92 13 11.92 13M12 17L12.01 17") } }
    val Infinity: ImageVector by lazy { icon("infinity") { s("M6 16c5 0 7-8 12-8a4 4 0 0 1 0 8c-5 0-7-8-12-8a4 4 0 1 0 0 8") } }
    val History: ImageVector by lazy { icon("history") { s("M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8M3 3v5h5M12 7v5l4 2") } }
    val ListPlus: ImageVector by lazy { icon("list-plus") { s("M16 5H3M11 12H3M16 19H3M18 9v6M21 12h-6") } }
    val User: ImageVector by lazy { icon("user") { s("M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2M8 7a4 4 0 1 0 8 0a4 4 0 1 0-8 0") } }
    val Plane: ImageVector by lazy { icon("plane") { s("M17.8 19.2 16 11l3.5-3.5C21 6 21.5 4 21 3c-1-.5-3 0-4.5 1.5L13 8 4.8 6.2c-.5-.1-.9.1-1.1.5l-.3.5c-.2.5-.1 1 .3 1.3L9 12l-2 3H4l-1 1 3 2 2 3 1-1v-3l3-2 3.5 5.3c.3.4.8.5 1.3.3l.5-.2c.4-.3.6-.7.5-1.2z") } }
    val Sun: ImageVector by lazy { icon("sun") { s("M8 12a4 4 0 1 0 8 0a4 4 0 1 0-8 0M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41") } }
    val Moon: ImageVector by lazy { icon("moon") { s("M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z") } }
    val Heart: ImageVector by lazy { icon("heart") { s("M19 14c1.49-1.46 3-3.21 3-5.5A5.5 5.5 0 0 0 16.5 3c-1.76 0-3 .5-4.5 2-1.5-1.5-2.74-2-4.5-2A5.5 5.5 0 0 0 2 8.5c0 2.3 1.5 4.05 3 5.5l7 7Z") } }
    val Utensils: ImageVector by lazy { icon("utensils") { s("M3 2v7c0 1.1.9 2 2 2h4a2 2 0 0 0 2-2V2M7 2v20M21 15V2a5 5 0 0 0-5 5v6c0 1.1.9 2 2 2h3Zm0 0v7") } }
    val Archive: ImageVector by lazy { icon("archive") { s("M3 3h18a1 1 0 0 1 1 1v3a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1ZM4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8M10 12h4") } }
    val GitBranch: ImageVector by lazy { icon("git-branch") { s("M6 3v12M15 6a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 18a3 3 0 1 0 6 0a3 3 0 1 0-6 0M18 9a9 9 0 0 1-9 9") } }
    val Pin: ImageVector by lazy { icon("pin") { s("M12 17v5M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z") } }
    val PinOff: ImageVector by lazy { icon("pin-off") { s("M12 17v5M15 9.34V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H7.89M2 2l20 20M9 9v1.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h11") } }
    val GitPullRequest: ImageVector by lazy { icon("git-pull-request") { s("M15 18a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 6a3 3 0 1 0 6 0a3 3 0 1 0-6 0M13 6h3a2 2 0 0 1 2 2v7M6 9v12") } }
    val GitMerge: ImageVector by lazy { icon("git-merge") { s("M15 18a3 3 0 1 0 6 0a3 3 0 1 0-6 0M3 6a3 3 0 1 0 6 0a3 3 0 1 0-6 0M6 21V9a9 9 0 0 0 9 9") } }
    val Gauge: ImageVector by lazy { icon("gauge") { s("M12 14l4-4M3.34 19a10 10 0 1 1 17.32 0") } }
    val Pause: ImageVector by lazy { icon("pause") { s("M14 4h4v16h-4zM6 4h4v16H6z") } }
    /** SF `play.fill`: a solid triangle with softened corners, pointing right, optically centered in 24x24. */
    val PlayFill: ImageVector by lazy { icon("PlayFill") { f("M6.1 4.75L6.1 19.25A1.15 1.15 0 0 0 7.84 20.24L19.7 13A1.15 1.15 0 0 0 19.7 11L7.84 3.76A1.15 1.15 0 0 0 6.1 4.75Z") } }
    /** SF `bubble.left.and.text.bubble.right.fill`: the front bubble filled. */
    val MessagesSquareFill: ImageVector by lazy { icon("MessagesSquareFill") { f("M16.775 4L16.735 3.536L16.575 2.966L16.35 2.524L16.09 2.175L15.779 1.871L15.287 1.542L14.828 1.352L14.404 1.255L14 1.225L3.813 1.232L3.382 1.295L3.114 1.371L2.713 1.542L2.394 1.738L2.017 2.06L1.619 2.576L1.352 3.172L1.232 3.813L1.225 14.286L1.281 14.682L1.475 15.107L1.803 15.459L2.213 15.683L2.687 15.769L3.003 15.74L3.305 15.644L3.58 15.487L3.76 15.336L6.033 13.069L6.272 12.909L6.542 12.809L6.843 12.775L14.187 12.768L14.464 12.735L14.886 12.629L15.287 12.458L15.606 12.262L15.983 11.94L16.381 11.424L16.629 10.886L16.745 10.404L16.775 10Z"); s("M20 9A2 2 0 0 1 22 11L22 21.286A0.71 0.71 0 0 1 20.788 21.788L18.586 19.586A2 2 0 0 0 17.172 19L10 19A2 2 0 0 1 8 17L8 16") } }
    val MessageSquareCheck: ImageVector by lazy { icon("message-square-check") { s("M22 17A2 2 0 0 1 20 19L6.828 19A2 2 0 0 0 5.414 19.586L3.212 21.788A0.7 0.7 0 0 1 2 21.286L2 5A2 2 0 0 1 4 3L20 3A2 2 0 0 1 22 5ZM9 11L11 13L15 9") } }
    val MessageSquarePlus: ImageVector by lazy { icon("message-square-plus") { s("M22 17A2 2 0 0 1 20 19L6.828 19A2 2 0 0 0 5.414 19.586L3.212 21.788A0.7 0.7 0 0 1 2 21.286L2 5A2 2 0 0 1 4 3L20 3A2 2 0 0 1 22 5ZM12 8L12 14M9 11L15 11") } }
    val CornerUpLeft: ImageVector by lazy { icon("corner-up-left") { s("M20 20L20 13A4 4 0 0 0 16 9L4 9M9 14L4 9L9 4") } }
    val MessageCircleMore: ImageVector by lazy { icon("message-circle-more") { s("M2.992 16.342A2 2 0 0 1 3.086 17.509L2.021 20.799A1 1 0 0 0 3.257 21.967L6.67 20.969A2 2 0 0 1 7.769 21.061A10 10 0 1 0 2.992 16.342M8 12L8.01 12M12 12L12.01 12M16 12L16.01 12") } }
    val ShieldCheck: ImageVector by lazy { icon("shield-check") { s("M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1zM9 12l2 2 4-4") } }
    val ShieldHalf: ImageVector by lazy { icon("shield-half") { s("M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1zM12 22V2") } }
    val ShieldOff: ImageVector by lazy { icon("shield-off") { s("m2 2 20 20M5 5a1 1 0 0 0-1 1v7c0 5 3.5 7.5 7.67 8.94a1 1 0 0 0 .67.01c2.35-.82 4.48-1.97 5.9-3.71M9.309 3.652A12.252 12.252 0 0 0 11.24 2.28a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1v7a9.784 9.784 0 0 1-.08 1.264") } }
    val Eye: ImageVector by lazy { icon("eye") { s("M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z") } }
}

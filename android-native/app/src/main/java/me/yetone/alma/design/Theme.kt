// Design tokens, the port of Design/Theme.swift. Colours are Magpie's light
// and dark looks, token for token, as the desktop draws them
// (desktop-native/internal/theme: magpie internal/gui/assets/app.css): white
// canvas, a pale grey for grouped pages, hairlines in place of shadows, and
// graphite, not a hue, for what acts. iOS system colours (label, fills,
// separators, tints) are reproduced in `Sys` so ported views keep the exact
// values SwiftUI resolves for `.secondary`, `.tertiary`, `Color(.systemFill)`…

package me.yetone.alma.design

import androidx.compose.runtime.Composable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

/** True while the app renders in dark mode (system or the Appearance setting). */
val LocalDark = staticCompositionLocalOf { false }

/**
 * True under a conversation: Personal's page there is the white chat
 * canvas (desktop's), not the pale grey --bg its other pages sit on.
 */
val LocalChatCanvas = androidx.compose.runtime.compositionLocalOf { false }

/** A light/dark colour pair, like a CSS custom property that flips under `.dark`. */
class Dyn(val light: Color, val dark: Color) {
    val value: Color @Composable @ReadOnlyComposable get() = if (LocalDark.current) dark else light
    fun resolve(dark: Boolean) = if (dark) this.dark else light
}

fun hex(v: Long, alpha: Float = 1f) = Color(
    red = ((v shr 16) and 0xff) / 255f, green = ((v shr 8) and 0xff) / 255f, blue = (v and 0xff) / 255f, alpha = alpha,
)

fun dyn(light: Long, dark: Long) = Dyn(hex(light), hex(dark))
fun dyn(light: Color, dark: Color) = Dyn(light, dark)

object Theme {
    /** Magpie's graphite `--accent`: a soft ink in light, a pale one in dark. */
    val accent: Color @Composable @ReadOnlyComposable get() = Palette.primary
    fun accent(dark: Boolean): Color = P.primary.resolve(dark)

    object Palette {
        val background: Color @Composable @ReadOnlyComposable get() = P.background.value
        val foreground: Color @Composable @ReadOnlyComposable get() = P.foreground.value
        val card: Color @Composable @ReadOnlyComposable get() = P.card.value
        val popover: Color @Composable @ReadOnlyComposable get() = P.popover.value
        val primary: Color @Composable @ReadOnlyComposable get() = P.primary.value
        val primaryForeground: Color @Composable @ReadOnlyComposable get() = P.primaryForeground.value
        val secondary: Color @Composable @ReadOnlyComposable get() = P.secondary.value
        val muted: Color @Composable @ReadOnlyComposable get() = P.muted.value
        val mutedForeground: Color @Composable @ReadOnlyComposable get() = P.mutedForeground.value
        val border: Color @Composable @ReadOnlyComposable get() = P.border.value
        val input: Color @Composable @ReadOnlyComposable get() = P.input.value
        val destructive: Color @Composable @ReadOnlyComposable get() = P.destructive.value
        val chatUser: Color @Composable @ReadOnlyComposable get() = P.chatUser.value
        val chatUserForeground: Color @Composable @ReadOnlyComposable get() = P.chatUserForeground.value
    }

    /** Raw pairs, for non-composable code (e.g. the window background). */
    object P {
        /** The conversation canvas: white / --bg. */
        val background = dyn(0xffffff, 0x1a1a1e)
        val foreground = dyn(0x1c1c21, 0xededf1) // --fg
        /** --card: a cell on a grouped page, a sheet's row. */
        val card = dyn(0xffffff, 0x232327)
        /** --bg: grouped pages (settings, pickers), the side column. */
        val grouped = dyn(0xf4f4f6, 0x1a1a1e)
        val popover = dyn(0xffffff, 0x26262b) // --pop-bg
        val primary = dyn(0x45474e, 0xc6c8ce) // --accent (graphite)
        val primaryForeground = dyn(0xffffff, 0x17181b)
        val secondary = dyn(0xf1f1f4, 0x2d2d33) // --pill
        val muted = dyn(0xf1f1f4, 0x2d2d33) // --pill
        val pillHover = dyn(0xe9e9ee, 0x36363d) // --pill-hover
        val mutedForeground = dyn(0x85858d, 0x8b8b94) // --muted
        val fg2 = dyn(0x4b4b53, 0xb9b9c1) // --fg-2
        val ctlFg = dyn(0x63636b, 0xa1a1aa) // --ctl-fg
        val border = dyn(0xe3e3e8, 0x333339) // --line
        val line2 = dyn(0xececf0, 0x2c2c32) // --line-2
        val input = dyn(0xe3e3e8, 0x333339)
        val destructive = dyn(0xd64545, 0xf28b82) // --red
        val selection = dyn(0xececef, 0x2f3035) // --sel
        /** The reader's own turn: the pill, ink on it, never a coloured bubble. */
        val chatUser = dyn(0xf1f1f4, 0x2d2d33)
        val chatUserForeground = dyn(0x1c1c21, 0xededf1)
        /** A group card on the white list: --bg's grey, --card in dark. */
        val surfaceCard = dyn(0xf4f4f6, 0x232327)
        /** The picked row inside such a card. */
        val surfaceCardPicked = dyn(0xe9e9ee, 0x2d2d33)
        val codeBlock = dyn(0xf9f9fb, 0x1f1f23) // --card-2
        val codeEdge = dyn(0xececf0, 0x2c2c32) // --line-2
    }

    object Bubble {
        val user: Color @Composable @ReadOnlyComposable get() = Palette.chatUser
        val userText: Color @Composable @ReadOnlyComposable get() = Palette.chatUserForeground
    }

    object Text {
        val primary: Color @Composable @ReadOnlyComposable get() = Palette.foreground
        val secondary: Color @Composable @ReadOnlyComposable get() = Palette.mutedForeground
        val tertiary: Color @Composable @ReadOnlyComposable get() = Palette.mutedForeground.copy(alpha = 0.7f)
        val destructive: Color @Composable @ReadOnlyComposable get() = Palette.destructive
        private val unpickedP = dyn(0xb4b4bc, 0x5f5f68)
        /** A large title beside the picked one (Recents, Projects, GTD). */
        val unpicked: Color @Composable @ReadOnlyComposable get() = unpickedP.value
    }

    object Surface {
        val background: Color @Composable @ReadOnlyComposable get() = Palette.background
        /** Grouped lists (settings, pickers): Magpie's --bg. */
        val grouped: Color @Composable @ReadOnlyComposable get() = P.grouped.value
        /** A row on a grouped page: --card. */
        val cell: Color @Composable @ReadOnlyComposable get() = Palette.card
        /** A card on the page background (the Projects list's groups). */
        val card: Color @Composable @ReadOnlyComposable get() = P.surfaceCard.value
        /** The picked row inside a [card]. */
        val cardPicked: Color @Composable @ReadOnlyComposable get() = P.surfaceCardPicked.value
        val composer: Color @Composable @ReadOnlyComposable get() = Palette.muted
        val code: Color @Composable @ReadOnlyComposable get() = Palette.muted
        /** A fenced code block: --card-2 inside a --line-2 edge. */
        val codeBlock: Color @Composable @ReadOnlyComposable get() = P.codeBlock.value
        val codeEdge: Color @Composable @ReadOnlyComposable get() = P.codeEdge.value
        val separator: Color @Composable @ReadOnlyComposable get() = Palette.border
        val selection: Color @Composable @ReadOnlyComposable get() = P.selection.value
        /**
         * An inline `code` span: a wash of the text colour, so it shows on
         * the white thread and on the grey personal page alike.
         */
        val inlineCode: Color @Composable @ReadOnlyComposable get() = inlineCodeP.value
        fun inlineCode(dark: Boolean): Color = inlineCodeP.resolve(dark)
        private val inlineCodeP = dyn(hex(0x1D1D1F, 0.075f), hex(0xFFFFFF, 0.11f))
    }

    /** The laptop layout's deck (the remote screen's keys on a half-folded
     *  phone): a laptop's own keyboard, in Magpie's greys and graphite. The
     *  deck sets its own `LocalDark` for its look (light, dark, or the page's). */
    object Deck {
        val base = dyn(0xe8e8ed, 0x161619)
        val key = dyn(0xffffff, 0x2d2d33)
        /** The key's lower edge, a hair under it. */
        val keyEdge = dyn(0xcfcfd6, 0x0b0b0d)
        val keyDown = dyn(0xc9c9d0, 0x4a4a52)
        val legend = dyn(0x1c1c21, 0xededf1)
        /** A locked modifier's legend, on the accent. */
        val onLocked = dyn(0xffffff, 0x17181b)
        val control = dyn(0xffffff, 0x26262b)
        val controlFg = dyn(0x45474e, 0xc6c8ce)
        val pad = dyn(0xf4f4f7, 0x1f1f23)
        val padEdge = dyn(0xd9d9df, 0x2c2c32)
        val hint = dyn(0x85858d, 0x8b8b94)
        val mic = dyn(0x45474e, 0xc6c8ce)
        val onMic = dyn(0xffffff, 0x17181b)
    }

    object Radius {
        val bubble = 20.dp
        val composer = 22.dp
        val code = 12.dp
        val chip = 14.dp
    }

    object Spacing {
        val gutter = 16.dp
        val messageGap = 18.dp
    }

    /** Behind a row pulled aside (iOS Theme.Swipe). */
    object Swipe {
        object P {
            val neutral = dyn(0x63636b, 0x4a4a52) // later, move, read, restore
            val quiet = dyn(0x85858d, 0x3f3f46) // archive
            val pin = dyn(0xc9923a, 0x9c7535) // pin, favorite
            val done = dyn(0x4f9a6b, 0x3f7d57) // done, handled
            val destructive = dyn(0xd64545, 0xb44a45)
        }
        val neutral: Color @Composable @ReadOnlyComposable get() = P.neutral.value
        val quiet: Color @Composable @ReadOnlyComposable get() = P.quiet.value
        val pin: Color @Composable @ReadOnlyComposable get() = P.pin.value
        val done: Color @Composable @ReadOnlyComposable get() = P.done.value
        val destructive: Color @Composable @ReadOnlyComposable get() = P.destructive.value
    }

    /**
     * What a mark says about work: waiting on the reader, done, failed. The
     * desktop's quiet tones, a step deeper in light so a small number still
     * reads. Never the system's orange, green and red: side by side in a list
     * they shout. Port of iOS `Theme.Status`.
     */
    object Status {
        object P {
            val unread = dyn(0x5b7fbf, 0x6f8fcc)
            val working = dyn(0x4e9a8c, 0x5ea597)
            val waiting = dyn(0xae7d53, 0xcba887)
            val done = dyn(0x5b8a74, 0x7ba791)
            val failed = dyn(0xa9605a, 0xc98a84)
            val merged = dyn(0x786ba3, 0x9e94c2)
            val star = dyn(0xc9923a, 0xc99a4c)
        }

        /** A reply not read yet, a room at work: iOS's Personal.blue and teal. */
        val unread: Color @Composable @ReadOnlyComposable get() = P.unread.value
        val working: Color @Composable @ReadOnlyComposable get() = P.working.value
        val waiting: Color @Composable @ReadOnlyComposable get() = P.waiting.value
        val done: Color @Composable @ReadOnlyComposable get() = P.done.value
        val failed: Color @Composable @ReadOnlyComposable get() = P.failed.value
        /** A merged pull request: done with, a lavender that steps back. */
        val merged: Color @Composable @ReadOnlyComposable get() = P.merged.value
        /** A favourite's star, iOS's `Theme.Personal.amber`. */
        val star: Color @Composable @ReadOnlyComposable get() = P.star.value
    }

    /**
     * The personal look (home with Alma, Routines, About you): Magpie's grey
     * page with solid white cards on it, each inside a hairline; no shadow in
     * light. Port of Theme.Personal.
     */
    object Personal {
        object P {
            val page = dyn(0xf4f4f6, 0x1a1a1e) // --bg
            /** A conversation's ground: the chat canvas. */
            val canvas = dyn(0xffffff, 0x1a1a1e)
            val ink = dyn(0x1c1c21, 0xededf1) // --fg
            val muted = dyn(0x4b4b53, 0xb9b9c1) // --fg-2
            val mutedOnPage = dyn(0x4b4b53, 0xb9b9c1)
            /** The flat light-gray disc the mascot sits in. */
            val mascotDisc = dyn(0xe9e9ee, 0x2d2d33)
            /** The same disc and the hairline ring on a sidebar's panel, which
             *  is a step darker than the page (light) or lighter (dark). */
            val sidebarDisc = dyn(0xd8d8de, 0x3d3d44)
            val sidebarRing = dyn(0xcdcdd4, 0x4b4b53)
            /** A card: solid --card, not glass. */
            val glass = dyn(0xffffff, 0x232327)
            /** The reader's own bubble: the pill. */
            val glassLight = dyn(0xf1f1f4, 0x2d2d33)
            val glassEdge = dyn(0xe3e3e8, 0x333339) // --line
            /** Light casts none (alpha 0 skips the draw); dark keeps a little depth. */
            val shadow = dyn(hex(0x000000, 0f), hex(0x000000, 0.35f))
            val shadowNear = dyn(hex(0x000000, 0f), hex(0x000000, 0.25f))
            val well = dyn(0xf9f9fb, 0x1f1f23) // --card-2
            val chip = dyn(0xffffff, 0x36363d)
            val hairline = dyn(0xe3e3e8, 0x333339) // --line
            val primary = dyn(0x45474e, 0xc6c8ce) // --accent
            val onPrimary = dyn(0xffffff, 0x17181b)
            val graphite = dyn(0x24292F, 0x4A525C)
            /** A failed run's mark, never alarm red. */
            val rust = Status.P.failed
            /** What waits on the user: Needs you's count, a pending row's mark. */
            val ochre = Status.P.waiting
        }

        val page: Color @Composable @ReadOnlyComposable get() = if (LocalChatCanvas.current) P.canvas.value else P.page.value
        val ink: Color @Composable @ReadOnlyComposable get() = P.ink.value
        val muted: Color @Composable @ReadOnlyComposable get() = P.muted.value
        val mutedOnPage: Color @Composable @ReadOnlyComposable get() = P.mutedOnPage.value
        val mascotDisc: Color @Composable @ReadOnlyComposable get() = P.mascotDisc.value
        val sidebarDisc: Color @Composable @ReadOnlyComposable get() = P.sidebarDisc.value
        val sidebarRing: Color @Composable @ReadOnlyComposable get() = P.sidebarRing.value
        val glass: Color @Composable @ReadOnlyComposable get() = P.glass.value
        val glassLight: Color @Composable @ReadOnlyComposable get() = P.glassLight.value
        val glassEdge: Color @Composable @ReadOnlyComposable get() = P.glassEdge.value
        val shadow: Color @Composable @ReadOnlyComposable get() = P.shadow.value
        val shadowNear: Color @Composable @ReadOnlyComposable get() = P.shadowNear.value
        val well: Color @Composable @ReadOnlyComposable get() = P.well.value
        val chip: Color @Composable @ReadOnlyComposable get() = P.chip.value
        val hairline: Color @Composable @ReadOnlyComposable get() = P.hairline.value
        val primary: Color @Composable @ReadOnlyComposable get() = P.primary.value
        val onPrimary: Color @Composable @ReadOnlyComposable get() = P.onPrimary.value
        val graphite: Color @Composable @ReadOnlyComposable get() = P.graphite.value
        val rust: Color @Composable @ReadOnlyComposable get() = P.rust.value
        val ochre: Color @Composable @ReadOnlyComposable get() = P.ochre.value

        val blue = hex(0x2F7BF6)
        val amber = hex(0xF0A531)
        val violet = hex(0x7A68DE)
        val coral = hex(0xE3654A)
        val teal = hex(0x3FA796)
        val navy = hex(0x1D3E8A)
        val red = hex(0xE5534B)
    }
}

/**
 * iOS system colours (UIKit's dynamic values, iOS 17–26). SwiftUI's
 * hierarchical styles map as: `.primary` → label, `.secondary` →
 * secondaryLabel, `.tertiary` → tertiaryLabel, `.quaternary` → quaternaryLabel.
 */
object Sys {
    private val labelP = dyn(Color(0xFF000000), Color(0xFFFFFFFF))
    private val secondaryLabelP = dyn(Color(60, 60, 67).copy(alpha = 0.6f), Color(235, 235, 245).copy(alpha = 0.6f))
    private val tertiaryLabelP = dyn(Color(60, 60, 67).copy(alpha = 0.3f), Color(235, 235, 245).copy(alpha = 0.3f))
    private val quaternaryLabelP = dyn(Color(60, 60, 67).copy(alpha = 0.18f), Color(235, 235, 245).copy(alpha = 0.16f))
    private val fillP = dyn(Color(120, 120, 128).copy(alpha = 0.2f), Color(120, 120, 128).copy(alpha = 0.36f))
    private val secondaryFillP = dyn(Color(120, 120, 128).copy(alpha = 0.16f), Color(120, 120, 128).copy(alpha = 0.32f))
    private val tertiaryFillP = dyn(Color(118, 118, 128).copy(alpha = 0.12f), Color(118, 118, 128).copy(alpha = 0.24f))
    private val quaternaryFillP = dyn(Color(116, 116, 128).copy(alpha = 0.08f), Color(118, 118, 128).copy(alpha = 0.18f))
    private val separatorP = dyn(Color(60, 60, 67).copy(alpha = 0.29f), Color(84, 84, 88).copy(alpha = 0.6f))
    private val opaqueSeparatorP = dyn(0xc6c6c8, 0x38383a)
    private val systemBackgroundP = dyn(0xffffff, 0x000000)
    private val secondarySystemBackgroundP = dyn(0xf2f2f7, 0x1c1c1e)
    private val tertiarySystemBackgroundP = dyn(0xffffff, 0x2c2c2e)
    private val groupedBackgroundP = dyn(0xf2f2f7, 0x000000)
    private val secondaryGroupedBackgroundP = dyn(0xffffff, 0x1c1c1e)
    private val redP = dyn(0xff3b30, 0xff453a)
    private val orangeP = dyn(0xff9500, 0xff9f0a)
    private val yellowP = dyn(0xffcc00, 0xffd60a)
    private val greenP = dyn(0x34c759, 0x30d158)
    private val mintP = dyn(0x00c7be, 0x63e6e2)
    private val tealP = dyn(0x30b0c7, 0x40c8e0)
    private val cyanP = dyn(0x32ade6, 0x64d2ff)
    private val blueP = dyn(0x007aff, 0x0a84ff)
    private val indigoP = dyn(0x5856d6, 0x5e5ce6)
    private val purpleP = dyn(0xaf52de, 0xbf5af2)
    private val pinkP = dyn(0xff2d55, 0xff375f)
    private val brownP = dyn(0xa2845e, 0xac8e68)
    private val grayP = dyn(0x8e8e93, 0x8e8e93)
    private val gray2P = dyn(0xaeaeb2, 0x636366)
    private val gray3P = dyn(0xc7c7cc, 0x48484a)
    private val gray4P = dyn(0xd1d1d6, 0x3a3a3c)
    private val gray5P = dyn(0xe5e5ea, 0x2c2c2e)
    private val gray6P = dyn(0xf2f2f7, 0x1c1c1e)

    val label: Color @Composable @ReadOnlyComposable get() = labelP.value
    /**
     * SwiftUI `.secondary`. RootView sets `.foregroundStyle(Theme.Text.primary)`,
     * so hierarchical secondary resolves to that colour at 50% (measured:
     * #1a1a1a→(140,140,140) on white, (220,223,228)→(130,134,140) on dark),
     * not UIKit's secondaryLabel. UIKit-drawn chrome uses [uiSecondaryLabel].
     */
    val secondaryLabel: Color @Composable @ReadOnlyComposable get() = Theme.Text.primary.copy(alpha = 0.5f)
    /** UIKit's secondaryLabel, for system-drawn chrome (search placeholders). */
    val uiSecondaryLabel: Color @Composable @ReadOnlyComposable get() = secondaryLabelP.value
    val tertiaryLabel: Color @Composable @ReadOnlyComposable get() = tertiaryLabelP.value
    val quaternaryLabel: Color @Composable @ReadOnlyComposable get() = quaternaryLabelP.value
    val fill: Color @Composable @ReadOnlyComposable get() = fillP.value
    val secondaryFill: Color @Composable @ReadOnlyComposable get() = secondaryFillP.value
    val tertiaryFill: Color @Composable @ReadOnlyComposable get() = tertiaryFillP.value
    val quaternaryFill: Color @Composable @ReadOnlyComposable get() = quaternaryFillP.value
    val separator: Color @Composable @ReadOnlyComposable get() = separatorP.value
    val opaqueSeparator: Color @Composable @ReadOnlyComposable get() = opaqueSeparatorP.value
    val systemBackground: Color @Composable @ReadOnlyComposable get() = systemBackgroundP.value
    val secondarySystemBackground: Color @Composable @ReadOnlyComposable get() = secondarySystemBackgroundP.value
    val tertiarySystemBackground: Color @Composable @ReadOnlyComposable get() = tertiarySystemBackgroundP.value
    val groupedBackground: Color @Composable @ReadOnlyComposable get() = groupedBackgroundP.value
    val secondaryGroupedBackground: Color @Composable @ReadOnlyComposable get() = secondaryGroupedBackgroundP.value
    val red: Color @Composable @ReadOnlyComposable get() = redP.value
    val orange: Color @Composable @ReadOnlyComposable get() = orangeP.value
    val yellow: Color @Composable @ReadOnlyComposable get() = yellowP.value
    val green: Color @Composable @ReadOnlyComposable get() = greenP.value
    val mint: Color @Composable @ReadOnlyComposable get() = mintP.value
    val teal: Color @Composable @ReadOnlyComposable get() = tealP.value
    val cyan: Color @Composable @ReadOnlyComposable get() = cyanP.value
    val blue: Color @Composable @ReadOnlyComposable get() = blueP.value
    val indigo: Color @Composable @ReadOnlyComposable get() = indigoP.value
    val purple: Color @Composable @ReadOnlyComposable get() = purpleP.value
    val pink: Color @Composable @ReadOnlyComposable get() = pinkP.value
    val brown: Color @Composable @ReadOnlyComposable get() = brownP.value
    val gray: Color @Composable @ReadOnlyComposable get() = grayP.value
    val gray2: Color @Composable @ReadOnlyComposable get() = gray2P.value
    val gray3: Color @Composable @ReadOnlyComposable get() = gray3P.value
    val gray4: Color @Composable @ReadOnlyComposable get() = gray4P.value
    val gray5: Color @Composable @ReadOnlyComposable get() = gray5P.value
    val gray6: Color @Composable @ReadOnlyComposable get() = gray6P.value
    /** SwiftUI `Color.primary`: black / white. */
    val primary: Color @Composable @ReadOnlyComposable get() = labelP.value
}

// The settings grid on Android: every gap an inset-grouped page (Settings
// and the pages it pushes) is laid out by. Port of
// ios-native/Alma/Settings/SettingsGrid.swift, the same names with the
// same values; the desktop's is desktop-native/internal/app/settings_grid.go.
//
// iOS gets the card grid from the system List; here IosSection and IosRow
// draw it, from these numbers (iOS 26, measured), so every card on every
// page starts on one line, ends on one line, and sits the same distance
// from the next. The pages use the names, never a number of their own.
//
//   ┌ screen ───────────────────────────────────────┐
//   │← pagePadX →┌ card (cardRadius) ─────┐← pagePadX →│
//   │            │← cardPadX title  ctl →│          │
//   │            ├─ rule, cardPadX in ────┤          │
//   │            │ row: rowMinH           │          │
//   │            └────────────────────────┘          │
//   │              ↕ sectionGap                      │

package me.yetone.alma.design

import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.ui.unit.dp

object SettingsGrid {
    // The card grid.
    /** The screen's edge → a card's edge. */
    val pagePadX = 16.dp
    /** A card's edge → its rows' text and controls, and its rules' ends. */
    val cardPadX = 16.dp
    /** A card's corners. */
    val cardRadius = 26.dp
    /** A row's least height. */
    val rowMinH = 52.dp
    /** A text row's top and bottom (a two-line row measures 68.5). */
    val rowPadY = 15.dp
    /** A row whose title has a switch or a small segmented control beside it. */
    val controlRowPadY = 10.dp
    /** A full-width segmented control's row: 61 tall, the control 15.5 in. */
    val pickerRowTop = 15.5.dp
    val pickerRowBottom = 14.5.dp
    /** The hairline between a card's rows. */
    val rule = 1.dp

    // Around a card.
    /** A section header's top and bottom (17pt text, 20.5 from its centre to the card). */
    val headerTop = 8.5.dp
    val headerBottom = 10.5.dp
    /** A card → its footer's first line. */
    val footerTop = 7.67.dp
    /** A card, or its footer, → the next section (card to card is 58 across a header). */
    val sectionGap = 18.2.dp

    // The page.
    /** The sheet's top → its bar. */
    val sheetTop = 11.dp
    /** The navigation bar's height. */
    val navBarH = 54.dp
    /** Settings' bar → its first section's header. */
    val rootTop = 5.7.dp
    /** A pushed page's bar → its first, header-less, section (8 + 32 measured). */
    val pushedTop = 8.dp + 32.dp

    // Inside a row (SwiftUI's HStack(spacing: 12) around Spacer(minLength: 8)).
    /** A row's pieces side by side: an icon → its title, a title → its check. */
    val rowGapX = 12.dp
    /** The least room between a row's title and what trails it. */
    val trailingMinX = 8.dp
    /** A title → a trailing check: the HStack's gap either side of the spacer. */
    val checkGapX = rowGapX + trailingMinX + rowGapX
    /** A title → what trails it when nothing more follows (no check). */
    val trailingGapX = rowGapX + trailingMinX
    /** `LabeledContent`'s title → its value. */
    val valueGapX = 16.dp
    /** A value → the disclosure chevron or menu glyph after it. */
    val accessoryGapX = 8.dp
    /** A value → a menu's up-down glyph. */
    val menuGlyphGapX = 6.dp
    /** A spinner → its label. */
    val inlineGapX = 8.dp
    /** A row's leading icon column, so titles after icons line up. */
    val iconWidth = 24.dp
    /** The rule under a row with a leading icon: from the text (measured on iOS 26). */
    val iconRowRuleInset = 56.dp
    /** The rule under a colour scheme row: from the text past the swatch (measured). */
    val swatchRowRuleInset = 98.dp
    /** A row's title → the line under it (a subtitle, a status). */
    val subtitleGapY = 3.dp
    /** A row's title → a preview of what it picks (a font's sample line). */
    val sampleGapY = 5.dp
    /** [sampleGapY] in JetBrains Mono: its line sits a pixel short of SF Mono's (rows pitched 70.3 against iOS's 70.7 at 5). */
    val monoSampleGapY = 5.33.dp
    /** A row's title → a progress bar or field under it. */
    val stackGapY = 8.dp
    /** A small segmented control beside a title. */
    val inlinePickerW = 160.dp
    /** A row's menu (the live-translation languages). */
    val rowMenuW = 200.dp
    val rowMenuOffsetX = (-12).dp
    val rowMenuOffsetY = 48.dp

    // A plain list (the connection log), edge to edge.
    /** A plain list row's top and bottom: the 6pt insets and ~1.5 more. */
    val plainRowPadY = 7.5.dp
    /** A plain list row's least height inside its padding (52 in all). */
    val plainRowMinH = 37.dp
    val plainRowGapX = 6.dp
    val plainRowGapY = 2.dp

    // Pieces inside controls.
    val progressH = 4.dp
    val progressRadius = 2.dp
    val tagPadX = 5.dp
    val tagPadY = 1.dp
    val tagRadius = 4.dp

    /** A colour scheme's swatch. */
    object Swatch {
        val width = 66.dp
        val height = 38.dp
        val padX = 8.dp
        val radius = 8.dp
        val border = 0.5.dp
        val lineGapY = 5.dp
        val dot = 6.dp
        val dotGapX = 3.dp
    }

    /** A text row's insets. */
    val rowPadding = PaddingValues(horizontal = cardPadX, vertical = rowPadY)
    /** A row with a switch or small segmented control beside its title. */
    val controlRowPadding = PaddingValues(horizontal = cardPadX, vertical = controlRowPadY)
    /** A full-width segmented control's row. */
    val pickerRowPadding = PaddingValues(start = cardPadX, end = cardPadX, top = pickerRowTop, bottom = pickerRowBottom)
}

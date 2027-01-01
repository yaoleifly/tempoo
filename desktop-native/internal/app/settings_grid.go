package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The settings grid: every gap a Settings page is laid out by. Pages and
// their kits use these names, never a number of their own, so every card
// on every page starts on one line, ends on one line, and sits the same
// distance from the next.
//
//	┌ content area ────────────────────────────────────────────┐
//	│ ← sgPagePadX →┌ card ─────────────────────┐← sgPagePadX → │
//	│               │← sgCardPadX  text  ctrl sgCardPadX →│     │
//	│               ├──── sgRule (edge to edge) ──────────┤     │
//	│               │ row: sgRowH tall at least           │     │
//	│               └─────────────────────────────────────┘     │
//	│                 ↕ sgCardGap                               │
//	│               Section title  ↕ sgTitleGap                 │
//	│               ┌ card ───────────────────────────────┐     │
//
// The page column is at most sgPageMaxW wide and centred in the content
// area, so a wide window does not stretch the rows past reading width;
// below that every page is as wide as the window lets it be.
const (
	sgPagePadX   = 20  // content area's sides → the cards' outer edges
	sgPageTop    = 4   // the section header → the first block (the header has its own room below)
	sgPagePadY   = 20  // the last block → the content area's bottom
	sgPageMaxW   = 880 // the page column's widest (cards' outer width)
	sgHeaderPadY = 13  // the section header's top and bottom (its title is swTitleLH tall)

	sgCardGap  = 16 // one card, section or page-level block → the next
	sgTitleGap = 6  // a section title → its card
	sgCardPadX = 14 // a card's edge → its text and controls, both sides: Magpie's .row.pref
	sgCardPadY = 12 // a card's edge → its first and last line
	sgRadius   = 12 // a card's corners (and a row's hover fill): Magpie's .list
	sgRule     = 1  // a card's border and the hairline between its rows

	sgRowH    = 48 // a row's least height (a title beside its control): Magpie's .row
	sgRowPadY = 8  // a row's top and bottom (Magpie's .row.pref)
	sgRowGapX = 20 // a row's title → its control
	sgStackY  = 12 // between pieces stacked inside a card or a row (a field below a title)
	sgFieldY  = 8  // a field's label → the field
	sgInlineX = 8  // controls side by side (buttons in a footer, chips)
	sgTextY   = 2  // a title → its one-line description
	sgIconX   = 6  // an icon → its label
	sgBadgeX  = 6  // a title → the badge after it

	// Pieces inside controls, so a kit or a page names them too.
	sgChipPadX    = 8 // a chip's / badge's sides
	sgChipPadY    = 2 // a chip's / badge's top and bottom
	sgInputPadX   = 10
	sgDialogPad   = 16    // a dialog's sides, top and bottom
	sgDialogGap   = 16    // between a dialog's header, body and footer
	sgListItemPad = 10    // a list item's sides inside a list card (a provider, an MCP server)
	sgButtonX     = 12    // a button's sides
	sgButtonSmX   = 10    // a small button's sides
	sgCheckBox    = 13    // a checkbox's square
	sgCheckX      = 10    // a checkbox or radio → its caption
	sgSwitchInset = 1.625 // a switch's thumb inside its track: (19.5 - 16.25) / 2
	sgMenuOffset  = 7     // a select's list below its trigger (sideOffset 4 + translate-y-1)
	sgMenuCheckX  = 26    // a menu item's right side: room for its check mark
)

// The step scale for the insides of controls, popovers, menus, dialogs
// and previews (a chip's sides, a menu's items): every small inset there
// is one of these, never a number of its own.
const (
	sgStep2  = 2
	sgStep4  = 4
	sgStep6  = 6
	sgStep8  = 8
	sgStep10 = 10
	sgStep12 = 12
	sgStep16 = 16
	sgStep20 = 20
	sgStep24 = 24
)

// sgCardBG is a settings card's fill: Magpie's .list, --card (white in
// the light look) on the window's --bg.
func sgCardBG(p *theme.Palette) ui.Color {
	return p.Card
}

// sgCardBox is a settings card's frame: fill, border, corners and shadow,
// no padding and no gap. Every card on a settings page is this box.
func sgCardBox(c *ui.Context, p *theme.Palette) ui.Element {
	return sgMark(sgProbeCard, w3Etched(ui.Column(c).Radius(sgRadius).Border(sgRule, p.Border).Background(sgCardBG(p)))) // w3_retro.go
}

// sgCard is a card holding free-form content: sgCardPadX in from its
// sides, sgCardPadY from its top and bottom (the density's, sgPadY), its
// pieces sgStackY apart.
func sgCard(c *ui.Context, p *theme.Palette, fn func()) ui.Element {
	return sgCardBox(c, p).Padding(sgPadY(), sgCardPadX).Gap(sgStackY).Children(fn)
}

// sgPage is a page's root column, inside the content area's sgPagePadX:
// at most sgPageMaxW wide and centred, its cards and sections sgCardGap
// apart.
func sgPage(c *ui.Context, fn func()) ui.Element {
	return sgMark(sgProbePage, ui.Column(c).WidthPercent(100).MaxWidth(sgPageMaxW).AlignSelf(ui.Center).Gap(sgCardGap)).Children(fn)
}

// sgStack is a run of cards or sections inside a page, sgCardGap apart:
// a part of a page drawn by its own function.
func sgStack(c *ui.Context, fn func()) ui.Element {
	return ui.Column(c).Gap(sgCardGap).Children(fn)
}

// sgSection is a title over the card (or block) fn draws, sgTitleGap
// apart; the title is in line with the card's text.
func sgSection(c *ui.Context, p *theme.Palette, title string, fn func()) ui.Element {
	return sgMark(sgProbeSection, ui.Column(c).Gap(sgTitleGap)).Children(func() {
		if title != "" {
			sgSectionTitle(c, p, title)
		}
		fn()
	})
}

// sgSectionTitle is a section's title, in line with the rows' text: a
// quiet caption over the card rather than a heading. 12px, a step
// under the rows it names, as the rows in the card are at 13.
func sgSectionTitle(c *ui.Context, p *theme.Palette, title string) ui.Element {
	return mgLabelText(c, p, title).FontSize(12).LineHeight(1.4).Padding(sgTitlePadY, sgTitlePadX, 0, sgTitlePadX).TextAlign(ui.Start)
}

// A section title's insets: it starts where the rows' text starts, not on
// the card's edge, so the caption and what it names read as one column.
const (
	sgTitlePadX = sgRule + sgCardPadX
	sgTitlePadY = 4
)

// sgBlock is page-level content that is not a card (a list, a table, a
// chart, a full-width button): it spans the page column, the cards'
// outer edges, and is sgCardGap from what is above and below it.
func sgBlock(c *ui.Context, fn func()) ui.Element {
	return sgMark(sgProbeBlock, ui.Column(c).AlignSelf(ui.Stretch)).Children(fn)
}

// sgInset is content in line with the cards' text but outside a card
// (a hint under a card, a toolbar over a list): sgRule+sgCardPadX in on
// both sides.
func sgInset(c *ui.Context, fn func()) ui.Element {
	return sgMark(sgProbeBlock, ui.Column(c).Padding(0, sgRule+sgCardPadX)).Children(fn)
}

// sgRuleLine is the hairline between a card's rows, edge to edge.
func sgRuleLine(c *ui.Context, p *theme.Palette) ui.Element {
	return ui.Box(c).Height(sgRule).Shrink(0).Background(p.Border.Alpha(0.6))
}

// sgPadY is a card's top and bottom at the UI density (ui.density):
// compact sgCardPadY, more for comfortable and spacious. The sides stay
// sgCardPadX at every density, so the edges line up whatever it is.
func sgPadY() float32 {
	switch d, _ := polDensity.Load().(string); d {
	case "comfortable":
		return sgCardPadY * 1.25
	case "spacious":
		return sgCardPadY * 1.5
	}
	return sgCardPadY
}

// The pieces of particular pages: forms, lists, tables, menus, tabs,
// notices and empty states. Every page that draws one uses its name here.
const (
	// Forms and text.
	sgTight        = 4                                   // the tightest step: an icon beside a small label, small text stacked tight, a tag's sides
	sgHintY        = 6                                   // a field → the hint under it
	sgFieldX       = 12                                  // fields side by side in a card (the Activity Recorder's number fields)
	sgInputPadY    = 3                                   // a text field's top and bottom (its height is swControlH)
	sgInputIcon    = 16                                  // a leading icon in an input
	sgInputIconPad = sgInputPadX + sgInputIcon + sgIconX // an input's text start after its leading icon
	sgAreaH        = 52                                  // a multi-line text field's least height
	sgAreaPadY     = 6                                   // its top and bottom (its sides are sgInputPadX)
	sgStepTitleY   = 1                                   // a numbered step's title dropped to centre on its 20pt number
	sgDialogTextY  = 6                                   // a dialog's title → its description

	// Lists and tables.
	sgCardListGap = 10  // one item of a list inside a card → the next
	sgSplitListW  = 208 // the providers list beside the provider's card
	sgCheckBadge  = 16  // the check on a selected choice's corner
	sgSelected    = 2   // a choice's border when it can be selected (an app icon)

	// Empty and loading states.
	sgEmptyPadY     = 24  // an empty or loading state's top and bottom, inside a card
	sgEmptyPageY    = 40  // a page-wide empty, loading or error state's top and bottom
	sgEmptyIconY    = 12  // an empty state's icon → its text
	sgEmptyTextY    = 6   // an empty state's text → the line under it
	sgSupportEmptyH = 168 // the support chat's empty state
	sgPreviewMinH   = 78  // the support export preview's least height

	// Popovers and menus.
	sgMenuGap      = 4 // a popover → the trigger it hangs from
	sgMenuItemPadX = 6 // a menu item's sides
	sgMenuItemPadY = 4 // a menu item's top and bottom

	// Chips, tags, dots and code.
	sgChipGap    = 4 // chips and tags side by side (and their wrapped rows)
	sgChipIconX  = 4 // a chip's icon → its label
	sgTagRadius  = 4 // a tag's, a bar's corners
	sgPill       = 999
	sgDot        = 8 // a status dot
	sgDotSm      = 6 // a small status dot
	sgCodeRadius = 4 // its corners

	// Tab strips.

	// Boxes inside a card.
	sgNotePad    = 10 // a notice inside or under a card (an error, a hint): its padding
	sgNoteRadius = 6  // its corners
	sgNestPad    = 10 // a box nested in a card (a hook's rule, an expanded detail): its padding
	sgNestGap    = 8  // the pieces inside it
	sgNestRadius = 6  // its corners
	sgSwatchGap  = 10 // the theme tiles of the Color Scheme grid
	sgTileH      = 48 // a theme tile's picture

	// Small buttons.
	sgButtonIconPadX = 8  // a small button's sides when it leads with an icon
	sgTinyBtn        = 20 // a text-xs ghost button's height (View Content, the trash can)
	sgTinyPad        = 8  // its sides
	sgActH           = 22 // a group's own buttons at the end of its caption, a row's icon button
	sgChipH          = 24 // a chip one picks (a category, an agent)

	// Charts and gauges.
	sgBarGap = 1   // the bars of a chart
	sgHalf   = 0.5 // a heatmap cell's nudge onto the pixel grid

	// sgChromeH is what the window spends above a settings page's scroll
	// area, the section header, until a frame has measured it (pageTop):
	// a page that fills the window's height (Providers) knows its own.
	sgChromeH = 2*sgHeaderPadY + swTitleLH
)

// ---- pieces ----

// sgToolbar is a page-level row of controls (a search field, a select,
// buttons) spanning the page column: its first control starts on the
// cards' left edge and its last ends on their right edge. It returns the
// row, so a caller can justify it.
func sgToolbar(c *ui.Context, fn func()) ui.Element {
	var row ui.Element
	sgBlock(c, func() {
		row = ui.Row(c).AlignItems(ui.Center).Gap(sgInlineX).Children(fn)
	})
	return row
}

// sgEmpty is an empty, loading or error state on the page column: a
// centred column sgEmptyPageY from what is above and below it.
func sgEmpty(c *ui.Context, fn func()) ui.Element {
	return sgBlock(c, func() {
		ui.Column(c).AlignItems(ui.Center).Padding(sgEmptyPageY, 0).Children(fn)
	})
}

// sgSpinner is a page (or a list) still loading: the spinner, size big,
// in an sgEmpty.
func sgSpinner(c *ui.Context, p *theme.Palette, size float32) ui.Element {
	return sgEmpty(c, func() {
		ic := ui.Icon(c, siLoaderCircle).Size(size, size).TextColor(p.MutedForeground)
		g4Spin(ic, ic)
	})
}

// sgEmptyIcon is an empty state's faded icon, sgEmptyIconY over its text.
func sgEmptyIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, size float32) ui.Element {
	return ui.Icon(c, icon).Size(size, size).TextColor(p.MutedForeground).Opacity(0.5).Margin(0, 0, sgEmptyIconY, 0)
}

// sgNote is a notice box (an error, a hint): an icon beside its text,
// sgNotePad inside its border.
func sgNote(c *ui.Context, border, bg ui.Color) ui.Element {
	return ui.Row(c).Padding(sgNotePad).Radius(sgNoteRadius).Border(sgRule, border).Background(bg).Gap(sgIconX).AlignItems(ui.Start)
}

// sgRowFree is a row of the group (sGroup) being drawn whose title column
// is free-form (left: a title, its hints, an error) beside its control
// (right): sRow's padding, height, hairline and probes.
func sgRowFree(c *ui.Context, p *theme.Palette, left, right func()) ui.Element {
	sgRowRule(c, p)
	return ui.Column(c).Padding(sgRowPadY, sgCardPadX).Justify(ui.Center).MinHeight(sgRowH).Children(func() {
		ui.Row(c).Gap(sgRowGapX).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinHeight(swControlH).Children(func() {
			sgMark(sgProbeRowText, ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY)).Children(left)
			sgMark(sgProbeRowCtl, ui.Row(c).Shrink(0).Gap(sgIconX).AlignItems(ui.Center).Justify(ui.End)).Children(right)
		})
	})
}

// ---- probe ----

// What the layout tests measure: each card, page-level block and page
// root drawn in a frame, when sgProbe is set.
const (
	sgProbeCard    = iota // a card's frame
	sgProbeBlock          // page-level content that is not a card
	sgProbePage           // the page column
	sgProbeSection        // a section: its title over its card
	sgProbeRowText        // a row's title column
	sgProbeRowCtl         // a row's controls
)

type sgProbed struct {
	kind int
	r    ui.Rect // the element's box in the frame before (a settled page's)
}

// sgProbe collects what sgMark marks while it is non-nil (tests only).
var sgProbe *[]sgProbed

// sgMark records e for the layout tests and returns it.
func sgMark(kind int, e ui.Element) ui.Element {
	if sgProbe != nil {
		*sgProbe = append(*sgProbe, sgProbed{kind, e.Bounds()})
	}
	return e
}

package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The shadcn/ui pieces the settings sections are built from, at the
// Settings window's geometry: the compact density (root font 13px) and
// .settings-shell's 12px corners.

// sCard is a settings card of free-form content (settings_grid.go sgCard).
func sCard(c *ui.Context, p *theme.Palette, fn func()) ui.Element { return sgCard(c, p, fn) }

// sCardFrame is sCard's box without its padding or children.
func sCardFrame(c *ui.Context, p *theme.Palette) ui.Element { return sgCardBox(c, p).Gap(sgStackY) }

// sStack is space-y-N: a column whose children are gap apart.
func sStack(c *ui.Context, gap float32, fn func()) ui.Element {
	return ui.Column(c).Gap(gap).Children(fn)
}

// sH3 is h3 text-lg font-medium mb-N.
func sH3(c *ui.Context, p *theme.Palette, s string, mb float32) ui.Element {
	return ui.Text(c, s).FontSize(swTitleSize).FontWeight(500).LineHeight(swTitleLH/swTitleSize).TextColor(p.Foreground).Margin(0, 0, mb, 0)
}

// sDesc is p text-xs text-muted-foreground mb-N.
func sDesc(c *ui.Context, p *theme.Palette, s string, mb float32) ui.Element {
	return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, mb, 0)
}

// sLabel is label text-sm font-medium. Stacked over a field it gets
// index.css's 0.75rem caption margin (fieldLabel).
func sLabel(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
}

// sLink is the inline text-primary "Learn more" link with its
// external-link icon (hover:text-primary/80, transition-colors).
func sLink(c *ui.Context, p *theme.Palette, s string) ui.Element {
	b := ui.ButtonBase(c).Gap(sgStep4).AlignItems(ui.Center).Label(s).AlignSelf(ui.Start)
	fg := p.Primary
	if b.Hovered() {
		fg = p.Primary.Alpha(0.8)
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	return b.Children(func() {
		ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		ui.Icon(c, siExternalLink).Size(9.75, 9.75).TextColor(fg)
	})
}

// ---- Button ----

// btnVariant is one of Alma's text buttons, Magpie's .text family
// (app.css): there is ONE text button in the app — mgBtn — and every kit
// (settings pages, Herdr, projects, the updater, dialogs) draws through
// it. A hand-rolled ButtonBase with its own fills is how two buttons side
// by side ended up with different corners and greys (btn_guard_test.go
// keeps it that way).
type btnVariant int

const (
	btnPrimary     btnVariant = iota // .text.primary: accent fill, brightness(1.08) on hover
	btnOutline                       // .ag-add: --pill fill, --pill-hover on hover (the secondary button)
	btnOutlineSm                     // btnOutline at the small size
	btnGhost                         // .text: no fill until hovered
	btnDestructive                   // .danger-fill: --red fill
	btnDanger                        // .text.danger: red text, --red-soft on hover
)

// btnOpt is an mgBtn: a variant, a size, and an optional leading icon
// (spinning when Spin, using luLoaderCircle when Icon is nil — a busy
// state keeps the button's shape).
type btnOpt struct {
	V        btnVariant
	Sm       bool // 26 high, 10 at the sides
	Icon     *ui.SVG
	Spin     bool
	Label    string
	Keys     string // the shortcut that does the same, in a keycap after the label
	Disabled bool
	IconOnly bool // a square button with just the icon; Label is its tooltip
}

type btnBgKey struct{}

// sButton is a text button with no icon.
func sButton(c *ui.Context, p *theme.Palette, v btnVariant, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: v, Label: label, Disabled: disabled})
}

// sButtonIcon is a text button with a leading icon, spinning when spin.
func sButtonIcon(c *ui.Context, p *theme.Palette, v btnVariant, icon *ui.SVG, spin bool, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: v, Icon: icon, Spin: spin, Label: label, Disabled: disabled})
}

// btnColors is a variant's fill and label colour.
func btnColors(p *theme.Palette, v btnVariant, hovered bool) (bg, fg ui.Color) {
	switch v {
	case btnPrimary:
		bg, fg = p.Primary, p.PrimaryForeground
		if hovered {
			bg = p.Primary.Mix(ui.Hex("#ffffff"), 0.08) // filter: brightness(1.08)
		}
	case btnDestructive:
		bg, fg = p.Destructive, ui.Hex("#ffffff")
		if p.Dark {
			fg = ui.Hex("#14142a") // --confirm-fg on --red in dark
		}
		if hovered {
			bg = p.Destructive.Mix(ui.Hex("#ffffff"), 0.08)
		}
	case btnOutline, btnOutlineSm:
		bg, fg = p.Muted, p.Foreground // --pill
		if hovered {
			bg = pillHover(p) // --pill-hover
		}
	case btnGhost:
		bg, fg = ui.Transparent, mgCtlFg(p)
		if hovered {
			bg, fg = p.Muted, p.Foreground
		}
	case btnDanger:
		bg, fg = ui.Transparent, p.Destructive
		if hovered {
			bg = p.Destructive.Alpha(0.12) // --red-soft
		}
	}
	return bg, fg
}

// mgBtn is THE text button: Magpie's .text — 27 high (26 small), radius
// 6, 12.5px/500 label, fills with no edge or shadow, scale(.96) while
// pressed, ui.density and the retro themes applied, disabled at half
// opacity (mygo's Disabled; another Opacity would dim it to a quarter).
func mgBtn(c *ui.Context, p *theme.Palette, o btnOpt) ui.Element {
	h, px := float32(swControlH), float32(sgButtonX)
	if o.Sm || o.V == btnOutlineSm {
		h, px = 26, sgButtonSmX
	}
	b := ui.ButtonBase(c).Height(h).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).Gap(sgIconX).
		Label(o.Label).Disabled(o.Disabled)
	if o.IconOnly {
		b.Width(h).Tooltip(o.Label)
	} else {
		b.Padding(0, px)
	}
	polDenBtn(b, h, o.IconOnly) // ui.density (sx)
	hovered := b.Hovered() && !o.Disabled
	bg, fg := btnColors(p, o.V, hovered)
	b.Background(bg)
	v := o.V
	if v == btnDanger {
		v = btnGhost // retro skins leave it a text button
	}
	fg = w3Button(b, v, hovered, b.Pressed() && !o.Disabled, fg) // w3_retro.go
	mgPress(b, .96, b.Pressed() && !o.Disabled)
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() {
		icon := o.Icon
		if icon == nil && o.Spin {
			icon = luLoaderCircle
		}
		if icon != nil {
			var spin time.Duration
			if o.Spin {
				spin = 900 * time.Millisecond
			}
			mcIconSwap(c, "btn-ic", icon, 13, fg, 0, 0, spin)
		}
		if !o.IconOnly {
			lbl := ui.Text(c.Key("btn-lbl"), o.Label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).MaxLines(1)
			mcBlurSettle(c, lbl, o.Label, true)
			if o.Keys != "" {
				keycap(c.Key("btn-key"), o.Keys, fg.Alpha(.75), fg.Alpha(.1))
			}
		}
	})
}

// sIconButton is Magpie's .icon: no ground until the pointer is on it,
// then --pill, the glyph --muted turning --fg.
func sIconButton(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, w, h float32) ui.Element {
	b := ui.ButtonBase(c).Size(w, h).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = w3Button(b, btnOutline, b.Hovered(), b.Pressed(), fg) // w3_retro.go
	mgPress(b, .9, b.Pressed())
	return b.Children(func() { ui.Icon(c, icon).Size(15, 15).TextColor(fg) })
}

// ---- Switch ----

type switchThumbKey struct{}

// sSwitch is Magpie's .lib-switch: a 32×19 track, --line when off and
// --fg when on, with a 15px white knob 2px inside that slides 13 over.
// It reports whether it was toggled.
func sSwitch(c *ui.Context, p *theme.Palette, label string, on bool) bool {
	b := ui.ButtonBase(c).Label(label).Shrink(0)
	switchIn(c, p, b, on)
	pressed := sTakeRowPress()
	return b.Clicked() || sTakeEnter() || pressed
}

// sRowText is the text of the row whose control is being drawn, nil once
// the row's switch has taken it (sTakeRowPress).
var sRowText *ui.Element

// sTakeRowPress reports a click on the row's text, which flips the row's
// switch as a label's does: the first switch the control draws. Rows
// without a switch never ask, so their text stays plain.
func sTakeRowPress() bool {
	t := sRowText
	sRowText = nil
	return t != nil && t.Clicked()
}

// switchIn sizes b and draws the one switch into it: Magpie's under the
// modern themes, the retro well under Win98 / XP / Longhorn. Every switch
// in every window — settings, composer popovers, dialogs, the herdr chip —
// is this one, at this size: a smaller "dense" switch beside a full one
// read as two different controls (user, 2026-12-11: 对齐样式).
func switchIn(c *ui.Context, p *theme.Palette, b ui.Element, on bool) {
	if sWords { // in the command palette (palette_settings.go)
		palSwitchWord(c, p, b, on)
		return
	}
	if w3On() { // the retro switch keeps its own well (z6r_controls.go)
		b.Size(35.75, 19.5).Radius(9.75).Padding(sgSwitchInset).Justify(ui.Start).AlignItems(ui.Center)
		z6rSwitch(c, b, on)
		return
	}
	b.Size(mgSwitchW, mgSwitchH)
	mgSwitch(c, p, b, on, mgSwitchH, mgSwitchKnob)
}

// mgSwitch draws Magpie's switch into b, a button already w wide and h
// tall: --line off and --fg on, a white knob 2px inside sliding to the far
// end. Call it through switchIn, which gives every switch one size.
func mgSwitch(c *ui.Context, p *theme.Palette, b ui.Element, on bool, h, knobD float32) bool {
	inset := (h - knobD) / 2
	b.Radius(h / 2).Padding(inset).Justify(ui.Start).AlignItems(ui.Center)
	bg := mgSwitchOff(p)
	knob := ui.Hex("#ffffff")
	if on {
		bg = p.Foreground
		knob = p.Card
		if p.Dark {
			knob = p.Background
		}
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	// LayoutBounds (pre-transform) so a visual Scale — e.g. a popover's
	// opening animation or a scaled wrapper — never shrinks maxX in local
	// coordinates and leaves the knob short of the right end (Discord: WHJXHC).
	maxX := b.LayoutBounds().W - 2*inset - knobD
	if maxX <= 0 { // the first frame, before layout
		maxX = knobD * 13 / 15
	}
	x := float32(0)
	if on {
		x = maxX
	}
	stretch := float32(0)
	if c.Preferences().ReduceMotion {
		x = b.Jump(switchThumbKey{}, x)
	} else {
		x = b.Spring(switchThumbKey{}, x, mcSpringSwitch)
		if b.Pressed() {
			stretch = 2.5
		}
		stretch = max(0, b.Spring(mcSwitchStretchKey{}, stretch, mcSpringSnappy))
	}
	frac := float32(0)
	if maxX > 0 {
		frac = min(max(x/maxX, 0), 1)
	}
	drawX := max(-0.5, min(x-stretch*frac, maxX-stretch+0.5))
	b.Children(func() {
		ui.Box(c).Size(knobD+stretch, knobD).Radius(knobD/2).Background(knob).
			Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.25)).Translate(drawX, 0)
	})
	return b.Clicked()
}

// mgSwitchOff is the track of a switch that is off: --line, and in the
// dark look (where --line is too near the card) a grey a tenth of the way
// from the card to the text. It is never the palette's Accent, which a
// base46 dark theme sets to its green, so off read as on.
func mgSwitchOff(p *theme.Palette) ui.Color {
	if p.Dark {
		return p.Card.Mix(p.Foreground, 0.1)
	}
	return p.Border
}

// Magpie's switch and pick, in every window.
const (
	mgSwitchW    = 32
	mgSwitchH    = 19
	mgSwitchKnob = 15
	mgPickH      = swControlH
	mgPickRadius = 7
	mgPickPadL   = 9  // .proto.pick: padding 0 6 0 9
	mgNavGap     = 9  // .side-nav a: gap 9
	mgCrumbGap   = 7  // the crumb header: icon to title
	mgListGap    = 1  // a list of nav rows
	mgNavGlTop   = 14 // .nav-gl: room above a group label
)

// ---- Checkbox ----

// sCheckbox is a label.flex.items-center.gap-3 around the Radix Checkbox
// (size-4, rounded 4px, border-foreground/50, checked bg-primary) and its
// text-sm font-medium caption. It reports whether it was toggled.
func sCheckbox(c *ui.Context, p *theme.Palette, label string, on, dim bool) bool {
	row := ui.ButtonBase(c).Gap(sgCheckX).AlignItems(ui.Center).Label(label).AlignSelf(ui.Start)
	if dim {
		row.Opacity(0.5)
	}
	row.Children(func() {
		sCheckMark(c, p, on, row.Pressed() && !dim)
		ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
	})
	return row.Clicked()
}

// sCheckMark is a check box's square, for a row that is itself the button.
func sCheckMark(c *ui.Context, p *theme.Palette, on, pressed bool) {
	box := ui.Box(c).Size(sgCheckBox, sgCheckBox).Radius(4).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	if on {
		box.Background(p.Primary).Border(1, p.Primary)
	} else {
		box.Border(1, p.Foreground.Alpha(0.5))
		if p.Dark {
			box.Background(p.Input.Alpha(0.3))
		}
	}
	box.Transition(colorFade(hoverDuration))
	mgPress(box, .9, pressed)
	if !z6rCheckbox(c, box, on) { // z6: the retro checkbox (z6r_controls.go)
		mcCheckMark(c, box, siCheck, 11.375, p.PrimaryForeground, on)
	}
}

// sHint is a few quiet words under a dialog's field, in line with it, mt
// below it.
func sHint(c *ui.Context, p *theme.Palette, s string, mt float32) ui.Element {
	return sDesc(c, p, s, 0).Margin(mt, 0, 0, 0)
}

// ---- Select ----

type selOpt struct{ value, label string }

type selectState struct {
	open bool
	pres presence
	h    float32
	spin bool   // a Loader2 before the value (the Appshots hotkey select)
	hint string // shown while nothing is picked

	// The keyboard's row while the command palette has the list open
	// (palette_settings.go): nav is the arrows pressed since the last
	// frame, take Enter, reveal a row to scroll to.
	keyed, take, reveal bool
	hi, nav             int
}

func (s *settingsWindow) anySelectOpen() bool {
	for _, st := range s.sel {
		if st.open {
			return true
		}
	}
	return false
}

// keys moves the keyboard's row by the arrows pressed, and answers it: -1
// while the list was opened with the pointer and no arrow came since.
func (st *selectState) keys(n int) int {
	if !st.open || n == 0 {
		st.keyed, st.nav = false, 0
		return -1
	}
	if st.nav != 0 {
		if st.keyed {
			st.hi += st.nav
		} else {
			st.keyed, st.hi = true, 0
		}
		st.nav, st.reveal = 0, true
	}
	if !st.keyed {
		return -1
	}
	st.hi = min(max(st.hi, 0), n-1)
	return st.hi
}

func (s *settingsWindow) selState(id string) *selectState {
	if s.sel == nil {
		s.sel = map[string]*selectState{}
	}
	st := s.sel[id]
	if st == nil {
		st = &selectState{}
		s.sel[id] = st
	}
	return st
}

type selItemKey struct{}

// pickOpt is an mgPick's look: its label (muted while empty: a
// placeholder), whether its list is open, and what it draws instead of or
// before the label.
type pickOpt struct {
	label    string
	font     string // the label's own face (a font's name in that font, an ID)
	open     bool
	empty    bool
	disabled bool
	spin     bool              // a spinner before the label
	lead     func(fg ui.Color) // an icon before the label
	body     func(fg ui.Color) // drawn in the label's place
}

// mgPick is THE button that opens a list: Magpie's .proto.pick, no edge,
// the --pill ground, --pill-hover and --fg while the pointer is on it or
// its list is open, and one chevron that turns over as it opens. Selects,
// comboboxes and model pickers all draw it, so two side by side match.
func mgPick(c *ui.Context, p *theme.Palette, key string, o pickOpt) ui.Element {
	trig := ui.ButtonBase(c.Key(key)).Height(mgPickH).Padding(0, sgStep6, 0, mgPickPadL).Radius(mgPickRadius).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgIconX).MinWidth(0).Label(o.label).Disabled(o.disabled)
	bg, fg := p.Muted, p.SecondaryFg
	if (trig.Hovered() || o.open) && !o.disabled {
		bg, fg = pillHover(p), p.Foreground
	}
	mgPress(trig, .98, trig.Pressed() && !o.disabled)
	trig.Background(bg).Transition(colorFade(hoverDuration))
	z6rSelect(trig) // z6: the retro white field (z6r_controls.go)
	return trig.Children(func() {
		if o.spin {
			g4Spin(trig, ui.Icon(c, siLoaderCircle).Size(9.75, 9.75).Shrink(0).TextColor(p.Foreground).Opacity(0.6).Margin(0, -sgStep2, 0, 0))
		}
		if o.lead != nil {
			o.lead(fg)
		}
		if o.body != nil {
			ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Grow(1).Shrink(1).MinWidth(0).Children(func() { o.body(fg) })
		} else {
			tc := fg
			if o.empty {
				tc = p.MutedForeground
			}
			lbl := ui.Text(c.Key("val"), o.label).FontSize(12).LineHeight(1.35).TextColor(tc).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start)
			if o.font != "" {
				lbl.Font(o.font)
			}
			mcBlurSettle(c, lbl, o.label, false)
		}
		ch := ui.Icon(c.Key("chev"), siChevronDown).Size(12, 12).Shrink(0).TextColor(fg).Opacity(0.7)
		mcChevron(c, ch, o.open)
	})
}

// sSelect is SelectTrigger className="w-full" with its popper
// SelectContent: a 29.25 bordered trigger (px-3 py-2, 12px corners,
// chevron opacity-50) over a bg-popover list of 26px items that opens
// below it, 4px off and translate-y-1, with tw-animate-css's fade + zoom
// + slide-in-from-top-2. It returns the picked value and whether one was
// picked.
func (s *settingsWindow) sSelect(c *ui.Context, p *theme.Palette, id, value string, opts []selOpt) (string, bool) {
	st := s.selState(id)
	cur := value
	for _, o := range opts {
		if o.value == value {
			cur = o.label
		}
	}
	if value == "" && st.hint != "" {
		cur = st.hint
	}
	// Radix items can't have an empty value, so an empty value is always the
	// placeholder.
	trig := mgPick(c, p, "select-"+id, pickOpt{label: cur, open: st.open, empty: value == "", spin: st.spin})
	if s.m2SelRadius > 0 { // m2: outside .settings-shell
		trig.Radius(min(s.m2SelRadius, mgPickRadius))
	}
	if trig.Clicked() {
		st.open, st.keyed = !st.open, false
	}
	if sTakeEnter() {
		st.open, st.keyed, st.reveal, st.hi = true, true, true, 0
		for i, o := range opts {
			if o.value == value {
				st.hi = i
			}
		}
	}
	picked, ok := "", false
	hi := st.keys(len(opts))
	if st.take && st.open && hi >= 0 {
		picked, ok = opts[hi].value, true
		st.open = false
	}
	st.take = false
	shown := mpSelectShown(&st.pres, st.open) // mp_settings.go: Radix Select closes at once
	if !shown {
		return picked, ok
	}
	open := st.open
	sPopUp(open)
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		// sideOffset 4 plus data-[side=bottom]:translate-y-1.
		panel.Margin(sgMenuOffset, 0, 0, 0)
		tw := trig.Bounds().W
		popShadow(panel.MinWidth(max(tw, 104)).MaxHeight(300).Padding(sgStep4).Radius(radiusMd).Clip().
			Background(p.Popover).Border(1, p.Border), p)
		_, wh := c.Size()
		ab := trig.Bounds()
		if h := panel.Bounds().H; h > 0 {
			st.h = h
		}
		if st.h > 0 && ab.Y+ab.H+sgMenuOffset+st.h > wh {
			st.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			st.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Scroll(c).Children(func() {
				for i, o := range opts {
					checked := o.value == value
					it := ui.ButtonBase(c.Key(o.value)).Height(26).Padding(0, sgMenuCheckX, 0, sgIconX).Radius(radiusSm).AlignItems(ui.Center).Label(o.label)
					if i < len(opts)-1 {
						it.Margin(0, 0, sgStep2, 0)
					}
					// Magpie's .row-menu: the row under the pointer is --pill;
					// the chosen one says so by its check alone.
					if it.Hovered() || i == hi {
						it.Background(rowMenuHover(p))
					}
					if i == hi && st.reveal {
						it.ScrollIntoView()
						st.reveal = false
					}
					it.Transition(colorFade(hoverDuration))
					it.Children(func() {
						ui.Text(c, o.label).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
						if checked {
							ui.Icon(c, siCheck).Size(13, 13).TextColor(p.MutedForeground).Absolute().Right(6.5).Top(6.5)
						}
					})
					if it.Clicked() && open {
						picked, ok = o.value, true
						st.open = false
					}
				}
			})
		})
	})
	if open && !shown {
		st.open = false
	}
	return picked, ok
}

// settingsSelectMenus is a hook for window-level popups; Selects place
// their own lists with PopoverBase.
func (a *App) settingsSelectMenus(c *ui.Context, p *theme.Palette) {}

// ---- grouped rows (after T3Code's SettingsSection / SettingsRow) ----

// sGroupRows counts the rows drawn in the group being drawn, so each row
// after the first draws the hairline above it.
var sGroupRows *int

// sGroup is a section title above one card whose rows are divided by
// hairlines; an empty title draws the card alone.
func sGroup(c *ui.Context, p *theme.Palette, title string, fn func()) ui.Element {
	return sgSection(c, p, title, func() {
		prev, n := sGroupRows, 0
		sGroupRows = &n
		sgCardBox(c, p).Children(fn)
		sGroupRows = prev
	})
}

// sRowSpec is one row: the title (with an optional one-line description
// and "Learn more" link) on the left, the control on the right, and
// anything full-width (a model picker, a text area) below. badge draws
// after the title (a "Custom" pill), lead before it and mark before the
// description (the dot of a state either one names); reset, when set, is a ↺ before the
// control that puts the default back (settings_reset.go resetFor); alert
// is a line in the destructive tone under the description; acts draws the
// row's icon buttons before the control at opacity op, which comes up
// while the pointer is on the row and keeps their room otherwise.
type sRowSpec struct {
	title, desc, link string
	linkText          string // the link's words, when not "Learn more"
	alert             string
	control, below    func()
	badge, reset      func()
	lead, mark        func()
	acts              func(op float32)
}

// sRow is a title on the left and its control on the right.
func sRow(c *ui.Context, p *theme.Palette, title, desc string, control func()) ui.Element {
	return sRowOf(c, p, sRowSpec{title: title, desc: desc, control: control})
}

// sRowOf draws spec as a row of the group being drawn.
func sRowOf(c *ui.Context, p *theme.Palette, spec sRowSpec) ui.Element {
	if sCap != nil {
		return sCap.row(c, spec) // settings_capture.go
	}
	sgRowRule(c, p)
	row := ui.Column(c).Padding(sgRowPadY, sgCardPadX).Gap(sgStackY).Radius(sgRadius).Justify(ui.Center).MinHeight(sgRowH)
	op := float32(0)
	if spec.acts != nil {
		if row.Hovered() {
			op = 1
		}
		op = fadeValue(row, sItemActKey{}, op, hoverDuration)
	}
	return row.Children(func() {
		ui.Row(c).Gap(sgRowGapX).AlignItems(ui.Center).Justify(ui.SpaceBetween).MinHeight(swControlH).Children(func() {
			text := sgMark(sgProbeRowText, ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY)).Children(func() {
				if spec.badge != nil || spec.lead != nil {
					ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).Wrap().Children(func() {
						if spec.lead != nil {
							spec.lead()
						}
						ui.Text(c, spec.title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
						if spec.badge != nil {
							spec.badge()
						}
					})
				} else {
					ui.Text(c, spec.title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Start)
				}
				if spec.alert != "" {
					defer func() {
						ui.Text(c, spec.alert).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Destructive).TextAlign(ui.Start)
					}()
				}
				if spec.desc == "" && spec.link == "" {
					return
				}
				ui.Row(c).Wrap().GapX(sgIconX).AlignItems(ui.Center).Children(func() {
					if spec.mark != nil {
						spec.mark()
					}
					if spec.desc != "" {
						sDesc(c, p, spec.desc, 0).TextAlign(ui.Start)
					}
					if spec.link == "" {
						return
					}
					words := spec.linkText
					if words == "" {
						words = i18n.T("common.learnMore", "Learn more")
					}
					if sLink(c, p, words).Clicked() {
						c.OpenURL(spec.link)
					}
				})
			})
			if spec.control != nil || spec.reset != nil {
				sgMark(sgProbeRowCtl, ui.Row(c).Shrink(0).Gap(sgIconX).AlignItems(ui.Center).Justify(ui.End)).Children(func() {
					if spec.reset != nil && sResetButton(c.Key("row-reset"), p).Clicked() {
						spec.reset()
					}
					if spec.acts != nil {
						spec.acts(op)
					}
					if spec.control != nil {
						prev := sRowText
						sRowText = &text
						spec.control()
						sRowText = prev
					}
				})
			}
		})
		if spec.below != nil {
			spec.below()
		}
	})
}

// sBlock is free-form content as one row of the group being drawn: the
// row's padding and hairline, without the title / control split.
func sBlock(c *ui.Context, p *theme.Palette, fn func()) ui.Element {
	if sCap != nil {
		return ui.Box(c).Hidden(true)
	}
	sgRowRule(c, p)
	return ui.Column(c).Padding(sgCardPadY, sgCardPadX).Gap(sgStackY).Children(fn)
}

// sgRowRule draws the hairline above a row of the group being drawn,
// after its first, and counts the row.
func sgRowRule(c *ui.Context, p *theme.Palette) {
	if sGroupRows != nil {
		if *sGroupRows > 0 {
			sgRuleLine(c, p)
		}
		*sGroupRows++
	}
}

// rowSelect is sSelect as a row's control: at least 160 wide.
func (s *settingsWindow) rowSelect(c *ui.Context, p *theme.Palette, id, value string, opts []selOpt) (v string, ok bool) {
	ui.Column(c).MinWidth(160).AlignItems(ui.Stretch).Children(func() {
		v, ok = s.sSelect(c, p, id, value, opts)
	})
	return v, ok
}

// sAdvOpen is which Advanced folds are open, for this run of the app.
var sAdvOpen = map[string]bool{}

type advChevKey struct{}

// sAdvanced is the Advanced fold at the bottom of a page, closed until
// opened: the caption "Advanced" with a chevron that turns down as it opens
// (150ms, strong ease-out) over a group of its rows, which appear at once.
// A search jump to one of anchors opens it first.
func sAdvanced(c *ui.Context, p *theme.Palette, id string, anchors map[string]bool, fn func()) {
	sFold(c, p, id, i18n.T("settings.advanced.title", "Advanced"), anchors, false, fn)
}

// sFoldLabel is what opens and closes a fold: a section's caption, in line
// with the others, with a chevron after it that points on while closed and
// turns down as it opens. It says when it was clicked.
func sFoldLabel(c *ui.Context, p *theme.Palette, label string, open bool, padX float32) bool {
	b := ui.ButtonBase(c).Gap(sgStep4).Padding(sgChipPadY, padX).AlignItems(ui.Center).AlignSelf(ui.Start).Label(label)
	fg := p.MutedForeground
	if b.Hovered() || open {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	deg := float32(-90)
	if open {
		deg = 0
	}
	deg = b.AnimateWith(advChevKey{}, deg, hoverDuration, a2PulseEase)
	b.Children(func() {
		mgLabelText(c, p, label).FontSize(12).LineHeight(1.4).TextColor(fg)
		ui.Icon(c, siChevronDown).Size(12, 12).TextColor(fg).Opacity(0.7).Rotate(deg)
	})
	return b.Clicked()
}

// sFold is sAdvanced under another label; it starts open when defOpen
// until it is clicked.
func sFold(c *ui.Context, p *theme.Palette, id, label string, anchors map[string]bool, defOpen bool, fn func()) {
	if sCap != nil { // folded or not, its rows are read
		ui.Box(c.Key("advanced-" + id)).Children(fn)
		return
	}
	if a2Anc.reveal && anchors[a2Anc.id] {
		sAdvOpen[id] = true
	}
	open, set := sAdvOpen[id]
	if !set {
		open = defOpen
	}
	sgMark(sgProbeSection, ui.Column(c.Key("advanced-"+id)).Gap(sgTitleGap)).Children(func() {
		if sFoldLabel(c.Key("toggle"), p, label, open, sgRule+sgCardPadX) {
			open = !open
			sAdvOpen[id] = open
		}
		if open {
			sGroup(c, p, "", fn)
		}
	})
}

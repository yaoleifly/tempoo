package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// gwlHelpW is the help dialog's max-w-2xl (42rem).
const gwlHelpW = 546

// gwlHelp is LiveCodingHelp: the ui/dialog.tsx Dialog (as g3Dialog, at
// max-w-2xl max-h-[80vh] p-0) with the Strudel quick reference in an
// h-[60vh] scroll area.
func (a *App) gwlHelp(c *ui.Context, p *theme.Palette, s *gwlState) {
	open := s.help
	if !s.helpPres.shown(open) {
		return
	}
	closeIt := func() { s.help = false }
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("gwl-help")).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		v := s.helpPres.progress(root, open, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			closeIt()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go: the panel fades, not the root
			if open && back.Clicked() {
				closeIt()
			}
			w := min(float32(gwlHelpW), ww-26)
			bg, fg, edge := ui.Hex("#ffffff"), ui.Hex("#1e2939"), ui.Hex("#e5e7eb").Alpha(0.6)
			shadow := ui.RGBA(0, 0, 0, 0.25)
			titleFg, descFg := ui.Hex("#364153"), ui.Hex("#6a7282")
			if p.Dark {
				bg, fg, edge = ui.Hex("#262626"), ui.Hex("#f3f4f6"), ui.Hex("#404040").Alpha(0.5)
				shadow = ui.RGBA(0, 0, 0, 0.3)
				titleFg, descFg = ui.Hex("#e5e7eb"), ui.Hex("#99a1af")
			}
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-w)/2).Top((wh-h)/2).Width(w).MaxHeight(wh*0.8).Radius(radiusXl).Border(1, edge).Background(bg).
				TextColor(fg).Shadow(n1DlgShadow(p.Dark, shadow)).TransformOrigin(0.5, 0.5).Clip()
			s.helpPres.dialogPanel(panel, open)
			panel.Children(func() {
				ui.Column(c).Padding(19.5, 19.5, 13, 19.5).Gap(4.875).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("liveCoding.helpTitle", "Live Coding Help")).FontSize(13).FontWeight(500).LineHeight(1).LetterSpacing(-0.325).TextColor(titleFg)
					ui.Text(c, i18n.T("liveCoding.helpDescription", "Quick reference for Strudel live coding patterns")).FontSize(textSm).LineHeight(lhSm).TextColor(descFg)
				})
				ui.Scroll(c.Key("body")).Height(wh * 0.6).FillWidth().Shrink(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Padding(0, 13, 19.5, 19.5).Gap(19.5).Children(func() {
						gwlHelpBody(c, p)
					})
				})
			})
		})
	})
}

// gwlHelpBody is the dialog's sections.
func gwlHelpBody(c *ui.Context, p *theme.Palette) {
	fg := g3DialogFg(p)
	mono := func(s string, fg ui.Color) ui.Element {
		return ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	}
	muted := func(s string) ui.Element {
		return ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
	}
	section := func(title string, body func()) {
		ui.Column(c).FillWidth().Children(func() {
			ui.Text(c, title).FontSize(textSm).FontWeight(600).LineHeight(lhSm).Margin(0, 0, 6.5, 0)
			body()
		})
	}
	// box is bg-muted p-3 rounded-lg font-mono text-xs, rows space-y-gap.
	box := func(gap float32, rows func()) {
		ui.Column(c).FillWidth().Padding(9.75).Radius(8.125).Background(p.Muted).Gap(gap).Children(rows)
	}
	// code is the bg-muted p-2 rounded block.
	code := func(s string) {
		ui.Column(c).FillWidth().Padding(6.5).Radius(3.25).Background(p.Muted).Children(func() {
			mono(s, fg).NoWrap()
		})
	}
	eval := i18n.T("liveCoding.evaluateAndPlay", "Evaluate & Play")

	section(i18n.T("liveCoding.keyboardShortcuts", "Keyboard shortcuts"), func() {
		box(3.25, func() {
			for _, k := range []string{"Cmd/Ctrl + Enter", "Shift + Enter"} {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
					mono(k, fg)
					mono(eval, p.MutedForeground)
				})
			}
		})
	})

	section(i18n.T("liveCoding.basicPatterns", "Basic Patterns"), func() {
		ui.Column(c).FillWidth().Gap(9.75).Children(func() {
			for _, ex := range [][3]string{
				{`sound("bd sd hh sd")`, "liveCoding.basicDrumPattern", "Basic drum pattern: kick, snare, hihat, snare"},
				{`note("c4 e4 g4 b4")`, "liveCoding.melodicPattern", "Melodic pattern with notes"},
				{`sound("bd*4")`, "liveCoding.repeatPattern", "Repeat 4 times per cycle"},
			} {
				ui.Column(c).FillWidth().Children(func() {
					code(ex[0])
					muted(i18n.T(ex[1], ex[2])).Margin(3.25, 0, 0, 0)
				})
			}
		})
	})

	section(i18n.T("liveCoding.miniNotation", "Mini Notation"), func() {
		ui.Grid(c).Columns(2).Gap(6.5).FillWidth().Children(func() {
			for _, m := range [][3]string{
				{"[a b]", "liveCoding.groupElements", "Group elements"},
				{"a*n", "liveCoding.repeatN", "Repeat n times"},
				{"a/n", "liveCoding.slowN", "Slow down by n"},
				{"~", "liveCoding.rest", "Rest/silence"},
				{"<a b>", "liveCoding.alternate", "Alternate each cycle"},
				{"a?", "liveCoding.random", "Random 50% chance"},
			} {
				ui.Column(c).Padding(6.5).Radius(3.25).Background(p.Muted).Children(func() {
					mono(m[0], fg)
					ui.Text(c, i18n.T(m[1], m[2])).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
			}
		})
	})

	list := func(title string, rows [][3]string) {
		section(title, func() {
			box(6.5, func() {
				for _, r := range rows {
					mono(r[0]+" - "+i18n.T(r[1], r[2]), fg)
				}
			})
		})
	}
	list(i18n.T("liveCoding.effects", "Effects"), [][3]string{
		{".lpf(freq)", "liveCoding.lowPassFilter", "Low-pass filter"},
		{".hpf(freq)", "liveCoding.highPassFilter", "High-pass filter"},
		{".gain(vol)", "liveCoding.volume", "Volume (0-1)"},
		{".decay(time)", "liveCoding.decay", "Decay time"},
		{".pan(pos)", "liveCoding.pan", "Stereo position (-1 to 1)"},
		{".speed(n)", "liveCoding.speed", "Playback speed"},
	})
	list(i18n.T("liveCoding.transformations", "Transformations"), [][3]string{
		{".fast(n)", "liveCoding.speedUp", "Speed up by n"},
		{".slow(n)", "liveCoding.slowDown", "Slow down by n"},
		{".rev()", "liveCoding.reverse", "Reverse pattern"},
		{".sometimes(fn)", "liveCoding.sometimes", "Apply 50% of the time"},
		{".stack(...)", "liveCoding.stack", "Play patterns together"},
	})

	section(i18n.T("liveCoding.examples", "Examples"), func() {
		ui.Column(c).FillWidth().Gap(9.75).Children(func() {
			for _, ex := range [][3]string{
				{"liveCoding.houseBeat", "House Beat:", "stack(\n  sound(\"bd ~ bd ~\"),\n  sound(\"~ sd ~ sd\"),\n  sound(\"hh*4\")\n)"},
				{"liveCoding.synthMelody", "Synth Melody:", "note(\"c3 e3 g3 b3\")\n  .s(\"sawtooth\")\n  .lpf(800)\n  .decay(0.2)"},
			} {
				ui.Column(c).FillWidth().Children(func() {
					muted(i18n.T(ex[0], ex[1])).Margin(0, 0, 3.25, 0)
					code(ex[2])
				})
			}
		})
	})

	section(i18n.T("liveCoding.resources", "Resources"), func() {
		muted(i18n.T("liveCoding.strudelDocs", "Full documentation at: https://strudel.cc/learn"))
	})
}

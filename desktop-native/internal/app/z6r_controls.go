package app

// z6r: the retro themes' form controls (win98.css "Checkbox", "Switch";
// winxp.css and longhorn*.css overrides): the base is 98's sunken white
// well, XP draws both as its 13px Luna check box, Longhorn rounds the
// switch into a pill.

import (
	"github.com/egoist/mygo/ui"
)

// z6rWell is --w98-border-field on e: the sunken white field.
func z6rWell(e ui.Element) ui.Element {
	t := w3Cur.t
	return e.InsetShadow(-1, -1, 0, 0, t.highlight).InsetShadow(1, 1, 0, 0, t.shadow).
		InsetShadow(-2, -2, 0, 0, t.face).InsetShadow(2, 2, 0, 0, t.frame)
}

// z6rXPBox is XP's 13px check box well, with the green check when on.
func z6rXPBox(c *ui.Context, e ui.Element, on bool) {
	e.Size(13, 13).Padding(0).Justify(ui.Center).AlignItems(ui.Center).Border(1, ui.Hex("#1d5281")).ForceRadius(0).NoShadow().
		LinearGradient(ui.LinearGradient{Angle: 135, From: ui.Hex("#dcdcd7"), To: colorWhite})
	if e.Hovered() {
		e.InsetShadow(-2, -2, 0, 0, ui.Hex("#f8b636")).InsetShadow(2, 2, 0, 0, ui.Hex("#fedf9c"))
	}
	e.Children(func() {
		if on {
			ui.Icon(c, z6rCheckXP).Size(11, 11)
		}
	})
}

// z6rSwitch draws a settings switch b under the retro themes: a sunken
// well (navy when on) with a raised silver square thumb; XP's check box;
// Longhorn's pill. It reports whether it drew b.
func z6rSwitch(c *ui.Context, b ui.Element, on bool) bool {
	if !w3On() {
		return false
	}
	if w3Cur.name == "winxp" {
		z6rXPBox(c, b, on)
		return true
	}
	t := w3Cur.t
	bg := t.highlight
	if on {
		bg = map[string]ui.Color{"win98": ui.Hex("#000080"), "longhorn": ui.Hex("#86b2e3"), "longhorn-dark": ui.Hex("#8578c7"), "qq2006": ui.Hex("#2874d4")}[w3Cur.name]
	}
	b.NoShadow().Background(bg).Border(0, ui.Transparent)
	z6rWell(b)
	thumbR := float32(0)
	if z6rLonghorn() {
		b.ForceRadius(9.75)
		thumbR = 8.125
	}
	x := float32(0)
	if on {
		x = 16.25
	}
	x = fadeValue(b, switchThumbKey{}, x, hoverDuration)
	b.Children(func() {
		th := ui.Box(c).Size(16.25, 16.25).Background(t.surface).Translate(x, 0)
		gwmRaised(th, t, false)
		if thumbR > 0 {
			th.ForceRadius(thumbR)
		}
	})
	return true
}

// z6rCheckbox restyles a settings checkbox box under the retro themes:
// 98's 13px white sunken box with a black 9px check, XP's Luna box. It
// reports whether it drew the box's children.
func z6rCheckbox(c *ui.Context, box ui.Element, on bool) bool {
	if !w3On() {
		return false
	}
	if w3Cur.name == "winxp" {
		z6rXPBox(c, box, on)
		return true
	}
	if qq2006On() {
		box.Size(13, 13).NoShadow().ForceRadius(2).Border(1, w3Re(qqC.frameDark)).Background(qqC.white)
		if box.Hovered() {
			box.Border(1, qqC.flashBorder)
		}
		box.Children(func() {
			if on {
				ui.Icon(c, z6rCheck98).Size(9, 9).TextColor(w3Re(qqC.listSelBg))
			}
		})
		return true
	}
	box.Size(13, 13).NoShadow().Border(0, ui.Transparent).Background(w3FieldBg())
	z6rWell(box)
	box.Children(func() {
		if on {
			ui.Icon(c, z6rCheck98).Size(9, 9).TextColor(w3CtlInk())
		}
	})
	return true
}

// z6rSelect is a select trigger under the retro themes: the white field
// inputs get ([data-slot='select-trigger'] beside input and textarea).
func z6rSelect(trig ui.Element) {
	if w3On() {
		trig.NoShadow()
		w3Field(trig)
	}
}

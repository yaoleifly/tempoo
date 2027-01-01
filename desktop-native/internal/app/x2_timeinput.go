package app

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// <Input type="time"> as Chromium draws it (MemorySleepCard.tsx's daily
// time, className="w-32"): the shadcn Input box around Chromium's time
// field. The value is editable segments laid out as the system locale's
// short time ("03:00 AM", "15:00", "上午03:00"), empty ones as "--", the
// focused one in the selection highlight. Digits fill a segment and move
// on, Up/Down step it (wrapping; an empty one takes its first or last
// value), Left/Right/Tab/":" move between segments, A/P pick the period,
// Backspace clears one. The clock indicator (and Alt+Down) opens
// Chromium's time picker: a column per field (hours, minutes, period),
// the current value highlighted; a pick applies at once. Like the
// element's .value, the value is HH:MM once every segment holds one and
// it is applied live (onChange → updateSleep).

const (
	x2TimeLit = iota
	x2TimeHour
	x2TimeMin
	x2TimePer
)

type x2TimePart struct {
	kind int
	text string // a literal's text
}

// x2TimeLayout is the locale's short-time pattern as segments.
type x2TimeLayout struct {
	parts  []x2TimePart
	h12    bool
	am, pm string
	segs   []int // the editable kinds, in order
}

// x2TimeLayoutFor reads the pattern back from what the field would show
// for 03:07 and 15:07 (fxMemTimeLabel); "hh:mm AM" when it can't.
func x2TimeLayoutFor() *x2TimeLayout {
	am, ok1 := fxMemTimeLabel("03:07")
	pm, ok2 := fxMemTimeLabel("15:07")
	if !ok1 || !ok2 {
		am, pm = "03:07 AM", "03:07 PM"
	}
	runs := func(s string) []string {
		var out []string
		var cur []rune
		digit := false
		for _, r := range s {
			d := r >= '0' && r <= '9'
			if len(cur) > 0 && d != digit {
				out = append(out, string(cur))
				cur = cur[:0]
			}
			digit = d
			cur = append(cur, r)
		}
		if len(cur) > 0 {
			out = append(out, string(cur))
		}
		return out
	}
	ra, rp := runs(am), runs(pm)
	l := &x2TimeLayout{h12: !strings.Contains(pm, "15")}
	if len(ra) != len(rp) {
		ra, rp = runs("03:07 AM"), runs("03:07 PM")
		l.h12 = true
	}
	nums := 0
	for i, a := range ra {
		b := rp[i]
		switch {
		case a[0] >= '0' && a[0] <= '9':
			k := x2TimeHour
			if nums > 0 {
				k = x2TimeMin
			}
			nums++
			l.parts = append(l.parts, x2TimePart{kind: k})
			l.segs = append(l.segs, k)
		case a != b && l.h12:
			// the period, with its surrounding spaces kept as literals
			lead := len(a) - len(strings.TrimLeftFunc(a, unicode.IsSpace))
			trail := len(strings.TrimRightFunc(a, unicode.IsSpace))
			if lead > 0 {
				l.parts = append(l.parts, x2TimePart{text: a[:lead]})
			}
			l.am = strings.TrimSpace(a)
			l.pm = strings.TrimSpace(b)
			l.parts = append(l.parts, x2TimePart{kind: x2TimePer})
			l.segs = append(l.segs, x2TimePer)
			if trail < len(a) {
				l.parts = append(l.parts, x2TimePart{text: a[trail:]})
			}
		default:
			l.parts = append(l.parts, x2TimePart{text: a})
		}
	}
	if l.h12 && l.am == "" {
		l.am, l.pm = "AM", "PM"
		l.parts = append(l.parts, x2TimePart{text: "\u00a0"}, x2TimePart{kind: x2TimePer})
		l.segs = append(l.segs, x2TimePer)
	}
	return l
}

// x2TimeSt is one field's state; -1 is an empty segment. h is the shown
// hour: 1-12 with a period, else 0-23.
type x2TimeSt struct {
	h, m, per int
	seg       int // focused segment index (into layout.segs), -1 none
	typed     string
	last      string
	open      bool
	opened    bool // the picker scrolled to the value
	lay       *x2TimeLayout
	scroll    [3]ui.ScrollState
}

func (st *x2TimeSt) load(v string) {
	st.h, st.m, st.per, st.typed = -1, -1, -1, ""
	t, err := time.Parse("15:04", v)
	if err != nil {
		return
	}
	st.m = t.Minute()
	h := t.Hour()
	if st.lay.h12 {
		st.per = h / 12
		h %= 12
		if h == 0 {
			h = 12
		}
	}
	st.h = h
}

// value is HH:MM, or "" while a segment is empty.
func (st *x2TimeSt) value() string {
	if st.h < 0 || st.m < 0 || (st.lay.h12 && st.per < 0) {
		return ""
	}
	h := st.h
	if st.lay.h12 {
		h = h%12 + 12*st.per
	}
	return fmt.Sprintf("%02d:%02d", h, st.m)
}

func (st *x2TimeSt) get(k int) int {
	switch k {
	case x2TimeHour:
		return st.h
	case x2TimeMin:
		return st.m
	}
	return st.per
}

func (st *x2TimeSt) set(k, v int) {
	switch k {
	case x2TimeHour:
		st.h = v
	case x2TimeMin:
		st.m = v
	default:
		st.per = v
	}
}

// bounds is segment k's range.
func (st *x2TimeSt) bounds(k int) (int, int) {
	switch k {
	case x2TimeHour:
		if st.lay.h12 {
			return 1, 12
		}
		return 0, 23
	case x2TimeMin:
		return 0, 59
	}
	return 0, 1
}

// step is Up (+1) / Down (-1): an empty segment takes its first (last)
// value; values wrap.
func (st *x2TimeSt) step(k, dir int) {
	st.typed = ""
	lo, hi := st.bounds(k)
	v := st.get(k)
	switch {
	case v < 0 && dir > 0:
		v = lo
	case v < 0:
		v = hi
	default:
		n := hi - lo + 1
		v = (v-lo+dir+n)%n + lo
	}
	st.set(k, v)
}

// digit types n into numeric segment k, reporting whether it is full and
// the focus moves on.
func (st *x2TimeSt) digit(k int, n byte) bool {
	st.typed += string(n)
	lo, hi := st.bounds(k)
	v := 0
	fmt.Sscanf(st.typed, "%d", &v)
	if v > hi {
		st.typed = string(n)
		v = int(n - '0')
	}
	if v >= lo {
		st.set(k, v)
	}
	if len(st.typed) >= 2 || v*10 > hi {
		st.typed = ""
		return true
	}
	return false
}

func (st *x2TimeSt) segText(k int) string {
	v := st.get(k)
	if k == x2TimePer {
		switch v {
		case 0:
			return st.lay.am
		case 1:
			return st.lay.pm
		}
		return "--"
	}
	if v < 0 {
		return "--"
	}
	return fmt.Sprintf("%02d", v)
}

var x2TimeStates = map[any]*x2TimeSt{}

// x2TimeInput draws the field for value (HH:MM); it reports a new value
// the user set: HH:MM once complete, "" when a segment was cleared.
func x2TimeInput(c *ui.Context, p *theme.Palette, id any, width float32, value string) (string, bool) {
	st := x2TimeStates[id]
	if st == nil {
		st = &x2TimeSt{seg: -1}
		x2TimeStates[id] = st
	}
	if st.lay == nil {
		st.lay = x2TimeLayoutFor()
		st.load(value)
		st.last = value
	}
	if value != st.last {
		st.load(value) // changed from outside
		st.last = value
	}
	lay := st.lay
	nseg := len(lay.segs)
	box := ui.Row(c.Key("x2-time")).Focusable().Width(width).Shrink(0).Height(swControlH).Padding(0, 9.75).
		Radius(swCardRadius).Border(1, p.Input).AlignItems(ui.Center).
		Label(i18n.T("settings.memory.sleep.time", "Sleep time"))
	if p.Dark {
		box.Background(p.Input.Alpha(0.3))
	}
	focused := box.Focused()
	if focused {
		box.BorderColor(p.Ring).InsetShadow(0, 0, 0, 3, p.Ring.Alpha(0.5))
		if st.seg < 0 {
			st.seg = 0
		}
	} else if !st.open {
		st.seg, st.typed = -1, ""
	}
	box.Transition(colorFade(hoverDuration))
	box.HandleInput(func(ev ui.InputEvent) bool {
		if st.seg < 0 {
			return false
		}
		k := lay.segs[st.seg]
		switch ev.Kind {
		case ui.InputText:
			took := false
			for i := 0; i < len(ev.Text); i++ {
				ch := ev.Text[i]
				switch {
				case ch >= '0' && ch <= '9' && k != x2TimePer:
					if st.digit(k, ch) && st.seg < nseg-1 {
						st.seg++
						k = lay.segs[st.seg]
					}
				case k == x2TimePer && (ch == 'a' || ch == 'A' || strings.HasPrefix(lay.am, string(ch))):
					st.per = 0
				case k == x2TimePer && (ch == 'p' || ch == 'P' || strings.HasPrefix(lay.pm, string(ch))):
					st.per = 1
				case ch == ':' || ch == '.' || ch == ' ':
					st.typed = ""
					st.seg = min(nseg-1, st.seg+1)
					k = lay.segs[st.seg]
				default:
					continue
				}
				took = true
			}
			return took
		case ui.InputKeyDown:
			switch ev.Key {
			case ui.KeyUp:
				st.step(k, 1)
			case ui.KeyDown:
				if ev.Mods == ui.Alt {
					st.open = !st.open
					break
				}
				st.step(k, -1)
			case ui.KeyLeft:
				st.typed = ""
				st.seg = max(0, st.seg-1)
			case ui.KeyRight:
				st.typed = ""
				st.seg = min(nseg-1, st.seg+1)
			case ui.KeyTab:
				st.typed = ""
				if ev.Mods == ui.Shift {
					if st.seg == 0 {
						return false
					}
					st.seg--
				} else {
					if st.seg == nseg-1 {
						return false
					}
					st.seg++
				}
			case ui.KeyBackspace, ui.KeyDelete:
				st.typed = ""
				st.set(k, -1)
			case ui.KeyEnter:
				if !st.open {
					return false
				}
				st.open = false
			case ui.KeyEscape:
				if !st.open {
					return false
				}
				st.open = false
			default:
				return false
			}
		default:
			return false
		}
		return true
	})
	box.Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			si := 0
			for i, pt := range lay.parts {
				if pt.kind == x2TimeLit && strings.TrimSpace(strings.ReplaceAll(pt.text, "\u00a0", " ")) == "" {
					// A lone (narrow) space Text measures nothing: a space's width.
					ui.Box(c.Key(i)).Width(3.6 * float32(len([]rune(pt.text)))).Height(1)
					continue
				}
				if pt.kind == x2TimeLit {
					ui.Text(c.Key(i), strings.ReplaceAll(pt.text, " ", "\u00a0")).FontSize(13).LineHeight(1.5).TextColor(p.Foreground).NoWrap()
					continue
				}
				idx := si
				si++
				seg := ui.Box(c.Key(i)).Padding(0, 0.5).Label(fmt.Sprint("x2-time-seg-", idx))
				if focused && st.seg == idx {
					seg.Background(szPaHighlight(p))
				}
				if seg.Clicked() {
					st.seg, st.typed = idx, ""
					box.Focus()
				}
				seg.Children(func() {
					ui.Text(c, st.segText(pt.kind)).FontSize(13).LineHeight(1.5).TextColor(p.Foreground).NoWrap()
				})
			}
		})
		ind := ui.ButtonBase(c.Key("x2-time-ind")).Size(16, 20).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
			Label(i18n.T("settings.memory.sleep.timePicker", "Show time picker"))
		ind.Children(func() { ui.Icon(c, siMemClock).Size(11.375, 11.375).TextColor(p.Foreground) })
		if ind.Clicked() {
			st.open = !st.open
			box.Focus()
		}
	})
	if !st.open {
		st.opened = false
	} else {
		ui.PopoverBase(c, box, &st.open, func(panel ui.Element) {
			panel.AttachTo(box, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(1, 0, 0, 0)
			x2TimePicker(c, p, panel, st)
		})
	}
	// Like the element's input event, a change to "" (a segment cleared)
	// is reported too: origin saves dailyTime "" then (z6).
	nv := st.value()
	if nv != st.last {
		st.last = nv
		return nv, true
	}
	return "", false
}

const (
	x2TPRow  = 26
	x2TPRows = 7
	x2TPCol  = 48
)

// x2TimePicker is Chromium's time picker popup: one scrolling column per
// field, the value's cells in the accent colour.
func x2TimePicker(c *ui.Context, p *theme.Palette, panel ui.Element, st *x2TimeSt) {
	bg, fg, edge := ui.Hex("#ffffff"), ui.Hex("#101010"), ui.Hex("#767676")
	hover := ui.RGBA(0, 0, 0, 0.06)
	if p.Dark {
		bg, fg, edge = ui.Hex("#3b3b3b"), ui.Hex("#ffffff"), ui.Hex("#858585")
		hover = ui.RGBA(255, 255, 255, 0.08)
	}
	acc := szPaAccent(p)
	accFg := ui.Hex("#ffffff")
	if p.Dark {
		accFg = ui.Hex("#101010")
	}
	panel.Padding(4).Radius(4).Border(1, edge).Background(bg).Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.18))
	first := !st.opened
	st.opened = true
	panel.Children(func() {
		ui.Row(c).Gap(2).Children(func() {
			for ci, k := range st.lay.segs {
				lo, hi := st.bounds(k)
				cur := st.get(k)
				ss := &st.scroll[min(ci, 2)]
				if first && cur >= 0 && k != x2TimePer {
					// the value centred, as the picker opens
					ss.Y = max(0, float32(cur-lo)*x2TPRow-float32(x2TPRows-1)/2*x2TPRow)
				}
				h := float32(x2TPRows) * x2TPRow
				if k == x2TimePer {
					h = 2 * x2TPRow
				}
				ui.Scroll(c.Key(fmt.Sprint("col", ci))).TrackScroll(ss).Width(x2TPCol).Height(h).Children(func() {
					ui.Column(c).Children(func() {
						for v := lo; v <= hi; v++ {
							b := ui.ButtonBase(c.Key(v)).Size(x2TPCol, x2TPRow).Radius(2).Justify(ui.Center).AlignItems(ui.Center)
							col := fg
							switch {
							case v == cur:
								b.Background(acc)
								col = accFg
							case b.Hovered():
								b.Background(hover)
							}
							label := fmt.Sprintf("%02d", v)
							if k == x2TimePer {
								label = [2]string{st.lay.am, st.lay.pm}[v]
							}
							b.Label(fmt.Sprint("x2-time-pick-", ci, "-", label))
							b.Children(func() { ui.Text(c, label).FontSize(12).LineHeight(1).TextColor(col) })
							if b.Clicked() {
								st.typed = ""
								st.set(k, v)
							}
						}
					})
				})
			}
		})
	})
}

// x2MemTimeInput is MemorySleepCard's daily time.
func (a *App) x2MemTimeInput(c *ui.Context, p *theme.Palette, sl *memSleep, daily string) {
	if v, ok := x2TimeInput(c, p, sl, 104, daily); ok && v != daily {
		a.memSleepSet("dailyTime", v)
	}
}

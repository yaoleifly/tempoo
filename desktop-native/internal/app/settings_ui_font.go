package app

import (
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The font comboboxes: a Popover over cmdk's Command (CommandInput,
// CommandList, CommandEmpty, one CommandGroup of the system fonts, each
// in itself), filtered and ranked as cmdk's command-score does.

type uiSCombo struct {
	open    bool
	pres    presence
	search  string
	hi      int  // the highlighted row, -1 none
	keyed   bool // hi moved by a key this frame: scroll it into view
	focused bool // the search took the focus once since opening
	lastQ   string
	items   []string // the rows shown, by value, for the keys
}

type uiSComboItem struct{ value, label, font string }

// uiSFontCombo is the font picker: mgPick with its text in font, disabled
// while the fonts load, and its popover. defaultLabel, when non-empty, adds the default ("") row first
// (rendered in defaultFont); bundled are the app's own families, listed
// ahead of the system's.
func (a *App) uiSFontCombo(c *ui.Context, p *theme.Palette, st *uiSPage, cb *uiSCombo, shown, font, current, defaultLabel, defaultFont string, bundled []string, pick func(string)) {
	T := i18n.T
	disabled := st.fontsLoading
	trig := mgPick(c, p, "trigger", pickOpt{label: shown, font: uiSFontName(font), open: cb.open, disabled: disabled})
	if (trig.Clicked() || sTakeEnter()) && !disabled {
		cb.open = !cb.open
		if cb.open {
			cb.search, cb.lastQ, cb.hi, cb.focused = "", "", -1, false
		}
	}
	vis := cb.pres.shown(cb.open)
	if !vis {
		return
	}

	// The rows: every font while the search is empty, else those cmdk's
	// score keeps, best first.
	var all []uiSComboItem
	if defaultLabel != "" {
		all = append(all, uiSComboItem{"", defaultLabel, defaultFont})
	}
	for _, f := range uiSFontList(bundled, st.fonts) {
		all = append(all, uiSComboItem{f, f, f})
	}
	q := strings.TrimSpace(cb.search)
	rows := all
	if q != "" {
		type scored struct {
			it uiSComboItem
			s  float64
		}
		var ss []scored
		for _, it := range all {
			target := it.value
			if target == "" {
				target = it.label
			}
			if s := uiSCommandScore(target, q); s > 0 {
				ss = append(ss, scored{it, s})
			}
		}
		sort.SliceStable(ss, func(i, j int) bool { return ss[i].s > ss[j].s })
		rows = make([]uiSComboItem, len(ss))
		for i, x := range ss {
			rows[i] = x.it
		}
	}
	if cb.search != cb.lastQ {
		cb.lastQ = cb.search
		cb.hi = 0
		if q == "" {
			cb.hi = -1
		}
	}
	if cb.hi >= len(rows) {
		cb.hi = len(rows) - 1
	}
	cb.items = cb.items[:0]
	for _, r := range rows {
		cb.items = append(cb.items, r.value)
	}

	// PopoverContent sizes to its content: the widest row, or the search
	// field's own width.
	if st.widths == nil {
		st.widths = map[string]float32{}
	}
	maxW := float32(0)
	for _, r := range rows {
		w, ok := st.widths[r.label+"\x00"+r.font]
		if !ok {
			w, _ = c.MeasureText(100000, ui.Span{Text: r.label, Font: r.font, Size: textSm, Weight: 400})
			st.widths[r.label+"\x00"+r.font] = w
		}
		maxW = max(maxW, w)
	}
	pw := max(166, 47.5+maxW)

	open := cb.open
	keyed := cb.keyed
	cb.keyed = false
	sPopUp(cb.open)
	ui.PopoverBase(c, trig, &vis, func(panel ui.Element) {
		popShadow(panel.Margin(sgStep4, 0, 0, 0).Width(pw).Radius(radiusMd).Clip().
			Background(p.Popover).Border(1, p.Border), p)
		cb.pres.radix(panel, open, 0, -slide, 0, 0)
		panel.Children(func() {
			ui.Row(c.Key("search")).AlignItems(ui.Center).Padding(0, sgStep10).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siUiSearch).Size(13, 13).Shrink(0).Margin(0, sgStep6, 0, 0).TextColor(p.Foreground).Opacity(0.5)
				ph := T("settings.ui.searchFonts", "Search fonts…")
				in := ui.TextInputBase(c.Key("q"), &cb.search).PlainSelection().Grow(1).Height(32.5).Padding(0).BorderWidth(0).
					Background(ui.Transparent).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
					PlaceholderColor(p.MutedForeground).Placeholder(ph).Label(ph)
				if !cb.focused && open {
					in.Focus()
					cb.focused = true
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyDown:
						if len(cb.items) > 0 {
							cb.hi = min(len(cb.items)-1, cb.hi+1)
							cb.keyed = true
						}
						return true
					case ui.KeyUp:
						if len(cb.items) > 0 {
							cb.hi = max(0, cb.hi-1)
							cb.keyed = true
						}
						return true
					case ui.KeyEnter:
						if cb.hi >= 0 && cb.hi < len(cb.items) {
							pick(cb.items[cb.hi])
							cb.open = false
						}
						return true
					case ui.KeyEscape:
						cb.open = false
						return true
					}
					return false
				})
			})
			if len(rows) == 0 {
				ui.Text(c.Key("empty"), T("settings.ui.noFontsFound", "No fonts found")).Padding(sgStep20, sgStep10).
					FontSize(textSm).LineHeight(lhSm).TextAlign(ui.Center).TextColor(p.Foreground)
				return
			}
			ui.Scroll(c.Key("list")).MaxHeight(300).Children(func() {
				ui.Column(c).Padding(sgStep4).Children(func() {
					for i, r := range rows {
						it := ui.ButtonBase(c.Key("f-"+r.value)).Height(26).Padding(0, sgStep6).Gap(sgStep6).Radius(radiusSm).Justify(ui.Start).
							AlignItems(ui.Center).Label(r.label)
						if i < len(rows)-1 {
							it.Margin(0, 0, sgStep2, 0)
						}
						if it.Hovered() && cb.hi != i {
							cb.hi = i
						}
						if i == cb.hi {
							if p.Dark {
								it.Background(p.Primary.Alpha(0.25))
							} else {
								it.Background(p.Primary.Alpha(0.15))
							}
							if keyed {
								it.ScrollIntoView()
							}
						}
						it.Children(func() {
							chk := float32(0)
							if r.value == current {
								chk = 1
							}
							ui.Icon(c, siUiCheck).Size(13, 13).Shrink(0).Margin(0, sgStep6, 0, 0).TextColor(p.MutedForeground).Opacity(chk)
							t := ui.Text(c, r.label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).TextAlign(ui.Start)
							if r.font != "" {
								t.Font(r.font)
							}
						})
						if it.Clicked() && open {
							pick(r.value)
							cb.open = false
						}
					}
				})
			})
		})
	})
	if open && !vis {
		cb.open = false
	}
}

// uiSFontName is a CSS font-family list as Element.Font takes it: the
// quotes around names dropped.
func uiSFontName(f string) string {
	if !strings.ContainsAny(f, `"'`) {
		return f // the usual name: palette asks every frame, and a Replacer is built anew per call
	}
	return uiSFontQuotes.Replace(f)
}

var uiSFontQuotes = strings.NewReplacer(`"`, "", `'`, "")

// ---- cmdk's command-score ----

const (
	uiSScoreContinue   = 1.0
	uiSScoreSpaceJump  = 0.9
	uiSScoreWordJump   = 0.8
	uiSScoreCharJump   = 0.17
	uiSScoreTranspose  = 0.1
	uiSPenaltySkipped  = 0.999
	uiSPenaltyCase     = 0.9999
	uiSPenaltyNotFinal = 0.99
)

func uiSIsGap(r rune) bool { return strings.ContainsRune(`\/_+.#"@[({&`, r) }

func uiSIsSpace(r rune) bool { return r == '-' || unicode.IsSpace(r) }

func uiSFormatInput(s []rune) []rune {
	out := make([]rune, len(s))
	for i, r := range s {
		r = unicode.ToLower(r)
		if uiSIsSpace(r) {
			r = ' '
		}
		out[i] = r
	}
	return out
}

// uiSCommandScore is cmdk's commandScore(value, search): 0 for no match,
// up to 1 for an exact one.
func uiSCommandScore(str, abbr string) float64 {
	s, ab := []rune(str), []rune(abbr)
	sc := &uiSScorer{s: s, a: ab, ls: uiSFormatInput(s), la: uiSFormatInput(ab), memo: map[[2]int]float64{}}
	return sc.inner(0, 0)
}

type uiSScorer struct {
	s, a, ls, la []rune
	memo         map[[2]int]float64
}

// at is charAt: -1 (JS's "") out of range.
func uiSAt(r []rune, i int) rune {
	if i < 0 || i >= len(r) {
		return -1
	}
	return r[i]
}

func uiSIndexOf(r []rune, c rune, from int) int {
	if c < 0 {
		return -1
	}
	for i := max(from, 0); i < len(r); i++ {
		if r[i] == c {
			return i
		}
	}
	return -1
}

func (sc *uiSScorer) inner(si, ai int) float64 {
	key := [2]int{si, ai}
	if v, ok := sc.memo[key]; ok {
		return v
	}
	if ai == len(sc.a) {
		if si == len(sc.s) {
			return uiSScoreContinue
		}
		return uiSPenaltyNotFinal
	}
	ac := uiSAt(sc.la, ai)
	index := uiSIndexOf(sc.ls, ac, si)
	high := 0.0
	for index >= 0 {
		score := sc.inner(index+1, ai+1)
		if score > high {
			prev := uiSAt(sc.s, index-1)
			switch {
			case index == si:
				score *= uiSScoreContinue
			case prev >= 0 && uiSIsGap(prev):
				score *= uiSScoreWordJump
				if si > 0 {
					n := 0
					for _, r := range sc.s[si:max(si, index-1)] {
						if uiSIsGap(r) {
							n++
						}
					}
					score *= math.Pow(uiSPenaltySkipped, float64(n))
				}
			case prev >= 0 && uiSIsSpace(prev):
				score *= uiSScoreSpaceJump
				if si > 0 {
					n := 0
					for _, r := range sc.s[si:max(si, index-1)] {
						if uiSIsSpace(r) {
							n++
						}
					}
					score *= math.Pow(uiSPenaltySkipped, float64(n))
				}
			default:
				score *= uiSScoreCharJump
				if si > 0 {
					score *= math.Pow(uiSPenaltySkipped, float64(index-si))
				}
			}
			if uiSAt(sc.s, index) != uiSAt(sc.a, ai) {
				score *= uiSPenaltyCase
			}
		}
		next := uiSAt(sc.la, ai+1)
		if (score < uiSScoreTranspose && uiSAt(sc.ls, index-1) == next) ||
			(next == uiSAt(sc.la, ai) && uiSAt(sc.ls, index-1) != uiSAt(sc.la, ai)) {
			if t := sc.inner(index+1, ai+2); t*uiSScoreTranspose > score {
				score = t * uiSScoreTranspose
			}
		}
		if score > high {
			high = score
		}
		index = uiSIndexOf(sc.ls, ac, index+1)
	}
	sc.memo[key] = high
	return high
}

// uiSFontList is the app's bundled families, then the system's without
// them (a system copy of a bundled family is the same name).
func uiSFontList(bundled, system []string) []string {
	if len(bundled) == 0 {
		return system
	}
	out := append([]string(nil), bundled...)
	for _, f := range system {
		if !slices.ContainsFunc(bundled, func(b string) bool { return strings.EqualFold(b, f) }) {
			out = append(out, f)
		}
	}
	return out
}

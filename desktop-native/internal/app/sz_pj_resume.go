package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The project card's "Resume from" field drives the same ReferencePicker
// as the composer (ProjectCardDialog.tsx): searchValue is the field
// without a leading "@", a kind row rewrites the field to "<prefix>:", the
// header's back button drops that prefix, and a picked object becomes a
// pointer. The picker opens over the field (side top, sideOffset 8,
// 400 wide). The state is its own cmpRefState; the composer's rows,
// headers and chips are reused.

var szPjKindHead = lazyre.New(`^@?[a-zA-Z_-]+:`)

// szPjResume is the picker's state.
type szPjResume struct {
	s    *cmpRefState
	open bool // resumePickerOpen
	// caretEnd puts the field's caret after the text on the next build, as
	// the browser does when React rewrites a controlled input's value
	// (handleResumeKindPick → "<prefix>:").
	caretEnd bool
}

func (r *szPjResume) state() *cmpRefState {
	if r.s == nil {
		r.s = &cmpRefState{toks: map[string][]cmpRefToken{}, cache: map[string]*cmpRefRes{}, pending: map[string]bool{}, hov: -1}
	}
	return r.s
}

// szPjResumeAnchor is the picker's PopoverAnchor: absolute bottom-full
// left-0 in the field's row, i.e. its top left corner.
func szPjResumeAnchor(c *ui.Context) ui.Element {
	return ui.Box(c.Key("sz-res-anchor")).Absolute().Top(0).Left(0).Size(0, 0).PassThrough()
}

// szPjResumeKeys is the field's keydown plus the picker's capture-phase
// keys: arrows / Tab / ⌃N ⌃P move, Enter activates, Escape closes; with
// the picker closed, Enter adds a typed alma:// URI.
func (a *App) szPjResumeKeys(in ui.Element, r *szPjResume, text *string, isURI bool, add func(), pick func(api.CmpRefCandidate)) {
	if r.caretEnd {
		r.caretEnd = false
		n := len([]rune(*text))
		in.SetTextSelection(n, n)
	}
	in.OnTextKey(func(k ui.TextKey) bool {
		s := r.state()
		live := r.open && !isURI && s.p.open
		if !live {
			if k.Key == ui.KeyEnter && k.Mods == 0 && isURI {
				add()
				r.open = false
				return true
			}
			return false
		}
		n := len(s.flat)
		ctrl := k.Mods&ui.Ctrl != 0
		switch {
		case k.Key == ui.KeyDown || ctrl && k.Key == ui.KeyN || k.Key == ui.KeyTab && k.Mods&ui.Shift == 0:
			if n > 0 {
				s.sel = (s.sel + 1) % n
				s.scroll = true
			}
		case k.Key == ui.KeyUp || ctrl && k.Key == ui.KeyP || k.Key == ui.KeyTab:
			if n > 0 {
				s.sel = (s.sel - 1 + n) % n
				s.scroll = true
			}
		case k.Key == ui.KeyEnter:
			if n == 0 {
				return false
			}
			if s.sel >= n {
				s.sel = 0
			}
			a.szPjResumeActivate(r, s.flat[s.sel], text, pick)
			k.SetText(*text)
		case k.Key == ui.KeyEscape:
			r.open = false
		default:
			return false
		}
		a.update(func() {})
		return true
	})
}

func (a *App) szPjResumeActivate(r *szPjResume, row cmpRefRow, text *string, pick func(api.CmpRefCandidate)) {
	if row.kind != nil {
		prefix := row.kind.Kind
		if len(row.kind.Prefixes) > 0 {
			prefix = row.kind.Prefixes[0]
		}
		*text = prefix + ":" // handleResumeKindPick
		r.caretEnd = true
		a.update(func() {})
		return
	}
	if row.cand != nil {
		pick(*row.cand)
		r.open = false
	}
}

// szPjResumePicker is ReferencePicker over the field.
func (a *App) szPjResumePicker(c *ui.Context, p *theme.Palette, anchor ui.Element, r *szPjResume, wsID string, text *string, isURI bool, pick func(api.CmpRefCandidate)) {
	s := r.state()
	want := r.open && !isURI
	if !want && !s.p.open && !s.p.pres.leaving {
		s.p.pres.shown(false)
		s.want = false
		return
	}
	s.want = want
	s.search = strings.TrimPrefix(*text, "@")
	a.cmpRefLoadKinds(s)
	s.analyze()
	if s.kind != "" && s.kind != "thread" {
		s.favs = false
	}
	a.cmpRefDebounce(s)
	a.cmpRefSearch(s, "", wsID)
	s.build()
	opening := s.want && !s.p.pres.was
	if !s.want && s.p.open {
		s.favs = false
	}
	rs := cmpRefReset{n: len(s.flat), dq: s.dq, kind: s.kind, openedOnce: true}
	if opening || rs != s.resetAt {
		s.resetAt = rs
		s.sel, s.scroll = 0, false
	}
	s.p.top = true
	s.p.open = s.want
	a.cmpCard(c, p, anchor, &s.p, 400, 8, func(panel ui.Element) {
		panel.KeepFocus()
		listH := float32(320)
		if s.listH > 0 && s.listH+6.5 < listH {
			listH = s.listH + 6.5
		}
		hdrH := float32(13 + 9.75)
		if s.info(s.kind) != nil {
			hdrH = 16.25 + 9.75
		}
		if s.kind == "" || s.kind == "thread" {
			hdrH = 13.333 + 3.25 + 9.75
		}
		cardH := 2 + hdrH + listH
		if s.invalid != "" {
			cardH += s.bannerH + 3.25
		}
		if s.kind == "" && s.invalid == "" {
			cardH += 14 + 9.75 + 1
		}
		panel.Height(cardH + 2)
		ui.Column(c).Height(cardH).Radius(radiusMd).Border(1, p.Border).Background(p.Popover).Clip().Children(func() {
			ui.Column(c).Height(hdrH).Shrink(0).Justify(ui.Center).Children(func() { a.szPjResumeHeader(c, p, r, s, text) })
			if s.invalid != "" {
				bn := ui.Row(c).Shrink(0).Margin(0, 3.25, 3.25, 3.25).Gap(4.875).AlignItems(ui.Center).Radius(radiusSm).
					Background(p.Destructive.Alpha(0.1)).Padding(4.875, 6.5)
				if h := bn.Bounds().H; h > 0 {
					s.bannerH = h
				} else if s.bannerH == 0 {
					s.bannerH = lhXs + 9.75
				}
				bn.Children(func() {
					ui.Icon(c, cmpAlertCircle).Size(12, 12).TextColor(p.Destructive).Shrink(0)
					ui.Text(c, i18n.T("references.picker.unknownType", "No reference type “{{name}}” — pick a type below", "name", s.invalid)).
						FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Grow(1).Shrink(1).MinWidth(0)
				})
			}
			ui.Scroll(c).Height(listH).Shrink(0).Padding(3.25).Children(func() {
				list := ui.Column(c).Shrink(0)
				defer func() {
					if h := list.Bounds().H; h > 0 {
						s.listH = h
					}
				}()
				list.Children(func() { a.szPjResumeList(c, p, r, s, text, pick) })
			})
			if s.kind == "" && s.invalid == "" {
				ui.Box(c).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(4.875, 6.5).Children(func() {
					ui.Text(c, i18n.T("references.picker.filterHint", "Filter:")).FontSize(10).FixedLineHeight(14).TextColor(p.MutedForeground.Alpha(0.7))
				})
			}
		})
	})
	if s.want && !s.p.open {
		r.open = false // Escape or a press outside closed it
	}
}

func (a *App) szPjResumeList(c *ui.Context, p *theme.Palette, r *szPjResume, s *cmpRefState, text *string, pick func(api.CmpRefCandidate)) {
	hov := -1
	idx := 0
	if !s.favActive() && len(s.types) > 0 {
		cmpRefSection(c, p, i18n.T("references.picker.types", "Types"))
		for _, k := range s.types {
			row, hovered := cmpRefRowBase(c.Key("k"+k.Kind), p, s, idx, s.label(k.Kind))
			prefix := k.Kind
			if len(k.Prefixes) > 0 {
				prefix = k.Prefixes[0]
			}
			row.Children(func() {
				ui.Icon(c, cmpRefIcon(k.Kind)).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
				ui.Text(c, s.label(k.Kind)).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0)
				ui.Text(c, prefix+":").Font(theme.FontMono).FontSize(10).FixedLineHeight(14.286).TextColor(p.MutedForeground).Shrink(0)
				cmpRefChip(c, p, cmpRefScope(k.Scope), p.MutedForeground, 14.286)
			})
			if row.Clicked() {
				*text = prefix + ":"
				r.caretEnd = true
			}
			if hovered {
				hov = idx
			}
			idx++
		}
		ui.Box(c).Height(3.25).Shrink(0)
	}
	if s.invalid == "" {
		if s.grouped {
			for gi := range s.groups {
				g := &s.groups[gi]
				if s.kind == "" {
					a.cmpRefGroupHeader(c, p, s, g)
				}
				for i := g.from; i < g.to; i++ {
					if a.szPjResumeObjRow(c, p, r, s, i, pick, false) {
						hov = i
					}
				}
				if g.viewAll != "" {
					b := ui.ButtonBase(c.Key("all"+g.kind)).Gap(4.875).Padding(3.25, 6.5).Radius(radiusSm).AlignItems(ui.Center).Label(g.viewAll)
					fg := p.MutedForeground
					if b.Hovered() {
						b.Background(p.Foreground.Alpha(0.05))
						fg = p.Foreground
					}
					b.Transition(colorFade(hoverDuration)).Children(func() {
						ui.Text(c, g.viewAll).FontSize(11).FixedLineHeight(15).TextColor(fg)
					})
					if b.Clicked() {
						prefix := g.kind
						if k := s.info(g.kind); k != nil && len(k.Prefixes) > 0 {
							prefix = k.Prefixes[0]
						}
						*text = prefix + ":"
						r.caretEnd = true
					}
				}
				if gi < len(s.groups)-1 {
					ui.Box(c).Height(3.25).Shrink(0)
				}
			}
		} else {
			for i := idx; i < len(s.flat); i++ {
				if a.szPjResumeObjRow(c, p, r, s, i, pick, true) {
					hov = i
				}
			}
		}
	}
	if len(s.flat) == 0 {
		msg := i18n.T("references.picker.empty", "No matches — try another word or a kind: prefix")
		switch {
		case s.loading:
			msg = i18n.T("references.picker.searching", "Searching…")
		case s.invalid != "":
			msg = i18n.T("references.picker.pickType", "Pick a type")
		}
		ui.Text(c, msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Padding(13, 0).TextAlign(ui.Center).FillWidth()
	}
	if hov != s.hov {
		if hov >= 0 {
			s.sel = hov
		}
		s.hov = hov
	}
}

// szPjResumeHeader is the title, or the way back out of a kind, and the
// Favorites toggle with the scope chip or "Searching…".
func (a *App) szPjResumeHeader(c *ui.Context, p *theme.Palette, r *szPjResume, s *cmpRefState, text *string) {
	active := s.info(s.kind)
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(4.875, 6.5).Children(func() {
		if active != nil {
			back := i18n.T("references.picker.back", "Back to all types")
			b := ui.ButtonBase(c.Key("back")).Margin(0, 0, 0, -3.25).Gap(4.875).Padding(1.625, 3.25).Radius(radiusSm).AlignItems(ui.Center).
				Label(back).Tooltip(back)
			fg := p.MutedForeground
			if b.Hovered() {
				b.Background(p.Foreground.Alpha(0.05))
				fg = p.Foreground
			}
			fg = fadeColor(b, cmpRefBackFg{}, fg, hoverDuration)
			b.Transition(colorFade(hoverDuration)).Children(func() {
				ui.Icon(c, cmpChevronLeft).Size(12, 12).TextColor(fg).Shrink(0)
				ui.Icon(c, cmpRefIcon(active.Kind)).Size(12, 12).TextColor(fg)
				ui.Text(c, s.label(active.Kind)).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg)
			})
			if b.Clicked() {
				*text = szPjKindHead.ReplaceAllString(*text, "") // handleResumeKindClear
				r.caretEnd = true
			}
		} else {
			ui.Text(c, i18n.T("references.picker.title", "Reference anything")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
		}
		ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
			if active == nil || active.Kind == "thread" {
				on := s.favActive()
				fav := i18n.T("references.picker.favorites", "Favorites")
				b := ui.ButtonBase(c.Key("fav")).Gap(3.25).Radius(3.25).Padding(1.625, 4.875).AlignItems(ui.Center).Label(fav)
				fg, bg := p.MutedForeground, p.Muted
				icon := cmpStar
				if on {
					bg, fg, icon = g5Amber500.Alpha(0.15), g5Amber600, cmpStarFill
					if p.Dark {
						fg = ui.Hex("#d3bb93")
					}
				} else if b.Hovered() {
					fg = p.Foreground
				}
				fg = fadeColor(b, cmpRefFavFg{}, fg, hoverDuration)
				b.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
					ui.Icon(c, icon).Size(10, 10).TextColor(fg)
					ui.Text(c, fav).FontSize(10).FixedLineHeight(13.333).TextColor(fg)
				})
				if b.Clicked() {
					s.favs = !s.favs
				}
			}
			switch {
			case active != nil:
				cmpRefChip(c, p, cmpRefScope(active.Scope), p.MutedForeground, 13.333)
			case s.loading:
				ui.Text(c, i18n.T("references.picker.searching", "Searching…")).FontSize(10).FixedLineHeight(13.333).TextColor(p.MutedForeground).Opacity(0.6)
			}
		})
	})
}

func (a *App) szPjResumeObjRow(c *ui.Context, p *theme.Palette, r *szPjResume, s *cmpRefState, i int, pick func(api.CmpRefCandidate), showKind bool) bool {
	cd := s.flat[i].cand
	if cd == nil {
		return false
	}
	row, hovered := cmpRefRowBase(c.Key("o"+cd.URI), p, s, i, cd.Title)
	del := false
	row.Children(func() {
		ui.Icon(c, cmpRefIcon(cd.Kind)).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, cd.Title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
			if cd.Subtitle != "" {
				ui.Text(c, cd.Subtitle).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Margin(1.625, 0, 0, 0)
			}
		})
		if showKind {
			l := cd.Kind
			if k := s.info(cd.Kind); k != nil {
				l = k.Label
			}
			ui.Text(c, strings.ToUpper(l)).FontSize(10).FixedLineHeight(14.286).LetterSpacing(0.25).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
		}
		if cd.Kind == "snippet" {
			lbl := i18n.T("references.deleteSnippet.action", "Delete snippet")
			b := ui.ButtonBase(c.Key("del")).Padding(1.625).Radius(3.25).Shrink(0).Label(lbl).Tooltip(lbl)
			fg := p.MutedForeground.Alpha(0.6)
			if b.Hovered() {
				fg = p.Destructive
			}
			op := float32(0)
			if hovered || i == s.sel {
				op = 1
			}
			b.Opacity(op).Children(func() { ui.Icon(c, cmpTrash2).Size(11.375, 11.375).TextColor(fg) })
			if b.Clicked() {
				del = true
				a.szPjResumeDeleteSnippet(s, *cd)
			}
		}
	})
	if row.Clicked() && !del {
		pick(*cd)
		r.open = false
	}
	return hovered
}

func (a *App) szPjResumeDeleteSnippet(s *cmpRefState, cd api.CmpRefCandidate) {
	cl := a.client
	if cl == nil {
		return
	}
	go func() {
		err := cl.CmpDeleteSnippet(a.ctx, cd.ID)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			s.cache = map[string]*cmpRefRes{}
			s.skey = ""
			if cs := a.cmp.refs; cs != nil { // the composer's picker shows snippets too
				cs.cache = map[string]*cmpRefRes{}
				cs.skey = ""
			}
			a.showSuccess(i18n.T("references.deleteSnippet.deleted", "Snippet deleted"), cd.Title)
		})
	}()
}

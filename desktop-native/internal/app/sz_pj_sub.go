package app

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The project icon popover's sub-pages, as AppIconPicker.tsx and
// SiteIconPicker.tsx: h-[400px] w-[320px], a header (px-1.5 py-1.5 gap-1
// border-b border/60) of a ghost icon-sm back button and an h-7 search
// field, then the body.

const (
	szPjSubW     = 320
	szPjSubH     = 400
	szPjHeadH    = 26 + 2*4.875 + 1 // icon-sm + py-1.5 + border
	szPjCellH    = 6.5 + 29.25 + 3.25 + 10.5*1.25 + 4.875
	szPjCellGap  = 1.625
	szPjBodyPad  = 4.875
	szPjIconConc = 4 // app icons fetched at once (the img loading="lazy" budget)
)

// szPjSubState is the sub-pages' own state.
type szPjSubState struct {
	fail     map[string]bool // icons that failed: the cell is hidden
	inflight int
	scroll   ui.ScrollState
	picking  bool
	siteSeen string // last typed address, to reset to idle on change
	siteGen  int
}

// szPjSubHeader is the back button and the search/address field.
func (a *App) szPjSubHeader(c *ui.Context, p *theme.Palette, value *string, focused *bool, icon *ui.SVG, ph string, onEnter func()) {
	st := &a.pj().card.ident
	ui.Row(c).Shrink(0).Padding(4.875).Gap(3.25).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
		label := i18n.T("projectCard.backToEmoji", "Back to emoji")
		b := ui.ButtonBase(c.Key("back")).Size(26, 26).Shrink(0).Radius(8.125).Justify(ui.Center).AlignItems(ui.Center).Label(label)
		bg := ui.Transparent
		if b.Hovered() {
			bg = p.Muted.Alpha(0.5)
		}
		b.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
			ui.Icon(c, pjiChevronLeft).Size(13, 13).TextColor(p.Foreground)
		})
		szTitleTip(c, p, b, label)
		if b.Clicked() {
			st.view, st.emojiF = "", false
		}
		field := ui.Row(c.Key("field")).Grow(1).MinWidth(0).Height(22.75).Radius(radiusMd).Padding(0, 6.5, 0, 22.75).AlignItems(ui.Center)
		var in ui.Element
		field.Children(func() {
			ui.Icon(c, icon).Size(13, 13).TextColor(p.MutedForeground.Alpha(0.7)).Absolute().Left(6.5).Top((22.75 - 13) / 2).PassThrough()
			in = ui.TextInputBase(c.Key("q"), value).Placeholder(ph).PlaceholderColor(p.MutedForeground.Alpha(0.7)).TextColor(p.Foreground).
				FontSize(13).Grow(1).Height(22.75).Background(ui.Transparent).BorderWidth(0)
			if !*focused {
				in.Focus()
				*focused = true
			}
			if onEnter != nil {
				in.OnSubmit(onEnter)
			}
		})
		alpha := float32(0.04)
		if in.Focused() {
			alpha = 0.06
		}
		field.Background(p.Foreground.Alpha(alpha))
	})
}

// szPjAppsView is AppIconPicker: a 4-column grid of the installed apps.
// Only the visible rows are built, and their icons are fetched at most
// szPjIconConc at a time, top first.
func (a *App) szPjAppsView(c *ui.Context, p *theme.Palette, ws *api.Workspace) {
	st := &a.pj().card.ident
	sz := &st.sz
	T := i18n.T
	a.szPjSubHeader(c, p, &st.appsQ, &st.appsF, pjiSearch, T("projectCard.searchApps", "Search apps"), nil)
	if sz.fail == nil {
		sz.fail = map[string]bool{}
	}
	if st.appIcon == nil {
		st.appIcon, st.appReq = map[string]ui.ImageSource{}, map[string]bool{}
	}
	q := strings.ToLower(strings.TrimSpace(st.appsQ))
	var list []api.PjInstalledApp
	matched := 0
	for _, ap := range st.apps {
		if q == "" || strings.Contains(strings.ToLower(ap.Name), q) || strings.Contains(strings.ToLower(filepath.Base(ap.Path)), q) {
			matched++
			if !sz.fail[ap.Path] { // a failed icon hides its cell, the list still counts it
				list = append(list, ap)
			}
		}
	}
	if st.appsSt != 2 || matched == 0 {
		msg := T("projectCard.noApps", "No apps found")
		if st.appsSt != 2 {
			msg = T("projectCard.loadingApps", "Loading apps…")
		}
		ui.Column(c).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Text(c, msg).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		return
	}
	cw := float32(szPjSubW-2*szPjBodyPad-3*szPjCellGap) / 4
	rowH := float32(szPjCellH + szPjCellGap)
	rows := (len(list) + 3) / 4
	viewH := float32(szPjSubH - szPjHeadH)
	first := int((sz.scroll.Y-szPjBodyPad)/rowH) - 1
	last := int((sz.scroll.Y+viewH)/rowH) + 1
	first = max(first, 0)
	last = min(last, rows-1)
	ui.Scroll(c.Key("apps")).Grow(1).MinHeight(0).Padding(szPjBodyPad).TrackScroll(&sz.scroll).Children(func() {
		ui.Box(c).FillWidth().Height(float32(rows)*rowH - szPjCellGap).Children(func() {
			for r := first; r <= last; r++ {
				for col := 0; col < 4; col++ {
					i := r*4 + col
					if i >= len(list) {
						break
					}
					a.szPjAppCell(c.Key(fmt.Sprint("a", list[i].Path)), p, ws, list[i], float32(col)*(cw+szPjCellGap), float32(r)*rowH, cw)
				}
			}
		})
	})
}

func (a *App) szPjAppCell(c *ui.Context, p *theme.Palette, ws *api.Workspace, ap api.PjInstalledApp, x, y, w float32) {
	st := &a.pj().card.ident
	sz := &st.sz
	path := ap.Path
	if !st.appReq[path] && a.client != nil && sz.inflight < szPjIconConc {
		st.appReq[path] = true
		sz.inflight++
		cl := a.client
		local := st.appsLocal
		go func() {
			var b []byte
			var err error
			if local {
				b, err = pjLocalAppIcon(path)
			} else {
				b, _, err = cl.PjFetchBytes(a.ctx, cl.PjAppIconURL(path))
			}
			var src ui.ImageSource
			if err == nil {
				src, _ = ui.DecodeImage(b)
				releaseBitmapPixels(src)
			}
			a.update(func() {
				sz.inflight--
				if src == nil {
					sz.fail[path] = true // onError: the cell goes away
					return
				}
				st.appIcon[path] = src
				if local {
					if st.appPNG == nil {
						st.appPNG = map[string][]byte{}
					}
					st.appPNG[path] = b
				}
			})
		}()
	}
	src := st.appIcon[path]
	b := ui.ButtonBase(c).Absolute().Left(x).Top(y).Size(w, szPjCellH).Column().AlignItems(ui.Center).
		Padding(6.5, 3.25, 4.875, 3.25).Gap(3.25).Radius(8.125).Label(ap.Name).Disabled(src == nil)
	bg := ui.Transparent
	if b.Hovered() {
		bg = p.Muted
	}
	b.Background(bg).Transition(colorFade(hoverDuration)).Children(func() {
		ui.Box(c).Size(29.25, 29.25).Shrink(0).Children(func() {
			if src != nil {
				ui.Image(c, src).Size(29.25, 29.25).Fit(ui.Contain)
			}
		})
		ui.Text(c, ap.Name).FontSize(10.5).LineHeight(1.25).FillWidth().TextColor(p.MutedForeground).TextAlign(ui.Center).MaxLines(1).Ellipsis("…")
	})
	szTitleTip(c, p, b, ap.Name)
	if b.Clicked() && src != nil && !sz.picking && st.appPNG[path] != nil {
		a.pjSetIcon(ws, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(st.appPNG[path]))
	} else if b.Clicked() && src != nil && !sz.picking && a.client != nil {
		sz.picking = true
		cl := a.client
		go func() {
			bs, ct, err := cl.PjFetchBytes(a.ctx, cl.PjAppIconURL(path))
			a.update(func() {
				sz.picking = false
				if err != nil { // stay on the list so another app can be picked
					return
				}
				if !strings.HasPrefix(ct, "image/") {
					ct = "image/png"
				}
				a.pjSetIcon(ws, "data:"+ct+";base64,"+base64.StdEncoding.EncodeToString(bs))
			})
		}()
	}
}

var szPjSchemeRe = lazyre.New(`(?i)^[a-z][a-z0-9+.-]*://`)

// szPjHostOf is SiteIconPicker's hostOf.
func szPjHostOf(in string) string {
	s := in
	if !szPjSchemeRe.MatchString(s) {
		s = "https://" + s
	}
	if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return in
}

// szPjSiteView is SiteIconPicker: type an address, Enter looks it up.
func (a *App) szPjSiteView(c *ui.Context, p *theme.Palette, ws *api.Workspace) {
	st := &a.pj().card.ident
	sz := &st.sz
	T := i18n.T
	lookup := func() {
		site := strings.TrimSpace(st.site)
		if site == "" || a.client == nil {
			return
		}
		sz.siteGen++
		gen := sz.siteGen
		st.siteSt, st.siteFor = 1, site
		cl := a.client
		go func() {
			u, err := cl.PjSiteIcon(a.ctx, site)
			a.update(func() {
				if sz.siteGen != gen {
					return
				}
				if err != nil || u == "" {
					st.siteSt = 3
					return
				}
				st.siteSt, st.siteURL = 2, u
			})
		}()
	}
	a.szPjSubHeader(c, p, &st.site, &st.siteF, pjiGlobe, T("projectCard.siteUrlPlaceholder", "Website address, e.g. github.com"), lookup)
	if st.site != sz.siteSeen { // onChange: back to the hint unless a lookup is running
		sz.siteSeen = st.site
		if st.siteSt != 1 {
			st.siteSt = 0
		}
	}
	tile := func(body func()) {
		ui.Box(c).Size(52, 52).Shrink(0).Radius(13).Border(1, p.Foreground.Alpha(0.08)).Background(p.Foreground.Alpha(0.03)).
			Justify(ui.Center).AlignItems(ui.Center).Children(body)
	}
	ui.Column(c).Grow(1).MinHeight(0).Justify(ui.Center).AlignItems(ui.Center).Padding(0, 19.5).Children(func() {
		if st.siteSt == 2 {
			tile(func() {
				if src, ok := pjDataImage(st.siteURL); ok {
					ui.Image(c, src).Size(32.5, 32.5).Fit(ui.Contain)
				}
			})
			ui.Text(c, szPjHostOf(st.siteFor)).FontSize(13).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Margin(9.75, 0, 0, 0)
			btn := pjPrimaryBtn(c.Key("use"), p, T("projectCard.useSiteIcon", "Use this icon"), false, false, true)
			btn.Margin(13, 0, 0, 0)
			if btn.Clicked() {
				a.pjSetIcon(ws, st.siteURL)
			}
			return
		}
		tile(func() {
			ic := ui.Icon(c, sziGlobe).Size(24, 24).TextColor(p.MutedForeground.Alpha(0.5))
			if st.siteSt == 1 {
				artPaintPulse(ic)
			}
		})
		msg := T("projectCard.siteHint", "")
		switch st.siteSt {
		case 1:
			msg = T("projectCard.loadingSiteIcon", "Fetching icon…")
		case 3:
			msg = T("projectCard.noSiteIcon", "")
		}
		ui.Text(c, msg).FontSize(textXs).LineHeight(1.625).TextColor(p.MutedForeground).TextAlign(ui.Center).Wrap().Margin(9.75, 0, 0, 0)
	})
}

// szPjLabel is shadcn's Label: text-sm font-medium leading-none, in the
// foreground colour (the project card's section headings).
func szPjLabel(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textSm).FontWeight(500).LineHeight(1).TextColor(p.Foreground)
}

package app

// Background sessions (metadata.personalRun): threads Alma started on her own
// via `alma personal dispatch` or inbound routing. Like iOS and Android's
// BackgroundSessionsView, they stay out of the main sidebar list (unless
// favorited or pinned) and live behind an icon in the sidebar footer, its
// count in the tooltip and the popover's head (Discord: 南京最清纯).

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bgRunShelf is the Background sessions popover's state (on sbState).
type bgRunShelf struct {
	open   bool
	pres   presence
	q      string
	focusQ bool
}

// sbIBgRun is lucide history (clock-arrow-counterclockwise), matching mobile's
// Background Sessions glyph.
var sbIBgRun = lucide(`<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l4 2"/>`)

// bgRunThread reports whether t carries a truthy metadata.personalRun object.
func bgRunThread(t *api.Thread) bool {
	if t == nil || len(t.Metadata) == 0 {
		return false
	}
	return sbThreadMeta(t).hasPersonalRun
}

// bgRunTucked reports whether t is tucked into the Background sessions shelf
// instead of appearing as a top-level sidebar row. Favoriting or pinning a
// background run promotes it back onto the main list (parity with iOS/Android).
func bgRunTucked(t *api.Thread) bool {
	return bgRunThread(t) && !t.IsFavorited && t.FavoritePinnedOrder == nil
}

// bgRunList returns tucked background sessions in a.threads order (newest first),
// excluding completely hidden herdr follow-ups and archived threads.
func (a *App) bgRunList() []*api.Thread {
	k := a.sbListKeyNow(true)
	if k == a.sb.bgKey && a.sb.bgVis != nil {
		return a.sb.bgVis
	}
	a.sb.bgKey = k
	out := a.sb.bgVis[:0]
	for i := range a.threads {
		t := &a.threads[i]
		if hiddenFromThreadList(*t) || a.sb.mo.smoked[t.ID] || ux38Archived(t) || !bgRunTucked(t) {
			continue
		}
		out = append(out, t)
	}
	clear(out[len(out):cap(out)])
	if out == nil {
		out = []*api.Thread{}
	}
	a.sb.bgVis = out
	return out
}

// bgRunBanner is the quiet banner shown when viewing a tucked background session.
func (a *App) bgRunBanner(c *ui.Context, p *theme.Palette, id string) {
	t := a.threadByID(id)
	if t == nil || hiddenFromThreadList(*t) || ux38Archived(t) || !bgRunTucked(t) {
		return
	}
	cvBanner(c, p, "cvb-bgrun", sbIBgRun, func() {
		ui.Text(c, i18n.T("sidebar.background.banner", "Background session")).
			FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		if cvBannerAction(c, p, "cvb-bgrun-keep", i18n.T("sidebar.background.keepInSidebar", "Keep in sidebar")) {
			a.sbToggleFavorite(id)
		}
	})
}

// bgRunning is how many of list are at work now.
func (a *App) bgRunning(list []*api.Thread) int {
	n := 0
	if len(a.generating) > 0 {
		for _, t := range list {
			if a.generating[t.ID] {
				n++
			}
		}
	}
	return n
}

// bgRunPill is the sidebar footer's Background sessions icon and popover.
// "Background 53" in words took half of the foot from the quota and the
// computer: the count is in the tooltip, and a dot says some are at work.
func (a *App) bgRunPill(c *ui.Context, p *theme.Palette) {
	sh := &a.sb.bg
	list := a.bgRunList()
	if len(list) == 0 {
		sh.open = false
		return
	}
	label := i18n.T("sidebar.background.shelf", "Background") + " " + itoa(len(list))
	running := a.bgRunning(list)
	if running > 0 {
		label += " · " + i18n.T("sidebar.background.running", "{{count}} running", "count", running)
	}
	a.sbFootGap(c)
	b := footIcon(c, p, "bgrun-pill", sbIBgRun, label, sh.open, func() {
		if running > 0 {
			ui.Box(c.Key("running")).Absolute().Top(3.25).Right(3.25).Size(4.875, 4.875).Radius(999).Background(p.Foreground.Alpha(0.7)).PassThrough()
		}
	})
	if b.Clicked() {
		sh.open = !sh.open
		sh.focusQ = sh.open
	}
	if !sh.pres.shown(sh.open) {
		return
	}
	keep := true
	ui.PopoverBase(c, b, &keep, func(panel ui.Element) {
		menuPanel(panel, p, 300).MaxHeight(480)
		panel.AttachTo(b, ui.AnchorTopLeft, ui.AnchorBottomLeft).Margin(0, 0, 6.5, 0)
		v := sh.pres.progress(panel, sh.open, radixDuration, ui.CubicBezier(.23, 1, .32, 1))
		sc := .95 + .05*v
		panel.TransformOrigin(0, 1).Opacity(v).Scale(sc, sc)
		if !sh.open {
			panel.IgnoreInput(true)
		}
		panel.Children(func() {
			ui.Column(c.Key("bgrun-head")).Shrink(0).Padding(4.875, 6.5, 4.875, 6.5).Gap(1.625).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(4.875).Children(func() {
					ui.Text(c, i18n.T("sidebar.background.title", "Background sessions")).
						FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).Grow(1).MinWidth(0)
					ui.Text(c, itoa(len(list))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
				})
				ui.Text(c, i18n.T("sidebar.background.hint", "Favorite to keep on the main list")).
					FontSize(10.5).LineHeight(1.35).TextColor(p.MutedForeground).MaxLines(2).Wrap()
			})
			if len(list) > ux38FilterFrom {
				ui.Box(c.Key("bgrun-q")).Shrink(0).Padding(1.625, 1.625, 4.875, 1.625).Children(func() {
					in := ui.TextInputBase(c.Key("in"), &sh.q).FillWidth().Height(26).Radius(radiusSm).
						Background(p.Muted.Alpha(0.6)).Padding(0, 8.125).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
						Placeholder(i18n.T("common.searchThreads", "Search threads")).PlaceholderColor(p.MutedForeground).
						Label(i18n.T("common.searchThreads", "Search threads"))
					if sh.focusQ {
						sh.focusQ = false
						in.Focus()
					}
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape && sh.q != "" {
							sh.q = ""
							return true
						}
						return false
					})
				})
			} else {
				sh.q = ""
			}
			filtered := a.ux38Filter(list, sh.q)
			ui.Scroll(c.Key("bgrun-list")).Grow(1).Shrink(1).Children(func() {
				if len(filtered) == 0 {
					ui.Text(c, i18n.T("commandPalette.noResults", "No results found.")).Padding(6.5).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					return
				}
				for _, t := range filtered {
					a.bgRunRow(c, p, t)
				}
			})
		})
	})
	if !keep {
		sh.open = false
	}
}

// bgRunRow is one tucked background session in the popover: click opens it,
// hover reveals Keep (favorite), Archive, and Delete.
func (a *App) bgRunRow(c *ui.Context, p *theme.Palette, t *api.Thread) {
	id := t.ID
	title := sbTitle(t)
	// Fixed height with zero vertical padding so mounting 22px Archive/Delete
	// icons or the armed Delete on hover never grows the row.
	r := ui.ButtonBase(c.Key("bg-"+id)).Height(30).Radius(radiusSm).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).Label(title)
	hov := r.Hovered()
	if hov || r.FocusVisible() {
		r.Background(p.Muted)
	}
	promote, arch, del := false, false, false
	r.Children(func() {
		if a.generating[id] {
			g5Spin(ui.Icon(c, luLoaderCircle).Size(12, 12).TextColor(p.MutedForeground).Shrink(0))
		}
		ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start).Grow(1).MinWidth(0)
		if !hov && a.armedDelete != id {
			if pj := a.threadProject(id); pj != "" {
				ui.Text(c, pj).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0).MaxWidth(96)
			}
			if ago := sbShortAgo(sbParseTime(t.UpdatedAt), time.Now()); ago != "" {
				ui.Text(c, ago).FontSize(10.5).LineHeight(1.3).TextColor(p.MutedForeground).Shrink(0)
			}
		} else {
			armed := a.armedDelete == id && c.Now().Sub(a.armedAt) < 3*time.Second
			if !armed {
				lbl := i18n.T("sidebar.background.keep", "Keep")
				w := ui.ButtonBase(c.Key("keep")).Shrink(0).Padding(1.625, 6.5).Radius(999).Label(lbl).
					Tooltip(i18n.T("sidebar.background.keepInSidebar", "Keep in sidebar"))
				if w.Hovered() {
					w.Background(p.Foreground.Alpha(0.08))
				}
				w.Children(func() {
					ui.Text(c, lbl).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
				})
				promote = w.Clicked()
				arch = a.sbArchiveButton(c, p, t)
			}
			del = a.deleteButton(c, p, id)
		}
	})
	switch {
	case promote:
		a.sbToggleFavorite(id)
	case arch:
	case del:
	case r.Clicked():
		a.sb.bg.open = false
		a.navigate(id)
	}
}

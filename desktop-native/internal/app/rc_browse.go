package app

// A remote chat's folders are on its computer, where this computer's
// folder picker can't look: rcPickDir browses them through that
// computer's server (GET /api/fs/browse) instead.

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type rcBrowseState struct {
	open   bool
	pres   presence
	busy   bool
	err    string
	at     api.FsListing
	scroll ui.ScrollState
	gen    int
	done   func(dir string)
	cancel func()
}

// rcPickDir asks for a folder on the chat's computer: the system picker
// for this one, the browser dialog for another. done gets the folder off
// the UI thread, as the system picker's callers expect; cancel (may be
// nil) runs on the UI thread when nothing was picked.
func (a *App) rcPickDir(done func(dir string), cancel func()) {
	a.rcPickDirAt("", "", done, cancel)
}

// rcPickDirAt is rcPickDir opening at start ("" for the default), titled
// title.
func (a *App) rcPickDirAt(start, title string, done func(dir string), cancel func()) {
	if !a.rcRemote() && !webBuild {
		if !mygo.App.IsReady() {
			if cancel != nil {
				cancel()
			}
			return
		}
		go func() {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Directory: true, CreateDirectories: true, DefaultPath: start, Title: title})
			if err != nil || len(paths) == 0 || paths[0] == "" {
				if cancel != nil {
					a.update(cancel)
				}
				return
			}
			done(paths[0])
		}()
		return
	}
	b := &a.rcb
	b.open, b.done, b.cancel, b.err = true, done, cancel, ""
	b.at = api.FsListing{}
	a.rcBrowseTo(start)
}

// rcBrowseTo lists the folder path ("" = home).
func (a *App) rcBrowseTo(path string) {
	b := &a.rcb
	cl := a.client
	if cl == nil {
		return
	}
	b.busy, b.err = true, ""
	b.gen++
	gen := b.gen
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		l, err := cl.FsBrowse(ctx, path)
		a.update(func() {
			if gen != b.gen {
				return
			}
			b.busy = false
			if err != nil {
				b.err = err.Error()
				return
			}
			b.at = l
			b.scroll = ui.ScrollState{}
		})
	}()
}

func (a *App) rcBrowseClose(picked string) {
	b := &a.rcb
	if !b.open {
		return
	}
	b.open = false
	b.gen++
	done, cancel := b.done, b.cancel
	b.done, b.cancel = nil, nil
	if picked != "" && done != nil {
		go done(picked)
	} else if cancel != nil {
		cancel()
	}
}

// rcBrowseDialog is the folder browser: the folder's path with the way
// up, its folders, and Choose for the folder shown.
func (a *App) rcBrowseDialog(c *ui.Context, p *theme.Palette) {
	b := &a.rcb
	msgDialog(c, p, "rc-browse", &b.pres, b.open, func() { a.rcBrowseClose("") }, 480, func() {
		g4DlgHeader(c, p, i18n.T("remoteChat.browse.title", "Choose a folder"), a.rcHostName())
		ui.Column(c).Gap(6.5).Padding(0, sgStep16).Children(func() {
			ui.Row(c.Key("rc-browse-path")).Gap(4.875).AlignItems(ui.Center).Children(func() {
				up := g4Btn(c.Key("rc-up"), p, g4B{v: g4Ghost, sm: true, iconOnly: true, icon: cmpArrowUp,
					label: i18n.T("remoteChat.browse.up", "Up"), disabled: b.busy || b.at.Parent == nil})
				if up.Clicked() && b.at.Parent != nil {
					a.rcBrowseTo(*b.at.Parent)
				}
				home := g4Btn(c.Key("rc-home"), p, g4B{v: g4Ghost, sm: true, iconOnly: true, icon: rcIHome,
					label: i18n.T("remoteChat.browse.home", "Home"), disabled: b.busy})
				if home.Clicked() {
					a.rcBrowseTo("")
				}
				ui.Text(c, b.at.Path).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
					Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
			})
			ui.Scroll(c.Key("rc-browse-list")).Height(300).FillWidth().Radius(radiusMd).
				BorderWidth(1, 1, 1, 1).BorderColor(p.Border).TrackScroll(&b.scroll).Children(func() {
				ui.Column(c).Padding(3.25).Children(func() {
					if b.err != "" {
						g4Xs(c, b.err, p.Destructive).Padding(6.5)
						return
					}
					for _, e := range b.at.Entries {
						e := e
						row := ui.ButtonBase(c.Key("rc-d-"+e.Path)).FillWidth().MinHeight(26).Padding(3.25, 6.5).Gap(6.5).
							Radius(radiusSm).AlignItems(ui.Center).Label(e.Name)
						if row.Hovered() {
							row.Background(p.Muted)
						}
						row.Children(func() {
							ui.Icon(c, luFolder).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
							ui.Text(c, e.Name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
								Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
						})
						if row.Clicked() && !b.busy {
							a.rcBrowseTo(e.Path)
						}
					}
				})
			})
		})
		g4DlgFooter(c, func() {
			if g4Btn(c.Key("rc-cancel"), p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				a.rcBrowseClose("")
			}
			if g4Btn(c.Key("rc-choose"), p, g4B{v: g4Primary, label: i18n.T("remoteChat.browse.choose", "Choose"),
				disabled: b.busy || b.at.Path == "" || b.at.Drives}).Clicked() {
				a.rcBrowseClose(b.at.Path)
			}
		})
	})
}

// rcIHome is lucide house.
var rcIHome = lucide(`<path d="M15 21v-8a1 1 0 0 0-1-1h-4a1 1 0 0 0-1 1v8"></path><path d="M3 10a2 2 0 0 1 .709-1.528l7-5.999a2 2 0 0 1 2.582 0l7 5.999A2 2 0 0 1 21 10v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"></path>`)

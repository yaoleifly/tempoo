package app

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// RemoteFolderPicker.tsx and references/WorkspacePinsDialog.tsx, as the
// Projects tab opens them.

type wsPickerState struct {
	dlg        g2Dialog
	hosts      []api.WSRemoteHost
	computers  []api.WSComputer // the agents page's, not registered here yet
	cfgHosts   []api.WSSshConfigHost
	active     *api.WSRemoteHost
	browse     *api.WSBrowse
	pathInput  string
	loading    bool
	confirming bool
	err        string
	manual     bool
	manualText string
	seq        int
	onPick     func(id string) // the composer's picker (tk_remote.go) selects the folder
}

type wsPinsState struct {
	dlg     g2Dialog
	id      string
	name    string
	pins    []api.WSPin
	loading bool
	saving  bool
	query   string
	results []api.WSRefCandidate
	active  int
	err     string
	seq     int
	lastQ   string
}

// ---- RemoteFolderPicker ----

func (a *App) wsOpenPicker(st *wsState) {
	pk := &st.picker
	pk.dlg.open, pk.dlg.id = true, "ws-picker"
	pk.active, pk.browse, pk.err, pk.manual, pk.manualText = nil, nil, "", false, ""
	pk.pathInput = "~"
	client := a.client
	if client == nil {
		return
	}
	go func() {
		hosts, err := client.WSRemoteHosts(a.ctx)
		cfg, _ := client.WSSshConfigHosts(a.ctx)
		pcs, _ := client.WSComputers(a.ctx)
		a.update(func() {
			if err != nil {
				pk.err = wsErrMsg(err)
				return
			}
			pk.hosts = hosts
			pk.computers, pk.cfgHosts = wsNewComputers(hosts, pcs, cfg)
		})
	}()
}

// wsNewComputers is the agents page's computers that aren't among the hosts,
// and the ssh config's aliases without the ones those go by.
func wsNewComputers(hosts []api.WSRemoteHost, pcs []api.WSComputer, cfg []api.WSSshConfigHost) ([]api.WSComputer, []api.WSSshConfigHost) {
	at := map[string]bool{}
	for _, h := range hosts {
		at[h.SSHTarget] = true
	}
	var fresh []api.WSComputer
	for _, m := range pcs {
		if !at[m.Target] {
			at[m.Target] = true
			fresh = append(fresh, m)
		}
	}
	var rest []api.WSSshConfigHost
	for _, h := range cfg {
		if !at[h.Alias] {
			rest = append(rest, h)
		}
	}
	return fresh, rest
}

func (a *App) wsBrowseTo(pk *wsPickerState, host api.WSRemoteHost, path string) {
	pk.seq++
	seq := pk.seq
	pk.loading, pk.err = true, ""
	client := a.client
	if client == nil {
		return
	}
	go func() {
		r, err := client.WSBrowseRemoteHost(a.ctx, host.ID, path)
		a.update(func() {
			if seq != pk.seq {
				return
			}
			pk.loading = false
			if err != nil {
				pk.err = wsErrMsg(err)
				return
			}
			pk.browse, pk.pathInput = r, r.Path
		})
	}()
}

func (a *App) wsPickHost(pk *wsPickerState, h api.WSRemoteHost) {
	pk.active, pk.browse = &h, nil
	a.wsBrowseTo(pk, h, "")
}

func (a *App) wsCreateAndPick(pk *wsPickerState, name, target, source string, after func()) {
	pk.err = ""
	client := a.client
	if client == nil {
		return
	}
	go func() {
		h, err := client.WSCreateRemoteHost(a.ctx, name, target, source)
		a.update(func() {
			if err != nil {
				var we *api.WSError
				if source == "" && asWSError(err, &we) && we.Host != nil {
					a.wsPickHost(pk, *we.Host)
					return
				}
				pk.err = wsErrMsg(err)
				return
			}
			after()
			pk.hosts = append([]api.WSRemoteHost{*h}, pk.hosts...)
			a.wsPickHost(pk, *h)
		})
	}()
}

func (a *App) wsConfirmFolder(st *wsState) {
	pk := &st.picker
	if pk.active == nil || pk.browse == nil || a.client == nil {
		return
	}
	pk.confirming, pk.err = true, ""
	host, path := *pk.active, pk.browse.Path
	name := host.Name
	for _, seg := range strings.Split(path, "/") {
		if seg != "" {
			name = seg
		}
	}
	client := a.client
	go func() {
		made, err := client.WSCreateWorkspace(a.ctx, path, name, host.ID)
		var we *api.WSError
		ok := err == nil || (asWSError(err, &we) && we.Workspace != nil && we.Workspace.ID != "")
		a.update(func() {
			pk.confirming = false
			if !ok {
				pk.err = wsErrMsg(err)
				return
			}
			pk.dlg.open = false
			if pk.onPick != nil {
				if made != nil && made.ID != "" {
					pk.onPick(made.ID)
				} else if we != nil && we.Workspace != nil {
					pk.onPick(we.Workspace.ID)
				}
			}
			a.wsLoadWorkspaces(st)
			a.wsLoadHosts(st)
		})
	}()
}

// wsListButton is a full-width list button: rounded, hover:bg-muted,
// transition-colors (active keeps the hover background).
func wsListButton(c *ui.Context, p *theme.Palette, label string, py, gap, radius float32, active bool) ui.Element {
	b := ui.ButtonBase(c).FillWidth().Padding(py, sgStep6).Gap(gap).AlignItems(ui.Center).Radius(radius).Label(label).
		Transition(colorFade(hoverDuration))
	if active || b.Hovered() {
		b.Background(p.Muted)
	}
	return b
}

func (a *App) wsPickerDialog(c *ui.Context, p *theme.Palette, st *wsState) {
	T := i18n.T
	pk := &st.picker
	pk.dlg.show(c.Key("ws-picker"), p, 480, func() {
		title, desc := T("workspace.remote.pickerTitle", "Select Remote Folder"), T("workspace.remote.pickerDescription", "")
		if pk.active != nil {
			title, desc = pk.active.Name, T("workspace.remote.browseDescription", "")
		}
		g2DialogHeader(c, p, title, desc)
		ui.Column(c).Padding(sgStep6, sgStep16).Gap(sgStep10).Children(func() {
			if pk.err != "" {
				ui.Text(c, pk.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).
					Padding(sgStep6, sgStep10).Radius(radiusMd).Border(1, p.Destructive.Alpha(0.4)).Background(p.Destructive.Alpha(0.05))
			}
			if pk.active == nil {
				a.wsPickerHosts(c, p, pk)
			} else {
				a.wsPickerBrowse(c, p, pk)
			}
		})
		g2DialogFooter(c, func() {
			if sButton(c, p, btnOutline, T("common.cancel", "Cancel"), false).Clicked() {
				pk.dlg.open = false
			}
			if pk.active != nil {
				dis := pk.browse == nil || pk.loading || pk.confirming
				if wsButtonSpin(c, p, T("workspace.remote.useThisFolder", "Use this folder"), dis, pk.confirming).Clicked() {
					a.wsConfirmFolder(st)
				}
			}
		})
	})
}

// wsButtonSpin is the primary Button with an optional mr-1.5 Loader2.
func wsButtonSpin(c *ui.Context, p *theme.Palette, label string, disabled, spin bool) ui.Element {
	if !spin {
		return sButton(c, p, btnPrimary, label, disabled)
	}
	return wsButton(c, p, btnPrimary, nil, 4.875, label, swControlH, disabled, true)
}

func (a *App) wsPickerHosts(c *ui.Context, p *theme.Palette, pk *wsPickerState) {
	T := i18n.T
	ui.Scroll(c.Key("ws-picker-hosts")).MaxHeight(320).Children(func() {
		ui.Column(c).Gap(sgStep4).Children(func() {
			host := func(key, name, target string) ui.Element {
				b := wsListButton(c.Key(key), p, name, 6.5, 8.125, radiusMd, false)
				b.Children(func() {
					ui.Icon(c, siWsServer).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
					ui.Text(c, name).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
					ui.Text(c, target).Shrink(1).MaxWidth(130).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
				})
				return b
			}
			for _, h := range pk.hosts {
				if host("h-"+h.ID, h.Name, h.SSHTarget).Clicked() {
					a.wsPickHost(pk, h)
				}
			}
			for _, m := range pk.computers {
				if host("pc-"+m.Name, m.Name, m.Target).Clicked() {
					a.wsCreateAndPick(pk, m.Name, m.Target, "", func() {
						pk.computers = slices.DeleteFunc(slices.Clone(pk.computers), func(x api.WSComputer) bool { return x.Target == m.Target })
					})
				}
			}
			if len(pk.cfgHosts) > 0 {
				mgLabelText(c, p, T("workspace.remote.fromSshConfig", "From ~/.ssh/config")).Padding(sgStep6, sgStep6, sgStep4, sgStep6)
				for _, ch := range pk.cfgHosts {
					ch := ch
					b := wsListButton(c.Key("cfg-"+ch.Alias), p, ch.Alias, 6.5, 8.125, radiusMd, false)
					b.Children(func() {
						ui.Icon(c, siWsTerminal).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
						ui.Text(c, ch.Alias).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
						sub := ch.Hostname
						if ch.User != "" {
							sub = ch.User + "@" + sub
						}
						ui.Text(c, sub).Shrink(1).MaxWidth(130).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
					})
					if b.Clicked() {
						alias := ch.Alias
						a.wsCreateAndPick(pk, "", alias, "ssh_config", func() {
							out := pk.cfgHosts[:0:0]
							for _, x := range pk.cfgHosts {
								if x.Alias != alias {
									out = append(out, x)
								}
							}
							pk.cfgHosts = out
						})
					}
				}
			}
			if len(pk.hosts) == 0 && len(pk.computers) == 0 && len(pk.cfgHosts) == 0 && !pk.manual {
				ui.Text(c, T("workspace.remote.noHosts", "")).FontSize(textXs).LineHeight(lhXs).TextAlign(ui.Center).
					TextColor(p.MutedForeground).Padding(sgStep12, sgStep6)
			}
			if pk.manual {
				ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Padding(sgStep6, sgStep6, 0, sgStep6).Children(func() {
					in := g2Input(c.Key("ws-manual"), p, &pk.manualText, "user@host", 0).Height(26).Grow(1).AutoFocus()
					submit := func() {
						t := strings.TrimSpace(pk.manualText)
						if t == "" {
							return
						}
						a.wsCreateAndPick(pk, "", t, "", func() { pk.manualText, pk.manual = "", false })
					}
					if in.Submitted() {
						submit()
					}
					if wsButton(c, p, btnPrimary, nil, 0, T("workspace.remote.connect", "Connect"), 26, strings.TrimSpace(pk.manualText) == "", false).Clicked() {
						submit()
					}
				})
				return
			}
			b := ui.ButtonBase(c.Key("ws-add-manual")).FillWidth().Padding(sgStep6).Gap(sgStep8).AlignItems(ui.Center).Radius(radiusMd).
				Label(T("workspace.remote.addHost", "Add host manually…")).Transition(colorFade(hoverDuration))
			fg := p.MutedForeground
			if b.Hovered() {
				b.Background(p.Muted)
				fg = p.Foreground
			}
			b.Children(func() {
				ui.Icon(c, siWsPlus).Size(13, 13).Shrink(0).TextColor(fg)
				ui.Text(c, T("workspace.remote.addHost", "Add host manually…")).Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1)
			})
			if b.Clicked() {
				pk.manual = true
			}
		})
	})
}

func (a *App) wsPickerBrowse(c *ui.Context, p *theme.Palette, pk *wsPickerState) {
	host := *pk.active
	ui.Row(c).Gap(sgStep4).AlignItems(ui.Center).Children(func() {
		if wsSquareGhost(c, p, siWsArrowLeft, i18n.T("common.back", "Back"), false).Clicked() {
			pk.active, pk.browse, pk.err = nil, nil, ""
			pk.seq++
			pk.loading = false
		}
		if wsSquareGhost(c, p, siWsHouse, "Home", pk.loading).Clicked() {
			a.wsBrowseTo(pk, host, "~")
		}
		in := g2Input(c.Key("ws-path"), p, &pk.pathInput, "", 0).Height(26).Grow(1).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs)
		if in.Submitted() {
			path := strings.TrimSpace(pk.pathInput)
			if path == "" {
				path = "~"
			}
			a.wsBrowseTo(pk, host, path)
		}
	})
	if pk.active == nil {
		return
	}
	box := ui.Scroll(c.Key("ws-browse")).Height(260).Radius(radiusMd).Border(1, p.Border)
	box.Children(func() {
		if pk.loading {
			ui.Column(c).Height(258).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				g2Spinner(c, box, 13, p.MutedForeground)
			})
			return
		}
		ui.Column(c).Padding(sgStep4).Gap(sgStep2).Children(func() {
			b := pk.browse
			if b != nil && b.Parent != nil {
				parent := *b.Parent
				r := wsListButton(c.Key("up"), p, "..", 4.875, 6.5, 3.25, false)
				r.Children(func() {
					ui.Icon(c, siWsFolderOpen).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
					ui.Text(c, "..").Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
				if r.Clicked() {
					a.wsBrowseTo(pk, host, parent)
				}
			}
			n := 0
			if b != nil {
				for _, e := range b.Entries {
					if !e.IsDirectory || strings.HasPrefix(e.Name, ".") {
						continue
					}
					n++
					base := b.Path
					if base == "/" {
						base = ""
					}
					target := base + "/" + e.Name
					r := wsListButton(c.Key("d-"+e.Name), p, e.Name, 4.875, 6.5, 3.25, false)
					hov := r.Hovered()
					r.Children(func() {
						ui.Icon(c, siWsFolder).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
						ui.Text(c, e.Name).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
						op := float32(0)
						if hov {
							op = 1
						}
						ui.Icon(c, siWsChevronRight).Size(11.375, 11.375).Shrink(0).TextColor(p.MutedForeground).Opacity(op).
							Transition(colorFade(hoverDuration))
					})
					if r.Clicked() {
						a.wsBrowseTo(pk, host, target)
					}
				}
			}
			if n == 0 && (b == nil || b.Parent == nil) {
				ui.Text(c, i18n.T("workspace.remote.emptyDirectory", "No subdirectories")).FontSize(textXs).LineHeight(lhXs).
					TextAlign(ui.Center).TextColor(p.MutedForeground).Padding(sgStep12, sgStep6)
			}
		})
	})
}

// wsSquareGhost is Button variant="ghost" size="icon" className="size-7".
func wsSquareGhost(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, disabled bool) ui.Element {
	b := ui.ButtonBase(c).Size(22.75, 22.75).Shrink(0).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Disabled(disabled).Transition(colorFade(hoverDuration))
	if b.Hovered() && !disabled {
		b.Background(rowHover(p))
	}
	// disabled:opacity-50 is mygo's Disabled (paint.go halves it).
	return b.Children(func() { ui.Icon(c, icon).Size(13, 13).TextColor(p.Foreground) })
}

// ---- WorkspacePinsDialog ----

func (a *App) wsOpenPins(st *wsState, w api.WSWorkspace) {
	ps := &st.pins
	ps.dlg.open, ps.dlg.id = true, "ws-pins"
	ps.id, ps.name = w.ID, w.Name
	ps.loading, ps.err, ps.query, ps.results, ps.lastQ, ps.active = true, "", "", nil, "", 0
	ps.pins = nil
	client := a.client
	if client == nil {
		return
	}
	id := w.ID
	go func() {
		r, err := client.WSPinnedReferences(a.ctx, id)
		a.update(func() {
			if ps.id != id {
				return
			}
			ps.loading = false
			if err != nil {
				ps.err = wsErrMsg(err)
				return
			}
			ps.pins = r.Own
		})
	}()
}

func (a *App) wsPersistPins(ps *wsPinsState, next []api.WSPin) {
	ps.pins, ps.saving, ps.err = next, true, ""
	client, id := a.client, ps.id
	if client == nil {
		return
	}
	go func() {
		r, err := client.WSSetPinnedReferences(a.ctx, id, next)
		a.update(func() {
			if ps.id != id {
				return
			}
			ps.saving = false
			if err != nil {
				ps.err = wsErrMsg(err)
				return
			}
			ps.pins = r.Own
		})
	}()
}

// wsPinsSearch runs the debounced search when the query changed.
func (a *App) wsPinsSearch(ps *wsPinsState) {
	if ps.query == ps.lastQ {
		return
	}
	ps.lastQ = ps.query
	ps.seq++
	seq := ps.seq
	q := strings.TrimPrefix(strings.TrimSpace(ps.query), "@")
	if q == "" {
		ps.results = nil
		return
	}
	client, id := a.client, ps.id
	if client == nil {
		return
	}
	time.AfterFunc(200*time.Millisecond, func() {
		a.update(func() {
			if seq != ps.seq {
				return
			}
			go func() {
				r, err := client.WSSearchReferences(a.ctx, q, id, "", 12)
				a.update(func() {
					if seq != ps.seq {
						return
					}
					if err != nil {
						r = nil
					}
					ps.results, ps.active = r, 0
				})
			}()
		})
	})
}

func (ps *wsPinsState) visible() []api.WSRefCandidate {
	out := make([]api.WSRefCandidate, 0, len(ps.results))
	for _, r := range ps.results {
		pinned := false
		for _, p := range ps.pins {
			if p.URI == r.URI {
				pinned = true
				break
			}
		}
		if !pinned {
			out = append(out, r)
		}
	}
	return out
}

func (a *App) wsAddPin(ps *wsPinsState, r api.WSRefCandidate) {
	for _, p := range ps.pins {
		if p.URI == r.URI {
			return
		}
	}
	label := r.Title
	if label == "" {
		label = r.URI
	}
	next := append(append([]api.WSPin{}, ps.pins...), api.WSPin{URI: r.URI, Label: label})
	a.wsPersistPins(ps, next)
	ps.query, ps.lastQ, ps.results = "", "", nil
	ps.seq++
}

func wsKindIcon(kind string) *ui.SVG {
	if ic, ok := siWsKindIcons[kind]; ok {
		return ic
	}
	return siWsKindFile
}

func (a *App) wsPinsDialog(c *ui.Context, p *theme.Palette, st *wsState) {
	T := i18n.T
	ps := &st.pins
	if ps.dlg.open {
		a.wsPinsSearch(ps)
	}
	ps.dlg.show(c.Key("ws-pins"), p, 520, func() {
		g2DialogHeader(c, p, T("workspace.pins.title", "Pinned references in {{name}}", "name", ps.name),
			T("workspace.pins.description", ""))
		col := ui.Column(c).Padding(sgStep6, sgStep16, sgStep16, sgStep16).Gap(sgStep10)
		col.Children(func() {
			if ps.loading {
				ui.Row(c).Padding(sgStep20, 0).Justify(ui.Center).Children(func() { g2Spinner(c, col, 13, p.MutedForeground) })
				return
			}
			if len(ps.pins) == 0 {
				ui.Text(c, T("workspace.pins.empty", "")).FontSize(textSm).LineHeight(lhSm).TextAlign(ui.Center).
					TextColor(p.MutedForeground).Padding(sgStep6, 0)
			} else {
				sStack(c, 3.25, func() {
					for _, pin := range ps.pins {
						pin := pin
						kind := strings.SplitN(strings.TrimPrefix(pin.URI, "alma://"), "/", 2)[0]
						ui.Row(c.Key("pin-"+pin.URI)).Padding(sgStep4, sgStep8).Gap(sgStep6).AlignItems(ui.Center).Radius(radiusMd).Border(1, p.Border).Children(func() {
							ui.Icon(c, wsKindIcon(kind)).Size(14, 14).Shrink(0).TextColor(p.MutedForeground)
							ui.Text(c, pin.Label).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
							ui.Text(c, pin.URI).Shrink(1).MaxWidth(143).Font(theme.FontMono).FontSize(11).LineHeight(16.5 / 11).
								TextColor(p.MutedForeground).MaxLines(1)
							b := ui.ButtonBase(c).Size(19.5, 19.5).Shrink(0).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
								Label(T("common.delete", "Delete")).Transition(colorFade(hoverDuration))
							fg := p.MutedForeground
							if b.Hovered() {
								b.Background(rowHover(p))
								fg = p.Destructive
							}
							b.Children(func() { ui.Icon(c, siWsX).Size(10.5625, 10.5625).TextColor(fg) })
							if b.Clicked() {
								next := make([]api.WSPin, 0, len(ps.pins))
								for _, x := range ps.pins {
									if x.URI != pin.URI {
										next = append(next, x)
									}
								}
								a.wsPersistPins(ps, next)
							}
						})
					}
				})
			}
			vis := ps.visible()
			if ps.active >= len(vis) {
				ps.active = 0
			}
			in := g2Input(c.Key("ws-pins-q"), p, &ps.query, T("workspace.pins.searchPlaceholder", ""), 0).Radius(radiusMd)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Mods != 0 {
					return false
				}
				vis := ps.visible()
				n := len(vis)
				switch k.Key {
				case ui.KeyDown:
					if n > 0 {
						ps.active = (ps.active + 1) % n
					}
					return true
				case ui.KeyUp:
					if n > 0 {
						ps.active = (ps.active - 1 + n) % n
					}
					return true
				case ui.KeyEnter:
					if n == 0 {
						return false
					}
					if ps.active < n {
						a.wsAddPin(ps, vis[ps.active])
					}
					return true
				case ui.KeyEscape:
					if ps.query != "" || n > 0 {
						ps.query, ps.lastQ, ps.results = "", "", nil
						ps.seq++
						return true
					}
				}
				return false
			})
			if len(vis) > 0 {
				ui.Scroll(c.Key("ws-pins-results")).MaxHeight(182).Radius(radiusMd).Border(1, p.Border).Children(func() {
					ui.Column(c).Padding(sgStep4).Gap(sgStep2).Children(func() {
						for i, r := range vis {
							i, r := i, r
							b := wsListButton(c.Key("r-"+r.URI), p, r.Title, 4.875, 6.5, 3.25, i == ps.active)
							if b.Hovered() {
								ps.active = i
							}
							b.Children(func() {
								ui.Icon(c, wsKindIcon(r.Kind)).Size(14, 14).Shrink(0).TextColor(p.MutedForeground)
								ui.Text(c, r.Title).Grow(1).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
								if r.Subtitle != "" {
									ui.Text(c, r.Subtitle).Shrink(1).MaxWidth(130).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
								}
							})
							if b.Clicked() {
								a.wsAddPin(ps, r)
							}
						}
					})
				})
			}
			if ps.saving {
				ui.Text(c, T("workspace.pins.saving", "Saving…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			}
			if ps.err != "" {
				ui.Text(c, ps.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
			}
		})
	})
}

// siWsKindIcons is ReferenceKindIcon's kind map.
var siWsKindIcons = map[string]*ui.SVG{
	"date": siWsKindCalendarDays, "file": siWsKindFile, "project": siWsKindFolderKanban,
	"host": siWsKindServer, "agent": siWsKindBot, "skill": siWsKindWandSparkles,
	"prompt": siWsKindScrollText, "thread": siWsKindMessageCircle, "message": siWsKindMessageSquareText,
	"snippet": siWsKindQuote, "mission": siWsKindFlag, "plan": siWsKindListTree, "mcp": siWsKindPlug,
	"model": siWsKindCpu, "memory": siWsKindBrain, "artifact": siWsKindBlocks, "tool": siWsKindTerminal,
	"task": siWsKindListChecks, "provider": siWsKindBoxes, "cron": siWsKindClock, "module": siWsKindLayoutGrid,
	"mail": siWsKindMail, "rearview": siWsKindMilestone, "crystal": siWsKindGem, "bundle": siWsKindLayers,
	"scratch": siWsKindPaperclip,
}

func asWSError(err error, out **api.WSError) bool { return errors.As(err, out) }

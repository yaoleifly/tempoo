package app

// Read-only history preview for an archived Herdr chat (Discord: jujuxia):
// clicking an archived chat's title opens its transcript on disk via
// GET /api/herdr/archive/chat without starting a terminal/CLI or changing
// archived status. Reuses the Herdr chat renderer in read-only mode: no
// composer, tool outputs collapsed by default and expandable, text selection
// & copy, and Cmd+F search.

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const hdsArchPreviewPageSize = 200

type hdsArchPreview struct {
	key          string
	host         string
	id           string
	store        *herdr.Store
	chat         herdr.ArchivedChat
	hasChat      bool
	seq          int
	phase        string // loading | ready | unavailable | outdated | failed
	code         string
	message      string
	status       int
	items        []herdr.ChatItem
	start        int
	hasOlder     bool
	loadingOlder bool
	scrolledInit bool
	initFrames   int
	settings     *herdr.AgentSettings
	home         string
	reopenErr    string
	// seek is how many earlier pages may still be read for seekQ, the
	// words the preview was opened at (hds_archive_search.go).
	seek  int
	seekQ string
	ps    *hdcPaneSt
}

// hdsArchiveOpenPreview closes the Past chats dialog and opens ch in the
// read-only history preview route without spawning a CLI or mutating archive state.
func (a *App) hdsArchiveOpenPreview(ch herdr.ArchivedChat) {
	s := &a.hds.arch
	host := s.host
	if host == "" {
		if sel := a.hdsSelected(); sel.Host != nil {
			host = sel.Host.ID
		}
	}
	if host == "" || ch.ID == "" {
		return
	}
	s.open = false
	s.prev.chat = ch
	s.prev.hasChat = true
	s.prev.reopenErr = ""
	a.navigate(herdr.ArchiveRoute(host, ch.ID))
}

// hdsArchiveClosePreview leaves the read-only preview for the most recent
// non-archive route (or the host's last pane, or /agents).
func (a *App) hdsArchiveClosePreview(hostID string) {
	a.hdsArchivePreviewLeave()
	for len(a.navBack) > 0 {
		id := a.navBack[len(a.navBack)-1]
		a.navBack = a.navBack[:len(a.navBack)-1]
		if _, _, isArch := herdr.ArchivePreviewRoute(id); isArch {
			continue
		}
		if a.routeAlive(id) && id != a.cvRoute() {
			a.cvEnter(id)
			return
		}
	}
	if id := a.hdg().lastPane[hostID]; id != "" {
		a.hdsReplace(herdr.PaneRoute(hostID, id))
		return
	}
	a.hdsReplace("/agents")
}

// hdsArchivePreviewLeave stops any background subagent read on the preview.
func (a *App) hdsArchivePreviewLeave() {
	if ps := a.hds.arch.prev.ps; ps != nil {
		ps.stopEffects()
	}
}

// hdcFileSelection is the active live chat selection, or the read-only
// archived preview selection while an archived chat is open, so file links
// in archived replies resolve and open in the editor cleanly.
func (a *App) hdcFileSelection() *hdcSel {
	if sel := a.hdcSelection(); sel != nil {
		return sel
	}
	if _, id, ok := herdr.ArchivePreviewRoute(a.cvRoute()); ok && id != "" {
		if pv := &a.hds.arch.prev; pv.id == id && pv.ps != nil {
			return pv.ps.sel
		}
	}
	return nil
}

// hdsRouteHost returns the host id in a Herdr pane, screen, or archive
// preview route, or "" otherwise.
func hdsRouteHost(route string) string {
	if h, _, _ := hdsRouteOf(route); h != "" {
		return h
	}
	if h, _, ok := herdr.ArchivePreviewRoute(route); ok {
		return h
	}
	return ""
}

func (a *App) hdsArchiveLookup(st *herdr.Store, id string) (herdr.ArchivedChat, bool) {
	s := &a.hds.arch
	if s.store == st {
		for _, ch := range s.list {
			if ch.ID == id {
				return ch, true
			}
		}
	}
	if s.prev.hasChat && s.prev.chat.ID == id {
		return s.prev.chat, true
	}
	return herdr.ArchivedChat{ID: id}, false
}

func (a *App) hdsArchivePreviewSync(sel hdsSel, archiveID string) *hdsArchPreview {
	s := &a.hds.arch
	p := &s.prev
	key := sel.Host.ID + "\x00" + archiveID
	if p.key != key || p.store != sel.Store {
		if p.ps != nil {
			p.ps.stopEffects()
		}
		ch, ok := a.hdsArchiveLookup(sel.Store, archiveID)
		*p = hdsArchPreview{
			key:     key,
			host:    sel.Host.ID,
			id:      archiveID,
			store:   sel.Store,
			chat:    ch,
			hasChat: ok,
			seq:     p.seq + 1,
			phase:   "loading",
			ps: &hdcPaneSt{
				key:       "arch:" + sel.Host.ID + ":" + archiveID,
				readOnly:  true,
				archiveID: archiveID,
				known:     map[string]bool{},
				arrivedAt: map[string]time.Time{},
				open:      map[string]bool{},
				effects:   map[string]*hdcEffect{},
				modeFade:  1,
			},
		}
		if !ok && s.store == sel.Store && !s.loaded && !s.loading {
			a.hdsArchiveLoad()
		} else if !ok && s.store != sel.Store {
			s.store, s.host = sel.Store, sel.Host.ID
			s.list, s.loaded, s.err = nil, false, ""
			a.hdsArchiveLoad()
		}
		a.hdsArchivePreviewLoad(sel.Store, archiveID)
	} else if !p.hasChat {
		if ch, ok := a.hdsArchiveLookup(sel.Store, archiveID); ok {
			p.chat, p.hasChat = ch, true
		}
	}
	cb := a.hdg().chatOf(sel.Store.Backend)
	cwd := p.chat.Cwd
	if cwd == "" && p.settings != nil {
		cwd = p.settings.Cwd
	}
	p.ps.sel = &hdcSel{
		HostID:   sel.Host.ID,
		HostName: hdsHostName(sel.Host),
		Remote:   sel.Host.Remote,
		Backend:  cb,
		Pane: herdr.ChatPane{
			WorkspaceID:    p.chat.WorkspaceID,
			WorkspaceLabel: p.chat.Workspace,
			Cwd:            cwd,
			Agent:          string(p.chat.Agent),
			SessionAgent:   string(p.chat.Agent),
			Title:          p.chat.Name(),
			AgentStatus:    "done",
		},
		Store: sel.Store,
	}
	return p
}

func (a *App) hdsArchivePreviewLoad(st *herdr.Store, archiveID string) {
	p := &a.hds.arch.prev
	if st == nil || st.Backend == nil {
		return
	}
	p.seq++
	seq := p.seq
	p.phase, p.code, p.message, p.status = "loading", "", "", 0
	p.items, p.start, p.hasOlder, p.loadingOlder, p.scrolledInit, p.initFrames = nil, 0, false, false, false, 0
	cb := a.hdg().chatOf(st.Backend)
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
		defer cancel()
		res := cb.ArchiveChat(ctx, archiveID, -1, hdsArchPreviewPageSize)
		a.update(func() {
			if p.seq != seq || p.store != st || p.id != archiveID {
				return
			}
			p.phase, p.code, p.message, p.status = res.Phase, res.Code, res.Message, res.Status
			if res.Phase == "ready" && res.Page != nil {
				p.items = res.Page.Items
				p.start = res.Page.Start
				p.hasOlder = res.Page.Start > 0
				p.settings = res.Settings
				p.home = res.Home
			}
		})
	}()
}

func (a *App) hdsArchivePreviewOlder(st *herdr.Store) {
	p := &a.hds.arch.prev
	if st == nil || st.Backend == nil || p.loadingOlder || !p.hasOlder || p.start <= 0 {
		return
	}
	seq, id, before := p.seq, p.id, p.start
	p.loadingOlder = true
	cb := a.hdg().chatOf(st.Backend)
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
		defer cancel()
		res := cb.ArchiveChat(ctx, id, before, hdsArchPreviewPageSize)
		a.update(func() {
			if p.seq != seq || p.store != st || p.id != id {
				return
			}
			p.loadingOlder = false
			if res.Phase != "ready" || res.Page == nil {
				if p.ps != nil {
					p.ps.anchor = nil
				}
				return
			}
			seen := make(map[string]bool, len(p.items))
			for _, it := range p.items {
				seen[it.ID] = true
			}
			fresh := make([]herdr.ChatItem, 0, len(res.Page.Items)+len(p.items))
			for _, it := range res.Page.Items {
				if !seen[it.ID] {
					seen[it.ID] = true
					fresh = append(fresh, it)
				}
			}
			p.start = res.Page.Start
			p.hasOlder = res.Page.Start > 0
			p.items = append(fresh, p.items...)
		})
	}()
}

func (a *App) hdsArchivePreview(c *ui.Context, p *theme.Palette, sel hdsSel, archiveID string) {
	a.hdcLeave() // stop live chat socket while reading an archived chat
	pv := a.hdsArchivePreviewSync(sel, archiveID)
	ps := pv.ps
	a.hdsArchiveFindHit(pv)

	ui.Column(c.Key("hdc-arch-root-" + archiveID)).Grow(1).FillWidth().FillHeight().MinHeight(0).MinWidth(0).Children(func() {
		a.hdsArchivePreviewHeader(c, p, sel, pv)
		if pv.reopenErr != "" {
			ui.Row(c.Key("arch-reopen-err")).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(8).
				Padding(6.5, 22).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.5)).Background(p.Muted.Alpha(.35)).Children(func() {
				ui.Text(c, pv.reopenErr).FontSize(12).TextColor(p.Destructive).Grow(1).MinWidth(0).TextAlign(ui.Start)
				if (ghostIcon{w: 22, radius: radiusMd, icon: 11.375, fg: p.MutedForeground, hoverBg: rowHover(p)}).
					build(c.Key("dismiss"), p, luX, i18n.T("common.close", "Close")).Clicked() {
					pv.reopenErr = ""
				}
			})
		}
		a.hdsArchivePreviewBody(c, p, sel, pv, ps)
	})
}

func hdsArchivePreviewSubtitle(ch herdr.ArchivedChat) string {
	var parts []string
	if ch.Workspace != "" {
		parts = append(parts, ch.Workspace)
	}
	if ch.Agent != "" {
		parts = append(parts, herdr.ChatPane{Agent: string(ch.Agent)}.AgentName())
	}
	if !ch.ArchivedAt.IsZero() {
		parts = append(parts, hdsShortTime(ch.ArchivedAt.UnixMilli(), time.Now().UnixMilli()))
	}
	if cwd := herdr.ChatShortCwd(ch.Cwd); cwd != "" {
		parts = append(parts, cwd)
	}
	return strings.Join(parts, " · ")
}

func (a *App) hdsArchivePreviewHeader(c *ui.Context, p *theme.Palette, sel hdsSel, pv *hdsArchPreview) {
	ch := pv.chat
	ps := pv.ps
	busy := a.hds.arch.busy[ch.ID]

	head := ui.Row(c.Key("hdc-arch-head")).Height(39).Shrink(0).AlignItems(ui.Center).Gap(8.125).
		PaddingStart(16).PaddingEnd(18).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.5))
	if a.cv.barStart > 0 && sbNavInCluster() {
		head.Margin(-topBarH+chromeMid-39/2, 0, 0, 0).PaddingStart(max(a.cv.barStart, 16)).PaddingEnd(a.hdcHeadEnd(p.Dark)).DragWindow()
	}
	head.Children(func() {
		backBtn := ghostIcon{w: 24, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: rowHover(p)}.
			build(c.Key("back-list"), p, cviArrowLeft, i18n.T("herdr.archive.backToList", "Past chats"))
		if backBtn.Clicked() {
			a.hdsOpenArchive(sel)
		}

		title := ch.Name()
		if title == "" {
			title = i18n.T("herdr.archive.title", "Past chats")
		}
		titleRow := z6Title(c, p, ui.Row(c.Key("title")).MinWidth(0).Shrink(1).AlignItems(ui.Center).Gap(6.5), hdsArchivePreviewSubtitle(ch))
		titleRow.Children(func() {
			if ch.Workspace != "" {
				id := ""
				snap := sel.State.Snapshot
				for i := range snap.Workspaces {
					if hdsArchIn(ch, &snap.Workspaces[i], &snap) {
						id = snap.Workspaces[i].ID
						break
					}
				}
				a.hdcHeaderSpace(c, p, sel, id, ch.Workspace)
			}
			hdcHeaderAgentMark(c, p, herdr.ChatPane{Agent: string(ch.Agent), SessionAgent: string(ch.Agent)})
			ui.Text(c, title).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})

		// Quiet monochrome badge marking read-only archived preview.
		ui.Row(c.Key("ro-badge")).Shrink(0).AlignItems(ui.Center).Height(20).Padding(0, 7).Radius(999).
			Background(p.Muted.Alpha(.7)).Border(1, p.Border.Alpha(.7)).Children(func() {
			ui.Text(c, i18n.T("herdr.archive.readOnlyBadge", "Archived · Read-only")).
				FontSize(11).LineHeight(1).TextColor(p.MutedForeground).NoWrap()
		})

		ui.Spacer(c.Key("spacer")).Grow(1)

		findOpen := a.find.open && a.find.thread == hdcFindKey(ps)
		searchFg := p.MutedForeground
		if findOpen {
			searchFg = p.Foreground
		}
		searchBtn := ghostIcon{w: 24, radius: radiusMd, icon: 13, fg: searchFg, hoverFg: p.Foreground, hoverBg: rowHover(p)}.
			build(c.Key("find"), p, luSearch, i18n.T("herdr.chat.find", "Find in chat"))
		if findOpen {
			searchBtn.Background(rowHover(p))
		}
		if searchBtn.Clicked() {
			if findOpen {
				a.findClose()
			} else {
				a.find.thread = hdcFindKey(ps)
				a.findOpen()
			}
		}

		canReopen := !pv.hasChat || herdr.Archivable(ch.Agent)
		if canReopen && pv.code != "not_found" {
			reopenBtn := mgBtn(c.Key("reopen"), p, btnOpt{
				V:        btnOutline,
				Sm:       true,
				Icon:     artGIArchiveRestore,
				Label:    i18n.T("herdr.archive.reopen", "Reopen"),
				Spin:     busy,
				Disabled: busy,
			})
			if reopenBtn.Clicked() && !busy {
				a.hdsArchiveReopenOn(sel.Store, sel.Host.ID, ch, true)
			}
		}

		closeBtn := ghostIcon{w: 24, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground, hoverBg: rowHover(p)}.
			build(c.Key("close"), p, luX, i18n.T("common.close", "Close"))
		if closeBtn.Clicked() {
			a.hdsArchiveClosePreview(sel.Host.ID)
		}
	})
}

func (a *App) hdsArchivePreviewBody(c *ui.Context, p *theme.Palette, sel hdsSel, pv *hdsArchPreview, ps *hdcPaneSt) {
	items := pv.items
	ps.citeItems = items
	groups := hdcStepGroups(items)
	spans := hdcStepsSpans(items, 0, len(items))

	sc := &ps.scroll
	ps.atBottom = sc.MaxY-sc.Y <= hdcBottomSlack || pv.seek > 0 // read from its end, whatever has loaded
	first := ""
	if len(items) > 0 {
		first = items[0].ID
	}
	if an := ps.anchor; an != nil {
		switch {
		case an[1] < 0:
			sc.Y = max(0, -an[1]-1+(sc.MaxY-an[0]))
			ps.anchor = nil
		case first != ps.firstID && ps.firstID != "":
			an[1] = -an[1] - 1
		case !pv.loadingOlder:
			ps.anchor = nil
			if pv.hasOlder {
				ps.olderRetryAt = time.Now().Add(3 * time.Second)
			}
		}
	}
	ps.firstID = first

	// Scroll to the end once when the latest page finishes laying out, so
	// recent conclusions are immediately visible, then leave scroll free.
	if a.find.open && a.find.reveal {
		pv.scrolledInit = true
	}
	if !pv.scrolledInit && pv.seek == 0 && pv.phase == "ready" && len(items) > 0 && ps.anchor == nil {
		sc.Y = math.MaxFloat32
		if sc.MaxY > 0 || (pv.initFrames > 0 && sc.Bounds(c).H > 0) {
			pv.scrolledInit = true
		}
		pv.initFrames++
	}
	if pv.scrolledInit && !ps.atBottom && sc.Y < 200 && sc.MaxY > 0 && pv.hasOlder && !pv.loadingOlder && ps.anchor == nil {
		if wait := time.Until(ps.olderRetryAt); wait < 0 {
			ps.anchor = &[2]float32{sc.MaxY, sc.Y}
			a.hdsArchivePreviewOlder(sel.Store)
		} else {
			c.After(wait + 5*time.Millisecond) // a spinner in the window built it on every frame; it no longer does
		}
	}

	ps.imgNow = ps.imgNow[:0]
	ends := ux58Ends(items, false)
	a.hdcTurnKeys(c, ps)

	chatCol := ui.Column(c.Key("hdc-arch-chat")).Grow(1).MinHeight(0).FillWidth().Padding(0, 0, 9.75, 9.75)
	ps.chatH = chatCol.LayoutBounds().H
	rowsL, rowsR, _, _ := a.hdcColumn(chatCol.LayoutBounds().W)
	chatCol.Children(func() {
		wrap := ui.Box(c.Key("hdc-arch-wrap")).Grow(1).MinHeight(0).FillWidth()
		wrap.Children(func() {
			ui.Scroll(c.Key("hdc-arch-scroll")).TrackScroll(sc).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() {
				rows := ui.Column(c.Key("hdc-arch-rows")).FillWidth().Gap(chatBlock).
					Padding(19.5+a.hdcFindRoom(ps), rowsR, 32, rowsL).LineHeight(1.4)
				ps.turnIDs = ps.turnIDs[:0]
				if ps.turnY == nil {
					ps.turnY = map[string]float32{}
				}
				rows.Children(func() {
					if pv.hasOlder {
						b := ui.ButtonBase(c.Key("hdc-arch-older")).Height(22.75).AlignSelf(ui.Center).AlignItems(ui.Center).
							Label(i18n.T("herdr.chat.loadEarlier", "Load earlier messages"))
						b.Children(func() {
							if pv.loadingOlder {
								hdcSpin(c, 11.375, p.MutedForeground)
							} else {
								fg := p.MutedForeground
								if b.Hovered() {
									fg = p.Foreground
								}
								ui.Text(c, i18n.T("herdr.chat.loadEarlier", "Load earlier messages")).FontSize(12).TextColor(fg)
							}
						})
						if b.Clicked() && ps.anchor == nil && !pv.loadingOlder {
							ps.olderRetryAt = time.Time{}
							ps.anchor = &[2]float32{sc.MaxY, sc.Y}
							a.hdsArchivePreviewOlder(sel.Store)
						}
					}

					switch pv.phase {
					case "loading":
						ui.Row(c.Key("loading")).FillWidth().Justify(ui.Center).Padding(52, 0, 0, 0).Children(func() {
							hdcSpin(c, 16.25, p.MutedForeground)
						})
					case "unavailable", "outdated":
						msg := hdsArchivePreviewUnavailMsg(pv.phase, pv.code)
						ui.Column(c.Key("unavail")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(52, 0, 0, 0).Children(func() {
							ui.Icon(c, hdcs3MessageSquareDashed).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(.7))
							ui.Text(c, msg).FontSize(13).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxWidth(360)
						})
					case "failed":
						msg := pv.message
						if msg == "" && pv.status != 0 {
							msg = i18n.T("herdr.errors.http", "The computer answered with HTTP {{status}}.", "status", strconv.Itoa(pv.status))
						}
						ui.Column(c.Key("failed")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(52, 0, 0, 0).Children(func() {
							ui.Icon(c, hdciCircleAlert).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(.7))
							ui.Text(c, i18n.T("herdr.archive.previewFailed", "Couldn't load chat history")).FontSize(13).FontWeight(500).TextColor(p.Foreground)
							if msg != "" {
								ui.Text(c, msg).FontSize(12).TextColor(p.MutedForeground).TextAlign(ui.Center).MaxWidth(360)
							}
							if mgBtn(c.Key("retry"), p, btnOpt{V: btnOutline, Sm: true, Label: i18n.T("common.retry", "Retry")}).Margin(4, 0, 0, 0).Clicked() {
								a.hdsArchivePreviewLoad(sel.Store, pv.id)
							}
						})
					case "ready":
						if len(groups) == 0 {
							ui.Column(c.Key("empty")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(52, 0, 0, 0).Children(func() {
								ui.Icon(c, hdcs3MessageSquareDashed).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(.7))
								ui.Text(c, i18n.T("herdr.archive.previewEmpty", "No messages in this conversation")).FontSize(13).TextColor(p.MutedForeground).TextAlign(ui.Center)
							})
						}
						turnHov := false // ux58TurnHover: the turn being built is under the pointer
						for _, g := range groups {
							id := g[0].ID
							row := ui.Column(c.Key("g:" + id)).FillWidth()
							if g[0].Kind == herdr.KindUser && !g[0].Queued {
								ps.turnIDs = append(ps.turnIDs, id)
								ps.turnY[id] = row.Bounds().Y
							}
							row.Children(func() {
								// ux58_hdc_turn_footer.go: a turn is one message, its footer showing over any part of it.
								zone := ux58HoverZone(c).Gap(12)
								hov := ux58TurnHover(g, zone.Hovered(), &turnHov)
								zone.Children(func() {
									if hdcIsStepsGroup(g) {
										a.hdcStepsGroup(c.Key("steps"), p, ps, g, false, spans[g[0].ID])
									} else {
										a.hdcItemView(c.Key("item"), p, ps, &g[0], nil)
									}
									if e, ok := ends[id]; ok {
										a.ux58Footer(c, p, ps, id, e, hov, nil, func() { a.hdcChangedStat(c, p, ps, id, e.files) })
										a.hdcChangedCard(c, p, ps, id, e.files)
									}
								})
							})
						}
					}
				})
			})
			a.hdcToBottom(c, p, ps, false)
			a.hdcFindBar(c, p, ps, items)
			a.hdsArchiveSeek(sel.Store, pv)
		})
	})

	ps.imgList = append(ps.imgList[:0], ps.imgNow...)
	a.hdcSubagentDialog(c, p, nil, ps)
}

func hdsArchivePreviewUnavailMsg(phase, code string) string {
	if phase == "outdated" {
		return i18n.T("herdr.archive.previewOutdated", "Update Alma on that computer to preview past chats.")
	}
	if code == "not_found" {
		return i18n.T("herdr.archive.previewNotFound", "This archived chat is no longer in the list.")
	}
	return i18n.T("herdr.archive.previewUnavailable", "This chat's transcript is no longer on disk.")
}

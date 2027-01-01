package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// WorkspaceSelectorAction (src/components/WorkspaceSelectorAction.tsx):
// the composer's project chip and its hover card: the projects, No
// project, Select Directory, Remote Folder, the per-chat worktree switch
// and Artifacts mode. Once the thread has messages the chip is locked.

type (
	cmpWsFgKey   struct{}
	cmpWsSpinKey struct{}
)

var (
	cmpAmber500 = ui.RGBA(200, 169, 134, 1)
	cmpAmber600 = ui.RGBA(176, 139, 112, 1)
	cmpAmber400 = ui.RGBA(211, 191, 149, 1)
)

// cmpWsState is the selector's data, shared by every composer.
type cmpWsState struct {
	list        []api.CmpWorkspace
	byID        map[string]*api.CmpWorkspace // getWorkspace results, for ids off the list
	fetching    map[string]bool
	loading     bool // a list load is on its way
	at          time.Time
	hostNames   map[string]string
	hostState   map[string]string // "connected", "error", "unknown"
	hostErr     map[string]string
	refreshing  bool
	reconnect   bool
	picking     bool // Select Directory is open
	q           string
	p           cmpHover
	in          bool
	wasOpen     bool    // the card was open last frame
	focusReq    bool    // ⌘⇧X opened the card: its search takes the focus
	homeSet     bool    // the home composer's choice replaces general.defaultWorkspaceId
	homeID      *string // the home composer's project; nil is No project
	homeTree    *bool   // nil follows the project's autoWorktree
	homeArtifs  bool
	defaultsFor string                          // the project whose run defaults the home composer took
	trees       map[string][]api.CmpGitWorktree // a project's git worktrees (wt_pick.go)
	treesBusy   map[string]bool
	adopting    string // the worktree path being chosen
}

func (a *App) cmpWs() *cmpWsState {
	if a.cmp.ws == nil {
		a.cmp.ws = &cmpWsState{byID: map[string]*api.CmpWorkspace{}, fetching: map[string]bool{},
			hostNames: map[string]string{}, hostState: map[string]string{}, hostErr: map[string]string{}}
	}
	return a.cmp.ws
}

// cmpWsLoad is loadWorkspaces: the list, and the remote hosts' names and
// statuses when a project is remote. force skips the 2s dedupe.
func (a *App) cmpWsLoad(force bool, done func()) {
	w := a.cmpWs()
	if a.client == nil || w.loading || (!force && time.Since(w.at) < 2*time.Second) {
		if done != nil && !w.loading {
			done()
		}
		return
	}
	w.loading = true
	cl := a.client
	go func() {
		list, err := cl.CmpWorkspaces(a.ctx)
		var hosts []api.CmpRemoteHost
		if err == nil {
			for _, ws := range list {
				if ws.RemoteHostID != nil {
					hosts, _ = cl.CmpRemoteHosts(a.ctx)
					break
				}
			}
		}
		a.update(func() {
			w.loading = false
			w.at = time.Now()
			if err == nil {
				w.list = list
				for _, h := range hosts {
					w.hostNames[h.ID] = h.Name
					if h.Status != nil {
						w.hostState[h.ID], w.hostErr[h.ID] = h.Status.State, h.Status.Error
					}
				}
			}
			if done != nil {
				done()
			}
		})
	}()
}

// cmpWsFind is the workspace with id: from the list, else fetched once.
func (a *App) cmpWsFind(id string) *api.CmpWorkspace {
	w := a.cmpWs()
	for i := range w.list {
		if w.list[i].ID == id {
			return &w.list[i]
		}
	}
	if ws := w.byID[id]; ws != nil {
		return ws
	}
	if !w.fetching[id] && a.client != nil {
		w.fetching[id] = true
		cl := a.client
		go func() {
			ws, err := cl.CmpWorkspaceByID(a.ctx, id)
			a.update(func() {
				if err == nil {
					w.byID[id] = ws
				}
			})
		}()
	}
	return nil
}

// cmpWsSel is the composer's choice: the project id ("" for none), the
// per-chat worktree choice and Artifacts mode, and whether the thread
// already has messages.
type cmpWsSel struct {
	id        string
	tree      *bool
	artifacts bool
	locked    bool
}

func (a *App) cmpWsSelection(key string) cmpWsSel {
	w := a.cmpWs()
	if key == "" {
		var s cmpWsSel
		if w.homeSet {
			if w.homeID != nil {
				s.id = *w.homeID
			}
		} else if v, ok := a.settingAt("general.defaultWorkspaceId").(string); ok {
			s.id = v
		}
		s.tree, s.artifacts = w.homeTree, w.homeArtifs
		return s
	}
	var t *api.Thread
	ts := a.states[key]
	if ts != nil && ts.data != nil {
		t = &ts.data.Thread
		if len(ts.data.Messages) > 0 {
			return cmpWsSel{id: derefStr(t.WorkspaceID), artifacts: t.EnableArtifacts, locked: true}
		}
	} else {
		t = a.threadByID(key)
	}
	if t == nil {
		return cmpWsSel{}
	}
	s := cmpWsSel{id: derefStr(t.WorkspaceID), artifacts: t.EnableArtifacts}
	if len(t.Metadata) > 0 {
		var m struct {
			UseWorktree *bool `json:"useWorktree"`
		}
		if json.Unmarshal(t.Metadata, &m) == nil {
			s.tree = m.UseWorktree
		}
	}
	return s
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// cmpWsPatch applies a change on the thread (Chat.tsx's handlers), or
// on the home composer's choice (Main.tsx's state).
func (a *App) cmpWsPatch(key string, patch map[string]any) {
	w := a.cmpWs()
	if key == "" {
		if v, ok := patch["workspaceId"]; ok {
			w.homeSet = true
			w.homeID = nil
			if id, ok := v.(string); ok {
				w.homeID = &id
			}
			w.homeTree = nil // a new project starts from its own default
		}
		if v, ok := patch["enableArtifacts"].(bool); ok {
			w.homeArtifs = v
		}
		if m, ok := patch["metadata"].(map[string]any); ok {
			if v, ok := m["useWorktree"].(bool); ok {
				w.homeTree = &v
			}
		}
		return
	}
	if a.client == nil {
		return
	}
	cl := a.client
	go func() {
		u, err := cl.UpdateThread(a.ctx, key, patch)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			if u == nil {
				return
			}
			a.mergeThreadMeta(*u)
			// Thread metadata only: the message list is left alone.
			if ts := a.states[key]; ts != nil && ts.data != nil {
				ts.data.Thread = *u
			}
		})
	}()
}

// cmpWsHomeDefaults is Main.tsx's project run defaults: a project picked
// on the home composer brings its default model, reasoning effort and
// Fast mode.
func (a *App) cmpWsHomeDefaults(id string) {
	w := a.cmpWs()
	if id == "" || id == w.defaultsFor || a.client == nil {
		return
	}
	w.defaultsFor = id
	cl := a.client
	go func() {
		model, effort, fast, err := cl.CmpProjectDefaults(a.ctx, id)
		if err != nil {
			return
		}
		a.update(func() {
			if a.current != "" {
				return
			}
			if model != "" {
				a.draftModel = model
			}
			if effort != "" {
				a.cmp.effort[""] = effort
			}
			if fast {
				on := true
				a.cmp.fast[""] = &on
				delete(a.cmp.ultra, "")
			}
		})
	}()
}

// cmpWsName is workspaceDisplayName: a session workspace shows its
// directory, a name saved as a full Windows path its basename.
func cmpWsName(ws *api.CmpWorkspace) string {
	base := func(p string) string {
		parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
		if len(parts) == 0 {
			return ""
		}
		return parts[len(parts)-1]
	}
	if ws.IsSession && ws.Path != "" {
		if b := base(ws.Path); b != "" {
			return b
		}
	}
	n := ws.Name
	if (len(n) >= 3 && ((n[0] >= 'A' && n[0] <= 'Z') || (n[0] >= 'a' && n[0] <= 'z')) && n[1] == ':' && (n[2] == '\\' || n[2] == '/')) || strings.HasPrefix(n, `\\`) {
		if b := base(n); b != "" {
			return b
		}
	}
	return n
}

// cmpWsChip is what the chip names (T3Code #28459): a worktree by its
// folder, the one the thread works in ("alma-feat-x"), not the project
// it came from, with a branch glyph; the tooltip still has the project
// and the full path. Anything else by cmpWsName.
func cmpWsChip(ws *api.CmpWorkspace, icon *ui.SVG) (string, *ui.SVG, float32) {
	if ws.IsWorktree {
		if b := msgBasename(ws.Path); b != "" {
			if ws.RemoteHostID == nil { // a remote one keeps its server glyph
				icon = luGitBranch
			}
			return b, icon, 160
		}
	}
	return cmpWsName(ws), icon, 78
}

// cmpWsChipShrink lets the chip give up room in a narrow toolbar before
// the model button does: its name truncates down to the glyph, so a long
// worktree folder no longer crushes the model and the context gauge
// (Discord: WSFcloud).
func cmpWsChipShrink(b ui.Element) {
	b.MinWidth(26).Shrink(8).Clip()
}

// cmpWorkspace is the project's button, a folder until one is picked and
// then its chip, and the project card that hangs from it.
func (a *App) cmpWorkspace(c *ui.Context, p *theme.Palette, key string, disabled bool) {
	w := a.cmpWs()
	if w.at.IsZero() {
		a.cmpWsLoad(false, nil)
	}
	sel := a.cmpWsSelection(key)
	if key == "" {
		a.cmpWsHomeDefaults(sel.id)
	}
	var cur *api.CmpWorkspace
	if sel.id != "" {
		cur = a.cmpWsFind(sel.id)
	}
	isDefault := cur != nil && cur.Name == "Default"
	hostID := ""
	if cur != nil && cur.RemoteHostID != nil {
		hostID = *cur.RemoteHostID
	}
	hostDown := hostID != "" && w.hostState[hostID] == "error"
	icon := luFolder
	if hostID != "" {
		icon = cmpServer
	}

	if sel.locked && cur != nil {
		// Once the thread has messages the project is settled: it is
		// named in the + menu (cmpWsLockedRow), and the button shows
		// only to say its host is down, with Reconnect.
		if hostDown {
			a.cmpWsLocked(c, p, cur, sel, isDefault, icon, hostID, hostDown)
		}
		return
	}

	hasWs := sel.id != "" && cur != nil
	h := &w.p
	b := a.cmpWsButton(c, p, cur, icon, isDefault, hostDown, disabled || w.picking)
	_, wh := c.Size()
	ab := b.Bounds()
	const wsMinComfortH float32 = 460
	above := ab.Y - 10 - 16
	below := wh - (ab.Y + ab.H) - 10 - 16
	var maxH float32
	switch {
	case above >= wsMinComfortH:
		h.top, h.beside = true, false
		maxH = above
	case below >= wsMinComfortH:
		h.top, h.beside = false, false
		maxH = below
	default:
		// On a new chat the composer sits near the vertical middle of the window,
		// so neither strictly above nor below leaves enough room for the project
		// list alongside the header, buttons, and toggles (X: @CaptainXTop).
		h.top, h.beside = false, true
		maxH = max(wh-32, 160)
	}
	in := (b.Hovered() && !disabled) || (h.open && w.in)
	h.track(a, c, b, in, b.Clicked() && !disabled)
	if disabled {
		h.open = false
	}
	if h.open && !w.wasOpen {
		// Refresh on open, always unfiltered.
		w.q = ""
		a.cmpWsLoad(true, nil)
		if base := cmpWsTreeBase(cur); base != "" {
			a.cmpWsTreesLoad(base)
		}
	}
	w.wasOpen = h.open

	panel := a.cmpCard(c, p, b, h, 264, 10, func(panel ui.Element) {
		panel.MaxHeight(maxH)
		panel.Children(func() { a.cmpWsBody(c, p, key, sel, cur, hasWs, hostID, hostDown) })
	})
	w.in = panel.Hovered()
}

// cmpWsButton is the project in the toolbar: a folder, and beside it the name
// of a picked one (cur; nil with none).
func (a *App) cmpWsButton(c *ui.Context, p *theme.Palette, cur *api.CmpWorkspace, icon *ui.SVG, isDefault, hostDown, disabled bool) ui.Element {
	b := cmpAction(c, p, i18n.T("workspace.selectWorkspace", "Select project"), disabled)
	bare := cur == nil || isDefault && !hostDown
	fg := p.MutedForeground
	if !bare {
		fg = p.Foreground.Alpha(0.85)
	}
	if b.Hovered() && !disabled {
		fg = p.Foreground
	}
	fg = fadeColor(b, cmpWsFgKey{}, fg, hoverDuration)
	if bare {
		return b.Children(func() { ui.Icon(c, icon).Size(iconSize, iconSize).Shrink(0).TextColor(fg) })
	}
	name, chipIcon, maxW := cmpWsChip(cur, icon)
	cmpWsChipShrink(b)
	return b.Children(func() {
		ui.Icon(c, chipIcon).Size(13, 13).Shrink(0).TextColor(fg)
		if !isDefault {
			ui.Text(c, name).FontSize(11).FontWeight(500).LineHeight(1.3).MaxWidth(maxW).MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…").TextColor(fg)
		}
		if hostDown {
			ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(cmpAmber500).Shrink(0)
		}
	})
}

// cmpWsLockedRow is the + menu's project row once the thread has
// messages (composer_more.go): the project it works in, muted, with the
// locked chip's tooltip. It reports whether it drew.
func (a *App) cmpWsLockedRow(c *ui.Context, p *theme.Palette, key string) bool {
	if key == "" {
		return false
	}
	sel := a.cmpWsSelection(key)
	if !sel.locked || sel.id == "" {
		return false
	}
	cur := a.cmpWsFind(sel.id)
	if cur == nil {
		return false
	}
	w := a.cmpWs()
	hostID := ""
	icon := luFolder
	if cur.RemoteHostID != nil {
		hostID, icon = *cur.RemoteHostID, cmpServer
	}
	hostDown := hostID != "" && w.hostState[hostID] == "error"
	name, icon, _ := cmpWsChip(cur, icon)
	if cur.Name == "Default" && !cur.IsWorktree {
		name = i18n.T("workspace.defaultWorkspace", "Default project")
	}
	row := ui.Row(c.Key("cmp-more-ws")).Height(mgRowH).PaddingStart(8).PaddingEnd(8).Gap(9).AlignItems(ui.Center).
		Label(i18n.T("workspace.locked", "Project locked"))
	a.mrTooltip(c, p, row, "ws-locked-row", mrTop, 300, true, func() { mrWsLockedTip(c, p, cur, sel.artifacts, hostDown, w.hostErr[hostID]) }) // mr_tips.go
	row.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(p.MutedForeground)
		ui.Text(c, name).Grow(1).Shrink(1).MinWidth(0).FontSize(mgTextMenu).LineHeight(1.4).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
	})
	return true
}

// cmpWsLocked is the chip once the thread has messages and its remote
// host is down: dimmed, with the project in its tooltip, and Reconnect.
func (a *App) cmpWsLocked(c *ui.Context, p *theme.Palette, cur *api.CmpWorkspace, sel cmpWsSel, isDefault bool, icon *ui.SVG, hostID string, hostDown bool) {
	w := a.cmpWs()
	b := cmpAction(c, p, i18n.T("workspace.locked", "Project locked"), true)
	a.mrTooltip(c, p, b, "ws-locked", mrTop, 300, true, func() { mrWsLockedTip(c, p, cur, sel.artifacts, hostDown, w.hostErr[hostID]) }) // mr_tips.go
	fg := p.Foreground.Alpha(0.85)
	name, chipIcon, maxW := cmpWsChip(cur, icon)
	cmpWsChipShrink(b)
	b.Opacity(0.6).Children(func() {
		ui.Icon(c, chipIcon).Size(13, 13).Shrink(0).TextColor(fg)
		if !isDefault {
			ui.Text(c, name).FontSize(11).FontWeight(500).LineHeight(1.3).MaxWidth(maxW).MinWidth(0).Shrink(1).MaxLines(1).Ellipsis("…").TextColor(fg)
		}
		if hostDown {
			ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(cmpAmber500).Shrink(0)
		}
	})
	if hostDown {
		label := i18n.T("workspace.remote.reconnect", "Reconnect")
		if w.reconnect {
			label = i18n.T("workspace.remote.reconnecting", "Reconnecting…")
		}
		rb := cmpAction(c, p, label, w.reconnect)
		spin := w.reconnect
		rb.Children(func() {
			ic := ui.Icon(c, cmpRefreshCw).Size(11.375, 11.375).TextColor(cmpAmber500)
			if spin {
				ic.Spinning(cmpWsSpinKey{}, time.Second)
			}
		})
		if rb.Clicked() && !w.reconnect {
			a.cmpWsReconnect(hostID)
		}
	}
}

func (a *App) cmpWsReconnect(hostID string) {
	w := a.cmpWs()
	if a.client == nil {
		return
	}
	w.reconnect = true
	cl := a.client
	go func() {
		ok, msg, err := cl.CmpTestRemoteHost(a.ctx, hostID)
		a.update(func() {
			w.reconnect = false
			if err != nil {
				return
			}
			if ok {
				w.hostState[hostID], w.hostErr[hostID] = "connected", ""
			} else {
				w.hostState[hostID], w.hostErr[hostID] = "error", msg
			}
		})
	}()
}

func (a *App) cmpWsBody(c *ui.Context, p *theme.Palette, key string, sel cmpWsSel, cur *api.CmpWorkspace, hasWs bool, hostID string, hostDown bool) {
	w := a.cmpWs()
	q := strings.ToLower(strings.TrimSpace(w.q))
	shown := ux26WsFilter(a.ux26WsOrdered(w.list), q) // ux26_wsorder.go, ux26_rank.go
	treeBase := cmpWsTreeBase(cur)
	choose := func(id *string) {
		var v any
		if id != nil {
			v = *id
		}
		a.cmpWsPatch(key, map[string]any{"workspaceId": v})
		w.p.open = false
		w.p.gen++
	}

	// header: title + refresh, info, search
	ui.Column(c).Shrink(0).Padding(9.75, 13).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("workspace.title", "Projects")).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground)
			rl := i18n.T("workspace.refresh", "Refresh")
			rb := ui.ButtonBase(c).Size(22.75, 22.75).Radius(radiusXl).Justify(ui.Center).AlignItems(ui.Center).Label(rl).Disabled(w.refreshing)
			if rb.Hovered() && !w.refreshing {
				rb.Background(rowHover(p))
			}
			spin := w.refreshing
			rb.Transition(colorFade(hoverDuration)).Children(func() {
				ic := ui.Icon(c, cmpRefreshCw).Size(13, 13).TextColor(p.Foreground)
				if spin {
					ic.Spinning(cmpWsSpinKey{}, time.Second)
				}
			})
			if rb.Clicked() && !w.refreshing {
				w.refreshing = true
				a.cmpWsLoad(true, func() { w.refreshing = false })
			}
		})
		ui.Text(c, i18n.T("workspace.info", "All tool operations will use this directory as working directory")).
			FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground).Margin(3.25, 0, 0, 0)
		ui.Box(c).Margin(6.5, 0, 0, 0).Children(func() {
			in := ui.TextInputBase(c, &w.q).TextColor(p.Foreground).
				Placeholder(i18n.T("workspace.searchProjects", "Search projects…")).
				Label(i18n.T("workspace.searchProjects", "Search projects…")). // p1: the placeholder is its accessible name (as the DOM input's)
				Height(29.25).Padding(0, 9.75, 0, 26).Radius(radiusMd).Border(1, p.Input).Background(ui.Transparent).
				FontSize(textSm).LineHeight(lhSm)
			if p.Dark {
				in.Background(p.Input.Alpha(0.3))
			}
			if in.Focused() {
				in.InsetShadow(0, 0, 0, 3, p.Ring.Alpha(0.5)).Border(1, p.Ring)
			}
			if w.focusReq {
				in.Focus()
				w.focusReq = false
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				if (k.Key != ui.KeyEscape || k.Mods != 0) && !a.palTextKey(k, "workspacePicker") {
					return false
				}
				w.p.open = false
				w.p.gen++
				a.update(func() {})
				return true
			})
			if in.Submitted() && len(shown) > 0 {
				id := shown[0].ID
				choose(&id)
			}
			ui.Icon(c, luSearch).Size(11.375, 11.375).TextColor(p.MutedForeground).
				Absolute().Left(8.125).Top((29.25 - 11.375) / 2)
		})
	})

	if hostDown {
		ui.Row(c).Shrink(0).Gap(6.5).AlignItems(ui.Center).Padding(6.5, 13).
			BorderWidth(0, 0, 1, 0).BorderColor(cmpAmber500.Alpha(0.2)).Background(cmpAmber500.Alpha(0.05)).Children(func() {
			ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(cmpAmber500).Shrink(0)
			fg := cmpAmber600
			if p.Dark {
				fg = cmpAmber400
			}
			ui.Text(c, i18n.T("workspace.remote.disconnected", "Remote host disconnected")).FontSize(textXs).LineHeight(lhXs).
				TextColor(fg).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).Tooltip(w.hostErr[hostID])
			label := i18n.T("workspace.remote.reconnect", "Reconnect")
			if w.reconnect {
				label = i18n.T("workspace.remote.reconnecting", "Reconnecting…")
			}
			rb := ui.ButtonBase(c).Height(19.5).Padding(0, 6.5).Radius(radiusMd).Gap(3.25).AlignItems(ui.Center).Label(label).Disabled(w.reconnect)
			if rb.Hovered() && !w.reconnect {
				rb.Background(rowHover(p))
				fg = cmpAmber500
			}
			spin := w.reconnect
			rb.Children(func() {
				ic := ui.Icon(c, cmpRefreshCw).Size(9.75, 9.75).TextColor(fg)
				if spin {
					ic.Spinning(cmpWsSpinKey{}, time.Second)
				}
				ui.Text(c, label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(fg)
			})
			if rb.Clicked() && !w.reconnect {
				a.cmpWsReconnect(hostID)
			}
		})
	}

	entering := w.p.pres.entering
	ui.Scroll(c.Key("ws-list")).Grow(1).Shrink(1).MinHeight(0).MaxHeight(280).Padding(9.75, 9.75, 3.25, 9.75).Children(func() {
		ui.Column(c).Gap(3.25).Children(func() {
			if q == "" {
				a.cmpWsRow(c.Key("ws-none"), p, cmpFolderX, i18n.T("workspace.noWorkspace", "No project"), "",
					i18n.T("workspace.noWorkspaceDescription", "Tools will use a temporary directory"), sel.id == "", false, func() { choose(nil) })
			} else if len(shown) == 0 {
				ui.Text(c, i18n.T("workspace.searchNoResults", "No matching projects")).FontSize(textXs).LineHeight(lhXs).
					TextColor(p.MutedForeground).TextAlign(ui.Center).Padding(9.75, 6.5)
			}
			for i := range shown {
				ws := &shown[i]
				ic := cmpFolderOpen
				desc := ws.Path
				if ws.RemoteHostID != nil {
					ic = cmpServer
					hn := w.hostNames[*ws.RemoteHostID]
					if hn == "" {
						hn = "remote"
					}
					desc = hn + ":" + ws.Path
				}
				tag := ""
				if ws.IsTemporary {
					tag = "(" + i18n.T("workspace.temporary", "Temp") + ")"
				}
				id := ws.ID
				selected := id == sel.id
				// A local project's existing worktrees (wt_pick.go) are read
				// as its row is hovered; picking one that has any keeps the
				// card open, so they show under it (X: @LeptonBit).
				local := ws.RemoteHostID == nil && !ws.IsTemporary && !ws.IsWorktree && !ws.IsSession
				row := a.cmpWsRow(c.Key("ws-"+id), p, ic, cmpWsName(ws), tag, desc, selected, true, func() {
					if local && q == "" && cmpWsHasTrees(w.trees[id]) {
						a.cmpWsPatch(key, map[string]any{"workspaceId": id})
						return
					}
					choose(&id)
				})
				if local && row.Hovered() {
					if _, ok := w.trees[id]; !ok {
						a.cmpWsTreesLoad(id)
					}
				}
				if selected && entering {
					row.ScrollIntoView()
				}
				if id == treeBase && q == "" {
					a.cmpWsTreeRows(c, p, key, treeBase, cur, entering) // wt_pick.go
				}
			}
		})
	})

	// footer: Select Directory..., Remote Folder...
	ui.Column(c).Shrink(0).Gap(4.875).Padding(9.75).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		if cmpWsFooterButton(c.Key("ws-dir"), p, cmpPlus, i18n.T("workspace.selectDirectory", "Select directory…"), w.picking).Clicked() && !w.picking {
			a.cmpWsPickDirectory(key)
		}
		if cmpWsFooterButton(c.Key("ws-remote"), p, cmpServer, i18n.T("workspace.remote.selectRemoteFolder", "Remote folder…"), w.picking).Clicked() && !w.picking {
			// RemoteFolderPicker: the SSH host browser dialog (tk_remote.go).
			w.p.open = false
			w.p.gen++
			a.tkOpenRemotePicker(key)
		}
	})

	treeOn := hasWs && (sel.tree != nil && *sel.tree || sel.tree == nil && cur != nil && (cur.AutoWorktree || a.wsAutoWorktreeAll()))
	if !(cur != nil && cur.IsWorktree) && !sel.artifacts {
		desc := i18n.T("workspace.worktree.needsProject", "Select a project to use a worktree")
		if hasWs {
			desc = i18n.T("workspace.worktree.description", "Run this chat in its own git worktree")
		}
		if cmpWsToggleRow(c.Key("ws-tree"), p, luGitBranch, i18n.T("workspace.worktree.title", "Worktree"), desc, treeOn, !hasWs) {
			a.cmpWsPatch(key, map[string]any{"metadata": map[string]any{"useWorktree": !treeOn}})
		}
	}
	if !hasWs || sel.artifacts {
		if cmpWsToggleRow(c.Key("ws-art"), p, luBlocks, i18n.T("workspace.artifacts.title", "Artifacts mode"),
			i18n.T("workspace.artifacts.description", ""), sel.artifacts, false) {
			a.cmpWsPatch(key, map[string]any{"enableArtifacts": !sel.artifacts})
		}
	}
}

// cmpWsRow is one project in the list: px-2 py-1.5 rounded-md, muted/60
// when selected, muted/50 on hover, with the check on the selected one.
func (a *App) cmpWsRow(c *ui.Context, p *theme.Palette, icon *ui.SVG, name, tag, desc string, selected, keyed bool, fn func()) ui.Element {
	row := ui.ButtonBase(c).Gap(6.5).Padding(4.875, 6.5).Radius(radiusMd).AlignItems(ui.Center).Label(name)
	switch {
	case row.Hovered():
		row.Background(rowHover(p))
	case selected:
		row.Background(p.Muted.Alpha(0.6))
	}
	ic, fg, fw := p.MutedForeground, p.Foreground, 400
	if selected {
		ic, fg, fw = p.Primary, p.Primary, 500
	}
	row.Transition(colorFade(hoverDuration)).Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(ic).Shrink(0)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).AlignItems(ui.Baseline).Children(func() {
				ui.Text(c, name).FontSize(textSm).FontWeight(fw).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").Shrink(1)
				if tag != "" {
					ui.Text(c, tag).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, 0, 3.25).Shrink(0)
				}
			})
			ui.Text(c, desc).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
		})
		if selected {
			ui.Icon(c, luCheck).Size(13, 13).TextColor(p.Primary).Shrink(0)
		}
	})
	if row.Clicked() {
		fn()
	}
	return row
}

// cmpWsFooterButton is the picker's full-width small secondary button
// (mgBtn), its icon and label at the start.
func cmpWsFooterButton(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: btnOutline, Sm: true, Icon: icon, Label: label, Disabled: disabled}).FillWidth().Justify(ui.Start)
}

// cmpWsToggleRow is the worktree / Artifacts row: border-t px-4 py-3, an
// icon, a title and description, and the switch. It reports a toggle.
func cmpWsToggleRow(c *ui.Context, p *theme.Palette, icon *ui.SVG, title, desc string, on, disabled bool) bool {
	toggled := false
	ui.Row(c).Shrink(0).Padding(9.75, 13).Justify(ui.SpaceBetween).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Shrink(1).Children(func() {
			ic, fg := p.MutedForeground, p.Foreground
			if on {
				ic, fg = p.Primary, p.Primary
			}
			// size-4 without shrink-0: a wrapped description squeezes it.
			ui.Icon(c, icon).Size(13, 13).TextColor(ic).Shrink(1).MinWidth(0)
			ui.Column(c).Shrink(1).Children(func() {
				ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(fg)
				if desc != "" {
					ui.Text(c, desc).FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground)
				}
			})
		})
		toggled = cmpWsSwitch(c, p, title, on, disabled)
	})
	return toggled
}

// cmpWsPickDirectory is handleSelectDirectory: the native folder picker,
// then create (or find) the project and choose it.
func (a *App) cmpWsPickDirectory(key string) {
	w := a.cmpWs()
	if a.client == nil {
		return
	}
	w.picking = true
	cl := a.client
	a.rcPickDir(func(dir string) { // rc_browse.go: the chat's computer's folders
		name := rcBase(dir)
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = dir
		}
		ws, err := cl.CmpCreateWorkspace(a.ctx, dir, name)
		if err != nil && strings.Contains(err.Error(), "already exists") {
			if list, err2 := cl.CmpWorkspaces(a.ctx); err2 == nil {
				for i := range list {
					if list[i].Path == dir {
						ws, err = &list[i], nil
						break
					}
				}
			}
		}
		a.update(func() {
			w.picking = false
			if err != nil {
				a.showError(err.Error())
				return
			}
			if ws == nil {
				return
			}
			id := ws.ID
			w.byID[id] = ws
			a.cmpWsPatch(key, map[string]any{"workspaceId": id})
			w.p.open = false
			w.p.gen++
			a.cmpWsLoad(true, nil)
		})
	}, func() { w.picking = false })
}

// cmpWsCreateFields is what Main.tsx's submit carries onto the new
// thread: enableArtifacts and workspaceId on create, the worktree choice
// on the follow-up update.
func (a *App) cmpWsCreateFields(body, patch map[string]any) {
	sel := a.cmpWsSelection("")
	body["enableArtifacts"] = sel.artifacts
	if sel.id != "" {
		body["workspaceId"] = sel.id
		patch["workspaceId"] = sel.id
	}
	if sel.tree != nil {
		patch["metadata"] = map[string]any{"useWorktree": *sel.tree}
	}
}

// cmpWsHomeReset starts the home composer's choice over once its chat
// exists.
func (a *App) cmpWsHomeReset() {
	w := a.cmpWs()
	w.homeSet, w.homeID, w.homeTree, w.homeArtifs, w.defaultsFor = false, nil, nil, false, ""
}

// cmpWsSwitch is the switch, disabled at Disabled's half alpha.
func cmpWsSwitch(c *ui.Context, p *theme.Palette, label string, on, disabled bool) bool {
	return cmpSwitch(c, p, label, on, disabled)
}

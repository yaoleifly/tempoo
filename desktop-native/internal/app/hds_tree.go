package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Tree workspace style (Discord: 许浩然): the list itself is the filter.
// Conversations stand under the folders they are really in on disk, beside
// the folders next to them (herdr/folder_tree.go). A folder opens and
// closes, a conversation opens; the way it was left is kept.

const (
	hdsTreeFoldPref = "alma.herdr.treeFolded"
	hdsTreeFoldMax  = 400 // folders remembered as closed, the oldest go
)

// hdsTreeIn is how far in what a folder holds stands: under a header's icon,
// as every group's rows (sidebar_head.go).
func hdsTreeIn() float32 { return w3Num(sbNavSubInset, 14) }

// hdsTreeState is the tree as last worked out, and which folders are closed.
type hdsTreeState struct {
	rows   []herdr.TreeRow
	spaces []herdr.TreeSpace
	byName bool
	top    *herdr.TreeFolder

	folded []string // host + "\x00" + the folder's key
	loaded bool
	active string // the open conversation last frame, to show it when it changes
}

// hdsTreeOn is whether the list is a tree of folders.
func (a *App) hdsTreeOn() bool { return a.hds.wsStyle == hdsWsTree }

func (t *hdsTreeState) closed(key string) bool {
	if !t.loaded {
		t.loaded = true
		artPrefGet(hdsTreeFoldPref, &t.folded)
	}
	return slices.Contains(t.folded, key)
}

func (t *hdsTreeState) set(key string, closed bool) {
	if t.closed(key) == closed {
		return
	}
	if closed {
		t.folded = append(t.folded, key)
		if n := len(t.folded) - hdsTreeFoldMax; n > 0 {
			t.folded = slices.Delete(t.folded, 0, n)
		}
	} else {
		t.folded = slices.DeleteFunc(t.folded, func(k string) bool { return k == key })
	}
	artPrefSet(hdsTreeFoldPref, t.folded)
}

// tree is the folder tree of what the list holds, worked out again only
// when a conversation, its folder or a workspace is another.
func (t *hdsTreeState) tree(rows []herdr.TreeRow, spaces []herdr.TreeSpace, byName bool) *herdr.TreeFolder {
	if t.top == nil || t.byName != byName || !slices.Equal(t.rows, rows) || !slices.Equal(t.spaces, spaces) {
		t.rows, t.spaces, t.byName = rows, spaces, byName
		t.top = herdr.FolderTree(rows, spaces, byName)
	}
	return t.top
}

// hdsTree is the list as folders.
func (a *App) hdsTree(c *ui.Context, p *theme.Palette, sel hdsSel, shown []herdr.Conversation, activeTab string, now int64) {
	s := &a.hds
	snap := sel.State.Snapshot
	units := hdsUnits(shown)
	byID := make(map[string]*hdsUnit, len(units))
	open := "" // the open conversation's row
	// The rows in their workspaces' order, so the sort chosen for those
	// orders the folders too.
	rows := make([]herdr.TreeRow, 0, len(units))
	spaces := make([]herdr.TreeSpace, 0, len(snap.Workspaces))
	placed := make([]bool, len(units))
	add := func(i int, ws *herdr.Workspace) string {
		u := &units[i]
		placed[i] = true
		id, dir, machine := u.Lead.RowID(), u.Lead.Pane.Cwd, ""
		if ws != nil {
			machine = ws.Machine
			if dir == "" {
				dir = ws.Folder
			}
		}
		byID[id] = u
		if hdsUnitHas(u, activeTab) {
			open = id
		}
		rows = append(rows, herdr.TreeRow{ID: id, Dir: dir, Machine: machine})
		return dir
	}
	for _, ws := range a.hdsSortedSpaces(sel) {
		dir := ws.Folder
		for i := range units {
			if !placed[i] && ws.Has(units[i].Lead.Tab.WorkspaceID) {
				if d := add(i, &ws); dir == "" {
					dir = d // an older server names no folder
				}
			}
		}
		spaces = append(spaces, herdr.TreeSpace{ID: ws.ID, Dir: dir, Machine: ws.Machine, Empty: !s.unreadOnly && len(snap.SpaceTabs(ws)) == 0})
	}
	for i := range units {
		if !placed[i] {
			add(i, nil)
		}
	}
	host := ""
	if sel.Host != nil {
		host = sel.Host.ID
	}
	top := s.tree.tree(rows, spaces, s.spaceSort == hdsSortName)
	// A conversation opened from elsewhere is shown: its folders open.
	if now := host + "\x00" + open; open != "" && now != s.tree.active {
		if s.tree.active != "" {
			for _, k := range top.Around(open) {
				s.tree.set(host+"\x00"+k, false)
			}
		}
		s.tree.active = now
	}
	v := hdsTreeView{a: a, c: c, p: p, sel: sel, units: byID, host: host, active: activeTab, now: now}
	ui.Column(c.Key("hds-tree")).Shrink(0).Padding(w3Num(10, 8), 0, 0, 0).Children(func() { v.inside(top) })
}

type hdsTreeView struct {
	a      *App
	c      *ui.Context
	p      *theme.Palette
	sel    hdsSel
	units  map[string]*hdsUnit
	host   string
	active string
	now    int64
	depth  int // folders around what is drawn
}

// inside is what is in f: its folders, then the conversations right in it.
func (v *hdsTreeView) inside(f *herdr.TreeFolder) {
	for _, k := range f.Folders {
		v.folder(k)
	}
	if len(f.Rows) == 0 {
		return
	}
	a, c := v.a, v.c
	if groups := a.hdsTabGroups(v.host); len(groups) > 0 {
		units, grouped := make([]hdsUnit, 0, len(f.Rows)), false
		for _, id := range f.Rows {
			u := v.units[id]
			_, in := groups[u.Lead.Tab.ID]
			units, grouped = append(units, *u), grouped || in
		}
		if grouped {
			ui.Column(c.Key("rows")).Shrink(0).Children(func() {
				a.hdsRenderBlocks(c, v.p, v.sel, "tree:"+f.Key, units, false, v.active, v.now, false, false)
			})
			return
		}
	}
	for _, id := range f.Rows {
		u := v.units[id]
		w := ui.Column(c.Key("row:" + id)).Shrink(0).Radius(7).Transition(hdsItem())
		if a.hdsCullUnit(w, "tr", v.sel, u, v.active) { // hds_cull.go: out of sight
			continue
		}
		w.Children(func() {
			hdsUnitIn(c).Children(func() { a.hdsUnitRows(c, v.p, v.sel, *u, "", false, v.active, v.now, false) })
		})
	}
}

func (v *hdsTreeView) folder(f *herdr.TreeFolder) {
	s, c := &v.a.hds, v.c
	key := v.host + "\x00" + f.Key
	closed := s.tree.closed(key)
	ui.Column(c.Key("tf:" + f.Key)).Shrink(0).Transition(v.a.hdsGroupMotion()).Children(func() {
		if v.head(f, closed) {
			s.tree.set(key, !closed)
		}
		if hdsReveal(c, "in", !closed && f.Count+len(f.Folders) > 0, func(b ui.Element) {
			// A folder at the top leaves the air every group does; one inside
			// it none, or the ends of nested folders would add up.
			gap := float32(0)
			if v.depth == 0 && !w3On() {
				gap = sbNavSubGap
			}
			b.Padding(0, 0, gap, hdsTreeIn()).Children(func() {
				// What is in the folder hangs from its arrow.
				if w3On() {
					ui.Box(c.Key("line")).Absolute().Left(8 + 7 - .5).Top(1).Bottom(5).Width(1).Background(v.p.Foreground.Alpha(0.08)).PassThrough()
				}
				sbHeadRule(c, v.p, gap+3)
				v.depth++
				v.inside(f)
				v.depth--
			})
		}) {
			s.folding = true
		}
	})
}

// head is a folder's row. It reports a click.
func (v *hdsTreeView) head(f *herdr.TreeFolder, closed bool) bool {
	a, c, p := v.a, v.c, v.p
	empty := f.Count == 0 && len(f.Folders) == 0
	h := sbHeadRow(ui.ButtonBase(c.Key("head"))).FillWidth().Shrink(0).Label(f.Name) // sidebar_head.go
	h.Transition(colorFade(200 * time.Millisecond))
	if f.Path != "" {
		szTitleTip(c, p, h, herdr.ShortCwd(f.Path))
	}
	if f.Space != "" {
		if ws := v.sel.State.Snapshot.FindWorkspace(f.Space); ws != nil {
			a.hdsWsMenu(v.sel, h, ws)
		}
	}
	hov := h.Hovered() && a.hds.ctxMenu == nil && !empty
	if hov {
		h.Background(sbHoverFill(p))
	}
	icon := artFIFolderOpen
	switch {
	case f.Machine != "":
		icon = sbIServer
	case closed || empty:
		icon = artFIFolder
	}
	h.Children(func() {
		if empty { // nothing to open: no arrow, its icon still in the column
			ui.Box(c.Key("icon-col")).Size(sbHeadIconW(), sbHeadIconW()).Shrink(0).MarginStart(sbHeadIconX - sbHeadPad()).
				MarginEnd(sbHeadNameX() - sbHeadIconX - sbHeadIconW()).Justify(ui.Center).AlignItems(ui.Center).
				Children(func() { sbHeadIcon(c, p, icon) })
		} else {
			sbHeadLead(c, p, !closed, func() { sbHeadIcon(c, p, icon) })
		}
		sbHeadName(c, p, f.Name).Grow(1)
		if empty {
			return
		}
		if closed {
			waiting, working := v.state(f)
			ui.Row(c.Key("count")).Shrink(0).Gap(5).AlignItems(ui.Center).Transition(hdsPop(.8)).Children(func() {
				switch {
				case waiting:
					hdsStatusDot(c, p, herdr.StatusBlocked, "tree")
				case working:
					hdsWsSpin(c, p, 11)
				}
				sbHeadCount(c, p, f.Count)
			})
		}
	})
	return !empty && h.Clicked()
}

// state is whether a conversation in f, or below it, waits on you, and
// whether one works: what a closed folder says for them.
func (v *hdsTreeView) state(f *herdr.TreeFolder) (waiting, working bool) {
	for _, id := range f.Rows {
		for _, cv := range v.units[id].rows() {
			switch hdsRowStatus(cv) {
			case herdr.StatusBlocked:
				waiting = true
			case herdr.StatusWorking:
				working = true
			}
		}
	}
	for _, k := range f.Folders {
		wt, wk := v.state(k)
		waiting, working = waiting || wt, working || wk
	}
	return waiting, working
}

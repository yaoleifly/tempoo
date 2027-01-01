package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The project sidebar's status group: over the projects, the chats that
// need you (a tool approval or a question waits), the ones still running
// and the latest replies not read yet (Discord: Kayphoon, 待我处理和未读回复
// 也放在一起), so what is happening reads before what exists. Only other
// chats are listed: the open one shows its own state in the chat, and a
// send there must not shift the list. Empty, the group is not drawn.

// The group's parts, in the order they are drawn.
const (
	sbStNeeds = iota
	sbStRunning
	sbStUnread
	sbStKinds // how many
)

// sbStUnreadMax caps the unread part: it is a glance at what just came
// back, and old marks nobody goes back to must not push the projects
// down. Every unread chat keeps its dot in its project.
const sbStUnreadMax = 5

type sbStatusRow struct {
	t    api.Thread // a copy: the rows outlive a.threads while the group glides shut
	kind int
	// under is a chat drawn beneath the running one that started it; kids is
	// how many such chats a row has, hidden how many of them it folds away.
	under        bool
	kids, hidden int
	// host is the open chat, listed only to hold its chats (sbStatusNest).
	host bool
}

type sbStatusHKey struct{}

// sbHasActiveSubagent reports whether an Alma chat thread has an actively
// running background Task subagent or working/starting Lead child threads.
func (a *App) sbHasActiveSubagent(id string) bool {
	return a.msgSubHasRunning(id) || a.leadHasWorkingChildren(id)
}

// sbHasAnyActiveSubagent reports whether any Alma chat thread currently has
// an active subagent or working Lead child.
func (a *App) sbHasAnyActiveSubagent() bool {
	return a.msgSubHasAnyRunning() || a.leadHasAnyWorkingAlmaLead()
}

// sbSubagentChats are the chats sbHasActiveSubagent holds for, nil for none.
// A list asks this once: asked for each chat, every subagent run of the
// session was walked for every one of thousands of chats, in every frame.
func (a *App) sbSubagentChats() map[string]bool {
	var out map[string]bool
	add := func(id string) {
		if id == "" {
			return
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[id] = true
	}
	if s := a.msgToolsPeek(); s != nil {
		for id, on := range s.subSnap {
			if on {
				add(id)
			}
		}
		for _, r := range s.subs {
			if r.streaming {
				add(r.threadID)
			}
		}
	}
	if h := a.leadHubPeek(); h != nil {
		for ref := range h.refs {
			if id, ok := strings.CutPrefix(ref, "alma:"); ok && leadRefHasWorkingChild(h, ref) {
				add(id)
			}
		}
		for ref := range h.all {
			if id, ok := strings.CutPrefix(ref, "alma:"); ok && leadRefHasWorkingChild(h, ref) {
				add(id)
			}
		}
	}
	return out
}

// sbThreadWorking reports whether thread id is actively working — either its
// main agent is generating or a subagent/Lead child inside it is working.
func (a *App) sbThreadWorking(id string) bool {
	return a.generating[id] || a.sbHasActiveSubagent(id)
}

// sbStatusRows is the group's rows, needs-you first, then running, then
// unread, each part in the sidebar's order.
func (a *App) sbStatusRows() []sbStatusRow {
	needs := map[string]bool{}
	if s := a.msgPend; s != nil {
		for _, r := range s.approvals {
			if r.ThreadID != "" {
				needs[r.ThreadID] = true
			}
		}
		for _, q := range s.questions {
			if q.ThreadID != "" {
				needs[q.ThreadID] = true
			}
		}
	}
	listed := a.sb.proj.statusListed
	sub := a.sbSubagentChats()
	if len(needs) == 0 && len(a.generating) == 0 && len(a.unread) == 0 && len(sub) == 0 {
		if len(listed) > 0 {
			a.sb.proj.statusListed = nil
		}
		return nil
	}
	var n, r, u []sbStatusRow
	for i := range a.threads {
		t := &a.threads[i]
		// A chat opened from the group stays in it while its state lasts:
		// clicked, a Running row went from the list, and the group with it
		// when it was the only one, so a chat still working read as nowhere
		// (Discord: ndemonctur, 有正在执行的任务，但是不显示了). One that starts
		// while open (a send there) still keeps out, so the list never
		// shifts under the composer.
		if t.ID == a.current && !listed[t.ID] {
			if !needs[t.ID] {
				r = append(r, sbStatusRow{t: *t, kind: sbStRunning, host: true})
			}
			continue
		}
		switch {
		case needs[t.ID]:
			n = append(n, sbStatusRow{t: *t, kind: sbStNeeds})
		case a.generating[t.ID] || sub[t.ID]: // sbThreadWorking
			if t.ID != a.sb.pers.id || !a.persCardShown() { // Alma's own card shows its spinner
				r = append(r, sbStatusRow{t: *t, kind: sbStRunning})
			}
		case a.threadUnread(t.ID) && !ux38Archived(t) && len(u) < sbStUnreadMax:
			u = append(u, sbStatusRow{t: *t, kind: sbStUnread})
		}
	}
	rows := append(append(n, a.sbStatusNest(r)...), u...)
	count, same := 0, true
	for _, x := range rows {
		if !x.host {
			count++
			same = same && listed[x.t.ID]
		}
	}
	if !same || count != len(listed) {
		m := make(map[string]bool, count)
		for _, x := range rows {
			if !x.host {
				m[x.t.ID] = true
			}
		}
		a.sb.proj.statusListed = m
	}
	return rows
}

// sbStatusNest puts the running chats another running one started under
// it, as the tree below does: side by side, a chat that sent out many read
// as so many unrelated chats (Discord: 毛丁). The fold is the tree's
// (leadFolded). The open chat stays out of the group unless it has chats
// there to hold.
func (a *App) sbStatusNest(rows []sbStatusRow) []sbStatusRow {
	if len(rows) == 0 || len(rows) == 1 && !rows[0].host {
		return rows
	}
	at := make(map[string]int, len(rows))
	for i := range rows {
		at[rows[i].t.ID] = i
	}
	parents := a.leadNestParents(a.leadHub())
	// top is the row a chat goes under: the highest of its leads here.
	top := func(i int) int {
		id, t, best := rows[i].t.ID, &rows[i].t, i
		for range leadNestMax {
			up := parents[id]
			if up == "" {
				up = sbLeadParentOf(t)
			}
			if up == "" || up == rows[i].t.ID {
				break
			}
			if j, ok := at[up]; ok {
				best = j
			}
			if id, t = up, a.threadByID(up); t == nil && parents[up] == "" {
				break
			}
		}
		return best
	}
	kids := map[int][]int{}
	under := make([]bool, len(rows))
	for i := range rows {
		if j := top(i); j != i {
			kids[j] = append(kids[j], i)
			under[i] = true
		}
	}
	out := make([]sbStatusRow, 0, len(rows))
	for i, r := range rows {
		ks := kids[i]
		if under[i] || r.host && len(ks) == 0 {
			continue
		}
		r.kids = len(ks)
		if len(ks) > 0 && a.leadFolded(r.t.ID) { // the open one stays, as in the tree
			ks = slices.DeleteFunc(slices.Clone(ks), func(k int) bool { return rows[k].t.ID != a.current })
			r.hidden = r.kids - len(ks)
		}
		out = append(out, r)
		for _, k := range ks {
			x := rows[k]
			x.under = true
			out = append(out, x)
		}
	}
	return out
}

// sbStatusSection draws the group; it glides open and shut on its
// measured height as Pinned does, so the projects under it never jump.
func (a *App) sbStatusSection(c *ui.Context, p *theme.Palette) {
	if w3On() {
		return
	}
	s := &a.sb.proj
	live := a.sbStatusRows()
	rows := live
	if len(live) > 0 {
		s.statusLast = live
	} else {
		rows = s.statusLast // still drawn while the group glides shut
	}
	if len(rows) == 0 {
		return
	}
	// Worked out from the rows, not measured: a layout is read a frame
	// late, and the Running rows' spinners only repaint, so with no
	// rebuild after a row came in the group stayed clipped at its old
	// height, the third chat cut in half (Discord: ndemonctur).
	folds := a.sbStatusFolds()
	s.statusH = sbStatusHeight(rows, folds)
	target := s.statusH
	if len(live) == 0 {
		target = 0
	}
	wrap := ui.Box(c.Key("sbStatus")).Clip().Shrink(0)
	h := wrap.AnimateWith(sbStatusHKey{}, target, sbPinChevDur, twEaseOut)
	if s.statusH > 0 {
		wrap.Height(h)
	}
	if len(live) == 0 && h < 0.5 {
		s.statusLast = nil
	}
	wrap.Children(func() {
		inner := ui.Column(c.Key("sbStatusInner")).Shrink(0).Padding(0, 0, sbStPadBot, 0)
		inner.Children(func() {
			section := func(kind int, title string) {
				n := 0
				for _, r := range rows {
					if r.kind == kind {
						n += 1 + r.hidden
					}
				}
				if n == 0 {
					return
				}
				if a.sbStatusHead(c, p, kind, title, n, rows[0].kind != kind, folds[kind]) {
					a.sbStatusFoldToggle(kind)
				}
				if folds[kind] {
					return
				}
				for _, r := range rows {
					if r.kind == kind {
						a.sbStatusRow(c, p, r)
					}
				}
			}
			section(sbStNeeds, i18n.T("sidebar.status.needsYou", "Needs you"))
			section(sbStRunning, i18n.T("sidebar.status.running", "Running"))
			section(sbStUnread, i18n.T("sidebar.status.unread", "Unread replies"))
		})
	})
}

// The group's measures, as sbStatusSection draws them.
const (
	sbStHdrH     = 22 // a part's title
	sbStHdrUnder = 28 // a part's title under another part
	sbStPadBot   = 6
)

// sbStatusHeight is how tall the group's rows draw: each part's title,
// its rows unless it is folded, and the padding under them.
func sbStatusHeight(rows []sbStatusRow, folds [sbStKinds]bool) float32 {
	if len(rows) == 0 {
		return 0
	}
	h := float32(sbStPadBot)
	for i, r := range rows {
		if i == 0 || rows[i-1].kind != r.kind {
			if i == 0 {
				h += sbStHdrH
			} else {
				h += sbStHdrUnder
			}
		}
		if !folds[r.kind] {
			h += mgNavSubH
		}
	}
	return h
}

// sbStatusFold is which parts are folded, remembered over a restart: many
// chats at work at once pushed the projects off the screen (Discord: 毛丁).
type sbStatusFold struct {
	read bool
	on   [sbStKinds]bool
}

var sbStatusFoldKeys = [sbStKinds]string{
	sbStNeeds:   "alma.sidebar.status.needsFolded",
	sbStRunning: "alma.sidebar.status.runningFolded",
	sbStUnread:  "alma.sidebar.status.unreadFolded",
}

func (a *App) sbStatusFolds() [sbStKinds]bool {
	f := &a.sb.proj.statusFold
	if !f.read {
		f.read = true
		for k, key := range sbStatusFoldKeys {
			var v string
			f.on[k] = artPrefGet(key, &v) && v == "1"
		}
	}
	return f.on
}

func (a *App) sbStatusFoldToggle(kind int) {
	f := &a.sb.proj.statusFold
	f.on[kind] = !f.on[kind]
	hdsPrefFlag(sbStatusFoldKeys[kind], f.on[kind])
}

// sbStatusHead is a part's title: a click folds the part. Folded, it says
// how many chats it holds; the chevron shows then and under the pointer, as
// on Herdr's Working (hdsFoldHead).
func (a *App) sbStatusHead(c *ui.Context, p *theme.Palette, kind int, title string, n int, under, folded bool) bool {
	hdr := ui.ButtonBase(c.Key("hdr" + title)).FillWidth().Height(sbStHdrH).PaddingX(8).Gap(6).AlignItems(ui.Center).Label(title)
	if under {
		hdr.Height(sbStHdrUnder).Padding(6, 8, 0, 8) // a part under another: a breath between the two
	}
	hov := hdr.Hovered()
	hdr.Children(func() {
		sbSectionTitle(c, p, title)
		if folded {
			ui.Text(c, strconv.Itoa(n)).FontSize(mgTextLabel).LineHeight(1.43).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
		}
		ui.Box(c).Grow(1)
		rot, o := float32(0), float32(0)
		if folded {
			rot = -90
		}
		if hov || folded || hdr.FocusVisible() {
			o = 1
		}
		ic := ui.Icon(c.Key("chev"), hdsIChevronDown).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
		if rot = ic.AnimateWith(hdsChevronKey{}, rot, sbPinChevDur, twEaseOut); rot != 0 {
			ic.Rotate(rot)
		}
		if o = ic.AnimateWith(hdsDimKey{}, o, 150*time.Millisecond, twEaseOut); o < 1 {
			ic.Opacity(o)
		}
	})
	return hdr.Clicked()
}

// sbStatusRow is one chat of the group: its state, title and project, as
// a pinned row is drawn.
func (a *App) sbStatusRow(c *ui.Context, p *theme.Palette, r sbStatusRow) {
	t := &r.t
	id := t.ID
	row := ui.ButtonBase(c.Key("st" + id)).Height(mgNavSubH).Radius(mgNavSubRadius).PaddingX(8).Gap(8).AlignItems(ui.Center).Label(a.threadName(t))
	if r.under {
		row.MarginStart(leadNestIndent(1, 8))
	}
	hovered := row.Hovered()
	active := a.current == id
	sideActive := !active && a.ux34IsOpenSide(id)
	switch {
	case active:
		row.Background(mgNavHl(p))
	case sideActive:
		sbSideOnLook(row, p)
	case hovered:
		row.Background(sbHoverFill(p).Alpha(0.6))
	}
	row.Transition(colorFade(rowDuration))
	fg := mgCtlFg(p)
	if hovered || active || sideActive {
		fg = p.Foreground
	}
	fg = fadeColor(row, fgKey{}, fg, hoverDuration)
	foldClicked := false
	row.Children(func() {
		foldClicked = a.sbNestChevron(c, p, id, r.kids, fg)
		ui.Box(c).Size(16, 16).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			switch r.kind {
			case sbStNeeds:
				dot := sbAmber
				if p.Dark {
					dot = ui.Hex("#d3bf95")
				}
				ui.Box(c).Size(6, 6).Radius(3).Background(dot)
			case sbStRunning:
				p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs)
			default:
				ui.Box(c).Size(6, 6).Radius(3).Background(a.ux26DotColor(p, id)).Tooltip(a.ux26DotTip(id))
			}
		})
		a.gwcRedact(ui.Text(c, a.threadName(t)).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjTitleFs).LineHeight(1.3).
			TextColor(fg), fg, gwcBar)
		if hovered && a.ux38CanArchive(t) { // in the project's place, as an unread chat has one
			a.sbArchiveButton(c, p, t) // ux38_archive.go
			return
		}
		a.gwcRedact(ui.Text(c, a.sbWsDisplayName(t.WorkspaceID)).MaxLines(1).Ellipsis("…").Shrink(2).MinWidth(0).MaxWidth(90).
			FontSize(mgTextLabel).LineHeight(1.43).TextColor(p.MutedForeground), p.MutedForeground, gwcBar)
	})
	if row.Clicked() && !foldClicked && !a.sbClickSelects(c, row, id, id) && !active {
		a.ux21OpenRow(id)
		// The group lists chats of every workspace: the footer's workspace
		// follows to the one the chat is in, and the tree below opens on
		// its row (nt_follow.go; Discord: Sloan, 点击进行中的会话下方的工作区不会跳过去).
		a.ntFollowThread(id)
	}
	if row.RightClicked() {
		b := row.Bounds()
		x, y, _ := row.PointerPosition()
		a.sbOpenMenu(id, b.X+x, b.Y+y)
	}
}

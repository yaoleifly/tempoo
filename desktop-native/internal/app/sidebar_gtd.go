package app

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// GTDSidebar.tsx: the favorites, the five statuses and the labels, each a
// collapsible section of threads; Select Mode with batch actions.

type sbGtdStatus struct {
	id      string
	icon    *ui.SVG
	key, en string
}

var sbGtdStatuses = []sbGtdStatus{
	{"inbox", sbIInbox, "sidebar.gtd.inbox", "Inbox"},
	{"todo", sbIListTodo, "sidebar.gtd.todo", "To Do"},
	{"in_progress", sbIClock, "sidebar.gtd.inProgress", "In Progress"},
	{"done", sbICircleCheck, "sidebar.gtd.done", "Done"},
	{"archived", sbIArchive, "sidebar.gtd.archived", "Archived"},
}

// sbICompass is Lucide's Compass (Have Alma read this conversation).
var sbICompass = lucide(`<path d="m16.24 7.76-1.804 5.411a2 2 0 0 1-1.265 1.265L7.76 16.24l1.804-5.411a2 2 0 0 1 1.265-1.265z"/><circle cx="12" cy="12" r="10"/>`)

// MAX_THREADS_PER_SECTION: more rows hide behind "Show N more".
const sbGtdMaxRows = 20

const (
	sbGKSection = iota // STATUS / LABELS
	sbGKHeader         // a collapsible section header
	sbGKRow            // a thread
	sbGKMore           // Show N more / Show less
	sbGKLgRow          // legion_nest.go: virtual commander, Level-1 agent, or Level-2 herdr session
)

// sbGtdItem is one virtual row of the GTD list.
type sbGtdItem struct {
	key   any
	kind  int
	sec   string // the sectionKey: favorites, status-<id>, label-<id>
	title string
	icon  *ui.SVG
	amber bool   // the favorites header's amber star
	color string // a label header's dot
	count int
	open  bool
	list  []int // a header's threads, as indexes into a.threads
	ti    int   // the thread, as an index into a.threads
	more  int   // hidden rows behind Show more
	exp   bool
	gap   bool       // a header after another group's rows: air above it
	last  bool       // a group's last row (or its Show more): its rule ends short
	nest  sbNestMark // fork_nest.go: under its source, or the source of rows under it
	lgRow lgFlatRow  // sbGKLgRow: 2-level Legion row
}

// sbGtdMenuState is an open label-header or Labels menu: labelID ""
// offers Add Label.
type sbGtdMenuState struct {
	labelID string
	x, y    float32
}

func sbSameLabels(a, b []api.UISThreadLabel) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Name != b[i].Name || a[i].Color != b[i].Color {
			return false
		}
	}
	return true
}

// sbGtdOpen reports a section's open state (closed unless saved open, except
// the Inbox, which is open until the user shuts it: a chat goes back there
// when its reply ends, and behind a shut header it looked gone (X:
// @nnnnnnmsl); and status-in_progress, which opens automatically while it has
// live active threads unless the user explicitly collapsed it).
func (a *App) sbGtdOpen(sec string) bool {
	o := a.sb.gtdOpen
	switch {
	case sec == "favorites":
		return o["favorites"]
	case strings.HasPrefix(sec, "status-"):
		id := sec[len("status-"):]
		if v, set := o[id]; set {
			return v
		}
		return id == "inbox" || id == "in_progress" && a.sb.gtdInProgressLive
	case strings.HasPrefix(sec, "label-"):
		return o["label:"+sec[len("label-"):]]
	}
	return false
}

// sbGtdActiveLeads returns Alma thread IDs that are currently actively leading
// (Lead mode on, or holding working/needs-you children).
func (a *App) sbGtdActiveLeads() map[string]bool {
	h := a.leadHub()
	out := map[string]bool{}
	for ref, s := range h.all {
		lid, ok := strings.CutPrefix(ref, "alma:")
		if !ok {
			continue
		}
		if s.Active || s.Counts.Working > 0 || s.Counts.NeedsYou > 0 {
			out[lid] = true
		}
	}
	for ref, r := range h.refs {
		lid, ok := strings.CutPrefix(ref, "alma:")
		if !ok || r == nil || r.links == nil {
			continue
		}
		if r.links.Lead != nil && r.links.Lead.Active {
			out[lid] = true
		} else if r.links.Lead != nil && !r.links.Lead.Active {
			// Live links override stale h.all.Active unless children still run.
			hasWorking := false
			for _, ch := range r.links.Children {
				if st := leadNeeds(ch.State, ch.Phase); !ch.Archived && (st == "working" || st == "starting" || st == "needs_you") {
					hasWorking = true
					break
				}
			}
			if hasWorking {
				out[lid] = true
			} else {
				delete(out, lid)
			}
		}
	}
	return out
}

// sbGtdEffectiveStatus computes which GTD status section a thread belongs to.
// Persisted non-inbox statuses (todo, in_progress, done, archived) are always
// respected. An un-triaged inbox thread that is actively generating, actively
// leading, or a Lead child of an in_progress Lead surfaces under "in_progress"
// so ongoing work doesn't pile up in Inbox (X: @CaptainXTop).
func (a *App) sbGtdEffectiveStatus(t *api.Thread, activeLeads map[string]bool, leadParents map[string]string, byID map[string]*api.Thread, memo map[string]string) (status string, live bool) {
	if t == nil {
		return "inbox", false
	}
	if s, ok := memo[t.ID]; ok {
		isLive := s == "in_progress" && sbThreadMeta(t).GtdStatus == "inbox"
		return s, isLive
	}
	m := sbThreadMeta(t)
	if m.GtdStatus != "inbox" {
		memo[t.ID] = m.GtdStatus
		return m.GtdStatus, false
	}
	if a.generating[t.ID] || t.IsGenerating || activeLeads[t.ID] || a.msgSubHasRunning(t.ID) {
		memo[t.ID] = "in_progress"
		return "in_progress", true
	}
	// Keep Lead children united under their Lead parent when the Lead is in_progress.
	memo[t.ID] = "inbox" // cycle guard
	if pid := leadParents[t.ID]; pid != "" {
		if pt := byID[pid]; pt != nil {
			ps, pLive := a.sbGtdEffectiveStatus(pt, activeLeads, leadParents, byID, memo)
			if ps == "in_progress" {
				memo[t.ID] = "in_progress"
				return "in_progress", pLive || a.generating[pt.ID] || pt.IsGenerating || activeLeads[pt.ID] || a.msgSubHasRunning(pt.ID)
			}
		}
	}
	return "inbox", false
}

// sbGtdBuild flattens the sections into items, cached on the thread
// slice, the labels, the saved sections and the Show more states.
func (a *App) sbGtdBuild() {
	s := &a.sb
	labels := a.sbSortedLabels()
	k := sbProjKey{vis: a.sbVisKeyNow(), labels: len(labels), current: a.current, settings: s.settingsVer, rev: s.gtdRev, leadVer: a.leadHub().allVer}
	if k == s.gtdKey && s.gtdItems != nil && sbSameLabels(s.gtdLabels, labels) {
		return
	}
	s.gtdKey = k
	s.gtdLabels = append(s.gtdLabels[:0], labels...)

	var pinnedFav, fav []int
	byStatus := map[string][]int{}
	byLabel := map[string][]int{}
	known := map[string]bool{}
	for _, lb := range labels {
		known[lb.ID] = true
	}
	vis := a.sbVisible()
	byID := make(map[string]*api.Thread, len(vis))
	for _, ti := range vis {
		t := &a.threads[ti]
		byID[t.ID] = t
	}
	activeLeads := a.sbGtdActiveLeads()
	leadParents := a.sbLeadParentMap()
	statusMemo := make(map[string]string, len(vis))
	inProgressLive := false
	updated := map[int]int64{}
	for _, ti := range vis {
		t := &a.threads[ti]
		if t.IsFavorited {
			updated[ti] = sbParseTime(t.UpdatedAt).UnixMilli()
			if t.IsFavoritePinned {
				pinnedFav = append(pinnedFav, ti)
			} else {
				fav = append(fav, ti)
			}
		}
		m := sbThreadMeta(t)
		st, live := a.sbGtdEffectiveStatus(t, activeLeads, leadParents, byID, statusMemo)
		if live {
			inProgressLive = true
		}
		byStatus[st] = append(byStatus[st], ti)
		for _, id := range m.LabelIDs {
			if known[id] {
				byLabel[id] = append(byLabel[id], ti)
			}
		}
	}
	s.gtdInProgressLive = inProgressLive
	order := func(ti int) float64 {
		if o := a.threads[ti].FavoritePinnedOrder; o != nil {
			return *o
		}
		return 0
	}
	byTime := func(x, y int) int {
		if d := updated[y] - updated[x]; d != 0 {
			if d > 0 {
				return 1
			}
			return -1
		}
		return strings.Compare(a.threads[x].ID, a.threads[y].ID)
	}
	sort.SliceStable(pinnedFav, func(i, j int) bool {
		x, y := pinnedFav[i], pinnedFav[j]
		if ox, oy := order(x), order(y); ox != oy {
			return ox > oy
		}
		return byTime(x, y) < 0
	})
	sort.SliceStable(fav, func(i, j int) bool { return byTime(fav[i], fav[j]) < 0 })

	items := s.gtdItems[:0]
	flat := s.gtdFlat[:0]
	// header adds a group's header, set apart from the rows above it.
	header := func(it sbGtdItem) {
		if n := len(items); n > 0 && (items[n-1].kind == sbGKRow || items[n-1].kind == sbGKMore || items[n-1].kind == sbGKLgRow) {
			it.gap = true
		}
		items = append(items, it)
	}
	rows := func(list []int, sec string) {
		expanded := a.sbExpandTree(list, true, false)
		exp := s.gtdMore[sec]
		// Count top-level trees (depth == 0) against sbGtdMaxRows so a Lead
		// tree is never sliced in half at row 20, and keep the tree holding
		// the currently open conversation in sight past the fold.
		type treeSpan struct {
			start, end int
			hasCurrent bool
		}
		var spans []treeSpan
		for i, fr := range expanded {
			if fr.depth == 0 || len(spans) == 0 {
				spans = append(spans, treeSpan{start: i, end: i + 1})
			} else {
				spans[len(spans)-1].end = i + 1
			}
			if fr.kind == lgFlatThread && fr.rowIdx >= 0 && fr.rowIdx < len(a.threads) && a.threads[fr.rowIdx].ID == a.current && a.current != "" {
				spans[len(spans)-1].hasCurrent = true
			}
		}
		emitRow := func(fr lgFlatRow) {
			if fr.kind != lgFlatThread {
				var keyID string
				switch fr.kind {
				case lgFlatCmd:
					keyID = "lgcmd-" + fr.tree.LeadRef
				case lgFlatAgent:
					keyID = "lgag-" + fr.agent.Key
				case lgFlatHerdr:
					keyID = "lgh-" + fr.session.Ref
				}
				items = append(items, sbGtdItem{key: sec + "-" + keyID, kind: sbGKLgRow, sec: sec, lgRow: fr})
				return
			}
			id := a.threads[fr.rowIdx].ID
			items = append(items, sbGtdItem{key: sec + "-thread-" + id, kind: sbGKRow, sec: sec, ti: fr.rowIdx, nest: sbNestMark{depth: fr.depth, kids: fr.kids, isLgLeaf: fr.isLeaf, lgLeaf: fr.leaf}})
			flat = append(flat, fr.rowIdx)
		}
		hidden := 0
		for si, sp := range spans {
			if exp || si < sbGtdMaxRows || sp.hasCurrent {
				for i := sp.start; i < sp.end; i++ {
					emitRow(expanded[i])
				}
			} else {
				hidden++
			}
		}
		if len(spans) > sbGtdMaxRows {
			moreN := hidden
			if exp {
				moreN = len(spans) - sbGtdMaxRows
			}
			items = append(items, sbGtdItem{key: sec + "-show-more", kind: sbGKMore, sec: sec, more: moreN, exp: exp})
		}
	}
	if nf := len(pinnedFav) + len(fav); nf > 0 {
		open := a.sbGtdOpen("favorites")
		// Combine pinned and unpinned favorites so unpinned Lead children
		// still nest cleanly under a pinned favorite Lead parent.
		allFav := make([]int, 0, nf)
		allFav = append(allFav, pinnedFav...)
		allFav = append(allFav, fav...)
		header(sbGtdItem{key: "favorites", kind: sbGKHeader, sec: "favorites", title: i18n.T("sidebar.gtd.favorites", "Favorites"), icon: luStar, amber: true, count: nf, open: open, list: allFav})
		if open {
			rows(allFav, "favorites")
		}
	}
	items = append(items, sbGtdItem{key: "status-section-header", kind: sbGKSection, title: i18n.T("sidebar.gtd.status", "Status")})
	for _, st := range sbGtdStatuses {
		list := byStatus[st.id]
		if len(list) == 0 && !s.gtdDragAll {
			continue
		}
		sec := "status-" + st.id
		open := a.sbGtdOpen(sec)
		header(sbGtdItem{key: sec, kind: sbGKHeader, sec: sec, title: i18n.T(st.key, st.en), icon: st.icon, count: len(list), open: open, list: list})
		if open && len(list) > 0 {
			rows(list, sec)
		}
	}
	items = append(items, sbGtdItem{key: "labels-section-header", kind: sbGKSection, sec: "labels", title: i18n.T("sidebar.gtd.labels", "Labels")})
	for _, lb := range labels {
		list := byLabel[lb.ID]
		sec := "label-" + lb.ID
		open := a.sbGtdOpen(sec)
		header(sbGtdItem{key: sec, kind: sbGKHeader, sec: sec, title: lb.Name, icon: sbITag, color: lb.Color, count: len(list), open: open, list: list})
		if open && len(list) > 0 {
			rows(list, sec)
		}
	}
	for i := range items {
		if k := items[i].kind; k == sbGKRow || k == sbGKMore || k == sbGKLgRow {
			items[i].last = i+1 == len(items) || items[i+1].kind != sbGKRow && items[i+1].kind != sbGKMore && items[i+1].kind != sbGKLgRow
		}
	}
	s.gtdItems, s.gtdFlat = items, flat
}

// sbGtdToggle opens or closes a section and saves gtdSidebarSections.
func (a *App) sbGtdToggle(sec string) {
	s := &a.sb
	cur := map[string]any{}
	if u := a.sbUI(); u != nil {
		if m, ok := u["gtdSidebarSections"].(map[string]any); ok {
			for k, v := range m {
				cur[k] = v
			}
		}
	}
	open := !a.sbGtdOpen(sec)
	switch {
	case sec == "favorites":
		cur["favorites"] = open
		s.gtdOpen["favorites"] = open
	case strings.HasPrefix(sec, "status-"):
		id := sec[len("status-"):]
		cur[id] = open
		s.gtdOpen[id] = open
	case strings.HasPrefix(sec, "label-"):
		id := sec[len("label-"):]
		lm := map[string]any{}
		if m, ok := cur["labels"].(map[string]any); ok {
			for k, v := range m {
				lm[k] = v
			}
		}
		lm[id] = open
		cur["labels"] = lm
		s.gtdOpen["label:"+id] = open
	default:
		return
	}
	s.gtdRev++
	a.sbSaveUI(map[string]any{"gtdSidebarSections": cur})
}

// sbGtdCard is the GTD card: the strip, the selection header, the list,
// and the batch bar or the footer.
func (a *App) sbGtdCard(c *ui.Context, p *theme.Palette, op float32) {
	s := &a.sb
	collapsed := !a.sidebarShown
	card := ui.Column(c.Key("sbCard")).Absolute().Left(sidebarMargin).Top(sidebarMargin).Bottom(sidebarMargin).Width(s.width).
		Background(p.Card).Border(1, p.CardEdge).Radius(n1WindowCardRadius()).
		Clip()
	sbCardShadow(card, p)
	w3Card(card) // w3_retro.go: the flush Explorer pane
	sbFlat(card, p, a.sb.width)
	if op < 1 {
		card.Opacity(op)
	}
	card.Children(func() {
		if !a.qq2006SidebarTitleBar(c, p) {
			ui.Box(c).Height(39).Shrink(0).DragWindow()
		}
		a.qq2006ProfileCard(c, p)
		if !collapsed {
			a.hdsToggle(c, p, 0) // Alma/Herdr (hds_toggle.go)
		}
		if collapsed {
			ui.Box(c).Grow(1)
			a.sbResizeHandle(c, p)
			return
		}
		// A conversation dragging shows the empty statuses to drop it on;
		// they stay a frame past the release, when the drop is read.
		d, on := ui.DraggedValue[cvSplitDrag](c)
		switch on = on && d.ThreadID != ""; {
		case on:
			s.gtdLinger = 2
		case s.gtdLinger > 0:
			s.gtdLinger--
			on = true
			c.Invalidate()
		}
		if on != s.gtdDragAll {
			s.gtdDragAll = on
			s.gtdRev++
		}
		a.sbGtdBuild()
		a.msgCollapse(c, "sb-gtd-sel-hdr", a.selectMode, func() {
			a.sbGtdSelectHeader(c, p)
		})
		lead := 0
		if !a.selectMode && (a.persCardShown() || a.sbBotsShown() || a.hdsMergeShows()) {
			lead = 1
		}
		s.gtdLead = lead
		if lead == 0 {
			s.gtdLeadH = 0
		}
		menuBefore := s.menu
		gtdBefore := s.gtdMenu
		area := ui.Column(c.Key("sbGtdArea")).Grow(1).MinHeight(0)
		if qq2006On() {
			qq2006BevelWell(area.Margin(4, 4, 4, 4).Padding(2, 2, 2, 2), w3Re(qqC.listBg))
		}
		area.Children(func() {
			g := &s.gtdGlide
			g.wash = true           // nested under a group's rule, as a project's chats
			g.begin(p, mgRowRadius) // the sliding selection (mg_glide.go)
			s.glideIn = g
			list := ui.List(c, &s.gtdList, lead+len(s.gtdItems), func(i int) {
				if i < lead {
					top := ui.Column(c.Key("sb-gtd-top")).Shrink(0).Padding(6.5, 6.5, 0, 6.5)
					top.Children(func() {
						if a.persCardShown() {
							a.sbPersonalCard(c, p) // sidebar_personal.go
						}
						if a.client != nil {
							a.sbBotsGroups(c, p) // bots_chat.go: scrolls with the list
						}
						a.hdsMergeSection(c, p)
					})
					if b := top.LayoutBounds(); b.H > 0 {
						s.gtdLeadH = b.H
					}
					return
				}
				if idx := i - lead; idx < len(s.gtdItems) {
					// The virtualizer measures each item rounded
					// (Math.round of its border box) and stacks them at
					// those integer offsets.
					it := &s.gtdItems[idx]
					h := sbGtdItemH(it)
					if it.kind == sbGKRow && it.ti < len(a.threads) && a.sbExtraOf(a.threads[it.ti].ID).partner != "" {
						h += 15 // the split partner line under the title
					}
					ui.Column(c.Key(it.key)).Height(h).Shrink(0).Children(func() {
						a.sbGtdItemView(c, p, it)
					})
				}
			}).Grow(1).TrackScroll(&s.mo.gtdScroll).ScrollbarStart() // sbBarAtLeft
			s.glideIn = nil
			g.end(list)
			a.sbGtdSticky(c, p)
			a.sbFlushFreshGone(c)
		})
		if area.RightClicked() && s.menu == menuBefore && s.gtdMenu == gtdBefore {
			b := area.Bounds()
			x, y, _ := area.PointerPosition()
			s.gtdMenu = &sbGtdMenuState{x: b.X + x, y: b.Y + y}
		}
		switch {
		case a.selectMode && len(a.sbSelectedIDs()) > 0:
			a.sbGtdBatchBar(c, p)
		case !a.selectMode:
			a.sbFooterPad(c, p, ui.Color{}, 6.5, 6.5, 6.5, 6.5)
		}
		a.sbResizeHandle(c, p)
	})
}

// sbSelectedIDs lists the picked threads in the list's order.
func (a *App) sbSelectedIDs() []string {
	var out []string
	seen := map[string]bool{}
	for _, ti := range a.sb.gtdFlat {
		if ti < len(a.threads) {
			id := a.threads[ti].ID
			if a.selected[id] && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	for id, v := range a.selected {
		if v && !seen[id] {
			out = append(out, id)
		}
	}
	return out
}

// sbGtdSelectHeader is the selection header: N selected, Select All /
// Deselect All, and X.
func (a *App) sbGtdSelectHeader(c *ui.Context, p *theme.Palette) {
	n := len(a.sbSelectedIDs())
	all := n == len(a.sb.gtdFlat)
	hdr := ui.Row(c.Key("sbGtdSelHdr")).Shrink(0).Padding(6.5, 9.75).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Background(p.Muted.Alpha(0.5)).AlignItems(ui.Center)
	lastN := ui.Local(hdr, mcGtdLastCountKey{}, func() int { return n })
	if a.selectMode {
		*lastN = n
	} else if *lastN > 0 {
		n = *lastN
	}
	hdr.Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			selText := i18n.T("sidebar.gtd.selected", "{{count}} selected", "count", n)
			mgRoll(c, "sel-cnt", selText, textXs, lhXs, p.Foreground)
			label := i18n.T("sidebar.gtd.selectAll", "Select All")
			if all {
				label = i18n.T("sidebar.gtd.deselectAll", "Deselect All")
			}
			b := ui.ButtonBase(c.Key("sbGtdAll")).Label(label)
			hov := b.Hovered()
			b.Children(func() {
				t := ui.Text(c.Key("lbl"), label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary).NoWrap()
				mcBlurSettle(c, t, label, false)
				if hov {
					t.Underline()
				}
			})
			if b.Clicked() {
				if all {
					a.selected = map[string]bool{}
				} else {
					for _, ti := range a.sb.gtdFlat {
						a.selected[a.threads[ti].ID] = true
					}
				}
			}
		})
		ui.Spacer(c)
		x := ghostIcon{w: 19.5, radius: radiusXl, icon: 14, fg: p.Foreground}.build(c, p, sbIX, i18n.T("common.cancel", "Cancel"))
		if x.Clicked() {
			a.sbLeaveSelect()
		}
	})
}

// sbGtdBatchBar is the outline Batch Actions button over the selection.
func (a *App) sbGtdBatchBar(c *ui.Context, p *theme.Palette) {
	ui.Box(c.Key("sbGtdBatch")).Shrink(0).Padding(6.5).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Background(p.Muted.Alpha(0.5)).Children(func() {
		label := i18n.T("sidebar.gtd.batchActions", "Batch Actions")
		b := mgBtn(c.Key("btn"), p, btnOpt{V: btnOutline, Sm: true, Icon: luEllipsis, Label: label})
		// A ContextMenuTrigger: only a right-click (or Ctrl-click) opens it.
		if b.RightClicked() && len(a.sbSelectedIDs()) > 0 {
			bb := b.Bounds()
			x, y, _ := b.PointerPosition()
			a.sb.menu = &sbMenuState{threadID: a.sbSelectedIDs()[0], x: bb.X + x, y: bb.Y + y, footer: true}
			a.sb.subOpen = ""
		}
	})
}

// The GTD list stands on every group's grid (sidebar_head.go), sbGtdInset in
// from the list's sides: its sticky header spans the whole list.
const sbGtdInset = 6.5

// sbGtdItemH is an item's height in the list: a row is Simple's row and
// its gap, a header and the air under it (plus the air above one after
// rows), a section label the air above it and its line.
func sbGtdItemH(it *sbGtdItem) float32 {
	switch it.kind {
	case sbGKSection:
		return 30
	case sbGKHeader:
		h := sbHeadH() + sbHeadUnder()
		if it.gap {
			h += sbNavSubGap
		}
		return h
	case sbGKRow:
		h, _, _, _ := p1DenRow()
		return float32(math.Round(float64(h + 3.25)))
	}
	return 28
}

// sbGtdRowX is where the capsule of a group's row starts.
func sbGtdRowX() float32 { return sbGtdInset + sbHeadInset() }

// sbGtdRule is a group's .nav-sub rule beside one of its rows; retro
// themes draw none, as in Project mode.
func sbGtdRule(c *ui.Context, p *theme.Palette, it *sbGtdItem) {
	if w3On() {
		return
	}
	bottom := float32(0)
	if it.last { // to the last row's foot, not into the gap under it
		bottom = 3.25
	}
	ui.Box(c.Key("navsub")).Absolute().Left(sbGtdInset + sbNavSubRuleX).Top(0).Bottom(bottom).Width(1).Background(lineSoft(p)).PassThrough()
}

func (a *App) sbGtdItemView(c *ui.Context, p *theme.Palette, it *sbGtdItem) {
	switch it.kind {
	case sbGKSection:
		// Status / Labels: Magpie's .nav-gl over the icon column, as
		// Projects sits over the project tiles.
		_, ps, _, _ := p1DenRow()
		box := ui.Box(c.Key(it.key)).Grow(1).Justify(ui.End).Padding(0, sbGtdInset+ps, 4, sbGtdInset+ps)
		box.Children(func() {
			sbSectionTitle(c, p, it.title) // Magpie's .nav-gl
		})
		if it.sec == "labels" && box.RightClicked() {
			b := box.Bounds()
			x, y, _ := box.PointerPosition()
			a.sb.gtdMenu = &sbGtdMenuState{x: b.X + x, y: b.Y + y}
		}
	case sbGKHeader:
		a.sbGtdHeader(c, p, it)
	case sbGKRow:
		if it.ti < len(a.threads) {
			a.sbGtdRow(c, p, it, &a.threads[it.ti])
		}
	case sbGKLgRow:
		sbGtdRule(c, p, it)
		_, _, _, denGap := p1DenRow()
		ind := sbGtdRowX() + leadNestIndent(it.lgRow.depth, denGap)
		switch it.lgRow.kind {
		case lgFlatCmd:
			a.lgCmdRow(c, p, it.lgRow.tree, ind)
		case lgFlatAgent:
			a.lgAgentRow(c, p, it.lgRow.agent, ind)
		case lgFlatHerdr:
			ind = sbGtdRowX() + lgLeafIndent(it.lgRow.leaf.baseDepth, it.lgRow.leaf.sessDepth, denGap)
			lgLeafGuide(c, p, sbGtdRowX()+lgLeafGuideX(it.lgRow.leaf.baseDepth, denGap), it.lgRow.leaf.last)
			a.lgHerdrSessionRow(c, p, it.lgRow.session, ind, 0, it.lgRow.leaf.last)
		}
	case sbGKMore:
		label := i18n.T("sidebar.gtd.showMore", "Show {{count}} more", "count", it.more)
		if it.exp {
			label = i18n.T("sidebar.gtd.showLess", "Show less")
		}
		// Under the titles, where the next one would start.
		sbGtdRule(c, p, it)
		_, ps, _, _ := p1DenRow()
		b := ui.ButtonBase(c.Key(it.key)).Margin(0, sbGtdInset, 0, sbGtdRowX()).Height(24).PaddingX(ps).
			Radius(mgRowRadius).AlignItems(ui.Center).Label(label)
		fg := p.MutedForeground
		if b.Hovered() {
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Text(c, label).FontSize(mgTextLabel).LineHeight(1.43).TextColor(fg).NoWrap()
		})
		if b.Clicked() {
			a.sb.gtdMore[it.sec] = !it.exp
			a.sb.gtdRev++
		}
	}
}

// sbGtdNews is an unread chat behind a shut header, a failed one first; ""
// when nothing waits there. The open chat is being read, and an archived one
// has no mark of its own either (sbGtdRow).
func (a *App) sbGtdNews(it *sbGtdItem) string {
	if it.open || len(a.unread) == 0 {
		return ""
	}
	news := ""
	for _, ti := range it.list {
		if ti >= len(a.threads) {
			break
		}
		t := &a.threads[ti]
		if t.ID == a.current || !a.threadUnread(t.ID) || a.sbBusy(t.ID) || ux38Archived(t) {
			continue
		}
		if a.ux26Failed(t.ID) {
			return t.ID
		}
		if news == "" {
			news = t.ID
		}
	}
	return news
}

// sbGtdHeader is a collapsible group, a header as every other mode's
// (sidebar_head.go): the arrow, its icon or a label's dot, the name, and the
// count.
func (a *App) sbGtdHeader(c *ui.Context, p *theme.Palette, it *sbGtdItem) {
	if it.gap {
		ui.Box(c).Height(sbNavSubGap).Shrink(0)
	}
	b := sbHeadRow(ui.ButtonBase(c.Key(it.key))).Margin(0, sbGtdInset, sbHeadUnder(), sbGtdInset).Shrink(0).Label(it.title)
	switch {
	case a.sbGtdDropOn(b, it.sec):
		b.Background(p.Primary.Alpha(0.14))
	case b.Hovered():
		b.Background(sbHoverFill(p))
	}
	b.Transition(colorFade(200 * time.Millisecond))
	archClicked := false
	b.Children(func() {
		sbHeadLead(c, p, it.open, func() {
			switch {
			case it.color != "":
				ui.Box(c).Size(8, 8).Radius(4).Background(ui.Hex(it.color))
			case it.amber:
				ui.Icon(c, it.icon).Size(sbHeadGlyph, sbHeadGlyph).TextColor(sbAmber.Alpha(0.7))
			default:
				sbHeadIcon(c, p, it.icon)
			}
		})
		sbHeadName(c, p, it.title).Grow(1)
		if id := a.sbGtdNews(it); id != "" {
			ui.Box(c.Key("news")).Size(6, 6).Radius(3).Shrink(0).MarginStart(6).Background(a.ux26DotColor(p, id)).Tooltip(a.ux26DotTip(id))
		}
		if it.sec == "status-done" && len(it.list) > 0 {
			var archIDs []string
			held := a.ux38Held()
			for _, ti := range it.list {
				if ti < len(a.threads) && a.ux38CanArchiveBut(&a.threads[ti], held) {
					archIDs = append(archIDs, a.threads[ti].ID)
				}
			}
			if len(archIDs) > 0 {
				lbl := i18n.T("sidebar.done.archiveAll", "Archive all")
				ab := ui.ButtonBase(c.Key("gtd-arch-all")).Size(20, 20).Radius(radiusSm).
					AlignItems(ui.Center).Justify(ui.Center).Shrink(0).MarginStart(4).Label(lbl).Tooltip(lbl)
				fg := p.MutedForeground
				if ab.Hovered() {
					ab.Background(p.Muted)
					fg = p.Foreground
				}
				o := float32(0)
				if b.Hovered() || ab.Hovered() || it.open {
					o = 1
				}
				if o = ab.AnimateWith(hdsDimKey{}, o, 150*time.Millisecond, twEaseOut); o < 1 {
					ab.Opacity(o)
				}
				ab.Transition(colorFade(hoverDuration))
				ab.Children(func() { ui.Icon(c, sbIArchive).Size(12, 12).TextColor(fg) })
				if ab.Clicked() {
					archClicked = true
					a.sbGtdAskArchiveDone(archIDs)
				}
			}
		}
		if it.count > 0 {
			sbHeadCount(c, p, it.count).MarginStart(6)
		}
	})
	if b.Clicked() && !archClicked {
		a.sbGtdToggle(it.sec)
	}
	if strings.HasPrefix(it.sec, "label-") && b.RightClicked() {
		bb := b.Bounds()
		x, y, _ := b.PointerPosition()
		a.sb.gtdMenu = &sbGtdMenuState{labelID: it.sec[len("label-"):], x: bb.X + x, y: bb.Y + y}
	}
}

// sbGtdRow is ThreadItem as a project's row: on its group's rule, its
// words on the header's icon column; the star, the pick box, the auto-todo
// mark and the title; the open one on the list's sliding card,
// bg-primary/20 when picked; the working spinner or the unread dot at
// the end.
func (a *App) sbGtdRow(c *ui.Context, p *theme.Palette, it *sbGtdItem, t *api.Thread) {
	id := t.ID
	title := sbTitle(t)
	sel := a.selectMode
	on := sel && a.selected[id]
	renaming := a.renaming == id && !sel
	active := a.current == id && !sel
	sideActive := !active && !sel && a.ux34IsOpenSide(id)
	menuOpen := a.sb.menu != nil && a.sb.menu.threadID == id && (a.sb.menu.inst == nil || a.sb.menu.inst == it.key)
	denH, denPS, denPY, denGap := p1DenRow() // p1: ui.density (p1_density.go)
	sbGtdRule(c, p, it)
	if it.nest.isLgLeaf {
		lgLeafGuide(c, p, sbGtdRowX()+lgLeafGuideX(it.nest.lgLeaf.baseDepth, denGap), it.nest.lgLeaf.last)
	}
	ui.Box(c.Key(it.key)).Padding(0, sbGtdInset, 0, sbGtdRowX()).Children(func() {
		row := ui.ButtonBase(c.Key("row")).MinHeight(denH).Radius(mgRowRadius).PaddingStart(denPS).PaddingEnd(8).PaddingY(denPY).Gap(denGap)
		row.AlignItems(ui.Center).Label(title)
		if it.nest.isLgLeaf {
			row.MarginStart(lgLeafIndent(it.nest.lgLeaf.baseDepth, it.nest.lgLeaf.sessDepth, denGap)) // legion_nest.go
		} else if it.nest.depth > 0 {
			row.MarginStart(leadNestIndent(it.nest.depth, denGap)) // fork_nest.go
		}
		fold := false
		if !renaming && !sel {
			a.w8ThreadDrag(row, id, title) // w8_dnd.go: threadDragProps
		}
		hovered := row.Hovered()
		canArchive := (hovered || menuOpen) && !sel && !renaming && a.ux38CanArchive(t)
		unread := a.threadUnread(id) && !ux38Archived(t) // as the counts have it (lead_unread.go)
		if !sel && a.sbGtdDropOn(row, it.sec) {
			row.Shadow(0, 0, 0, 1.5, p.Primary.Alpha(0.5))
		}
		if a.sb.mo.hl == id {
			row.Shadow(0, 0, 0, 2, p.Primary.Alpha(0.5)) // ring-2 ring-primary/50
		}
		glide, under := a.sbGlideRow(row, active && !on)
		switch {
		case on:
			row.Background(p.Primary.Alpha(0.2))
		case under: // the list's sliding selection (mg_glide.go)
		case active && !glide && w3On(): // retro themes keep their own card
			sbOnLook(row, p)
		case active && !glide:
			row.Background(mgNavHl(p))
		case active:
		case sideActive:
			sbSideOnLook(row, p)
		case hovered || menuOpen:
			row.Background(sbHoverFill(p))
		}
		row.Transition(colorFade(hoverDuration))
		tfg := p.SidebarForeground
		if active || sideActive {
			tfg = p.SidebarAccFg
		}
		row.Children(func() {
			if !it.nest.isLgLeaf && it.nest.depth > 0 {
				leadNestConnector(c, p, denH)
			}
			fold = a.sbNestChevron(c, p, id, it.nest.kids, tfg) // fork_nest.go: a source folds its forks
			m := sbThreadMeta(t)
			auto := !sel && m.AutoTodo != nil && m.GtdStatus == "todo"
			var marks []sbInk // the torch lights the row's icons with its title
			mark := func(el ui.Element, ink ui.Color) { marks = append(marks, sbInk{el, ink}) }
			autoMark := func() {
				ink := p.Primary.Alpha(0.5)
				b := ui.Box(c.Key("auto")).Shrink(0).Tooltip(i18n.T("sidebar.gtd.autoTagged", "Tagged by Alma") + ": " + m.AutoTodo.What)
				b.Children(func() {
					ui.Icon(c, sbIListTodo).Size(13, 13).TextColor(ink)
				})
				mark(b, ink)
			}
			switch {
			case sel:
				ic, col := sbISquare, p.MutedForeground
				if on {
					ic, col = luSquareCheckBig, p.Primary
				}
				box := mcIconSwap(c, "gtd-pick", ic, 13, col, 0, 0, 0)
				if !on {
					mark(box, p.MutedForeground)
				}
			case t.IsFavorited:
				ink := sbAmber.Alpha(0.5)
				star := func() { mark(ui.Icon(c, sbIStarFill).Size(13, 13).TextColor(ink).Shrink(0), ink) } // the Button's [&_svg]:size-4
				if auto {
					star()
				} else {
					sbHeadMark(c, denGap, star)
				}
			}
			if auto {
				autoMark()
			}
			if renaming {
				a.sbRenameInput(c, p, id, title, p.Foreground)
			} else {
				wt, tfg := a.sbTitleFace(p, id, active || sideActive, unread, tfg)
				tt := ui.Text(c, title).Grow(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").
					FontSize(mgText).LineHeight(lhSm).FontWeight(wt).TextColor(tfg)
				lit := a.sbLamp(c, p, row, tt, id, tfg, active || sideActive || on || menuOpen) // sidebar_lamp.go
				lit.lightAll(marks...)
				a.gwcRedact(tt, tfg, gwcBar)
				if tag, ok := a.sbProjectTag(c, p, t); ok && (a.sbBusy(id) || unread && !canArchive) {
					tag.MarginEnd(9.75) // clear of the spinner/dot at the row's end
				}
				lit.lightAll(a.sbDraftPen(c, p, id, 12))
			}
			if canArchive {
				// The title's line height: the 22px button must not grow the row under the pointer.
				ui.Row(c.Key("end")).Shrink(0).Height(16.25).AlignItems(ui.Center).Children(func() {
					a.sbArchiveButton(c, p, t) // ux38_archive.go
				})
			}
		})
		switch {
		case a.sbBusy(id):
			ui.Row(c).Absolute().Right(sbHeadEnd).Top(0).Bottom(0).AlignItems(ui.Center).PassThrough().Children(func() {
				p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs)
			})
		case unread && !canArchive:
			ui.Row(c).Absolute().Right(sbHeadEnd).Top(0).Bottom(0).AlignItems(ui.Center).PassThrough().Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(a.ux26DotColor(p, id)).Tooltip(a.ux26DotTip(id))
			})
		}
		if renaming || fold {
			return
		}
		if row.RightClicked() {
			b := row.Bounds()
			x, y, _ := row.PointerPosition()
			a.sbOpenMenu(id, b.X+x, b.Y+y)
			if a.sb.menu != nil {
				a.sb.menu.inst = it.key
			}
		}
		slid := a.ux21Shifted(c, row, &a.sb.gtdList, fmt.Sprint(it.key)) // ux21_shift.go
		if row.Clicked() && !slid {
			if sel {
				a.sbPick(c, row, id, it.key, func(yield func(any, string) bool) {
					for _, r := range a.sb.gtdItems {
						if r.kind == sbGKRow && r.ti < len(a.threads) && !yield(r.key, a.threads[r.ti].ID) {
							return
						}
					}
				})
			} else if !a.sbClickSelects(c, row, id, it.key) && a.current != id {
				a.ux21OpenRow(id)
			}
		}
		if !sel && !slid && row.DoubleClicked() {
			a.renaming, a.renameText = id, title
		}
	})
}

// sbGtdDropOn makes a status or label section's header, or a row in it,
// take a conversation dragged from the list: on a status it moves there
// (Inbox to To Do or Done), on a label it gets the label (Discord:
// starryard). It reports one hovering that the drop would change.
func (a *App) sbGtdDropOn(el ui.Element, sec string) bool {
	status, isStatus := strings.CutPrefix(sec, "status-")
	label, isLabel := strings.CutPrefix(sec, "label-")
	if !isStatus && !isLabel {
		return false
	}
	changes := func(d cvSplitDrag) bool {
		t := a.threadByID(d.ThreadID)
		if t == nil {
			return false
		}
		m := sbThreadMeta(t)
		if isStatus {
			return m.GtdStatus != status && (status != "archived" || !a.ux38AllWorking([]string{t.ID}))
		}
		for _, l := range m.LabelIDs {
			if l == label {
				return false
			}
		}
		return true
	}
	if d, ok := ui.Drop[cvSplitDrag](el); ok && changes(d) {
		if isStatus {
			a.sbSetStatus([]string{d.ThreadID}, status)
		} else {
			a.sbToggleLabel([]string{d.ThreadID}, label)
		}
		return false
	}
	d, over := ui.DragOver[cvSplitDrag](el)
	return over && changes(d)
}

// sbSetStatus moves threads to a status; from the batch menu it also
// leaves Select Mode. Lead parents are processed before their Lead children
// so batch moves to done/archived cascade cleanly without redundant PUTs.
func (a *App) sbSetStatus(ids []string, status string) {
	ordered := ids
	if len(ids) > 1 && (status == "done" || status == "archived") {
		leadParents := a.sbLeadParentMap()
		inBatch := make(map[string]bool, len(ids))
		for _, id := range ids {
			inBatch[id] = true
		}
		ordered = make([]string, 0, len(ids))
		var kids []string
		for _, id := range ids {
			if pid := leadParents[id]; pid != "" && inBatch[pid] {
				kids = append(kids, id)
			} else {
				ordered = append(ordered, id)
			}
		}
		ordered = append(ordered, kids...)
	}
	var held map[string]bool
	if status == "archived" {
		held = a.ux38Held()
	}
	for _, id := range ordered {
		t := a.threadByID(id)
		if t == nil {
			continue
		}
		prev := sbThreadMeta(t).GtdStatus
		if prev == status || status == "archived" && (a.sbBusy(id) || held[id]) {
			continue
		}
		fields := map[string]any{"gtdStatus": status}
		switch {
		case status == "archived":
			fields["archivedFrom"] = prev
		case prev == "archived":
			fields["archivedFrom"] = nil
		}
		a.sbPatchMeta(id, fields)
	}
	if len(ids) > 1 || (a.selectMode && len(ids) == 1 && a.selected[ids[0]]) {
		a.sbLeaveSelect()
	}
}

// sbToggleLabel toggles a label on each thread on its own.
func (a *App) sbToggleLabel(ids []string, labelID string) {
	for _, id := range ids {
		t := a.threadByID(id)
		if t == nil {
			continue
		}
		cur := sbThreadMeta(t).LabelIDs
		next := make([]string, 0, len(cur)+1)
		had := false
		for _, l := range cur {
			if l == labelID {
				had = true
				continue
			}
			next = append(next, l)
		}
		if !had {
			next = append(next, labelID)
		}
		a.sbPatchMeta(id, map[string]any{"labelIds": next})
	}
}

// sbLabelItem is a label menu item: the color dot and the name.
func (a *App) sbLabelItem(c *ui.Context, p *theme.Palette, lb api.UISThreadLabel, trailing func()) ui.Element {
	b := ui.ButtonBase(c.Key(lb.ID)).MinHeight(26).Radius(radiusSm).Padding(4.875, 6.5).Gap(6.5).AlignItems(ui.Center).Label(lb.Name).Margin(0, 0, 1.625, 0).FocusRing(false)
	if b.Hovered() || b.FocusVisible() {
		b.Background(p.Muted)
	}
	return b.Children(func() {
		ui.Box(c).Size(9.75, 9.75).Radius(4.875).Background(ui.Hex(lb.Color)).Shrink(0)
		ui.Text(c, lb.Name).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).NoWrap()
		if trailing != nil {
			trailing()
		}
	})
}

// sbBatchMenuItems is the menu over a picked row (or Batch Actions):
// Move to Status, Toggle Label, summarize, Delete Selected.
func (a *App) sbBatchMenuItems(c *ui.Context, p *theme.Palette, item func(key string, icon *ui.SVG, iconFg ui.Color, label string, fg ui.Color) bool, sub func(key string, icon *ui.SVG, label string), close func()) {
	s := &a.sb
	sub("bstatus", sbIListTodo, i18n.T("sidebar.gtd.moveToStatus", "Move to Status"))
	if len(s.lp.labels.list) > 0 {
		sub("blabels", sbITag, i18n.T("sidebar.gtd.toggleLabel", "Toggle Label"))
	}
	// Move to project: sidebar_move.go; New project… even with none yet.
	sub("bmove", luFolderInput, mvLabel())
	sub("bgroup", luLayers, i18n.T("sidebar.groups.group", "Group")) // sb_groups.go
	if ids := a.sbSelectedIDs(); len(ids) > 0 {
		if item("bfav", luStar, p.Foreground, sbSelFavLabel(a.sbAllFavorited(ids)), p.Foreground) {
			a.sbFavoriteSelected(ids)
			close()
		}
		on := a.ux36AllUnread(ids)
		if item("bunread", luMailDot, p.Foreground, ux36Label(on, len(ids)), p.Foreground) { // ux36_mark_unread.go
			a.ux36SetUnread(ids, !on)
			close()
		}
		if a.ux38CanArchiveAny(ids) &&
			item("barchive", sbIArchive, p.Foreground, i18n.T("sidebar.contextMenu.archiveSelected", "Archive Selected", "count", len(ids)), p.Foreground) {
			a.ux38ArchiveSelected(ids)
			close()
		}
	}
	menuSeparator(c, p)
	if !s.menuShown.footer {
		if item("bsumm", sbICompass, p.Foreground, i18n.T("sidebar.gtd.summarizeSelected", "Have Alma read the selected"), p.Foreground) {
			a.sbSummarize(a.sbSelectedIDs())
			close()
		}
		menuSeparator(c, p)
	}
	label := i18n.T("sidebar.gtd.deleteSelected", "Delete Selected", "count", len(a.sbSelectedIDs()))
	if sbMenuItem(c, p, "bdel", luTrash2, p.Destructive, label, p.Destructive, nil).Margin(0).Clicked() && s.menu != nil {
		s.batch = true
		close()
	}
}

// sbGtdMenu is a label header's menu (Rename, Delete) or the Labels
// section's (Add Label).
func (a *App) sbGtdMenu(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	open := s.gtdMenu != nil
	if open {
		s.gtdMenuLast = *s.gtdMenu
	}
	if !s.gtdMenuPres.shown(open) {
		return
	}
	m := s.gtdMenuLast
	const w = 156
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "sb-gtd-menu", p, w)
		x, y, dx := mrCtxPosC(c, m.x, m.y, w, panel.LayoutBounds().H) // mr_ctxmenu.go: Radix flip
		panel.Absolute().Left(x).Top(y)
		s.gtdMenuPres.radix(panel, open, dx, 0, .5, .5)
		panel.Children(func() {
			l := &s.lp.labels
			if m.labelID == "" {
				if sbMenuItem(c, p, "add", sbITag, p.Foreground, i18n.T("sidebar.gtd.addLabel", "Add label"), p.Foreground, nil).Margin(0).Clicked() && open {
					a.uiSOpenLabelDialog(l, nil)
					s.gtdMenu = nil
				}
				return
			}
			var lb *api.UISThreadLabel
			for i := range l.list {
				if l.list[i].ID == m.labelID {
					cp := l.list[i]
					lb = &cp
				}
			}
			if lb == nil {
				s.gtdMenu = nil
				return
			}
			if sbMenuItem(c, p, "ren", luPencil, p.Foreground, i18n.T("sidebar.gtd.renameLabel", "Rename Label"), p.Foreground, nil).Clicked() && open {
				a.uiSOpenLabelDialog(l, lb)
				s.gtdMenu = nil
			}
			menuSeparator(c, p)
			if sbMenuItem(c, p, "del", luTrash2, p.Destructive, i18n.T("sidebar.gtd.deleteLabel", "Delete label"), p.Destructive, nil).Margin(0).Clicked() && open {
				l.del, l.delShow = lb, true
				fa1GTDLabelDel(l, lb) // fa1_gtdlabel.go: the sidebar.gtd wording
				s.gtdMenu = nil
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			s.gtdMenu = nil
		}
	})
}

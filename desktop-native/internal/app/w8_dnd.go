package app

// Drag and drop parity (w8), lib/references/dragDrop.ts and the zones
// that take its drags:
//
//   - every sidebar thread row (Sidebar, GTDSidebar, ProjectSidebar's
//     pinned and project rows) and every reference chip in a message is a
//     reference drag source (threadDragProps / referenceDragProps). The
//     copy that follows the pointer is the row itself, as the browser's
//     default drag image is;
//   - a conversation pane's edge opens a dragged thread as a split
//     (cvSplitDropTarget, chatview_split.go); the composer (nested zone,
//     Chat.tsx) and the whole new-chat page (Main.tsx) turn a dropped
//     reference into an @ mention (useReferenceDropZone), the form's
//     border going border-primary while one is over it;
//   - a project's "+" drags a new conversation (newThreadDragProps) with
//     setProjectDragImage's chip (the project's glyph and name) under the
//     pointer at (12, h/2); only a pane's edge takes it;
//   - a project header drags to reorder the projects, the dragged one at
//     opacity-40, the order persisted to ui.projectSidebarOrder on drop
//     when it changed (finalizeProjectDrag);
//   - folders dropped anywhere on the Project sidebar are added as
//     projects (T3Code #35202), an overlay saying so while files are over.

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w8State is the window's w8 state.
type w8State struct {
	pal *theme.Palette

	// threads whose unread mark is a failed reply's (ux26_failbadge.go)
	failed map[string]bool
	// threads the user explicitly marked unread (ux36_mark_unread.go);
	// preserved even for Lead child sessions when showLeadChildrenInUnread is off.
	manualUnread map[string]bool

	// the new-chat page has a reference over it (Main.tsx referenceDropActive)
	homeOver bool
	// a reference chip dragging: its copy's place and its press offset
	chipLive           bool
	chipURI, chipLabel string
	chipX, chipY       float32
	chipOffX, chipOffY float32

	// the composer form's last bounds (where a drop lands; the e2e reads it)
	formR ui.Rect

	// the "+" press point on its button, for the drag chip
	plusX, plusY float32

	// project reorder (ProjectSidebar.tsx): the order at drag start, the
	// live local order, the dragged group id
	projInitial []string
	projLocal   []string
	projDragged string
	// projOver is the header the dragged one last swapped with, held while
	// the pointer stays on it: the swap moves that header, and when it lands
	// under the pointer again a second swap would undo the first, then a third
	// redo it — the two traded places every frame (Discord: Been).
	// projSawOver: a header other than the dragged one was under the pointer
	// this frame (w8ProjDragTick lets projOver go on a frame with none).
	projOver    string
	projSawOver bool

	// unread (w8_shell.go)
	unreadLoaded   bool
	unreadSaved    [2]uint64
	focused        bool
	focusSeen      bool
	leadUnreadSeen bool
	leadUnreadShow bool

	// activate (w8_shell.go): the routed thread and split version last
	// seen, and the conversations activated for them
	actCur string
	actVer int
	actIDs []string

	// the Project sidebar's folder-drop overlay (w8ProjDropOverlay)
	projDrop presence
}

var w8States = map[*App]*w8State{}

func (a *App) w8() *w8State {
	st := w8States[a]
	if st == nil {
		st = &w8State{}
		w8States[a] = st
	}
	return st
}

// w8ProjDrag is a project header dragged to reorder (its group id).
type w8ProjDrag struct{ id string }

// ---- thread rows and chips as reference drag sources ----

// w8ThreadDrag makes a sidebar thread row drag its thread (threadDragProps):
// to a pane's edge for a split, to a composer for an @ mention.
func (a *App) w8ThreadDrag(row ui.Element, id, title string) {
	if id == "" {
		return
	}
	row.Drag(cvSplitDrag{ThreadID: id, URI: "alma://thread/" + id, Kind: "thread", Label: title})
}

// w8ChipDrag makes a reference chip in a message drag its reference
// (ReferenceChip's referenceDragProps). The chip is an inline link painted
// by the text around it, which the drag's own copy cannot show, so while
// it drags w8DragLayer paints the chip under the pointer, held where it
// was pressed, at the copy's .75. The hover card stays shut meanwhile.
func (a *App) w8ChipDrag(l ui.Element, uri, label string) {
	ref, ok := srcParseRef(uri)
	if !ok {
		return
	}
	d := cvSplitDrag{URI: uri, Kind: ref.kind, Label: label}
	if ref.kind == "thread" {
		d.ThreadID = ref.id
	}
	l.Drag(d)
	st := a.w8()
	r := l.Bounds()
	px, py, _ := l.PointerPosition()
	if !l.Dragging() {
		if l.Pressed() {
			st.chipOffX, st.chipOffY = px, py
			fa1ChipPress(uri, r.X+px, r.Y+py)
		}
		return
	}
	rc := &a.srcS().ref
	rc.open, rc.hotDest = false, ""
	st.chipLive, st.chipURI, st.chipLabel = true, uri, label
	st.chipX, st.chipY = r.X+px-st.chipOffX, r.Y+py-st.chipOffY
}

// w8DragLayer paints a dragged chip's copy over the window (the root's
// last overlay).
func (a *App) w8DragLayer(c *ui.Context) {
	st := a.w8()
	if !st.chipLive || st.pal == nil {
		return
	}
	a.fa1ChipGhost(c) // fa1_dnd.go: the pressed chip's own look
}

// ---- the composer and the new-chat page as reference drop zones ----

// w8ComposerDrop makes a conversation's composer form take a dragged
// reference as an @ mention (the nested useReferenceDropZone around the
// composer), border-primary while one is over it. On the new-chat page
// the page's zone takes it (w8HomeDrop) and only the cue shows here.
func (a *App) w8ComposerDrop(p *theme.Palette, form ui.Element, key string, home, fileOver bool, text *string) {
	a.w8().formR = form.Bounds()
	if home {
		if a.w8().homeOver && !fileOver {
			form.Border(1, p.Primary)
		}
		return
	}
	if d, ok := ui.Drop[cvSplitDrag](form); ok {
		if d.URI != "" {
			a.cmpRefInsertExternal(key, d.Label, d.URI, true)
			*text = a.draft[key] // the composer writes its text back at the end
		}
		return
	}
	// A new conversation ("+") is no reference: it is taken here only so
	// nothing under the composer lights up, as before.
	if d, ok := ui.DragOver[cvSplitDrag](form); ok && d.URI != "" && !fileOver {
		form.Border(1, p.Primary)
	}
}

// w8HomeDrop makes the new-chat page take a dragged reference anywhere
// on it, landing in its composer as an @ mention (Main.tsx).
func (a *App) w8HomeDrop(page ui.Element) ui.Element {
	st := a.w8()
	st.homeOver = false
	if d, ok := ui.Drop[cvSplitDrag](page); ok {
		if d.URI != "" {
			a.cmpRefInsertExternal("", d.Label, d.URI, true)
		}
		return page
	}
	if d, ok := ui.DragOver[cvSplitDrag](page); ok && d.URI != "" {
		st.homeOver = true
	}
	return page
}

// ---- a project's "+": a new conversation dragged out ----

// w8PlusLive reports a project's "+" is dragging, so its header keeps the
// button (and the drag its source) built.
func (a *App) w8PlusLive(c *ui.Context, g *sbProjGroup) bool {
	d, ok := ui.DraggedValue[cvSplitDrag](c)
	return ok && d.NewThread && d.WorkspaceID == w8GroupWs(g)
}

func w8GroupWs(g *sbProjGroup) string {
	if g.ws != nil {
		return g.ws.ID
	}
	return ""
}

// w8PlusChip makes the header's "+" button (key "new") drag a new
// conversation in the project (newThreadDragProps). Built inside the
// button: while it drags, its icon goes and setProjectDragImage's chip
// (the project's glyph and name) shows instead, placed so the pointer
// holds it at (12, h/2); in place the button is hidden and w8PlusStay
// keeps the "+" there.
func (a *App) w8PlusChip(c *ui.Context, p *theme.Palette, b, icon ui.Element, key string, g *sbProjGroup) {
	if key != "new" {
		return
	}
	st := a.w8()
	b.Drag(cvSplitDrag{NewThread: true, WorkspaceID: w8GroupWs(g)})
	dragging := b.Dragging()
	if !dragging {
		if b.Pressed() {
			st.plusX, st.plusY, _ = b.PointerPosition()
		}
		return
	}
	icon.Opacity(0)
	b.Opacity(0)
	// fixed flex max-w-[220px] items-center gap-1.5 rounded-lg border
	// border-border/60 bg-background py-1 pr-2.5 pl-1.5 text-[12px]
	// font-medium text-foreground/85 shadow-sm
	const h = 26.5
	chip := ui.Row(c.Key("w8-plus-chip")).Absolute().PassThrough().Left(st.plusX-12).Top(st.plusY-h/2).
		Height(h).MaxWidth(220).Gap(4.875).AlignItems(ui.Center).Radius(8.125).Border(1, p.Border.Alpha(0.6)).
		Background(p.Background).Padding(3.25, 8.125, 3.25, 4.875).
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1))
	chip.Children(func() {
		tile := ui.Box(c).Size(18, 18).Radius(6).Shrink(0).Justify(ui.Center).AlignItems(ui.Center)
		tfg := p.MutedForeground.Alpha(0.8)
		if g.ws != nil {
			tile.Background(p.Foreground.Alpha(0.04)).Border(1, p.Foreground.Alpha(0.08))
		} else {
			tile.Background(p.Primary.Alpha(0.08)).Border(1, p.Primary.Alpha(0.15))
			tfg = p.Primary.Alpha(0.7)
		}
		tile.Children(func() {
			if g.emoji {
				ui.Text(c, g.glyph).FontSize(11).LineHeight(1)
			} else {
				ui.Text(c, g.glyph).FontSize(9).FontWeight(600).LineHeight(1).TextColor(tfg)
			}
		})
		ui.Text(c, g.name).Shrink(1).MaxLines(1).Ellipsis("…").FontSize(12).LineHeight(1.5).FontWeight(500).
			TextColor(p.Foreground.Alpha(0.85))
	})
}

// w8PlusStay keeps the "+" in place while the button itself (hidden
// there) is the copy following the pointer: a sibling over its spot,
// the row's last item.
func (a *App) w8PlusStay(c *ui.Context, b ui.Element, key string, icon *ui.SVG, fg ui.Color) {
	if key != "new" || !b.Dragging() {
		return
	}
	ui.Box(c.Key("w8-plus-stay")).Absolute().PassThrough().Right(0).Top(0).Size(18, 18).
		Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon).Size(12, 12).TextColor(fg)
	})
}

// ---- project reorder ----

// w8ProjHeaderDrag makes a project header (not the pinned copy over the
// list) drag to reorder the projects, and take the others' drags.
func (a *App) w8ProjHeaderDrag(h ui.Element, g *sbProjGroup) {
	if a.sb.mo.x.drawing { // the sticky copy is neither source nor target
		return
	}
	st := a.w8()
	h.Drag(w8ProjDrag{g.id})
	if h.Dragging() {
		if st.projDragged == "" {
			base := a.w8ProjCurrent()
			st.projInitial = base
			st.projLocal = append([]string(nil), base...)
			st.projDragged = g.id
		}
	}
	z5ProjDragOpacity(h, st.projDragged == g.id) // z5_projdrag.go
	if _, ok := ui.Drop[w8ProjDrag](h); ok {
		a.w8ProjFinalize()
		return
	}
	if d, ok := ui.DragOver[w8ProjDrag](h); ok && d.id != g.id && st.projDragged == d.id {
		st.projSawOver = true
		if st.projOver == g.id {
			return
		}
		st.projOver = g.id
		from, to := w8Index(st.projLocal, d.id), w8Index(st.projLocal, g.id)
		if from >= 0 && to >= 0 && from != to {
			next := append([]string(nil), st.projLocal...)
			moved := next[from]
			next = append(next[:from], next[from+1:]...)
			next = append(next[:to], append([]string{moved}, next[to:]...)...)
			st.projLocal = next
			a.sb.proj.rev++
		}
	}
}

// w8ProjCurrent is currentProjectOrderIds: the groups as listed.
func (a *App) w8ProjCurrent() []string {
	gs := a.sb.proj.groups
	out := make([]string, 0, len(gs))
	for i := range gs {
		out = append(out, gs[i].id)
	}
	return out
}

// w8ProjOrder is the live local order while a header drags, nil
// otherwise (sbProjOrder's override).
func (a *App) w8ProjOrder() []string {
	st := w8States[a]
	if st == nil || st.projDragged == "" {
		return nil
	}
	return st.projLocal
}

// w8ProjFinalize is finalizeProjectDrag: persist the order when it
// changed, then drop the local one.
func (a *App) w8ProjFinalize() {
	st := a.w8()
	if st.projDragged == "" {
		return
	}
	next := st.projLocal
	changed := strings.Join(st.projInitial, "|") != strings.Join(next, "|")
	st.projDragged, st.projInitial, st.projLocal = "", nil, nil
	st.projOver, st.projSawOver = "", false
	a.sb.proj.rev++
	if !changed {
		return
	}
	a.w8ProjSave(next)
}

// w8ProjSave persists next as ui.projectSidebarOrder.
func (a *App) w8ProjSave(next []string) {
	l := make([]any, len(next))
	for i, id := range next {
		l[i] = id
	}
	if a.rcRemote() { // the host's order (rcSaveHostUI)
		a.sbSaveUI(map[string]any{"projectSidebarOrder": l})
		return
	}
	ui0, _ := a.settingsTree["ui"].(map[string]any)
	if ui0 == nil { // persistProjectOrder: if (!settings?.ui) return
		return
	}
	ui0["projectSidebarOrder"] = l
	patch := make(map[string]any, len(ui0))
	for k, v := range ui0 {
		patch[k] = v
	}
	c := a.client
	if c == nil {
		return
	}
	go func() {
		if err := c.UpdateSettings(a.ctx, map[string]any{"ui": patch}); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// w8ProjDragTick finalizes a reorder whose drag ended off every header
// (handleProjectDragEnd), or that Escape gave up.
func (a *App) w8ProjDragTick(c *ui.Context) {
	st := a.w8()
	if st.projDragged == "" {
		return
	}
	if _, ok := ui.DraggedValue[w8ProjDrag](c); !ok {
		a.w8ProjFinalize()
		return
	}
	// The pointer left the header it swapped with (over no other header
	// last frame): moving back onto it swaps again.
	if !st.projSawOver {
		st.projOver = ""
	}
	st.projSawOver = false
}

func w8Index(l []string, s string) int {
	for i, v := range l {
		if v == s {
			return i
		}
	}
	return -1
}

// ---- folders dropped on the sidebar ----

// w8EaseOut is the strong ease-out the drop overlay fades along.
var w8EaseOut = ui.CubicBezier(.23, 1, .32, 1)

// w8ProjFolderDrop makes the Project sidebar's whole card take dropped
// folders as new projects (T3Code #35202, SidebarFolderDrop), and reports
// whether files are dragged over it.
func (a *App) w8ProjFolderDrop(e ui.Element) bool {
	if files := e.DroppedFiles(); len(files) > 0 {
		a.w8AddProjectDirs(files)
	}
	return e.FileDragOver()
}

// w8ProjDropOverlay is the card's drop highlight: inset 6, a primary ring
// over the card at 90%, the folder-plus glyph over "Drop folders to add
// projects". It fades in 150ms and out 120ms along the strong ease-out,
// and the pointer passes through it to the card that takes the drop.
func (a *App) w8ProjDropOverlay(c *ui.Context, p *theme.Palette, over bool) {
	st := a.w8()
	if !st.projDrop.shown(over) {
		return
	}
	box := ui.Column(c.Key("w8-proj-drop")).Absolute().Left(6).Top(6).Right(6).Bottom(6).
		Radius(9.75).Background(p.Card.Alpha(.9)).Border(1, p.Primary.Alpha(.7)).
		AlignItems(ui.Center).Justify(ui.Center).Gap(6.5).Padding(0, 13).PassThrough()
	d := 150 * time.Millisecond
	if !over {
		d = 120 * time.Millisecond // exits are faster
	}
	box.Opacity(st.projDrop.progress(box, over, d, w8EaseOut))
	box.Children(func() {
		ui.Icon(c, sbIFolderPlus).Size(16.25, 16.25).TextColor(p.MutedForeground)
		ui.Text(c, i18n.T("sidebar.dropFolders", "Drop folders to add projects")).
			FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).TextAlign(ui.Center)
	})
}

// w8AddProjectDirs adds each dropped folder as a project, as T3Code's
// sidebar takes several at once; a plain file is no project and is passed
// over. The toast names what was added, as the list may not show it
// where the pointer is; files alone are told only folders count.
func (a *App) w8AddProjectDirs(paths []string) {
	var names []string
	for _, p := range paths {
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			continue
		}
		a.w8AddProjectPath(p)
		names = append(names, w8ProjName(p))
	}
	if len(names) > 0 {
		a.showToast(i18n.T("sidebar.projectDropped", "Added {{name}} to Projects", "name", strings.Join(names, ", ")))
	} else if len(paths) > 0 {
		a.showToast(i18n.T("sidebar.dropFoldersOnly", "Only folders can be added as projects"))
	}
}

func w8ProjName(path string) string {
	name := filepath.Base(strings.TrimRight(path, `/\`))
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = path
	}
	return name
}

func (a *App) w8AddProjectPath(path string) {
	c := a.client
	if c == nil || path == "" {
		return
	}
	name := w8ProjName(path)
	go func() {
		ws, err := c.CreateWorkspace(a.ctx, path, name)
		if err != nil {
			if !strings.Contains(err.Error(), "already exists") {
				return // the renderer throws it to the console only
			}
			ws = nil
		}
		a.update(func() { a.sbProjectAdded(path, ws) })
	}()
}

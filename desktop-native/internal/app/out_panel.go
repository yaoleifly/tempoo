package app

// The Outputs panel, beside a chat (Alma's and a herdr agent's alike): the
// files the conversation wrote or edited, newest first and grouped by day,
// with a preview of the one picked and a way to attach it to the composer.
// Its subagents' outputs are not a second row of tabs inside the tab: a
// picker beside the one heading, there only when a subagent was started,
// shows a subagent's own files (else its answer) in the same place.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const outPanelW = 300

var outIPanel = cviPackage // matches the top bar's Outputs cube icon (Discord: 南京最清纯)

// outFile is one file the conversation wrote or edited.
type outFile struct {
	path     string // as the agent named it
	key      string // where it is, however it was named: two chats' README.md are two files
	abs      string // the file on this computer, "" when it is not here
	far      string // its path on the chat's computer, when that is another one
	rel      string // as shown: relative to the chat's folder when inside it
	at       time.Time
	add, del int
	line     int    // the first line changed
	content  string // what the last Write wrote, for the preview
	msgID    string // Alma: the message that last touched it
	written  bool
	changes  []outChange // what the chat did to it, shown once the file is gone (out_record.go)
}

// outTask is one subagent the conversation started.
type outTask struct {
	id, title, kind string
	running, failed bool
	run             bool // a run the conversation dispatched (out_runs.go), not a subagent
	at              time.Time
	open            func()
	// output reads what it made, its transcript's files kept in m; nil
	// when there is no way to.
	output func(m *outSubMemo) outTaskOut
}

// outTaskOut is a subagent's outputs, shown in place of the conversation's.
type outTaskOut struct {
	files   []outFile
	result  string // its answer, shown when it wrote no files
	loading bool   // its transcript is not in yet
}

// outSubMemo keeps the picked subagent's files, worked out again only when
// its transcript changes.
type outSubMemo struct {
	key   string
	sig   uint64
	built bool
	memo  outMemo
	links outLinkMemo
	files []outFile
}

// get is the files of key's transcript at sig, built by fill when either
// changed.
func (m *outSubMemo) get(key string, sig uint64, cwd string, local bool, fill func(col *outCollector, memo *outMemo, links *outLinkMemo)) []outFile {
	if m.built && m.key == key && m.sig == sig {
		return m.files
	}
	if m.key != key {
		*m = outSubMemo{}
	}
	col := outCollector{cwd: cwd, home: hdcHome(), far: !local}
	fill(&col, &m.memo, &m.links)
	m.memo.sweep()
	m.links.sweep()
	m.key, m.sig, m.built, m.files = key, sig, true, col.list(cwd, local)
	return m.files
}

// outCallRes is what one tool call changed.
type outCallRes struct {
	files   []hdcChangedFile
	content string // a Write's content
}

func outEval(call *herdr.ToolCall) outCallRes {
	var h hdcChanges
	h.add(call)
	r := outCallRes{files: h.files}
	if strings.EqualFold(call.Name, "write") && len(h.files) > 0 {
		r.content, _ = hdcStr(call.Input["content"])
	}
	return r
}

// outMemo keeps each call's result, so a long chat's line diffs are not
// worked out again in every frame; sig changes when the call does.
type outMemo struct {
	m    map[string]outMemoE
	seen map[string]bool
}

type outMemoE struct {
	sig int
	res outCallRes
}

func (o *outMemo) eval(key string, sig int, call func() *herdr.ToolCall) outCallRes {
	if o.m == nil {
		o.m = map[string]outMemoE{}
	}
	if o.seen == nil {
		o.seen = map[string]bool{}
	}
	o.seen[key] = true
	if e, ok := o.m[key]; ok && e.sig == sig {
		return e.res
	}
	r := outEval(call())
	o.m[key] = outMemoE{sig: sig, res: r}
	return r
}

// sweep forgets the calls not asked for since the last sweep.
func (o *outMemo) sweep() {
	for k := range o.m {
		if !o.seen[k] {
			delete(o.m, k)
		}
	}
	clear(o.seen)
}

// outCollector gathers files from tool calls and replies in conversation
// order; a file is one file however it was named (cwd, home).
type outCollector struct {
	cwd, home string
	far       bool // the chat's files are on another computer
	files     []outFile
	at        map[string]int
}

// slot is path's entry, made when it is new.
func (o *outCollector) slot(path string) (i int, isNew bool) {
	if o.at == nil {
		o.at = map[string]int{}
	}
	key := hdcResolvePath(path, o.cwd, o.home)
	if key == "" {
		key = path
	}
	i, ok := o.at[key]
	if !ok {
		i = len(o.files)
		o.at[key] = i
		o.files = append(o.files, outFile{path: path, key: key})
	}
	return i, !ok
}

// link records a file a reply linked, at t, unless a call or an earlier
// reply already did.
func (o *outCollector) link(abs string, t time.Time, msgID string) {
	if i, isNew := o.slot(abs); isNew {
		o.files[i].at, o.files[i].msgID = t, msgID
	}
}

// add records what a call changed, at t; a later call moves the file up.
func (o *outCollector) add(r outCallRes, t time.Time, msgID string) {
	for _, f := range r.files {
		i, _ := o.slot(f.path)
		x := &o.files[i]
		x.add += f.add
		x.del += f.del
		if f.line > 0 {
			x.line = f.line
		}
		if !t.IsZero() {
			x.at = t
		}
		if r.content != "" {
			x.content, x.written = r.content, true
		}
		if msgID != "" {
			x.msgID = msgID
		}
		for j, ch := range f.changes {
			x.changes = append(x.changes, outChange{ch, j == 0 && (f.made || r.content != "")})
		}
	}
}

// list is the files newest first, each resolved against cwd when local.
// Only what a person opens to read or look at is an output; source code,
// manifests and lockfiles the chat edited are its changes (the Changes
// tab), not outputs (Discord: xiaoyumuxi). Nor is one that is gone with
// nothing of it in the chat: there is nothing to open.
func (o *outCollector) list(cwd string, local bool) []outFile {
	home := hdcHome()
	out := make([]outFile, 0, len(o.files))
	for i := len(o.files) - 1; i >= 0; i-- {
		f := o.files[i]
		if !outIsDeliverable(f.path) {
			continue
		}
		f.rel = hdcRelPath(f.path, cwd)
		if local {
			if x := hdcResolvePath(f.path, cwd, home); x != "" && hdcIsFile(x) {
				f.abs = x
			} else if len(f.changes) == 0 {
				continue
			}
		} else {
			f.far = outFarPath(f.path, cwd)
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.After(out[j].at) })
	return out
}

// outCache memoizes one thread's derived outputs and subagent tasks.
type outCache struct {
	memo  outMemo
	links outLinkMemo
	built bool
	sig   uint64
	files []outFile
	tasks []outTask
}

// outPanelSt is one panel's own state.
type outPanelSt struct {
	task     string // the subagent whose outputs are shown; "" is the conversation's own
	taskPane string // split pane owning task when opened from another split pane; "" is the routed pane
	pick     bool   // the picker's menu is open
	pickP    presence
	sub      outSubMemo
	sel      string // the path of the file last opened, or moved to
	focus    string // the row the arrows moved to, focused on its next frame
	opened   string // the row last opened, and when
	openedAt time.Time
	scroll   ui.ScrollState

	// The file open in full (out_view.go); "" is the list.
	view       string  // its id
	viewFile   outFile // the file, as the chat last listed it
	viewFar    *outFar // its text or picture, read from the chat's computer
	viewAll    bool    // every change to it, not the last ones only
	record     outRecordMemo
	viewKind   int
	viewLine   int
	viewScroll ui.ScrollState
	md         markdown.Options
	mdSet      bool
	mdDark     bool
	mdBg       ui.Color

	// What was read last, and the signature of the calls it came from.
	memo     outMemo
	links    outLinkMemo
	built    bool
	sig      uint64
	files    []outFile
	tasks    []outTask
	byThread map[string]*outCache
}

func (st *outPanelSt) threadCache(threadID string) *outCache {
	if st.byThread == nil {
		st.byThread = map[string]*outCache{}
	}
	c := st.byThread[threadID]
	if c == nil {
		if len(st.byThread) >= 16 {
			clear(st.byThread)
		}
		c = &outCache{}
		st.byThread[threadID] = c
	}
	return c
}

// outOps is what the panel can do with a file.
type outOps struct {
	attach   func(f outFile) // nil when there is no composer to attach to
	reveal   func(f outFile) // nil when files are not on this computer
	download func(f outFile) // browser download when webFileUI is active

	// For a chat whose files are on another computer (outFile.far): read
	// gives one's bytes, nil when there is no way there; page shows an HTML
	// page of it in the dock's browser; open opens what the panel can't show.
	read func(ctx context.Context, path string) ([]byte, error)
	page func(path string) bool
	open func(f outFile)
}

// outPanel draws the panel's contents, filling the box it is given: one
// heading, with the picker of whose outputs beside it when there is a
// choice, over the outputs picked.
func (a *App) outPanel(c *ui.Context, p *theme.Palette, st *outPanelSt, files []outFile, tasks []outTask, ops outOps) {
	t := outPicked(st, tasks)
	if st.view != "" && t == nil {
		if i := outIndex(files, st.view); i >= 0 {
			st.viewFile = files[i]
		} else {
			st.view = "" // another chat's, or gone from this one
		}
	}
	if st.view != "" {
		a.outViewer(c, p, st, ops) // out_view.go
		return
	}
	ui.Column(c.Key("out-panel")).Grow(1).FillWidth().FillHeight().MinHeight(0).Padding(9.75, 9.75, 0, 9.75).Gap(9.75).Children(func() {
		ui.Row(c.Key("head")).FillWidth().Height(25.25).Shrink(0).AlignItems(ui.Center).Gap(6.5).Children(func() {
			ui.Text(c, i18n.T("outputs.title", "Outputs")).Grow(1).Shrink(1).MinWidth(0).Padding(0, 0, 0, 6.5).
				FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).SingleLine().Ellipsis("…").TextAlign(ui.Start)
			if outPickerShown(tasks) {
				a.outPicker(c, p, st, tasks, t)
			}
		})
		if t == nil {
			a.outFiles(c, p, st, files, ops)
			return
		}
		a.outTaskOutputs(c, p, st, t, ops)
	})
}

// outPickerShown: the picker is there only when there is more than one
// output to choose from, the conversation's own and a subagent's.
func outPickerShown(tasks []outTask) bool { return len(tasks) > 0 }

// outPicked is the subagent whose outputs are shown; nil is the
// conversation's own (as it is once the picked one is gone).
func outPicked(st *outPanelSt, tasks []outTask) *outTask {
	if st.task == "" {
		return nil
	}
	for i := range tasks {
		if tasks[i].id == st.task {
			return &tasks[i]
		}
	}
	return nil
}

// outPicker is the heading's quiet menu button: the outputs shown, and a
// menu of the conversation's own and each subagent's.
func (a *App) outPicker(c *ui.Context, p *theme.Palette, st *outPanelSt, tasks []outTask, cur *outTask) {
	label := i18n.T("outputs.main", "Main")
	if cur != nil {
		label = cur.title
	}
	b := ui.ButtonBase(c.Key("out-pick")).Shrink(1).MinWidth(0).MaxWidth(190).Height(24).Padding(0, 4.875, 0, 6.5).Gap(4.875).
		Radius(radiusSm).AlignItems(ui.Center).Label(i18n.T("outputs.pick", "Show outputs of") + ": " + label)
	if b.Hovered() || st.pick {
		b.Background(p.Foreground.Alpha(.06))
	}
	b.Transition(colorFade(hoverDuration))
	if b.Clicked() {
		st.pick = !st.pick
	}
	b.Children(func() {
		if cur != nil {
			outTaskState(c, p, cur, 12)
		}
		ui.Text(c, label).Shrink(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
		ui.Icon(c, luChevronDown).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
	})
	hdsPopover(c, p, b, &st.pick, &st.pickP, 236, true, func() {
		pick := func(id string) {
			if st.pick {
				st.task, st.sel, st.pick = id, "", false
				if id == "" {
					st.taskPane = ""
				}
			}
		}
		if outPickItem(c.Key("main"), p, func() { ui.Icon(c, outIPanel).Size(13, 13).Shrink(0).TextColor(p.MutedForeground) },
			i18n.T("outputs.main", "Main"), cur == nil).Clicked() {
			pick("")
		}
		for _, sec := range []struct {
			run   bool
			key   string
			label string
		}{{false, "outputs.subagents", "Subagents"}, {true, "outputs.dispatched", "Dispatched runs"}} {
			head := false
			for i := range tasks {
				t := &tasks[i]
				if t.run != sec.run {
					continue
				}
				if !head {
					head = true
					hdsPopSep(c, p)
					hdsSection(c, p, i18n.T(sec.key, sec.label), 3.25)
				}
				if outPickItem(c.Key("t:"+t.id), p, func() { outTaskState(c, p, t, 13) }, t.title, cur != nil && cur.id == t.id).Clicked() {
					pick(t.id)
				}
			}
		}
	})
}

// outPickItem is hdsPopItem with a check on the one shown.
func outPickItem(c *ui.Context, p *theme.Palette, icon func(), label string, on bool) ui.Element {
	b := ui.ButtonBase(c).FillWidth().Height(26).Radius(radiusSm).Padding(0, 6.5).Gap(6.5).AlignItems(ui.Center).Label(label)
	if b.Hovered() {
		b.Background(p.Muted)
	}
	return b.Children(func() {
		icon()
		ui.Text(c, label).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
			MaxLines(1).Ellipsis("…")
		if on {
			ui.Icon(c, luCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
		}
	})
}

// outTaskState is a subagent's state: working, failed or done.
func outTaskState(c *ui.Context, p *theme.Palette, t *outTask, size float32) {
	switch {
	case t.running:
		msgSpin(c, size, p.MutedForeground)
	case t.failed:
		ui.Icon(c, luCircleX).Size(size, size).Shrink(0).TextColor(msgRed(p))
	default:
		ui.Icon(c, hdciCircleCheck).Size(size, size).Shrink(0).TextColor(msgGreen(p))
	}
}

// outTaskOutputs is the picked subagent's outputs: its files as the
// conversation's are shown, else its answer.
func (a *App) outTaskOutputs(c *ui.Context, p *theme.Palette, st *outPanelSt, t *outTask, ops outOps) {
	var out outTaskOut
	if t.output != nil {
		out = t.output(&st.sub)
	}
	working := func() {
		ui.Column(c.Key("empty")).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Gap(6.5).Padding(0, 0, 40, 0).Children(func() {
			msgSpin(c, 14, p.MutedForeground)
			ui.Text(c, i18n.T("outputs.working", "Working…")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		})
	}
	switch {
	case len(out.files) > 0:
		a.outFiles(c, p, st, out.files, ops)
	case out.loading:
		working()
	case out.result != "":
		ui.Scroll(c.Key("out-result")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&st.scroll).Children(func() {
			ui.Text(c, out.result).FillWidth().Padding(0, 6.5, 9.75, 6.5).FontSize(textSm).LineHeight(1.6).TextColor(p.Foreground).TextAlign(ui.Start)
		})
	case t.running:
		working()
	default:
		outEmpty(c, p, i18n.T("outputs.noFiles", "No files yet"))
	}
}

func outEmpty(c *ui.Context, p *theme.Palette, text string) {
	ui.Column(c.Key("empty")).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(0, 0, 40, 0).Children(func() {
		ui.Text(c, text).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
	})
}

func (a *App) outFiles(c *ui.Context, p *theme.Palette, st *outPanelSt, files []outFile, ops outOps) {
	if len(files) == 0 {
		outEmpty(c, p, i18n.T("outputs.noFiles", "No files yet"))
		return
	}
	// The list leads: a click or Enter opens a row in full, the arrows move
	// along it, and its menu holds the rest. A card with the head of the
	// picked file only took the room (Discord: xiaoyumuxi).
	now := time.Now()
	ui.Scroll(c.Key("out-files")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&st.scroll).Children(func() {
		ui.Column(c).FillWidth().Padding(0, 0, 9.75, 0).Children(func() {
			day := ""
			for i, f := range files {
				if d := outDay(f.at, now); d != day {
					day = d
					ui.Text(c.Key("day:"+d), d).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).
						Padding(9.75, 6.5, 4.875, 6.5)
				}
				switch a.outFileRow(c.Key("f:"+f.path), p, st, f, f.path == st.sel, ops) {
				case 1:
					if i+1 < len(files) {
						st.sel, st.focus = files[i+1].path, files[i+1].path
					}
				case -1:
					if i > 0 {
						st.sel, st.focus = files[i-1].path, files[i-1].path
					}
				}
			}
		})
	})
}

// outOpen opens f: in full in the panel, or as a click on its link does
// when the panel can't show it (a PDF in the dock's preview, a document in
// its app). One that is gone opens as what the chat wrote to it.
func (a *App) outOpen(st *outPanelSt, f outFile, ops outOps) {
	switch {
	case f.far != "":
		if outViewKind(f.path) == outViewNone && ops.open != nil {
			ops.open(f)
			return
		}
		st.show(f, outViewKind(f.path))
	case outIsHere(f.abs):
		if !a.outViewOpen(st, f) {
			a.hdcOpenLocalFile(f.abs, f.line, 0, 0)
		}
	case len(f.changes) > 0:
		st.show(f, outViewKind(f.path))
	default: // deleted since it was listed
		a.showToast(i18n.T("herdr.chat.fileGone", "That file isn't there anymore"))
	}
}

// outDay is the heading a file's day is listed under.
func outDay(t time.Time, now time.Time) string {
	if t.IsZero() {
		return i18n.T("outputs.earlier", "Earlier")
	}
	t = t.Local()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(today):
		return i18n.T("herdr.sidebar.today", "Today")
	case !t.Before(today.AddDate(0, 0, -1)):
		return i18n.T("herdr.sidebar.yesterday", "Yesterday")
	case t.Year() == now.Year():
		return t.Format("1/2")
	}
	return t.Format("2006/1/2")
}

// outFileRow draws one file; it gives 1 or -1 when the arrows ask for the
// next or the one before.
func (a *App) outFileRow(c *ui.Context, p *theme.Palette, st *outPanelSt, f outFile, on bool, ops outOps) (move int) {
	name := filepath.Base(f.rel)
	dir := strings.TrimSuffix(filepath.Dir(f.rel), "/")
	if dir == "." {
		dir = ""
	}
	row := ui.Row(c).FillWidth().Height(42).Radius(8).AlignItems(ui.Center).Padding(0, 4.875, 0, 0).Gap(1.625)
	row.Transition(colorFade(hoverDuration))
	acts := row.Hovered()
	row.Children(func() {
		b := ui.ButtonBase(c.Key("b")).Grow(1).MinWidth(0).FillHeight().Padding(0, 6.5).Gap(9.75).Radius(8).AlignItems(ui.Center).Label(name)
		switch {
		case on:
			row.Background(p.Foreground.Alpha(.09))
		case b.Hovered():
			row.Background(rowHover(p))
		}
		if st.focus == f.path {
			st.focus = ""
			b.Focus().ScrollIntoView()
		}
		if b.Clicked() || b.Shortcut(0, ui.KeyEnter) {
			st.sel = f.path
			// The second click of a double one would open an app twice.
			if now := c.Now(); st.opened != f.id() || now.Sub(st.openedAt) > 400*time.Millisecond {
				st.opened, st.openedAt = f.id(), now
				a.outOpen(st, f, ops)
			}
		}
		if b.Shortcut(0, ui.KeyDown) {
			move = 1
		}
		if b.Shortcut(0, ui.KeyUp) {
			move = -1
		}
		b.ContextMenu(func(m *ui.Menu) {
			if outViewKind(f.path) != outViewNone && m.Item(i18n.T("artifactsUi.preview", "Preview")).Chosen() {
				a.outOpen(st, f, ops)
			}
			if !webFileUI && f.abs != "" && m.Item(i18n.T("herdr.chat.openInEditor", "Open in editor")).Chosen() {
				a.outEditor(f)
			}
			if ops.attach != nil && m.Item(i18n.T("outputs.attach", "Attach")).Chosen() {
				ops.attach(f)
			}
			if webFileUI && ops.download != nil && f.place() != "" && m.Item(webDownloadLabel()).Chosen() {
				ops.download(f)
			}
			if !webFileUI && ops.reveal != nil && f.abs != "" && m.Item(artRevealLabel()).Chosen() {
				ops.reveal(f)
			}
		})
		b.Children(func() {
			a.outIcon(c, p, f, 29.25)
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Ellipsis("…").TextAlign(ui.Start)
				if dir != "" {
					ui.Text(c, dir).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").TextAlign(ui.Start)
				}
			})
			if acts {
				return // the actions take their place
			}
			if f.add > 0 || f.del > 0 {
				ui.Row(c).Shrink(0).Gap(4.875).Children(func() {
					if f.add > 0 {
						ui.Text(c, "+"+strconv.Itoa(f.add)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(msgGreen(p))
					}
					if f.del > 0 {
						ui.Text(c, "−"+strconv.Itoa(f.del)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(msgRed(p))
					}
				})
			}
			if !f.at.IsZero() {
				ui.Text(c, f.at.Local().Format("15:04")).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
			}
		})
		// The row's own actions, under the pointer; the rest is in its menu.
		if !acts {
			return
		}
		ghost := ghostIcon{w: 26, radius: 7, icon: 13, fg: p.MutedForeground, hoverFg: p.Foreground}
		if ops.attach != nil && ghost.build(c.Key("attach"), p, artFIPaperclip, i18n.T("outputs.attach", "Attach")).Clicked() {
			ops.attach(f)
		}
		if webFileUI && ops.download != nil && f.place() != "" {
			if ghost.build(c.Key("download"), p, apIDownload, webDownloadLabel()).Clicked() {
				ops.download(f)
			}
		} else if !webFileUI && f.abs != "" && ghost.build(c.Key("open"), p, artFICode, i18n.T("herdr.chat.openInEditor", "Open in editor")).Clicked() {
			a.outEditor(f)
		}
	})
	return move
}

// outEditor opens f in the favourite editor.
func (a *App) outEditor(f outFile) {
	edID, _ := a.edFavorite()
	if err := edOpenAt(edID, f.abs, f.line, 0); err != nil {
		a.showError(err.Error())
	}
}

// artToolActive is a tool part still running: its input streaming or
// waiting on output.
func artToolActive(state string) bool {
	return state == "input-streaming" || state == "input-available"
}

// outDeliverable are the kinds of file a person opens to read or look at:
// pages, documents, pictures, tables, media, archives.
var outDeliverable = map[string]bool{
	"html": true, "htm": true, "md": true, "markdown": true, "mdx": true, "txt": true, "rst": true, "pdf": true,
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "svg": true, "heic": true, "ico": true,
	"csv": true, "tsv": true, "xlsx": true, "xls": true, "docx": true, "doc": true, "pptx": true, "ppt": true,
	"key": true, "pages": true, "numbers": true, "epub": true, "rtf": true,
	"mp4": true, "mov": true, "webm": true, "mp3": true, "wav": true, "m4a": true,
	"zip": true, "dmg": true, "apk": true, "ipa": true,
}

// outIsDeliverable is whether path is an output rather than a change to
// the project's code.
func outIsDeliverable(path string) bool {
	return outDeliverable[strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))]
}

// outKind sorts a file into the families its badge is tinted by.
func outKind(name string) (label string, kind int) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	label = strings.ToUpper(ext)
	if len(label) > 4 {
		label = label[:4]
	}
	if label == "" {
		label = "TXT"
	}
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "heic":
		return label, 1
	case "html", "htm", "css", "scss", "vue", "svelte":
		return label, 2
	case "go", "ts", "tsx", "js", "jsx", "mjs", "py", "rs", "swift", "kt", "java", "c", "cc", "cpp", "h", "rb", "sh", "php", "lua", "zig":
		return label, 3
	case "json", "yaml", "yml", "toml", "xml", "csv", "sql", "lock":
		return label, 4
	}
	return label, 0
}

func outTint(p *theme.Palette, kind int) ui.Color {
	switch kind {
	case 1:
		return ui.Hex("#78a9a0")
	case 2:
		return ui.Hex("#bf927c")
	case 3:
		return ui.Hex("#728aaf")
	case 4:
		return ui.Hex("#c7b48b")
	}
	return p.MutedForeground
}

// outBadge is the file's type, as a tinted square with its extension.
func outBadge(c *ui.Context, p *theme.Palette, name string, size float32) {
	label, kind := outKind(name)
	tint := outTint(p, kind)
	fg := tint
	if kind == 4 && !p.Dark {
		fg = ui.Hex("#8d7156")
	}
	fs := float32(8.5)
	if len(label) > 3 {
		fs = 7.5
	}
	ui.Box(c.Key("badge")).Size(size, size).Shrink(0).Radius(7).Background(tint.Alpha(.13)).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Font(theme.FontMono).FontSize(fs).FontWeight(600).TextColor(fg)
	})
}

// ---- the preview card ----

type outImg struct {
	img   ui.ImageSource
	done  bool
	used  uint64
	app   *App
	frame uint64
}

const outImgsMax = 64

var (
	outImgsMu  sync.Mutex
	outImgs    = map[string]*outImg{}
	outImgsSeq uint64
)

// outImage is a local picture, read in the background; nil until it is.
func (a *App) outImage(abs string) ui.ImageSource {
	fi, err := os.Stat(abs)
	if err != nil || fi.Size() > 16<<20 {
		return nil
	}
	key := abs + "\x00" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	frame := a.picFrame.Load()
	outImgsMu.Lock()
	outImgsSeq++
	e := outImgs[key]
	if e == nil {
		for len(outImgs) >= outImgsMax {
			var oldestKey string
			var oldestUsed uint64
			first := true
			for k, v := range outImgs {
				if v != nil && (!v.done || (v.app != nil && picCachePinned(v.frame, v.app.picFrame.Load(), false))) {
					continue
				}
				if first || v.used < oldestUsed {
					oldestKey, oldestUsed, first = k, v.used, false
				}
			}
			if first {
				break
			}
			delete(outImgs, oldestKey)
		}
		e = &outImg{used: outImgsSeq, app: a, frame: frame}
		outImgs[key] = e
		ctx := a.ctx
		go func() {
			_, img, _, canceled := picFetchAndDecode(
				ctx,
				true,
				func() ([]byte, error) { return os.ReadFile(abs) },
				func(b []byte) (ui.ImageSource, error) {
					s, derr := ui.DecodeImage(b)
					if derr == nil {
						releaseBitmapPixels(s)
					}
					return s, derr
				},
			)
			notify := false
			outImgsMu.Lock()
			if outImgs[key] == e {
				if canceled {
					delete(outImgs, key)
				} else {
					e.img, e.done = img, true
					notify = true
				}
			}
			outImgsMu.Unlock()
			if notify {
				a.update(func() {})
			}
		}()
	} else {
		e.used = outImgsSeq
		e.app = a
		if frame > 0 {
			e.frame = frame
		}
	}
	img := e.img
	outImgsMu.Unlock()
	return img
}

// ---- herdr ----

// outSig folds a value into a running FNV-1a signature.
func outSig(h uint64, s string, n int) uint64 {
	if h == 0 {
		h = 14695981039346656037 ^ pathLateFinds.Load() // slow_paths.go
	}
	for i := 0; i < len(s); i++ {
		h = (h ^ uint64(s[i])) * 1099511628211
	}
	return (h ^ uint64(n)) * 1099511628211
}

// hdcOutSig is a herdr transcript's signature: it changes when a reply's
// text or a tool call does.
func hdcOutSig(cwd string, local bool, items []herdr.ChatItem) uint64 {
	sig := outSig(0, cwd, len(items))
	for i := range items {
		if it := &items[i]; it.Kind == herdr.KindAssistant && local {
			sig = outSig(sig, it.ID, len(it.Text))
		} else if it.Kind == herdr.KindTool && it.Tool != nil {
			n := len(it.Tool.Input) * 4
			if it.Tool.Done {
				n += 2
			}
			if it.Tool.IsError {
				n++
			}
			sig = outSig(sig, it.ID, n)
		}
	}
	return sig
}

// hdcCollect reads a herdr transcript's files into col, the chat's and a
// subagent's alike; task, when set, is told of each subagent it started.
func hdcCollect(col *outCollector, memo *outMemo, links *outLinkMemo, items []herdr.ChatItem, local bool, task func(it *herdr.ChatItem)) {
	for i := range items {
		it := &items[i]
		if it.Kind == herdr.KindAssistant && local && col.cwd != "" {
			// The files the reply links are its outputs too.
			for _, abs := range links.links(it.ID, it.Text, col.cwd, col.home) {
				col.link(abs, it.Time, "")
			}
			continue
		}
		if it.Kind != herdr.KindTool || it.Tool == nil {
			continue
		}
		t := it.Tool
		if local {
			for _, abs := range hdcSentFiles(t) { // hdc_filecards.go: `alma send file`
				col.link(abs, it.Time, "")
			}
		}
		if hdcIsSubagent(t) {
			if task != nil {
				task(it)
			}
			continue
		}
		n := len(t.Input) * 2
		if t.IsError {
			n++
		}
		col.add(memo.eval(it.ID, n, func() *herdr.ToolCall { return t }), it.Time, "")
	}
}

// hdcOutputs reads a herdr chat's files and subagents, worked out again
// only when its tool calls change.
func (a *App) hdcOutputs(ps *hdcPaneSt, items []herdr.ChatItem) ([]outFile, []outTask) {
	cwd, local := "", false
	if ps.sel != nil {
		cwd, local = ps.sel.Pane.Cwd, !ps.sel.Remote && ps.sel.Machine == "" && !webFileUI
	}
	st := &ps.out
	sig := hdcOutSig(cwd, local, items)
	if st.built && st.sig == sig {
		return st.files, st.tasks
	}
	col := outCollector{cwd: cwd, home: hdcHome()}
	var tasks []outTask
	hdcCollect(&col, &st.memo, &st.links, items, local, func(it *herdr.ChatItem) {
		t := it.Tool
		title, ok := hdcStr(t.Input["description"])
		if !ok {
			title = t.Summary
		}
		if title == "" {
			title = i18n.T("herdr.subagent.title", "Subagent")
		}
		kind, _ := hdcStr(t.Input["subagent_type"])
		running := hdcIsRunningSubagent(it)
		tasks = append(tasks, outTask{id: it.ID, title: title, kind: kind, running: running, failed: t.IsError,
			at: it.Time, open: func() { a.hdcOpenSubagent(ps, t) },
			output: func(m *outSubMemo) outTaskOut { return a.hdcSubOutputs(ps, t, running, cwd, local, m) }})
	})
	st.memo.sweep()
	st.links.sweep()
	for i, j := 0, len(tasks)-1; i < j; i, j = i+1, j-1 {
		tasks[i], tasks[j] = tasks[j], tasks[i]
	}
	st.built, st.sig, st.files, st.tasks = true, sig, col.list(cwd, local), tasks
	return st.files, st.tasks
}

// hdcOutSub is the transcript of the subagent the Outputs panel shows,
// followed every two seconds while it runs (as its dialog does).
type hdcOutSub struct {
	id       string
	phase    string // loading | ready | missing | outdated | failed
	finished bool
	items    []herdr.ChatItem
}

// hdcSubOutputs is a herdr subagent's outputs: the files its own
// transcript wrote, else its answer.
func (a *App) hdcSubOutputs(ps *hdcPaneSt, t *herdr.ToolCall, running bool, cwd string, local bool, m *outSubMemo) outTaskOut {
	sel := ps.sel
	if sel == nil || sel.Backend == nil {
		return outTaskOut{result: hdcSubResult(t)}
	}
	d := ps.outSub
	if d == nil || d.id != t.ID {
		d = &hdcOutSub{id: t.ID, phase: "loading"}
		ps.outSub = d
	}
	paneID, toolID := sel.Pane.ID, t.ID
	ps.effect("out-sub", paneID+"|"+toolID, func(ctx context.Context) {
		for ctx.Err() == nil {
			r := sel.Backend.Subagent(ctx, paneID, toolID)
			if ctx.Err() != nil {
				return
			}
			a.update(func() {
				if ps.outSub != d {
					return
				}
				switch {
				case r.Phase == "ready":
					d.items, d.finished, d.phase = r.Items, r.Finished, "ready"
				case d.phase != "ready":
					d.phase = r.Phase
				}
			})
			if r.Done || (r.Phase == "ready" && r.Finished) {
				return
			}
			if !hdcSleep(ctx, 2*time.Second) {
				return
			}
		}
	})
	files := m.get("hd:"+toolID, hdcOutSig(cwd, local, d.items), cwd, local, func(col *outCollector, memo *outMemo, links *outLinkMemo) {
		hdcCollect(col, memo, links, d.items, local, nil)
	})
	return outTaskOut{files: files, result: hdcSubResult(t), loading: d.phase == "loading"}
}

// hdcSubResult is a finished subagent's answer.
func hdcSubResult(t *herdr.ToolCall) string {
	if !t.Done || !t.HasResult {
		return ""
	}
	return strings.TrimSpace(t.Result)
}

// hdcOutSubStop stops following a subagent's transcript once the panel
// shows the chat's own outputs again.
func hdcOutSubStop(ps *hdcPaneSt) {
	if ps.outSub == nil {
		return
	}
	ps.outSub = nil
	ps.effect("out-sub", "", func(context.Context) {})
}

// outMention puts @path at the end of text, a space apart.
func outMention(text, path string) string {
	if strings.ContainsAny(path, " \t") {
		path = `"` + path + `"`
	}
	m := "@" + path + " "
	if text != "" && !strings.HasSuffix(text, " ") && !strings.HasSuffix(text, "\n") {
		m = " " + m
	}
	return text + m
}

// ---- Alma ----

// artOutSig folds a message's parts into a running signature: it changes
// when a reply's text or a tool part does.
func artOutSig(sig uint64, id string, assistant bool, parts []api.Part) uint64 {
	sig = outSig(sig, id, len(parts))
	for j := range parts {
		if pt := &parts[j]; pt.IsTool() {
			sig = outSig(sig, pt.State, len(pt.Input))
			sig = outSig(sig, "o", len(pt.Output))
		} else if pt.Type == "text" && assistant {
			sig = outSig(sig, "t", len(pt.Text))
		}
	}
	return sig
}

// artCollect reads one message's parts into col, the chat's and a
// subagent's transcript alike: keyed by key, the files credited to the
// chat's message msgID; task, when set, is told of each Task call.
func artCollect(col *outCollector, memo *outMemo, links *outLinkMemo, key, msgID string, assistant bool, parts []api.Part, at time.Time, task func(key string, pt *api.Part)) {
	for j := range parts {
		pt := &parts[j]
		if pt.Type == "text" && assistant && col.cwd != "" && !col.far {
			// The files the reply links are its outputs too.
			for _, abs := range links.links(key+"#"+strconv.Itoa(j), pt.Text, col.cwd, col.home) {
				col.link(abs, at, msgID)
			}
			continue
		}
		if !pt.IsTool() {
			continue
		}
		name := msgToolName(pt)
		callKey := pt.ToolCallID
		if callKey == "" {
			callKey = key + "#" + strconv.Itoa(j)
		}
		switch {
		case artIsSubagentCall(name, pt):
			if task != nil {
				task(callKey, pt)
			}
		case name == "Write" || name == "Edit" || name == "MultiEdit" || name == "apply_patch":
			failed := pt.State == "output-error" || pt.ErrorText != ""
			if artToolActive(pt.State) {
				continue // still streaming in
			}
			n := len(pt.Input) * 2
			if failed {
				n++
			}
			col.add(memo.eval(callKey, n, func() *herdr.ToolCall {
				return &herdr.ToolCall{Name: name, Input: msgInput(pt), IsError: failed}
			}), at, msgID)
		}
	}
}

// artIsSubagentCall is a tool call that started a subagent: Alma's Task,
// Claude Code's Agent, or a Claude Code Task run through ACP, whose part
// is named after the task's title ("tool-Explore auth code") and so is
// known only by its input's subagent_type (Discord: GuanM).
func artIsSubagentCall(name string, pt *api.Part) bool {
	switch name {
	case "Task", "Agent":
		return true
	case "Write", "Edit", "MultiEdit", "apply_patch", "Bash", "Read":
		return false
	}
	if !bytes.Contains(pt.Input, []byte(`"subagent_type"`)) {
		return false
	}
	in := msgInput(pt)
	kind, _ := in["subagent_type"].(string)
	_, hasPrompt := in["prompt"]
	return kind != "" && hasPrompt
}

// artThreadWsPath resolves threadID's workspace path for output paths,
// falling back to the dock's bound workspace path.
func (a *App) artThreadWsPath(s *artState, threadID string) string {
	if threadID != "" && threadID == s.threadID && s.wsPath != "" {
		return s.wsPath
	}
	if t := a.threadByID(threadID); t != nil {
		if wsID := artTargetWorkspace(t); wsID != "" {
			for i := range a.sb.workspaces {
				if a.sb.workspaces[i].ID == wsID && a.sb.workspaces[i].Path != "" {
					return a.sb.workspaces[i].Path
				}
			}
		}
	}
	return s.wsPath
}

// artJumpToTask jumps to a subagent's message: when threadID is already
// shown in a split pane alongside a.current, scroll that split pane in
// place without re-routing (which would close or rebind the dock).
func (a *App) artJumpToTask(threadID, messageID string) {
	if threadID != "" && messageID != "" && a.cvSplitShowsThread(threadID) {
		if ts := a.states[threadID]; ts != nil && ts.data != nil {
			for i := range ts.data.Messages {
				m := &ts.data.Messages[i]
				if m.ID == messageID || (m.SlotID != nil && *m.SlotID == messageID) {
					a.czScrollToRow(ts, i)
					return
				}
			}
		}
	}
	a.srcJumpTo(threadID, messageID)
}

// artSubagentState resolves a Task/Agent part's live running and failed status
// for the Subagents dock tab and Outputs picker, matching tkTaskBlock so
// background and async subagents do not immediately appear Completed on launch
// (Discord: tangcuyu).
func (a *App) artSubagentState(m *api.Message, pt *api.Part) (running, failed bool) {
	if artToolActive(pt.State) {
		return true, false
	}
	out := msgTaskResult(pt.Output)
	if m != nil && m.ThreadID != "" {
		a.msgSubEnsure(m.ThreadID)
	}
	if pt.ToolCallID != "" || out.taskID != "" {
		for _, r := range a.msgTaskRuns(pt.ToolCallID, out.taskID) {
			if r.streaming {
				return true, false
			}
		}
	}
	messageStreaming := m != nil && a.msgIsLive(m)
	if info := tkTaskStatusInfo(pt.Output); info != nil && tkNonTerminal(info.status) {
		if info.taskID != "" {
			live := a.tkLivePoll(info.taskID)
			if live != nil && live.task != nil {
				if tkNonTerminal(live.task.Status) {
					return true, false
				}
				return false, live.task.Status == "failed" || live.task.Status == "error"
			}
			if live == nil || !live.stopped {
				return true, false
			}
		} else if messageStreaming {
			return true, false
		}
	}
	if tkPartAsyncLaunched(pt) {
		if messageStreaming {
			a.tkNoteAsyncLive(pt.ToolCallID)
			return true, false
		}
		if pt.ToolCallID != "" {
			sr := a.tkSubRunPoll(pt.ToolCallID, msgCreatedMs(m))
			if a.tkSubRunRunning(m, pt.ToolCallID, sr, time.Now()) {
				return true, false
			}
		}
	}
	if messageStreaming && m != nil && pt.ToolCallID != "" && len(msgAcpChildren(m, pt.ToolCallID)) > 0 {
		return true, false
	}
	if pt.State == "output-error" || pt.State == "output-denied" {
		return false, true
	}
	if _, ok := tkOutputError(pt.Output); ok {
		return false, true
	}
	return false, false
}

// artOutputs reads an Alma chat's files and subagents from its tool parts,
// worked out again only when they change.
func (a *App) artOutputs(s *artState, threadID string, msgs []api.Message) ([]outFile, []outTask) {
	wsPath := a.artThreadWsPath(s, threadID)
	st := s.outputs.threadCache(threadID)
	sig := outSig(0, threadID+"\x00"+wsPath, len(msgs))
	type taskStatus struct{ running, failed bool }
	var statuses map[string]taskStatus
	for i := range msgs {
		m := &msgs[i]
		sig = artOutSig(sig, m.ID, m.Role() == "assistant", m.Message.Parts)
		for j := range m.Message.Parts {
			pt := &m.Message.Parts[j]
			if !pt.IsTool() || !artIsSubagentCall(msgToolName(pt), pt) {
				continue
			}
			callKey := pt.ToolCallID
			if callKey == "" {
				callKey = m.ID + "#" + strconv.Itoa(j)
			}
			running, failed := a.artSubagentState(m, pt)
			if statuses == nil {
				statuses = map[string]taskStatus{}
			}
			statuses[m.ID+"\x00"+callKey] = taskStatus{running: running, failed: failed}
			code := 0
			if running {
				code |= 1
			}
			if failed {
				code |= 2
			}
			sig = outSig(sig, "sub:"+callKey, code)
		}
	}
	if st.built && st.sig == sig {
		return st.files, st.tasks
	}
	local := a.artFilesHere()
	col := outCollector{cwd: wsPath, home: hdcHome(), far: !local}
	var tasks []outTask
	for i := range msgs {
		m := &msgs[i]
		at := outParseTime(m.CreatedAt)
		msgID := m.ID
		artCollect(&col, &st.memo, &st.links, m.ID, m.ID, m.Role() == "assistant", m.Message.Parts, at, func(key string, pt *api.Part) {
			in := msgInput(pt)
			title, _ := hdcStr(in["description"])
			if title == "" {
				title = i18n.T("herdr.subagent.title", "Subagent")
			}
			kind, _ := hdcStr(in["subagent_type"])
			if kind == "" {
				kind, _ = hdcStr(in["agent_id"])
			}
			callID, output := pt.ToolCallID, pt.Output
			ts := statuses[msgID+"\x00"+key]
			tasks = append(tasks, outTask{id: key, title: title, kind: kind, running: ts.running,
				failed: ts.failed, at: at, open: func() { a.artJumpToTask(threadID, msgID) },
				output: func(m *outSubMemo) outTaskOut { return a.artSubOutputs(threadID, msgID, callID, output, wsPath, at, m) }})
		})
	}
	st.memo.sweep()
	st.links.sweep()
	for i, j := 0, len(tasks)-1; i < j; i, j = i+1, j-1 {
		tasks[i], tasks[j] = tasks[j], tasks[i]
	}
	runs := outRuns(msgs)
	for i := len(runs) - 1; i >= 0; i-- { // newest first, as the subagents
		r := runs[i]
		title := r.title
		if title == "" {
			title = i18n.T("outputs.dispatched", "Dispatched runs")
		}
		tasks = append(tasks, outTask{id: "run:" + r.runID, title: title, run: true, running: outRunActive(r.status),
			failed: r.status == "failed", at: r.at, open: func() { a.openThread(r.threadID) },
			output: func(m *outSubMemo) outTaskOut { return a.artRunOutputs(r, wsPath, m) }})
	}
	st.built, st.sig, st.files, st.tasks = true, sig, col.list(wsPath, local), tasks
	return st.files, st.tasks
}

// artSubOutputs is an Alma subagent's outputs: the files its own runs
// (else the ACP calls made under it) wrote, else its answer.
func (a *App) artSubOutputs(threadID, msgID, callID string, output json.RawMessage, wsPath string, at time.Time, m *outSubMemo) outTaskOut {
	a.msgSubEnsure(threadID)
	res := msgTaskResult(output)
	type run struct {
		id    string
		parts []api.Part
	}
	var runs []run
	if callID != "" {
		for _, r := range a.msgTaskRuns(callID, res.taskID) {
			runs = append(runs, run{r.key, msgSubParts(r.acc.Msg.Message.Parts, r.streaming)})
		}
		if len(runs) == 0 && a.tk.subRuns != nil {
			if sr := a.tk.subRuns[callID]; sr != nil && sr.run != nil && len(sr.run.Parts) > 0 {
				runs = append(runs, run{"acp:" + callID, msgSubParts(sr.run.Parts, !sr.run.Finished)})
			}
		}
		if ts := a.states[threadID]; len(runs) == 0 && ts != nil && ts.data != nil {
			for i := range ts.data.Messages {
				if pm := &ts.data.Messages[i]; pm.ID == msgID {
					if kids := msgAcpChildren(pm, callID); len(kids) > 0 {
						runs = append(runs, run{"acp:" + callID, msgSubParts(kids, false)})
					}
					break
				}
			}
		}
	}
	sig := outSig(0, wsPath, len(runs))
	for _, r := range runs {
		sig = artOutSig(sig, r.id, true, r.parts)
	}
	files := m.get("alma:"+callID, sig, wsPath, a.artFilesHere(), func(col *outCollector, memo *outMemo, links *outLinkMemo) {
		for _, r := range runs {
			artCollect(col, memo, links, r.id, msgID, true, r.parts, at, nil)
		}
	})
	return outTaskOut{files: files, result: strings.TrimSpace(res.result)}
}

func outParseTime(s string) time.Time {
	if s == "" { // a message still streaming has none; a failed Parse allocates
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// artOutputsTab is the dock's Outputs tab.
func (a *App) artOutputsTab(c *ui.Context, p *theme.Palette, s *artState) {
	if s.hd {
		a.artHdOutputsTab(c, p, s)
		return
	}
	var files []outFile
	var tasks []outTask
	cur := a.artChatThread(s)
	usedSplit := false
	if s.outputs.task != "" && s.outputs.taskPane != "" && s.outputs.taskPane != cur {
		if a.cvSplitShowsThread(s.outputs.taskPane) && a.states[s.outputs.taskPane] != nil && a.states[s.outputs.taskPane].data != nil {
			sf, st := a.artOutputs(s, s.outputs.taskPane, a.states[s.outputs.taskPane].data.Messages)
			if outPicked(&s.outputs, st) != nil {
				files, tasks, usedSplit = sf, st, true
			} else {
				s.outputs.taskPane = ""
			}
		} else {
			s.outputs.taskPane = ""
		}
	}
	if !usedSplit && cur != "" && a.states[cur] != nil && a.states[cur].data != nil {
		files, tasks = a.artOutputs(s, cur, a.states[cur].data.Messages)
	}
	ui.Column(c.Key("art-outputs")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		a.outPanel(c, p, &s.outputs, files, tasks, outOps{
			attach:   func(f outFile) { a.artMentionPath(s, f.rel) },
			reveal:   func(f outFile) { a.sideReveal(a.artSide(s), f.abs) },
			download: func(f outFile) { a.webDownloadArtFile(s, f.place()) },
			read:     outReadWith(a.client),
			page:     a.artOpenAbsHTML,
			open:     func(f outFile) { a.artOpenChatFile(f.far) },
		})
	})
}

// artHdOutputsTab is the Outputs tab of a herdr chat's dock: the chat's
// files and subagents; a file goes into the chat's composer.
func (a *App) artHdOutputsTab(c *ui.Context, p *theme.Palette, s *artState) {
	var files []outFile
	var tasks []outTask
	hs := a.hdcSt()
	sel := a.hdcSelection()
	var ps *hdcPaneSt
	var routedPs *hdcPaneSt
	if sel != nil && hs.store != nil && hs.key == sel.HostID+":"+sel.Pane.ID {
		routedPs = hs.pane(sel)
		ps = routedPs
	}
	usedSplit := false
	if sel != nil && s.outputs.task != "" && s.outputs.taskPane != "" {
		cur := hdcSplitID(sel.HostID, sel.Pane.ID)
		if s.outputs.taskPane != cur {
			tree := a.hdcSplitTree(cur)
			if tree != nil && cvSplitHas(cvSplitNode{br: tree}, s.outputs.taskPane) {
				if spSel, spSt, spPs := a.hdcSplitPaneState(s.outputs.taskPane); spSel != nil && spSt != nil && spSt.store != nil && spPs != nil {
					st := spSt.store.State()
					sf, stasks := a.hdcOutputs(spPs, herdr.WithCommandEchoes(st.Items, st.Queued, spPs.echoes))
					if outPicked(&s.outputs, stasks) != nil {
						sel, hs, ps, files, tasks, usedSplit = spSel, spSt, spPs, sf, stasks, true
						if routedPs != nil && routedPs != spPs {
							hdcOutSubStop(routedPs)
						}
					} else {
						hdcOutSubStop(spPs)
						s.outputs.taskPane = ""
					}
				} else {
					s.outputs.taskPane = ""
				}
			} else {
				s.outputs.taskPane = ""
			}
		}
	}
	if !usedSplit && sel != nil && hs.store != nil && hs.key == sel.HostID+":"+sel.Pane.ID && ps != nil {
		st := hs.store.State()
		files, tasks = a.hdcOutputs(ps, herdr.WithCommandEchoes(st.Items, st.Queued, ps.echoes))
		if outPicked(&s.outputs, tasks) == nil {
			hdcOutSubStop(ps)
		}
	}
	ui.Column(c.Key("art-outputs")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ops := outOps{
			attach: func(f outFile) {
				if sel == nil || ps == nil {
					a.showError(i18n.T("herdr.dock.chatGone", "That Herdr chat is no longer open, so nothing was added."))
					return
				}
				d := hs.draft(ps.key)
				d.text = outMention(d.text, f.rel)
				d.caret, d.focus = len([]rune(d.text)), true
			},
			reveal:   func(f outFile) { a.sideReveal(a.artSide(s), f.abs) },
			download: func(f outFile) { a.webDownloadArtFile(s, f.place()) },
		}
		if sel != nil {
			a.outHdFar(s, sel, &ops)
		}
		a.outPanel(c, p, &s.outputs, files, tasks, ops)
	})
}

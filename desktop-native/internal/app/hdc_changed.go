package app

// The files a herdr agent's turn changed, as the phone shows them: a
// finished turn's footer ends with the lines it added and removed, and a
// click lists each file the turn edited or wrote with its counts, a file's
// diff a click away (every file starts folded). A file that is
// on this computer opens in the editor, at the first line the turn changed.

import (
	"hash/maphash"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcChangedFile is one file a turn changed.
type hdcChangedFile struct {
	path     string // as the agent named it
	add, del int
	line     int         // the first line changed, 0 when not known
	changes  []hdcChange // each edit, write or patch hunk, in order
	made     bool        // the first change is the file's whole text: a patch added it
}

// hdcChange is one change to a file: the text it replaced and its
// replacement (a write replaced nothing).
type hdcChange struct{ old, new string }

// hdcChanges gathers what a turn's tool calls changed, in the order they
// first touched each file.
type hdcChanges struct {
	files []hdcChangedFile
	at    map[string]int
}

func (h *hdcChanges) file(path string) *hdcChangedFile {
	if h.at == nil {
		h.at = map[string]int{}
	}
	i, ok := h.at[path]
	if !ok {
		i = len(h.files)
		h.at[path] = i
		h.files = append(h.files, hdcChangedFile{path: path})
	}
	return &h.files[i]
}

type hdcCounts struct {
	add, del int
	line     int // the first line added, 0 when none
}

var (
	hdcCountSeed = maphash.MakeSeed()
	hdcCountMu   sync.Mutex
	hdcCountKept = map[[2]uint64]hdcCounts{}
)

// hdcLineCounts is how many lines a change adds and takes away, and where it
// starts, kept by the texts' hashes: the chat asks for every change of the
// turns on show in each frame, and comparing two texts takes a table of their
// lines (postmortem/592).
func hdcLineCounts(oldS, newS string) hdcCounts {
	key := [2]uint64{maphash.String(hdcCountSeed, oldS), maphash.String(hdcCountSeed, newS)}
	hdcCountMu.Lock()
	n, ok := hdcCountKept[key]
	hdcCountMu.Unlock()
	if ok {
		return n
	}
	for _, l := range msgLineDiff(oldS, newS) {
		switch l.op {
		case '+':
			n.add++
		case '-':
			n.del++
		default:
			continue
		}
		if n.line == 0 && l.new > 0 {
			n.line = l.new
		}
	}
	hdcCountMu.Lock()
	defer hdcCountMu.Unlock()
	if len(hdcCountKept) >= 4096 {
		clear(hdcCountKept)
	}
	hdcCountKept[key] = n
	return n
}

func (h *hdcChanges) diff(path, oldS, newS string) {
	f := h.file(path)
	if oldS != "" || newS != "" {
		f.changes = append(f.changes, hdcChange{oldS, newS})
	}
	n := hdcLineCounts(oldS, newS)
	f.add, f.del = f.add+n.add, f.del+n.del
	if f.line == 0 {
		f.line = n.line
	}
}

// write records a file written whole.
func (h *hdcChanges) write(path, s string) {
	f := h.file(path)
	if s != "" {
		f.add += strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
		f.changes = append(f.changes, hdcChange{"", s})
	}
}

// add records a tool call; calls that change nothing, or failed, are not.
func (h *hdcChanges) add(t *herdr.ToolCall) {
	if t == nil || t.IsError {
		return
	}
	in := t.Input
	path := herdr.ChatFirstString("file_path", in)
	if path == "" {
		path = herdr.ChatFirstString("path", in)
	}
	switch strings.ToLower(t.Name) {
	case "edit":
		if path == "" {
			return
		}
		o, _ := hdcStr(in["old_string"])
		n, _ := hdcStr(in["new_string"])
		h.diff(path, o, n)
	case "multiedit":
		edits, _ := in["edits"].([]any)
		for _, e := range edits {
			m, _ := e.(map[string]any)
			ep := herdr.ChatFirstString("file_path", m)
			if ep == "" {
				ep = path
			}
			if ep == "" {
				continue
			}
			o, _ := hdcStr(m["old_string"])
			n, _ := hdcStr(m["new_string"])
			h.diff(ep, o, n)
		}
	case "write":
		if path == "" {
			return
		}
		s, _ := hdcStr(in["content"])
		h.write(path, s)
	case "apply_patch":
		for _, v := range in {
			if s, ok := v.(string); ok && strings.Contains(s, "*** Begin Patch") {
				h.patch(s)
			}
		}
	}
}

// patch reads a Codex patch: *** Add/Update/Delete File: headers, then
// hunks of +/- and context lines, each @@ starting the next.
func (h *hdcChanges) patch(s string) {
	var f *hdcChangedFile
	var o, n []string
	hunk := func() {
		if f != nil && (len(o) > 0 || len(n) > 0) {
			f.changes = append(f.changes, hdcChange{strings.Join(o, "\n"), strings.Join(n, "\n")})
		}
		o, n = nil, nil
	}
	defer hunk()
	for _, l := range strings.Split(s, "\n") {
		switch {
		case strings.HasPrefix(l, "*** Add File: "), strings.HasPrefix(l, "*** Update File: "), strings.HasPrefix(l, "*** Delete File: "):
			hunk()
			f = h.file(strings.TrimSpace(l[strings.Index(l, ": ")+2:]))
			f.made = f.made || strings.HasPrefix(l, "*** Add") && len(f.changes) == 0
		case strings.HasPrefix(l, "*** Move to: ") && f != nil:
			// the file's new name keeps its counts
			to := strings.TrimSpace(strings.TrimPrefix(l, "*** Move to: "))
			i := h.at[f.path]
			delete(h.at, f.path)
			f.path = to
			h.at[to] = i
		case strings.HasPrefix(l, "***"), strings.HasPrefix(l, "@@"):
			hunk()
		case f == nil:
		case strings.HasPrefix(l, "+"):
			f.add++
			n = append(n, l[1:])
		case strings.HasPrefix(l, "-"):
			f.del++
			o = append(o, l[1:])
		case strings.HasPrefix(l, " "):
			o, n = append(o, l[1:]), append(n, l[1:])
		}
	}
	if f != nil && outCut(s) {
		f.made = false // the server cut the patch short, in this file
	}
}

// hdcRelPath is path as shown: relative to the chat's folder when inside it.
func hdcRelPath(path, cwd string) string {
	if c := strings.TrimSuffix(cwd, "/"); strings.HasPrefix(c, "/") && strings.HasPrefix(path, c+"/") {
		return path[len(c)+1:] // a WSL pane's on Windows too, where it is not filepath.IsAbs
	}
	if cwd != "" && filepath.IsAbs(path) {
		if r, err := filepath.Rel(cwd, path); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return path
}

const hdcChangedFold = 6

func hdcChangedKey(ps *hdcPaneSt, id string) string { return "chg:" + ps.key + ":" + id }

func hdcChangedTotals(files []hdcChangedFile) (add, del int) {
	for _, f := range files {
		add, del = add+f.add, del+f.del
	}
	return
}

// hdcDiffStat is "+N −M", either side left out at zero.
func hdcDiffStat(c *ui.Context, p *theme.Palette, add, del int) {
	if add > 0 {
		ui.Text(c, "+"+strconv.Itoa(add)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(msgGreen(p))
	}
	if del > 0 {
		ui.Text(c, "−"+strconv.Itoa(del)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(msgRed(p))
	}
}

// hdcChangedStat is the footer's "+N −M ›": a click shows the turn's
// files under the footer, again hides them. The totals break down by kind
// on hover when more than one kind changed (ux62_change_kinds.go).
func (a *App) hdcChangedStat(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, id string, files []hdcChangedFile) {
	if len(files) == 0 {
		return
	}
	key := hdcChangedKey(ps, id)
	shown := a.hdcChangedShown[key]
	add, del := hdcChangedTotals(files)
	label := i18n.T("herdr.chat.changedFiles", "Changed files")
	b := ui.ButtonBase(c.Key("chg-stat")).Height(iconBtn).Padding(0, 4.875, 0, 6.5).Radius(radiusXl).Gap(4.875).AlignItems(ui.Center).
		Label(label + " +" + strconv.Itoa(add) + " −" + strconv.Itoa(del))
	if b.Hovered() || shown {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	if b.Clicked() {
		if a.hdcChangedShown == nil {
			a.hdcChangedShown = map[string]bool{}
		}
		a.hdcChangedShown[key] = !shown
		ps.openedAt = time.Now() // opens in place (hdcInPlaceHold)
	}
	if bd := chgSummarize(files); bd.mixed() {
		a.mrTooltip(c, p, b, key, mrTop, 0, true, func() { chgBreakdownGrid(c, p, bd, add, del) })
	}
	b.Children(func() {
		hdcDiffStat(c, p, add, del)
		ic := luChevronRight
		if shown {
			ic = luChevronDown
		}
		ui.Icon(c, ic).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
	})
}

// hdcChangedCard is the files a finished turn changed, once its footer's
// "+N −M" is clicked: each with its counts, its diff under it.
func (a *App) hdcChangedCard(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, id string, files []hdcChangedFile) {
	key := hdcChangedKey(ps, id)
	if len(files) == 0 || !a.hdcChangedShown[key] {
		return
	}
	cwd, local := "", false
	if ps.sel != nil {
		cwd, local = ps.sel.Pane.Cwd, !ps.sel.Remote
	}
	home := hdcHome()
	all := a.hdcChangedAll[key]
	shown := files
	if !all && len(files) > hdcChangedFold+1 {
		shown = files[:hdcChangedFold]
	}
	replySurface(c.Key("hdc-changed"), p).MaxWidth(760).Margin(chatTight-chatBlock, 0, 0, 0).Children(func() {
		for i, f := range shown {
			fkey := key + "|" + f.path
			open := a.hdcChangedFlip[fkey] // folded until clicked
			rel := hdcRelPath(f.path, cwd)
			dir, base := filepath.Split(rel)
			abs := ""
			if local {
				if x := hdcResolvePath(f.path, cwd, home); x != "" && hdcIsFile(x) {
					abs = x
				}
			}
			ui.Column(c.Key(i)).FillWidth().Children(func() {
				row := ui.Row(c.Key("row")).FillWidth().Height(28).Padding(0, 6.5, 0, 0).AlignItems(ui.Center)
				hovered := row.Hovered()
				if hovered {
					row.Background(rowHover(p))
				}
				row.Children(func() {
					t := ui.ButtonBase(c.Key("toggle")).Grow(1).MinWidth(0).FillHeight().Padding(0, 0, 0, 9.75).Gap(6.5).AlignItems(ui.Center).Justify(ui.Start).Label(base)
					if t.Clicked() {
						if a.hdcChangedFlip == nil {
							a.hdcChangedFlip = map[string]bool{}
						}
						a.hdcChangedFlip[fkey] = !a.hdcChangedFlip[fkey]
					}
					t.Children(func() {
						ic := luChevronRight
						if open {
							ic = luChevronDown
						}
						ui.Icon(c, ic).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
						ui.Row(c).Grow(1).MinWidth(0).Gap(6.5).AlignItems(ui.Baseline).Children(func() {
							ui.Text(c, base).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).SingleLine().Shrink(0).TextAlign(ui.Start)
							if dir != "" {
								ui.Text(c, strings.TrimSuffix(dir, "/")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).TextAlign(ui.Start)
							}
						})
						ui.Row(c).Gap(4.875).Shrink(0).MarginEnd(3.25).Children(func() { hdcDiffStat(c, p, f.add, f.del) })
					})
					if abs != "" {
						btn := ghostIcon{w: 22.75, radius: radiusMd, icon: 11.375, fg: p.MutedForeground, hoverBg: p.Muted}
						if btn.build(c.Key("open"), p, artXIExternalLink, i18n.T("herdr.chat.openInEditor", "Open in editor")).Clicked() {
							edID, _ := a.edFavorite()
							if err := edOpenAt(edID, abs, f.line, 0); err != nil {
								a.showError(err.Error())
							}
						}
					}
				})
				if open {
					ui.Column(c.Key("diffs")).FillWidth().Gap(6.5).Padding(1.625, 9.75, 6.5, 9.75).Children(func() {
						for j, ch := range f.changes {
							a.w6DiffView(c, p, fkey+"#"+strconv.Itoa(j), ch.old, ch.new, f.path, 1, true)
						}
					})
				}
			})
		}
		if len(shown) < len(files) {
			more := ui.Row(c.Key("more")).Height(26).Padding(0, 9.75).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if more.Hovered() {
				more.Background(rowHover(p))
			}
			if more.Clicked() {
				if a.hdcChangedAll == nil {
					a.hdcChangedAll = map[string]bool{}
				}
				a.hdcChangedAll[key] = true
			}
			more.Children(func() {
				ui.Text(c, i18n.T("herdr.chat.moreFiles", "{{count}} more", "count", strconv.Itoa(len(files)-len(shown)))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		}
	})
}

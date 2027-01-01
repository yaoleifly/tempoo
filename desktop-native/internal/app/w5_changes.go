package app

// The files a reply wrote or edited, after it, as one list: the file's
// whole name, its folder and the lines added and removed, each file's diff
// a click away. They were cards, whose narrow columns cut the name and the
// path off, with nothing to tell how much had changed (Discord: 帅脸锋芒).
// It is the list a herdr agent's turn has (hdc_changed.go).

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w5Change records what a finished Write or Edit changed. The hashline
// Edit carries no old text: its file is listed without counts.
func (d *msgDerived) w5Change(pt *api.Part, path string) {
	name := msgToolName(pt)
	if name == "Edit" {
		if _, o, n, _, ok := w6EditStrings(pt, name); ok {
			d.changed.diff(path, o, n)
			return
		}
	}
	if diffs := toolACPDiffs(pt.Output); len(diffs) > 0 {
		for _, df := range diffs {
			d.changed.diff(path, df.OldText, df.NewText)
		}
		return
	}
	if name == "Write" {
		if _, _, n, _, ok := w6EditStrings(pt, name); ok {
			d.changed.write(path, n)
			return
		}
	}
	d.changed.file(path)
}

// w5ResSplit parts what a reply made from what it changed: the resources
// it names and a document or two it wrote stay cards, to open, and every
// other file goes in the list of changes.
func w5ResSplit(list []msgResource) (cards, changed []msgResource) {
	for _, r := range list {
		if r.derived {
			changed = append(changed, r)
		} else {
			cards = append(cards, r)
		}
	}
	docs := len(changed) <= 2
	for _, r := range changed {
		docs = docs && !r.edited && w5ResIsDoc(r.path)
	}
	if docs {
		return list, nil
	}
	return cards, changed
}

// w5ResIsDoc reports a file made to be read or shown rather than code.
func w5ResIsDoc(path string) bool {
	switch msgFileKind(path) {
	case "artifactDocument", "document", "html", "pdf", "spreadsheet", "presentation", "image":
		return true
	}
	return false
}

// w5ChangedFiles is the listed files with what the reply changed in each,
// the calls that named one file two ways (absolute, relative) together.
func w5ChangedFiles(list []msgResource, changes []hdcChangedFile, ws string) []hdcChangedFile {
	out := make([]hdcChangedFile, len(list))
	at := make(map[string]int, len(list))
	for i, r := range list {
		out[i].path = r.path
		at[w5ResKey(r.path)] = i
	}
	for _, ch := range changes {
		abs := w5ResAbs(ch.path, ws)
		if abs == "" {
			abs = ch.path
		}
		i, ok := at[w5ResKey(abs)]
		if !ok {
			continue
		}
		f := &out[i]
		f.add, f.del = f.add+ch.add, f.del+ch.del
		if f.changes == nil {
			f.changes = ch.changes
		} else {
			f.changes = append(f.changes[:len(f.changes):len(f.changes)], ch.changes...)
		}
	}
	return out
}

// w5ChangedList draws the list: "N files changed +A −B", which folds it,
// then a row a file.
func (a *App) w5ChangedList(c *ui.Context, p *theme.Palette, id string, files []hdcChangedFile, ws string) {
	key := "res:" + id
	flip := func(m *map[string]bool, k string) {
		if *m == nil {
			*m = map[string]bool{}
		}
		(*m)[k] = !(*m)[k]
	}
	folded := a.hdcChangedShown[key] // shown from the start, unlike a turn's footer
	shown := files
	if !a.hdcChangedAll[key] && len(files) > hdcChangedFold+1 {
		shown = files[:hdcChangedFold]
	}
	replySurface(c.Key("w5changed"), p).Children(func() {
		label := msgPlural("chat.endResource.filesChanged", "{{count}} file changed", "{{count}} files changed", len(files))
		h := ui.ButtonBase(c.Key("head")).FillWidth().Height(32).Padding(0, 11.375, 0, 9.75).Gap(6.5).AlignItems(ui.Center).Justify(ui.Start).
			Label(label).Expanded(!folded)
		if h.Hovered() {
			h.Background(rowHover(p))
		}
		if h.Clicked() {
			flip(&a.hdcChangedShown, key)
		}
		h.Children(func() {
			w5ChangedChevron(c, p, !folded)
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).SingleLine().Shrink(1).MinWidth(0)
			ui.Spacer(c)
			add, del := hdcChangedTotals(files)
			ui.Row(c).Gap(4.875).Shrink(0).Children(func() { hdcDiffStat(c, p, add, del) })
		})
		if folded {
			return
		}
		ui.Box(c).FillWidth().Height(1).Background(p.Border.Alpha(.75))
		for i := range shown {
			a.w5ChangedRow(c, p, key, &shown[i], ws)
		}
		if len(shown) < len(files) {
			more := ui.ButtonBase(c.Key("more")).FillWidth().Height(28).Padding(0, 9.75).AlignItems(ui.Center).Justify(ui.Start)
			if more.Hovered() {
				more.Background(rowHover(p))
			}
			if more.Clicked() {
				flip(&a.hdcChangedAll, key)
			}
			text := i18n.T("herdr.chat.moreFiles", "{{count}} more", "count", strconv.Itoa(len(files)-len(shown)))
			more.Label(text).Children(func() {
				ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, 0, 17.875)
			})
		}
	})
}

func w5ChangedChevron(c *ui.Context, p *theme.Palette, open bool) {
	ic := luChevronRight
	if open {
		ic = luChevronDown
	}
	ui.Icon(c, ic).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
}

// w5ChangedRow is one file: a click shows its diff under it, the arrow
// opens the file, and its menu is the card's.
func (a *App) w5ChangedRow(c *ui.Context, p *theme.Palette, key string, f *hdcChangedFile, ws string) {
	fkey := key + "|" + f.path
	act := a.w5FileActsOf(c, f.path, ws)
	name := msgBasename(f.path)
	rel := f.path
	if act.inWs && act.rel != "" {
		rel = act.rel
	}
	dir := strings.TrimRight(strings.TrimSuffix(rel, name), `/\`)
	if home := hdcHome(); home != "" && filepath.IsAbs(dir) && strings.HasPrefix(dir, home) {
		dir = "~" + strings.TrimPrefix(dir, home)
	}
	diffs := len(f.changes) > 0
	open := diffs && a.hdcChangedFlip[fkey]
	ui.Column(c.Key(fkey)).FillWidth().Children(func() {
		row := ui.Row(c.Key("row")).FillWidth().Height(30).Padding(0, 6.5, 0, 0).AlignItems(ui.Center)
		if row.Hovered() {
			row.Background(rowHover(p))
		}
		row.ContextMenu(act.menu)
		row.Children(func() {
			t := ui.ButtonBase(c.Key("toggle")).Grow(1).MinWidth(0).FillHeight().Padding(0, 0, 0, 9.75).Gap(6.5).AlignItems(ui.Center).Justify(ui.Start).
				Label(name).Description(dir).Tooltip(f.path)
			if t.Clicked() {
				if diffs {
					if a.hdcChangedFlip == nil {
						a.hdcChangedFlip = map[string]bool{}
					}
					a.hdcChangedFlip[fkey] = !open
				} else {
					act.open()
				}
			}
			t.Children(func() {
				if diffs {
					w5ChangedChevron(c, p, open)
				} else {
					ui.Box(c).Size(11.375, 11.375).Shrink(0)
				}
				ui.Image(c, msgFileIcon(msgFileKind(f.path))).Size(14, 14).Shrink(0)
				ui.Row(c).Grow(1).MinWidth(0).Gap(6.5).AlignItems(ui.Baseline).Children(func() {
					// The folder gives way first; the name only past that.
					ui.Text(c, name).FontSize(12.5).LineHeight(lhXs).TextColor(p.Foreground).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextAlign(ui.Start)
					if dir != "" {
						b := ui.Box(c.Key("dir")).Shrink(1000).MinWidth(0).Clip()
						if r := b.Bounds(); r.H > 0 && r.W < 20 {
							b.Opacity(0) // room for the "…" alone
						}
						b.Children(func() {
							ui.Text(c, dir).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).TextAlign(ui.Start)
						})
					}
				})
				ui.Row(c).Gap(4.875).Shrink(0).MarginEnd(3.25).Children(func() { hdcDiffStat(c, p, f.add, f.del) })
			})
			btn := ghostIcon{w: 22.75, radius: radiusMd, icon: 13, fg: p.MutedForeground, hoverBg: p.Muted}
			if btn.build(c.Key("open"), p, msgIcArrowUpRight, i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", name)).Clicked() {
				act.open()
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

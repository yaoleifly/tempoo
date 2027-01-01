package app

// A file the Outputs panel lists that is not on this computer. An agent
// often works in a git worktree it removes when it is done, so by the time
// its files are looked at they are gone, while the chat still holds what it
// wrote: that is shown in the file's place, whole when the chat has all of
// it, else change by change (postmortem/802). A chat on another computer
// has its files read from there first.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// outChange is one change a chat made to a file; made is one that is the
// file's whole text (a Write, a file a patch added).
type outChange struct {
	hdcChange
	made bool
}

// outCut is whether the server cut s short: it sends 4000 characters of
// each text a tool was given (server-go herdrtranscript.trimInput).
func outCut(s string) bool { return strings.HasSuffix(s, "\n…") }

// outWhole is the file as the chat left it: the last time it was written
// whole, with the edits since made to it. False when the chat can't tell:
// it never wrote the file whole, a text was cut short, or an edit's place
// is not certain.
func outWhole(changes []outChange) (string, bool) {
	from := -1
	for i := range changes {
		if changes[i].made {
			from = i
		}
	}
	if from < 0 || outCut(changes[from].new) {
		return "", false
	}
	text := changes[from].new
	for _, ch := range changes[from+1:] {
		if ch.old == "" || outCut(ch.old) || outCut(ch.new) || strings.Count(text, ch.old) != 1 {
			return "", false
		}
		text = strings.Replace(text, ch.old, ch.new, 1)
	}
	return text, true
}

// outRecordMemo keeps outWhole's answer while the file's changes are the
// same.
type outRecordMemo struct {
	key  string
	text string
	ok   bool
}

func (m *outRecordMemo) whole(f *outFile) (string, bool) {
	n := len(f.changes)
	if n == 0 {
		return "", false
	}
	key := f.id() + "\x00" + strconv.Itoa(n) + "\x00" + strconv.Itoa(len(f.changes[n-1].new))
	if m.key != key {
		m.key = key
		m.text, m.ok = outWhole(f.changes)
	}
	return m.text, m.ok
}

// outRecordMax is how many of a file's changes show before all are asked
// for.
const outRecordMax = 20

// outRecord shows what the chat wrote to the file open in the panel, under
// note, which says why it is not the file itself.
func (a *App) outRecord(c *ui.Context, p *theme.Palette, st *outPanelSt, note string) {
	f := &st.viewFile
	if text, ok := st.record.whole(f); ok {
		a.outText(c, p, st, text, note)
		return
	}
	if len(f.changes) == 0 {
		outEmpty(c, p, i18n.T("herdr.chat.fileGone", "That file isn't there anymore"))
		return
	}
	from := 0
	if !st.viewAll && len(f.changes) > outRecordMax {
		from = len(f.changes) - outRecordMax
	}
	ui.Scroll(c.Key("changes")).Grow(1).FillWidth().MinHeight(0).TrackScroll(&st.viewScroll).Children(func() {
		ui.Column(c).FillWidth().Padding(11.375, 9.75).Gap(6.5).Children(func() {
			ui.Box(c.Key("head")).FillWidth().Padding(0, 3.25, 3.25, 3.25).Children(func() { outNote(c, p, note) })
			if from > 0 {
				b := ui.ButtonBase(c.Key("all")).Height(24).Padding(0, 6.5).Radius(6).AlignSelf(ui.Start).AlignItems(ui.Center)
				if b.Hovered() {
					b.Background(rowHover(p))
				}
				if b.Clicked() {
					st.viewAll = true
				}
				b.Children(func() {
					ui.Text(c, i18n.T("outputs.allChanges", "Show all {{count}} changes", "count", len(f.changes))).
						FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
			}
			for j := from; j < len(f.changes); j++ {
				ch := f.changes[j]
				a.w6DiffView(c, p, "out:"+f.id()+"#"+strconv.Itoa(j), ch.old, ch.new, f.path, 1, true)
			}
		})
	})
}

// ---- another computer's files ----

// outFarPath is where path is on the chat's computer, for a chat in cwd
// there; "" when that can't be told.
func outFarPath(path, cwd string) string {
	switch {
	case fileLinkHomeRel(path):
		if home := rcInferHome(cwd); home != "" {
			return rcJoin(home, path[1:])
		}
		return ""
	case rcIsAbs(path):
		return path
	case cwd == "":
		return ""
	}
	return rcJoin(cwd, strings.TrimPrefix(path, "./"))
}

// artFilesHere is whether an Alma chat's files are on this computer: not a
// remote chat's, nor any in a browser's window.
func (a *App) artFilesHere() bool { return !a.rcRemote() && !webFileUI }

// outReadWith reads files of cl's computer; nil without one.
func outReadWith(cl *api.Client) func(ctx context.Context, path string) ([]byte, error) {
	if cl == nil {
		return nil
	}
	return func(ctx context.Context, path string) ([]byte, error) {
		return cl.ArtFetchBytes(ctx, rcAbsURL(cl, path), rcFileMax)
	}
}

// outHdFar gives ops the way to the files of a herdr chat that is not on
// this computer.
func (a *App) outHdFar(s *artState, sel *hdcSel, ops *outOps) {
	if !sel.Remote && sel.Machine == "" && !webFileUI {
		return
	}
	cl, err := a.artHdClient(s, sel)
	if err != nil {
		return
	}
	if cl == nil {
		cl = a.client
	}
	ops.read = outReadWith(cl)
	switch {
	case sel.Machine != "": // reached through its host's hc
		ops.download = nil
		if cl != nil {
			ops.read = func(ctx context.Context, path string) ([]byte, error) {
				return cl.HerdrMachineRead(ctx, sel.Machine, path, rcFileMax)
			}
		}
		ops.open = func(f outFile) { a.hdcOpenRemoteFile(sel, f.far, f.line) }
	case sel.Remote:
		ops.page = func(path string) bool { return a.artOpenAbsHTMLOn(cl, path) }
		ops.open = func(f outFile) { a.hdcOpenRemoteFile(sel, f.far, f.line) }
	default:
		ops.page = a.artOpenAbsHTML
		ops.open = func(f outFile) { a.artOpenChatFile(f.far) }
	}
}

// outFar is a file read from the chat's computer.
type outFar struct {
	key  string // the file, and its last change: a new one reads it again
	done bool
	ok   bool
	gone bool // it is not there anymore
	text string
	img  ui.ImageSource
}

// outFarView shows the file open in the panel from the chat's computer, or
// what the chat wrote to it when it can't be read there.
func (a *App) outFarView(c *ui.Context, p *theme.Palette, st *outPanelSt, ops outOps) {
	f := &st.viewFile
	key := f.id() + "\x00" + strconv.Itoa(len(f.changes)) + "\x00" + f.at.String()
	if st.viewFar == nil || st.viewFar.key != key {
		a.outFarRead(st, key, ops)
	}
	r := st.viewFar
	switch {
	case !r.done:
		outWait(c, p)
	case r.ok && st.viewKind == outViewImage:
		outPicture(c, p, f.far, r.img, true)
	case r.ok:
		a.outText(c, p, st, r.text, "")
	case r.gone:
		a.outRecord(c, p, st, i18n.T("outputs.goneNote", "This file isn't there anymore. Below is what this chat wrote."))
	case len(f.changes) > 0:
		a.outRecord(c, p, st, i18n.T("outputs.unreachNote", "This file can't be read right now. Below is what this chat wrote."))
	default:
		outEmpty(c, p, i18n.T("artifactsUi.previewUnavailable", "Preview not available"))
	}
}

// outFarRead reads the file open in the panel in the background; what was
// read of it before shows meanwhile.
func (a *App) outFarRead(st *outPanelSt, key string, ops outOps) {
	r := &outFar{}
	if st.viewFar != nil {
		*r = *st.viewFar
	}
	r.key = key
	st.viewFar = r
	if ops.read == nil {
		r.done, r.ok = true, false
		return
	}
	read, path, kind := ops.read, st.viewFile.far, st.viewKind
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		b, err := read(ctx, path)
		got := outFar{key: key, done: true}
		var he *api.Error
		switch {
		case err != nil:
			got.gone = errors.Is(err, os.ErrNotExist) || errors.As(err, &he) && he.Status == http.StatusNotFound
		case kind == outViewImage:
			if img, err := ui.DecodeImage(b); err == nil {
				releaseBitmapPixels(img)
				got.img, got.ok = img, true
			}
		default:
			if len(b) > outFullMax {
				b = b[:outFullMax]
				for k := 0; k < 3 && !utf8.Valid(b); k++ {
					b = b[:len(b)-1] // a rune cut where it was
				}
			}
			got.text, got.ok = string(b), utf8.Valid(b)
		}
		a.update(func() {
			if st.viewFar != r {
				return
			}
			*r = got
			if got.ok && kind == outViewPage && st.view != "" && ops.page != nil && ops.page(path) {
				st.view = "" // it opened in the dock's browser
			}
		})
	}()
}

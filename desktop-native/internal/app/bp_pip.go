package app

// The PiP stack (electron/pip/pipStack.ts + pipStackHtml.ts): a frameless
// 380×250 panel, kept above the main window (bp_pip_level.go), that mirrors a browser
// tab (CapturePage frames) or the agent's computer-use desktop (the
// server's /api/pip/frame), polled every 220ms. Content-first: the frame
// fills the panel, the whole surface drags, and the controls and the
// item switcher fade in on hover only.

import (
	"encoding/base64"
	"hash/maphash"
	"image"
	_ "image/png" // CapturePage's frames
	"math"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const (
	bpPipW, bpPipH = 380, 250
	bpPipMargin    = 16
	bpPipFrameMs   = 220
)

type bpPipItem struct {
	id, kind, label string
	ws              *bpWs
	tab             *bpTab
	threadID        string // c4_pip.go: the thread a browser mirror belongs to
}

type bpPipState struct {
	win      *mygo.Window
	opening  bool
	items    []bpPipItem
	active   string
	frame    ui.ImageSource
	cursor   *[2]float64
	look     uint64      // what frame looks like (bpPipLook), to tell a still page
	still    int         // polls in a row that found the picture as it was
	px       int         // the panel's width in pixels, as last drawn
	lookPx   int         // px when frame was asked for: a wider panel needs a sharper one
	services ui.Services // the panel's window
	seq      int
	server   bool // computer-use polling started
	busy     bool
	// aboveApps is the placement win was made with (bp_pip_level.go).
	aboveApps bool
	// autoShown records that the open panel was triggered automatically by
	// browser automation rather than opened manually from the toolbar.
	autoShown bool
}

type bpPipCtlKey struct{}

func (a *App) bpPipOpen() bool {
	ps := &a.bpS().pip
	return (ps.win != nil && !ps.win.IsDestroyed()) || ps.opening
}

func (a *App) bpPipHasBrowser() bool {
	for _, it := range a.bpS().pip.items {
		if it.kind == "browser" {
			return true
		}
	}
	return false
}

// bpPipHidesTab: frames are captured from the tab's own view, so the
// dock keeps showing it.
func (a *App) bpPipHidesTab(*bpTab) bool { return false }

func (a *App) bpPipActive() *bpPipItem {
	ps := &a.bpS().pip
	for i := range ps.items {
		if ps.items[i].id == ps.active {
			return &ps.items[i]
		}
	}
	if n := len(ps.items); n > 0 {
		return &ps.items[n-1]
	}
	return nil
}

// bpPipOpenTab pushes the tab onto the stack and shows the panel.
func (a *App) bpPipOpenTab(w *bpWs, t *bpTab) {
	ps := &a.bpS().pip
	id := a.c4PipID(w, t) // c4_pip.go: one mirror per workspace
	found := false
	for i := range ps.items {
		if ps.items[i].id == id {
			found = true
		}
	}
	if !found {
		ps.items = append(ps.items, a.c4PipNewItem(id, w, t))
	}
	ps.active = id
	a.bpPipShow()
}

func (a *App) bpPipShow() {
	ps := &a.bpS().pip
	ps.frame, ps.cursor, ps.still = nil, nil, 0
	ps.seq++
	a.bzPipRefit() // bz_pip.go: a new source reshapes the panel
	if ps.win != nil {
		if !ps.win.IsDestroyed() {
			ps.win.Invalidate()
			a.bpPipPoll(ps.seq)
			return
		}
		ps.win = nil
	}
	if a.win == nil || ps.opening {
		return
	}
	ps.opening = true
	go a.win.Update(func() {
		ps.opening = false
		if len(ps.items) == 0 {
			return
		}
		// br_iab_pip.go: an automatic show never takes focus.
		quiet := brIabPipTakeQuiet()
		pb := a.bzPipBounds() // bz_pip.go: the remembered size, above the composer
		// bp_pip_level.go: above the main window only, unless the user
		// keeps it above other apps.
		ps.aboveApps = a.bpPipAboveApps()
		pl := bpPipPlacementFor(a.win, ps.aboveApps)
		win := mygo.NewWindow(mygo.WindowOptions{
			Title: "Alma PiP", Width: pb.Width, Height: pb.Height, MinWidth: bzPipMinW, MinHeight: bzPipMinH,
			X: pb.X, Y: pb.Y, Hidden: quiet,
			Frameless: true, AlwaysOnTop: pl.onTop, Parent: pl.parent, SkipTaskbar: true,
			DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true,
			BackgroundColor: "#1c1c1e",
			Vibrancy:        vbPipVibrancy(), // vb_window.go
			Content:         ui.View(a.bpPipView),
		})
		ps.win = win
		if pl.allSpaces {
			win.SetVisibleOnAllWorkspaces(true) // pipStack: on every Space
		}
		if quiet {
			win.ShowInactive()
		}
		parent, above := pl.parent, ps.aboveApps
		bpPipApplyMacWindow(win, parent, above) // bp_pip_darwin.go: Stage Manager & Spaces
		a.bzPipWatch(win)                       // bz_pip.go: save the size
		if !above && parent != nil {
			win.OnMove(func() { bpPipSyncMacAttach(win, parent, false) })
		}
		win.OnClosed(func() {
			a.update(func() {
				if ps.win == win {
					ps.win, ps.items, ps.active, ps.frame, ps.autoShown = nil, nil, "", nil, false
					ps.seq++
				}
			})
		})
		a.bpPipPoll(ps.seq)
	})
}

// bpPipClose closes the panel (the server's stack too).
func (a *App) bpPipClose() {
	ps := &a.bpS().pip
	ps.seq++
	hadComputer := false
	for _, it := range ps.items {
		if it.kind == "computer" {
			hadComputer = true
		}
	}
	ps.items, ps.active, ps.frame, ps.autoShown = nil, "", nil, false
	if ps.win != nil {
		w := ps.win
		ps.win = nil
		go w.Close()
	}
	if hadComputer && a.client != nil {
		go func() { _ = a.client.BpPipHide(a.ctx) }()
	}
}

// bpPipRetireBrowser drops every browser mirror from the PiP stack (closing
// the panel when nothing else remains).
func (a *App) bpPipRetireBrowser() {
	ps := &a.bpS().pip
	var ids []string
	for _, it := range ps.items {
		if it.kind == "browser" {
			ids = append(ids, it.id)
		}
	}
	if len(ids) == 0 {
		return
	}
	ps.autoShown = false
	for _, id := range ids {
		a.bpPipRetire(id)
	}
}

// bpPipRetire drops one item (the close button with a stack).
func (a *App) bpPipRetire(id string) {
	ps := &a.bpS().pip
	out := ps.items[:0]
	for _, it := range ps.items {
		if it.id != id {
			out = append(out, it)
		}
	}
	ps.items = out
	if len(ps.items) == 0 {
		a.bpPipClose()
		return
	}
	ps.active = ps.items[len(ps.items)-1].id
	a.bpPipShow()
}

// bpPipWait is the time to the next frame: the frame rate while the picture
// changes, down to a third of it once still frames in a row looked the
// same. The first change after a rest shows that much later, and sets the
// full rate again.
func bpPipWait(still int) time.Duration {
	return bpPipFrameMs * time.Millisecond * time.Duration(min(1+still/4, 3))
}

// bpPipPoll fetches the active item's frame for one session, bpPipWait
// apart.
func (a *App) bpPipPoll(seq int) {
	ps := &a.bpS().pip
	if ps.seq != seq || ps.win == nil || ps.busy {
		return
	}
	it := a.bpPipActive()
	if it == nil {
		return
	}
	// Neither a poll nor a frame changes anything the main window shows, so
	// they run without an update: it built the whole window twice a frame.
	next := func() {
		time.AfterFunc(bpPipWait(ps.still), func() { a.onUI(func() { a.bpPipPoll(seq) }) })
	}
	if ps.services.Occluded() { // hidden, covered or behind the lock screen
		ps.still = 0
		next()
		return
	}
	ps.busy = true
	last, px := ps.look, ps.px
	if ps.frame == nil || ps.lookPx != px {
		last = 0
	}
	// done takes the frame, or none when it looks as the last one did.
	done := func(img ui.ImageSource, look uint64, cur *[2]float64) {
		a.onUI(func() {
			ps.busy = false
			if ps.seq != seq {
				// Another item came up meanwhile, and its first poll found
				// this one busy: it starts here, or nothing polls it.
				a.bpPipPoll(ps.seq)
				return
			}
			moved := look != 0 && !bpPipSameSpot(ps.cursor, cur)
			if ps.still++; img != nil || moved || ps.frame == nil {
				ps.still = 0
			}
			if (img != nil || moved) && !a.bzPipCompleting(it.id) {
				if img != nil {
					ps.frame, ps.look, ps.lookPx = img, look, px
					a.bzPipFit(it.id, img) // bz_pip.go: the source's aspect
				}
				ps.cursor = cur
				if ps.win != nil {
					ps.win.Invalidate()
				}
			}
			next()
		})
	}
	switch it.kind {
	case "browser":
		label := it.label
		a.c4PipFollow(it) // c4_pip.go: the agent's tab, the thread title
		if it.label != label {
			ps.win.Invalidate()
		}
		if it.ws == nil || it.tab == nil || it.ws.find(it.tab.id) == nil {
			a.bzPipComplete(it.id) // bz_pip.go: the tab is gone
			ps.busy = false
			next()
			return
		}
		v := it.tab.view
		if v != nil && v.IsDestroyed() {
			a.bpRebuildTab(it.ws, it.tab)
			a.redrawAll() // the tab is the main window's too
			ps.busy = false
			next()
			return
		}
		if v == nil {
			if it.tab.url != "" && !it.tab.creating {
				a.bpEnsureView(it.ws, it.tab)
				a.redrawAll()
			}
			ps.busy = false
			next()
			return
		}
		if !bpPipCapturable(it.tab) {
			ps.busy = false
			next()
			return
		}
		go func() {
			// Pixels where the platform hands them over (macOS, Linux):
			// a PNG encoded on the main thread every frame stalled the
			// whole app on Linux while the panel was up (Discord: tangcuyu).
			// No wider than the panel: the whole page is some 20 MB a frame.
			m, err := v.CapturePageWithin(px)
			if err != nil || m == nil {
				done(nil, 0, nil)
				return
			}
			look := bpPipLook(m)
			if look == last || bpPipBlankFrame(m) {
				done(nil, 0, nil)
				return
			}
			done(ui.NewBitmapWithin(m, px), look, nil)
		}()
	default:
		if a.client == nil {
			ps.busy = false
			return
		}
		id := it.id
		go func() {
			f, err := a.client.BpPipFrame(a.ctx, id)
			var img ui.ImageSource
			var cur *[2]float64
			var look uint64
			if err == nil && f.Success && f.ImageBase64 != "" {
				look = maphash.String(bpPipSeed, f.ImageBase64)
				if look != last { // a screen at rest answers the same bytes
					if b, err := base64.StdEncoding.DecodeString(f.ImageBase64); err == nil {
						img, _ = ui.DecodeImage(b)
						releaseBitmapPixels(img)
					}
				}
				if f.Cursor != nil {
					cur = &[2]float64{f.Cursor.X, f.Cursor.Y}
				}
			}
			done(img, look, cur)
		}()
	}
}

// bpPipServerSync mirrors the server's computer-use items into the stack.
func (a *App) bpPipServerSync() {
	ps := &a.bpS().pip
	if ps.server || a.client == nil || a.win == nil {
		return
	}
	ps.server = true
	go func() {
		open := false // whether the panel was, at the last answer
		for a.ctx.Err() == nil {
			st, err := a.client.BpPipState(a.ctx)
			if err == nil && (st.Open || open) { // a closed one has nothing to mirror
				open = st.Open
				a.onUI(func() {
					if a.bpPipMerge(st) {
						a.redrawAll()
					}
				})
			}
			if open {
				time.Sleep(1500 * time.Millisecond)
			} else {
				time.Sleep(5 * time.Second)
			}
		}
	}()
}

// bpPipMerge reports whether the stack changed: the poll redraws only then.
func (a *App) bpPipMerge(st *api.BpPipState) (dirty bool) {
	ps := &a.bpS().pip
	want := map[string]api.BpPipItem{}
	if st.Open && a.settingAt("computerUsePipEnabled") != false {
		for _, it := range st.Items {
			if it.Kind == "computer" {
				want[it.ID] = it
			}
		}
	}
	changed := false
	out := ps.items[:0]
	for _, it := range ps.items {
		if it.kind == "computer" {
			if _, ok := want[it.id]; !ok {
				dirty = dirty || !a.bzPipCompleting(it.id)
				a.bzPipComplete(it.id) // bz_pip.go: it leaves after the completion effect
				out = append(out, it)
				continue
			}
			delete(want, it.id)
		}
		out = append(out, it)
	}
	ps.items = out
	for _, it := range st.Items {
		if w, ok := want[it.ID]; ok {
			ps.items = append(ps.items, bpPipItem{id: w.ID, kind: "computer", label: w.Label})
			ps.active = w.ID
			changed = true
		}
	}
	if !changed {
		return dirty
	}
	if len(ps.items) == 0 {
		if ps.win != nil {
			a.bpPipClose()
		}
		return true
	}
	a.bpPipShow()
	return true
}

// bpPipCapturable reports whether t's page gives the mirror a frame. A web
// view whose first page has not committed yet (still connecting, or a
// server that never answers) snapshots as a solid white page, and the
// panel showed a blank white window for as long as the load took (Discord:
// Lifesign); Electron's screencast sends nothing until the page paints, and
// the panel keeps "Waiting for the page…" (or the last frame) meanwhile.
func bpPipCapturable(t *bpTab) bool { return t != nil && t.view != nil && t.painted }

// bpPipBlankFrame reports whether a captured frame is one flat colour: a
// page that has committed but not painted yet, or a view WebKit is not
// rendering, snapshots solid white, and as the panel's first frame that
// was a blank white window over the desktop (Discord: Lifesign). Such a
// frame is no frame: the panel keeps the last one, or "Waiting for the
// page…". A page with anything on it differs within its first rows, so
// only a blank one is read to the end.
func bpPipBlankFrame(m image.Image) bool {
	b := m.Bounds()
	if b.Empty() {
		return true
	}
	switch p := m.(type) {
	case *image.NRGBA:
		return bpPipFlatPix(p.Pix, p.Stride, b.Dx(), b.Dy())
	case *image.RGBA:
		return bpPipFlatPix(p.Pix, p.Stride, b.Dx(), b.Dy())
	}
	r0, g0, b0, a0 := m.At(b.Min.X, b.Min.Y).RGBA()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if r, g, bb, a := m.At(x, y).RGBA(); r != r0 || g != g0 || bb != b0 || a != a0 {
				return false
			}
		}
	}
	return true
}

var bpPipSeed = maphash.MakeSeed()

// bpPipLook is the frame's pixels in one number, never 0: two frames of a
// still page have the same.
func bpPipLook(m image.Image) uint64 {
	b := m.Bounds()
	var h maphash.Hash
	h.SetSeed(bpPipSeed)
	var pix []byte
	switch p := m.(type) {
	case *image.RGBA:
		pix = p.Pix
	case *image.NRGBA:
		pix = p.Pix
	}
	if pix == nil {
		return bpPipLooks.Add(1) // a kind it can't read: always new
	}
	maphash.WriteComparable(&h, [2]int{b.Dx(), b.Dy()})
	h.Write(pix)
	return h.Sum64() | 1<<63
}

// bpPipLooks numbers the frames bpPipLook can't read, below any hash.
var bpPipLooks atomic.Uint64

func bpPipSameSpot(a, b *[2]float64) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// bpPipFlatPix is bpPipBlankFrame over 4-byte pixels.
func bpPipFlatPix(pix []byte, stride, w, h int) bool {
	if len(pix) < 4 {
		return true
	}
	for y := 0; y < h; y++ {
		row := pix[y*stride : y*stride+w*4]
		for i := 0; i < len(row); i += 4 {
			if row[i] != pix[0] || row[i+1] != pix[1] || row[i+2] != pix[2] || row[i+3] != pix[3] {
				return false
			}
		}
	}
	return true
}

// bpPipView draws the panel.
func (a *App) bpPipView(c *ui.Context) {
	ps := &a.bpS().pip
	it := a.bpPipActive()
	ps.services = c.Services()
	if w, _ := c.Size(); w > 0 {
		ps.px = int(math.Ceil(float64(w * c.DeviceScale())))
	}
	dark := ui.RGBA(28, 28, 30, 1)
	root := ui.Box(c.Key("bp-pip")).Fill().Background(vbPipBackdrop(c, dark)).Radius(10).Clip().DragWindow()
	root.ContextMenu(a.bpPipMenu) // bp_pip_level.go: hide it, or keep it above other apps
	hover := root.Hovered()
	root.Children(func() {
		if ps.frame != nil {
			a.bzPipFrame(c, ps.frame, ps.cursor, it) // bz_pip.go: top-centre, fade-in, completion
		} else {
			msg := "Nothing to show"
			if it != nil {
				msg = "Waiting for the page…"
				if it.kind == "computer" {
					msg = "Waiting for the screen…"
				}
			}
			ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, msg).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.5))
			})
		}
		// "Control fog".
		fog := ui.Row(c.Key("bp-pip-ctl")).Absolute().Top(8).Right(8).Gap(5)
		o := fog.AnimateWith(bpPipCtlKey{}, boolf(hover), 160*time.Millisecond, twEaseOut)
		fog.Opacity(o).Translate(0, -2*(1-o))
		fog.Children(func() {
			if a.bpPipBtn(c, "bp-pip-expand", bpIExpand, "Bring Alma to the front") {
				a.c4PipExpand(it) // c4_pip.go: the thread and its dock Browser
			}
			if a.bpPipBtn(c, "bp-pip-close", bpIX, "Close") {
				a.brIabPipNoteClose(it) // br_iab_pip.go
				if len(ps.items) > 1 && it != nil {
					a.bpPipRetire(it.id)
				} else {
					a.bpPipClose()
				}
			}
		})
		if len(ps.items) > 1 {
			sw := ui.Row(c.Key("bp-pip-sw")).Absolute().Left(8).Right(8).Bottom(8).Gap(4)
			sw.Opacity(o).Translate(0, 3*(1-o))
			sw.Children(func() {
				for _, x := range ps.items {
					on := it != nil && x.id == it.id
					ch := ui.ButtonBase(c.Key("bp-pip-chip-"+x.id)).Row().AlignItems(ui.Center).Gap(4).MaxWidth(148).
						Padding(3, 8).Radius(999).Tooltip(x.label)
					fg, bg := ui.RGBA(255, 255, 255, 0.72), ui.RGBA(28, 28, 30, 0.55)
					switch {
					case on:
						fg, bg = ui.RGBA(28, 28, 30, 1), ui.RGBA(255, 255, 255, 0.9)
					case ch.Hovered():
						fg, bg = ui.RGBA(255, 255, 255, 1), ui.RGBA(28, 28, 30, 0.8)
					}
					ch.Background(bg)
					ico := bpIGlobe
					if x.kind == "computer" {
						ico = bpIMonitor
					}
					ch.Children(func() {
						ui.Icon(c, ico).Size(11, 11).TextColor(fg).Shrink(0)
						ui.Text(c, x.label).FontSize(11).TextColor(fg).MaxLines(1).Ellipsis("…")
					})
					if ch.Clicked() && !on {
						id := x.id
						ps.active = id
						a.bpPipShow()
					}
				}
			})
		}
	})
}

func (a *App) bpPipBtn(c *ui.Context, key string, icon *ui.SVG, label string) bool {
	b := ui.ButtonBase(c.Key(key)).Size(24, 24).Radius(7).AlignItems(ui.Center).Justify(ui.Center).Label(label).Tooltip(label)
	bg := ui.RGBA(28, 28, 30, 0.55)
	if b.Hovered() {
		bg = ui.RGBA(28, 28, 30, 0.8)
	}
	b.Background(bg).Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(ui.RGBA(255, 255, 255, 0.9))
	})
	return b.Clicked()
}

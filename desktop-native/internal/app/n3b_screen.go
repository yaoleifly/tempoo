package app

// n3b: origin b6f940e6 / e8d91cbe / 16152213 on a herdr pane's screen: the
// terminal's cursor (a block while the screen has the keys, blinking as
// Settings → Terminal says; an outline when it doesn't), Settings →
// Terminal's face with the Nerd Fonts installed behind it, Page Up / Page
// Down paging the view, a pasted or dropped file going up with its path
// pasted, and a sidebar pick focusing the composer or the terminal
// (paneFocus.ts).

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// n3bSizeMax is setSize's ceiling (origin 24; fit keeps hdtSizeMax).
const n3bSizeMax = 24

// n3bBlinkPeriod is .herdr-cursor-blink: 1.06s step-end, the block for
// its first half, the cell's own colors for the second.
const n3bBlinkPeriod = 1060 * time.Millisecond

// MARK: - The face

// n3bFaceT is useTerminalFace: a family stack, a size, the blink.
type n3bFaceT struct {
	family string
	size   float32
	blink  bool
}

// n3bFonts is the system font list (GET /api/system/fonts), asked once,
// and the last stack made from it.
var n3bFonts struct {
	mu        sync.Mutex
	asked     bool
	installed []string
	set       string
	stack     string
	made      bool
}

func (a *App) n3bFace() n3bFaceT {
	set, _ := a.artTermSetting("fontFamily").(string)
	n3bFonts.mu.Lock()
	if !n3bFonts.asked && a.client != nil {
		n3bFonts.asked = true
		client, ctx := a.client, a.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		go func() {
			fonts, err := client.UISSystemFonts(ctx)
			if err != nil || len(fonts) == 0 {
				return
			}
			n3bFonts.mu.Lock()
			n3bFonts.installed, n3bFonts.made = fonts, false
			n3bFonts.mu.Unlock()
			a.hdtRedraw()
		}()
	}
	if !n3bFonts.made || n3bFonts.set != set {
		n3bFonts.set, n3bFonts.stack, n3bFonts.made = set, herdr.TerminalFontStack(set, n3bFonts.installed), true
	}
	family := n3bFonts.stack
	n3bFonts.mu.Unlock()
	size := float32(herdr.TerminalFontSizeDefault)
	if v, ok := a.artTermSetting("fontSize").(float64); ok && v >= 8 && v <= 24 {
		size = float32(v)
	}
	return n3bFaceT{family: family, size: size, blink: a.artTermSettingBool("cursorBlink", true)}
}

// n3bSize is fontSize: the size picked on the screen, else the face's.
func (a *App) n3bSize(s *hdtState) float32 {
	if s.size > 0 {
		return s.size
	}
	return a.n3bFace().size
}

// n3bResetSize is ⌘0: setSize(null), back to Settings → Terminal's size.
func (a *App) n3bResetSize() {
	a.hdt().size = 0
	artPrefSet(hdtPrefSize, nil)
}

// n3bRowKeyPrefix starts a shaped row's cache key with its face and size.
func n3bRowKeyPrefix(kb *strings.Builder, family string, size float32) {
	kb.WriteString(family)
	kb.WriteByte(0)
	kb.WriteString(itoa(int(math.Round(float64(size * 1000)))))
	kb.WriteByte(0)
	kb.WriteString(hdtFontGen())
	kb.WriteByte(0)
}

// n3bTerminalText is TerminalText with no size or family given: in
// Settings → Terminal's face.
func (a *App) n3bTerminalText(c *ui.Context, p *theme.Palette, text string) {
	face := a.n3bFace()
	hdtTerminalTextIn(c, p, text, face.family, face.size)
}

// MARK: - The cursor

// n3bMarked is the screen with the cursor's cell marked, when it shows and
// is on it: on the live screen, and on history whose last lines are the
// live screen as it is now (the history read is the screen with lines
// above it). History that ends otherwise has the cursor out of place, and
// goes without it. Without this, a view scrolled into history and back to
// its bottom looked like the live screen with the cursor gone (Discord:
// smithereens).
func n3bMarked(shown string, live bool, fs herdr.ScreenState) string {
	if row, col, ok := n3bCursorAt(shown, live, fs); ok {
		return herdr.WithCursor(shown, row, col)
	}
	return shown
}

// n3bCursorAt is the line of shown and the cell the cursor is on; ok is
// false when it isn't drawn.
func n3bCursorAt(shown string, live bool, fs herdr.ScreenState) (row, col int, ok bool) {
	cur := fs.Cursor
	if cur == nil || !cur.Visible || (fs.Rows > 0 && cur.Row >= fs.Rows) {
		return 0, 0, false
	}
	if live {
		return cur.Row, cur.Col, true
	}
	off, ok := n3bScreenAt(shown, fs.Text)
	return off + cur.Row, cur.Col, ok
}

// n3bScreenAt is the line of history the screen's first line is on, when
// the history's last lines are the screen's, as text (colors aside).
func n3bScreenAt(history, screen string) (int, bool) {
	if screen == "" {
		return 0, false
	}
	hl, sl := strings.Split(history, "\n"), strings.Split(screen, "\n")
	off := len(hl) - len(sl)
	if off < 0 {
		return 0, false
	}
	plain := func(s string) string { return strings.TrimRight(herdr.StripAnsi(s), " ") }
	for i, l := range sl {
		if plain(hl[off+i]) != plain(l) {
			return 0, false
		}
	}
	return off, true
}

// n3bHistoryFollows is the view in history going back to the live screen
// once the user scrolled it to its bottom and the screen changed since the
// history was read: what is at the bottom is the live screen, as a scroll
// past the end makes it. (A history read on a screen that fits lands at
// the bottom by itself; that is no scroll to the end.)
func (st *hdtScreenState) n3bHistoryFollows(fs herdr.ScreenState) {
	if st.history != nil && st.historyAtEnd && st.pinned && !st.loadingHistory && fs.Version != st.historyVer {
		st.history = nil
	}
}

// n3bScreenX is a screen's cursor blink and upload state.
type n3bScreenX struct {
	curRow     *hdtRow // the shaped row the cursor is on
	curSig     string  // z6: what that row draws, face aside (TerminalRow's key)
	curFocused bool
	blinkFrom  time.Time // the blink's start; zero: the next paint's time
	uploading  string
	uploadErr  string
}

// n3bCursorRow notes the row the cursor is on; the blink starts over when
// that row is drawn anew (TerminalRow's key changes), as a remounted
// span's animation does.
func (st *hdtScreenState) n3bCursorRow() {
	var at *hdtRow
	for _, r := range st.rows {
		for k := range r.runs {
			if r.runs[k].style.Cursor {
				at = r
				break
			}
		}
		if at != nil {
			break
		}
	}
	// z6: the key is rowSignature, which leaves the face out: a row shaped
	// again in another family or size keeps its span and its blink.
	sig := z6RowSig(at)
	if at != st.n3b.curRow && (at == nil || st.n3b.curRow == nil || sig != st.n3b.curSig) {
		st.n3b.blinkFrom = time.Time{}
	}
	st.n3b.curRow, st.n3b.curSig = at, sig
}

// n3bLook is how the cursor's cell is drawn in a paint.
type n3bLook struct {
	block, blink bool
	off          bool // the blink's second half: the cell's own colors
	st           *hdtScreenState
}

// n3bLookOf is the cursor's look: a block while the screen has the keys,
// an outline when it doesn't. A change of look starts the blink over.
func (a *App) n3bLookOf(st *hdtScreenState, face n3bFaceT) n3bLook {
	if st.focused != st.n3b.curFocused {
		st.n3b.curFocused = st.focused
		st.n3b.blinkFrom = time.Time{}
	}
	return n3bLook{block: st.focused, blink: face.blink, st: st}
}

// at is the look at the paint's time, asking for the paint at the blink's
// next step.
func (l n3bLook) at(pt *ui.Painter) n3bLook {
	if !l.block || !l.blink || l.st == nil || l.st.n3b.curRow == nil {
		return l
	}
	now := pt.Now()
	if l.st.n3b.blinkFrom.IsZero() || now.Before(l.st.n3b.blinkFrom) {
		l.st.n3b.blinkFrom = now
	}
	half := n3bBlinkPeriod / 2
	in := now.Sub(l.st.n3b.blinkFrom) % n3bBlinkPeriod
	if in < half {
		pt.After(half - in)
	} else {
		l.off = true
		pt.After(n3bBlinkPeriod - in)
	}
	return l
}

// drawn is whether the block is drawn behind the cell.
func (l n3bLook) drawn() bool { return l.block && !l.off }

// cursorText is the cursor cell's text color (no span opacity on it): the
// cell's background on the block, else its own color; the outline is a
// 1px inset ring in the cell's color, its text the cell's own color or
// def, the one the view's text inherits (origin's color: c.color).
func (l n3bLook) cursorText(pt *ui.Painter, p *theme.Palette, style herdr.AnsiStyle, def ui.Color, box ui.Rect) ui.Color {
	fg := n3bCellFg(p, style)
	switch {
	case l.drawn():
		_, bgc, _ := herdr.SpanColors(style)
		bg, _ := hdtColorOf(p, bgc, p.Background)
		return bg
	case !l.block:
		pt.Stroke(box, fg, 0, 1)
		fgc, _, _ := herdr.SpanColors(style)
		own, _ := hdtColorOf(p, fgc, def)
		return own
	}
	return fg
}

// n3bCellFg is the cell's own text color (spanColors' color, else the
// foreground): the block's color.
func n3bCellFg(p *theme.Palette, style herdr.AnsiStyle) ui.Color {
	fgc, _, _ := herdr.SpanColors(style)
	fg, _ := hdtColorOf(p, fgc, p.Foreground)
	return fg
}

// n3bClampY keeps the view in its content; a clamp the content caused can
// pin the view at the bottom, never unpin it (a scroll the user didn't make).
func (st *hdtScreenState) n3bClampY() {
	y := hdtClamp(st.scrollY, 0, st.maxY)
	if y == st.scrollY {
		return
	}
	st.scrollY = y
	st.pinned = st.pinned || st.maxY-st.scrollY < hdtPinSlack
}

// MARK: - Page Up / Page Down

// n3bPageKey is a page key the view takes (pageKeyScrollsView).
func (a *App) n3bPageKey(st *hdtScreenState, pane *hdtPane, ev ui.InputEvent) bool {
	dir := herdr.PageKeyScrollsView(hdtDOMKey(ev), st.scrollback(pane), st.history != nil || !st.pinned)
	if dir == "" {
		return false
	}
	st.n3bPageView(a, dir)
	return true
}

// n3bPageView is pageView: a screenful less two lines, into history past
// the top, back to live past the end.
func (st *hdtScreenState) n3bPageView(a *App, dir string) {
	line := st.metrics.lh
	if line <= 0 {
		line = a.n3bSize(a.hdt()) * 1.25
	}
	step := max(line, st.viewH-2*line)
	if dir == "up" {
		if st.scrollY <= 0 {
			a.hdtLoadHistory(st)
			return
		}
		st.scrollY = max(0, st.scrollY-step)
		st.scrolled()
		return
	}
	if st.maxY-st.scrollY < 2 {
		st.history = nil
		st.pinned = true
		return
	}
	st.scrollY = min(st.maxY, st.scrollY+step)
	st.scrolled()
}

// MARK: - Pasted and dropped files

// n3bFile is a file to upload: a path, or bytes from the clipboard.
type n3bFile struct {
	path, name, mime string
	data             []byte
}

// n3bPasteFiles is onPaste's files, which take the paste over its text (a
// copied image comes with its name as text too); false when there are none.
func (a *App) n3bPasteFiles(c *ui.Context, st *hdtScreenState) bool {
	d := c.Services().ReadClipboardData(transfer.FileList, transfer.URIList, transfer.PNG)
	var files []n3bFile
	if paths, err := d.Files(); err == nil {
		for _, path := range paths {
			files = append(files, n3bFile{path: path, name: filepath.Base(path)})
		}
	}
	if len(files) == 0 {
		if b, err := d.Read(transfer.PNG); err == nil && len(b) > 0 {
			files = append(files, n3bFile{name: "image.png", mime: "image/png", data: b})
		}
	}
	if len(files) == 0 {
		return false
	}
	a.n3bSendFiles(st, files)
	return true
}

// n3bDrop is the screen's onDrop: the files go up, and the typing goes to
// the screen.
func (a *App) n3bDrop(g ui.Element, st *hdtScreenState) {
	paths := g.DroppedFiles()
	if len(paths) == 0 {
		return
	}
	files := make([]n3bFile, 0, len(paths))
	for _, path := range paths {
		files = append(files, n3bFile{path: path, name: filepath.Base(path)})
	}
	a.n3bSendFiles(st, files)
	g.Focus()
}

// n3bSendFiles is sendFiles: each file up to the pane's computer in turn,
// then their paths pasted (bracketed, so the app takes it as a drop).
func (a *App) n3bSendFiles(st *hdtScreenState, files []n3bFile) {
	var usable []n3bFile
	tooBig := ""
	for _, f := range files {
		size := int64(len(f.data))
		if f.path != "" {
			fi, err := os.Stat(f.path)
			if err != nil || fi.IsDir() {
				continue
			}
			size = fi.Size()
		}
		if size > hdcMaxFile {
			if tooBig == "" {
				tooBig = f.name
			}
			continue
		}
		if size > 0 {
			usable = append(usable, f)
		}
	}
	st.n3b.uploadErr = ""
	if tooBig != "" {
		st.n3b.uploadErr = i18n.T("herdr.composer.tooBig", "{{name}} is over 30 MB.", "name", tooBig)
	}
	if len(usable) == 0 {
		return
	}
	st.n3b.uploading = usable[0].name
	if st.n3b.uploading == "" {
		st.n3b.uploading = "image"
	}
	b := herdr.ChatBackendOf(st.backend)
	machine := ""
	if addr, ok := strings.CutPrefix(st.paneID, "hc:"); ok {
		if m, _, has := strings.Cut(addr, "/"); has {
			machine = m
		}
	}
	go func() {
		var paths []string
		failed := ""
		for _, f := range usable {
			data, err := f.data, error(nil)
			if data == nil {
				data, err = os.ReadFile(f.path)
			}
			mime := f.mime
			if mime == "" {
				mime = cmpMediaType(f.name)
			}
			name := f.name
			if strings.HasPrefix(mime, "image/") && (name == "" || name == "image.png") {
				name = "" // a pasted image: the computer names it
			}
			path := ""
			if err == nil && b != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				path, err = b.UploadTo(ctx, data, mime, name, machine)
				cancel()
			}
			if err != nil {
				failed = err.Error()
				continue
			}
			paths = append(paths, path)
		}
		a.update(func() {
			st.n3b.uploading = ""
			if failed != "" {
				st.n3b.uploadErr = failed
			}
			if len(paths) == 0 {
				return
			}
			quoted := make([]string, len(paths))
			for i, p := range paths {
				if strings.Contains(p, " ") {
					p = `"` + p + `"`
				}
				quoted[i] = p
			}
			a.hdtSend(st, herdr.TerminalInput{Text: "\x1b[200~" + strings.Join(quoted, " ") + " \x1b[201~"})
		})
	}()
}

// n3bUploadPill is the upload's pill at the top left: its name while it
// goes, else what went wrong (a click clears it).
func (a *App) n3bUploadPill(c *ui.Context, p *theme.Palette, st *hdtScreenState) {
	text, fg := st.n3b.uploadErr, p.Destructive
	if st.n3b.uploading != "" {
		text = i18n.T("herdr.screen.uploading", "Uploading {{name}}…", "name", st.n3b.uploading)
		fg = p.MutedForeground
	}
	if text == "" {
		return
	}
	pill := ui.Box(c.Key("n3b-upload")).Absolute().Top(hdtCtlTop).Left(hdtPadX).MaxWidthPercent(60).Radius(999).
		Border(1, p.Border.Alpha(0.7)).Background(p.Background.Alpha(0.9)).Padding(3.25, 9.75)
	hdtShadowSm(pill).Children(func() {
		ui.Text(c, text).FontSize(11.5).LineHeight(16.0 / 11.5).TextColor(fg).SingleLine().Ellipsis("…")
	})
	if pill.Clicked() {
		st.n3b.uploadErr = ""
	}
}

// MARK: - A sidebar pick focuses the pane

// n3bFocusTTL is FOCUS_REQUEST_TTL_MS: an ask the view never takes is
// dropped, so a slow pane can't grab focus long after.
const n3bFocusTTL = 5 * time.Second

// n3bNewPaneTTL: how long a pane Alma just made waits for its agent to
// turn it into a chat that takes the typing; an agent starts in seconds.
const n3bNewPaneTTL = 60 * time.Second

var n3bFocusAsk struct {
	mu     sync.Mutex
	paneID string
	at     time.Time
	// newID: a pane just made here (n3bRequestNewPaneFocus).
	newID string
	newAt time.Time
}

// n3bRequestPaneFocus is requestPaneFocus: a pick in the sidebar asks the
// pane's view to take the typing.
func n3bRequestPaneFocus(paneID string, now time.Time) {
	n3bFocusAsk.mu.Lock()
	n3bFocusAsk.paneID, n3bFocusAsk.at = paneID, now
	n3bFocusAsk.mu.Unlock()
}

// n3bRequestNewPaneFocus asks for the typing in a pane Alma just made
// (a new tab, a new workspace). It opens on its terminal, since the
// agent isn't running yet, and turns into the chat once its session
// shows: then its composer gets the typing.
func n3bRequestNewPaneFocus(paneID string, now time.Time) {
	n3bRequestPaneFocus(paneID, now)
	n3bFocusAsk.mu.Lock()
	n3bFocusAsk.newID, n3bFocusAsk.newAt = paneID, now
	n3bFocusAsk.mu.Unlock()
}

// n3bTakeNewPane is when the pane was made, if it was just made here; used
// up by taking it.
func n3bTakeNewPane(paneID string) (time.Time, bool) {
	n3bFocusAsk.mu.Lock()
	defer n3bFocusAsk.mu.Unlock()
	if n3bFocusAsk.newID != paneID {
		return time.Time{}, false
	}
	n3bFocusAsk.newID = ""
	return n3bFocusAsk.newAt, true
}

// n3bTakePaneFocusAsk is takePaneFocus: whether there is a fresh ask for
// this pane, used up by taking it.
func n3bTakePaneFocusAsk(paneID string, now time.Time) bool {
	n3bFocusAsk.mu.Lock()
	defer n3bFocusAsk.mu.Unlock()
	if n3bFocusAsk.paneID == "" {
		return false
	}
	if now.Sub(n3bFocusAsk.at) > n3bFocusTTL {
		n3bFocusAsk.paneID = ""
		return false
	}
	if n3bFocusAsk.paneID != paneID {
		return false
	}
	n3bFocusAsk.paneID = ""
	return true
}

// n3bTakePaneFocus is usePaneFocusRequest in the pane's view: once the
// mode shown is the one picked, the ask is taken and the chat's composer
// or the terminal gets the typing, unless a text field has it.
func (a *App) n3bTakePaneFocus(c *ui.Context, ps *hdcPaneSt, tp *hdtPane, paneID, current string) {
	now := time.Now()
	if at, ok := n3bTakeNewPane(paneID); ok {
		ps.newUntil, ps.newShown = at.Add(n3bNewPaneTTL), ""
	}
	if ps.shown != current {
		return
	}
	// A pane just made here: each time it lands on the chat (its agent
	// started; herdr forgets the agent for a moment and it is back), the
	// composer gets the typing, unless a field other than its own
	// terminal has it.
	if now.Before(ps.newUntil) && ps.newShown != current {
		ps.newShown = current
		if current == "chat" && (!c.TextFocused() || a.hdtScreenFor(tp).focused) {
			ps.focusComposer = true
		}
	}
	if !n3bTakePaneFocusAsk(paneID, now) {
		return
	}
	if c.TextFocused() {
		return
	}
	if current == "chat" {
		ps.focusComposer = true
		return
	}
	a.hdtScreenFor(tp).focusReq = true
}

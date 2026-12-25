package app

// Share Conversation window (src/pages/ShareWindow.tsx,
// components/ConversationShareDialog/*, electron/main.ts
// openShareWindow): pick messages, header/timestamp options, a zoomable
// preview of the exported image, and Save as PNG / Copy to clipboard.
//
// The export is the SharePreview layout drawn offscreen with ui.Render:
// one pass at scale 1 finds the content's height (a marker row under the
// footer), a second draws it at that height. The preview uses scale 2 for
// a sharp image on Retina; the export is scale 2 as in Electron.
//
// Entry point: palHooks["share-conversation"] for the current thread. In
// Electron openShareWindow has no caller in src/ either (no visible
// button), so this keeps the same reachability plus the hook.

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	qwShareExportW  = 800
	qwShareMinZoom  = 0.1
	qwShareMaxZoom  = 2
	qwShareZoomStep = 0.1
	qwShareInitZoom = 0.5
	qwShareMsgGap   = 13 // between exported messages (space-y-4)

	// When the window is short the message list gives up its height
	// before the preview does, so the preview and the buttons under it
	// stay in the window.
	qwShareListH       = 200
	qwShareListMinH    = 78
	qwSharePreviewMinH = 160
)

// qwShareMarker is the colour of the row under SharePreview's footer that
// the first pass looks for.
var qwShareMarker = ui.RGBA(1, 2, 3, 1)

type qwShare struct {
	win     *mygo.Window
	opening bool

	threadID string
	title    string
	msgs     []api.Message
	sel      map[string]bool
	header   bool
	dark     bool // the window's scheme, which the export takes
	stamp    bool

	zoom       float32
	panX, panY float32

	seq     int // preview generation
	busy    bool
	gen     bool // fa5: isGeneratingPreview, the spinner in the preview's place
	bmp     *ui.Bitmap
	bmpW    float32 // DIPs at scale 1
	bmpH    float32
	img     *image.RGBA // last export image (scale 2)
	sig     string      // inputs of the shown preview
	export  bool        // save/copy running
	toast   string
	toastOK bool
	toastAt time.Time
	sz      szShareState // sz_share.go: zoom tween, sonner toasts
}

func init() {
	palHooks["share-conversation"] = func(a *App) { a.qwShareOpen(a.current) }
}

// qwShareOpen is openShareWindow(threadId): the messages of the thread's
// active path (user and assistant only), all selected.
func (a *App) qwShareOpen(id string) {
	if a.qw.quick && a.qw.parent != nil {
		a = a.qw.parent
	}
	if id == "" {
		return
	}
	ts := a.state(id)
	if ts.data == nil {
		return
	}
	s := a.qw.share
	if s == nil {
		s = &qwShare{}
		a.qw.share = s
	}
	s.threadID = id
	s.title = ts.data.Title
	s.msgs = s.msgs[:0]
	s.sel = map[string]bool{}
	for _, m := range ts.data.Messages {
		if r := m.Role(); (r == "user" || r == "assistant") && !recoveryInjected(&m) {
			s.msgs = append(s.msgs, m)
			s.sel[m.ID] = true
		}
	}
	s.header, s.stamp = true, false
	s.zoom, s.panX, s.panY = qwShareInitZoom, 0, 0
	s.sig, s.bmp, s.img = "", nil, nil
	if s.win != nil && !s.win.IsDestroyed() {
		s.win.Focus()
		s.win.Invalidate()
		return
	}
	if a.win == nil || s.opening {
		return // headless: qwShareView is driven by the tests
	}
	s.opening = true
	go a.win.Update(func() {
		s.opening = false
		opts := mygo.WindowOptions{
			Title: i18n.T("share.title", "Share Conversation"), Width: 900, Height: 700, MinWidth: 600, MinHeight: 500,
			TitleBarStyle:   mygo.TitleBarHidden,
			BackgroundColor: "light-dark(#ffffff, #282c34)",
			Content:         ui.View(a.qwShareView),
		}
		if runtime.GOOS == "darwin" {
			opts.TrafficLightPosition = &mygo.Point{X: 20, Y: 18}
		}
		w := mygo.NewWindow(opts)
		s.win = w
		w.OnClosed(func() {
			a.update(func() {
				if s.win == w {
					s.win = nil
				}
			})
		})
		w.Show()
		w.Focus()
	})
}

func (s *qwShare) close() {
	if s.win != nil && !s.win.IsDestroyed() {
		s.win.Close()
	}
}

func (s *qwShare) selected() []api.Message {
	var out []api.Message
	for _, m := range s.msgs {
		if s.sel[m.ID] {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return qwShareTime(out[i]).Before(qwShareTime(out[j])) })
	return out
}

func (s *qwShare) count() int {
	n := 0
	for _, m := range s.msgs {
		if s.sel[m.ID] {
			n++
		}
	}
	return n
}

func qwShareTime(m api.Message) time.Time {
	for _, v := range []string{m.CreatedAt, m.Timestamp} {
		if v == "" {
			continue
		}
		for _, f := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
			if t, err := time.Parse(f, v); err == nil {
				return t.Local()
			}
		}
	}
	return time.Time{}
}

var (
	qwShareCodeBlock = lazyre.New("```[\\s\\S]*?```")
	qwShareCode      = lazyre.New("`[^`]+`")
	qwShareLink      = lazyre.New(`\[([^\]]+)\]\([^)]+\)`)
	qwShareMarks     = lazyre.New(`[#*_~]`)
	qwShareNL        = lazyre.New(`\n+`)
)

// qwSharePreviewText is MessageSelector's getPreviewText.
func qwSharePreviewText(m api.Message) string {
	var texts []string
	media := false
	for _, pt := range m.Message.Parts {
		switch pt.Type {
		case "text":
			texts = append(texts, pt.Text)
		case "file":
			media = true
		}
	}
	t := strings.Join(texts, " ")
	if t == "" {
		if media {
			return "[Media content]"
		}
		return "[Empty message]"
	}
	t = qwShareCodeBlock.ReplaceAllString(t, "[code]")
	t = qwShareCode.ReplaceAllString(t, "[code]")
	t = qwShareLink.ReplaceAllString(t, "$1")
	t = qwShareMarks.ReplaceAllString(t, "")
	t = strings.TrimSpace(qwShareNL.ReplaceAllString(t, " "))
	if r := []rune(t); len(r) > 80 {
		t = string(r[:80]) + "..."
	}
	return t
}

// ---- export ----

func (s *qwShare) signature() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%v|%v|%v|%d|", s.header, s.stamp, s.dark, w2ShareGen)
	for _, m := range s.msgs {
		if s.sel[m.ID] {
			b.WriteString(m.ID)
			b.WriteByte(',')
		}
	}
	return b.String()
}

// qwShareExportView is SharePreview: w-[800px] bg-background p-8.
func (a *App) qwShareExportView(c *ui.Context, msgs []api.Message, title string, header, stamp, dark, marker bool) {
	if th := c.Theme(); th != nil && th.Dark != dark {
		cp := *th
		cp.Dark = dark
		c.SetTheme(&cp)
	}
	p := a.palette(c)
	ui.Column(c).Width(qwShareExportW).Children(func() {
		ui.Column(c).Width(qwShareExportW).Background(p.Background).Padding(26).Children(func() {
			if header {
				ui.Column(c).Margin(0, 0, 19.5, 0).Padding(0, 0, 13, 0).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
					if title == "" {
						title = "Conversation"
					}
					ui.Text(c, title).FontSize(16.25).LineHeight(1.4).FontWeight(600).TextColor(p.Foreground)
					n := "message"
					if len(msgs) != 1 {
						n = "messages"
					}
					ui.Text(c, fmt.Sprintf("Exported on %s • %d %s", time.Now().Format("2006-01-02 15:04"), len(msgs), n)).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Margin(3.25, 0, 0, 0)
				})
			}
			// SharePreview's plain <div> lets the messages touch, so a question's
			// bubble sat right on its reply's; the chat's space between turns.
			ui.Column(c).Gap(qwShareMsgGap).Children(func() {
				for i := range msgs {
					a.qwShareExportMessage(c.Key(msgs[i].ID), p, &a.md, &msgs[i], stamp)
				}
			})
			ui.Column(c).Margin(26, 0, 0, 0).Padding(13, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("share.generatedBy", "Generated by Alma")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		})
		if marker {
			ui.Box(c).Width(qwShareExportW).Height(1).Background(qwShareMarker)
		}
	})
}

func (a *App) qwShareExportMessage(c *ui.Context, p *theme.Palette, md *markdown.Options, m *api.Message, stamp bool) {
	user := m.Role() == "user"
	var texts []string
	var imgs []*ui.Bitmap
	for _, pt := range m.Message.Parts {
		switch {
		case pt.Type == "text" && strings.TrimSpace(pt.Text) != "":
			texts = append(texts, pt.Text)
		case pt.Type == "file" && strings.HasPrefix(pt.MediaType, "image/"):
			if b := a.w2ShareImage(pt.URL); b != nil { // w2: any address, not only data:
				imgs = append(imgs, b)
			}
		}
	}
	col := ui.Column(c)
	if user {
		col.AlignItems(ui.End)
	}
	col.Children(func() {
		if stamp {
			if t := qwShareTime(*m); !t.IsZero() {
				ui.Text(c, t.Format("2006-01-02 15:04")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
					Margin(0, 0, 3.25, 0).Padding(0, 3.25).AlignSelf(ui.Start) // a block above the Message row, user or not
			}
		}
		for i, b := range imgs {
			w, h := b.Size()
			dh := min(float32(208), float32(h)/2)
			dw := dh * float32(w) / float32(max(1, h))
			if dw > qwShareExportW-52 {
				dw = qwShareExportW - 52
				dh = dw * float32(h) / float32(max(1, w))
			}
			ui.Image(c.Key(i), b).Size(dw, dh).Radius(radiusXl-4).Margin(0, 0, 6.5, 0)
		}
		if len(texts) == 0 {
			return
		}
		text := strings.Join(texts, "\n\n")
		if user {
			// The text is Response markdown inside py-3 (w2_share.go).
			a.w2ShareUserText(c, p, md, text)
			return
		}
		// MessageContent from=assistant: bg-secondary rounded-lg px-4 py-0.
		ui.Column(c).Padding(0, 13, r1ShareTailPad(text), 13).Radius(8.125).Background(p.Secondary).Children(func() { markdown.View(c, text, md) })
	})
}

func qwShareDataImage(u string) *ui.Bitmap {
	i := strings.Index(u, ";base64,")
	if !strings.HasPrefix(u, "data:") || i < 0 {
		return nil // remote and file URLs are not fetched for the export
	}
	raw, err := base64.StdEncoding.DecodeString(u[i+8:])
	if err != nil {
		return nil
	}
	src, err := ui.DecodeImage(raw)
	if err != nil {
		return nil
	}
	b, _ := src.(*ui.Bitmap)
	return b
}

// qwShareRender draws the export: the first pass at scale 1 finds the
// marker row, the second draws at that height at scale.
func (a *App) qwShareRender(s *qwShare, scale float32) (*image.RGBA, int) {
	msgs := s.selected()
	title, header, stamp, dark := s.title, s.header, s.stamp, s.dark
	est := 260
	for _, m := range msgs {
		n := 0
		for _, pt := range m.Message.Parts {
			n += len(pt.Text)
		}
		est += 80 + n/4
	}
	h := 0
	for try := 0; try < 4 && h == 0; try++ {
		est = min(est, 32000)
		img := ui.Render(func(c *ui.Context) { a.qwShareExportView(c, msgs, title, header, stamp, dark, true) }, qwShareExportW, est, 1)
		h = qwShareFindMarker(img)
		if est >= 32000 {
			break
		}
		est *= 2
	}
	if h == 0 {
		h = est
	}
	img := ui.Render(func(c *ui.Context) { a.qwShareExportView(c, msgs, title, header, stamp, dark, false) }, qwShareExportW, h, scale)
	return img, h
}

func qwShareFindMarker(img *image.RGBA) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	x := b.Min.X + b.Dx()/2
	for y := b.Max.Y - 1; y >= b.Min.Y; y-- {
		r, g, bl, _ := img.At(x, y).RGBA()
		if r>>8 == 1 && g>>8 == 2 && bl>>8 == 3 {
			// the top of the marker row
			for y > b.Min.Y {
				r, g, bl, _ = img.At(x, y-1).RGBA()
				if !(r>>8 == 1 && g>>8 == 2 && bl>>8 == 3) {
					break
				}
				y--
			}
			return y - b.Min.Y
		}
	}
	return 0
}

// qwShareSchedule regenerates the preview 300ms+100ms after a change, as the
// TSX's generatePreview does.
func (a *App) qwShareSchedule(s *qwShare) {
	sig := s.signature()
	if sig == s.sig {
		return
	}
	s.sig = sig
	s.seq++
	seq := s.seq
	if s.count() == 0 {
		s.bmp, s.img, s.busy, s.gen = nil, nil, false, false
		return
	}
	s.busy = true // a preview is due
	// fa5: the effect's 300ms debounce, then isGeneratingPreview (the spinner
	// in place of the preview, whose zoom remounts) and generatePreview's 100ms.
	time.AfterFunc(300*time.Millisecond, func() {
		a.qwShareUpdate(func() {
			if s.seq != seq {
				return
			}
			s.gen = true
			if s.bmp != nil {
				s.szUnmounted()
			}
			a.fa5ShareRender(s, seq)
		})
	})
}

// fa5ShareRender is generatePreview: 100ms, then the export.
func (a *App) fa5ShareRender(s *qwShare, seq int) {
	time.AfterFunc(100*time.Millisecond, func() {
		a.qwShareUpdate(func() {
			if s.seq != seq {
				return
			}
			img, h := a.qwShareRender(s, 2)
			s.busy, s.gen = false, false
			s.img = img
			s.bmpW, s.bmpH = qwShareExportW, float32(h)
			if s.bmp == nil {
				s.bmp = ui.NewBitmap(img)
			} else {
				s.bmp.Update(img)
			}
		})
	})
}

// qwShareUpdate runs fn on the UI thread and redraws the Share window.
func (a *App) qwShareUpdate(fn func()) {
	a.update(func() {
		fn()
		if s := a.qw.share; s != nil && s.win != nil && !s.win.IsDestroyed() {
			s.win.Invalidate()
		}
	})
}

func (s *qwShare) notify(msg string, ok bool) {
	s.szNotify(msg, ok)
}

func qwShareFilename() string {
	ts := time.Now().UTC().Format("2006-01-02T15:04:05")
	ts = strings.NewReplacer(":", "-", ".", "-").Replace(ts)
	return "conversation-" + ts + ".png"
}

func (a *App) qwShareSave(s *qwShare) {
	if s.export || s.count() == 0 {
		return
	}
	s.export = true
	img, _ := a.qwShareRender(s, 2)
	win := s.win
	go func() {
		var buf bytes.Buffer
		err := png.Encode(&buf, img)
		path := ""
		if err == nil {
			dir, _ := mygo.App.Path(mygo.PathDownloads)
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      win,
				Title:       i18n.T("share.saveAsPng", "Save as PNG"),
				DefaultPath: filepath.Join(dir, qwShareFilename()),
				Filters:     []mygo.FileFilter{{Name: "PNG Image", Extensions: []string{"png"}}},
			})
		}
		if err == nil && path != "" {
			err = os.WriteFile(path, buf.Bytes(), 0o644)
		}
		a.qwShareUpdate(func() {
			s.export = false
			switch {
			case err != nil:
				s.notify(i18n.T("share.exportFailed", "Failed to export image"), false)
			case path != "":
				s.notify(i18n.T("share.savedToFile", "Image saved successfully"), true)
			}
		})
	}()
}

func (a *App) qwShareCopy(s *qwShare) {
	if s.export || s.count() == 0 {
		return
	}
	s.export = true
	img, _ := a.qwShareRender(s, 2)
	go func() {
		var buf bytes.Buffer
		err := png.Encode(&buf, img)
		if err == nil {
			err = mygo.Clipboard.WriteImage(buf.Bytes())
		}
		a.qwShareUpdate(func() {
			s.export = false
			if err != nil {
				s.notify(i18n.T("share.copyFailed", "Failed to copy image"), false)
			} else {
				s.notify(i18n.T("share.copiedToClipboard", "Image copied to clipboard"), true)
			}
		})
	}()
}

// ---- window ----

// qwShareButton is mgBtn: primary or outline, Sm when sm, with an
// optional leading icon (Loader2 spins while exporting).
func qwShareButton(c *ui.Context, p *theme.Palette, primary, sm bool, icon *ui.SVG, label string, disabled bool) ui.Element {
	v := btnOutline
	if primary {
		v = btnPrimary
	}
	return mgBtn(c, p, btnOpt{V: v, Sm: sm, Icon: icon, Spin: icon == cmpLoader2, Label: label, Disabled: disabled})
}

// qwShareView is the Share window's root.
func (a *App) qwShareView(c *ui.Context) {
	p := canvasPalette(a.palette(c)) // Magpie: content on white, grey only for the side nav
	a.uiSApply(c)
	s := a.qw.share
	if s == nil {
		ui.Box(c).Fill().Background(p.Background)
		return
	}
	s.dark = p.Dark
	if c.Shortcut(0, ui.KeyEscape) {
		s.close()
	}
	a.qwShareSchedule(s)
	ui.Box(c).Fill().Background(p.Background).Children(func() {
		ui.Column(c).Fill().Children(func() {
			// header: px-4 py-3 border-b border-border/50, pl-16 on mac
			left := float32(13)
			if runtime.GOOS == "darwin" {
				left = t2ShareTitlePadL
			}
			ui.Row(c).Shrink(0).Padding(9.75, 13, 9.75, left).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).AlignItems(ui.Center).DragWindow().Children(func() {
				ui.Text(c, i18n.T("share.title", "Share Conversation")).FontSize(14.625).LineHeight(t2ShareTitleLH).FontWeight(600).TextColor(p.Foreground)
			})
			ui.Column(c).Grow(1).MinHeight(0).Padding(13).Gap(13).Children(func() {
				a.qwShareSelector(c, p, s)
				a.qwShareOptions(c, p, s)
				a.qwSharePreview(c, p, s)
				a.qwShareActions(c, p, s)
			})
		})
		a.szShareToaster(c, p, s)
	})
}

func (a *App) qwShareSelector(c *ui.Context, p *theme.Palette, s *qwShare) {
	n, total := s.count(), len(s.msgs)
	ui.Column(c).Shrink(1).MinHeight(0).Gap(9.75).Children(func() {
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
			label := i18n.T("share.selectMessages", "{{selected}} of {{total}} messages selected")
			label = strings.NewReplacer("{{selected}}", fmt.Sprint(n), "{{total}}", fmt.Sprint(total)).Replace(label)
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Grow(1)
			ui.Row(c).Gap(6.5).Children(func() {
				if qwShareButton(c.Key("sh-all"), p, false, true, nil, i18n.T("share.selectAll", "Select All"), n == total).Clicked() {
					for _, m := range s.msgs {
						s.sel[m.ID] = true
					}
				}
				if qwShareButton(c.Key("sh-none"), p, false, true, nil, i18n.T("share.deselectAll", "Deselect All"), n == 0).Clicked() {
					s.sel = map[string]bool{}
				}
			})
		})
		ui.Scroll(c.Key("sh-list")).Height(qwShareListH).Shrink(1).MinHeight(qwShareListMinH).Radius(radiusMd).Border(1, p.Border).Children(func() {
			ui.Column(c).Padding(6.5).Gap(3.25).Children(func() {
				for i := range s.msgs {
					a.qwShareRow(c.Key(s.msgs[i].ID), p, s, &s.msgs[i])
				}
			})
		})
	})
}

func (a *App) qwShareRow(c *ui.Context, p *theme.Palette, s *qwShare, m *api.Message) {
	on := s.sel[m.ID]
	user := m.Role() == "user"
	role := i18n.T("share.assistant", "Assistant")
	if user {
		role = i18n.T("share.user", "User")
	}
	row := ui.ButtonBase(c).Gap(9.75).Padding(6.5).Radius(radiusMd).AlignItems(ui.Start).Label(role)
	switch {
	case row.Hovered():
		row.Background(p.Muted)
	case on:
		row.Background(p.Muted.Alpha(0.5))
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		box := ui.Box(c).Size(13, 13).Radius(4).Margin(1.6, 0, 0, 0).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
		if on {
			box.Background(p.Primary).Border(1, p.Primary)
		} else {
			box.Border(1, p.Foreground.Alpha(0.5))
			if p.Dark {
				box.Background(p.Input.Alpha(0.3))
			}
		}
		box.Children(func() {
			if on {
				ui.Icon(c, siCheck).Size(11.375, 11.375).TextColor(p.PrimaryForeground)
			}
		})
		ui.Column(c).Grow(1).Shrink(1).Children(func() {
			rc := p.MutedForeground
			if user {
				rc = p.Primary
			}
			ui.Text(c, role).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(rc).Margin(0, 0, 1.6, 0)
			ui.Text(c, qwSharePreviewText(*m)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(0.8)).MaxLines(1)
		})
	})
	if row.Clicked() {
		if on {
			delete(s.sel, m.ID)
		} else {
			s.sel[m.ID] = true
		}
	}
}

func (a *App) qwShareOptions(c *ui.Context, p *theme.Palette, s *qwShare) {
	ui.Row(c).Shrink(0).Gap(13).Padding(6.5, 0).BorderWidth(1, 0, 1, 0).BorderColor(p.Border).Children(func() {
		if t2ShareCheckbox(c.Key("sh-header"), p, i18n.T("share.includeHeader", "Include header"), s.header) {
			s.header = !s.header
		}
		if t2ShareCheckbox(c.Key("sh-stamp"), p, i18n.T("share.includeTimestamp", "Include timestamps"), s.stamp) {
			s.stamp = !s.stamp
		}
	})
}

func (a *App) qwSharePreview(c *ui.Context, p *theme.Palette, s *qwShare) {
	ui.Column(c).Grow(1).Shrink(0).MinHeight(qwSharePreviewMinH).Children(func() {
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Margin(0, 0, 6.5, 0).Children(func() {
			ui.Text(c, i18n.T("share.preview", "Preview")).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).Grow(1)
			mod := "Ctrl"
			if runtime.GOOS == "darwin" {
				mod = "⌘"
			}
			hint := strings.ReplaceAll(i18n.T("share.previewHintPan", "Scroll or drag to move, {{mod}}+scroll or pinch to zoom"), "{{mod}}", mod)
			ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		// Electron's box is h-full under the hint row, so it overflows the
		// column by that row and the buttons cover its bottom edge; here it
		// takes what is left, and the image's bottom can be seen.
		box := ui.Box(c.Key("sh-preview")).Grow(1).MinHeight(0).Radius(radiusMd).Border(1, p.Border).Background(p.Muted.Alpha(0.3)).Clip().
			Justify(ui.Center).AlignItems(ui.Center)
		if s.bmp != nil && s.count() > 0 {
			s.szInput(box)
			if s.fa3FlingStep(box) { // fa3_share_fling.go
				c.Invalidate()
			}
		} else if s.count() == 0 {
			s.szUnmounted()
		}
		box.Children(func() {
			switch {
			case s.count() == 0:
				ui.Text(c, i18n.T("share.noMessagesSelected", "No messages selected")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			case s.gen: // fa5: every regeneration, as isGeneratingPreview
				ui.Spinner(c).FontSize(19.5).TextColor(p.MutedForeground)
			case s.bmp != nil:
				img := ui.Image(c.Key("sh-img"), s.bmp)
				z, x, y := s.szShow(img)
				y += r1SharePinY(s, z) // r1_share.go: a tall image's top is pinned, not centred
				w, h := s.bmpW*z, s.bmpH*z
				img.Size(w, h).Translate(x, y)
				if s.sz.bw > 0 {
					// Centred by hand: flex centring puts an image taller than
					// the wrapper at its top instead, so the pan (which counts
					// from the centre) left the image's bottom out of reach.
					img.Absolute().Left((s.sz.bw - 2 - w) / 2).Top((s.sz.bh - 2 - h) / 2)
				}
				img.
					Radius(radiusXs). // p3: the img's `rounded` is 0.25rem, not rounded-md
					Shadow(0, 10, 15, -3, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 4, 6, -4, ui.RGBA(0, 0, 0, 0.1))
			}
			if s.bmp != nil && s.count() > 0 {
				ui.Row(c).Absolute().Top(6.5).Right(6.5).Gap(3.25).Children(func() {
					zb := func(key string, icon *ui.SVG, label string) bool {
						b := ui.ButtonBase(c.Key(key)).Size(22.75, 22.75).Radius(t2ShareZoomRadius).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
						bg := p.Secondary
						if b.Hovered() {
							bg = p.Secondary.Alpha(0.8)
						}
						b.Background(bg).Transition(colorFade(hoverDuration))
						b.Children(func() { ui.Icon(c, icon).Size(11.375, 11.375).TextColor(p.SecondaryFg) })
						return b.Clicked()
					}
					if zb("sh-zin", qwZoomIn, "Zoom in") {
						s.szButtonZoom(1)
					}
					if zb("sh-zout", qwZoomOut, "Zoom out") {
						s.szButtonZoom(-1)
					}
					if zb("sh-zreset", qwRotateCcw, "Reset") {
						s.szReset()
					}
				})
			}
		})
	})
}

func (a *App) qwShareActions(c *ui.Context, p *theme.Palette, s *qwShare) {
	off := s.count() == 0 || s.export
	ui.Row(c).Shrink(0).Justify(ui.End).Gap(6.5).Padding(6.5, 0, 0, 0).Children(func() {
		if qwShareButton(c.Key("sh-cancel"), p, false, false, nil, i18n.T("common.cancel", "Cancel"), false).Clicked() {
			s.close()
		}
		copyIcon, icon := qwCopy, qwDownload
		if s.export { // fa5: both turn into the spinner while exporting
			copyIcon, icon = cmpLoader2, cmpLoader2
		}
		if qwShareButton(c.Key("sh-copy"), p, false, false, copyIcon, i18n.T("share.copyToClipboard", "Copy to Clipboard"), off).Clicked() {
			a.qwShareCopy(s)
		}
		if qwShareButton(c.Key("sh-save"), p, true, false, icon, i18n.T("share.saveAsPng", "Save as PNG"), off).Clicked() {
			a.qwShareSave(s)
		}
	})
}

// qwShareToast is the window's own sonner toast (bottom-right, 4s).
func (a *App) qwShareToast(c *ui.Context, p *theme.Palette, s *qwShare) {
	if s.toast == "" {
		return
	}
	age := time.Since(s.toastAt)
	if age > 4*time.Second {
		s.toast = ""
		return
	}
	op := float32(1)
	if age < 200*time.Millisecond {
		op = float32(age) / float32(200*time.Millisecond)
		c.AnimationFrame()
	} else if left := 4*time.Second - age; left < 200*time.Millisecond {
		op = float32(left) / float32(200*time.Millisecond)
		c.AnimationFrame()
	} else {
		c.After(left - 200*time.Millisecond) // it holds still until it fades out
	}
	popShadow(ui.Row(c.Key("sh-toast")).Absolute().Right(13).Bottom(13).Width(290).Padding(13).Gap(6.5).Radius(radiusMd+2).
		Background(p.Popover).Border(1, p.Border), p).Opacity(op).AlignItems(ui.Center).
		Children(func() {
			ui.Text(c, s.toast).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.PopoverForeground).Grow(1)
		})
}

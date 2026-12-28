package app

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// PromptAppRunnerWindow.tsx + PromptAppRunnerContent.tsx: one window per
// prompt app, sized per app, that fills the placeholders, executes the
// app (POST /api/prompt-apps/:id/execute makes the thread) and streams
// the generated prompt's answer into a child App's thread state.

const (
	qwPaRunW, qwPaRunH       = 520, 680
	qwPaRunMinW, qwPaRunMinH = 400, 500
	qwPaMaxRetries           = 10
)

type qwPaUpFile struct {
	name, mediaType string
	data            []byte
	src             ui.ImageSource // images only
}

type qwPaPic struct {
	src     ui.ImageSource
	failed  bool
	loading bool
	data    []byte // the fetched bytes, for the image menu (sz_pa_runner.go)
	used    uint64
	frame   uint64
}

type qwPaRunner struct {
	main  *App
	child *App // owns the window's socket, client and thread state
	win   *mygo.Window
	id    string

	app     *api.QwPaApp
	loadErr string

	strs   map[string]*string // text, textarea, number, date, select
	checks map[string]bool
	files  map[string][]qwPaUpFile
	inited bool

	threadID     string
	model        string
	tools        any
	effort       string
	busy, sawGen bool
	retry        int
	err          string
	copiedAt     time.Time

	hist     *qwPaHist
	histOpen bool
	histPres presence

	sw       settingsWindow
	pics     map[string]*qwPaPic
	picFrame atomic.Uint64
	picsOver bool

	sizeTimer *time.Timer
}

// qwPaOpenRunner is promptAppRunner.open: the app's window, focused when
// it is open already.
func (a *App) qwPaOpenRunner(id string) {
	// c2: every launch is a window of its own (windowId = id-Date.now()).
	if a.client == nil {
		a.showToast(i18n.T("common.loading", "Loading..."))
		return
	}
	cl := a.client
	go func() {
		app, err := cl.QwPaGet(a.ctx, id)
		a.update(func() {
			if err != nil {
				a.w8PaErrNote(err)  // w8_shell.go: "not found" or "failed"
				a.c2PaErrorWindow() // c2_pa.go: the runner's own error state
				return
			}
			a.qwPaCreateRunner(app)
		})
	}()
}

func (a *App) qwPaCreateRunner(app *api.QwPaApp) {
	s := a.qwPa()
	w, h := qwPaRunW, qwPaRunH
	if app.WindowWidth != nil && *app.WindowWidth > 0 {
		w = max(*app.WindowWidth, qwPaRunMinW)
	}
	if app.WindowHeight != nil && *app.WindowHeight > 0 {
		h = max(*app.WindowHeight, qwPaRunMinH)
	}
	child := New()
	child.sidebarShown = false
	child.plp.off = true // it has no dock (plp_panel.go)
	r := &qwPaRunner{main: a, child: child, id: app.ID, app: app, pics: map[string]*qwPaPic{}}
	opts := mygo.WindowOptions{
		Title:             c2PaRunnerTitle(app), // c2_pa.go: "emoji name - Alma"
		Width:             w,
		Height:            h,
		MinWidth:          qwPaRunMinW,
		MinHeight:         qwPaRunMinH,
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true, // trafficLightPosition {-100,-100}
		BackgroundColor:   "light-dark(#ffffff, #282c34)",
		Content:           ui.View(r.view),
	}
	win := mygo.NewWindow(opts)
	r.win = win
	rkey := c2PaRunnerKey(app.ID) // c2_pa.go
	s.runners[rkey] = r
	child.Attach(win)
	// The window's size, saved 500ms after the last resize.
	win.OnResize(func() {
		if r.sizeTimer != nil {
			r.sizeTimer.Stop()
		}
		r.sizeTimer = time.AfterFunc(500*time.Millisecond, func() {
			ww, wh := win.Size()
			if cl := a.client; cl != nil && ww > 0 && wh > 0 {
				_ = cl.QwPaSaveWindowSize(a.ctx, app.ID, ww, wh)
			}
		})
	})
	win.OnClosed(func() {
		if r.sizeTimer != nil {
			r.sizeTimer.Stop()
		}
		r.pics = nil
		child.Close()
		a.update(func() {
			if s.runners[rkey] == r {
				delete(s.runners, rkey)
			}
		})
	})
	child.Connect(a.client.Base)
	win.Show()
	win.Focus()
}

// ---- values ----

func (r *qwPaRunner) initValues() {
	if r.inited || r.app == nil {
		return
	}
	r.inited = true
	r.gb1Opened() // gb1_analytics.go: prompt_app_runner_opened
	r.strs, r.checks, r.files = map[string]*string{}, map[string]bool{}, map[string][]qwPaUpFile{}
	for _, ph := range r.app.Placeholders {
		switch ph.Type {
		case "checkbox":
			r.checks[ph.ID] = ph.DefaultValue == true
		case "image", "file":
		case "number":
			v := ""
			switch d := ph.DefaultValue.(type) {
			case float64:
				v = strconv.FormatFloat(d, 'f', -1, 64)
			case string:
				v = d
			default:
				v = qwPaNumStr(ph.Min)
				if v == "" {
					v = "0"
				}
			}
			r.strs[ph.ID] = &v
		default:
			v, _ := ph.DefaultValue.(string)
			r.strs[ph.ID] = &v
		}
	}
}

// inputValues is the values map keyed by placeholder name, as the
// execute endpoint takes it.
func (r *qwPaRunner) inputValues() map[string]any {
	out := map[string]any{}
	for _, ph := range r.app.Placeholders {
		switch ph.Type {
		case "checkbox":
			out[ph.Name] = r.checks[ph.ID]
		case "image", "file":
		case "number":
			out[ph.Name] = w2PaNumValue(*r.strs[ph.ID]) // a Number, or "" (w2)
		default:
			out[ph.Name] = *r.strs[ph.ID]
		}
	}
	return out
}

// setValues is a history re-run: the recorded values back into the form.
func (r *qwPaRunner) setValues(v map[string]any) {
	for _, ph := range r.app.Placeholders {
		x, ok := v[ph.Name]
		if !ok {
			continue
		}
		switch ph.Type {
		case "checkbox":
			r.checks[ph.ID] = x == true
		case "image", "file":
		default:
			s := qwPaAnyStr(x)
			if f, isNum := x.(float64); isNum && f == 0 {
				s = "0"
			}
			r.strs[ph.ID] = &s
		}
	}
}

func (r *qwPaRunner) valid() bool {
	for _, ph := range r.app.Placeholders {
		if !ph.Required {
			continue
		}
		switch ph.Type {
		case "image", "file":
			if len(r.files[ph.ID]) == 0 {
				return false
			}
		case "checkbox":
		default:
			if s := r.strs[ph.ID]; s == nil || *s == "" {
				return false
			}
		}
	}
	return true
}

// ---- files ----

func qwPaReadFile(path string) (qwPaUpFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return qwPaUpFile{}, err
	}
	f := qwPaUpFile{name: filepath.Base(path), mediaType: cmpMediaType(path), data: b}
	if strings.HasPrefix(f.mediaType, "image/") {
		f.src, _ = ui.DecodeImage(b)
		releaseBitmapPixels(f.src)
	}
	return f, nil
}

func (r *qwPaRunner) addFiles(ph api.QwPaPlaceholder, fs []qwPaUpFile) {
	if len(fs) == 0 {
		return
	}
	if ph.Type == "image" {
		var imgs []qwPaUpFile
		for _, f := range fs {
			if strings.HasPrefix(f.mediaType, "image/") {
				imgs = append(imgs, f)
			}
		}
		fs = imgs
		if len(fs) == 0 {
			return
		}
	}
	if ph.Multiple {
		r.files[ph.ID] = append(r.files[ph.ID], fs...)
	} else {
		r.files[ph.ID] = fs[:1]
	}
}

func (r *qwPaRunner) addPaths(ph api.QwPaPlaceholder, paths []string) {
	var fs []qwPaUpFile
	for _, p := range paths {
		if f, err := qwPaReadFile(p); err == nil {
			fs = append(fs, f)
		}
	}
	r.addFiles(ph, fs)
}

func (r *qwPaRunner) pick(ph api.QwPaPlaceholder) {
	win := r.win
	opts := mygo.OpenDialogOptions{Parent: win, Multiple: ph.Multiple}
	if ph.Type == "image" {
		opts.Filters = []mygo.FileFilter{{Name: "Images", Extensions: cvTeamImageExts}}
	}
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		if err != nil || len(paths) == 0 {
			return
		}
		r.child.update(func() { r.addPaths(ph, paths) })
	}()
}

// paste is the window's paste listener: a clipboard image goes to the
// first image placeholder still empty (or one taking several).
func (r *qwPaRunner) paste() bool {
	if r.app == nil {
		return false
	}
	target := w2PaPasteTarget(r.app.Placeholders, r.files) // w2: all filled -> replace the first
	if target == nil {
		return false
	}
	if paths, err := mygo.Clipboard.ReadFiles(); err == nil && len(paths) > 0 {
		before := len(r.files[target.ID])
		r.addPaths(*target, paths)
		if len(r.files[target.ID]) != before {
			return true
		}
	}
	b, err := mygo.Clipboard.ReadFormat(transfer.PNG)
	if err != nil || len(b) == 0 {
		return false
	}
	f := qwPaUpFile{name: "pasted-image-" + fa5PasteStamp(time.Now()) + ".png", mediaType: "image/png", data: b} // fa5: toISOString with : and . as -
	f.src, _ = ui.DecodeImage(b)
	releaseBitmapPixels(f.src)
	r.addFiles(*target, []qwPaUpFile{f})
	return true
}

// ---- generate ----

func (r *qwPaRunner) generate() {
	ch := r.child
	cl := ch.client
	if cl == nil || r.busy || !r.valid() {
		return
	}
	r.gb1Track("prompt_app_generate_clicked") // gb1_analytics.go
	r.err, r.busy, r.sawGen, r.retry = "", true, false, 0
	values := r.inputValues()
	var atts []map[string]any
	for _, ph := range r.app.Placeholders {
		for _, f := range r.files[ph.ID] {
			mt := f.mediaType
			if mt == "application/json" || strings.HasPrefix(mt, "text/") {
				mt = "text/plain"
			}
			atts = append(atts, map[string]any{"type": "file", "mediaType": mt,
				"url": "data:" + f.mediaType + ";base64," + base64.StdEncoding.EncodeToString(f.data), "filename": f.name})
		}
	}
	id := r.app.ID
	go func() {
		res, err := cl.QwPaExecute(ch.ctx, id, values, len(atts))
		ch.update(func() {
			if err != nil {
				r.busy, r.err = false, err.Error()
				return
			}
			r.threadID = res.Thread.ID
			ch.mergeThreadMeta(res.Thread)
			ch.openThread(res.Thread.ID) // entry fetch through the ledger
			r.model = qwPaStr(r.app.Model)
			if r.model == "" {
				r.model = res.Thread.Model
			}
			if r.model == "" {
				r.model = ch.defaultModel
			}
			if r.model == "" { // w2: handleGenerate's no-model branch
				r.busy, r.err = false, "No model available for AI generation"
				return
			}
			auto, ids := qwPaParseTools(r.app.Tools)
			if auto {
				r.tools = []string{"__auto__"}
			} else {
				r.tools = append([]string{}, ids...)
			}
			r.effort = qwPaStr(r.app.ReasoningEffort)
			parts := append([]map[string]any{{"type": "text", "text": res.GeneratedPrompt}}, atts...)
			payload := map[string]any{
				"threadId":            res.Thread.ID,
				"tools":               r.tools,
				"enabledMCPServerIds": []string{},
				"model":               r.model,
				"userMessage":         map[string]any{"role": "user", "parts": parts},
				"userMessageMetadata": map[string]any{"sentAtTimeZone": ianaZone()},
				"fromQuickChat":       false,
			}
			if r.effort != "" {
				payload["reasoningEffort"] = r.effort
			}
			r.send(payload)
		})
	}()
}

func (r *qwPaRunner) send(payload map[string]any) {
	ch := r.child
	sock := ch.socket
	if sock == nil {
		r.busy, r.err = false, "not connected"
		return
	}
	go func() {
		if err := sock.SendWait(ch.ctx, nil, "generate_response", payload); err != nil {
			ch.update(func() { r.busy, r.err = false, sendWhy(err) })
		}
	}()
}

// result is the thread's last assistant message.
func (r *qwPaRunner) result() *api.Message {
	if r.threadID == "" {
		return nil
	}
	ts := r.child.states[r.threadID]
	if ts == nil || ts.data == nil {
		return nil
	}
	for i := len(ts.data.Messages) - 1; i >= 0; i-- {
		if ts.data.Messages[i].Role() == "assistant" {
			return &ts.data.Messages[i]
		}
	}
	return nil
}

func qwPaHasImage(m *api.Message) bool {
	if m == nil {
		return false
	}
	for _, pt := range m.Message.Parts {
		if pt.Type == "file" && strings.HasPrefix(pt.MediaType, "image/") {
			return true
		}
	}
	return false
}

func qwPaText(m *api.Message) string {
	if m == nil {
		return ""
	}
	var b []string
	for _, pt := range m.Message.Parts {
		if pt.Type == "text" && pt.Text != "" {
			b = append(b, pt.Text)
		}
	}
	return strings.Join(b, "\n\n")
}

// watch follows the generation: done once thread_generating went true and
// back, or an error arrived. expectsImageResult retries (regenerate) up
// to 10 times while the answer holds no image.
func (r *qwPaRunner) watch() {
	if r.threadID == "" {
		return
	}
	ch := r.child
	ts := ch.states[r.threadID]
	// generation_error can land after thread_generating:false, so a late
	// one still ends in the error state.
	if ts != nil && ts.lastError != "" {
		e := ts.lastError
		ts.lastError = ""
		r.busy = false
		if !strings.Contains(e, "aborted") && !strings.Contains(e, "AbortError") {
			// The runner shows the bare error (errorData.error), not the chat
			// banner's Provider/Model diagnostics lines.
			r.err, _, _ = strings.Cut(e, "\n")
		}
		return
	}
	if !r.busy {
		return
	}
	gen := ch.generating[r.threadID]
	if gen {
		r.sawGen = true
		return
	}
	if !r.sawGen {
		return
	}
	r.busy = false
	m := r.result()
	if !r.app.ExpectsImageResult || m == nil || qwPaHasImage(m) {
		return
	}
	if r.retry >= qwPaMaxRetries {
		r.err = i18n.T("promptApps.runner.maxRetriesReached", "Max retries reached. No image was generated.")
		return
	}
	r.retry++
	r.busy, r.sawGen = true, false
	payload := map[string]any{
		"threadId":            r.threadID,
		"tools":               r.tools,
		"enabledMCPServerIds": []string{},
		"model":               r.model,
		"userMessage":         nil,
		"retryOfMessageId":    m.ID,
		"fromQuickChat":       false,
	}
	if r.effort != "" {
		payload["reasoningEffort"] = r.effort
	}
	time.AfterFunc(100*time.Millisecond, func() { ch.update(func() { r.send(payload) }) })
}

func (r *qwPaRunner) clear() {
	r.threadID, r.err, r.retry, r.busy, r.sawGen = "", "", 0, false, false
}

func (r *qwPaRunner) openInMain(threadID string) {
	a := r.main
	a.update(func() {
		a.menusShowWindow()
		if a.win != nil {
			a.win.Show()
			a.win.Focus()
		}
		a.navigate(threadID)
	})
}

func (r *qwPaRunner) trimPics(keep string) bool {
	if len(r.pics) == 0 {
		return false
	}
	curFrame := r.picFrame.Load()
	totalBytes := 0
	for _, p := range r.pics {
		if p != nil {
			totalBytes += len(p.data)
		}
	}
	for len(r.pics) > picCacheMaxEntries || totalBytes > picCacheMaxBytes {
		var oldest string
		var oldestUsed uint64
		first := true
		for k, p := range r.pics {
			if k == keep {
				continue
			}
			var u uint64
			if p != nil {
				if picCachePinned(p.frame, curFrame, p.loading) {
					continue
				}
				u = p.used
			}
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			return true
		}
		if p := r.pics[oldest]; p != nil {
			totalBytes -= len(p.data)
		}
		delete(r.pics, oldest)
	}
	return false
}

func (r *qwPaRunner) pic(u string) *qwPaPic {
	if r.pics == nil {
		r.pics = map[string]*qwPaPic{}
	}
	frame := r.picFrame.Load()
	if p := r.pics[u]; p != nil {
		p.used = picCacheSeq.Add(1)
		if frame > 0 {
			p.frame = frame
		}
		return p
	}
	pic := &qwPaPic{loading: true, used: picCacheSeq.Add(1), frame: frame}
	r.pics[u] = pic
	if r.trimPics(u) {
		r.picsOver = true
	}
	ch := r.child
	if ch == nil || ch.client == nil {
		pic.loading = false
		pic.failed = true
		return pic
	}
	cl, ctx := ch.client, ch.ctx
	holdForFetch := picNeedsDecodeSlotForFetch(u, cl.Remote)
	go func() {
		b, src, err, canceled := picFetchAndDecode(
			ctx,
			holdForFetch,
			func() ([]byte, error) { return cvTeamFetch(ch, cl, u) },
			func(raw []byte) (ui.ImageSource, error) {
				s, derr := ui.DecodeImage(raw)
				if derr == nil {
					releaseBitmapPixels(s)
				}
				return s, derr
			},
		)
		ch.update(func() {
			pic.loading = false
			if r.pics[u] != pic {
				return
			}
			if canceled {
				delete(r.pics, u)
				return
			}
			if err != nil {
				pic.failed = true
				return
			}
			pic.src, pic.data = src, b
			pic.used = picCacheSeq.Add(1)
			r.picsOver = r.trimPics(u)
		})
	}()
	return pic
}

// ---- view ----

func (r *qwPaRunner) view(c *ui.Context) {
	r.picFrame.Add(1)
	if r.picsOver {
		r.picsOver = r.trimPics("")
	}
	ch := r.child
	ch.themeSetting = r.main.themeSetting
	p := ch.palette(c)
	ch.uiSApply(c)
	r.initValues()
	r.watch()
	T := i18n.T
	mod := ui.Ctrl
	if runtime.GOOS == "darwin" {
		mod = ui.Super
	}
	if c.Shortcut(mod, ui.KeyV) {
		r.paste()
	}
	ui.Column(c).Fill().Background(p.Background).TextColor(p.Foreground).Children(func() {
		r.titleBar(c, p)
		ui.Scroll(c.Key("main")).Grow(1).MinHeight(0).Children(func() {
			r.form(c, p)
			r.resultArea(c, p)
		})
		// Footer: flex justify-between gap-2 p-4.
		ui.Row(c).Padding(13).Gap(6.5).Justify(ui.SpaceBetween).AlignItems(ui.Center).Shrink(0).Children(func() {
			if qwPaSmBtn(c.Key("hist"), p, qwPaHistory, T("promptApps.history.title", "History"), p.Foreground, false).Clicked() {
				r.hist = &qwPaHist{appID: r.app.ID, name: r.app.Name, icon: qwPaIcon(r.app.Icon), open: map[string]bool{}, order: m2PaOrder(*r.app)}
				r.histOpen = true
				ch.qwPaLoadHistory(r.hist)
			}
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				if g5Button(c.Key("cancel"), p, g5Btn{v: g5Outline}, T("common.cancel", "Cancel")).Clicked() {
					r.win.Close()
				}
				label, icon := T("promptApps.runner.generate", "Generate"), qwPaSparkles
				if r.result() != nil || r.err != "" {
					label, icon = T("promptApps.runner.regenerate", "Regenerate"), qwPaRefreshCw
				}
				disabled := r.busy || !r.valid()
				if r.busy {
					mgBtn(c.Key("gen"), p, btnOpt{V: btnPrimary, Icon: cmpLoader2, Spin: true, Disabled: true,
						Label: T("promptApps.runner.generating", "Generating...")})
				} else {
					b := g5Button(c.Key("gen"), p, g5Btn{v: g5Primary, icon: icon, iconSize: 13, disabled: disabled}, label) // m2: size-4 beats size={16}
					b.Gap(3.25)
					if b.Clicked() && !disabled {
						r.generate()
					}
				}
			})
		})
	})
	if r.hist != nil {
		qwPaHistoryDialog(c, p, ch, r.hist, &r.histPres, r.histOpen, func() { r.histOpen = false }, func(tid string) {
			r.openInMain(tid) // the runner keeps its dialog open
		}, func(v map[string]any) {
			r.setValues(v)
			r.histOpen = false
		})
	}
}

// titleBar is the h-12 px-4 drag region: emoji, name, "Alma", close.
func (r *qwPaRunner) titleBar(c *ui.Context, p *theme.Palette) {
	ui.Row(c.Key("title")).Height(39).Padding(0, 13).AlignItems(ui.Center).Justify(ui.SpaceBetween).Shrink(0).DragWindow().Children(func() {
		ui.Row(c).Gap(8.125).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
			polTwemoji(c, qwPaIcon(r.app.Icon), 14.625) // Twemoji (pol_twemoji.go)
			ui.Text(c, r.app.Name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).LetterSpacing(-0.025 * textSm).TextColor(p.Foreground.Alpha(0.8)).MaxLines(1).Ellipsis("…").Shrink(1)
			ui.Text(c, "Alma").FontSize(textXs).FontWeight(300).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(0.6))
		})
		b := ui.ButtonBase(c.Key("x")).Size(22.75, 22.75).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("common.close", "Close"))
		fg := p.MutedForeground.Alpha(0.6)
		if b.Hovered() {
			fg = p.Foreground
			b.Background(rowHover(p))
		}
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Transition(colorFade(hoverDuration)).Children(func() { ui.Icon(c, qwPaX).Size(14, 14).TextColor(fg) })
		if b.Clicked() {
			r.win.Close()
		}
	})
}

func (r *qwPaRunner) form(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	if len(r.app.Placeholders) == 0 {
		ui.Box(c).Padding(13).Children(func() {
			ui.Text(c, T("promptApps.runner.noPlaceholders", "This prompt app has no input fields. Click Generate to run it.")).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth().Padding(13, 0)
		})
		return
	}
	ui.Column(c.Key("form")).Padding(13).Gap(13).Children(func() {
		for _, ph := range r.app.Placeholders {
			ph := ph
			// space-y-2 is 6.5, but the reference measures 9.75 between the
			// Label and a text/textarea/select/number/date control (image
			// upload and checkbox rows keep 6.5).
			gap := float32(6.5)
			switch ph.Type {
			case "image", "file", "checkbox":
			default:
				gap = 9.75
			}
			ui.Column(c.Key(ph.ID)).Gap(gap).Children(func() {
				ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
					l := ph.Label
					if l == "" {
						l = ph.Name
					}
					sLabel(c, p, l).LineHeight(1)
					if ph.Required {
						ui.Text(c, "*").FontSize(textSm).LineHeight(1).TextColor(p.MutedForeground)
					}
				})
				r.input(c, p, ph)
			})
		}
	})
}

func (r *qwPaRunner) input(c *ui.Context, p *theme.Palette, ph api.QwPaPlaceholder) {
	T := i18n.T
	paste := func(text string) bool { return text == "" && r.paste() }
	switch ph.Type {
	case "textarea":
		// min-h-[100px]; text-base (13px, leading 1.5) below the md breakpoint.
		fxPaTextarea(c, p, r.strs[ph.ID], ph.Placeholder, 100, paste) // with the resizer (fx_patextarea.go)
	case "select":
		var opts []selOpt
		for _, o := range ph.Options {
			opts = append(opts, selOpt{o, o})
		}
		cur := *r.strs[ph.ID]
		if cur == "" {
			// SelectValue placeholder.
			ph2 := ph.Placeholder
			if ph2 == "" {
				ph2 = T("promptApps.runner.selectOption", "Select an option")
			}
			opts = append([]selOpt{{"", ph2}}, opts...)
		}
		// SelectTrigger is w-fit: wrap it in a row so it hugs its content.
		ui.Row(c).Children(func() {
			if v, ok := r.sw.sSelect(c, p, ph.ID, cur, opts); ok {
				*r.strs[ph.ID] = v
			}
		})
	case "checkbox":
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			b := ui.ButtonBase(c.Key("cb")).Label(ph.Label)
			b.Children(func() { cmpCheckBox(c, p, r.checks[ph.ID]) })
			if b.Clicked() {
				r.checks[ph.ID] = !r.checks[ph.ID]
			}
			if ph.Placeholder != "" {
				ui.Text(c, ph.Placeholder).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			}
		})
	case "image", "file":
		r.uploader(c, p, ph)
	case "date":
		szPaDateInput(c.Key("in"), p, r.strs[ph.ID]) // <Input type="date"> (sz_pa_date.go)
	case "number":
		w2PaNumberInput(c, p, r.strs[ph.ID], ph, paste) // w2_pa.go: <Input type="number" min max>
	default: // text
		// Input is text-base (13px) below the md breakpoint.
		g5Input(c.Key("in"), p, r.strs[ph.ID], ph.Placeholder).FillWidth().FontSize(13).LineHeight(1.5).OnPaste(paste)
	}
}

// uploader is ImageUploader / FileUploader.
func (r *qwPaRunner) uploader(c *ui.Context, p *theme.Palette, ph api.QwPaPlaceholder) {
	T := i18n.T
	files := r.files[ph.ID]
	img := ph.Type == "image"
	zone := func(key string, compact bool) {
		z := ui.ButtonBase(c.Key(key)).Padding(19.5).Radius(qwPaRadiusLg).Border(2, p.MutedForeground.Alpha(0.25)).BorderStyle(ui.BorderDashed).
			Column().Justify(ui.Center).AlignItems(ui.Center).Gap(6.5).Label(T("promptApps.runner.clickToUpload", "Click to upload"))
		over := z.FileDragOver()
		switch {
		case over:
			z.Border(2, p.Primary).Background(p.Primary.Alpha(0.05))
		case z.Hovered():
			z.Border(2, p.Primary.Alpha(0.5)).Background(rowHover(p))
		}
		z.BorderStyle(ui.BorderDashed).Transition(colorFade(hoverDuration))
		if d := z.DroppedFiles(); len(d) > 0 {
			r.addPaths(ph, d)
		}
		if z.Clicked() {
			r.pick(ph)
		}
		z.Children(func() {
			ui.Box(c).Size(32.5, 32.5).Radius(16.25).Background(p.Muted).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, qwPaUpload).Size(16.25, 16.25).TextColor(p.MutedForeground)
			})
			ui.Row(c).Wrap().Justify(ui.Center).Children(func() {
				ui.Text(c, T("promptApps.runner.clickToUpload", "Click to upload")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).Shrink(0)
				ui.Text(c, " "+T("promptApps.runner.orDragDrop", "or drag and drop")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Shrink(0)
			})
			hint := T("promptApps.runner.pasteHint", "PNG, JPG, GIF, WebP • Paste from clipboard supported")
			if !img {
				hint = ph.Accept
				if hint == "" {
					hint = T("promptApps.runner.anyFile", "Any file type")
				}
			}
			ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
	}
	if len(files) == 0 {
		zone("zone", false)
		return
	}
	remove := func(i int) {
		r.files[ph.ID] = append(files[:i:i], files[i+1:]...)
	}
	if img {
		ui.Column(c.Key("imgs")).Gap(6.5).Children(func() {
			drop := ui.Box(c.Key("grid"))
			if d := drop.DroppedFiles(); len(d) > 0 {
				r.addPaths(ph, d)
			}
			drop.Children(func() {
				if !ph.Multiple {
					f := files[0]
					tile := ui.Box(c.Key("one")).Radius(qwPaRadiusLg).Clip().Border(1, p.Border).Background(p.Muted.Alpha(0.3)).
						Cursor(ui.CursorPointer) // fa5: !multiple && 'cursor-pointer', onClick={handleClick}
					hov := tile.Hovered()
					removed := false
					tile.Children(func() {
						if f.src != nil {
							ui.Image(c, f.src).Fit(ui.Contain).Height(156).FillWidth()
						}
						r.tileChrome(c, p, f.name, hov, func() { removed = true; remove(0) })
					})
					if tile.Clicked() && !removed { // the remove button stops propagation
						r.pick(ph)
					}
					return
				}
				ui.Row(c).Wrap().Gap(6.5).Children(func() {
					ww, _ := c.Size()
					sz := (ww - 26 - 13) / 3
					for i, f := range files {
						i := i
						tile := ui.Box(c.Key(i)).Size(sz, sz).Radius(qwPaRadiusLg).Clip().Border(1, p.Border).Background(p.Muted.Alpha(0.3))
						hov := tile.Hovered()
						tile.Children(func() {
							if f.src != nil {
								ui.Image(c, f.src).Fit(ui.Cover).Fill()
							}
							r.tileChrome(c, p, f.name, hov, func() { remove(i) })
						})
					}
					add := ui.ButtonBase(c.Key("add")).Size(sz, sz).Radius(qwPaRadiusLg).Border(2, p.MutedForeground.Alpha(0.25)).BorderStyle(ui.BorderDashed).
						Justify(ui.Center).AlignItems(ui.Center).Gap(3.25).Label(T("promptApps.runner.addMore", "Add more"))
					if add.Hovered() {
						add.Border(2, p.Primary.Alpha(0.5)).Background(rowHover(p))
					}
					add.BorderStyle(ui.BorderDashed).Children(func() {
						ui.Icon(c, qwPaPlus).Size(19.5, 19.5).TextColor(p.MutedForeground)
						ui.Text(c, T("promptApps.runner.addMore", "Add more")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
					if add.Clicked() {
						r.pick(ph)
					}
				})
			})
			hint := T("promptApps.runner.clickToReplace", "Click to replace")
			if ph.Multiple {
				hint = T("promptApps.runner.pasteToAdd", "Paste images with Cmd+V to add more")
			}
			h := ui.ButtonBase(c.Key("hint")).AlignSelf(ui.Center).Label(hint)
			h.Children(func() { ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground) })
			if h.Clicked() && !ph.Multiple {
				r.pick(ph)
			}
		})
		return
	}
	ui.Column(c.Key("files")).Gap(6.5).Children(func() {
		for i, f := range files {
			i := i
			row := ui.Row(c.Key(i)).Gap(6.5).Padding(6.5).Radius(radiusMd).Background(p.Muted.Alpha(0.5)).AlignItems(ui.Center)
			hov := row.Hovered()
			row.Children(func() {
				ui.Box(c).Size(26, 26).Radius(radiusSm).Background(p.Muted).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Icon(c, qwPaFile).Size(13, 13).TextColor(p.MutedForeground)
				})
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, f.name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
					ui.Text(c, fmt.Sprintf("%.1f KB", float64(len(f.data))/1024)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				})
				x := qwPaGhost(c.Key("x"), p, qwPaX, 13, 19.5, T("common.remove", "Remove"), p.Foreground, false)
				op := float32(0)
				if hov {
					op = 1
				}
				x.Opacity(fadeValue(x, qwPaRowFadeKey{}, op, hoverDuration))
				if x.Clicked() {
					remove(i)
				}
			})
		}
		if ph.Multiple || len(files) == 0 {
			b := g5Button(c.Key("more"), p, g5Btn{v: g5Outline, sm: true, icon: qwPaUpload, iconSize: 13, iconGap: 6.5}, T("promptApps.runner.addMore", "Add more files"))
			b.FillWidth().Justify(ui.Center)
			if d := b.DroppedFiles(); len(d) > 0 {
				r.addPaths(ph, d)
			}
			if b.Clicked() {
				r.pick(ph)
			}
		}
	})
}

// tileChrome is an image tile's hover X (destructive, rounded-full) and
// its bottom filename bar (bg-black/60, 10px).
func (r *qwPaRunner) tileChrome(c *ui.Context, p *theme.Palette, name string, hov bool, onRemove func()) {
	x := ui.ButtonBase(c.Key("rm")).Absolute().Top(3.25).Right(3.25).Size(19.5, 19.5).Radius(9.75).Background(p.Destructive).
		Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("common.remove", "Remove"))
	op := float32(0)
	if hov {
		op = 1
	}
	x.Opacity(fadeValue(x, qwPaRowFadeKey{}, op, hoverDuration))
	x.Children(func() { ui.Icon(c, qwPaX).Size(11.375, 11.375).TextColor(ui.Hex("#ffffff")) })
	if x.Clicked() {
		onRemove()
	}
	ui.Box(c.Key("name")).Absolute().Left(0).Right(0).Bottom(0).Padding(1.625, 3.25).Background(ui.RGBA(0, 0, 0, 0.6)).Children(func() {
		ui.Text(c, name).FontSize(8.125).LineHeight(1.5).TextColor(ui.Hex("#ffffff")).MaxLines(1).Ellipsis("…")
	})
}

func (r *qwPaRunner) resultArea(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	m := r.result()
	if !r.busy && m == nil && r.err == "" {
		return
	}
	ui.Column(c.Key("result")).Padding(0, 13, 13, 13).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Justify(ui.SpaceBetween).Margin(0, 0, 9.75, 0).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				if r.busy {
					qwPaDots(c, 4.875, 3.25, p.Primary)
					label := T("promptApps.runner.generating", "Generating...")
					if r.retry > 0 {
						label = T("promptApps.runner.retrying", "Retrying for image ({{count}}/{{max}})...", "count", strconv.Itoa(r.retry), "max", strconv.Itoa(qwPaMaxRetries))
					}
					ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				} else {
					ui.Text(c, T("promptApps.runner.result", "Result")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				}
			})
			ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
				if r.busy {
					if qwPaSmallGhost(c.Key("stop"), p, qwPaCircleStop, T("common.stop", "Stop")).Clicked() && r.threadID != "" {
						r.child.stop(r.threadID)
					}
					return
				}
				// fa5: resultMessage alone gates Copy / Open / Clear, an error too
				if m != nil {
					copied := time.Since(r.copiedAt) < 2*time.Second
					icon, label := qwPaCopy, T("common.copy", "Copy")
					if copied {
						icon, label = qwPaCheck, T("common.copied", "Copied")
						c.After(2*time.Second - time.Since(r.copiedAt))
					}
					if qwPaSmallGhost(c.Key("copy"), p, icon, label).Clicked() {
						c.WriteClipboard(qwPaText(m))
						r.copiedAt = time.Now()
					}
				}
				if r.threadID != "" && m != nil {
					if qwPaSmallGhost(c.Key("open"), p, qwPaExternalLink, T("promptApps.runner.openThread", "Open")).Clicked() {
						r.openInMain(r.threadID)
					}
				}
				if m != nil && qwPaSmallGhost(c.Key("clear"), p, qwPaX, "").Label(T("common.clear", "Clear")).Clicked() {
					r.clear()
				}
			})
		})
		ui.Column(c.Key("box")).Padding(13).Radius(qwPaRadiusLg).Background(p.Muted.Alpha(0.3)).Gap(9.75).Children(func() {
			switch {
			case r.err != "":
				ui.Text(c, r.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Selectable()
			case m != nil && (qwPaText(m) != "" || qwPaHasImage(m)):
				if t := qwPaText(m); t != "" {
					r.child.applyMarkdownTheme(p)
					ui.Box(c.Key("md")).Children(func() { markdown.View(c, t, &r.child.md) })
				}
				r.szPaFileParts(c, p, m, qwPaText(m) != "") // sz_pa_runner.go
			default:
				ui.Text(c, T("promptApps.runner.pleaseWait", "Please wait...")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			}
		})
	})
}

func (r *qwPaRunner) fileParts(c *ui.Context, p *theme.Palette, m *api.Message) {
	for i, pt := range m.Message.Parts {
		if pt.Type != "file" || pt.URL == "" {
			continue
		}
		if strings.HasPrefix(pt.MediaType, "image/") {
			pic := r.pic(pt.URL)
			box := ui.Box(c.Key(i)).Radius(qwPaRadiusLg).Clip().Border(1, ui.RGBA(0, 0, 0, 0.1)).AlignSelf(ui.Start)
			box.Children(func() {
				if pic.src != nil {
					ui.Image(c, pic.src).Fit(ui.Contain).MaxHeight(156)
				} else if !pic.failed {
					ui.Box(c).Size(156, 156).Background(p.Muted)
				}
			})
			continue
		}
		name := pt.Filename
		if name == "" {
			name = pt.MediaType
		}
		ui.Row(c.Key(i)).Gap(6.5).Padding(6.5, 9.75).Radius(radiusMd).Border(1, p.Border).BorderStyle(ui.BorderDashed).AlignItems(ui.Center).AlignSelf(ui.Start).Children(func() {
			ui.Icon(c, qwPaFile).Size(13, 13).TextColor(p.MutedForeground)
			ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
		})
	}
}

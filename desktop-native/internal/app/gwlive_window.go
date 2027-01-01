package app

import (
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Live Coding window (src/pages/LiveCodingWindow.tsx, livecoding.html
// and the livecoding-* IPC of electron/main.ts): a Strudel editor with
// play/stop, BPM, a console strip, the visualizer, help and Share to Chat.
// All of it is native but the audio engine and its visualizer canvas,
// which run in one web view (gwlive_engine.go).

func init() {
	palHooks["open-live-coding"] = func(a *App) { a.gwlOpenLiveCoding("") }
}

// gwlDefaultCode is lib/strudel/presets.ts's defaultCode.
const gwlDefaultCode = "// Welcome to Live Coding!\n// Type or modify the code below to create music\n\nsound(\"bd sd hh sd\")\n"

// gwlState is the window and useLiveCoding's state.
type gwlState struct {
	win     *mygo.Window
	opening bool
	view    *mygo.WebView
	loaded  chan struct{}
	jobs    chan func()

	ed       *editor.State
	edDark   int8 // the theme ed.Theme was made for: 1 light, 2 dark
	viewDark int8 // the theme the visualizer was told
	focusAt  time.Time

	playing, ready, loading bool
	err                     string
	bpm                     float64

	// mini are the mini-notation locations of the last evaluation that had
	// any, in UTF-16 offsets of miniCode, the text it evaluated.
	mini      [][2]int
	miniCode  string
	activeKey string
	pollGen   atomic.Int64

	// hl caches the editor's highlights for (version, activeKey).
	hl    []editor.TextBackground
	hlVer uint64
	hlKey string

	help                       bool
	helpPres                   presence
	playTip, helpTip, shareTip cvTip
	lz                         lzLiveState // gwlive_lz_editor.go

	// The engine worker's own: the engine is initialized, a pattern was
	// evaluated (patternRef).
	wReady, wPattern bool
}

var (
	gwlMu     sync.Mutex
	gwlStates = map[*App]*gwlState{}
)

// gwlS is a's Live Coding state.
func (a *App) gwlS() *gwlState {
	gwlMu.Lock()
	defer gwlMu.Unlock()
	s := gwlStates[a]
	if s == nil {
		s = &gwlState{bpm: 120}
		gwlStates[a] = s
	}
	return s
}

func (s *gwlState) code() string {
	if s.ed == nil {
		return gwlDefaultCode
	}
	return s.ed.Buffer.String()
}

// gwlOpenLiveCoding opens the Live Coding window, or focuses the open one
// (livecoding-window-open). A non-empty code replaces the editor's text,
// as the pending code of a new window or livecoding-code-received does.
func (a *App) gwlOpenLiveCoding(code string) {
	s := a.gwlS()
	if code != "" {
		s.setCode(code)
	}
	if s.win != nil {
		s.win.Focus()
		s.win.Invalidate()
		return
	}
	if a.win == nil || s.opening {
		return // headless: GwlView is driven by the tests
	}
	s.opening = true
	go a.win.Update(func() {
		s.opening = false
		opts := mygo.WindowOptions{
			Title: "Live Coding - Alma", Width: 900, Height: 700, MinWidth: 600, MinHeight: 500,
			TitleBarStyle:   mygo.TitleBarHidden,
			BackgroundColor: "light-dark(#ffffff, #1d1e21)",
			Content:         ui.View(a.GwlView),
		}
		if runtime.GOOS == "darwin" {
			// The traffic lights centered on the 30px title bar, at px-4.
			opts.TrafficLightPosition = &mygo.Point{X: 13, Y: 9}
		}
		w := mygo.NewWindow(opts)
		s.win = w
		a.gb1Pageview("/livecoding") // gb1_analytics.go
		s.focusAt = time.Now().Add(100 * time.Millisecond)
		a.gwlStartEngine(s, w)
		w.OnClosed(func() {
			a.update(func() {
				if s.jobs != nil {
					select {
					case s.jobs <- nil:
					default:
					}
				}
				s.pollGen.Add(1)
				// A new window starts afresh, from defaultCode, as a new
				// page does.
				gwlMu.Lock()
				gwlStates[a] = &gwlState{bpm: 120}
				gwlMu.Unlock()
			})
		})
	})
}

// gwlStartEngine makes the engine's web view and worker.
func (a *App) gwlStartEngine(s *gwlState, w *mygo.Window) {
	base, err := gwlServe()
	if err != nil {
		s.err = err.Error()
		return
	}
	loaded := make(chan struct{})
	v, err := w.NewWebView(mygo.WebViewOptions{
		URL:         base,
		Page:        mygo.PageOptions{Autoplay: mygo.AutoplayAllow},
		Transparent: true,
	})
	if err != nil {
		s.err = err.Error()
		return
	}
	var once sync.Once
	v.Page().OnDOMReady(func() { once.Do(func() { close(loaded) }) })
	s.view, s.loaded = v, loaded
	a.gwlStartWorker(s)
}

// gwlStartWorker starts the engine worker, and the engine on it.
func (a *App) gwlStartWorker(s *gwlState) {
	jobs := make(chan func(), 32)
	s.jobs = jobs
	go func() {
		for fn := range jobs {
			if fn == nil {
				return
			}
			fn()
		}
	}()
	// The engine starts as the window opens. Electron's useLiveCoding made
	// init lazy (first play/evaluate) for chat code blocks, but this
	// window's Play is disabled until the engine is ready, so a lazy init
	// left it at Initializing... for good: only Mod-Enter could start it.
	a.gwlInit()
}

// setCode is setCode + editor.setValue: the text, with the error cleared.
func (s *gwlState) setCode(code string) {
	s.ensureEditor()
	s.ed.Buffer.Set(code)
	s.err = ""
}

func (s *gwlState) ensureEditor() {
	if s.ed != nil {
		return
	}
	b := editor.NewBuffer(gwlDefaultCode)
	b.SetLanguage(editor.LanguageFor("pattern.js"))
	s.ed = &editor.State{
		Buffer:     b,
		Font:       ui.Font{Family: theme.FontMono, Size: 14},
		LineHeight: 1.6,
		TabSize:    2,
	}
}

// ---- view ----

// The window's bars, from LiveCodingWindow.tsx at the 13px root.
const (
	gwlTitleH  = 30.25 // py-2 + text-sm + border-b
	gwlVisualH = 78    // h-24, border-t included
)

// GwlView is the Live Coding window's view.
func (a *App) GwlView(c *ui.Context) {
	s := a.gwlS()
	s.ensureEditor()
	p := a.palette(c)
	a.gwlSyncTheme(p, s)
	ui.Column(c).Fill().Background(p.Background).TextColor(p.Foreground).Children(func() {
		a.gwlTitleBar(c, p, s)
		a.gwlTransport(c, p, s)
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
			a.gwlEditor(c, p, s)
			a.gwlVisual(c, p, s)
			a.gwlConsole(c, p, s)
			a.gwlBottomBar(c, p, s)
		})
	})
	a.gwlHelp(c, p, s)
}

// gwlSyncTheme gives the editor and the visualizer the window's theme.
func (a *App) gwlSyncTheme(p *theme.Palette, s *gwlState) {
	d := int8(1)
	if p.Dark {
		d = 2
	}
	if s.edDark != d {
		s.edDark = d
		s.ed.Theme = gwlEditorTheme(p.Dark)
	}
	if s.view != nil && s.viewDark != d {
		s.viewDark = d
		a.gwlSetTheme(p.Dark)
	}
}

// gwlTitleBar is the drag region: the status dot and the title, centered
// (the traffic lights are the system's, as WindowControls draws them).
func (a *App) gwlTitleBar(c *ui.Context, p *theme.Palette, s *gwlState) {
	ui.Row(c).FillWidth().Height(gwlTitleH).Padding(0, 13).AlignItems(ui.Center).Justify(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Background(p.Card.Alpha(0.5)).BackdropBlur(8).DragWindow().Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6.5).PassThrough().Children(func() {
			dot := ui.Box(c.Key("dot")).Size(6.5, 6.5).Radius(3.25)
			switch {
			case s.playing:
				g5PaintPulse(dot.Background(p.Accent))
			case s.err != "":
				dot.Background(p.Destructive)
			default:
				dot.Background(p.MutedForeground.Alpha(0.5))
			}
			ui.Text(c, i18n.T("liveCoding.title", "Live Coding")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).NoWrap()
		})
	})
}

type gwlFgKey struct{}

// gwlTransport is the transport row: Play/Stop, the BPM box and Help.
func (a *App) gwlTransport(c *ui.Context, p *theme.Palette, s *gwlState) {
	ui.Row(c).FillWidth().Padding(9.75, 13).Gap(13).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Background(p.Muted.Alpha(0.3)).Children(func() {
		a.gwlPlayButton(c, p, s)
		a.gwlBpm(c, p, s)
		ui.Spacer(c)
		label := i18n.T("liveCoding.help", "Help")
		b := gwlGhostIcon(c.Key("help"), p, gwliCircleHelp, label, 13)
		if b.Clicked() {
			s.help = true
		}
		a.gwlTooltip(c, p, &s.helpTip, b, "help-tip", false, label)
	})
}

// gwlPlayButton is the h-10 w-10 rounded-full Play/Stop: outline while
// stopped, bg-accent while playing, disabled until the engine is ready.
func (a *App) gwlPlayButton(c *ui.Context, p *theme.Palette, s *gwlState) {
	label := i18n.T("liveCoding.play", "Play")
	if s.playing {
		label = i18n.T("liveCoding.stop", "Stop")
	}
	disabled := gwlPlayDisabled(s)
	b := ui.ButtonBase(c.Key("play")).Size(32.5, 32.5).Radius(16.25).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Disabled(disabled)
	// m3: disabled:opacity-50 is Disabled's own half alpha (mygo ownAlpha); an Opacity here dimmed it twice
	hovered := b.Hovered() && !disabled
	fg := p.Foreground
	if s.playing {
		bg := p.Accent
		if hovered {
			bg = p.Accent.Alpha(0.9)
		}
		b.Background(bg)
		fg = p.AccentForeground
	} else {
		gwlOutline(b, p, hovered)
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, gwlFgKey{}, fg, hoverDuration)
	if b.Clicked() && !disabled {
		a.gwlToggle()
	}
	b.Children(func() {
		switch {
		case s.loading:
			g5Spin(ui.Icon(c, gwliLoaderCircle).Size(13, 13).TextColor(fg))
		case s.playing:
			ui.Icon(c, gwliSquare).Size(13, 13).TextColor(fg)
		default:
			// size-4 wins over h-5 w-5: 13 at the 13px root; Lucide's play path is already optically right-weighted.
			ui.Icon(c, gwliPlay).Size(13, 13).TextColor(fg)
		}
	})
	if !disabled { // a disabled button has pointer-events-none: no tooltip
		a.gwlTooltip(c, p, &s.playTip, b, "play-tip", false, label)
	}
}

// gwlOutline is Button variant="outline"'s colors on b.
func gwlOutline(b ui.Element, p *theme.Palette, hovered bool) {
	if p.Dark {
		bg := p.Input.Alpha(0.3)
		if hovered {
			bg = p.Input.Alpha(0.5)
		}
		b.Background(bg).Border(1, p.Input)
	} else {
		b.Border(1, p.Border).Background(p.Background)
		if hovered {
			b.Background(hoverFill(p))
		}
	}
}

// gwlGhostIcon is Button variant="ghost" size="icon": 22.75 square,
// rounded-xl, hover:bg-muted/50, holding an icon of size is.
func gwlGhostIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, is float32) ui.Element {
	b := ui.ButtonBase(c).Size(iconBtn, iconBtn).Radius(radiusXl).Justify(ui.Center).AlignItems(ui.Center).Label(label)
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() {
		ui.Icon(c, icon).Size(is, is).TextColor(p.Foreground)
	})
}

// gwlBpm is the BPM box: label, -5, the slider (20..300), +5, the value.
// As in Electron, BPM is kept but does not change the engine's tempo
// (engine.ts setBpm only stores it).
func (a *App) gwlBpm(c *ui.Context, p *theme.Palette, s *gwlState) {
	ui.Row(c).Padding(3.25, 9.75).Gap(6.5).AlignItems(ui.Center).Radius(8.125).Background(p.Background.Alpha(0.5)).Children(func() {
		ui.Text(c, i18n.T("liveCoding.bpm", "BPM")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Width(26).NoWrap()
		if gwlGhostIcon(c.Key("bpm-"), p, gwliMinus, "-5", 13).Clicked() {
			s.setBpm(s.bpm - 5)
		}
		ui.Box(c).Width(78).Children(func() {
			if v, ok := g2Slider(c.Key("bpm"), p, s.bpm, 20, 300, 1); ok {
				s.setBpm(v)
			}
		})
		if gwlGhostIcon(c.Key("bpm+"), p, gwliPlus, "+5", 13).Clicked() {
			s.setBpm(s.bpm + 5)
		}
		ui.Text(c, strconv.Itoa(int(s.bpm))).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).Width(26).TextAlign(ui.Center).NoWrap()
	})
}

func (s *gwlState) setBpm(v float64) { s.bpm = max(20, min(300, v)) }

// gwlEditor is LiveCodingEditor: CodeMirror with JavaScript, the One
// Dark / One Light theme, 14px mono at 1.6, Mod-Enter and Shift-Enter to
// evaluate, and the active mini-notation highlights while playing.
func (a *App) gwlEditor(c *ui.Context, p *theme.Palette, s *gwlState) {
	st := s.ed
	st.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyEnter {
			return false
		}
		m := ev.Mods & (ui.Shift | ui.Ctrl | ui.Alt | ui.Super)
		if m == ui.Cmd || m == ui.Shift {
			a.gwlHandleEvaluate()
			return true
		}
		return false
	}
	st.TextBackgrounds = s.highlights()
	a.lzEditorView(c, p, s, func(e ui.Element) {
		if !s.focusAt.IsZero() {
			// The editor focuses itself 100ms after it mounts.
			if left := s.focusAt.Sub(c.Now()); left > 0 {
				c.After(left)
			} else {
				s.focusAt = time.Time{}
				e.Focus()
			}
		}
	})
}

// highlights are the editor's cm-strudel-active marks: the active mini
// locations mapped through the edits since they were evaluated.
func (s *gwlState) highlights() []editor.TextBackground {
	if !s.playing || s.activeKey == "" || len(s.mini) == 0 {
		return nil
	}
	ver := s.ed.Buffer.Version()
	if s.hlVer == ver && s.hlKey == s.activeKey && s.hl != nil {
		return s.hl
	}
	s.hlVer, s.hlKey = ver, s.activeKey
	cur := s.ed.Buffer.String()
	old := s.miniCode
	pre := 0
	for pre < len(old) && pre < len(cur) && old[pre] == cur[pre] {
		pre++
	}
	suf := 0
	for suf < len(old)-pre && suf < len(cur)-pre && old[len(old)-1-suf] == cur[len(cur)-1-suf] {
		suf++
	}
	mapOff := func(o int) (int, bool) {
		switch {
		case o <= pre:
			return o, true
		case o >= len(old)-suf:
			return o + len(cur) - len(old), true
		}
		return 0, false
	}
	toByte := gwlUTF16Index(old)
	s.hl = s.hl[:0]
	col := ui.RGBA(152, 195, 121, 0.15)
	for _, id := range strings.Split(s.activeKey, ",") {
		a, b, ok := strings.Cut(id, ":")
		if !ok {
			continue
		}
		u0, e0 := strconv.Atoi(a)
		u1, e1 := strconv.Atoi(b)
		if e0 != nil || e1 != nil {
			continue
		}
		b0, b1 := toByte(u0), toByte(u1)
		m0, ok0 := mapOff(b0)
		m1, ok1 := mapOff(b1)
		if !ok0 || !ok1 || m1 <= m0 {
			continue
		}
		// The span's box, under the text: lzMarkH high, radius 2.
		s.hl = append(s.hl, editor.TextBackground{Start: m0, End: m1, Color: col, Height: lzMarkH, Radius: 2})
	}
	if s.hl == nil {
		s.hl = []editor.TextBackground{}
	}
	return s.hl
}

// gwlUTF16Index returns a function from UTF-16 offsets of s (JavaScript
// string indices) to byte offsets.
func gwlUTF16Index(s string) func(int) int {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return func(u int) int { return max(0, min(u, len(s))) }
	}
	idx := make([]int, 0, len(s)+1)
	for i, r := range s {
		idx = append(idx, i)
		if r >= 0x10000 {
			idx = append(idx, i)
		}
	}
	idx = append(idx, len(s))
	return func(u int) int { return idx[max(0, min(u, len(idx)-1))] }
}

// gwlEditorTheme is lib/strudel/codemirror-theme.ts.
func gwlEditorTheme(dark bool) *editor.Theme {
	var t *editor.Theme
	type pal struct{ bg, fg, sel, cursor, line, ln, lnActive, keyword, str, num, comment, fn, variable, op, bracket string }
	k := pal{"#fafafa", "#383a42", "#e5e5e6", "#526fff", "#f0f0f0", "#9d9d9f", "#383a42", "#a626a4", "#50a14f", "#986801", "#a0a1a7", "#4078f2", "#e45649", "#0184bc", "#383a42"}
	if dark {
		t = editor.DefaultTheme(uiDark)
		k = pal{"#282c34", "#abb2bf", "#3e4451", "#528bff", "#2c323c", "#4b5263", "#636d83", "#c678dd", "#98c379", "#d19a66", "#5c6370", "#61afef", "#e06c75", "#56b6c2", "#abb2bf"}
	} else {
		t = editor.DefaultTheme(uiLight)
	}
	h := ui.Hex
	t.Background, t.Text = h(k.bg), h(k.fg)
	t.Selection, t.InactiveSelection, t.Cursor = h(k.sel), h(k.sel), h(k.cursor)
	t.ActiveLine, t.LineNumber, t.ActiveLineNumber = h(k.line), h(k.ln), h(k.lnActive)
	t.Occurrence = h(k.sel)
	// .cm-matchingBracket: the base theme's light fill, in both schemes
	// (the editor's base theme stays light; the reference's dark pixels
	// are #328c8252 over the line).
	t.MatchingBracket = h("#328c8252")
	set := func(kind editor.TokenKind, c string, italic bool) {
		t.Tokens[kind] = editor.TokenStyle{Color: h(c), Italic: italic}
	}
	set(editor.TokenText, k.fg, false)
	set(editor.TokenKeyword, k.keyword, false)
	set(editor.TokenOperator, k.op, false)
	set(editor.TokenType, k.fn, false)
	set(editor.TokenFunction, k.fn, false)
	set(editor.TokenVariable, k.fg, false)
	set(editor.TokenProperty, k.variable, false)
	set(editor.TokenConstant, k.num, false)
	set(editor.TokenNumber, k.num, false)
	set(editor.TokenString, k.str, false)
	set(editor.TokenEscape, k.str, false)
	set(editor.TokenRegexp, k.str, false)
	set(editor.TokenComment, k.comment, true)
	set(editor.TokenPunctuation, k.bracket, false)
	set(editor.TokenTag, k.variable, false)
	set(editor.TokenAttribute, k.num, false)
	set(editor.TokenMeta, k.comment, false)
	fb1LzTheme(t, dark, h(k.comment)) // fb1_lz.go
	return t
}

// gwlVisual is the h-24 border-t bg-background/50 visualization strip:
// the engine page draws the bars; without a web view (headless) the
// idle bars are drawn here.
func (a *App) gwlVisual(c *ui.Context, p *theme.Palette, s *gwlState) {
	box := ui.Column(c.Key("visual")).FillWidth().Height(gwlVisualH).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).
		Background(p.Background.Alpha(0.5))
	box.Children(func() {
		if s.view != nil {
			ui.WebView(c, s.view).Grow(1)
			return
		}
		w := box.LayoutBounds().W
		ui.Box(c).Grow(1).Padding(9.75).Children(func() {
			ui.Box(c).Fill().Children(func() {
				if !fa3LiveIdleBars(s, p.Dark, w) { // fa3_livecoding.go: blank until a stop
					return
				}
				const n = 64
				iw := w - 19.5
				h := float32(gwlVisualH - 1 - 19.5)
				bw := iw/n - 2
				dim := ui.RGBA(80, 161, 79, 0.15)
				if p.Dark {
					dim = ui.RGBA(152, 195, 121, 0.15)
				}
				if bw <= 0 {
					return
				}
				for i := 0; i < n; i++ {
					x := float32(i)*(bw+2) + 1
					ui.Box(c).Absolute().Left(x).Top(h-3).Size(bw, 3).Radius(min(bw/2, 1.5)).Background(dim)
				}
			})
		})
	})
}

// gwlConsole is LiveCodingConsole: the error, or "Playing...".
func (a *App) gwlConsole(c *ui.Context, p *theme.Palette, s *gwlState) {
	if s.err == "" && !s.playing {
		return
	}
	row := ui.Row(c).FillWidth().Shrink(0).Padding(6.5, 13).Gap(6.5).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
	if s.err != "" {
		row.Background(p.Destructive.Alpha(0.1)).Children(func() {
			ui.Icon(c, gwliCircleAlert).Size(13, 13).TextColor(p.Destructive).Shrink(0)
			ui.Text(c, s.err).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).
				NoWrap().Shrink(1).MinWidth(0).Ellipsis("…")
		})
		return
	}
	row.Background(p.Accent.Alpha(0.1)).Children(func() {
		ui.Icon(c, gwliCircleCheck).Size(13, 13).TextColor(p.Accent).Shrink(0)
		ui.Text(c, i18n.T("liveCoding.playing", "Playing...")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
	})
}

// gwlBottomBar is the status (Ready / Initializing...) and Share to Chat.
func (a *App) gwlBottomBar(c *ui.Context, p *theme.Palette, s *gwlState) {
	ui.Row(c).FillWidth().Shrink(0).Padding(6.5, 13).AlignItems(ui.Center).Justify(ui.SpaceBetween).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Background(p.Muted.Alpha(0.3)).Children(func() {
		ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
			switch gwlStatusOf(s) {
			case gwlStatusReady:
				ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(ui.Hex("#00c950"))
				ui.Text(c, i18n.T("liveCoding.ready", "Ready")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			case gwlStatusFailed:
				// The reason is in the console strip above; Play retries.
				ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(p.Destructive)
				ui.Text(c, i18n.T("liveCoding.initFailed", "Failed to initialize")).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).NoWrap()
			default:
				g5Spin(ui.Icon(c, gwliLoaderCircle).Size(9.75, 9.75).TextColor(p.MutedForeground))
				ui.Text(c, i18n.T("liveCoding.initializing", "Initializing...")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
			}
		})
		label := i18n.T("liveCoding.shareToChat", "Share to Chat")
		b := mgBtn(c.Key("share"), p, btnOpt{V: btnOutline, Sm: true, Icon: gwliShare2, Label: label})
		if b.Clicked() {
			a.gwlShareToChat(s.code())
		}
		a.gwlTooltip(c, p, &s.shareTip, b, "share-tip", true, label)
	})
}

// gwlShareToChat is livecoding-send-to-chat → livecoding-share-code: the
// main window's composer gets the code as a strudel block after its text
// (Chat.tsx). The main window is not focused, as in Electron.
func (a *App) gwlShareToChat(code string) {
	a.update(func() {
		if a.draft == nil {
			a.draft = map[string]string{}
		}
		block := "```strudel\n" + code + "\n```"
		if prev := a.draft[a.current]; prev != "" {
			a.draft[a.current] = prev + "\n\n" + block
		} else {
			a.draft[a.current] = block
		}
	})
}

// gwlTooltip is TooltipContent side="bottom" (or "top") with one line of
// text-xs, opening 300ms after the anchor is hovered.
func (a *App) gwlTooltip(c *ui.Context, p *theme.Palette, t *cvTip, anchor ui.Element, key string, top bool, text string) {
	t.hover(c, anchor.Hovered(), cvTipDelay)
	if !t.pres.shown(t.open) {
		return
	}
	ui.Overlay(c, func() {
		tip := tipShadow(ui.Row(c.Key(key)).Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border).AlignItems(ui.Center), p).PassThrough()
		if top {
			tip.AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, 6, 0)
			t.pres.radix(tip, t.open, 0, slide, 0.5, 1)
		} else {
			tip.AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(6, 0, 0, 0)
			t.pres.radix(tip, t.open, 0, -slide, 0.5, 0)
		}
		tip.Children(func() {
			ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).NoWrap()
		})
	})
}

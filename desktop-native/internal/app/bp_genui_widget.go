package app

// widget-renderer.tsx: widgetRenderer's sandboxed HTML. The iframe is a
// native web view (an untrusted page) loading assemble-document's shell
// document while the call streams, morphed with set-content updates, or
// the full document once it is complete. The page cannot call Go, so a
// preload script catches what the document posts to its parent
// (widget-resize, send-prompt, open-link) into an outbox and bumps
// document.title; the title change, or a poll while the widget measures
// itself, drains the outbox with Eval.

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	bpgDebounce  = 150 * time.Millisecond  // STREAM_DEBOUNCE_MS
	bpgForceShow = 4000 * time.Millisecond // FORCE_SHOW_MS
	bpgPhraseDur = 1800 * time.Millisecond
	bpgSweepIdle = 10 * time.Second
)

// bpgPrelude replaces window.postMessage (parent === window in a top-level
// page) for the bridge's three messages.
const bpgPrelude = `(function(){
var q = [], seq = 0, post = window.postMessage.bind(window);
window._almaDrain = function() { var r = q; q = []; return JSON.stringify(r); };
window.postMessage = function(d, o) {
  if (d && typeof d === 'object' && (d.type === 'widget-resize' || d.type === 'send-prompt' || d.type === 'open-link')) {
    if (d.type === 'widget-resize') q = q.filter(function(x) { return x.type !== 'widget-resize'; });
    q.push(d);
    try { document.title = 'bpg:' + (++seq); } catch (e) {}
    return;
  }
  return post(d, o || '*');
};
})();`

// bpgWidget is one widgetRenderer's web view and WidgetRenderer's refs.
type bpgWidget struct {
	a      *App
	key    string
	thread string // what it belongs to: a thread id, or hdcWidgetOwner's "hdc:" pane
	built  time.Time
	// prompt takes the page's send-prompt (a herdr pane's agent); nil, the thread's composer.
	prompt func(string)

	view     *mygo.WebView
	creating bool
	gone     bool
	pending  string // a document to load once the view exists
	q        chan func()
	stop     chan struct{} // closed by destroy: the worker and every queued send let go
	pollTill atomic.Int64  // unix ms: drain on a timer until then
	draining atomic.Bool

	html                                 string
	usedStreaming, shellInit, scriptsRun bool
	fullHTML                             string // the html the full document was built from
	lastSent                             string
	debounce                             bool
	loaded                               bool
	height                               float32
	forceArmed                           bool
	loadingSince                         time.Time
	// theme is what the page was last given: its document's, then each
	// change pushed into it in place.
	theme bpgThemeSnap
}

// bpgPhrases are LOADING_PHRASES with the "..." the box adds.
var bpgPhrases = func() []string {
	out := make([]string, len(bpgLoadingPhrases))
	for i, s := range bpgLoadingPhrases {
		out[i] = s + "..."
	}
	return out
}()

// bpWidget is WidgetRenderer.
func (a *App) bpWidget(c *ui.Context, p *theme.Palette, key string, in *bpgInput, streaming bool) {
	meta := bpgCardMeta{
		cardID:   in.cardID,
		version:  in.version,
		seamless: in.seamless,
	}
	if in.cardID != "" {
		meta.sourceKey = "card:" + in.cardID
	} else {
		meta.sourceKey = "widget:" + key
	}
	a.bpWidgetWithMeta(c, p, key, in, streaming, a.current, nil, meta)
}

// bpWidgetFor is WidgetRenderer for owner (kept while it is on screen),
// its send-prompt going to prompt when that is not nil.
func (a *App) bpWidgetFor(c *ui.Context, p *theme.Palette, key string, in *bpgInput, streaming bool, owner string, prompt func(string)) {
	a.bpWidgetWithMeta(c, p, key, in, streaming, owner, prompt, bpgCardMeta{
		cardID:   in.cardID,
		version:  in.version,
		seamless: in.seamless,
	})
}

// bpWidgetWithMeta renders a sandboxed widget wrapped in the Artifact Card
// Frame (title bar, Open in Browser, one-click Share).
func (a *App) bpWidgetWithMeta(c *ui.Context, p *theme.Palette, key string, in *bpgInput, streaming bool, owner string, prompt func(string), meta bpgCardMeta) {
	st := a.bpg()
	w := st.widgets[key]
	if w == nil {
		w = &bpgWidget{a: a, key: key}
		st.widgets[key] = w
		a.bpgStartSweep()
	}
	w.built = time.Now()
	w.thread, w.prompt = owner, prompt
	w.html = a.bpgRewriteCardAssets(in.html, meta.cardID)
	w.sync(p, streaming)

	ready := w.loaded && w.height > 0
	a.azBpgShimmer(w, streaming, ready, p.Dark) // az_genui.go
	showLoading := in.html != "" && !ready && !streaming
	if showLoading && w.loadingSince.IsZero() {
		w.loadingSince = time.Now()
	} else if !showLoading {
		w.loadingSince = time.Time{}
	}

	a.bpCardFrame(c, p, key, in, meta, streaming, func() {
		if in.html == "" {
			return
		}
		a.bpgHold(c, key, ready, streaming, func() {
			if showLoading {
				bpgLoadingBox(c, p, w.loadingSince)
			}
			a.bpgPage(c, p, w, ready)
		})
	})
}

// bpgPage is the widget's page, or the box standing in for it.
func (a *App) bpgPage(c *ui.Context, p *theme.Palette, w *bpgWidget, ready bool) {
	{
		h := float32(0)
		if ready {
			h = w.height
		}
		if w.view != nil && !w.view.IsDestroyed() {
			// The page keeps the column's width while it measures itself
			// at 1px, as the iframe does at height 0.
			e := ui.WebView(c.Key("bpg-view"), w.view).Height(max(h, 1))
			e.Opacity(e.Animate("bpg-op", bpgOpacity(ready), 300*time.Millisecond))
			return
		}
		if ready {
			// No window (tests, headless): a box the size the page has.
			ui.Box(c.Key("bpg-ph")).Height(h).Radius(12.125).Border(1, p.Border.Alpha(0.6)).Background(p.Muted.Alpha(0.3))
		}
	}
}

func bpgOpacity(ready bool) float32 {
	if ready {
		return 1
	}
	return 0
}

// bpgLoadingBox is the "Sketching pixels..." box: a pulsing primary bar
// over the spinning loader and the phrase, which turns every 1.8s.
func bpgLoadingBox(c *ui.Context, p *theme.Palette, since time.Time) {
	ui.Column(c.Key("bpg-loading")).Radius(12.125).Border(1, p.Border.Alpha(0.6)).Background(p.Muted.Alpha(0.3)).Clip().Children(func() {
		bar := ui.Box(c).Height(1.625).LinearGradient(ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
			{Color: p.Primary.Alpha(0.4), At: 0}, {Color: p.Primary, At: 0.5}, {Color: p.Primary.Alpha(0.4), At: 1}}})
		cosPaintPulse(bar)
		ui.Row(c).Padding(9.75, 13).Gap(9.75).AlignItems(ui.Center).Children(func() {
			ic := ui.Icon(c, bpgLoader2).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
			ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
			el := time.Since(since)
			i := int(el/bpgPhraseDur) % len(bpgPhrases)
			// The next phrase: the spinner and the bar no longer build the
			// view on every frame, so ask for the build it shows in.
			c.After(bpgPhraseDur - el%bpgPhraseDur + 5*time.Millisecond)
			ui.Text(c, bpgPhrases[i]).FontSize(13).LineHeight(1.4).FontWeight(500).TextColor(p.MutedForeground)
		})
	})
}

// sync runs WidgetRenderer's effects for this frame's html and streaming.
func (w *bpgWidget) sync(p *theme.Palette, streaming bool) {
	a, html := w.a, w.html
	t := a.bpgTheme(p)
	if a.win != nil && w.view == nil && !w.creating && html != "" {
		w.create()
	}
	// The first streaming update loads the shell document.
	if streaming && html != "" && !w.shellInit {
		w.shellInit, w.usedStreaming, w.scriptsRun, w.lastSent = true, true, false, ""
		w.load(bpgShellDoc(t))
		w.theme = t
	}
	if html != "" && w.loaded && w.usedStreaming {
		switch {
		case streaming:
			// Debounced morphdom updates.
			if html != w.lastSent && len(html) >= 20 && !w.debounce {
				w.debounce = true
				time.AfterFunc(bpgDebounce, func() {
					a.update(func() {
						w.debounce = false
						if w.gone || w.html == "" {
							return
						}
						w.lastSent = w.html
						w.eval("window._setContent(" + bpgJS(w.html) + ")")
					})
				})
			}
		case !w.scriptsRun:
			// Streaming ended: the final content, then its scripts.
			w.scriptsRun, w.lastSent = true, html
			w.eval("window._setContent(" + bpgJS(html) + ")")
			time.AfterFunc(50*time.Millisecond, func() { a.update(func() { w.eval("window._runScripts()") }) })
		}
	}
	// Non-streaming: the complete document at once.
	if html != "" && !w.usedStreaming && !streaming && html != w.fullHTML {
		w.fullHTML, w.shellInit, w.scriptsRun = html, false, true
		w.load(bpgFullDoc(html, t))
		w.theme = t
	}
	// Light/dark (the system's, with the theme on System) or another
	// theme reaches a loaded page in place, as the chat around it changes:
	// its document kept the theme it was built with, so an SVG chart
	// stayed in the old colours (Discord: starryard).
	if w.loaded && w.view != nil && w.theme.vars != "" && w.theme != t {
		w.theme = t
		w.eval(bpgThemeJS(t))
	}
	// Force-show, armed once when the first html shows up.
	if html != "" && !w.forceArmed {
		w.forceArmed = true
		time.AfterFunc(bpgForceShow, func() {
			a.update(func() {
				w.loaded = true
				if w.height <= 0 {
					w.height = 500
				}
			})
		})
	}
}

// load replaces the page (srcdoc = doc): not loaded, no height yet.
func (w *bpgWidget) load(doc string) {
	w.loaded, w.height = false, 0
	if w.a.win == nil {
		return
	}
	if w.view == nil {
		w.pending = doc
		return
	}
	v := w.view
	w.pollTill.Store(time.Now().Add(15 * time.Second).UnixMilli())
	w.do(func() { v.Page().LoadHTML(doc, "") })
}

// eval runs code in the page, in order, off the UI thread.
func (w *bpgWidget) eval(code string) {
	if w.view == nil || w.gone {
		return
	}
	v := w.view
	w.do(func() { _, _ = v.Page().Eval(code) })
}

func (w *bpgWidget) do(fn func()) {
	q, stop := w.q, w.stop
	select {
	case q <- fn:
	case <-stop:
	default:
		go func() { // a full queue keeps the UI thread free
			select {
			case q <- fn:
			case <-stop:
			}
		}()
	}
}

// create makes the web view and its worker, which runs every page call
// in order and drains the outbox.
func (w *bpgWidget) create() {
	w.creating = true
	w.q, w.stop = make(chan func(), 64), make(chan struct{})
	a, win, q, stop := w.a, w.a.win, w.q, w.stop
	go func() {
		v, err := win.NewWebView(mygo.WebViewOptions{
			Page:        mygo.PageOptions{Untrusted: true, PreloadScript: bpgPrelude},
			Transparent: true,
			// The widget is as tall as its document (widget-resize), so
			// its page never scrolls: the wheel over it scrolls the
			// conversation, as over any other block. Without this the
			// page took every notch on Windows and the chat stopped
			// scrolling under the pointer.
			ScrollToContainer: true,
		})
		if err != nil {
			return
		}
		pg := v.Page()
		pg.OnDidFinishLoad(func() {
			a.update(func() { w.loaded = true })
			w.kick()
		})
		pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
			e.PreventDefault()
			if strings.HasPrefix(e.Title, "bpg:") {
				w.kick()
			}
		})
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			e.PreventDefault()
			if strings.HasPrefix(e.URL, "http") {
				openExternal(e.URL)
			}
		})
		pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			if strings.HasPrefix(req.URL, "http") {
				openExternal(req.URL)
			}
			return nil
		})
		a.update(func() {
			if w.gone {
				v.Destroy()
				return
			}
			w.view = v
			if w.pending != "" {
				doc := w.pending
				w.pending = ""
				w.load(doc)
			}
		})
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case fn := <-q:
				select {
				case <-stop: // destroyed while this waited: the view is going
					return
				default:
				}
				if fn != nil {
					fn()
				}
			case <-tick.C:
				if time.Now().UnixMilli() < w.pollTill.Load() {
					w.drain(v)
				}
			}
		}
	}()
}

// kick drains the outbox soon, once however often it is asked.
func (w *bpgWidget) kick() {
	q, stop := w.q, w.stop
	if q == nil || !w.draining.CompareAndSwap(false, true) {
		return
	}
	go func() {
		select {
		case q <- func() {
			w.draining.Store(false)
			if v := w.viewNow(); v != nil {
				w.drain(v)
			}
		}:
		case <-stop:
		}
	}()
}

func (w *bpgWidget) viewNow() *mygo.WebView {
	var v *mygo.WebView
	done := make(chan struct{})
	w.a.update(func() { v = w.view; close(done) })
	select {
	case <-done:
	case <-time.After(time.Second):
	}
	return v
}

// bpgMsg is a message the document posted to its parent.
type bpgMsg struct {
	Type   string   `json:"type"`
	Height *float64 `json:"height"`
	Text   string   `json:"text"`
	URL    string   `json:"url"`

	ElementCount *int `json:"elementCount"` // az_genui.go
}

// drain takes the page's outbox and applies it as handleMessage does.
// Worker goroutine.
func (w *bpgWidget) drain(v *mygo.WebView) {
	if v.IsDestroyed() {
		return
	}
	out, err := v.Page().Eval("return window._almaDrain ? window._almaDrain() : '[]'")
	s, _ := out.(string)
	if err != nil || s == "" || s == "[]" {
		return
	}
	var msgs []bpgMsg
	if json.Unmarshal([]byte(s), &msgs) != nil {
		return
	}
	w.a.update(func() {
		for _, m := range msgs {
			switch m.Type {
			case "widget-resize":
				if m.Height != nil {
					w.height = float32(math.Max(50, math.Min(*m.Height+8, 4000)))
					w.a.bpg().setHeight(w.key, w.height) // ux_genuiheight.go
				}
				azBpgElements(w, m.ElementCount) // az_genui.go
			case "open-link":
				if m.URL != "" {
					go openExternal(m.URL)
				}
			case "send-prompt":
				if t := strings.TrimSpace(m.Text); t != "" {
					if w.prompt != nil {
						w.prompt(t)
					} else {
						w.a.send(t)
					}
				}
			}
		}
	})
}

// destroy drops the web view and stops the worker. UI thread.
func (w *bpgWidget) destroy() {
	if w.gone {
		return
	}
	w.gone = true
	if w.view != nil {
		v := w.view
		w.view = nil
		go v.Destroy()
	}
	// Never a nil func on the queue, nor a close of it: the worker called
	// the nil (a crash, X: Ethon21088), and a send racing the close panics.
	if w.stop != nil {
		close(w.stop)
	}
}

// bpgStartSweep destroys, every few seconds, the widgets of threads no
// longer shown and not built for a while, until none are left.
func (a *App) bpgStartSweep() {
	st := a.bpg()
	if st.sweep || (a.win == nil && a.post == nil) {
		return
	}
	st.sweep = true
	go func() {
		for {
			select {
			case <-time.After(5 * time.Second):
			case <-a.ctxDone():
				return
			}
			done := make(chan bool, 1)
			a.update(func() { done <- a.bpgSweep() })
			select {
			case stop := <-done:
				if stop {
					return
				}
			case <-a.ctxDone():
				return
			}
		}
	}()
}

// bpgSweep reports whether the sweeper may stop.
func (a *App) bpgSweep() bool {
	st := a.bpg()
	herdr := a.hdcWidgetOwner() // hdc_widget.go
	for k, w := range st.widgets {
		if w.thread != a.current && (herdr == "" || w.thread != herdr) && time.Since(w.built) > bpgSweepIdle {
			w.destroy()
			delete(st.widgets, k)
			delete(st.inputs, k)
		}
	}
	if len(st.widgets) == 0 {
		st.sweep = false
		return true
	}
	return false
}

// ---- documents ----

// bpgThemeSnap is WidgetThemeSnapshot.
type bpgThemeSnap struct {
	dark  bool
	vars  string // the override rule
	retro string
}

// bpgTheme snapshots the host theme: the palette as the widget's CSS
// variables and the retro theme, if any.
func (a *App) bpgTheme(p *theme.Palette) bpgThemeSnap {
	name := a.retroName(p.Dark)
	vars := [][2]any{
		{"--background", p.Background}, {"--foreground", p.Foreground},
		{"--card", p.Card}, {"--card-foreground", p.CardForeground},
		{"--popover", p.Popover}, {"--popover-foreground", p.PopoverForeground},
		{"--primary", p.Primary}, {"--primary-foreground", p.PrimaryForeground},
		{"--secondary", p.Secondary}, {"--secondary-foreground", p.SecondaryFg},
		{"--muted", p.Muted}, {"--muted-foreground", p.MutedForeground},
		{"--accent", p.Accent}, {"--accent-foreground", p.AccentForeground},
		{"--destructive", p.Destructive},
		{"--border", p.Border}, {"--input", p.Input}, {"--ring", p.Ring},
	}
	var b strings.Builder
	b.WriteString("\n:root, [data-theme=\"dark\"], html.dark {\n")
	for _, kv := range vars {
		fmt.Fprintf(&b, "  %s: %s;\n", kv[0], bpgCSSColor(kv[1].(ui.Color)))
	}
	if cf, _ := a.uiSSetting("codeFontFamily").(string); strings.TrimSpace(cf) != "" {
		fmt.Fprintf(&b, "  --font-mono: %s, \"SF Mono\", \"Fira Code\", \"Fira Mono\", monospace;\n", bpgCSSFont(cf))
	}
	b.WriteString("}\n")
	return bpgThemeSnap{dark: p.Dark, vars: b.String(), retro: name}
}

// bpgCSSFont formats a font-family setting value safely for CSS --font-mono.
func bpgCSSFont(raw string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(uiSFontName(part))
		if name == "" {
			continue
		}
		// Strip CSS control characters so a malformed setting can't break out of the rule.
		name = strings.Map(func(r rune) rune {
			if r == ';' || r == '{' || r == '}' || r == '\\' || r == '\n' || r == '\r' || r == '"' || r == '\'' {
				return -1
			}
			return r
		}, name)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		switch strings.ToLower(name) {
		case "monospace", "ui-monospace", "sans-serif", "serif", "system-ui":
			out = append(out, name)
		default:
			out = append(out, `"`+name+`"`)
		}
	}
	if len(out) == 0 {
		return `"Ioskeley Mono"`
	}
	return strings.Join(out, ", ")
}

func bpgCSSColor(c ui.Color) string {
	if c.A == 255 {
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	return fmt.Sprintf("rgba(%d, %d, %d, %.3f)", c.R, c.G, c.B, float64(c.A)/255)
}

// bpgSVGCSS is SVG_PREBUILT_CSS.
var bpgSVGCSS = func() string {
	var b strings.Builder
	b.WriteString("\n:root { --p: var(--foreground); --s: var(--muted-foreground); --t: var(--muted-foreground); --bg2: var(--muted); --b: var(--border); }\n")
	b.WriteString("svg .t { font-size: 14px; fill: var(--foreground); }\n")
	b.WriteString("svg .ts { font-size: 12px; fill: var(--muted-foreground); }\n")
	b.WriteString("svg .th { font-size: 14px; font-weight: 500; fill: var(--foreground); }\n")
	b.WriteString("svg .leader { stroke: var(--muted-foreground); stroke-width: 0.5; stroke-dasharray: 3 3; fill: none; }\n")
	var names []string
	for i, r := range bpgColorRamps {
		s := r.stops
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "svg .c-%s { --ramp-fill: %s; --ramp-stroke: %s; --ramp-title: %s; --ramp-sub: %s; }\n", r.name, s[0], s[3], s[4], s[3])
		fmt.Fprintf(&b, "html.dark svg .c-%s { --ramp-fill: %s; --ramp-stroke: %s; --ramp-title: %s; --ramp-sub: %s; }", r.name, s[4], s[2], s[1], s[2])
		names = append(names, ".c-"+r.name)
	}
	rc := strings.Join(names, ", ")
	b.WriteString("\n")
	fmt.Fprintf(&b, "svg :is(%s):is(rect, circle, ellipse, polygon):not([fill]),\n", rc)
	fmt.Fprintf(&b, "svg :is(%s) :is(rect, circle, ellipse, polygon):not([fill]) { fill: var(--ramp-fill); }\n", rc)
	fmt.Fprintf(&b, "svg :is(%s):is(rect, circle, ellipse, polygon):not([stroke]),\n", rc)
	fmt.Fprintf(&b, "svg :is(%s) :is(rect, circle, ellipse, polygon):not([stroke]) { stroke: var(--ramp-stroke); }\n", rc)
	fmt.Fprintf(&b, "svg :is(%s) text:not(.ts) { fill: var(--ramp-title); }\n", rc)
	fmt.Fprintf(&b, "svg :is(%s) text.ts { fill: var(--ramp-sub); }\n", rc)
	return b.String()
}()

// bpgHead is the documents' html tag and head.
func bpgHead(t bpgThemeSnap) string {
	// The page paints the chat background itself: on Windows the web views'
	// layer sits over whatever the window showed before its first web view
	// (the streaming text), and a transparent page shows that through its
	// gaps (bpgThemeRules). The theme's own rules sit in a style of their
	// own, which bpgThemeJS replaces when the theme changes.
	attr := ` data-theme="light"`
	if t.dark {
		attr = ` data-theme="dark" class="dark"`
	}
	return "<!DOCTYPE html>\n<html" + attr + ">\n<head>\n<meta charset=\"utf-8\">\n" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<style>" +
		bpgThemeCSS + bpgFormCSSHead + bpgSVGCSS + bpgFormCSSTail + "</style>\n<style id=\"alma-theme\">" + bpgThemeRules(t) + "</style>\n</head>\n"
}

// bpgThemeRules is the part of the head that follows the host theme: the
// palette's variables, the page background and a retro theme's rules.
func bpgThemeRules(t bpgThemeSnap) string {
	css := t.vars + "\nhtml { background: var(--background); }\n"
	switch t.retro {
	case "win98":
		css += bpgWin98CSS
	case "winxp":
		css += bpgWinXPCSS
	case "longhorn":
		css += bpgLonghornCSS
	case "longhorn-dark":
		css += bpgLonghornDarkCSS
	}
	return css
}

// bpgThemeJS gives a loaded page theme t: the html tag's dark class and
// data-theme, and the theme's rules.
func bpgThemeJS(t bpgThemeSnap) string {
	return fmt.Sprintf("(function(d,c){var r=document.documentElement;r.setAttribute('data-theme',d?'dark':'light');r.classList.toggle('dark',d);var s=document.getElementById('alma-theme');if(s)s.textContent=c;})(%t,%s)", t.dark, bpgJS(bpgThemeRules(t)))
}

// bpgShellNoMorph lets the shell show content before morphdom has come from
// the CDN. The bridge held it in _pending until then, and _runScripts, sent
// 50ms after the stream ended, found an empty page: on a slow link to the CDN
// the final html arrived later through innerHTML, its scripts never ran, and a
// card's buttons, whose handlers those scripts define, did nothing on a click.
// Until morphdom is ready the content is set as is; morphdom only diffs.
const bpgShellNoMorph = `
(function() {
  var morph = window._setContent;
  var root = document.getElementById('content');
  if (root) _ro.observe(root);
  window._setContent = function(html) {
    if (window._morphReady) return morph(html);
    var r = document.getElementById('content');
    if (!r) return;
    r.innerHTML = html;
    reportSize();
  };
})();
`

// bpgShellDoc is assembleShellDocument.
func bpgShellDoc(t bpgThemeSnap) string {
	return bpgHead(t) + "<body>\n<div id=\"content\"></div>\n<script>" + bpgBridgeJS + bpgShellNoMorph + "</script>\n" +
		"<script src=\"https://cdn.jsdelivr.net/npm/morphdom@2.7.4/dist/morphdom-umd.min.js\"\n" +
		"  onload=\"window._morphReady=true;_ro.observe(document.getElementById('content')||document.body);if(window._pending){window._setContent(window._pending);window._pending=null;}\"></script>\n" +
		"</body>\n</html>"
}

// bpgFullScript is assembleDocument's script.
const bpgFullScript = `
function reportSize() {
  var c = document.getElementById('content');
  var h = c ? c.offsetHeight : document.documentElement.scrollHeight;
  var n = c ? c.querySelectorAll('*').length : 0;
  window.parent.postMessage({ type: 'widget-resize', height: h, elementCount: n }, '*');
}
var ro = new ResizeObserver(reportSize);
ro.observe(document.getElementById('content') || document.body);
window.addEventListener('load', reportSize);
var _ri = setInterval(reportSize, 300);
setTimeout(function() { clearInterval(_ri); }, 15000);
// What is typed in a password field stays on the page: a sent prompt is a chat
// message, kept in its history and read by the model (Discord: fan).
var _pw = [];
document.addEventListener('input', function(e) {
  var f = e.target;
  if (!f || (f.type !== 'password' && _pw.indexOf(f) < 0)) return;
  if (_pw.indexOf(f) < 0) _pw.push(f);
  f._typed = f.value;
}, true);
function _noSecrets(text) {
  if (typeof text !== 'string') return text;
  var dots = Array(7).join(String.fromCharCode(8226));
  _pw.concat([].slice.call(document.querySelectorAll('input[type=password]'))).forEach(function(f) {
    [f.value, f._typed].forEach(function(v) { if (v) text = text.split(v).join(dots); });
  });
  return text;
}
window.sendPrompt = function(text) {
  window.parent.postMessage({ type: 'send-prompt', text: _noSecrets(text) }, '*');
};
window.openLink = function(url) {
  window.parent.postMessage({ type: 'open-link', url: url }, '*');
};
document.addEventListener('click', function(e) {
  var a = e.target.closest && e.target.closest('a[href]');
  if (a && a.href && a.href.startsWith('http')) {
    e.preventDefault();
    window.parent.postMessage({ type: 'open-link', url: a.href }, '*');
  }
});
`

// bpgFullDoc is assembleDocument.
func bpgFullDoc(html string, t bpgThemeSnap) string {
	return bpgHead(t) + "<body>\n<div id=\"content\">" + html + "</div>\n<script>" + bpgFullScript + "</script>\n</body>\n</html>"
}

// bpgJS is s as a JS string literal.
func bpgJS(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

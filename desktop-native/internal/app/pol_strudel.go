package app

// Inline Strudel playback in the chat's strudel/tidal blocks, as
// strudel-block.tsx: Play evaluates and plays the block in place, Stop
// hushes it, the active mini-notation locations get the accent outline
// boxes over the code, and the spectrum strip shows the analyser. One
// block plays at a time (setActiveLiveCodingInstance): playing another
// block replaces the pattern.
//
// The engine is the Live Coding window's (gwlive_engine.go): its embedded
// @strudel/web and its window.__gwl API, in a web view of the main window
// made on the first Play. Its page is the strudel block's canvas (32 bars,
// no padding, smoothing 0.35), not the Live Coding window's 64-bar one.
// Headless (no window) Play shows the error state.

import (
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

type polStrudelState struct {
	// the engine (main window's web view)
	view   *mygo.WebView
	loaded chan struct{}
	jobs   chan func()
	ready  bool // __gwl.init succeeded (worker only)

	// the playing (or loading) block, by polMerHash of its code
	key, code string
	playing   bool
	loading   bool
	errs      map[string]string // a block's last error
	mini      [][2]int
	miniCode  string
	activeKey string
	pollGen   atomic.Int64
}

type polStrudelKey struct {
	key string
	n   int
}

var polStrudelSrv struct {
	once sync.Once
	base string
	err  error
}

// polStrudelServe serves polStrudelPage and the embedded engine files.
func polStrudelServe() (string, error) {
	polStrudelSrv.once.Do(func() {
		sub, err := fs.Sub(gwlFS, "gwlive_strudel")
		if err != nil {
			polStrudelSrv.err = err
			return
		}
		files := http.FileServer(http.FS(sub))
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				_, _ = io.WriteString(w, polStrudelPage)
				return
			}
			files.ServeHTTP(w, r)
		})
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			polStrudelSrv.err = err
			return
		}
		polStrudelSrv.base = "http://" + ln.Addr().String() + "/"
		go func() { _ = http.Serve(ln, mux) }()
	})
	return polStrudelSrv.base, polStrudelSrv.err
}

// polStrudelPage is gwlPage with the strudel block's spectrum: 32 bars
// filling the strip, a 2px idle baseline, smoothing 0.35, bars 2 +
// v*(h-4) high standing on the bottom.
const polStrudelPage = `<!doctype html>
<html><head><meta charset="utf-8">
<style>
html,body{margin:0;height:100%;background:transparent;overflow:hidden}
canvas{display:block;width:100%;height:100%}
</style></head>
<body><canvas id="c"></canvas>
<script>
(() => {
const cv = document.getElementById('c'), g = cv.getContext('2d');
let dark = false, vis = false, W = 0, H = 0, key = '', waiters = [];
const N = 32, sm = new Float32Array(N);
let repl = null, initP = null, pat = null, stopFn = null, an = null, mini = [];
const zeros = new Float32Array(512);

function idle() {
  g.clearRect(0, 0, W, H);
  const bw = W / N - 2;
  g.fillStyle = dark ? 'rgba(152, 195, 121, 0.15)' : 'rgba(80, 161, 79, 0.15)';
  for (let i = 0; i < N; i++) {
    const x = i * (bw + 2) + 1;
    g.beginPath(); g.roundRect(x, H - 2, bw, 2, 1); g.fill();
  }
  sm.fill(0);
}
function resize() {
  const r = cv.getBoundingClientRect(), d = window.devicePixelRatio || 1;
  W = r.width; H = r.height;
  cv.width = Math.max(1, Math.round(W * d)); cv.height = Math.max(1, Math.round(H * d));
  g.setTransform(d, 0, 0, d, 0, 0);
  if (!vis) idle();
}
new ResizeObserver(resize).observe(cv);
resize();

function data() {
  if (an) { try { const d = an('frequency', 1); if (d && d.length > 0) return d; } catch (e) {} }
  return zeros;
}
function activeKey() {
  const s = repl && repl.scheduler;
  if (!s || !s.pattern) return '';
  try {
    const now = s.now();
    const haps = s.pattern.queryArc(now - 0.1, now + 0.05);
    const ids = new Set();
    for (const h of haps) {
      let on = false;
      if (typeof h.isActive === 'function') on = h.isActive(now);
      else if (h.whole) on = now >= h.whole.begin.valueOf() && now < h.whole.end.valueOf();
      if (!on || !h.context || !h.context.locations) continue;
      for (const l of h.context.locations) ids.add(l.start + ':' + l.end);
    }
    const out = [];
    for (const m of mini) { const id = m[0] + ':' + m[1]; if (ids.has(id)) out.push(id); }
    return out.join(',');
  } catch (e) { return ''; }
}
function settle(stop) {
  const ws = waiters; waiters = [];
  for (const w of ws) w({ key, stop });
}
function frame() {
  if (!vis) return;
  g.clearRect(0, 0, W, H);
  const d = data(), bw = W / N - 2, minDb = -70, maxDb = -20;
  g.fillStyle = dark ? '#98c379' : '#50a14f';
  for (let i = 0; i < N; i++) {
    const di = Math.floor(Math.pow(i / N, 1.5) * Math.min(d.length, 256));
    const db = d[di] ?? -100;
    const raw = Math.max(0, Math.min(1, (db - minDb) / (maxDb - minDb)));
    sm[i] += (raw - sm[i]) * 0.35;
    const v = sm[i], bh = 2 + v * (H - 4);
    const x = i * (bw + 2) + 1, y = H - bh;
    g.globalAlpha = 0.5 + v * 0.5;
    g.beginPath(); g.roundRect(x, y, bw, bh, [2, 2, 0, 0]); g.fill();
    g.globalAlpha = 1;
  }
  const k = activeKey();
  if (k !== key) { key = k; settle(false); }
  requestAnimationFrame(frame);
}
function loadScript() {
  return new Promise((res, rej) => {
    const s = document.createElement('script');
    s.src = 'strudel.js';
    s.onload = res;
    s.onerror = () => rej(new Error('Failed to load Strudel'));
    document.head.appendChild(s);
  });
}
async function init() {
  if (repl) return;
  if (!initP) initP = (async () => {
    await loadScript();
    repl = await strudel.initStrudel();
    if (typeof strudel.getAnalyzerData === 'function') an = strudel.getAnalyzerData;
  })();
  try { await initP; } catch (e) { initP = null; throw e; }
}
function fail(e) { return { ok: false, error: String(e && e.message !== undefined ? e.message : e) }; }
async function halt() {
  if (!repl && !initP) return;
  if (stopFn) { try { stopFn(); } catch (e) {} stopFn = null; }
  try { strudel.hush(); } catch (e) {}
}

window.__gwl = {
  async init() { try { await init(); return { ok: true }; } catch (e) { return fail(e); } },
  async evaluate(code) {
    try {
      await init();
      const r = await strudel.evaluate(code);
      const p = (r && r.pattern) || r;
      if (!p || (!p._Pattern && typeof p.query !== 'function')) throw new Error('Code did not produce a valid pattern');
      pat = typeof p.analyze === 'function' ? p.analyze(1) : p;
      const m = (repl && repl.state && repl.state.miniLocations) || [];
      mini = m.map(x => [x[0], x[1]]);
      return { ok: true, mini: mini.length > 0 ? mini : null };
    } catch (e) { return fail(e); }
  },
  async play() {
    try {
      await init();
      if (!pat) throw new Error('No pattern');
      await halt();
      const ac = strudel.getAudioContext();
      if (ac.state !== 'running') await ac.resume();
      if (typeof pat.play !== 'function') throw new Error('Pattern does not have a play method');
      const r = pat.play();
      stopFn = typeof r === 'function' ? r : null;
      if (!vis) { vis = true; requestAnimationFrame(frame); }
      return { ok: true };
    } catch (e) { return fail(e); }
  },
  async stop() {
    await halt();
    vis = false; key = ''; settle(true); idle();
    return { ok: true };
  },
  setTheme(d) { dark = !!d; if (!vis) idle(); return true; },
  nextActive(prev) {
    if (!vis) return { key: '', stop: true };
    if (key !== prev) return { key };
    return new Promise(r => {
      waiters.push(r);
      setTimeout(() => { const i = waiters.indexOf(r); if (i >= 0) { waiters.splice(i, 1); r({ key, stop: !vis }); } }, 1000);
    });
  },
};
})();
</script></body></html>`

// polStrudelStart makes the engine's web view and worker, once.
func (a *App) polStrudelStart() string {
	s := &a.pol().strudel
	if s.view != nil {
		return ""
	}
	if a.win == nil {
		return "Audio engine unavailable"
	}
	base, err := polStrudelServe()
	if err != nil {
		return err.Error()
	}
	loaded := make(chan struct{})
	v, err := a.win.NewWebView(mygo.WebViewOptions{
		URL:         base,
		Page:        mygo.PageOptions{Autoplay: mygo.AutoplayAllow},
		Transparent: true,
		// The 26-DIP strip sits in the conversation: a swipe over it
		// scrolls the conversation, as the genui widget's does.
		ScrollToContainer: true,
	})
	if err != nil {
		return err.Error()
	}
	var once sync.Once
	v.Page().OnDOMReady(func() { once.Do(func() { close(loaded) }) })
	s.view, s.loaded = v, loaded
	jobs := make(chan func(), 32)
	s.jobs = jobs
	go func() {
		for fn := range jobs {
			fn()
		}
	}()
	return ""
}

// polStrudelJob queues fn on the engine worker.
func (a *App) polStrudelJob(fn func(page *mygo.Page, loaded <-chan struct{})) {
	s := &a.pol().strudel
	if s.jobs == nil || s.view == nil {
		return
	}
	page, loaded := s.view.Page(), s.loaded
	select {
	case s.jobs <- func() { fn(page, loaded) }:
	default:
	}
}

// polStrudelToggle is handleToggle: Stop the playing block, else make
// this block the active instance and evaluate-and-play it.
func (a *App) polStrudelToggle(key, code string, dark bool) {
	s := &a.pol().strudel
	if s.loading {
		return
	}
	if s.playing && s.key == key {
		a.polStrudelStop()
		return
	}
	if s.errs == nil {
		s.errs = map[string]string{}
	}
	delete(s.errs, key)
	if e := a.polStrudelStart(); e != "" {
		s.errs[key] = e
		return
	}
	// one engine at a time (az_strudel.go)
	a.azStrudelStopWindow()
	s.pollGen.Add(1) // ends the previous block's poll
	s.key, s.code, s.loading, s.playing, s.activeKey, s.mini = key, code, true, false, "", nil
	a.polStrudelJob(func(page *mygo.Page, loaded <-chan struct{}) {
		fail := func(e string) {
			a.update(func() {
				s := &a.pol().strudel
				if s.key == key {
					s.loading, s.playing = false, false
					s.errs[key] = e
				}
			})
		}
		gwlCall(page, loaded, 5*time.Second, "setTheme("+strconv.FormatBool(dark)+")")
		if !s.ready {
			r := gwlCall(page, loaded, 60*time.Second, "init()")
			if !r.OK {
				fail(r.Error)
				return
			}
			s.ready = true
		}
		r := gwlCall(page, loaded, 30*time.Second, "evaluate("+gwlJS(code)+")")
		if !r.OK {
			fail(r.Error)
			return
		}
		mini := r.Mini
		r = gwlCall(page, loaded, 15*time.Second, "play()")
		if !r.OK {
			fail(r.Error)
			return
		}
		a.update(func() {
			s := &a.pol().strudel
			if s.key != key {
				return
			}
			s.loading, s.playing, s.mini, s.miniCode = false, true, mini, code
			gen := s.pollGen.Add(1)
			go a.polStrudelPoll(page, loaded, key, gen)
		})
	})
}

// polStrudelStop hushes the engine.
func (a *App) polStrudelStop() {
	s := &a.pol().strudel
	s.pollGen.Add(1)
	s.playing, s.activeKey = false, ""
	a.polStrudelJob(func(page *mygo.Page, loaded <-chan struct{}) {
		gwlCall(page, loaded, 10*time.Second, "stop()")
	})
}

// polStrudelPoll follows the active locations while key plays.
func (a *App) polStrudelPoll(page *mygo.Page, loaded <-chan struct{}, key string, gen int64) {
	s := &a.pol().strudel
	cur := ""
	for s.pollGen.Load() == gen {
		r := gwlCall(page, loaded, 5*time.Second, "nextActive("+gwlJS(cur)+")")
		if r.Error != "" || s.pollGen.Load() != gen {
			return
		}
		if r.Key != cur {
			cur = r.Key
			k := cur
			a.update(func() {
				s := &a.pol().strudel
				if s.pollGen.Load() == gen && s.key == key {
					s.activeKey = k
				}
			})
		}
		if r.Stop {
			return
		}
	}
}

// polStrudelBlock builds the whole strudel card in place of
// msgStrudelBlock's: the play state's ring, dot, button and spectrum,
// the error's border and icon, and the active-location boxes.
func (a *App) polStrudelBlock(c *ui.Context, b *markdown.CodeBlockView, code string, dark bool) bool {
	p := paletteLight
	if dark {
		p = paletteDark
	}
	s := &a.pol().strudel
	key := polMerHash(code)
	playing := s.playing && s.key == key
	loading := s.loading && s.key == key
	errMsg := s.errs[key]
	st := mdBlockState("strudel", code)
	muted50 := p.MutedForeground.Alpha(0.5)
	card := ui.Column(c.Key(polStrudelKey{key, 0})).AlignSelf(ui.Stretch).Margin(0, 0, 13, 0).Background(p.Card).Border(1, p.Border).Radius(6.5).Clip().
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1)) // shadow-sm
	if errMsg != "" {
		card.Border(1, p.Destructive.Alpha(0.5))
	}
	if playing {
		card.Shadow(0, 0, 0, 1, p.Accent.Alpha(0.5)) // ring-1 ring-accent/50
	}
	card.Children(func() {
		ui.Row(c).Padding(6.5, 9.75).Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).
			Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				dot := ui.Box(c.Key(polStrudelKey{key, 1})).Size(6.5, 6.5).Radius(3.25).Background(muted50)
				switch {
				case playing:
					// animate-pulse: opacity 1 → .5 → 1 over 2s
					cosPaintPulse(dot.Background(p.Accent))
				case errMsg != "":
					dot.Background(p.Destructive)
				}
				ui.Text(c, i18n.T("liveCoding.musicSnippet", "Music Snippet")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).Unselectable()
			})
			ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
				icon := luCopy
				label := i18n.T("common.copy", "Copy")
				if mdCopied(c, st) {
					icon, label = luCheck, i18n.T("codeBlock.copied", "Copied")
				}
				if (ghostIcon{w: 19.5, radius: radiusMd, icon: 13, fg: p.MutedForeground}).build(c, p, icon, label).Clicked() {
					mdCopy(c, st, code)
				}
				if (ghostIcon{w: 19.5, radius: radiusMd, icon: 13, fg: p.MutedForeground}).build(c, p, mdIcExternalLink, i18n.T("liveCoding.openInEditor", "Open in editor")).Clicked() {
					a.msgOpenLiveCoding(code, false)
				}
			})
		})
		a.azStrudelCode(c, p, key, code, dark, playing && s.activeKey != "" && len(s.mini) > 0) // az_strudel.go
		ui.Row(c).Padding(6.5, 9.75).Gap(9.75).Background(p.Muted.Alpha(0.3)).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).AlignItems(ui.Center).Children(func() {
			label := i18n.T("liveCoding.play", "Play")
			if playing {
				label = i18n.T("liveCoding.stop", "Stop")
			}
			btn := ui.ButtonBase(c.Key(polStrudelKey{key, 3})).Size(26, 26).Shrink(0).Radius(13).
				Label(label).Tooltip(label).Disabled(loading).Justify(ui.Center).AlignItems(ui.Center)
			if playing {
				btn.Background(p.Accent)
				if btn.Hovered() {
					btn.Background(p.Accent.Alpha(0.9))
				}
			} else {
				btn.Border(1, p.Input).Background(p.Background)
				if btn.Hovered() && !loading {
					btn.Background(p.Muted)
				}
			}
			if loading {
				btn.Opacity(0.5)
			}
			btn.Children(func() {
				switch {
				case loading:
					ic := ui.Icon(c, polLoader2).Size(13, 13).TextColor(p.Foreground)
					ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
				case playing:
					ui.Icon(c, polSquare).Size(9.75, 9.75).TextColor(p.AccentForeground)
				default:
					ui.Icon(c, mdIcPlay).Size(13, 13).TextColor(p.Foreground)
				}
			})
			if btn.Clicked() && !loading && !b.Open {
				a.polStrudelToggle(key, code, dark)
			}
			strip := ui.Box(c).Grow(1).Height(26).Radius(radiusMd).Background(p.Background.Alpha(0.3)).Clip()
			if (playing || loading) && s.view != nil {
				strip.Children(func() { ui.WebView(c, s.view).Grow(1) })
			} else {
				idle := ui.RGBA(121, 150, 119, 0.15)
				if dark {
					idle = ui.RGBA(162, 182, 149, 0.15)
				}
				strip.Draw(func(pt *ui.Painter, r ui.Rect) {
					const n = 32
					bw := r.W/n - 2
					if bw <= 0 {
						return
					}
					for i := 0; i < n; i++ {
						pt.Fill(ui.Rect{X: r.X + float32(i)*(bw+2) + 1, Y: r.Y + r.H - 2, W: bw, H: 2}, idle, 1)
					}
				})
			}
			if errMsg != "" {
				ui.Box(c).Tooltip(errMsg).Label(errMsg).Children(func() {
					ui.Icon(c, luCircleAlert).Size(13, 13).TextColor(p.Destructive)
				})
			}
		})
	})
	return true
}

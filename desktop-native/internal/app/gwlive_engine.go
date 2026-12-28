package app

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// The Live Coding window's audio engine. Strudel (@strudel/web: the
// mini-notation transpiler, the scheduler and the WebAudio synths) is
// JavaScript through and through and has no native counterpart, so it runs
// in the one web view the window has: the h-24 visualization strip, whose
// canvas the same page draws (the analyser data never crosses into Go).
// Everything else in the window is native. The page is served from a
// loopback HTTP server (a secure context, as AudioWorklet needs) out of
// files embedded in the binary; Electron's initStrudel() loads no sample
// banks either, so the engine is fully offline.
//
// @strudel/web 1.3.0 is AGPL-3.0-or-later, as it is in the Electron build.

var gwlSrv struct {
	once sync.Once
	base string
	err  error
}

// gwlServe starts the page server once and returns its base URL.
func gwlServe() (string, error) {
	gwlSrv.once.Do(func() {
		sub, err := fs.Sub(gwlFS, "gwlive_strudel")
		if err != nil {
			gwlSrv.err = err
			return
		}
		files := http.FileServer(http.FS(sub))
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				_, _ = io.WriteString(w, gwlPage)
				return
			}
			files.ServeHTTP(w, r)
		})
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			gwlSrv.err = err
			return
		}
		gwlSrv.base = "http://" + ln.Addr().String() + "/"
		go func() { _ = http.Serve(ln, mux) }()
	})
	return gwlSrv.base, gwlSrv.err
}

// gwlPage is the engine page: lib/strudel/engine.ts, the analyser read of
// useLiveCoding, LiveCodingVisualization's canvas and the active-location
// query of the editor's highlighting, behind window.__gwl.
const gwlPage = `<!doctype html>
<html><head><meta charset="utf-8">
<style>
html,body{margin:0;height:100%;background:transparent;overflow:hidden}
#w{box-sizing:border-box;width:100%;height:100%;padding:9.75px}
canvas{display:block;width:100%;height:100%;border-radius:8.125px}
</style></head>
<body><div id="w"><canvas id="c"></canvas></div>
<script>
(() => {
const cv = document.getElementById('c'), g = cv.getContext('2d');
let dark = false, vis = false, W = 0, H = 0, key = '', waiters = [], told = false;
const sm = new Float32Array(64);
let repl = null, initP = null, pat = null, stopFn = null, an = null, mini = [];
const zeros = new Float32Array(512);

function idle() {
  g.clearRect(0, 0, W, H);
  const n = 64, bw = W / n - 2;
  g.fillStyle = dark ? 'rgba(152, 195, 121, 0.15)' : 'rgba(80, 161, 79, 0.15)';
  for (let i = 0; i < n; i++) {
    const x = i * (bw + 2) + 1;
    g.beginPath(); g.roundRect(x, H - 3, bw, 3, bw / 2); g.fill();
  }
  sm.fill(0);
}
function resize() {
  const r = cv.getBoundingClientRect(), d = window.devicePixelRatio || 1;
  W = r.width; H = r.height;
  cv.width = Math.max(1, Math.round(W * d)); cv.height = Math.max(1, Math.round(H * d));
  g.setTransform(d, 0, 0, d, 0, 0);
  // fa3: a resize leaves the canvas reset (blank), as Electron's does.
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
  const d = data(), n = 64, bw = W / n - 2, minDb = -70, maxDb = -20;
  g.fillStyle = dark ? '#98c379' : '#50a14f';
  for (let i = 0; i < n; i++) {
    const di = Math.floor(Math.pow(i / n, 1.5) * Math.min(d.length, 256));
    const db = d[di] ?? -100;
    const raw = Math.max(0, Math.min(1, (db - minDb) / (maxDb - minDb)));
    sm[i] += (raw - sm[i]) * 0.3;
    const v = sm[i], bh = 3 + v * (H - 12);
    const x = i * (bw + 2) + 1, y = H - bh - 4;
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
      if (m.length > 0) mini = m.map(x => [x[0], x[1]]);
      return { ok: true, mini: m.length > 0 ? mini : null };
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
  setTheme(d) { const ch = told && dark !== !!d; told = true; dark = !!d; if (!vis && ch) idle(); return true; }, // fa3: the first is no change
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

// gwlRes is a __gwl call's answer.
type gwlRes struct {
	OK    bool     `json:"ok"`
	Error string   `json:"error"`
	Mini  [][2]int `json:"mini"`
	Key   string   `json:"key"`
	Stop  bool     `json:"stop"`
}

// gwlCall evaluates a __gwl call in the engine page. Never from the UI
// thread: it waits for the page.
func gwlCall(page *mygo.Page, loaded <-chan struct{}, d time.Duration, js string) gwlRes {
	select {
	case <-loaded:
	case <-time.After(15 * time.Second):
		return gwlRes{Error: "Audio engine did not load"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	v, err := page.EvalContext(ctx, "return await window.__gwl."+js)
	if err != nil {
		return gwlRes{Error: err.Error()}
	}
	var r gwlRes
	raw, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	if err != nil {
		return gwlRes{Error: err.Error()}
	}
	return r
}

// gwlEval is the engine worker's gwlCall (a test's fake engine).
var gwlEval = gwlCall

// gwlJS quotes s as a JavaScript string literal.
func gwlJS(s string) string {
	b, _ := json.Marshal(s)
	// JSON is JS but for U+2028/2029 inside strings in old engines.
	return strings.NewReplacer(" ", ` `, " ", ` `).Replace(string(b))
}

// ---- the engine's state machine (useLiveCoding) ----

// gwlJob queues fn on the window's engine worker, which runs the hook's
// async steps in order. fn gets the window and page it was queued for.
func (a *App) gwlJob(fn func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{})) {
	s := a.gwlS()
	if s.jobs == nil {
		return // headless: no engine
	}
	w, loaded := s.win, s.loaded
	var page *mygo.Page
	if s.view != nil {
		page = s.view.Page()
	}
	select {
	case s.jobs <- func() { fn(w, page, loaded) }:
	default:
	}
}

// gwlUpdate applies fn on the UI thread if w is still the open window,
// and repaints it.
func (a *App) gwlUpdate(w *mygo.Window, fn func(s *gwlState)) {
	a.update(func() {
		s := a.gwlS()
		if s.win != w {
			return
		}
		fn(s)
		if w != nil {
			w.Invalidate()
		}
	})
}

// gwlEnsure is ensureEngine: the lazy first init, with isLoading while it
// runs. Worker only.
func (a *App) gwlEnsure(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) bool {
	s := a.gwlS()
	if s.wReady {
		return true
	}
	a.gwlUpdate(w, func(s *gwlState) { s.loading = true })
	r := gwlEval(page, loaded, 60*time.Second, "init()")
	a.gwlUpdate(w, func(s *gwlState) {
		s.loading = false
		if r.OK {
			s.ready, s.err = true, ""
		} else {
			s.err = r.Error
		}
	})
	s.wReady = r.OK
	return r.OK
}

// gwlInit starts the engine: init() with isLoading while it runs, the
// failure in the console strip.
func (a *App) gwlInit() {
	a.gwlJob(func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) {
		a.gwlEnsure(w, page, loaded)
	})
}

// The bottom bar's engine status.
const (
	gwlStatusInitializing = iota
	gwlStatusReady
	gwlStatusFailed
)

// gwlStatusOf is the engine status s shows: an init that failed says so
// rather than spinning on.
func gwlStatusOf(s *gwlState) int {
	switch {
	case s.ready:
		return gwlStatusReady
	case s.err != "" && !s.loading:
		return gwlStatusFailed
	}
	return gwlStatusInitializing
}

// gwlPlayDisabled is Play's disabled: until the engine is ready, but for
// a failed init, which Play retries (play() runs ensureEngine first).
func gwlPlayDisabled(s *gwlState) bool {
	return s.loading || gwlStatusOf(s) == gwlStatusInitializing
}

// gwlEvalStep evaluates code and stores the pattern and mini locations;
// it reports whether it did. Worker only.
func (a *App) gwlEvalStep(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}, code string) bool {
	a.gwlUpdate(w, func(s *gwlState) { s.loading, s.err = true, "" })
	r := gwlEval(page, loaded, 30*time.Second, "evaluate("+gwlJS(code)+")")
	if !r.OK {
		a.gwlUpdate(w, func(s *gwlState) { s.err, s.loading = r.Error, false })
		return false
	}
	a.gwlS().wPattern = true
	if len(r.Mini) > 0 {
		a.gwlUpdate(w, func(s *gwlState) { s.mini, s.miniCode = r.Mini, code })
	}
	return true
}

// gwlPlayStep plays the stored pattern. Worker only.
func (a *App) gwlPlayStep(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) gwlRes {
	r := gwlEval(page, loaded, 15*time.Second, "play()")
	if r.OK {
		a.gwlUpdate(w, func(s *gwlState) {
			s.playing = true
			gen := s.pollGen.Add(1)
			go a.gwlPoll(w, page, loaded, gen)
		})
	}
	return r
}

// gwlEvaluate is evaluate(): code at the time of the call, and isPlaying
// as the callback saw it.
func (a *App) gwlEvaluate(code string, wasPlaying bool, then func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{})) {
	a.gwlJob(func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) {
		if !a.gwlEnsure(w, page, loaded) {
			return
		}
		if a.gwlEvalStep(w, page, loaded, code) {
			if wasPlaying {
				if r := a.gwlPlayStep(w, page, loaded); !r.OK {
					a.gwlUpdate(w, func(s *gwlState) { s.err = r.Error })
				}
			}
			a.gwlUpdate(w, func(s *gwlState) { s.loading = false })
		}
		if then != nil {
			then(w, page, loaded)
		}
	})
}

// gwlEvaluateAndPlay is evaluateAndPlay(). Worker only.
func (a *App) gwlEvaluateAndPlay(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}, code string) {
	if !a.gwlEnsure(w, page, loaded) {
		return
	}
	if !a.gwlEvalStep(w, page, loaded, code) {
		return
	}
	r := a.gwlPlayStep(w, page, loaded)
	a.gwlUpdate(w, func(s *gwlState) {
		if !r.OK {
			s.err = r.Error
		}
		s.loading = false
	})
}

// gwlPlayPattern is play(): evaluate first when there is no pattern yet.
// Worker only.
func (a *App) gwlPlayPattern(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}, code string) {
	if !a.gwlEnsure(w, page, loaded) {
		return
	}
	if !a.gwlS().wPattern {
		a.gwlEvaluateAndPlay(w, page, loaded, code)
		return
	}
	r := a.gwlPlayStep(w, page, loaded)
	a.gwlUpdate(w, func(s *gwlState) {
		if r.OK {
			s.err = ""
		} else {
			s.err = r.Error
		}
	})
}

// gwlStop is stop(): hush, then isPlaying false.
func (a *App) gwlStop() {
	a.gwlJob(func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) {
		gwlEval(page, loaded, 10*time.Second, "stop()")
		a.gwlUpdate(w, func(s *gwlState) {
			s.playing = false
			s.activeKey = ""
		})
	})
}

// gwlToggle is the Play/Stop button's toggle.
func (a *App) gwlToggle() {
	s := a.gwlS()
	if s.playing {
		a.gwlStop()
		return
	}
	code := s.code()
	a.gwlJob(func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) {
		a.gwlPlayPattern(w, page, loaded, code)
	})
}

// gwlHandleEvaluate is Mod-Enter / Shift-Enter: evaluate, then play if
// it was not playing.
func (a *App) gwlHandleEvaluate() {
	s := a.gwlS()
	playing := s.playing
	code := s.code()
	a.gwlEvaluate(code, playing, func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) {
		if !playing {
			a.gwlPlayPattern(w, page, loaded, code)
		}
	})
}

// gwlPoll follows the active mini-notation locations while playing: the
// page answers when the set changes (it checks every animation frame),
// so nothing polls on a timer. A newer play starts a newer poll.
func (a *App) gwlPoll(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}, gen int64) {
	s := a.gwlS()
	key := ""
	for s.pollGen.Load() == gen {
		r := gwlEval(page, loaded, 5*time.Second, "nextActive("+gwlJS(key)+")")
		if r.Error != "" || s.pollGen.Load() != gen {
			return
		}
		if r.Key != key {
			key = r.Key
			k := key
			a.gwlUpdate(w, func(s *gwlState) {
				if s.pollGen.Load() == gen {
					s.activeKey = k
				}
			})
		}
		if r.Stop {
			return
		}
	}
}

// gwlSetTheme hands the visualizer the theme.
func (a *App) gwlSetTheme(dark bool) {
	js := "setTheme(false)"
	if dark {
		js = "setTheme(true)"
	}
	a.gwlJob(func(w *mygo.Window, page *mygo.Page, loaded <-chan struct{}) {
		gwlEval(page, loaded, 5*time.Second, js)
	})
}

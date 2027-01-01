package app

// The Files tab's previews of what is not text or an image (files/previews):
// PDF, video, audio and DOCX show in a web view fed by the panel's
// loopback server, under native toolbars and controls; spreadsheets,
// archives and presentations are native (ap_preview_office.go).

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// apPrev is the open file's preview state; a new path starts it over, and
// so does a new load of the same one (view is the file view's seq it was
// built for): opening the file again after closing it, or the watcher
// seeing it change, reads it from disk again. Kept by path alone, a Word
// file reopened from a chat link showed what it held the first time until
// a restart (Discord: Sloan).
type apPrev struct {
	key, ws, path, kind string
	seq                 int
	view                int
	web                 *apWeb
	loading             bool
	err                 string

	// pdf
	page, total int
	scale       float32
	// video, audio
	cur, dur       float64
	vol            float64
	volSet         bool
	playing, muted bool
	xl  *apXlsx
	zip *apZip
	ppt *apPpt
	// pptFit is PptxPreview's fitScale: the stage, less p-4, over the
	// virtual slide (0 until the stage has room).
	pptFit float32
}

// apPdfPages remembers the page each PDF was left on (alma:pdf-page).
var apPdfPages = map[string]int{}

func (a *App) apHasPreview(kind string) bool {
	switch kind {
	case artKindPDF, artKindDocx, artKindExcel, artKindPptx, artKindZip, artKindVideo, artKindAudio:
		return true
	}
	return false
}

// apPrevStale: pv is not the preview of the file view's current load.
func apPrevStale(pv *apPrev, s *artState) bool {
	v := &s.files.view
	return pv == nil || pv.ws != s.wsID || pv.path != v.path || pv.view != v.seq
}

// apFilePreview is FilePreview's switch over the binary types.
func (a *App) apFilePreview(c *ui.Context, p *theme.Palette, s *artState) {
	v := &s.files.view
	cl := s.cl(a) // a remote herdr pane's workspace is on its computer
	if c1ArtIsAbs(v.path) {
		cl = s.extCl(a)
	}
	src := ""
	if cl != nil && (s.wsID != "" || c1ArtIsAbs(v.path)) {
		src = c1ArtBinaryURL(cl, s.wsID, v.path)
	}
	a.apBinaryPreview(c, p, cl, s.wsID, s.wsID+"\x00"+v.path, v.path, v.kind, v.seq, src)
}

// apBinaryPreview renders a PDF, video, audio, DOCX, Excel, ZIP or PPTX file
// fed from src via cl, shared by the workspace Files tab and the hc-machine
// Files dock (hd_machine_files.go).
func (a *App) apBinaryPreview(c *ui.Context, p *theme.Palette, cl *api.Client, ws, key, filePath, kind string, viewSeq int, src string) {
	ps := a.apS()
	ps.pvDrawn = true
	pv := ps.pv
	if pv == nil || pv.ws != ws || pv.path != filePath || pv.view != viewSeq {
		if pv != nil && pv.web != nil {
			pv.web.destroy()
			delete(ps.webs, "file|"+pv.key)
		}
		pv = &apPrev{key: key, ws: ws, path: filePath, kind: kind, view: viewSeq, loading: true, scale: 1, page: 1}
		ps.pv = pv
		a.apPrevLoadURL(ps, cl, ws, pv, src, p.Dark, apCSSHex(p.Background))
	}
	ui.Column(c.Key("ap-fp:" + kind)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		switch kind {
		case artKindPDF:
			a.apPdfView(c, p, pv)
		case artKindVideo:
			a.apMediaView(c, p, pv, true)
		case artKindAudio:
			a.apMediaView(c, p, pv, false)
		case artKindDocx:
			a.apDocxView(c, p, pv)
		case artKindExcel:
			a.apXlsxView(c, p, pv)
		case artKindZip:
			a.apZipView(c, p, ps, pv)
		case artKindPptx:
			a.apPptView(c, p, pv)
		}
	})
}

// apPrevSweep drops the file preview once a frame went by without it. Its
// web view only hid when the preview's X closed it (or another file, tab or
// thread took its place), and a hidden page went on playing: a video kept
// talking after the X (Discord: Freedom). FilePreview unmounting took the
// <video> with it.
func (a *App) apPrevSweep() {
	ps := a.apS()
	if !ps.pvDrawn && ps.pv != nil {
		if ps.pv.web != nil {
			ps.pv.web.destroy()
			delete(ps.webs, "file|"+ps.pv.key)
		}
		ps.pv = nil
	}
	ps.pvDrawn = false
}

// apPrevLoad starts what the kind needs: the page, or the bytes.
func (a *App) apPrevLoad(ps *apState, s *artState, pv *apPrev, dark bool, bg string) {
	cl := s.cl(a) // a remote herdr pane's workspace is on its computer
	if c1ArtIsAbs(pv.path) {
		cl = s.extCl(a)
	}
	if cl == nil || (s.wsID == "" && !c1ArtIsAbs(pv.path)) {
		pv.loading = false
		return
	}
	a.apPrevLoadURL(ps, cl, s.wsID, pv, c1ArtBinaryURL(cl, s.wsID, pv.path), dark, bg)
}

func (a *App) apPrevLoadURL(ps *apState, cl *api.Client, ws string, pv *apPrev, src string, dark bool, bg string) {
	if cl == nil || src == "" {
		pv.loading = false
		return
	}
	switch pv.kind {
	case artKindPDF, artKindVideo, artKindAudio, artKindDocx:
		srv := a.apServe()
		if srv == nil {
			pv.loading, pv.err = false, "local server unavailable"
			return
		}
		if n := fxPdfPage(pv.key, pv.path); n > 0 { // fx_pdf.go: saved across runs
			pv.page = n
		}
		w := a.apWebGet(ps, "file|"+pv.key)
		pv.web = w
		w.onMsg = func(m string) {
			if !a.cvVidFullMsg(w, m) {
				a.apPrevMsg(pv, m)
			}
		}
		var doc string
		file := srv.fileURL(src)
		switch pv.kind {
		case artKindPDF:
			doc = apPdfDoc(srv.base, file, pv.page)
		case artKindVideo:
			doc = apVideoDoc(file)
		case artKindAudio:
			doc = apAudioDoc(file, dark)
		case artKindDocx:
			doc = apDocxDoc(srv.base, file, dark, bg)
		}
		w.loadURL(srv.pageURL(doc), time.Now())
		if pv.kind == artKindVideo || pv.kind == artKindAudio {
			pv.loading = false
		}
	case artKindExcel, artKindZip, artKindPptx:
		seq := pv.seq
		go func() {
			ctx, cancel := context.WithTimeout(artCtx(a), 60*time.Second)
			defer cancel()
			if pv.kind == artKindPptx {
				a.apPptLoad(ctx, cl, ws, pv, seq)
				return
			}
			b, err := cl.ArtFetchBytes(ctx, src, 256<<20)
			var xl *apXlsx
			var z *apZip
			if err == nil {
				if pv.kind == artKindExcel {
					xl, err = azParseSheetFile(b)
				} else {
					z, err = apParseZip(b)
				}
			}
			a.update(func() {
				if pv.seq != seq {
					return
				}
				pv.loading = false
				if err != nil {
					pv.err = err.Error()
					return
				}
				pv.xl, pv.zip = xl, z
			})
		}()
	}
}

// apPrevMsg takes what a preview page posts.
func (a *App) apPrevMsg(pv *apPrev, m string) {
	switch {
	case w1PdfMsg(m): // w1_pdf.go: a PDF link to open
	case strings.HasPrefix(m, "err:"):
		pv.loading, pv.err = false, strings.TrimPrefix(m, "err:")
	case m == "ok":
		pv.loading = false
	case strings.HasPrefix(m, "pdf:n:"):
		f := strings.Split(strings.TrimPrefix(m, "pdf:n:"), ":")
		if len(f) == 2 {
			pv.page, _ = strconv.Atoi(f[0])
			pv.total, _ = strconv.Atoi(f[1])
			pv.loading = false
		}
	case strings.HasPrefix(m, "pdf:z:"):
		if z, err := strconv.ParseFloat(strings.TrimPrefix(m, "pdf:z:"), 32); err == nil {
			pv.scale = float32(z)
		}
	case strings.HasPrefix(m, "m:"):
		f := strings.Split(strings.TrimPrefix(m, "m:"), ":")
		if len(f) >= 4 {
			pv.cur, _ = strconv.ParseFloat(f[0], 64)
			pv.dur, _ = strconv.ParseFloat(f[1], 64)
			pv.playing, pv.muted = f[2] == "1", f[3] == "1"
			if len(f) >= 5 {
				if v, err := strconv.ParseFloat(f[4], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
					pv.vol = min(1, max(0, v))
					pv.volSet = true
				}
			}
		}
	}
}

// apEval runs js on the loaded page.
func (w *apWeb) apEval(js string) {
	if w == nil || !w.loaded {
		return
	}
	w.do(func(v *mygo.WebView) { _, _ = v.Page().Eval(js) })
}

// apCenterSpin is the previews' size-8 Loader2 in the middle.
func apCenterSpin(c *ui.Context, p *theme.Palette, size float32) {
	ui.Column(c.Key("ap-fp-spin")).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ic := ui.Icon(c, apILoader2).Size(size, size).TextColor(p.MutedForeground)
		ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
	})
}

// apCenterErr is "flex items-center justify-center h-full text-destructive".
func apCenterErr(c *ui.Context, p *theme.Palette, msg string) {
	ui.Column(c.Key("ap-fp-err")).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Center).Justify(ui.Center).Padding(13).Children(func() {
		ui.Text(c, msg).FontSize(13).LineHeight(1.5).TextColor(p.Destructive).TextAlign(ui.Center)
	})
}

// --- PDF

func (a *App) apPdfView(c *ui.Context, p *theme.Palette, pv *apPrev) {
	if pv.err != "" {
		apCenterErr(c, p, "Failed to load PDF: "+pv.err)
		return
	}
	w := pv.web
	// flex items-center justify-between p-2 border-b border-border/50 gap-2
	ui.Row(c.Key("ap-pdf-bar")).Shrink(0).FillWidth().Clip().Padding(6.5).Gap(6.5).AlignItems(ui.Center).Justify(ui.SpaceBetween).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		ui.Row(c.Key("nav")).Shrink(0).Gap(3.25).AlignItems(ui.Center).Children(func() {
			if apGhostBtn(c.Key("prev"), p, apIChevronLeft, 22.75, 13, i18n.T("common.previous", "Previous"), pv.page <= 1) {
				pv.page = max(1, pv.page-1)
			}
			total := "-"
			if pv.total > 0 {
				total = strconv.Itoa(pv.total)
			}
			ui.Text(c, strconv.Itoa(pv.page)+" / "+total).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				MinWidth(80).TextAlign(ui.Center).Unselectable()
			if apGhostBtn(c.Key("next"), p, apIChevronRight, 22.75, 13, i18n.T("common.next", "Next"), pv.page >= pv.total) {
				pv.page = min(pv.total, pv.page+1)
			}
		})
		ui.Row(c.Key("zoom")).Shrink(0).Gap(3.25).AlignItems(ui.Center).Children(func() {
			if apGhostBtn(c.Key("zo"), p, apIZoomOut, 22.75, 11.375, i18n.T("infographic.zoomOut", "Zoom out"), false) {
				pv.scale = max(0.25, pv.scale-0.25)
			}
			ui.Text(c, strconv.Itoa(int(math.Round(float64(pv.scale*100))))+"%").FontSize(textXs).LineHeight(lhXs).
				TextColor(p.MutedForeground).Width(39).TextAlign(ui.Center).Unselectable()
			if apGhostBtn(c.Key("zi"), p, apIZoomIn, 22.75, 11.375, i18n.T("infographic.zoomIn", "Zoom in"), false) {
				pv.scale = min(5, pv.scale+0.25)
			}
			// A drag selects the page's text now, so no "Drag to pan" here.
			if apGhostBtn(c.Key("rs"), p, apIRotateCcw, 22.75, 11.375, i18n.T("infographic.resetView", "Reset view"), false) {
				pv.scale = 1
			}
		})
	})
	if pv.total > 0 {
		apPdfPages[pv.key] = pv.page
		fxPdfPageSave(pv.key, pv.path, pv.page) // fx_pdf.go
		w.set("go", "apGo("+strconv.Itoa(pv.page)+","+strconv.FormatFloat(float64(pv.scale), 'f', -1, 32)+")")
	}
	ui.Box(c.Key("ap-pdf-body")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		w.build(c, p.Background)
		if pv.loading {
			ui.Column(c.Key("ld")).Absolute().Top(0).Left(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				apCenterSpin(c, p, 26)
			})
		}
	})
}

const apPreviewHead = `<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`

// apCSSHex is c as #rrggbb.
func apCSSHex(c ui.Color) string {
	const h = "0123456789abcdef"
	return string([]byte{'#', h[c.R>>4], h[c.R&15], h[c.G>>4], h[c.G&15], h[c.B>>4], h[c.B&15]})
}

// apJSString is s as a JS string literal.
func apJSString(s string) string { return strconv.Quote(s) }

// apPdfDoc is the PDF preview's page: every page in one column that
// scrolls, as a PDF reader's continuous view does, so the end of one page
// and the start of the next show together; the page's text can be
// selected and copied (Discord: doubl4door). Pages draw as they come near
// the view and drop their pixels when they leave it; the page at the top
// third of the view is the one the toolbar shows.
func apPdfDoc(base, file string, page int) string {
	return apPreviewHead + `<style>
html,body{margin:0;background:transparent}
body{user-select:none;-webkit-user-select:none}
#s{box-sizing:border-box;width:max-content;min-width:100%;padding:12px 12px 0}
.pg{position:relative;margin:0 auto 12px;background:#fff;box-shadow:0 0 0 1px rgba(0,0,0,.08);
  --scale-round-x:1px;--scale-round-y:1px;--scale-factor:1;--total-scale-factor:calc(var(--scale-factor) * var(--user-unit))}
.pg canvas{position:absolute;inset:0;width:100%;height:100%;display:block}
` + azPdfTextLayerCSS + w1PdfAnnotCSS + `
</style></head><body><div id="s"></div>
<script type="module">
import * as pdfjs from '` + base + `/a/pdf.min.mjs';
pdfjs.GlobalWorkerOptions.workerSrc = '` + base + `/a/pdf.worker.min.mjs';
const post = t => { document.title = 'ap:' + t; };
const se = document.scrollingElement, sv = document.getElementById('s');
const PAD = 12, GAP = 12;
let doc = null, page = ` + strconv.Itoa(page) + `, scale = 1, sizes = [], slots = [], tops = [];
// pinned: the page Go or a link went to, while the view stays where that put it.
let pinned = 0, pinnedY = -1, timer = 0;
// The pages this page turned to itself: Go hands each back through apGo,
// and an echo that lands after a later turn must not undo it.
const sent = [];
const told = p => { sent.push({ p, at: Date.now() }); post('pdf:n:' + p + ':' + doc.numPages); };
const hOf = i => sizes[i].h * scale, wOf = i => sizes[i].w * scale;
// at is the page at document height y.
const at = y => {
  let lo = 0, hi = tops.length - 1;
  while (lo < hi) { const m = (lo + hi + 1) >> 1; if (tops[m] <= y) lo = m; else hi = m - 1; }
  return lo;
};
function layout() {
  sv.style.setProperty('--user-unit', String(scale));
  let y = PAD;
  for (let i = 0; i < slots.length; i++) {
    tops[i] = y;
    slots[i].style.width = wOf(i) + 'px'; slots[i].style.height = hOf(i) + 'px';
    y += hOf(i) + GAP;
  }
}
// keep holds what is under the view's point (cx, cy) there through fn.
function keep(cx, cy, fn) {
  const y = se.scrollTop + cy, i = at(y), fy = (y - tops[i]) / hOf(i);
  const fx = (se.scrollLeft + cx - (sv.offsetWidth - wOf(i)) / 2) / wOf(i);
  fn();
  se.scrollTop = tops[i] + fy * hOf(i) - cy;
  se.scrollLeft = (sv.offsetWidth - wOf(i)) / 2 + fx * wOf(i) - cx;
  if (pinned) pinnedY = se.scrollTop;
}
const goPage = p => {
  if (!doc || p < 1 || p > doc.numPages) return;
  page = p; pinned = p;
  se.scrollTop = Math.max(0, tops[p - 1] - GAP);
  pinnedY = se.scrollTop;
};
` + w1PdfLinksJS + `
// The pages near the view, drawn nearest first, one at a time.
const near = new Set(), bad = new Set();
let busy = false;
async function pump() {
  if (busy) return;
  busy = true;
  try {
    for (;;) {
      let best = -1;
      for (const i of near) {
        const cv = slots[i].querySelector('canvas');
        if ((cv && +cv.dataset.s === scale) || bad.has(i + '@' + scale)) continue;
        if (best < 0 || Math.abs(i + 1 - page) < Math.abs(best + 1 - page)) best = i;
      }
      if (best < 0) break;
      try { await draw(best); } catch (e) { bad.add(best + '@' + scale); }
    }
  } finally { busy = false; }
}
async function draw(i) {
  const pe = slots[i], s = scale, pg = await doc.getPage(i + 1);
  const vp = pg.getViewport({ scale: s }), dpr = window.devicePixelRatio || 1;
  const cv = document.createElement('canvas');
  cv.width = Math.floor(vp.width * dpr); cv.height = Math.floor(vp.height * dpr);
  try {
    await pg.render({ canvas: cv, canvasContext: cv.getContext('2d'), viewport: vp, transform: dpr !== 1 ? [dpr, 0, 0, dpr, 0, 0] : undefined }).promise;
  } catch (e) { bad.add(i + '@' + s); return; }
  if (!near.has(i)) { cv.width = 0; return; }
  cv.dataset.s = String(s);
  const old = pe.querySelector('canvas');
  if (old) { old.replaceWith(cv); old.width = 0; } else pe.prepend(cv);
}
// layers gives a page its text and links once, apart from its pixels: the
// text selects while the canvas is still drawing.
async function layers(i) {
  const pe = slots[i];
  if (pe.dataset.t) return;
  pe.dataset.t = '1';
  const pg = await doc.getPage(i + 1);
  // react-pdf's text layer: transparent, positioned spans over the canvas,
  // sized by --total-scale-factor, so a zoom needs no new one.
  const vp = pg.getViewport({ scale: 1 });
  const tl = document.createElement('div'); tl.className = 'textLayer'; pe.append(tl);
  try {
    await new pdfjs.TextLayer({ container: tl, textContentSource: pg.streamTextContent({ includeMarkedContent: true }), viewport: vp }).render();
    const end = document.createElement('div'); end.className = 'endOfContent'; tl.append(end);
  } catch (e) {}
` + w1PdfAnnotJS + `
}
// look finds the pages within a screen of the view, from the scroll and
// the pages' tops (no IntersectionObserver: a page not on screen never
// gets its callbacks), drops the pixels of the rest and draws the new.
function look() {
  if (!doc) return;
  const vh = window.innerHeight || 600, a = at(Math.max(0, se.scrollTop - vh)), b = at(se.scrollTop + 2 * vh);
  for (const i of [...near]) {
    if (i >= a && i <= b) continue;
    near.delete(i);
    const cv = slots[i].querySelector('canvas');
    if (cv) { cv.width = 0; cv.remove(); }
  }
  for (let i = a; i <= b; i++) { near.add(i); layers(i); }
  pump();
}
// The page the view is on: the one at its top third, the last at the end.
function onScroll() {
  if (!doc) return;
  if (pinned && Math.abs(se.scrollTop - pinnedY) < 2) return;
  pinned = 0;
  let p = at(se.scrollTop + window.innerHeight * 0.3) + 1;
  if (se.scrollTop + window.innerHeight >= se.scrollHeight - 2) p = doc.numPages;
  if (p !== page) { page = p; told(p); }
}
let queued = false;
window.addEventListener('scroll', () => {
  if (queued) return;
  queued = true;
  // a frame, or a moment when the page is hidden and has no frames
  const run = () => { if (!queued) return; queued = false; onScroll(); look(); };
  requestAnimationFrame(run); setTimeout(run, 50);
}, { passive: true });
window.addEventListener('resize', look);
function zoomTo(ns, cx, cy) {
  keep(cx, cy, () => { scale = ns; layout(); });
  clearTimeout(timer);
  timer = setTimeout(look, 120);
}
window.addEventListener('wheel', e => {
  if (!(e.ctrlKey || e.metaKey) || !doc) return;
  e.preventDefault();
  const ns = Math.round(Math.min(Math.max(scale - e.deltaY * 0.01 * scale, 0.25), 5) * 1000) / 1000;
  if (ns === scale) return;
  zoomTo(ns, e.clientX, e.clientY);
  post('pdf:z:' + ns);
}, { passive: false });
window.apGo = (p, s) => {
  if (!doc) return;
  if (Math.abs(s - scale) > 1e-4) zoomTo(s, window.innerWidth / 2, window.innerHeight / 2);
  const now = Date.now();
  while (sent.length && now - sent[0].at > 1000) sent.shift();
  const i = sent.findIndex(t => t.p === p);
  if (i >= 0) sent.splice(0, i + 1);
  else if (p !== page) goPage(p);
};
pdfjs.getDocument({ url: ` + apJSString(file) + ` }).promise.then(async d => {
  doc = d; page = Math.min(Math.max(1, page), d.numPages);
  const v = (await d.getPage(1)).getViewport({ scale: 1 });
  for (let i = 0; i < d.numPages; i++) {
    sizes.push({ w: v.width, h: v.height });
    const pe = document.createElement('div'); pe.className = 'pg'; pe.dataset.i = String(i);
    slots.push(pe); sv.append(pe);
  }
  layout();
  goPage(page);
  post('pdf:n:' + page + ':' + d.numPages);
  look();
  // Each page's own size, a batch at a time, the view held where it is.
  let changed = false;
  for (let i = 1; i < d.numPages; i++) {
    const w = (await d.getPage(i + 1)).getViewport({ scale: 1 });
    if (w.width !== sizes[i].w || w.height !== sizes[i].h) { sizes[i] = { w: w.width, h: w.height }; changed = true; }
    if (changed && (i % 25 === 0 || i === d.numPages - 1)) { changed = false; keep(0, 0, layout); look(); }
  }
}, e => post('err:' + ((e && e.message) || e)));
</script></body></html>`
}

// --- video and audio

// apMediaPost is the script a media page reports its state with, and the
// commands it takes.
const apMediaPost = `
let lastVol = 1;
const post = () => { document.title = 'ap:m:' + m.currentTime.toFixed(2) + ':' + (isFinite(m.duration) ? m.duration : 0).toFixed(2) + ':' + (m.paused ? 0 : 1) + ':' + (m.muted ? 1 : 0) + ':' + (isFinite(m.volume) ? m.volume : 1).toFixed(2); };
['timeupdate', 'loadedmetadata', 'play', 'pause', 'ended', 'volumechange', 'seeked', 'durationchange'].forEach(n => m.addEventListener(n, post));
window.apCmd = (c, v) => {
  if (c === 'toggle') { if (m.paused) m.play(); else m.pause(); }
  else if (c === 'seek') { m.currentTime = v; post(); }
  else if (c === 'vol') {
    const nv = Math.max(0, Math.min(1, Number(v)));
    if (!isFinite(nv)) return;
    if (nv > 0) lastVol = nv;
    m.volume = nv;
    m.muted = nv === 0;
    post();
  }
  else if (c === 'mute') {
    if (m.muted || m.volume === 0) {
      m.muted = false;
      if (m.volume === 0) m.volume = lastVol > 0 ? lastVol : 1;
    } else {
      if (m.volume > 0) lastVol = m.volume;
      m.muted = true;
    }
    post();
  }
  else if (c === 'full') { if (m.requestFullscreen) m.requestFullscreen(); }
};`

// apVideoDoc is the side panel's video: its first frame and a play button
// in the middle until it plays, as the chat's inline player (cv_video.go),
// not a black box (Discord: NIZIX).
func apVideoDoc(file string) string {
	return apPreviewHead + `<style>
html,body{margin:0;height:100%;overflow:hidden;background:#000}
body{display:flex;align-items:center;justify-content:center}
video{max-width:100%;max-height:100%}
` + cvVidPlayCSS + `
</style></head><body><video id="m" playsinline preload="metadata" src=` + apJSString(cvVidFrameSrc(file)) + `></video>
` + cvVidPlayBtn + `
<script>
const m = document.getElementById('m');
m.addEventListener('error', () => { document.title = 'ap:err:Could not load video'; });` + apMediaPost + cvVidPlayJS + cvVidFullJS + `
</script></body></html>`
}

func apAudioDoc(file string, dark bool) string {
	bg, fg, border, btnBg, btnHover := "#fafafa", "#1a1a1a", "#e5e5e5", "rgba(255,255,255,.8)", "rgba(255,255,255,.9)"
	if dark {
		bg, fg, border, btnBg, btnHover = "#1e1e1e", "#e5e5e5", "#3a3a3a", "rgba(26,26,26,.8)", "rgba(26,26,26,.9)"
	}
	d := "false"
	if dark {
		d = "true"
	}
	return apPreviewHead + `<style>
html{font-size:13px}
html,body{margin:0;height:100%;overflow:hidden;background:` + bg + `}
body{display:flex;align-items:center;justify-content:center;position:relative}
canvas{position:absolute;inset:0;width:100%;height:100%}
button{position:relative;z-index:10;width:4rem;height:4rem;border-radius:9999px;border:1px solid ` + border + `;background:` + btnBg + `;
  color:` + fg + `;display:flex;align-items:center;justify-content:center;cursor:pointer;padding:0;backdrop-filter:blur(4px);
  box-shadow:0 1px 2px rgba(0,0,0,.05);transition:background .15s}
button:hover{background:` + btnHover + `}
svg{width:1.75rem;height:1.75rem}
</style></head><body><canvas id="c"></canvas>
<button id="b" aria-label="Play"></button>
<audio id="m" crossorigin="anonymous" preload="metadata" src=` + apJSString(file) + `></audio>
<script>
const dark = ` + d + `, m = document.getElementById('m'), cv = document.getElementById('c'), b = document.getElementById('b');
const icon = (body) => '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' + body + '</svg>';
const PLAY = icon('<path d="M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z"></path>');
const PAUSE = icon('<rect x="14" y="3" width="5" height="18" rx="1"></rect><rect x="5" y="3" width="5" height="18" rx="1"></rect>');
b.innerHTML = PLAY;
let ctx = null, an = null, raf = 0;
const size = () => { const r = document.body.getBoundingClientRect(); if (cv.width !== r.width || cv.height !== r.height) { cv.width = r.width; cv.height = r.height; } };
function idle() {
  size(); const g = cv.getContext('2d'); g.clearRect(0, 0, cv.width, cv.height);
  const n = 64, bw = cv.width / n - 2;
  g.fillStyle = dark ? 'rgba(152, 195, 121, 0.2)' : 'rgba(80, 161, 79, 0.2)';
  for (let i = 0; i < n; i++) {
    const h = 4 + (Math.sin((i / n) * Math.PI * 4) * 0.5 + 0.5) * 20, x = i * (bw + 2) + 2, y = (cv.height - h) / 2;
    g.beginPath(); g.roundRect(x, y, bw, h, 2); g.fill();
  }
}
function live() {
  size(); const g = cv.getContext('2d'), data = new Uint8Array(an.frequencyBinCount);
  an.getByteFrequencyData(data); g.clearRect(0, 0, cv.width, cv.height);
  const n = 64, bw = cv.width / n - 2, maxH = cv.height * 0.8;
  const c1 = dark ? 'rgba(152, 195, 121, 0.8)' : 'rgba(80, 161, 79, 0.8)', c2 = dark ? 'rgba(152, 195, 121, 0.3)' : 'rgba(80, 161, 79, 0.3)';
  for (let i = 0; i < n; i++) {
    const v = data[Math.floor((i / n) * data.length)] / 255, h = Math.max(4, v * maxH), x = i * (bw + 2) + 2, y = (cv.height - h) / 2;
    const gr = g.createLinearGradient(x, y, x, y + h); gr.addColorStop(0, c1); gr.addColorStop(0.5, c1); gr.addColorStop(1, c2);
    g.fillStyle = gr; g.beginPath(); g.roundRect(x, y, bw, h, 2); g.fill();
  }
  raf = requestAnimationFrame(live);
}
function setup() {
  if (ctx) return;
  try {
    ctx = new AudioContext(); an = ctx.createAnalyser(); an.fftSize = 256; an.smoothingTimeConstant = 0.8;
    const src = ctx.createMediaElementSource(m); src.connect(an); an.connect(ctx.destination);
  } catch (e) { ctx = null; an = null; }
}
m.addEventListener('play', () => { b.innerHTML = PAUSE; if (an) { if (ctx.state === 'suspended') ctx.resume(); cancelAnimationFrame(raf); live(); } });
m.addEventListener('pause', () => { b.innerHTML = PLAY; cancelAnimationFrame(raf); idle(); });
m.addEventListener('ended', () => { b.innerHTML = PLAY; cancelAnimationFrame(raf); idle(); });
m.addEventListener('error', () => { document.title = 'ap:err:Could not load audio'; });
b.addEventListener('click', () => { setup(); if (m.paused) m.play(); else m.pause(); });
window.addEventListener('resize', () => { if (m.paused) idle(); });
idle();` + apMediaPost + `
const cmd = window.apCmd; window.apCmd = (c, v) => { if (c === 'toggle') setup(); cmd(c, v); };
</script></body></html>`
}

// apFmtTime is formatTime: m:ss.
func apFmtTime(t float64) string {
	if t < 0 || math.IsNaN(t) || math.IsInf(t, 0) {
		t = 0
	}
	s := int(t)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// apMediaView is VideoPreview / AudioPreview: the page over the controls.
func (a *App) apMediaView(c *ui.Context, p *theme.Palette, pv *apPrev, video bool) {
	if pv.err != "" {
		what := "audio"
		if video {
			what = "video"
		}
		apCenterErr(c, p, "Failed to load "+what+": "+pv.err)
		return
	}
	w := pv.web
	bg := p.Muted.Alpha(0.3).Over(p.Background)
	if video {
		bg = ui.Hex("#000000")
	}
	ui.Column(c.Key("ap-media")).Grow(1).FillWidth().MinHeight(0).Background(bg).Children(func() {
		ui.Box(c.Key("view")).Grow(1).FillWidth().MinHeight(0).Background(bg).Children(func() {
			if a.apS().fullWeb != w { // full screen: cvVidFullscreen draws it
				w.build(c, bg)
			}
		})
		// flex items-center gap-2 p-3 bg-background/90 border-t border-border
		ui.Row(c.Key("ctl")).Shrink(0).FillWidth().Padding(9.75).Gap(6.5).AlignItems(ui.Center).
			Background(p.Background.Alpha(0.9).Over(bg)).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			icon := apIPlay
			if pv.playing {
				icon = apIPause
			}
			if apGhostBtn(c.Key("play"), p, icon, 26, 13, i18n.T("common.play", "Play"), false) {
				w.apEval("apCmd('toggle')")
			}
			ui.Text(c.Key("cur"), apFmtTime(pv.cur)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MinWidth(40).Unselectable()
			ui.Row(c.Key("seek")).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				hi := pv.dur
				if hi <= 0 {
					hi = 100
				}
				if v, ok := memSlider(c, p, pv.cur, 0, hi, 0.1); ok {
					pv.cur = v
					w.apEval("apCmd('seek'," + strconv.FormatFloat(v, 'f', 2, 64) + ")")
				}
			})
			ui.Text(c.Key("dur"), apFmtTime(pv.dur)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MinWidth(40).Unselectable()
			curVol := 1.0
			if pv.volSet {
				curVol = min(1, max(0, pv.vol))
			}
			effPct := math.Round(curVol * 100)
			if pv.muted {
				effPct = 0
			}
			volIcon := apIVolume2
			if pv.muted || effPct == 0 {
				volIcon = apIVolumeX
			}
			if apGhostBtn(c.Key("mute"), p, volIcon, 26, 13, i18n.T("common.mute", "Mute"), false) {
				w.apEval("apCmd('mute')")
			}
			ui.Row(c.Key("vol")).Width(60).Shrink(0).AlignItems(ui.Center).Children(func() {
				if v, ok := memSlider(c, p, effPct, 0, 100, 1); ok {
					frac := v / 100
					pv.vol = frac
					pv.volSet = true
					pv.muted = v <= 0
					w.apEval("apCmd('vol'," + strconv.FormatFloat(frac, 'f', 2, 64) + ")")
				}
			})
			ui.Text(c.Key("vol-pct"), fmt.Sprintf("%.0f%%", effPct)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MinWidth(30).Shrink(0).Unselectable()
			if video && apGhostBtn(c.Key("full"), p, apIMaximize, 26, 13, i18n.T("common.fullscreen", "Fullscreen"), false) {
				w.apEval("apCmd('full')")
			}
		})
	})
}

// --- DOCX

// apDocxDoc is DocxPreview: no background of its own, so the page takes
// the panel's (bg).
func apDocxDoc(base, file string, dark bool, bg string) string {
	fg, border, th := "#1a1a1a", "#e0e0e0", "#f5f5f5"
	if dark {
		fg, border, th = "#e5e5e5", "#404040", "#2a2a2a"
	}
	return apPreviewHead + `<style>
html{font-size:13px}
html,body{margin:0;background:` + bg + `}
.docx-content{font-family:'Segoe UI',Tahoma,Geneva,Verdana,sans-serif;line-height:1.6;color:` + fg + `;padding:24px;max-width:800px;margin:0 auto}
.docx-content h1,.docx-content h2,.docx-content h3,.docx-content h4,.docx-content h5,.docx-content h6{margin-top:1.5em;margin-bottom:.5em}
.docx-content p{margin:.5em 0}
.docx-content table{border-collapse:collapse;width:100%;margin:16px 0}
.docx-content th,.docx-content td{border:1px solid ` + border + `;padding:8px 12px;text-align:left}
.docx-content th{background:` + th + `}
.docx-content img{max-width:100%;height:auto}
.docx-content ul,.docx-content ol{padding-left:2em;margin:.5em 0}
.docx-content li{margin:.25em 0}
</style><script src="` + base + `/a/mammoth.browser.min.js"></script></head><body><div class="docx-content" id="d"></div>
<script>
fetch(` + apJSString(file) + `).then(r => { if (!r.ok) throw new Error('Failed to fetch document'); return r.arrayBuffer(); })
  .then(b => mammoth.convertToHtml({ arrayBuffer: b }))
  .then(r => { document.getElementById('d').innerHTML = r.value; document.title = 'ap:ok'; })
  .catch(e => { document.title = 'ap:err:' + ((e && e.message) || e); });
</script></body></html>`
}

func (a *App) apDocxView(c *ui.Context, p *theme.Palette, pv *apPrev) {
	if pv.err != "" {
		apCenterErr(c, p, "Failed to load document: "+pv.err)
		return
	}
	bg := p.Background
	ui.Box(c.Key("ap-docx")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		pv.web.build(c, bg)
		if pv.loading {
			ui.Column(c.Key("ld")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(bg).Children(func() {
				apCenterSpin(c, p, 26)
			})
		}
	})
}

package app

// SvgRenderer and MermaidRenderer. Both draw natively when they can (the
// SVG through mygo's vector renderer, the diagram through the chat's
// mermaid layout) and fall back to a web view for what those leave out:
// SVG text, images and filters; diagram types other than flowcharts and
// sequences.

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	apSvgScriptRe = lazyre.New(`(?is)<script\b[^<]*(?:(?:[^<]+|<)*?)</script>`)
	apSvgOnRe     = lazyre.New(`(?i)\s+on\w+\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)`)
	apSvgWebRe    = lazyre.New(`(?i)<(textPath|image|foreignObject|pattern|filter|fe\w+|animate\w*)\b`)
)

const (
	apMaxSvgCaches     = 64
	apMaxMermaidCaches = 64
)

var apVisualSeq uint64

// apSvgCache is a parsed SVG artifact.
type apSvgCache struct {
	content string
	svg     *ui.SVG
	web     bool // drawn by a web view
	err     string
	doc     string
	url     string
	used    uint64
}

var apSvgCaches = map[string]*apSvgCache{}

func apTrimSvgCaches(keep string) {
	for len(apSvgCaches) > apMaxSvgCaches {
		var oldest string
		var oldestUsed uint64
		first := true
		for k, v := range apSvgCaches {
			if k == keep {
				continue
			}
			var u uint64
			if v != nil {
				u = v.used
			}
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			break
		}
		delete(apSvgCaches, oldest)
	}
}

// apSanitizeSvg is SvgRenderer's sanitizer.
func apSanitizeSvg(s string) string {
	return apSvgOnRe.ReplaceAllString(apSvgScriptRe.ReplaceAllString(s, ""), "")
}

func apSvgDoc(svg string, dark bool) string {
	return `<!DOCTYPE html><html><head><meta charset="utf-8"><style>
html,body{margin:0;height:100%;background:transparent;overflow:auto}
#w{display:flex;align-items:center;justify-content:center;padding:16px;min-height:100%;box-sizing:border-box}
#d{transition:transform 200ms;transform-origin:center}
#d>svg{max-width:100%;height:auto}
</style></head><body><div id="w"><div id="d">` + svg + `</div></div></body></html>`
}

// apZoomBar is SvgRenderer's toolbar: zoom out, the percent, zoom in, reset.
func apZoomBar(c *ui.Context, p *theme.Palette, zoom *float32, minZ, maxZ float32) {
	ui.Row(c.Key("ap-svg-bar")).Shrink(0).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Gap(6.5).Padding(6.5).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5)).Children(func() {
		if apGhostBtn(c.Key("zo"), p, apIZoomOut, 22.75, 11.375, i18n.T("infographic.zoomOut", "Zoom out"), false) {
			*zoom = max(minZ, *zoom-0.25)
		}
		ui.Text(c, strconv.Itoa(int(math.Round(float64(*zoom*100))))+"%").FontSize(textXs).LineHeight(lhXs).
			TextColor(p.MutedForeground).Width(39).TextAlign(ui.Center).Unselectable()
		if apGhostBtn(c.Key("zi"), p, apIZoomIn, 22.75, 11.375, i18n.T("infographic.zoomIn", "Zoom in"), false) {
			*zoom = min(maxZ, *zoom+0.25)
		}
		if apGhostBtn(c.Key("zr"), p, apIRotateCcw, 22.75, 11.375, i18n.T("infographic.resetView", "Reset view"), false) {
			*zoom = 1
		}
	})
}

// apGhostBtn is a Button size="icon" variant="ghost".
func apGhostBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, size, iconSize float32, label string, disabled bool) bool {
	b := ui.ButtonBase(c).Size(size, size).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).
		Disabled(disabled).Shrink(0)
	bg := ui.Color{}
	if b.Hovered() && !disabled {
		bg = p.Muted.Alpha(0.5)
	}
	b.Background(fadeColor(b, "bg", bg, hoverDuration))
	// m3: disabled:opacity-50 is Disabled's own half alpha (mygo ownAlpha); an Opacity here dimmed it twice
	b.Children(func() { ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(p.Foreground) })
	return b.Clicked() && !disabled
}

func (a *App) apSvgRenderer(c *ui.Context, p *theme.Palette, s *apState, art *apArtifact) {
	sc := apSvgCaches[art.id]
	if sc == nil {
		sc = &apSvgCache{}
		apSvgCaches[art.id] = sc
	}
	apVisualSeq++
	sc.used = apVisualSeq
	apTrimSvgCaches(art.id)
	if sc.content != art.content || sc.svg == nil && !sc.web && sc.err == "" {
		sc.content, sc.svg, sc.web, sc.err, sc.doc, sc.url = art.content, nil, false, "", "", ""
		clean := apSanitizeSvg(art.content)
		switch {
		case !strings.Contains(strings.ToLower(clean), "<svg"):
			sc.err = "Invalid SVG: missing <svg> tag"
		case apSvgWebRe.MatchString(clean):
			sc.web = true
		default:
			if v, err := ui.ParseSVG([]byte(clean)); err == nil {
				sc.svg = v
			} else {
				sc.web = true
			}
		}
		if sc.web {
			sc.doc = apSvgDoc(clean, p.Dark)
		}
	}
	if sc.err != "" {
		apErrorState(c, p, sc.err)
		return
	}
	v := s.view(art.id)
	ui.Column(c.Key("ap-svg")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		apZoomBar(c, p, &v.svgZoom, 0.25, 3)
		if sc.web {
			w := a.apWebGet(s, art.id+"|svg")
			if srv := a.apServe(); srv != nil && sc.url == "" {
				sc.url = srv.pageURL(sc.doc)
			}
			if sc.url != "" {
				w.loadURL(sc.url, c.Now())
			}
			w.set("zoom", "document.getElementById('d').style.transform='scale("+strconv.FormatFloat(float64(v.svgZoom), 'f', 2, 32)+")'")
			w.build(c, ui.Color{})
			return
		}
		iw, ih := ui.ImageSize(sc.svg)
		if iw <= 0 || ih <= 0 {
			iw, ih = 300, 150
		}
		sv := ui.ScrollBoth(c.Key("ap-svg-sc")).Grow(1).FillWidth().MinHeight(0)
		vp := sv.Bounds()
		if vp.W > 26 && iw > vp.W-26 {
			iw, ih = vp.W-26, ih*(vp.W-26)/iw
		}
		sv.Children(func() {
			ui.Column(c.Key("ap-svg-in")).FillWidth().MinHeight(max(vp.H, 0)).Padding(13).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				img := ui.Image(c.Key("ap-svg-img"), sc.svg).Size(iw, ih)
				z := img.AnimateWith("zoom", v.svgZoom, 200*time.Millisecond, cssEase)
				img.TransformOrigin(0.5, 0.5).Scale(z, z)
			})
		})
	})
}

// apMermaidCache is a laid-out diagram, or the page that draws it.
type apMermaidCache struct {
	content string
	open    bool // laid out while it streamed
	dark    bool
	d       *merDiagram
	at      time.Time
	web     bool
	doc     string
	err     string
	ready   bool
	url     string
	used    uint64
}

var apMermaidCaches = map[string]*apMermaidCache{}

func apTrimMermaidCaches(keep string) {
	for len(apMermaidCaches) > apMaxMermaidCaches {
		var oldest string
		var oldestUsed uint64
		first := true
		for k, v := range apMermaidCaches {
			if k == keep {
				continue
			}
			var u uint64
			if v != nil {
				u = v.used
			}
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			break
		}
		delete(apMermaidCaches, oldest)
	}
}

func apMermaidDoc(code string, dark bool) string {
	theme := "default"
	if dark {
		theme = "dark"
	}
	src, _ := json.Marshal(code)
	base := ""
	if s := apSrvNow(); s != nil {
		base = s.base
	}
	return `<!DOCTYPE html><html><head><meta charset="utf-8"><style>
html,body{margin:0;height:100%;overflow:hidden;background:transparent}
#w{height:100%;cursor:grab;touch-action:none}
#w.drag{cursor:grabbing}
#d{display:flex;align-items:center;justify-content:center;padding:16px;min-height:100%;box-sizing:border-box;transform-origin:center;transition:transform 75ms}
#w.drag #d{transition:none}
</style><script src="` + base + `/a/mermaid.min.js"></script></head><body><div id="w"><div id="d"></div></div><script>
let z=1,x=0,y=0;const d=document.getElementById('d'),w=document.getElementById('w');
function apply(){d.style.transform='translate('+x+'px,'+y+'px) scale('+z+')'}
window.apZoom=function(v,reset){z=v;if(reset){x=0;y=0}apply()};
let sx,sy,ox,oy,drag=false;
w.addEventListener('mousedown',e=>{if(e.button!==0)return;drag=true;sx=e.clientX;sy=e.clientY;ox=x;oy=y;w.classList.add('drag')});
addEventListener('mousemove',e=>{if(!drag)return;x=ox+e.clientX-sx;y=oy+e.clientY-sy;apply()});
addEventListener('mouseup',()=>{drag=false;w.classList.remove('drag')});
w.addEventListener('wheel',e=>{e.preventDefault();z=Math.min(4,Math.max(0.25,z+(e.deltaY<0?0.25:-0.25)));apply();document.title='ap:z:'+z},{passive:false});
(async()=>{try{mermaid.initialize({startOnLoad:false,theme:'` + theme + `',securityLevel:'loose',suppressErrorRendering:true});
const r=await mermaid.render('m'+Date.now(),` + string(src) + `);d.innerHTML=r.svg;document.title='ap:ok'}
catch(e){document.title='ap:err:'+(e&&e.message||'Failed to render Mermaid diagram')}})();
</script></body></html>`
}

// apMermaidRenderer is MermaidRenderer: drag to pan, zoom 25–400% from the
// floating controls (and the wheel, in the web fallback).
func (a *App) apMermaidRenderer(c *ui.Context, p *theme.Palette, s *apState, art *apArtifact) {
	mc := apMermaidCaches[art.id]
	if mc == nil {
		mc = &apMermaidCache{}
		apMermaidCaches[art.id] = mc
	}
	apVisualSeq++
	mc.used = apVisualSeq
	apTrimMermaidCaches(art.id)
	now := c.Now()
	stale := mc.content != art.content || mc.dark != p.Dark || mc.open != art.streaming
	if stale || m2BmStale(mc.d, art.content, art.streaming) {
		if !stale || !art.streaming || mc.content == "" || now.Sub(mc.at) >= 260*time.Millisecond {
			mc.content, mc.dark, mc.open, mc.at = art.content, p.Dark, art.streaming, now
			// The chat's own drawing (m2_bm.go), so that opening a diagram
			// doesn't change how it looks.
			if d, ok := a.m2MerParse(art.content, merPalette(p), art.streaming); ok {
				mc.d, mc.web = d, false
			} else if !art.streaming {
				mc.d, mc.web, mc.err, mc.ready = nil, true, "", false
				a.apServe()
				mc.doc = apMermaidDoc(art.content, p.Dark)
				if srv := apSrvNow(); srv != nil {
					mc.url = srv.pageURL(mc.doc)
				}
			}
		} else {
			c.After(260 * time.Millisecond)
		}
	}
	v := s.view(art.id)
	const minZ, maxZ = 0.25, 4
	if mc.web && mc.err != "" {
		apErrorState(c, p, mc.err)
		return
	}
	box := ui.Column(c.Key("ap-mer")).Grow(1).FillWidth().MinHeight(0).Clip().Unselectable()
	if !mc.web {
		azZoomInput(box, &v.zoom, minZ, maxZ, 0.25, false)
		dragging := false
		if dx, dy, ok := box.Dragged(); ok {
			v.panX += dx
			v.panY += dy
			dragging = true
		}
		if dragging {
			box.Cursor(ui.CursorGrabbing)
		} else {
			box.Cursor(ui.CursorGrab)
		}
	}
	box.Children(func() {
		if mc.web {
			w := a.apWebGet(s, art.id+"|mermaid")
			w.onMsg = func(m string) {
				switch {
				case m == "ok":
					mc.ready = true
				case strings.HasPrefix(m, "err:"):
					mc.err = m[4:]
				case strings.HasPrefix(m, "z:"):
					if f, err := strconv.ParseFloat(m[2:], 32); err == nil {
						v.zoom = float32(f)
						w.applied["zoom"] = apZoomJS(v.zoom, false)
					}
				}
			}
			if mc.url != "" {
				w.loadURL(mc.url, now)
			}
			w.set("zoom", apZoomJS(v.zoom, v.panX == 0 && v.panY == 0))
			w.build(c, ui.Color{})
			if !mc.ready {
				ui.Box(c.Key("ap-mer-load")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Children(func() { apLoading(c, p) })
			}
		} else if d := mc.d; d != nil {
			ui.Box(c.Key("ap-mer-draw")).Grow(1).FillWidth().MinHeight(0).Draw(func(pt *ui.Painter, r ui.Rect) {
				// p-4, the diagram at its own size (shrunk to fit), zoomed
				// about the middle.
				most := float32(1)
				if s.full {
					most = 2 // full screen, a small diagram grows
				}
				fit := min(most, (r.W-26)/d.w, (r.H-26)/d.h)
				if fit <= 0 {
					return
				}
				z := fit * v.zoom
				view := ui.Scaling(z, z).Then(ui.Translation(v.panX, v.panY))
				pt.Transform(view, r.X+r.W/2, r.Y+r.H/2, func() {
					d.draw(pt, r.X+r.W/2-d.w/2, r.Y+r.H/2-d.h/2)
				})
			})
		} else {
			apLoading(c, p)
		}
		// absolute top-2 right-2, bg-background/80, rounded-md, border, p-1, gap-1.
		ui.Row(c.Key("ap-mer-bar")).Absolute().Top(6.5).Right(6.5).Gap(3.25).Padding(3.25).AlignItems(ui.Center).
			Background(p.Background.Alpha(0.8)).Border(1, p.Border).Radius(radiusMd).BackdropBlur(8).Children(func() {
			if apGhostBtn(c.Key("zo"), p, apIZoomOut, 22.75, 13, i18n.T("infographic.zoomOut", "Zoom out"), v.zoom <= minZ) {
				v.zoom = max(minZ, v.zoom-0.25)
			}
			ui.Text(c, strconv.Itoa(int(math.Round(float64(v.zoom*100))))+"%").FontSize(textXs).LineHeight(lhXs).
				TextColor(p.MutedForeground).MinWidth(39).TextAlign(ui.Center).Unselectable()
			if apGhostBtn(c.Key("zi"), p, apIZoomIn, 22.75, 13, i18n.T("infographic.zoomIn", "Zoom in"), v.zoom >= maxZ) {
				v.zoom = min(maxZ, v.zoom+0.25)
			}
			if apGhostBtn(c.Key("zr"), p, apIRotateCcw, 22.75, 13, i18n.T("infographic.resetView", "Reset view"), v.zoom == 1 && v.panX == 0 && v.panY == 0) {
				v.zoom, v.panX, v.panY = 1, 0, 0
				if w := s.webs[art.id+"|mermaid"]; w != nil {
					delete(w.applied, "zoom")
				}
			}
			a.w1MerAnnotate(c, p, s, art, mc) // w1_mermaid.go: also the web fallback
		})
	})
}

func apZoomJS(z float32, reset bool) string {
	return "window.apZoom&&apZoom(" + strconv.FormatFloat(float64(z), 'f', 2, 32) + "," + strconv.FormatBool(reset) + ")"
}

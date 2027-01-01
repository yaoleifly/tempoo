package app

// Generative UI: WidgetRenderer's diagonal shimmer while a streaming
// widget's layout has settled.

import (
	"strconv"
	"time"
)

// azBpgSettle is how long the widget's element count must hold before
// the shimmer shows (the 1.2s settle timer).
const azBpgSettle = 1200 * time.Millisecond

// azBpgShim is a widget's shimmer state: the last element count the page
// reported and whether the layout has settled since.
type azBpgShim struct {
	count, prev int
	gen         int
	settled     bool
	on          bool
}

var azBpgShims = map[*bpgWidget]*azBpgShim{}

func azBpgShimOf(w *bpgWidget) *azBpgShim {
	s := azBpgShims[w]
	if s == nil {
		if len(azBpgShims) > 256 {
			clear(azBpgShims)
		}
		s = &azBpgShim{}
		azBpgShims[w] = s
	}
	return s
}

// azBpgElements records a widget-resize message's elementCount. UI thread.
func azBpgElements(w *bpgWidget, n *int) {
	if n != nil {
		azBpgShimOf(w).count = *n
	}
}

// azBpgShimmer runs the settle effect for this frame and shows or hides
// the shimmer: only while streaming, once the widget is ready and its
// element count has held for 1.2s. The band is drawn in the page, over
// the content, as the iframe's sibling overlay is (a native view cannot
// be painted over).
func (a *App) azBpgShimmer(w *bpgWidget, streaming, ready, dark bool) bool {
	s := azBpgShimOf(w)
	if !streaming || !ready {
		s.settled, s.prev = false, 0
		s.gen++
	} else if s.count != s.prev {
		s.prev, s.settled = s.count, false
		s.gen++
		gen := s.gen
		time.AfterFunc(azBpgSettle, func() {
			a.update(func() {
				if s.gen == gen {
					s.settled = true
				}
			})
		})
	}
	show := streaming && ready && s.settled
	if show != s.on {
		s.on = show
		w.eval(azBpgShimmerJS(show, dark))
	}
	return show
}

// azBpgShimmerJS shows or hides the shimmer overlay in the widget page:
// inset 0, rounded-xl, fading over 600ms ease-out, its 200% band sweeping
// diagonally every 2.2s ease-in-out (widget-shimmer).
func azBpgShimmerJS(on, dark bool) string {
	band := "linear-gradient(135deg, transparent 40%, rgba(255,255,255,0.25) 45%, rgba(255,255,255,0.5) 50%, rgba(255,255,255,0.25) 55%, transparent 60%)"
	if dark {
		band = "linear-gradient(135deg, transparent 40%, rgba(255,255,255,0.03) 45%, rgba(255,255,255,0.07) 50%, rgba(255,255,255,0.03) 55%, transparent 60%)"
	}
	return `(function(on, band) {
var o = document.getElementById('__almaShimmer');
if (!o) {
  if (!on) return;
  var st = document.createElement('style');
  st.textContent = '@keyframes __almaShim{0%{transform:translateX(-60%) translateY(-60%)}100%{transform:translateX(60%) translateY(60%)}}@media (prefers-reduced-motion: reduce){#__almaShimmer>div{animation:none!important}}';
  document.documentElement.appendChild(st);
  o = document.createElement('div');
  o.id = '__almaShimmer';
  o.setAttribute('aria-hidden', 'true');
  o.style.cssText = 'position:fixed;inset:0;pointer-events:none;overflow:hidden;border-radius:12px;z-index:2147483647;opacity:0;transition:opacity 600ms ease-out';
  var b = document.createElement('div');
  b.style.cssText = 'position:absolute;width:200%;height:200%;top:-50%;left:-50%';
  o.appendChild(b);
  document.documentElement.appendChild(o);
  void o.offsetWidth;
}
o.firstChild.style.background = band;
o.firstChild.style.animation = on ? '__almaShim 2.2s ease-in-out infinite' : 'none';
o.style.opacity = on ? '1' : '0';
})(` + strconv.FormatBool(on) + `, ` + bpgJS(band) + `)`
}

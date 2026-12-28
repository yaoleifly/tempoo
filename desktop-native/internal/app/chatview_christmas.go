package app

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ChristmasEffects.tsx and ChristmasContext.tsx: a thread whose assistant
// wrote the <--Christmas--> marker snows, during Christmas (Dec 24 from
// 18:30, Dec 25 all day), with Jingle Bells playing; the marker shows a
// knitted stocking holding the snow and music toggles.

// cvRem is DIPs per Tailwind spacing pixel: the app's root font size is
// 13px, so rem-based classes (p-0.5, w-3.5, gap-0.5) are 0.8125 of their
// nominal px, while px literals (canvas, inline styles) are DIPs 1:1.
const cvRem = 0.8125

const (
	cvXmasMusicURL    = ""
	cvXmasMusicVolume = 0.7
	cvXmasEffectKey   = "christmas-effect-enabled"
	cvXmasMutedKey    = "christmas-music-muted"
	cvFlakesDark      = 150
	cvFlakesLight     = 220 // more in light mode, for visibility
)

// cvXmasNow is the clock isChristmasTime reads; tests and refs pin it.
var cvXmasNow = time.Now

// cvIsChristmasTime is isChristmasTime.
func cvIsChristmasTime() bool {
	now := cvXmasNow()
	if now.Month() != time.December {
		return false
	}
	switch now.Day() {
	case 25:
		return true
	case 24:
		h, m := now.Hour(), now.Minute()
		return h > 18 || (h == 18 && m >= 30)
	}
	return false
}

type cvFlake struct {
	x, y, radius, speed, wind, opacity, wobble, wobbleSpeed, drift float32
}

// cvChristmas is ChristmasContext's state, with the snowfall's.
type cvChristmas struct {
	loaded         bool
	effect, muted  bool
	threads        map[string]bool
	scanned        map[string]int // thread → the message signature last scanned
	music          *audio.Player
	musicLoad      bool
	playing        bool
	controlSeen    map[string]time.Time
	flakes         [cvFlakesLight]cvFlake
	nflakes        int
	fw, fh         float32
	dark           bool
	t, fps         float32
	last           time.Time
	stops          [3]ui.GradientStop
	drawSnow       func(*ui.Painter, ui.Rect)
	accum          map[cvSnowKey]*cvSnowAccum
	accumSparkleAt time.Time
	hd             map[string]hdcXmasScan // herdr chats, by pane key (hdc_xmas.go)
}

func (x *cvChristmas) load() {
	if x.loaded {
		return
	}
	x.loaded = true
	x.effect = cvLocalBool(cvXmasEffectKey, true)
	x.muted = cvLocalBool(cvXmasMutedKey, false)
	x.threads = map[string]bool{}
	x.scanned = map[string]int{}
	x.controlSeen = map[string]time.Time{}
	x.accum = map[cvSnowKey]*cvSnowAccum{}
	x.drawSnow = x.paintSnow
}

func cvLocalBool(key string, def bool) bool {
	v, ok := cvLocalGet(key)
	if !ok {
		return def
	}
	return v == "true"
}

// cvXmas returns the window's Christmas state, loaded.
func (a *App) cvXmas() *cvChristmas {
	x := &a.cvApp().xmas
	x.load()
	return x
}

// cvChristmasThread is isChristmasThread: the current thread wrote the
// marker, and it is still Christmas.
func (a *App) cvChristmasThread() bool {
	if a.current == "" || !cvIsChristmasTime() {
		return false
	}
	x := a.cvXmas()
	if x.threads[a.current] {
		return true
	}
	// Chat.tsx's detection effect, rerun only when the messages change.
	ts := a.states[a.current]
	if ts == nil || ts.data == nil {
		return false
	}
	msgs := ts.data.Messages
	sig := len(msgs)
	if n := len(msgs); n > 0 {
		for _, pt := range msgs[n-1].Message.Parts {
			sig = sig*31 + len(pt.Text)
		}
	}
	if s, ok := x.scanned[a.current]; ok && s == sig {
		return false
	}
	x.scanned[a.current] = sig
	for i := range msgs {
		m := &msgs[i].Message
		if m.Role != "assistant" {
			continue
		}
		for j := range m.Parts {
			if m.Parts[j].Type == "text" && cvXmasMarked(m.Parts[j].Text) {
				x.threads[a.current] = true
				return true
			}
		}
	}
	return false
}

// cvChristmasOnScreen is the chat on screen is a Christmas one: an Alma
// thread with the marker, or a herdr chat with a greeting (hdc_xmas.go).
func (a *App) cvChristmasOnScreen() bool {
	return a.cvChristmasThread() || a.hdcChristmasChat()
}

// cvIsSnowing is isSnowing.
func (a *App) cvIsSnowing() bool {
	return a.cvChristmasOnScreen() && a.cvXmas().effect
}

// cvXmasMusic plays the music in a Christmas thread unless muted, and
// pauses it otherwise.
func (a *App) cvXmasMusic() {
	x := a.cvXmas()
	want := a.cvChristmasOnScreen() && !x.muted && cvOnbMedia() && cvXmasMusicURL != ""
	if want && x.music == nil && !x.musicLoad {
		x.musicLoad = true
		go func() {
			p, err := cvMediaFile(cvXmasMusicURL)
			if err != nil {
				return
			}
			d, err := cvOpenAudio(p)
			if err != nil {
				return
			}
			pl := audio.NewPlayer(d).SetLoop(true).SetVolume(cvXmasMusicVolume)
			a.update(func() { x.music = pl; x.playing = false })
		}()
	}
	if x.music == nil || want == x.playing {
		return
	}
	x.playing = want
	if want {
		x.music.Play()
	} else {
		x.music.Pause()
	}
}

func (a *App) cvXmasToggleEffect() {
	x := a.cvXmas()
	x.effect = !x.effect
	cvLocalSet(cvXmasEffectKey, fmt.Sprint(x.effect))
}

func (a *App) cvXmasToggleMusic() {
	x := a.cvXmas()
	x.muted = !x.muted
	cvLocalSet(cvXmasMutedKey, fmt.Sprint(x.muted))
}

// ---- Snowfall ----

func cvNewFlake(f *cvFlake, w, h float32, randomY bool) {
	r := rand.Float32
	// More small flakes, fewer large ones.
	var radius float32
	if r() < 0.7 {
		radius = r()*2 + 1
	} else {
		radius = r()*3 + 2
	}
	y := -10 - r()*50
	if randomY {
		y = r() * h
	}
	*f = cvFlake{
		x:           r() * w,
		y:           y,
		radius:      radius,
		speed:       radius*0.4 + r()*0.5,
		wind:        r()*0.4 - 0.2,
		opacity:     r()*0.5 + 0.5,
		wobble:      r() * math.Pi * 2,
		wobbleSpeed: r()*0.03 + 0.01,
		drift:       r()*0.8 + 0.2,
	}
}

// The snowfall's frames a second: as many as its steps, and half of them
// behind another app.
const (
	cvSnowFPS           = 60
	cvSnowFPSBackground = 30
)

// cvSnowfall is Snowfall: a fixed, click-through canvas over the window
// (z-[200]) of falling flakes, stepped at 60 steps a second whatever the
// frame rate. Its flakes are in CSS pixels, as the canvas's. They move as
// they are painted (paintSnow), so a frame of snow paints the flakes alone:
// moved here, with After(0) for the next, each one built the whole window
// anew, 60 or 120 times a second for as long as it snowed.
func (a *App) cvSnowfall(c *ui.Context, p *theme.Palette) {
	x := a.cvXmas()
	if !a.cvIsSnowing() {
		x.nflakes, x.last = 0, time.Time{}
		return
	}
	w, h := c.Size()
	n := cvFlakesLight
	if p.Dark {
		n = cvFlakesDark
	}
	if x.nflakes != n || x.dark != p.Dark {
		x.nflakes, x.dark = n, p.Dark
		for i := 0; i < n; i++ {
			cvNewFlake(&x.flakes[i], w, h, true)
		}
	}
	x.fps = cvSnowFPS
	if !c.WindowFocused() {
		x.fps = cvSnowFPSBackground
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key("cv-snowfall")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().Draw(x.drawSnow)
	})
}

// advance steps the flakes to now, in a canvas of w by h.
func (x *cvChristmas) advance(now time.Time, w, h float32) {
	x.fw, x.fh = w, h
	steps := float32(1)
	if !x.last.IsZero() {
		steps = max(0, min(float32(now.Sub(x.last).Seconds())*60, 6))
	}
	x.last = now
	if steps > 0 {
		x.step(steps)
	}
}

func (x *cvChristmas) step(steps float32) {
	x.t += 0.016 * steps
	wind := float32(math.Sin(float64(x.t)*0.3)) * 0.3
	w, h := x.fw, x.fh
	for i := 0; i < x.nflakes; i++ {
		f := &x.flakes[i]
		f.y += f.speed * steps
		f.wobble += f.wobbleSpeed * steps
		f.x += (f.wind + wind + float32(math.Sin(float64(f.wobble)))*f.drift) * steps
		if f.y > h+10 {
			cvNewFlake(f, w, h, false)
		}
		if f.x > w+10 {
			f.x = -10
		}
		if f.x < -10 {
			f.x = w + 10
		}
	}
}

// paintSnow draws the flakes: radial gradients, white in the dark, and
// gray-blue under a soft shadow in the light.
func (x *cvChristmas) paintSnow(pt *ui.Painter, r ui.Rect) {
	x.advance(pt.Now(), r.W, r.H)
	pt.AnimationFrameRate(x.fps)
	for i := 0; i < x.nflakes; i++ {
		f := &x.flakes[i]
		cx, cy, rad := r.X+f.x, r.Y+f.y, f.radius
		box := ui.Rect{X: cx - rad, Y: cy - rad, W: rad * 2, H: rad * 2}
		if x.dark {
			x.stops[0] = ui.GradientStop{Color: ui.RGBA(255, 255, 255, f.opacity), At: 0}
			x.stops[1] = ui.GradientStop{Color: ui.RGBA(255, 255, 255, f.opacity*0.8), At: 0.5}
			x.stops[2] = ui.GradientStop{Color: ui.RGBA(255, 255, 255, 0), At: 1}
		} else {
			// shadowBlur radius×2 (σ = radius), offset 0.5 down.
			in := rad * 0.35
			pt.Shadow(ui.Rect{X: box.X + in, Y: box.Y + in, W: box.W - 2*in, H: box.H - 2*in}, rad*0.65, 0, 0.5, rad*2, 0, ui.RGBA(80, 110, 150, 0.6*f.opacity))
			x.stops[0] = ui.GradientStop{Color: ui.RGBA(210, 225, 245, f.opacity), At: 0}
			x.stops[1] = ui.GradientStop{Color: ui.RGBA(225, 238, 252, f.opacity*0.85), At: 0.4}
			x.stops[2] = ui.GradientStop{Color: ui.RGBA(240, 248, 255, 0), At: 1}
		}
		pt.FillRadialGradient(box, ui.RadialGradient{Stops: x.stops[:], Radius: rad}, rad)
	}
}

// ---- SnowAccumulation ----

// cvSnowVariant is SnowAccumulation's variant.
type cvSnowVariant uint8

const (
	cvSnowHanging       cvSnowVariant = iota // hangs from the top, as from a roof
	cvSnowPiling                             // piles up from the bottom
	cvSnowPilingRounded                      // piles on top, draping down rounded corners
)

type cvSnowKey struct {
	key     string
	variant cvSnowVariant
}

// cvSnowAccum is one SnowAccumulation canvas: its bumps, kept while its
// size is, and the paths built from them.
type cvSnowAccum struct {
	variant    cvSnowVariant
	radius     float32
	scale      float32
	sparkles   bool
	w, h       float32 // CSS px
	bumps      []float32
	lip        []float32 // piling-rounded: how far the snow's front hangs over the edge
	shade      ui.Path   // piling-rounded: its face below the lit top, in shadow
	shadeGrad  ui.LinearGradient
	shadeStop  [2]ui.GradientStop
	shadow     ui.Path
	body       ui.Path
	drapes     ui.Path
	dots       ui.Path
	shadowGrad ui.LinearGradient
	bodyGrad   ui.LinearGradient
	shadowStop [2]ui.GradientStop
	bodyStop   [4]ui.GradientStop
	dark       bool
	built      bool
	sparkAt    time.Time
	draw       func(*ui.Painter, ui.Rect)
	local      func()
	under      func()
	pt         *ui.Painter
}

// cvSnowAccumulation is SnowAccumulation: the caller places it in a box
// whose size the canvas takes (absolute inset-0, click-through, z 50), as
// PersistentSidebar's (piling-rounded, heightScale .55, no sparkles) and
// the composer's (piling-rounded, radius 12). It draws nothing unless it
// is snowing. key tells the window's several apart.
func (a *App) cvSnowAccumulation(c *ui.Context, p *theme.Palette, key string, variant cvSnowVariant, borderRadius, heightScale float32, sparkles bool) ui.Element {
	el := ui.Box(c.Key("cv-snow-" + key)).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough()
	if !a.cvIsSnowing() {
		return el
	}
	x := a.cvXmas()
	k := cvSnowKey{key, variant}
	s := x.accum[k]
	if s == nil {
		s = &cvSnowAccum{}
		s.draw, s.local, s.under = s.paint, s.paintLocal, s.paintUnder
		x.accum[k] = s
	}
	if s.variant != variant || s.radius != borderRadius || s.scale != heightScale || s.sparkles != sparkles || s.dark != p.Dark {
		s.variant, s.radius, s.scale, s.sparkles, s.dark = variant, borderRadius, heightScale, sparkles, p.Dark
		s.built = false
	}
	// "Redraw occasionally for sparkle animation": every 2s.
	if sparkles {
		now := c.Now()
		if s.sparkAt.IsZero() || now.Sub(s.sparkAt) >= 2*time.Second {
			s.sparkAt = now
			s.built = false
		}
		c.After(s.sparkAt.Add(2 * time.Second).Sub(now))
	}
	return el.Draw(s.draw)
}

func (s *cvSnowAccum) paint(pt *ui.Painter, r ui.Rect) {
	w, h := r.W, r.H
	if w <= 0 || h <= 0 {
		return
	}
	if w != s.w || h != s.h {
		s.w, s.h = w, h
		s.bumps = s.bumps[:0] // reset bumps on resize
		s.lip = s.lip[:0]
		s.built = false
	}
	if !s.built {
		s.build()
	}
	s.pt = pt
	pt.Transform(ui.Translation(r.X, r.Y), 0, 0, s.local)
	s.pt = nil
}

// paintLocal draws the snow at the canvas's origin.
func (s *cvSnowAccum) paintLocal() {
	pt := s.pt
	// The canvas's drop-shadow(0 1px 1px rgba(180,200,220,.25)): the
	// snow's outline, a pixel down, under it.
	pt.Transform(ui.Translation(0, 1), 0, 0, s.under)
	pt.FillPathGradient(&s.shadow, s.shadowGrad)
	pt.FillPathGradient(&s.body, s.bodyGrad)
	if s.variant == cvSnowPilingRounded {
		pt.FillPathGradient(&s.drapes, s.bodyGrad)
		pt.FillPathGradient(&s.shade, s.shadeGrad)
	}
	if s.sparkles {
		pt.FillPath(&s.dots, ui.RGBA(255, 255, 255, 0.9))
	}
}

func (s *cvSnowAccum) paintUnder() {
	s.pt.FillPath(&s.body, ui.RGBA(180, 200, 220, 0.25))
}

func cvRGBA(r, g, b uint8, a float32) ui.Color { return ui.RGBA(r, g, b, a) }

// build lays the snow's paths out in DIPs from the TSX's CSS pixels.
func (s *cvSnowAccum) build() {
	s.built = true
	width, height := s.w, s.h
	segments := int(math.Ceil(float64(width / 10)))
	if s.variant != cvSnowPilingRounded && len(s.bumps) != segments+1 {
		s.bumps = s.bumps[:0]
		for i := 0; i <= segments; i++ {
			fi := float64(i)
			n := math.Sin(fi*0.5)*2.5 + math.Sin(fi*1.2)*1.5 + math.Sin(fi*2.3)*0.8 + rand.Float64()*1.5
			s.bumps = append(s.bumps, float32(n))
		}
	}
	if s.dark {
		s.bodyStop = [4]ui.GradientStop{{Color: cvRGBA(255, 255, 255, 0.98), At: 0}, {Color: cvRGBA(250, 252, 255, 0.95), At: 0.3}, {Color: cvRGBA(240, 245, 250, 0.92), At: 0.7}, {Color: cvRGBA(230, 238, 245, 0.88), At: 1}}
	} else {
		s.bodyStop = [4]ui.GradientStop{{Color: cvRGBA(235, 245, 255, 0.98), At: 0}, {Color: cvRGBA(220, 235, 250, 0.95), At: 0.3}, {Color: cvRGBA(200, 220, 240, 0.92), At: 0.7}, {Color: cvRGBA(180, 205, 230, 0.88), At: 1}}
	}
	s.bodyGrad = ui.LinearGradient{Angle: 180, Stops: s.bodyStop[:]}
	s.shadowGrad = ui.LinearGradient{Angle: 180, Stops: s.shadowStop[:]}
	sh, bd, dr, dots := s.shadow.Reset(), s.body.Reset(), s.drapes.Reset(), s.dots.Reset()
	seg := width / float32(segments)
	rnd := rand.Float32
	switch s.variant {
	case cvSnowHanging:
		if s.dark {
			s.shadowStop = [2]ui.GradientStop{{Color: cvRGBA(220, 230, 245, 0.5), At: 0}, {Color: cvRGBA(200, 215, 235, 0.3), At: 1}}
		} else {
			s.shadowStop = [2]ui.GradientStop{{Color: cvRGBA(160, 180, 210, 0.7), At: 0}, {Color: cvRGBA(140, 165, 200, 0.5), At: 1}}
		}
		for layer, pth := range [2]*ui.Path{sh, bd} {
			base, k := float32(7), float32(1.15)
			if layer == 1 {
				base, k = 6, 1
			}
			pth.MoveTo(0, 0).LineTo(0, base)
			for i := 0; i <= segments; i++ {
				x, y := float32(i)*seg, base+s.bumps[i]*k
				if i == 0 {
					pth.LineTo(x, y)
				} else {
					pth.QuadTo((x - seg/2), (y + 1), x, y)
				}
			}
			pth.LineTo(width, 0).Close()
		}
		if s.sparkles {
			for i := 0; i < 12; i++ {
				cx := float32(i)*width/12 + rnd()*(width/12)
				dots.Circle(cx, (rnd()*5 + 2), (rnd()*1.2 + 0.4))
			}
		}
	case cvSnowPiling:
		base := height - 6
		if s.dark {
			s.shadowStop = [2]ui.GradientStop{{Color: cvRGBA(210, 225, 240, 0.4), At: 0}, {Color: cvRGBA(225, 238, 250, 0.5), At: 1}}
		} else {
			s.shadowStop = [2]ui.GradientStop{{Color: cvRGBA(150, 175, 200, 0.6), At: 0}, {Color: cvRGBA(170, 195, 220, 0.7), At: 1}}
		}
		for layer, pth := range [2]*ui.Path{sh, bd} {
			b, k := base-1, float32(1.15)
			if layer == 1 {
				b, k = base, 1
			}
			pth.MoveTo(0, height).LineTo(0, b)
			for i := 0; i <= segments; i++ {
				x, y := float32(i)*seg, b-s.bumps[i]*k
				if i == 0 {
					pth.LineTo(x, y)
				} else {
					pth.QuadTo((x - seg/2), (y - 1), x, y)
				}
			}
			pth.LineTo(width, height).Close()
		}
		if s.sparkles {
			for i := 0; i < 12; i++ {
				cx := float32(i)*width/12 + rnd()*(width/12)
				dots.Circle(cx, (height - rnd()*5 - 2), (rnd()*1.2 + 0.4))
			}
		}
	case cvSnowPilingRounded:
		// The canvas reaches 4px past the input on each side and 14px
		// above its top. The snow is a few soft drifts of different sizes
		// on a thin even layer, thinning out where it rolls over the
		// rounded corners, its front hanging a little over the edge in
		// places; white on top, a cool shade low down, and a faint
		// contact shadow on the input under it.
		// The drifts lie on the input's flat top, between its corners;
		// over each corner the snow carries on as a crescent of the
		// same 2px it starts with.
		br := min(s.radius, (width-8)/2)
		left, right, top := 4+br, width-4-br, float32(14)
		if s.dark {
			s.shadowStop = [2]ui.GradientStop{{Color: cvRGBA(0, 0, 0, 0.3), At: 0}, {Color: cvRGBA(0, 0, 0, 0.3), At: 1}}
			s.bodyStop = [4]ui.GradientStop{{Color: cvRGBA(250, 252, 255, 1), At: 0}, {Color: cvRGBA(246, 249, 253, 1), At: 0.5}, {Color: cvRGBA(240, 245, 251, 1), At: 0.85}, {Color: cvRGBA(236, 242, 250, 1), At: 1}}
			s.shadeStop = [2]ui.GradientStop{{Color: cvRGBA(196, 210, 232, 0), At: 0}, {Color: cvRGBA(178, 196, 226, 1), At: 1}}
		} else {
			s.shadowStop = [2]ui.GradientStop{{Color: cvRGBA(128, 150, 186, 0.2), At: 0}, {Color: cvRGBA(128, 150, 186, 0.2), At: 1}}
			s.bodyStop = [4]ui.GradientStop{{Color: cvRGBA(255, 255, 255, 1), At: 0}, {Color: cvRGBA(255, 255, 255, 1), At: 0.5}, {Color: cvRGBA(251, 252, 255, 1), At: 0.85}, {Color: cvRGBA(247, 250, 254, 1), At: 1}}
			s.shadeStop = [2]ui.GradientStop{{Color: cvRGBA(214, 225, 241, 0), At: 0}, {Color: cvRGBA(200, 214, 236, 1), At: 1}}
		}
		s.bodyGrad = ui.LinearGradient{Angle: 180, Stops: s.bodyStop[:]}
		s.shadeGrad = ui.LinearGradient{Angle: 180, Stops: s.shadeStop[:]}
		span := right - left
		n := max(int(math.Ceil(float64(span/2))), 2)
		if len(s.bumps) != n+1 || len(s.lip) != n+1 {
			s.bumps, s.lip = cvSnowDrifts(span, n)
		}
		at := func(i int) (x, yTop, yLip float32) {
			x = left + span*float32(i)/float32(n)
			return x, top - s.bumps[i]*s.scale, top + s.lip[i]*s.scale
		}
		for layer, pth := range [2]*ui.Path{sh, bd} {
			// The shade layer is the body grown a hair upward (its rim,
			// which keeps white snow visible on a light background) and
			// a little more downward (the contact shadow on the input).
			up, dy := float32(0), float32(0)
			if layer == 0 {
				up, dy = -0.5*s.scale, 0.7*s.scale
			}
			x0, y0, _ := at(0)
			pth.MoveTo(x0, top+dy).LineTo(x0, y0+up)
			for i := 1; i < n; i++ {
				x, y, _ := at(i)
				x1, y1, _ := at(i + 1)
				pth.QuadTo(x, y+up, (x+x1)/2, (y+y1)/2+up)
			}
			xn, yn, ln := at(n)
			pth.LineTo(xn, yn+up).LineTo(xn, top+dy).LineTo(xn, ln+dy)
			for i := n - 1; i > 0; i-- {
				x, _, l := at(i)
				x1, _, l1 := at(i - 1)
				pth.QuadTo(x, l+dy, (x+x1)/2, (l+l1)/2+dy)
			}
			_, _, l0 := at(0)
			pth.LineTo(x0, l0+dy).Close()
		}
		s.shadowGrad.Stops = nil
		s.shadowGrad.From, s.shadowGrad.To = s.shadowStop[0].Color, s.shadowStop[1].Color
		s.shadowGrad.Start, s.shadowGrad.End = 0, 1
		// The light comes from above: the top is lit, and from a little
		// below it the snow curves away into a cool shade down its front.
		// The shade's upper edge follows the top, a third of the way down.
		shade := s.shade.Reset()
		term := func(i int) (x, y float32) {
			x, yt, _ := at(i)
			return x, yt + (top-yt)*0.35
		}
		x0, y0 := term(0)
		shade.MoveTo(x0, y0)
		for i := 1; i < n; i++ {
			x, y := term(i)
			x1, y1 := term(i + 1)
			shade.QuadTo(x, y, (x+x1)/2, (y+y1)/2)
		}
		xn, yn := term(n)
		_, _, ln := at(n)
		shade.LineTo(xn, yn).LineTo(xn, ln)
		for i := n - 1; i > 0; i-- {
			x, _, l := at(i)
			x1, _, l1 := at(i - 1)
			shade.QuadTo(x, l, (x+x1)/2, (l+l1)/2)
		}
		_, _, l0 := at(0)
		shade.LineTo(x0, l0).Close()
		// Over each rounded corner the snow rolls down the curve as a
		// crescent: 2px thick at the top, thinning to nothing at the side.
		// Its outer edge is a circle 1px bigger than the corner's, its
		// centre 1px up and 1px in (at full size).
		t := s.scale
		cvArc(cvArc(dr.MoveTo(left+t, top-2*t), left+t, top+br-t, br+t, 1.5*math.Pi, math.Pi),
			left, top+br, br, math.Pi, 1.5*math.Pi).Close()
		cvArc(cvArc(dr.MoveTo(right-t, top-2*t), right-t, top+br-t, br+t, -0.5*math.Pi, 0),
			right, top+br, br, 0, -0.5*math.Pi).Close()
		if s.sparkles {
			// A few glints, white points in the shaded front where they
			// show.
			for i := 0; i < 10; i++ {
				j := min(int(rnd()*float32(n+1)), n)
				x, y, l := at(j)
				d := top - y
				if d < 3*s.scale {
					continue
				}
				dots.Circle(x, y+d*0.55+(l-y-d*0.55)*rnd()*0.6, (rnd()*0.25+0.3)*s.scale)
			}
		}
	}
	if s.variant == cvSnowHanging {
		// createLinearGradient(0, 0, 0, 16).
		if height > 0 {
			s.shadowGrad.Stops = nil
			s.shadowGrad.From, s.shadowGrad.To = s.shadowStop[0].Color, s.shadowStop[1].Color
			s.shadowGrad.Start, s.shadowGrad.End = 0, min(16/height, 1)
		}
	}
}

// cvSnowDrifts lays out piling-rounded snow over span px in n steps, in
// px at scale 1: the height of its top and how far its front hangs over
// the edge at each step. A thin layer carries three or more drifts of
// different sizes and soft lumps of uneven size and spacing, the way
// fallen snow settles: never a smooth tube, never sharp. It thins to 2px
// at both ends, where it rolls on over the corners.
func cvSnowDrifts(span float32, n int) (top, lip []float32) {
	rnd := rand.Float64
	top, lip = make([]float32, n+1), make([]float32, n+1)
	type bump struct{ c, w, h float64 }
	drifts := make([]bump, 3+int(span/110))
	for i := range drifts {
		drifts[i] = bump{rnd() * float64(span), 28 + rnd()*72, 1.5 + rnd()*4.5}
	}
	// Lumps: narrow, of uneven size and spacing, some in clusters.
	var lumps []bump
	for x := rnd() * 12; x < float64(span); x += 5 + rnd()*rnd()*30 {
		lumps = append(lumps, bump{x, 2.5 + rnd()*4, 0.3 + rnd()*0.9})
	}
	drips := make([]bump, 2+int(span/150))
	for i := range drips {
		drips[i] = bump{rnd() * float64(span), 6 + rnd()*10, 0.5 + rnd()*0.7}
	}
	// Value noise: random heights on a lattice, eased in between.
	lattice := func(step float64) func(x float64) float64 {
		v := make([]float64, int(float64(span)/step)+3)
		for i := range v {
			v[i] = rnd()*2 - 1
		}
		return func(x float64) float64 {
			f := x / step
			i := int(f)
			t := f - float64(i)
			t = t * t * (3 - 2*t)
			return v[i]*(1-t) + v[i+1]*t
		}
	}
	coarse, front := lattice(16), lattice(8)
	smooth := func(x float64) float64 {
		t := math.Min(math.Min(x, float64(span)-x)/56, 1)
		return t * t * (3 - 2*t)
	}
	for i := 0; i <= n; i++ {
		x := float64(span) * float64(i) / float64(n)
		h := 2.6 + 0.6*coarse(x)
		for _, d := range drifts {
			u := (x - d.c) / d.w
			h += d.h * math.Exp(-u*u)
		}
		for _, d := range lumps {
			if u := (x - d.c) / d.w; u > -3 && u < 3 {
				h += d.h * math.Exp(-u*u)
			}
		}
		// The front just covers the edge; only where the snow lies thick
		// does it bulge a little over it, never more than ~1px, or it
		// reads as sliding off.
		l := 0.0
		for _, d := range drips {
			u := (x - d.c) / d.w
			l += d.h * math.Exp(-u*u)
		}
		t := smooth(x)
		// Soft ceiling: past 7px a drift eases toward 10px instead of
		// being sheared flat by a hard cap.
		v := 2 + (math.Max(h, 1.2)-2)*t
		if v > 7 {
			v = 7 + 3*(1-math.Exp(-(v-7)/3))
		}
		top[i] = float32(v)
		thick := math.Min(math.Max((float64(top[i])-3)/4, 0), 1)
		lip[i] = float32((0.3 + 0.1*front(x) + l*thick) * t)
	}
	return top, lip
}

// cvArc adds an arc of radius r about (cx, cy) from angle a0 to a1 (canvas
// angles: clockwise from +x), as line segments, to pth.
func cvArc(pth *ui.Path, cx, cy, r float32, a0, a1 float64) *ui.Path {
	const n = 12
	for i := 1; i <= n; i++ {
		a := a0 + (a1-a0)*float64(i)/n
		pth.LineTo(cx+r*float32(math.Cos(a)), cy+r*float32(math.Sin(a)))
	}
	return pth
}

// ---- ChristmasControl ----

var (
	cvXmasStocking   = ui.LazySVG(cvStockingSVG)
	cvXmasStockingSh = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="37" height="56" viewBox="0 0 37 56"><g fill="#000"><path d="` + cvStockingPath + `"/><rect x="1" y="5" width="25" height="12" rx="5" ry="5"/></g></svg>`)
	cvXmasSnowIcon   = lucideStroke(`<path d="M12 2v20M2 12h20M6 6l12 12M18 6L6 18" stroke-linecap="round"/>`, "2.5")
	cvXmasSoundIcon  = lucideStroke(`<path d="M11 5L6 9H2v6h4l5 4V5z" stroke-linecap="round" stroke-linejoin="round"/><path d="M15.54 8.46a5 5 0 0 1 0 7.07" stroke-linecap="round"/>`, "2.5")
	cvXmasMutedIcon  = lucideStroke(`<path d="M11 5L6 9H2v6h4l5 4V5z" stroke-linecap="round" stroke-linejoin="round"/><line x1="22" y1="9" x2="16" y2="15" stroke-linecap="round"/><line x1="16" y1="9" x2="22" y2="15" stroke-linecap="round"/>`, "2.5")
)

// cvStockingPath is the stocking hanging upright: the leg, the heel at
// the back, the foot and its toe out to the right (viewBox 37×56).
const cvStockingPath = "M4 12 L23 12 L23 33 Q23 37 27 38 L30 38.8 Q36 40.5 35.5 46.5 Q35 53 28 53 L13 53 Q4 53 4 44 Z"

// cvKnit lays the 6×8 knit-stitch pattern out over x0..x1, y0..y1 in
// tiles from the origin, as patternUnits="userSpaceOnUse" does (MyGo's
// SVG has no patterns).
func cvKnit(b *strings.Builder, x0, y0, x1, y1 float64, dark, light string) {
	stitch := func(ox, oy float64, d string, color, w string) {
		fmt.Fprintf(b, `<path transform="translate(%g %g)" d="%s" stroke="%s" stroke-width="%s" fill="none" stroke-linecap="round"/>`, ox, oy, d, color, w)
	}
	for ty := math.Floor(y0/8) * 8; ty < y1; ty += 8 {
		for tx := math.Floor(x0/6) * 6; tx < x1; tx += 6 {
			stitch(tx, ty, "M0.5 2 Q1.5 0.5 3 2 Q4.5 0.5 5.5 2", dark, "1.8")
			stitch(tx, ty, "M0.5 2 Q1.5 3.5 3 2 Q4.5 3.5 5.5 2", light, "0.8")
			stitch(tx, ty, "M-2.5 6 Q-1.5 4.5 0 6 Q1.5 4.5 2.5 6", dark, "1.8")
			stitch(tx, ty, "M-2.5 6 Q-1.5 7.5 0 6 Q1.5 7.5 2.5 6", light, "0.8")
			stitch(tx, ty, "M3.5 6 Q4.5 4.5 6 6 Q7.5 4.5 8.5 6", dark, "1.8")
			stitch(tx, ty, "M3.5 6 Q4.5 7.5 6 6 Q7.5 7.5 8.5 6", light, "0.8")
		}
	}
}

// cvStockingSVG is ChristmasControl's stocking: red wool, knitted, with
// cream stripes, heel and toe, a fluffy cuff with a sprig of holly, and
// the loop it hangs from.
func cvStockingSVG() string {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="37" height="56" viewBox="0 0 37 56"><defs>`)
	b.WriteString(`<linearGradient id="xw" x1="0%" y1="0%" x2="100%" y2="0%"><stop offset="0%" stop-color="#d9463d"/><stop offset="55%" stop-color="#c7362f"/><stop offset="100%" stop-color="#a82822"/></linearGradient>`)
	b.WriteString(`<linearGradient id="xs" x1="0%" y1="0%" x2="100%" y2="0%"><stop offset="0%" stop-color="#ffffff" stop-opacity="0.1"/><stop offset="50%" stop-color="#ffffff" stop-opacity="0"/><stop offset="100%" stop-color="#000000" stop-opacity="0.14"/></linearGradient>`)
	b.WriteString(`<linearGradient id="xc" x1="0%" y1="0%" x2="0%" y2="100%"><stop offset="0%" stop-color="#ffffff"/><stop offset="70%" stop-color="#f6f2ea"/><stop offset="100%" stop-color="#e6dfd2"/></linearGradient>`)
	b.WriteString(`<clipPath id="xb"><path d="` + cvStockingPath + `"/></clipPath>`)
	b.WriteString(`</defs>`)
	// The loop it hangs by, behind the cuff.
	b.WriteString(`<path d="M6 8 Q6 1.2 10 1.2 Q14 1.2 14 8" fill="none" stroke="#d8cfbf" stroke-width="1.6" stroke-linecap="round"/>`)
	// The wool, knitted, with cream stripes, heel and toe.
	b.WriteString(`<path d="` + cvStockingPath + `" fill="url(#xw)"/>`)
	b.WriteString(`<g clip-path="url(#xb)">`)
	b.WriteString(`<rect x="0" y="21" width="37" height="3" fill="#f3ece0"/><rect x="0" y="27.5" width="37" height="3" fill="#f3ece0"/>`)
	b.WriteString(`<ellipse cx="6" cy="50" rx="8" ry="6.5" fill="#f3ece0"/><ellipse cx="35" cy="46" rx="6.5" ry="8" fill="#f3ece0"/>`)
	cvKnit(&b, 0, 12, 37, 54, "rgba(110,20,16,0.28)", "rgba(255,225,215,0.22)")
	b.WriteString(`<rect x="0" y="12" width="37" height="44" fill="url(#xs)"/>`)
	b.WriteString(`<ellipse cx="20" cy="54" rx="18" ry="3" fill="rgba(0,0,0,0.08)"/>`)
	b.WriteString(`</g>`)
	b.WriteString(`<path d="` + cvStockingPath + `" fill="none" stroke="rgba(90,12,10,0.3)" stroke-width="0.6"/>`)
	// The cuff: soft white fur, scalloped top and bottom.
	b.WriteString(`<g fill="url(#xc)"><rect x="1" y="6" width="25" height="10" rx="4" ry="4"/>`)
	for _, x := range []float64{3, 7, 11, 15, 19, 23.5} {
		fmt.Fprintf(&b, `<circle cx="%g" cy="15.4" r="2.4"/>`, x)
	}
	for _, x := range []float64{3.5, 8, 12.5, 17, 21.5, 24} {
		fmt.Fprintf(&b, `<circle cx="%g" cy="6.6" r="1.9"/>`, x)
	}
	b.WriteString(`</g>`)
	b.WriteString(`<path d="M1.5 15.5 Q13.5 19.5 25.8 15.5" fill="none" stroke="rgba(120,100,80,0.18)" stroke-width="0.6"/>`)
	b.WriteString(`<circle cx="5" cy="10" r="0.5" fill="rgba(0,0,0,0.05)"/><circle cx="9.5" cy="12.5" r="0.45" fill="rgba(0,0,0,0.05)"/><circle cx="14" cy="9.5" r="0.5" fill="rgba(0,0,0,0.04)"/><circle cx="8" cy="8.6" r="0.4" fill="rgba(0,0,0,0.04)"/>`)
	// Holly: two leaves and three berries.
	b.WriteString(`<ellipse cx="18.6" cy="9.6" rx="2.9" ry="1.45" fill="#1f7a3a" transform="rotate(-28 18.6 9.6)"/><ellipse cx="22.6" cy="9.8" rx="2.9" ry="1.45" fill="#2b9149" transform="rotate(24 22.6 9.8)"/>`)
	b.WriteString(`<path d="M16.4 10.8 L20.6 8.6 M20.6 8.8 L24.8 10.8" stroke="rgba(10,60,25,0.45)" stroke-width="0.35" fill="none"/>`)
	for _, c := range [][2]float64{{19.6, 11.4}, {21.7, 11.7}, {20.6, 13.1}} {
		fmt.Fprintf(&b, `<circle cx="%g" cy="%g" r="1.15" fill="#d62a2a"/><circle cx="%g" cy="%g" r="0.35" fill="rgba(255,255,255,0.7)"/>`, c[0], c[1], c[0]-0.35, c[1]-0.4)
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// cvChristmasSplit splits an assistant text part at the marker, as
// renderTextWithChristmasControl does: a ChristmasControl goes between
// each two pieces. Text without the marker is one piece.
func cvChristmasSplit(text string) []string {
	if !cvXmasMarked(text) {
		return []string{text}
	}
	return cvXmasMarkerRe.Split(text, -1)
}

// cvXmasMarkerRe is the marker the server's prompt asks for (server-go's
// internal/xmas): an HTML tag, which clients that know no marker drop, and
// the "<--Christmas-->" that servers before 0.4.3014 ask for.
var cvXmasMarkerRe = lazyre.New(`(?i)<span\s+christmas\s*/?>(?:\s*</span>)?|<!?--\s*christmas\s*-->`)

func cvXmasMarked(text string) bool {
	return strings.Contains(text, "hristmas") && cvXmasMarkerRe.MatchString(text)
}

// cvXmasPartial: all there is so far is the start of a marker, which opens
// the reply; it never shows as letters on its way in.
func cvXmasPartial(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	return t != "" && (strings.HasPrefix("<span christmas>", t) || strings.HasPrefix("<--christmas-->", t))
}

// cvXmasPlain is an assistant's text without the marker, to copy or quote.
func cvXmasPlain(text string) string {
	if !cvXmasMarked(text) {
		return text
	}
	return strings.TrimLeft(cvXmasMarkerRe.ReplaceAllString(text, ""), "\r\n")
}

type (
	cvXmasFxKey  struct{}
	cvXmasMusKey struct{}
)

// cvChristmasControl is ChristmasControl, shown 150ms after it first is
// (DelayedChristmasControl, which lets the streaming markdown settle): a
// knitted stocking hanging upright, its cuff flush with the text above,
// then "Merry Christmas" and the snow and music toggles beside it. key
// names the marker: the message id and the piece's index.
func (a *App) cvChristmasControl(c *ui.Context, key string) {
	x := a.cvXmas()
	now := c.Now()
	seen, ok := x.controlSeen[key]
	if !ok {
		seen = now
		x.controlSeen[key] = now
	}
	if at := seen.Add(150 * time.Millisecond); now.Before(at) {
		c.After(at.Sub(now))
		return
	}
	p := a.palette(c)
	const w, h = 37 * 48 / 56.0, 48 // the art's 37×56, 48 tall
	ui.Row(c.Key("cv-xmas-" + key)).AlignItems(ui.Center).MarginY(6.5).Gap(8).Children(func() {
		ui.Box(c).Width(w).Height(h).Children(func() {
			ui.Image(c, cvXmasStockingSh).Absolute().Left(1).Top(2).Width(w).Height(h).Opacity(0.18).Blur(2).PassThrough()
			ui.Image(c, cvXmasStocking).Absolute().Left(0).Top(0).Width(w).Height(h)
		})
		ui.Text(c, "Merry Christmas").FontSize(13).FontWeight(500).TextColor(p.Foreground).MarginStart(2)
		ui.Row(c).AlignItems(ui.Center).Gap(2).Children(func() {
			fxTitle := "Enable snow effect"
			if x.effect {
				fxTitle = "Disable snow effect"
			}
			if cvXmasToggle(c, "fx", cvXmasSnowIcon, fxTitle, x.effect, cvXmasFxKey{}, p.MutedForeground) {
				a.cvXmasToggleEffect()
			}
			icon, title := cvXmasSoundIcon, "Mute Christmas music"
			if x.muted {
				icon, title = cvXmasMutedIcon, "Play Christmas music"
			}
			if cvXmasToggle(c, "music", icon, title, !x.muted, cvXmasMusKey{}, p.MutedForeground) {
				a.cvXmasToggleMusic()
			}
		})
	})
}

// cvXmasToggle is one of the stocking's small icon buttons, in the
// muted text colour: full when on, faint when off, the hover a soft
// background.
func cvXmasToggle(c *ui.Context, key string, icon *ui.SVG, title string, on bool, fadeKey any, fg ui.Color) bool {
	b := ui.ButtonBase(c.Key("cv-xmas-" + key)).Padding(5).Radius(6).Label(title).Tooltip(title)
	al := float32(1)
	if !on {
		al = 0.45
	}
	bg := float32(0)
	if b.Hovered() {
		bg = 0.08
	}
	bg = fadeValue(b, fadeKey, bg, hoverDuration)
	clicked := b.Clicked()
	b.Background(fg.Alpha(bg)).Children(func() {
		ui.Icon(c, icon).Size(14, 14).TextColor(fg.Alpha(al))
	})
	return clicked
}

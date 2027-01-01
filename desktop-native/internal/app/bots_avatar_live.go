package app

import (
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Live bot avatars, after Bloub (github.com/meowsora/bloub, MIT): the face
// is a blob that morphs with what the bot is doing. Its outline is a radial
// profile, botProfileN radii at equal angles around a centre, so any two
// poses morph by easing each radius from one to the other; it is drawn as a
// closed Catmull-Rom curve through the points. At rest the shape's own path
// draws, so an idle face is exactly the `f:<shape>:<expr>` one.
//
//   - idle: the face; its eyes follow the pointer and blink now and then.
//   - thinking: the body draws in to a dot between two more, pulsing in turn.
//   - notify: a blue badge pops at the top right, cut out of the body, and
//     the eyes look up at it.
//   - error: the body becomes an exclamation mark that shakes, then stays.
//   - sleep: the body shrinks to a small dot bobbing slowly.
//
// Everything is in the 32×32 space the shapes are drawn in.

type botMood uint8

const (
	botMoodIdle botMood = iota
	botMoodThinking
	botMoodNotify
	botMoodError
	botMoodSleep
)

const (
	botProfileN = 72
	// How far a rimmed body's dots lean toward the rim's ink.
	botRimInk = 0.4
	// botBlobR is the resting body's radius, the unit of Bloub's poses.
	botBlobR = 12.4
	// botMorphSec is how long a change of mood morphs (Bloub: 0.45s).
	botMorphSec = 0.45
)

var (
	botBadgeColor = ui.Hex("#2496e8")
	// Bloub's three dots, in body radii.
	botDotX = [3]float32{-0.557, -0.013, 0.532}
)

const (
	botDotR       = 0.2 * botBlobR
	botBadgeR     = 0.2 * botBlobR
	botBadgeGap   = 1.1
	botBadgeAngle = -42 * math.Pi / 180
	// The exclamation mark is drawn a little larger than Bloub's so that it
	// reads at the sidebar's 18 DIPs.
	botMarkScale = 14.0
	botSleepR    = 0.21 * botBlobR
)

// botBlob is a dot drawn beside the body: a thinking dot, the badge, the
// exclamation mark's point. a is its opacity, 0 when absent.
type botBlob struct{ x, y, r, a float32 }

type botPose struct {
	r      [botProfileN]float32 // radii around (16+cx, 16+cy)
	cx, cy float32
	alpha  float32 // the body's opacity
	danger float32 // how far the body's colour goes to the destructive one
	eyes   float32 // the eyes' opacity
	gx, gy float32 // where the eyes look, as an offset
	dots   [2]botBlob
	badge  botBlob
	mark   botBlob
}

// ---- profiles ----

type botPt struct{ x, y float32 }

var (
	botProfilesOnce sync.Once
	botShapeProfile [12][botProfileN]float32
	botShapeOutline [12][]botPathCmd
	botMarkProfile  [botProfileN]float32
)

type botPathCmd struct {
	op  byte // 'M', 'L', 'C', 'Z'
	pts [3]botPt
}

func botProfileAngle(k int) float64 { return float64(k) * 2 * math.Pi / botProfileN }

func ensureBotProfiles() {
	botProfilesOnce.Do(func() {
		for si, sh := range botAvatarShapes {
			cmds := parseBotPath(sh.pathD)
			botShapeOutline[si] = cmds
			botShapeProfile[si] = botRayProfile(flattenBotPath(cmds), botPt{16, 16})
		}
		// The bar: the hull of two circles, around the bar's own centre.
		s := float32(botMarkScale)
		cy := -0.1875 * s
		var pts []botPt
		for _, c := range [2][3]float32{{0, -0.505 * s, 0.132 * s}, {0, 0.13 * s, 0.075 * s}} {
			for i := range 48 {
				a := float64(i) * 2 * math.Pi / 48
				pts = append(pts, botPt{c[0] + c[2]*float32(math.Cos(a)), c[1] - cy + c[2]*float32(math.Sin(a))})
			}
		}
		botMarkProfile = botRayProfile(convexHull(pts), botPt{})
	})
}

// parseBotPath reads the absolute M/L/C/Z paths the shapes are written in.
func parseBotPath(d string) []botPathCmd {
	var cmds []botPathCmd
	var nums []float32
	var op byte
	flush := func() {
		switch op {
		case 'M', 'L':
			for i := 0; i+1 < len(nums); i += 2 {
				o := op
				if o == 'M' && i > 0 {
					o = 'L'
				}
				cmds = append(cmds, botPathCmd{op: o, pts: [3]botPt{{nums[i], nums[i+1]}}})
			}
		case 'C':
			for i := 0; i+5 < len(nums); i += 6 {
				cmds = append(cmds, botPathCmd{op: 'C', pts: [3]botPt{{nums[i], nums[i+1]}, {nums[i+2], nums[i+3]}, {nums[i+4], nums[i+5]}}})
			}
		case 'Z':
			cmds = append(cmds, botPathCmd{op: 'Z'})
		}
		nums = nums[:0]
	}
	for i := 0; i < len(d); {
		ch := d[i]
		switch {
		case ch == 'M' || ch == 'L' || ch == 'C' || ch == 'Z':
			flush()
			op = ch
			i++
		case ch == '-' || ch == '.' || (ch >= '0' && ch <= '9'):
			j := i + 1
			for j < len(d) && (d[j] == '.' || (d[j] >= '0' && d[j] <= '9')) {
				j++
			}
			if v, err := strconv.ParseFloat(d[i:j], 32); err == nil {
				nums = append(nums, float32(v))
			}
			i = j
		default:
			i++
		}
	}
	flush()
	return cmds
}

func flattenBotPath(cmds []botPathCmd) []botPt {
	var pts []botPt
	var cur botPt
	for _, c := range cmds {
		switch c.op {
		case 'M', 'L':
			cur = c.pts[0]
			pts = append(pts, cur)
		case 'C':
			p0, p1, p2, p3 := cur, c.pts[0], c.pts[1], c.pts[2]
			for i := 1; i <= 24; i++ {
				t := float32(i) / 24
				u := 1 - t
				pts = append(pts, botPt{
					u*u*u*p0.x + 3*u*u*t*p1.x + 3*u*t*t*p2.x + t*t*t*p3.x,
					u*u*u*p0.y + 3*u*u*t*p1.y + 3*u*t*t*p2.y + t*t*t*p3.y,
				})
			}
			cur = p3
		}
	}
	return pts
}

// botRayProfile casts botProfileN rays from c and keeps how far each meets
// the closed polygon at its farthest.
func botRayProfile(poly []botPt, c botPt) [botProfileN]float32 {
	var out [botProfileN]float32
	n := len(poly)
	for k := range botProfileN {
		a := botProfileAngle(k)
		dx, dy := float32(math.Cos(a)), float32(math.Sin(a))
		best := float32(0)
		for i := range n {
			p, q := poly[i], poly[(i+1)%n]
			ex, ey := q.x-p.x, q.y-p.y
			den := dx*ey - dy*ex
			if den == 0 {
				continue
			}
			wx, wy := p.x-c.x, p.y-c.y
			t := (wx*ey - wy*ex) / den
			s := (wx*dy - wy*dx) / den
			if t > best && s >= -1e-4 && s <= 1+1e-4 {
				best = t
			}
		}
		out[k] = best
	}
	return out
}

func convexHull(pts []botPt) []botPt {
	p := append([]botPt(nil), pts...)
	// Insertion sort: a few dozen points, once.
	for i := 1; i < len(p); i++ {
		for j := i; j > 0 && (p[j].x < p[j-1].x || p[j].x == p[j-1].x && p[j].y < p[j-1].y); j-- {
			p[j], p[j-1] = p[j-1], p[j]
		}
	}
	cross := func(o, a, b botPt) float32 { return (a.x-o.x)*(b.y-o.y) - (a.y-o.y)*(b.x-o.x) }
	var h []botPt
	for _, pt := range p {
		for len(h) >= 2 && cross(h[len(h)-2], h[len(h)-1], pt) <= 0 {
			h = h[:len(h)-1]
		}
		h = append(h, pt)
	}
	lo := len(h) + 1
	for i := len(p) - 2; i >= 0; i-- {
		for len(h) >= lo && cross(h[len(h)-2], h[len(h)-1], p[i]) <= 0 {
			h = h[:len(h)-1]
		}
		h = append(h, p[i])
	}
	return h[:len(h)-1]
}

// profileAt reads a profile's radius at angle a, between its samples.
func profileAt(r *[botProfileN]float32, a float64) float32 {
	f := a / (2 * math.Pi) * botProfileN
	f -= math.Floor(f/botProfileN) * botProfileN
	i := int(f)
	t := float32(f - float64(i))
	return r[i%botProfileN]*(1-t) + r[(i+1)%botProfileN]*t
}

// ---- poses ----

func easeOutQuint(t float32) float32 { u := 1 - t; return 1 - u*u*u*u*u }
func easeOutCubic(t float32) float32 { u := 1 - t; return 1 - u*u*u }

// botDotPulse is Bloub's: each dot swells for half of a 1.5s cycle, 0.5s
// after the one before it.
func botDotPulse(t float32, i int) float32 {
	p := (t - float32(i)*0.5) / 1.5
	if p < 0 {
		return 0
	}
	p -= float32(math.Floor(float64(p)))
	if p >= 0.5 {
		return 0
	}
	return 0.5 - 0.5*float32(math.Cos(float64(p)*4*math.Pi))
}

// botPopCurve swells the badge past its size and back as it appears.
func botPopCurve(t float32) float32 {
	p := clamp01(t / 0.45)
	return 1 + 0.14*float32(math.Sin(float64(p)*math.Pi))*(1-0.35*p)
}

func circlePose(r float32) (out [botProfileN]float32) {
	for k := range out {
		out[k] = r
	}
	return out
}

// botMoodPose is the pose of mood t seconds after it began; still freezes
// what moves (reduced motion).
func botMoodPose(mood botMood, shape int, t float32, still bool) botPose {
	ensureBotProfiles()
	if shape < 0 || shape >= len(botShapeProfile) {
		shape = 0
	}
	if still {
		t = 10
	}
	ps := botPose{alpha: 1}
	switch mood {
	case botMoodThinking:
		k := [3]float32{}
		if !still {
			for i := range k {
				k[i] = botDotPulse(t, i)
			}
		}
		ps.r = circlePose(botDotR * (1 + 0.25*k[1]))
		ps.cx = botDotX[1] * botBlobR
		ps.alpha = 0.55 + 0.45*k[1]
		if still {
			ps.alpha = 1
		}
		grow := easeOutCubic(clamp01(t / 0.3))
		for j, i := range [2]int{0, 2} {
			a := 0.55 + 0.45*k[i]
			if still {
				a = 1
			}
			ps.dots[j] = botBlob{16 + botDotX[i]*botBlobR, 16, botDotR * (1 + 0.25*k[i]) * (0.3 + 0.7*grow), a}
		}
	case botMoodNotify:
		ps.r = botShapeProfile[shape]
		d := profileAt(&ps.r, botBadgeAngle) * 0.93
		bx := 16 + d*float32(math.Cos(botBadgeAngle))
		by := 16 + d*float32(math.Sin(botBadgeAngle))
		cutBotNotch(&ps.r, bx-16, by-16, botBadgeR+botBadgeGap)
		ps.badge = botBlob{bx, by, botBadgeR * botPopCurve(t), 1}
		ps.eyes, ps.gx, ps.gy = 1, 0.9, -0.8
	case botMoodError:
		ps.r = botMarkProfile
		ps.cy = -0.1875 * botMarkScale
		ps.danger = 1
		ps.mark = botBlob{16 - 0.012*botMarkScale, 16 + 0.526*botMarkScale, 0.113 * botMarkScale, 1}
		if t < 0.6 {
			// A short shake as it fails, then it stays.
			dx := float32(math.Sin(float64(t)*2*math.Pi*6)) * 1.4 * (1 - t/0.6)
			ps.cx += dx
			ps.mark.x += dx
		}
	case botMoodSleep:
		ps.r = circlePose(botSleepR)
		ps.alpha = 0.8
		if !still {
			// A few slow breaths as it falls asleep, then it lies still,
			// back where the bob began: a bot switched off stays off for
			// days, and a bob without end kept the window drawing 30 frames
			// a second for it all that while (Discord: ACAne0320).
			t = min(t, botSleepBob)
			ps.cy = 0.06*botBlobR + float32(math.Sin(float64(t)*2*math.Pi/1.8))*0.14*botBlobR
		}
	default:
		ps.r = botShapeProfile[shape]
		ps.eyes = 1
	}
	return ps
}

// cutBotNotch pulls the profile in where its rays enter the circle at
// (bx, by) from the centre, radius r: the badge's gap.
func cutBotNotch(prof *[botProfileN]float32, bx, by, r float32) {
	for k := range prof {
		a := botProfileAngle(k)
		dx, dy := float32(math.Cos(a)), float32(math.Sin(a))
		b := dx*bx + dy*by
		c := bx*bx + by*by - r*r
		disc := b*b - c
		if disc <= 0 {
			continue
		}
		if t := b - float32(math.Sqrt(float64(disc))); t > 0 && t < prof[k] {
			prof[k] = max(t, 0.5)
		}
	}
}

func lerpBlob(a, b botBlob, e float32) botBlob {
	switch {
	case a.a == 0 && b.a == 0:
		return botBlob{}
	case a.a == 0:
		return botBlob{b.x, b.y, b.r * e, b.a * e}
	case b.a == 0:
		return botBlob{a.x, a.y, a.r * (1 - e), a.a * (1 - e)}
	}
	l := func(x, y float32) float32 { return x + (y-x)*e }
	return botBlob{l(a.x, b.x), l(a.y, b.y), l(a.r, b.r), l(a.a, b.a)}
}

func lerpPose(a, b botPose, e float32) botPose {
	l := func(x, y float32) float32 { return x + (y-x)*e }
	var o botPose
	for k := range o.r {
		o.r[k] = l(a.r[k], b.r[k])
	}
	o.cx, o.cy = l(a.cx, b.cx), l(a.cy, b.cy)
	o.alpha, o.danger, o.eyes = l(a.alpha, b.alpha), l(a.danger, b.danger), l(a.eyes, b.eyes)
	o.gx, o.gy = l(a.gx, b.gx), l(a.gy, b.gy)
	for i := range o.dots {
		o.dots[i] = lerpBlob(a.dots[i], b.dots[i], e)
	}
	o.badge = lerpBlob(a.badge, b.badge, e)
	o.mark = lerpBlob(a.mark, b.mark, e)
	return o
}

// ---- per-avatar state ----

type botAvatarAnim struct {
	mood     botMood
	shape    int
	since    time.Time
	from     botPose
	morphing bool
	// The eyes' gaze, eased toward the pointer.
	gx, gy float32
	gazeAt time.Time
	seen   time.Time
}

// pose is the avatar's pose at now: the mood's, morphing from the pose it
// had when the mood changed.
func (an *botAvatarAnim) pose(now time.Time, still bool) (botPose, bool) {
	t := float32(now.Sub(an.since).Seconds())
	target := botMoodPose(an.mood, an.shape, t, still)
	if !an.morphing || still {
		return target, false
	}
	if t >= botMorphSec {
		an.morphing = false
		return target, false
	}
	return lerpPose(an.from, target, easeOutQuint(clamp01(t/botMorphSec))), true
}

var (
	botAnimMu sync.Mutex
	botAnims  = map[string]*botAvatarAnim{}
)

// botAvatarAnimFor returns the state of the avatar drawn under key, its
// mood set at now: a change starts a morph from where it was.
func botAvatarAnimFor(key string, mood botMood, shape int, now time.Time, still bool) *botAvatarAnim {
	botAnimMu.Lock()
	defer botAnimMu.Unlock()
	an := botAnims[key]
	if an == nil {
		if len(botAnims) > 512 {
			for k, o := range botAnims {
				if now.Sub(o.seen) > time.Minute {
					delete(botAnims, k)
				}
			}
		}
		an = &botAvatarAnim{mood: mood, shape: shape, since: now}
		botAnims[key] = an
	}
	an.seen = now
	if an.mood != mood || an.shape != shape {
		from, _ := an.pose(now, still)
		an.from, an.morphing = from, true
		an.mood, an.shape, an.since = mood, shape, now
	}
	return an
}

// ---- drawing ----

func (b botBlob) fill(pt *ui.Painter, ox, oy, s float32, col ui.Color) {
	if b.a <= 0.01 || b.r <= 0.05 {
		return
	}
	pt.FillCircle(ox+b.x*s, oy+b.y*s, b.r*s, col.Alpha(b.a))
}

// profilePath is the closed Catmull-Rom curve (tension 1/6) through the
// pose's profile, mapped into the box.
func profilePath(path *ui.Path, ps *botPose, ox, oy, s float32) {
	var p [botProfileN]botPt
	for k := range p {
		a := botProfileAngle(k)
		p[k] = botPt{ox + (16+ps.cx+ps.r[k]*float32(math.Cos(a)))*s, oy + (16+ps.cy+ps.r[k]*float32(math.Sin(a)))*s}
	}
	path.Reset()
	path.MoveTo(p[0].x, p[0].y)
	for k := range botProfileN {
		p0, p1 := p[(k+botProfileN-1)%botProfileN], p[k]
		p2, p3 := p[(k+1)%botProfileN], p[(k+2)%botProfileN]
		path.CubeTo(p1.x+(p2.x-p0.x)/6, p1.y+(p2.y-p0.y)/6, p2.x-(p3.x-p1.x)/6, p2.y-(p3.y-p1.y)/6, p2.x, p2.y)
	}
	path.Close()
}

func shapePath(path *ui.Path, shape int, ox, oy, s float32) {
	path.Reset()
	for _, c := range botShapeOutline[shape] {
		switch c.op {
		case 'M':
			path.MoveTo(ox+c.pts[0].x*s, oy+c.pts[0].y*s)
		case 'L':
			path.LineTo(ox+c.pts[0].x*s, oy+c.pts[0].y*s)
		case 'C':
			path.CubeTo(ox+c.pts[0].x*s, oy+c.pts[0].y*s, ox+c.pts[1].x*s, oy+c.pts[1].y*s, ox+c.pts[2].x*s, oy+c.pts[2].y*s)
		case 'Z':
			path.Close()
		}
	}
}

// drawBotEyes draws expression ei (botAvatarBlinkIdx: shut) of shape si,
// looking (gx, gy) off centre.
func drawBotEyes(pt *ui.Painter, path *ui.Path, si, ei int, gx, gy float32, ox, oy, s float32, col ui.Color) {
	sh := botAvatarShapes[si]
	es := float32(sh.eyeScale)
	ex, ey := ox+(16+gx)*s, oy+(float32(sh.eyeY)+gy)*s
	k := es * s
	rect := func(x, y, w, h, rx float32) {
		pt.Fill(ui.Rect{X: ex + x*k, Y: ey + y*k, W: w * k, H: h * k}, col, rx*k)
	}
	circ := func(x, y, r float32) { pt.FillCircle(ex+x*k, ey+y*k, r*k, col) }
	arc := func(x0, y0, x1, y1, x2, y2, x3, y3, sw float32) {
		path.Reset()
		path.MoveTo(ex+x0*k, ey+y0*k).CubeTo(ex+x1*k, ey+y1*k, ex+x2*k, ey+y2*k, ex+x3*k, ey+y3*k).Cap(ui.RoundCap)
		pt.StrokePath(path, sw*k, col)
	}
	switch ei {
	case 1: // happy
		arc(-6.4, 1.1, -5.4, -1.9, -3.0, -1.9, -2.0, 1.1, 2.4)
		arc(2.0, 1.1, 3.0, -1.9, 5.4, -1.9, 6.4, 1.1, 2.4)
	case 2: // wink
		rect(-5.55, -3.1, 2.7, 6.2, 1.35)
		arc(2.0, 1.0, 3.0, -1.9, 5.4, -1.9, 6.4, 1.0, 2.4)
	case 3: // keen
		rect(-4.15, -4.1, 2.7, 6.6, 1.35)
		rect(3.95, -4.1, 2.7, 6.6, 1.35)
	case 4: // focus
		rect(-6.4, -1.15, 4.4, 2.3, 1.15)
		rect(2.0, -1.15, 4.4, 2.3, 1.15)
	case 5: // wow
		circ(-4.45, 0, 2.55)
		circ(4.45, 0, 2.55)
	case 6: // doze
		arc(-6.4, -0.4, -5.3, 2.0, -3.1, 2.0, -2.0, -0.4, 2.2)
		arc(2.0, -0.4, 3.1, 2.0, 5.3, 2.0, 6.4, -0.4, 2.2)
	case 7: // curio
		rect(-5.6, -3.8, 2.7, 7.2, 1.35)
		circ(4.35, 0.4, 1.95)
	case botAvatarBlinkIdx:
		rect(-6.0, -0.65, 3.8, 1.3, 0.65)
		rect(2.2, -0.65, 3.8, 1.3, 0.65)
	default: // calm
		rect(-5.55, -3.1, 2.7, 6.2, 1.35)
		rect(2.85, -3.1, 2.7, 6.2, 1.35)
	}
}

// botSleepBob is how long a sleeping bot's dot bobs: three of its 1.8s
// breaths, ending where the first began.
const botSleepBob = 5.4

// botBlinkCycle is how often an idle face blinks, per bot, and for how long.
func botBlinkCycle(seed string) (cycle, dur time.Duration) {
	return time.Duration(4200+botAvatarHash(seed)%2400) * time.Millisecond, 150 * time.Millisecond
}

// botGazeTarget is where eyes centred at (cx, cy) look for the pointer at
// (px, py): along the way to it, farther the farther it is.
func botGazeTarget(cx, cy, px, py, size float32) (gx, gy float32) {
	dx, dy := px-cx, py-cy
	d := float32(math.Hypot(float64(dx), float64(dy)))
	if d < 0.5 {
		return 0, 0
	}
	f := d / (d + 1.5*size)
	return dx / d * 1.7 * f, dy / d * 1.3 * f
}

// botGazeEase is how much of the way to their target the eyes go by now, last
// moved at last. A clock that went back counts as a long rest: an easing over
// negative time throws the eyes off the face.
func botGazeEase(last, now time.Time) float32 {
	dt := now.Sub(last).Seconds()
	if last.IsZero() || dt > 0.5 || dt < 0 {
		dt = 0.5
	}
	return 1 - float32(math.Exp(-dt/0.09))
}

// botAvatarLive draws a bot's face in mood, morphing when it changes. slot
// tells apart the places one bot shows at one size, which may show it in
// different moods; follow has the eyes follow the pointer while idle.
func botAvatarLive(c *ui.Context, p *theme.Palette, avatar *string, colorHex, seed string, size float32, mood botMood, slot string, follow bool) ui.Element {
	spec := resolveBotAvatar(avatar, seed)
	body := botAccentColor(colorHex, ui.Hex(botAvatarDefaultColor))
	return botAvatarLiveSpec(c, p, spec, body, seed, size, mood, slot, follow, false)
}

func botAvatarLiveSpec(c *ui.Context, p *theme.Palette, spec botAvatarSpec, body ui.Color, seed string, size float32, mood botMood, slot string, follow, forceBlink bool) ui.Element {
	if !spec.isFace() {
		return botAvatarSpecView(c, p, spec, body, seed, size, false, false)
	}
	if el, ok := botPictureView(c, p, spec, size, mood); ok {
		return el
	}
	ensureBotProfiles()
	still := c.Preferences().ReduceMotion || w3On()
	key := seed + "|" + strconv.Itoa(int(size*4)) + "|" + slot
	if slot == "" {
		// Callers that don't tell their places apart don't morph: two of
		// them in different moods would fight over one state.
		key += "|" + strconv.Itoa(int(mood))
	}
	eyeCol := botAvatarEyeColor(body)
	rimCol, hasRim := botAvatarRimColor(body, p.Dark)
	danger := p.Destructive
	cycle, blinkDur := botBlinkCycle(seed)
	phase := time.Duration(botAvatarHash(seed+"b")%uint32(cycle/time.Millisecond)) * time.Millisecond
	follow = follow && !still
	var path ui.Path
	return ui.Box(c).Size(size, size).Shrink(0).PassThrough().Draw(func(pt *ui.Painter, r ui.Rect) {
		now := pt.Now()
		an := botAvatarAnimFor(key, mood, spec.shapeIdx, now, still)
		ps, morphing := an.pose(now, still)
		s := r.W / 32
		ox, oy := r.X, r.Y

		// The eyes: where they look, and whether they blink.
		gx, gy := ps.gx, ps.gy
		blink := forceBlink
		if mood == botMoodIdle && !morphing {
			if follow {
				pt.FollowPointer()
				tx, ty := float32(0), float32(0)
				if px, py, in := pt.Pointer(); in {
					tx, ty = botGazeTarget(r.X+r.W/2, r.Y+r.H/2, px, py, r.W)
				}
				e := botGazeEase(an.gazeAt, now)
				an.gazeAt = now
				an.gx += (tx - an.gx) * e
				an.gy += (ty - an.gy) * e
				if math.Abs(float64(tx-an.gx)) > 0.02 || math.Abs(float64(ty-an.gy)) > 0.02 {
					pt.AnimationFrame() // the eyes follow the pointer at the display's rate
				}
				gx, gy = an.gx, an.gy
			}
			if !still && !forceBlink {
				pos := (time.Duration(now.UnixMilli())*time.Millisecond + phase) % cycle
				if pos >= cycle-blinkDur {
					blink = true
					pt.AnimationFrameRate(30)
				} else {
					pt.After(cycle - blinkDur - pos)
				}
			}
		} else {
			an.gx, an.gy, an.gazeAt = 0, 0, time.Time{}
		}
		if !still {
			switch {
			case morphing:
				pt.AnimationFrame()
			case mood == botMoodThinking:
				pt.AnimationFrameRate(30)
			case mood == botMoodSleep && now.Sub(an.since).Seconds() < botSleepBob:
				pt.AnimationFrameRate(30)
			case mood == botMoodError && now.Sub(an.since) < 600*time.Millisecond:
				pt.AnimationFrame()
			case mood == botMoodNotify && now.Sub(an.since) < 450*time.Millisecond:
				pt.AnimationFrame()
			}
		}

		// A body that needs a rim to stand off the page drops it as it
		// shrinks to dots (a ring round a dot reads as a hole) and takes on
		// some of the rim's ink instead, so the dots still show.
		fill := body
		if hasRim {
			fill = body.Mix(ui.RGBA(rimCol.R, rimCol.G, rimCol.B, 1), (1-ps.eyes)*botRimInk)
		}
		bodyCol := fill.Mix(danger, ps.danger)
		if mood == botMoodIdle && !morphing {
			shapePath(&path, spec.shapeIdx, ox, oy, s)
		} else {
			profilePath(&path, &ps, ox, oy, s)
		}
		pt.FillPath(&path, bodyCol.Alpha(ps.alpha))
		if hasRim && ps.danger < 1 {
			pt.StrokePath(&path, 1.2*s, rimCol.Alpha(ps.alpha*(1-ps.danger)*ps.eyes))
		}
		if ps.eyes > 0.02 {
			ei := spec.exprIdx
			if blink {
				ei = botAvatarBlinkIdx
			}
			drawBotEyes(pt, &path, spec.shapeIdx, ei, gx, gy, ox, oy, s, eyeCol.Alpha(ps.eyes))
		}
		for _, d := range ps.dots {
			d.fill(pt, ox, oy, s, fill)
		}
		ps.mark.fill(pt, ox, oy, s, bodyCol)
		ps.badge.fill(pt, ox, oy, s, botBadgeColor)
	})
}

package app

// ActivitySegment's turn behaviour (activity-segment.tsx):
//   - holdOpen: a segment that stops being live (the reply started under
//     it) stays laid out, its timeline open, until the turn ends, then
//     folds back to one row once; any view change by hand on a held segment
//     ends the hold (leaveHold), which re-arms with the next turn;
//   - the "Following the thread" gap row under a live segment: the
//     followingThread orb (thinking-orbs' "working": orbits) and a
//     shimmering label, h-8 gap-2.5; it fades in after 0.8s over 0.3s
//     (activity-orb-appear) and is faded out (300ms) while a phase runs;
//     a running Task card suppresses it;
//   - scroll anchoring: a toggle keeps the segment's top where it was on
//     screen for 600ms (cancelled by the wheel), and turns off the list's
//     follow-the-end (alma-activity-toggle) for ACTIVITY_TOGGLE_SETTLE_MS.

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	w5ActAnchorDur = 600 * time.Millisecond
	w5ActSettleDur = 700 * time.Millisecond // ACTIVITY_TOGGLE_SETTLE_MS
	w5ActOrbDelay  = 800 * time.Millisecond
	w5ActOrbIn     = 300 * time.Millisecond
)

type w5ActState struct {
	segs   map[string]*w5ActSeg
	anchor w5ActAnchor
}

type w5ActSeg struct {
	dismissed bool // the reader ended the hold by hand
	opened    bool // the reader opened it by hand (Fold thinking, in Settings)
	wasHeld   bool
	shown     bool      // the rail showed open last frame, held or not
	pinned    bool      // a call in it waits for approval: it can't fold
	top       float32   // the segment's top on screen, last frame
	orbAt     time.Time // when the gap row mounted, zero when it is not
}

// w5ActAnchor is the one segment being held in place after a toggle.
type w5ActAnchor struct {
	key    string
	target float32
	at     time.Time
}

func (a *App) w5ActSeg(key string) *w5ActSeg {
	st := &a.w5().act
	if st.segs == nil {
		st.segs = map[string]*w5ActSeg{}
	}
	s := st.segs[key]
	if s == nil {
		if len(st.segs) > 512 {
			st.segs = map[string]*w5ActSeg{}
		}
		s = &w5ActSeg{}
		st.segs[key] = s
	}
	return s
}

// w5ActHeld is whether the segment is laid out and growing: live, or
// waiting for its turn to end. A hold ending folds it back.
func (a *App) w5ActHeld(key string, st *msgSegState, live, turnStreaming bool) bool {
	s := a.w5ActSeg(key)
	// A click on the header ends the hold, live or not: a long run's
	// thinking must not fill the view with no way to fold it (X feedback).
	held := (live || turnStreaming) && !s.dismissed
	if s.wasHeld && !held && !s.dismissed {
		st.selected = -1
	}
	s.wasHeld = held
	if !turnStreaming {
		s.dismissed = false
	}
	return held
}

// w5ActLeave is leaveHold: a view change by hand on a finished segment of
// a running turn.
func (a *App) w5ActLeave(key string, held, live bool) {
	if held {
		a.w5ActSeg(key).dismissed = true
	}
	a.w5ActSeg(key).opened = false
}

// w5ActResume opens a live segment folded by hand again, held as before.
func (a *App) w5ActResume(key string) {
	s := a.w5ActSeg(key)
	s.dismissed, s.opened = false, true
}

// w5ActToggle is toggleRail's anchorBeforeToggle and leaveHold.
func (a *App) w5ActToggle(c *ui.Context, key string, held, live bool) {
	a.w5ActAnchorStart(c, key)
	a.w5ActLeave(key, held, live)
}

// w5ActAnchorStart pins the segment's top where it is and stops the list
// following its end, in this frame, before the toggle lays out.
func (a *App) w5ActAnchorStart(c *ui.Context, key string) {
	a.w5FloorLetGo(c)
	s := a.w5ActSeg(key)
	st := &a.w5().act
	st.anchor = w5ActAnchor{key: key, target: s.top, at: c.Now()}
	if ts := a.state(a.current); ts != nil {
		ts.list.ScrollBy(0)
	}
}

// w5ActRoot is the segment's root: it records where it is, and holds it
// there while it is the anchored one.
func (a *App) w5ActRoot(c *ui.Context, key string, root ui.Element) ui.Element {
	s := a.w5ActSeg(key)
	b := root.Bounds()
	st := &a.w5().act
	an := &st.anchor
	if an.key == key {
		el := c.Now().Sub(an.at)
		ts := a.state(a.current)
		if el >= w5ActSettleDur || ts == nil {
			*an = w5ActAnchor{}
		} else {
			c.AnimationFrame()
			dy := float32(0)
			if el < w5ActAnchorDur && b.H > 0 {
				z5ActHold(&ts.list, root, an.target) // z5_actwheel.go
				if d := b.Y - an.target; d > 1 || d < -1 {
					dy = d
				}
			}
			ts.list.ScrollBy(float64(dy)) // also keeps follow-the-end off
			// Real scrolling ends it at once. The handler is set only now:
			// one above text makes it a control's, unselectable.
			root.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputScroll && an.key == key {
					*an = w5ActAnchor{}
				}
				return false
			})
		}
	}
	if b.H > 0 {
		s.top = b.Y
	}
	return root
}

// w5ActOrb is the gap row under a live segment.
func (a *App) w5ActOrb(c *ui.Context, p *theme.Palette, m *api.Message, key string, live, phaseRunning bool) {
	s := a.w5ActSeg(key)
	if !live || w5ActTaskRunning(m) {
		s.orbAt = time.Time{}
		return
	}
	now := c.Now()
	if s.orbAt.IsZero() {
		s.orbAt = now
	}
	// activity-orb-appear: 0.3s ease-out after 0.8s.
	appear := float32(1)
	if el := now.Sub(s.orbAt); el < w5ActOrbDelay+w5ActOrbIn {
		if el < w5ActOrbDelay {
			c.After(w5ActOrbDelay - el) // hidden until then: no frames
		} else {
			c.AnimationFrame()
		}
		t := max(0, float64(el-w5ActOrbDelay)/float64(w5ActOrbIn))
		appear = float32(1 - math.Pow(1-t, 2)) // CSS ease-out, near enough
		if el < w5ActOrbDelay {
			appear = 0
		}
	}
	row := ui.Row(c.Key("w5orb")).Height(chatLine).Gap(8.125).AlignItems(ui.Center)
	fade := row.AnimateWith("w5fade", 1-b2f(phaseRunning), 300*time.Millisecond, ui.CubicBezier(.4, 0, .2, 1))
	op := appear * fade
	row.Opacity(op)
	if op == 0 {
		row.PassThrough()
	}
	label := i18n.T("activity.followingThread", "Following the thread")
	row.Label(label).Children(func() {
		w5OrbitsOrb(c, p, 20)
		m1ShimmerOn(c, p, ui.RichText(c, m1ShimmerSpans(c, p, []ui.Span{{Text: label, Size: textSm, Weight: 500}})...).
			FontSize(textSm).LineHeight(lhSm).MaxLines(1))
	})
}

// w5ActTaskRunning is hasRunningSubagentTask: a Task call still running.
func w5ActTaskRunning(m *api.Message) bool {
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if (pt.State == "input-streaming" || pt.State == "input-available") && msgToolName(pt) == "Task" {
			return true
		}
	}
	return false
}

// w5OrbitsOrb is LoadingOrb kind="followingThread": thinking-orbs'
// "working" state (the orbits mode) at its 20px preset, at 80%.
func w5OrbitsOrb(c *ui.Context, p *theme.Palette, cssSize float32) ui.Element {
	s := cssSize * 0.8125
	b := ui.Box(c).Size(s, s).Shrink(0).Opacity(0.8)
	b.Draw(w5OrbitsDraws[int(b2f(!d1Active(c)))*2+int(b2f(p.Dark))])
	return b
}

var w5OrbitsDraws = [4]func(pt *ui.Painter, r ui.Rect){
	func(pt *ui.Painter, r ui.Rect) { w5OrbitsDraw(pt, r, false, p3ClockTick) },
	func(pt *ui.Painter, r ui.Rect) { w5OrbitsDraw(pt, r, true, p3ClockTick) },
	func(pt *ui.Painter, r ui.Rect) { w5OrbitsDraw(pt, r, false, time.Second/d1ClockInactiveFPS) },
	func(pt *ui.Painter, r ui.Rect) { w5OrbitsDraw(pt, r, true, time.Second/d1ClockInactiveFPS) },
}

// The orbits mode at the 20px preset (qt.orbits[20]: speed 3.9, count
// 0.238, size 2.4) resolved over Ct.orbits: orbitN 12→3, ghostN 40→10,
// ghostR .9→2.16, partR 1.2→2.88, partRDepth 1.6→3.84.
const (
	w5OrbN      = 20.0
	w5OrbSpeed  = 3.9
	w5OrbOrbits = 3
	w5OrbGhosts = 10
	w5OrbParts  = 3
	w5OrbGhostR = 0.9 * 2.4
	w5OrbGhostA = 0.5
	w5OrbPartR  = 1.2 * 2.4
	w5OrbPartRD = 1.6 * 2.4
	w5OrbRMin   = 0.3
	w5OrbDots   = w5OrbOrbits * (w5OrbGhosts + w5OrbParts)
)

var w5OrbRS = math.Pow(w5OrbN/300, 0.6)

type w5OrbDot struct{ x, y, z, r, white, a float64 }

// w5OrbitsDraw is St: rings of faint ghost dots on tilted orbits, with
// three particles running round each.
func w5OrbitsDraw(pt *ui.Painter, r ui.Rect, dark bool, tick time.Duration) {
	pt.After(d1ClockNextAt(pt.Now(), tick))
	s := pt.Now().Sub(cvOrbEpoch).Seconds() * w5OrbSpeed
	scale := float64(r.W) / w5OrbN
	const half = w5OrbN / 2
	const rad = half * 0.82
	// $(s*0.12, 0.3, half, half, 1)
	sinO, cosO := math.Sin(s*0.12), math.Cos(s*0.12)
	sinN, cosN := math.Sin(0.3), math.Cos(0.3)
	proj := func(v, b, x float64) (float64, float64, float64) {
		g := v*cosO + x*sinO
		u := -v*sinO + x*cosO
		h := b*cosN - u*sinN
		R := b*sinN + u*cosN
		return half + g, half - h, R
	}
	var dots [w5OrbDots]w5OrbDot
	n := 0
	for h := 0; h < w5OrbOrbits; h++ {
		hf := float64(h)
		R, k, D := cvOrbB(hf, 1.7), cvOrbB(hf, 5.2), cvOrbB(hf, 8.9)
		i := rad * (0.45 + 0.52*R)
		d := R * 2 * math.Pi
		y := math.Acos(2*k - 1)
		p, f, P := math.Sin(y)*math.Cos(d), math.Cos(y), math.Sin(y)*math.Sin(d)
		m, w, M := -f, p, 0.0
		S := math.Max(1e-6, math.Sqrt(m*m+w*w))
		m, w = m/S, w/S
		N, E, I := f*M-P*w, P*m-p*M, p*w-f*m
		O := 0.25 + 0.55*D
		if D <= 0.5 {
			O = -O
		}
		at := func(L float64) (float64, float64, float64) {
			return proj((m*math.Cos(L)+N*math.Sin(L))*i, (w*math.Cos(L)+E*math.Sin(L))*i, (M*math.Cos(L)+I*math.Sin(L))*i)
		}
		for A := 0; A < w5OrbGhosts; A++ {
			x, yy, z := at(float64(A) / w5OrbGhosts * 2 * math.Pi)
			T := (z/i + 1) / 2
			dots[n] = w5OrbDot{x, yy, z, w5OrbGhostR * w5OrbRS, 0.72, w5OrbGhostA * (0.4 + 0.6*T)}
			n++
		}
		for A := 0; A < w5OrbParts; A++ {
			x, yy, z := at(s*O + float64(A)/w5OrbParts*2*math.Pi + k*6)
			T := (z/i + 1) / 2
			dots[n] = w5OrbDot{x, yy, z, (w5OrbPartR + w5OrbPartRD*T) * w5OrbRS, 0.3 - 0.22*T, 1}
			n++
		}
	}
	// q(): far to near.
	for i := 1; i < n; i++ {
		for j := i; j > 0 && dots[j].z < dots[j-1].z; j-- {
			dots[j], dots[j-1] = dots[j-1], dots[j]
		}
	}
	for i := 0; i < n; i++ {
		dt := &dots[i]
		if dt.a < 0.02 {
			continue
		}
		wv := math.Min(1, math.Max(0, dt.white))
		if dark {
			wv = 1 - wv
		}
		g := uint8(math.Round(wv * 255))
		rr := math.Max(w5OrbRMin, dt.r) * scale
		cx, cy := float64(r.X)+dt.x*scale, float64(r.Y)+dt.y*scale
		// Where it is, not snapped: a dot a pixel or two across (X: @enocxzlw).
		pt.FillCircle(float32(cx), float32(cy), float32(rr), ui.RGB(g, g, g).Alpha(float32(dt.a)))
	}
}

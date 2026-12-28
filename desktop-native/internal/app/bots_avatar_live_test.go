package app

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBotProfilesFollowTheShapes(t *testing.T) {
	ensureBotProfiles()
	for si, sh := range botAvatarShapes {
		prof := botShapeProfile[si]
		for k, r := range prof {
			if r < 6 || r > 17 {
				t.Fatalf("%s: radius %d is %.2f, outside the 32-unit face", sh.id, k, r)
			}
		}
		if len(botShapeOutline[si]) < 4 || botShapeOutline[si][0].op != 'M' {
			t.Fatalf("%s: path did not parse: %+v", sh.id, botShapeOutline[si])
		}
	}
	// The orb is a circle of 12.4 around the centre.
	for k, r := range botShapeProfile[0] {
		if math.Abs(float64(r-12.4)) > 0.05 {
			t.Fatalf("orb radius %d = %.3f, want 12.4", k, r)
		}
	}
	// The bar of the exclamation mark is taller than wide.
	up, side := botMarkProfile[botProfileN*3/4], botMarkProfile[0]
	if up < 3*side {
		t.Fatalf("exclamation bar up %.2f, side %.2f", up, side)
	}
}

func TestBotMoodPoses(t *testing.T) {
	for si := range botAvatarShapes {
		idle := botMoodPose(botMoodIdle, si, 1, false)
		if idle.eyes != 1 || idle.badge.a != 0 || idle.mark.a != 0 {
			t.Fatalf("idle pose has more than a face: %+v", idle)
		}
		n := botMoodPose(botMoodNotify, si, 1, false)
		if n.badge.a != 1 || n.badge.x <= 16 || n.badge.y >= 16 {
			t.Fatalf("shape %d: the badge is not at the top right: %+v", si, n.badge)
		}
		// The notch: the body stays clear of the badge.
		for k := range n.r {
			a := botProfileAngle(k)
			x, y := 16+n.r[k]*float32(math.Cos(a)), 16+n.r[k]*float32(math.Sin(a))
			if d := math.Hypot(float64(x-n.badge.x), float64(y-n.badge.y)); d < float64(botBadgeR+botBadgeGap)-0.01 {
				t.Fatalf("shape %d: the body reaches %.2f from the badge's centre", si, d)
			}
		}
	}
	th := botMoodPose(botMoodThinking, 0, 0.9, false)
	if th.eyes != 0 || th.dots[0].a == 0 || th.dots[1].a == 0 || th.dots[0].x >= 16 || th.dots[1].x <= 16 {
		t.Fatalf("thinking pose: %+v", th.dots)
	}
	e := botMoodPose(botMoodError, 0, 0.1, false)
	still := botMoodPose(botMoodError, 0, 0.1, true)
	if e.danger != 1 || e.mark.a != 1 || e.cx == still.cx {
		t.Fatalf("the exclamation mark does not shake as it fails, or is not red: %+v", e)
	}
	if late := botMoodPose(botMoodError, 0, 2, false); late.cx != still.cx {
		t.Fatalf("the exclamation mark still shakes after 2s: %v", late.cx)
	}
	sl := botMoodPose(botMoodSleep, 0, 0.45, false)
	if sl.eyes != 0 || sl.r[0] > 3 || sl.cy == 0 {
		t.Fatalf("sleep pose: %+v", sl)
	}
}

func TestBotDotPulseTakesTurns(t *testing.T) {
	// At 0.375s the first dot is at its fullest and the others rest.
	if k := botDotPulse(0.375, 0); math.Abs(float64(k-1)) > 1e-4 {
		t.Fatalf("first dot pulse %.3f at its peak", k)
	}
	if botDotPulse(0.375, 1) != 0 || botDotPulse(0.375, 2) != 0 {
		t.Fatal("dots 2 and 3 pulsed before their turn")
	}
	if k := botDotPulse(0.875, 1); math.Abs(float64(k-1)) > 1e-4 {
		t.Fatalf("second dot pulse %.3f at its peak", k)
	}
}

func TestBotAvatarMorphsBetweenMoods(t *testing.T) {
	now := botTestTime()
	key := "morph-test"
	an := botAvatarAnimFor(key, botMoodIdle, 3, now, false)
	if _, morphing := an.pose(now, false); morphing {
		t.Fatal("a new avatar morphs from nothing")
	}
	an = botAvatarAnimFor(key, botMoodThinking, 3, now.Add(sec(1)), false)
	mid, morphing := an.pose(now.Add(sec(1.1)), false)
	if !morphing || mid.eyes <= 0 || mid.eyes >= 1 {
		t.Fatalf("0.1s into thinking: morphing %v, eyes %.2f", morphing, mid.eyes)
	}
	if _, morphing := an.pose(now.Add(sec(1.5)), false); morphing {
		t.Fatal("still morphing after 0.5s")
	}
	// Reduced motion goes straight to the pose.
	an = botAvatarAnimFor(key, botMoodSleep, 3, now.Add(sec(2)), true)
	if _, morphing := an.pose(now.Add(sec(2.1)), true); morphing {
		t.Fatal("morphs with reduced motion")
	}
}

// Eyes never go past what they look at, whatever the clock does.
func TestBotGazeEaseStaysOnTheFace(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for _, last := range []time.Time{{}, now, now.Add(-8 * time.Millisecond), now.Add(-time.Hour), now.Add(time.Second), now.Add(time.Hour)} {
		if e := botGazeEase(last, now); e < 0 || e > 1 {
			t.Errorf("last %v: eases by %v", now.Sub(last), e)
		}
	}
}

func TestBotGazeLooksTowardThePointer(t *testing.T) {
	gx, gy := botGazeTarget(10, 10, 400, 10, 18)
	if gx <= 1 || gx > 1.7 || gy != 0 {
		t.Fatalf("pointer far right: gaze %.2f, %.2f", gx, gy)
	}
	gx, gy = botGazeTarget(10, 10, 10, 12, 18)
	if gy <= 0 || gy > 0.5 || gx != 0 {
		t.Fatalf("pointer just below: gaze %.2f, %.2f", gx, gy)
	}
}

func sec(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
func botTestTime() time.Time      { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) }

// TestBotSleepLiesStill (Discord: ACAne0320): a bot switched off bobs a few
// breaths as it falls asleep, then draws no more frames.
func TestBotSleepLiesStill(t *testing.T) {
	a, _ := liveApp()
	name := "sleepy"
	tt := ui.NewTester(func(c *ui.Context) {
		botAvatarLive(c, a.palette(c), nil, "", name, 16, botMoodSleep, "sleep-test", false)
	}, 40, 40)
	tt.Frame()
	tt.Advance(sec(2))
	if !tt.FramePending() {
		t.Fatal("falling asleep: no bob")
	}
	tt.Advance(sec(botSleepBob))
	if tt.FramePending() {
		t.Fatal("asleep past its breaths: still drawing")
	}
	tt.Advance(sec(20))
	if tt.FramePending() {
		t.Fatal("asleep: drawing again")
	}
	if p := botMoodPose(botMoodSleep, 0, 100, false); p.cy != botMoodPose(botMoodSleep, 0, botSleepBob, false).cy {
		t.Fatal("asleep it does not lie where its breaths ended")
	}
}

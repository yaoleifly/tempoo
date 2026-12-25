package gctune

import (
	"math"
	"runtime"
	"testing"
	"time"
)

const mb = 1 << 20

func TestHeadroom(t *testing.T) {
	for _, c := range []struct {
		live uint64
		rate float64
		want uint64
	}{
		{1 * mb, 0, 16 * mb},            // at rest: the least
		{28 * mb, 1.2 * mb, 16 * mb},    // agents at work, nothing else
		{28 * mb, 3 * mb, 22 * mb},      // typing
		{28 * mb, 200 * mb, 28 * mb},    // busy: GOGC=100
		{100 * mb, 1.5 * mb, 39 * mb},   // not another 100 MB
		{100 * mb, 200 * mb, 100 * mb},  // busy: GOGC=100
		{28 * mb, math.Inf(1), 28 * mb}, //
	} {
		if got := Headroom(c.live, c.rate); got < c.want-c.want/20 || got > c.want+c.want/20 {
			t.Errorf("Headroom(%d MB, %.1f MB/s) = %.1f MB, want %d", c.live/mb, c.rate/mb, float64(got)/mb, c.want/mb)
		}
	}
	for _, live := range []uint64{0, 1, 5 * mb, 60 * mb, 65 * mb, 3000 * mb} {
		for _, rate := range []float64{0, 1e5, 1e7, 1e10} {
			if p := Percent(live, rate); p < 1 || p > 10000 || live >= minHeadroom && p > 100 {
				t.Errorf("Percent(%d, %g) = %d", live, rate, p)
			}
		}
	}
}

// TestPacer: the GOGC goes up with a burst and down after it, and a quiet
// spell gives the garbage back once.
func TestPacer(t *testing.T) {
	now, allocs, gogc, sets := time.Now(), uint64(0), 0, 0
	const live = 28 * mb
	p := NewPacer(now, 0, live, func(n int) { gogc = n; sets++ })
	start := gogc
	tick := func(grown, held uint64) Release {
		now = now.Add(Tick)
		allocs += grown
		return p.Tick(now, allocs, live, held)
	}
	if r := tick(100*mb, live+20*mb); r != Keep {
		t.Fatalf("%v while starting up", r)
	}
	if r := tick(0, live+20*mb); r != Pools {
		t.Fatalf("%v at rest with 20 MB of garbage", r)
	}
	for range 20 {
		if r := tick(0, live+20*mb); r != Keep {
			t.Fatalf("%v: again in the same quiet spell", r)
		}
	}
	if gogc >= start {
		t.Fatalf("GOGC %d at the start, %d after 100 quiet seconds", start, gogc)
	}
	quiet := gogc
	n := sets
	for range 20 {
		tick(0, live)
	}
	if sets != n {
		t.Errorf("set %d times more at rest", sets-n)
	}
	p.Cycle(allocs+400*mb, live)
	if gogc <= quiet {
		t.Fatalf("GOGC %d after a burst, was %d", gogc, quiet)
	}
	// Never at rest: beyond the headroom, twice a minute at most.
	released := 0
	for range 24 {
		if tick(6*mb, live+80*mb) == Collect {
			released++
		}
	}
	if released != 4 {
		t.Errorf("gave back %d times in two busy minutes, want 4", released)
	}
	if r := tick(0, live+9*mb); r != Pools {
		t.Fatalf("%v at rest again", r)
	}
}

func TestCycles(t *testing.T) {
	c := Cycles()
	for range 3 {
		runtime.GC()
		select {
		case <-c:
		case <-time.After(10 * time.Second):
			t.Fatal("no word of a collection")
		}
	}
}

func TestWide(t *testing.T) {
	t.Setenv("GOMAXPROCS", "")
	old := runtime.GOMAXPROCS(MaxProcs + 3)
	defer runtime.GOMAXPROCS(old)
	reset := func() {
		if procs.linger != nil {
			procs.linger.Stop()
		}
		procs.all, procs.wide, procs.users, procs.linger = 0, false, 0, nil
	}
	defer reset()
	at := func(want int, what string) {
		t.Helper()
		if n := runtime.GOMAXPROCS(0); n != want {
			t.Fatalf("%s: %d cores, want %d", what, n, want)
		}
	}
	past := func() { procs.last = procs.last.Add(-wideLinger); narrow() }
	Wide()()
	at(MaxProcs+3, "not limited")
	LimitProcs()
	at(MaxProcs, "limited")
	a, b := Wide(), Wide()
	at(MaxProcs+3, "two jobs")
	a()
	a()
	past()
	at(MaxProcs+3, "one job left")
	b()
	narrow()
	at(MaxProcs+3, "for the next job")
	past()
	at(MaxProcs, "done")

	// Work begun before the limit keeps its cores.
	reset()
	runtime.GOMAXPROCS(MaxProcs + 3)
	c := Wide()
	LimitProcs()
	at(MaxProcs+3, "in the middle of a job")
	c()
	past()
	at(MaxProcs, "that job done")

	reset()
	runtime.GOMAXPROCS(2)
	LimitProcs()
	at(2, "a small machine")
	Wide()()
	at(2, "a small machine")
	runtime.GOMAXPROCS(MaxProcs + 3)
	t.Setenv("GOMAXPROCS", "7")
	LimitProcs()
	at(MaxProcs+3, "set by hand")
}

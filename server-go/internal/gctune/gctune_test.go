package gctune

import (
	"math"
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func TestHeadroom(t *testing.T) {
	const mb = 1 << 20
	for _, c := range []struct {
		live uint64
		rate float64
		want uint64
	}{
		{1 * mb, 0, 24 * mb},            // a trickle: the least
		{20 * mb, 1 * mb, 24 * mb},      //
		{100 * mb, 1.5 * mb, 37 * mb},   // what the collector's share allows, not another 100 MB
		{20 * mb, 200 * mb, 76 * mb},    // busy: up to Floor
		{100 * mb, 200 * mb, 100 * mb},  // busy: GOGC=100
		{800 * mb, 1.5 * mb, 300 * mb},  // a large heap is marked rarely
		{800 * mb, 200 * mb, 800 * mb},  //
		{20 * mb, math.Inf(1), 76 * mb}, //
	} {
		if got := Headroom(c.live, c.rate); got/mb < c.want/mb || got/mb > c.want/mb+c.want/mb/10 {
			t.Errorf("Headroom(%d MB, %.1f MB/s) = %d MB, want %d", c.live/mb, c.rate/mb, got/mb, c.want/mb)
		}
	}
	for _, live := range []uint64{0, 1, 5 * mb, 90 * mb, 97 * mb, 3000 * mb} {
		for _, rate := range []float64{0, 1e5, 1e7, 1e10} {
			if p := Percent(live, rate); p < 1 || p > 10000 || live >= Floor && p > 100 {
				t.Errorf("Percent(%d, %g) = %d", live, rate, p)
			}
		}
	}
}

// TestPaceFollowsTheRate: the GOGC goes up with a burst and down after it.
func TestPaceFollowsTheRate(t *testing.T) {
	old := debug.SetGCPercent(100)
	defer debug.SetGCPercent(old)
	sink = nil
	live := make([]byte, 20<<20)
	defer runtime.KeepAlive(live)
	runtime.GC()
	ticks := make(chan time.Time)
	set := make(chan int, 64)
	go pace(ticks, func(p int) { set <- p }, func(bool) {})
	defer close(ticks)
	latest := func() (p int) {
		time.Sleep(20 * time.Millisecond)
		for {
			select {
			case p = <-set:
			default:
				return p
			}
		}
	}
	now := time.Now()
	tick := func(d time.Duration) { now = now.Add(d); ticks <- now }
	tick(0)
	first := latest()
	for range 20 {
		tick(idleTick)
	}
	quiet := latest()
	if first == 0 || quiet == 0 || quiet >= first {
		t.Fatalf("GOGC %d at the start, %d after 40 quiet seconds", first, quiet)
	}
	for range 600 {
		sink = append(sink, make([]byte, 1<<20))
		sink = sink[:0]
	}
	tick(idleTick)
	if busy := latest(); busy <= quiet {
		t.Fatalf("GOGC %d after a burst, was %d", busy, quiet)
	}
}

func TestWide(t *testing.T) {
	t.Setenv("GOMAXPROCS", "")
	old := runtime.GOMAXPROCS(MaxProcs + 3)
	defer runtime.GOMAXPROCS(old)
	procs.all, procs.wide = 0, false // a Start before this test
	defer func() { procs.all, procs.wide = 0, false }()
	at := func(want int, what string) {
		t.Helper()
		if n := runtime.GOMAXPROCS(0); n != want {
			t.Fatalf("%s: %d cores, want %d", what, n, want)
		}
	}
	Wide()()
	at(MaxProcs+3, "not limited")
	limitProcs()
	at(MaxProcs, "limited")
	a, b := Wide(), Wide()
	at(MaxProcs+3, "two jobs")
	a()
	a()
	narrow()
	at(MaxProcs+3, "one job left")
	b()
	at(MaxProcs+3, "for the next job")
	narrow()
	at(MaxProcs, "done")

	procs.all = 0
	runtime.GOMAXPROCS(2)
	limitProcs()
	at(2, "a small machine")
	Wide()()
	at(2, "a small machine")
	runtime.GOMAXPROCS(MaxProcs + 3)
	t.Setenv("GOMAXPROCS", "7")
	limitProcs()
	at(MaxProcs+3, "set by hand")
}

func TestStartRaisesGOGCForASmallHeap(t *testing.T) {
	t.Setenv("GOGC", "")
	old := debug.SetGCPercent(100)
	defer debug.SetGCPercent(old)
	Start()
	runtime.GC()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p := debug.SetGCPercent(-1); p > 100 {
			debug.SetGCPercent(p)
			return
		} else {
			debug.SetGCPercent(p)
		}
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("GOGC still 100 after collections")
}

var sink [][]byte

func TestReleaseWhenIdle(t *testing.T) {
	old := debug.SetGCPercent(10000) // garbage stays until released
	defer debug.SetGCPercent(old)
	ticks := make(chan time.Time)
	released := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		pace(ticks, func(int) {}, func(bool) { debug.FreeOSMemory(); released <- struct{}{} })
		close(done)
	}()
	burst := func() {
		for range 64 {
			sink = append(sink, make([]byte, 512<<10))
		}
		sink = nil
	}
	tick := func() { ticks <- time.Now() }
	count := func() int {
		time.Sleep(20 * time.Millisecond)
		return len(released)
	}
	burst()
	tick() // the burst's tick: busy
	if count() != 0 {
		t.Fatal("released while busy")
	}
	tick() // quiet, 32 MB of garbage
	tick() // still quiet: once per spell
	if n := count(); n != 1 {
		t.Fatalf("released %d times in one quiet spell, want 1", n)
	}
	burst()
	tick()
	tick()
	if n := count(); n != 2 {
		t.Fatalf("released %d times after a second burst, want 2", n)
	}
	close(ticks)
	<-done
}

func TestParseServerMemLimit(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if got := parseServerMemLimit(env(nil)); got != defaultServerMemLimit {
		t.Fatalf("default = %d, want %d", got, defaultServerMemLimit)
	}
	if got := parseServerMemLimit(env(map[string]string{"GOMEMLIMIT": "512MiB"})); got != 0 {
		t.Fatalf("with GOMEMLIMIT = %d, want 0", got)
	}
	if got := parseServerMemLimit(env(map[string]string{"ALMA_SERVER_MEMLIMIT": "1024"})); got != 1024<<20 {
		t.Fatalf("custom = %d, want %d", got, int64(1024<<20))
	}
	for _, off := range []string{"0", "off", "OFF"} {
		if got := parseServerMemLimit(env(map[string]string{"ALMA_SERVER_MEMLIMIT": off})); got != 0 {
			t.Fatalf("off (%q) = %d, want 0", off, got)
		}
	}
	if got := parseServerMemLimit(env(map[string]string{"ALMA_SERVER_MEMLIMIT": "bogus"})); got != defaultServerMemLimit {
		t.Fatalf("invalid = %d, want default", got)
	}
}

func TestReleaseWhenIdleActiveServer(t *testing.T) {
	old := debug.SetGCPercent(10000)
	defer debug.SetGCPercent(old)
	ticks := make(chan time.Time)
	released := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		pace(ticks, func(int) {}, func(bool) { debug.FreeOSMemory(); released <- struct{}{} })
		close(done)
	}()
	// Keep allocating > idleAlloc on every tick so quiet stays false, while
	// creating more dead heap than the headroom and activeSlack.
	now := time.Now()
	for range 220 {
		sink = append(sink, make([]byte, 512<<10))
	}
	sink = nil
	ticks <- now
	// Allocate > idleAlloc before the next tick, advanced past activeReleaseEvery.
	for range 4 {
		sink = append(sink, make([]byte, 512<<10))
	}
	sink = nil
	ticks <- now.Add(activeReleaseEvery + time.Second)
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("expected periodic heap release on active server with large slack")
	}
	close(ticks)
	<-done
}

func TestAdaptiveLimit(t *testing.T) {
	const mb = 1 << 20
	base := int64(defaultServerMemLimit)
	if got := AdaptiveLimit(base, 100*mb, 30*mb); got != base {
		t.Fatalf("small heap keeps the base: %d MiB", got/mb)
	}
	for live := uint64(0); live < 4096*mb; live += 41 * mb {
		lim := AdaptiveLimit(base, live, 30*mb)
		if lim != base && (lim < int64(live)+30*mb+max(int64(live)/2, memHeadroomMin) || lim%memLimitStep != 0) {
			t.Fatalf("live %d MiB: limit %d MiB", live/mb, lim/mb)
		}
		if lim < base {
			t.Fatalf("below the base: %d", lim)
		}
	}
}

// Package gctune keeps the desktop process small: how much garbage piles up
// between two collections goes with how fast it is made (pace.go), and the
// runtime does not spread over every core of a large machine (procs.go).
// server-go/internal/gctune is the server's, with a server's numbers.
package gctune

import (
	"runtime"
	"time"
)

// Garbage collection trades memory for CPU: a cycle's cost goes with the live
// heap, and how often one comes with the allocation rate over the headroom,
// the garbage let pile up between two. GOGC=100 makes the headroom the size
// of the live heap whatever the rate: a window at rest that allocates a
// megabyte a second kept forty of garbage.
const (
	// markPerByte is what a cycle costs per live byte: 1 ms a MB.
	markPerByte = 1e-9 // seconds
	// gcShare is the share of one core the collector may take before the
	// headroom grows.
	gcShare = 0.004
	// minHeadroom keeps one larger read from running a cycle by itself.
	minHeadroom = 16 << 20
)

// Headroom is the garbage to let pile up over live bytes of live heap at rate
// bytes allocated a second: what keeps the collector at gcShare, at least
// minHeadroom, and beyond that never more than GOGC=100 allows.
func Headroom(live uint64, rate float64) uint64 {
	want := min(rate*markPerByte/gcShare, 1) * float64(live)
	return max(uint64(want), minHeadroom)
}

// Percent is Headroom as a GOGC.
func Percent(live uint64, rate float64) int {
	live = max(live, 1<<20)
	return min(max(int(Headroom(live, rate)*100/live), 1), 10000)
}

const (
	// Tick is how often to call Pacer.Tick.
	Tick = 5 * time.Second
	// quietAlloc allocated in a tick, or less, is a process at rest: what it
	// keeps beyond quietSlack goes back to the system, once a quiet spell.
	quietAlloc = 2 << 20
	quietSlack = 8 << 20
	// A process that never rests (agents at work) gives back what it holds
	// beyond its headroom and busySlack, this often at most.
	busyEvery = 30 * time.Second
	busySlack = 24 << 20
	// rateSpan is how much of the past the allocation rate looks back on.
	rateSpan = 20 * time.Second
	// startRate is the allocation rate assumed until one is known.
	startRate = 32 << 20
)

// Release is what to give back to the system.
type Release int

const (
	Keep    Release = iota
	Collect         // collect, and return the free pages
	Pools           // that twice, which empties the sync.Pools too
)

// A Pacer follows the allocation rate. All its byte counts are the runtime's
// own (runtime/metrics); it calls set with the GOGC they ask for.
type Pacer struct {
	set             func(percent int)
	percent         int
	rate            float64
	last            uint64 // allocated until the last tick
	at, lastRelease time.Time
	released        bool
}

// NewPacer starts with the room of a busy process: a start reads and parses
// for some seconds.
func NewPacer(now time.Time, allocs, live uint64, set func(percent int)) *Pacer {
	p := &Pacer{set: set, last: allocs, at: now, lastRelease: now, rate: startRate}
	p.tune(live)
	return p
}

func (p *Pacer) tune(live uint64) {
	// Small moves are left alone: setting it stops the world.
	if n := Percent(live, p.rate); p.percent == 0 || n > p.percent+p.percent/8 || n < p.percent-p.percent/8 {
		p.percent = n
		p.set(n)
	}
}

// Cycle follows a collection: a burst shows here before the next tick does.
func (p *Pacer) Cycle(allocs, live uint64) {
	p.rate = max(p.rate, float64(allocs-p.last)/Tick.Seconds())
	p.tune(live)
}

// Tick follows the clock. held is what the heap keeps from the system: its
// objects, dead ones too, and its unused and free pages.
func (p *Pacer) Tick(now time.Time, allocs, live, held uint64) Release {
	grown := allocs - p.last
	p.last = allocs
	if dt := now.Sub(p.at).Seconds(); dt > 0 {
		p.rate += (float64(grown)/dt - p.rate) * min(dt/rateSpan.Seconds(), 1)
	}
	p.at = now
	p.tune(live)
	if grown < quietAlloc {
		if !p.released && held > live+quietSlack {
			p.released, p.lastRelease = true, now
			return Pools
		}
		return Keep
	}
	p.released = false
	if now.Sub(p.lastRelease) >= busyEvery && held > live+Headroom(live, p.rate)+busySlack {
		p.lastRelease = now
		return Collect
	}
	return Keep
}

// Cycles gets a value after a collection, without blocking the collector.
func Cycles() <-chan struct{} {
	c := make(chan struct{}, 1)
	arm(c)
	return c
}

// arm sets a finalizer that runs after the next collection and re-arms.
func arm(c chan<- struct{}) {
	runtime.SetFinalizer(new([16]byte), func(*[16]byte) {
		select {
		case c <- struct{}{}:
		default:
		}
		arm(c)
	})
}

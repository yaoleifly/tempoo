// Package gctune paces the collector for a server with a small live heap and
// uneven work. With GOGC=100 and tens of MB live, one large read (a thread
// list, a long conversation: several MB of short-lived values) runs the
// collector several times over; with a hundred MB live, the same setting
// keeps another hundred of garbage. It also keeps the runtime from spreading
// over every core of a large machine (procs.go).
package gctune

import (
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Floor is the heap goal a busy server gets however little is live.
const Floor = 96 << 20

// defaultServerMemLimit caps steady-state heap growth on long-running servers
// unless GOMEMLIMIT or ALMA_SERVER_MEMLIMIT overrides it.
const defaultServerMemLimit = 512 << 20

var memLimitOnce sync.Once

// parseServerMemLimit resolves the soft Go memory limit in bytes (0 = unset).
// Respects GOMEMLIMIT if already set by the user, or ALMA_SERVER_MEMLIMIT
// (MiB integer, or "0"/"off" to disable).
func parseServerMemLimit(getenv func(string) string) int64 {
	if strings.TrimSpace(getenv("GOMEMLIMIT")) != "" {
		return 0
	}
	raw := strings.TrimSpace(getenv("ALMA_SERVER_MEMLIMIT"))
	if raw == "" {
		return defaultServerMemLimit
	}
	if raw == "0" || strings.EqualFold(raw, "off") {
		return 0
	}
	if mb, err := strconv.ParseInt(raw, 10, 64); err == nil && mb > 0 {
		return mb << 20
	}
	return defaultServerMemLimit
}

// Garbage collection trades memory for CPU: a cycle's cost goes with the
// live heap, and how often one comes with the allocation rate over the
// headroom, the garbage let pile up between two. GOGC=100 makes the headroom
// the size of the live heap whatever the rate, so a server with 100 MB live
// and a trickle of requests held 100 MB of garbage most of the time.
const (
	// markPerByte is what a cycle costs per live byte: 1 ms a MB, as
	// measured on this server's heap.
	markPerByte = 1e-9 // seconds
	// gcShare is the share of one core the collector may take before the
	// headroom grows.
	gcShare = 0.004
	// minHeadroom keeps one larger read from running a cycle by itself.
	minHeadroom = 24 << 20
)

// Headroom is the garbage to let pile up over live bytes of live heap at rate
// bytes allocated a second: what keeps the collector at gcShare, at least
// minHeadroom, and never more than GOGC=100 or Floor allow.
func Headroom(live uint64, rate float64) uint64 {
	most := live
	if live < Floor {
		most = max(live, Floor-live)
	}
	want := rate * float64(live) * markPerByte / gcShare
	if want >= float64(most) {
		return most
	}
	return max(uint64(want), min(minHeadroom, most))
}

// Percent is Headroom as a GOGC.
func Percent(live uint64, rate float64) int {
	live = max(live, 1<<20)
	return min(max(int(Headroom(live, rate)*100/live), 1), 10000)
}

// Headroom the default soft limit keeps above what the process needs. A
// soft limit at or under the live heap makes the GC run back to back: the
// runtime's limiter lets it take up to half of every core (field report,
// 0.4.2798: a 1 GiB database, 3 replies streaming, 313–552% CPU in
// gcDrain; X: @ajia1206).
const (
	memHeadroomMin = 128 << 20
	memLimitStep   = 32 << 20
)

// AdaptiveLimit is the soft limit for a live heap of live bytes and other
// bytes outside the heap (stacks, runtime metadata): base while that fits
// with headroom, else above it by half the live heap (at least
// memHeadroomMin), rounded up to memLimitStep. The GC then runs at most
// about twice as often as GOGC alone would have it, never continuously,
// and the limit comes back down as the heap shrinks.
func AdaptiveLimit(base int64, live, other uint64) int64 {
	need := int64(live) + int64(other) + max(int64(live)/2, memHeadroomMin)
	if need <= base {
		return base
	}
	return (need + memLimitStep - 1) / memLimitStep * memLimitStep
}

// Start sets a default soft memory limit (unless overridden) and re-tunes GOGC
// after every collection. An explicit GOGC in the environment is left alone.
// The default limit floats above the live heap (AdaptiveLimit), re-checked
// after every collection; one the user set stays as set.
func Start() {
	limitProcs()
	adaptive := false
	memLimitOnce.Do(func() {
		if lim := parseServerMemLimit(os.Getenv); lim > 0 {
			debug.SetMemoryLimit(lim)
			adaptive = lim == defaultServerMemLimit && strings.TrimSpace(os.Getenv("ALMA_SERVER_MEMLIMIT")) == ""
		}
	})
	limit := int64(defaultServerMemLimit)
	ls := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	float := func() {
		if !adaptive {
			return
		}
		metrics.Read(ls)
		var v [6]uint64
		for i := range ls {
			if ls[i].Value.Kind() == metrics.KindUint64 {
				v[i] = ls[i].Value.Uint64()
			}
		}
		var other uint64
		if heap := v[2] + v[3] + v[4] + v[5]; v[1] > heap {
			other = v[1] - heap
		}
		if next := AdaptiveLimit(defaultServerMemLimit, v[0], other); next != limit {
			debug.SetMemoryLimit(next)
			limit = next
		}
	}
	if os.Getenv("GOGC") != "" {
		if adaptive {
			arm()
			go func() {
				for range cycles {
					float()
				}
			}()
		}
		return
	}
	arm()
	go pace(time.NewTicker(idleTick).C, func(p int) { debug.SetGCPercent(p); float() }, func(all bool) {
		// A collection only moves sync.Pool contents (httpx's response
		// buffers, MBs after a thread list) to the victim cache; the next
		// frees them, and FreeOSMemory returns the pages.
		if all {
			runtime.GC()
		}
		debug.FreeOSMemory()
	})
}

// The headroom lets garbage pile up between collections, which is right
// while requests come and wrong once they stop: a server sitting idle would
// keep its last burst's garbage resident. After a quiet tick (under idleAlloc
// allocated) with that much to give back, collect and return the pages, once
// per quiet spell.
const (
	idleTick  = 2 * time.Second
	idleAlloc = 1 << 20
	idleSlack = 8 << 20
	// A busy server may never have a quiet tick. What it holds beyond its
	// headroom, after a burst, goes back at most this often.
	activeReleaseEvery = 30 * time.Second
	activeSlack        = 64 << 20
	// rateSpan is how much of the past the allocation rate looks back on.
	rateSpan = 20 * time.Second
)

// pace sets the GOGC as the live heap and the allocation rate change, and
// gives memory back. release(true) is for a server gone quiet.
func pace(ticks <-chan time.Time, set func(percent int), release func(all bool)) {
	s := []metrics.Sample{
		{Name: "/gc/heap/allocs:bytes"},
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
	}
	var last uint64
	var at, lastRelease time.Time
	rate, percent := 0.0, 0
	tune := func(live uint64) {
		// Small moves are left alone: setting it stops the world.
		if p := Percent(live, rate); percent == 0 || p > percent+percent/8 || p < percent-percent/8 {
			set(p)
			percent = p
		}
	}
	metrics.Read(s)
	last = s[0].Value.Uint64()
	rate = math.Inf(1) // starting up: all the room there is
	tune(s[1].Value.Uint64())
	rate = startRate
	released := false
	for {
		select {
		case <-cycles:
			// A burst shows here before the next tick does.
			metrics.Read(s[:2])
			rate = max(rate, float64(s[0].Value.Uint64()-last)/idleTick.Seconds())
			tune(s[1].Value.Uint64())
			continue
		case now, ok := <-ticks:
			if !ok {
				return
			}
			metrics.Read(s)
			allocs, live, free := s[0].Value.Uint64(), s[1].Value.Uint64(), s[4].Value.Uint64()
			resident := s[2].Value.Uint64() + s[3].Value.Uint64() + free
			grown := allocs - last
			last = allocs
			if at.IsZero() {
				at, lastRelease = now, now
			}
			if dt := now.Sub(at).Seconds(); dt > 0 {
				k := min(dt/rateSpan.Seconds(), 1)
				rate += (float64(grown)/dt - rate) * k
			}
			at = now
			tune(live)
			if grown < idleAlloc {
				if !released && resident > live+idleSlack {
					release(true)
					released = true
					lastRelease = now
				}
				continue
			}
			released = false
			if now.Sub(lastRelease) >= activeReleaseEvery && resident > live+Headroom(live, rate)+activeSlack {
				release(false)
				lastRelease = now
			}
		}
	}
}

// startRate is the allocation rate assumed until one is known: a start reads
// and parses for some seconds.
const startRate = 32 << 20

var cycles = make(chan struct{}, 1)

// arm sets a finalizer that runs after the next collection and re-arms.
func arm() {
	s := new([16]byte)
	runtime.SetFinalizer(s, func(*[16]byte) {
		select {
		case cycles <- struct{}{}:
		default:
		}
		arm()
	})
}

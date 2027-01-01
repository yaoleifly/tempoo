//go:build !js

package app

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// m2BmWithin runs f, which must not hold its caller: the app draws on the
// goroutine that asks for a diagram.
func m2BmWithin(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s: still busy after %v", what, d)
	}
}

func m2BmDrained(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(60 * time.Second); m2BmPending() > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("renders still pending:", m2BmPending())
		}
	}
}

// More diagrams wait for their turn than the cache holds: asking for another
// one returns at once, and all of them are drawn. The trim used to put a render
// still to come back at the end of the list and look at it again, for ever, with
// the lock held that the render needed to end.
func TestM2BmMoreWaitingThanTheCacheHolds(t *testing.T) {
	m2BmDrained(t)
	n := m2BmCacheMax + 40
	es := make([]*m2BmEntry, n)
	m2BmWithin(t, 5*time.Second, "asking for the diagrams", func() {
		for i := range es {
			es[i] = m2BmRequest(fmt.Sprintf("graph TD\n  Many%d[One] --> B%d[Two]\n", i, i), false, nil)
		}
	})
	for i, e := range es {
		select {
		case <-e.done:
		case <-time.After(60 * time.Second):
			t.Fatal("no diagram", i)
		}
		if e.doc == nil {
			t.Fatal("diagram", i, "was not drawn:", m2BmErr)
		}
	}
	m2BmDrained(t)
	m2BmRequest("graph TD\n  Last[One] --> B[Two]\n", false, nil)
	m2Bm.mu.Lock()
	order, cache := len(m2Bm.order), len(m2Bm.cache)
	m2Bm.mu.Unlock()
	if order > m2BmCacheMax || cache != order {
		t.Fatalf("the cache holds %d (%d listed), at most %d", cache, order, m2BmCacheMax)
	}
	m2BmDrained(t)
}

// A block that is still being written is asked for again and again, faster than
// it can be laid out: only the newest of those waiting is drawn, and the whole
// diagram doesn't wait behind its own beginnings.
func TestM2BmOnlyTheNewestOfABlock(t *testing.T) {
	m2BmDrained(t)
	var b strings.Builder
	b.WriteString("graph TD\n  Grow0[Start]\n")
	for i := range 30 {
		fmt.Fprintf(&b, "  Grow%d --> Grow%d[Step number %d]\n", i/3, i+1, i+1)
	}
	whole := b.String()
	var es []*m2BmEntry
	woken := make(chan int, 1000)
	m2BmWithin(t, 5*time.Second, "asking while the block grows", func() {
		for i := range 300 {
			es = append(es, m2BmRequest(whole[:12+(len(whole)-12)*i/300], true, func() { woken <- i }))
		}
	})
	last := m2BmRequest(whole, false, nil)
	select {
	case <-last.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the whole diagram never came")
	}
	if last.doc == nil {
		t.Fatal("the whole diagram was not drawn:", m2BmErr)
	}
	m2BmDrained(t)
	drawn := 0
	for i, e := range es {
		if !e.finished() {
			t.Fatal("left waiting:", i)
		}
		if e.started {
			drawn++
		}
	}
	if drawn > 30 {
		t.Fatalf("%d of %d beginnings were laid out", drawn, len(es))
	}
	select {
	case <-woken:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody was told that the diagram came")
	}
}

// Another block's diagram is not overtaken by one that only looks like it, nor
// is a closed one by a longer one.
func TestM2BmOvertakesOnlyItself(t *testing.T) {
	m2BmDrained(t)
	busy := m2BmRequest("graph TD\n  Busy[One] --> B[Two]\n  B --> C\n  C --> D\n", false, nil)
	closed := m2BmRequest("graph TD\n  Same[One]", false, nil)
	other := m2BmRequest("graph TD\n  Other[One]\n", true, nil)
	longer := m2BmRequest("graph TD\n  Same[One] --> B[Two]\n", true, nil)
	for i, e := range []*m2BmEntry{busy, closed, other, longer} {
		select {
		case <-e.done:
		case <-time.After(30 * time.Second):
			t.Fatal("no diagram", i)
		}
		if e.overtaken || e.doc == nil {
			t.Fatal("diagram", i, "overtaken:", e.overtaken, m2BmErr)
		}
	}
}

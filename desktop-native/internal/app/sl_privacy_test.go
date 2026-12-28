package app

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type slpFakeCurtain struct {
	mu     sync.Mutex
	closed int
}

func (c *slpFakeCurtain) Close() {
	c.mu.Lock()
	c.closed++
	c.mu.Unlock()
}

func (c *slpFakeCurtain) Windows() []uint64 { return []uint64{7} }

func (c *slpFakeCurtain) closes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// slpFakeClock hands out timers the test fires by hand.
type slpFakeClock struct {
	mu     sync.Mutex
	timers []*slpFakeTimer
}

type slpFakeTimer struct {
	f       func()
	stopped bool
}

func (k *slpFakeClock) after(_ time.Duration, f func()) func() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := &slpFakeTimer{f: f}
	k.timers = append(k.timers, t)
	return func() bool {
		k.mu.Lock()
		defer k.mu.Unlock()
		was := !t.stopped
		t.stopped = true
		return was
	}
}

// expire fires the timers still running.
func (k *slpFakeClock) expire() {
	k.mu.Lock()
	var live []*slpFakeTimer
	for _, t := range k.timers {
		if !t.stopped {
			t.stopped = true
			live = append(live, t)
		}
	}
	k.mu.Unlock()
	for _, t := range live {
		t.f()
	}
}

func slpTestMgr(show slpShowFunc) (*slpMgr, *slpFakeClock) {
	m := newSlpMgr(show)
	k := &slpFakeClock{}
	m.after = k.after
	m.text = func() slpText { return slpText{Line: "l", Hint: "h"} }
	return m, k
}

func TestSlpOnHeartbeatOffAndExpiry(t *testing.T) {
	var shows []*slpFakeCurtain
	var lift func()
	m, k := slpTestMgr(func(_ slpText, dismissed func()) (slpCurtain, error) {
		c := &slpFakeCurtain{}
		shows = append(shows, c)
		lift = dismissed
		return c, nil
	})
	if r := m.set(true, 0); r.State != "on" || len(r.Windows) != 1 {
		t.Fatalf("on: %+v", r)
	}
	// The heartbeat keeps the one curtain.
	for range 3 {
		if r := m.set(true, 0); r.State != "on" {
			t.Fatalf("heartbeat: %+v", r)
		}
	}
	if len(shows) != 1 {
		t.Fatalf("shown %d times, want 1", len(shows))
	}
	// A server that stops asking takes it down.
	k.expire()
	if shows[0].closes() != 1 {
		t.Fatalf("expiry didn't close it")
	}
	if r := m.set(true, 0); r.State != "on" || len(shows) != 2 {
		t.Fatalf("after expiry: %+v, shown %d", r, len(shows))
	}
	if r := m.set(false, 0); r.State != "off" || shows[1].closes() != 1 {
		t.Fatalf("off: %+v", r)
	}
	// A dismiss of a curtain that's gone does nothing.
	lift()
	if r := m.set(true, 0); r.State != "on" {
		t.Fatalf("stale lift: %+v", r)
	}
}

func TestSlpDismissStaysUntilOff(t *testing.T) {
	var lift func()
	n := 0
	m, k := slpTestMgr(func(_ slpText, dismissed func()) (slpCurtain, error) {
		n++
		lift = dismissed
		return &slpFakeCurtain{}, nil
	})
	m.set(true, 0)
	lift()
	for range 2 {
		if r := m.set(true, 0); r.State != "dismissed" {
			t.Fatalf("after lift: %+v", r)
		}
	}
	if n != 1 {
		t.Fatalf("raised again after a lift (%d shows)", n)
	}
	// The phone turns it off and on again: back up.
	m.set(false, 0)
	if r := m.set(true, 0); r.State != "on" || n != 2 {
		t.Fatalf("re-raise: %+v (%d shows)", r, n)
	}
	// Lifted, then the session ends (no more asks): the next one starts fresh.
	lift()
	k.expire()
	if r := m.set(true, 0); r.State != "on" || n != 3 {
		t.Fatalf("after expiry: %+v (%d shows)", r, n)
	}
}

func TestSlpUnsupportedIsTriedOnce(t *testing.T) {
	n := 0
	m, _ := slpTestMgr(func(slpText, func()) (slpCurtain, error) {
		n++
		return nil, errors.New("seen by the capture")
	})
	for range 3 {
		if r := m.set(true, 0); r.State != "unsupported" || r.Error == "" {
			t.Fatalf("got %+v", r)
		}
	}
	if n != 1 {
		t.Fatalf("tried %d times, want 1", n)
	}
	m.set(false, 0)
	m.set(true, 0)
	if n != 2 {
		t.Fatalf("not tried again after off (%d)", n)
	}
	if r := newSlpMgr(nil).set(true, 0); r.State != "unsupported" {
		t.Fatalf("no platform: %+v", r)
	}
}

func TestSlpOffWhileShowing(t *testing.T) {
	c := &slpFakeCurtain{}
	var m *slpMgr
	m, _ = slpTestMgr(func(slpText, func()) (slpCurtain, error) {
		// The off arrives while it comes up; so does a heartbeat.
		if r := m.set(true, 0); r.State != "on" {
			t.Errorf("heartbeat while showing: %+v", r)
		}
		m.set(false, 0)
		return c, nil
	})
	if r := m.set(true, 0); r.State != "off" {
		t.Fatalf("got %+v", r)
	}
	deadline := time.Now().Add(time.Second)
	for c.closes() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c.closes() != 1 {
		t.Fatal("the curtain that came up after the off wasn't closed")
	}
}

func TestSlpLockedIsTriedAgain(t *testing.T) {
	n := 0
	m, _ := slpTestMgr(func(slpText, func()) (slpCurtain, error) {
		n++
		if n == 1 {
			return nil, errSlpLater
		}
		return &slpFakeCurtain{}, nil
	})
	if r := m.set(true, 0); r.State != "off" {
		t.Fatalf("locked: %+v", r)
	}
	if r := m.set(true, 0); r.State != "on" || n != 2 {
		t.Fatalf("unlocked: %+v (%d tries)", r, n)
	}
}

// The Windows curtain can only be tried on Windows (TestSlpLive), so this
// keeps the one order it depends on: a layered window without attributes
// has no surface, SetWindowDisplayAffinity fails on it, and the curtain
// never came up on any PC (Discord: SayaGoodBye).
func TestSlpWindowsAttributesBeforeAffinity(t *testing.T) {
	src, err := os.ReadFile("sl_privacy_windows.go")
	if err != nil {
		t.Skip(err) // a test binary run away from its source
	}
	_, create, ok := strings.Cut(string(src), "func (c *slpWin) create() error {")
	if !ok {
		t.Fatal("create() is gone")
	}
	create, _, _ = strings.Cut(create, "\n}\n")
	made := strings.Index(create, "slpCreateWindowExW.Call(")
	attrs := strings.Index(create, "slpSetLayeredWindowAttrs.Call(")
	affinity := strings.Index(create, "slpSetWindowDisplayAffinity.Call(")
	shown := strings.Index(create, "slpSetWindowPos.Call(")
	if made < 0 || !(made < attrs && attrs < affinity && affinity < shown) {
		t.Fatalf("want created, attributes, affinity, shown; got %d, %d, %d, %d", made, attrs, affinity, shown)
	}
}

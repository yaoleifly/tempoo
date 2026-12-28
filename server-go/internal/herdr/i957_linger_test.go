package herdr

import (
	"fmt"
	"testing"
	"time"
)

// TestI957PhoneHoldOutlivesItsSocket: a phone whose relay link dropped
// comes back on a new socket to the pane still at its size. Its hold
// used to let go at the drop and be asked for again on the new socket, so
// the pane went wide and narrow again and the agent drew its whole screen
// twice under the reader (yetone/alma-releases#957).
func TestI957PhoneHoldOutlivesItsSocket(t *testing.T) {
	const pane = "hc:t1"
	var made []*hpHold
	var timers []func()
	stopped := 0
	r := &Runtime{Use: &PaneUse{Now: func() float64 { return 1000 }}}
	r.screenCall = func(method string, params any, _ time.Duration) (any, error) {
		return scrParse(`{"read":{"text":"$ "}}`), nil
	}
	r.coreHold = func(terminal string, cols, rows int) ScreenHold {
		h := &hpHold{}
		h.Resize(cols, rows)
		made = append(made, h)
		return h
	}
	r.holdAfter = func(d time.Duration, f func()) func() bool {
		if d != LeaveGrace {
			t.Errorf("lingers %v", d)
		}
		timers = append(timers, f)
		return func() bool { stopped++; return true }
	}
	s := &Service{Runtime: r}
	open := func() *ScreenView {
		v, closed := s.OpenScreen(pane, false, &scrConn{})
		if closed != nil {
			t.Fatal(closed)
		}
		return v
	}

	// The phone's own hold: the link drops and the phone is back.
	v := open()
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	v.Close()
	if made[0].closed != 0 || len(timers) != 1 {
		t.Fatal("let go at the drop", made[0].closed, len(timers))
	}
	v = open()
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	if len(made) != 1 || made[0].closed != 0 || made[0].last() != "60x18" || stopped != 1 {
		t.Fatal("not taken again", len(made), made[0].closed, made[0].sizes, stopped)
	}
	timers[0]() // the first grace ends: the hold is no longer its
	if made[0].closed != 0 {
		t.Fatal("a stale grace let go")
	}
	// Gone for good: its hold lets go once the grace ends.
	v.Close()
	timers[1]()
	if made[0].closed != 1 {
		t.Fatal("kept", made[0].closed)
	}

	// A desktop view's parked hold the phone took: back to the desktop's
	// size and parked again, once the phone has not come back.
	v = open()
	v.Message(`{"type":"size","cols":140,"rows":41}`)
	v.Close()
	if r.parked().Size() != 1 || len(timers) != 2 {
		t.Fatal("a desktop view's hold lingers", r.parked().Size(), len(timers))
	}
	v = open()
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	v.Close()
	if made[1].last() != "60x18" || r.parked().Size() != 0 {
		t.Fatal(made[1].sizes, r.parked().Size())
	}
	// A desktop view opening meanwhile takes it, and keeps its own size
	// when it closes.
	v = open()
	v.Message(`{"type":"size","cols":132,"rows":41}`)
	if len(made) != 2 || made[1].last() != "132x41" {
		t.Fatal(len(made), made[1].sizes)
	}
	v.Close()
	if r.parked().Size() != 1 || made[1].closed != 0 {
		t.Fatal(r.parked().Size(), made[1].closed)
	}
	v = open()
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	v.Close()
	timers[len(timers)-1]()
	if made[1].last() != "132x41" || r.parked().Size() != 1 || made[1].closed != 0 || len(made) != 2 {
		t.Fatal(made[1].sizes, r.parked().Size(), made[1].closed, len(made))
	}

	// The keyboard went before the drop: given back at once, as before.
	v = open()
	v.Message(`{"type":"size","cols":60,"rows":18,"typing":true}`)
	v.Message(`{"type":"release"}`)
	n := len(timers)
	v.Close()
	if len(timers) != n || made[1].last() != "132x41" || r.parked().Size() != 1 {
		t.Fatal("released hold lingers", len(timers)-n, made[1].sizes)
	}
	if fmt.Sprint(len(r.lingering)) != "0" {
		t.Fatal(r.lingering)
	}
}

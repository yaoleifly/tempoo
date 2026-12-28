package screenlive

import (
	"testing"
	"time"
)

// awakeRig counts how often the display was held and let go.
func awakeRig(t *testing.T) (r *rig, held, released *int) {
	r = newRig(t, twoDisplays)
	held, released = new(int), new(int)
	r.hub.d.KeepDisplayOn = func() func() {
		*held++
		return func() { *released++ }
	}
	return r, held, released
}

// The display used to go off while the phone only read, and the lock screen
// came up over the page (Discord: KzofWs).
func TestTheDisplayStaysOnWhileAPhoneLooks(t *testing.T) {
	r, held, released := awakeRig(t)
	a := r.hub.Open(r.conn, Options{})
	b := r.hub.Open(&fakeConn{}, Options{})
	if *held != 1 {
		t.Fatalf("held %d times for two sockets", *held)
	}
	a.Close()
	r.clock.advance(relockGrace + time.Second)
	if *released != 0 {
		t.Fatal("let go under a watching phone")
	}
	b.Close()
	r.clock.advance(relockGrace - time.Second)
	if *released != 0 {
		t.Fatal("let go before the phone could come back")
	}
	r.clock.advance(time.Second)
	if *released != 1 {
		t.Fatalf("released %d times", *released)
	}
	// Opened again, it is held again.
	c := r.hub.Open(&fakeConn{}, Options{})
	if *held != 2 {
		t.Fatalf("held %d times", *held)
	}
	c.Close()
	r.clock.advance(relockGrace)
	if *released != 2 {
		t.Fatalf("released %d times", *released)
	}
}

func TestTheDisplayIsHeldThroughAReconnect(t *testing.T) {
	r, held, released := awakeRig(t)
	r.hub.Open(r.conn, Options{}).Close()
	r.clock.advance(5 * time.Second)
	b := r.hub.Open(&fakeConn{}, Options{})
	r.clock.advance(relockGrace + time.Second)
	if *held != 1 || *released != 0 {
		t.Fatalf("held %d, released %d", *held, *released)
	}
	b.mu.Lock()
	b.leaving = true // the phone said it goes
	b.mu.Unlock()
	b.Close()
	r.clock.advance(0)
	if *released != 1 {
		t.Fatal("still held after the phone left")
	}
}

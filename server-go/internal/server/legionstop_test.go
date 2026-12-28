package server

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Esc goes out again only while the agent still works: a second one at an
// agent at rest opens Claude Code's rewind menu.
func TestEscTurn(t *testing.T) {
	looks := []time.Duration{time.Millisecond, time.Millisecond}
	for _, c := range []struct {
		works []bool // what each look sees
		want  int
	}{{[]bool{false}, 1}, {[]bool{true, false}, 2}, {[]bool{true, true}, 3}} {
		n, look := 0, 0
		err := escTurn(context.Background(), looks, func() error { n++; return nil }, func() bool { look++; return c.works[look-1] })
		if err != nil || n != c.want {
			t.Errorf("%v: %d Esc, want %d (%v)", c.works, n, c.want, err)
		}
	}
	gone := errors.New("the terminal is gone")
	if err := escTurn(context.Background(), looks, func() error { return gone }, func() bool { t.Error("looked"); return true }); err != gone {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := escTurn(ctx, []time.Duration{time.Minute}, func() error { return nil }, func() bool { return true }); err == nil {
		t.Fatal("kept waiting")
	}
}

//go:build e2e

package app

import (
	"testing"
	"time"
)

// TestE2EHdcReplies: after a finished turn the composer offers Claude
// Code's own suggestion in the box itself (Tab puts it in), and the replies
// the host's tool model wrote over it, side by side in one row.
func TestE2EHdcReplies(t *testing.T) {
	t.Cleanup(func() { hdcFakeReplies = "" })
	hdcFakeReplies = `{"replies":["Commit and push it","Run the full suite on mac1"],"made":true}`
	for _, dark := range []bool{false, true} {
		e := hdcE2ESetup(t, dark)
		tt := e.tt
		e.cur = "p2"
		tt.Frame()
		e.until(t, "reply chips", func() bool {
			return e.offers("Run the tests") && tt.HasText("Commit and push it") && tt.HasText("Run the full suite on mac1")
		})
		tt.Move(640, 5)
		e.idle(1200 * time.Millisecond)
		shot(t, tt, "replies-"+map[bool]string{false: "light", true: "dark"}[dark])
		r1, r2 := e.find(t, "Commit and push it"), e.find(t, "Run the full suite on mac1")
		if r1.X >= r2.X || r1.Y != r2.Y {
			t.Fatalf("chips not one row: %+v %+v", r1, r2)
		}
		if tt.HasText("Run the tests") {
			t.Fatal("the box's suggestion is a chip as well")
		}
		e.a.Close()
	}
}

//go:build windows

package d3d11

import "testing"

// A window that comes back to the front draws a whole frame into each buffer
// of its swap chain, then only what changed again.
func TestRefreshDrawsThreeFramesWhole(t *testing.T) {
	r := Renderer{ctx1: 1}
	r.presented(false)
	if !r.held {
		t.Fatal("the frame after one that was shown draws whole")
	}
	r.Refresh()
	for i := range 3 {
		if r.held {
			t.Fatalf("frame %d after Refresh draws only what changed", i+1)
		}
		r.presented(false)
	}
	if !r.held {
		t.Fatal("the fourth frame after Refresh still draws whole")
	}
	r.presented(true)
	if r.held {
		t.Fatal("the frame after one that showed nowhere draws only what changed")
	}
}

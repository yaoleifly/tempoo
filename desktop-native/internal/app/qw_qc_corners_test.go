package app

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestQwQcRootRadiusFollowsWindowRadius(t *testing.T) {
	oldMajor, oldSys, oldLarge := n1MacMajor, n1SystemRadius, n1LargeCorners
	defer func() {
		n1MacMajor, n1SystemRadius, n1LargeCorners = oldMajor, oldSys, oldLarge
	}()

	cases := []struct {
		name  string
		major int
		sys   int
		large bool
		want  float32
	}{
		{name: "macOS 15", major: 15, sys: 0, large: false, want: 10},
		{name: "macOS 27", major: 27, sys: 16, large: false, want: 16},
		{name: "macOS 26", major: 26, sys: 26, large: false, want: 26},
		{name: "macOS 27 largeWindowCorners", major: 27, sys: 16, large: true, want: 26},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n1MacMajor = func() int { return tc.major }
			n1SystemRadius = tc.sys
			n1LargeCorners = tc.large

			want := tc.want
			if runtime.GOOS != "darwin" {
				want = 0
			}
			if got := qwQcRootRadius(); got != want {
				t.Errorf("qwQcRootRadius() = %v, want %v", got, want)
			}
		})
	}
}

func TestQwQcViewClipsRootToWindowRadius(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Quick Chat root corner radius is macOS-only")
	}
	oldMajor, oldSys, oldLarge := n1MacMajor, n1SystemRadius, n1LargeCorners
	defer func() {
		n1MacMajor, n1SystemRadius, n1LargeCorners = oldMajor, oldSys, oldLarge
	}()

	child := New()
	child.qw.quick = true
	child.sidebarShown = false
	tt := ui.NewTester(child.qwQcView, 600, 400)

	cases := []struct {
		name      string
		major     int
		sys       int
		large     bool
		outsideXY int // pixel (x, x) and (x, h-1-x) must be clipped out (alpha == 0)
		insideXY  int // pixel (x, x) and (x, h-1-x) must be painted (alpha > 0)
	}{
		{name: "macOS 15 (10px)", major: 15, sys: 0, large: false, outsideXY: 1, insideXY: 4},
		{name: "macOS 27 (16px)", major: 27, sys: 16, large: false, outsideXY: 3, insideXY: 6},
		{name: "macOS 26 (26px)", major: 26, sys: 26, large: false, outsideXY: 6, insideXY: 10},
		{name: "macOS 27 largeWindowCorners (26px)", major: 27, sys: 16, large: true, outsideXY: 6, insideXY: 10},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n1MacMajor = func() int { return tc.major }
			n1SystemRadius = tc.sys
			n1LargeCorners = tc.large

			tt.Frame()
			img := tt.Image()
			if img == nil {
				t.Fatal("rendered image is nil")
			}
			h := img.Bounds().Dy()
			outside := img.RGBAAt(0, 0)
			if interior := img.RGBAAt(300, 10); interior == outside {
				t.Fatalf("root interior color %v matches clipped corner %v", interior, outside)
			}

			for _, pt := range [][2]int{{tc.outsideXY, tc.outsideXY}, {tc.outsideXY, h - 1 - tc.outsideXY}} {
				if got := img.RGBAAt(pt[0], pt[1]); got != outside {
					t.Errorf("pixel (%d,%d) = %v, want outside color %v (outside %vpx corner)", pt[0], pt[1], got, outside, qwQcRootRadius())
				}
			}
			for _, pt := range [][2]int{{tc.insideXY, tc.insideXY}, {tc.insideXY, h - 1 - tc.insideXY}} {
				if got := img.RGBAAt(pt[0], pt[1]); got == outside {
					t.Errorf("pixel (%d,%d) = %v, want painted pixel != %v (inside %vpx corner)", pt[0], pt[1], got, outside, qwQcRootRadius())
				}
			}
		})
	}
}

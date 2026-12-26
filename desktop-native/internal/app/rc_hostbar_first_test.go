package app

import (
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// Tempoo: keep the sidebar quiet on single-Mac setups (hide the host bar
// until at least one remote computer is remembered or active).
func TestRcHostBarHiddenUntilRemoteExists(t *testing.T) {
	a, _ := liveApp()
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	name := hdsHostName(nil)
	if _, ok := tt.Find(name); ok {
		t.Fatalf("expected single-Mac sidebar to hide %q host bar by default", name)
	}
	if dir := os.Getenv("ALMA_E2E_SHOTS"); dir != "" {
		if f, err := os.Create(dir + "/rc-hostbar-first.png"); err == nil {
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
	}
}

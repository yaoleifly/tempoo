package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestLegionFolderBrowserMountsOnce(t *testing.T) {
	placements := []string{"front remote", "remote sidebar", "Legion only"}
	if webBuild {
		placements = append(placements, "web server")
	}
	for _, placement := range placements {
		t.Run(placement, func(t *testing.T) {
			t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
			root, remote := New(), New()
			t.Cleanup(root.cancel)
			t.Cleanup(remote.cancel)
			remote.rc.parent, remote.rc.host = root, "remote"
			root.rc.kids = map[string]*App{"remote": remote}

			front, target := root, remote
			switch placement {
			case "front remote":
				front = remote
			case "remote sidebar":
				root.rc.sel = "remote"
				root.hds.sideHold = hdsHoldAlma
				root.settingsTree = map[string]any{"general": map[string]any{"autoSwitchSidebar": false}}
			case "web server":
				target = root
			}
			front.cvEnter(lgRoute)
			if front != target {
				front.lgUseHost("remote")
			}
			if placement == "remote sidebar" && front.rcSideKid() != target {
				t.Fatal("expected the remote Alma sidebar beside Legion")
			}

			target.rcPickDir(nil, nil)
			p := theme.Light()
			tt := ui.NewTester(func(c *ui.Context) {
				front.lgPage(c, p)
				front.rcSideOverlays(c, p)
				front.rcOverlays(c, p)
			}, 900, 900)
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
			if !tt.HasText("Choose a folder") {
				t.Fatal("folder browser did not render")
			}
		})
	}
}

//go:build linux && (amd64 || arm64)

package linux

import (
	"strings"
	"testing"
)

// TestTrayIconName: the icon's file name must not let KDE's KIconLoader read
// it as a theme icon name. KIconLoader drops "-suffix" parts of a name it
// cannot find looking for one in the system themes, so the old "icon-1" was
// read as the theme's "icon" (an empty placeholder in hicolor/apps on
// CachyOS): the tray slot stayed blank. No hyphens, and a new name per
// revision so the indicator host reloads the icon.
func TestTrayIconName(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range [][3]int{
		{1800, 1, 1},
		{1800, 1, 2},
		{1800, 2, 1},
		{2200, 1, 1},
	} {
		got := trayIconName(c[0], c[1], c[2])
		if strings.Contains(got, "-") {
			t.Errorf("trayIconName(%d, %d, %d) = %q, the name must not contain '-' (KIconLoader strips it as a theme icon suffix)", c[0], c[1], c[2], got)
		}
		if seen[got] {
			t.Errorf("trayIconName(%d, %d, %d) = %q, repeated", c[0], c[1], c[2], got)
		}
		seen[got] = true
	}
}

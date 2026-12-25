package app

import (
	"strings"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// The installed-apps picker reads this computer itself when the server
// cannot: the Go server always answers { supported: false } (it has no
// Electron to list apps and draw their icons with), so after the move from
// Electron the project card's "Choose from installed apps" was gone (Been).
// mygo's Shell lists the apps (macOS: the .app bundles; Windows: the Start
// menu's All apps; Linux: the desktop entries) and draws their icons.

// pjAppsClutter is installed-apps.ts's filter: uninstallers and help links
// are Start menu clutter, not apps.
var pjAppsClutter = lazyre.New(`(?i)uninstall|卸载|アンインストール|readme|help$`)

func pjLocalApps() ([]api.PjInstalledApp, error) {
	found, err := mygo.Shell.InstalledApps()
	if err != nil {
		return nil, err
	}
	return pjFilterApps(found), nil
}

func pjFilterApps(found []mygo.InstalledApp) []api.PjInstalledApp {
	out := make([]api.PjInstalledApp, 0, len(found))
	seen := map[string]bool{}
	for _, ap := range found {
		name := strings.TrimSpace(ap.Name)
		if name == "" || ap.Path == "" || pjAppsClutter.MatchString(name) || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		out = append(out, api.PjInstalledApp{Name: name, Path: ap.Path})
	}
	return out
}

// pjLocalAppIcon is an app's icon as a 64px PNG (ICON_PX in installed-apps.ts).
func pjLocalAppIcon(path string) ([]byte, error) {
	return mygo.Shell.FileIcon(path, 64)
}

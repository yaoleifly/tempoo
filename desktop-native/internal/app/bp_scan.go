package app

// Profile discovery for "Reuse a browser login" (chromeProfileImporter.ts's
// listImportableProfiles). It runs here, in the app, because the cookies
// are read here too (bpReadChromiumCookies): asking the server listed the
// browsers of whatever computer the server runs on, which is not this one
// when Alma is connected to a remote or cloud server. Where each browser
// keeps its profiles is per platform (bpCatalog in bp_profiles_*.go).

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// bpBrowser is one Chromium-family browser: its source id, app name, the
// user data directories it may use under the home folder (the first one
// that exists is read), and on Linux the commands that say it is installed.
type bpBrowser struct {
	Source string
	App    string
	Dirs   []string
	Bins   []string
}

var bpProfileDir = lazyre.New(`^Profile \d+$`)

func bpHasCookies(profile string) bool {
	for _, p := range []string{filepath.Join(profile, "Network", "Cookies"), filepath.Join(profile, "Cookies")} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

// bpMissing is a browser on this computer the scan found nothing to import
// from, and why: the popover says so, rather than leaving it out without
// a word.
type bpMissing struct {
	AppName string
	Why     bpMissingWhy
}

type bpMissingWhy int

const (
	bpNeverOpened bpMissingWhy = iota // installed, no profile data yet
	bpUnreadable                      // its profile data can't be read
	bpNoCookies                       // profiles, none with a cookie database
)

// bpListProfiles lists the Chromium-family profiles under home that have a
// cookie database, in catalog order, Default before Profile 1, 2, ….
func bpListProfiles(home string) []api.BpProfile {
	out, _ := bpScanProfiles(home, func(string) bool { return false })
	return out
}

// bpScanProfiles is bpListProfiles, and the browsers that are on this
// computer (installed says which apps are) but have no profile to import
// from.
func bpScanProfiles(home string, installed func(app string) bool) ([]api.BpProfile, []bpMissing) {
	out, missing := bpScan(home, bpCatalog, installed)
	extra, extraMissing := bpScanExtraProfiles(home, installed)
	return append(out, extra...), append(missing, extraMissing...)
}

// bpRoot is the first of the browser's user data directories that exists.
func bpRoot(home string, e bpBrowser) (string, bool) {
	for _, d := range e.Dirs {
		root := filepath.Join(home, filepath.FromSlash(d))
		if st, err := os.Stat(root); err == nil && st.IsDir() {
			return root, true
		}
	}
	return "", false
}

func bpScan(home string, catalog []bpBrowser, installed func(app string) bool) ([]api.BpProfile, []bpMissing) {
	out := []api.BpProfile{}
	var missing []bpMissing
	for _, e := range catalog {
		root, ok := bpRoot(home, e)
		if !ok {
			if installed(e.App) {
				missing = append(missing, bpMissing{e.App, bpNeverOpened})
			}
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, "Local State"))
		if errors.Is(err, fs.ErrNotExist) {
			raw, err = nil, nil // no Local State, profile directories all the same
		}
		if err != nil {
			// Unreadable, as chromeProfileImporter.ts: the profile
			// directories are still listed, only without their names.
			log.Printf("browser profiles: %s: %v", e.App, err)
		}
		var ls struct {
			Profile struct {
				InfoCache map[string]struct {
					Name     string `json:"name"`
					UserName string `json:"user_name"`
					GaiaName string `json:"gaia_name"`
				} `json:"info_cache"`
			} `json:"profile"`
		}
		_ = json.Unmarshal(raw, &ls) // a corrupt Local State still lists the directories
		dirs := map[string]bool{}
		for d := range ls.Profile.InfoCache {
			dirs[d] = true
		}
		ents, err := os.ReadDir(root)
		if err != nil {
			log.Printf("browser profiles: %s: %v", e.App, err)
			missing = append(missing, bpMissing{e.App, bpUnreadable})
			continue
		}
		for _, d := range ents {
			if d.IsDir() && (d.Name() == "Default" || bpProfileDir.MatchString(d.Name())) {
				dirs[d.Name()] = true
			}
		}
		found := false
		names := make([]string, 0, len(dirs))
		for d := range dirs {
			names = append(names, d)
		}
		sort.Slice(names, func(i, j int) bool { return bpDirLess(names[i], names[j]) })
		for _, d := range names {
			p := filepath.Join(root, d)
			if !bpHasCookies(p) {
				continue
			}
			found = true
			info := ls.Profile.InfoCache[d]
			name := info.Name
			if name == "" {
				name = d
			}
			out = append(out, api.BpProfile{
				ID: e.Source + ":" + d, Source: e.Source, AppName: e.App,
				ProfileName: name, ProfileDirectoryName: d, ProfilePath: p, RootPath: root,
				HasCookies: true, GaiaName: info.GaiaName, UserName: info.UserName,
			})
		}
		if !found {
			log.Printf("browser profiles: %s: no profile with a cookie database under %s", e.App, root)
			missing = append(missing, bpMissing{e.App, bpNoCookies})
		}
	}
	return out, missing
}

// bpDirLess orders Default first, then Profile N by number, then the rest by name.
func bpDirLess(a, b string) bool {
	rank := func(s string) (int, int) {
		if s == "Default" {
			return 0, 0
		}
		var n int
		if bpProfileDir.MatchString(s) {
			for _, c := range s[len("Profile "):] {
				n = n*10 + int(c-'0')
			}
			return 1, n
		}
		return 2, 0
	}
	ra, na := rank(a)
	rb, nb := rank(b)
	if ra != rb {
		return ra < rb
	}
	if na != nb {
		return na < nb
	}
	return a < b
}

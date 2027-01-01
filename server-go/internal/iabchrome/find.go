package iabchrome

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// Alma's own settings for this browser, read from the server's environment.
const (
	EnvOn        = "ALMA_SERVER_BROWSER"     // 0: no browser on the server
	EnvPath      = "ALMA_BROWSER_PATH"       // the browser to run
	EnvNoSandbox = "ALMA_BROWSER_NO_SANDBOX" // 1: run it without its own sandbox
)

const installHint = "Install one on the server (Google Chrome's .deb or .rpm, your system's chromium package, or `npx playwright install --with-deps chromium`); no restart is needed. One in an unusual place is named in " + EnvPath + "."

var pathNames = []string{
	"google-chrome-stable", "google-chrome", "chromium", "chromium-browser", "chrome",
	"microsoft-edge-stable", "microsoft-edge", "brave-browser",
}

var macApps = []string{
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	"/Applications/Chromium.app/Contents/MacOS/Chromium",
	"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
}

func runnable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// findBrowser is the Chromium to run: the one the owner named, else one
// that is installed, else Playwright's. "" when there is none.
func findBrowser(env func(string) string) string {
	if p := strings.TrimSpace(env(EnvPath)); p != "" {
		if runnable(p) {
			return p
		}
		return ""
	}
	snap := ""
	dirs := append(filepath.SplitList(env("PATH")), "/usr/local/bin", "/usr/bin", "/opt/google/chrome", "/snap/bin")
	for _, name := range pathNames {
		for _, d := range dirs {
			if d == "" {
				continue
			}
			p := filepath.Join(d, name)
			if !runnable(p) {
				continue
			}
			if isSnap(p) {
				if snap == "" {
					snap = p
				}
				continue // a plain one first: a snap can keep its profile only in ~/snap
			}
			return p
		}
	}
	if runtime.GOOS == "darwin" {
		for _, p := range macApps {
			if runnable(p) {
				return p
			}
		}
	}
	if p := playwrightBrowser(env); p != "" {
		return p
	}
	return snap
}

// isSnap: the program itself, or Ubuntu's chromium-browser script that only
// starts the snap.
func isSnap(p string) bool {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		if strings.HasPrefix(p, "/snap/") || strings.HasPrefix(r, "/snap/") || filepath.Base(r) == "snap" {
			return true
		}
		if st, err := os.Stat(r); err == nil && st.Size() < 64<<10 {
			if b, err := os.ReadFile(r); err == nil && strings.HasPrefix(string(b), "#!") && strings.Contains(string(b), "/snap/bin/chromium") {
				return true
			}
		}
	}
	return false
}

// playwrightBrowser is the newest Chromium `npx playwright install` put on
// this computer.
func playwrightBrowser(env func(string) string) string {
	root := env("PLAYWRIGHT_BROWSERS_PATH")
	if root == "" || root == "0" {
		home := env("HOME")
		if home == "" {
			return ""
		}
		root = filepath.Join(home, ".cache", "ms-playwright")
		if runtime.GOOS == "darwin" {
			root = filepath.Join(home, "Library", "Caches", "ms-playwright")
		}
	}
	type build struct {
		n   int
		dir string
	}
	var builds []build
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if v, ok := strings.CutPrefix(e.Name(), "chromium-"); ok {
			n, _ := strconv.Atoi(v)
			builds = append(builds, build{n, filepath.Join(root, e.Name())})
		}
	}
	sort.Slice(builds, func(i, j int) bool { return builds[i].n > builds[j].n })
	for _, b := range builds {
		for _, pat := range []string{
			"chrome-linux*/chrome",
			"chrome-mac*/*.app/Contents/MacOS/*",
		} {
			hits, _ := filepath.Glob(filepath.Join(b.dir, pat))
			for _, p := range hits {
				if runnable(p) {
					return p
				}
			}
		}
	}
	return ""
}

// inContainer: Docker, Podman and the like, where Chromium's own sandbox
// usually can't be set up and the container is the wall.
func inContainer(env func(string) string) bool {
	if env("container") != "" || env("KUBERNETES_SERVICE_HOST") != "" {
		return true
	}
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

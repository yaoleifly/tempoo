package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// The App Icon choice outside the running process: syncBundleIcon
// (electron/services/bundleIcon.ts) writes it onto the macOS .app bundle so
// Launchpad / Finder / a quit Dock tile match, and syncDesktopEntryIcon
// (linuxDesktopIcon.ts) points an AppImage's user .desktop entries at it.

// appIconFile copies the chosen portrait's PNG into the data dir (an
// AppImage's resources vanish at quit) and returns its path, or "" for the
// default icon.
func appIconFile(key string) string {
	if key != "alt1" {
		return ""
	}
	dir := filepath.Join(filepath.Dir(recentPath()), "app-icon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	p := filepath.Join(dir, "alma-alt1.png")
	if b, err := os.ReadFile(p); err == nil && string(b) == string(menusIconAlt1) {
		return p
	}
	if os.WriteFile(p, menusIconAlt1, 0o644) != nil {
		return ""
	}
	return p
}

// appIconSync is syncBundleIcon(force) + syncDesktopEntryIcon for key.
func appIconSync(key string, force bool) {
	appIconSyncOS(key, force) // app_icon_sync_{darwin,other}.go
	if runtime.GOOS != "linux" {
		return
	}
	icon, user := appIconFile(key), appUserApplicationsDir()
	// The user's own entries that run this app: an AppImage's, or the one
	// the install script wrote for an unpacked zip.
	n := appIconSyncDesktop(appIconLaunchPaths(), icon, user)
	// A deb / rpm / pacman install's entry is under /usr/share, which the
	// app cannot write: a user entry of the same name shadows it for
	// launchers, docks and bars (the window's app_id is that name), so the
	// chosen icon reaches the system too (Discord: Alex, Omarchy).
	if exe := appIconExe(); exe != "" && appIconSyncShadow(filepath.Base(exe), icon, user, appSystemApplicationsDirs(), func(cmd string) bool { return appIconRunsExe(cmd, exe) }) {
		n++
	}
	if n > 0 {
		fmt.Fprintf(os.Stderr, "[AppIcon] Updated %d desktop entries\n", n)
	}
}

// appIconExe is the running executable through symlinks, "" if unknown.
func appIconExe() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return exe
}

// appIconLaunchPaths are the paths a user entry runs this app by.
func appIconLaunchPaths() []string {
	var paths []string
	add := func(p string) {
		if p == "" {
			return
		}
		paths = append(paths, p)
		if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
			paths = append(paths, r)
		}
	}
	add(os.Getenv("APPIMAGE"))
	if exe, err := os.Executable(); err == nil {
		add(exe)
	}
	return paths
}

// appSystemApplicationsDirs are $XDG_DATA_DIRS' applications folders.
func appSystemApplicationsDirs() []string {
	d := strings.TrimSpace(os.Getenv("XDG_DATA_DIRS"))
	if d == "" {
		d = "/usr/local/share:/usr/share"
	}
	var out []string
	for _, p := range strings.Split(d, ":") {
		if p != "" {
			out = append(out, filepath.Join(p, "applications"))
		}
	}
	return out
}

// appIconExecProgram is the program of an Exec value: its first word,
// unquoted.
func appIconExecProgram(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if strings.HasPrefix(cmd, `"`) {
		var b strings.Builder
		for i := 1; i < len(cmd); i++ {
			switch c := cmd[i]; {
			case c == '\\' && i+1 < len(cmd):
				i++
				b.WriteByte(cmd[i])
			case c == '"':
				return b.String()
			default:
				b.WriteByte(c)
			}
		}
		return b.String()
	}
	if i := strings.IndexAny(cmd, " \t"); i >= 0 {
		return cmd[:i]
	}
	return cmd
}

// appIconRunsExe reports whether an Exec value runs exe (resolved), by
// path or by a name on $PATH (a package's /usr/bin/alma link).
func appIconRunsExe(cmd, exe string) bool {
	prog := appIconExecProgram(cmd)
	if prog == "" {
		return false
	}
	if !strings.Contains(prog, "/") {
		p, err := exec.LookPath(prog)
		if err != nil {
			return false
		}
		prog = p
	}
	if r, err := filepath.EvalSymlinks(prog); err == nil {
		prog = r
	}
	return prog == exe
}

const appIconShadowKey = "X-Alma-Icon-Shadow"

// appIconSyncShadow keeps userDir/<name>.desktop, a copy of the system
// entry of that name (the first of sysDirs that runs this app) with icon,
// marked as ours; icon "" removes it. A user entry that is not ours is
// left alone (appIconSyncDesktop handles the ones that run the app).
// It reports whether anything changed.
func appIconSyncShadow(name, icon, userDir string, sysDirs []string, runsApp func(cmd string) bool) bool {
	file := filepath.Join(userDir, name+".desktop")
	cur, err := os.ReadFile(file)
	ours := err == nil && appIconIsShadow(string(cur))
	if err == nil && !ours {
		return false
	}
	if icon == "" {
		return ours && os.Remove(file) == nil
	}
	var src string
	for _, d := range sysDirs {
		b, err := os.ReadFile(filepath.Join(d, name+".desktop"))
		if err == nil && runsApp(appDesktopExec(string(b))) {
			src = string(b)
			break
		}
	}
	if src == "" {
		return ours && os.Remove(file) == nil // the package is gone
	}
	next, ok := appDesktopRewrite(src, icon, false)
	if !ok {
		return false
	}
	lines := strings.Split(next, "\n")
	s, e, _ := appDesktopRange(lines)
	group := appDesktopAppend(lines[s:e], appIconShadowKey+"=true")
	next = strings.Join(append(append(append([]string{}, lines[:s]...), group...), lines[e:]...), "\n")
	if ours && string(cur) == next {
		return false
	}
	if os.MkdirAll(userDir, 0o755) != nil {
		return false
	}
	return os.WriteFile(file, []byte(next), 0o644) == nil
}

func appIconIsShadow(content string) bool {
	lines := strings.Split(content, "\n")
	s, e, ok := appDesktopRange(lines)
	if !ok {
		return false
	}
	for _, l := range lines[s:e] {
		if appDesktopIsKey(l, appIconShadowKey) {
			return true
		}
	}
	return false
}

// appDesktopExec is the Exec value of the [Desktop Entry] group.
func appDesktopExec(content string) string {
	lines := strings.Split(content, "\n")
	s, e, ok := appDesktopRange(lines)
	if !ok {
		return ""
	}
	for _, l := range lines[s:e] {
		if appDesktopIsKey(l, "Exec") {
			return appDesktopValue(l)
		}
	}
	return ""
}

// appIconBundleStamp is "<build>:<icon>": an update replaces the bundle
// (and the executable), which can keep the Icon\r marker while
// LaunchServices re-registers the default icon.
func appIconBundleStamp(key string) string {
	name := "alma"
	if key == "alt1" {
		name = "alma-alt1"
	}
	build := "0"
	if exe, err := os.Executable(); err == nil {
		if st, err := os.Stat(exe); err == nil {
			build = fmt.Sprint(st.ModTime().Unix(), "-", st.Size())
		}
	}
	return build + ":" + name
}

func appIconStampPath() string {
	return filepath.Join(filepath.Dir(recentPath()), "bundle-icon.json")
}

// appIconBundleNeedsApply is syncBundleIcon's non-forced check.
func appIconBundleNeedsApply(custom, hasMarker bool, applied, stamp string) bool {
	if !custom && !hasMarker {
		return false
	}
	return applied != stamp || custom != hasMarker
}

var appIconBundleDelay = 10 * time.Second

// ---- Linux AppImage .desktop entries (linuxDesktopIcon.ts) ----

const appIconOriginalKey = "X-Alma-Original-Icon"

func appUserApplicationsDir() string {
	if d := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); d != "" {
		return filepath.Join(d, "applications")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "share", "applications")
}

var appDesktopGroup = lazyre.New(`^\s*\[.*\]\s*$`)

func appDesktopRange(lines []string) (int, int, bool) {
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "[Desktop Entry]" {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, 0, false
	}
	end := start + 1
	for end < len(lines) && !appDesktopGroup.MatchString(lines[end]) {
		end++
	}
	return start + 1, end, true
}

func appDesktopIsKey(l, k string) bool { return strings.HasPrefix(strings.TrimLeft(l, " \t"), k+"=") }
func appDesktopValue(l string) string  { return strings.TrimSpace(l[strings.Index(l, "=")+1:]) }

// appDesktopLaunches is desktopEntryLaunches.
func appDesktopLaunches(content string, paths []string) bool {
	lines := strings.Split(content, "\n")
	s, e, ok := appDesktopRange(lines)
	if !ok {
		return false
	}
	for _, l := range lines[s:e] {
		if !appDesktopIsKey(l, "Exec") {
			continue
		}
		cmd := appDesktopValue(l)
		for _, p := range paths {
			at := strings.Index(cmd, p)
			if at < 0 {
				continue
			}
			if n := at + len(p); n == len(cmd) || strings.ContainsRune(" \"'", rune(cmd[n])) {
				return true
			}
		}
		return false
	}
	return false
}

func appDesktopAppend(g []string, line string) []string {
	at := len(g)
	for at > 0 && strings.TrimSpace(g[at-1]) == "" {
		at--
	}
	out := append(append(append([]string{}, g[:at]...), line), g[at:]...)
	return out
}

// appDesktopRewrite is rewriteDesktopIcon; ok is false when nothing changes.
func appDesktopRewrite(content, icon string, restore bool) (string, bool) {
	lines := strings.Split(content, "\n")
	s, e, ok := appDesktopRange(lines)
	if !ok {
		return "", false
	}
	group := lines[s:e]
	iconAt, origAt := -1, -1
	for i, l := range group {
		if iconAt < 0 && appDesktopIsKey(l, "Icon") {
			iconAt = i
		}
		if origAt < 0 && appDesktopIsKey(l, appIconOriginalKey) {
			origAt = i
		}
	}
	var next []string
	if restore {
		if origAt < 0 {
			return "", false
		}
		orig := appDesktopValue(group[origAt])
		for i, l := range group {
			if i == origAt || (orig == "" && i == iconAt) {
				continue
			}
			if i == iconAt {
				l = "Icon=" + orig
			}
			next = append(next, l)
		}
		if orig != "" && iconAt < 0 {
			next = appDesktopAppend(next, "Icon="+orig)
		}
	} else {
		if origAt >= 0 && iconAt >= 0 && appDesktopValue(group[iconAt]) == icon {
			return "", false
		}
		next = append([]string{}, group...)
		if origAt < 0 {
			was := ""
			if iconAt >= 0 {
				was = appDesktopValue(group[iconAt])
			}
			next = appDesktopAppend(next, appIconOriginalKey+"="+was)
		}
		if iconAt >= 0 {
			next[iconAt] = "Icon=" + icon
		} else {
			next = appDesktopAppend(next, "Icon="+icon)
		}
	}
	out := append(append(append([]string{}, lines[:s]...), next...), lines[e:]...)
	return strings.Join(out, "\n"), true
}

// appIconSyncDesktop is syncLinuxDesktopIcon: the user entries in dir
// that run one of paths get icon; icon "" restores.
func appIconSyncDesktop(paths []string, icon, dir string) int {
	ents, err := os.ReadDir(dir)
	if err != nil || len(paths) == 0 {
		return 0
	}
	n := 0
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".desktop") {
			continue
		}
		f := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(f)
		if err != nil || !appDesktopLaunches(string(b), paths) {
			continue
		}
		next, ok := appDesktopRewrite(string(b), icon, icon == "")
		if !ok {
			continue
		}
		if os.WriteFile(f, []byte(next), 0o644) == nil {
			n++
		}
	}
	return n
}

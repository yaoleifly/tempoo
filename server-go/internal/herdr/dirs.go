package herdr

// GET and POST /api/herdr/dirs (listFolders and makeFolder in
// electron/herdr/files.ts): the subfolders of a folder on this computer,
// and a new folder there, for choosing where a workspace opens from
// another device.
//
// G311: Node mounts no herdr route while Go runs herdr (ALMA_GO_HERDR=1),
// so what Go once left to it was a 404 there, and is answered here now:
// Windows (path.win32 rules, Explorer's hidden top folders, the profile's
// legacy junctions, the drives that answer within a second), names outside
// printable ASCII sorted by Go's collator, repeated query keys and
// non-string body fields as String() reads them, home from the passwd
// entry (or the profile) when HOME (USERPROFILE) is unset, and an errno
// Node's map lacks as its 500.

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/fsbrowse"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodepath"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

const dirsWin = runtime.GOOS == "windows"

// dirsErr is an error listFolders or makeFolder throws: a status of its
// own, or a Node errno (code) that dirsError maps.
type dirsErr struct {
	status int
	msg    string
	code   string
}

// dirsCodes are the codes dirsError gives a status, with libuv's text.
var dirsCodes = map[string]struct {
	text   string
	status int
}{
	"ENOENT":  {"no such file or directory", 404},
	"ENOTDIR": {"not a directory", 404},
	"EACCES":  {"permission denied", 403},
	"EPERM":   {"operation not permitted", 403},
	"EEXIST":  {"file already exists", 409},
}

// nodeFSError is the error fs.promises.<syscall> throws for err on p,
// and its status. An errno without a status here is a 500 (with Go's text
// for it, and no code where Node would name one).
func nodeFSError(err error, syscallName, p string) *dirsErr {
	tail := ", " + syscallName + " '" + p + "'"
	if code, ok := fsbrowse.ErrCode(err, syscallName == "mkdir"); ok {
		if c, known := dirsCodes[code]; known {
			return &dirsErr{status: c.status, msg: code + ": " + c.text + tail, code: code}
		}
	}
	var no syscall.Errno
	if !errors.As(err, &no) {
		return &dirsErr{status: 500, msg: err.Error()}
	}
	if dirsWin && syscallName == "mkdir" && no == 123 { // ERROR_INVALID_NAME: libuv's mkdir says EINVAL
		return &dirsErr{status: 500, msg: "EINVAL: invalid argument" + tail, code: "EINVAL"}
	}
	return &dirsErr{status: 500, msg: no.Error() + tail}
}

func (e *dirsErr) write(w http.ResponseWriter, r *http.Request) {
	o := jsonx.NewObject()
	o.Set("error", e.msg)
	if e.code != "" {
		o.Set("code", e.code)
	}
	httpx.JSON(w, r, e.status, o)
}

// folderListing is listFolders' answer.
type folderListing struct {
	path, parent, home string
	dirs               []string
	drives             []string // Windows only, as C:\, then WSL's distros, as \\wsl.localhost\Ubuntu\
}

func (l *folderListing) object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("path", l.path)
	if l.parent == "" {
		o.Set("parent", nil)
	} else {
		o.Set("parent", l.parent)
	}
	o.Set("home", l.home)
	dirs := make([]any, len(l.dirs))
	for i, d := range l.dirs {
		dirs[i] = d
	}
	o.Set("dirs", dirs)
	if l.drives != nil {
		drives := make([]any, len(l.drives))
		for i, d := range l.drives {
			drives[i] = d
		}
		o.Set("drives", drives)
	}
	return o
}

// resolveFolder is listFolders' reading of dir: empty or ~ is home, ~/ (or
// ~\) under it, else an absolute path, cleaned as path.resolve does.
func resolveFolder(dir, home string) (string, *dirsErr) {
	if dirsWin {
		cwd, _ := os.Getwd()
		if p, ok := winFolder(dir, home, cwd); ok {
			return p, nil
		}
		return "", &dirsErr{status: 400, msg: "absolute path required"}
	}
	p := jsonx.TrimJS(dir)
	switch {
	case p == "" || p == "~":
		p = home
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		return "", &dirsErr{status: 400, msg: "absolute path required"}
	}
	return filepath.Clean(p), nil
}

// winFolder is folderFromInput with path.win32: ~ and ~/ (or ~\) under
// home, a drive alone (D:) as its top, then resolve (a rooted path on the
// cwd's drive). ok=false: not absolute.
func winFolder(dir, home, cwd string) (string, bool) {
	d := jsonx.TrimJS(dir)
	switch {
	case d == "" || d == "~":
		d = home
	case strings.HasPrefix(d, "~/") || strings.HasPrefix(d, `~\`):
		d = nodepath.Win32Join(home, d[2:])
	case len(d) == 2 && d[1] == ':' && (d[0] >= 'A' && d[0] <= 'Z' || d[0] >= 'a' && d[0] <= 'z'):
		d += `\`
	}
	if !winIsAbs(d) {
		return "", false
	}
	return winResolve(d, cwd)
}

// joinFolder and dirnameFolder are path.join and path.dirname here.
func joinFolder(dir, name string) string {
	if dirsWin {
		return nodepath.Win32Join(dir, name)
	}
	return filepath.Join(dir, name)
}

func dirnameFolder(p string) string {
	if dirsWin {
		return nodepath.Win32Dirname(p)
	}
	return filepath.Dir(p)
}

// readFolder is fs.promises.readdir(p, {withFileTypes: true}), in the
// file system's own order as Node pushes them. On Windows a file is
// ENOTDIR, as libuv's scandir finds.
func readFolder(p string) ([]fs.DirEntry, error) {
	if dirsWin {
		st, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, fsbrowse.ErrNotDir
		}
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// direntKind is the dirent type Node sees: a folder, or a link whose
// stat decides.
func direntKind(e fs.DirEntry) (dir, link bool) {
	if dirsWin {
		dir, link, _ = fsbrowse.EntryKind(e)
		return dir, link
	}
	return e.IsDir(), e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0
}

// windowsHidden are Windows' folders at the top of a disk that Explorer
// hides.
var windowsHidden = lazyre.New(`(?i)^(\$|System Volume Information$|Config\.Msi$)`)

// legacyJunction tells the profile's old names kept as junctions
// (Application Data, NetHood, Recent...), which lead into the profile's
// own AppData, and those that refuse a listing (My Documents & co.).
// A user's own link to a sibling stays, and so does a reparse point that
// resolves to itself (OneDrive).
func legacyJunction(p string) func(full string) bool {
	appData := strings.ToLower(nodepath.Win32Join(realOr(p), "AppData"))
	return func(full string) bool {
		r := strings.ToLower(realOr(full))
		if r == appData || strings.HasPrefix(r, appData+`\`) {
			return true
		}
		f, err := os.Open(full)
		if err != nil {
			return true
		}
		defer f.Close()
		_, err = f.ReadDir(1)
		return err != nil && !errors.Is(err, io.EOF)
	}
}

// listFolders lists dir's subfolders.
func listFolders(dir string, hidden bool, home string) (*folderListing, *dirsErr) {
	p, derr := resolveFolder(dir, home)
	if derr != nil {
		return nil, derr
	}
	entries, err := readFolder(p)
	if err != nil {
		return nil, nodeFSError(err, "scandir", p)
	}
	var legacy func(string) bool
	if dirsWin && !hidden {
		legacy = legacyJunction(p)
	}
	// Folders push as readdir gives them; a link's folder only once its
	// stat comes back, after them all.
	dirs := []string{}
	var linked []string
	for _, e := range entries {
		name := e.Name()
		if !hidden && (strings.HasPrefix(name, ".") || dirsWin && windowsHidden.MatchString(name)) {
			continue
		}
		isDir, isLink := direntKind(e)
		if isDir {
			dirs = append(dirs, name)
		} else if isLink {
			full := joinFolder(p, name)
			if st, err := os.Stat(full); err == nil && st.IsDir() && (legacy == nil || !legacy(full)) {
				linked = append(linked, name)
			}
		}
	}
	dirs = append(dirs, linked...)
	if !fsbrowse.SortNames(dirs) {
		fsbrowse.SortNamesLoose(dirs)
	}
	l := &folderListing{path: p, home: home, dirs: dirs}
	if up := dirnameFolder(p); up != p {
		l.parent = up
	}
	if dirsWin {
		l.drives = append(slices.Clone(windowsDrives()), wslDrives()...)
	}
	return l, nil
}

// wslDrives is the WSL distros a listing names after the drives (Discord: Ray).
var wslDrives = func() []string { return workspaces.WslRoots(2 * time.Second) }

// drivesProbe is windowsDrives' stat of a drive's top; drivesWait how
// long one may take before the drive is left out (a network drive that
// is away).
var (
	drivesProbe = func(root string) bool {
		_, err := os.Stat(root)
		return err == nil
	}
	drivesWait = time.Second
)

// drivesSeen keeps windowsDrives' answer for a little while.
var drivesSeen struct {
	sync.Mutex
	at     time.Time
	drives []string
}

// windowsDrives is windowsDrives in files.ts: A:\ to Z:\, each that
// answers within drivesWait, kept for 15 seconds.
func windowsDrives() []string {
	drivesSeen.Lock()
	defer drivesSeen.Unlock()
	if drivesSeen.drives != nil && time.Since(drivesSeen.at) < 15*time.Second {
		return drivesSeen.drives
	}
	ctx, cancel := context.WithTimeout(context.Background(), drivesWait)
	defer cancel()
	answers := make([]chan bool, 26)
	for i := range answers {
		ch := make(chan bool, 1)
		answers[i] = ch
		root := string(rune('A'+i)) + `:\`
		go func() { ch <- drivesProbe(root) }()
	}
	drives := []string{}
	for i, ch := range answers {
		ok := false
		select {
		case ok = <-ch:
		default:
			select {
			case ok = <-ch:
			case <-ctx.Done():
			}
		}
		if ok {
			drives = append(drives, string(rune('A'+i))+`:\`)
		}
	}
	drivesSeen.at, drivesSeen.drives = time.Now(), drives
	return drives
}

var badFolderName = lazyre.New(`[/\\\x00]`)

// makeFolder makes name in dir (as listFolders reads it).
func makeFolder(dir, name, home string) (string, *dirsErr) {
	n := jsonx.TrimJS(name)
	if n == "" || n == "." || n == ".." || badFolderName.MatchString(n) {
		return "", &dirsErr{status: 400, msg: "not a folder name"}
	}
	p, derr := resolveFolder(dir, home)
	if derr != nil {
		return "", derr
	}
	// listFolders(dir, {hidden: true}) runs first: its scandir errors win.
	if _, derr := listFolders(dir, true, home); derr != nil {
		return "", derr
	}
	out := joinFolder(p, n)
	if err := os.Mkdir(out, 0o777); err != nil {
		return "", nodeFSError(err, "mkdir", out)
	}
	return out, nil
}

func dirsHome() (string, bool) {
	env := "HOME"
	if dirsWin {
		env = "USERPROFILE"
	}
	home := os.Getenv(env)
	if home == "" {
		// os.homedir() falls back to the passwd entry (the profile).
		u, err := user.Current()
		if err != nil || u.HomeDir == "" {
			return "", false
		}
		home = u.HomeDir
	}
	if !utf8.ValidString(home) {
		return "", false
	}
	return home, true
}

// dirsQuery is req.query.path and .hidden as Express reads them: a key
// given more than once is an array, which String() joins with commas
// and which is never === 'true'.
func dirsQuery(r *http.Request) (path string, hidden bool) {
	vals, _ := url.ParseQuery(r.URL.RawQuery)
	path = strings.Join(vals["path"], ",")
	h := vals["hidden"]
	return path, len(h) == 1 && h[0] == "true"
}

func (s *Service) listDirs(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	home, ok := dirsHome()
	if !ok {
		return httpx.ErrDefer
	}
	dir, hidden := dirsQuery(r)
	l, derr := listFolders(dir, hidden, home)
	if derr != nil {
		derr.write(w, r)
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, l.object())
	return nil
}

func (s *Service) makeDir(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	home, ok := dirsHome()
	if !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	if len(body) > 0 || over {
		if hasSurrogateEscape(body) || !utf8.Valid(body) {
			return httpx.ErrDefer
		}
		if o, ok = httpx.JSONBody(r, body, over); !ok {
			return httpx.ErrDefer
		}
	}
	// String(req.body?.x ?? '').
	field := func(k string) string {
		if v := o.Val(k); v != nil {
			return jsonx.ToString(v)
		}
		return ""
	}
	p, derr := makeFolder(field("path"), field("name"), home)
	if derr != nil {
		derr.write(w, r)
		return nil
	}
	out := jsonx.NewObject()
	out.Set("path", p)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

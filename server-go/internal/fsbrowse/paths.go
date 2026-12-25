package fsbrowse

// G306: the path and error rules browse and mkdir share, for both path
// flavors. On Windows Node uses path.win32 (resolve, join, dirname), libuv's
// error names and its dirent types; Go mirrors them with nodepath and
// defers where Go's file calls would act differently: a path Go would
// lengthen with \\?\ (248 bytes and up), a device path, a drive-relative
// path needing that drive's cwd, and an error libuv names otherwise.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodepath"
)

const isWin = runtime.GOOS == "windows"

// longPath is where os.Stat and os.Mkdir on Windows switch to \\?\ paths.
const longPath = 248

// errNotDir is localDirectoryBrowse's own ENOTDIR (a stat that is no folder).
var errNotDir = errors.New("not a directory")

// winOff is the kill switch for both routes on Windows.
func winOff() bool { return isWin && os.Getenv("ALMA_NODE_WIN_FS") == "1" }

// homeDir is os.homedir() where Go reads it alike: an absolute path that
// resolves to itself.
func homeDir() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	if isWin {
		r, ok := winResolve(home)
		return home, ok && r == home
	}
	return home, filepath.IsAbs(home) && filepath.Clean(home) == home
}

// resolveTarget is resolveBrowsePath for an already trimmed path.
func resolveTarget(home, raw string) (string, bool) {
	rel := raw
	switch {
	case raw == "" || raw == "~":
		return home, true
	case strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`):
		rel = raw[2:]
	}
	if isWin {
		return winResolve(home, rel)
	}
	return resolve(home, rel), true
}

func winResolve(args ...string) (string, bool) {
	p, ok := nodepath.Win32Resolve(args...)
	if !ok || strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) || len(p) >= longPath {
		return "", false
	}
	return p, true
}

// joinName is path.join(dir, name); ok is false for a Windows path Go
// would lengthen.
func joinName(dir, name string) (string, bool) {
	if isWin {
		p := nodepath.Win32Join(dir, name)
		return p, len(p) < longPath
	}
	return filepath.Join(dir, name), true
}

var driveRoot = lazyre.New(`^[A-Za-z]:\\$`)

// wslRoot is a WSL distro's top, \\wsl.localhost\Ubuntu\ (or \\wsl$\…).
var wslRoot = lazyre.New(`(?i)^\\\\wsl(?:\.localhost|\$)\\([^\\]+)\\?$`)

// wslName is how This PC names a distro's top: Ubuntu (WSL).
func wslName(root string) string {
	if m := wslRoot.FindStringSubmatch(root); m != nil {
		return m[1] + " (WSL)"
	}
	return root
}

// parentOf is browse's parent: path.dirname, or at a root null, or This PC
// above a Windows drive root or a WSL distro's.
func parentOf(dir string) any {
	if !isWin {
		if p := filepath.Dir(dir); p != dir {
			return p
		}
		return nil
	}
	if p := nodepath.Win32Dirname(dir); p != dir {
		return p
	}
	if driveRoot.MatchString(dir) || wslRoot.MatchString(dir) {
		return thisPC
	}
	return nil
}

// errCode is the code Node's error carries, for the codes the routes word
// themselves; ok is false for the rest. forMkdir marks the mkdir call's
// own error (libuv's fs__mkdir turns ERROR_INVALID_NAME into EINVAL).
func errCode(err error, forMkdir bool) (string, bool) {
	if errors.Is(err, errNotDir) {
		return "ENOTDIR", true
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return "", false
	}
	if isWin {
		switch uintptr(errno) {
		case 2, 3: // ERROR_FILE_NOT_FOUND, ERROR_PATH_NOT_FOUND
			return "ENOENT", true
		case 123: // ERROR_INVALID_NAME
			return "ENOENT", !forMkdir
		case 5: // ERROR_ACCESS_DENIED
			return "EPERM", true
		case 80, 183: // ERROR_FILE_EXISTS, ERROR_ALREADY_EXISTS
			return "EEXIST", true
		}
		return "", false
	}
	switch errno {
	case syscall.ENOENT:
		return "ENOENT", true
	case syscall.EACCES:
		return "EACCES", true
	case syscall.EPERM:
		return "EPERM", true
	case syscall.ENOTDIR:
		return "ENOTDIR", true
	case syscall.EEXIST:
		return "EEXIST", true
	}
	return "", false
}

// readDirs is Node's stat + not-a-directory check + readdir. On Windows
// the entries keep the file system's order, as libuv's scandir does there;
// elsewhere os.ReadDir's byte order is libuv's (strcmp), so the stable sort
// leaves ties where Node's leaves them.
func readDirs(dir string) ([]fs.DirEntry, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errNotDir
	}
	if !isWin {
		return os.ReadDir(dir)
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// ReadDir is readdirSync(dir, { withFileTypes: true })'s entries in
// libuv's order (readDirs), for other packages' ports.
func ReadDir(dir string) ([]fs.DirEntry, error) { return readDirs(dir) }

// entryKind is the dirent type Node sees: a directory, a link (stat
// decides), or neither. ok is false where Go cannot tell.
func entryKind(e fs.DirEntry) (dir, link, ok bool) {
	if isWin {
		return winEntryKind(e)
	}
	return e.IsDir(), e.Type()&fs.ModeSymlink != 0, true
}

// listDrives is listWindowsDrives: the roots C:\ to Z:\ that stat as
// folders, in letter order.
var listDrives = func() []string {
	found := make([]bool, 24)
	var wg sync.WaitGroup
	for i := range found {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := os.Stat(string(rune('C'+i)) + `:\`)
			found[i] = err == nil && st.IsDir()
		}()
	}
	wg.Wait()
	var roots []string
	for i, ok := range found {
		if ok {
			roots = append(roots, string(rune('C'+i))+`:\`)
		}
	}
	return roots
}

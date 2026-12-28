package activity

import (
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/realpath"
)

// within is isPathWithin for two clean absolute POSIX paths
// (path.relative compares them byte for byte).
func within(root, target string) bool {
	if root == "/" {
		return true
	}
	return target == root || strings.HasPrefix(target, root+"/")
}

// nodeAbs is a path the route takes as written: absolute POSIX, or on
// Windows one with a drive letter and a separator (path.resolve puts a
// rooted or drive-relative path on Node's cwd, which is not ours).
func nodeAbs(p string) bool {
	if runtime.GOOS != "windows" {
		return strings.HasPrefix(p, "/")
	}
	c := p[0] | 0x20 // p is never empty here
	return len(p) >= 3 && c >= 'a' && c <= 'z' && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// winWithin is isPathWithin with path.win32 for two clean absolute
// paths: relative() compares them lowercased, so case does not matter.
func winWithin(root, target string) bool {
	root, target = strings.ToLower(root), strings.ToLower(target)
	if !strings.HasSuffix(root, `\`) {
		root += `\`
	}
	return target+`\` == root || strings.HasPrefix(target, root)
}

// winCased: every letter with case is ASCII, where Go's ToLower and JS's
// toLowerCase agree (outside ASCII a few do not, like U+0130).
func winCased(p string) bool {
	for _, c := range p {
		if c >= 0x80 && unicode.ToLower(c) != unicode.ToUpper(c) {
			return false
		}
	}
	return true
}

// realLenient is realPathLenient: the real path of the longest existing
// prefix with the rest appended. An error other than "does not exist"
// (Node walks up past any error) defers.
func realLenient(target string) (string, error) {
	existing := filepath.Clean(target)
	var rest []string
	for {
		real, err := realpath.Native(existing)
		if err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", httpx.ErrDefer
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return filepath.Clean(target), nil
		}
		rest = append(rest, filepath.Base(existing))
		existing = parent
	}
}

// realPathWithin is pathContainment.realPathWithin(root, path.resolve(file))
// for nodeAbs root and file: the lexical path when it stays inside
// root both lexically and after symlinks, else ok=false.
//
// realpathSync.native also returns the on-disk letter case on a
// case-insensitive volume, which EvalSymlinks does not; where that could
// change the answer (macOS, the two checks disagree ignoring case) this
// defers.
func realPathWithin(root, file string) (string, bool, error) {
	if strings.ContainsRune(file, 0) {
		return "", false, nil
	}
	if strings.ContainsRune(root, 0) {
		return "", false, httpx.ErrDefer
	}
	full := filepath.Clean(file)
	cleanRoot := filepath.Clean(root)
	in := within
	if runtime.GOOS == "windows" {
		if !winCased(cleanRoot) || !winCased(full) {
			return "", false, httpx.ErrDefer
		}
		in = winWithin
	}
	if !in(cleanRoot, full) {
		return "", false, nil
	}
	rr, err := realLenient(cleanRoot)
	if err != nil {
		return "", false, err
	}
	rf, err := realLenient(full)
	if err != nil {
		return "", false, err
	}
	if runtime.GOOS == "windows" && (!winCased(rr) || !winCased(rf)) {
		return "", false, httpx.ErrDefer
	}
	ok := in(rr, rf)
	if runtime.GOOS == "darwin" && ok != within(strings.ToLower(rr), strings.ToLower(rf)) {
		return "", false, httpx.ErrDefer
	}
	if !ok {
		return "", false, nil
	}
	return full, true, nil
}

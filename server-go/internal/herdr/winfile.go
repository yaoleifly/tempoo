package herdr

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/nodepath"
)

// G310: /api/herdr/file on Windows, as Node answers it there: path.win32
// for ~/, isAbsolute, normalize and extname; fs.realpathSync, whose JS
// walk keeps the path as written (its case, its 8.3 short names) and
// only rewrites links; and imagePathAllowed's case-sensitive prefix test
// with backslashes, a rooted path and the POSIX temp folders resolved on
// the cwd's drive. Node mounts no herdr route while Go runs herdr
// (ALMA_GO_HERDR=1), so a defer here was a 404: every case is Go's. Where
// the walk meets a link or other reparse point, or the path is UNC or a
// device path, Go's own EvalSymlinks stands in for the JS walk.

// winFileDeps is what the Windows file route reads from the machine.
type winFileDeps struct {
	home, cwd, uploads string
	getenv             func(string) string
	lstat              func(string) (fs.FileInfo, error)
	eval               func(string) (string, error)
}

// winFileAnswer is the route's answer before the file is read: a status
// and message, or (status 0) the file to serve as typ.
type winFileAnswer struct {
	status    int
	msg       string
	file, typ string
}

func (s *Service) winFile(w http.ResponseWriter, r *http.Request) error {
	q, ok := query(r)
	if !ok {
		return httpx.ErrDefer
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return httpx.ErrDefer
	}
	cwd, _ := os.Getwd()
	d := winFileDeps{home: home, cwd: cwd, getenv: os.Getenv, lstat: os.Lstat, eval: realpathErr}
	if s.DataDir != "" {
		d.uploads = filepath.Join(s.dir(), "uploads")
	}
	a := winImage(q["path"], d)
	switch {
	case a.status == http.StatusNotFound && a.msg == "":
		end(w, a.status)
		return nil
	case a.status != 0:
		text(w, r, a.status, a.msg)
		return nil
	}
	return serveImage(w, r, a.file, a.typ)
}

// realpathErr is realpath with its error.
func realpathErr(p string) (string, error) {
	if r, ok := realpath(p); ok {
		return r, nil
	}
	return "", fs.ErrNotExist
}

// winDrivePath: "X:\..." with a backslash.
func winDrivePath(p string) bool {
	return len(p) > 2 && (p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z') && p[1] == ':' && p[2] == '\\'
}

// winResolve is path.win32.resolve(p) for an absolute p: a rooted one
// takes the cwd's drive. ok=false: no drive to take.
func winResolve(p, cwd string) (string, bool) {
	if res, ok := nodepath.Win32Resolve(p); ok {
		return res, true
	}
	if len(cwd) > 1 && cwd[1] == ':' && p != "" && (p[0] == '\\' || p[0] == '/') {
		return nodepath.Win32Resolve(cwd[:2] + p)
	}
	return "", false
}

// winImage is the route up to reading the file.
func winImage(p string, d winFileDeps) winFileAnswer {
	notFound := winFileAnswer{status: http.StatusNotFound}
	if strings.HasPrefix(p, "~/") {
		p = nodepath.Win32Join(d.home, p[2:])
	}
	if !winIsAbs(p) {
		return winFileAnswer{status: http.StatusBadRequest, msg: "absolute path required"}
	}
	p = nodepath.Win32Normalize(p)
	typ := fileTypes[strings.ToLower(extname(strings.ReplaceAll(p, `\`, "/")))]
	if typ == "" {
		return winFileAnswer{status: http.StatusForbidden, msg: "only images are served"}
	}
	if strings.ContainsRune(p, 0) {
		return notFound // realpathSync throws on a NUL
	}
	if winOtherServer(p, d) {
		return notFound
	}
	rp, ok := winRealpath(p, d)
	if !ok {
		return notFound
	}
	if !winImageAllowed(rp, d) {
		return winFileAnswer{status: http.StatusForbidden, msg: "not a place agents keep images"}
	}
	return winFileAnswer{file: rp, typ: typ}
}

// winOtherServer is whether p is on another computer (\\server\share\…) that
// none of the places agents keep images is on. Its images are not
// served, and only looking at one signs in to that computer with the user's
// account: the path is whatever a reply names.
func winOtherServer(p string, d winFileDeps) bool {
	server := func(p string) string {
		rest, ok := strings.CutPrefix(strings.ReplaceAll(p, "/", `\`), `\\`)
		if !ok {
			return ""
		}
		host, _, _ := strings.Cut(rest, `\`)
		return strings.ToLower(host)
	}
	host := server(p)
	switch host {
	case "", "wsl$", "wsl.localhost": // this computer
		return false
	}
	for _, dir := range []string{d.uploads, d.home, nodepath.Tmpdir("windows", d.getenv)} {
		if server(dir) == host {
			return false
		}
	}
	return true
}

var errWinLink = errors.New("a link or reparse point")

// winWalk is fs.realpathSync's walk over a resolved drive path: every
// prefix lstat'ed, from the root. nil: the path is its own realpath.
func winWalk(p string, lstat func(string) (fs.FileInfo, error)) error {
	cur := p[:3]
	if _, err := lstat(cur); err != nil {
		return err
	}
	for _, part := range strings.Split(p[3:], `\`) {
		if part == "" {
			continue
		}
		if !strings.HasSuffix(cur, `\`) {
			cur += `\`
		}
		cur += part
		st, err := lstat(cur)
		if err != nil {
			return err
		}
		if st.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return errWinLink
		}
	}
	return nil
}

// winRealpath is fs.realpathSync(p) on win32; false where it throws.
func winRealpath(p string, d winFileDeps) (string, bool) {
	res, ok := winResolve(p, d.cwd)
	if !ok {
		return "", false
	}
	if winDrivePath(res) {
		switch err := winWalk(res, d.lstat); {
		case err == nil:
			return res, true
		case !errors.Is(err, errWinLink):
			return "", false
		}
	}
	r, err := d.eval(res)
	return r, err == nil
}

// winReal is imagePathAllowed's real(dir): its realpath, else dir.
func winReal(dir string, d winFileDeps) string {
	if r, ok := winRealpath(dir, d); ok {
		return r
	}
	return dir
}

// winImageAllowed is imagePathAllowed on win32.
func winImageAllowed(p string, d winFileDeps) bool {
	inside := func(dir string) bool {
		if !strings.HasSuffix(dir, `\`) {
			dir += `\`
		}
		return strings.HasPrefix(p, dir)
	}
	if d.uploads != "" && inside(winReal(d.uploads, d)) {
		return true
	}
	h := winReal(d.home, d)
	if inside(h) {
		return !inside(nodepath.Win32Join(h, "Library"))
	}
	for _, dir := range []string{nodepath.Tmpdir("windows", d.getenv), "/tmp", "/private/tmp", "/private/var/folders"} {
		if inside(winReal(dir, d)) {
			return true
		}
	}
	return false
}

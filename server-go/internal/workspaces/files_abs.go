package workspaces

import (
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/alma/server-go/internal/chatpic"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Groups of the absolute-path previews (agent outputs outside a workspace).
const (
	AbsGroup       = "files-abs"
	AbsBinaryGroup = "files-abs-binary"
)

// RegisterAbs adds GET /api/files-abs and /api/files-abs-binary. They need
// no database: Node reads the path as given, with no workspace behind it.
func RegisterAbs(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/files-abs", AbsGroup, false, absContent)
	r.Handle(http.MethodGet, "/api/files-abs-binary", AbsBinaryGroup, false, absBinary)
}

// absPath is Node's `typeof req.query.path === 'string' ? … : ”` plus its
// path.isAbsolute check. ok=false defers: bracketed keys qs would fold into
// path or maxBytes, and (on Windows) relative-looking paths whose
// path.isAbsolute answer differs from Go's.
func absPath(q url.Values) (p string, abs, ok bool) {
	for k := range q {
		if strings.HasPrefix(k, "path[") || strings.HasPrefix(k, "maxBytes[") {
			return "", false, false
		}
	}
	p, _, rep := qone(q, "path")
	if rep || p == "" {
		return "", false, true
	}
	if filepath.IsAbs(p) {
		return p, true, true
	}
	if runtime.GOOS == "windows" {
		return "", false, false
	}
	return p, false, true
}

func absContent(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	p, abs, ok := absPath(q)
	if !ok {
		return errDefer
	}
	if !abs {
		httpx.Error(w, r, 400, "Absolute file path is required")
		return nil
	}
	maxBytes, ok := maxBytesParam(q)
	if !ok {
		return errDefer
	}
	return textPreview(w, r, p, p, maxBytes)
}

func absBinary(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return errDefer
	}
	q, ok := query(r)
	if !ok {
		return errDefer
	}
	p, abs, ok := absPath(q)
	if !ok {
		return errDefer
	}
	if !abs {
		httpx.Error(w, r, 400, "Absolute file path is required")
		return nil
	}
	if dl := q.Get("download"); (dl == "" || dl == "0") && chatpic.Serve(w, r, p, "") {
		return nil
	}
	return serveBytes(w, r, p, p)
}

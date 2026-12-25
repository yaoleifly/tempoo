package fsbrowse

// POST /api/fs/mkdir (createLocalFolder in electron/server.ts,
// createLocalDirectory in electron/localDirectoryBrowse.ts): a new folder
// in one on this computer, for the phone's new-project picker. Go defers
// for a body express.json would read differently, a NUL in the parent, a
// home that is not a clean absolute path, and a stat or mkdir failure Node
// words as a raw error message. Windows names and paths are G306's
// (paths.go).

import (
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// thisPC is THIS_PC, the Windows drive list's path.
const thisPC = "This PC"

var surrogateEscape = lazyre.New(`\\[uU][dD][89a-fA-F]`)

func mkdirError(w http.ResponseWriter, r *http.Request, status int, msg, code string) error {
	out := jsonx.NewRecord(2)
	out.Set("error", msg)
	out.Set("code", code)
	httpx.JSON(w, r, status, out)
	return nil
}

func mkdir(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	if winOff() || surrogateEscape.Match(b) || !utf8.Valid(b) {
		return httpx.ErrDefer
	}
	body := jsonx.NewObject()
	if len(b) > 0 || over || r.Header.Get("Content-Encoding") != "" {
		o, ok := httpx.JSONBody(r, b, over)
		if !ok {
			return httpx.ErrDefer
		}
		body = o
	}
	parent, hasParent := body.Val("parent").(string)
	name, _ := body.Val("name").(string)

	trimmed := jsonx.TrimJS(name)
	if trimmed == "" {
		return mkdirError(w, r, 400, "A folder name is required.", "EINVAL")
	}
	bad := "/\x00"
	if isWin {
		bad = `\/:*?"<>|` + "\x00"
	}
	if trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, bad) || len(trimmed) > 255 {
		return mkdirError(w, r, 400, "Not a valid folder name: "+trimmed, "EINVAL")
	}
	if hasParent && parent == thisPC {
		return mkdirError(w, r, 400, "Choose a drive or a folder in it.", "EINVAL")
	}
	home, ok := homeDir()
	if !ok {
		return httpx.ErrDefer
	}
	raw := strings.TrimFunc(parent, jsonx.IsJSSpace)
	if strings.ContainsRune(raw, 0) {
		return httpx.ErrDefer
	}
	dir, ok := resolveTarget(home, raw)
	if !ok {
		return httpx.ErrDefer
	}
	target, ok := joinName(dir, trimmed)
	if !ok {
		return httpx.ErrDefer
	}

	st, err := os.Stat(dir)
	if err == nil && !st.IsDir() {
		return mkdirError(w, r, 400, "Not a folder: "+dir, "ENOTDIR")
	}
	forMkdir := err == nil
	if forMkdir {
		err = os.Mkdir(target, 0o777)
	}
	if err != nil {
		code, ok := errCode(err, forMkdir)
		if !ok {
			return httpx.ErrDefer
		}
		switch code {
		case "EEXIST":
			return mkdirError(w, r, 409, "Already exists: "+trimmed, code)
		case "EACCES", "EPERM":
			return mkdirError(w, r, 403, "No permission to create a folder in: "+dir, code)
		case "ENOENT":
			return mkdirError(w, r, 404, "Folder not found: "+dir, code)
		case "ENOTDIR":
			return mkdirError(w, r, 400, "Not a folder: "+dir, code)
		}
		return httpx.ErrDefer
	}
	out := jsonx.NewRecord(1)
	out.Set("path", target)
	httpx.JSON(w, r, http.StatusCreated, out)
	return nil
}

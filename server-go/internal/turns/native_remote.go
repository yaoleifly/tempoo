package turns

// Native file tools in a remote (ssh) workspace: Read, Write, Edit
// (str_replace and hashline), Glob and Grep run as in a local workspace, but
// the file system is the host's, reached through the Go server's own remote
// daemon (remotehosts.Daemons, daemonManager.ts's protocol) and paths follow
// resolveWorkspacePath's remote rules (POSIX, `~` left to the host).
//
// Node sends TurnNativeTools.Remote for such a turn, listing the kinds whose
// ALMA_NODE_REMOTE_<KIND> kill switch is off. As locally, Go handles the
// success paths only: any daemon or ssh error, a `~` path, invalid UTF-8,
// a path into Node's local archives, goes to Node, which runs the call over
// its own daemon and reports its own error.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// RemoteFS is the remote daemon client (remotehosts.Daemons).
type RemoteFS interface {
	// Call is getRemoteDaemon(hostId).call(method, params, timeout).
	Call(ctx context.Context, hostID, method string, params map[string]any, timeout time.Duration) (json.RawMessage, error)
	// Exec is execOnHost(hostId, script, {timeoutMs}).
	Exec(hostID, script string, timeout time.Duration) (stdout, stderr []byte, code int, err error)
}

const remoteCallTimeout = 60 * time.Second // CALL_TIMEOUT_MS

type remoteWorkspace struct {
	fs     RemoteFS
	hostID string
}

// remoteKind: the kinds Go runs in a remote workspace.
func remoteKind(kind string) bool {
	switch kind {
	case "Read", "Write", "Edit", "EditHashline", "Grep", "Glob":
		return true
	}
	return false
}

// nativeRemoteFor: the remote workspace a call of kind runs in (nil: none,
// or Node's).
func nativeRemoteFor(nt *nodebridge.TurnNativeTools, fs RemoteFS, kind string) *nodebridge.TurnNativeRemote {
	r := nt.Remote
	if r == nil || fs == nil || nt.Root != "" || !remoteKind(kind) || r.HostID == "" || !strings.HasPrefix(r.Root, "/") {
		return nil
	}
	for _, k := range r.Kinds {
		if k == kind {
			return r
		}
	}
	return nil
}

// remoteResolve is resolveWorkspacePath with a host: `~` is the host's,
// so such a path goes to Node; path.posix.normalize keeps a trailing slash,
// which Go's Clean drops, so that goes to Node too.
func (w *nativeWorkspace) remoteResolve(target string) (string, error) {
	if jsTrim(target) == "" || strings.HasPrefix(target, "~") || strings.ContainsRune(target, 0) {
		return "", errNativeFallback
	}
	if strings.HasPrefix(target, "/") {
		if len(target) > 1 && strings.HasSuffix(target, "/") {
			return "", errNativeFallback
		}
		return path.Clean(target), nil
	}
	return path.Join(w.root, target), nil
}

// remoteRel is path.posix.relative(root, p) || '.' (both absolute and clean).
func (w *nativeWorkspace) remoteRel(p string) string {
	split := func(s string) []string {
		if s == "/" {
			return nil
		}
		return strings.Split(strings.TrimPrefix(s, "/"), "/")
	}
	from, to := split(path.Clean(w.root)), split(path.Clean(p))
	i := 0
	for i < len(from) && i < len(to) && from[i] == to[i] {
		i++
	}
	parts := make([]string, 0, len(from)-i+len(to)-i)
	for range from[i:] {
		parts = append(parts, "..")
	}
	parts = append(parts, to[i:]...)
	if len(parts) == 0 {
		return "."
	}
	return strings.Join(parts, "/")
}

func (w *nativeWorkspace) remoteCall(method string, params map[string]any) (json.RawMessage, error) {
	raw, err := w.remote.fs.Call(context.Background(), w.remote.hostID, method, params, remoteCallTimeout)
	if err != nil {
		return nil, errNativeFallback
	}
	return raw, nil
}

type remoteStat struct {
	Type    string   `json:"type"`
	Size    *float64 `json:"size"`
	MtimeMs *float64 `json:"mtimeMs"`
}

// isRegularFile is stat(p).isFile() (false on any error: Node reports it).
func (w *nativeWorkspace) isRegularFile(p string) bool {
	k, ok := w.statKind(p)
	return ok && k == "file"
}

// statKind is wfsStat(p)'s type: file, directory or other.
func (w *nativeWorkspace) statKind(p string) (string, bool) {
	if w.remote == nil {
		st, err := os.Stat(p)
		if err != nil {
			return "", false
		}
		switch {
		case st.Mode().IsRegular():
			return "file", true
		case st.IsDir():
			return "directory", true
		}
		return "other", true
	}
	raw, err := w.remoteCall("stat", map[string]any{"path": p})
	if err != nil {
		return "", false
	}
	var st remoteStat
	if json.Unmarshal(raw, &st) != nil {
		return "", false
	}
	switch st.Type {
	case "file", "directory":
		return st.Type, true
	}
	return "other", true
}

// readAll is wfsReadFile.
func (w *nativeWorkspace) readAll(p string) ([]byte, error) {
	if w.remote == nil {
		return os.ReadFile(p)
	}
	raw, err := w.remoteCall("readFile", map[string]any{"path": p})
	if err != nil {
		return nil, err
	}
	var r struct {
		B64 *string `json:"b64"`
	}
	if json.Unmarshal(raw, &r) != nil || r.B64 == nil {
		return nil, errNativeFallback
	}
	data, err := base64.StdEncoding.DecodeString(*r.B64)
	if err != nil {
		return nil, errNativeFallback
	}
	return data, nil
}

// openRead is a file to read from its start; another computer's comes whole.
func (w *nativeWorkspace) openRead(p string) (io.ReadCloser, error) {
	if w.remote == nil {
		return os.Open(p)
	}
	data, err := w.readAll(p)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// writeAll is wfsWriteFile(p, data, {mkdirp}).
func (w *nativeWorkspace) writeAll(p string, data []byte, mkdirp bool) error {
	if w.remote == nil {
		if mkdirp {
			if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
				return err
			}
		}
		return os.WriteFile(p, data, 0o666)
	}
	_, err := w.remoteCall("writeFile", map[string]any{"path": p, "b64": base64.StdEncoding.EncodeToString(data), "mkdirp": mkdirp})
	return err
}

// remoteReadsLocalArchive: read.ts reads an overflow or compaction archive
// (localOverflowArchivePath / localCompactionArchivePath) on this machine
// whatever the workspace host; both live under ~/.config/alma.
func remoteReadsLocalArchive(fp string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return true
	}
	p := fp
	if strings.HasPrefix(p, "~/") {
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		return false
	}
	rel, err := filepath.Rel(filepath.Join(home, ".config", "alma"), filepath.Clean(p))
	return err != nil || !strings.HasPrefix(rel, "..")
}

// remoteGlob is glob.ts's remote branch: the daemon walks the tree.
func (w *nativeWorkspace) remoteGlob(in *jsjson.Object) (any, error) {
	pattern, ok := stringField(in, "pattern")
	if !ok || pattern == "" {
		return nil, errNativeFallback
	}
	target := "."
	if v, present := in.Get("path"); present && v != nil && !jsjson.IsUndefined(v) {
		if target, ok = v.(string); !ok {
			return nil, errNativeFallback
		}
	}
	limit, has, ok := intField(in, "limit")
	if !ok || (has && (limit <= 0 || limit > 2000)) {
		return nil, errNativeFallback
	}
	if !has {
		limit = 200
	}
	includeStats, ok := boolField(in, "includeStats", true)
	if !ok {
		return nil, errNativeFallback
	}
	cwd, err := w.resolve(target)
	if err != nil {
		return nil, err
	}
	raw, err := w.remoteCall("glob", map[string]any{"cwd": cwd, "pattern": pattern, "limit": limit, "dot": true})
	if err != nil {
		return nil, err
	}
	var found []struct {
		Path    *string  `json:"path"`
		Type    any      `json:"type"`
		Size    *float64 `json:"size"`
		MtimeMs *float64 `json:"mtimeMs"`
	}
	if json.Unmarshal(raw, &found) != nil {
		return nil, errNativeFallback
	}
	matches := make([]any, 0, len(found))
	for _, f := range found {
		// U+FFFD may stand for a lone surrogate JSON.parse would keep.
		if f.Path == nil || strings.ContainsRune(*f.Path, utf8.RuneError) {
			return nil, errNativeFallback
		}
		p := *f.Path
		if !strings.HasPrefix(p, "/") {
			p = path.Join(cwd, p)
		} else {
			p = path.Clean(p)
		}
		typ, isStr := f.Type.(string)
		if !isStr {
			return nil, errNativeFallback
		}
		m := jsjson.Obj("path", w.remoteRel(p), "type", typ)
		if includeStats && typ != "directory" && f.Size != nil {
			m.Set("size", *f.Size)
		}
		if includeStats && f.MtimeMs != nil && *f.MtimeMs != 0 {
			iso, ok := jsDateISO(*f.MtimeMs)
			if !ok {
				return nil, errNativeFallback
			}
			m.Set("modifiedAt", iso)
		}
		matches = append(matches, m)
	}
	return jsjson.Obj("cwd", w.remoteRel(cwd), "pattern", pattern, "matches", matches), nil
}

// jsDateISO is new Date(ms).toISOString() for years 0..9999 (ok=false
// otherwise: Node's ±YYYYYY form or its RangeError).
func jsDateISO(ms float64) (string, bool) {
	if ms != ms || ms > 8.64e15 || ms < -8.64e15 {
		return "", false
	}
	t := time.UnixMilli(int64(ms)).UTC() // TimeClip truncates toward zero
	if t.Year() < 0 || t.Year() > 9999 {
		return "", false
	}
	return t.Format("2006-01-02T15:04:05.000Z"), true
}

// remoteGrepOpts: what grep.ts's buildPosixGrepFallback reads.
type remoteGrepOpts struct {
	ignoreCase                  bool
	lineNumbers, hasLineNumbers bool
	context                     []string // -A/-B/-C and their values, in that order
	glob                        string
	headLimit                   int
	rgOnly                      bool // a type filter or multiline
	mode, pattern, searchTarget string
}

// remoteShq is shq().
func remoteShq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// remoteRg is grep.ts's remote branch: rg on the host, or POSIX grep where
// it has none. ok=false (Node runs it) for anything but exit 0 or 1.
func (w *nativeWorkspace) remoteRg(cwd string, args []string, o remoteGrepOpts) ([]byte, bool) {
	q := func(xs []string) string {
		out := make([]string, len(xs))
		for i, x := range xs {
			out[i] = remoteShq(x)
		}
		return strings.Join(out, " ")
	}
	fallback := "echo rg-required >&2; exit 94"
	if !o.rgOnly {
		g := []string{"-r", "-E", "--exclude-dir=.git"}
		if o.ignoreCase {
			g = append(g, "-i")
		}
		if o.mode == "content" && (!o.hasLineNumbers || o.lineNumbers) {
			g = append(g, "-n")
		}
		g = append(g, o.context...)
		if o.glob != "" {
			g = append(g, "--include="+o.glob)
		}
		if o.headLimit > 0 {
			g = append(g, "-m", strconv.Itoa(o.headLimit))
		}
		switch o.mode {
		case "files_with_matches":
			g = append(g, "-l")
		case "count":
			g = append(g, "-c")
		}
		g = append(g, o.pattern, o.searchTarget)
		fallback = "grep " + q(g)
	}
	script := "cd " + remoteShq(cwd) + " || exit 96; if command -v rg >/dev/null 2>&1; then rg " + q(args) + "; else " + fallback + "; fi"
	stdout, _, code, err := w.remote.fs.Exec(w.remote.hostID, script, 60*time.Second)
	if err != nil || (code != 0 && code != 1) {
		return nil, false
	}
	return stdout, true
}

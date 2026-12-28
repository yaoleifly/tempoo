package herdr

// G80: workspace-dirs.ts in Go. The folders a herdr workspace spans
// besides the one it was opened in (a backend and a frontend repo, a shared
// library): herdr knows a workspace by its panes' folders only, so they are
// kept here, in a file, and every agent started in one of the workspace's
// panes is told about them (--add-dir).

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// maxWorkspaceDirs is MAX_WORKSPACE_DIRS: how many more folders a
// workspace keeps at most.
const maxWorkspaceDirs = 32

// WorkspaceDirs is HerdrWorkspaceDirs: each workspace's more folders, kept
// in a file (workspace-dirs.json). Keys keep JS object order.
type WorkspaceDirs struct {
	mu   sync.Mutex
	file string
	dirs *jsonx.Object // workspace id → []string
}

// NewWorkspaceDirs reads file; a missing or unreadable one is no folders.
func NewWorkspaceDirs(file string) *WorkspaceDirs {
	return &WorkspaceDirs{file: file, dirs: readWorkspaceDirs(file)}
}

func readWorkspaceDirs(file string) *jsonx.Object {
	out := jsonx.NewObject()
	b, err := os.ReadFile(file)
	if err != nil {
		return out
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b)))
	if err != nil {
		return out
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return out
	}
	for _, k := range o.Keys() {
		list, _ := o.Val(k).([]any)
		var dirs []string
		for _, x := range list {
			if s, ok := x.(string); ok && s != "" {
				dirs = append(dirs, s)
			}
		}
		if len(dirs) > 0 {
			out.Set(k, dirs)
		}
	}
	return out
}

// Get is get(): the workspace's folders, none for an unknown one.
func (w *WorkspaceDirs) Get(workspaceID string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.get(workspaceID)
}

func (w *WorkspaceDirs) get(id string) []string {
	if id == "" {
		return []string{}
	}
	d, _ := w.dirs.Val(id).([]string)
	return append([]string{}, d...)
}

// All is all(): every workspace's folders, as {id: [dirs]}.
func (w *WorkspaceDirs) All() *jsonx.Object {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.object()
}

func (w *WorkspaceDirs) object() *jsonx.Object {
	out := jsonx.NewObject()
	for _, k := range w.dirs.Keys() {
		d, _ := w.dirs.Val(k).([]string)
		list := make([]any, len(d))
		for i, s := range d {
			list[i] = s
		}
		out.Set(k, list)
	}
	return out
}

// Any is any(): whether any workspace has folders. When none does,
// agent.start is passed on untouched.
func (w *WorkspaceDirs) Any() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dirs.Len() > 0
}

// Set is set(): the workspace's folders now (none forgets it), written to
// the file; a write that fails keeps them for this run only.
func (w *WorkspaceDirs) Set(workspaceID string, dirs []string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(dirs) > 0 {
		w.dirs.Set(workspaceID, append([]string{}, dirs...))
	} else {
		w.dirs.Delete(workspaceID)
	}
	if os.MkdirAll(filepath.Dir(w.file), 0o755) == nil {
		_ = os.WriteFile(w.file, jsonx.Marshal(w.object()), 0o644)
	}
	return w.get(workspaceID)
}

// pathStyle is the path module normalizeWorkspaceDirs takes: Windows'
// (path.win32) or POSIX, and whether folders are told apart by case
// (Windows and macOS: not).
type pathStyle struct {
	win   bool
	lower bool
}

// hostPaths is this computer's path module, as Node's path is.
func hostPaths() pathStyle {
	return pathStyle{win: runtime.GOOS == "windows", lower: runtime.GOOS == "windows" || runtime.GOOS == "darwin"}
}

var driveOnlyRe = lazyre.New(`^[A-Za-z]:$`)

// folderFromInput is files.ts folderFromInput: the folder a typed path
// names, absolute: empty or ~ is home, ~/… (or ~\…) is under it; on
// Windows a drive alone (D:) is its top and either slash will do. ok=false
// for a path that is not absolute.
func folderFromInput(dir, home string, ps pathStyle) (string, bool) {
	d := jsonx.TrimJS(dir)
	switch {
	case d == "" || d == "~":
		d = home
	case strings.HasPrefix(d, "~/") || strings.HasPrefix(d, `~\`):
		if ps.win {
			d = winNormalize(home + `\` + d[2:])
		} else {
			d = path.Join(home, d[2:])
		}
	case ps.win && driveOnlyRe.MatchString(d):
		d += `\`
	}
	if !ps.win {
		if !strings.HasPrefix(d, "/") {
			return "", false
		}
		return path.Clean(d), true
	}
	if !winIsAbs(d) {
		return "", false
	}
	// A root without a drive is on the drive of the current folder, as
	// path.win32.resolve has it; elsewhere there is no such drive to name.
	if runtime.GOOS == "windows" && (len(d) < 2 || d[1] != ':') && !strings.HasPrefix(d, `\\`) && !strings.HasPrefix(d, "//") {
		if abs, err := filepath.Abs(d); err == nil {
			return abs, true
		}
	}
	return winNormalize(d), true
}

var trailingSepRe = lazyre.New(`[\\/]+$`)

// NormalizeWorkspaceDirs is normalizeWorkspaceDirs on this computer.
func NormalizeWorkspaceDirs(input any, mainFolder, home string) ([]string, error) {
	return normalizeWorkspaceDirs(input, mainFolder, home, hostPaths())
}

// normalizeWorkspaceDirs: the folders another device asked for, as this
// computer names them (~/x under home), without repeats or the
// workspace's own folder. A folder is not looked for: a workspace may be in
// WSL or on another computer. An error for a path that is not absolute.
func normalizeWorkspaceDirs(input any, mainFolder, home string, ps pathStyle) ([]string, error) {
	list, ok := input.([]any)
	if !ok {
		return nil, errors.New("dirs must be an array of folder paths")
	}
	key := func(d string) string {
		t := d
		if len(d) > 1 { // d.length > 1: only a lone slash keeps its slash
			t = trailingSepRe.ReplaceAllString(d, "")
		}
		if ps.lower {
			return strings.ToLower(t)
		}
		return t
	}
	main := ""
	hasMain := mainFolder != ""
	if hasMain {
		main = key(mainFolder)
	}
	out := []string{}
	for _, raw := range list {
		s, ok := raw.(string)
		if !ok {
			return nil, errors.New("dirs must be an array of folder paths")
		}
		if jsonx.TrimJS(s) == "" {
			continue
		}
		d, ok := folderFromInput(s, home, ps)
		if !ok {
			return nil, fmt.Errorf("Not an absolute path: %s", s)
		}
		k := key(d)
		if hasMain && k == main {
			continue
		}
		seen := false
		for _, o := range out {
			if key(o) == k {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, d)
		}
	}
	if len(out) > maxWorkspaceDirs {
		return nil, fmt.Errorf("A workspace can have at most %d more folders", maxWorkspaceDirs)
	}
	return out, nil
}

// WithAddDirs is withAddDirs: an agent's arguments with the workspace's
// folders added the way it takes them: Claude Code, Antigravity and Oh My
// Pi after the rest (Claude's --add-dir takes every word after it), Codex
// before the rest on a fresh launch. Skip folders already named and agents
// without this option. The changed result says whether a new list was made.
func WithAddDirs(kind string, args, dirs []string) (out []string, changed bool) {
	switch kind {
	case "claude", "codex", "agy", "omp":
	default:
		return args, false
	}
	// resumeArgs ends in "resume <id>". Don't put back the folders it removed.
	if kind == "codex" && len(args) >= 2 && args[len(args)-2] == "resume" {
		return args, false
	}
	var extra []string
	for _, d := range dirs {
		named := false
		for _, a := range args {
			if a == d {
				named = true
				break
			}
		}
		if !named {
			extra = append(extra, "--add-dir", d)
		}
	}
	if len(extra) == 0 {
		return args, false
	}
	if kind == "codex" {
		return append(extra, args...), true
	}
	return append(append([]string{}, args...), extra...), true
}

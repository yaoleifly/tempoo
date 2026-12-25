package herdrtranscript

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// LiveClaude is LiveClaude (electron/herdr/claude-session.ts).
type LiveClaude struct {
	ID, Cwd string
	PID     int
}

// SamePath is samePath: a folder as one string whatever the separators, a
// trailing slash or a symlink on the way, and on Windows whatever the case.
//
// realpath(3) on macOS also gives each name the case it has on disk;
// EvalSymlinks keeps the case it is given.
func SamePath(p string) string {
	if p == "" {
		return ""
	}
	resolved, err := filepath.Abs(p)
	if err != nil {
		resolved = filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(resolved); err == nil {
		if abs, err := filepath.Abs(real); err == nil {
			resolved = abs
		}
	}
	// `replace(/(?<=.)[\\/]+$/, '')`
	for len(resolved) > 1 && (resolved[len(resolved)-1] == '/' || resolved[len(resolved)-1] == '\\') {
		resolved = resolved[:len(resolved)-1]
	}
	if runtime.GOOS == "windows" {
		return jsLower(resolved)
	}
	return resolved
}

var (
	reSessionFile = lazyre.New(`^\d+\.json$`)
	reSessionID   = lazyre.New(`^[\w-]{8,}$`)
)

// LiveSessions is liveClaudeSessions: the Claude Code sessions running now,
// from the files each one keeps in `<config>/sessions`.
func LiveSessions(configDirs []string, alive func(pid int) bool) []LiveClaude {
	if alive == nil {
		alive = pidAlive
	}
	var out []LiveClaude
	seen := map[int]bool{}
	for _, config := range configDirs {
		dir := filepath.Join(config, "sessions")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			if !reSessionFile.MatchString(name) {
				continue
			}
			// Number("0123") is 123; past an int it is no pid kill(2) takes.
			pid, err := strconv.ParseInt(strings.TrimSuffix(name, ".json"), 10, 32)
			if err != nil || seen[int(pid)] || pid == 0 || !alive(int(pid)) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			j, ok := parseSessionFile(jsonx.DecodeUTF8(b))
			if !ok {
				continue
			}
			id, ok := get(j, "sessionId").(string)
			if !ok || !reSessionID.MatchString(id) {
				continue
			}
			cwd, ok := get(j, "cwd").(string)
			if !ok {
				continue
			}
			seen[int(pid)] = true
			out = append(out, LiveClaude{ID: id, Cwd: SamePath(cwd), PID: int(pid)})
		}
	}
	return out
}

// parseSessionFile is parseClaudeSessionFile (electron/herdr/claude-session.ts):
// a Claude Code sessions/<pid>.json. Claude rewrites it in place, and a
// shorter version can land over a longer one, leaving the longer one's last
// bytes after the object; it is read up to the end of its first object.
func parseSessionFile(text string) (*jsonx.Object, bool) {
	object := func(v any, ok bool) (*jsonx.Object, bool) {
		o, isObj := v.(*jsonx.Object)
		return o, ok && isObj && o != nil
	}
	if v, ok := parseJSONString(text); ok {
		return object(v, true)
	}
	from := strings.IndexByte(text, '{')
	if from < 0 {
		return nil, false
	}
	depth, quoted := 0, false
	for i := from; i < len(text); i++ {
		switch ch := text[i]; {
		case quoted:
			if ch == '\\' {
				i++
			} else if ch == '"' {
				quoted = false
			}
		case ch == '"':
			quoted = true
		case ch == '{' || ch == '[':
			depth++
		case ch == '}' || ch == ']':
			depth--
			if depth == 0 {
				return object(parseJSONString(text[from : i+1]))
			}
		}
	}
	return nil, false
}

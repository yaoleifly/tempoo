package herdrtranscript

import "strings"

// sameFolder is whether two programs name one folder. Codex writes the
// folder it was started in; the terminal's side is what its process says.
// On Windows the two differ in case (`cd c:\work` in cmd keeps it), in the
// slashes, in a trailing one and in the \\?\ a resolved path carries.
func sameFolder(a, b string) bool {
	return a == b || folderKey(a) == folderKey(b)
}

// folderKey is a Windows path in one spelling, and any other path as it is:
// the path tells which, as a pane may be on another machine than this one.
func folderKey(p string) string {
	if !isWindowsPath(p) {
		return p
	}
	k := strings.ReplaceAll(p, "/", `\`)
	if rest, ok := strings.CutPrefix(k, `\\?\UNC\`); ok {
		k = `\\` + rest
	} else {
		k = strings.TrimPrefix(k, `\\?\`)
	}
	return strings.ToLower(strings.TrimRight(k, `\`))
}

// isWindowsPath is whether p starts with a drive or a share.
func isWindowsPath(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	if len(p) < 3 || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return false
	}
	c := p[0] | 0x20
	return c >= 'a' && c <= 'z'
}

// CodexFolder is the folder a Codex works in: its process's own, or the one
// its command line gives it (`codex -C dir`, `--cd dir`), which is what its
// thread is filed under.
func CodexFolder(cwd string, argv []string) string {
	dir := ""
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			break
		}
		if v, ok := strings.CutPrefix(a, "--cd="); ok {
			dir = v
		} else if (a == "-C" || a == "--cd") && i+1 < len(argv) {
			i++
			dir = argv[i]
		}
	}
	switch {
	case dir == "" || dir == ".":
		return cwd
	case strings.HasPrefix(dir, "/") || isWindowsPath(dir):
		return dir
	case cwd == "":
		return ""
	}
	return joinFolder(cwd, dir)
}

// joinFolder is dir seen from cwd, in cwd's own kind of path.
func joinFolder(cwd, dir string) string {
	sep := "/"
	if isWindowsPath(cwd) {
		sep = `\`
		cwd, dir = strings.ReplaceAll(cwd, "/", sep), strings.ReplaceAll(dir, "/", sep)
	}
	at := strings.TrimRight(cwd, sep)
	for _, part := range strings.Split(dir, sep) {
		switch part {
		case "", ".":
		case "..":
			if i := strings.LastIndex(at, sep); i >= 0 {
				at = at[:i]
			}
		default:
			at += sep + part
		}
	}
	if at == "" || strings.HasSuffix(at, ":") {
		at += sep
	}
	return at
}

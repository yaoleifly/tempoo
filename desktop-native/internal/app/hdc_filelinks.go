package app

import (
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// File links in an agent's chat, after T3Code's file links: a path the
// agent writes, in code (`src/pages/Chat.tsx:42`) or as a Markdown link
// ([Chat.tsx](src/pages/Chat.tsx#L42), Claude Code's own form), opens in
// the editor chosen in Settings, at its line where the editor takes one.
// Only a file that is there, on this computer, becomes a link.

// hdcFileScheme marks a link made from a path in code.
const hdcFileScheme = "alma-file:"

// hdcCodePathRe is code that reads as a path: a folder or a name with an
// extension, then perhaps :line and :column.
var hdcCodePathRe = lazyre.New(`^(~?[\w@.+-]*(?:/[\w@.+-]+)+|[\w@+-][\w@.+-]*\.[A-Za-z][A-Za-z0-9]{0,7})(?::(\d+)(?::(\d+))?)?$`)

// hdcInlineCodeRe is a one-backtick code span.
var hdcInlineCodeRe = lazyre.New("`([^`\n]+)`")

// hdcSplitLoc splits path:line:col or path#L42 into its parts: a
// Windows path (C:\src\app.ts:42:7) too.
func hdcSplitLoc(s string) (path string, line, col int) {
	if i := strings.LastIndex(s, "#L"); i >= 0 {
		rest := s[i+2:]
		if j := strings.IndexAny(rest, "-C"); j >= 0 {
			rest = rest[:j]
		}
		if n, err := strconv.Atoi(rest); err == nil {
			return s[:i], n, 0
		}
		return s[:i], 0, 0
	}
	if m := hdcCodePathRe.FindStringSubmatch(s); m != nil {
		line, _ = strconv.Atoi(m[2])
		col, _ = strconv.Atoi(m[3])
		return m[1], line, col
	}
	if m := hdcLineColRe.FindStringSubmatchIndex(s); m != nil && m[0] > 0 {
		line, _ = strconv.Atoi(s[m[2]:m[3]])
		if m[4] >= 0 {
			col, _ = strconv.Atoi(s[m[4]:m[5]])
		}
		return s[:m[0]], line, col
	}
	return s, 0, 0
}

// hdcLineColRe is a path's :line or :line:col at its end.
var hdcLineColRe = lazyre.New(`:(\d+)(?::(\d+))?$`)

// hdcResolvePath is where path is on this computer, for a chat in cwd.
func hdcResolvePath(path, cwd, home string) string {
	switch {
	case path == "":
		return ""
	case fileLinkHomeRel(path): // ~, ~/…, and Windows' ~\… (X: @Xezn_w)
		if home == "" {
			return ""
		}
		rest := path[1:]
		if strings.HasPrefix(home, "/") {
			if strings.HasPrefix(rest, `\`) {
				rest = strings.ReplaceAll(rest, `\`, "/")
			}
			return pathpkg.Join(home, rest)
		}
		return filepath.Join(home, rest)
	case filepath.IsAbs(path):
		return filepath.Clean(path)
	case strings.HasPrefix(path, "/"):
		// A POSIX path on Windows: a WSL (or remote) pane's own. Not
		// filepath.IsAbs there, it was joined under the pane's folder,
		// /home/a/w/home/a/w/x.go (Discord: Ray).
		return pathpkg.Clean(path)
	case cwd == "":
		return ""
	case strings.HasPrefix(cwd, "/"):
		return pathpkg.Join(cwd, filepath.ToSlash(path))
	}
	return filepath.Join(cwd, path)
}

type hdcReplyLinkKey struct {
	dirs string
	home string
	text string
}

var (
	hdcFileMu     sync.Mutex
	hdcFileExist  = map[string]bool{}
	hdcFileMissed = map[string]time.Time{}
	hdcLinkedMu   sync.Mutex
	hdcLinked     = map[hdcReplyLinkKey]hdcLinkedText{}
	hdcLinkedPrev = map[hdcReplyLinkKey]hdcLinkedText{}
)

func hdcResetLinkedCache() {
	hdcLinkedMu.Lock()
	hdcLinked = map[hdcReplyLinkKey]hdcLinkedText{}
	hdcLinkedPrev = map[hdcReplyLinkKey]hdcLinkedText{}
	hdcLinkedMu.Unlock()
}

// hdcIsFile reports whether path is a file here. A file found stays found;
// one missing is asked again after a few seconds, as the agent may be
// about to write it.
var hdcIsFile = func(path string) bool {
	hdcFileMu.Lock()
	defer hdcFileMu.Unlock()
	if hdcFileExist[path] {
		return true
	}
	if at, ok := hdcFileMissed[path]; ok && time.Since(at) < 5*time.Second {
		return false
	}
	fi, err := os.Stat(path)
	if err == nil && !fi.IsDir() {
		hdcFileExist[path] = true
		delete(hdcFileMissed, path)
		return true
	}
	hdcFileMissed[path] = time.Now()
	return false
}

// hdcReplyLinked is hdcLinkFilePaths for a reply as it is shown. The
// result is kept; one where a path named no file is made again after a
// few seconds, as the agent may be about to write it.
func hdcReplyLinked(text, cwd, home string) string {
	return hdcReplyLinkedIn(text, []string{cwd}, home)
}

// hdcReplyLinkedIn is hdcReplyLinked for a chat whose paths are looked
// for in dirs, in turn (hdcLinkDirs).
func hdcReplyLinkedIn(text string, dirs []string, home string) string {
	if len(dirs) == 1 {
		if dirs[0] == "" {
			return text
		}
	} else {
		dirs = hdcNonEmpty(dirs)
		if len(dirs) == 0 {
			return text
		}
	}
	if !strings.ContainsAny(text, "`/\\") {
		return text
	}
	dirKey := dirs[0]
	if len(dirs) > 1 {
		dirKey = strings.Join(dirs, "\x01")
	}
	key := hdcReplyLinkKey{dirs: dirKey, home: home, text: text}
	hdcLinkedMu.Lock()
	e, ok := hdcLinked[key]
	if !ok {
		if e, ok = hdcLinkedPrev[key]; ok {
			if len(hdcLinked) >= 512 {
				hdcLinkedPrev = hdcLinked
				hdcLinked = make(map[hdcReplyLinkKey]hdcLinkedText, 64)
			}
			hdcLinked[key] = e
		}
	}
	hdcLinkedMu.Unlock()
	if ok && (!e.missed || time.Since(e.at) < 5*time.Second) {
		return e.out
	}
	out, missed := hdcLinkFilePathsIn(text, dirs, home)
	hdcLinkedMu.Lock()
	if len(hdcLinked) >= 512 {
		hdcLinkedPrev = hdcLinked
		hdcLinked = make(map[hdcReplyLinkKey]hdcLinkedText, 64)
	}
	hdcLinked[key] = hdcLinkedText{out, missed, time.Now()}
	hdcLinkedMu.Unlock()
	return out
}

type hdcLinkedText struct {
	out    string
	missed bool
	at     time.Time
}

// hdcLinkFilePaths makes the paths in code in an agent's reply links,
// those of files that are here; code blocks stay as they are. missed
// is whether a path named no file.
func hdcLinkFilePaths(text, cwd, home string) (out string, missed bool) {
	return hdcLinkFilePathsIn(text, []string{cwd}, home)
}

// hdcNonEmpty is dirs without its empty ones.
func hdcNonEmpty(dirs []string) []string {
	out := dirs[:0:0]
	for _, d := range dirs {
		if d != "" {
			out = append(out, d)
		}
	}
	return out
}

// hdcLinkFilePathsIn is hdcLinkFilePaths with a path looked for in each
// of dirs in turn (fileLinkFind); an absolute one is taken as written.
func hdcLinkFilePathsIn(text string, dirs []string, home string) (out string, missed bool) {
	dirs = hdcNonEmpty(dirs)
	if len(dirs) == 0 || !strings.ContainsAny(text, "`/\\") {
		return text, false
	}
	lines := strings.SplitAfter(text, "\n")
	fence := ""
	for i, line := range lines {
		t := strings.TrimLeft(line, " ")
		if fence != "" {
			if mdFenceCloses(t, fence) {
				fence = ""
			}
			continue
		}
		if fence = mdFenceOpen(t); fence != "" { // md_fence.go
			continue
		}
		if !strings.ContainsAny(line, "`/\\") {
			continue
		}
		lines[i] = hdcLinkBarePathsIn(line, dirs, home)
		lines[i] = hdcInlineCodeRe.ReplaceAllStringFunc(lines[i], func(span string) string {
			code := span[1 : len(span)-1]
			if !hdcCodePathRe.MatchString(code) && !hdcLoosePath(code) && !hdcRootedCode(code) {
				return span
			}
			p, _, _ := hdcSplitLoc(code)
			if abs, tried := fileLinkFind(p, dirs, home); abs == "" && fileLinkFolder(p, home) == "" {
				missed = missed || len(tried) > 0
				return span
			}
			return "[" + span + "](<" + hdcFileScheme + url.PathEscape(code) + ">)"
		})
	}
	return strings.Join(lines, ""), missed
}

// hdcRootedCode is code that may name a folder by where it is: ~ (the
// home folder), or an absolute or ~ path, perhaps ending in a slash
// (fileLinkFolder: a folder opens in Finder / File Explorer).
func hdcRootedCode(code string) bool {
	return code == "~" || len(code) > 1 && fileLinkRooted(code) && !strings.ContainsAny(code, "\n<>|*?\"")
}

// hdcKeepRe is what a bare path is not looked for in: code, a Markdown
// link, an autolink, a web address.
var hdcKeepRe = lazyre.New("`[^`\n]+`|\\[[^\\]\n]*\\]\\([^)\n]*\\)|<[^>\n]+>|[A-Za-z][A-Za-z0-9+.-]*://\\S+")

// hdcBarePathRe is an absolute path written as plain text: at the start,
// or after a space or an opening mark. A Windows one (C:\Users\…, C:/…)
// too.
var hdcBarePathRe = lazyre.New(`(?:^|[\s(（:：，、])((?:~?/|~\\|[A-Za-z]:[\\/])[^\s` + "`" + `<>()\[\]{}"'，。；、！？）」》*|]+)`)

// hdcLinkBarePaths links the absolute paths a line names as plain text,
// those of files that are here (Discord: edc, a picture's path on its own
// line that a click did nothing on). The path keeps its look: its Markdown
// characters are escaped, not put in code.
func hdcLinkBarePaths(line, cwd, home string) string {
	return hdcLinkBarePathsIn(line, []string{cwd}, home)
}

func hdcLinkBarePathsIn(line string, dirs []string, home string) string {
	if !strings.ContainsAny(line, "/\\") {
		return line
	}
	var b strings.Builder
	last := 0
	plain := func(seg string) {
		locs := hdcBarePathRe.FindAllStringSubmatchIndex(seg, -1)
		at := 0
		for _, l := range locs {
			p := strings.TrimRight(seg[l[2]:l[3]], ".,:;!?")
			if strings.HasPrefix(strings.TrimPrefix(p, "~"), "//") {
				continue
			}
			if abs, _ := fileLinkFind(p, dirs, home); abs == "" && fileLinkFolder(p, home) == "" {
				continue
			}
			b.WriteString(seg[at:l[2]])
			b.WriteString("[" + hdcMDEscape(p) + "](<" + hdcFileScheme + url.PathEscape(p) + ">)")
			at = l[2] + len(p)
		}
		b.WriteString(seg[at:])
	}
	for _, k := range hdcKeepRe.FindAllStringIndex(line, -1) {
		plain(line[last:k[0]])
		b.WriteString(line[k[0]:k[1]])
		last = k[1]
	}
	plain(line[last:])
	return b.String()
}

// hdcMDEscape escapes what Markdown would read in a path.
func hdcMDEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\_*[]~", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// hdcFileLinkPath is the file a link in an agent's chat names, with its
// line and column, or "" for a link to elsewhere (the web, a heading).
func hdcFileLinkPath(link, cwd, home string) (abs string, line, col int) {
	abs, line, col, _ = hdcFileLinkPathIn(link, []string{cwd}, home)
	return abs, line, col
}

// hdcFileLinkPathIn is hdcFileLinkPath with the path looked for in each
// of dirs in turn; tried is where it was looked for, also when it was
// found nowhere (a link to elsewhere has none).
func hdcFileLinkPathIn(link string, dirs []string, home string) (abs string, line, col int, tried []string) {
	p, line, col, ok := hdcLinkLoc(link)
	if !ok {
		return "", 0, 0, nil
	}
	abs, tried = fileLinkFind(p, hdcNonEmpty(dirs), home)
	if abs == "" {
		return "", 0, 0, tried
	}
	return abs, line, col, tried
}

// hdcFolderLinkPath is the folder a link in an agent's chat names by
// where it is (fileLinkFolder), "" for any other link.
func hdcFolderLinkPath(link, home string) string {
	p, _, _, ok := hdcLinkLoc(link)
	if !ok {
		return ""
	}
	return fileLinkFolder(p, home)
}

// hdcLinkLoc is the path a link in an agent's chat names, with its line
// and column; false for a link to elsewhere (the web, a heading).
func hdcLinkLoc(link string) (p string, line, col int, ok bool) {
	switch {
	case strings.HasPrefix(link, hdcFileScheme):
		s, err := url.PathUnescape(strings.TrimPrefix(link, hdcFileScheme))
		if err != nil {
			return "", 0, 0, false
		}
		link = s
	case strings.HasPrefix(link, "file://"):
		u, err := url.Parse(link)
		if err != nil {
			return "", 0, 0, false
		}
		link = u.Path
		if u.Fragment != "" {
			link += "#" + u.Fragment
		}
	case strings.HasPrefix(link, "#") || strings.Contains(link, "://") || strings.HasPrefix(link, "mailto:"):
		return "", 0, 0, false
	default:
		if s, err := url.PathUnescape(link); err == nil {
			link = s
		}
	}
	p, line, col = hdcSplitLoc(fileLinkClean(link))
	return p, line, col, true
}

// edOpenAt opens path at line in the editor id, where the editor takes a
// line; otherwise as edOpen.
var edOpenAt = func(id, path string, line, col int) error {
	argv, u := edAtCommand(runtime.GOOS, id, path, line, col)
	switch {
	case len(argv) > 0:
		return edRun(argv[0], argv[1:]...)
	case u != "":
		return edShellOpen(u)
	}
	return edOpen(id, path)
}

// edShellOpen opens a URL with the system: ShellExecute on Windows, no
// cmd.exe (tests replace it).
var edShellOpen = func(u string) error {
	if !mygo.App.IsReady() {
		return nil
	}
	return mygo.Shell.OpenExternal(u)
}

// edAtCommand is how path opens at line in the editor id on goos: a
// program and its arguments, or else a URL the system opens; neither when
// there is no line or the editor takes none (edOpen then).
//
//   - macOS: the editor's URL (vscode://file/…:42), through open, as before;
//   - Windows and Linux: the editor's own program with --goto (Zed and
//     Sublime Text read path:line themselves). On Windows that is Code.exe,
//     not code.cmd (edProgram), and never `cmd /c start <url>`: cmd.exe
//     flashed a console window at each click (X: @Xezn_w), and VS Code
//     asks before opening a file a vscode:// URL names. The URL is left
//     only for an editor whose program isn't found, opened by ShellExecute.
func edAtCommand(goos, id, path string, line, col int) (argv []string, u string) {
	if line <= 0 || id == edFiles {
		return nil, ""
	}
	loc := path + ":" + strconv.Itoa(line)
	if col > 0 {
		loc += ":" + strconv.Itoa(col)
	}
	scheme := map[string]string{"vscode": "vscode", "cursor": "cursor", "windsurf": "windsurf", "vscode-insiders": "vscode-insiders"}[id]
	if goos == "darwin" {
		if scheme == "" {
			return nil, ""
		}
		return []string{"open", scheme + "://file" + filepath.ToSlash(loc)}, ""
	}
	var e edApp
	for _, x := range edApps {
		if x.id == id {
			e = x
		}
	}
	switch id {
	case "zed", "sublime":
		if p := edProgram(goos, e); p != "" {
			return []string{p, loc}, ""
		}
		return nil, ""
	}
	if scheme == "" {
		return nil, ""
	}
	if p := edProgram(goos, e); p != "" {
		return []string{p, "--goto", loc}, ""
	}
	if goos == "windows" {
		return nil, scheme + "://file/" + strings.ReplaceAll(loc, `\`, "/")
	}
	return nil, ""
}

// hdcPreviewsInDock is whether a file an agent linked is one to look at
// rather than edit: a picture, a Markdown note, a page or a PDF. Those
// open in the dock's preview, as Alma's own chat opens them; code and
// anything else still goes to the editor, at its line (Discord: Lifesign).
func hdcPreviewsInDock(abs string) bool {
	if _, kind := outKind(abs); kind == 1 {
		return true
	}
	return artIsMarkdown(abs) || artIsHTML(abs) || artExt(abs) == "pdf"
}

// hdcOpenFileLink opens a link in an agent's chat that names a file here,
// reporting whether it was one. A chat on another computer has its files
// there: its links are left to the browser. Code goes to the editor; a
// document, sheet, deck or media file to its own app (hdcOpensInApp), and
// so does every file when no editor is here; a program is shown in its
// folder. Cmd/Ctrl-click always takes the file to the editor. Right-click
// offers the rest (hdc_linkmenu.go).
func (a *App) hdcOpenFileLink(link string, mods ui.Modifiers) bool {
	sel := a.hdcFileSelection()
	if sel == nil || sel.Remote {
		return false
	}
	dirs := a.hdcLinkDirs(sel)
	abs, line, col, tried := hdcFileLinkPathIn(link, dirs, hdcHome())
	if abs == "" {
		if d := hdcFolderLinkPath(link, hdcHome()); d != "" { // a folder: Finder / File Explorer (a .app bundle reveals rather than launches)
			mxOpenDirOrReveal(d)
			return true
		}
		if strings.HasPrefix(link, hdcFileScheme) || len(tried) > 0 && len(dirs) > 1 {
			name, _ := url.PathUnescape(strings.TrimPrefix(link, hdcFileScheme))
			a.showToast(fileLinkNotFound(name, hdcFileLinkLooked(tried, dirs), func() string {
				return i18n.T("herdr.chat.fileGone", "That file isn't there anymore")
			}))
			return true
		}
		return false
	}
	a.hdcOpenLocalFile(abs, line, col, mods)
	return true
}

// hdcFileLinkLooked is the folders a relative path was looked for in;
// none for an absolute one (only its own place).
func hdcFileLinkLooked(tried, dirs []string) []string {
	if len(tried) < 2 {
		return nil
	}
	return dirs
}

// hdcOpenLocalFile opens a file of this computer a chat names as a click
// on its link does: a picture, note, page or PDF in the dock, a program
// shown in its folder, a document in its own app, code in the editor (at
// its line); Cmd/Ctrl takes it to the editor.
func (a *App) hdcOpenLocalFile(abs string, line, col int, mods ui.Modifiers) {
	id, _ := a.edFavorite()
	if mods&(ui.Super|ui.Ctrl) == 0 {
		switch {
		case hdcPreviewsInDock(abs):
			a.artOpenChatFile(abs)
			return
		case hdcRunsWhenOpened(abs): // never run by a click
			fileReveal(abs)
			return
		case hdcOpensInApp(abs) || id == edFiles: // a document, or no editor here
			a.fileOpenDefault(abs)
			return
		}
	}
	if err := edOpenAt(id, abs, line, col); err != nil {
		a.showError(err.Error())
	}
}

var hdcHomeDir = sync.OnceValue(func() string { h, _ := os.UserHomeDir(); return h })

// hdcHome is this computer's home folder.
func hdcHome() string { return hdcHomeDir() }

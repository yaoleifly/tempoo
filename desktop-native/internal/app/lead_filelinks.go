package app

// A lead's chat (docs/lead.md) names files its threads wrote, in their
// folders: `src/app.ts` in its reply is under the folder of the thread
// that wrote it, not the lead's own. Each click looked only in the lead's
// workspace and said "src/app.ts is not in this workspace" (X: @Xezn_w:
// "主会话应该能打开所有的东西，不管它在哪个工作区……派生其他会话的会话就应该
// 能够直接访问子会话的工作区"). A path in a chat is now looked for in the
// chat's own folder, then in the folders of the threads it leads (and of
// a herdr swarm's workers), then in the git checkouts those are in; an
// absolute path is taken as written, wherever it is.

import (
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// fileLinkUnquote strips matching surrounding quotes from a rooted path
// (e.g. `"/Users/me/Application Support/a.png"`), leaving anything else as-is.
func fileLinkUnquote(p string) string {
	if len(p) >= 3 && p[0] == '"' && p[len(p)-1] == '"' {
		inner := strings.TrimSpace(p[1 : len(p)-1])
		if fileLinkRooted(inner) || strings.HasPrefix(inner, "～/") || strings.HasPrefix(inner, `～\`) || inner == "～" {
			return inner
		}
	}
	return p
}

// rcInferHome infers a remote computer's home folder from a path under it
// (/Users/<name>/…, /home/<name>/…, /root/…, C:\Users\<name>\…), or "" if
// cwd is not under a recognized home directory.
func rcInferHome(cwd string) string {
	c := strings.TrimSpace(cwd)
	if c == "" {
		return ""
	}
	if strings.HasPrefix(c, "/") {
		clean := pathpkg.Clean(c)
		if clean == "/root" || strings.HasPrefix(clean, "/root/") {
			return "/root"
		}
		for _, pre := range []string{"/Users/", "/home/"} {
			if rest, ok := strings.CutPrefix(clean, pre); ok && rest != "" {
				user, _, _ := strings.Cut(rest, "/")
				if user != "" {
					return pre + user
				}
			}
		}
		return ""
	}
	if fileLinkDrive(c) {
		sep := c[2:3]
		norm := strings.ReplaceAll(c, `\`, "/")
		if len(norm) > 9 && strings.EqualFold(norm[2:9], "/users/") {
			rest := norm[9:]
			user, _, _ := strings.Cut(rest, "/")
			if user != "" {
				return c[:2] + sep + norm[3:8] + sep + user
			}
		}
	}
	return ""
}

// fileLinkClean is a path as a chat wrote it, in the form this computer
// opens: surrounding quotes on a rooted path dropped, Windows' \\?\ and //?/
// prefixes dropped (\\?\UNC\ back to \\), and a file URL's /C:/… back to C:/….
func fileLinkClean(p string) string {
	p = fileLinkUnquote(strings.TrimSpace(p))
	switch {
	case strings.HasPrefix(p, `\\?\UNC\`):
		p = `\\` + p[len(`\\?\UNC\`):]
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `//?/`):
		p = p[4:]
	}
	if len(p) > 3 && p[0] == '/' && fileLinkDrive(p[1:]) {
		p = p[1:]
	}
	if rest, ok := strings.CutPrefix(p, "～"); ok && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		p = "~" + rest // a Chinese IME's full-width tilde
	}
	return p
}

// fileLinkHomeRel is whether p is in the home folder as a chat writes it:
// ~, ~/… or, as Windows writes it, ~\….
func fileLinkHomeRel(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

// fileLinkRooted is whether p names its place on its own, wherever the
// chat is: absolute, or in the home folder.
func fileLinkRooted(p string) bool {
	return fileLinkHomeRel(p) || filepath.IsAbs(p) || strings.HasPrefix(p, "/") || fileLinkDrive(p)
}

// fileLinkIsDir reports whether path is a folder here, asked as hdcIsFile
// asks for a file (tests replace it).
var fileLinkIsDir = func(path string) bool { return pathIs(path, pathFolder) }

// fileLinkFolder is the folder p, as a chat wrote it, is on this computer
// when p is absolute or in the home folder (~ itself too) and names one;
// "" otherwise, and for a disk's root (`/` in a reply is a command or a
// route far more often than the root folder).
func fileLinkFolder(p, home string) string {
	p = fileLinkClean(p)
	if p == "" || len(p) > 1024 || strings.ContainsAny(p, "\n`") || !fileLinkRooted(p) {
		return ""
	}
	x := hdcResolvePath(p, "", home)
	if x == "" || filepath.Dir(x) == x || pathpkg.Dir(x) == x {
		return ""
	}
	if !fileLinkIsDir(x) {
		return ""
	}
	return x
}

// fileLinkDrive is whether p starts with a drive: C:\ or C:/.
func fileLinkDrive(p string) bool {
	return len(p) >= 3 && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z') && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// fileLinkPlaces is the folders a relative path of a chat is looked for
// in, in order: the chat's own, those of the threads it leads, then the
// git checkouts they are in (an agent in packages/app may name a path
// from the checkout's root); each once.
func fileLinkPlaces(own string, more []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(d string) {
		if d == "" {
			return
		}
		k := filepath.Clean(d)
		if seen[k] {
			return
		}
		seen[k] = true
		pathKnow(d)
		out = append(out, d)
	}
	add(own)
	for _, d := range more {
		add(d)
	}
	n := len(out)
	for i := 0; i < n; i++ {
		add(fileLinkGitRoot(out[i]))
	}
	return out
}

var (
	fileLinkGitMu    sync.Mutex
	fileLinkGitRoots = map[string]string{}
)

// fileLinkGitRoot is the root of the git checkout dir is inside, "" when
// dir is that root or in none. Asked once per folder.
var fileLinkGitRoot = func(dir string) string {
	if dir == "" {
		return ""
	}
	fileLinkGitMu.Lock()
	r, ok := fileLinkGitRoots[dir]
	if !ok {
		if len(fileLinkGitRoots) > 256 {
			fileLinkGitRoots = map[string]string{}
		}
		fileLinkGitRoots[dir] = "" // until the disk answers
	}
	fileLinkGitMu.Unlock()
	if ok {
		return r
	}
	late := false
	pathAsk(dir, func() {
		root := pathGitRoot(dir)
		fileLinkGitMu.Lock()
		defer fileLinkGitMu.Unlock()
		fileLinkGitRoots[dir], r = root, root
		if late && root != "" {
			pathFoundLate()
		}
	})
	fileLinkGitMu.Lock()
	defer fileLinkGitMu.Unlock()
	late = true
	return r
}

// fileLinkFind is the file p, as a chat wrote it, is on this computer:
// p itself when it is absolute or in the home folder (~/…, ~\… on
// Windows), wherever that is; else p under the first of dirs that has
// it. tried is every place looked at, the first of them the path as the
// chat's own folder reads it.
func fileLinkFind(p string, dirs []string, home string) (abs string, tried []string) {
	p = fileLinkClean(p)
	if p == "" {
		return "", nil
	}
	if filepath.IsAbs(p) || fileLinkHomeRel(p) {
		x := hdcResolvePath(p, "", home)
		if x == "" {
			return "", nil
		}
		if hdcIsFile(x) {
			return x, []string{x}
		}
		return "", []string{x}
	}
	for _, d := range dirs {
		x := hdcResolvePath(p, d, home)
		if x == "" {
			continue
		}
		tried = append(tried, x)
		if hdcIsFile(x) {
			return x, tried
		}
	}
	// An agent may name a file from the folder above its own:
	// `proj/notes.md` from inside proj. Each dir whose name p starts with
	// reads p from that dir's parent, so proj/proj/notes.md, which is not
	// there, is not the only place looked (Discord: Steven).
	first, rest, ok := strings.Cut(filepath.ToSlash(p), "/")
	if ok && first != "" && first != "." && first != ".." && rest != "" {
		for _, d := range dirs {
			dd := filepath.Clean(d)
			if filepath.Base(dd) != first || filepath.Dir(dd) == dd {
				continue
			}
			x := hdcResolvePath(rest, dd, home)
			if x == "" {
				continue
			}
			if hdcIsFile(x) {
				return x, append(tried, x)
			}
		}
	}
	return "", tried
}

// leadChildFolders is the folders, on this computer, of the threads the
// conversation ref leads: an Alma thread's workspace, a herdr chat's
// folder. A thread on another computer has none here.
func (a *App) leadChildFolders(ref string) []string {
	r := a.leadPeek(ref)
	if r == nil || r.links == nil {
		return nil
	}
	var out []string
	for _, ch := range r.links.Children {
		if d := a.leadChildFolder(ch); d != "" {
			out = append(out, d)
		}
	}
	return out
}

func (a *App) leadChildFolder(ch api.LeadChild) string {
	o := ch.Open
	if o.Computer != nil && o.Computer.ID != "" && o.Computer.ID != herdr.LocalHostID {
		return ""
	}
	switch {
	case o.ThreadID != "":
		if id := artTargetWorkspace(a.threadByID(o.ThreadID)); id != "" {
			if w := a.sbWorkspace(id); w != nil {
				return w.Path
			}
		}
	case o.Pane != "":
		return a.hdsPaneCwd(herdr.LocalHostID, o.Pane)
	}
	return ""
}

// hdsPaneCwd is the folder of a pane of host (one just made, before the
// store has it, too), "" when it is not known.
func (a *App) hdsPaneCwd(host, pane string) string {
	if pane == "" {
		return ""
	}
	if a.hds.reg != nil {
		if p := a.hds.reg.Store(host).State().Snapshot.FindPane(pane); p != nil {
			return p.Cwd
		}
	}
	if p := a.hdsFresh(host, pane); p != nil {
		return p.Cwd
	}
	return ""
}

// hdsSwarmFolders is the folders of the workers of the swarm pane
// coordinates on host (hds_swarms.go).
func (a *App) hdsSwarmFolders(host, pane string) []string {
	h := a.hds.swarms[host]
	if h == nil {
		return nil
	}
	var out []string
	for _, t := range h.teams {
		if t.Lead != pane {
			continue
		}
		for _, id := range t.Panes {
			if d := a.hdsPaneCwd(host, id); d != "" {
				out = append(out, d)
			}
		}
	}
	return out
}

// hdcLinkDirs is where the paths of a herdr chat on this computer are
// looked for: its folder, those of the threads it leads and of its
// swarm's workers, their git checkouts; none for a chat on another one.
func (a *App) hdcLinkDirs(sel *hdcSel) []string {
	if sel == nil || sel.Remote {
		return nil
	}
	more := a.leadChildFolders(leadSelRef(sel))
	more = append(more, a.hdsSwarmFolders(sel.HostID, sel.Pane.ID)...)
	return fileLinkPlaces(sel.Pane.Cwd, more)
}

// fileLinkNotFound is what a click on a path no folder has says: the
// folders it was looked for in, when there were several.
func fileLinkNotFound(name string, dirs []string, fallback func() string) string {
	if len(dirs) < 2 {
		return fallback()
	}
	return i18n.T("chat.fileReference.notFoundIn", "Couldn't find {{name}}. Looked in: {{places}}",
		"name", strings.TrimSpace(name), "places", strings.Join(dirs, ", "))
}

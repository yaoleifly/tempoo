package legion

// place.go finds the squad a folder belongs to (legion.ts squadAt).

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

var gitdirLine = lazyre.New(`(?m)^gitdir:\s*(.+?)\s*$`)

// squadAt is the squad of the folder nearest cwd: cwd or one above it, by
// its name or by being the same folder under another (a link, a drive's
// other spelling). A git worktree is its main checkout's project.
func squadAt(all []*Squad, cwd string) *Squad {
	if len(all) == 0 {
		return nil
	}
	infos := make([]os.FileInfo, len(all))
	for i, x := range all {
		infos[i], _ = os.Stat(x.Cwd)
	}
	from := func(dir string) *Squad {
		for {
			for _, x := range all {
				if x.Cwd == dir {
					return x
				}
			}
			if st, err := os.Stat(dir); err == nil {
				for i, x := range all {
					if infos[i] != nil && os.SameFile(infos[i], st) {
						return x
					}
				}
			}
			up := filepath.Dir(dir)
			if up == dir {
				return nil
			}
			dir = up
		}
	}
	cwd = filepath.Clean(cwd)
	if x := from(cwd); x != nil {
		return x
	}
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		real = cwd
	}
	if real != cwd {
		if x := from(real); x != nil {
			return x
		}
	}
	if main := mainCheckout(real); main != "" {
		return from(main)
	}
	return nil
}

// mainCheckout is the same folder in the main checkout of the git worktree
// dir is in, or "" when it isn't in one.
func mainCheckout(dir string) string {
	for d := dir; ; {
		dot := filepath.Join(d, ".git")
		if st, err := os.Stat(dot); err == nil {
			if st.IsDir() {
				return ""
			}
			raw, err := os.ReadFile(dot)
			if err != nil {
				return ""
			}
			m := gitdirLine.FindStringSubmatch(string(raw))
			if m == nil {
				return ""
			}
			git := filepath.FromSlash(m[1])
			if !filepath.IsAbs(git) {
				git = filepath.Join(d, git)
			}
			// <main>/.git/worktrees/<name>; a submodule's is under modules.
			trees := filepath.Dir(git)
			if filepath.Base(trees) != "worktrees" || filepath.Base(filepath.Dir(trees)) != ".git" {
				return ""
			}
			rel, err := filepath.Rel(d, dir)
			if err != nil {
				return ""
			}
			return filepath.Join(filepath.Dir(filepath.Dir(trees)), rel)
		}
		up := filepath.Dir(d)
		if up == d {
			return ""
		}
		d = up
	}
}

// noSquadHere says what to do in a folder without a squad, and which others
// there are.
func noSquadHere(all []*Squad, cwd string) string {
	msg := "no squad for " + cwd + ". Make one there: alma legion init"
	if len(all) == 0 {
		return msg
	}
	names := make([]string, len(all))
	for i, x := range all {
		names[i] = x.Name + " (" + x.Cwd + ")"
	}
	return msg + ". Or name another project's with --squad: " + strings.Join(names, ", ")
}

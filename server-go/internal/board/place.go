package board

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Where a board's chats run is kept as a workspace's name, and names repeat
// and change: with the name alone, a closed workspace's cards went to another
// one of that name, or to the only one whose name held it. So the folder the
// workspace had when it was picked is kept beside it (workspaceFolder), and
// it decides which workspace is meant.

// place is where a chat runs: a herdr workspace (its name or id, or a path),
// the folder that workspace had, and a folder of the place's own.
type place struct {
	workspace, folder, cwd string
	// keep is the field a workspace's folder is kept in, for a place that
	// has none yet.
	keep *string
}

func (p place) empty() bool { return p.workspace == "" && p.cwd == "" }

// boardPlace is where a board's chats run.
func boardPlace(b *Board) place {
	if b == nil {
		return place{}
	}
	p := place{workspace: b.Workspace, folder: b.WorkspaceFolder, cwd: b.Cwd, keep: &b.WorkspaceFolder}
	if p.folder == "" && p.workspace != "" && p.cwd == "" {
		p.folder = b.ProjectDir // the folder its workspace had when it was put there
	}
	return p
}

// placeOf is where a card's chat runs: its own place whole, else its board's
// whole, never the workspace of one with the folder of the other. A card
// with only a folder stays in its board's workspace while that holds it.
func placeOf(c *Card, b *Board, all []Workspace) place {
	if c.Workspace == "" && c.Cwd == "" {
		return boardPlace(b)
	}
	own := place{workspace: c.Workspace, folder: c.WorkspaceFolder, cwd: c.Cwd, keep: &c.WorkspaceFolder}
	if own.workspace != "" || b == nil || b.Workspace == "" {
		return own
	}
	p := boardPlace(b)
	folder := p.folder
	if ws, _ := p.find(all); ws != nil && ws.Folder != "" {
		folder = ws.Folder
	}
	if folder != "" && !holdsFolder(folder, own.cwd) {
		return own
	}
	p.cwd = own.cwd
	return p
}

// find is the open workspace a place means, nil when it is not open, or why
// it can't be told.
func (p place) find(all []Workspace) (*Workspace, error) {
	if p.workspace == "" {
		return nil, nil
	}
	// herdr gives a closed workspace's id to a new one, so an id counts only
	// while its folder agrees.
	for i := range all {
		if w := &all[i]; w.ID == p.workspace && (p.folder == "" || w.Folder == "" || relatedFolders(p.folder, w.Folder)) {
			return w, nil
		}
	}
	var named []*Workspace
	name := strings.ToLower(trim(p.workspace))
	for i := range all {
		if strings.ToLower(trim(all[i].Label)) == name {
			named = append(named, &all[i])
		}
	}
	if p.folder != "" {
		for _, w := range named {
			if sameFolder(p.folder, w.Folder) {
				return w, nil
			}
		}
		for i := range all { // renamed
			if sameFolder(p.folder, all[i].Folder) {
				return &all[i], nil
			}
		}
		// Its folder is unknown, or read off where its terminals are now.
		for _, w := range named {
			if w.Folder == "" || relatedFolders(p.folder, w.Folder) {
				return w, nil
			}
		}
		return nil, nil
	}
	if len(named) == 0 {
		return nil, nil
	}
	one := true
	for _, w := range named[1:] {
		one = one && sameFolder(named[0].Folder, w.Folder)
	}
	if one {
		return named[0], nil
	}
	if p.cwd != "" {
		var deepest *Workspace
		for _, w := range named {
			if holdsFolder(w.Folder, p.cwd) && (deepest == nil || len(w.Folder) > len(deepest.Folder)) {
				deepest = w
			}
		}
		return deepest, nil
	}
	return nil, bad(fmt.Sprintf("There are %d open workspaces called \"%s\". Pick the one meant in the board’s settings (or the card’s).", len(named), p.workspace))
}

// target is what herdr is told: a workspace, a folder, or both.
type target struct {
	workspace, cwd string
	// name is the workspace's name, for the chat.
	name string
	// fresh: no open workspace was found, so herdr opens one at cwd.
	fresh bool
}

func (p place) target(all []Workspace) (target, error) {
	if p.workspace == "" || FolderPath(p.workspace) != "" {
		return target{workspace: p.workspace, cwd: p.cwd, name: p.workspace}, nil
	}
	if len(all) == 0 { // not known here: herdr finds it, in the right folder
		cwd := p.cwd
		if cwd == "" {
			cwd = p.folder
		}
		return target{workspace: p.workspace, cwd: cwd, name: p.workspace, fresh: cwd != ""}, nil
	}
	ws, err := p.find(all)
	if err != nil {
		return target{}, err
	}
	if ws != nil {
		if p.keep != nil && *p.keep == "" {
			*p.keep = FolderPath(ws.Folder)
		}
		return target{workspace: ws.ID, cwd: p.cwd, name: ws.Label}, nil
	}
	if p.cwd == "" && p.folder == "" {
		return target{}, bad("The workspace \"" + p.workspace + "\" is not open any more. Pick another one, or a folder, in the board’s settings (or the card’s).")
	}
	t := target{cwd: p.cwd, fresh: true}
	if t.cwd == "" {
		if t.cwd = p.folder; !isDir(t.cwd) {
			return target{}, bad("The workspace \"" + p.workspace + "\" is not open, and its folder " + p.folder + " is not there. Pick another one in the board’s settings (or the card’s).")
		}
	}
	// A workspace opened there gets its name, unless herdr would take another
	// open one for it: it also goes by a part of a name.
	name := strings.ToLower(trim(p.workspace))
	for _, w := range all {
		if strings.Contains(strings.ToLower(w.Label), name) || holdsFolder(w.Folder, t.cwd) {
			return t, nil
		}
	}
	t.workspace, t.name = p.workspace, p.workspace
	return t, nil
}

// spaces are the ids of the open workspaces whose chats are a place's: its
// own one, those of its folder, and its repo's worktrees. nil is all of them:
// for no place, and when herdr's workspaces are not known here.
func (p place) spaces(all []Workspace) (map[string]bool, error) {
	if p.empty() || len(all) == 0 {
		return nil, nil
	}
	ws, err := p.find(all)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	root := FolderPath(p.cwd)
	if root == "" {
		root = FolderPath(p.workspace)
	}
	if root == "" {
		root = p.folder
	}
	repo := ""
	if ws != nil {
		ids[ws.ID], repo = true, ws.Repo
		if ws.Folder != "" {
			root = ws.Folder
		}
	}
	if repo == "" {
		repo = root
	}
	if ws == nil && root == "" {
		_, err := p.target(all) // says that it is not open
		return ids, err
	}
	for _, w := range all {
		if holdsFolder(root, w.Folder) || relatedFolders(root, w.Folder) || sameFolder(repo, w.Repo) {
			ids[w.ID] = true
		}
	}
	return ids, nil
}

// keepFolder keeps the folder of the workspace in *folder that was just set:
// the one given, else that of the open workspace it names.
func (s *Service) keepFolder(in *jsonx.Object, workspace, before, cwd string, folder *string) error {
	given, err := optional(in, "workspaceFolder")
	if err != nil {
		return err
	}
	if workspace == "" || FolderPath(workspace) != "" {
		*folder = ""
		return nil
	}
	if dir := FolderPath(given.v); given.set && dir != "" {
		*folder = dir
		return nil
	}
	if workspace == before && !given.clear && *folder != "" && isDir(*folder) {
		return nil
	}
	if workspace != before || given.clear {
		*folder = ""
	}
	all := s.workspaces()
	ws, err := place{workspace: workspace, cwd: cwd}.find(all)
	if ws == nil && err == nil { // just typed: a part of the name will do
		for i := range all {
			if strings.Contains(strings.ToLower(all[i].Label), strings.ToLower(workspace)) {
				if ws != nil {
					ws = nil
					break
				}
				ws = &all[i]
			}
		}
	}
	if ws != nil {
		if dir := FolderPath(ws.Folder); dir != "" {
			*folder = dir
		}
	}
	return nil
}

// ── Folders ─────────────────────────────────────────────────────────

func folderKey(p string) string {
	if p = FolderPath(p); runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func holdsKey(dir, p string) bool {
	return dir != "" && p != "" && (dir == p || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator)))
}

// holdsFolder reports whether p is dir or in it, links followed.
func holdsFolder(dir, p string) bool {
	d, q := folderKey(dir), folderKey(p)
	if d == "" || q == "" {
		return false
	}
	if holdsKey(d, q) {
		return true
	}
	rd, err1 := filepath.EvalSymlinks(d)
	rq, err2 := filepath.EvalSymlinks(q)
	return err1 == nil && err2 == nil && holdsKey(folderKey(rd), folderKey(rq))
}

func sameFolder(a, b string) bool { return holdsFolder(a, b) && holdsFolder(b, a) }

// relatedFolders reports whether one of two folders is the other or holds it;
// home and / hold everything, so they are only themselves.
func relatedFolders(a, b string) bool {
	if sameFolder(a, b) {
		return true
	}
	return !broadFolder(FolderPath(a)) && !broadFolder(FolderPath(b)) && (holdsFolder(a, b) || holdsFolder(b, a))
}

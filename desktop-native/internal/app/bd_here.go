package app

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// bdHereAt is where the person is: the herdr workspace (by name) and the
// folder of the conversation last shown on that computer, else the open
// chat's project folder on this one. A board follows the project it is
// opened from, so New board starts there and the Boards entry shows that
// project's board (Discord: Sloan).
type bdHereAt struct {
	ws, cwd string
	// dir: that workspace's own folder, when it has one.
	dir string
	// host: the other computer a herdr chat in the dock is on ("" for this
	// one), so the dock keeps its board apart (bdDockScope).
	host string
}

func (a *App) bdHere(st *bdState) bdHereAt {
	var h bdHereAt
	if pn := a.hds.held; pn != nil && a.hds.heldHost == st.host {
		h.cwd = pn.Cwd
		if a.hds.reg != nil {
			if s := a.hds.reg.Store(st.host); s != nil {
				for _, w := range s.State().Snapshot.Workspaces {
					if w.ID == pn.WorkspaceID || slices.Contains(w.Also, pn.WorkspaceID) {
						h.ws, h.dir = w.Label, w.Folder
						break
					}
				}
			}
		}
	}
	if h.ws == "" && h.cwd == "" && st.host == herdr.LocalHostID {
		if id, _ := a.palWorkspace(); id != "" {
			if w := a.sbWorkspace(id); w != nil {
				h.cwd = w.Path
			}
		}
	}
	return h
}

// place is New board's place: the workspace's name, else the folder.
func (h bdHereAt) place() string {
	if h.ws != "" {
		return bdSpacePlace(h.ws, h.dir)
	}
	return h.cwd
}

// bdBoardHere is the board whose place is h: by its workspace's folder, by
// the workspace's name, else by folder. "" when none is.
func bdBoardHere(boards []bdBoard, h bdHereAt) string {
	dir := bdCleanDir(h.dir)
	if dir == "" && h.ws == "" {
		dir = bdCleanDir(h.cwd)
	}
	if dir != "" {
		for _, bd := range boards {
			if bd.Workspace != "" && bdCleanDir(bd.SpaceDir) == dir {
				return bd.ID
			}
		}
	}
	if h.ws != "" {
		for _, bd := range boards {
			if bd.Workspace == h.ws && !bdOther(bd, h) {
				return bd.ID
			}
		}
	}
	if cwd := bdCleanDir(h.cwd); cwd != "" {
		for _, bd := range boards {
			if bd.Workspace == "" && bdCleanDir(bd.Cwd) == cwd {
				return bd.ID
			}
		}
	}
	return ""
}

// bdOther: bd is of another project that only shares h's name: both folders
// are known and neither holds the other.
func bdOther(bd bdBoard, h bdHereAt) bool {
	at, dir := bdCleanDir(bd.SpaceDir), bdCleanDir(h.dir)
	return bd.Workspace == h.ws && at != "" && dir != "" && !lgUnder(at, dir) && !lgUnder(dir, at)
}

func bdCleanDir(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

// bdProjectDirs is the Alma projects' folders, for the place list.
func (a *App) bdProjectDirs() []string {
	var out []string
	for _, w := range a.sb.workspaces {
		if w.Path == "" || w.IsTemporary || w.IsWorktree || w.RemoteHostID != nil {
			continue
		}
		out = append(out, w.Path)
	}
	return out
}

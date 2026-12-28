package herdr

import (
	"slices"
	"strings"
)

// The Tree workspace style: the conversations under the folders they are
// really in, as a file tree shows them (Discord: 许浩然). iOS has the same
// rules in Agents/FolderTree.swift, Android in agents/FolderTree.kt; their
// tests hold the same cases.

// TreeRow is one conversation to place: its row's id, and the folder its
// agent is in on Machine ("" for this computer).
type TreeRow struct{ ID, Dir, Machine string }

// TreeSpace is a workspace, whose own folder in the tree answers its menu.
// One with no conversation (Empty) keeps its folder in the tree.
type TreeSpace struct {
	ID, Dir, Machine string
	Empty            bool
}

// TreeFolder is a folder of the tree. Folders that only lead to one other
// are drawn as one ("workspace/projects").
type TreeFolder struct {
	Key     string // what its fold is remembered by
	Name    string
	Path    string // "" for another machine's own row
	Machine string // set on another machine's own row
	Space   string // the workspace whose folder this is, "" for none
	Folders []*TreeFolder
	Rows    []string // the conversations right in it, in the order given
	Count   int      // the conversations in it and below
}

type treeNode struct {
	seg   string
	path  string
	space string
	keep  bool // an empty workspace's folder
	kids  []*treeNode
	rows  []string
}

func (n *treeNode) kid(seg, path string, fold, add bool) *treeNode {
	for _, k := range n.kids {
		if k.seg == seg || fold && strings.EqualFold(k.seg, seg) {
			return k
		}
	}
	if !add {
		return nil
	}
	k := &treeNode{seg: seg, path: path}
	n.kids = append(n.kids, k)
	return k
}

// treeSplit takes a folder's path apart: what it hangs from ("/", "C:",
// `\\server\share`, "~"), the folders below it, and whether it is a Windows
// path. ok is false for what is no full path.
func treeSplit(dir string) (root string, segs []string, win, ok bool) {
	dir = strings.TrimSpace(dir)
	rest := dir
	switch {
	case len(dir) >= 2 && dir[1] == ':' && (dir[0]|0x20 >= 'a' && dir[0]|0x20 <= 'z'):
		root, rest, win = strings.ToUpper(dir[:1])+":", dir[2:], true
	case strings.HasPrefix(dir, `\\`):
		win = true
		parts := strings.FieldsFunc(dir, isSlash)
		if len(parts) < 2 {
			return "", nil, false, false
		}
		return `\\` + parts[0] + `\` + parts[1], parts[2:], true, true
	case strings.HasPrefix(dir, "/"):
		root = "/"
	case dir == "~" || strings.HasPrefix(dir, "~/"):
		root, rest = "~", dir[1:]
	default:
		return "", nil, false, false
	}
	if win {
		segs = strings.FieldsFunc(rest, isSlash)
	} else {
		segs = strings.FieldsFunc(rest, func(r rune) bool { return r == '/' })
	}
	segs = slices.DeleteFunc(segs, func(s string) bool { return s == "." })
	return root, segs, win, true
}

func isSlash(r rune) bool { return r == '/' || r == '\\' }

func treeJoin(base, seg string, win bool) string {
	switch {
	case win:
		return base + `\` + seg
	case base == "/":
		return "/" + seg
	}
	return base + "/" + seg
}

// treeHome is whether path is a home folder, and whether it is above one:
// both too common to be worth a row.
func treeHome(path string) (home, above bool) {
	root, segs, win, ok := treeSplit(path)
	switch {
	case !ok:
		return false, path == ""
	case len(segs) == 0:
		return root == "~", root != "~"
	case root == "~" || strings.HasPrefix(root, `\\`):
		return false, false
	case win && strings.EqualFold(segs[0], "Users"), !win && (segs[0] == "Users" || segs[0] == "home"):
		return len(segs) == 2, len(segs) == 1
	}
	return !win && segs[0] == "root" && len(segs) == 1, false
}

// treeName is a full path as a top row says it: the home folder as ~.
func treeName(path string) string {
	if root, segs, win, ok := treeSplit(path); ok && win && len(segs) >= 2 && !strings.HasPrefix(root, `\\`) && strings.EqualFold(segs[0], "Users") {
		return strings.Join(append([]string{"~"}, segs[2:]...), `\`)
	}
	return ShortCwd(path)
}

// treeOf is one computer's folders, and its conversations in none known.
type treeOf struct {
	machine string
	root    treeNode
	win     bool
	loose   []string
}

// at is dir's place, made when it isn't there yet and add says so.
func (t *treeOf) at(dir string, add bool) *treeNode {
	root, segs, win, ok := treeSplit(dir)
	if !ok {
		return nil
	}
	t.win = t.win || win
	n, path := &t.root, root
	for i, seg := range append([]string{root}, segs...) {
		if i > 0 {
			path = treeJoin(path, seg, win)
		}
		if n = n.kid(seg, path, win, add); n == nil {
			return nil
		}
	}
	return n
}

// FolderTree is the tree of rows: the folders and conversations at its top
// are the returned folder's. byName sorts folders by name; otherwise they
// stand in the order their first conversation or workspace came.
//
// The way down that every conversation shares is left out, so the first rows
// are where they part. A conversation whose folder isn't known is at the top.
func FolderTree(rows []TreeRow, spaces []TreeSpace, byName bool) *TreeFolder {
	var trees []*treeOf
	of := func(machine string) *treeOf {
		for _, t := range trees {
			if t.machine == machine {
				return t
			}
		}
		t := &treeOf{machine: machine}
		trees = append(trees, t)
		return t
	}
	for _, r := range rows {
		t := of(r.Machine)
		if n := t.at(r.Dir, true); n != nil {
			n.rows = append(n.rows, r.ID)
		} else {
			t.loose = append(t.loose, r.ID)
		}
	}
	for _, s := range spaces {
		if s.Empty {
			if n := of(s.Machine).at(s.Dir, true); n != nil {
				n.keep = true
			}
		}
	}
	for _, s := range spaces {
		if n := of(s.Machine).at(s.Dir, false); n != nil && n.space == "" {
			n.space = s.ID
		}
	}
	top := &TreeFolder{}
	for _, t := range trees {
		if t.machine == "" {
			t.fill(top, byName)
		}
	}
	for _, t := range trees { // each other machine is a row of its own
		if t.machine != "" && len(t.root.kids)+len(t.loose) > 0 {
			f := &TreeFolder{Key: t.machine, Name: t.machine, Machine: t.machine}
			t.fill(f, byName)
			top.Folders = append(top.Folders, f)
		}
	}
	top.count()
	return top
}

// fill puts what is on t's computer into f, past the folders it all shares.
func (t *treeOf) fill(f *TreeFolder, byName bool) {
	n := &t.root
	for len(n.rows) == 0 && !n.keep && len(n.kids) == 1 {
		k := n.kids[0]
		home, above := treeHome(k.path)
		if k.keep || !home && !above && (len(k.kids) == 0 || len(k.rows) > 0) {
			break
		}
		n = k
	}
	_, above := treeHome(n.path)
	t.folders(f, n, byName, above)
	f.Rows = append(f.Rows, t.loose...)
}

// folders is n's conversations and folders in f; whole says to name the
// folders by their full path (nothing over them says where they are).
func (t *treeOf) folders(f *TreeFolder, n *treeNode, byName, whole bool) {
	f.Rows = append(f.Rows, n.rows...)
	sep := "/"
	if t.win {
		sep = `\`
	}
	for _, k := range n.kids {
		name, space := k.seg, k.space
		for len(k.rows) == 0 && !k.keep && len(k.kids) == 1 {
			k = k.kids[0]
			name += sep + k.seg
			if k.space != "" {
				space = k.space
			}
		}
		if whole {
			name = treeName(k.path)
		}
		kf := &TreeFolder{Key: t.machine + "|" + k.path, Name: name, Path: k.path, Space: space}
		t.folders(kf, k, byName, false)
		f.Folders = append(f.Folders, kf)
	}
	if byName {
		slices.SortStableFunc(f.Folders, func(a, b *TreeFolder) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	}
}

func (f *TreeFolder) count() int {
	f.Count = len(f.Rows)
	for _, k := range f.Folders {
		f.Count += k.count()
	}
	return f.Count
}

// Around are the keys of the folders that hold row id, from the top.
func (f *TreeFolder) Around(id string) []string {
	if slices.Contains(f.Rows, id) {
		return []string{}
	}
	for _, k := range f.Folders {
		if in := k.Around(id); in != nil {
			return append([]string{k.Key}, in...)
		}
	}
	return nil
}

package board

// project.go is project.ts and BoardService's "Boards in a project"
// (docs/board.md): a board with ProjectDir lives in
// <ProjectDir>/.alma/boards.json as well as in boards.json. The project
// file holds what a team shares through git, with sorted keys, boards and
// cards sorted by id and two-space indents, the same bytes as Node writes;
// what only this computer knows stays in boards.json.

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ProjectFileVersion is the project file's "version".
const ProjectFileVersion = 1

// ProjectFile is where a project keeps its boards, under its folder.
func ProjectFile(dir string) string { return filepath.Join(dir, ".alma", "boards.json") }

// Workspace is a herdr workspace and the folder its code is in ("" for none).
type Workspace struct{ ID, Label, Folder, Repo string }

// workspaceHost is a Host that knows herdr's workspaces' folders.
type workspaceHost interface{ Workspaces() []Workspace }

// projectState is what is known of a project's boards file: as it was last
// read or written.
type projectState struct {
	// stamp is stampOf() when read or written: another means someone else
	// changed it.
	stamp string
	// text is the file as this service would write it now: a save writes
	// only when that changes.
	text string
	// foreign is the boards in the file kept elsewhere (another checkout
	// of the same repo): written back untouched.
	foreign map[string]*jsonx.Object
	// broken: the file is there but is not JSON (a merge conflict); it is
	// neither read nor written until it is fixed.
	broken bool
}

// lessJS is a < b on JS strings (UTF-16 code units), as Array.sort and
// project.ts byId compare them.
func lessJS(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

// sortKeys is v with every object's keys sorted, all the way down.
func sortKeys(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = sortKeys(e)
		}
		return out
	case *jsonx.Object:
		if x == nil {
			return v
		}
		keys := x.Keys()
		sort.SliceStable(keys, func(i, j int) bool { return lessJS(keys[i], keys[j]) })
		out := jsonx.NewRecord(len(keys))
		for _, k := range keys {
			out.Set(k, sortKeys(x.Val(k)))
		}
		return out
	}
	return v
}

// RenderProjectFile is the project file's text for these board entries:
// sorted keys, boards by id, two-space indents, a final newline.
func RenderProjectFile(boards []*jsonx.Object) []byte {
	list := append([]*jsonx.Object(nil), boards...)
	sort.SliceStable(list, func(i, j int) bool {
		return lessJS(jsonx.ToString(list[i].Val("id")), jsonx.ToString(list[j].Val("id")))
	})
	arr := make([]any, len(list))
	for i, b := range list {
		arr[i] = b
	}
	root := jsonx.NewRecord(2)
	root.Set("version", float64(ProjectFileVersion))
	root.Set("boards", arr)
	return append(jsonx.MarshalIndent(sortKeys(root), "  "), '\n')
}

// ParseProjectFile is the board entries in a project file (entries without
// an id and a name are left out); ok is false when it is not one.
func ParseProjectFile(raw []byte) (boards []*jsonx.Object, ok bool) {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil, false
	}
	root, isObj := jsonx.AsObject(v)
	if !isObj {
		return nil, false
	}
	list, _ := root.Val("boards").([]any)
	boards = []*jsonx.Object{}
	for _, x := range list {
		o, isObj := jsonx.AsObject(x)
		if isObj && str(o, "id") != "" && str(o, "name") != "" {
			boards = append(boards, o)
		}
	}
	return boards, true
}

// FolderPath is a folder as given ("~/code/app/"), absolute and clean; ""
// when it is not an absolute path.
func FolderPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// stampOf is what a file is now (its mtime and size), "" when it is not
// there: another one means it is read again.
func stampOf(file string) string {
	st, err := os.Stat(file)
	if err != nil {
		return ""
	}
	return strconv.FormatInt(st.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(st.Size(), 10)
}

// broadFolder: a folder too broad to be a project (a workspace opened at
// home or at /).
func broadFolder(dir string) bool {
	if filepath.Dir(dir) == dir {
		return true
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = os.Getenv("USERPROFILE")
	}
	return home != "" && dir == FolderPath(home)
}

func (s *Service) shown(c *Card) bool { return !s.absent[c.ID] && !s.absent[c.BoardID] }

func (s *Service) workspaces() []Workspace {
	if h, ok := s.host().(workspaceHost); ok {
		return h.Workspaces()
	}
	return nil
}

// projectDirOf is the folder a board's project file goes in: its folder,
// else its herdr workspace's; or why there is none.
func (s *Service) projectDirOf(b *Board) (string, error) {
	return BoardFolder(b.Cwd, b.Workspace, b.WorkspaceFolder, s.workspaces)
}

// BoardFolder is projectDirOf for a board's cwd, workspace and the folder
// kept for that, with herdr's workspaces read only when they are needed.
func BoardFolder(cwd, workspace, folder string, workspaces func() []Workspace) (string, error) {
	dir := FolderPath(cwd)
	if dir == "" && workspace != "" {
		if dir = FolderPath(workspace); dir == "" {
			dir = FolderPath(folder)
		}
		if dir == "" {
			ws, err := place{workspace: workspace}.find(workspaces())
			if err != nil {
				return "", err
			}
			if ws != nil {
				dir = FolderPath(ws.Folder)
			}
		}
	}
	if dir == "" {
		return "", bad("a board kept in its project needs a folder, or a herdr workspace with one")
	}
	if !isDir(dir) {
		return "", bad(dir + " is not a folder on this computer")
	}
	if broadFolder(dir) {
		return "", bad(dir + " is not a project folder")
	}
	return dir, nil
}

// bindProject keeps a board in dir's project file from the next save on,
// with the boards already there.
func (s *Service) bindProject(b *Board, dir string) {
	s.syncDir(dir)
	if st := s.projects[dir]; st != nil {
		delete(st.foreign, b.ID)
	}
	b.ProjectDir = dir
}

// unbindProject takes a board out of its project: every card it shows
// stays, in boards.json.
func (s *Service) unbindProject(b *Board) {
	b.ProjectDir = ""
	// Cards its project no longer has would come back with nothing to hide them.
	var cards []*Card
	for _, c := range s.cards {
		if c.BoardID == b.ID && s.absent[c.ID] {
			removeDir(s.cardDir(c))
			removeDir(s.thumbDir(c))
			delete(s.absent, c.ID)
			continue
		}
		cards = append(cards, c)
	}
	s.cards = cards
}

// projectDirs is the folders whose project files may hold boards: those
// boards are kept in, then herdr's workspaces', then boards' own.
func (s *Service) projectDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(dir string, check bool) {
		if dir == "" || seen[dir] || (check && broadFolder(dir)) {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	for _, b := range s.boards {
		add(b.ProjectDir, false)
	}
	for _, w := range s.workspaces() {
		add(FolderPath(w.Folder), true)
	}
	for _, b := range s.boards {
		add(FolderPath(b.Cwd), true)
	}
	return dirs
}

// syncProjects reads the project files that changed since they were last
// read or written (a pull, a teammate's edit, a branch switch).
func (s *Service) syncProjects() {
	touched := []string{}
	listed := false
	for _, dir := range s.projectDirs() {
		t, l, ok := s.syncDir(dir)
		if !ok {
			continue
		}
		for _, id := range t {
			if !contains(touched, id) {
				touched = append(touched, id)
			}
		}
		listed = listed || l
	}
	if len(touched) == 0 && !listed {
		return
	}
	s.save()
	if listed {
		s.changed("")
	}
	for _, id := range touched {
		s.changed(id)
	}
}

// syncDir reads dir's project file when it changed. The file wins for what
// it shares; a board or card it no longer has is hidden, its chats and
// history kept, until it is back. A board new to Alma joins, kept in dir.
// ok is false when nothing was read.
func (s *Service) syncDir(dir string) (touched []string, listed, ok bool) {
	file := ProjectFile(dir)
	stamp := stampOf(file)
	state := s.projects[dir]
	if state != nil && state.stamp == stamp {
		return nil, false, false
	}
	// An unmounted drive or a folder gone: its boards stay as they were.
	if !isDir(dir) {
		return nil, false, false
	}
	entries := []*jsonx.Object{}
	if stamp != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, false, false
		}
		var parsed bool
		if entries, parsed = ParseProjectFile(raw); !parsed {
			next := &projectState{stamp: stamp, foreign: map[string]*jsonx.Object{}, broken: true}
			if state != nil {
				next.text, next.foreign = state.text, state.foreign
			}
			if state == nil || !state.broken {
				log.Printf("[board] %s is not a boards file; it is left alone until it is fixed", file)
			}
			s.projects[dir] = next
			return nil, false, false
		}
	}
	foreign := map[string]*jsonx.Object{}
	present := map[string]bool{}
	for _, e := range entries {
		id := str(e, "id")
		var b *Board
		for _, x := range s.boards {
			if x.ID == id {
				b = x
				break
			}
		}
		// Kept elsewhere (another checkout of this repo) or only in boards.json: written back as it is.
		if b != nil && b.ProjectDir != dir {
			foreign[id] = e
			continue
		}
		if present[id] {
			continue
		}
		present[id] = true
		if b == nil {
			at := s.nowIso()
			b = &Board{ID: id, Name: str(e, "name"), Cwd: dir, ProjectDir: dir, CreatedAt: at, UpdatedAt: at}
			s.boards = append(s.boards, b)
			listed = true
		} else if s.absent[id] {
			delete(s.absent, id)
			listed = true
		}
		if s.mergeBoard(b, e) {
			touched = append(touched, id)
		}
	}
	for _, b := range s.boards {
		if b.ProjectDir != dir || present[b.ID] || s.absent[b.ID] {
			continue
		}
		s.absent[b.ID] = true
		listed = true
		touched = append(touched, b.ID)
	}
	next := &projectState{stamp: stamp, foreign: foreign}
	s.projects[dir] = next
	next.text = s.renderProject(dir)
	return touched, listed, true
}

// sharedStr is a string a project file shares: one with more than spaces.
func sharedStr(o *jsonx.Object, k string) string {
	v, _ := o.Val(k).(string)
	if trim(v) == "" {
		return ""
	}
	return v
}

// sharedAgent is an agent as a project file has it: one Alma knows, else
// none (a file is read, never refused).
func sharedAgent(o *jsonx.Object) string {
	v, _ := o.Val("agent").(string)
	if isValidAgent(v) {
		return v
	}
	return ""
}

// mergeBoard takes what a project file shares for b and its cards; true
// when anything changed.
func (s *Service) mergeBoard(b *Board, e *jsonx.Object) bool {
	changed := false
	put := func(p *string, v string) {
		if *p != v {
			*p = v
			changed = true
		}
	}
	keep := func(p *string, o *jsonx.Object, k string) {
		if v, _ := o.Val(k).(string); v != "" {
			put(p, v)
		}
	}
	if name := clip(trim(str(e, "name")), titleMax); name != "" {
		put(&b.Name, name)
	}
	put(&b.Agent, sharedAgent(e))
	put(&b.Model, sharedStr(e, "model"))
	pause := ""
	if p, isStr := e.Val("pause").(string); isStr {
		if ranges, ok := ParsePause(p); ok && len(ranges) > 0 {
			parts := make([]string, len(ranges))
			for i, r := range ranges {
				parts[i] = formatRange(r)
			}
			pause = strings.Join(parts, ", ")
		}
	}
	put(&b.Pause, pause)
	if a, isBool := e.Val("archiveDone").(bool); isBool {
		if b.ArchiveDone == nil || *b.ArchiveDone != a {
			b.ArchiveDone = &a
			changed = true
		}
	} else if b.ArchiveDone != nil {
		b.ArchiveDone = nil
		changed = true
	}
	if w, isBool := e.Val("worktrees").(bool); isBool {
		if b.Worktrees == nil || *b.Worktrees != w {
			b.Worktrees = &w
			changed = true
		}
	} else if b.Worktrees != nil {
		b.Worktrees = nil
		changed = true
	}
	put(&b.WorktreeBase, sharedStr(e, "worktreeBase"))
	put(&b.SquadID, sharedStr(e, "squadId"))
	if v := verifyFromAny(e.Val("verify")); !sameJSON(b.Verify, v) {
		b.Verify = v
		changed = true
	}
	if p := autopilotFromAny(e.Val("autopilot")); !sameJSON(b.Autopilot, p) {
		b.Autopilot = p
		changed = true
	}
	if sync := IssueSyncFrom(e.Val("issues")); !sameSync(b.Issues, sync) {
		b.Issues = sync
		changed = true
	}
	if b.Issues == nil {
		b.IssuesError = ""
	}
	if link := ProjectLinkFrom(e.Val("projectSync")); !sameLink(b.ProjectSync, link) {
		b.ProjectSync = link
		changed = true
	}
	if b.ProjectSync == nil {
		b.ProjectSyncError = ""
	}
	keep(&b.CreatedAt, e, "createdAt")
	keep(&b.UpdatedAt, e, "updatedAt")

	seen := map[string]bool{}
	list, _ := e.Val("cards").([]any)
	for _, x := range list {
		ce, isObj := jsonx.AsObject(x)
		if !isObj {
			continue
		}
		id, _ := ce.Val("id").(string)
		title := ""
		if t, isStr := ce.Val("title").(string); isStr {
			title = clip(trim(t), titleMax)
		}
		if id == "" || title == "" || seen[id] {
			continue
		}
		var c *Card
		for _, y := range s.cards {
			if y.ID == id {
				c = y
				break
			}
		}
		if c != nil && c.BoardID != b.ID {
			continue
		}
		seen[id] = true
		if c == nil {
			at := s.nowIso()
			c = &Card{ID: id, BoardID: b.ID, Title: title, Column: "todo", CreatedAt: at, UpdatedAt: at}
			s.cards = append(s.cards, c)
			changed = true
		} else if s.absent[id] {
			delete(s.absent, id)
			changed = true
		}
		put(&c.Title, title)
		body, _ := ce.Val("body").(string)
		put(&c.Body, body)
		if col, _ := ce.Val("column").(string); colIndex(col) >= 0 {
			put(&c.Column, col)
		}
		if n, isNum := ce.Val("order").(float64); isNum && n >= 0 && n == float64(int(n)) {
			if c.Order != int(n) {
				c.Order = int(n)
				changed = true
			}
		}
		put(&c.Agent, sharedAgent(ce))
		put(&c.Model, sharedStr(ce, "model"))
		put(&c.ReasoningEffort, strings.ToLower(trim(sharedStr(ce, "reasoningEffort"))))
		put(&c.WorktreeMode, strings.ToLower(trim(sharedStr(ce, "worktreeMode"))))
		put(&c.WorktreeBase, sharedStr(ce, "worktreeBase"))
		if v := verifyFromAny(ce.Val("verify")); !sameJSON(c.Verify, v) {
			c.Verify = v
			changed = true
		}
		if p := autopilotFromAny(ce.Val("autopilot")); !sameJSON(c.Autopilot, p) {
			c.Autopilot = p
			changed = true
		}
		if ref := IssueRefFrom(ce.Val("issue")); !sameRef(c.Issue, ref) {
			c.Issue = ref
			changed = true
		}
		if ref := ItemRefFrom(ce.Val("item")); !sameItemRef(c.Item, ref) {
			c.Item = ref
			changed = true
		}
		keep(&c.CreatedAt, ce, "createdAt")
		keep(&c.UpdatedAt, ce, "updatedAt")
		put(&c.StartedAt, sharedStr(ce, "startedAt"))
		put(&c.FinishedAt, sharedStr(ce, "finishedAt"))
	}
	for _, c := range s.cards {
		if c.BoardID != b.ID || seen[c.ID] || s.absent[c.ID] {
			continue
		}
		s.absent[c.ID] = true
		changed = true
	}
	return changed
}

// projectEntry is a board as its project file has it.
func (s *Service) projectEntry(b *Board) *jsonx.Object {
	var cards []*Card
	for _, c := range s.cards {
		if c.BoardID == b.ID && s.shown(c) {
			cards = append(cards, c)
		}
	}
	sort.SliceStable(cards, func(i, j int) bool { return lessJS(cards[i].ID, cards[j].ID) })
	list := make([]any, len(cards))
	for i, c := range cards {
		o := jsonx.NewRecord(12)
		o.Set("id", c.ID)
		o.Set("title", c.Title)
		o.Set("body", c.Body)
		o.Set("column", c.Column)
		o.Set("order", float64(c.Order))
		for _, f := range [][2]string{
			{"agent", c.Agent}, {"model", c.Model}, {"reasoningEffort", c.ReasoningEffort},
			{"worktreeMode", c.WorktreeMode}, {"worktreeBase", c.WorktreeBase},
		} {
			if f[1] != "" {
				o.Set(f[0], f[1])
			}
		}
		if c.Verify != nil {
			o.Set("verify", toJSONValue(c.Verify))
		}
		if c.Autopilot != nil {
			o.Set("autopilot", toJSONValue(c.Autopilot))
		}
		if c.Issue != nil {
			o.Set("issue", c.Issue.json())
		}
		if c.Item != nil {
			o.Set("item", c.Item.json())
		}
		o.Set("createdAt", c.CreatedAt)
		o.Set("updatedAt", c.UpdatedAt)
		for _, f := range [][2]string{{"startedAt", c.StartedAt}, {"finishedAt", c.FinishedAt}} {
			if f[1] != "" {
				o.Set(f[0], f[1])
			}
		}
		list[i] = o
	}
	o := jsonx.NewRecord(9)
	o.Set("id", b.ID)
	o.Set("name", b.Name)
	for _, f := range [][2]string{{"agent", b.Agent}, {"model", b.Model}, {"pause", b.Pause}} {
		if f[1] != "" {
			o.Set(f[0], f[1])
		}
	}
	if b.ArchiveDone != nil {
		o.Set("archiveDone", *b.ArchiveDone)
	}
	if b.Worktrees != nil {
		o.Set("worktrees", *b.Worktrees)
	}
	for _, f := range [][2]string{{"worktreeBase", b.WorktreeBase}, {"squadId", b.SquadID}} {
		if f[1] != "" {
			o.Set(f[0], f[1])
		}
	}
	if b.Verify != nil {
		o.Set("verify", toJSONValue(b.Verify))
	}
	if b.Autopilot != nil {
		o.Set("autopilot", toJSONValue(b.Autopilot))
	}
	if b.Issues != nil {
		o.Set("issues", b.Issues.json())
	}
	if b.ProjectSync != nil {
		o.Set("projectSync", b.ProjectSync.json())
	}
	o.Set("createdAt", b.CreatedAt)
	o.Set("updatedAt", b.UpdatedAt)
	o.Set("cards", list)
	return o
}

// renderProject is dir's project file as it should be now: the boards kept
// in it and the ones kept elsewhere, as they were; "" for none.
func (s *Service) renderProject(dir string) string {
	var entries []*jsonx.Object
	own := map[string]bool{}
	for _, b := range s.boards {
		if b.ProjectDir != dir || s.absent[b.ID] {
			continue
		}
		own[b.ID] = true
		entries = append(entries, s.projectEntry(b))
	}
	if st := s.projects[dir]; st != nil {
		for id, e := range st.foreign {
			if !own[id] {
				entries = append(entries, e)
			}
		}
	}
	if len(entries) == 0 {
		return ""
	}
	return string(RenderProjectFile(entries))
}

// saveProjects writes the project files whose boards changed; the folders
// it could not write, with why.
func (s *Service) saveProjects() map[string]string {
	failed := map[string]string{}
	dirs := map[string]bool{}
	for dir := range s.projects {
		dirs[dir] = true
	}
	for _, b := range s.boards {
		if b.ProjectDir != "" {
			dirs[b.ProjectDir] = true
		}
	}
	for dir := range dirs {
		file := ProjectFile(dir)
		state := s.projects[dir]
		if state != nil && state.broken {
			for _, b := range s.boards {
				if b.ProjectDir == dir {
					failed[dir] = file + " is not a boards file"
					break
				}
			}
			continue
		}
		text := s.renderProject(dir)
		old := ""
		if state != nil {
			old = state.text
		}
		if text == old {
			continue
		}
		if !isDir(dir) {
			failed[dir] = dir + " is not a folder on this computer"
			continue
		}
		var err error
		if text != "" {
			if err = os.MkdirAll(filepath.Dir(file), 0o777); err == nil {
				tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
				if err = os.WriteFile(tmp, []byte(text), 0o666); err == nil {
					err = os.Rename(tmp, file)
				}
			}
		} else {
			if err = os.Remove(file); os.IsNotExist(err) {
				err = nil
			}
			if err == nil {
				_ = os.Remove(filepath.Dir(file)) // .alma, when nothing else is in it
			}
		}
		if err != nil {
			log.Printf("[board] writing %s failed: %v", file, err)
			failed[dir] = "could not write " + file + ": " + err.Error()
			continue
		}
		foreign := map[string]*jsonx.Object{}
		if state != nil {
			foreign = state.foreign
		}
		s.projects[dir] = &projectState{stamp: stampOf(file), text: text, foreign: foreign}
	}
	return failed
}

// HasProjectFile: dir (as given) is a project folder with a boards file,
// one a board service would read.
func HasProjectFile(raw string) bool {
	dir := FolderPath(raw)
	if dir == "" || broadFolder(dir) {
		return false
	}
	_, err := os.Stat(ProjectFile(dir))
	return err == nil
}

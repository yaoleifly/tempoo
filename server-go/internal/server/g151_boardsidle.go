package server

// G151: the lists a client polls for boards and swarms, answered while the
// Node child is idle. The desktop asks GET /api/boards when it opens and
// the phone polls GET /api/herdr/swarms; each woke Node, whose BoardService
// and SwarmService (electron/board, electron/swarm) only read their files
// for them. Go reads the same files and answers what a Node started now
// would (list() right after load()).
//
// Node is still woken where starting it does work of its own: a board with
// a card In progress (the service follows its chat), one whose auto-run
// would start a To do card or one that syncs its issues or a project, and a swarm that is still active (lazyBootNeed
// starts Node for one at boot). Anything this port does not read as Node
// does goes to Node too. Kill switch ALMA_NODE_GEN_LAZY_BOARDS=1.

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/board"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

func (s *Server) registerBoardsIdle(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/boards", g22IdleGroup, false, s.boardsIdle)
	r.Handle(http.MethodGet, "/api/herdr/swarms", g22IdleGroup, false, s.swarmsIdle)
}

// GET /api/boards: { boards: boards.list() }.
func (s *Server) boardsIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.idleFor("BOARDS") {
		return httpx.ErrDefer
	}
	if s.projectBoardsInHerdr() {
		return httpx.ErrDefer
	}
	list, ok := boardsIdleList(filepath.Join(store.DataDir(), "boards.json"), s.idleWorkspaces)
	if !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewRecord(1)
	o.Set("boards", list)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// projectBoardsInHerdr: a herdr workspace's folder has a project boards
// file (.alma/boards.json), which Node's service reads and this port does
// not.
func (s *Server) projectBoardsInHerdr() bool {
	rt := s.herdrRT
	if rt == nil || rt.Hub == nil {
		return false
	}
	for _, w := range herdr.WorkspaceFolders(rt.Hub.CurrentSnapshot()) {
		if board.HasProjectFile(w.Folder) {
			return true
		}
	}
	return false
}

// idleWorkspaces is herdr's workspaces and their folders, as the board
// service's workspaces() has them; none while herdr is Node's.
func (s *Server) idleWorkspaces() []board.Workspace {
	rt := s.herdrRT
	if rt == nil || rt.Hub == nil {
		return nil
	}
	var out []board.Workspace
	for _, w := range herdr.WorkspaceFolders(rt.Hub.CurrentSnapshot()) {
		out = append(out, board.Workspace{ID: w.ID, Label: w.Label, Folder: w.Folder, Repo: w.Repo})
	}
	return out
}

// boardColumnsG151 is board.ts COLUMNS.
var boardColumnsG151 = []string{"todo", "doing", "review", "done"}

// boardsIdleList is BoardService load() then list(); ok is false where a
// Node started now would follow a chat or start a card, or where this port
// is unsure. With no card In progress, no card waits on the person, so
// needsYou is 0 and herdr's panes are not read.
func boardsIdleList(file string, workspaces func() []board.Workspace) ([]any, bool) {
	boards, cards, ok := boardsIdleLoad(file)
	if !ok {
		return nil, false
	}
	out := []any{}
	for _, b := range boards {
		out = append(out, boardViewIdle(b, cards, workspaces))
	}
	return out, true
}

// boardViewIdle is boardView(b) with no card In progress, so none that
// needs you; issueRemote is its folder's repo (workspaces nil: herdr's
// workspaces unknown, so a board with only a workspace shows none).
func boardViewIdle(b *jsonx.Object, cards []*jsonx.Object, workspaces func() []board.Workspace) *jsonx.Object {
	counts := jsonx.NewRecord(5)
	n := map[string]float64{}
	for _, c := range cards {
		if b.Val("id") == c.Val("boardId") {
			n[c.Val("column").(string)]++
		}
	}
	for _, col := range boardColumnsG151 {
		counts.Set(col, n[col])
	}
	counts.Set("needsYou", float64(0))
	v := b.Clone()
	v.Set("counts", counts)
	if workspaces == nil {
		workspaces = func() []board.Workspace { return nil }
	}
	cwd, _ := b.Val("cwd").(string)
	ws, _ := b.Val("workspace").(string)
	folder, _ := b.Val("workspaceFolder").(string)
	if r, ok := board.FolderIssueRemote(cwd, ws, folder, workspaces); ok {
		v.Set("issueRemote", r)
	}
	return v
}

// boardsIdleLoad is BoardService load(): the boards and cards kept, ok
// false where Node has work of its own or this port is unsure.
func boardsIdleLoad(file string) (boards, cards []*jsonx.Object, ok bool) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, true // load() keeps none
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil, nil, true // JSON.parse threw: none
	}
	root, _ := jsonx.AsObject(v)
	if root == nil {
		return nil, nil, true // raw.boards threw or was undefined
	}
	rb, _ := root.Val("boards").([]any)
	ids := map[string]bool{}
	for _, b := range rb {
		o, _ := jsonx.AsObject(b)
		if o == nil || !jsonx.Truthy(o.Val("id")) || !jsonx.Truthy(o.Val("name")) {
			continue
		}
		id, isStr := o.Val("id").(string)
		if !isStr {
			return nil, nil, false
		}
		// Kept in a project, or beside one: Node reads its file.
		if jsonx.Truthy(o.Val("projectDir")) {
			return nil, nil, false
		}
		// Its issues or its project are synced on Node's tick.
		if jsonx.Truthy(o.Val("issues")) || jsonx.Truthy(o.Val("projectSync")) {
			return nil, nil, false
		}
		if cwd, _ := o.Val("cwd").(string); board.HasProjectFile(cwd) {
			return nil, nil, false
		}
		boards = append(boards, o)
		ids[id] = true
	}
	rc, _ := root.Val("cards").([]any)
	for _, c := range rc {
		o, _ := jsonx.AsObject(c)
		if o == nil || !jsonx.Truthy(o.Val("id")) {
			continue
		}
		bid, _ := o.Val("boardId").(string)
		col, _ := o.Val("column").(string)
		if !ids[bid] || !isBoardColumn(col) {
			continue
		}
		if col == "doing" {
			return nil, nil, false // followed by Node's sweep
		}
		if col == "todo" && !jsonx.Truthy(o.Val("error")) {
			for _, b := range boards {
				if p, has := b.Get("parallel"); b.Val("id") == bid && (!has || boardAutoRuns(p)) {
					return nil, nil, false // autoRun would start it
				}
			}
		}
		cards = append(cards, o)
	}
	return boards, cards, true
}

func isBoardColumn(c string) bool {
	for _, k := range boardColumnsG151 {
		if c == k {
			return true
		}
	}
	return false
}

// boardAutoRuns is autoRun's `board.parallel <= 0` turned around for a
// parallel that is there: only a number at most 0, or null, keeps a
// board's cards from starting by themselves (one left out is undefined,
// and undefined <= 0 is false).
func boardAutoRuns(p any) bool {
	switch x := p.(type) {
	case nil:
		return false
	case float64:
		return x > 0
	case bool:
		return x // false <= 0
	case string:
		return jsonx.TrimJS(x) != "" && !(jsonx.StringToNumber(x) <= 0)
	}
	return true
}

// GET /api/herdr/swarms: swarms.list().
func (s *Server) swarmsIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.idleFor("BOARDS") {
		return httpx.ErrDefer
	}
	rt := s.herdrRT
	if rt == nil || rt.Hub == nil {
		return httpx.ErrDefer // herdr on Node: its hub's state is Node's
	}
	now := time.Now()
	dir := filepath.Join(store.DataDir(), "swarms")
	if activeSwarm(dir, now) {
		return httpx.ErrDefer
	}
	var snap *jsonx.Object
	if rt.Hub.Online() {
		snap = rt.Hub.CurrentSnapshot()
	}
	list, ok := swarmsIdleList(dir, snap, float64(now.UnixMilli()))
	if !ok {
		return httpx.ErrDefer
	}
	o := jsonx.NewRecord(1)
	o.Set("swarms", list)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// isoMillisG151 is what new Date().toISOString() writes: Date.parse reads
// it exactly, and two of them compare the same by localeCompare and bytes.
var isoMillisG151 = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

const isoLayoutG151 = "2006-01-02T15:04:05.000Z"

// swarmStartGraceMS is swarm.ts START_GRACE_MS.
const swarmStartGraceMS = 90_000

// swarmsIdleList is SwarmService load() then list() with no live state
// yet; snap is herdr's snapshot when it is online (nil: offline).
func swarmsIdleList(dir string, snap *jsonx.Object, now float64) ([]any, bool) {
	panes, ok := herdrPanesIdle(snap)
	if !ok {
		return nil, false
	}
	loaded, ok := swarmsIdleLoad(dir)
	if !ok {
		return nil, false
	}
	all := make([]*jsonx.Object, 0, len(loaded))
	for _, o := range loaded {
		u, _ := o.Val("updatedAt").(string)
		if !isoMillisG151.MatchString(u) {
			return nil, false
		}
		// One still at work (done as Node reads it) is Node's to follow.
		if t, err := time.Parse(isoLayoutG151, u); err != nil || (!jsonx.Truthy(o.Val("done")) && now-float64(t.UnixMilli()) < float64(activeSwarmAge.Milliseconds())) {
			return nil, false
		}
		all = append(all, o)
	}
	sort.SliceStable(all, func(i, j int) bool {
		return all[i].Val("updatedAt").(string) > all[j].Val("updatedAt").(string)
	})
	if len(all) > 50 {
		all = all[:50]
	}
	out := make([]any, 0, len(all))
	for _, sw := range all {
		v, ok := swarmIdleView(sw, panes, now)
		if !ok {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

// herdrPanesIdle is the services' panes(): herdr's panes by id from its
// snapshot (nil: herdr offline, or no panes in it), ok false where Node
// would throw or this port is unsure.
func herdrPanesIdle(snap *jsonx.Object) (map[string]*jsonx.Object, bool) {
	if snap == nil {
		return nil, true
	}
	pv := snap.Val("panes")
	if !jsonx.Truthy(pv) {
		return nil, true
	}
	arr, isArr := pv.([]any)
	if !isArr {
		return nil, false
	}
	panes := map[string]*jsonx.Object{}
	for _, p := range arr {
		o, _ := jsonx.AsObject(p)
		if o == nil {
			return nil, false
		}
		id, isStr := o.Val("pane_id").(string)
		if !isStr {
			return nil, false
		}
		panes[id] = o
	}
	return panes, true
}

// swarmsIdleLoad is SwarmService load()'s this.swarms, in the Map's order
// (an id seen twice keeps its first place and its last file).
func swarmsIdleLoad(dir string) ([]*jsonx.Object, bool) {
	all, _, ok := swarmsIdleLoadDirs(dir)
	return all, ok
}

// swarmsIdleLoadDirs is swarmsIdleLoad with the folder each swarm kept was
// read from, "" for an id read from more than one (whose posts and plan
// load() mixes).
func swarmsIdleLoadDirs(dir string) ([]*jsonx.Object, map[string]string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, true
	}
	dirs := map[string]string{}
	var order []string
	byID := map[string]*jsonx.Object{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "sw_") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), "swarm.json"))
		if err != nil {
			continue
		}
		v, err := jsonx.Parse(raw)
		if err != nil {
			continue
		}
		o, _ := jsonx.AsObject(v)
		if o == nil || !jsonx.Truthy(o.Val("id")) || !jsonx.Truthy(o.Val("members")) {
			continue
		}
		id, isStr := o.Val("id").(string)
		if !isStr {
			return nil, nil, false
		}
		if _, isObj := jsonx.AsObject(o.Val("members")); !isObj {
			return nil, nil, false
		}
		if _, seen := byID[id]; !seen {
			order = append(order, id)
			dirs[id] = e.Name()
		} else {
			dirs[id] = ""
		}
		byID[id] = o
	}
	all := make([]*jsonx.Object, 0, len(order))
	for _, id := range order {
		all = append(all, byID[id])
	}
	return all, dirs, true
}

func swarmIdleView(sw *jsonx.Object, panes map[string]*jsonx.Object, now float64) (*jsonx.Object, bool) {
	membersObj, _ := jsonx.AsObject(sw.Val("members"))
	if membersObj == nil {
		return nil, false
	}
	keys := membersObj.Keys()
	members := make([]*jsonx.Object, 0, len(keys))
	for _, k := range keys {
		m, _ := jsonx.AsObject(membersObj.Val(k))
		if m == nil {
			return nil, false // m.killed threw
		}
		members = append(members, m)
	}
	counts := jsonx.NewRecord(8)
	for _, k := range []string{"members", "working", "waiting", "blocked", "starting", "stopped", "done", "workers"} {
		counts.Set(k, float64(0))
	}
	bump := func(k string) { counts.Set(k, counts.Val(k).(float64)+1) }
	paneList := []any{}
	for _, m := range members {
		st, ok := swarmMemberStateIdle(m, panes, now)
		if !ok {
			return nil, false
		}
		if jsonx.Truthy(m.Val("killed")) {
			continue
		}
		if jsonx.Truthy(m.Val("paneId")) {
			paneList = append(paneList, m.Val("paneId"))
		}
		bump("members")
		if m.Val("role") == "worker" {
			bump("workers")
			if jsonx.Truthy(m.Val("done")) {
				bump("done")
			}
		}
		if counts.Has(st) {
			bump(st)
		}
	}
	coord := any("")
	if c, _ := jsonx.AsObject(membersObj.Val("coordinator")); c != nil {
		if p := c.Val("paneId"); p != nil {
			coord = p
		}
	}
	o := jsonx.NewRecord(7)
	o.Set("id", sw.Val("id"))
	if t, has := sw.Get("title"); has {
		o.Set("title", t)
	}
	o.Set("done", jsonx.Truthy(sw.Val("done")))
	o.Set("updatedAt", sw.Val("updatedAt"))
	o.Set("panes", paneList)
	o.Set("coordinatorPane", coord)
	o.Set("counts", counts)
	return o, true
}

// swarmMemberStateIdle is states() for one member with no live state:
// startedAt is its joinedAt, then core.ts memberState. panes nil: herdr
// offline.
func swarmMemberStateIdle(m *jsonx.Object, panes map[string]*jsonx.Object, now float64) (string, bool) {
	started := -1.0 // NaN: never recent
	hasStart := false
	switch j := m.Val("joinedAt").(type) {
	case nil:
	case string:
		if !isoMillisG151.MatchString(j) {
			return "", false
		}
		t, err := time.Parse(isoLayoutG151, j)
		if err != nil {
			return "", false
		}
		started, hasStart = float64(t.UnixMilli()), true
	default:
		return "", false
	}
	paneID := m.Val("paneId")
	recent := (hasStart && now-started < swarmStartGraceMS) || !jsonx.Truthy(paneID)
	if jsonx.Truthy(m.Val("killed")) {
		return "killed", true
	}
	if panes == nil {
		return "waiting", true
	}
	idle := "stopped"
	if recent {
		idle = "starting"
	}
	var pane *jsonx.Object
	if id, isStr := paneID.(string); isStr && id != "" {
		pane = panes[id]
	}
	if pane == nil || !jsonx.Truthy(pane.Val("agent")) {
		return idle, true
	}
	switch pane.Val("agent_status") {
	case "working":
		return "working", true
	case "blocked":
		return "blocked", true
	case "idle", "done":
		return "waiting", true
	}
	if recent {
		return "starting", true
	}
	return "waiting", true
}

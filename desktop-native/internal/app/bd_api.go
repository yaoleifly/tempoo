package app

// Boards (docs/board.md): a kanban of coding tasks whose cards run in herdr
// chats. The server applies every rule (starting a card moved to In
// progress, the moves its chat makes, auto-run); this side shows the board,
// edits it, and refetches on /ws/threads' board_changed. A board lives on
// the computer whose herdr runs its chats: this computer's server, or a
// remembered computer's own Alma through the tunnel (bdHosts), whose
// boards are refetched every few seconds while shown.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// bdRoute is the board page: one segment under /agents, so it keeps the
// herdr sidebar and never reads as /agents/<host>/<pane>.
const bdRoute = "/agents/boards"

// bdColumns are the four fixed columns, left to right.
var bdColumns = []string{"todo", "doing", "review", "done"}

type bdCounts struct {
	Todo     int `json:"todo"`
	Doing    int `json:"doing"`
	Review   int `json:"review"`
	Done     int `json:"done"`
	NeedsYou int `json:"needsYou"`
}

type bdBoard struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Workspace   string   `json:"workspace"`
	SpaceDir    string   `json:"workspaceFolder,omitempty"` // the folder that workspace had when it was picked, which tells it from others of its name
	Cwd         string   `json:"cwd"`
	Agent       string   `json:"agent"`
	Model       string   `json:"model"`
	Parallel    int      `json:"parallel"`
	Pause       string   `json:"pause"` // hours auto-run starts nothing, "14:00-18:00, 20:00-02:00"
	Follow      bool     `json:"follow"`
	ArchiveDone bool     `json:"archiveDone"`          // a card moved to Done has its chat archived
	ProjectDir  string   `json:"projectDir,omitempty"` // the project folder whose .alma/boards.json keeps it; "" = Alma's own file
	Counts      bdCounts `json:"counts"`

	Issues      *bdIssues    `json:"issues,omitempty"`      // its repo's issues come in as cards (bd_issues.go); nil = off
	IssueRemote *bdIssueRepo `json:"issueRemote,omitempty"` // the repo of its folder whose issues it can sync; nil = none
	IssuesError string       `json:"issuesError,omitempty"` // why the last sync failed, with the command that fixes it

	ProjectSync      *bdProjectLink `json:"projectSync,omitempty"`      // the project its cards sync with (bd_projects.go); nil = none
	ProjectSyncError string         `json:"projectSyncError,omitempty"` // why the last project sync failed, with the command that fixes it

	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type bdChat struct {
	PaneID      string `json:"paneId"`
	WorkspaceID string `json:"workspaceId"`
	Workspace   string `json:"workspace"`
	Agent       string `json:"agent"`
	Status      string `json:"status"`
	Title       string `json:"title"`
}

type bdCard struct {
	ID              string  `json:"id"`
	BoardID         string  `json:"boardId"`
	Title           string  `json:"title"`
	Body            string  `json:"body"`
	Column          string  `json:"column"`
	Order           int     `json:"order"`
	Workspace       string  `json:"workspace"`
	SpaceDir        string  `json:"workspaceFolder,omitempty"` // bdBoard.SpaceDir
	Cwd             string  `json:"cwd"`
	Agent           string  `json:"agent"`
	Model           string  `json:"model"`
	ReasoningEffort string  `json:"reasoningEffort"`
	Chat            *bdChat `json:"chat"`
	NeedsYou        bool    `json:"needsYou"`
	LastReply       string  `json:"lastReply"`
	Error           string  `json:"error"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
	StartedAt       string  `json:"startedAt"`
	FinishedAt      string  `json:"finishedAt"`

	Attachments []bdAttachment `json:"attachments"`     // bd_files.go
	Issue       *bdIssue       `json:"issue,omitempty"` // the issue it stands for (bd_issues.go)
	Item        *bdItem        `json:"item,omitempty"`  // its item in the board's project (bd_projects.go)
}

// bdForm is the board form (new board, board settings) and the card form
// (a new card, the card's details): place is a herdr workspace or a
// folder, as one field.
type bdForm struct {
	name, body, place, agent string
	model                    string // the agent's --model; "" = its own default
	effort                   string // optional reasoning effort; "" = agent/model default
	effortPending            bool   // reconcile effort once the newly picked agent's launch options load
	parallel                 int
	pause                    string // bdBoard.Pause
	follow                   bool
	archiveDone              bool   // bdBoard.ArchiveDone
	project                  bool   // kept in its project (bdBoard.ProjectDir != "")
	issues                   bool   // syncs its repo's issues (bdBoard.Issues != nil)
	issueLabel               string // only issues with this label
	closeIssues              bool   // a card reaching Done closes its issue
	adv                      bool   // Advanced unfolded
	busy                     bool
	err                      string
	placeSel                 selectState // the place Select (bd_page.go)
	proj                     string      // the project picked (bdProjectKey); "" = none
	projects                 []bdProject // the projects it can sync with
	projLoading, projLoaded  bool
	projErr                  string      // why the list failed
	projSel                  selectState // the project Select (bd_projects.go)
	ups                      []*bdUp     // files going up (bd_files.go)
}

type bdState struct {
	host            string         // the computer they live on (herdr.LocalHostID or a remembered one)
	be              *herdr.Backend // its server, once known
	probing, probed bool           // GET /api/boards asked / answered
	avail           bool           // it answered with boards: the entry shows
	boards          []bdBoard
	boardID         string // the board shown
	prefRead        bool

	cards    []bdCard
	cardsFor string // the board cards are of

	// agentsFor is the place whose installed agents were last asked for
	// (bdInstalled): the agent chips list only those (Discord: jym).
	agentsFor string
	// models & launches: each agent's models and launch options on that computer (bdAgentModels/bdAgentLaunch); modelPick: the Model lists' popovers
	models    map[string][]chModelOpt
	launches  map[string]herdr.AgentLaunch
	modelPick map[string]*chModelPick
	loading   bool

	seq, mutSeq int // fetch/mutation order: a fetch older than a move is dropped
	inflight    int // mutations on their way
	stale       bool

	// drag: where a dragged card would land
	overCol string
	overIdx int
	rects   map[string]bdRect
	dropped string // the card just dropped: it lands where it was let go, without gliding

	// the board switcher, the dialogs
	switcher     bool
	switcherPres presence

	// the dock's own switcher (bd_dock.go)
	dockSwitcher     bool
	dockSwitcherPres presence
	dockScope        string // the chat the dock last followed (bdDockFollow)
	dockFollowN      int    // how many boards there were then
	dockNone         bool   // none of the boards is that chat's: the dock offers New board

	newBoard     bool
	newPres      presence
	settings     bool
	setPres      presence
	form         bdForm // whichever board dialog is open
	delBoard     bool
	delBoardPres presence

	adding  bool // To do's add-card composer
	addForm bdForm

	dockAdd     string // the dock's add-card field (bd_dock.go)
	dockAddBusy bool
	dockActing  string // the dock card being accepted

	detail     string // the card open in its details
	detailPres presence
	detForm    bdForm
	detFor     string // the card detForm was filled from
	note       string // the send-back note
	noteOn     bool
	delCard    bool
	delPres    presence
	acting     string // the action under way in the details
	syncing    bool   // a sync of the board's issues and project on its way (bd_issues.go)
	gathering  bool   // a sync from the agents on its way (bdGather)

	// the card's text: its source being edited, the field to focus, and
	// whether it had the focus last frame (bd_text.go)
	detEdit, detFocus, detFocused bool

	// the card's files (bd_files.go): pictures fetched, the image open
	// over the page (lbCard, lbID) and the one shown while it leaves
	pics        map[string]*cvTeamPic
	lbCard      string
	lbID        string
	lbShown     bdAttachment
	lbShownCard string
	lbPres      presence
}

type bdRect struct{ y, h float32 }

// bdHosts is the boards of each computer the herdr sidebar has shown: a
// board lives on the computer whose herdr runs its chats, so a remembered
// computer's boards are its own Alma's, reached through the tunnel.
type bdHosts struct {
	cur *bdState
	by  map[string]*bdState
}

// bdSt is the boards of the computer the sidebar shows (this one until a
// remembered computer is picked).
func (a *App) bdSt() *bdState {
	if a.bd.cur == nil {
		a.bdUse(herdr.LocalHostID)
	}
	return a.bd.cur
}

// bdUse makes host's boards the ones shown, made the first time.
func (a *App) bdUse(host string) *bdState {
	if host == "" {
		host = herdr.LocalHostID
	}
	if st := a.bd.by[host]; st != nil {
		a.bd.cur = st
		return st
	}
	st := &bdState{host: host}
	if a.bd.by == nil {
		a.bd.by = map[string]*bdState{}
	}
	a.bd.by[host] = st
	a.bd.cur = st
	if host != herdr.LocalHostID {
		a.bdPollRemote(st)
	}
	return st
}

// bdRemotePoll is how often a remembered computer's boards are refetched:
// its board_changed goes to its own /ws/threads, which this window does
// not hold, so the board shown (and the entry's count) is asked again.
const bdRemotePoll = 4 * time.Second

// bdPollRemote refetches a remembered computer's boards while they are
// the ones shown: the board on the board page, the list (the entry's
// count, and a first answer once its tunnel is up) always.
func (a *App) bdPollRemote(st *bdState) {
	var tick func()
	tick = func() {
		if a.ctx != nil && a.ctx.Err() != nil {
			return
		}
		a.update(func() {
			if a.bd.cur == st && !st.probing && st.inflight == 0 {
				if st.probed && st.avail && a.cvRoute() == bdRoute {
					a.bdFetchBoardOf(st)
				}
				a.bdRefreshListOf(st)
			}
		})
		time.AfterFunc(bdRemotePoll, tick)
	}
	time.AfterFunc(bdRemotePoll, tick)
}

// bdBackend is where st's boards live: this computer's server, or a
// remembered computer's whole Alma API through the tunnel's loopback proxy
// (herdr.ChatPrefix; the herdr prefix forwards herdr's own routes only).
func (a *App) bdBackend(st *bdState) *herdr.Backend {
	if st.be != nil {
		return st.be
	}
	if st.host != herdr.LocalHostID {
		if base := bdRemoteBase(st.host); base != "" {
			st.be = &herdr.Backend{HostID: st.host, Base: base, HTTP: &http.Client{Timeout: 60 * time.Second}}
		}
		return st.be
	}
	if a.hds.reg == nil {
		return nil
	}
	if s := a.hds.reg.Store(herdr.LocalHostID); s != nil {
		st.be = s.Backend
	}
	return st.be
}

// bdRemoteBase is the base of a remembered computer's whole Alma API on
// the tunnel's loopback proxy, "" when it can't be had (tests swap it).
var bdRemoteBase = func(host string) string {
	r := hdmRemote()
	token, _, _, err := r.Info()
	if err != nil || token == "" {
		return ""
	}
	return r.Base() + herdr.ChatPrefix + token + "/" + host
}

// bdErr is the error an answer carries: { error: { code, message } } from
// the board routes, a plain { error } or the status otherwise.
func bdErr(r herdr.Response, err error) error {
	if err != nil {
		return err
	}
	if m, ok := r.JSON.(map[string]any); ok && !r.OK {
		switch e := m["error"].(type) {
		case map[string]any:
			if s, _ := e["message"].(string); s != "" {
				return errors.New(s)
			}
		case string:
			if e != "" {
				return errors.New(e)
			}
		}
	}
	if !r.OK {
		return fmt.Errorf("HTTP %d", r.Status)
	}
	if r.JSON == nil {
		return errors.New("not JSON")
	}
	return nil
}

// bdCall sends a request to st's server and decodes its answer into out
// (nil for none). st.be is set on the UI thread (bdBackend) before any
// call goes out, so a goroutine only reads it.
func (a *App) bdCall(st *bdState, method, path string, body, out any) error {
	b := st.be
	if b == nil {
		return errors.New("not connected")
	}
	var r herdr.Response
	var err error
	if body == nil {
		r, err = b.Request(a.ctx, method, path, nil, nil)
	} else {
		r, err = b.JSONRequest(a.ctx, method, path, body)
	}
	if err := bdErr(r, err); err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(r.Raw, out)
	}
	return nil
}

func bdPath(parts ...string) string {
	s := "/api/boards"
	for _, p := range parts {
		s += "/" + url.PathEscape(p)
	}
	return s
}

// bdProbe fetches the board list; a server without boards (an older
// one: 404, or its web app) leaves the entry hidden.
func (a *App) bdProbe() { a.bdProbeOf(a.bdSt()) }

func (a *App) bdProbeOf(st *bdState) {
	if st.probing || a.bdBackend(st) == nil {
		return
	}
	st.probing = true
	go func() {
		var out struct {
			Boards *[]bdBoard `json:"boards"`
		}
		err := a.bdCall(st, http.MethodGet, bdPath(), nil, &out)
		a.update(func() {
			st.probing, st.probed = false, true
			if err != nil || out.Boards == nil {
				st.avail = false
				return
			}
			st.avail = true
			st.boards = *out.Boards
			a.bdPickBoardOf(st)
		})
	}()
}

// bdPickBoard keeps the shown board one that exists: the last one shown,
// else the first.
func (a *App) bdPickBoardOf(st *bdState) {
	if !st.prefRead {
		st.prefRead = true
		if st.boardID == "" {
			artPrefGet(st.lastKey(), &st.boardID)
		}
	}
	if st.board() != nil {
		return
	}
	id := ""
	if len(st.boards) > 0 {
		id = st.boards[0].ID
	}
	a.bdSelectOf(st, id)
}

// lastKey is the pref of the board last shown on st's computer.
func (st *bdState) lastKey() string {
	if st.host == herdr.LocalHostID {
		return "alma.board.last"
	}
	return "alma.board.last." + st.host
}

func (a *App) bdSelect(id string) { a.bdSelectOf(a.bdSt(), id) }

func (a *App) bdSelectOf(st *bdState, id string) {
	if st.boardID == id && st.cardsFor == id {
		return
	}
	st.boardID = id
	st.detail = ""
	st.adding = false
	if id != "" {
		artPrefSet(st.lastKey(), id)
	}
	a.bdFetchBoardOf(st)
}

func (st *bdState) board() *bdBoard {
	for i := range st.boards {
		if st.boards[i].ID == st.boardID {
			return &st.boards[i]
		}
	}
	return nil
}

func (st *bdState) card(id string) *bdCard {
	for i := range st.cards {
		if st.cards[i].ID == id {
			return &st.cards[i]
		}
	}
	return nil
}

// column is the cards of col, top first.
func (st *bdState) column(col string) []bdCard {
	var out []bdCard
	for _, cd := range st.cards {
		if cd.Column == col {
			out = append(out, cd)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// bdFetchBoard refetches the shown board and its cards.
func (a *App) bdFetchBoard() { a.bdFetchBoardOf(a.bdSt()) }

func (a *App) bdFetchBoardOf(st *bdState) {
	id := st.boardID
	if id == "" {
		st.cards, st.cardsFor = nil, ""
		return
	}
	if st.cardsFor != id {
		st.loading = true
	}
	st.seq++
	seq := st.seq
	go func() {
		var out struct {
			Board bdBoard  `json:"board"`
			Cards []bdCard `json:"cards"`
		}
		err := a.bdCall(st, http.MethodGet, bdPath(id), nil, &out)
		a.update(func() {
			if st.boardID != id {
				return
			}
			if seq < st.mutSeq || st.inflight > 0 {
				st.stale = true // a move went out after it was asked: ask again once it lands
				return
			}
			st.loading = false
			if err != nil {
				if st.cardsFor != id {
					st.cards, st.cardsFor = nil, id
				}
				return
			}
			st.cards, st.cardsFor = out.Cards, id
			for i := range st.boards {
				if st.boards[i].ID == id {
					st.boards[i] = out.Board
				}
			}
		})
	}()
}

// bdOnEvent refetches what a board_changed names: the list always (its
// counts), the shown board when it is the one.
func (a *App) bdOnEvent(ev api.Event) {
	if ev.Type != "board_changed" {
		return
	}
	var d struct {
		BoardID string `json:"boardId"`
	}
	_ = json.Unmarshal(ev.Data, &d)
	// This computer's /ws/threads: its own boards, shown or not.
	st := a.bd.by[herdr.LocalHostID]
	if st == nil {
		return
	}
	if !st.probing {
		a.bdRefreshListOf(st)
	}
	if d.BoardID == "" || d.BoardID == st.boardID {
		a.bdFetchBoardOf(st)
	}
}

// bdRefreshList refetches the board list (names, counts).
func (a *App) bdRefreshList() { a.bdRefreshListOf(a.bdSt()) }

func (a *App) bdRefreshListOf(st *bdState) {
	if a.bdBackend(st) == nil {
		return
	}
	st.probing = true
	go func() {
		var out struct {
			Boards *[]bdBoard `json:"boards"`
		}
		err := a.bdCall(st, http.MethodGet, bdPath(), nil, &out)
		a.update(func() {
			st.probing, st.probed = false, true
			if err != nil || out.Boards == nil {
				return
			}
			st.avail = true
			st.boards = *out.Boards
			a.bdPickBoardOf(st)
		})
	}()
}

// bdMutate sends a change; the card it answers with replaces the shown
// one, and the board is refetched once nothing else is on its way.
func (a *App) bdMutate(method, path string, body any, done func(cd *bdCard, startErr string, err error)) {
	a.bdMutateOf(a.bdSt(), method, path, body, done)
}

// bdMutateOf is bdMutate on st's computer (the dock's boards are this
// computer's, whichever the board page shows).
func (a *App) bdMutateOf(st *bdState, method, path string, body any, done func(cd *bdCard, startErr string, err error)) {
	st.seq++
	st.mutSeq = st.seq
	st.inflight++
	go func() {
		var out struct {
			Card  *bdCard `json:"card"`
			Error any     `json:"error"`
		}
		err := a.bdCall(st, method, path, body, &out)
		a.update(func() {
			st.inflight--
			startErr := ""
			if s, ok := out.Error.(string); ok {
				startErr = s
			}
			if err == nil && out.Card != nil {
				if cd := st.card(out.Card.ID); cd != nil {
					*cd = *out.Card
				} else if out.Card.BoardID == st.boardID {
					st.cards = append(st.cards, *out.Card)
				}
			}
			if done != nil {
				done(out.Card, startErr, err)
			}
			if startErr != "" {
				a.pushToast(toastError, i18n.T("board.toast.startFailed", "Couldn't start the card: {{error}}", "error", startErr), "")
			}
			if st.inflight == 0 {
				st.stale = false
				a.bdFetchBoardOf(st)
				a.bdRefreshListOf(st)
			}
		})
	}()
}

// bdMove puts a card at index of col (among the column's other cards),
// at once here, then on the server.
func (a *App) bdMove(id, col string, index int) {
	st := a.bdSt()
	cd := st.card(id)
	if cd == nil {
		return
	}
	from := cd.Column
	others := []bdCard{}
	for _, o := range st.column(col) {
		if o.ID != id {
			others = append(others, o)
		}
	}
	index = max(0, min(index, len(others)))
	if from == col {
		cur := -1
		for i, o := range st.column(col) {
			if o.ID == id {
				cur = i
			}
		}
		if cur == index {
			return
		}
	}
	// The local order, as the server's place() makes it.
	moved := *cd
	moved.Column = col
	if from != col {
		moved.Error = ""
	}
	order := append(append(append([]bdCard{}, others[:index]...), moved), others[index:]...)
	for i, o := range order {
		if c := st.card(o.ID); c != nil {
			c.Column, c.Order = col, i
			if o.ID == id {
				c.Error = moved.Error
			}
		}
	}
	if from != col {
		for i, o := range st.column(from) {
			if c := st.card(o.ID); c != nil {
				c.Order = i
			}
		}
	}
	a.bdMutate(http.MethodPatch, bdPath("cards", id), map[string]any{"column": col, "index": index}, func(_ *bdCard, _ string, err error) {
		if err != nil {
			a.pushToast(toastError, i18n.T("board.toast.moveFailed", "Couldn't move the card: {{error}}", "error", err.Error()), "")
		}
	})
}

// bdPlace reads the place field: a folder, or a workspace's name with the
// folder it has (bdSpacePlace), since two workspaces can share a name.
func bdPlace(s string) (workspace, folder, cwd string) {
	s = strings.TrimSpace(s)
	if name, dir, ok := strings.Cut(s, "\n"); ok {
		return name, dir, ""
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || strings.HasPrefix(s, ".") ||
		(len(s) > 2 && s[1] == ':' && (s[2] == '\\' || s[2] == '/')) {
		return "", "", s
	}
	return s, "", ""
}

// bdSpacePlace is a workspace as the place field's value.
func bdSpacePlace(name, folder string) string {
	if folder == "" {
		return name
	}
	return name + "\n" + folder
}

// bdPlaceOf is the field's value for a workspace, its folder, and a folder.
func bdPlaceOf(workspace, folder, cwd string) string {
	if workspace != "" {
		return bdSpacePlace(workspace, folder)
	}
	return cwd
}

// bdPutPlace writes place into a request, and nothing when it is empty.
func bdPutPlace(body map[string]any, place string) {
	ws, folder, cwd := bdPlace(place)
	if ws != "" {
		body["workspace"] = ws
	}
	if folder != "" {
		body["workspaceFolder"] = folder
	}
	if cwd != "" {
		body["cwd"] = cwd
	}
}

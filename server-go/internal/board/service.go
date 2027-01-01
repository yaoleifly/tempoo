package board

// service.go is board.ts' BoardService. Node's service is one thread; here
// one lock guards the boards, and herdr's calls (starting a chat, its last
// reply, archiving it) and the tool model's naming run outside it, as the
// promises Node awaits. A card being started is in starting meanwhile, as
// in Node.

import (
	"context"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/autopilot"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Pane is a snapshot pane, as the board reads it.
type Pane struct {
	PaneID                string
	WorkspaceID           string
	Workspace             string // its workspace's label
	Agent                 string // "" when no agent runs in it
	AgentStatus           string
	TurnTitle             string
	TerminalTitleStripped string
}

// HubEvent is one hub message: a status change, or a new snapshot.
type HubEvent struct {
	Status           bool
	PaneID, From, To string
}

// Started is what herdr's start answers.
type Started struct {
	PaneID, WorkspaceID, Workspace, Agent string
	Branch                                string // of the worktree made for it, "" for none
	Cwd                                   string // actual working directory (including created worktree path)
}

// Host is BoardHerdrHost: the part of herdr a board uses.
type Host interface {
	Online() bool
	// EnsureOnline starts herdr when it is not running.
	EnsureOnline()
	// Panes is herdr's panes by id; nil when it is offline or its snapshot
	// has no panes.
	Panes() map[string]*Pane
	// Join calls on with each hub message (under the hub's lock: it must
	// not block), until leave.
	Join(on func(HubEvent)) (leave func())
	Start(body *jsonx.Object, followTask string) (Started, error)
	// LastReply is the chat's last words ("" when none).
	LastReply(paneID string) (string, error)
	// MainThread is the personal agent's main conversation, or "".
	MainThread() string
	Archive(paneID string) error
}

// Options are BoardServiceOptions.
type Options struct {
	// File is boards.json; "" keeps them in memory (tests).
	File string
	// FilesDir is where cards' files go (<dir>/<boardId>/attachments/<cardId>/);
	// "" with File set is boards/ beside it; "" without one refuses files.
	FilesDir string
	// Host is herdr, nil while it is not set up here.
	Host func() Host
	// NameCard names a card from its details (the tool model), or "".
	NameCard func(ctx context.Context, details string) (string, error)
	// Changed: a board (or, with "", the list) changed.
	Changed func(boardID string)
	// RunChanged: an autopilot run updated (for board_run_changed WS broadcast).
	RunChanged func(boardID, cardID, kind, etag string)
	// Review runs the zero-context independent review gate model.
	Review func(ctx context.Context, systemPrompt, userPrompt, preferredModel string) (string, error)
	// Notify delivers quiet digest or urgent needs-you push notifications.
	Notify func(ctx context.Context, boardID, cardID, title, body string, urgent bool)
	Now    func() time.Time
	// Tick is how often closed chats are swept (10 s).
	Tick time.Duration
	// After runs f after d (time.AfterFunc); stop cancels it.
	After func(d time.Duration, f func()) (stop func() bool)
	// RunCLI runs gh / gt / tea for issue sync (tests give a fake); nil is
	// RunCLI.
	RunCLI CLIRunner
}

type settleTimer struct{ stop func() bool }

// From is where a CLI call came from: the personal agent's conversation.
type From struct{ ThreadID string }

// Service is BoardService.
type Service struct {
	o        Options
	filesDir string

	mu          sync.Mutex
	boards      []*Board
	cards       []*Card
	settle      map[string]*settleTimer
	missing     map[string]int
	starting    map[string]bool
	autoRunning map[string]bool
	seen        map[string]string
	// projects is the project boards files by project folder (project.go).
	projects map[string]*projectState
	// absent is the boards and cards kept in a project whose file no
	// longer has them (a pull, a branch switch): hidden, their local state
	// kept until they come back.
	absent   map[string]bool
	leave    func()
	pend     []string // Changed calls, made once the lock is let go
	stopped  chan struct{}
	stopOnce sync.Once

	qmu      sync.Mutex
	queue    []HubEvent
	draining bool

	wg sync.WaitGroup

	issueCLI *IssueCLI
	// issueRuns is when each board's issues were last synced; issueBusy
	// the syncs running (closed when done).
	issueRuns map[string]time.Time
	issueBusy map[string]chan struct{}
	// finishing is the cards whose issue is being closed or opened now.
	finishing map[string]bool
	// viewed is when a linked card missing from the open list was last
	// looked up (ms): the least recent go first.
	viewed map[string]int64
	// remotes is each folder's repo, as last read (remoteOf).
	remotes map[string]remoteHit

	projectCLI *ProjectCLI
	// projectRuns is when each board's project was last synced,
	// projectBusy the syncs running (closed when done), projectAgain the
	// boards whose cards moved during one.
	projectRuns  map[string]time.Time
	projectBusy  map[string]chan struct{}
	projectAgain map[string]bool
	// fromProject: a project sync is moving cards, so those moves are the
	// project's, not the person's.
	fromProject bool

	ap            *autopilot.Manager
	watchdogBusy  atomic.Bool
}

// New loads the boards and drops stale uploads.
func New(o Options) *Service {
	s := &Service{
		o: o, settle: map[string]*settleTimer{}, missing: map[string]int{}, starting: map[string]bool{},
		autoRunning: map[string]bool{}, seen: map[string]string{}, stopped: make(chan struct{}),
		projects: map[string]*projectState{}, absent: map[string]bool{},
		issueRuns: map[string]time.Time{}, issueBusy: map[string]chan struct{}{}, finishing: map[string]bool{},
		viewed: map[string]int64{}, remotes: map[string]remoteHit{},
		projectRuns: map[string]time.Time{}, projectBusy: map[string]chan struct{}{}, projectAgain: map[string]bool{},
	}
	run := o.RunCLI
	if run == nil {
		run = RunCLI
	}
	s.issueCLI = NewIssueCLI(run)
	s.projectCLI = NewProjectCLI(run, s.issueCLI)
	s.filesDir = o.FilesDir
	if s.filesDir == "" && o.File != "" {
		s.filesDir = joinDir(dirOf(o.File), "boards")
	}
	s.ap = autopilot.NewManager(s.filesDir, &boardAutopilotRunner{s: s}, s.now)
	s.load()
	s.syncProjects()
	s.pend = nil
	s.pruneStaging()
	return s
}

func (s *Service) now() time.Time {
	if s.o.Now != nil {
		return s.o.Now()
	}
	return time.Now()
}

func (s *Service) nowIso() string { return iso(s.now()) }

func (s *Service) host() Host {
	if s.o.Host == nil {
		return nil
	}
	return s.o.Host()
}

func (s *Service) lock() { s.mu.Lock() }

// unlock lets the lock go, then tells Changed what changed.
func (s *Service) unlock() {
	pend := s.pend
	s.pend = nil
	s.mu.Unlock()
	if s.o.Changed == nil {
		return
	}
	for _, id := range pend {
		s.o.Changed(id)
	}
}

func (s *Service) changed(boardID string) { s.pend = append(s.pend, boardID) }

// goWork runs f on its own, counted for Wait.
func (s *Service) goWork(f func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		f()
	}()
}

// Wait waits for the work started in the background (tests).
func (s *Service) Wait() {
	s.wg.Wait()
	if s.ap != nil {
		s.ap.Wait()
	}
}

// Start follows herdr: chats' status changes move their cards.
func (s *Service) Start() {
	s.lock()
	s.attach()
	s.unlock()
	tick := s.o.Tick
	if tick <= 0 {
		tick = tickTime
	}
	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-s.stopped:
				return
			case <-t.C:
				s.lock()
				s.attach()
				s.sweep()
				s.unlock()
			}
		}
	}()
}

// Stop leaves herdr and drops the pending settle timers.
func (s *Service) Stop() {
	s.stopOnce.Do(func() { close(s.stopped) })
	s.lock()
	if s.leave != nil {
		s.leave()
		s.leave = nil
	}
	for _, t := range s.settle {
		t.stop()
	}
	clear(s.settle)
	s.unlock()
}

func (s *Service) attach() {
	if s.leave != nil {
		return
	}
	select {
	case <-s.stopped:
		return
	default:
	}
	h := s.host()
	if h == nil {
		return
	}
	s.leave = h.Join(s.enqueue)
}

// enqueue takes a hub message (under the hub's lock) for the drain to
// handle, in order.
func (s *Service) enqueue(e HubEvent) {
	s.qmu.Lock()
	s.queue = append(s.queue, e)
	if s.draining {
		s.qmu.Unlock()
		return
	}
	s.draining = true
	s.qmu.Unlock()
	s.goWork(s.drain)
}

func (s *Service) drain() {
	for {
		s.qmu.Lock()
		if len(s.queue) == 0 {
			s.draining = false
			s.qmu.Unlock()
			return
		}
		e := s.queue[0]
		s.queue = s.queue[1:]
		s.qmu.Unlock()
		s.lock()
		if e.Status {
			s.statusChanged(e.PaneID, e.From, e.To)
		} else {
			s.announceChatChanges()
		}
		s.unlock()
	}
}

// ── Reading ─────────────────────────────────────────────────────────

// List is the boards with their counts.
func (s *Service) List() []any {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	panes := s.panes()
	out := []any{}
	for _, b := range s.boards {
		if !s.absent[b.ID] {
			out = append(out, s.boardView(b, panes))
		}
	}
	return out
}

// Get is a board and its cards (no history).
func (s *Service) Get(idOrName string) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	b, err := s.findBoard(idOrName)
	if err != nil {
		return nil, err
	}
	panes := s.panes()
	cards := []any{}
	for _, c := range s.cardsOf(b.ID, "") {
		v := s.cardView(c, panes)
		v.Delete("history")
		cards = append(cards, v)
	}
	o := jsonx.NewRecord(2)
	o.Set("board", s.boardView(b, panes))
	o.Set("cards", cards)
	return o, nil
}

// CardWithBoard is a card with its board: what `alma board card` shows.
func (s *Service) CardWithBoard(id string) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	c, err := s.findCard(id)
	if err != nil {
		return nil, err
	}
	return s.cardWithBoard(c), nil
}

func (s *Service) cardWithBoard(c *Card) *jsonx.Object {
	panes := s.panes()
	o := jsonx.NewRecord(2)
	o.Set("card", s.cardView(c, panes))
	var bv any
	if b := s.boardOf(c); b != nil {
		bv = s.boardView(b, panes)
	}
	o.Set("board", bv)
	return o
}

// ByPane is the card whose chat is pane id (the latest started), with
// its board; nulls when none.
func (s *Service) ByPane(paneID string) *jsonx.Object {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	id := trim(paneID)
	var best *Card
	for _, c := range s.cards {
		if c.Chat == nil || c.Chat.PaneID != id || !s.shown(c) {
			continue
		}
		if best == nil || c.StartedAt > best.StartedAt {
			best = c
		}
	}
	if best == nil {
		o := jsonx.NewRecord(2)
		o.Set("card", nil)
		o.Set("board", nil)
		return o
	}
	return s.cardWithBoard(best)
}

func (s *Service) findBoard(idOrName string) (*Board, error) {
	q := trim(idOrName)
	lower := strings.ToLower(q)
	for _, b := range s.boards {
		if b.ID == q && !s.absent[b.ID] {
			return b, nil
		}
	}
	for _, b := range s.boards {
		if strings.ToLower(b.Name) == lower && !s.absent[b.ID] {
			return b, nil
		}
	}
	for _, c := range s.cards {
		if c.ID == q && s.shown(c) {
			return nil, &Error{404, "not_found", q + " is a card, not a board; run `alma board card " + q + "`"}
		}
	}
	return nil, &Error{404, "not_found", `no board "` + q + "\"; run `alma board`"}
}

func (s *Service) findCard(id string) (*Card, error) {
	q := trim(id)
	for _, c := range s.cards {
		if c.ID == q && s.shown(c) {
			return c, nil
		}
	}
	return nil, &Error{404, "not_found", "no card " + id + "; run `alma board show <board>`"}
}

func (s *Service) boardOf(c *Card) *Board {
	for _, b := range s.boards {
		if b.ID == c.BoardID {
			return b
		}
	}
	return nil
}

func (s *Service) hasBoard(b *Board) bool {
	for _, x := range s.boards {
		if x == b {
			return true
		}
	}
	return false
}

// cardsOf is a board's cards (of one column, or all), in board order.
func (s *Service) cardsOf(boardID, column string) []*Card {
	var out []*Card
	for _, c := range s.cards {
		if c.BoardID == boardID && (column == "" || c.Column == column) && s.shown(c) {
			out = append(out, c)
		}
	}
	sortCards(out)
	return out
}

// sortCards is a stable sort by column, then order.
func sortCards(cs []*Card) {
	for i := 1; i < len(cs); i++ {
		for j := i; j > 0 && less(cs[j], cs[j-1]); j-- {
			cs[j], cs[j-1] = cs[j-1], cs[j]
		}
	}
}

func less(a, b *Card) bool {
	if ca, cb := colIndex(a.Column), colIndex(b.Column); ca != cb {
		return ca < cb
	}
	return a.Order < b.Order
}

func (s *Service) panes() map[string]*Pane {
	h := s.host()
	if h == nil || !h.Online() {
		return nil
	}
	return h.Panes()
}

func chatStatus(c *Card, panes map[string]*Pane) (status, title string) {
	// herdr down: the chat's state is unknown, not gone.
	if panes == nil {
		return "unknown", ""
	}
	p := panes[c.Chat.PaneID]
	if p == nil {
		return "gone", ""
	}
	title = p.TurnTitle
	if title == "" {
		title = p.TerminalTitleStripped
	}
	if p.Agent == "" {
		return "gone", title
	}
	if p.AgentStatus == "" {
		return "unknown", title
	}
	return p.AgentStatus, title
}

func (s *Service) needsYou(c *Card, panes map[string]*Pane) bool {
	if c.Chat == nil {
		return false
	}
	st, _ := chatStatus(c, panes)
	return st == "blocked" && c.Column == "doing"
}

func (s *Service) cardView(c *Card, panes map[string]*Pane) *jsonx.Object {
	o := c.fields(true)
	if c.Chat != nil {
		st, title := chatStatus(c, panes)
		ch := c.Chat.json()
		ch.Set("status", st)
		if title != "" {
			ch.Set("title", title)
		}
		if st == "working" {
			if ph, ok := s.host().(progressHost); ok {
				if prog := ph.PaneProgress(c.Chat.PaneID); prog != nil {
					ch.Set("progress", toJSONValue(prog))
				}
			}
		}
		o.Set("chat", ch)
	}
	if s.ap != nil {
		if sum := s.ap.SummaryOf(c.ID); sum != nil {
			o.Set("runSummary", toJSONValue(sum))
		}
	}
	o.Set("needsYou", s.needsYou(c, panes))
	return o
}

func (s *Service) boardView(b *Board, panes map[string]*Pane) *jsonx.Object {
	counts := map[string]int{}
	for _, c := range s.cards {
		if c.BoardID != b.ID || !s.shown(c) {
			continue
		}
		counts[c.Column]++
		if s.needsYou(c, panes) {
			counts["needsYou"]++
		}
	}
	o := b.json()
	co := jsonx.NewRecord(5)
	for _, k := range []string{"todo", "doing", "review", "done", "needsYou"} {
		co.Set(k, counts[k])
	}
	o.Set("counts", co)
	if b.Issues != nil {
		o.Set("issueRemote", b.Issues.IssueRemote.json())
	} else if r, ok := s.remoteOf(b); ok {
		o.Set("issueRemote", r.json())
	}
	return o
}

// ── Boards ──────────────────────────────────────────────────────────

// CreateBoard is createBoard.
func (s *Service) CreateBoard(in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	name, _, err := text(in, "name", titleMax)
	if err != nil {
		return nil, err
	}
	if name = trim(name); name == "" {
		return nil, bad("a board needs a name")
	}
	for _, b := range s.boards {
		if !s.absent[b.ID] && strings.ToLower(b.Name) == strings.ToLower(name) {
			return nil, &Error{400, "exists", `there is already a board "` + name + `"`}
		}
	}
	at := s.nowIso()
	project, err := flagOf(in, "project")
	if err != nil {
		return nil, err
	}
	b := &Board{ID: newID("b"), Name: name, Parallel: DefaultParallel, CreatedAt: at, UpdatedAt: at}
	if err := s.applyBoard(b, in); err != nil {
		return nil, err
	}
	dir := ""
	if project != nil && *project {
		if dir, err = s.projectDirOf(b); err != nil {
			return nil, err
		}
		s.bindProject(b, dir)
	}
	s.boards = append(s.boards, b)
	if failed, ok := s.save()[dir]; dir != "" && ok {
		s.boards = s.boards[:len(s.boards)-1]
		delete(s.projects, dir)
		s.save()
		return nil, &Error{400, "project_unwritable", failed}
	}
	s.changed("")
	if b.Issues != nil {
		s.issueSync(b.ID)
	}
	if b.ProjectSync != nil {
		s.projectRun(b.ID)
	}
	return s.boardView(b, s.panes()), nil
}

// UpdateBoard is updateBoard.
func (s *Service) UpdateBoard(idOrName string, in *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	b, err := s.findBoard(idOrName)
	if err != nil {
		return nil, err
	}
	name, has, err := text(in, "name", titleMax)
	if err != nil {
		return nil, err
	}
	name = trim(name)
	if has && name == "" {
		return nil, bad("a board needs a name")
	}
	project, err := flagOf(in, "project")
	if err != nil {
		return nil, err
	}
	before := *b
	if name != "" {
		for _, x := range s.boards {
			if x != b && !s.absent[x.ID] && strings.ToLower(x.Name) == strings.ToLower(name) {
				return nil, &Error{400, "exists", `there is already a board "` + name + `"`}
			}
		}
		b.Name = name
	}
	if err := s.applyBoard(b, in); err != nil {
		return nil, err
	}
	// Into the project, out of it, or (kept in one) to the project of the board's new place.
	dir := b.ProjectDir
	if project != nil && !*project {
		dir = ""
	} else if (project != nil && *project) || (dir != "" && (b.Cwd != before.Cwd || b.Workspace != before.Workspace || b.WorkspaceFolder != before.WorkspaceFolder)) {
		if found, err := s.projectDirOf(b); err == nil {
			dir = found
		} else if project != nil {
			*b = before
			return nil, err
		}
	}
	b.UpdatedAt = s.nowIso()
	if dir != before.ProjectDir {
		if dir != "" {
			s.bindProject(b, dir)
		} else {
			s.unbindProject(b)
		}
	}
	failed := s.save()
	if why, ok := failed[dir]; dir != "" && dir != before.ProjectDir && ok {
		// Its project could not take it: it stays where it was, with its cards.
		*b = before
		delete(s.projects, dir)
		s.save()
		return nil, &Error{400, "project_unwritable", why}
	}
	if dir != before.ProjectDir {
		s.changed("")
	}
	s.changed(b.ID)
	s.autoRun(b.ID)
	if in.Has("issues") && b.Issues != nil {
		s.issueSync(b.ID)
	}
	if in.Has("projectSync") && b.ProjectSync != nil {
		s.projectRun(b.ID)
	}
	return s.boardView(b, s.panes()), nil
}

func (s *Service) applyBoard(b *Board, in *jsonx.Object) error {
	workspace := b.Workspace
	if b.WorkspaceFolder == "" && b.Cwd == "" && FolderPath(b.Workspace) == "" {
		b.WorkspaceFolder = b.ProjectDir // the folder its workspace had when it was put there
	}
	for _, f := range []struct {
		get func(*jsonx.Object) (opt, error)
		p   *string
	}{
		{func(in *jsonx.Object) (opt, error) { return optional(in, "workspace") }, &b.Workspace},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "cwd") }, &b.Cwd},
		{agentOf, &b.Agent},
		{modelOf, &b.Model},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "worktreeBase") }, &b.WorktreeBase},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "followTarget") }, &b.FollowTarget},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "squadId") }, &b.SquadID},
	} {
		o, err := f.get(in)
		if err != nil {
			return err
		}
		o.apply(f.p)
	}
	if err := s.keepFolder(in, b.Workspace, workspace, b.Cwd, &b.WorkspaceFolder); err != nil {
		return err
	}
	if in.Has("parallel") {
		n := jsonx.ToNumber(in.Val("parallel"))
		if n != float64(int(n)) || n < 0 || n > 20 {
			return bad("parallel is a whole number from 0 to 20")
		}
		b.Parallel = int(n)
	}
	if in.Has("follow") {
		f, ok := in.Val("follow").(bool)
		if !ok {
			return bad("follow is true or false")
		}
		b.Follow = f
	}
	if in.Has("archiveDone") {
		f, ok := in.Val("archiveDone").(bool)
		if !ok {
			return bad("archiveDone is true or false")
		}
		b.ArchiveDone = &f
	}
	if in.Has("worktrees") {
		w, ok := in.Val("worktrees").(bool)
		if !ok {
			return bad("worktrees is true or false")
		}
		b.Worktrees = &w
	}
	if v := in.Val("pause"); v != nil {
		p, ok := v.(string)
		if !ok {
			return bad(`pause is hours like "14:00-18:00, 20:00-02:00"`)
		}
		ranges, ok := ParsePause(p)
		if !ok {
			return bad(`pause "` + clip(p, 80) + `" is not hours like "14:00-18:00, 20:00-02:00"`)
		}
		parts := make([]string, len(ranges))
		for i, r := range ranges {
			parts[i] = formatRange(r)
		}
		b.Pause = strings.Join(parts, ", ")
	}
	if in.Has("verify") {
		v, err := parseVerify(in.Val("verify"))
		if err != nil {
			return err
		}
		b.Verify = v
	}
	if in.Has("autopilot") {
		p, err := parseAutopilot(in.Val("autopilot"))
		if err != nil {
			return err
		}
		b.Autopilot = p
	}
	if in.Has("issues") {
		if err := s.applyIssues(b, in.Val("issues")); err != nil {
			return err
		}
	}
	if in.Has("projectSync") {
		return s.applyProjectSync(b, in.Val("projectSync"))
	}
	return nil
}

// DeleteBoard is deleteBoard: its cards and their files go too.
func (s *Service) DeleteBoard(idOrName string) error {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	b, err := s.findBoard(idOrName)
	if err != nil {
		return err
	}
	var boards []*Board
	for _, x := range s.boards {
		if x != b {
			boards = append(boards, x)
		}
	}
	s.boards = boards
	var cards []*Card
	for _, c := range s.cards {
		if c.BoardID != b.ID {
			cards = append(cards, c)
		} else if s.ap != nil {
			s.ap.DeleteCardRun(c.ID)
		}
	}
	s.cards = cards
	if s.filesDir != "" {
		removeDir(joinDir(s.filesDir, b.ID))
		removeDir(joinDir(s.filesDir, ".thumbs", b.ID))
	}
	s.save()
	s.changed("")
	s.changed(b.ID)
	return nil
}

// ── Cards ───────────────────────────────────────────────────────────

// Result is a card as an action left it, with the error that stopped its
// start, if one did.
func (s *Service) result(c *Card, errMsg string) (*jsonx.Object, error) {
	if _, err := s.findCard(c.ID); err != nil {
		return nil, err
	}
	o := jsonx.NewRecord(2)
	o.Set("card", s.cardView(c, s.panes()))
	if errMsg != "" {
		o.Set("error", errMsg)
	}
	return o, nil
}

// AddCard is addCard.
func (s *Service) AddCard(ctx context.Context, boardIDOrName string, in *jsonx.Object, from From) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	b, err := s.findBoard(boardIDOrName)
	var title, details string
	if err == nil {
		title, _, err = text(in, "title", titleMax)
		title = trim(title)
	}
	if err == nil {
		details, _, err = text(in, "body", 20_000)
	}
	s.unlock()
	if err != nil {
		return nil, err
	}
	// Only details: the card is named from them (Discord: edc).
	if title == "" && trim(details) != "" {
		title = s.nameCard(ctx, details)
	}
	if title == "" {
		return nil, bad("a card needs a title, or details to name it from")
	}
	s.lock()
	column, err := columnOf(in)
	if err != nil {
		s.unlock()
		return nil, err
	}
	if column == "" {
		column = "todo"
	}
	stored := column
	if column == "doing" {
		stored = "todo"
	}
	at := s.nowIso()
	c := &Card{ID: newID("c"), BoardID: b.ID, Title: title, Body: details, Column: stored, Order: len(s.cardsOf(b.ID, stored)), CreatedAt: at, UpdatedAt: at}
	if err := s.setPlace(c, in); err != nil {
		s.unlock()
		return nil, err
	}
	s.log(c, Event{Event: "created", To: c.Column})
	ids, err := idList(in, "attach")
	var staged []stagedFile
	if err == nil {
		staged, err = s.staged(c, ids, 0)
	}
	if err == nil {
		err = s.claim(c, staged)
	}
	if err != nil {
		s.unlock()
		return nil, err
	}
	s.cards = append(s.cards, c)
	s.save()
	s.changed(b.ID)
	errMsg := ""
	// Added straight to In progress: it starts now.
	if column == "doing" {
		errMsg = s.startCard(c, "", from)
	}
	if errMsg == "" {
		s.autoRun(b.ID)
	}
	defer s.unlock()
	return s.result(c, errMsg)
}

func (s *Service) setPlace(c *Card, in *jsonx.Object) error {
	workspace := c.Workspace
	for _, f := range []struct {
		get func(*jsonx.Object) (opt, error)
		p   *string
	}{
		{func(in *jsonx.Object) (opt, error) { return optional(in, "workspace") }, &c.Workspace},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "cwd") }, &c.Cwd},
		{agentOf, &c.Agent},
		{modelOf, &c.Model},
		{reasoningEffortOf, &c.ReasoningEffort},
		{worktreeModeOf, &c.WorktreeMode},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "worktreePath") }, &c.WorktreePath},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "worktreeBase") }, &c.WorktreeBase},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "accountId") }, &c.AccountID},
		{func(in *jsonx.Object) (opt, error) { return optional(in, "computerId") }, &c.ComputerID},
	} {
		o, err := f.get(in)
		if err != nil {
			return err
		}
		o.apply(f.p)
	}
	if in.Has("verify") {
		v, err := parseVerify(in.Val("verify"))
		if err != nil {
			return err
		}
		c.Verify = v
	}
	if in.Has("autopilot") {
		p, err := parseAutopilot(in.Val("autopilot"))
		if err != nil {
			return err
		}
		c.Autopilot = p
	}
	return s.keepFolder(in, c.Workspace, workspace, c.Cwd, &c.WorkspaceFolder)
}

// nameCard is a title for a card given only details: the tool model's,
// else their first line. Called without the lock.
func (s *Service) nameCard(ctx context.Context, details string) string {
	line := trim(strings.SplitN(trim(details), "\n", 2)[0])
	first := line
	if len16(line) > nameFbMax {
		first = trimEnd(slice16(line, nameFbMax-1)) + "…"
	}
	if s.o.NameCard == nil {
		return first
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), nameWait)
	defer cancel()
	type answer struct {
		t   string
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		t, err := s.o.NameCard(ctx, details)
		ch <- answer{t, err}
	}()
	var a answer
	select {
	case a = <-ch:
	case <-ctx.Done():
		return first
	}
	if a.err != nil {
		log.Printf("[Board] naming a card: %v", a.err)
		return first
	}
	if t := trim(collapse(a.t)); t != "" && len16(t) <= titleMax {
		return t
	}
	return first
}

// UpdateCard is updateCard.
func (s *Service) UpdateCard(id string, in *jsonx.Object, from From) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	c, err := s.findCard(id)
	if err != nil {
		return nil, err
	}
	title, has, err := text(in, "title", titleMax)
	if err != nil {
		return nil, err
	}
	title = trim(title)
	if has && title == "" {
		return nil, bad("a card needs a title")
	}
	column, err := columnOf(in)
	if err != nil {
		return nil, err
	}
	index := -1
	if in.Has("index") {
		n := jsonx.ToNumber(in.Val("index"))
		if n != float64(int(n)) || n < 0 {
			return nil, bad("index is a whole number from 0")
		}
		index = int(n)
	}
	detach, err := idList(in, "detach")
	if err != nil {
		return nil, err
	}
	attach, err := idList(in, "attach")
	if err != nil {
		return nil, err
	}
	leaving := 0
	for _, a := range c.Attachments {
		if contains(detach, a.ID) {
			leaving++
		}
	}
	staged, err := s.staged(c, attach, leaving)
	if err != nil {
		return nil, err
	}
	s.detach(c, detach)
	if err := s.claim(c, staged); err != nil {
		return nil, err
	}
	if title != "" {
		c.Title = title
	}
	body, has, err := text(in, "body", 20_000)
	if err != nil {
		return nil, err
	}
	if has {
		c.Body = body
	}
	if err := s.setPlace(c, in); err != nil {
		return nil, err
	}
	// Edited or moved by the person: an old start error is theirs to retry.
	c.Error = nil
	c.UpdatedAt = s.nowIso()
	was := c.Column
	if column != "" || index >= 0 {
		to := column
		if to == "" {
			to = c.Column
		}
		s.place(c, to, index)
	}
	if column == "done" && was != "done" {
		c.FinishedAt = c.UpdatedAt
	}
	errMsg := ""
	if column == "doing" && was != "doing" && s.liveChat(c) == nil {
		// Moved into In progress with no chat working on it: start one.
		errMsg = s.startCard(c, "", from)
	} else {
		s.save()
		s.changed(c.BoardID)
	}
	if column == "done" && was != "done" {
		s.archiveChat(c)
		s.finishIssue(c.ID)
	}
	s.autoRun(c.BoardID)
	return s.result(c, errMsg)
}

// archiveChat: on a board that archives accepted cards' chats, archives
// this card's chat, unless it works on something else again (or the board
// never started it).
func (s *Service) archiveChat(c *Card) {
	b := s.boardOf(c)
	h := s.host()
	if b == nil || b.ArchiveDone == nil || !*b.ArchiveDone || c.Chat == nil || c.Chat.PaneID == "" || h == nil || c.Tracked {
		return
	}
	pane := c.Chat.PaneID
	// The same chat carrying on another card stays open.
	for _, x := range s.cards {
		if x != c && x.Chat != nil && x.Chat.PaneID == pane && x.Column != "done" {
			return
		}
	}
	s.goWork(func() {
		err := h.Archive(pane)
		s.lock()
		defer s.unlock()
		if err != nil {
			s.log(c, Event{Event: "error", Note: "archiving its chat: " + err.Error()})
		} else {
			s.log(c, Event{Event: "archived", PaneID: pane})
		}
		s.save()
		s.changed(c.BoardID)
	})
}

// DeleteCard is deleteCard.
func (s *Service) DeleteCard(id string) error {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	c, err := s.findCard(id)
	if err != nil {
		return err
	}
	// Its item is not taken again; its issue, still open, neither.
	skipItem(s.boardOf(c), c)
	skipIssue(s.boardOf(c), c)
	var cards []*Card
	for _, x := range s.cards {
		if x != c {
			cards = append(cards, x)
		}
	}
	s.cards = cards
	if s.ap != nil {
		s.ap.DeleteCardRun(c.ID)
	}
	removeDir(s.cardDir(c))
	removeDir(s.thumbDir(c))
	s.renumber(c.BoardID, c.Column)
	s.save()
	s.changed(c.BoardID)
	s.autoRun(c.BoardID)
	return nil
}

// RunCard starts a card now: a new chat, or free chat pane continued.
func (s *Service) RunCard(id string, in *jsonx.Object, from From) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	c, err := s.findCard(id)
	if err != nil {
		return nil, err
	}
	pane, err := optional(in, "pane")
	if err != nil {
		return nil, err
	}
	errMsg := s.startCard(c, pane.v, from)
	s.autoRun(c.BoardID)
	return s.result(c, errMsg)
}

// SendCard is more work for a card's chat; the card goes back to doing.
func (s *Service) SendCard(id string, in *jsonx.Object, from From) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	s.syncProjects()
	c, err := s.findCard(id)
	if err != nil {
		return nil, err
	}
	note, _, err := text(in, "text", 20_000)
	if err != nil {
		return nil, err
	}
	if note = trim(note); note == "" {
		return nil, bad("say what to send")
	}
	h := s.host()
	if h == nil {
		return nil, &Error{502, "herdr_unavailable", "herdr is not set up on this computer"}
	}
	if c.Chat == nil || s.liveChat(c) == nil {
		// Its chat is gone: a new one gets the card with the note.
		if b := trim(c.Body); b != "" {
			c.Body = b + "\n\n" + note
		} else {
			c.Body = note
		}
		return s.result(c, s.startCard(c, "", from))
	}
	body := jsonx.NewObject()
	body.Set("text", SendText(c, s.boardOf(c), note))
	body.Set("pane", c.Chat.PaneID)
	thread, needMain := s.followThread(c, from)
	task := s.followTask(c, note)
	s.unlock()
	if needMain {
		thread = h.MainThread()
	}
	if thread != "" {
		body.Set("thread_id", thread)
	}
	_, err = h.Start(body, task)
	s.lock()
	if err != nil {
		return nil, err
	}
	s.log(c, Event{Event: "sent", Note: note})
	s.place(c, "doing", -1)
	c.Error = nil
	c.FinishedAt = ""
	c.UpdatedAt = s.nowIso()
	s.save()
	s.changed(c.BoardID)
	return s.result(c, "")
}

// ── Starting ────────────────────────────────────────────────────────

// liveChat is the card's chat while it still exists; nil when gone (or
// herdr is down).
func (s *Service) liveChat(c *Card) *Pane {
	if c.Chat == nil {
		return nil
	}
	if p := s.panes()[c.Chat.PaneID]; p != nil && p.Agent != "" {
		return p
	}
	return nil
}

// followThread is the conversation that follows the card's chat: the
// asker's, else (needMain) the main one for a followed board.
func (s *Service) followThread(c *Card, from From) (thread string, needMain bool) {
	if from.ThreadID != "" {
		return from.ThreadID, false
	}
	b := s.boardOf(c)
	if b != nil && b.FollowTarget != "" {
		return b.FollowTarget, false
	}
	return "", b != nil && b.Follow
}

func (s *Service) followTask(c *Card, task string) string {
	name := c.BoardID
	if b := s.boardOf(c); b != nil {
		name = b.Name
	}
	return task + "\n\n(Card " + c.ID + " on the board “" + name + "”. It moves to Review by itself when the chat stops; when the work is done the way the user counts it, `alma board move " + c.ID + " done`.)"
}

// fail is startCard's fail: the card keeps the error and leaves doing.
func (s *Service) fail(c *Card, msg string) string {
	c.Error = &msg
	s.log(c, Event{Event: "error", Note: msg})
	if c.Column == "doing" {
		s.place(c, "todo", 0)
	}
	c.UpdatedAt = s.nowIso()
	s.save()
	s.changed(c.BoardID)
	return msg
}

// startCard opens the card's chat and sends it the card; it returns the
// error that stopped it. Called with the lock held, it lets it go while
// herdr works.
func (s *Service) startCard(c *Card, pane string, from From) string {
	h, ok, msg := s.prepStart(c, pane)
	if !ok {
		return msg
	}
	return s.runStart(c, pane, from, h)
}

// prepStart is startCard up to its first await: ok when the card is now
// starting.
func (s *Service) prepStart(c *Card, pane string) (Host, bool, string) {
	if s.starting[c.ID] {
		return nil, false, ""
	}
	h := s.host()
	if h == nil {
		return nil, false, s.fail(c, "herdr is not set up on this computer")
	}
	b := s.boardOf(c)
	if pane == "" && placeOf(c, b, nil).empty() {
		return nil, false, s.fail(c, "Say where it runs: set the board’s workspace or folder (or the card’s).")
	}
	s.starting[c.ID] = true
	return h, true, ""
}

// runStart is the rest of startCard (the lock held on entry and return).
func (s *Service) runStart(c *Card, pane string, from From, h Host) (msg string) {
	defer delete(s.starting, c.ID)
	s.unlock()
	h.EnsureOnline()
	s.lock()
	if !h.Online() {
		return s.fail(c, "herdr is not running")
	}
	b := s.boardOf(c)
	var to target
	if pane == "" {
		all := s.workspaces()
		var err error
		if to, err = placeOf(c, b, all).target(all); err != nil {
			return s.fail(c, err.Error())
		}
	}
	// If Autopilot is enabled on the card or board, run via Autopilot engine
	// (verification command is resolved automatically by the LLM if not set manually).
	if pane == "" && !autopilot.Disabled() {
		if pol := effectiveAutopilot(c, b); pol != nil && pol.Enabled {
			if _, err := s.startAutopilotCardLocked(c, b, to, nil, nil); err != nil {
				return s.fail(c, err.Error())
			}
			return ""
		}
	}
	agent := c.Agent
	if agent == "" && b != nil {
		agent = b.Agent
	}
	task := TaskText(c)
	// A chat that is already open (--pane) keeps the model it runs on.
	model := ""
	effort := ""
	if pane == "" {
		model = CardModel(c, b)
		effort = c.ReasoningEffort
	}
	prompt := task
	worktree := pane == "" && b != nil && b.Worktrees != nil && *b.Worktrees
	switch c.WorktreeMode {
	case "new":
		worktree = pane == ""
	case "none":
		worktree = false
	case "reuse":
		worktree = false
		if c.WorktreePath != "" {
			to.cwd = c.WorktreePath
		}
	}
	wtBase := c.WorktreeBase
	if wtBase == "" && b != nil {
		wtBase = b.WorktreeBase
	}
	if b != nil {
		run := Run{Workspace: &to.name, Cwd: &to.cwd, Agent: &agent, Model: &model, Worktree: worktree}
		if pane != "" {
			empty := ""
			run = Run{Model: &empty}
		}
		prompt = CardPrompt(c, b, s.cardsOf(b.ID, ""), "doing", run)
	}
	body := jsonx.NewObject()
	body.Set("text", prompt)
	if pane != "" {
		body.Set("pane", pane)
	} else {
		if to.workspace != "" {
			body.Set("workspace", to.workspace)
		}
		if to.cwd != "" {
			body.Set("cwd", to.cwd)
		}
		body.Set("new_workspace", true)
		if worktree {
			body.Set("worktree", true)
			if wtBase != "" {
				body.Set("worktreeBase", wtBase)
			}
		}
	}
	if agent != "" {
		body.Set("agent", agent)
	}
	if model != "" {
		body.Set("args", []any{"--model", model})
	}
	if effort != "" {
		body.Set("reasoningEffort", effort)
	}
	if c.AccountID != "" {
		body.Set("account", c.AccountID)
	}
	body.Set("title", clip(c.Title, 60))
	thread, needMain := s.followThread(c, from)
	followTask := s.followTask(c, task)
	s.unlock()
	if needMain {
		thread = h.MainThread()
	}
	if thread != "" {
		body.Set("thread_id", thread)
	}
	res, err := h.Start(body, followTask)
	s.lock()
	if err != nil {
		return s.fail(c, err.Error())
	}
	c.Chat = &Chat{PaneID: res.PaneID, WorkspaceID: res.WorkspaceID, Workspace: res.Workspace, Agent: res.Agent}
	if c.Column != "doing" {
		s.place(c, "doing", -1)
	}
	note := res.Agent + " in " + res.Workspace
	if res.Branch != "" {
		note += " (" + res.Branch + ")"
	}
	s.log(c, Event{Event: "started", PaneID: res.PaneID, Note: note})
	c.Error = nil
	c.LastReply = nil
	c.FinishedAt = ""
	c.StartedAt = s.nowIso()
	c.UpdatedAt = c.StartedAt
	delete(s.missing, c.ID)
	s.save()
	s.changed(c.BoardID)
	return ""
}

// autoRun fills a board's free doing slots from the top of todo. Called
// with the lock held: what Node runs before its first await runs here;
// the rest goes on in the background.
func (s *Service) autoRun(boardID string) {
	var b *Board
	for _, x := range s.boards {
		if x.ID == boardID {
			b = x
		}
	}
	if b == nil || b.Parallel <= 0 || s.absent[boardID] || s.autoRunning[boardID] {
		return
	}
	if h := s.host(); h == nil || !h.Online() {
		return
	}
	s.autoRunning[boardID] = true
	next, h := s.autoNext(b)
	if next == nil {
		delete(s.autoRunning, boardID)
		return
	}
	s.goWork(func() {
		s.lock()
		defer s.unlock()
		defer delete(s.autoRunning, boardID)
		for next != nil {
			s.runStart(next, "", From{}, h)
			next, h = s.autoNext(b)
		}
	})
}

// autoNext is one turn of autoRun's loop: the next card, now starting,
// or nil when the board is full, paused or has none to start. Cards
// that fail at once are passed over.
func (s *Service) autoNext(b *Board) (*Card, Host) {
	for {
		if !s.hasBoard(b) || b.Parallel <= 0 || s.absent[b.ID] {
			return nil, nil
		}
		// Peak hours: nothing new starts; the tick tries again once they are over.
		if PausedAt(b.Pause, s.now()) {
			return nil, nil
		}
		busy := map[string]bool{}
		for _, c := range s.cardsOf(b.ID, "doing") {
			busy[c.ID] = true
		}
		for id := range s.starting {
			for _, c := range s.cards {
				if c.ID == id && c.BoardID == b.ID {
					busy[id] = true
				}
			}
		}
		if len(busy) >= b.Parallel {
			return nil, nil
		}
		// A card that failed to start waits for the person (edit or move clears it).
		var next *Card
		for _, c := range s.cardsOf(b.ID, "todo") {
			if c.Error == nil && !s.starting[c.ID] {
				next = c
				break
			}
		}
		if next == nil {
			return nil, nil
		}
		if h, ok, _ := s.prepStart(next, ""); ok {
			return next, h
		}
	}
}

// ── Following the chats ─────────────────────────────────────────────

func (s *Service) after(d time.Duration, f func()) func() bool {
	if s.o.After != nil {
		return s.o.After(d, f)
	}
	return time.AfterFunc(d, f).Stop
}

// statusChanged: a chat starts working (its cards in review go back to
// doing) or stops (held SettleTime, its cards go to review).
func (s *Service) statusChanged(pane, from, to string) {
	isAutopilotPane := s.ap != nil && s.ap.HasPane(pane)
	var boards []string
	for _, c := range s.cards {
		if c.Chat != nil && c.Chat.PaneID == pane && s.shown(c) && !contains(boards, c.BoardID) {
			boards = append(boards, c.BoardID)
		}
	}
	if len(boards) == 0 && !isAutopilotPane {
		return
	}
	if t := s.settle[pane]; t != nil {
		t.stop()
	}
	delete(s.settle, pane)
	if isAutopilotPane && to == "blocked" {
		s.goWork(func() {
			s.ap.OnPaneSettled(pane, "blocked", "")
		})
	}
	if to == "working" {
		for _, c := range s.cards {
			if c.Chat == nil || c.Chat.PaneID != pane || c.Column != "review" || !s.shown(c) {
				continue
			}
			s.place(c, "doing", -1)
			c.FinishedAt = ""
			c.UpdatedAt = s.nowIso()
		}
		s.save()
	} else if from == "working" && (to == "done" || to == "idle") {
		t := &settleTimer{}
		t.stop = s.after(SettleTime, func() {
			s.lock()
			if s.settle[pane] != t {
				s.unlock()
				return
			}
			delete(s.settle, pane)
			s.chatStopped(pane, to)
			s.unlock()
		})
		s.settle[pane] = t
	}
	// Status alone (working ↔ blocked) changes what the card shows.
	for _, b := range boards {
		s.changed(b)
	}
}

// chatStopped: a card's chat stopped and held still; its cards go to
// review with the chat's last words (unless owned by an active Autopilot run).
func (s *Service) chatStopped(pane, status string) {
	if p := s.panes()[pane]; p != nil && p.AgentStatus != status {
		return
	}
	reply := ""
	if h := s.host(); h != nil {
		s.unlock()
		r, err := h.LastReply(pane)
		s.lock()
		if err == nil {
			reply = r
		}
	}
	if s.ap != nil && s.ap.HasPane(pane) {
		s.goWork(func() {
			s.ap.OnPaneSettled(pane, status, reply)
		})
		return
	}
	var boards []string
	for _, c := range s.cards {
		if c.Chat == nil || c.Chat.PaneID != pane || c.Column != "doing" || !s.shown(c) {
			continue
		}
		s.toReview(c, reply)
		if !contains(boards, c.BoardID) {
			boards = append(boards, c.BoardID)
		}
	}
	if len(boards) == 0 {
		return
	}
	s.save()
	for _, b := range boards {
		s.changed(b)
		s.autoRun(b)
	}
}

func (s *Service) toReview(c *Card, reply string) {
	s.place(c, "review", -1)
	if reply != "" {
		r := clip(trim(reply), replyMax)
		c.LastReply = &r
	}
	c.FinishedAt = s.nowIso()
	c.UpdatedAt = c.FinishedAt
}

// sweep: cards in doing whose chat was closed go to review; boards with
// room start more.
func (s *Service) sweep() {
	// A pull or a teammate's edit shows up within a tick.
	s.syncProjects()
	s.syncIssuesDue()
	s.projectsDue()
	if s.ap != nil && s.ap.ActiveCount() > 0 && s.watchdogBusy.CompareAndSwap(false, true) {
		s.goWork(func() {
			defer s.watchdogBusy.Store(false)
			s.ap.WatchdogTick(context.Background())
		})
	}
	panes := s.panes()
	if panes == nil {
		return
	}
	var boards []string
	for _, c := range s.cards {
		if c.Column != "doing" || c.Chat == nil || s.starting[c.ID] {
			continue
		}
		// Cards actively managed by Autopilot handle their own multi-track panes.
		if s.ap != nil {
			if sum := s.ap.SummaryOf(c.ID); sum != nil && (sum.Status == "running" || sum.Status == "paused") {
				continue
			}
		}
		if p := panes[c.Chat.PaneID]; p != nil && p.Agent != "" {
			delete(s.missing, c.ID)
			continue
		}
		s.missing[c.ID]++
		if s.missing[c.ID] < goneTicks {
			continue
		}
		delete(s.missing, c.ID)
		s.toReview(c, "")
		if !contains(boards, c.BoardID) {
			boards = append(boards, c.BoardID)
		}
	}
	if len(boards) > 0 {
		s.save()
	}
	for _, b := range boards {
		s.changed(b)
	}
	for _, b := range append([]*Board(nil), s.boards...) {
		if b.Parallel > 0 {
			s.autoRun(b.ID)
		}
	}
	s.announceChatChanges()
}

// Card is one card, with its history.
func (s *Service) Card(id string) (*jsonx.Object, error) {
	s.lock()
	defer s.unlock()
	c, err := s.findCard(id)
	if err != nil {
		return nil, err
	}
	return s.cardView(c, s.panes()), nil
}

// AutoRun fills a board's free In-progress slots from the top of To do.
func (s *Service) AutoRun(boardID string) {
	s.lock()
	defer s.unlock()
	s.autoRun(boardID)
}

// AnnounceChatChanges is one look at the chats' status and titles (tests).
func (s *Service) AnnounceChatChanges() {
	s.lock()
	defer s.unlock()
	s.announceChatChanges()
}

// Sweep runs one tick's sweep (tests).
func (s *Service) Sweep() {
	s.lock()
	defer s.unlock()
	s.attach()
	s.sweep()
}

// announceChatChanges tells Changed of each board whose cards' chats show
// another status or title than last time.
func (s *Service) announceChatChanges() {
	panes := s.panes()
	if panes == nil {
		return
	}
	sig := map[string]string{}
	var order []string
	for _, c := range s.cards {
		if c.Chat == nil {
			continue
		}
		st, title := chatStatus(c, panes)
		if _, ok := sig[c.BoardID]; !ok {
			order = append(order, c.BoardID)
		}
		sig[c.BoardID] += c.ID + ":" + st + ":" + title + ";"
	}
	for _, id := range order {
		before, ok := s.seen[id]
		s.seen[id] = sig[id]
		if ok && before != sig[id] {
			s.changed(id)
		}
	}
	for id := range s.seen {
		if _, ok := sig[id]; !ok {
			delete(s.seen, id)
		}
	}
}

func (s *Service) log(c *Card, e Event) {
	e.At = s.nowIso()
	if e.Note != "" {
		e.Note = clip(trim(collapse(e.Note)), 200)
	}
	c.History = append(c.History, e)
	if n := len(c.History); n > historyMax {
		c.History = append([]Event(nil), c.History[n-historyMax:]...)
	}
}

// ── Order ───────────────────────────────────────────────────────────

// place puts a card at index of column (-1: the bottom when moved there,
// where it was when it stays) and renumbers both columns.
func (s *Service) place(c *Card, column string, index int) {
	from := c.Column
	var others []*Card
	for _, x := range s.cardsOf(c.BoardID, column) {
		if x != c {
			others = append(others, x)
		}
	}
	at := len(others)
	switch {
	case index >= 0:
		at = min(index, len(others))
	case from == column:
		at = min(c.Order, len(others))
	}
	at = max(at, 0)
	others = append(others[:at], append([]*Card{c}, others[at:]...)...)
	c.Column = column
	for i, x := range others {
		x.Order = i
	}
	if from != column {
		s.renumber(c.BoardID, from)
		s.log(c, Event{Event: "moved", From: from, To: column})
		// Moved here (by the person, or its chat's work): its item follows.
		if c.Item != nil && !s.fromProject {
			next := *c.Item
			next.MovedAt = s.nowIso()
			c.Item = &next
			if b := s.boardOf(c); b != nil && b.ProjectSync != nil {
				s.projectRun(c.BoardID)
			}
		}
	}
}

func (s *Service) renumber(boardID, column string) {
	for i, c := range s.cardsOf(boardID, column) {
		c.Order = i
	}
}

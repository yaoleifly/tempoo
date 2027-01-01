package swarm

// service.go is swarm.ts' SwarmService: each swarm's files under
// <userData>/swarms/<id>/ (swarm.json, board.jsonl, plan.json), and the
// doorbell: a post that names a member is handed to its chat when that
// chat is free, a worker whose turn ends silent is nudged once, and a
// swarm where nobody works is reported to its coordinator (the stall
// monitor).
//
// Node's service is one thread; here one lock guards the swarms, and
// herdr's calls (starting a task, closing a tab) run outside it, as the
// promises Node awaits or leaves running.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Error is SwarmError: a status, a code and the message.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func fail(status int, code, msg string) *Error { return &Error{status, code, msg} }

// RPCError is HerdrRpcError: herdr refused a call (502 when herdr is not
// there, 400 otherwise).
type RPCError struct {
	Code    string
	Message string
}

func (e *RPCError) Error() string { return e.Message }

// Started is what herdr's start answers.
type Started struct {
	PaneID      string
	Agent       string
	WorkspaceID string
}

// Host is the part of herdr a swarm uses (BoardHerdrHost).
type Host interface {
	// Panes is panes(): herdr's panes by id; nil when herdr is offline or
	// its snapshot has no panes.
	Panes() map[string]*Pane
	// Start is start(): a task in a new chat, or a message to a pane.
	Start(body *jsonx.Object) (Started, error)
	// Call is one herdr socket call.
	Call(method string, params *jsonx.Object) error
	// Join calls onStatus on each status change, until leave.
	Join(onStatus func()) (leave func())
}

// Options are SwarmServiceOptions.
type Options struct {
	Dir string
	// Branch is a branch name made up here as the repository at dir takes
	// it: with the branch prefix setting (nil: as it is).
	Branch func(dir, name string) string
	// Host is herdr, nil while it is not running here.
	Host func() Host
	// Changed is told each write (broadcast swarm_changed).
	Changed func(id string)
	// Now is Date.now in ms (nil: the clock).
	Now func() float64
	// Git runs git in dir (nil: the git on PATH, 120 s).
	Git func(dir string, args ...string) (string, error)
}

var agents = []string{"claude", "codex", "pi", "codebuddy"}

const (
	tickMS = 5_000
	// settleMS: a stop held this long ends a turn; chats flip through
	// states as they answer.
	settleMS = 4_000
	// startGraceMS: a new member's chat is starting, not stopped, for this
	// long.
	startGraceMS  = 90_000
	postsMax      = 20_000
	textMax       = 16_000
	membersMax    = 40
	snapshotPosts = 600
)

type liveState struct {
	// working: when each member was last seen working (unset once its
	// turn's end was handled).
	working map[string]float64
	// stoppedAt: when each member's chat was last seen not working.
	stoppedAt  map[string]float64
	delivering map[string]bool
	// startedAt: when each member's chat was asked to start.
	startedAt map[string]float64
	// revivedAt: when a stopped member was last opened again.
	revivedAt map[string]float64

	// promptedAt: when the service last wrote to each member's chat.
	promptedAt map[string]float64
	// seen: the board's last post when each member was last seen stopped.
	seen map[string]int
	// asked: the members last seen waiting on a question in their chats.
	asked map[string]bool
}

// Service is SwarmService.
type Service struct {
	o Options

	mu      sync.Mutex
	order   []string // the Map's order: load, then creation
	swarms  map[string]*State
	posts   map[string][]*Post
	plans   map[string]any
	live    map[string]*liveState
	waiters map[int]chan struct{}
	nextW   int
	stopped chan struct{}
	leave   func()

	kmu       sync.Mutex
	kickTimer *time.Timer
}

// New loads the swarms under o.Dir.
func New(o Options) *Service {
	s := &Service{o: o, swarms: map[string]*State{}, posts: map[string][]*Post{}, plans: map[string]any{}, live: map[string]*liveState{}, waiters: map[int]chan struct{}{}}
	s.load()
	return s
}

func (s *Service) now() float64 {
	if s.o.Now != nil {
		return s.o.Now()
	}
	return float64(time.Now().UnixMilli())
}

// isoOf is new Date(ms).toISOString().
func isoOf(ms float64) string {
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z")
}

// parseISO is Date.parse for the ISO times swarm files hold (NaN for
// anything else).
func parseISO(v string) float64 {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return math.NaN()
	}
	return float64(t.UnixMilli())
}

func newID() string {
	var b [5]byte
	_, _ = rand.Read(b[:])
	return "sw_" + hex.EncodeToString(b[:])
}

// ── Files ──────────────────────────────────────────────────────

func (s *Service) dirOf(id string) string { return filepath.Join(s.o.Dir, id) }

func (s *Service) load() {
	ents, err := os.ReadDir(s.o.Dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		id := e.Name()
		if !strings.HasPrefix(id, "sw_") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.dirOf(id), "swarm.json"))
		if err != nil {
			log.Printf("[swarm] load %s %v", id, err)
			continue
		}
		var st State
		if err := json.Unmarshal(raw, &st); err != nil {
			log.Printf("[swarm] load %s %v", id, err)
			continue
		}
		if st.ID == "" || !hasMembers(raw) {
			continue
		}
		if st.Channels == nil {
			st.Channels = []Channel{{Name: Main}}
		}
		if st.Monitor == nil {
			st.Monitor = &Monitor{}
		}
		for _, m := range st.Members.Values() {
			if m.Channels == nil {
				m.Channels = []string{}
			}
		}
		if _, ok := s.swarms[st.ID]; !ok {
			s.order = append(s.order, st.ID)
		}
		s.swarms[st.ID] = &st
		var posts []*Post
		if b, err := os.ReadFile(filepath.Join(s.dirOf(id), "board.jsonl")); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if jsonx.TrimJS(line) == "" {
					continue
				}
				var p Post
				if json.Unmarshal([]byte(line), &p) != nil {
					continue // a torn last line
				}
				if p.To == nil {
					p.To = []string{}
				}
				posts = append(posts, &p)
			}
		}
		s.posts[st.ID] = posts
		next := st.NextSeq
		if next == 0 {
			next = 1
		}
		last := 0
		if len(posts) > 0 {
			last = posts[len(posts)-1].Seq
		}
		st.NextSeq = max(next, last+1)
		if b, err := os.ReadFile(filepath.Join(s.dirOf(id), "plan.json")); err == nil {
			if v, err := jsonx.Parse(b); err == nil {
				s.plans[st.ID] = v
			}
		}
	}
}

// hasMembers is s.members being truthy: there, and not null.
func hasMembers(raw []byte) bool {
	var o map[string]json.RawMessage
	if json.Unmarshal(raw, &o) != nil {
		return false
	}
	m, ok := o["members"]
	return ok && string(bytes.TrimSpace(m)) != "null"
}

func (s *Service) save(st *State) {
	st.UpdatedAt = isoOf(s.now())
	dir := s.dirOf(st.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("[swarm] save %s %v", st.ID, err)
		return
	}
	b, err := marshalIndentJS(st)
	if err != nil {
		log.Printf("[swarm] save %s %v", st.ID, err)
		return
	}
	tmp := filepath.Join(dir, fmt.Sprintf("swarm.json.%d.tmp", os.Getpid()))
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		log.Printf("[swarm] save %s %v", st.ID, err)
		return
	}
	if err := os.Rename(tmp, filepath.Join(dir, "swarm.json")); err != nil {
		log.Printf("[swarm] save %s %v", st.ID, err)
		return
	}
	s.changed(st.ID)
}

// marshalIndentJS is JSON.stringify(v, null, 2).
func marshalIndentJS(v any) ([]byte, error) {
	b, err := marshalJS(v)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b, "", "  "); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (s *Service) changed(id string) {
	if s.o.Changed != nil {
		go s.o.Changed(id)
	}
}

func (s *Service) liveOf(id string) *liveState {
	l := s.live[id]
	if l == nil {
		l = &liveState{working: map[string]float64{}, stoppedAt: map[string]float64{}, delivering: map[string]bool{}, startedAt: map[string]float64{}, revivedAt: map[string]float64{},
			promptedAt: map[string]float64{}, seen: map[string]int{}, asked: map[string]bool{}}
		s.live[id] = l
	}
	return l
}

// ── herdr ──────────────────────────────────────────────────────

func (s *Service) hostOrNil() Host {
	if s.o.Host == nil {
		return nil
	}
	return s.o.Host()
}

func (s *Service) host() (Host, error) {
	h := s.hostOrNil()
	if h == nil {
		return nil, fail(503, "herdr_unavailable", "herdr is not running here")
	}
	return h, nil
}

func (s *Service) panes() map[string]*Pane {
	h := s.hostOrNil()
	if h == nil {
		return nil
	}
	return h.Panes()
}

// closePane closes a member's chat. A pane alone in its tab goes with the
// tab: Herdr.app's core (Windows) answers only tab.close and
// workspace.close, and pane.close there left every killed member's chat
// open. Called without the lock.
func (s *Service) closePane(h Host, pane string) {
	snap := h.Panes()
	tab := ""
	if p := snap[pane]; p != nil {
		tab = p.TabID
	}
	alone := tab != ""
	if alone {
		for _, p := range snap {
			if p.TabID == tab && p.PaneID != pane {
				alone = false
				break
			}
		}
	}
	params := jsonx.NewObject()
	var err error
	if alone {
		params.Set("tab_id", tab)
		err = h.Call("tab.close", params)
	} else {
		params.Set("pane_id", pane)
		err = h.Call("pane.close", params)
	}
	if err != nil {
		log.Printf("[swarm] close %s %v", pane, err)
	}
}

// states is states(): each member's state, in the members' order.
func (s *Service) states(st *State, panes map[string]*Pane) []NamedState {
	l := s.liveOf(st.ID)
	out := make([]NamedState, 0, st.Members.Len())
	now := s.now()
	for _, m := range st.Members.Values() {
		started, ok := l.startedAt[m.Name]
		if !ok {
			started = parseISO(m.JoinedAt)
		}
		recent := now-started < startGraceMS || m.PaneID == ""
		var pane *Pane
		if m.PaneID != "" && panes != nil {
			pane = panes[m.PaneID]
		}
		out = append(out, NamedState{m.Name, StateOf(m, pane, panes != nil, recent)})
	}
	return out
}

func stateOf(states []NamedState, name string) string {
	for _, e := range states {
		if e.Name == name {
			return e.State
		}
	}
	return ""
}

// Start runs the doorbell: a sweep every five seconds, and soon after a
// chat's status changes.
func (s *Service) Start() {
	s.mu.Lock()
	if s.stopped != nil {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.stopped = stop
	s.mu.Unlock()
	s.attach()
	go func() {
		t := time.NewTicker(tickMS * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.attach()
				s.Sweep()
			}
		}
	}()
}

// Stop ends the doorbell.
func (s *Service) Stop() {
	s.mu.Lock()
	if s.stopped != nil {
		close(s.stopped)
		s.stopped = nil
	}
	leave := s.leave
	s.leave = nil
	s.mu.Unlock()
	if leave != nil {
		leave()
	}
	s.kmu.Lock()
	if s.kickTimer != nil {
		s.kickTimer.Stop()
		s.kickTimer = nil
	}
	s.kmu.Unlock()
}

func (s *Service) attach() {
	s.mu.Lock()
	has := s.leave != nil
	s.mu.Unlock()
	if has {
		return
	}
	h := s.hostOrNil()
	if h == nil {
		return
	}
	leave := h.Join(func() { s.kick(300) })
	s.mu.Lock()
	if s.leave == nil {
		s.leave = leave
		leave = nil
	}
	s.mu.Unlock()
	if leave != nil {
		leave()
	}
}

// kick asks for a sweep soon: after a post, or a chat's status change. It
// takes no swarm lock (herdr's hub calls it with its own held).
func (s *Service) kick(delayMS int) {
	s.kmu.Lock()
	defer s.kmu.Unlock()
	if s.kickTimer != nil {
		return
	}
	s.kickTimer = time.AfterFunc(time.Duration(delayMS)*time.Millisecond, func() {
		s.kmu.Lock()
		s.kickTimer = nil
		s.kmu.Unlock()
		s.Sweep()
	})
}

// Sweep is one pass over every open swarm: deliveries, turn ends, the
// monitor.
func (s *Service) Sweep() {
	panes := s.panes()
	if panes == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		st := s.swarms[id]
		if st.Done != nil && s.now()-parseISO(st.Done.At) > 60*60_000 {
			continue
		}
		s.sweepOne(st, panes)
	}
}

func (s *Service) sweepOne(st *State, panes map[string]*Pane) {
	l := s.liveOf(st.ID)
	states := s.states(st, panes)
	posts := s.posts[st.ID]
	now := s.now()
	pending := map[string]int{}
	dirty := false
	for _, m := range st.Members.Values() {
		if m.Killed {
			continue
		}
		state := stateOf(states, m.Name)
		if s.noteAnswer(st, l, m, state, panes[m.PaneID]) {
			dirty = true
		}
		if state == "working" || state == "blocked" {
			l.working[m.Name] = now
			delete(l.stoppedAt, m.Name)
		} else if _, ok := l.stoppedAt[m.Name]; !ok {
			l.stoppedAt[m.Name] = now
		}
		todo := PendingFor(m, posts)
		pending[m.Name] = len(todo)
		if state == "stopped" && len(todo) > 0 && m.Role == "worker" {
			_, left := panes[m.PaneID]
			s.revive(st, m, todo, left)
			continue
		}
		if state != "waiting" {
			continue
		}
		since, ok := l.stoppedAt[m.Name]
		if !ok {
			since = now
		}
		if now-since < settleMS {
			continue
		}
		if m.Intro != "" {
			intro := m.Intro
			m.Intro = ""
			dirty = true
			s.prompt(st, m, intro, func() {
				m.Intro = intro
				s.save(st)
			})
			continue
		}
		if len(todo) > 0 {
			s.deliver(st, m, todo)
			continue
		}
		// A worker's turn ended (it was working, now held still) with
		// nothing posted since it was woken.
		if _, ok := l.working[m.Name]; ok {
			delete(l.working, m.Name)
			woke := m.Brief
			if m.WokeAt != nil {
				woke = *m.WokeAt
			}
			posted := false
			for _, p := range posts {
				if p.Agent == m.Name && p.Seq > woke {
					posted = true
					break
				}
			}
			if m.Role == "worker" && !m.Done && !posted && (m.NudgedAt == nil || *m.NudgedAt != woke) && st.Done == nil {
				w := woke
				m.NudgedAt = &w
				dirty = true
				parent := m.Parent
				if parent == "" {
					parent = Coordinator
				}
				s.prompt(st, m, NudgeText(m, parent), nil)
			}
		}
	}
	mon, alert := StallTick(StallInput{States: states, Pending: pending, Now: now, Monitor: *st.Monitor, Done: st.Done != nil})
	changed := !SameMonitor(st.Monitor, &mon)
	st.Monitor = &mon
	if c := st.Members.Get(Coordinator); alert && c != nil && stateOf(states, Coordinator) != "killed" {
		s.append(st, MonitorName, StallText(st, states, posts), "", "stall")
		return
	}
	if dirty || changed {
		s.save(st)
	}
}

// ownTurnMS: a turn that starts this soon after the service wrote to a chat
// is the service's, not the person's.
const ownTurnMS = 30_000

// noteAnswer notes that the person answered a member in its own chat: it
// began a turn the service didn't ask for, or went on after a question.
// What was on the board by then is answered; it reports a change.
func (s *Service) noteAnswer(st *State, l *liveState, m *Member, state string, pane *Pane) bool {
	last := st.NextSeq - 1
	switch state {
	case "blocked":
		l.asked[m.Name] = pane != nil && pane.BlockedKind == "ask"
		l.seen[m.Name] = last
		return false
	case "waiting", "stopped":
		l.asked[m.Name] = false
		l.seen[m.Name] = last
		return false
	case "working":
	default:
		return false
	}
	_, stopped := l.stoppedAt[m.Name]
	at, prompted := l.promptedAt[m.Name]
	own := l.delivering[m.Name] || (prompted && s.now()-at < ownTurnMS)
	answered := l.asked[m.Name] || (stopped && !own)
	l.asked[m.Name] = false
	if !answered || l.seen[m.Name] <= m.Answered {
		return false
	}
	m.Answered = l.seen[m.Name]
	return true
}

var leadingMention = lazyre.New(`^@[^` + jsS + `]+[` + jsS + `]*`)

// briefText is text.replace(/^@\S+\s*/, ""): a brief post without its
// @name.
func briefText(text string) string { return leadingMention.ReplaceAllString(text, "") }

func (s *Service) postBySeq(id string, seq int) *Post {
	for _, p := range s.posts[id] {
		if p.Seq == seq {
			return p
		}
	}
	return nil
}

// revive: a post named a member whose chat is gone; it starts again in a
// new chat, with the board to catch up on.
func (s *Service) revive(st *State, m *Member, todo []*Post, paneLeft bool) {
	l := s.liveOf(st.ID)
	h := s.hostOrNil()
	if h == nil || l.delivering[m.Name] {
		return
	}
	if s.now()-l.revivedAt[m.Name] < 2*60_000 {
		return
	}
	l.revivedAt[m.Name] = s.now()
	l.startedAt[m.Name] = s.now()
	l.delivering[m.Name] = true
	brief := "(see the board)"
	if m.Brief != 0 {
		if p := s.postBySeq(st.ID, m.Brief); p != nil {
			brief = briefText(p.Text)
		}
	}
	last := todo[len(todo)-1].Seq
	shown := todo[max(0, len(todo)-8):]
	lines := make([]string, len(shown))
	for i, p := range shown {
		lines[i] = PostLine(p, 3000)
	}
	parent := m.Parent
	if parent == "" {
		parent = Coordinator
	}
	text := WorkerPrompt(st, m, m.Brief, brief, parent) +
		"\n\nYour agent in this chat had exited, so this one picks up your piece. Catch up first with `alma swarm read --since 0`. What woke you:\n\n" +
		strings.Join(lines, "\n\n")
	before := m.LastReadSeq
	m.LastReadSeq = max(m.LastReadSeq, last)
	w := last
	m.WokeAt = &w
	s.save(st)
	body := jsonx.NewObject()
	body.Set("text", text)
	if st.WorkspaceID != "" {
		body.Set("workspace", st.WorkspaceID)
	}
	if cwd := m.Workdir; cwd != "" {
		body.Set("cwd", cwd)
	} else if st.Cwd != nil && *st.Cwd != "" {
		body.Set("cwd", *st.Cwd)
	}
	if m.Agent != "" {
		body.Set("agent", m.Agent)
	}
	body.Set("title", m.Name)
	if args := MemberArgs(m.Agent, m.Model, false); len(args) > 0 {
		body.Set("args", stringsAny(args))
	}
	oldPane := m.PaneID
	go func() {
		r, err := h.Start(body)
		if err == nil && paneLeft && oldPane != r.PaneID {
			// The agent exited and left its shell: that pane goes, the new
			// chat takes its place.
			go s.closePane(h, oldPane)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			log.Printf("[swarm] revive %s %s %v", st.ID, m.Name, err)
			m.LastReadSeq = before
		} else {
			m.PaneID = r.PaneID
		}
		s.save(st)
		delete(l.delivering, m.Name)
		l.promptedAt[m.Name] = s.now()
	}()
}

// deliver hands a member the posts that ring it, in one message.
func (s *Service) deliver(st *State, m *Member, todo []*Post) {
	l := s.liveOf(st.ID)
	if l.delivering[m.Name] {
		return
	}
	last := todo[len(todo)-1].Seq
	// Keep a wake readable: the newest posts, and say how many more.
	shown := todo[max(0, len(todo)-8):]
	text := WakeText(m, shown, st.Title)
	if len(todo) > len(shown) {
		text += fmt.Sprintf("\n(%d earlier posts for you: `alma swarm read --since %d`)", len(todo)-len(shown), todo[0].Seq-1)
	}
	beforeRead, beforeWoke := m.LastReadSeq, m.WokeAt
	m.LastReadSeq = max(m.LastReadSeq, last)
	w := last
	m.WokeAt = &w
	s.save(st)
	s.prompt(st, m, text, func() {
		// Not delivered (busy, waiting on the user): hand it again on a
		// later sweep.
		if m.WokeAt == nil || *m.WokeAt != last {
			return
		}
		m.LastReadSeq = beforeRead
		m.WokeAt = beforeWoke
		s.save(st)
	})
}

// prompt sends text to a member's chat; failed runs with the lock held.
func (s *Service) prompt(st *State, m *Member, text string, failed func()) {
	l := s.liveOf(st.ID)
	h := s.hostOrNil()
	if h == nil || m.PaneID == "" {
		return
	}
	l.delivering[m.Name] = true
	l.promptedAt[m.Name] = s.now()
	l.working[m.Name] = s.now()
	delete(l.stoppedAt, m.Name)
	body := jsonx.NewObject()
	body.Set("text", text)
	body.Set("pane", m.PaneID)
	name := m.Name
	go func() {
		_, err := h.Start(body)
		s.mu.Lock()
		l.promptedAt[name] = s.now()
		s.mu.Unlock()
		if err != nil {
			log.Printf("[swarm] deliver %s %s %v", st.ID, name, err)
			if failed != nil {
				s.mu.Lock()
				failed()
				s.mu.Unlock()
			}
		}
		time.AfterFunc(3*time.Second, func() {
			s.mu.Lock()
			delete(l.delivering, name)
			s.mu.Unlock()
		})
	}()
}

func stringsAny(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

// ── The board ──────────────────────────────────────────────────

// append writes a post; the lock is held.
func (s *Service) append(st *State, from, text, channel, kind string) *Post {
	body := text
	if Len16(text) > textMax {
		body = Slice16(text, textMax-1) + "…"
	}
	m := ParseMentions(body)
	if channel == Main {
		channel = ""
	}
	post := &Post{Seq: st.NextSeq, Agent: from, Text: body, Time: isoOf(s.now()), To: Recipients(st, from, m), All: m.All, Channel: channel, Kind: kind}
	st.NextSeq++
	if post.Kind == "" && IsDonePost(body) {
		post.Kind = "done"
	}
	list := append(s.posts[st.ID], post)
	if len(list) > postsMax {
		list = append([]*Post(nil), list[len(list)-postsMax:]...)
	}
	s.posts[st.ID] = list
	if err := os.MkdirAll(s.dirOf(st.ID), 0o755); err != nil {
		log.Printf("[swarm] append %s %v", st.ID, err)
	} else if line, err := marshalJS(post); err == nil {
		f, err := os.OpenFile(filepath.Join(s.dirOf(st.ID), "board.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = f.Write(append(line, '\n'))
			f.Close()
		}
		if err != nil {
			log.Printf("[swarm] append %s %v", st.ID, err)
		}
	}
	if w := st.Members.Get(from); w != nil {
		w.LastReadSeq = max(w.LastReadSeq, post.Seq)
		if w.Role == "worker" && post.Kind == "done" {
			w.Done = true
		}
	}
	if from == Coordinator && IsSwarmDone(body) && st.Done == nil {
		st.Done = &Done{Seq: post.Seq, At: post.Time, Summary: Slice16(DoneSummary(body), 2000)}
	}
	// A post that names a finished member gives it new work.
	for _, n := range post.To {
		if x := st.Members.Get(n); x != nil && x.Done && from != MonitorName {
			x.Done = false
		}
	}
	// New work on a finished swarm opens it again: the person's post, or
	// the coordinator handing some out.
	if st.Done != nil && post.Seq > st.Done.Seq && len(post.To) > 0 && (from == You || (from == Coordinator && !IsSwarmDone(body))) {
		st.Done = nil
	}
	if from != MonitorName {
		st.Monitor = &Monitor{Alerts: 0, LastAlertAt: st.Monitor.LastAlertAt}
	}
	s.save(st)
	s.kick(300)
	for _, c := range s.waiters {
		select {
		case c <- struct{}{}:
		default:
		}
	}
	return post
}

// ── Who is calling ─────────────────────────────────────────────

// memberOf: the swarm and member a pane belongs to (its latest swarm, if
// it was in more than one).
func (s *Service) memberOf(pane string) (*State, *Member) {
	var bs *State
	var bm *Member
	for _, id := range s.order {
		st := s.swarms[id]
		for _, m := range st.Members.Values() {
			if m.PaneID == pane && !m.Killed && (bs == nil || st.CreatedAt > bs.CreatedAt) {
				bs, bm = st, m
			}
		}
	}
	return bs, bm
}

func (s *Service) caller(pane any) (*State, *Member, error) {
	p, ok := pane.(string)
	if !ok || jsonx.TrimJS(p) == "" {
		return nil, nil, fail(400, "no_pane", "run `alma swarm` inside a herdr chat (neither HERDR_PANE_ID nor HC_TERMINAL_ID is set)")
	}
	st, m := s.memberOf(jsonx.TrimJS(p))
	if st == nil {
		return nil, nil, fail(404, "not_in_swarm", "this chat is in no swarm; start one with `alma swarm add <name> --brief \"…\"`")
	}
	return st, m, nil
}

// forYou: the person, from the panel, by swarm id or any member's pane.
func (s *Service) forYou(b *jsonx.Object) (*State, error) {
	if id, _ := b.Val("id").(string); id != "" {
		st := s.swarms[id]
		if st == nil {
			return nil, fail(404, "not_found", "no swarm "+id)
		}
		return st, nil
	}
	if pane, ok := b.Val("pane").(string); ok && pane != "" {
		if st, _ := s.memberOf(pane); st != nil {
			return st, nil
		}
	}
	return nil, fail(404, "not_found", "no swarm for that chat")
}

func (s *Service) actor(b *jsonx.Object) (*State, string, error) {
	if b.Val("as") == You {
		st, err := s.forYou(b)
		return st, You, err
	}
	st, m, err := s.caller(b.Val("pane"))
	if err != nil {
		return nil, "", err
	}
	return st, m.Name, nil
}

// git runs git in dir: its output, or a SwarmError with what it said.
func (s *Service) git(dir string, args ...string) (string, error) {
	if s.o.Git != nil {
		return s.o.Git(dir, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		return "", fail(400, "git", strings.TrimSpace(err.Error()))
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(120 * time.Second):
		_ = cmd.Process.Kill()
		err = <-done
	}
	if err != nil {
		msg := errOut.String()
		if msg == "" {
			msg = err.Error()
		}
		return "", fail(400, "git", strings.TrimSpace(msg))
	}
	return strings.TrimSpace(out.String()), nil
}

// workingCopy is a worker's own copy of the repository: a git worktree
// (share) or a local clone (branch), under the swarm's folder. Called
// without the lock. branch is the name to use in the worker's prompt.
func (s *Service) workingCopy(id, name, cwd, kind string) (dir, branch string, err error) {
	root, err := s.git(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", fail(400, "not_a_repo", cwd+" is not in a git repository, so it has no working copy to share; leave --workspace off")
	}
	rel, err := filepath.Rel(root, cwd)
	if err != nil || rel == "." {
		rel = ""
	}
	dest := filepath.Join(s.dirOf(id), "work", name)
	short := "swarm/" + name
	generated := short + "-" + id[3:min(9, len(id))]
	promptName := func(actual string) string {
		if actual == "" || actual == generated {
			return short
		}
		return actual
	}
	if _, err := os.Stat(dest); err == nil {
		branch, _ = s.git(dest, "symbolic-ref", "--short", "HEAD")
		return filepath.Join(dest, rel), promptName(branch), nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", "", err
	}
	branch = generated
	if s.o.Branch != nil {
		branch = s.o.Branch(root, branch)
	}
	if kind == "share" {
		if _, err := s.git(root, "worktree", "add", "-b", branch, dest, "HEAD"); err != nil {
			return "", "", err
		}
	} else {
		if _, err := s.git(filepath.Dir(dest), "clone", "--local", "--no-hardlinks", root, dest); err != nil {
			return "", "", err
		}
		if _, err := s.git(dest, "checkout", "-b", branch); err != nil {
			return "", "", err
		}
	}
	return filepath.Join(dest, rel), promptName(branch), nil
}

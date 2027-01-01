package board

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// fakeHerdr is board.test.ts' fakeHerdr: panes, the starts it was asked
// for, and the hub's status messages.
type fakeHerdr struct {
	mu        sync.Mutex
	panes     []*Pane
	listeners map[int]func(HubEvent)
	nextL     int
	started   []*jsonx.Object
	n         int
	fail      string
	replies   map[string]string
	archived  []string
	offline   bool
	spaces    []Workspace
}

func newFake() *fakeHerdr {
	return &fakeHerdr{listeners: map[int]func(HubEvent){}, replies: map[string]string{}}
}

func (f *fakeHerdr) Online() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.offline
}

func (f *fakeHerdr) EnsureOnline() {}

func (f *fakeHerdr) Panes() map[string]*Pane {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := map[string]*Pane{}
	for _, p := range f.panes {
		cp := *p
		m[p.PaneID] = &cp
	}
	return m
}

func (f *fakeHerdr) Join(on func(HubEvent)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextL
	f.nextL++
	f.listeners[id] = on
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.listeners, id)
	}
}

func (f *fakeHerdr) Start(body *jsonx.Object, followTask string) (Started, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := jsonx.DeepClone(body).(*jsonx.Object)
	b.Set("followTask", followTask)
	f.started = append(f.started, b)
	if f.fail != "" {
		return Started{}, errors.New(f.fail)
	}
	if pane, _ := body.Val("pane").(string); pane != "" {
		for _, p := range f.panes {
			if p.PaneID == pane {
				p.AgentStatus = "working"
			}
		}
		return Started{PaneID: pane, WorkspaceID: "w1", Workspace: "alma", Agent: "claude"}, nil
	}
	f.n++
	id := "w1:p" + itoa(f.n)
	f.panes = append(f.panes, &Pane{PaneID: id, Agent: "claude", AgentStatus: "working"})
	agent, _ := body.Val("agent").(string)
	if agent == "" {
		agent = "claude"
	}
	return Started{PaneID: id, WorkspaceID: "w1", Workspace: "alma", Agent: agent}, nil
}

func (f *fakeHerdr) LastReply(pane string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.replies[pane], nil
}

func (f *fakeHerdr) MainThread() string { return "main-thread" }

func (f *fakeHerdr) Workspaces() []Workspace {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.spaces)
}

func (f *fakeHerdr) Archive(pane string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, pane)
	f.drop(pane)
	return nil
}

func (f *fakeHerdr) drop(pane string) {
	f.panes = slices.DeleteFunc(f.panes, func(p *Pane) bool { return p.PaneID == pane })
}

func (f *fakeHerdr) remove(pane string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drop(pane)
}

func (f *fakeHerdr) status(pane, to string) {
	f.mu.Lock()
	var from string
	for _, p := range f.panes {
		if p.PaneID == pane {
			from, p.AgentStatus = p.AgentStatus, to
		}
	}
	ls := make([]func(HubEvent), 0, len(f.listeners))
	for _, l := range f.listeners {
		ls = append(ls, l)
	}
	f.mu.Unlock()
	for _, l := range ls {
		l(HubEvent{Status: true, PaneID: pane, From: from, To: to})
	}
}

func (f *fakeHerdr) starts() []*jsonx.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*jsonx.Object(nil), f.started...)
}

func (f *fakeHerdr) last() *jsonx.Object {
	s := f.starts()
	return s[len(s)-1]
}

// clock is the fake timers: now, and After's timers run by advance.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	at   time.Time
	f    func()
	done bool
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

func (c *clock) After(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := !t.done
		t.done = true
		return was
	}
}

// advance moves the clock by d, running the timers due, then waits for
// the work they set off.
func (c *clock) advance(svc *Service, d time.Duration) {
	svc.Wait()
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.done && !t.at.After(c.now) {
			t.done = true
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.f()
	}
	svc.Wait()
}

type rig struct {
	t       *testing.T
	herdr   *fakeHerdr
	clock   *clock
	svc     *Service
	mu      sync.Mutex
	changed []string
}

func newRig(t *testing.T, o Options) *rig {
	t.Helper()
	t.Setenv("ALMA_USER_DATA_DIR", t.TempDir())
	r := &rig{t: t, herdr: newFake(), clock: &clock{now: time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)}}
	o.Host = func() Host { return r.herdr }
	if o.Changed == nil {
		o.Changed = func(id string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.changed = append(r.changed, id)
		}
	}
	o.Now = r.clock.Now
	o.After = r.clock.After
	o.Tick = time.Hour
	r.svc = New(o)
	r.svc.Start()
	t.Cleanup(func() {
		r.svc.Stop()
		r.svc.Wait()
	})
	return r
}

func in(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		v := kv[i+1]
		if n, ok := v.(int); ok {
			v = float64(n) // as JSON parses it
		}
		if ss, ok := v.([]string); ok {
			a := make([]any, len(ss))
			for j, s := range ss {
				a[j] = s
			}
			v = a
		}
		o.Set(kv[i].(string), v)
	}
	return o
}

func (r *rig) board(kv ...any) string {
	r.t.Helper()
	b, err := r.svc.CreateBoard(in(append([]any{"name", "Alma", "workspace", "alma", "parallel", 0}, kv...)...))
	if err != nil {
		r.t.Fatal(err)
	}
	return str(b, "id")
}

func (r *rig) add(boardID string, kv ...any) (*jsonx.Object, string) {
	r.t.Helper()
	res, err := r.svc.AddCard(context.Background(), boardID, in(kv...), From{})
	if err != nil {
		r.t.Fatal(err)
	}
	r.svc.Wait()
	c, _ := jsonx.AsObject(res.Val("card"))
	e, _ := res.Val("error").(string)
	return c, e
}

func (r *rig) update(id string, kv ...any) (*jsonx.Object, string) {
	r.t.Helper()
	res, err := r.svc.UpdateCard(id, in(kv...), From{})
	if err != nil {
		r.t.Fatal(err)
	}
	r.svc.Wait()
	c, _ := jsonx.AsObject(res.Val("card"))
	e, _ := res.Val("error").(string)
	return c, e
}

func (r *rig) card(id string) *jsonx.Object {
	r.t.Helper()
	r.svc.Wait()
	c, err := r.svc.Card(id)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

func (r *rig) cards(boardID string) []*jsonx.Object {
	r.t.Helper()
	r.svc.Wait()
	g, err := r.svc.Get(boardID)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []*jsonx.Object
	for _, c := range g.Val("cards").([]any) {
		o, _ := jsonx.AsObject(c)
		out = append(out, o)
	}
	return out
}

func titlesIn(cards []*jsonx.Object, column string) []string {
	var out []string
	for _, c := range cards {
		if column == "" || str(c, "column") == column {
			out = append(out, str(c, "title"))
		}
	}
	return out
}

func (r *rig) status(pane, to string) {
	r.herdr.status(pane, to)
	r.svc.Wait()
}

func userPart(text string) string { return strings.SplitN(text, ContextMarker, 2)[0] }

func eq[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func eqList(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func wantErr(t *testing.T, err error, re string) {
	t.Helper()
	if err == nil || !regexp.MustCompile(re).MatchString(err.Error()) {
		t.Fatalf("error %v, want %s", err, re)
	}
}

func TestG162Boards(t *testing.T) {
	r := newRig(t, Options{})
	d, err := r.svc.CreateBoard(in("name", "Defaults"))
	if err != nil || numOf(d, "parallel") != DefaultParallel {
		t.Fatal(d, err)
	}
	id := r.board()
	if !regexp.MustCompile(`^b_[0-9a-z]{6}$`).MatchString(id) {
		t.Fatal(id)
	}
	g, err := r.svc.Get("alma")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jsonx.AsObject(g.Val("board"))
	eq(t, str(b, "id"), id)
	eq(t, string(jsonx.Marshal(b.Val("counts"))), `{"todo":0,"doing":0,"review":0,"done":0,"needsYou":0}`)
	_, err = r.svc.CreateBoard(in("name", "ALMA"))
	var be *Error
	if !errors.As(err, &be) || be.Code != "exists" {
		t.Fatal(err)
	}
	_, err = r.svc.Get("nope")
	wantErr(t, err, "no board")
	_, err = r.svc.CreateBoard(in("name", "  "))
	wantErr(t, err, "needs a name")
	_, err = r.svc.UpdateBoard(id, in("parallel", -1))
	wantErr(t, err, "parallel")
	_, err = r.svc.UpdateBoard(id, in("agent", "gemini"))
	wantErr(t, err, "claude, codex, pi")

	// A card id given as a board points at the card command (Discord: pseudoyu).
	c, _ := r.add(id, "title", "A")
	_, err = r.svc.Get(str(c, "id"))
	wantErr(t, err, regexp.QuoteMeta(str(c, "id")+" is a card, not a board; run `alma board card "+str(c, "id")+"`"))
}

func TestG162CardOrder(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	a, _ := r.add(b, "title", "A")
	c, _ := r.add(b, "title", "C")
	r.add(b, "title", "B")
	eqList(t, titlesIn(r.cards(b), ""), "A", "C", "B")
	r.update(str(c, "id"), "index", 2)
	cards := r.cards(b)
	eqList(t, titlesIn(cards, ""), "A", "B", "C")
	for i, x := range cards {
		eq(t, int(numOf(x, "order")), i)
	}
	r.update(str(a, "id"), "column", "done", "index", 0)
	cards = r.cards(b)
	eqList(t, titlesIn(cards, "todo"), "B", "C")
	eqList(t, titlesIn(cards, "done"), "A")
	if str(cards[2], "finishedAt") == "" {
		t.Fatal("no finishedAt")
	}
	eq(t, len(r.herdr.starts()), 0)
}

func TestG162StartCard(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board("agent", "codex")
	card, _ := r.add(b, "title", "Fix login", "body", "Make it 30s.")
	moved, errMsg := r.update(str(card, "id"), "column", "doing")
	eq(t, errMsg, "")
	s := r.herdr.starts()[0]
	eq(t, str(s, "workspace"), "alma")
	eq(t, str(s, "agent"), "codex")
	eq(t, str(s, "title"), "Fix login")
	if s.Val("new_workspace") != true {
		t.Fatalf("expected board start without pane to set new_workspace=true, got %s", string(jsonx.Marshal(s)))
	}
	eq(t, userPart(str(s, "text")), "Fix login\n\nMake it 30s.")
	if !strings.Contains(str(s, "text"), "card "+str(card, "id")+` "Fix login" on the board "Alma" (`+b+"); when this chat started, the card stood in In progress") {
		t.Fatal(str(s, "text"))
	}
	if strings.Contains(str(s, "followTask"), "[Board context]") || s.Has("thread_id") {
		t.Fatal(s)
	}
	eq(t, str(moved, "column"), "doing")
	chat, _ := jsonx.AsObject(moved.Val("chat"))
	eq(t, str(chat, "paneId"), "w1:p1")
	eq(t, str(chat, "status"), "working")
	if str(moved, "startedAt") == "" || !slices.Contains(r.changed, b) {
		t.Fatal(moved, r.changed)
	}
}

func TestG162Models(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board("agent", "claude", "model", "opus")
	plain, _ := r.add(b, "title", "A")
	own, _ := r.add(b, "title", "B", "model", "sonnet")
	other, _ := r.add(b, "title", "C", "agent", "codex")
	for _, c := range []*jsonx.Object{plain, own, other} {
		if _, err := r.svc.RunCard(str(c, "id"), in(), From{}); err != nil {
			t.Fatal(err)
		}
	}
	s := r.herdr.starts()
	eq(t, string(jsonx.Marshal(s[0].Val("args"))), `["--model","opus"]`)
	eq(t, string(jsonx.Marshal(s[1].Val("args"))), `["--model","sonnet"]`)
	if s[2].Has("args") || strings.Contains(str(s[2], "text"), "model") || !strings.Contains(str(s[0], "text"), "agent claude, model opus") {
		t.Fatal(s[2])
	}
	c, _ := r.update(str(own, "id"), "model", "")
	if c.Has("model") {
		t.Fatal(c)
	}
	_, err := r.svc.UpdateBoard(b, in("model", "opus --dangerously"))
	wantErr(t, err, "model")

	// --pane: a free chat keeps the model it runs.
	card, _ := r.add(b, "title", "P")
	r.herdr.mu.Lock()
	r.herdr.panes = append(r.herdr.panes, &Pane{PaneID: "w1:p9", Agent: "claude", AgentStatus: "idle"})
	r.herdr.mu.Unlock()
	if _, err := r.svc.RunCard(str(card, "id"), in("pane", "w1:p9"), From{}); err != nil {
		t.Fatal(err)
	}
	last := r.herdr.last()
	if last.Has("args") || strings.Contains(str(last, "text"), "model opus") || str(last, "pane") != "w1:p9" || last.Has("workspace") || last.Has("new_workspace") {
		t.Fatal(last)
	}
}

func TestG162ReasoningEffort(t *testing.T) {
	file := filepath.Join(t.TempDir(), "boards.json")
	r := newRig(t, Options{File: file})
	b := r.board("agent", "codex", "model", "gpt-5.4")

	plain, _ := r.add(b, "title", "Plain", "reasoningEffort", "   ")
	if plain.Has("reasoningEffort") {
		t.Fatalf("expected omitted reasoningEffort, got %v", plain.Val("reasoningEffort"))
	}
	card, _ := r.add(b, "title", "Deep", "reasoningEffort", "  High ")
	cid := str(card, "id")
	eq(t, str(card, "reasoningEffort"), "high")

	// Returned by Get, CardWithBoard, and persisted across boards.json reload.
	gotCards := r.cards(b)
	eq(t, str(gotCards[1], "reasoningEffort"), "high")
	cwb, err := r.svc.CardWithBoard(cid)
	if err != nil {
		t.Fatal(err)
	}
	cwbCard, _ := jsonx.AsObject(cwb.Val("card"))
	eq(t, str(cwbCard, "reasoningEffort"), "high")

	reloaded := New(Options{File: file, Host: func() Host { return r.herdr }})
	rc, err := reloaded.Card(cid)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, str(rc, "reasoningEffort"), "high")

	// Forwarded on RunCard alongside agent & model args, and present in ByPane.
	if _, err := r.svc.RunCard(cid, in(), From{}); err != nil {
		t.Fatal(err)
	}
	last := r.herdr.last()
	eq(t, str(last, "agent"), "codex")
	eq(t, string(jsonx.Marshal(last.Val("args"))), `["--model","gpt-5.4"]`)
	eq(t, str(last, "reasoningEffort"), "high")

	bp := r.svc.ByPane("w1:p1")
	bpCard, _ := jsonx.AsObject(bp.Val("card"))
	eq(t, str(bpCard, "reasoningEffort"), "high")

	// Plain card omits reasoningEffort when started.
	if _, err := r.svc.RunCard(str(plain, "id"), in(), From{}); err != nil {
		t.Fatal(err)
	}
	if r.herdr.last().Has("reasoningEffort") {
		t.Fatalf("expected no reasoningEffort on plain start, got %v", r.herdr.last().Val("reasoningEffort"))
	}

	// Continuing an existing chat (--pane) omits reasoningEffort.
	r.herdr.mu.Lock()
	r.herdr.panes = append(r.herdr.panes, &Pane{PaneID: "w1:p9", Agent: "codex", AgentStatus: "idle"})
	r.herdr.mu.Unlock()
	if _, err := r.svc.RunCard(cid, in("pane", "w1:p9"), From{}); err != nil {
		t.Fatal(err)
	}
	if r.herdr.last().Has("reasoningEffort") {
		t.Fatalf("expected no reasoningEffort when continuing --pane, got %v", r.herdr.last().Val("reasoningEffort"))
	}

	// Update, clear via "" and null, and validate bad inputs.
	u, _ := r.update(cid, "reasoningEffort", "xhigh")
	eq(t, str(u, "reasoningEffort"), "xhigh")
	u, _ = r.update(cid, "reasoningEffort", "")
	if u.Has("reasoningEffort") {
		t.Fatalf("expected cleared reasoningEffort on empty string, got %v", u.Val("reasoningEffort"))
	}
	u, _ = r.update(cid, "reasoningEffort", "max")
	eq(t, str(u, "reasoningEffort"), "max")
	u, _ = r.update(cid, "reasoningEffort", nil)
	if u.Has("reasoningEffort") {
		t.Fatalf("expected cleared reasoningEffort on null, got %v", u.Val("reasoningEffort"))
	}
	_, err = r.svc.UpdateCard(cid, in("reasoningEffort", "high --yolo"), From{})
	wantErr(t, err, "reasoningEffort")
	_, err = r.svc.UpdateCard(cid, in("reasoningEffort", 42), From{})
	wantErr(t, err, "reasoningEffort")
}

func TestG162FailedStart(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board("parallel", 1)
	r.herdr.fail = "herdr is not running"
	card, _ := r.add(b, "title", "X")
	got := r.card(str(card, "id"))
	eq(t, str(got, "column"), "todo")
	eq(t, str(got, "error"), "herdr is not running")
	tries := len(r.herdr.starts())
	r.svc.AutoRun(b)
	r.svc.Wait()
	eq(t, len(r.herdr.starts()), tries)
	r.herdr.mu.Lock()
	r.herdr.fail = ""
	r.herdr.mu.Unlock()
	r.update(str(card, "id"), "title", "X2")
	got = r.card(str(card, "id"))
	if got.Has("error") || str(got, "column") != "doing" {
		t.Fatal(got)
	}
	hist := got.Val("history").([]any)
	errEv, _ := jsonx.AsObject(hist[1])
	eq(t, str(errEv, "event"), "error")
	eq(t, str(errEv, "note"), "herdr is not running")

	// Nowhere to run.
	nb, _ := r.svc.CreateBoard(in("name", "Nowhere"))
	c, errMsg := r.add(str(nb, "id"), "title", "X", "column", "doing")
	if !strings.Contains(errMsg, "workspace or folder") || str(c, "column") != "todo" {
		t.Fatal(c, errMsg)
	}
	_, errMsg = r.add(str(nb, "id"), "title", "Y", "column", "doing", "cwd", "~/code/y")
	eq(t, errMsg, "")
	eq(t, str(r.herdr.last(), "cwd"), "~/code/y")
}

func TestG162Settle(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	card, _ := r.add(b, "title", "T", "column", "doing")
	id := str(card, "id")
	r.herdr.replies["w1:p1"] = "Done: raised it to 30s, tests pass."
	r.status("w1:p1", "done")
	r.clock.advance(r.svc, SettleTime-100*time.Millisecond)
	eq(t, str(r.card(id), "column"), "doing")
	r.clock.advance(r.svc, 200*time.Millisecond)
	got := r.card(id)
	eq(t, str(got, "column"), "review")
	eq(t, str(got, "lastReply"), "Done: raised it to 30s, tests pass.")
	if str(got, "finishedAt") == "" {
		t.Fatal(got)
	}
	r.status("w1:p1", "working")
	eq(t, str(r.card(id), "column"), "doing")

	// A stop that does not hold leaves it in progress.
	r.status("w1:p1", "idle")
	r.clock.advance(r.svc, time.Second)
	r.status("w1:p1", "working")
	r.clock.advance(r.svc, 2*SettleTime)
	eq(t, str(r.card(id), "column"), "doing")

	// Waiting on a prompt: it needs the person.
	r.status("w1:p1", "blocked")
	r.clock.advance(r.svc, 2*SettleTime)
	got = r.card(id)
	if str(got, "column") != "doing" || got.Val("needsYou") != true {
		t.Fatal(got)
	}
	l, _ := jsonx.AsObject(r.svc.List()[0])
	counts, _ := jsonx.AsObject(l.Val("counts"))
	eq(t, numOf(counts, "needsYou"), 1)
}

func TestG162AutoRun(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	for _, x := range []string{"1", "2", "3", "4"} {
		r.add(b, "title", x)
	}
	if _, err := r.svc.UpdateBoard(b, in("parallel", 2)); err != nil {
		t.Fatal(err)
	}
	cards := r.cards(b)
	eqList(t, titlesIn(cards, "doing"), "1", "2")
	eq(t, len(r.herdr.starts()), 2)
	r.status("w1:p1", "done")
	r.clock.advance(r.svc, SettleTime+10*time.Millisecond)
	cards = r.cards(b)
	eqList(t, titlesIn(cards, "doing"), "2", "3")
	eqList(t, titlesIn(cards, "review"), "1")
	eqList(t, titlesIn(cards, "todo"), "4")

	// A new board runs DefaultParallel by itself.
	nb, _ := r.svc.CreateBoard(in("name", "Auto", "workspace", "alma"))
	for i := 0; i < DefaultParallel+2; i++ {
		r.add(str(nb, "id"), "title", "T"+itoa(i))
	}
	cards = r.cards(str(nb, "id"))
	eq(t, len(titlesIn(cards, "doing")), DefaultParallel)
	eqList(t, titlesIn(cards, "todo"), "T"+itoa(DefaultParallel), "T"+itoa(DefaultParallel+1))
}

// Discord: Nondirectional — a provider's peak hours are billed higher.
func TestG162PauseHours(t *testing.T) {
	r := newRig(t, Options{})
	r.clock.set(time.Date(2026, 12, 9, 15, 0, 0, 0, time.Local))
	b := r.board()
	for _, x := range []string{"1", "2", "3"} {
		r.add(b, "title", x)
	}
	v, err := r.svc.UpdateBoard(b, in("parallel", 2, "pause", "9:00-12:00，14:00 - 18:00"))
	if err != nil {
		t.Fatal(err)
	}
	eq(t, str(v, "pause"), "09:00-12:00, 14:00-18:00")
	r.svc.Wait()
	eq(t, len(r.herdr.starts()), 0)
	// A card moved by hand still starts.
	var third string
	for _, c := range r.cards(b) {
		if str(c, "title") == "3" {
			third = str(c, "id")
		}
	}
	r.update(third, "column", "doing")
	eq(t, len(r.herdr.starts()), 1)
	r.clock.set(time.Date(2026, 12, 9, 18, 0, 0, 0, time.Local))
	r.svc.Sweep()
	got := titlesIn(r.cards(b), "doing")
	sort.Strings(got)
	eqList(t, got, "1", "3")
	v, _ = r.svc.UpdateBoard(b, in("pause", ""))
	if v.Has("pause") {
		t.Fatal(v)
	}
	_, err = r.svc.UpdateBoard(b, in("pause", "afternoons"))
	wantErr(t, err, "pause")
}

func TestG162Sweep(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	card, _ := r.add(b, "title", "T", "column", "doing")
	id := str(card, "id")
	r.herdr.remove("w1:p1")
	chat, _ := jsonx.AsObject(r.card(id).Val("chat"))
	eq(t, str(chat, "status"), "gone")
	r.svc.Sweep()
	eq(t, str(r.card(id), "column"), "doing")
	r.svc.Sweep()
	eq(t, str(r.card(id), "column"), "review")

	// herdr down: unknown, not gone, and nothing moves.
	c2, _ := r.add(b, "title", "U", "column", "doing")
	r.herdr.mu.Lock()
	r.herdr.offline = true
	r.herdr.mu.Unlock()
	chat, _ = jsonx.AsObject(r.card(str(c2, "id")).Val("chat"))
	eq(t, str(chat, "status"), "unknown")
	r.svc.Sweep()
	r.svc.Sweep()
	eq(t, str(r.card(str(c2, "id")), "column"), "doing")
}

func TestG162Send(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	card, _ := r.add(b, "title", "T", "column", "doing")
	id := str(card, "id")
	r.status("w1:p1", "done")
	r.clock.advance(r.svc, SettleTime+10*time.Millisecond)
	eq(t, str(r.card(id), "column"), "review")
	if _, err := r.svc.SendCard(id, in("text", "Also handle empty input."), From{}); err != nil {
		t.Fatal(err)
	}
	last := r.herdr.last()
	eq(t, str(last, "pane"), "w1:p1")
	eq(t, userPart(str(last, "text")), "Also handle empty input.")
	if !strings.Contains(str(last, "text"), ContextMarker+" Card "+id+` "T" on the board "Alma" (`+b+") is back in In progress (doing), column 2 of 4") {
		t.Fatal(str(last, "text"))
	}
	eq(t, str(r.card(id), "column"), "doing")
	r.herdr.remove("w1:p1")
	if _, err := r.svc.SendCard(id, in("text", "And docs."), From{}); err != nil {
		t.Fatal(err)
	}
	chat, _ := jsonx.AsObject(r.card(id).Val("chat"))
	eq(t, str(chat, "paneId"), "w1:p2")
	last = r.herdr.last()
	eq(t, userPart(str(last, "text")), "T\n\nAnd docs.")
	if !strings.Contains(str(last, "text"), "alma board move "+id+" review") {
		t.Fatal(str(last, "text"))
	}
	_, err := r.svc.SendCard(id, in("text", "  "), From{})
	wantErr(t, err, "say what to send")
}

func TestG162NameCard(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	_, err := r.svc.AddCard(context.Background(), b, in("title", "  "), From{})
	wantErr(t, err, "title")
	first, _ := r.add(b, "body", "修一下登录页的按钮颜色\n深色模式下看不清")
	eq(t, str(first, "title"), "修一下登录页的按钮颜色")
	eq(t, str(first, "body"), "修一下登录页的按钮颜色\n深色模式下看不清")

	var asked []string
	named := newRig(t, Options{NameCard: func(_ context.Context, d string) (string, error) {
		asked = append(asked, d)
		return `"Fix login button contrast"`, nil
	}})
	nb := named.board("name", "N")
	c, _ := named.add(nb, "body", "the login button is unreadable in dark mode")
	eq(t, str(c, "title"), `"Fix login button contrast"`)
	eqList(t, asked, "the login button is unreadable in dark mode")
	c, _ = named.add(nb, "title", "Mine", "body", "x")
	eq(t, str(c, "title"), "Mine")
	eq(t, len(asked), 1)

	failing := newRig(t, Options{NameCard: func(context.Context, string) (string, error) { return "", errors.New("no model") }})
	fb := failing.board("name", "F")
	c, _ = failing.add(fb, "body", strings.Repeat("x", 100))
	eq(t, str(c, "title"), strings.Repeat("x", 59)+"…")
}

func TestG162ArchiveDone(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board("archiveDone", true)
	card, _ := r.add(b, "title", "T", "column", "doing")
	id := str(card, "id")
	r.status("w1:p1", "done")
	r.clock.advance(r.svc, SettleTime+10*time.Millisecond)
	r.update(id, "column", "done")
	eqList(t, r.herdr.archived, "w1:p1")
	hist := r.card(id).Val("history").([]any)
	ev, _ := jsonx.AsObject(hist[len(hist)-1])
	eq(t, str(ev, "event"), "archived")
	eq(t, str(ev, "paneId"), "w1:p1")
	r.update(id, "index", 0)
	eqList(t, r.herdr.archived, "w1:p1")
	plain := r.board("name", "Other")
	c2, _ := r.add(plain, "title", "U", "column", "doing")
	r.update(str(c2, "id"), "column", "done")
	eqList(t, r.herdr.archived, "w1:p1")
	_, err := r.svc.UpdateBoard(b, in("archiveDone", "yes"))
	wantErr(t, err, "archiveDone")
	v, _ := r.svc.UpdateBoard(b, in("archiveDone", false))
	eq(t, v.Val("archiveDone"), any(false))
}

// TestBoardWorktrees: a board can start each card in a git worktree of its
// own (X: @ipsikent); a card given to an open chat stays in that chat.
func TestBoardWorktrees(t *testing.T) {
	r := newRig(t, Options{})
	const line = "a git worktree and branch of its own"
	b := r.board("worktrees", true)
	r.add(b, "title", "T", "column", "doing")
	s := r.herdr.starts()[0]
	eq(t, s.Val("worktree"), any(true))
	if !strings.Contains(str(s, "text"), line) {
		t.Fatal(str(s, "text"))
	}
	plain := r.board("name", "Other")
	r.add(plain, "title", "U", "column", "doing")
	s = r.herdr.starts()[1]
	if s.Has("worktree") || strings.Contains(str(s, "text"), line) {
		t.Fatal(string(jsonx.Marshal(s)))
	}
	_, err := r.svc.UpdateBoard(b, in("worktrees", "yes"))
	wantErr(t, err, "worktrees")
	v, _ := r.svc.UpdateBoard(b, in("worktrees", false))
	eq(t, v.Val("worktrees"), any(false))
	r.add(b, "title", "V", "column", "doing")
	if s = r.herdr.starts()[2]; s.Has("worktree") {
		t.Fatal(string(jsonx.Marshal(s)))
	}
}

func TestG162Follow(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board("follow", true)
	c1, _ := r.add(b, "title", "T", "column", "doing")
	s := r.herdr.starts()[0]
	eq(t, str(s, "thread_id"), "main-thread")
	if !strings.Contains(str(s, "followTask"), "alma board move "+str(c1, "id")+" done") {
		t.Fatal(str(s, "followTask"))
	}
	if _, err := r.svc.AddCard(context.Background(), b, in("title", "U", "column", "doing"), From{ThreadID: "run-thread"}); err != nil {
		t.Fatal(err)
	}
	eq(t, str(r.herdr.starts()[1], "thread_id"), "run-thread")
}

func TestG162AnnounceTitles(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	r.add(b, "title", "T", "column", "doing")
	r.svc.AnnounceChatChanges()
	r.mu.Lock()
	r.changed = nil
	r.mu.Unlock()
	r.svc.AnnounceChatChanges()
	eq(t, len(r.changed), 0)
	r.herdr.mu.Lock()
	r.herdr.panes[0].TurnTitle = "Raising the timeout"
	r.herdr.mu.Unlock()
	r.svc.AnnounceChatChanges()
	eqList(t, r.changed, b)
}

func TestG162KeptInFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "boards.json")
	r := newRig(t, Options{File: file})
	b := r.board("name", "Kept", "cwd", "/tmp/x")
	card, _ := r.add(b, "title", "Card", "body", "Body")
	again := New(Options{File: file})
	g, err := again.Get("Kept")
	if err != nil {
		t.Fatal(err)
	}
	cs := g.Val("cards").([]any)
	c, _ := jsonx.AsObject(cs[0])
	if len(cs) != 1 || str(c, "title") != "Card" || str(c, "body") != "Body" || str(c, "column") != "todo" {
		t.Fatal(g)
	}
	raw, _ := os.ReadFile(file)
	if !bytes.HasPrefix(raw, []byte("{\n \"boards\": [\n  {\n   \"id\": \""+b+"\",")) {
		t.Fatal(string(raw))
	}
	// Deleting a board deletes its cards.
	if err := r.svc.DeleteBoard(b); err != nil {
		t.Fatal(err)
	}
	eq(t, len(r.svc.List()), 0)
	_, err = r.svc.Card(str(card, "id"))
	wantErr(t, err, "no card")
}

func TestG162HistoryAndByPane(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board("name", "B")
	card, _ := r.add(b, "title", "T")
	id := str(card, "id")
	r.update(id, "column", "doing")
	r.status("w1:p1", "done")
	r.clock.advance(r.svc, SettleTime+10*time.Millisecond)
	if _, err := r.svc.SendCard(id, in("text", "More, please."), From{}); err != nil {
		t.Fatal(err)
	}
	got, err := r.svc.CardWithBoard(id)
	if err != nil {
		t.Fatal(err)
	}
	gb, _ := jsonx.AsObject(got.Val("board"))
	eq(t, str(gb, "name"), "B")
	gc, _ := jsonx.AsObject(got.Val("card"))
	var evs []string
	for _, h := range gc.Val("history").([]any) {
		e, _ := jsonx.AsObject(h)
		s := str(e, "event")
		if str(e, "to") != "" {
			s += ":" + str(e, "to")
		}
		evs = append(evs, s)
	}
	eqList(t, evs, "created:todo", "moved:doing", "started", "moved:review", "sent", "moved:doing")
	if r.cards(b)[0].Has("history") {
		t.Fatal("history in the board's list")
	}
	bp := r.svc.ByPane("w1:p1")
	bc, _ := jsonx.AsObject(bp.Val("card"))
	eq(t, str(bc, "id"), id)
	eq(t, string(jsonx.Marshal(r.svc.ByPane("w9:p9"))), `{"card":null,"board":null}`)
}

func TestG162Prompt(t *testing.T) {
	r := newRig(t, Options{})
	nb, _ := r.svc.CreateBoard(in("name", "Naive AI", "workspace", "naive-ai", "cwd", "/code/naive", "agent", "claude", "parallel", 0))
	b := str(nb, "id")
	waiting, _ := r.add(b, "title", "Write the docs")
	busy, _ := r.add(b, "title", "Port the API", "column", "doing")
	review, _ := r.add(b, "title", "Fix the login")
	r.update(str(review, "id"), "column", "review")
	done, _ := r.add(b, "title", "Old thing")
	r.update(str(done, "id"), "column", "done")
	card, _ := r.add(b, "title", "测试一下这个卡片", "body", "看看能不能跑起来")
	id := str(card, "id")
	if _, err := r.svc.RunCard(id, in(), From{}); err != nil {
		t.Fatal(err)
	}
	text := str(r.herdr.last(), "text")
	task, ctx, _ := strings.Cut(text, ContextMarker)
	eq(t, task, "测试一下这个卡片\n\n看看能不能跑起来")
	for _, want := range []string{
		"card " + id + ` "测试一下这个卡片"`,
		`the board "Naive AI" (` + b + ")",
		"stood in In progress (doing), column 2 of 4 (To do → In progress → Review → Done)",
		"when asked where it is now, run `alma board card` first",
		"workspace naive-ai, folder /code/naive, agent claude",
		"To do: " + str(waiting, "id") + ` "Write the docs"`,
		"In progress: " + str(busy, "id") + ` "Port the API"`,
		"Review: " + str(review, "id") + ` "Fix the login"`,
		"alma board card " + id,
		"alma board show " + b,
		"alma board move " + id + " review",
		"alma board add " + b + ` "<title>"`,
	} {
		if !strings.Contains(ctx, want) {
			t.Fatalf("missing %q in %s", want, ctx)
		}
	}
	if strings.Contains(ctx, str(done, "id")) || strings.Count(ctx, id) != 3 {
		t.Fatal(ctx)
	}
}

var pngHead, _ = hex.DecodeString("89504e470d0a1a0a0000000d49484452")

func stage(t *testing.T, s *Service, name string, data []byte, mime string) *jsonx.Object {
	t.Helper()
	a, err := s.StageAttachment(name, data, mime)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func attachments(c *jsonx.Object) []*jsonx.Object {
	var out []*jsonx.Object
	for _, a := range c.Val("attachments").([]any) {
		o, _ := jsonx.AsObject(a)
		out = append(out, o)
	}
	return out
}

func names(c *jsonx.Object) []string {
	var out []string
	for _, a := range attachments(c) {
		out = append(out, str(a, "name"))
	}
	return out
}

func TestG162Attachments(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "boards.json")
	r := newRig(t, Options{File: file})
	s := r.svc
	b := r.board("name", "B", "cwd", "/tmp/x")
	shot := stage(t, s, "", pngHead, "image/png")
	if str(shot, "name") != "image.png" || str(shot, "kind") != "image" || numOf(shot, "bytes") != 16 || str(shot, "mime") != "image/png" {
		t.Fatal(shot)
	}
	pdf := stage(t, s, "/Users/me/Desktop/spec.pdf", []byte("%PDF-1.4 …"), "")
	if str(pdf, "name") != "spec.pdf" || str(pdf, "kind") != "file" || str(pdf, "mime") != "application/pdf" {
		t.Fatal(pdf)
	}
	card, _ := r.add(b, "title", "With files", "attach", []string{str(shot, "id"), str(pdf, "id")})
	eqList(t, names(card), "image.png", "spec.pdf")
	folder := filepath.Join(dir, "boards", b, "attachments", str(card, "id"))
	as := attachments(card)
	eq(t, str(as[0], "path"), filepath.Join(folder, "image.png"))
	eq(t, str(as[1], "path"), filepath.Join(folder, "spec.pdf"))
	if got, _ := os.ReadFile(str(as[0], "path")); !bytes.Equal(got, pngHead) {
		t.Fatal(got)
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, "boards", ".staging")); len(ents) != 0 {
		t.Fatal(ents)
	}
	_, err := s.AddCard(context.Background(), b, in("title", "Again", "attach", []string{str(shot, "id")}), From{})
	wantErr(t, err, "no uploaded file")
	eq(t, len(r.cards(b)), 1)

	// The chat is told each file by absolute path.
	a1, a2, a3 := stage(t, s, "one.png", pngHead, ""), stage(t, s, "two.png", pngHead, ""), stage(t, s, "doc.pdf", []byte("%PDF"), "")
	look, _ := r.add(b, "title", "Look", "body", "See the shots", "attach", []string{str(a1, "id"), str(a2, "id"), str(a3, "id")}, "column", "doing")
	task := userPart(str(r.herdr.last(), "text"))
	for _, a := range attachments(look) {
		if !strings.Contains(task, "`"+str(a, "path")+"`") {
			t.Fatal(task)
		}
	}
	if !strings.HasPrefix(task, "Look\n\nSee the shots\n\nAttached files (3)") || !strings.Contains(task, "(image, 16 B)") {
		t.Fatal(task)
	}
}

func TestG162AttachmentEdits(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "boards.json")
	r := newRig(t, Options{File: file})
	s := r.svc
	b := r.board("name", "B", "cwd", "/tmp/x")
	card, _ := r.add(b, "title", "T", "attach", []string{str(stage(t, s, "a.png", pngHead, ""), "id")})
	id := str(card, "id")
	more, _ := r.update(id, "attach", []string{str(stage(t, s, "a.png", pngHead, ""), "id"), str(stage(t, s, "notes.txt", []byte("hi"), ""), "id")})
	eqList(t, names(more), "a.png", "a-2.png", "notes.txt")
	first := attachments(more)[0]
	less, _ := r.update(id, "detach", []string{str(first, "id")})
	eqList(t, names(less), "a-2.png", "notes.txt")
	if _, err := os.Stat(str(first, "path")); err == nil {
		t.Fatal("not removed")
	}
	var evs []string
	for _, h := range r.card(id).Val("history").([]any) {
		e, _ := jsonx.AsObject(h)
		evs = append(evs, str(e, "event"))
	}
	eqList(t, evs, "created", "attached", "attached", "detached")
	_, err := s.UpdateCard(id, in("detach", []string{str(attachments(less)[0], "id")}, "attach", []string{"a_nope00"}), From{})
	wantErr(t, err, "no uploaded file")
	eq(t, len(attachments(r.card(id))), 2)
	again := New(Options{File: file})
	c, _ := again.Card(id)
	eqList(t, names(c), "a-2.png", "notes.txt")
	a, _, err := again.Attachment(id, str(attachments(less)[1], "id"))
	if err != nil || a.Path != str(attachments(less)[1], "path") {
		t.Fatal(a, err)
	}

	// Deleting a card or its board deletes its files.
	plain, _ := r.add(b, "title", "Plain")
	eq(t, string(jsonx.Marshal(plain.Val("attachments"))), "[]")
	p := str(attachments(less)[0], "path")
	if err := s.DeleteCard(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(p)); err == nil {
		t.Fatal("card folder kept")
	}
	c2, _ := r.add(b, "title", "T2", "attach", []string{str(stage(t, s, "b.png", pngHead, ""), "id")})
	if err := s.DeleteBoard(b); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(str(attachments(c2)[0], "path")); err == nil {
		t.Fatal("file kept")
	}
	if _, err := os.Stat(filepath.Join(dir, "boards", b)); err == nil {
		t.Fatal("board folder kept")
	}

	// Names stay one plain file name.
	eq(t, str(stage(t, s, "../../etc/passwd", []byte("x"), ""), "name"), "passwd")
	eq(t, str(stage(t, s, `C:\Users\me\shot`, pngHead, ""), "name"), "shot.png")
	eq(t, str(stage(t, s, "bad\x00name.txt", []byte("x"), ""), "name"), "badname.txt")
	_, err = s.StageAttachment("empty.txt", nil, "")
	wantErr(t, err, "empty")
	for name, want := range map[string]string{"a.txt": ".txt", ".env": "", "..": "", "...": ".", "..x": ".x", "a.": ".", "x": ""} {
		eq(t, extname(name), want)
	}
}

func TestG162Routes(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, Options{File: filepath.Join(dir, "boards.json")})
	reg := router.New("")
	r.svc.Register(reg, "")
	do := func(method, target, ct string, body []byte) (int, string, *httptest.ResponseRecorder) {
		t.Helper()
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatal("no route", method, target)
		}
		rec := httptest.NewRecorder()
		if err := rt.Handler(rec, req, body, false); err != nil {
			t.Fatal(err)
		}
		r.svc.Wait()
		return rec.Code, strings.TrimSpace(rec.Body.String()), rec
	}
	js := "application/json"
	code, body, _ := do("POST", "/api/boards", js, []byte(`{"name":"Web","cwd":"/tmp/x","parallel":0}`))
	if code != 200 || !strings.HasPrefix(body, `{"board":{"id":"b_`) {
		t.Fatal(code, body)
	}
	v, _ := jsonx.Parse([]byte(body))
	bo, _ := jsonx.AsObject(v)
	bv, _ := jsonx.AsObject(bo.Val("board"))
	b := str(bv, "id")
	if code, body, _ := do("POST", "/api/boards", js, []byte(`{"name":`)); code != 400 || !strings.Contains(body, `"bad_json"`) {
		t.Fatal(code, body)
	}
	if code, body, _ := do("GET", "/api/boards/nope", "", nil); code != 404 || body != "{\"error\":{\"code\":\"not_found\",\"message\":\"no board \\\"nope\\\"; run `alma board`\"}}" {
		t.Fatal(code, body)
	}
	if code, body, _ := do("GET", "/api/boards", "", nil); code != 200 || !strings.HasPrefix(body, `{"boards":[{"id":"`+b) {
		t.Fatal(code, body)
	}
	// An image, uploaded raw, then claimed by a card.
	img := image.NewRGBA(image.Rect(0, 0, 600, 300))
	for x := 0; x < 600; x++ {
		for y := 0; y < 300; y++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 80, 255})
		}
	}
	var pb bytes.Buffer
	if err := png.Encode(&pb, img); err != nil {
		t.Fatal(err)
	}
	code, body, _ = do("POST", UploadPath+"?name=shot", "image/png", pb.Bytes())
	if code != 200 || !strings.Contains(body, `"name":"shot.png","kind":"image"`) {
		t.Fatal(code, body)
	}
	v, _ = jsonx.Parse([]byte(body))
	up, _ := jsonx.AsObject(v)
	att, _ := jsonx.AsObject(up.Val("attachment"))
	if code, body, _ := do("POST", UploadPath, "", nil); code != 400 || !strings.Contains(body, "the file is empty") {
		t.Fatal(code, body)
	}
	code, body, _ = do("POST", "/api/boards/"+b+"/cards", js, []byte(`{"title":"Pic","attach":["`+str(att, "id")+`"]}`))
	if code != 200 {
		t.Fatal(code, body)
	}
	v, _ = jsonx.Parse([]byte(body))
	co, _ := jsonx.AsObject(v)
	cv, _ := jsonx.AsObject(co.Val("card"))
	cid := str(cv, "id")
	base := "/api/boards/cards/" + cid + "/attachments/" + str(att, "id")
	code, _, rec := do("GET", base, "", nil)
	if code != 200 || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Content-Disposition") != "inline; filename*=UTF-8''shot.png" || !bytes.Equal(rec.Body.Bytes(), pb.Bytes()) {
		t.Fatal(code, rec.Header())
	}
	code, _, rec = do("GET", base+"?thumb=300", "", nil)
	if code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Header().Get("Cache-Control") != "private, max-age=86400" {
		t.Fatal(code, rec.Header())
	}
	th, _, err := image.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || th.Bounds().Dx() != 512 || th.Bounds().Dy() != 256 {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "boards", ".thumbs", b, cid, str(att, "id")+"-512.jpg")); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := do("GET", "/api/boards/cards/"+cid+"/attachments/a_none", "", nil); code != 404 || !strings.Contains(body, "has no file a_none") {
		t.Fatal(code, body)
	}
	// Card routes come before /api/boards/:boardId.
	if code, body, _ := do("GET", "/api/boards/cards/"+cid, "", nil); code != 200 || !strings.HasPrefix(body, `{"card":{"id":"`+cid) {
		t.Fatal(code, body)
	}
	if code, body, _ := do("PATCH", "/api/boards/cards/"+cid, js, []byte(`{"title":"Pic 2"}`)); code != 200 || !strings.Contains(body, `"title":"Pic 2"`) {
		t.Fatal(code, body)
	}
	if code, body, _ := do("GET", "/api/boards/by-pane/w9:p9", "", nil); code != 200 || body != `{"card":null,"board":null}` {
		t.Fatal(code, body)
	}
	// herdr refusing a send answers 200 with the error, as Node does.
	r.herdr.mu.Lock()
	r.herdr.panes = append(r.herdr.panes, &Pane{PaneID: "w1:p7", Agent: "claude", AgentStatus: "idle"})
	r.herdr.mu.Unlock()
	if code, body, _ := do("POST", "/api/boards/cards/"+cid+"/run", js, []byte(`{"pane":"w1:p7"}`)); code != 200 || strings.Contains(body, "error") {
		t.Fatal(code, body)
	}
	sendErr := &RPCError{Code: "pane_not_found", Message: "no pane"}
	r.svc.o.Host = func() Host { return rpcHost{r.herdr, sendErr} }
	if code, body, _ := do("POST", "/api/boards/cards/"+cid+"/send", js, []byte(`{"text":"more"}`)); code != 200 || body != `{"error":{"code":"pane_not_found","message":"no pane"}}` {
		t.Fatal(code, body)
	}
	sendErr.Code = "herdr_unavailable"
	if code, _, _ := do("POST", "/api/boards/cards/"+cid+"/send", js, []byte(`{"text":"more"}`)); code != 502 {
		t.Fatal(code)
	}
	if code, body, _ := do("DELETE", "/api/boards/cards/"+cid, "", nil); code != 200 || body != `{"ok":true}` {
		t.Fatal(code, body)
	}
	if code, body, _ := do("DELETE", "/api/boards/"+b, "", nil); code != 200 || body != `{"ok":true}` {
		t.Fatal(code, body)
	}
}

type rpcHost struct {
	*fakeHerdr
	err error
}

func (h rpcHost) Start(*jsonx.Object, string) (Started, error) { return Started{}, h.err }

// numOf is a view's number, an int or a float64.
func numOf(o *jsonx.Object, k string) float64 {
	switch n := o.Val(k).(type) {
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case float64:
		return n
	}
	return 0
}

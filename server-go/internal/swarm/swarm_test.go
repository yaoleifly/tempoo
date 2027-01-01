package swarm

// swarm_test.go is electron/swarm/swarm.test.ts, on a fake herdr.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

type fakePane struct {
	id, tab, ws, agent, status, cwd, blocked string
}

type fakeCall struct {
	method string
	params *jsonx.Object
}

type fakeHerdr struct {
	mu     sync.Mutex
	panes  []*fakePane
	starts []*jsonx.Object
	calls  []fakeCall
	next   int
	fail   string
}

func (f *fakeHerdr) Panes() map[string]*Pane {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]*Pane{}
	for _, p := range f.panes {
		x := &Pane{PaneID: p.id, TabID: p.tab, WorkspaceID: p.ws, AgentStatus: p.status, BlockedKind: p.blocked}
		if p.agent != "" {
			a := p.agent
			x.Agent = &a
		}
		c := p.cwd
		x.Cwd = &c
		out[p.id] = x
	}
	return out
}

func (f *fakeHerdr) Start(body *jsonx.Object) (Started, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, body.Clone())
	if f.fail != "" {
		return Started{}, errors.New(f.fail)
	}
	if pane := str(body.Val("pane")); pane != "" {
		for _, p := range f.panes {
			if p.id == pane {
				p.status = "working"
				return Started{PaneID: p.id, Agent: p.agent, WorkspaceID: p.ws}, nil
			}
		}
		return Started{}, errors.New("no pane " + pane)
	}
	agent := str(body.Val("agent"))
	if agent == "" {
		agent = "claude"
	}
	id := "w1:p" + itoa(f.next)
	f.next++
	f.panes = append(f.panes, &fakePane{id: id, tab: "w1:t" + itoa(f.next), ws: "w1", agent: agent, status: "working", cwd: "/repo"})
	return Started{PaneID: id, Agent: agent, WorkspaceID: "w1"}, nil
}

func (f *fakeHerdr) Call(method string, params *jsonx.Object) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeCall{method, params})
	keep := f.panes[:0]
	for _, p := range f.panes {
		if (method == "pane.close" && p.id == str(params.Val("pane_id"))) || (method == "tab.close" && p.tab == str(params.Val("tab_id"))) {
			continue
		}
		keep = append(keep, p)
	}
	f.panes = keep
	return nil
}

func (f *fakeHerdr) Join(func()) func() { return func() {} }

func (f *fakeHerdr) set(pane, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.panes {
		if p.id == pane {
			p.status = status
		}
	}
}

func (f *fakeHerdr) startsCopy() []*jsonx.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*jsonx.Object(nil), f.starts...)
}

func (f *fakeHerdr) resetStarts() {
	f.mu.Lock()
	f.starts = nil
	f.mu.Unlock()
}

func (f *fakeHerdr) paneIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.panes {
		out = append(out, p.id)
	}
	return out
}

func itoa(n int) string { return jsonx.ToString(float64(n)) }

type rig struct {
	t     *testing.T
	dir   string
	herdr *fakeHerdr
	now   float64
	nowMu sync.Mutex
	svc   *Service
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, dir: t.TempDir(), herdr: &fakeHerdr{next: 2}}
	r.herdr.panes = []*fakePane{{id: "w1:p1", tab: "w1:t1", ws: "w1", agent: "claude", status: "working", cwd: "/repo"}}
	ts, _ := time.Parse(time.RFC3339, "2026-11-25T10:00:00Z")
	r.now = float64(ts.UnixMilli())
	r.svc = r.make()
	t.Cleanup(func() { r.svc.Stop() })
	return r
}

func (r *rig) make() *Service {
	return New(Options{
		Dir:  r.dir,
		Host: func() Host { return r.herdr },
		Now: func() float64 {
			r.nowMu.Lock()
			defer r.nowMu.Unlock()
			return r.now
		},
		Git: func(string, ...string) (string, error) { return "", errors.New("no git in tests") },
	})
}

func (r *rig) advance(ms float64) {
	r.nowMu.Lock()
	r.now += ms
	r.nowMu.Unlock()
}

// flush lets the deliveries the last sweep started reach the fake.
func flush() { time.Sleep(60 * time.Millisecond) }

// settle moves the clock past the settle time and sweeps.
func (r *rig) settle() {
	r.svc.Sweep()
	flush()
	r.advance(5_000)
	r.svc.Sweep()
	flush()
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// plain is v as encoding/json reads its JSON.
func plain(t *testing.T, v any) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(jsonx.Marshal(v), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *rig) snap(kv ...any) map[string]any { return plain(r.t, r.svc.Snapshot(obj(kv...))) }

func member(snap map[string]any, name string) map[string]any {
	for _, m := range snap["members"].([]any) {
		if mm := m.(map[string]any); mm["name"] == name {
			return mm
		}
	}
	return nil
}

func (r *rig) add(kv ...any) *AddResult {
	r.t.Helper()
	res, err := r.svc.Add(obj(kv...))
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) post(kv ...any) *Post {
	r.t.Helper()
	res, err := r.svc.PostText(obj(kv...))
	if err != nil {
		r.t.Fatal(err)
	}
	return res.Post
}

func TestCoreParse(t *testing.T) {
	m := ParseMentions("@parser see #4, @all and @#ui; mail a@b.com")
	if !reflect.DeepEqual(m.Names, []string{"parser"}) || !reflect.DeepEqual(m.Channels, []string{"ui"}) || !m.All {
		t.Fatalf("%+v", m)
	}
	if refs := ParseRefs("check #4 and #6, not &#38;"); !reflect.DeepEqual(refs, []int{4, 6}) {
		t.Fatal(refs)
	}
	if !IsDonePost("@coordinator [done] tests pass") || IsDonePost("@coordinator still going [done] later") {
		t.Fatal("done posts")
	}
	if !strings.Contains(ValidName("coordinator"), "reserved") || !strings.Contains(ValidName("parser-2"), "numbered") || ValidName("parser") != "" {
		t.Fatal("names")
	}
}

func TestCoreRecipients(t *testing.T) {
	s := &State{}
	s.Members.Set(&Member{Name: "coordinator", Channels: []string{"main"}})
	s.Members.Set(&Member{Name: "w-1", Group: "w", Channels: []string{"main", "ui"}})
	s.Members.Set(&Member{Name: "w-2", Group: "w", Channels: []string{"main"}})
	s.Members.Set(&Member{Name: "gone", Channels: []string{"main", "ui"}, Killed: true})
	for _, c := range []struct {
		from, text string
		want       []string
	}{
		{"coordinator", "@w go", []string{"w-1", "w-2"}},
		{"w-2", "@#ui and @you", []string{"you", "w-1"}},
		{"w-1", "@all", []string{"coordinator", "w-2"}},
	} {
		if got := Recipients(s, c.from, ParseMentions(c.text)); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s %q: %v", c.from, c.text, got)
		}
	}
}

func TestCoreStallMax(t *testing.T) {
	m := Monitor{}
	var now float64
	alerts, pending := 0, 0
	for i := 0; i < 400; i++ {
		now += 30_000
		var alert bool
		m, alert = StallTick(StallInput{States: []NamedState{{"coordinator", "waiting"}, {"a", "waiting"}}, Pending: map[string]int{"coordinator": pending}, Now: now, Monitor: m})
		pending = 0
		if alert {
			pending = 1
			alerts++
		}
	}
	if alerts != StallMax || StallRepeatMS <= StallMS {
		t.Fatal(alerts)
	}
	m, _ = StallTick(StallInput{States: []NamedState{{"coordinator", "working"}}, Pending: map[string]int{}, Now: now, Monitor: m})
	if m.Alerts != 0 {
		t.Fatal(m.Alerts)
	}
}

func TestMemberArgs(t *testing.T) {
	for _, c := range []struct {
		agent, model string
		noDaemon     bool
		want         []string
	}{
		{"codex", "", true, []string{"--no-daemon"}},
		{"codex", "gpt-5.5", true, []string{"--no-daemon", "--model", "gpt-5.5"}},
		{"codex", "", false, nil},
		{"claude", "opus", true, []string{"--model", "opus"}},
	} {
		if got := MemberArgs(c.agent, c.model, c.noDaemon); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%+v: %v", c, got)
		}
	}
}

// CodeBuddy Code is a member like the others, and the helper it adds is one
// too, on its model (X: @0xKafki).
func TestAddCodeBuddyMember(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "seed", "brief", "b")
	last := func(title string) {
		t.Helper()
		all := r.herdr.startsCopy()
		s := all[len(all)-1]
		if s.Val("agent") != "codebuddy" || s.Val("title") != title || !reflect.DeepEqual(s.Val("args"), []any{"--model", "tencent:hy-1"}) {
			t.Fatal(jsonx.MarshalString(s))
		}
	}
	res := r.add("pane", "w1:p1", "name", "scout", "brief", "Look around.", "agent", "codebuddy", "model", "tencent:hy-1")
	last("scout")
	r.add("pane", res.Added[0].Pane, "name", "helper", "brief", "Help scout.")
	last("helper")
}

func TestAddCoordinatorAndBrief(t *testing.T) {
	r := newRig(t)
	res := r.add("pane", "w1:p1", "name", "parser", "brief", "You own src/parser.rs.", "title", "Parser rewrite")
	if !reflect.DeepEqual(res.Added, []Added{{"parser", "w1:p2"}}) {
		t.Fatalf("%+v", res)
	}
	s0 := r.herdr.startsCopy()[0]
	if s0.Val("workspace") != "w1" || s0.Val("agent") != "claude" || s0.Val("title") != "parser" || !strings.Contains(str(s0.Val("text")), "You own src/parser.rs.") {
		t.Fatal(jsonx.MarshalString(s0))
	}
	snap := r.snap("pane", "w1:p1")
	if snap["me"] != "coordinator" || snap["swarm"].(map[string]any)["title"] != "Parser rewrite" {
		t.Fatal(snap["me"], snap["swarm"])
	}
	posts := snap["posts"].([]any)
	if p := posts[0].(map[string]any); len(posts) != 1 || p["agent"] != "coordinator" || p["text"] != "@parser You own src/parser.rs." || p["kind"] != "brief" {
		t.Fatal(posts)
	}
	if member(snap, "coordinator")["role"] != "coordinator" || member(snap, "parser")["role"] != "worker" || len(snap["members"].([]any)) != 2 {
		t.Fatal(snap["members"])
	}
	// Kept on disk, read back by a new service.
	r.svc.Stop()
	r.svc = r.make()
	if r.snap("pane", "w1:p2")["me"] != "parser" {
		t.Fatal("not reloaded")
	}
}

func TestWakesWaitingMemberOnce(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.herdr.set("w1:p1", "idle")
	r.post("pane", "w1:p2", "text", "@coordinator found the bug in #1")
	r.herdr.resetStarts()
	r.settle()
	st := r.herdr.startsCopy()
	if len(st) != 1 || st[0].Val("pane") != "w1:p1" || !strings.Contains(str(st[0].Val("text")), "#2 parser → @coordinator: @coordinator found the bug in #1") {
		t.Fatal(jsonx.MarshalString(st))
	}
	r.herdr.set("w1:p1", "idle")
	r.advance(10_000)
	r.settle()
	if n := len(r.herdr.startsCopy()); n != 1 {
		t.Fatal(n)
	}
}

func TestHoldsPostForWorkingMember(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.post("pane", "w1:p1", "text", "@parser also the lexer")
	r.herdr.resetStarts()
	r.settle()
	if n := len(r.herdr.startsCopy()); n != 0 {
		t.Fatal(n)
	}
	r.herdr.set("w1:p2", "done")
	r.settle()
	if st := r.herdr.startsCopy(); len(st) != 1 || st[0].Val("pane") != "w1:p2" {
		t.Fatal(jsonx.MarshalString(st))
	}
}

func TestNudgesSilentWorkerOnce(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.settle() // seen working
	r.herdr.set("w1:p2", "idle")
	r.herdr.resetStarts()
	r.settle()
	st := r.herdr.startsCopy()
	if len(st) != 1 || !strings.Contains(str(st[0].Val("text")), "your turn ended with nothing on the board") {
		t.Fatal(jsonx.MarshalString(st))
	}
	r.herdr.set("w1:p2", "idle")
	r.advance(10_000)
	r.settle()
	if n := len(r.herdr.startsCopy()); n != 1 {
		t.Fatal(n)
	}
}

func TestDonePostsAndQuietMonitor(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.post("pane", "w1:p2", "text", "@coordinator [done] fixed")
	snap := r.snap("pane", "w1:p1")
	counts := snap["swarm"].(map[string]any)["counts"].(map[string]any)
	if member(snap, "parser")["done"] != true || counts["done"] != 1.0 || counts["workers"] != 1.0 {
		t.Fatal(snap["swarm"])
	}
	r.post("pane", "w1:p1", "text", "[done] parser rewritten")
	done, _ := r.snap("pane", "w1:p1")["swarm"].(map[string]any)["done"].(map[string]any)
	if done["summary"] != "parser rewritten" {
		t.Fatal(done)
	}
	r.herdr.set("w1:p1", "idle")
	r.herdr.set("w1:p2", "idle")
	for i := 0; i < 20; i++ {
		r.advance(60_000)
		r.svc.Sweep()
	}
	for _, p := range r.snap("pane", "w1:p1")["posts"].([]any) {
		if p.(map[string]any)["agent"] == "monitor" {
			t.Fatal("monitor spoke after done")
		}
	}
}

func TestStallTellsCoordinator(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.post("pane", "w1:p2", "text", "@coordinator [done] x")
	r.herdr.set("w1:p1", "idle")
	r.herdr.set("w1:p2", "idle")
	for i := 0; i < 10; i++ {
		r.advance(30_000)
		r.svc.Sweep()
		flush()
		r.herdr.set("w1:p1", "idle")
	}
	var stalls []map[string]any
	for _, p := range r.snap("pane", "w1:p1")["posts"].([]any) {
		if pm := p.(map[string]any); pm["agent"] == "monitor" {
			stalls = append(stalls, pm)
		}
	}
	if len(stalls) != 1 || stalls[0]["kind"] != "stall" || !strings.HasPrefix(stalls[0]["text"].(string), "@coordinator [stall]") {
		t.Fatal(stalls)
	}
}

func TestNumberedGroups(t *testing.T) {
	r := newRig(t)
	res := r.add("pane", "w1:p1", "name", "shard", "brief", "do your slice", "tasks", []any{"a-m", "n-z"})
	if len(res.Added) != 2 || res.Added[0].Name != "shard-1" || res.Added[1].Name != "shard-2" {
		t.Fatalf("%+v", res)
	}
	var second *jsonx.Object
	for _, s := range r.herdr.startsCopy() {
		if s.Val("title") == "shard-2" {
			second = s
		}
	}
	if second == nil || !strings.Contains(str(second.Val("text")), "Your own part (you are shard-2 of 2): n-z") {
		t.Fatal("shard-2 task")
	}
	if p := r.post("pane", "w1:p1", "text", "@shard stop"); !reflect.DeepEqual(p.To, []string{"shard-1", "shard-2"}) {
		t.Fatal(p.To)
	}
	var se *Error
	if _, err := r.svc.Add(obj("pane", "w1:p1", "name", "shard", "brief", "again")); !errors.As(err, &se) {
		t.Fatal(err)
	}
	k, err := r.svc.Kill(obj("pane", "w1:p1", "name", "shard"))
	if err != nil || !reflect.DeepEqual(k.Killed, []string{"shard-1", "shard-2"}) {
		t.Fatal(k, err)
	}
	tabs, panes := 0, 0
	for _, c := range r.herdr.calls {
		switch c.method {
		case "tab.close":
			tabs++
		case "pane.close":
			panes++
		}
	}
	if tabs != 2 || panes != 0 || !reflect.DeepEqual(r.herdr.paneIDs(), []string{"w1:p1"}) {
		t.Fatal(tabs, panes, r.herdr.paneIDs())
	}
}

func TestKillSharedTabClosesPane(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.herdr.mu.Lock()
	r.herdr.panes[1].tab = "w1:t1"
	r.herdr.mu.Unlock()
	if _, err := r.svc.Kill(obj("pane", "w1:p1", "name", "parser")); err != nil {
		t.Fatal(err)
	}
	if len(r.herdr.calls) != 1 || r.herdr.calls[0].method != "pane.close" || !reflect.DeepEqual(r.herdr.paneIDs(), []string{"w1:p1"}) {
		t.Fatal(r.herdr.calls, r.herdr.paneIDs())
	}
}

// Workers names each worker's pane with its coordinator's, until it is killed.
func TestWorkers(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.herdr.mu.Lock()
	worker := r.herdr.panes[1].id
	r.herdr.mu.Unlock()
	got := map[string]string{}
	r.svc.Workers(got)
	if want := map[string]string{worker: "w1:p1"}; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if _, err := r.svc.Kill(obj("pane", "w1:p1", "name", "parser")); err != nil {
		t.Fatal(err)
	}
	got = map[string]string{}
	r.svc.Workers(got)
	if len(got) != 0 {
		t.Fatal(got)
	}
}

func TestArchivedChannelDropped(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "seed", "brief", "b")
	if _, err := r.svc.ChannelOp(obj("pane", "w1:p1", "op", "create", "name", "ui")); err != nil {
		t.Fatal(err)
	}
	r.add("pane", "w1:p1", "name", "ui", "brief", "own the UI", "channels", []any{"ui"})
	st, _ := r.svc.Status(obj("pane", "w1:p1"))
	if !strings.Contains(st.Text, "in #ui") {
		t.Fatal(st.Text)
	}
	if _, err := r.svc.ChannelOp(obj("pane", "w1:p1", "op", "archive", "name", "ui")); err != nil {
		t.Fatal(err)
	}
	st, _ = r.svc.Status(obj("pane", "w1:p1"))
	if strings.Contains(st.Text, "#ui") {
		t.Fatal(st.Text)
	}
	if ch := member(r.snap("pane", "w1:p1"), "ui")["channels"]; !reflect.DeepEqual(ch, []any{"main"}) {
		t.Fatal(ch)
	}
	if l, _ := r.svc.ChannelOp(obj("pane", "w1:p1", "op", "list")); !reflect.DeepEqual(l.Yours, []string{"main"}) {
		t.Fatal(l.Yours)
	}
}

func TestHelpersManagedByTheirAdder(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.add("pane", "w1:p1", "name", "docs", "brief", "b")
	r.add("pane", "w1:p2", "name", "helper", "brief", "help parser")
	if p := member(r.snap("pane", "w1:p1"), "helper")["parent"]; p != "parser" {
		t.Fatal(p)
	}
	if _, err := r.svc.Kill(obj("pane", "w1:p3", "name", "helper")); err == nil || !strings.Contains(err.Error(), "not your helper") {
		t.Fatal(err)
	}
	if _, err := r.svc.Title(obj("pane", "w1:p2", "title", "mine")); err == nil || !strings.Contains(err.Error(), "coordinator") {
		t.Fatal(err)
	}
	if k, err := r.svc.Kill(obj("pane", "w1:p2", "name", "helper")); err != nil || !reflect.DeepEqual(k.Killed, []string{"helper"}) {
		t.Fatal(k, err)
	}
}

func TestChannelTalkStaysInChannel(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "seed", "brief", "b")
	r.svc.ChannelOp(obj("pane", "w1:p1", "op", "create", "name", "ui"))
	r.add("pane", "w1:p1", "name", "ui", "brief", "own the UI", "channels", []any{"ui"})
	uiPane := member(r.snap("pane", "w1:p1"), "ui")["pane"].(string)
	r.post("pane", "w1:p1", "channel", "ui", "text", "ui-only note")
	r.post("pane", "w1:p1", "text", "for everyone")
	seed, err := r.svc.Read(obj("pane", "w1:p2", "since", "0"))
	if err != nil || strings.Contains(seed.Text, "ui-only note") || !strings.Contains(seed.Text, "for everyone") {
		t.Fatal(seed, err)
	}
	if ui, _ := r.svc.Read(obj("pane", uiPane, "since", "0")); !strings.Contains(ui.Text, "ui-only note") {
		t.Fatal(ui.Text)
	}
	if p := r.post("pane", "w1:p2", "text", "@#ui ping"); !reflect.DeepEqual(p.To, []string{"coordinator", "ui"}) {
		t.Fatal(p.To)
	}
}

func TestPersonPostsAndEnds(t *testing.T) {
	r := newRig(t)
	res := r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	if p := r.post("as", "you", "id", res.Swarm, "text", "@parser use the new API"); p.Agent != "you" || !reflect.DeepEqual(p.To, []string{"parser"}) {
		t.Fatalf("%+v", p)
	}
	r.post("pane", "w1:p2", "text", "@you which API?")
	if _, err := r.svc.End(obj("as", "you", "id", res.Swarm)); err != nil {
		t.Fatal(err)
	}
	if r.snap("id", res.Swarm)["swarm"].(map[string]any)["done"] == nil {
		t.Fatal("not done")
	}
	l := r.svc.List().Swarms[0]
	if l.ID != res.Swarm || !l.Done || l.CoordinatorPane != "w1:p1" {
		t.Fatalf("%+v", l)
	}
}

func TestSnapshotEtag(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	a := r.snap("pane", "w1:p1")
	if got := r.snap("pane", "w1:p1", "etag", a["etag"]); !reflect.DeepEqual(got, map[string]any{"unchanged": true, "etag": a["etag"]}) {
		t.Fatal(got)
	}
	r.post("pane", "w1:p1", "text", "hi")
	if got := r.snap("pane", "w1:p1", "etag", a["etag"]); got["unchanged"] != nil {
		t.Fatal(got)
	}
}

func TestWaitReturnsAtPostNamingCaller(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	done := make(chan *WaitResult, 1)
	go func() {
		w, err := r.svc.Wait(context.Background(), obj("pane", "w1:p1", "timeout", "30"))
		if err != nil {
			t.Error(err)
		}
		done <- w
	}()
	time.Sleep(50 * time.Millisecond)
	r.post("pane", "w1:p1", "text", "note to self")
	r.post("pane", "w1:p2", "text", "@coordinator ready")
	select {
	case w := <-done:
		if w == nil || w.TimedOut || !strings.Contains(w.Text, "@coordinator ready") {
			t.Fatalf("%+v", w)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("wait did not return")
	}
}

// Its coordinator archived, a swarm is done and a post starts no worker
// again; another swarm goes on.
func TestRetire(t *testing.T) {
	r := newRig(t)
	res := r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.add("pane", "w1:p1", "name", "docs", "brief", "b")
	for _, p := range []string{"", "w1:p2", "w9:p9"} {
		if got := r.svc.Retire(p); got != nil {
			t.Fatalf("%q: %q", p, got)
		}
	}
	if r.svc.List().Swarms[0].Done {
		t.Fatal("done already")
	}
	if got := r.svc.Retire("w1:p1"); !reflect.DeepEqual(got, []string{"w1:p2", "w1:p3"}) {
		t.Fatalf("%q", got)
	}
	l := r.svc.List().Swarms[0]
	if l.ID != res.Swarm || !l.Done || len(l.Panes) != 1 {
		t.Fatalf("%+v", l)
	}
	if got := r.svc.Retire("w1:p1"); got != nil {
		t.Fatalf("again: %q", got)
	}
	r.herdr.mu.Lock()
	r.herdr.panes = r.herdr.panes[:0]
	r.herdr.mu.Unlock()
	r.advance(120_000)
	r.post("as", "you", "id", res.Swarm, "text", "@parser one more case")
	r.herdr.resetStarts()
	r.svc.Sweep()
	flush()
	if st := r.herdr.startsCopy(); len(st) != 0 {
		t.Fatal(jsonx.MarshalString(st))
	}
}

func TestRevivesStoppedWorker(t *testing.T) {
	r := newRig(t)
	r.add("pane", "w1:p1", "name", "parser", "brief", "own parser")
	r.herdr.mu.Lock()
	r.herdr.panes = r.herdr.panes[:1]
	r.herdr.mu.Unlock()
	r.advance(120_000)
	r.post("pane", "w1:p1", "text", "@parser one more case")
	r.herdr.resetStarts()
	r.svc.Sweep()
	flush()
	st := r.herdr.startsCopy()
	if len(st) != 1 || st[0].Has("pane") || !strings.Contains(str(st[0].Val("text")), "one more case") {
		t.Fatal(jsonx.MarshalString(st))
	}
	if p := member(r.snap("pane", "w1:p1"), "parser")["pane"]; p != "w1:p3" {
		t.Fatal(p)
	}
}

func TestRefusals(t *testing.T) {
	r := newRig(t)
	if _, err := r.svc.PostText(obj("pane", "w1:p9", "text", "hi")); err == nil || !strings.Contains(err.Error(), "no swarm") {
		t.Fatal(err)
	}
	if _, err := r.svc.Add(obj("pane", "w1:p1", "name", "x")); err == nil || !strings.Contains(err.Error(), "brief") {
		t.Fatal(err)
	}
	if _, err := r.svc.Add(obj("name", "x", "brief", "b")); err == nil || !strings.Contains(err.Error(), "HERDR_PANE_ID") {
		t.Fatal(err)
	}
	// No herdr: 503.
	off := New(Options{Dir: t.TempDir(), Host: func() Host { return nil }})
	var se *Error
	if _, err := off.Add(obj("pane", "w1:p1", "name", "x", "brief", "b")); !errors.As(err, &se) || se.Status != 503 {
		t.Fatal(err)
	}
}

func TestLoadSkipsTornLines(t *testing.T) {
	r := newRig(t)
	res := r.add("pane", "w1:p1", "name", "parser", "brief", "b")
	r.post("pane", "w1:p2", "text", "@coordinator hi")
	r.svc.Stop()
	f, err := os.OpenFile(filepath.Join(r.dir, res.Swarm, "board.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"seq":3,"agent":"par`)
	f.Close()
	r.svc = r.make()
	p := r.post("pane", "w1:p1", "text", "next")
	if p.Seq != 3 {
		t.Fatal(p.Seq)
	}
}

func TestRoutes(t *testing.T) {
	r := newRig(t)
	reg := router.New("")
	r.svc.Register(reg, "herdr")
	do := func(method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatal("no route", method, path)
		}
		w := httptest.NewRecorder()
		if err := rt.Handler(w, req, []byte(body), false); err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.Unmarshal(bytes.TrimSpace(w.Body.Bytes()), &out)
		return w.Code, out
	}
	code, out := do("POST", "/api/herdr/swarm/add", `{"pane":"w1:p1","name":"parser","brief":"b","title":"T"}`)
	if code != 200 || out["title"] != "T" {
		t.Fatal(code, out)
	}
	if code, out = do("GET", "/api/herdr/swarm?pane=w1:p1", ""); code != 200 || out["me"] != "coordinator" {
		t.Fatal(code, out)
	}
	if code, out = do("GET", "/api/herdr/swarms", ""); code != 200 || len(out["swarms"].([]any)) != 1 {
		t.Fatal(code, out)
	}
	if code, out = do("POST", "/api/herdr/swarm/post", `{"pane":"w1:p9","text":"hi"}`); code != 404 || out["error"].(map[string]any)["code"] != "not_in_swarm" {
		t.Fatal(code, out)
	}
	if code, out = do("POST", "/api/herdr/swarm/post", `{bad`); code != 400 || out["error"].(map[string]any)["code"] != "bad_json" {
		t.Fatal(code, out)
	}
	if code, out = do("GET", "/api/herdr/swarm/read?pane=w1:p2&since=0", ""); code != 200 || !strings.Contains(out["text"].(string), "@parser b") {
		t.Fatal(code, out)
	}
	if code, _ = do("POST", "/api/herdr/swarm/end", `{"pane":"w1:p1"}`); code != 200 {
		t.Fatal(code)
	}
	r.herdr.fail = ""
	reg2 := router.New("")
	New(Options{Dir: t.TempDir(), Host: func() Host { return nil }}).Register(reg2, "herdr")
	req := httptest.NewRequest("POST", "/api/herdr/swarm/add", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	reg2.Lookup(req).Handler(w, req, []byte(`{}`), false)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code, w.Body.String())
	}
}

// A first `add` that is refused leaves no board behind; the corrected one
// works (X: @ycyc0421).
func TestARefusedFirstAddLeavesNoBoard(t *testing.T) {
	for name, tc := range map[string]struct {
		code string
		kv   []any
	}{
		"agent":     {"bad_agent", []any{"agent", "nobody"}},
		"workspace": {"bad_workspace", []any{"workspace", "elsewhere"}},
		"channel":   {"no_channel", []any{"channels", []any{"ui"}}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			base := []any{"pane", "w1:p1", "name", "parser", "brief", "Read the code."}
			_, err := r.svc.Add(obj(append(append([]any{}, base...), tc.kv...)...))
			var se *Error
			if !errors.As(err, &se) || se.Code != tc.code {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
			if got := r.snap("pane", "w1:p1")["swarm"]; got != nil {
				t.Fatalf("a refused add made a board: %v", got)
			}
			if dirs, _ := os.ReadDir(r.dir); len(dirs) != 0 {
				t.Fatalf("a refused add wrote %v", dirs)
			}
			r.add(base...)
			if member(r.snap("pane", "w1:p1"), "parser") == nil {
				t.Fatal("the corrected add has no parser")
			}
		})
	}
}

// The error of a chat stopped at its trust screen names the pane inside a
// `command`; the backtick after it isn't part of the id.
func TestAMemberAtItsTrustScreenKeepsItsPane(t *testing.T) {
	r := newRig(t)
	r.herdr.fail = "not_started: the agent did not take the message. Look at that chat (`alma herdr read --pane hc:t42`): it may wait at a question."
	r.svc.Add(obj("pane", "w1:p1", "name", "parser", "brief", "Read the code."))
	m := member(r.snap("pane", "w1:p1"), "parser")
	if m == nil || m["pane"] != "hc:t42" {
		t.Fatalf("parser = %v", m)
	}
}

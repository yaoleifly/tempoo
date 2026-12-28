package herdr

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// tabRig is a runtime and its Service, wired as g136_herdrgo.go wires them,
// over a herdr whose panes the test sets.
type tabRig struct {
	t     *testing.T
	clock *fakeClock
	r     *Runtime
	svc   *Service
	reg   *router.Registry
	b     *archiveBackend

	mu    sync.Mutex
	panes []string // "tab:pane status [asleep] [limit] [<parent]"
	mains map[string]string
}

func newTabRig(t *testing.T, dir string, panes ...string) *tabRig {
	t.Helper()
	g := &tabRig{t: t, clock: newFakeClock(), panes: panes, mains: map[string]string{}}
	home, timers := t.TempDir(), &runtimeTimers{}
	g.b = &archiveBackend{
		fakeBackend: &fakeBackend{socket: hereSock, sockets: []string{hereSock}, snap: func(*fakeBackend) (*jsonx.Object, error) { return g.snap(), nil }},
		answer:      func(string) (any, error) { return obj(), nil },
	}
	g.svc = &Service{DataDir: dir, now: g.clock.Now}
	g.r = NewRuntime(RuntimeOptions{
		DataDir: filepath.Join(dir, "herdr"), Old: g.b, NoCore: true,
		Hub: HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: g.clock},
		Now: func() float64 { return float64(g.clock.Now().UnixMilli()) },
		After: func(ms float64, f func()) func() {
			tm := g.clock.AfterFunc(time.Duration(ms)*time.Millisecond, f)
			return func() { tm.Stop() }
		},
		Every: timers.everyMs, Getenv: func(string) string { return "" }, Home: home, Lsof: noLsof,
		ClaudeProcesses: noClaudes, ClaudeDirs: func() []string { return nil }, CodexHomes: func() []string { return nil },
		Finders:  func(o SessionNamersOptions) SessionNamersOptions { return o },
		TabsSeen: g.svc.TabsSeen, TabPrompted: g.svc.TabPrompted,
	})
	g.svc.Hub = newHub().hub
	g.svc.Runtime = g.r
	g.svc.LaterChanged, g.svc.DoneChanged = g.r.RuntimeLater(), g.r.RuntimeDone()
	g.svc.MainChats = func() map[string]string {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.mains
	}
	t.Cleanup(g.svc.StopLaterTimer)
	g.reg = router.New("")
	g.svc.Register(g.reg)
	g.r.Start()
	t.Cleanup(g.r.Stop)
	g.pass(2 * time.Second)
	return g
}

func (g *tabRig) snap() *jsonx.Object {
	g.mu.Lock()
	defer g.mu.Unlock()
	var tabs, panes []string
	for _, p := range g.panes {
		f := strings.Fields(p)
		tab, pane, _ := strings.Cut(f[0], ":")
		if row := `{"tab_id":"` + tab + `","workspace_id":"w1"}`; !slices.Contains(tabs, row) {
			tabs = append(tabs, row)
		}
		more := ""
		for _, x := range f[2:] {
			if x == "asleep" {
				more += `,"asleep":true`
			} else if x == "limit" {
				more += `,"blocked_kind":"usage_limit","usage_limit":{"message":"Limit reached"}`
			} else {
				more += `,"parent_pane_id":"` + x[1:] + `"`
			}
		}
		panes = append(panes, fmt.Sprintf(`{"pane_id":%q,"tab_id":%q,"workspace_id":"w1","agent":"claude","agent_status":%q%s}`, pane, tab, f[1], more))
	}
	return jobj(g.t, `{"workspaces":[{"workspace_id":"w1"}],"tabs":[`+strings.Join(tabs, ",")+`],"panes":[`+strings.Join(panes, ",")+`]}`)
}

// pass lets d go by, and the watch look.
func (g *tabRig) pass(d time.Duration) {
	g.t.Helper()
	for ; d > 0; d -= time.Second {
		g.clock.Advance(min(d, time.Second))
		g.r.Listener.Wait()
		g.settle()
	}
}

func (g *tabRig) settle() {
	g.t.Helper()
	// Long: each mark is a file replaced, seconds on a busy disk.
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Millisecond) {
		g.svc.watch.mu.Lock()
		busy := g.svc.watch.running
		g.svc.watch.mu.Unlock()
		if !busy {
			return
		}
	}
	stacks := make([]byte, 1<<20)
	g.t.Fatalf("the watch never came to rest\n%s", stacks[:runtime.Stack(stacks, true)])
}

func (g *tabRig) set(d time.Duration, panes ...string) {
	g.t.Helper()
	g.mu.Lock()
	g.panes = panes
	g.mu.Unlock()
	g.pass(d)
}

func (g *tabRig) later(tab string) {
	g.t.Helper()
	until := g.clock.Now().Add(9 * time.Hour).UnixMilli()
	routetest.Obj(g.t, g.reg, http.MethodPut, "/api/herdr/later", fmt.Sprintf(`{"tab":%q,"until":%d}`, tab, until), 200)
	g.settle()
}

func (g *tabRig) done(tab string) {
	g.t.Helper()
	routetest.Obj(g.t, g.reg, http.MethodPut, "/api/herdr/done", fmt.Sprintf(`{"tab":%q,"done":true}`, tab), 200)
	g.settle()
}

// want is what is in Later and Done: "later t1 | done t2".
func (g *tabRig) want(want string) {
	g.t.Helper()
	got := "later " + strings.Join(g.svc.LaterTabs().Keys(), " ") + " | done " + strings.Join(g.svc.DoneTabs().Keys(), " ")
	if got != want {
		g.t.Fatalf("%q, want %q", got, want)
	}
}

// A chat put off asks something: it was hidden until its time came, while the
// agent waited.
func TestLaterEndsWhenTheChatAsks(t *testing.T) {
	g := newTabRig(t, t.TempDir(), "t1:p1 idle", "t2:p2 working")
	g.later("t1")
	g.later("t2")
	g.set(10*time.Second, "t1:p1 working", "t2:p2 idle")
	g.want("later t1 t2 | done ") // work alone brings nothing back
	g.set(2*time.Second, "t1:p1 blocked", "t2:p2 idle")
	g.want("later t1 t2 | done ") // may be a screen redrawn
	g.pass(3 * time.Second)
	g.want("later t2 | done ")
}

// Put off while it was asking: that question waits, the next one doesn't.
func TestLaterKeepsTheQuestionItWasPutOffWith(t *testing.T) {
	dir := t.TempDir()
	g := newTabRig(t, dir, "t1:p1 blocked")
	g.later("t1")
	g.pass(time.Minute)
	g.want("later t1 | done ")
	if b, err := os.ReadFile(filepath.Join(dir, "herdr", "later-asked.json")); err != nil || string(b) != `{"t1":["p1"]}` {
		t.Fatalf("%s %v", b, err)
	}
	// Alma starts again: the same question still waits.
	g.r.Stop()
	g = newTabRig(t, dir, "t1:p1 blocked")
	g.pass(time.Minute)
	g.want("later t1 | done ")
	// A flicker isn't an answer.
	g.set(2*time.Second, "t1:p1 idle")
	g.set(time.Minute, "t1:p1 blocked")
	g.want("later t1 | done ")
	// Answered, it works on, and asks again.
	g.set(5*time.Second, "t1:p1 working")
	g.set(10*time.Second, "t1:p1 blocked")
	g.want("later  | done ")
}

// Later from before this watch, or a question asked while Alma was closed.
func TestLaterEndsForAQuestionFoundAtStart(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "herdr"), 0o755)
	os.WriteFile(filepath.Join(dir, "herdr", "later-tabs.json"), []byte(`{"t1":1800099999999,"t2":1800099999999}`), 0o644)
	g := newTabRig(t, dir, "t1:p1 blocked", "t2:p2 idle")
	g.pass(5 * time.Second)
	g.want("later t2 | done ")
}

// What a chat nested under another asks brings the main chat's row back.
func TestLaterEndsForTheWholeUnit(t *testing.T) {
	g := newTabRig(t, t.TempDir(), "t1:p1 idle", "t2:p2 working", "t3:p3 working <p2", "t4:p4 idle")
	g.mu.Lock()
	g.mains = map[string]string{"p2": "p1", "gone": "p4", "p4": "gone"}
	g.mu.Unlock()
	g.later("t1")
	g.later("t4")
	g.set(10*time.Second, "t1:p1 idle", "t2:p2 working", "t3:p3 blocked <p2", "t4:p4 idle")
	g.want("later t4 | done ")
	g.later("t1") // with its helper's question
	g.pass(time.Minute)
	g.want("later t1 t4 | done ")
}

func TestDoneEndsWhenTheChatWorks(t *testing.T) {
	g := newTabRig(t, t.TempDir(), "t1:p1 idle", "t2:p2 idle", "t3:p3 done", "t4:p4 working <p3")
	g.done("t1")
	g.done("t2")
	// Not while it, or a chat under it, is at work.
	if e := routetest.Obj(t, g.reg, http.MethodPut, "/api/herdr/done", `{"tab":"t3","done":true}`, 409); !strings.Contains(e.String(), "busy") {
		t.Fatal(e.String())
	}
	g.pass(time.Minute)
	g.want("later  | done t1 t2")
	g.set(2*time.Second, "t1:p1 working", "t2:p2 idle")
	g.set(10*time.Second, "t1:p1 idle", "t2:p2 idle")
	g.want("later  | done t1 t2") // a moment's flicker
	g.set(10*time.Second, "t1:p1 working", "t2:p2 idle")
	g.want("later  | done t2")
	g.set(10*time.Second, "t1:p1 idle", "t2:p2 blocked")
	g.want("later  | done ")
}

// A sleeping chat opened to be read starts its agent again: no work.
func TestDoneOutlivesTheWakeUp(t *testing.T) {
	g := newTabRig(t, t.TempDir(), "t1:p1 idle asleep")
	g.done("t1")
	g.pass(time.Minute)
	g.set(8*time.Second, "t1:p1 working")
	g.set(time.Minute, "t1:p1 idle")
	g.want("later  | done t1")
	g.set(5*time.Second, "t1:p1 working")
	g.want("later  | done ")
}

// A message sent ends Done at once, however short its turn.
func TestDoneEndsWithAMessage(t *testing.T) {
	g := newTabRig(t, t.TempDir(), "t1:p1 idle", "t2:p2 idle <p1")
	g.done("t1")
	if _, err := g.r.Calls.Call("agent.prompt", obj("target", "p2", "text", "go on"), time.Second); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); len(g.svc.DoneTabs().Keys()) > 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	g.want("later  | done ")
}

// Out of quota with nobody to send it on: it has stopped, so it can be marked
// Done, stays there, and stays put off.
func TestAChatOutOfQuotaHasStopped(t *testing.T) {
	g := newTabRig(t, t.TempDir(), "t1:p1 blocked limit", "t2:p2 idle")
	g.done("t1")
	g.later("t2")
	g.set(time.Minute, "t1:p1 blocked limit", "t2:p2 blocked limit")
	g.want("later t2 | done t1")
	g.set(5*time.Second, "t1:p1 blocked", "t2:p2 blocked")
	g.want("later  | done ")
}

func TestDoneAndLaterExcludeEachOther(t *testing.T) {
	g := newTabRig(t, t.TempDir(), "t1:p1 idle")
	g.done("t1")
	g.later("t1")
	g.want("later t1 | done ")
	g.done("t1")
	g.want("later  | done t1")
}

func TestDoneRoutes(t *testing.T) {
	dir := t.TempDir()
	g := newTabRig(t, dir, "t1:p1 idle")
	put := func(body string, status int) string {
		t.Helper()
		return routetest.Obj(t, g.reg, http.MethodPut, "/api/herdr/done", body, status).String()
	}
	if got := routetest.Obj(t, g.reg, http.MethodGet, "/api/herdr/done", "", 200).String(); got != `{"tabs":{}}` {
		t.Fatal(got)
	}
	for _, bad := range []string{`{}`, `{"tab":"  ","done":true}`, `{"tab":"t1","done":"yes"}`, `[]`} {
		put(bad, 400)
	}
	q := NewEventQueue()
	defer g.r.JoinEvents(EventsOptions{Send: q.Send, Done: g.svc.DoneTabs})()
	heard := func() (last string) {
		for m := nextEvent(t, q, 100*time.Millisecond); m != nil; m = nextEvent(t, q, 100*time.Millisecond) {
			if m.Val("type") == "done" {
				last = m.String()
			}
		}
		return last
	}
	if got := heard(); got != `{"type":"done","tabs":{}}` {
		t.Fatal("on connect:", got)
	}
	now := g.clock.Now().UnixMilli()
	want := fmt.Sprintf(`{"tabs":{"t1":%d}}`, now)
	if got := put(`{"tab":" t1 ","done":true}`, 200); got != want {
		t.Fatal(got)
	}
	if got := heard(); got != fmt.Sprintf(`{"type":"done","tabs":{"t1":%d}}`, now) {
		t.Fatal("on change:", got)
	}
	// Kept over a restart, put back as it was (Undo), and taken out.
	again := &Service{DataDir: dir, now: g.clock.Now}
	if got := again.DoneTabs().String(); got != fmt.Sprintf(`{"t1":%d}`, now) {
		t.Fatal(got)
	}
	put(`{"tab":"t1","done":false}`, 200)
	if got := put(fmt.Sprintf(`{"tab":"t1","done":%d}`, now-5000), 200); got != fmt.Sprintf(`{"tabs":{"t1":%d}}`, now-5000) {
		t.Fatal(got)
	}
	if got := put(`{"tab":"t1","done":null}`, 200); got != `{"tabs":{}}` {
		t.Fatal(got)
	}
}

// Tabs come and go while herdr starts; a mark goes with its tab's archive,
// or a month after it was last seen.
func TestDoneOfATabThatIsGone(t *testing.T) {
	dir := t.TempDir()
	day := int64(24 * 60 * 60_000)
	os.MkdirAll(filepath.Join(dir, "herdr"), 0o755)
	now := newFakeClock().Now().UnixMilli()
	os.WriteFile(filepath.Join(dir, "herdr", "done-tabs.json"), []byte(fmt.Sprintf(`{"new":%d,"old":%d,"t1":%d}`, now-day, now-40*day, now-40*day)), 0o644)
	g := newTabRig(t, dir, "t1:p1 idle", "t2:p2 idle")
	g.set(5*time.Second, "t1:p1 idle", "t2:p2 done")
	g.want("later  | done new t1")
}

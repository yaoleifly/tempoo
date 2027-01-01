//go:build e2e

package app

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The sample plugin testdata/plugins/f2-sample registers its commands only
// at runtime (its manifest contributes none): f2-sample.pickMany (a
// canSelectMany quick pick), f2-sample.progress (a cancellable withProgress
// moved on by f2-sample.step), f2-sample.notify (one notification of each
// type). Each outcome lands on its 'f2-status' status bar item.

func f2PlE2EStatus() string {
	for _, it := range qwPlItems {
		if it.PluginID == "f2-sample" {
			return it.Text
		}
	}
	return ""
}

// f2PlE2EHost skips without the v2 host (server-patches/plugins-channel.patch)
// and waits for f2-sample's runtime commands.
func f2PlE2EHost(t *testing.T, c *api.Client) {
	t.Helper()
	ctx := context.Background()
	host, err := c.BrPlUIHost(ctx)
	if err != nil {
		t.Skipf("ui-host probe: %v (server-patches/plugins-channel.patch)", err)
	}
	if host.Version < 2 {
		t.Skipf("ui-host v%d has no progress frames (server-patches/plugins-channel.patch v2)", host.Version)
	}
	want := []string{"f2-sample.pickMany", "f2-sample.progress", "f2-sample.step", "f2-sample.notify"}
	for deadline := time.Now().Add(15 * time.Second); ; {
		cmds, err := c.BrPlCommands(ctx)
		if err != nil {
			t.Fatal(err)
		}
		have := map[string]bool{}
		for _, cmd := range cmds {
			have[cmd.ID] = true
		}
		missing := ""
		for _, id := range want {
			if !have[id] {
				missing = id
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not in /api/plugins/commands: %+v", missing, cmds)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func f2PlE2EReset(t *testing.T) {
	reset := func() {
		qwPlInput, qwPlPick, qwPlConfirm = qwPlInputState{}, qwPlPickState{}, qwPlConfirmState{}
		f2PlPickMany = f2PlPickManyState{}
		qwPlItems = nil
		clear(f2PlProgress)
	}
	reset()
	t.Cleanup(reset)
}

type f2PlE2E struct {
	t     *testing.T
	a     *App
	tt    *ui.Tester
	p     *pump
	c     *api.Client
	ctx   context.Context
	shots string // "light" / "dark"
}

func (e *f2PlE2E) pause(d time.Duration) {
	end := time.Now().Add(d)
	e.p.until(e.t, "pause", d+5*time.Second, e.tt, func() bool { return time.Now().After(end) })
	e.tt.Advance(d)
}

func (e *f2PlE2E) shot(name string) { shot(e.t, e.tt, e.shots+"-f2-pl-"+name) }

func (e *f2PlE2E) run(id string) {
	e.t.Helper()
	if _, err := e.c.BrPlExecuteCommand(e.ctx, id, nil, true); err != nil {
		e.t.Fatalf("execute %s: %v", id, err)
	}
}

func (e *f2PlE2E) focus() {
	e.t.Helper()
	// The placeholder when it is labeled, else the input row above the
	// composer's toolbar (its first button: + in Alma's own composer, Attach
	// files in a coding agent's).
	var x, y float32
	e.p.until(e.t, "composer", 10*time.Second, e.tt, func() bool {
		if r, ok := e.tt.Find("Type a message..."); ok {
			x, y = r.X+20, r.Y+r.H/2
			return true
		}
		for _, first := range []string{"Add files and more", "Attach files"} {
			if r, ok := e.tt.Find(first); ok {
				x, y = r.X+20, r.Y-40
				return true
			}
		}
		return false
	})
	e.tt.ClickAt(x, y)
	e.tt.Move(640, 20)
}

// slash types "/" + query into the focused composer and waits for the
// picker to list the command id, a runtime-only plugin command.
func (e *f2PlE2E) slash(key, query, id string) {
	e.t.Helper()
	e.a.draft[key] = ""
	e.focus()
	e.pause(200 * time.Millisecond)
	e.tt.Type("/" + query)
	e.pause(300 * time.Millisecond)
	if e.a.draft[key] == "" {
		// The click landed on a closing overlay: focus again and retype.
		e.focus()
		e.pause(300 * time.Millisecond)
		e.tt.Type("/" + query)
	}
	e.p.until(e.t, "slash lists "+id, 10*time.Second, e.tt, func() bool {
		s := e.a.cmp.slash
		if s == nil || !s.p.open {
			return false
		}
		for _, it := range s.items {
			if it.kind == cmpSlashPlugin && it.id == id {
				return true
			}
		}
		return false
	})
	e.pause(400 * time.Millisecond)
}

func (e *f2PlE2E) toastTexts() []string {
	var out []string
	for _, it := range e.a.toasts {
		if it.removed.IsZero() {
			out = append(out, it.title+"|"+it.desc)
		}
	}
	return out
}

// pickMany checks Apples and Cherries by click (Cherries through the
// keyboard: Down twice from Apples, then Space) and answers with OK.
func (e *f2PlE2E) pickMany() {
	t, tt := e.t, e.tt
	e.p.until(t, "multi-select quick pick", 10*time.Second, tt, func() bool { return f2PlPickMany.req != nil && tt.HasText("Cherries") })
	e.pause(400 * time.Millisecond)
	e.shot("pick-many")
	brPlE2EClick(t, tt, "Apples")
	tt.Move(640, 40) // off the list: the keyboard drives the highlight
	tt.Frame()
	for _, k := range []ui.Key{ui.KeyDown, ui.KeyDown, ui.KeySpace} {
		tt.Key(0, k)
		tt.Frame()
	}
	if r, ok := tt.Find("OK"); ok {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
	}
	e.pause(200 * time.Millisecond)
	e.shot("pick-many-checked")
	if !f2PlPickMany.checked[0] || f2PlPickMany.checked[1] || !f2PlPickMany.checked[2] {
		t.Errorf("checked = %v (highlight %d; focus Apples %v OK %v Cancel %v composer %v), want apple and cherry", f2PlPickMany.checked, f2PlPickMany.hovered, tt.Focused("Apples"), tt.Focused("OK"), tt.Focused("Cancel"), tt.Focused("Type a message..."))
	}
	brPlE2EClick(t, tt, "OK")
	e.p.until(t, "plugin got the array", 10*time.Second, tt, func() bool { return f2PlE2EStatus() == `F2 many: ["apple","cherry"]` })
	e.pause(400 * time.Millisecond)
}

// TestE2EF2PlHost: a runtime-registered command is listed in the home and
// the thread composer's slash picker and runs from it; canSelectMany
// answers an array (empty when nothing is checked, undefined on Escape);
// every notification type shows sonner's icon; withProgress shows a
// loading toast that follows report() and cancels the token. Light, then
// dark.
func TestE2EF2PlHost(t *testing.T) {
	base := qwE2ESeed(t)
	f2PlE2EReset(t)
	c := api.NewClient(base)
	f2PlE2EHost(t, c)

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 800)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && len(a.models) > 0 && a.defaultModel != "" })
	e := &f2PlE2E{t: t, a: a, tt: tt, p: p, c: c, ctx: context.Background(), shots: "light"}

	// 1. The home composer: the runtime command is listed with the Plug
	// row, and Enter runs it (POST /api/plugins/execute-command).
	e.slash("", "f2-sample.pick", "f2-sample.pickMany")
	e.shot("slash-home")
	var desc string
	for _, it := range a.cmp.slash.items {
		if it.id == "f2-sample.pickMany" {
			desc = it.desc
		}
	}
	if desc != "Multi-select quick pick" {
		t.Errorf("pickMany row desc %q", desc)
	}
	tt.Key(0, ui.KeyEnter)
	e.pickMany()

	// Nothing checked → [], Escape → undefined.
	e.run("f2-sample.pickMany")
	p.until(t, "pick many (empty)", 10*time.Second, tt, func() bool { return f2PlPickMany.req != nil })
	e.pause(400 * time.Millisecond)
	tt.Key(0, ui.KeyEnter)
	p.until(t, "plugin got []", 10*time.Second, tt, func() bool { return f2PlE2EStatus() == "F2 many: []" })
	e.run("f2-sample.pickMany")
	p.until(t, "pick many (escape)", 10*time.Second, tt, func() bool { return f2PlPickMany.req != nil })
	e.pause(400 * time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	p.until(t, "plugin got undefined", 10*time.Second, tt, func() bool { return f2PlE2EStatus() == "F2 many: cancelled" })
	e.pause(400 * time.Millisecond)

	// The thread composer: notify from its slash picker.
	a.draft[""] = ""
	a.send("Say hi")
	qwE2EWaitReply(t, a, p, tt)
	id := a.current
	p.until(t, "status bar item", 10*time.Second, tt, func() bool { return strings.HasPrefix(f2PlE2EStatus(), "F2 ") && tt.HasText(f2PlE2EStatus()) })

	for _, scheme := range []string{"light", "dark"} {
		e.shots = scheme
		tt.SetDark(scheme == "dark")
		a.toasts = nil
		e.pause(600 * time.Millisecond)
		if scheme == "dark" {
			e.run("f2-sample.pickMany")
			e.pickMany()
			e.pause(600 * time.Millisecond)
		}

		e.slash(id, "notify", "f2-sample.notify")
		e.shot("slash-thread")
		tt.Key(0, ui.KeyEnter)
		p.until(t, "four notifications", 10*time.Second, tt, func() bool { return len(e.toastTexts()) >= 4 })
		e.pause(600 * time.Millisecond)
		e.shot("toasts")
		kinds := map[string]toastKind{}
		for _, it := range a.toasts {
			kinds[it.title] = it.kind
		}
		for typ, k := range map[string]toastKind{"info": szToastInfo, "success": toastSuccess, "warning": szToastWarning, "error": toastError} {
			got, ok := kinds["F2 "+typ+" notification"]
			if !ok || got != k || toastIcon(got) == nil {
				t.Errorf("%s: %s notification kind %v (present %v)", scheme, typ, got, ok)
			}
		}
		// Hovered, the stack expands into a list: every icon shows.
		if r, ok := tt.Find("F2 error notification"); ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
		}
		e.pause(600 * time.Millisecond)
		e.shot("toasts-expanded")
		tt.Move(640, 600)
		a.toasts = nil
		e.pause(600 * time.Millisecond)

		// withProgress: indeterminate, then 30% with a message, Cancel
		// cancels the token and the end frame takes the toast away.
		e.run("f2-sample.progress")
		p.until(t, "progress toast", 10*time.Second, tt, func() bool { return tt.HasText("Importing notes") })
		e.pause(450 * time.Millisecond)
		e.shot("progress")
		if len(a.toasts) != 1 || a.toasts[0].kind != f2ToastLoading || a.toasts[0].action != "Cancel" {
			t.Fatalf("%s: progress toasts %v", scheme, e.toastTexts())
		}
		e.run("f2-sample.step")
		p.until(t, "progress report", 10*time.Second, tt, func() bool { return tt.HasText("Step 1 of 3 · 30%") })
		e.pause(450 * time.Millisecond)
		e.shot("progress-step")
		brPlE2EClick(t, tt, "Cancel")
		e.run("f2-sample.step")
		p.until(t, "plugin saw the cancel", 10*time.Second, tt, func() bool { return f2PlE2EStatus() == "F2 progress: cancelled" })
		p.until(t, "progress toast gone", 10*time.Second, tt, func() bool { return len(e.toastTexts()) == 0 })
		e.pause(600 * time.Millisecond)
		if len(f2PlProgress) != 0 {
			t.Errorf("%s: progress left behind: %v", scheme, f2PlProgress)
		}

		// To the end without a cancel: three reports, then the end frame.
		e.run("f2-sample.progress")
		p.until(t, "progress toast (2)", 10*time.Second, tt, func() bool { return tt.HasText("Importing notes") })
		for i := 1; i <= 3; i++ {
			e.run("f2-sample.step")
		}
		p.until(t, "90%", 10*time.Second, tt, func() bool { return tt.HasText("Step 3 of 3 · 90%") })
		e.pause(450 * time.Millisecond)
		e.shot("progress-90")
		e.run("f2-sample.step")
		p.until(t, "progress done", 10*time.Second, tt, func() bool { return f2PlE2EStatus() == "F2 progress: done" })
		p.until(t, "progress toast gone (2)", 10*time.Second, tt, func() bool { return len(e.toastTexts()) == 0 })
		e.pause(600 * time.Millisecond)
		e.shot("progress-done")
	}
}

// f2PlProxy is a TCP proxy to the e2e server that can die and come back on
// the same address, as a crashed and restarted alma-server does.
type f2PlProxy struct {
	addr, target string
	mu           sync.Mutex
	ln           net.Listener
	conns        map[net.Conn]bool
}

func (x *f2PlProxy) start(t *testing.T) {
	t.Helper()
	ln, err := net.Listen("tcp", x.addr)
	if err != nil {
		t.Fatal(err)
	}
	x.mu.Lock()
	x.ln, x.addr = ln, ln.Addr().String()
	if x.conns == nil {
		x.conns = map[net.Conn]bool{}
	}
	x.mu.Unlock()
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", x.target)
			if err != nil {
				in.Close()
				continue
			}
			x.mu.Lock()
			x.conns[in], x.conns[out] = true, true
			x.mu.Unlock()
			go func() { _, _ = io.Copy(out, in); out.Close() }()
			go func() { _, _ = io.Copy(in, out); in.Close() }()
		}
	}()
}

func (x *f2PlProxy) kill() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.ln != nil {
		x.ln.Close()
		x.ln = nil
	}
	for cn := range x.conns {
		cn.Close()
	}
	clear(x.conns)
}

// TestE2EF2PlStatusBarClears: the plugin status bar items go when the
// server's socket dies, and come back from the hello of the server that
// returns on the same address; a progress toast goes with them.
func TestE2EF2PlStatusBarClears(t *testing.T) {
	base := qwE2ESeed(t)
	f2PlE2EReset(t)
	c := api.NewClient(base)
	f2PlE2EHost(t, c)
	target := strings.TrimPrefix(strings.TrimPrefix(base, "http://"), "https://")
	target = strings.TrimSuffix(target, "/")
	x := &f2PlProxy{addr: "127.0.0.1:0", target: target}
	x.start(t)
	defer x.kill()
	pbase := "http://" + x.addr

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 800)
	tt.SetScale(2)
	a.Connect(pbase)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && len(a.models) > 0 && a.defaultModel != "" })
	e := &f2PlE2E{t: t, a: a, tt: tt, p: p, c: c, ctx: context.Background(), shots: "light"}
	a.send("Say hi")
	qwE2EWaitReply(t, a, p, tt)
	p.until(t, "status bar items", 10*time.Second, tt, func() bool {
		return f2PlE2EStatus() != "" && brPlE2EStatus() != "" && tt.HasText(f2PlE2EStatus())
	})
	before := f2PlE2EStatus()
	e.run("f2-sample.progress")
	p.until(t, "progress toast", 10*time.Second, tt, func() bool { return tt.HasText("Importing notes") })
	e.pause(600 * time.Millisecond)
	e.shot("statusbar-live")

	x.kill()
	p.until(t, "status bar cleared", 15*time.Second, tt, func() bool { return len(qwPlItems) == 0 && len(e.toastTexts()) == 0 })
	e.pause(600 * time.Millisecond)
	e.shot("statusbar-dead")
	if tt.HasText(before) {
		t.Errorf("status bar text %q still drawn after the server died", before)
	}

	// Back on the same address: the hello re-sends the items and the
	// still-running task.
	x.start(t)
	p.until(t, "status bar back", 30*time.Second, tt, func() bool { return f2PlE2EStatus() != "" && tt.HasText(f2PlE2EStatus()) })
	p.until(t, "progress back", 10*time.Second, tt, func() bool { return tt.HasText("Importing notes") })
	e.pause(600 * time.Millisecond)
	e.shot("statusbar-back")
	for i := 0; i < 4; i++ {
		e.run("f2-sample.step")
	}
	p.until(t, "progress done", 10*time.Second, tt, func() bool { return f2PlE2EStatus() == "F2 progress: done" && len(e.toastTexts()) == 0 })
}

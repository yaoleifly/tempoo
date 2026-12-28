//go:build !windows

package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// shSpec is an interactive /bin/sh with a fixed environment and no rc files.
func shSpec(t *testing.T, args ...string) Spec {
	home := t.TempDir()
	return Spec{
		File: "/bin/sh",
		Args: args,
		Cwd:  home,
		// HISTFILE: Shutdown kills without waiting, and a shell still writing
		// ~/.sh_history as it dies left t.TempDir's cleanup "directory not empty".
		Env: []string{"PATH=/bin:/usr/bin", "HOME=" + home, "HISTFILE=/dev/null", "PS1=$ ", "TERM=xterm-256color", "LANG=en_US.UTF-8"},
	}
}

type nodeLog struct {
	mu  sync.Mutex
	ops []string
}

func (l *nodeLog) node(_ context.Context, body any) (any, error) {
	o, _ := jsonx.AsObject(body)
	l.mu.Lock()
	l.ops = append(l.ops, jsonx.ToString(o.Val("op"))+":"+jsonx.ToString(o.Val("sessionId")))
	l.mu.Unlock()
	return jsonx.NewObject(), nil
}

func (l *nodeLog) has(op string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.ops {
		if x == op {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readAll(t *testing.T, p proc) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := p.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

func TestPTYSpawnOutputAndExitCode(t *testing.T) {
	p, err := startProc(shSpec(t, "-c", "printf 'hi %s\\n' \"$TERM\"; pwd; exit 3"), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan string)
	go func() { done <- readAll(t, p) }()
	if code := p.Wait(); code != 3 {
		t.Fatalf("exit code %d", code)
	}
	var out string
	select {
	case out = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("output did not end")
	}
	p.Close()
	// node-pty's termios: ONLCR turns \n into \r\n.
	if !strings.Contains(out, "hi xterm-256color\r\n") {
		t.Fatalf("output %q", out)
	}
	if err := p.Kill(); err == nil || err.Error() != "kill ESRCH" {
		t.Fatalf("kill after exit: %v", err)
	}
}

func TestPTYSignalExitIsZero(t *testing.T) {
	p, err := startProc(shSpec(t, "-c", "kill -TERM $$"), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	go readAll(t, p)
	if code := p.Wait(); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	p.Close()
}

func TestPTYSpawnFailures(t *testing.T) {
	for _, tc := range []struct {
		spec Spec
		text string
	}{
		{Spec{File: "/no/such/shell", Cwd: "/", Env: []string{"PATH=/bin"}}, "execvp(3) failed.: No such file or directory\r\n"},
		{Spec{File: "/bin/sh", Cwd: "/no/such/dir", Env: []string{"PATH=/bin"}}, "chdir(2) failed.: No such file or directory\r\n"},
		{Spec{File: "no-such-shell-xyz", Cwd: "/", Env: []string{"PATH=/bin"}}, "execvp(3) failed.: No such file or directory\r\n"},
	} {
		p, err := startProc(tc.spec, 80, 24)
		if err != nil {
			t.Fatalf("%v: node-pty spawns and the child fails: %v", tc.spec, err)
		}
		out := readAll(t, p)
		if code := p.Wait(); code != 1 {
			t.Fatalf("%v: exit %d", tc.spec, code)
		}
		want := ""
		if runtime.GOOS == "linux" {
			want = tc.text
		}
		if out != want {
			t.Fatalf("%v: output %q, want %q", tc.spec, out, want)
		}
	}
}

func TestPTYResizeAndInput(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	s, err := m.create(shSpec(t), "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !m.resize(s.id, 101, 33, nil) || s.cols != 101 || s.rows != 33 {
		t.Fatalf("resize: %v x %v", s.cols, s.rows)
	}
	if m.resize(s.id, 1, 33, nil) {
		t.Fatal("1 column accepted")
	}
	m.write(s.id, []byte("stty size; printf '%s\\n' \"中文-$((6*7))\"\n"))
	waitFor(t, "stty output", 5*time.Second, func() bool {
		sb, _ := m.scrollback(s.id)
		return strings.Contains(sb, "33 101") && strings.Contains(sb, "中文-42")
	})
	if m.write("nope", []byte("x")) {
		t.Fatal("write to a missing session")
	}
}

func TestPTYStartsAtTheClientsSize(t *testing.T) {
	has := func(want string) func(string) bool {
		return func(out string) bool { return strings.Contains(out, want) }
	}
	spec := shSpec(t, "-c", "stty size; sleep 30")
	checkCreatedAt(t, spec, `{"workspaceId":"w1","cols":101,"rows":33}`, has("33 101"), 1)
	// A client that predates the fields: 80x24, then its own size.
	checkCreatedAt(t, spec, `{"workspaceId":"w1"}`, has("24 80"), 2)
}

func TestPTYKillReachesChildren(t *testing.T) {
	nl := &nodeLog{}
	m := NewManager(nl.node)
	defer m.Shutdown()
	s, err := m.create(shSpec(t), "ws1", "th1", "n", false, true)
	if err != nil {
		t.Fatal(err)
	}
	// A foreground job: the hangup reaches the terminal's foreground group.
	m.write(s.id, []byte("sh -c 'echo CHILD=$$; exec sleep 60'\n"))
	var pid int
	waitFor(t, "child pid", 5*time.Second, func() bool {
		sb, _ := m.scrollback(s.id)
		i := strings.LastIndex(sb, "CHILD=")
		if i < 0 {
			return false
		}
		rest := sb[i+6:]
		j := strings.IndexAny(rest, "\r\n")
		if j <= 0 {
			return false
		}
		pid, _ = strconv.Atoi(rest[:j])
		return pid > 0
	})
	ok, err := m.kill(s.id)
	if !ok || err != nil {
		t.Fatalf("kill: %v %v", ok, err)
	}
	if m.get(s.id) != nil {
		t.Fatal("session still listed")
	}
	waitFor(t, "the background child to die", 5*time.Second, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	})
	waitFor(t, "Node to hear the end", 5*time.Second, func() bool { return nl.has("ended:" + s.id) })
	if !nl.has("created:"+s.id) || nl.ops[0] != "created:"+s.id {
		t.Fatalf("ops %v", nl.ops)
	}
	if ok, _ := m.kill(s.id); ok {
		t.Fatal("killed twice")
	}
}

func TestPTYExitRemovesSession(t *testing.T) {
	nl := &nodeLog{}
	m := NewManager(nl.node)
	s, err := m.create(shSpec(t), "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	m.write(s.id, []byte("exit 5\n"))
	waitFor(t, "exit", 5*time.Second, func() bool { return m.get(s.id) == nil && nl.has("ended:"+s.id) })
}

func TestExecAndWait(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	id, err := m.agentSession(shSpec(t), "ws1", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := m.agentSession(shSpec(t), "ws1", nil, false); again != id {
		t.Fatal("agent session not reused")
	}
	if s := m.get(id); s.name != "agent" {
		t.Fatalf("name %v", s.name)
	}
	r, ok := m.execAndWait(id, "printf 'a\\nb\\n'; false", nil)
	if !ok || r.output != "a\nb" || r.exitCode != float64(1) || r.timedOut {
		t.Fatalf("exec: %+v", r)
	}
	r, _ = m.execAndWait(id, "printf 'x\\n'", nil)
	if r.output != "x" || r.exitCode != float64(0) {
		t.Fatalf("exec 2: %+v", r)
	}
	ms := 300.0
	start := time.Now()
	r, _ = m.execAndWait(id, "echo started; sleep 3", &ms)
	if !r.timedOut || r.exitCode != nil || time.Since(start) > 2*time.Second || !strings.Contains(r.output, "started") {
		t.Fatalf("timeout: %+v after %v", r, time.Since(start))
	}
	// A delay setTimeout cannot take is 1 ms.
	bad := -5.0
	r, _ = m.execAndWait(id, "sleep 1", &bad)
	if !r.timedOut {
		t.Fatalf("bad delay: %+v", r)
	}
	if _, ok := m.execAndWait("nope", "true", nil); ok {
		t.Fatal("exec in a missing session")
	}
	readable := readableOutput(func() string { s, _ := m.scrollback(id); return s }())
	if strings.Contains(readable, "__ALMA_") {
		t.Fatalf("markers in readable output: %q", readable)
	}
}

func TestScrollbackCapThroughPTY(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	s, err := m.create(shSpec(t), "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	m.write(s.id, []byte("i=0; while [ $i -lt 1500 ]; do printf '%0100d\\n' $i; i=$((i+1)); done; echo DONE\n"))
	waitFor(t, "output", 20*time.Second, func() bool {
		sb, _ := m.scrollback(s.id)
		return strings.HasSuffix(strings.TrimRight(sb, "$ "), "\nDONE\r\n") // not the echoed command line
	})
	m.mu.Lock()
	units := s.sb.units
	m.mu.Unlock()
	if units != scrollbackMax {
		t.Fatalf("scrollback %d units", units)
	}
}

// TestWSFrames drives /ws/terminal/<id> end to end: the grid, the replay,
// input, resize (smallest client wins), exit, and an unknown session.
func TestWSFrames(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	h := &WS{M: m, WaitReady: func(context.Context) error { return nil }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RequestURI = r.URL.RequestURI()
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	base := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	c, _, err := websocket.Dial(ctx, base+"/ws/terminal/missing", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil || string(msg) != `{"type":"error","error":"Terminal session not found"}` {
		t.Fatalf("missing: %s %v", msg, err)
	}
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != -1 && websocket.CloseStatus(err) != websocket.StatusNoStatusRcvd {
		t.Fatalf("close: %v", err)
	}

	s, err := m.create(shSpec(t), "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	m.write(s.id, []byte("echo READY\n"))
	waitFor(t, "READY", 5*time.Second, func() bool { sb, _ := m.scrollback(s.id); return strings.Count(sb, "READY") >= 2 })

	frames := func(c *websocket.Conn, until func(map[string]any) bool) []map[string]any {
		var out []map[string]any
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				t.Fatalf("read: %v (after %v)", err, out)
			}
			var f map[string]any
			_ = json.Unmarshal(b, &f)
			out = append(out, f)
			if until(f) {
				return out
			}
		}
	}
	a, _, err := websocket.Dial(ctx, base+"/ws/terminal/"+s.id, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := frames(a, func(f map[string]any) bool { return f["type"] == "terminal_output" })
	if got[0]["type"] != "terminal_resize" || got[0]["cols"] != float64(80) || got[0]["rows"] != float64(24) ||
		!strings.Contains(got[1]["data"].(string), "READY") {
		t.Fatalf("opening frames %v", got)
	}
	send := func(c *websocket.Conn, v string) {
		if err := c.Write(ctx, websocket.MessageText, []byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	send(a, `{"type":"resize","cols":120,"rows":40}`)
	frames(a, func(f map[string]any) bool { return f["type"] == "terminal_resize" && f["cols"] == float64(120) })
	b, _, err := websocket.Dial(ctx, base+"/ws/terminal/"+s.id, nil)
	if err != nil {
		t.Fatal(err)
	}
	frames(b, func(f map[string]any) bool { return f["type"] == "terminal_output" })
	send(b, `{"type":"resize","cols":100,"rows":50}`)
	// The smaller grid wins for both: 100 x 40.
	frames(a, func(f map[string]any) bool {
		return f["type"] == "terminal_resize" && f["cols"] == float64(100) && f["rows"] == float64(40)
	})
	b.Close(websocket.StatusNormalClosure, "")
	frames(a, func(f map[string]any) bool {
		return f["type"] == "terminal_resize" && f["cols"] == float64(120) && f["rows"] == float64(40)
	})

	send(a, `not json`)
	send(a, `{"type":"input","data":"stty size; exit 4\n"}`)
	var all []map[string]any
	all = frames(a, func(f map[string]any) bool { return f["type"] == "terminal_exit" })
	if all[len(all)-1]["exitCode"] != float64(4) {
		t.Fatalf("exit %v", all[len(all)-1])
	}
	var text strings.Builder
	for _, f := range all {
		if f["type"] == "terminal_output" {
			text.WriteString(f["data"].(string))
		}
	}
	if !strings.Contains(text.String(), "40 120") {
		t.Fatalf("stty: %q", text.String())
	}
	a.Close(websocket.StatusNormalClosure, "")
}

func TestMain(m *testing.M) {
	// The children inherit nothing from the test's own terminal.
	os.Unsetenv("ENV")
	os.Exit(m.Run())
}

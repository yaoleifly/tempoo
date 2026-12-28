package fswatch

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestIsUNCPath(t *testing.T) {
	cases := map[string]bool{
		`\\wsl.localhost\Ubuntu\home\ray\repo`:  true,
		`\\WSL.LOCALHOST\Ubuntu-24.04\home\ray`: true,
		`//wsl.localhost/Ubuntu/home/ray/repo`:  true,
		`\\wsl$\Ubuntu\home\ray\repo`:           true,
		`//wsl$/Ubuntu/home/ray/repo`:           true,
		`\\?\UNC\wsl.localhost\Ubuntu\home\ray`: true,
		`\\fileserver\share\project`:            true,
		`\\192.168.1.10\code\alma`:              true,
		`C:\Users\ray\repo`:                     false,
		`\\?\C:\Users\ray\repo`:                 false,
		`\\.\PIPE\docker_engine`:                false,
		`/Users/ray/repo`:                       false,
		`//tmp/repo`:                            false,
		``:                                      false,
		`\\`:                                    false,
		`\\serveronly`:                          false,
	}
	for p, want := range cases {
		if got := IsUNCPath(p); got != want {
			t.Errorf("IsUNCPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestManagerSkipsUNCPath(t *testing.T) {
	f := &fakeTree{}
	m := testManager(f)
	s1, s2 := make(sink, 4), make(sink, 4)

	sub1 := m.Start("wsl-1", `\\wsl.localhost\Ubuntu\home\ray\big-repo`, s1.fn)
	sub2 := m.Start("wsl-1", `\\wsl.localhost\Ubuntu\home\ray\big-repo`, s2.fn)
	sub3 := m.Start("wsl-2", `\\wsl$\Ubuntu\home\ray\big-repo`, s1.fn)

	if starts, _ := f.counts(); starts != 0 {
		t.Fatalf("Watch invoked %d times for UNC paths, want 0", starts)
	}
	if m.Watching("wsl-1") || m.Watching("wsl-2") {
		t.Fatalf("UNC workspaces should not report Watching=true")
	}

	m.Remove("wsl-1", sub1)
	m.Remove("wsl-1", sub2)
	m.Remove("wsl-2", sub3)
}

func TestManagerDisablesOnUnsupportedWatchErr(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"ReadDirectoryChangesW Incorrect function", &os.SyscallError{Syscall: "ReadDirectoryChangesW", Err: errors.New("Incorrect function.")}},
		{"ENOSYS", &os.SyscallError{Syscall: "watch", Err: syscall.ENOSYS}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeTree{}
			m := testManager(f)
			root := t.TempDir()
			s := make(sink, 4)
			sub1 := m.Start("w", root, s.fn)
			if !m.Watching("w") {
				t.Fatal("expected watcher to start")
			}

			f.onErr(tc.err)
			deadline := time.Now().Add(5 * time.Second)
			for m.Watching("w") && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if m.Watching("w") {
				t.Fatalf("still watching after %v", tc.err)
			}
			deadline = time.Now().Add(5 * time.Second)
			for {
				_, closed := f.counts()
				if closed == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("closer not closed after %v", tc.err)
				}
				time.Sleep(5 * time.Millisecond)
			}

			// Additional subscribers must not retry the failed watcher.
			sub2 := m.Start("w", root, s.fn)
			if starts, _ := f.counts(); starts != 1 {
				t.Fatalf("restarted after unsupported error: starts=%d, want 1", starts)
			}
			m.Remove("w", sub1)
			m.Remove("w", sub2)
		})
	}
}

func TestShouldIgnore(t *testing.T) {
	for p, want := range map[string]bool{
		"a.txt": false, "src/a.ts": false, "": false, "outputs/x": false, "dist2/x": false,
		".git": true, ".git/HEAD": true, "a/.env": true, "node_modules/x/y": true, `a\node_modules\b`: true,
		"dist": true, "build/x": true, "coverage": true, "vendor/a": true, "__pycache__/a": true,
		"venv": true, "target/debug": true, "out/x": true, "a//b": false,
	} {
		if got := ShouldIgnore(p); got != want {
			t.Errorf("ShouldIgnore(%q) = %v, want %v", p, got, want)
		}
	}
}

// fakeTree is a WatchFunc whose events the test sends.
type fakeTree struct {
	mu      sync.Mutex
	starts  int
	fail    error
	l       Listener
	onErr   func(error)
	closed  int
	started chan struct{}
}

func (f *fakeTree) watch(root string, l Listener, onErr func(error)) (io.Closer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	if f.fail != nil {
		return nil, f.fail
	}
	f.l, f.onErr = l, onErr
	return closerFunc(func() error {
		f.mu.Lock()
		f.closed++
		f.mu.Unlock()
		return nil
	}), nil
}

func (f *fakeTree) send(eventType, name string) {
	f.mu.Lock()
	l := f.l
	f.mu.Unlock()
	l(eventType, name)
}

func (f *fakeTree) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.closed
}

type closerFunc func() error

func (c closerFunc) Close() error { return c() }

type sink chan Event

func (s sink) fn(ev Event) { s <- ev }

func (s sink) next(t *testing.T) Event {
	t.Helper()
	select {
	case ev := <-s:
		return ev
	case <-time.After(10 * time.Second):
		t.Fatal("no event")
		return Event{}
	}
}

func (s sink) none(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case ev := <-s:
		t.Fatalf("unexpected event %+v", ev)
	case <-time.After(d):
	}
}

func testManager(f *fakeTree) *Manager {
	return &Manager{Watch: f.watch, Debounce: 100 * time.Millisecond, Quiet: 150 * time.Millisecond,
		MaxWait: 600 * time.Millisecond, PendingCap: 5}
}

func TestManagerClassifiesAndDebounces(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := &fakeTree{}
	m := testManager(f)
	var dirty int
	var dmu sync.Mutex
	m.OnDirty = func(p string) {
		if p != root {
			t.Errorf("dirty %q", p)
		}
		dmu.Lock()
		dirty++
		dmu.Unlock()
	}
	s := make(sink, 16)
	sub := m.Start("w", root, s.fn)

	// Ignored paths: nothing, and the tree is not dirty.
	f.send(EventChange, "node_modules/x.js")
	f.send(EventRename, `.git\index`)
	// Three events for a.txt: one, with the last type.
	f.send(EventRename, "a.txt")
	f.send(EventRename, "a.txt")
	f.send(EventChange, "a.txt")
	if ev := s.next(t); ev.Type != "change" || ev.Path != "a.txt" || len(ev.Timestamp) != 24 {
		t.Fatalf("got %+v", ev)
	}
	f.send(EventRename, "a.txt")
	if ev := s.next(t); ev.Type != "add" {
		t.Fatalf("rename of a file that is there: %+v", ev)
	}
	f.send(EventRename, "d")
	if ev := s.next(t); ev.Type != "addDir" || ev.Path != "d" {
		t.Fatalf("rename of a folder: %+v", ev)
	}
	f.send(EventChange, `d\gone.txt`)
	if ev := s.next(t); ev.Type != "unlink" || ev.Path != "d/gone.txt" {
		t.Fatalf("a path that is not there: %+v", ev)
	}
	// Paths come out in the order their last event came.
	f.send(EventChange, "a.txt")
	f.send(EventChange, "d")
	f.send(EventChange, "a.txt")
	if a, b := s.next(t), s.next(t); a.Path != "d" || b.Path != "a.txt" {
		t.Fatalf("order: %+v %+v", a, b)
	}
	s.none(t, 100*time.Millisecond)
	dmu.Lock()
	if dirty != 9 {
		t.Errorf("dirty marks = %d, want 9", dirty)
	}
	dmu.Unlock()
	m.Remove("w", sub)
}

func TestManagerFlood(t *testing.T) {
	f := &fakeTree{}
	m := testManager(f)
	s := make(sink, 64)
	sub := m.Start("w", t.TempDir(), s.fn)
	for i := range 40 {
		f.send(EventRename, fmt.Sprintf("f%d", i))
	}
	if ev := s.next(t); ev.Type != "change" || ev.Path != "" {
		t.Fatalf("flood: %+v", ev)
	}
	s.none(t, 200*time.Millisecond)
	// Settled: per-path again.
	f.send(EventRename, "after")
	if ev := s.next(t); ev.Path != "after" || ev.Type != "unlink" {
		t.Fatalf("after the flood: %+v", ev)
	}

	// Events that never stop: the coarse refresh still comes, MaxWait
	// after the flood began (plus one quiet period).
	for i := range 5 {
		f.send(EventRename, fmt.Sprintf("g%d", i))
	}
	start := time.Now()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				f.send(EventChange, fmt.Sprintf("h%d", i))
			}
		}
	}()
	ev := s.next(t)
	close(stop)
	wg.Wait()
	if ev.Path != "" || time.Since(start) > 3*time.Second {
		t.Fatalf("flood under constant events: %+v after %s", ev, time.Since(start))
	}
	m.Remove("w", sub)
}

func TestManagerTeardown(t *testing.T) {
	f := &fakeTree{}
	m := testManager(f)
	root := t.TempDir()
	s1, s2 := make(sink, 8), make(sink, 8)
	a := m.Start("w", root, s1.fn)
	b := m.Start("w", "/elsewhere", s2.fn)
	if starts, _ := f.counts(); starts != 1 || !m.Watching("w") {
		t.Fatalf("one watcher per workspace: starts=%d", starts)
	}
	f.send(EventChange, "x")
	if e1, e2 := s1.next(t), s2.next(t); e1 != e2 {
		t.Fatalf("both callbacks: %+v %+v", e1, e2)
	}
	m.Remove("w", a)
	if _, closed := f.counts(); closed != 0 || !m.Watching("w") {
		t.Fatal("closed with a callback left")
	}
	f.send(EventChange, "y")
	s2.next(t)
	s1.none(t, 80*time.Millisecond)
	m.Remove("w", b)
	if _, closed := f.counts(); closed != 1 || m.Watching("w") {
		t.Fatal("not closed after the last callback")
	}
	m.Remove("w", b) // twice: nothing

	// A watcher that fails to start is not retried until the workspace's
	// callbacks are all gone.
	f.fail = syscall.ENOENT
	c := m.Start("v", root, s1.fn)
	d := m.Start("v", root, s1.fn)
	if starts, _ := f.counts(); starts != 2 || m.Watching("v") {
		t.Fatalf("starts=%d", starts)
	}
	m.Remove("v", c)
	m.Remove("v", d)
	f.fail = nil
	e := m.Start("v", root, s1.fn)
	if starts, _ := f.counts(); starts != 3 || !m.Watching("v") {
		t.Fatalf("not retried: starts=%d", starts)
	}

	// EMFILE closes the watcher and keeps it off.
	f.onErr(&os.SyscallError{Syscall: "watch", Err: syscall.EMFILE})
	deadline := time.Now().Add(5 * time.Second)
	for m.Watching("v") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if m.Watching("v") {
		t.Fatal("still watching after EMFILE")
	}
	g := m.Start("v", root, s1.fn)
	if starts, _ := f.counts(); starts != 3 {
		t.Fatalf("restarted after EMFILE: starts=%d", starts)
	}
	m.Remove("v", e)
	m.Remove("v", g)
}

// TestWatchTree runs the platform watcher under the manager: the frames
// the /ws/workspace contract test records, on this OS.
func TestWatchTree(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "seen.txt"), "seen")
	write(filepath.Join(root, "sub", "inner.txt"), "inner")
	write(filepath.Join(root, "gone.txt"), "bye")
	write(filepath.Join(root, "node_modules", "dep.js"), "x")
	// The cap is set low: at Node's 500 the flood below needs 5000 files a
	// second, and on a slower disk each file is rightly sent on its own.
	m := &Manager{PendingCap: 50}
	s := make(sink, 4096)
	sub := m.Start("w", root, s.fn)
	defer m.Remove("w", sub)
	if !m.Watching("w") {
		t.Fatal("not watching")
	}
	// Wait for a specific event, skipping what an OS may still hand over
	// from before the watch (FSEvents does).
	expect := func(what string, want ...Event) {
		t.Helper()
		deadline := time.After(15 * time.Second)
		for {
			select {
			case ev := <-s:
				for _, w := range want {
					if ev.Type == w.Type && ev.Path == w.Path {
						return
					}
				}
				t.Logf("%s: skipping %+v", what, ev)
			case <-deadline:
				t.Fatalf("%s: no %+v", what, want)
			}
		}
	}
	renameIn := func(name string) {
		write(filepath.Join(outside, name), "in")
		if err := os.Rename(filepath.Join(outside, name), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "node_modules", "dep.js"), "changed")
	renameIn("added.txt")
	expect("rename in", Event{Type: "add", Path: "added.txt"})
	for i := range 3 {
		write(filepath.Join(root, "seen.txt"), fmt.Sprint("seen ", i))
	}
	expect("modify", Event{Type: "change", Path: "seen.txt"})
	write(filepath.Join(root, "sub", "inner.txt"), "changed")
	expect("modify nested", Event{Type: "change", Path: "sub/inner.txt"})
	if err := os.Mkdir(filepath.Join(root, "newdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	expect("mkdir", Event{Type: "addDir", Path: "newdir"})
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	expect("delete", Event{Type: "unlink", Path: "gone.txt"})
	// A file made in the new folder is seen: the folder is watched.
	renameIn("moved.txt")
	expect("rename in again", Event{Type: "add", Path: "moved.txt"})
	if err := os.Rename(filepath.Join(root, "moved.txt"), filepath.Join(root, "newdir", "moved.txt")); err != nil {
		t.Fatal(err)
	}
	expect("into the new folder", Event{Type: "add", Path: "newdir/moved.txt"})
	for i := range 1200 {
		write(filepath.Join(root, "newdir", fmt.Sprintf("f%04d.txt", i)), "")
	}
	expect("flood", Event{Type: "change", Path: ""})
	for {
		select {
		case ev := <-s:
			if ev.Path != "" && len(ev.Path) > 4 && ev.Path[:4] == "node" {
				t.Fatalf("ignored path sent: %+v", ev)
			}
			continue
		default:
		}
		break
	}
}

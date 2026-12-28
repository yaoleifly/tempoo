package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// What is at a path on this computer, asked while the window is drawn: a
// reply's file links, the files a chat hands over. A disk mostly answers in
// microseconds, but not always: macOS asks its automounter about each
// /home/… path (14 ms a time, and an agent working on a server names dozens),
// and a network drive that is gone answers after seconds. The window waits
// only a moment (pathPatience); an answer that comes later is drawn then.

type pathKind uint8

const (
	pathNone pathKind = iota
	pathFile
	pathFolder
)

const (
	pathPatienceDraw  = 4 * time.Millisecond
	pathPatienceClick = 800 * time.Millisecond
	// pathRetry is how long a path that named nothing is not asked about
	// again: the agent may be about to write it.
	pathRetry     = 5 * time.Second
	pathRetrySlow = 30 * time.Second
	pathsMax      = 4096
	// pathDrawWait gathers the files found late into one more draw.
	pathDrawWait = 100 * time.Millisecond
)

var (
	pathPatience   atomic.Int64 // how long one question may keep the window
	pathClickUntil atomic.Int64 // while a click waits: when it stops waiting (pathsPatient)
	// pathLateFinds counts the files found after the window had gone on
	// without them; what was worked out before is worked out again.
	pathLateFinds atomic.Uint64
	pathLateFound atomic.Pointer[func()] // draws again (App.watchLatePaths)

	pathStat = func(path string) pathKind { // tests replace it
		fi, err := os.Stat(path)
		switch {
		case err != nil:
			return pathNone
		case fi.IsDir():
			return pathFolder
		}
		return pathFile
	}

	paths = pathBook{seen: map[string]*pathSeen{}, slow: map[string]*pathQueue{}}
)

func init() { pathPatience.Store(int64(pathPatienceDraw)) }

type pathSeen struct {
	kind   pathKind
	at     time.Time
	retry  time.Duration
	asking bool
	late   bool // the window went on without the answer
}

// pathBook is what each path was, and the places that answer slowly.
type pathBook struct {
	mu   sync.Mutex
	seen map[string]*pathSeen
	slow map[string]*pathQueue
}

// pathQueue is the questions waiting at a slow place, asked one at a time:
// each holds a thread until the disk answers.
type pathQueue struct {
	wait    []string
	running bool
}

// pathIs is whether path is a want on this computer. What was found stays
// found; anything else is asked again after a few seconds.
func pathIs(path string, want pathKind) bool {
	patience, click := pathWait()
	if !click && pathForeign(path) {
		return false
	}
	return paths.is(path, want, patience, click)
}

// pathWait is how long the window waits for an answer now, and whether that
// is for a click.
func pathWait() (patience time.Duration, click bool) {
	patience = time.Duration(pathPatience.Load())
	if until := pathClickUntil.Load(); until != 0 {
		if left := time.Until(time.Unix(0, until)); left > patience {
			return left, true
		}
	}
	return patience, false
}

func (b *pathBook) is(path string, want pathKind, patience time.Duration, click bool) bool {
	b.mu.Lock()
	e := b.seen[path]
	if e != nil {
		if e.kind == want {
			b.mu.Unlock()
			return true
		}
		if !e.asking && time.Since(e.at) < e.retry {
			b.mu.Unlock()
			return false
		}
	}
	if e != nil && e.asking && !click {
		b.mu.Unlock()
		return false
	}
	if e == nil {
		if len(b.seen) >= pathsMax {
			for k, o := range b.seen {
				if !o.asking {
					delete(b.seen, k)
				}
			}
		}
		e = &pathSeen{}
		b.seen[path] = e
	}
	root := pathRoot(path)
	q := b.slow[root]
	e.asking = true
	if q != nil && !click {
		e.late = true
		q.wait = append(q.wait, path)
		if !q.running {
			q.running = true
			go b.work(root, q)
		}
		b.mu.Unlock()
		return false
	}
	b.mu.Unlock()

	done := make(chan struct{})
	go func() {
		b.ask(path, e, root)
		close(done)
	}()
	t := time.NewTimer(patience)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if e.asking {
		e.late = true
		if b.slow[root] == nil {
			b.slow[root] = &pathQueue{}
		}
		return false
	}
	return e.kind == want
}

// ask puts the disk's answer about path into e.
func (b *pathBook) ask(path string, e *pathSeen, root string) {
	start := time.Now()
	kind := pathStat(path)
	quick := time.Since(start) < pathPatienceDraw
	b.mu.Lock()
	late := e.late && kind != pathNone && kind != e.kind
	e.kind, e.at, e.retry, e.asking, e.late = kind, time.Now(), pathRetry, false, false
	if quick {
		delete(b.slow, root) // the place answers at once again
	} else {
		e.retry = pathRetrySlow
	}
	b.mu.Unlock()
	if late {
		pathFoundLate()
	}
}

var pathDrawing atomic.Bool

// pathFoundLate has what was worked out without a file worked out again.
func pathFoundLate() {
	if !pathDrawing.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(pathDrawWait, func() {
		pathDrawing.Store(false)
		pathLateFinds.Add(1)
		if draw := pathLateFound.Load(); draw != nil {
			(*draw)()
		}
	})
}

// work asks what waits at root, one path after another.
func (b *pathBook) work(root string, q *pathQueue) {
	for {
		b.mu.Lock()
		if len(q.wait) == 0 {
			q.running = false
			b.mu.Unlock()
			return
		}
		path := q.wait[0]
		q.wait = q.wait[1:]
		e := b.seen[path]
		b.mu.Unlock()
		if e != nil {
			b.ask(path, e, root)
		}
	}
}

// pathAsk runs ask, which reads something about path from its disk, away
// from the window, and waits for it as pathIs does; false when the window
// goes on without it.
func pathAsk(path string, ask func()) bool {
	patience, click := pathWait()
	root := pathRoot(path)
	paths.mu.Lock()
	slow := paths.slow[root] != nil
	paths.mu.Unlock()
	done := make(chan struct{})
	go func() {
		ask()
		close(done)
	}()
	if slow && !click {
		return false
	}
	t := time.NewTimer(patience)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}

// pathRoot is the place path is at, as far as its speed goes: a Windows
// drive or share, a volume, the first folder of any other path.
func pathRoot(path string) string {
	if v := filepath.VolumeName(path); v != "" {
		return strings.ToLower(v)
	}
	parts := strings.SplitN(strings.TrimPrefix(filepath.ToSlash(path), "/"), "/", 3)
	switch {
	case len(parts) > 1 && (parts[0] == "Volumes" || parts[0] == "mnt" || parts[0] == "media" || parts[0] == "net"):
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// pathGitRoot finds the root of the git checkout dir is in, "" when dir is
// that root or in none.
func pathGitRoot(dir string) string {
	for d, i := filepath.Clean(dir), 0; i < 64; i++ {
		if pathStat(filepath.Join(d, ".git")) != pathNone {
			if d != filepath.Clean(dir) {
				return d
			}
			return ""
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	return ""
}

// pathsPatient is for a click, which must not be told that a file is not
// there only because its disk is slow: until the returned func runs, a
// questions may wait longer, pathPatienceClick together (UI thread).
func pathsPatient() func() {
	if pathClickUntil.Load() != 0 { // within another click's
		return func() {}
	}
	pathClickUntil.Store(time.Now().Add(pathPatienceClick).UnixNano())
	return func() { pathClickUntil.Store(0) }
}

// On Windows a path can name another computer (\\server\share\…), and only
// asking whether a file is there signs in to it with the user's account. A
// reply is not the user: a server it names is asked only when it is one the
// user works on (a folder of theirs is there), or when they click.

var (
	pathShares  = runtime.GOOS == "windows" // tests replace it
	pathServers sync.Map                    // the servers the user's folders are on
)

// pathServer is the other computer path is on, "" for one on this one.
func pathServer(path string) string {
	if !pathShares || len(path) < 3 {
		return ""
	}
	p := strings.ReplaceAll(path, `\`, "/")
	if !strings.HasPrefix(p, "//") {
		return ""
	}
	host, _, _ := strings.Cut(strings.TrimLeft(p, "/"), "/")
	switch host = strings.ToLower(host); host {
	case "wsl$", "wsl.localhost": // this computer's Linux
		return ""
	}
	return host
}

// pathKnow remembers the server a folder of the user's is on.
func pathKnow(dir string) {
	if s := pathServer(dir); s != "" {
		pathServers.Store(s, true)
	}
}

func pathForeign(path string) bool {
	s := pathServer(path)
	if s == "" {
		return false
	}
	_, known := pathServers.Load(s)
	return !known
}

// watchLatePaths has a file found late drawn (the first window: the main one).
func (a *App) watchLatePaths() {
	draw := func() { a.update(func() {}) }
	pathLateFound.CompareAndSwap(nil, &draw)
}

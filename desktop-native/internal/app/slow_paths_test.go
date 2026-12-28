package app

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Under a loaded machine a real file may take longer than a frame's wait: the
// other tests wait for the disk.
func init() { pathPatience.Store(int64(5 * time.Second)) }

// slowDisk stands in for the disk, with the window's own patience.
func slowDisk(t *testing.T, stat func(path string) pathKind) {
	t.Helper()
	oldStat, oldPatience := pathStat, pathPatience.Load()
	clean := func() {
		paths.mu.Lock()
		paths.seen, paths.slow = map[string]*pathSeen{}, map[string]*pathQueue{}
		paths.mu.Unlock()
	}
	clean()
	var mu sync.RWMutex
	cur := stat
	pathStat = func(p string) pathKind {
		mu.RLock()
		f := cur
		mu.RUnlock()
		return f(p)
	}
	pathPatience.Store(int64(pathPatienceDraw))
	t.Cleanup(func() {
		mu.Lock()
		cur = func(string) pathKind { return pathNone }
		mu.Unlock()
		pathPatience.Store(oldPatience)
		for i := 0; i < 500; i++ { // what still waits is done before the disk is put back
			paths.mu.Lock()
			busy := false
			for _, e := range paths.seen {
				busy = busy || e.asking
			}
			for _, q := range paths.slow {
				busy = busy || q.running
			}
			paths.mu.Unlock()
			if !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		clean()
		pathStat = oldStat
	})
}

func slowUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// An agent at work on a server names its files; here macOS takes 14 ms over
// each /home/… path (X: @Ecc1esia_).
func TestSlowPathsAreLinkedLater(t *testing.T) {
	var asked, at, most atomic.Int64
	slowDisk(t, func(p string) pathKind {
		if !strings.HasPrefix(p, "/home/") {
			return pathNone
		}
		asked.Add(1)
		if n := at.Add(1); n > most.Load() {
			most.Store(n)
		}
		time.Sleep(14 * time.Millisecond)
		at.Add(-1)
		if p == "/home/me/proj/f7.go" {
			return pathFile
		}
		return pathNone
	})
	var b strings.Builder
	b.WriteString("Changed:\n\n")
	for i := range 40 {
		fmt.Fprintf(&b, "- `/home/me/proj/f%d.go`\n", i)
	}
	dirs := []string{"/w"}
	start := time.Now()
	out := hdcReplyLinkedIn(b.String(), dirs, "/Users/me")
	took := time.Since(start)
	if n := asked.Load(); took > 40*14*time.Millisecond/2 {
		t.Fatalf("one draw waited %v for the disk (%d asked)", took, n)
	}
	if strings.Contains(out, "f7.go`](") {
		t.Fatal("linked before the disk answered")
	}
	finds := pathLateFinds.Load()
	slowUntil(t, "the file found late was never told of", func() bool { return pathLateFinds.Load() != finds })
	out = hdcReplyLinkedIn(b.String(), dirs, "/Users/me")
	if !strings.Contains(out, "f7.go`](") {
		t.Fatalf("no link to the file found late:\n%s", out)
	}
	if n := most.Load(); n > 2 {
		t.Errorf("%d questions at a time at a slow place", n)
	}
}

// A network drive that is gone answers nobody: the window goes on, few
// threads wait, and other disks are asked as before.
func TestSlowPathsGoneDrive(t *testing.T) {
	gone := make(chan struct{})
	var at atomic.Int64
	slowDisk(t, func(p string) pathKind {
		if strings.HasPrefix(p, "/Volumes/gone/") {
			at.Add(1)
			<-gone
			return pathNone
		}
		if strings.HasPrefix(p, "/Volumes/here/") {
			return pathFile
		}
		return pathNone
	})
	t.Cleanup(func() { close(gone) }) // before slowDisk's own
	start := time.Now()
	for i := range 200 {
		if hdcIsFile(fmt.Sprintf("/Volumes/gone/f%d", i)) || fileLinkIsDir(fmt.Sprintf("/Volumes/gone/d%d", i)) {
			t.Fatal("found on a drive that is gone")
		}
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("400 questions at a drive that is gone took %v", took)
	}
	if n := at.Load(); n > 2 {
		t.Errorf("%d threads wait for the drive", n)
	}
	slowUntil(t, "another drive is not asked", func() bool { return hdcIsFile("/Volumes/here/a") })
}

// A click waits longer than a draw, and not once for each folder it looks in.
func TestSlowPathsClickWaits(t *testing.T) {
	slowDisk(t, func(p string) pathKind {
		time.Sleep(60 * time.Millisecond)
		if p == "/w/a.go" {
			return pathFile
		}
		return pathNone
	})
	if hdcIsFile("/w/a.go") {
		t.Fatal("a draw waited")
	}
	done := pathsPatient()
	ok := hdcIsFile("/w/a.go")
	done()
	if !ok {
		t.Error("a click was told the file is not there")
	}
	if pathClickUntil.Load() != 0 {
		t.Error("still patient after the click")
	}
}

// A file that went away or came is seen again after the retry.
func TestSlowPathsAskAgain(t *testing.T) {
	var there atomic.Bool
	slowDisk(t, func(string) pathKind {
		if there.Load() {
			return pathFile
		}
		return pathNone
	})
	slowUntil(t, "never asked", func() bool {
		hdcIsFile("/w/new.go")
		paths.mu.Lock()
		defer paths.mu.Unlock()
		e := paths.seen["/w/new.go"]
		return e != nil && !e.asking
	})
	there.Store(true)
	if hdcIsFile("/w/new.go") {
		t.Fatal("asked again at once")
	}
	paths.mu.Lock()
	paths.seen["/w/new.go"].at = time.Now().Add(-time.Minute)
	paths.mu.Unlock()
	slowUntil(t, "a file written since is not found", func() bool { return hdcIsFile("/w/new.go") })
}

// A reply that names a file on a server the user has nothing to do with does
// not make this computer sign in to it.
func TestPathsOfOtherComputersAreNotAsked(t *testing.T) {
	old := pathShares
	pathShares = true
	defer func() { pathShares = old }()
	var mu sync.Mutex
	asked := map[string]bool{}
	slowDisk(t, func(p string) pathKind {
		mu.Lock()
		defer mu.Unlock()
		asked[p] = true
		return pathFile
	})
	for _, p := range []string{`\\evil\share\a.png`, `//evil/share/a.png`, `\/evil\share\a.png`} {
		if hdcIsFile(p) || fileLinkIsDir(p) || hdcFileVer(p) != 0 {
			t.Errorf("%s was asked about", p)
		}
	}
	if len(asked) != 0 {
		t.Fatalf("asked %v", asked)
	}
	fileLinkPlaces(`\\NAS\work\app`, nil)
	defer pathServers.Delete("nas")
	for _, p := range []string{`\\nas\docs\a.md`, `\\wsl$\Ubuntu\home\me\a.md`, `\\wsl.localhost\Ubuntu\home\me\b.md`, `C:\w\a.md`, `/w/a.md`} {
		slowUntil(t, p+" is not asked about", func() bool { return hdcIsFile(p) })
	}
	done := pathsPatient()
	defer done()
	if !hdcIsFile(`\\other\share\a.md`) {
		t.Error("a click on a path of another computer is refused")
	}
}

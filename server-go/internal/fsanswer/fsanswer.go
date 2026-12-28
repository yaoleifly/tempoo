// Package fsanswer tells a folder that can be read from one whose reads
// never return.
//
// macOS guards some places: Documents, Desktop, Downloads, iCloud Drive,
// other disks. The first open in one asks the user, and that open does not
// return until somebody answers. Alma's server runs in the background, so on
// a locked Mac used from a phone nobody sees the question. Every chat that
// needed the folder, or a skill linked into it, then waited for ever
// (postmortem 691, #584, #585).
//
// The open is tried once off to the side, with a time limit. One that does
// not return keeps one thread, and the folder counts as silent until it does:
// nobody else waits for it, and once the question is answered, whichever way,
// the folder is read as usual.
package fsanswer

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ErrSilent is a folder whose reads don't return.
var ErrSilent = errors.New("macOS is waiting for permission to open this folder")

const (
	// fresh is how long an answer counts: a disk can go away, and a try costs
	// some 30 µs.
	fresh = 10 * time.Second
	// known is the wait for a folder beside one that is silent already: an
	// open that asks nobody takes well under a millisecond.
	known = 100 * time.Millisecond
	// most is how many opens may be stuck at once in one guarded place, each
	// a thread of the system's.
	most = 8
)

type try struct {
	done chan struct{} // closed once the open returned
	at   time.Time     // when it did
	late bool          // somebody waited the full time for it
}

type guard struct {
	mu    sync.Mutex
	tries map[string]*try // by real path
	// open is one read of the folder; its error is an answer too.
	open func(path string)
	// places are the guarded folders of this machine.
	places func() []string
}

var std = &guard{open: read, places: guarded}

func read(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	_, _ = f.Readdirnames(1)
	_ = f.Close()
}

// guarded are the places macOS asks about; none on other systems.
var guarded = sync.OnceValue(func() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	out := []string{"/Volumes"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if real, err := filepath.EvalSymlinks(home); err == nil {
			home = real
		}
		for _, d := range []string{"Documents", "Desktop", "Downloads", "Library/Mobile Documents", "Library/CloudStorage"} {
			out = append(out, filepath.Join(home, d))
		}
	}
	return out
})

// Answers reports whether reads of path return: true at once for one outside
// the guarded places, else once an open of it returned (allowed or refused),
// false when none did within wait.
func Answers(path string, wait time.Duration) bool { return std.answers(path, wait) }

// Check is Answers as an error: nil or ErrSilent.
func Check(path string, wait time.Duration) error {
	if Answers(path, wait) {
		return nil
	}
	return ErrSilent
}

// Silence is for tests: reads under place don't return until restore is
// called, whatever the system.
func Silence(place string) (restore func()) {
	real, err := filepath.EvalSymlinks(place)
	if err != nil {
		real = place
	}
	never, old := make(chan struct{}), std
	std = &guard{open: func(string) { <-never }, places: func() []string { return []string{real} }}
	return func() { std = old; close(never) }
}

// place is the guarded folder real is in, "" when in none.
func (g *guard) place(real string) string {
	for _, p := range g.places() {
		if len(real) >= len(p) && strings.EqualFold(real[:len(p)], p) && (len(real) == len(p) || real[len(p)] == '/') {
			return p
		}
	}
	return ""
}

func (g *guard) answers(path string, wait time.Duration) bool {
	if len(g.places()) == 0 || path == "" {
		return true
	}
	// Links are read without opening what they point to: this never waits.
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true // the caller sees the same error
	}
	place := g.place(real)
	if place == "" {
		return true
	}
	g.mu.Lock()
	t := g.tries[real]
	if t != nil && !t.at.IsZero() && time.Since(t.at) > fresh {
		t = nil
	}
	stuck := 0
	for p, o := range g.tries {
		if o.at.IsZero() && o.late && g.place(p) == place {
			stuck++
		} else if !o.at.IsZero() && time.Since(o.at) > fresh {
			delete(g.tries, p)
		}
	}
	if t == nil {
		if stuck >= most {
			g.mu.Unlock()
			return false
		}
		t = &try{done: make(chan struct{})}
		if g.tries == nil {
			g.tries = map[string]*try{}
		}
		g.tries[real] = t
		go func() {
			g.open(real)
			g.mu.Lock()
			t.at = time.Now()
			late := t.late
			g.mu.Unlock()
			close(t.done)
			if late {
				log.Printf("[Folders] %s answers again", place)
			}
		}()
	}
	if !t.at.IsZero() {
		g.mu.Unlock()
		return true
	}
	if t.late {
		g.mu.Unlock()
		return false
	}
	if stuck > 0 {
		wait = min(wait, known)
	}
	g.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-t.done:
		return true
	case <-timer.C:
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !t.at.IsZero() {
		return true
	}
	if !t.late {
		t.late = true
		if stuck == 0 {
			log.Printf("[Folders] %s does not answer: macOS is waiting for permission. Going on without it.", place)
		}
	}
	return false
}
